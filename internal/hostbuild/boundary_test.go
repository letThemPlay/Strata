package hostbuild

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// Deterministic boundary and precedence tests (Increment 1 review). They
// supplement the row-coverage and randomized property tests.

// TestClassifierPrecedence: evidence matching several rows gets the first.
func TestClassifierPrecedence(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Evidence)
		row  int
	}{
		{"restart flag and missing evidence → 2", func(e *Evidence) {
			e.ControllerRestartedBeforeEvidenceComplete = true
			e.Output = nil
		}, 2},
		{"missing evidence and monitor incomplete → 1", func(e *Evidence) {
			e.Monitor.Status = MonitorIncomplete
			e.Root = nil
		}, 1},
		{"monitor incomplete and daemon restarted → 3", func(e *Evidence) {
			e.Monitor.Status = MonitorIncomplete
			e.DaemonInvocation.AfterExit = "inv-d2"
		}, 3},
		{"daemon restarted with every other success condition → 4", func(e *Evidence) {
			e.DaemonInvocation.AfterExit = "inv-d2"
		}, 4},
		{"output valid and T2 not established → 6, not 7", func(e *Evidence) {
			setTerm(e, false, true, true)
		}, 6},
		{"output valid and violation → 6, not 8", func(e *Evidence) {
			e.Monitor.Violation = "activity type 101"
		}, 6},
		{"T1 not established and violation → 7, not 8", func(e *Evidence) {
			*e = failedBuild()
			e.Monitor.Violation = "activity type 101"
			e.Client.T1 = &T1{Path: T1PathNone}
		}, 7},
		{"violation and deadline kill → 8", func(e *Evidence) {
			*e = failedBuild()
			e.Monitor.Violation = "activity type 108"
			e.KillReason = KillDeadline
		}, 8},
		{"deadline kill and Nix error exit → 9", func(e *Evidence) {
			*e = failedBuild()
			e.KillReason = KillDeadline
		}, 9},
		{"other kill reason and Nix error exit → 11", func(e *Evidence) {
			*e = failedBuild()
			e.KillReason = "shutdown"
		}, 11},
	}
	for _, c := range cases {
		e := success()
		c.mut(&e)
		if got := Classify(e); got.Row != c.row {
			t.Errorf("%s: got row %d (%s %s), want %d", c.name, got.Row, got.State, got.Outcome, c.row)
		}
	}
}

