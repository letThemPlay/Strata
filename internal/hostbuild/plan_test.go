package hostbuild

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Synthetic closures for the planner. Hashes are 32 copies of one Nix
// base-32 letter, distinct per derivation.

type tdrv struct {
	hash, name string
	outputs    map[string]any // output name → JSON object
	inputs     map[string][]string
	srcs       []string
	env        map[string]string
	structured map[string]any // structuredAttrs, if set
}

func (d tdrv) base() string { return strings.Repeat(d.hash, 32) + "-" + d.name + ".drv" }
func (d tdrv) path() string { return storeDir + d.base() }

// outPath is the input-addressed path of output o.
func (d tdrv) outPath(o string) string {
	suffix := ""
	if o != "out" {
		suffix = "-" + o
	}
	return storeDir + strings.Repeat(d.hash, 31) + "z-" + d.name + suffix
}

func ia(d tdrv, outs ...string) map[string]any {
	m := map[string]any{}
	for _, o := range outs {
		m[o] = map[string]any{"path": strings.TrimPrefix(d.outPath(o), storeDir)}
	}
	return m
}

func closureJSON(t *testing.T, drvs ...tdrv) []byte {
	t.Helper()
	all := map[string]any{}
	for _, d := range drvs {
		in := map[string]any{}
		for p, outs := range d.inputs {
			in[strings.TrimPrefix(p, storeDir)] = map[string]any{"outputs": outs, "dynamicOutputs": map[string]any{}}
		}
		env := d.env
		if env == nil {
			env = map[string]string{}
		}
		srcs := d.srcs
		if srcs == nil {
			srcs = []string{}
		}
		obj := map[string]any{
			"name": d.name, "version": 4, "outputs": d.outputs, "system": "x86_64-linux", "builder": "/bin/sh",
			"args": []string{}, "env": env, "inputs": map[string]any{"srcs": srcs, "drvs": in},
		}
		if d.structured != nil {
			obj["structuredAttrs"] = d.structured
		}
		all[d.base()] = obj
	}
	b, err := json.Marshal(map[string]any{"version": 4, "derivations": all})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type fakeStore struct {
	valid  map[string]bool
	fixed  map[string]string
	err    error
	checks []string
}

func (s *fakeStore) Valid(p string) (bool, error) {
	s.checks = append(s.checks, p)
	return s.valid[p], s.err
}

func (s *fakeStore) FixedOutputPath(drv string) (string, error) {
	p, ok := s.fixed[drv]
	if !ok {
		return "", errors.New("no such derivation")
	}
	return p, nil
}

// graph: top ← lib (out, dev), fod (fixed), tool; lib ← fod2 (fixed).
type graph struct {
	top, lib, tool, fod, fod2 tdrv
	fodOut, fod2Out           string
}

func newGraph() graph {
	g := graph{}
	fixed := func() map[string]any {
		return map[string]any{"out": map[string]any{"method": "flat", "hash": "sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="}}
	}
	g.fod = tdrv{hash: "f", name: "src.tar.gz", outputs: fixed()}
	g.fod2 = tdrv{hash: "g", name: "lib-src.tar.gz", outputs: fixed()}
	g.fodOut = storeDir + strings.Repeat("f", 31) + "y-src.tar.gz"
	g.fod2Out = storeDir + strings.Repeat("g", 31) + "y-lib-src.tar.gz"
	g.lib = tdrv{hash: "b", name: "lib"}
	g.lib.outputs = ia(g.lib, "out", "dev")
	g.lib.inputs = map[string][]string{g.fod2.path(): {"out"}}
	g.tool = tdrv{hash: "c", name: "tool"}
	g.tool.outputs = ia(g.tool, "out")
	g.top = tdrv{hash: "a", name: "nixos-system-hv-01"}
	g.top.outputs = ia(g.top, "out")
	g.top.inputs = map[string][]string{g.lib.path(): {"dev", "out"}, g.fod.path(): {"out"}, g.tool.path(): {"out"}}
	g.top.srcs = []string{strings.Repeat("h", 32) + "-builder.sh"}
	return g
}

func (g graph) json(t *testing.T) []byte { return closureJSON(t, g.top, g.lib, g.tool, g.fod, g.fod2) }

// store: everything valid except the given paths.
func (g graph) store(absent ...string) *fakeStore {
	s := &fakeStore{valid: map[string]bool{}, fixed: map[string]string{g.fod.path(): g.fodOut, g.fod2.path(): g.fod2Out}}
	for _, p := range []string{g.top.outPath("out"), g.lib.outPath("out"), g.lib.outPath("dev"), g.tool.outPath("out"), g.fodOut, g.fod2Out} {
		s.valid[p] = true
	}
	for _, p := range absent {
		delete(s.valid, p)
	}
	return s
}

const (
	verifiedClient = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix"
	// otherClient reports the same version from another store path.
	otherClient = "/nix/store/0000000000000000000000000000000z-nix-2.35.6/bin/nix"
)

func testIdentity(g graph) PlanIdentity {
	return PlanIdentity{
		Target: TargetIdentity{
			Repository: "https://git.example/hosts.git", Branch: "main",
			Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40), FlakeLock: strings.Repeat("3", 40),
			Node: "hv-01", EvaluationTarget: SystemTarget("hv-01"), TargetEpoch: "e1", TargetGeneration: 7,
			DrvPath: g.top.path(), OutPath: g.top.outPath("out"),
			EvaluationClient: verifiedClient,
		},
		Nix: NixContext{
			ClientVersion: "2.35.6", ClientBinary: verifiedClient,
			DaemonInvocation: strings.Repeat("ab", 16),
		},
	}
}

