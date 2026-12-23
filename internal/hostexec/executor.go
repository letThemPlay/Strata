// Package hostexec runs the realization step of a host build (design
// addendum §2, §2.1, §5.5, §6, §8, §9, §12; stage 5b-6): the start gate,
// the build-client monitor, T1 (Path A, and Path B after a restart), the
// T2–T4 re-observation window, the build root, the evidence commit and the
// terminal classification by hostbuild.Classify.
//
// It is not reachable from the API or CLI. Realize refuses unless the
// build's journal already shows the 5b-7 workflow's preconditions
// (BUILDING, a FINAL_CHECK for exactly this plan, verified roots for the
// whole frontier) and the plan, client, daemon and admission domain still
// match. Nothing here re-plans, re-targets, activates or switches
// profiles.
package hostexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Process is a started build client (nixexec.BuildProcess).
type Process interface {
	Identity() nixexec.ProcessIdentity
	Stream() io.Reader
	Release() error
	Abort()
	Kill() error
	Wait() (nixexec.Exit, error)
}

// Nix is what the realization step uses of nixexec.
type Nix interface {
	Client(ctx context.Context) (string, string, error)
	CheckValidity(ctx context.Context, path string) (bool, error)
	Start(ctx context.Context, req nixexec.RealizeRequest) (Process, error)
}

// RunnerNix adapts *nixexec.Runner.
type RunnerNix struct{ *nixexec.Runner }

// Start implements Nix.
func (r RunnerNix) Start(ctx context.Context, req nixexec.RealizeRequest) (Process, error) {
	bp, err := r.StartRealization(ctx, req)
	if err != nil {
		return nil, err //nolint:wrapcheck // nixexec describes it
	}
	return buildProcess{bp}, nil
}

type buildProcess struct{ *nixexec.BuildProcess }

func (b buildProcess) Identity() nixexec.ProcessIdentity { return b.BuildProcess.Identity }
func (b buildProcess) Stream() io.Reader                 { return b.Stderr }

// Roots is what the realization step uses of hostroots.Manager.
type Roots interface {
	InputLink(id, path string) string
	Verify(ctx context.Context, link, path string) error
	IntendBuildRoot(j *buildjournal.Journal, path string) (string, error)
	CompleteBuildRoot(ctx context.Context, j *buildjournal.Journal, path string) (bool, error)
	Release(j *buildjournal.Journal, kinds ...string) (hostroots.ReleaseResult, error)
}

// Attested is the verified attestation's daemon identity (§10.5).
type Attested struct {
	InvocationID string
	MainPID      int
}

// Executor runs realization steps. Fields are configuration and evidence
// sources; none is an operation argument.
type Executor struct {
	Nix   Nix
	Roots Roots
	// Gate is the controller's nixGate: Exclusive during the window.
	Gate *nixexec.Gate
	// Attestation returns the currently verified daemon attestation.
	Attestation func() (Attested, error)
	// Domain returns the D10 admission decision over every build journal.
	Domain   func() (hostbuild.Admission, error)
	Observer Observer
	// Invocation is the controller's systemd INVOCATION_ID (N50:
	// supplementary identity of the controller invocation that writes
	// GATE; it never replaces PID, start ticks or boot ID).
	Invocation string
	// UnitInvocation reads the InvocationID systemd reports now for the
	// controller's own unit. Invocation must be well formed and equal to
	// it, before GATE is written and at recovery; nil or an error fails
	// closed.
	UnitInvocation func() (string, error)
	BootID         string
	Now            func() time.Time
	Sleep          func(time.Duration)
	// Deadline bounds the build client (default 4 hours).
	Deadline time.Duration
	// WindowInterval and WindowBound default to §2.1's 250 ms and 120 s.
	WindowInterval, WindowBound time.Duration
	// ResolveBound bounds a resolution's T2–T4 observation (D9: 600 s).
	ResolveBound time.Duration
	// Readlink reads the build root link (nil: os.Readlink; tests).
	Readlink func(string) (string, error)
	// PathB collects the Path B inputs at startup recovery (nil: the real
	// system).
	PathB func(id string, gate *GateRecord) PathBInput
}

// ErrPrecondition is returned when the realization step may not start; nothing was run and
// no GATE was written.
var ErrPrecondition = errors.New("realization precondition not met")

