package gitclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const defaultTimeout = 2 * time.Second

var (
	// ErrNotGitRepo indicates the target directory is not inside a Git work tree.
	ErrNotGitRepo = errors.New("not a git repository")
	// ErrGitUnavailable indicates the git binary could not be found in PATH.
	ErrGitUnavailable = errors.New("git binary not available")
)

// IsNotGit reports whether err represents a non-Git environment
// (either outside a Git repository or git is not installed).
func IsNotGit(err error) bool {
	return errors.Is(err, ErrNotGitRepo) || errors.Is(err, ErrGitUnavailable)
}

// Client executes a fixed set of read-only git commands with a timeout and
// GIT_OPTIONAL_LOCKS=0.
type Client struct {
	GitBinary string
	Timeout   time.Duration
}

// New returns a Client configured with the default git binary and 2s timeout.
func New() *Client {
	return &Client{
		GitBinary: "git",
		Timeout:   defaultTimeout,
	}
}

func (c *Client) binary() string {
	if c != nil && c.GitBinary != "" {
		return c.GitBinary
	}
	return "git"
}

func (c *Client) timeout() time.Duration {
	if c != nil && c.Timeout > 0 {
		return c.Timeout
	}
	return defaultTimeout
}

func (c *Client) run(dir string, args ...string) ([]byte, []byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout())
	defer cancel()

	cmd := exec.CommandContext(ctx, c.binary(), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), stderr.Bytes(), 0, nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return stdout.Bytes(), stderr.Bytes(), -1, ErrGitUnavailable
	}
	if ctx.Err() != nil {
		return stdout.Bytes(), stderr.Bytes(), -1, fmt.Errorf("git %s: %w", strings.Join(args, " "), ctx.Err())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), err
	}
	return stdout.Bytes(), stderr.Bytes(), -1, err
}

func isNotGitStderr(stderr []byte) bool {
	s := strings.ToLower(string(stderr))
	return strings.Contains(s, "not a git repository") ||
		strings.Contains(s, "must be run in a work tree")
}

// ShowToplevel returns the repository top-level directory as a clean OS path.
func (c *Client) ShowToplevel(dir string) (string, error) {
	stdout, stderr, code, err := c.run(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		if errors.Is(err, ErrGitUnavailable) {
			return "", err
		}
		if code == 128 || isNotGitStderr(stderr) {
			return "", ErrNotGitRepo
		}
		return "", fmt.Errorf("git rev-parse --show-toplevel: %w (%s)", err, strings.TrimSpace(string(stderr)))
	}
	out := strings.TrimRight(string(stdout), "\r\n")
	if out == "" {
		return "", ErrNotGitRepo
	}
	return filepath.Clean(filepath.FromSlash(out)), nil
}

// HooksPath returns the absolute path to the Git hooks directory resolved via
// "git rev-parse --git-path hooks".
func (c *Client) HooksPath(dir string) (string, error) {
	stdout, stderr, code, err := c.run(dir, "rev-parse", "--git-path", "hooks")
	if err != nil {
		if errors.Is(err, ErrGitUnavailable) {
			return "", err
		}
		if code == 128 || isNotGitStderr(stderr) {
			return "", ErrNotGitRepo
		}
		return "", fmt.Errorf("git rev-parse --git-path hooks: %w (%s)", err, strings.TrimSpace(string(stderr)))
	}
	out := strings.TrimRight(string(stdout), "\r\n")
	if out == "" {
		return "", ErrNotGitRepo
	}
	p := filepath.FromSlash(out)
	if !filepath.IsAbs(p) {
		absDir, absErr := filepath.Abs(dir)
		if absErr != nil {
			return "", absErr
		}
		p = filepath.Join(absDir, p)
	}
	return filepath.Clean(p), nil
}

// ConfiguredHooksPath returns the value of "git config --get core.hooksPath",
// or an empty string with nil error if unset.
func (c *Client) ConfiguredHooksPath(dir string) (string, error) {
	stdout, stderr, code, err := c.run(dir, "config", "--get", "core.hooksPath")
	if err != nil {
		if errors.Is(err, ErrGitUnavailable) {
			return "", err
		}
		if code == 1 {
			return "", nil
		}
		if code == 128 || isNotGitStderr(stderr) {
			return "", ErrNotGitRepo
		}
		return "", fmt.Errorf("git config --get core.hooksPath: %w (%s)", err, strings.TrimSpace(string(stderr)))
	}
	return strings.TrimRight(string(stdout), "\r\n"), nil
}

// StagedPaths returns POSIX relative paths of staged changes using
// "git diff --cached --name-only --no-renames -z".
func (c *Client) StagedPaths(dir string) ([]string, error) {
	stdout, stderr, code, err := c.run(dir, "diff", "--cached", "--name-only", "--no-renames", "-z")
	if err != nil {
		if errors.Is(err, ErrGitUnavailable) {
			return nil, err
		}
		if code == 128 || isNotGitStderr(stderr) {
			return nil, ErrNotGitRepo
		}
		if code == 129 && strings.Contains(string(stderr), "--no-index") {
			return nil, ErrNotGitRepo
		}
		return nil, fmt.Errorf("git diff --cached: %w (%s)", err, strings.TrimSpace(string(stderr)))
	}
	if len(stdout) == 0 {
		return nil, nil
	}
	parts := bytes.Split(stdout, []byte{0})
	paths := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		paths = append(paths, string(p))
	}
	return paths, nil
}
