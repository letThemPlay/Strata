//go:build linux && (amd64 || arm64)

package lockobs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
)

// Real-kernel tests on the test machine's filesystem: a temporary
// directory stands in for the store. They show that the adapter's statx,
// mountinfo and /proc/locks reads work and that a held flock is found by
// mount maj:min and inode. They are neither VM nor physical evidence: the
// test directory is not a Nix store and its filesystem is whatever the
// test machine provides.

const out = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-lockobs-test"

func setup(t *testing.T) (string, hostbuild.PlannedLock) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l, err := hostbuild.LockPath(dir, out)
	if err != nil {
		t.Fatal(err)
	}
	return dir, l
}

// localCfg is a test-only support list naming the running kernel, so the
// rest of the observation can be exercised on any test machine. Production
// uses hostbuild.VerifiedKernels() and the host's declaration.
func localCfg(t *testing.T) hostbuild.T4Config {
	t.Helper()
	env, err := Source{}.Environment()
	if err != nil {
		// For example a Nix build sandbox without /sys: no identity, so
		// every observation must be refused (fail closed).
		t.Logf("environment unavailable (%v): T4 must not be established", err)
		return hostbuild.T4Config{Kernels: hostbuild.VerifiedKernels()}
	}
	id, err := hostbuild.ParseBuildID(env.KernelNotes)
	if err != nil {
		t.Skipf("running kernel has no usable build-id: %v", err)
	}
	pkg := "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-linux-test"
	return hostbuild.T4Config{
		Kernels: []hostbuild.KernelIdentity{{Release: env.UnameRelease, Machine: env.UnameMachine, BuildID: id, Package: pkg}},
		Host:    &hostbuild.HostKernel{Schema: hostbuild.HostKernelSchema, Release: env.UnameRelease, Machine: env.UnameMachine, Package: pkg},
	}
}

// inInitialPIDNamespace reports whether this test runs in the initial PID
// namespace (not, for example, inside a Nix build sandbox).
func inInitialPIDNamespace(t *testing.T) bool {
	t.Helper()
	env, err := Source{}.Environment()
	return err == nil && env.PIDNSIno == hostbuild.PIDNSInitIno
}

func requireProcLocks(t *testing.T) {
	t.Helper()
	if _, err := (Source{}).ReadProcLocks(); err != nil {
		t.Skipf("/proc/locks not readable here: %v", err)
	}
}

