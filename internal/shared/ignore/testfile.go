package ignore

import (
	"path"
	"strings"
)

// IsTestFile reports whether a POSIX relative path points to a test file
// across Go, TypeScript/JavaScript, and Rust conventions.
func IsTestFile(relPath string) bool {
	lower := strings.ToLower(strings.ReplaceAll(relPath, `\`, "/"))
	base := path.Base(lower)

	// Go test files.
	if strings.HasSuffix(base, "_test.go") {
		return true
	}
	// Rust test files or integration tests directory.
	if strings.HasSuffix(base, "_test.rs") || strings.HasPrefix(lower, "tests/") || strings.Contains(lower, "/tests/") {
		return true
	}
	// TypeScript / JavaScript test files or __tests__ directory.
	if strings.HasPrefix(lower, "__tests__/") || strings.Contains(lower, "/__tests__/") {
		return true
	}
	for _, suffix := range []string{
		".test.ts", ".test.tsx", ".test.js", ".test.jsx", ".test.mts", ".test.cts",
		".spec.ts", ".spec.tsx", ".spec.js", ".spec.jsx", ".spec.mts", ".spec.cts",
	} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}
