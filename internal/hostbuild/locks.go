package hostbuild

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Planned output-lock observation, T4 (§8.1–8.4, stage 5b-3).
//
// This file is pure: the filesystem, /proc and statx(2) are reached only
// through LockSource, implemented for Linux in internal/hostbuild/lockobs
// and by fixtures in tests. The rules:
//
//   - The lock path is lexical: L(o) = <realStoreDir>/<base(o)>.lock. The
//     output is never resolved ([C] toRealPath; K7 accepted).
//   - A present lock must be a regular file on the store directory's mount;
//     the store device is that mount's maj:min from the caller's own
//     mountinfo, never stx_dev or st_dev ([D] K2, K7).
//   - /proc/locks is valid only as one read of the whole file, followed by a
//     read of 0 bytes, shorter than a page ([D] K1).
//   - Two consecutive valid observations must agree on the store device's
//     entries, bracketed by two identical statx/mountinfo passes; otherwise
//     the observation is repeated, at most MaxT4Attempts times in all.
//   - A missing lock counts as not held only if there is no entry at all on
//     the store device (D13, §8.4).
//   - Prerequisites (t4prereq.go), before and after every attempt: the
//     running kernel is a verified build declared by the host (N35), and the
//     procfs instance read belongs to the initial PID namespace, in which
//     /proc/locks hides no local lock (N36).
//
// T4 is instantaneous evidence about the planned locks only. It never
// establishes T1, T2 or T3 (§8).

// MaxT4Attempts bounds the repetitions of §8.3 steps 1–3.
const MaxT4Attempts = 3

// ProcLocksReadSize is the size of the single /proc/locks read (§8.3).
const ProcLocksReadSize = 1 << 20

// ErrLockPlan reports an invalid planned lock set; no observation is made.
var ErrLockPlan = errors.New("invalid planned lock set")

// File types reported by LockSource (statx stx_mode & S_IFMT).
const (
	ModeTypeMask    = 0o170000
	ModeTypeRegular = 0o100000
	ModeTypeDir     = 0o040000
	ModeTypeSymlink = 0o120000
)

// statx mask bits used by the observation (linux/stat.h).
const (
	StatxType  = 0x0001
	StatxIno   = 0x0100
	StatxMntID = 0x1000
)

// PlannedLock is one entry of the planned lock set: an output path and its
// lexical lock path.
type PlannedLock struct {
	Output string // store path of the output
	Name   string // base(o) + ".lock", relative to the store directory
	Path   string // L(o)
}

// validRealStoreDir accepts only the attested store directory form: an
// absolute, clean path without a trailing slash. §10.5 establishes
// "/nix/store"; tests use other directories through the same rule.
func validRealStoreDir(d string) bool {
	if !strings.HasPrefix(d, "/") || d == "/" || strings.HasSuffix(d, "/") {
		return false
	}
	for _, c := range strings.Split(d[1:], "/") {
		if c == "" || c == "." || c == ".." {
			return false
		}
	}
	return true
}

// LockPath returns L(o) for output path o (§8.1): realStoreDir, "/", the
// validated base name of o, ".lock". It is computed from the strings only;
// nothing is resolved, so a symbolic-link or absent output doesn't change
// it.
func LockPath(realStoreDir, output string) (PlannedLock, error) {
	if !validRealStoreDir(realStoreDir) {
		return PlannedLock{}, fmt.Errorf("%w: store directory %q", ErrLockPlan, realStoreDir)
	}
	if !ValidStorePath(output) {
		return PlannedLock{}, fmt.Errorf("%w: output %q is not a store path", ErrLockPlan, output)
	}
	name := strings.TrimPrefix(output, storeDir) + ".lock"
	return PlannedLock{Output: output, Name: name, Path: realStoreDir + "/" + name}, nil
}

