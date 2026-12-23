package nixattest

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Pure checks of the daemon's startup context (§10.2 steps 2–3, §10.4).

// ClockTicksPerSecond is USER_HZ, the unit of /proc/<pid>/stat field 22.
// Linux fixes it at 100 for user space on every supported architecture.
const ClockTicksPerSecond = 100

// ForbiddenEnv are variables that change where Nix reads its configuration
// or store; they must be absent from the daemon's environment (§10.2).
func ForbiddenEnv() []string {
	return []string{
		"NIX_CONFIG", "NIX_CONF_DIR", "NIX_USER_CONF_FILES", "NIX_STATE_DIR",
		"NIX_STORE_DIR", "NIX_REMOTE", "NIX_CONFIG_HOME", "XDG_CONFIG_HOME", "XDG_CONFIG_DIRS", "HOME",
	}
}

// AllowedEnv is the evidence-based environment allowlist ([D] K3, VM).
func AllowedEnv() []string {
	return []string{
		// systemd-injected
		"INVOCATION_ID", "JOURNAL_STREAM", "LISTEN_FDS", "LISTEN_PID", "LISTEN_FDNAMES",
		"LISTEN_PIDFDID", "SYSTEMD_EXEC_PID", "MEMORY_PRESSURE_WATCH", "MEMORY_PRESSURE_WRITE",
		"IO_PRESSURE_WATCH", "IO_PRESSURE_WRITE", "USER",
		// the unit (nix-daemon.nix)
		"CURL_CA_BUNDLE", "LOCALE_ARCHIVE", "PATH", "TZDIR",
		// the service manager environment
		"LANG",
	}
}

// ParseEnviron splits /proc/<pid>/environ into an ordered list of
// NAME=value entries. A malformed or duplicated entry is incomplete.
func ParseEnviron(data []byte) ([]string, map[string]string, error) {
	if len(data) == 0 {
		return nil, map[string]string{}, nil
	}
	if !bytes.HasSuffix(data, []byte{0}) {
		return nil, nil, incomplete("environ not NUL-terminated")
	}
	entries := strings.Split(string(data[:len(data)-1]), "\x00")
	m := make(map[string]string, len(entries))
	for _, e := range entries {
		name, val, ok := strings.Cut(e, "=")
		if !ok || name == "" {
			return nil, nil, incomplete("malformed environment entry")
		}
		if _, dup := m[name]; dup {
			return nil, nil, incomplete("environment variable %s set twice", name)
		}
		m[name] = val
	}
	return entries, m, nil
}

// CheckEnv applies §10.2 step 3 and returns the sorted variable names.
// unitPath is the unit's Environment=PATH.
func CheckEnv(env map[string]string, unitPath string) ([]string, error) {
	allowed := map[string]bool{}
	for _, n := range AllowedEnv() {
		allowed[n] = true
	}
	for _, n := range ForbiddenEnv() {
		if _, ok := env[n]; ok {
			return nil, incomplete("forbidden variable %s in the daemon environment", n)
		}
	}
	names := make([]string, 0, len(env))
	for n := range env {
		if !allowed[n] {
			return nil, incomplete("variable %s is not in the evidenced allowlist", n)
		}
		names = append(names, n)
	}
	if p, ok := env["PATH"]; !ok || unitPath == "" || p != unitPath {
		return nil, incomplete("PATH differs from the unit's Environment=PATH")
	}
	sort.Strings(names)
	return names, nil
}

// ParseStat returns field 22 (start time, clock ticks since boot) of
// /proc/<pid>/stat. The command name (field 2) may contain spaces and
// parentheses; fields are counted after its last ')'.
func ParseStat(data []byte) (uint64, error) {
	s := strings.TrimRight(string(data), "\n")
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, errors.New("malformed stat")
	}
	fields := strings.Fields(s[i+1:])
	// fields[0] is field 3 (state); field 22 is fields[19].
	if len(fields) < 20 {
		return 0, errors.New("malformed stat: too few fields")
	}
	v, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("malformed stat start time: %w", err)
	}
	return v, nil
}

// StartMatches applies §10.4: the process start converted to the
// monotonic clock must lie within [−(1 tick + 50 ms), +1 tick] of systemd's
// ExecMainStartTimestampMonotonic. bootMinusMonoUS is CLOCK_BOOTTIME −
// CLOCK_MONOTONIC read at check time.
func StartMatches(startTicks, execMainStartMonoUS uint64, bootMinusMonoUS int64) bool {
	const tickUS = int64(time.Second/time.Microsecond) / ClockTicksPerSecond
	const bound = uint64(math.MaxInt64 / tickUS)
	if startTicks > bound || execMainStartMonoUS > math.MaxInt64 {
		return false
	}
	startMonoUS := int64(startTicks)*tickUS - bootMinusMonoUS
	d := startMonoUS - int64(execMainStartMonoUS)
	return d >= -(tickUS+50_000) && d <= tickUS
}

// SplitEnvironment parses systemctl's Environment= property: assignments
// separated by spaces, with values containing special characters quoted.
// Anything this simple parser does not fully understand is an error.
func SplitEnvironment(s string) (map[string]string, error) {
	out := map[string]string{}
	var cur strings.Builder
	var inQuote, escaped bool
	flush := func() error {
		if cur.Len() == 0 {
			return nil
		}
		name, val, ok := strings.Cut(cur.String(), "=")
		if !ok || name == "" {
			return errors.New("malformed Environment entry")
		}
		if _, dup := out[name]; dup {
			return fmt.Errorf("the Environment property sets %s twice", name)
		}
		out[name] = val
		cur.Reset()
		return nil
	}
	for _, r := range s {
		switch {
		case escaped:
			if r != '"' && r != '\\' {
				return nil, errors.New("unsupported escape in Environment")
			}
			cur.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			inQuote = !inQuote
		case r == ' ' && !inQuote:
			if err := flush(); err != nil {
				return nil, err
			}
		default:
			cur.WriteRune(r)
		}
	}
	if inQuote || escaped {
		return nil, errors.New("unterminated quote in Environment")
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}
