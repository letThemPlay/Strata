//go:build linux && (amd64 || arm64)

// Package buildctl is the controller integration of host builds (design
// addendum §2, §3, §5.4, §9.3, §11.6, §12, §13; stage 5b-7). It owns the
// build records under <state>/builds and runs each build's explicit,
// journaled workflow:
//
//	ADMITTED (D10 admission, registration.json with the §3 identity)
//	→ VALIDATING (target and evaluation provenance)
//	→ PLANNING: plan → protect F → re-plan (≤ 3) → dry-run = B → coverage
//	→ final check (Nix context and frontier roots outside targetMu; the
//	  target compared and FINAL_CHECK journaled under targetMu)
//	→ B ≠ ∅: BUILDING and realization through the 5b-6 start gate
//	→ B = ∅: the no-op path (output root by registration, NOOP, SUCCEEDED
//	  already-present), never realization.
//
// It also resolves UNCERTAIN builds (§9.3), recreates build roots
// (recover-root, §11.6), applies root retention (§11.4), materializes
// record.json (§12.1) and runs startup recovery (§2, §11.5, §12.3) before
// the API is served. No controller lock is held while a build runs, and
// none while waiting for anything an operator does.
//
// Lock order (§2.1): Manager.mu (creation, retention, resolve and
// recover-root; never held while calling the controller's target
// methods) is independent of the controller's syncMu → targetMu → hostMu
// → c.mu; the journal's own mutex is a leaf.
package buildctl

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Target is the controller's current target identity (§3).
type Target struct {
	Epoch      string
	Generation uint64
	Commit     string
	Pinned     bool
	Repository string
	Branch     string
	Node       string
	// LastApplied is the forward-only reference of a branch target (§3:
	// re-verified at the final check if it changed); not identity.
	LastApplied string
}

// Evaluation is a successful evaluation of the target's system (PR 5a),
// with its provenance (N48).
type Evaluation struct {
	Commit, Tree, FlakeLock, Node, EvaluationTarget string
	DrvPath, OutPath, NixClient                     string
}

// Source is the controller: its target, its planning evaluation lookup
// and the final check under targetMu. Errors are refusals carrying their
// §13.1 code (refused-target-state, stale) or failures.
type Source interface {
	Target() (Target, error)
	Evaluation(client string) (Evaluation, error)
	FinalCheck(ctx context.Context, want Target, fn func() error) error
}

// Planner is hostplan.Planner.
type Planner interface {
	Plan(ctx context.Context, target hostbuild.TargetIdentity) (*hostbuild.BuildPlan, error)
	DryRun(ctx context.Context, plan *hostbuild.BuildPlan, current hostbuild.TargetIdentity) (*hostbuild.DryRunReport, error)
}

// Roots is hostroots.Manager.
type Roots interface {
	InputLink(buildID, path string) string
	BuildLink(id string) string
	RegisterInputChecked(ctx context.Context, j *buildjournal.Journal, path string, check func() error) error
	RegisterOutputRoot(ctx context.Context, j *buildjournal.Journal, path string, check func() error) (string, error)
	Verify(ctx context.Context, link, path string) error
	Release(j *buildjournal.Journal, kinds ...string) (hostroots.ReleaseResult, error)
	Status(j *buildjournal.Journal) (hostroots.Report, error)
	StatusOf(j *buildjournal.Journal, recs []buildjournal.Record) (hostroots.Report, error)
	BuildStatus(j *buildjournal.Journal) (hostbuild.BuildStatus, error)
	Admission(journals []*buildjournal.Journal) (hostbuild.Admission, error)
	Recover(ctx context.Context, j *buildjournal.Journal) (hostroots.Report, error)
	RecoverRoot(ctx context.Context, j *buildjournal.Journal, uid int64, link, path string) (hostroots.RootRecovery, error)
}

// Executor is hostexec.Executor.
type Executor interface {
	Realize(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan) (hostbuild.Classification, error)
	Recover(j *buildjournal.Journal) (hostexec.RecoverResult, error)
	Resolve(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan, uid int64) (hostexec.Resolution, error)
}

// Nix is the verified client (guard 6) and the validity check (row 4).
type Nix interface {
	Client(ctx context.Context) (string, string, error)
	CheckValidity(ctx context.Context, path string) (bool, error)
}

