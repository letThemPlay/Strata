package buildctl

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// D6 (stage 5b-8a-D6): an accepted resolve runs in the controller's
// context, not the request's.

// uncertainBuild: an UNCERTAIN build (admission blocked) and its journal.
func uncertainBuild(t *testing.T, e *env) (*buildjournal.Journal, string) {
	t.Helper()
	e.exec.state = hostbuild.StateUncertain
	j, u := e.build()
	if u.State != hostbuild.StateUncertain {
		t.Fatalf("%+v", u.Summary)
	}
	return j, u.ID
}

// blockingResolve makes the next resolve observe until release is closed
// (then established) or its context ends (then interrupted). It returns
// entered (closed on entry) and the operation's context, once entered.
func blockingResolve(e *env, release <-chan struct{}) (<-chan struct{}, func() context.Context) {
	entered := make(chan struct{})
	var mu sync.Mutex
	var opCtx context.Context
	var once sync.Once
	e.exec.onResolve = func(ctx context.Context) bool {
		mu.Lock()
		opCtx = ctx
		mu.Unlock()
		once.Do(func() { close(entered) })
		select {
		case <-release:
			return false
		case <-ctx.Done():
			return true
		}
	}
	return entered, func() context.Context { mu.Lock(); defer mu.Unlock(); return opCtx }
}

