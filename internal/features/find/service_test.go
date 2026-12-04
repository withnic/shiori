package find

import (
	"context"
	"errors"
	"testing"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
)

type mockIndexSource struct {
	syncCalls int
	loadCalls int
	syncErr   error
	entries   []index.SymbolEntry
	loadErr   error
}

func (m *mockIndexSource) Sync(ctx context.Context) error {
	m.syncCalls++
	return m.syncErr
}

func (m *mockIndexSource) Load(ctx context.Context) ([]index.SymbolEntry, error) {
	m.loadCalls++
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	return m.entries, nil
}

func sampleEntries() []index.SymbolEntry {
	return []index.SymbolEntry{
		{
			RelPath:    "crates/engine/src/lib.rs",
			StartLine:  15,
			EndLine:    64,
			TotalLines: 180,
			Lang:       index.LangRust,
			Kind:       "fn",
			Signature:  "pub async fn execute_plan(plan: &Plan) -> Result<Report, EngineError>",
		},
		{
			RelPath:    "internal/a/helper.go",
			StartLine:  10,
			EndLine:    25,
			TotalLines: 50,
			Lang:       index.LangGo,
			Kind:       "func",
			Signature:  "func HelperA() error",
		},
		{
			RelPath:    "internal/abc/helper.go",
			StartLine:  10,
			EndLine:    25,
			TotalLines: 50,
			Lang:       index.LangGo,
			Kind:       "func",
			Signature:  "func HelperABC() error",
		},
		{
			RelPath:    "internal/auth/session.go",
			StartLine:  45,
			EndLine:    112,
			TotalLines: 310,
			Lang:       index.LangGo,
			Kind:       "func",
			Signature:  "func VerifySession(ctx context.Context, token string) error",
		},
		{
			RelPath:    "internal/auth/session.go",
			StartLine:  120,
			EndLine:    150,
			TotalLines: 310,
			Lang:       index.LangGo,
			Kind:       "struct",
			Signature:  "type SessionStore struct",
		},
		{
			RelPath:    "src/parser/ts_scanner.ts",
			StartLine:  41,
			EndLine:    119,
			TotalLines: 340,
			Lang:       index.LangTypeScript,
			Kind:       "class",
			Signature:  "export class TypeScriptScanner",
		},
		{
			RelPath:    "src/parser/ts_scanner.ts",
			StartLine:  55,
			EndLine:    98,
			TotalLines: 340,
			Lang:       index.LangTypeScript,
			Kind:       "method",
			Signature:  "public scanSymbols(source: string): SymbolEntry[]",
		},
	}
}

func assertAppErrorCode(t *testing.T, err error, want apperr.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", want)
	}
	var ae *apperr.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("expected *apperr.AppError (%s), got %T: %v", want, err, err)
	}
	if ae.Code != want {
		t.Fatalf("error code = %s, want %s (err=%v)", ae.Code, want, err)
	}
}

func TestFindSpaceSeparatedANDAndCrossField(t *testing.T) {
	src := &mockIndexSource{entries: sampleEntries()}
	svc := NewService(src)

	// "auth" matches rel_path, "func" matches kind, "verifysession" matches signature (case-insensitive).
	res, err := svc.Find(context.Background(), FindOptions{
		Query: "AUTH func verifysession",
		Limit: DefaultLimit,
	})
	if err != nil {
		t.Fatalf("Find failed: %v", err)
	}
	if src.syncCalls != 1 || src.loadCalls != 1 {
		t.Errorf("syncCalls=%d loadCalls=%d, want 1, 1", src.syncCalls, src.loadCalls)
	}
	if res.TotalMatches != 1 || len(res.Entries) != 1 || res.Truncated {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Entries[0].RelPath != "internal/auth/session.go" || res.Entries[0].Kind != "func" {
		t.Errorf("unexpected entry: %+v", res.Entries[0])
	}
}

func TestFindRegexModeAndErrors(t *testing.T) {
	src := &mockIndexSource{entries: sampleEntries()}
	svc := NewService(src)

	t.Run("valid regex case insensitive", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query: "re:verify.*token|execute_plan",
			Limit: DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.TotalMatches != 2 || len(res.Entries) != 2 {
			t.Fatalf("got %d matches, want 2: %+v", res.TotalMatches, res.Entries)
		}
		// Must preserve index sort order.
		if res.Entries[0].RelPath != "crates/engine/src/lib.rs" || res.Entries[1].RelPath != "internal/auth/session.go" {
			t.Errorf("unexpected order: %+v", res.Entries)
		}
	})

	t.Run("empty regex after re:", func(t *testing.T) {
		_, err := svc.Find(context.Background(), FindOptions{Query: "re:", Limit: DefaultLimit})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)

		_, err = svc.Find(context.Background(), FindOptions{Query: "  re:   ", Limit: DefaultLimit})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})

	t.Run("invalid regex syntax", func(t *testing.T) {
		_, err := svc.Find(context.Background(), FindOptions{Query: "re:[unclosed", Limit: DefaultLimit})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})
}

