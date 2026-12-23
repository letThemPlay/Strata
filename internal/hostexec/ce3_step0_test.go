package hostexec

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// C-E3: what the production realization path commits when the
// controller's context is cancelled (its graceful shutdown) during an
// active build. Step 0 (diagnostic, before the fix) observed row 1
// UNCERTAIN evidence-incomplete [output.valid]: the cancelled context
// reached the validity check, nix-store never ran. The fix (executor.go:
// the post-exit checks on context.WithoutCancel, bounded by the runner's
// per-process timeout) gives row 3 UNCERTAIN monitor-interrupted when the
// checks complete, and keeps row 1 (never SUCCEEDED) when they time out
// or fail. The Step 0 harness is kept; its pinned pre-fix result is now
// what the negative control NC-1 (the cancelled context passed to
// CheckValidity again) reproduces.
//
// Real: the Executor (Realize: the shutdown kill, the stream drain,
// CLIENT_EXIT, the monitor status, MONITOR, the window, the output and
// build-root checks, evidence, EVIDENCE, TERMINAL, STATE, the root
// release decision), the monitor, the journal, the evidence encoder and
// writer, the decoder, Classify, hostroots admission. The output validity
// check (§2 T5/SC9, `Output.Valid`) goes through the production adapter
// RunnerNix and nixexec.Runner (CheckValidity → run → execSpec →
// exec.CommandContext, with the runner's timeout); only the `nix` /
// `nix-store` binaries are a test script, which logs each invocation and
// answers per a mode file (valid, invalid, fail, hang).
//
// Doubles: the build client process (scripted stream, exit), the observer,
// the attestation, Client (the plan's client identity; the production
// runner's own client check is made before the build, as the production
// preconditions make it on the same runner) and the roots. The roots
// double's CompleteBuildRoot records the context it is given and, for a
// present link, makes Manager.Verify's two Nix calls (validity, roots
// query) through the same real Runner and context: a failure of either is
// (false, nil) with nothing journaled (the intent unresolved), as
// hostroots.Manager.CompleteBuildRoot returns; an absent link journals
// ROOT_FAILED not-created without any Nix call, as the Manager does. The
// Manager itself is exercised with the same contexts in hostroots
// (TestCE3CompleteBuildRootDetached).

// ce3Nix: Client and Start from the scripted fake; CheckValidity through
// the production RunnerNix and nixexec.Runner. It records the context's
// state when CheckValidity is called (observation only).
type ce3Nix struct {
	fake *fakeNix
	real RunnerNix

	mu          sync.Mutex
	validityCtx []error // ctx.Err() at each CheckValidity call
	validityErr []error // CheckValidity's error
	validityRes []string
}

func (n *ce3Nix) Client(ctx context.Context) (string, string, error) { return n.fake.Client(ctx) }
func (n *ce3Nix) Start(ctx context.Context, req nixexec.RealizeRequest) (Process, error) {
	return n.fake.Start(ctx, req)
}

func (n *ce3Nix) CheckValidity(ctx context.Context, path string) (bool, error) {
	ok, err := n.real.CheckValidity(ctx, path)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.validityCtx = append(n.validityCtx, ctx.Err())
	n.validityErr = append(n.validityErr, err)
	res := "valid"
	switch {
	case err != nil:
		res = "error: " + err.Error()
	case !ok:
		res = "invalid"
	}
	n.validityRes = append(n.validityRes, res)
	return ok, err
}

// ce3Roots: fakeRoots, with a context-observing CompleteBuildRoot whose
// verification runs through the real Runner (see above).
type ce3Roots struct {
	*fakeRoots
	runner      *nixexec.Runner
	linkExists  bool
	completeCtx []error
}

