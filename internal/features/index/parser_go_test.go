package index

import (
	"reflect"
	"strings"
	"testing"
)

func TestGoParserExtractsAllSymbolKinds(t *testing.T) {
	src := `package sample

import "context"

const SingleConst = 42

const (
	First = iota
	Second
)

var SingleVar = "hello"

var (
	VarA, VarB = 1, 2
	VarMulti   = []string{
		"x",
		"y",
	}
)

type PlainAlias = string

type DefinedType int

type Box[T comparable] struct {
	Value T
}

type Reader[T any] interface {
	Read() (T, error)
}

type (
	GroupedStruct struct {
		ID int
	}
	GroupedAlias = int
)

func TopFunc(ctx context.Context, n int) error {
	return nil
}

func Map[T any, U any](in []T, fn func(T) U) []U {
	return nil
}

func (b *Box[T]) Set(v T) {
	b.Value = v
}

func (b Box[T]) Get() T {
	return b.Value
}

func BodylessDecl(x int) int
`

	p := NewGoParser()
	got, totalLines := p.Parse("internal/sample/sample.go", []byte(src))

	wantTotal := 57
	if totalLines != wantTotal {
		t.Fatalf("totalLines = %d, want %d", totalLines, wantTotal)
	}

	want := []SymbolEntry{
		{RelPath: "internal/sample/sample.go", StartLine: 5, EndLine: 5, TotalLines: wantTotal, Lang: LangGo, Kind: "const", Signature: "const SingleConst = 42"},
		{RelPath: "internal/sample/sample.go", StartLine: 8, EndLine: 8, TotalLines: wantTotal, Lang: LangGo, Kind: "const", Signature: "const First = iota"},
		{RelPath: "internal/sample/sample.go", StartLine: 9, EndLine: 9, TotalLines: wantTotal, Lang: LangGo, Kind: "const", Signature: "const Second"},
		{RelPath: "internal/sample/sample.go", StartLine: 12, EndLine: 12, TotalLines: wantTotal, Lang: LangGo, Kind: "var", Signature: `var SingleVar = "hello"`},
		{RelPath: "internal/sample/sample.go", StartLine: 15, EndLine: 15, TotalLines: wantTotal, Lang: LangGo, Kind: "var", Signature: "var VarA, VarB = 1, 2"},
		{RelPath: "internal/sample/sample.go", StartLine: 16, EndLine: 19, TotalLines: wantTotal, Lang: LangGo, Kind: "var", Signature: `var VarMulti = []string{ "x", "y", }`},
		{RelPath: "internal/sample/sample.go", StartLine: 22, EndLine: 22, TotalLines: wantTotal, Lang: LangGo, Kind: "type", Signature: "type PlainAlias = string"},
		{RelPath: "internal/sample/sample.go", StartLine: 24, EndLine: 24, TotalLines: wantTotal, Lang: LangGo, Kind: "type", Signature: "type DefinedType int"},
		{RelPath: "internal/sample/sample.go", StartLine: 26, EndLine: 28, TotalLines: wantTotal, Lang: LangGo, Kind: "struct", Signature: "type Box[T comparable] struct"},
		{RelPath: "internal/sample/sample.go", StartLine: 30, EndLine: 32, TotalLines: wantTotal, Lang: LangGo, Kind: "interface", Signature: "type Reader[T any] interface"},
		{RelPath: "internal/sample/sample.go", StartLine: 35, EndLine: 37, TotalLines: wantTotal, Lang: LangGo, Kind: "struct", Signature: "type GroupedStruct struct"},
		{RelPath: "internal/sample/sample.go", StartLine: 38, EndLine: 38, TotalLines: wantTotal, Lang: LangGo, Kind: "type", Signature: "type GroupedAlias = int"},
		{RelPath: "internal/sample/sample.go", StartLine: 41, EndLine: 43, TotalLines: wantTotal, Lang: LangGo, Kind: "func", Signature: "func TopFunc(ctx context.Context, n int) error"},
		{RelPath: "internal/sample/sample.go", StartLine: 45, EndLine: 47, TotalLines: wantTotal, Lang: LangGo, Kind: "func", Signature: "func Map[T any, U any](in []T, fn func(T) U) []U"},
		{RelPath: "internal/sample/sample.go", StartLine: 49, EndLine: 51, TotalLines: wantTotal, Lang: LangGo, Kind: "method", Signature: "func (b *Box[T]) Set(v T)"},
		{RelPath: "internal/sample/sample.go", StartLine: 53, EndLine: 55, TotalLines: wantTotal, Lang: LangGo, Kind: "method", Signature: "func (b Box[T]) Get() T"},
		{RelPath: "internal/sample/sample.go", StartLine: 57, EndLine: 57, TotalLines: wantTotal, Lang: LangGo, Kind: "func", Signature: "func BodylessDecl(x int) int"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("entries mismatch:\ngot (%d):\n%#v\nwant (%d):\n%#v", len(got), got, len(want), want)
	}
}

func TestGoParserCRLFMatchesLF(t *testing.T) {
	lf := "package p\n\ntype S struct {\n\tX int\n}\n\nfunc (s *S) Do() error {\n\treturn nil\n}\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")

	p := NewGoParser()
	gotLF, linesLF := p.Parse("p.go", []byte(lf))
	gotCRLF, linesCRLF := p.Parse("p.go", []byte(crlf))

	if linesLF != linesCRLF {
		t.Fatalf("line count mismatch: LF=%d CRLF=%d", linesLF, linesCRLF)
	}
	if !reflect.DeepEqual(gotLF, gotCRLF) {
		t.Fatalf("CRLF entries differ from LF:\nLF:   %+v\nCRLF: %+v", gotLF, gotCRLF)
	}
}

