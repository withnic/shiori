package index

import "unicode/utf8"

// RustParser parses Rust source bytes in-memory using a deterministic lexer
// and brace/item scanner (zero CGO / zero disk I/O).
type RustParser struct{}

// NewRustParser returns a new RustParser.
func NewRustParser() *RustParser {
	return &RustParser{}
}

// Parse extracts Rust symbols from src without performing any disk I/O.
func (p *RustParser) Parse(relPath string, src []byte) ([]SymbolEntry, int) {
	norm := NormalizeLF(src)
	totalLines := countNormalizedLines(norm)
	if totalLines == 0 {
		return nil, 0
	}

	sc := &rustScanner{
		relPath:    relPath,
		totalLines: totalLines,
	}
	sc.l = NewLexer(norm, LexerOptions{
		NestedBlockComments: true,
		SingleQuoteStrings:  false, // Keep false so lifetimes ('a) are not treated as strings.
		RustRawStrings:      true,
		CustomSkip:          sc.customSkip,
	})

	sc.scanTopLevel()
	SortSymbols(sc.entries)
	return sc.entries, totalLines
}

type rustScanner struct {
	relPath    string
	totalLines int
	l          *Lexer
	entries    []SymbolEntry
}

func (s *rustScanner) addEntry(startLine, endLine int, kind, rawSig string) {
	sig := NormalizeSignature(rawSig)
	if sig == "" {
		return
	}
	if startLine < 1 {
		startLine = 1
	}
	if endLine > s.totalLines {
		endLine = s.totalLines
	}
	if endLine < startLine {
		endLine = startLine
	}
	if startLine > s.totalLines {
		return
	}
	s.entries = append(s.entries, SymbolEntry{
		RelPath:    s.relPath,
		StartLine:  startLine,
		EndLine:    endLine,
		TotalLines: s.totalLines,
		Lang:       LangRust,
		Kind:       kind,
		Signature:  sig,
	})
}

// customSkip handles Rust byte string literals (b"..."), byte literals (b'...'),
// and character literals ('a', '{', '\”, '\u{1F600}', 'あ'), while leaving
// lifetimes and loop labels ('a, 'static, 'outer:) untouched.
func (s *rustScanner) customSkip(l *Lexer) bool {
	ch := l.Peek()
	if ch == 'b' && (l.Pos() == 0 || !isASCIIIdentContinue(l.src[l.Pos()-1])) {
		next := l.PeekAt(1)
		if next == '"' {
			l.Advance() // consume 'b'
			return l.SkipDoubleQuoteString()
		}
		if next == '\'' {
			saved := l.Save()
			l.Advance() // consume 'b'
			if skipRustCharLiteral(l) {
				return true
			}
			l.Restore(saved)
			return false
		}
	}
	if ch == '\'' {
		return skipRustCharLiteral(l)
	}
	return false
}

// skipRustCharLiteral skips a Rust char/byte literal starting at '\”.
// Per 03 §4.3:
//   - '\” followed by '\' (escape: '\n', '\”, '\x7f', '\u{1F600}') -> char literal.
//   - '\” followed by a single UTF-8 rune (not '\n' or '\”) immediately followed
//     by '\” -> char literal ('a', '{', '}', 'あ').
//   - Anything else ('a, 'static, 'outer:) -> lifetime/label (returns false).
func skipRustCharLiteral(l *Lexer) bool {
	if l.Peek() != '\'' {
		return false
	}
	saved := l.Save()
	l.Advance() // consume opening '\''
	if l.EOF() {
		l.Restore(saved)
		return false
	}

	next := l.Peek()
	if next == '\\' {
		l.Advance() // consume '\'
		if !l.EOF() && l.Peek() != '\n' {
			l.Advance() // consume escaped character (e.g. '\'', '\\', 'n', 'x', 'u')
		}
		for !l.EOF() {
			ch := l.Peek()
			if ch == '\n' {
				l.Restore(saved)
				return false
			}
			if ch == '\'' {
				l.Advance() // consume closing '\''
				return true
			}
			l.Advance()
		}
		l.Restore(saved)
		return false
	}

	if next == '\n' || next == '\'' {
		l.Restore(saved)
		return false
	}

	_, size := utf8.DecodeRune(l.src[l.Pos():])
	if size <= 0 {
		l.Restore(saved)
		return false
	}
	if l.PeekAt(size) == '\'' {
		l.AdvanceN(size + 1)
		return true
	}

	l.Restore(saved)
	return false
}

