package slice

import (
	"errors"
	"os"
	"strings"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/ignore"
	"shiori/internal/shared/osfs"
	"shiori/internal/shared/pathutil"
)

// FSRepository reads repository files with path boundary and protection checks.
type FSRepository struct {
	repoRoot string
}

// NewFSRepository creates a filesystem-backed slice repository rooted at repoRoot.
func NewFSRepository(repoRoot string) *FSRepository {
	return &FSRepository{repoRoot: repoRoot}
}

// ReadLines resolves userPath safely relative to repoRoot, verifies it is a readable
// non-binary regular file, and returns its POSIX relative path and CRLF-normalized lines.
func (r *FSRepository) ReadLines(userPath string) (string, []string, error) {
	realTarget, relPosix, err := pathutil.ResolveSafePath(r.repoRoot, userPath)
	if err != nil {
		return "", nil, err
	}

	info, err := os.Stat(realTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, apperr.NotFound("file not found: " + userPath)
		}
		return "", nil, apperr.IOFailure("stat file "+userPath, err)
	}
	if info.IsDir() {
		return "", nil, apperr.InvalidArgs("target path is a directory: " + userPath)
	}

	data, err := os.ReadFile(realTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, apperr.NotFound("file not found: " + userPath)
		}
		return "", nil, apperr.IOFailure("read file "+userPath, err)
	}

	if ignore.IsBinary(data) {
		return "", nil, apperr.InvalidArgs("cannot slice binary file: " + userPath)
	}

	if len(data) == 0 {
		return relPosix, nil, nil
	}

	norm := osfs.NormalizeLFString(string(data))
	norm = strings.TrimSuffix(norm, "\n")
	lines := strings.Split(norm, "\n")
	return relPosix, lines, nil
}
