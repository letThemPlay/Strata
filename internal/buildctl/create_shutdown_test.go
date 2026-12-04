package buildctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// Increment 22: a build's creation is linearised with the controller's
// shutdown (accept, the same point as a resolve's). Every request is
// either refused with nothing written, or accepted and registered so that
// Shutdown waits for its workflow, which stops at its next stage boundary.

// createEnv: a manager whose controller context can be ended (stop).
func createEnv(t *testing.T) (*env, context.CancelFunc) {
	t.Helper()
	e := newEnv(t)
	base, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	e.m = e.manager()
	if err := e.m.Recover(base); err != nil {
		t.Fatal(err)
	}
	return e, stop
}

// effects are the side effects a request can have: build directories,
// open journals, Nix root registrations and dry-runs, realizations.
type effects struct{ dirs, journals, registers, dryRuns, realized int }

func effectsOf(t *testing.T, e *env) effects {
	t.Helper()
	ents, err := os.ReadDir(e.m.buildsDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	e.nix.mu.Lock()
	reg, dry := e.nix.registers, e.nix.dryRuns
	e.nix.mu.Unlock()
	e.exec.mu.Lock()
	rz := e.exec.realized
	e.exec.mu.Unlock()
	e.m.mu.Lock()
	js := len(e.m.journals)
	e.m.mu.Unlock()
	return effects{len(ents), js, reg, dry, rz}
}

// shutdownNow runs Shutdown and fails the test if it doesn't return.
func shutdownNow(t *testing.T, m *Manager) {
	t.Helper()
	done := make(chan struct{})
	go func() { m.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown didn't return")
	}
}

func admission(t *testing.T, m *Manager) string {
	t.Helper()
	a, err := m.Admission()
	if err != nil {
		t.Fatal(err)
	}
	return a.State
}

// interruptedBeforeBuild checks the restart's settlement of a build
// stopped before the start gate: FAILED interrupted-before-build, its
// roots released only after TERMINAL, settled, admission open.
func interruptedBeforeBuild(t *testing.T, e *env, id string) {
	t.Helper()
	restart(t, e)
	r, err := e.m.Show(id)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != hostbuild.StateFailed || r.Outcome != "interrupted-before-build" || !r.Settled || r.RootRelease != RootReleaseComplete {
		t.Fatalf("after restart: %+v", r.Summary)
	}
	j, _ := e.m.journal(id)
	ts := types(j)
	term := slices.Index(ts, "TERMINAL")
	for i, typ := range ts {
		if (typ == "ROOTS_RELEASE_INTENT" || typ == "ROOTS_RELEASED") && i < term {
			t.Fatalf("a release before TERMINAL: %v", ts)
		}
	}
	if slices.Contains(ts, "GATE") {
		t.Fatalf("the start gate was reached: %v", ts)
	}
	if got := admission(t, e.m); got != hostbuild.AdmissionOpen {
		t.Fatalf("admission %s", got)
	}
}

// TestCreateShutdownWins (Case A): the shutdown's transition (or the end
// of the controller's context) comes first: the request is refused
// unavailable, nothing is registered, written or run.
func TestCreateShutdownWins(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cancel, transition bool
	}{
		{"transition only", false, true},
		{"context ended and transition", true, true},
		{"context ended, transition not yet", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, stop := createEnv(t)
			registered := false
			e.m.inAccept = func() { registered = true }
			if tc.cancel {
				stop()
			}
			if tc.transition {
				closed := make(chan struct{})
				var once sync.Once
				e.m.afterClose = func() { once.Do(func() { close(closed) }) }
				go e.m.Shutdown()
				<-closed
			}
			before := effectsOf(t, e)
			var r *Refusal
			if _, err := e.m.Create(context.Background(), 1000, nil); !errors.As(err, &r) || r.Code != CodeUnavailable {
				t.Fatalf("%v", err)
			}
			if after := effectsOf(t, e); registered || after != before {
				t.Fatalf("registered=%v effects %+v → %+v", registered, before, after)
			}
			shutdownNow(t, e.m) // nothing registered: returns at once
			if got := admission(t, e.m); got != hostbuild.AdmissionOpen {
				t.Fatalf("admission %s", got)
			}
		})
	}
}