// trySkipAttribute skips a Rust outer attribute `#[...]` or inner attribute `#![...]`.
// Returns (startLine, isOuter, ok).
func (s *rustScanner) trySkipAttribute() (int, bool, bool) {
	l := s.l
	if l.Peek() != '#' {
		return 0, false, false
	}
	saved := l.Save()
	startLine := saved.Line
	l.Advance() // consume '#'
	l.SkipTrivia()

	isOuter := true
	if l.Peek() == '!' {
		isOuter = false
		l.Advance()
		l.SkipTrivia()
	}

	if l.Peek() != '[' {
		l.Restore(saved)
		return 0, false, false
	}
	l.SkipBalancedDelim('[', ']')
	return startLine, isOuter, true
}

func (s *rustScanner) scanTopLevel() {
	l := s.l
	attrStartLine := 0

	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			break
		}

		ch := l.Peek()
		if ch == '#' {
			if line, isOuter, ok := s.trySkipAttribute(); ok {
				if isOuter {
					if attrStartLine == 0 {
						attrStartLine = line
					}
				} else {
					// Inner attribute #![...] never attaches to the following item.
					attrStartLine = 0
				}
				continue
			}
			attrStartLine = 0
			l.Advance()
			continue
		}

		if ch == ';' {
			l.Advance()
			attrStartLine = 0
			continue
		}
		if ch == '{' {
			l.SkipBalancedBrace()
			attrStartLine = 0
			continue
		}
		if ch == '(' {
			l.SkipBalancedDelim('(', ')')
			attrStartLine = 0
			continue
		}
		if ch == '[' {
			l.SkipBalancedDelim('[', ']')
			attrStartLine = 0
			continue
		}

		if l.SkipNonCode() {
			attrStartLine = 0
			continue
		}

		if isRustIdentStart(ch) {
			if s.tryParseTopLevelItem(attrStartLine) {
				attrStartLine = 0
				continue
			}
			attrStartLine = 0
			readRustIdent(l)
			continue
		}

		attrStartLine = 0
		l.Advance()
	}
}

func (s *rustScanner) tryParseTopLevelItem(attrStartLine int) bool {
	l := s.l
	declStart := l.Save()
	startLine := declStart.Line
	if attrStartLine > 0 {
		startLine = attrStartLine
	}

	hasPub := false
	hasDefault := false
	hasConst := false
	hasAsync := false
	hasUnsafe := false
	hasExtern := false

	for !l.EOF() {
		l.SkipTrivia()
		word := readRustIdent(l)
		if word == "" {
			l.Restore(declStart)
			return false
		}

		switch word {
		case "pub":
			if hasPub || hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			hasPub = true
			s.skipOptionalPubScope()
			continue
		case "default":
			if hasDefault {
				l.Restore(declStart)
				return false
			}
			hasDefault = true
			continue
		case "async":
			if hasAsync {
				l.Restore(declStart)
				return false
			}
			hasAsync = true
			continue
		case "unsafe":
			if hasUnsafe {
				l.Restore(declStart)
				return false
			}
			hasUnsafe = true
			continue
		case "const":
			if hasConst {
				l.Restore(declStart)
				return false
			}
			// Distinguish `const [unsafe] [extern ...] fn` from `const ITEM: T = ...;`.
			if s.peekNextWordIsOneOf("fn", "unsafe", "extern") {
				hasConst = true
				continue
			}
			// MVP excludes const items: skip the entire statement.
			s.skipRustStmt()
			return true
		case "extern":
			if hasExtern {
				l.Restore(declStart)
				return false
			}
			s.skipOptionalABI()
			l.SkipTrivia()
			if l.Peek() == '{' {
				// MVP excludes `extern "..." { ... }` blocks.
				l.SkipBalancedBrace()
				return true
			}
			if s.peekNextWordIsOneOf("crate") {
				s.skipRustStmt()
				return true
			}
			if s.peekNextWordIsOneOf("fn") {
				hasExtern = true
				continue
			}
			l.Restore(declStart)
			return false
		case "fn":
			return s.parseFnDecl(declStart, startLine)
		case "struct":
			if hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseStructDecl(declStart, startLine)
		case "enum":
			if hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseEnumDecl(declStart, startLine)
		case "trait":
			if hasDefault || hasConst || hasAsync || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseTraitDecl(declStart, startLine)
		case "mod":
			if hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseModDecl(declStart, startLine)
		case "type":
			if hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseTypeDecl(declStart, startLine)
		case "impl":
			if hasPub || hasConst || hasAsync || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseImplDecl(declStart, startLine)
		case "macro_rules":
			if hasPub || hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			return s.parseMacroRulesDecl(declStart, startLine)
		case "static", "use":
			// MVP excludes static items and use declarations.
			s.skipRustStmt()
			return true
		case "union":
			// MVP excludes union declarations.
			s.skipRustBraceOrSemi()
			return true
		default:
			l.Restore(declStart)
			return false
		}
	}

	l.Restore(declStart)
	return false
}

