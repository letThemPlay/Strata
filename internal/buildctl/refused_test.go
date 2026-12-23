package buildctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// R-S slice 3: an INDETERMINATE (or REFUSED) append refuses the build's
// journal object for the rest of the process. No compensating record
// follows (no STATE FAILED, no TERMINAL, no root release), nothing acts on
// the indeterminate record, admission is blocked journal-refused whatever
// the state, and the refusal is visible in the API view but never in
// record.json. A restart recovers the build from its files.

func (e *env) wantJournalRefused(id string) {
	e.t.Helper()
	a, err := e.m.Admission()
	if err != nil || a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalRefused || a.BlockingBuild != id {
		e.t.Fatalf("admission %+v %v", a, err)
	}
	if _, err := e.m.Create(context.Background(), 1000, nil); codeOf(err) != hostbuild.RefusalOrphanBuild {
		e.t.Fatalf("create while refused: %v", err)
	}
	r, err := e.m.Show(id)
	if err != nil || r.Journal == nil || r.Journal.State != "refused" || r.Journal.Reason == "" {
		e.t.Fatalf("show: %+v %v", r.Journal, err)
	}
	l, _, err := e.m.List(10, "")
	if err != nil || len(l) == 0 || l[0].ID != id || l[0].Journal == nil || l[0].Journal.State != "refused" {
		e.t.Fatalf("list: %+v %v", l, err)
	}
	j, _ := e.m.journal(id)
	if b, err := os.ReadFile(filepath.Join(j.Dir(), RecordFile)); err == nil && (strings.Contains(string(b), `"journal"`) || strings.Contains(string(b), "refused")) {
		e.t.Fatalf("refusal persisted in record.json: %s", b)
	}
}

// createdLinks is the build's created (unreleased) root links on disk.
func (e *env) createdLinks(j *buildjournal.Journal) []string {
	e.t.Helper()
	rep, err := e.roots.Status(j)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, r := range rep.Roots {
		if r.State == "created" {
			if !exists(r.Link) {
				e.t.Fatalf("created root %s missing", r.Link)
			}
			out = append(out, r.Link)
		}
	}
	return out
}

func TestRefusedWorkflowNoCompensatingRecord(t *testing.T) {
	for _, typ := range []string{"STATE", "PLAN", "ROOT_INTENT", "ROOT_CREATED", "DRYRUN", "FINAL_CHECK"} {
		t.Run(typ, func(t *testing.T) {
			e := newEnv(t)
			rule := e.inject(typ, buildjournal.FaultAfterCommit)
			id := startBuild(t, e)
			e.m.Wait()
			rule.hit(t)
			e.clearFaults()
			j, _ := e.m.journal(id)
			ts := e.fileTypes()
			if ts[len(ts)-1] != typ || countRec(j, "STATE", hostbuild.StateFailed) != 0 || slices.Contains(ts, "TERMINAL") ||
				slices.Contains(ts, "ROOTS_RELEASE_INTENT") || e.exec.realized != 0 {
				t.Fatalf("records after the indeterminate %s: %v (realized %d)", typ, ts, e.exec.realized)
			}
			links := e.createdLinks(j) // still on disk: nothing released
			if j.State() != buildjournal.StateRefused {
				t.Fatalf("journal %v", j.State())
			}
			e.wantJournalRefused(id)
			if r := show(t, e.m, id); r.Settled || r.Final() {
				t.Fatalf("%+v", r.Summary)
			}

			// Restart: a new journal object; recovery settles the build
			// from its files (FAILED interrupted-before-build); open.
			if err := e.restartRecover(); err != nil {
				t.Fatal(err)
			}
			j2, _ := e.m.journal(id)
			r := show(t, e.m, id)
			if j2.State() == buildjournal.StateRefused || r.Journal != nil && r.Journal.State == "refused" ||
				r.State != hostbuild.StateFailed || !r.Settled {
				t.Fatalf("after restart: %v %+v %+v", j2.State(), r.Journal, r.Summary)
			}
			for _, l := range links {
				if exists(l) {
					t.Errorf("after restart: %s not released", l)
				}
			}
			if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Fatalf("after restart: %+v", a)
			}
		})
	}
}

