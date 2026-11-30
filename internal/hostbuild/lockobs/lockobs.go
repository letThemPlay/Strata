//go:build linux && (amd64 || arm64)

// Package lockobs is the Linux implementation of hostbuild.LockSource
// (stage 5b-3, addendum §8.2–8.3): statx(2) of the store directory and the
// planned lock files, /proc/self/mountinfo and single-read /proc/locks
// observations. It interprets nothing; the rules are in
// internal/hostbuild (ObserveT4).
package lockobs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/letthemplay/Strata/internal/hostbuild"
)

// Linux constants not in the syscall package.
const (
	oPath         = 0x200000 // O_PATH
	atEmptyPath   = 0x1000   // AT_EMPTY_PATH
	atNoFollow    = 0x100    // AT_SYMLINK_NOFOLLOW
	statxRequest  = hostbuild.StatxType | hostbuild.StatxIno | hostbuild.StatxMntID
	procLocksPath = "/proc/locks"
)

// statxBuf is struct statx (linux/stat.h), 256 bytes.
type statxBuf struct {
	Mask           uint32
	Blksize        uint32
	Attributes     uint64
	Nlink          uint32
	UID            uint32
	GID            uint32
	Mode           uint16
	_              uint16
	Ino            uint64
	Size           uint64
	Blocks         uint64
	AttributesMask uint64
	Times          [4][16]byte
	RdevMajor      uint32
	RdevMinor      uint32
	DevMajor       uint32
	DevMinor       uint32
	MntID          uint64
	_              [104]byte
}

var (
	_ [256 - unsafe.Sizeof(statxBuf{})]struct{}
	_ [unsafe.Sizeof(statxBuf{}) - 256]struct{}
)

func statx(dirfd int, name string, flags int) (hostbuild.Statx, error) {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return hostbuild.Statx{}, fmt.Errorf("statx name: %w", err)
	}
	var b statxBuf
	//nolint:gosec // statx(2) with a NUL-terminated name and a 256-byte buffer.
	_, _, e := syscall.Syscall6(sysStatx, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(flags),
		uintptr(statxRequest), uintptr(unsafe.Pointer(&b)), 0)
	if e != 0 {
		return hostbuild.Statx{}, fmt.Errorf("statx: %w", e)
	}
	return hostbuild.Statx{
		Mask: b.Mask, Mode: uint32(b.Mode), Ino: b.Ino, MntID: b.MntID,
		Dev: hostbuild.Device{Major: b.DevMajor, Minor: b.DevMinor},
	}, nil
}

// Source is the real system.
type Source struct {
	// ProcLocks and Mountinfo override the /proc paths (tests only).
	ProcLocksPath string
	MountinfoPath string
}

var _ hostbuild.LockSource = Source{}

// StatCensus implements hostbuild.LockSource.
func (Source) StatCensus(storeDir string, names []string) (hostbuild.Statx, []hostbuild.LockStat, error) {
	for _, n := range names {
		if !hostbuild.ValidLockName(n) {
			return hostbuild.Statx{}, nil, fmt.Errorf("invalid lock name %q", n)
		}
	}
	fd, err := syscall.Open(storeDir, oPath|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return hostbuild.Statx{}, nil, fmt.Errorf("opening %s: %w", storeDir, err)
	}
	defer func() { _ = syscall.Close(fd) }()
	st, err := statx(fd, "", atEmptyPath)
	if err != nil {
		return hostbuild.Statx{}, nil, fmt.Errorf("statx %s: %w", storeDir, err)
	}
	out := make([]hostbuild.LockStat, len(names))
	for i, n := range names {
		s, err := statx(fd, n, atNoFollow)
		switch {
		case errors.Is(err, syscall.ENOENT):
			out[i] = hostbuild.LockStat{Missing: true}
		case err != nil:
			return hostbuild.Statx{}, nil, fmt.Errorf("statx %s/%s: %w", storeDir, n, err)
		default:
			out[i] = hostbuild.LockStat{Statx: s}
		}
	}
	return st, out, nil
}

// Mountinfo implements hostbuild.LockSource: the caller's own mount table.
func (s Source) Mountinfo() ([]byte, error) {
	p := s.MountinfoPath
	if p == "" {
		p = "/proc/self/mountinfo"
	}
	f, err := os.Open(p) //nolint:gosec // fixed /proc path (tests override)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", p, err)
	}
	return b, nil
}

