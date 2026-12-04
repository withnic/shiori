package index

// LexerOptions configures which language-specific lexical constructs are skipped
// by Lexer's common skipping and brace-matching helpers.
type LexerOptions struct {
	// NestedBlockComments enables Rust-style nested /* ... /* ... */ ... */ comments.
	NestedBlockComments bool
	// SingleQuoteStrings enables '...' string literal skipping (e.g. JS/TS).
	// Keep false for Rust where '\'' may start a lifetime ('a) or char literal ('{').
	SingleQuoteStrings bool
	// TemplateLiterals enables JS/TS `...${ ... }...` template literal skipping.
	TemplateLiterals bool
	// RustRawStrings enables Rust r"...", r#"..."#, br"...", br#"..."# raw strings.
	// Raw identifiers such as r#type are left untouched.
	RustRawStrings bool
	// CustomSkip is an optional language-specific hook invoked at the start of
	// SkipNonCode (and therefore inside SkipBalancedDelim / SkipBalancedBrace and
	// template literal interpolations). If it recognizes a construct at the current
	// position (e.g. JS regex literal, JSX element, Rust char/byte literal), it must
	// advance the lexer past the construct and return true.
	CustomSkip func(l *Lexer) bool
}

// LexerState is a lightweight position snapshot for lookahead and backtracking.
type LexerState struct {
	Pos  int
	Line int
}

// Lexer is a deterministic byte scanner that tracks byte offsets and 1-indexed
// line numbers (by counting '\n') and provides safe, non-panicking skipping for
// comments, strings, template literals, Rust raw strings, and balanced delimiters.
type Lexer struct {
	src  []byte
	pos  int
	line int
	opts LexerOptions
}

// NewLexer creates a Lexer over LF-normalized source bytes starting at offset 0, line 1.
func NewLexer(src []byte, opts LexerOptions) *Lexer {
	return &Lexer{
		src:  src,
		pos:  0,
		line: 1,
		opts: opts,
	}
}

// Pos returns the current byte offset.
func (l *Lexer) Pos() int {
	return l.pos
}

// Line returns the current 1-indexed line number.
func (l *Lexer) Line() int {
	return l.line
}

// Len returns the total byte length of the underlying source.
func (l *Lexer) Len() int {
	return len(l.src)
}

// EOF reports whether the lexer has reached the end of input.
func (l *Lexer) EOF() bool {
	return l.pos >= len(l.src)
}

// Peek returns the current byte without advancing, or 0 at EOF.
func (l *Lexer) Peek() byte {
	if l.pos >= len(l.src) {
		return 0
	}
	return l.src[l.pos]
}

// PeekAt returns the byte at pos+offset without advancing, or 0 if out of range.
func (l *Lexer) PeekAt(offset int) byte {
	idx := l.pos + offset
	if idx < 0 || idx >= len(l.src) {
		return 0
	}
	return l.src[idx]
}

// HasPrefix reports whether the unread source starts with s.
func (l *Lexer) HasPrefix(s string) bool {
	if l.pos+len(s) > len(l.src) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if l.src[l.pos+i] != s[i] {
			return false
		}
	}
	return true
}

// Slice returns a clamped sub-slice of the underlying source.
func (l *Lexer) Slice(start, end int) []byte {
	if start < 0 {
		start = 0
	}
	if end > len(l.src) {
		end = len(l.src)
	}
	if start >= end {
		return nil
	}
	return l.src[start:end]
}

// Save captures the current byte offset and line number.
func (l *Lexer) Save() LexerState {
	return LexerState{Pos: l.pos, Line: l.line}
}

// Restore rewinds or jumps the lexer to a previously saved state.
func (l *Lexer) Restore(st LexerState) {
	l.pos = st.Pos
	l.line = st.Line
}

// Advance consumes and returns the current byte, incrementing Line on '\n'.
// Returns 0 at EOF.
func (l *Lexer) Advance() byte {
	if l.pos >= len(l.src) {
		return 0
	}
	ch := l.src[l.pos]
	l.pos++
	if ch == '\n' {
		l.line++
	}
	return ch
}

