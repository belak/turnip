// Package lock holds the single-writer lock: an exclusive flock on
// turnip.lock next to the database. The kernel releases it when the process
// exits, so a crash cannot leave it stale.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// FileName is the lock file's name, next to the database.
const FileName = "turnip.lock"

// HeldError reports that another process holds the lock.
type HeldError struct {
	// PID is the holder's process ID, or 0 if it could not be read.
	PID int
}

func (e *HeldError) Error() string {
	if e.PID == 0 {
		return "another turnip is writing (pid unknown)"
	}
	return fmt.Sprintf("another turnip is writing (pid %d)", e.PID)
}

// Lock is a held writer lock.
type Lock struct {
	f *os.File
}

// Path returns the lock file path for a database path.
func Path(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), FileName)
}

// Acquire takes the lock at path without waiting and records this
// process's PID in it. It returns a *HeldError if another process has it.
func Acquire(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, &HeldError{PID: readPID(path)}
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return nil, fmt.Errorf("write lock: %w", err)
	}
	if _, err := f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0); err != nil {
		f.Close()
		return nil, fmt.Errorf("write lock: %w", err)
	}
	return &Lock{f: f}, nil
}

// Release drops the lock. The PID is left in the file; it means nothing
// once the lock is free.
func (l *Lock) Release() error {
	return l.f.Close()
}

// Holder reports the PID holding the lock at path, or 0 when it is free.
// It briefly takes the lock to find out, without creating or writing the
// file.
func Holder(path string) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("open lock: %w", err)
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return readPID(path), nil
	}
	if err != nil {
		return 0, fmt.Errorf("lock %s: %w", path, err)
	}
	return 0, nil
}

func readPID(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return pid
}
