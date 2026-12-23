package hostbuild

import "fmt"

// ClassifierVersion is recorded in every TERMINAL journal record (§12.2).
// It changes whenever Classify's table changes.
const ClassifierVersion = 1

// Build states (CLAUDE.md §9, plus UNCERTAIN, ADR-0028).
const (
	StatePending    = "PENDING"
	StateValidating = "VALIDATING"
	StatePlanning   = "PLANNING"
	StateBuilding   = "BUILDING"
	StateSucceeded  = "SUCCEEDED"
	StateFailed     = "FAILED"
	StateUncertain  = "UNCERTAIN"
)

// Outcomes produced by Classify (§2). Monitor statuses other than complete
// produce "monitor-<status>".
const (
	OutcomeEvidenceIncomplete    = "evidence-incomplete"
	OutcomeControllerRestart     = "controller-restart"
	OutcomeDaemonRestarted       = "daemon-restarted"
	OutcomeBuilt                 = "built"
	OutcomeAlreadyPresent        = "already-present"
	OutcomeCompletionNotObserved = "completion-not-observed"
	OutcomeTerminationUnproven   = "termination-unproven"
	OutcomePolicyViolation       = "policy-violation"
	OutcomeTimedOut              = "timed-out"
	OutcomeBuildFailed           = "build-failed"
	OutcomeInterrupted           = "interrupted"
	OutcomeUnclassified          = "unclassified"
)

// Classification is the result of Classify: a terminal state, its outcome,
// the table row that matched, and the reasons (missing evidence, or the
// success conditions that did not hold) in a fixed order.
type Classification struct {
	State   string   `json:"state"`
	Outcome string   `json:"outcome"`
	Row     int      `json:"row"`
	Reasons []string `json:"reasons,omitempty"`
}

// Classify is the one pure, deterministic classifier of the design (§2).
// It has no clock, filesystem or "is recovery" input: the live path,
// shutdown, startup recovery and the resolve status display all call it on
// committed evidence and must get the same result. The first matching row
// wins.
func Classify(e Evidence) Classification {
	// Row 2. Rows 1 and 2 are mutually exclusive (row 1 requires the flag
	// to be false), so testing row 2 first changes nothing.
	if e.ControllerRestartedBeforeEvidenceComplete {
		return Classification{State: StateUncertain, Outcome: OutcomeControllerRestart, Row: 2}
	}
	// Row 1.
	if missing := missingEvidence(e); len(missing) > 0 {
		return Classification{State: StateUncertain, Outcome: OutcomeEvidenceIncomplete, Row: 1, Reasons: missing}
	}
	// Row 3.
	if e.Monitor.Status != MonitorComplete {
		return Classification{State: StateUncertain, Outcome: "monitor-" + e.Monitor.Status, Row: 3}
	}
	// Row 4.
	if e.DaemonInvocation.BeforeStart != e.DaemonInvocation.AfterExit {
		return Classification{State: StateUncertain, Outcome: OutcomeDaemonRestarted, Row: 4}
	}
	// Row 5.
	failed := successConditionsNotHeld(e)
	if len(failed) == 0 {
		outcome := OutcomeAlreadyPresent
		if *e.Monitor.BuildStarts > 0 {
			outcome = OutcomeBuilt
		}
		return Classification{State: StateSucceeded, Outcome: outcome, Row: 5}
	}
	// Row 6.
	if *e.Output.Valid {
		return Classification{State: StateUncertain, Outcome: OutcomeCompletionNotObserved, Row: 6, Reasons: failed}
	}
	// Row 7.
	if notEstablished := terminationNotEstablished(e); len(notEstablished) > 0 {
		return Classification{State: StateUncertain, Outcome: OutcomeTerminationUnproven, Row: 7, Reasons: notEstablished}
	}
	// Rows 8–11: T1–T4 established, output invalid (both hold here).
	switch {
	case violationObserved(e):
		return Classification{State: StateFailed, Outcome: OutcomePolicyViolation, Row: 8}
	case e.KillReason == KillDeadline:
		return Classification{State: StateFailed, Outcome: OutcomeTimedOut, Row: 9}
	case e.KillReason == "" && clientNixError(e):
		return Classification{State: StateFailed, Outcome: OutcomeBuildFailed, Row: 10}
	case e.KillReason != "":
		return Classification{State: StateFailed, Outcome: OutcomeInterrupted, Row: 11}
	}
	// Row 12.
	return Classification{State: StateUncertain, Outcome: OutcomeUnclassified, Row: 12}
}

