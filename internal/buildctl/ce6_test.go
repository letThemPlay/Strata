//go:build linux && (amd64 || arm64)

package buildctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// C-E6 (S8/C criteria §2.3, clarified): recover-root condition 2 is the
// conjunction of TERMINAL SUCCEEDED and the applicable success evidence
// verified (realization: the committed file present, matching its
// EVIDENCE sha256, decoding under the supported schema and classifying
// SUCCEEDED; no-op: the committed no-op evidence passing the production
// no-op checks). Anything else fails closed; a SUCCEEDED classification
// never overrides a FAILED or UNCERTAIN TERMINAL.
//
// The fixtures run the real buildctl workflow (admission, plan, input
// roots, FINAL_CHECK, BUILDING) and the real recover-root path
// (Manager.RecoverRoot → rootEligibility → hostroots.RecoverRoot). Only
// realization is scripted, by ce6Exec, through the production journal API:
// the evidence bytes are the production encoding (hostbuild.EncodeEvidence,
// or the no-op evidence's json.Marshal), written with writeImmutable to
// evidence/<n>.json (noop/<n>.json) and committed by their sha256; the
// build root is registered by the env's real hostroots.Manager after the
// link Nix would create (`--add-root`) exists. Every journal loads and
// verifies (hash chain intact).
//
// DEFENSIVE NEGATIVE FIXTURES: every combination where TERMINAL and the
// committed evidence disagree (and every damaged, missing or unsupported
// evidence case) is deliberately constructed. The normal workflow never
// produces them: the executor writes TERMINAL = Classify of the evidence
// it commits (C-E1, C-E2, C-E4). They show how production responds to
// inconsistent but loadable state; they do not claim it arises.

// ce6Evidence is complete realization evidence for build id with the
// given classification: SUCCEEDED built (row 5), FAILED build-failed (row
// 10) or UNCERTAIN daemon-restarted (row 4). Mirrors hostbuild's success()
// and failedBuild() fixtures, with this build's registered root
// (hostbuild.BuildRootLink, GCRootsDir unchanged) and output.
func ce6Evidence(id, state string) hostbuild.Evidence {
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	i0, tr, fa := 0, true, false
	link, out := hostbuild.BuildRootLink(id), topOut
	cond := func(ok bool) *hostbuild.Condition {
		if ok {
			return &hostbuild.Condition{Established: true}
		}
		return &hostbuild.Condition{Established: false, Reason: "worker present"}
	}
	one, zero := 1, 0
	e := hostbuild.Evidence{
		Schema:               hostbuild.EvidenceSchema,
		CommittedAt:          t0.Add(5 * time.Second),
		ControllerInvocation: "inv-controller",
		BootID:               "boot-1",
		Client: &hostbuild.Client{
			Identity: &hostbuild.ClientIdentity{PID: 4242, StartTicks: 99, BootID: "boot-1"},
			Gate:     &hostbuild.Gate{Released: true},
			T1:       &hostbuild.T1{Path: hostbuild.T1PathA, Exit: &hostbuild.ClientExit{Code: &i0}},
		},
		Monitor: &hostbuild.Monitor{
			Status: hostbuild.MonitorComplete, Records: 12, EvidenceSha256: strings.Repeat("0", 64),
			BuildStarts: &one, UnbalancedStarts: &zero, MissingListMatches: &tr,
		},
		Observations: []hostbuild.Observation{
			{At: t0.Add(time.Second), T2: cond(false), T3: cond(true), T4: &hostbuild.T4Observation{Established: true}},
			{At: t0.Add(2 * time.Second), T2: cond(true), T3: cond(true), T4: &hostbuild.T4Observation{Established: true}},
		},
		Termination:      &hostbuild.Termination{T2: cond(true), T3: cond(true), T4: cond(true)},
		DaemonInvocation: &hostbuild.DaemonInvocation{BeforeStart: "inv-d1", AfterExit: "inv-d1"},
		Output:           &hostbuild.Output{PrintedRoot: &link, Readlink: &out, Valid: &tr, CheckedAt: t0.Add(3 * time.Second)},
		Root:             &hostbuild.Root{Verified: &tr, Link: link, Path: out},
	}
	switch state {
	case hostbuild.StateFailed:
		code, empty, empty2 := 1, "", ""
		e.Client.T1.Exit = &hostbuild.ClientExit{Code: &code}
		e.Output.PrintedRoot, e.Output.Readlink, e.Output.Valid = &empty, &empty2, &fa
		e.Root.Verified = &fa
	case hostbuild.StateUncertain:
		e.DaemonInvocation.AfterExit = "inv-d2"
	}
	return e
}

