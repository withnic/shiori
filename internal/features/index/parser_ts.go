package index

import (
	"path"
	"strings"
)

// TSParser parses TypeScript and JavaScript source bytes in-memory using a
// deterministic lexer and brace-depth scanner (zero CGO / zero disk I/O).
type TSParser struct{}

// NewTSParser returns a new TSParser.
func NewTSParser() *TSParser {
	return &TSParser{}
}

// Parse extracts TypeScript/JavaScript symbols from src without performing any disk I/O.
func (p *TSParser) Parse(relPath string, src []byte) ([]SymbolEntry, int) {
	norm := NormalizeLF(src)
	totalLines := countNormalizedLines(norm)
	if totalLines == 0 {
		return nil, 0
	}

	ext := strings.ToLower(path.Ext(relPath))
	lang := tsLangForExt(ext)
	jsxEnabled := ext == ".tsx" || ext == ".jsx" || ext == ".js"

	sc := &tsScanner{
		relPath:    relPath,
		lang:       lang,
		jsxEnabled: jsxEnabled,
		totalLines: totalLines,
	}
	sc.l = NewLexer(norm, LexerOptions{
		SingleQuoteStrings: true,
		TemplateLiterals:   true,
		CustomSkip:         sc.customSkip,
	})

	sc.scanTopLevel()
	SortSymbols(sc.entries)
	return sc.entries, totalLines
}

func tsLangForExt(ext string) Language {
	switch ext {
	case ".js", ".jsx":
		return LangJavaScript
	default:
		return LangTypeScript
	}
}

type tsScanner struct {
	relPath    string
	lang       Language
	jsxEnabled bool
	totalLines int
	l          *Lexer
	entries    []SymbolEntry
}

func (s *tsScanner) addEntry(startLine, endLine int, kind, rawSig string) {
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
		Lang:       s.lang,
		Kind:       kind,
		Signature:  sig,
	})
}

func (s *tsScanner) customSkip(l *Lexer) bool {
	ch := l.Peek()
	if ch == '/' && l.PeekAt(1) != '/' && l.PeekAt(1) != '*' {
		return s.trySkipRegexLiteral(l)
	}
	if ch == '<' && s.jsxEnabled {
		return s.trySkipJSX(l)
	}
	return false
}

// trySkipRegexLiteral skips a JS/TS regex literal /.../flags when the previous
// token does not end an expression. Unterminated regexes or newlines abort and
// rewind so division expressions are never over-consumed.
func (s *tsScanner) trySkipRegexLiteral(l *Lexer) bool {
	if !prevTokenAllowsRegex(l.src, l.Pos()) {
		return false
	}
	saved := l.Save()
	l.Advance() // consume opening '/'
	inClass := false
	for !l.EOF() {
		ch := l.Peek()
		if ch == '\n' {
			l.Restore(saved)
			return false
		}
		if ch == '\\' {
			l.Advance()
			if !l.EOF() && l.Peek() != '\n' {
				l.Advance()
			}
			continue
		}
		if ch == '[' {
			inClass = true
			l.Advance()
			continue
		}
		if ch == ']' {
			inClass = false
			l.Advance()
			continue
		}
		if ch == '/' && !inClass {
			l.Advance()
			for !l.EOF() && isASCIIAlpha(l.Peek()) {
				l.Advance()
			}
			return true
		}
		l.Advance()
	}
	l.Restore(saved)
	return false
}

// trySkipJSX skips a JSX element or fragment (<Tag ...>...</Tag>, <Tag ... />,
// <>...</>) when at an expression position in .tsx/.jsx/.js files.
// TypeScript generic arrow/call syntax such as <T,> or <T extends X> is rejected.
func (s *tsScanner) trySkipJSX(l *Lexer) bool {
	if !prevTokenAllowsJSX(l.src, l.Pos()) {
		return false
	}
	saved := l.Save()
	selfClosing, ok := s.skipJSXOpeningTag(l)
	if !ok {
		l.Restore(saved)
		return false
	}
	if selfClosing {
		return true
	}

	depth := 1
	for !l.EOF() && depth > 0 {
		ch := l.Peek()
		if ch == '{' {
			l.SkipBalancedBrace()
			continue
		}
		if ch == '<' {
			if l.PeekAt(1) == '/' {
				// Closing tag </...>
				l.AdvanceN(2)
				for !l.EOF() && l.Peek() != '>' {
					l.Advance()
				}
				if l.Peek() == '>' {
					l.Advance()
				}
				depth--
				continue
			}
			if l.PeekAt(1) == '>' {
				// Nested fragment <>
				l.AdvanceN(2)
				depth++
				continue
			}
			if isTSIdentStart(l.PeekAt(1)) {
				innerSaved := l.Save()
				innerSelfClosing, innerOK := s.skipJSXOpeningTag(l)
				if innerOK {
					if !innerSelfClosing {
						depth++
					}
					continue
				}
				l.Restore(innerSaved)
			}
		}
		// Plain JSX text (quotes like Don't are NOT string delimiters here).
		l.Advance()
	}
	return true
}

