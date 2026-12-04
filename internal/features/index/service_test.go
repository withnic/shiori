package index

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

type mockFile struct {
	content []byte
	mtime   int64
}

type mockLock struct {
	repo     *mockRepo
	released bool
}

func (l *mockLock) Release() error {
	l.released = true
	l.repo.lockReleases++
	return nil
}

type mockRepo struct {
	shioriExists bool
	files        map[string]mockFile
	indexData    []byte
	indexExists  bool
	manifestData []byte
	manifestEx   bool

	isGit       bool
	stagedPaths []string

	// Counters and hooks for assertions.
	lockAcquires  int
	lockReleases  int
	writeOrder    []string
	readFileCalls map[string]int

	acquireLockErr   error
	writeIndexErr    error
	writeManifestErr error
	onAcquireLock    func(r *mockRepo)
}

func newMockRepo() *mockRepo {
	return &mockRepo{
		shioriExists:  true,
		files:         make(map[string]mockFile),
		readFileCalls: make(map[string]int),
	}
}

func (r *mockRepo) ShioriDirExists() (bool, error) {
	return r.shioriExists, nil
}

func (r *mockRepo) ScanFiles(_ context.Context) ([]FileStat, error) {
	out := make([]FileStat, 0, len(r.files))
	for p, f := range r.files {
		out = append(out, FileStat{
			RelPath:       p,
			MtimeUnixNano: f.mtime,
			SizeBytes:     int64(len(f.content)),
		})
	}
	return out, nil
}

func (r *mockRepo) StagedPaths(_ context.Context) ([]string, bool, error) {
	if !r.isGit {
		return nil, false, nil
	}
	cp := make([]string, len(r.stagedPaths))
	copy(cp, r.stagedPaths)
	return cp, true, nil
}

func (r *mockRepo) InspectFiles(_ context.Context, relPaths []string) ([]FileStat, error) {
	var out []FileStat
	seen := make(map[string]struct{})
	for _, p := range relPaths {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		f, ok := r.files[p]
		if !ok {
			continue
		}
		out = append(out, FileStat{
			RelPath:       p,
			MtimeUnixNano: f.mtime,
			SizeBytes:     int64(len(f.content)),
		})
	}
	return out, nil
}

func (r *mockRepo) ReadFile(relPath string) ([]byte, error) {
	r.readFileCalls[relPath]++
	f, ok := r.files[relPath]
	if !ok {
		return nil, apperr.NotFound("file not found: " + relPath)
	}
	cp := make([]byte, len(f.content))
	copy(cp, f.content)
	return cp, nil
}

func (r *mockRepo) ReadIndex() ([]byte, bool, error) {
	if !r.indexExists {
		return nil, false, nil
	}
	cp := make([]byte, len(r.indexData))
	copy(cp, r.indexData)
	return cp, true, nil
}

func (r *mockRepo) ReadManifest() ([]byte, bool, error) {
	if !r.manifestEx {
		return nil, false, nil
	}
	cp := make([]byte, len(r.manifestData))
	copy(cp, r.manifestData)
	return cp, true, nil
}

func (r *mockRepo) WriteIndex(data []byte) error {
	r.writeOrder = append(r.writeOrder, "index.tsv")
	if r.writeIndexErr != nil {
		return r.writeIndexErr
	}
	r.indexData = append([]byte(nil), data...)
	r.indexExists = true
	return nil
}

func (r *mockRepo) WriteManifest(data []byte) error {
	r.writeOrder = append(r.writeOrder, "manifest.json")
	if r.writeManifestErr != nil {
		return r.writeManifestErr
	}
	r.manifestData = append([]byte(nil), data...)
	r.manifestEx = true
	return nil
}

func (r *mockRepo) AcquireLock() (LockHandle, error) {
	r.lockAcquires++
	if r.acquireLockErr != nil {
		return nil, r.acquireLockErr
	}
	if r.onAcquireLock != nil {
		r.onAcquireLock(r)
	}
	return &mockLock{repo: r}, nil
}

func (r *mockRepo) resetStats() {
	r.lockAcquires = 0
	r.lockReleases = 0
	r.writeOrder = nil
	r.readFileCalls = make(map[string]int)
}

