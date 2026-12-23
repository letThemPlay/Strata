//go:build linux && (amd64 || arm64)

package buildctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// view is the orchestrator's replay of a journal.
type view struct {
	state, terminalState, outcome, reason string
	terminal, refusal, gate, clientExit   bool
	finalCheck, noopFinal                 bool
	finalID                               string // FINAL_CHECK identity (plan ID)
	resolution                            *buildjournal.Record
	resolvedReleased                      bool
	lastResolve                           *buildjournal.Record // RESOLVE_REFUSED, RESOLVE_INTERRUPTED or RESOLUTION (view only)
	// For rootRelease (Increment 19): the last intent's links while not
	// ROOTS_RELEASED, and whether that intent ended release-incomplete.
	pendingLinks           []string
	releaseIncomplete      bool
	planN                  int
	planSha                string
	dryRun                 *buildjournal.Record
	evidenceN              int64
	evidenceSha            string
	noop                   *buildjournal.Record
	created                map[string]string // ROOT_CREATED link → path
	createdAt, completedAt time.Time
	stateTimes             []StateTime
}

// StateTime is one state transition.
type StateTime struct {
	State string    `json:"state"`
	At    time.Time `json:"at"`
}

func replay(j *buildjournal.Journal) view { return replayRecords(j.Records()) }

// replayRecords replays recs, one snapshot of a journal's records.
func replayRecords(recs []buildjournal.Record) view {
	v := view{state: hostbuild.StatePending, created: map[string]string{}}
	for _, r := range recs {
		at := time.Unix(0, r.At).UTC()
		switch r.Type {
		case "ADMITTED":
			v.createdAt = at
			v.stateTimes = append(v.stateTimes, StateTime{hostbuild.StatePending, at})
		case "STATE":
			if !v.terminal {
				v.state = r.Str("to")
			}
			v.stateTimes = append(v.stateTimes, StateTime{r.Str("to"), at})
		case "PLAN":
			n, _ := r.Payload["n"].(int64)
			v.planN, v.planSha = int(n), r.Str("sha256")
		case "DRYRUN":
			rc := r
			v.dryRun = &rc
		case "FINAL_CHECK":
			v.finalCheck, v.noopFinal, v.finalID = true, r.Bool("noop"), r.Str("identity")
		case "GATE":
			v.gate = true
		case "CLIENT_EXIT":
			v.clientExit = true
		case "EVIDENCE":
			v.evidenceN, _ = r.Payload["n"].(int64)
			v.evidenceSha = r.Str("sha256")
		case "NOOP":
			rc := r
			v.noop = &rc
		case "TERMINAL":
			if !v.terminal {
				v.terminal, v.terminalState, v.outcome = true, r.Str("state"), r.Str("outcome")
				v.refusal, v.reason = r.Bool("refusal"), r.Str("reason")
				v.state, v.completedAt = v.terminalState, at
			}
		case "RESOLUTION":
			rc := r
			v.resolution, v.lastResolve = &rc, &rc
		case "RESOLVE_REFUSED", "RESOLVE_INTERRUPTED":
			// Displayed only (lastResolve): never a resolution and never a
			// reason to release anything.
			rc := r
			v.lastResolve = &rc
		case "ROOTS_RELEASED":
			if v.resolution != nil {
				v.resolvedReleased = true
			}
			v.pendingLinks, v.releaseIncomplete = nil, false
		case "ROOTS_RELEASE_INTENT":
			v.pendingLinks, v.releaseIncomplete = r.Strs("links"), false
		case "ROOT_CREATED":
			v.created[r.Str("link")] = r.Str("path")
		case "RECOVERY":
			if r.Str("decision") == "release-incomplete" && v.pendingLinks != nil {
				v.releaseIncomplete = true
			}
		}
	}
	return v
}

// Root release of a terminal build (Increment 19): the stage after the
// build's outcome, reported as rootRelease.
const (
	RootReleaseWithheld   = "withheld"   // UNCERTAIN, not resolved: every root kept
	RootReleasePending    = "pending"    // a required root is still a root, its release not yet journaled
	RootReleaseIncomplete = "incomplete" // the release kept some links (still roots); retried at startup
	RootReleaseComplete   = "complete"   // every required root released
)

