package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests run the real git. To stop it in the middle of a reference
// transaction, while it holds its lock files, the fetch runs a
// reference-transaction hook: git calls it in the "prepared" state, after
// it has locked every reference it updates. The controller disables
// hooks; a wrapper enables this one for the test only.

// held is a real-git fixture whose fetch can be held mid-transaction.
type held struct {
	*fixture
	dir  string // the test's directory: fifo, pids, control files
	logs *bytes.Buffer
}

func newHeld(t *testing.T) *held {
	t.Helper()
	f := newFixture(t)
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	sh := bash(t)
	hooks := filepath.Join(dir, "hooks")
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	// The hook holds the transaction once per file "hold" (removed when it
	// holds), and records git's process ID and the updates.
	hook := "#!" + sh + "\nD=" + dir + "\n" + `cat > $D/updates
[ "$1" = prepared ] && [ -e $D/hold ] || exit 0
rm -f $D/hold
echo $PPID > $D/gitpid
echo ready > $D/ready
sleep 1000 & wait
`
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte(hook), 0o700); err != nil { //nolint:gosec // An executable test script.
		t.Fatal(err)
	}
	// The wrapper replaces git with the real git (exec: same process), with
	// that hook, and records each command.
	wrapper := "#!" + sh + "\nD=" + dir + "\n" + `args=()
for a; do
  [ "$a" = core.hooksPath=/dev/null ] && a=core.hooksPath=` + hooks + `
  args+=("$a")
done
for a; do case $a in init|fetch|symbolic-ref|maintenance|rev-parse|cat-file|verify-commit|log|merge-base|ls-tree) echo $a >> $D/commands; break;; esac; done
exec ` + realGit + ` "${args[@]}"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(wrapper), 0o700); err != nil { //nolint:gosec // An executable test script.
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &held{fixture: f, dir: dir, logs: &bytes.Buffer{}}
	f.repo.Git = filepath.Join(dir, "git")
	f.repo.killGrace, f.repo.reapTimeout = 500*time.Millisecond, 3*time.Second
	f.repo.Log = slog.New(slog.NewJSONHandler(h.logs, nil))
	t.Cleanup(func() { _ = h.repo.Close() })
	return h
}

// fetchHeld starts a Fetch whose fetch transaction is held, waits until
// git holds its locks, runs interrupt (given git's PID), and returns
// Fetch's error and the lock files present while it was held.
func (h *held) fetchHeld(t *testing.T, interrupt func(ctxCancel context.CancelFunc, git int)) ([]string, error) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, "hold"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.repo.Fetch(ctx)
		done <- err
	}()
	ready := make(chan struct{})
	go func() {
		if fifo, err := os.Open(filepath.Join(h.dir, "ready")); err == nil {
			_, _ = fifo.Read(make([]byte, 16))
			_ = fifo.Close()
		}
		close(ready)
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Fetch returned before the transaction was held: %v", err)
	}
	locks, err := h.repo.lockFiles()
	if err != nil {
		t.Fatal(err)
	}
	interrupt(cancel, readPID(t, filepath.Join(h.dir, "gitpid")))
	return locks, <-done
}

func (h *held) commands(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.dir, "commands"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// clean checks that the repository holds no lock file, no marker, and no
// running git.
func (h *held) clean(t *testing.T) {
	t.Helper()
	if locks, _ := h.repo.lockFiles(); len(locks) != 0 {
		t.Errorf("lock files remain: %v", locks)
	}
	if _, err := os.Stat(h.repo.Dir + markerSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marker remains: %v", err)
	}
	if free, err := h.repo.inflightFree(); !free || err != nil {
		t.Errorf("a git process remains: %v %v", free, err)
	}
}

// prime fetches a first signed commit, so that HEAD names the branch.
func (h *held) prime(t *testing.T) string {
	t.Helper()
	first := h.commit(t, "a", "1", h.trusted)
	h.push(t, false)
	if head, err := h.repo.Fetch(context.Background()); err != nil || head != first {
		t.Fatalf("Fetch: %q %v", head, err)
	}
	h.clean(t)
	return first
}

var heldLocks = []string{"HEAD.lock", "refs/heads/main.lock"}

// A and D, with the real git: cancellation sends SIGTERM to git while it
// holds HEAD.lock and refs/heads/main.lock; git removes them; the
// operation is interrupted; a later fetch succeeds without any recovery.
func TestRealGitCancelledInTransaction(t *testing.T) {
	h := newHeld(t)
	first := h.prime(t)
	second := h.commit(t, "b", "2", h.trusted)
	h.push(t, false)

	var git int
	locks, err := h.fetchHeld(t, func(cancel context.CancelFunc, pid int) { git = pid; cancel() })
	if !slices.Equal(locks, heldLocks) {
		t.Fatalf("locks while held: %v, want %v", locks, heldLocks)
	}
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Fetch: %v, want ErrInterrupted", err)
	}
	if alive(git) || groupRunning(git) {
		t.Error("git or its hook still runs")
	}
	if left, _ := h.repo.lockFiles(); len(left) != 0 {
		t.Errorf("git left %v after SIGTERM", left)
	}
	if ref, _ := os.ReadFile(filepath.Join(h.repo.Dir, "refs", "heads", "main")); strings.TrimSpace(string(ref)) != first {
		t.Errorf("the interrupted transaction changed the branch: %q", ref)
	}
	head, err := h.repo.Fetch(context.Background())
	if err != nil || head != second {
		t.Fatalf("next Fetch: %q %v", head, err)
	}
	if strings.Contains(h.logs.String(), "removed a lock file") {
		t.Errorf("a recovery ran, though git cleaned up: %s", h.logs)
	}
	h.clean(t)
}

// D. git killed (SIGKILL) while holding its locks leaves them; the next
// Fetch proves no git runs, recognizes the interrupted fetch's locks,
// removes exactly those (logging each), and succeeds; signature and
// history checks are unchanged.
func TestRealGitKilledInTransactionRecovers(t *testing.T) {
	h := newHeld(t)
	first := h.prime(t)
	second := h.commit(t, "b", "2", h.trusted)
	h.push(t, false)

	var git int
	_, err := h.fetchHeld(t, func(_ context.CancelFunc, pid int) {
		git = pid
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil {
		t.Fatal("Fetch succeeded although git was killed")
	}
	if alive(git) || groupRunning(git) {
		t.Error("the killed git's hook still runs")
	}
	left, _ := h.repo.lockFiles()
	if !slices.Equal(left, heldLocks) {
		t.Fatalf("locks left by the killed git: %v, want %v", left, heldLocks)
	}
	var m marker
	if data, err := os.ReadFile(h.repo.Dir + markerSuffix); err != nil || json.Unmarshal(data, &m) != nil || m.Op != opFetch {
		t.Fatalf("marker %+v: %v", m, err)
	}

	head, err := h.repo.Fetch(context.Background())
	if err != nil || head != second {
		t.Fatalf("Fetch after the kill: %q %v", head, err)
	}
	for _, l := range heldLocks {
		if !strings.Contains(h.logs.String(), `"msg":"git repository: removed a lock file left by an interrupted operation","repository":"`+h.repo.Dir+`","lock":"`+l+`","operation":"fetch"`) {
			t.Errorf("no recovery log for %s:\n%s", l, h.logs)
		}
	}
	h.clean(t)
	if signer, err := h.repo.Verify(context.Background(), head, first); err != nil || signer != "alice" {
		t.Errorf("Verify after recovery: %q %v", signer, err)
	}
}

// E. Lock files that cannot be attributed to an interrupted operation
// of this controller are left alone, and no git command runs.
func TestUnprovenLocksAreRefused(t *testing.T) {
	marked := func(op string, at time.Time) func(*testing.T, *held) {
		return func(t *testing.T, h *held) {
			t.Helper()
			if err := h.repo.writeMarker(marker{Op: op, Started: at, PID: 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	lock := func(rel string) func(*testing.T, *held) {
		return func(t *testing.T, h *held) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(h.repo.Dir, filepath.FromSlash(rel)), []byte("0123\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		setup []func(*testing.T, *held)
		want  string
	}{
		"no marker": {
			[]func(*testing.T, *held){lock("HEAD.lock")}, "no interrupted operation of this controller is recorded",
		},
		"a lock the operation can't leave": {
			[]func(*testing.T, *held){marked(opFetch, time.Now().Add(-time.Minute)), lock("HEAD.lock"), lock("refs/heads/other.lock")},
			"refs/heads/other.lock is not a lock file the interrupted fetch can leave",
		},
		"another operation's lock": {
			[]func(*testing.T, *held){marked(opSymbolicRef, time.Now().Add(-time.Minute)), lock("refs/heads/main.lock")},
			"refs/heads/main.lock is not a lock file the interrupted symbolic-ref can leave",
		},
		"older than the operation": {
			[]func(*testing.T, *held){lock("HEAD.lock"), func(t *testing.T, h *held) {
				t.Helper()
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(filepath.Join(h.repo.Dir, "HEAD.lock"), old, old); err != nil {
					t.Fatal(err)
				}
			}, marked(opFetch, time.Now().Add(-time.Minute))},
			"HEAD.lock predates the interrupted fetch",
		},
		"not a regular file": {
			[]func(*testing.T, *held){marked(opFetch, time.Now().Add(-time.Minute)), func(t *testing.T, h *held) {
				t.Helper()
				if err := os.Symlink("/dev/null", filepath.Join(h.repo.Dir, "HEAD.lock")); err != nil {
					t.Fatal(err)
				}
			}},
			"HEAD.lock is not a regular file",
		},
		"an unreadable marker": {
			[]func(*testing.T, *held){lock("HEAD.lock"), func(t *testing.T, h *held) {
				t.Helper()
				if err := os.WriteFile(h.repo.Dir+markerSuffix, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}},
			"unreadable",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHeld(t)
			h.prime(t)
			for _, s := range tc.setup {
				s(t, h)
			}
			before := snapshot(t, h.repo.Dir)
			ran := len(h.commands(t))
			_, err := h.repo.Fetch(context.Background())
			if !errors.Is(err, ErrRepoLocked) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Nothing was removed") {
				t.Fatalf("Fetch: %v, want ErrRepoLocked: %s", err, tc.want)
			}
			if after := snapshot(t, h.repo.Dir); after != before {
				t.Errorf("the repository changed:\n%s\n---\n%s", before, after)
			}
			if got := h.commands(t)[ran:]; len(got) != 0 {
				t.Errorf("git ran: %v", got)
			}
			if !strings.Contains(h.logs.String(), `"msg":"git repository: lock files not removed"`) {
				t.Errorf("no refusal log:\n%s", h.logs)
			}
		})
	}
}

// E. While a process holding the inflight token runs (a git process
// started earlier, e.g. by a controller that was killed), recovery
// doesn't start, even for locks it could otherwise remove; once it has
// exited, recovery proceeds.
func TestLiveGitBlocksRecovery(t *testing.T) {
	h := newHeld(t)
	h.prime(t)
	second := h.commit(t, "b", "2", h.trusted)
	h.push(t, false)
	if err := h.repo.writeMarker(marker{Op: opFetch, Started: time.Now(), PID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repo.Dir, "HEAD.lock"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	token, err := h.repo.inflightToken()
	if err != nil {
		t.Fatal(err)
	}
	live := exec.Command("sleep", "1000")
	live.ExtraFiles = []*os.File{token}
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	_ = token.Close()
	defer func() { _ = live.Process.Kill(); _ = live.Wait() }()

	before, ran := snapshot(t, h.repo.Dir), len(h.commands(t))
	if _, err := h.repo.Fetch(context.Background()); !errors.Is(err, ErrRepoBusy) {
		t.Fatalf("Fetch: %v, want ErrRepoBusy", err)
	}
	if snapshot(t, h.repo.Dir) != before || len(h.commands(t)) != ran {
		t.Error("the repository changed, or git ran, while a git process may be running")
	}
	_ = live.Process.Kill()
	_ = live.Wait()
	if head, err := h.repo.Fetch(context.Background()); err != nil || head != second {
		t.Fatalf("Fetch once it exited: %q %v", head, err)
	}
	h.clean(t)
}

// F. Repeated interruptions (SIGTERM, SIGKILL) and restarts (a new Repo
// on the same directory, as after a controller restart): no lock file
// accumulates, each fetch returns the branch head, and history checks
// hold throughout.
func TestRepeatedInterruptionsAndRestarts(t *testing.T) {
	h := newHeld(t)
	applied := h.prime(t)
	for i := range 9 {
		next := h.commit(t, "f", string(rune('a'+i)), h.trusted)
		h.push(t, false)
		var err error
		switch i % 3 {
		case 0:
			_, err = h.fetchHeld(t, func(cancel context.CancelFunc, _ int) { cancel() })
		case 1:
			_, err = h.fetchHeld(t, func(_ context.CancelFunc, pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) })
		case 2:
			_, err = h.fetchHeld(t, func(cancel context.CancelFunc, _ int) { cancel() })
			// The controller restarts: a new Repo takes over the directory.
			if cerr := h.repo.Close(); cerr != nil {
				t.Fatal(cerr)
			}
			h.repo = &Repo{
				Dir: h.repo.Dir, URL: h.repo.URL, Branch: "main", AllowedSignersFile: h.repo.AllowedSignersFile, Git: h.repo.Git,
				allowFile: true, killGrace: h.repo.killGrace, reapTimeout: h.repo.reapTimeout, Log: h.repo.Log,
			}
		}
		if err == nil {
			t.Fatalf("cycle %d: the interrupted Fetch succeeded", i)
		}
		head, err := h.repo.Fetch(context.Background())
		if err != nil || head != next {
			t.Fatalf("cycle %d: Fetch %q %v, want %s", i, head, err, next)
		}
		h.clean(t)
		if _, err := h.repo.Verify(context.Background(), head, applied); err != nil {
			t.Fatalf("cycle %d: Verify: %v", i, err)
		}
		applied = head
	}
	// The forward-only rule still holds after the recoveries: an ancestor
	// of the applied commit is refused.
	base := run(t, h.work, "git", "rev-parse", "HEAD~1")
	if _, err := h.repo.Verify(context.Background(), base, applied); !errors.Is(err, ErrRewound) {
		t.Errorf("an ancestor of the applied commit: %v, want ErrRewound", err)
	}
}

// snapshot describes every file of the repository (path, mode, size,
// content hash of small files) and its sibling marker.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	for _, root := range []string{dir, dir + markerSuffix} {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil //nolint:nilerr // Missing files are part of the description.
			}
			content := ""
			if info.Mode().IsRegular() && info.Size() < 4096 {
				data, _ := os.ReadFile(path) //nolint:gosec // G122: the test's own temporary directory.
				content = string(data)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, _ := os.Readlink(path)
				content = "-> " + target
			}
			b.WriteString(path + " " + info.Mode().String() + " " + content + "\n")
			return nil
		})
	}
	return b.String()
}