func (r *mockRepo) mustManifest(t *testing.T) Manifest {
	t.Helper()
	var m Manifest
	if err := json.Unmarshal(r.manifestData, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	return m
}

type spyParser struct {
	inner LanguageParser
	calls map[string]int
}

func newSpyParser(inner LanguageParser) *spyParser {
	return &spyParser{
		inner: inner,
		calls: make(map[string]int),
	}
}

func (p *spyParser) Parse(relPath string, src []byte) ([]SymbolEntry, int) {
	p.calls[relPath]++
	return p.inner.Parse(relPath, src)
}

func TestSyncServiceInitialBuildAndNoOpUnchanged(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc Alpha() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}
	repo.files["b.ts"] = mockFile{
		content: []byte("export function beta() { return 1; }\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	svc := NewSyncService(repo, NewParserRegistry(), clk)

	// Initial build (missing index.tsv & manifest.json -> rebuild).
	rep, err := svc.Sync(context.Background(), SyncOptions{})
	if err != nil {
		t.Fatalf("initial Sync failed: %v", err)
	}
	if !rep.Rebuilt || rep.Added != 2 || rep.Updated != 0 || rep.Removed != 0 {
		t.Errorf("unexpected initial report: %+v", rep)
	}
	if rep.TotalFiles != 2 || rep.TotalSymbols != 2 {
		t.Errorf("totals = (%d, %d), want (2, 2)", rep.TotalFiles, rep.TotalSymbols)
	}
	if len(rep.Warnings) == 0 {
		t.Errorf("expected rebuild warning, got none")
	}
	if len(repo.writeOrder) != 2 || repo.writeOrder[0] != "index.tsv" || repo.writeOrder[1] != "manifest.json" {
		t.Errorf("write order = %v, want [index.tsv manifest.json]", repo.writeOrder)
	}
	if repo.lockAcquires != 1 || repo.lockReleases != 1 {
		t.Errorf("lock acquires/releases = %d/%d, want 1/1", repo.lockAcquires, repo.lockReleases)
	}

	// Second sync with no changes -> 0 locks, 0 writes, 0 file reads.
	repo.resetStats()
	rep2, err := svc.Sync(context.Background(), SyncOptions{})
	if err != nil {
		t.Fatalf("second Sync failed: %v", err)
	}
	if rep2.Added != 0 || rep2.Updated != 0 || rep2.Removed != 0 || rep2.Rebuilt {
		t.Errorf("unexpected no-op report: %+v", rep2)
	}
	if repo.lockAcquires != 0 || len(repo.writeOrder) != 0 || len(repo.readFileCalls) != 0 {
		t.Errorf("expected 0 locks/writes/reads on unchanged sync, got locks=%d writes=%v reads=%v",
			repo.lockAcquires, repo.writeOrder, repo.readFileCalls)
	}
}

func TestSyncServiceMtimeOnlyContentIdentical(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc Alpha() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	reg := NewParserRegistry()
	spyGo := newSpyParser(NewGoParser())
	reg.Register(LangGo, spyGo)

	svc := NewSyncService(repo, reg, clk)
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if spyGo.calls["a.go"] != 1 {
		t.Fatalf("expected 1 initial parse, got %d", spyGo.calls["a.go"])
	}

	// Touch mtime without changing content.
	newMtime := baseTime.Add(-5 * time.Second).UnixNano()
	f := repo.files["a.go"]
	f.mtime = newMtime
	repo.files["a.go"] = f
	repo.resetStats()

	rep, err := svc.Sync(context.Background(), SyncOptions{})
	if err != nil {
		t.Fatalf("mtime-only sync: %v", err)
	}
	if spyGo.calls["a.go"] != 1 {
		t.Errorf("expected no re-parse when content identical, got %d total parses", spyGo.calls["a.go"])
	}
	if rep.Added != 0 || rep.Updated != 0 || rep.Removed != 0 {
		t.Errorf("expected 0 added/updated/removed, got %+v", rep)
	}
	if repo.lockAcquires != 1 || len(repo.writeOrder) != 2 {
		t.Errorf("expected manifest mtime update write, got locks=%d writes=%v", repo.lockAcquires, repo.writeOrder)
	}
	m := repo.mustManifest(t)
	if m.Files["a.go"].MtimeUnixNano != newMtime {
		t.Errorf("manifest mtime = %d, want %d", m.Files["a.go"].MtimeUnixNano, newMtime)
	}
}

func TestSyncServiceUpdateDeleteAndExcluded(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc Old() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}
	repo.files["b.go"] = mockFile{
		content: []byte("package b\nfunc Keep() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}
	repo.files["c.go"] = mockFile{
		content: []byte("package c\nfunc ToBeBinary() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	svc := NewSyncService(repo, NewParserRegistry(), clk)
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Update a.go, delete b.go (or excluded from ScanFiles), make c.go binary (abnormal).
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc NewFunc() {}\n"),
		mtime:   baseTime.Add(-3 * time.Second).UnixNano(),
	}
	delete(repo.files, "b.go")
	repo.files["c.go"] = mockFile{
		content: []byte("package c\x00binary"),
		mtime:   baseTime.Add(-3 * time.Second).UnixNano(),
	}

	rep, err := svc.Sync(context.Background(), SyncOptions{})
	if err != nil {
		t.Fatalf("incremental sync: %v", err)
	}
	if rep.Added != 0 || rep.Updated != 1 || rep.Removed != 2 {
		t.Errorf("report = %+v, want added=0 updated=1 removed=2", rep)
	}
	if rep.TotalFiles != 1 || rep.TotalSymbols != 1 {
		t.Errorf("totals = (%d, %d), want (1, 1)", rep.TotalFiles, rep.TotalSymbols)
	}
	entries, err := svc.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Signature, "NewFunc") {
		t.Errorf("entries = %+v, want single NewFunc entry", entries)
	}
}

func TestSyncServiceRacyDetection(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 10, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()

	// File mtime is within updated_at - 2s (racy window: baseTime - 1s >= baseTime - 2s).
	racyMtime := baseTime.Add(-1 * time.Second).UnixNano()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc First() {}\n"),
		mtime:   racyMtime,
	}

	svc := NewSyncService(repo, NewParserRegistry(), clk)
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Same mtime and same byte length, but different content!
	sameLenModified := []byte("package a\nfunc Secnd() {}\n")
	if len(sameLenModified) != len(repo.files["a.go"].content) {
		t.Fatalf("test setup error: lengths must match")
	}
	repo.files["a.go"] = mockFile{
		content: sameLenModified,
		mtime:   racyMtime,
	}

	rep, err := svc.Sync(context.Background(), SyncOptions{})
	if err != nil {
		t.Fatalf("racy sync: %v", err)
	}
	if rep.Updated != 1 {
		t.Errorf("expected racy file to be re-parsed (Updated=1), got %+v", rep)
	}
	entries, err := svc.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Signature, "Secnd") {
		t.Errorf("entries = %+v, want Secnd", entries)
	}
}

func TestSyncServiceDoubleCheckedLockingSkipWhenAlreadySynced(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc V1() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	svc := NewSyncService(repo, NewParserRegistry(), clk)
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Modify a.go so pre-lock check sees a change.
	v2Content := []byte("package a\nfunc V2() {}\n")
	v2Mtime := baseTime.Add(-5 * time.Second).UnixNano()
	repo.files["a.go"] = mockFile{content: v2Content, mtime: v2Mtime}
	repo.resetStats()

	// Simulate another process having already synced V2 before we acquire the lock.
	repo.onAcquireLock = func(r *mockRepo) {
		m := Manifest{
			Version:   ManifestVersion,
			UpdatedAt: baseTime.Format(time.RFC3339),
			Files: map[string]FileFingerprint{
				"a.go": {
					MtimeUnixNano: v2Mtime,
					SizeBytes:     int64(len(v2Content)),
					HashPrefix:    sha256Prefix16(v2Content),
					TotalLines:    2,
					SymbolCount:   1,
				},
			},
		}
		mBytes, _ := formatManifestJSON(m)
		r.manifestData = mBytes
		r.manifestEx = true
		r.indexData = formatIndexTSV([]SymbolEntry{{
			RelPath: "a.go", StartLine: 2, EndLine: 2, TotalLines: 2,
			Lang: LangGo, Kind: "func", Signature: "func V2()",
		}})
		r.indexExists = true
	}

	rep, err := svc.Sync(context.Background(), SyncOptions{})
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if repo.lockAcquires != 1 || repo.lockReleases != 1 {
		t.Errorf("expected 1 lock acquire/release, got %d/%d", repo.lockAcquires, repo.lockReleases)
	}
	if len(repo.writeOrder) != 0 {
		t.Errorf("expected 0 writes after double-checked locking found synced state, got %v", repo.writeOrder)
	}
	if rep.TotalFiles != 1 || rep.TotalSymbols != 1 {
		t.Errorf("totals = (%d, %d), want (1, 1)", rep.TotalFiles, rep.TotalSymbols)
	}
}

func TestSyncServiceDoubleCheckedLockingPreservesConcurrentUpdate(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc A1() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}
	repo.files["b.go"] = mockFile{
		content: []byte("package b\nfunc B1() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	svc := NewSyncService(repo, NewParserRegistry(), clk)
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Our process updates a.go.
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc A2() {}\n"),
		mtime:   baseTime.Add(-5 * time.Second).UnixNano(),
	}

	// Meanwhile, another process updated b.go (and synced it to index.tsv + manifest.json)
	// right before we acquire the lock.
	b2Content := []byte("package b\nfunc B2() {}\n")
	b2Mtime := baseTime.Add(-4 * time.Second).UnixNano()
	repo.onAcquireLock = func(r *mockRepo) {
		m := r.mustManifest(t)
		m.Files["b.go"] = FileFingerprint{
			MtimeUnixNano: b2Mtime,
			SizeBytes:     int64(len(b2Content)),
			HashPrefix:    sha256Prefix16(b2Content),
			TotalLines:    2,
			SymbolCount:   1,
		}
		mBytes, _ := formatManifestJSON(m)
		r.manifestData = mBytes
		r.indexData = formatIndexTSV([]SymbolEntry{
			{RelPath: "a.go", StartLine: 2, EndLine: 2, TotalLines: 2, Lang: LangGo, Kind: "func", Signature: "func A1()"},
			{RelPath: "b.go", StartLine: 2, EndLine: 2, TotalLines: 2, Lang: LangGo, Kind: "func", Signature: "func B2()"},
		})
		// Update b.go in repo too so if it's read, it matches B2.
		r.files["b.go"] = mockFile{content: b2Content, mtime: b2Mtime}
	}

	// Note: Step 1 saw B1's stat, which differs from reloaded B2, so B2 will be read from repo (returning B2).
	// Even better, test staged mode on a.go where b.go is NOT scanned at all!
	repo.isGit = true
	repo.stagedPaths = []string{"a.go"}

	rep, err := svc.Sync(context.Background(), SyncOptions{Staged: true})
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if rep.Updated != 1 {
		t.Errorf("expected Updated=1, got %+v", rep)
	}
	entries, err := svc.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %+v", entries)
	}
	if !strings.Contains(entries[0].Signature, "A2") || !strings.Contains(entries[1].Signature, "B2") {
		t.Errorf("expected both A2 and B2 preserved, got %+v", entries)
	}
}