// ce6Expected is each fixture's classification, checked before use so a
// classifier or fixture change fails here, not silently.
var ce6Expected = map[string][2]string{
	hostbuild.StateSucceeded: {hostbuild.StateSucceeded, hostbuild.OutcomeBuilt},
	hostbuild.StateFailed:    {hostbuild.StateFailed, hostbuild.OutcomeBuildFailed},
	hostbuild.StateUncertain: {hostbuild.StateUncertain, "daemon-restarted"},
}

// ce6Commit is what ce6Exec commits.
type ce6Commit struct {
	terminal, outcome string
	// sub: "evidence" (EVIDENCE), "noop" (NOOP) or "" (no committed
	// evidence record at all).
	sub string
	// data builds the committed bytes for the build ID.
	data func(t *testing.T, id string) []byte
	// noFile: the record is journaled but its file never written.
	noFile bool
	// recordSha, if set, is journaled instead of the file's sha256.
	recordSha string
}

// ce6Exec scripts realization (the external Nix boundary) and commits
// c through the production journal API, as hostexec's commit does:
// file, EVIDENCE {n, sha256}, TERMINAL {state, outcome,
// classifierVersion, evidence}, STATE, then the outcome's root release.
type ce6Exec struct {
	*fakeExec
	t *testing.T
	c ce6Commit
}

func (x *ce6Exec) Realize(ctx context.Context, j *buildjournal.Journal, _ *hostbuild.BuildPlan) (hostbuild.Classification, error) {
	v := replay(j)
	if !v.finalCheck || v.state != hostbuild.StateBuilding || v.noopFinal {
		return hostbuild.Classification{}, fmt.Errorf("%w: no FINAL_CHECK/BUILDING", hostexec.ErrPrecondition)
	}
	id := filepath.Base(j.Dir())
	// The build root, as the executor and Nix make it: the intent, the
	// link Nix's --add-root creates (the output now valid), completion.
	if _, err := x.roots.IntendBuildRoot(j, topOut); err != nil {
		return hostbuild.Classification{}, err
	}
	for _, r := range []struct {
		t string
		p map[string]any
	}{
		{"GATE", map[string]any{"pid": 1, "startTicks": 1, "bootId": "boot-1", "invocation": inv1}},
		{"GATE_RELEASED", map[string]any{}},
	} {
		if _, err := j.Append(r.t, "realization", 0, r.p); err != nil {
			return hostbuild.Classification{}, err
		}
	}
	// The output built, its root added by Nix (the env's fake Nix: the
	// link and Nix's automatic entry).
	x.nix.setValid(topOut, true)
	if res, err := x.nix.RegisterRoot(ctx, x.roots.BuildLink(id), topOut); err != nil || res.Exit != 0 {
		return hostbuild.Classification{}, fmt.Errorf("add-root: %+v %w", res, err)
	}
	if _, err := j.Append("CLIENT_EXIT", "realization", 0, map[string]any{"status": 0}); err != nil {
		return hostbuild.Classification{}, err
	}
	if ok, err := x.roots.CompleteBuildRoot(ctx, j, topOut); err != nil || !ok {
		return hostbuild.Classification{}, fmt.Errorf("build root: %v %w", ok, err)
	}
	terminal := map[string]any{"state": x.c.terminal, "outcome": x.c.outcome, "classifierVersion": hostbuild.ClassifierVersion}
	if x.c.sub != "" {
		data := x.c.data(x.t, id)
		if !x.c.noFile {
			if err := writeImmutable(j.Dir(), x.c.sub, 1, data); err != nil {
				return hostbuild.Classification{}, err
			}
		}
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		if x.c.recordSha != "" {
			sha = x.c.recordSha
		}
		switch x.c.sub {
		case "evidence":
			if _, err := j.Append("EVIDENCE", "realization", 0, map[string]any{"n": 1, "sha256": sha}); err != nil {
				return hostbuild.Classification{}, err
			}
			terminal["evidence"] = 1
		case "noop":
			if _, err := j.Append("NOOP", "noop", 0, map[string]any{"n": 1, "sha256": sha, "planId": "p", "outPath": topOut}); err != nil {
				return hostbuild.Classification{}, err
			}
		}
	}
	if _, err := j.Append("TERMINAL", "realization", 0, terminal); err != nil {
		return hostbuild.Classification{}, err
	}
	if _, err := j.Append("STATE", "realization", 0, map[string]any{"from": hostbuild.StateBuilding, "to": x.c.terminal}); err != nil {
		return hostbuild.Classification{}, err
	}
	// The outcome's root release, as hostexec's terminal does.
	var kinds []string
	switch x.c.terminal {
	case hostbuild.StateFailed:
		kinds = []string{hostroots.KindInput, hostroots.KindBuild}
	case hostbuild.StateSucceeded:
		kinds = []string{hostroots.KindInput}
	}
	if kinds != nil {
		if _, err := x.roots.Release(j, kinds...); err != nil {
			return hostbuild.Classification{}, err
		}
	}
	return hostbuild.Classification{State: x.c.terminal, Outcome: x.c.outcome}, nil
}

