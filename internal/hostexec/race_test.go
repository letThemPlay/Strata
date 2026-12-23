package hostexec

import (
	"context"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// S8 follow-up (investigation, not an acceptance check): the graceful
// shutdown / client-exit race. The controller unit had no KillMode
// (control-group), so systemd's stop SIGTERMed every process of the
// unit's cgroup: the controller (whose signal context is then cancelled)
// and the nix-store client, which handles SIGTERM itself and exits with
// status 1. (Fixed by KillMode=mixed: the stop's SIGTERM reaches the
// controller only; TestShutdownRaceMixedLifecycle. Cases B2 and C still
// model a client that exits by itself, which the executor, unchanged,
// attributes as before.) Realize
// learns of the shutdown only through its watcher goroutine (select on
// ctx.Done / stop); it snapshots killReason and the shutdown flag under
// killMu after proc.Wait returns and close(stop). Nothing orders the
// watcher's ctx.Done case before that snapshot when the client has exited
// on its own.
//
// Real: the Executor, the monitor, the journal, the evidence writer, the
// decoder (mon2ReadCommitted: the file's SHA-256 against EVIDENCE, then
// DecodeEvidence), Classify, the terminal root-release decision, hostroots
// admission. Doubles: the client process (raceProc: its stream, its exit,
// decided before any kill, i.e. the client exited by itself), the
// observer, the attestation, the roots, CheckValidity (fakeNix).
//
// The orderings are made with barriers, never sleeps:
//   - before the client's exit: cancel, then wait for the watcher's Kill,
//     then end the stream (Case A);
//   - inside Wait (the client has exited, the stream is at EOF): cancel,
//     and either wait for the watcher's Kill (the shutdown observed first)
//     or return at once (simultaneous);
//   - at the stream's EOF: cancel, then end the stream at once;
//   - during the drain (io.Pipe: a Write returns once read): cancel, then
//     wait for the Kill or not, then the rest of the buffered output;
//   - after the completion path is selected: in the post-exit attestation
//     read, which Realize makes after the snapshot, CLIENT_EXIT and the
//     MONITOR records (the journal's last record is MONITOR "final: …").
//
// Production exposes no point between "the client has exited" and the
// snapshot at which a test can make the watcher run or not run: that is
// goroutine scheduling. The simultaneous cases therefore repeat and count
// both outcomes; each outcome is also produced deterministically (the Kill
// barrier, the post-selection cancel) and checked in full.

// raceProc is a build client whose exit is fixed before any kill (an
// already exited client: Kill is os.Process.Kill's ErrProcessDone, which
// nixexec.BuildProcess.Kill swallows; here a no-op that is counted).
type raceProc struct {
	stream io.Reader
	exit   nixexec.Exit
	onWait func()

	mu         sync.Mutex
	kills      int
	killsAfter int // Kill calls after Wait returned (the client reaped)
	waited     bool
	killed     chan struct{}
	once       sync.Once
}

func newRaceProc(stream io.Reader, exit nixexec.Exit) *raceProc {
	return &raceProc{stream: stream, exit: exit, killed: make(chan struct{})}
}

func (p *raceProc) Identity() nixexec.ProcessIdentity {
	return nixexec.ProcessIdentity{PID: 4242, StartTicks: 12413, BootID: "boot-1"}
}
func (p *raceProc) Stream() io.Reader { return p.stream }
func (p *raceProc) Release() error    { return nil }
func (p *raceProc) Abort()            {}
func (p *raceProc) Kill() error {
	p.mu.Lock()
	p.kills++
	if p.waited {
		p.killsAfter++
	}
	p.mu.Unlock()
	p.once.Do(func() { close(p.killed) })
	return nil
}

func (p *raceProc) Wait() (nixexec.Exit, error) {
	if p.onWait != nil {
		p.onWait()
	}
	p.mu.Lock()
	p.waited = true
	p.mu.Unlock()
	return p.exit, nil
}

func (p *raceProc) counts() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kills, p.killsAfter
}

