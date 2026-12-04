package index

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"shiori/internal/shared/clock"
)

type mockInitRepo struct {
	*mockRepo

	gitignoreData       []byte
	gitignoreExists     bool
	gitignoreIsSymlink  bool
	gitignoreWriteCount int

	configuredHooksPath string
	hookData            []byte
	hookExists          bool
	hookIsSymlink       bool
	hookWriteCount      int
	hookCreatedNew      bool

	agentRulesData   []byte
	agentRulesExists bool
}

func newMockInitRepo() *mockInitRepo {
	m := newMockRepo()
	m.shioriExists = false
	return &mockInitRepo{
		mockRepo: m,
	}
}

func (r *mockInitRepo) EnsureShioriDir() error {
	r.shioriExists = true
	return nil
}

func (r *mockInitRepo) ReadGitignore() ([]byte, bool, bool, error) {
	if r.gitignoreIsSymlink {
		return nil, true, true, nil
	}
	if !r.gitignoreExists {
		return nil, false, false, nil
	}
	cp := make([]byte, len(r.gitignoreData))
	copy(cp, r.gitignoreData)
	return cp, true, false, nil
}

func (r *mockInitRepo) WriteGitignore(data []byte) error {
	r.gitignoreData = append([]byte(nil), data...)
	r.gitignoreExists = true
	r.gitignoreWriteCount++
	return nil
}

func (r *mockInitRepo) GitHooksStatus(_ context.Context) (bool, string, error) {
	if !r.isGit {
		return false, "", nil
	}
	return true, r.configuredHooksPath, nil
}

func (r *mockInitRepo) ReadPreCommitHook(_ context.Context) ([]byte, bool, bool, error) {
	if r.hookIsSymlink {
		return nil, true, true, nil
	}
	if !r.hookExists {
		return nil, false, false, nil
	}
	cp := make([]byte, len(r.hookData))
	copy(cp, r.hookData)
	return cp, true, false, nil
}

func (r *mockInitRepo) WritePreCommitHook(_ context.Context, data []byte, createNew bool) error {
	r.hookData = append([]byte(nil), data...)
	r.hookExists = true
	r.hookWriteCount++
	r.hookCreatedNew = createNew
	return nil
}

func (r *mockInitRepo) CreateAgentRulesIfNotExist(data []byte) (bool, error) {
	if r.agentRulesExists {
		return false, nil
	}
	r.agentRulesData = append([]byte(nil), data...)
	r.agentRulesExists = true
	return true, nil
}

func TestUpdateGitignoreContent(t *testing.T) {
	cases := []struct {
		name        string
		existing    string
		exists      bool
		want        string
		wantChanged bool
	}{
		{
			name:        "missing gitignore creates new with LF",
			exists:      false,
			want:        ".shiori/\n",
			wantChanged: true,
		},
		{
			name:        "empty existing gitignore writes .shiori/",
			existing:    "",
			exists:      true,
			want:        ".shiori/\n",
			wantChanged: true,
		},
		{
			name:        "already registered .shiori",
			existing:    "dist/\n.shiori\n",
			exists:      true,
			want:        "dist/\n.shiori\n",
			wantChanged: false,
		},
		{
			name:        "already registered .shiori/",
			existing:    "dist/\n.shiori/\n",
			exists:      true,
			want:        "dist/\n.shiori/\n",
			wantChanged: false,
		},
		{
			name:        "already registered /.shiori",
			existing:    "/.shiori\n",
			exists:      true,
			want:        "/.shiori\n",
			wantChanged: false,
		},
		{
			name:        "already registered /.shiori/ with CRLF",
			existing:    "node_modules/\r\n/.shiori/\r\n",
			exists:      true,
			want:        "node_modules/\r\n/.shiori/\r\n",
			wantChanged: false,
		},
		{
			name:        "no trailing newline appends newline first",
			existing:    "node_modules/",
			exists:      true,
			want:        "node_modules/\n.shiori/\n",
			wantChanged: true,
		},
		{
			name:        "CRLF file preserves CRLF with trailing newline",
			existing:    "node_modules/\r\ndist/\r\n",
			exists:      true,
			want:        "node_modules/\r\ndist/\r\n.shiori/\r\n",
			wantChanged: true,
		},
		{
			name:        "CRLF file without trailing newline preserves CRLF",
			existing:    "node_modules/\r\ndist/",
			exists:      true,
			want:        "node_modules/\r\ndist/\r\n.shiori/\r\n",
			wantChanged: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := UpdateGitignoreContent([]byte(tc.existing), tc.exists)
			if changed != tc.wantChanged {
				t.Errorf("changed = %v, want %v", changed, tc.wantChanged)
			}
			if string(got) != tc.want {
				t.Errorf("content = %q, want %q", string(got), tc.want)
			}
		})
	}
}