func (s *tsScanner) skipJSXOpeningTag(l *Lexer) (selfClosing bool, ok bool) {
	if l.Peek() != '<' {
		return false, false
	}
	l.Advance() // consume '<'

	// Fragment: <>
	if l.Peek() == '>' {
		l.Advance()
		return false, true
	}

	if !isTSIdentStart(l.Peek()) {
		return false, false
	}

	// Tag name: Ident ('.' | '-' | ':' Ident)*
	for !l.EOF() && (isTSIdentContinue(l.Peek()) || l.Peek() == '.' || l.Peek() == '-' || l.Peek() == ':') {
		l.Advance()
	}

	// Reject TS generic syntax: <T,>
	if l.Peek() == ',' {
		return false, false
	}

	// Optional generic type arguments on a JSX component: <Comp<string> prop="x" />
	if l.Peek() == '<' {
		if !skipAngleGroup(l) {
			return false, false
		}
	}

	// Check for TS generic constructs after whitespace: <T,>, <T extends X>, <T = X>
	afterName := l.Save()
	l.SkipTrivia()
	if l.Peek() == ',' || l.Peek() == '=' {
		return false, false
	}
	if matchKeywordAt(l, "extends") {
		return false, false
	}
	l.Restore(afterName)

	// Scan attributes until '>' or '/>'.
	for !l.EOF() {
		if l.SkipWhitespace() || l.SkipLineComment() || l.SkipBlockComment() {
			continue
		}
		ch := l.Peek()
		if ch == '/' && l.PeekAt(1) == '>' {
			l.AdvanceN(2)
			return true, true
		}
		if ch == '>' {
			l.Advance()
			return false, true
		}
		if ch == '"' {
			l.SkipDoubleQuoteString()
			continue
		}
		if ch == '\'' {
			l.SkipSingleQuoteString()
			continue
		}
		if ch == '{' {
			l.SkipBalancedBrace()
			continue
		}
		// Characters that cannot appear bare in a JSX opening tag indicate
		// a comparison or generic expression rather than JSX.
		if ch == ';' || ch == ')' || ch == '<' {
			return false, false
		}
		l.Advance()
	}
	return false, false
}

// prevCodeToken scans backward from pos in src, skipping whitespace and comments,
// and returns the preceding token string (identifier/number, 2-char operator, or 1-char symbol).
func prevCodeToken(src []byte, pos int) string {
	i := pos - 1
	for i >= 0 {
		// Skip whitespace.
		for i >= 0 && isASCIIWhitespace(src[i]) {
			i--
		}
		if i < 0 {
			return ""
		}

		// If the current line has a '//' comment before i, jump before '//'.
		lineStart := i
		for lineStart > 0 && src[lineStart-1] != '\n' {
			lineStart--
		}
		if idx := findLineCommentStart(src[lineStart : i+1]); idx >= 0 {
			i = lineStart + idx - 1
			continue
		}

		// Skip block comment ending with '*/'.
		if i >= 1 && src[i] == '/' && src[i-1] == '*' {
			j := i - 2
			found := false
			for j >= 1 {
				if src[j-1] == '/' && src[j] == '*' {
					i = j - 2
					found = true
					break
				}
				j--
			}
			if found {
				continue
			}
			return ""
		}
		break
	}
	if i < 0 {
		return ""
	}

	ch := src[i]
	if isTSIdentContinue(ch) {
		end := i + 1
		for i > 0 && isTSIdentContinue(src[i-1]) {
			i--
		}
		return string(src[i:end])
	}

	// Check 2-char operators that affect expression boundaries.
	if i >= 1 {
		two := string(src[i-1 : i+1])
		switch two {
		case "=>", "++", "--", "&&", "||", "??":
			return two
		}
	}
	return string(ch)
}

// findLineCommentStart finds the index of an unquoted '//' within a single line slice.
func findLineCommentStart(line []byte) int {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return i
		}
	}
	return -1
}

func prevTokenAllowsRegex(src []byte, pos int) bool {
	tok := prevCodeToken(src, pos)
	if tok == "" {
		return true
	}
	switch tok {
	case ")", "]", "}", "++", "--", "\"", "'", "`":
		return false
	case "return", "case", "throw", "in", "of", "typeof", "void", "delete",
		"yield", "await", "new", "else", "do", "export", "default":
		return true
	}
	if isTSIdentContinue(tok[0]) {
		// Identifier or number ends an expression -> division.
		return false
	}
	return true
}

func prevTokenAllowsJSX(src []byte, pos int) bool {
	tok := prevCodeToken(src, pos)
	switch tok {
	case "", "(", "=", "=>", ",", "?", ":", "&&", "||", "??", "{", "[", "!", ";",
		"return", "case", "throw", "yield", "await", "default":
		return true
	default:
		return false
	}
}

func (s *tsScanner) scanTopLevel() {
	l := s.l
	decoratorStartLine := 0

	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			break
		}

		ch := l.Peek()
		if ch == '@' {
			if decoratorStartLine == 0 {
				decoratorStartLine = l.Line()
			}
			s.skipDecorator()
			continue
		}

		if ch == ';' {
			l.Advance()
			decoratorStartLine = 0
			continue
		}

		if ch == '{' {
			l.SkipBalancedBrace()
			decoratorStartLine = 0
			continue
		}

		if ch == '(' {
			l.SkipBalancedDelim('(', ')')
			decoratorStartLine = 0
			continue
		}

		if ch == '[' {
			l.SkipBalancedDelim('[', ']')
			decoratorStartLine = 0
			continue
		}

		if ch == '.' {
			l.Advance()
			l.SkipTrivia()
			if isTSIdentStart(l.Peek()) {
				readIdent(l)
			}
			decoratorStartLine = 0
			continue
		}

		if l.SkipNonCode() {
			decoratorStartLine = 0
			continue
		}

		if isTSIdentStart(ch) {
			if s.tryParseTopLevelDecl(decoratorStartLine) {
				decoratorStartLine = 0
				continue
			}
			// Not a declaration keyword: consume the identifier and reset decorators.
			decoratorStartLine = 0
			readIdent(l)
			continue
		}

		decoratorStartLine = 0
		l.Advance()
	}
}