func TestPlanBuildSets(t *testing.T) {
	g := newGraph()
	cases := []struct {
		name     string
		absent   []string
		build    []string
		frontier []string
	}{
		{
			"only the system to build",
			[]string{g.top.outPath("out")},
			[]string{g.top.path()},
			[]string{g.top.path(), g.lib.outPath("out"), g.lib.outPath("dev"), g.fodOut, g.tool.outPath("out")},
		},
		{"already built: empty build set", nil, []string{}, []string{g.top.path(), g.top.outPath("out")}},
		{
			"multi-output: one output of lib missing",
			[]string{g.top.outPath("out"), g.lib.outPath("dev")},
			[]string{g.top.path(), g.lib.path()},
			[]string{g.top.path(), g.lib.outPath("out"), g.fodOut, g.fod2Out, g.tool.outPath("out")},
		},
		{
			"two missing",
			[]string{g.top.outPath("out"), g.tool.outPath("out")},
			[]string{g.top.path(), g.tool.path()},
			[]string{g.top.path(), g.lib.outPath("out"), g.lib.outPath("dev"), g.fodOut},
		},
	}
	for _, c := range cases {
		p, err := Plan(testIdentity(g), g.json(t), g.store(c.absent...))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !equalStrings(p.BuildSet, sortedUnique(append([]string{}, c.build...))) {
			t.Errorf("%s: B = %v", c.name, p.BuildSet)
		}
		if !equalStrings(p.Frontier, sortedUnique(append([]string{}, c.frontier...))) {
			t.Errorf("%s: F = %v", c.name, p.Frontier)
		}
		if err := VerifyPlan(p); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if len(p.BuildSet) == 0 && (p.BuildSet == nil || len(p.Closure.BuildSet) != 0) {
			t.Errorf("%s: empty build set not explicit", c.name)
		}
		if p.Closure.ClosureSize != 5 || p.Closure.Top != g.top.path() || len(p.Closure.ClosureSha256) != 64 {
			t.Errorf("%s: closure metadata %+v", c.name, p.Closure)
		}
		if len(p.Verified) == 0 || len(p.Inferred) == 0 || len(p.Advisory) == 0 {
			t.Errorf("%s: explanation missing", c.name)
		}
	}
}

