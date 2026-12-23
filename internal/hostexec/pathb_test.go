package hostexec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// procFixture is a fake /proc.
type procFixture struct {
	t    *testing.T
	root string
}

func newProc(t *testing.T) *procFixture { return &procFixture{t: t, root: t.TempDir()} }

func (p *procFixture) add(pid, uid int, ticks uint64, state string, env ...string) {
	d := filepath.Join(p.root, fmt.Sprint(pid))
	if err := os.MkdirAll(d, 0o700); err != nil {
		p.t.Fatal(err)
	}
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(d, name), []byte(s), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
	write("status", fmt.Sprintf("Name:\tx\nUid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid))
	write("stat", fmt.Sprintf("%d (x) %s 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 %d 1 1\n", pid, state, ticks))
	e := ""
	for _, v := range env {
		e += v + "\x00"
	}
	write("environ", e)
}

func (p *procFixture) path(pid int, name string) string {
	return filepath.Join(p.root, fmt.Sprint(pid), name)
}

const (
	self = 100
	uid  = 990
	bid  = "hb-20261130T120000Z-abcdef"
)

var marker = nixexec.MarkerVariable + "=" + bid

func (p *procFixture) scan() B5Scan {
	clk := &clock{t: time.Unix(0, 0)}
	return Scanner{Root: p.root, UID: uid, Self: self, Now: clk.tick, Bound: 10 * time.Second}.Scan(bid)
}

func TestB5Scan(t *testing.T) {
	base := func() *procFixture {
		p := newProc(t)
		p.add(self, uid, 10, "R", "PATH=/x")
		p.add(1, 0, 1, "S", marker) // other UID: out of scope
		p.add(200, uid, 20, "S", "HOME=/h")
		return p
	}
	if r := base().scan(); r.Outcome != hostbuild.B5Clean || r.InScope != 2 || r.Read != 2 {
		t.Fatalf("clean: %+v", r)
	}
	cases := map[string]struct {
		mut  func(p *procFixture)
		want string
	}{
		"marker in a same-UID process":   {func(p *procFixture) { p.add(300, uid, 30, "S", "A=1", marker) }, hostbuild.B5Found},
		"copied marker (operator shell)": {func(p *procFixture) { p.add(301, uid, 31, "S", marker, "SHELL=/bin/sh") }, hostbuild.B5Found},
		"marker only as a prefix":        {func(p *procFixture) { p.add(302, uid, 32, "S", marker+"x") }, hostbuild.B5Clean},
		"zombie with the marker":         {func(p *procFixture) { p.add(303, uid, 33, "Z", marker) }, hostbuild.B5Clean},
		"partial environ (no final NUL)": {func(p *procFixture) {
			_ = os.WriteFile(p.path(200, "environ"), []byte("A=1"), 0o600)
		}, hostbuild.B5Ambiguous},
		"environ over the bound": {func(p *procFixture) {
			_ = os.WriteFile(p.path(200, "environ"), append([]byte(strings.Repeat("A", MaxEnviron)), 0), 0o600)
		}, hostbuild.B5Ambiguous},
		"unparseable Uid line": {func(p *procFixture) {
			_ = os.WriteFile(p.path(200, "status"), []byte("Uid:\t1\t2\n"), 0o600)
		}, hostbuild.B5Ambiguous},
		"own PID missing": {func(p *procFixture) { _ = os.RemoveAll(filepath.Join(p.root, fmt.Sprint(self))) }, hostbuild.B5Ambiguous},
		"vanished before its status read (confirmed gone)": {func(p *procFixture) {
			_ = os.MkdirAll(filepath.Join(p.root, "400"), 0o700) // listed, no files
		}, hostbuild.B5Ambiguous},
	}
	for name, c := range cases {
		p := base()
		c.mut(p)
		if r := p.scan(); r.Outcome != c.want {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// Unreadable environ of a same-UID process (non-dumpable) → ambiguous.
	if os.Getuid() != 0 {
		p := base()
		if err := os.Chmod(p.path(200, "environ"), 0); err != nil {
			t.Fatal(err)
		}
		if r := p.scan(); r.Outcome != hostbuild.B5Ambiguous {
			t.Errorf("unreadable environ: %+v", r)
		}
	}
	// A listing error → ambiguous.
	if r := (Scanner{Root: filepath.Join(t.TempDir(), "none"), UID: uid, Self: self, Now: time.Now, Bound: time.Second}).Scan(bid); r.Outcome != hostbuild.B5Ambiguous {
		t.Errorf("listing error: %+v", r)
	}
	// Bound exceeded → ambiguous.
	p := base()
	slow := &clock{t: time.Unix(0, 0)}
	// Each clock read is 6 s later: one pass completes, but the whole scan
	// took more than 10 s.
	if r := (Scanner{Root: p.root, UID: uid, Self: self, Now: func() time.Time { slow.t = slow.t.Add(6 * time.Second); return slow.t }, Bound: 10 * time.Second}).Scan(bid); r.Outcome != hostbuild.B5Ambiguous {
		t.Errorf("timeout: %+v", r)
	}
}

// A PID that disappears between listing and reading, and is gone in the
// rescan, is confirmed, not ambiguous.
func TestB5VanishedConfirmed(t *testing.T) {
	p := newProc(t)
	p.add(self, uid, 10, "R", "PATH=/x")
	p.add(500, uid, 50, "S", "A=1")
	// Remove 500's status after the listing: simulate by an empty dir that
	// is removed by the rescan's listing (the fixture removes it on first
	// status read through a removed file).
	if err := os.Remove(p.path(500, "status")); err != nil {
		t.Fatal(err)
	}
	s := Scanner{Root: p.root, UID: uid, Self: self, Bound: 10 * time.Second}
	n := 0
	s.Now = func() time.Time {
		n++
		if n == 3 { // before the second listing: the process is gone for good
			_ = os.RemoveAll(filepath.Join(p.root, "500"))
		}
		return time.Unix(int64(n), 0)
	}
	if r := s.Scan(bid); r.Outcome != hostbuild.B5Clean || r.Vanished != 1 || r.Confirmed != 1 {
		t.Errorf("vanished: %+v", r)
	}
}

// TestB5ReappearedRescanned (§9.2 B5 test: "one that reappears with the
// same start ticks → rescanned"): PID 500 vanishes at its first read and
// is present again, with the same start ticks, before the second listing.
// It is scanned anew: carrying the marker, the scan is found (counting it
// as confirmed gone would give clean).
func TestB5ReappearedRescanned(t *testing.T) {
	p := newProc(t)
	p.add(self, uid, 10, "R", "PATH=/x")
	p.add(500, uid, 50, "S", "A=1")
	if err := os.Remove(p.path(500, "status")); err != nil { // vanishes at its first read
		t.Fatal(err)
	}
	s := Scanner{Root: p.root, UID: uid, Self: self, Bound: 10 * time.Second}
	n := 0
	s.Now = func() time.Time {
		n++
		if n == 3 { // before the second listing: present again, same start ticks
			p.add(500, uid, 50, "S", "A=1", marker)
		}
		return time.Unix(int64(n), 0)
	}
	if r := s.Scan(bid); r.Outcome != hostbuild.B5Found || r.Vanished != 1 || r.Confirmed != 0 {
		t.Errorf("reappeared: %+v", r)
	}
}

func TestValidInvocation(t *testing.T) {
	for s, want := range map[string]bool{
		strings.Repeat("0a", 16): true, "": false, strings.Repeat("0A", 16): false,
		strings.Repeat("0a", 15): false, strings.Repeat("0a", 16) + "0": false, strings.Repeat("g", 32): false,
		"0a0a0a0a-0a0a-0a0a-0a0a-0a0a0a0a0a0a": false,
	} {
		if ValidInvocation(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

func TestEvaluatePathB(t *testing.T) {
	invOld, invNew := strings.Repeat("0a", 16), strings.Repeat("0b", 16)
	gate := &GateRecord{PID: 4242, StartTicks: 12413, BootID: "boot-1", Invocation: invOld}
	clean := B5Scan{Outcome: hostbuild.B5Clean}
	gone := func(int) (uint64, error) { return 0, errVanished }
	ok := PathBInput{Gate: gate, Invocation: invNew, UnitInvocation: invNew, BootID: "boot-1", OwnCgroupProcs: []int{7}, Self: 7, ClientTicks: gone, B5: clean}
	if r := EvaluatePathB(ok); !r.Established {
		t.Fatalf("all hold: %+v", r)
	}
	withGate := func(f func(g *GateRecord)) func(in *PathBInput) {
		return func(in *PathBInput) {
			g := *gate
			f(&g)
			in.Gate = &g
		}
	}
	cases := map[string]func(in *PathBInput){
		"same invocation (B1/B2)": func(in *PathBInput) { in.Invocation, in.UnitInvocation = invOld, invOld },
		"no invocation":           func(in *PathBInput) { in.Invocation = "" },
		// N50: the invocation is checked against systemd's unit identity
		// and fails closed when missing, malformed or mismatched.
		"N50 recorded invocation missing":   withGate(func(g *GateRecord) { g.Invocation = "" }),
		"N50 recorded invocation malformed": withGate(func(g *GateRecord) { g.Invocation = "inv-old" }),
		"N50 current invocation malformed":  func(in *PathBInput) { in.Invocation, in.UnitInvocation = "inv-new", "inv-new" },
		"N50 current invocation not the unit's (another unit or invocation)": func(in *PathBInput) {
			in.UnitInvocation = strings.Repeat("0c", 16)
		},
		"N50 unit invocation unreadable": func(in *PathBInput) { in.UnitInvocation = "" },
		// A PID or start-ticks field missing never reads as "vanished",
		// whatever the invocation says.
		"GATE pid missing":         withGate(func(g *GateRecord) { g.PID = 0 }),
		"GATE start ticks missing": withGate(func(g *GateRecord) { g.StartTicks = 0 }),
		"GATE boot ID missing":     withGate(func(g *GateRecord) { g.BootID = "" }),
		"no GATE":                  func(in *PathBInput) { in.Gate = nil },
		"current boot ID missing":  func(in *PathBInput) { in.BootID = "" },
		// Invocation evidence holds, PID/start ticks don't: refused.
		"N50 invocation ok, recorded client still alive": func(in *PathBInput) {
			in.ClientTicks = func(int) (uint64, error) { return 12413, nil }
		},
		// Invocation evidence holds, but it never replaces B5.
		"N50 invocation ok, B5 found":     func(in *PathBInput) { in.B5 = B5Scan{Outcome: hostbuild.B5Found} },
		"N50 invocation ok, B5 ambiguous": func(in *PathBInput) { in.B5 = B5Scan{Outcome: hostbuild.B5Ambiguous} },
		"old process in own cgroup (B3)":  func(in *PathBInput) { in.OwnCgroupProcs = []int{7, 4242} },
		"own cgroup unreadable":           func(in *PathBInput) { in.OwnCgroupProcs = nil },
		"client alive (B4)":               func(in *PathBInput) { in.ClientTicks = func(int) (uint64, error) { return 12413, nil } },
		"client unreadable":               func(in *PathBInput) { in.ClientTicks = func(int) (uint64, error) { return 0, errors.New("EACCES") } },
		"B5 found":                        func(in *PathBInput) { in.B5 = B5Scan{Outcome: hostbuild.B5Found} },
		"B5 ambiguous":                    func(in *PathBInput) { in.B5 = B5Scan{Outcome: hostbuild.B5Ambiguous} },
	}
	for name, mut := range cases {
		in := ok
		mut(&in)
		if r := EvaluatePathB(in); r.Established {
			t.Errorf("%s: established", name)
		}
	}
	// PID reuse: same PID, other start ticks → B4 holds.
	in := ok
	in.ClientTicks = func(int) (uint64, error) { return 999, nil }
	if r := EvaluatePathB(in); !r.B4 || !r.Established {
		t.Errorf("PID reuse: %+v", r)
	}
	// PID and start ticks gone, invocation not the unit's: refused (the
	// PID evidence never makes up for the invocation).
	in = ok
	in.UnitInvocation = invOld
	if r := EvaluatePathB(in); r.B1 || r.Established || !r.B4 {
		t.Errorf("PID evidence with invocation mismatch: %+v", r)
	}
	// Reboot: B3 and B4 hold; B5 still decides; a reboot alone never
	// establishes T1, and neither does the invocation evidence.
	in = ok
	in.BootID, in.OwnCgroupProcs, in.ClientTicks = "boot-2", nil, func(int) (uint64, error) { return 0, errors.New("x") }
	if r := EvaluatePathB(in); !r.B3 || !r.B4 || !r.Established {
		t.Errorf("reboot with B5 clean: %+v", r)
	}
	in.B5 = B5Scan{Outcome: hostbuild.B5Ambiguous}
	if r := EvaluatePathB(in); r.Established || !r.B1 {
		t.Errorf("reboot with B5 ambiguous established T1: %+v", r)
	}
	in = ok
	in.BootID = "boot-2"
	in.Invocation, in.UnitInvocation = "", ""
	if r := EvaluatePathB(in); r.Established {
		t.Errorf("reboot without a current invocation established T1: %+v", r)
	}
}
