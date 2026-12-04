package pathutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/gitclient"
)

func TestNormalizePOSIX(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`a\b\c.go`, "a/b/c.go"},
		{`./a/b/../c.go`, "a/c.go"},
		{"a//b///c.go", "a/b/c.go"},
		{"", "."},
		{".", "."},
	}
	for _, tc := range cases {
		if got := NormalizePOSIX(tc.in); got != tc.want {
			t.Errorf("NormalizePOSIX(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsProtected(t *testing.T) {
	protected := []string{
		".git",
		".git/config",
		".git./config",
		".GIT/HEAD",
		"sub/.git/config",
		".shiori",
		".shiori/index.tsv",
		".SHIORI /manifest.json",
		".env",
		".ENV",
		".env.",
		".env ",
		"sub/.env.local",
		"sub/.ENV.production",
		`sub\.env.local`,
	}
	for _, p := range protected {
		if !IsProtected(p) {
			t.Errorf("IsProtected(%q) = false, want true", p)
		}
	}

	allowed := []string{
		"main.go",
		".gitignore",
		".github/workflows/ci.yml",
		"src/env.go",
		"src/my.env",
		".envrc",
	}
	for _, p := range allowed {
		if IsProtected(p) {
			t.Errorf("IsProtected(%q) = true, want false", p)
		}
	}
}

func TestResolveRepoRootGitSubdir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}
	emptyCfg := filepath.Join(t.TempDir(), "empty.gitconfig")
	if err := os.WriteFile(emptyCfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	repo := t.TempDir()
	cmd := exec.Command("git", "init")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, string(out))
	}

	sub := filepath.Join(repo, "pkg", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveRepoRoot(sub, gitclient.New())
	if err != nil {
		t.Fatalf("ResolveRepoRoot: %v", err)
	}
	want, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, got, want)
}

func TestResolveRepoRootGitFileMarker(t *testing.T) {
	// Use a client whose git binary is missing so we exercise ancestor marker resolution.
	noGit := &gitclient.Client{GitBinary: "shiori-nonexistent-git-xyz"}

	repo := t.TempDir()
	// Simulate a git worktree/submodule where .git is a regular file.
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: /somewhere/else\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ResolveRepoRoot(sub, noGit)
	if err != nil {
		t.Fatalf("ResolveRepoRoot: %v", err)
	}
	want, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, got, want)
}