// awaitKill: the barrier "the watcher has selected ctx.Done and killed".
func (p *raceProc) awaitKill(t *testing.T) {
	select {
	case <-p.killed:
	case <-time.After(ce3Bound):
		t.Errorf("the watcher did not kill within %s of the cancellation", ce3Bound)
	}
}

type raceNix struct {
	*fakeNix
	proc Process
}

func (n *raceNix) Start(context.Context, nixexec.RealizeRequest) (Process, error) { return n.proc, nil }

// raceClient: what the client did by itself (before any controller kill).
type raceClient int

const (
	clientTerminated raceClient = iota // SIGTERM from systemd: status 1, the build unfinished
	clientSucceeded                    // exited 0 with the build complete
	clientKilled                       // killed by the controller (Case A): no exit of its own
)

var (
	activeStream = func() string {
		s := strings.SplitAfter(buildStream(topDrv), "\n")
		return strings.Join(s[:len(s)-3], "") // the build started, not stopped
	}()
	tailStream = func() string { // the stops a client emits as it unwinds
		s := strings.SplitAfter(buildStream(topDrv), "\n")
		return strings.Join(s[len(s)-3:], "")
	}()
)

type raceOpts struct {
	client raceClient
	valid  bool // the post-exit validity check's answer
	// drive writes the stream and must close pw; cancel is the
	// controller's shutdown.
	drive func(t *testing.T, pw *io.PipeWriter, cancel func(), p *raceProc)
	// onWait runs inside Wait (the client has exited, the stream at EOF).
	onWait func(t *testing.T, cancel func(), p *raceProc)
	// postSelect cancels in the post-exit attestation read.
	postSelect bool
}

type raceResult struct {
	got        hostbuild.Classification
	c          mon2Committed
	clientExit string
	events     []string
	released   [][]string
	adm        hostbuild.Admission
	tail       []string
	kills      int
	killsAfter int
	o          raceOpts
}

func raceRun(t *testing.T, o raceOpts) raceResult {
	t.Helper()
	pr, pw := io.Pipe()
	e := newEnv(t, "", 0)
	var exit nixexec.Exit
	switch o.client {
	case clientTerminated:
		c := 1
		exit = nixexec.Exit{Code: &c}
		e.roots.verified = false
		e.x.Readlink = func(string) (string, error) { return "", os.ErrNotExist }
	case clientSucceeded:
		c := 0
		exit = nixexec.Exit{Code: &c, Stdout: []byte(hostbuild.BuildRootLink(buildX) + "\n")}
	case clientKilled:
		exit = nixexec.Exit{Signal: "killed"}
		e.roots.verified = false
		e.x.Readlink = func(string) (string, error) { return "", os.ErrNotExist }
	}
	e.nix.valid = o.valid
	p := newRaceProc(pr, exit)
	e.x.Nix = &raceNix{fakeNix: e.nix, proc: p}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if o.onWait != nil {
		p.onWait = func() { o.onWait(t, cancel, p) }
	}
	if o.postSelect {
		inner := e.x.Attestation
		e.x.Attestation = func() (Attested, error) {
			recs := e.j.Records()
			if last := recs[len(recs)-1]; last.Type == "MONITOR" && strings.HasPrefix(last.Str("event"), "final: ") {
				cancel() // the completion path is selected: snapshot, CLIENT_EXIT, MONITOR committed
			}
			return inner()
		}
	}
	go o.drive(t, pw, cancel, p)

	type res struct {
		c   hostbuild.Classification
		err error
	}
	done := make(chan res, 1)
	go func() {
		c, err := e.x.Realize(ctx, e.j, e.plan)
		done <- res{c, err}
	}()
	var r raceResult
	select {
	case x := <-done:
		if x.err != nil {
			t.Fatalf("Realize: %v (records %v)", x.err, types(e.j))
		}
		r.got = x.c
	case <-time.After(ce3Bound):
		t.Fatalf("Realize did not return within %s", ce3Bound)
	}
	r.o = o
	r.c = mon2ReadCommitted(t, e.j)
	r.events = mon2Events(r.c)
	for _, rec := range e.j.Records() {
		if rec.Type == "CLIENT_EXIT" {
			r.clientExit = fmt.Sprint(rec.Payload)
		}
	}
	r.released = e.roots.released
	var err error
	if r.adm, err = (&hostroots.Manager{StateDir: t.TempDir()}).Admission([]*buildjournal.Journal{e.j}); err != nil {
		t.Fatal(err)
	}
	r.tail = after(e.j, "CLIENT_EXIT")
	r.kills, r.killsAfter = p.counts()
	return r
}

