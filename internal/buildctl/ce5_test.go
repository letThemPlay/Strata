//go:build linux && (amd64 || arm64)

package buildctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// C-E5 (S8/C criteria §2.3, P5 record view): the record's classification
// = Classify of the committed evidence file = TERMINAL.
//
// Production code under test, unchanged:
//   - the buildctl workflow (admission, plan, input roots, FINAL_CHECK,
//     BUILDING) and its call of Exec.Realize;
//   - the real hostexec.Executor: preconditions, the build-root intent and
//     its identity check (the registered hostbuild.BuildRootLink, under
//     the fixed GCRootsDir), the start gate, the monitor, the T2–T4
//     window, the evidence snapshot, EncodeEvidence, the immutable
//     evidence file, EVIDENCE {n, sha256}, TERMINAL = Classify, STATE;
//   - the journal API and its persistence;
//   - the record view: Manager.Show → recordOf (readCommitted's hash
//     check, DecodeEvidence, Classify).
//
// Test doubles, only at external boundaries:
//   - Nix (ce5Nix, ce5Proc): the build client process and its
//     internal-json stream and exit; on release the output becomes valid
//     (what Nix's build does). It creates no link: the printed root is
//     the production link string;
//   - the host observer (ce5Observer: the daemon cgroup idle, T4
//     established), attestation (the env's fake Nix, its invocation
//     changed for the daemon-restarted case), the domain (the Manager's
//     own admission, as buildwire.go wires it);
//   - Readlink of the printed root: the output, as Nix's --add-root link
//     would read;
//   - the executor's roots interface (ce5Roots): input links are the
//     env's real hostroots.Manager (temporary state directory), so their
//     intents, creation and release are production code; for the build
//     root it returns the exact production hostbuild.BuildRootLink(id),
//     journals ROOT_INTENT and ROOT_CREATED through the journal API, as
//     hostexec's own unit tests do, and never touches the filesystem: no
//     link under GCRootsDir is created, read or removed (the test asserts
//     /var/lib/strata-controller stays absent).
//
// Why this boundary is acceptable for C-E5: its subject is the path from
// the committed evidence to the record view. Root registration on disk
// is not an input of the evidence's classification beyond what the
// executor records (the evidence's root fields come from the registration
// and from Readlink, both modeled as production would see them), and it
// is not read by the view's classification. Physical root registration
// under GCRootsDir is covered by the VM suite (recorded checks 3).

type ce5Outcome int

const (
	ce5Succeeded       ce5Outcome = iota // row 5 SUCCEEDED built
	ce5Failed                            // Nix exits 1, no output: row 10 FAILED build-failed
	ce5DaemonRestarted                   // succeeds; the daemon restarts before the post-exit attestation: row 4 UNCERTAIN daemon-restarted
)

// ce5Nix is hostexec.Nix over the env's fakeNix, with a scripted client.
type ce5Nix struct {
	f       *fakeNix
	outcome ce5Outcome
	mu      sync.Mutex
	starts  []nixexec.RealizeRequest
	proc    *ce5Proc
}

func (n *ce5Nix) Client(ctx context.Context) (string, string, error) { return n.f.Client(ctx) }

func (n *ce5Nix) CheckValidity(ctx context.Context, p string) (bool, error) {
	return n.f.CheckValidity(ctx, p)
}

func (n *ce5Nix) Start(_ context.Context, req nixexec.RealizeRequest) (hostexec.Process, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.starts = append(n.starts, req)
	n.proc = &ce5Proc{n: n, req: req}
	return n.proc, nil
}

// ce5Proc is the scripted build client.
type ce5Proc struct {
	n        *ce5Nix
	req      nixexec.RealizeRequest
	mu       sync.Mutex
	released bool
	aborted  bool
	stream   io.Reader
}

func (p *ce5Proc) Identity() nixexec.ProcessIdentity {
	return nixexec.ProcessIdentity{PID: 4242, StartTicks: 12413, BootID: "boot-1"}
}

func (p *ce5Proc) Stream() io.Reader {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stream == nil {
		return strings.NewReader("")
	}
	return p.stream
}