// TestPlanClosureMetadata: B's entries carry exact derivation/output pairs,
// including fixed-output paths from the store and multiple outputs.
func TestPlanClosureMetadata(t *testing.T) {
	g := newGraph()
	p, err := Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out"), g.lib.outPath("dev")))
	if err != nil {
		t.Fatal(err)
	}
	var lib *ClosureDerivation
	for i := range p.Closure.BuildSet {
		if p.Closure.BuildSet[i].Drv == g.lib.path() {
			lib = &p.Closure.BuildSet[i]
		}
	}
	if lib == nil || len(lib.Outputs) != 2 || lib.Outputs[0].Name != "dev" || lib.Outputs[0].Path != g.lib.outPath("dev") ||
		lib.Outputs[1].Path != g.lib.outPath("out") || len(lib.InputDrvs) != 1 || lib.InputDrvs[0].Drv != g.fod2.path() {
		t.Fatalf("lib metadata %+v", lib)
	}
	pairs := map[string]RequiredOutput{}
	for _, r := range p.Closure.Required {
		pairs[r.Drv+"!"+r.Output] = r
	}
	if r := pairs[g.fod2.path()+"!out"]; r.Path != g.fod2Out || r.Kind != OutputFixed || !r.Present {
		t.Errorf("fixed-output pair %+v", r)
	}
	if r := pairs[g.lib.path()+"!dev"]; r.Present || r.Path != g.lib.outPath("dev") {
		t.Errorf("multi-output pair %+v", r)
	}
	if len(pairs) != len(p.Closure.Required) {
		t.Error("duplicate required pair")
	}
}

// TestPlanDeterministic: the same inputs give the same plan, byte for byte,
// whatever the map order; any input change gives another ID.
func TestPlanDeterministic(t *testing.T) {
	g := newGraph()
	var first []byte
	var id string
	for i := 0; i < 20; i++ {
		p, err := Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out"), g.lib.outPath("dev")))
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first, id = p.Encode(), p.PlanID
		} else if !bytes.Equal(first, p.Encode()) {
			t.Fatal("plans differ between runs")
		}
	}
	other := testIdentity(g)
	other.Target.TargetGeneration++
	p, err := Plan(other, g.json(t), g.store(g.top.outPath("out"), g.lib.outPath("dev")))
	if err != nil || p.PlanID == id {
		t.Errorf("generation change kept the plan ID: %v", err)
	}
	p, err = Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out")))
	if err != nil || p.PlanID == id {
		t.Errorf("a different store state kept the plan ID: %v", err)
	}
}

