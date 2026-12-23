package hostexec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Startup recovery of the realization step (§2 "Startup recovery", §9.2,
// §12.4). It runs before hostroots.Recover (which settles builds without
// GATE and then the roots):
//
//   - TERMINAL present: nothing (terminal records are final, §12.5);
//   - no GATE: nothing here (Nix never started; hostroots: FAILED
//     interrupted-before-build);
//   - EVIDENCE committed, no TERMINAL: TERMINAL = Classify(that snapshot),
//     the live result;
//   - GATE without committed EVIDENCE: Path B is evaluated and journaled
//     (PATH_B), and a snapshot with controllerRestartedBeforeEvidenceComplete
//     is committed: UNCERTAIN controller-restart (row 2). Never re-run.
//
// Recovery never moves a build to SUCCEEDED by itself and never reopens
// admission (only §9.3 resolution and ROOTS_RELEASED do).

// RecoverResult is what recovery did.
type RecoverResult struct {
	Decision       string                    `json:"decision"`
	Classification *hostbuild.Classification `json:"classification,omitempty"`
	PathB          *PathBResult              `json:"pathB,omitempty"`
}

// Recovery decisions.
const (
	DecisionNone      = "none"
	DecisionTerminal  = "terminal-from-committed-evidence"
	DecisionPathB     = "uncertain-controller-restart"
	DecisionUnchanged = "terminal-unchanged"
)

// Recover settles the realization step of one build at startup.
func (x *Executor) Recover(j *buildjournal.Journal) (RecoverResult, error) {
	if c := j.Corrupt(); c != "" {
		// journal-corrupt: never appended to (§12.3); blocks admission.
		return RecoverResult{Decision: DecisionNone}, nil
	}
	if err := j.RepairHead(); err != nil {
		// Refused in this process (R-S slice 3), or head.json's repair
		// (adoption of a record beyond it, slice 4) failed.
		return RecoverResult{}, fmt.Errorf("realization recovery: %w", err)
	}
	v := view(j)
	switch {
	case v.terminal:
		return RecoverResult{Decision: DecisionUnchanged}, nil
	case v.gate == nil:
		return RecoverResult{Decision: DecisionNone}, nil
	}
	if v.evidenceN > 0 {
		if ev, err := readCommitted(j.Dir(), v.evidenceN, v.evidenceH); err == nil {
			c, err := x.terminal(j, ev, int(v.evidenceN))
			return RecoverResult{Decision: DecisionTerminal, Classification: &c}, err
		} else if _, rerr := j.Append("RECOVERY", "recovery", 0, map[string]any{
			"observed": "committed evidence unreadable: " + truncate(err.Error(), 400), "decision": DecisionPathB,
		}); rerr != nil {
			return RecoverResult{}, fmt.Errorf("journaling RECOVERY: %w", rerr)
		}
	}
	reg, err := j.Registration()
	if err != nil {
		return RecoverResult{}, fmt.Errorf("registration: %w", err)
	}
	in := x.pathBInput(reg.BuildID, v.gate)
	pb := EvaluatePathB(in)
	if _, err := j.Append("PATH_B", "recovery", 0, map[string]any{
		"b1": pb.B1, "b2": pb.B2, "b3": pb.B3, "b4": pb.B4, "b5": pb.B5.Outcome,
		"b5Reason": pb.B5.Reason, "b5Listed": pb.B5.Listed, "b5InScope": pb.B5.InScope, "b5Read": pb.B5.Read,
		"b5Vanished": pb.B5.Vanished, "b5Confirmed": pb.B5.Confirmed, "b5Zombies": pb.B5.Zombies,
		"established": pb.Established, "recordedInvocation": v.gate.Invocation, "invocation": in.Invocation,
		"unitInvocation": in.UnitInvocation, "recordedBootId": v.gate.BootID, "bootId": in.BootID, "reasons": pb.Reasons,
	}); err != nil {
		return RecoverResult{}, fmt.Errorf("journaling PATH_B: %w", err)
	}
	faultpoint.Hit("recover-after-pathb")
	path := hostbuild.T1PathB
	t1 := &hostbuild.T1{Path: path, PathB: &hostbuild.PathB{Established: pb.Established, B5: pb.B5.Outcome}}
	ev := hostbuild.Evidence{
		Schema: hostbuild.EvidenceSchema, ControllerRestartedBeforeEvidenceComplete: true,
		CommittedAt: x.now().UTC(), ControllerInvocation: x.Invocation, BootID: x.BootID,
		Client: &hostbuild.Client{
			Identity: &hostbuild.ClientIdentity{PID: v.gate.PID, StartTicks: v.gate.StartTicks, BootID: v.gate.BootID},
			Gate:     &hostbuild.Gate{Released: v.gateOK},
			T1:       t1,
		},
	}
	// The first number above any committed one with neither a file nor a
	// temporary file: a crash between an evidence file's rename and its
	// EVIDENCE record leaves a file that is never read as evidence (§12.5)
	// and is kept (5b-8b; it made every startup recovery fail before).
	n := freeNumberFrom(j.Dir(), "evidence", int(v.evidenceN)+1)
	c, err := x.commit(j, ev, n)
	return RecoverResult{Decision: DecisionPathB, Classification: &c, PathB: &pb}, err
}

func readCommitted(buildDir string, n int64, want string) (hostbuild.Evidence, error) {
	data, err := os.ReadFile(filepath.Join(buildDir, "evidence", strconv.FormatInt(n, 10)+".json")) //nolint:gosec // the build directory
	if err != nil {
		return hostbuild.Evidence{}, fmt.Errorf("reading evidence %d: %w", n, err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != want {
		return hostbuild.Evidence{}, fmt.Errorf("evidence %d does not match its EVIDENCE record", n)
	}
	ev, err := hostbuild.DecodeEvidence(data)
	if err != nil {
		return hostbuild.Evidence{}, fmt.Errorf("evidence %d: %w", n, err)
	}
	return ev, nil
}

func (x *Executor) pathBInput(id string, gate *GateRecord) PathBInput {
	if x.PathB != nil {
		return x.PathB(id, gate)
	}
	return RealPathBInput(id, gate, x.Invocation, x.unitInvocation(), x.BootID, x.now)
}

// RealPathBInput reads the real system: the controller's own unit cgroup,
// the recorded client's identity and the B5 scan of /proc. unitInvocation
// is systemd's current InvocationID of the controller's unit.
func RealPathBInput(id string, gate *GateRecord, invocation, unitInvocation, bootID string, now func() time.Time) PathBInput {
	self := os.Getpid()
	return PathBInput{
		Gate: gate, Invocation: invocation, UnitInvocation: unitInvocation, BootID: bootID, Self: self,
		OwnCgroupProcs: ownCgroupProcs(),
		ClientTicks: func(pid int) (uint64, error) {
			t, err := nixexec.StartTicks(pid)
			if err != nil && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)) {
				return 0, errVanished
			}
			return t, err //nolint:wrapcheck // described by the caller
		},
		B5: Scanner{Root: "/proc", UID: os.Getuid(), Self: self, Now: now, Bound: 10 * time.Second}.Scan(id),
	}
}

// ownCgroupProcs reads the controller unit's cgroup.procs (cgroup v2):
// nil if unreadable.
func ownCgroupProcs() []int {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "0::")
	if !ok || strings.Contains(path, "\n") {
		return nil
	}
	procs, err := readProcs(filepath.Join("/sys/fs/cgroup", path, "cgroup.procs"))
	if err != nil {
		return nil
	}
	return procs
}