func TestGoParserPartialSyntaxErrorRescue(t *testing.T) {
	src := `package broken

type ValidStruct struct {
	Name string
}

func ValidFunc() int {
	return 1
}

func InProgress(x int {
	if x > 0
`

	p := NewGoParser()
	got, totalLines := p.Parse("broken.go", []byte(src))
	if totalLines == 0 {
		t.Fatalf("expected non-zero totalLines")
	}

	foundStruct := false
	foundFunc := false
	for _, e := range got {
		if e.StartLine < 1 || e.StartLine > e.EndLine || e.EndLine > totalLines {
			t.Errorf("invalid line range in rescued entry: %+v", e)
		}
		if e.Kind == "struct" && e.Signature == "type ValidStruct struct" && e.StartLine == 3 && e.EndLine == 5 {
			foundStruct = true
		}
		if e.Kind == "func" && e.Signature == "func ValidFunc() int" && e.StartLine == 7 && e.EndLine == 9 {
			foundFunc = true
		}
	}
	if !foundStruct || !foundFunc {
		t.Fatalf("failed to rescue valid declarations: foundStruct=%v foundFunc=%v got=%+v", foundStruct, foundFunc, got)
	}
}

func TestGoParserPartialSyntaxErrorRescueOverTenErrors(t *testing.T) {
	// Include more than 11 distinct-line syntax errors after valid declarations
	// to verify go/parser does not bail out and drop earlier symbols.
	src := `package broken

type ValidStruct struct {
	Name string
}

func ValidFunc() int {
	return 1
}

func err01( {
func err02( {
func err03( {
func err04( {
func err05( {
func err06( {
func err07( {
func err08( {
func err09( {
func err10( {
func err11( {
func err12( {
func err13( {
`

	p := NewGoParser()
	got, totalLines := p.Parse("many_errors.go", []byte(src))
	if totalLines == 0 {
		t.Fatalf("expected non-zero totalLines")
	}

	foundStruct := false
	foundFunc := false
	for _, e := range got {
		if e.StartLine < 1 || e.StartLine > e.EndLine || e.EndLine > totalLines {
			t.Errorf("invalid line range in rescued entry: %+v", e)
		}
		if e.Kind == "struct" && e.Signature == "type ValidStruct struct" && e.StartLine == 3 && e.EndLine == 5 {
			foundStruct = true
		}
		if e.Kind == "func" && e.Signature == "func ValidFunc() int" && e.StartLine == 7 && e.EndLine == 9 {
			foundFunc = true
		}
	}
	if !foundStruct || !foundFunc {
		t.Fatalf("failed to rescue valid declarations with >11 syntax errors: foundStruct=%v foundFunc=%v got=%+v", foundStruct, foundFunc, got)
	}
}

func TestGoParserEmptyAndCommentsOnly(t *testing.T) {
	p := NewGoParser()

	t.Run("empty", func(t *testing.T) {
		got, lines := p.Parse("empty.go", nil)
		if len(got) != 0 || lines != 0 {
			t.Fatalf("got (%v, %d), want (empty, 0)", got, lines)
		}
	})

	t.Run("comments_only_no_package", func(t *testing.T) {
		got, lines := p.Parse("comments.go", []byte("// only comments\n/* block */\n"))
		if len(got) != 0 || lines != 2 {
			t.Fatalf("got (%v, %d), want (empty, 2)", got, lines)
		}
	})

	t.Run("package_and_comments_only", func(t *testing.T) {
		got, lines := p.Parse("doc.go", []byte("// Package doc\npackage doc\n"))
		if len(got) != 0 || lines != 2 {
			t.Fatalf("got (%v, %d), want (empty, 2)", got, lines)
		}
	})
}
