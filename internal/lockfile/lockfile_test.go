package lockfile

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestTryAcquire(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	l, err := TryAcquire(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryAcquire(p); !errors.Is(err, ErrLocked) {
		t.Fatalf("second TryAcquire: got %v, want ErrLocked", err)
	}
	l.Release()
	l2, err := TryAcquire(p)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	l2.Release()
}
