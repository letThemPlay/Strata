// Package nixexec runs the controller's Nix client operations for PR 5b
// (host-build-design-addendum.md §2.2): one place where Nix processes are
// started, each behind the controller's nixGate in a declared mode, with a
// fixed environment, no shell, bounded output and a timeout, and only for
// the verified Nix client (§5.3 guard 6).
//
// Every operation is one of the approved operations of policy.go (§2.2
// rows 1–9), run under its policy: its gate mode, the version guard where
// required, a fixed executable, fixed arguments around strictly validated
// values, a fixed environment and bounded output. Row 9 (realization) runs
// only through the start gate (realize.go). No function here accepts an
// executable path or free arguments from a caller, and there is no shell.
// A source test (boundary_test.go) fails the build if another package
// starts a Nix process or opens the daemon socket.
package nixexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/letthemplay/Strata/internal/faultpoint"
)

// Mode is a nixGate mode (§2.1, §2.2).
type Mode int

// Gate modes (§2.2).
const (
	// Shared: rows 1–8; holders run concurrently.
	Shared Mode = iota + 1
	// Exclusive: the T2–T4 observation (row 10, no Nix process); waits for
	// shared holders and blocks new ones.
	Exclusive
	// BuildClient: row 9, the build client. It doesn't take the shared
	// lock (shared holders may run concurrently); the build slot
	// serializes it, one build client at a time. No operation of this
	// package runs in this mode before stage 5b-6.
	BuildClient
)

// ErrBuildSlotBusy is returned when the build slot is held: a second build client is
// refused, not queued.
var ErrBuildSlotBusy = errors.New("nixexec: the build slot is held")

// Gate is the controller-wide nixGate: Shared holders run concurrently;
// Exclusive (the T2–T4 observation, no Nix process) excludes them;
// BuildClient holds the build slot only.
type Gate struct {
	mu   sync.RWMutex
	slot sync.Mutex
}

// Hold takes the gate in mode m and returns its release function.
func (g *Gate) Hold(m Mode) (func(), error) {
	switch m {
	case Shared:
		g.mu.RLock()
		return g.mu.RUnlock, nil
	case Exclusive:
		g.mu.Lock()
		return g.mu.Unlock, nil
	case BuildClient:
		if !g.slot.TryLock() {
			return nil, ErrBuildSlotBusy
		}
		return g.slot.Unlock, nil
	}
	return nil, fmt.Errorf("nixexec: unknown gate mode %d", m)
}

// VerifiedClient is a Nix client whose root-registration behavior was
// verified (K5): its version and the resolved path of its `nix` binary.
type VerifiedClient struct {
	Version string
	Binary  string
}

// VerifiedClients is the §5.3 guard 6 list. The nix.package wrapper is
// resolved before comparison; only the component binary is listed.
func VerifiedClients() []VerifiedClient {
	return []VerifiedClient{{
		Version: "2.35.6",
		Binary:  "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix",
	}}
}

// ErrNixVersion is guard 6 failing: builds are refused refused-nix-version.
var ErrNixVersion = errors.New("refused-nix-version")

// DefaultClient is the controller's Nix client: the system's, resolved and
// checked by guard 6 before use.
const DefaultClient = "/run/current-system/sw/bin/nix"

// Runner runs the operations. It is safe for concurrent use.
type Runner struct {
	// Nix is the `nix` binary to use (resolved and checked by guard 6).
	Nix string
	// Home is the controller's state directory ($HOME, $XDG_CACHE_HOME).
	Home string
	// Gate is the controller's nixGate.
	Gate *Gate
	// Clients is the guard 6 list; nil means VerifiedClients().
	Clients []VerifiedClient
	// Timeout bounds each process (default 2 minutes).
	Timeout time.Duration

	once    sync.Once
	client  string // resolved nix binary
	version string
	err     error
}

var versionPattern = regexp.MustCompile(`^nix \(Nix\) ([0-9]+\.[0-9]+\.[0-9]+)\n$`)

