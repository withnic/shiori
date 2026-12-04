package pathutil

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
)

// NormalizePOSIX converts backslashes to forward slashes and cleans the path
// into a canonical POSIX path.
func NormalizePOSIX(p string) string {
	replaced := strings.ReplaceAll(p, `\`, "/")
	return path.Clean(replaced)
}

// IsProtected reports whether any path segment of relPosix refers to a
// protected location (.git/, .shiori/, .env, .env.*) at any depth.
// Comparison is case-insensitive and ignores trailing dots and spaces on each
// segment to match Windows filesystem normalization.
func IsProtected(relPosix string) bool {
	if relPosix == "" {
		return false
	}
	normalized := strings.ReplaceAll(relPosix, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if isProtectedSegment(seg) {
			return true
		}
	}
	return false
}

func isProtectedSegment(seg string) bool {
	s := strings.ToLower(strings.TrimRight(seg, ". "))
	if s == ".git" || s == ".shiori" || s == ".env" || strings.HasPrefix(s, ".env.") {
		return true
	}
	return false
}

// ResolveRepoRoot resolves the repository root directory from workDir in the
// order defined by docs/design/02_data_modeling.md §1:
//  1. git rev-parse --show-toplevel
//  2. Nearest ancestor (starting at workDir) containing a .shiori/ directory or
//     a .git entry (directory or file, supporting worktrees/submodules)
//  3. workDir itself
//
// The resolved path is normalized via filepath.EvalSymlinks.
func ResolveRepoRoot(workDir string, gc *gitclient.Client) (string, error) {
	return resolveRepoRootWithCeiling(workDir, gc, "")
}

func resolveRepoRootWithCeiling(workDir string, gc *gitclient.Client, ceilingDir string) (string, error) {
	if workDir == "" {
		return "", apperr.InvalidArgs("working directory is empty")
	}
	absDir, err := filepath.Abs(workDir)
	if err != nil {
		return "", apperr.IOFailure("resolve working directory", err)
	}
	if gc == nil {
		gc = gitclient.New()
	}

	var absCeiling string
	if ceilingDir != "" {
		c, cErr := filepath.Abs(ceilingDir)
		if cErr != nil {
			return "", apperr.IOFailure("resolve ceiling directory", cErr)
		}
		absCeiling = filepath.Clean(c)
	}

	var root string
	if top, gitErr := gc.ShowToplevel(absDir); gitErr == nil && top != "" {
		root = top
	} else if found, ok := findMarkerAncestor(absDir, absCeiling); ok {
		root = found
	} else {
		root = absDir
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", apperr.IOFailure("resolve repository root symlinks", err)
	}
	return filepath.Clean(realRoot), nil
}

func findMarkerAncestor(startDir, ceilingDir string) (string, bool) {
	dir := filepath.Clean(startDir)
	for {
		shioriPath := filepath.Join(dir, ".shiori")
		if info, err := os.Stat(shioriPath); err == nil && info.IsDir() {
			return dir, true
		}
		gitPath := filepath.Join(dir, ".git")
		if _, err := os.Stat(gitPath); err == nil {
			return dir, true
		}
		if ceilingDir != "" && sameOSPath(dir, ceilingDir) {
			return "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func sameOSPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ResolveSafePath resolves userPath relative to repoRoot (accepting absolute
// paths inside repoRoot), enforces repository boundary and symlink confinement,
// rejects protected paths (.git/, .shiori/, .env, .env.*), and returns the
// resolved real OS path and POSIX relative path.
func ResolveSafePath(repoRoot, userPath string) (string, string, error) {
	if strings.TrimSpace(userPath) == "" || strings.ContainsRune(userPath, 0) {
		return "", "", apperr.InvalidArgs("invalid path")
	}

	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", "", apperr.IOFailure("resolve repository root", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", "", apperr.IOFailure("resolve repository root symlinks", err)
	}
	realRoot = filepath.Clean(realRoot)

	if runtime.GOOS == "windows" {
		if err := validateWindowsUserPath(realRoot, userPath); err != nil {
			return "", "", err
		}
	}

	var candidate string
	if isAbsoluteUserPath(userPath) {
		candidate = filepath.Clean(filepath.FromSlash(userPath))
	} else {
		candidate = filepath.Join(realRoot, filepath.FromSlash(userPath))
	}

	// 1. Pre-symlink boundary check.
	reqRelPosix, err := relWithinRoot(realRoot, candidate)
	if err != nil {
		return "", "", err
	}

	// 2. Pre-symlink protected path check.
	if IsProtected(reqRelPosix) {
		return "", "", apperr.InvalidArgs("access to protected path is denied: " + userPath)
	}

	// 3. Existence & symlink resolution.
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", apperr.NotFound("path not found: " + userPath)
		}
		return "", "", apperr.IOFailure("resolve path: "+userPath, err)
	}
	realTarget = filepath.Clean(realTarget)

	// 4. Post-symlink boundary check.
	realRelPosix, err := relWithinRoot(realRoot, realTarget)
	if err != nil {
		return "", "", err
	}

	// 5. Post-symlink protected path check.
	if IsProtected(realRelPosix) {
		return "", "", apperr.InvalidArgs("access to protected path is denied: " + userPath)
	}

	return realTarget, realRelPosix, nil
}

func isAbsoluteUserPath(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	if runtime.GOOS == "windows" {
		return strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/")
	}
	return false
}

func validateWindowsUserPath(realRoot, userPath string) error {
	// Reject UNC paths (\\server\share or //server/share).
	if strings.HasPrefix(userPath, `\\`) || strings.HasPrefix(userPath, "//") {
		return apperr.InvalidArgs("UNC paths are not allowed: " + userPath)
	}

	hasDrivePrefix := len(userPath) >= 2 && isASCIIAlpha(userPath[0]) && userPath[1] == ':'
	if hasDrivePrefix {
		// Reject drive-relative paths like "C:foo" or "C:".
		if len(userPath) == 2 || (userPath[2] != '\\' && userPath[2] != '/') {
			return apperr.InvalidArgs("drive-relative paths are not allowed: " + userPath)
		}
		// Reject alternate data streams (colons after the drive prefix).
		if strings.ContainsRune(userPath[2:], ':') {
			return apperr.InvalidArgs("alternate data streams are not allowed: " + userPath)
		}
		// Reject paths targeting a different drive.
		rootVol := filepath.VolumeName(realRoot)
		userVol := userPath[:2]
		if rootVol != "" && !strings.EqualFold(rootVol, userVol) {
			return apperr.InvalidArgs("path on different drive is not allowed: " + userPath)
		}
		return nil
	}

	// Reject any colon in non-drive-prefixed paths (e.g. main.go:stream).
	if strings.ContainsRune(userPath, ':') {
		return apperr.InvalidArgs("alternate data streams are not allowed: " + userPath)
	}

	// Reject rooted paths without drive letter (e.g. \Windows or /etc/passwd).
	if strings.HasPrefix(userPath, `\`) || strings.HasPrefix(userPath, "/") {
		return apperr.InvalidArgs("path escapes repository root: " + userPath)
	}

	return nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func relWithinRoot(realRoot, target string) (string, error) {
	cleanRoot := filepath.Clean(realRoot)
	cleanTarget := filepath.Clean(target)

	if runtime.GOOS == "windows" {
		rootVol := filepath.VolumeName(cleanRoot)
		targetVol := filepath.VolumeName(cleanTarget)
		if !strings.EqualFold(rootVol, targetVol) {
			return "", apperr.InvalidArgs("path escapes repository root")
		}
		rootParts := splitOSPath(strings.TrimPrefix(cleanRoot, rootVol))
		targetParts := splitOSPath(strings.TrimPrefix(cleanTarget, targetVol))
		if len(targetParts) < len(rootParts) {
			return "", apperr.InvalidArgs("path escapes repository root")
		}
		for i := range rootParts {
			if !strings.EqualFold(rootParts[i], targetParts[i]) {
				return "", apperr.InvalidArgs("path escapes repository root")
			}
		}
		rem := targetParts[len(rootParts):]
		if len(rem) == 0 {
			return ".", nil
		}
		return NormalizePOSIX(strings.Join(rem, "/")), nil
	}

	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return "", apperr.InvalidArgs("path escapes repository root")
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", apperr.InvalidArgs("path escapes repository root")
	}
	return NormalizePOSIX(rel), nil
}

func splitOSPath(p string) []string {
	raw := strings.Split(p, string(filepath.Separator))
	parts := make([]string, 0, len(raw))
	for _, s := range raw {
		if s == "" {
			continue
		}
		parts = append(parts, s)
	}
	return parts
}
