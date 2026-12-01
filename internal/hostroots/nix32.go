package hostroots

import "crypto/sha1" //nolint:gosec // Nix names automatic GC-root entries by SHA-1; not a security use.

const nix32Chars = "0123456789abcdfghijklmnpqrsvwxyz"

// nix32 is Nix's base-32 encoding ([C] libutil/base-nix-32.cc encode).
func nix32(b []byte) string {
	n := (len(b)*8-1)/5 + 1
	out := make([]byte, 0, n)
	for i := n - 1; i >= 0; i-- {
		bit := i * 5
		k, j := bit/8, bit%8
		c := b[k] >> j
		if k < len(b)-1 {
			c |= b[k+1] << (8 - j)
		}
		out = append(out, nix32Chars[c&0x1f])
	}
	return string(out)
}

// AutoEntryName is the name of Nix's automatic GC-root entry for an
// indirect root at link: nix32(sha1(link)) ([C] libstore/gc.cc
// addIndirectRoot).
func AutoEntryName(link string) string {
	h := sha1.Sum([]byte(link)) //nolint:gosec // naming, not security
	return nix32(h[:])
}
