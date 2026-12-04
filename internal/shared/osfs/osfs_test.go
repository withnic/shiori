package osfs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

func TestNormalizeLFAndCountLines(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantNorm  string
		wantLines int
	}{
		{name: "empty", input: "", wantNorm: "", wantLines: 0},
		{name: "single line no newline", input: "a", wantNorm: "a", wantLines: 1},
		{name: "single line LF", input: "a\n", wantNorm: "a\n", wantLines: 1},
		{name: "two lines no trailing", input: "a\nb", wantNorm: "a\nb", wantLines: 2},
		{name: "two lines CRLF", input: "a\r\nb\r\n", wantNorm: "a\nb\n", wantLines: 2},
		{name: "mixed CRLF and LF", input: "a\r\nb\nc\r\n", wantNorm: "a\nb\nc\n", wantLines: 3},
		{name: "mixed no trailing newline", input: "a\r\nb\nc", wantNorm: "a\nb\nc", wantLines: 3},
		{name: "only LF", input: "\n", wantNorm: "\n", wantLines: 1},
		{name: "only CRLF", input: "\r\n", wantNorm: "\n", wantLines: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotNorm := string(NormalizeLF([]byte(tc.input)))
			if gotNorm != tc.wantNorm {
				t.Errorf("NormalizeLF(%q) = %q, want %q", tc.input, gotNorm, tc.wantNorm)
			}
			if gotStr := NormalizeLFString(tc.input); gotStr != tc.wantNorm {
				t.Errorf("NormalizeLFString(%q) = %q, want %q", tc.input, gotStr, tc.wantNorm)
			}
			gotLines := CountLines([]byte(tc.input))
			if gotLines != tc.wantLines {
				t.Errorf("CountLines(%q) = %d, want %d", tc.input, gotLines, tc.wantLines)
			}
		})
	}
}

func TestWriteFileAtomicSuccess(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "index.tsv")

	want := []byte("hello\nworld\n")
	if err := WriteFileAtomic(target, want, clock.NoopSleeper{}); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("content = %q, want %q", got, want)
	}

	// Ensure no temporary files remain in the directory.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "index.tsv" {
		t.Errorf("unexpected directory entries: %v", entries)
	}
}

func TestWriteFileAtomicWithMode(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "pre-commit")

	want := []byte("#!/bin/sh\necho ok\n")
	if err := WriteFileAtomicWithMode(target, want, 0o755, clock.NoopSleeper{}); err != nil {
		t.Fatalf("WriteFileAtomicWithMode failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("content = %q, want %q", got, want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("Stat failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o755 {
			t.Errorf("mode = %o, want 0755", perm)
		}
	}
}

func TestWriteFileAtomicRetrySucceedsAfter9Failures(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "manifest.json")

	attempts := 0
	renameFn := func(oldpath, newpath string) error {
		attempts++
		if attempts <= 9 {
			return errors.New("sharing violation")
		}
		return os.Rename(oldpath, newpath)
	}

	want := []byte(`{"version":1}`)
	if err := writeFileAtomic(target, want, clock.NoopSleeper{}, renameFn); err != nil {
		t.Fatalf("expected success on 10th attempt, got error: %v", err)
	}
	if attempts != 10 {
		t.Errorf("attempts = %d, want 10", attempts)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("content = %q, want %q", got, want)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("expected 1 file in dir, got %d", len(entries))
	}
}

func TestWriteFileAtomicFailsAfter10FailuresAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "manifest.json")

	attempts := 0
	renameFn := func(oldpath, newpath string) error {
		attempts++
		return errors.New("persistent sharing violation")
	}

	err := writeFileAtomic(target, []byte("data"), clock.NoopSleeper{}, renameFn)
	if err == nil {
		t.Fatal("expected error after 10 failures, got nil")
	}
	if attempts != 10 {
		t.Errorf("attempts = %d, want 10", attempts)
	}

	var appErr *apperr.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected *apperr.AppError, got %T: %v", err, err)
	}
	if appErr.Code != apperr.CodeIOFailure {
		t.Errorf("Code = %q, want %q", appErr.Code, apperr.CodeIOFailure)
	}

	// Temporary file must be cleaned up.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no leftover temp files, got %d entries", len(entries))
	}
}

func TestAcquireAndReleaseLock(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "index.lock")
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	fc := clock.NewFakeClock(base)

	lock, err := AcquireLock(lockPath, fc, fc)
	if err != nil {
		t.Fatalf("AcquireLock failed: %v", err)
	}

	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("ReadFile lock failed: %v", err)
	}
	var info LockInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatalf("Unmarshal lock failed: %v", err)
	}
	if info.PID != os.Getpid() {
		t.Errorf("PID = %d, want %d", info.PID, os.Getpid())
	}
	if info.CreatedAtUnixNano != base.UnixNano() {
		t.Errorf("CreatedAtUnixNano = %d, want %d", info.CreatedAtUnixNano, base.UnixNano())
	}

	if err := lock.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Errorf("lock file still exists after Release: %v", err)
	}
}