func TestSyncServiceWriteOrderAndLockReleaseOnFailure(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)

	for _, tc := range []struct {
		name             string
		writeIndexErr    error
		writeManifestErr error
		wantOrder        []string
	}{
		{
			name:          "WriteIndex fails",
			writeIndexErr: apperr.IOFailure("disk full", errors.New("enospc")),
			wantOrder:     []string{"index.tsv"},
		},
		{
			name:             "WriteManifest fails",
			writeManifestErr: apperr.IOFailure("disk full", errors.New("enospc")),
			wantOrder:        []string{"index.tsv", "manifest.json"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newMockRepo()
			repo.files["a.go"] = mockFile{
				content: []byte("package a\nfunc A() {}\n"),
				mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
			}
			repo.writeIndexErr = tc.writeIndexErr
			repo.writeManifestErr = tc.writeManifestErr

			svc := NewSyncService(repo, NewParserRegistry(), clk)
			_, err := svc.Sync(context.Background(), SyncOptions{})
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if repo.lockAcquires != 1 || repo.lockReleases != 1 {
				t.Errorf("lock must be released on failure: acquires=%d releases=%d", repo.lockAcquires, repo.lockReleases)
			}
			if strings.Join(repo.writeOrder, ",") != strings.Join(tc.wantOrder, ",") {
				t.Errorf("write order = %v, want %v", repo.writeOrder, tc.wantOrder)
			}
		})
	}
}