func TestUpdatePreCommitHookContent(t *testing.T) {
	t.Run("missing hook creates new sh script", func(t *testing.T) {
		got, status, skipReason := UpdatePreCommitHookContent(nil, false)
		if status != HookStatusInstalled || skipReason != "" {
			t.Fatalf("status=%q skipReason=%q, want installed / empty", status, skipReason)
		}
		want := "#!/bin/sh\n" + HookMarkerStart + "\n" + HookCommand + "\n" + HookMarkerEnd + "\n"
		if string(got) != want {
			t.Errorf("got:\n%q\nwant:\n%q", string(got), want)
		}
	})

	t.Run("existing sh hook appends marker block preserving existing content", func(t *testing.T) {
		existing := "#!/bin/sh\necho existing-hook\n"
		got, status, skipReason := UpdatePreCommitHookContent([]byte(existing), true)
		if status != HookStatusUpdated || skipReason != "" {
			t.Fatalf("status=%q skipReason=%q, want updated / empty", status, skipReason)
		}
		if !strings.HasPrefix(string(got), existing) {
			t.Errorf("existing content not preserved: %q", string(got))
		}
		if strings.Count(string(got), HookMarkerStart) != 1 || strings.Count(string(got), HookMarkerEnd) != 1 {
			t.Errorf("marker block count != 1: %q", string(got))
		}
	})

	t.Run("existing bash, zsh, env sh, and no-shebang hooks are supported", func(t *testing.T) {
		inputs := []string{
			"#!/bin/bash\necho ok",
			"#!/usr/bin/env zsh\necho ok\n",
			"#!/usr/bin/env -S sh -e\necho ok\n",
			"echo no-shebang\n",
		}
		for _, in := range inputs {
			got, status, skipReason := UpdatePreCommitHookContent([]byte(in), true)
			if status != HookStatusUpdated || skipReason != "" {
				t.Errorf("input %q: status=%q skipReason=%q, want updated", in, status, skipReason)
			}
			if !strings.Contains(string(got), HookCommand) {
				t.Errorf("input %q: missing HookCommand in %q", in, string(got))
			}
		}
	})

	t.Run("existing marker block is replaced idempotently", func(t *testing.T) {
		existing := "#!/bin/sh\necho before\n" + HookMarkerStart + "\nold-command\n" + HookMarkerEnd + "\necho after\n"
		first, status1, _ := UpdatePreCommitHookContent([]byte(existing), true)
		if status1 != HookStatusUpdated {
			t.Fatalf("first status = %q, want updated", status1)
		}
		if strings.Contains(string(first), "old-command") {
			t.Errorf("old command not replaced: %q", string(first))
		}
		if !strings.Contains(string(first), "echo before") || !strings.Contains(string(first), "echo after") {
			t.Errorf("surrounding content lost: %q", string(first))
		}
		second, status2, _ := UpdatePreCommitHookContent(first, true)
		if status2 != HookStatusUpdated {
			t.Fatalf("second status = %q, want updated", status2)
		}
		if string(second) != string(first) {
			t.Errorf("not idempotent:\nfirst:  %q\nsecond: %q", string(first), string(second))
		}
		if strings.Count(string(second), HookMarkerStart) != 1 {
			t.Errorf("marker block duplicated: %q", string(second))
		}
	})

	t.Run("python shebang is skipped without modification", func(t *testing.T) {
		existing := "#!/usr/bin/env python3\nprint('hello')\n"
		got, status, skipReason := UpdatePreCommitHookContent([]byte(existing), true)
		if status != HookStatusSkipped {
			t.Fatalf("status = %q, want skipped", status)
		}
		if skipReason == "" {
			t.Errorf("expected non-empty skipReason")
		}
		if string(got) != existing {
			t.Errorf("existing content modified: %q", string(got))
		}
	})
}