func TestResolveRepoRootShioriDirMarkerAndFallback(t *testing.T) {
	noGit := &gitclient.Client{GitBinary: "shiori-nonexistent-git-xyz"}

	// Case 1: .shiori/ directory marker.
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".shiori"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "nested", "dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveRepoRoot(sub, noGit)
	if err != nil {
		t.Fatalf("ResolveRepoRoot (.shiori): %v", err)
	}
	want, _ := filepath.EvalSymlinks(repo)
	assertSamePath(t, got, want)

	// Case 2: Non-Git fallback to workDir itself (bounded at temp outer dir so
	// ambient .git/.shiori in parent directories cannot affect the test).
	outer := t.TempDir()
	plain := filepath.Join(outer, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	gotPlain, err := resolveRepoRootWithCeiling(plain, noGit, outer)
	if err != nil {
		t.Fatalf("ResolveRepoRoot (fallback): %v", err)
	}
	wantPlain, _ := filepath.EvalSymlinks(plain)
	assertSamePath(t, gotPlain, wantPlain)
}

func TestResolveSafePathAllowedAndNotFound(t *testing.T) {
	repo := t.TempDir()
	subDir := filepath.Join(repo, "src")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(subDir, "main.go")
	if err := os.WriteFile(targetFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	realTarget, err := filepath.EvalSymlinks(targetFile)
	if err != nil {
		t.Fatal(err)
	}

	// Relative path.
	gotReal, gotRel, err := ResolveSafePath(repo, "src/main.go")
	if err != nil {
		t.Fatalf("ResolveSafePath(relative): %v", err)
	}
	assertSamePath(t, gotReal, realTarget)
	if gotRel != "src/main.go" {
		t.Errorf("rel = %q, want %q", gotRel, "src/main.go")
	}

	// Absolute path inside repo is accepted.
	gotRealAbs, gotRelAbs, err := ResolveSafePath(repo, targetFile)
	if err != nil {
		t.Fatalf("ResolveSafePath(abs inside repo): %v", err)
	}
	assertSamePath(t, gotRealAbs, realTarget)
	if gotRelAbs != "src/main.go" {
		t.Errorf("rel(abs) = %q, want %q", gotRelAbs, "src/main.go")
	}

	// Non-existent path inside repo returns E_NOT_FOUND.
	_, _, err = ResolveSafePath(repo, "src/does_not_exist.go")
	assertAppErrCode(t, err, apperr.CodeNotFound)
}

func TestResolveSafePathSecurityRejections(t *testing.T) {
	outer := t.TempDir()
	repo := filepath.Join(outer, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outer, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Create protected files inside repo to ensure they are rejected even when existing.
	for _, p := range []string{
		filepath.Join(repo, ".git", "config"),
		filepath.Join(repo, ".shiori", "index.tsv"),
		filepath.Join(repo, ".env"),
		filepath.Join(repo, "sub", ".env.local"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name     string
		userPath string
	}{
		{"parent traversal", "../outside.txt"},
		{"absolute outside repo", outsideFile},
		{"normalized escape", "a/../../x"},
		{".git/config", ".git/config"},
		{".shiori/index.tsv", ".shiori/index.tsv"},
		{".env", ".env"},
		{"sub/.env.local", "sub/.env.local"},
		{".ENV uppercase", ".ENV"},
		{".git./config trailing dot", ".git./config"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ResolveSafePath(repo, tc.userPath)
			assertAppErrCode(t, err, apperr.CodeInvalidArgs)
		})
	}
}

func TestResolveSafePathSymlinkRejections(t *testing.T) {
	outer := t.TempDir()
	repo := filepath.Join(outer, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outer, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(repo, ".env")
	if err := os.WriteFile(envFile, []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	escapeLink := filepath.Join(repo, "escape.txt")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Skipf("os.Symlink not supported in this environment: %v", err)
	}
	envLink := filepath.Join(repo, "envlink.txt")
	if err := os.Symlink(envFile, envLink); err != nil {
		t.Skipf("os.Symlink not supported in this environment: %v", err)
	}

	if _, _, err := ResolveSafePath(repo, "escape.txt"); err == nil {
		t.Fatalf("expected error for symlink escaping repo")
	} else {
		assertAppErrCode(t, err, apperr.CodeInvalidArgs)
	}

	if _, _, err := ResolveSafePath(repo, "envlink.txt"); err == nil {
		t.Fatalf("expected error for symlink pointing to .env")
	} else {
		assertAppErrCode(t, err, apperr.CodeInvalidArgs)
	}
}

func TestResolveSafePathWindowsSpecificRejections(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific path validation")
	}
	repo := t.TempDir()
	rootVol := filepath.VolumeName(repo)
	otherDrive := `Z:\other.txt`
	if strings.EqualFold(rootVol, "Z:") {
		otherDrive = `Y:\other.txt`
	}

	cases := []struct {
		name     string
		userPath string
	}{
		{"UNC path", `\\server\share\file.go`},
		{"UNC slash path", `//server/share/file.go`},
		{"different drive", otherDrive},
		{"drive-relative path", `C:foo`},
		{"alternate data stream", `main.go:stream`},
		{"alternate data stream DATA", `main.go::$DATA`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ResolveSafePath(repo, tc.userPath)
			assertAppErrCode(t, err, apperr.CodeInvalidArgs)
		})
	}
}

func assertAppErrCode(t *testing.T, err error, want apperr.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", want)
	}
	var ae *apperr.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("expected *apperr.AppError, got %T (%v)", err, err)
	}
	if ae.Code != want {
		t.Errorf("AppError.Code = %q (exit %d), want %q (exit %d); msg=%q",
			ae.Code, ae.ExitCode(), want, apperr.ExitCodeFor(want), ae.Error())
	}
}

func assertSamePath(t *testing.T, got, want string) {
	t.Helper()
	g := filepath.Clean(got)
	w := filepath.Clean(want)
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(g, w) {
			t.Errorf("path = %q, want %q", g, w)
		}
		return
	}
	if g != w {
		t.Errorf("path = %q, want %q", g, w)
	}
}
