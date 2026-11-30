package hostbuild

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Host build planner and closure metadata (§3, §5.1, §5.2; stage 5b-4).
//
// Plan is pure: the caller supplies the raw `derivation show --recursive`
// output (§2.2 row 3) and a StoreView answering validity and fixed-output
// path questions (row 4), both through internal/nixexec. Plan realizes
// nothing, registers no root and changes nothing: it decides. The plan is
// bound to an immutable identity (PlanIdentity); its ID is the SHA-256 of
// its canonical JSON, so any change to the inputs or the result is a
// different plan. Presence observed while planning is a fact at that time
// only: the build workflow roots the frontier, re-plans and dry-runs
// before building (§5.4), and the dry-run here (CheckDryRun) is evidence
// about the plan, never evidence that anything was built.

// Schemas.
const (
	PlanSchema    = "strata-host-build-plan/1"
	ClosureSchema = "strata-host-build-closure/1"
	DryRunSchema  = "strata-host-build-dry-run/1"
)

// RefusalError is a refusal (§13.1): Code is one of RefusalCodes().
type RefusalError struct {
	Code   string
	Reason string
}

func (e *RefusalError) Error() string { return e.Code + ": " + e.Reason }

func refuse(code, format string, a ...any) error {
	return &RefusalError{Code: code, Reason: fmt.Sprintf(format, a...)}
}

// RefusalCode returns the refusal code of err, or "" if it is not a
// refusal (an operational failure: nothing is concluded from it).
func RefusalCode(err error) string {
	var r *RefusalError
	switch {
	case errors.As(err, &r):
		return r.Code
	case errors.Is(err, ErrSchema):
		return RefusedSchema
	}
	return ""
}

// TargetIdentity is what the evaluated target is (§3): the source, the
// node and attribute evaluated, the controller's target epoch and
// generation, and the evaluated derivation and output. The controller
// provides it (PR 5a evaluation; the epoch and generation from 5b-7's
// target state); the planner validates its form and verifies only the
// relation between DrvPath and OutPath.
type TargetIdentity struct {
	Repository       string `json:"repository"`
	Branch           string `json:"branch"`
	Pinned           bool   `json:"pinned"`
	Commit           string `json:"commit"`
	Tree             string `json:"tree"`
	FlakeLock        string `json:"flakeLock"`
	Node             string `json:"node"`
	EvaluationTarget string `json:"evaluationTarget"`
	TargetEpoch      string `json:"targetEpoch"`
	TargetGeneration uint64 `json:"targetGeneration"`
	DrvPath          string `json:"drvPath"`
	OutPath          string `json:"outPath"`
	// EvaluationClient is the provenance of DrvPath and OutPath (N48): the
	// resolved Nix executable that produced the evaluation, as recorded by
	// the evaluator (nixexec.Result.Client), never re-derived later. It
	// must be a store client and equal the verified planning client
	// (NixContext.ClientBinary).
	EvaluationClient string `json:"evaluationClient"`
}

// NixContext is the Nix the plan was made with: the verified client (§5.3
// guard 6) and the daemon instance of the verified attestation (§10.5).
type NixContext struct {
	ClientVersion    string `json:"clientVersion"`
	ClientBinary     string `json:"clientBinary"`
	DaemonInvocation string `json:"daemonInvocation"`
}

// PlanIdentity is everything a plan is bound to.
type PlanIdentity struct {
	Target TargetIdentity `json:"target"`
	Nix    NixContext     `json:"nix"`
}

var (
	gitIDPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	nodeIDPattern     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	epochPattern      = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	invocationPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	versionPattern    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	// clientPattern: the resolved Nix client, a package's bin/nix (§5.3
	// guard 6).
	clientPattern = regexp.MustCompile(`^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-[0-9A-Za-z+._?=-]+/bin/nix$`)
)

// SystemTarget is the evaluation target of node's system.
func SystemTarget(node string) string {
	return `nixosConfigurations."` + node + `".config.system.build.toplevel`
}