// ADMITTED indeterminate: the build stays known (admission blocked
// journal-refused), no workflow runs.
func TestRefusedAdmitted(t *testing.T) {
	e := newEnv(t)
	rule := e.inject("ADMITTED", buildjournal.FaultAfterCommit)
	_, err := e.m.Create(context.Background(), 1000, nil)
	rule.hit(t)
	e.clearFaults()
	if !errors.Is(err, buildjournal.ErrIndeterminate) {
		t.Fatalf("create: %v", err)
	}
	e.m.Wait()
	if ts := e.fileTypes(); !slices.Equal(ts, []string{"ADMITTED"}) {
		t.Fatalf("records %v", ts)
	}
	id := filepath.Base(filepath.Dir(e.journalPath()))
	e.wantJournalRefused(id)
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("after restart: %+v", a)
	}
}

// ADMITTED not committed: nothing written; the build isn't tracked.
func TestNotCommittedAdmitted(t *testing.T) {
	e := newEnv(t)
	rule := e.inject("ADMITTED", buildjournal.FaultBeforeWrite)
	_, err := e.m.Create(context.Background(), 1000, nil)
	rule.hit(t)
	e.clearFaults()
	if !errors.Is(err, buildjournal.ErrNotCommitted) || errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("create: %v", err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("%+v", a)
	}
}

// A no-op build whose TERMINAL commit is indeterminate (durable, head.json
// not updated): retention never counts it (no older root is released on
// its account), it is never the last SUCCEEDED build, recover-root refuses
// with nothing written, and nothing more is appended for it.
func TestRefusedRetentionAndRecoverRoot(t *testing.T) {
	e := newEnv(t)
	var rs []Record
	for range Retain {
		rs = append(rs, e.noopBuild())
	}
	oldest := e.roots.BuildLink(rs[0].ID)
	e.nix.setValid(topOut, true)
	var rule *faultRule
	e.m.hook = func(p string) {
		if p == "noop-after-state" {
			rule = e.inject("TERMINAL", buildjournal.FaultAfterCommit)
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
	if j.State() != buildjournal.StateRefused || countRec(j, "TERMINAL", "") != 1 {
		t.Fatalf("setup: %v %v", j.State(), types(j))
	}
	data, _ := os.ReadFile(filepath.Join(j.Dir(), buildjournal.JournalFile))

	e.m.retention() // a later pass (e.g. another build's)
	if !exists(oldest) {
		t.Fatal("retention released the oldest root on account of an indeterminate outcome")
	}
	if st := e.m.Status(); st.LastSucceeded == nil || st.LastSucceeded.ID != rs[len(rs)-1].ID {
		t.Fatalf("last succeeded %+v", st.LastSucceeded)
	}
	_, err = e.m.RecoverRoot(context.Background(), s.ID, 1000)
	notEligible(t, err, "journal-refused")
	after, _ := os.ReadFile(filepath.Join(j.Dir(), buildjournal.JournalFile))
	if string(after) != string(data) {
		t.Fatal("records appended to a refused journal")
	}
	if links := e.createdLinks(j); !slices.ContainsFunc(links, func(l string) bool { return strings.Contains(l, "/inputs/") }) {
		t.Fatalf("input roots released after an indeterminate TERMINAL: %v", links)
	}
	e.wantJournalRefused(s.ID)

	// Restart: the durable TERMINAL is accepted (head one behind), the
	// release completes, retention then counts the build.
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	r := show(t, e.m, s.ID)
	if r.State != hostbuild.StateSucceeded || !r.Settled || r.Journal != nil {
		t.Fatalf("after restart: %+v %+v", r.Summary, r.Journal)
	}
	if exists(oldest) {
		t.Fatal("after restart: retention didn't release the oldest root")
	}
	for _, rr := range r.RootReports {
		if rr.Kind == hostroots.KindInput && rr.State != "released" {
			t.Fatalf("after restart: %+v", rr)
		}
	}
}

// protect keeps a refusal's classification (%w): a refused journal is a
// journal failure, never a refused-input-unprotected refusal.
func TestProtectKeepsRefusal(t *testing.T) {
	e := newEnv(t)
	rule := e.inject("ROOT_INTENT", buildjournal.FaultAfterCommit)
	id := startBuild(t, e)
	e.m.Wait()
	rule.hit(t)
	e.clearFaults()
	j, _ := e.m.journal(id)
	plan, err := loadPlan(j)
	if err != nil || len(plan.Frontier) == 0 {
		t.Fatalf("setup: %v", err)
	}
	err = e.m.protect(context.Background(), j, plan)
	if !errors.Is(err, buildjournal.ErrJournalRefused) || codeOf(err) != "" {
		t.Fatalf("protect: %v (code %q)", err, codeOf(err))
	}
}
