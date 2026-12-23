package buildctl

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 5a (owner decision D2), the workflow after a GATE append whose
// record fsync failed. A verified cleanup is NOT_COMMITTED with the journal
// usable: the workflow's live failure path records the build FAILED
// (STATE, TERMINAL) and releases its roots, with no GATE in the journal. If
// that compensating STATE append is itself uncertain (its cleanup fails),
// the journal is refused: no TERMINAL, no release, the build not reported
// final, admission blocked journal-refused; a restart settles it from the
// files. Implementation evidence only: G3 stays open.
func TestGateCleanupWorkflow(t *testing.T) {
	t.Run("FAILED recorded live", func(t *testing.T) {
		e := newEnv(t)
		rule := e.inject("GATE", buildjournal.FaultRecordFsync)
		id := startBuild(t, e)
		e.m.Wait()
		rule.hit(t)
		e.clearFaults()
		j, _ := e.m.journal(id)
		ts := e.fileTypes()
		if slices.Contains(ts, "GATE") || countRec(j, "STATE", hostbuild.StateFailed) != 1 || ts[len(ts)-1] != "ROOTS_RELEASED" ||
			!slices.Contains(ts, "TERMINAL") || j.State() != buildjournal.StateUsable {
			t.Fatalf("records %v state %v", ts, j.State())
		}
		if links := e.createdLinks(j); len(links) != 0 {
			t.Fatalf("roots not released: %v", links)
		}
		r := show(t, e.m, id)
		if r.State != hostbuild.StateFailed || !r.Settled || r.Journal != nil {
			t.Fatalf("%+v %+v", r.Summary, r.Journal)
		}
		if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("the compensating STATE uncertain", func(t *testing.T) {
		e := newEnv(t)
		rule := e.inject("GATE", buildjournal.FaultRecordFsync)
		var stateRules []*faultRule
		e.exec.onRealize = func() {
			// The next STATE is the workflow's STATE FAILED.
			stateRules = append(stateRules, e.inject("STATE", buildjournal.FaultRecordFsync), e.inject("STATE", buildjournal.FaultCleanupTruncate))
		}
		id := startBuild(t, e)
		e.m.Wait()
		rule.hit(t)
		for _, r := range stateRules {
			r.hit(t)
		}
		e.clearFaults()
		j, _ := e.m.journal(id)
		ts := e.fileTypes()
		if slices.Contains(ts, "GATE") || slices.Contains(ts, "TERMINAL") || slices.Contains(ts, "ROOTS_RELEASE_INTENT") ||
			countRec(j, "STATE", hostbuild.StateFailed) != 0 || j.State() != buildjournal.StateRefused {
			t.Fatalf("records %v (in the object: STATE FAILED %d) state %v", ts, countRec(j, "STATE", hostbuild.StateFailed), j.State())
		}
		if len(e.createdLinks(j)) == 0 {
			t.Fatal("roots released after a refused journal")
		}
		if r := show(t, e.m, id); r.Final() || r.Settled {
			t.Fatalf("reported final: %+v", r.Summary)
		}
		e.wantJournalRefused(id)
		if err := e.restartRecover(); err != nil {
			t.Fatal(err)
		}
		r := show(t, e.m, id)
		if r.State != hostbuild.StateFailed || !r.Settled {
			t.Fatalf("after restart: %+v", r.Summary)
		}
		if slices.Contains(e.fileTypes(), "GATE") {
			t.Fatal("GATE after restart")
		}
		if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
			t.Fatalf("after restart: %+v", a)
		}
	})
}

// ADMITTED whose record fsync failed, the cleanup verified: as any
// not-committed ADMITTED (TestNotCommittedAdmitted), Create fails, nothing
// is admitted, admission stays open, and a restart finds nothing to settle.
func TestAdmittedCleanupVerified(t *testing.T) {
	e := newEnv(t)
	rule := e.inject("ADMITTED", buildjournal.FaultRecordFsync)
	_, err := e.m.Create(context.Background(), 1000, nil)
	rule.hit(t)
	e.clearFaults()
	if !errors.Is(err, buildjournal.ErrNotCommitted) || errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("create: %v", err)
	}
	if ts := e.fileTypes(); len(ts) != 1 || ts[0] != "" {
		t.Fatalf("records %q", ts)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("%+v", a)
	}
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("after restart: %+v", a)
	}
}

