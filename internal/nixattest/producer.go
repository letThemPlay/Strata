package nixattest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"
)

// UnitProps are the nix-daemon.service properties systemd reports.
type UnitProps struct {
	InvocationID            string
	MainPID                 int
	ExecMainPID             int
	ExecMainStartMonoUS     uint64
	ExecMainStartRealtimeUS uint64
	// ExecStartPath and ExecStartArgv are the single ExecStart= command's
	// path and argv (as given in the unit, argv[0] included).
	ExecStartPath string
	ExecStartArgv string
	// EnvPATH is PATH from the unit's Environment=.
	EnvPATH      string
	ControlGroup string
}

// System is the host as the producer (root) sees it.
type System interface {
	FS
	UnitProperties() (UnitProps, error)
	ProcFile(pid int, name string) ([]byte, error)
	ProcExe(pid int) (string, error)
	// RealPath resolves every symbolic link in p.
	RealPath(p string) (string, error)
	BootID() (string, error)
	BootMinusMonoUS() (int64, error)
	RootHome() (string, error)
	// NixConfigShow runs `<nixBin> config show --json` with exactly env,
	// in /, and returns its standard output.
	NixConfigShow(nixBin string, env []string) ([]byte, error)
	Sleep(d time.Duration)
}

// ProducerConfig is what the unit hands the producer.
type ProducerConfig struct {
	// NixPackage is the expected Nix package (the module's nix.package).
	NixPackage string
	// InvocationID and MainPID are $INVOCATION_ID and $MAINPID.
	InvocationID string
	MainPID      int
}

// DaemonArgv returns the only accepted daemon command line ([D] K3).
func DaemonArgv() []string { return []string{"nix-daemon", "--daemon"} }

const exePollFor, exePollStep = 2 * time.Second, 50 * time.Millisecond

// VerifyCurrent is the producer's final check before publication: the
// unit is still the attested invocation (IdentityMatches).
func VerifyCurrent(unit func() (UnitProps, error)) func(*Document) error {
	return func(d *Document) error {
		p, err := unit()
		if err != nil {
			return fmt.Errorf("unit properties: %w", err)
		}
		return IdentityMatches(d, p)
	}
}

