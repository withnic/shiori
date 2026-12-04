package osfs

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

const (
	retryMaxAttempts = 10
	retryInterval    = 10 * time.Millisecond
)

// NormalizeLF converts CRLF ("\r\n") line endings to LF ("\n").
func NormalizeLF(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

// NormalizeLFString converts CRLF ("\r\n") line endings to LF ("\n").
func NormalizeLFString(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// CountLines returns the total number of lines after CRLF->LF normalization.
// Empty input (0 bytes) returns 0. A trailing newline does not add an extra line.
func CountLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	norm := NormalizeLF(data)
	if len(norm) == 0 {
		return 0
	}
	n := bytes.Count(norm, []byte{'\n'})
	if norm[len(norm)-1] != '\n' {
		n++
	}
	return n
}

// WriteFileAtomic writes data to a temporary file in the same directory as path,
// syncs and closes it, and atomically replaces path via os.Rename.
// Rename failures (e.g. Windows sharing violations) are retried up to 10 times
// with a 10ms interval via sleeper. On final failure, the temporary file is
// removed and E_IO_FAILURE is returned.
func WriteFileAtomic(path string, data []byte, sleeper clock.Sleeper) error {
	return writeFileAtomicWithMode(path, data, 0, sleeper, os.Rename)
}

// WriteFileAtomicWithMode behaves like WriteFileAtomic and applies perm to the
// temporary file before renaming it into place so the target atomically receives
// the requested permissions without a non-executable window.
func WriteFileAtomicWithMode(path string, data []byte, perm fs.FileMode, sleeper clock.Sleeper) error {
	return writeFileAtomicWithMode(path, data, perm, sleeper, os.Rename)
}

func writeFileAtomic(path string, data []byte, sleeper clock.Sleeper, renameFn func(oldpath, newpath string) error) error {
	return writeFileAtomicWithMode(path, data, 0, sleeper, renameFn)
}

func writeFileAtomicWithMode(path string, data []byte, perm fs.FileMode, sleeper clock.Sleeper, renameFn func(oldpath, newpath string) error) error {
	if sleeper == nil {
		sleeper = clock.RealSleeper{}
	}
	if renameFn == nil {
		renameFn = os.Rename
	}

	dir := filepath.Dir(path)
	base := filepath.Base(path)
	f, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return apperr.IOFailure("create temp file for "+path, err)
	}
	tmpPath := f.Name()

	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return apperr.IOFailure("write temp file for "+path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return apperr.IOFailure("sync temp file for "+path, err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return apperr.IOFailure("close temp file for "+path, err)
	}
	if perm != 0 {
		if err := os.Chmod(tmpPath, perm); err != nil {
			cleanup()
			return apperr.IOFailure("chmod temp file for "+path, err)
		}
	}

	var lastErr error
	for attempt := 0; attempt < retryMaxAttempts; attempt++ {
		if err := renameFn(tmpPath, path); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if attempt < retryMaxAttempts-1 {
			sleeper.Sleep(retryInterval)
		}
	}

	cleanup()
	return apperr.IOFailure("atomic rename "+path, lastErr)
}

func removeWithRetry(path string, sleeper clock.Sleeper, removeFn func(string) error) error {
	if sleeper == nil {
		sleeper = clock.RealSleeper{}
	}
	if removeFn == nil {
		removeFn = os.Remove
	}

	var lastErr error
	for attempt := 0; attempt < retryMaxAttempts; attempt++ {
		err := removeFn(path)
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		lastErr = err
		if attempt < retryMaxAttempts-1 {
			sleeper.Sleep(retryInterval)
		}
	}
	return lastErr
}
