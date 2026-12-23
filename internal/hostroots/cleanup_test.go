package hostroots

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 5a: a root release whose intent append fails at its record
// fsync. A verified cleanup (NOT_COMMITTED): no link is removed, the
// journal stays usable, and a later release completes. An uncertain cleanup
// (INDETERMINATE): no link removed, the journal refused, every root
// operation refused before any effect, admission blocked journal-refused.
func TestReleaseIntentFailedAppend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stages  []string
		outcome buildjournal.Outcome
	}{
		{"cleanup verified", []string{buildjournal.FaultRecordFsync}, buildjournal.OutcomeNotCommitted},
		{"cleanup uncertain", []string{buildjournal.FaultRecordFsync, buildjournal.FaultQuarantineDirSync}, buildjournal.OutcomeIndeterminate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			e := newEnv(t)
			j := e.build()
			if err := e.m.RegisterInput(ctx, j, pA); err != nil {
				t.Fatal(err)
			}
			link := e.m.InputLink(filepath.Base(j.Dir()), pA)
			if !exists(link) {
				t.Fatalf("setup: %s", link)
			}
			left := map[string]int{}
			for _, s := range tc.stages {
				left[s] = 1
			}
			restore := buildjournal.SetAppendFaultForTest(func(dir, typ, s string) error {
				if dir == j.Dir() && typ == "ROOTS_RELEASE_INTENT" && left[s] > 0 {
					left[s]--
					return errors.New("injected")
				}
				return nil
			})
			defer restore()
			nixCalls := e.nix.calls
			_, err := e.m.Release(j, KindInput)
			if o, ok := buildjournal.OutcomeOf(err); !ok || o != tc.outcome {
				t.Fatalf("outcome %v %v: %v", o, ok, err)
			}
			if !exists(link) || strings.Contains(types(j), "ROOTS_RELEASE_INTENT") || e.nix.calls != nixCalls {
				t.Fatalf("link %v records %s", exists(link), types(j))
			}
			if tc.outcome == buildjournal.OutcomeNotCommitted {
				if j.State() != buildjournal.StateUsable {
					t.Fatal(j.State())
				}
				if _, err := e.m.Release(j, KindInput); err != nil || exists(link) || strings.Count(types(j), "ROOTS_RELEASE_INTENT") != 1 {
					t.Fatalf("retry: %v link %v %s", err, exists(link), types(j))
				}
				return
			}
			before := snapshot(t, e.state, e.nix.auto)
			_, err = e.m.Release(j, KindInput)
			wantRefused(t, "Release", err)
			wantRefused(t, "RegisterInput", e.m.RegisterInput(ctx, j, pB))
			_, err = e.m.CleanupTemporary(j)
			wantRefused(t, "CleanupTemporary", err)
			if after := snapshot(t, e.state, e.nix.auto); after != before || !exists(link) {
				t.Fatal("a refused journal's root operations changed files or links")
			}
			st, err := e.m.BuildStatus(j)
			if err != nil || !st.JournalRefused {
				t.Fatalf("%+v %v", st, err)
			}
			if a := e.admission(j); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalRefused {
				t.Fatalf("%+v", a)
			}
		})
	}
}
