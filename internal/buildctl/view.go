//go:build linux && (amd64 || arm64)

package buildctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// RecordFile is the materialized view of a build (§12.1): derived from the
// journal, never authoritative.
const RecordFile = "record.json"

// Messages (§13.2, §14).
const (
	UncertainNote = "UNCERTAIN: Nix may have built and registered outputs; nothing was retried or removed. " +
		"An output path valid in the store does not establish that the build succeeded."
	ResolvedNote = "resolved: termination was established at resolution and the build's roots were released; it stays UNCERTAIN, never SUCCEEDED"
)

// Record is a build's full record (§13.2 retrieve).
type Record struct {
	Summary
	Identity     *buildjournal.Identity    `json:"identity,omitempty"`
	RequestedBy  string                    `json:"requestedBy,omitempty"`
	States       []StateTime               `json:"states"`
	Refusal      *RefusalView              `json:"refusal,omitempty"`
	Plan         *PlanView                 `json:"plan,omitempty"`
	DryRun       *DryRunView               `json:"dryRun,omitempty"`
	FinalCheck   bool                      `json:"finalCheck"`
	NoOp         bool                      `json:"noop"`
	Realization  string                    `json:"realization"`
	Evidence     *EvidenceView             `json:"evidence,omitempty"`
	Class        *hostbuild.Classification `json:"classification,omitempty"`
	RootReports  []hostroots.RootReport    `json:"rootReports"`
	Resolution   *ResolutionView           `json:"resolution,omitempty"`
	LastResolve  *ResolveAttemptView       `json:"lastResolve,omitempty"`
	Note         string                    `json:"note,omitempty"`
	JournalHead  *JournalHead              `json:"journalHead,omitempty"`
	JournalError string                    `json:"journalCorrupt,omitempty"`
}

// RefusalView is the refusal that ended a build before BUILDING.
type RefusalView struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// PlanView summarizes the plan.
type PlanView struct {
	ID       string `json:"id"`
	N        int    `json:"plans"`
	BuildSet int    `json:"buildSet"`
	Frontier int    `json:"frontier"`
}

// DryRunView is the dry-run result.
type DryRunView struct {
	EqualsB bool   `json:"equalsB"`
	Empty   bool   `json:"empty"`
	Sha256  string `json:"sha256"`
}

// EvidenceView names the committed evidence.
type EvidenceView struct {
	Kind   string `json:"kind"` // realization | noop
	N      int64  `json:"n"`
	Sha256 string `json:"sha256"`
}

// ResolutionView is a resolution.
type ResolutionView struct {
	Conclusion    string `json:"conclusion"`
	Sha256        string `json:"sha256"`
	RootsReleased bool   `json:"rootsReleased"`
}

// ResolveAttemptView is the latest resolve attempt that ended with a
// record (D6): resolved (RESOLUTION), refused (RESOLVE_REFUSED: the
// observation completed and the conditions were not established) or
// interrupted (RESOLVE_INTERRUPTED: a controller shutdown, the observation
// incomplete; never evidence). A killed attempt leaves no record.
type ResolveAttemptView struct {
	Outcome      string    `json:"outcome"`
	Attempt      int64     `json:"attempt"`
	Seq          int64     `json:"seq"`
	At           time.Time `json:"at"`
	UID          int64     `json:"uid"`
	Reason       string    `json:"reason,omitempty"`
	Stage        string    `json:"stage,omitempty"`
	Observations []string  `json:"observations,omitempty"`
}

// Resolve attempt outcomes (ResolveAttemptView).
const (
	ResolveResolved    = "resolved"
	ResolveRefused     = "refused"
	ResolveInterrupted = "interrupted"
)

func resolveAttempt(r *buildjournal.Record) *ResolveAttemptView {
	if r == nil {
		return nil
	}
	uid, _ := r.Payload["uid"].(int64)
	a := &ResolveAttemptView{Attempt: r.Attempt, Seq: r.Seq, At: time.Unix(0, r.At).UTC(), UID: uid}
	switch r.Type {
	case "RESOLUTION":
		a.Outcome = ResolveResolved
	case "RESOLVE_REFUSED":
		a.Outcome, a.Observations = ResolveRefused, r.Strs("observations")
	default:
		a.Outcome, a.Reason, a.Stage = ResolveInterrupted, r.Str("reason"), r.Str("stage")
	}
	return a
}

// JournalHead is the last record.
type JournalHead struct {
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"`
}

func (m *Manager) summary(j *buildjournal.Journal) (Summary, error) {
	r, err := m.record(j)
	return r.Summary, err
}

