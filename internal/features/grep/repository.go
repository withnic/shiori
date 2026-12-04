package grep

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/ignore"
	"shiori/internal/shared/pathutil"
)

// FSRepository walks repository files safely without following symlinks,
// applying protected-path, .gitignore, noise, and abnormal-file filters.
type FSRepository struct {
	repoRoot string
}

// NewFSRepository constructs an FSRepository rooted at repoRoot.
func NewFSRepository(repoRoot string) *FSRepository {
	return &FSRepository{repoRoot: filepath.Clean(repoRoot)}
}

type fileCandidate struct {
	relPosix string
	fullPath string
}

// WalkFiles resolves userPath (or repoRoot when empty) with boundary and
// protection checks and supplies eligible file contents one file at a time
// in ascending POSIX path order.
func (r *FSRepository) WalkFiles(ctx context.Context, userPath string, visit FileVisitor) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	var targetPath string
	var targetRel string
	if userPath == "" {
		realRoot, err := filepath.EvalSymlinks(r.repoRoot)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return apperr.NotFound("repository root not found: " + r.repoRoot)
			}
			return apperr.IOFailure("resolve repository root", err)
		}
		targetPath = filepath.Clean(realRoot)
		targetRel = "."
	} else {
		realTarget, relPosix, err := pathutil.ResolveSafePath(r.repoRoot, userPath)
		if err != nil {
			return err
		}
		targetPath = realTarget
		targetRel = relPosix
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return apperr.NotFound("path not found: " + userPath)
		}
		return apperr.IOFailure("stat path "+userPath, err)
	}

	// Explicit file target: bypass .gitignore and standard noise rules,
	// while still enforcing protected-path (already checked) and abnormal-file filters.
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil
		}
		if strings.ContainsAny(targetRel, "\t\r\n") {
			return nil
		}
		if info.Size() <= 0 || info.Size() > ignore.MaxFileSizeBytes {
			return nil
		}
		data, readErr := os.ReadFile(targetPath)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				return apperr.NotFound("path not found: " + userPath)
			}
			return apperr.IOFailure("read file "+targetRel, readErr)
		}
		if ignore.IsAbnormalFile(int64(len(data)), data) {
			return nil
		}
		_, visitErr := visit(targetRel, data)
		return visitErr
	}

	// Directory target: load .gitignore rules from repoRoot and walk targetPath
	// without following symlinks.
	realRoot, err := filepath.EvalSymlinks(r.repoRoot)
	if err != nil {
		return apperr.IOFailure("resolve repository root", err)
	}
	realRoot = filepath.Clean(realRoot)

	matcher, err := ignore.LoadMatcher(realRoot)
	if err != nil {
		return err
	}

	var candidates []fileCandidate
	walkErr := filepath.WalkDir(targetPath, func(p string, d fs.DirEntry, entryErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entryErr != nil {
			if p == targetPath {
				return apperr.IOFailure("walk directory "+targetPath, entryErr)
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		// Never follow symlinks (files or directories).
		if p != targetPath && d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		rel, relErr := filepath.Rel(realRoot, p)
		if relErr != nil {
			return apperr.IOFailure("resolve relative path "+p, relErr)
		}
		relPosix := filepath.ToSlash(rel)

		if d.IsDir() {
			if p == realRoot || relPosix == "." {
				return nil
			}
			if pathutil.IsProtected(relPosix) || ignore.IsDefaultExcludedDir(d.Name()) || matcher.IsIgnored(relPosix, true) {
				return filepath.SkipDir
			}
			return nil
		}

		if strings.ContainsAny(relPosix, "\t\r\n") {
			return nil
		}
		if pathutil.IsProtected(relPosix) || matcher.IsIgnored(relPosix, false) {
			return nil
		}

		fi, fiErr := d.Info()
		if fiErr != nil {
			if errors.Is(fiErr, os.ErrNotExist) {
				return nil
			}
			return apperr.IOFailure("stat "+relPosix, fiErr)
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		if fi.Size() <= 0 || fi.Size() > ignore.MaxFileSizeBytes {
			return nil
		}

		candidates = append(candidates, fileCandidate{
			relPosix: relPosix,
			fullPath: p,
		})
		return nil
	})
	if walkErr != nil {
		return walkErr
	}

	slices.SortFunc(candidates, func(a, b fileCandidate) int {
		return cmp.Compare(a.relPosix, b.relPosix)
	})

	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, readErr := os.ReadFile(c.fullPath)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			return apperr.IOFailure("read file "+c.relPosix, readErr)
		}
		if ignore.IsAbnormalFile(int64(len(data)), data) {
			continue
		}
		cont, visitErr := visit(c.relPosix, data)
		if visitErr != nil {
			return visitErr
		}
		if !cont {
			break
		}
	}
	return nil
}
