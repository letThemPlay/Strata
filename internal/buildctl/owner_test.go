package buildctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// R-S slice 1: the controller-wide ownership lock and the readiness guard.

// notReady asserts err is the not-ready refusal (unavailable).
func notReady(t *testing.T, what string, err error) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) || r.Code != CodeUnavailable {
		t.Errorf("%s: %v, want the unavailable (not ready) refusal", what, err)
	}
}

// entryPointsRefused checks every journal-accessing public entry point of
// m refuses as not ready, and that nothing was created under dir/builds.
func entryPointsRefused(t *testing.T, m *Manager, dir string) {
	t.Helper()
	ctx := t.Context()
	id := "hb-20261201T120000Z-abcdef"
	// call runs one entry point; a panic means it ran past the readiness
	// guard into a dependency the unready Manager doesn't have: reported
	// as that assertion's failure, not as a crash.
	call := func(name string, f func() error) {
		t.Helper()
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("reached past the readiness guard (panic: %v)", p)
				}
			}()
			err = f()
		}()
		notReady(t, name, err)
	}
	call("Create", func() error { _, err := m.Create(ctx, 1000, nil); return err })
	call("Show", func() error { _, err := m.Show(id); return err })
	call("List", func() error { _, _, err := m.List(10, ""); return err })
	call("Admission", func() error { _, err := m.Admission(); return err })
	call("Resolve", func() error { _, err := m.Resolve(ctx, id, 1000); return err })
	call("RecoverRoot", func() error { _, err := m.RecoverRoot(ctx, id, 1000); return err })
	if _, err := m.journal(id); err == nil {
		t.Error("journal lookup succeeded")
	}
	if st := m.Status(); st.Current != nil || st.Admission.State == "open" {
		t.Errorf("Status before readiness: %+v", st)
	}
	m.retention() // must not touch anything
	if ents, err := os.ReadDir(filepath.Join(dir, "builds")); err == nil && len(ents) != 0 {
		t.Errorf("builds created by a Manager that isn't ready: %v", ents)
	}
}

// TestOwnerNotReadyBeforeRecover: before Recover nothing journal-related
// is usable, not even Create (which could otherwise create a journal
// without startup recovery having run).
// TestOwnerNotReadyBeforeRecover: before Recover nothing journal-related
// is usable, not even Create (which could otherwise create a journal
// without startup recovery having run); and a Manager doesn't take the
// ownership itself.
func TestOwnerNotReadyBeforeRecover(t *testing.T) {
	dir := t.TempDir()
	m := bareManager(dir, nil)
	entryPointsRefused(t, m, dir)
	if err := m.Recover(t.Context()); err == nil {
		t.Fatal("Recover without an Owner succeeded")
	}
	entryPointsRefused(t, m, dir)
	if _, err := os.Stat(filepath.Join(dir, OwnerFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ownership taken by a Manager: %v", err)
	}
}

// TestOwnerSecondManagerRefused: a second owner of one state directory
// (a second controller) can't be acquired; a Manager without a held Owner
// (or with another directory's) stays unusable and creates nothing.
func TestOwnerSecondManagerRefused(t *testing.T) {
	e := newEnv(t) // e.owner owns e.state
	if _, err := AcquireOwner(e.state); !errors.Is(err, ErrOwnerBusy) {
		t.Fatalf("second AcquireOwner: %v, want ErrOwnerBusy", err)
	}
	m2 := e.manager2()
	m2.Owner = nil
	if err := m2.Recover(t.Context()); err == nil {
		t.Fatal("Recover without the Owner succeeded")
	}
	entryPointsRefused(t, m2, t.TempDir())
	other, err := AcquireOwner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	m3 := e.manager2()
	m3.Owner = other
	if err := m3.Recover(t.Context()); err == nil {
		t.Fatal("Recover with another directory's Owner succeeded")
	}
	// The owner is unaffected.
	if _, err := e.m.Admission(); err != nil {
		t.Errorf("owner: %v", err)
	}
}

// manager2 is a second Manager over e's state.
func (e *env) manager2() *Manager {
	m := *e.manager0()
	return &m
}

// TestOwnerRecoveryFailureKeepsOwnership: a failed Recover leaves the
// Manager unusable and not retryable, and does not release the ownership:
// with the Manager dropped and the garbage collector run, another process
// still can't take the lock.
func TestOwnerRecoveryFailureKeepsOwnership(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "builds"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	owner := mustOwner(t, dir)
	func() {
		m := bareManager(dir, owner)
		if err := m.Recover(t.Context()); err == nil {
			t.Fatal("Recover succeeded over an unreadable builds directory")
		}
		entryPointsRefused(t, m, t.TempDir())
		if err := m.Recover(t.Context()); err == nil {
			t.Error("Recover retried on a failed Manager")
		}
	}() // the Manager is unreachable from here on: only the Owner remains
	collect()
	if !owner.Held() {
		t.Fatal("a failed recovery released the ownership")
	}
	probeBusy(t, dir)
}

// TestOwnerSurvivesGC: the lock is held by the Owner's raw descriptor: with
// every reference to the Owner and its Managers dropped and the garbage
// collector run repeatedly, another process still can't take the lock
// (no finalizer closes it). It ends only with the process: here, the
// test binary's exit (see TestOwnerCrossProcess for a killed process).
func TestOwnerSurvivesGC(t *testing.T) {
	dir := t.TempDir()
	func() {
		o := mustOwner(t, dir)
		m := bareManager(dir, o)
		if err := m.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}() // o and m are unreachable from here on
	collect()
	probeBusy(t, dir)
}

// TestOwnerOrderlyShutdownReleases: Close (the controller's orderly
// shutdown) releases the lock: another process can take it; every Manager
// using the Owner is unusable from then on; Close is idempotent.
func TestOwnerOrderlyShutdownReleases(t *testing.T) {
	dir := t.TempDir()
	o := mustOwner(t, dir)
	m := bareManager(dir, o)
	if err := m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	probeBusy(t, dir) // held until shutdown
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	entryPointsRefused(t, m, t.TempDir())
	probeFree(t, dir)
}

// TestOwnerFileSafeOpen: the lock file is a regular 0600 file; a symlink
// in its place is refused (O_NOFOLLOW), not followed; the descriptor is
// close-on-exec.
func TestOwnerFileSafeOpen(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, filepath.Join(dir, OwnerFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireOwner(dir); err == nil {
		t.Fatal("a symlinked ownership file was accepted")
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the symlink was followed: %v", err)
	}

	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, OwnerFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireOwner(dir); err == nil {
		t.Fatal("a directory as the ownership file was accepted")
	}

	dir = t.TempDir()
	o := mustOwner(t, dir)
	st, err := os.Lstat(filepath.Join(dir, OwnerFile))
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 {
		t.Errorf("ownership file: %v %v", st.Mode(), err)
	}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(o.fd), syscall.F_GETFD, 0)
	if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Errorf("ownership descriptor not close-on-exec: flags %#x %v", flags, errno)
	}
}