func TestPlanRefusals(t *testing.T) {
	g := newGraph()
	top := g.top.outPath("out")
	cases := []struct {
		name string
		mut  func(*graph, *PlanIdentity, *[]byte, *fakeStore)
		code string
	}{
		{"missing fixed-output input", func(g *graph, _ *PlanIdentity, _ *[]byte, s *fakeStore) {
			delete(s.valid, g.fodOut)
		}, RefusedNetwork},
		{"__noChroot in the build set", func(g *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			g.top.env = map[string]string{"__noChroot": "1"}
			*j = g.json(t)
		}, RefusedNetwork},
		{"recursive-nix in the build set", func(g *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			g.top.env = map[string]string{"requiredSystemFeatures": "big-parallel recursive-nix"}
			*j = g.json(t)
		}, RefusedNetwork},
		{"evaluated output differs", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) {
			id.Target.OutPath = storeDir + strings.Repeat("9", 32) + "-other"
		}, RefusedPlanMismatch},
		{"malformed JSON", func(_ *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) { *j = []byte(`{"version":4,`) }, RefusedSchema},
		{"duplicate key", func(_ *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			*j = bytes.Replace(*j, []byte(`{"derivations":`), []byte(`{"version":4,"derivations":`), 1)
		}, RefusedSchema},
		{"unknown field", func(_ *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			*j = bytes.Replace(*j, []byte(`"system":"x86_64-linux"`), []byte(`"system":"x86_64-linux","meta":1`), 1)
		}, RefusedSchema},
		{"missing dependency", func(g *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			*j = closureJSON(t, g.top, g.lib, g.tool, g.fod)
		}, RefusedSchema},
		{"floating output", func(g *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			g.tool.outputs = map[string]any{"out": map[string]any{"method": "nar", "hashAlgo": "sha256"}}
			*j = g.json(t)
		}, RefusedSchema},
		{"deferred output", func(g *graph, _ *PlanIdentity, j *[]byte, _ *fakeStore) {
			g.tool.outputs = map[string]any{"out": map[string]any{}}
			*j = g.json(t)
		}, RefusedSchema},
		{"invalid derivation path", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) {
			id.Target.DrvPath = "/nix/store/x.drv"
		}, RefusedTargetState},
		{"output path is a derivation", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) {
			id.Target.OutPath = g.top.path()
		}, RefusedTargetState},
		{"evaluation target of another node", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) {
			id.Target.EvaluationTarget = SystemTarget("hv-02")
		}, RefusedTargetState},
		{"short commit", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) { id.Target.Commit = "1234567" }, RefusedTargetState},
		{"no generation", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) { id.Target.TargetGeneration = 0 }, RefusedTargetState},
		{"no daemon invocation", func(_ *graph, id *PlanIdentity, _ *[]byte, _ *fakeStore) { id.Nix.DaemonInvocation = "" }, RefusedTargetState},
		{"fixed output path malformed", func(g *graph, _ *PlanIdentity, _ *[]byte, s *fakeStore) {
			s.fixed[g.fod.path()] = g.fod.path()
		}, RefusedSchema},
	}
	for _, c := range cases {
		gg := newGraph()
		id := testIdentity(gg)
		j := gg.json(t)
		s := gg.store(top)
		c.mut(&gg, &id, &j, s)
		p, err := Plan(id, j, s)
		if code := RefusalCode(err); code != c.code {
			t.Errorf("%s: %v (code %q), want %s", c.name, err, code, c.code)
		}
		if p != nil {
			t.Errorf("%s: a plan was returned", c.name)
		}
	}
	// A store failure is not a refusal and gives no plan.
	s := g.store(top)
	s.err = errors.New("daemon unavailable")
	if p, err := Plan(testIdentity(g), g.json(t), s); p != nil || err == nil || RefusalCode(err) != "" {
		t.Errorf("store failure: %v %v", p, err)
	}
	// An empty build set: validity of the top output only is checked.
	s = g.store()
	if p, err := Plan(testIdentity(g), g.json(t), s); err != nil || len(p.BuildSet) != 0 || len(s.checks) != 1 {
		t.Errorf("empty: %v %v", s.checks, err)
	}
}

