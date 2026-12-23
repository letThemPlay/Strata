package hostexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// mon2Committed is the committed outcome of one realization, read
// independently of the executor: the single EVIDENCE and TERMINAL records,
// the evidence file they name (its SHA-256 checked against EVIDENCE),
// decoded by the production decoder and classified by the production
// classifier. Nothing here is taken from Realize's return value or the
// record view.
type mon2Committed struct {
	n        string
	sha      string
	ev       hostbuild.Evidence
	class    hostbuild.Classification
	terminal buildjournal.Record
	monitor  []buildjournal.Record // the MONITOR records, in journal order
	order    []string              // record types from CLIENT_EXIT to TERMINAL
}

func mon2ReadCommitted(t *testing.T, j *buildjournal.Journal) mon2Committed {
	t.Helper()
	var c mon2Committed
	var evRecs, terms []buildjournal.Record
	inRealization := false
	for _, r := range j.Records() {
		switch r.Type {
		case "CLIENT_EXIT":
			inRealization = true
		case "EVIDENCE":
			evRecs = append(evRecs, r)
		case "TERMINAL":
			terms = append(terms, r)
		case "MONITOR":
			c.monitor = append(c.monitor, r)
		}
		if inRealization && len(terms) == 0 {
			c.order = append(c.order, r.Type)
		}
	}
	if len(evRecs) != 1 || len(terms) != 1 {
		t.Fatalf("want exactly one EVIDENCE and one TERMINAL, got %d and %d: %v", len(evRecs), len(terms), types(j))
	}
	evRec, term := evRecs[0], terms[0]
	if evRec.Step != "realization" || term.Step != "realization" {
		t.Fatalf("EVIDENCE step %q, TERMINAL step %q (want realization)", evRec.Step, term.Step)
	}
	c.n, c.sha, c.terminal = fmt.Sprint(evRec.Payload["n"]), evRec.Str("sha256"), term
	if c.n != "1" {
		t.Fatalf("EVIDENCE n = %s, want 1 (the live realization's evidence)", c.n)
	}
	if got := fmt.Sprint(term.Payload["evidence"]); got != c.n {
		t.Fatalf("TERMINAL names evidence %s, EVIDENCE commits %s", got, c.n)
	}
	data, err := os.ReadFile(filepath.Join(j.Dir(), "evidence", c.n+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != c.sha {
		t.Fatalf("evidence/%s.json sha256 %x, EVIDENCE records %s", c.n, sum, c.sha)
	}
	if c.ev, err = hostbuild.DecodeEvidence(data); err != nil {
		t.Fatalf("decoding the committed evidence: %v", err)
	}
	c.class = hostbuild.Classify(c.ev)
	return c
}

func mon2Events(c mon2Committed) []string {
	var out []string
	for _, r := range c.monitor {
		out = append(out, r.Step+" "+r.Str("event"))
	}
	return out
}

// TestMON2UnapprovedBuildStart is S8-MON2 ("unapproved derivation built":
// a MONITOR violation event; not SUCCEEDED) at unit level, owner decision
// Q-MON2: an actual build start of a derivation outside B, through the
// production executor, monitor, journal, evidence commit and classifier.
// Only the Nix client process (its stream and exit), the observer, the
// attestation and the roots are test doubles.
//
// Nix's missing list is exactly B = {top}, so the missing-list guard
// passes (missingListMatches true); the stream then starts a build of dep,
// which is not in B. The monitor's build-start check must detect it, the
// executor must kill the client and journal the violation as MONITOR
// events, and the committed evidence must classify FAILED policy-violation
// (row 8), equal to TERMINAL. The expected classification is a constant,
// never derived from TERMINAL, Realize's result or the record view.
//
// The approved twin (the same stream with top's build start) shows the
// events are specific to the violation.
func TestMON2UnapprovedBuildStart(t *testing.T) {
	approved := buildStream(topDrv)
	startTop := `"type":105,"fields":["` + topDrv + `"`
	startDep := `"type":105,"fields":["` + depDrv + `"`
	unapproved := strings.Replace(approved, startTop, startDep, 1)
	if unapproved == approved || strings.Count(unapproved, startDep) != 1 || strings.Contains(unapproved, startTop) ||
		!strings.Contains(unapproved, `"msg":"  `+topDrv+`"`) || strings.Contains(unapproved, `"msg":"  `+depDrv+`"`) {
		t.Fatal("fixture: want B's missing list {top} and one build start, of dep")
	}

	t.Run("unapproved build start", func(t *testing.T) {
		e := newEnv(t, unapproved, 1)
		e.nix.valid, e.roots.verified = false, false // killed before top was built
		got, err := e.x.Realize(context.Background(), e.j, e.plan)
		if err != nil {
			t.Fatal(err)
		}
		c := mon2ReadCommitted(t, e.j)

		// The committed evidence: the build-start check fired, not the
		// missing-list guard; Strata killed the client for it.
		wantViolation := "build start of " + depDrv + ", not in the approved build set"
		if c.ev.Monitor == nil || !strings.HasSuffix(c.ev.Monitor.Violation, wantViolation) || !strings.HasPrefix(c.ev.Monitor.Violation, "record ") {
			t.Errorf("evidence monitor.violation %q, want the build start of %s", c.ev.Monitor.Violation, depDrv)
		}
		if c.ev.Monitor.MissingListMatches == nil || !*c.ev.Monitor.MissingListMatches {
			t.Errorf("evidence monitor.missingListMatches %v: the missing list was B, so only the build-start check may fire", c.ev.Monitor.MissingListMatches)
		}
		if c.ev.KillReason != hostbuild.KillViolation || e.nix.proc.killed == 0 {
			t.Errorf("evidence killReason %q, client kills %d: want %q and the client killed", c.ev.KillReason, e.nix.proc.killed, hostbuild.KillViolation)
		}
		if ce := c.ev.Client.T1.Exit; ce == nil || ce.Signal == "" {
			t.Errorf("client exit %+v: want a death by signal (killed)", ce)
		}
		// The raw stream that was monitored is the one with the
		// unapproved start (monitor.log and the evidence's hash of it).
		logData, err := os.ReadFile(filepath.Join(e.j.Dir(), "monitor.log"))
		if err != nil {
			t.Fatal(err)
		}
		logSum := sha256.Sum256(logData)
		if string(logData) != unapproved || hex.EncodeToString(logSum[:]) != c.ev.Monitor.EvidenceSha256 {
			t.Errorf("monitor.log is not the monitored stream, or its hash is not the evidence's monitor.evidenceSha256")
		}

		// The production MONITOR events: the violation (the executor's
		// kill trigger), the kill reason, and the final status carrying
		// the committed evidence's violation text; all of realization,
		// after CLIENT_EXIT and before the evidence commit.
		wantEvents := []string{
			"realization violation",
			"realization kill: " + hostbuild.KillViolation,
			"realization " + truncate("final: "+c.ev.Monitor.Status+" "+c.ev.Monitor.Violation, 512),
		}
		if ev := mon2Events(c); !reflect.DeepEqual(ev, wantEvents) {
			t.Errorf("MONITOR events %q, want %q", ev, wantEvents)
		}
		if wantOrder := []string{"CLIENT_EXIT", "MONITOR", "MONITOR", "MONITOR", "ROOT_FAILED", "EVIDENCE"}; !reflect.DeepEqual(c.order, wantOrder) {
			t.Errorf("records from CLIENT_EXIT to TERMINAL %v, want %v", c.order, wantOrder)
		}

		// Classification: a constant expectation; Classify of the
		// committed file; TERMINAL; Realize's result.
		want := hostbuild.Classification{State: hostbuild.StateFailed, Outcome: hostbuild.OutcomePolicyViolation, Row: 8}
		if !reflect.DeepEqual(c.class, want) {
			t.Errorf("Classify(committed evidence) %+v, want %+v", c.class, want)
		}
		if ts, to := c.terminal.Str("state"), c.terminal.Str("outcome"); ts != c.class.State || to != c.class.Outcome {
			t.Errorf("TERMINAL {%s %s}, Classify(committed evidence) {%s %s}", ts, to, c.class.State, c.class.Outcome)
		}
		if !reflect.DeepEqual(got, c.class) {
			t.Errorf("Realize returned %+v, Classify(committed evidence) %+v", got, c.class)
		}
		if got.State == hostbuild.StateSucceeded || c.terminal.Str("state") == hostbuild.StateSucceeded {
			t.Errorf("SUCCEEDED: %+v", got)
		}
	})

	t.Run("approved twin: no violation event", func(t *testing.T) {
		e := newEnv(t, approved, 0)
		got, err := e.x.Realize(context.Background(), e.j, e.plan)
		if err != nil {
			t.Fatal(err)
		}
		c := mon2ReadCommitted(t, e.j)
		want := hostbuild.Classification{State: hostbuild.StateSucceeded, Outcome: hostbuild.OutcomeBuilt, Row: 5}
		if !reflect.DeepEqual(c.class, want) || !reflect.DeepEqual(got, c.class) || c.terminal.Str("state") != want.State {
			t.Errorf("approved twin: Classify %+v, Realize %+v, TERMINAL %v", c.class, got, c.terminal.Payload)
		}
		if ev := mon2Events(c); !reflect.DeepEqual(ev, []string{"realization final: complete "}) {
			t.Errorf("approved twin MONITOR events %q", ev)
		}
		if c.ev.Monitor.Violation != "" || c.ev.KillReason != "" || e.nix.proc.killed != 0 {
			t.Errorf("approved twin: violation %q, killReason %q, kills %d", c.ev.Monitor.Violation, c.ev.KillReason, e.nix.proc.killed)
		}
	})
}
