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
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostplan"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Unit tests of the 5b-7 orchestration with the real planner (hostplan)
// and the real root lifecycle (hostroots) over a fake Nix that has the
// pinned client's filesystem effects; realization is a fake executor (the
// real start gate is 5b-6's, tested there and in the VM tests).

const sdir = "/nix/store/"

var (
	topDrv  = sdir + strings.Repeat("a", 32) + "-nixos-system-hv-01.drv"
	topOut  = sdir + strings.Repeat("a", 31) + "z-nixos-system-hv-01"
	depDrv  = sdir + strings.Repeat("b", 32) + "-dep.drv"
	depOut  = sdir + strings.Repeat("b", 31) + "z-dep"
	client1 = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix"
	client2 = "/nix/store/7nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix"
	inv1    = strings.Repeat("ab", 16)
	inv2    = strings.Repeat("cd", 16)
	commit1 = strings.Repeat("1", 40)
	commit2 = strings.Repeat("4", 40)
)

func closure() []byte {
	drv := func(name, out, inputs string) string {
		return `{"name":"` + name + `","version":4,"outputs":{"out":{"path":"` + strings.TrimPrefix(out, sdir) + `"}},` +
			`"inputs":{"srcs":[],"drvs":{` + inputs + `}},"system":"x86_64-linux","builder":"/bin/sh","args":[],"env":{}}`
	}
	return []byte(`{"version":4,"derivations":{"` + strings.TrimPrefix(topDrv, sdir) + `":` +
		drv("nixos-system-hv-01", topOut, `"`+strings.TrimPrefix(depDrv, sdir)+`":{"outputs":["out"],"dynamicOutputs":{}}`) +
		`,"` + strings.TrimPrefix(depDrv, sdir) + `":` + drv("dep", depOut, "") + `}}`)
}

var k5 = strings.Join([]string{
	`@nix {"action":"start","id":11,"level":6,"parent":0,"text":"querying info about missing paths","type":0}`,
	`@nix {"action":"stop","id":11}`,
	`@nix {"action":"start","id":12,"level":0,"parent":0,"text":"","type":102}`,
	`@nix {"action":"start","id":13,"level":0,"parent":0,"text":"","type":104}`,
	`@nix {"action":"start","id":14,"level":0,"parent":0,"text":"","type":103}`,
	`@nix {"action":"stop","id":14}`,
	`@nix {"action":"stop","id":13}`,
	`@nix {"action":"stop","id":12}`,
}, "\n") + "\n"

// fakeNix is every Nix operation: the planner's (rows 3–5), the root
// lifecycle's (rows 4, 6, 7) and the client guard.
type fakeNix struct {
	mu        sync.Mutex
	auto      string
	valid     map[string]bool
	client    string
	inv       string
	attestErr error
	dry       *nixexec.DryRunResult // override
	regFail   bool
	// ctxAware: RegisterRoot fails on a cancelled context, as the real
	// client does (killed with its context).
	ctxAware  bool
	registers int
	dryRuns   int
	// hooks run at named points (a test's injection points).
	hooks map[string]func()
}

func (f *fakeNix) hook(name string) {
	f.mu.Lock()
	h := f.hooks[name]
	f.mu.Unlock()
	if h != nil {
		h()
	}
}

func (f *fakeNix) isValid(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.valid[p]
}

func (f *fakeNix) setValid(p string, v bool) {
	f.mu.Lock()
	f.valid[p] = v
	f.mu.Unlock()
}

func (f *fakeNix) Client(context.Context) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.client, "2.35.6", nil
}

func (f *fakeNix) attest() (string, error) {
	f.hook("attest")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inv, f.attestErr
}

func (f *fakeNix) Closure(context.Context, string) ([]byte, error) {
	f.hook("plan")
	return closure(), nil
}

func (f *fakeNix) CheckValidity(_ context.Context, p string) (bool, error) {
	if !nixexec.ValidStorePath(p) {
		return false, nixexec.ErrArgument
	}
	return f.isValid(p), nil
}

func (f *fakeNix) QueryOutputs(context.Context, string) ([]string, error) {
	return nil, errors.New("no fixed outputs")
}

func (f *fakeNix) DryRun(context.Context, string) (nixexec.DryRunResult, error) {
	f.hook("dryrun")
	f.mu.Lock()
	f.dryRuns++
	if f.dry != nil {
		defer f.mu.Unlock()
		return *f.dry, nil
	}
	var b []string
	if !f.valid[topOut] {
		b = append(b, topDrv)
		if !f.valid[depOut] {
			b = append(b, depDrv)
		}
	}
	f.mu.Unlock()
	switch len(b) {
	case 0:
		return nixexec.DryRunResult{}, nil
	case 1:
		return nixexec.DryRunResult{Output: []byte("this derivation will be built:\n  " + b[0] + "\n")}, nil
	}
	return nixexec.DryRunResult{Output: []byte(fmt.Sprintf("these %d derivations will be built:\n  %s\n", len(b), strings.Join(b, "\n  ")))}, nil
}