// record derives the record from one snapshot of the journal's records
// and committed files only.
func (m *Manager) record(j *buildjournal.Journal) (Record, error) {
	return m.recordOf(j, j.Records())
}

// recordOf derives the record from recs, one snapshot of j's records:
// state, outcome, root reports, rootRelease and settled all come from it,
// so no record mixes journal states (Increment 19 review). On any error
// nothing is returned (never a settled record).
func (m *Manager) recordOf(j *buildjournal.Journal, recs []buildjournal.Record) (Record, error) {
	reg, err := j.Registration()
	if err != nil {
		return Record{}, fmt.Errorf("registration: %w", err)
	}
	v := replayRecords(recs)
	r := Record{Summary: Summary{
		ID: reg.BuildID, State: v.state, Outcome: v.outcome, Resolved: v.resolution != nil,
		OutPath: reg.OutPath, CreatedAt: v.createdAt, CompletedAt: v.completedAt,
	}, States: v.stateTimes, FinalCheck: v.finalCheck, NoOp: v.noop != nil || v.noopFinal}
	if !v.terminal {
		switch v.state {
		case hostbuild.StateSucceeded, hostbuild.StateFailed, hostbuild.StateUncertain:
			r.Completion = CompletionPending
		}
	}
	if r.States == nil {
		r.States = []StateTime{}
	}
	if id := reg.Identity; id != nil {
		r.Identity, r.Node, r.Commit, r.Tree, r.FlakeLock = id, id.Node, id.Commit, id.Tree, id.FlakeLock
	}
	if reg.RequesterUID != nil {
		r.RequestedBy = fmt.Sprintf("uid:%d", *reg.RequesterUID)
	}
	if v.terminal && v.refusal {
		r.Refusal = &RefusalView{Code: v.outcome, Reason: v.reason}
	}
	if plan, err := loadPlan(j); err == nil {
		r.Plan = &PlanView{ID: plan.PlanID, N: v.planN, BuildSet: len(plan.BuildSet), Frontier: len(plan.Frontier)}
	}
	if d := v.dryRun; d != nil {
		r.DryRun = &DryRunView{EqualsB: d.Bool("equalsB"), Empty: d.Bool("empty"), Sha256: d.Str("sha256")}
	}
	switch {
	case !v.gate:
		r.Realization = "not-started"
	case v.clientExit:
		r.Realization = "completed"
	default:
		r.Realization = "uncertain"
	}
	switch {
	case v.evidenceN > 0:
		r.Evidence = &EvidenceView{Kind: "realization", N: v.evidenceN, Sha256: v.evidenceSha}
		if data, err := readCommitted(j.Dir(), "evidence", v.evidenceN, v.evidenceSha); err == nil {
			if ev, err := hostbuild.DecodeEvidence(data); err == nil {
				c := hostbuild.Classify(ev)
				r.Class = &c
			}
		}
	case v.noop != nil:
		n, _ := v.noop.Payload["n"].(int64)
		r.Evidence = &EvidenceView{Kind: "noop", N: n, Sha256: v.noop.Str("sha256")}
	}
	rep, err := m.Roots.StatusOf(j, recs)
	if err != nil {
		return Record{}, fmt.Errorf("root status: %w", err)
	}
	r.RootReports = rep.Roots
	if r.RootReports == nil {
		r.RootReports = []hostroots.RootReport{}
	}
	r.Roots = rootsSummary(r.RootReports)
	r.RootRelease = v.rootRelease(r.RootReports)
	r.LastResolve = resolveAttempt(v.lastResolve)
	if v.resolution != nil {
		r.Resolution = &ResolutionView{Conclusion: v.resolution.Str("conclusion"), Sha256: v.resolution.Str("sha256"), RootsReleased: v.resolvedReleased}
	}
	switch {
	case v.terminalState == hostbuild.StateUncertain && v.resolution != nil:
		r.Note = ResolvedNote
	case v.terminalState == hostbuild.StateUncertain:
		r.Note = UncertainNote
	case v.noop != nil && v.terminalState == hostbuild.StateSucceeded:
		r.Note = NoopNote
	}
	if c := j.Corrupt(); c != "" {
		r.JournalError, r.State = c, "UNCERTAIN"
		r.RootRelease = RootReleaseWithheld // nothing is released for a corrupt journal
		r.Note = "journal-corrupt: treated as unresolved UNCERTAIN; it blocks admission (§12.3)"
	}
	r.Settled = settled(r.State, r.RootRelease)
	r.pendingIntent = len(v.pendingLinks) > 0
	return r, nil
}

