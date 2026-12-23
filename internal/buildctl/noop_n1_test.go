package buildctl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// R-S slice 2 (N-1): after the NOOP commit point, an operational failure
// (a journal append, an evidence read, a root release) never ends the
// build FAILED; only a genuine verification failure does. Completion is
// idempotent: a committed STATE{to SUCCEEDED} or TERMINAL is never
// appended twice. Failures are injected at the journal boundary
// (buildjournal.SetAppendFaultForTest), independent of the user running
// the tests (root included).

var errInjected = errors.New("injected append fault")

// faultRule fails the next `left` appends of typ at stage.
type faultRule struct {
	typ, stage string
	left, hits int
}

// faults is an env's set of append faults (only its own state directory).
type faults struct {
	mu    sync.Mutex
	rules []*faultRule
}

// inject fails the next append of typ at stage under e's state
// directory. The hook is installed once per env and removed at cleanup.
func (e *env) inject(typ, stage string) *faultRule {
	if e.faults == nil {
		f := &faults{}
		e.faults = f
		state := e.state + string(filepath.Separator)
		restore := buildjournal.SetAppendFaultForTest(func(dir, t, s string) error {
			if !strings.HasPrefix(dir, state) {
				return nil
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, r := range f.rules {
				if r.typ == t && r.stage == s && r.left > 0 {
					r.left--
					r.hits++
					return errInjected
				}
			}
			return nil
		})
		e.t.Cleanup(restore)
	}
	r := &faultRule{typ: typ, stage: stage, left: 1}
	e.faults.mu.Lock()
	e.faults.rules = append(e.faults.rules, r)
	e.faults.mu.Unlock()
	return r
}

// clearFaults removes every rule (the hook stays, inert).
func (e *env) clearFaults() {
	if e.faults != nil {
		e.faults.mu.Lock()
		e.faults.rules = nil
		e.faults.mu.Unlock()
	}
}

func (r *faultRule) hit(t *testing.T) {
	t.Helper()
	if r == nil || r.hits == 0 {
		t.Fatalf("the append fault was never reached: %+v", r)
	}
}

// journalPath is the only build's journal file (the hooks run before the
// test knows the build ID).
func (e *env) journalPath() string {
	e.t.Helper()
	m, err := filepath.Glob(filepath.Join(e.state, "builds", "*", buildjournal.JournalFile))
	if err != nil || len(m) != 1 {
		e.t.Fatalf("journal: %v %v", m, err)
	}
	return m[0]
}

// countRec counts records of a type (STATE: only those to the given state).
func countRec(j *buildjournal.Journal, typ, to string) int {
	n := 0
	for _, r := range j.Records() {
		if r.Type == typ && (to == "" || r.Str("to") == to) {
			n++
		}
	}
	return n
}

// fileTypes is the record types in the journal file (read directly: valid
// when the Manager is not usable).
func (e *env) fileTypes() []string {
	e.t.Helper()
	data, err := os.ReadFile(e.journalPath())
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, l := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		_, rest, _ := bytes.Cut(l, []byte(`"type":"`))
		typ, _, _ := bytes.Cut(rest, []byte(`"`))
		out = append(out, string(typ))
	}
	return out
}

// restartRecover restarts the manager and recovers it.
func (e *env) restartRecover() error {
	e.m = e.manager()
	return e.m.Recover(context.Background())
}

// noopCrashAt creates a no-op build and stops its goroutine (a crash) at
// a hook point.
func (e *env) noopCrashAt(point string) string {
	e.t.Helper()
	e.nix.setValid(topOut, true)
	e.m.hook = func(p string) {
		if p == point {
			runtime.Goexit()
		}
	}
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.m.Wait()
	e.m.hook = nil
	return s.ID
}

