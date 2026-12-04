package find

import "shiori/internal/features/index"

const (
	// DefaultLimit is the default maximum number of symbol matches returned by find.
	DefaultLimit = 30
	// MinLimit is the minimum allowed --limit value.
	MinLimit = 1
	// MaxLimit is the maximum allowed --limit value.
	MaxLimit = 100
	// MaxRead is the maximum allowed --read value for inline code expansion.
	MaxRead = 10
	// DefaultReadMaxLines is the default per-symbol line cap when using find --read.
	DefaultReadMaxLines = 60
	// MaxReadMaxLines is the maximum allowed --max-lines value for find --read.
	MaxReadMaxLines = 250

	// StaleLockWarning is emitted when Lazy Sync times out waiting for the index lock.
	StaleLockWarning = "shiori: index is locked by another process; showing possibly stale results"
)

// FindOptions configures a symbol index search.
type FindOptions struct {
	Query        string
	Langs        []string
	Kinds        []string
	PathPrefix   string
	Limit        int
	NoSync       bool
	IncludeTests bool
}

// FindResult holds the matched symbol entries and metadata from a search.
type FindResult struct {
	Entries       []index.SymbolEntry
	TotalMatches  int
	ExcludedTests int
	Truncated     bool
	Warnings      []string
}

// OutlineResult holds all indexed symbols for a single repository file.
type OutlineResult struct {
	RelPath    string
	TotalLines int
	Entries    []index.SymbolEntry
	Warnings   []string
}

// ValidKinds lists all recognized symbol kinds across Go, TypeScript/JavaScript, and Rust.
var ValidKinds = []string{
	"func",
	"method",
	"struct",
	"interface",
	"type",
	"const",
	"var",
	"function",
	"class",
	"enum",
	"fn",
	"trait",
	"impl",
	"mod",
	"macro",
}

var validKindSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(ValidKinds))
	for _, k := range ValidKinds {
		m[k] = struct{}{}
	}
	return m
}()

// IsValidKind reports whether kind is a recognized symbol kind.
func IsValidKind(kind string) bool {
	_, ok := validKindSet[kind]
	return ok
}