// evidenceOf returns the production encoding of state's fixture, after
// checking it classifies as expected.
func evidenceOf(state string) func(*testing.T, string) []byte {
	return func(t *testing.T, id string) []byte {
		t.Helper()
		ev := ce6Evidence(id, state)
		data, err := hostbuild.EncodeEvidence(ev)
		if err != nil {
			t.Fatal(err)
		}
		dec, err := hostbuild.DecodeEvidence(data)
		if err != nil {
			t.Fatal(err)
		}
		c := hostbuild.Classify(dec)
		if w := ce6Expected[state]; c.State != w[0] || c.Outcome != w[1] {
			t.Fatalf("fixture %s classifies %s %s (row %d, %q)", state, c.State, c.Outcome, c.Row, c.Reasons)
		}
		return data
	}
}

// noopOf returns the production encoding of a no-op evidence for id,
// changed by mut.
func noopOf(mut func(*NoopEvidence)) func(*testing.T, string) []byte {
	return func(t *testing.T, id string) []byte {
		t.Helper()
		ev := NoopEvidence{
			Schema: NoopSchema, PlanID: "p", BuildSet: []string{}, DryRunEmpty: true, OutPath: topOut, OutputValid: true,
			CheckedAt: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC), RootLink: hostbuild.BuildRootLink(id), RootVerified: true,
			DaemonInvocation: inv1, NixClient: client1, Note: NoopNote,
		}
		mut(&ev)
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}

// ce6Build runs one build whose realization commits c, and checks the
// committed state is what was asked for.
func ce6Build(t *testing.T, c ce6Commit) (*env, *buildjournal.Journal, string) {
	t.Helper()
	e := newEnv(t)
	e.m.Exec = &ce6Exec{fakeExec: e.exec, t: t, c: c}
	j, r := e.build()
	if r.State != c.terminal || r.Outcome != c.outcome {
		t.Fatalf("built %s %s, want TERMINAL %s %s; records %v; %+v", r.State, r.Outcome, c.terminal, c.outcome, types(j), r.Summary)
	}
	if c := j.Corrupt(); c != "" {
		t.Fatalf("fixture journal corrupt: %s", c)
	}
	return e, j, r.ID
}

// rootSnapshot is everything recover-root may not change on a refusal.
type rootSnapshot struct {
	link, target string
	exists       bool
	reports      []hostroots.RootReport
	release      string
	admission    hostbuild.Admission
	state        string
	outcome      string
	registers    int
}

func snapshot(t *testing.T, e *env, id string) rootSnapshot {
	t.Helper()
	r, err := e.m.Show(id)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.m.Admission()
	if err != nil {
		t.Fatal(err)
	}
	s := rootSnapshot{
		link: e.roots.BuildLink(id), reports: r.RootReports, release: r.RootRelease, admission: a,
		state: r.State, outcome: r.Outcome, registers: e.nix.registers,
	}
	s.target, _ = os.Readlink(s.link)
	s.exists = exists(s.link)
	return s
}

// refusedAt asserts a condition-2 refusal: not-eligible naming want,
// exactly one new record (ROOT_RECOVERY_REFUSED, its condition naming
// want), nothing else changed, the journal still usable.
func refusedAt(t *testing.T, e *env, j *buildjournal.Journal, id, want string) {
	t.Helper()
	before := snapshot(t, e, id)
	recs := j.Records()
	_, err := e.m.RecoverRoot(t.Context(), id, 1000)
	notEligible(t, err, want)
	added := j.Records()[len(recs):]
	if len(added) != 1 || added[0].Type != "ROOT_RECOVERY_REFUSED" || added[0].Step != "recover-root" ||
		!strings.HasPrefix(added[0].Str("condition"), want) {
		t.Fatalf("records added: %+v", added)
	}
	if !reflect.DeepEqual(j.Records()[:len(recs)], recs) {
		t.Fatal("records before the attempt changed")
	}
	after := snapshot(t, e, id)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("changed by a refusal:\nbefore %+v\nafter  %+v", before, after)
	}
	if c, rf, w := j.Corrupt(), j.Refused(), j.Writable(); c != "" || rf != "" || w != nil {
		t.Fatalf("journal not usable after an eligibility refusal: %q %q %v", c, rf, w)
	}
	if !e.m.recordCurrent(j) {
		t.Fatal("record.json not current after the refusal")
	}
}

