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
	"strings"
	"sync"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// Retain is how many SUCCEEDED builds keep their build root (§11.4).
const Retain = 3

// Resolve outcomes beside hostexec's refusal codes (§13.2, D6).
const (
	// CodeInterrupted: a controller shutdown interrupted the resolve
	// before its evidence was complete (RESOLVE_INTERRUPTED).
	CodeInterrupted = hostexec.ResolveInterrupted
	// CodeUnavailable: not accepted, the controller is shutting down.
	CodeUnavailable = "unavailable"
)

// ErrDetached is returned when the request ended (its client disconnected)
// before the resolve completed: the resolve continues in the controller;
// its outcome is recorded in the build's journal (the record's resolution
// or lastResolve) and a repeated resolve reports it.
var ErrDetached = errors.New("the request ended before the resolve completed; it continues, and its outcome is recorded in the build's record")

// ErrNotAccepted is returned when the request had already ended (its
// client disconnected) before the resolve was accepted: nothing was started
// and nothing written.
var ErrNotAccepted = errors.New("the request ended before the resolve was accepted; nothing was started")

// ShutdownWait bounds how long a request interrupted by a controller
// shutdown waits for its resolve's recorded outcome (the window stops
// within one observation).
const ShutdownWait = 5 * time.Second

// Resolve resolves an UNCERTAIN build (§9.3). One resolve or recover-root
// runs at a time (409 busy).
//
// Lifetime (D6): once accepted, the resolve runs in the controller's
// context, never the request's: a client disconnect ends only the request
// (ErrDetached) and the resolve continues, holding opMu, to its recorded
// outcome. A controller shutdown cancels it: hostexec records
// RESOLVE_INTERRUPTED, and opMu is released only after that record's
// append returned. Acceptance is linearised with the controller's shutdown
// (accept, Shutdown): an accepted resolve is always one Shutdown waits for.
func (m *Manager) Resolve(ctx context.Context, id string, uid int64) (hostexec.Resolution, error) {
	j, err := m.journal(id)
	if err != nil {
		return hostexec.Resolution{}, err
	}
	if !m.opMu.TryLock() {
		return hostexec.Resolution{}, refuse(CodeBusy, "another resolve, recover-root or retention is running")
	}
	base := m.controllerCtx(ctx) // the operation runs in the controller's context, never the request's (D6)
	if err := m.accept(base, ctx, &m.ops); err != nil {
		m.opMu.Unlock()
		return hostexec.Resolution{}, err
	}
	// Accepted and registered: from here the resolve is the controller's.
	m.log().InfoContext(base, "host build resolve accepted", "build", id, "uid", uid)
	if m.afterAccept != nil {
		m.afterAccept()
	}
	type outcome struct {
		res hostexec.Resolution
		err error
	}
	done := make(chan outcome, 1)
	end := m.begin(id)
	go func() {
		defer m.ops.Done()
		res, err := m.resolve(base, j, uid)
		if err != nil && replay(j).resolution != nil {
			// RESOLUTION is durable, its release failed (startup
			// recovery completes it).
			m.releaseFailed(base, j, err)
		}
		end()
		// The outcome is durable (journaled) here. Materialize, release
		// opMu, and only then report it: whoever receives the outcome may
		// immediately start the next operation.
		m.materialize(j)
		m.opMu.Unlock()
		done <- outcome{res, err}
	}()
	select {
	case o := <-done:
		return o.res, o.err
	case <-ctx.Done():
	}
	if base.Err() == nil {
		return hostexec.Resolution{}, ErrDetached // the client left; the resolve continues
	}
	// Shutdown: the resolve records its interruption promptly.
	t := time.NewTimer(ShutdownWait)
	defer t.Stop()
	select {
	case o := <-done:
		return o.res, o.err
	case <-t.C:
		return hostexec.Resolution{}, ErrDetached
	}
}

