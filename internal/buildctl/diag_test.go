package buildctl

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// 5b-8a final hardening: a root release that can't journal is reported
// (rootReleaseDiagnostic) with its condition and guidance; nothing
// reports completion, no root is removed beyond what the journaled intent
// permits, startup recovery completes it, and admission is unchanged.

// breakJournal makes the journal refuse further appends: a torn record
// (no LF) makes the file larger than the journal expects, as a failed
// write would; at the next start the tail is quarantined.
func breakJournal(t *testing.T, j *buildjournal.Journal) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(j.Dir(), buildjournal.JournalFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":`)
	_ = f.Close()
}

func createdInputs(t *testing.T, e *env, j *buildjournal.Journal) []string {
	t.Helper()
	rep, err := e.roots.Status(j)
	if err != nil {
		t.Fatal(err)
	}
	var links []string
	for _, r := range rep.Roots {
		if r.Kind == hostroots.KindInput && r.State == "created" {
			links = append(links, r.Link)
		}
	}
	return links
}

// A. The intent can't be journaled: failed; no root removed.
func TestReleaseIntentWriteFails(t *testing.T) {
	e := newEnv(t)
	var links []string
	e.exec.beforeRelease = func(j *buildjournal.Journal) {
		links = createdInputs(t, e, j)
		breakJournal(t, j)
	}
	id := startBuild(t, e)
	e.m.Wait()
	r := show(t, e.m, id)
	d := r.RootReleaseDiagnostic
	if r.State != hostbuild.StateSucceeded || r.RootRelease != RootReleasePending || r.Settled || d == nil ||
		d.Condition != ReleaseFailed || d.InProgress || d.IntentJournaled || !strings.Contains(d.Error, "journal") ||
		!strings.Contains(d.Guidance, "No root was removed") && !strings.Contains(d.Guidance, "no root was removed") {
		t.Fatalf("%+v %+v", r.Summary, d)
	}
	for _, l := range links {
		if !exists(l) {
			t.Fatalf("%s removed", l)
		}
	}
	// R-S slice 3: the broken journal (a size drift) refuses the object:
	// admission is blocked journal-refused (it was open before slice 3,
	// the build being terminal), until a restart.
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalRefused || a.BlockingBuild != id {
		t.Fatalf("admission %+v", a)
	}
	// The list reports the same; record.json never holds the diagnostic.
	if l, _, _ := e.m.List(10, ""); l[0].RootReleaseDiagnostic == nil || l[0].RootReleaseDiagnostic.Condition != ReleaseFailed {
		t.Fatalf("list %+v", l[0])
	}
	j, _ := e.m.journal(id)
	if b, _ := os.ReadFile(filepath.Join(j.Dir(), RecordFile)); strings.Contains(string(b), "rootReleaseDiagnostic") {
		t.Fatal("diagnostic in record.json")
	}
	// C. Restart: the torn tail is quarantined, recovery releases.
	restart(t, e)
	r = show(t, e.m, id)
	j, _ = e.m.journal(id)
	if r.RootRelease != RootReleaseComplete || !r.Settled || r.RootReleaseDiagnostic != nil ||
		count(types(j), "ROOTS_RELEASE_INTENT") != 1 || count(types(j), "ROOTS_RELEASED") != 1 {
		t.Fatalf("after restart %+v %v", r.Summary, types(j))
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen || j.State() != buildjournal.StateUsable {
		t.Fatalf("after restart: admission %+v journal %v", a, j.State())
	}
}

// B. The intent is journaled and the links removed, but ROOTS_RELEASED
// can't be journaled: uncertain (never complete); recovery completes the
// same intent once.
func TestReleaseCompletionWriteFails(t *testing.T) {
	e := newEnv(t)
	var links []string
	e.exec.beforeRelease = func(j *buildjournal.Journal) {
		links = createdInputs(t, e, j)
		if _, err := j.Append("ROOTS_RELEASE_INTENT", "release", 0, map[string]any{"links": links}); err != nil {
			t.Error(err)
		}
		for _, l := range links {
			_ = os.Remove(l)
		}
		breakJournal(t, j) // Release then unlinks (absent: done) and fails to journal ROOTS_RELEASED
	}
	id := startBuild(t, e)
	e.m.Wait()
	r := show(t, e.m, id)
	d := r.RootReleaseDiagnostic
	if r.RootRelease != RootReleasePending || r.Settled || d == nil || d.Condition != ReleaseUncertain || !d.IntentJournaled || d.Error == "" {
		t.Fatalf("%+v %+v", r.Summary, d)
	}
	restart(t, e)
	r = show(t, e.m, id)
	j, _ := e.m.journal(id)
	if r.RootRelease != RootReleaseComplete || count(types(j), "ROOTS_RELEASE_INTENT") != 1 || count(types(j), "ROOTS_RELEASED") != 1 {
		t.Fatalf("after restart %+v %v", r.Summary, types(j))
	}
	for _, l := range links {
		if exists(l) {
			t.Fatalf("%s back", l)
		}
	}
}

// Conditions without an error: running (paused), awaiting-recovery
// (stopped before the release), uncertain (stopped after the intent).
func TestReleaseDiagnosticConditions(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		e := newEnv(t)
		reached, proceed := make(chan struct{}), make(chan struct{})
		e.exec.beforeRelease = func(*buildjournal.Journal) { close(reached); <-proceed }
		id := startBuild(t, e)
		<-reached
		if d := show(t, e.m, id).RootReleaseDiagnostic; d == nil || d.Condition != ReleaseRunning || !d.InProgress {
			t.Fatalf("%+v", d)
		}
		close(proceed)
		e.m.Wait()
		if r := show(t, e.m, id); r.RootReleaseDiagnostic != nil || r.RootRelease != RootReleaseComplete {
			t.Fatalf("%+v", r.Summary)
		}
	})
	t.Run("awaiting-recovery", func(t *testing.T) {
		e := newEnv(t)
		e.exec.beforeRelease = func(*buildjournal.Journal) { runtime.Goexit() }
		id := startBuild(t, e)
		e.m.Wait()
		if d := show(t, e.m, id).RootReleaseDiagnostic; d == nil || d.Condition != ReleaseAwaitingRecovery || d.Error != "" {
			t.Fatalf("%+v", d)
		}
	})
	t.Run("uncertain", func(t *testing.T) {
		e := newEnv(t)
		e.exec.beforeRelease = func(j *buildjournal.Journal) {
			_, _ = j.Append("ROOTS_RELEASE_INTENT", "release", 0, map[string]any{"links": createdInputs(t, e, j)})
			runtime.Goexit()
		}
		id := startBuild(t, e)
		e.m.Wait()
		if d := show(t, e.m, id).RootReleaseDiagnostic; d == nil || d.Condition != ReleaseUncertain || !d.IntentJournaled {
			t.Fatalf("%+v", d)
		}
	})
}

