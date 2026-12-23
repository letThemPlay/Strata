package buildctl

import (
	"context"
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// Increment 19: SUCCEEDED is the build's outcome (TERMINAL); the root
// release is a separate, observable stage (rootRelease); the operation is
// settled when the state is terminal and the release isn't pending.

// inputRoots returns rec's input roots by state.
func inputRoots(rec Record) map[string][]string {
	out := map[string][]string{}
	for _, r := range rec.RootReports {
		if r.Kind == hostroots.KindInput {
			out[r.State] = append(out[r.State], r.Link)
		}
	}
	return out
}

func show(t *testing.T, m *Manager, id string) Record {
	t.Helper()
	r, err := m.Show(id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// after returns the record types after the first record of type typ.
func after(j *buildjournal.Journal, typ string) []string {
	ts := types(j)
	for i, x := range ts {
		if x == typ {
			return ts[i+1:]
		}
	}
	return nil
}

// startBuild creates a build and returns its ID (the workflow runs).
func startBuild(t *testing.T, e *env) string {
	t.Helper()
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func restart(t *testing.T, e *env) {
	t.Helper()
	e.m = e.manager()
	if err := e.m.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A. A normal successful build, paused between its outcome and its root
// release.
func TestReleaseStageAfterSuccess(t *testing.T) {
	e := newEnv(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	e.exec.beforeRelease = func(*buildjournal.Journal) { close(reached); <-proceed }
	id := startBuild(t, e)
	<-reached
	r := show(t, e.m, id)
	if r.State != hostbuild.StateSucceeded || r.RootRelease != RootReleasePending || r.Settled {
		t.Fatalf("paused: %+v", r.Summary)
	}
	if in := inputRoots(r); len(in["created"]) == 0 || len(in["released"]) != 0 {
		t.Fatalf("paused: inputs %v", in)
	}
	// The list and the configuration's status say the same.
	list, _, _ := e.m.List(10, "")
	if list[0].ID != id || list[0].RootRelease != RootReleasePending {
		t.Fatalf("list %+v", list[0])
	}
	if st := e.m.Status(); st.Current == nil && st.LastSucceeded == nil {
		t.Fatal("no build in status")
	} else if s := st.LastSucceeded; s != nil && s.ID == id && s.RootRelease != RootReleasePending {
		t.Fatalf("status %+v", s)
	}
	// Admission (D10) is unchanged: the outcome is journaled.
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("admission %+v", a)
	}
	close(proceed)
	e.m.Wait()
	r = show(t, e.m, id)
	if r.RootRelease != RootReleaseComplete || !r.Settled {
		t.Fatalf("after: %+v", r.Summary)
	}
	if in := inputRoots(r); len(in["created"]) != 0 || len(in["released"]) == 0 {
		t.Fatalf("after: inputs %v", in)
	}
	j, _ := e.m.journal(id)
	if got := after(j, "TERMINAL"); !slices.Equal(got, []string{"STATE", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"}) {
		t.Fatalf("after TERMINAL: %v", got)
	}
}

// B. The process stops after the outcome, before the release.
func TestReleaseCrashAfterTerminal(t *testing.T) {
	e := newEnv(t)
	e.exec.beforeRelease = func(*buildjournal.Journal) { runtime.Goexit() }
	id := startBuild(t, e)
	e.m.Wait()
	r := show(t, e.m, id)
	if r.State != hostbuild.StateSucceeded || r.RootRelease != RootReleasePending || r.Settled || len(inputRoots(r)["created"]) == 0 {
		t.Fatalf("before restart: %+v %v", r.Summary, inputRoots(r))
	}
	e.exec.beforeRelease = nil
	restart(t, e)
	r = show(t, e.m, id)
	j, _ := e.m.journal(id)
	if r.RootRelease != RootReleaseComplete || len(inputRoots(r)["created"]) != 0 ||
		count(types(j), "ROOTS_RELEASE_INTENT") != 1 || count(types(j), "ROOTS_RELEASED") != 1 {
		t.Fatalf("after restart: %+v %v", r.Summary, types(j))
	}
	n := len(j.Records())
	restart(t, e) // idempotent
	if j, _ = e.m.journal(id); len(j.Records()) != n {
		t.Fatalf("second restart wrote %v", types(j)[n:])
	}
}

// C. The process stops during the release: after the intent (before any
// unlink, and after one unlink).
func TestReleaseCrashDuringRelease(t *testing.T) {
	for _, unlinkOne := range []bool{false, true} {
		t.Run(map[bool]string{false: "after the intent", true: "after the first unlink"}[unlinkOne], func(t *testing.T) {
			e := newEnv(t)
			e.exec.beforeRelease = func(j *buildjournal.Journal) {
				// As hostroots.Release: the intent with the input links, then
				// (optionally) one unlink; then the process stops.
				rep, err := e.roots.Status(j)
				if err != nil {
					t.Error(err)
					runtime.Goexit()
				}
				var links []string
				for _, r := range rep.Roots {
					if r.Kind == hostroots.KindInput && r.State == "created" {
						links = append(links, r.Link)
					}
				}
				if _, err := j.Append("ROOTS_RELEASE_INTENT", "release", 0, map[string]any{"links": links}); err != nil {
					t.Error(err)
				}
				if unlinkOne {
					_ = os.Remove(links[0])
				}
				runtime.Goexit()
			}
			id := startBuild(t, e)
			e.m.Wait()
			if r := show(t, e.m, id); r.RootRelease != RootReleasePending || r.Settled {
				t.Fatalf("before restart: %+v", r.Summary)
			}
			e.exec.beforeRelease = nil
			restart(t, e)
			r := show(t, e.m, id)
			j, _ := e.m.journal(id)
			if r.RootRelease != RootReleaseComplete || len(inputRoots(r)["created"]) != 0 ||
				count(types(j), "ROOTS_RELEASE_INTENT") != 1 || count(types(j), "ROOTS_RELEASED") != 1 {
				t.Fatalf("after restart: %+v %v", r.Summary, types(j))
			}
			for _, rr := range r.RootReports {
				if rr.Kind == hostroots.KindInput && exists(rr.Link) {
					t.Fatalf("%s still exists", rr.Link)
				}
			}
		})
	}
}

// D. A release that can't remove a link (here: no longer Strata's own
// link, so never removed): incomplete, never complete; the link is kept;
// startup retries the same intent; once removable, complete.
func TestReleaseIncomplete(t *testing.T) {
	e := newEnv(t)
	var foreign string
	e.exec.beforeRelease = func(j *buildjournal.Journal) {
		rep, _ := e.roots.Status(j)
		for _, r := range rep.Roots {
			if r.Kind == hostroots.KindInput && r.State == "created" {
				foreign = r.Link
				_ = os.Remove(r.Link)
				_ = os.Symlink("/nix/store/00000000000000000000000000000000-elsewhere", r.Link)
				return
			}
		}
	}
	id := startBuild(t, e)
	e.m.Wait()
	r := show(t, e.m, id)
	j, _ := e.m.journal(id)
	if r.State != hostbuild.StateSucceeded || r.RootRelease != RootReleaseIncomplete || !r.Settled || !exists(foreign) {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("admission %+v", a)
	}
	e.exec.beforeRelease = nil
	restart(t, e) // still not removable: incomplete again, the same intent
	j, _ = e.m.journal(id)
	if r := show(t, e.m, id); r.RootRelease != RootReleaseIncomplete || count(types(j), "ROOTS_RELEASE_INTENT") != 1 || !exists(foreign) {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
	// The foreign link is gone (an operator removed it): released.
	_ = os.Remove(foreign)
	restart(t, e)
	j, _ = e.m.journal(id)
	if r := show(t, e.m, id); r.RootRelease != RootReleaseComplete || count(types(j), "ROOTS_RELEASED") != 1 {
		t.Fatalf("%+v %v", r.Summary, types(j))
	}
}

// E. Concurrent observers (status, list, and --wait's condition) while the
// outcome is journaled and the release paused, then completed: no
// observation contradicts the contract.
func TestReleaseConcurrentObservation(t *testing.T) {
	e := newEnv(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	e.exec.beforeRelease = func(*buildjournal.Journal) { close(reached); <-proceed }
	id := startBuild(t, e)
	<-reached
	const observers = 8
	var wg sync.WaitGroup
	sawPending := make(chan struct{}, observers)
	errs := make(chan string, 100)
	check := func(s Summary) {
		switch {
		case s.State == hostbuild.StateSucceeded && s.RootRelease == "":
			errs <- "terminal without rootRelease"
		case s.Settled && s.RootRelease == RootReleasePending:
			errs <- "settled while pending"
		}
	}
	for i := range observers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			seenPending, seenComplete := false, false
			for {
				var s Summary
				var rec Record
				if i%2 == 0 {
					var err error
					if rec, err = e.m.Show(id); err != nil {
						errs <- err.Error()
						return
					}
					s = rec.Summary
				} else {
					l, _, _ := e.m.List(10, "")
					s = l[0]
				}
				check(s)
				if s.RootRelease == RootReleasePending && !seenPending {
					seenPending = true
					sawPending <- struct{}{}
				}
				if seenComplete && s.RootRelease != RootReleaseComplete {
					errs <- "complete, then " + s.RootRelease
				}
				if s.RootRelease == RootReleaseComplete {
					seenComplete = true
				}
				// --wait's condition: when it returns, the inputs are released.
				if s.Settled {
					if !seenPending {
						errs <- "settled before the release was observed pending"
						sawPending <- struct{}{} // never leave the test waiting
					}
					if i%2 == 0 && len(inputRoots(rec)["created"]) != 0 {
						errs <- "settled with created input roots"
					}
					return
				}
				runtime.Gosched()
			}
		}()
	}
	for range observers {
		<-sawPending // every observer saw the outcome with the release pending
	}
	close(proceed)
	wg.Wait()
	e.m.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// F. No-op and D6: the no-op keeps its output root and releases its
// inputs (complete); an UNCERTAIN build is withheld (an interrupted
// resolve changes nothing), pending between RESOLUTION and its release,
// complete after; a corrupt journal is withheld.
func TestReleaseNoopAndResolution(t *testing.T) {
	t.Run("no-op", func(t *testing.T) {
		e := newEnv(t)
		e.nix.setValid(topOut, true)
		_, r := e.build()
		if r.State != hostbuild.StateSucceeded || r.Outcome != hostbuild.OutcomeAlreadyPresent || r.RootRelease != RootReleaseComplete || !r.Settled {
			t.Fatalf("%+v", r.Summary)
		}
		kept := false
		for _, rr := range r.RootReports {
			if rr.Kind == hostroots.KindOutput && rr.State == "created" {
				kept = true
			}
		}
		if !kept {
			t.Fatalf("no-op output root not kept: %+v", r.RootReports)
		}
	})
	t.Run("UNCERTAIN and its resolution", func(t *testing.T) {
		e := newEnv(t)
		j, id := uncertainBuild(t, e)
		if r := show(t, e.m, id); r.RootRelease != RootReleaseWithheld || !r.Settled {
			t.Fatalf("%+v", r.Summary)
		}
		_, _ = j.Append("RESOLVE_INTERRUPTED", "resolve", 1, map[string]any{"uid": 0, "reason": "controller-shutdown", "stage": "window", "observed": 1})
		if r := show(t, e.m, id); r.RootRelease != RootReleaseWithheld {
			t.Fatalf("after RESOLVE_INTERRUPTED: %+v", r.Summary)
		}
		// RESOLUTION journaled, release not yet: pending (and blocking, D10).
		_, _ = j.Append("RESOLUTION", "resolve", 2, map[string]any{"uid": 0, "conclusion": "c", "sha256": "x", "n": 1})
		if r := show(t, e.m, id); r.RootRelease != RootReleasePending || r.Settled {
			t.Fatalf("after RESOLUTION: %+v", r.Summary)
		}
		if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonResolutionReleasePending {
			t.Fatalf("%+v", a)
		}
		restart(t, e) // recovery completes the resolution's release
		if r := show(t, e.m, id); r.RootRelease != RootReleaseComplete || !r.Resolved {
			t.Fatalf("after restart: %+v", r.Summary)
		}
	})
	t.Run("RESOLUTION without its ROOTS_RELEASED, no live root: pending", func(t *testing.T) {
		// No created input or build root remains (here released earlier),
		// but the resolution's own ROOTS_RELEASED isn't journaled: D10
		// still blocks, so the release is pending, never complete.
		e := newEnv(t)
		j, id := uncertainBuild(t, e)
		if _, err := e.roots.Release(j, hostroots.KindInput, hostroots.KindBuild); err != nil {
			t.Fatal(err)
		}
		_, _ = j.Append("RESOLUTION", "resolve", 1, map[string]any{"uid": 0, "conclusion": "c", "sha256": "x", "n": 1})
		if r := show(t, e.m, id); r.RootRelease != RootReleasePending || r.Settled {
			t.Fatalf("%+v", r.Summary)
		}
		if a, _ := e.m.Admission(); a.Reason != hostbuild.ReasonResolutionReleasePending {
			t.Fatalf("%+v", a)
		}
	})
}