// Release lets the client run: the build's effect (the output valid),
// then its stream.
func (p *ce5Proc) Release() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.released {
		return errors.New("released twice")
	}
	p.released = true
	p.stream = strings.NewReader(ce5Stream(p.req.TopDrv))
	if p.n.outcome != ce5Failed {
		p.n.f.setValid(topOut, true)
	}
	if p.n.outcome == ce5DaemonRestarted {
		p.n.f.mu.Lock()
		p.n.f.inv = inv2
		p.n.f.mu.Unlock()
	}
	return nil
}

func (p *ce5Proc) Abort()      { p.mu.Lock(); p.aborted = true; p.mu.Unlock() }
func (p *ce5Proc) Kill() error { return nil }

func (p *ce5Proc) Wait() (nixexec.Exit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	code := 0
	switch {
	case !p.released || p.aborted:
		code = 121 // the gate aborted: Nix never ran
		return nixexec.Exit{Code: &code}, nil
	case p.n.outcome == ce5Failed:
		code = 1
		return nixexec.Exit{Code: &code}, nil
	}
	return nixexec.Exit{Code: &code, Stdout: []byte(p.req.Link + "\n")}, nil
}

// ce5Stream is the client's internal-json stream for drv alone.
func ce5Stream(drv string) string {
	rec := func(s string) string { return "@nix " + s + "\n" }
	return rec(`{"action":"msg","level":0,"msg":"this derivation will be built:"}`) +
		rec(`{"action":"msg","level":0,"msg":"  `+drv+`"}`) +
		rec(`{"action":"start","id":1,"level":0,"parent":0,"text":"","type":104}`) +
		rec(`{"action":"start","id":10,"level":3,"parent":1,"text":"building","type":105,"fields":["`+drv+`","",1,1]}`) +
		rec(`{"action":"stop","id":10}`) +
		rec(`{"action":"stop","id":1}`)
}

// ce5Observer: the daemon cgroup holds only its MainPID; no planned lock.
type ce5Observer struct{}

func (ce5Observer) DaemonProcs() ([]int, error) { return []int{100}, nil }
func (ce5Observer) T4([]hostbuild.PlannedLock) hostbuild.T4Observation {
	return hostbuild.T4Observation{Established: true, Reason: "no planned lock held"}
}

// ce5Roots is the executor's roots interface (see the file comment).
type ce5Roots struct {
	real     *hostroots.Manager
	mu       sync.Mutex
	created  map[string]bool // build root links journaled ROOT_CREATED
	released [][]string      // kinds of each Release call
}

func (r *ce5Roots) InputLink(id, path string) string { return r.real.InputLink(id, path) }

func (r *ce5Roots) Verify(ctx context.Context, link, path string) error {
	if strings.HasPrefix(link, hostbuild.GCRootsDir+"/") {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.created[link] {
			return fmt.Errorf("%s is not a root", link)
		}
		return nil
	}
	return r.real.Verify(ctx, link, path)
}

func (r *ce5Roots) IntendBuildRoot(j *buildjournal.Journal, path string) (string, error) {
	link := hostbuild.BuildRootLink(filepath.Base(j.Dir()))
	_, err := j.Append("ROOT_INTENT", "root", 0, map[string]any{"kind": hostroots.KindBuild, "link": link, "path": path})
	return link, err
}

func (r *ce5Roots) CompleteBuildRoot(_ context.Context, j *buildjournal.Journal, path string) (bool, error) {
	link := hostbuild.BuildRootLink(filepath.Base(j.Dir()))
	if _, err := j.Append("ROOT_CREATED", "root", 0, map[string]any{"link": link, "path": path, "recovered": false}); err != nil {
		return false, err
	}
	r.mu.Lock()
	r.created[link] = true
	r.mu.Unlock()
	return true, nil
}

// Release releases input roots through the real manager. A build root
// (under GCRootsDir) is never handed to it: the real manager acts on
// journaled links, and this test touches nothing under GCRootsDir.
func (r *ce5Roots) Release(j *buildjournal.Journal, kinds ...string) (hostroots.ReleaseResult, error) {
	r.mu.Lock()
	r.released = append(r.released, slices.Clone(kinds))
	r.mu.Unlock()
	if !slices.Contains(kinds, hostroots.KindInput) {
		return hostroots.ReleaseResult{Complete: true}, nil
	}
	return r.real.Release(j, hostroots.KindInput)
}