func (s *rustScanner) skipOptionalPubScope() {
	l := s.l
	saved := l.Save()
	l.SkipTrivia()
	if l.Peek() == '(' {
		l.SkipBalancedDelim('(', ')')
		return
	}
	l.Restore(saved)
}

func (s *rustScanner) skipOptionalABI() {
	l := s.l
	saved := l.Save()
	l.SkipTrivia()
	if l.Peek() == '"' {
		l.SkipDoubleQuoteString()
		return
	}
	if l.SkipRustRawString() {
		return
	}
	l.Restore(saved)
}

func (s *rustScanner) peekNextWordIsOneOf(targets ...string) bool {
	l := s.l
	saved := l.Save()
	l.SkipTrivia()
	word := readRustIdent(l)
	l.Restore(saved)
	for _, t := range targets {
		if word == t {
			return true
		}
	}
	return false
}

func (s *rustScanner) parseFnDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	termPos, termCh, ok := s.findItemBodyBraceOrSemi()
	if !ok {
		return true
	}
	if termCh == ';' {
		l.Advance()
		return true
	}

	sigBytes := l.Slice(declStart.Pos, termPos)
	_, endLine, _ := l.SkipBalancedBrace()
	s.addEntry(startLine, endLine, "fn", string(sigBytes))
	return true
}

func (s *rustScanner) parseStructDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	termPos, termCh, ok := s.findItemBodyBraceOrSemi()
	if !ok {
		return true
	}

	sigBytes := l.Slice(declStart.Pos, termPos)
	if termCh == '{' {
		_, endLine, _ := l.SkipBalancedBrace()
		s.addEntry(startLine, endLine, "struct", string(sigBytes))
		return true
	}
	endLine := l.Line()
	l.Advance() // consume ';'
	s.addEntry(startLine, endLine, "struct", string(sigBytes))
	return true
}

func (s *rustScanner) parseEnumDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	termPos, termCh, ok := s.findItemBodyBraceOrSemi()
	if !ok {
		return true
	}
	if termCh == ';' {
		l.Advance()
		return true
	}

	sigBytes := l.Slice(declStart.Pos, termPos)
	_, endLine, _ := l.SkipBalancedBrace()
	s.addEntry(startLine, endLine, "enum", string(sigBytes))
	return true
}

func (s *rustScanner) parseTraitDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	termPos, termCh, ok := s.findItemBodyBraceOrSemi()
	if !ok {
		return true
	}
	if termCh == ';' {
		l.Advance()
		return true
	}

	sigBytes := l.Slice(declStart.Pos, termPos)
	// MVP excludes methods inside trait blocks, so skip the whole body.
	_, endLine, _ := l.SkipBalancedBrace()
	s.addEntry(startLine, endLine, "trait", string(sigBytes))
	return true
}

func (s *rustScanner) parseModDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	l.SkipTrivia()
	ch := l.Peek()
	if ch == '{' {
		bracePos := l.Pos()
		sigBytes := l.Slice(declStart.Pos, bracePos)
		_, endLine, _ := l.SkipBalancedBrace()
		s.addEntry(startLine, endLine, "mod", string(sigBytes))
		return true
	}
	if ch == ';' {
		semiPos := l.Pos()
		endLine := l.Line()
		sigBytes := l.Slice(declStart.Pos, semiPos)
		l.Advance()
		s.addEntry(startLine, endLine, "mod", string(sigBytes))
		return true
	}

	l.Restore(declStart)
	return false
}

func (s *rustScanner) parseTypeDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	semiPos, ok := s.findRustStmtSemi()
	if !ok {
		return true
	}
	endLine := l.Line()
	sigBytes := l.Slice(declStart.Pos, semiPos)
	l.Advance() // consume ';'
	s.addEntry(startLine, endLine, "type", string(sigBytes))
	return true
}

