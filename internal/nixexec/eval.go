package nixexec

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Evaluation operations (§2.2 rows 1 and 2), run by the evaluation service
// (strata-controller-eval@, no network) for the controller, which holds
// the shared gate for the whole request (controller.RemoteEvaluator).
// Their semantics are those of PR 5a, unchanged by the move into this
// package (ADR-0025): offline, pure evaluation, no import-from-derivation,
// no substitution, no lock-file write; the service's own PATH; the default
// store for IR evaluation and the daemon for system evaluation; no version
// guard (policy rows 1 and 2): evaluation results are inputs to planning,
// whose own operations are guarded.

// MaxEvalBytes bounds evaluation output (as ir.Parse does).
const MaxEvalBytes = 8 << 20

var (
	// evalNode: a node ID (as the controller's configuration).
	evalNode = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// evalFlake: the controller repository's flake URL of one commit
	// (gitops.Repo.FlakeURL): an absolute, clean local path and a full
	// commit ID. Nothing else is evaluated.
	evalFlake = regexp.MustCompile(`^git\+file:///[A-Za-z0-9._+-]+(/[A-Za-z0-9._+-]+)*\?rev=[0-9a-f]{40}$`)
)

// ErrEvalArgument is a refused evaluation argument: Nix is not run.
var ErrEvalArgument = errors.New("invalid evaluation argument")

// Evaluator runs the evaluation operations. Its fields are the service's
// configuration, not operation arguments.
type Evaluator struct {
	// Nix is the nix binary (default "nix", looked up in the service's
	// PATH, as before the move).
	Nix string
	// Home is HOME and XDG_CACHE_HOME's parent for nix (its cache).
	Home string
	// Path is the PATH passed to nix: the service's own (its unit's
	// `path`), the one variable taken from the service environment.
	Path string
	// Timeout bounds one evaluation (default 5 minutes).
	Timeout time.Duration

	// afterResolve, if set (tests only), runs between the client's
	// resolution and its launch.
	afterResolve func()
}

// resolve returns the evaluation client's provenance identity (N48): the
// configured binary, looked up in the service's PATH as exec.Command
// would, with every symbolic link resolved. That exact path is what is
// started and what Result.Client reports, so the reported identity is the
// executable that ran: a link retargeted after resolution can't change
// it. For a client in the store (/nix/store/<hash>-<name>/bin/nix) the
// path is immutable content; the planner accepts only such a client
// (hostbuild.TargetIdentity.EvaluationClient). No version guard is applied
// (N48): evaluation behaves as in PR 5a.
func (e *Evaluator) resolve() (string, error) {
	bin := e.Nix
	if bin == "" {
		bin = "nix"
	}
	found, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%w: looking up %s: %w", ErrStart, bin, err)
	}
	real, err := filepath.EvalSymlinks(found)
	if err != nil {
		return "", fmt.Errorf("%w: resolving %s: %w", ErrStart, found, err)
	}
	if real, err = filepath.Abs(real); err != nil {
		return "", fmt.Errorf("%w: %w", ErrStart, err)
	}
	return real, nil
}

// EvalTimeout returns the evaluation timeout in effect.
func (e *Evaluator) EvalTimeout() time.Duration {
	if e.Timeout == 0 {
		return 5 * time.Minute
	}
	return e.Timeout
}

// restricted is a nix command (its words, then the installable last)
// kept offline, pure, without import-from-derivation and without
// substitution (ADR-0025).
func restricted(words ...string) []string {
	n := len(words) - 1
	return append(append(append([]string{"--extra-experimental-features", "nix-command flakes"}, words[:n]...),
		"--offline", "--no-write-lock-file", "--quiet",
		"--option", "allow-import-from-derivation", "false",
		"--option", "pure-eval", "true",
		"--option", "substitute", "false",
	), words[n])
}

func checkEvalArgs(flakeURL, node string) error {
	if !evalNode.MatchString(node) {
		return fmt.Errorf("%w: node %q is not a valid node ID", ErrEvalArgument, node)
	}
	dir, _, _ := strings.Cut(strings.TrimPrefix(flakeURL, "git+file://"), "?")
	if !evalFlake.MatchString(flakeURL) || path.Clean(dir) != dir {
		return fmt.Errorf("%w: %q is not a repository commit URL", ErrEvalArgument, flakeURL)
	}
	return nil
}

func (e *Evaluator) run(ctx context.Context, op Op, extraEnv []string, args []string) (Result, error) {
	p, err := PolicyOf(op)
	if err != nil {
		return Result{}, err
	}
	if !p.Evaluates {
		return Result{}, fmt.Errorf("nixexec: %s is not an evaluation", op)
	}
	bin, err := e.resolve()
	if err != nil {
		return Result{}, err
	}
	if e.afterResolve != nil {
		e.afterResolve() // test hook: a race between resolution and launch
	}
	env := append([]string{
		"PATH=" + e.Path,
		"HOME=" + e.Home,
		"XDG_CACHE_HOME=" + e.Home + "/.cache",
		"LC_ALL=C",
	}, extraEnv...)
	return execSpec(ctx, spec{bin: bin, args: args, env: env, timeout: e.EvalTimeout(), limit: MaxEvalBytes})
}

// EvalIR is row 1: `nix eval --json <flake>#nixosConfigurations."<node>".config.strata.ir`.
// A non-zero exit is returned in Result.Exit with Nix's stderr.
func (e *Evaluator) EvalIR(ctx context.Context, flakeURL, node string) (Result, error) {
	if err := checkEvalArgs(flakeURL, node); err != nil {
		return Result{}, err
	}
	attr := flakeURL + `#nixosConfigurations."` + node + `".config.strata.ir`
	return e.run(ctx, OpEvalIR, nil, restricted("eval", "--json", attr))
}

// EvalSystem is row 2: `nix derivation show` of the node's
// config.system.build.toplevel, with the evaluation cache off. It
// instantiates the system (writes its .drv files through the daemon) and
// builds nothing. A non-zero exit is returned in Result.Exit.
func (e *Evaluator) EvalSystem(ctx context.Context, flakeURL, node string) (Result, error) {
	if err := checkEvalArgs(flakeURL, node); err != nil {
		return Result{}, err
	}
	attr := flakeURL + `#nixosConfigurations."` + node + `".config.system.build.toplevel`
	// Instantiating writes derivations, through nix-daemon: named
	// explicitly rather than left to nix's automatic store choice in the
	// service's read-only view of /nix. The evaluation cache is off, so
	// every system evaluation computes its paths from the commit itself.
	return e.run(ctx, OpEvalSystem, []string{"NIX_REMOTE=daemon"},
		restricted("derivation", "show", "--option", "eval-cache", "false", attr))
}
