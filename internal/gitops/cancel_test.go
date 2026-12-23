package gitops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests run a stand-in for git (a bash script) to control how it
// responds to signals; locks_test.go runs the real git.

// bash returns the path of bash for the scripts' first line.
func bash(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	return p
}

// alive reports whether process pid exists and is not a zombie.
func alive(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(data, ')')
	f := strings.Fields(string(data[i+1:]))
	return len(f) > 0 && f[0] != "Z" && f[0] != "X"
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// fakeRepo is a Repo whose git is a script; its "fetch" runs body
// (other commands succeed). The script sees $D (the test's directory)
// and $R (the repository). The repository exists, so Fetch doesn't run
// init.
type fakeRepo struct {
	dir  string
	repo *Repo
}

func newFakeRepo(t *testing.T, body string) *fakeRepo {
	t.Helper()
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo.git")
	if err := os.MkdirAll(filepath.Join(repoDir, "refs", "heads"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!" + bash(t) + "\nD=" + dir + "\nR=" + repoDir + "\n" +
		"for a; do case $a in fetch) break;; init|symbolic-ref|rev-parse|maintenance) echo 0123456789012345678901234567890123456789; exit 0;; esac; done\n" +
		body + "\n"
	fake := filepath.Join(dir, "git")
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil { //nolint:gosec // An executable test script.
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Repo{
		Dir: repoDir, URL: "https://git.example.org/x.git", Branch: "main", AllowedSignersFile: "/x", Git: fake,
		killGrace: 400 * time.Millisecond, reapTimeout: 3 * time.Second,
	}
	t.Cleanup(func() { _ = r.Close() })
	return &fakeRepo{dir: dir, repo: r}
}

// fetchCancelled starts Fetch, waits until the script reports it is
// ready (a line on the fifo D/ready), cancels it, and returns Fetch's
// error and the time from the cancellation to Fetch's return.
func (f *fakeRepo) fetchCancelled(t *testing.T) (time.Duration, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.repo.Fetch(ctx)
		done <- err
	}()
	ready := make(chan struct{})
	go func() {
		fifo, err := os.Open(filepath.Join(f.dir, "ready")) // blocks until the script opens it
		if err == nil {
			_, _ = fifo.Read(make([]byte, 16))
			_ = fifo.Close()
		}
		close(ready)
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Fetch returned before the script was ready: %v", err)
	}
	start := time.Now()
	cancel()
	err := <-done
	return time.Since(start), err
}

// A. Cancellation sends SIGTERM to git, which removes its lock file and
// exits; Fetch waits for it and reports the operation as interrupted,
// well before the grace period ends.
func TestCancelGraceful(t *testing.T) {
	f := newFakeRepo(t, `echo $$ > $D/leader
: > $R/refs/heads/main.lock
trap 'echo TERM >> $D/log; rm -f $R/refs/heads/main.lock; exit 143' TERM
sleep 1000 & echo $! > $D/child
echo ready > $D/ready
wait`)
	took, err := f.fetchCancelled(t)
	if !errors.Is(err, ErrInterrupted) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Fetch: %v, want ErrInterrupted (context canceled)", err)
	}
	if log, _ := os.ReadFile(filepath.Join(f.dir, "log")); string(log) != "TERM\n" {
		t.Errorf("git's TERM handler ran %q, want once", log)
	}
	if took >= f.repo.killGrace {
		t.Errorf("a graceful exit took %v, not less than the grace %v", took, f.repo.killGrace)
	}
	leader, child := readPID(t, filepath.Join(f.dir, "leader")), readPID(t, filepath.Join(f.dir, "child"))
	if alive(leader) || alive(child) || groupRunning(leader) {
		t.Errorf("processes remain: git %v, its child %v, group %v", alive(leader), alive(child), groupRunning(leader))
	}
	if locks, _ := f.repo.lockFiles(); len(locks) != 0 {
		t.Errorf("lock files remain: %v", locks)
	}
	// The interruption is recorded until the next prepare finds nothing
	// left, and clears it.
	if _, err := os.Stat(f.repo.Dir + markerSuffix); err != nil {
		t.Errorf("no operation marker after the interruption: %v", err)
	}
	f.repo.mu.Lock()
	err = f.repo.prepare(context.Background())
	f.repo.mu.Unlock()
	if _, serr := os.Stat(f.repo.Dir + markerSuffix); err != nil || !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("prepare: %v; marker %v", err, serr)
	}
}

// B. A git that ignores SIGTERM is killed after the grace, reaped, and
// leaves no process; the operation is interrupted.
func TestCancelForced(t *testing.T) {
	f := newFakeRepo(t, `echo $$ > $D/leader
trap 'echo TERM >> $D/log' TERM
echo ready > $D/ready
while :; do sleep 1000 & wait $!; done`)
	took, err := f.fetchCancelled(t)
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Fetch: %v, want ErrInterrupted", err)
	}
	grace := f.repo.killGrace
	if took < grace || took > grace+2*time.Second {
		t.Errorf("forced termination after %v, want after the grace %v and promptly", took, grace)
	}
	if log, _ := os.ReadFile(filepath.Join(f.dir, "log")); !strings.HasPrefix(string(log), "TERM\n") {
		t.Errorf("git was not sent SIGTERM first: %q", log)
	}
	leader := readPID(t, filepath.Join(f.dir, "leader"))
	if alive(leader) || groupRunning(leader) {
		t.Errorf("processes remain: git %v, group %v", alive(leader), groupRunning(leader))
	}
}