// Manager runs host builds.
type Manager struct {
	// Dir is the controller's state directory; records are in Dir/builds.
	Dir     string
	Source  Source
	Planner Planner
	Roots   Roots
	Exec    Executor
	Nix     Nix
	// Attest returns the daemon invocation of the currently accepted
	// attestation (§10.5).
	Attest func() (string, error)
	// Node and Repository are the controller's configured node and
	// repository: the build execution domain it serves (§11.6 condition 3).
	Node, Repository string
	// Invocation is the controller's INVOCATION_ID (recorded only).
	Invocation    string
	StrataVersion string
	BootID        string
	Now           func() time.Time
	Log           *slog.Logger
	// MaxReplans bounds the re-plan loop (§5.4 step 4: 3).
	MaxReplans int
	// Owner is the process's ownership lock of Dir's build journals
	// (owner.go), acquired and retained by the controller for its life.
	// Recover refuses without a held Owner of Dir; every entry point is
	// unusable once it is closed.
	Owner *Owner

	// hook, if set (tests), runs at named crash points; faultpoint.Hit
	// marks the same points in fault-injection builds (VM tests).
	hook func(point string)

	mu       sync.Mutex // creation, retention
	opMu     sync.Mutex // resolve and recover-root: one at a time (409 busy)
	journals map[string]*buildjournal.Journal
	// ready is set once Recover completed with a held Owner. Both under
	// mu. recovering: Recover was called (it runs once).
	ready      bool
	recovering bool
	base       context.Context //nolint:containedctx // builds run in the controller's context
	running    sync.WaitGroup

	// Acceptance and shutdown (accept, Shutdown): acceptMu orders
	// registering an operation against closing. ops: accepted opMu
	// operations (resolve, recover-root); running: accepted builds.
	acceptMu sync.Mutex
	closing  bool
	ops      sync.WaitGroup
	// diagMu (a leaf) guards lives: per build, what this controller run
	// knows beyond the journal (diag.go).
	diagMu sync.Mutex
	lives  map[string]*live

	// inAccept, afterAccept and afterClose, if set (tests), run inside
	// accept after the registration (acceptMu held), after an accepted
	// resolve's, recover-root's or build creation's acceptance (before it
	// starts; for a build, before its journal exists, m.mu held) and in
	// Shutdown after its transition.
	inAccept, afterAccept, afterClose func()
}

// Refusal is a refused request: its code (§13.1, §13.2) and reason.
type Refusal struct {
	Code          string
	Reason        string
	BlockingBuild string
	Conditions    []string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Reason }

// Request-level codes (§13.2) beside the §13.1 refusal codes.
const (
	CodeNotEligible   = "not-eligible"
	CodeNotUncertain  = hostexec.ResolveNotUncertain
	CodeEstablished   = hostexec.ResolveNotEstablished
	CodeBusy          = hostbuild.RefusalBusy
	codeInterrupted   = hostroots.OutcomeInterruptedBeforeBuild
	defaultMaxReplans = 3
)

// ErrNotFound is returned for an unknown build ID.
var ErrNotFound = errors.New("no such build")

func refuse(code, format string, a ...any) error {
	return &Refusal{Code: code, Reason: fmt.Sprintf(format, a...)}
}

// codeOf returns the §13.1 refusal code of err ("" if none).
func codeOf(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return hostbuild.RefusalCode(err)
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) log() *slog.Logger {
	if m.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return m.Log
}

func (m *Manager) at(point string) {
	faultpoint.Hit("buildctl-" + point)
	if m.hook != nil {
		m.hook(point)
	}
}

func (m *Manager) buildsDir() string { return filepath.Join(m.Dir, "builds") }

// Wait waits for accepted resolves and recover-roots and running builds
// (tests; the controller's shutdown uses Shutdown).
func (m *Manager) Wait() {
	m.ops.Wait()
	m.running.Wait()
}

