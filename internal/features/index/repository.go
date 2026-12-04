package index

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
	"shiori/internal/shared/gitclient"
	"shiori/internal/shared/ignore"
	"shiori/internal/shared/osfs"
	"shiori/internal/shared/pathutil"
)

const (
	shioriDirName     = ".shiori"
	indexFileName     = "index.tsv"
	manifestFileName  = "manifest.json"
	lockFileName      = "index.lock"
	gitignoreFileName = ".gitignore"
	preCommitHookName = "pre-commit"
	agentRulesName    = "AGENTS.md"
)

// FSRepository implements Repository against the local filesystem and Git CLI.
type FSRepository struct {
	repoRoot string
	git      *gitclient.Client
	clock    clock.Clock
	sleeper  clock.Sleeper
	lstat    func(string) (os.FileInfo, error)
}

// NewFSRepository constructs an FSRepository rooted at repoRoot.
func NewFSRepository(repoRoot string, gc *gitclient.Client, clk clock.Clock, sleeper clock.Sleeper) *FSRepository {
	if gc == nil {
		gc = gitclient.New()
	}
	if clk == nil {
		clk = clock.RealClock{}
	}
	if sleeper == nil {
		sleeper = clock.RealSleeper{}
	}
	return &FSRepository{
		repoRoot: filepath.Clean(repoRoot),
		git:      gc,
		clock:    clk,
		sleeper:  sleeper,
		lstat:    os.Lstat,
	}
}

func (r *FSRepository) shioriDir() string {
	return filepath.Join(r.repoRoot, shioriDirName)
}

func (r *FSRepository) indexPath() string {
	return filepath.Join(r.shioriDir(), indexFileName)
}

func (r *FSRepository) manifestPath() string {
	return filepath.Join(r.shioriDir(), manifestFileName)
}

func (r *FSRepository) lockPath() string {
	return filepath.Join(r.shioriDir(), lockFileName)
}

// ShioriDirExists reports whether .shiori/ exists as a directory in the repository root.
func (r *FSRepository) ShioriDirExists() (bool, error) {
	info, err := os.Stat(r.shioriDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, apperr.IOFailure("stat "+r.shioriDir(), err)
	}
	return info.IsDir(), nil
}

