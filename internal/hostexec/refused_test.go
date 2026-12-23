package hostexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
)

// R-S slice 3: the ROOT_INTENT outcome decides whether Realize's failure
// is a precondition refusal (NOT_COMMITTED: nothing written, the workflow
// may record FAILED) or a journal failure (INDETERMINATE or REFUSED: no
// compensating record; the classification kept through the wrapping).
func TestRealizeRootIntentOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stage     string
		outcome   buildjournal.Outcome
		precond   bool
		sentinels []error
	}{
		{"not committed", buildjournal.FaultBeforeWrite, buildjournal.OutcomeNotCommitted, true, []error{buildjournal.ErrNotCommitted}},
		{"indeterminate", buildjournal.FaultAfterCommit, buildjournal.OutcomeIndeterminate, false, []error{buildjournal.ErrIndeterminate, buildjournal.ErrJournalRefused}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, buildStream(topDrv), 0)
			dir := e.j.Dir()
			restore := buildjournal.SetAppendFaultForTest(func(d, typ, s string) error {
				if d == dir && typ == "ROOT_INTENT" && s == tc.stage {
					return errors.New("injected")
				}
				return nil
			})
			defer restore()
			_, err := e.x.Realize(context.Background(), e.j, e.plan)
			if errors.Is(err, ErrPrecondition) != tc.precond {
				t.Fatalf("precondition %v, want %v: %v", errors.Is(err, ErrPrecondition), tc.precond, err)
			}
			if o, ok := buildjournal.OutcomeOf(err); !ok || o != tc.outcome {
				t.Fatalf("outcome %v %v: %v", o, ok, err)
			}
			for _, s := range tc.sentinels {
				if !errors.Is(err, s) {
					t.Fatalf("not %v: %v", s, err)
				}
			}
			if e.nix.started != 0 || len(after(e.j, "GATE")) != 0 {
				t.Fatalf("Nix started (%d) or gated: %v", e.nix.started, types(e.j))
			}
		})
	}
}

func refuse(t *testing.T, j *buildjournal.Journal) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(j.Dir(), buildjournal.JournalFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":`)
	_ = f.Close()
	if _, err := j.Append("MONITOR", "t", 0, map[string]any{"event": "x"}); !errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("setup: %v", err)
	}
}

// A refused journal: Realize, Resolve and Recover stop before any effect
// (no Nix start, no record), and none is a precondition refusal.
func TestRefusedJournalExecutor(t *testing.T) {
	e := newEnv(t, buildStream(topDrv), 0)
	refuse(t, e.j)
	data, _ := os.ReadFile(filepath.Join(e.j.Dir(), buildjournal.JournalFile))
	n := len(e.j.Records())
	_, err := e.x.Realize(context.Background(), e.j, e.plan)
	if !errors.Is(err, buildjournal.ErrJournalRefused) || errors.Is(err, ErrPrecondition) {
		t.Fatalf("Realize: %v", err)
	}
	_, err = e.x.Resolve(context.Background(), e.j, e.plan, 1000)
	var re *ResolveError
	if !errors.Is(err, buildjournal.ErrJournalRefused) || errors.As(err, &re) {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := e.x.Recover(e.j); !errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("Recover: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(e.j.Dir(), buildjournal.JournalFile))
	if string(after) != string(data) || len(e.j.Records()) != n || e.nix.started != 0 || len(e.roots.released) != 0 {
		t.Fatalf("effects: records %d→%d started %d released %v", n, len(e.j.Records()), e.nix.started, e.roots.released)
	}
}
