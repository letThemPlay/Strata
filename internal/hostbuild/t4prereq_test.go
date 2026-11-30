package hostbuild

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Unit tests for the N34 token set and the N35/N36 prerequisites. They
// test the decision logic on fixture evidence; they do not establish real
// namespace visibility (VM test nixos-lock-observation does that).

const (
	fxProcDev  = 22
	fxPid      = 1234
	fxBuildID  = "4c9e95a93b62e51e32666b026a5b77da8a4b63ed"
	fxKernPkg  = "/nix/store/qpbd6dabgk9zhg2i8f47shfkl89i5ag4-linux-6.18.64"
	fxOtherPkg = "/nix/store/5pbd6dabgk9zhg2i8f47shfkl89i5ag4-linux-6.18.64"
)

func note(name string, typ uint32, desc []byte) []byte {
	le := func(v int) []byte {
		return []byte{byte(v & 0xff), byte(v >> 8 & 0xff), byte(v >> 16 & 0xff), byte(v >> 24 & 0xff)}
	}
	n := []byte(name)
	b := append(append(append([]byte{}, le(len(n))...), le(len(desc))...), le(int(typ))...)
	b = append(b, n...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	b = append(b, desc...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func buildIDBytes(hex string) []byte {
	var out []byte
	for i := 0; i+1 < len(hex); i += 2 {
		var v byte
		_, _ = fmt.Sscanf(hex[i:i+2], "%02x", &v)
		out = append(out, v)
	}
	return out
}

// fxNotes resembles /sys/kernel/notes: Xen and Linux notes around the
// GNU build-id note.
func fxNotes(id string) []byte {
	b := note("Xen\x00", 6, []byte("linux\x00"))
	b = append(b, note("Linux\x00", 1, []byte{1, 2, 3, 4})...)
	b = append(b, note("GNU\x00", ntGNUBuildID, buildIDBytes(id))...)
	return append(b, note("Linux\x00", 0x100, []byte{0})...)
}

func fxEnv() Environment {
	return Environment{
		UnameRelease: "6.18.64", UnameMachine: "x86_64", KernelNotes: fxNotes(fxBuildID),
		ProcMagic: ProcSuperMagic, ProcDev: fxProcDev, ProcSelf: "1234", Getpid: fxPid,
		PIDNSMagic: NSFSMagic, PIDNSIno: PIDNSInitIno,
		Status: []byte("Name:\tstrata\nPid:\t1234\nNSpid:\t1234\nNSsid:\t1\n"),
	}
}

func fxHost() *HostKernel {
	return &HostKernel{Schema: HostKernelSchema, Release: "6.18.64", Machine: "x86_64", Package: fxKernPkg}
}

func fxCfg() T4Config { return T4Config{Kernels: VerifiedKernels(), Host: fxHost()} }

// N34: the exact accepted token sets; accepting BREAKING or MANDATORY (or
// dropping a 6.18.64 token) fails this test.
func TestLockTokensExact(t *testing.T) {
	types := []string{"FLOCK", "POSIX", "OFDLCK", "LEASE", "DELEG", "BREAKING", "ACCESS", "UNKNOWN", "MSNFS", "flock", ""}
	modes := []string{"ADVISORY", "ACTIVE", "BREAKING", "BREAKER", "MANDATORY", "*NOINODE*", "UNKNOWN", "advisory", ""}
	wantType := map[string]bool{"FLOCK": true, "POSIX": true, "OFDLCK": true, "LEASE": true, "DELEG": true}
	wantMode := map[string]bool{"ADVISORY": true, "ACTIVE": true, "BREAKING": true, "BREAKER": true}
	for _, ty := range types {
		for _, m := range modes {
			for _, a := range []string{"READ", "WRITE", "UNLCK", "NONE"} {
				want := wantType[ty] && wantMode[m] && a != "NONE"
				if got := lockTokensKnown(ty, m, a); got != want {
					t.Errorf("lockTokensKnown(%q, %q, %q) = %t, want %t", ty, m, a, got, want)
				}
			}
		}
	}
	for _, line := range []string{
		"1: BREAKING BREAKER READ 1 00:20:5 0 EOF\n",
		"1: FLOCK MANDATORY WRITE 1 00:20:5 0 EOF\n",
	} {
		f := newFake([]LockStat{fxFile(5)}, ProcLocksRead{Data: []byte(line)})
		expect(t, line, ObserveT4(f, fxStore, plan(t, fxRegular), fxCfg()), false, "malformed")
	}
}

func TestParseBuildID(t *testing.T) {
	if id, err := ParseBuildID(fxNotes(fxBuildID)); err != nil || id != fxBuildID {
		t.Fatalf("got %q %v", id, err)
	}
	two := append(fxNotes(fxBuildID), note("GNU\x00", ntGNUBuildID, buildIDBytes(fxBuildID))...)
	for name, b := range map[string][]byte{
		"empty":            nil,
		"no build-id":      note("Xen\x00", 6, []byte("x")),
		"truncated header": fxNotes(fxBuildID)[:7],
		"truncated note":   fxNotes(fxBuildID)[:len(fxNotes(fxBuildID))-9],
		"two build-ids":    two,
		"16-byte build-id": note("GNU\x00", ntGNUBuildID, make([]byte, 16)),
		"oversized name":   append([]byte{0, 1, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0}, make([]byte, 300)...),
	} {
		if id, err := ParseBuildID(b); err == nil {
			t.Errorf("%s: accepted %q", name, id)
		}
	}
}

func TestDecodeHostKernel(t *testing.T) {
	good := `{"schema":"strata-kernel-identity/1","release":"6.18.64","machine":"x86_64","package":"` + fxKernPkg + `"}`
	if h, err := DecodeHostKernel([]byte(good)); err != nil || h != *fxHost() {
		t.Fatalf("%+v %v", h, err)
	}
	for name, b := range map[string]string{
		"unknown field":  strings.Replace(good, `"schema"`, `"x":1,"schema"`, 1),
		"trailing":       good + "{}",
		"schema":         strings.Replace(good, "identity/1", "identity/2", 1),
		"bad release":    strings.Replace(good, "6.18.64", "6.18.64 x", 1),
		"bad machine":    strings.Replace(good, "x86_64", "X86-64", 1),
		"package":        strings.Replace(good, fxKernPkg, "/tmp/linux", 1),
		"missing fields": `{"schema":"strata-kernel-identity/1"}`,
		"not JSON":       "release=6.18.64",
		"too large":      good + strings.Repeat(" ", MaxHostKernelBytes),
	} {
		if _, err := DecodeHostKernel([]byte(b)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// N35 cases.
func TestKernelSupportGuard(t *testing.T) {
	p := plan(t, fxRegular)
	idle := []LockStat{fxMissing}
	run := func(name string, cfg T4Config, mut func(*Environment), reason string) {
		t.Helper()
		f := newFake(idle)
		e := fxEnv()
		if mut != nil {
			mut(&e)
		}
		f.envs = []Environment{e}
		o := ObserveT4(f, fxStore, p, cfg)
		if reason == "" {
			expect(t, name, o, true, "no planned lock held")
			return
		}
		expect(t, name, o, false, reason)
		if f.statCalls != 0 || f.readCalls != 0 {
			t.Errorf("%s: observation continued after the prerequisite failed (%d statx, %d reads)", name, f.statCalls, f.readCalls)
		}
	}
	run("supported kernel identity", fxCfg(), nil, "")
	run("unsupported release (declared and running)", T4Config{
		Kernels: VerifiedKernels(),
		Host:    &HostKernel{Schema: HostKernelSchema, Release: "6.18.65", Machine: "x86_64", Package: fxKernPkg},
	},
		func(e *Environment) { e.UnameRelease = "6.18.65" }, "disagrees with its verified release")
	run("unsupported package", T4Config{
		Kernels: VerifiedKernels(),
		Host:    &HostKernel{Schema: HostKernelSchema, Release: "6.18.64", Machine: "x86_64", Package: fxOtherPkg},
	},
		nil, "not in the verified support list")
	run("aarch64 is not verified", T4Config{
		Kernels: VerifiedKernels(),
		Host:    &HostKernel{Schema: HostKernelSchema, Release: "6.18.64", Machine: "aarch64", Package: fxKernPkg},
	},
		func(e *Environment) { e.UnameMachine = "aarch64" }, "disagrees with its verified release or machine")
	run("missing host identity", T4Config{Kernels: VerifiedKernels()}, nil, "host kernel identity unavailable")
	run("empty support list", T4Config{Host: fxHost()}, nil, "not in the verified support list")
	run("missing running identity (uname)", fxCfg(), func(e *Environment) { e.UnameRelease = "" }, "uname")
	run("missing running build-id", fxCfg(), func(e *Environment) { e.KernelNotes = nil }, "no GNU build-id")
	run("malformed running build-id", fxCfg(), func(e *Environment) { e.KernelNotes = e.KernelNotes[:13] }, "truncated")
	run("host and observer release disagree", fxCfg(), func(e *Environment) { e.UnameRelease = "6.18.63" }, "differs from the host's declared")
	run("host and observer machine disagree", fxCfg(), func(e *Environment) { e.UnameMachine = "aarch64" }, "differs from the host's declared")
	run("same release string, different kernel build", fxCfg(), func(e *Environment) {
		e.KernelNotes = fxNotes("00112233445566778899aabbccddeeff00112233")
	}, "is not the verified build")

	f := newFake(idle)
	f.envErr = errors.New("open /sys/kernel/notes: permission denied")
	expect(t, "unreadable identity", ObserveT4(f, fxStore, p, fxCfg()), false, "can't be read")
}

// N36 cases (unit level: the decision on fixture evidence).
func TestPIDNamespaceGuard(t *testing.T) {
	p := plan(t, fxRegular)
	held := locksText(heldRegular)
	cases := []struct {
		name   string
		mut    func(*Environment)
		reason string
	}{
		{"controller in a nested PID namespace", func(e *Environment) { e.PIDNSIno = 0xF0000123 }, "not in the initial PID namespace"},
		{"namespace file not on nsfs", func(e *Environment) { e.PIDNSMagic = 0x1234 }, "not on nsfs"},
		{"missing namespace identity", func(e *Environment) { e.PIDNSIno = 0 }, "identity unavailable"},
		{"/proc not procfs", func(e *Environment) { e.ProcMagic = 0xef53 }, "not procfs"},
		{"missing procfs identity", func(e *Environment) { e.ProcDev = 0 }, "procfs identity unavailable"},
		{"/proc/self unresolvable (procfs of another namespace)", func(e *Environment) { e.ProcSelf = "" }, "not a PID"},
		{"/proc/self differs from getpid", func(e *Environment) { e.ProcSelf = "77" }, "getpid() is 1234"},
		{"/proc/self malformed", func(e *Environment) { e.ProcSelf = "0012" }, "not a PID"},
		{"observer PID unavailable", func(e *Environment) { e.Getpid = 0 }, "PID unavailable"},
		{"NSpid with two values", func(e *Environment) { e.Status = []byte("NSpid:\t1234\t1\n") }, "NSpid [1234 1]"},
		{"NSpid differs from getpid", func(e *Environment) { e.Status = []byte("NSpid:\t99\n") }, "NSpid [99]"},
		{"NSpid missing", func(e *Environment) { e.Status = []byte("Pid:\t1234\n") }, "0 NSpid lines"},
		{"NSpid repeated", func(e *Environment) { e.Status = []byte("NSpid:\t1234\nNSpid:\t1234\n") }, "2 NSpid lines"},
		{"NSpid malformed", func(e *Environment) { e.Status = []byte("NSpid:\tx\n") }, "malformed"},
		{"NSpid empty", func(e *Environment) { e.Status = []byte("NSpid:\n") }, "empty"},
	}
	for _, c := range cases {
		f := newFake([]LockStat{fxMissing}, locksText())
		e := fxEnv()
		c.mut(&e)
		f.envs = []Environment{e}
		o := ObserveT4(f, fxStore, p, fxCfg())
		expect(t, c.name, o, false, c.reason)
		if f.readCalls != 0 {
			t.Errorf("%s: /proc/locks read despite failed prerequisite", c.name)
		}
	}

	// A lock held by an owner invisible to a nested observer: the nested
	// observer's /proc/locks lacks it (empty here), and the planned lock
	// file is missing (D13 would otherwise say "not held"). T4 must not be
	// established, and the reason is the namespace, not the lock.
	f := newFake([]LockStat{fxMissing}, locksText())
	e := fxEnv()
	e.PIDNSIno = 0xF0000123
	f.envs = []Environment{e}
	o := ObserveT4(f, fxStore, p, fxCfg())
	expect(t, "held but invisible lock", o, false, "PID namespace visibility (N36)")
	// The same evidence from the initial namespace shows the lock held.
	expect(t, "same lock, visible", ObserveT4(newFake([]LockStat{fxFile(131171)}, held), fxStore, p, fxCfg()), false, "planned lock held")

	// Changes during the observation (before vs after).
	changes := []struct {
		name string
		mut  func(*Environment)
		why  string
	}{
		{"procfs instance changed", func(e *Environment) { e.ProcDev = 23 }, "changed during the observation"},
		{"namespace became nested", func(e *Environment) { e.PIDNSIno = 0xF0000001 }, "not in the initial PID namespace"},
		{"process identity changed (PID reuse)", func(e *Environment) {
			e.Getpid, e.ProcSelf, e.Status = 4321, "4321", []byte("NSpid:\t4321\n")
		}, "changed during the observation"},
		{"kernel build changed", func(e *Environment) { e.KernelNotes = fxNotes("00112233445566778899aabbccddeeff00112233") }, "kernel support"},
	}
	for _, c := range changes {
		f := newFake([]LockStat{fxMissing}, locksText())
		after := fxEnv()
		c.mut(&after)
		f.envs = []Environment{fxEnv(), after}
		expect(t, c.name, ObserveT4(f, fxStore, p, fxCfg()), false, c.why)
	}

	// /proc/locks from another procfs instance than the one checked.
	f = newFake([]LockStat{fxMissing}, ProcLocksRead{Data: []byte{}, ProcDev: 99})
	expect(t, "other procfs instance", ObserveT4(f, fxStore, p, fxCfg()), false, "another procfs instance")
}
