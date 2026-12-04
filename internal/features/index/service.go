package index

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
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
		cf, err := s.readAndClassify(st.RelPath, st.SizeBytes, cache)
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

func (s *SyncService) readAndClassify(relPath string, sizeBytes int64, cache map[string]*cachedFile) (*cachedFile, error) {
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

	actualSize := int64(len(data))
	if sizeBytes > 0 && actualSize == 0 {
		actualSize = 0
	}
	if ignore.IsAbnormalFile(actualSize, data) {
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

func buildStagedSet(rawPaths []string) map[string]struct{} {
	set := make(map[string]struct{}, len(rawPaths))
	for _, raw := range rawPaths {
		if strings.ContainsAny(raw, "\t\r\n") {
			continue
		}
		clean := path.Clean(strings.ReplaceAll(raw, `\`, "/"))
		clean = strings.TrimPrefix(clean, "./")
		clean = strings.TrimPrefix(clean, "/")
		if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			continue
		}
		set[clean] = struct{}{}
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