// ce5Build runs one build through the real workflow and the real
// executor, and returns its journal and ID.
func ce5Build(t *testing.T, outcome ce5Outcome) (*env, *buildjournal.Journal, string) {
	t.Helper()
	if _, err := os.Lstat("/var/lib/strata-controller"); !errors.Is(err, os.ErrNotExist) {
		t.Skipf("/var/lib/strata-controller exists on this host (%v): this test must not run where production roots may exist", err)
	}
	e := newEnv(t)
	n := &ce5Nix{f: e.nix, outcome: outcome}
	roots := &ce5Roots{real: e.roots, created: map[string]bool{}}
	e.m.Exec = &hostexec.Executor{
		Nix: n, Roots: roots, Gate: &nixexec.Gate{},
		Attestation: func() (hostexec.Attested, error) {
			inv, err := e.nix.attest()
			return hostexec.Attested{InvocationID: inv, MainPID: 100}, err
		},
		Domain:     func() (hostbuild.Admission, error) { return e.m.Admission() },
		Observer:   ce5Observer{},
		Invocation: strings.Repeat("11", 16), BootID: "boot-1",
		UnitInvocation: func() (string, error) { return strings.Repeat("11", 16), nil },
		Now:            time.Now,
		// The link Nix's --add-root creates when the client builds the
		// output (before the executor completes the build root).
		Readlink: func(link string) (string, error) {
			n.mu.Lock()
			p := n.proc
			n.mu.Unlock()
			if p == nil || link != p.req.Link || n.outcome == ce5Failed {
				return "", fmt.Errorf("readlink %s: no such file or directory", link)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.released || p.aborted {
				return "", fmt.Errorf("readlink %s: no such file or directory", link)
			}
			return topOut, nil
		},
	}
	j, _ := e.build()
	t.Cleanup(func() {
		if _, err := os.Lstat("/var/lib/strata-controller"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("/var/lib/strata-controller appeared: %v", err)
		}
	})
	if len(n.starts) != 1 || n.proc == nil || !n.proc.released || n.proc.aborted {
		t.Fatalf("fixture: client starts %d (records %v)", len(n.starts), types(j))
	}
	if c := j.Corrupt(); c != "" {
		t.Fatalf("journal corrupt: %s", c)
	}
	return e, j, filepath.Base(j.Dir())
}

// ce5Committed is a build's committed evidence and TERMINAL, read and
// classified independently of the record view: the journal's single
// EVIDENCE record names n and the sha256; the file is read and hashed
// here and decoded and classified by the production decoder and Classify.
type ce5Committed struct {
	n        int64
	sha      string
	class    hostbuild.Classification
	terminal buildjournal.Record
}

func ce5ReadCommitted(t *testing.T, j *buildjournal.Journal, id string) ce5Committed {
	t.Helper()
	var evs, terms []buildjournal.Record
	for _, r := range j.Records() {
		switch r.Type {
		case "EVIDENCE":
			evs = append(evs, r)
		case "TERMINAL":
			terms = append(terms, r)
		}
	}
	if len(evs) != 1 || len(terms) != 1 {
		t.Fatalf("%s: %d EVIDENCE, %d TERMINAL records: %v", id, len(evs), len(terms), types(j))
	}
	ev, term := evs[0], terms[0]
	n, ok := ev.Payload["n"].(int64)
	if !ok || n < 1 || ev.Step != "realization" || term.Step != "realization" {
		t.Fatalf("%s: EVIDENCE %+v, TERMINAL %+v", id, ev, term)
	}
	if tn, _ := term.Payload["evidence"].(int64); tn != n {
		t.Fatalf("%s: TERMINAL evidence %v, EVIDENCE n %d", id, term.Payload["evidence"], n)
	}
	data, err := os.ReadFile(filepath.Join(j.Dir(), "evidence", fmt.Sprintf("%d.json", n)))
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != ev.Str("sha256") {
		t.Fatalf("%s: evidence/%d.json sha256 %s, EVIDENCE records %s", id, n, got, ev.Str("sha256"))
	}
	dec, err := hostbuild.DecodeEvidence(data)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return ce5Committed{n: n, sha: ev.Str("sha256"), class: hostbuild.Classify(dec), terminal: term}
}

// TestRecordViewClassificationEqualsCommittedEvidence (C-E5): for a
// SUCCEEDED, a FAILED and an UNCERTAIN realization by the real executor,
// Manager.Show's classification deep-equals Classify of the committed
// file (read and hash-checked independently), whose state and outcome
// equal TERMINAL's and the record's, and the record's evidence names the
// committed EVIDENCE record.
func TestRecordViewClassificationEqualsCommittedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name           string
		kind           ce5Outcome
		state, outcome string
		row            int
	}{
		{"SUCCEEDED built", ce5Succeeded, hostbuild.StateSucceeded, hostbuild.OutcomeBuilt, 5},
		{"FAILED build-failed", ce5Failed, hostbuild.StateFailed, hostbuild.OutcomeBuildFailed, 10},
		{"UNCERTAIN daemon-restarted", ce5DaemonRestarted, hostbuild.StateUncertain, "daemon-restarted", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, j, id := ce5Build(t, tc.kind)
			want := ce5ReadCommitted(t, j, id)
			if want.class.State != tc.state || want.class.Outcome != tc.outcome || want.class.Row != tc.row {
				t.Fatalf("%s: Classify(committed evidence) = %+v, want %s %s row %d", id, want.class, tc.state, tc.outcome, tc.row)
			}
			term := [2]string{want.terminal.Str("state"), want.terminal.Str("outcome")}
			if term != [2]string{want.class.State, want.class.Outcome} {
				t.Fatalf("%s: TERMINAL %v, Classify(committed evidence) %s %s", id, term, want.class.State, want.class.Outcome)
			}
			r, err := e.m.Show(id)
			if err != nil {
				t.Fatalf("%s: Show: %v", id, err)
			}
			if r.Class == nil {
				t.Fatalf("%s: the record's classification is null (evidence %+v)", id, r.Evidence)
			}
			if !reflect.DeepEqual(*r.Class, want.class) {
				t.Fatalf("%s: record classification %+v, Classify(committed evidence) %+v", id, *r.Class, want.class)
			}
			if [2]string{r.State, r.Outcome} != term {
				t.Fatalf("%s: record %s %s, TERMINAL %v", id, r.State, r.Outcome, term)
			}
			if r.Evidence == nil || *r.Evidence != (EvidenceView{Kind: "realization", N: want.n, Sha256: want.sha}) {
				t.Fatalf("%s: record evidence %+v, EVIDENCE n %d sha256 %s", id, r.Evidence, want.n, want.sha)
			}
			t.Logf("%s: TERMINAL %v; Classify(evidence/%d.json) = record classification = %+v", id, term, want.n, *r.Class)
		})
	}
}