// accept is the linearisation point between accepting an operation (a
// resolve, D6; a build's creation, Increment 22) and the controller's
// shutdown. Under acceptMu, either shutdown won (Shutdown set closing, or
// the controller's context has ended) and nothing is registered, or the
// operation is registered in wg (ops for a resolve or recover-root,
// Increment 23; running for a build) before acceptMu is released. Shutdown sets closing under acceptMu and only then waits for
// both groups, so it waits for every operation accepted before its
// transition, and none is accepted after it. acceptMu is held only for
// these checks, never during an operation; Create holds m.mu around it
// (lock order m.mu → acceptMu; Shutdown never takes m.mu).
func (m *Manager) accept(base, req context.Context, wg *sync.WaitGroup) error {
	m.acceptMu.Lock()
	defer m.acceptMu.Unlock()
	switch {
	case m.closing || base.Err() != nil:
		return refuse(CodeUnavailable, "the controller is shutting down; nothing was started")
	case req.Err() != nil:
		return ErrNotAccepted
	}
	wg.Add(1)
	if m.inAccept != nil {
		m.inAccept()
	}
	return nil
}

// controllerCtx is the controller's context (Recover's), or, without one
// (tests), the request's without its cancellation.
func (m *Manager) controllerCtx(req context.Context) context.Context {
	m.mu.Lock()
	base := m.base
	m.mu.Unlock()
	if base == nil {
		return context.WithoutCancel(req)
	}
	return base
}

// Shutdown is the controller's shutdown of host builds, after its context
// was cancelled: from its transition (closing, under acceptMu) no resolve,
// recover-root or build is accepted; it then waits for every accepted
// resolve (interrupted by the cancelled context, or completing with
// complete evidence), every accepted recover-root (it runs in the
// request's context, which the shutdown ends too: its Nix command fails
// and it ends refused, Increment 23) and every accepted build (stopped at
// its next stage boundary, or classified after the start gate; Increment
// 22).
func (m *Manager) Shutdown() {
	m.acceptMu.Lock()
	m.closing = true
	m.acceptMu.Unlock()
	if m.afterClose != nil {
		m.afterClose()
	}
	m.ops.Wait()
	m.running.Wait()
}

// resolve is one resolve attempt (opMu held).
func (m *Manager) resolve(ctx context.Context, j *buildjournal.Journal, uid int64) (hostexec.Resolution, error) {
	plan, perr := loadPlan(j)
	if perr != nil && j.Corrupt() == "" && replay(j).terminalState == hostbuild.StateUncertain {
		return hostexec.Resolution{}, &Refusal{Code: CodeEstablished, Reason: "the build's plan can't be read: " + perr.Error()}
	}
	res, err := m.Exec.Resolve(ctx, j, plan, uid)
	var re *hostexec.ResolveError
	if errors.As(err, &re) {
		// The code once: Refusal.Error() prefixes it to the reason.
		return res, &Refusal{Code: re.Code, Reason: strings.Join(re.Conditions, "; "), Conditions: re.Conditions}
	}
	if err != nil && ctx.Err() != nil {
		m.log().WarnContext(ctx, "host build resolve stopped by shutdown", "build", filepath.Base(j.Dir()), "error", err)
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
		return RootResult{}, refuse(CodeBusy, "another resolve, recover-root or retention is running")
	}
	// Increment 23: accepted (tracked by Shutdown) or refused with nothing
	// written, before eligibility (which may journal a refusal). opMu is
	// held for the whole check-then-act, as retention holds it for its
	// pass: a released root is never recreated.
	if err := m.accept(m.controllerCtx(ctx), ctx, &m.ops); err != nil { // the shutdown's state; the operation keeps the request's context
		m.opMu.Unlock()
		return RootResult{}, err
	}
	defer m.ops.Done()
	defer m.opMu.Unlock()
	defer m.materialize(j)
	if m.afterAccept != nil {
		m.afterAccept()
	}
	link, path, cond := m.rootEligibility(ctx, j)
	if cond != "" {
		if j.Writable() == nil { // a corrupt or refused journal: nothing written (R-S slice 3)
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
	if r := j.Refused(); r != "" {
		return "", "", "1: journal-refused in this controller process: " + r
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
		// A refused journal's build is not counted (R-S slice 3): its last
		// record's commit may be indeterminate; fewer counted builds only
		// keep more roots.
		if v := replay(j); j.Writable() == nil && v.terminal && v.terminalState == hostbuild.StateSucceeded {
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
//
// Increment 23: under opMu for the whole pass (blocking), so it never
// interleaves with recover-root's check-then-act; called holding no lock
// (lock order: implementation notes, Increment 23).
func (m *Manager) retention() {
	m.at("retention-wait")
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.at("retention-locked")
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
