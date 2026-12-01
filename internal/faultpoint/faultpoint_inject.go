//go:build faultinject

// Package faultpoint: the injecting implementation (build tag
// `faultinject`, test binaries only). STRATA_FAULTPOINT names one boundary;
// when Hit reaches it, the process is killed with SIGKILL (no deferred
// code, no flush), as a crash would. STRATA_NIX_WRAPPER (space-separated)
// prefixes Nix client commands, for strace-based injection inside Nix.
package faultpoint

import (
	"os"
	"os/signal"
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
		pause()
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

// pause stops the process here and returns only after SIGCONT: a test
// changes the system at exactly this point.
//
// kill(getpid(), SIGSTOP) alone is not enough. The signal is
// process-directed: the kernel may deliver it to another thread (typically
// the thread-group leader), which then starts the group stop. Until that
// reaches the calling thread, the caller keeps running, so code after the
// fault point (for example the start gate's release) could run before the
// process is stopped. Waiting for SIGCONT makes the pause exact for the
// calling goroutine.
func pause() {
	cont := make(chan os.Signal, 1)
	signal.Notify(cont, syscall.SIGCONT)
	defer signal.Stop(cont)
	_ = syscall.Kill(os.Getpid(), syscall.SIGSTOP)
	<-cont
}

// Is reports whether name is the configured fault point (for faults that
// need preparation before the kill, such as a torn write).
func Is(name string) bool { return os.Getenv("STRATA_FAULTPOINT") == name }

// NixWrapper returns the configured command prefix, if any.
func NixWrapper() []string { return strings.Fields(os.Getenv("STRATA_NIX_WRAPPER")) }
