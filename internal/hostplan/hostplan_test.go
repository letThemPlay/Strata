package hostplan

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

const sdir = "/nix/store/"

var (
	topDrv = sdir + strings.Repeat("a", 32) + "-nixos-system-hv-01.drv"
	topOut = sdir + strings.Repeat("a", 31) + "z-nixos-system-hv-01"
	depDrv = sdir + strings.Repeat("b", 32) + "-dep.drv"
	depOut = sdir + strings.Repeat("b", 31) + "z-dep"
	client = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix"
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

// fakeNix records every operation.
type fakeNix struct {
	ops       []string
	valid     map[string]bool
	dryRun    nixexec.DryRunResult
	dryErr    error
	clientErr error
	closure   []byte
	onDryRun  func()
}

func (f *fakeNix) Client(context.Context) (string, string, error) {
	f.ops = append(f.ops, "client")
	return client, "2.35.6", f.clientErr
}

func (f *fakeNix) Closure(_ context.Context, top string) ([]byte, error) {
	f.ops = append(f.ops, "closure "+top)
	return f.closure, nil
}

func (f *fakeNix) CheckValidity(_ context.Context, p string) (bool, error) {
	f.ops = append(f.ops, "validity "+p)
	return f.valid[p], nil
}

func (f *fakeNix) QueryOutputs(_ context.Context, drv string) ([]string, error) {
	f.ops = append(f.ops, "outputs "+drv)
	return nil, errors.New("no fixed outputs here")
}

func (f *fakeNix) DryRun(_ context.Context, top string) (nixexec.DryRunResult, error) {
	f.ops = append(f.ops, "dry-run "+top)
	if f.onDryRun != nil {
		f.onDryRun()
	}
	return f.dryRun, f.dryErr
}

func target() hostbuild.TargetIdentity {
	return hostbuild.TargetIdentity{
		Repository: "https://git.example/hosts.git", Branch: "main",
		Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40), FlakeLock: strings.Repeat("3", 40),
		Node: "hv-01", EvaluationTarget: hostbuild.SystemTarget("hv-01"), TargetEpoch: "e1", TargetGeneration: 1,
		DrvPath: topDrv, OutPath: topOut, EvaluationClient: client,
	}
}

func newPlanner(f *fakeNix) (*Planner, *string) {
	inv := inv1
	return &Planner{Nix: f, Attestation: func() (string, error) {
		if inv == "" {
			return "", errors.New("no attestation")
		}
		return inv, nil
	}}, &inv
}

func TestPlanAndDryRun(t *testing.T) {
	ctx := context.Background()
	f := &fakeNix{closure: closure(), valid: map[string]bool{depOut: true}}
	p, _ := newPlanner(f)
	plan, err := p.Plan(ctx, target())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.BuildSet, []string{topDrv}) || plan.Identity.Nix.DaemonInvocation != inv1 ||
		plan.Identity.Nix.ClientBinary != client {
		t.Fatalf("plan %+v", plan)
	}
	wantOps := []string{"client", "closure " + topDrv, "validity " + topOut, "validity " + depOut, "client"}
	if !reflect.DeepEqual(f.ops, wantOps) {
		t.Errorf("operations %q", f.ops)
	}
	f.ops = nil
	f.dryRun = nixexec.DryRunResult{Output: []byte("this derivation will be built:\n  " + topDrv + "\n")}
	r, err := p.DryRun(ctx, plan, target())
	if err != nil || !r.MatchesPlan || r.Empty || r.PlanID != plan.PlanID {
		t.Fatalf("dry-run %+v %v", r, err)
	}
	if !reflect.DeepEqual(f.ops, []string{"client", "dry-run " + topDrv, "client"}) {
		t.Errorf("dry-run operations %q", f.ops)
	}
}