// openProc opens the procfs instance at /proc without following a link;
// it returns the descriptor and its st_dev (the instance's identity).
func openProc() (int, uint64, error) {
	pfd, err := syscall.Open("/proc", oPath|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, 0, fmt.Errorf("opening /proc: %w", err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(pfd, &st); err != nil {
		_ = syscall.Close(pfd)
		return -1, 0, fmt.Errorf("fstat /proc: %w", err)
	}
	return pfd, st.Dev, nil
}

// ReadProcLocks implements hostbuild.LockSource: one read() of
// hostbuild.ProcLocksReadSize bytes, then a second read() that must return
// nothing (§8.3). It opens "locks" relative to the /proc instance it
// reports (ProcDev).
func (s Source) ReadProcLocks() (hostbuild.ProcLocksRead, error) {
	var fd int
	var dev uint64
	p := s.ProcLocksPath
	if p == "" {
		p = procLocksPath
		pfd, pdev, err := openProc()
		if err != nil {
			return hostbuild.ProcLocksRead{}, err
		}
		defer func() { _ = syscall.Close(pfd) }()
		fd, err = syscall.Openat(pfd, "locks", syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return hostbuild.ProcLocksRead{}, fmt.Errorf("opening %s: %w", p, err)
		}
		dev = pdev
	} else {
		var err error
		fd, err = syscall.Open(p, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			return hostbuild.ProcLocksRead{}, fmt.Errorf("opening %s: %w", p, err)
		}
	}
	defer func() { _ = syscall.Close(fd) }()
	buf := make([]byte, hostbuild.ProcLocksReadSize)
	n, err := readOnce(fd, buf)
	if err != nil {
		return hostbuild.ProcLocksRead{}, fmt.Errorf("reading %s: %w", p, err)
	}
	var probe [1]byte
	m, err := readOnce(fd, probe[:])
	if err != nil {
		return hostbuild.ProcLocksRead{}, fmt.Errorf("reading %s: %w", p, err)
	}
	return hostbuild.ProcLocksRead{Data: buf[:n], More: m > 0, ProcDev: dev}, nil
}

// readOnce is a single read(2), retried only on EINTR (no data was read).
func readOnce(fd int, b []byte) (int, error) {
	for {
		n, err := syscall.Read(fd, b)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("read: %w", err)
		}
		return n, nil
	}
}

// PageSize implements hostbuild.LockSource.
func (Source) PageSize() int { return os.Getpagesize() }

// Environment implements hostbuild.LockSource: uname(2), /sys/kernel/notes,
// and from one /proc instance (opened like ReadProcLocks): its statfs type
// and st_dev, readlinkat "self", fstatfs/fstat of "self/ns/pid", and
// "self/status". It reads nothing of any other process.
func (Source) Environment() (hostbuild.Environment, error) {
	var env hostbuild.Environment
	var u syscall.Utsname
	if err := syscall.Uname(&u); err != nil {
		return env, fmt.Errorf("uname: %w", err)
	}
	env.UnameRelease, env.UnameMachine = utsString(u.Release[:]), utsString(u.Machine[:])
	notes, err := readLimited("/sys/kernel/notes", 64<<10)
	if err != nil {
		return env, err
	}
	env.KernelNotes = notes
	env.Getpid = os.Getpid()

	pfd, pdev, err := openProc()
	if err != nil {
		return env, err
	}
	defer func() { _ = syscall.Close(pfd) }()
	var sfs syscall.Statfs_t
	if err := syscall.Fstatfs(pfd, &sfs); err != nil {
		return env, fmt.Errorf("fstatfs /proc: %w", err)
	}
	env.ProcMagic, env.ProcDev = sfs.Type, pdev
	if env.ProcSelf, err = readlinkat(pfd, "self"); err != nil {
		return env, err
	}
	nfd, err := syscall.Openat(pfd, "self/ns/pid", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return env, fmt.Errorf("opening /proc/self/ns/pid: %w", err)
	}
	defer func() { _ = syscall.Close(nfd) }()
	var nst syscall.Stat_t
	if err := syscall.Fstat(nfd, &nst); err != nil {
		return env, fmt.Errorf("fstat /proc/self/ns/pid: %w", err)
	}
	if err := syscall.Fstatfs(nfd, &sfs); err != nil {
		return env, fmt.Errorf("fstatfs /proc/self/ns/pid: %w", err)
	}
	env.PIDNSIno, env.PIDNSMagic = nst.Ino, sfs.Type
	sfd, err := syscall.Openat(pfd, "self/status", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return env, fmt.Errorf("opening /proc/self/status: %w", err)
	}
	f := os.NewFile(uintptr(sfd), "/proc/self/status")
	defer func() { _ = f.Close() }()
	if env.Status, err = io.ReadAll(io.LimitReader(f, 64<<10)); err != nil {
		return env, fmt.Errorf("reading /proc/self/status: %w", err)
	}
	return env, nil
}

func utsString(b []int8) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c == 0 {
			break
		}
		out = append(out, byte(c)) //nolint:gosec // uname bytes, reinterpreted
	}
	return string(out)
}

func readlinkat(dirfd int, name string) (string, error) {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return "", fmt.Errorf("readlinkat name: %w", err)
	}
	buf := make([]byte, 256)
	//nolint:gosec // readlinkat(2) with a NUL-terminated name and a bounded buffer.
	n, _, e := syscall.Syscall6(syscall.SYS_READLINKAT, uintptr(dirfd), uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if e != 0 {
		return "", fmt.Errorf("readlinkat %s: %w", name, e)
	}
	if int(n) >= len(buf) {
		return "", fmt.Errorf("readlinkat %s: target too long", name)
	}
	return string(buf[:n]), nil
}

func readLimited(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p) //nolint:gosec // fixed kernel or declared paths
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", p, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", p, limit)
	}
	return b, nil
}

// DefaultHostKernelPath is where the NixOS module declares the host's kernel.
const DefaultHostKernelPath = "/etc/strata/kernel-identity.json"

// ReadHostKernel reads the host's declared kernel identity (N35). The file
// must resolve into the Nix store (immutable, root-owned content written by
// the NixOS module), be a regular root-owned file not writable by group or
// others, and decode strictly. Anything else is an error: the caller then
// has no host identity and T4 isn't established.
func ReadHostKernel(path string) (*hostbuild.HostKernel, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", path, err)
	}
	if !strings.HasPrefix(real, "/nix/store/") {
		return nil, fmt.Errorf("%s resolves to %s, outside the Nix store", path, real)
	}
	fd, err := syscall.Open(real, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", real, err)
	}
	f := os.NewFile(uintptr(fd), real)
	defer func() { _ = f.Close() }()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("fstat %s: %w", real, err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Uid != 0 || st.Mode&0o022 != 0 {
		return nil, fmt.Errorf("%s is not a regular root-owned file without group or other write access", real)
	}
	b, err := io.ReadAll(io.LimitReader(f, hostbuild.MaxHostKernelBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", real, err)
	}
	h, err := hostbuild.DecodeHostKernel(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", real, err)
	}
	return &h, nil
}
