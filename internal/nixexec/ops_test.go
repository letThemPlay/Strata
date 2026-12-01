package nixexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	testDrv = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-top.drv"
	testOut = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-top"
)

// scriptClient is a verified fake client: `nix --version` answers 2.35.6;
// every other invocation records its name, arguments and environment in
// dir/log and runs body (sh) with $tool set to nix or nix-store.
func scriptClient(t *testing.T, body string) (*Runner, string) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	dir := t.TempDir()
	// The fixed environment's PATH has no tools in a build sandbox: the
	// script records the PATH it was given, then uses the test's own.
	script := "#!/bin/sh\ntool=${0##*/}\ngiven=$PATH\nPATH='" + os.Getenv("PATH") + "'\n" +
		"if [ \"$tool\" = nix ] && [ \"$1\" = --version ]; then echo 'nix (Nix) 2.35.6'; exit 0; fi\n" +
		"{ echo \"tool=$tool\"; for a in \"$@\"; do echo \"arg=$a\"; done; echo \"env=PATH=$given\"; " +
		"env | grep -v '^PATH=' | sort | sed 's/^/env=/'; } > " + dir + "/log\n" +
		body + "\n"
	bin := filepath.Join(dir, "nix")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { //nolint:gosec // an executable test script
		t.Fatal(err)
	}
	if err := os.Symlink("nix", filepath.Join(dir, "nix-store")); err != nil {
		t.Fatal(err)
	}
	return &Runner{
		Nix: bin, Home: "/var/lib/strata-controller", Gate: &Gate{}, Timeout: 5 * time.Second,
		Clients: []VerifiedClient{{Version: "2.35.6", Binary: bin}},
	}, dir
}

type invocation struct {
	tool string
	args []string
	env  []string
}

func lastInvocation(t *testing.T, dir string) invocation {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	var inv invocation
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		switch k, v, _ := strings.Cut(l, "="); k {
		case "tool":
			inv.tool = v
		case "arg":
			inv.args = append(inv.args, v)
		case "env":
			inv.env = append(inv.env, v)
		}
	}
	return inv
}

// TestPolicyTable: every operation has an explicit policy; the planning,
// root and query operations can't build, substitute or fetch; only row 9
// may start builders, and it is not offered; only evaluation evaluates.
func TestPolicyTable(t *testing.T) {
	want := []Op{OpClosure, OpDryRun, OpEvalIR, OpEvalSystem, OpQueryOutputs, OpQueryRoots, OpRealize, OpRegisterRoot, OpStoreInfo, OpValidity}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if got := Ops(); !reflect.DeepEqual(got, want) {
		t.Fatalf("operations %v, want %v", got, want)
	}
	for op, p := range Policies() {
		if p.Row < 1 || p.Row > 9 || p.Gate == 0 || p.Attestation == "" || p.Monitor == "" || p.Unexpected == "" {
			t.Errorf("%s: incomplete policy %+v", op, p)
		}
		if p.Substitutes || p.FetchesFixedOutputs {
			t.Errorf("%s: may substitute or fetch", op)
		}
		if p.StartsBuilders != (op == OpRealize) {
			t.Errorf("%s: StartsBuilders = %v", op, p.StartsBuilders)
		}
		if (p.Gate == BuildClient) != (op == OpRealize) {
			t.Errorf("%s: gate %d", op, p.Gate)
		}
		if p.Evaluates != (op == OpEvalIR || op == OpEvalSystem) {
			t.Errorf("%s: Evaluates = %v", op, p.Evaluates)
		}
		if p.VersionGuard == p.Evaluates {
			t.Errorf("%s: version guard %v (guarded unless an evaluation)", op, p.VersionGuard)
		}
		if p.RegistersRoots != (op == OpRegisterRoot) || p.DryRun != (op == OpDryRun) {
			t.Errorf("%s: roots %v dry-run %v", op, p.RegistersRoots, p.DryRun)
		}
		if p.WritesDerivations != (op == OpEvalSystem) {
			t.Errorf("%s: writes derivations %v", op, p.WritesDerivations)
		}
	}
	if !strings.Contains(Policies()[OpRegisterRoot].Monitor, "K5") {
		t.Error("registration policy does not name the K5 contract")
	}
	// Row 9 is offered only through the start gate: run refuses it.
	if p, err := PolicyOf(OpRealize); err != nil || !p.StartsBuilders || p.Gate != BuildClient {
		t.Errorf("realization policy: %+v %v", p, err)
	}
	if _, err := (&Runner{Gate: &Gate{}}).run(context.Background(), OpRealize, "nix-store", nil, 10, false); !errors.Is(err, ErrUnknownOp) {
		t.Errorf("realization through run: %v", err)
	}
	if _, err := PolicyOf("nix-build"); !errors.Is(err, ErrUnknownOp) {
		t.Errorf("unknown operation: %v", err)
	}
}