func (s *rustScanner) parseImplDecl(declStart LexerState, startLine int) bool {
	l := s.l
	termPos, termCh, ok := s.findItemBodyBraceOrSemi()
	if !ok {
		return true
	}
	if termCh == ';' {
		l.Advance()
		return true
	}

	sigBytes := l.Slice(declStart.Pos, termPos)
	endLine := s.parseImplBody()
	s.addEntry(startLine, endLine, "impl", string(sigBytes))
	return true
}

func (s *rustScanner) parseMacroRulesDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()
	if l.Peek() != '!' {
		l.Restore(declStart)
		return false
	}
	l.Advance() // consume '!'
	l.SkipTrivia()
	if readRustIdent(l) == "" {
		l.Restore(declStart)
		return false
	}

	l.SkipTrivia()
	ch := l.Peek()
	switch ch {
	case '{':
		delimPos := l.Pos()
		sigBytes := l.Slice(declStart.Pos, delimPos)
		_, endLine, _ := l.SkipBalancedBrace()
		s.addEntry(startLine, endLine, "macro", string(sigBytes))
		return true
	case '(', '[':
		closeCh := byte(')')
		if ch == '[' {
			closeCh = ']'
		}
		delimPos := l.Pos()
		sigBytes := l.Slice(declStart.Pos, delimPos)
		_, endLine, _ := l.SkipBalancedDelim(ch, closeCh)
		afterDelim := l.Save()
		l.SkipTrivia()
		if l.Peek() == ';' {
			endLine = l.Line()
			l.Advance()
		} else {
			l.Restore(afterDelim)
		}
		s.addEntry(startLine, endLine, "macro", string(sigBytes))
		return true
	default:
		l.Restore(declStart)
		return false
	}
}

// parseImplBody scans the direct children (brace depth 1) of an `impl` block,
// extracting each `fn` (with its leading `#[...]` attributes) and returning
// the 1-indexed closing line of the `impl` block.
func (s *rustScanner) parseImplBody() int {
	l := s.l
	if l.Peek() != '{' {
		return l.Line()
	}
	openLine := l.Line()
	l.Advance() // consume '{'
	attrStartLine := 0

	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			break
		}

		ch := l.Peek()
		if ch == '}' {
			endLine := l.Line()
			l.Advance()
			return endLine
		}

		if ch == '#' {
			if line, isOuter, ok := s.trySkipAttribute(); ok {
				if isOuter {
					if attrStartLine == 0 {
						attrStartLine = line
					}
				} else {
					attrStartLine = 0
				}
				continue
			}
			attrStartLine = 0
			l.Advance()
			continue
		}

		if ch == ';' {
			l.Advance()
			attrStartLine = 0
			continue
		}
		if ch == '{' {
			l.SkipBalancedBrace()
			attrStartLine = 0
			continue
		}
		if ch == '(' {
			l.SkipBalancedDelim('(', ')')
			attrStartLine = 0
			continue
		}
		if ch == '[' {
			l.SkipBalancedDelim('[', ']')
			attrStartLine = 0
			continue
		}

		if l.SkipNonCode() {
			attrStartLine = 0
			continue
		}

		if isRustIdentStart(ch) {
			if s.tryParseImplItem(attrStartLine) {
				attrStartLine = 0
				continue
			}
			attrStartLine = 0
			readRustIdent(l)
			continue
		}

		attrStartLine = 0
		l.Advance()
	}

	// Unclosed impl block reached EOF: mirror SkipBalancedDelim invariant.
	lastLine := l.Line()
	if l.Pos() > 0 && l.src[l.Pos()-1] == '\n' && lastLine > openLine {
		lastLine--
	}
	return lastLine
}

