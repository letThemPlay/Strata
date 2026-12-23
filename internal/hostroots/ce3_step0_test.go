package hostroots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// ce3CtxNix is the package's fake Nix with nixexec's context behavior:
// on a cancelled context a Runner operation returns ErrIncomplete
// ("cancelled") without running Nix (nixexec.execSpec; executed against
// the real Runner in hostexec's TestCE3Step0ShutdownDiagnostic). It
// records the context's state at each call.
type ce3CtxNix struct {
	*fakeNix
	validityCtx, queryCtx []error
}

func (n *ce3CtxNix) CheckValidity(ctx context.Context, p string) (bool, error) {
	n.validityCtx = append(n.validityCtx, ctx.Err())
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("%w: cancelled: %w", nixexec.ErrIncomplete, err)
	}
	return n.fakeNix.CheckValidity(ctx, p)
}

func (n *ce3CtxNix) QueryRoots(ctx context.Context, p string) ([]nixexec.RootLine, error) {
	n.queryCtx = append(n.queryCtx, ctx.Err())
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: cancelled: %w", nixexec.ErrIncomplete, err)
	}
	return n.fakeNix.QueryRoots(ctx, p)
}

// TestCE3Step0CompleteBuildRootCancelled (C-E3 Step 0, diagnostic): the
// production CompleteBuildRoot given the controller's cancelled context
// after a shutdown kill. A link the client created (link and automatic
// entry, a valid path): verification fails on the cancelled context, the
// result is (false, nil), nothing is journaled, the intent stays
// unresolved and the link and entry are kept; the same call with a live
// context then verifies it (ROOT_CREATED), so the cancellation alone made
// the difference. An absent link: ROOT_FAILED not-created, without any
// Nix call (no context used).
func TestCE3Step0CompleteBuildRootCancelled(t *testing.T) {
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	t.Run("link created by the client", func(t *testing.T) {
		e := newEnv(t)
		n := &ce3CtxNix{fakeNix: e.nix}
		e.m.Nix = n
		j := e.build()
		link, err := e.m.IntendBuildRoot(j, pA)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.nix.RegisterRoot(ctx, link, pA); err != nil { // as nix-store --add-root does
			t.Fatal(err)
		}
		before := types(j)
		ok, err := e.m.CompleteBuildRoot(cancelled, j, pA)
		if ok || err != nil {
			t.Errorf("CompleteBuildRoot(cancelled) = %v, %v; want false, nil", ok, err)
		}
		if got := types(j); got != before || !strings.HasSuffix(got, "ROOT_INTENT") {
			t.Errorf("records %s, want unchanged (%s): the intent unresolved", got, before)
		}
		if len(n.validityCtx) != 1 || !errors.Is(n.validityCtx[0], context.Canceled) || len(n.queryCtx) != 0 {
			t.Errorf("Nix calls: validity %v, roots query %v", n.validityCtx, n.queryCtx)
		}
		if got, err := os.Readlink(link); err != nil || got != pA {
			t.Errorf("link %s → %q %v, want kept", link, got, err)
		}
		if _, err := os.Lstat(filepath.Join(e.nix.auto, AutoEntryName(link))); err != nil {
			t.Errorf("automatic entry: %v", err)
		}
		// The same completion on a live context verifies it.
		if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); !ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_CREATED") {
			t.Errorf("live completion: %v %v %s", ok, err, types(j))
		}
	})

	t.Run("link absent", func(t *testing.T) {
		e := newEnv(t)
		n := &ce3CtxNix{fakeNix: e.nix}
		e.m.Nix = n
		j := e.build()
		if _, err := e.m.IntendBuildRoot(j, pA); err != nil {
			t.Fatal(err)
		}
		ok, err := e.m.CompleteBuildRoot(cancelled, j, pA)
		if ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_FAILED") {
			t.Errorf("absent link: %v %v %s", ok, err, types(j))
		}
		if len(n.validityCtx) != 0 || len(n.queryCtx) != 0 {
			t.Errorf("Nix called for an absent link: %v %v", n.validityCtx, n.queryCtx)
		}
	})
}

