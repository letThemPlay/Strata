//go:build linux && (amd64 || arm64)

package hostroots

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// OutcomeInterruptedBeforeBuild is the terminal outcome of a build whose
// realization never started when the controller stopped (§12.4).
const OutcomeInterruptedBeforeBuild = "interrupted-before-build"

// linkState is the root-registration state of one link, from the journal.
type linkState struct {
	Kind, Link, Path string
	Intent           bool
	Created          bool
	Recovered        bool
	Failed           bool
	FailReason       string
	Released         bool
	Observation      string // last ROOT_MISSING / ROOT_TARGET_INVALID / ROOT_MISMATCH / ROOT_REREGISTERED
}

func (s *linkState) settled() bool { return s.Created || s.Failed }

// replayed is the journal's replay, kept as two separate dimensions.
type replayed struct {
	order []string
	links map[string]*linkState

	// Build execution (§12.4), from execution records only.
	state         string
	terminal      bool
	terminalState string
	outcome       string
	gate          bool
	clientExit    bool
	resolution    bool
	resolvedRel   bool // ROOTS_RELEASED after RESOLUTION
	corrupt       string

	pendingRelease []string // ROOTS_RELEASE_INTENT without a later ROOTS_RELEASED
	// pendingIncomplete is the preserved set (sorted) of the latest
	// RECOVERY release-incomplete journaled for the pending intent (nil if
	// none since that intent): what a retry of the same release already
	// recorded (O1).
	pendingIncomplete []string
	lastCleanup       *buildjournal.Record

	// noop is the committed NOOP record of a no-op build (5b-7, N51), nil
	// if none; finalCheck is true once FINAL_CHECK is journaled.
	noop       *buildjournal.Record
	finalCheck bool
	// recoverRoot is a recover-root intent (RECOVERY decision recover-root)
	// without ROOT_RECOVERED or ROOT_RECOVERY_REFUSED (§11.6, §12.4).
	recoverRoot *buildjournal.Record
}

func (m *Manager) replay(j *buildjournal.Journal) *replayed {
	return m.replayRecords(j.Corrupt(), j.Records())
}

// replayRecords replays recs, a snapshot of a journal whose corruption
// reason is corrupt.
func (m *Manager) replayRecords(corrupt string, recs []buildjournal.Record) *replayed {
	r := &replayed{links: map[string]*linkState{}, state: hostbuild.StatePending, corrupt: corrupt}
	get := func(l string) *linkState {
		s := r.links[l]
		if s == nil {
			s = &linkState{Link: l}
			r.links[l] = s
			r.order = append(r.order, l)
		}
		return s
	}
	for _, rec := range recs {
		switch rec.Type {
		case "STATE":
			if !r.terminal {
				r.state = rec.Str("to")
			}
		case "GATE":
			r.gate = true
		case "FINAL_CHECK":
			r.finalCheck = true
		case "NOOP":
			rc := rec
			r.noop = &rc
		case "ROOT_RECOVERED":
			// The build root was recreated and verified (§11.6): later
			// observations start afresh.
			get(rec.Str("link")).Observation = ""
			r.recoverRoot = nil
		case "ROOT_RECOVERY_REFUSED":
			r.recoverRoot = nil
		case "CLIENT_EXIT":
			r.clientExit = true
		case "TERMINAL":
			r.terminal, r.terminalState, r.outcome = true, rec.Str("state"), rec.Str("outcome")
			r.state = r.terminalState
		case "RESOLUTION":
			r.resolution = true
		case "ROOT_INTENT":
			s := get(rec.Str("link"))
			s.Kind, s.Path, s.Intent = rec.Str("kind"), rec.Str("path"), true
		case "ROOT_CREATED":
			s := get(rec.Str("link"))
			s.Created, s.Recovered = true, rec.Bool("recovered")
			if s.Path == "" {
				s.Path = rec.Str("path")
			}
		case "ROOT_FAILED":
			s := get(rec.Str("link"))
			s.Failed, s.FailReason = true, rec.Str("reason")
		case "ROOT_MISSING", "ROOT_TARGET_INVALID", "ROOT_MISMATCH", "ROOT_REREGISTERED":
			get(rec.Str("link")).Observation = rec.Type
		case "TMP_CLEANUP":
			rc := rec
			r.lastCleanup = &rc
		case "RECOVERY":
			if rec.Str("decision") == DecisionRecoverRoot {
				rc := rec
				r.recoverRoot = &rc
			}
			if rec.Str("decision") == decisionReleaseIncomplete && r.pendingRelease != nil {
				r.pendingIncomplete = sortedCopy(rec.Strs("preserved"))
			}
		case "ROOTS_RELEASE_INTENT":
			r.pendingRelease = rec.Strs("links")
			r.pendingIncomplete = nil
		case "ROOTS_RELEASED":
			for _, l := range rec.Strs("links") {
				get(l).Released = true
			}
			r.pendingRelease = nil
			r.pendingIncomplete = nil
			if r.resolution {
				r.resolvedRel = true
			}
		}
	}
	return r
}

