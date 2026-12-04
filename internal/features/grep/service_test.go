package grep

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"shiori/internal/shared/apperr"
)

type memFile struct {
	relPath string
	data    []byte
}

type fakeRepo struct {
	files   []memFile
	visited int
}

func (r *fakeRepo) WalkFiles(ctx context.Context, userPath string, visit FileVisitor) error {
	for _, f := range r.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.visited++
		cont, err := visit(f.relPath, f.data)
		if err != nil {
			return err
		}
		if !cont {
			break
		}
	}
	return nil
}

func TestServiceGrepSubstringAndCaseInsensitive(t *testing.T) {
	repo := &fakeRepo{
		files: []memFile{
			{relPath: "a.go", data: []byte("package main\r\nfunc HelloWorld() {}\r\n// hello again\r\n")},
			{relPath: "b.go", data: []byte("no match here\nHELLO_CONST = 1\n")},
		},
	}
	svc := NewService(repo)
	res, err := svc.Grep(context.Background(), GrepOptions{
		Pattern: "Hello",
		Limit:   DefaultLimit,
		MaxCols: DefaultMaxCols,
	})
	if err != nil {
		t.Fatalf("Grep failed: %v", err)
	}
	if res.Truncated {
		t.Errorf("Truncated = true, want false")
	}
	if len(res.Matches) != 3 {
		t.Fatalf("got %d matches, want 3: %+v", len(res.Matches), res.Matches)
	}
	want := []GrepMatch{
		{RelPath: "a.go", LineNum: 2, Content: "func HelloWorld() {}"},
		{RelPath: "a.go", LineNum: 3, Content: "// hello again"},
		{RelPath: "b.go", LineNum: 2, Content: "HELLO_CONST = 1"},
	}
	for i, w := range want {
		got := res.Matches[i]
		if got.RelPath != w.RelPath || got.LineNum != w.LineNum || got.Content != w.Content {
			t.Errorf("match[%d] = %+v, want %+v", i, got, w)
		}
	}
}

func TestServiceGrepTestExclusionAndContext(t *testing.T) {
	repo := &fakeRepo{
		files: []memFile{
			{relPath: "pkg/app.go", data: []byte("line1\nline2\nneedle := 42\nline4\nline5\n")},
			{relPath: "pkg/app_test.go", data: []byte("func TestNeedle() { _ = needle }\n")},
		},
	}
	svc := NewService(repo)

	t.Run("default excludes test files and attaches context lines", func(t *testing.T) {
		res, err := svc.Grep(context.Background(), GrepOptions{
			Pattern: "needle",
			Limit:   DefaultLimit,
			MaxCols: DefaultMaxCols,
			Context: 1,
		})
		if err != nil {
			t.Fatalf("Grep failed: %v", err)
		}
		if res.ExcludedTests != 1 {
			t.Fatalf("ExcludedTests = %d, want 1", res.ExcludedTests)
		}
		if len(res.Matches) != 1 {
			t.Fatalf("got %d matches, want 1", len(res.Matches))
		}
		m := res.Matches[0]
		if m.RelPath != "pkg/app.go" || m.LineNum != 3 {
			t.Fatalf("unexpected match: %+v", m)
		}
		if len(m.Before) != 1 || m.Before[0].LineNum != 2 || m.Before[0].Content != "line2" {
			t.Errorf("Before = %+v, want line 2", m.Before)
		}
		if len(m.After) != 1 || m.After[0].LineNum != 4 || m.After[0].Content != "line4" {
			t.Errorf("After = %+v, want line 4", m.After)
		}
	})

	t.Run("IncludeTests includes test files", func(t *testing.T) {
		res, err := svc.Grep(context.Background(), GrepOptions{
			Pattern:      "needle",
			Limit:        DefaultLimit,
			MaxCols:      DefaultMaxCols,
			IncludeTests: true,
		})
		if err != nil {
			t.Fatalf("Grep failed: %v", err)
		}
		if len(res.Matches) != 2 || res.ExcludedTests != 0 {
			t.Fatalf("got %d matches, excluded=%d; want 2, 0", len(res.Matches), res.ExcludedTests)
		}
	})

	t.Run("explicit test file path still matches without IncludeTests", func(t *testing.T) {
		res, err := svc.Grep(context.Background(), GrepOptions{
			Pattern: "needle",
			Path:    "pkg/app_test.go",
			Limit:   DefaultLimit,
			MaxCols: DefaultMaxCols,
		})
		if err != nil {
			t.Fatalf("Grep failed: %v", err)
		}
		if len(res.Matches) != 2 {
			// fakeRepo ignores Path filter, so both files are visited when includeTests is enabled by explicit test path.
			t.Fatalf("got %d matches, want 2", len(res.Matches))
		}
	})

	t.Run("context out of range rejected", func(t *testing.T) {
		_, err := svc.Grep(context.Background(), GrepOptions{
			Pattern: "needle",
			Limit:   DefaultLimit,
			MaxCols: DefaultMaxCols,
			Context: MaxContext + 1,
		})
		var ae *apperr.AppError
		if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidArgs {
			t.Fatalf("got err=%v, want E_INVALID_ARGS", err)
		}
	})
}

