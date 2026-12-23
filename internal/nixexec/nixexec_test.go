package nixexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseRoots(t *testing.T) {
	p := "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"
	got, err := ParseRoots([]byte("/var/lib/strata-controller/gcroots/inputs/hb-1/x -> " + p + "\n{censored} -> " + p + "\n"))
	if err != nil || len(got) != 2 || got[0].Link != "/var/lib/strata-controller/gcroots/inputs/hb-1/x" || got[1].Link != Censored {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := ParseRoots(nil); err != nil || len(got) != 0 {
		t.Errorf("empty: %v %v", got, err)
	}
	for _, bad := range []string{
		"/a -> " + p,                     // no final newline
		"relative -> " + p + "\n",        // relative link
		"{temp:123} -> " + p + "\n",      // shown only to trusted clients
		"/a -> /tmp/x\n",                 // not a store path
		"/a => " + p + "\n",              // wrong separator
		"/a -> " + p + " -> " + p + "\n", // ambiguous
		"\n",
		"warning: skipping invalid root\n", // stderr-style text on stdout
	} {
		if _, err := ParseRoots([]byte(bad)); !errors.Is(err, ErrRootsOutput) {
			t.Errorf("accepted %q", bad)
		}
	}
}

// fakeNix writes a `nix` script (and its nix-store sibling) that prints
// version and behaves per $FAKE_* in the fixed environment... the fixed
// environment drops variables, so behavior is baked into the script.
func fakeNix(t *testing.T, version, checkExit, checkStderr string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"${0##*/}\" in\n" +
		"nix-store) echo '" + checkStderr + "' >&2; exit " + checkExit + " ;;\n" +
		"*) if [ \"$1\" = --version ]; then echo 'nix (Nix) " + version + "'; exit 0; fi; echo '{\"trusted\":false}'; exit 0 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "nix"), []byte(script), 0o700); err != nil { //nolint:gosec // an executable test script
		t.Fatal(err)
	}
	if err := os.Symlink("nix", filepath.Join(dir, "nix-store")); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "nix")
}

func TestVersionGuard(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	ctx := context.Background()
	bin := fakeNix(t, "2.35.6", "0", "")
	real, _ := filepath.EvalSymlinks(bin)
	ok := &Runner{Nix: bin, Home: t.TempDir(), Gate: &Gate{}, Clients: []VerifiedClient{{Version: "2.35.6", Binary: real}}}
	if _, v, err := ok.Client(ctx); err != nil || v != "2.35.6" {
		t.Fatalf("verified client refused: %v", err)
	}
	if b, err := ok.StoreInfo(ctx); err != nil || string(b) != "{\"trusted\":false}\n" {
		t.Errorf("store info %q %v", b, err)
	}
	for name, r := range map[string]*Runner{
		"production list (not this binary)": {Nix: bin, Home: "/", Gate: &Gate{}},
		"other version": {
			Nix: fakeNix(t, "2.35.7", "0", ""), Home: "/", Gate: &Gate{},
			Clients: []VerifiedClient{{Version: "2.35.6", Binary: real}},
		},
		"same version, other binary": {
			Nix: fakeNix(t, "2.35.6", "0", ""), Home: "/", Gate: &Gate{},
			Clients: []VerifiedClient{{Version: "2.35.6", Binary: real}},
		},
		"missing binary": {Nix: "/nonexistent/nix", Home: "/", Gate: &Gate{}},
	} {
		if _, _, err := r.Client(ctx); !errors.Is(err, ErrNixVersion) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := r.CheckValidity(ctx, "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"); !errors.Is(err, ErrNixVersion) {
			t.Errorf("%s: operation ran: %v", name, err)
		}
	}
}

func TestCheckValidity(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	ctx := context.Background()
	p := "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"
	mk := func(exit, stderr string) *Runner {
		bin := fakeNix(t, "2.35.6", exit, stderr)
		real, _ := filepath.EvalSymlinks(bin)
		return &Runner{Nix: bin, Home: "/", Gate: &Gate{}, Clients: []VerifiedClient{{Version: "2.35.6", Binary: real}}}
	}
	if v, err := mk("0", "").CheckValidity(ctx, p); !v || err != nil {
		t.Errorf("valid: %v %v", v, err)
	}
	if v, err := mk("1", "error: path '"+p+"' is not valid").CheckValidity(ctx, p); v || err != nil {
		t.Errorf("invalid: %v %v", v, err)
	}
	if _, err := mk("1", "error: cannot connect to daemon").CheckValidity(ctx, p); err == nil {
		t.Error("other failure taken as invalid")
	}
	for _, bad := range []string{"/nix/store/x", p + "^out", p + "!out", "nixpkgs#hello", ""} {
		if _, err := mk("0", "").CheckValidity(ctx, bad); !errors.Is(err, ErrArgument) {
			t.Errorf("argument %q accepted", bad)
		}
		if _, err := mk("0", "").RegisterRoot(ctx, "/var/lib/x", bad); !errors.Is(err, ErrArgument) {
			t.Errorf("registration argument %q accepted", bad)
		}
	}
	if _, err := mk("0", "").RegisterRoot(ctx, "relative/link", p); err == nil {
		t.Error("relative link accepted")
	}
}