func (s *tsScanner) skipDecorator() {
	l := s.l
	if l.Peek() != '@' {
		return
	}
	l.Advance() // consume '@'
	l.SkipTrivia()
	if l.Peek() == '(' {
		l.SkipBalancedDelim('(', ')')
		return
	}
	if isTSIdentStart(l.Peek()) {
		readIdent(l)
		for !l.EOF() {
			saved := l.Save()
			l.SkipTrivia()
			if l.Peek() == '.' {
				l.Advance()
				l.SkipTrivia()
				if isTSIdentStart(l.Peek()) {
					readIdent(l)
					continue
				}
			}
			l.Restore(saved)
			break
		}
	}
	saved := l.Save()
	l.SkipTrivia()
	if l.Peek() == '<' {
		if !skipAngleGroup(l) {
			l.Restore(saved)
		} else {
			saved = l.Save()
			l.SkipTrivia()
		}
	}
	if l.Peek() == '(' {
		l.SkipBalancedDelim('(', ')')
	} else {
		l.Restore(saved)
	}
}

func (s *tsScanner) tryParseTopLevelDecl(decoratorStartLine int) bool {
	l := s.l
	declStart := l.Save()
	startLine := declStart.Line
	if decoratorStartLine > 0 {
		startLine = decoratorStartLine
	}

	hasExport := false
	hasDefault := false
	hasDeclare := false
	hasAbstract := false
	hasAsync := false
	hasConst := false

	for !l.EOF() {
		l.SkipTrivia()
		if l.Peek() == '@' {
			// Handle decorators placed after `export` (e.g. `export @Dec class Foo {}`).
			s.skipDecorator()
			continue
		}
		word := readIdent(l)
		if word == "" {
			l.Restore(declStart)
			return false
		}

		switch word {
		case "export":
			if hasExport {
				l.Restore(declStart)
				return false
			}
			hasExport = true
			continue
		case "default":
			if !hasExport || hasDefault {
				l.Restore(declStart)
				return false
			}
			hasDefault = true
			continue
		case "declare":
			if hasDeclare {
				l.Restore(declStart)
				return false
			}
			hasDeclare = true
			continue
		case "abstract":
			if hasAbstract {
				l.Restore(declStart)
				return false
			}
			hasAbstract = true
			continue
		case "async":
			if hasAsync {
				l.Restore(declStart)
				return false
			}
			// Only treat `async` as a modifier if followed by `function`.
			afterAsync := l.Save()
			l.SkipTrivia()
			if matchKeywordAt(l, "function") {
				hasAsync = true
				l.Restore(afterAsync)
				continue
			}
			l.Restore(declStart)
			return false
		case "const":
			if hasConst || hasAbstract || hasAsync || hasDefault {
				l.Restore(declStart)
				return false
			}
			hasConst = true
			// Check for `const enum`.
			afterConst := l.Save()
			l.SkipTrivia()
			if matchKeywordAt(l, "enum") {
				l.Restore(afterConst)
				continue
			}
			l.Restore(afterConst)
			return s.parseConstDecl(declStart, startLine, hasDeclare)
		case "function":
			if hasAbstract || hasConst {
				l.Restore(declStart)
				return false
			}
			return s.parseFunctionDecl(declStart, startLine, hasDefault, hasDeclare)
		case "class":
			if hasAsync || hasConst {
				l.Restore(declStart)
				return false
			}
			return s.parseClassDecl(declStart, startLine, hasDefault)
		case "interface":
			if hasAbstract || hasAsync || hasConst || hasDefault {
				l.Restore(declStart)
				return false
			}
			return s.parseInterfaceDecl(declStart, startLine)
		case "enum":
			if hasAbstract || hasAsync || hasDefault {
				l.Restore(declStart)
				return false
			}
			return s.parseEnumDecl(declStart, startLine)
		case "type":
			if hasAbstract || hasAsync || hasConst || hasDefault {
				l.Restore(declStart)
				return false
			}
			return s.parseTypeDecl(declStart, startLine)
		case "let", "var":
			if hasAbstract || hasAsync || hasConst || hasDefault {
				l.Restore(declStart)
				return false
			}
			s.skipStatementEnd("")
			return true
		case "namespace", "module":
			if hasAbstract || hasAsync || hasConst || hasDefault {
				l.Restore(declStart)
				return false
			}
			// MVP excludes namespace/module and anything nested inside them.
			if !s.trySkipNamespaceOrModule() {
				l.Restore(declStart)
				return false
			}
			return true
		default:
			l.Restore(declStart)
			return false
		}
	}

	l.Restore(declStart)
	return false
}

func (s *tsScanner) parseFunctionDecl(declStart LexerState, startLine int, allowAnon, isDeclare bool) bool {
	l := s.l
	l.SkipTrivia()

	// Optional generator '*'
	if l.Peek() == '*' {
		l.Advance()
		l.SkipTrivia()
	}

	// Function name (optional only for `export default function() {}`)
	if isTSIdentStart(l.Peek()) {
		readIdent(l)
		l.SkipTrivia()
	} else if !allowAnon {
		l.Restore(declStart)
		return false
	}

	// Optional generic type parameters <...>
	if l.Peek() == '<' {
		if !skipAngleGroup(l) {
			l.Restore(declStart)
			return false
		}
		l.SkipTrivia()
	}

	// Parameter list (...)
	if l.Peek() != '(' {
		l.Restore(declStart)
		return false
	}
	if _, _, ok := l.SkipBalancedDelim('(', ')'); !ok {
		return true
	}

	bracePos, hasBody := s.findBodyBraceAfterParams()
	if !hasBody {
		// Overload signature or `declare function`: do not extract.
		return true
	}

	sigBytes := l.Slice(declStart.Pos, bracePos)
	_, endLine, _ := l.SkipBalancedBrace()
	if !isDeclare {
		s.addEntry(startLine, endLine, "function", string(sigBytes))
	}
	return true
}

