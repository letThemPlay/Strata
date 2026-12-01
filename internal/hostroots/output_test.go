//go:build linux && (amd64 || arm64)

package hostroots

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
)

// 5b-7: the no-op output root (§11.8), attestation around registration
// (N53) and recover-root (§11.6).

// attestation is a switchable daemon invocation.
type attestation struct {
	inv string
	err error
	// changeOnCall, if > 0, changes the invocation on that call.
	changeOnCall, calls int
}

func (a *attestation) read() (string, error) {
	a.calls++
	if a.changeOnCall > 0 && a.calls == a.changeOnCall {
		a.inv += "-restarted"
	}
	return a.inv, a.err
}

func (a *attestation) check() error {
	inv, err := a.read()
	if err != nil {
		return err
	}
	if inv != "d1" {
		return errors.New("refused-configuration: the nix-daemon instance changed (" + inv + ")")
	}
	return nil
}

func TestOutputRootLivePath(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	a := &attestation{inv: "d1"}
	j := e.build()
	id := filepath.Base(j.Dir())
	link, err := e.m.RegisterOutputRoot(ctx, j, pA, a.check)
	if err != nil {
		t.Fatal(err)
	}
	if link != e.m.BuildLink(id) || !e.nix.alive(ctx, pA) {
		t.Fatalf("link %s alive %v", link, e.nix.alive(ctx, pA))
	}
	if got := types(j); !strings.HasSuffix(got, "ROOT_INTENT ROOT_CREATED") {
		t.Fatal(got)
	}
	if a.calls != 2 {
		t.Errorf("attestation read %d times, want before and after", a.calls)
	}
	rep, _ := e.m.Status(j)
	if r := rootState(rep, link); r.Kind != KindOutput || r.State != "created" {
		t.Fatalf("%+v", r)
	}
	// Only the registered output, and never twice.
	if _, err := e.m.RegisterOutputRoot(ctx, j, pA, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("second registration: %v", err)
	}
	j2 := e.build()
	if _, err := e.m.RegisterOutputRoot(ctx, j2, pB, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("another path: %v", err)
	}
	// Never in a journal with realization records.
	j3 := e.build()
	e.append(j3, "GATE", map[string]any{"pid": 1, "startTicks": 1, "bootId": "b", "invocation": "x"})
	if _, err := e.m.RegisterOutputRoot(ctx, j3, pA, nil); !errors.Is(err, ErrRefused) || strings.Contains(types(j3), "ROOT_INTENT") {
		t.Errorf("with GATE: %v %s", err, types(j3))
	}
}

