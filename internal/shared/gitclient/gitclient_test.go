package gitclient

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func isolateGitConfig(t *testing.T) {
	t.Helper()
	emptyCfg := filepath.Join(t.TempDir(), "empty.gitconfig")
	if err := os.WriteFile(emptyCfg, nil, 0o600); err != nil {
		t.Fatalf("create empty gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func evalSamePath(t *testing.T, a, b string) {
	t.Helper()
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		ra = filepath.Clean(a)
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		rb = filepath.Clean(b)
	}
	if !stringsEqualPath(ra, rb) {
		t.Errorf("path mismatch: got %q, want %q", ra, rb)
	}
}

func stringsEqualPath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b) ||
		(os.PathSeparator == '\\' && equalFoldASCIIOrUnicode(a, b))
}

func equalFoldASCIIOrUnicode(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b) || equalFold(filepath.Clean(a), filepath.Clean(b))
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func TestClientGitRepo(t *testing.T) {
	requireGit(t)
	isolateGitConfig(t)

	repo := t.TempDir()
	runGit(t, repo, "init")
	runGit(t, repo, "config", "user.email", "you@example.com")
	runGit(t, repo, "config", "user.name", "Test User")

	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	c := New()

	top, err := c.ShowToplevel(sub)
	if err != nil {
		t.Fatalf("ShowToplevel: %v", err)
	}
	evalSamePath(t, top, repo)

	hooks, err := c.HooksPath(sub)
	if err != nil {
		t.Fatalf("HooksPath: %v", err)
	}
	evalSamePath(t, hooks, filepath.Join(repo, ".git", "hooks"))

	cfgHooks, err := c.ConfiguredHooksPath(sub)
	if err != nil {
		t.Fatalf("ConfiguredHooksPath (unset): %v", err)
	}
	if cfgHooks != "" {
		t.Errorf("ConfiguredHooksPath = %q, want empty", cfgHooks)
	}

	runGit(t, repo, "config", "core.hooksPath", ".githooks")
	cfgHooks, err = c.ConfiguredHooksPath(sub)
	if err != nil {
		t.Fatalf("ConfiguredHooksPath (set): %v", err)
	}
	if cfgHooks != ".githooks" {
		t.Errorf("ConfiguredHooksPath = %q, want %q", cfgHooks, ".githooks")
	}

	// Test StagedPaths with Japanese filename and rename.
	oldFile := filepath.Join(repo, "old.go")
	if err := os.WriteFile(oldFile, []byte("package main\nfunc old() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "old.go")
	runGit(t, repo, "commit", "-m", "initial")

	// Rename old.go -> new.go and add a Japanese file.
	runGit(t, repo, "mv", "old.go", "new.go")
	jpFile := filepath.Join(repo, "日本語ファイル.go")
	if err := os.WriteFile(jpFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "日本語ファイル.go")

	staged, err := c.StagedPaths(sub)
	if err != nil {
		t.Fatalf("StagedPaths: %v", err)
	}
	sort.Strings(staged)
	want := []string{"new.go", "old.go", "日本語ファイル.go"}
	sort.Strings(want)
	if !reflect.DeepEqual(staged, want) {
		t.Errorf("StagedPaths = %v, want %v", staged, want)
	}
}

func TestClientNonGitDir(t *testing.T) {
	requireGit(t)
	isolateGitConfig(t)

	dir := t.TempDir()
	c := New()

	if _, err := c.ShowToplevel(dir); !errors.Is(err, ErrNotGitRepo) {
		t.Errorf("ShowToplevel err = %v, want ErrNotGitRepo", err)
	}
	if _, err := c.HooksPath(dir); !errors.Is(err, ErrNotGitRepo) {
		t.Errorf("HooksPath err = %v, want ErrNotGitRepo", err)
	}
	if _, err := c.StagedPaths(dir); !errors.Is(err, ErrNotGitRepo) {
		t.Errorf("StagedPaths err = %v, want ErrNotGitRepo", err)
	}
	if got, err := c.ConfiguredHooksPath(dir); err != nil || got != "" {
		t.Errorf("ConfiguredHooksPath = (%q, %v), want (\"\", nil)", got, err)
	}
}

func TestClientMissingGitBinary(t *testing.T) {
	dir := t.TempDir()
	c := &Client{GitBinary: "shiori-nonexistent-git-binary-xyz"}

	if _, err := c.ShowToplevel(dir); !errors.Is(err, ErrGitUnavailable) {
		t.Errorf("ShowToplevel err = %v, want ErrGitUnavailable", err)
	} else if !IsNotGit(err) {
		t.Errorf("IsNotGit(%v) = false, want true", err)
	}
	if _, err := c.HooksPath(dir); !errors.Is(err, ErrGitUnavailable) {
		t.Errorf("HooksPath err = %v, want ErrGitUnavailable", err)
	}
	if _, err := c.ConfiguredHooksPath(dir); !errors.Is(err, ErrGitUnavailable) {
		t.Errorf("ConfiguredHooksPath err = %v, want ErrGitUnavailable", err)
	}
	if _, err := c.StagedPaths(dir); !errors.Is(err, ErrGitUnavailable) {
		t.Errorf("StagedPaths err = %v, want ErrGitUnavailable", err)
	}
}
