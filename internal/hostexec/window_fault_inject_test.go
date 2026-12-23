//go:build faultinject

package hostexec

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

const windowHelperEnv = "STRATA_HOSTEXEC_WINDOW_HELPER"

// stepObserver: the daemon is idle; T4 is established only from the
// second observation on (a planned lock still held at the first: a
// partial observation). Every T4 call is reported on stdout before it
// returns, so the parent sees how far the window got.
type stepObserver struct{ n int }

func (o *stepObserver) DaemonProcs() ([]int, error) { return []int{100}, nil }

func (o *stepObserver) T4([]hostbuild.PlannedLock) hostbuild.T4Observation {
	o.n++
	fmt.Fprintf(os.Stdout, "observe %d\n", o.n)
	if o.n >= 2 {
		return hostbuild.T4Observation{Established: true, Reason: "no planned lock held"}
	}
	return hostbuild.T4Observation{Reason: "lock held"}
}

// TestWindowFaultHelper is the child of TestWindowFaultPoint (not a test by
// itself). Modes: "realize" runs a whole realization; "window" runs a
// window without a fault point (the resolve window's configuration).
func TestWindowFaultHelper(t *testing.T) {
	mode := os.Getenv(windowHelperEnv)
	switch mode {
	case "":
		t.Skip("helper process only")
	case "realize":
		e := newEnv(t, buildStream(topDrv), 0)
		e.x.Observer = &stepObserver{}
		fmt.Fprintf(os.Stdout, "dir %s\n", e.j.Dir())
		c, err := e.x.Realize(context.Background(), e.j, e.plan)
		fmt.Fprintf(os.Stdout, "returned %s %v\n", c.State, err)
	case "window":
		clk := &clock{t: time.Unix(0, 0)}
		obs, _ := observeWindow(windowInput{
			Observer: &stepObserver{}, MainPID: 100, Now: clk.now, Sleep: clk.sleep,
			Interval: WindowInterval, Bound: WindowBound,
		})
		fmt.Fprintf(os.Stdout, "returned %d\n", len(obs))
	}
}

type helperRun struct {
	lines  []string
	killed bool
	dir    string
}

func (h helperRun) has(line string) bool { return slices.Contains(h.lines, line) }

func runWindowHelper(t *testing.T, mode, fault string) helperRun {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowFaultHelper$") //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), windowHelperEnv+"="+mode, "STRATA_FAULTPOINT="+fault, "STRATA_FAULTPOINT_ACTION=", "TMPDIR="+t.TempDir())
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	h := helperRun{}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		ws, ok := ee.Sys().(syscall.WaitStatus)
		h.killed = ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
		if !h.killed {
			t.Fatalf("helper %s/%s: %v\n%s", mode, fault, err, out.String())
		}
	} else if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		l := sc.Text()
		if d, ok := strings.CutPrefix(l, "dir "); ok {
			h.dir = d
		}
		h.lines = append(h.lines, l)
	}
	return h
}