// ScanFiles walks the repository root without following symlinks, applying default
// exclusions, root/subdirectory .gitignore rules, standard noise exclusions,
// supported extension filtering, and path control-character filtering.
func (r *FSRepository) ScanFiles(ctx context.Context) ([]FileStat, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	matcher, err := ignore.LoadMatcher(r.repoRoot)
	if err != nil {
		return nil, err
	}

	var files []FileStat
	walkErr := filepath.WalkDir(r.repoRoot, func(p string, d fs.DirEntry, entryErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entryErr != nil {
			if p == r.repoRoot {
				return apperr.IOFailure("walk repo root "+r.repoRoot, entryErr)
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if p == r.repoRoot {
			return nil
		}

		// Never follow symlinks (files or directories).
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		rel, relErr := filepath.Rel(r.repoRoot, p)
		if relErr != nil {
			return apperr.IOFailure("resolve relative path "+p, relErr)
		}
		relPosix := filepath.ToSlash(rel)

		if d.IsDir() {
			if ignore.IsDefaultExcludedDir(d.Name()) || matcher.IsIgnored(relPosix, true) {
				return filepath.SkipDir
			}
			return nil
		}

		if strings.ContainsAny(relPosix, "\t\r\n") {
			return nil
		}
		if matcher.IsIgnored(relPosix, false) {
			return nil
		}
		if !isSupportedExtension(relPosix) {
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil {
			// Skip only if the file disappeared concurrently during walk;
			// propagate other stat errors so Core does not silently drop
			// an unreadable file from the index as deleted.
			if errors.Is(infoErr, os.ErrNotExist) {
				return nil
			}
			return apperr.IOFailure("stat "+relPosix, infoErr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		files = append(files, FileStat{
			RelPath:       relPosix,
			MtimeUnixNano: info.ModTime().UnixNano(),
			SizeBytes:     info.Size(),
		})
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return files, nil
}

// StagedPaths returns POSIX relative paths of staged files via git diff --cached.
// When the repository is not a Git work tree or git is unavailable, it returns
// isGit=false with nil error so Core can decide on fallback behavior.
func (r *FSRepository) StagedPaths(ctx context.Context) ([]string, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	paths, err := r.git.StagedPaths(r.repoRoot)
	if err != nil {
		if gitclient.IsNotGit(err) {
			return nil, false, nil
		}
		return nil, false, apperr.IOFailure("list staged git paths", err)
	}
	return normalizeStagedPaths(paths), true, nil
}

// InspectFiles inspects specific POSIX relative paths without following symlinks,
// returning FileStat entries for existing regular files that are not ignored and
// have a supported extension.
func (r *FSRepository) InspectFiles(ctx context.Context, relPaths []string) ([]FileStat, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(relPaths) == 0 {
		return nil, nil
	}
	matcher, err := ignore.LoadMatcher(r.repoRoot)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(relPaths))
	var files []FileStat
	for _, raw := range relPaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.ContainsAny(raw, "\t\r\n") {
			continue
		}
		relPosix := normalizeRepoRel(raw)
		if relPosix == "" {
			continue
		}
		if _, dup := seen[relPosix]; dup {
			continue
		}
		seen[relPosix] = struct{}{}

		if matcher.IsIgnored(relPosix, false) {
			continue
		}
		if !isSupportedExtension(relPosix) {
			continue
		}

		info, ok, lstatErr := r.lstatNoSymlinkPath(relPosix)
		if lstatErr != nil {
			return nil, lstatErr
		}
		if !ok || !info.Mode().IsRegular() {
			continue
		}

		files = append(files, FileStat{
			RelPath:       relPosix,
			MtimeUnixNano: info.ModTime().UnixNano(),
			SizeBytes:     info.Size(),
		})
	}
	return files, nil
}

// lstatNoSymlinkPath verifies that no component along relPosix is a symlink and
// returns the FileInfo of the target file. Non-existent paths, symlinks, and
// paths whose intermediate component is not a directory are skipped (ok=false, err=nil);
// all other Lstat errors are returned as E_IO_FAILURE so callers do not silently
// treat unreadable files as deleted.
func (r *FSRepository) lstatNoSymlinkPath(relPosix string) (os.FileInfo, bool, error) {
	lstatFn := r.lstat
	if lstatFn == nil {
		lstatFn = os.Lstat
	}
	segs := strings.Split(relPosix, "/")
	cur := r.repoRoot
	var info os.FileInfo
	for i, seg := range segs {
		cur = filepath.Join(cur, seg)
		fi, err := lstatFn(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				return nil, false, nil
			}
			return nil, false, apperr.IOFailure("lstat "+relPosix, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, false, nil
		}
		if i < len(segs)-1 && !fi.IsDir() {
			return nil, false, nil
		}
		info = fi
	}
	return info, info != nil, nil
}

// ReadFile reads the full contents of a repository-relative POSIX path.
func (r *FSRepository) ReadFile(relPath string) ([]byte, error) {
	fullPath := filepath.Join(r.repoRoot, filepath.FromSlash(relPath))
	data, err := os.ReadFile(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, apperr.NotFound("file not found: " + relPath)
		}
		return nil, apperr.IOFailure("read file "+relPath, err)
	}
	return data, nil
}

// ReadIndex reads .shiori/index.tsv in a single os.ReadFile call.
func (r *FSRepository) ReadIndex() ([]byte, bool, error) {
	return readOptionalFile(r.indexPath())
}

// ReadManifest reads .shiori/manifest.json in a single os.ReadFile call.
func (r *FSRepository) ReadManifest() ([]byte, bool, error) {
	return readOptionalFile(r.manifestPath())
}

func readOptionalFile(p string) ([]byte, bool, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, apperr.IOFailure("read "+p, err)
	}
	return data, true, nil
}

// WriteIndex atomically writes .shiori/index.tsv.
func (r *FSRepository) WriteIndex(data []byte) error {
	return osfs.WriteFileAtomic(r.indexPath(), data, r.sleeper)
}

// WriteManifest atomically writes .shiori/manifest.json.
func (r *FSRepository) WriteManifest(data []byte) error {
	return osfs.WriteFileAtomic(r.manifestPath(), data, r.sleeper)
}

// AcquireLock acquires .shiori/index.lock using the injected Clock and Sleeper.
func (r *FSRepository) AcquireLock() (LockHandle, error) {
	return osfs.AcquireLock(r.lockPath(), r.clock, r.sleeper)
}

// EnsureShioriDir creates .shiori/ in the repository root if it does not exist.
func (r *FSRepository) EnsureShioriDir() error {
	if err := os.MkdirAll(r.shioriDir(), 0o755); err != nil {
		return apperr.IOFailure("create "+r.shioriDir(), err)
	}
	return nil
}

// ReadGitignore inspects and reads the root .gitignore file if it exists.
// Symlinks (including broken ones) are detected via Lstat without following them and
// reported with isSymlink=true so Core can skip modification safely.
func (r *FSRepository) ReadGitignore() ([]byte, bool, bool, error) {
	giPath := filepath.Join(r.repoRoot, gitignoreFileName)
	lstatFn := r.lstat
	if lstatFn == nil {
		lstatFn = os.Lstat
	}
	info, err := lstatFn(giPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, false, nil
		}
		return nil, false, false, apperr.IOFailure("lstat "+giPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, true, true, nil
	}
	data, exists, readErr := readOptionalFile(giPath)
	return data, exists, false, readErr
}

// WriteGitignore atomically writes the root .gitignore file.
// Newly created files are assigned mode 0644; existing regular files preserve their mode.
// Symlinks are never overwritten.
func (r *FSRepository) WriteGitignore(data []byte) error {
	giPath := filepath.Join(r.repoRoot, gitignoreFileName)
	lstatFn := r.lstat
	if lstatFn == nil {
		lstatFn = os.Lstat
	}
	perm := fs.FileMode(0o644)
	info, lstatErr := lstatFn(giPath)
	if lstatErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return apperr.IOFailure("refuse to overwrite symlink "+giPath, errors.New(".gitignore is a symlink"))
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return apperr.IOFailure("lstat "+giPath, lstatErr)
	}
	return osfs.WriteFileAtomicWithMode(giPath, data, perm, r.sleeper)
}

// GitHooksStatus checks whether the repository is a Git work tree and returns
// any configured core.hooksPath value.
func (r *FSRepository) GitHooksStatus(ctx context.Context) (bool, string, error) {
	if err := ctx.Err(); err != nil {
		return false, "", err
	}
	if _, err := r.git.HooksPath(r.repoRoot); err != nil {
		if gitclient.IsNotGit(err) {
			return false, "", nil
		}
		return false, "", apperr.IOFailure("resolve git hooks path", err)
	}
	configured, err := r.git.ConfiguredHooksPath(r.repoRoot)
	if err != nil {
		if gitclient.IsNotGit(err) {
			return false, "", nil
		}
		return false, "", apperr.IOFailure("read git core.hooksPath", err)
	}
	return true, configured, nil
}

// ReadPreCommitHook inspects and reads the pre-commit hook file from the Git hooks directory.
// Symlinks (including broken ones) are detected via Lstat without following them and
// reported with isSymlink=true so Core can skip modification safely.
func (r *FSRepository) ReadPreCommitHook(ctx context.Context) ([]byte, bool, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, false, err
	}
	hooksDir, err := r.git.HooksPath(r.repoRoot)
	if err != nil {
		return nil, false, false, apperr.IOFailure("resolve git hooks path", err)
	}
	hookPath := filepath.Join(hooksDir, preCommitHookName)
	lstatFn := r.lstat
	if lstatFn == nil {
		lstatFn = os.Lstat
	}
	info, err := lstatFn(hookPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, false, nil
		}
		return nil, false, false, apperr.IOFailure("lstat "+hookPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, true, true, nil
	}
	data, exists, readErr := readOptionalFile(hookPath)
	return data, exists, false, readErr
}

// WritePreCommitHook atomically writes the pre-commit hook file in the Git hooks directory.
// Newly created hooks are assigned mode 0755; existing regular hooks preserve their mode.
// Symlinks are never overwritten.
func (r *FSRepository) WritePreCommitHook(ctx context.Context, data []byte, createNew bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	hooksDir, err := r.git.HooksPath(r.repoRoot)
	if err != nil {
		return apperr.IOFailure("resolve git hooks path", err)
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return apperr.IOFailure("create hooks directory "+hooksDir, err)
	}
	hookPath := filepath.Join(hooksDir, preCommitHookName)
	lstatFn := r.lstat
	if lstatFn == nil {
		lstatFn = os.Lstat
	}
	perm := fs.FileMode(0o755)
	info, lstatErr := lstatFn(hookPath)
	if lstatErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return apperr.IOFailure("refuse to overwrite symlink "+hookPath, errors.New("pre-commit hook is a symlink"))
		}
		if !createNew {
			perm = info.Mode().Perm()
		}
	} else if !errors.Is(lstatErr, os.ErrNotExist) {
		return apperr.IOFailure("lstat "+hookPath, lstatErr)
	}
	return osfs.WriteFileAtomicWithMode(hookPath, data, perm, r.sleeper)
}

