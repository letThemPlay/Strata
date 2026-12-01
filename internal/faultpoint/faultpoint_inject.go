//go:build faultinject

// Package faultpoint: the injecting implementation (build tag
// `faultinject`, test binaries only). STRATA_FAULTPOINT names one boundary;
// when Hit reaches it, the process is killed with SIGKILL (no deferred
// code, no flush), as a crash would. STRATA_NIX_WRAPPER (space-separated)
// prefixes Nix client commands, for strace-based injection inside Nix.
package faultpoint

import (
	"os"
	"strings"
	"syscall"
)

// Enabled reports whether this binary was built with fault injection.
const Enabled = true

// Hit kills the process if name is the configured fault point. With
// STRATA_FAULTPOINT_ACTION=stop it stops the process instead (SIGSTOP), so
// a test can cut the whole machine's power at exactly that point; with
// "pause" it stops and resumes after SIGCONT.
func Hit(name string) {
	if os.Getenv("STRATA_FAULTPOINT") == name && os.Getenv("STRATA_FAULTPOINT_ACTION") == "pause" {
		// pause: stop here, and continue normally after SIGCONT (a test
		// changes the system at exactly this point).
		_ = syscall.Kill(os.Getpid(), syscall.SIGSTOP)
		return
	}
	if os.Getenv("STRATA_FAULTPOINT") == name {
		sig := syscall.SIGKILL
		if os.Getenv("STRATA_FAULTPOINT_ACTION") == "stop" {
			sig = syscall.SIGSTOP
		}
		_ = syscall.Kill(os.Getpid(), sig)
		select {}
	}
}

// Is reports whether name is the configured fault point (for faults that
// need preparation before the kill, such as a torn write).
func Is(name string) bool { return os.Getenv("STRATA_FAULTPOINT") == name }

// NixWrapper returns the configured command prefix, if any.
func NixWrapper() []string { return strings.Fields(os.Getenv("STRATA_NIX_WRAPPER")) }