// Client returns the resolved, verified client binary and version, or
// ErrNixVersion. It is checked once per Runner.
func (r *Runner) Client(ctx context.Context) (string, string, error) {
	r.once.Do(func() {
		real, err := filepath.EvalSymlinks(r.Nix)
		if err != nil {
			r.err = fmt.Errorf("%w: resolving %s: %w", ErrNixVersion, r.Nix, err)
			return
		}
		out, err := r.exec(ctx, real, []string{"--version"}, 4096, false)
		if err != nil {
			r.err = fmt.Errorf("%w: %s --version: %w", ErrNixVersion, real, err)
			return
		}
		m := versionPattern.FindStringSubmatch(string(out.Stdout))
		if m == nil {
			r.err = fmt.Errorf("%w: unrecognized version output %q", ErrNixVersion, out.Stdout)
			return
		}
		clients := r.Clients
		if clients == nil {
			clients = VerifiedClients()
		}
		for _, c := range clients {
			if c.Version == m[1] && c.Binary == real {
				r.client, r.version = real, m[1]
				return
			}
		}
		r.err = fmt.Errorf("%w: Nix %s at %s is not a verified client", ErrNixVersion, m[1], real)
	})
	return r.client, r.version, r.err
}

// Result is one process's outcome.
type Result struct {
	Stdout []byte
	Stderr []byte
	Exit   int // -1 if killed by a signal
	// Client is the executable that was started: the resolved path (no
	// symbolic links) passed to execve, never re-resolved afterwards.
	Client string
}

func (r *Runner) timeout() time.Duration {
	if r.Timeout == 0 {
		return 2 * time.Minute
	}
	return r.Timeout
}

func (r *Runner) env() []string {
	return []string{
		"PATH=/run/current-system/sw/bin",
		"HOME=" + r.Home,
		"XDG_CACHE_HOME=" + r.Home + "/.cache",
		"LC_ALL=C",
		"NIX_REMOTE=daemon",
	}
}

type boundedBuffer struct {
	// buf is a field, not embedded: an embedded bytes.Buffer would give
	// this type ReadFrom, and io.Copy (os/exec's pipe copy) would use it
	// and bypass Write and its bound (found by TestProcessFailures).
	buf   bytes.Buffer
	limit int
	over  bool
}

// Write keeps at most limit bytes, records overflow and reports the whole
// write as done, so the pipe is drained and the process isn't blocked.
func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - b.buf.Len(); n > room {
		b.over = true
		p = p[:max(0, room)]
	}
	b.buf.Write(p)
	return n, nil
}

// Bytes returns what was kept.
func (b *boundedBuffer) Bytes() []byte { return b.buf.Bytes() }

// Process failures other than a non-zero exit. A non-zero exit is not an
// error of exec: it is Result.Exit, interpreted by each operation.
var (
	// ErrStart: the process could not be started (nothing ran).
	ErrStart = errors.New("nix client did not start")
	// ErrIncomplete: the process was killed on its timeout or by
	// cancellation; its output is incomplete and is not interpreted.
	ErrIncomplete = errors.New("nix client did not complete")
	// ErrOutputLimit: the output exceeded its bound; it is not interpreted.
	ErrOutputLimit = errors.New("nix client output exceeds its limit")
	// ErrMalformed: the output does not match the operation's contract.
	ErrMalformed = errors.New("unrecognized nix client output")
)

// spec is one process: what exec runs and how its output is kept.
type spec struct {
	bin  string
	args []string
	env  []string
	// timeout bounds the process; describe names it in errors.
	timeout time.Duration
	// limit bounds stdout (and the combined output when combined).
	limit int
	// combined: stdout and stderr go to one buffer, in order (dry-run).
	combined bool
}

