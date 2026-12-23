package hostexec

import (
	"slices"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// TestReleaseAfterTerminal (Increment 19): the executor's order is the
// outcome first, the root release after it. A SUCCEEDED build's input
// roots (only) are released once EVIDENCE, TERMINAL and STATE are
// journaled; never before. An UNCERTAIN build releases nothing.
func TestReleaseAfterTerminal(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, buildStream(topDrv), 0)
	c, err := e.x.Realize(ctx, e.j, e.plan)
	if err != nil || c.State != hostbuild.StateSucceeded {
		t.Fatalf("%+v %v", c, err)
	}
	if len(e.roots.released) != 1 || !slices.Equal(e.roots.released[0], []string{hostroots.KindInput}) {
		t.Fatalf("released %v", e.roots.released)
	}
	at := e.roots.atRelease[0]
	n := len(at)
	if n < 3 || at[n-3] != "EVIDENCE" || at[n-2] != "TERMINAL" || at[n-1] != "STATE" {
		t.Fatalf("journal at release: %v", at)
	}
	u := uncertainLive(ctx, t)
	if len(u.roots.released) != 0 {
		t.Fatalf("UNCERTAIN released %v", u.roots.released)
	}
}
