package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shiori/internal/features/find"
	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

func TestFindLazySyncEditAddDelete(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	writeTestFile(t, repo, "internal/auth/session.go", strings.Join([]string{
		"package auth",
		"",
		"func VerifySession(token string) bool {",
		"\treturn token != \"\"",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "internal/legacy/old.go", strings.Join([]string{
		"package legacy",
		"",
		"func RemoveMe() {}",
		"",
	}, "\n"))

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))

	var stdout, stderr bytes.Buffer
	code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
	}

	// Edit existing file (shift VerifySession down by 3 lines), add new file, delete old file.
	writeTestFile(t, repo, "internal/auth/session.go", strings.Join([]string{
		"package auth",
		"",
		"// comment 1",
		"// comment 2",
		"// comment 3",
		"func VerifySession(token string) bool {",
		"\treturn len(token) > 0",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "web/auth.ts", strings.Join([]string{
		"export function verifyToken(token: string): boolean {",
		"  return token.length > 0;",
		"}",
		"",
	}, "\n"))
	if err := os.Remove(filepath.Join(repo, "internal", "legacy", "old.go")); err != nil {
		t.Fatalf("remove old.go: %v", err)
	}

	// Call find without manual sync: Lazy Sync should reflect all 3 changes.
	clk.Advance(10 * time.Second)
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"find", "VerifySession"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("find VerifySession failed: code=%d stderr=%q", code, stderr.String())
	}
	wantLine := "internal/auth/session.go:6-8 (8L)\tgo\tfunc\tfunc VerifySession(token string) bool\n"
	if stdout.String() != wantLine {
		t.Errorf("find VerifySession stdout =\n%q\nwant:\n%q", stdout.String(), wantLine)
	}
	if stderr.Len() != 0 {
		t.Errorf("unexpected stderr: %q", stderr.String())
	}

	// Newly added TS file should be found.
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"find", "verifyToken", "--lang", "ts"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("find verifyToken failed: code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "web/auth.ts:1-3 (3L)\tts\tfunction\t") {
		t.Errorf("expected newly added TS symbol, got %q", stdout.String())
	}

	// Deleted Go file should produce 0 matches with exit code 0 and stderr hint.
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"find", "RemoveMe"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("find RemoveMe code = %d, want 0", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout for 0 matches, got %q", stdout.String())
	}
	wantHint := "shiori: 0 matches for \"RemoveMe\". Try broader keywords or 'shiori grep RemoveMe'.\n"
	if stderr.String() != wantHint {
		t.Errorf("stderr = %q, want %q", stderr.String(), wantHint)
	}
}