// AdvanceN consumes up to n bytes, updating Line for every '\n' crossed.
func (l *Lexer) AdvanceN(n int) {
	for i := 0; i < n && l.pos < len(l.src); i++ {
		if l.src[l.pos] == '\n' {
			l.line++
		}
		l.pos++
	}
}

// SkipWhitespace consumes ASCII whitespace including newlines.
func (l *Lexer) SkipWhitespace() bool {
	start := l.pos
	for !l.EOF() {
		switch l.Peek() {
		case ' ', '\t', '\n', '\r':
			l.Advance()
		default:
			return l.pos > start
		}
	}
	return l.pos > start
}

// SkipSpaces consumes horizontal ASCII whitespace (' ', '\t', '\r') without crossing '\n'.
func (l *Lexer) SkipSpaces() bool {
	start := l.pos
	for !l.EOF() {
		switch l.Peek() {
		case ' ', '\t', '\r':
			l.Advance()
		default:
			return l.pos > start
		}
	}
	return l.pos > start
}

// SkipLineComment skips a "// ..." comment up to (but not consuming) '\n' or EOF.
func (l *Lexer) SkipLineComment() bool {
	if l.Peek() != '/' || l.PeekAt(1) != '/' {
		return false
	}
	l.AdvanceN(2)
	for !l.EOF() && l.Peek() != '\n' {
		l.Advance()
	}
	return true
}

// SkipBlockComment skips a "/* ... */" comment. When NestedBlockComments is enabled,
// nested "/* ... */" pairs are tracked to depth 0. Unclosed comments stop at EOF.
func (l *Lexer) SkipBlockComment() bool {
	if l.Peek() != '/' || l.PeekAt(1) != '*' {
		return false
	}
	l.AdvanceN(2)
	depth := 1
	for !l.EOF() && depth > 0 {
		if l.opts.NestedBlockComments && l.Peek() == '/' && l.PeekAt(1) == '*' {
			depth++
			l.AdvanceN(2)
			continue
		}
		if l.Peek() == '*' && l.PeekAt(1) == '/' {
			depth--
			l.AdvanceN(2)
			continue
		}
		l.Advance()
	}
	return true
}

// SkipDoubleQuoteString skips a "..." string literal with backslash escapes.
// Unclosed strings stop at EOF.
func (l *Lexer) SkipDoubleQuoteString() bool {
	return l.skipQuotedString('"')
}

// SkipSingleQuoteString skips a '...' string literal with backslash escapes.
// Unclosed strings stop at EOF.
func (l *Lexer) SkipSingleQuoteString() bool {
	return l.skipQuotedString('\'')
}

func (l *Lexer) skipQuotedString(quote byte) bool {
	if l.Peek() != quote {
		return false
	}
	l.Advance()
	for !l.EOF() {
		ch := l.Advance()
		if ch == '\\' {
			if !l.EOF() {
				l.Advance()
			}
			continue
		}
		if ch == quote {
			return true
		}
	}
	return true
}

// SkipTemplateLiteral skips a JS/TS template literal `...`, tracking nested
// `${ ... }` expression interpolations (including nested braces, comments,
// strings, and nested template literals). Unclosed literals stop at EOF.
func (l *Lexer) SkipTemplateLiteral() bool {
	if l.Peek() != '`' {
		return false
	}
	l.Advance()
	for !l.EOF() {
		ch := l.Peek()
		if ch == '\\' {
			l.Advance()
			if !l.EOF() {
				l.Advance()
			}
			continue
		}
		if ch == '`' {
			l.Advance()
			return true
		}
		if ch == '$' && l.PeekAt(1) == '{' {
			l.AdvanceN(2)
			l.skipTemplateExpr()
			continue
		}
		l.Advance()
	}
	return true
}