func TestSyncServiceFullAndStagedAndFallback(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc A() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}
	repo.files["old.go"] = mockFile{
		content: []byte("package old\nfunc Old() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	reg := NewParserRegistry()
	spyGo := newSpyParser(NewGoParser())
	reg.Register(LangGo, spyGo)

	svc := NewSyncService(repo, reg, clk)
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// --full forces re-parse even when unchanged.
	spyGo.calls = make(map[string]int)
	repFull, err := svc.Sync(context.Background(), SyncOptions{Full: true})
	if err != nil {
		t.Fatalf("full sync: %v", err)
	}
	if spyGo.calls["a.go"] != 1 || spyGo.calls["old.go"] != 1 {
		t.Errorf("expected --full to re-parse all files, calls=%v", spyGo.calls)
	}
	if repFull.Updated != 2 {
		t.Errorf("expected Updated=2 on --full, got %+v", repFull)
	}

	// --staged: simulate renaming old.go -> new.go (staged) while modifying a.go (unstaged).
	repo.isGit = true
	delete(repo.files, "old.go")
	repo.files["new.go"] = mockFile{
		content: []byte("package renamed\nfunc NewName() {}\n"),
		mtime:   baseTime.Add(-5 * time.Second).UnixNano(),
	}
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc UnstagedChange() {}\n"),
		mtime:   baseTime.Add(-5 * time.Second).UnixNano(),
	}
	repo.stagedPaths = []string{"old.go", "new.go"}

	repStaged, err := svc.Sync(context.Background(), SyncOptions{Staged: true})
	if err != nil {
		t.Fatalf("staged sync: %v", err)
	}
	if repStaged.Added != 1 || repStaged.Removed != 1 || repStaged.Updated != 0 {
		t.Errorf("staged report = %+v, want added=1 updated=0 removed=1", repStaged)
	}
	entries, err := svc.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %+v", entries)
	}
	// a.go should still have old symbol "func A()", and new.go should have "func NewName()".
	if entries[0].RelPath != "a.go" || !strings.Contains(entries[0].Signature, "func A()") {
		t.Errorf("unstaged a.go should not have changed, got %+v", entries[0])
	}
	if entries[1].RelPath != "new.go" || !strings.Contains(entries[1].Signature, "func NewName()") {
		t.Errorf("staged new.go unexpected: %+v", entries[1])
	}

	// Non-Git --staged falls back to normal incremental sync and picks up a.go!
	repo.isGit = false
	repFallback, err := svc.Sync(context.Background(), SyncOptions{Staged: true})
	if err != nil {
		t.Fatalf("staged fallback sync: %v", err)
	}
	if !repFallback.StagedFallback || len(repFallback.Warnings) == 0 {
		t.Errorf("expected StagedFallback=true with warning, got %+v", repFallback)
	}
	if repFallback.Updated != 1 {
		t.Errorf("expected fallback sync to update a.go, got %+v", repFallback)
	}
}