func TestServiceGrepRegexMode(t *testing.T) {
	repo := &fakeRepo{
		files: []memFile{
			{relPath: "a.go", data: []byte("err := VerifySession(ctx)\nvar verify_token = 1\nfunc VerifyUser() {}\n")},
		},
	}
	svc := NewService(repo)
	res, err := svc.Grep(context.Background(), GrepOptions{
		Pattern: "re:verify(session|user)",
		Limit:   DefaultLimit,
		MaxCols: DefaultMaxCols,
	})
	if err != nil {
		t.Fatalf("Grep regex failed: %v", err)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("got %d matches, want 2: %+v", len(res.Matches), res.Matches)
	}
	if res.Matches[0].LineNum != 1 || res.Matches[1].LineNum != 3 {
		t.Errorf("unexpected match lines: %+v", res.Matches)
	}
}

func TestServiceGrepMaxColsTruncationMultibyte(t *testing.T) {
	// 25 Japanese runes + "MATCH"
	longLine := "MATCH:" + strings.Repeat("あ", 25)
	exactLine := "MATCH:" + strings.Repeat("い", 14) // 6 + 14 = 20 runes

	repo := &fakeRepo{
		files: []memFile{
			{relPath: "jp.txt", data: []byte(exactLine + "\n" + longLine + "\n")},
		},
	}
	svc := NewService(repo)
	res, err := svc.Grep(context.Background(), GrepOptions{
		Pattern: "MATCH",
		Limit:   DefaultLimit,
		MaxCols: 20,
	})
	if err != nil {
		t.Fatalf("Grep failed: %v", err)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("got %d matches, want 2", len(res.Matches))
	}
	if res.Matches[0].Content != exactLine {
		t.Errorf("exact-length line altered: got %q, want %q", res.Matches[0].Content, exactLine)
	}
	wantTrunc := "MATCH:" + strings.Repeat("あ", 14) + TruncatedSuffix
	if res.Matches[1].Content != wantTrunc {
		t.Errorf("truncated line = %q, want %q", res.Matches[1].Content, wantTrunc)
	}
	if !utf8.ValidString(res.Matches[1].Content) {
		t.Errorf("truncated line is not valid UTF-8")
	}
}

func TestServiceGrepLimitExactAndOverflowStopsWalk(t *testing.T) {
	files := []memFile{
		{relPath: "a.txt", data: []byte("hit 1\nhit 2\n")},
		{relPath: "b.txt", data: []byte("hit 3\n")},
		{relPath: "c.txt", data: []byte("hit 4\n")},
		{relPath: "d.txt", data: []byte("hit 5\n")},
	}

	t.Run("exact limit not truncated", func(t *testing.T) {
		repo := &fakeRepo{files: files[:2]} // 3 hits total
		svc := NewService(repo)
		res, err := svc.Grep(context.Background(), GrepOptions{
			Pattern: "hit",
			Limit:   3,
			MaxCols: DefaultMaxCols,
		})
		if err != nil {
			t.Fatalf("Grep failed: %v", err)
		}
		if res.Truncated {
			t.Errorf("Truncated = true, want false at exact limit")
		}
		if len(res.Matches) != 3 {
			t.Errorf("len(Matches) = %d, want 3", len(res.Matches))
		}
	})

	t.Run("limit + 1 sets truncated and stops walking remaining files", func(t *testing.T) {
		repo := &fakeRepo{files: files} // 5 hits across 4 files
		svc := NewService(repo)
		res, err := svc.Grep(context.Background(), GrepOptions{
			Pattern: "hit",
			Limit:   3,
			MaxCols: DefaultMaxCols,
		})
		if err != nil {
			t.Fatalf("Grep failed: %v", err)
		}
		if !res.Truncated {
			t.Errorf("Truncated = false, want true")
		}
		if len(res.Matches) != 3 {
			t.Errorf("len(Matches) = %d, want 3", len(res.Matches))
		}
		// 4th hit is in c.txt (file index 2), so d.txt must not be visited.
		if repo.visited != 3 {
			t.Errorf("visited = %d files, want 3 (should stop on limit+1)", repo.visited)
		}
	})
}

func TestServiceGrepValidationBoundaries(t *testing.T) {
	svc := NewService(&fakeRepo{})

	cases := []struct {
		name string
		opts GrepOptions
	}{
		{name: "empty pattern", opts: GrepOptions{Pattern: "", Limit: 50, MaxCols: 200}},
		{name: "whitespace pattern", opts: GrepOptions{Pattern: "   \t ", Limit: 50, MaxCols: 200}},
		{name: "empty regex", opts: GrepOptions{Pattern: "re:", Limit: 50, MaxCols: 200}},
		{name: "invalid regex", opts: GrepOptions{Pattern: "re:[unclosed", Limit: 50, MaxCols: 200}},
		{name: "limit below min", opts: GrepOptions{Pattern: "ok", Limit: 0, MaxCols: 200}},
		{name: "limit above max", opts: GrepOptions{Pattern: "ok", Limit: 201, MaxCols: 200}},
		{name: "max-cols below min", opts: GrepOptions{Pattern: "ok", Limit: 50, MaxCols: 19}},
		{name: "max-cols above max", opts: GrepOptions{Pattern: "ok", Limit: 50, MaxCols: 1001}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Grep(context.Background(), tc.opts)
			var ae *apperr.AppError
			if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidArgs {
				t.Errorf("err = %v, want E_INVALID_ARGS", err)
			}
		})
	}

	// Valid boundary values must succeed.
	validCases := []GrepOptions{
		{Pattern: "ok", Limit: MinLimit, MaxCols: MinMaxCols},
		{Pattern: "ok", Limit: MaxLimit, MaxCols: MaxMaxCols},
	}
	for _, opts := range validCases {
		if _, err := svc.Grep(context.Background(), opts); err != nil {
			t.Errorf("expected valid boundary opts %+v to succeed, got %v", opts, err)
		}
	}
}
