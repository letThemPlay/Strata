package nixexec

import (
	"context"
	"fmt"
	"strings"
)

// Planning operations (§2.2 rows 3, 4 and 5; §5.1, §5.5). Each only reads
// the store: none builds, substitutes, fetches, registers a root or writes
// a derivation ([C] pinned Nix 2.35.6, recorded in the implementation
// notes, Increment 11).

// MaxClosureBytes bounds `derivation show --recursive` output (the
// decoder's own bound; a real NixOS closure was 14 MB).
const MaxClosureBytes = 256 << 20

// MaxDryRunBytes bounds the dry-run's combined output.
const MaxDryRunBytes = 16 << 20

// validDrv: a store path of a derivation (§5.3 guard 1 grammar).
func validDrv(p string) bool { return ValidStorePath(p) && strings.HasSuffix(p, ".drv") }

// planningOptions are sent with every planning operation: no substitution
// and no remote builders for this connection (§7; the daemon applies both
// for untrusted clients, [C] libstore/daemon.cc:231, 287).
func planningOptions() []string {
	return []string{"--option", "substitute", "false", "--option", "builders", ""}
}

// Closure is §2.2 row 3: `nix derivation show --recursive <top.drv>`,
// stdout only. It reads the .drv closure of top (computeFSClosure and
// readDerivation, [C] nix/derivation-show.cc:45-60); the caller validates
// the JSON strictly (hostbuild.DecodeClosure).
func (r *Runner) Closure(ctx context.Context, top string) ([]byte, error) {
	if !validDrv(top) {
		return nil, ErrArgument
	}
	args := append([]string{"--extra-experimental-features", "nix-command", "derivation", "show", "--recursive"},
		planningOptions()...)
	res, err := r.run(ctx, OpClosure, "nix", append(args, top), MaxClosureBytes, false)
	if err != nil {
		return nil, err
	}
	if res.Exit != 0 {
		return nil, fmt.Errorf("nix derivation show exited %d", res.Exit)
	}
	return res.Stdout, nil
}

// QueryOutputs is §2.2 row 4: `nix-store --query --outputs <drv>`, the
// output paths of a derivation without realizing it (without forcing realization:
// [C] nix-store.cc:254-272 computes them from the derivation). Used for
// fixed-output derivations, whose JSON carries no path (§5.1).
func (r *Runner) QueryOutputs(ctx context.Context, drv string) ([]string, error) {
	if !validDrv(drv) {
		return nil, ErrArgument
	}
	res, err := r.run(ctx, OpQueryOutputs, "nix-store", []string{"--query", "--outputs", drv}, 64<<10, false)
	if err != nil {
		return nil, err
	}
	if res.Exit != 0 {
		return nil, fmt.Errorf("nix-store --query --outputs exited %d", res.Exit)
	}
	return ParseOutputs(res.Stdout)
}

// ParseOutputs parses --query --outputs stdout strictly: one or more
// distinct, LF-terminated store paths, none a derivation.
func ParseOutputs(out []byte) ([]string, error) {
	if len(out) == 0 || out[len(out)-1] != '\n' {
		return nil, fmt.Errorf("%w: --query --outputs: empty or no final newline", ErrMalformed)
	}
	seen := map[string]bool{}
	var paths []string
	for _, l := range strings.Split(string(out[:len(out)-1]), "\n") {
		if !ValidStorePath(l) || strings.HasSuffix(l, ".drv") || seen[l] {
			return nil, fmt.Errorf("%w: --query --outputs line %q", ErrMalformed, l)
		}
		seen[l] = true
		paths = append(paths, l)
	}
	return paths, nil
}

// DryRunResult is the dry-run's combined output and exit status, for
// hostbuild.ParseDryRun. It is evidence about the planned build, never
// evidence that anything was built.
type DryRunResult struct {
	Output []byte
	Exit   int
}

// DryRun is §2.2 row 5, the exact §5.5 command:
// nix-store's realization operation with --dry-run on '<top.drv>!out',
// `--option substitute false --option builders ”`, plain log format,
// stdout and stderr combined (N8); see the arguments below.
// With --dry-run, opRealise returns after queryMissing and printMissing,
// before buildPaths ([C] nix-store.cc:150-160); with substitution off the
// daemon's queryMissing only checks validity and reads derivations
// ([C] libstore/misc.cc:179-330).
func (r *Runner) DryRun(ctx context.Context, top string) (DryRunResult, error) {
	if !validDrv(top) {
		return DryRunResult{}, ErrArgument
	}
	args := append([]string{"--realise", "--dry-run", top + "!out"}, planningOptions()...) //nolint:misspell // Nix's flag
	res, err := r.run(ctx, OpDryRun, "nix-store", args, MaxDryRunBytes, true)
	if err != nil {
		return DryRunResult{}, err
	}
	return DryRunResult{Output: res.Stdout, Exit: res.Exit}, nil
}