// removeBuildLink removes the build root link outside Strata (if it
// exists), so recover-root would recreate it if it were eligible.
func removeBuildLink(t *testing.T, e *env, id string) {
	t.Helper()
	if l := e.roots.BuildLink(id); exists(l) {
		if err := os.Remove(l); err != nil {
			t.Fatal(err)
		}
	}
}

// recovered asserts recover-root went past condition 2 and recreated the
// build root through the production path: RECOVERY {recover-root} then
// ROOT_RECOVERED, the link → the output, outcome and admission unchanged.
func recovered(t *testing.T, e *env, j *buildjournal.Journal, id string) {
	t.Helper()
	before := snapshot(t, e, id)
	recs := j.Records()
	res, err := e.m.RecoverRoot(t.Context(), id, 1000)
	if err != nil || !res.Changed || !res.Root.Verified {
		t.Fatalf("recover-root: %+v %v", res, err)
	}
	added := j.Records()[len(recs):]
	if len(added) != 2 || added[0].Type != "RECOVERY" || added[0].Str("decision") != hostroots.DecisionRecoverRoot ||
		added[1].Type != "ROOT_RECOVERED" || added[1].Str("link") != before.link || added[1].Str("path") != topOut {
		t.Fatalf("records added: %+v", added)
	}
	if tg, _ := os.Readlink(before.link); tg != topOut {
		t.Fatalf("link → %q", tg)
	}
	after := snapshot(t, e, id)
	if after.state != before.state || after.outcome != before.outcome || !reflect.DeepEqual(after.admission, before.admission) {
		t.Fatalf("outcome or admission changed: %+v → %+v", before, after)
	}
	if after.registers != before.registers+1 {
		t.Fatalf("registrations %d → %d", before.registers, after.registers)
	}
}

// TestRecoverRootCondition2TruthTable: realization evidence, TERMINAL ×
// the committed evidence's classification. Only SUCCEEDED/SUCCEEDED
// passes condition 2; the other six are defensive negative fixtures
// (TERMINAL ≠ Classify) or ordinary refusals (TERMINAL = Classify, not
// SUCCEEDED).
func TestRecoverRootCondition2TruthTable(t *testing.T) {
	outcome := map[string]string{
		hostbuild.StateSucceeded: hostbuild.OutcomeBuilt,
		hostbuild.StateFailed:    hostbuild.OutcomeBuildFailed,
		hostbuild.StateUncertain: "daemon-restarted",
	}
	for _, tc := range []struct {
		terminal, evidence string
		want               string // "" = passes condition 2 (recovered)
	}{
		{hostbuild.StateSucceeded, hostbuild.StateSucceeded, ""},
		{hostbuild.StateSucceeded, hostbuild.StateFailed, "2: the committed evidence does not classify SUCCEEDED"},
		{hostbuild.StateSucceeded, hostbuild.StateUncertain, "2: the committed evidence does not classify SUCCEEDED"},
		{hostbuild.StateFailed, hostbuild.StateSucceeded, "2: the build is FAILED build-failed, not SUCCEEDED"},
		{hostbuild.StateFailed, hostbuild.StateFailed, "2: the build is FAILED build-failed, not SUCCEEDED"},
		{hostbuild.StateUncertain, hostbuild.StateSucceeded, "2: the build is UNCERTAIN daemon-restarted, not SUCCEEDED"},
		{hostbuild.StateUncertain, hostbuild.StateUncertain, "2: the build is UNCERTAIN daemon-restarted, not SUCCEEDED"},
	} {
		t.Run("TERMINAL "+tc.terminal+", evidence "+tc.evidence, func(t *testing.T) {
			e, j, id := ce6Build(t, ce6Commit{terminal: tc.terminal, outcome: outcome[tc.terminal], sub: "evidence", data: evidenceOf(tc.evidence)})
			removeBuildLink(t, e, id)
			if tc.want == "" {
				recovered(t, e, j, id)
				return
			}
			refusedAt(t, e, j, id, tc.want)
		})
	}
}

