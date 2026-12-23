package hostbuild

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

var (
	t0       = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	rootLink = GCRootsDir + "/builds/hb-20261127T120000Z-a1b2c3"
	outPath  = "/nix/store/" + strings.Repeat("b", 32) + "-nixos-system-hv-01"
)

func ptr[T any](v T) *T { return &v }

func cond(ok bool) *Condition {
	if ok {
		return &Condition{Established: true}
	}
	return &Condition{Established: false, Reason: "worker present"}
}

// success returns complete evidence for a successful build (C4): every one
// of SC1–SC10 holds.
func success() Evidence {
	return Evidence{
		Schema:               EvidenceSchema,
		CommittedAt:          t0.Add(5 * time.Second),
		ControllerInvocation: "inv-controller",
		BootID:               "boot-1",
		Client: &Client{
			Identity: &ClientIdentity{PID: 4242, StartTicks: 99, BootID: "boot-1"},
			Gate:     &Gate{Released: true},
			T1:       &T1{Path: T1PathA, Exit: &ClientExit{Code: ptr(0)}},
		},
		Monitor: &Monitor{
			Status: MonitorComplete, Records: 12, EvidenceSha256: strings.Repeat("0", 64),
			BuildStarts: ptr(1), UnbalancedStarts: ptr(0), MissingListMatches: ptr(true),
		},
		Observations: []Observation{
			{At: t0.Add(time.Second), T2: cond(false), T3: cond(true), T4: &T4Observation{Established: true}},
			{At: t0.Add(2 * time.Second), T2: cond(true), T3: cond(true), T4: &T4Observation{Established: true}},
		},
		Termination:      &Termination{T2: cond(true), T3: cond(true), T4: cond(true)},
		DaemonInvocation: &DaemonInvocation{BeforeStart: "inv-d1", AfterExit: "inv-d1"},
		Output: &Output{
			PrintedRoot: ptr(rootLink), Readlink: ptr(outPath), Valid: ptr(true),
			CheckedAt: t0.Add(3 * time.Second),
		},
		Root: &Root{Verified: ptr(true), Link: rootLink, Path: outPath},
	}
}

// failedBuild returns complete evidence of a build that failed by itself:
// T1–T4 established, Nix error exit, no output, no root.
func failedBuild() Evidence {
	e := success()
	e.Client.T1.Exit = &ClientExit{Code: ptr(1)}
	e.Output.PrintedRoot = ptr("")
	e.Output.Readlink = ptr("")
	e.Output.Valid = ptr(false)
	e.Root.Verified = ptr(false)
	return e
}

// setTerm sets the final observation and termination to the same values.
func setTerm(e *Evidence, t2, t3, t4 bool) {
	last := &e.Observations[len(e.Observations)-1]
	last.T2, last.T3, last.T4 = cond(t2), cond(t3), &T4Observation{Established: t4}
	e.Termination = &Termination{T2: cond(t2), T3: cond(t3), T4: cond(t4)}
}

func want(t *testing.T, name string, e Evidence, state, outcome string) {
	t.Helper()
	got := Classify(e)
	if got.State != state || got.Outcome != outcome {
		t.Errorf("%s: Classify = %s %s (row %d, reasons %q), want %s %s",
			name, got.State, got.Outcome, got.Row, got.Reasons, state, outcome)
	}
}