func TestFindFiltersAndPathBoundary(t *testing.T) {
	src := &mockIndexSource{entries: sampleEntries()}
	svc := NewService(src)

	t.Run("path boundary does not match sibling prefix", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query:      "Helper",
			PathPrefix: "internal/a",
			Limit:      DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.TotalMatches != 1 || len(res.Entries) != 1 {
			t.Fatalf("got %d matches, want 1: %+v", res.TotalMatches, res.Entries)
		}
		if res.Entries[0].RelPath != "internal/a/helper.go" {
			t.Errorf("matched %q, want internal/a/helper.go", res.Entries[0].RelPath)
		}
	})

	t.Run("combined lang kind path filter", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query:      "scan",
			Langs:      []string{"ts", "js"},
			Kinds:      []string{"method"},
			PathPrefix: "src/parser/",
			Limit:      DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.TotalMatches != 1 || len(res.Entries) != 1 {
			t.Fatalf("got %d matches, want 1: %+v", res.TotalMatches, res.Entries)
		}
		if res.Entries[0].Kind != "method" || res.Entries[0].Lang != index.LangTypeScript {
			t.Errorf("unexpected entry: %+v", res.Entries[0])
		}
	})

	t.Run("exact file path matches --path", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query:      "Session",
			PathPrefix: "internal/auth/session.go",
			Limit:      DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.TotalMatches != 2 {
			t.Errorf("TotalMatches = %d, want 2", res.TotalMatches)
		}
	})
}

func TestFindValidationErrors(t *testing.T) {
	src := &mockIndexSource{entries: sampleEntries()}
	svc := NewService(src)

	cases := []struct {
		name string
		opts FindOptions
	}{
		{name: "empty query", opts: FindOptions{Query: "   ", Limit: DefaultLimit}},
		{name: "limit too low", opts: FindOptions{Query: "func", Limit: 0}},
		{name: "limit too high", opts: FindOptions{Query: "func", Limit: 101}},
		{name: "unknown lang", opts: FindOptions{Query: "func", Langs: []string{"python"}, Limit: DefaultLimit}},
		{name: "empty lang element", opts: FindOptions{Query: "func", Langs: []string{"go", ""}, Limit: DefaultLimit}},
		{name: "unknown kind", opts: FindOptions{Query: "func", Kinds: []string{"unknown_kind"}, Limit: DefaultLimit}},
		{name: "path starts with ..", opts: FindOptions{Query: "func", PathPrefix: "../outside", Limit: DefaultLimit}},
		{name: "path resolves to ..", opts: FindOptions{Query: "func", PathPrefix: "a/../../outside", Limit: DefaultLimit}},
		{name: "absolute unix path", opts: FindOptions{Query: "func", PathPrefix: "/etc/passwd", Limit: DefaultLimit}},
		{name: "absolute windows path", opts: FindOptions{Query: "func", PathPrefix: `C:\Users\me`, Limit: DefaultLimit}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Find(context.Background(), tc.opts)
			assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
		})
	}
	if src.syncCalls != 0 || src.loadCalls != 0 {
		t.Errorf("validation failures must not call Sync or Load: sync=%d load=%d", src.syncCalls, src.loadCalls)
	}
}

func TestFindZeroMatchesAndTruncation(t *testing.T) {
	src := &mockIndexSource{entries: sampleEntries()}
	svc := NewService(src)

	t.Run("zero matches", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query: "NonExistentSymbol",
			Limit: DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.TotalMatches != 0 || len(res.Entries) != 0 || res.Truncated {
			t.Errorf("unexpected result: %+v", res)
		}
	})

	t.Run("truncation reports TotalMatches", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query: "internal",
			Limit: 2,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.TotalMatches != 4 {
			t.Errorf("TotalMatches = %d, want 4", res.TotalMatches)
		}
		if len(res.Entries) != 2 {
			t.Errorf("len(Entries) = %d, want 2", len(res.Entries))
		}
		if !res.Truncated {
			t.Errorf("Truncated = false, want true")
		}
	})
}