// raceOrdinary is what the committed evidence classifies as when no
// shutdown was recorded: the client's own exit, the stream complete.
func raceOrdinary(o raceOpts) (hostbuild.Classification, [][]string) {
	switch {
	case o.client == clientSucceeded && o.valid:
		return hostbuild.Classification{State: hostbuild.StateSucceeded, Outcome: hostbuild.OutcomeBuilt, Row: 5},
			[][]string{{hostroots.KindInput}}
	case o.valid:
		return hostbuild.Classification{State: hostbuild.StateUncertain, Outcome: hostbuild.OutcomeCompletionNotObserved, Row: 6}, nil
	default:
		return hostbuild.Classification{State: hostbuild.StateFailed, Outcome: hostbuild.OutcomeBuildFailed, Row: 10},
			[][]string{{hostroots.KindInput, hostroots.KindBuild}}
	}
}

var raceRow3 = hostbuild.Classification{State: hostbuild.StateUncertain, Outcome: "monitor-interrupted", Row: 3}

func wantClientExit(c raceClient) string {
	switch c {
	case clientTerminated:
		return "map[status:1]"
	case clientSucceeded:
		return "map[status:0]"
	}
	return "map[signal:killed]"
}

// raceCheck: the invariants of every outcome, from the committed records
// and evidence only. It returns whether the shutdown was recorded.
func raceCheck(t *testing.T, r raceResult) bool {
	t.Helper()
	ev := r.c.ev
	if ts, to := r.c.terminal.Str("state"), r.c.terminal.Str("outcome"); ts != r.c.class.State || to != r.c.class.Outcome {
		t.Errorf("TERMINAL {%s %s}, Classify(committed evidence) {%s %s}", ts, to, r.c.class.State, r.c.class.Outcome)
	}
	if !reflect.DeepEqual(r.got, r.c.class) {
		t.Errorf("Realize %+v, Classify(committed evidence) %+v", r.got, r.c.class)
	}
	if r.clientExit != wantClientExit(r.o.client) {
		t.Errorf("CLIENT_EXIT %s, want %s (the client's own exit)", r.clientExit, wantClientExit(r.o.client))
	}
	brief := func(c hostbuild.Classification) hostbuild.Classification {
		return hostbuild.Classification{State: c.State, Outcome: c.Outcome, Row: c.Row}
	}
	switch ev.KillReason {
	case "shutdown":
		if ev.Monitor.Status != hostbuild.MonitorInterrupted {
			t.Errorf("shutdown recorded, monitor.status %q", ev.Monitor.Status)
		}
		if !reflect.DeepEqual(r.events, []string{"realization kill: shutdown", "realization final: interrupted "}) {
			t.Errorf("shutdown recorded, MONITOR events %q", r.events)
		}
		if !reflect.DeepEqual(r.c.class, raceRow3) {
			t.Errorf("shutdown recorded, Classify %+v, want %+v", r.c.class, raceRow3)
		}
		if len(r.released) != 0 {
			t.Errorf("shutdown recorded (UNCERTAIN), roots released %v", r.released)
		}
		if r.adm.State != hostbuild.AdmissionBlocked || r.adm.BlockingBuild != buildX {
			t.Errorf("shutdown recorded (UNCERTAIN), admission %+v", r.adm)
		}
		return true
	case "":
		if r.o.client == clientKilled {
			t.Errorf("the controller killed the client, no kill reason recorded")
		}
		if ev.Monitor.Status != hostbuild.MonitorComplete {
			t.Errorf("no shutdown recorded, monitor.status %q", ev.Monitor.Status)
		}
		if !reflect.DeepEqual(r.events, []string{"realization final: complete "}) {
			t.Errorf("no shutdown recorded, MONITOR events %q", r.events)
		}
		want, rel := raceOrdinary(r.o)
		if !reflect.DeepEqual(brief(r.c.class), want) {
			t.Errorf("no shutdown recorded, Classify %+v, want %+v", r.c.class, want)
		}
		if !reflect.DeepEqual(r.released, rel) {
			t.Errorf("no shutdown recorded (%s), roots released %v, want %v", r.c.class.State, r.released, rel)
		}
		wantAdm := hostbuild.AdmissionOpen
		if r.c.class.State == hostbuild.StateUncertain {
			wantAdm = hostbuild.AdmissionBlocked
		}
		if r.adm.State != wantAdm {
			t.Errorf("no shutdown recorded (%s), admission %+v", r.c.class.State, r.adm)
		}
		return false
	default:
		t.Errorf("killReason %q", ev.KillReason)
		return false
	}
}

