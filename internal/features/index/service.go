package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
	"shiori/internal/shared/ignore"
)

const racyWindow = 2 * time.Second

// LockHandle represents an acquired exclusive index lock.
type LockHandle interface {
	Release() error
}

// Repository abstracts filesystem and Git I/O required by SyncService.
type Repository interface {
	ShioriDirExists() (bool, error)
	ScanFiles(ctx context.Context) ([]FileStat, error)
	StagedPaths(ctx context.Context) (paths []string, isGit bool, err error)
	InspectFiles(ctx context.Context, relPaths []string) ([]FileStat, error)
	ReadFile(relPath string) ([]byte, error)
	ReadIndex() (data []byte, exists bool, err error)
	ReadManifest() (data []byte, exists bool, err error)
	WriteIndex(data []byte) error
	WriteManifest(data []byte) error
	AcquireLock() (LockHandle, error)
}

// SyncService implements incremental and full symbol index synchronization,
// read-only change planning, and index loading.
type SyncService struct {
	repo     Repository
	registry *ParserRegistry
	clock    clock.Clock
}

// NewSyncService constructs a SyncService with the given Repository, ParserRegistry, and Clock.
func NewSyncService(repo Repository, registry *ParserRegistry, clk clock.Clock) *SyncService {
	if registry == nil {
		registry = NewParserRegistry()
	}
	if clk == nil {
		clk = clock.RealClock{}
	}
	return &SyncService{
		repo:     repo,
		registry: registry,
		clock:    clk,
	}
}

