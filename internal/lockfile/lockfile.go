// Package lockfile provides advisory cross-process file locks:
// flock(2) on Linux/macOS and LockFileEx on Windows.
//
// The lock is held on a dedicated lock file (never on the data file itself, so
// the data file can still be replaced atomically by rename).
package lockfile

import (
	"errors"
	"os"
	"path/filepath"
)

// ErrLocked is returned by TryAcquire when another process holds the lock.
var ErrLocked = errors.New("lock is held by another process")

// Lock is a held file lock.
type Lock struct {
	f *os.File
}

func open(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

// Acquire blocks until the lock is held. exclusive=false takes a shared lock.
func Acquire(path string, exclusive bool) (*Lock, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	if err := lock(f, exclusive, true); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

// TryAcquire takes an exclusive lock without blocking; it returns ErrLocked
// if another process holds it.
func TryAcquire(path string) (*Lock, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	if err := lock(f, true, false); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Release releases the lock.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = unlock(l.f)
	_ = l.f.Close()
	l.f = nil
}