func TestRegistrationAttestation(t *testing.T) {
	ctx := t.Context()
	t.Run("changed before: refused, nothing written", func(t *testing.T) {
		e := newEnv(t)
		a := &attestation{inv: "d2"}
		j := e.build()
		before := types(j)
		if err := e.m.RegisterInputChecked(ctx, j, pA, a.check); !errors.Is(err, ErrRefused) || errors.Is(err, ErrUnresolved) {
			t.Fatal(err)
		}
		if types(j) != before || e.nix.calls != 0 {
			t.Fatalf("%s calls %d", types(j), e.nix.calls)
		}
	})
	t.Run("attestation unreadable before: refused", func(t *testing.T) {
		e := newEnv(t)
		a := &attestation{inv: "d1", err: errors.New("no accepted attestation")}
		j := e.build()
		if err := e.m.RegisterInputChecked(ctx, j, pA, a.check); !errors.Is(err, ErrRefused) || e.nix.calls != 0 {
			t.Fatal(err)
		}
	})
	for _, kind := range []string{KindInput, KindOutput} {
		t.Run("changed during registration ("+kind+"): no ROOT_CREATED, intent unresolved, link kept", func(t *testing.T) {
			e := newEnv(t)
			a := &attestation{inv: "d1", changeOnCall: 2}
			j := e.build()
			var err error
			link := e.m.InputLink(filepath.Base(j.Dir()), pA)
			if kind == KindInput {
				err = e.m.RegisterInputChecked(ctx, j, pA, a.check)
			} else {
				link = e.m.BuildLink(filepath.Base(j.Dir()))
				_, err = e.m.RegisterOutputRoot(ctx, j, pA, a.check)
			}
			if !errors.Is(err, ErrUnresolved) {
				t.Fatal(err)
			}
			if strings.Contains(types(j), "ROOT_CREATED") || strings.Contains(types(j), "ROOT_FAILED") || !exists(link) {
				t.Fatalf("%s link %v", types(j), exists(link))
			}
			rep, _ := e.m.Status(j)
			if r := rootState(rep, link); r.State != "unresolved" {
				t.Fatalf("%+v", r)
			}
			// Startup recovery settles it with the then-current attestation
			// unchanged around its own re-registration.
			e.m.Attest = func() (string, error) { return "d1-restarted", nil }
			j, rep = e.recover(ctx, j)
			// Recovered, then released with the build (no BUILDING:
			// FAILED interrupted-before-build).
			if r := rootState(rep, link); r.State != "released" || !r.Recovered {
				t.Fatalf("%+v %s", r, types(j))
			}
		})
	}
	t.Run("recovery: attestation changes during re-registration → unresolved, then settled", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		e.interruptedAfterRename(j)
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		a := &attestation{inv: "d1", changeOnCall: 2}
		e.m.Attest = a.read
		j, rep := e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "unresolved" || strings.Contains(types(j), "ROOT_CREATED") {
			t.Fatalf("%+v %s", r, types(j))
		}
		if !exists(link) {
			t.Fatal("link removed")
		}
		// Idempotent: the next startup with a stable daemon settles it.
		a.changeOnCall = 0
		j, rep = e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "released" || !r.Recovered {
			t.Fatalf("%+v %s", r, types(j))
		}
		_, rep = e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "released" {
			t.Fatalf("not idempotent: %+v", r)
		}
	})
	t.Run("recovery: attestation unavailable → unresolved, nothing removed", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		e.interruptedAfterRename(j)
		e.m.Attest = func() (string, error) { return "", errors.New("withdrawn") }
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		_, rep := e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "unresolved" || !exists(link) {
			t.Fatalf("%+v", r)
		}
	})
}

// TestOutputRootRecovery: §11.5.1 for the output kind, in the shared
// builds directory; another build's entries there are never touched.
func TestOutputRootRecovery(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name  string
		setup func(e *env, link string)
		want  string // root state after recovery
		typ   string // journal record expected
	}{
		{"absent", func(*env, string) {}, "failed", "ROOT_FAILED"},
		{"own link, entry missing (after rename)", func(_ *env, link string) {
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.Symlink(pA, link)
		}, "released", "ROOT_CREATED"},
		{"own link to a collected output", func(e *env, link string) {
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.Symlink(pA, link)
			e.nix.valid[pA] = false
		}, "failed", "ROOT_TARGET_INVALID"},
		{"foreign target", func(_ *env, link string) {
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.Symlink(pB, link)
		}, "unresolved", "ROOT_MISMATCH"},
		{"regular file", func(_ *env, link string) {
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.WriteFile(link, nil, 0o600)
		}, "unresolved", "ROOT_MISMATCH"},
		{"temporary link left before rename", func(_ *env, link string) {
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.Symlink(pA, link+".tmp-4242-1804289383")
		}, "failed", "ROOT_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			j := e.build()
			id := filepath.Base(j.Dir())
			link := e.m.BuildLink(id)
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindOutput, "link": link, "path": pA})
			// Another build's root in the same directory is never touched.
			other := filepath.Join(filepath.Dir(link), "hb-20260101T000000Z-000000")
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.Symlink(pB, other)
			tc.setup(e, link)
			before, _ := os.Lstat(link)
			j, rep := e.recover(ctx, j)
			if r := rootState(rep, link); r.State != tc.want || !strings.Contains(types(j), tc.typ) {
				t.Fatalf("%+v %s", r, types(j))
			}
			if tg, err := os.Readlink(other); err != nil || tg != pB {
				t.Fatalf("other build's link changed: %q %v", tg, err)
			}
			if tc.want == "unresolved" {
				after, err := os.Lstat(link)
				if err != nil || after.Mode() != before.Mode() {
					t.Fatal("mismatching entry not preserved")
				}
			}
			if exists(link + ".tmp-4242-1804289383") {
				t.Error("attributable temporary link kept")
			}
			// Idempotent.
			n := len(j.Records())
			j, _ = e.recover(ctx, j)
			if tc.want != "unresolved" && len(j.Records()) != n {
				t.Errorf("second recovery appended: %s", types(j))
			}
			// Root settlement never changes execution state: no TERMINAL
			// other than interrupted-before-build.
			if rep.State != "FAILED" || rep.Outcome != OutcomeInterruptedBeforeBuild {
				t.Errorf("%s %s", rep.State, rep.Outcome)
			}
		})
	}
	t.Run("output intent with realization records: unresolved, untouched", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		link := e.m.BuildLink(filepath.Base(j.Dir()))
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindOutput, "link": link, "path": pA})
		e.append(j, "GATE", map[string]any{"pid": 1, "startTicks": 1, "bootId": "b", "invocation": "x"})
		_ = os.MkdirAll(filepath.Dir(link), 0o700)
		_ = os.Symlink(pA, link)
		j, rep := e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "unresolved" || e.nix.calls != 0 || strings.Contains(types(j), "ROOT_") && !strings.Contains(types(j), "ROOT_INTENT") {
			t.Fatalf("%+v %s", r, types(j))
		}
	})
	t.Run("output intent for another path: unresolved", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		link := e.m.BuildLink(filepath.Base(j.Dir()))
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindOutput, "link": link, "path": pB})
		_, rep := e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "unresolved" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("a FAILED no-op build releases its created output root", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		link, err := e.m.RegisterOutputRoot(ctx, j, pA, nil)
		if err != nil {
			t.Fatal(err)
		}
		j, rep := e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "released" || exists(link) {
			t.Fatalf("%+v %s", r, types(j))
		}
	})
}