// Sync synchronizes .shiori/index.tsv and .shiori/manifest.json according to opts.
func (s *SyncService) Sync(ctx context.Context, opts SyncOptions) (report SyncReport, retErr error) {
	// Step 0: Verify initialization.
	exists, err := s.repo.ShioriDirExists()
	if err != nil {
		return SyncReport{}, err
	}
	if !exists {
		return SyncReport{}, apperr.NotFound(".shiori/ not found; run 'shiori init' first")
	}

	manifest, entries, rebuildWarn, err := s.loadState()
	if err != nil {
		return SyncReport{}, err
	}

	rebuilt := rebuildWarn != ""
	fullMode := opts.Full || rebuilt
	stagedMode := opts.Staged && !fullMode
	if rebuilt {
		report.Rebuilt = true
		report.Warnings = append(report.Warnings, rebuildWarn)
	}

	// Step 1: Enumerate target files.
	var scanned []FileStat
	var stagedSet map[string]struct{}

	if stagedMode {
		stagedPaths, isGit, stagedErr := s.repo.StagedPaths(ctx)
		if stagedErr != nil {
			return SyncReport{}, stagedErr
		}
		if !isGit {
			stagedMode = false
			report.StagedFallback = true
			report.Warnings = append(report.Warnings, "shiori: not a git repository; falling back to normal incremental sync")
		} else {
			stagedSet = buildStagedSet(stagedPaths)
			if len(stagedPaths) > 0 {
				scanned, err = s.repo.InspectFiles(ctx, stagedPaths)
				if err != nil {
					return SyncReport{}, err
				}
			}
		}
	}
	if !stagedMode {
		scanned, err = s.repo.ScanFiles(ctx)
		if err != nil {
			return SyncReport{}, err
		}
	}

	cache := make(map[string]*cachedFile)

	// Steps 2-6: Initial change detection (without lock).
	plan, err := s.evaluatePlan(manifest, scanned, fullMode, stagedMode, stagedSet, rebuilt, cache)
	if err != nil {
		return SyncReport{}, err
	}

	if !plan.summary.HasChanges() {
		report.TotalFiles = len(manifest.Files)
		report.TotalSymbols = len(entries)
		return report, nil
	}

	// Step 7: Double-Checked Locking.
	lock, err := s.repo.AcquireLock()
	if err != nil {
		if opts.Lazy && isLockTimeout(err) {
			report.LockTimedOut = true
			report.TotalFiles = len(manifest.Files)
			report.TotalSymbols = len(entries)
			report.Warnings = append(report.Warnings, "shiori: index is locked by another process; showing possibly stale results")
			return report, nil
		}
		return SyncReport{}, err
	}
	defer func() {
		if relErr := lock.Release(); relErr != nil && retErr == nil {
			retErr = relErr
		}
	}()

	// Re-read manifest.json and index.tsv under the lock.
	reloadedManifest, reloadedEntries, reloadedWarn, err := s.loadState()
	if err != nil {
		return SyncReport{}, err
	}

	reloadedRebuilt := reloadedWarn != ""
	if reloadedRebuilt {
		if !rebuilt {
			report.Warnings = append(report.Warnings, reloadedWarn)
		}
		rebuilt = true
		report.Rebuilt = true
		fullMode = true
		if stagedMode {
			stagedMode = false
			stagedSet = nil
			scanned, err = s.repo.ScanFiles(ctx)
			if err != nil {
				return SyncReport{}, err
			}
		}
	} else {
		// If another process already rebuilt the index while we waited for the lock,
		// avoid forcing an unnecessary rebuild unless --full was explicitly requested.
		rebuilt = false
		fullMode = opts.Full
	}

	plan, err = s.evaluatePlan(reloadedManifest, scanned, fullMode, stagedMode, stagedSet, rebuilt, cache)
	if err != nil {
		return SyncReport{}, err
	}

	if !plan.summary.HasChanges() {
		report.TotalFiles = len(reloadedManifest.Files)
		report.TotalSymbols = len(reloadedEntries)
		return report, nil
	}

	// Step 8: Parse changed files, merge into reloaded index/manifest, sort, and write atomically.
	newSymbols := make([]SymbolEntry, 0)
	newFingerprints := make(map[string]FileFingerprint, len(plan.toParse))
	replacedOrRemoved := make(map[string]struct{}, len(plan.toParse)+len(plan.toRemove))

	for _, relPath := range plan.toRemove {
		replacedOrRemoved[relPath] = struct{}{}
	}
	for _, target := range plan.toParse {
		replacedOrRemoved[target.stat.RelPath] = struct{}{}
		_, parser, ok := s.registry.Lookup(target.stat.RelPath)
		if !ok {
			continue
		}
		syms, totalLines := parser.Parse(target.stat.RelPath, target.data)
		newSymbols = append(newSymbols, syms...)
		newFingerprints[target.stat.RelPath] = FileFingerprint{
			MtimeUnixNano: target.stat.MtimeUnixNano,
			SizeBytes:     target.stat.SizeBytes,
			HashPrefix:    target.hashPrefix,
			TotalLines:    totalLines,
			SymbolCount:   len(syms),
		}
	}

	mergedEntries := make([]SymbolEntry, 0, len(reloadedEntries)+len(newSymbols))
	for _, entry := range reloadedEntries {
		if _, drop := replacedOrRemoved[entry.RelPath]; drop {
			continue
		}
		mergedEntries = append(mergedEntries, entry)
	}
	mergedEntries = append(mergedEntries, newSymbols...)
	SortSymbols(mergedEntries)

	updatedFiles := make(map[string]FileFingerprint, len(reloadedManifest.Files)+len(newFingerprints))
	for k, v := range reloadedManifest.Files {
		updatedFiles[k] = v
	}
	for _, relPath := range plan.toRemove {
		delete(updatedFiles, relPath)
	}
	for relPath, newMtime := range plan.mtimeOnly {
		if fp, ok := updatedFiles[relPath]; ok {
			fp.MtimeUnixNano = newMtime
			updatedFiles[relPath] = fp
		}
	}
	for relPath, fp := range newFingerprints {
		updatedFiles[relPath] = fp
	}

	nextManifest := Manifest{
		Version:   ManifestVersion,
		UpdatedAt: s.clock.Now().UTC().Format(time.RFC3339),
		Files:     updatedFiles,
	}

	// Write index.tsv first, then manifest.json (02 §4.1 Step 8).
	indexBytes := formatIndexTSV(mergedEntries)
	if err := s.repo.WriteIndex(indexBytes); err != nil {
		return SyncReport{}, err
	}
	manifestBytes, err := formatManifestJSON(nextManifest)
	if err != nil {
		return SyncReport{}, apperr.IOFailure("marshal manifest.json", err)
	}
	if err := s.repo.WriteManifest(manifestBytes); err != nil {
		return SyncReport{}, err
	}

	report.Added = plan.summary.Added
	report.Updated = plan.summary.Updated
	report.Removed = plan.summary.Removed
	report.TotalFiles = len(nextManifest.Files)
	report.TotalSymbols = len(mergedEntries)
	return report, nil
}

