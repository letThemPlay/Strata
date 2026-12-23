//go:build linux && (amd64 || arm64)

package hostroots

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// Filesystem access for the root lifecycle. Every lookup below the
// controller's state directory goes through directory descriptors opened
// with O_NOFOLLOW, one component at a time, each required to be a
// directory owned by the controller's UID; entries are inspected with
// AT_SYMLINK_NOFOLLOW and removed with unlinkat on the same descriptor.
// Nothing here follows a link or deletes recursively.

const (
	atSymlinkNoFollow = 0x100
	renameNoReplace   = 1
)

func fstatat(dirfd int, name string, st *syscall.Stat_t) error {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return fmt.Errorf("fstatat name: %w", err)
	}
	//nolint:gosec // newfstatat(2) with a NUL-terminated name and a Stat_t.
	_, _, e := syscall.Syscall6(sysNewfstatat, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(st)), atSymlinkNoFollow, 0, 0)
	if e != 0 {
		return fmt.Errorf("newfstatat: %w", e)
	}
	return nil
}

func readlinkat(dirfd int, name string) (string, error) {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return "", fmt.Errorf("readlinkat name: %w", err)
	}
	buf := make([]byte, 4096)
	//nolint:gosec // readlinkat(2) with a NUL-terminated name and a bounded buffer.
	n, _, e := syscall.Syscall6(syscall.SYS_READLINKAT, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if e != 0 {
		return "", fmt.Errorf("readlinkat: %w", e)
	}
	if int(n) >= len(buf) {
		return "", errors.New("link target too long")
	}
	return string(buf[:n]), nil
}

func renameNoReplaceAt(dirfd int, from, to string) error {
	pf, err := syscall.BytePtrFromString(from)
	if err != nil {
		return fmt.Errorf("renameat2 name: %w", err)
	}
	pt, err := syscall.BytePtrFromString(to)
	if err != nil {
		return fmt.Errorf("renameat2 name: %w", err)
	}
	//nolint:gosec // renameat2(2) within one directory, RENAME_NOREPLACE.
	_, _, e := syscall.Syscall6(sysRenameat2, uintptr(dirfd), uintptr(unsafe.Pointer(pf)), uintptr(dirfd), uintptr(unsafe.Pointer(pt)), renameNoReplace, 0)
	if e != 0 {
		return fmt.Errorf("renameat2: %w", e)
	}
	return nil
}

// dir is an open directory, owned by the controller.
type dir struct {
	fd   int
	path string
}

func (d dir) close() { _ = syscall.Close(d.fd) }

func (d dir) sync() error {
	if err := syscall.Fsync(d.fd); err != nil {
		return fmt.Errorf("fsync %s: %w", d.path, err)
	}
	return nil
}

// ErrNotOwned is a directory on the path that isn't a controller-owned
// directory (fail closed).
var ErrNotOwned = errors.New("not a directory owned by the controller")

// openChain opens root and then each component below it without following
// links. A missing component returns an error wrapping ENOENT.
func openChain(root string, uid int, components ...string) (dir, error) {
	fd, err := syscall.Open(root, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return dir{}, fmt.Errorf("opening %s: %w", root, err)
	}
	d := dir{fd: fd, path: root}
	if err := d.checkOwned(uid); err != nil {
		d.close()
		return dir{}, err
	}
	for _, c := range components {
		nfd, err := syscall.Openat(d.fd, c, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		d.close()
		if err != nil {
			return dir{}, fmt.Errorf("opening %s/%s: %w", d.path, c, err)
		}
		d = dir{fd: nfd, path: d.path + "/" + c}
		if err := d.checkOwned(uid); err != nil {
			d.close()
			return dir{}, err
		}
	}
	return d, nil
}

func (d dir) checkOwned(uid int) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(d.fd, &st); err != nil {
		return fmt.Errorf("fstat %s: %w", d.path, err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || int(st.Uid) != uid {
		return fmt.Errorf("%s: %w", d.path, ErrNotOwned)
	}
	return nil
}

// entry is an inspected directory entry (never followed).
type entry struct {
	Exists  bool
	Symlink bool
	Owner   int
	Ino     uint64
	Target  string // for symlinks
	Mode    uint32
}

func (d dir) inspect(name string) (entry, error) {
	var st syscall.Stat_t
	if err := fstatat(d.fd, name, &st); err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return entry{}, nil
		}
		return entry{}, fmt.Errorf("fstatat %s/%s: %w", d.path, name, err)
	}
	e := entry{Exists: true, Owner: int(st.Uid), Ino: st.Ino, Mode: st.Mode & syscall.S_IFMT}
	if e.Mode == syscall.S_IFLNK {
		e.Symlink = true
		t, err := readlinkat(d.fd, name)
		if err != nil {
			return entry{}, fmt.Errorf("readlinkat %s/%s: %w", d.path, name, err)
		}
		e.Target = t
	}
	return e, nil
}

func (d dir) names() ([]string, error) {
	fd, err := syscall.Openat(d.fd, ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", d.path, err)
	}
	f := os.NewFile(uintptr(fd), d.path)
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", d.path, err)
	}
	return names, nil
}

// isOwnLink: a symlink owned by uid whose target is exactly path.
func (e entry) isOwnLink(uid int, path string) bool {
	return e.Exists && e.Symlink && e.Owner == uid && e.Target == path
}

func unsafePointer(p *byte) unsafe.Pointer { return unsafe.Pointer(p) } //nolint:gosec // syscall argument
