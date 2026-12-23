package buildctl

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// Increment 23: recover-root and retention are serialized by opMu, and
// recover-root is accepted at the shared acceptance point. The invariant:
// every root Strata creates is journaled created and unreleased, and has
// an eventual release (accounted).

// recoverEnv: three no-op builds SUCCEEDED (each with an output root at
// its build link); the oldest, x, lost its link (removed outside Strata):
// recover-root's case. The controller's context can be ended (stop).
func recoverEnv(t *testing.T) (e *env, stop context.CancelFunc, x, link string) {
	t.Helper()
	e, stop = createEnv(t)
	e.nix.setValid(topOut, true)
	var ids []string
	for range 3 {
		_, r := e.build()
		if r.State != hostbuild.StateSucceeded {
			t.Fatalf("%+v", r.Summary)
		}
		ids = append(ids, r.ID)
	}
	x = ids[0]
	link = e.roots.BuildLink(x)
	_ = os.Remove(filepath.Join(e.nix.auto, hostroots.AutoEntryName(link)))
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	accounted(t, e)
	return e, stop, x, link
}

// accounted checks the root-accounting invariant: every link that exists
// under the controller's GC-root directory, and every link a live
// automatic GC-root entry names, is a root its build's journal records
// and hasn't released.
func accounted(t *testing.T, e *env) {
	t.Helper()
	held := map[string]bool{}
	e.m.mu.Lock()
	js := e.m.allLocked()
	e.m.mu.Unlock()
	for _, j := range js {
		rep, err := e.roots.Status(j)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rep.Roots {
			if r.State != "released" {
				held[r.Link] = true
			}
		}
	}
	var bad []string
	_ = filepath.WalkDir(filepath.Join(e.state, "gcroots"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink != 0 && !held[p] {
			bad = append(bad, "link "+p)
		}
		return nil
	})
	ents, _ := os.ReadDir(e.nix.auto)
	for _, en := range ents {
		target, err := os.Readlink(filepath.Join(e.nix.auto, en.Name()))
		if err != nil {
			continue
		}
		if _, err := os.Lstat(target); err == nil && !held[target] {
			bad = append(bad, "GC root "+target)
		}
	}
	if len(bad) > 0 {
		t.Fatalf("roots not accounted for (live, but not created-and-unreleased in a journal): %v", bad)
	}
}

// recoverIntents counts recover-root intents (RECOVERY {decision:
// recover-root}) among j's records from n.
func recoverIntents(j *buildjournal.Journal, n int) int {
	c := 0
	for _, r := range j.Records()[n:] {
		if r.Type == "RECOVERY" && r.Str("decision") == hostroots.DecisionRecoverRoot {
			c++
		}
	}
	return c
}

func onDisk(link string) bool { _, err := os.Lstat(link); return err == nil }