// ce3RunnerNix: the package's fake Nix for the client's link creation
// (RegisterRoot: the link and its automatic entry, as nix-store
// --add-root makes them), with CheckValidity and QueryRoots through the
// production nixexec.Runner (CheckValidity / QueryRoots → run → execSpec →
// exec.CommandContext with the runner's timeout); only the `nix-store`
// binary is a test script (ce3Script).
type ce3RunnerNix struct {
	*fakeNix
	r *nixexec.Runner
}

func (n *ce3RunnerNix) CheckValidity(ctx context.Context, p string) (bool, error) {
	return n.r.CheckValidity(ctx, p)
}

func (n *ce3RunnerNix) QueryRoots(ctx context.Context, p string) ([]nixexec.RootLine, error) {
	return n.r.QueryRoots(ctx, p)
}

// ce3Script writes a `nix` script and its `nix-store` sibling: `nix
// --version` prints 2.35.6; `nix-store` logs its arguments, then answers
// per the mode file of its operation (validity, query): "" exit 0 (the
// roots query prints the roots file), "invalid" Nix's refusal, "hang"
// blocks on a FIFO no one writes (until the runner kills it). Shell
// builtins only (the runner's PATH is fixed).
func ce3Script(t *testing.T) (bin, log, dir string) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	dir = t.TempDir()
	log = filepath.Join(dir, "nix-store.log")
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"${0##*/}\" in\n" +
		"nix-store)\n" +
		"  echo \"$*\" >> '" + log + "'\n" +
		"  m=; f='" + dir + "/query'; [ \"$1\" = --check-validity ] && f='" + dir + "/validity'\n" +
		"  [ -f \"$f\" ] && IFS= read -r m < \"$f\"\n" +
		"  case \"$m\" in\n" +
		"  hang) read -r x < '" + dir + "/fifo'; exit 9 ;;\n" +
		"  invalid) echo \"error: path '$2' is not valid\" >&2; exit 1 ;;\n" +
		"  esac\n" +
		"  if [ \"$1\" = --query ] && [ -f '" + dir + "/roots' ]; then while IFS= read -r l; do echo \"$l\"; done < '" + dir + "/roots'; fi\n" +
		"  exit 0 ;;\n" +
		"*) if [ \"$1\" = --version ]; then echo 'nix (Nix) 2.35.6'; exit 0; fi; exit 2 ;;\nesac\n"
	bin = filepath.Join(dir, "nix")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { //nolint:gosec // an executable test script
		t.Fatal(err)
	}
	if err := os.Symlink("nix", filepath.Join(dir, "nix-store")); err != nil {
		t.Fatal(err)
	}
	return bin, log, dir
}

