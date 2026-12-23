package hostexec

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
)

// guardObserver: the daemon is idle and every T4 observation is refused by
// a prerequisite guard (N35's refusal text), as ObserveT4 reports it.
type guardObserver struct{ calls int }

const n35Refusal = "kernel support (N35): kernel 6.18.64 (x86_64, /nix/store/00000000000000000000000000000000-linux-unverified) is not in the verified support list"

func (o *guardObserver) DaemonProcs() ([]int, error) { return []int{100}, nil }
func (o *guardObserver) T4([]hostbuild.PlannedLock) hostbuild.T4Observation {
	o.calls++
	return hostbuild.T4Observation{Reason: n35Refusal}
}

// TestRealizeT4GuardRefused (S8-MON12): a realization whose every T4
// observation is refused by a prerequisite guard, while T1–T3 are
// established (self-exit) and the output is valid and rooted: the window
// runs to its bound, the evidence keeps T4 not established with the
// guard's reason (in the termination and in every observation) and T2/T3
// established, and the build is UNCERTAIN completion-not-observed (row 6)
// with SC4 the only failed success condition — never SUCCEEDED; no root
// is released.
func TestRealizeT4GuardRefused(t *testing.T) {
	e := newEnv(t, buildStream(topDrv), 0)
	obs := &guardObserver{}
	e.x.Observer = obs
	c, err := e.x.Realize(context.Background(), e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}
	want := hostbuild.Classification{
		State: hostbuild.StateUncertain, Outcome: hostbuild.OutcomeCompletionNotObserved, Row: 6,
		Reasons: []string{"SC4: T4 not established"},
	}
	if c.State != want.State || c.Outcome != want.Outcome || c.Row != want.Row || !slices.Equal(c.Reasons, want.Reasons) {
		t.Fatalf("classification %+v, want %+v", c, want)
	}
	v := view(e.j)
	ev, err := readCommitted(e.j.Dir(), v.evidenceN, v.evidenceH)
	if err != nil {
		t.Fatal(err)
	}
	term := ev.Termination
	if term.T4.Established || term.T4.Reason != n35Refusal || !term.T2.Established || !term.T3.Established ||
		!strings.HasPrefix(term.T2.Reason, "self-exit") {
		t.Errorf("termination %+v %+v %+v", *term.T2, *term.T3, *term.T4)
	}
	n := len(ev.Observations)
	if n < 2 || obs.calls != n || ev.Observations[n-1].At.Sub(ev.Observations[0].At)+WindowInterval <= WindowBound {
		t.Errorf("%d observations, %d T4 calls: the window must keep observing until its bound", n, obs.calls)
	}
	for i, o := range ev.Observations {
		if o.T4.Established || o.T4.Reason != n35Refusal {
			t.Errorf("observation %d: T4 %+v", i, *o.T4)
		}
	}
	if ev.Output == nil || ev.Output.Valid == nil || !*ev.Output.Valid || ev.Root == nil || ev.Root.Verified == nil || !*ev.Root.Verified {
		t.Errorf("output %+v root %+v", ev.Output, ev.Root)
	}
	if got := hostbuild.Classify(ev); got.State != c.State || got.Outcome != c.Outcome || got.Row != c.Row {
		t.Errorf("committed evidence classifies as %+v, live %+v", got, c)
	}
	if len(e.roots.released) != 0 {
		t.Errorf("an UNCERTAIN build released roots: %v", e.roots.released)
	}
}