// TestRunRefusesUnofferedOps: run refuses an operation without a policy,
// realization, and an unguarded (evaluation) operation, before starting
// anything.
func TestRunRefusesUnofferedOps(t *testing.T) {
	r, dir := scriptClient(t, "exit 0")
	ctx := context.Background()
	for _, op := range []Op{OpRealize, "anything", OpEvalIR} {
		if _, err := r.run(ctx, op, "nix", nil, 10, false); err == nil {
			t.Errorf("%s ran", op)
		}
	}
	if _, err := r.run(ctx, OpValidity, "nix-build", nil, 10, false); err == nil {
		t.Error("unknown tool ran")
	}
	if _, err := os.Stat(filepath.Join(dir, "log")); !os.IsNotExist(err) {
		t.Error("a process was started")
	}
}

// TestFixedEnvironmentAndArguments: exact argv and environment of each
// planning operation; nothing from the caller's environment leaks.
func TestFixedEnvironmentAndArguments(t *testing.T) {
	t.Setenv("NIX_CONFIG", "substitute = true")
	t.Setenv("SECRET_TOKEN", "x")
	ctx := context.Background()
	r, dir := scriptClient(t, `case "$*" in
*"derivation show"*) echo '{}' ;;
*"--outputs"*) echo `+testOut+` ;;
esac`)
	wantEnv := []string{
		"HOME=/var/lib/strata-controller", "LC_ALL=C", "NIX_REMOTE=daemon",
		"PATH=/run/current-system/sw/bin", "XDG_CACHE_HOME=/var/lib/strata-controller/.cache",
	}
	check := func(name, tool string, args []string) {
		t.Helper()
		inv := lastInvocation(t, dir)
		var env []string
		for _, e := range inv.env {
			// The shell adds these itself.
			if !strings.HasPrefix(e, "PWD=") && !strings.HasPrefix(e, "SHLVL=") && !strings.HasPrefix(e, "_=") {
				env = append(env, e)
			}
		}
		sort.Strings(env)
		if inv.tool != tool || !reflect.DeepEqual(inv.args, args) || !reflect.DeepEqual(env, wantEnv) {
			t.Errorf("%s: %s %q env %q", name, inv.tool, inv.args, env)
		}
	}
	if _, err := r.Closure(ctx, testDrv); err != nil {
		t.Fatal(err)
	}
	check("closure", "nix", []string{
		"--extra-experimental-features", "nix-command", "derivation", "show", "--recursive",
		"--option", "substitute", "false", "--option", "builders", "", testDrv,
	})
	if _, err := r.QueryOutputs(ctx, testDrv); err != nil {
		t.Fatal(err)
	}
	check("outputs", "nix-store", []string{"--query", "--outputs", testDrv})
	if _, err := r.DryRun(ctx, testDrv); err != nil {
		t.Fatal(err)
	}
	check("dry-run", "nix-store", []string{
		"--realise", "--dry-run", testDrv + "!out", //nolint:misspell // Nix's flag
		"--option", "substitute", "false", "--option", "builders", "",
	})

	for _, bad := range []string{testOut, testDrv + "!out", testDrv + "^*", "/nix/store/x.drv", "nixpkgs#hello", "", "/tmp/a.drv"} {
		if _, err := r.Closure(ctx, bad); !errors.Is(err, ErrArgument) {
			t.Errorf("closure of %q: %v", bad, err)
		}
		if _, err := r.DryRun(ctx, bad); !errors.Is(err, ErrArgument) {
			t.Errorf("dry-run of %q: %v", bad, err)
		}
		if _, err := r.QueryOutputs(ctx, bad); !errors.Is(err, ErrArgument) {
			t.Errorf("outputs of %q: %v", bad, err)
		}
	}
}