// wantPendingNoop: the committed no-op is not final and not FAILED; it
// blocks admission (busy, never open) and is not the last SUCCEEDED build.
// stateCommitted: its STATE{to SUCCEEDED} is journaled (completion
// pending), else no outcome state at all. refused: the failed append left
// the journal refused (R-S slice 3: an indeterminate outcome), so
// admission is blocked journal-refused instead of busy (stricter).
func (e *env) wantPendingNoop(id string, stateCommitted, refused bool) {
	e.t.Helper()
	j, err := e.m.journal(id)
	if err != nil {
		e.t.Fatal(err)
	}
	ts := types(j)
	if !slices.Contains(ts, "NOOP") || slices.Contains(ts, "TERMINAL") || countRec(j, "STATE", hostbuild.StateFailed) != 0 {
		e.t.Fatalf("journal: %v", ts)
	}
	want := 0
	if stateCommitted {
		want = 1
	}
	if countRec(j, "STATE", hostbuild.StateSucceeded) != want {
		e.t.Fatalf("STATE to SUCCEEDED: want %d, %v", want, ts)
	}
	r, _ := e.m.Show(id)
	if r.Outcome != "" || !r.CompletedAt.IsZero() || r.Settled || r.Final() || r.RootRelease != "" {
		e.t.Fatalf("shown as final: %+v", r.Summary)
	}
	switch {
	case stateCommitted && (r.State != hostbuild.StateSucceeded || r.Completion != CompletionPending):
		e.t.Fatalf("state %s completion %q, want SUCCEEDED pending", r.State, r.Completion)
	case !stateCommitted && (r.State == hostbuild.StateSucceeded || r.State == hostbuild.StateFailed || r.Completion != ""):
		e.t.Fatalf("state %s completion %q before any outcome STATE", r.State, r.Completion)
	}
	adm, err := e.m.Admission()
	if refused {
		if err != nil || adm.State != hostbuild.AdmissionBlocked || adm.Reason != hostbuild.ReasonJournalRefused || adm.BlockingBuild != id ||
			j.State() != buildjournal.StateRefused {
			e.t.Fatalf("admission %+v %v journal %v, want blocked journal-refused on %s", adm, err, j.State(), id)
		}
	} else if err != nil || adm.State != hostbuild.AdmissionBusy || adm.BlockingBuild != id || j.State() == buildjournal.StateRefused {
		e.t.Fatalf("admission %+v %v journal %v, want busy on %s", adm, err, j.State(), id)
	}
	if st := e.m.Status(); st.LastSucceeded != nil {
		e.t.Fatalf("a non-final build is the last SUCCEEDED: %+v", st.LastSucceeded)
	}
}

// wantRecoveryAborted: recovery failed operationally (never as a
// verification failure); the Manager is unusable (admission refused as
// not ready); nothing FAILED was journaled.
func (e *env) wantRecoveryAborted(err error) {
	e.t.Helper()
	if err == nil || errors.Is(err, errNoopUnverified) {
		e.t.Fatalf("recovery: %v, want an operational failure", err)
	}
	_, aerr := e.m.Admission()
	notReady(e.t, "Admission after a failed recovery", aerr)
	_, _, lerr := e.m.List(10, "")
	notReady(e.t, "List after a failed recovery", lerr)
	data, _ := os.ReadFile(e.journalPath())
	if bytes.Contains(data, []byte(`"to":"FAILED"`)) || bytes.Contains(data, []byte(`"state":"FAILED"`)) {
		e.t.Fatalf("FAILED journaled:\n%s", data)
	}
}

