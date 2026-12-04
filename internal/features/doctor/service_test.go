package doctor

import (
	"context"
	"encoding/json"
	"testing"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
)

type fakeRepo struct {
	snap Snapshot
	err  error
}

func (r *fakeRepo) Collect(ctx context.Context) (Snapshot, error) {
	return r.snap, r.err
}

type fakePlanner struct {
	plan   index.SyncPlan
	err    error
	called int
}

func (p *fakePlanner) Plan(ctx context.Context) (index.SyncPlan, error) {
	p.called++
	return p.plan, p.err
}

func validManifestBytes(t *testing.T, version int) []byte {
	t.Helper()
	m := index.Manifest{
		Version:   version,
		UpdatedAt: "2026-12-04T12:00:00Z",
		Files: map[string]index.FileFingerprint{
			"main.go": {
				MtimeUnixNano: 1000,
				SizeBytes:     50,
				HashPrefix:    "0123456789abcdef",
				TotalLines:    10,
				SymbolCount:   1,
			},
		},
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return b
}

func validIndexBytes() []byte {
	return []byte("main.go:1-10 (10L)\tgo\tfunc\tfunc main()\n")
}

func validHookBytes() []byte {
	return []byte("#!/bin/sh\n" + index.HookMarkerStart + "\n" + index.HookCommand + "\n" + index.HookMarkerEnd + "\n")
}

func healthySnapshot(t *testing.T) Snapshot {
	t.Helper()
	return Snapshot{
		RepoRoot:        "/repo",
		IsGit:           true,
		ShioriDirExists: true,
		IndexExists:     true,
		IndexData:       validIndexBytes(),
		ManifestExists:  true,
		ManifestData:    validManifestBytes(t, index.ManifestVersion),
		LockExists:      false,
		GitignoreExists: true,
		GitignoreData:   []byte(".shiori/\n"),
		PreCommitExists: true,
		PreCommitData:   validHookBytes(),
	}
}

func findItem(t *testing.T, report DoctorReport, name string) CheckItem {
	t.Helper()
	for _, it := range report.Items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("check item %q not found in report: %+v", name, report.Items)
	return CheckItem{}
}

func TestServiceDiagnoseHealthy(t *testing.T) {
	planner := &fakePlanner{}
	svc := NewService(&fakeRepo{snap: healthySnapshot(t)}, planner)

	report, err := svc.Diagnose(context.Background())
	if err != nil {
		t.Fatalf("Diagnose failed: %v", err)
	}
	if report.ExitCode != apperr.ExitOK {
		t.Errorf("ExitCode = %d, want 0", report.ExitCode)
	}
	if planner.called != 1 {
		t.Errorf("planner.called = %d, want 1", planner.called)
	}
	for _, it := range report.Items {
		if it.Status != StatusOK {
			t.Errorf("item %s status = %s (%s), want ok", it.Name, it.Status, it.Detail)
		}
	}
}

func TestServiceDiagnoseUninitialized(t *testing.T) {
	snap := healthySnapshot(t)
	snap.ShioriDirExists = false
	planner := &fakePlanner{}
	svc := NewService(&fakeRepo{snap: snap}, planner)

	report, err := svc.Diagnose(context.Background())
	if err != nil {
		t.Fatalf("Diagnose failed: %v", err)
	}
	if report.ExitCode != apperr.ExitNotFound {
		t.Errorf("ExitCode = %d, want %d", report.ExitCode, apperr.ExitNotFound)
	}
	if planner.called != 0 {
		t.Errorf("planner should not be called when uninitialized, got %d calls", planner.called)
	}
	if got := findItem(t, report, "index").Status; got != StatusError {
		t.Errorf("index status = %s, want error", got)
	}
	if got := findItem(t, report, "sync").Status; got != StatusSkip {
		t.Errorf("sync status = %s, want skip", got)
	}
}

func TestServiceDiagnoseCorruptIndexDoesNotCallPlan(t *testing.T) {
	snap := healthySnapshot(t)
	snap.IndexData = []byte("broken line without tabs\n")
	planner := &fakePlanner{}
	svc := NewService(&fakeRepo{snap: snap}, planner)

	report, err := svc.Diagnose(context.Background())
	if err != nil {
		t.Fatalf("Diagnose failed: %v", err)
	}
	if report.ExitCode != apperr.ExitIOFailure {
		t.Errorf("ExitCode = %d, want %d", report.ExitCode, apperr.ExitIOFailure)
	}
	if planner.called != 0 {
		t.Errorf("planner should not be called on corrupt index, got %d calls", planner.called)
	}
	if got := findItem(t, report, "index").Status; got != StatusError {
		t.Errorf("index status = %s, want error", got)
	}
	if got := findItem(t, report, "sync").Status; got != StatusSkip {
		t.Errorf("sync status = %s, want skip", got)
	}
}

func TestServiceDiagnoseManifestVersionMismatch(t *testing.T) {
	snap := healthySnapshot(t)
	snap.ManifestData = validManifestBytes(t, 99)
	planner := &fakePlanner{}
	svc := NewService(&fakeRepo{snap: snap}, planner)

	report, err := svc.Diagnose(context.Background())
	if err != nil {
		t.Fatalf("Diagnose failed: %v", err)
	}
	if report.ExitCode != apperr.ExitIOFailure {
		t.Errorf("ExitCode = %d, want %d", report.ExitCode, apperr.ExitIOFailure)
	}
	if planner.called != 0 {
		t.Errorf("planner should not be called on manifest version mismatch, got %d calls", planner.called)
	}
	if got := findItem(t, report, "index").Status; got != StatusError {
		t.Errorf("index status = %s, want error", got)
	}
}

func TestServiceDiagnoseWarningsReturnZero(t *testing.T) {
	t.Run("stale lock", func(t *testing.T) {
		snap := healthySnapshot(t)
		snap.LockExists = true
		svc := NewService(&fakeRepo{snap: snap}, &fakePlanner{})
		report, err := svc.Diagnose(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if report.ExitCode != apperr.ExitOK {
			t.Errorf("ExitCode = %d, want 0", report.ExitCode)
		}
		if got := findItem(t, report, "lock").Status; got != StatusWarn {
			t.Errorf("lock status = %s, want warn", got)
		}
	})

	t.Run("unsynced files", func(t *testing.T) {
		snap := healthySnapshot(t)
		planner := &fakePlanner{plan: index.SyncPlan{Added: 1, Updated: 2}}
		svc := NewService(&fakeRepo{snap: snap}, planner)
		report, err := svc.Diagnose(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if report.ExitCode != apperr.ExitOK {
			t.Errorf("ExitCode = %d, want 0", report.ExitCode)
		}
		if got := findItem(t, report, "sync").Status; got != StatusWarn {
			t.Errorf("sync status = %s, want warn", got)
		}
	})

	t.Run("hook not installed", func(t *testing.T) {
		snap := healthySnapshot(t)
		snap.PreCommitExists = false
		snap.PreCommitData = nil
		svc := NewService(&fakeRepo{snap: snap}, &fakePlanner{})
		report, err := svc.Diagnose(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if report.ExitCode != apperr.ExitOK {
			t.Errorf("ExitCode = %d, want 0", report.ExitCode)
		}
		if got := findItem(t, report, "hook").Status; got != StatusWarn {
			t.Errorf("hook status = %s, want warn", got)
		}
	})

	t.Run("core.hooksPath configured", func(t *testing.T) {
		snap := healthySnapshot(t)
		snap.ConfiguredHooksPath = ".husky"
		svc := NewService(&fakeRepo{snap: snap}, &fakePlanner{})
		report, err := svc.Diagnose(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if report.ExitCode != apperr.ExitOK {
			t.Errorf("ExitCode = %d, want 0", report.ExitCode)
		}
		if got := findItem(t, report, "hook").Status; got != StatusWarn {
			t.Errorf("hook status = %s, want warn", got)
		}
	})

	t.Run("gitignore missing entry", func(t *testing.T) {
		snap := healthySnapshot(t)
		snap.GitignoreData = []byte("node_modules/\n")
		svc := NewService(&fakeRepo{snap: snap}, &fakePlanner{})
		report, err := svc.Diagnose(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if report.ExitCode != apperr.ExitOK {
			t.Errorf("ExitCode = %d, want 0", report.ExitCode)
		}
		if got := findItem(t, report, "gitignore").Status; got != StatusWarn {
			t.Errorf("gitignore status = %s, want warn", got)
		}
	})
}

func TestServiceDiagnoseNonGitSkipsHook(t *testing.T) {
	snap := healthySnapshot(t)
	snap.IsGit = false
	snap.PreCommitExists = false
	snap.PreCommitData = nil
	svc := NewService(&fakeRepo{snap: snap}, &fakePlanner{})

	report, err := svc.Diagnose(context.Background())
	if err != nil {
		t.Fatalf("Diagnose failed: %v", err)
	}
	if report.ExitCode != apperr.ExitOK {
		t.Errorf("ExitCode = %d, want 0", report.ExitCode)
	}
	if got := findItem(t, report, "hook").Status; got != StatusSkip {
		t.Errorf("hook status = %s, want skip", got)
	}
}
