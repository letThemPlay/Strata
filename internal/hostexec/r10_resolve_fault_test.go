//go:build !faultinject

package hostexec

import (
	"slices"
	"testing"

	"github.com/letthemplay/Strata/internal/faultpoint"
)

// TestResolveEvidenceFaultPointInert (S8-R10-b): without the faultinject
// build tag the resolve's fault point between the evidence file and
// RESOLUTION does nothing, whatever STRATA_FAULTPOINT names and with any
// action: the resolve commits RESOLUTION and releases the roots exactly as
// without it.
func TestResolveEvidenceFaultPointInert(t *testing.T) {
	if faultpoint.Enabled {
		t.Fatal("this file is built only without the faultinject tag")
	}
	resolve := func(t *testing.T) []string {
		t.Helper()
		e := uncertainLive(t.Context(), t)
		e.obs.t4, e.obs.procs = true, func(int) []int { return []int{100} }
		n0 := len(e.j.Records())
		res, err := e.x.Resolve(t.Context(), e.j, e.plan, 1000)
		if err != nil || !res.Resolved || !res.RootsReleased {
			t.Fatalf("%+v %v", res, err)
		}
		if len(e.roots.released) != 1 {
			t.Fatalf("released %v", e.roots.released)
		}
		return types(e.j)[n0:]
	}
	without := resolve(t)
	if !slices.Equal(without, []string{"RESOLUTION"}) {
		t.Fatalf("without: %v", without)
	}
	for _, action := range []string{"", "pause", "stop"} {
		t.Setenv("STRATA_FAULTPOINT", FaultResolveAfterEvidenceFile)
		t.Setenv("STRATA_FAULTPOINT_ACTION", action)
		if with := resolve(t); !slices.Equal(with, without) {
			t.Fatalf("action %q: %v, without the fault point %v", action, with, without)
		}
	}
}
