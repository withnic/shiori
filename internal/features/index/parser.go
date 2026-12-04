package index

import (
	"bytes"
	"path"
	"strings"
)

// LanguageParser extracts symbols from an in-memory source file.
// Implementations must be pure functions operating solely on src bytes (no disk I/O).
// It returns the extracted symbols and the total line count of the file.
type LanguageParser interface {
	Parse(relPath string, src []byte) ([]SymbolEntry, int)
}

// NormalizeLF converts CRLF ("\r\n") line endings to LF ("\n").
// Kept as a pure helper in Core to match osfs.NormalizeLF without importing osfs.
func NormalizeLF(src []byte) []byte {
	return bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
}

// CountLines returns the total number of lines after CRLF->LF normalization.
// Empty input (0 bytes) returns 0. A trailing newline does not add an extra line.
func CountLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	return countNormalizedLines(NormalizeLF(src))
}

func countNormalizedLines(norm []byte) int {
	if len(norm) == 0 {
		return 0
	}
	n := bytes.Count(norm, []byte{'\n'})
	if norm[len(norm)-1] != '\n' {
		n++
	}
	return n
}

// defaultExtToLang maps supported lowercase file extensions to their Language.
var defaultExtToLang = map[string]Language{
	".go":  LangGo,
	".ts":  LangTypeScript,
	".tsx": LangTypeScript,
	".mts": LangTypeScript,
	".cts": LangTypeScript,
	".js":  LangJavaScript,
	".jsx": LangJavaScript,
	".rs":  LangRust,
}

// ParserRegistry resolves file extensions to Language identifiers and LanguageParsers.
type ParserRegistry struct {
	extToLang map[string]Language
	parsers   map[Language]LanguageParser
}

// NewParserRegistry creates a ParserRegistry with all supported extensions configured
// and the built-in Go and TypeScript/JavaScript parsers registered.
// Additional language parsers (Rust) can be registered via Register.
func NewParserRegistry() *ParserRegistry {
	extMap := make(map[string]Language, len(defaultExtToLang))
	for ext, lang := range defaultExtToLang {
		extMap[ext] = lang
	}
	r := &ParserRegistry{
		extToLang: extMap,
		parsers:   make(map[Language]LanguageParser),
	}
	r.Register(LangGo, NewGoParser())
	tsParser := NewTSParser()
	r.Register(LangTypeScript, tsParser)
	r.Register(LangJavaScript, tsParser)
	return r
}

// Register binds a LanguageParser to a Language. Passing a nil parser removes it.
func (r *ParserRegistry) Register(lang Language, p LanguageParser) {
	if p == nil {
		delete(r.parsers, lang)
		return
	}
	r.parsers[lang] = p
}

// LanguageForPath returns the Language for the file extension of relPath, if supported.
func (r *ParserRegistry) LanguageForPath(relPath string) (Language, bool) {
	ext := strings.ToLower(path.Ext(relPath))
	lang, ok := r.extToLang[ext]
	return lang, ok
}

// Lookup returns the Language and registered LanguageParser for relPath.
// Returns ok=false if the extension is unsupported or no parser is registered for that language.
func (r *ParserRegistry) Lookup(relPath string) (Language, LanguageParser, bool) {
	lang, ok := r.LanguageForPath(relPath)
	if !ok {
		return "", nil, false
	}
	p, ok := r.parsers[lang]
	if !ok || p == nil {
		return lang, nil, false
	}
	return lang, p, true
}
