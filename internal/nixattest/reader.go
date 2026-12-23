package nixattest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"syscall"
)

// ErrRefused wraps every reader refusal. Before BUILDING the controller
// maps it to `refused-configuration`; after BUILDING it is missing
// evidence (§10.5).
var ErrRefused = errors.New("daemon attestation refused")

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, a...))
}

// ReaderSystem is the host as the controller sees it, from its sandbox
// (ProtectProc=invisible). It deliberately has no access to the daemon's
// /proc entry (N19): the daemon's identity is checked through systemd.
type ReaderSystem interface {
	UnitProperties() (UnitProps, error)
	RealPath(p string) (string, error)
	BootID() (string, error)
	// CgroupProcs lists the PIDs in the cgroup's own cgroup.procs.
	CgroupProcs(cgroup string) ([]int, error)
	// CgroupChildExists reports whether the cgroup has a child named name.
	CgroupChildExists(cgroup, name string) (bool, error)
	// StoreInfo returns the output of the controller's own
	// `nix store info --json` against the daemon (the trust handshake).
	StoreInfo() ([]byte, error)
}

// ReaderConfig configures the reader.
type ReaderConfig struct {
	// Path is the attestation file.
	Path string
	// UID and GID own the file: root (0) and strata-controller. UID is a
	// field only so that unprivileged unit tests can run; the command
	// always passes 0.
	UID, GID int
	// NixPackage is the expected Nix package.
	NixPackage string
	// Controller is the controller's user and group names.
	Controller Identity
}

// Read reads and verifies the attestation. The document is untrusted until
// every check has passed; any failure refuses. The reader never runs
// `nix config show` and never falls back to anything else: a missing,
// stale, malformed, incomplete or mismatched attestation is refused.
func Read(sys ReaderSystem, cfg ReaderConfig) (*Document, error) {
	data, err := readFile(cfg.Path, cfg.UID, cfg.GID)
	if err != nil {
		return nil, err
	}
	doc, err := Decode(data)
	if err != nil {
		return nil, refuse("%v", err)
	}
	if !doc.Complete {
		return nil, refuse("attestation is not complete")
	}

	// The running unit.
	props, err := sys.UnitProperties()
	if err != nil {
		return nil, refuse("unit properties: %v", err)
	}
	if err := IdentityMatches(doc, props); err != nil {
		return nil, refuse("%v", err)
	}
	if bootID, err := sys.BootID(); err != nil || bootID == "" || bootID != doc.BootID {
		return nil, refuse("boot ID differs from the attested one")
	}
	switch {
	case doc.NixPackage != cfg.NixPackage:
		return nil, refuse("Nix package differs from the expected one")
	case !reflect.DeepEqual(doc.Argv, DaemonArgv()) || props.ExecStartArgv != "nix-daemon --daemon":
		return nil, refuse("daemon command line is not exactly nix-daemon --daemon")
	}

	nixBin, daemonPkg, err := DaemonBinary(sys.RealPath, cfg.NixPackage)
	if err != nil {
		return nil, refuse("%v", err)
	}
	if doc.DaemonNix != nixBin || props.ExecStartPath != daemonPkg+"/bin/nix-daemon" {
		return nil, refuse("the daemon binary differs from the expected one")
	}
	if unitBin, err := sys.RealPath(props.ExecStartPath); err != nil || unitBin != nixBin {
		return nil, refuse("the unit's nix-daemon doesn't resolve to the daemon binary")
	}

	// Environment names and sources, as recorded by the producer.
	if err := checkEnvNames(doc.EnvNames); err != nil {
		return nil, err
	}
	if len(doc.Sources) == 0 || doc.Sources[0].Path != NixConfFile || doc.Sources[0].Role != RoleNixConf {
		return nil, refuse("source metadata missing")
	}
	if err := CheckUnchanged(doc.Sources, doc.ExecMainStartRealtimeUS); err != nil {
		return nil, refuse("%v", err)
	}

	// Required values.
	if v := CheckSettings(doc.Settings, cfg.Controller); len(v) > 0 {
		return nil, refuse("%s", v[0])
	}

	// use-cgroups corroboration: the daemon is in the service cgroup's own
	// cgroup.procs and there is no nix-daemon child cgroup.
	procs, err := sys.CgroupProcs(props.ControlGroup)
	if err != nil {
		return nil, refuse("daemon cgroup: %v", err)
	}
	if !slices.Contains(procs, doc.MainPID) {
		return nil, refuse("daemon is not in its service cgroup (use-cgroups?)")
	}
	child, err := sys.CgroupChildExists(props.ControlGroup, "nix-daemon")
	if err != nil {
		return nil, refuse("daemon cgroup: %v", err)
	}
	if child {
		return nil, refuse("a nix-daemon child cgroup exists (use-cgroups, or a stale cgroup)")
	}

	// Trust: the daemon tells the controller it is not trusted.
	info, err := sys.StoreInfo()
	if err != nil {
		return nil, refuse("nix store info: %v", err)
	}
	if err := CheckUntrusted(info); err != nil {
		return nil, err
	}
	return doc, nil
}

// readFile opens the attestation without following a symbolic link and
// requires a regular file root:GID 0640 of at most MaxBytes.
func readFile(p string, uid, gid int) ([]byte, error) {
	fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return nil, refuse("no attestation")
		}
		return nil, refuse("opening the attestation: %v", err)
	}
	f := os.NewFile(uintptr(fd), p)
	defer func() { _ = f.Close() }()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, refuse("stat attestation: %v", err)
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG:
		return nil, refuse("attestation is not a regular file")
	case int(st.Uid) != uid || int(st.Gid) != gid:
		return nil, refuse("attestation is not owned by %d:%d", uid, gid)
	case st.Mode&0o7777 != 0o640:
		return nil, refuse("attestation mode is %04o, want 0640", st.Mode&0o7777)
	case st.Size > MaxBytes:
		return nil, refuse("attestation is larger than %d bytes", MaxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, refuse("reading the attestation: %v", err)
	}
	if len(data) > MaxBytes {
		return nil, refuse("attestation is larger than %d bytes", MaxBytes)
	}
	return data, nil
}

func checkEnvNames(names []string) error {
	allowed := map[string]bool{}
	for _, n := range AllowedEnv() {
		allowed[n] = true
	}
	for _, n := range names {
		if !allowed[n] {
			return refuse("daemon environment variable %s is not allowlisted", n)
		}
	}
	if !slices.Contains(names, "PATH") {
		return refuse("daemon environment has no PATH")
	}
	return nil
}

// CheckUntrusted parses `nix store info --json` and requires the daemon to
// report the client as not trusted ([C] store-info.cc:31-41: keys url,
// version, trusted; trusted is omitted when unknown, which refuses).
func CheckUntrusted(out []byte) error {
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	var info struct {
		URL     *string `json:"url"`
		Version *string `json:"version"`
		Trusted *bool   `json:"trusted"`
	}
	if err := dec.Decode(&info); err != nil {
		return refuse("nix store info output: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return refuse("nix store info output: trailing data")
	}
	switch {
	case info.URL == nil || *info.URL != "daemon":
		return refuse("nix store info is not for the daemon store")
	case info.Trusted == nil:
		return refuse("the daemon did not report the controller's trust status")
	case *info.Trusted:
		return refuse("the daemon trusts the controller")
	}
	return nil
}