func (s *tsScanner) parseClassDecl(declStart LexerState, startLine int, allowAnon bool) bool {
	l := s.l
	l.SkipTrivia()

	if isTSIdentStart(l.Peek()) {
		readIdent(l)
	} else if !allowAnon {
		l.Restore(declStart)
		return false
	}

	bracePos, ok := s.findClassOrInterfaceBrace()
	if !ok {
		return true
	}

	sigBytes := l.Slice(declStart.Pos, bracePos)
	endLine := s.parseClassBody()
	s.addEntry(startLine, endLine, "class", string(sigBytes))
	return true
}

func (s *tsScanner) parseInterfaceDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()

	if !isTSIdentStart(l.Peek()) {
		l.Restore(declStart)
		return false
	}
	readIdent(l)

	bracePos, ok := s.findClassOrInterfaceBrace()
	if !ok {
		return true
	}

	sigBytes := l.Slice(declStart.Pos, bracePos)
	_, endLine, _ := l.SkipBalancedBrace()
	s.addEntry(startLine, endLine, "interface", string(sigBytes))
	return true
}

func (s *tsScanner) parseEnumDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()

	if !isTSIdentStart(l.Peek()) {
		l.Restore(declStart)
		return false
	}
	readIdent(l)

	l.SkipTrivia()
	if l.Peek() != '{' {
		l.Restore(declStart)
		return false
	}
	bracePos := l.Pos()
	sigBytes := l.Slice(declStart.Pos, bracePos)
	_, endLine, _ := l.SkipBalancedBrace()
	s.addEntry(startLine, endLine, "enum", string(sigBytes))
	return true
}

func (s *tsScanner) parseTypeDecl(declStart LexerState, startLine int) bool {
	l := s.l
	l.SkipTrivia()

	// Reject `export type { A } from ...` or `export type * from ...`.
	if !isTSIdentStart(l.Peek()) {
		l.Restore(declStart)
		return false
	}
	readIdent(l)
	l.SkipTrivia()

	// Optional generic type parameters <...>
	if l.Peek() == '<' {
		if !skipAngleGroup(l) {
			l.Restore(declStart)
			return false
		}
		l.SkipTrivia()
	}

	if l.Peek() != '=' || l.PeekAt(1) == '=' || l.PeekAt(1) == '>' {
		l.Restore(declStart)
		return false
	}
	l.Advance() // consume '='

	sigEndPos, endLine := s.skipStatementEnd("=")
	sigBytes := l.Slice(declStart.Pos, sigEndPos)
	s.addEntry(startLine, endLine, "type", string(sigBytes))
	return true
}

func (s *tsScanner) parseConstDecl(declStart LexerState, startLine int, isDeclare bool) bool {
	l := s.l
	l.SkipTrivia()

	// Only named identifier bindings can be extracted; destructuring is skipped.
	if !isTSIdentStart(l.Peek()) {
		s.skipStatementEnd("")
		return true
	}
	readIdent(l)
	l.SkipTrivia()

	// Optional type annotation `: Type` before `=`.
	if l.Peek() == ':' {
		l.Advance()
		if !s.skipUntilTopLevelAssign() {
			return true
		}
	}

	if l.Peek() != '=' || l.PeekAt(1) == '=' || l.PeekAt(1) == '>' {
		s.skipStatementEnd("")
		return true
	}
	l.Advance() // consume '='
	l.SkipTrivia()

	if isDeclare {
		s.skipStatementEnd("=")
		return true
	}

	// Case 1: `[async] function ...`
	if s.tryParseConstFuncExpr(declStart, startLine) {
		return true
	}

	// Case 2: Arrow function `[async] [<T>] (...) [: Ret] => ...` or `[async] x => ...`
	if s.tryParseConstArrow(declStart, startLine) {
		return true
	}

	// Non-function const: skip statement cleanly without extracting.
	s.skipStatementEnd("=")
	return true
}

func (s *tsScanner) tryParseConstFuncExpr(declStart LexerState, startLine int) bool {
	l := s.l
	initStart := l.Save()

	if matchKeywordAt(l, "async") {
		readIdent(l)
		l.SkipTrivia()
	}
	if !matchKeywordAt(l, "function") {
		l.Restore(initStart)
		return false
	}
	readIdent(l) // consume "function"
	l.SkipTrivia()

	if l.Peek() == '*' {
		l.Advance()
		l.SkipTrivia()
	}
	if isTSIdentStart(l.Peek()) {
		readIdent(l)
		l.SkipTrivia()
	}
	if l.Peek() == '<' {
		if !skipAngleGroup(l) {
			l.Restore(initStart)
			return false
		}
		l.SkipTrivia()
	}
	if l.Peek() != '(' {
		l.Restore(initStart)
		return false
	}
	if _, _, ok := l.SkipBalancedDelim('(', ')'); !ok {
		return true
	}

	bracePos, hasBody := s.findBodyBraceAfterParams()
	if !hasBody {
		return true
	}
	sigBytes := l.Slice(declStart.Pos, bracePos)
	_, endLine, _ := l.SkipBalancedBrace()
	// Consume optional trailing semicolon on the same statement.
	afterBrace := l.Save()
	l.SkipSpaces()
	if l.Peek() == ';' {
		l.Advance()
	} else {
		l.Restore(afterBrace)
	}
	s.addEntry(startLine, endLine, "const", string(sigBytes))
	return true
}