// TestRecordViewClassificationUntrustedEvidence (C-E5, the view's
// contract when the committed file can't be trusted): after the real
// executor commits, the file changed or removed outside Strata → the
// record's classification is null (never a classification of other
// bytes); its evidence still names the committed record; state and
// outcome still TERMINAL's.
func TestRecordViewClassificationUntrustedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(path string) error
	}{
		{"file no longer matches EVIDENCE's sha256", func(p string) error {
			return os.WriteFile(p, []byte(`{"schema":"strata-host-build-evidence/1"}`), 0o600)
		}},
		{"file removed", os.Remove},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, j, id := ce5Build(t, ce5Succeeded)
			want := ce5ReadCommitted(t, j, id)
			if err := tc.damage(filepath.Join(j.Dir(), "evidence", fmt.Sprintf("%d.json", want.n))); err != nil {
				t.Fatal(err)
			}
			r, err := e.m.Show(id)
			if err != nil {
				t.Fatalf("%s: Show: %v", id, err)
			}
			if r.Class != nil {
				t.Fatalf("%s: classification %+v of untrusted evidence", id, *r.Class)
			}
			if r.Evidence == nil || *r.Evidence != (EvidenceView{Kind: "realization", N: want.n, Sha256: want.sha}) {
				t.Fatalf("%s: record evidence %+v", id, r.Evidence)
			}
			if r.State != want.terminal.Str("state") || r.Outcome != want.terminal.Str("outcome") {
				t.Fatalf("%s: record %s %s", id, r.State, r.Outcome)
			}
		})
	}
}
