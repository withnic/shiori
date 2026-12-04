package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
	"shiori/internal/shared/gitclient"
)

func TestInitCLIValidation(t *testing.T) {
	tmp := t.TempDir()
	isolateGitEnv(t, filepath.Dir(tmp))

	t.Run("help writes only to stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"init", "--help"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Errorf("code = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "Usage: shiori init") {
			t.Errorf("stdout = %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr = %q, want empty", stderr.String())
		}
	})

	t.Run("positional arguments rejected", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"init", "extra"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("code = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q", stderr.String())
		}
	})

	t.Run("uninitialized sync does not create .shiori and exits 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"sync"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitNotFound {
			t.Errorf("code = %d, want %d", code, apperr.ExitNotFound)
		}
		if _, err := os.Stat(filepath.Join(tmp, ".shiori")); !os.IsNotExist(err) {
			t.Errorf(".shiori should not exist after failed sync")
		}
	})
}

func TestInitCLIGitMixedLanguagesAndIdempotency(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}

	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))
	runGit(t, repo, "init")

	writeTestFile(t, repo, "main.go", "package main\n\nfunc Serve() {}\n")
	writeTestFile(t, repo, "web/app.ts", "export function renderApp(): void {\n  return;\n}\n")
	writeTestFile(t, repo, "crates/core/src/lib.rs", "pub fn compute() -> i32 {\n    42\n}\n")

	fc := clock.NewFakeClock(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"init"}, Deps{
		WorkDir: repo,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Clock:   fc,
		Sleeper: fc,
	})
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
	}

	// Verify index.tsv contains Go, TS, and Rust symbols.
	idxBytes, err := os.ReadFile(filepath.Join(repo, ".shiori", "index.tsv"))
	if err != nil {
		t.Fatalf("read index.tsv: %v", err)
	}
	idxStr := string(idxBytes)
	for _, want := range []string{"main.go:", "web/app.ts:", "crates/core/src/lib.rs:"} {
		if !strings.Contains(idxStr, want) {
			t.Errorf("index.tsv missing %q:\n%s", want, idxStr)
		}
	}

	// Verify manifest.json is valid and has 3 files.
	manBytes, err := os.ReadFile(filepath.Join(repo, ".shiori", "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var man index.Manifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if man.Version != index.ManifestVersion || len(man.Files) != 3 {
		t.Errorf("manifest version=%d files=%d, want 1/3", man.Version, len(man.Files))
	}

	// Verify .gitignore contains .shiori/ and has mode 0644 on Unix.
	giPath := filepath.Join(repo, ".gitignore")
	giBytes, err := os.ReadFile(giPath)
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	if string(giBytes) != ".shiori/\n" {
		t.Errorf(".gitignore = %q, want %q", string(giBytes), ".shiori/\n")
	}
	if runtime.GOOS != "windows" {
		giInfo, err := os.Stat(giPath)
		if err != nil {
			t.Fatalf("stat .gitignore: %v", err)
		}
		if perm := giInfo.Mode().Perm(); perm != 0o644 {
			t.Errorf("new .gitignore mode = %o, want 0644", perm)
		}
	}

	// Verify pre-commit hook exists in resolved hooks directory.
	gc := gitclient.New()
	hooksDir, err := gc.HooksPath(repo)
	if err != nil {
		t.Fatalf("HooksPath: %v", err)
	}
	hookPath := filepath.Join(hooksDir, "pre-commit")
	hookBytes, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatalf("read pre-commit: %v", err)
	}
	hookStr := string(hookBytes)
	if !strings.HasPrefix(hookStr, "#!/bin/sh\n") || !strings.Contains(hookStr, index.HookCommand) {
		t.Errorf("unexpected pre-commit content:\n%s", hookStr)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(hookPath)
		if err != nil {
			t.Fatalf("stat pre-commit: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o755 {
			t.Errorf("pre-commit mode = %o, want 0755", perm)
		}
	}

	// Verify stdout contains summary, rules snippet, and hook guide.
	outStr := stdout.String()
	for _, want := range []string{"shiori: initialized files=3 symbols=3", "shiori find", "Claude Code", "Gemini CLI"} {
		if !strings.Contains(outStr, want) {
			t.Errorf("stdout missing %q:\n%s", want, outStr)
		}
	}

	// Add a custom line to pre-commit with a non-default mode and re-run init
	// to verify idempotency, non-destruction, and mode preservation.
	customHook := "#!/bin/sh\necho custom-step\n" + index.HookMarkerStart + "\nold\n" + index.HookMarkerEnd + "\n"
	if err := os.WriteFile(hookPath, []byte(customHook), 0o750); err != nil {
		t.Fatalf("write custom hook: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(hookPath, 0o750); err != nil {
			t.Fatalf("chmod custom hook: %v", err)
		}
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"init"}, Deps{
		WorkDir: repo,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Clock:   fc,
		Sleeper: fc,
	})
	if code != apperr.ExitOK {
		t.Fatalf("second init failed: code=%d stderr=%s", code, stderr.String())
	}

	giBytes2, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore after second init: %v", err)
	}
	if strings.Count(string(giBytes2), ".shiori/") != 1 {
		t.Errorf(".gitignore duplicated:\n%q", string(giBytes2))
	}

	hookBytes2, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatalf("read pre-commit after second init: %v", err)
	}
	hookStr2 := string(hookBytes2)
	if !strings.Contains(hookStr2, "echo custom-step") {
		t.Errorf("custom pre-commit command was lost:\n%s", hookStr2)
	}
	if strings.Count(hookStr2, index.HookMarkerStart) != 1 || strings.Count(hookStr2, index.HookMarkerEnd) != 1 {
		t.Errorf("marker block count != 1 after second init:\n%s", hookStr2)
	}
	if !strings.Contains(hookStr2, index.HookCommand) {
		t.Errorf("hook command not updated:\n%s", hookStr2)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(hookPath)
		if err != nil {
			t.Fatalf("stat updated pre-commit: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o750 {
			t.Errorf("updated pre-commit mode = %o, want preserved 0750", perm)
		}
	}
}

func TestInitCLIGitWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}

	base := t.TempDir()
	isolateGitEnv(t, filepath.Dir(base))

	mainRepo := filepath.Join(base, "main")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatalf("mkdir main: %v", err)
	}
	runGit(t, mainRepo, "init")
	writeTestFile(t, mainRepo, "main.go", "package main\nfunc Main() {}\n")
	runGit(t, mainRepo, "add", "main.go")
	runGit(t, mainRepo, "commit", "-m", "initial")

	wtDir := filepath.Join(base, "wt")
	runGit(t, mainRepo, "worktree", "add", "-b", "feature-wt", wtDir)

	// Confirm .git in worktree is a file, not a directory.
	gitInfo, err := os.Stat(filepath.Join(wtDir, ".git"))
	if err != nil || gitInfo.IsDir() {
		t.Fatalf("expected worktree .git to be a file, err=%v isDir=%v", err, gitInfo != nil && gitInfo.IsDir())
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"init"}, Deps{
		WorkDir: wtDir,
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if code != apperr.ExitOK {
		t.Fatalf("init in worktree failed: code=%d stderr=%s", code, stderr.String())
	}

	gc := gitclient.New()
	hooksDir, err := gc.HooksPath(wtDir)
	if err != nil {
		t.Fatalf("HooksPath(wt): %v", err)
	}
	hookBytes, err := os.ReadFile(filepath.Join(hooksDir, "pre-commit"))
	if err != nil {
		t.Fatalf("read worktree pre-commit: %v", err)
	}
	if !strings.Contains(string(hookBytes), index.HookCommand) {
		t.Errorf("worktree pre-commit missing HookCommand:\n%s", string(hookBytes))
	}
}

