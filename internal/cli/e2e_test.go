package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
	"shiori/internal/shared/osfs"
)

func runE2E(workDir string, clk clock.Clock, sleeper clock.Sleeper, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Run(args, Deps{
		WorkDir: workDir,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Clock:   clk,
		Sleeper: sleeper,
	})
	return code, stdout.String(), stderr.String()
}

func TestE2EFullWorkflowGitMixedLanguages(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}

	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))
	runGit(t, repo, "init")

	writeTestFile(t, repo, ".gitignore", "ignored.log\n")
	writeTestFile(t, repo, "ignored.log", "E2E_NEEDLE should be ignored\n")
	writeTestFile(t, repo, ".env", "API_KEY=E2E_NEEDLE_SECRET\n")
	writeTestFile(t, repo, "internal/auth/session.go", strings.Join([]string{
		"package auth",
		"",
		"func VerifySession(token string) bool {",
		"\t// E2E_NEEDLE in go",
		"\treturn token != \"\"",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "packages/web/client.ts", strings.Join([]string{
		"export class ApiClient {",
		"  fetchUser(id: string): string {",
		"    return \"E2E_NEEDLE:\" + id;",
		"  }",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "crates/engine/src/lib.rs", strings.Join([]string{
		"pub fn execute_job(name: &str) -> bool {",
		"    !name.is_empty()",
		"}",
		"",
	}, "\n"))

	fc := clock.NewFakeClock(time.Now().Add(1 * time.Minute))

	// 1. init
	code, stdout, stderr := runE2E(repo, fc, fc, "init")
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "files=3") {
		t.Errorf("init stdout expected files=3, got:\n%s", stdout)
	}

	// 2. doctor (all healthy)
	code, stdout, stderr = runE2E(repo, fc, fc, "doctor")
	if code != apperr.ExitOK {
		t.Fatalf("doctor failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[error]") || strings.Contains(stdout, "[warn]") {
		t.Errorf("expected healthy doctor output, got:\n%s", stdout)
	}

	// 3. find across Go, TS, Rust
	code, stdout, stderr = runE2E(repo, fc, fc, "find", "VerifySession")
	if code != apperr.ExitOK {
		t.Fatalf("find VerifySession failed: code=%d stderr=%q", code, stderr)
	}
	entry, err := index.ParseSymbolLine(strings.TrimSpace(stdout))
	if err != nil {
		t.Fatalf("parse find line %q: %v", stdout, err)
	}
	if entry.RelPath != "internal/auth/session.go" || entry.StartLine != 3 || entry.EndLine != 6 || entry.Lang != index.LangGo {
		t.Errorf("unexpected Go entry: %+v", entry)
	}

	// 4. slice using find's output coordinates
	rangeArg := fmt.Sprintf("%d-%d", entry.StartLine, entry.EndLine)
	code, stdout, stderr = runE2E(repo, fc, fc, "slice", entry.RelPath, rangeArg)
	if code != apperr.ExitOK {
		t.Fatalf("slice failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "3: func VerifySession(token string) bool {") || !strings.Contains(stdout, "6: }") {
		t.Errorf("unexpected slice output:\n%s", stdout)
	}

	// 5. Edit Go file, add TS file, delete Rust file
	writeTestFile(t, repo, "internal/auth/session.go", strings.Join([]string{
		"package auth",
		"",
		"// shifted line 1",
		"// shifted line 2",
		"func VerifySession(token string) bool {",
		"\t// E2E_NEEDLE in go updated",
		"\treturn len(token) > 0",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "packages/web/extra.ts", strings.Join([]string{
		"export function formatGreeting(name: string): string {",
		"  return `Hello ${name}`;",
		"}",
		"",
	}, "\n"))
	if err := os.Remove(filepath.Join(repo, "crates", "engine", "src", "lib.rs")); err != nil {
		t.Fatalf("remove lib.rs: %v", err)
	}

	// 6. find (Lazy Sync reflects edit, add, delete)
	fc.Advance(10 * time.Second)
	code, stdout, stderr = runE2E(repo, fc, fc, "find", "VerifySession")
	if code != apperr.ExitOK {
		t.Fatalf("find after edit failed: code=%d stderr=%q", code, stderr)
	}
	editedEntry, err := index.ParseSymbolLine(strings.TrimSpace(stdout))
	if err != nil {
		t.Fatalf("parse edited entry %q: %v", stdout, err)
	}
	if editedEntry.StartLine != 5 || editedEntry.EndLine != 8 || editedEntry.TotalLines != 8 {
		t.Errorf("expected shifted lines 5-8 (8L), got %+v", editedEntry)
	}

	code, stdout, stderr = runE2E(repo, fc, fc, "find", "formatGreeting", "--lang", "ts")
	if code != apperr.ExitOK {
		t.Fatalf("find added TS file failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "packages/web/extra.ts:1-3 (3L)\tts\tfunction\t") {
		t.Errorf("expected added TS symbol, got:\n%s", stdout)
	}

	code, stdout, stderr = runE2E(repo, fc, fc, "find", "execute_job")
	if code != apperr.ExitOK {
		t.Fatalf("find deleted Rust symbol code=%d, want 0", code)
	}
	if stdout != "" {
		t.Errorf("expected empty stdout for deleted symbol, got %q", stdout)
	}
	if !strings.Contains(stderr, "0 matches") {
		t.Errorf("expected 0 matches hint on stderr, got %q", stderr)
	}

	// 7. grep excludes .gitignore and .env while matching source files
	code, stdout, stderr = runE2E(repo, fc, fc, "grep", "E2E_NEEDLE")
	if code != apperr.ExitOK {
		t.Fatalf("grep failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "internal/auth/session.go:6:") || !strings.Contains(stdout, "packages/web/client.ts:3:") {
		t.Errorf("grep missing expected matches:\n%s", stdout)
	}
	if strings.Contains(stdout, "ignored.log") || strings.Contains(stdout, ".env") {
		t.Errorf("grep leaked ignored or protected file:\n%s", stdout)
	}

	// 8. sync --full
	fc.Advance(5 * time.Second)
	code, stdout, stderr = runE2E(repo, fc, fc, "sync", "--full")
	if code != apperr.ExitOK {
		t.Fatalf("sync --full failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "files=3") {
		t.Errorf("expected files=3 after sync --full, got %q", stdout)
	}

	// 9. final doctor check
	code, stdout, stderr = runE2E(repo, fc, fc, "doctor")
	if code != apperr.ExitOK {
		t.Fatalf("final doctor failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[error]") || strings.Contains(stdout, "[warn]") {
		t.Errorf("expected healthy final doctor, got:\n%s", stdout)
	}
}

func TestE2ESubdirWorkDirPOSIXPaths(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}

	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))
	runGit(t, repo, "init")

	writeTestFile(t, repo, "packages/api/handler.go", strings.Join([]string{
		"package api",
		"",
		"func HandleHealth() string {",
		"\treturn \"SUBDIR_TOKEN_OK\"",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "packages/web/app.ts", strings.Join([]string{
		"export function renderHealth(): string {",
		"  return \"SUBDIR_TOKEN_OK\";",
		"}",
		"",
	}, "\n"))
	writeTestFile(t, repo, "crates/core/src/lib.rs", strings.Join([]string{
		"pub fn check_health() -> &'static str {",
		"    \"SUBDIR_TOKEN_OK\"",
		"}",
		"",
	}, "\n"))

	fc := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	code, _, stderr := runE2E(repo, fc, fc, "init")
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr)
	}

	subdir := filepath.Join(repo, "packages", "api")

	// find from packages/api returns repo-root-relative POSIX paths for all languages.
	for _, tc := range []struct {
		query    string
		wantPath string
	}{
		{"HandleHealth", "packages/api/handler.go"},
		{"renderHealth", "packages/web/app.ts"},
		{"check_health", "crates/core/src/lib.rs"},
	} {
		code, stdout, stderr := runE2E(subdir, fc, fc, "find", tc.query)
		if code != apperr.ExitOK {
			t.Fatalf("find %s from subdir failed: code=%d stderr=%q", tc.query, code, stderr)
		}
		entry, err := index.ParseSymbolLine(strings.TrimSpace(stdout))
		if err != nil {
			t.Fatalf("parse find output %q: %v", stdout, err)
		}
		if entry.RelPath != tc.wantPath {
			t.Errorf("find %s relPath = %q, want %q", tc.query, entry.RelPath, tc.wantPath)
		}
		if strings.Contains(entry.RelPath, "\\") || strings.HasPrefix(entry.RelPath, "..") {
			t.Errorf("relPath is not repo-root POSIX relative: %q", entry.RelPath)
		}

		// Pass find's output path directly to slice from the same subdir WorkDir.
		rangeArg := fmt.Sprintf("%d-%d", entry.StartLine, entry.EndLine)
		code, sliceOut, sliceErr := runE2E(subdir, fc, fc, "slice", entry.RelPath, rangeArg)
		if code != apperr.ExitOK {
			t.Fatalf("slice %s %s from subdir failed: code=%d stderr=%q", entry.RelPath, rangeArg, code, sliceErr)
		}
		if !strings.Contains(sliceOut, "SUBDIR_TOKEN_OK") {
			t.Errorf("slice %s output missing expected body:\n%s", entry.RelPath, sliceOut)
		}
	}

	// grep from packages/api returns repo-root-relative POSIX paths.
	code, stdout, stderr := runE2E(subdir, fc, fc, "grep", "SUBDIR_TOKEN_OK")
	if code != apperr.ExitOK {
		t.Fatalf("grep from subdir failed: code=%d stderr=%q", code, stderr)
	}
	for _, wantPrefix := range []string{
		"crates/core/src/lib.rs:2:",
		"packages/api/handler.go:4:",
		"packages/web/app.ts:2:",
	} {
		if !strings.Contains(stdout, wantPrefix) {
			t.Errorf("grep from subdir missing %q:\n%s", wantPrefix, stdout)
		}
	}

	// doctor from packages/api succeeds and resolves repo root.
	code, stdout, stderr = runE2E(subdir, fc, fc, "doctor")
	if code != apperr.ExitOK {
		t.Fatalf("doctor from subdir failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[error]") {
		t.Errorf("doctor from subdir reported error:\n%s", stdout)
	}
}

func TestE2ENonGitWorkflow(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	writeTestFile(t, repo, "main.go", "package main\n\nfunc NonGitMain() {}\n")
	writeTestFile(t, repo, "src/util.ts", "export function nonGitHelper(): number {\n  return 1;\n}\n")

	fc := clock.NewFakeClock(time.Now().Add(1 * time.Minute))

	code, _, stderr := runE2E(repo, fc, fc, "init")
	if code != apperr.ExitOK {
		t.Fatalf("non-git init failed: code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr := runE2E(repo, fc, fc, "doctor")
	if code != apperr.ExitOK {
		t.Fatalf("non-git doctor failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "[skip] hook:") {
		t.Errorf("expected [skip] hook in non-git doctor, got:\n%s", stdout)
	}

	code, stdout, stderr = runE2E(repo, fc, fc, "find", "nonGitHelper")
	if code != apperr.ExitOK {
		t.Fatalf("non-git find failed: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "src/util.ts:1-3 (3L)\tts\tfunction\t") {
		t.Errorf("unexpected non-git find output: %q", stdout)
	}
}

func TestE2ECRLFLineNumberConsistency(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	writeTestFile(t, repo, "crlf.go", strings.Join([]string{
		"package main",
		"",
		"// header comment",
		"func CRLFFunc() string {",
		"\treturn \"CRLF_MARKER_GO\"",
		"}",
		"",
	}, "\r\n"))

	writeTestFile(t, repo, "crlf.ts", strings.Join([]string{
		"// ts header",
		"export function crlfHelper(): string {",
		"  return \"CRLF_MARKER_TS\";",
		"}",
		"",
	}, "\r\n"))

	writeTestFile(t, repo, "crlf.rs", strings.Join([]string{
		"#[inline]",
		"pub fn crlf_rust() -> &'static str {",
		"    \"CRLF_MARKER_RS\"",
		"}",
		"",
	}, "\r\n"))

	writeTestFile(t, repo, "lf.go", "package main\n\nfunc LFFunc() {}\n")

	fc := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	code, _, stderr := runE2E(repo, fc, fc, "init")
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr)
	}

	cases := []struct {
		query         string
		wantPath      string
		wantStart     int
		wantEnd       int
		wantTotal     int
		wantFirstLine string
		wantLastLine  string
	}{
		{
			query:         "CRLFFunc",
			wantPath:      "crlf.go",
			wantStart:     4,
			wantEnd:       6,
			wantTotal:     6,
			wantFirstLine: "4: func CRLFFunc() string {",
			wantLastLine:  "6: }",
		},
		{
			query:         "crlfHelper",
			wantPath:      "crlf.ts",
			wantStart:     2,
			wantEnd:       4,
			wantTotal:     4,
			wantFirstLine: "2: export function crlfHelper(): string {",
			wantLastLine:  "4: }",
		},
		{
			query:         "crlf_rust",
			wantPath:      "crlf.rs",
			wantStart:     1,
			wantEnd:       4,
			wantTotal:     4,
			wantFirstLine: "1: #[inline]",
			wantLastLine:  "4: }",
		},
	}

	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			code, stdout, stderr := runE2E(repo, fc, fc, "find", tc.query)
			if code != apperr.ExitOK {
				t.Fatalf("find %s failed: code=%d stderr=%q", tc.query, code, stderr)
			}
			entry, err := index.ParseSymbolLine(strings.TrimSpace(stdout))
			if err != nil {
				t.Fatalf("parse find line %q: %v", stdout, err)
			}
			if entry.RelPath != tc.wantPath || entry.StartLine != tc.wantStart || entry.EndLine != tc.wantEnd || entry.TotalLines != tc.wantTotal {
				t.Fatalf("entry = %+v, want %s:%d-%d (%dL)", entry, tc.wantPath, tc.wantStart, tc.wantEnd, tc.wantTotal)
			}

			rangeArg := fmt.Sprintf("%d-%d", entry.StartLine, entry.EndLine)
			code, sliceOut, sliceErr := runE2E(repo, fc, fc, "slice", entry.RelPath, rangeArg)
			if code != apperr.ExitOK {
				t.Fatalf("slice failed: code=%d stderr=%q", code, sliceErr)
			}
			if strings.Contains(sliceOut, "\r") {
				t.Errorf("slice output contains CR: %q", sliceOut)
			}
			lines := strings.Split(strings.TrimSuffix(sliceOut, "\n"), "\n")
			if len(lines) != tc.wantEnd-tc.wantStart+1 {
				t.Fatalf("slice line count = %d, want %d:\n%s", len(lines), tc.wantEnd-tc.wantStart+1, sliceOut)
			}
			if lines[0] != tc.wantFirstLine {
				t.Errorf("first line = %q, want %q", lines[0], tc.wantFirstLine)
			}
			if lines[len(lines)-1] != tc.wantLastLine {
				t.Errorf("last line = %q, want %q", lines[len(lines)-1], tc.wantLastLine)
			}
		})
	}
}

func TestE2EAllExitCodes(t *testing.T) {
	base := t.TempDir()
	isolateGitEnv(t, base)

	outside := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE_SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	uninitRepo := filepath.Join(base, "uninit")
	if err := os.MkdirAll(uninitRepo, 0o755); err != nil {
		t.Fatal(err)
	}

	// Exit 2: uninitialized find / sync / doctor
	for _, cmd := range [][]string{{"find", "Foo"}, {"sync"}, {"doctor"}} {
		t.Run("exit2_uninit_"+cmd[0], func(t *testing.T) {
			code, _, _ := runE2E(uninitRepo, nil, nil, cmd...)
			if code != apperr.ExitNotFound {
				t.Errorf("%v on uninitialized repo exit=%d, want %d", cmd, code, apperr.ExitNotFound)
			}
			if _, err := os.Stat(filepath.Join(uninitRepo, ".shiori")); !os.IsNotExist(err) {
				t.Errorf("%v should not create .shiori directory", cmd)
			}
		})
	}

	// Set up initialized repository for remaining exit codes.
	repo := filepath.Join(base, "repo")
	writeTestFile(t, repo, "main.go", "package main\n\nfunc Alpha() {}\n")

	var bigLines strings.Builder
	for i := 1; i <= 260; i++ {
		fmt.Fprintf(&bigLines, "line %d\n", i)
	}
	writeTestFile(t, repo, "big.txt", bigLines.String())

	fc := clock.NewFakeClock(time.Now().Add(1 * time.Minute))
	code, _, stderr := runE2E(repo, fc, fc, "init")
	if code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, stderr)
	}

	// Exit 0: normal hit & 0 matches
	t.Run("exit0_normal_and_zero_matches", func(t *testing.T) {
		code, stdout, _ := runE2E(repo, fc, fc, "find", "Alpha")
		if code != apperr.ExitOK || !strings.Contains(stdout, "main.go:") {
			t.Errorf("find Alpha: code=%d stdout=%q", code, stdout)
		}
		code, stdout, stderr := runE2E(repo, fc, fc, "find", "NoSuchSymbolXYZ")
		if code != apperr.ExitOK || stdout != "" || !strings.Contains(stderr, "0 matches") {
			t.Errorf("find 0 matches: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	// Exit 1: invalid flag & path traversal
	t.Run("exit1_invalid_flag_and_traversal", func(t *testing.T) {
		code, _, stderr := runE2E(repo, fc, fc, "find", "--bogus-flag", "Alpha")
		if code != apperr.ExitInvalidArgs || !strings.Contains(stderr, string(apperr.CodeInvalidArgs)) {
			t.Errorf("invalid flag: code=%d stderr=%q", code, stderr)
		}
		code, _, stderr = runE2E(repo, fc, fc, "slice", "../outside.txt", "1-1")
		if code != apperr.ExitInvalidArgs || !strings.Contains(stderr, string(apperr.CodeInvalidArgs)) {
			t.Errorf("path traversal slice: code=%d stderr=%q", code, stderr)
		}
		code, _, stderr = runE2E(repo, fc, fc, "grep", "OUTSIDE", "../outside.txt")
		if code != apperr.ExitInvalidArgs || !strings.Contains(stderr, string(apperr.CodeInvalidArgs)) {
			t.Errorf("path traversal grep: code=%d stderr=%q", code, stderr)
		}
	})

	// Exit 2: slice non-existent file
	t.Run("exit2_slice_missing_file", func(t *testing.T) {
		code, _, stderr := runE2E(repo, fc, fc, "slice", "does_not_exist.go", "1-5")
		if code != apperr.ExitNotFound || !strings.Contains(stderr, string(apperr.CodeNotFound)) {
			t.Errorf("slice missing file: code=%d stderr=%q", code, stderr)
		}
	})

	// Exit 3: slice 251 lines
	t.Run("exit3_slice_251_lines", func(t *testing.T) {
		code, _, stderr := runE2E(repo, fc, fc, "slice", "big.txt", "1-251")
		if code != apperr.ExitSliceTooLarge || !strings.Contains(stderr, string(apperr.CodeSliceTooLarge)) {
			t.Errorf("slice 251 lines: code=%d stderr=%q", code, stderr)
		}
	})

	// Exit 4: fresh (non-stale) .shiori/index.lock with FakeClock as both Clock and Sleeper.
	// Also verify find returns 0 with a stale warning under the same lock condition.
	t.Run("exit4_lock_timeout_sync_and_warn_find", func(t *testing.T) {
		// Modify a file so sync / Lazy Sync actually needs to acquire the lock.
		writeTestFile(t, repo, "main.go", "package main\n\nfunc Alpha() {}\nfunc Beta() {}\n")

		lockPath := filepath.Join(repo, ".shiori", "index.lock")
		lockPayload, err := json.Marshal(osfs.LockInfo{
			PID:               os.Getpid(),
			CreatedAtUnixNano: fc.Now().UnixNano(),
		})
		if err != nil {
			t.Fatalf("marshal lock info: %v", err)
		}
		if err := os.WriteFile(lockPath, lockPayload, 0o600); err != nil {
			t.Fatalf("write lock file: %v", err)
		}
		defer func() { _ = os.Remove(lockPath) }()

		// Sync must fail with ExitLockTimeout (4) without real-time waiting.
		syncClock := clock.NewFakeClock(fc.Now())
		code, _, stderr := runE2E(repo, syncClock, syncClock, "sync")
		if code != apperr.ExitLockTimeout || !strings.Contains(stderr, string(apperr.CodeLockTimeout)) {
			t.Errorf("sync with fresh lock: code=%d stderr=%q, want exit 4", code, stderr)
		}

		// Find must warn on stderr and exit 0 with existing index results.
		findClock := clock.NewFakeClock(fc.Now())
		code, stdout, stderr := runE2E(repo, findClock, findClock, "find", "Alpha")
		if code != apperr.ExitOK {
			t.Errorf("find with fresh lock: code=%d stderr=%q, want exit 0", code, stderr)
		}
		if !strings.Contains(stdout, "main.go:") {
			t.Errorf("find with fresh lock should return stale index entry, got %q", stdout)
		}
		if !strings.Contains(stderr, "index is locked by another process") {
			t.Errorf("find with fresh lock should warn on stderr, got %q", stderr)
		}
	})

	// Exit 5: corrupted index.tsv -> doctor and find --no-sync
	t.Run("exit5_corrupted_index", func(t *testing.T) {
		idxPath := filepath.Join(repo, ".shiori", "index.tsv")
		if err := os.WriteFile(idxPath, []byte("not-a-valid-tsv-line\n"), 0o644); err != nil {
			t.Fatalf("corrupt index.tsv: %v", err)
		}

		code, stdout, _ := runE2E(repo, fc, fc, "doctor")
		if code != apperr.ExitIOFailure {
			t.Errorf("doctor with corrupted index: code=%d stdout=%q, want exit 5", code, stdout)
		}

		code, _, stderr := runE2E(repo, fc, fc, "find", "--no-sync", "Alpha")
		if code != apperr.ExitIOFailure || !strings.Contains(stderr, string(apperr.CodeIOFailure)) {
			t.Errorf("find --no-sync with corrupted index: code=%d stderr=%q, want exit 5", code, stderr)
		}
	})
}