func (r *ce3Roots) CompleteBuildRoot(ctx context.Context, j *buildjournal.Journal, path string) (bool, error) {
	r.completeCtx = append(r.completeCtx, ctx.Err())
	link := hostbuild.BuildRootLink(filepath.Base(j.Dir()))
	if !r.linkExists {
		// hostroots: an absent link is ROOT_FAILED not-created, before
		// and independently of any verification (no context used).
		_, err := j.Append("ROOT_FAILED", "root", 0, map[string]any{"link": link, "reason": hostroots.ReasonNotCreated})
		return false, err
	}
	// hostroots.Manager.Verify's Nix calls, on this context: validity,
	// then the roots query naming the link once. Any failure: (false,
	// nil), nothing journaled, the intent unresolved and preserved.
	if ok, err := r.runner.CheckValidity(ctx, path); err != nil || !ok {
		return false, nil
	}
	lines, err := r.runner.QueryRoots(ctx, path)
	if err != nil {
		return false, nil //nolint:nilerr // as the Manager: unresolved, never assumed a root
	}
	n := 0
	for _, l := range lines {
		if l.Link == link && l.Path == path {
			n++
		}
	}
	if n != 1 {
		return false, nil
	}
	_, err = j.Append("ROOT_CREATED", "root", 0, map[string]any{"link": link, "path": path, "recovered": false})
	return err == nil, err
}

// ce3Script writes a `nix` script and its `nix-store` sibling: `nix
// --version` prints 2.35.6; `nix-store` logs its arguments, then answers
// per the mode file of its operation (validity, query): "" exit 0 (the
// roots query prints the roots file), "invalid" Nix's refusal, "fail"
// exit 3, "hang" blocks on a FIFO no one writes (until the runner kills
// it). Shell builtins only (the runner's PATH is fixed). It returns the
// binary, the log and the directory of the mode files.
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
		"  fail) exit 3 ;;\n" +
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

