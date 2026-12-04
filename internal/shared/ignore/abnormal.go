package ignore

import (
	"bytes"
	"unicode/utf8"
)

const (
	// MaxFileSizeBytes is the maximum file size (1 MiB) eligible for indexing and grep.
	MaxFileSizeBytes int64 = 1_048_576
	// MinifiedSampleLines is the number of leading lines inspected for minified detection.
	MinifiedSampleLines = 5
	// MaxMinifiedAvgRunes is the maximum allowed average rune count per line for non-minified files.
	MaxMinifiedAvgRunes = 500
)

// IsBinary reports whether sample contains a NUL byte (0x00).
func IsBinary(sample []byte) bool {
	return bytes.IndexByte(sample, 0) >= 0
}

// IsMinified reports whether the average rune count of the first 5 lines
// (or all lines if fewer than 5) exceeds 500 runes.
// CRLF is normalized to LF and a trailing LF does not add an empty line.
func IsMinified(sample []byte) bool {
	if len(sample) == 0 {
		return false
	}
	norm := bytes.ReplaceAll(sample, []byte("\r\n"), []byte("\n"))
	if len(norm) == 0 {
		return false
	}
	if norm[len(norm)-1] == '\n' {
		norm = norm[:len(norm)-1]
	}

	lines := bytes.SplitN(norm, []byte{'\n'}, MinifiedSampleLines+1)
	if len(lines) > MinifiedSampleLines {
		lines = lines[:MinifiedSampleLines]
	}
	if len(lines) == 0 {
		return false
	}

	totalRunes := 0
	for _, line := range lines {
		totalRunes += utf8.RuneCount(line)
	}
	return totalRunes > MaxMinifiedAvgRunes*len(lines)
}

// IsAbnormalFile reports whether a file should be skipped because it is empty,
// larger than 1 MiB, binary (contains NUL), or minified.
func IsAbnormalFile(sizeBytes int64, sample []byte) bool {
	if sizeBytes <= 0 || sizeBytes > MaxFileSizeBytes {
		return true
	}
	if IsBinary(sample) {
		return true
	}
	return IsMinified(sample)
}
