package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"advancedwg/internal/i18n"
	"advancedwg/internal/lockfile"
)

// Store is the persistent store.
//
// Every write runs under a cross-process file lock (<dir>/state.lock):
// lock -> re-read state.json if it changed on disk -> modify -> write a
// temporary file -> atomic rename -> unlock. Two processes writing at the same
// time therefore never lose each other's changes.
//
// All read accessors return deep copies.
type Store struct {
	mu   sync.Mutex
	dir  string
	data Data
	hash [32]byte // hash of the state.json bytes the in-memory data came from
}

// Open opens (or initializes) a data directory.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := lockfile.Acquire(s.lockPath(), true)
	if err != nil {
		return nil, err
	}
	defer l.Release()
	if _, err := s.reloadLocked(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.statePath()); errors.Is(err, os.ErrNotExist) {
		s.data = Data{Version: 1, Settings: Settings{XrayLogLevel: "warning", Language: i18n.EN}}
		if err := s.save(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) statePath() string { return filepath.Join(s.dir, "state.json") }
func (s *Store) lockPath() string  { return filepath.Join(s.dir, "state.lock") }

// Dir is the data directory.
func (s *Store) Dir() string { return s.dir }

// reloadLocked re-reads state.json if its content differs from what is in
// memory. Callers hold s.mu and the file lock (shared or exclusive).
func (s *Store) reloadLocked() (bool, error) {
	b, err := os.ReadFile(s.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	h := sha256.Sum256(b)
	if h == s.hash {
		return false, nil
	}
	var d Data
	if err := json.Unmarshal(b, &d); err != nil {
		return false, fmt.Errorf(i18n.T("cannot parse %s: %w", "解析 %s 失败: %w"), s.statePath(), err)
	}
	s.data, s.hash = d, h
	return true, nil
}

// ReloadIfChanged re-reads state.json if another process modified it. It
// reports whether the in-memory data changed.
func (s *Store) ReloadIfChanged() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := lockfile.Acquire(s.lockPath(), false)
	if err != nil {
		return false, err
	}
	defer l.Release()
	return s.reloadLocked()
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(&s.data, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := s.statePath() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := renameRetry(tmp, s.statePath()); err != nil {
		return err
	}
	s.hash = sha256.Sum256(b)
	return nil
}

// renameRetry retries briefly on Windows, where a rename over a file that some
// other program (an editor, antivirus) has open can fail transiently.
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = os.Rename(from, to); err == nil || runtime.GOOS != "windows" {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

// Update mutates the data under the file lock and saves it. The latest
// on-disk state is loaded first. If fn fails nothing is saved and the
// in-memory changes are rolled back.
func (s *Store) Update(fn func(d *Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := lockfile.Acquire(s.lockPath(), true)
	if err != nil {
		return err
	}
	defer l.Release()
	if _, err := s.reloadLocked(); err != nil {
		return err
	}
	before, _ := json.Marshal(&s.data)
	backup := clone(&s.data)
	if err := fn(&s.data); err != nil {
		s.data = *backup
		return err
	}
	after, _ := json.Marshal(&s.data)
	if bytes.Equal(before, after) {
		return nil // nothing changed: do not touch the file
	}
	if err := s.save(); err != nil {
		s.data = *backup
		return err
	}
	return nil
}

// Snapshot returns a deep copy of all data.
func (s *Store) Snapshot() *Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(&s.data)
}

// Instances returns copies of all instances.
func (s *Store) Instances() []*Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Instance, 0, len(s.data.Instances))
	for _, in := range s.data.Instances {
		out = append(out, clone(in))
	}
	return out
}

// Instance returns a copy of one instance.
func (s *Store) Instance(id string) (*Instance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.data.Instance(id)
	if in == nil {
		return nil, false
	}
	return clone(in), true
}

// Nodes returns copies of all nodes.
func (s *Store) Nodes() []*Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Node, 0, len(s.data.Nodes))
	for _, n := range s.data.Nodes {
		out = append(out, clone(n))
	}
	return out
}

// Node returns a copy of one node.
func (s *Store) Node(id string) (*Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.data.Node(id)
	if n == nil {
		return nil, false
	}
	return clone(n), true
}

// Inbounds returns copies of all server inbound library entries.
func (s *Store) Inbounds() []*InboundProfile {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*InboundProfile, 0, len(s.data.Inbounds))
	for _, p := range s.data.Inbounds {
		out = append(out, clone(p))
	}
	return out
}

// Inbound returns a copy of one server inbound library entry.
func (s *Store) Inbound(id string) (*InboundProfile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.data.Inbound(id)
	if p == nil {
		return nil, false
	}
	return clone(p), true
}

// Settings returns the global settings.
func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Settings
}

// Clone deep-copies a value through JSON.
func Clone[T any](v *T) *T { return clone(v) }

func clone[T any](v *T) *T {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	out := new(T)
	_ = json.Unmarshal(b, out)
	return out
}