// Produce derives the attestation (§10.2 steps 2–7). Any failure returns
// an error wrapping ErrIncomplete and nothing must be published. Messages
// name variables, settings and paths, never values.
func Produce(sys System, cfg ProducerConfig) (*Document, error) {
	pkg := strings.TrimSuffix(cfg.NixPackage, "/")
	if !strings.HasPrefix(pkg, storePrefix) || strings.Contains(pkg[len(storePrefix):], "/") {
		return nil, incomplete("Nix package %q is not a store path", cfg.NixPackage)
	}
	if cfg.InvocationID == "" || cfg.MainPID <= 0 {
		return nil, incomplete("INVOCATION_ID or MAINPID not provided")
	}

	// Step 2: startup context.
	nixBin, daemonPkg, err := DaemonBinary(sys.RealPath, pkg)
	if err != nil {
		return nil, incomplete("%v", err)
	}
	props, err := sys.UnitProperties()
	if err != nil {
		return nil, incomplete("unit properties: %v", err)
	}
	if err := checkUnitIdentity(props, cfg, daemonPkg); err != nil {
		return nil, err
	}
	pid := cfg.MainPID
	exe := ""
	for waited := time.Duration(0); ; waited += exePollStep {
		exe, err = sys.ProcExe(pid)
		if err == nil && exe == nixBin {
			break
		}
		if waited >= exePollFor {
			return nil, incomplete("daemon executable is not %s", nixBin)
		}
		sys.Sleep(exePollStep)
	}
	cmdline, err := sys.ProcFile(pid, "cmdline")
	if err != nil {
		return nil, incomplete("daemon cmdline: %v", err)
	}
	argv := strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
	if !reflect.DeepEqual(argv, DaemonArgv()) {
		return nil, incomplete("daemon command line is not exactly %q", strings.Join(DaemonArgv(), " "))
	}
	environ, err := sys.ProcFile(pid, "environ")
	if err != nil {
		return nil, incomplete("daemon environment: %v", err)
	}
	stat, err := sys.ProcFile(pid, "stat")
	if err != nil {
		return nil, incomplete("daemon stat: %v", err)
	}
	ticks, err := ParseStat(stat)
	if err != nil {
		return nil, incomplete("daemon stat: %v", err)
	}
	bootID, err := sys.BootID()
	if err != nil || bootID == "" {
		return nil, incomplete("boot ID: %v", err)
	}
	offset, err := sys.BootMinusMonoUS()
	if err != nil {
		return nil, incomplete("clocks: %v", err)
	}
	if !StartMatches(ticks, props.ExecMainStartMonoUS, offset) {
		return nil, incomplete("daemon process start doesn't match systemd's ExecMainStartTimestampMonotonic")
	}
	if unitBin, err := sys.RealPath(props.ExecStartPath); err != nil || unitBin != nixBin {
		return nil, incomplete("the unit's nix-daemon doesn't resolve to %s", nixBin)
	}

	// Step 3: environment (names only are kept).
	entries, env, err := ParseEnviron(environ)
	if err != nil {
		return nil, err
	}
	names, err := CheckEnv(env, props.EnvPATH)
	if err != nil {
		return nil, err
	}

	// Steps 4–5: sources, unchanged since start.
	home, err := sys.RootHome()
	if err != nil {
		return nil, incomplete("root's home directory: %v", err)
	}
	sources, err := CollectSources(sys, home)
	if err != nil {
		return nil, err
	}
	if err := CheckUnchanged(sources, props.ExecMainStartRealtimeUS); err != nil {
		return nil, err
	}

	// Step 6: derived values from the daemon's own binary and environment.
	childEnv := make([]string, 0, len(entries))
	for _, e := range entries {
		if !strings.HasPrefix(e, "NOTIFY_SOCKET=") {
			childEnv = append(childEnv, e)
		}
	}
	out, err := sys.NixConfigShow(nixBin, childEnv)
	if err != nil {
		return nil, incomplete("nix config show: %v", err)
	}
	settings, err := DeriveSettings(out, daemonPkg)
	if err != nil {
		return nil, err
	}

	// Step 7: re-check sources and the unit's identity.
	again, err := CollectSources(sys, home)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(sources, again) {
		return nil, incomplete("configuration sources changed during the observation")
	}
	props2, err := sys.UnitProperties()
	if err != nil || !reflect.DeepEqual(props, props2) {
		return nil, incomplete("nix-daemon.service changed during the observation")
	}
	if exe2, err := sys.ProcExe(pid); err != nil || exe2 != nixBin {
		return nil, incomplete("daemon process changed during the observation")
	}
	if stat2, err := sys.ProcFile(pid, "stat"); err != nil {
		return nil, incomplete("daemon process changed during the observation")
	} else if t2, err := ParseStat(stat2); err != nil || t2 != ticks {
		return nil, incomplete("daemon process changed during the observation (start time)")
	}
	if b2, err := sys.BootID(); err != nil || b2 != bootID {
		return nil, incomplete("boot ID changed during the observation")
	}

	return &Document{
		Schema:                   Schema,
		InvocationID:             props.InvocationID,
		MainPID:                  pid,
		ExecMainPID:              props.ExecMainPID,
		StartTicks:               ticks,
		BootMinusMonoUS:          offset,
		BootID:                   bootID,
		ExecMainStartMonotonicUS: props.ExecMainStartMonoUS,
		ExecMainStartRealtimeUS:  props.ExecMainStartRealtimeUS,
		Argv:                     argv,
		NixPackage:               pkg,
		DaemonNix:                nixBin,
		EnvNames:                 names,
		Sources:                  sources,
		Settings:                 settings,
		Complete:                 true,
	}, nil
}

// DaemonBinary resolves the daemon's binary from the configured package:
// realpath(pkg/bin/nix), which must be `/nix/store/<name>/bin/nix`. It
// returns the binary and its package. The store is immutable, so this is
// a fixed function of the configuration.
func DaemonBinary(realPath func(string) (string, error), pkg string) (string, string, error) {
	bin, err := realPath(pkg + "/bin/nix")
	if err != nil {
		return "", "", fmt.Errorf("resolving %s/bin/nix: %w", pkg, err)
	}
	daemonPkg, ok := strings.CutSuffix(bin, "/bin/nix")
	if !ok || !strings.HasPrefix(daemonPkg, storePrefix) || strings.Contains(daemonPkg[len(storePrefix):], "/") || len(daemonPkg) == len(storePrefix) {
		return "", "", fmt.Errorf("%s/bin/nix resolves outside a store package", pkg)
	}
	return bin, daemonPkg, nil
}