// D6: RESOLUTION is durable, its release can't be journaled: reported;
// admission stays blocked (resolution-release-pending) until recovery
// completes the release.
func TestResolutionReleaseWriteFails(t *testing.T) {
	e := newEnv(t)
	_, id := uncertainBuild(t, e)
	e.exec.establish = true
	e.exec.beforeRelease = func(j *buildjournal.Journal) { breakJournal(t, j) }
	if _, err := e.m.Resolve(context.Background(), id, 1000); err == nil {
		t.Fatal("release error not reported")
	}
	r := show(t, e.m, id)
	if d := r.RootReleaseDiagnostic; !r.Resolved || r.RootRelease != RootReleasePending || r.Settled || d == nil || d.Condition != ReleaseFailed {
		t.Fatalf("%+v %+v", r.Summary, d)
	}
	// R-S slice 3: blocked journal-refused (the size drift refused the
	// object), before slice 3 resolution-release-pending; both blocked.
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalRefused {
		t.Fatalf("%+v", a)
	}
	e.exec.beforeRelease = nil
	restart(t, e)
	if r := show(t, e.m, id); r.RootRelease != RootReleaseComplete || r.RootReleaseDiagnostic != nil {
		t.Fatalf("%+v", r.Summary)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("%+v", a)
	}
}

// TestDiagnoseReads: the condition from the live state read before and
// after the snapshot. An operation running at either read, or one that
// started or ended between them (its generation moved), makes the
// snapshot possibly mid-operation: running, never a stuck condition.
func TestDiagnoseReads(t *testing.T) {
	pending := Summary{RootRelease: RootReleasePending, pendingIntent: true}
	for _, tc := range []struct {
		name          string
		before, after live
		want          string
	}{
		{"idle at both reads, nothing in between", live{gen: 2}, live{gen: 2}, ReleaseUncertain},
		{"running at the first read", live{active: 1, gen: 1}, live{gen: 2}, ReleaseRunning},
		{"running at the second read", live{gen: 2}, live{active: 1, gen: 3}, ReleaseRunning},
		{"started and ended between the reads", live{gen: 2}, live{gen: 4}, ReleaseRunning},
		{"error, idle, no intent", live{gen: 2}, live{gen: 2, err: "x"}, ReleaseFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := pending
			if tc.want == ReleaseFailed {
				s.pendingIntent = false
			}
			diagnose(&s, tc.before, tc.after)
			if s.RootReleaseDiagnostic == nil || s.RootReleaseDiagnostic.Condition != tc.want {
				t.Fatalf("%+v", s.RootReleaseDiagnostic)
			}
		})
	}
	for _, rel := range []string{"", RootReleaseComplete, RootReleaseWithheld} {
		s := Summary{RootRelease: rel}
		if diagnose(&s, live{}, live{err: "x"}); s.RootReleaseDiagnostic != nil {
			t.Fatalf("%q: diagnostic %+v", rel, s.RootReleaseDiagnostic)
		}
	}
}