// wantNoopSucceeded: one STATE to SUCCEEDED, one TERMINAL, SUCCEEDED
// already-present and final, input roots released, never realized,
// admission open again, idempotent at a further restart.
func (e *env) wantNoopSucceeded(id string) {
	e.t.Helper()
	j, err := e.m.journal(id)
	if err != nil {
		e.t.Fatal(err)
	}
	r, _ := e.m.Show(id)
	if got := r.State + " " + r.Outcome; got != hostbuild.StateSucceeded+" "+hostbuild.OutcomeAlreadyPresent ||
		!r.Final() || r.Completion != "" || r.CompletedAt.IsZero() || !r.Settled || r.RootRelease != RootReleaseComplete {
		e.t.Fatalf("%+v %v", r.Summary, types(j))
	}
	if countRec(j, "STATE", hostbuild.StateSucceeded) != 1 || countRec(j, "TERMINAL", "") != 1 || countRec(j, "STATE", hostbuild.StateFailed) != 0 {
		e.t.Fatalf("records %v", types(j))
	}
	if e.exec.realized != 0 || slices.Contains(types(j), "GATE") {
		e.t.Fatalf("realized %d %v", e.exec.realized, types(j))
	}
	for _, rr := range r.RootReports {
		if rr.Kind == hostroots.KindInput && rr.State == "created" {
			e.t.Errorf("input root kept: %+v", rr)
		}
	}
	if adm, err := e.m.Admission(); err != nil || adm.State != hostbuild.AdmissionOpen {
		e.t.Fatalf("admission %+v %v", adm, err)
	}
	if st := e.m.Status(); st.LastSucceeded == nil || st.LastSucceeded.ID != id {
		e.t.Fatalf("last SUCCEEDED %+v", st.LastSucceeded)
	}
	n := len(j.Records())
	if err := e.restartRecover(); err != nil {
		e.t.Fatal(err)
	}
	if j2, _ := e.m.journal(id); len(j2.Records()) != n {
		e.t.Errorf("not idempotent: %v", types(j2)[n:])
	}
}

// TestNoopLiveOperationalFailure: a live operational failure after the
// NOOP commit point never ends the build FAILED; there is no live retry.
// Before TERMINAL the build stays pending (busy, not final); after it, the
// outcome is final and only the root release is left. Startup recovery
// completes it, appending only what is missing.
func TestNoopLiveOperationalFailure(t *testing.T) {
	for _, tc := range []struct {
		name, typ, stage string
		stateCommitted   bool // STATE{to SUCCEEDED} journaled live
		terminal         bool // TERMINAL journaled live
	}{
		{"STATE not written", "STATE", buildjournal.FaultBeforeWrite, false, false},
		{"STATE committed, its append failed", "STATE", buildjournal.FaultAfterCommit, true, false},
		{"TERMINAL not written after STATE", "TERMINAL", buildjournal.FaultBeforeWrite, true, false},
		{"TERMINAL committed, its append failed", "TERMINAL", buildjournal.FaultAfterCommit, true, true},
		{"root release intent not written", "ROOTS_RELEASE_INTENT", buildjournal.FaultBeforeWrite, true, true},
		{"root release not journaled", "ROOTS_RELEASED", buildjournal.FaultBeforeWrite, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.nix.setValid(topOut, true)
			var rule *faultRule
			e.m.hook = func(p string) {
				// Only after the commit point: earlier STATE records
				// (the workflow's own) are not this test's subject.
				if p == "after-noop" {
					rule = e.inject(tc.typ, tc.stage)
				}
			}
			s, err := e.m.Create(context.Background(), 1000, nil)
			if err != nil {
				t.Fatal(err)
			}
			e.m.Wait()
			e.m.hook = nil
			rule.hit(t)
			e.clearFaults()
			j, _ := e.m.journal(s.ID)
			if tc.terminal {
				r, _ := e.m.Show(s.ID)
				if !r.Final() || r.State != hostbuild.StateSucceeded || r.Settled || r.RootRelease != RootReleasePending ||
					countRec(j, "TERMINAL", "") != 1 || countRec(j, "STATE", hostbuild.StateFailed) != 0 {
					t.Fatalf("live: %+v %v", r.Summary, types(j))
				}
			} else {
				e.wantPendingNoop(s.ID, tc.stateCommitted, tc.stage == buildjournal.FaultAfterCommit)
			}
			if err := e.restartRecover(); err != nil {
				t.Fatal(err)
			}
			e.wantNoopSucceeded(s.ID)
		})
	}
}