// Plan computes pending index changes (Steps 1-6) without acquiring locks or writing to disk.
func (s *SyncService) Plan(ctx context.Context) (SyncPlan, error) {
	exists, err := s.repo.ShioriDirExists()
	if err != nil {
		return SyncPlan{}, err
	}
	if !exists {
		return SyncPlan{}, apperr.NotFound(".shiori/ not found; run 'shiori init' first")
	}

	manifest, _, rebuildWarn, err := s.loadState()
	if err != nil {
		return SyncPlan{}, err
	}
	rebuilt := rebuildWarn != ""

	scanned, err := s.repo.ScanFiles(ctx)
	if err != nil {
		return SyncPlan{}, err
	}

	cache := make(map[string]*cachedFile)
	plan, err := s.evaluatePlan(manifest, scanned, rebuilt, false, nil, rebuilt, cache)
	if err != nil {
		return SyncPlan{}, err
	}
	return plan.summary, nil
}

// Load reads and parses .shiori/index.tsv without acquiring a lock.
// Missing index.tsv returns E_NOT_FOUND; unparseable content returns E_IO_FAILURE.
func (s *SyncService) Load(ctx context.Context) ([]SymbolEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, exists, err := s.repo.ReadIndex()
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, apperr.NotFound(".shiori/index.tsv not found; run 'shiori init' or 'shiori sync'")
	}
	entries, parseErr := parseIndexTSV(data)
	if parseErr != nil {
		return nil, apperr.IOFailure("parse .shiori/index.tsv", parseErr)
	}
	return entries, nil
}

type cachedFile struct {
	data       []byte
	hashPrefix string
	abnormal   bool
	missing    bool
}

type parseTarget struct {
	stat       FileStat
	data       []byte
	hashPrefix string
}

type evaluatedPlan struct {
	summary   SyncPlan
	toParse   []parseTarget
	toRemove  []string
	mtimeOnly map[string]int64
}

func (s *SyncService) evaluatePlan(
	manifest Manifest,
	scanned []FileStat,
	fullMode bool,
	stagedMode bool,
	stagedSet map[string]struct{},
	rebuilt bool,
	cache map[string]*cachedFile,
) (evaluatedPlan, error) {
	result := evaluatedPlan{
		summary: SyncPlan{
			Rebuilt: rebuilt,
		},
		mtimeOnly: make(map[string]int64),
	}

	var racyThreshold int64
	hasUpdatedAt := false
	if manifest.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, manifest.UpdatedAt); err == nil {
			racyThreshold = t.Add(-racyWindow).UnixNano()
			hasUpdatedAt = true
		}
	}

	validCandidates := make(map[string]struct{}, len(scanned))

	for _, st := range scanned {
		// Step 2 (fast metadata checks): invalid path chars, 0 bytes, or > 1 MiB.
		if strings.ContainsAny(st.RelPath, "\t\r\n") {
			continue
		}
		if st.SizeBytes <= 0 || st.SizeBytes > ignore.MaxFileSizeBytes {
			continue
		}
		if _, _, ok := s.registry.Lookup(st.RelPath); !ok {
			continue
		}

		fp, inManifest := manifest.Files[st.RelPath]

		// Step 3: Change Detection A (fast skip when mtime+size match and not racy).
		if !fullMode && inManifest && fp.MtimeUnixNano == st.MtimeUnixNano && fp.SizeBytes == st.SizeBytes {
			isRacy := !hasUpdatedAt || fp.MtimeUnixNano >= racyThreshold
			if !isRacy {
				validCandidates[st.RelPath] = struct{}{}
				continue
			}
		}

		// Need file content for Step 2 (binary/minified) and Steps 4-5 (hash/parse).
		cf, err := s.readAndClassify(st.RelPath, cache)
		if err != nil {
			return evaluatedPlan{}, err
		}
		if cf.missing || cf.abnormal {
			continue
		}

		validCandidates[st.RelPath] = struct{}{}

		// Step 4: Change Detection B (same size + same SHA-256 prefix -> content identical).
		if !fullMode && inManifest && fp.SizeBytes == st.SizeBytes && fp.HashPrefix == cf.hashPrefix {
			if fp.MtimeUnixNano != st.MtimeUnixNano {
				result.mtimeOnly[st.RelPath] = st.MtimeUnixNano
				result.summary.MtimeUpdated++
			}
			continue
		}

		// Step 5: Change Detection C (re-parse).
		result.toParse = append(result.toParse, parseTarget{
			stat:       st,
			data:       cf.data,
			hashPrefix: cf.hashPrefix,
		})
		if inManifest {
			result.summary.Updated++
		} else {
			result.summary.Added++
		}
	}

	// Step 6: Change Detection D (deletion).
	if stagedMode {
		for relPath := range stagedSet {
			if _, inManifest := manifest.Files[relPath]; !inManifest {
				continue
			}
			if _, stillValid := validCandidates[relPath]; !stillValid {
				result.toRemove = append(result.toRemove, relPath)
				result.summary.Removed++
			}
		}
	} else {
		for relPath := range manifest.Files {
			if _, stillValid := validCandidates[relPath]; !stillValid {
				result.toRemove = append(result.toRemove, relPath)
				result.summary.Removed++
			}
		}
	}

	return result, nil
}