func (f *fakeNix) RegisterRoot(ctx context.Context, link, path string) (nixexec.Result, error) {
	f.hook("register")
	f.mu.Lock()
	f.registers++
	fail := f.regFail || !f.valid[path]
	aware := f.ctxAware
	f.mu.Unlock()
	if aware && ctx.Err() != nil {
		return nixexec.Result{}, fmt.Errorf("nix: %w", ctx.Err())
	}
	if fail {
		return nixexec.Result{Exit: 1, Stderr: []byte(k5)}, nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return nixexec.Result{}, err
	}
	_ = os.Remove(link)
	if err := os.Symlink(path, link); err != nil {
		return nixexec.Result{}, err
	}
	entry := filepath.Join(f.auto, hostroots.AutoEntryName(link))
	_ = os.Remove(entry)
	if err := os.Symlink(link, entry); err != nil {
		return nixexec.Result{}, err
	}
	return nixexec.Result{Stderr: []byte(k5)}, nil
}

func (f *fakeNix) QueryRoots(_ context.Context, path string) ([]nixexec.RootLine, error) {
	ents, err := os.ReadDir(f.auto)
	if err != nil {
		return nil, err
	}
	var out []nixexec.RootLine
	for _, e := range ents {
		link, err := os.Readlink(filepath.Join(f.auto, e.Name()))
		if err != nil {
			continue
		}
		if t, err := os.Readlink(link); err == nil && t == path && f.isValid(path) {
			out = append(out, nixexec.RootLine{Link: link, Path: t})
		}
	}
	return out, nil
}

// fakeSource is the controller.
type fakeSource struct {
	mu    sync.Mutex
	t     Target
	ev    Evaluation
	hooks map[string]func()
}

func (s *fakeSource) hook(name string) {
	s.mu.Lock()
	h := s.hooks[name]
	s.mu.Unlock()
	if h != nil {
		h()
	}
}

func (s *fakeSource) Target() (Target, error) {
	s.hook("target")
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.t, nil
}

func (s *fakeSource) Evaluation(client string) (Evaluation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client != s.ev.NixClient {
		return Evaluation{}, errors.New("no evaluation by this client")
	}
	return s.ev, nil
}

func (s *fakeSource) FinalCheck(_ context.Context, want Target, fn func() error) error {
	s.hook("final")
	s.mu.Lock()
	defer s.mu.Unlock()
	if want != s.t {
		return refuse(hostbuild.RefusedStale, "the target moved")
	}
	s.mu.Unlock()
	defer s.mu.Lock()
	return fn()
}

func (s *fakeSource) move() {
	s.mu.Lock()
	s.t.Generation++
	s.t.Commit = commit2
	s.mu.Unlock()
}

// fakeExec stands in for realization and resolution.
type fakeExec struct {
	mu        sync.Mutex
	nix       *fakeNix
	roots     *hostroots.Manager
	realized  int
	plan      *hostbuild.BuildPlan
	state     string // terminal state of Realize
	err       error
	establish bool
	onRealize func() // called on entry (tests: a shutdown at this point)
	// afterGate, if set, runs after GATE and GATE_RELEASED with the
	// operation's context (tests: a shutdown after the start gate); an
	// error ends the realization there (the client killed, nothing
	// classified yet), nil lets it classify as state.
	afterGate func(ctx context.Context) error
	// beforeRelease, if set, runs where hostexec releases a finished
	// build's roots: after TERMINAL and STATE, before Release (tests: a
	// pause, or a crash with runtime.Goexit).
	beforeRelease func(j *buildjournal.Journal)
	// onResolve, if set, runs on entry to Resolve with the operation's
	// context (tests: an observation in progress). true: the attempt was
	// interrupted, recorded as hostexec records it (RESOLVE_INTERRUPTED).
	onResolve func(ctx context.Context) bool
}

func (x *fakeExec) Realize(ctx context.Context, j *buildjournal.Journal, plan *hostbuild.BuildPlan) (hostbuild.Classification, error) {
	x.mu.Lock()
	x.realized++
	x.plan = plan
	state, err, hook, afterGate := x.state, x.err, x.onRealize, x.afterGate
	x.mu.Unlock()
	if hook != nil {
		hook()
	}
	// As hostexec's preconditions: FINAL_CHECK and BUILDING, the plan's
	// client and attested daemon.
	v := replay(j)
	if !v.finalCheck || v.state != hostbuild.StateBuilding || v.noopFinal {
		return hostbuild.Classification{}, fmt.Errorf("%w: no FINAL_CHECK/BUILDING", hostexec.ErrPrecondition)
	}
	if x.nix != nil {
		bin, _, _ := x.nix.Client(ctx)
		inv, _ := x.nix.attest()
		switch {
		case bin != plan.Identity.Nix.ClientBinary:
			return hostbuild.Classification{}, fmt.Errorf("%w: %w", hostexec.ErrPrecondition, &hostbuild.RefusalError{Code: hostbuild.RefusedNixVersion})
		case inv != plan.Identity.Nix.DaemonInvocation:
			return hostbuild.Classification{}, fmt.Errorf("%w: %w", hostexec.ErrPrecondition, &hostbuild.RefusalError{Code: hostbuild.RefusedConfiguration})
		}
	}
	if err != nil {
		return hostbuild.Classification{}, err
	}
	for _, r := range []struct {
		t string
		p map[string]any
	}{
		{"GATE", map[string]any{"pid": 1, "startTicks": 1, "bootId": "b", "invocation": inv1}},
		{"GATE_RELEASED", map[string]any{}},
		{"CLIENT_EXIT", map[string]any{"status": 0}},
		{"TERMINAL", map[string]any{"state": state, "outcome": "test"}},
		{"STATE", map[string]any{"from": hostbuild.StateBuilding, "to": state}},
	} {
		if _, err := j.Append(r.t, "realization", 0, r.p); err != nil {
			return hostbuild.Classification{}, err
		}
		if r.t == "GATE_RELEASED" && afterGate != nil {
			if err := afterGate(ctx); err != nil {
				return hostbuild.Classification{}, err
			}
		}
	}
	if state != hostbuild.StateUncertain {
		if x.beforeRelease != nil {
			x.beforeRelease(j)
		}
		if _, err := x.roots.Release(j, hostroots.KindInput); err != nil {
			return hostbuild.Classification{}, err
		}
	}
	return hostbuild.Classification{State: state}, nil
}

