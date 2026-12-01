//go:build linux && (amd64 || arm64)

package buildctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// Retain is how many SUCCEEDED builds keep their build root (§11.4).
const Retain = 3

// Resolve resolves an UNCERTAIN build (§9.3). One resolve or recover-root
// runs at a time (409 busy).
func (m *Manager) Resolve(ctx context.Context, id string, uid int64) (hostexec.Resolution, error) {
	j, err := m.journal(id)
	if err != nil {
		return hostexec.Resolution{}, err
	}
	if !m.opMu.TryLock() {
		return hostexec.Resolution{}, refuse(CodeBusy, "another resolve or recover-root is running")
	}
	defer m.opMu.Unlock()
	defer m.materialize(j)
	plan, perr := loadPlan(j)
	if perr != nil && j.Corrupt() == "" && replay(j).terminalState == hostbuild.StateUncertain {
		return hostexec.Resolution{}, &Refusal{Code: CodeEstablished, Reason: "the build's plan can't be read: " + perr.Error()}
	}
	res, err := m.Exec.Resolve(ctx, j, plan, uid)
	var re *hostexec.ResolveError
	if errors.As(err, &re) {
		return res, &Refusal{Code: re.Code, Reason: re.Error(), Conditions: re.Conditions}
	}
	return res, err //nolint:wrapcheck // described by hostexec
}

// RootResult is a recover-root result (§13.2).
type RootResult struct {
	ID      string                 `json:"id"`
	Root    hostroots.RootRecovery `json:"root"`
	Changed bool                   `json:"changed"`
	Note    string                 `json:"note,omitempty"`
}

// RecoverRoot recreates the build root of a SUCCEEDED build (§11.6), only
// if every condition is established; otherwise 409 not-eligible naming the
// condition, journaled as ROOT_RECOVERY_REFUSED, nothing else changed.
func (m *Manager) RecoverRoot(ctx context.Context, id string, uid int64) (RootResult, error) {
	j, err := m.journal(id)
	if err != nil {
		return RootResult{}, err
	}
	if !m.opMu.TryLock() {
		return RootResult{}, refuse(CodeBusy, "another resolve or recover-root is running")
	}
	defer m.opMu.Unlock()
	defer m.materialize(j)
	link, path, cond := m.rootEligibility(ctx, j)
	if cond != "" {
		if j.Corrupt() == "" {
			if _, err := j.Append("ROOT_RECOVERY_REFUSED", "recover-root", 0, map[string]any{"uid": uid, "condition": truncate(cond, 512)}); err != nil {
				return RootResult{}, fmt.Errorf("journaling ROOT_RECOVERY_REFUSED: %w", err)
			}
		}
		return RootResult{}, refuse(CodeNotEligible, "%s", cond)
	}
	rr, err := m.Roots.RecoverRoot(ctx, j, uid, link, path)
	switch {
	case errors.Is(err, hostroots.ErrNotNeeded):
		return RootResult{ID: id, Root: rr, Changed: false, Note: "the root is already valid; nothing to do"}, nil
	case errors.Is(err, hostroots.ErrRefused):
		return RootResult{}, refuse(CodeNotEligible, "%v", err)
	case err != nil:
		return RootResult{}, err //nolint:wrapcheck // described by hostroots
	}
	return RootResult{ID: id, Root: rr, Changed: true}, nil
}