func TestInitCLIWithAgentRules(t *testing.T) {
	t.Run("creates AGENTS.md when absent", func(t *testing.T) {
		dir := t.TempDir()
		isolateGitEnv(t, filepath.Dir(dir))

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init", "--with-agent-rules"}, Deps{
			WorkDir: dir,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
		if err != nil {
			t.Fatalf("read AGENTS.md: %v", err)
		}
		if !strings.Contains(string(data), "shiori find") {
			t.Errorf("AGENTS.md missing expected rules:\n%s", string(data))
		}
	})

	t.Run("does not modify existing AGENTS.md by a single byte", func(t *testing.T) {
		dir := t.TempDir()
		isolateGitEnv(t, filepath.Dir(dir))

		original := []byte("# Existing AGENTS.md\r\nCustom content without trailing newline")
		agentsPath := filepath.Join(dir, "AGENTS.md")
		if err := os.WriteFile(agentsPath, original, 0o644); err != nil {
			t.Fatalf("write AGENTS.md: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init", "--with-agent-rules"}, Deps{
			WorkDir: dir,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		after, err := os.ReadFile(agentsPath)
		if err != nil {
			t.Fatalf("read AGENTS.md: %v", err)
		}
		if !bytes.Equal(after, original) {
			t.Errorf("AGENTS.md changed:\ngot:  %q\nwant: %q", string(after), string(original))
		}
		if !strings.Contains(stdout.String(), "unchanged") {
			t.Errorf("stdout should report existing AGENTS.md unchanged:\n%s", stdout.String())
		}
	})
}

func TestInitCLINonGitAndSkippedHookCases(t *testing.T) {
	t.Run("non-git directory succeeds and skips hook", func(t *testing.T) {
		dir := t.TempDir()
		isolateGitEnv(t, filepath.Dir(dir))
		writeTestFile(t, dir, "main.go", "package main\nfunc NonGit() {}\n")

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: dir,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init in non-git failed: code=%d stderr=%s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "skipped (not a git repository)") {
			t.Errorf("stdout missing non-git skip message:\n%s", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(dir, ".shiori", "index.tsv")); err != nil {
			t.Errorf("expected .shiori/index.tsv to exist: %v", err)
		}
	})

	t.Run("core.hooksPath skips hook and writes manual steps to stderr", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not found")
		}
		repo := t.TempDir()
		isolateGitEnv(t, filepath.Dir(repo))
		runGit(t, repo, "init")
		runGit(t, repo, "config", "core.hooksPath", ".custom-hooks")

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(repo, ".custom-hooks", "pre-commit")); !os.IsNotExist(err) {
			t.Errorf("pre-commit should not be created under core.hooksPath")
		}
		if !strings.Contains(stderr.String(), "core.hooksPath") || !strings.Contains(stderr.String(), index.HookCommand) {
			t.Errorf("stderr should contain skip reason and manual command, got:\n%s", stderr.String())
		}
	})

	t.Run("python shebang pre-commit is untouched and emits manual steps to stderr", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not found")
		}
		repo := t.TempDir()
		isolateGitEnv(t, filepath.Dir(repo))
		runGit(t, repo, "init")

		gc := gitclient.New()
		hooksDir, err := gc.HooksPath(repo)
		if err != nil {
			t.Fatalf("HooksPath: %v", err)
		}
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatalf("mkdir hooks: %v", err)
		}
		hookPath := filepath.Join(hooksDir, "pre-commit")
		pyHook := []byte("#!/usr/bin/env python3\nimport sys\nsys.exit(0)\n")
		if err := os.WriteFile(hookPath, pyHook, 0o755); err != nil {
			t.Fatalf("write py hook: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}
		after, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read py hook: %v", err)
		}
		if !bytes.Equal(after, pyHook) {
			t.Errorf("python pre-commit hook was modified:\n%s", string(after))
		}
		if !strings.Contains(stderr.String(), "shebang") || !strings.Contains(stderr.String(), index.HookCommand) {
			t.Errorf("stderr should contain shebang skip reason and manual command, got:\n%s", stderr.String())
		}
	})

	t.Run("symlinked pre-commit hook leaves link and target untouched", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not found")
		}
		repo := t.TempDir()
		isolateGitEnv(t, filepath.Dir(repo))
		runGit(t, repo, "init")

		targetPath := filepath.Join(repo, "scripts", "pre-commit")
		original := []byte("#!/bin/sh\necho tracked-hook\n")
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			t.Fatalf("mkdir scripts: %v", err)
		}
		if err := os.WriteFile(targetPath, original, 0o755); err != nil {
			t.Fatalf("write target hook: %v", err)
		}

		gc := gitclient.New()
		hooksDir, err := gc.HooksPath(repo)
		if err != nil {
			t.Fatalf("HooksPath: %v", err)
		}
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatalf("mkdir hooks: %v", err)
		}
		hookPath := filepath.Join(hooksDir, "pre-commit")
		if err := os.Symlink(targetPath, hookPath); err != nil {
			t.Skipf("os.Symlink unavailable: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		info, err := os.Lstat(hookPath)
		if err != nil {
			t.Fatalf("lstat pre-commit: %v", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("pre-commit is no longer a symlink")
		}
		afterTarget, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatalf("read target hook: %v", err)
		}
		if !bytes.Equal(afterTarget, original) {
			t.Errorf("symlink target was modified:\ngot:  %q\nwant: %q", string(afterTarget), string(original))
		}
		if !strings.Contains(stderr.String(), "symlink") || !strings.Contains(stderr.String(), index.HookCommand) {
			t.Errorf("stderr should contain symlink skip reason and manual command, got:\n%s", stderr.String())
		}
	})

	t.Run("broken symlink pre-commit hook does not create target", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git binary not found")
		}
		repo := t.TempDir()
		outside := t.TempDir()
		isolateGitEnv(t, filepath.Dir(repo))
		runGit(t, repo, "init")

		missingTarget := filepath.Join(outside, "should-not-be-created")
		gc := gitclient.New()
		hooksDir, err := gc.HooksPath(repo)
		if err != nil {
			t.Fatalf("HooksPath: %v", err)
		}
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatalf("mkdir hooks: %v", err)
		}
		hookPath := filepath.Join(hooksDir, "pre-commit")
		if err := os.Symlink(missingTarget, hookPath); err != nil {
			t.Skipf("os.Symlink unavailable: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: repo,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		if _, err := os.Lstat(missingTarget); !os.IsNotExist(err) {
			t.Errorf("broken symlink target should not have been created, err=%v", err)
		}
		info, err := os.Lstat(hookPath)
		if err != nil {
			t.Fatalf("lstat pre-commit: %v", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("pre-commit is no longer a symlink")
		}
		if !strings.Contains(stderr.String(), "symlink") || !strings.Contains(stderr.String(), index.HookCommand) {
			t.Errorf("stderr should contain symlink skip reason and manual command, got:\n%s", stderr.String())
		}
	})
}