func (x *fakeExec) Recover(*buildjournal.Journal) (hostexec.RecoverResult, error) {
	return hostexec.RecoverResult{Decision: hostexec.DecisionNone}, nil
}

func (x *fakeExec) Resolve(ctx context.Context, j *buildjournal.Journal, _ *hostbuild.BuildPlan, uid int64) (hostexec.Resolution, error) {
	if x.onResolve != nil && x.onResolve(ctx) {
		_, _ = j.Append("RESOLVE_INTERRUPTED", "resolve", 1, map[string]any{"uid": uid, "reason": hostexec.InterruptedShutdown, "stage": "window", "observed": 1})
		return hostexec.Resolution{}, &hostexec.ResolveError{Code: hostexec.ResolveInterrupted, Conditions: []string{"interrupted"}}
	}
	v := replay(j)
	if v.terminalState != hostbuild.StateUncertain {
		return hostexec.Resolution{}, &hostexec.ResolveError{Code: hostexec.ResolveNotUncertain, Conditions: []string{"not UNCERTAIN"}}
	}
	if !x.establish {
		_, _ = j.Append("RESOLVE_REFUSED", "resolve", 0, map[string]any{"uid": uid, "observations": []string{"T2: busy"}})
		return hostexec.Resolution{}, &hostexec.ResolveError{Code: hostexec.ResolveNotEstablished, Conditions: []string{"T2: busy"}}
	}
	if _, err := j.Append("RESOLUTION", "resolve", 0, map[string]any{"uid": uid, "conclusion": "c", "sha256": "x"}); err != nil {
		return hostexec.Resolution{}, err
	}
	if x.beforeRelease != nil {
		x.beforeRelease(j)
	}
	rr, err := x.roots.Release(j, hostroots.KindInput, hostroots.KindBuild)
	return hostexec.Resolution{Resolved: true, RootsReleased: rr.Complete}, err
}

