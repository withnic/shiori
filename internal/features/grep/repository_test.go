package grep

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/ignore"
)

func writeTestFile(t *testing.T, root, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestFSRepositoryFiltersAndDeterministicOrder(t *testing.T) {
	root := t.TempDir()

	// Normal files designed to verify strict POSIX ascending order:
	// "a-b/file.txt" < "a/file.txt" because '-' (45) < '/' (47).
	writeTestFile(t, root, "a/file.txt", []byte("NEEDLE in a\n"))
	writeTestFile(t, root, "a-b/file.txt", []byte("NEEDLE in a-b\n"))
	writeTestFile(t, root, "z.go", []byte("NEEDLE in z\n"))

	// .gitignore rules (root and subdir).
	writeTestFile(t, root, ".gitignore", []byte("ignored.txt\n!*.env\n"))
	writeTestFile(t, root, "ignored.txt", []byte("NEEDLE ignored\n"))
	writeTestFile(t, root, "sub/.gitignore", []byte("local.txt\n"))
	writeTestFile(t, root, "sub/local.txt", []byte("NEEDLE sub ignored\n"))
	writeTestFile(t, root, "sub/kept.txt", []byte("NEEDLE sub kept\n"))

	// Protected files (must always be excluded, even with negation in .gitignore).
	writeTestFile(t, root, ".env", []byte("NEEDLE secret\n"))
	writeTestFile(t, root, "sub/.env.local", []byte("NEEDLE sub secret\n"))
	writeTestFile(t, root, ".git/config", []byte("NEEDLE git\n"))
	writeTestFile(t, root, ".shiori/index.tsv", []byte("NEEDLE shiori\n"))

	// Standard noise files and excluded directories.
	writeTestFile(t, root, "package-lock.json", []byte("NEEDLE lock\n"))
	writeTestFile(t, root, "Cargo.lock", []byte("NEEDLE cargo\n"))
	writeTestFile(t, root, "go.sum", []byte("NEEDLE gosum\n"))
	writeTestFile(t, root, "app.min.js", []byte("NEEDLE min\n"))
	writeTestFile(t, root, "logo.svg", []byte("NEEDLE svg\n"))
	writeTestFile(t, root, "node_modules/pkg/index.js", []byte("NEEDLE nm\n"))
	writeTestFile(t, root, "dist/bundle.js", []byte("NEEDLE dist\n"))

	// Abnormal files: 0B, >1MB, binary, minified.
	writeTestFile(t, root, "empty.txt", nil)
	writeTestFile(t, root, "huge.txt", []byte("NEEDLE "+strings.Repeat("x", int(ignore.MaxFileSizeBytes))))
	writeTestFile(t, root, "binary.dat", []byte("NEEDLE\x00binary"))
	writeTestFile(t, root, "minified.js", []byte("NEEDLE "+strings.Repeat("a", 600)+"\n"))

	repo := NewFSRepository(root)
	var visited []string
	err := repo.WalkFiles(context.Background(), "", func(relPath string, data []byte) (bool, error) {
		visited = append(visited, relPath)
		return true, nil
	})
	if err != nil {
		t.Fatalf("WalkFiles failed: %v", err)
	}

	want := []string{".gitignore", "a-b/file.txt", "a/file.txt", "sub/.gitignore", "sub/kept.txt", "z.go"}
	if !reflect.DeepEqual(visited, want) {
		t.Errorf("visited = %v, want %v", visited, want)
	}
}

func TestFSRepositoryExplicitFileBypassesNoiseButKeepsAbnormalAndProtected(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, ".gitignore", []byte("ignored.txt\n"))
	writeTestFile(t, root, "package-lock.json", []byte("{\"name\":\"NEEDLE\"}\n"))
	writeTestFile(t, root, "ignored.txt", []byte("NEEDLE in ignored\n"))
	writeTestFile(t, root, "binary.dat", []byte("NEEDLE\x00bin"))
	writeTestFile(t, root, ".env", []byte("NEEDLE=1\n"))

	repo := NewFSRepository(root)
	svc := NewService(repo)

	for _, target := range []string{"package-lock.json", "ignored.txt"} {
		res, err := svc.Grep(context.Background(), GrepOptions{
			Pattern: "NEEDLE",
			Path:    target,
			Limit:   DefaultLimit,
			MaxCols: DefaultMaxCols,
		})
		if err != nil {
			t.Fatalf("Grep(%s) failed: %v", target, err)
		}
		if len(res.Matches) != 1 || res.Matches[0].RelPath != target {
			t.Errorf("Grep(%s) = %+v, want 1 match in %s", target, res.Matches, target)
		}
	}

	// Binary explicit file is skipped (0 matches, no error).
	res, err := svc.Grep(context.Background(), GrepOptions{
		Pattern: "NEEDLE",
		Path:    "binary.dat",
		Limit:   DefaultLimit,
		MaxCols: DefaultMaxCols,
	})
	if err != nil {
		t.Fatalf("Grep(binary.dat) failed: %v", err)
	}
	if len(res.Matches) != 0 {
		t.Errorf("expected 0 matches for binary file, got %+v", res.Matches)
	}

	// Protected file is rejected with E_INVALID_ARGS.
	_, err = svc.Grep(context.Background(), GrepOptions{
		Pattern: "NEEDLE",
		Path:    ".env",
		Limit:   DefaultLimit,
		MaxCols: DefaultMaxCols,
	})
	var ae *apperr.AppError
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidArgs {
		t.Errorf("Grep(.env) err = %v, want E_INVALID_ARGS", err)
	}

	// Non-existent path returns E_NOT_FOUND.
	_, err = svc.Grep(context.Background(), GrepOptions{
		Pattern: "NEEDLE",
		Path:    "does_not_exist.txt",
		Limit:   DefaultLimit,
		MaxCols: DefaultMaxCols,
	})
	if !errors.As(err, &ae) || ae.Code != apperr.CodeNotFound {
		t.Errorf("Grep(missing) err = %v, want E_NOT_FOUND", err)
	}
}