// TestClassifierC1toC15 covers the named classifier tests (§2; C1–C10 from
// revision 9, C11–C14 from revision 11, C15 from revision 12).
func TestClassifierC1toC15(t *testing.T) {
	cases := []struct {
		name           string
		mut            func(*Evidence)
		state, outcome string
	}{
		{"C1 monitor incomplete, output invalid, T1–T4", func(e *Evidence) {
			*e = failedBuild()
			e.Monitor.Status = MonitorIncomplete
		}, StateUncertain, "monitor-incomplete"},
		{"C2 monitor incomplete, output valid, T1–T4", func(e *Evidence) {
			e.Monitor.Status = MonitorIncomplete
		}, StateUncertain, "monitor-incomplete"},
		{"C3 monitor complete, output invalid, T1–T4, Nix error exit", func(e *Evidence) {
			*e = failedBuild()
		}, StateFailed, OutcomeBuildFailed},
		{"C4 all SUCCEEDED conditions", func(*Evidence) {}, StateSucceeded, OutcomeBuilt},
		{"C4 nothing built", func(e *Evidence) {
			e.Monitor.BuildStarts = ptr(0)
		}, StateSucceeded, OutcomeAlreadyPresent},
		{"C5 violation, T1–T4, output invalid", func(e *Evidence) {
			*e = failedBuild()
			e.Monitor.Violation = "activity type 101"
			e.KillReason = KillViolation
			e.Client.T1.Exit = &ClientExit{Signal: "KILL"}
		}, StateFailed, OutcomePolicyViolation},
		{"C6 violation, T2 not established", func(e *Evidence) {
			*e = failedBuild()
			e.Monitor.Violation = "activity type 108"
			e.KillReason = KillViolation
			e.Client.T1.Exit = &ClientExit{Signal: "KILL"}
			setTerm(e, false, true, true)
		}, StateUncertain, OutcomeTerminationUnproven},
		{"C7 violation recorded, then monitor crashed", func(e *Evidence) {
			e.Monitor.Violation = "activity type 101"
			e.Monitor.Status = MonitorCrashed
		}, StateUncertain, "monitor-crashed"},
		{"C8 output valid, exit 0, InvocationID changed", func(e *Evidence) {
			e.DaemonInvocation.AfterExit = "inv-d2"
		}, StateUncertain, OutcomeDaemonRestarted},
		{"C9 output valid, one start without stop", func(e *Evidence) {
			e.Monitor.UnbalancedStarts = ptr(1)
		}, StateUncertain, OutcomeCompletionNotObserved},
		// C10 (each field removed in turn) is TestClassifierC10.
		{"C11 T2 alone not established, all else successful", func(e *Evidence) {
			setTerm(e, false, true, true)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"C12 T3 alone not established, all else successful", func(e *Evidence) {
			setTerm(e, true, false, true)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"C13 T4 alone not established, all else successful", func(e *Evidence) {
			setTerm(e, true, true, false)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"C14 T1 by Path B, all else successful", func(e *Evidence) {
			e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{Established: true, B5: B5Clean}}
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"C15a client printed the store path, not the root link", func(e *Evidence) {
			e.Output.PrintedRoot = ptr(outPath)
		}, StateUncertain, OutcomeCompletionNotObserved},
		{"C15b readlink differs from the expected path", func(e *Evidence) {
			e.Output.Readlink = ptr("/nix/store/" + strings.Repeat("c", 32) + "-other")
		}, StateUncertain, OutcomeCompletionNotObserved},
	}
	for _, c := range cases {
		e := success()
		c.mut(&e)
		want(t, c.name, e, c.state, c.outcome)
	}
}

// TestClassifierC10: each required evidence field removed in turn gives
// UNCERTAIN evidence-incomplete, never SUCCEEDED or FAILED.
func TestClassifierC10(t *testing.T) {
	removals := map[string]func(*Evidence){
		"committedAt":                  func(e *Evidence) { e.CommittedAt = time.Time{} },
		"controllerInvocation":         func(e *Evidence) { e.ControllerInvocation = "" },
		"bootId":                       func(e *Evidence) { e.BootID = "" },
		"client":                       func(e *Evidence) { e.Client = nil },
		"client.t1":                    func(e *Evidence) { e.Client.T1 = nil },
		"client.t1.path":               func(e *Evidence) { e.Client.T1.Path = "" },
		"client.t1.exit":               func(e *Evidence) { e.Client.T1.Exit = nil },
		"client.t1.exit.code":          func(e *Evidence) { e.Client.T1.Exit.Code = nil },
		"monitor":                      func(e *Evidence) { e.Monitor = nil },
		"monitor.status":               func(e *Evidence) { e.Monitor.Status = "" },
		"monitor.buildStarts":          func(e *Evidence) { e.Monitor.BuildStarts = nil },
		"monitor.unbalancedStarts":     func(e *Evidence) { e.Monitor.UnbalancedStarts = nil },
		"monitor.missingListMatches":   func(e *Evidence) { e.Monitor.MissingListMatches = nil },
		"observations":                 func(e *Evidence) { e.Observations = nil },
		"observations[last].t2":        func(e *Evidence) { e.Observations[1].T2 = nil },
		"observations[last].at":        func(e *Evidence) { e.Observations[1].At = time.Time{} },
		"termination":                  func(e *Evidence) { e.Termination = nil },
		"termination.t2":               func(e *Evidence) { e.Termination.T2 = nil },
		"termination.t3":               func(e *Evidence) { e.Termination.T3 = nil },
		"termination.t4":               func(e *Evidence) { e.Termination.T4 = nil },
		"daemonInvocation":             func(e *Evidence) { e.DaemonInvocation = nil },
		"daemonInvocation.beforeStart": func(e *Evidence) { e.DaemonInvocation.BeforeStart = "" },
		"daemonInvocation.afterExit":   func(e *Evidence) { e.DaemonInvocation.AfterExit = "" },
		"output":                       func(e *Evidence) { e.Output = nil },
		"output.printedRoot":           func(e *Evidence) { e.Output.PrintedRoot = nil },
		"output.readlink":              func(e *Evidence) { e.Output.Readlink = nil },
		"output.valid":                 func(e *Evidence) { e.Output.Valid = nil },
		"output.checkedAt":             func(e *Evidence) { e.Output.CheckedAt = time.Time{} },
		"root":                         func(e *Evidence) { e.Root = nil },
		"root.verified":                func(e *Evidence) { e.Root.Verified = nil },
		"root.link":                    func(e *Evidence) { e.Root.Link = "" },
		"root.path":                    func(e *Evidence) { e.Root.Path = "" },
	}
	ambiguities := map[string]func(*Evidence){
		"exit with code and signal":          func(e *Evidence) { e.Client.T1.Exit.Signal = "TERM" },
		"Path A with a Path B result":        func(e *Evidence) { e.Client.T1.PathB = &PathB{Established: true, B5: B5Clean} },
		"Path B established, B5 found":       func(e *Evidence) { e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{Established: true, B5: B5Found}} },
		"Path B unknown B5 outcome":          func(e *Evidence) { e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{B5: "maybe"}} },
		"termination differs from last obs.": func(e *Evidence) { e.Observations[1].T2 = cond(false) },
		"unknown monitor status":             func(e *Evidence) { e.Monitor.Status = "fine" },
		"negative unbalanced starts":         func(e *Evidence) { e.Monitor.UnbalancedStarts = ptr(-1) },
		"malformed kill reason":              func(e *Evidence) { e.KillReason = "Dead Line" },
	}
	for _, set := range []map[string]func(*Evidence){removals, ambiguities} {
		for name, mut := range set {
			for _, base := range []func() Evidence{success, failedBuild} {
				e := base()
				mut(&e)
				got := Classify(e)
				if got.State != StateUncertain || got.Outcome != OutcomeEvidenceIncomplete || len(got.Reasons) == 0 {
					t.Errorf("%s: Classify = %+v, want UNCERTAIN evidence-incomplete with reasons", name, got)
				}
			}
		}
	}
}

// TestClassifierRequiredFieldsRow1 (S8-MON10, "each required field
// removed → row 1"): every required field that missingEvidence checks is
// removed on its own, from a complete fixture of each evidence path it
// applies to (Path A succeeded and failed, Path B established and not,
// no path), and the real classifier must give row 1 (UNCERTAIN
// evidence-incomplete) with exactly that check's reason. A combined
// removal never stands in for an individual one. The final loop shows
// every required-field check of missingEvidence was reached.
func TestClassifierRequiredFieldsRow1(t *testing.T) {
	pathB := func(established bool) func() Evidence {
		return func() Evidence {
			e := success()
			if established {
				e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{Established: true, B5: B5Clean}}
			} else {
				e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{B5: B5Ambiguous}}
			}
			return e
		}
	}
	noPath := func() Evidence { e := failedBuild(); e.Client.T1 = &T1{Path: T1PathNone}; return e }
	pathA := map[string]func() Evidence{"Path A succeeded": success, "Path A failed": failedBuild}
	pathBs := map[string]func() Evidence{"Path B established": pathB(true), "Path B not established": pathB(false)}
	all := map[string]func() Evidence{"no path": noPath}
	for _, m := range []map[string]func() Evidence{pathA, pathBs} {
		for k, v := range m {
			all[k] = v
		}
	}
	const ambiguousTermination = "termination: ambiguous (differs from the final observation)"
	last := func(e *Evidence) *Observation { return &e.Observations[len(e.Observations)-1] }
	cases := []struct {
		field  string
		bases  map[string]func() Evidence
		remove func(*Evidence)
		reason string
	}{
		{"schema", all, func(e *Evidence) { e.Schema = "" }, "schema"},
		{"committedAt", all, func(e *Evidence) { e.CommittedAt = time.Time{} }, "committedAt"},
		{"controllerInvocation", all, func(e *Evidence) { e.ControllerInvocation = "" }, "controllerInvocation"},
		{"bootId", all, func(e *Evidence) { e.BootID = "" }, "bootId"},
		{"client", all, func(e *Evidence) { e.Client = nil }, "client"},
		{"client.t1", all, func(e *Evidence) { e.Client.T1 = nil }, "client.t1"},
		{"client.t1.path", all, func(e *Evidence) { e.Client.T1.Path = "" }, "client.t1.path"},
		{"client.t1.exit", pathA, func(e *Evidence) { e.Client.T1.Exit = nil }, "client.t1.exit"},
		{"client.t1.exit.code", pathA, func(e *Evidence) { e.Client.T1.Exit.Code = nil }, "client.t1.exit: ambiguous (need exactly one of code and signal)"},
		{"client.t1.pathB", pathBs, func(e *Evidence) { e.Client.T1.PathB = nil }, "client.t1.pathB"},
		{"client.t1.pathB.b5", pathBs, func(e *Evidence) { e.Client.T1.PathB.B5 = "" }, "client.t1.pathB.b5"},
		{"monitor", all, func(e *Evidence) { e.Monitor = nil }, "monitor"},
		{"monitor.status", all, func(e *Evidence) { e.Monitor.Status = "" }, "monitor.status"},
		{"monitor.buildStarts", all, func(e *Evidence) { e.Monitor.BuildStarts = nil }, "monitor.buildStarts"},
		{"monitor.unbalancedStarts", all, func(e *Evidence) { e.Monitor.UnbalancedStarts = nil }, "monitor.unbalancedStarts"},
		{"monitor.missingListMatches", all, func(e *Evidence) { e.Monitor.MissingListMatches = nil }, "monitor.missingListMatches"},
		{"termination", all, func(e *Evidence) { e.Termination = nil }, "termination"},
		{"termination.t2", all, func(e *Evidence) { e.Termination.T2 = nil }, "termination.t2"},
		{"termination.t3", all, func(e *Evidence) { e.Termination.T3 = nil }, "termination.t3"},
		{"termination.t4", all, func(e *Evidence) { e.Termination.T4 = nil }, "termination.t4"},
		{"observations", all, func(e *Evidence) { e.Observations = nil }, "observations"},
		{"observations[last].at", all, func(e *Evidence) { last(e).At = time.Time{} }, ambiguousTermination},
		{"observations[last].t2", all, func(e *Evidence) { last(e).T2 = nil }, ambiguousTermination},
		{"observations[last].t3", all, func(e *Evidence) { last(e).T3 = nil }, ambiguousTermination},
		{"observations[last].t4", all, func(e *Evidence) { last(e).T4 = nil }, ambiguousTermination},
		{"daemonInvocation", all, func(e *Evidence) { e.DaemonInvocation = nil }, "daemonInvocation"},
		{"daemonInvocation.beforeStart", all, func(e *Evidence) { e.DaemonInvocation.BeforeStart = "" }, "daemonInvocation"},
		{"daemonInvocation.afterExit", all, func(e *Evidence) { e.DaemonInvocation.AfterExit = "" }, "daemonInvocation"},
		{"output", all, func(e *Evidence) { e.Output = nil }, "output"},
		{"output.printedRoot", all, func(e *Evidence) { e.Output.PrintedRoot = nil }, "output.printedRoot"},
		{"output.readlink", all, func(e *Evidence) { e.Output.Readlink = nil }, "output.readlink"},
		{"output.valid", all, func(e *Evidence) { e.Output.Valid = nil }, "output.valid"},
		{"output.checkedAt", all, func(e *Evidence) { e.Output.CheckedAt = time.Time{} }, "output.checkedAt"},
		{"root", all, func(e *Evidence) { e.Root = nil }, "root.verified"},
		{"root.verified", all, func(e *Evidence) { e.Root.Verified = nil }, "root.verified"},
		{"root.link", all, func(e *Evidence) { e.Root.Link = "" }, "root: expected link or path not recorded"},
		{"root.path", all, func(e *Evidence) { e.Root.Path = "" }, "root: expected link or path not recorded"},
	}
	reached := map[string]bool{}
	for _, c := range cases {
		for name, base := range c.bases {
			e := base()
			if got := Classify(e); got.Row == 1 {
				t.Fatalf("%s: the complete fixture is row 1: %v", name, got.Reasons)
			}
			c.remove(&e)
			got := Classify(e)
			if got.Row != 1 || got.State != StateUncertain || got.Outcome != OutcomeEvidenceIncomplete ||
				len(got.Reasons) != 1 || got.Reasons[0] != c.reason {
				t.Errorf("%s removed (%s): Classify = row %d %s %s %q, want row 1 with reason %q",
					c.field, name, got.Row, got.State, got.Outcome, got.Reasons, c.reason)
				continue
			}
			reached[c.reason] = true
		}
	}
	// Every required-field check of missingEvidence (the ambiguity checks
	// are TestClassifierC10's).
	for _, reason := range []string{
		"schema", "committedAt", "controllerInvocation", "bootId", "client", "client.t1", "client.t1.path",
		"client.t1.exit", "client.t1.exit: ambiguous (need exactly one of code and signal)", "client.t1.pathB", "client.t1.pathB.b5",
		"monitor", "monitor.status", "monitor.buildStarts", "monitor.unbalancedStarts", "monitor.missingListMatches",
		"termination", "termination.t2", "termination.t3", "termination.t4", "observations", ambiguousTermination,
		"daemonInvocation", "output", "output.printedRoot", "output.readlink", "output.valid", "output.checkedAt",
		"root.verified", "root: expected link or path not recorded",
	} {
		if !reached[reason] {
			t.Errorf("required-field check %q never reached by a single removal", reason)
		}
	}
}