// TestCreateAcceptanceWins (Case B): the build is accepted and registered;
// the shutdown's transition follows before its journal even exists. The
// build is still created (accepted), Shutdown waits for its workflow, which
// stops before VALIDATING; nothing ran; recovery settles it.
func TestCreateAcceptanceWins(t *testing.T) {
	e, stop := createEnv(t)
	closed := make(chan struct{})
	e.m.afterClose = func() { close(closed) }
	shut := make(chan struct{})
	e.m.afterAccept = func() {
		stop()
		go func() { e.m.Shutdown(); close(shut) }()
		<-closed // the transition happened after the registration
	}
	reached, hold := make(chan struct{}), make(chan struct{})
	e.m.hook = func(p string) {
		if p == "run-start" {
			close(reached)
			<-hold
		}
	}
	before := effectsOf(t, e)
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil || s.State != hostbuild.StatePending {
		t.Fatalf("accepted before the transition, but %v %+v", err, s)
	}
	<-reached
	select {
	case <-shut:
		t.Fatal("Shutdown returned while an accepted build was unfinished (untracked)")
	default:
	}
	close(hold)
	select {
	case <-shut:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown didn't return")
	}
	j, err := e.m.journal(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ts := types(j); !slices.Equal(ts, []string{"ADMITTED"}) {
		t.Fatalf("journal at shutdown: %v", ts)
	}
	after := effectsOf(t, e)
	if after.registers != before.registers || after.dryRuns != before.dryRuns || after.realized != before.realized {
		t.Fatalf("work after the shutdown: %+v → %+v", before, after)
	}
	if l := e.m.liveOf(s.ID); l.active != 0 {
		t.Fatalf("still running at shutdown: %+v", l)
	}
	// In progress until recovery: shutdown reopens nothing.
	if got := admission(t, e.m); got != hostbuild.AdmissionBusy {
		t.Fatalf("admission %s", got)
	}
	interruptedBeforeBuild(t, e, s.ID)
}

// TestCreateShutdownAtStages (Case C, before the start gate): a shutdown
// during each stage stops the accepted build at its next boundary:
// nothing more is written, no realization starts, no root is released;
// startup recovery ends it FAILED interrupted-before-build.
func TestCreateShutdownAtStages(t *testing.T) {
	for _, tc := range []struct {
		name, point string
		noop        bool
	}{
		{"validating (target re-read)", "src:target", false},
		{"planning", "nix:plan", false},
		{"protected-input registration", "nix:register", false},
		{"dry-run", "nix:dryrun", false},
		{"final check", "src:final", false},
		{"after the final check, before the start gate", "at:after-final-check", false},
		{"no-op, after the final check, before the commit", "at:after-final-check", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, stop := createEnv(t)
			if tc.noop {
				e.nix.setValid(topOut, true)
			}
			skip := 0
			if tc.point == "src:target" {
				skip = 1 // the request's own read, before acceptance
			}
			var once sync.Once
			hook := func() {
				if skip > 0 {
					skip--
					return
				}
				once.Do(stop)
			}
			switch tc.point[:4] {
			case "src:":
				e.src.hooks[tc.point[4:]] = hook
			case "nix:":
				e.nix.hooks[tc.point[4:]] = hook
			default:
				e.m.hook = func(p string) {
					if p == tc.point[3:] {
						hook()
					}
				}
			}
			s, err := e.m.Create(context.Background(), 1000, nil)
			if err != nil {
				t.Fatal(err)
			}
			shutdownNow(t, e.m)
			j, _ := e.m.journal(s.ID)
			ts := types(j)
			if slices.Contains(ts, "TERMINAL") || slices.Contains(ts, "NOOP") || slices.Contains(ts, "ROOTS_RELEASE_INTENT") || slices.Contains(ts, "GATE") {
				t.Fatalf("written after the shutdown: %v", ts)
			}
			if e.exec.realized != 0 {
				t.Fatal("realization started after the shutdown")
			}
			if got := admission(t, e.m); got != hostbuild.AdmissionBusy {
				t.Fatalf("admission %s", got)
			}
			interruptedBeforeBuild(t, e, s.ID)
		})
	}
}