// TestWindowFaultPoint (S8-MON6): the in-window fault point kills the
// controller inside the realization's T2–T4 window — after a partial
// observation, before the window decides — and nowhere else. The
// neighbouring boundaries exec-after-client-exit (before the window) and
// exec-after-window (after it) are distinct. The resolve window (no fault
// point configured) never hits it. Startup recovery of the killed build
// is Path B: the window's observations were never committed and establish
// nothing.
func TestWindowFaultPoint(t *testing.T) {
	if os.Getenv(windowHelperEnv) != "" {
		t.Skip("in the helper")
	}

	// Without a fault point: the window takes two observations.
	h := runWindowHelper(t, "realize", "")
	if h.killed || !h.has("observe 2") || !h.has("returned SUCCEEDED <nil>") {
		t.Fatalf("no fault point: %v", h.lines)
	}

	// Before the window: killed, no observation.
	h = runWindowHelper(t, "realize", "exec-after-client-exit")
	if !h.killed || h.has("observe 1") {
		t.Fatalf("exec-after-client-exit: %v", h.lines)
	}

	// After the window: killed after the complete second observation.
	h = runWindowHelper(t, "realize", "exec-after-window")
	if !h.killed || !h.has("observe 2") || slices.ContainsFunc(h.lines, func(l string) bool { return strings.HasPrefix(l, "returned") }) {
		t.Fatalf("exec-after-window: %v", h.lines)
	}

	// A window without the fault point configured (the resolve window):
	// never killed by it.
	h = runWindowHelper(t, "window", FaultWindowObservation)
	if h.killed || !h.has("returned 2") {
		t.Fatalf("window without a fault point: %v", h.lines)
	}

	// Inside the window: killed right after the first, partial,
	// observation (T4 not established), before a second one and before
	// the window returns.
	h = runWindowHelper(t, "realize", FaultWindowObservation)
	if !h.killed || !h.has("observe 1") || h.has("observe 2") || h.dir == "" ||
		slices.ContainsFunc(h.lines, func(l string) bool { return strings.HasPrefix(l, "returned") }) {
		t.Fatalf("%s: %v", FaultWindowObservation, h.lines)
	}

	// Durable state at the kill: the client's exit and the monitor's final
	// records (written before the window), no build-root completion and
	// no evidence (both after the window).
	e := newEnv(t, "", 0)
	j, _, err := buildjournal.Open(h.dir, e.clk.tick, "boot-1")
	if err != nil {
		t.Fatal(err)
	}
	got := after(j, "FINAL_CHECK")[1:]
	if strings.Join(got, " ") != "ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR" {
		t.Fatalf("records at the in-window kill: %v", got)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "evidence")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("evidence directory at the in-window kill: %v", err)
	}

	// Startup recovery: Path B; UNCERTAIN controller-restart; the evidence
	// carries no observation or termination; roots kept; never re-run.
	e.x.PathB = func(_ string, g *GateRecord) PathBInput {
		return PathBInput{
			Gate: g, Invocation: strings.Repeat("22", 16), UnitInvocation: strings.Repeat("22", 16), BootID: "boot-1", OwnCgroupProcs: []int{1}, Self: 1,
			ClientTicks: func(int) (uint64, error) { return 0, errVanished }, B5: B5Scan{Outcome: hostbuild.B5Clean},
		}
	}
	r, err := e.x.Recover(j)
	if err != nil || r.Decision != DecisionPathB || r.Classification.State != hostbuild.StateUncertain ||
		r.Classification.Outcome != hostbuild.OutcomeControllerRestart {
		t.Fatalf("recovery: %+v %v", r, err)
	}
	if got := after(j, "MONITOR"); strings.Join(got, " ") != "MONITOR PATH_B EVIDENCE TERMINAL STATE" {
		t.Errorf("records after recovery: %v", got)
	}
	v := view(j)
	ev, err := readCommitted(j.Dir(), v.evidenceN, v.evidenceH)
	if err != nil {
		t.Fatal(err)
	}
	if !ev.ControllerRestartedBeforeEvidenceComplete || len(ev.Observations) != 0 || ev.Termination != nil {
		t.Errorf("Path B evidence carries window observations or termination: %+v", ev)
	}
	if c := hostbuild.Classify(ev); !reflect.DeepEqual(c, *r.Classification) {
		t.Errorf("TERMINAL %+v is not Classify(evidence) %+v", *r.Classification, c)
	}
	if len(e.roots.released) != 0 {
		t.Error("an UNCERTAIN build released roots")
	}
	before := len(j.Records())
	if r, err := e.x.Recover(j); err != nil || r.Decision != DecisionUnchanged || len(j.Records()) != before {
		t.Errorf("second recovery: %+v %v", r, err)
	}
	gates := 0
	for _, rec := range j.Records() {
		if rec.Type == "GATE" {
			gates++
		}
	}
	if gates != 1 {
		t.Errorf("GATE records: %d (never re-run)", gates)
	}
}