func TestFindToSliceRoundTripAndSubdirWorkDir(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	writeTestFile(t, repo, "internal/auth/session.go", strings.Join([]string{
		"package auth",
		"",
		"func VerifySession(token string) bool {",
		"\tif token == \"\" {",
		"\t\treturn false",
		"\t}",
		"\treturn true",
		"}",
		"",
	}, "\n"))
	subdir := filepath.Join(repo, "internal", "auth")

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	var stdout, stderr bytes.Buffer
	code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
	}

	// Run find from repo root.
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"find", "VerifySession"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("find failed: code=%d stderr=%q", code, stderr.String())
	}
	entry, err := index.ParseSymbolLine(strings.TrimSuffix(stdout.String(), "\n"))
	if err != nil {
		t.Fatalf("ParseSymbolLine(%q): %v", stdout.String(), err)
	}

	rangeSpec := fmt.Sprintf("%d-%d", entry.StartLine, entry.EndLine)

	// Slice from repo root AND from a subdirectory using the exact rel_path from find.
	for _, wd := range []string{repo, subdir} {
		stdout.Reset()
		stderr.Reset()
		code = Run([]string{"slice", entry.RelPath, rangeSpec}, Deps{WorkDir: wd, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
		if code != apperr.ExitOK {
			t.Fatalf("slice from %s failed: code=%d stderr=%q", wd, code, stderr.String())
		}
		want := strings.Join([]string{
			"3: func VerifySession(token string) bool {",
			"4: \tif token == \"\" {",
			"5: \t\treturn false",
			"6: \t}",
			"7: \treturn true",
			"8: }",
			"",
		}, "\n")
		if stdout.String() != want {
			t.Errorf("slice from %s stdout =\n%q\nwant:\n%q", wd, stdout.String(), want)
		}
		if stderr.Len() != 0 {
			t.Errorf("unexpected stderr: %q", stderr.String())
		}
	}
}

func TestFindFlagOrderEquivalence(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	writeTestFile(t, repo, "auth.go", "package auth\n\nfunc VerifySession() {}\n")
	writeTestFile(t, repo, "auth.ts", "export function VerifySession() {}\n")

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk}); code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
	}

	var outAfter, errAfter bytes.Buffer
	code1 := Run([]string{"find", "VerifySession", "--lang", "go"}, Deps{WorkDir: repo, Stdout: &outAfter, Stderr: &errAfter, Clock: clk, Sleeper: clk})

	var outBefore, errBefore bytes.Buffer
	code2 := Run([]string{"find", "--lang", "go", "VerifySession"}, Deps{WorkDir: repo, Stdout: &outBefore, Stderr: &errBefore, Clock: clk, Sleeper: clk})

	if code1 != apperr.ExitOK || code2 != apperr.ExitOK {
		t.Fatalf("codes = (%d, %d), want (0, 0)", code1, code2)
	}
	if outAfter.String() != outBefore.String() || errAfter.String() != errBefore.String() {
		t.Errorf("flag order mismatch:\nafter:  out=%q err=%q\nbefore: out=%q err=%q",
			outAfter.String(), errAfter.String(), outBefore.String(), errBefore.String())
	}
	if !strings.Contains(outAfter.String(), "auth.go:") || strings.Contains(outAfter.String(), "auth.ts:") {
		t.Errorf("unexpected output: %q", outAfter.String())
	}
}

func TestFindTruncationKeepsStdoutPureTSV(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	var sb strings.Builder
	sb.WriteString("package bulk\n\n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&sb, "func MatchFunc%d() {}\n", i)
	}
	writeTestFile(t, repo, "bulk.go", sb.String())

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk}); code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code := Run([]string{"find", "MatchFunc", "--limit", "2"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("find failed: code=%d stderr=%q", code, stderr.String())
	}

	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout line count = %d, want 2: %q", len(lines), stdout.String())
	}
	for i, line := range lines {
		if _, err := index.ParseSymbolLine(line); err != nil {
			t.Errorf("stdout line %d is not valid TSV: %q (%v)", i+1, line, err)
		}
	}

	wantHint := "... (truncated: showing 2 of 5 matches. Narrow with --path, --lang, or --kind)\n"
	if stderr.String() != wantHint {
		t.Errorf("stderr = %q, want %q", stderr.String(), wantHint)
	}
}