// PlannedLocks returns the planned lock set (§8.1): L(o) for every output
// of every derivation in the build set, including outputs that weren't
// requested, sorted by path. Every build-set derivation must be in the
// closure and every output must have a known path (input-addressed; the
// planner refuses everything else, §5.1).
func PlannedLocks(realStoreDir string, c *Closure, buildSet []string) ([]PlannedLock, error) {
	if c == nil {
		return nil, fmt.Errorf("%w: no closure", ErrLockPlan)
	}
	seen := map[string]bool{}
	var out []PlannedLock
	for _, dp := range buildSet {
		d, ok := c.Derivations[dp]
		if !ok {
			return nil, fmt.Errorf("%w: %s is not in the closure", ErrLockPlan, dp)
		}
		if len(d.Outputs) == 0 {
			return nil, fmt.Errorf("%w: %s has no outputs", ErrLockPlan, dp)
		}
		for name, o := range d.Outputs {
			if o.Kind != OutputInputAddressed || o.Path == "" {
				return nil, fmt.Errorf("%w: output %s of %s has no known path", ErrLockPlan, name, dp)
			}
			l, err := LockPath(realStoreDir, o.Path)
			if err != nil {
				return nil, err
			}
			if !seen[l.Path] {
				seen[l.Path] = true
				out = append(out, l)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// ---- /proc/locks ----

// LockEntry is one /proc/locks line (§8.3 grammar). The ordinal is not
// kept: it can change when unrelated locks come and go.
type LockEntry struct {
	Waiter bool
	Type   string
	Mode   string
	Access string
	PID    int64
	Major  uint32
	Minor  uint32
	Inode  uint64
	Start  uint64
	End    string // decimal or "EOF"
}

func (e LockEntry) key() string {
	return fmt.Sprintf("%t %s %s %s %d %x:%x:%d %d %s", e.Waiter, e.Type, e.Mode, e.Access, e.PID, e.Major, e.Minor, e.Inode, e.Start, e.End)
}

var errLocksBad = errors.New("malformed /proc/locks")

// lockTokensKnown: exactly the type, mode and access tokens Linux 6.18.64
// prints (fs/locks.c lock_get_status, [C]; N34). Tokens it can print but
// that aren't accepted, so the observation is malformed: type ACCESS and
// UNKNOWN, mode *NOINODE* and UNKNOWN. Tokens it never prints (type
// BREAKING, mode MANDATORY) are rejected.
func lockTokensKnown(typ, mode, access string) bool {
	switch typ {
	case "FLOCK", "POSIX", "OFDLCK", "LEASE", "DELEG":
	default:
		return false
	}
	switch mode {
	case "ADVISORY", "ACTIVE", "BREAKING", "BREAKER":
	default:
		return false
	}
	switch access {
	case "READ", "WRITE", "UNLCK":
		return true
	}
	return false
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ParseProcLocks parses /proc/locks strictly. Every line must match
// `<n>: [-> ]<TYPE> <MODE> <ACCESS> <pid> <maj>:<min>:<ino> <start> <end>`
// (maj and min hexadecimal, ino decimal, pid decimal or -1, end decimal or
// EOF); the content must be empty or end in a newline. Any other line makes
// the whole observation malformed.
func ParseProcLocks(data []byte) ([]LockEntry, error) {
	if len(data) == 0 {
		return []LockEntry{}, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("%w: no final newline", errLocksBad)
	}
	lines := strings.Split(string(data[:len(data)-1]), "\n")
	out := make([]LockEntry, 0, len(lines))
	for i, line := range lines {
		e, err := parseLockLine(line)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d: %w", errLocksBad, i+1, err)
		}
		out = append(out, e)
	}
	return out, nil
}

func parseLockLine(line string) (LockEntry, error) {
	f := strings.Fields(line)
	var e LockEntry
	if len(f) < 8 {
		return e, errors.New("too few fields")
	}
	n, ok := strings.CutSuffix(f[0], ":")
	if !ok || !isDecimal(n) {
		return e, errors.New("bad ordinal")
	}
	f = f[1:]
	if f[0] == "->" {
		e.Waiter = true
		f = f[1:]
	}
	if len(f) != 7 {
		return e, errors.New("wrong field count")
	}
	e.Type, e.Mode, e.Access = f[0], f[1], f[2]
	if !lockTokensKnown(e.Type, e.Mode, e.Access) {
		return e, errors.New("unknown type, mode or access")
	}
	if f[3] == "-1" {
		e.PID = -1
	} else {
		if !isDecimal(f[3]) {
			return e, errors.New("bad pid")
		}
		p, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			return e, errors.New("bad pid")
		}
		e.PID = p
	}
	dev := strings.Split(f[4], ":")
	if len(dev) != 3 || !isHex(dev[0]) || !isHex(dev[1]) || !isDecimal(dev[2]) {
		return e, errors.New("bad device:inode")
	}
	maj, err1 := strconv.ParseUint(dev[0], 16, 32)
	minor, err2 := strconv.ParseUint(dev[1], 16, 32)
	ino, err3 := strconv.ParseUint(dev[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return e, errors.New("bad device:inode")
	}
	e.Major, e.Minor, e.Inode = uint32(maj), uint32(minor), ino
	if !isDecimal(f[5]) {
		return e, errors.New("bad start")
	}
	start, err := strconv.ParseUint(f[5], 10, 64)
	if err != nil {
		return e, errors.New("bad start")
	}
	e.Start = start
	if f[6] != "EOF" && !isDecimal(f[6]) {
		return e, errors.New("bad end")
	}
	e.End = f[6]
	return e, nil
}

// ---- mountinfo ----

// Device is a device number as maj:min.
type Device struct{ Major, Minor uint32 }

func (d Device) String() string { return fmt.Sprintf("%d:%d", d.Major, d.Minor) }

// MountDevice returns the maj:min of the single /proc/self/mountinfo entry
// whose mount ID is id (§8.2 step 4). Every line must parse (ID, parent ID,
// maj:min, the " - " separator); none or several entries with the ID, or
// any malformed line, is an error.
func MountDevice(mountinfo []byte, id uint64) (Device, error) {
	if len(mountinfo) == 0 || mountinfo[len(mountinfo)-1] != '\n' {
		return Device{}, errors.New("mountinfo is empty or truncated")
	}
	var found []Device
	for i, line := range strings.Split(string(mountinfo[:len(mountinfo)-1]), "\n") {
		f := strings.Fields(line)
		sep := -1
		for j, v := range f {
			if v == "-" {
				sep = j
				break
			}
		}
		if len(f) < 7 || sep < 6 || len(f) < sep+3 || !isDecimal(f[0]) || !isDecimal(f[1]) {
			return Device{}, fmt.Errorf("mountinfo line %d is malformed", i+1)
		}
		mm := strings.Split(f[2], ":")
		if len(mm) != 2 || !isDecimal(mm[0]) || !isDecimal(mm[1]) {
			return Device{}, fmt.Errorf("mountinfo line %d has a malformed maj:min", i+1)
		}
		mid, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			return Device{}, fmt.Errorf("mountinfo line %d is malformed", i+1)
		}
		maj, err1 := strconv.ParseUint(mm[0], 10, 32)
		minor, err2 := strconv.ParseUint(mm[1], 10, 32)
		if err1 != nil || err2 != nil {
			return Device{}, fmt.Errorf("mountinfo line %d has a malformed maj:min", i+1)
		}
		if mid == id {
			found = append(found, Device{uint32(maj), uint32(minor)})
		}
	}
	switch len(found) {
	case 0:
		return Device{}, fmt.Errorf("no mountinfo entry has mount ID %d", id)
	case 1:
		return found[0], nil
	default:
		return Device{}, fmt.Errorf("%d mountinfo entries have mount ID %d", len(found), id)
	}
}

// ---- the source ----

// Statx is the part of a statx(2) result the observation uses.
type Statx struct {
	Mask  uint32 // stx_mask
	Mode  uint32 // stx_mode
	Ino   uint64 // stx_ino
	MntID uint64 // stx_mnt_id
	// Dev is stx_dev_major:stx_dev_minor. It is reported for diagnosis
	// only and never used to associate locks: on an overlay store it is
	// not the device /proc/locks names ([D] K2, K7).
	Dev Device
}

// LockStat is the statx of one lock name relative to the store directory,
// with AT_SYMLINK_NOFOLLOW. Missing is ENOENT; any other failure is an
// error from StatCensus.
type LockStat struct {
	Missing bool
	Statx
}

// ProcLocksRead is one attempted single read of /proc/locks: the bytes of
// a read() of ProcLocksReadSize and whether the following read() returned
// more data.
type ProcLocksRead struct {
	Data []byte
	More bool
	// ProcDev is st_dev of the procfs instance read (it must be the one
	// Environment describes).
	ProcDev uint64
}

// LockSource is the system access T4 needs. Implementations do no
// interpretation.
type LockSource interface {
	// StatCensus opens storeDir once (O_PATH|O_DIRECTORY|O_NOFOLLOW),
	// statx()es it with AT_EMPTY_PATH (STATX_TYPE|STATX_INO|STATX_MNT_ID)
	// and every name relative to it with AT_SYMLINK_NOFOLLOW (same mask),
	// and closes it. The result has one LockStat per name, in order.
	StatCensus(storeDir string, names []string) (Statx, []LockStat, error)
	// Mountinfo returns the caller's /proc/self/mountinfo.
	Mountinfo() ([]byte, error)
	// ReadProcLocks performs one ProcLocksReadSize read of /proc/locks
	// and a second read.
	ReadProcLocks() (ProcLocksRead, error)
	// PageSize is sysconf(_SC_PAGESIZE).
	PageSize() int
	// Environment reads the evidence for the N35 and N36 prerequisites,
	// from the same procfs instance ReadProcLocks reads.
	Environment() (Environment, error)
}

// census is one statx/mountinfo pass (§8.3 steps 1 and 3).
type census struct {
	mntID uint64
	dev   Device
	locks []LockStat
}

func (c census) equal(o census) bool {
	if c.mntID != o.mntID || c.dev != o.dev || len(c.locks) != len(o.locks) {
		return false
	}
	for i := range c.locks {
		a, b := c.locks[i], o.locks[i]
		if a.Missing != b.Missing {
			return false
		}
		if !a.Missing && (a.Ino != b.Ino || a.MntID != b.MntID || a.Mode&ModeTypeMask != b.Mode&ModeTypeMask) {
			return false
		}
	}
	return true
}

// notEstablished is a reason T4 isn't established that a repetition can't
// fix (as opposed to a census change).
type notEstablished struct{ reason string }

func (e notEstablished) Error() string { return e.reason }

func fail(format string, a ...any) error { return notEstablished{fmt.Sprintf(format, a...)} }

const wantMask = StatxType | StatxIno | StatxMntID

func takeCensus(src LockSource, storeDir string, plan []PlannedLock) (census, error) {
	names := make([]string, len(plan))
	for i, p := range plan {
		names[i] = p.Name
	}
	st, locks, err := src.StatCensus(storeDir, names)
	if err != nil {
		return census{}, fail("statx of the store directory or a lock failed: %v", err)
	}
	if len(locks) != len(plan) {
		return census{}, fail("statx returned %d results for %d locks", len(locks), len(plan))
	}
	if st.Mask&wantMask != wantMask {
		return census{}, fail("statx of the store directory lacks requested fields (mask %#x)", st.Mask)
	}
	if st.Mode&ModeTypeMask != ModeTypeDir {
		return census{}, fail("the store directory is not a directory")
	}
	for i, l := range locks {
		if l.Missing {
			continue
		}
		switch {
		case l.Mask&wantMask != wantMask:
			return census{}, fail("statx of %s lacks requested fields (mask %#x)", plan[i].Path, l.Mask)
		case l.Mode&ModeTypeMask != ModeTypeRegular:
			return census{}, fail("%s is not a regular file (type %#o)", plan[i].Path, l.Mode&ModeTypeMask)
		case l.MntID != st.MntID:
			return census{}, fail("%s is on mount %d, the store directory on mount %d", plan[i].Path, l.MntID, st.MntID)
		}
	}
	mi, err := src.Mountinfo()
	if err != nil {
		return census{}, fail("mountinfo can't be read: %v", err)
	}
	dev, err := MountDevice(mi, st.MntID)
	if err != nil {
		return census{}, fail("store mount: %v", err)
	}
	return census{mntID: st.MntID, dev: dev, locks: locks}, nil
}

func prerequisites(src LockSource, cfg T4Config) (nsEvidence, error) {
	env, err := src.Environment()
	if err != nil {
		return nsEvidence{}, fail("kernel and PID namespace evidence can't be read: %v", err)
	}
	return checkPrerequisites(cfg, env)
}

// observeOnce is one valid single observation of /proc/locks (§8.3), from
// the procfs instance whose namespace was checked.
func observeOnce(src LockSource, pre nsEvidence) ([]LockEntry, int, error) {
	r, err := src.ReadProcLocks()
	if err != nil {
		return nil, 0, fail("/proc/locks can't be read: %v", err)
	}
	ps := src.PageSize()
	switch {
	case r.ProcDev != pre.procDev:
		return nil, 0, fail("/proc/locks was read from another procfs instance than the one checked (N36)")
	case r.More:
		return nil, 0, fail("/proc/locks needed more than one read")
	case ps <= 0:
		return nil, 0, fail("page size unknown")
	case len(r.Data) >= ps:
		return nil, 0, fail("/proc/locks is %d bytes, not shorter than a page (%d)", len(r.Data), ps)
	}
	e, err := ParseProcLocks(r.Data)
	if err != nil {
		return nil, 0, fail("%v", err)
	}
	return e, len(r.Data), nil
}

func onDevice(entries []LockEntry, d Device) []LockEntry {
	var out []LockEntry
	for _, e := range entries {
		if e.Major == d.Major && e.Minor == d.Minor {
			out = append(out, e)
		}
	}
	return out
}

func sameEntries(a, b []LockEntry) bool {
	if len(a) != len(b) {
		return false
	}
	ka := make([]string, len(a))
	kb := make([]string, len(b))
	for i := range a {
		ka[i], kb[i] = a[i].key(), b[i].key()
	}
	sort.Strings(ka)
	sort.Strings(kb)
	for i := range ka {
		if ka[i] != kb[i] {
			return false
		}
	}
	return true
}

// ObserveT4 performs the T4 observation of §8.3 for the planned lock set
// in realStoreDir. It never returns an error: every failure is a
// not-established result with its reason. Planned locks with an invalid
// form (not from PlannedLocks or LockPath for this directory) are refused
// as not established. The kernel support (N35) and PID namespace (N36)
// prerequisites are checked before and after every attempt; if either
// fails, or the evidence changes, T4 isn't established.
func ObserveT4(src LockSource, realStoreDir string, plan []PlannedLock, cfg T4Config) T4Observation {
	if len(plan) == 0 {
		return T4Observation{Reason: "empty planned lock set"}
	}
	for _, p := range plan {
		want, err := LockPath(realStoreDir, p.Output)
		if err != nil || want != p {
			return T4Observation{Reason: fmt.Sprintf("planned lock %q is not the lexical lock path of its output", p.Path)}
		}
	}
	var last string
	for attempt := 1; attempt <= MaxT4Attempts; attempt++ {
		obs, retry, reason := observeAttempt(src, realStoreDir, plan, cfg)
		if !retry {
			return obs
		}
		last = reason
	}
	return T4Observation{Reason: fmt.Sprintf("observation unstable after %d attempts: %s", MaxT4Attempts, last)}
}

// observeAttempt is §8.3 steps 1–6 once. retry is true when the census or
// the store-device entries changed between the bracketing passes.
func observeAttempt(src LockSource, storeDir string, plan []PlannedLock, cfg T4Config) (T4Observation, bool, string) {
	notEst := func(err error) (T4Observation, bool, string) {
		return T4Observation{Reason: err.Error()}, false, ""
	}
	pre, err := prerequisites(src, cfg)
	if err != nil {
		return notEst(err)
	}
	before, err := takeCensus(src, storeDir, plan)
	if err != nil {
		return notEst(err)
	}
	o1, n1, err := observeOnce(src, pre)
	if err != nil {
		return notEst(err)
	}
	o2, _, err := observeOnce(src, pre)
	if err != nil {
		return notEst(err)
	}
	after, err := takeCensus(src, storeDir, plan)
	if err != nil {
		return notEst(err)
	}
	post, err := prerequisites(src, cfg)
	if err != nil {
		return notEst(err)
	}
	if post != pre {
		return notEst(fail("kernel or PID namespace evidence changed during the observation"))
	}
	if !before.equal(after) {
		return T4Observation{}, true, "the store mount or a planned lock file changed during the observation"
	}
	d1, d2 := onDevice(o1, before.dev), onDevice(o2, before.dev)
	if !sameEntries(d1, d2) {
		return T4Observation{}, true, "the store device's /proc/locks entries changed between O1 and O2"
	}

	obs := T4Observation{
		StoreMountID:    before.mntID,
		StoreMountDev:   before.dev.String(),
		ProcLocksBytes:  n1,
		DeviceLockCount: len(d1),
		Locks:           make([]LockObs, len(plan)),
	}
	held := map[uint64]bool{}
	for _, e := range d1 {
		held[e.Inode] = true
	}
	var heldPaths, missingBlocked []string
	for i, p := range plan {
		l := before.locks[i]
		lo := LockObs{Path: p.Path, Present: !l.Missing}
		if !l.Missing {
			lo.MntID, lo.Inode = l.MntID, l.Ino
			lo.Held = held[l.Ino]
			if lo.Held {
				heldPaths = append(heldPaths, p.Path)
			}
		} else if len(d1) > 0 {
			// D13: a missing lock is "not held" only with no entry at all
			// on the store device; otherwise T4 isn't established. Held
			// stays false: nothing was observed for the missing file.
			missingBlocked = append(missingBlocked, p.Path)
		}
		obs.Locks[i] = lo
	}
	switch {
	case len(heldPaths) > 0:
		obs.Reason = "planned lock held: " + strings.Join(heldPaths, ", ")
	case len(missingBlocked) > 0:
		obs.Reason = fmt.Sprintf("planned lock missing while the store device has %d lock entries (D13): %s",
			len(d1), strings.Join(missingBlocked, ", "))
	default:
		obs.Established = true
		obs.Reason = "no planned lock held"
	}
	return obs, false, ""
}

// ValidLockName reports whether name is a single path component ending in
// ".lock" (the only form a LockSource accepts).
func ValidLockName(name string) bool {
	return len(name) > len(".lock") && strings.HasSuffix(name, ".lock") && !strings.ContainsAny(name, "/\x00")
}
