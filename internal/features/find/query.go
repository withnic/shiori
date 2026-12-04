package find

import (
	"fmt"
	"regexp"
	"strings"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
)

// QueryMatcher evaluates whether a SymbolEntry matches a user query.
type QueryMatcher struct {
	isRegex bool
	re      *regexp.Regexp
	terms   []string
}

// CompileQuery parses a find query into a QueryMatcher.
// Queries starting with "re:" are compiled as case-insensitive Go regular expressions.
// All other queries are split on whitespace and matched as case-insensitive AND substrings.
func CompileQuery(raw string) (*QueryMatcher, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, apperr.InvalidArgs("query must not be empty")
	}

	if strings.HasPrefix(trimmed, "re:") {
		pattern := trimmed[len("re:"):]
		if pattern == "" {
			return nil, apperr.InvalidArgs("regular expression after 're:' must not be empty")
		}
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			return nil, apperr.InvalidArgs(fmt.Sprintf("invalid regular expression %q: %v", pattern, err))
		}
		return &QueryMatcher{
			isRegex: true,
			re:      re,
		}, nil
	}

	terms := strings.Fields(strings.ToLower(trimmed))
	return &QueryMatcher{
		terms: terms,
	}, nil
}

// Match reports whether entry matches the compiled query against
// "<rel_path>\t<kind>\t<signature>".
func (m *QueryMatcher) Match(entry index.SymbolEntry) bool {
	target := entry.RelPath + "\t" + entry.Kind + "\t" + entry.Signature
	if m.isRegex {
		return m.re.MatchString(target)
	}
	lower := strings.ToLower(target)
	for _, term := range m.terms {
		if !strings.Contains(lower, term) {
			return false
		}
	}
	return true
}

// MatchesSignature reports whether the compiled query matches entry.Signature
// directly, used to rank direct symbol-name/signature hits ahead of path-only hits.
func (m *QueryMatcher) MatchesSignature(entry index.SymbolEntry) bool {
	if m.isRegex {
		return m.re.MatchString(entry.Signature)
	}
	lower := strings.ToLower(entry.Signature)
	for _, term := range m.terms {
		if !strings.Contains(lower, term) {
			return false
		}
	}
	return true
}
