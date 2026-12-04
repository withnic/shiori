package archtest

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var coreForbiddenImports = map[string]bool{
	"os":                               true,
	"os/exec":                          true,
	"io/fs":                            true,
	"path/filepath":                    true,
	"net":                              true,
	"net/http":                         true,
	"database/sql":                     true,
	"github.com/spf13/cobra":           true,
	"shiori/internal/shared/osfs":      true,
	"shiori/internal/shared/gitclient": true,
	"shiori/internal/shared/pathutil":  true,
}

var presentationForbiddenImports = map[string]bool{
	"database/sql": true,
	"os/exec":      true,
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found from %s", dir)
		}
		dir = parent
	}
}

func checkCoreSource(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}

	var violations []string
	aliasToPath := make(map[string]string)
	dotImports := make(map[string]bool)

	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		pos := fset.Position(imp.Pos())
		if coreForbiddenImports[impPath] {
			violations = append(violations, fmt.Sprintf("%s:%d: forbidden Core import %q", filename, pos.Line, impPath))
		}
		if imp.Name != nil {
			switch imp.Name.Name {
			case "_":
				// Blank import cannot be referenced.
			case ".":
				dotImports[impPath] = true
			default:
				aliasToPath[imp.Name.Name] = impPath
			}
		} else {
			aliasToPath[path.Base(impPath)] = impPath
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			ident, ok := node.X.(*ast.Ident)
			if !ok {
				return true
			}
			pkgPath := aliasToPath[ident.Name]
			selName := node.Sel.Name
			pos := fset.Position(node.Pos())
			if pkgPath == "fmt" && strings.HasPrefix(selName, "Print") {
				violations = append(violations, fmt.Sprintf("%s:%d: forbidden Core call %s.%s (fmt.Print*)", filename, pos.Line, ident.Name, selName))
			}
			if pkgPath == "os" && (selName == "Stdout" || selName == "Stderr") {
				violations = append(violations, fmt.Sprintf("%s:%d: forbidden Core reference %s.%s", filename, pos.Line, ident.Name, selName))
			}
		case *ast.CallExpr:
			if dotImports["fmt"] {
				if id, ok := node.Fun.(*ast.Ident); ok && strings.HasPrefix(id.Name, "Print") {
					pos := fset.Position(node.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d: forbidden Core dot-imported call %s", filename, pos.Line, id.Name))
				}
			}
		}
		return true
	})

	return violations, nil
}

func checkPresentationSource(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}

	var violations []string
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if presentationForbiddenImports[impPath] {
			pos := fset.Position(imp.Pos())
			violations = append(violations, fmt.Sprintf("%s:%d: forbidden Presentation import %q", filename, pos.Line, impPath))
		}
	}
	return violations, nil
}

func TestCoreLayerDependencies(t *testing.T) {
	root := findRepoRoot(t)
	featuresDir := filepath.Join(root, "internal", "features")

	info, err := os.Stat(featuresDir)
	if errors.Is(err, os.ErrNotExist) {
		// Before internal/features/ is created (Phase 01), 0 files passes.
		return
	}
	if err != nil {
		t.Fatalf("stat %s: %v", featuresDir, err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", featuresDir)
	}

	var checked int
	var allViolations []string
	walkErr := filepath.WalkDir(featuresDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "repository.go" {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		violations, parseErr := checkCoreSource(p, nil)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", rel, parseErr)
		}
		checked++
		allViolations = append(allViolations, violations...)
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", featuresDir, walkErr)
	}
	if checked == 0 {
		t.Fatalf("%s exists but no Core .go files were checked", featuresDir)
	}
	for _, v := range allViolations {
		t.Error(v)
	}
}

func TestPresentationLayerDependencies(t *testing.T) {
	root := findRepoRoot(t)
	cliDir := filepath.Join(root, "internal", "cli")

	var checked int
	var allViolations []string
	walkErr := filepath.WalkDir(cliDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		violations, parseErr := checkPresentationSource(p, nil)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", rel, parseErr)
		}
		checked++
		allViolations = append(allViolations, violations...)
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", cliDir, walkErr)
	}
	if checked == 0 {
		t.Fatalf("%s exists but no Presentation .go files were checked", cliDir)
	}
	for _, v := range allViolations {
		t.Error(v)
	}
}

func TestArchCheckDetectsViolations(t *testing.T) {
	t.Run("core fmt.Println", func(t *testing.T) {
		src := `package sample
import "fmt"
func f() { fmt.Println("hi") }
`
		v, err := checkCoreSource("sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) == 0 {
			t.Fatalf("expected violation for fmt.Println, got none")
		}
	})

	t.Run("core aliased fmt.Printf", func(t *testing.T) {
		src := `package sample
import f "fmt"
func g() { f.Printf("%d", 1) }
`
		v, err := checkCoreSource("sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) == 0 {
			t.Fatalf("expected violation for aliased fmt.Printf, got none")
		}
	})

	t.Run("core aliased os import and Stdout", func(t *testing.T) {
		src := `package sample
import o "os"
func g() { _ = o.Stdout }
`
		v, err := checkCoreSource("sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) < 2 {
			t.Fatalf("expected both forbidden import and Stdout violations, got %v", v)
		}
	})

	t.Run("core forbidden shared fs import", func(t *testing.T) {
		src := `package sample
import "shiori/internal/shared/pathutil"
var _ = pathutil.NormalizePOSIX
`
		v, err := checkCoreSource("sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) == 0 {
			t.Fatalf("expected violation for pathutil import, got none")
		}
	})

	t.Run("core clean code passes", func(t *testing.T) {
		src := `package sample
import (
	"fmt"
	"go/parser"
	"path"
	"shiori/internal/shared/apperr"
)
func clean(p string) string {
	_ = parser.ParseComments
	_ = apperr.ExitOK
	return fmt.Sprintf("%s", path.Clean(p))
}
`
		v, err := checkCoreSource("sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) != 0 {
			t.Fatalf("expected no violations for clean Core code, got %v", v)
		}
	})

	t.Run("presentation forbidden os/exec", func(t *testing.T) {
		src := `package cli
import "os/exec"
var _ = exec.Command
`
		v, err := checkPresentationSource("bad_cli.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) == 0 {
			t.Fatalf("expected violation for os/exec in Presentation, got none")
		}
	})
}