// TestRecoverRootCondition2EvidenceFailsClosed: TERMINAL SUCCEEDED with
// missing, damaged or unsupported committed evidence (defensive negative
// fixtures): refused at condition 2, nothing else changed.
func TestRecoverRootCondition2EvidenceFailsClosed(t *testing.T) {
	ok := evidenceOf(hostbuild.StateSucceeded)
	succeeded := func(c ce6Commit) ce6Commit {
		c.terminal, c.outcome = hostbuild.StateSucceeded, hostbuild.OutcomeBuilt
		return c
	}
	for _, tc := range []struct {
		name string
		c    ce6Commit
		want string
	}{
		{"no committed evidence record", succeeded(ce6Commit{}), "2: no committed evidence"},
		{"EVIDENCE without its file", succeeded(ce6Commit{sub: "evidence", data: ok, noFile: true}), "2: evidence: reading evidence 1:"},
		{
			"file does not match EVIDENCE's sha256", succeeded(ce6Commit{sub: "evidence", data: ok, recordSha: strings.Repeat("0", 64)}),
			"2: evidence: evidence 1 does not match its journal record",
		},
		{
			"malformed (not JSON)", succeeded(ce6Commit{sub: "evidence", data: func(*testing.T, string) []byte { return []byte("{\"schema\":") }}),
			"2: evidence: decoding evidence",
		},
		{"unsupported schema", succeeded(ce6Commit{sub: "evidence", data: func(t *testing.T, id string) []byte {
			return []byte(strings.Replace(string(ok(t, id)), hostbuild.EvidenceSchema, "strata-host-build-evidence/2", 1))
		}}), "2: evidence: evidence schema"},
		{"unknown field", succeeded(ce6Commit{sub: "evidence", data: func(t *testing.T, id string) []byte {
			return []byte(strings.Replace(string(ok(t, id)), "{", `{"extra":1,`, 1))
		}}), "2: evidence: decoding evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, j, id := ce6Build(t, tc.c)
			removeBuildLink(t, e, id)
			refusedAt(t, e, j, id, tc.want)
		})
	}
}

// TestRecoverRootCondition2Noop: the no-op branch. A real no-op build
// (the production no-op workflow) passes condition 2 on its verified
// no-op evidence; TERMINAL SUCCEEDED over no-op evidence that fails the
// production checks (defensive negative fixtures) is refused.
func TestRecoverRootCondition2Noop(t *testing.T) {
	t.Run("real no-op build, verified no-op evidence: recovered", func(t *testing.T) {
		e := newEnv(t)
		r := e.noopBuild()
		j, _ := e.m.journal(r.ID)
		if ts := strings.Join(types(j), " "); !strings.Contains(ts, "NOOP") || strings.Contains(ts, "EVIDENCE") {
			t.Fatal(ts)
		}
		removeBuildLink(t, e, r.ID)
		recovered(t, e, j, r.ID)
	})
	succeeded := func(c ce6Commit) ce6Commit {
		c.terminal, c.outcome, c.sub = hostbuild.StateSucceeded, hostbuild.OutcomeAlreadyPresent, "noop"
		return c
	}
	for _, tc := range []struct {
		name string
		c    ce6Commit
		want string
	}{
		{
			"output not valid", succeeded(ce6Commit{data: noopOf(func(n *NoopEvidence) { n.OutputValid = false })}),
			"2: the no-op evidence does not record a verified no-op",
		},
		{
			"root not verified", succeeded(ce6Commit{data: noopOf(func(n *NoopEvidence) { n.RootVerified = false })}),
			"2: the no-op evidence does not record a verified no-op",
		},
		{
			"not JSON", succeeded(ce6Commit{data: func(*testing.T, string) []byte { return []byte("{") }}),
			"2: the no-op evidence does not record a verified no-op",
		},
		{
			"file does not match NOOP's sha256", succeeded(ce6Commit{data: noopOf(func(*NoopEvidence) {}), recordSha: strings.Repeat("0", 64)}),
			"2: no-op evidence: noop 1 does not match its journal record",
		},
		{
			"NOOP without its file", succeeded(ce6Commit{data: noopOf(func(*NoopEvidence) {}), noFile: true}),
			"2: no-op evidence: reading noop 1:",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, j, id := ce6Build(t, tc.c)
			removeBuildLink(t, e, id)
			refusedAt(t, e, j, id, tc.want)
		})
	}
}