func TestHookIntegrationGuideAlwaysExitsZero(t *testing.T) {
	guide := HookIntegrationGuide()
	if !strings.Contains(guide, "Claude Code") || !strings.Contains(guide, "Stop") {
		t.Errorf("guide missing Claude Code Stop section:\n%s", guide)
	}
	if !strings.Contains(guide, "Gemini CLI") || !strings.Contains(guide, "AfterAgent") {
		t.Errorf("guide missing Gemini CLI AfterAgent section:\n%s", guide)
	}

	re := regexp.MustCompile("`(shiori sync[^`]*)`")
	matches := re.FindAllStringSubmatch(guide, -1)
	if len(matches) < 2 {
		t.Fatalf("expected at least 2 shiori sync command examples, got %d in:\n%s", len(matches), guide)
	}
	for _, m := range matches {
		cmd := strings.TrimSpace(m[1])
		if !strings.HasSuffix(cmd, "|| true") && !strings.HasSuffix(cmd, "exit 0") {
			t.Errorf("hook guide command %q does not end with '|| true' or 'exit 0'", cmd)
		}
	}
}

func TestAgentRulesSnippetRequiredContents(t *testing.T) {
	snippet := AgentRulesSnippet()
	required := []string{
		"shiori find",
		"shiori slice",
		"80L",
		".shiori/index.tsv",
		"shiori grep",
	}
	for _, token := range required {
		if !strings.Contains(snippet, token) {
			t.Errorf("AgentRulesSnippet missing %q:\n%s", token, snippet)
		}
	}
}

