package index

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFormatAndParseSymbolLineRoundTrip(t *testing.T) {
	cases := []SymbolEntry{
		{
			RelPath:    "internal/features/index/service.go",
			StartLine:  24,
			EndLine:    88,
			TotalLines: 215,
			Lang:       LangGo,
			Kind:       "method",
			Signature:  "func (s *SyncService) Sync(ctx context.Context, opts SyncOptions) (SyncReport, error)",
		},
		{
			RelPath:    "dir:v1/file (copy)/name:1-2 (3L).ts",
			StartLine:  10,
			EndLine:    25,
			TotalLines: 100,
			Lang:       LangTypeScript,
			Kind:       "class",
			Signature:  "export class PathEdgeCase",
		},
		{
			RelPath:    "web/app (legacy)/index.js",
			StartLine:  1,
			EndLine:    1,
			TotalLines: 1,
			Lang:       LangJavaScript,
			Kind:       "function",
			Signature:  "function init()",
		},
		{
			RelPath:    "crates/engine/src/lib.rs",
			StartLine:  15,
			EndLine:    64,
			TotalLines: 180,
			Lang:       LangRust,
			Kind:       "fn",
			Signature:  "pub async fn execute_plan(plan: &Plan) -> Result<Report, EngineError>",
		},
	}

	for _, want := range cases {
		line := FormatSymbolLine(want)
		got, err := ParseSymbolLine(line)
		if err != nil {
			t.Fatalf("ParseSymbolLine(%q) unexpected error: %v", line, err)
		}
		if got != want {
			t.Errorf("round-trip mismatch:\nline: %q\ngot:  %+v\nwant: %+v", line, got, want)
		}
	}
}

func TestParseSymbolLineErrors(t *testing.T) {
	badLines := []struct {
		name string
		line string
	}{
		{"empty", ""},
		{"too_few_fields", "a.go:1-2 (10L)\tgo\tfunc"},
		{"too_many_fields", "a.go:1-2 (10L)\tgo\tfunc\tfunc f()\textra"},
		{"contains_lf", "a.go:1-2 (10L)\tgo\tfunc\tfunc f()\n"},
		{"contains_cr", "a.go:1-2 (10L)\tgo\tfunc\tfunc f()\r"},
		{"missing_loc_format", "a.go\tgo\tfunc\tfunc f()"},
		{"empty_rel_path", ":1-2 (10L)\tgo\tfunc\tfunc f()"},
		{"start_zero", "a.go:0-2 (10L)\tgo\tfunc\tfunc f()"},
		{"start_gt_end", "a.go:5-3 (10L)\tgo\tfunc\tfunc f()"},
		{"end_gt_total", "a.go:1-11 (10L)\tgo\tfunc\tfunc f()"},
		{"non_numeric", "a.go:a-b (10L)\tgo\tfunc\tfunc f()"},
		{"unknown_lang", "a.py:1-2 (10L)\tpy\tfunc\tdef f():"},
		{"empty_kind", "a.go:1-2 (10L)\tgo\t\tfunc f()"},
	}

	for _, tc := range badLines {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseSymbolLine(tc.line); err == nil {
				t.Errorf("ParseSymbolLine(%q) expected error, got nil", tc.line)
			}
		})
	}
}