type env struct {
	t     *testing.T
	m     *Manager
	nix   *fakeNix
	src   *fakeSource
	exec  *fakeExec
	roots *hostroots.Manager
	state string
	// faults: append fault injection (noop_n1_test.go), nil until used.
	faults *faults
	// owner: the test process's ownership of state (owner.go).
	owner *Owner
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	state, auto := filepath.Join(root, "state"), filepath.Join(root, "auto")
	for _, d := range []string{state, auto} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	nix := &fakeNix{
		auto: auto, client: client1, inv: inv1, hooks: map[string]func(){},
		valid: map[string]bool{topDrv: true, depDrv: true, depOut: true},
	}
	src := &fakeSource{
		hooks: map[string]func(){},
		t:     Target{Epoch: strings.Repeat("e", 32), Generation: 1, Commit: commit1, Repository: "https://git.example/h.git", Branch: "main", Node: "hv-01"},
		ev: Evaluation{
			Commit: commit1, Tree: strings.Repeat("2", 40), FlakeLock: strings.Repeat("3", 40), Node: "hv-01",
			EvaluationTarget: hostbuild.SystemTarget("hv-01"), DrvPath: topDrv, OutPath: topOut, NixClient: client1,
		},
	}
	roots := &hostroots.Manager{StateDir: state, AutoDir: auto, UID: os.Getuid(), AutoUID: os.Getuid(), Nix: nix, Attest: nix.attest}
	x := &fakeExec{roots: roots, nix: nix, state: hostbuild.StateSucceeded}
	e := &env{t: t, nix: nix, src: src, exec: x, roots: roots, state: state}
	// The test process owns e's state for the test (a controller process's
	// ownership, owner.go); every Manager of e uses it.
	owner, err := AcquireOwner(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	e.owner = owner
	e.m = e.manager()
	if err := e.m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	return e
}

// manager is a new Manager over e's state, as after a controller restart:
// the previous Manager is retired (unusable). The ownership stays the
// test process's (owner.go: held for the process's life; a real restart
// is a new process with a new Owner).
func (e *env) manager() *Manager {
	if e.m != nil {
		e.m.retire()
	}
	return e.manager0()
}

// manager0 is a new Manager over e's state with e's Owner.
func (e *env) manager0() *Manager {
	return &Manager{
		Owner: e.owner,
		Dir:   e.state, Source: e.src, Roots: e.roots, Exec: e.exec, Nix: e.nix, Attest: e.nix.attest,
		Node: "hv-01", Repository: "https://git.example/h.git",
		Planner: &hostplan.Planner{Nix: e.nix, Attestation: e.nix.attest},
		BootID:  "boot-1", Invocation: strings.Repeat("11", 16), StrataVersion: "test",
	}
}

// build creates a build and waits for its workflow.
func (e *env) build() (*buildjournal.Journal, Record) {
	e.t.Helper()
	s, err := e.m.Create(e.t.Context(), 1000, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if s.State != hostbuild.StatePending {
		e.t.Fatalf("accepted as %s", s.State)
	}
	e.m.Wait()
	j, _ := e.m.journal(s.ID)
	r, err := e.m.Show(s.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return j, r
}

func types(j *buildjournal.Journal) []string {
	var out []string
	for _, r := range j.Records() {
		out = append(out, r.Type)
	}
	return out
}

func count(ts []string, typ string) int {
	n := 0
	for _, t := range ts {
		if t == typ {
			n++
		}
	}
	return n
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestBuildSequence(t *testing.T) {
	e := newEnv(t)
	j, r := e.build()
	ts := types(j)
	want := []string{"ADMITTED", "STATE", "STATE", "PLAN", "ROOT_INTENT", "ROOT_CREATED", "ROOT_INTENT", "ROOT_CREATED", "DRYRUN", "FINAL_CHECK", "STATE", "GATE"}
	if !slices.Equal(ts[:len(want)], want) {
		t.Fatalf("order %v", ts)
	}
	if e.exec.realized != 1 || r.State != hostbuild.StateSucceeded || r.NoOp || !r.FinalCheck {
		t.Fatalf("realized %d %+v", e.exec.realized, r.Summary)
	}
	if r.Plan == nil || r.Plan.BuildSet != 1 || r.DryRun == nil || !r.DryRun.EqualsB {
		t.Fatalf("%+v %+v", r.Plan, r.DryRun)
	}
	reg, _ := j.Registration()
	if id := reg.Identity; id == nil || id.TargetEpoch != e.src.t.Epoch || id.TargetGeneration != 1 || id.EvaluationClient != client1 ||
		*reg.RequesterUID != 1000 || reg.ControllerInvocation == "" {
		t.Fatalf("registration %+v", reg)
	}
	if !e.m.recordCurrent(j) {
		t.Error("record.json not current")
	}
	// Each registration was checked against the attestation before and after.
	if e.nix.registers != 2 {
		t.Errorf("registrations %d", e.nix.registers)
	}
}

func TestNoop(t *testing.T) {
	e := newEnv(t)
	e.nix.setValid(topOut, true)
	j, r := e.build()
	ts := types(j)
	if e.exec.realized != 0 {
		t.Fatal("realization invoked for an empty build set")
	}
	for _, typ := range []string{"GATE", "GATE_RELEASED", "CLIENT_EXIT", "EVIDENCE", "MONITOR"} {
		if slices.Contains(ts, typ) {
			t.Fatalf("%s in a no-op: %v", typ, ts)
		}
	}
	if r.State != hostbuild.StateSucceeded || r.Outcome != hostbuild.OutcomeAlreadyPresent || !r.NoOp || r.Evidence == nil || r.Evidence.Kind != "noop" {
		t.Fatalf("%+v", r)
	}
	// FINAL_CHECK noop, then the output root by registration, then NOOP,
	// then the terminal records.
	i := slices.Index(ts, "FINAL_CHECK")
	if !slices.Equal(ts[i:i+6], []string{"FINAL_CHECK", "ROOT_INTENT", "ROOT_CREATED", "NOOP", "STATE", "TERMINAL"}) {
		t.Fatalf("order %v", ts[i:])
	}
	for _, rec := range j.Records() {
		if rec.Type == "ROOT_INTENT" && rec.Str("kind") == hostroots.KindBuild {
			t.Fatal("a build-root intent in a no-op")
		}
	}
	link := e.roots.BuildLink(r.ID)
	if tg, _ := os.Readlink(link); tg != topOut {
		t.Fatalf("output root %q", tg)
	}
	for _, rr := range r.RootReports {
		switch rr.Kind {
		case hostroots.KindInput:
			if rr.State != "released" {
				t.Errorf("input root %+v", rr)
			}
		case hostroots.KindOutput:
			if rr.State != "created" || rr.Link != link {
				t.Errorf("output root %+v", rr)
			}
		}
	}
	for _, f := range []string{"monitor.log", "evidence"} {
		if exists(filepath.Join(j.Dir(), f)) {
			t.Errorf("%s exists", f)
		}
	}
	if !strings.Contains(r.Note, "nothing was built") {
		t.Error(r.Note)
	}
	// A repeated identical request: another no-op build, the same output.
	_, r2 := e.build()
	if r2.ID == r.ID || r2.Outcome != hostbuild.OutcomeAlreadyPresent || e.exec.realized != 0 {
		t.Fatalf("%+v", r2)
	}
}

func failedWith(t *testing.T, r Record, code string) {
	t.Helper()
	if r.State != hostbuild.StateFailed || r.Refusal == nil || r.Refusal.Code != code {
		t.Fatalf("want FAILED %s, got %s %s %+v", code, r.State, r.Outcome, r.Refusal)
	}
	for _, rr := range r.RootReports {
		if rr.State == "created" {
			t.Errorf("root not released after the refusal: %+v", rr)
		}
	}
}

func TestNoopRefusals(t *testing.T) {
	t.Run("output becomes invalid before its root: refused, never already-present", func(t *testing.T) {
		e := newEnv(t)
		e.nix.setValid(topOut, true)
		e.src.hooks["final"] = func() { e.nix.setValid(topOut, false) }
		j, r := e.build()
		failedWith(t, r, hostbuild.RefusedInputUnprotected)
		if slices.Contains(types(j), "NOOP") || e.exec.realized != 0 {
			t.Fatal(types(j))
		}
	})
	t.Run("daemon restarts during the output root's registration: refused-configuration, intent unresolved", func(t *testing.T) {
		e := newEnv(t)
		e.nix.setValid(topOut, true)
		e.src.hooks["final"] = func() {
			e.nix.hooks["register"] = func() { e.nix.mu.Lock(); e.nix.inv = inv2; e.nix.mu.Unlock() }
		}
		j, r := e.build()
		failedWith(t, r, hostbuild.RefusedConfiguration)
		if slices.Contains(types(j), "NOOP") {
			t.Fatal(types(j))
		}
		var unresolved int
		for _, rr := range r.RootReports {
			if rr.Kind == hostroots.KindOutput && rr.State == "unresolved" {
				unresolved++
			}
		}
		if unresolved != 1 {
			t.Fatalf("%+v", r.RootReports)
		}
	})
	t.Run("target moves during no-op verification (before the final check)", func(t *testing.T) {
		e := newEnv(t)
		e.nix.setValid(topOut, true)
		e.src.hooks["final"] = e.src.move
		j, r := e.build()
		failedWith(t, r, hostbuild.RefusedStale)
		if slices.Contains(types(j), "FINAL_CHECK") {
			t.Fatal(types(j))
		}
	})
}

func TestFreshnessAtEveryBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, point string
		code        string
		inv         bool // change the daemon instead of the target
		client      bool // change the Nix client
	}{
		{"target moves before validation", "src:target", hostbuild.RefusedStale, false, false},
		{"target moves during planning", "nix:plan", hostbuild.RefusedStale, false, false},
		{"target moves during protect", "nix:register", hostbuild.RefusedStale, false, false},
		{"target moves before the dry-run", "nix:dryrun", hostbuild.RefusedStale, false, false},
		{"target moves immediately before the final check", "src:final", hostbuild.RefusedStale, false, false},
		{"daemon restarts during planning", "nix:plan", hostbuild.RefusedConfiguration, true, false},
		{"daemon restarts during registration", "nix:register", hostbuild.RefusedConfiguration, true, false},
		{"daemon restarts before the dry-run", "nix:dryrun", hostbuild.RefusedConfiguration, true, false},
		{"daemon restarts before the final check", "src:final", hostbuild.RefusedConfiguration, true, false},
		{"Nix client changes during protect", "nix:register", hostbuild.RefusedNixVersion, false, true},
		{"Nix client changes before the final check", "src:final", hostbuild.RefusedNixVersion, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			once := sync.Once{}
			change := func() {
				once.Do(func() {
					switch {
					case tc.inv:
						e.nix.mu.Lock()
						e.nix.inv = inv2
						e.nix.mu.Unlock()
					case tc.client:
						e.nix.mu.Lock()
						e.nix.client = client2
						e.nix.mu.Unlock()
					default:
						e.src.move()
					}
				})
			}
			skip := 0
			if tc.point == "src:target" {
				skip = 1 // the admission's own read
			}
			hook := func() {
				if skip > 0 {
					skip--
					return
				}
				change()
			}
			if p, ok := strings.CutPrefix(tc.point, "src:"); ok {
				e.src.hooks[p] = hook
			} else {
				e.nix.hooks[strings.TrimPrefix(tc.point, "nix:")] = hook
			}
			j, r := e.build()
			ts := types(j)
			// A change after the final check's Nix pre-check (no Nix runs
			// under targetMu) is caught by realization's preconditions:
			// FINAL_CHECK may exist, the client never started.
			if r.State != hostbuild.StateFailed || slices.Contains(ts, "GATE") || (tc.point != "src:final" && slices.Contains(ts, "FINAL_CHECK")) {
				t.Fatalf("%s %s realized %d %v", r.State, r.Outcome, e.exec.realized, ts)
			}
			if r.Refusal == nil || r.Refusal.Code != tc.code {
				t.Fatalf("refusal %+v, want %s", r.Refusal, tc.code)
			}
			for _, rr := range r.RootReports {
				if rr.State == "created" {
					t.Errorf("root kept: %+v", rr)
				}
			}
			// A refusal never blocks admission.
			if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Errorf("admission %+v", a)
			}
		})
	}
}

