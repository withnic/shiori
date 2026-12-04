package slice

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"shiori/internal/shared/apperr"
)

type mockRepo struct {
	relPath string
	lines   []string
	err     error
}

func (m *mockRepo) ReadLines(userPath string) (string, []string, error) {
	if m.err != nil {
		return "", nil, m.err
	}
	rel := m.relPath
	if rel == "" {
		rel = userPath
	}
	return rel, m.lines, nil
}

func makeLines(n int) []string {
	lines := make([]string, n)
	for i := 0; i < n; i++ {
		lines[i] = fmt.Sprintf("line-%d", i+1)
	}
	return lines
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

func TestParseRange(t *testing.T) {
	t.Run("all", func(t *testing.T) {
		all, s, e, err := ParseRange("all")
		if err != nil || !all || s != 0 || e != 0 {
			t.Fatalf("ParseRange(all) = (%v, %d, %d, %v)", all, s, e, err)
		}
	})

	t.Run("valid numeric range including 0-10", func(t *testing.T) {
		all, s, e, err := ParseRange("0-10")
		if err != nil || all || s != 0 || e != 10 {
			t.Fatalf("ParseRange(0-10) = (%v, %d, %d, %v)", all, s, e, err)
		}
		all, s, e, err = ParseRange("5-5")
		if err != nil || all || s != 5 || e != 5 {
			t.Fatalf("ParseRange(5-5) = (%v, %d, %d, %v)", all, s, e, err)
		}
	})

	t.Run("invalid specs", func(t *testing.T) {
		invalid := []string{"", "10-5", "abc-10", "1-abc", "-1-5", "1--5", "10", "1-2-3", "ALL", "1-"}
		for _, spec := range invalid {
			_, _, _, err := ParseRange(spec)
			assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
		}
	})
}

func TestSliceClampingAndBounds(t *testing.T) {
	svc := NewService(&mockRepo{lines: makeLines(10)})

	t.Run("start < 1 clamps to 1", func(t *testing.T) {
		res, err := svc.Slice(SliceRequest{File: "a.go", StartLine: 0, EndLine: 3})
		if err != nil {
			t.Fatalf("Slice failed: %v", err)
		}
		if len(res.Lines) != 3 || res.Lines[0].LineNum != 1 || res.Lines[2].LineNum != 3 {
			t.Fatalf("unexpected lines: %+v", res.Lines)
		}
	})

	t.Run("end > total_lines clamps to total_lines", func(t *testing.T) {
		res, err := svc.Slice(SliceRequest{File: "a.go", StartLine: 8, EndLine: 50})
		if err != nil {
			t.Fatalf("Slice failed: %v", err)
		}
		if len(res.Lines) != 3 || res.Lines[0].LineNum != 8 || res.Lines[2].LineNum != 10 {
			t.Fatalf("unexpected lines: %+v", res.Lines)
		}
	})

	t.Run("start > total_lines returns E_INVALID_ARGS", func(t *testing.T) {
		_, err := svc.Slice(SliceRequest{File: "a.go", StartLine: 11, EndLine: 15})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})

	t.Run("range on 0-line file returns E_INVALID_ARGS", func(t *testing.T) {
		emptySvc := NewService(&mockRepo{lines: nil})
		_, err := emptySvc.Slice(SliceRequest{File: "empty.go", StartLine: 1, EndLine: 5})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
		_, err = emptySvc.Slice(SliceRequest{File: "empty.go", StartLine: 0, EndLine: 5})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})

	t.Run("context out of range returns E_INVALID_ARGS", func(t *testing.T) {
		_, err := svc.Slice(SliceRequest{File: "a.go", StartLine: 1, EndLine: 2, Context: -1})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
		_, err = svc.Slice(SliceRequest{File: "a.go", StartLine: 1, EndLine: 2, Context: 21})
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})
}

func TestSliceContextAnd250LineBoundary(t *testing.T) {
	svc := NewService(&mockRepo{lines: makeLines(300)})

	t.Run("context expands to exactly 250 lines -> OK", func(t *testing.T) {
		// 11..240 is 230 lines; with context=10 -> 1..250 = 250 lines.
		res, err := svc.Slice(SliceRequest{
			File:      "big.go",
			StartLine: 11,
			EndLine:   240,
			Context:   10,
		})
		if err != nil {
			t.Fatalf("250 lines should succeed: %v", err)
		}
		if len(res.Lines) != 250 || res.Lines[0].LineNum != 1 || res.Lines[249].LineNum != 250 {
			t.Fatalf("got %d lines (%d..%d), want 250 (1..250)",
				len(res.Lines), res.Lines[0].LineNum, res.Lines[len(res.Lines)-1].LineNum)
		}
	})

	t.Run("context expands to 251 lines -> E_SLICE_TOO_LARGE", func(t *testing.T) {
		// 11..241 is 231 lines; with context=10 -> 1..251 = 251 lines.
		_, err := svc.Slice(SliceRequest{
			File:      "big.go",
			StartLine: 11,
			EndLine:   241,
			Context:   10,
		})
		assertAppErrorCode(t, err, apperr.CodeSliceTooLarge)
	})

	t.Run("251 lines with --force -> OK", func(t *testing.T) {
		res, err := svc.Slice(SliceRequest{
			File:      "big.go",
			StartLine: 11,
			EndLine:   241,
			Context:   10,
			Force:     true,
		})
		if err != nil {
			t.Fatalf("--force should allow 251 lines: %v", err)
		}
		if len(res.Lines) != 251 {
			t.Fatalf("len(Lines) = %d, want 251", len(res.Lines))
		}
	})
}

func TestSliceAllBoundaryAndZeroLineFile(t *testing.T) {
	t.Run("80 lines with all -> OK", func(t *testing.T) {
		svc := NewService(&mockRepo{lines: makeLines(80)})
		res, err := svc.Slice(SliceRequest{File: "small.go", All: true, Context: 5})
		if err != nil {
			t.Fatalf("80 lines all should succeed: %v", err)
		}
		if len(res.Lines) != 80 || res.Lines[0].LineNum != 1 || res.Lines[79].LineNum != 80 {
			t.Fatalf("unexpected result: len=%d", len(res.Lines))
		}
	})

	t.Run("81 lines with all -> E_SLICE_TOO_LARGE", func(t *testing.T) {
		svc := NewService(&mockRepo{lines: makeLines(81)})
		_, err := svc.Slice(SliceRequest{File: "medium.go", All: true})
		assertAppErrorCode(t, err, apperr.CodeSliceTooLarge)
	})

	t.Run("81 lines with all and --force -> OK", func(t *testing.T) {
		svc := NewService(&mockRepo{lines: makeLines(81)})
		res, err := svc.Slice(SliceRequest{File: "medium.go", All: true, Force: true})
		if err != nil {
			t.Fatalf("81 lines all --force should succeed: %v", err)
		}
		if len(res.Lines) != 81 {
			t.Fatalf("len(Lines) = %d, want 81", len(res.Lines))
		}
	})

	t.Run("0-line file with all -> empty result, no error", func(t *testing.T) {
		svc := NewService(&mockRepo{lines: nil})
		res, err := svc.Slice(SliceRequest{File: "empty.go", All: true})
		if err != nil {
			t.Fatalf("0-line all should succeed: %v", err)
		}
		if res.TotalLines != 0 || len(res.Lines) != 0 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})
}

func TestSliceLineTruncationRunesAndMultibyte(t *testing.T) {
	exact300ASCII := strings.Repeat("a", 300)
	over300ASCII := strings.Repeat("b", 305)
	exact300JP := strings.Repeat("あ", 300)
	over300JP := strings.Repeat("漢", 301)

	svc := NewService(&mockRepo{
		lines: []string{exact300ASCII, over300ASCII, exact300JP, over300JP},
	})

	res, err := svc.Slice(SliceRequest{File: "long.txt", StartLine: 1, EndLine: 4})
	if err != nil {
		t.Fatalf("Slice failed: %v", err)
	}
	if len(res.Lines) != 4 {
		t.Fatalf("len(Lines) = %d, want 4", len(res.Lines))
	}

	if res.Lines[0].Truncated || res.Lines[0].Content != exact300ASCII {
		t.Errorf("line 1 should not be truncated")
	}
	if !res.Lines[1].Truncated || res.Lines[1].Content != strings.Repeat("b", 300)+TruncatedSuffix {
		t.Errorf("line 2 truncated content mismatch: len=%d", len(res.Lines[1].Content))
	}
	if res.Lines[2].Truncated || res.Lines[2].Content != exact300JP {
		t.Errorf("line 3 (300 multibyte runes) should not be truncated")
	}
	wantJP := strings.Repeat("漢", 300) + TruncatedSuffix
	if !res.Lines[3].Truncated || res.Lines[3].Content != wantJP {
		t.Errorf("line 4 (301 multibyte runes) mismatch: runes=%d", utf8.RuneCountInString(res.Lines[3].Content))
	}
}

func TestFSRepositoryEdgeCases(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "crlf.txt"), []byte("one\r\ntwo\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte("abc\x00def"), 0o644); err != nil {
		t.Fatal(err)
	}

	repo := NewFSRepository(root)

	t.Run("CRLF normalized", func(t *testing.T) {
		rel, lines, err := repo.ReadLines("crlf.txt")
		if err != nil {
			t.Fatalf("ReadLines failed: %v", err)
		}
		if rel != "crlf.txt" || len(lines) != 2 || lines[0] != "one" || lines[1] != "two" {
			t.Fatalf("got rel=%q lines=%q", rel, lines)
		}
	})

	t.Run("directory rejected as E_INVALID_ARGS", func(t *testing.T) {
		_, _, err := repo.ReadLines("sub")
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})

	t.Run("binary file rejected as E_INVALID_ARGS", func(t *testing.T) {
		_, _, err := repo.ReadLines("bin.dat")
		assertAppErrorCode(t, err, apperr.CodeInvalidArgs)
	})

	t.Run("missing file returns E_NOT_FOUND", func(t *testing.T) {
		_, _, err := repo.ReadLines("nope.txt")
		assertAppErrorCode(t, err, apperr.CodeNotFound)
	})
}

func TestParseSpec(t *testing.T) {
	file, all, start, end, err := ParseSpec("internal/runner/gate.go:97-130")
	if err != nil || file != "internal/runner/gate.go" || all || start != 97 || end != 130 {
		t.Fatalf("got (%q, %v, %d, %d, %v)", file, all, start, end, err)
	}

	file, all, start, end, err = ParseSpec("small.go:all")
	if err != nil || file != "small.go" || !all || start != 0 || end != 0 {
		t.Fatalf("got (%q, %v, %d, %d, %v)", file, all, start, end, err)
	}

	if _, _, _, _, err := ParseSpec("no_colon"); err == nil {
		t.Errorf("expected error for spec without colon")
	}
	if _, _, _, _, err := ParseSpec("file.go:30-10"); err == nil {
		t.Errorf("expected error for inverted range")
	}
}
