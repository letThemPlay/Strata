package nixattest

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrIncomplete reports that the attestation can't be completed; the
// producer publishes nothing.
var ErrIncomplete = errors.New("attestation incomplete")

func incomplete(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrIncomplete, fmt.Sprintf(format, a...))
}

// MaxConfigShowBytes bounds the `nix config show --json` output read.
const MaxConfigShowBytes = 4 << 20

// DeriveSettings reduces the output of the daemon's own
// `nix config show --json` (§10.2 step 6) to the allowlisted values. Each
// key is `{"value": …, "defaultValue": …, …}` in the pinned binary ([D]
// K4). A required key absent, or a value of an unexpected type, is
// incomplete. The raw output is not retained.
func DeriveSettings(out []byte, nixPackage string) (Settings, error) {
	var s Settings
	if len(out) > MaxConfigShowBytes {
		return s, incomplete("config show output too large")
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(out, &all); err != nil {
		return s, incomplete("config show output: %v", err)
	}
	value := func(key string, dst any) error {
		raw, ok := all[key]
		if !ok {
			return incomplete("setting %q absent", key)
		}
		var entry struct {
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil || entry.Value == nil {
			return incomplete("setting %q has no value", key)
		}
		if err := json.Unmarshal(entry.Value, dst); err != nil {
			return incomplete("setting %q: unexpected value type", key)
		}
		return nil
	}
	var (
		sandbox                            json.RawMessage
		store, builders, preHook, postHook string
		buildHook, hostDeps, features, tus []string
		extBuilders                        []json.RawMessage
		impureEnv                          map[string]string
		paths                              map[string]struct {
			Source   *string `json:"source"`
			Optional *bool   `json:"optional"`
		}
		fallback, cgroups, diffHook bool
	)
	for _, f := range []struct {
		key string
		dst any
	}{
		{"sandbox", &sandbox},
		{"sandbox-fallback", &fallback},
		{"use-cgroups", &cgroups},
		{"store", &store},
		{"builders", &builders},
		{"external-builders", &extBuilders},
		{"pre-build-hook", &preHook},
		{"post-build-hook", &postHook},
		{"build-hook", &buildHook},
		{"run-diff-hook", &diffHook},
		{"impure-env", &impureEnv},
		{"allowed-impure-host-deps", &hostDeps},
		{"sandbox-paths", &paths},
		{"experimental-features", &features},
		{"trusted-users", &tus},
	} {
		if err := value(f.key, f.dst); err != nil {
			return Settings{}, err
		}
	}
	switch string(sandbox) {
	case "true", "false":
		s.Sandbox = string(sandbox)
	case `"relaxed"`:
		s.Sandbox = "relaxed"
	default:
		return Settings{}, incomplete("setting sandbox: unexpected value")
	}
	s.SandboxFallback = fallback
	s.UseCgroups = cgroups
	s.StoreDefault = store == "auto" || store == "local"
	s.BuildersEmpty = builders == ""
	s.ExternalBuildersEmpty = len(extBuilders) == 0
	s.PreBuildHookEmpty = preHook == ""
	s.PostBuildHookEmpty = postHook == ""
	s.BuildHookIsDefault = len(buildHook) == 2 &&
		buildHook[0] == strings.TrimSuffix(nixPackage, "/")+"/bin/nix" && buildHook[1] == "__build-remote"
	s.RunDiffHook = diffHook
	s.ImpureEnvEmpty = len(impureEnv) == 0
	s.AllowedImpureHostDepsEmpty = len(hostDeps) == 0
	for target, p := range paths {
		if p.Source == nil || p.Optional == nil {
			return Settings{}, incomplete("sandbox-paths entry %q malformed", target)
		}
		s.SandboxPaths = append(s.SandboxPaths, SandboxPath{Target: target, Source: *p.Source, Optional: *p.Optional})
	}
	sort.Slice(s.SandboxPaths, func(i, j int) bool { return s.SandboxPaths[i].Target < s.SandboxPaths[j].Target })
	s.ExperimentalFeatures = sortedCopy(features)
	s.TrustedUsers = sortedCopy(tus)
	return s, nil
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

// Identity is the controller's identity for the trust checks.
type Identity struct {
	User   string
	Groups []string
}

// CheckSettings applies the required values of §10.5 to derived settings.
// It returns every violation, in a fixed order; none means the settings
// are acceptable.
func CheckSettings(s Settings, controller Identity) []string {
	var v []string
	add := func(format string, a ...any) { v = append(v, fmt.Sprintf(format, a...)) }
	if s.Sandbox != "true" {
		add("sandbox is %q, want true", s.Sandbox)
	}
	if s.SandboxFallback {
		add("sandbox-fallback is true")
	}
	if s.UseCgroups {
		add("use-cgroups is true (unverified and unsupported)")
	}
	if !s.StoreDefault {
		add("store is not the default local store")
	}
	if !s.BuildersEmpty {
		add("builders is not empty")
	}
	if !s.ExternalBuildersEmpty {
		add("external-builders is not empty")
	}
	if !s.PreBuildHookEmpty {
		add("pre-build-hook is set")
	}
	if !s.PostBuildHookEmpty {
		add("post-build-hook is set")
	}
	if !s.BuildHookIsDefault {
		add("build-hook is not the default")
	}
	if s.RunDiffHook {
		add("run-diff-hook is true")
	}
	if !s.ImpureEnvEmpty {
		add("impure-env is not empty")
	}
	if !s.AllowedImpureHostDepsEmpty {
		add("allowed-impure-host-deps is not empty")
	}
	for _, p := range s.SandboxPaths {
		if !strings.HasPrefix(p.Source, "/nix/store/") || strings.Contains(p.Source, "/../") {
			add("sandbox path %q has a source outside /nix/store", p.Target)
		}
	}
	for _, f := range s.ExperimentalFeatures {
		if f == "recursive-nix" {
			add("experimental feature recursive-nix is enabled")
		}
	}
	for _, u := range s.TrustedUsers {
		switch {
		case u == "*":
			add("trusted-users grants every user")
		case u == controller.User:
			add("trusted-users grants the controller")
		case strings.HasPrefix(u, "@"):
			for _, g := range controller.Groups {
				if u[1:] == g {
					add("trusted-users grants the controller's group %s", g)
				}
			}
		}
	}
	return v
}