func ce3Write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func ce3Runs(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// TestCE3CompleteBuildRootDetached (C-E3, after the fix): the production
// CompleteBuildRoot given what the executor now passes after a shutdown
// kill, context.WithoutCancel of the cancelled controller context, with
// its Nix calls through the real Runner. A present link (created by the
// client): verified, ROOT_CREATED. A verification that times out (the
// runner's enforced timeout; validity or the roots query) or finds the
// path not valid: (false, nil), nothing journaled, the intent unresolved,
// the link and its entry kept, never ROOT_CREATED; a later completion on
// a live context (the recovery path) then verifies it. An absent link:
// ROOT_FAILED not-created, no Nix call.
func TestCE3CompleteBuildRootDetached(t *testing.T) {
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	detached := context.WithoutCancel(cancelled)
	const timeout = 300 * time.Millisecond

	setup := func(t *testing.T, createLink bool) (*env, *buildjournal.Journal, string, string, string) {
		t.Helper()
		e := newEnv(t)
		bin, log, dir := ce3Script(t)
		realBin, err := filepath.EvalSymlinks(bin)
		if err != nil {
			t.Fatal(err)
		}
		r := &nixexec.Runner{
			Nix: bin, Home: t.TempDir(), Gate: &nixexec.Gate{}, Timeout: timeout,
			Clients: []nixexec.VerifiedClient{{Version: "2.35.6", Binary: realBin}},
		}
		if _, _, err := r.Client(ctx); err != nil {
			t.Fatal(err)
		}
		e.m.Nix = &ce3RunnerNix{fakeNix: e.nix, r: r}
		j := e.build()
		link, err := e.m.IntendBuildRoot(j, pA)
		if err != nil {
			t.Fatal(err)
		}
		if createLink {
			if _, err := e.nix.RegisterRoot(ctx, link, pA); err != nil { // as nix-store --add-root does
				t.Fatal(err)
			}
		}
		ce3Write(t, dir, "roots", link+" -> "+pA+"\n")
		return e, j, link, log, dir
	}

	t.Run("present link, checks complete: ROOT_CREATED", func(t *testing.T) {
		e, j, _, log, _ := setup(t, true)
		ok, err := e.m.CompleteBuildRoot(detached, j, pA)
		if !ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_CREATED") {
			t.Errorf("CompleteBuildRoot(detached) = %v, %v; records %s", ok, err, types(j))
		}
		if got := ce3Runs(t, log); !reflect.DeepEqual(got, []string{"--check-validity " + pA, "--query --roots " + pA}) {
			t.Errorf("nix-store runs %q", got)
		}
	})

	for _, tc := range []struct{ name, file, mode string }{
		{"present link, validity times out", "validity", "hang"},
		{"present link, the roots query times out", "query", "hang"},
		{"present link, path not valid", "validity", "invalid"},
	} {
		t.Run(tc.name+": unresolved, kept; recovered later on a live context", func(t *testing.T) {
			e, j, link, log, dir := setup(t, true)
			ce3Write(t, dir, tc.file, tc.mode+"\n")
			before := types(j)
			start := time.Now()
			type res struct {
				ok  bool
				err error
			}
			done := make(chan res, 1)
			go func() {
				ok, err := e.m.CompleteBuildRoot(detached, j, pA)
				done <- res{ok, err}
			}()
			var ok bool
			var err error
			select {
			case r := <-done:
				ok, err = r.ok, r.err
			case <-time.After(20 * time.Second):
				t.Fatalf("CompleteBuildRoot did not return within 20s: the verification is unbounded (nix-store runs %q)", ce3Runs(t, log))
			}
			el := time.Since(start)
			if ok || err != nil {
				t.Errorf("CompleteBuildRoot = %v, %v; want false, nil", ok, err)
			}
			if got := types(j); got != before || !strings.HasSuffix(got, "ROOT_INTENT") {
				t.Errorf("records %s, want unchanged (%s): the intent unresolved", got, before)
			}
			if tc.mode == "hang" && (el < timeout || el > 2*timeout+5*time.Second) {
				t.Errorf("took %s, want the runner's timeout %s", el, timeout)
			}
			if got, err := os.Readlink(link); err != nil || got != pA {
				t.Errorf("link %s → %q %v, want kept", link, got, err)
			}
			if _, err := os.Lstat(filepath.Join(e.nix.auto, AutoEntryName(link))); err != nil {
				t.Errorf("automatic entry: %v", err)
			}
			t.Logf("nix-store runs %q in %s", ce3Runs(t, log), el)
			// Recoverable: the same completion, the check answering, on a
			// live context.
			ce3Write(t, dir, tc.file, "\n")
			if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); !ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_CREATED") {
				t.Errorf("live completion: %v %v %s", ok, err, types(j))
			}
		})
	}

	t.Run("absent link: ROOT_FAILED, no Nix call", func(t *testing.T) {
		e, j, _, log, _ := setup(t, false)
		ok, err := e.m.CompleteBuildRoot(detached, j, pA)
		if ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_FAILED") {
			t.Errorf("absent link: %v %v %s", ok, err, types(j))
		}
		if got := ce3Runs(t, log); len(got) != 0 {
			t.Errorf("nix-store ran for an absent link: %q", got)
		}
	})
}