func TestEmptyBuildSet(t *testing.T) {
	ctx := context.Background()
	f := &fakeNix{closure: closure(), valid: map[string]bool{topOut: true}}
	p, _ := newPlanner(f)
	plan, err := p.Plan(ctx, target())
	if err != nil || len(plan.BuildSet) != 0 || plan.BuildSet == nil {
		t.Fatalf("plan %+v %v", plan, err)
	}
	r, err := p.DryRun(ctx, plan, target())
	if err != nil || !r.Empty || len(r.WouldBuild) != 0 {
		t.Errorf("empty dry-run %+v %v", r, err)
	}
	// An empty plan with a dry-run that would build is a mismatch, not
	// "nothing to build".
	f.dryRun = nixexec.DryRunResult{Output: []byte("this derivation will be built:\n  " + topDrv + "\n")}
	if _, err := p.DryRun(ctx, plan, target()); hostbuild.RefusalCode(err) != hostbuild.RefusedPlanMismatch {
		t.Errorf("unexpected build-set change: %v", err)
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	mk := func() (*fakeNix, *Planner, *string, *hostbuild.BuildPlan) {
		f := &fakeNix{closure: closure(), valid: map[string]bool{depOut: true}}
		p, inv := newPlanner(f)
		plan, err := p.Plan(ctx, target())
		if err != nil {
			t.Fatal(err)
		}
		f.dryRun = nixexec.DryRunResult{Output: []byte("this derivation will be built:\n  " + topDrv + "\n")}
		return f, p, inv, plan
	}
	cases := map[string]struct {
		run  func(*fakeNix, *Planner, *string, *hostbuild.BuildPlan) error
		code string
	}{
		"no attestation": {func(_ *fakeNix, p *Planner, inv *string, _ *hostbuild.BuildPlan) error {
			*inv = ""
			_, err := p.Plan(ctx, target())
			return err
		}, hostbuild.RefusedConfiguration},
		"daemon restarted during planning": {func(f *fakeNix, p *Planner, inv *string, _ *hostbuild.BuildPlan) error {
			f.closure = closure()
			p.Attestation = func() (string, error) {
				v := *inv
				*inv = inv2 // the second read sees a new daemon
				return v, nil
			}
			_, err := p.Plan(ctx, target())
			return err
		}, hostbuild.RefusedConfiguration},
		"daemon restarted after planning": {func(_ *fakeNix, p *Planner, inv *string, plan *hostbuild.BuildPlan) error {
			*inv = inv2
			_, err := p.DryRun(ctx, plan, target())
			return err
		}, hostbuild.RefusedConfiguration},
		"daemon restarted during the dry-run": {func(f *fakeNix, p *Planner, inv *string, plan *hostbuild.BuildPlan) error {
			f.onDryRun = func() { *inv = inv2 }
			_, err := p.DryRun(ctx, plan, target())
			return err
		}, hostbuild.RefusedConfiguration},
		"unverified Nix client": {func(f *fakeNix, p *Planner, _ *string, _ *hostbuild.BuildPlan) error {
			f.clientErr = nixexec.ErrNixVersion
			_, err := p.Plan(ctx, target())
			return err
		}, hostbuild.RefusedNixVersion},
		"stale target": {func(_ *fakeNix, p *Planner, _ *string, plan *hostbuild.BuildPlan) error {
			cur := target()
			cur.Commit = strings.Repeat("9", 40)
			_, err := p.DryRun(ctx, plan, cur)
			return err
		}, hostbuild.RefusedStale},
		"tampered plan": {func(_ *fakeNix, p *Planner, _ *string, plan *hostbuild.BuildPlan) error {
			plan.BuildSet = []string{}
			_, err := p.DryRun(ctx, plan, target())
			return err
		}, hostbuild.RefusedPlanMismatch},
		"unexpected derivation in the dry-run": {func(f *fakeNix, p *Planner, _ *string, plan *hostbuild.BuildPlan) error {
			f.dryRun.Output = []byte("these 2 derivations will be built:\n  " + depDrv + "\n  " + topDrv + "\n")
			_, err := p.DryRun(ctx, plan, target())
			return err
		}, hostbuild.RefusedPlanMismatch},
		"substitution in the dry-run": {func(f *fakeNix, p *Planner, _ *string, plan *hostbuild.BuildPlan) error {
			f.dryRun.Output = append(f.dryRun.Output, []byte("this path will be fetched (0.1 MiB download, 1 MiB unpacked):\n  "+depOut+"\n")...)
			_, err := p.DryRun(ctx, plan, target())
			return err
		}, hostbuild.RefusedPlanMismatch},
		"dry-run failed": {func(f *fakeNix, p *Planner, _ *string, plan *hostbuild.BuildPlan) error {
			f.dryRun.Exit = 1
			_, err := p.DryRun(ctx, plan, target())
			return err
		}, hostbuild.RefusedPlanMismatch},
	}
	for name, c := range cases {
		f, p, inv, plan := mk()
		if code := hostbuild.RefusalCode(c.run(f, p, inv, plan)); code != c.code {
			t.Errorf("%s: code %q, want %s", name, code, c.code)
		}
	}
	// An interrupted dry-run (timeout, cancellation, controller stop) is an
	// error, not a refusal and not a result.
	f, p, _, plan := mk()
	f.dryErr = nixexec.ErrIncomplete
	if r, err := p.DryRun(ctx, plan, target()); r != nil || !errors.Is(err, nixexec.ErrIncomplete) || hostbuild.RefusalCode(err) != "" {
		t.Errorf("incomplete dry-run: %v %v", r, err)
	}
}

// TestReadOnly: the package can only reach read-only operations. Its Nix
// interface maps to operations whose policies forbid roots, builders,
// substitution, fetching and derivation writes; it imports nothing that
// registers roots, writes journals or activates.
func TestReadOnly(t *testing.T) {
	ops := map[string]nixexec.Op{
		"Closure": nixexec.OpClosure, "CheckValidity": nixexec.OpValidity,
		"QueryOutputs": nixexec.OpQueryOutputs, "DryRun": nixexec.OpDryRun,
	}
	it := reflect.TypeOf((*Nix)(nil)).Elem()
	for i := 0; i < it.NumMethod(); i++ {
		m := it.Method(i).Name
		if m == "Client" {
			continue
		}
		op, ok := ops[m]
		if !ok {
			t.Errorf("method %s has no read-only operation", m)
			continue
		}
		pol, err := nixexec.PolicyOf(op)
		if err != nil || pol.RegistersRoots || pol.StartsBuilders || pol.Substitutes || pol.FetchesFixedOutputs ||
			pol.WritesDerivations || pol.Evaluates || pol.Gate != nixexec.Shared || !pol.VersionGuard {
			t.Errorf("%s (%s): policy %+v %v", m, op, pol, err)
		}
	}
	files, _ := filepath.Glob("*.go")
	allowed := map[string]bool{
		"context": true, "errors": true, "fmt": true, "github.com/letthemplay/Strata/internal/faultpoint": true,
		"github.com/letthemplay/Strata/internal/hostbuild": true, "github.com/letthemplay/Strata/internal/nixexec": true,
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowed[p] {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
}

// TestN46RefusedBeforeAnySideEffect: a build-set derivation with
// __noChroot is refused while planning: no plan, so no dry-run can be run
// for it; the operations used are reads only (closure, validity); this
// package has no root-registration or realization operation at all
// (TestReadOnly).
func TestN46RefusedBeforeAnySideEffect(t *testing.T) {
	unsafe := []byte(strings.Replace(string(closure()), `"env":{}`, `"env":{"__noChroot":"1"}`, 1))
	f := &fakeNix{closure: unsafe, valid: map[string]bool{depOut: true}}
	p, _ := newPlanner(f)
	plan, err := p.Plan(context.Background(), target())
	if plan != nil || hostbuild.RefusalCode(err) != hostbuild.RefusedNetwork {
		t.Fatalf("plan %v, err %v", plan, err)
	}
	for _, op := range f.ops {
		if !strings.HasPrefix(op, "client") && !strings.HasPrefix(op, "closure ") && !strings.HasPrefix(op, "validity ") {
			t.Errorf("operation %q after an unsafe derivation", op)
		}
	}
}

// TestN48PlannerProvenance: the planner binds the evaluation's recorded
// client and refuses an evaluation by any other executable, before reading
// the closure; it never substitutes the current client.
func TestN48PlannerProvenance(t *testing.T) {
	f := &fakeNix{closure: closure(), valid: map[string]bool{depOut: true}}
	p, _ := newPlanner(f)
	tg := target()
	tg.EvaluationClient = "/nix/store/0000000000000000000000000000000z-nix-2.35.6/bin/nix"
	if plan, err := p.Plan(context.Background(), tg); plan != nil || hostbuild.RefusalCode(err) != hostbuild.RefusedNixVersion {
		t.Fatalf("plan %v, %v", plan, err)
	}
	for _, op := range f.ops {
		if op != "client" {
			t.Errorf("operation %q for an evaluation by another client", op)
		}
	}
	tg.EvaluationClient = ""
	if _, err := p.Plan(context.Background(), tg); hostbuild.RefusalCode(err) != hostbuild.RefusedTargetState {
		t.Errorf("missing provenance: %v", err)
	}
}