// execSpec runs one process with no shell, in "/", with exactly s.env.
func execSpec(ctx context.Context, s spec) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	argv := append(append(faultpoint.NixWrapper(), s.bin), s.args...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // fixed binary; fixed arguments around validated values
	cmd.Env = s.env
	cmd.Dir = "/"
	// After a kill, don't wait for children that keep the pipes open.
	cmd.WaitDelay = 5 * time.Second
	var out, errb boundedBuffer
	out.limit, errb.limit = s.limit, 1<<20
	cmd.Stdout, cmd.Stderr = &out, &errb
	if s.combined {
		cmd.Stderr = &out
	}
	err := cmd.Run()
	res := Result{Stdout: out.Bytes(), Stderr: errb.Bytes(), Client: s.bin}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return res, fmt.Errorf("%w: timed out after %s", ErrIncomplete, s.timeout)
	case ctx.Err() != nil:
		return res, fmt.Errorf("%w: cancelled: %w", ErrIncomplete, ctx.Err())
	case out.over:
		return res, fmt.Errorf("%w (%d bytes)", ErrOutputLimit, s.limit)
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			res.Exit = -1
		} else {
			res.Exit = ee.ExitCode()
		}
	default:
		return res, fmt.Errorf("%w: %w", ErrStart, err)
	}
	return res, nil
}

// exec runs bin with args in the runner's fixed environment.
func (r *Runner) exec(ctx context.Context, bin string, args []string, limit int, combined bool) (Result, error) {
	return execSpec(ctx, spec{bin: bin, args: args, env: r.env(), timeout: r.timeout(), limit: limit, combined: combined})
}

// run runs operation op under its policy: the policy must exist and be
// offered, the version guard is checked when the policy requires it (it
// does for every operation of Runner), and the gate is taken in the
// policy's mode. tool is "nix" or "nix-store" (a multi-call name next to
// the verified binary).
func (r *Runner) run(ctx context.Context, op Op, tool string, args []string, limit int, combined bool) (Result, error) {
	p, err := PolicyOf(op)
	if err != nil {
		return Result{}, err
	}
	if !p.VersionGuard {
		return Result{}, fmt.Errorf("nixexec: %s has no version guard; Runner runs only guarded operations", op)
	}
	if p.StartsBuilders {
		return Result{}, fmt.Errorf("%w: %s runs only through the start gate (StartRealization)", ErrUnknownOp, op)
	}
	bin, _, err := r.Client(ctx)
	if err != nil {
		return Result{}, err
	}
	switch tool {
	case "nix":
	case "nix-store":
		bin = filepath.Join(filepath.Dir(bin), tool)
	default:
		return Result{}, fmt.Errorf("nixexec: unknown tool %q", tool)
	}
	if r.Gate == nil {
		return Result{}, errors.New("nixexec: no gate")
	}
	release, err := r.Gate.Hold(p.Gate)
	if err != nil {
		return Result{}, err
	}
	defer release()
	return r.exec(ctx, bin, args, limit, combined)
}

var storePath = regexp.MustCompile(`^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-[0-9A-Za-z+._?=-]+$`)

// ValidStorePath is §5.3 guard 1: Nix's store-path grammar, no ^ or !.
func ValidStorePath(p string) bool { return storePath.MatchString(p) }

// ErrArgument is a refused argument (guard 1): Nix is not run.
var ErrArgument = errors.New("argument is not a valid store path")

// CheckValidity is §2.2 row 4: `nix-store --check-validity <path>`. It
// reports (true, nil) for exit 0, (false, nil) for Nix's "is not valid"
// refusal, and an error for anything else (fail closed).
func (r *Runner) CheckValidity(ctx context.Context, path string) (bool, error) {
	if !ValidStorePath(path) {
		return false, ErrArgument
	}
	res, err := r.run(ctx, OpValidity, "nix-store", []string{"--check-validity", path}, 4096, false)
	if err != nil {
		return false, err
	}
	switch {
	case res.Exit == 0:
		return true, nil
	case res.Exit == 1 && strings.Contains(string(res.Stderr), "is not valid"):
		return false, nil
	}
	return false, fmt.Errorf("nix-store --check-validity exited %d", res.Exit)
}