// TestClassifierRows reaches every row of the table at least once.
func TestClassifierRows(t *testing.T) {
	cases := []struct {
		row int
		mut func(*Evidence)
	}{
		{1, func(e *Evidence) { e.Root = nil }},
		{2, func(e *Evidence) { *e = Evidence{ControllerRestartedBeforeEvidenceComplete: true} }},
		{3, func(e *Evidence) { e.Monitor.Status = MonitorInterrupted }},
		{4, func(e *Evidence) { e.DaemonInvocation.BeforeStart = "inv-d0" }},
		{5, func(*Evidence) {}},
		{6, func(e *Evidence) { e.Root.Verified = ptr(false) }},
		{7, func(e *Evidence) { *e = failedBuild(); e.Client.T1 = &T1{Path: T1PathNone} }},
		{8, func(e *Evidence) { *e = failedBuild(); e.Monitor.MissingListMatches = ptr(false) }},
		{9, func(e *Evidence) {
			*e = failedBuild()
			e.KillReason = KillDeadline
			e.Client.T1.Exit = &ClientExit{Signal: "KILL"}
		}},
		{10, func(e *Evidence) { *e = failedBuild() }},
		{11, func(e *Evidence) {
			*e = failedBuild()
			e.KillReason = "shutdown"
			e.Client.T1.Exit = &ClientExit{Signal: "TERM"}
		}},
		{12, func(e *Evidence) { *e = failedBuild(); e.Client.T1.Exit = &ClientExit{Code: ptr(0)} }},
		{12, func(e *Evidence) { *e = failedBuild(); e.Client.T1.Exit = &ClientExit{Signal: "SEGV"} }},
		{12, func(e *Evidence) {
			*e = failedBuild()
			e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{Established: true, B5: B5Clean}}
		}},
	}
	for _, c := range cases {
		e := success()
		c.mut(&e)
		if got := Classify(e); got.Row != c.row {
			t.Errorf("want row %d, got %+v", c.row, got)
		}
	}
}

