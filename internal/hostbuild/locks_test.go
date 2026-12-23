package hostbuild

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Fixture tests for the T4 observation (stage 5b-3, addendum §8.1–8.4).
// Fixture values follow the K7 spike (verification document §17): store
// mount ID 728 with maj:min 0:32 (two stacked overlay entries), lock files
// with stx_dev 0:33, /proc/locks naming them 00:20:<ino>. They are fixtures,
// not evidence; the spike evidence is reported separately.

const (
	fxStore   = "/nix/store"
	fxMount   = 728
	fxRegular = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-k7-regular"
	fxSymlink = "/nix/store/1123456789abcdfghijklmnpqrsvwxyz-k7-symlink"
	fxMoOut   = "/nix/store/2123456789abcdfghijklmnpqrsvwxyz-k7-mo"
	fxMoDev   = "/nix/store/3123456789abcdfghijklmnpqrsvwxyz-k7-mo-dev"
	fxBusybox = "/nix/store/4123456789abcdfghijklmnpqrsvwxyz-busybox-1.36.1"
)

var fxMountinfo = []byte(`24 1 253:0 / / rw,relatime shared:1 - ext4 /dev/vda rw
727 24 0:32 / /nix/store ro,relatime shared:2 - overlay overlay ro
728 727 0:32 / /nix/store rw,relatime shared:3 - overlay overlay rw
40 24 0:21 / /proc rw,nosuid shared:4 - proc proc rw
`)

func fxDir() Statx {
	return Statx{Mask: wantMask, Mode: ModeTypeDir | 0o775, Ino: 2, MntID: fxMount, Dev: Device{0, 32}}
}

func fxFile(ino uint64) LockStat {
	return LockStat{Statx: Statx{Mask: wantMask, Mode: ModeTypeRegular | 0o600, Ino: ino, MntID: fxMount, Dev: Device{0, 33}}}
}

var fxMissing = LockStat{Missing: true}

// fakeSource scripts a LockSource. Each call consumes the next element of
// its slice; the last element repeats.
type fakeSource struct {
	dirs       []Statx
	locks      [][]LockStat
	statErr    error
	mountinfos [][]byte
	mountErr   error
	reads      []ProcLocksRead
	readErr    error
	pageSize   int
	envs       []Environment
	envErr     error

	statCalls, mountCalls, readCalls, envCalls int
}

func (f *fakeSource) Environment() (Environment, error) {
	defer func() { f.envCalls++ }()
	if f.envErr != nil {
		return Environment{}, f.envErr
	}
	if len(f.envs) == 0 {
		return fxEnv(), nil
	}
	return script(f.envs, f.envCalls), nil
}

func script[T any](s []T, i int) T {
	if i >= len(s) {
		return s[len(s)-1]
	}
	return s[i]
}

func (f *fakeSource) StatCensus(_ string, names []string) (Statx, []LockStat, error) {
	defer func() { f.statCalls++ }()
	if f.statErr != nil {
		return Statx{}, nil, f.statErr
	}
	l := script(f.locks, f.statCalls)
	if len(l) != len(names) {
		return Statx{}, nil, fmt.Errorf("fixture has %d locks, asked for %d", len(l), len(names))
	}
	return script(f.dirs, f.statCalls), l, nil
}

func (f *fakeSource) Mountinfo() ([]byte, error) {
	defer func() { f.mountCalls++ }()
	if f.mountErr != nil {
		return nil, f.mountErr
	}
	return script(f.mountinfos, f.mountCalls), nil
}

func (f *fakeSource) ReadProcLocks() (ProcLocksRead, error) {
	defer func() { f.readCalls++ }()
	if f.readErr != nil {
		return ProcLocksRead{}, f.readErr
	}
	r := script(f.reads, f.readCalls)
	if r.ProcDev == 0 {
		r.ProcDev = fxProcDev
	}
	return r, nil
}

func (f *fakeSource) PageSize() int { return f.pageSize }

func locksText(lines ...string) ProcLocksRead {
	if len(lines) == 0 {
		return ProcLocksRead{Data: []byte{}}
	}
	return ProcLocksRead{Data: []byte(strings.Join(lines, "\n") + "\n")}
}