// rootRelease derives the release stage ("" if not terminal) from v and
// roots, the root reports of the same snapshot (hostroots.StatusOf), so it
// is never complete while one of those reports shows a required root
// created. The required kinds: SUCCEEDED, input; FAILED, input, build and
// output; a resolved UNCERTAIN build, input and build (and its
// ROOTS_RELEASED after RESOLUTION). Unresolved intents and failed
// registrations are never created roots: not counted.
func (v view) rootRelease(roots []hostroots.RootReport) string {
	if !v.terminal {
		return ""
	}
	var kinds []string
	switch v.terminalState {
	case hostbuild.StateSucceeded:
		kinds = []string{hostroots.KindInput}
	case hostbuild.StateFailed:
		kinds = []string{hostroots.KindInput, hostroots.KindBuild, hostroots.KindOutput}
	case hostbuild.StateUncertain:
		if v.resolution == nil {
			return RootReleaseWithheld
		}
		if !v.resolvedReleased {
			return RootReleasePending
		}
		kinds = []string{hostroots.KindInput, hostroots.KindBuild}
	default:
		return RootReleasePending // not a known terminal state: never complete
	}
	// A link in a pending intent is still created (Release intends only
	// created links; they stay created until ROOTS_RELEASED).
	pending := false
	for _, r := range roots {
		if r.State == "created" && slices.Contains(kinds, r.Kind) {
			pending = true
		}
	}
	switch {
	case !pending:
		return RootReleaseComplete
	case v.releaseIncomplete:
		return RootReleaseIncomplete
	}
	return RootReleasePending
}

// ---- plans (§12.1: plans/<n>.json, PLAN {n, planId, sha256, …}) ----

func savePlan(j *buildjournal.Journal, n int, plan *hostbuild.BuildPlan) error {
	data := plan.Encode()
	if err := writeImmutable(j.Dir(), "plans", n, data); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	b, _ := json.Marshal(plan.BuildSet)
	f, _ := json.Marshal(plan.Frontier)
	bs, fs := sha256.Sum256(b), sha256.Sum256(f)
	if _, err := j.Append("PLAN", "plan", 0, map[string]any{
		"n": n, "planId": plan.PlanID, "sha256": hex.EncodeToString(sum[:]),
		"bSha256": hex.EncodeToString(bs[:]), "fSha256": hex.EncodeToString(fs[:]),
		"buildSet": len(plan.BuildSet), "frontier": len(plan.Frontier),
	}); err != nil {
		return fmt.Errorf("journaling PLAN: %w", err)
	}
	return nil
}

// loadPlan reads the build's last journaled plan and checks it against its
// PLAN record and VerifyPlan.
func loadPlan(j *buildjournal.Journal) (*hostbuild.BuildPlan, error) {
	v := replay(j)
	if v.planN == 0 {
		return nil, errors.New("the build has no plan")
	}
	data, err := readCommitted(j.Dir(), "plans", int64(v.planN), v.planSha)
	if err != nil {
		return nil, err
	}
	plan, err := hostbuild.DecodePlan(data)
	if err != nil {
		return nil, fmt.Errorf("plan: %w", err)
	}
	return plan, nil
}

// errCommittedMismatch: a committed <sub>/<n>.json whose content is not
// the one its journal record names (damaged or replaced evidence).
var errCommittedMismatch = errors.New("does not match its journal record")