// TestControllerRestartFlag: with the flag set the result is UNCERTAIN
// controller-restart whatever else the evidence says (E2/E5 classifier part).
func TestControllerRestartFlag(t *testing.T) {
	for _, base := range []func() Evidence{success, failedBuild} {
		e := base()
		e.ControllerRestartedBeforeEvidenceComplete = true
		want(t, "restart flag", e, StateUncertain, OutcomeControllerRestart)
	}
}

func TestDecodeEvidence(t *testing.T) {
	data, err := EncodeEvidence(success())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeEvidence(data); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	bad := map[string]string{
		"unknown field":  strings.Replace(string(data), `"bootId"`, `"bootID2":"x","bootId"`, 1),
		"wrong schema":   strings.Replace(string(data), EvidenceSchema, "strata-host-build-evidence/2", 1),
		"trailing data":  string(data) + " {}",
		"not JSON":       "evidence",
		"bad killReason": strings.Replace(string(data), `"killReason":""`, `"killReason":"x y"`, 1),
		"too large":      string(data) + strings.Repeat(" ", MaxEvidenceBytes),
	}
	for name, s := range bad {
		if _, err := DecodeEvidence([]byte(s)); err == nil {
			t.Errorf("%s: decoded without error", name)
		}
	}
	if _, err := EncodeEvidence(Evidence{}); err == nil {
		t.Error("encoding without schema: no error")
	}
}

