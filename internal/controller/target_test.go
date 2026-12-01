package controller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func initTarget(ctx context.Context, t *testing.T, c *Controller) {
	t.Helper()
	if err := c.Init(ctx); err != nil {
		t.Fatal(err)
	}
}

func snapshot(t *testing.T, c *Controller) TargetSnapshot {
	t.Helper()
	s, err := c.TargetSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTargetEpochAndGeneration(t *testing.T) {
	ctx := context.Background()
	c, repo, _, _ := newController(t)
	initTarget(ctx, t, c)
	if _, err := c.TargetSnapshot(); !errors.Is(err, ErrTargetState) {
		t.Fatalf("before the first sync: %v", err)
	}
	c.Sync(ctx)
	s1 := snapshot(t, c)
	if len(s1.Epoch) != 32 || s1.Generation != 1 || s1.Commit != c1 || s1.Pinned || s1.Node != "hv-01" {
		t.Fatalf("%+v", s1)
	}
	c.Sync(ctx) // unchanged head: unchanged generation
	if s := snapshot(t, c); !s.Same(s1) {
		t.Fatalf("unchanged head moved the target: %+v", s)
	}
	repo.head = c2
	c.Sync(ctx)
	s2 := snapshot(t, c)
	if s2.Generation != 2 || s2.Commit != c2 || s2.Epoch != s1.Epoch {
		t.Fatalf("head moved: %+v", s2)
	}
	if _, err := c.Pin(ctx, c1[:7], 0); err != nil {
		t.Fatal(err)
	}
	s3 := snapshot(t, c)
	if s3.Generation != 3 || s3.Commit != c1 || !s3.Pinned {
		t.Fatalf("pinned: %+v", s3)
	}
	if _, err := c.Unpin(ctx, 0); err != nil {
		t.Fatal(err)
	}
	s4 := snapshot(t, c)
	if s4.Generation != 4 || s4.Commit != c2 || s4.Pinned {
		t.Fatalf("unpinned: %+v", s4)
	}
	// Persisted: a restart keeps the epoch and generation; the target is
	// known again only after a synchronization, which doesn't move it.
	c2c, _, _, _ := newController(t)
	c2c.Store, c2c.Repo = c.Store, repo
	initTarget(ctx, t, c2c)
	if _, err := c2c.TargetSnapshot(); !errors.Is(err, ErrTargetState) {
		t.Fatalf("after restart, before sync: %v", err)
	}
	c2c.Sync(ctx)
	if s := snapshot(t, c2c); !s.Same(s4) {
		t.Fatalf("restart changed the target: %+v vs %+v", s, s4)
	}
}

func TestTargetStateFailsClosed(t *testing.T) {
	ctx := context.Background()
	write := func(t *testing.T, dir string, st map[string]any) {
		t.Helper()
		b, _ := json.Marshal(st)
		if err := os.WriteFile(filepath.Join(dir, "state.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("state.json missing while build records exist (D4): refused, no epoch minted", func(t *testing.T) {
		c, _, _, _ := newController(t)
		_ = os.MkdirAll(filepath.Join(c.Store.Dir, "builds", "hb-20261201T000000Z-abcdef"), 0o700)
		initTarget(ctx, t, c)
		c.Sync(ctx)
		if _, err := c.TargetSnapshot(); !errors.Is(err, ErrTargetState) {
			t.Fatal(err)
		}
		if st, _ := c.Store.LoadState(); st.TargetEpoch != "" {
			t.Fatal("epoch minted under D4")
		}
		if c.Status().Head != c1 {
			t.Error("workload synchronization affected")
		}
	})
	t.Run("lost state without builds: a new epoch, never the old one", func(t *testing.T) {
		c, _, _, _ := newController(t)
		initTarget(ctx, t, c)
		c.Sync(ctx)
		old := snapshot(t, c)
		_ = os.Remove(filepath.Join(c.Store.Dir, "state.json"))
		c2, _, _, _ := newController(t)
		c2.Store = c.Store
		initTarget(ctx, t, c2)
		c2.Sync(ctx)
		if s := snapshot(t, c2); s.Epoch == old.Epoch || s.Same(old) {
			t.Fatalf("epoch reused: %+v", s)
		}
	})
	for name, st := range map[string]map[string]any{
		"malformed epoch":                       {"targetEpoch": "x"},
		"target without generation":             {"targetEpoch": "0123456789abcdef0123456789abcdef", "target": map[string]any{"commit": c1}},
		"pinned target not the pinned commit":   {"targetEpoch": "0123456789abcdef0123456789abcdef", "targetGeneration": 2, "pinned": c1, "target": map[string]any{"commit": c2, "pinned": true}},
		"pinned commit with an unpinned target": {"targetEpoch": "0123456789abcdef0123456789abcdef", "targetGeneration": 2, "pinned": c1, "target": map[string]any{"commit": c1}},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, _, _ := newController(t)
			write(t, c.Store.Dir, st)
			initTarget(ctx, t, c)
			c.Sync(ctx)
			if _, err := c.TargetSnapshot(); !errors.Is(err, ErrTargetState) {
				t.Fatal(err)
			}
		})
	}
	t.Run("the generation can't be persisted: the head is not published", func(t *testing.T) {
		c, repo, _, _ := newController(t)
		initTarget(ctx, t, c)
		c.Sync(ctx)
		before := snapshot(t, c)
		if err := os.Chmod(c.Store.Dir, 0o500); err != nil { //nolint:gosec // a read-only test directory
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(c.Store.Dir, 0o700) }) //nolint:gosec // restored for cleanup
		repo.head = c2
		c.Sync(ctx)
		if s := snapshot(t, c); !s.Same(before) || c.Status().Head != c1 {
			t.Fatalf("published without persistence: %+v head %s", s, c.Status().Head)
		}
	})
}

