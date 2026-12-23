//go:build linux && (amd64 || arm64)

// Command lockprobe is a test-only driver for the stage 5b-3 lock
// observation (internal/hostbuild ObserveT4 over internal/hostbuild/lockobs).
// The lock-observation VM test runs it inside the real strata-controller
// service unit, so that the raw statx(2), O_PATH|O_NOFOLLOW and /proc/locks
// reads execute under the controller's own sandbox and seccomp filter. It
// is not part of the strata package and is not used by production code.
//
// Usage:
//
//	lockprobe census    STORE-DIR NAME...
//	lockprobe observe   [-loop D] [-interval D] [-host-kernel PATH] STORE-DIR OUTPUT...
//	lockprobe env       [-host-kernel PATH]
//	lockprobe proclocks
//
// Each result is one JSON line on stdout.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostbuild/lockobs"
)

type censusResult struct {
	Store    *hostbuild.Statx     `json:"store,omitempty"`
	Locks    []hostbuild.LockStat `json:"locks,omitempty"`
	StoreDev string               `json:"storeDev,omitempty"`
	Error    string               `json:"error,omitempty"`
	Errno    string               `json:"errno,omitempty"`
}

type sample struct {
	StartNs int64                   `json:"startNs"`
	EndNs   int64                   `json:"endNs"`
	Obs     hostbuild.T4Observation `json:"obs"`
	Plan    []hostbuild.PlannedLock `json:"plan,omitempty"`
}

func main() {
	if len(os.Args) < 2 {
		fail("usage: lockprobe census|observe ...")
	}
	switch os.Args[1] {
	case "census":
		census(os.Args[2:])
	case "observe":
		observe(os.Args[2:])
	case "env":
		environment(os.Args[2:])
	case "proclocks":
		proclocks()
	default:
		fail("unknown mode " + os.Args[1])
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "lockprobe:", msg)
	os.Exit(2)
}

func emit(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fail(err.Error())
	}
	fmt.Println(string(b))
}

func census(args []string) {
	if len(args) < 1 {
		fail("census STORE-DIR NAME...")
	}
	src := lockobs.Source{}
	st, locks, err := src.StatCensus(args[0], args[1:])
	if err != nil {
		r := censusResult{Error: err.Error()}
		var errno syscall.Errno
		if errors.As(err, &errno) {
			r.Errno = errnoName(errno)
		}
		emit(r)
		return
	}
	r := censusResult{Store: &st, Locks: locks}
	mi, err := src.Mountinfo()
	if err != nil {
		r.Error = "mountinfo: " + err.Error()
	} else if d, err := hostbuild.MountDevice(mi, st.MntID); err != nil {
		r.Error = "mount device: " + err.Error()
	} else {
		r.StoreDev = d.String()
	}
	emit(r)
}

func errnoName(e syscall.Errno) string {
	switch e {
	case syscall.ENOENT:
		return "ENOENT"
	case syscall.EACCES:
		return "EACCES"
	case syscall.ELOOP:
		return "ELOOP"
	case syscall.ENOTDIR:
		return "ENOTDIR"
	case syscall.EPERM:
		return "EPERM"
	default:
		return fmt.Sprintf("errno %d", int(e))
	}
}

func observe(args []string) {
	fs := flag.NewFlagSet("observe", flag.ExitOnError)
	loop := fs.Duration("loop", 0, "repeat for this long (0: once)")
	interval := fs.Duration("interval", 50*time.Millisecond, "pause between observations")
	hostKernel := fs.String("host-kernel", lockobs.DefaultHostKernelPath, "host kernel identity declaration")
	if err := fs.Parse(args); err != nil {
		fail(err.Error())
	}
	if fs.NArg() < 2 {
		fail("observe STORE-DIR OUTPUT...")
	}
	dir := fs.Arg(0)
	var plan []hostbuild.PlannedLock
	for _, o := range fs.Args()[1:] {
		l, err := hostbuild.LockPath(dir, o)
		if err != nil {
			fail(err.Error())
		}
		plan = append(plan, l)
	}
	cfg := config(*hostKernel)
	src := lockobs.Source{}
	end := time.Now().Add(*loop)
	first := true
	for {
		s := sample{StartNs: time.Now().UnixNano()}
		s.Obs = hostbuild.ObserveT4(src, dir, plan, cfg)
		s.EndNs = time.Now().UnixNano()
		if first {
			s.Plan = plan
			first = false
		}
		emit(s)
		if *loop == 0 || time.Now().After(end) {
			return
		}
		time.Sleep(*interval)
	}
}

// config is the production configuration: the compiled-in support list and
// the host's declaration (nil if unreadable, so T4 can't be established).
func config(path string) hostbuild.T4Config {
	cfg := hostbuild.T4Config{Kernels: hostbuild.VerifiedKernels()}
	h, err := lockobs.ReadHostKernel(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "lockprobe: host kernel identity:", err)
		return cfg
	}
	cfg.Host = h
	return cfg
}

// environment prints the raw N35/N36 evidence and the host declaration.
func environment(args []string) {
	fs := flag.NewFlagSet("env", flag.ExitOnError)
	hostKernel := fs.String("host-kernel", lockobs.DefaultHostKernelPath, "host kernel identity declaration")
	if err := fs.Parse(args); err != nil {
		fail(err.Error())
	}
	env, err := lockobs.Source{}.Environment()
	out := map[string]any{}
	if err != nil {
		out["error"] = err.Error()
	}
	id, idErr := hostbuild.ParseBuildID(env.KernelNotes)
	out["release"], out["machine"], out["buildId"] = env.UnameRelease, env.UnameMachine, id
	if idErr != nil {
		out["buildIdError"] = idErr.Error()
	}
	out["procMagic"], out["procDev"], out["procSelf"], out["getpid"] = env.ProcMagic, env.ProcDev, env.ProcSelf, env.Getpid
	out["pidNsMagic"], out["pidNsIno"] = env.PIDNSMagic, env.PIDNSIno
	for _, line := range strings.Split(string(env.Status), "\n") {
		if strings.HasPrefix(line, "NSpid:") {
			out["nspid"] = strings.TrimSpace(strings.TrimPrefix(line, "NSpid:"))
		}
	}
	h, err := lockobs.ReadHostKernel(*hostKernel)
	if err != nil {
		out["hostKernelError"] = err.Error()
	} else {
		out["hostKernel"] = h
	}
	emit(out)
}

// proclocks prints this process's raw view of /proc/locks (parsed entries,
// no decision), to show what an observer in its namespace can see.
func proclocks() {
	r, err := lockobs.Source{}.ReadProcLocks()
	if err != nil {
		emit(map[string]any{"error": err.Error()})
		return
	}
	e, err := hostbuild.ParseProcLocks(r.Data)
	out := map[string]any{"bytes": len(r.Data), "more": r.More, "entries": e}
	if err != nil {
		out["parseError"] = err.Error()
	}
	emit(out)
}
