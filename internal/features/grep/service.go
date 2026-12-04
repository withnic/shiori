package grep

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/ignore"
)

// Repository abstracts safe, streaming file enumeration for grep.
type Repository interface {
	WalkFiles(ctx context.Context, userPath string, visit FileVisitor) error
}

// Service implements pure-Go repository text search with pattern validation,
// line-length truncation, and match-count capping.
type Service struct {
	repo Repository
}

// NewService constructs a grep Service backed by repo.
func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

type patternMatcher struct {
	isRegex bool
	re      *regexp.Regexp
	lower   string
}

func compilePattern(raw string) (*patternMatcher, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, apperr.InvalidArgs("pattern must not be empty")
	}
	if strings.HasPrefix(raw, "re:") {
		expr := raw[len("re:"):]
		if expr == "" {
			return nil, apperr.InvalidArgs("regular expression after 're:' must not be empty")
		}
		re, err := regexp.Compile("(?i)" + expr)
		if err != nil {
			return nil, apperr.InvalidArgs(fmt.Sprintf("invalid regular expression %q: %v", expr, err))
		}
		return &patternMatcher{
			isRegex: true,
			re:      re,
		}, nil
	}
	return &patternMatcher{
		lower: strings.ToLower(raw),
	}, nil
}

func (m *patternMatcher) match(line string) bool {
	if m.isRegex {
		return m.re.MatchString(line)
	}
	return strings.Contains(strings.ToLower(line), m.lower)
}

// Grep searches eligible repository files for opts.Pattern and returns up to
// opts.Limit matches, stopping as soon as Limit+1 matches are found.
func (s *Service) Grep(ctx context.Context, opts GrepOptions) (GrepResult, error) {
	if err := ctx.Err(); err != nil {
		return GrepResult{}, err
	}

	matcher, err := compilePattern(opts.Pattern)
	if err != nil {
		return GrepResult{}, err
	}

	if opts.Limit < MinLimit || opts.Limit > MaxLimit {
		return GrepResult{}, apperr.InvalidArgs(
			fmt.Sprintf("--limit must be between %d and %d, got %d", MinLimit, MaxLimit, opts.Limit),
		)
	}
	if opts.MaxCols < MinMaxCols || opts.MaxCols > MaxMaxCols {
		return GrepResult{}, apperr.InvalidArgs(
			fmt.Sprintf("--max-cols must be between %d and %d, got %d", MinMaxCols, MaxMaxCols, opts.MaxCols),
		)
	}
	if opts.Context < MinContext || opts.Context > MaxContext {
		return GrepResult{}, apperr.InvalidArgs(
			fmt.Sprintf("--context must be between %d and %d, got %d", MinContext, MaxContext, opts.Context),
		)
	}

	includeTests := opts.IncludeTests || (opts.Path != "" && ignore.IsTestFile(opts.Path))

	var result GrepResult
	err = s.repo.WalkFiles(ctx, opts.Path, func(relPath string, data []byte) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if len(data) == 0 {
			return true, nil
		}

		isTest := ignore.IsTestFile(relPath)
		lines := splitNormalizedLines(data)
		for i, line := range lines {
			if !matcher.match(line) {
				continue
			}
			if isTest && !includeTests {
				result.ExcludedTests++
				continue
			}
			if len(result.Matches) >= opts.Limit {
				result.Truncated = true
				return false, nil
			}
			m := GrepMatch{
				RelPath: relPath,
				LineNum: i + 1,
				Content: truncateRunes(line, opts.MaxCols),
			}
			if opts.Context > 0 {
				startBefore := max(0, i-opts.Context)
				for j := startBefore; j < i; j++ {
					m.Before = append(m.Before, ContextLine{
						LineNum: j + 1,
						Content: truncateRunes(lines[j], opts.MaxCols),
					})
				}
				endAfter := min(len(lines)-1, i+opts.Context)
				for j := i + 1; j <= endAfter; j++ {
					m.After = append(m.After, ContextLine{
						LineNum: j + 1,
						Content: truncateRunes(lines[j], opts.MaxCols),
					})
				}
			}
			result.Matches = append(result.Matches, m)
		}
		return true, nil
	})
	if err != nil {
		return GrepResult{}, err
	}
	return result, nil
}

func splitNormalizedLines(data []byte) []string {
	norm := strings.ReplaceAll(string(data), "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	return strings.Split(norm, "\n")
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + TruncatedSuffix
		}
		count++
	}
	return s
}
