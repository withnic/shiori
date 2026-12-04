package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"shiori/internal/shared/gitclient"
)

// FSRepository collects read-only repository, .shiori/, .gitignore, and Git hook
// state from the local filesystem. It never writes to disk.
type FSRepository struct {
	repoRoot string
	git      *gitclient.Client
}

// NewFSRepository constructs an FSRepository rooted at repoRoot.
func NewFSRepository(repoRoot string, gc *gitclient.Client) *FSRepository {
	if gc == nil {
		gc = gitclient.New()
	}
	return &FSRepository{
		repoRoot: filepath.Clean(repoRoot),
		git:      gc,
	}
}

// Collect gathers a read-only Snapshot of the repository and .shiori state.
func (r *FSRepository) Collect(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}

	snap := Snapshot{
		RepoRoot: r.repoRoot,
	}

	// .shiori/ directory and files.
	shioriDir := filepath.Join(r.repoRoot, ".shiori")
	if info, err := os.Stat(shioriDir); err == nil && info.IsDir() {
		snap.ShioriDirExists = true

		indexPath := filepath.Join(shioriDir, "index.tsv")
		if data, exists, readErr := readOptional(indexPath); readErr != nil {
			snap.IndexReadErr = readErr.Error()
		} else {
			snap.IndexExists = exists
			snap.IndexData = data
		}

		manifestPath := filepath.Join(shioriDir, "manifest.json")
		if data, exists, readErr := readOptional(manifestPath); readErr != nil {
			snap.ManifestReadErr = readErr.Error()
		} else {
			snap.ManifestExists = exists
			snap.ManifestData = data
		}

		lockPath := filepath.Join(shioriDir, "index.lock")
		if _, err := os.Lstat(lockPath); err == nil {
			snap.LockExists = true
		} else if !errors.Is(err, os.ErrNotExist) {
			snap.LockExists = true
		}
	}

	// Root .gitignore (detect symlinks without following).
	giPath := filepath.Join(r.repoRoot, ".gitignore")
	if info, err := os.Lstat(giPath); err == nil {
		snap.GitignoreExists = true
		if info.Mode()&os.ModeSymlink != 0 {
			snap.GitignoreIsSymlink = true
		} else if data, readErr := os.ReadFile(giPath); readErr != nil {
			snap.GitignoreReadErr = readErr.Error()
		} else {
			snap.GitignoreData = data
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		snap.GitignoreReadErr = err.Error()
	}

	// Git environment and hooks.
	hooksDir, err := r.git.HooksPath(r.repoRoot)
	if err != nil {
		if !gitclient.IsNotGit(err) {
			snap.GitError = err.Error()
		}
		return snap, nil
	}

	snap.IsGit = true
	snap.HooksDir = hooksDir

	configured, cfgErr := r.git.ConfiguredHooksPath(r.repoRoot)
	if cfgErr != nil {
		if !gitclient.IsNotGit(cfgErr) {
			snap.GitError = cfgErr.Error()
		}
		return snap, nil
	}
	snap.ConfiguredHooksPath = configured
	if configured != "" {
		return snap, nil
	}

	preCommitPath := filepath.Join(hooksDir, "pre-commit")
	if info, err := os.Lstat(preCommitPath); err == nil {
		snap.PreCommitExists = true
		if info.Mode()&os.ModeSymlink != 0 {
			snap.PreCommitIsSymlink = true
		} else if data, readErr := os.ReadFile(preCommitPath); readErr != nil {
			snap.PreCommitReadErr = readErr.Error()
		} else {
			snap.PreCommitData = data
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		snap.PreCommitReadErr = err.Error()
	}

	return snap, nil
}

func readOptional(p string) ([]byte, bool, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}