func (s *tsScanner) tryParseConstArrow(declStart LexerState, startLine int) bool {
	l := s.l
	initStart := l.Save()

	// Check optional `async` modifier (unless `async => ...` where async is the param).
	if matchKeywordAt(l, "async") {
		afterIdent := l.Save()
		readIdent(l)
		l.SkipTrivia()
		if l.Peek() == '=' && l.PeekAt(1) == '>' {
			// Single-param arrow named `async`: rewind so single-param check handles it.
			l.Restore(afterIdent)
		}
	}

	matchedArrow := false

	// Pattern A: single identifier parameter `x => ...`
	if isTSIdentStart(l.Peek()) {
		readIdent(l)
		l.SkipTrivia()
		if l.Peek() == '=' && l.PeekAt(1) == '>' {
			l.AdvanceN(2)
			matchedArrow = true
		}
	} else {
		// Pattern B: optional generic `<T>` followed by `(...)` and optional `: Ret` then `=>`
		if l.Peek() == '<' {
			if !skipAngleGroup(l) {
				l.Restore(initStart)
				return false
			}
			l.SkipTrivia()
		}
		if l.Peek() == '(' {
			if _, _, ok := l.SkipBalancedDelim('(', ')'); !ok {
				l.Restore(initStart)
				return false
			}
			l.SkipTrivia()
			if l.Peek() == ':' {
				l.Advance()
				if !s.skipTypeUntilArrow() {
					l.Restore(initStart)
					return false
				}
			}
			if l.Peek() == '=' && l.PeekAt(1) == '>' {
				l.AdvanceN(2)
				matchedArrow = true
			}
		}
	}

	if !matchedArrow {
		l.Restore(initStart)
		return false
	}

	l.SkipTrivia()
	if l.Peek() == '{' {
		// Block body arrow function.
		bracePos := l.Pos()
		sigBytes := l.Slice(declStart.Pos, bracePos)
		_, endLine, _ := l.SkipBalancedBrace()
		afterBrace := l.Save()
		l.SkipSpaces()
		if l.Peek() == ';' {
			l.Advance()
		} else {
			l.Restore(afterBrace)
		}
		s.addEntry(startLine, endLine, "const", string(sigBytes))
		return true
	}

	// Expression body arrow function (including `=> ({ a: 1 })`).
	sigEndPos, endLine := s.skipStatementEnd("=>")
	sigBytes := l.Slice(declStart.Pos, sigEndPos)
	s.addEntry(startLine, endLine, "const", string(sigBytes))
	return true
}

// trySkipNamespaceOrModule checks whether `namespace` / `module` is an actual
// declaration (followed on the same line by a dotted identifier + '{' or a
// string literal) and skips its body/statement. Returns false when the keyword is
// used as an ordinary identifier (e.g. `module.exports = foo` or
// `import module from 'x'`).
func (s *tsScanner) trySkipNamespaceOrModule() bool {
	l := s.l
	// Skip horizontal spaces and same-line block comments only.
	for !l.EOF() {
		if l.SkipSpaces() {
			continue
		}
		if l.Peek() == '/' && l.PeekAt(1) == '*' {
			beforeLine := l.Line()
			l.SkipBlockComment()
			if l.Line() > beforeLine {
				return false
			}
			continue
		}
		break
	}
	if l.EOF() {
		return false
	}

	ch := l.Peek()
	if ch == '"' || ch == '\'' {
		if ch == '"' {
			l.SkipDoubleQuoteString()
		} else {
			l.SkipSingleQuoteString()
		}
		afterStr := l.Save()
		l.SkipTrivia()
		if l.Peek() == '{' {
			l.SkipBalancedBrace()
			return true
		}
		if l.Peek() == ';' {
			l.Advance()
			return true
		}
		l.Restore(afterStr)
		return true
	}

	if isTSIdentStart(ch) {
		readIdent(l)
		for !l.EOF() {
			saved := l.Save()
			l.SkipTrivia()
			if l.Peek() == '.' {
				l.Advance()
				l.SkipTrivia()
				if isTSIdentStart(l.Peek()) {
					readIdent(l)
					continue
				}
			}
			l.Restore(saved)
			break
		}
		l.SkipTrivia()
		if l.Peek() == '{' {
			l.SkipBalancedBrace()
			return true
		}
	}

	return false
}

// findBodyBraceAfterParams scans after a parameter list ')' to locate the
// opening '{' of the function/method body while ignoring inline object types
// and generic type arguments inside a return type annotation.
// Returns (bracePos, true) with the lexer positioned at '{', or (0, false) if
// the declaration has no body (e.g. overload signature or abstract method).
func (s *tsScanner) findBodyBraceAfterParams() (int, bool) {
	l := s.l
	l.SkipTrivia()
	if l.Peek() == '{' {
		return l.Pos(), true
	}
	if l.Peek() == ';' || l.EOF() {
		if l.Peek() == ';' {
			l.Advance()
		}
		return 0, false
	}
	if l.Peek() != ':' {
		return 0, false
	}

	// Inside return type annotation.
	l.Advance() // consume ':'
	angleDepth := 0
	prevWasTypeEnd := false

	for !l.EOF() {
		// Track whether we cross a newline while at top-level of the return type.
		crossedNewline := false
		for !l.EOF() {
			if l.SkipSpaces() || l.SkipLineComment() || l.SkipBlockComment() {
				continue
			}
			if l.Peek() == '\n' {
				crossedNewline = true
				l.Advance()
				continue
			}
			break
		}
		if l.EOF() {
			return 0, false
		}

		ch := l.Peek()
		if angleDepth == 0 {
			if ch == ';' {
				l.Advance()
				return 0, false
			}
			if ch == '{' && prevWasTypeEnd {
				return l.Pos(), true
			}
			if crossedNewline && prevWasTypeEnd && !startsTypeContinuation(l) {
				// Semicolon-less overload signature followed by next declaration.
				return 0, false
			}
		}

		if l.SkipNonCode() {
			prevWasTypeEnd = true
			continue
		}

		switch ch {
		case '(':
			l.SkipBalancedDelim('(', ')')
			prevWasTypeEnd = true
		case '[':
			l.SkipBalancedDelim('[', ']')
			prevWasTypeEnd = true
		case '{':
			// Inline object type (either inside <...> or after ':', '|', '&', '=>', 'is').
			l.SkipBalancedBrace()
			prevWasTypeEnd = true
		case '<':
			angleDepth++
			l.Advance()
			prevWasTypeEnd = false
		case '>':
			if angleDepth > 0 {
				angleDepth--
			}
			l.Advance()
			prevWasTypeEnd = true
		case '=':
			if l.PeekAt(1) == '>' {
				// Function type arrow `=>` inside return type (do not decrement angleDepth).
				l.AdvanceN(2)
				prevWasTypeEnd = false
			} else {
				l.Advance()
				prevWasTypeEnd = false
			}
		case '|', '&', ',', '?', ':', '.':
			l.Advance()
			prevWasTypeEnd = false
		default:
			if isTSIdentStart(ch) {
				word := readIdent(l)
				switch word {
				case "is", "asserts", "extends", "keyof", "typeof", "infer", "readonly", "new", "unique":
					prevWasTypeEnd = false
				default:
					prevWasTypeEnd = true
				}
			} else {
				l.Advance()
				prevWasTypeEnd = false
			}
		}
	}
	return 0, false
}

