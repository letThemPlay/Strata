package hostroots

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 4: no root effect rests on a record beyond head.json that
// isn't adopted. Every root operation repairs head.json first (RepairHead);
// a failed repair refuses the journal and the operation, with no link,
// Nix call or record; a metadata-degraded journal blocks admission.

// lagHead makes head.json name the next-to-last record.
func lagHead(t *testing.T, j *buildjournal.Journal) {
	t.Helper()
	recs := j.Records()
	r := recs[len(recs)-2]
	if err := os.WriteFile(filepath.Join(j.Dir(), buildjournal.HeadFile), []byte(fmt.Sprintf(`{"seq":%d,"hash":%q}`, r.Seq, r.Hash)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDegradedJournalRootEffects(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(j.Dir())
	link := e.m.InputLink(id, pA)
	// A committed release intent beyond head.json (a crash after its
	// fsync, before its head update): the release would unlink on it
	// without a new record.
	e.append(j, "ROOTS_RELEASE_INTENT", map[string]any{"links": []string{link}})
	lagHead(t, j)
	d := e.reopen(j)
	if d.State() != buildjournal.StateMetadataDegraded {
		t.Fatal(d.State())
	}
	st, err := e.m.BuildStatus(d)
	if err != nil || !st.JournalDegraded || st.JournalRefused {
		t.Fatalf("%+v %v", st, err)
	}
	if a := e.admission(d); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalDegraded {
		t.Fatalf("%+v", a)
	}

	// The repair fails: every root operation refused before any effect.
	restore := buildjournal.SetAppendFaultForTest(func(dir, _, s string) error {
		if dir == d.Dir() && strings.HasPrefix(s, "repair-") {
			return errors.New("injected")
		}
		return nil
	})
	before := snapshot(t, e.state, e.nix.auto)
	calls, queries := e.nix.calls, e.nix.queries
	_, err = e.m.Release(d, KindInput)
	wantRefused(t, "Release with an unadopted intent", err)
	_, err = e.m.CleanupTemporary(d)
	wantRefused(t, "CleanupTemporary", err)
	wantRefused(t, "RegisterInput", e.m.RegisterInput(ctx, d, pB))
	_, err = e.m.RecoverRoot(ctx, d, 1000, link, pA)
	wantRefused(t, "RecoverRoot", err)
	_, err = e.m.Recover(ctx, d)
	wantRefused(t, "Recover", err)
	restore()
	if after := snapshot(t, e.state, e.nix.auto); after != before {
		t.Fatalf("a failed repair's operations changed files or links:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if e.nix.calls != calls || e.nix.queries != queries || !exists(link) || d.State() != buildjournal.StateRefused {
		t.Fatalf("nix %d→%d %d→%d link %v state %v", calls, e.nix.calls, queries, e.nix.queries, exists(link), d.State())
	}

	// A new object: the release repairs head.json first, then completes
	// on the adopted intent (no second intent).
	d2 := e.reopen(d)
	if d2.State() != buildjournal.StateMetadataDegraded {
		t.Fatal(d2.State())
	}
	if _, err := e.m.Release(d2, KindInput); err != nil {
		t.Fatal(err)
	}
	if exists(link) || d2.State() != buildjournal.StateUsable || strings.Count(types(d2), "ROOTS_RELEASE_INTENT") != 1 || !strings.HasSuffix(types(d2), "ROOTS_RELEASED") {
		t.Fatalf("link %v state %v records %s", exists(link), d2.State(), types(d2))
	}
	if a := e.admission(d2); a.State == hostbuild.AdmissionBlocked && a.Reason == hostbuild.ReasonJournalDegraded {
		t.Fatalf("%+v", a)
	}
}
