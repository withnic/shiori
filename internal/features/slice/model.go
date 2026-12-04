package slice

const (
	// SmallFileMaxLines is the maximum total line count allowed for "all" without --force.
	SmallFileMaxLines = 80
	// MaxSliceLines is the maximum number of lines returned without --force.
	MaxSliceLines = 250
	// MaxLineRunes is the maximum rune count per output line before truncation.
	MaxLineRunes = 300
	// MinContext is the minimum allowed --context value.
	MinContext = 0
	// MaxContext is the maximum allowed --context value.
	MaxContext = 20
	// TruncatedSuffix is appended to lines exceeding MaxLineRunes.
	TruncatedSuffix = "... [truncated]"
)

// SliceRequest specifies a file and line range to extract.
type SliceRequest struct {
	File      string
	All       bool
	StartLine int
	EndLine   int
	Context   int
	Force     bool
}

// LineEntry represents a single extracted line with its 1-indexed line number.
type LineEntry struct {
	LineNum   int
	Content   string
	Truncated bool
}

// SliceResult holds the extracted lines and metadata for a sliced file.
type SliceResult struct {
	RelPath    string
	TotalLines int
	Lines      []LineEntry
}