func TestSyncServiceUninitializedAndCorruptRebuild(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))

	t.Run("uninitialized returns E_NOT_FOUND", func(t *testing.T) {
		repo := newMockRepo()
		repo.shioriExists = false
		svc := NewSyncService(repo, NewParserRegistry(), clk)

		_, err := svc.Sync(context.Background(), SyncOptions{})
		var ae *apperr.AppError
		if !errors.As(err, &ae) || ae.Code != apperr.CodeNotFound {
			t.Errorf("err = %v, want E_NOT_FOUND", err)
		}
	})

	t.Run("corrupt manifest triggers full rebuild", func(t *testing.T) {
		repo := newMockRepo()
		repo.files["a.go"] = mockFile{content: []byte("package a\nfunc A() {}\n"), mtime: 1}
		repo.manifestData = []byte("{not valid json")
		repo.manifestEx = true
		repo.indexData = []byte("")
		repo.indexExists = true

		svc := NewSyncService(repo, NewParserRegistry(), clk)
		rep, err := svc.Sync(context.Background(), SyncOptions{})
		if err != nil {
			t.Fatalf("Sync failed: %v", err)
		}
		if !rep.Rebuilt || rep.Added != 1 || len(rep.Warnings) == 0 {
			t.Errorf("expected rebuild with warning, got %+v", rep)
		}
	})

	t.Run("manifest version mismatch triggers full rebuild", func(t *testing.T) {
		repo := newMockRepo()
		repo.files["a.go"] = mockFile{content: []byte("package a\nfunc A() {}\n"), mtime: 1}
		repo.manifestData = []byte(`{"version": 99, "updated_at": "2026-12-04T12:00:00Z", "files": {}}`)
		repo.manifestEx = true
		repo.indexData = []byte("")
		repo.indexExists = true

		svc := NewSyncService(repo, NewParserRegistry(), clk)
		rep, err := svc.Sync(context.Background(), SyncOptions{})
		if err != nil {
			t.Fatalf("Sync failed: %v", err)
		}
		if !rep.Rebuilt || rep.Added != 1 || len(rep.Warnings) == 0 {
			t.Errorf("expected rebuild on version mismatch, got %+v", rep)
		}
	})

	t.Run("corrupt index.tsv triggers full rebuild", func(t *testing.T) {
		repo := newMockRepo()
		repo.files["a.go"] = mockFile{content: []byte("package a\nfunc A() {}\n"), mtime: 1}
		repo.manifestData = []byte(`{"version": 1, "updated_at": "2026-12-04T12:00:00Z", "files": {}}`)
		repo.manifestEx = true
		repo.indexData = []byte("corrupt line without tabs\n")
		repo.indexExists = true

		svc := NewSyncService(repo, NewParserRegistry(), clk)
		rep, err := svc.Sync(context.Background(), SyncOptions{})
		if err != nil {
			t.Fatalf("Sync failed: %v", err)
		}
		if !rep.Rebuilt || rep.Added != 1 || len(rep.Warnings) == 0 {
			t.Errorf("expected rebuild on corrupt index, got %+v", rep)
		}
	})
}