// CreateAgentRulesIfNotExist creates AGENTS.md exclusively using O_CREATE|O_EXCL.
// If AGENTS.md already exists, it is left untouched and created is false.
func (r *FSRepository) CreateAgentRulesIfNotExist(data []byte) (bool, error) {
	p := filepath.Join(r.repoRoot, agentRulesName)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, apperr.IOFailure("create "+p, err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return false, apperr.IOFailure("write "+p, writeErr)
	}
	if closeErr != nil {
		return false, apperr.IOFailure("close "+p, closeErr)
	}
	return true, nil
}

func isSupportedExtension(relPosix string) bool {
	ext := strings.ToLower(path.Ext(relPosix))
	_, ok := defaultExtToLang[ext]
	return ok
}

func normalizeStagedPaths(paths []string) []string {
	normalized := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		if strings.ContainsAny(raw, "\t\r\n") {
			continue
		}
		norm := normalizeRepoRel(raw)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		normalized = append(normalized, norm)
	}
	return normalized
}

func normalizeRepoRel(raw string) string {
	if raw == "" {
		return ""
	}
	norm := pathutil.NormalizePOSIX(raw)
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "/")
	if norm == "" || norm == "." || norm == ".." || strings.HasPrefix(norm, "../") {
		return ""
	}
	return norm
}
