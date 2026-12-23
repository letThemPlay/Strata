//go:build linux && (amd64 || arm64)

package hostroots

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// The no-op output root (5b-7, design addendum §11.8) and `recover-root`
// (§11.6).
//
// An output root (KindOutput) is the no-op build's `<gcroots>/builds/<id>`
// → its registered output. It is created by the §5.3 registration
// mechanism with every guard (K5 contract, N45, V, the automatic entry),
// never by realization: registration can't build ([C] §5.3; [D] K5). Its
// interrupted intent is therefore settled exactly like an input root's
// (§11.5.1), in the shared builds directory, and only in a journal without
// realization records (no GATE, no KindBuild intent). A KindBuild intent
// is never settled by startup recovery (§11.5.2 rule 7, RS5).

// DecisionRecoverRoot is the RECOVERY decision journaled as the intent of a
// recover-root operation, before it runs Nix (§12.4).
const DecisionRecoverRoot = "recover-root"

// hasKind: the journal has an intent of kind.
func (r *replayed) hasKind(kind string) bool {
	for _, l := range r.order {
		if s := r.links[l]; s.Intent && s.Kind == kind {
			return true
		}
	}
	return false
}

// intendedLink is the only link an intent of s's kind may name for this
// build: its input link, or (output) its build link for the registered
// output. "" for any other kind or a mismatching output path.
func (m *Manager) intendedLink(j *buildjournal.Journal, id string, s *linkState) string {
	switch s.Kind {
	case KindInput:
		return m.InputLink(id, s.Path)
	case KindOutput:
		reg, err := j.Registration()
		if err != nil || reg.OutPath != s.Path {
			return ""
		}
		return m.BuildLink(id)
	}
	return ""
}

// attest returns the current daemon invocation of the accepted attestation
// ("" with no error if Attest is unset: unit tests of earlier stages).
func (m *Manager) attest() (string, error) {
	if m.Attest == nil {
		return "", nil
	}
	inv, err := m.Attest()
	if err != nil {
		return "", fmt.Errorf("daemon attestation: %w", err)
	}
	if inv == "" {
		return "", errors.New("daemon attestation: no invocation")
	}
	return inv, nil
}

// RegisterOutputRoot registers the no-op build's output root (§11.8):
// `<gcroots>/builds/<id>` → path, which must be the build's registered
// output. It is refused (nothing written) in a journal with realization
// records, or if the build root already has a registration. check is as
// for RegisterInputChecked (N53).
func (m *Manager) RegisterOutputRoot(ctx context.Context, j *buildjournal.Journal, path string, check func() error) (string, error) {
	reg, err := j.Registration()
	if err != nil {
		return "", fmt.Errorf("build registration: %w", err)
	}
	if !nixexec.ValidStorePath(path) || path != reg.OutPath {
		return "", fmt.Errorf("%w: %q is not the build's registered output", ErrRefused, path)
	}
	link := m.BuildLink(reg.BuildID)
	r := m.replay(j)
	switch {
	case r.gate || r.hasKind(KindBuild):
		return "", fmt.Errorf("%w: the build has realization records; an output root is only for a no-op build", ErrRefused)
	case r.links[link] != nil:
		return "", fmt.Errorf("%w: build root %s already has a registration", ErrRefused, link)
	}
	if err := m.register(ctx, j, KindOutput, link, path, check); err != nil {
		return "", err
	}
	return link, nil
}

