package hostexec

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

// uncertainLive realizes a build whose daemon stays busy through the
// window: UNCERTAIN (T2/T3 not established), with CLIENT_EXIT (Path A).
func uncertainLive(ctx context.Context, t *testing.T) *env {
	t.Helper()
	e := newEnv(t, buildStream(topDrv), 0)
	e.obs.t4 = false // a planned output lock stays held
	e.obs.procs = func(int) []int { return []int{100, 555} }
	e.x.WindowBound = WindowInterval
	c, err := e.x.Realize(ctx, e.j, e.plan)
	if err != nil || c.State != hostbuild.StateUncertain {
		t.Fatalf("%+v %v", c, err)
	}
	e.x.ResolveBound = WindowInterval
	return e
}

func terminalState(t *testing.T, e *env) []string {
	t.Helper()
	var out []string
	for _, r := range e.j.Records() {
		if r.Type == "TERMINAL" {
			out = append(out, r.Str("state")+" "+r.Str("outcome"))
		}
	}
	return out
}

func TestResolve(t *testing.T) {
	ctx := t.Context()
	t.Run("not established → RESOLVE_REFUSED; classification and roots unchanged", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		before := terminalState(t, e)
		released := len(e.roots.released)
		_, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		var re *ResolveError
		if !errors.As(err, &re) || re.Code != ResolveNotEstablished || !strings.Contains(err.Error(), "T2") || !strings.Contains(err.Error(), "T4") {
			t.Fatal(err)
		}
		if ts := types(e.j); ts[len(ts)-1] != "RESOLVE_REFUSED" || slices.Contains(ts, "RESOLUTION") {
			t.Fatal(ts)
		}
		if !slices.Equal(terminalState(t, e), before) || len(e.roots.released) != released {
			t.Fatal("refused resolution changed the classification or roots")
		}
	})
	t.Run("established → T5, RESOLUTION, roots released; still UNCERTAIN; idempotent", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		before := terminalState(t, e)
		e.obs.procs = func(int) []int { return []int{100} }
		e.obs.t4 = true
		res, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		if err != nil || !res.Resolved || !res.RootsReleased || res.Existing {
			t.Fatalf("%+v %v", res, err)
		}
		if !strings.Contains(res.Conclusion, "does not establish that the build succeeded") {
			t.Error(res.Conclusion)
		}
		if got := e.roots.released[len(e.roots.released)-1]; !slices.Equal(got, []string{hostroots.KindInput, hostroots.KindBuild}) {
			t.Errorf("released %v", got)
		}
		if !slices.Equal(terminalState(t, e), before) || before[0] != hostbuild.StateUncertain+" completion-not-observed" && !strings.HasPrefix(before[0], hostbuild.StateUncertain) {
			t.Fatalf("classification changed: %v → %v", before, terminalState(t, e))
		}
		if _, err := os.Stat(filepath.Join(e.j.Dir(), "resolution", "1.json")); err != nil {
			t.Fatal(err)
		}
		n := len(e.j.Records())
		res2, err := e.x.Resolve(ctx, e.j, e.plan, 1001)
		if err != nil || !res2.Existing || res2.Conclusion != res.Conclusion || len(e.j.Records()) != n {
			t.Fatalf("repeat: %+v %v %v", res2, err, types(e.j))
		}
	})
	t.Run("T4 held → refused", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		e.obs.procs = func(int) []int { return []int{100} }
		e.obs.t4 = false
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil || !strings.Contains(err.Error(), "T4") {
			t.Fatal(err)
		}
	})
	t.Run("attestation unavailable → refused", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		e.obs.procs = func(int) []int { return []int{100} }
		e.obs.t4 = true
		e.att = []Attested{{}}
		e.attN = 0
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil || !strings.Contains(err.Error(), "attestation") {
			t.Fatal(err)
		}
	})
	t.Run("T5 validity unknown → refused", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		e.obs.procs = func(int) []int { return []int{100} }
		e.obs.t4 = true
		e.nix.validErr = errors.New("daemon unreachable")
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil || !strings.Contains(err.Error(), "T5") {
			t.Fatal(err)
		}
	})
	t.Run("not UNCERTAIN → not-uncertain, nothing written", func(t *testing.T) {
		e := newEnv(t, buildStream(topDrv), 0)
		n := len(e.j.Records())
		var re *ResolveError
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); !errors.As(err, &re) || re.Code != ResolveNotUncertain || len(e.j.Records()) != n {
			t.Fatalf("in progress: %v", err)
		}
		if c, err := e.x.Realize(ctx, e.j, e.plan); err != nil || c.State != hostbuild.StateSucceeded {
			t.Fatal(c, err)
		}
		n = len(e.j.Records())
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); !errors.As(err, &re) || re.Code != ResolveNotUncertain || len(e.j.Records()) != n {
			t.Fatalf("succeeded: %v", err)
		}
	})
	t.Run("Path B after a restart: B5 ambiguous refused, clean resolved", func(t *testing.T) {
		e := newEnv(t, "", 0)
		if _, err := e.j.Append("GATE", "test", 0, map[string]any{
			"pid": 4242, "startTicks": 7, "bootId": "boot-1", "invocation": strings.Repeat("11", 16),
		}); err != nil {
			t.Fatal(err)
		}
		clean := false
		e.x.PathB = func(_ string, g *GateRecord) PathBInput {
			b5 := B5Scan{Outcome: hostbuild.B5Ambiguous, Reason: "environ unreadable"}
			if clean {
				b5 = B5Scan{Outcome: hostbuild.B5Clean}
			}
			return PathBInput{
				Gate: g, Invocation: strings.Repeat("22", 16), UnitInvocation: strings.Repeat("22", 16), BootID: "boot-1",
				OwnCgroupProcs: []int{1}, Self: 1, ClientTicks: func(int) (uint64, error) { return 0, errVanished }, B5: b5,
			}
		}
		if r, err := e.x.Recover(e.j); err != nil || r.Classification.State != hostbuild.StateUncertain {
			t.Fatalf("%+v %v", r, err)
		}
		e.x.ResolveBound = WindowInterval
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil || !strings.Contains(err.Error(), "T1 (Path B)") {
			t.Fatal(err)
		}
		clean = true
		if res, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err != nil || !res.Resolved {
			t.Fatalf("%+v %v", res, err)
		}
	})
	t.Run("a reboot (changed boot ID) alone never establishes B5", func(t *testing.T) {
		e := newEnv(t, "", 0)
		_, _ = e.j.Append("GATE", "test", 0, map[string]any{"pid": 4242, "startTicks": 7, "bootId": "boot-1", "invocation": strings.Repeat("11", 16)})
		e.x.PathB = func(_ string, g *GateRecord) PathBInput {
			return PathBInput{
				Gate: g, Invocation: strings.Repeat("22", 16), UnitInvocation: strings.Repeat("22", 16), BootID: "boot-2",
				OwnCgroupProcs: []int{1}, Self: 1, ClientTicks: func(int) (uint64, error) { return 0, errVanished },
				B5: B5Scan{Outcome: hostbuild.B5Ambiguous, Reason: "listing failed"},
			}
		}
		_, _ = e.x.Recover(e.j)
		e.x.ResolveBound = WindowInterval
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil {
			t.Fatal("resolved by a reboot")
		}
	})
	t.Run("journal-corrupt → refused (§21 item 9)", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		data, _ := os.ReadFile(filepath.Join(e.j.Dir(), "journal"))
		lines := strings.SplitAfter(string(data), "\n")
		lines[1] = strings.Replace(lines[1], "STATE", "STATX", 1)
		_ = os.WriteFile(filepath.Join(e.j.Dir(), "journal"), []byte(strings.Join(lines, "")), 0o600) //nolint:gosec // test file in a temporary directory
		j, _, err := buildjournal.Open(e.j.Dir(), e.clk.tick, "boot-1")
		if err != nil || j.Corrupt() == "" {
			t.Fatalf("%v %q", err, j.Corrupt())
		}
		var re *ResolveError
		if _, err := e.x.Resolve(ctx, j, e.plan, 1000); !errors.As(err, &re) || !strings.Contains(err.Error(), "journal-corrupt") {
			t.Fatal(err)
		}
	})
	t.Run("release interrupted after RESOLUTION → completed on the next resolve", func(t *testing.T) {
		e := uncertainLive(ctx, t)
		e.obs.procs = func(int) []int { return []int{100} }
		e.obs.t4 = true
		failing := &failingRoots{fakeRoots: e.roots}
		e.x.Roots = failing
		if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil {
			t.Fatal("release error not reported")
		}
		if ts := types(e.j); ts[len(ts)-1] != "RESOLUTION" {
			t.Fatal(ts)
		}
		e.x.Roots = e.roots
		res, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		if err != nil || !res.Existing || !res.RootsReleased {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

type failingRoots struct{ *fakeRoots }

func (failingRoots) Release(*buildjournal.Journal, ...string) (hostroots.ReleaseResult, error) {
	return hostroots.ReleaseResult{}, errors.New("fsync failed")
}