func TestSyncServicePlanAndLoad(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc A() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}

	svc := NewSyncService(repo, NewParserRegistry(), clk)

	// Load before index exists -> E_NOT_FOUND.
	if _, err := svc.Load(context.Background()); err == nil {
		t.Fatalf("expected E_NOT_FOUND from Load when index missing")
	} else {
		var ae *apperr.AppError
		if !errors.As(err, &ae) || ae.Code != apperr.CodeNotFound {
			t.Errorf("Load err = %v, want E_NOT_FOUND", err)
		}
	}

	// Plan before sync does not lock or write.
	plan, err := svc.Plan(context.Background())
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if !plan.Rebuilt || plan.Added != 1 || !plan.HasChanges() {
		t.Errorf("unexpected Plan: %+v", plan)
	}
	if repo.lockAcquires != 0 || len(repo.writeOrder) != 0 {
		t.Errorf("Plan must not lock or write: locks=%d writes=%v", repo.lockAcquires, repo.writeOrder)
	}

	// Sync, then verify Plan reports 0 changes and Load returns entries.
	if _, err := svc.Sync(context.Background(), SyncOptions{}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	repo.resetStats()
	plan2, err := svc.Plan(context.Background())
	if err != nil {
		t.Fatalf("Plan2 failed: %v", err)
	}
	if plan2.HasChanges() {
		t.Errorf("expected no changes in Plan2, got %+v", plan2)
	}
	if repo.lockAcquires != 0 || len(repo.writeOrder) != 0 {
		t.Errorf("Plan2 must not lock or write")
	}

	// Corrupt index.tsv -> Load returns E_IO_FAILURE.
	repo.indexData = []byte("bad\tline\n")
	if _, err := svc.Load(context.Background()); err == nil {
		t.Fatalf("expected E_IO_FAILURE from Load on corrupt index")
	} else {
		var ae *apperr.AppError
		if !errors.As(err, &ae) || ae.Code != apperr.CodeIOFailure {
			t.Errorf("Load err = %v, want E_IO_FAILURE", err)
		}
	}
}

func TestSyncServiceLazyLockTimeout(t *testing.T) {
	baseTime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFakeClock(baseTime)
	repo := newMockRepo()
	repo.files["a.go"] = mockFile{
		content: []byte("package a\nfunc A() {}\n"),
		mtime:   baseTime.Add(-10 * time.Second).UnixNano(),
	}
	repo.acquireLockErr = apperr.LockTimeout("timed out")

	svc := NewSyncService(repo, NewParserRegistry(), clk)

	// Explicit sync returns E_LOCK_TIMEOUT.
	_, err := svc.Sync(context.Background(), SyncOptions{Lazy: false})
	var ae *apperr.AppError
	if !errors.As(err, &ae) || ae.Code != apperr.CodeLockTimeout {
		t.Errorf("explicit sync err = %v, want E_LOCK_TIMEOUT", err)
	}

	// Lazy sync returns LockTimedOut=true with warning and nil error.
	rep, err := svc.Sync(context.Background(), SyncOptions{Lazy: true})
	if err != nil {
		t.Fatalf("lazy sync unexpected err: %v", err)
	}
	if !rep.LockTimedOut || len(rep.Warnings) == 0 {
		t.Errorf("expected LockTimedOut=true with warning, got %+v", rep)
	}
}
