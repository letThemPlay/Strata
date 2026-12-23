package hostexec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Path B (§9.2): T1 after a controller restart, only if B1–B6 hold.

// B5Scan is the outcome of the supplementary marker scan, with its counts.
type B5Scan struct {
	Outcome   string `json:"outcome"` // hostbuild.B5Clean, B5Found, B5Ambiguous
	Reason    string `json:"reason,omitempty"`
	Listed    int    `json:"listed"`
	InScope   int    `json:"inScope"`
	Read      int    `json:"read"`
	Vanished  int    `json:"vanished"`
	Confirmed int    `json:"confirmed"`
	Zombies   int    `json:"zombies"`
	Passes    int    `json:"passes"`
}

// MaxEnviron bounds one environ read (§9.2 step 4).
const MaxEnviron = 4 << 20

// Scanner is the B5 scan over a procfs (Root, "/proc" in production).
type Scanner struct {
	Root  string
	UID   int
	Self  int
	Now   func() time.Time
	Bound time.Duration // 10 s
}

type procEntry struct {
	ticks uint64
}

// errVanished: the process went away during the read.
var errVanished = errors.New("vanished")

// Scan runs steps 1–7 of §9.2 for the marker STRATA_BUILD_ID=<id>.
func (s Scanner) Scan(id string) B5Scan {
	marker := []byte(nixexec.MarkerVariable + "=" + id)
	start := s.Now()
	res := B5Scan{Outcome: hostbuild.B5Clean}
	ambiguous := func(format string, a ...any) B5Scan {
		res.Outcome, res.Reason = hostbuild.B5Ambiguous, fmt.Sprintf(format, a...)
		return res
	}
	scanned := map[int]procEntry{}
	vanished := map[int]bool{}
	for pass := 1; ; pass++ {
		res.Passes = pass
		if s.Now().Sub(start) > s.Bound {
			return ambiguous("scan exceeded %s", s.Bound)
		}
		pids, err := s.list() // step 1
		if err != nil {
			return ambiguous("listing %s: %v", s.Root, err)
		}
		if pass == 1 {
			res.Listed = len(pids)
			if !contains(pids, s.Self) { // step 2
				return ambiguous("own PID %d not in the listing", s.Self)
			}
		}
		listed := map[int]bool{}
		for _, p := range pids {
			listed[p] = true
		}
		added := false
		// Step 6: a vanished PID must be absent, or present with other
		// start ticks (reuse; then scanned as a new process).
		for p := range vanished {
			if !listed[p] {
				res.Confirmed++
				delete(vanished, p)
				continue
			}
			ticks, err := s.startTicks(p)
			switch {
			case errors.Is(err, errVanished):
				res.Confirmed++
				delete(vanished, p)
			case err != nil:
				return ambiguous("re-reading %d: %v", p, err)
			default:
				// Present again (reused, or it reappeared): scan it anew.
				_ = ticks
				delete(vanished, p)
				delete(scanned, p)
			}
		}
		for _, p := range pids {
			if e, ok := scanned[p]; ok {
				if t, err := s.startTicks(p); err == nil && t == e.ticks {
					continue
				}
			}
			added = true
			out, ticks, err := s.scanOne(p, marker, &res)
			switch {
			case errors.Is(err, errVanished):
				vanished[p] = true
				res.Vanished++
			case err != nil:
				return ambiguous("%v", err)
			case out == hostbuild.B5Found:
				res.Outcome, res.Reason = hostbuild.B5Found, fmt.Sprintf("process %d carries the marker", p)
				return res
			default:
				scanned[p] = procEntry{ticks: ticks}
			}
		}
		if _, ok := scanned[s.Self]; !ok { // step 2: own environ read
			return ambiguous("own environment not read")
		}
		if !added && len(vanished) == 0 {
			if s.Now().Sub(start) > s.Bound { // step 7: the whole scan
				return ambiguous("scan exceeded %s", s.Bound)
			}
			return res
		}
		if pass >= 3 {
			return ambiguous("not settled after 3 passes")
		}
	}
}

