//go:build linux

package lockobs

// sysStatx is statx(2) on linux/arm64; the syscall package predates it.
const sysStatx = 291
