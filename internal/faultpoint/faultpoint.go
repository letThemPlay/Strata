//go:build !faultinject

// Package faultpoint marks the crash boundaries of the host-build root
// lifecycle (addendum §11, §12) for deterministic fault injection. In
// normal builds every function here is a no-op; the injecting
// implementation exists only in binaries built with the `faultinject` tag
// (VM tests), so production binaries contain no injection mechanism.
package faultpoint

// Enabled reports whether this binary was built with fault injection.
const Enabled = false

// Hit marks the named boundary. No-op.
func Hit(string) {}

// Is reports whether name is the configured fault point. Always false.
func Is(string) bool { return false }

// NixWrapper returns a command prefix for Nix clients. Always nil.
func NixWrapper() []string { return nil }