// skipTypeUntilArrow advances through a return type annotation on an arrow
// function until a top-level '=>' is reached (positioned at '=>').
func (s *tsScanner) skipTypeUntilArrow() bool {
	l := s.l
	angleDepth := 0
	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			return false
		}
		ch := l.Peek()
		if angleDepth == 0 {
			if ch == '=' && l.PeekAt(1) == '>' {
				return true
			}
			if ch == ';' {
				return false
			}
		}
		if l.SkipNonCode() {
			continue
		}
		switch ch {
		case '(':
			l.SkipBalancedDelim('(', ')')
		case '[':
			l.SkipBalancedDelim('[', ']')
		case '{':
			l.SkipBalancedBrace()
		case '<':
			angleDepth++
			l.Advance()
		case '>':
			if angleDepth > 0 {
				angleDepth--
			}
			l.Advance()
		default:
			l.Advance()
		}
	}
	return false
}

// skipUntilTopLevelAssign skips a const type annotation until a top-level '='
// (not '==' or '=>'). Positioned at '=' on success.
func (s *tsScanner) skipUntilTopLevelAssign() bool {
	l := s.l
	angleDepth := 0
	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			return false
		}
		ch := l.Peek()
		if angleDepth == 0 {
			if ch == '=' && l.PeekAt(1) != '=' && l.PeekAt(1) != '>' {
				return true
			}
			if ch == ';' {
				l.Advance()
				return false
			}
		}
		if l.SkipNonCode() {
			continue
		}
		switch ch {
		case '(':
			l.SkipBalancedDelim('(', ')')
		case '[':
			l.SkipBalancedDelim('[', ']')
		case '{':
			l.SkipBalancedBrace()
		case '<':
			angleDepth++
			l.Advance()
		case '>':
			if angleDepth > 0 {
				angleDepth--
			}
			l.Advance()
		case '=':
			if l.PeekAt(1) == '>' {
				l.AdvanceN(2)
			} else {
				l.Advance()
			}
		default:
			l.Advance()
		}
	}
	return false
}

// findClassOrInterfaceBrace locates the opening '{' of a class or interface body,
// skipping type parameters <...>, extends/implements clauses, and any balanced
// delimiters within them.
func (s *tsScanner) findClassOrInterfaceBrace() (int, bool) {
	l := s.l
	angleDepth := 0
	for !l.EOF() {
		l.SkipTrivia()
		if l.EOF() {
			return 0, false
		}
		ch := l.Peek()
		if angleDepth == 0 {
			if ch == '{' {
				return l.Pos(), true
			}
			if ch == ';' {
				l.Advance()
				return 0, false
			}
		}
		if l.SkipNonCode() {
			continue
		}
		switch ch {
		case '(':
			l.SkipBalancedDelim('(', ')')
		case '[':
			l.SkipBalancedDelim('[', ']')
		case '{':
			l.SkipBalancedBrace()
		case '<':
			angleDepth++
			l.Advance()
		case '>':
			if angleDepth > 0 {
				angleDepth--
			}
			l.Advance()
		case '=':
			if l.PeekAt(1) == '>' {
				l.AdvanceN(2)
			} else {
				l.Advance()
			}
		default:
			l.Advance()
		}
	}
	return 0, false
}

// parseClassBody scans the body of a class (depth 1), extracting methods,
// constructors, getters, and setters while ignoring fields, overloads, and
// abstract methods. Expects the lexer to be positioned at the opening '{'.
func (s *tsScanner) parseClassBody() int {
	l := s.l
	startLine := l.Line()
	if l.Peek() != '{' {
		return startLine
	}
	l.Advance() // consume '{'

	decoratorStartLine := 0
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
		if ch == ';' {
			l.Advance()
			decoratorStartLine = 0
			continue
		}
		if ch == '@' {
			if decoratorStartLine == 0 {
				decoratorStartLine = l.Line()
			}
			s.skipDecorator()
			continue
		}

		memberStart := l.Save()
		mStartLine := memberStart.Line
		if decoratorStartLine > 0 {
			mStartLine = decoratorStartLine
		}
		decoratorStartLine = 0

		s.parseClassMember(memberStart, mStartLine)
		// Ensure progress on unexpected tokens to prevent infinite loops.
		if l.Pos() == memberStart.Pos && !l.EOF() {
			l.Advance()
		}
	}

	lastLine := l.Line()
	if l.Pos() > 0 && l.src[l.Pos()-1] == '\n' && lastLine > startLine {
		lastLine--
	}
	return lastLine
}

