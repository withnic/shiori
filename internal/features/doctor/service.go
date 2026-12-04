package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
)

// Repository collects read-only environment and .shiori state for diagnostics.
type Repository interface {
	Collect(ctx context.Context) (Snapshot, error)
}

// SyncPlanner computes pending index changes without acquiring locks or writing to disk.
type SyncPlanner interface {
	Plan(ctx context.Context) (index.SyncPlan, error)
}

// Service evaluates repository and index health without modifying disk state.
type Service struct {
	repo    Repository
	planner SyncPlanner
}

// NewService constructs a doctor Service with the given Repository and SyncPlanner.
func NewService(repo Repository, planner SyncPlanner) *Service {
	return &Service{
		repo:    repo,
		planner: planner,
	}
}

// Diagnose runs all diagnostic checks and returns a DoctorReport with its exit code.
func (s *Service) Diagnose(ctx context.Context) (DoctorReport, error) {
	if err := ctx.Err(); err != nil {
		return DoctorReport{}, err
	}

	snap, err := s.repo.Collect(ctx)
	if err != nil {
		return DoctorReport{}, err
	}

	var report DoctorReport
	setExit := func(code int) {
		if code > report.ExitCode {
			report.ExitCode = code
		}
	}

	// 1. Repository root & Git status.
	switch {
	case snap.GitError != "":
		report.Items = append(report.Items, CheckItem{
			Name:   "repo",
			Status: StatusWarn,
			Detail: fmt.Sprintf("%s (git check failed: %s)", snap.RepoRoot, snap.GitError),
		})
	case snap.IsGit:
		report.Items = append(report.Items, CheckItem{
			Name:   "repo",
			Status: StatusOK,
			Detail: fmt.Sprintf("%s (git repository)", snap.RepoRoot),
		})
	default:
		report.Items = append(report.Items, CheckItem{
			Name:   "repo",
			Status: StatusOK,
			Detail: fmt.Sprintf("%s (non-git directory)", snap.RepoRoot),
		})
	}

	// 2. .shiori/ initialization and index/manifest integrity.
	indexHealthy := false
	if !snap.ShioriDirExists {
		report.Items = append(report.Items, CheckItem{
			Name:   "index",
			Status: StatusError,
			Detail: ".shiori/ not found; run 'shiori init'",
		})
		setExit(apperr.ExitNotFound)
	} else {
		item, ok := evaluateIndexState(snap)
		report.Items = append(report.Items, item)
		if ok {
			indexHealthy = true
		} else {
			setExit(apperr.ExitIOFailure)
		}
	}

	// 3. Stale/active lock check.
	switch {
	case !snap.ShioriDirExists:
		report.Items = append(report.Items, CheckItem{
			Name:   "lock",
			Status: StatusSkip,
			Detail: ".shiori/ not initialized",
		})
	case snap.LockExists:
		report.Items = append(report.Items, CheckItem{
			Name:   "lock",
			Status: StatusWarn,
			Detail: ".shiori/index.lock exists (active or stale lock)",
		})
	default:
		report.Items = append(report.Items, CheckItem{
			Name:   "lock",
			Status: StatusOK,
			Detail: "no lock file present",
		})
	}

	// 4. .gitignore registration check.
	report.Items = append(report.Items, evaluateGitignore(snap))

	// 5. Git pre-commit hook check.
	report.Items = append(report.Items, evaluateHook(snap))

	// 6. Unsynced files check (never called when uninitialized or index is corrupt).
	if !indexHealthy {
		report.Items = append(report.Items, CheckItem{
			Name:   "sync",
			Status: StatusSkip,
			Detail: "skipped (index not ready)",
		})
	} else if s.planner == nil {
		report.Items = append(report.Items, CheckItem{
			Name:   "sync",
			Status: StatusSkip,
			Detail: "sync planner unavailable",
		})
	} else {
		plan, planErr := s.planner.Plan(ctx)
		if planErr != nil {
			report.Items = append(report.Items, CheckItem{
				Name:   "sync",
				Status: StatusError,
				Detail: fmt.Sprintf("failed to check sync status: %v", planErr),
			})
			setExit(apperr.ExitIOFailure)
		} else {
			pending := plan.Added + plan.Updated + plan.Removed
			if pending > 0 {
				report.Items = append(report.Items, CheckItem{
					Name:   "sync",
					Status: StatusWarn,
					Detail: fmt.Sprintf("%d unsynced files (added=%d updated=%d removed=%d)",
						pending, plan.Added, plan.Updated, plan.Removed),
				})
			} else {
				report.Items = append(report.Items, CheckItem{
					Name:   "sync",
					Status: StatusOK,
					Detail: "up to date (0 unsynced files)",
				})
			}
		}
	}

	return report, nil
}

