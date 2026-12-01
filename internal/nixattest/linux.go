package nixattest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/letthemplay/Strata/internal/nixexec"
)

// Host is the real system: systemctl for unit properties, /proc, /sys/fs/cgroup.
type Host struct {
	// Systemctl is the systemctl binary.
	Systemctl string
	// Nix is the nix binary the reader uses for `nix store info`.
	Nix string
}

const cmdTimeout = 30 * time.Second

func run(bin string, args, env []string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // Fixed binaries and arguments.
	cmd.Env = env
	cmd.Dir = "/"
	var out limitedBuffer
	out.limit = limit
	cmd.Stdout = &out
	cmd.Stderr = io.Discard // may echo configuration; never kept
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(bin), err)
	}
	if out.over {
		return nil, fmt.Errorf("%s: output larger than %d bytes", filepath.Base(bin), limit)
	}
	return out.Bytes(), nil
}

type limitedBuffer struct {
	// buf is a field, not embedded: an embedded bytes.Buffer would give
	// this type ReadFrom, which io.Copy (os/exec's pipe copy) uses instead
	// of Write, bypassing the bound.
	buf   bytes.Buffer
	limit int64
	over  bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if int64(b.buf.Len()+len(p)) > b.limit {
		b.over = true
		return len(p), nil
	}
	n, err := b.buf.Write(p)
	if err != nil {
		return n, fmt.Errorf("buffering output: %w", err)
	}
	return n, nil
}

// Bytes returns what was kept.
func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

// UnitProperties reads nix-daemon.service's properties from systemd.
func (h Host) UnitProperties() (UnitProps, error) {
	out, err := run(h.Systemctl, []string{
		"show", Unit, "--timestamp=us+utc",
		"-p", "InvocationID", "-p", "MainPID", "-p", "ExecMainPID",
		"-p", "ExecMainStartTimestamp", "-p", "ExecMainStartTimestampMonotonic",
		"-p", "ExecStart", "-p", "Environment", "-p", "ControlGroup",
	}, nil, 1<<20)
	if err != nil {
		return UnitProps{}, err
	}
	return ParseUnitProperties(string(out))
}

// UnitInvocationID returns the InvocationID systemd reports for unit now
// (N50: the controller verifies that its INVOCATION_ID is its own unit's
// before recording it in GATE and at recovery). It accepts only a
// well-formed 128-bit ID.
func (h Host) UnitInvocationID(unit string) (string, error) {
	out, err := run(h.Systemctl, []string{"show", unit, "-p", "InvocationID", "--value"}, nil, 4096)
	if err != nil {
		return "", err
	}
	return ParseInvocationID(string(out))
}

// ParseInvocationID parses `systemctl show -p InvocationID --value`.
func ParseInvocationID(out string) (string, error) {
	id := strings.TrimSuffix(out, "\n")
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", fmt.Errorf("malformed InvocationID %q", truncateID(id))
	}
	return id, nil
}

func truncateID(s string) string {
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

// ParseUnitProperties parses `systemctl show` output for UnitProperties.
func ParseUnitProperties(out string) (UnitProps, error) {
	kv := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return UnitProps{}, errors.New("malformed systemctl output")
		}
		if _, dup := kv[k]; dup {
			return UnitProps{}, fmt.Errorf("systemctl reported %s twice", k)
		}
		kv[k] = v
	}
	var p UnitProps
	var err error
	p.InvocationID = kv["InvocationID"]
	if p.MainPID, err = strconv.Atoi(kv["MainPID"]); err != nil {
		return p, fmt.Errorf("MainPID: %w", err)
	}
	if p.ExecMainPID, err = strconv.Atoi(kv["ExecMainPID"]); err != nil {
		return p, fmt.Errorf("ExecMainPID: %w", err)
	}
	if p.ExecMainStartMonoUS, err = strconv.ParseUint(kv["ExecMainStartTimestampMonotonic"], 10, 64); err != nil {
		return p, fmt.Errorf("ExecMainStartTimestampMonotonic: %w", err)
	}
	if ts := kv["ExecMainStartTimestamp"]; ts != "" {
		t, err := time.Parse("Mon 2006-01-02 15:04:05.000000 MST", ts)
		if err != nil {
			return p, fmt.Errorf("ExecMainStartTimestamp: %w", err)
		}
		if t.UnixMicro() <= 0 {
			return p, errors.New("ExecMainStartTimestamp before 1970")
		}
		p.ExecMainStartRealtimeUS = uint64(t.UnixMicro())
	}
	if p.ExecStartPath, p.ExecStartArgv, err = parseExecStart(kv["ExecStart"]); err != nil {
		return p, err
	}
	env, err := SplitEnvironment(kv["Environment"])
	if err != nil {
		return p, err
	}
	p.EnvPATH = env["PATH"]
	p.ControlGroup = kv["ControlGroup"]
	if !strings.HasPrefix(p.ControlGroup, "/") || strings.Contains(p.ControlGroup, "..") {
		return p, errors.New("ControlGroup is not an absolute cgroup path")
	}
	return p, nil
}