// ErrEmptyBuildSet is the realization precondition failure for a verified
// plan whose build set B is empty (N51): there is nothing to realize, and
// T4 over an empty planned lock set is never established, so the
// BuildClient operation is refused before the build-root intent and the
// start gate (nothing written, no gate process, Nix never started). It
// wraps ErrPrecondition. It is not a §13.1 API refusal code and never a
// build outcome. 5b-7 detects the no-op before realization and records it
// by its own accepted path; it never calls Realize with an empty B.
var ErrEmptyBuildSet = fmt.Errorf("%w: empty build set (nothing to realize; the no-op is 5b-7's, never BuildClient's)", ErrPrecondition)

func pre(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPrecondition, fmt.Sprintf(format, a...))
}

// journalView is the part of the replay realization needs.
type journalView struct {
	state      string
	finalCheck string
	gate       *GateRecord
	gateOK     bool // GATE_RELEASED
	clientExit bool
	evidenceN  int64
	evidenceH  string
	terminal   bool
	created    map[string]string // ROOT_CREATED link → path
}

func view(j *buildjournal.Journal) journalView {
	v := journalView{created: map[string]string{}}
	for _, r := range j.Records() {
		switch r.Type {
		case "STATE":
			v.state = r.Str("to")
		case "FINAL_CHECK":
			v.finalCheck = r.Str("identity")
		case "GATE":
			g := &GateRecord{BootID: r.Str("bootId"), Invocation: r.Str("invocation")}
			if p, ok := r.Payload["pid"].(int64); ok {
				g.PID = int(p)
			}
			if t, ok := r.Payload["startTicks"].(int64); ok && t >= 0 {
				g.StartTicks = uint64(t)
			}
			v.gate = g
		case "GATE_RELEASED":
			v.gateOK = true
		case "CLIENT_EXIT":
			v.clientExit = true
		case "EVIDENCE":
			v.evidenceN, _ = r.Payload["n"].(int64)
			v.evidenceH = r.Str("sha256")
		case "TERMINAL":
			v.terminal = true
		case "ROOT_CREATED":
			v.created[r.Str("link")] = r.Str("path")
		case "ROOTS_RELEASE_INTENT":
		}
	}
	return v
}

// unitInvocation is systemd's InvocationID of the controller's unit ("" if
// unknown).
func (x *Executor) unitInvocation() string {
	if x.UnitInvocation == nil {
		return ""
	}
	id, err := x.UnitInvocation()
	if err != nil {
		return ""
	}
	return id
}

// ownInvocation: Invocation is a well-formed invocation ID and is the
// controller unit's current InvocationID (N50).
func (x *Executor) ownInvocation() error {
	switch u := x.unitInvocation(); {
	case !ValidInvocation(x.Invocation):
		return fmt.Errorf("the controller invocation ID %q is missing or malformed (N50)", x.Invocation)
	case u != x.Invocation:
		return fmt.Errorf("the controller invocation ID is not the unit's current InvocationID %q (N50)", u)
	}
	return nil
}

func (x *Executor) now() time.Time {
	if x.Now == nil {
		return time.Now()
	}
	return x.Now()
}