func TestInitCLIGitignorePermissionsAndSymlinks(t *testing.T) {
	t.Run("existing 0644 .gitignore preserves mode after update", func(t *testing.T) {
		dir := t.TempDir()
		isolateGitEnv(t, filepath.Dir(dir))

		giPath := filepath.Join(dir, ".gitignore")
		if err := os.WriteFile(giPath, []byte("dist/\n"), 0o644); err != nil {
			t.Fatalf("write .gitignore: %v", err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(giPath, 0o644); err != nil {
				t.Fatalf("chmod .gitignore: %v", err)
			}
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: dir,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		got, err := os.ReadFile(giPath)
		if err != nil {
			t.Fatalf("read .gitignore: %v", err)
		}
		if string(got) != "dist/\n.shiori/\n" {
			t.Errorf(".gitignore = %q, want %q", string(got), "dist/\n.shiori/\n")
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(giPath)
			if err != nil {
				t.Fatalf("stat .gitignore: %v", err)
			}
			if perm := info.Mode().Perm(); perm != 0o644 {
				t.Errorf("updated .gitignore mode = %o, want preserved 0644", perm)
			}
		}
	})

	t.Run("symlinked .gitignore leaves link and target untouched", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		isolateGitEnv(t, filepath.Dir(dir))

		targetPath := filepath.Join(outside, "dotfiles-gitignore")
		original := []byte("dist/\n")
		if err := os.WriteFile(targetPath, original, 0o644); err != nil {
			t.Fatalf("write target gitignore: %v", err)
		}
		giPath := filepath.Join(dir, ".gitignore")
		if err := os.Symlink(targetPath, giPath); err != nil {
			t.Skipf("os.Symlink unavailable: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: dir,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		info, err := os.Lstat(giPath)
		if err != nil {
			t.Fatalf("lstat .gitignore: %v", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf(".gitignore is no longer a symlink")
		}
		afterTarget, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatalf("read target gitignore: %v", err)
		}
		if !bytes.Equal(afterTarget, original) {
			t.Errorf("symlink target was modified:\ngot:  %q\nwant: %q", string(afterTarget), string(original))
		}
		if !strings.Contains(stderr.String(), "symlink") || !strings.Contains(stderr.String(), ".shiori/") {
			t.Errorf("stderr should contain symlink skip reason and .shiori/ guidance, got:\n%s", stderr.String())
		}
	})

	t.Run("broken symlink .gitignore does not create target", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		isolateGitEnv(t, filepath.Dir(dir))

		missingTarget := filepath.Join(outside, "missing-gitignore")
		giPath := filepath.Join(dir, ".gitignore")
		if err := os.Symlink(missingTarget, giPath); err != nil {
			t.Skipf("os.Symlink unavailable: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := Run([]string{"init"}, Deps{
			WorkDir: dir,
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
		if code != apperr.ExitOK {
			t.Fatalf("init failed: code=%d stderr=%s", code, stderr.String())
		}

		if _, err := os.Lstat(missingTarget); !os.IsNotExist(err) {
			t.Errorf("broken symlink target should not have been created, err=%v", err)
		}
		info, err := os.Lstat(giPath)
		if err != nil {
			t.Fatalf("lstat .gitignore: %v", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf(".gitignore is no longer a symlink")
		}
		if !strings.Contains(stderr.String(), "symlink") || !strings.Contains(stderr.String(), ".shiori/") {
			t.Errorf("stderr should contain symlink skip reason and .shiori/ guidance, got:\n%s", stderr.String())
		}
	})
}
