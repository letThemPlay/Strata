package hostroots

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 3: a refused journal stops every root effect before it
// happens (no link created or removed, no Nix call, no record), also where
// the effect would rest on a record committed before the refusal (a
// pending release intent); a new journal object (restart) recovers.

// refuseJournal makes j's object refuse appends: a size drift (bytes
// appended behind its back, as a failed write could leave), then an
// append that is REFUSED.
func refuseJournal(t *testing.T, j *buildjournal.Journal) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(j.Dir(), buildjournal.JournalFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":`)
	_ = f.Close()
	if _, err := j.Append("MONITOR", "test", 0, map[string]any{"event": "x"}); !errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("setup: %v", err)
	}
	if j.State() != buildjournal.StateRefused {
		t.Fatalf("setup: %v", j.State())
	}
}

// snapshot is the journal directory's files and the state tree's links.
func snapshot(t *testing.T, dirs ...string) string {
	t.Helper()
	var b bytes.Buffer
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, de os.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // a vanished entry shows as absent
			}
			b.WriteString(p)
			switch {
			case de.Type()&os.ModeSymlink != 0:
				tgt, _ := os.Readlink(p)
				b.WriteString(" -> " + tgt)
			case de.Type().IsRegular():
				data, _ := os.ReadFile(p) //nolint:gosec // the test's own temporary directory
				b.Write(data)
			}
			b.WriteByte('\n')
			return nil
		})
	}
	return b.String()
}

func wantRefused(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("%s: %v, want the journal refusal", what, err)
	}
	var ae *buildjournal.AppendError
	if !errors.As(err, &ae) || ae.Outcome != buildjournal.OutcomeRefused {
		t.Fatalf("%s: %v", what, err)
	}
	if errors.Is(err, ErrRefused) {
		t.Fatalf("%s: a journal refusal reported as an operation refusal (which journals): %v", what, err)
	}
}

func TestRefusedJournalNoRootEffects(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(j.Dir())
	link := e.m.InputLink(id, pA)
	// A committed, pending release intent (the release was interrupted).
	e.append(j, "ROOTS_RELEASE_INTENT", map[string]any{"links": []string{link}})
	// An unresolved input intent (recovery would inspect and settle it).
	e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": e.m.InputLink(id, pB), "path": pB})
	// A temporary link the cleanup would remove (attributable).
	tmp := link + ".tmp-1-1"
	if err := os.Symlink(pA, tmp); err != nil {
		t.Fatal(err)
	}
	refuseJournal(t, j)
	before := snapshot(t, e.state, e.nix.auto)
	calls, queries, validity := e.nix.calls, e.nix.queries, 0
	e.nix.onValidity = func(string) { validity++ }

	_, err := e.m.Release(j, KindInput)
	wantRefused(t, "Release with a pending intent", err)
	_, err = e.m.CleanupTemporary(j)
	wantRefused(t, "CleanupTemporary", err)
	wantRefused(t, "RegisterInput", e.m.RegisterInput(ctx, j, pB))
	_, err = e.m.IntendBuildRoot(j, pA)
	wantRefused(t, "IntendBuildRoot", err)
	_, err = e.m.CompleteBuildRoot(ctx, j, pA)
	wantRefused(t, "CompleteBuildRoot", err)
	_, err = e.m.RegisterOutputRoot(ctx, j, pA, nil)
	wantRefused(t, "RegisterOutputRoot", err)
	_, err = e.m.RecoverRoot(ctx, j, 1000, link, pA)
	if !errors.Is(err, buildjournal.ErrJournalRefused) {
		t.Fatalf("RecoverRoot: %v", err)
	}
	for i := 0; i < 2; i++ { // repeated recovery on the same object
		_, err = e.m.Recover(ctx, j)
		wantRefused(t, "Recover", err)
	}

	if after := snapshot(t, e.state, e.nix.auto); after != before {
		t.Fatalf("a refused journal's operations changed files or links:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if e.nix.calls != calls || e.nix.queries != queries || validity != 0 || !exists(link) || !exists(tmp) {
		t.Fatalf("nix registrations %d→%d, queries %d→%d, validity checks %d; link %v tmp %v",
			calls, e.nix.calls, queries, e.nix.queries, validity, exists(link), exists(tmp))
	}
	e.nix.onValidity = nil
	st, err := e.m.BuildStatus(j)
	if err != nil || !st.JournalRefused || st.JournalCorrupt {
		t.Fatalf("%+v %v", st, err)
	}
	if a := e.admission(j); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalRefused {
		t.Fatalf("%+v", a)
	}

	// A new object (restart): the torn tail is quarantined, the journal
	// usable; recovery completes the pending release.
	j2, _ := e.recover(ctx, j)
	if exists(link) || j2.State() != buildjournal.StateUsable {
		t.Fatalf("after restart: link %v state %v records %s", exists(link), j2.State(), types(j2))
	}
	if st, _ := e.m.BuildStatus(j2); st.JournalRefused {
		t.Fatal("refusal persisted")
	}
}

// A corrupt journal is still "not touched" by recovery (no error), never
// reported refused.
func TestCorruptJournalRecoveryUnchanged(t *testing.T) {
	e := newEnv(t)
	j := e.build()
	if err := os.WriteFile(filepath.Join(j.Dir(), buildjournal.HeadFile), []byte(`{"seq":9,"hash":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	j = e.reopen(j)
	rep, err := e.m.Recover(t.Context(), j)
	if err != nil || rep.Corrupt == "" {
		t.Fatalf("%+v %v", rep, err)
	}
	st, _ := e.m.BuildStatus(j)
	if !st.JournalCorrupt || st.JournalRefused {
		t.Fatalf("%+v", st)
	}
}
