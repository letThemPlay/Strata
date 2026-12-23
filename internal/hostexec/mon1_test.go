package hostexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// TestMON1ExternallyKilledClient is S8-MON1 ("externally killed client
// during a build", owner decision Option A) at unit level, through the
// production executor, monitor, journal, evidence commit, decoder and
// classifier, and the production admission decision (hostroots.Manager).
// Only the Nix client process (its stream and exit), the observer, the
// attestation and the roots are test doubles.
//
// The client is killed by someone other than Strata in the middle of
// building top: its stream is B's missing list and the build starts, every
// line complete, then a clean EOF (the kernel closes the pipe of a
// SIGKILLed process); its wait status is the signal. Strata never kills
// it. The committed evidence must therefore record monitor.status
// complete (the stream lost nothing), the signal, no kill reason and an
// invalid output; the production classifier must give UNCERTAIN
// unclassified (row 12), TERMINAL must equal it, no root may be released
// and admission must stay blocked. The expected values are constants,
// never derived from TERMINAL, Realize's result or the record view.
func TestMON1ExternallyKilledClient(t *testing.T) {
	full := buildStream(topDrv)
	stop := rec(`{"action":"stop","id":10}`) + rec(`{"action":"stop","id":1}`)
	if !strings.HasSuffix(full, stop) {
		t.Fatal("fixture: buildStream no longer ends with top's and the build's stops")
	}
	killedMidBuild := strings.TrimSuffix(full, stop) // ends after top's build start
	if !strings.HasSuffix(killedMidBuild, "\n") || !strings.Contains(killedMidBuild, `"type":105,"fields":["`+topDrv+`"`) {
		t.Fatal("fixture: want complete lines ending after top's build start")
	}

	e := newEnv(t, killedMidBuild, 0)
	e.nix.proc.exit = nixexec.Exit{Signal: "killed"} // the wait status of an external SIGKILL
	e.nix.valid, e.roots.verified = false, false     // top was never built
	got, err := e.x.Realize(context.Background(), e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}

	// Strata issued no kill.
	if e.nix.proc.killed != 0 {
		t.Errorf("Strata killed the client %d times; the kill was external", e.nix.proc.killed)
	}

	// The committed outcome, read independently of the executor: EVIDENCE
	// and TERMINAL, the evidence file hash-checked against EVIDENCE,
	// decoded by DecodeEvidence and classified by Classify.
	c := mon2ReadCommitted(t, e.j)

	if c.ev.Monitor == nil || c.ev.Monitor.Status != hostbuild.MonitorComplete {
		t.Errorf("evidence monitor %+v: want status %q (a clean EOF after complete records)", c.ev.Monitor, hostbuild.MonitorComplete)
	}
	if c.ev.Monitor.Violation != "" {
		t.Errorf("evidence monitor.violation %q, want none", c.ev.Monitor.Violation)
	}
	if c.ev.Client == nil || c.ev.Client.T1 == nil || c.ev.Client.T1.Path != hostbuild.T1PathA ||
		c.ev.Client.T1.Exit == nil || c.ev.Client.T1.Exit.Signal != "killed" || c.ev.Client.T1.Exit.Code != nil {
		t.Errorf("evidence client %+v: want T1 Path A with exit signal killed and no code", c.ev.Client)
	}
	if c.ev.KillReason != "" {
		t.Errorf("evidence killReason %q, want empty (Strata issued no kill)", c.ev.KillReason)
	}
	if c.ev.Output == nil || c.ev.Output.Valid == nil || *c.ev.Output.Valid {
		t.Errorf("evidence output %+v: want valid false", c.ev.Output)
	}
	if c.ev.Monitor.UnbalancedStarts == nil || *c.ev.Monitor.UnbalancedStarts == 0 {
		t.Errorf("evidence monitor.unbalancedStarts %v: the killed build's start was never stopped", c.ev.Monitor.UnbalancedStarts)
	}

	// The monitored stream is the client's (monitor.log and its hash).
	logData, err := os.ReadFile(filepath.Join(e.j.Dir(), "monitor.log"))
	if err != nil {
		t.Fatal(err)
	}
	logSum := sha256.Sum256(logData)
	if string(logData) != killedMidBuild || hex.EncodeToString(logSum[:]) != c.ev.Monitor.EvidenceSha256 {
		t.Error("monitor.log is not the monitored stream, or its hash is not the evidence's monitor.evidenceSha256")
	}

	// CLIENT_EXIT records the signal; the only MONITOR event is the final
	// status (no violation, no "kill:" event).
	var ce []buildjournal.Record
	for _, r := range e.j.Records() {
		if r.Type == "CLIENT_EXIT" {
			ce = append(ce, r)
		}
	}
	if len(ce) != 1 || !reflect.DeepEqual(ce[0].Payload, map[string]any{"signal": "killed"}) {
		t.Errorf("CLIENT_EXIT records %v, want one {signal: killed}", ce)
	}
	if ev := mon2Events(c); !reflect.DeepEqual(ev, []string{"realization final: complete "}) {
		t.Errorf("MONITOR events %q, want only the final complete status", ev)
	}
	if want := []string{"CLIENT_EXIT", "MONITOR", "ROOT_FAILED", "EVIDENCE"}; !reflect.DeepEqual(c.order, want) {
		t.Errorf("records from CLIENT_EXIT to TERMINAL %v, want %v", c.order, want)
	}

	// Classification: a constant expectation; Classify of the committed
	// file; TERMINAL; Realize's result.
	want := hostbuild.Classification{State: hostbuild.StateUncertain, Outcome: hostbuild.OutcomeUnclassified, Row: 12}
	if !reflect.DeepEqual(c.class, want) {
		t.Errorf("Classify(committed evidence) %+v, want %+v", c.class, want)
	}
	if ts, to := c.terminal.Str("state"), c.terminal.Str("outcome"); ts != c.class.State || to != c.class.Outcome {
		t.Errorf("TERMINAL {%s %s}, Classify(committed evidence) {%s %s}", ts, to, c.class.State, c.class.Outcome)
	}
	if !reflect.DeepEqual(got, c.class) {
		t.Errorf("Realize returned %+v, Classify(committed evidence) %+v", got, c.class)
	}
	for _, r := range e.j.Records() {
		if (r.Type == "TERMINAL" || r.Type == "STATE") && strings.Contains(r.Str("state")+r.Str("to"), hostbuild.StateSucceeded) {
			t.Errorf("SUCCEEDED recorded: %s %v", r.Type, r.Payload)
		}
	}

	// Safety: UNCERTAIN releases nothing; the production admission
	// decision over this journal is blocked by this build.
	if len(e.roots.released) != 0 {
		t.Errorf("an UNCERTAIN build released roots %v", e.roots.released)
	}
	for _, r := range e.j.Records() {
		if r.Type == "ROOTS_RELEASE_INTENT" || r.Type == "ROOTS_RELEASED" {
			t.Errorf("root release recorded: %s %v", r.Type, r.Payload)
		}
	}
	adm, err := (&hostroots.Manager{StateDir: t.TempDir()}).Admission([]*buildjournal.Journal{e.j})
	if err != nil {
		t.Fatal(err)
	}
	if adm.State != hostbuild.AdmissionBlocked || adm.BlockingBuild != buildX {
		t.Errorf("admission %+v, want blocked by %s", adm, buildX)
	}
	t.Logf("OBSERVED: CLIENT_EXIT %v; monitor.status %q buildStarts %d unbalancedStarts %d; killReason %q; Classify %+v; TERMINAL %v; admission %+v",
		ce[0].Payload, c.ev.Monitor.Status, *c.ev.Monitor.BuildStarts, *c.ev.Monitor.UnbalancedStarts, c.ev.KillReason, c.class, c.terminal.Payload, adm)
}
