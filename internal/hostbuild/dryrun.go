package hostbuild

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ErrDryRunParse is a dry-run output that doesn't match printMissing
// exactly (§5.5); the build is refused `refused-plan-mismatch`.
var ErrDryRunParse = errors.New("dry-run output not recognized")

// MaxDryRunBytes bounds the dry-run output read.
const MaxDryRunBytes = 16 << 20

var manyHeader = regexp.MustCompile(`^these ([1-9][0-9]*) derivations will be built:$`)

const oneHeader = "this derivation will be built:"

// parseMissingList parses the lines printMissing prints for the
// "will build" section ([C] libmain/shared.cc:61-110): nothing at all, or
// exactly one header followed by exactly N lines "  /nix/store/<base>.drv".
// Anything else, including a "will be fetched" or "don't know how to
// build" section, fails. It returns the set of derivation paths, sorted.
func parseMissingList(lines []string) ([]string, error) {
	if len(lines) == 0 {
		return []string{}, nil
	}
	var n int
	switch h := lines[0]; {
	case h == oneHeader:
		n = 1
	case manyHeader.MatchString(h):
		v, err := strconv.Atoi(manyHeader.FindStringSubmatch(h)[1])
		if err != nil || v < 2 { // Nix prints the singular header for 1
			return nil, fmt.Errorf("%w: header %q", ErrDryRunParse, h)
		}
		n = v
	default:
		return nil, fmt.Errorf("%w: unexpected line %q", ErrDryRunParse, h)
	}
	if len(lines) != n+1 {
		return nil, fmt.Errorf("%w: header announces %d derivations, %d lines follow", ErrDryRunParse, n, len(lines)-1)
	}
	set := make([]string, 0, n)
	seen := map[string]bool{}
	for _, l := range lines[1:] {
		p, ok := strings.CutPrefix(l, "  ")
		if !ok || !ValidStorePath(p) || !strings.HasSuffix(p, ".drv") {
			return nil, fmt.Errorf("%w: not a derivation line: %q", ErrDryRunParse, l)
		}
		if seen[p] {
			return nil, fmt.Errorf("%w: %s listed twice", ErrDryRunParse, p)
		}
		seen[p] = true
		set = append(set, p)
	}
	sort.Strings(set)
	return set, nil
}

// ParseDryRun parses the combined output of the dry-run command (§5.5;
// plain log format, the form verified by the spikes) and its exit status.
// Empty output with exit 0 is valid and means an empty build set.
// Whitespace-only, partial or truncated output, any other content and a
// non-zero exit all fail.
func ParseDryRun(out []byte, exitCode int) ([]string, error) {
	if exitCode != 0 {
		return nil, fmt.Errorf("%w: exit status %d", ErrDryRunParse, exitCode)
	}
	if len(out) > MaxDryRunBytes {
		return nil, fmt.Errorf("%w: output larger than %d bytes", ErrDryRunParse, MaxDryRunBytes)
	}
	if len(out) == 0 {
		return []string{}, nil
	}
	if !bytes.HasSuffix(out, []byte("\n")) {
		return nil, fmt.Errorf("%w: output does not end in a newline (partial)", ErrDryRunParse)
	}
	lines := strings.Split(string(out[:len(out)-1]), "\n")
	for _, l := range lines {
		if strings.TrimSpace(l) == "" || strings.ContainsAny(l, "\r\x00") {
			return nil, fmt.Errorf("%w: blank or control characters in a line", ErrDryRunParse)
		}
	}
	return parseMissingList(lines)
}

// SameSet reports whether two derivation sets are exactly equal.
func SameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