// preconditions checks everything before the intent and the gate. A
// failure writes nothing.
func (x *Executor) preconditions(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan) (hostbuild.Root, Attested, error) {
	if err := hostbuild.VerifyPlan(plan); err != nil {
		return hostbuild.Root{}, Attested{}, pre("%v", err)
	}
	if c := j.Corrupt(); c != "" {
		return hostbuild.Root{}, Attested{}, pre("journal corrupt: %s", c)
	}
	if err := j.RepairHead(); err != nil {
		// Refused in this process (R-S slice 3), or head.json's repair
		// failed (slice 4, which refuses it): not a precondition refusal,
		// which the workflow records as FAILED: nothing more is written for
		// this build in this process.
		return hostbuild.Root{}, Attested{}, fmt.Errorf("preconditions: %w", err)
	}
	reg, err := j.Registration()
	if err != nil {
		return hostbuild.Root{}, Attested{}, pre("registration: %v", err)
	}
	root, err := hostbuild.ExpectedRoot(reg.BuildID, hostbuild.RegisteredRoot{BuildID: reg.BuildID, OutPath: reg.OutPath})
	if err != nil {
		return hostbuild.Root{}, Attested{}, pre("%v", err)
	}
	t := plan.Identity.Target
	switch {
	case reg.OutPath != t.OutPath:
		return root, Attested{}, pre("the registration's output %s is not the plan's %s", reg.OutPath, t.OutPath)
	case reg.NixClient != "" && reg.NixClient != plan.Identity.Nix.ClientBinary:
		return root, Attested{}, pre("the registration's Nix client differs from the plan's")
	}
	if err := x.ownInvocation(); err != nil {
		return root, Attested{}, pre("%v", err)
	}
	v := view(j)
	switch {
	case v.state != hostbuild.StateBuilding:
		return root, Attested{}, pre("build state is %q, not BUILDING (the final check, §3, is 5b-7's)", v.state)
	case v.finalCheck != plan.PlanID:
		return root, Attested{}, pre("no FINAL_CHECK for plan %s", plan.PlanID)
	case v.gate != nil || v.clientExit || v.terminal:
		return root, Attested{}, pre("realization already attempted: it is never repeated (§12.4)")
	}
	// After VerifyPlan and the journal's planning evidence: a malformed or
	// tampered plan, or one without its FINAL_CHECK, is refused as such,
	// never as an empty build set.
	if len(plan.BuildSet) == 0 || len(plan.Closure.BuildSet) == 0 {
		return root, Attested{}, ErrEmptyBuildSet
	}
	for _, p := range plan.Frontier {
		link := x.Roots.InputLink(reg.BuildID, p)
		if v.created[link] != p {
			return root, Attested{}, pre("frontier path %s has no verified root (ROOT_CREATED)", p)
		}
		if err := x.Roots.Verify(ctx, link, p); err != nil {
			return root, Attested{}, pre("frontier root %s: %v", link, err)
		}
	}
	bin, version, err := x.Nix.Client(ctx)
	if err != nil || bin != plan.Identity.Nix.ClientBinary || version != plan.Identity.Nix.ClientVersion {
		return root, Attested{}, fmt.Errorf("%w: %w", ErrPrecondition, &hostbuild.RefusalError{
			Code:   hostbuild.RefusedNixVersion,
			Reason: fmt.Sprintf("the verified Nix client is not the plan's (%s %s, %v)", bin, version, err),
		})
	}
	att, err := x.Attestation()
	if err != nil || att.InvocationID != plan.Identity.Nix.DaemonInvocation {
		return root, Attested{}, fmt.Errorf("%w: %w", ErrPrecondition, &hostbuild.RefusalError{
			Code:   hostbuild.RefusedConfiguration,
			Reason: fmt.Sprintf("the attested daemon is not the plan's (%s, %v)", att.InvocationID, err),
		})
	}
	adm, err := x.Domain()
	if err != nil || adm.State != hostbuild.AdmissionBusy || adm.BlockingBuild != reg.BuildID {
		return root, Attested{}, pre("admission domain: %+v %v (only this build may be in progress, D10)", adm, err)
	}
	return root, att, nil
}