// TestProcessFailures: start failure, non-zero exit, signal, timeout,
// cancellation and output overflow are distinct.
func TestProcessFailures(t *testing.T) {
	ctx := context.Background()
	mk := func(body string) *Runner { r, _ := scriptClient(t, body); return r }

	if _, err := mk("exit 3").Closure(ctx, testDrv); err == nil || !strings.Contains(err.Error(), "exited 3") {
		t.Errorf("exit: %v", err)
	}
	res, err := mk("echo 'these 2 derivations will be built:' >&2; echo x; exit 1").DryRun(ctx, testDrv)
	if err != nil || res.Exit != 1 || string(res.Output) != "these 2 derivations will be built:\nx\n" {
		t.Errorf("dry-run exit and combined output: %+v %v", res, err)
	}
	if res, err := mk("kill -9 $$").DryRun(ctx, testDrv); err != nil || res.Exit != -1 {
		t.Errorf("signal: %+v %v", res, err)
	}
	r := mk("exec sleep 10")
	r.Timeout = 100 * time.Millisecond
	if _, err := r.Closure(ctx, testDrv); !errors.Is(err, ErrIncomplete) || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("timeout: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, err := mk("exec sleep 10").DryRun(cctx, testDrv); !errors.Is(err, ErrIncomplete) || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("cancellation: %v", err)
	}
	if _, err := mk("i=0; while [ $i -lt 9000 ]; do echo 0123456789; i=$((i+1)); done").QueryOutputs(ctx, testDrv); !errors.Is(err, ErrOutputLimit) {
		t.Errorf("overflow: %v", err)
	}
	// The client is verified (it answered --version); then the binary
	// disappears: the operation fails to start.
	r, dir := scriptClient(t, "exit 0")
	if _, _, err := r.Client(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "nix-store")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.QueryOutputs(ctx, testDrv); !errors.Is(err, ErrStart) {
		t.Errorf("start failure: %v", err)
	}
}

func TestParseOutputs(t *testing.T) {
	two := testOut + "\n/nix/store/0123456789abcdfghijklmnpqrsvwxyz-top-dev\n"
	if got, err := ParseOutputs([]byte(two)); err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"", testOut, testOut + "\n" + testOut + "\n", testDrv + "\n", "warning: x\n" + testOut + "\n", "\n", testOut + "\n\n"} {
		if _, err := ParseOutputs([]byte(bad)); !errors.Is(err, ErrMalformed) {
			t.Errorf("accepted %q", bad)
		}
	}
}