// cleanupOutputTemporary removes, from the shared builds directory, only
// Nix's temporary links `<id>.tmp-<pid>-<n>` of this build's own output
// intent whose target is exactly the intent's path (§11.7 rules 1–5 with
// the build root's directory). Nothing else there is inspected or removed.
func (m *Manager) cleanupOutputTemporary(j *buildjournal.Journal, id string, s *linkState) error {
	d, ok, err := m.openLinkDirMaybe(s.Link)
	if err != nil || !ok {
		return err
	}
	defer d.close()
	names, err := d.names()
	if err != nil {
		return err
	}
	sort.Strings(names)
	bases := map[string]string{id: s.Path}
	var removed, remaining []string
	for _, name := range names {
		if !strings.HasPrefix(name, id+".tmp-") {
			continue
		}
		if path, ok := attribute(name, bases); ok && m.removeTemporary(d, name, path) {
			removed = append(removed, name)
		} else {
			remaining = append(remaining, name)
		}
	}
	if len(removed) == 0 && len(remaining) == 0 {
		return nil
	}
	return appendRec(j, "RECOVERY", "recovery", map[string]any{
		"link": s.Link, "decision": "output-tmp-cleanup", "removed": orEmpty(removed), "remaining": orEmpty(remaining),
	})
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// RootRecovery is the result of RecoverRoot.
type RootRecovery struct {
	Link     string `json:"link"`
	Path     string `json:"path"`
	Verified bool   `json:"verified"`
	Changed  bool   `json:"changed"`
}

// ErrNotNeeded reports that the root already verifies: nothing to do.
var ErrNotNeeded = errors.New("the root is already valid")

// RecoverRoot is the mechanical part of recover-root (§11.6 conditions 7–9)
// for a created, unreleased build or output root `link` → `path` of a
// build the caller has found eligible (conditions 1–6 are the caller's).
// If V already holds: ErrNotNeeded, nothing written. Otherwise: the intent
// RECOVERY {decision: recover-root, uid, link, path}; guard 7 (absent, or
// Strata's own link to exactly path); the §5.3 registration with every
// guard; V and the automatic entry; the attestation unchanged around it
// (N53); then ROOT_RECOVERED {uid, link, path}. Any failure journals
// ROOT_RECOVERY_REFUSED {uid, condition} and removes nothing: the operator
// may retry (§12.4). It never roots another path and never builds.
func (m *Manager) RecoverRoot(ctx context.Context, j *buildjournal.Journal, uid int64, link, path string) (RootRecovery, error) {
	res := RootRecovery{Link: link, Path: path}
	r := m.replay(j)
	s := r.links[link]
	if j.Corrupt() != "" {
		return res, fmt.Errorf("%w: journal-corrupt", ErrRefused)
	}
	if err := writable(j); err != nil {
		// Refused, or head.json's repair failed (which refuses it): not
		// ErrRefused (an operator refusal journals); nothing written.
		return res, err
	}
	switch {
	case s == nil || !s.Created || s.Released || s.Path != path || (s.Kind != KindBuild && s.Kind != KindOutput):
		return res, fmt.Errorf("%w: %s is not a created, unreleased build root of %s", ErrRefused, link, path)
	case r.recoverRoot != nil:
		return res, fmt.Errorf("%w: an earlier recover-root is unsettled", ErrRefused)
	}
	if err := m.Verify(ctx, link, path); err == nil {
		res.Verified = true
		return res, ErrNotNeeded
	}
	refuse := func(cond string) (RootRecovery, error) {
		if err := appendRec(j, "ROOT_RECOVERY_REFUSED", "recover-root", map[string]any{"uid": uid, "condition": cond}); err != nil {
			return res, err
		}
		return res, fmt.Errorf("%w: %s", ErrRefused, cond)
	}
	if err := m.precheckLink(link, path); err != nil {
		return refuse("guard 7: " + err.Error())
	}
	before, err := m.attest()
	if err != nil {
		return refuse(err.Error())
	}
	valid, err := m.Nix.CheckValidity(ctx, path)
	switch {
	case err != nil:
		return refuse("validity: " + err.Error())
	case !valid:
		return refuse(path + " is not valid: an absent output is never re-rooted")
	}
	if err := appendRec(j, "RECOVERY", "recover-root", map[string]any{
		"decision": DecisionRecoverRoot, "uid": uid, "link": link, "path": path,
	}); err != nil {
		return res, err
	}
	faultpoint.Hit("recover-root-after-intent")
	if reason, _ := m.registerAndVerify(ctx, link, path); reason != "" {
		return refuse(reason)
	}
	if after, err := m.attest(); err != nil || after != before {
		return refuse(fmt.Sprintf("the daemon attestation changed during recovery (%s → %s, %v)", before, after, err))
	}
	faultpoint.Hit("recover-root-after-verify")
	if err := appendRec(j, "ROOT_RECOVERED", "recover-root", map[string]any{"uid": uid, "link": link, "path": path}); err != nil {
		return res, err
	}
	res.Verified, res.Changed = true, true
	return res, nil
}

// settleRecoverRoot settles an interrupted recover-root at startup
// (§12.4): V(Lk, P) holds → ROOT_RECOVERED; otherwise
// ROOT_RECOVERY_REFUSED (not-started; the operator may retry). It never
// registers anything.
func (m *Manager) settleRecoverRoot(ctx context.Context, j *buildjournal.Journal, rec *buildjournal.Record) (string, error) {
	link, path := rec.Str("link"), rec.Str("path")
	uid, _ := rec.Payload["uid"].(int64)
	if err := m.Verify(ctx, link, path); err == nil {
		err := appendRec(j, "ROOT_RECOVERED", "recovery", map[string]any{"uid": uid, "link": link, "path": path, "settledAtStartup": true})
		return link + ": interrupted recover-root settled: the root verifies", err
	} else {
		cond := "interrupted; at startup the root does not verify: " + err.Error()
		if err := appendRec(j, "ROOT_RECOVERY_REFUSED", "recovery", map[string]any{"uid": uid, "condition": truncateNote(cond)}); err != nil {
			return "", err
		}
		return link + ": interrupted recover-root not completed", nil
	}
}

func truncateNote(s string) string {
	if len(s) > 400 {
		return s[:400]
	}
	return s
}

// OutputLink is the logical link of a no-op build's output root (the same
// path as its build root, §11.8).
func (m *Manager) OutputLink(id string) string {
	return filepath.Join(m.StateDir, "gcroots", "builds", id)
}