// journal returns the open journal of build id.
func (m *Manager) journal(id string) (*buildjournal.Journal, error) {
	if !hostbuild.ValidBuildID(id) {
		return nil, refuse("invalid", "invalid build ID %q", id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(); err != nil {
		return nil, err
	}
	j := m.journals[id]
	if j == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return j, nil
}

// all returns every open journal, oldest first (m.mu held).
func (m *Manager) allLocked() []*buildjournal.Journal {
	ids := make([]string, 0, len(m.journals))
	for id := range m.journals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*buildjournal.Journal, 0, len(ids))
	for _, id := range ids {
		out = append(out, m.journals[id])
	}
	return out
}

// Admission is the D10 decision over every build (§9.4).
func (m *Manager) Admission() (hostbuild.Admission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.readyLocked(); err != nil {
		return hostbuild.Admission{}, err
	}
	return m.Roots.Admission(m.allLocked()) //nolint:wrapcheck // described by hostroots
}

// Expect is the optional create precondition (§13.2).
type Expect struct {
	Commit  string `json:"commit"`
	DrvPath string `json:"drvPath"`
}

// admitLocked is the D10 decision as a refusal (m.mu held).
func (m *Manager) admitLocked() error {
	if err := m.readyLocked(); err != nil {
		return err
	}
	adm, err := m.Roots.Admission(m.allLocked())
	if err != nil {
		return refuse(hostbuild.RefusalOrphanBuild, "admission can't be decided: %v", err)
	}
	code := adm.Refusal()
	if code == "" {
		return nil
	}
	r := &Refusal{Code: code, BlockingBuild: adm.BlockingBuild, Reason: "build " + adm.BlockingBuild}
	if adm.Reason != "" {
		r.Reason += ": " + adm.Reason
	}
	if code == hostbuild.RefusalOrphanBuild {
		r.Reason += "; resolve it first (strata host resolve " + adm.BlockingBuild + ")"
	} else {
		r.Reason += " is in progress"
	}
	return r
}

// identity is the §3 identity of target t evaluated as ev.
func identity(t Target, ev Evaluation) hostbuild.TargetIdentity {
	return hostbuild.TargetIdentity{
		Repository: t.Repository, Branch: t.Branch, Pinned: t.Pinned, Commit: t.Commit,
		Tree: ev.Tree, FlakeLock: ev.FlakeLock, Node: t.Node, EvaluationTarget: ev.EvaluationTarget,
		TargetEpoch: t.Epoch, TargetGeneration: t.Generation, DrvPath: ev.DrvPath, OutPath: ev.OutPath,
		EvaluationClient: ev.NixClient,
	}
}

// current is the controller's current target identity for the verified
// client: the target, and the planning evaluation of exactly that commit
// by that client (N48). Missing evaluation → refused-target-state.
func (m *Manager) current(ctx context.Context) (Target, Evaluation, string, error) {
	t, err := m.Source.Target()
	if err != nil {
		return Target{}, Evaluation{}, "", err //nolint:wrapcheck // a refusal
	}
	client, _, err := m.Nix.Client(ctx)
	if err != nil {
		if errors.Is(err, nixexec.ErrNixVersion) {
			return Target{}, Evaluation{}, "", refuse(hostbuild.RefusedNixVersion, "%v", err)
		}
		return Target{}, Evaluation{}, "", fmt.Errorf("nix client: %w", err)
	}
	ev, err := m.Source.Evaluation(client)
	if err != nil {
		return Target{}, Evaluation{}, "", refuse(hostbuild.RefusedTargetState,
			"no successful evaluation of the current target (%s) by the verified Nix client %s; evaluate it first (strata host evaluate): %v",
			short(t.Commit), client, err)
	}
	if ev.Commit != t.Commit || ev.Node != t.Node {
		return Target{}, Evaluation{}, "", refuse(hostbuild.RefusedStale, "the evaluation is of %s, the target is %s", short(ev.Commit), short(t.Commit))
	}
	return t, ev, client, nil
}

// Summary is a build summary (§13.2).
type Summary struct {
	ID          string    `json:"id"`
	State       string    `json:"state"`
	Outcome     string    `json:"outcome,omitempty"`
	Resolved    bool      `json:"resolved"`
	Node        string    `json:"node"`
	Commit      string    `json:"commit"`
	Tree        string    `json:"tree,omitempty"`
	FlakeLock   string    `json:"flakeLock,omitempty"`
	OutPath     string    `json:"outPath"`
	CreatedAt   time.Time `json:"createdAt"`
	CompletedAt time.Time `json:"completedAt,omitzero"`
	// Completion is "pending" (CompletionPending) while a STATE record has
	// moved the build to an outcome state (SUCCEEDED or FAILED) but its
	// TERMINAL record is not journaled (R-S N-1): state is the journal's,
	// but the outcome is not final, outcome and completedAt are empty and
	// the build is not settled. Absent otherwise (and so absent from every
	// earlier record.json).
	Completion string `json:"completion,omitempty"`
	Roots      string `json:"roots"`
	// RootRelease is the root release after the outcome (Increment 19):
	// withheld | pending | incomplete | complete; absent before TERMINAL.
	// SUCCEEDED is the build's outcome; the release is a separate stage.
	RootRelease string `json:"rootRelease,omitempty"`
	// Settled: the operation is finished (settled). Derived with state and
	// rootRelease from one journal snapshot; the one completion condition
	// (strata host build --wait waits for it).
	Settled bool `json:"settled"`
	// RootReleaseDiagnostic, while rootRelease is pending or incomplete:
	// what this controller run knows beyond the journal (diag.go). Not in
	// record.json.
	RootReleaseDiagnostic *ReleaseDiagnostic `json:"rootReleaseDiagnostic,omitempty"`
	// Journal is the journal object's state when it is not usable
	// (metadata-degraded, refused or corrupt; R-S slice 3), from this
	// controller process's state: set by Show and List, never in
	// record.json (a refusal is never persisted; a restart opens the
	// journal afresh).
	Journal *JournalStatus `json:"journal,omitempty"`

	pendingIntent bool // ROOTS_RELEASE_INTENT without ROOTS_RELEASED (this snapshot)
}

// JournalStatus is a build journal's state other than usable.
type JournalStatus struct {
	// State: metadata-degraded (a valid record beyond head.json not yet
	// adopted; startup recovery adopts it first, so not expected to be
	// seen; blocks admission as journal-metadata-degraded, R-S slice 4),
	// refused (no append in this process; blocks admission as
	// journal-refused) or corrupt (§12.3; blocks admission as
	// journal-corrupt).
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// journalStatus is j's JournalStatus, nil when the journal is usable.
func journalStatus(j *buildjournal.Journal) *JournalStatus {
	switch st := j.State(); st {
	case buildjournal.StateUsable:
		return nil
	case buildjournal.StateRefused:
		return &JournalStatus{State: st.String(), Reason: truncate(j.Refused(), MaxDiagnosticError)}
	case buildjournal.StateCorrupt:
		return &JournalStatus{State: st.String(), Reason: j.Corrupt()}
	default:
		return &JournalStatus{State: st.String()}
	}
}

// CompletionPending is the completion of an outcome state without its
// TERMINAL record.
const CompletionPending = "pending"

// Final reports whether the build's outcome is journaled final (its
// TERMINAL record): never while completion is pending.
func (s Summary) Final() bool {
	switch s.State {
	case hostbuild.StateSucceeded, hostbuild.StateFailed, hostbuild.StateUncertain:
		return s.Completion == ""
	}
	return false
}

// settled is the completion condition: the state is terminal and the root
// release is not pending (complete, incomplete, or withheld: an unresolved
// UNCERTAIN build, or a corrupt journal). A resolved UNCERTAIN build whose
// release is pending is not settled.
func settled(state, rootRelease string) bool {
	switch state {
	case hostbuild.StateSucceeded, hostbuild.StateFailed, hostbuild.StateUncertain:
		return rootRelease != "" && rootRelease != RootReleasePending
	}
	return false
}

// Create admits a new build and starts its workflow (§13.2 POST builds).
// The 202 summary is PENDING: acceptance, never a result.
func (m *Manager) Create(ctx context.Context, uid int64, expect *Expect) (Summary, error) {
	// D10 first (the domain-level block), then the target, then D10 again
	// atomically with the creation. m.mu is never held while the
	// controller's target methods run.
	m.mu.Lock()
	err := m.admitLocked()
	m.mu.Unlock()
	if err != nil {
		return Summary{}, err
	}
	t, ev, client, err := m.current(ctx)
	if err != nil {
		return Summary{}, err
	}
	if expect != nil && (expect.Commit != t.Commit || (expect.DrvPath != "" && expect.DrvPath != ev.DrvPath)) {
		return Summary{}, refuse(hostbuild.RefusedStale, "expected commit %s (%s), the current target is %s (%s)",
			short(expect.Commit), expect.DrvPath, short(t.Commit), ev.DrvPath)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.admitLocked(); err != nil {
		return Summary{}, err
	}
	// The linearisation point with the controller's shutdown (Increment
	// 22): registered in running here, before anything durable, or refused
	// (unavailable, not-accepted) with nothing written.
	base := m.base //nolint:contextcheck // a build runs in the controller's context, never the request's
	if base == nil {
		base = context.WithoutCancel(ctx) // no controller context (tests): never the request's
	}
	if err := m.accept(base, ctx, &m.running); err != nil {
		return Summary{}, err
	}
	started := false
	defer func() {
		if !started {
			m.running.Done() // accepted, but the build couldn't be created: nothing runs
		}
	}()
	if m.afterAccept != nil {
		m.afterAccept()
	}
	now := m.now().UTC()
	id, err := newID(now)
	if err != nil {
		return Summary{}, err
	}
	uidv := uid
	ident := identity(t, ev)
	reg := buildjournal.Registration{
		BuildID: id, OutPath: ev.OutPath, NixClient: client, CreatedAt: now.UnixNano(),
		Identity: &buildjournal.Identity{
			Repository: ident.Repository, Branch: ident.Branch, Pinned: ident.Pinned, Commit: ident.Commit,
			Tree: ident.Tree, FlakeLock: ident.FlakeLock, Node: ident.Node, EvaluationTarget: ident.EvaluationTarget,
			TargetEpoch: ident.TargetEpoch, TargetGeneration: ident.TargetGeneration, DrvPath: ident.DrvPath,
			OutPath: ident.OutPath, EvaluationClient: ident.EvaluationClient,
		},
		RequesterUID: &uidv, ControllerInvocation: m.Invocation, StrataVersion: m.StrataVersion,
	}
	j, err := buildjournal.Create(filepath.Join(m.buildsDir(), id), reg, m.now, m.BootID)
	if err != nil {
		return Summary{}, fmt.Errorf("creating build %s: %w", id, err)
	}
	if _, err := j.Append("ADMITTED", "admission", 0, map[string]any{"uid": uid}); err != nil {
		if errors.Is(err, buildjournal.ErrJournalRefused) {
			// R-S slice 3: ADMITTED's commit is indeterminate (it may be
			// durable): the build stays known to this process, its journal
			// refused, so admission is blocked (journal-refused) until a
			// restart recovers it from its files. No workflow runs.
			m.journals[id] = j
		}
		return Summary{}, fmt.Errorf("journaling ADMITTED: %w", err)
	}
	end := m.begin(id) // running from before the build is visible
	m.journals[id] = j
	m.materialize(j)
	s, _ := m.summary(j) // PENDING: before the workflow starts
	// Accepted: the build exists and runs in the controller's context; the
	// request's client may already be gone (the build continues).
	started = true
	go m.run(base, j, t, ev, end)
	return s, nil
}

// run is one build's workflow; a refusal ends it FAILED with the refusal
// code. On shutdown before BUILDING, nothing more is written: startup
// recovery settles it (FAILED interrupted-before-build).
//
// end marks the build's operation ended (diag.go); it runs before the wait
// group's Done, so nothing waiting for the build sees it still running.
func (m *Manager) run(ctx context.Context, j *buildjournal.Journal, t Target, ev Evaluation, end func()) {
	defer m.running.Done()
	defer end()
	defer m.materialize(j)
	m.at("run-start")
	err := m.workflow(ctx, j, t, ev)
	if err == nil {
		return
	}
	id := filepath.Base(j.Dir())
	if ctx.Err() != nil {
		m.log().WarnContext(ctx, "host build interrupted by shutdown", "build", id, "error", err)
		return
	}
	m.log().WarnContext(ctx, "host build refused or failed", "build", id, "error", err)
	m.at("run-error")
	v := replay(j)
	if v.terminal || v.gate {
		if v.terminal {
			m.releaseFailed(ctx, j, err)
		}
		return // realization (or the no-op commit) decided the outcome
	}
	if jerr := j.Writable(); jerr != nil || errors.Is(err, buildjournal.ErrJournalRefused) {
		// R-S slice 3: the journal refuses appends (an indeterminate or
		// refused append outcome, here or earlier): no compensating
		// FAILED record and no root release. The build stays as its
		// journal records it, admission is blocked (journal-refused) and
		// startup recovery settles it from the files.
		m.log().ErrorContext(ctx, "host build: journal refused; nothing more is recorded in this process",
			"build", id, "error", truncate(err.Error(), MaxDiagnosticError), "journal", jerr)
		return
	}
	if v.noop != nil && !errors.Is(err, errNoopUnverified) {
		// A committed no-op whose completion failed operationally (a
		// journal append, a registration read): its outcome is decided by
		// the NOOP commit point, never FAILED here. No live retry: the
		// build stays pending and startup recovery completes it (R-S N-1).
		m.log().ErrorContext(ctx, "host build: committed no-op not completed; startup recovery completes it",
			"build", id, "error", truncate(err.Error(), MaxDiagnosticError))
		return
	}
	code := codeOf(err)
	if code == "" {
		code = codeInterrupted
	}
	if ferr := m.fail(j, code, err.Error()); ferr != nil {
		m.log().ErrorContext(ctx, "host build: recording the refusal failed", "build", id, "error", ferr)
		if replay(j).terminal {
			m.releaseFailed(ctx, j, ferr)
		}
	}
}

// releaseFailed: after the outcome was journaled, the build's remaining
// records or its root release failed in this run. Nothing more is tried
// live (the journal may be what failed): its roots stay as they are and
// startup recovery completes the release. Reported (diag.go) and logged.
func (m *Manager) releaseFailed(ctx context.Context, j *buildjournal.Journal, err error) {
	id := filepath.Base(j.Dir())
	if r, rerr := m.record(j); rerr == nil && r.RootRelease == RootReleaseComplete {
		return // the release completed; the error came after it
	}
	m.noteReleaseError(id, err)
	m.log().ErrorContext(ctx, "host build root release failed: its roots are kept; startup recovery retries",
		"build", id, "error", truncate(err.Error(), MaxDiagnosticError))
}

// fail ends a build that never started realization: STATE → FAILED,
// TERMINAL {FAILED, outcome: code, refusal}, then every created root of
// the build is released (§11.4).
func (m *Manager) fail(j *buildjournal.Journal, code, reason string) error {
	v := replay(j)
	if _, err := j.Append("STATE", "workflow", 0, map[string]any{"from": v.state, "to": hostbuild.StateFailed}); err != nil {
		return fmt.Errorf("journaling STATE: %w", err)
	}
	if _, err := j.Append("TERMINAL", "workflow", 0, map[string]any{
		"state": hostbuild.StateFailed, "outcome": code, "refusal": code != codeInterrupted, "reason": truncate(reason, 1024),
	}); err != nil {
		return fmt.Errorf("journaling TERMINAL: %w", err)
	}
	if _, err := m.Roots.Release(j, hostroots.KindInput, hostroots.KindBuild, hostroots.KindOutput); err != nil {
		return fmt.Errorf("releasing roots: %w", err)
	}
	return nil
}

func (m *Manager) state(j *buildjournal.Journal, from, to string) error {
	if _, err := j.Append("STATE", "workflow", 0, map[string]any{"from": from, "to": to}); err != nil {
		return fmt.Errorf("journaling STATE: %w", err)
	}
	m.materialize(j)
	return nil
}

// nixContext is the verified client and the attested daemon now.
func (m *Manager) nixContext(ctx context.Context) (hostbuild.NixContext, error) {
	inv, err := m.Attest()
	if err != nil {
		return hostbuild.NixContext{}, refuse(hostbuild.RefusedConfiguration, "daemon attestation: %v", err)
	}
	bin, version, err := m.Nix.Client(ctx)
	if err != nil {
		if errors.Is(err, nixexec.ErrNixVersion) {
			return hostbuild.NixContext{}, refuse(hostbuild.RefusedNixVersion, "%v", err)
		}
		return hostbuild.NixContext{}, fmt.Errorf("nix client: %w", err)
	}
	return hostbuild.NixContext{ClientVersion: version, ClientBinary: bin, DaemonInvocation: inv}, nil
}

// unchanged returns the provenance check run around every root
// registration (N53): the attested daemon instance and the verified client
// are the ones the plan is bound to.
func (m *Manager) unchanged(ctx context.Context, want hostbuild.NixContext) func() error {
	return func() error {
		nc, err := m.nixContext(ctx)
		switch {
		case err != nil:
			return err
		case nc.DaemonInvocation != want.DaemonInvocation:
			return refuse(hostbuild.RefusedConfiguration, "the nix-daemon instance changed (%s → %s)", want.DaemonInvocation, nc.DaemonInvocation)
		case nc.ClientBinary != want.ClientBinary || nc.ClientVersion != want.ClientVersion:
			return refuse(hostbuild.RefusedNixVersion, "the Nix client changed (%s → %s)", want.ClientBinary, nc.ClientBinary)
		}
		return nil
	}
}

// stage is checked at every stage boundary of the workflow before the
// start gate (Increment 22): once the controller's context ended (its
// shutdown), the build stops before its next stage and nothing more is
// written; startup recovery settles it (FAILED interrupted-before-build).
// A Nix command already running fails on the cancelled context as well.
func stage(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped by the controller's shutdown: %w", err)
	}
	return nil
}

// workflow is §5.4 for one build.
func (m *Manager) workflow(ctx context.Context, j *buildjournal.Journal, t Target, ev Evaluation) error {
	if err := stage(ctx); err != nil {
		return err
	}
	// VALIDATING: the target and the evaluation are still the admitted ones.
	if err := m.state(j, hostbuild.StatePending, hostbuild.StateValidating); err != nil {
		return err
	}
	ident := identity(t, ev)
	if err := m.fresh(ctx, ident); err != nil {
		return err
	}
	// PLANNING.
	if err := stage(ctx); err != nil {
		return err
	}
	if err := m.state(j, hostbuild.StateValidating, hostbuild.StatePlanning); err != nil {
		return err
	}
	plan, err := m.Planner.Plan(ctx, ident)
	if err != nil {
		return err //nolint:wrapcheck // a refusal or a described failure
	}
	n := 1
	if err := savePlan(j, n, plan); err != nil {
		return err
	}
	// Protect, then re-plan until B and F are stable (at most MaxReplans).
	maxReplans := m.MaxReplans
	if maxReplans == 0 {
		maxReplans = defaultMaxReplans
	}
	for i := 0; ; i++ {
		if err := stage(ctx); err != nil {
			return err
		}
		if err := m.protect(ctx, j, plan); err != nil {
			return err
		}
		next, err := m.Planner.Plan(ctx, ident)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		if next.PlanID == plan.PlanID {
			break
		}
		if i == maxReplans-1 {
			return refuse(hostbuild.RefusedInputUnprotected, "the build set or frontier kept changing after %d re-plans", maxReplans)
		}
		n++
		if err := savePlan(j, n, next); err != nil {
			return err
		}
		plan = next
	}
	// Dry-run (§5.5): its build set must equal B.
	if err := stage(ctx); err != nil {
		return err
	}
	report, err := m.Planner.DryRun(ctx, plan, ident)
	if err != nil {
		return err //nolint:wrapcheck // a refusal
	}
	if _, err := j.Append("DRYRUN", "plan", 0, map[string]any{
		"planId": plan.PlanID, "sha256": report.OutputSha256, "equalsB": report.MatchesPlan, "empty": report.Empty,
	}); err != nil {
		return fmt.Errorf("journaling DRYRUN: %w", err)
	}
	// Final check.
	noop := len(plan.BuildSet) == 0
	if err := stage(ctx); err != nil {
		return err
	}
	if err := m.finalCheck(ctx, j, t, ev, plan, noop); err != nil {
		return err
	}
	m.materialize(j)
	m.at("after-final-check")
	// The last boundary: after it, the no-op commit or the start gate.
	if err := stage(ctx); err != nil {
		return err
	}
	if noop {
		return m.noop(ctx, j, plan)
	}
	c, err := m.Exec.Realize(ctx, j, plan)
	if err != nil && ctx.Err() != nil {
		// Shutdown: a precondition failure caused by the cancelled context
		// is not a refusal. Nothing more is written (N55); startup recovery
		// settles the BUILDING journal (no GATE: interrupted-before-build).
		return err //nolint:wrapcheck // as below
	}
	if err != nil && errors.Is(err, hostexec.ErrPrecondition) && j.Writable() == nil {
		// Nothing was started and nothing written (§9.1 not-started): the
		// build ends FAILED with the refusal, its roots released.
		code := codeOf(err)
		if code == "" {
			code = codeInterrupted
		}
		return m.fail(j, code, err.Error())
	}
	if err != nil {
		return err //nolint:wrapcheck // realization decided or will decide (recovery)
	}
	m.log().InfoContext(ctx, "host build finished", "build", filepath.Base(j.Dir()), "state", c.State, "outcome", c.Outcome)
	if c.State == hostbuild.StateSucceeded {
		m.retention()
	}
	return nil
}

// fresh: the admitted identity is still the controller's current one.
func (m *Manager) fresh(ctx context.Context, ident hostbuild.TargetIdentity) error {
	t, ev, _, err := m.current(ctx)
	if err != nil {
		return err
	}
	if cur := identity(t, ev); cur != ident {
		return refuse(hostbuild.RefusedStale, "the target moved since admission (generation %d → %d, commit %s → %s)",
			ident.TargetGeneration, cur.TargetGeneration, short(ident.Commit), short(cur.Commit))
	}
	return nil
}

// protect roots every frontier path not yet rooted (§5.4 step 3), with
// the attestation checked around each registration (N53).
func (m *Manager) protect(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan) error {
	id := filepath.Base(j.Dir())
	check := m.unchanged(ctx, plan.Identity.Nix)
	for _, p := range plan.Frontier {
		link := m.Roots.InputLink(id, p)
		if replay(j).created[link] == p {
			continue
		}
		// A present path that disappeared before it was rooted is not
		// registered (nothing written): the re-plan sees it (§5.4 step 4,
		// §5.5 tests). Coverage (§5.4 step 6) still requires a root for
		// every path of the final frontier.
		if valid, err := m.Nix.CheckValidity(ctx, p); err == nil && !valid {
			continue
		}
		if err := m.Roots.RegisterInputChecked(ctx, j, p, check); err != nil {
			if errors.Is(err, buildjournal.ErrJournalRefused) {
				return fmt.Errorf("frontier path %s: %w", p, err) // R-S slice 3: classification kept, not a refusal
			}
			if code := codeOf(err); code == hostbuild.RefusedConfiguration || code == hostbuild.RefusedNixVersion {
				return err //nolint:wrapcheck // a refusal
			}
			return refuse(hostbuild.RefusedInputUnprotected, "frontier path %s can't be protected: %v", p, err)
		}
	}
	return nil
}

// finalCheck is §3 and §5.4 steps 6–7: the Nix context and every frontier
// root are re-verified (Nix, outside targetMu); then, under targetMu, the
// target and its evaluation are compared and FINAL_CHECK (and, for a
// build, STATE BUILDING) journaled atomically.
func (m *Manager) finalCheck(ctx context.Context, j *buildjournal.Journal, t Target, ev Evaluation, plan *hostbuild.BuildPlan, noop bool) error {
	if c := j.Corrupt(); c != "" {
		return refuse(hostbuild.RefusalOrphanBuild, "journal-corrupt: %s", c)
	}
	if err := j.Writable(); err != nil {
		return fmt.Errorf("final check: %w", err) // refused in this process (R-S slice 3)
	}
	if err := hostbuild.VerifyPlan(plan); err != nil {
		return refuse(hostbuild.RefusedPlanMismatch, "%v", err)
	}
	if err := m.unchanged(ctx, plan.Identity.Nix)(); err != nil {
		return err
	}
	id := filepath.Base(j.Dir())
	created := replay(j).created
	for _, p := range plan.Frontier {
		link := m.Roots.InputLink(id, p)
		if created[link] != p {
			return refuse(hostbuild.RefusedInputUnprotected, "frontier path %s has no verified root (coverage, §5.4 step 6)", p)
		}
		if err := m.Roots.Verify(ctx, link, p); err != nil {
			return refuse(hostbuild.RefusedInputUnprotected, "frontier root %s: %v", link, err)
		}
	}
	client := plan.Identity.Nix.ClientBinary
	return m.Source.FinalCheck(ctx, t, func() error { //nolint:wrapcheck // a refusal or a journal failure
		cur, err := m.Source.Evaluation(client)
		if err != nil || cur != ev {
			return refuse(hostbuild.RefusedStale, "the target's evaluation changed before the final check")
		}
		if _, err := j.Append("FINAL_CHECK", "final-check", 0, map[string]any{
			"identity": plan.PlanID, "noop": noop, "generation": int64(t.Generation), //nolint:gosec // a counter
		}); err != nil {
			return fmt.Errorf("journaling FINAL_CHECK: %w", err)
		}
		if noop {
			return nil
		}
		if _, err := j.Append("STATE", "final-check", 0, map[string]any{"from": hostbuild.StatePlanning, "to": hostbuild.StateBuilding}); err != nil {
			return fmt.Errorf("journaling STATE: %w", err)
		}
		return nil
	})
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// newID returns a build ID (§12.1).
func newID(at time.Time) (string, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("build ID: %w", err)
	}
	return fmt.Sprintf("hb-%s-%x", at.UTC().Format("20060102T150405Z"), b), nil
}