func rootState(t *testing.T, e *env, id, link string) string {
	t.Helper()
	r, err := e.m.Show(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, rr := range r.RootReports {
		if rr.Link == link {
			return rr.State
		}
	}
	return ""
}

// holdFirst makes the first call of a fake's hook (the recovery's
// registration) wait until release is closed; later calls (other
// operations) pass. entered is closed when it holds.
func holdFirst(release <-chan struct{}) (func(), <-chan struct{}) {
	entered := make(chan struct{})
	var first atomic.Bool
	return func() {
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	}, entered
}

func setNixHook(e *env, name string, h func()) {
	e.nix.mu.Lock()
	e.nix.hooks[name] = h
	e.nix.mu.Unlock()
}

type rootOutcome struct {
	res RootResult
	err error
}

func recoverAsync(e *env, ctx context.Context, id string) <-chan rootOutcome {
	out := make(chan rootOutcome, 1)
	go func() { r, err := e.m.RecoverRoot(ctx, id, 1000); out <- rootOutcome{r, err} }()
	return out
}

func since(ts []string, from int) []string { return ts[from:] }

// TestRecoverRootRecoveryWinsRetentionWaits is the reproduced defect's
// sequence (implementation notes, Increment 23): recover-root(x) holds in
// its registration after RECOVERY; a fourth build SUCCEEDED moves x out of
// retention. Retention now waits for the recovery; the recovered root is
// then released by retention, journaled after ROOT_RECOVERED. Never
// ROOTS_RELEASED before ROOT_RECOVERED with a live link.
func TestRecoverRootRecoveryWinsRetentionWaits(t *testing.T) {
	e, _, x, link := recoverEnv(t)
	jx, _ := e.m.journal(x)
	start := len(jx.Records())
	release := make(chan struct{})
	hook, entered := holdFirst(release)
	setNixHook(e, "register", hook)
	out := recoverAsync(e, context.Background(), x)
	select {
	case <-entered:
	case o := <-out:
		t.Fatalf("recover-root returned before registering: %v", o.err)
	}
	waiting := make(chan struct{})
	var once sync.Once
	e.m.hook = func(p string) {
		if p == "retention-wait" {
			once.Do(func() { close(waiting) })
		}
	}
	d, err := e.m.Create(t.Context(), 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-waiting // the new build SUCCEEDED; its retention waits for opMu
	if ts := since(types(jx), start); !slices.Equal(ts, []string{"RECOVERY"}) {
		t.Fatalf("x while the recovery holds: %v", ts)
	}
	close(release)
	o := <-out
	if o.err != nil || !o.res.Changed {
		t.Fatalf("%v %+v", o.err, o.res)
	}
	e.m.Wait()
	if r, _ := e.m.Show(d.ID); r.State != hostbuild.StateSucceeded {
		t.Fatalf("D %+v", r.Summary)
	}
	ts := since(types(jx), start)
	if !slices.Equal(ts, []string{"RECOVERY", "ROOT_RECOVERED", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"}) {
		t.Fatalf("x's journal: %v (want the recovery, then retention's release)", ts)
	}
	if onDisk(link) || rootState(t, e, x, link) != "released" {
		t.Fatalf("link on disk %v, state %s", onDisk(link), rootState(t, e, x, link))
	}
	accounted(t, e)
	restart(t, e)
	accounted(t, e)
}

// TestRecoverRootRetentionWins: retention first. While it holds opMu a
// recovery is busy (nothing written, no Nix command); after it, the build
// is beyond retention and its root released: the recovery is refused
// without creating a link.
func TestRecoverRootRetentionWins(t *testing.T) {
	e, _, x, link := recoverEnv(t)
	jx, _ := e.m.journal(x)
	locked, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.m.hook = func(p string) {
		if p == "retention-locked" {
			once.Do(func() { close(locked); <-hold })
		}
	}
	if _, err := e.m.Create(t.Context(), 1000, nil); err != nil {
		t.Fatal(err)
	}
	<-locked
	n, regs := len(jx.Records()), e.nix.registers
	var r *Refusal
	if _, err := e.m.RecoverRoot(context.Background(), x, 1000); !errors.As(err, &r) || r.Code != CodeBusy {
		t.Fatalf("while retention runs: %v", err)
	}
	if len(jx.Records()) != n || e.nix.registers != regs {
		t.Fatalf("busy, but wrote %v", since(types(jx), n))
	}
	close(hold)
	e.m.Wait()
	if rootState(t, e, x, link) != "released" {
		t.Fatalf("retention didn't release x: %s", rootState(t, e, x, link))
	}
	n, regs = len(jx.Records()), e.nix.registers
	if _, err := e.m.RecoverRoot(context.Background(), x, 1000); !errors.As(err, &r) || r.Code != CodeNotEligible {
		t.Fatalf("after retention: %v", err)
	}
	if ts := since(types(jx), n); !slices.Equal(ts, []string{"ROOT_RECOVERY_REFUSED"}) || e.nix.registers != regs || onDisk(link) {
		t.Fatalf("%v registers %d→%d link %v", ts, regs, e.nix.registers, onDisk(link))
	}
	accounted(t, e)
	opFree(t, e.m)
}

// TestRecoverRootShutdownWins: after the shutdown's transition (or once
// the controller's context ended) a recovery is refused unavailable:
// nothing journaled, no Nix command, no link.
func TestRecoverRootShutdownWins(t *testing.T) {
	for _, transition := range []bool{true, false} {
		t.Run(map[bool]string{true: "transition", false: "context ended, transition not yet"}[transition], func(t *testing.T) {
			e, stop, x, link := recoverEnv(t)
			jx, _ := e.m.journal(x)
			stop()
			if transition {
				closed := make(chan struct{})
				var once sync.Once
				e.m.afterClose = func() { once.Do(func() { close(closed) }) }
				go e.m.Shutdown()
				<-closed
			}
			n, regs := len(jx.Records()), e.nix.registers
			var r *Refusal
			if _, err := e.m.RecoverRoot(context.Background(), x, 1000); !errors.As(err, &r) || r.Code != CodeUnavailable {
				t.Fatalf("%v", err)
			}
			if len(jx.Records()) != n || e.nix.registers != regs || onDisk(link) {
				t.Fatalf("side effects: %v", since(types(jx), n))
			}
			opFree(t, e.m)
			shutdownNow(t, e.m)
			accounted(t, e)
		})
	}
}

// TestRecoverRootAcceptedShutdownWaits: accepted, then the shutdown's
// transition before it starts: Shutdown waits for it; when Shutdown
// returns, the recovery's outcome is journaled.
func TestRecoverRootAcceptedShutdownWaits(t *testing.T) {
	e, stop, x, link := recoverEnv(t)
	jx, _ := e.m.journal(x)
	start := len(jx.Records())
	closed, shut := make(chan struct{}), make(chan []string, 1)
	var once sync.Once
	e.m.afterClose = func() { once.Do(func() { close(closed) }) }
	e.m.afterAccept = func() {
		stop()
		go func() { e.m.Shutdown(); shut <- since(types(jx), start) }()
		<-closed
	}
	release := make(chan struct{})
	hook, entered := holdFirst(release)
	setNixHook(e, "register", hook)
	out := recoverAsync(e, context.Background(), x)
	<-entered
	select {
	case <-shut:
		t.Fatal("Shutdown returned while an accepted recover-root was unfinished (untracked)")
	default:
	}
	close(release)
	if o := <-out; o.err != nil || !o.res.Changed {
		t.Fatalf("%v", o.err)
	}
	select {
	case at := <-shut:
		if !slices.Equal(at, []string{"RECOVERY", "ROOT_RECOVERED"}) {
			t.Fatalf("at shutdown: %v", at)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown didn't return")
	}
	if !onDisk(link) || rootState(t, e, x, link) != "created" {
		t.Fatalf("recovered root: %v %s", onDisk(link), rootState(t, e, x, link))
	}
	accounted(t, e)
	opFree(t, e.m)
}

// TestRecoverRootCancelled: the recovery runs in the request's context. A
// client gone before acceptance: not-accepted, nothing written. Gone after
// acceptance, or the controller shutting down during it (which ends the
// request's context too): its Nix registration fails on the cancelled
// context; it ends refused, journaled; no link; Shutdown waited for it.
func TestRecoverRootCancelled(t *testing.T) {
	t.Run("client gone before acceptance", func(t *testing.T) {
		e, _, x, link := recoverEnv(t)
		jx, _ := e.m.journal(x)
		n := len(jx.Records())
		req, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := e.m.RecoverRoot(req, x, 1000); !errors.Is(err, ErrNotAccepted) {
			t.Fatalf("%v", err)
		}
		if len(jx.Records()) != n || onDisk(link) {
			t.Fatalf("%v", since(types(jx), n))
		}
		opFree(t, e.m)
	})
	t.Run("client gone after acceptance", func(t *testing.T) {
		e, _, x, link := recoverEnv(t)
		e.nix.ctxAware = true
		jx, _ := e.m.journal(x)
		n := len(jx.Records())
		req, cancel := context.WithCancel(context.Background())
		e.m.afterAccept = cancel
		var r *Refusal
		if _, err := e.m.RecoverRoot(req, x, 1000); !errors.As(err, &r) || r.Code != CodeNotEligible {
			t.Fatalf("%v", err)
		}
		if ts := since(types(jx), n); !slices.Equal(ts, []string{"RECOVERY", "ROOT_RECOVERY_REFUSED"}) || onDisk(link) {
			t.Fatalf("%v link %v", ts, onDisk(link))
		}
		e.m.Wait()
		opFree(t, e.m)
		accounted(t, e)
	})
	t.Run("controller shutdown during the registration", func(t *testing.T) {
		e, stop, x, link := recoverEnv(t)
		e.nix.ctxAware = true
		jx, _ := e.m.journal(x)
		n := len(jx.Records())
		base := e.m.controllerCtx(context.Background())
		req, cancelReq := context.WithCancel(base) // the HTTP server's BaseContext
		defer cancelReq()
		shut := make(chan []string, 1)
		var once sync.Once
		setNixHook(e, "register", func() {
			once.Do(func() {
				stop()
				go func() { e.m.Shutdown(); shut <- since(types(jx), n) }()
			})
		})
		if _, err := e.m.RecoverRoot(req, x, 1000); err == nil {
			t.Fatal("a recovery cancelled by the shutdown succeeded")
		}
		select {
		case at := <-shut:
			if !slices.Equal(at, []string{"RECOVERY", "ROOT_RECOVERY_REFUSED"}) {
				t.Fatalf("at shutdown: %v", at)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Shutdown didn't return")
		}
		if onDisk(link) {
			t.Fatal("a link after a cancelled registration")
		}
		accounted(t, e)
		restart(t, e)
		accounted(t, e)
	})
}

// TestRecoverRootNixFailure: the registration fails: refused, journaled,
// no link; the root stays recoverable later.
func TestRecoverRootNixFailure(t *testing.T) {
	e, _, x, link := recoverEnv(t)
	jx, _ := e.m.journal(x)
	n := len(jx.Records())
	e.nix.regFail = true
	var r *Refusal
	if _, err := e.m.RecoverRoot(context.Background(), x, 1000); !errors.As(err, &r) || r.Code != CodeNotEligible {
		t.Fatalf("%v", err)
	}
	if ts := since(types(jx), n); !slices.Equal(ts, []string{"RECOVERY", "ROOT_RECOVERY_REFUSED"}) || onDisk(link) {
		t.Fatalf("%v link %v", ts, onDisk(link))
	}
	accounted(t, e)
	e.nix.regFail = false
	if res, err := e.m.RecoverRoot(context.Background(), x, 1000); err != nil || !res.Changed || !onDisk(link) {
		t.Fatalf("retry: %v %+v", err, res)
	}
	accounted(t, e)
}

// TestRecoverRootJournalFailure: the journal fails before RECOVERY (no
// link is made) or after the registration (ROOT_RECOVERED can't be
// journaled: the link is the build's own created root, accounted); startup
// recovery settles the intent (step 4b).
func TestRecoverRootJournalFailure(t *testing.T) {
	t.Run("before RECOVERY", func(t *testing.T) {
		e, _, x, link := recoverEnv(t)
		jx, _ := e.m.journal(x)
		n, regs := len(jx.Records()), e.nix.registers
		var once sync.Once
		setNixHook(e, "attest", func() { once.Do(func() { breakJournal(t, jx) }) })
		if _, err := e.m.RecoverRoot(context.Background(), x, 1000); err == nil {
			t.Fatal("succeeded with a failing journal")
		}
		if len(jx.Records()) != n || e.nix.registers != regs || onDisk(link) {
			t.Fatalf("%v link %v", since(types(jx), n), onDisk(link))
		}
		setNixHook(e, "attest", nil)
		restart(t, e) // the torn tail is quarantined
		jx, _ = e.m.journal(x)
		if recoverIntents(jx, n) != 0 || onDisk(link) {
			t.Fatalf("after restart: %v", types(jx)[n:])
		}
		accounted(t, e)
	})
	t.Run("after the registration", func(t *testing.T) {
		e, _, x, link := recoverEnv(t)
		jx, _ := e.m.journal(x)
		n := len(jx.Records())
		var once sync.Once
		setNixHook(e, "register", func() { once.Do(func() { breakJournal(t, jx) }) })
		if _, err := e.m.RecoverRoot(context.Background(), x, 1000); err == nil {
			t.Fatal("succeeded without ROOT_RECOVERED")
		}
		if ts := since(types(jx), n); !slices.Equal(ts, []string{"RECOVERY"}) || !onDisk(link) {
			t.Fatalf("%v link %v", ts, onDisk(link))
		}
		accounted(t, e) // the link is x's own created, unreleased build root
		restart(t, e)
		jx, _ = e.m.journal(x)
		if ts := since(types(jx), n); !slices.Equal(ts, []string{"RECOVERY", "ROOT_RECOVERED"}) || rootState(t, e, x, link) != "created" {
			t.Fatalf("after restart: %v %s", ts, rootState(t, e, x, link))
		}
		accounted(t, e)
	})
}

// TestRecoverRootKilledAfterIntent: the operation ends (as a kill) after
// RECOVERY, before the link exists: its deferred unlock and Done run (the
// lock and the wait group are released); startup recovery settles the
// intent refused (the root doesn't verify) and creates nothing.
func TestRecoverRootKilledAfterIntent(t *testing.T) {
	e, _, x, link := recoverEnv(t)
	jx, _ := e.m.journal(x)
	n := len(jx.Records())
	var once sync.Once
	setNixHook(e, "register", func() { once.Do(runtime.Goexit) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.m.RecoverRoot(context.Background(), x, 1000)
	}()
	<-done
	if ts := since(types(jx), n); !slices.Equal(ts, []string{"RECOVERY"}) || onDisk(link) {
		t.Fatalf("%v link %v", ts, onDisk(link))
	}
	opFree(t, e.m)
	shutdownNow(t, e.m)
	setNixHook(e, "register", nil)
	restart(t, e)
	jx, _ = e.m.journal(x)
	// 4b settles the intent first; later records are startup recovery's
	// own observations of the still-missing root (ROOT_MISSING, …).
	if ts := since(types(jx), n); len(ts) < 2 || !slices.Equal(ts[:2], []string{"RECOVERY", "ROOT_RECOVERY_REFUSED"}) || recoverIntents(jx, n) != 1 || onDisk(link) {
		t.Fatalf("after restart: %v link %v", ts, onDisk(link))
	}
	accounted(t, e)
}

// TestRetentionResolveShutdownNoDeadlock (lock order, case a): retention
// waiting for opMu while a resolve holds it, then the controller shuts
// down: the resolve is interrupted and releases opMu, retention completes,
// Shutdown returns. (Unreachable from the API, D10; safe regardless.)
func TestRetentionResolveShutdownNoDeadlock(t *testing.T) {
	e, j, id, _, stop := shutdownEnv(t)
	entered, _ := blockingResolve(e, nil)
	errc := make(chan error, 1)
	go func() { _, err := e.m.Resolve(context.Background(), id, 1000); errc <- err }()
	<-entered
	waiting := make(chan struct{})
	var once sync.Once
	e.m.hook = func(p string) {
		if p == "retention-wait" {
			once.Do(func() { close(waiting) })
		}
	}
	retDone := make(chan struct{})
	go func() { e.m.retention(); close(retDone) }()
	<-waiting
	stop()
	shutdownNow(t, e.m)
	select {
	case <-retDone:
	case <-time.After(10 * time.Second):
		t.Fatal("retention deadlocked")
	}
	var r *Refusal
	if err := <-errc; !errors.As(err, &r) || r.Code != CodeInterrupted {
		t.Fatalf("%v", err)
	}
	if !slices.Contains(types(j), "RESOLVE_INTERRUPTED") {
		t.Fatalf("%v", types(j))
	}
	opFree(t, e.m)
}

// TestO1RetentionForeignLinkIdempotent (S8/C criteria §8 O1): retention's
// release of an old SUCCEEDED build whose build root link was replaced by
// a foreign one keeps that link, journals its incomplete outcome once, and
// later retention passes (each a retry of the same pending release, same
// kept link) add nothing.
func TestO1RetentionForeignLinkIdempotent(t *testing.T) {
	e, _ := createEnv(t)
	e.nix.setValid(topOut, true)
	var ids []string
	for range Retain {
		_, r := e.build()
		if r.State != hostbuild.StateSucceeded {
			t.Fatalf("%+v", r.Summary)
		}
		ids = append(ids, r.ID)
	}
	x := ids[0]
	link := e.roots.BuildLink(x)
	const foreign = "/nix/store/2123456789abcdfghijklmnpqrsvwxyz-foreign"
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, link); err != nil {
		t.Fatal(err)
	}
	jx, _ := e.m.journal(x)
	n := len(jx.Records())
	// One more SUCCEEDED build: x leaves the Retain most recent, and the
	// build's completion runs retention.
	if _, r := e.build(); r.State != hostbuild.StateSucceeded {
		t.Fatalf("%+v", r.Summary)
	}
	incomplete := func() (c int) {
		for _, r := range jx.Records() {
			if r.Type == "RECOVERY" && r.Str("decision") == "release-incomplete" {
				c++
			}
		}
		return c
	}
	if ts := since(types(jx), n); !slices.Equal(ts, []string{"ROOTS_RELEASE_INTENT", "RECOVERY"}) || incomplete() != 1 {
		t.Fatalf("first retention: %v", ts)
	}
	stable := len(jx.Records())
	for i := range 3 {
		e.m.retention()
		if ts := since(types(jx), stable); len(ts) != 0 {
			t.Fatalf("retention pass %d added %v", i+2, ts)
		}
		if got, err := os.Readlink(link); err != nil || got != foreign {
			t.Fatalf("retention pass %d: the foreign link changed: %q %v", i+2, got, err)
		}
		if slices.Contains(since(types(jx), n), "ROOTS_RELEASED") || rootState(t, e, x, link) != "created" {
			t.Fatalf("retention pass %d: %v, root %s", i+2, types(jx), rootState(t, e, x, link))
		}
	}
	opFree(t, e.m)
}