func (s *SyncService) readAndClassify(relPath string, cache map[string]*cachedFile) (*cachedFile, error) {
	if cf, ok := cache[relPath]; ok {
		return cf, nil
	}
	data, err := s.repo.ReadFile(relPath)
	if err != nil {
		if isNotFound(err) {
			cf := &cachedFile{missing: true}
			cache[relPath] = cf
			return cf, nil
		}
		return nil, err
	}

	if ignore.IsAbnormalFile(int64(len(data)), data) {
		cf := &cachedFile{abnormal: true}
		cache[relPath] = cf
		return cf, nil
	}

	cf := &cachedFile{
		data:       data,
		hashPrefix: sha256Prefix16(data),
	}
	cache[relPath] = cf
	return cf, nil
}

func (s *SyncService) loadState() (Manifest, []SymbolEntry, string, error) {
	manifestData, manifestExists, err := s.repo.ReadManifest()
	if err != nil {
		return Manifest{}, nil, "", err
	}
	indexData, indexExists, err := s.repo.ReadIndex()
	if err != nil {
		return Manifest{}, nil, "", err
	}

	if !manifestExists || !indexExists {
		return emptyManifest(), nil, "shiori: index or manifest missing; rebuilding full index", nil
	}

	manifest, parseErr := parseManifest(manifestData)
	if parseErr != nil {
		return emptyManifest(), nil, fmt.Sprintf("shiori: manifest is invalid (%v); rebuilding full index", parseErr), nil
	}

	entries, idxErr := parseIndexTSV(indexData)
	if idxErr != nil {
		return emptyManifest(), nil, fmt.Sprintf("shiori: index is corrupt (%v); rebuilding full index", idxErr), nil
	}

	return manifest, entries, "", nil
}

func emptyManifest() Manifest {
	return Manifest{
		Version: ManifestVersion,
		Files:   make(map[string]FileFingerprint),
	}
}

func parseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, err
	}
	if m.Version != ManifestVersion {
		return Manifest{}, fmt.Errorf("unsupported version %d (expected %d)", m.Version, ManifestVersion)
	}
	if m.UpdatedAt == "" {
		return Manifest{}, errors.New("missing updated_at")
	}
	if _, err := time.Parse(time.RFC3339, m.UpdatedAt); err != nil {
		return Manifest{}, fmt.Errorf("invalid updated_at %q: %w", m.UpdatedAt, err)
	}
	if m.Files == nil {
		m.Files = make(map[string]FileFingerprint)
	}
	return m, nil
}