func TestPlanningRefusals(t *testing.T) {
	t.Run("dry-run output is not B", func(t *testing.T) {
		e := newEnv(t)
		e.nix.dry = &nixexec.DryRunResult{Output: []byte("these 2 derivations will be built:\n  " + topDrv + "\n  " + depDrv + "\n")}
		_, r := e.build()
		failedWith(t, r, hostbuild.RefusedPlanMismatch)
	})
	t.Run("malformed dry-run output", func(t *testing.T) {
		e := newEnv(t)
		e.nix.dry = &nixexec.DryRunResult{Output: []byte("this derivation will be built:\n")}
		_, r := e.build()
		failedWith(t, r, hostbuild.RefusedPlanMismatch)
	})
	t.Run("empty dry-run while B is not empty", func(t *testing.T) {
		e := newEnv(t)
		e.nix.dry = &nixexec.DryRunResult{}
		_, r := e.build()
		failedWith(t, r, hostbuild.RefusedPlanMismatch)
	})
	t.Run("non-zero dry-run exit", func(t *testing.T) {
		e := newEnv(t)
		e.nix.dry = &nixexec.DryRunResult{Exit: 1}
		_, r := e.build()
		failedWith(t, r, hostbuild.RefusedPlanMismatch)
	})
	t.Run("root registration fails", func(t *testing.T) {
		e := newEnv(t)
		e.nix.regFail = true
		_, r := e.build()
		failedWith(t, r, hostbuild.RefusedInputUnprotected)
	})
	t.Run("an input root is lost before the final check", func(t *testing.T) {
		e := newEnv(t)
		e.src.hooks["final"] = func() {} // set below
		e.nix.hooks["dryrun"] = func() {
			ents, _ := os.ReadDir(e.nix.auto)
			for _, en := range ents {
				_ = os.Remove(filepath.Join(e.nix.auto, en.Name()))
			}
		}
		_, r := e.build()
		failedWith(t, r, hostbuild.RefusedInputUnprotected)
	})
	t.Run("a present input disappears before it is rooted: re-plan", func(t *testing.T) {
		e := newEnv(t)
		once := sync.Once{}
		e.nix.hooks["register"] = func() { once.Do(func() { e.nix.setValid(depOut, false) }) }
		j, r := e.build()
		if count(types(j), "PLAN") < 2 {
			t.Fatalf("no re-plan: %v", types(j))
		}
		// dep's output is gone: dep joins B, and the re-plan protects the
		// new frontier; the build then proceeds.
		if r.Plan.BuildSet != 2 || r.State != hostbuild.StateSucceeded {
			t.Fatalf("%+v %s", r.Plan, r.State)
		}
	})
	t.Run("the frontier keeps changing: refused after 3 re-plans", func(t *testing.T) {
		e := newEnv(t)
		n := 0
		e.nix.hooks["plan"] = func() {
			n++
			e.nix.setValid(depOut, n%2 == 0)
		}
		j, r := e.build()
		failedWith(t, r, hostbuild.RefusedInputUnprotected)
		if count(types(j), "PLAN") > 4 {
			t.Errorf("plans %d", count(types(j), "PLAN"))
		}
	})
	t.Run("no evaluation by the verified client: refused-target-state at admission", func(t *testing.T) {
		e := newEnv(t)
		e.nix.client = client2
		var r *Refusal
		if _, err := e.m.Create(context.Background(), 1000, nil); !errors.As(err, &r) || r.Code != hostbuild.RefusedTargetState {
			t.Fatal(err)
		}
	})
	t.Run("expect differs: stale at admission", func(t *testing.T) {
		e := newEnv(t)
		var r *Refusal
		if _, err := e.m.Create(context.Background(), 1000, &Expect{Commit: commit2}); !errors.As(err, &r) || r.Code != hostbuild.RefusedStale {
			t.Fatal(err)
		}
		if ents, _ := os.ReadDir(filepath.Join(e.state, "builds")); len(ents) != 0 {
			t.Fatal("a refused request created a build")
		}
	})
}