func TestNormalizeSignature(t *testing.T) {
	t.Run("whitespace_compression", func(t *testing.T) {
		raw := "  \tfunc Foo(\r\n\ta int,\n\tb   string,\n)  error \t "
		want := "func Foo( a int, b string, ) error"
		if got := NormalizeSignature(raw); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("exact_160_runes_not_truncated", func(t *testing.T) {
		exact := strings.Repeat("a", 160)
		got := NormalizeSignature(exact)
		if got != exact {
			t.Errorf("160-rune string should not be truncated: len=%d", utf8.RuneCountInString(got))
		}
	})

	t.Run("161_runes_truncated_to_157_plus_ellipsis", func(t *testing.T) {
		over := strings.Repeat("a", 161)
		got := NormalizeSignature(over)
		want := strings.Repeat("a", 157) + "..."
		if got != want {
			t.Errorf("got len=%d %q, want len=%d %q", utf8.RuneCountInString(got), got, utf8.RuneCountInString(want), want)
		}
		if utf8.RuneCountInString(got) != 160 {
			t.Errorf("truncated rune count = %d, want 160", utf8.RuneCountInString(got))
		}
	})

	t.Run("multibyte_runes_exact_and_over", func(t *testing.T) {
		exactJP := strings.Repeat("あ", 160)
		if got := NormalizeSignature(exactJP); got != exactJP {
			t.Errorf("160-rune Japanese string should not be truncated")
		}

		overJP := strings.Repeat("あ", 161)
		got := NormalizeSignature(overJP)
		want := strings.Repeat("あ", 157) + "..."
		if got != want {
			t.Errorf("multibyte truncation mismatch: got rune len %d, want %d", utf8.RuneCountInString(got), utf8.RuneCountInString(want))
		}
		if !utf8.ValidString(got) {
			t.Errorf("truncated string is not valid UTF-8")
		}
	})
}

func TestSortSymbols(t *testing.T) {
	entries := []SymbolEntry{
		{RelPath: "b.go", StartLine: 1, EndLine: 5, Kind: "func", Signature: "func B()"},
		{RelPath: "a.go", StartLine: 10, EndLine: 20, Kind: "var", Signature: "var Z = 1"},
		{RelPath: "a.go", StartLine: 10, EndLine: 20, Kind: "var", Signature: "var A = 1"},
		{RelPath: "a.go", StartLine: 10, EndLine: 20, Kind: "const", Signature: "const C = 1"},
		{RelPath: "a.go", StartLine: 10, EndLine: 15, Kind: "var", Signature: "var Early = 1"},
		{RelPath: "a.go", StartLine: 2, EndLine: 4, Kind: "type", Signature: "type T int"},
	}

	SortSymbols(entries)

	want := []SymbolEntry{
		{RelPath: "a.go", StartLine: 2, EndLine: 4, Kind: "type", Signature: "type T int"},
		{RelPath: "a.go", StartLine: 10, EndLine: 15, Kind: "var", Signature: "var Early = 1"},
		{RelPath: "a.go", StartLine: 10, EndLine: 20, Kind: "const", Signature: "const C = 1"},
		{RelPath: "a.go", StartLine: 10, EndLine: 20, Kind: "var", Signature: "var A = 1"},
		{RelPath: "a.go", StartLine: 10, EndLine: 20, Kind: "var", Signature: "var Z = 1"},
		{RelPath: "b.go", StartLine: 1, EndLine: 5, Kind: "func", Signature: "func B()"},
	}

	if !reflect.DeepEqual(entries, want) {
		t.Errorf("SortSymbols mismatch:\ngot:  %+v\nwant: %+v", entries, want)
	}
}

func TestCountLinesAndNormalizeLF(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"empty", "", 0},
		{"single_no_nl", "a", 1},
		{"single_nl", "a\n", 1},
		{"two_no_trailing_nl", "a\nb", 2},
		{"two_with_trailing_nl", "a\nb\n", 2},
		{"crlf_with_trailing", "a\r\nb\r\n", 2},
		{"crlf_without_trailing", "a\r\nb", 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CountLines([]byte(tc.src)); got != tc.want {
				t.Errorf("CountLines(%q) = %d, want %d", tc.src, got, tc.want)
			}
		})
	}
}

func TestParserRegistry(t *testing.T) {
	reg := NewParserRegistry()

	lang, p, ok := reg.Lookup("cmd/shiori/main.go")
	if !ok || lang != LangGo || p == nil {
		t.Fatalf("expected Go parser for .go, got lang=%q parser=%v ok=%v", lang, p, ok)
	}

	// Case-insensitive extension lookup.
	lang, p, ok = reg.Lookup("MAIN.GO")
	if !ok || lang != LangGo || p == nil {
		t.Fatalf("expected Go parser for .GO, got lang=%q parser=%v ok=%v", lang, p, ok)
	}

	// Registered TypeScript/JavaScript extensions (including uppercase).
	for path, wantLang := range map[string]Language{
		"a.ts":  LangTypeScript,
		"a.tsx": LangTypeScript,
		"a.mts": LangTypeScript,
		"a.cts": LangTypeScript,
		"A.TSX": LangTypeScript,
		"a.js":  LangJavaScript,
		"a.jsx": LangJavaScript,
		"A.JSX": LangJavaScript,
	} {
		gotLang, p, ok := reg.Lookup(path)
		if !ok || gotLang != wantLang || p == nil {
			t.Errorf("Lookup(%q) = (%q, %v, %v), want (%q, non-nil, true)", path, gotLang, p, ok, wantLang)
		}
	}

	// Supported extension without a registered parser yet (Phase 03b).
	if gotLang, supported := reg.LanguageForPath("a.rs"); !supported || gotLang != LangRust {
		t.Errorf("LanguageForPath(%q) = (%q, %v), want (%q, true)", "a.rs", gotLang, supported, LangRust)
	}
	if _, _, ok := reg.Lookup("a.rs"); ok {
		t.Errorf("Lookup(%q) expected ok=false before Rust parser registration", "a.rs")
	}

	// Unsupported extension.
	if _, supported := reg.LanguageForPath("README.md"); supported {
		t.Errorf("expected README.md to be unsupported")
	}
}