func raceSuccessHolds(t *testing.T, r raceResult) {
	t.Helper()
	ev := r.c.ev
	if r.c.class.State != hostbuild.StateSucceeded {
		return
	}
	// SUCCEEDED only with the real success criteria in the evidence.
	if ev.KillReason != "" || ev.Monitor.Status != hostbuild.MonitorComplete || ev.Client.T1.Exit == nil ||
		ev.Client.T1.Exit.Code == nil || *ev.Client.T1.Exit.Code != 0 || ev.Output.Valid == nil || !*ev.Output.Valid ||
		ev.Root.Verified == nil || !*ev.Root.Verified || *ev.Monitor.UnbalancedStarts != 0 {
		t.Errorf("SUCCEEDED without its criteria: %+v", ev)
	}
}

func raceLog(t *testing.T, r raceResult) {
	t.Helper()
	ev := r.c.ev
	t.Logf("OBSERVED: CLIENT_EXIT %s; killReason %q; monitor.status %q; MONITOR %q; Classify %+v; TERMINAL %v; released %v; admission %+v; kills %d (after Wait %d); records %v",
		r.clientExit, ev.KillReason, ev.Monitor.Status, r.events, r.c.class, r.c.terminal.Payload, r.released, r.adm, r.kills, r.killsAfter, r.tail)
}

// Drivers.

func driveThenClose(stream string) func(*testing.T, *io.PipeWriter, func(), *raceProc) {
	return func(_ *testing.T, pw *io.PipeWriter, _ func(), _ *raceProc) {
		_, _ = pw.Write([]byte(stream))
		_ = pw.Close()
	}
}

func streamFor(c raceClient) string {
	if c == clientSucceeded {
		return buildStream(topDrv)
	}
	return activeStream
}

// TestShutdownRaceCaseA: the cancellation is observed before the client
// exits (the controller's kill ends it): the existing shutdown path.
func TestShutdownRaceCaseA(t *testing.T) {
	r := raceRun(t, raceOpts{client: clientKilled, drive: func(t *testing.T, pw *io.PipeWriter, cancel func(), p *raceProc) {
		_, _ = pw.Write([]byte(activeStream))
		cancel()
		p.awaitKill(t)
		_ = pw.Close() // the killed client's stderr ends
	}})
	raceLog(t, r)
	if !raceCheck(t, r) {
		t.Errorf("Case A: the shutdown was not recorded")
	}
	if r.kills != 1 || r.killsAfter != 0 {
		t.Errorf("kills %d (after Wait %d), want 1 before Wait", r.kills, r.killsAfter)
	}
}