func (s *tsScanner) parseClassMember(memberStart LexerState, startLine int) {
	l := s.l
	isAbstractOrDeclare := false

	// Consume leading member modifiers while checking that the modifier itself
	// is not being used as the member name (e.g. `get() {}` or `async() {}`).
	for !l.EOF() {
		l.SkipTrivia()
		if !isTSIdentStart(l.Peek()) {
			break
		}
		modSaved := l.Save()
		word := readIdent(l)
		if !isClassMemberModifier(word) {
			l.Restore(modSaved)
			break
		}

		// Handle ES2022 `static { ... }` initialization block.
		afterMod := l.Save()
		l.SkipTrivia()
		if word == "static" && l.Peek() == '{' {
			l.SkipBalancedBrace()
			return
		}

		// If followed by '(', '<', '=', ':', ';', '?', '!', or '}', this word
		// is actually the member's own name, not a modifier.
		next := l.Peek()
		if next == '(' || next == '<' || next == '=' || next == ':' || next == ';' || next == '?' || next == '!' || next == '}' {
			l.Restore(modSaved)
			break
		}

		if word == "abstract" || word == "declare" {
			isAbstractOrDeclare = true
		}
		l.Restore(afterMod)
	}

	l.SkipTrivia()
	// Optional generator '*'
	if l.Peek() == '*' {
		l.Advance()
		l.SkipTrivia()
	}

	// Member name: `#ident`, `ident`, `[computed]`, or string literal.
	ch := l.Peek()
	switch {
	case ch == '#':
		l.Advance()
		readIdent(l)
	case isTSIdentStart(ch):
		readIdent(l)
	case ch == '[':
		l.SkipBalancedDelim('[', ']')
	case ch == '"':
		l.SkipDoubleQuoteString()
	case ch == '\'':
		l.SkipSingleQuoteString()
	default:
		s.skipClassMemberRemainder()
		return
	}

	l.SkipTrivia()
	// Optional method marker `?` (only if followed by `(` or `<`).
	if l.Peek() == '?' {
		afterQ := l.Save()
		l.Advance()
		l.SkipTrivia()
		if l.Peek() != '(' && l.Peek() != '<' {
			// Optional class field `prop?: Type`.
			l.Restore(afterQ)
			s.skipClassMemberRemainder()
			return
		}
	}

	// Optional generic type parameters `<...>`.
	if l.Peek() == '<' {
		if !skipAngleGroup(l) {
			s.skipClassMemberRemainder()
			return
		}
		l.SkipTrivia()
	}

	// Must have `(` to be a method/constructor/getter/setter.
	if l.Peek() != '(' {
		s.skipClassMemberRemainder()
		return
	}

	if _, _, ok := l.SkipBalancedDelim('(', ')'); !ok {
		return
	}

	bracePos, hasBody := s.findBodyBraceAfterParams()
	if !hasBody {
		return
	}

	sigBytes := l.Slice(memberStart.Pos, bracePos)
	_, endLine, _ := l.SkipBalancedBrace()
	if !isAbstractOrDeclare {
		s.addEntry(startLine, endLine, "method", string(sigBytes))
	}
}

func (s *tsScanner) skipClassMemberRemainder() {
	// Skip a class field (possibly with arrow function / object initializer)
	// or index signature, stopping before a closing '}' of the class body.
	l := s.l
	lastTok := ""
	for !l.EOF() {
		crossedNL := false
		for !l.EOF() {
			if l.SkipSpaces() || l.SkipLineComment() || l.SkipBlockComment() {
				continue
			}
			if l.Peek() == '\n' {
				crossedNL = true
				l.Advance()
				continue
			}
			break
		}
		if l.EOF() {
			return
		}
		ch := l.Peek()
		if ch == '}' {
			// Do not consume the enclosing class's closing brace.
			return
		}
		if ch == ';' {
			l.Advance()
			return
		}
		if crossedNL && !endsWithContinuation(lastTok) && !startsWithContinuation(l) {
			return
		}
		if l.SkipNonCode() {
			lastTok = "literal"
			continue
		}
		switch ch {
		case '(':
			l.SkipBalancedDelim('(', ')')
			lastTok = "group"
		case '[':
			l.SkipBalancedDelim('[', ']')
			lastTok = "group"
		case '{':
			l.SkipBalancedBrace()
			lastTok = "group"
		default:
			lastTok = readStatementToken(l)
		}
	}
}

