package hostexec

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// MaxMonitorLog bounds the raw build-client stream kept in monitor.log.
// Beyond it the monitor is incomplete (the evidence can't be preserved)
// and the client is killed.
const MaxMonitorLog = 256 << 20

// streamResult is what reading the client's stderr produced.
type streamResult struct {
	Sha256   string
	End      hostbuild.StreamEnd
	Overflow bool // MaxMonitorLog exceeded
	ReadErr  error
}

// readStream reads the internal-json stream to EOF (§6): each complete
// line goes to the monitor and the raw bytes to log (bounded). onFirst is
// called once, on the first violation or invalid record, or on overflow, so
// the caller can kill the client; reading continues to EOF either way.
func readStream(r io.Reader, mon *hostbuild.StreamMonitor, log io.Writer, limit int64, onFirst func(reason string)) streamResult {
	h := sha256.New()
	br := bufio.NewReaderSize(r, 64<<10)
	var res streamResult
	var total int64
	signaled := false
	signal := func(reason string) {
		if !signaled {
			signaled = true
			onFirst(reason)
		}
	}
	var line []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		total += int64(len(chunk))
		_, _ = h.Write(chunk)
		if total <= limit {
			_, _ = log.Write(chunk)
		} else if !res.Overflow {
			res.Overflow = true
			signal("monitor-overflow")
		}
		complete := len(chunk) > 0 && chunk[len(chunk)-1] == '\n'
		if !tooLong {
			line = append(line, chunk...)
			if len(line) > hostbuild.MaxRecordBytes+1 {
				tooLong, line = true, nil
			}
		}
		if complete {
			if tooLong {
				// One invalid record (§6: line > 1 MiB).
				big := bytes.Repeat([]byte{'x'}, hostbuild.MaxRecordBytes+1)
				if mon.Record(big) {
					signal("violation")
				}
			} else if mon.Record(bytes.TrimSuffix(line, []byte("\n"))) {
				signal("violation")
			}
			if mon.Invalid() != "" {
				signal("violation")
			}
			line, tooLong = nil, false
		}
		switch {
		case err == nil, errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			res.End = hostbuild.StreamEnd{EOF: true, LastLineComplete: len(line) == 0 && !tooLong}
		default:
			res.ReadErr = err
			res.End = hostbuild.StreamEnd{}
		}
		res.Sha256 = hex.EncodeToString(h.Sum(nil))
		return res
	}
}

// Rules of T2 and T3 (§8): the self-exit rule and the idle rule.
const (
	ReasonSelfExit = "self-exit: the client exited by itself after a complete, balanced stream; daemon unchanged"
	ReasonIdle     = "idle: the nix-daemon cgroup subtree is exactly {MainPID}"
)

// selfExit is the self-exit rule (§8 T2, T3): the client exited by itself
// (Path A, an exit status, not killed by anyone), the monitor is complete
// with every build start stopped and no violation, and the daemon
// invocation is unchanged. Never after a restart (Path B never qualifies).
func selfExit(exit *hostbuild.ClientExit, killReason string, mon *hostbuild.Monitor, before, after string) bool {
	return exit != nil && exit.Code != nil && exit.Signal == "" && killReason == "" &&
		mon != nil && mon.Status == hostbuild.MonitorComplete && mon.UnbalancedStarts != nil && *mon.UnbalancedStarts == 0 &&
		mon.Violation == "" && before != "" && before == after
}

// Observer reads the termination evidence sources.
type Observer interface {
	// DaemonProcs returns every PID in the nix-daemon.service cgroup
	// subtree (all cgroup.procs, recursively).
	DaemonProcs() ([]int, error)
	// T4 observes the planned output locks (§8.1–8.4).
	T4(locks []hostbuild.PlannedLock) hostbuild.T4Observation
}

// idle is the idle rule: the daemon subtree is exactly {mainPID}. Any read
// error, an unknown MainPID or any other process is "not established".
func idle(obs Observer, mainPID int) hostbuild.Condition {
	if mainPID <= 0 {
		return hostbuild.Condition{Reason: "daemon MainPID unknown"}
	}
	procs, err := obs.DaemonProcs()
	if err != nil {
		return hostbuild.Condition{Reason: "daemon cgroup unreadable: " + err.Error()}
	}
	others := []int{}
	seenMain := false
	for _, p := range procs {
		if p == mainPID {
			seenMain = true
		} else {
			others = append(others, p)
		}
	}
	sort.Ints(others)
	switch {
	case !seenMain:
		return hostbuild.Condition{Reason: fmt.Sprintf("MainPID %d not in the daemon cgroup", mainPID)}
	case len(others) > 0:
		return hostbuild.Condition{Reason: fmt.Sprintf("daemon cgroup has other processes %v", others)}
	}
	return hostbuild.Condition{Established: true, Reason: ReasonIdle}
}

// Window parameters (§2.1; D9).
const (
	WindowInterval = 250 * time.Millisecond
	WindowBound    = 120 * time.Second
)

// windowInput is what the window needs.
type windowInput struct {
	// Ctx, if set, interrupts the window (a resolve's controller
	// shutdown, D6): checked before every observation. Nil (the
	// realization window): never interrupted.
	Ctx      context.Context //nolint:containedctx // an input of one call
	Observer Observer
	MainPID  int
	SelfExit bool
	Locks    []hostbuild.PlannedLock
	Now      func() time.Time
	Sleep    func(time.Duration)
	Interval time.Duration
	Bound    time.Duration
	// Fault is the test-only fault point hit after each observation is
	// taken and before the window decides whether T2–T4 are all
	// established (FaultWindowObservation for the realization window;
	// empty for the resolve window: none). Without the faultinject build
	// tag faultpoint.Hit is a no-op.
	Fault string
}

// FaultWindowObservation is the realization window's in-window fault
// point (S8-MON6): reached with nixGate held exclusively, after T2, T3 and
// T4 have been observed and the observation appended, before the
// completion and bound checks. Nothing of the window is durable there:
// observations and termination reach evidence only through commit, after
// exec-after-window and exec-after-build-root.
const FaultWindowObservation = "exec-window-after-observation"

// observeWindow is §2.1 step 4: observe T2, T3 and T4 every Interval,
// stopping at the first observation in which all three are established,
// or after Bound. Every observation is returned; the last is the
// termination evidence. A timeout is "not established", never success.
// The caller holds nixGate exclusively. interrupted reports that Ctx
// ended the window before it completed (neither all established nor the
// bound reached): its observations are incomplete and never evidence.
func observeWindow(in windowInput) (out []hostbuild.Observation, interrupted bool) {
	start := in.Now()
	for {
		if in.Ctx != nil && in.Ctx.Err() != nil {
			return out, true
		}
		var t2, t3 hostbuild.Condition
		if in.SelfExit {
			t2 = hostbuild.Condition{Established: true, Reason: ReasonSelfExit}
			t3 = t2
		} else {
			t2 = idle(in.Observer, in.MainPID)
			t3 = t2
		}
		t4 := in.Observer.T4(in.Locks)
		o := hostbuild.Observation{At: in.Now().UTC(), T2: &t2, T3: &t3, T4: &t4}
		out = append(out, o)
		if in.Fault != "" {
			faultpoint.Hit(in.Fault)
		}
		if t2.Established && t3.Established && t4.Established {
			return out, false
		}
		if in.Now().Sub(start)+in.Interval > in.Bound {
			return out, false
		}
		in.Sleep(in.Interval)
	}
}
