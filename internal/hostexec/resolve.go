package hostexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Resolution of an UNCERTAIN build (design addendum §9.3, §9.4; stage
// 5b-7). It evaluates T1 (Path A if CLIENT_EXIT is journaled, otherwise
// B1–B6 now), T2/T3 by the idle rule and T4 with nixGate exclusive; if all
// are established it performs T5, journals RESOLUTION and releases the
// build's roots (ROOTS_RELEASE_INTENT … ROOTS_RELEASED), which is what
// reopens admission. Anything not established is refused: RESOLVE_REFUSED
// with the observations, classification and roots unchanged. The build
// stays UNCERTAIN (resolved) and never becomes SUCCEEDED. A reboot, a
// restart or a valid output alone never resolves anything.
//
// Interruption (D6, stage 5b-8a-D6): ctx is the operation's context, which
// only a controller shutdown cancels (never a client disconnect). Cancelled
// before the evidence is complete (before or during the window, or before
// T5 answered), the attempt ends with RESOLVE_INTERRUPTED: an incomplete
// observation, never evidence, never a refusal. Only RESOLUTION, appended
// after the evidence file is durable, precedes a release of roots.

// Resolve refusal codes (§13.2).
const (
	ResolveNotUncertain   = "not-uncertain"
	ResolveNotEstablished = "not-established"
	// ResolveInterrupted: interrupted by a controller shutdown before its
	// evidence was complete (RESOLVE_INTERRUPTED).
	ResolveInterrupted = "interrupted"
)

// InterruptedShutdown is the reason of RESOLVE_INTERRUPTED.
const InterruptedShutdown = "controller-shutdown"

// ResolveBound is D9's resolve wait (600 s).
const ResolveBound = 600 * time.Second

// FaultResolveAfterEvidenceFile is the resolve's fault point between its
// evidence and its commit point (S8-R10-b; test builds only, a no-op
// without the faultinject tag): reached after writeImmutable returned —
// resolution/<n>.json written, its temporary file fsynced, renamed, and the
// directory fsynced — and before RESOLUTION is appended. A kill there
// leaves a durable, uncommitted evidence file: never read, never evidence;
// the attempt has no record and the next one commits n+1 (§9.3).
const FaultResolveAfterEvidenceFile = "resolve-after-evidence-file"

// ResolutionSchema is the schema of resolution/1.json.
const ResolutionSchema = "strata-host-build-resolution/1"

// ResolveError is a refused resolution.
type ResolveError struct {
	Code       string
	Conditions []string
}

func (e *ResolveError) Error() string {
	return e.Code + ": " + strings.Join(e.Conditions, "; ")
}

// Resolution is a resolve result.
type Resolution struct {
	ID            string `json:"id"`
	Resolved      bool   `json:"resolved"`
	Conclusion    string `json:"conclusion"`
	RootsReleased bool   `json:"rootsReleased"`
	// Existing: the build was already resolved; nothing new was evaluated.
	Existing bool `json:"existing,omitempty"`
}

// ResolutionEvidence is what a resolution observed (resolution/1.json).
type ResolutionEvidence struct {
	Schema       string                  `json:"schema"`
	UID          int64                   `json:"uid"`
	At           time.Time               `json:"at"`
	T1           *hostbuild.T1           `json:"t1"`
	PathB        *PathBResult            `json:"pathB,omitempty"`
	Observations []hostbuild.Observation `json:"observations"`
	T5           *hostbuild.Output       `json:"t5"`
	Conclusion   string                  `json:"conclusion"`
}

// resolveView is the part of the journal resolution needs.
type resolveView struct {
	journalView
	terminalState string
	resolution    *buildjournal.Record
	released      bool // ROOTS_RELEASED after RESOLUTION
	// attempts counts the ended, unresolved attempts (RESOLVE_REFUSED,
	// RESOLVE_INTERRUPTED): the next attempt's number is attempts+1.
	attempts int64
}

func viewResolve(j *buildjournal.Journal) resolveView {
	v := resolveView{journalView: view(j)}
	for _, r := range j.Records() {
		switch r.Type {
		case "TERMINAL":
			v.terminalState = r.Str("state")
		case "RESOLUTION":
			rc := r
			v.resolution = &rc
		case "RESOLVE_REFUSED", "RESOLVE_INTERRUPTED":
			v.attempts++
		case "ROOTS_RELEASED":
			if v.resolution != nil {
				v.released = true
			}
		}
	}
	return v
}

// Resolve resolves the UNCERTAIN build of journal j whose plan is plan,
// requested by uid. A ResolveError is a refusal (409); other errors are
// failures (500) that changed neither classification nor admission.
func (x *Executor) Resolve(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan, uid int64) (Resolution, error) {
	if c := j.Corrupt(); c != "" {
		// §21 item 9: a resolution of a journal-corrupt build can't be
		// recorded (nothing is appended after a non-torn invalid record).
		return Resolution{}, &ResolveError{Code: ResolveNotEstablished, Conditions: []string{"journal-corrupt: its resolution can't be recorded (§21 item 9); admission stays blocked"}}
	}
	if err := j.RepairHead(); err != nil {
		// Refused in this process (R-S slice 3, or a failed head.json
		// repair, slice 4): nothing is observed or
		// written; admission stays blocked (journal-refused) until a
		// restart recovers the build from its files.
		return Resolution{}, fmt.Errorf("resolve: %w", err)
	}
	reg, err := j.Registration()
	if err != nil {
		return Resolution{}, fmt.Errorf("registration: %w", err)
	}
	v := viewResolve(j)
	if !v.terminal || v.terminalState != hostbuild.StateUncertain {
		state := v.terminalState
		if !v.terminal {
			state = "in progress (" + v.state + ")"
		}
		return Resolution{}, &ResolveError{Code: ResolveNotUncertain, Conditions: []string{"the build is " + state + ", not UNCERTAIN"}}
	}
	res := Resolution{ID: reg.BuildID, Resolved: true}
	if v.resolution != nil {
		// Idempotent: return the existing resolution; complete its release
		// if it was interrupted (§9.3: release is idempotent).
		res.Existing, res.Conclusion = true, v.resolution.Str("conclusion")
		if !v.released {
			rr, err := x.Roots.Release(j, hostroots.KindInput, hostroots.KindBuild)
			if err != nil {
				return res, fmt.Errorf("completing the release: %w", err)
			}
			res.RootsReleased = rr.Complete
		} else {
			res.RootsReleased = true
		}
		return res, nil
	}
	if plan == nil || plan.Identity.Target.OutPath != reg.OutPath {
		return Resolution{}, &ResolveError{Code: ResolveNotEstablished, Conditions: []string{"the build's plan is unavailable or not the registered build's"}}
	}

	// A new attempt: everything below is observed afresh; nothing of an
	// earlier attempt is read (its observations were never evidence).
	attempt := v.attempts + 1
	interrupted := func(stage string, n int) (Resolution, error) {
		if _, err := j.Append("RESOLVE_INTERRUPTED", "resolve", attempt, map[string]any{
			"uid": uid, "reason": InterruptedShutdown, "stage": stage, "observed": n,
		}); err != nil {
			return Resolution{}, fmt.Errorf("journaling RESOLVE_INTERRUPTED: %w", err)
		}
		return Resolution{}, &ResolveError{Code: ResolveInterrupted, Conditions: []string{
			"interrupted by a controller shutdown (" + stage + ") before the evidence was complete: nothing was established; " +
				"the build stays UNCERTAIN with its roots; resolve it again",
		}}
	}
	if ctx.Err() != nil {
		return interrupted("before-observation", 0)
	}

	// T1.
	var conds []string
	ev := ResolutionEvidence{Schema: ResolutionSchema, UID: uid, At: x.now().UTC()}
	switch {
	case v.clientExit:
		ev.T1 = &hostbuild.T1{Path: hostbuild.T1PathA}
	case v.gate != nil:
		pb := EvaluatePathB(x.pathBInput(reg.BuildID, v.gate))
		ev.PathB = &pb
		ev.T1 = &hostbuild.T1{Path: hostbuild.T1PathB, PathB: &hostbuild.PathB{Established: pb.Established, B5: pb.B5.Outcome}}
		if !pb.Established {
			conds = append(conds, "T1 (Path B): "+strings.Join(pb.Reasons, "; "))
		}
	default:
		ev.T1 = &hostbuild.T1{Path: hostbuild.T1PathNone}
		conds = append(conds, "T1: no client identity (GATE) journaled")
	}

	// T2–T4 with nixGate exclusive (§2.2 row 10). The attestation (shared)
	// is read first for the daemon's main PID (the idle rule).
	mainPID := 0
	if a, err := x.Attestation(); err == nil {
		mainPID = a.MainPID
	} else {
		conds = append(conds, "T2/T3: daemon attestation: "+err.Error())
	}
	release, err := x.Gate.Hold(nixexec.Exclusive)
	if err != nil {
		return Resolution{}, err //nolint:wrapcheck // the gate describes it
	}
	obs, cut := observeWindow(windowInput{
		Ctx: ctx, Observer: x.Observer, MainPID: mainPID, Locks: plannedLocks(plan), Now: x.now, Sleep: x.sleepCtx(ctx),
		Interval: or(x.WindowInterval, WindowInterval), Bound: or(x.ResolveBound, ResolveBound),
	})
	release()
	faultpoint.Hit("resolve-after-window")
	if cut {
		return interrupted("window", len(obs))
	}
	ev.Observations = obs
	last := ev.Observations[len(ev.Observations)-1]
	for _, c := range []struct {
		name string
		est  bool
		why  string
	}{{"T2", last.T2.Established, last.T2.Reason}, {"T3", last.T3.Established, last.T3.Reason}, {"T4", last.T4.Established, last.T4.Reason}} {
		if !c.est {
			conds = append(conds, c.name+": "+c.why)
		}
	}
	if mainPID == 0 && len(conds) == 0 {
		conds = append(conds, "T2/T3: the daemon's main PID is unknown")
	}

	// T5 only after T1–T4, and only if not interrupted: T5 not answered
	// is incomplete evidence (RESOLVE_INTERRUPTED), never "T5 unknown".
	if len(conds) == 0 {
		if ctx.Err() != nil {
			return interrupted("before-t5", len(obs))
		}
		checked := x.now().UTC()
		valid, err := x.Nix.CheckValidity(ctx, reg.OutPath)
		if err != nil && ctx.Err() != nil {
			return interrupted("t5", len(obs))
		}
		if err != nil {
			conds = append(conds, "T5: validity of "+reg.OutPath+": "+err.Error())
		} else {
			ev.T5 = &hostbuild.Output{Valid: &valid, CheckedAt: checked}
		}
	}
	if len(conds) > 0 {
		if _, err := j.Append("RESOLVE_REFUSED", "resolve", attempt, map[string]any{
			"uid": uid, "observations": truncateAll(conds, 512),
		}); err != nil {
			return Resolution{}, fmt.Errorf("journaling RESOLVE_REFUSED: %w", err)
		}
		return Resolution{}, &ResolveError{Code: ResolveNotEstablished, Conditions: conds}
	}

	ev.Conclusion = "T1–T4 established at resolution: the build's client, daemon worker and builders have stopped and no planned output lock is held; "
	if *ev.T5.Valid {
		ev.Conclusion += "the output path is valid in the store; this does not establish that the build succeeded"
	} else {
		ev.Conclusion += "the output path is not valid in the store"
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return Resolution{}, fmt.Errorf("encoding the resolution: %w", err)
	}
	// The first unused number: a stopped attempt may have left an
	// uncommitted file (never read, never evidence); it is kept.
	n := freeNumber(j.Dir(), "resolution")
	if err := writeImmutable(j.Dir(), "resolution", n, data); err != nil {
		return Resolution{}, err
	}
	faultpoint.Hit(FaultResolveAfterEvidenceFile)
	sum := sha256.Sum256(data)
	// The commit point: the only record after which roots are released.
	if _, err := j.Append("RESOLUTION", "resolve", attempt, map[string]any{
		"uid": uid, "conclusion": ev.Conclusion, "sha256": hex.EncodeToString(sum[:]), "n": n,
	}); err != nil {
		return Resolution{}, fmt.Errorf("journaling RESOLUTION: %w", err)
	}
	faultpoint.Hit("resolve-after-resolution")
	res.Conclusion = ev.Conclusion
	rr, err := x.Roots.Release(j, hostroots.KindInput, hostroots.KindBuild)
	if err != nil {
		// RESOLUTION is durable: startup recovery completes the release;
		// admission stays blocked until then (§9.4).
		return res, fmt.Errorf("releasing roots after the resolution: %w", err)
	}
	res.RootsReleased = rr.Complete
	return res, nil
}

// freeNumber is the first n ≥ 1 with neither <sub>/<n>.json nor its
// temporary file present.
func freeNumber(dir, sub string) int { return freeNumberFrom(dir, sub, 1) }

// freeNumberFrom is the first n ≥ from with neither <sub>/<n>.json nor its
// temporary file present.
func freeNumberFrom(dir, sub string, from int) int {
	for n := max(from, 1); ; n++ {
		name := filepath.Join(dir, sub, strconv.Itoa(n)+".json")
		_, err1 := os.Lstat(name)
		_, err2 := os.Lstat(name + ".tmp")
		if errors.Is(err1, os.ErrNotExist) && errors.Is(err2, os.ErrNotExist) {
			return n
		}
	}
}

// sleepCtx is the window's sleep for a resolve: cancelled by ctx, so a
// shutdown stops the window within one observation. Tests' Sleep (a fake
// clock) is used as is.
func (x *Executor) sleepCtx(ctx context.Context) func(time.Duration) {
	if x.Sleep != nil {
		return x.Sleep
	}
	return func(d time.Duration) {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

func truncateAll(s []string, n int) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = truncate(x, n)
	}
	return out
}