func rootsSummary(rs []hostroots.RootReport) string {
	n := map[string]int{}
	for _, r := range rs {
		n[r.State]++
	}
	if len(n) == 0 {
		return "none"
	}
	var parts []string
	for _, s := range []string{"created", "unresolved", "released", "failed"} {
		if n[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[s], s))
		}
	}
	return strings.Join(parts, ", ")
}

// Show returns a build's record with its journal head (read-only).
func (m *Manager) Show(id string) (Record, error) {
	j, err := m.journal(id)
	if err != nil {
		return Record{}, err
	}
	liveBefore := m.liveOf(id)
	recs := j.Records() // one snapshot: the record and its head
	r, err := m.recordOf(j, recs)
	if err != nil {
		return r, err
	}
	diagnose(&r.Summary, liveBefore, m.liveOf(id))
	r.Journal = journalStatus(j)
	if len(recs) > 0 {
		last := recs[len(recs)-1]
		r.JournalHead = &JournalHead{Seq: last.Seq, Hash: last.Hash}
	}
	return r, nil
}

// List returns summaries newest first: at most limit, older than before.
func (m *Manager) List(limit int, before string) ([]Summary, string, error) {
	if limit < 1 || limit > 100 {
		return nil, "", refuse("invalid", "limit must be 1–100")
	}
	if before != "" && !hostbuild.ValidBuildID(before) {
		return nil, "", refuse("invalid", "invalid build ID %q", before)
	}
	m.mu.Lock()
	if err := m.readyLocked(); err != nil {
		m.mu.Unlock()
		return nil, "", err
	}
	js := m.allLocked()
	m.mu.Unlock()
	js = newestFirst(js)
	out := []Summary{}
	next := ""
	skipping := before != ""
	for _, j := range js {
		id := filepath.Base(j.Dir())
		if skipping {
			skipping = id != before
			continue
		}
		if len(out) == limit {
			next = out[len(out)-1].ID
			break
		}
		liveBefore := m.liveOf(id)
		s, err := m.summary(j)
		if err != nil {
			s = Summary{ID: id, State: "UNCERTAIN", Outcome: "unreadable"}
		}
		diagnose(&s, liveBefore, m.liveOf(id))
		s.Journal = journalStatus(j)
		out = append(out, s)
	}
	return out, next, nil
}

// Status is the configuration resource's build part (§13.2).
type Status struct {
	Current       *Summary            `json:"current"`
	LastSucceeded *Summary            `json:"lastSucceeded"`
	Admission     hostbuild.Admission `json:"admission"`
}

// Status returns the current and last SUCCEEDED builds and admission.
func (m *Manager) Status() Status {
	var st Status
	adm, err := m.Admission()
	if err != nil {
		adm = hostbuild.Admission{State: hostbuild.AdmissionBlocked, Reason: "admission can't be decided: " + err.Error()}
	}
	st.Admission = adm
	list, _, _ := m.List(100, "")
	for i := range list {
		s := list[i]
		if st.Current == nil {
			st.Current = &s
		}
		if s.State == hostbuild.StateSucceeded && s.Final() && st.LastSucceeded == nil && (s.Journal == nil || s.Journal.State != buildjournal.StateRefused.String()) {
			st.LastSucceeded = &s
		}
	}
	return st
}

// materialize rewrites record.json from the journal (temporary, fsync,
// rename, directory fsync). A failure is logged: record.json is never
// authoritative.
func (m *Manager) materialize(j *buildjournal.Journal) {
	b, err := m.recordBytes(j)
	if err == nil {
		err = writeFile(j.Dir(), RecordFile, b)
	}
	if err != nil {
		m.log().Warn("record.json not written", "build", filepath.Base(j.Dir()), "error", err)
	}
}

func (m *Manager) recordBytes(j *buildjournal.Journal) ([]byte, error) {
	r, err := m.record(j)
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding record: %w", err)
	}
	return append(b, '\n'), nil
}

// recordCurrent reports whether record.json equals the journal's replay.
func (m *Manager) recordCurrent(j *buildjournal.Journal) bool {
	want, err := m.recordBytes(j)
	if err != nil {
		return false
	}
	got, err := os.ReadFile(filepath.Join(j.Dir(), RecordFile))
	return err == nil && bytes.Equal(got, want)
}

func writeFile(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("%s: %w", name, err)
	}
	return syncDir(dir)
}