// succeeded makes a SUCCEEDED build with a created build root of kind.
func (e *env) succeeded(ctx context.Context, kind string) (*buildjournal.Journal, string) {
	e.t.Helper()
	j := e.build()
	link := e.m.BuildLink(filepath.Base(j.Dir()))
	if kind == KindOutput {
		if _, err := e.m.RegisterOutputRoot(ctx, j, pA, nil); err != nil {
			e.t.Fatal(err)
		}
	} else {
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindBuild, "link": link, "path": pA})
		if _, err := e.nix.RegisterRoot(ctx, link, pA); err != nil {
			e.t.Fatal(err)
		}
		e.append(j, "ROOT_CREATED", map[string]any{"link": link, "path": pA, "recovered": false})
	}
	e.append(j, "STATE", map[string]any{"from": "PLANNING", "to": "SUCCEEDED"})
	e.append(j, "TERMINAL", map[string]any{"state": "SUCCEEDED", "outcome": "already-present"})
	return j, link
}

func TestRecoverRoot(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{KindBuild, KindOutput} {
		t.Run(kind+": valid root → not needed, nothing written", func(t *testing.T) {
			e := newEnv(t)
			j, link := e.succeeded(ctx, kind)
			n := len(j.Records())
			if _, err := e.m.RecoverRoot(ctx, j, 1000, link, pA); !errors.Is(err, ErrNotNeeded) || len(j.Records()) != n {
				t.Fatalf("%v %s", err, types(j))
			}
		})
		t.Run(kind+": link removed outside Strata → recreated and verified", func(t *testing.T) {
			e := newEnv(t)
			j, link := e.succeeded(ctx, kind)
			_ = os.Remove(link)
			j, rep := e.recover(ctx, j) // ROOT_MISSING; never recreated at startup
			if r := rootState(rep, link); r.Observation != "ROOT_MISSING" || exists(link) {
				t.Fatalf("%+v", r)
			}
			res, err := e.m.RecoverRoot(ctx, j, 1000, link, pA)
			if err != nil || !res.Changed || !res.Verified || !e.nix.alive(ctx, pA) {
				t.Fatalf("%+v %v", res, err)
			}
			if !strings.HasSuffix(types(j), "RECOVERY ROOT_RECOVERED") {
				t.Fatal(types(j))
			}
			j, rep = e.recover(ctx, j)
			if r := rootState(rep, link); r.Observation != "" || r.State != "created" {
				t.Fatalf("after recovery: %+v %s", r, types(j))
			}
		})
	}
	t.Run("automatic entry missing → re-registered", func(t *testing.T) {
		e := newEnv(t)
		j, link := e.succeeded(ctx, KindBuild)
		_ = os.Remove(filepath.Join(e.nix.auto, AutoEntryName(link)))
		if res, err := e.m.RecoverRoot(ctx, j, 1000, link, pA); err != nil || !res.Changed {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("collected output → refused, never re-rooted", func(t *testing.T) {
		e := newEnv(t)
		j, link := e.succeeded(ctx, KindBuild)
		_ = os.Remove(link)
		e.nix.valid[pA] = false
		calls := e.nix.calls
		if _, err := e.m.RecoverRoot(ctx, j, 1000, link, pA); !errors.Is(err, ErrRefused) || e.nix.calls != calls {
			t.Fatal(err)
		}
		if !strings.HasSuffix(types(j), "ROOT_RECOVERY_REFUSED") || exists(link) {
			t.Fatal(types(j))
		}
	})
	t.Run("foreign entry at the link → refused, preserved", func(t *testing.T) {
		e := newEnv(t)
		j, link := e.succeeded(ctx, KindBuild)
		_ = os.Remove(link)
		_ = os.Symlink(pB, link)
		if _, err := e.m.RecoverRoot(ctx, j, 1000, link, pA); !errors.Is(err, ErrRefused) {
			t.Fatal(err)
		}
		if tg, _ := os.Readlink(link); tg != pB {
			t.Fatal("foreign link changed")
		}
	})
	t.Run("attestation changes during recovery → refused", func(t *testing.T) {
		e := newEnv(t)
		j, link := e.succeeded(ctx, KindBuild)
		_ = os.Remove(link)
		e.m.Attest = (&attestation{inv: "d1", changeOnCall: 2}).read
		if _, err := e.m.RecoverRoot(ctx, j, 1000, link, pA); !errors.Is(err, ErrRefused) || !strings.HasSuffix(types(j), "ROOT_RECOVERY_REFUSED") {
			t.Fatalf("%v %s", err, types(j))
		}
	})
	t.Run("not a created build root → refused, nothing written", func(t *testing.T) {
		e := newEnv(t)
		j, link := e.succeeded(ctx, KindBuild)
		n := len(j.Records())
		for _, tc := range []struct{ link, path string }{{link, pB}, {e.m.InputLink(filepath.Base(j.Dir()), pA), pA}} {
			if _, err := e.m.RecoverRoot(ctx, j, 1000, tc.link, tc.path); !errors.Is(err, ErrRefused) || len(j.Records()) != n {
				t.Fatalf("%v %s", err, types(j))
			}
		}
	})
	for _, crash := range []string{"after intent, nothing done", "after intent, registered"} {
		t.Run("interrupted ("+crash+") → settled at startup by V", func(t *testing.T) {
			e := newEnv(t)
			j, link := e.succeeded(ctx, KindBuild)
			_ = os.Remove(link)
			e.append(j, "RECOVERY", map[string]any{"decision": DecisionRecoverRoot, "uid": 1000, "link": link, "path": pA})
			if crash == "after intent, registered" {
				if _, err := e.nix.RegisterRoot(ctx, link, pA); err != nil {
					t.Fatal(err)
				}
			}
			calls := e.nix.calls
			j, _ = e.recover(ctx, j)
			want := "ROOT_RECOVERY_REFUSED"
			if crash == "after intent, registered" {
				want = "ROOT_RECOVERED"
			}
			if !strings.Contains(types(j), want) || e.nix.calls != calls {
				t.Fatalf("%s calls %d→%d", types(j), calls, e.nix.calls)
			}
			n := len(j.Records())
			j, _ = e.recover(ctx, j)
			if len(j.Records()) != n {
				t.Errorf("not idempotent: %s", types(j))
			}
		})
	}
}

// TestCreatedBuildRootReregistered: §11.5 row 2 applies to build and
// output roots with a durable ROOT_CREATED (the automatic entry deleted by
// root): re-registered with the attestation unchanged around it.
func TestCreatedBuildRootReregistered(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{KindBuild, KindOutput} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			j, link := e.succeeded(ctx, kind)
			_ = os.Remove(filepath.Join(e.nix.auto, AutoEntryName(link)))
			e.m.Attest = (&attestation{inv: "d1"}).read
			j, _ = e.recover(ctx, j)
			if !strings.Contains(types(j), "ROOT_REREGISTERED") || !e.nix.alive(ctx, pA) {
				t.Fatal(types(j))
			}
		})
	}
}

// interruptedAfterRename leaves RC3's state: the intent, Strata's own link
// to pA, no automatic entry.
func (e *env) interruptedAfterRename(j *buildjournal.Journal) {
	e.t.Helper()
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Symlink(pA, link); err != nil {
		e.t.Fatal(err)
	}
}