func (l *Lexer) skipTemplateExpr() {
	depth := 1
	for !l.EOF() && depth > 0 {
		if l.SkipNonCode() {
			continue
		}
		switch l.Peek() {
		case '{':
			depth++
			l.Advance()
		case '}':
			depth--
			l.Advance()
		default:
			l.Advance()
		}
	}
}

// SkipRustRawString skips a Rust raw string literal (r"...", r#"..."#, br"...", br#"..."#).
// Raw identifiers such as r#type (where '#' is not followed by '"') are not matched.
// Unclosed raw strings stop at EOF.
func (l *Lexer) SkipRustRawString() bool {
	if l.pos > 0 && isASCIIIdentContinue(l.src[l.pos-1]) {
		return false
	}
	offset := 0
	if l.Peek() == 'b' && l.PeekAt(1) == 'r' {
		offset = 2
	} else if l.Peek() == 'r' {
		offset = 1
	} else {
		return false
	}

	hashes := 0
	for l.PeekAt(offset+hashes) == '#' {
		hashes++
	}
	if l.PeekAt(offset+hashes) != '"' {
		return false
	}

	l.AdvanceN(offset + hashes + 1)
	for !l.EOF() {
		ch := l.Advance()
		if ch != '"' {
			continue
		}
		matched := true
		for i := 0; i < hashes; i++ {
			if l.PeekAt(i) != '#' {
				matched = false
				break
			}
		}
		if matched {
			l.AdvanceN(hashes)
			return true
		}
	}
	return true
}

// SkipNonCode attempts to skip one non-code construct (custom hook, comment, or
// string/template/raw literal) at the current position.
func (l *Lexer) SkipNonCode() bool {
	if l.opts.CustomSkip != nil && l.opts.CustomSkip(l) {
		return true
	}
	if l.SkipLineComment() {
		return true
	}
	if l.SkipBlockComment() {
		return true
	}
	if l.SkipDoubleQuoteString() {
		return true
	}
	if l.opts.SingleQuoteStrings && l.SkipSingleQuoteString() {
		return true
	}
	if l.opts.TemplateLiterals && l.SkipTemplateLiteral() {
		return true
	}
	if l.opts.RustRawStrings && l.SkipRustRawString() {
		return true
	}
	return false
}

// SkipTrivia skips any sequence of whitespace and comments (// and /* ... */).
func (l *Lexer) SkipTrivia() {
	for !l.EOF() {
		if l.SkipWhitespace() || l.SkipLineComment() || l.SkipBlockComment() {
			continue
		}
		break
	}
}

// SkipBalancedDelim skips from an opening delimiter (e.g. '{', '(', '[') to its
// matching closing delimiter while ignoring delimiters inside comments, strings,
// template literals, raw strings, and CustomSkip constructs.
// Returns (startLine, endLine, true) when matched, or (startLine, lastLine, false)
// if EOF is reached before closing (where startLine <= lastLine <= totalLines).
// Returns (0, 0, false) if Peek() != open.
func (l *Lexer) SkipBalancedDelim(open, close byte) (startLine int, endLine int, ok bool) {
	if l.Peek() != open {
		return 0, 0, false
	}
	startLine = l.line
	l.Advance()
	depth := 1
	for !l.EOF() && depth > 0 {
		if l.SkipNonCode() {
			continue
		}
		ch := l.Peek()
		if ch == open {
			depth++
			l.Advance()
		} else if ch == close {
			depth--
			endLine = l.line
			l.Advance()
		} else {
			l.Advance()
		}
	}
	if depth == 0 {
		return startLine, endLine, true
	}
	lastLine := l.line
	if l.pos > 0 && l.src[l.pos-1] == '\n' && lastLine > startLine {
		lastLine--
	}
	return startLine, lastLine, false
}

// SkipBalancedBrace skips from '{' to its matching '}', returning the 1-indexed
// start line, end line, and whether the closing brace was found before EOF.
func (l *Lexer) SkipBalancedBrace() (startLine int, endLine int, ok bool) {
	return l.SkipBalancedDelim('{', '}')
}

func isASCIIIdentContinue(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_'
}