// randomEvidence draws evidence from a space that covers every table row,
// including missing and ambiguous fields.
func randomEvidence(r *rand.Rand) Evidence {
	var e Evidence
	if r.Intn(2) == 0 {
		e = success()
	} else {
		e = failedBuild()
	}
	pick := func(n int) bool { return r.Intn(n) == 0 }
	if pick(20) {
		e.ControllerRestartedBeforeEvidenceComplete = true
	}
	switch r.Intn(6) {
	case 0:
		e.Client.T1 = &T1{Path: T1PathB, PathB: &PathB{Established: pick(2), B5: []string{B5Clean, B5Found, B5Ambiguous}[r.Intn(3)]}}
	case 1:
		e.Client.T1 = &T1{Path: T1PathNone}
	case 2:
		e.Client.T1.Exit = &ClientExit{Code: ptr(r.Intn(3))}
	case 3:
		e.Client.T1.Exit = &ClientExit{Signal: "KILL"}
	}
	e.KillReason = []string{"", "", KillDeadline, KillViolation, "shutdown"}[r.Intn(5)]
	e.Monitor.Status = []string{MonitorComplete, MonitorComplete, MonitorComplete, MonitorInvalid, MonitorIncomplete, MonitorCrashed, MonitorInterrupted}[r.Intn(7)]
	e.Monitor.BuildStarts = ptr(r.Intn(3))
	e.Monitor.UnbalancedStarts = ptr([]int{0, 0, 0, 1}[r.Intn(4)])
	e.Monitor.MissingListMatches = ptr(!pick(6))
	if pick(6) {
		e.Monitor.Violation = "activity type 101"
	}
	setTerm(&e, !pick(4), !pick(4), !pick(4))
	if pick(8) {
		e.DaemonInvocation.AfterExit = "inv-d2"
	}
	e.Output.Valid = ptr(pick(2))
	if pick(6) {
		e.Output.PrintedRoot = ptr(outPath)
	}
	if pick(6) {
		e.Output.Readlink = ptr("")
	}
	if pick(6) {
		e.Output.CheckedAt = t0 // before the final observation
	}
	e.Root.Verified = ptr(!pick(4))
	if pick(15) {
		e.Root = nil
	}
	if pick(15) {
		e.Termination.T3 = nil
	}
	return e
}