// parseExecStart reads the single command of an ExecStart= property:
// `{ path=P ; argv[]=A ; … }`.
func parseExecStart(v string) (string, string, error) {
	if strings.Count(v, "{") != 1 || !strings.HasPrefix(v, "{ ") {
		return "", "", errors.New("ExecStart is not exactly one command")
	}
	field := func(name string) (string, error) {
		i := strings.Index(v, " "+name+"=")
		if i < 0 {
			return "", fmt.Errorf("ExecStart has no %s", name)
		}
		rest := v[i+len(name)+2:]
		j := strings.Index(rest, " ;")
		if j < 0 {
			return "", fmt.Errorf("ExecStart %s is not terminated", name)
		}
		return rest[:j], nil
	}
	path, err := field("path")
	if err != nil {
		return "", "", err
	}
	argv, err := field("argv[]")
	if err != nil {
		return "", "", err
	}
	return path, argv, nil
}

// ProcFile reads /proc/<pid>/<name> (at most 1 MiB).
func (Host) ProcFile(pid int, name string) ([]byte, error) {
	return readLimited(fmt.Sprintf("/proc/%d/%s", pid, name), 1<<20)
}

// ProcExe reads /proc/<pid>/exe.
func (Host) ProcExe(pid int) (string, error) {
	t, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return "", fmt.Errorf("readlink exe: %w", err)
	}
	return t, nil
}

// RealPath resolves every symbolic link in p.
func (Host) RealPath(p string) (string, error) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", p, err)
	}
	return r, nil
}

// BootID reads the kernel's boot ID.
func (Host) BootID() (string, error) {
	b, err := readLimited("/proc/sys/kernel/random/boot_id", 64)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

const (
	clockMonotonic = 1
	clockBoottime  = 7
)

func clockUS(id uintptr) (int64, error) {
	var ts syscall.Timespec
	//nolint:gosec // clock_gettime(2) with a valid timespec pointer.
	if _, _, e := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, id, uintptr(unsafe.Pointer(&ts)), 0); e != 0 {
		return 0, fmt.Errorf("clock_gettime: %w", e)
	}
	return ts.Sec*1_000_000 + ts.Nsec/1000, nil
}

// BootMinusMonoUS returns CLOCK_BOOTTIME − CLOCK_MONOTONIC in µs.
func (Host) BootMinusMonoUS() (int64, error) {
	m, err := clockUS(clockMonotonic)
	if err != nil {
		return 0, err
	}
	b, err := clockUS(clockBoottime)
	if err != nil {
		return 0, err
	}
	return b - m, nil
}

// RootHome is root's home directory from the passwd database.
func (Host) RootHome() (string, error) {
	u, err := user.LookupId("0")
	if err != nil {
		return "", fmt.Errorf("looking up root: %w", err)
	}
	return u.HomeDir, nil
}

// NixConfigShow runs the daemon's own binary over the daemon's
// environment (§10.2 step 6). `--extra-experimental-features nix-command`
// is needed to run `config show` at all; it adds nix-command to the
// reported experimental features and changes nothing else.
func (Host) NixConfigShow(nixBin string, env []string) ([]byte, error) {
	return run(nixBin, ConfigShowArgs(), env, MaxConfigShowBytes)
}

// ConfigShowArgs are the exact arguments of §10.2 step 6 (N21).
func ConfigShowArgs() []string {
	return []string{"--extra-experimental-features", "nix-command", "config", "show", "--json"}
}

// Sleep sleeps.
func (Host) Sleep(d time.Duration) { time.Sleep(d) }

// Lstat returns the lstat metadata of p.
func (Host) Lstat(p string) (StatInfo, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return StatInfo{}, fmt.Errorf("%s: %w", p, fs.ErrNotExist)
		}
		return StatInfo{}, fmt.Errorf("lstat %s: %w", p, err)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return StatInfo{}, fmt.Errorf("lstat %s: %w", p, err)
	}
	return StatInfo{
		Mode:    fi.Mode(),
		Dev:     st.Dev,
		Ino:     st.Ino,
		Size:    st.Size,
		MtimeNs: st.Mtim.Nano(),
		CtimeNs: st.Ctim.Nano(),
	}, nil
}

// Readlink reads a symbolic link.
func (Host) Readlink(p string) (string, error) {
	t, err := os.Readlink(p)
	if err != nil {
		return "", fmt.Errorf("readlink: %w", err)
	}
	return t, nil
}

// ReadFile reads at most limit bytes of p.
func (Host) ReadFile(p string, limit int64) ([]byte, error) { return readLimited(p, limit) }

func readLimited(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p) //nolint:gosec // Paths are fixed or recorded sources.
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", p, limit)
	}
	return b, nil
}

const cgroupRoot = "/sys/fs/cgroup"

// CgroupProcs lists the cgroup's own processes.
func (Host) CgroupProcs(cg string) ([]int, error) {
	b, err := readLimited(cgroupRoot+cg+"/cgroup.procs", 1<<20)
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("cgroup.procs: %w", err)
		}
		pids = append(pids, n)
	}
	return pids, nil
}

// CgroupChildExists reports whether the cgroup has a child directory name.
func (Host) CgroupChildExists(cg, name string) (bool, error) {
	fi, err := os.Lstat(cgroupRoot + cg + "/" + name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cgroup: %w", err)
	}
	return fi.IsDir(), nil
}

// StoreInfo runs the controller's `nix store info --json` against the
// daemon through nixexec (§2.2 row 8, N24): the verified client only
// (guard 6), the fixed environment, the shared nixGate.
func (h Host) StoreInfo() ([]byte, error) {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/"
	}
	r := &nixexec.Runner{Nix: h.Nix, Home: home, Gate: &nixexec.Gate{}}
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	b, err := r.StoreInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("nix store info: %w", err)
	}
	return b, nil
}