func (s *rustScanner) tryParseImplItem(attrStartLine int) bool {
	l := s.l
	declStart := l.Save()
	startLine := declStart.Line
	if attrStartLine > 0 {
		startLine = attrStartLine
	}

	hasPub := false
	hasDefault := false
	hasConst := false
	hasAsync := false
	hasUnsafe := false
	hasExtern := false

	for !l.EOF() {
		l.SkipTrivia()
		word := readRustIdent(l)
		if word == "" {
			l.Restore(declStart)
			return false
		}

		switch word {
		case "pub":
			if hasPub || hasDefault || hasConst || hasAsync || hasUnsafe || hasExtern {
				l.Restore(declStart)
				return false
			}
			hasPub = true
			s.skipOptionalPubScope()
			continue
		case "default":
			if hasDefault {
				l.Restore(declStart)
				return false
			}
			hasDefault = true
			continue
		case "async":
			if hasAsync {
				l.Restore(declStart)
				return false
			}
			hasAsync = true
			continue
		case "unsafe":
			if hasUnsafe {
				l.Restore(declStart)
				return false
			}
			hasUnsafe = true
			continue
		case "const":
			if hasConst {
				l.Restore(declStart)
				return false
			}
			if s.peekNextWordIsOneOf("fn", "unsafe", "extern") {
				hasConst = true
				continue
			}
			// Associated const inside impl: skip statement.
			s.skipRustStmt()
			return true
		case "extern":
			if hasExtern {
				l.Restore(declStart)
				return false
			}
			s.skipOptionalABI()
			if s.peekNextWordIsOneOf("fn") {
				hasExtern = true
				continue
			}
			l.Restore(declStart)
			return false
		case "fn":
			return s.parseFnDecl(declStart, startLine)
		case "type":
			// Associated type inside impl: skip statement.
			s.skipRustStmt()
			return true
		default:
			l.Restore(declStart)
			return false
		}
	}

	l.Restore(declStart)
	return false
}

// findItemBodyBraceOrSemi advances through a Rust item header (generics, params,
// return type, where clause) until the item body '{' or terminator ';' is reached.
// Balanced '()', '[]', and '{}' inside '<...>' are skipped safely.
func (s *rustScanner) findItemBodyBraceOrSemi() (int, byte, bool) {
	l := s.l
	angleDepth := 0

	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			return 0, 0, false
		}
		if l.SkipNonCode() {
			continue
		}

		ch := l.Peek()
		if (ch == '-' || ch == '=') && l.PeekAt(1) == '>' {
			l.AdvanceN(2)
			continue
		}

		switch ch {
		case '(':
			l.SkipBalancedDelim('(', ')')
		case '[':
			l.SkipBalancedDelim('[', ']')
		case '<':
			angleDepth++
			l.Advance()
		case '>':
			if angleDepth > 0 {
				angleDepth--
			}
			l.Advance()
		case '{':
			if angleDepth == 0 {
				return l.Pos(), '{', true
			}
			// Const-generic block expression inside <...>, e.g. Foo<{ 1 + 2 }>.
			l.SkipBalancedBrace()
		case ';':
			return l.Pos(), ';', true
		default:
			l.Advance()
		}
	}

	return 0, 0, false
}

// findRustStmtSemi advances to the next top-level ';' while skipping balanced
// delimiters and non-code constructs. Leaves the lexer positioned at ';'.
func (s *rustScanner) findRustStmtSemi() (int, bool) {
	l := s.l
	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			return 0, false
		}
		if l.SkipNonCode() {
			continue
		}
		switch l.Peek() {
		case ';':
			return l.Pos(), true
		case '{':
			l.SkipBalancedBrace()
		case '(':
			l.SkipBalancedDelim('(', ')')
		case '[':
			l.SkipBalancedDelim('[', ']')
		default:
			l.Advance()
		}
	}
	return 0, false
}

func (s *rustScanner) skipRustStmt() {
	if _, ok := s.findRustStmtSemi(); ok {
		s.l.Advance() // consume ';'
	}
}

func (s *rustScanner) skipRustBraceOrSemi() {
	_, termCh, ok := s.findItemBodyBraceOrSemi()
	if !ok {
		return
	}
	if termCh == '{' {
		s.l.SkipBalancedBrace()
	} else if termCh == ';' {
		s.l.Advance()
	}
}

// readRustIdent reads a Rust identifier, including raw identifiers such as `r#type`.
func readRustIdent(l *Lexer) string {
	start := l.Pos()
	if l.Peek() == 'r' && l.PeekAt(1) == '#' && isRustIdentStart(l.PeekAt(2)) {
		l.AdvanceN(2)
	} else if !isRustIdentStart(l.Peek()) {
		return ""
	}
	for !l.EOF() && isRustIdentContinue(l.Peek()) {
		l.Advance()
	}
	return string(l.Slice(start, l.Pos()))
}

func isRustIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b >= 0x80
}

func isRustIdentContinue(b byte) bool {
	return isRustIdentStart(b) || (b >= '0' && b <= '9')
}