func contains(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// list reads the complete /proc listing (getdents64 until it returns 0).
func (s Scanner) list() ([]int, error) {
	f, err := os.Open(s.Root)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by the caller
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by the caller
	}
	var pids []int
	for _, n := range names {
		if p, err := strconv.Atoi(n); err == nil && p > 0 && strconv.Itoa(p) == n {
			pids = append(pids, p)
		}
	}
	return pids, nil
}

func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}

func (s Scanner) read(p int, name string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Join(s.Root, strconv.Itoa(p), name)) //nolint:gosec // procfs (or a test fixture) entries
	if err != nil {
		if gone(err) {
			return nil, errVanished
		}
		return nil, err //nolint:wrapcheck // described by the caller
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil && gone(err):
		return nil, errVanished
	case err != nil:
		return nil, err //nolint:wrapcheck // described by the caller
	case int64(len(b)) > limit:
		return nil, fmt.Errorf("%s/%d/%s exceeds %d bytes", s.Root, p, name, limit)
	}
	return b, nil
}

func (s Scanner) startTicks(p int) (uint64, error) {
	b, err := s.read(p, "stat", 4096)
	if err != nil {
		return 0, err
	}
	return nixexec.ParseStartTicks(b) //nolint:wrapcheck // described by the caller
}

// scanOne is steps 3–5 for one PID.
func (s Scanner) scanOne(p int, marker []byte, res *B5Scan) (string, uint64, error) {
	status, err := s.read(p, "status", 1<<16)
	if err != nil {
		if errors.Is(err, errVanished) {
			return "", 0, err
		}
		return "", 0, fmt.Errorf("status of %d: %w", p, err)
	}
	uids, ok := uidLine(status)
	if !ok {
		return "", 0, fmt.Errorf("status of %d: unparseable Uid line", p)
	}
	stat, err := s.read(p, "stat", 4096)
	if err != nil {
		if errors.Is(err, errVanished) {
			return "", 0, err
		}
		return "", 0, fmt.Errorf("stat of %d: %w", p, err)
	}
	ticks, err := nixexec.ParseStartTicks(stat)
	if err != nil {
		return "", 0, fmt.Errorf("stat of %d: %w", p, err)
	}
	inScope := false
	for _, u := range uids {
		inScope = inScope || u == s.UID
	}
	if !inScope && p != s.Self {
		return hostbuild.B5Clean, ticks, nil
	}
	res.InScope++
	if st := procState(stat); st == "Z" || st == "X" {
		res.Zombies++ // exited: terminated
		return hostbuild.B5Clean, ticks, nil
	}
	env, err := s.read(p, "environ", MaxEnviron)
	if err != nil {
		if errors.Is(err, errVanished) {
			return "", 0, err
		}
		return "", 0, fmt.Errorf("environ of %d: %w", p, err)
	}
	if len(env) > 0 && env[len(env)-1] != 0 {
		return "", 0, fmt.Errorf("environ of %d: no final NUL (partial)", p)
	}
	res.Read++
	for _, e := range bytes.Split(env, []byte{0}) {
		if bytes.Equal(e, marker) {
			return hostbuild.B5Found, ticks, nil
		}
	}
	return hostbuild.B5Clean, ticks, nil
}

// uidLine parses `Uid:\t<real>\t<effective>\t<saved>\t<fs>`.
func uidLine(status []byte) ([]int, bool) {
	for _, l := range strings.Split(string(status), "\n") {
		rest, ok := strings.CutPrefix(l, "Uid:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) != 4 {
			return nil, false
		}
		out := make([]int, 4)
		for i, x := range f {
			v, err := strconv.Atoi(x)
			if err != nil || v < 0 {
				return nil, false
			}
			out[i] = v
		}
		return out, true
	}
	return nil, false
}

func procState(stat []byte) string {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return ""
	}
	f := strings.Fields(string(stat[i+1:]))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// GateRecord is the recorded client identity (the GATE record, §9.1).
type GateRecord struct {
	PID        int
	StartTicks uint64
	BootID     string
	Invocation string // the controller invocation that started it
}

