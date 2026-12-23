package hostbuild

import "testing"

// R-S slice 3: a journal refused in this process blocks admission
// (journal-refused) whatever the build's state, before every other
// condition; it is distinct from journal-corrupt.
func TestAdmissionJournalRefusedEveryState(t *testing.T) {
	const other = "hb-20261127T110000Z-000000" // sorts before blockID
	states := []struct {
		name string
		b    BuildStatus
	}{
		{"pending", BuildStatus{State: StatePending}},
		{"validating", BuildStatus{State: StateValidating}},
		{"planning", BuildStatus{State: StatePlanning}},
		{"building", BuildStatus{State: StateBuilding}},
		{"succeeded", BuildStatus{State: StateSucceeded, Terminal: true}},
		{"failed", BuildStatus{State: StateFailed, Terminal: true}},
		{"uncertain", BuildStatus{State: StateUncertain, Terminal: true}},
		{"resolution release pending", BuildStatus{State: StateUncertain, Terminal: true, Resolution: true}},
		{"resolved", BuildStatus{State: StateUncertain, Terminal: true, Resolution: true, RootsReleased: true}},
		// Fields admission would otherwise reject: still blocked, not an error.
		{"inconsistent fields", BuildStatus{State: "BOGUS", Terminal: true, RootsReleased: true}},
	}
	neighbors := []struct {
		name string
		b    []BuildStatus
	}{
		{"alone", nil},
		{"with an open build", []BuildStatus{{ID: other, State: StateSucceeded, Terminal: true}}},
		{"with a busy build", []BuildStatus{{ID: other, State: StateBuilding}}},
		{"with a corrupt journal", []BuildStatus{{ID: other, JournalCorrupt: true}}},
		{"with an unresolved UNCERTAIN build", []BuildStatus{{ID: other, State: StateUncertain, Terminal: true}}},
	}
	for _, s := range states {
		for _, n := range neighbors {
			b := s.b
			b.ID, b.JournalRefused = blockID, true
			in := append([]BuildStatus{b}, n.b...)
			a, err := Admit(in)
			if err != nil || a.State != AdmissionBlocked || a.Reason != ReasonJournalRefused || a.BlockingBuild != blockID {
				t.Errorf("%s %s: %+v %v", s.name, n.name, a, err)
			}
			if a.Refusal() != RefusalOrphanBuild {
				t.Errorf("%s %s: refusal %q", s.name, n.name, a.Refusal())
			}
		}
	}
}

// Not refused: unchanged behavior (a terminal build admits; a corrupt
// journal is journal-corrupt, never journal-refused).
func TestAdmissionRefusedDistinctFromCorrupt(t *testing.T) {
	a, err := Admit([]BuildStatus{{ID: blockID, State: StateSucceeded, Terminal: true}})
	if err != nil || a.State != AdmissionOpen {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = Admit([]BuildStatus{{ID: blockID, JournalCorrupt: true}})
	if err != nil || a.State != AdmissionBlocked || a.Reason != ReasonJournalCorrupt {
		t.Fatalf("%+v %v", a, err)
	}
	// Both: the refusal is reported first.
	a, err = Admit([]BuildStatus{
		{ID: "hb-20261127T110000Z-000000", JournalCorrupt: true},
		{ID: blockID, State: StateSucceeded, Terminal: true, JournalRefused: true},
	})
	if err != nil || a.Reason != ReasonJournalRefused || a.BlockingBuild != blockID {
		t.Fatalf("%+v %v", a, err)
	}
}

// R-S slice 4: a journal with a durable record beyond head.json not yet
// adopted blocks (journal-metadata-degraded) whatever the build's state and
// its neighbors' (other than a refused journal, reported first).
func TestAdmissionJournalDegraded(t *testing.T) {
	const other = "hb-20261127T110000Z-000000" // sorts before blockID
	for _, b := range []BuildStatus{
		{State: StatePending},
		{State: StateBuilding},
		{State: StateSucceeded, Terminal: true},
		{State: StateUncertain, Terminal: true, Resolution: true, RootsReleased: true},
		{State: "BOGUS", Terminal: true, RootsReleased: true},
	} {
		for _, n := range [][]BuildStatus{
			nil,
			{{ID: other, State: StateSucceeded, Terminal: true}},
			{{ID: other, State: StateBuilding}},
			{{ID: other, JournalCorrupt: true}},
			{{ID: other, State: StateUncertain, Terminal: true}},
		} {
			b.ID, b.JournalDegraded = blockID, true
			a, err := Admit(append([]BuildStatus{b}, n...))
			if err != nil || a.State != AdmissionBlocked || a.Reason != ReasonJournalDegraded || a.BlockingBuild != blockID || a.Refusal() != RefusalOrphanBuild {
				t.Errorf("%+v with %+v: %+v %v", b, n, a, err)
			}
		}
	}
	a, err := Admit([]BuildStatus{
		{ID: "hb-20261127T110000Z-000000", State: StateSucceeded, Terminal: true, JournalDegraded: true},
		{ID: blockID, State: StateSucceeded, Terminal: true, JournalRefused: true},
	})
	if err != nil || a.Reason != ReasonJournalRefused || a.BlockingBuild != blockID {
		t.Fatalf("refused first: %+v %v", a, err)
	}
}
