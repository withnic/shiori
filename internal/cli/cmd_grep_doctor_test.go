package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shiori/internal/shared/apperr"
)

func isolateGitEnvWithCeiling(t *testing.T, ceilingDir string) {
	t.Helper()
	emptyConfig := filepath.Join(t.TempDir(), "empty_gitconfig")
	if err := os.WriteFile(emptyConfig, nil, 0o644); err != nil {
		t.Fatalf("write empty gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if ceilingDir != "" {
		t.Setenv("GIT_CEILING_DIRECTORIES", ceilingDir)
	}
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestGrepSecurityPathRejection(t *testing.T) {
	base := t.TempDir()
	isolateGitEnvWithCeiling(t, base)

	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside.txt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("SECRET_OUTSIDE\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeRepoFile(t, repo, ".env", "SECRET=env\n")
	writeRepoFile(t, repo, ".git/config", "SECRET=git\n")
	writeRepoFile(t, repo, ".shiori/index.tsv", "SECRET=shiori\n")
	writeRepoFile(t, repo, "main.go", "package main\nfunc main() {}\n")

	cases := []string{
		"../outside.txt",
		".env",
		".git",
		".git/config",
		".shiori",
		".shiori/index.tsv",
	}
	for _, p := range cases {
		t.Run("reject_"+p, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run([]string{"grep", "SECRET", p}, Deps{
				WorkDir: repo,
				Stdout:  &stdout,
				Stderr:  &stderr,
			})
			if code != apperr.ExitInvalidArgs {
				t.Errorf("grep %q exit = %d, want %d (stdout=%q stderr=%q)",
					p, code, apperr.ExitInvalidArgs, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("expected empty stdout on rejected path %q, got %q", p, stdout.String())
			}
		})
	}

	t.Run("reject_symlink_escape", func(t *testing.T) {
		linkPath := filepath.Join(repo, "escape_link.txt")
		if err := os.Symlink(outside, linkPath); err != nil {
			t.Skipf("os.Symlink unsupported in this environment: %v", err)
		}
		var stdout, stderr bytes.Buffer
		code := Run([]string{"grep", "SECRET", "escape_link.txt"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("grep symlink escape exit = %d, want %d (stderr=%q)",
				code, apperr.ExitInvalidArgs, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("expected empty stdout, got %q", stdout.String())
		}
	})
}

func TestGrepRepoScanExcludesEnvAndOutsideSymlink(t *testing.T) {
	base := t.TempDir()
	isolateGitEnvWithCeiling(t, base)

	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside_secret.txt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("SECRET_FROM_OUTSIDE\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeRepoFile(t, repo, ".env", "SECRET_FROM_ROOT_ENV\n")
	writeRepoFile(t, repo, "sub/.env.local", "SECRET_FROM_SUB_ENV\n")
	writeRepoFile(t, repo, "public.go", "package main\n// SECRET_PUBLIC_OK\n")

	symlinkCreated := true
	if err := os.Symlink(outside, filepath.Join(repo, "linked_outside.txt")); err != nil {
		symlinkCreated = false
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"grep", "SECRET"}, Deps{
		WorkDir: repo,
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if code != apperr.ExitOK {
		t.Fatalf("grep SECRET exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "public.go:2: // SECRET_PUBLIC_OK") {
		t.Errorf("stdout missing expected public match: %q", out)
	}
	for _, forbidden := range []string{"SECRET_FROM_ROOT_ENV", "SECRET_FROM_SUB_ENV", "SECRET_FROM_OUTSIDE"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("stdout leaked forbidden secret %q: %q", forbidden, out)
		}
	}
	if !symlinkCreated {
		t.Skip("symlink creation unavailable; .env exclusions verified, outside symlink check skipped")
	}
}

func TestGrepExplicitNoiseFileTruncationAndSubdir(t *testing.T) {
	base := t.TempDir()
	isolateGitEnvWithCeiling(t, base)

	repo := filepath.Join(base, "repo")
	writeRepoFile(t, repo, ".shiori/placeholder", "")
	writeRepoFile(t, repo, "package-lock.json", "{\n  \"token\": \"FINDME\"\n}\n")
	writeRepoFile(t, repo, "src/a.go", "package src\n// FINDME one\n// FINDME two\n")

	// Explicit noise file is searched.
	t.Run("explicit package-lock.json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"grep", "FINDME", "package-lock.json"}, Deps{
			WorkDir: filepath.Join(repo, "src"),
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), `package-lock.json:2:   "token": "FINDME"`) {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
	})

	// Limit truncation message on stderr, interspersed flags.
	t.Run("truncated stderr hint", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"grep", "FINDME", "--limit", "1", "src"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
		if len(lines) != 1 {
			t.Errorf("expected 1 match line, got %d: %q", len(lines), stdout.String())
		}
		wantHint := "... (truncated: showing 1 of 1+ matches. Narrow with path or stricter pattern)"
		if !strings.Contains(stderr.String(), wantHint) {
			t.Errorf("stderr = %q, want %q", stderr.String(), wantHint)
		}
	})

	// Zero matches -> empty stdout, exit 0.
	t.Run("zero matches", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"grep", "NO_SUCH_TOKEN_XYZ"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("exit = %d, want 0", code)
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Errorf("expected empty stdout/stderr, got stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})
}

func TestDoctorReadOnlyAndAllStates(t *testing.T) {
	base := t.TempDir()
	isolateGitEnvWithCeiling(t, base)

	repo := filepath.Join(base, "gitrepo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "init")
	writeRepoFile(t, repo, "main.go", "package main\nfunc Hello() {}\n")

	// 1. Uninitialized -> exit 2.
	{
		var stdout, stderr bytes.Buffer
		code := Run([]string{"doctor"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitNotFound {
			t.Fatalf("uninitialized doctor exit = %d, want %d (stdout=%q stderr=%q)",
				code, apperr.ExitNotFound, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "[error] index:") {
			t.Errorf("expected [error] index in stdout: %q", stdout.String())
		}
	}

	// 2. Initialize -> healthy -> exit 0, and .shiori/ contents & mtime unchanged.
	{
		var stdout, stderr bytes.Buffer
		if code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr}); code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
		}
	}

	shioriDir := filepath.Join(repo, ".shiori")
	idxPath := filepath.Join(shioriDir, "index.tsv")
	manPath := filepath.Join(shioriDir, "manifest.json")

	// Backdate mtime slightly so any accidental rewrite would change it visibly.
	past := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(idxPath, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(manPath, past, past); err != nil {
		t.Fatal(err)
	}
	beforeIdx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeMan, err := os.ReadFile(manPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeIdxInfo, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeManInfo, err := os.Stat(manPath)
	if err != nil {
		t.Fatal(err)
	}

	{
		var stdout, stderr bytes.Buffer
		code := Run([]string{"doctor"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Fatalf("healthy doctor exit = %d, want 0 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
		}
		for _, want := range []string{"[ok] repo:", "[ok] index:", "[ok] lock:", "[ok] gitignore:", "[ok] hook:", "[ok] sync:"} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("healthy stdout missing %q:\n%s", want, stdout.String())
			}
		}
	}

	// Verify .shiori/ files were not modified (content and mtime identical).
	afterIdx, _ := os.ReadFile(idxPath)
	afterMan, _ := os.ReadFile(manPath)
	afterIdxInfo, _ := os.Stat(idxPath)
	afterManInfo, _ := os.Stat(manPath)
	if !bytes.Equal(beforeIdx, afterIdx) || !beforeIdxInfo.ModTime().Equal(afterIdxInfo.ModTime()) {
		t.Errorf("doctor modified index.tsv or its mtime")
	}
	if !bytes.Equal(beforeMan, afterMan) || !beforeManInfo.ModTime().Equal(afterManInfo.ModTime()) {
		t.Errorf("doctor modified manifest.json or its mtime")
	}

	// 3. Unsynced file + stale lock -> warn, exit 0.
	writeRepoFile(t, repo, "extra.go", "package main\nfunc Extra() {}\n")
	writeRepoFile(t, repo, ".shiori/index.lock", `{"pid":99999,"created_at_unix_nano":1}`)
	{
		var stdout, stderr bytes.Buffer
		code := Run([]string{"doctor"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Fatalf("warn doctor exit = %d, want 0 (stdout=%q)", code, stdout.String())
		}
		if !strings.Contains(stdout.String(), "[warn] lock:") {
			t.Errorf("expected [warn] lock in stdout:\n%s", stdout.String())
		}
		if !strings.Contains(stdout.String(), "[warn] sync:") {
			t.Errorf("expected [warn] sync in stdout:\n%s", stdout.String())
		}
	}
	_ = os.Remove(filepath.Join(shioriDir, "index.lock"))

	// 4. core.hooksPath configured -> warn, exit 0.
	runGitCmd(t, repo, "config", "core.hooksPath", ".custom-hooks")
	{
		var stdout, stderr bytes.Buffer
		code := Run([]string{"doctor"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Fatalf("core.hooksPath doctor exit = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "[warn] hook:") {
			t.Errorf("expected [warn] hook for core.hooksPath:\n%s", stdout.String())
		}
	}

	// 5. Corrupt index.tsv -> error, exit 5.
	if err := os.WriteFile(idxPath, []byte("corrupt_line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	{
		var stdout, stderr bytes.Buffer
		code := Run([]string{"doctor"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitIOFailure {
			t.Fatalf("corrupt index doctor exit = %d, want %d (stdout=%q)", code, apperr.ExitIOFailure, stdout.String())
		}
		if !strings.Contains(stdout.String(), "[error] index:") || !strings.Contains(stdout.String(), "[skip] sync:") {
			t.Errorf("expected [error] index and [skip] sync:\n%s", stdout.String())
		}
	}
}

func TestDoctorNonGitEnvironmentSkipsHook(t *testing.T) {
	base := t.TempDir()
	isolateGitEnvWithCeiling(t, base)

	repo := filepath.Join(base, "nongit")
	writeRepoFile(t, repo, "main.go", "package main\nfunc NonGit() {}\n")

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr}); code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run([]string{"doctor"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
	if code != apperr.ExitOK {
		t.Fatalf("non-git doctor exit = %d, want 0 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "[skip] hook:") {
		t.Errorf("expected [skip] hook in non-git env:\n%s", stdout.String())
	}
}