// TestRealizePrecondition: realization refusing after BUILDING (nothing
// started) ends the build FAILED with its roots released.
func TestRealizePrecondition(t *testing.T) {
	e := newEnv(t)
	e.exec.err = fmt.Errorf("%w: attested daemon changed", hostexec.ErrPrecondition)
	_, r := e.build()
	if r.State != hostbuild.StateFailed || r.Realization != "not-started" {
		t.Fatalf("%+v", r)
	}

	// N55: a shutdown that makes a precondition fail (the client check with
	// a cancelled context) is not a refusal: nothing is written, and startup
	// recovery ends the build FAILED interrupted-before-build.
	e = newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	e.m = e.manager() // Recover runs once per Manager (R-S slice 1): a fresh one with ctx as the controller's context
	if err := e.m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	e.exec.onRealize = cancel
	e.exec.err = fmt.Errorf("%w: %w", hostexec.ErrPrecondition, &hostbuild.RefusalError{Code: hostbuild.RefusedNixVersion})
	j, r := e.build()
	if ts := types(j); slices.Contains(ts, "TERMINAL") || r.State != hostbuild.StateBuilding {
		t.Fatalf("shutdown recorded as a refusal: %s %v", r.State, ts)
	}
	e.exec.onRealize, e.exec.err = nil, nil
	e.m = e.manager()
	if err := e.m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	r, _ = e.m.Show(r.ID)
	if r.State != hostbuild.StateFailed || r.Outcome != "interrupted-before-build" {
		t.Fatalf("after restart: %+v", r)
	}
}

