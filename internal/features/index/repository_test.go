package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"shiori/internal/shared/apperr"
)

func TestFSRepository_InspectFiles_SkipsMissingAndNonDirParent(t *testing.T) {
	root := t.TempDir()

	if err := os.WriteFile(filepath.Join(root, "ok.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Replace what looks like a parent directory with a regular file.
	if err := os.WriteFile(filepath.Join(root, "notadir"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}

	repo := NewFSRepository(root, nil, nil, nil)
	stats, err := repo.InspectFiles(context.Background(), []string{
		"ok.go",
		"missing.go",
		"missingdir/child.go",
		"notadir/child.go",
	})
	if err != nil {
		t.Fatalf("InspectFiles returned unexpected error: %v", err)
	}
	if len(stats) != 1 || stats[0].RelPath != "ok.go" {
		t.Fatalf("expected only [ok.go], got %+v", stats)
	}
}

func TestFSRepository_InspectFiles_SkipsSymlinks(t *testing.T) {
	root := t.TempDir()

	if err := os.WriteFile(filepath.Join(root, "real.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real.go"), filepath.Join(root, "link.go")); err != nil {
		t.Skipf("symlink creation unavailable in this environment: %v", err)
	}

	repo := NewFSRepository(root, nil, nil, nil)
	stats, err := repo.InspectFiles(context.Background(), []string{"real.go", "link.go"})
	if err != nil {
		t.Fatalf("InspectFiles returned unexpected error: %v", err)
	}
	if len(stats) != 1 || stats[0].RelPath != "real.go" {
		t.Fatalf("expected only [real.go], got %+v", stats)
	}
}

func TestFSRepository_InspectFiles_ENOTDIRSkipped(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "sub")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(subDir, "child.go")

	repo := NewFSRepository(root, nil, nil, nil)
	repo.lstat = func(p string) (os.FileInfo, error) {
		if p == target {
			return nil, &os.PathError{Op: "lstat", Path: p, Err: syscall.ENOTDIR}
		}
		return os.Lstat(p)
	}

	stats, err := repo.InspectFiles(context.Background(), []string{"sub/child.go"})
	if err != nil {
		t.Fatalf("expected ENOTDIR to be skipped without error, got: %v", err)
	}
	if len(stats) != 0 {
		t.Fatalf("expected empty stats, got %+v", stats)
	}
}

func TestFSRepository_InspectFiles_LstatPermissionErrorReturnsIOFailure(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "sub")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(subDir, "secret.go")
	if err := os.WriteFile(filePath, []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		failPath string
	}{
		{name: "target file permission error", failPath: filePath},
		{name: "parent dir permission error", failPath: subDir},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := NewFSRepository(root, nil, nil, nil)
			repo.lstat = func(p string) (os.FileInfo, error) {
				if p == tc.failPath {
					return nil, &os.PathError{Op: "lstat", Path: p, Err: os.ErrPermission}
				}
				return os.Lstat(p)
			}

			_, err := repo.InspectFiles(context.Background(), []string{"sub/secret.go"})
			if err == nil {
				t.Fatalf("expected E_IO_FAILURE error, got nil")
			}
			var appErr *apperr.AppError
			if !errors.As(err, &appErr) {
				t.Fatalf("expected *apperr.AppError, got %T: %v", err, err)
			}
			if appErr.Code != apperr.CodeIOFailure {
				t.Fatalf("expected code %s, got %s (%v)", apperr.CodeIOFailure, appErr.Code, err)
			}
		})
	}
}

func TestNormalizeStagedPaths(t *testing.T) {
	in := []string{
		"./a.go",
		"a.go",
		`sub\b.go`,
		"sub/b.go",
		"sub//c.go",
		"/leading.go",
		"../outside.go",
		"..",
		".",
		"",
		"bad\tname.go",
		"bad\nname.go",
		"bad\rname.go",
		"pkg/sub/../d.go",
	}
	want := []string{
		"a.go",
		"sub/b.go",
		"sub/c.go",
		"leading.go",
		"pkg/d.go",
	}
	got := normalizeStagedPaths(in)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeStagedPaths mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}