func TestFindNoSyncAndLockTimeoutFallback(t *testing.T) {
	t.Run("no-sync skips Sync and returns Load E_NOT_FOUND", func(t *testing.T) {
		src := &mockIndexSource{
			loadErr: apperr.NotFound(".shiori/index.tsv not found"),
		}
		svc := NewService(src)
		_, err := svc.Find(context.Background(), FindOptions{
			Query:  "Session",
			Limit:  DefaultLimit,
			NoSync: true,
		})
		assertAppErrorCode(t, err, apperr.CodeNotFound)
		if src.syncCalls != 0 {
			t.Errorf("Sync must not be called when NoSync=true, got %d", src.syncCalls)
		}
		if src.loadCalls != 1 {
			t.Errorf("Load calls = %d, want 1", src.loadCalls)
		}
	})

	t.Run("lazy sync lock timeout returns warning and existing entries", func(t *testing.T) {
		src := &mockIndexSource{
			syncErr: apperr.LockTimeout("timed out acquiring lock"),
			entries: sampleEntries(),
		}
		svc := NewService(src)
		res, err := svc.Find(context.Background(), FindOptions{
			Query: "VerifySession",
			Limit: DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find should continue on lock timeout, got error: %v", err)
		}
		if len(res.Warnings) != 1 || res.Warnings[0] != StaleLockWarning {
			t.Errorf("Warnings = %v, want [%q]", res.Warnings, StaleLockWarning)
		}
		if res.TotalMatches != 1 || len(res.Entries) != 1 {
			t.Errorf("expected 1 match from stale index, got %+v", res)
		}
	})

	t.Run("lazy sync E_NOT_FOUND stops immediately", func(t *testing.T) {
		src := &mockIndexSource{
			syncErr: apperr.NotFound(".shiori/ not found"),
		}
		svc := NewService(src)
		_, err := svc.Find(context.Background(), FindOptions{
			Query: "VerifySession",
			Limit: DefaultLimit,
		})
		assertAppErrorCode(t, err, apperr.CodeNotFound)
		if src.loadCalls != 0 {
			t.Errorf("Load must not be called when Sync fails with E_NOT_FOUND, got %d", src.loadCalls)
		}
	})
}

func TestFindTestExclusionAndSignatureRanking(t *testing.T) {
	entries := []index.SymbolEntry{
		{
			RelPath:    "internal/sync/helper.go",
			StartLine:  10,
			EndLine:    20,
			TotalLines: 100,
			Lang:       index.LangGo,
			Kind:       "func",
			Signature:  "func helper()",
		},
		{
			RelPath:    "internal/sync/service_test.go",
			StartLine:  1,
			EndLine:    15,
			TotalLines: 50,
			Lang:       index.LangGo,
			Kind:       "func",
			Signature:  "func TestSync(t *testing.T)",
		},
		{
			RelPath:    "internal/sync/service.go",
			StartLine:  30,
			EndLine:    80,
			TotalLines: 120,
			Lang:       index.LangGo,
			Kind:       "method",
			Signature:  "func (s *Service) Sync() error",
		},
		{
			RelPath:    "src/sync.test.ts",
			StartLine:  5,
			EndLine:    12,
			TotalLines: 40,
			Lang:       index.LangTypeScript,
			Kind:       "function",
			Signature:  "function syncTest()",
		},
	}

	svc := NewService(&mockIndexSource{entries: entries})

	t.Run("default excludes test files and ranks signature match before path-only match", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query: "Sync",
			Limit: DefaultLimit,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.ExcludedTests != 2 {
			t.Fatalf("ExcludedTests = %d, want 2", res.ExcludedTests)
		}
		if res.TotalMatches != 2 || len(res.Entries) != 2 {
			t.Fatalf("got %d matches, want 2", res.TotalMatches)
		}
		if res.Entries[0].RelPath != "internal/sync/service.go" {
			t.Errorf("first entry = %s, want signature match internal/sync/service.go", res.Entries[0].RelPath)
		}
		if res.Entries[1].RelPath != "internal/sync/helper.go" {
			t.Errorf("second entry = %s, want path match internal/sync/helper.go", res.Entries[1].RelPath)
		}
	})

	t.Run("IncludeTests=true returns test files too", func(t *testing.T) {
		res, err := svc.Find(context.Background(), FindOptions{
			Query:        "Sync",
			Limit:        DefaultLimit,
			IncludeTests: true,
		})
		if err != nil {
			t.Fatalf("Find failed: %v", err)
		}
		if res.ExcludedTests != 0 {
			t.Errorf("ExcludedTests = %d, want 0", res.ExcludedTests)
		}
		if res.TotalMatches != 4 {
			t.Errorf("TotalMatches = %d, want 4", res.TotalMatches)
		}
	})
}

func TestServiceOutline(t *testing.T) {
	svc := NewService(&mockIndexSource{entries: sampleEntries()})

	res, err := svc.Outline(context.Background(), "internal/auth/session.go", false)
	if err != nil {
		t.Fatalf("Outline failed: %v", err)
	}
	if res.RelPath != "internal/auth/session.go" || res.TotalLines != 310 || len(res.Entries) != 2 {
		t.Fatalf("unexpected outline: %+v", res)
	}

	_, err = svc.Outline(context.Background(), "does/not/exist.go", false)
	assertAppErrorCode(t, err, apperr.CodeNotFound)
}