// RegisterRoot is §2.2 row 6, the exact §5.3 command:
// `nix --extra-experimental-features nix-command build --out-link <link>
// --option substitute false --option builders ” --log-format internal-json
// <path>`. The caller checks the stream (CheckRegistrationStream), the exit
// status and V; this only runs it.
func (r *Runner) RegisterRoot(ctx context.Context, link, path string) (Result, error) {
	if !ValidStorePath(path) {
		return Result{}, ErrArgument
	}
	if !filepath.IsAbs(link) || filepath.Clean(link) != link {
		return Result{}, fmt.Errorf("nixexec: link %q is not a clean absolute path", link)
	}
	return r.run(ctx, OpRegisterRoot, "nix", []string{
		"--extra-experimental-features", "nix-command", "build",
		"--out-link", link,
		"--option", "substitute", "false",
		"--option", "builders", "",
		"--log-format", "internal-json",
		path,
	}, 64<<10, false)
}

// RootLine is one line of `nix-store --query --roots` stdout.
type RootLine struct {
	Link string
	Path string
}

// ErrRootsOutput is query stdout that doesn't parse; V fails.
var ErrRootsOutput = fmt.Errorf("%w: --query --roots", ErrMalformed)

// QueryRoots is §2.2 row 7: `nix-store --query --roots <path>`, parsed from
// stdout only (§11.3): every line `<absolute link> -> <store path>`, LF
// terminated. stderr is never parsed (it carries diagnostics about other
// roots). The query is not side-effect free: the daemon removes stale
// automatic entries while scanning (§11.2).
func (r *Runner) QueryRoots(ctx context.Context, path string) ([]RootLine, error) {
	if !ValidStorePath(path) {
		return nil, ErrArgument
	}
	res, err := r.run(ctx, OpQueryRoots, "nix-store", []string{"--query", "--roots", path}, 1<<20, false)
	if err != nil {
		return nil, err
	}
	if res.Exit != 0 {
		return nil, fmt.Errorf("nix-store --query --roots exited %d", res.Exit)
	}
	return ParseRoots(res.Stdout)
}

// Censored is the link the daemon reports to untrusted clients for
// temporary and runtime roots.
const Censored = "{censored}"

// ParseRoots parses --query --roots stdout strictly.
func ParseRoots(out []byte) ([]RootLine, error) {
	if len(out) == 0 {
		return []RootLine{}, nil
	}
	if out[len(out)-1] != '\n' {
		return nil, fmt.Errorf("%w: no final newline", ErrRootsOutput)
	}
	var lines []RootLine
	for _, l := range strings.Split(string(out[:len(out)-1]), "\n") {
		link, p, ok := strings.Cut(l, " -> ")
		// An untrusted client sees temporary and runtime roots as the
		// literal "{censored}" ([C] libstore/gc.cc:161, 211, 326, 348).
		if !ok || (link != Censored && !filepath.IsAbs(link)) || strings.Contains(p, " -> ") || !ValidStorePath(p) {
			return nil, fmt.Errorf("%w: line %q", ErrRootsOutput, l)
		}
		lines = append(lines, RootLine{Link: link, Path: p})
	}
	return lines, nil
}

// StoreInfo is §2.2 row 8 (N24): `nix store info --json --store daemon`,
// the attestation reader's trust check.
func (r *Runner) StoreInfo(ctx context.Context) ([]byte, error) {
	res, err := r.run(ctx, OpStoreInfo, "nix", []string{
		"--extra-experimental-features", "nix-command", "store", "info", "--json", "--store", "daemon",
	}, 64<<10, false)
	if err != nil {
		return nil, err
	}
	if res.Exit != 0 {
		return nil, fmt.Errorf("nix store info exited %d", res.Exit)
	}
	return res.Stdout, nil
}