// TestShutdownRaceCaseB: the client exits by itself first (the stream at
// EOF, its exit status decided) while the controller's context is live.
//
// B1: the cancellation arrives before Wait returns and the watcher runs
// before Realize goes on (the Kill barrier): the shutdown is recorded,
// although the client's exit was its own (CLIENT_EXIT status, kill reason
// shutdown, row 3) — the VM's C-E3 (b) run 3 shape.
//
// B2: the cancellation arrives after the completion path was selected:
// Realize does not notice it; the evidence is the client's own exit, the
// ordinary classification. This is also exactly the evidence of the
// simultaneous case's lost outcome (Case C).
func TestShutdownRaceCaseB(t *testing.T) {
	for _, tc := range []struct {
		name     string
		client   raceClient
		valid    bool
		post     bool
		shutdown bool
	}{
		{"B1 terminated, output invalid: cancel in Wait, watcher first", clientTerminated, false, false, true},
		{"B1 terminated, output valid: cancel in Wait, watcher first", clientTerminated, true, false, true},
		{"B1 succeeded: cancel in Wait, watcher first", clientSucceeded, true, false, true},
		{"B2 terminated, output invalid: cancel after selection", clientTerminated, false, true, false},
		{"B2 terminated, output valid: cancel after selection", clientTerminated, true, true, false},
		{"B2 succeeded: cancel after selection", clientSucceeded, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := raceOpts{client: tc.client, valid: tc.valid, drive: driveThenClose(streamFor(tc.client)), postSelect: tc.post}
			if !tc.post {
				o.onWait = func(t *testing.T, cancel func(), p *raceProc) {
					cancel()
					p.awaitKill(t)
				}
			}
			r := raceRun(t, o)
			raceLog(t, r)
			if got := raceCheck(t, r); got != tc.shutdown {
				t.Errorf("shutdown recorded %v, want %v", got, tc.shutdown)
			}
			raceSuccessHolds(t, r)
			if tc.shutdown && (r.kills != 1 || r.killsAfter != 0) {
				t.Errorf("kills %d (after Wait %d), want 1 inside Wait", r.kills, r.killsAfter)
			}
		})
	}
}

// TestShutdownRaceCaseD: the cancellation arrives while Realize drains
// output the exited client left buffered; the watcher kills (a no-op on
// the exited client) before the rest is read. The drain continues to EOF
// after the cancellation (the stops are read: no unbalanced start).
func TestShutdownRaceCaseD(t *testing.T) {
	r := raceRun(t, raceOpts{client: clientTerminated, drive: func(t *testing.T, pw *io.PipeWriter, cancel func(), p *raceProc) {
		_, _ = pw.Write([]byte(activeStream)) // returns once read: Realize is draining
		cancel()
		p.awaitKill(t)
		_, _ = pw.Write([]byte(tailStream))
		_ = pw.Close()
	}})
	raceLog(t, r)
	if !raceCheck(t, r) {
		t.Errorf("Case D: the shutdown was not recorded")
	}
	if u := r.c.ev.Monitor.UnbalancedStarts; u == nil || *u != 0 {
		t.Errorf("unbalanced starts %v: the drain did not reach EOF after the cancellation", u)
	}
	if r.kills != 1 || r.killsAfter != 0 {
		t.Errorf("kills %d (after Wait %d)", r.kills, r.killsAfter)
	}
}

// raceN is the number of repetitions of each simultaneous ordering.
const raceN = 150