// Helper process modes (re-executed test binary).
const ownerHelperEnv = "STRATA_BUILDCTL_OWNER_HELPER"

// TestOwnerHelperProcess is not a test: run as a child, it either holds
// the ownership of $DIR until killed ("hold", with every reference to its
// Owner dropped and the garbage collector running throughout), tries to
// take it once ("probe": prints "busy", "free" or an error), or lists its
// own open descriptors' targets ("fds").
func TestOwnerHelperProcess(_ *testing.T) {
	switch os.Getenv(ownerHelperEnv) {
	case "hold":
		if err := acquireAndDrop(os.Getenv("DIR")); err != nil {
			fmt.Println("error:", err)
			os.Exit(2)
		}
		fmt.Println("held")
		for range 300 { // bounded: a broken lock can't hang the suite
			runtime.GC()
			time.Sleep(100 * time.Millisecond)
		}
		os.Exit(0)
	case "probe":
		o, err := AcquireOwner(os.Getenv("DIR"))
		switch {
		case errors.Is(err, ErrOwnerBusy):
			fmt.Println("busy")
		case err != nil:
			fmt.Println("error:", err)
		default:
			_ = o.Close()
			fmt.Println("free")
		}
		os.Exit(0)
	case "fds":
		ents, _ := os.ReadDir("/proc/self/fd")
		for _, e := range ents {
			if l, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil {
				fmt.Println(l)
			}
		}
		os.Exit(0)
	}
}

// acquireAndDrop takes the ownership and keeps no reference to it.
func acquireAndDrop(dir string) error {
	_, err := AcquireOwner(dir)
	return err
}

func helper(t *testing.T, mode, dir string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnerHelperProcess$") //nolint:gosec // the test binary
	cmd.Env = append(os.Environ(), ownerHelperEnv+"="+mode, "DIR="+dir)
	return cmd
}