func unresolvedProtected(t *testing.T, e *env, id string) Record {
	t.Helper()
	r, err := e.m.Show(id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Resolved || r.Resolution != nil || r.State != hostbuild.StateUncertain {
		t.Fatalf("resolved: %+v", r.Summary)
	}
	created := 0
	for _, rr := range r.RootReports {
		if rr.State == "created" {
			created++
		}
		if rr.State == "released" {
			t.Fatalf("a root was released: %+v", rr)
		}
	}
	if created == 0 {
		t.Fatalf("no protected root: %+v", r.RootReports)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionBlocked {
		t.Fatalf("admission %+v", a)
	}
	return r
}

func opFree(t *testing.T, m *Manager) {
	t.Helper()
	if !m.opMu.TryLock() {
		t.Fatal("opMu still held (lock leak)")
	}
	m.opMu.Unlock()
}

func TestResolveClientDisconnect(t *testing.T) {
	e := newEnv(t)
	j, id := uncertainBuild(t, e)

	t.Run("request ended before acceptance: nothing started", func(t *testing.T) {
		called := false
		e.exec.onResolve = func(context.Context) bool { called = true; return false }
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		n := len(j.Records())
		if _, err := e.m.Resolve(ctx, id, 1000); !errors.Is(err, ErrNotAccepted) || called || len(j.Records()) != n {
			t.Fatalf("%v called=%v %v", err, called, types(j))
		}
		opFree(t, e.m)
	})

	t.Run("disconnect during the observation: the resolve continues to its recorded outcome", func(t *testing.T) {
		release := make(chan struct{})
		entered, opCtx := blockingResolve(e, release)
		e.exec.establish = true
		req, disconnect := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() { _, err := e.m.Resolve(req, id, 1000); errc <- err }()
		<-entered
		disconnect()
		if err := <-errc; !errors.Is(err, ErrDetached) {
			t.Fatalf("%v", err)
		}
		// The operation is not cancelled; still serialized.
		if opCtx().Err() != nil {
			t.Fatal("the client's disconnect cancelled the operation")
		}
		var r *Refusal
		if _, err := e.m.Resolve(context.Background(), id, 1000); !errors.As(err, &r) || r.Code != CodeBusy {
			t.Fatalf("second resolve: %v", err)
		}
		if _, err := e.m.RecoverRoot(context.Background(), id, 1000); !errors.As(err, &r) || r.Code != CodeBusy {
			t.Fatalf("recover-root: %v", err)
		}
		// Roots stay protected until the resolution.
		if rec := unresolvedProtected(t, e, id); rec.LastResolve != nil {
			t.Fatalf("an outcome before the resolve ended: %+v", rec.LastResolve)
		}
		close(release)
		e.m.Wait()
		opFree(t, e.m)
		// A later request reads the outcome from the record.
		rec, err := e.m.Show(id)
		if err != nil || !rec.Resolved || rec.LastResolve == nil || rec.LastResolve.Outcome != ResolveResolved || rec.LastResolve.UID != 1000 {
			t.Fatalf("%+v %+v %v", rec.Summary, rec.LastResolve, err)
		}
		if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
			t.Fatalf("%+v", a)
		}
	})
}

// shutdownEnv: an UNCERTAIN build, and the controller restarted with a
// cancellable context (its shutdown).
func shutdownEnv(t *testing.T) (*env, *buildjournal.Journal, string, context.Context, context.CancelFunc) {
	t.Helper()
	e := newEnv(t)
	_, id := uncertainBuild(t, e)
	base, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	e.m = e.manager()
	if err := e.m.Recover(base); err != nil {
		t.Fatal(err)
	}
	j, _ := e.m.journal(id)
	return e, j, id, base, stop
}

func TestResolveShutdown(t *testing.T) {
	e, j, id, base, stop := shutdownEnv(t)
	entered, _ := blockingResolve(e, nil)
	// The request's context derives from the controller's (the HTTP
	// server's BaseContext), so a shutdown ends both.
	req, cancelReq := context.WithCancel(base)
	defer cancelReq()
	errc := make(chan error, 1)
	go func() { _, err := e.m.Resolve(req, id, 1000); errc <- err }()
	<-entered
	start := time.Now()
	stop()
	err := <-errc
	var r *Refusal
	if !errors.As(err, &r) || r.Code != CodeInterrupted {
		t.Fatalf("%v", err)
	}
	if d := time.Since(start); d > ShutdownWait {
		t.Fatalf("interrupted after %s", d)
	}
	e.m.Wait() // shutdown waits for the operation
	opFree(t, e.m)
	ts := types(j)
	if ts[len(ts)-1] != "RESOLVE_INTERRUPTED" || count(ts, "RESOLUTION") != 0 || count(ts, "RESOLVE_REFUSED") != 0 {
		t.Fatal(ts)
	}
	if rec := unresolvedProtected(t, e, id); rec.LastResolve == nil || rec.LastResolve.Outcome != ResolveInterrupted || rec.LastResolve.Reason != "controller-shutdown" {
		t.Fatalf("%+v", rec.LastResolve)
	}
	// While shutting down, nothing new is accepted.
	n := len(j.Records())
	if _, err := e.m.Resolve(context.Background(), id, 1000); !errors.As(err, &r) || r.Code != CodeUnavailable || len(j.Records()) != n {
		t.Fatalf("%v", err)
	}
	opFree(t, e.m)

	// Restart: still unresolved, protected and blocking; the interruption
	// is history, not evidence.
	e.exec.onResolve = nil
	e.m = e.manager()
	if err := e.m.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	unresolvedProtected(t, e, id)
	j, _ = e.m.journal(id)
	// Retry: a fresh attempt resolves; the interrupted attempt stays in the
	// journal, before the RESOLUTION, and roots are released only after it.
	e.exec.establish = true
	if res, err := e.m.Resolve(context.Background(), id, 1000); err != nil || !res.Resolved {
		t.Fatalf("%+v %v", res, err)
	}
	ts = types(j)
	ix := func(typ string) int {
		for i, x := range ts {
			if x == typ {
				return i
			}
		}
		return -1
	}
	if ix("RESOLVE_INTERRUPTED") >= ix("RESOLUTION") || ix("RESOLUTION") >= ix("ROOTS_RELEASED") {
		t.Fatal(ts)
	}
	// Restart after the release: resolved stays resolved, nothing redone.
	e.m = e.manager()
	if err := e.m.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("%+v", a)
	}
	if rec, _ := e.m.Show(id); !rec.Resolved || rec.LastResolve.Outcome != ResolveResolved {
		t.Fatalf("%+v", rec.Summary)
	}
}