func TestAcquireLockTimeout(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "index.lock")
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	fc := clock.NewFakeClock(base)

	// Hold an active lock.
	first, err := AcquireLock(lockPath, fc, fc)
	if err != nil {
		t.Fatalf("first AcquireLock failed: %v", err)
	}
	defer func() { _ = first.Release() }()

	_, err = AcquireLock(lockPath, fc, fc)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}

	var appErr *apperr.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected *apperr.AppError, got %T: %v", err, err)
	}
	if appErr.Code != apperr.CodeLockTimeout {
		t.Errorf("Code = %q, want %q", appErr.Code, apperr.CodeLockTimeout)
	}
	if appErr.ExitCode() != apperr.ExitLockTimeout {
		t.Errorf("ExitCode = %d, want %d", appErr.ExitCode(), apperr.ExitLockTimeout)
	}
	if elapsed := fc.Now().Sub(base); elapsed != LockTimeout {
		t.Errorf("fake elapsed = %v, want %v", elapsed, LockTimeout)
	}
}

func TestAcquireLockStaleBoundary(t *testing.T) {
	createdAt := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	t.Run("not reclaimed at 9.99s", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		writeLockJSON(t, lockPath, LockInfo{
			PID:               99999,
			CreatedAtUnixNano: createdAt.UnixNano(),
		})

		// Start at createdAt + 6.99s so that after 3s timeout, lock age is 9.99s (< 10s).
		fc := clock.NewFakeClock(createdAt.Add(6990 * time.Millisecond))
		_, err := AcquireLock(lockPath, fc, fc)
		if err == nil {
			t.Fatal("expected E_LOCK_TIMEOUT when lock age stays <= 9.99s")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeLockTimeout {
			t.Fatalf("expected E_LOCK_TIMEOUT, got %v", err)
		}
	})

	t.Run("reclaimed at exactly 10s", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		writeLockJSON(t, lockPath, LockInfo{
			PID:               99999,
			CreatedAtUnixNano: createdAt.UnixNano(),
		})

		fc := clock.NewFakeClock(createdAt.Add(10 * time.Second))
		lock, err := AcquireLock(lockPath, fc, fc)
		if err != nil {
			t.Fatalf("expected stale lock to be reclaimed at 10s, got: %v", err)
		}
		defer func() { _ = lock.Release() }()

		raw, err := os.ReadFile(lockPath)
		if err != nil {
			t.Fatalf("ReadFile failed: %v", err)
		}
		var info LockInfo
		if err := json.Unmarshal(raw, &info); err != nil {
			t.Fatalf("Unmarshal failed: %v", err)
		}
		if info.PID != os.Getpid() {
			t.Errorf("PID = %d, want %d", info.PID, os.Getpid())
		}
	})
}