// TestShutdownRaceCaseC: the client has exited by itself and the
// cancellation becomes observable at the same barrier, with nothing making
// the watcher run first. Every run's committed outcome must satisfy
// raceCheck (it is one of the two deterministic outcomes, B1 or B2, never
// a third); the count of each outcome is logged (RACE …). Both counts
// non-zero is the race reproduced: the same ordering of events commits
// different evidence and a different classification.
func TestShutdownRaceCaseC(t *testing.T) {
	points := []struct {
		name string
		o    func() raceOpts
	}{
		{"C1 cancel in Wait, return at once", func() raceOpts {
			return raceOpts{drive: driveThenClose(activeStream), onWait: func(_ *testing.T, cancel func(), _ *raceProc) { cancel() }}
		}},
		{"C2 cancel at the stream's EOF", func() raceOpts {
			return raceOpts{drive: func(_ *testing.T, pw *io.PipeWriter, cancel func(), _ *raceProc) {
				_, _ = pw.Write([]byte(activeStream))
				cancel()
				_ = pw.Close()
			}}
		}},
		{"C3 cancel during the drain, the rest at once", func() raceOpts {
			return raceOpts{drive: func(_ *testing.T, pw *io.PipeWriter, cancel func(), _ *raceProc) {
				_, _ = pw.Write([]byte(activeStream))
				cancel()
				_, _ = pw.Write([]byte(tailStream))
				_ = pw.Close()
			}}
		}},
	}
	for _, pt := range points {
		t.Run(pt.name, func(t *testing.T) {
			observed, lost, lateKill, lateObserved := 0, 0, 0, 0
			var first [2]raceResult
			for i := range raceN {
				o := pt.o()
				o.client = clientTerminated
				r := raceRun(t, o)
				if raceCheck(t, r) {
					if observed == 0 {
						first[0] = r
					}
					observed++
					if r.killsAfter > 0 {
						lateObserved++ // the watcher ran after Wait returned; recorded only because it won killMu
					}
				} else {
					if lost == 0 {
						first[1] = r
					}
					lost++
					if r.killsAfter > 0 {
						lateKill++
					}
				}
				if t.Failed() {
					raceLog(t, r)
					t.Fatalf("run %d", i)
				}
			}
			if observed > 0 {
				raceLog(t, first[0])
			}
			if lost > 0 {
				raceLog(t, first[1])
			}
			t.Logf("RACE %s: %d runs: shutdown recorded %d (row 3 UNCERTAIN; the watcher killed after Wait returned in %d of them), shutdown lost %d (row 10 FAILED build-failed; a kill after Wait in %d of them, not recorded); reproduced: %v",
				pt.name, raceN, observed, lateObserved, lost, lateKill, observed > 0 && lost > 0)
		})
	}
}

// TestShutdownRaceMixedLifecycle: the client lifecycle under the
// controller unit's KillMode=mixed (the race's fix): systemd's stop
// SIGTERMs only the controller, so the client exits only when the
// executor's shutdown kill ends it (its stream ends and Wait returns the
// SIGKILL only after Kill). The cancellation is delivered before any
// output, mid-output (the rest is what the killed client had buffered)
// and after the build's active output; each is repeated raceN times.
// Every run must record the shutdown (row 3): with the client's exit
// caused by the watcher's kill, which follows the flag, the lost outcome
// of Case C cannot occur. A unit test models the lifecycle only; that
// systemd signals the controller alone is shown by the VM (host-build,
// "S8 race fix").
func TestShutdownRaceMixedLifecycle(t *testing.T) {
	half := len(activeStream) / 2
	points := []struct {
		name         string
		before, rest string
	}{
		{"cancel before any output", "", activeStream},
		{"cancel mid-output", activeStream[:half], activeStream[half:]},
		{"cancel after the active output", activeStream, ""},
	}
	for _, pt := range points {
		t.Run(pt.name, func(t *testing.T) {
			for i := range raceN {
				r := raceRun(t, raceOpts{client: clientKilled, drive: func(t *testing.T, pw *io.PipeWriter, cancel func(), p *raceProc) {
					if pt.before != "" {
						_, _ = pw.Write([]byte(pt.before))
					}
					cancel()
					p.awaitKill(t)
					if pt.rest != "" {
						_, _ = pw.Write([]byte(pt.rest))
					}
					_ = pw.Close() // the killed client's stderr ends
				}})
				if !raceCheck(t, r) {
					t.Errorf("run %d: the shutdown was not recorded", i)
				}
				if r.kills != 1 || r.killsAfter != 0 {
					t.Errorf("run %d: kills %d (after Wait %d), want 1 before Wait", i, r.kills, r.killsAfter)
				}
				if t.Failed() {
					raceLog(t, r)
					t.FailNow()
				}
			}
			t.Logf("MIXED %s: %d runs, shutdown recorded in all (row 3 UNCERTAIN monitor-interrupted)", pt.name, raceN)
		})
	}
}