func readProcs(p string) ([]int, error) {
	b, err := os.ReadFile(p) //nolint:gosec // cgroup files
	if err != nil {
		return nil, err //nolint:wrapcheck // described by the caller
	}
	var out []int
	for _, l := range bytes.Fields(b) {
		v, err := strconv.Atoi(string(l))
		if err != nil {
			return nil, fmt.Errorf("%s: %q", p, l)
		}
		out = append(out, v)
	}
	return out, nil
}

// DaemonCgroup is nix-daemon.service's cgroup (S4: readable from the
// controller sandbox).
const DaemonCgroup = "/sys/fs/cgroup/system.slice/nix-daemon.service"

// CgroupObserver is the real Observer: the daemon subtree's cgroup.procs
// and the T4 lock observation.
type CgroupObserver struct {
	Root string // DaemonCgroup
	T4F  func(locks []hostbuild.PlannedLock) hostbuild.T4Observation
}

// DaemonProcs implements Observer: every cgroup.procs below Root.
func (o CgroupObserver) DaemonProcs() ([]int, error) {
	var all []int
	err := filepath.WalkDir(o.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			procs, err := readProcs(filepath.Join(p, "cgroup.procs"))
			if err != nil {
				return err
			}
			all = append(all, procs...)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", o.Root, err)
	}
	return all, nil
}

// T4 implements Observer.
func (o CgroupObserver) T4(locks []hostbuild.PlannedLock) hostbuild.T4Observation {
	return o.T4F(locks)
}