func TestAcquireLockCorruptJSONMtimeFallback(t *testing.T) {
	mtime := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	t.Run("corrupt lock younger than 10s times out", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		if err := os.WriteFile(lockPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		if err := os.Chtimes(lockPath, mtime, mtime); err != nil {
			t.Fatalf("Chtimes failed: %v", err)
		}

		// Start at mtime + 6.99s -> max age at timeout is 9.99s (< 10s).
		fc := clock.NewFakeClock(mtime.Add(6990 * time.Millisecond))
		_, err := AcquireLock(lockPath, fc, fc)
		if err == nil {
			t.Fatal("expected E_LOCK_TIMEOUT for non-stale corrupt lock")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeLockTimeout {
			t.Fatalf("expected E_LOCK_TIMEOUT, got %v", err)
		}
	})

	t.Run("corrupt lock at 10s mtime is reclaimed", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		if err := os.WriteFile(lockPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		if err := os.Chtimes(lockPath, mtime, mtime); err != nil {
			t.Fatalf("Chtimes failed: %v", err)
		}

		fc := clock.NewFakeClock(mtime.Add(10 * time.Second))
		lock, err := AcquireLock(lockPath, fc, fc)
		if err != nil {
			t.Fatalf("expected corrupt stale lock to be reclaimed, got: %v", err)
		}
		defer func() { _ = lock.Release() }()
	})
}

func TestAcquireLockStaleRemoveFailureTimesOut(t *testing.T) {
	createdAt := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	t.Run("valid JSON stale lock with failing remove", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		writeLockJSON(t, lockPath, LockInfo{
			PID:               99999,
			CreatedAtUnixNano: createdAt.UnixNano(),
		})

		fc := clock.NewFakeClock(createdAt.Add(10 * time.Second))
		removeCalls := 0
		ops := defaultLockOps()
		ops.remove = func(string) error {
			removeCalls++
			return errors.New("permission denied")
		}

		_, err := acquireLock(lockPath, fc, fc, ops)
		if err == nil {
			t.Fatal("expected E_LOCK_TIMEOUT when stale lock cannot be removed, got nil")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *apperr.AppError, got %T: %v", err, err)
		}
		if appErr.Code != apperr.CodeLockTimeout {
			t.Errorf("Code = %q, want %q", appErr.Code, apperr.CodeLockTimeout)
		}
		if appErr.ExitCode() != apperr.ExitLockTimeout {
			t.Errorf("ExitCode = %d, want %d", appErr.ExitCode(), apperr.ExitLockTimeout)
		}
		if removeCalls == 0 {
			t.Errorf("expected remove to be attempted at least once")
		}
	})

	t.Run("corrupt JSON stale lock with failing remove", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		if err := os.WriteFile(lockPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		if err := os.Chtimes(lockPath, createdAt, createdAt); err != nil {
			t.Fatalf("Chtimes failed: %v", err)
		}

		fc := clock.NewFakeClock(createdAt.Add(10 * time.Second))
		removeCalls := 0
		ops := defaultLockOps()
		ops.remove = func(string) error {
			removeCalls++
			return errors.New("sharing violation")
		}

		_, err := acquireLock(lockPath, fc, fc, ops)
		if err == nil {
			t.Fatal("expected E_LOCK_TIMEOUT when corrupt stale lock cannot be removed, got nil")
		}
		var appErr *apperr.AppError
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeLockTimeout {
			t.Fatalf("expected E_LOCK_TIMEOUT, got %v", err)
		}
		if appErr.ExitCode() != apperr.ExitLockTimeout {
			t.Errorf("ExitCode = %d, want %d", appErr.ExitCode(), apperr.ExitLockTimeout)
		}
		if removeCalls == 0 {
			t.Errorf("expected remove to be attempted at least once")
		}
	})
}

func TestTryReclaimStaleLockAbortsWhenContentChanges(t *testing.T) {
	createdAt := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	t.Run("valid JSON replaced before deletion", func(t *testing.T) {
		staleRaw, err := json.Marshal(LockInfo{
			PID:               11111,
			CreatedAtUnixNano: createdAt.UnixNano(),
		})
		if err != nil {
			t.Fatal(err)
		}
		freshRaw, err := json.Marshal(LockInfo{
			PID:               22222,
			CreatedAtUnixNano: createdAt.Add(10 * time.Second).UnixNano(),
		})
		if err != nil {
			t.Fatal(err)
		}

		fc := clock.NewFakeClock(createdAt.Add(10 * time.Second))
		reads := 0
		removed := false
		ops := lockOps{
			readFile: func(string) ([]byte, error) {
				reads++
				if reads == 1 {
					return staleRaw, nil
				}
				return freshRaw, nil
			},
			stat: os.Stat,
			remove: func(string) error {
				removed = true
				return nil
			},
		}

		if tryReclaimStaleLock("index.lock", fc, fc, ops) {
			t.Fatal("expected tryReclaimStaleLock to return false when lock content changed")
		}
		if reads != 2 {
			t.Errorf("reads = %d, want 2", reads)
		}
		if removed {
			t.Error("expected remove not to be called when lock content changed")
		}
	})

	t.Run("corrupt JSON replaced before deletion", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "index.lock")
		if err := os.WriteFile(lockPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(lockPath, createdAt, createdAt); err != nil {
			t.Fatal(err)
		}

		fc := clock.NewFakeClock(createdAt.Add(10 * time.Second))
		reads := 0
		removed := false
		ops := lockOps{
			readFile: func(string) ([]byte, error) {
				reads++
				if reads == 1 {
					return []byte("{corrupt"), nil
				}
				return []byte(`{"pid":22222,"created_at_unix_nano":999}`), nil
			},
			stat: os.Stat,
			remove: func(string) error {
				removed = true
				return nil
			},
		}

		if tryReclaimStaleLock(lockPath, fc, fc, ops) {
			t.Fatal("expected tryReclaimStaleLock to return false when corrupt lock content changed")
		}
		if reads != 2 {
			t.Errorf("reads = %d, want 2", reads)
		}
		if removed {
			t.Error("expected remove not to be called when corrupt lock content changed")
		}
	})
}

func writeLockJSON(t *testing.T, path string, info LockInfo) {
	t.Helper()
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
}