// TestNoopRecoveryOperationalFailure: at startup, an operational failure
// completing a committed no-op stops recovery (host builds unavailable,
// fail closed) and journals no FAILED; whatever was committed stays; a
// later restart completes it without duplicating STATE or TERMINAL.
func TestNoopRecoveryOperationalFailure(t *testing.T) {
	for _, tc := range []struct {
		name, typ, stage string
		after            string // the last record type after the failed recovery
	}{
		{"STATE not written", "STATE", buildjournal.FaultBeforeWrite, "NOOP"},
		{"STATE committed, its append failed", "STATE", buildjournal.FaultAfterCommit, "STATE"},
		{"TERMINAL not written", "TERMINAL", buildjournal.FaultBeforeWrite, "STATE"},
		{"TERMINAL committed, its append failed", "TERMINAL", buildjournal.FaultAfterCommit, "TERMINAL"},
		{"root release intent not written", "ROOTS_RELEASE_INTENT", buildjournal.FaultBeforeWrite, "TERMINAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.noopCrashAt("after-noop")
			rule := e.inject(tc.typ, tc.stage)
			err := e.restartRecover()
			rule.hit(t)
			e.clearFaults()
			e.wantRecoveryAborted(err)
			if ts := e.fileTypes(); ts[len(ts)-1] != tc.after {
				t.Fatalf("last record %s, want %s: %v", ts[len(ts)-1], tc.after, ts)
			}
			if err := e.restartRecover(); err != nil {
				t.Fatal(err)
			}
			e.wantNoopSucceeded(id)
		})
	}
}

// TestNoopRecoveryOperationalReadFailure: an operational failure that only
// completeNoop meets (the evidence can't be read: not absent, not
// mismatched) stops recovery before root recovery could end the committed
// no-op FAILED; once readable again, a restart completes it SUCCEEDED.
func TestNoopRecoveryOperationalReadFailure(t *testing.T) {
	e := newEnv(t)
	id := e.noopCrashAt("after-noop")
	p := filepath.Join(filepath.Dir(e.journalPath()), "noop", "1.json")
	orig, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	e.wantRecoveryAborted(e.restartRecover())
	if ts := e.fileTypes(); ts[len(ts)-1] != "NOOP" {
		t.Fatalf("journal after the failed recovery: %v", ts)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, orig, 0o600); err != nil { //nolint:gosec // test file in a temporary directory
		t.Fatal(err)
	}
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	e.wantNoopSucceeded(id)
}

// TestNoopCrashAfterState: a crash between STATE{to SUCCEEDED} and
// TERMINAL: the view is SUCCEEDED with completion pending, not final,
// until recovery, which appends TERMINAL only (no second STATE).
func TestNoopCrashAfterState(t *testing.T) {
	e := newEnv(t)
	id := e.noopCrashAt("noop-after-state")
	if ts := e.fileTypes(); ts[len(ts)-1] != "STATE" {
		t.Fatalf("crash point: %v", ts)
	}
	// The crashed Manager's view (its journals are still open): pending.
	e.wantPendingNoop(id, true, false)
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	e.wantNoopSucceeded(id)
}

