package index

import (
	"go/ast"
	"go/parser"
	"go/token"
)

// GoParser parses Go source bytes in-memory using the standard go/token,
// go/parser, and go/ast packages.
type GoParser struct{}

// NewGoParser returns a new GoParser.
func NewGoParser() *GoParser {
	return &GoParser{}
}

// Parse extracts top-level Go symbols from src without performing any disk I/O.
// Partially valid files with syntax errors are rescued on a best-effort basis.
func (p *GoParser) Parse(relPath string, src []byte) ([]SymbolEntry, int) {
	norm := NormalizeLF(src)
	totalLines := countNormalizedLines(norm)
	if totalLines == 0 {
		return nil, 0
	}

	fset := token.NewFileSet()
	// Use AllErrors so go/parser does not bail out after 10 syntax errors and
	// discard valid earlier declarations in partially edited files.
	file, _ := parser.ParseFile(fset, relPath, norm, parser.AllErrors|parser.SkipObjectResolution)
	if file == nil {
		return nil, totalLines
	}

	var entries []SymbolEntry
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if entry, ok := extractGoFuncDecl(fset, relPath, norm, totalLines, d); ok {
				entries = append(entries, entry)
			}
		case *ast.GenDecl:
			if d.Tok != token.TYPE && d.Tok != token.CONST && d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if entry, ok := extractGoTypeSpec(fset, relPath, norm, totalLines, s); ok {
						entries = append(entries, entry)
					}
				case *ast.ValueSpec:
					if entry, ok := extractGoValueSpec(fset, relPath, norm, totalLines, d.Tok, s); ok {
						entries = append(entries, entry)
					}
				}
			}
		}
	}

	SortSymbols(entries)
	return entries, totalLines
}

func extractGoFuncDecl(fset *token.FileSet, relPath string, norm []byte, totalLines int, d *ast.FuncDecl) (SymbolEntry, bool) {
	if d == nil || d.Name == nil {
		return SymbolEntry{}, false
	}

	startLine, endLine, ok := nodeLineRange(fset, d.Pos(), d.End(), totalLines)
	if !ok {
		return SymbolEntry{}, false
	}

	startOff, ok1 := posOffset(fset, d.Pos(), len(norm))
	endOff, ok2 := posOffset(fset, d.End(), len(norm))
	if !ok1 || !ok2 || startOff > endOff {
		return SymbolEntry{}, false
	}

	sigEnd := endOff
	if d.Body != nil && d.Body.Lbrace.IsValid() {
		if lbraceOff, ok := posOffset(fset, d.Body.Lbrace, len(norm)); ok && lbraceOff >= startOff && lbraceOff <= endOff {
			sigEnd = lbraceOff
		}
	}

	sig := NormalizeSignature(string(norm[startOff:sigEnd]))
	if sig == "" {
		return SymbolEntry{}, false
	}

	kind := "func"
	if d.Recv != nil && len(d.Recv.List) > 0 {
		kind = "method"
	}

	return SymbolEntry{
		RelPath:    relPath,
		StartLine:  startLine,
		EndLine:    endLine,
		TotalLines: totalLines,
		Lang:       LangGo,
		Kind:       kind,
		Signature:  sig,
	}, true
}

func extractGoTypeSpec(fset *token.FileSet, relPath string, norm []byte, totalLines int, ts *ast.TypeSpec) (SymbolEntry, bool) {
	if ts == nil || ts.Name == nil {
		return SymbolEntry{}, false
	}

	startLine, endLine, ok := nodeLineRange(fset, ts.Pos(), ts.End(), totalLines)
	if !ok {
		return SymbolEntry{}, false
	}

	var kind string
	var sig string

	if !ts.Assign.IsValid() {
		switch ts.Type.(type) {
		case *ast.StructType:
			kind = "struct"
		case *ast.InterfaceType:
			kind = "interface"
		}
	}

	if kind == "struct" || kind == "interface" {
		header := ts.Name.Name
		if ts.TypeParams != nil && ts.TypeParams.Pos().IsValid() && ts.TypeParams.End().IsValid() {
			if nameOff, ok1 := posOffset(fset, ts.Name.Pos(), len(norm)); ok1 {
				if tpEndOff, ok2 := posOffset(fset, ts.TypeParams.End(), len(norm)); ok2 && tpEndOff >= nameOff {
					header = string(norm[nameOff:tpEndOff])
				}
			}
		}
		sig = NormalizeSignature("type " + header + " " + kind)
	} else {
		kind = "type"
		startOff, ok1 := posOffset(fset, ts.Pos(), len(norm))
		endOff, ok2 := posOffset(fset, ts.End(), len(norm))
		if !ok1 || !ok2 || startOff > endOff {
			return SymbolEntry{}, false
		}
		sig = NormalizeSignature("type " + string(norm[startOff:endOff]))
	}

	if sig == "" {
		return SymbolEntry{}, false
	}

	return SymbolEntry{
		RelPath:    relPath,
		StartLine:  startLine,
		EndLine:    endLine,
		TotalLines: totalLines,
		Lang:       LangGo,
		Kind:       kind,
		Signature:  sig,
	}, true
}

func extractGoValueSpec(fset *token.FileSet, relPath string, norm []byte, totalLines int, tok token.Token, vs *ast.ValueSpec) (SymbolEntry, bool) {
	if vs == nil || len(vs.Names) == 0 {
		return SymbolEntry{}, false
	}

	startLine, endLine, ok := nodeLineRange(fset, vs.Pos(), vs.End(), totalLines)
	if !ok {
		return SymbolEntry{}, false
	}

	startOff, ok1 := posOffset(fset, vs.Pos(), len(norm))
	endOff, ok2 := posOffset(fset, vs.End(), len(norm))
	if !ok1 || !ok2 || startOff > endOff {
		return SymbolEntry{}, false
	}

	kind := tok.String()
	sig := NormalizeSignature(kind + " " + string(norm[startOff:endOff]))
	if sig == "" {
		return SymbolEntry{}, false
	}

	return SymbolEntry{
		RelPath:    relPath,
		StartLine:  startLine,
		EndLine:    endLine,
		TotalLines: totalLines,
		Lang:       LangGo,
		Kind:       kind,
		Signature:  sig,
	}, true
}

func nodeLineRange(fset *token.FileSet, startPos, endPos token.Pos, totalLines int) (int, int, bool) {
	if !startPos.IsValid() || !endPos.IsValid() {
		return 0, 0, false
	}
	startLine := fset.Position(startPos).Line
	endLine := fset.Position(endPos).Line
	if endLine > totalLines {
		endLine = totalLines
	}
	if startLine < 1 || startLine > totalLines || endLine < startLine {
		return 0, 0, false
	}
	return startLine, endLine, true
}

func posOffset(fset *token.FileSet, pos token.Pos, srcLen int) (int, bool) {
	if !pos.IsValid() {
		return 0, false
	}
	off := fset.Position(pos).Offset
	if off < 0 || off > srcLen {
		return 0, false
	}
	return off, true
}
