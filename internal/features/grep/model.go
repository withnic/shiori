package grep

const (
	// DefaultLimit is the default maximum number of matches returned by grep.
	DefaultLimit = 50
	// MinLimit is the minimum allowed --limit value.
	MinLimit = 1
	// MaxLimit is the maximum allowed --limit value.
	MaxLimit = 200

	// DefaultMaxCols is the default maximum rune length per matched line.
	DefaultMaxCols = 200
	// MinMaxCols is the minimum allowed --max-cols value.
	MinMaxCols = 20
	// MaxMaxCols is the maximum allowed --max-cols value.
	MaxMaxCols = 1000

	// MinContext is the minimum allowed --context value for grep.
	MinContext = 0
	// MaxContext is the maximum allowed --context value for grep.
	MaxContext = 10

	// TruncatedSuffix is appended to matched lines exceeding MaxCols runes.
	TruncatedSuffix = "... [truncated]"
)

// GrepOptions configures a text search execution.
type GrepOptions struct {
	Pattern      string
	Path         string
	Limit        int
	MaxCols      int
	Context      int
	IncludeTests bool
}

// ContextLine represents a surrounding non-matched line attached to a GrepMatch.
type ContextLine struct {
	LineNum int
	Content string
}

// GrepMatch represents a single matching line in a repository file.
type GrepMatch struct {
	RelPath string
	LineNum int
	Content string
	Before  []ContextLine
	After   []ContextLine
}

// GrepResult holds matched lines and whether the search stopped at Limit.
type GrepResult struct {
	Matches       []GrepMatch
	ExcludedTests int
	Truncated     bool
}

// FileVisitor is invoked once per eligible file in deterministic POSIX path order.
// Returning cont=false stops iteration immediately.
type FileVisitor func(relPath string, data []byte) (cont bool, err error)