func TestStatCensusReal(t *testing.T) {
	dir, l := setup(t)
	s := Source{}
	st, locks, err := s.StatCensus(dir, []string{l.Name})
	if err != nil {
		t.Fatal(err)
	}
	if st.Mask&(hostbuild.StatxType|hostbuild.StatxIno|hostbuild.StatxMntID) == 0 || st.Mode&hostbuild.ModeTypeMask != hostbuild.ModeTypeDir {
		t.Errorf("store directory statx %+v", st)
	}
	if !locks[0].Missing {
		t.Errorf("absent lock reported %+v", locks[0])
	}
	if err := os.WriteFile(l.Path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, locks, err = s.StatCensus(dir, []string{l.Name})
	if err != nil {
		t.Fatal(err)
	}
	var sys syscall.Stat_t
	if err := syscall.Lstat(l.Path, &sys); err != nil {
		t.Fatal(err)
	}
	if locks[0].Missing || locks[0].Mode&hostbuild.ModeTypeMask != hostbuild.ModeTypeRegular ||
		locks[0].Ino != sys.Ino || locks[0].MntID != st.MntID {
		t.Errorf("lock statx %+v (lstat ino %d, store mount %d)", locks[0], sys.Ino, st.MntID)
	}
	mi, err := s.Mountinfo()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := hostbuild.MountDevice(mi, st.MntID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("store mount %d = %v; lock stx_dev %v (equal only if the filesystem isn't stacked)", st.MntID, dev, locks[0].Dev)

	// A symbolic link at L(o) is reported as one, never followed.
	if err := os.Remove(l.Path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, l.Path); err != nil {
		t.Fatal(err)
	}
	_, locks, err = s.StatCensus(dir, []string{l.Name})
	if err != nil || locks[0].Mode&hostbuild.ModeTypeMask != hostbuild.ModeTypeSymlink {
		t.Errorf("symlink at L(o): %+v %v", locks, err)
	}
	if o := hostbuild.ObserveT4(s, dir, []hostbuild.PlannedLock{l}, localCfg(t)); o.Established ||
		(inInitialPIDNamespace(t) && !strings.Contains(o.Reason, "not a regular file")) {
		t.Errorf("symlink at L(o) observed as %+v", o)
	}

	// The store directory itself must not be a symbolic link.
	link := filepath.Join(t.TempDir(), "store-link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StatCensus(link, []string{l.Name}); !errors.Is(err, syscall.ELOOP) && !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("store directory symlink followed: %v", err)
	}
	if _, _, err := s.StatCensus(dir, []string{"../x.lock"}); err == nil {
		t.Error("name with a slash accepted")
	}
}

func TestHeldFlockReal(t *testing.T) {
	requireProcLocks(t)
	dir, l := setup(t)
	s := Source{}
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	st, locks, err := s.StatCensus(dir, []string{l.Name})
	if err != nil {
		t.Fatal(err)
	}
	mi, err := s.Mountinfo()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := hostbuild.MountDevice(mi, st.MntID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.ReadProcLocks()
	if err != nil {
		t.Fatal(err)
	}
	data := r.Data
	if r.More {
		// Not a valid observation (ObserveT4 refuses it below). For the
		// association check only, read the whole file to EOF; the held
		// lock can't be missed while this test holds it.
		t.Logf("/proc/locks needs more than one read here (%d bytes in the first)", len(r.Data))
		if data, err = os.ReadFile("/proc/locks"); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := hostbuild.ParseProcLocks(data)
	if err != nil {
		t.Fatalf("this machine's /proc/locks doesn't parse: %v", err)
	}
	found := false
	for _, e := range entries {
		if e.Major == dev.Major && e.Minor == dev.Minor && e.Inode == locks[0].Ino && e.Type == "FLOCK" {
			found = true
		}
	}
	if !found {
		t.Fatalf("held flock on %v inode %d not found in /proc/locks", dev, locks[0].Ino)
	}

	o := hostbuild.ObserveT4(s, dir, []hostbuild.PlannedLock{l}, localCfg(t))
	if o.Established {
		t.Fatalf("T4 established while the lock is held: %+v", o)
	}
	switch {
	case !inInitialPIDNamespace(t):
		if !strings.Contains(o.Reason, "N36") && !strings.Contains(o.Reason, "N35") && !strings.Contains(o.Reason, "can't be read") {
			t.Errorf("nested PID namespace not refused: %+v", o)
		}
		t.Logf("nested PID namespace (e.g. a build sandbox): refused: %s", o.Reason)
	case !r.More && len(r.Data) < s.PageSize():
		if len(o.Locks) != 1 || !o.Locks[0].Held || o.StoreMountDev != dev.String() {
			t.Errorf("observation %+v", o)
		}
	default:
		t.Logf("/proc/locks is %d bytes here, not a valid single observation: not established (%s)", len(data), o.Reason)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	o = hostbuild.ObserveT4(s, dir, []hostbuild.PlannedLock{l}, localCfg(t))
	if len(o.Locks) == 1 && o.Locks[0].Held {
		t.Errorf("released lock still held: %+v", o)
	}
	t.Logf("after release: established=%t (%s); other locks on the test filesystem may block D13-free cases", o.Established, o.Reason)
}

func TestReadProcLocksSingleRead(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small")
	line := []byte("1: FLOCK  ADVISORY  WRITE 1 00:20:5 0 EOF\n")
	if err := os.WriteFile(small, line, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Source{ProcLocksPath: small}.ReadProcLocks()
	if err != nil || r.More || string(r.Data) != string(line) {
		t.Errorf("small: %d bytes, more=%t, %v", len(r.Data), r.More, err)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, make([]byte, hostbuild.ProcLocksReadSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err = Source{ProcLocksPath: big}.ReadProcLocks()
	if err != nil || !r.More {
		t.Errorf("big: more=%t, %v", r.More, err)
	}
	if _, err := (Source{ProcLocksPath: filepath.Join(dir, "absent")}).ReadProcLocks(); err == nil {
		t.Error("absent file read")
	}
}

func TestEnvironmentReal(t *testing.T) {
	env, err := Source{}.Environment()
	if err != nil {
		o := hostbuild.ObserveT4(Source{}, t.TempDir(), []hostbuild.PlannedLock{{}}, localCfg(t))
		if o.Established {
			t.Fatal("established without an environment")
		}
		t.Skipf("environment unavailable here: %v", err)
	}
	if env.ProcMagic != hostbuild.ProcSuperMagic || env.PIDNSMagic != hostbuild.NSFSMagic || env.ProcDev == 0 {
		t.Errorf("environment %+v", env)
	}
	id, err := hostbuild.ParseBuildID(env.KernelNotes)
	t.Logf("kernel %s %s build-id %s (%v); pid ns inode %#x (initial %t); /proc/self %s, getpid %d",
		env.UnameRelease, env.UnameMachine, id, err, env.PIDNSIno, env.PIDNSIno == hostbuild.PIDNSInitIno, env.ProcSelf, env.Getpid)
	// The workstation's kernel isn't in the production support list.
	o := hostbuild.ObserveT4(Source{}, t.TempDir(), []hostbuild.PlannedLock{}, hostbuild.T4Config{Kernels: hostbuild.VerifiedKernels()})
	if o.Established {
		t.Error("established without a host identity")
	}
}

func TestReadHostKernel(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k.json")
	if err := os.WriteFile(p, []byte(`{"schema":"strata-kernel-identity/1","release":"6.18.64","machine":"x86_64","package":"/nix/store/qpbd6dabgk9zhg2i8f47shfkl89i5ag4-linux-6.18.64"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHostKernel(p); err == nil || !strings.Contains(err.Error(), "outside the Nix store") {
		t.Errorf("non-store file accepted: %v", err)
	}
	if _, err := ReadHostKernel(filepath.Join(dir, "absent")); err == nil {
		t.Error("missing file accepted")
	}
}
