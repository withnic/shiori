package index

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Language identifies a supported source language in the symbol index.
type Language string

const (
	LangGo         Language = "go"
	LangTypeScript Language = "ts"
	LangJavaScript Language = "js"
	LangRust       Language = "rs"
)

// ManifestVersion is the current schema version of .shiori/manifest.json.
const ManifestVersion = 1

const (
	// MaxSignatureRunes is the maximum allowed rune length of a normalized signature.
	MaxSignatureRunes = 160
	// TruncatedSignatureHead is the prefix rune length before "..." when truncated.
	TruncatedSignatureHead = 157
)

// IsValidLanguage reports whether lang is a known indexed language.
func IsValidLanguage(lang Language) bool {
	switch lang {
	case LangGo, LangTypeScript, LangJavaScript, LangRust:
		return true
	default:
		return false
	}
}

// SymbolEntry represents a single indexed symbol coordinate and signature.
type SymbolEntry struct {
	RelPath    string   // POSIX relative path ("/" separated)
	StartLine  int      // 1-indexed start line
	EndLine    int      // 1-indexed end line
	TotalLines int      // total lines of the file
	Lang       Language // language identifier
	Kind       string   // symbol kind
	Signature  string   // normalized single-line signature (<= 160 runes)
}

// FileFingerprint stores change-detection metadata for a single file in manifest.json.
type FileFingerprint struct {
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	SizeBytes     int64  `json:"size_bytes"`
	HashPrefix    string `json:"hash_prefix"` // first 16 hex chars of SHA-256
	TotalLines    int    `json:"total_lines"`
	SymbolCount   int    `json:"symbol_count"`
}

// Manifest is the root structure persisted to .shiori/manifest.json.
type Manifest struct {
	Version   int                        `json:"version"`
	UpdatedAt string                     `json:"updated_at"` // RFC3339 UTC
	Files     map[string]FileFingerprint `json:"files"`
}

// FileStat holds minimal filesystem metadata collected during repository scanning.
type FileStat struct {
	RelPath       string // POSIX relative path ("/" separated)
	MtimeUnixNano int64
	SizeBytes     int64
}

// SyncOptions configures an index synchronization run.
type SyncOptions struct {
	Full   bool
	Staged bool
	Lazy   bool
}

// SyncReport summarizes the result of an index synchronization run.
type SyncReport struct {
	Added          int
	Updated        int
	Removed        int
	TotalFiles     int
	TotalSymbols   int
	LockTimedOut   bool
	StagedFallback bool
	Rebuilt        bool
	Warnings       []string
}

// SyncPlan summarizes pending index changes without acquiring locks or writing to disk.
type SyncPlan struct {
	Added        int
	Updated      int
	Removed      int
	MtimeUpdated int
	Rebuilt      bool
}

// HasChanges reports whether any index or manifest update is needed.
func (p SyncPlan) HasChanges() bool {
	return p.Rebuilt || p.Added > 0 || p.Updated > 0 || p.Removed > 0 || p.MtimeUpdated > 0
}

const (
	HookStatusInstalled = "installed"
	HookStatusUpdated   = "updated"
	HookStatusSkipped   = "skipped"
)

// InitOptions configures a repository initialization run.
type InitOptions struct {
	WithAgentRules bool
}

// InitReport summarizes the result of a repository initialization run.
type InitReport struct {
	TotalFiles            int
	TotalSymbols          int
	GitignoreUpdated      bool
	GitignoreSkipped      bool
	GitignoreManualNotice string
	HookStatus            string
	HookMessage           string
	HookManualNotice      string
	AgentRulesCreated     bool
	AgentRulesExisted     bool
	AgentRulesSnippet     string
	HookGuide             string
}

// NormalizeSignature collapses all whitespace runs (including newlines, CR, tabs)
// into single ASCII spaces, trims leading and trailing whitespace, and truncates
// to 157 runes + "..." if the normalized result exceeds 160 runes.
func NormalizeSignature(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if utf8.RuneCountInString(s) <= MaxSignatureRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == TruncatedSignatureHead {
			return s[:i] + "..."
		}
		count++
	}
	return s
}

// SortSymbols sorts entries deterministically in ascending order of
// RelPath, StartLine, EndLine, Kind, and Signature.
func SortSymbols(entries []SymbolEntry) {
	slices.SortFunc(entries, func(a, b SymbolEntry) int {
		return cmp.Or(
			cmp.Compare(a.RelPath, b.RelPath),
			cmp.Compare(a.StartLine, b.StartLine),
			cmp.Compare(a.EndLine, b.EndLine),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Signature, b.Signature),
		)
	})
}

// FormatSymbolLine formats a SymbolEntry as a single 4-column TSV line without trailing newline.
func FormatSymbolLine(e SymbolEntry) string {
	return fmt.Sprintf("%s:%d-%d (%dL)\t%s\t%s\t%s",
		e.RelPath, e.StartLine, e.EndLine, e.TotalLines, e.Lang, e.Kind, e.Signature)
}

var symbolLocRe = regexp.MustCompile(`^(.*):(\d+)-(\d+) \((\d+)L\)$`)

// ParseSymbolLine parses a single 4-column TSV line from .shiori/index.tsv.
// The location field is matched greedily from the right so rel_path values
// containing ":" or " (" round-trip safely.
func ParseSymbolLine(line string) (SymbolEntry, error) {
	if strings.ContainsAny(line, "\r\n") {
		return SymbolEntry{}, fmt.Errorf("invalid index line: contains newline")
	}
	fields := strings.Split(line, "\t")
	if len(fields) != 4 {
		return SymbolEntry{}, fmt.Errorf("invalid index line: expected 4 tab-separated fields, got %d", len(fields))
	}

	m := symbolLocRe.FindStringSubmatch(fields[0])
	if m == nil {
		return SymbolEntry{}, fmt.Errorf("invalid index location field: %q", fields[0])
	}

	relPath := m[1]
	if relPath == "" {
		return SymbolEntry{}, fmt.Errorf("invalid index location field: empty rel_path")
	}

	startLine, err := strconv.Atoi(m[2])
	if err != nil {
		return SymbolEntry{}, fmt.Errorf("invalid start_line %q: %w", m[2], err)
	}
	endLine, err := strconv.Atoi(m[3])
	if err != nil {
		return SymbolEntry{}, fmt.Errorf("invalid end_line %q: %w", m[3], err)
	}
	totalLines, err := strconv.Atoi(m[4])
	if err != nil {
		return SymbolEntry{}, fmt.Errorf("invalid total_lines %q: %w", m[4], err)
	}

	if startLine < 1 || startLine > endLine || endLine > totalLines {
		return SymbolEntry{}, fmt.Errorf("invalid line range %d-%d (%dL): must satisfy 1 <= start <= end <= total",
			startLine, endLine, totalLines)
	}

	lang := Language(fields[1])
	if !IsValidLanguage(lang) {
		return SymbolEntry{}, fmt.Errorf("unknown language %q", fields[1])
	}

	kind := fields[2]
	if kind == "" {
		return SymbolEntry{}, fmt.Errorf("invalid index line: empty kind")
	}

	return SymbolEntry{
		RelPath:    relPath,
		StartLine:  startLine,
		EndLine:    endLine,
		TotalLines: totalLines,
		Lang:       lang,
		Kind:       kind,
		Signature:  fields[3],
	}, nil
}
