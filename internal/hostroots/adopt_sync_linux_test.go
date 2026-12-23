package hostroots

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 4 follow-up: when the adoption repair's real journal fsync
// fails (the kernel's fsync(2) of the journal descriptor returns an
// error), no root operation proceeds on the unadopted record, head.json
// isn't published, and admission stays blocked (journal-refused).

// failJournalSync re-points the journal descriptor the repair is about to
// fsync at a pipe, so that the real fsync(2) fails (EINVAL).
func failJournalSync(t *testing.T, calls *int) func(*os.File) {
	return func(f *os.File) {
		*calls++
		r, w, err := os.Pipe()
		if err != nil {
			t.Errorf("pipe: %v", err)
			return
		}
		defer func() { _ = r.Close(); _ = w.Close() }()
		if err := syscall.Dup3(int(r.Fd()), int(f.Fd()), syscall.O_CLOEXEC); err != nil {
			t.Errorf("dup3: %v", err)
		}
	}
}

func TestAdoptionJournalSyncFailure(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(j.Dir())
	link := e.m.InputLink(id, pA)
	e.append(j, "ROOTS_RELEASE_INTENT", map[string]any{"links": []string{link}})
	lagHead(t, j)
	d := e.reopen(j)
	if d.State() != buildjournal.StateMetadataDegraded {
		t.Fatal(d.State())
	}
	headPath := filepath.Join(d.Dir(), buildjournal.HeadFile)
	oldHead, err := os.ReadFile(headPath)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	buildjournal.SetRepairSyncHookForTest(d, failJournalSync(t, &calls))
	before := snapshot(t, e.state, e.nix.auto)
	nixCalls, queries := e.nix.calls, e.nix.queries

	_, err = e.m.Release(d, KindInput)
	if err == nil {
		t.Fatal("Release proceeded although the adoption's journal fsync failed")
	}
	wantRefused(t, "Release with a failed journal fsync", err)
	if !errors.Is(err, syscall.EINVAL) || calls != 1 {
		t.Fatalf("not the kernel's fsync error (calls %d): %v", calls, err)
	}
	if got, _ := os.ReadFile(headPath); string(got) != string(oldHead) {
		t.Fatalf("head.json published after a failed journal fsync: %s", got)
	}
	// Every later operation on the object: refused before any effect,
	// without reaching the fsync again.
	_, err = e.m.CleanupTemporary(d)
	wantRefused(t, "CleanupTemporary", err)
	wantRefused(t, "RegisterInput", e.m.RegisterInput(ctx, d, pB))
	_, err = e.m.RecoverRoot(ctx, d, 1000, link, pA)
	wantRefused(t, "RecoverRoot", err)
	_, err = e.m.Recover(ctx, d)
	wantRefused(t, "Recover", err)
	if after := snapshot(t, e.state, e.nix.auto); after != before {
		t.Fatalf("operations after a failed journal fsync changed files or links:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if calls != 1 || e.nix.calls != nixCalls || e.nix.queries != queries || !exists(link) || d.State() != buildjournal.StateRefused {
		t.Fatalf("fsync %d nix %d→%d %d→%d link %v state %v", calls, nixCalls, e.nix.calls, queries, e.nix.queries, exists(link), d.State())
	}
	st, err := e.m.BuildStatus(d)
	if err != nil || !st.JournalRefused || st.JournalDegraded {
		t.Fatalf("%+v %v", st, err)
	}
	if a := e.admission(d); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalRefused {
		t.Fatalf("%+v", a)
	}

	// A new object adopts the record and completes the release once.
	d2 := e.reopen(d)
	if _, err := e.m.Release(d2, KindInput); err != nil {
		t.Fatal(err)
	}
	if exists(link) || d2.State() != buildjournal.StateUsable || strings.Count(types(d2), "ROOTS_RELEASE_INTENT") != 1 {
		t.Fatalf("link %v state %v records %s", exists(link), d2.State(), types(d2))
	}
}