func evaluateIndexState(snap Snapshot) (CheckItem, bool) {
	if snap.IndexReadErr != "" {
		return CheckItem{
			Name:   "index",
			Status: StatusError,
			Detail: fmt.Sprintf("failed to read .shiori/index.tsv: %s", snap.IndexReadErr),
		}, false
	}
	if snap.ManifestReadErr != "" {
		return CheckItem{
			Name:   "index",
			Status: StatusError,
			Detail: fmt.Sprintf("failed to read .shiori/manifest.json: %s", snap.ManifestReadErr),
		}, false
	}
	if !snap.IndexExists || !snap.ManifestExists {
		var missing []string
		if !snap.IndexExists {
			missing = append(missing, "index.tsv")
		}
		if !snap.ManifestExists {
			missing = append(missing, "manifest.json")
		}
		return CheckItem{
			Name:   "index",
			Status: StatusError,
			Detail: fmt.Sprintf("missing %s in .shiori/; run 'shiori sync --full'", strings.Join(missing, ", ")),
		}, false
	}

	manifest, err := parseManifest(snap.ManifestData)
	if err != nil {
		return CheckItem{
			Name:   "index",
			Status: StatusError,
			Detail: fmt.Sprintf("manifest.json is invalid: %v", err),
		}, false
	}

	symbolCount, err := validateIndexTSV(snap.IndexData)
	if err != nil {
		return CheckItem{
			Name:   "index",
			Status: StatusError,
			Detail: fmt.Sprintf("index.tsv is corrupt: %v", err),
		}, false
	}

	return CheckItem{
		Name:   "index",
		Status: StatusOK,
		Detail: fmt.Sprintf("%d files, %d symbols (manifest v%d)", len(manifest.Files), symbolCount, manifest.Version),
	}, true
}

func parseManifest(data []byte) (index.Manifest, error) {
	var m index.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return index.Manifest{}, err
	}
	if m.Version != index.ManifestVersion {
		return index.Manifest{}, fmt.Errorf("unsupported version %d (expected %d)", m.Version, index.ManifestVersion)
	}
	if m.UpdatedAt == "" {
		return index.Manifest{}, errors.New("missing updated_at")
	}
	if _, err := time.Parse(time.RFC3339, m.UpdatedAt); err != nil {
		return index.Manifest{}, fmt.Errorf("invalid updated_at %q: %w", m.UpdatedAt, err)
	}
	if m.Files == nil {
		m.Files = make(map[string]index.FileFingerprint)
	}
	return m, nil
}

func validateIndexTSV(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	content := strings.TrimSuffix(string(data), "\n")
	if content == "" {
		return 0, nil
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if _, err := index.ParseSymbolLine(line); err != nil {
			return 0, fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	return len(lines), nil
}

func evaluateGitignore(snap Snapshot) CheckItem {
	if snap.GitignoreReadErr != "" {
		return CheckItem{
			Name:   "gitignore",
			Status: StatusWarn,
			Detail: fmt.Sprintf("could not read .gitignore: %s", snap.GitignoreReadErr),
		}
	}
	if snap.GitignoreIsSymlink {
		return CheckItem{
			Name:   "gitignore",
			Status: StatusWarn,
			Detail: ".gitignore is a symlink; verify .shiori/ is ignored manually",
		}
	}
	if !snap.GitignoreExists {
		return CheckItem{
			Name:   "gitignore",
			Status: StatusWarn,
			Detail: ".gitignore not found; add .shiori/",
		}
	}
	if hasShioriGitignoreEntry(snap.GitignoreData) {
		return CheckItem{
			Name:   "gitignore",
			Status: StatusOK,
			Detail: ".shiori/ is registered",
		}
	}
	return CheckItem{
		Name:   "gitignore",
		Status: StatusWarn,
		Detail: ".shiori/ not registered in .gitignore",
	}
}

func hasShioriGitignoreEntry(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimRight(line, "\r")
		switch trimmed {
		case ".shiori", ".shiori/", "/.shiori", "/.shiori/":
			return true
		}
	}
	return false
}

func evaluateHook(snap Snapshot) CheckItem {
	if !snap.IsGit {
		return CheckItem{
			Name:   "hook",
			Status: StatusSkip,
			Detail: "not a git repository",
		}
	}
	if snap.ConfiguredHooksPath != "" {
		return CheckItem{
			Name:   "hook",
			Status: StatusWarn,
			Detail: fmt.Sprintf("core.hooksPath is configured (%s); automatic hook registration is skipped", snap.ConfiguredHooksPath),
		}
	}
	if snap.PreCommitReadErr != "" {
		return CheckItem{
			Name:   "hook",
			Status: StatusWarn,
			Detail: fmt.Sprintf("could not read pre-commit hook: %s", snap.PreCommitReadErr),
		}
	}
	if snap.PreCommitIsSymlink {
		return CheckItem{
			Name:   "hook",
			Status: StatusWarn,
			Detail: "pre-commit hook is a symlink; verify shiori hook manually",
		}
	}
	if !snap.PreCommitExists {
		return CheckItem{
			Name:   "hook",
			Status: StatusWarn,
			Detail: "pre-commit hook not installed",
		}
	}
	if hasShioriHookMarker(snap.PreCommitData) {
		return CheckItem{
			Name:   "hook",
			Status: StatusOK,
			Detail: "pre-commit hook registered",
		}
	}
	return CheckItem{
		Name:   "hook",
		Status: StatusWarn,
		Detail: "shiori marker not found in pre-commit hook",
	}
}

func hasShioriHookMarker(data []byte) bool {
	startIdx := -1
	for i, line := range strings.Split(string(data), "\n") {
		clean := strings.TrimRight(line, "\r")
		if startIdx < 0 {
			if clean == index.HookMarkerStart {
				startIdx = i
			}
		} else if clean == index.HookMarkerEnd {
			return true
		}
	}
	return false
}