func checkUnitIdentity(p UnitProps, cfg ProducerConfig, pkg string) error {
	switch {
	case p.InvocationID == "" || p.InvocationID != cfg.InvocationID:
		return incomplete("INVOCATION_ID differs from the unit's InvocationID")
	case p.MainPID != cfg.MainPID || p.ExecMainPID != cfg.MainPID:
		return incomplete("MAINPID differs from the unit's MainPID or ExecMainPID")
	case p.ExecMainStartMonoUS == 0 || p.ExecMainStartRealtimeUS == 0:
		return incomplete("the unit has no ExecMainStartTimestamp")
	case p.ExecStartPath != pkg+"/bin/nix-daemon":
		return incomplete("the unit's ExecStart is not %s/bin/nix-daemon", pkg)
	case p.ExecStartArgv != strings.Join(DaemonArgv(), " "):
		return incomplete("the unit's ExecStart arguments are not exactly %q", strings.Join(DaemonArgv(), " "))
	}
	return nil
}

// Publisher writes and removes the attestation (§10.2 steps 1 and 8).
type Publisher struct {
	Dir string
	// UID and GID own the published file (root and strata-controller).
	UID, GID int
}

const tmpPrefix = ".config.json.tmp-"

// checkDir requires the directory to be a real directory owned
// UID:GID with mode 0750.
func (p Publisher) checkDir() error {
	var st syscall.Stat_t
	if err := syscall.Lstat(p.Dir, &st); err != nil {
		return fmt.Errorf("attestation directory: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR || int(st.Uid) != p.UID || int(st.Gid) != p.GID || st.Mode&0o7777 != 0o750 {
		return fmt.Errorf("attestation directory %s is not a %d:%d 0750 directory", p.Dir, p.UID, p.GID)
	}
	return nil
}

// Invalidate removes the attestation and any temporary file (step 1;
// ExecStopPost). Removing an absent file is success.
func (p Publisher) Invalidate() error {
	var errs []error
	if err := os.Remove(filepath.Join(p.Dir, FileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	tmps, err := filepath.Glob(filepath.Join(p.Dir, tmpPrefix+"*"))
	if err != nil {
		errs = append(errs, err)
	}
	for _, t := range tmps {
		if err := os.Remove(t); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("invalidating the attestation: %w", err)
	}
	return nil
}

// Publish writes doc atomically: a 0600 temporary file, fsync, fchown
// UID:GID, fchmod 0640, then verify (immediately before the rename: the
// daemon is still the attested invocation), rename, directory fsync
// (step 8). A failure removes the temporary file and leaves nothing
// published.
func (p Publisher) Publish(doc *Document, verify func(*Document) error) (err error) {
	if err := p.checkDir(); err != nil {
		return err
	}
	if doc == nil || !doc.Complete || doc.InvocationID == "" || strings.ContainsAny(doc.InvocationID, "/\x00") {
		return errors.New("refusing to publish an incomplete attestation")
	}
	data, err := Encode(doc)
	if err != nil {
		return err
	}
	if len(data) > MaxBytes {
		return fmt.Errorf("attestation is %d bytes, more than %d", len(data), MaxBytes)
	}
	tmp := filepath.Join(p.Dir, tmpPrefix+doc.InvocationID)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // Fixed directory, validated name.
	if err != nil {
		return fmt.Errorf("creating the temporary attestation: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return fmt.Errorf("writing the attestation: %w", err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("syncing the attestation: %w", err)
	}
	if err = f.Chown(p.UID, p.GID); err != nil {
		return fmt.Errorf("chown attestation: %w", err)
	}
	if err = f.Chmod(0o640); err != nil {
		return fmt.Errorf("chmod attestation: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("closing the attestation: %w", err)
	}
	if verify == nil {
		return errors.New("refusing to publish without a final identity check")
	}
	if err = verify(doc); err != nil {
		return fmt.Errorf("the daemon changed before publication: %w", err)
	}
	if err = os.Rename(tmp, filepath.Join(p.Dir, FileName)); err != nil {
		return fmt.Errorf("publishing the attestation: %w", err)
	}
	d, err := os.Open(p.Dir)
	if err != nil {
		return fmt.Errorf("opening the attestation directory: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err = d.Sync(); err != nil {
		return fmt.Errorf("syncing the attestation directory: %w", err)
	}
	return nil
}
