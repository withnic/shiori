package osfs

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"time"

	"shiori/internal/shared/apperr"
	"shiori/internal/shared/clock"
)

const (
	// LockTimeout is the maximum duration AcquireLock waits for an existing lock.
	LockTimeout = 3 * time.Second
	// LockPollInterval is the polling interval while waiting for a lock.
	LockPollInterval = 50 * time.Millisecond
	// LockStaleThreshold is the age after which a lock file is considered stale.
	LockStaleThreshold = 10 * time.Second
)

// LockInfo is the JSON payload stored in .shiori/index.lock.
type LockInfo struct {
	PID               int   `json:"pid"`
	CreatedAtUnixNano int64 `json:"created_at_unix_nano"`
}

// FileLock represents an acquired exclusive lock file.
type FileLock struct {
	path     string
	sleeper  clock.Sleeper
	removeFn func(string) error
}

type lockOps struct {
	readFile func(string) ([]byte, error)
	stat     func(string) (os.FileInfo, error)
	remove   func(string) error
}

func defaultLockOps() lockOps {
	return lockOps{
		readFile: os.ReadFile,
		stat:     os.Stat,
		remove:   os.Remove,
	}
}

// AcquireLock creates an exclusive lock file at path using O_CREATE|O_EXCL.
// It polls every 50ms up to 3s (E_LOCK_TIMEOUT) and reclaims locks older than 10s.
func AcquireLock(path string, clk clock.Clock, sleeper clock.Sleeper) (*FileLock, error) {
	return acquireLock(path, clk, sleeper, defaultLockOps())
}

func acquireLock(path string, clk clock.Clock, sleeper clock.Sleeper, ops lockOps) (*FileLock, error) {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if sleeper == nil {
		sleeper = clock.RealSleeper{}
	}
	if ops.readFile == nil {
		ops.readFile = os.ReadFile
	}
	if ops.stat == nil {
		ops.stat = os.Stat
	}
	if ops.remove == nil {
		ops.remove = os.Remove
	}

	start := clk.Now()
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			payload := LockInfo{
				PID:               os.Getpid(),
				CreatedAtUnixNano: clk.Now().UnixNano(),
			}
			data, marshalErr := json.Marshal(payload)
			if marshalErr != nil {
				_ = f.Close()
				_ = ops.remove(path)
				return nil, apperr.IOFailure("marshal lock info", marshalErr)
			}
			if _, writeErr := f.Write(data); writeErr != nil {
				_ = f.Close()
				_ = ops.remove(path)
				return nil, apperr.IOFailure("write lock file "+path, writeErr)
			}
			if closeErr := f.Close(); closeErr != nil {
				_ = ops.remove(path)
				return nil, apperr.IOFailure("close lock file "+path, closeErr)
			}
			return &FileLock{
				path:     path,
				sleeper:  sleeper,
				removeFn: ops.remove,
			}, nil
		}

		if !errors.Is(err, os.ErrExist) {
			return nil, apperr.IOFailure("create lock file "+path, err)
		}

		if tryReclaimStaleLock(path, clk, sleeper, ops) {
			if clk.Now().Sub(start) >= LockTimeout {
				return nil, apperr.LockTimeout("timed out waiting for lock " + path)
			}
			continue
		}

		if clk.Now().Sub(start) >= LockTimeout {
			return nil, apperr.LockTimeout("timed out waiting for lock " + path)
		}
		sleeper.Sleep(LockPollInterval)
	}
}

// Release removes the lock file, retrying transient errors (e.g. Windows sharing violations).
func (l *FileLock) Release() error {
	if l == nil || l.path == "" {
		return nil
	}
	if err := removeWithRetry(l.path, l.sleeper, l.removeFn); err != nil {
		return apperr.IOFailure("release lock "+l.path, err)
	}
	return nil
}

// tryReclaimStaleLock checks whether the lock file at path is stale and removes
// it only if a re-read immediately prior to deletion confirms the file has not
// been replaced by another process. It returns true only when the stale lock
// was removed (or had already vanished), so that persistent deletion failures
// fall through to normal timeout handling.
func tryReclaimStaleLock(path string, clk clock.Clock, sleeper clock.Sleeper, ops lockOps) bool {
	raw, err := ops.readFile(path)
	if err != nil {
		// If the lock disappeared while we tried to read it, retry O_EXCL right away.
		return os.IsNotExist(err)
	}

	var info LockInfo
	if jsonErr := json.Unmarshal(raw, &info); jsonErr == nil && info.CreatedAtUnixNano > 0 {
		createdAt := time.Unix(0, info.CreatedAtUnixNano)
		if clk.Now().Sub(createdAt) < LockStaleThreshold {
			return false
		}
		// Re-read immediately before deleting to avoid removing a newer lock.
		raw2, err2 := ops.readFile(path)
		if err2 != nil {
			return os.IsNotExist(err2)
		}
		var info2 LockInfo
		if json.Unmarshal(raw2, &info2) != nil {
			return false
		}
		if info2.PID != info.PID || info2.CreatedAtUnixNano != info.CreatedAtUnixNano {
			return false
		}
		return removeWithRetry(path, sleeper, ops.remove) == nil
	}

	// Corrupt or unparseable JSON: fall back to file mtime.
	fi, statErr := ops.stat(path)
	if statErr != nil {
		return os.IsNotExist(statErr)
	}
	if clk.Now().Sub(fi.ModTime()) < LockStaleThreshold {
		return false
	}

	// Re-read and re-stat immediately before deleting.
	raw2, err2 := ops.readFile(path)
	if err2 != nil {
		return os.IsNotExist(err2)
	}
	fi2, statErr2 := ops.stat(path)
	if statErr2 != nil {
		return os.IsNotExist(statErr2)
	}
	if !bytes.Equal(raw, raw2) || !fi2.ModTime().Equal(fi.ModTime()) {
		return false
	}
	return removeWithRetry(path, sleeper, ops.remove) == nil
}