// TestClassifierBoundaries: timestamps and counts at their edges.
func TestClassifierBoundaries(t *testing.T) {
	last := func(e Evidence) time.Time { return e.Observations[len(e.Observations)-1].At }
	cases := []struct {
		name           string
		mut            func(*Evidence)
		state, outcome string
	}{
		{"validity checked 1 ns after the final observation", func(e *Evidence) {
			e.Output.CheckedAt = last(*e).Add(time.Nanosecond)
		}, StateSucceeded, OutcomeBuilt},
		{"validity checked at the final observation instant", func(e *Evidence) {
			e.Output.CheckedAt = last(*e)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"validity checked before the final observation (clock step back)", func(e *Evidence) {
			e.Output.CheckedAt = last(*e).Add(-time.Nanosecond)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"validity checked between observations", func(e *Evidence) {
			e.Output.CheckedAt = e.Observations[0].At.Add(time.Nanosecond)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"buildStarts 1", func(e *Evidence) { e.Monitor.BuildStarts = ptr(1) }, StateSucceeded, OutcomeBuilt},
		{"buildStarts 0", func(e *Evidence) { e.Monitor.BuildStarts = ptr(0) }, StateSucceeded, OutcomeAlreadyPresent},
		{"buildStarts -1", func(e *Evidence) { e.Monitor.BuildStarts = ptr(-1) }, StateUncertain, OutcomeEvidenceIncomplete},
		{"unbalancedStarts 0", func(e *Evidence) { e.Monitor.UnbalancedStarts = ptr(0) }, StateSucceeded, OutcomeBuilt},
		{"unbalancedStarts 1", func(e *Evidence) { e.Monitor.UnbalancedStarts = ptr(1) }, StateUncertain, OutcomeCompletionNotObserved},
		{"unbalancedStarts -1", func(e *Evidence) { e.Monitor.UnbalancedStarts = ptr(-1) }, StateUncertain, OutcomeEvidenceIncomplete},
		{"exit code 0", func(*Evidence) {}, StateSucceeded, OutcomeBuilt},
		{"exit code 1 with a valid output", func(e *Evidence) {
			e.Client.T1.Exit = &ClientExit{Code: ptr(1)}
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"single observation", func(e *Evidence) {
			e.Observations = e.Observations[1:]
		}, StateSucceeded, OutcomeBuilt},
		{"zero committedAt", func(e *Evidence) { e.CommittedAt = time.Time{} }, StateUncertain, OutcomeEvidenceIncomplete},
	}
	for _, c := range cases {
		e := success()
		c.mut(&e)
		want(t, c.name, e, c.state, c.outcome)
	}
}

// TestMissingVersusNegative: a recorded negative is evidence; a missing
// field is not. The same field gives a different row in each case.
func TestMissingVersusNegative(t *testing.T) {
	cases := []struct {
		field             string
		missing, negative func(*Evidence)
	}{
		{
			"output.valid",
			func(e *Evidence) { e.Output.Valid = nil },
			func(e *Evidence) { e.Output.Valid = ptr(false) },
		},
		{
			"output.printedRoot",
			func(e *Evidence) { e.Output.PrintedRoot = nil },
			func(e *Evidence) { e.Output.PrintedRoot = ptr("") },
		},
		{
			"output.readlink",
			func(e *Evidence) { e.Output.Readlink = nil },
			func(e *Evidence) { e.Output.Readlink = ptr("") },
		},
		{
			"termination.t2",
			func(e *Evidence) { e.Termination.T2 = nil },
			func(e *Evidence) { setTerm(e, false, true, true) },
		},
		{
			"monitor.missingListMatches",
			func(e *Evidence) { e.Monitor.MissingListMatches = nil },
			func(e *Evidence) { e.Monitor.MissingListMatches = ptr(false) },
		},
		{
			"root.verified",
			func(e *Evidence) { e.Root.Verified = nil },
			func(e *Evidence) { e.Root.Verified = ptr(false) },
		},
		{
			"client.t1 path",
			func(e *Evidence) { e.Client.T1.Path = "" },
			func(e *Evidence) { e.Client.T1 = &T1{Path: T1PathNone} },
		},
	}
	for _, c := range cases {
		m, n := success(), success()
		c.missing(&m)
		c.negative(&n)
		if got := Classify(m); got.Outcome != OutcomeEvidenceIncomplete {
			t.Errorf("%s missing: %+v, want evidence-incomplete", c.field, got)
		}
		got := Classify(n)
		if got.Outcome == OutcomeEvidenceIncomplete || got.State == StateSucceeded {
			t.Errorf("%s recorded negative: %+v, want a non-row-1, non-SUCCEEDED result", c.field, got)
		}
	}
}

// TestAlreadyPresentNeedsCompleteMonitor: buildStarts == 0 yields
// already-present only with a complete, valid monitor; otherwise the
// count is not used.
func TestAlreadyPresentNeedsCompleteMonitor(t *testing.T) {
	for _, s := range []string{MonitorInvalid, MonitorIncomplete, MonitorCrashed, MonitorInterrupted} {
		e := success()
		e.Monitor.BuildStarts = ptr(0)
		e.Monitor.Status = s
		want(t, "buildStarts 0, monitor "+s, e, StateUncertain, "monitor-"+s)
	}
	for name, mut := range map[string]func(*Evidence){
		"count missing":      func(e *Evidence) { e.Monitor.BuildStarts = nil },
		"status missing":     func(e *Evidence) { e.Monitor.Status = "" },
		"unbalanced missing": func(e *Evidence) { e.Monitor.UnbalancedStarts = nil },
		"monitor missing":    func(e *Evidence) { e.Monitor = nil },
	} {
		e := success()
		if e.Monitor != nil {
			e.Monitor.BuildStarts = ptr(0)
		}
		mut(&e)
		want(t, "buildStarts 0, "+name, e, StateUncertain, OutcomeEvidenceIncomplete)
	}
	// Inconsistent monitor evidence: zero starts counted but one start
	// without a stop, or a differing missing list.
	e := success()
	e.Monitor.BuildStarts = ptr(0)
	e.Monitor.UnbalancedStarts = ptr(1)
	want(t, "buildStarts 0, one unbalanced start", e, StateUncertain, OutcomeCompletionNotObserved)
	e = success()
	e.Monitor.BuildStarts = ptr(0)
	e.Monitor.MissingListMatches = ptr(false)
	want(t, "buildStarts 0, missing list differs", e, StateUncertain, OutcomeCompletionNotObserved)
}

// TestUnapprovedBuildStartIsNotCounted: the classifier never sees an
// unapproved build start as part of the count. The monitor records it as
// a violation (§6), which prevents SUCCEEDED whatever buildStarts says.
// (Attribution itself is tested with the monitor parser.)
func TestUnapprovedBuildStartIsNotCounted(t *testing.T) {
	for _, starts := range []int{0, 1} {
		e := success()
		e.Monitor.BuildStarts = ptr(starts)
		e.Monitor.Violation = "unapproved build start"
		want(t, "unapproved start, output valid", e, StateUncertain, OutcomeCompletionNotObserved)
		e.Output.Valid = ptr(false)
		want(t, "unapproved start, output invalid", e, StateFailed, OutcomePolicyViolation)
	}
}

// TestRegistrationProvenance: expected root values come from the
// registration of the build being classified; observed values that differ
// never succeed; missing or mismatched registration identity fails closed.
func TestRegistrationProvenance(t *testing.T) {
	const id = "hb-20261127T120000Z-a1b2c3"
	root, err := ExpectedRoot(id, RegisteredRoot{BuildID: id, OutPath: outPath})
	if err != nil {
		t.Fatal(err)
	}
	if root.Link != rootLink || root.Path != outPath || root.Verified != nil {
		t.Fatalf("ExpectedRoot = %+v", root)
	}
	e := success()
	root.Verified = ptr(true)
	e.Root = &root
	want(t, "registration matches observations", e, StateSucceeded, OutcomeBuilt)

	otherOut := "/nix/store/" + strings.Repeat("c", 32) + "-nixos-system-hv-01"
	// Observations that differ from the registered expectation. The
	// observed values are recorded as observed, never copied into Root.
	for name, mut := range map[string]func(*Evidence){
		"observed link points elsewhere": func(e *Evidence) { e.Output.Readlink = ptr(otherOut) },
		"observed printed root of another build": func(e *Evidence) {
			e.Output.PrintedRoot = ptr(BuildRootLink("hb-20261127T120000Z-ffffff"))
		},
		"observed printed store path": func(e *Evidence) { e.Output.PrintedRoot = ptr(outPath) },
	} {
		e := success()
		e.Root = &Root{Verified: ptr(true), Link: root.Link, Path: root.Path}
		mut(&e)
		want(t, name, e, StateUncertain, OutcomeCompletionNotObserved)
	}
	// A registration for another output: the observations match the
	// build that actually ran, not the registration, so no success.
	reg2, err := ExpectedRoot(id, RegisteredRoot{BuildID: id, OutPath: otherOut})
	if err != nil {
		t.Fatal(err)
	}
	e = success()
	reg2.Verified = ptr(true)
	e.Root = &reg2
	want(t, "registered output differs from observed", e, StateUncertain, OutcomeCompletionNotObserved)

	for name, c := range map[string]struct {
		id  string
		reg RegisteredRoot
	}{
		"registration of another build": {id, RegisteredRoot{BuildID: "hb-20261127T120000Z-ffffff", OutPath: outPath}},
		"no build ID in registration":   {id, RegisteredRoot{OutPath: outPath}},
		"malformed build ID":            {"hb-1", RegisteredRoot{BuildID: "hb-1", OutPath: outPath}},
		"no output path":                {id, RegisteredRoot{BuildID: id}},
		"derivation as output path":     {id, RegisteredRoot{BuildID: id, OutPath: outPath + ".drv"}},
		"non-store output path":         {id, RegisteredRoot{BuildID: id, OutPath: "/tmp/x"}},
		"path traversal in output path": {id, RegisteredRoot{BuildID: id, OutPath: "/nix/store/../etc/passwd"}},
	} {
		if _, err := ExpectedRoot(c.id, c.reg); !errors.Is(err, ErrRegistration) {
			t.Errorf("%s: err = %v, want ErrRegistration", name, err)
		}
	}

	// Malformed expected values that reached the evidence anyway: row 1.
	for name, r := range map[string]Root{
		"link outside the roots directory": {Link: "/tmp/builds/" + id, Path: outPath},
		"link with a malformed ID":         {Link: GCRootsDir + "/builds/x", Path: outPath},
		"input root, not a build root":     {Link: GCRootsDir + "/inputs/" + id + "/x", Path: outPath},
		"derivation as expected path":      {Link: rootLink, Path: outPath + ".drv"},
	} {
		e := success()
		r.Verified = ptr(true)
		e.Root = &r
		e.Output.PrintedRoot, e.Output.Readlink = ptr(r.Link), ptr(r.Path)
		want(t, name, e, StateUncertain, OutcomeEvidenceIncomplete)
	}
}