// realizationStep is §12.4: not-started (no GATE), completed (CLIENT_EXIT),
// or uncertain (GATE without CLIENT_EXIT).
func (r *replayed) realizationStep() string {
	switch {
	case !r.gate:
		return "not-started"
	case r.clientExit:
		return "completed"
	}
	return "uncertain"
}

// BuildStatus is the build's execution status for admission. It is derived
// from execution records only: root-registration records never affect it
// (§11.5.2 rules 1 and 5).
func (m *Manager) BuildStatus(j *buildjournal.Journal) (hostbuild.BuildStatus, error) {
	id, err := buildID(j)
	if err != nil {
		return hostbuild.BuildStatus{}, err
	}
	r := m.replay(j)
	st := j.State()
	return hostbuild.BuildStatus{
		ID: id, State: r.state, Terminal: r.terminal, Resolution: r.resolution,
		RootsReleased: r.resolvedRel, JournalCorrupt: r.corrupt != "",
		JournalRefused:  st == buildjournal.StateRefused,
		JournalDegraded: st == buildjournal.StateMetadataDegraded,
	}, nil
}

// RootReport is one link's registration state as reported (§11.5.2 rule 2).
type RootReport struct {
	Kind        string `json:"kind"`
	Link        string `json:"link"`
	Path        string `json:"path"`
	State       string `json:"state"` // created | failed | released | unresolved
	Recovered   bool   `json:"recovered,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Observation string `json:"observation,omitempty"`
}

// Report is a build's status: execution and roots, separately.
type Report struct {
	ID          string       `json:"id"`
	Corrupt     string       `json:"journalCorrupt,omitempty"`
	State       string       `json:"state"`
	Terminal    bool         `json:"terminal"`
	Outcome     string       `json:"outcome,omitempty"`
	Realization string       `json:"realization"`
	Resolution  bool         `json:"resolution"`
	Roots       []RootReport `json:"roots"`
	Notes       []string     `json:"notes,omitempty"`
}

// Status reports the build from its journal (no filesystem or Nix access).
func (m *Manager) Status(j *buildjournal.Journal) (Report, error) {
	return m.StatusOf(j, j.Records())
}

// StatusOf is Status over recs, one snapshot of j's records (j.Records()),
// so that a caller can derive everything it reports from the same
// snapshot.
func (m *Manager) StatusOf(j *buildjournal.Journal, recs []buildjournal.Record) (Report, error) {
	id, err := buildID(j)
	if err != nil {
		return Report{}, err
	}
	r := m.replayRecords(j.Corrupt(), recs)
	rep := Report{
		ID: id, Corrupt: r.corrupt, State: r.state, Terminal: r.terminal, Outcome: r.outcome,
		Realization: r.realizationStep(), Resolution: r.resolution, Roots: []RootReport{},
	}
	for _, l := range r.order {
		s := r.links[l]
		rr := RootReport{Kind: s.Kind, Link: l, Path: s.Path, Recovered: s.Recovered, Observation: s.Observation}
		switch {
		case s.Released:
			rr.State = "released"
		case s.Created:
			rr.State = "created"
		case s.Failed:
			rr.State, rr.Reason = "failed", s.FailReason
		default:
			rr.State = "unresolved"
		}
		rep.Roots = append(rep.Roots, rr)
	}
	return rep, nil
}

// Admission is the D10 decision over every build in the domain (§9.4),
// from execution status only.
func (m *Manager) Admission(journals []*buildjournal.Journal) (hostbuild.Admission, error) {
	var st []hostbuild.BuildStatus
	for _, j := range journals {
		s, err := m.BuildStatus(j)
		if err != nil {
			return hostbuild.Admission{}, err
		}
		st = append(st, s)
	}
	a, err := hostbuild.Admit(st)
	if err != nil {
		return a, fmt.Errorf("admission: %w", err)
	}
	return a, nil
}

// Recover is the startup recovery of one build (§11.5, §11.5.1, §11.5.2,
// §11.4, §12.4), run before the API is served. A corrupt journal is never
// touched. Every step is idempotent; a crash at any point leaves a state
// the next run settles the same way.
func (m *Manager) Recover(ctx context.Context, j *buildjournal.Journal) (Report, error) {
	if j.Corrupt() != "" {
		rep, err := m.Status(j)
		rep.Notes = append(rep.Notes, "journal-corrupt: not touched")
		return rep, err
	}
	if err := writable(j); err != nil {
		// Refused in this process (R-S slice 3): nothing is touched; the
		// caller stops; a new process recovers from the files.
		return Report{}, err
	}
	id, err := buildID(j)
	if err != nil {
		return Report{}, err
	}
	var notes []string

	// 1. Interrupted registrations (§11.5.1), in journal order.
	r := m.replay(j)
	for _, l := range r.order {
		s := r.links[l]
		if !s.Intent || s.settled() {
			continue
		}
		switch {
		case s.Kind == KindOutput && (r.gate || r.hasKind(KindBuild)):
			// A no-op output root never coexists with realization: such a
			// journal is not a no-op build's; fail closed (§11.8).
			notes = append(notes, fmt.Sprintf("%s: output-root intent in a journal with realization records; unresolved, preserved", l))
			continue
		case s.Kind != KindInput && s.Kind != KindOutput:
			notes = append(notes, fmt.Sprintf("%s: %s intent unresolved (§21 item 10); not recovered", l, s.Kind))
			continue
		}
		if note, err := m.settleIntent(ctx, j, id, s); err != nil {
			return Report{}, err
		} else if note != "" {
			notes = append(notes, note)
		}
	}

	// 2. An interrupted release is completed (§11.4). If it stays
	// incomplete (a link that isn't Strata's own is kept), step 4 doesn't
	// retry the same pending release in this startup (O1).
	retried := false
	if r = m.replay(j); len(r.pendingRelease) > 0 {
		res, err := m.Release(j)
		if err != nil {
			return Report{}, err
		}
		retried = !res.Complete
	}

	// 3. Realization step (§12.4); root state is not an input.
	r = m.replay(j)
	if !r.terminal {
		switch r.realizationStep() {
		case "not-started":
			if err := appendRec(j, "STATE", "recovery", map[string]any{"from": r.state, "to": hostbuild.StateFailed}); err != nil {
				return Report{}, err
			}
			faultpoint.Hit("recover-after-state")
			if err := appendRec(j, "TERMINAL", "recovery", map[string]any{
				"state": hostbuild.StateFailed, "outcome": OutcomeInterruptedBeforeBuild,
			}); err != nil {
				return Report{}, err
			}
		case "uncertain":
			notes = append(notes, "realization uncertain (GATE without CLIENT_EXIT): Path B classification required (stage 5b-6); left unchanged")
		}
		if r.noop != nil && r.realizationStep() == "not-started" {
			notes = append(notes, "no-op committed (NOOP) without TERMINAL and not completed by the controller: FAILED interrupted-before-build; nothing was built")
		}
	}

	// 4. Release after the terminal state: input roots of SUCCEEDED and
	// FAILED builds (and the build root of FAILED ones); all roots after a
	// completed resolution. Unresolved UNCERTAIN builds keep every root.
	r = m.replay(j)
	if r.terminal && (!retried || len(r.pendingRelease) == 0) {
		var kinds []string
		switch {
		case r.terminalState == hostbuild.StateFailed:
			kinds = []string{KindInput, KindBuild, KindOutput}
		case r.terminalState == hostbuild.StateSucceeded:
			kinds = []string{KindInput}
		case r.terminalState == hostbuild.StateUncertain && r.resolution && !r.resolvedRel:
			// §9.3: after RESOLUTION, ROOTS_RELEASED must be journaled
			// even if no root remains, or admission stays blocked.
			if _, err := m.Release(j, KindInput, KindBuild); err != nil {
				return Report{}, err
			}
		}
		if kinds != nil && m.hasUnreleased(r, kinds) {
			if _, err := m.Release(j, kinds...); err != nil {
				return Report{}, err
			}
		}
	}

	// 4b. An interrupted recover-root (§11.6, §12.4): V holds → completed;
	// otherwise not-started (the operator may retry). Nothing is created.
	if r = m.replay(j); r.recoverRoot != nil {
		if note, err := m.settleRecoverRoot(ctx, j, r.recoverRoot); err != nil {
			return Report{}, err
		} else if note != "" {
			notes = append(notes, note)
		}
	}

	// 5. Roots that should exist (created, not released): §11.5 table.
	r = m.replay(j)
	for _, l := range r.order {
		s := r.links[l]
		if !s.Created || s.Released {
			continue
		}
		if note, err := m.checkCreated(ctx, j, s); err != nil {
			return Report{}, err
		} else if note != "" {
			notes = append(notes, note)
		}
	}

	// 6. Temporary links attributable to this build; the per-build
	// directory is removed only if it is empty and nothing of the build
	// still needs it (no unreleased created root, no unresolved intent).
	if _, err := m.CleanupTemporary(j); err != nil {
		return Report{}, err
	}
	if r = m.replay(j); r.terminal && !m.needsDir(r) {
		m.removeDirIfEmpty(id)
	}
	rep, err := m.Status(j)
	rep.Notes = append(rep.Notes, notes...)
	return rep, err
}

func (m *Manager) needsDir(r *replayed) bool {
	for _, l := range r.order {
		s := r.links[l]
		if s.Kind == KindInput && ((s.Created && !s.Released) || (s.Intent && !s.settled())) {
			return true
		}
	}
	return false
}

func (m *Manager) hasUnreleased(r *replayed, kinds []string) bool {
	for _, l := range r.order {
		s := r.links[l]
		for _, k := range kinds {
			if s.Kind == k && s.Created && !s.Released {
				return true
			}
		}
	}
	return false
}

func (m *Manager) observe(j *buildjournal.Journal, s *linkState, typ string, extra map[string]any) error {
	if s.Observation == typ {
		return nil // already journaled; unchanged
	}
	p := map[string]any{"link": s.Link, "path": s.Path}
	for k, v := range extra {
		p[k] = v
	}
	err := appendRec(j, typ, "recovery", p)
	return err
}

func describe(e entry) string {
	switch {
	case !e.Exists:
		return "absent"
	case e.Symlink:
		return fmt.Sprintf("symlink owner %d -> %s", e.Owner, e.Target)
	}
	return fmt.Sprintf("type %#o owner %d", e.Mode, e.Owner)
}

// settleIntent is §11.5.1 for one input intent without a result.
func (m *Manager) settleIntent(ctx context.Context, j *buildjournal.Journal, id string, s *linkState) (string, error) {
	unresolved := func(why string) (string, error) {
		err := appendRec(j, "RECOVERY", "recovery", map[string]any{"link": s.Link, "decision": "unresolved", "observed": why})
		return fmt.Sprintf("%s: registration unresolved (%s)", s.Link, why), err
	}
	// Step 1: validate the intent against this build.
	if !nixexecValid(s.Path) || s.Link != m.intendedLink(j, id, s) {
		return unresolved("intent does not name this build's link for a valid store path")
	}
	// Step 2: inspect without following links.
	d, ok, err := m.openLinkDirMaybe(s.Link)
	if err != nil {
		return unresolved(err.Error())
	}
	var e entry
	if ok {
		e, err = d.inspect(filepath.Base(s.Link))
		d.close()
		if err != nil {
			return unresolved(err.Error())
		}
	}
	// Step 3: absent → not created.
	if !e.Exists {
		if _, err := m.CleanupTemporary(j); err != nil {
			return "", err
		}
		if s.Kind == KindOutput {
			if err := m.cleanupOutputTemporary(j, id, s); err != nil {
				return "", err
			}
		}
		reason := ReasonInterruptedNotCreated
		if s.Observation == "ROOT_TARGET_INVALID" {
			// Crash after step 5's unlink, before its ROOT_FAILED.
			reason = ReasonTargetInvalid
		}
		err := appendRec(j, "ROOT_FAILED", "recovery", map[string]any{"link": s.Link, "reason": reason})
		return "", err
	}
	// Step 4: must be Strata's own link to exactly P.
	if !e.isOwnLink(m.UID, s.Path) {
		if err := m.observe(j, s, "ROOT_MISMATCH", map[string]any{"observed": describe(e)}); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s: ROOT_MISMATCH (%s); preserved, unresolved", s.Link, describe(e)), nil
	}
	// Step 5: P's validity, independently.
	valid, err := m.Nix.CheckValidity(ctx, s.Path)
	if err != nil {
		return unresolved("validity check failed: " + err.Error())
	}
	faultpoint.Hit("recover-after-validity")
	if !valid {
		if err := m.observe(j, s, "ROOT_TARGET_INVALID", nil); err != nil {
			return "", err
		}
		if err := m.removeOwnLink(id, s.Link, s.Path); err != nil {
			return unresolved("removing the link to an invalid path: " + err.Error())
		}
		faultpoint.Hit("recover-after-unlink")
		err := appendRec(j, "ROOT_FAILED", "recovery", map[string]any{"link": s.Link, "reason": ReasonTargetInvalid})
		return "", err
	}
	// Steps 6–8: re-register with every guard (guard 7 re-checked here:
	// Nix would replace a link to another path), verify, then ROOT_CREATED.
	if err := m.precheck(id, s.Link, s.Path); err != nil {
		return unresolved("guard 7: " + err.Error())
	}
	if err := appendRec(j, "RECOVERY", "recovery", map[string]any{"link": s.Link, "decision": "re-register", "observed": describe(e)}); err != nil {
		return "", err
	}
	before, aerr := m.attest()
	if aerr != nil {
		return unresolved("attestation before re-registration: " + aerr.Error())
	}
	reason, keep := m.registerAndVerify(ctx, s.Link, s.Path)
	faultpoint.Hit("recover-after-register")
	if reason != "" && keep {
		return unresolved(reason) // N45: re-verified at the next recovery
	}
	if reason == "" {
		// N53: the re-registration was answered by the attested daemon
		// instance; otherwise no ROOT_CREATED from the earlier evidence.
		if after, err := m.attest(); err != nil || after != before {
			return unresolved(fmt.Sprintf("attestation changed during re-registration (%s → %s, %v)", before, after, err))
		}
	}
	if reason != "" {
		// Step 9.
		if err := m.removeOwnLink(id, s.Link, s.Path); err != nil {
			if errors.Is(err, errNotOurs) {
				return unresolved("after a failed re-registration the entry is no longer Strata's link")
			}
			return unresolved(err.Error())
		}
		faultpoint.Hit("recover-after-unlink")
		err := appendRec(j, "ROOT_FAILED", "recovery", map[string]any{"link": s.Link, "reason": reason})
		return "", err
	}
	faultpoint.Hit("recover-after-verify")
	err = appendRec(j, "ROOT_CREATED", "recovery", map[string]any{"link": s.Link, "path": s.Path, "recovered": true})
	return "", err
}

// checkCreated is the §11.5 table for a root with ROOT_CREATED.
func (m *Manager) checkCreated(ctx context.Context, j *buildjournal.Journal, s *linkState) (string, error) {
	d, err := openChain(m.StateDir, m.UID, relComponents(m.StateDir, filepath.Dir(s.Link))...)
	var e entry
	switch {
	case errors.Is(err, syscall.ENOENT):
	case err != nil:
		return fmt.Sprintf("%s: can't be inspected: %v", s.Link, err), nil
	default:
		e, err = d.inspect(filepath.Base(s.Link))
		d.close()
		if err != nil {
			return fmt.Sprintf("%s: can't be inspected: %v", s.Link, err), nil
		}
	}
	switch {
	case !e.Exists:
		// Never recreated at startup (§11.5 row 4).
		return s.Link + ": ROOT_MISSING", m.observe(j, s, "ROOT_MISSING", nil)
	case !e.isOwnLink(m.UID, s.Path):
		return s.Link + ": ROOT_MISMATCH", m.observe(j, s, "ROOT_MISMATCH", map[string]any{"observed": describe(e)})
	}
	valid, err := m.Nix.CheckValidity(ctx, s.Path)
	if err != nil {
		return fmt.Sprintf("%s: validity unknown: %v", s.Link, err), nil
	}
	if !valid {
		return s.Link + ": ROOT_TARGET_INVALID", m.observe(j, s, "ROOT_TARGET_INVALID", nil)
	}
	if err := m.Verify(ctx, s.Link, s.Path); err == nil {
		return "", nil
	}
	// Link correct, P valid, not a verified root: the automatic entry is
	// missing. Re-register the same link (protective only; §11.5 row 2
	// applies to every root with a durable ROOT_CREATED, whatever its kind).
	if err := m.precheckLink(s.Link, s.Path); err != nil {
		return fmt.Sprintf("%s: not re-registered: %v", s.Link, err), nil
	}
	before, aerr := m.attest()
	if aerr != nil {
		return fmt.Sprintf("%s: not re-registered: attestation: %v", s.Link, aerr), nil
	}
	if reason, _ := m.registerAndVerify(ctx, s.Link, s.Path); reason != "" {
		return fmt.Sprintf("%s: re-registration failed: %s", s.Link, reason), nil
	}
	if after, err := m.attest(); err != nil || after != before {
		return fmt.Sprintf("%s: re-registered, but the attestation changed meanwhile (%s → %s, %v); not recorded", s.Link, before, after, err), nil
	}
	err = appendRec(j, "ROOT_REREGISTERED", "recovery", map[string]any{"link": s.Link, "path": s.Path})
	return "", err
}

func nixexecValid(p string) bool { return hostbuild.ValidStorePath(p) && !strings.ContainsAny(p, "^!") }
