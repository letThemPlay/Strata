package buildctl

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"syscall"
)

// OwnerFile is the controller-wide ownership lock of the build journals
// (R-S slice 1), in the controller's state directory. Exactly one process
// may own the build journals: the controller takes an exclusive,
// non-blocking flock on it (AcquireOwner) before any journal is opened,
// created or recovered, and holds it for the rest of the controller
// process's life.
//
// Lifetime guarantee (R-S Finding A): the lock is held from AcquireOwner
// until Owner.Close (the controller's orderly shutdown) or the process's
// exit, whichever comes first, independently of whether any Manager is
// still reachable. The Owner holds a raw descriptor, not an *os.File, so
// no garbage-collector finalizer can close it; the controller retains the
// Owner in its top-level lifecycle (Controller.buildsOwner) and keeps it
// when startup recovery fails. The kernel releases the lock when the
// process exits (normally, by SIGKILL or at a systemd restart); nothing
// is left behind across a reboot. The descriptor is close-on-exec, so no
// child process (the start gate, Nix) inherits it.
//
// Within one process, j.mu serializes the appends of one journal object;
// this lock is what keeps a second process (a second controller, a
// manual run as the controller's user) from opening the same journals.
// Processes that ignore the lock (root, or anything rewriting the files
// directly) are outside the threat model (addendum §12.3 "Integrity
// scope").
const OwnerFile = "builds.owner"

// ErrOwnerBusy is returned when another process owns the build journals.
var ErrOwnerBusy = errors.New("another process owns the host build journals (is a second controller using this state directory?)")

// Owner is a held ownership lock of one state directory's build journals.
type Owner struct {
	dir  string
	mu   sync.Mutex
	fd   int
	held bool
}

// AcquireOwner takes the ownership lock of dir: exclusive, never waiting.
// The lock is held until Close or the process's exit. The file is opened
// without following a symlink and must be a regular file.
func AcquireOwner(dir string) (*Owner, error) {
	path := filepath.Join(dir, OwnerFile)
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("build journal ownership: %s: %w", path, err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		_ = syscall.Close(fd)
		if err == nil {
			err = fmt.Errorf("%s is not a regular file", path)
		}
		return nil, fmt.Errorf("build journal ownership: %w", err)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", ErrOwnerBusy, path)
		}
		return nil, fmt.Errorf("build journal ownership: %s: %w", path, err)
	}
	return &Owner{dir: dir, fd: fd, held: true}, nil
}

// Dir is the state directory the Owner owns.
func (o *Owner) Dir() string { return o.dir }

// Held reports whether the lock is still held (not closed).
func (o *Owner) Held() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.held
}

// Close releases the lock (the controller's orderly shutdown, after every
// build operation ended). Every Manager using this Owner is unusable
// afterwards. Idempotent.
func (o *Owner) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.held {
		return nil
	}
	o.held = false
	if err := syscall.Close(o.fd); err != nil { // closing the only descriptor releases the flock
		return fmt.Errorf("releasing build journal ownership: %w", err)
	}
	return nil
}

// errNotReady is the refusal of every journal-accessing entry point
// before a successful Recover (ownership held and every journal
// recovered), after a failed one, and after the Owner was closed.
func errNotReady() error {
	return refuse(CodeUnavailable, "host builds are not available: startup recovery has not completed")
}

// readyLocked returns errNotReady unless the Manager's Owner holds the
// lock and Recover completed (m.mu held).
func (m *Manager) readyLocked() error {
	if !m.ready || !m.Owner.Held() {
		return errNotReady()
	}
	return nil
}

// retire makes the Manager unusable without releasing its Owner (tests:
// a restart is simulated by a new Manager over the same state; the
// replaced one must not be used any more).
func (m *Manager) retire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ready = false
}
