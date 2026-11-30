package hostbuild

import (
	"errors"
	"reflect"
	"testing"
)

const blockID = "hb-20261127T120000Z-a1b2c3"

// uncertainWith classifies evidence of a build whose client was killed on
// its deadline and whose output is invalid, with the given T1–T4 status,
// T4 established, and returns its admission status as replayed from a journal holding its
// TERMINAL record. The test asserts the classification is UNCERTAIN, so the
// admission cases below really are unresolved UNCERTAIN builds.
func uncertainWith(t *testing.T, t1, t2, t3 bool) BuildStatus {
	t.Helper()
	e := failedBuild()
	e.KillReason = KillDeadline
	e.Client.T1.Exit = &ClientExit{Signal: "KILL"}
	if !t1 {
		e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{Established: false, B5: B5Ambiguous}}
	}
	setTerm(&e, t2, t3, true)
	if t1 && t2 && t3 {
		// T1–T4 established in its evidence, yet UNCERTAIN: the monitor
		// was interrupted (row 3), so the build is not FAILED.
		e.Monitor.Status = MonitorInterrupted
	}
	c := Classify(e)
	if c.State != StateUncertain {
		t.Fatalf("setup: evidence classified %s %s, want UNCERTAIN", c.State, c.Outcome)
	}
	return BuildStatus{ID: blockID, State: c.State, Terminal: true}
}

func refused(t *testing.T, name string, builds []BuildStatus, reason string) {
	t.Helper()
	before := append([]BuildStatus(nil), builds...)
	a, err := Admit(builds)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	wantA := Admission{State: AdmissionBlocked, BlockingBuild: blockID, Reason: reason}
	if a != wantA || a.Refusal() != RefusalOrphanBuild {
		t.Errorf("%s: Admit = %+v (refusal %q), want %+v refused-orphan-build", name, a, a.Refusal(), wantA)
	}
	if !reflect.DeepEqual(before, builds) {
		t.Errorf("%s: Admit changed the blocking build's status", name)
	}
}

// TestAdmissionAD1toAD6 is the D10 admission table of §9.4.
func TestAdmissionAD1toAD6(t *testing.T) {
	succeeded := BuildStatus{ID: "hb-20261126T090000Z-000001", State: StateSucceeded, Terminal: true}
	failed := BuildStatus{ID: "hb-20261126T100000Z-000002", State: StateFailed, Terminal: true}

	cases := []struct {
		name  string
		build BuildStatus
	}{
		{"AD1 unresolved UNCERTAIN, T1 not established", uncertainWith(t, false, true, true)},
		{"AD2 unresolved UNCERTAIN, T1 established, T2 not", uncertainWith(t, true, false, true)},
		{"AD3 unresolved UNCERTAIN, T1 established, T3 not", uncertainWith(t, true, true, false)},
		{"AD4 unresolved UNCERTAIN, T1–T4 established, not resolved", uncertainWith(t, true, true, true)},
	}
	for _, c := range cases {
		refused(t, c.name, []BuildStatus{succeeded, c.build, failed}, ReasonUnresolvedUncertain)

		// A refused or failed resolution writes RESOLVE_REFUSED only, which
		// is not an input: still blocked. A reboot or controller restart
		// replays the same journal: same input, same decision.
		refused(t, c.name+" after a refused resolve, reboot or restart",
			[]BuildStatus{c.build, succeeded}, ReasonUnresolvedUncertain)

		// Interrupted between RESOLUTION and ROOTS_RELEASED: still blocked
		// until startup recovery completes the release.
		pending := c.build
		pending.Resolution = true
		refused(t, c.name+" resolution release pending", []BuildStatus{pending}, ReasonResolutionReleasePending)
	}

	// AD5: the build of AD4 after a successful resolution.
	ad5 := uncertainWith(t, true, true, true)
	ad5.Resolution, ad5.RootsReleased = true, true
	a, err := Admit([]BuildStatus{succeeded, ad5, failed})
	if err != nil || a != (Admission{State: AdmissionOpen}) || a.Refusal() != "" {
		t.Errorf("AD5: Admit = %+v, %v; want open", a, err)
	}

	// AD6: a journal-corrupt build blocks, whatever its replayed fields
	// say, including a resolution and release (§21 item 9: such a build
	// can't yet be resolved).
	for _, corrupt := range []BuildStatus{
		{ID: blockID, JournalCorrupt: true},
		{ID: blockID, JournalCorrupt: true, State: StateSucceeded, Terminal: true},
		{ID: blockID, JournalCorrupt: true, State: StateUncertain, Terminal: true, Resolution: true, RootsReleased: true},
		{ID: blockID, JournalCorrupt: true, State: "garbage"},
	} {
		refused(t, "AD6 journal-corrupt", []BuildStatus{succeeded, corrupt}, ReasonJournalCorrupt)
	}
}

func TestAdmissionBusyAndOpen(t *testing.T) {
	if a, err := Admit(nil); err != nil || a.State != AdmissionOpen {
		t.Errorf("empty domain: %+v, %v", a, err)
	}
	for _, s := range []string{StatePending, StateValidating, StatePlanning, StateBuilding, StateFailed, StateUncertain} {
		a, err := Admit([]BuildStatus{{ID: "hb-x", State: s}})
		if err != nil || a != (Admission{State: AdmissionBusy, BlockingBuild: "hb-x"}) || a.Refusal() != RefusalBusy {
			t.Errorf("%s without TERMINAL: %+v, %v; want busy", s, a, err)
		}
	}
	// Busy takes precedence over a blocking build (condition 1 first).
	a, _ := Admit([]BuildStatus{
		{ID: "hb-a", State: StateUncertain, Terminal: true},
		{ID: "hb-b", State: StateBuilding},
	})
	if a.State != AdmissionBusy || a.BlockingBuild != "hb-b" {
		t.Errorf("busy and blocked: %+v", a)
	}
	// Deterministic choice among several blocking builds.
	b := []BuildStatus{
		{ID: "hb-2", State: StateUncertain, Terminal: true},
		{ID: "hb-1", State: StateUncertain, Terminal: true},
	}
	a, _ = Admit(b)
	if a.BlockingBuild != "hb-1" || b[0].ID != "hb-2" {
		t.Errorf("order: %+v (input reordered: %v)", a, b[0].ID != "hb-2")
	}
}

func TestAdmissionInvalidStatusFailsClosed(t *testing.T) {
	for name, b := range map[string]BuildStatus{
		"empty ID":                     {State: StateSucceeded, Terminal: true},
		"unknown state":                {ID: "hb-x", State: "DONE", Terminal: true},
		"terminal BUILDING":            {ID: "hb-x", State: StateBuilding, Terminal: true},
		"resolution on SUCCEEDED":      {ID: "hb-x", State: StateSucceeded, Terminal: true, Resolution: true},
		"release without a resolution": {ID: "hb-x", State: StateUncertain, Terminal: true, RootsReleased: true},
	} {
		// A valid open build list plus the invalid one: the error must win.
		_, err := Admit([]BuildStatus{{ID: "hb-0", State: StateSucceeded, Terminal: true}, b})
		if !errors.Is(err, ErrInvalidBuildStatus) {
			t.Errorf("%s: err = %v, want ErrInvalidBuildStatus", name, err)
		}
	}
}
