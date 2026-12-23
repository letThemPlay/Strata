package hostbuild

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Prerequisites of the T4 observation (N35 kernel support guard, N36 PID
// namespace visibility; addendum §8.5). Both are checked before every
// observation attempt and again after it; if either isn't established, T4
// isn't established. They never make T4 more likely to be established.

// KernelIdentity is one kernel whose /proc/locks format and semantics were
// verified (source inspection of exactly this build plus VM runs).
type KernelIdentity struct {
	Release string // uname(2) release
	Machine string // uname(2) machine
	// BuildID is the GNU build-id of the kernel image (lower-case hex), as
	// the running kernel reports it in /sys/kernel/notes.
	BuildID string
	// Package is the kernel's Nix store path, as the host declares it.
	Package string
}

// VerifiedKernels is the explicit, conservative support list (N35). A
// release string alone is never sufficient: a custom or downstream kernel
// can report the same release with different /proc/locks behavior, so the
// image's build-id and the declared package are pinned too. Entries are
// added only after the procedure in the implementation notes (source diff
// and VM runs). arm64 has no entry: it was not verified at runtime.
func VerifiedKernels() []KernelIdentity {
	return []KernelIdentity{{
		// nixpkgs 2786a2a7 linuxPackages.kernel; source inspected
		// (linux-6.18.64.tar.xz) and exercised by the K1, K2, K7 spikes
		// and nixos-lock-observation.
		Release: "6.18.64",
		Machine: "x86_64",
		BuildID: "4c9e95a93b62e51e32666b026a5b77da8a4b63ed",
		Package: "/nix/store/qpbd6dabgk9zhg2i8f47shfkl89i5ag4-linux-6.18.64",
	}}
}

// HostKernelSchema is the schema of the host's declared kernel identity.
const HostKernelSchema = "strata-kernel-identity/1"

// MaxHostKernelBytes bounds the declaration.
const MaxHostKernelBytes = 4 << 10

// HostKernel is the root-owned declaration of the host's configured kernel
// (written by the NixOS module into the store, /etc/strata/kernel-identity.json).
type HostKernel struct {
	Schema  string `json:"schema"`
	Release string `json:"release"`
	Machine string `json:"machine"`
	Package string `json:"package"`
}

var (
	releasePattern = regexp.MustCompile(`^[0-9A-Za-z._+-]{1,64}$`)
	machinePattern = regexp.MustCompile(`^[0-9a-z_]{1,32}$`)
)

// DecodeHostKernel strictly decodes a host kernel declaration.
func DecodeHostKernel(data []byte) (HostKernel, error) {
	if len(data) > MaxHostKernelBytes {
		return HostKernel{}, fmt.Errorf("kernel identity is %d bytes, more than %d", len(data), MaxHostKernelBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var h HostKernel
	if err := dec.Decode(&h); err != nil {
		return HostKernel{}, fmt.Errorf("decoding kernel identity: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return HostKernel{}, errors.New("decoding kernel identity: trailing data")
	}
	switch {
	case h.Schema != HostKernelSchema:
		return HostKernel{}, fmt.Errorf("kernel identity schema %q, want %q", h.Schema, HostKernelSchema)
	case !releasePattern.MatchString(h.Release):
		return HostKernel{}, errors.New("kernel identity: malformed release")
	case !machinePattern.MatchString(h.Machine):
		return HostKernel{}, errors.New("kernel identity: malformed machine")
	case !ValidStorePath(h.Package):
		return HostKernel{}, errors.New("kernel identity: package is not a store path")
	}
	return h, nil
}

// T4Config is what the caller supplies to ObserveT4.
type T4Config struct {
	// Kernels is the support list; production uses VerifiedKernels().
	Kernels []KernelIdentity
	// Host is the host's declared kernel; nil if it couldn't be read.
	Host *HostKernel
}

// Environment is the raw observer-side evidence for the prerequisites, as
// read by a LockSource. It is interpreted only here.
type Environment struct {
	UnameRelease string
	UnameMachine string
	// KernelNotes is /sys/kernel/notes (ELF notes of the running kernel).
	KernelNotes []byte

	// ProcMagic and ProcDev are statfs f_type and st_dev of the procfs
	// instance the observation uses for /proc/locks and /proc/self.
	ProcMagic int64
	ProcDev   uint64
	// ProcSelf is readlinkat(<that procfs>, "self").
	ProcSelf string
	// Getpid is getpid(2) of the observer.
	Getpid int
	// PIDNSMagic and PIDNSIno are fstatfs f_type and st_ino of
	// <that procfs>/self/ns/pid (the observer's active PID namespace).
	PIDNSMagic int64
	PIDNSIno   uint64
	// Status is <that procfs>/self/status.
	Status []byte
}

// Kernel ABI constants (include/uapi/linux/magic.h, nsfs.h; Linux 6.18.64).
const (
	ProcSuperMagic = 0x9fa0
	NSFSMagic      = 0x6e736673
	// PIDNSInitIno is PID_NS_INIT_INO, the fixed inode number of the
	// initial PID namespace (uapi nsfs.h). Dynamically allocated namespace
	// inodes start at 0xF0000000 (fs/proc/generic.c), so no other PID
	// namespace can have it.
	PIDNSInitIno = 0xEFFFFFFC
)

const ntGNUBuildID = 3

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func align4(n uint32) uint32 { return (n + 3) &^ 3 }

// ParseBuildID returns the GNU build-id from ELF notes (little-endian, as on
// x86_64), strictly: every note must be complete and there must be exactly
// one "GNU" NT_GNU_BUILD_ID note, of 20 bytes (SHA-1).
func ParseBuildID(notes []byte) (string, error) {
	var ids []string
	b := notes
	for len(b) > 0 {
		if len(b) < 12 {
			return "", errors.New("kernel notes: truncated header")
		}
		namesz, descsz, typ := le32(b), le32(b[4:]), le32(b[8:])
		if namesz > 256 || descsz > 4096 {
			return "", errors.New("kernel notes: implausible note size")
		}
		n, d := align4(namesz), align4(descsz)
		if uint64(len(b)) < 12+uint64(n)+uint64(d) {
			return "", errors.New("kernel notes: truncated note")
		}
		name := b[12 : 12+namesz]
		desc := b[12+n : 12+n+descsz]
		if typ == ntGNUBuildID && string(name) == "GNU\x00" {
			if descsz != 20 {
				return "", fmt.Errorf("kernel notes: build-id of %d bytes", descsz)
			}
			ids = append(ids, fmt.Sprintf("%x", desc))
		}
		b = b[12+n+d:]
	}
	switch len(ids) {
	case 0:
		return "", errors.New("kernel notes: no GNU build-id")
	case 1:
		return ids[0], nil
	default:
		return "", errors.New("kernel notes: several GNU build-ids")
	}
}

// checkKernel is N35: the running kernel (uname and its own build-id) must
// equal both the host's declaration and one entry of the support list.
func checkKernel(cfg T4Config, env Environment) (string, error) {
	if cfg.Host == nil {
		return "", errors.New("host kernel identity unavailable")
	}
	if env.UnameRelease == "" || env.UnameMachine == "" {
		return "", errors.New("running kernel identity unavailable (uname)")
	}
	id, err := ParseBuildID(env.KernelNotes)
	if err != nil {
		return "", fmt.Errorf("running kernel identity: %w", err)
	}
	h := *cfg.Host
	if env.UnameRelease != h.Release || env.UnameMachine != h.Machine {
		return "", fmt.Errorf("running kernel %s/%s differs from the host's declared %s/%s",
			env.UnameRelease, env.UnameMachine, h.Release, h.Machine)
	}
	for _, k := range cfg.Kernels {
		if k.Package != h.Package {
			continue
		}
		if k.Release != h.Release || k.Machine != h.Machine {
			return "", errors.New("declared kernel package disagrees with its verified release or machine")
		}
		if k.BuildID != id {
			return "", fmt.Errorf("running kernel build-id %s is not the verified build of %s", id, h.Package)
		}
		return id, nil
	}
	return "", fmt.Errorf("kernel %s (%s, %s) is not in the verified support list", h.Release, h.Machine, h.Package)
}

// nsEvidence is the part of the environment that must not change during an
// observation.
type nsEvidence struct {
	procDev  uint64
	pidNSIno uint64
	pid      int
	buildID  string
}

// checkPIDNamespace is N36. /proc/locks omits every lock whose owner PID
// translates to 0 in the PID namespace of the procfs instance read
// (fs/locks.c locks_show). In the initial PID namespace no positive owner
// PID translates to 0 (locks_translate_pid returns it unchanged), whatever
// namespace the owner (nix-daemon, its workers, builders) is in. So the
// requirement is: the procfs instance used for /proc/locks belongs to the
// initial PID namespace. Proof used here:
//
//  1. <procfs>/self/ns/pid is on nsfs and has inode PID_NS_INIT_INO: the
//     observer's active PID namespace is the initial one (the identity is a
//     kernel ABI constant no other namespace can have).
//  2. <procfs>/self resolves (to getpid()): the observer is visible in the
//     procfs instance's namespace. An initial-namespace task is visible only
//     in the initial namespace (pid_nr_ns), so the procfs instance belongs
//     to it.
//
// NSpid having one value is checked as a supplementary consistency check
// only: it shows the observer's level equals the procfs level, not that the
// level is the initial one.
func checkPIDNamespace(env Environment) error {
	switch {
	case env.ProcMagic != ProcSuperMagic:
		return fmt.Errorf("/proc is not procfs (magic %#x)", env.ProcMagic)
	case env.ProcDev == 0:
		return errors.New("procfs identity unavailable")
	case env.PIDNSMagic != NSFSMagic:
		return fmt.Errorf("PID namespace file is not on nsfs (magic %#x)", env.PIDNSMagic)
	case env.PIDNSIno == 0:
		return errors.New("PID namespace identity unavailable")
	case env.PIDNSIno != PIDNSInitIno:
		return fmt.Errorf("observer is not in the initial PID namespace (pid:[%d]); /proc/locks may hide held locks", env.PIDNSIno)
	case env.Getpid <= 0:
		return errors.New("observer PID unavailable")
	}
	self, err := strconv.Atoi(env.ProcSelf)
	if err != nil || env.ProcSelf != strconv.Itoa(self) {
		return fmt.Errorf("/proc/self is %q, not a PID: the procfs instance is not the observer's namespace", env.ProcSelf)
	}
	if self != env.Getpid {
		return fmt.Errorf("/proc/self is %d, getpid() is %d", self, env.Getpid)
	}
	nspid, err := parseNSpid(env.Status)
	if err != nil {
		return err
	}
	if len(nspid) != 1 || nspid[0] != env.Getpid {
		return fmt.Errorf("NSpid %v is not exactly [%d]", nspid, env.Getpid)
	}
	return nil
}

func parseNSpid(status []byte) ([]int, error) {
	var found []string
	for _, line := range strings.Split(string(status), "\n") {
		if v, ok := strings.CutPrefix(line, "NSpid:"); ok {
			found = append(found, v)
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("/proc/self/status has %d NSpid lines", len(found))
	}
	f := strings.Fields(found[0])
	if len(f) == 0 {
		return nil, errors.New("NSpid is empty")
	}
	out := make([]int, len(f))
	for i, v := range f {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 || v != strconv.Itoa(n) {
			return nil, fmt.Errorf("NSpid value %q is malformed", v)
		}
		out[i] = n
	}
	return out, nil
}

// checkPrerequisites runs N35 and N36 on one environment reading.
func checkPrerequisites(cfg T4Config, env Environment) (nsEvidence, error) {
	id, err := checkKernel(cfg, env)
	if err != nil {
		return nsEvidence{}, fail("kernel support (N35): %v", err)
	}
	if err := checkPIDNamespace(env); err != nil {
		return nsEvidence{}, fail("PID namespace visibility (N36): %v", err)
	}
	return nsEvidence{procDev: env.ProcDev, pidNSIno: env.PIDNSIno, pid: env.Getpid, buildID: id}, nil
}