// TestResolveDetachedThenShutdown: the client left, then the controller
// stops: the detached resolve is interrupted and recorded; shutdown waits
// for it; no lock leaks.
func TestResolveDetachedThenShutdown(t *testing.T) {
	e, j, id, _, stop := shutdownEnv(t)
	entered, _ := blockingResolve(e, nil)
	req, disconnect := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := e.m.Resolve(req, id, 1000); errc <- err }()
	<-entered
	disconnect()
	if err := <-errc; !errors.Is(err, ErrDetached) {
		t.Fatal(err)
	}
	stop()
	e.m.Wait()
	opFree(t, e.m)
	if ts := types(j); ts[len(ts)-1] != "RESOLVE_INTERRUPTED" {
		t.Fatal(ts)
	}
	unresolvedProtected(t, e, id)
}

// ---- Acceptance and shutdown linearisation (accept, Shutdown) ----

// recordsSince returns the record types appended after n.
func recordsSince(j *buildjournal.Journal, n int) []string {
	var out []string
	for _, r := range j.Records()[n:] {
		out = append(out, r.Type)
	}
	return out
}

// TestResolveShutdownWinsAcceptance (Case A): the shutdown transition comes
// first; a resolve is refused unavailable: nothing registered or started,
// nothing journaled, no lock held.
func TestResolveShutdownWinsAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool // the controller's context ended too (the signal)
	}{{"transition only", false}, {"context ended and transition", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e, j, id, _, stop := shutdownEnv(t)
			started := false
			e.exec.onResolve = func(context.Context) bool { started = true; return false }
			registered := false
			e.m.inAccept = func() { registered = true }
			closed := make(chan struct{})
			e.m.afterClose = func() { close(closed) }
			if tc.cancel {
				stop()
			}
			shut := make(chan struct{})
			go func() { e.m.Shutdown(); close(shut) }()
			<-closed // the transition happened
			n := len(j.Records())
			var r *Refusal
			if _, err := e.m.Resolve(context.Background(), id, 1000); !errors.As(err, &r) || r.Code != CodeUnavailable {
				t.Fatalf("%v", err)
			}
			<-shut
			if started || registered || len(j.Records()) != n {
				t.Fatalf("started=%v registered=%v records %v", started, registered, recordsSince(j, n))
			}
			opFree(t, e.m)
			e.m.Wait() // nothing registered: returns at once
		})
	}
	t.Run("context ended, transition not yet", func(t *testing.T) {
		e, j, id, _, stop := shutdownEnv(t)
		started := false
		e.exec.onResolve = func(context.Context) bool { started = true; return false }
		stop()
		n := len(j.Records())
		var r *Refusal
		if _, err := e.m.Resolve(context.Background(), id, 1000); !errors.As(err, &r) || r.Code != CodeUnavailable || started || len(j.Records()) != n {
			t.Fatalf("%v started=%v", err, started)
		}
		opFree(t, e.m)
	})
}