func newFake(locks []LockStat, procLocks ...ProcLocksRead) *fakeSource {
	if len(procLocks) == 0 {
		procLocks = []ProcLocksRead{locksText()}
	}
	return &fakeSource{
		dirs:       []Statx{fxDir()},
		locks:      [][]LockStat{locks},
		mountinfos: [][]byte{fxMountinfo},
		reads:      procLocks,
		pageSize:   4096,
	}
}

func plan(t *testing.T, outputs ...string) []PlannedLock {
	t.Helper()
	var p []PlannedLock
	for _, o := range outputs {
		l, err := LockPath(fxStore, o)
		if err != nil {
			t.Fatal(err)
		}
		p = append(p, l)
	}
	return p
}

func TestLockPathLexical(t *testing.T) {
	cases := []struct{ out, want string }{
		{fxRegular, fxRegular + ".lock"},
		// A symbolic-link output's lock is named after the output's own
		// path, never after its target (K7: realpath named busybox).
		{fxSymlink, fxSymlink + ".lock"},
		{fxMoDev, fxMoDev + ".lock"},
	}
	for _, c := range cases {
		l, err := LockPath(fxStore, c.out)
		if err != nil || l.Path != c.want || l.Output != c.out || l.Name != strings.TrimPrefix(c.want, fxStore+"/") {
			t.Errorf("LockPath(%s) = %+v, %v; want %s", c.out, l, err, c.want)
		}
	}
	// Another attested store directory gives another prefix, same name.
	if l, err := LockPath("/srv/real-store", fxRegular); err != nil || l.Path != "/srv/real-store/"+l.Name {
		t.Errorf("real store dir: %+v %v", l, err)
	}
	for _, bad := range []struct{ dir, out string }{
		{"", fxRegular},
		{"nix/store", fxRegular},
		{"/nix/store/", fxRegular},
		{"/", fxRegular},
		{"/nix/../store", fxRegular},
		{"/nix//store", fxRegular},
		{"/nix/./store", fxRegular},
		{fxStore, "/nix/store/short-name"},
		{fxStore, fxRegular + "/sub"},
		{fxStore, fxRegular + "^out"},
		{fxStore, "/tmp/0123456789abcdfghijklmnpqrsvwxyz-x"},
		{fxStore, ""},
	} {
		if _, err := LockPath(bad.dir, bad.out); !errors.Is(err, ErrLockPlan) {
			t.Errorf("LockPath(%q, %q) accepted", bad.dir, bad.out)
		}
	}
}

// Test 3: every output of every build-set derivation, including outputs not
// requested.
func TestPlannedLocksAllOutputs(t *testing.T) {
	ia := func(p string) DrvOutput { return DrvOutput{Kind: OutputInputAddressed, Path: p} }
	c := &Closure{Derivations: map[string]*Derivation{
		"/nix/store/5123456789abcdfghijklmnpqrsvwxyz-k7-mo.drv": {Outputs: map[string]DrvOutput{
			"out": ia(fxMoOut), "dev": ia(fxMoDev),
		}},
		"/nix/store/6123456789abcdfghijklmnpqrsvwxyz-k7-regular.drv": {Outputs: map[string]DrvOutput{"out": ia(fxRegular)}},
		"/nix/store/7123456789abcdfghijklmnpqrsvwxyz-not-built.drv":  {Outputs: map[string]DrvOutput{"out": ia(fxBusybox)}},
	}}
	got, err := PlannedLocks(fxStore, c, []string{
		"/nix/store/5123456789abcdfghijklmnpqrsvwxyz-k7-mo.drv",
		"/nix/store/6123456789abcdfghijklmnpqrsvwxyz-k7-regular.drv",
	})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, l := range got {
		paths = append(paths, l.Path)
	}
	want := []string{fxRegular + ".lock", fxMoOut + ".lock", fxMoDev + ".lock"}
	if strings.Join(paths, " ") != strings.Join(want, " ") {
		t.Errorf("planned locks %v, want %v (sorted; derivations outside B excluded)", paths, want)
	}

	bad := []struct {
		name string
		c    *Closure
		b    []string
	}{
		{"nil closure", nil, []string{"x"}},
		{"not in closure", c, []string{"/nix/store/8123456789abcdfghijklmnpqrsvwxyz-absent.drv"}},
		{"no outputs", &Closure{Derivations: map[string]*Derivation{"d": {}}}, []string{"d"}},
		{"fixed output without path", &Closure{Derivations: map[string]*Derivation{"d": {Outputs: map[string]DrvOutput{"out": {Kind: OutputFixed}}}}}, []string{"d"}},
		{"floating output", &Closure{Derivations: map[string]*Derivation{"d": {Outputs: map[string]DrvOutput{"out": {Kind: OutputFloating}}}}}, []string{"d"}},
	}
	for _, b := range bad {
		if _, err := PlannedLocks(fxStore, b.c, b.b); !errors.Is(err, ErrLockPlan) {
			t.Errorf("%s: accepted", b.name)
		}
	}
}