// ValidInvocation reports whether s has the form of a systemd invocation
// ID (128 bits, 32 lowercase hexadecimal characters).
func ValidInvocation(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// wellFormed: every identity field of the GATE record is present (N50:
// the invocation is supplementary; it never replaces PID, start ticks or
// boot ID, and none of them may be missing).
func (g *GateRecord) wellFormed() bool {
	return g != nil && g.PID > 0 && g.StartTicks > 0 && g.BootID != "" && ValidInvocation(g.Invocation)
}

// PathBInput is the current state Path B compares with the record.
type PathBInput struct {
	Gate *GateRecord // nil or malformed: Path B is not established
	// Invocation is the current controller invocation (INVOCATION_ID).
	Invocation string
	// UnitInvocation is the InvocationID systemd reports for the
	// controller's unit now ("" if it could not be read). Invocation must
	// equal it (N50: the invocation is the owning unit's, not merely an
	// environment value).
	UnitInvocation string
	BootID         string
	// OwnCgroupProcs is the controller unit's cgroup.procs (nil: unread).
	OwnCgroupProcs []int
	Self           int
	// ClientTicks reads the start ticks of a PID now (errVanished-style
	// errors: absent).
	ClientTicks func(pid int) (uint64, error)
	B5          B5Scan
}

// PathBResult is B1–B6 as journaled (PATH_B).
type PathBResult struct {
	B1, B2, B3, B4 bool
	B5             B5Scan
	Established    bool
	Reasons        []string
}

// EvaluatePathB evaluates B1–B5 independently (B6 is journaling them).
// A changed boot ID establishes B3 and B4 only, never B5.
func EvaluatePathB(in PathBInput) PathBResult {
	var r PathBResult
	r.B5 = in.B5
	if !in.Gate.wellFormed() || in.BootID == "" {
		// Fail closed: a missing or malformed identity field never lets
		// B1 or B4 hold (a PID of 0 must not read as "vanished").
		r.Reasons = append(r.Reasons, "GATE record or current boot ID missing or malformed (pid, startTicks, bootId, invocation)")
		return r
	}
	rebooted := in.BootID != in.Gate.BootID
	current := ValidInvocation(in.Invocation) && in.Invocation == in.UnitInvocation
	r.B1 = current && in.Invocation != in.Gate.Invocation
	r.B2 = r.B1
	switch {
	case !current:
		r.Reasons = append(r.Reasons, "B1/B2: the current controller invocation is missing, malformed or not the unit's InvocationID")
	case !r.B1:
		r.Reasons = append(r.Reasons, "B1/B2: the recorded controller invocation is still current")
	}
	switch {
	case rebooted:
		r.B3 = true
	case in.OwnCgroupProcs == nil:
		r.Reasons = append(r.Reasons, "B3: own cgroup.procs unreadable")
	case len(in.OwnCgroupProcs) == 1 && in.OwnCgroupProcs[0] == in.Self:
		r.B3 = true
	default:
		r.Reasons = append(r.Reasons, fmt.Sprintf("B3: own cgroup has %v", in.OwnCgroupProcs))
	}
	switch {
	case rebooted:
		r.B4 = true
	default:
		t, err := in.ClientTicks(in.Gate.PID)
		switch {
		case errors.Is(err, errVanished):
			r.B4 = true
		case err != nil:
			r.Reasons = append(r.Reasons, "B4: client identity unreadable: "+err.Error())
		case t != in.Gate.StartTicks:
			r.B4 = true // PID reused by another process
		default:
			r.Reasons = append(r.Reasons, fmt.Sprintf("B4: process %d with the recorded start ticks exists", in.Gate.PID))
		}
	}
	if in.B5.Outcome != hostbuild.B5Clean {
		r.Reasons = append(r.Reasons, "B5: "+in.B5.Outcome+": "+in.B5.Reason)
	}
	r.Established = r.B1 && r.B2 && r.B3 && r.B4 && in.B5.Outcome == hostbuild.B5Clean
	return r
}