func printable(s string) bool {
	if s == "" || len(s) > 1024 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Validate checks the form of every field. It doesn't consult anything.
func (id PlanIdentity) Validate() error {
	t, n := id.Target, id.Nix
	bad := func(field string, v any) error {
		return refuse(RefusedTargetState, "plan identity: invalid %s %q", field, v)
	}
	switch {
	case !printable(t.Repository):
		return bad("repository", t.Repository)
	case !printable(t.Branch):
		return bad("branch", t.Branch)
	case !gitIDPattern.MatchString(t.Commit):
		return bad("commit", t.Commit)
	case !gitIDPattern.MatchString(t.Tree):
		return bad("tree", t.Tree)
	case !gitIDPattern.MatchString(t.FlakeLock):
		return bad("flakeLock", t.FlakeLock)
	case !nodeIDPattern.MatchString(t.Node):
		return bad("node", t.Node)
	case t.EvaluationTarget != SystemTarget(t.Node):
		return bad("evaluationTarget", t.EvaluationTarget)
	case !epochPattern.MatchString(t.TargetEpoch):
		return bad("targetEpoch", t.TargetEpoch)
	case t.TargetGeneration == 0:
		return bad("targetGeneration", t.TargetGeneration)
	case !ValidStorePath(t.DrvPath) || !strings.HasSuffix(t.DrvPath, ".drv"):
		return bad("drvPath", t.DrvPath)
	case !validOutputPath(t.OutPath):
		return bad("outPath", t.OutPath)
	case !clientPattern.MatchString(t.EvaluationClient):
		return bad("evaluationClient (missing, or not a store Nix client)", t.EvaluationClient)
	case !versionPattern.MatchString(n.ClientVersion):
		return bad("clientVersion", n.ClientVersion)
	case !clientPattern.MatchString(n.ClientBinary):
		return bad("clientBinary", n.ClientBinary)
	case !invocationPattern.MatchString(n.DaemonInvocation):
		return bad("daemonInvocation", n.DaemonInvocation)
	}
	return nil
}

// StoreView answers the planner's store questions (§2.2 row 4, through
// nixexec). Errors are operational failures, never refusals.
type StoreView interface {
	// Valid reports whether path is valid in the store.
	Valid(path string) (bool, error)
	// FixedOutputPath returns the output path of a fixed-output
	// derivation (`nix-store --query --outputs`).
	FixedOutputPath(drv string) (string, error)
}

// RequiredOutput is one required (derivation, output) pair (§5.1).
type RequiredOutput struct {
	Drv     string `json:"drv"`
	Output  string `json:"output"`
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Present bool   `json:"present"`
}

// ClosureOutput is one output of a build-set derivation.
type ClosureOutput struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Method string `json:"method,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

// InputDrv is an input derivation and the outputs used.
type InputDrv struct {
	Drv     string   `json:"drv"`
	Outputs []string `json:"outputs"`
}

// ClosureDerivation describes one derivation of the build set B: what the
// build stage needs to know about it, exactly as the strict decoder read
// it.
type ClosureDerivation struct {
	Drv                    string          `json:"drv"`
	Name                   string          `json:"name"`
	System                 string          `json:"system"`
	Outputs                []ClosureOutput `json:"outputs"`
	InputDrvs              []InputDrv      `json:"inputDrvs"`
	InputSrcs              []string        `json:"inputSrcs"`
	RequiredSystemFeatures []string        `json:"requiredSystemFeatures"`
}

// ClosureMetadata is the closure metadata of a plan: the provenance of the
// derivation JSON (its SHA-256 and size), every required (derivation,
// output) pair with its path and presence at planning time, and every
// derivation of B with its outputs and inputs. It is part of the plan and
// covered by the plan ID; it is not a GC root and doesn't make anything
// valid or protected.
type ClosureMetadata struct {
	Schema        string              `json:"schema"`
	Top           string              `json:"top"`
	ClosureSha256 string              `json:"closureSha256"`
	ClosureSize   int                 `json:"closureSize"`
	Required      []RequiredOutput    `json:"required"`
	BuildSet      []ClosureDerivation `json:"buildSet"`
}

// Statement is one line of a plan's explanation, with its basis.
type Statement struct {
	Statement string `json:"statement"`
	Basis     string `json:"basis"`
}

// BuildPlan is an immutable host build plan.
type BuildPlan struct {
	Schema   string          `json:"schema"`
	PlanID   string          `json:"planId"`
	Identity PlanIdentity    `json:"identity"`
	Closure  ClosureMetadata `json:"closure"`
	// BuildSet is B: the derivations the build would execute, sorted;
	// empty (not absent) when nothing is to be built.
	BuildSet []string `json:"buildSet"`
	// Frontier is F (§5.2): the paths the build workflow must root.
	Frontier []string `json:"frontier"`
	// Verified are facts established by the planner's own operations.
	Verified []Statement `json:"verified"`
	// Inferred are risks the planner infers; they are not facts.
	Inferred []Statement `json:"inferred"`
	// Advisory is controller-provided information the plan is bound to but
	// the planner did not verify.
	Advisory []Statement `json:"advisory"`
}

// Plan computes the plan of id from the raw closure JSON of
// id.Target.DrvPath (§5.1, §5.2). Refusals are RefusalErrors (or the
// decoder's refused-schema); a StoreView failure is returned as is.
func Plan(id PlanIdentity, closureJSON []byte, store StoreView) (*BuildPlan, error) {
	if err := id.Validate(); err != nil {
		return nil, err
	}
	if err := CheckProvenance(id); err != nil {
		return nil, err
	}
	top := id.Target.DrvPath
	c, err := DecodeClosure(closureJSON, top)
	if err != nil {
		return nil, err
	}
	topDrv := c.Derivations[top]
	if o, ok := topDrv.Outputs["out"]; !ok || o.Kind != OutputInputAddressed || o.Path != id.Target.OutPath {
		return nil, refuse(RefusedPlanMismatch, "%s's output out is not the evaluated output %s", top, id.Target.OutPath)
	}

	type key struct{ drv, out string }
	seen := map[key]bool{}
	queue := []key{{top, "out"}}
	inB := map[string]bool{}
	fixedPaths := map[string]string{}
	var required []RequiredOutput
	fixedCount := 0
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		d := c.Derivations[k.drv] // present: DecodeClosure checked the closure
		o := d.Outputs[k.out]     // present: DecodeClosure checked every used output
		p := o.Path
		if o.Kind == OutputFixed {
			if p, err = fixedOutputPath(store, fixedPaths, k.drv); err != nil {
				return nil, err
			}
			fixedCount++
		}
		valid, err := store.Valid(p)
		if err != nil {
			return nil, fmt.Errorf("checking %s: %w", p, err)
		}
		required = append(required, RequiredOutput{Drv: k.drv, Output: k.out, Path: p, Kind: o.Kind, Present: valid})
		if valid || inB[k.drv] {
			continue
		}
		if err := buildable(d); err != nil {
			return nil, err
		}
		inB[k.drv] = true
		ins := make([]string, 0, len(d.InputDrvs))
		for in := range d.InputDrvs {
			ins = append(ins, in)
		}
		sort.Strings(ins)
		for _, in := range ins {
			for _, out := range d.InputDrvs[in] {
				queue = append(queue, key{in, out})
			}
		}
	}

	plan := &BuildPlan{
		Schema:   PlanSchema,
		Identity: id,
		Closure: ClosureMetadata{
			Schema:        ClosureSchema,
			Top:           top,
			ClosureSha256: sha256Hex(closureJSON),
			ClosureSize:   len(c.Derivations),
			Required:      required,
			BuildSet:      []ClosureDerivation{},
		},
		BuildSet: []string{},
		Frontier: []string{top},
	}
	sort.Slice(plan.Closure.Required, func(i, j int) bool {
		a, b := plan.Closure.Required[i], plan.Closure.Required[j]
		return a.Drv < b.Drv || (a.Drv == b.Drv && a.Output < b.Output)
	})
	for drv := range inB {
		// Coverage (§5.2): every derivation of B, and so its inputs.srcs,
		// is in the top-level derivation's closure, which its root keeps.
		if _, ok := c.Derivations[drv]; !ok {
			return nil, refuse(RefusedInputUnprotected, "%s is not in the closure of %s", drv, top)
		}
		plan.BuildSet = append(plan.BuildSet, drv)
		plan.Closure.BuildSet = append(plan.Closure.BuildSet, describe(c.Derivations[drv], fixedPaths))
	}
	sort.Strings(plan.BuildSet)
	sort.Slice(plan.Closure.BuildSet, func(i, j int) bool { return plan.Closure.BuildSet[i].Drv < plan.Closure.BuildSet[j].Drv })
	present := 0
	for _, r := range plan.Closure.Required {
		if r.Present {
			present++
			plan.Frontier = append(plan.Frontier, r.Path)
		}
	}
	plan.Frontier = sortedUnique(plan.Frontier)
	plan.explain(fixedCount, present)
	plan.PlanID = plan.computeID()
	return plan, nil
}

// CheckProvenance is N48: the evaluation the plan depends on must have been
// produced by the verified client the plan names. Identity is the resolved
// executable path in the store (immutable content), not a version string.
func CheckProvenance(id PlanIdentity) error {
	if id.Target.EvaluationClient != id.Nix.ClientBinary {
		return refuse(RefusedNixVersion, "the evaluation was produced by Nix client %s, not the verified planning client %s; evaluate again with the verified client",
			id.Target.EvaluationClient, id.Nix.ClientBinary)
	}
	return nil
}

func fixedOutputPath(store StoreView, cache map[string]string, drv string) (string, error) {
	if p, ok := cache[drv]; ok {
		return p, nil
	}
	p, err := store.FixedOutputPath(drv)
	if err != nil {
		return "", fmt.Errorf("output path of %s: %w", drv, err)
	}
	if !validOutputPath(p) {
		return "", refuse(RefusedSchema, "fixed output of %s: %q is not an output path", drv, p)
	}
	cache[drv] = p
	return p, nil
}

// buildable: a derivation may join B only if it is input-addressed (a
// missing fixed-output derivation would have to run: refused-network),
// has no __noChroot and doesn't require recursive-nix (N46: both would
// give the builder more than the sandbox's network namespace).
func buildable(d *Derivation) error {
	for _, o := range d.Outputs {
		if o.Kind == OutputFixed {
			return refuse(RefusedNetwork, "fixed-output derivation %s is missing and would have to run", d.Path)
		}
		if o.Kind != OutputInputAddressed {
			return refuse(RefusedSchema, "%s has %s outputs", d.Path, o.Kind)
		}
	}
	if d.NoChroot {
		return refuse(RefusedNetwork, "%s would be built with __noChroot", d.Path)
	}
	for _, f := range d.RequiredSystemFeatures {
		if f == "recursive-nix" {
			return refuse(RefusedNetwork, "%s requires recursive-nix", d.Path)
		}
	}
	return nil
}

func describe(d *Derivation, fixed map[string]string) ClosureDerivation {
	cd := ClosureDerivation{
		Drv: d.Path, Name: d.Name, System: d.System,
		Outputs: []ClosureOutput{}, InputDrvs: []InputDrv{},
		InputSrcs:              append([]string{}, d.InputSrcs...),
		RequiredSystemFeatures: append([]string{}, d.RequiredSystemFeatures...),
	}
	for name, o := range d.Outputs {
		p := o.Path
		if o.Kind == OutputFixed {
			p = fixed[d.Path]
		}
		cd.Outputs = append(cd.Outputs, ClosureOutput{Name: name, Kind: o.Kind, Path: p, Method: o.Method, Hash: o.Hash})
	}
	sort.Slice(cd.Outputs, func(i, j int) bool { return cd.Outputs[i].Name < cd.Outputs[j].Name })
	for in, outs := range d.InputDrvs {
		cd.InputDrvs = append(cd.InputDrvs, InputDrv{Drv: in, Outputs: append([]string{}, outs...)})
	}
	sort.Slice(cd.InputDrvs, func(i, j int) bool { return cd.InputDrvs[i].Drv < cd.InputDrvs[j].Drv })
	sort.Strings(cd.InputSrcs)
	return cd
}

func (p *BuildPlan) explain(fixedCount, present int) {
	t := p.Identity.Target
	p.Verified = []Statement{
		{fmt.Sprintf("the closure of %s has %d derivations and passed the strict schema; no floating, deferred or impure outputs",
			t.DrvPath, p.Closure.ClosureSize), "nix derivation show --recursive (§2.2 row 3), hostbuild.DecodeClosure"},
		{fmt.Sprintf("%s's output out is the evaluated output %s", t.DrvPath, t.OutPath), "the derivation JSON"},
		{
			"the evaluation was produced by the verified planning client " + t.EvaluationClient,
			"the evaluator's recorded executable (N48) equals the guard 6 client",
		},
		{fmt.Sprintf("%d required outputs: %d valid, %d not valid, at planning time",
			len(p.Closure.Required), present, len(p.Closure.Required)-present), "nix-store --check-validity (§2.2 row 4)"},
		{
			fmt.Sprintf("build set: %d derivations, all input-addressed, none with __noChroot or recursive-nix", len(p.BuildSet)),
			"the planner's per-output rule (§5.1)",
		},
	}
	if fixedCount > 0 {
		p.Verified = append(p.Verified, Statement{
			fmt.Sprintf("%d fixed-output paths are valid and are relied on, not executed", fixedCount),
			"nix-store --query --outputs and --check-validity (§2.2 row 4); T-FOD-present (§7)",
		})
	}
	p.Inferred = []Statement{}
	if len(p.BuildSet) == 0 {
		p.Inferred = append(p.Inferred, Statement{
			"nothing would be built: the evaluated output was valid when planned",
			"validity can change before the build; the build workflow re-plans and dry-runs after rooting (§5.4)",
		})
	} else {
		p.Inferred = append(p.Inferred, Statement{
			fmt.Sprintf("a build would run %d builders, isolated by the sandbox's network namespace, not by physical disconnection", len(p.BuildSet)),
			"§7",
		})
	}
	if present > 0 {
		p.Inferred = append(p.Inferred, Statement{
			fmt.Sprintf("%d present paths could be collected before they are rooted", present),
			"they are rooted, re-verified and re-planned before a build (§5.4 steps 3–4)",
		})
	}
	features := map[string]bool{}
	for _, d := range p.Closure.BuildSet {
		for _, f := range d.RequiredSystemFeatures {
			features[f] = true
		}
	}
	if len(features) > 0 {
		p.Inferred = append(p.Inferred, Statement{
			"the build requires system features " + strings.Join(sortedUnique(keys(features)), ", "),
			"requiredSystemFeatures of the build set",
		})
	}
	p.Advisory = []Statement{
		{
			fmt.Sprintf("source: %s %s at %s (tree %s, flake.lock %s)", t.Repository, t.Branch, t.Commit, t.Tree, t.FlakeLock),
			"controller-provided (PR 5a evaluation); re-verified by the final check (§3), not by the planner",
		},
		{
			fmt.Sprintf("target epoch %s, generation %d", t.TargetEpoch, t.TargetGeneration),
			"controller-provided; checked against the current target before any use (CheckFresh)",
		},
		{
			"daemon invocation " + p.Identity.Nix.DaemonInvocation,
			"from the verified attestation (§10.5); checked against the current one before any use",
		},
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func sortedUnique(s []string) []string {
	sort.Strings(s)
	return compactStrings(s)
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// canonical is the plan's canonical JSON with PlanID empty: fixed field
// order, sorted lists, no maps, no indentation.
func (p *BuildPlan) canonical() []byte {
	c := *p
	c.PlanID = ""
	b, err := json.Marshal(&c)
	if err != nil {
		panic(fmt.Sprintf("hostbuild: encoding a plan: %v", err)) // only strings, bools and integers
	}
	return b
}

func (p *BuildPlan) computeID() string { return "sha256:" + sha256Hex(p.canonical()) }

// Encode returns the plan's canonical JSON (the form DecodePlan accepts).
func (p *BuildPlan) Encode() []byte {
	b, err := json.Marshal(p)
	if err != nil {
		panic(fmt.Sprintf("hostbuild: encoding a plan: %v", err))
	}
	return b
}

// ErrPlan is a plan document that is not a valid, canonical plan.
var ErrPlan = errors.New("invalid build plan")

// DecodePlan reads a plan strictly: no duplicate keys, no unknown fields,
// exactly the canonical encoding, a matching plan ID and a consistent
// content (VerifyPlan).
func DecodePlan(data []byte) (*BuildPlan, error) {
	if _, err := strictDecode(data); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p BuildPlan
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	if !bytes.Equal(p.Encode(), data) {
		return nil, fmt.Errorf("%w: not in canonical form", ErrPlan)
	}
	if err := VerifyPlan(&p); err != nil {
		return nil, err
	}
	return &p, nil
}

// VerifyPlan checks a plan's schema, identity form, ID and internal
// consistency: B equals the closure metadata's build set; the required
// pairs are unique and sorted; every derivation of B has a required,
// absent output; the frontier is exactly the top-level derivation and the
// present required outputs.
func VerifyPlan(p *BuildPlan) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrPlan, fmt.Sprintf(format, a...))
	}
	if p.Schema != PlanSchema || p.Closure.Schema != ClosureSchema {
		return bad("schema %q / %q", p.Schema, p.Closure.Schema)
	}
	if err := p.Identity.Validate(); err != nil {
		return bad("%v", err)
	}
	if err := CheckProvenance(p.Identity); err != nil {
		return bad("%v", err)
	}
	if p.PlanID != p.computeID() {
		return bad("plan ID does not match its content")
	}
	if p.Closure.Top != p.Identity.Target.DrvPath {
		return bad("closure top %s is not the planned derivation", p.Closure.Top)
	}
	if p.BuildSet == nil || p.Frontier == nil || p.Closure.BuildSet == nil || p.Closure.Required == nil {
		return bad("missing list")
	}
	absent := map[string]bool{}
	frontier := []string{p.Identity.Target.DrvPath}
	for i, r := range p.Closure.Required {
		if i > 0 {
			prev := p.Closure.Required[i-1]
			if prev.Drv > r.Drv || (prev.Drv == r.Drv && prev.Output >= r.Output) {
				return bad("required outputs not sorted or duplicated at %s!%s", r.Drv, r.Output)
			}
		}
		if !ValidStorePath(r.Drv) || !strings.HasSuffix(r.Drv, ".drv") || !validOutputPath(r.Path) {
			return bad("required output %s!%s → %s", r.Drv, r.Output, r.Path)
		}
		if r.Present {
			frontier = append(frontier, r.Path)
		} else {
			absent[r.Drv] = true
		}
	}
	if len(p.Closure.Required) == 0 || p.Closure.Required[0].Drv == "" {
		return bad("no required outputs")
	}
	if !equalStrings(sortedUnique(frontier), p.Frontier) {
		return bad("frontier is not the top-level derivation and the present required outputs")
	}
	if len(p.Closure.BuildSet) != len(p.BuildSet) {
		return bad("build set and closure metadata differ")
	}
	for i, d := range p.Closure.BuildSet {
		if d.Drv != p.BuildSet[i] || (i > 0 && p.BuildSet[i-1] >= d.Drv) {
			return bad("build set not sorted, duplicated or different from the closure metadata at %s", d.Drv)
		}
		if !absent[d.Drv] {
			return bad("%s is in the build set without an absent required output", d.Drv)
		}
		delete(absent, d.Drv)
	}
	if len(absent) != 0 {
		return bad("derivations with absent required outputs are not in the build set: %v", sortedUnique(keys(absent)))
	}
	return nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// CheckFresh compares a plan's identity with the current one (§3, §4.1 of
// the 5b-4 scope): any target difference is `stale` (the plan is never
// re-targeted: re-evaluation gives a new identity and a new plan); a
// different verified Nix client is `refused-nix-version`; a different
// daemon invocation is `refused-configuration` (a daemon restart, §10.5).
func CheckFresh(p *BuildPlan, current PlanIdentity) error {
	if err := current.Validate(); err != nil {
		return err
	}
	pt, ct := p.Identity.Target, current.Target
	var moved []string
	for _, f := range []struct {
		name string
		a, b any
	}{
		{"repository", pt.Repository, ct.Repository},
		{"branch", pt.Branch, ct.Branch},
		{"pinned", pt.Pinned, ct.Pinned},
		{"commit", pt.Commit, ct.Commit},
		{"tree", pt.Tree, ct.Tree},
		{"flakeLock", pt.FlakeLock, ct.FlakeLock},
		{"node", pt.Node, ct.Node},
		{"evaluationTarget", pt.EvaluationTarget, ct.EvaluationTarget},
		{"targetEpoch", pt.TargetEpoch, ct.TargetEpoch},
		{"targetGeneration", pt.TargetGeneration, ct.TargetGeneration},
		{"drvPath", pt.DrvPath, ct.DrvPath},
		{"outPath", pt.OutPath, ct.OutPath},
		{"evaluationClient", pt.EvaluationClient, ct.EvaluationClient},
	} {
		if f.a != f.b {
			moved = append(moved, fmt.Sprintf("%s %v → %v", f.name, f.a, f.b))
		}
	}
	if err := CheckProvenance(current); err != nil {
		return err
	}
	switch {
	case len(moved) > 0:
		return refuse(RefusedStale, "the plan's target is not the current one: %s", strings.Join(moved, "; "))
	case p.Identity.Nix.ClientVersion != current.Nix.ClientVersion || p.Identity.Nix.ClientBinary != current.Nix.ClientBinary:
		return refuse(RefusedNixVersion, "the Nix client changed since planning")
	case p.Identity.Nix.DaemonInvocation != current.Nix.DaemonInvocation:
		return refuse(RefusedConfiguration, "the nix-daemon instance changed since planning (%s → %s)",
			p.Identity.Nix.DaemonInvocation, current.Nix.DaemonInvocation)
	}
	return nil
}

// DryRunReport is the result of a dry-run of a plan: evidence about what
// the build would attempt. It is not evidence that anything ran or was
// built, and it never makes a build succeed.
type DryRunReport struct {
	Schema       string   `json:"schema"`
	PlanID       string   `json:"planId"`
	WouldBuild   []string `json:"wouldBuild"`
	Empty        bool     `json:"empty"`
	MatchesPlan  bool     `json:"matchesPlan"`
	OutputSha256 string   `json:"outputSha256"`
	Note         string   `json:"note"`
}

// DryRunNote is stated with every dry-run result.
const DryRunNote = "dry-run: nothing was built, realized, rooted or activated; this is what the build would attempt"

// CheckDryRun checks the dry-run's combined output and exit status against
// the plan (§5.5): it must parse (ParseDryRun: empty is a valid, empty
// build set) and equal B exactly; otherwise refused-plan-mismatch.
func CheckDryRun(p *BuildPlan, output []byte, exit int) (*DryRunReport, error) {
	set, err := ParseDryRun(output, exit)
	if err != nil {
		return nil, refuse(RefusedPlanMismatch, "%v", err)
	}
	if !SameSet(set, p.BuildSet) {
		extra, missing := setDiff(set, p.BuildSet), setDiff(p.BuildSet, set)
		return nil, refuse(RefusedPlanMismatch, "the dry-run build set differs from the plan: would also build %v; would not build %v", extra, missing)
	}
	return &DryRunReport{
		Schema: DryRunSchema, PlanID: p.PlanID, WouldBuild: set, Empty: len(set) == 0, MatchesPlan: true,
		OutputSha256: sha256Hex(output), Note: DryRunNote,
	}, nil
}

func setDiff(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	out := []string{}
	for _, x := range a {
		if !in[x] {
			out = append(out, x)
		}
	}
	return out
}