func TestFindUninitializedDoesNotCreateShioriDir(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	var stdout, stderr bytes.Buffer
	code := Run([]string{"find", "x"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
	if code != apperr.ExitNotFound {
		t.Errorf("code = %d, want %d (stderr=%q)", code, apperr.ExitNotFound, stderr.String())
	}
	if !strings.Contains(stderr.String(), "E_NOT_FOUND:") {
		t.Errorf("stderr = %q, want E_NOT_FOUND", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(repo, ".shiori")); !os.IsNotExist(err) {
		t.Errorf(".shiori/ must not be created by find in uninitialized repo")
	}
}

func TestFindLazySyncLockTimeoutWarnsAndReturnsStale(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	writeTestFile(t, repo, "app.go", "package app\n\nfunc ExistingFunc() {}\n")

	clk := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk}); code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr.String())
	}

	// Modify file so Lazy Sync wants to acquire the lock, and place a fresh lock held by another process.
	writeTestFile(t, repo, "app.go", "package app\n\nfunc ExistingFunc() {}\nfunc NewFunc() {}\n")
	lockContent := fmt.Sprintf(`{"pid":99999,"created_at_unix_nano":%d}`, clk.Now().UnixNano())
	if err := os.WriteFile(filepath.Join(repo, ".shiori", "index.lock"), []byte(lockContent), 0o600); err != nil {
		t.Fatalf("write index.lock: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code := Run([]string{"find", "ExistingFunc"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr, Clock: clk, Sleeper: clk})
	if code != apperr.ExitOK {
		t.Fatalf("find on locked index should succeed with stale results, got code=%d stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ExistingFunc") {
		t.Errorf("expected stale ExistingFunc in stdout, got %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), find.StaleLockWarning) {
		t.Errorf("expected stale lock warning on stderr, got %q", stderr.String())
	}
}

func TestSliceSecurityAndExitCodes(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	isolateGitEnv(t, parent)

	outsideFile := filepath.Join(parent, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret-outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, repo, "ok.txt", "hello\nworld\n")
	writeTestFile(t, repo, ".env", "SECRET=1\n")
	writeTestFile(t, repo, ".git/config", "[core]\n")
	writeTestFile(t, repo, ".shiori/index.tsv", "ok.txt:1-1 (1L)\tgo\tfunc\tfunc Ok()\n")

	deniedCases := []struct {
		name string
		path string
	}{
		{name: "path traversal", path: "../outside.txt"},
		{name: "dot env", path: ".env"},
		{name: "dot ENV uppercase", path: ".ENV"},
		{name: "git config", path: ".git/config"},
		{name: "shiori index", path: ".shiori/index.tsv"},
	}

	for _, tc := range deniedCases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run([]string{"slice", tc.path, "1-5"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
			if code != apperr.ExitInvalidArgs {
				t.Errorf("slice %q code = %d, want %d (stdout=%q stderr=%q)",
					tc.path, code, apperr.ExitInvalidArgs, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
				t.Errorf("stderr = %q, want E_INVALID_ARGS", stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty on rejection, got %q", stdout.String())
			}
		})
	}

	t.Run("missing file returns exit code 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"slice", "does_not_exist.go", "1-5"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitNotFound {
			t.Errorf("code = %d, want %d (stderr=%q)", code, apperr.ExitNotFound, stderr.String())
		}
		if !strings.Contains(stderr.String(), "E_NOT_FOUND:") {
			t.Errorf("stderr = %q, want E_NOT_FOUND", stderr.String())
		}
	})

	t.Run("symlink escaping repository rejected", func(t *testing.T) {
		linkPath := filepath.Join(repo, "escape.txt")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			t.Skipf("symlink creation not permitted in this environment: %v", err)
		}
		var stdout, stderr bytes.Buffer
		code := Run([]string{"slice", "escape.txt", "1-5"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitInvalidArgs {
			t.Errorf("symlink escape code = %d, want %d (stderr=%q)", code, apperr.ExitInvalidArgs, stderr.String())
		}
		if !strings.Contains(stderr.String(), "E_INVALID_ARGS:") {
			t.Errorf("stderr = %q, want E_INVALID_ARGS", stderr.String())
		}
	})

	t.Run("slice help writes only to stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"slice", "--help"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitOK {
			t.Errorf("code = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "Usage: shiori slice") {
			t.Errorf("stdout = %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr = %q, want empty", stderr.String())
		}
	})

	t.Run("slice >80L all without --force returns exit code 3", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= 85; i++ {
			fmt.Fprintf(&sb, "line %d\n", i)
		}
		writeTestFile(t, repo, "medium.txt", sb.String())

		var stdout, stderr bytes.Buffer
		code := Run([]string{"slice", "medium.txt", "all"}, Deps{WorkDir: repo, Stdout: &stdout, Stderr: &stderr})
		if code != apperr.ExitSliceTooLarge {
			t.Errorf("code = %d, want %d (stderr=%q)", code, apperr.ExitSliceTooLarge, stderr.String())
		}
		if !strings.Contains(stderr.String(), "E_SLICE_TOO_LARGE:") {
			t.Errorf("stderr = %q, want E_SLICE_TOO_LARGE", stderr.String())
		}
	})
}