// missingEvidence lists required evidence that is not recorded or is
// ambiguous (row 1), in a fixed order. "Required" means recorded, not
// favorable: a recorded "not established" is evidence, not missing.
func missingEvidence(e Evidence) []string {
	var m []string
	add := func(s string) { m = append(m, s) }

	if e.Schema != EvidenceSchema {
		add("schema")
	}
	if e.CommittedAt.IsZero() {
		add("committedAt")
	}
	if e.ControllerInvocation == "" {
		add("controllerInvocation")
	}
	if e.BootID == "" {
		add("bootId")
	}
	if e.KillReason != "" && !tokenPattern.MatchString(e.KillReason) {
		add("killReason: ambiguous")
	}

	switch {
	case e.Client == nil:
		add("client")
	case e.Client.T1 == nil:
		add("client.t1")
	default:
		t1 := e.Client.T1
		switch t1.Path {
		case T1PathA:
			if t1.PathB != nil {
				add("client.t1: ambiguous (Path A with a Path B result)")
			}
			switch {
			case t1.Exit == nil:
				add("client.t1.exit")
			case (t1.Exit.Code == nil) == (t1.Exit.Signal == ""):
				add("client.t1.exit: ambiguous (need exactly one of code and signal)")
			}
		case T1PathB:
			if t1.Exit != nil {
				add("client.t1: ambiguous (Path B with an exit status)")
			}
			switch {
			case t1.PathB == nil:
				add("client.t1.pathB")
			case t1.PathB.B5 != B5Clean && t1.PathB.B5 != B5Found && t1.PathB.B5 != B5Ambiguous:
				add("client.t1.pathB.b5")
			case t1.PathB.Established && t1.PathB.B5 != B5Clean:
				add("client.t1.pathB: ambiguous (established without a clean B5 scan)")
			}
		case T1PathNone:
			if t1.Exit != nil || t1.PathB != nil {
				add("client.t1: ambiguous (no path with path evidence)")
			}
		default:
			add("client.t1.path")
		}
	}

	if e.Monitor == nil {
		add("monitor")
	} else {
		switch e.Monitor.Status {
		case MonitorComplete, MonitorInvalid, MonitorIncomplete, MonitorCrashed, MonitorInterrupted:
		default:
			add("monitor.status")
		}
		if e.Monitor.BuildStarts == nil || *e.Monitor.BuildStarts < 0 {
			add("monitor.buildStarts")
		}
		if e.Monitor.UnbalancedStarts == nil || *e.Monitor.UnbalancedStarts < 0 {
			add("monitor.unbalancedStarts")
		}
		if e.Monitor.MissingListMatches == nil {
			add("monitor.missingListMatches")
		}
	}

	if e.Termination == nil {
		add("termination")
	} else {
		for _, c := range []struct {
			name string
			c    *Condition
		}{{"termination.t2", e.Termination.T2}, {"termination.t3", e.Termination.T3}, {"termination.t4", e.Termination.T4}} {
			if c.c == nil {
				add(c.name)
			}
		}
		termRecorded := e.Termination.T2 != nil && e.Termination.T3 != nil && e.Termination.T4 != nil
		if len(e.Observations) == 0 {
			add("observations")
		} else if termRecorded && !terminationIsLastObservation(e) {
			add("termination: ambiguous (differs from the final observation)")
		}
	}

	if e.DaemonInvocation == nil || e.DaemonInvocation.BeforeStart == "" || e.DaemonInvocation.AfterExit == "" {
		add("daemonInvocation")
	}

	if e.Output == nil {
		add("output")
	} else {
		if e.Output.PrintedRoot == nil {
			add("output.printedRoot")
		}
		if e.Output.Readlink == nil {
			add("output.readlink")
		}
		if e.Output.Valid == nil {
			add("output.valid")
		}
		if e.Output.CheckedAt.IsZero() {
			add("output.checkedAt")
		}
	}

	switch {
	case e.Root == nil || e.Root.Verified == nil:
		add("root.verified")
	case e.Root.Link == "" || e.Root.Path == "":
		add("root: expected link or path not recorded")
	case !validExpectedRoot(e.Root):
		add("root: ambiguous (expected link or path malformed)")
	}
	return m
}