func ce3Mode(t *testing.T, dir, op, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, op), []byte(mode+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func ce3Invocations(t *testing.T, log string) []string {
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

type ce3Result struct {
	got     hostbuild.Classification
	c       mon2Committed
	nix     *ce3Nix
	rts     *ce3Roots
	log     []string
	env     *env
	adm     hostbuild.Admission
	tail    []string      // record types from CLIENT_EXIT on
	elapsed time.Duration // from the cancellation to Realize's return
}

// ce3Opts: the build-root link, the script's modes, the runner's timeout.
type ce3Opts struct {
	linkExists      bool
	validity, query string
	timeout         time.Duration
}

// ce3Bound is the test's own limit on Realize after the cancellation: the
// post-exit checks must end by the runner's timeout, far below it.
const ce3Bound = 20 * time.Second

// ce3Shutdown runs one realization and cancels the controller's context
// (the production shutdown path, buildctl: the controller's base context
// passed to Realize) while the build is active: after the missing list
// and the start of the approved build, before its stop. The client's
// stream ends (EOF) only once Realize has killed it.
func ce3Shutdown(t *testing.T, o ce3Opts) ce3Result {
	t.Helper()
	bin, log, dir := ce3Script(t)
	realBin, err := filepath.EvalSymlinks(bin)
	if err != nil {
		t.Fatal(err)
	}
	runner := &nixexec.Runner{
		Nix: bin, Home: t.TempDir(), Gate: &nixexec.Gate{},
		Clients: []nixexec.VerifiedClient{{Version: "2.35.6", Binary: realBin}},
		Timeout: o.timeout,
	}
	// The runner's client check (guard 6) is made once; production makes
	// it before the build (preconditions, the planner), never under the
	// shutdown's cancelled context.
	if _, _, err := runner.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The boundary works on a live context: it runs nix-store.
	if ok, err := runner.CheckValidity(context.Background(), topOut); !ok || err != nil {
		t.Fatalf("live CheckValidity: %v %v", ok, err)
	}
	if got := ce3Invocations(t, log); len(got) != 1 || got[0] != "--check-validity "+topOut {
		t.Fatalf("live CheckValidity ran %q", got)
	}
	_ = os.Remove(log)
	ce3Mode(t, dir, "validity", o.validity)
	ce3Mode(t, dir, "query", o.query)
	roots := hostbuild.BuildRootLink(buildX) + " -> " + topOut + "\n"
	if err := os.WriteFile(filepath.Join(dir, "roots"), []byte(roots), 0o600); err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	e := newEnv(t, "", 0)
	e.nix.proc.stream = pr
	nix := &ce3Nix{fake: e.nix, real: RunnerNix{Runner: runner}}
	rts := &ce3Roots{fakeRoots: e.roots, runner: runner, linkExists: o.linkExists}
	e.x.Nix, e.x.Roots, e.x.Gate = nix, rts, runner.Gate // one nixGate, as in production
	if !o.linkExists {
		e.x.Readlink = func(string) (string, error) { return "", os.ErrNotExist }
	}
	active := strings.SplitAfter(buildStream(topDrv), "\n")
	active = active[:len(active)-3] // without the build's stop and the top activity's stop
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelledAt time.Time
	var atMu sync.Mutex
	e.nix.proc.onRelease = func() {
		go func() {
			_, _ = pw.Write([]byte(strings.Join(active, "")))
			atMu.Lock()
			cancelledAt = time.Now()
			atMu.Unlock()
			cancel() // the controller's shutdown
			for range 2000 {
				e.nix.proc.mu.Lock()
				k := e.nix.proc.killed
				e.nix.proc.mu.Unlock()
				if k > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			_ = pw.Close() // the killed client's stderr ends
		}()
	}
	type res struct {
		c   hostbuild.Classification
		err error
	}
	done := make(chan res, 1)
	go func() {
		c, err := e.x.Realize(ctx, e.j, e.plan)
		done <- res{c, err}
	}()
	var got hostbuild.Classification
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Realize: %v (records %v)", r.err, types(e.j))
		}
		got = r.c
	case <-time.After(ce3Bound):
		t.Fatalf("Realize did not return within %s of the shutdown: a post-exit check is unbounded (nix-store runs %q)", ce3Bound, ce3Invocations(t, log))
	}
	atMu.Lock()
	elapsed := time.Since(cancelledAt)
	atMu.Unlock()
	c := mon2ReadCommitted(t, e.j)
	adm, err := (&hostroots.Manager{StateDir: t.TempDir()}).Admission([]*buildjournal.Journal{e.j})
	if err != nil {
		t.Fatal(err)
	}
	return ce3Result{
		got: got, c: c, nix: nix, rts: rts, log: ce3Invocations(t, log), env: e, adm: adm,
		tail: after(e.j, "CLIENT_EXIT"), elapsed: elapsed,
	}
}

// ce3Common: what holds for every shutdown outcome: the shutdown reached
// the client and the monitor; the post-exit checks ran on a context the
// shutdown doesn't cancel and that is not unbounded by a deadline of its
// own (the runner bounds each process: TestCE3ShutdownAcceptance B); TERMINAL = Classify(committed
// evidence) = Realize's result, UNCERTAIN, never SUCCEEDED; the MONITOR
// events; no root released; admission blocked by this build.
func ce3Common(t *testing.T, r ce3Result) {
	t.Helper()
	ev := r.c.ev
	t.Logf("OBSERVED: Realize %+v; Classify(committed evidence) %+v; TERMINAL %v; monitor.status %q; killReason %q; output.valid %v; root.verified %v; validity ctx %v %q; nix-store runs %q; CompleteBuildRoot ctx %v; records %v; admission %+v; %s after the shutdown",
		r.got, r.c.class, r.c.terminal.Payload, ev.Monitor.Status, ev.KillReason, ev.Output.Valid, ev.Root.Verified,
		r.nix.validityCtx, r.nix.validityRes, r.log, r.rts.completeCtx, r.tail, r.adm, r.elapsed)
	if ev.KillReason != "shutdown" || r.env.nix.proc.killed == 0 {
		t.Errorf("killReason %q, kills %d", ev.KillReason, r.env.nix.proc.killed)
	}
	if ev.Monitor.Status != hostbuild.MonitorInterrupted {
		t.Errorf("monitor.status %q", ev.Monitor.Status)
	}
	// The post-exit checks: not cancelled by the shutdown.
	if len(r.nix.validityCtx) != 1 || r.nix.validityCtx[0] != nil {
		t.Errorf("CheckValidity context %v, want live (not cancelled)", r.nix.validityCtx)
	}
	if len(r.rts.completeCtx) != 1 || r.rts.completeCtx[0] != nil {
		t.Errorf("CompleteBuildRoot context %v, want live (not cancelled)", r.rts.completeCtx)
	}
	if ts, to := r.c.terminal.Str("state"), r.c.terminal.Str("outcome"); ts != r.c.class.State || to != r.c.class.Outcome {
		t.Errorf("TERMINAL {%s %s}, Classify(committed evidence) {%s %s}", ts, to, r.c.class.State, r.c.class.Outcome)
	}
	if !reflect.DeepEqual(r.got, r.c.class) {
		t.Errorf("Realize %+v, Classify(committed evidence) %+v", r.got, r.c.class)
	}
	if r.c.class.State != hostbuild.StateUncertain {
		t.Errorf("%+v, want UNCERTAIN (never SUCCEEDED)", r.c.class)
	}
	if ev := mon2Events(r.c); !reflect.DeepEqual(ev, []string{"realization kill: shutdown", "realization final: interrupted "}) {
		t.Errorf("MONITOR events %q", ev)
	}
	if len(r.env.roots.released) != 0 {
		t.Errorf("roots released %v", r.env.roots.released)
	}
	if r.adm.State != hostbuild.AdmissionBlocked || r.adm.BlockingBuild != buildX {
		t.Errorf("admission %+v", r.adm)
	}
}

var (
	ce3Row3 = hostbuild.Classification{State: hostbuild.StateUncertain, Outcome: "monitor-interrupted", Row: 3}
	ce3Row1 = hostbuild.Classification{State: hostbuild.StateUncertain, Outcome: hostbuild.OutcomeEvidenceIncomplete, Row: 1, Reasons: []string{"output.valid"}}
)

func ce3Tail(rootRecord string) []string {
	t := []string{"CLIENT_EXIT", "MONITOR", "MONITOR"}
	if rootRecord != "" {
		t = append(t, rootRecord)
	}
	return append(t, "EVIDENCE", "TERMINAL", "STATE")
}

// TestCE3Step0ShutdownDiagnostic: the Step 0 scenario (a controller
// shutdown during an active build, the script answering valid), kept with
// its assertions; its pinned Step 0 observation (validity on the cancelled
// context, nix-store not run, output.valid absent, row 1) is replaced by
// the result of the fix: the checks run on a live context, nix-store runs,
// output.valid is recorded and Classify is row 3. That Step 0 observation
// is still asserted where it now belongs: a check that times out or fails
// (TestCE3ShutdownAcceptance B), and the negative control NC-1.
func TestCE3Step0ShutdownDiagnostic(t *testing.T) {
	for _, linkExists := range []bool{false, true} {
		name := "build-root link absent"
		if linkExists {
			name = "build-root link present"
		}
		t.Run(name, func(t *testing.T) {
			r := ce3Shutdown(t, ce3Opts{linkExists: linkExists})
			ev := r.c.ev
			ce3Common(t, r)

			// After the fix: the validity check ran (nix-store), on the
			// live context, and is recorded.
			if len(r.nix.validityErr) != 1 || r.nix.validityErr[0] != nil {
				t.Errorf("CheckValidity error %v, want none", r.nix.validityErr)
			}
			wantLog := []string{"--check-validity " + topOut}
			if linkExists {
				wantLog = append(wantLog, "--check-validity "+topOut, "--query --roots "+topOut)
			}
			if !reflect.DeepEqual(r.log, wantLog) {
				t.Errorf("nix-store runs %q, want %q", r.log, wantLog)
			}
			if ev.Output.Valid == nil || !*ev.Output.Valid {
				t.Errorf("output.valid %v, want recorded true (the script's answer)", ev.Output.Valid)
			}
			if ev.Root.Verified == nil || *ev.Root.Verified != linkExists {
				t.Errorf("root.verified %v, want recorded %v", deref(ev.Root.Verified), linkExists)
			}
			if !reflect.DeepEqual(r.c.class, ce3Row3) {
				t.Errorf("Classify(committed evidence) %+v, want %+v", r.c.class, ce3Row3)
			}
			wantTail := ce3Tail("ROOT_FAILED")
			if linkExists {
				wantTail = ce3Tail("ROOT_CREATED")
			}
			if !reflect.DeepEqual(r.tail, wantTail) {
				t.Errorf("records from CLIENT_EXIT %v, want %v", r.tail, wantTail)
			}

			// Counterfactual (the classifier only, on a copy of the
			// committed evidence), as in Step 0: with output.valid
			// recorded, false or true, row 3; without it, row 1.
			for _, v := range []bool{false, true} {
				cf := ev
				out := *ev.Output
				out.Valid = &v
				cf.Output = &out
				if c := hostbuild.Classify(cf); !reflect.DeepEqual(c, ce3Row3) {
					t.Errorf("counterfactual output.valid=%v: %+v, want row 3 monitor-interrupted", v, c)
				}
			}
			cf := ev
			out := *ev.Output
			out.Valid = nil
			cf.Output = &out
			if c := hostbuild.Classify(cf); !reflect.DeepEqual(c, ce3Row1) {
				t.Errorf("counterfactual output.valid absent: %+v, want %+v (Step 0's row)", c, ce3Row1)
			}
		})
	}
}

// TestCE3ShutdownAcceptance: C-E3 at unit level. A: the post-exit checks
// complete after the shutdown → row 3 UNCERTAIN monitor-interrupted. B:
// a check times out (the runner's enforced timeout, here 300 ms) or fails
// → output.valid / root.verified not recorded as verified, row 1 or 3,
// UNCERTAIN, never SUCCEEDED; the build-root intent unresolved; nothing
// released; admission blocked. Every case ends well within ce3Bound.
func TestCE3ShutdownAcceptance(t *testing.T) {
	const timeout = 300 * time.Millisecond
	cases := []struct {
		name     string
		o        ce3Opts
		want     hostbuild.Classification
		valid    *bool  // output.valid recorded
		verified *bool  // root.verified recorded
		rootRec  string // the build-root record ("": none, the intent unresolved)
		validErr error  // CheckValidity's error (errors.Is)
		timedOut bool   // CheckValidity's error is the runner's timeout
		runs     []string
	}{
		{
			name: "A1 validity completes: output not valid, link absent (the killed build)",
			o:    ce3Opts{validity: "invalid"}, want: ce3Row3,
			valid: ptr(false), verified: ptr(false), rootRec: "ROOT_FAILED",
			runs: []string{"--check-validity " + topOut},
		},
		{
			name: "A2 validity completes: output valid, link present and verified",
			o:    ce3Opts{linkExists: true}, want: ce3Row3,
			valid: ptr(true), verified: ptr(true), rootRec: "ROOT_CREATED",
			runs: []string{"--check-validity " + topOut, "--check-validity " + topOut, "--query --roots " + topOut},
		},
		{
			name: "B1 validity times out, link absent",
			o:    ce3Opts{validity: "hang", timeout: timeout}, want: ce3Row1,
			valid: nil, verified: ptr(false), rootRec: "ROOT_FAILED", validErr: nixexec.ErrIncomplete, timedOut: true,
			runs: []string{"--check-validity " + topOut},
		},
		{
			name: "B2 validity times out, link present: verification times out too",
			o:    ce3Opts{linkExists: true, validity: "hang", timeout: timeout}, want: ce3Row1,
			valid: nil, verified: ptr(false), rootRec: "", validErr: nixexec.ErrIncomplete, timedOut: true,
			runs: []string{"--check-validity " + topOut, "--check-validity " + topOut},
		},
		{
			name: "B3 validity fails (nix-store exit 3), link present",
			o:    ce3Opts{linkExists: true, validity: "fail"}, want: ce3Row1,
			valid: nil, verified: ptr(false), rootRec: "", validErr: errors.New("exited 3"),
			runs: []string{"--check-validity " + topOut, "--check-validity " + topOut},
		},
		{
			name: "B4 validity completes, the roots query times out, link present",
			o:    ce3Opts{linkExists: true, query: "hang", timeout: timeout}, want: ce3Row3,
			valid: ptr(true), verified: ptr(false), rootRec: "",
			runs: []string{"--check-validity " + topOut, "--check-validity " + topOut, "--query --roots " + topOut},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ce3Shutdown(t, tc.o)
			ev := r.c.ev
			ce3Common(t, r)
			if !reflect.DeepEqual(r.c.class, tc.want) {
				t.Errorf("Classify(committed evidence) %+v, want %+v", r.c.class, tc.want)
			}
			if !reflect.DeepEqual(ev.Output.Valid, tc.valid) {
				t.Errorf("output.valid %v, want %v", deref(ev.Output.Valid), deref(tc.valid))
			}
			if !reflect.DeepEqual(ev.Root.Verified, tc.verified) {
				t.Errorf("root.verified %v, want %v", deref(ev.Root.Verified), deref(tc.verified))
			}
			if !reflect.DeepEqual(r.tail, ce3Tail(tc.rootRec)) {
				t.Errorf("records from CLIENT_EXIT %v, want %v", r.tail, ce3Tail(tc.rootRec))
			}
			if !reflect.DeepEqual(r.log, tc.runs) {
				t.Errorf("nix-store runs %q, want %q", r.log, tc.runs)
			}
			verr := r.nix.validityErr[0]
			switch {
			case tc.validErr == nil && verr != nil:
				t.Errorf("CheckValidity error %v", verr)
			case tc.validErr != nil && verr == nil:
				t.Errorf("CheckValidity succeeded, want %v", tc.validErr)
			case errors.Is(tc.validErr, nixexec.ErrIncomplete) && !errors.Is(verr, nixexec.ErrIncomplete):
				t.Errorf("CheckValidity error %v, want nixexec.ErrIncomplete", verr)
			case tc.validErr != nil && !errors.Is(tc.validErr, nixexec.ErrIncomplete) && !strings.Contains(verr.Error(), tc.validErr.Error()):
				t.Errorf("CheckValidity error %v, want %v", verr, tc.validErr)
			}
			if tc.timedOut && (errors.Is(verr, context.Canceled) || !strings.Contains(verr.Error(), "timed out after "+timeout.String())) {
				t.Errorf("CheckValidity error %v, want the runner's timeout (%s), not a cancellation", verr, timeout)
			}
			// No release, no success record of the root unless verified.
			for _, typ := range r.tail {
				if typ == "ROOTS_RELEASE_INTENT" || typ == "ROOTS_RELEASED" || (typ == "ROOT_CREATED" && tc.rootRec != "ROOT_CREATED") {
					t.Errorf("record %s after an unverified or UNCERTAIN outcome: %v", typ, r.tail)
				}
			}
			// The bound: each hanging process ends at the runner's
			// timeout (plus the kill), far within ce3Bound.
			if hangs := len(tc.runs); tc.o.timeout != 0 && r.elapsed > time.Duration(hangs)*(timeout+5*time.Second) {
				t.Errorf("Realize took %s after the shutdown", r.elapsed)
			}
		})
	}
}

func ptr(b bool) *bool { return &b }

func deref(b *bool) any {
	if b == nil {
		return "<absent>"
	}
	return *b
}