// C. A process git started that ignores SIGTERM and keeps writing into
// the repository is killed with the group: when Fetch returns, nothing
// of the operation runs or writes.
func TestCancelProcessTree(t *testing.T) {
	f := newFakeRepo(t, `echo $$ > $D/leader
( trap '' TERM; while :; do echo x >> $R/scribble; sleep 0.01; done ) &
echo $! > $D/writer
until [ -s $R/scribble ]; do sleep 0.005; done
trap 'exit 143' TERM
echo ready > $D/ready
sleep 1000 & wait`)
	took, err := f.fetchCancelled(t)
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Fetch: %v, want ErrInterrupted", err)
	}
	if took < f.repo.killGrace {
		t.Errorf("returned after %v, before the writer could have been killed (grace %v)", took, f.repo.killGrace)
	}
	leader, writer := readPID(t, filepath.Join(f.dir, "leader")), readPID(t, filepath.Join(f.dir, "writer"))
	if alive(writer) || groupRunning(leader) {
		t.Fatalf("the writer survived: %v, group %v", alive(writer), groupRunning(leader))
	}
	before, _ := os.ReadFile(filepath.Join(f.repo.Dir, "scribble"))
	time.Sleep(100 * time.Millisecond) // ten of the writer's periods
	after, _ := os.ReadFile(filepath.Join(f.repo.Dir, "scribble"))
	if len(before) == 0 || len(after) != len(before) {
		t.Errorf("the repository changed after Fetch returned: %d then %d bytes", len(before), len(after))
	}
}

// C. A git that exits successfully but leaves a process running in its
// group is not a success: the process is terminated and the operation
// fails, keeping its marker.
func TestStrayProcessIsTerminated(t *testing.T) {
	f := newFakeRepo(t, `echo $$ > $D/leader
sleep 1000 </dev/null >/dev/null 2>&1 &
echo $! > $D/stray
exit 0`)
	_, err := f.repo.Fetch(context.Background())
	if !errors.Is(err, errLeftRunning) {
		t.Fatalf("Fetch: %v, want errLeftRunning", err)
	}
	if alive(readPID(t, filepath.Join(f.dir, "stray"))) || groupRunning(readPID(t, filepath.Join(f.dir, "leader"))) {
		t.Error("the stray process survived")
	}
	if _, err := os.Stat(f.repo.Dir + markerSuffix); err != nil {
		t.Errorf("marker removed after a failed operation: %v", err)
	}
}

// C. A process that leaves git's process group (here, a job of its own
// under job control) escapes the group kill, but still holds the
// inherited token: the operation fails, and the repository is not
// changed again, by this Repo or by a new one (a restarted controller),
// until it has exited.
func TestEscapedProcessBlocksOwnership(t *testing.T) {
	f := newFakeRepo(t, `[ -e $D/escaped ] && exit 0
set -m
sleep 1000 </dev/null >/dev/null 2>&1 &
echo $! > $D/escaped
exit 0`)
	_, err := f.repo.Fetch(context.Background())
	escaped := readPID(t, filepath.Join(f.dir, "escaped"))
	t.Cleanup(func() { _ = syscall.Kill(escaped, syscall.SIGKILL) })
	if !errors.Is(err, ErrRepoBusy) {
		t.Fatalf("Fetch: %v, want ErrRepoBusy", err)
	}
	if pg, _ := syscall.Getpgid(escaped); pg != escaped {
		t.Fatalf("the process did not leave git's group (pgid %d)", pg)
	}
	if _, err := f.repo.Fetch(context.Background()); !errors.Is(err, ErrRepoBusy) {
		t.Errorf("second Fetch: %v, want ErrRepoBusy", err)
	}
	if err := f.repo.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := &Repo{Dir: f.repo.Dir, URL: f.repo.URL, Branch: "main", AllowedSignersFile: "/x", Git: f.repo.Git}
	defer func() { _ = restarted.Close() }()
	if _, err := restarted.Fetch(context.Background()); !errors.Is(err, ErrRepoBusy) {
		t.Errorf("a new Repo: %v, want ErrRepoBusy", err)
	}
	if err := syscall.Kill(escaped, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for alive(escaped) {
		time.Sleep(5 * time.Millisecond)
	}
	// Once it has exited, ownership is established again (the stand-in
	// escapes only once).
	if _, err := restarted.Fetch(context.Background()); err != nil {
		t.Errorf("after the process exited: %v", err)
	}
}

// A second Repo cannot change the repository while another holds it.
func TestOwnershipIsExclusive(t *testing.T) {
	f := newFakeRepo(t, `exit 0`)
	if _, err := f.repo.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	other := &Repo{Dir: f.repo.Dir, URL: f.repo.URL, Branch: "main", AllowedSignersFile: "/x", Git: f.repo.Git}
	defer func() { _ = other.Close() }()
	if _, err := other.Fetch(context.Background()); !errors.Is(err, ErrRepoBusy) {
		t.Errorf("second owner: %v, want ErrRepoBusy", err)
	}
	if err := f.repo.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Fetch(context.Background()); err != nil {
		t.Errorf("after the first owner closed: %v", err)
	}
}

// Changing commands never overlap, though Fetch is called concurrently.
func TestFetchesDoNotOverlap(t *testing.T) {
	f := newFakeRepo(t, `mkdir $D/busy 2>/dev/null || echo OVERLAP >> $D/overlap
sleep 0.02
rmdir $D/busy
exit 0`)
	errs := make(chan error, 8)
	for range 8 {
		go func() {
			_, err := f.repo.Fetch(context.Background())
			errs <- err
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(f.dir, "overlap")); err == nil {
		t.Errorf("overlapping fetches: %q", data)
	}
}