func TestInitServiceScenarios(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	t.Run("git repo with core.hooksPath skips hook and emits manual notice", func(t *testing.T) {
		repo := newMockInitRepo()
		repo.isGit = true
		repo.configuredHooksPath = ".husky"
		repo.files["main.go"] = mockFile{
			content: []byte("package main\nfunc Hello() {}\n"),
			mtime:   now.Add(-time.Minute).UnixNano(),
		}

		syncSvc := NewSyncService(repo, NewParserRegistry(), clock.NewFakeClock(now))
		initSvc := NewInitService(repo, syncSvc)

		report, err := initSvc.Init(context.Background(), InitOptions{})
		if err != nil {
			t.Fatalf("Init error: %v", err)
		}
		if report.TotalFiles != 1 || report.TotalSymbols != 1 {
			t.Errorf("files=%d symbols=%d, want 1/1", report.TotalFiles, report.TotalSymbols)
		}
		if !report.GitignoreUpdated {
			t.Errorf("expected GitignoreUpdated=true")
		}
		if report.HookStatus != HookStatusSkipped {
			t.Errorf("HookStatus = %q, want skipped", report.HookStatus)
		}
		if repo.hookWriteCount != 0 {
			t.Errorf("hookWriteCount = %d, want 0", repo.hookWriteCount)
		}
		if !strings.Contains(report.HookManualNotice, "core.hooksPath") || !strings.Contains(report.HookManualNotice, HookCommand) {
			t.Errorf("HookManualNotice = %q, want core.hooksPath reason and manual command", report.HookManualNotice)
		}
	})

	t.Run("non-git repo skips hook without manual notice", func(t *testing.T) {
		repo := newMockInitRepo()
		repo.isGit = false
		repo.files["main.go"] = mockFile{
			content: []byte("package main\nfunc Hello() {}\n"),
			mtime:   now.Add(-time.Minute).UnixNano(),
		}

		syncSvc := NewSyncService(repo, NewParserRegistry(), clock.NewFakeClock(now))
		initSvc := NewInitService(repo, syncSvc)

		report, err := initSvc.Init(context.Background(), InitOptions{})
		if err != nil {
			t.Fatalf("Init error: %v", err)
		}
		if report.HookStatus != HookStatusSkipped {
			t.Errorf("HookStatus = %q, want skipped", report.HookStatus)
		}
		if report.HookManualNotice != "" {
			t.Errorf("expected empty HookManualNotice for non-git, got %q", report.HookManualNotice)
		}
		if repo.hookWriteCount != 0 {
			t.Errorf("hookWriteCount = %d, want 0", repo.hookWriteCount)
		}
	})

	t.Run("with-agent-rules creates AGENTS.md when absent and leaves intact when present", func(t *testing.T) {
		repo := newMockInitRepo()
		repo.isGit = true

		syncSvc := NewSyncService(repo, NewParserRegistry(), clock.NewFakeClock(now))
		initSvc := NewInitService(repo, syncSvc)

		rep1, err := initSvc.Init(context.Background(), InitOptions{WithAgentRules: true})
		if err != nil {
			t.Fatalf("first Init error: %v", err)
		}
		if !rep1.AgentRulesCreated || rep1.AgentRulesExisted {
			t.Errorf("first Init: created=%v existed=%v, want true/false", rep1.AgentRulesCreated, rep1.AgentRulesExisted)
		}

		// Replace AGENTS.md with custom content and re-run.
		custom := "# Custom AGENTS\nDo not overwrite.\n"
		repo.agentRulesData = []byte(custom)
		repo.agentRulesExists = true

		rep2, err := initSvc.Init(context.Background(), InitOptions{WithAgentRules: true})
		if err != nil {
			t.Fatalf("second Init error: %v", err)
		}
		if rep2.AgentRulesCreated || !rep2.AgentRulesExisted {
			t.Errorf("second Init: created=%v existed=%v, want false/true", rep2.AgentRulesCreated, rep2.AgentRulesExisted)
		}
		if string(repo.agentRulesData) != custom {
			t.Errorf("AGENTS.md was overwritten: %q", string(repo.agentRulesData))
		}
	})

	t.Run("symlink pre-commit hook is skipped without writing and emits manual notice", func(t *testing.T) {
		repo := newMockInitRepo()
		repo.isGit = true
		repo.hookIsSymlink = true
		repo.files["main.go"] = mockFile{
			content: []byte("package main\nfunc Hello() {}\n"),
			mtime:   now.Add(-time.Minute).UnixNano(),
		}

		syncSvc := NewSyncService(repo, NewParserRegistry(), clock.NewFakeClock(now))
		initSvc := NewInitService(repo, syncSvc)

		report, err := initSvc.Init(context.Background(), InitOptions{})
		if err != nil {
			t.Fatalf("Init error: %v", err)
		}
		if report.HookStatus != HookStatusSkipped {
			t.Errorf("HookStatus = %q, want skipped", report.HookStatus)
		}
		if repo.hookWriteCount != 0 {
			t.Errorf("hookWriteCount = %d, want 0", repo.hookWriteCount)
		}
		if !strings.Contains(report.HookManualNotice, "symlink") || !strings.Contains(report.HookManualNotice, HookCommand) {
			t.Errorf("HookManualNotice = %q, want symlink reason and manual command", report.HookManualNotice)
		}
	})

	t.Run("symlink .gitignore is skipped without writing and emits manual notice", func(t *testing.T) {
		repo := newMockInitRepo()
		repo.isGit = true
		repo.gitignoreIsSymlink = true
		repo.files["main.go"] = mockFile{
			content: []byte("package main\nfunc Hello() {}\n"),
			mtime:   now.Add(-time.Minute).UnixNano(),
		}

		syncSvc := NewSyncService(repo, NewParserRegistry(), clock.NewFakeClock(now))
		initSvc := NewInitService(repo, syncSvc)

		report, err := initSvc.Init(context.Background(), InitOptions{})
		if err != nil {
			t.Fatalf("Init error: %v", err)
		}
		if report.GitignoreUpdated || !report.GitignoreSkipped {
			t.Errorf("GitignoreUpdated=%v GitignoreSkipped=%v, want false/true", report.GitignoreUpdated, report.GitignoreSkipped)
		}
		if repo.gitignoreWriteCount != 0 {
			t.Errorf("gitignoreWriteCount = %d, want 0", repo.gitignoreWriteCount)
		}
		if !strings.Contains(report.GitignoreManualNotice, "symlink") || !strings.Contains(report.GitignoreManualNotice, ".shiori/") {
			t.Errorf("GitignoreManualNotice = %q, want symlink reason and .shiori/ guidance", report.GitignoreManualNotice)
		}
	})

	t.Run("re-running init with identical hook content skips rewrite", func(t *testing.T) {
		repo := newMockInitRepo()
		repo.isGit = true

		syncSvc := NewSyncService(repo, NewParserRegistry(), clock.NewFakeClock(now))
		initSvc := NewInitService(repo, syncSvc)

		if _, err := initSvc.Init(context.Background(), InitOptions{}); err != nil {
			t.Fatalf("first Init error: %v", err)
		}
		if repo.hookWriteCount != 1 {
			t.Fatalf("hookWriteCount after first init = %d, want 1", repo.hookWriteCount)
		}

		rep2, err := initSvc.Init(context.Background(), InitOptions{})
		if err != nil {
			t.Fatalf("second Init error: %v", err)
		}
		if repo.hookWriteCount != 1 {
			t.Errorf("hookWriteCount after second init = %d, want 1 (no unnecessary rewrite)", repo.hookWriteCount)
		}
		if rep2.HookMessage != "already registered" {
			t.Errorf("HookMessage = %q, want %q", rep2.HookMessage, "already registered")
		}
	})
}