// TestResolveAcceptanceWinsShutdown (Case B): the resolve is accepted and
// registered first; the shutdown's transition follows before the resolve
// even starts. Shutdown tracks it: it returns only after the resolve's one
// terminal record, interrupted or (complete evidence) resolved.
func TestResolveAcceptanceWinsShutdown(t *testing.T) {
	for _, tc := range []struct {
		name     string
		complete bool // the evidence completes despite the shutdown
		want     []string
	}{
		{"interrupted", false, []string{"RESOLVE_INTERRUPTED"}},
		{"complete evidence commits", true, []string{"RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, j, id, _, stop := shutdownEnv(t)
			n := len(j.Records())
			closed := make(chan struct{})
			e.m.afterClose = func() { close(closed) }
			shut := make(chan struct{})
			var atShutdown []string
			// Accepted; before the resolve starts, the controller shuts down.
			e.m.afterAccept = func() {
				stop()
				go func() {
					e.m.Shutdown()
					atShutdown = recordsSince(j, n) // what Shutdown waited for
					close(shut)
				}()
				<-closed
			}
			entered := make(chan struct{})
			finish := make(chan struct{})
			e.exec.establish = tc.complete
			e.exec.onResolve = func(ctx context.Context) bool {
				close(entered)
				<-finish
				return !tc.complete && ctx.Err() != nil
			}
			errc := make(chan error, 1)
			go func() { _, err := e.m.Resolve(context.Background(), id, 1000); errc <- err }()
			// Shutdown has transitioned and the accepted resolve is running:
			// Shutdown must still be waiting for it.
			<-entered
			select {
			case <-shut:
				t.Fatal("shutdown returned while an accepted resolve was unfinished (untracked)")
			default:
			}
			close(finish)
			<-shut
			if len(atShutdown) < len(tc.want) || !slices.Equal(atShutdown[:len(tc.want)], tc.want) {
				t.Fatalf("at shutdown: %v, want %v", atShutdown, tc.want)
			}
			if got := recordsSince(j, n); count(got, "RESOLUTION")+count(got, "RESOLVE_INTERRUPTED") != 1 {
				t.Fatalf("terminal records: %v", got)
			}
			opFree(t, e.m)
			err := <-errc
			var r *Refusal
			switch {
			case tc.complete && err != nil:
				t.Fatalf("%v", err)
			case !tc.complete && (!errors.As(err, &r) || r.Code != CodeInterrupted):
				t.Fatalf("%v", err)
			}
			if !tc.complete {
				unresolvedProtected(t, e, id) // no release without RESOLUTION
			} else if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Fatalf("%+v", a)
			}
		})
	}
}

// TestResolveAcceptanceShutdownRace (supplementary, with -race): resolves
// and shutdowns started together, many times. Each resolve is either
// refused with nothing journaled, or its terminal record exists when
// Shutdown returns. Not the sole evidence: Cases A and B force each order.
func TestResolveAcceptanceShutdownRace(t *testing.T) {
	refused, accepted := 0, 0
	defer func() { t.Logf("refused (shutdown first) %d, accepted (then tracked) %d", refused, accepted) }()
	for i := range 50 {
		e, j, id, _, stop := shutdownEnv(t)
		e.exec.onResolve = func(ctx context.Context) bool { <-ctx.Done(); return true }
		n := len(j.Records())
		start := make(chan struct{})
		errc := make(chan error, 1)
		go func() { <-start; _, err := e.m.Resolve(context.Background(), id, 1000); errc <- err }()
		shut := make(chan []string, 1)
		go func() { <-start; stop(); e.m.Shutdown(); shut <- recordsSince(j, n) }()
		close(start)
		at := <-shut
		err := <-errc
		var r *Refusal
		switch {
		case errors.As(err, &r) && r.Code == CodeUnavailable:
			if len(recordsSince(j, n)) != 0 {
				t.Fatalf("%d: refused but journaled %v", i, recordsSince(j, n))
			}
			refused++
		case errors.As(err, &r) && r.Code == CodeInterrupted:
			if !slices.Equal(at, []string{"RESOLVE_INTERRUPTED"}) {
				t.Fatalf("%d: accepted, but at shutdown %v", i, at)
			}
			accepted++
		default:
			t.Fatalf("%d: %v", i, err)
		}
		opFree(t, e.m)
	}
}

// TestRefusalMessageCodeOnce: a refused resolve's message names its code
// once (it was "interrupted: interrupted: …").
func TestRefusalMessageCodeOnce(t *testing.T) {
	e, _, id, _, stop := shutdownEnv(t)
	entered, _ := blockingResolve(e, nil)
	errc := make(chan error, 1)
	go func() { _, err := e.m.Resolve(context.Background(), id, 1000); errc <- err }()
	<-entered
	stop()
	err := <-errc
	if msg := err.Error(); strings.Count(msg, CodeInterrupted+":") != 1 || !strings.HasPrefix(msg, CodeInterrupted+": ") {
		t.Fatalf("%q", msg)
	}
	e.m.Wait()
}
