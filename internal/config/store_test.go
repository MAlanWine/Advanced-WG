package config

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"
)

// addNodes appends n nodes named prefix-i through the given store.
func addNodes(t testing.TB, st *Store, prefix string, n int) {
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%s-%d", prefix, i)
		if err := st.Update(func(d *Data) error {
			d.Nodes = append(d.Nodes, &Node{ID: NewID(), Name: name, Protocol: "socks", Address: "127.0.0.1", Port: 1080})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestConcurrentStores opens several independent Store objects on the same
// directory (each has its own in-memory copy, exactly like separate
// processes) and writes from all of them at once: no update may be lost.
func TestConcurrentStores(t *testing.T) {
	dir := t.TempDir()
	const writers, each = 6, 25
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		st, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func(w int, st *Store) {
			defer wg.Done()
			addNodes(t, st, "w"+strconv.Itoa(w), each)
		}(w, st)
	}
	wg.Wait()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(st.Nodes()); got != writers*each {
		t.Fatalf("lost updates: have %d nodes, want %d", got, writers*each)
	}
}

// TestHelperWriter is the child side of TestMultiProcessWrites.
func TestHelperWriter(t *testing.T) {
	dir := os.Getenv("AWG_LOCK_TEST_DIR")
	if dir == "" {
		t.Skip("helper process only")
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(os.Getenv("AWG_LOCK_TEST_N"))
	addNodes(t, st, os.Getenv("AWG_LOCK_TEST_PREFIX"), n)
}

// TestMultiProcessWrites runs real child processes that write concurrently.
func TestMultiProcessWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	const procs, each = 4, 20
	var cmds []*exec.Cmd
	for p := 0; p < procs; p++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWriter$", "-test.count=1")
		cmd.Env = append(os.Environ(), "AWG_LOCK_TEST_DIR="+dir, "AWG_LOCK_TEST_N="+strconv.Itoa(each),
			"AWG_LOCK_TEST_PREFIX=p"+strconv.Itoa(p))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	// write from this process too
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	addNodes(t, st, "parent", each)
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatalf("child failed: %v", err)
		}
	}
	if _, err := st.ReloadIfChanged(); err != nil {
		t.Fatal(err)
	}
	if got := len(st.Nodes()); got != (procs+1)*each {
		t.Fatalf("lost updates across processes: have %d, want %d", got, (procs+1)*each)
	}
}

func TestReloadIfChanged(t *testing.T) {
	dir := t.TempDir()
	a, _ := Open(dir)
	b, _ := Open(dir)
	if changed, _ := a.ReloadIfChanged(); changed {
		t.Fatal("no change expected")
	}
	addNodes(t, b, "x", 1)
	changed, err := a.ReloadIfChanged()
	if err != nil || !changed || len(a.Nodes()) != 1 {
		t.Fatalf("changed=%v err=%v nodes=%d", changed, err, len(a.Nodes()))
	}
	// a no-op update must not rewrite the file
	st, _ := os.Stat(a.statePath())
	if err := a.Update(func(d *Data) error { return nil }); err != nil {
		t.Fatal(err)
	}
	st2, _ := os.Stat(a.statePath())
	if !st.ModTime().Equal(st2.ModTime()) {
		t.Fatal("no-op update rewrote state.json")
	}
}

func TestUpdateRollback(t *testing.T) {
	st, _ := Open(t.TempDir())
	err := st.Update(func(d *Data) error {
		d.Nodes = append(d.Nodes, &Node{ID: "x"})
		return fmt.Errorf("boom")
	})
	if err == nil || len(st.Nodes()) != 0 {
		t.Fatalf("rollback failed: %v %d", err, len(st.Nodes()))
	}
}