// readCommitted reads <sub>/<n>.json and checks its SHA-256.
func readCommitted(dir, sub string, n int64, want string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, sub, strconv.FormatInt(n, 10)+".json")) //nolint:gosec // the build directory
	if err != nil {
		return nil, fmt.Errorf("reading %s %d: %w", sub, n, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != want {
		return nil, fmt.Errorf("%s %d %w", sub, n, errCommittedMismatch)
	}
	return data, nil
}

// writeImmutable writes <sub>/<n>.json: temporary file, fsync, rename
// (never over an existing file), directory fsync.
func writeImmutable(buildDir, sub string, n int, data []byte) error {
	dir := filepath.Join(buildDir, sub)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", sub, err)
	}
	if err := syncDir(buildDir); err != nil {
		return err
	}
	name := filepath.Join(dir, strconv.Itoa(n)+".json")
	if _, err := os.Lstat(name); err == nil {
		return fmt.Errorf("%s already exists: it is immutable", name)
	}
	tmp := name + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the build directory
	if err != nil {
		return fmt.Errorf("%s: %w", sub, err)
	}
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return fmt.Errorf("%s: %w", sub, err)
	}
	if err := os.Rename(tmp, name); err != nil {
		return fmt.Errorf("%s: %w", sub, err)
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

// ---- the no-op path (N51 decision, §11.8) ----

// NoopSchema is the schema of noop/1.json.
const NoopSchema = "strata-host-build-noop/1"

// NoopEvidence is the durable verification of a no-op build: what makes
// it SUCCEEDED already-present without a build client.
type NoopEvidence struct {
	Schema           string    `json:"schema"`
	PlanID           string    `json:"planId"`
	BuildSet         []string  `json:"buildSet"`
	DryRunSha256     string    `json:"dryRunSha256"`
	DryRunEmpty      bool      `json:"dryRunEmpty"`
	OutPath          string    `json:"outPath"`
	OutputValid      bool      `json:"outputValid"`
	CheckedAt        time.Time `json:"checkedAt"`
	RootLink         string    `json:"rootLink"`
	RootVerified     bool      `json:"rootVerified"`
	DaemonInvocation string    `json:"daemonInvocation"`
	NixClient        string    `json:"nixClient"`
	Note             string    `json:"note"`
}

// NoopNote is stated with every no-op result.
const NoopNote = "nothing was built: the planned build set is empty and the output was already valid; no build client, start gate or realization ran"

// noop completes a build whose verified plan has B = ∅ after its final
// check (FINAL_CHECK noop): the output root by registration (never
// realization), then the NOOP commit point, then TERMINAL SUCCEEDED
// already-present, then the input roots' release. It never calls Realize
// and never creates a start gate, a build stream or a build-root intent.
func (m *Manager) noop(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan) error {
	v := replay(j)
	if len(plan.BuildSet) != 0 || len(plan.Closure.BuildSet) != 0 || !v.noopFinal || v.dryRun == nil || !v.dryRun.Bool("empty") || !v.dryRun.Bool("equalsB") {
		return refuse(hostbuild.RefusedPlanMismatch, "the no-op path needs an empty, dry-run-confirmed build set and its final check")
	}
	out := plan.Identity.Target.OutPath
	check := m.unchanged(ctx, plan.Identity.Nix)
	link, err := m.Roots.RegisterOutputRoot(ctx, j, out, check)
	if errors.Is(err, buildjournal.ErrJournalRefused) {
		return fmt.Errorf("output root: %w", err) // R-S slice 3: classification kept, not a refusal
	}
	if err != nil {
		if code := codeOf(err); code == hostbuild.RefusedConfiguration || code == hostbuild.RefusedNixVersion {
			return err //nolint:wrapcheck // a refusal
		}
		return refuse(hostbuild.RefusedInputUnprotected, "the output %s can't be rooted: %v", out, err)
	}
	checked := m.now().UTC()
	valid, err := m.Nix.CheckValidity(ctx, out)
	switch {
	case err != nil:
		return refuse(hostbuild.RefusedInputUnprotected, "validity of %s: %v", out, err)
	case !valid:
		return refuse(hostbuild.RefusedInputUnprotected, "%s is not valid: an absent output is never already present", out)
	}
	if err := m.Roots.Verify(ctx, link, out); err != nil {
		return refuse(hostbuild.RefusedInputUnprotected, "output root %s: %v", link, err)
	}
	if err := check(); err != nil {
		return err
	}
	ev := NoopEvidence{
		Schema: NoopSchema, PlanID: plan.PlanID, BuildSet: []string{}, DryRunSha256: v.dryRun.Str("sha256"),
		DryRunEmpty: true, OutPath: out, OutputValid: true, CheckedAt: checked, RootLink: link, RootVerified: true,
		DaemonInvocation: plan.Identity.Nix.DaemonInvocation, NixClient: plan.Identity.Nix.ClientBinary, Note: NoopNote,
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encoding the no-op evidence: %w", err)
	}
	if err := writeImmutable(j.Dir(), "noop", 1, data); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if _, err := j.Append("NOOP", "noop", 0, map[string]any{
		"n": 1, "sha256": hex.EncodeToString(sum[:]), "planId": plan.PlanID, "outPath": out,
	}); err != nil {
		return fmt.Errorf("journaling NOOP: %w", err)
	}
	m.at("after-noop")
	if err := m.completeNoop(j); err != nil {
		return err
	}
	m.retention()
	return nil
}

// errNoopUnverified marks a genuine verification failure of a committed
// no-op: its evidence is missing, damaged, not a verified no-op, or not of
// this build's final-checked plan, output and output root. Only this ends
// the build FAILED (live or at startup); any other completeNoop error is
// operational (a journal append, a registration read, a root release) and
// leaves the committed no-op pending for startup recovery (R-S N-1).
var errNoopUnverified = errors.New("the committed no-op does not verify")

// completeNoop writes the terminal records of a committed no-op (live,
// and at startup: like a committed EVIDENCE, the NOOP record is the
// commit point). The NOOP evidence must verify; otherwise nothing is
// written here, the error wraps errNoopUnverified and the build ends
// FAILED interrupted-before-build (nothing was built). It is idempotent:
// a committed STATE{to SUCCEEDED} is never appended again, so a retry
// after a failed TERMINAL append only writes what is missing.
func (m *Manager) completeNoop(j *buildjournal.Journal) error {
	v := replay(j)
	if v.terminal || v.noop == nil || v.gate || !v.noopFinal {
		return nil
	}
	n, _ := v.noop.Payload["n"].(int64)
	data, err := readCommitted(j.Dir(), "noop", n, v.noop.Str("sha256"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errCommittedMismatch) {
		return fmt.Errorf("%w: %w", errNoopUnverified, err)
	}
	if err != nil {
		return err
	}
	var ev NoopEvidence
	if err := json.Unmarshal(data, &ev); err != nil || ev.Schema != NoopSchema || !ev.OutputValid || !ev.RootVerified {
		return fmt.Errorf("%w: the no-op evidence is not a verified no-op", errNoopUnverified)
	}
	// The evidence is of this build's final-checked plan and registered
	// output, never of another plan or path.
	reg, err := j.Registration()
	if err != nil {
		return fmt.Errorf("build registration: %w", err)
	}
	if ev.PlanID == "" || ev.PlanID != v.finalID || ev.PlanID != v.noop.Str("planId") ||
		ev.OutPath != reg.OutPath || ev.OutPath != v.noop.Str("outPath") {
		return fmt.Errorf("%w: the no-op evidence is not of this build's final-checked plan and output", errNoopUnverified)
	}
	if v.created[ev.RootLink] != ev.OutPath {
		return fmt.Errorf("%w: the no-op's output root has no ROOT_CREATED", errNoopUnverified)
	}
	if v.state != hostbuild.StateSucceeded {
		if _, err := j.Append("STATE", "noop", 0, map[string]any{"from": v.state, "to": hostbuild.StateSucceeded}); err != nil {
			return fmt.Errorf("journaling STATE: %w", err)
		}
	}
	m.at("noop-after-state")
	if _, err := j.Append("TERMINAL", "noop", 0, map[string]any{
		"state": hostbuild.StateSucceeded, "outcome": hostbuild.OutcomeAlreadyPresent, "noop": true,
	}); err != nil {
		return fmt.Errorf("journaling TERMINAL: %w", err)
	}
	m.at("noop-after-terminal")
	if _, err := m.Roots.Release(j, hostroots.KindInput); err != nil {
		return fmt.Errorf("releasing input roots: %w", err)
	}
	return nil
}
