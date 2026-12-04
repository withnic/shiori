package find

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/ignore"
)

// IndexSource abstracts lazy synchronization and loading of symbol entries.
type IndexSource interface {
	Sync(ctx context.Context) error
	Load(ctx context.Context) ([]index.SymbolEntry, error)
}

// Service implements symbol coordinate searching with optional lazy sync and filtering.
type Service struct {
	source IndexSource
}

// NewService constructs a find Service backed by source.
func NewService(source IndexSource) *Service {
	return &Service{source: source}
}

// Find validates options, optionally runs Lazy Sync, loads the index, and returns
// matching entries in index sort order up to opts.Limit.
func (s *Service) Find(ctx context.Context, opts FindOptions) (FindResult, error) {
	matcher, err := CompileQuery(opts.Query)
	if err != nil {
		return FindResult{}, err
	}

	if opts.Limit < MinLimit || opts.Limit > MaxLimit {
		return FindResult{}, apperr.InvalidArgs(fmt.Sprintf("--limit must be between %d and %d, got %d", MinLimit, MaxLimit, opts.Limit))
	}

	langSet, err := parseLangFilter(opts.Langs)
	if err != nil {
		return FindResult{}, err
	}

	kindSet, err := parseKindFilter(opts.Kinds)
	if err != nil {
		return FindResult{}, err
	}

	pathPrefix, err := normalizePathPrefix(opts.PathPrefix)
	if err != nil {
		return FindResult{}, err
	}

	var result FindResult

	if !opts.NoSync {
		if err := s.source.Sync(ctx); err != nil {
			if isLockTimeout(err) {
				result.Warnings = append(result.Warnings, StaleLockWarning)
			} else {
				return FindResult{}, err
			}
		}
	}

	entries, err := s.source.Load(ctx)
	if err != nil {
		return FindResult{}, err
	}

	var sigMatches []index.SymbolEntry
	var otherMatches []index.SymbolEntry

	for _, entry := range entries {
		if len(langSet) > 0 {
			if _, ok := langSet[entry.Lang]; !ok {
				continue
			}
		}
		if len(kindSet) > 0 {
			if _, ok := kindSet[entry.Kind]; !ok {
				continue
			}
		}
		if pathPrefix != "" && !matchesPathPrefix(entry.RelPath, pathPrefix) {
			continue
		}
		if !matcher.Match(entry) {
			continue
		}
		if !opts.IncludeTests && IsTestFile(entry.RelPath) {
			result.ExcludedTests++
			continue
		}

		result.TotalMatches++
		if matcher.MatchesSignature(entry) {
			sigMatches = append(sigMatches, entry)
		} else {
			otherMatches = append(otherMatches, entry)
		}
	}

	if result.TotalMatches > 0 {
		capLen := min(result.TotalMatches, opts.Limit)
		result.Entries = make([]index.SymbolEntry, 0, capLen)
		for _, e := range sigMatches {
			if len(result.Entries) == opts.Limit {
				break
			}
			result.Entries = append(result.Entries, e)
		}
		for _, e := range otherMatches {
			if len(result.Entries) == opts.Limit {
				break
			}
			result.Entries = append(result.Entries, e)
		}
		result.Truncated = result.TotalMatches > opts.Limit
	}

	return result, nil
}

// Outline returns all indexed symbols for a single repository-relative file
// in line-number order (optionally running Lazy Sync first).
func (s *Service) Outline(ctx context.Context, rawFile string, noSync bool) (OutlineResult, error) {
	relPath, err := normalizePathPrefix(rawFile)
	if err != nil {
		return OutlineResult{}, err
	}
	if relPath == "" {
		return OutlineResult{}, apperr.InvalidArgs("outline requires a repository-relative file path")
	}

	var result OutlineResult
	result.RelPath = relPath

	if !noSync {
		if err := s.source.Sync(ctx); err != nil {
			if isLockTimeout(err) {
				result.Warnings = append(result.Warnings, StaleLockWarning)
			} else {
				return OutlineResult{}, err
			}
		}
	}

	entries, err := s.source.Load(ctx)
	if err != nil {
		return OutlineResult{}, err
	}

	for _, e := range entries {
		if e.RelPath != relPath {
			continue
		}
		if result.TotalLines == 0 {
			result.TotalLines = e.TotalLines
		}
		result.Entries = append(result.Entries, e)
	}

	if len(result.Entries) == 0 {
		return OutlineResult{}, apperr.NotFound(fmt.Sprintf("no indexed symbols found for %q (check path or run 'shiori sync')", relPath))
	}
	return result, nil
}

// IsTestFile reports whether a POSIX relative path points to a test file
// across Go, TypeScript/JavaScript, and Rust conventions.
func IsTestFile(relPath string) bool {
	return ignore.IsTestFile(relPath)
}

func parseLangFilter(langs []string) (map[index.Language]struct{}, error) {
	if len(langs) == 0 {
		return nil, nil
	}
	set := make(map[index.Language]struct{}, len(langs))
	for _, raw := range langs {
		lang := index.Language(strings.TrimSpace(raw))
		if !index.IsValidLanguage(lang) {
			return nil, apperr.InvalidArgs(fmt.Sprintf("unknown --lang value %q (valid: go, ts, js, rs)", raw))
		}
		set[lang] = struct{}{}
	}
	return set, nil
}

func parseKindFilter(kinds []string) (map[string]struct{}, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	set := make(map[string]struct{}, len(kinds))
	for _, raw := range kinds {
		k := strings.TrimSpace(raw)
		if !IsValidKind(k) {
			return nil, apperr.InvalidArgs(fmt.Sprintf("unknown --kind value %q (valid: %s)", raw, strings.Join(ValidKinds, ", ")))
		}
		set[k] = struct{}{}
	}
	return set, nil
}

func normalizePathPrefix(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	p := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(p, "/") || hasWindowsDrivePrefix(p) {
		return "", apperr.InvalidArgs(fmt.Sprintf("--path must be a relative path, got %q", raw))
	}
	cleaned := path.Clean(p)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", apperr.InvalidArgs(fmt.Sprintf("--path must not escape repository root, got %q", raw))
	}
	if cleaned == "." {
		return "", nil
	}
	return cleaned, nil
}

func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 2 {
		return false
	}
	b := p[0]
	isAlpha := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
	return isAlpha && p[1] == ':'
}

func matchesPathPrefix(relPath, prefix string) bool {
	return relPath == prefix || strings.HasPrefix(relPath, prefix+"/")
}

func isLockTimeout(err error) bool {
	var ae *apperr.AppError
	return errors.As(err, &ae) && ae.Code == apperr.CodeLockTimeout
}