func TestAdmission(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	// Busy while a build is in progress (blocked in its planning).
	release := make(chan struct{})
	entered := make(chan struct{})
	once := sync.Once{}
	e.nix.hooks["plan"] = func() { once.Do(func() { close(entered); <-release }) }
	s, err := e.m.Create(ctx, 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	var r *Refusal
	if _, err := e.m.Create(ctx, 1000, nil); !errors.As(err, &r) || r.Code != hostbuild.RefusalBusy || r.BlockingBuild != s.ID {
		t.Fatal(err)
	}
	close(release)
	e.m.Wait()
	// An UNCERTAIN build blocks until its resolution has released its roots.
	e.exec.state = hostbuild.StateUncertain
	_, u := e.build()
	if u.State != hostbuild.StateUncertain || !strings.Contains(u.Note, "nothing was retried or removed") {
		t.Fatalf("%+v", u)
	}
	if _, err := e.m.Create(ctx, 1000, nil); !errors.As(err, &r) || r.Code != hostbuild.RefusalOrphanBuild || r.BlockingBuild != u.ID {
		t.Fatal(err)
	}
	// D10 is decided before the target: with no evaluation either, the
	// reply is still refused-orphan-build.
	e.nix.mu.Lock()
	e.nix.client = client2
	e.nix.mu.Unlock()
	if _, err := e.m.Create(ctx, 1000, nil); !errors.As(err, &r) || r.Code != hostbuild.RefusalOrphanBuild {
		t.Fatal(err)
	}
	e.nix.mu.Lock()
	e.nix.client = client1
	e.nix.mu.Unlock()
	// A refused resolution changes nothing.
	if _, err := e.m.Resolve(ctx, u.ID, 1000); !errors.As(err, &r) || r.Code != CodeEstablished {
		t.Fatal(err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionBlocked {
		t.Fatalf("%+v", a)
	}
	// A restart doesn't reopen it.
	e.m = e.manager()
	if err := e.m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionBlocked {
		t.Fatalf("after restart %+v", a)
	}
	// Resolving a non-UNCERTAIN build.
	if _, err := e.m.Resolve(ctx, s.ID, 1000); !errors.As(err, &r) || r.Code != CodeNotUncertain {
		t.Fatal(err)
	}
	e.exec.establish = true
	if res, err := e.m.Resolve(ctx, u.ID, 1000); err != nil || !res.Resolved {
		t.Fatalf("%+v %v", res, err)
	}
	if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
		t.Fatalf("after resolution %+v", a)
	}
	if rec, _ := e.m.Show(u.ID); rec.State != hostbuild.StateUncertain || !rec.Resolved {
		t.Fatalf("resolved record %+v", rec.Summary)
	}
	// Resolve and recover-root are serialized.
	e.m.opMu.Lock()
	if _, err := e.m.Resolve(ctx, u.ID, 1000); !errors.As(err, &r) || r.Code != CodeBusy {
		t.Fatal(err)
	}
	e.m.opMu.Unlock()
	// Unknown and invalid IDs.
	if _, err := e.m.Resolve(ctx, "hb-20990101T000000Z-000000", 1000); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := e.m.Show("../x"); !errors.As(err, &r) || r.Code != "invalid" {
		t.Fatal(err)
	}
}

func TestJournalCorruptBlocks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	j, _ := e.build()
	data, _ := os.ReadFile(filepath.Join(j.Dir(), "journal"))
	lines := strings.SplitAfter(string(data), "\n")
	lines[1] = strings.Replace(lines[1], "STATE", "STATX", 1)
	_ = os.WriteFile(filepath.Join(j.Dir(), "journal"), []byte(strings.Join(lines, "")), 0o600) //nolint:gosec // test file in a temporary directory
	e.m = e.manager()
	if err := e.m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var r *Refusal
	if _, err := e.m.Create(ctx, 1000, nil); !errors.As(err, &r) || r.Code != hostbuild.RefusalOrphanBuild {
		t.Fatal(err)
	}
	id := filepath.Base(j.Dir())
	if _, err := e.m.Resolve(ctx, id, 1000); err == nil {
		t.Fatal("corrupt journal resolved")
	}
	if _, err := e.m.RecoverRoot(ctx, id, 1000); !errors.As(err, &r) || r.Code != CodeNotEligible {
		t.Fatal(err)
	}
	if rec, _ := e.m.Show(id); rec.JournalError == "" || rec.State != hostbuild.StateUncertain {
		t.Fatalf("%+v", rec.Summary)
	}
}

// crashAt stops the build's goroutine at a hook (a controller crash: no
// further record is written), then restarts the manager and recovers.
func (e *env) crashAt(set func(stop func())) (*buildjournal.Journal, Record) {
	e.t.Helper()
	set(func() { runtime.Goexit() })
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.m.Wait()
	e.nix.hooks = map[string]func(){}
	e.src.hooks = map[string]func(){}
	e.m = e.manager()
	if err := e.m.Recover(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	j, _ := e.m.journal(s.ID)
	r, _ := e.m.Show(s.ID)
	return j, r
}

func TestCrashRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		noop  bool
		set   func(e *env, stop func())
		state string
		check func(t *testing.T, e *env, j *buildjournal.Journal, r Record)
	}{
		{"during planning", false, func(e *env, stop func()) { e.nix.hooks["plan"] = stop }, hostbuild.StateFailed, nil},
		{
			"during root registration", false, func(e *env, stop func()) { e.nix.hooks["register"] = stop }, hostbuild.StateFailed,
			func(t *testing.T, _ *env, _ *buildjournal.Journal, r Record) {
				// The intent was settled by §11.5.1 (link absent → not created).
				for _, rr := range r.RootReports {
					if rr.State == "unresolved" || rr.State == "created" {
						t.Errorf("%+v", rr)
					}
				}
			},
		},
		{
			"after the dry-run, before the final check", false, func(e *env, stop func()) { e.src.hooks["final"] = stop }, hostbuild.StateFailed,
			func(t *testing.T, _ *env, j *buildjournal.Journal, _ Record) {
				if !slices.Contains(types(j), "DRYRUN") || slices.Contains(types(j), "FINAL_CHECK") {
					t.Error(types(j))
				}
			},
		},
		{"no-op: after the final check, before NOOP", true, func(e *env, stop func()) {
			e.src.hooks["final"] = func() { e.nix.hooks["register"] = stop }
		}, hostbuild.StateFailed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.noop {
				e.nix.setValid(topOut, true)
			}
			j, r := e.crashAt(func(stop func()) { tc.set(e, stop) })
			if r.State != tc.state || r.Outcome != hostroots.OutcomeInterruptedBeforeBuild || e.exec.realized != 0 {
				t.Fatalf("%s %s realized %d %v", r.State, r.Outcome, e.exec.realized, types(j))
			}
			for _, rr := range r.RootReports {
				if rr.State == "created" {
					t.Errorf("root kept: %+v", rr)
				}
			}
			if tc.check != nil {
				tc.check(t, e, j, r)
			}
			// Idempotent: a second restart changes nothing.
			n := len(j.Records())
			e.m = e.manager()
			_ = e.m.Recover(context.Background())
			j2, _ := e.m.journal(r.ID)
			if len(j2.Records()) != n {
				t.Errorf("second recovery appended: %v", types(j2)[n:])
			}
			if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Errorf("admission %+v", a)
			}
		})
	}
}

