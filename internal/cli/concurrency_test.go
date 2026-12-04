package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"shiori/internal/features/index"
	"shiori/internal/shared/apperr"
)

func TestConcurrentFindAndSync(t *testing.T) {
	repo := t.TempDir()
	isolateGitEnv(t, filepath.Dir(repo))

	const workers = 10

	// Seed 10 small files across Go, TS, and Rust, then run init.
	for i := 0; i < workers; i++ {
		switch i % 3 {
		case 0:
			writeTestFile(t, repo, fmt.Sprintf("pkg/worker_%d.go", i),
				fmt.Sprintf("package pkg\n\nfunc OldWorker%d() {}\n", i))
		case 1:
			writeTestFile(t, repo, fmt.Sprintf("web/worker_%d.ts", i),
				fmt.Sprintf("export function oldWorker%d(): number {\n  return %d;\n}\n", i, i))
		case 2:
			writeTestFile(t, repo, fmt.Sprintf("crates/worker_%d.rs", i),
				fmt.Sprintf("pub fn old_worker_%d() -> i32 {\n    %d\n}\n", i, i))
		}
	}

	var initOut, initErr bytes.Buffer
	if code := Run([]string{"init"}, Deps{WorkDir: repo, Stdout: &initOut, Stderr: &initErr}); code != apperr.ExitOK {
		t.Fatalf("init failed: code=%d stderr=%q", code, initErr.String())
	}

	type result struct {
		id     int
		isSync bool
		code   int
		stdout string
		stderr string
	}

	results := make([]result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup

	// Launch 10 goroutines: each edits its own file before running find (Lazy Sync) or sync concurrently.
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start

			var rel, content string
			switch id % 3 {
			case 0:
				rel = fmt.Sprintf("pkg/worker_%d.go", id)
				content = fmt.Sprintf("package pkg\n\n// updated\nfunc LatestWorker%d() int {\n\treturn %d\n}\n", id, id)
			case 1:
				rel = fmt.Sprintf("web/worker_%d.ts", id)
				content = fmt.Sprintf("// updated\nexport function latestWorker%d(): number {\n  return %d;\n}\n", id, id)
			case 2:
				rel = fmt.Sprintf("crates/worker_%d.rs", id)
				content = fmt.Sprintf("// updated\npub fn latest_worker_%d() -> i32 {\n    %d\n}\n", id, id)
			}
			full := filepath.Join(repo, filepath.FromSlash(rel))
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				results[id] = result{id: id, code: -1, stderr: fmt.Sprintf("write %s: %v", rel, err)}
				return
			}

			isSync := id%2 == 0
			var args []string
			if isSync {
				args = []string{"sync"}
			} else {
				args = []string{"find", "Worker"}
			}

			var out, errBuf bytes.Buffer
			code := Run(args, Deps{
				WorkDir: repo,
				Stdout:  &out,
				Stderr:  &errBuf,
			})
			results[id] = result{
				id:     id,
				isSync: isSync,
				code:   code,
				stdout: out.String(),
				stderr: errBuf.String(),
			}
		}(i)
	}

	close(start)
	wg.Wait()

	// (a) Every call exited with 0, or (for sync only) 4 (E_LOCK_TIMEOUT).
	for _, r := range results {
		if r.isSync {
			if r.code != apperr.ExitOK && r.code != apperr.ExitLockTimeout {
				t.Errorf("goroutine %d (sync) exit=%d, want 0 or 4; stderr=%q", r.id, r.code, r.stderr)
			}
		} else {
			if r.code != apperr.ExitOK {
				t.Errorf("goroutine %d (find) exit=%d, want 0; stderr=%q", r.id, r.code, r.stderr)
			}
		}
	}

	// (b) index.tsv and manifest.json are valid and parseable immediately after concurrent runs.
	verifyIndexAndManifestParseable(t, repo)

	// (c) Final sync converges to all latest symbols with no duplicates and no stale symbols.
	var finalOut, finalErr bytes.Buffer
	if code := Run([]string{"sync"}, Deps{WorkDir: repo, Stdout: &finalOut, Stderr: &finalErr}); code != apperr.ExitOK {
		t.Fatalf("final sync failed: code=%d stderr=%q", code, finalErr.String())
	}

	entries, man := verifyIndexAndManifestParseable(t, repo)
	if len(man.Files) != workers {
		t.Errorf("manifest files = %d, want %d", len(man.Files), workers)
	}
	if len(entries) != workers {
		t.Errorf("index symbol count = %d, want %d", len(entries), workers)
	}

	seenLines := make(map[string]bool, len(entries))
	seenFiles := make(map[string]string, len(entries))
	for _, e := range entries {
		line := index.FormatSymbolLine(e)
		if seenLines[line] {
			t.Errorf("duplicate symbol entry in index.tsv: %s", line)
		}
		seenLines[line] = true
		seenFiles[e.RelPath] = e.Signature
	}

	for i := 0; i < workers; i++ {
		var rel, wantSubstr string
		switch i % 3 {
		case 0:
			rel = fmt.Sprintf("pkg/worker_%d.go", i)
			wantSubstr = fmt.Sprintf("LatestWorker%d", i)
		case 1:
			rel = fmt.Sprintf("web/worker_%d.ts", i)
			wantSubstr = fmt.Sprintf("latestWorker%d", i)
		case 2:
			rel = fmt.Sprintf("crates/worker_%d.rs", i)
			wantSubstr = fmt.Sprintf("latest_worker_%d", i)
		}
		sig, ok := seenFiles[rel]
		if !ok {
			t.Errorf("missing file %s in final index", rel)
			continue
		}
		if !strings.Contains(sig, wantSubstr) {
			t.Errorf("file %s signature = %q, want substring %q", rel, sig, wantSubstr)
		}
	}

	// (d) No temporary files or lock files remain in .shiori/.
	dirEntries, err := os.ReadDir(filepath.Join(repo, ".shiori"))
	if err != nil {
		t.Fatalf("read .shiori dir: %v", err)
	}
	for _, de := range dirEntries {
		name := de.Name()
		if name != "index.tsv" && name != "manifest.json" {
			t.Errorf("unexpected leftover file in .shiori/: %s", name)
		}
	}
}

func verifyIndexAndManifestParseable(t *testing.T, repo string) ([]index.SymbolEntry, index.Manifest) {
	t.Helper()

	idxBytes, err := os.ReadFile(filepath.Join(repo, ".shiori", "index.tsv"))
	if err != nil {
		t.Fatalf("read index.tsv: %v", err)
	}
	var entries []index.SymbolEntry
	raw := strings.TrimSpace(string(idxBytes))
	if raw != "" {
		for _, line := range strings.Split(raw, "\n") {
			e, err := index.ParseSymbolLine(line)
			if err != nil {
				t.Fatalf("invalid index.tsv line %q: %v", line, err)
			}
			entries = append(entries, e)
		}
	}

	manBytes, err := os.ReadFile(filepath.Join(repo, ".shiori", "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var man index.Manifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if man.Version != index.ManifestVersion {
		t.Fatalf("manifest version = %d, want %d", man.Version, index.ManifestVersion)
	}
	return entries, man
}
