package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

func isolateGitEnv(t *testing.T, ceilingDir string) {
	t.Helper()
	emptyCfg := filepath.Join(t.TempDir(), "empty_gitconfig")
	if err := os.WriteFile(emptyCfg, nil, 0o600); err != nil {
		t.Fatalf("write empty gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyCfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if ceilingDir != "" {
		t.Setenv("GIT_CEILING_DIRECTORIES", ceilingDir)
	}
}

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	return full
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Shiori Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Shiori Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestSyncCLIValidationAndUninitialized(t *testing.T) {
	tmp := t.TempDir()
	isolateGitEnv(t, filepath.Dir(tmp))

	t.Run("help writes only to stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"sync", "--help"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Errorf("code = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "Usage: shiori sync") {
			t.Errorf("stdout = %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr = %q, want empty", stderr.String())
		}
	})

	t.Run("full and staged together rejected", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"sync", "--full", "--staged"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("code = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q", stderr.String())
		}
	})

	t.Run("positional args rejected", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"sync", "extra"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("code = %d, want %d", code, apperr.ExitInvalidArgs)
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q", stderr.String())
		}
	})

	t.Run("uninitialized returns E_NOT_FOUND without creating .shiori", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"sync"}, Deps{WorkDir: tmp, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitNotFound {
			t.Errorf("code = %d, want %d (stderr=%q)", code, apperr.ExitNotFound, stderr.String())
		}
		if !strings.Contains(stderr.String(), "E_NOT_FOUND:") {
			t.Errorf("stderr = %q", stderr.String())
		}
		if _, err := os.Stat(filepath.Join(tmp, ".shiori")); !os.IsNotExist(err) {
			t.Errorf(".shiori/ must not be created by sync")
		}
	})
}

func TestSyncCLIMultiLangNoOpAndExclusions(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	if err := os.Mkdir(filepath.Join(repo, ".shiori"), 0o755); err != nil {
		t.Fatalf("mkdir .shiori: %v", err)
	}

	writeTestFile(t, repo, ".gitignore", "ignored_dir/\nignored.go\n")
	writeTestFile(t, repo, "pkg/alpha.go", "package pkg\n\nfunc HelloGo() string {\n\treturn \"hi\"\n}\n")
	writeTestFile(t, repo, "web/app.ts", "export function greetTS(name: string): string {\n  return name;\n}\n")
	writeTestFile(t, repo, "crates/core/lib.rs", "pub fn run_rust() -> i32 {\n    42\n}\n")

	// Excluded files: node_modules, .gitignore target, binary, minified, empty.
	writeTestFile(t, repo, "node_modules/lib/index.js", "function shouldSkip() {}\n")
	writeTestFile(t, repo, "ignored_dir/skip.go", "package skip\nfunc SkipDir() {}\n")
	writeTestFile(t, repo, "ignored.go", "package skip\nfunc SkipFile() {}\n")
	writeTestFile(t, repo, "bin.go", "package bin\x00func BinaryFunc() {}\n")
	writeTestFile(t, repo, "mini.js", "function minFunc() { return \""+strings.Repeat("a", 600)+"\"; }\n")
	writeTestFile(t, repo, "empty.go", "")

	// Use a FakeClock well ahead of real file mtimes so files are not in the 2s racy window.
	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))

	var stdout, stderr bytes.Buffer
	code := Run([]string{"sync"}, Deps{
		WorkDir: repo,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Clock:   clk,
		Sleeper: clk,
	})
	if code != apperr.ExitOK {
		t.Fatalf("first sync failed: code=%d stderr=%q", code, stderr.String())
	}
	wantSummary := "shiori: synced added=3 updated=0 removed=0 files=3 symbols=3\n"
	if stdout.String() != wantSummary {
		t.Errorf("stdout = %q, want %q", stdout.String(), wantSummary)
	}

	indexPath := filepath.Join(repo, ".shiori", "index.tsv")
	manifestPath := filepath.Join(repo, ".shiori", "manifest.json")

	idxBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index.tsv: %v", err)
	}
	idxText := string(idxBytes)
	for _, want := range []string{"crates/core/lib.rs:1-3 (3L)\trs\tfn\tpub fn run_rust() -> i32", "pkg/alpha.go:3-5 (5L)\tgo\tfunc\tfunc HelloGo() string", "web/app.ts:1-3 (3L)\tts\tfunction\texport function greetTS(name: string): string"} {
		if !strings.Contains(idxText, want) {
			t.Errorf("index.tsv missing %q\nfull:\n%s", want, idxText)
		}
	}
	for _, forbidden := range []string{"shouldSkip", "SkipDir", "SkipFile", "BinaryFunc", "minFunc", "empty.go"} {
		if strings.Contains(idxText, forbidden) {
			t.Errorf("index.tsv must not contain excluded symbol %q\nfull:\n%s", forbidden, idxText)
		}
	}

	manBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var man index.Manifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if man.Version != index.ManifestVersion || len(man.Files) != 3 {
		t.Errorf("manifest version=%d files=%d, want version=%d files=3", man.Version, len(man.Files), index.ManifestVersion)
	}

	// Second sync with 0 changes must not rewrite index.tsv or manifest.json (content and mtime unchanged).
	idxStatBefore, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("stat index.tsv: %v", err)
	}
	manStatBefore, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatalf("stat manifest.json: %v", err)
	}

	clk.Advance(10 * time.Second)
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"sync"}, Deps{
		WorkDir: repo,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Clock:   clk,
		Sleeper: clk,
	})
	if code != apperr.ExitOK {
		t.Fatalf("second sync failed: code=%d stderr=%q", code, stderr.String())
	}
	if got, want := stdout.String(), "shiori: synced added=0 updated=0 removed=0 files=3 symbols=3\n"; got != want {
		t.Errorf("second sync stdout = %q, want %q", got, want)
	}
	idxStatAfter, _ := os.Stat(indexPath)
	manStatAfter, _ := os.Stat(manifestPath)
	if !idxStatAfter.ModTime().Equal(idxStatBefore.ModTime()) {
		t.Errorf("index.tsv mtime changed on 0-change sync: %v -> %v", idxStatBefore.ModTime(), idxStatAfter.ModTime())
	}
	if !manStatAfter.ModTime().Equal(manStatBefore.ModTime()) {
		t.Errorf("manifest.json mtime changed on 0-change sync: %v -> %v", manStatBefore.ModTime(), manStatAfter.ModTime())
	}
	idxBytesAfter, _ := os.ReadFile(indexPath)
	manBytesAfter, _ := os.ReadFile(manifestPath)
	if !bytes.Equal(idxBytesAfter, idxBytes) || !bytes.Equal(manBytesAfter, manBytes) {
		t.Errorf("index or manifest content changed on 0-change sync")
	}
}