// TestCreateShutdownAfterGate (Case C, after the start gate): buildctl
// adds nothing; realization's classification stays authoritative.
func TestCreateShutdownAfterGate(t *testing.T) {
	t.Run("classified UNCERTAIN: every root kept", func(t *testing.T) {
		e, stop := createEnv(t)
		e.exec.state = hostbuild.StateUncertain
		e.exec.afterGate = func(context.Context) error { stop(); return nil }
		s, err := e.m.Create(context.Background(), 1000, nil)
		if err != nil {
			t.Fatal(err)
		}
		shutdownNow(t, e.m)
		check := func(when string) {
			r, err := e.m.Show(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			j, _ := e.m.journal(s.ID)
			ts := types(j)
			if r.State != hostbuild.StateUncertain || count(ts, "TERMINAL") != 1 || slices.Contains(ts, "ROOTS_RELEASE_INTENT") || r.RootRelease != RootReleaseWithheld {
				t.Fatalf("%s: %+v %v", when, r.Summary, ts)
			}
			if got := admission(t, e.m); got != hostbuild.AdmissionBlocked {
				t.Fatalf("%s: admission %s", when, got)
			}
		}
		check("at shutdown")
		restart(t, e)
		check("after restart")
	})
	t.Run("killed before classification: nothing inferred", func(t *testing.T) {
		e, stop := createEnv(t)
		e.exec.afterGate = func(ctx context.Context) error {
			stop()
			return fmt.Errorf("the build client was killed (shutdown): %w", context.Cause(ctx))
		}
		s, err := e.m.Create(context.Background(), 1000, nil)
		if err != nil {
			t.Fatal(err)
		}
		shutdownNow(t, e.m)
		j, _ := e.m.journal(s.ID)
		want := func(when string) {
			ts := types(j)
			if slices.Contains(ts, "TERMINAL") || slices.Contains(ts, "ROOTS_RELEASE_INTENT") || ts[len(ts)-1] != "GATE_RELEASED" {
				t.Fatalf("%s: %v", when, ts)
			}
			if got := admission(t, e.m); got != hostbuild.AdmissionBusy {
				t.Fatalf("%s: admission %s", when, got)
			}
		}
		want("at shutdown")
		// Startup recovery doesn't classify from the process's absence:
		// GATE without CLIENT_EXIT stays for classification (Path B).
		restart(t, e)
		j, _ = e.m.journal(s.ID)
		want("after restart")
	})
}

// TestCreateClientDisconnect: before acceptance, nothing; after it, the
// build runs to its outcome in the controller's context.
func TestCreateClientDisconnect(t *testing.T) {
	t.Run("before acceptance", func(t *testing.T) {
		e, _ := createEnv(t)
		req, cancel := context.WithCancel(context.Background())
		cancel()
		before := effectsOf(t, e)
		if _, err := e.m.Create(req, 1000, nil); !errors.Is(err, ErrNotAccepted) {
			t.Fatalf("%v", err)
		}
		if after := effectsOf(t, e); after != before {
			t.Fatalf("%+v → %+v", before, after)
		}
		shutdownNow(t, e.m)
	})
	t.Run("after acceptance", func(t *testing.T) {
		e, _ := createEnv(t)
		req, cancel := context.WithCancel(context.Background())
		e.m.afterAccept = cancel
		s, err := e.m.Create(req, 1000, nil)
		if err != nil || s.State != hostbuild.StatePending {
			t.Fatalf("%v %+v", err, s)
		}
		e.m.Wait()
		r, err := e.m.Show(s.ID)
		if err != nil || r.State != hostbuild.StateSucceeded || !r.Settled {
			t.Fatalf("%v %+v", err, r.Summary)
		}
	})
}

// TestCreateStaleBeforeAcceptance: the target checks stay before the
// boundary: a stale expect is refused with nothing registered or written.
// (A target moving after acceptance: TestTargetChanges, at every point.)
func TestCreateStaleBeforeAcceptance(t *testing.T) {
	e, _ := createEnv(t)
	registered := false
	e.m.inAccept = func() { registered = true }
	before := effectsOf(t, e)
	var r *Refusal
	if _, err := e.m.Create(context.Background(), 1000, &Expect{Commit: commit2}); !errors.As(err, &r) || r.Code != hostbuild.RefusedStale {
		t.Fatalf("%v", err)
	}
	if after := effectsOf(t, e); registered || after != before {
		t.Fatalf("registered=%v %+v → %+v", registered, before, after)
	}
}

// TestCreateAcceptanceShutdownRace (bounded stress, with -race): several
// creations race one shutdown, many times. Each is either refused
// (unavailable; or busy/D10, another build accepted first) with nothing
// written, or accepted: its journal exists and its workflow has ended when
// Shutdown returns. No other build directory exists. Cases A and B force
// each order; this checks the mix.
func TestCreateAcceptanceShutdownRace(t *testing.T) {
	refused, busy, accepted := 0, 0, 0
	defer func() {
		t.Logf("refused unavailable %d, refused busy (D10) %d, accepted (then tracked) %d", refused, busy, accepted)
		if accepted == 0 || refused == 0 {
			t.Errorf("one order never happened: the race wasn't exercised")
		}
	}()
	for i := range 50 {
		e, stop := createEnv(t)
		const n = 3
		start := make(chan struct{})
		type res struct {
			s   Summary
			err error
		}
		out := make(chan res, n)
		for range n {
			go func() { <-start; s, err := e.m.Create(context.Background(), 1000, nil); out <- res{s, err} }()
		}
		// Odd iterations: the shutdown starts as soon as one creation has
		// registered (inAccept), so at least one is accepted and the rest
		// race the transition; even: immediately.
		first := make(chan struct{})
		var once sync.Once
		e.m.inAccept = func() { once.Do(func() { close(first) }) }
		shut := make(chan struct{})
		go func() {
			<-start
			if i%2 == 1 {
				<-first
			}
			stop()
			e.m.Shutdown()
			close(shut)
		}()
		close(start)
		<-shut
		var ids []string
		for range n {
			r := <-out
			var rf *Refusal
			switch {
			case r.err == nil:
				ids = append(ids, r.s.ID)
				accepted++
			case errors.As(r.err, &rf) && rf.Code == CodeUnavailable:
				refused++
			case errors.As(r.err, &rf) && rf.Code == hostbuild.RefusalBusy:
				busy++
			default:
				t.Fatalf("%d: %v", i, r.err)
			}
		}
		// A creation returns only after its registration, so every
		// accepted build was registered before Shutdown's transition or
		// refused: at Shutdown's return its workflow had ended.
		for _, id := range ids {
			if l := e.m.liveOf(id); l.active != 0 {
				t.Fatalf("%d: %s still running after Shutdown", i, id)
			}
		}
		if got := effectsOf(t, e).dirs; got != len(ids) {
			t.Fatalf("%d: %d build directories, %d accepted", i, got, len(ids))
		}
		restart(t, e)
		for _, id := range ids {
			r, err := e.m.Show(id)
			if err != nil || !r.Settled {
				t.Fatalf("%d: %s after restart: %v %+v", i, id, err, r.Summary)
			}
		}
		if got := admission(t, e.m); got != hostbuild.AdmissionOpen {
			t.Fatalf("%d: admission %s", i, got)
		}
	}
}

// TestCreateFailsAfterAcceptance: the build couldn't be created after its
// acceptance (here: its directory can't be made): the request gets the
// error, the registration is undone (Shutdown returns), nothing runs.
func TestCreateFailsAfterAcceptance(t *testing.T) {
	e, stop := createEnv(t)
	if err := os.WriteFile(e.m.buildsDir(), nil, 0o600); err != nil { // not a directory
		t.Fatal(err)
	}
	registered := false
	e.m.inAccept = func() { registered = true }
	if _, err := e.m.Create(context.Background(), 1000, nil); err == nil || !registered {
		t.Fatalf("registered=%v err=%v", registered, err)
	}
	e.m.mu.Lock()
	js := len(e.m.journals)
	e.m.mu.Unlock()
	if js != 0 || e.exec.realized != 0 {
		t.Fatalf("journals %d, realized %d", js, e.exec.realized)
	}
	stop()
	shutdownNow(t, e.m)
}

// TestCreateKilledBeforeAdmitted (hard kill between the journal's
// creation and ADMITTED): the registration-only journal blocks admission
// until startup recovery, which ends it FAILED interrupted-before-build.
func TestCreateKilledBeforeAdmitted(t *testing.T) {
	e, _ := createEnv(t)
	j, done := e.build() // a finished build, for a valid registration
	reg, err := j.Registration()
	if err != nil {
		t.Fatal(err)
	}
	id, err := newID(time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	reg.BuildID = id
	if _, err := buildjournal.Create(filepath.Join(e.m.buildsDir(), id), reg, time.Now, "boot-1"); err != nil {
		t.Fatal(err)
	}
	if done.State != hostbuild.StateSucceeded {
		t.Fatalf("%+v", done.Summary)
	}
	interruptedBeforeBuild(t, e, id)
}