// skipStatementEnd scans a statement (type alias or expression-body arrow
// function) to its end according to 03 §4.2 statement-termination rules.
// Returns (sigEndPos, endLine), where sigEndPos excludes any trailing ';'.
func (s *tsScanner) skipStatementEnd(initialLastTok string) (int, int) {
	l := s.l
	lastCodePos := l.Pos()
	lastCodeLine := l.Line()
	lastTok := initialLastTok

	for !l.EOF() {
		// Skip horizontal spaces and comments on the current line.
		crossedNewline := false
		nlSaved := l.Save()
		for !l.EOF() {
			if l.SkipSpaces() || l.SkipLineComment() {
				continue
			}
			if l.Peek() == '/' && l.PeekAt(1) == '*' {
				beforeLine := l.Line()
				l.SkipBlockComment()
				if l.Line() > beforeLine {
					crossedNewline = true
				}
				continue
			}
			if l.Peek() == '\n' {
				if !crossedNewline {
					nlSaved = l.Save()
					crossedNewline = true
				}
				l.Advance()
				continue
			}
			break
		}

		if l.EOF() {
			return lastCodePos, lastCodeLine
		}

		ch := l.Peek()
		if ch == ';' {
			endLine := l.Line()
			l.Advance()
			return lastCodePos, endLine
		}

		if crossedNewline {
			if !endsWithContinuation(lastTok) && !startsWithContinuation(l) {
				l.Restore(nlSaved)
				return lastCodePos, lastCodeLine
			}
		}

		if l.SkipNonCode() {
			lastCodePos = l.Pos()
			lastCodeLine = currentTokenEndLine(l)
			lastTok = "literal"
			continue
		}

		switch ch {
		case '(':
			_, endLine, _ := l.SkipBalancedDelim('(', ')')
			lastCodePos = l.Pos()
			lastCodeLine = endLine
			lastTok = "group"
		case '[':
			_, endLine, _ := l.SkipBalancedDelim('[', ']')
			lastCodePos = l.Pos()
			lastCodeLine = endLine
			lastTok = "group"
		case '{':
			_, endLine, _ := l.SkipBalancedBrace()
			lastCodePos = l.Pos()
			lastCodeLine = endLine
			lastTok = "group"
		default:
			tok := readStatementToken(l)
			lastCodePos = l.Pos()
			lastCodeLine = l.Line()
			lastTok = tok
		}
	}
	return lastCodePos, lastCodeLine
}

func currentTokenEndLine(l *Lexer) int {
	line := l.Line()
	if l.Pos() > 0 && l.src[l.Pos()-1] == '\n' && line > 1 {
		line--
	}
	return line
}

func readStatementToken(l *Lexer) string {
	ch := l.Peek()
	if isTSIdentStart(ch) {
		return readIdent(l)
	}
	if ch >= '0' && ch <= '9' {
		start := l.Pos()
		for !l.EOF() && (isTSIdentContinue(l.Peek()) || l.Peek() == '.') {
			l.Advance()
		}
		return string(l.Slice(start, l.Pos()))
	}
	// Multi-char operators.
	next := l.PeekAt(1)
	if (ch == '=' && next == '>') ||
		(ch == '?' && next == '.') ||
		(ch == '?' && next == '?') ||
		(ch == '&' && next == '&') ||
		(ch == '|' && next == '|') ||
		(ch == '=' && next == '=') ||
		(ch == '!' && next == '=') ||
		(ch == '<' && next == '=') ||
		(ch == '>' && next == '=') {
		l.AdvanceN(2)
		return string([]byte{ch, next})
	}
	l.Advance()
	return string(ch)
}

func endsWithContinuation(tok string) bool {
	switch tok {
	case "=", "|", "&", ",", "=>", "?", ":", ".", "?.", "+", "-", "*", "/", "%",
		"&&", "||", "??", "==", "!=", "<=", ">=", "<", ">",
		"extends", "is", "keyof", "typeof", "infer", "readonly", "as", "satisfies":
		return true
	default:
		return false
	}
}

func startsWithContinuation(l *Lexer) bool {
	ch := l.Peek()
	switch ch {
	case '|', '&', '?', ':', '.', '+', '-', '*', '/', '%', ',':
		return true
	case '=':
		return l.PeekAt(1) == '>' || l.PeekAt(1) == '='
	}
	if matchKeywordAt(l, "extends") || matchKeywordAt(l, "as") || matchKeywordAt(l, "satisfies") {
		return true
	}
	return false
}

func startsTypeContinuation(l *Lexer) bool {
	ch := l.Peek()
	switch ch {
	case '|', '&', '[', '<', '.', '?', ':':
		return true
	case '=':
		return l.PeekAt(1) == '>'
	}
	if matchKeywordAt(l, "extends") || matchKeywordAt(l, "is") {
		return true
	}
	return false
}

func skipAngleGroup(l *Lexer) bool {
	if l.Peek() != '<' {
		return false
	}
	saved := l.Save()
	l.Advance() // consume '<'
	depth := 1
	for !l.EOF() && depth > 0 {
		if l.SkipNonCode() {
			continue
		}
		ch := l.Peek()
		switch ch {
		case ';':
			l.Restore(saved)
			return false
		case '=':
			if l.PeekAt(1) == '>' {
				l.AdvanceN(2)
			} else {
				l.Advance()
			}
		case '(':
			l.SkipBalancedDelim('(', ')')
		case '[':
			l.SkipBalancedDelim('[', ']')
		case '{':
			l.SkipBalancedBrace()
		case '<':
			depth++
			l.Advance()
		case '>':
			depth--
			l.Advance()
		default:
			l.Advance()
		}
	}
	if depth != 0 {
		l.Restore(saved)
		return false
	}
	return true
}

func isClassMemberModifier(word string) bool {
	switch word {
	case "public", "private", "protected", "static", "async",
		"override", "readonly", "abstract", "declare", "get", "set":
		return true
	default:
		return false
	}
}

func readIdent(l *Lexer) string {
	if !isTSIdentStart(l.Peek()) {
		return ""
	}
	start := l.Pos()
	l.Advance()
	for !l.EOF() && isTSIdentContinue(l.Peek()) {
		l.Advance()
	}
	return string(l.Slice(start, l.Pos()))
}

func matchKeywordAt(l *Lexer, kw string) bool {
	if !l.HasPrefix(kw) {
		return false
	}
	next := l.PeekAt(len(kw))
	return !isTSIdentContinue(next)
}

func isTSIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$'
}

func isTSIdentContinue(b byte) bool {
	return isTSIdentStart(b) || (b >= '0' && b <= '9')
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
