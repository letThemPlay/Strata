package hostexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

const (
	sdir   = "/nix/store/"
	buildX = "hb-20261130T120000Z-abcdef"
	client = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix"
)

var (
	topDrv = sdir + strings.Repeat("a", 32) + "-nixos-system-hv-01.drv"
	topOut = sdir + strings.Repeat("a", 31) + "z-nixos-system-hv-01"
	depDrv = sdir + strings.Repeat("b", 32) + "-dep.drv"
	depOut = sdir + strings.Repeat("b", 31) + "z-dep"
	inv1   = strings.Repeat("ab", 16)
	inv2   = strings.Repeat("cd", 16)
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

type storeView map[string]bool

func (s storeView) Valid(p string) (bool, error)           { return s[p], nil }
func (s storeView) FixedOutputPath(string) (string, error) { return "", errors.New("none") }

func testPlan(t *testing.T) *hostbuild.BuildPlan {
	t.Helper()
	p, err := hostbuild.Plan(hostbuild.PlanIdentity{
		Target: hostbuild.TargetIdentity{
			Repository: "https://git.example/h.git", Branch: "main", Commit: strings.Repeat("1", 40),
			Tree: strings.Repeat("2", 40), FlakeLock: strings.Repeat("3", 40), Node: "hv-01",
			EvaluationTarget: hostbuild.SystemTarget("hv-01"), TargetEpoch: "e1", TargetGeneration: 1,
			DrvPath: topDrv, OutPath: topOut, EvaluationClient: client,
		},
		Nix: hostbuild.NixContext{ClientVersion: "2.35.6", ClientBinary: client, DaemonInvocation: inv1},
	}, closure(), storeView{depOut: true})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeRoots stands in for hostroots.Manager (its real behavior is tested
// in hostroots).
type fakeRoots struct {
	verified bool
	released [][]string
	// atRelease is the journal's record types when Release was called.
	atRelease [][]string
	noVerify  map[string]bool
}

func (r *fakeRoots) InputLink(id, p string) string {
	return "/state/gcroots/inputs/" + id + "/" + strings.TrimPrefix(p, sdir)
}

func (r *fakeRoots) Verify(_ context.Context, link, _ string) error {
	if r.noVerify[link] {
		return errors.New("not a root")
	}
	return nil
}

func (r *fakeRoots) IntendBuildRoot(j *buildjournal.Journal, path string) (string, error) {
	link := hostbuild.BuildRootLink(filepath.Base(j.Dir()))
	_, err := j.Append("ROOT_INTENT", "root", 0, map[string]any{"kind": hostroots.KindBuild, "link": link, "path": path})
	return link, err
}

func (r *fakeRoots) CompleteBuildRoot(_ context.Context, j *buildjournal.Journal, path string) (bool, error) {
	link := hostbuild.BuildRootLink(filepath.Base(j.Dir()))
	if !r.verified {
		_, err := j.Append("ROOT_FAILED", "root", 0, map[string]any{"link": link, "reason": hostroots.ReasonNotCreated})
		return false, err
	}
	_, err := j.Append("ROOT_CREATED", "root", 0, map[string]any{"link": link, "path": path, "recovered": false})
	return true, err
}

func (r *fakeRoots) Release(j *buildjournal.Journal, kinds ...string) (hostroots.ReleaseResult, error) {
	r.released = append(r.released, kinds)
	r.atRelease = append(r.atRelease, types(j))
	return hostroots.ReleaseResult{Complete: true}, nil
}

// fakeProc is a scripted build client.
type fakeProc struct {
	j        *buildjournal.Journal
	stream   io.Reader
	exit     nixexec.Exit
	mu       sync.Mutex
	released bool
	aborted  bool
	killed   int
	// atRelease is the last journal record type when Release was called.
	atRelease  string
	releaseErr error
	onRelease  func()
}

func (p *fakeProc) Identity() nixexec.ProcessIdentity {
	return nixexec.ProcessIdentity{PID: 4242, StartTicks: 12413, BootID: "boot-1"}
}
func (p *fakeProc) Stream() io.Reader { return p.stream }
func (p *fakeProc) Release() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.released {
		return errors.New("released twice")
	}
	recs := p.j.Records()
	p.atRelease = recs[len(recs)-1].Type // the first (only) release
	p.released = true
	if p.onRelease != nil {
		p.onRelease()
	}
	return p.releaseErr
}
func (p *fakeProc) Abort() { p.mu.Lock(); p.aborted = true; p.mu.Unlock() }
func (p *fakeProc) Kill() error {
	p.mu.Lock()
	p.killed++
	p.mu.Unlock()
	return nil
}

func (p *fakeProc) Wait() (nixexec.Exit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.released || p.aborted {
		c := 121 // gate aborted: Nix not run
		return nixexec.Exit{Code: &c}, nil
	}
	if p.killed > 0 && p.exit.Signal == "" {
		return nixexec.Exit{Signal: "killed", Stdout: nil}, nil
	}
	return p.exit, nil
}

type fakeNix struct {
	proc     *fakeProc
	valid    bool
	validErr error
	started  int
	client   string
	// validity, if set, answers CheckValidity (tests: a shutdown during T5).
	validity func(context.Context) (bool, error)
}

func (n *fakeNix) Client(context.Context) (string, string, error) { return n.client, "2.35.6", nil }
func (n *fakeNix) CheckValidity(ctx context.Context, _ string) (bool, error) {
	if n.validity != nil {
		return n.validity(ctx)
	}
	return n.valid, n.validErr
}

func (n *fakeNix) Start(_ context.Context, req nixexec.RealizeRequest) (Process, error) {
	n.started++
	if req.TopDrv != topDrv || req.Link != hostbuild.BuildRootLink(buildX) || req.BuildID != buildX {
		return nil, fmt.Errorf("unexpected request %+v", req)
	}
	return n.proc, nil
}

type fakeObserver struct {
	procs func(n int) []int
	calls int
	t4    bool
}

func (o *fakeObserver) DaemonProcs() ([]int, error) {
	o.calls++
	return o.procs(o.calls), nil
}

func (o *fakeObserver) T4([]hostbuild.PlannedLock) hostbuild.T4Observation {
	if o.t4 {
		return hostbuild.T4Observation{Established: true, Reason: "no planned lock held"}
	}
	return hostbuild.T4Observation{Reason: "lock held"}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time        { return c.t }
func (c *clock) sleep(d time.Duration) { c.t = c.t.Add(d) }
func (c *clock) tick() time.Time       { c.t = c.t.Add(time.Millisecond); return c.t }

func rec(s string) string { return "@nix " + s + "\n" }

// buildStream: the missing list of B, then a build start and stop of each.
func buildStream(drvs ...string) string {
	var b strings.Builder
	if len(drvs) == 1 {
		b.WriteString(rec(`{"action":"msg","level":0,"msg":"this derivation will be built:"}`))
	} else if len(drvs) > 1 {
		b.WriteString(rec(fmt.Sprintf(`{"action":"msg","level":0,"msg":"these %d derivations will be built:"}`, len(drvs))))
	}
	for _, d := range drvs {
		b.WriteString(rec(`{"action":"msg","level":0,"msg":"  ` + d + `"}`))
	}
	b.WriteString(rec(`{"action":"start","id":1,"level":0,"parent":0,"text":"","type":104}`))
	for i, d := range drvs {
		b.WriteString(rec(fmt.Sprintf(`{"action":"start","id":%d,"level":3,"parent":1,"text":"building","type":105,"fields":["%s","",1,1]}`, i+10, d)))
		b.WriteString(rec(fmt.Sprintf(`{"action":"stop","id":%d}`, i+10)))
	}
	b.WriteString(rec(`{"action":"stop","id":1}`))
	return b.String()
}

type env struct {
	t     *testing.T
	j     *buildjournal.Journal
	plan  *hostbuild.BuildPlan
	x     *Executor
	nix   *fakeNix
	roots *fakeRoots
	obs   *fakeObserver
	clk   *clock
	att   []Attested // successive attestation reads (last repeats)
	attN  int
	dom   hostbuild.Admission
}

func newEnv(t *testing.T, stream string, code int) *env {
	t.Helper()
	dir := filepath.Join(t.TempDir(), buildX)
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	j, err := buildjournal.Create(dir, buildjournal.Registration{BuildID: buildX, OutPath: topOut, NixClient: client}, clk.tick, "boot-1")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, j: j, plan: testPlan(t), clk: clk, roots: &fakeRoots{verified: true}}
	app := func(typ string, p map[string]any) {
		if _, err := j.Append(typ, "test", 0, p); err != nil {
			t.Fatal(err)
		}
	}
	app("ADMITTED", map[string]any{"uid": 0})
	app("STATE", map[string]any{"from": "PENDING", "to": "PLANNING"})
	for _, p := range e.plan.Frontier {
		l := e.roots.InputLink(buildX, p)
		app("ROOT_INTENT", map[string]any{"kind": "input", "link": l, "path": p})
		app("ROOT_CREATED", map[string]any{"link": l, "path": p, "recovered": false})
	}
	app("STATE", map[string]any{"from": "PLANNING", "to": "BUILDING"})
	app("FINAL_CHECK", map[string]any{"identity": e.plan.PlanID})
	c := code
	e.nix = &fakeNix{client: client, valid: true, proc: &fakeProc{
		j: j, stream: strings.NewReader(stream),
		exit: nixexec.Exit{Code: &c, Stdout: []byte(hostbuild.BuildRootLink(buildX) + "\n")},
	}}
	e.obs = &fakeObserver{procs: func(int) []int { return []int{100} }, t4: true}
	e.att = []Attested{{InvocationID: inv1, MainPID: 100}}
	e.dom = hostbuild.Admission{State: hostbuild.AdmissionBusy, BlockingBuild: buildX}
	e.x = &Executor{
		Nix: e.nix, Roots: e.roots, Gate: &nixexec.Gate{}, Observer: e.obs,
		Attestation: func() (Attested, error) {
			a := e.att[min(e.attN, len(e.att)-1)]
			e.attN++
			if a.InvocationID == "" {
				return a, errors.New("no attestation")
			}
			return a, nil
		},
		Domain:     func() (hostbuild.Admission, error) { return e.dom, nil },
		Invocation: strings.Repeat("11", 16), BootID: "boot-1",
		UnitInvocation: func() (string, error) { return strings.Repeat("11", 16), nil },
		Now:            clk.tick, Sleep: clk.sleep,
		Readlink: func(string) (string, error) { return topOut, nil },
	}
	return e
}

func types(j *buildjournal.Journal) []string {
	var out []string
	for _, r := range j.Records() {
		out = append(out, r.Type)
	}
	return out
}

func after(j *buildjournal.Journal, typ string) []string {
	ts := types(j)
	for i, t := range ts {
		if t == typ {
			return ts[i:]
		}
	}
	return nil
}

func TestRealizeSucceeds(t *testing.T) {
	e := newEnv(t, buildStream(topDrv), 0)
	c, err := e.x.Realize(context.Background(), e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != hostbuild.StateSucceeded || c.Outcome != hostbuild.OutcomeBuilt {
		t.Fatalf("classification %+v", c)
	}
	// Durable gate: Nix was released only after GATE was journaled.
	if e.nix.proc.atRelease != "GATE" {
		t.Errorf("released after %s, not GATE", e.nix.proc.atRelease)
	}
	want := []string{"ROOT_INTENT", "GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR", "ROOT_CREATED", "EVIDENCE", "TERMINAL", "STATE"}
	if got := after(e.j, "FINAL_CHECK")[1:]; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("records %v", got)
	}
	if len(e.roots.released) != 1 || strings.Join(e.roots.released[0], ",") != "input" {
		t.Errorf("released %v (SUCCEEDED releases input roots only)", e.roots.released)
	}
	// The committed snapshot classifies the same way (recovery path).
	v := view(e.j)
	ev, err := readCommitted(e.j.Dir(), v.evidenceN, v.evidenceH)
	if err != nil || !reflect.DeepEqual(hostbuild.Classify(ev), c) {
		t.Errorf("committed evidence: %v %+v", err, hostbuild.Classify(ev))
	}
	log, _ := os.ReadFile(filepath.Join(e.j.Dir(), "monitor.log"))
	if string(log) != buildStream(topDrv) {
		t.Error("monitor.log is not the raw stream")
	}
}

func TestRealizePreconditions(t *testing.T) {
	cases := map[string]func(e *env){
		"not BUILDING": func(e *env) {
			_, _ = e.j.Append("STATE", "t", 0, map[string]any{"from": "BUILDING", "to": "FAILED"})
		},
		"final check of another plan": func(e *env) {
			_, _ = e.j.Append("FINAL_CHECK", "t", 0, map[string]any{"identity": "sha256:0"})
		},
		"frontier root not verified now": func(e *env) {
			e.roots.noVerify = map[string]bool{e.roots.InputLink(buildX, depOut): true}
		},
		"other Nix client": func(e *env) { e.nix.client = strings.Replace(client, "6nq4", "0000", 1) },
		"daemon restarted": func(e *env) { e.att = []Attested{{InvocationID: inv2, MainPID: 1}} },
		"no attestation":   func(e *env) { e.att = []Attested{{}} },
		"another build in domain": func(e *env) {
			e.dom = hostbuild.Admission{State: hostbuild.AdmissionBlocked, BlockingBuild: "hb-20261130T110000Z-000000"}
		},
		"tampered plan": func(e *env) { e.plan.BuildSet = []string{} },
		// N50: the recorded invocation must be the controller unit's own.
		"N50 missing controller invocation":   func(e *env) { e.x.Invocation = "" },
		"N50 malformed controller invocation": func(e *env) { e.x.Invocation = "inv-1" },
		"N50 upper-case controller invocation": func(e *env) {
			e.x.Invocation = strings.Repeat("AB", 16)
			e.x.UnitInvocation = func() (string, error) { return strings.Repeat("AB", 16), nil }
		},
		"N50 invocation of another unit or controller invocation": func(e *env) {
			e.x.UnitInvocation = func() (string, error) { return strings.Repeat("22", 16), nil }
		},
		"N50 unit invocation unreadable": func(e *env) {
			e.x.UnitInvocation = func() (string, error) { return "", errors.New("systemctl failed") }
		},
		"N50 no unit invocation source": func(e *env) { e.x.UnitInvocation = nil },
		"already gated": func(e *env) {
			_, _ = e.j.Append("GATE", "t", 0, map[string]any{"pid": 1, "startTicks": 1, "bootId": "b", "invocation": "i"})
		},
	}
	for name, mut := range cases {
		e := newEnv(t, buildStream(topDrv), 0)
		mut(e)
		before := len(e.j.Records())
		if _, err := e.x.Realize(context.Background(), e.j, e.plan); !errors.Is(err, ErrPrecondition) {
			t.Errorf("%s: %v", name, err)
		}
		if len(e.j.Records()) != before || e.nix.started != 0 {
			t.Errorf("%s: wrote %v or started Nix (%d)", name, types(e.j)[before:], e.nix.started)
		}
	}
}

// TestGateNotDurableAborts: GATE can't be journaled → the gate is
// aborted; Nix is never released.
func TestGateNotDurableAborts(t *testing.T) {
	e := newEnv(t, buildStream(topDrv), 0)
	// The journal's size check refuses the append (as after a foreign
	// write): GATE is not durable.
	e.nix.proc.onRelease = nil
	orig := e.nix
	e.x.Nix = &corruptingNix{fakeNix: orig, j: e.j}
	if _, err := e.x.Realize(context.Background(), e.j, e.plan); err == nil || !strings.Contains(err.Error(), "Nix not started") {
		t.Fatalf("%v", err)
	}
	if orig.proc.released || !orig.proc.aborted {
		t.Errorf("released %v aborted %v", orig.proc.released, orig.proc.aborted)
	}
}

type corruptingNix struct {
	*fakeNix
	j *buildjournal.Journal
}

func (c *corruptingNix) Start(ctx context.Context, req nixexec.RealizeRequest) (Process, error) {
	f, err := os.OpenFile(filepath.Join(c.j.Dir(), "journal"), os.O_APPEND|os.O_WRONLY, 0)
	if err == nil {
		_, _ = f.WriteString("x")
		_ = f.Close()
	}
	return c.fakeNix.Start(ctx, req)
}

func TestRealizeClassifications(t *testing.T) {
	unapproved := strings.Replace(buildStream(topDrv), `"fields":["`+topDrv, `"fields":["`+depDrv, 1)
	cases := []struct {
		name    string
		stream  string
		code    int
		mut     func(e *env)
		state   string
		outcome string
		killed  bool
	}{
		{"unapproved derivation built", unapproved, 1, func(e *env) { e.nix.valid = false; e.roots.verified = false }, hostbuild.StateFailed, hostbuild.OutcomePolicyViolation, true},
		{
			"unexpected activity type (substitution)", buildStream(topDrv) + rec(`{"action":"start","id":50,"level":0,"parent":0,"text":"","type":108}`) + rec(`{"action":"stop","id":50}`),
			0, nil, hostbuild.StateUncertain, hostbuild.OutcomeCompletionNotObserved, true,
		},
		{"truncated stream", strings.TrimSuffix(buildStream(topDrv), "\n"), 0, nil, hostbuild.StateUncertain, "monitor-incomplete", false},
		{"build failed", buildStream(topDrv), 1, func(e *env) { e.nix.valid = false; e.roots.verified = false }, hostbuild.StateFailed, hostbuild.OutcomeBuildFailed, false},
		{"daemon restarted during the build", buildStream(topDrv), 0, func(e *env) {
			e.att = []Attested{{InvocationID: inv1, MainPID: 100}, {InvocationID: inv2, MainPID: 200}}
			e.obs.procs = func(int) []int { return []int{200} }
		}, hostbuild.StateUncertain, "daemon-restarted", false},
		{"worker or builder still running after the client exited", buildStream(topDrv), 0, func(e *env) {
			// Not a self-exit (the client was killed by someone else),
			// and the daemon cgroup never idles.
			e.nix.proc.exit = nixexec.Exit{Signal: "terminated"}
			e.obs.procs = func(int) []int { return []int{100, 300, 301} }
		}, hostbuild.StateUncertain, hostbuild.OutcomeCompletionNotObserved, false},
		{"T4: a planned lock stays held", buildStream(topDrv), 1, func(e *env) { e.obs.t4 = false; e.nix.valid = false }, hostbuild.StateUncertain, hostbuild.OutcomeTerminationUnproven, false},
	}
	for _, c := range cases {
		e := newEnv(t, c.stream, c.code)
		if c.mut != nil {
			c.mut(e)
		}
		got, err := e.x.Realize(context.Background(), e.j, e.plan)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got.State != c.state || got.Outcome != c.outcome {
			t.Errorf("%s: %s %s (row %d, %v), want %s %s", c.name, got.State, got.Outcome, got.Row, got.Reasons, c.state, c.outcome)
		}
		if (e.nix.proc.killed > 0) != c.killed {
			t.Errorf("%s: killed %d", c.name, e.nix.proc.killed)
		}
	}
}

// emptyPlan replaces the plan by a verified one whose build set is empty
// (the target output is already valid), with its frontier rooted and a
// FINAL_CHECK for it, as 5b-7 would leave it.
func emptyPlan(e *env) {
	e.t.Helper()
	p, err := hostbuild.Plan(e.plan.Identity, closure(), storeView{depOut: true, topOut: true})
	if err != nil {
		e.t.Fatal(err)
	}
	if len(p.BuildSet) != 0 || hostbuild.VerifyPlan(p) != nil {
		e.t.Fatalf("fixture: not a verified empty plan: %v", p.BuildSet)
	}
	e.plan = p
	for _, f := range p.Frontier {
		l := e.roots.InputLink(buildX, f)
		_, _ = e.j.Append("ROOT_INTENT", "t", 0, map[string]any{"kind": "input", "link": l, "path": f})
		_, _ = e.j.Append("ROOT_CREATED", "t", 0, map[string]any{"link": l, "path": f, "recovered": false})
	}
	_, _ = e.j.Append("FINAL_CHECK", "t", 0, map[string]any{"identity": p.PlanID})
}

// TestRealizeEmptyBuildSet (N51): a verified plan with an empty B is
// refused by the BuildClient operation before the build-root intent and
// the start gate: no gate process, no Nix, no stream, no root, no
// outcome. A malformed plan and a missing FINAL_CHECK are refused as
// themselves, never as an empty build set; a non-empty B proceeds.
func TestRealizeEmptyBuildSet(t *testing.T) {
	e := newEnv(t, "", 0)
	emptyPlan(e)
	before := len(e.j.Records())
	c, err := e.x.Realize(context.Background(), e.j, e.plan)
	if !errors.Is(err, ErrEmptyBuildSet) || !errors.Is(err, ErrPrecondition) {
		t.Fatalf("empty build set: %v", err)
	}
	if !reflect.DeepEqual(c, hostbuild.Classification{}) {
		t.Errorf("an empty build set produced a classification: %+v", c)
	}
	if code := hostbuild.RefusalCode(err); code != "" {
		t.Errorf("an internal precondition carried an API refusal code %q", code)
	}
	if got := types(e.j)[before:]; len(got) != 0 {
		t.Errorf("wrote %v (no ROOT_INTENT, GATE, MONITOR, TERMINAL expected)", got)
	}
	p := e.nix.proc
	if e.nix.started != 0 || p.released || p.aborted || p.killed != 0 || len(e.roots.released) != 0 {
		t.Errorf("started %d released %v aborted %v killed %d roots released %v", e.nix.started, p.released, p.aborted, p.killed, e.roots.released)
	}
	if _, err := os.Stat(filepath.Join(e.j.Dir(), "monitor.log")); !os.IsNotExist(err) {
		t.Errorf("monitor.log exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.j.Dir(), "evidence")); !os.IsNotExist(err) {
		t.Errorf("evidence exists: %v", err)
	}
	// Deterministic: the same refusal again, still nothing written.
	if _, err := e.x.Realize(context.Background(), e.j, e.plan); !errors.Is(err, ErrEmptyBuildSet) || len(e.j.Records()) != before {
		t.Errorf("second attempt: %v", err)
	}

	// Distinguishable: a tampered empty plan is a plan failure, not an
	// empty build set; so is a missing FINAL_CHECK for a valid one.
	e = newEnv(t, "", 0)
	emptyPlan(e)
	e.plan.Frontier = append(e.plan.Frontier, depDrv)
	if _, err := e.x.Realize(context.Background(), e.j, e.plan); !errors.Is(err, ErrPrecondition) || errors.Is(err, ErrEmptyBuildSet) {
		t.Errorf("tampered empty plan: %v", err)
	}
	e = newEnv(t, "", 0)
	emptyPlan(e)
	_, _ = e.j.Append("FINAL_CHECK", "t", 0, map[string]any{"identity": "sha256:0"}) // the last one is not this plan's
	if _, err := e.x.Realize(context.Background(), e.j, e.plan); !errors.Is(err, ErrPrecondition) || errors.Is(err, ErrEmptyBuildSet) ||
		!strings.Contains(err.Error(), "FINAL_CHECK") {
		t.Errorf("empty plan without its FINAL_CHECK: %v", err)
	}
	if e.nix.started != 0 {
		t.Error("started Nix")
	}

	// A non-empty B follows the accepted path.
	e = newEnv(t, buildStream(topDrv), 0)
	if c, err := e.x.Realize(context.Background(), e.j, e.plan); err != nil || c.State != hostbuild.StateSucceeded || e.nix.started != 1 {
		t.Errorf("non-empty build set: %+v %v", c, err)
	}
}

// TestRealizeShutdown: cancellation (controller stop) kills the client;
// the monitor is interrupted; the build is UNCERTAIN, never SUCCEEDED.
func TestRealizeShutdown(t *testing.T) {
	pr, pw := io.Pipe()
	e := newEnv(t, "", 0)
	e.nix.proc.stream = pr
	ctx, cancel := context.WithCancel(context.Background())
	e.nix.proc.onRelease = func() {
		go func() {
			_, _ = pw.Write([]byte(buildStream(topDrv)))
			cancel()
			time.Sleep(50 * time.Millisecond)
			_ = pw.Close()
		}()
	}
	c, err := e.x.Realize(ctx, e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != hostbuild.StateUncertain || c.Outcome != "monitor-interrupted" {
		t.Errorf("shutdown: %+v", c)
	}
}

func TestRealizeDeadline(t *testing.T) {
	pr, pw := io.Pipe()
	e := newEnv(t, "", 0)
	e.nix.proc.stream = pr
	e.nix.valid, e.roots.verified = false, false
	e.x.Deadline = 50 * time.Millisecond
	e.nix.proc.exit = nixexec.Exit{Signal: "killed"}
	go func() {
		_, _ = pw.Write([]byte(rec(`{"action":"msg","level":0,"msg":"this derivation will be built:"}`) +
			rec(`{"action":"msg","level":0,"msg":"  `+topDrv+`"}`)))
		time.Sleep(300 * time.Millisecond)
		_ = pw.Close()
	}()
	c, err := e.x.Realize(context.Background(), e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != hostbuild.StateFailed || c.Outcome != hostbuild.OutcomeTimedOut || e.nix.proc.killed == 0 {
		t.Errorf("deadline: %+v killed %d", c, e.nix.proc.killed)
	}
}

func TestReadStreamBounds(t *testing.T) {
	mon := hostbuild.NewStreamMonitor(hostbuild.MonitorConfig{Activities: hostbuild.BuildClientActivities(), Approved: []string{topDrv}, CheckMissingList: true})
	var log bytes.Buffer
	var reasons []string
	s := buildStream(topDrv)
	r := readStream(strings.NewReader(s), mon, &log, int64(len(s)-10), func(r string) { reasons = append(reasons, r) })
	if !r.Overflow || len(reasons) != 1 || reasons[0] != "monitor-overflow" || log.Len() > len(s)-10+200 {
		t.Errorf("overflow: %+v %v %d", r, reasons, log.Len())
	}
	// A line over 1 MiB is an invalid record.
	mon = hostbuild.NewStreamMonitor(hostbuild.MonitorConfig{Activities: hostbuild.BuildClientActivities()})
	reasons = nil
	long := "@nix " + strings.Repeat("x", hostbuild.MaxRecordBytes+5) + "\n"
	r = readStream(strings.NewReader(long), mon, io.Discard, MaxMonitorLog, func(r string) { reasons = append(reasons, r) })
	if m := mon.Finish(r.End); m.Status != hostbuild.MonitorInvalid || len(reasons) != 1 {
		t.Errorf("long line: %+v %v", m, reasons)
	}
}

func TestWindow(t *testing.T) {
	clk := &clock{t: time.Unix(0, 0)}
	busyUntil := 3
	o := &fakeObserver{procs: func(n int) []int {
		if n < busyUntil {
			return []int{100, 7}
		}
		return []int{100}
	}, t4: true}
	obs, _ := observeWindow(windowInput{Observer: o, MainPID: 100, Now: clk.now, Sleep: clk.sleep, Interval: WindowInterval, Bound: WindowBound})
	if len(obs) != 3 || !obs[2].T2.Established || obs[1].T2.Established {
		t.Fatalf("window: %d observations", len(obs))
	}
	if obs[1].At.Sub(obs[0].At) != WindowInterval {
		t.Errorf("interval %s", obs[1].At.Sub(obs[0].At))
	}
	// Never idle: bounded; the timeout is "not established".
	o = &fakeObserver{procs: func(int) []int { return []int{100, 7} }, t4: true}
	clk = &clock{t: time.Unix(0, 0)}
	obs, _ = observeWindow(windowInput{Observer: o, MainPID: 100, Now: clk.now, Sleep: clk.sleep, Interval: WindowInterval, Bound: WindowBound})
	last := obs[len(obs)-1]
	if last.T2.Established || last.T3.Established || clk.t.Sub(time.Unix(0, 0)) > WindowBound || len(obs) != int(WindowBound/WindowInterval)+1 {
		t.Errorf("timeout: %d observations, %s, %+v", len(obs), clk.t.Sub(time.Unix(0, 0)), last.T2)
	}
	// Unknown MainPID or a MainPID not in the cgroup: not established.
	if c := idle(o, 0); c.Established {
		t.Error("idle with unknown MainPID")
	}
	if c := idle(&fakeObserver{procs: func(int) []int { return []int{} }}, 100); c.Established {
		t.Error("idle without MainPID present")
	}
}

func TestSelfExitRule(t *testing.T) {
	zero, one, n0 := 0, 1, 0
	mon := &hostbuild.Monitor{Status: hostbuild.MonitorComplete, UnbalancedStarts: &n0}
	ok := &hostbuild.ClientExit{Code: &zero}
	if !selfExit(ok, "", mon, inv1, inv1) || !selfExit(&hostbuild.ClientExit{Code: &one}, "", mon, inv1, inv1) {
		t.Fatal("self-exit not recognized")
	}
	unbal := 1
	for name, c := range map[string]bool{
		"killed by Strata":    selfExit(ok, hostbuild.KillViolation, mon, inv1, inv1),
		"signal":              selfExit(&hostbuild.ClientExit{Signal: "killed"}, "", mon, inv1, inv1),
		"daemon restarted":    selfExit(ok, "", mon, inv1, inv2),
		"daemon unknown":      selfExit(ok, "", mon, inv1, ""),
		"monitor incomplete":  selfExit(ok, "", &hostbuild.Monitor{Status: hostbuild.MonitorIncomplete, UnbalancedStarts: &n0}, inv1, inv1),
		"unbalanced":          selfExit(ok, "", &hostbuild.Monitor{Status: hostbuild.MonitorComplete, UnbalancedStarts: &unbal}, inv1, inv1),
		"violation":           selfExit(ok, "", &hostbuild.Monitor{Status: hostbuild.MonitorComplete, UnbalancedStarts: &n0, Violation: "x"}, inv1, inv1),
		"no exit (no Path A)": selfExit(nil, "", mon, inv1, inv1),
	} {
		if c {
			t.Errorf("%s: self-exit", name)
		}
	}
}

// TestRecover covers the startup cases: no GATE, GATE without evidence
// (Path B → UNCERTAIN controller-restart, never re-run), committed
// evidence without TERMINAL (= the live result), TERMINAL (unchanged),
// and idempotence.
func TestRecover(t *testing.T) {
	pb := func(clean bool) func(string, *GateRecord) PathBInput {
		return func(_ string, g *GateRecord) PathBInput {
			b5 := B5Scan{Outcome: hostbuild.B5Clean}
			if !clean {
				b5 = B5Scan{Outcome: hostbuild.B5Ambiguous, Reason: "environ unreadable"}
			}
			return PathBInput{
				Gate: g, Invocation: strings.Repeat("22", 16), UnitInvocation: strings.Repeat("22", 16), BootID: "boot-1", OwnCgroupProcs: []int{1}, Self: 1,
				ClientTicks: func(int) (uint64, error) { return 0, errVanished }, B5: b5,
			}
		}
	}
	// No GATE.
	e := newEnv(t, "", 0)
	if r, err := e.x.Recover(e.j); err != nil || r.Decision != DecisionNone {
		t.Errorf("no gate: %+v %v", r, err)
	}
	// GATE, nothing else (killed right after the GATE record).
	for _, clean := range []bool{true, false} {
		e = newEnv(t, "", 0)
		_, _ = e.j.Append("GATE", "t", 0, map[string]any{"pid": 4242, "startTicks": 12413, "bootId": "boot-1", "invocation": strings.Repeat("11", 16)})
		e.x.PathB = pb(clean)
		r, err := e.x.Recover(e.j)
		if err != nil || r.Decision != DecisionPathB || r.Classification.State != hostbuild.StateUncertain ||
			r.Classification.Outcome != hostbuild.OutcomeControllerRestart || r.PathB.Established != clean {
			t.Errorf("gate only (B5 clean %v): %+v %v", clean, r, err)
		}
		if got := after(e.j, "GATE"); strings.Join(got, " ") != "GATE PATH_B EVIDENCE TERMINAL STATE" {
			t.Errorf("records %v", got)
		}
		// C-E4: TERMINAL = Classify of the committed Path B evidence file
		// (read, hash-checked and decoded here, not the in-memory
		// snapshot): the restart flag set, T1 by Path B, row 2.
		if ev, c, term := committedTerminal(t, e.j); !ev.ControllerRestartedBeforeEvidenceComplete || ev.Client == nil || ev.Client.T1 == nil ||
			ev.Client.T1.Path != hostbuild.T1PathB || c.Row != 2 || c.State != term.Str("state") || c.Outcome != term.Str("outcome") {
			t.Errorf("gate only (B5 clean %v): committed evidence classifies %+v, TERMINAL %v", clean, c, term.Payload)
		}
		if len(e.roots.released) != 0 {
			t.Error("an UNCERTAIN build released roots")
		}
		// Idempotent.
		before := len(e.j.Records())
		if r, err := e.x.Recover(e.j); err != nil || r.Decision != DecisionUnchanged || len(e.j.Records()) != before {
			t.Errorf("second recovery: %+v %v", r, err)
		}
	}
	// Committed evidence, no TERMINAL: classified as the live path would.
	e = newEnv(t, buildStream(topDrv), 0)
	live, err := e.x.Realize(context.Background(), e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}
	recs := e.j.Records()
	n := 0
	for i, r := range recs {
		if r.Type == "EVIDENCE" {
			n = i + 1
		}
	}
	// Rebuild a journal with everything up to EVIDENCE (a crash after the
	// commit point): copy the directory and truncate after EVIDENCE.
	d2 := filepath.Join(t.TempDir(), buildX)
	copyBuild(t, e.j.Dir(), d2, n)
	head := fmt.Sprintf(`{"seq":%d,"hash":%q}`, recs[n-1].Seq, recs[n-1].Hash)
	if err := os.WriteFile(filepath.Join(d2, buildjournal.HeadFile), []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	j2, _, err := buildjournal.Open(d2, e.clk.tick, "boot-1")
	if err != nil {
		t.Fatal(err)
	}
	e.roots.released = nil
	r, err := e.x.Recover(j2)
	if err != nil || r.Decision != DecisionTerminal || !reflect.DeepEqual(*r.Classification, live) {
		t.Errorf("committed evidence: %+v %v (live %+v)", r, err, live)
	}
}

// TestRecoverEvidenceFileWithoutRecord (§12.5 J: "evidence file without
// EVIDENCE record ignored"; the crash between the snapshot's rename and
// EVIDENCE): the committed-looking evidence/1.json is never read as
// evidence; recovery classifies from the journal (GATE, no EVIDENCE: Path
// B, UNCERTAIN controller-restart), keeps the stray file unchanged and
// commits its own evidence under another number.
func TestRecoverEvidenceFileWithoutRecord(t *testing.T) {
	e := newEnv(t, buildStream(topDrv), 0)
	if _, err := e.x.Realize(context.Background(), e.j, e.plan); err != nil {
		t.Fatal(err)
	}
	recs := e.j.Records()
	n := -1
	for i, r := range recs {
		if r.Type == "EVIDENCE" {
			n = i // keep everything before EVIDENCE
		}
	}
	if n < 0 {
		t.Fatal("no EVIDENCE")
	}
	d2 := filepath.Join(t.TempDir(), buildX)
	copyBuild(t, e.j.Dir(), d2, n)
	head := fmt.Sprintf(`{"seq":%d,"hash":%q}`, recs[n-1].Seq, recs[n-1].Hash)
	if err := os.WriteFile(filepath.Join(d2, buildjournal.HeadFile), []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	stray, err := os.ReadFile(filepath.Join(d2, "evidence", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	j2, _, err := buildjournal.Open(d2, e.clk.tick, "boot-1")
	if err != nil {
		t.Fatal(err)
	}
	e.x.PathB = func(_ string, g *GateRecord) PathBInput {
		return PathBInput{
			Gate: g, Invocation: strings.Repeat("22", 16), UnitInvocation: strings.Repeat("22", 16), BootID: "boot-1", OwnCgroupProcs: []int{1}, Self: 1,
			ClientTicks: func(int) (uint64, error) { return 0, errVanished }, B5: B5Scan{Outcome: hostbuild.B5Clean},
		}
	}
	e.roots.released = nil
	r, err := e.x.Recover(j2)
	if err != nil || r.Decision != DecisionPathB || r.Classification.State != hostbuild.StateUncertain ||
		r.Classification.Outcome != hostbuild.OutcomeControllerRestart {
		t.Fatalf("an evidence file without EVIDENCE was relied on: %+v %v", r, err)
	}
	if got, _ := os.ReadFile(filepath.Join(d2, "evidence", "1.json")); !bytes.Equal(got, stray) {
		t.Error("the stray evidence file was changed")
	}
	var ev []buildjournal.Record
	for _, rec := range j2.Records() {
		if rec.Type == "EVIDENCE" {
			ev = append(ev, rec)
		}
	}
	if len(ev) != 1 {
		t.Fatalf("EVIDENCE records: %d", len(ev))
	}
	if num, _ := ev[0].Payload["n"].(int64); num == 1 {
		t.Errorf("recovery's evidence reused the stray file's number: %+v", ev[0].Payload)
	}
	if len(e.roots.released) != 0 {
		t.Error("an UNCERTAIN build released roots")
	}
}

// copyBuild copies a build directory, keeping the first n journal lines.
func copyBuild(t *testing.T, from, to string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(to, "evidence"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{buildjournal.RegistrationFile, "evidence/1.json"} {
		b, err := os.ReadFile(filepath.Join(from, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, f), b, 0o600); err != nil { //nolint:gosec // test directories
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(from, "journal"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(b), "\n")
	if err := os.WriteFile(filepath.Join(to, "journal"), []byte(strings.Join(lines[:n], "")), 0o600); err != nil { //nolint:gosec // test directories
		t.Fatal(err)
	}
}

// TestRecoverN50: recovery reads the controller unit's InvocationID from
// systemd (UnitInvocation) and B1/B2 hold only if the current invocation
// is that unit's and differs from the recorded one. The real Path B input
// is used (B3–B5 read this test process's system; only B1/B2 are
// asserted). Whatever B1 says, the build is UNCERTAIN controller-restart.
func TestRecoverN50(t *testing.T) {
	cur := strings.Repeat("11", 16)
	for name, c := range map[string]struct {
		recorded string
		unit     func() (string, error)
		b1       bool
	}{
		"recorded invocation ended, current is the unit's": {strings.Repeat("0a", 16), func() (string, error) { return cur, nil }, true},
		"recorded invocation is still current":             {cur, func() (string, error) { return cur, nil }, false},
		"current invocation is not the unit's":             {strings.Repeat("0a", 16), func() (string, error) { return strings.Repeat("22", 16), nil }, false},
		"unit invocation unreadable":                       {strings.Repeat("0a", 16), func() (string, error) { return "", errors.New("x") }, false},
		"recorded invocation malformed":                    {"not-an-id", func() (string, error) { return cur, nil }, false},
	} {
		e := newEnv(t, "", 0)
		e.x.UnitInvocation = c.unit
		_, _ = e.j.Append("GATE", "t", 0, map[string]any{"pid": 4242, "startTicks": 12413, "bootId": "boot-1", "invocation": c.recorded})
		r, err := e.x.Recover(e.j)
		if err != nil || r.PathB == nil || r.PathB.B1 != c.b1 || (!c.b1 && r.PathB.Established) {
			t.Errorf("%s: %+v %v", name, r.PathB, err)
			continue
		}
		if r.Classification.State != hostbuild.StateUncertain || r.Classification.Outcome != hostbuild.OutcomeControllerRestart {
			t.Errorf("%s: %+v", name, r.Classification)
		}
	}
}

// TestRecoverIgnoresRootIntent (RS5, K6 state separation): an unresolved
// build-root intent left by a crash neither changes the realization
// classification nor is settled by it; recovery writes nothing for the
// root (hostroots leaves it unresolved, TestRS5BuildIntentPreserved).
func TestRecoverIgnoresRootIntent(t *testing.T) {
	pb := func(_ string, g *GateRecord) PathBInput {
		return PathBInput{
			Gate: g, Invocation: strings.Repeat("22", 16), UnitInvocation: strings.Repeat("22", 16), BootID: "boot-1",
			OwnCgroupProcs: []int{1}, Self: 1, ClientTicks: func(int) (uint64, error) { return 0, errVanished },
			B5: B5Scan{Outcome: hostbuild.B5Clean},
		}
	}
	var got []hostbuild.Classification
	for _, intent := range []bool{false, true} {
		e := newEnv(t, "", 0)
		e.x.PathB = pb
		if intent {
			_, _ = e.j.Append("ROOT_INTENT", "root", 0, map[string]any{"kind": hostroots.KindBuild, "link": hostbuild.BuildRootLink(buildX), "path": topOut})
		}
		_, _ = e.j.Append("GATE", "t", 0, map[string]any{"pid": 4242, "startTicks": 12413, "bootId": "boot-1", "invocation": strings.Repeat("11", 16)})
		_, _ = e.j.Append("GATE_RELEASED", "t", 0, map[string]any{})
		_, _ = e.j.Append("CLIENT_EXIT", "t", 0, map[string]any{"status": 0})
		r, err := e.x.Recover(e.j)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, *r.Classification)
		for _, rec := range after(e.j, "CLIENT_EXIT")[1:] {
			if strings.HasPrefix(rec, "ROOT_") {
				t.Errorf("intent %v: recovery wrote %s", intent, rec)
			}
		}
		if len(e.roots.released) != 0 {
			t.Errorf("intent %v: released roots of an UNCERTAIN build", intent)
		}
	}
	if !reflect.DeepEqual(got[0], got[1]) || got[1].State != hostbuild.StateUncertain {
		t.Errorf("classification depends on the root intent: %+v vs %+v", got[0], got[1])
	}
}

// committedTerminal reads the evidence file the last EVIDENCE record
// commits, checks its SHA-256 against the record, decodes it with the
// production decoder and classifies it; it returns that evidence, its
// classification and the TERMINAL record, which must name the same
// evidence number.
func committedTerminal(t *testing.T, j *buildjournal.Journal) (hostbuild.Evidence, hostbuild.Classification, buildjournal.Record) {
	t.Helper()
	var evRec, term buildjournal.Record
	for _, r := range j.Records() {
		switch r.Type {
		case "EVIDENCE":
			evRec = r
		case "TERMINAL":
			term = r
		}
	}
	if evRec.Type == "" || term.Type == "" {
		t.Fatalf("no EVIDENCE or TERMINAL: %v", types(j))
	}
	n := fmt.Sprint(evRec.Payload["n"])
	if fmt.Sprint(term.Payload["evidence"]) != n {
		t.Fatalf("TERMINAL names evidence %v, EVIDENCE %s", term.Payload["evidence"], n)
	}
	data, err := os.ReadFile(filepath.Join(j.Dir(), "evidence", n+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != evRec.Str("sha256") {
		t.Fatalf("evidence %s does not match its EVIDENCE record", n)
	}
	ev, err := hostbuild.DecodeEvidence(data)
	if err != nil {
		t.Fatal(err)
	}
	return ev, hostbuild.Classify(ev), term
}

// TestRealizeWindowBoundNotEstablished (S8-MON5, "T2–T4 not established
// within the 120 s bound → termination not established; not SUCCEEDED"):
// a realization whose daemon cgroup never idles (the client killed by
// someone else, so no self-exit: T2 and T3 rest on the cgroup), with T4
// established or not. Realize keeps observing until its default bound
// (WindowBound, on the test clock); the committed evidence records the
// conditions as not established in the termination and in every
// observation, and TERMINAL = Classify of that file, never SUCCEEDED.
func TestRealizeWindowBoundNotEstablished(t *testing.T) {
	cases := []struct {
		name           string
		t4             bool
		state, outcome string
	}{
		{"T2 and T3 not established, output valid", true, hostbuild.StateUncertain, hostbuild.OutcomeCompletionNotObserved},
		{"T2, T3 and T4 not established, output invalid", false, hostbuild.StateUncertain, hostbuild.OutcomeTerminationUnproven},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, buildStream(topDrv), 0)
			e.nix.proc.exit = nixexec.Exit{Signal: "terminated"}
			e.obs.procs = func(int) []int { return []int{100, 300, 301} }
			e.obs.t4 = tc.t4
			if !tc.t4 {
				e.nix.valid, e.roots.verified = false, false
			}
			c, err := e.x.Realize(context.Background(), e.j, e.plan)
			if err != nil {
				t.Fatal(err)
			}
			if c.State == hostbuild.StateSucceeded || c.State != tc.state || c.Outcome != tc.outcome {
				t.Fatalf("classification %+v, want %s %s", c, tc.state, tc.outcome)
			}
			ev, committed, term := committedTerminal(t, e.j)
			if committed.State != term.Str("state") || committed.Outcome != term.Str("outcome") || committed.Row != c.Row {
				t.Errorf("committed evidence classifies %+v, TERMINAL %v, live %+v", committed, term.Payload, c)
			}
			tm := ev.Termination
			if tm == nil || tm.T2 == nil || tm.T3 == nil || tm.T4 == nil || tm.T2.Established || tm.T3.Established || tm.T4.Established != tc.t4 {
				t.Fatalf("termination %+v", tm)
			}
			n := len(ev.Observations)
			if n < 2 {
				t.Fatalf("%d observations", n)
			}
			span := ev.Observations[n-1].At.Sub(ev.Observations[0].At)
			if span+WindowInterval <= WindowBound || span > WindowBound {
				t.Errorf("window span %s: must observe until its bound %s, not beyond", span, WindowBound)
			}
			for i, o := range ev.Observations {
				if o.T2 == nil || o.T3 == nil || o.T2.Established || o.T3.Established {
					t.Errorf("observation %d established T2/T3: %+v %+v", i, o.T2, o.T3)
				}
			}
		})
	}
}
