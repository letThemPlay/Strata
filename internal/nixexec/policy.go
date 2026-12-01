package nixexec

import (
	"errors"
	"fmt"
	"sort"
)

// Op is an approved Nix operation: one row of the §2.2 table. Every Nix
// process this package starts is one of these operations, run through its
// policy. Callers choose an operation, never an executable or free
// arguments.
type Op string

// The approved operations (§2.2 rows).
const (
	OpEvalIR       Op = "eval-ir"            // row 1
	OpEvalSystem   Op = "eval-system"        // row 2
	OpClosure      Op = "derivation-closure" // row 3
	OpValidity     Op = "check-validity"     // row 4
	OpQueryOutputs Op = "query-outputs"      // row 4
	OpDryRun       Op = "dry-run"            // row 5
	OpRegisterRoot Op = "register-root"      // row 6
	OpQueryRoots   Op = "query-roots"        // row 7
	OpStoreInfo    Op = "store-info"         // row 8
	OpRealize      Op = "realization"        // row 9: not offered (stage 5b-6)
)

// Policy is what an operation may do. There are no defaults: an operation
// without an entry is not run (ErrUnknownOp), and every field is stated
// for every entry.
type Policy struct {
	// Row is the §2.2 row.
	Row int
	// Offered: this package provides the operation. Row 9 (realization)
	// is offered only through the start gate (StartRealization).
	Offered bool
	// Gate is the nixGate mode the operation runs under. For the
	// evaluation rows the controller holds it for the whole request to the
	// evaluation service (RemoteEvaluator), which runs the process.
	Gate Mode
	// VersionGuard: §5.3 guard 6 (verified client version and resolved
	// binary) is required before the process starts.
	VersionGuard bool
	// Attestation states when the daemon attestation (§10.5) must have been
	// verified for the operation's result to be used.
	Attestation string
	// What the operation may do.
	Evaluates           bool // evaluates Nix expressions
	WritesDerivations   bool // writes .drv files to the store (instantiation)
	InspectsDerivations bool // reads .drv files
	DryRun              bool // computes what a realization would build
	RegistersRoots      bool // creates a GC root
	StartsBuilders      bool // may start a builder
	Substitutes         bool // may substitute paths from binary caches
	FetchesFixedOutputs bool // may run a fixed-output derivation
	// Monitor is the output contract that is checked.
	Monitor string
	// Unexpected is what any other output or activity causes.
	Unexpected string
}

const (
	attestNone     = "not required: the result does not depend on the daemon's settings"
	attestPlanning = "required in PLANNING (§10.5); the plan binds the attestation's InvocationID"
	attestBuild    = "required before the client starts and after it exits (§10.5, §2.1)"
)

// Policies returns the policy of every approved operation.
func Policies() map[Op]Policy {
	return map[Op]Policy{
		OpEvalIR: {
			Row: 1, Offered: true, Gate: Shared, VersionGuard: false, Attestation: attestNone,
			Evaluates: true,
			Monitor:   "stdout: the IR JSON (bounded, parsed by internal/ir); stderr: Nix's error text, reported",
			Unexpected: "non-zero exit → evaluation error; output over the limit, timeout or " +
				"cancellation → incomplete; nothing is retried",
		},
		OpEvalSystem: {
			Row: 2, Offered: true, Gate: Shared, VersionGuard: false, Attestation: attestNone,
			Evaluates: true, WritesDerivations: true,
			Monitor:    "stdout: `nix derivation show` JSON of exactly one derivation with output out",
			Unexpected: "any other shape → malformed; non-zero exit → evaluation error",
		},
		OpClosure: {
			Row: 3, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestPlanning,
			InspectsDerivations: true,
			Monitor:             "stdout: strict derivation JSON (hostbuild.DecodeClosure); stderr is not parsed",
			Unexpected:          "non-zero exit or any schema deviation → refused-schema",
		},
		OpValidity: {
			Row: 4, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestPlanning,
			Monitor:    "exit 0 (valid) or exit 1 with Nix's \"is not valid\" text (invalid)",
			Unexpected: "anything else → error (fail closed)",
		},
		OpQueryOutputs: {
			Row: 4, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestPlanning,
			InspectsDerivations: true,
			Monitor:             "stdout: one store path per output, LF-terminated",
			Unexpected:          "non-zero exit, a non-store-path line or a count mismatch → malformed",
		},
		OpDryRun: {
			Row: 5, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestPlanning,
			InspectsDerivations: true, DryRun: true,
			Monitor: "combined plain-text output parsed by hostbuild.ParseDryRun (N8): empty, or exactly " +
				"one \"will be built\" list of .drv paths",
			Unexpected: "any other line, a fetch or unknown section, or a non-zero exit → refused-plan-mismatch",
		},
		OpRegisterRoot: {
			Row: 6, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestPlanning,
			RegistersRoots: true,
			Monitor: "internal-json stream checked against the K5 contract (§5.3 guard 3, " +
				"hostbuild.CheckRegistrationStream): exactly one start each of types 0, 102, 103, 104",
			Unexpected: "any other activity (build 105, build log 101, substitution 108, file transfer 100, …), " +
				"fields, a result or an incomplete stream → the root is removed, refused-input-unprotected",
		},
		OpQueryRoots: {
			Row: 7, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestPlanning,
			Monitor:    "stdout only: `<link> -> <store path>` lines (ParseRoots)",
			Unexpected: "any other line → V fails",
		},
		OpStoreInfo: {
			Row: 8, Offered: true, Gate: Shared, VersionGuard: true, Attestation: attestNone,
			Monitor:    "stdout: store info JSON (nixattest.CheckUntrusted)",
			Unexpected: "non-zero exit or trusted → refused-configuration",
		},
		OpRealize: {
			Row: 9, Offered: true, Gate: BuildClient, VersionGuard: true, Attestation: attestBuild,
			InspectsDerivations: true, StartsBuilders: true,
			Monitor: "internal-json build-client stream (§6): types 0, 102, 103, 104, 105, 111; " +
				"build starts only of the approved set; the missing list equal to B",
			Unexpected: "a violation kills the client and is evidence (UNCERTAIN or FAILED by Classify); " +
				"only through StartRealization (the start gate), never through run",
		},
	}
}

// ErrUnknownOp is an operation without a policy, or one this package
// doesn't offer. Nothing is run.
var ErrUnknownOp = errors.New("not an approved Nix operation")

// PolicyOf returns op's policy, or ErrUnknownOp if it has none or is not
// offered.
func PolicyOf(op Op) (Policy, error) {
	p, ok := Policies()[op]
	switch {
	case !ok:
		return Policy{}, fmt.Errorf("%w: %q", ErrUnknownOp, op)
	case !p.Offered:
		return Policy{}, fmt.Errorf("%w: %q (row %d) is not offered", ErrUnknownOp, op, p.Row)
	}
	return p, nil
}

// Ops returns the operations with a policy, sorted.
func Ops() []Op {
	var ops []Op
	for op := range Policies() {
		ops = append(ops, op)
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i] < ops[j] })
	return ops
}