// G3-C and G3-D at the workflow level: a GATE append that is INDETERMINATE
// (its head.json update and repair failed, or its failed record's cleanup
// could not be verified). hostexec aborts the held client (Nix not
// started: gate_repair_test.go, gate_cleanup_test.go); here, the manager
// adds nothing after it: no STATE FAILED, no TERMINAL, no root release, the
// build not final, admission blocked journal-refused. A restart adopts the
// GATE line once and never realizes again: the build stays for Path B
// classification (busy), its roots kept; a second restart changes nothing.
// (Startup may regenerate record.json: one RECOVERY record-regenerated.)
func TestGateIndeterminateWorkflow(t *testing.T) {
	for name, stages := range map[string][]string{
		"G3-C after-commit":       {buildjournal.FaultAfterCommit},
		"G3-C head+repair":        {buildjournal.FaultHeadRename, buildjournal.FaultRepairRename},
		"G3-D cleanup unverified": {buildjournal.FaultRecordFsync, buildjournal.FaultCleanupTruncate},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			var rules []*faultRule
			for _, s := range stages {
				rules = append(rules, e.inject("GATE", s))
			}
			id := startBuild(t, e)
			e.m.Wait()
			for _, r := range rules {
				r.hit(t)
			}
			e.clearFaults()
			j, _ := e.m.journal(id)
			ts := e.fileTypes()
			inObject := 1 // G3-C: the durable GATE is the caller's INDETERMINATE
			if stages[0] == buildjournal.FaultRecordFsync {
				inObject = 0 // G3-D: never in the object; its line left on disk
			}
			if ts[len(ts)-1] != "GATE" || count(ts, "GATE") != 1 || countRec(j, "GATE", "") != inObject ||
				countRec(j, "STATE", hostbuild.StateFailed) != 0 || slices.Contains(ts, "TERMINAL") ||
				slices.Contains(ts, "ROOTS_RELEASE_INTENT") || j.State() != buildjournal.StateRefused || e.exec.realized != 1 {
				t.Fatalf("records %v (GATE in the object %d) state %v realized %d", ts, countRec(j, "GATE", ""), j.State(), e.exec.realized)
			}
			links := e.createdLinks(j)
			if len(links) == 0 {
				t.Fatal("roots released after an indeterminate GATE")
			}
			if _, err := j.Append("MONITOR", "t", 0, map[string]any{"event": "x"}); !errors.Is(err, buildjournal.ErrJournalRefused) {
				t.Fatalf("append after refusal: %v", err)
			}
			if r := show(t, e.m, id); r.Final() || r.Settled {
				t.Fatalf("reported final: %+v", r.Summary)
			}
			e.wantJournalRefused(id)

			var settled []byte
			for i := range 2 {
				if err := e.restartRecover(); err != nil {
					t.Fatal(err)
				}
				j2, _ := e.m.journal(id)
				ts2 := e.fileTypes()
				// After the adopted GATE, only startup's record.json
				// regeneration (G3-D: record.json predates the line), once.
				var extra []string
				for _, r := range j2.Records()[len(ts):] {
					if r.Type != "RECOVERY" || r.Str("decision") != "record-regenerated" {
						extra = append(extra, r.Type)
					}
				}
				if count(ts2, "GATE") != 1 || ts2[len(ts)-1] != "GATE" || len(ts2) > len(ts)+1 || len(extra) != 0 || countRec(j2, "GATE", "") != 1 ||
					j2.State() != buildjournal.StateUsable || e.headSeq() != int64(len(j2.Records())) || e.exec.realized != 1 {
					t.Fatalf("restart %d: records %v state %v head %d realized %d", i, ts2, j2.State(), e.headSeq(), e.exec.realized)
				}
				if i == 1 && !bytes.Equal(e.journalBytes(), settled) {
					t.Fatal("a second restart changed the journal")
				}
				settled = e.journalBytes()
				for _, l := range links {
					if !exists(l) {
						t.Fatalf("restart %d: root %s released", i, l)
					}
				}
				if r := show(t, e.m, id); r.Final() || r.Settled {
					t.Fatalf("restart %d: reported final: %+v", i, r.Summary)
				}
				if got := admission(t, e.m); got == hostbuild.AdmissionOpen {
					t.Fatalf("restart %d: admission open", i)
				}
			}
		})
	}
}