// propertySamples is TestClassifierProperties' sample size (seed 5).
const propertySamples = 200000

// TestClassifierProperties checks the safety invariants of §2 over a large
// random sample (seed 5, reproducible), and:
//
//   - E8 (C-E8), for every sample, row 1 included: the production encoding
//     decodes with the production decoder, re-encodes to the same bytes
//     (the persisted representation is stable), and classifies exactly as
//     before. Classification is a function of the committed evidence
//     alone, so the live path (in-memory evidence), the recovery path
//     (evidence re-read from its committed bytes) and the record view (the
//     same bytes, decoded again) agree.
//   - The restart-flag rule (C-E4): with the flag set the result is row 2,
//     UNCERTAIN controller-restart, whatever else the evidence says, Path B
//     evidence included.
func TestClassifierProperties(t *testing.T) {
	r := rand.New(rand.NewSource(5)) //nolint:gosec // Reproducible test sample, not security.
	rows, tripRows := map[int]int{}, map[int]int{}
	flagged, flaggedPathB, pathB := 0, 0, 0
	for i := 0; i < propertySamples; i++ {
		e := randomEvidence(r)
		c := Classify(e)
		rows[c.Row]++
		isPathB := e.Client != nil && e.Client.T1 != nil && e.Client.T1.Path == T1PathB
		if isPathB {
			pathB++
		}

		// The restart-flag rule (C-E4).
		if e.ControllerRestartedBeforeEvidenceComplete {
			flagged++
			if isPathB {
				flaggedPathB++
			}
			if c.Row != 2 || c.State != StateUncertain || c.Outcome != OutcomeControllerRestart {
				t.Fatalf("restart flag set: Classify = %+v, want row 2 UNCERTAIN controller-restart", c)
			}
		}

		// E8 (C-E8).
		data, err := EncodeEvidence(e)
		if err != nil {
			t.Fatal(err)
		}
		d, err := DecodeEvidence(data)
		if err != nil {
			t.Fatalf("E8: decode: %v\n%s", err, data)
		}
		again, err := EncodeEvidence(d)
		if err != nil || !bytes.Equal(again, data) {
			t.Fatalf("E8: the decoded evidence re-encodes differently (%v):\n%s\n%s", err, data, again)
		}
		if got := Classify(d); !reflect.DeepEqual(got, c) {
			t.Fatalf("E8: classification differs after a round trip: %+v vs %+v\n%s", got, c, data)
		}
		tripRows[c.Row]++

		if !reflect.DeepEqual(Classify(e), c) {
			t.Fatal("Classify is not deterministic")
		}
		raw, _ := json.Marshal(e)
		switch c.State {
		case StateSucceeded:
			if len(successConditionsNotHeld(e)) != 0 || e.ControllerRestartedBeforeEvidenceComplete ||
				e.Client.T1.Path != T1PathA || !*e.Output.Valid || !*e.Root.Verified {
				t.Fatalf("SUCCEEDED without every success condition: %s", raw)
			}
		case StateFailed:
			if *e.Output.Valid || len(terminationNotEstablished(e)) != 0 ||
				e.Monitor.Status != MonitorComplete || e.ControllerRestartedBeforeEvidenceComplete {
				t.Fatalf("FAILED without T1–T4, complete monitor and invalid output: %s", raw)
			}
		case StateUncertain:
		default:
			t.Fatalf("unknown state %q", c.State)
		}
		if e.Client != nil && e.Client.T1 != nil && e.Client.T1.Path == T1PathB && c.State == StateSucceeded {
			t.Fatalf("Path B reached SUCCEEDED: %s", raw)
		}
	}
	for row := 1; row <= 12; row++ {
		if rows[row] == 0 || tripRows[row] != rows[row] {
			t.Errorf("row %d: %d samples, %d round trips", row, rows[row], tripRows[row])
		}
	}
	if flagged == 0 || flaggedPathB == 0 || pathB == 0 {
		t.Errorf("sample lacks restart-flag (%d), flagged Path B (%d) or Path B (%d) evidence", flagged, flaggedPathB, pathB)
	}
	t.Logf("%d samples, all round-tripped; rows %v; Path B %d; restart flag %d (Path B %d)", propertySamples, rows, pathB, flagged, flaggedPathB)
}