// Recover is startup recovery of every build (§2, §11.5, §12.3–12.4),
// before the API is served: each journal is verified (torn tails
// quarantined); realization is settled (Path B); a committed no-op is
// completed; roots are settled; record.json is regenerated where it
// differs (RECOVERY); then retention. It never re-runs a build and never
// moves one to SUCCEEDED except from committed evidence.
//
// R-S slice 1: it refuses unless the Manager's Owner holds the
// controller-wide ownership lock of Dir (owner.go), acquired by the
// controller before any journal is opened and retained for the process's
// life. It runs once per Manager. The Manager becomes usable (every
// journal-accessing entry point: readyLocked) only after every build was
// recovered; a failed Recover leaves it unusable (the controller then
// drops the Manager but keeps the Owner, run.go).
func (m *Manager) Recover(ctx context.Context) error {
	m.mu.Lock()
	if m.recovering {
		m.mu.Unlock()
		return errors.New("host build recovery already ran for this manager")
	}
	m.recovering = true
	if !m.Owner.Held() || filepath.Clean(m.Owner.Dir()) != filepath.Clean(m.Dir) {
		m.mu.Unlock()
		return errors.New("host build recovery needs the held ownership lock of its state directory (buildctl.AcquireOwner)")
	}
	m.base = ctx
	m.journals = map[string]*buildjournal.Journal{}
	m.mu.Unlock()
	ents, err := os.ReadDir(m.buildsDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("builds: %w", err)
	}
	for _, e := range ents { // none if builds/ doesn't exist yet
		id := e.Name()
		if !e.IsDir() || !hostbuild.ValidBuildID(id) {
			continue
		}
		j, ver, err := buildjournal.Open(filepath.Join(m.buildsDir(), id), m.now, m.BootID)
		if err != nil {
			// Unreadable registration or journal: can't be loaded; the
			// domain is blocked by refusing every admission (fail closed).
			return fmt.Errorf("build %s: %w", id, err)
		}
		if ver.Quarantined != "" {
			m.log().WarnContext(ctx, "host build: torn journal tail quarantined", "build", id, "file", ver.Quarantined)
		}
		m.mu.Lock()
		m.journals[id] = j
		m.mu.Unlock()
		if j.Corrupt() != "" {
			m.log().WarnContext(ctx, "host build journal corrupt: blocks admission", "build", id, "reason", j.Corrupt())
			continue
		}
		if j.State() == buildjournal.StateMetadataDegraded {
			// R-S slice 4: a valid record beyond head.json is adopted
			// (journal fsynced, head.json repaired; no record written)
			// before any other recovery step. A failed repair refuses the
			// journal and stops recovery: host builds stay unavailable
			// until a restart repairs it.
			if err := j.RepairHead(); err != nil {
				return fmt.Errorf("build %s: adopting the journal record beyond head.json: %w", id, err)
			}
			m.log().InfoContext(ctx, "host build: journal record beyond head.json adopted; head.json repaired", "build", id, "records", ver.Records)
		}
		if _, err := m.Exec.Recover(j); err != nil {
			return fmt.Errorf("build %s: realization recovery: %w", id, err)
		}
		if err := m.completeNoop(j); err != nil {
			if !errors.Is(err, errNoopUnverified) {
				// Operational: the committed no-op can be neither completed
				// nor failed now. Recovery stops and host builds stay
				// unavailable (fail closed) until a restart completes it.
				return fmt.Errorf("build %s: completing the committed no-op: %w", id, err)
			}
			// Genuinely unverified: root recovery below ends it FAILED
			// interrupted-before-build (nothing was built).
			m.log().WarnContext(ctx, "host build: committed no-op does not verify", "build", id, "error", err)
		}
		if _, err := m.Roots.Recover(ctx, j); err != nil {
			return fmt.Errorf("build %s: root recovery: %w", id, err)
		}
		if !m.recordCurrent(j) {
			if _, statErr := os.Stat(filepath.Join(j.Dir(), RecordFile)); statErr == nil {
				if _, err := j.Append("RECOVERY", "recovery", 0, map[string]any{
					"decision": "record-regenerated", "observed": "record.json differed from the journal's replay",
				}); err != nil {
					return fmt.Errorf("build %s: %w", id, err)
				}
			}
			m.materialize(j)
		}
	}
	// Every build recovered: the Manager becomes usable (retention below
	// runs through the same guarded entry points as the API).
	m.mu.Lock()
	m.ready = true
	m.mu.Unlock()
	m.retention()
	return nil
}