// probe asks another process to take dir's lock once.
func probe(t *testing.T, dir string) string {
	t.Helper()
	out, err := helper(t, "probe", dir).Output()
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func probeBusy(t *testing.T, dir string) {
	t.Helper()
	if got := probe(t, dir); got != "busy" {
		t.Fatalf("another process could take the ownership while it is held: %q", got)
	}
}

func probeFree(t *testing.T, dir string) {
	t.Helper()
	if got := probe(t, dir); got != "free" {
		t.Fatalf("another process can't take the released ownership: %q", got)
	}
}

// collect runs the garbage collector until finalizers had their chance.
func collect() {
	for range 5 {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
}

func mustOwner(t *testing.T, dir string) *Owner {
	t.Helper()
	o, err := AcquireOwner(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.Close() })
	return o
}

// TestOwnerCrossProcess: another process holding the ownership (with its
// Owner unreachable and the garbage collector running in it) refuses this
// one's; once that process is killed (SIGKILL, no cleanup) the kernel has
// released the lock and this process acquires it and recovers.
func TestOwnerCrossProcess(t *testing.T) {
	dir := t.TempDir()
	cmd := helper(t, "hold", dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "held" {
		_ = cmd.Process.Kill()
		t.Fatalf("helper: %q", line)
	}
	time.Sleep(500 * time.Millisecond) // several GC cycles in the holder
	if _, err := AcquireOwner(dir); !errors.Is(err, ErrOwnerBusy) {
		_ = cmd.Process.Kill()
		t.Fatalf("AcquireOwner while another process owns: %v", err)
	}
	m := bareManager(dir, nil)
	entryPointsRefused(t, m, dir)
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	m2 := bareManager(dir, mustOwner(t, dir))
	if err := m2.Recover(t.Context()); err != nil {
		t.Fatalf("Recover after the owner was killed: %v", err)
	}
	if _, _, err := m2.List(10, ""); err != nil {
		t.Errorf("recovered Manager: %v", err)
	}
}

// TestOwnerNotInherited: a child process started while this process owns
// the journals has no descriptor of the ownership file (the inspected
// child's /proc/self/fd only), and can't take the lock.
func TestOwnerNotInherited(t *testing.T) {
	dir := t.TempDir()
	o := mustOwner(t, dir)
	if fds := openTargets(t); !strings.Contains(fds, filepath.Join(dir, OwnerFile)) {
		t.Fatalf("the parent holds no ownership descriptor:\n%s", fds)
	}
	out, err := helper(t, "fds", dir).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), OwnerFile) {
		t.Errorf("the child inherited the ownership descriptor:\n%s", out)
	}
	probeBusy(t, dir)
	if !o.Held() {
		t.Fatal("ownership lost")
	}
}

// openTargets lists this process's open descriptors' targets.
func openTargets(t *testing.T) string {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range ents {
		if l, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

// TestOwnerEmptyStateReady: a state directory without builds/ (a new
// host) is not ready before Recover and is ready after it; Recover itself
// creates nothing under builds/ (Create does, once ready).
func TestOwnerEmptyStateReady(t *testing.T) {
	dir := t.TempDir()
	m := bareManager(dir, mustOwner(t, dir))
	entryPointsRefused(t, m, dir)
	if err := m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "builds")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Recover created builds/: %v", err)
	}
	if l, _, err := m.List(10, ""); err != nil || len(l) != 0 {
		t.Fatalf("List: %v %v", l, err)
	}
	if _, err := m.Show("hb-20261201T120000Z-abcdef"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Show: %v, want not found (ready)", err)
	}
}

// TestOwnerPartialRecoveryUnusable: one build recovers, a later one can't
// be opened: Recover fails and the Manager stays unusable; the build that
// did recover is not reachable through any entry point; the ownership is
// kept.
func TestOwnerPartialRecoveryUnusable(t *testing.T) {
	e := newEnv(t)
	s, err := e.m.Create(context.Background(), 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.m.Wait()
	bad := filepath.Join(e.state, "builds", "hb-20991231T235959Z-ffffff") // sorts after s
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, buildjournal.RegistrationFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = e.restartRecover()
	if err == nil || !strings.Contains(err.Error(), "hb-20991231T235959Z-ffffff") {
		t.Fatalf("Recover: %v", err)
	}
	if _, err := e.m.Show(s.ID); err == nil {
		t.Fatal("a build recovered by a failed Recover is reachable")
	} else {
		notReady(t, "Show", err)
	}
	entryPointsRefused(t, e.m, t.TempDir())
	if !e.owner.Held() {
		t.Fatal("a failed recovery released the ownership")
	}
	probeBusy(t, e.state)
}

// TestOwnerConcurrentRecover: concurrent Recover calls on one Manager:
// exactly one runs; the others fail without touching the journals.
func TestOwnerConcurrentRecover(t *testing.T) {
	dir := t.TempDir()
	m := bareManager(dir, mustOwner(t, dir))
	const n = 8
	errs := make(chan error, n)
	var start sync.WaitGroup
	start.Add(1)
	for range n {
		go func() {
			start.Wait()
			errs <- m.Recover(context.Background())
		}()
	}
	start.Done()
	ok := 0
	for range n {
		if err := <-errs; err == nil {
			ok++
		} else if !strings.Contains(err.Error(), "already ran") {
			t.Errorf("concurrent Recover: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d Recovers succeeded, want 1", ok)
	}
	if _, _, err := m.List(10, ""); err != nil {
		t.Fatal(err)
	}
}

// bareManager is a Manager over dir with owner and a real (empty) root
// manager, so that an entry point reaching past the readiness guard
// returns normally and the not-ready assertion itself fails (never a
// nil-pointer panic).
func bareManager(dir string, owner *Owner) *Manager {
	return &Manager{Owner: owner, Dir: dir, Roots: &hostroots.Manager{StateDir: dir, AutoDir: dir, UID: os.Getuid(), AutoUID: os.Getuid()}}
}
