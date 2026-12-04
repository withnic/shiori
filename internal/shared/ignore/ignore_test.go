package ignore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"shiori/internal/shared/apperr"
)

func TestGitIgnorePatterns(t *testing.T) {
	m := NewMatcher()
	m.AddGitIgnore("", []byte(strings.Join([]string{
		"# comment line",
		"",
		"   ",
		"*.log",
		"!important.log",
		"/root_only.txt",
		"logs/",
		"doc/**/*.pdf",
		"a/**/b.txt",
		"temp?.txt",
		`\#hash.txt`,
		"generated/**",
	}, "\n")))

	tests := []struct {
		path  string
		isDir bool
		want  bool
	}{
		// Comment & blank lines should not ignore anything.
		{path: "# comment line", isDir: false, want: false},
		// Escaped \#
		{path: "#hash.txt", isDir: false, want: true},
		{path: "sub/#hash.txt", isDir: false, want: true},
		// Wildcard * and negation !
		{path: "app.log", isDir: false, want: true},
		{path: "sub/app.log", isDir: false, want: true},
		{path: "important.log", isDir: false, want: false},
		{path: "sub/important.log", isDir: false, want: false},
		// Leading / (anchored to root)
		{path: "root_only.txt", isDir: false, want: true},
		{path: "sub/root_only.txt", isDir: false, want: false},
		// Trailing / (directory only)
		{path: "logs", isDir: true, want: true},
		{path: "logs", isDir: false, want: false},
		{path: "logs/app.txt", isDir: false, want: true},
		{path: "sub/logs", isDir: true, want: true},
		{path: "sub/logs/app.txt", isDir: false, want: true},
		// ** patterns
		{path: "doc/a.pdf", isDir: false, want: true},
		{path: "doc/x/y/a.pdf", isDir: false, want: true},
		{path: "other/doc/a.pdf", isDir: false, want: false},
		{path: "a/b.txt", isDir: false, want: true},
		{path: "a/x/b.txt", isDir: false, want: true},
		{path: "a/x/y/b.txt", isDir: false, want: true},
		{path: "generated", isDir: true, want: false},
		{path: "generated/file.go", isDir: false, want: true},
		{path: "generated/sub/file.go", isDir: false, want: true},
		// ? wildcard
		{path: "temp1.txt", isDir: false, want: true},
		{path: "temp12.txt", isDir: false, want: false},
	}

	for _, tc := range tests {
		got := m.IsIgnored(tc.path, tc.isDir)
		if got != tc.want {
			t.Errorf("IsIgnored(%q, isDir=%v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}
}

func TestSubdirectoryGitIgnorePrecedence(t *testing.T) {
	m := NewMatcher()
	// Add deeper .gitignore before root to verify depth sorting works regardless of order.
	m.AddGitIgnore("sub", []byte(strings.Join([]string{
		"!keep.log",
		"/local.txt",
		"*.tmp",
	}, "\n")))
	m.AddGitIgnore("", []byte(strings.Join([]string{
		"*.log",
		"!sub/override.tmp",
	}, "\n")))

	tests := []struct {
		path string
		want bool
	}{
		// Subdirectory negation overrides root ignore.
		{path: "sub/keep.log", want: false},
		{path: "keep.log", want: true},
		// Subdirectory anchored /local.txt only matches sub/local.txt.
		{path: "sub/local.txt", want: true},
		{path: "sub/deep/local.txt", want: false},
		{path: "local.txt", want: false},
		// Subdirectory ignore overrides root negation (deeper wins).
		{path: "sub/override.tmp", want: true},
	}

	for _, tc := range tests {
		got := m.IsIgnored(tc.path, false)
		if got != tc.want {
			t.Errorf("IsIgnored(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestNegationCannotReincludeProtectedOrDefaultExcluded(t *testing.T) {
	m := NewMatcher()
	m.AddGitIgnore("", []byte(strings.Join([]string{
		"!.env",
		"!.env.local",
		"!.git/",
		"!.git/config",
		"!.shiori/",
		"!.shiori/index.tsv",
		"!node_modules/",
		"!node_modules/pkg/index.js",
		"!dist/app.js",
		"!target/debug/app",
		"!vendor/lib.go",
	}, "\n")))

	cases := []struct {
		path  string
		isDir bool
	}{
		{path: ".env", isDir: false},
		{path: ".env.local", isDir: false},
		{path: "sub/.env", isDir: false},
		{path: ".ENV", isDir: false},
		{path: ".git", isDir: true},
		{path: ".git/config", isDir: false},
		{path: ".shiori", isDir: true},
		{path: ".shiori/index.tsv", isDir: false},
		{path: "node_modules", isDir: true},
		{path: "node_modules/pkg/index.js", isDir: false},
		{path: "web/node_modules/pkg/index.js", isDir: false},
		{path: "dist", isDir: true},
		{path: "dist/app.js", isDir: false},
		{path: "build/out.js", isDir: false},
		{path: "target/debug/app", isDir: false},
		{path: "vendor/lib.go", isDir: false},
		{path: ".next/cache.js", isDir: false},
		{path: ".turbo/cache.json", isDir: false},
	}

	for _, tc := range cases {
		if !m.IsIgnored(tc.path, tc.isDir) {
			t.Errorf("expected %q (isDir=%v) to remain ignored despite negation", tc.path, tc.isDir)
		}
	}
}

func TestStandardNoiseFiles(t *testing.T) {
	m := NewMatcher()
	noise := []string{
		"yarn.lock",
		"sub/poetry.lock",
		"package-lock.json",
		"Cargo.lock",
		"go.sum",
		"assets/app.min.js",
		"styles/site.min.css",
		"icons/logo.svg",
	}
	for _, p := range noise {
		if !IsNoiseFile(p) {
			t.Errorf("IsNoiseFile(%q) = false, want true", p)
		}
		if !m.IsIgnored(p, false) {
			t.Errorf("IsIgnored(%q) = false, want true", p)
		}
	}

	normal := []string{
		"main.go",
		"src/app.ts",
		"src/mini.js",
		"Cargo.toml",
		"go.mod",
	}
	for _, p := range normal {
		if IsNoiseFile(p) {
			t.Errorf("IsNoiseFile(%q) = true, want false", p)
		}
		if m.IsIgnored(p, false) {
			t.Errorf("IsIgnored(%q) = true, want false", p)
		}
	}
}

func TestIsAbnormalFile(t *testing.T) {
	line500 := strings.Repeat("a", 500)
	line501 := strings.Repeat("a", 501)
	multiByte500 := strings.Repeat("あ", 500)
	multiByte501 := strings.Repeat("あ", 501)

	tests := []struct {
		name   string
		size   int64
		sample []byte
		want   bool
	}{
		{name: "0 bytes", size: 0, sample: nil, want: true},
		{name: "exactly 1 MiB", size: 1_048_576, sample: []byte("package main\n"), want: false},
		{name: "1 MiB + 1 byte", size: 1_048_577, sample: []byte("package main\n"), want: true},
		{name: "binary with NUL", size: 10, sample: []byte{'a', 'b', 0x00, 'c'}, want: true},
		{name: "minified single line 500 runes (ok)", size: 500, sample: []byte(line500), want: false},
		{name: "minified single line 501 runes (skip)", size: 501, sample: []byte(line501), want: true},
		{name: "minified multibyte 500 runes (ok)", size: int64(len(multiByte500)), sample: []byte(multiByte500), want: false},
		{name: "minified multibyte 501 runes (skip)", size: int64(len(multiByte501)), sample: []byte(multiByte501), want: true},
		{
			name:   "5 lines avg 500 (ok)",
			size:   3000,
			sample: []byte(strings.Join([]string{line500, line500, line500, line500, line500, line501}, "\n") + "\n"),
			want:   false,
		},
		{
			name:   "5 lines avg 500.2 (skip)",
			size:   3000,
			sample: []byte(strings.Join([]string{line500, line500, line500, line500, line501}, "\r\n") + "\r\n"),
			want:   true,
		},
		{
			name:   "fewer than 5 lines avg 500 (ok)",
			size:   1002,
			sample: []byte(line500 + "\n" + line500 + "\n"),
			want:   false,
		},
		{
			name:   "fewer than 5 lines avg 500.5 (skip)",
			size:   1003,
			sample: []byte(line500 + "\n" + line501 + "\n"),
			want:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IsAbnormalFile(tc.size, tc.sample)
			if got != tc.want {
				t.Errorf("IsAbnormalFile(size=%d) = %v, want %v", tc.size, got, tc.want)
			}
		})
	}
}

func TestLoadMatcherFromDisk(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".gitignore"), []byte("!keep.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m, err := LoadMatcher(root)
	if err != nil {
		t.Fatalf("LoadMatcher failed: %v", err)
	}
	if !m.IsIgnored("app.log", false) {
		t.Errorf("expected app.log to be ignored")
	}
	if m.IsIgnored("sub/keep.log", false) {
		t.Errorf("expected sub/keep.log to be re-included by sub/.gitignore")
	}
}

func TestLoadMatcherErrors(t *testing.T) {
	t.Run("nonexistent repo root returns E_IO_FAILURE", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		_, err := LoadMatcher(missing)
		if err == nil {
			t.Fatal("expected error for nonexistent repo root, got nil")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *apperr.AppError, got %T: %v", err, err)
		}
		if appErr.Code != apperr.CodeIOFailure {
			t.Errorf("Code = %q, want %q", appErr.Code, apperr.CodeIOFailure)
		}
		if appErr.ExitCode() != apperr.ExitIOFailure {
			t.Errorf("ExitCode = %d, want %d", appErr.ExitCode(), apperr.ExitIOFailure)
		}
	})

	t.Run("file path as repo root returns E_IO_FAILURE", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "not-a-dir")
		if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadMatcher(filePath)
		if err == nil {
			t.Fatal("expected error when repo root is a file, got nil")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeIOFailure {
			t.Fatalf("expected E_IO_FAILURE, got %v", err)
		}
	})

	t.Run("unreadable gitignore returns E_IO_FAILURE", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadMatcher(root, func(string) ([]byte, error) {
			return nil, errors.New("permission denied")
		})
		if err == nil {
			t.Fatal("expected error when .gitignore cannot be read, got nil")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *apperr.AppError, got %T: %v", err, err)
		}
		if appErr.Code != apperr.CodeIOFailure {
			t.Errorf("Code = %q, want %q", appErr.Code, apperr.CodeIOFailure)
		}
		if appErr.ExitCode() != apperr.ExitIOFailure {
			t.Errorf("ExitCode = %d, want %d", appErr.ExitCode(), apperr.ExitIOFailure)
		}
	})
}