func parseIndexTSV(data []byte) ([]SymbolEntry, error) {
	if len(data) == 0 {
		return nil, nil
	}
	content := string(data)
	content = strings.TrimSuffix(content, "\n")
	if content == "" {
		return nil, nil
	}
	lines := strings.Split(content, "\n")
	entries := make([]SymbolEntry, 0, len(lines))
	for i, line := range lines {
		e, err := ParseSymbolLine(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func formatIndexTSV(entries []SymbolEntry) []byte {
	if len(entries) == 0 {
		return nil
	}
	var sb strings.Builder
	for _, e := range entries {
		sb.WriteString(FormatSymbolLine(e))
		sb.WriteByte('\n')
	}
	return []byte(sb.String())
}

func formatManifestJSON(m Manifest) ([]byte, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func sha256Prefix16(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

func buildStagedSet(stagedPaths []string) map[string]struct{} {
	set := make(map[string]struct{}, len(stagedPaths))
	for _, p := range stagedPaths {
		if p == "" || strings.ContainsAny(p, "\t\r\n") {
			continue
		}
		set[p] = struct{}{}
	}
	return set
}

func isLockTimeout(err error) bool {
	var ae *apperr.AppError
	return errors.As(err, &ae) && ae.Code == apperr.CodeLockTimeout
}

func isNotFound(err error) bool {
	var ae *apperr.AppError
	return errors.As(err, &ae) && ae.Code == apperr.CodeNotFound
}

const (
	// HookMarkerStart marks the beginning of the shiori-managed block in pre-commit.
	HookMarkerStart = "# >>> shiori pre-commit hook >>>"
	// HookMarkerEnd marks the end of the shiori-managed block in pre-commit.
	HookMarkerEnd = "# <<< shiori pre-commit hook <<<"
	// HookCommand is the non-blocking command written inside the pre-commit hook block.
	HookCommand = "command -v shiori >/dev/null 2>&1 && shiori sync --staged || true"
)

// InitRepository abstracts filesystem and Git I/O required by InitService.
type InitRepository interface {
	EnsureShioriDir() error
	ReadGitignore() (data []byte, exists bool, isSymlink bool, err error)
	WriteGitignore(data []byte) error
	GitHooksStatus(ctx context.Context) (isGit bool, configuredHooksPath string, err error)
	ReadPreCommitHook(ctx context.Context) (data []byte, exists bool, isSymlink bool, err error)
	WritePreCommitHook(ctx context.Context, data []byte, createNew bool) error
	CreateAgentRulesIfNotExist(data []byte) (created bool, err error)
}

// InitService initializes a repository for shiori (.shiori/, full index, .gitignore,
// Git pre-commit hook, and optional AGENTS.md template).
type InitService struct {
	repo    InitRepository
	syncSvc *SyncService
}

// NewInitService constructs an InitService with the given InitRepository and SyncService.
func NewInitService(repo InitRepository, syncSvc *SyncService) *InitService {
	return &InitService{
		repo:    repo,
		syncSvc: syncSvc,
	}
}

// Init initializes .shiori/, builds a full index, updates .gitignore, registers the
// pre-commit hook when safe, and optionally creates AGENTS.md if absent.
func (s *InitService) Init(ctx context.Context, opts InitOptions) (InitReport, error) {
	if err := ctx.Err(); err != nil {
		return InitReport{}, err
	}

	report := InitReport{
		AgentRulesSnippet: AgentRulesSnippet(),
		HookGuide:         HookIntegrationGuide(),
	}

	// Update .gitignore before creating .shiori/ so a write failure never leaves
	// an untracked .shiori/ directory behind without an ignore rule.
	giData, giExists, giIsSymlink, err := s.repo.ReadGitignore()
	if err != nil {
		return InitReport{}, err
	}
	if giIsSymlink {
		report.GitignoreSkipped = true
		report.GitignoreManualNotice = formatManualGitignoreNotice("existing .gitignore is a symlink")
	} else if nextGI, changed := UpdateGitignoreContent(giData, giExists); changed {
		if err := s.repo.WriteGitignore(nextGI); err != nil {
			return InitReport{}, err
		}
		report.GitignoreUpdated = true
	}

	if err := s.repo.EnsureShioriDir(); err != nil {
		return InitReport{}, err
	}

	syncReport, err := s.syncSvc.Sync(ctx, SyncOptions{Full: true})
	if err != nil {
		return InitReport{}, err
	}
	report.TotalFiles = syncReport.TotalFiles
	report.TotalSymbols = syncReport.TotalSymbols

	// Register pre-commit hook if inside a Git repo and safe to modify.
	isGit, configuredHooksPath, err := s.repo.GitHooksStatus(ctx)
	if err != nil {
		return InitReport{}, err
	}
	switch {
	case !isGit:
		report.HookStatus = HookStatusSkipped
		report.HookMessage = "skipped (not a git repository)"
	case configuredHooksPath != "":
		report.HookStatus = HookStatusSkipped
		report.HookMessage = fmt.Sprintf("skipped (core.hooksPath is configured: %s)", configuredHooksPath)
		report.HookManualNotice = formatManualHookNotice(
			fmt.Sprintf("core.hooksPath is configured (%s); skipping automatic pre-commit hook registration", configuredHooksPath),
		)
	default:
		hookData, hookExists, hookIsSymlink, err := s.repo.ReadPreCommitHook(ctx)
		if err != nil {
			return InitReport{}, err
		}
		if hookIsSymlink {
			reason := "existing pre-commit hook is a symlink"
			report.HookStatus = HookStatusSkipped
			report.HookMessage = fmt.Sprintf("skipped (%s)", reason)
			report.HookManualNotice = formatManualHookNotice(reason)
		} else {
			nextHook, status, skipReason := UpdatePreCommitHookContent(hookData, hookExists)
			if status == HookStatusSkipped {
				report.HookStatus = HookStatusSkipped
				report.HookMessage = fmt.Sprintf("skipped (%s)", skipReason)
				report.HookManualNotice = formatManualHookNotice(skipReason)
			} else if hookExists && bytes.Equal(nextHook, hookData) {
				report.HookStatus = status
				report.HookMessage = "already registered"
			} else {
				if err := s.repo.WritePreCommitHook(ctx, nextHook, !hookExists); err != nil {
					return InitReport{}, err
				}
				report.HookStatus = status
				if status == HookStatusInstalled {
					report.HookMessage = "installed pre-commit hook"
				} else {
					report.HookMessage = "updated pre-commit hook"
				}
			}
		}
	}

	if opts.WithAgentRules {
		created, err := s.repo.CreateAgentRulesIfNotExist([]byte(report.AgentRulesSnippet))
		if err != nil {
			return InitReport{}, err
		}
		report.AgentRulesCreated = created
		report.AgentRulesExisted = !created
	}

	return report, nil
}

// UpdateGitignoreContent ensures ".shiori/" is registered in .gitignore content.
// It treats ".shiori", ".shiori/", "/.shiori", and "/.shiori/" as already registered,
// preserves CRLF if present in the existing file, and ensures a leading newline before
// appending when the existing file does not end with a newline.
func UpdateGitignoreContent(existing []byte, exists bool) ([]byte, bool) {
	if !exists || len(existing) == 0 {
		return []byte(".shiori/\n"), true
	}

	raw := string(existing)
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		switch trimmed {
		case ".shiori", ".shiori/", "/.shiori", "/.shiori/":
			return existing, false
		}
	}

	eol := "\n"
	if strings.Contains(raw, "\r\n") {
		eol = "\r\n"
	}

	var sb strings.Builder
	sb.Grow(len(raw) + len(".shiori/") + 2*len(eol))
	sb.WriteString(raw)
	if !strings.HasSuffix(raw, "\n") {
		sb.WriteString(eol)
	}
	sb.WriteString(".shiori/")
	sb.WriteString(eol)
	return []byte(sb.String()), true
}

// UpdatePreCommitHookContent computes the updated pre-commit hook content.
// If the hook does not exist, it creates a new "#!/bin/sh" script containing the
// shiori marker block. If it exists with a sh/bash/zsh shebang or no shebang, it
// replaces an existing marker block or appends one at the end. For any other shebang,
// it returns HookStatusSkipped with a reason and leaves existing content unchanged.
func UpdatePreCommitHookContent(existing []byte, exists bool) ([]byte, string, string) {
	block := hookMarkerBlock()
	if !exists {
		return []byte("#!/bin/sh\n" + block), HookStatusInstalled, ""
	}

	raw := string(existing)
	if raw == "" {
		return []byte(block), HookStatusUpdated, ""
	}

	firstLine := raw
	if idx := strings.IndexByte(raw, '\n'); idx >= 0 {
		firstLine = raw[:idx]
	}
	firstLine = strings.TrimRight(firstLine, "\r")
	if strings.HasPrefix(firstLine, "#!") && !isSupportedShellShebang(firstLine) {
		return existing, HookStatusSkipped, fmt.Sprintf("existing pre-commit hook uses unsupported shebang %q", firstLine)
	}

	hasTrailingLF := strings.HasSuffix(raw, "\n")
	trimmed := strings.TrimSuffix(raw, "\n")
	lines := strings.Split(trimmed, "\n")

	startIdx := -1
	endIdx := -1
	for i, line := range lines {
		clean := strings.TrimRight(line, "\r")
		if startIdx < 0 {
			if clean == HookMarkerStart {
				startIdx = i
			}
		} else if clean == HookMarkerEnd {
			endIdx = i
			break
		}
	}

	if startIdx >= 0 && endIdx > startIdx {
		outLines := make([]string, 0, len(lines)-(endIdx-startIdx)+2)
		outLines = append(outLines, lines[:startIdx]...)
		outLines = append(outLines, HookMarkerStart, HookCommand, HookMarkerEnd)
		outLines = append(outLines, lines[endIdx+1:]...)
		res := strings.Join(outLines, "\n")
		if hasTrailingLF || endIdx == len(lines)-1 {
			res += "\n"
		}
		return []byte(res), HookStatusUpdated, ""
	}

	var sb strings.Builder
	sb.Grow(len(raw) + 1 + len(block))
	sb.WriteString(raw)
	if !hasTrailingLF {
		sb.WriteByte('\n')
	}
	sb.WriteString(block)
	return []byte(sb.String()), HookStatusUpdated, ""
}

func hookMarkerBlock() string {
	return HookMarkerStart + "\n" + HookCommand + "\n" + HookMarkerEnd + "\n"
}

func isSupportedShellShebang(firstLine string) bool {
	rest := strings.TrimSpace(strings.TrimPrefix(firstLine, "#!"))
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return false
	}
	base := baseNameSlash(fields[0])
	if isPOSIXShellName(base) {
		return true
	}
	if base == "env" {
		for _, tok := range fields[1:] {
			if strings.HasPrefix(tok, "-") || strings.Contains(tok, "=") {
				continue
			}
			return isPOSIXShellName(baseNameSlash(tok))
		}
	}
	return false
}

func baseNameSlash(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func isPOSIXShellName(name string) bool {
	switch name {
	case "sh", "bash", "zsh":
		return true
	default:
		return false
	}
}

func formatManualGitignoreNotice(reason string) string {
	return fmt.Sprintf(
		"shiori: .gitignore skipped: %s\n"+
			"To ignore shiori's index directory manually, add the following line to your .gitignore:\n"+
			"  .shiori/",
		reason,
	)
}

func formatManualHookNotice(reason string) string {
	return fmt.Sprintf(
		"shiori: pre-commit hook skipped: %s\n"+
			"To sync staged files manually in your pre-commit hook, add:\n"+
			"  %s",
		reason, HookCommand,
	)
}

// AgentRulesSnippet returns the recommended agent rules snippet for AGENTS.md / CLAUDE.md.
func AgentRulesSnippet() string {
	return `## Repository Exploration Rules (shiori)

- Start with ` + "`shiori find <query>`" + ` to locate symbol coordinates (` + "`<path>:<start>-<end> (<total>L)`" + `). Add ` + "`--read 1`" + `..` + "`3`" + ` (` + "`--max-lines 60`" + `) to expand top matches in one turn. Test files are excluded by default; pass ` + "`--include-tests`" + ` when needed.
- Inspect large files without reading them whole using ` + "`shiori outline <file>`" + `.
- Read target ranges with ` + "`shiori slice <file> <start>-<end>`" + ` or batch multiple ranges in one command: ` + "`shiori slice f1:10-40 f2:50-90`" + `. Use ` + "`shiori slice <file> all`" + ` only for small files (` + "`<= 80L`" + `).
- For text search inside huge functions or noisy repositories, use ` + "`shiori grep <pattern> [path] --context 5`" + ` (tests excluded by default; built-in Grep tools are also fine for quick literal searches).
- Do not read ` + "`.shiori/index.tsv`" + ` directly; always query through ` + "`shiori find`" + ` or ` + "`shiori outline`" + `.
`
}

// HookIntegrationGuide returns the agent completion hook guide for Claude Code (Stop)
// and Gemini CLI (AfterAgent). Every command example always exits with code 0.
func HookIntegrationGuide() string {
	return `## Agent Hook Integration Guide

Configure your agent's completion hook so the index stays fresh without ever blocking the agent (exit code must always be 0):

- Claude Code (` + "`Stop`" + ` hook):
  - POSIX (macOS / Linux / WSL): ` + "`shiori sync >/dev/null 2>&1 || true`" + `
  - PowerShell (Windows): ` + "`shiori sync *> $null; exit 0`" + `
- Gemini CLI (` + "`AfterAgent`" + ` hook):
  - POSIX (macOS / Linux / WSL): ` + "`shiori sync >/dev/null 2>&1 || true`" + `
  - PowerShell (Windows): ` + "`shiori sync *> $null; exit 0`" + `
`
}
