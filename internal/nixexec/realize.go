package nixexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// Row 9: build realization under the BuildClient gate mode, started
// through the start gate (design addendum §5.5, §9.1; stage 5b-6).
//
// The controller starts its own binary in gate mode (`build-gate`) with a
// pipe on fd 3 and STRATA_BUILD_ID=<id> in its environment. The gate
// process validates its arguments, then blocks reading fd 3. The caller
// reads the process identity (PID, start ticks, boot ID), journals GATE
// durably, and only then calls Release, which writes one byte to fd 3; the
// gate process execve()s the exact nix-store command (same PID and start
// ticks across exec, [D] S4). Closing fd 3 without the byte (Abort, or the
// parent dying) makes the gate exit without running Nix. So no Nix process
// for a build exists before its GATE record is durable.

// GateCommand is the gate mode's subcommand name (argv[1]).
const GateCommand = "build-gate"

// MarkerVariable carries the build ID in the client's environment (§9.2
// B5). It is a marker, not a secure identity.
const MarkerVariable = "STRATA_BUILD_ID"

// gateRelease is the byte that releases the gate.
const gateRelease = 'R'

var (
	buildIDPattern     = regexp.MustCompile(`^hb-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)
	storeClientPattern = regexp.MustCompile(`^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-[0-9A-Za-z+._?=-]+/bin/nix-store$`)
)

// RealizeArgs are the exact §5.5 build arguments after the program name
// (nix-store's realization operation on '<top.drv>!out', --add-root
// <link>, `--option substitute false --option builders ”`,
// --log-format internal-json). A bare .drv is never passed.
func RealizeArgs(top, link string) ([]string, error) {
	if !validDrv(top) {
		return nil, ErrArgument
	}
	if !filepath.IsAbs(link) || filepath.Clean(link) != link {
		return nil, fmt.Errorf("nixexec: root link %q is not a clean absolute path", link)
	}
	return append([]string{"--realise", top + "!out", "--add-root", link}, //nolint:misspell // Nix's flag
		append(planningOptions(), "--log-format", "internal-json")...), nil
}

// RealizeRequest is one build: an approved top-level derivation, the build
// root link and the build ID. The caller (internal/hostexec) checks the
// approved plan and the journal preconditions before asking.
type RealizeRequest struct {
	BuildID string
	TopDrv  string
	Link    string
}

// ProcessIdentity identifies the client process (§9.1): PID, start ticks
// (/proc/<pid>/stat field 22) and boot ID. A PID alone is never used.
type ProcessIdentity struct {
	PID        int
	StartTicks uint64
	BootID     string
}

// ErrGate is a start-gate failure: Nix has not been started.
var ErrGate = errors.New("nixexec: start gate")

// BuildProcess is a started gate process (and, after Release, the build
// client). Methods are not safe for concurrent use, except Kill.
type BuildProcess struct {
	Identity ProcessIdentity
	// Stderr is the client's internal-json stream; the caller reads it to
	// EOF before calling Wait.
	Stderr io.ReadCloser

	cmd      *exec.Cmd
	release  *os.File
	stdout   *boundedBuffer
	released bool
	done     func() // releases the build slot
}

// StartRealization is row 9 under BuildClient: it takes the build slot
// (refused if held), checks the verified client (guard 6), and starts the
// gate process waiting on fd 3. Nix is not running when it returns.
func (r *Runner) StartRealization(ctx context.Context, req RealizeRequest) (*BuildProcess, error) {
	p, err := PolicyOf(OpRealize)
	if err != nil {
		return nil, err
	}
	if !buildIDPattern.MatchString(req.BuildID) {
		return nil, fmt.Errorf("%w: invalid build ID %q", ErrGate, req.BuildID)
	}
	if _, err := RealizeArgs(req.TopDrv, req.Link); err != nil {
		return nil, err
	}
	bin, _, err := r.Client(ctx)
	if err != nil {
		return nil, err
	}
	client := filepath.Join(filepath.Dir(bin), "nix-store")
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: own executable: %w", ErrGate, err)
	}
	if r.Gate == nil {
		return nil, errors.New("nixexec: no gate")
	}
	done, err := r.Gate.Hold(p.Gate)
	if err != nil {
		return nil, err
	}
	bp, err := r.startGate(self, client, req)
	if err != nil {
		done()
		return nil, err
	}
	bp.done = done
	return bp, nil
}

func (r *Runner) startGate(self, client string, req RealizeRequest) (*BuildProcess, error) {
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGate, err)
	}
	cmd := exec.Command(self, GateCommand, "--client", client, "--top", req.TopDrv, "--link", req.Link) //nolint:gosec // own binary; validated store paths
	cmd.Env = append(r.env(), MarkerVariable+"="+req.BuildID)
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{rd} // fd 3
	stdout := &boundedBuffer{limit: 64 << 10}
	cmd.Stdout = stdout
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = rd.Close()
		_ = wr.Close()
		return nil, fmt.Errorf("%w: %w", ErrGate, err)
	}
	if err := cmd.Start(); err != nil {
		_ = rd.Close()
		_ = wr.Close()
		return nil, fmt.Errorf("%w: %w: %w", ErrStart, ErrGate, err)
	}
	_ = rd.Close() // the child holds its copy
	bp := &BuildProcess{Stderr: stderr, cmd: cmd, release: wr, stdout: stdout}
	id, err := identityOf(cmd.Process.Pid)
	if err != nil {
		bp.Abort()
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
		return nil, fmt.Errorf("%w: %w", ErrGate, err)
	}
	bp.Identity = id
	return bp, nil
}

// identityOf reads the start ticks of a live child and the boot ID. The
// child is not reaped, so its PID can't be reused meanwhile.
func identityOf(pid int) (ProcessIdentity, error) {
	ticks, err := StartTicks(pid)
	if err != nil {
		return ProcessIdentity{}, err
	}
	boot, err := BootID()
	if err != nil {
		return ProcessIdentity{}, err
	}
	return ProcessIdentity{PID: pid, StartTicks: ticks, BootID: boot}, nil
}

// StartTicks is field 22 of /proc/<pid>/stat (after the comm field, which
// may contain spaces and parentheses).
func StartTicks(pid int) (uint64, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, fmt.Errorf("reading stat of %d: %w", pid, err)
	}
	return ParseStartTicks(b)
}

// ParseStartTicks parses a /proc/<pid>/stat line.
func ParseStartTicks(b []byte) (uint64, error) {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, errors.New("malformed stat")
	}
	f := strings.Fields(string(b[i+1:]))
	// After ")": state is field 3; starttime is field 22, i.e. f[19].
	if len(f) < 20 {
		return 0, errors.New("malformed stat: too few fields")
	}
	v, err := strconv.ParseUint(f[19], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("malformed stat start time: %w", err)
	}
	return v, nil
}

// BootID is /proc/sys/kernel/random/boot_id.
func BootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("boot ID: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// Release releases the gate: the gate process execs nix-store. Call it
// only after GATE is durable. An error means the byte may not have been
// delivered; the caller treats realization as uncertain.
func (b *BuildProcess) Release() error {
	if b.released {
		return fmt.Errorf("%w: already released", ErrGate)
	}
	b.released = true
	_, err := b.release.Write([]byte{gateRelease})
	cerr := b.release.Close()
	if err != nil {
		return fmt.Errorf("%w: release: %w", ErrGate, err)
	}
	if cerr != nil {
		return fmt.Errorf("%w: release: %w", ErrGate, cerr)
	}
	return nil
}

// Abort closes the gate without releasing it: the gate process exits
// (status gateAborted) without running Nix.
func (b *BuildProcess) Abort() {
	if !b.released {
		b.released = true
		_ = b.release.Close()
	}
}

// Kill sends SIGKILL to the client if it hasn't been reaped (the PID is
// still ours: an unreaped child can't be replaced; os.Process refuses a
// reaped one). Safe to call concurrently with Wait.
func (b *BuildProcess) Kill() error {
	if err := b.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("killing the build client: %w", err)
	}
	return nil
}

// Exit is the client's Path A result (§9.1).
type Exit struct {
	Code   *int   // exit status, if it exited
	Signal string // terminating signal, if killed
	// Stdout is what the client printed (the root link, SC8), bounded.
	Stdout []byte
	// StdoutOverflow: more than the bound was printed (not interpreted).
	StdoutOverflow bool
}

// Wait reaps the client (Path A) after the caller has read Stderr to EOF,
// and releases the build slot.
func (b *BuildProcess) Wait() (Exit, error) {
	defer func() {
		if b.done != nil {
			b.done()
			b.done = nil
		}
	}()
	b.Abort() // never released → the gate exits without Nix
	err := b.cmd.Wait()
	var ex Exit
	ex.Stdout, ex.StdoutOverflow = b.stdout.Bytes(), b.stdout.over
	ws, ok := b.cmd.ProcessState.Sys().(syscall.WaitStatus)
	switch {
	case !ok:
		return ex, fmt.Errorf("nixexec: no wait status: %w", err)
	case ws.Signaled():
		ex.Signal = ws.Signal().String()
	default:
		c := ws.ExitStatus()
		ex.Code = &c
	}
	return ex, nil
}

// Gate exit statuses (gate mode, before any exec).
const (
	gateUsage   = 120 // invalid arguments: Nix not run
	gateAborted = 121 // fd 3 closed without the release byte: Nix not run
)

// GateMain is the gate mode (`<controller> build-gate --client P --top D
// --link L`): it validates its arguments exactly as StartRealization
// built them, waits for the release byte on fd 3 and execs the client. It
// returns only if Nix was not started.
func GateMain(args []string) int {
	return gateMain(args, os.NewFile(3, "gate"), storeClientPattern.MatchString, gateExec)
}

func gateMain(args []string, fd3 *os.File, clientOK func(string) bool, execFn func(string, []string, []string) error) int {
	v := map[string]string{}
	for len(args) >= 2 && strings.HasPrefix(args[0], "--") {
		if _, dup := v[args[0]]; dup {
			return gateUsage
		}
		v[args[0]] = args[1]
		args = args[2:]
	}
	client, top, link := v["--client"], v["--top"], v["--link"]
	nixArgs, err := RealizeArgs(top, link)
	if len(args) != 0 || len(v) != 3 || err != nil || !clientOK(client) ||
		!buildIDPattern.MatchString(os.Getenv(MarkerVariable)) || fd3 == nil {
		fmt.Fprintln(os.Stderr, "build-gate: invalid invocation; Nix not started")
		return gateUsage
	}
	var b [1]byte
	n, _ := io.ReadFull(fd3, b[:])
	_ = fd3.Close()
	if n != 1 || b[0] != gateRelease {
		return gateAborted
	}
	if err := execFn(client, append([]string{"nix-store"}, nixArgs...), os.Environ()); err != nil {
		fmt.Fprintln(os.Stderr, "build-gate: exec:", err)
		return gateUsage
	}
	return 0 // unreachable after a successful exec
}

// gateExec replaces the gate process with the client (same PID and start
// ticks). It is the only execve of this package; the boundary test allows
// it here only.
func gateExec(bin string, argv, env []string) error {
	if err := syscall.Exec(bin, argv, env); err != nil { //nolint:gosec // validated store client and fixed arguments
		return fmt.Errorf("exec %s: %w", bin, err)
	}
	return nil
}