// TestNoopLiveUnverified: a genuine verification failure after NOOP ends
// the build FAILED live (the accepted policy, unchanged): final, never
// pending, never SUCCEEDED.
func TestNoopLiveUnverified(t *testing.T) {
	e := newEnv(t)
	e.nix.setValid(topOut, true)
	e.m.hook = func(p string) {
		if p == "after-noop" {
			_ = os.WriteFile(filepath.Join(filepath.Dir(e.journalPath()), "noop", "1.json"), []byte("{}"), 0o600)
		}
	}
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.m.Wait()
	j, _ := e.m.journal(s.ID)
	r, _ := e.m.Show(s.ID)
	if r.State != hostbuild.StateFailed || !r.Final() || r.Completion != "" || r.CompletedAt.IsZero() ||
		countRec(j, "STATE", hostbuild.StateSucceeded) != 0 || countRec(j, "TERMINAL", "") != 1 {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
	if adm, err := e.m.Admission(); err != nil || adm.State != hostbuild.AdmissionOpen {
		t.Fatalf("admission %+v %v", adm, err)
	}
}

// TestNoopRecoveryUnverified: a committed no-op whose evidence doesn't
// verify at startup ends FAILED interrupted-before-build (unchanged
// policy); recovery succeeds and admission is open.
func TestNoopRecoveryUnverified(t *testing.T) {
	e := newEnv(t)
	id := e.noopCrashAt("after-noop")
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.journalPath()), "noop", "1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	j, _ := e.m.journal(id)
	r, _ := e.m.Show(id)
	if r.State+" "+r.Outcome != hostbuild.StateFailed+" "+hostroots.OutcomeInterruptedBeforeBuild || !r.Final() ||
		countRec(j, "STATE", hostbuild.StateSucceeded) != 0 {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
	if adm, err := e.m.Admission(); err != nil || adm.State != hostbuild.AdmissionOpen {
		t.Fatalf("admission %+v %v", adm, err)
	}
}

// TestFailedCompletionPending: the workflow's own FAILED path has the same
// window (STATE{to FAILED} before TERMINAL): shown FAILED with completion
// pending, not final; recovery completes it once.
func TestFailedCompletionPending(t *testing.T) {
	e := newEnv(t)
	var rule *faultRule
	e.m.hook = func(p string) {
		if p == "run-error" {
			rule = e.inject("TERMINAL", buildjournal.FaultBeforeWrite)
		}
	}
	e.nix.mu.Lock()
	e.nix.attestErr = errors.New("attestation refused (test)")
	e.nix.mu.Unlock()
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.m.Wait()
	e.m.hook = nil
	rule.hit(t)
	e.clearFaults()
	j, _ := e.m.journal(s.ID)
	r, _ := e.m.Show(s.ID)
	if r.State != hostbuild.StateFailed || r.Completion != CompletionPending || r.Final() || r.Outcome != "" ||
		!r.CompletedAt.IsZero() || r.Settled || slices.Contains(types(j), "TERMINAL") {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	j, _ = e.m.journal(s.ID)
	r, _ = e.m.Show(s.ID)
	if r.State != hostbuild.StateFailed || !r.Final() || r.Completion != "" || countRec(j, "TERMINAL", "") != 1 {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
}

// TestNoopUnverifiedClassification: which completeNoop failures are
// verification failures (errNoopUnverified) and which are operational.
func TestNoopUnverifiedClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		damage     func(dir string)
		unverified bool
	}{
		{"evidence missing", func(d string) { _ = os.Remove(filepath.Join(d, "noop", "1.json")) }, true},
		{"evidence hash mismatch", func(d string) { _ = os.WriteFile(filepath.Join(d, "noop", "1.json"), []byte("{}"), 0o600) }, true},
		{"evidence unreadable (a directory)", func(d string) {
			p := filepath.Join(d, "noop", "1.json")
			_ = os.Remove(p)
			_ = os.Mkdir(p, 0o700)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.noopCrashAt("after-noop")
			j, _ := e.m.journal(id)
			tc.damage(j.Dir())
			n := len(j.Records())
			err := e.m.completeNoop(j)
			if err == nil || errors.Is(err, errNoopUnverified) != tc.unverified {
				t.Fatalf("%v (unverified %v)", err, errors.Is(err, errNoopUnverified))
			}
			if len(j.Records()) != n {
				t.Fatalf("written on failure: %v", types(j)[n:])
			}
		})
	}
}
