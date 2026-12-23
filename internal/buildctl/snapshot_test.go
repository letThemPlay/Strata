package buildctl

import (
	"context"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// Increment 19 review: a record is derived from one journal snapshot. Any
// interleaving of a reader with appends therefore reads some prefix of
// the journal; these tests derive the record from every prefix of real
// journals and check the contract's invariants at each.

var requiredKinds = map[string][]string{
	hostbuild.StateSucceeded: {hostroots.KindInput},
	hostbuild.StateFailed:    {hostroots.KindInput, hostroots.KindBuild, hostroots.KindOutput},
	hostbuild.StateUncertain: {hostroots.KindInput, hostroots.KindBuild},
}

// allowed rootRelease transitions between consecutive prefixes.
var allowed = map[[2]string]bool{
	{"", ""}: true, {"", RootReleasePending}: true, {"", RootReleaseWithheld}: true,
	{RootReleaseWithheld, RootReleaseWithheld}: true, {RootReleaseWithheld, RootReleasePending}: true,
	{RootReleasePending, RootReleasePending}: true, {RootReleasePending, RootReleaseComplete}: true,
	{RootReleasePending, RootReleaseIncomplete}: true, {RootReleaseIncomplete, RootReleaseIncomplete}: true,
	{RootReleaseIncomplete, RootReleaseComplete}: true, {RootReleaseIncomplete, RootReleasePending}: true,
	{RootReleaseComplete, RootReleaseComplete}: true,
}

// checkPrefixes derives j's record from every prefix of its records.
func checkPrefixes(t *testing.T, m *Manager, j *buildjournal.Journal) []string {
	t.Helper()
	recs := j.Records()
	prev, seen := "", []string{}
	for k := 0; k <= len(recs); k++ {
		r, err := m.recordOf(j, recs[:k])
		if err != nil {
			t.Fatalf("prefix %d: %v", k, err)
		}
		terminal := slices.ContainsFunc(recs[:k], func(x buildjournal.Record) bool { return x.Type == "TERMINAL" })
		switch {
		case terminal != (r.RootRelease != ""):
			t.Fatalf("prefix %d: terminal %v, rootRelease %q", k, terminal, r.RootRelease)
		case r.Settled != settled(r.State, r.RootRelease):
			t.Fatalf("prefix %d: settled %v for %s/%s", k, r.Settled, r.State, r.RootRelease)
		case r.Settled && r.RootRelease == RootReleasePending:
			t.Fatalf("prefix %d: settled while pending", k)
		case !allowed[[2]string{prev, r.RootRelease}]:
			t.Fatalf("prefix %d: %q → %q (%s)", k, prev, r.RootRelease, recs[k-1].Type)
		}
		if r.RootRelease == RootReleaseComplete {
			// Never complete while this snapshot's reports show a required
			// root created; and completion is from records in this snapshot.
			for _, rr := range r.RootReports {
				if rr.State == "created" && slices.Contains(requiredKinds[r.State], rr.Kind) {
					t.Fatalf("prefix %d: complete with %s %s created", k, rr.Kind, rr.Link)
				}
			}
			everCreated := slices.ContainsFunc(recs[:k], func(x buildjournal.Record) bool { return x.Type == "ROOT_CREATED" })
			released := slices.ContainsFunc(recs[:k], func(x buildjournal.Record) bool { return x.Type == "ROOTS_RELEASED" })
			if everCreated && !released {
				t.Fatalf("prefix %d: complete without ROOTS_RELEASED in the snapshot", k)
			}
		}
		if r.RootRelease != prev {
			seen = append(seen, r.RootRelease)
		}
		prev = r.RootRelease
	}
	return seen
}

func TestRecordPrefixes(t *testing.T) {
	t.Run("built: outcome, then release", func(t *testing.T) {
		e := newEnv(t)
		j, _ := e.build()
		if got := checkPrefixes(t, e.m, j); !slices.Equal(got, []string{RootReleasePending, RootReleaseComplete}) {
			t.Fatal(got)
		}
	})
	t.Run("killed after the outcome, released by recovery", func(t *testing.T) {
		e := newEnv(t)
		e.exec.beforeRelease = func(*buildjournal.Journal) { runtime.Goexit() }
		id := startBuild(t, e)
		e.m.Wait()
		e.exec.beforeRelease = nil
		restart(t, e)
		j, _ := e.m.journal(id)
		if got := checkPrefixes(t, e.m, j); !slices.Equal(got, []string{RootReleasePending, RootReleaseComplete}) {
			t.Fatal(got)
		}
	})
	t.Run("release incomplete, then completed", func(t *testing.T) {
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
		_ = os.Remove(foreign)
		e.exec.beforeRelease = nil
		restart(t, e)
		j, _ := e.m.journal(id)
		got := checkPrefixes(t, e.m, j)
		if !slices.Equal(got, []string{RootReleasePending, RootReleaseIncomplete, RootReleaseComplete}) {
			t.Fatal(got)
		}
	})
	t.Run("FAILED (refused before BUILDING)", func(t *testing.T) {
		e := newEnv(t)
		e.nix.hooks["dryrun"] = func() { e.src.move() }
		j, r := e.build()
		if r.State != hostbuild.StateFailed {
			t.Fatalf("%+v", r.Summary)
		}
		if got := checkPrefixes(t, e.m, j); !slices.Equal(got, []string{RootReleasePending, RootReleaseComplete}) {
			t.Fatal(got)
		}
	})
	t.Run("UNCERTAIN, interrupted resolve, resolution, release", func(t *testing.T) {
		e := newEnv(t)
		j, id := uncertainBuild(t, e)
		_, _ = j.Append("RESOLVE_INTERRUPTED", "resolve", 1, map[string]any{"uid": 0, "reason": "controller-shutdown", "stage": "window", "observed": 1})
		e.exec.establish = true
		if _, err := e.m.Resolve(context.Background(), id, 1000); err != nil {
			t.Fatal(err)
		}
		got := checkPrefixes(t, e.m, j)
		if !slices.Equal(got, []string{RootReleaseWithheld, RootReleasePending, RootReleaseComplete}) {
			t.Fatal(got)
		}
		// Settled at withheld (exit 3), not while the resolution's release
		// is pending: unresolved and resolved-pending stay distinct.
	})
}

// TestRecordUnknownTerminalState: a TERMINAL record with a state the view
// doesn't know (malformed) is never complete and never settled.
func TestRecordUnknownTerminalState(t *testing.T) {
	e := newEnv(t)
	j, _ := e.build()
	recs := slices.Clone(j.Records())
	for i := range recs {
		if recs[i].Type == "TERMINAL" {
			p := map[string]any{}
			for k, v := range recs[i].Payload {
				p[k] = v
			}
			p["state"] = "BOGUS"
			recs[i].Payload = p
		}
	}
	r, err := e.m.recordOf(j, recs)
	if err != nil {
		t.Fatal(err)
	}
	if r.RootRelease == RootReleaseComplete || r.Settled {
		t.Fatalf("%+v", r.Summary)
	}
}

// TestShowIsOneSnapshot: while the release is appended concurrently, every
// Show equals the derivation of exactly the prefix its own journalHead
// names: the record, its root reports, rootRelease, settled and head are
// one snapshot.
func TestShowIsOneSnapshot(t *testing.T) {
	e := newEnv(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	e.exec.beforeRelease = func(*buildjournal.Journal) { close(reached); <-proceed }
	id := startBuild(t, e)
	<-reached
	j, _ := e.m.journal(id)
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				r, err := e.m.Show(id)
				if err != nil {
					errs <- err.Error()
					return
				}
				want, err := e.m.recordOf(j, j.Records()[:r.JournalHead.Seq])
				if err != nil {
					errs <- err.Error()
					return
				}
				r.JournalHead, r.RootReleaseDiagnostic = nil, nil // added beside the snapshot (diag.go)
				if !reflect.DeepEqual(r, want) {
					errs <- "Show differs from its own snapshot's derivation"
					return
				}
				if r.Settled {
					return
				}
				runtime.Gosched()
			}
		}()
	}
	close(proceed)
	wg.Wait()
	e.m.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