// TestCrashAtCommitPoints: a crash after FINAL_CHECK/BUILDING with no
// GATE ends FAILED interrupted-before-build (never re-run); a crash after
// the NOOP commit point is completed from the committed evidence
// (SUCCEEDED already-present), unless that evidence is damaged.
func TestCrashAtCommitPoints(t *testing.T) {
	for _, tc := range []struct {
		name, point         string
		noop, damage, forge bool
		want                string
	}{
		{"after the final check, before realization", "after-final-check", false, false, false, hostbuild.StateFailed + " " + hostroots.OutcomeInterruptedBeforeBuild},
		{"no-op: after the final check, before its root", "after-final-check", true, false, false, hostbuild.StateFailed + " " + hostroots.OutcomeInterruptedBeforeBuild},
		{"no-op: after NOOP, before TERMINAL", "after-noop", true, false, false, hostbuild.StateSucceeded + " " + hostbuild.OutcomeAlreadyPresent},
		{"no-op: after NOOP, evidence damaged", "after-noop", true, true, false, hostbuild.StateFailed + " " + hostroots.OutcomeInterruptedBeforeBuild},
		// A NOOP consistent with its own evidence, but of another plan than
		// the final-checked one: never completed.
		{"no-op: NOOP of another plan", "after-noop", true, false, true, hostbuild.StateFailed + " " + hostroots.OutcomeInterruptedBeforeBuild},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.noop {
				e.nix.setValid(topOut, true)
			}
			e.m.hook = func(p string) {
				if p == tc.point {
					runtime.Goexit()
				}
			}
			s, err := e.m.Create(context.Background(), 1000, nil)
			if err != nil {
				t.Fatal(err)
			}
			e.m.Wait()
			j0, _ := e.m.journal(s.ID)
			if tc.damage {
				_ = os.WriteFile(filepath.Join(j0.Dir(), "noop", "1.json"), []byte("{}"), 0o600)
			}
			if tc.forge {
				data, _ := os.ReadFile(filepath.Join(j0.Dir(), "noop", "1.json"))
				var ev NoopEvidence
				if err := json.Unmarshal(data, &ev); err != nil {
					t.Fatal(err)
				}
				ev.PlanID = "sha256:" + strings.Repeat("0", 64)
				data, _ = json.Marshal(ev)
				if err := writeImmutable(j0.Dir(), "noop", 2, data); err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(data)
				if _, err := j0.Append("NOOP", "noop", 0, map[string]any{
					"n": 2, "sha256": hex.EncodeToString(sum[:]), "planId": ev.PlanID, "outPath": ev.OutPath,
				}); err != nil {
					t.Fatal(err)
				}
			}
			e.m = e.manager()
			if err := e.m.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			j, _ := e.m.journal(s.ID)
			r, _ := e.m.Show(s.ID)
			if got := r.State + " " + r.Outcome; got != tc.want || e.exec.realized != 0 || slices.Contains(types(j), "GATE") {
				t.Fatalf("%s, want %s; realized %d %v", got, tc.want, e.exec.realized, types(j))
			}
			if !slices.Contains(types(j), "FINAL_CHECK") {
				t.Fatal(types(j))
			}
			for _, rr := range r.RootReports {
				if rr.Kind == hostroots.KindInput && rr.State == "created" {
					t.Errorf("input root kept: %+v", rr)
				}
				if rr.Kind == hostroots.KindOutput && (rr.State == "created") != (r.State == hostbuild.StateSucceeded) {
					t.Errorf("output root %+v for %s", rr, r.State)
				}
			}
			n := len(j.Records())
			e.m = e.manager()
			_ = e.m.Recover(context.Background())
			if j2, _ := e.m.journal(s.ID); len(j2.Records()) != n {
				t.Errorf("not idempotent: %v", types(j2)[n:])
			}
		})
	}
}