// TestGateModes: BuildClient holds only the build slot (shared holders run
// concurrently; a second build client is refused); Exclusive waits for
// shared holders.
func TestGateModes(t *testing.T) {
	g := &Gate{}
	relShared, err := g.Hold(Shared)
	if err != nil {
		t.Fatal(err)
	}
	relBuild, err := g.Hold(BuildClient)
	if err != nil {
		t.Fatalf("build client blocked by a shared holder: %v", err)
	}
	if _, err := g.Hold(BuildClient); !errors.Is(err, ErrBuildSlotBusy) {
		t.Errorf("second build client: %v", err)
	}
	rel2, err := g.Hold(Shared)
	if err != nil {
		t.Fatal(err)
	}
	rel2()
	got := make(chan struct{})
	go func() {
		rel, _ := g.Hold(Exclusive)
		close(got)
		rel()
	}()
	select {
	case <-got:
		t.Fatal("exclusive acquired while a shared holder runs")
	case <-time.After(50 * time.Millisecond):
	}
	relShared()
	<-got
	relBuild()
	if rel, err := g.Hold(BuildClient); err != nil {
		t.Errorf("slot not released: %v", err)
	} else {
		rel()
	}
	if _, err := g.Hold(Mode(99)); err == nil {
		t.Error("unknown mode accepted")
	}
}

// TestEvaluatorOperations: evaluation keeps its PR 5a arguments and
// environment, refuses anything but a node ID and a repository commit
// URL, and reports failures by kind.
func TestEvaluatorOperations(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	t.Setenv("NIX_CONFIG", "x")
	dir := t.TempDir()
	bin := filepath.Join(dir, "nix")
	write := func(body string) {
		s := "#!/bin/sh\n{ for a in \"$@\"; do echo \"arg=$a\"; done; echo \"env=PATH=$PATH\"; PATH='" + os.Getenv("PATH") + "'; " +
			"env | grep -v '^PATH=' | sort | sed 's/^/env=/'; } > " + dir + "/log\n" + body + "\n"
		if err := os.WriteFile(bin, []byte(s), 0o700); err != nil { //nolint:gosec // an executable test script
			t.Fatal(err)
		}
	}
	e := &Evaluator{Nix: bin, Home: "/var/cache/e", Path: "/svc/bin", Timeout: 5 * time.Second}
	url := "git+file:///var/lib/strata-controller/repo.git?rev=" + strings.Repeat("a", 40)
	ctx := context.Background()
	write("echo '{}'")
	if res, err := e.EvalIR(ctx, url, "hv-01"); err != nil || res.Exit != 0 {
		t.Fatal(res, err)
	}
	inv := lastInvocation(t, dir)
	wantArgs := []string{
		"--extra-experimental-features", "nix-command flakes", "eval", "--json",
		"--offline", "--no-write-lock-file", "--quiet", "--option", "allow-import-from-derivation", "false",
		"--option", "pure-eval", "true", "--option", "substitute", "false",
		url + `#nixosConfigurations."hv-01".config.strata.ir`,
	}
	if !reflect.DeepEqual(inv.args, wantArgs) {
		t.Errorf("IR args %q", inv.args)
	}
	envHas := func(want ...string) {
		t.Helper()
		for _, w := range want {
			found := false
			for _, e := range inv.env {
				found = found || e == w
			}
			if !found {
				t.Errorf("env lacks %q: %q", w, inv.env)
			}
		}
		for _, e := range inv.env {
			if strings.HasPrefix(e, "NIX_CONFIG=") {
				t.Errorf("caller environment leaked: %q", e)
			}
		}
	}
	envHas("PATH=/svc/bin", "HOME=/var/cache/e", "XDG_CACHE_HOME=/var/cache/e/.cache", "LC_ALL=C")
	for _, e := range inv.env {
		if strings.HasPrefix(e, "NIX_REMOTE=") {
			t.Errorf("IR evaluation sets %s (it uses the default store)", e)
		}
	}
	if _, err := e.EvalSystem(ctx, url, "hv-01"); err != nil {
		t.Fatal(err)
	}
	inv = lastInvocation(t, dir)
	envHas("NIX_REMOTE=daemon")
	if inv.args[2] != "derivation" || inv.args[len(inv.args)-1] != url+`#nixosConfigurations."hv-01".config.system.build.toplevel` {
		t.Errorf("system args %q", inv.args)
	}
	for _, c := range []struct{ url, node string }{
		{url, `hv-01".x`},
		{url, ""},
		{"git+file:///r?rev=abc", "hv-01"},
		{"github:x/y", "hv-01"},
		{"git+file://relative?rev=" + strings.Repeat("a", 40), "hv-01"},
		{url + "&dir=x", "hv-01"},
		{"git+file:///r/../etc?rev=" + strings.Repeat("a", 40), "hv-01"},
		{"git+file:///r/./x?rev=" + strings.Repeat("a", 40), "hv-01"},
		{"git+file:///r?rev=" + strings.Repeat("a", 40) + "#x", "hv-01"},
	} {
		if _, err := e.EvalIR(ctx, c.url, c.node); !errors.Is(err, ErrEvalArgument) {
			t.Errorf("accepted %q %q: %v", c.url, c.node, err)
		}
	}
	write("echo 'error: x' >&2; exit 1")
	if res, err := e.EvalIR(ctx, url, "hv-01"); err != nil || res.Exit != 1 || !strings.Contains(string(res.Stderr), "error: x") {
		t.Errorf("failure: %+v %v", res, err)
	}
	if _, err := (&Evaluator{Nix: filepath.Join(dir, "absent"), Home: "/h"}).EvalIR(ctx, url, "hv-01"); !errors.Is(err, ErrStart) {
		t.Errorf("start failure: %v", err)
	}
}