// Realize runs the realization step of a build whose journal is BUILDING
// with a FINAL_CHECK for plan. It returns the terminal classification. An
// ErrPrecondition error means nothing was started and nothing written.
func (x *Executor) Realize(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan) (hostbuild.Classification, error) {
	root, att, err := x.preconditions(ctx, j, plan)
	if err != nil {
		return hostbuild.Classification{}, err
	}
	id := filepath.Base(j.Dir())
	link, err := x.Roots.IntendBuildRoot(j, root.Path)
	if errors.Is(err, buildjournal.ErrJournalRefused) {
		// R-S slice 3: the intent's outcome is indeterminate, or the
		// journal refuses: not a precondition (the workflow must not
		// append FAILED after it); the classification is kept (%w).
		return hostbuild.Classification{}, fmt.Errorf("build root intent: %w", err)
	}
	if err != nil {
		// A refusal or a not-committed intent: nothing was written.
		return hostbuild.Classification{}, fmt.Errorf("%w: build root intent: %w", ErrPrecondition, err)
	}
	if link != root.Link {
		return hostbuild.Classification{}, fmt.Errorf("build root link %s is not the registered %s", link, root.Link)
	}
	faultpoint.Hit("exec-after-root-intent")

	proc, err := x.Nix.Start(ctx, nixexec.RealizeRequest{BuildID: id, TopDrv: plan.Identity.Target.DrvPath, Link: link})
	if err != nil {
		return hostbuild.Classification{}, fmt.Errorf("start gate: %w", err)
	}
	faultpoint.Hit("gate-after-start")
	pid := proc.Identity()
	if _, err := j.Append("GATE", "realization", 0, map[string]any{
		"pid": pid.PID, "startTicks": int64(pid.StartTicks), //nolint:gosec // start ticks fit in int64 (clock ticks since boot)
		"bootId": pid.BootID, "invocation": x.Invocation,
	}); err != nil {
		proc.Abort() // GATE not durable: Nix must not start
		_, _ = proc.Wait()
		return hostbuild.Classification{}, fmt.Errorf("journaling GATE (Nix not started): %w", err)
	}
	// R-S slice 4, the GATE boundary: the client is released only with
	// GATE committed and the journal usable (head.json naming GATE). A
	// committed Append leaves it usable; should it not be, it is repaired
	// here, and a failed repair aborts the client: the durable GATE is
	// then settled by recovery (Path B), never released.
	if err := j.RepairHead(); err != nil {
		proc.Abort()
		_, _ = proc.Wait()
		return hostbuild.Classification{}, fmt.Errorf("GATE committed, head.json not repaired (Nix not started): %w", err)
	}
	faultpoint.Hit("gate-after-record")

	var killMu sync.Mutex
	killReason := ""
	kill := func(reason string) {
		killMu.Lock()
		defer killMu.Unlock()
		if killReason == "" {
			killReason = reason
			_ = proc.Kill()
		}
	}
	released := true
	if err := proc.Release(); err != nil {
		released = false
		kill("gate-release-failed")
	}
	faultpoint.Hit("gate-after-release")
	if released {
		if _, err := j.Append("GATE_RELEASED", "realization", 0, map[string]any{}); err != nil {
			kill("journal-failed")
		}
	}
	faultpoint.Hit("gate-after-released-record")

	// Deadline and shutdown kill the client; the stream is read to EOF.
	deadline := x.Deadline
	if deadline == 0 {
		deadline = 4 * time.Hour
	}
	stop := make(chan struct{})
	shutdown := false
	go func() {
		t := time.NewTimer(deadline)
		defer t.Stop()
		select {
		case <-t.C:
			kill(hostbuild.KillDeadline)
		case <-ctx.Done():
			killMu.Lock()
			shutdown = true
			killMu.Unlock()
			kill("shutdown")
		case <-stop:
		}
	}()

	mon := hostbuild.NewStreamMonitor(hostbuild.MonitorConfig{
		Activities: hostbuild.BuildClientActivities(), Approved: plan.BuildSet, CheckMissingList: true,
	})
	logFile, logErr := os.OpenFile(filepath.Join(j.Dir(), "monitor.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	logW := io.Discard
	if logErr == nil {
		logW = logFile
	}
	var violations []string
	sr := readStream(proc.Stream(), mon, logW, MaxMonitorLog, func(reason string) {
		if reason == "monitor-overflow" {
			kill(reason)
		} else {
			kill(hostbuild.KillViolation)
		}
		violations = append(violations, reason)
	})
	faultpoint.Hit("exec-after-stream")
	exit, waitErr := proc.Wait()
	close(stop)
	if logErr == nil {
		_ = logFile.Sync()
		_ = logFile.Close()
	}
	killMu.Lock()
	reason, wasShutdown := killReason, shutdown
	killMu.Unlock()

	// Path A: CLIENT_EXIT.
	var ce *hostbuild.ClientExit
	if waitErr == nil {
		ce = &hostbuild.ClientExit{Code: exit.Code, Signal: exit.Signal}
		p := map[string]any{}
		if exit.Code != nil {
			p["status"] = *exit.Code
		} else {
			p["signal"] = exit.Signal
		}
		if _, err := j.Append("CLIENT_EXIT", "realization", 0, p); err != nil {
			return hostbuild.Classification{}, fmt.Errorf("journaling CLIENT_EXIT: %w", err)
		}
	}
	faultpoint.Hit("exec-after-client-exit")

	monitor := mon.Finish(sr.End)
	monitor.EvidenceSha256 = sr.Sha256
	switch {
	case wasShutdown:
		monitor.Status = hostbuild.MonitorInterrupted
	case sr.Overflow || logErr != nil || sr.ReadErr != nil:
		monitor.Status = hostbuild.MonitorIncomplete
	}
	if mi := mon.Invalid(); mi != "" && monitor.Violation == "" {
		violations = append(violations, "invalid: "+mi)
	}
	for _, e := range append(violations, "kill: "+reason, "final: "+monitor.Status+" "+monitor.Violation) {
		if e == "kill: " {
			continue
		}
		if _, err := j.Append("MONITOR", "realization", 0, map[string]any{"event": truncate(e, 512)}); err != nil {
			return hostbuild.Classification{}, fmt.Errorf("journaling MONITOR: %w", err)
		}
	}

	// §2.1: post-exit attestation (shared), then the window (exclusive).
	after := ""
	mainPID := 0
	if a, err := x.Attestation(); err == nil {
		after, mainPID = a.InvocationID, a.MainPID
	}
	locks := plannedLocks(plan)
	release, err := x.Gate.Hold(nixexec.Exclusive)
	if err != nil {
		return hostbuild.Classification{}, err //nolint:wrapcheck // the gate describes it
	}
	obs, _ := observeWindow(windowInput{ // never interrupted (no Ctx)
		Observer: x.Observer, MainPID: mainPID,
		SelfExit: ce != nil && selfExit(ce, reason, &monitor, att.InvocationID, after),
		Locks:    locks, Now: x.now, Sleep: x.sleep,
		Interval: or(x.WindowInterval, WindowInterval), Bound: or(x.WindowBound, WindowBound),
		Fault: FaultWindowObservation,
	})
	release()
	faultpoint.Hit("exec-after-window")
	last := obs[len(obs)-1]

	// Output (SC8) and the build root (SC10), after the window.
	printed := strings.TrimSuffix(string(exit.Stdout), "\n")
	if exit.StdoutOverflow || strings.Contains(printed, "\n") {
		printed = "<unrecognized output>"
	}
	readlink := ""
	rl := x.Readlink
	if rl == nil {
		rl = os.Readlink
	}
	if t, err := rl(link); err == nil {
		readlink = t
	}
	// S8 C-E3: the client has been reaped (in every path: a shutdown's kill
	// included), so these post-exit checks are evidence about a stopped
	// build, not part of it. They don't take the controller's cancellation
	// (a shutdown would otherwise cancel them before nix-store runs, and the
	// evidence would lack output.valid). Each Nix process they start stays
	// bounded by the runner's own per-process timeout (nixexec execSpec:
	// Runner.Timeout, default 2 minutes, then cmd.WaitDelay); at most three
	// run (validity; then Verify's validity and roots query). A failed or
	// timed-out check is recorded as unverified (nil), never as verified.
	post := context.WithoutCancel(ctx)
	checkedAt := x.now().UTC()
	valid, verr := x.Nix.CheckValidity(post, root.Path)
	var validP *bool
	if verr == nil {
		validP = &valid
	}
	verified, rerr := x.Roots.CompleteBuildRoot(post, j, root.Path)
	var verifiedP *bool
	if rerr == nil {
		verifiedP = &verified
	}
	faultpoint.Hit("exec-after-build-root")

	t4 := hostbuild.Condition{Established: last.T4.Established, Reason: last.T4.Reason}
	ev := hostbuild.Evidence{
		Schema: hostbuild.EvidenceSchema, CommittedAt: x.now().UTC(), ControllerInvocation: x.Invocation, BootID: x.BootID,
		Client: &hostbuild.Client{
			Identity: &hostbuild.ClientIdentity{PID: pid.PID, StartTicks: pid.StartTicks, BootID: pid.BootID},
			Gate:     &hostbuild.Gate{Released: released},
			T1:       t1A(ce),
		},
		KillReason: reason, Monitor: &monitor, Observations: obs,
		Termination:      &hostbuild.Termination{T2: last.T2, T3: last.T3, T4: &t4},
		DaemonInvocation: &hostbuild.DaemonInvocation{BeforeStart: att.InvocationID, AfterExit: after},
		Output:           &hostbuild.Output{PrintedRoot: &printed, Readlink: &readlink, Valid: validP, CheckedAt: checkedAt},
		Root:             &hostbuild.Root{Verified: verifiedP, Link: root.Link, Path: root.Path},
	}
	return x.commit(j, ev, 1)
}

func t1A(ce *hostbuild.ClientExit) *hostbuild.T1 {
	if ce == nil {
		return &hostbuild.T1{Path: hostbuild.T1PathNone}
	}
	return &hostbuild.T1{Path: hostbuild.T1PathA, Exit: ce}
}

func or(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
}

func (x *Executor) sleep(d time.Duration) {
	if x.Sleep != nil {
		x.Sleep(d)
		return
	}
	time.Sleep(d)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// plannedLocks: the lock paths of every output of B (§8.1).
func plannedLocks(plan *hostbuild.BuildPlan) []hostbuild.PlannedLock {
	var out []hostbuild.PlannedLock
	for _, d := range plan.Closure.BuildSet {
		for _, o := range d.Outputs {
			if l, err := hostbuild.LockPath("/nix/store", o.Path); err == nil {
				out = append(out, l)
			}
		}
	}
	return out
}

// commit is the §2 commit protocol: evidence/<n>.json (temporary, fsync,
// rename, directory fsync), then EVIDENCE {n, sha256} (the commit point),
// then TERMINAL = Classify(evidence) and STATE, then the root release of a
// SUCCEEDED or FAILED build.
func (x *Executor) commit(j *buildjournal.Journal, ev hostbuild.Evidence, n int) (hostbuild.Classification, error) {
	data, err := hostbuild.EncodeEvidence(ev)
	if err != nil {
		return hostbuild.Classification{}, fmt.Errorf("encoding evidence: %w", err)
	}
	if err := writeEvidence(j.Dir(), n, data); err != nil {
		return hostbuild.Classification{}, err
	}
	faultpoint.Hit("exec-after-evidence-file")
	sum := sha256.Sum256(data)
	if _, err := j.Append("EVIDENCE", "realization", 0, map[string]any{"n": n, "sha256": hex.EncodeToString(sum[:])}); err != nil {
		return hostbuild.Classification{}, fmt.Errorf("journaling EVIDENCE: %w", err)
	}
	faultpoint.Hit("exec-after-evidence")
	return x.terminal(j, ev, n)
}

func (x *Executor) terminal(j *buildjournal.Journal, ev hostbuild.Evidence, n int) (hostbuild.Classification, error) {
	c := hostbuild.Classify(ev)
	if _, err := j.Append("TERMINAL", "realization", 0, map[string]any{
		"state": c.State, "outcome": c.Outcome, "classifierVersion": hostbuild.ClassifierVersion, "evidence": n,
	}); err != nil {
		return c, fmt.Errorf("journaling TERMINAL: %w", err)
	}
	faultpoint.Hit("exec-after-terminal")
	if _, err := j.Append("STATE", "realization", 0, map[string]any{"from": hostbuild.StateBuilding, "to": c.State}); err != nil {
		return c, fmt.Errorf("journaling STATE: %w", err)
	}
	var kinds []string
	switch c.State {
	case hostbuild.StateFailed:
		kinds = []string{hostroots.KindInput, hostroots.KindBuild}
	case hostbuild.StateSucceeded:
		kinds = []string{hostroots.KindInput}
	}
	if kinds != nil {
		if _, err := x.Roots.Release(j, kinds...); err != nil {
			return c, fmt.Errorf("releasing roots: %w", err)
		}
	}
	return c, nil
}

// writeEvidence writes evidence/<n>.json durably and immutably.
func writeEvidence(buildDir string, n int, data []byte) error {
	return writeImmutable(buildDir, "evidence", n, data)
}

// writeImmutable writes <sub>/<n>.json in the build directory: temporary
// file, fsync, rename (never over an existing file), directory fsync.
func writeImmutable(buildDir, sub string, n int, data []byte) error {
	dir := filepath.Join(buildDir, sub)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("evidence directory: %w", err)
	}
	if err := syncDir(buildDir); err != nil {
		return err
	}
	name := filepath.Join(dir, strconv.Itoa(n)+".json")
	tmp := name + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the build directory
	if err != nil {
		return fmt.Errorf("evidence: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("evidence: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("evidence: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("evidence: %w", err)
	}
	if _, err := os.Lstat(name); err == nil {
		return fmt.Errorf("evidence %s already exists: snapshots are immutable", name)
	}
	if err := os.Rename(tmp, name); err != nil {
		return fmt.Errorf("evidence: %w", err)
	}
	return syncDir(dir)
}

func syncDir(p string) error {
	d, err := os.Open(p) //nolint:gosec // build directories
	if err != nil {
		return fmt.Errorf("fsync %s: %w", p, err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", p, err)
	}
	return nil
}
