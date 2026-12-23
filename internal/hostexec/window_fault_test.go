//go:build !faultinject

package hostexec

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// TestWindowFaultPointInert (S8-MON6): without the faultinject build tag
// the in-window fault point does nothing, even when STRATA_FAULTPOINT
// names it with either action. The window's observations and the
// realization's records are those of a window without a fault point.
func TestWindowFaultPointInert(t *testing.T) {
	if faultpoint.Enabled {
		t.Fatal("this file is built only without the faultinject tag")
	}
	for _, action := range []string{"", "pause", "stop"} {
		t.Setenv("STRATA_FAULTPOINT", FaultWindowObservation)
		t.Setenv("STRATA_FAULTPOINT_ACTION", action)

		run := func(fault string) []hostbuild.Observation {
			clk := &clock{t: time.Unix(0, 0)}
			o := &fakeObserver{procs: func(n int) []int {
				if n < 3 {
					return []int{100, 7} // not idle: two partial observations
				}
				return []int{100}
			}, t4: true}
			obs, cut := observeWindow(windowInput{
				Observer: o, MainPID: 100, Now: clk.now, Sleep: clk.sleep,
				Interval: WindowInterval, Bound: WindowBound, Fault: fault,
			})
			if cut {
				t.Fatalf("action %q: window reported interrupted", action)
			}
			return obs
		}
		with, without := run(FaultWindowObservation), run("")
		if len(with) != 3 || len(with) != len(without) {
			t.Fatalf("action %q: %d observations with the fault point, %d without", action, len(with), len(without))
		}
		for i := range with {
			if !reflect.DeepEqual(with[i], without[i]) {
				t.Errorf("action %q: observation %d differs: %+v vs %+v", action, i, with[i], without[i])
			}
		}

		e := newEnv(t, buildStream(topDrv), 0)
		c, err := e.x.Realize(context.Background(), e.j, e.plan)
		if err != nil || c.State != hostbuild.StateSucceeded || c.Outcome != hostbuild.OutcomeBuilt {
			t.Fatalf("action %q: realization %+v %v", action, c, err)
		}
	}
}
