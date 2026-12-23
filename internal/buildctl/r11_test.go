package buildctl

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// S8-R11 (unit): a RESOLUTION without ROOTS_RELEASED → the controller's
// startup recovery (buildctl.Manager.Recover with the real hostroots
// manager) completes the release; admission opens only after
// ROOTS_RELEASED is journaled. The three durable states a process kill can
// leave between RESOLUTION and ROOTS_RELEASED are built at the journal
// level here (the real process kills are the VM's, V-11a and V-11b):
// A RESOLUTION only; B its ROOTS_RELEASE_INTENT too; C the intent and the
// links already unlinked. Together they are every intermediate state, and
// admission is asserted blocked in each.

// r11Links are the build's created input and build roots (journal view).
func r11Links(t *testing.T, r Record) []string {
	t.Helper()
	var out []string
	for _, rr := range r.RootReports {
		if rr.State == "created" && (rr.Kind == hostroots.KindInput || rr.Kind == hostroots.KindBuild) {
			out = append(out, rr.Link)
		}
	}
	slices.Sort(out)
	return out
}

// r11Restart is a controller restart: a new manager, its startup recovery.
func r11Restart(t *testing.T, e *env, id string) *buildjournal.Journal {
	t.Helper()
	e.m = e.manager()
	if err := e.m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	j, err := e.m.journal(id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// r11Pending asserts the build's release after its RESOLUTION is still
// pending and blocks admission (D10 condition 2).
func r11Pending(t *testing.T, e *env, id, when string) {
	t.Helper()
	a, err := e.m.Admission()
	if err != nil || a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonResolutionReleasePending || a.BlockingBuild != id {
		t.Fatalf("%s: admission %+v (%v), want blocked %s for %s", when, a, err, hostbuild.ReasonResolutionReleasePending, id)
	}
	r := show(t, e.m, id)
	if r.State != hostbuild.StateUncertain || r.RootRelease != RootReleasePending || r.Settled {
		t.Fatalf("%s: %+v", when, r.Summary)
	}
	if r.Resolution == nil || r.Resolution.RootsReleased {
		t.Fatalf("%s: resolution %+v", when, r.Resolution)
	}
}

func r11JournalBytes(t *testing.T, j *buildjournal.Journal) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(j.Dir(), buildjournal.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// r11Added are the records after the first n, without the record view's
// regeneration (RECOVERY record-regenerated: not a settling record).
func r11Added(j *buildjournal.Journal, n int) []buildjournal.Record {
	var out []buildjournal.Record
	for _, r := range j.Records()[n:] {
		if r.Type == "RECOVERY" && r.Str("decision") == "record-regenerated" {
			continue
		}
		out = append(out, r)
	}
	return out
}

func r11Of(j *buildjournal.Journal, typ string) []buildjournal.Record {
	var out []buildjournal.Record
	for _, r := range j.Records() {
		if r.Type == typ {
			out = append(out, r)
		}
	}
	return out
}

func TestR11StartupCompletesResolutionRelease(t *testing.T) {
	for _, tc := range []struct {
		name             string
		intent, unlinked bool
		want             []string // records the restart adds (record-regenerated aside)
	}{
		{"A after RESOLUTION, before ROOTS_RELEASE_INTENT", false, false, []string{"ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"}},
		{"B after ROOTS_RELEASE_INTENT, before the unlinks", true, false, []string{"ROOTS_RELEASED"}},
		{"C after the unlinks, before ROOTS_RELEASED", true, true, []string{"ROOTS_RELEASED"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			j, id := uncertainBuild(t, e)
			unresolvedProtected(t, e, id)
			links := r11Links(t, show(t, e.m, id))
			if len(links) == 0 {
				t.Fatal("no created root")
			}
			for _, l := range links {
				if !exists(l) {
					t.Fatalf("created root %s absent before the scenario", l)
				}
			}
			if _, err := j.Append("RESOLUTION", "resolve", 1, map[string]any{
				"uid": int64(1000), "conclusion": "c", "sha256": strings.Repeat("a", 64), "n": int64(1),
			}); err != nil {
				t.Fatal(err)
			}
			if tc.intent {
				if _, err := j.Append("ROOTS_RELEASE_INTENT", "release", 0, map[string]any{"links": links}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.unlinked {
				for _, l := range links {
					if err := os.Remove(l); err != nil {
						t.Fatal(err)
					}
				}
			}
			if ts := types(j); count(ts, "ROOTS_RELEASED") != 0 {
				t.Fatalf("setup: %v", ts)
			}
			for _, l := range links {
				if exists(l) == tc.unlinked {
					t.Fatalf("setup: %s exists=%v", l, exists(l))
				}
			}

			// Before the restart: pending, blocking.
			r11Pending(t, e, id, "before the restart")
			n0 := len(j.Records())
			prefix := slices.Clone(j.Records())
			res0 := r11Of(j, "RESOLUTION")[0]

			// The restart: startup recovery completes the release.
			j = r11Restart(t, e, id)
			added := r11Added(j, n0)
			var got []string
			for _, r := range added {
				got = append(got, r.Type)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("the restart added %v, want %v (all: %v)", got, tc.want, types(j)[n0:])
			}
			for i, r := range j.Records()[:n0] {
				if r.Hash != prefix[i].Hash {
					t.Fatalf("record %d (%s) changed", i, r.Type)
				}
			}
			intents, released := r11Of(j, "ROOTS_RELEASE_INTENT"), r11Of(j, "ROOTS_RELEASED")
			if len(intents) != 1 || len(released) != 1 || len(r11Of(j, "RESOLUTION")) != 1 {
				t.Fatalf("intents %d, released %d: %v", len(intents), len(released), types(j))
			}
			if res := r11Of(j, "RESOLUTION")[0]; res.Hash != res0.Hash {
				t.Fatal("RESOLUTION changed")
			}
			if res0.Seq >= intents[0].Seq || intents[0].Seq >= released[0].Seq {
				t.Fatalf("order: RESOLUTION %d, intent %d, released %d", res0.Seq, intents[0].Seq, released[0].Seq)
			}
			il, rl := slices.Sorted(slices.Values(intents[0].Strs("links"))), slices.Sorted(slices.Values(released[0].Strs("links")))
			if !slices.Equal(il, links) || !slices.Equal(rl, links) {
				t.Fatalf("links: intent %v, released %v, want %v", il, rl, links)
			}
			for _, l := range links {
				if exists(l) {
					t.Fatalf("%s still present (or recreated) after the release", l)
				}
			}
			if a, err := e.m.Admission(); err != nil || a.State != hostbuild.AdmissionOpen {
				t.Fatalf("after ROOTS_RELEASED: admission %+v (%v)", a, err)
			}
			r := show(t, e.m, id)
			if r.State != hostbuild.StateUncertain || !r.Resolved || r.RootRelease != RootReleaseComplete || !r.Settled {
				t.Fatalf("after the restart: %+v", r.Summary)
			}
			if r.Resolution == nil || !r.Resolution.RootsReleased {
				t.Fatalf("resolution %+v", r.Resolution)
			}
			for _, rr := range r.RootReports {
				if slices.Contains(links, rr.Link) && rr.State != "released" {
					t.Fatalf("root %+v not reported released", rr)
				}
			}

			// A second restart changes nothing.
			b := r11JournalBytes(t, j)
			j = r11Restart(t, e, id)
			if !bytes.Equal(r11JournalBytes(t, j), b) {
				t.Fatalf("the second restart changed the journal: %v", types(j))
			}
			if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Fatalf("after the second restart: %+v", a)
			}
			if r := show(t, e.m, id); r.State != hostbuild.StateUncertain || !r.Resolved {
				t.Fatalf("after the second restart: %+v", r.Summary)
			}
		})
	}
}

// TestR11ForeignLinkKeepsBlocked: after a RESOLUTION, a created root's
// link replaced by another target (no longer Strata's link) is never
// removed; no ROOTS_RELEASED is journaled and admission stays blocked
// across restarts (N38). O1 (fixed): the release-incomplete outcome is
// journaled once, and a further restart leaves the journal unchanged.
func TestR11ForeignLinkKeepsBlocked(t *testing.T) {
	e := newEnv(t)
	j, id := uncertainBuild(t, e)
	links := r11Links(t, show(t, e.m, id))
	if len(links) == 0 {
		t.Fatal("no created root")
	}
	foreign := "/nix/store/" + strings.Repeat("f", 32) + "-foreign"
	if err := os.Remove(links[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, links[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append("RESOLUTION", "resolve", 1, map[string]any{
		"uid": int64(1000), "conclusion": "c", "sha256": strings.Repeat("a", 64), "n": int64(1),
	}); err != nil {
		t.Fatal(err)
	}
	stable := 0
	for i := range 2 {
		j = r11Restart(t, e, id)
		if got, err := os.Readlink(links[0]); err != nil || got != foreign {
			t.Fatalf("restart %d: the foreign link changed: %q %v", i+1, got, err)
		}
		if n := len(r11Of(j, "ROOTS_RELEASED")); n != 0 {
			t.Fatalf("restart %d: ROOTS_RELEASED with a foreign link kept: %v", i+1, types(j))
		}
		a, err := e.m.Admission()
		if err != nil || a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonResolutionReleasePending || a.BlockingBuild != id {
			t.Fatalf("restart %d: admission %+v (%v)", i+1, a, err)
		}
		r := show(t, e.m, id)
		if r.State != hostbuild.StateUncertain || r.RootRelease == RootReleaseComplete || r.Resolution == nil || r.Resolution.RootsReleased {
			t.Fatalf("restart %d: %+v %+v", i+1, r.Summary, r.Resolution)
		}
		// O1: one incomplete outcome; the second restart adds nothing.
		incomplete := 0
		for _, rec := range r11Of(j, "RECOVERY") {
			if rec.Str("decision") == "release-incomplete" {
				incomplete++
			}
		}
		if incomplete != 1 {
			t.Fatalf("restart %d: %d release-incomplete records: %v", i+1, incomplete, types(j))
		}
		if i == 0 {
			stable = len(j.Records())
		} else if len(j.Records()) != stable {
			t.Fatalf("restart %d added %v", i+1, types(j)[stable:])
		}
	}
}