func TestParseProcLocksGrammar(t *testing.T) {
	good := strings.Join([]string{
		"1: FLOCK  ADVISORY  WRITE 1180 00:20:131171 0 EOF",
		"2: POSIX  ADVISORY  READ  712 fd:00:266 0 9",
		"3: OFDLCK ADVISORY  WRITE -1 00:15:12 100 200",
		"4: LEASE  ACTIVE    READ 800 00:15:99 0 EOF",
		"5: LEASE  BREAKING  UNLCK 800 00:15:98 0 EOF",
		"6: DELEG  ACTIVE    READ 801 00:15:97 0 EOF",
		"7: LEASE  BREAKER   READ 802 00:15:96 0 EOF",
		"8: POSIX  ADVISORY  WRITE 0 00:15:95 0 EOF",
		"1: -> FLOCK  ADVISORY  WRITE 1190 00:20:131171 0 EOF",
		"2:  -> POSIX  ADVISORY  WRITE 1191 fd:00:266 0 EOF",
		"12:   -> POSIX  ADVISORY  WRITE 1192 fd:00:266 0 EOF",
	}, "\n") + "\n"
	e, err := ParseProcLocks([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(e) != 11 || !e[8].Waiter || e[2].PID != -1 || e[0].Major != 0 || e[0].Minor != 0x20 ||
		e[0].Inode != 131171 || e[1].Major != 0xfd || e[1].End != "9" || e[0].End != "EOF" {
		t.Errorf("parsed %+v", e)
	}
	if e, err := ParseProcLocks(nil); err != nil || len(e) != 0 {
		t.Errorf("empty: %v %v", e, err)
	}
	for _, bad := range []string{
		"1: FLOCK  ADVISORY  WRITE 1180 00:20:131171 0 EOF", // no final newline
		"1: FLOCK ADVISORY WRITE 1180 00:20:131171 0\n",
		"1: FLOCK ADVISORY WRITE 1180 00:20:131171 0 EOF extra\n",
		"1 FLOCK ADVISORY WRITE 1180 00:20:131171 0 EOF\n",
		"x: FLOCK ADVISORY WRITE 1180 00:20:131171 0 EOF\n",
		"1: SHARE ADVISORY WRITE 1180 00:20:131171 0 EOF\n",
		"1: FLOCK ADVISORY EXEC 1180 00:20:131171 0 EOF\n",
		"1: FLOCK OPTIONAL WRITE 1180 00:20:131171 0 EOF\n",
		"1: FLOCK ADVISORY WRITE -2 00:20:131171 0 EOF\n",
		"1: FLOCK ADVISORY WRITE +5 00:20:131171 0 EOF\n",
		"1: FLOCK ADVISORY WRITE 1180 <none>:0 0 EOF\n",
		"1: FLOCK ADVISORY WRITE 1180 00:20 0 EOF\n",
		"1: FLOCK ADVISORY WRITE 1180 00:2g:131171 0 EOF\n",
		"1: FLOCK ADVISORY WRITE 1180 00:20:0x10 0 EOF\n",
		"1: FLOCK ADVISORY WRITE 1180 00:20:131171 -1 EOF\n",
		"1: FLOCK ADVISORY WRITE 1180 00:20:131171 0 eof\n",
		"1: -> -> FLOCK ADVISORY WRITE 1180 00:20:131171 0 EOF\n",
		// N34: tokens Linux 6.18.64 never prints.
		"1: BREAKING BREAKER READ 802 00:15:96 0 EOF\n",
		"1: FLOCK MANDATORY WRITE 803 00:15:95 0 EOF\n",
		"1: POSIX MANDATORY WRITE 803 00:15:95 0 EOF\n",
		// Tokens 6.18.64 prints but that are not accepted.
		"1: ACCESS ADVISORY READ 803 00:15:95 0 EOF\n",
		"1: UNKNOWN UNKNOWN READ 803 00:15:95 0 EOF\n",
		"1: POSIX *NOINODE* WRITE 803 00:15:95 0 EOF\n",
		"1: POSIX ADVISORY WRITE -7 00:15:95 0 EOF\n",
		"\n",
		"1: FLOCK ADVISORY WRITE 1180 00:20:131171 0 EOF\n\n",
	} {
		if _, err := ParseProcLocks([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestMountDevice(t *testing.T) {
	if d, err := MountDevice(fxMountinfo, fxMount); err != nil || d != (Device{0, 32}) {
		t.Errorf("got %v %v", d, err)
	}
	// Test 7: ambiguous or absent mount information.
	dup := append(append([]byte{}, fxMountinfo...), []byte("728 24 0:40 / /mnt rw - tmpfs tmpfs rw\n")...)
	for name, mi := range map[string][]byte{
		"two entries with the ID": dup,
		"no entry with the ID":    []byte("24 1 253:0 / / rw shared:1 - ext4 /dev/vda rw\n"),
		"malformed line":          append(append([]byte{}, fxMountinfo...), []byte("garbage\n")...),
		"no separator":            []byte("728 727 0:32 / /nix/store rw shared:3 overlay overlay rw\n"),
		"bad maj:min":             []byte("728 727 0x20 / /nix/store rw - overlay overlay rw\n"),
		"truncated":               fxMountinfo[:len(fxMountinfo)-5],
		"empty":                   {},
	} {
		if d, err := MountDevice(mi, fxMount); err == nil {
			t.Errorf("%s: accepted (%v)", name, d)
		}
	}
}

const (
	heldRegular = "1: FLOCK  ADVISORY  WRITE 1180 00:20:131171 0 EOF"
	heldSymlink = "2: FLOCK  ADVISORY  WRITE 1180 00:20:131172 0 EOF"
	heldMoOut   = "3: FLOCK  ADVISORY  WRITE 1181 00:20:131175 0 EOF"
	heldMoDev   = "4: FLOCK  ADVISORY  WRITE 1181 00:20:131176 0 EOF"
	foreignSame = "5: POSIX  ADVISORY  WRITE 712 fd:00:131171 0 EOF" // same inode, ext4 device
	foreignLock = "6: POSIX  ADVISORY  WRITE 712 fd:00:266 0 EOF"
)

func expect(t *testing.T, name string, got T4Observation, established bool, reason string) {
	t.Helper()
	if got.Established != established || !strings.Contains(got.Reason, reason) {
		t.Errorf("%s: established=%t reason=%q; want established=%t, reason containing %q",
			name, got.Established, got.Reason, established, reason)
	}
}

// N51: T4 over an empty planned lock set is never established (accepted
// 5b-3 semantics, unchanged): the empty build set is refused before
// realization instead (hostexec.ErrEmptyBuildSet).
func TestObserveT4EmptyPlanNotEstablished(t *testing.T) {
	f := newFake(nil, locksText())
	for name, plan := range map[string][]PlannedLock{"nil": nil, "empty": {}} {
		o := ObserveT4(f, fxStore, plan, fxCfg())
		expect(t, name, o, false, "empty planned lock set")
	}
}

// Tests 1–5, 10: regular, symbolic-link and multi-output locks; held,
// absent; foreign device; association by mount maj:min only.
func TestObserveT4Matching(t *testing.T) {
	all := plan(t, fxMoDev, fxMoOut, fxRegular, fxSymlink)
	files := []LockStat{fxFile(131176), fxFile(131175), fxFile(131171), fxFile(131172)}

	t.Run("all held during the build", func(t *testing.T) {
		f := newFake(files, locksText(heldRegular, heldSymlink, heldMoOut, heldMoDev, foreignLock))
		o := ObserveT4(f, fxStore, all, fxCfg())
		expect(t, "held", o, false, "planned lock held")
		for _, l := range o.Locks {
			if !l.Present || !l.Held || l.MntID != fxMount {
				t.Errorf("lock %+v not observed held", l)
			}
		}
		if o.StoreMountDev != "0:32" || o.StoreMountID != fxMount || o.DeviceLockCount != 4 {
			t.Errorf("observation %+v", o)
		}
	})
	t.Run("only the unrequested output's lock held", func(t *testing.T) {
		o := ObserveT4(newFake(files, locksText(heldMoDev)), fxStore, all, fxCfg())
		expect(t, "dev held", o, false, fxMoDev+".lock")
	})
	t.Run("only the symlink output's lock held", func(t *testing.T) {
		o := ObserveT4(newFake(files, locksText(heldSymlink)), fxStore, all, fxCfg())
		expect(t, "symlink held", o, false, fxSymlink+".lock")
	})
	t.Run("present, none held, store device idle", func(t *testing.T) {
		o := ObserveT4(newFake(files, locksText(foreignLock)), fxStore, all, fxCfg())
		expect(t, "idle", o, true, "no planned lock held")
		if o.DeviceLockCount != 0 {
			t.Errorf("device count %d", o.DeviceLockCount)
		}
	})
	t.Run("same inode on a foreign device is ignored", func(t *testing.T) {
		o := ObserveT4(newFake(files, locksText(foreignSame, foreignLock)), fxStore, all, fxCfg())
		expect(t, "foreign", o, true, "no planned lock held")
	})
	t.Run("stx_dev is never the association", func(t *testing.T) {
		// The lock's stx_dev is 0:33; an entry on 0:33 (00:21) is another
		// device as far as the mount association is concerned. Matching by
		// st_dev would call it held, and would miss the real 00:20 entry.
		o := ObserveT4(newFake(files, locksText("1: FLOCK ADVISORY WRITE 9 00:21:131171 0 EOF")), fxStore, all, fxCfg())
		expect(t, "st_dev entry", o, true, "no planned lock held")
		o = ObserveT4(newFake(files, locksText(heldRegular)), fxStore, all, fxCfg())
		expect(t, "mount entry", o, false, fxRegular+".lock")
	})
	t.Run("the symlink target's lock does not stand for the output's", func(t *testing.T) {
		// K7: realpath(symlink output) named busybox; its lock is not L(o).
		p := plan(t, fxSymlink)
		f := newFake([]LockStat{fxFile(131172)}, locksText("1: FLOCK ADVISORY WRITE 5 00:20:999 0 EOF"))
		o := ObserveT4(f, fxStore, p, fxCfg())
		expect(t, "busybox lock only", o, true, "no planned lock held")
	})
	t.Run("waiter on a planned lock counts", func(t *testing.T) {
		o := ObserveT4(newFake(files, locksText("1: -> FLOCK ADVISORY WRITE 7 00:20:131171 0 EOF")), fxStore, all, fxCfg())
		expect(t, "waiter", o, false, "planned lock held")
	})
	t.Run("any lock type counts", func(t *testing.T) {
		for _, l := range []string{
			"1: POSIX ADVISORY READ 7 00:20:131171 0 9",
			"1: OFDLCK ADVISORY WRITE -1 00:20:131171 0 EOF",
			"1: LEASE ACTIVE READ 7 00:20:131171 0 EOF",
		} {
			expect(t, l, ObserveT4(newFake(files, locksText(l)), fxStore, all, fxCfg()), false, "planned lock held")
		}
	})
}

// Test 5 and §8.4 (D13): an absent lock is never sufficient by itself.
func TestObserveT4MissingLocks(t *testing.T) {
	p := plan(t, fxMoOut, fxRegular)
	t.Run("missing, no entry on the store device", func(t *testing.T) {
		o := ObserveT4(newFake([]LockStat{fxMissing, fxMissing}, locksText(foreignLock)), fxStore, p, fxCfg())
		expect(t, "no device entry", o, true, "no planned lock held")
		if o.Locks[0].Present || o.Locks[0].Held {
			t.Errorf("lock %+v", o.Locks[0])
		}
	})
	t.Run("missing, another lock on the store device", func(t *testing.T) {
		// K7 dependency case: the top output's lock is absent while a
		// dependency's lock is held.
		o := ObserveT4(newFake([]LockStat{fxMissing, fxMissing}, locksText("1: FLOCK ADVISORY WRITE 7 00:20:5555 0 EOF")), fxStore, p, fxCfg())
		expect(t, "D13 blocks", o, false, "(D13)")
	})
	t.Run("missing, waiter on the store device", func(t *testing.T) {
		o := ObserveT4(newFake([]LockStat{fxMissing, fxMissing}, locksText("1: -> FLOCK ADVISORY WRITE 7 00:20:5555 0 EOF")), fxStore, p, fxCfg())
		expect(t, "waiter blocks", o, false, "(D13)")
	})
	t.Run("one present and not held, one missing, unrelated device entry", func(t *testing.T) {
		o := ObserveT4(newFake([]LockStat{fxFile(131175), fxMissing}, locksText("1: FLOCK ADVISORY WRITE 7 00:20:777 0 EOF")), fxStore, p, fxCfg())
		expect(t, "mixed", o, false, "(D13)")
	})
	t.Run("lock on an unlinked inode (no path names it)", func(t *testing.T) {
		o := ObserveT4(newFake([]LockStat{fxMissing, fxMissing}, locksText("1: FLOCK ADVISORY WRITE 7 00:20:131175 0 EOF")), fxStore, p, fxCfg())
		expect(t, "unlinked", o, false, "(D13)")
	})
}

// Tests 11 and 12, plus statx failures and mount mismatches (§8.2).
func TestObserveT4StatRefusals(t *testing.T) {
	p := plan(t, fxRegular)
	withType := func(mode uint32) LockStat { l := fxFile(131171); l.Mode = mode | 0o777; return l }
	cases := []struct {
		name   string
		mut    func(*fakeSource)
		reason string
	}{
		{"symbolic link at L(o)", func(f *fakeSource) { f.locks = [][]LockStat{{withType(ModeTypeSymlink)}} }, "not a regular file"},
		{"directory at L(o)", func(f *fakeSource) { f.locks = [][]LockStat{{withType(ModeTypeDir)}} }, "not a regular file"},
		{"fifo at L(o)", func(f *fakeSource) { f.locks = [][]LockStat{{withType(0o010000)}} }, "not a regular file"},
		{"socket at L(o)", func(f *fakeSource) { f.locks = [][]LockStat{{withType(0o140000)}} }, "not a regular file"},
		{"lock mask lacks MNT_ID", func(f *fakeSource) {
			l := fxFile(131171)
			l.Mask = StatxType | StatxIno
			f.locks = [][]LockStat{{l}}
		}, "lacks requested fields"},
		{"lock mask lacks INO", func(f *fakeSource) {
			l := fxFile(131171)
			l.Mask = StatxType | StatxMntID
			f.locks = [][]LockStat{{l}}
		}, "lacks requested fields"},
		{"store mask lacks MNT_ID", func(f *fakeSource) { d := fxDir(); d.Mask = StatxType | StatxIno; f.dirs = []Statx{d} }, "lacks requested fields"},
		{"store not a directory", func(f *fakeSource) { d := fxDir(); d.Mode = ModeTypeSymlink; f.dirs = []Statx{d} }, "not a directory"},
		{"lock on another mount", func(f *fakeSource) {
			l := fxFile(131171)
			l.MntID = 727
			f.locks = [][]LockStat{{l}}
		}, "is on mount 727"},
		{"statx failure", func(f *fakeSource) { f.statErr = errors.New("EACCES") }, "statx"},
		{"mountinfo unreadable", func(f *fakeSource) { f.mountErr = errors.New("EACCES") }, "mountinfo can't be read"},
		{"mountinfo ambiguous", func(f *fakeSource) {
			f.mountinfos = [][]byte{append(append([]byte{}, fxMountinfo...), []byte("728 1 0:50 / /x rw - tmpfs t rw\n")...)}
		}, "2 mountinfo entries"},
		{"mountinfo without the store mount", func(f *fakeSource) {
			f.mountinfos = [][]byte{[]byte("24 1 253:0 / / rw - ext4 /dev/vda rw\n")}
		}, "no mountinfo entry"},
	}
	for _, c := range cases {
		f := newFake([]LockStat{fxFile(131171)}, locksText())
		c.mut(f)
		expect(t, c.name, ObserveT4(f, fxStore, p, fxCfg()), false, c.reason)
	}
}

// Tests 8 and 9: /proc/locks unreadable, larger than one read or a page.
func TestObserveT4ProcLocksValidity(t *testing.T) {
	p := plan(t, fxRegular)
	files := []LockStat{fxFile(131171)}
	big := make([]string, 0, 120)
	for i := range 120 {
		big = append(big, fmt.Sprintf("%d: FLOCK  ADVISORY  WRITE 4%03d fd:00:%d 0 EOF", i+1, i, 1000+i))
	}
	cases := []struct {
		name   string
		mut    func(*fakeSource)
		reason string
	}{
		{"unreadable (EACCES)", func(f *fakeSource) { f.readErr = errors.New("permission denied") }, "can't be read"},
		{"second read returned data", func(f *fakeSource) {
			f.reads = []ProcLocksRead{{Data: []byte(heldRegular + "\n"), More: true}}
		}, "more than one read"},
		{"not shorter than a page", func(f *fakeSource) { f.reads = []ProcLocksRead{locksText(big...)} }, "not shorter than a page"},
		{"exactly one page", func(f *fakeSource) {
			line := "1: FLOCK  ADVISORY  WRITE 4000 fd:00:1000 0 EOF\n"
			d := strings.Repeat(line, 4096/len(line))
			d += strings.Repeat(" ", 4096-len(d)-1) + "\n"
			f.reads = []ProcLocksRead{{Data: []byte(d)}}
		}, "not shorter than a page"},
		{"page size unknown", func(f *fakeSource) { f.pageSize = 0 }, "page size"},
		{"malformed line", func(f *fakeSource) { f.reads = []ProcLocksRead{locksText("1: FLOCK ADVISORY WRITE 1 <none>:0 0 EOF")} }, "malformed"},
		{"second observation unreadable", func(f *fakeSource) {
			f.reads = []ProcLocksRead{locksText(), {Data: []byte("x"), More: true}}
		}, "more than one read"},
	}
	for _, c := range cases {
		f := newFake(files, locksText())
		c.mut(f)
		expect(t, c.name, ObserveT4(f, fxStore, p, fxCfg()), false, c.reason)
	}
}

// Tests 6 and 13, L4, L5: changes between O1 and O2 or between the census
// passes repeat the observation, at most MaxT4Attempts times.
func TestObserveT4CensusChanges(t *testing.T) {
	p := plan(t, fxRegular)
	held, idle := locksText(heldRegular), locksText()
	cases := []struct {
		name         string
		mut          func(*fakeSource)
		established  bool
		reason       string
		attemptsUsed int // census passes = 2 per attempt
	}{
		{"store-device entries differ between O1 and O2, every time", func(f *fakeSource) {
			f.reads = []ProcLocksRead{held, idle, held, idle, held, idle}
		}, false, "changed between O1 and O2", 3},
		{"differ once, then stable and idle", func(f *fakeSource) {
			f.reads = []ProcLocksRead{held, idle, idle, idle}
		}, true, "no planned lock held", 2},
		{"unrelated-device change between O1 and O2 does not repeat", func(f *fakeSource) {
			f.reads = []ProcLocksRead{locksText(foreignLock), idle}
		}, true, "no planned lock held", 1},
		{"store-device entries renumbered only", func(f *fakeSource) {
			f.reads = []ProcLocksRead{
				locksText(foreignLock, "2: FLOCK ADVISORY WRITE 7 00:20:5 0 EOF"),
				locksText("1: FLOCK ADVISORY WRITE 7 00:20:5 0 EOF"),
			}
			f.locks = [][]LockStat{{fxFile(131171)}}
		}, true, "no planned lock held", 1},
		{"L5: lock inode replaced between passes, every time", func(f *fakeSource) {
			f.locks = [][]LockStat{{fxFile(1)}, {fxFile(2)}, {fxFile(3)}, {fxFile(4)}, {fxFile(5)}, {fxFile(6)}}
		}, false, "planned lock file changed", 3},
		{"L4: lock created between passes, then stable", func(f *fakeSource) {
			f.locks = [][]LockStat{{fxMissing}, {fxFile(9)}, {fxFile(9)}}
		}, true, "no planned lock held", 2},
		{"L4: lock deleted between passes, every time", func(f *fakeSource) {
			f.locks = [][]LockStat{{fxFile(9)}, {fxMissing}, {fxFile(9)}, {fxMissing}, {fxFile(9)}, {fxMissing}}
		}, false, "planned lock file changed", 3},
		{"lock type changed between passes", func(f *fakeSource) {
			l := fxFile(9)
			l.Mode = ModeTypeRegular
			l2 := fxFile(9)
			l2.Mode = ModeTypeSymlink
			f.locks = [][]LockStat{{l}, {l2}}
		}, false, "not a regular file", 1},
		{"store mount maj:min changes during the census, every time", func(f *fakeSource) {
			other := []byte(strings.ReplaceAll(string(fxMountinfo), "728 727 0:32", "728 727 0:40"))
			f.mountinfos = [][]byte{fxMountinfo, other, fxMountinfo, other, fxMountinfo, other}
		}, false, "store mount or a planned lock file changed", 3},
		{"store mount ID changes during the census, every time", func(f *fakeSource) {
			d2 := fxDir()
			d2.MntID = 729
			l2 := fxFile(131171)
			l2.MntID = 729
			mi := append(append([]byte{}, fxMountinfo...), []byte("729 728 0:32 / /nix/store rw - overlay overlay rw\n")...)
			f.mountinfos = [][]byte{mi}
			f.dirs = []Statx{fxDir(), d2, fxDir(), d2, fxDir(), d2}
			f.locks = [][]LockStat{{fxFile(131171)}, {l2}, {fxFile(131171)}, {l2}, {fxFile(131171)}, {l2}}
		}, false, "store mount or a planned lock file changed", 3},
		{"store mount becomes ambiguous during the census", func(f *fakeSource) {
			f.mountinfos = [][]byte{fxMountinfo, append(append([]byte{}, fxMountinfo...), []byte("728 1 0:50 / /x rw - tmpfs t rw\n")...)}
		}, false, "2 mountinfo entries", 1},
	}
	for _, c := range cases {
		f := newFake([]LockStat{fxFile(131171)}, idle)
		c.mut(f)
		o := ObserveT4(f, fxStore, p, fxCfg())
		expect(t, c.name, o, c.established, c.reason)
		if f.statCalls != 2*c.attemptsUsed {
			t.Errorf("%s: %d census passes, want %d", c.name, f.statCalls, 2*c.attemptsUsed)
		}
	}
}

func TestObserveT4RefusesInvalidPlan(t *testing.T) {
	good := plan(t, fxRegular)[0]
	for name, p := range map[string][]PlannedLock{
		"empty":             nil,
		"realpath-derived":  {{Output: fxSymlink, Name: strings.TrimPrefix(fxBusybox, "/nix/store/") + ".lock", Path: fxBusybox + ".lock"}},
		"other store dir":   {{Output: good.Output, Name: good.Name, Path: "/other/" + good.Name}},
		"name with a slash": {{Output: good.Output, Name: "../" + good.Name, Path: good.Path}},
		"invalid output":    {{Output: "/tmp/x", Name: "x.lock", Path: "/nix/store/x.lock"}},
	} {
		f := newFake([]LockStat{fxFile(1)})
		o := ObserveT4(f, fxStore, p, fxCfg())
		if o.Established || f.statCalls != 0 {
			t.Errorf("%s: established=%t, %d statx passes", name, o.Established, f.statCalls)
		}
	}
	if !ValidLockName(good.Name) || ValidLockName("a/b.lock") || ValidLockName(".lock") || ValidLockName("x") {
		t.Error("ValidLockName")
	}
}