// TestN48EvaluatorIdentity: the evaluator reports the executable it
// started, resolved once and executed by that exact path: a link
// retargeted between resolution and launch doesn't change what ran; a
// retargeted link is a different identity afterwards; a PATH lookup is
// resolved the same way; a missing client doesn't start.
func TestN48EvaluatorIdentity(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	dir := t.TempDir()
	mk := func(name, out string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+out+"\n"), 0o700); err != nil { //nolint:gosec // an executable test script
			t.Fatal(err)
		}
		return p
	}
	a, b := mk("a", "A"), mk("b", "B")
	link := filepath.Join(dir, "bin", "nix")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	retarget := func(to string) {
		_ = os.Remove(link)
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	retarget(a)
	url := "git+file:///r?rev=" + strings.Repeat("a", 40)
	ctx := context.Background()
	e := &Evaluator{Nix: link, Home: "/h", Timeout: 5 * time.Second}
	res, err := e.EvalIR(ctx, url, "hv-01")
	if err != nil || res.Client != a || string(res.Stdout) != "A\n" {
		t.Fatalf("resolved client: %q %q %v", res.Client, res.Stdout, err)
	}
	// Same path, other executable: another identity.
	retarget(b)
	if res, err := e.EvalIR(ctx, url, "hv-01"); err != nil || res.Client != b || string(res.Stdout) != "B\n" {
		t.Errorf("retargeted link: %q %q %v", res.Client, res.Stdout, err)
	}
	// Retargeted between resolution and launch: what ran is what was
	// resolved and reported.
	retarget(a)
	e.afterResolve = func() { retarget(b) }
	res, err = e.EvalIR(ctx, url, "hv-01")
	if err != nil || res.Client != a || string(res.Stdout) != "A\n" {
		t.Errorf("race: reported %q, ran %q, %v", res.Client, res.Stdout, err)
	}
	e.afterResolve = nil
	// A PATH lookup ("nix" by name) is resolved the same way.
	retarget(a)
	t.Setenv("PATH", filepath.Dir(link)+":"+os.Getenv("PATH"))
	if res, err := (&Evaluator{Home: "/h", Timeout: 5 * time.Second}).EvalIR(ctx, url, "hv-01"); err != nil || res.Client != a {
		t.Errorf("PATH lookup: %q %v", res.Client, err)
	}
	// A missing or dangling client doesn't start.
	retarget(filepath.Join(dir, "absent"))
	if _, err := e.EvalIR(ctx, url, "hv-01"); !errors.Is(err, ErrStart) {
		t.Errorf("dangling link: %v", err)
	}
}
