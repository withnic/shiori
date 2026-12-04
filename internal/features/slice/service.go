package slice

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"shiori/internal/shared/apperr"
)

// Repository abstracts safe file reading for the slice service.
type Repository interface {
	ReadLines(userPath string) (relPath string, lines []string, err error)
}

// Service implements safe line-range extraction with clamping, context expansion,
// line-count guards, and per-line rune truncation.
type Service struct {
	repo Repository
}

// NewService constructs a slice Service backed by repo.
func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// ParseRange parses a slice range specification ("<start>-<end>" or "all").
func ParseRange(spec string) (all bool, start int, end int, err error) {
	if spec == "all" {
		return true, 0, 0, nil
	}
	parts := strings.Split(spec, "-")
	if len(parts) != 2 || !isASCIIUnsignedInt(parts[0]) || !isASCIIUnsignedInt(parts[1]) {
		return false, 0, 0, apperr.InvalidArgs(fmt.Sprintf("invalid line range %q: expected <start>-<end> or all", spec))
	}
	s, err := strconv.Atoi(parts[0])
	if err != nil {
		return false, 0, 0, apperr.InvalidArgs(fmt.Sprintf("invalid start line in %q: %v", spec, err))
	}
	e, err := strconv.Atoi(parts[1])
	if err != nil {
		return false, 0, 0, apperr.InvalidArgs(fmt.Sprintf("invalid end line in %q: %v", spec, err))
	}
	if s > e {
		return false, 0, 0, apperr.InvalidArgs(fmt.Sprintf("invalid line range %q: start (%d) > end (%d)", spec, s, e))
	}
	return false, s, e, nil
}

// ParseSpec parses a batch slice specification of the form "<file>:<start>-<end>"
// or "<file>:all", splitting on the last colon so paths containing colons still work.
func ParseSpec(spec string) (file string, all bool, start int, end int, err error) {
	idx := strings.LastIndex(spec, ":")
	if idx <= 0 || idx == len(spec)-1 {
		return "", false, 0, 0, apperr.InvalidArgs(fmt.Sprintf("invalid slice spec %q: expected <file>:<start>-<end> or <file>:all", spec))
	}
	file = spec[:idx]
	all, start, end, err = ParseRange(spec[idx+1:])
	if err != nil {
		return "", false, 0, 0, err
	}
	return file, all, start, end, nil
}

func isASCIIUnsignedInt(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Slice extracts the requested lines following the order defined in 02_data_modeling.md §3:
// validation -> clamping -> context expansion -> 250-line guard -> 300-rune truncation.
func (s *Service) Slice(req SliceRequest) (SliceResult, error) {
	if strings.TrimSpace(req.File) == "" {
		return SliceResult{}, apperr.InvalidArgs("file path must not be empty")
	}
	if req.Context < MinContext || req.Context > MaxContext {
		return SliceResult{}, apperr.InvalidArgs(fmt.Sprintf("--context must be between %d and %d, got %d", MinContext, MaxContext, req.Context))
	}
	if !req.All && req.StartLine > req.EndLine {
		return SliceResult{}, apperr.InvalidArgs(fmt.Sprintf("invalid line range: start (%d) > end (%d)", req.StartLine, req.EndLine))
	}

	relPath, lines, err := s.repo.ReadLines(req.File)
	if err != nil {
		return SliceResult{}, err
	}

	totalLines := len(lines)
	var start, end int

	if req.All {
		if totalLines == 0 {
			return SliceResult{
				RelPath:    relPath,
				TotalLines: 0,
			}, nil
		}
		if totalLines > SmallFileMaxLines && !req.Force {
			return SliceResult{}, apperr.SliceTooLarge(
				fmt.Sprintf("%s has %d lines (> %d); specify a narrower <start>-<end> range or pass --force",
					relPath, totalLines, SmallFileMaxLines),
			)
		}
		start = 1
		end = totalLines
	} else {
		start = req.StartLine
		end = req.EndLine

		if start < 1 {
			start = 1
		}
		if start > totalLines {
			return SliceResult{}, apperr.InvalidArgs(
				fmt.Sprintf("start line %d exceeds total lines (%d) of %s", start, totalLines, relPath),
			)
		}
		if end > totalLines {
			end = totalLines
		}
		if start > end {
			return SliceResult{}, apperr.InvalidArgs(
				fmt.Sprintf("invalid line range %d-%d after clamping for %s", req.StartLine, req.EndLine, relPath),
			)
		}

		// Context expansion.
		if req.Context > 0 {
			start = max(1, start-req.Context)
			end = min(totalLines, end+req.Context)
		}

		// 250-line guard.
		count := end - start + 1
		if count > MaxSliceLines && !req.Force {
			return SliceResult{}, apperr.SliceTooLarge(
				fmt.Sprintf("requested slice %d-%d (%d lines) exceeds %d-line limit; narrow the range or pass --force",
					start, end, count, MaxSliceLines),
			)
		}
	}

	out := make([]LineEntry, 0, end-start+1)
	for lineNum := start; lineNum <= end; lineNum++ {
		content, truncated := truncateRunes(lines[lineNum-1], MaxLineRunes)
		out = append(out, LineEntry{
			LineNum:   lineNum,
			Content:   content,
			Truncated: truncated,
		})
	}

	return SliceResult{
		RelPath:    relPath,
		TotalLines: totalLines,
		Lines:      out,
	}, nil
}

func truncateRunes(s string, maxRunes int) (string, bool) {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + TruncatedSuffix, true
		}
		count++
	}
	return s, false
}