func TestDecodePlan(t *testing.T) {
	g := newGraph()
	p, err := Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out"), g.lib.outPath("dev")))
	if err != nil {
		t.Fatal(err)
	}
	data := p.Encode()
	back, err := DecodePlan(data)
	if err != nil || !bytes.Equal(back.Encode(), data) {
		t.Fatalf("round trip: %v", err)
	}
	tamper := map[string]func([]byte) []byte{
		"build set member removed": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"buildSet":["`+g.top.path()+`",`), []byte(`"buildSet":[`), 1)
		},
		"presence flipped": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"present":true`), []byte(`"present":false`), 1)
		},
		"commit changed": func(b []byte) []byte {
			return bytes.Replace(b, []byte(strings.Repeat("1", 40)), []byte(strings.Repeat("4", 40)), 1)
		},
		"unknown field": func(b []byte) []byte { return bytes.Replace(b, []byte(`{"schema"`), []byte(`{"x":1,"schema"`), 1) },
		"duplicate key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`{"schema"`), []byte(`{"schema":"x","schema"`), 1)
		},
		"not canonical": func(b []byte) []byte { return append(append([]byte{}, b...), '\n') },
		"plan ID": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"planId":"sha256:`), []byte(`"planId":"sha256:0`), 1)
		},
		"schema version": func(b []byte) []byte {
			return bytes.Replace(b, []byte(PlanSchema), []byte("strata-host-build-plan/2"), 1)
		},
		"trailing document": func(b []byte) []byte { return append(append([]byte{}, b...), []byte(`{}`)...) },
	}
	for name, f := range tamper {
		if _, err := DecodePlan(f(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckFresh(t *testing.T) {
	g := newGraph()
	id := testIdentity(g)
	p, err := Plan(id, g.json(t), g.store(g.top.outPath("out")))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckFresh(p, id); err != nil {
		t.Fatalf("fresh plan refused: %v", err)
	}
	cases := map[string]struct {
		mut  func(*PlanIdentity)
		code string
	}{
		"new commit":           {func(i *PlanIdentity) { i.Target.Commit = strings.Repeat("5", 40) }, RefusedStale},
		"new tree":             {func(i *PlanIdentity) { i.Target.Tree = strings.Repeat("5", 40) }, RefusedStale},
		"new flake.lock":       {func(i *PlanIdentity) { i.Target.FlakeLock = strings.Repeat("5", 40) }, RefusedStale},
		"pinned":               {func(i *PlanIdentity) { i.Target.Pinned = true }, RefusedStale},
		"new generation":       {func(i *PlanIdentity) { i.Target.TargetGeneration = 8 }, RefusedStale},
		"new epoch":            {func(i *PlanIdentity) { i.Target.TargetEpoch = "e2" }, RefusedStale},
		"re-evaluated output":  {func(i *PlanIdentity) { i.Target.OutPath = storeDir + strings.Repeat("9", 32) + "-x" }, RefusedStale},
		"other node":           {func(i *PlanIdentity) { i.Target.Node = "hv-02"; i.Target.EvaluationTarget = SystemTarget("hv-02") }, RefusedStale},
		"other Nix client":     {func(i *PlanIdentity) { i.Nix.ClientVersion = "2.35.7" }, RefusedNixVersion},
		"daemon restarted":     {func(i *PlanIdentity) { i.Nix.DaemonInvocation = strings.Repeat("cd", 16) }, RefusedConfiguration},
		"invalid current form": {func(i *PlanIdentity) { i.Target.Commit = "" }, RefusedTargetState},
	}
	for name, c := range cases {
		cur := testIdentity(g)
		c.mut(&cur)
		if code := RefusalCode(CheckFresh(p, cur)); code != c.code {
			t.Errorf("%s: code %q, want %s", name, code, c.code)
		}
	}
}

func TestCheckDryRun(t *testing.T) {
	g := newGraph()
	p, err := Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out"), g.lib.outPath("dev")))
	if err != nil {
		t.Fatal(err)
	}
	two := "these 2 derivations will be built:\n  " + g.lib.path() + "\n  " + g.top.path() + "\n"
	r, err := CheckDryRun(p, []byte(two), 0)
	if err != nil || !r.MatchesPlan || r.Empty || r.PlanID != p.PlanID || r.Note != DryRunNote || len(r.WouldBuild) != 2 {
		t.Fatalf("matching dry-run: %+v %v", r, err)
	}
	empty, err := Plan(testIdentity(g), g.json(t), g.store())
	if err != nil {
		t.Fatal(err)
	}
	if r, err := CheckDryRun(empty, nil, 0); err != nil || !r.Empty || r.WouldBuild == nil {
		t.Errorf("empty dry-run: %+v %v", r, err)
	}
	for name, c := range map[string]struct {
		plan *BuildPlan
		out  string
		exit int
	}{
		"empty output for a non-empty plan":  {p, "", 0},
		"non-empty output for an empty plan": {empty, "this derivation will be built:\n  " + g.top.path() + "\n", 0},
		"an unplanned derivation":            {p, "these 3 derivations will be built:\n  " + g.lib.path() + "\n  " + g.top.path() + "\n  " + g.tool.path() + "\n", 0},
		"a planned derivation missing":       {p, "this derivation will be built:\n  " + g.top.path() + "\n", 0},
		"substitution":                       {p, two + "these 1 paths will be fetched (1 MiB download):\n  " + g.fodOut + "\n", 0},
		"whitespace only":                    {empty, "\n", 0},
		"truncated":                          {p, strings.TrimSuffix(two, "\n"), 0},
		"non-zero exit":                      {p, two, 1},
		"warning":                            {p, "warning: ignoring untrusted substituter\n" + two, 0},
	} {
		if _, err := CheckDryRun(c.plan, []byte(c.out), c.exit); RefusalCode(err) != RefusedPlanMismatch {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestN46UnsafeFeatures: a build-set derivation with __noChroot or
// requiring recursive-nix is refused refused-network, read exactly as the
// pinned Nix reads them ([C] libstore/derivation-options.cc:36-68, 349-354):
// structured attrs when present (a boolean; an array of strings), else env
// ("1"; tokens split on " \t\n\r"). Malformed values are refused-schema.
// The refusal comes from Plan, so no plan exists: nothing can be rooted,
// dry-run or built from it. A feature on a derivation that is not built
// (its outputs present) is not executed and is not refused.
func TestN46UnsafeFeatures(t *testing.T) {
	cases := []struct {
		name       string
		env        map[string]string
		structured map[string]any
		code       string // "" = planned
	}{
		{"normal derivation", nil, nil, ""},
		{"env __noChroot = 1", map[string]string{"__noChroot": "1"}, nil, RefusedNetwork},
		{"env __noChroot = true (not Nix's true)", map[string]string{"__noChroot": "true"}, nil, ""},
		{"env __noChroot empty", map[string]string{"__noChroot": ""}, nil, ""},
		{"structured __noChroot true", nil, map[string]any{"__noChroot": true}, RefusedNetwork},
		{"structured __noChroot false", nil, map[string]any{"__noChroot": false}, ""},
		{"structured __noChroot string", nil, map[string]any{"__noChroot": "1"}, RefusedSchema},
		{"structured __noChroot number", nil, map[string]any{"__noChroot": 1}, RefusedSchema},
		{"structured ignores env __noChroot", map[string]string{"__noChroot": "1"}, map[string]any{}, ""},
		{"env recursive-nix", map[string]string{"requiredSystemFeatures": "kvm recursive-nix"}, nil, RefusedNetwork},
		{"env recursive-nix tab-separated", map[string]string{"requiredSystemFeatures": "kvm\trecursive-nix\n"}, nil, RefusedNetwork},
		{"env recursive-nix as part of a token", map[string]string{"requiredSystemFeatures": "recursive-nixx no-recursive-nix"}, nil, ""},
		{"env vertical tab is not a separator", map[string]string{"requiredSystemFeatures": "recursive-nix\vkvm"}, nil, ""},
		{"structured recursive-nix", nil, map[string]any{"requiredSystemFeatures": []string{"recursive-nix"}}, RefusedNetwork},
		{"structured features not an array", nil, map[string]any{"requiredSystemFeatures": "recursive-nix"}, RefusedSchema},
		{"structured feature not a string", nil, map[string]any{"requiredSystemFeatures": []any{1}}, RefusedSchema},
		{"both features", map[string]string{"__noChroot": "1", "requiredSystemFeatures": "recursive-nix"}, nil, RefusedNetwork},
		{"both features, structured", nil, map[string]any{"__noChroot": true, "requiredSystemFeatures": []string{"recursive-nix"}}, RefusedNetwork},
	}
	for _, c := range cases {
		var errs []string
		for i := 0; i < 3; i++ { // deterministic: the same refusal every time
			g := newGraph()
			g.tool.env, g.tool.structured = c.env, c.structured
			s := g.store(g.top.outPath("out"), g.tool.outPath("out")) // tool is in B
			p, err := Plan(testIdentity(g), g.json(t), s)
			if code := RefusalCode(err); code != c.code {
				t.Errorf("%s: code %q (%v), want %q", c.name, code, err, c.code)
			}
			if (p == nil) != (c.code != "") {
				t.Errorf("%s: plan %v with code %q", c.name, p != nil, c.code)
			}
			if err != nil {
				errs = append(errs, err.Error())
			}
		}
		if len(errs) == 3 && (errs[0] != errs[1] || errs[1] != errs[2]) {
			t.Errorf("%s: refusal not deterministic: %q", c.name, errs)
		}
	}
	// Both features: __noChroot is reported (checked first).
	g := newGraph()
	g.tool.env = map[string]string{"__noChroot": "1", "requiredSystemFeatures": "recursive-nix"}
	_, err := Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out"), g.tool.outPath("out")))
	if err == nil || !strings.Contains(err.Error(), "__noChroot") {
		t.Errorf("both features: %v", err)
	}
	// Not in B (its output is present): not executed, not refused.
	g = newGraph()
	g.tool.env = map[string]string{"__noChroot": "1", "requiredSystemFeatures": "recursive-nix"}
	if p, err := Plan(testIdentity(g), g.json(t), g.store(g.top.outPath("out"))); err != nil || len(p.BuildSet) != 1 {
		t.Errorf("present derivation with unsafe features: %v", err)
	}
}

// TestN48Provenance: a plan exists only for an evaluation produced by the
// verified planning client, identified by its resolved store executable,
// not by a version string; missing or malformed provenance is refused; a
// plan can't be re-bound to another client.
func TestN48Provenance(t *testing.T) {
	g := newGraph()
	plan := func(mut func(*PlanIdentity)) (*BuildPlan, error) {
		id := testIdentity(g)
		mut(&id)
		return Plan(id, g.json(t), g.store(g.top.outPath("out")))
	}
	if p, err := plan(func(*PlanIdentity) {}); err != nil || p.Identity.Target.EvaluationClient != verifiedClient {
		t.Fatalf("same client refused: %v", err)
	}
	cases := map[string]struct {
		mut  func(*PlanIdentity)
		code string
	}{
		"same version, other executable":  {func(i *PlanIdentity) { i.Target.EvaluationClient = otherClient }, RefusedNixVersion},
		"planning client changed instead": {func(i *PlanIdentity) { i.Nix.ClientBinary = otherClient }, RefusedNixVersion},
		"missing":                         {func(i *PlanIdentity) { i.Target.EvaluationClient = "" }, RefusedTargetState},
		"not in the store":                {func(i *PlanIdentity) { i.Target.EvaluationClient = "/usr/bin/nix" }, RefusedTargetState},
		"a link, not resolved":            {func(i *PlanIdentity) { i.Target.EvaluationClient = "/run/current-system/sw/bin/nix" }, RefusedTargetState},
		"not a nix binary": {func(i *PlanIdentity) {
			i.Target.EvaluationClient = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix-store"
		}, RefusedTargetState},
		"relative components": {func(i *PlanIdentity) {
			i.Target.EvaluationClient = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/../bin/nix"
		}, RefusedTargetState},
	}
	for name, c := range cases {
		if p, err := plan(c.mut); p != nil || RefusalCode(err) != c.code {
			t.Errorf("%s: plan %v, %v (want %s)", name, p != nil, err, c.code)
		}
	}
	// Freshness: the current evaluation's client is part of the target.
	p, _ := plan(func(*PlanIdentity) {})
	cur := testIdentity(g)
	cur.Target.EvaluationClient = otherClient
	if code := RefusalCode(CheckFresh(p, cur)); code != RefusedNixVersion {
		t.Errorf("current evaluation by another client: %q", code)
	}
	cur = testIdentity(g)
	cur.Target.EvaluationClient, cur.Nix.ClientBinary = otherClient, otherClient
	if code := RefusalCode(CheckFresh(p, cur)); code != RefusedStale {
		t.Errorf("re-evaluated and re-verified with another client: %q (the plan must not be re-bound)", code)
	}
	// A decoded plan whose evaluation client was rewritten is invalid.
	data := bytes.Replace(p.Encode(), []byte(`"evaluationClient":"`+verifiedClient), []byte(`"evaluationClient":"`+otherClient), 1)
	if _, err := DecodePlan(data); err == nil {
		t.Error("plan with rewritten provenance decoded")
	}
}