// rootEligibility checks §11.6 conditions 1–7 (8 and 9 are
// hostroots.RecoverRoot's). It returns the build root and its path, or the
// first condition not established.
func (m *Manager) rootEligibility(ctx context.Context, j *buildjournal.Journal) (string, string, string) {
	// 1. The journal verifies and record.json equals its replay.
	if c := j.Corrupt(); c != "" {
		return "", "", "1: journal-corrupt: " + c
	}
	if !m.recordCurrent(j) {
		return "", "", "1: record.json differs from the journal's replay"
	}
	reg, err := j.Registration()
	if err != nil {
		return "", "", "1: registration: " + err.Error()
	}
	// 7 (first part), checked before the others: an unresolved root intent
	// is named whatever the build's state (RS4; such an intent exists only
	// in a build that never reached BUILDING, §11.5.2 rule 5).
	rep, err := m.Roots.Status(j)
	if err != nil {
		return "", "", "7: " + err.Error()
	}
	for _, r := range rep.Roots {
		if r.State == "unresolved" {
			return "", "", "7: root registration unresolved: " + r.Link + " → " + r.Path
		}
	}
	v := replay(j)
	// 2. SUCCEEDED, with its committed evidence verifying.
	if !v.terminal || v.terminalState != hostbuild.StateSucceeded {
		return "", "", fmt.Sprintf("2: the build is %s %s, not SUCCEEDED (recover-root never applies to FAILED, UNCERTAIN or resolved builds)", v.state, v.outcome)
	}
	recorded := ""
	switch {
	case v.noop != nil:
		n, _ := v.noop.Payload["n"].(int64)
		data, err := readCommitted(j.Dir(), "noop", n, v.noop.Str("sha256"))
		if err != nil {
			return "", "", "2: no-op evidence: " + err.Error()
		}
		var ev NoopEvidence
		if json.Unmarshal(data, &ev) != nil || !ev.OutputValid || !ev.RootVerified {
			return "", "", "2: the no-op evidence does not record a verified no-op"
		}
		recorded = ev.OutPath
	case v.evidenceN > 0:
		data, err := readCommitted(j.Dir(), "evidence", v.evidenceN, v.evidenceSha)
		if err != nil {
			return "", "", "2: evidence: " + err.Error()
		}
		ev, err := hostbuild.DecodeEvidence(data)
		if err != nil {
			return "", "", "2: evidence: " + err.Error()
		}
		if c := hostbuild.Classify(ev); c.State != hostbuild.StateSucceeded {
			return "", "", "2: the committed evidence does not classify SUCCEEDED"
		}
		if ev.Output != nil && ev.Output.Readlink != nil {
			recorded = *ev.Output.Readlink
		}
	default:
		return "", "", "2: no committed evidence"
	}
	// 3. The registration binds this node, the repository, the epoch and
	// generation, and the domain this controller serves.
	// (Configuration, not the current target: a SUCCEEDED build's root
	// may be recovered whatever the target is now.)
	id := reg.Identity
	switch {
	case id == nil:
		return "", "", "3: the registration has no build identity"
	case !hostbuild.ValidBuildID(reg.BuildID) || id.TargetEpoch == "" || id.TargetGeneration == 0:
		return "", "", "3: the registration's target epoch or generation is missing"
	case m.Node == "" || id.Node != m.Node || id.Repository != m.Repository:
		return "", "", fmt.Sprintf("3: the registration is for node %s, repository %s; this controller serves %s, %s", id.Node, id.Repository, m.Node, m.Repository)
	}
	// 4. The output is the registered one and the one SC8 recorded.
	if reg.OutPath != id.OutPath || recorded != reg.OutPath {
		return "", "", fmt.Sprintf("4: the output to root (%s) is not the recorded output (%s)", reg.OutPath, recorded)
	}
	// 5. Valid now.
	valid, err := m.Nix.CheckValidity(ctx, reg.OutPath)
	switch {
	case err != nil:
		return "", "", "5: validity: " + err.Error()
	case !valid:
		return "", "", "5: " + reg.OutPath + " is not valid now (an absent output is never re-rooted)"
	}
	// 6. Within retention.
	if !m.retained(reg.BuildID) {
		return "", "", fmt.Sprintf("6: not one of the %d most recent SUCCEEDED builds", Retain)
	}
	// 7. Not released (unresolved intents: above).
	link := m.Roots.BuildLink(reg.BuildID)
	found := false
	for _, r := range rep.Roots {
		switch {
		case r.Link == link && r.State == "released":
			return "", "", "7: the build root was released (retention or superseded)"
		case r.Link == link && r.State == "created" && r.Path == reg.OutPath:
			found = true
		}
	}
	if !found {
		return "", "", "7: the build has no created build root"
	}
	return link, reg.OutPath, ""
}

// newestFirst orders builds by admission time (ADMITTED, nanoseconds),
// then by ID: IDs have one-second resolution.
func newestFirst(js []*buildjournal.Journal) []*buildjournal.Journal {
	out := slices.Clone(js)
	at := func(j *buildjournal.Journal) int64 {
		if recs := j.Records(); len(recs) > 0 {
			return recs[0].At
		}
		return 0
	}
	sort.SliceStable(out, func(a, b int) bool {
		if x, y := at(out[a]), at(out[b]); x != y {
			return x > y
		}
		return out[a].Dir() > out[b].Dir()
	})
	return out
}

// succeeded returns the SUCCEEDED builds' IDs, newest first.
func (m *Manager) succeeded() []string {
	m.mu.Lock()
	js := m.allLocked()
	m.mu.Unlock()
	var ids []string
	for _, j := range newestFirst(js) {
		if v := replay(j); j.Corrupt() == "" && v.terminal && v.terminalState == hostbuild.StateSucceeded {
			ids = append(ids, filepath.Base(j.Dir()))
		}
	}
	return ids
}

func (m *Manager) retained(id string) bool {
	ids := m.succeeded()
	for i, x := range ids {
		if x == id {
			return i < Retain
		}
	}
	return false
}

// retention releases the build roots of SUCCEEDED builds older than the
// Retain most recent ones (§11.4), with ROOTS_RELEASE_INTENT and
// ROOTS_RELEASED. Records are kept.
func (m *Manager) retention() {
	ids := m.succeeded()
	if len(ids) <= Retain {
		return
	}
	for _, id := range ids[Retain:] {
		j, err := m.journal(id)
		if err != nil {
			continue
		}
		rep, err := m.Roots.Status(j)
		if err != nil {
			continue
		}
		for _, r := range rep.Roots {
			if (r.Kind == hostroots.KindBuild || r.Kind == hostroots.KindOutput) && r.State == "created" {
				if _, err := m.Roots.Release(j, hostroots.KindBuild, hostroots.KindOutput); err != nil {
					m.log().Warn("retention: release failed", "build", id, "error", err)
				}
				m.materialize(j)
				break
			}
		}
	}
}