func terminationIsLastObservation(e Evidence) bool {
	last := e.Observations[len(e.Observations)-1]
	if last.T2 == nil || last.T3 == nil || last.T4 == nil || last.At.IsZero() {
		return false
	}
	return last.T2.Established == e.Termination.T2.Established &&
		last.T3.Established == e.Termination.T3.Established &&
		last.T4.Established == e.Termination.T4.Established
}

// t1Established reports T1 by Path A (an exit was recorded) or Path B
// (B1–B6 hold, B5 clean). Call only on evidence without missing fields.
func t1Established(e Evidence) bool {
	t1 := e.Client.T1
	switch t1.Path {
	case T1PathA:
		return t1.Exit != nil
	case T1PathB:
		return t1.PathB != nil && t1.PathB.Established && t1.PathB.B5 == B5Clean
	}
	return false
}

// terminationNotEstablished lists the T1–T4 conditions not established.
func terminationNotEstablished(e Evidence) []string {
	var r []string
	if !t1Established(e) {
		r = append(r, "T1 not established")
	}
	if !e.Termination.T2.Established {
		r = append(r, "T2 not established")
	}
	if !e.Termination.T3.Established {
		r = append(r, "T3 not established")
	}
	if !e.Termination.T4.Established {
		r = append(r, "T4 not established")
	}
	return r
}

func violationObserved(e Evidence) bool {
	return e.Monitor.Violation != "" || e.KillReason == KillViolation || !*e.Monitor.MissingListMatches
}

// clientNixError reports that the client exited by itself (Path A) with a
// non-zero status.
func clientNixError(e Evidence) bool {
	t1 := e.Client.T1
	return t1.Path == T1PathA && t1.Exit != nil && t1.Exit.Code != nil && *t1.Exit.Code != 0
}

// successConditionsNotHeld lists SC1–SC10 (§2 row 5) that do not hold, in
// order. Each is required; none is implied by another.
func successConditionsNotHeld(e Evidence) []string {
	var r []string
	t1 := e.Client.T1
	if t1.Path != T1PathA || t1.Exit == nil || t1.Exit.Code == nil || *t1.Exit.Code != 0 {
		r = append(r, "SC1: T1 not established through Path A with exit status 0")
	}
	if !e.Termination.T2.Established {
		r = append(r, "SC2: T2 not established")
	}
	if !e.Termination.T3.Established {
		r = append(r, "SC3: T3 not established")
	}
	if !e.Termination.T4.Established {
		r = append(r, "SC4: T4 not established")
	}
	if e.Monitor.Status != MonitorComplete {
		r = append(r, "SC5: monitor not complete")
	}
	if *e.Monitor.UnbalancedStarts != 0 {
		r = append(r, fmt.Sprintf("SC6: %d build starts without a stop", *e.Monitor.UnbalancedStarts))
	}
	if violationObserved(e) {
		r = append(r, "SC7: policy violation observed")
	}
	if !sc8(e) {
		r = append(r, "SC8: printed root, link target or post-termination validity check does not match")
	}
	if e.DaemonInvocation.BeforeStart != e.DaemonInvocation.AfterExit {
		r = append(r, "SC9: daemon InvocationID changed")
	}
	if !*e.Root.Verified {
		r = append(r, "SC10: build root not verified")
	}
	return r
}

// sc8: the client printed exactly the expected root link; readlink of that
// link is exactly the expected output path; that path is valid; and the
// validity check was performed after the final T2–T4 observation (which,
// with SC1–SC4, is after T1–T4 were established). No other matching.
func sc8(e Evidence) bool {
	o := e.Output
	last := e.Observations[len(e.Observations)-1]
	return *o.PrintedRoot == e.Root.Link &&
		*o.Readlink == e.Root.Path &&
		*o.Valid &&
		o.CheckedAt.After(last.At)
}