func TestSyncCLISymlinksSkipped(t *testing.T) {
	outside := t.TempDir()
	outsideFile := writeTestFile(t, outside, "secret.go", "package secret\nfunc SecretFunc() {}\n")

	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))
	if err := os.Mkdir(filepath.Join(repo, ".shiori"), 0o755); err != nil {
		t.Fatalf("mkdir .shiori: %v", err)
	}
	writeTestFile(t, repo, "real.go", "package real\nfunc RealFunc() {}\n")

	if err := os.Symlink(outsideFile, filepath.Join(repo, "link.go")); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}
	_ = os.Symlink(outside, filepath.Join(repo, "linkdir"))

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"sync"}, Deps{
		WorkDir: repo,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Clock:   clk,
		Sleeper: clk,
	})
	if code != apperr.ExitOK {
		t.Fatalf("sync failed: code=%d stderr=%q", code, stderr.String())
	}
	idxBytes, err := os.ReadFile(filepath.Join(repo, ".shiori", "index.tsv"))
	if err != nil {
		t.Fatalf("read index.tsv: %v", err)
	}
	if strings.Contains(string(idxBytes), "SecretFunc") || strings.Contains(string(idxBytes), "link.go") {
		t.Errorf("symlink target must not be indexed:\n%s", string(idxBytes))
	}
	if !strings.Contains(string(idxBytes), "RealFunc") {
		t.Errorf("expected RealFunc in index:\n%s", string(idxBytes))
	}
}

func TestSyncCLIStagedFallbackNonGit(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	if err := os.Mkdir(filepath.Join(repo, ".shiori"), 0o755); err != nil {
		t.Fatalf("mkdir .shiori: %v", err)
	}
	writeTestFile(t, repo, "main.go", "package main\nfunc Main() {}\n")

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	// Initial sync so manifest/index exist (otherwise Step 0 rebuild overrides --staged).
	var stdout, stderr bytes.Buffer
	code := Run([]string{"sync"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("initial sync failed: code=%d stderr=%q", code, stderr.String())
	}

	writeTestFile(t, repo, "added.go", "package main\nfunc Added() {}\n")
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"sync", "--staged"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("sync --staged fallback failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "not a git repository") {
		t.Errorf("expected non-git fallback notice on stderr, got %q", stderr.String())
	}
	if !strings.Contains(stdout.String(), "added=1") {
		t.Errorf("expected fallback sync to add file, stdout=%q", stdout.String())
	}
}

func TestSyncCLIStagedGitRenameAndNonASCII(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found in PATH")
	}

	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	runGit(t, repo, "init")
	if err := os.Mkdir(filepath.Join(repo, ".shiori"), 0o755); err != nil {
		t.Fatalf("mkdir .shiori: %v", err)
	}

	writeTestFile(t, repo, "keep.go", "package main\nfunc KeepV1() {}\n")
	writeTestFile(t, repo, "oldname.go", "package main\nfunc OldName() {}\n")
	runGit(t, repo, "add", "keep.go", "oldname.go")
	runGit(t, repo, "commit", "-m", "initial")

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"sync"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("initial sync failed: code=%d stderr=%q", code, stderr.String())
	}

	// Stage a rename (oldname.go -> newname.go) and a non-ASCII file, while leaving keep.go unstaged.
	runGit(t, repo, "mv", "oldname.go", "newname.go")
	writeTestFile(t, repo, "日本語.go", "package main\nfunc NonASCII() {}\n")
	runGit(t, repo, "add", "日本語.go")
	writeTestFile(t, repo, "keep.go", "package main\nfunc KeepV2Unstaged() {}\n")

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"sync", "--staged"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("sync --staged failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "added=2 updated=0 removed=1 files=3") {
		t.Errorf("unexpected staged summary: %q", stdout.String())
	}

	idxBytes, err := os.ReadFile(filepath.Join(repo, ".shiori", "index.tsv"))
	if err != nil {
		t.Fatalf("read index.tsv: %v", err)
	}
	idxText := string(idxBytes)
	if strings.Contains(idxText, "oldname.go") {
		t.Errorf("renamed-from oldname.go must be removed from index:\n%s", idxText)
	}
	if !strings.Contains(idxText, "newname.go") || !strings.Contains(idxText, "日本語.go") {
		t.Errorf("expected newname.go and 日本語.go in index:\n%s", idxText)
	}
	if !strings.Contains(idxText, "KeepV1") || strings.Contains(idxText, "KeepV2Unstaged") {
		t.Errorf("unstaged keep.go must not be updated by --staged:\n%s", idxText)
	}
}
