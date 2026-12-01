//go:build linux && (amd64 || arm64)

package buildctl

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

func (e *env) noopBuild() Record {
	e.t.Helper()
	e.nix.setValid(topOut, true)
	_, r := e.build()
	if r.Outcome != hostbuild.OutcomeAlreadyPresent {
		e.t.Fatalf("%+v", r.Summary)
	}
	return r
}

func notEligible(t *testing.T, err error, want string) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) || r.Code != CodeNotEligible || !strings.Contains(r.Reason, want) {
		t.Fatalf("want not-eligible %q, got %v", want, err)
	}
}

func TestRecoverRootManager(t *testing.T) {
	t.Run("valid root: 200 changed false, nothing journaled", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		j, _ := e.m.journal(r.ID)
		n := len(j.Records())
		res, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		if err != nil || res.Changed || !res.Root.Verified || len(j.Records()) != n {
			t.Fatalf("%+v %v %v", res, err, types(j)[n:])
		}
	})
	t.Run("link removed outside Strata: recreated, verified", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		link := e.roots.BuildLink(r.ID)
		_ = os.Remove(link)
		e.m = e.manager()
		if err := e.m.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		if exists(link) {
			t.Fatal("startup recreated a missing link")
		}
		res, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		if err != nil || !res.Changed || !res.Root.Verified {
			t.Fatalf("%+v %v", res, err)
		}
		if tg, _ := os.Readlink(link); tg != topOut {
			t.Fatal(tg)
		}
		rec, _ := e.m.Show(r.ID)
		if rec.State != hostbuild.StateSucceeded || rec.Outcome != hostbuild.OutcomeAlreadyPresent {
			t.Fatal("recover-root changed the outcome")
		}
	})
	t.Run("RS4: unresolved intent → not-eligible naming it, nothing changed", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		j, _ := e.m.journal(r.ID)
		_ = os.Remove(e.roots.BuildLink(r.ID))
		unresolvedLink := e.roots.InputLink(r.ID, depOut)
		if _, err := j.Append("ROOT_INTENT", "test", 0, map[string]any{"kind": hostroots.KindInput, "link": unresolvedLink, "path": depOut}); err != nil {
			t.Fatal(err)
		}
		e.m.materialize(j)
		before := e.nix.registers
		_, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		notEligible(t, err, "root registration unresolved: "+unresolvedLink)
		if e.nix.registers != before || exists(e.roots.BuildLink(r.ID)) {
			t.Fatal("something was registered")
		}
		if ts := types(j); ts[len(ts)-1] != "ROOT_RECOVERY_REFUSED" {
			t.Fatal(ts)
		}
	})
	t.Run("RS4 in its natural state: a FAILED build with an unresolved intent names the intent", func(t *testing.T) {
		e := newEnv(t)
		e.nix.hooks["register"] = func() { e.nix.mu.Lock(); e.nix.inv = inv2; e.nix.mu.Unlock() }
		j, r := e.build()
		failedWith(t, r, hostbuild.RefusedConfiguration)
		_, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		notEligible(t, err, "root registration unresolved")
		if exists(e.roots.BuildLink(r.ID)) || !strings.Contains(strings.Join(types(j), " "), "ROOT_INTENT") {
			t.Fatal("changed")
		}
	})
	t.Run("not SUCCEEDED → not-eligible", func(t *testing.T) {
		e := newEnv(t)
		e.nix.regFail = true
		_, r := e.build()
		_, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		notEligible(t, err, "not SUCCEEDED")
	})
	t.Run("output collected → not-eligible (5), never re-rooted", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		_ = os.Remove(e.roots.BuildLink(r.ID))
		e.nix.setValid(topOut, false)
		before := e.nix.registers
		_, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		notEligible(t, err, "5:")
		if e.nix.registers != before {
			t.Fatal("re-rooted")
		}
	})
	t.Run("the target isn't synchronized (after a restart): still eligible", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		_ = os.Remove(e.roots.BuildLink(r.ID))
		e.src.hooks["target"] = func() { panic("recover-root must not depend on the current target") }
		if res, err := e.m.RecoverRoot(t.Context(), r.ID, 1000); err != nil || !res.Changed {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("record.json differs from the replay → not-eligible (1)", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		j, _ := e.m.journal(r.ID)
		_ = os.WriteFile(filepath.Join(j.Dir(), RecordFile), []byte("{}\n"), 0o600)
		_, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		notEligible(t, err, "1: record.json")
	})
	t.Run("stale build identity: the registration's node is not this controller's (3)", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		e.m.Node = "hv-02"
		_, err := e.m.RecoverRoot(t.Context(), r.ID, 1000)
		notEligible(t, err, "3:")
	})
	t.Run("retention: the 4th most recent SUCCEEDED build's root is released; recover-root refuses it", func(t *testing.T) {
		e := newEnv(t)
		var rs []Record
		for range 4 {
			rs = append(rs, e.noopBuild())
		}
		oldest, _ := e.m.Show(rs[0].ID)
		var states []string
		for _, rr := range oldest.RootReports {
			if rr.Kind == hostroots.KindOutput {
				states = append(states, rr.State)
			}
		}
		if !slices.Equal(states, []string{"released"}) || exists(e.roots.BuildLink(rs[0].ID)) {
			t.Fatalf("oldest %v", states)
		}
		for _, r := range rs[1:] {
			if !exists(e.roots.BuildLink(r.ID)) {
				t.Errorf("%s: retained root removed", r.ID)
			}
		}
		_, err := e.m.RecoverRoot(t.Context(), rs[0].ID, 1000)
		notEligible(t, err, "6:")
	})
}

func TestRecordRegeneratedAtStartup(t *testing.T) {
	e := newEnv(t)
	j, r := e.build()
	path := filepath.Join(j.Dir(), RecordFile)
	_ = os.WriteFile(path, []byte(`{"state":"SUCCEEDED","tampered":true}`), 0o600)
	e.m = e.manager()
	if err := e.m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	j2, _ := e.m.journal(r.ID)
	if !e.m.recordCurrent(j2) {
		t.Fatal("record.json not regenerated")
	}
	var found bool
	for _, rec := range j2.Records() {
		if rec.Type == "RECOVERY" && rec.Str("decision") == "record-regenerated" {
			found = true
		}
	}
	if !found {
		t.Fatal(types(j2))
	}
	// Deleted: regenerated without a record of a difference.
	_ = os.Remove(path)
	e.m = e.manager()
	_ = e.m.Recover(t.Context())
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestListAndStatus(t *testing.T) {
	e := newEnv(t)
	_, a := e.build()
	e.nix.setValid(topOut, true)
	_, b := e.build()
	list, next, err := e.m.List(1, "")
	if err != nil || len(list) != 1 || list[0].ID != b.ID || next != b.ID {
		t.Fatalf("%+v %s %v", list, next, err)
	}
	list, next, _ = e.m.List(10, next)
	if len(list) != 1 || list[0].ID != a.ID || next != "" {
		t.Fatalf("%+v %s", list, next)
	}
	st := e.m.Status()
	if st.Current == nil || st.Current.ID != b.ID || st.LastSucceeded == nil || st.Admission.State != hostbuild.AdmissionOpen {
		t.Fatalf("%+v", st)
	}
	if _, _, err := e.m.List(0, ""); err == nil {
		t.Error("limit 0 accepted")
	}
}