func TestFinalCheck(t *testing.T) {
	ctx := context.Background()
	c, repo, _, _ := newController(t)
	initTarget(ctx, t, c)
	c.Sync(ctx)
	want := snapshot(t, c)
	ran := false
	if err := c.FinalCheck(ctx, want, func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("%v %v", err, ran)
	}
	for name, change := range map[string]func(){
		"head moved": func() { repo.head = c2; c.Sync(ctx) },
		"pinned":     func() { _, _ = c.Pin(ctx, c1[:7], 0) },
	} {
		t.Run(name, func(t *testing.T) {
			c, repo, _, _ = newController(t)
			initTarget(ctx, t, c)
			c.Sync(ctx)
			want := snapshot(t, c)
			change()
			ran := false
			if err := c.FinalCheck(ctx, want, func() error { ran = true; return nil }); !errors.Is(err, ErrStale) || ran {
				t.Fatalf("%v ran=%v", err, ran)
			}
		})
	}
	t.Run("epoch differs (state recreated)", func(t *testing.T) {
		c, _, _, _ := newController(t)
		initTarget(ctx, t, c)
		c.Sync(ctx)
		want := snapshot(t, c)
		want.Epoch = "0123456789abcdef0123456789abcdef"
		if err := c.FinalCheck(ctx, want, func() error { return nil }); !errors.Is(err, ErrStale) {
			t.Fatal(err)
		}
	})
	t.Run("last applied changed: re-verified", func(t *testing.T) {
		c, repo, _, _ := newController(t)
		initTarget(ctx, t, c)
		repo.head = c2
		c.Sync(ctx)
		want := snapshot(t, c)
		c.mu.Lock()
		c.state.LastApplied = c1
		c.mu.Unlock()
		if err := c.FinalCheck(ctx, want, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		c.state.LastApplied = c3 // the target c2 is behind it: rewound
		c.mu.Unlock()
		if err := c.FinalCheck(ctx, want, func() error { return nil }); !errors.Is(err, ErrStale) {
			t.Fatal(err)
		}
	})
}

// TestFinalCheckRace: concurrent target changes never interleave with a
// final check's fn (race detector; fn sees the generation it was checked
// against).
func TestFinalCheckRace(t *testing.T) {
	ctx := context.Background()
	c, repo, _, _ := newController(t)
	initTarget(ctx, t, c)
	c.Sync(ctx)
	var wg sync.WaitGroup
	var repoMu sync.Mutex
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		heads := []string{c1, c2, c3}
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			repoMu.Lock()
			repo.head = heads[i%3]
			repoMu.Unlock()
			c.Sync(ctx)
		}
	}()
	okN, staleN := 0, 0
	for range 200 {
		want, err := c.TargetSnapshot()
		if err != nil {
			continue
		}
		err = c.FinalCheck(ctx, want, func() error {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.state.TargetGeneration != want.Generation || c.state.Target.Commit != want.Commit {
				t.Errorf("target changed inside the final check")
			}
			return nil
		})
		switch {
		case err == nil:
			okN++
		case errors.Is(err, ErrStale):
			staleN++
		default:
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if okN == 0 {
		t.Error("no final check succeeded")
	}
	t.Logf("ok %d stale %d", okN, staleN)
}
