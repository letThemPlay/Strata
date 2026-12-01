package controller

// Target identity and freshness for host builds (design addendum §3;
// stage 5b-7, decision recorded 2026-12-01):
//
//   - The target epoch is a random 128-bit ID created when the controller's
//     state is first created, persisted in state.json. Lost or recreated
//     state gives a new epoch; an old one is never reused. While build
//     records exist and the state has no epoch (state.json missing or
//     recreated), builds are refused refused-target-state (D4); no epoch
//     is minted then.
//   - The target generation is a counter in the same state, incremented
//     under targetMu at every change of the target (the branch head moving
//     the target, pin, unpin), and persisted durably (file fsync, rename,
//     directory fsync) before the new target is published. A restart with
//     an unchanged target keeps the epoch and generation.
//   - Builds are refused until the epoch's first successful
//     synchronization in this controller process (the target is known).
//
// Lock order: syncMu → targetMu → hostMu → c.mu (§2.1, §3). targetMu
// covers the Git ref update (Repo.Fetch), c.head, pin and unpin with
// their state persistence, and the build's final check. No Nix operation
// runs under targetMu.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// TargetRef is the controller's target as persisted: a commit, pinned or
// the branch head.
type TargetRef struct {
	Commit string `json:"commit"`
	Pinned bool   `json:"pinned"`
}

// TargetSnapshot is the controller's current target identity (§3).
type TargetSnapshot struct {
	Epoch       string `json:"epoch"`
	Generation  uint64 `json:"generation"`
	Commit      string `json:"commit"`
	Pinned      bool   `json:"pinned"`
	Repository  string `json:"repository"`
	Branch      string `json:"branch"`
	Node        string `json:"node"`
	LastApplied string `json:"-"`
}

// Same reports whether s and o are the same target identity (the
// generation and epoch included: the counter alone is never proof).
func (s TargetSnapshot) Same(o TargetSnapshot) bool {
	return s.Epoch == o.Epoch && s.Generation == o.Generation && s.Commit == o.Commit && s.Pinned == o.Pinned &&
		s.Repository == o.Repository && s.Branch == o.Branch && s.Node == o.Node
}

// Target-state refusals (refused-target-state and stale, §13.1).
var (
	ErrTargetState = errors.New("refused-target-state")
	ErrStale       = errors.New("stale")
)

var epochPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newEpoch() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("target epoch: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// initTarget establishes the target epoch at startup (c.mu held). It never
// stops the controller: an unusable target state refuses host builds only.
func (c *Controller) initTarget(st State, stateExisted bool) State {
	c.targetBlocked = ""
	builds := c.Store.hasBuilds()
	switch {
	case st.TargetEpoch == "" && builds:
		why := "state.json has no target epoch"
		if !stateExisted {
			why = "state.json is missing"
		}
		c.targetBlocked = why + " while host build records exist (D4); the target epoch is not recreated automatically"
		return st
	case st.TargetEpoch == "":
		epoch, err := newEpoch()
		if err == nil {
			next := st
			next.TargetEpoch, next.TargetGeneration, next.Target = epoch, 0, TargetRef{}
			if err = c.Store.SaveStateDurable(next); err == nil {
				return next
			}
		}
		c.targetBlocked = "the target epoch could not be created: " + err.Error()
		return st
	case !epochPattern.MatchString(st.TargetEpoch):
		c.targetBlocked = "state.json has a malformed target epoch"
	case st.TargetGeneration == 0 && st.Target != TargetRef{}:
		// (A generation with an empty target is a target not known yet:
		// unpinned before the head was fetched.)
		c.targetBlocked = "state.json's target and target generation are inconsistent"
	case st.TargetGeneration > 0 && (st.Target.Pinned != (st.Pinned != "") || (st.Pinned != "" && st.Target.Commit != st.Pinned)):
		c.targetBlocked = "state.json's target does not match its pinned commit"
	}
	return st
}

// setTarget records ref as the target (c.mu held): if it differs from the
// persisted target, the generation is incremented and the state saved
// durably before anything is published. With an unusable target state
// (or no Store, or before Init), generations are not tracked and builds
// are refused; the workload pipeline is unaffected.
func (c *Controller) setTarget(st State, ref TargetRef, save bool) (State, error) {
	unchanged := func() (State, error) {
		if save {
			return st, c.saveState(st)
		}
		return st, nil
	}
	if c.Store == nil || c.targetBlocked != "" || st.TargetEpoch == "" {
		return unchanged()
	}
	if st.TargetGeneration > 0 && st.Target == ref {
		return unchanged()
	}
	next := st
	next.TargetGeneration = st.TargetGeneration + 1
	next.Target = ref
	if err := c.Store.SaveStateDurable(next); err != nil {
		return st, fmt.Errorf("persisting the target generation: %w", err)
	}
	return next, nil
}

// TargetSnapshot returns the current target identity, or ErrTargetState
// if host builds can't be bound to a target now.
func (c *Controller) TargetSnapshot() (TargetSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.targetSnapshotLocked()
}

func (c *Controller) targetSnapshotLocked() (TargetSnapshot, error) {
	st := c.state
	switch {
	case c.targetBlocked != "":
		return TargetSnapshot{}, fmt.Errorf("%w: %s", ErrTargetState, c.targetBlocked)
	case st.TargetEpoch == "":
		return TargetSnapshot{}, fmt.Errorf("%w: no target epoch (the controller's state is not initialized)", ErrTargetState)
	case !c.targetSynced || st.TargetGeneration == 0 || st.Target.Commit == "":
		return TargetSnapshot{}, fmt.Errorf("%w: the target has not been synchronized in this epoch yet (strata config sync)", ErrTargetState)
	}
	commit, pinned, lastApplied := c.hostTarget()
	if commit != st.Target.Commit || pinned != st.Target.Pinned {
		return TargetSnapshot{}, fmt.Errorf("%w: the published target is not the persisted one", ErrTargetState)
	}
	return TargetSnapshot{
		Epoch: st.TargetEpoch, Generation: st.TargetGeneration, Commit: commit, Pinned: pinned,
		Repository: c.Config.Repository, Branch: c.Config.Branch, Node: c.Config.Node, LastApplied: lastApplied,
	}, nil
}

// FinalCheck runs fn atomically with the target check (§3: the final
// check and the BUILDING record are atomic under targetMu): fn runs only
// if the current target identity is still want, while no target change
// can happen. A moved target is ErrStale. A changed LastApplied (the
// forward-only rule of a branch target) is re-verified up to three times,
// then stale. fn must not run Nix (no Nix operation under targetMu).
func (c *Controller) FinalCheck(ctx context.Context, want TargetSnapshot, fn func() error) error {
	c.targetMu.Lock()
	defer c.targetMu.Unlock()
	for attempt := 0; ; attempt++ {
		c.mu.Lock()
		cur, err := c.targetSnapshotLocked()
		c.mu.Unlock()
		if err != nil {
			return err
		}
		if !cur.Same(want) {
			return fmt.Errorf("%w: the target moved (epoch %s generation %d commit %s → epoch %s generation %d commit %s)",
				ErrStale, want.Epoch, want.Generation, short(want.Commit), cur.Epoch, cur.Generation, short(cur.Commit))
		}
		if cur.Pinned || cur.LastApplied == want.LastApplied {
			return fn()
		}
		if attempt == 3 {
			return fmt.Errorf("%w: the last applied commit kept changing during the final check", ErrStale)
		}
		if _, err := c.Repo.Verify(ctx, cur.Commit, cur.LastApplied); err != nil {
			return fmt.Errorf("%w: commit %s is not verified against the last applied commit: %w", ErrStale, short(cur.Commit), err)
		}
		want.LastApplied = cur.LastApplied
	}
}

// hasBuilds reports whether any host build record exists.
func (s *Store) hasBuilds() bool {
	ents, err := os.ReadDir(filepath.Join(s.Dir, "builds"))
	if err != nil {
		return !errors.Is(err, os.ErrNotExist) // unreadable: assume records (fail closed)
	}
	for _, e := range ents {
		if len(e.Name()) > 3 && e.Name()[:3] == "hb-" {
			return true
		}
	}
	return false
}

// StateExists reports whether state.json exists.
func (s *Store) StateExists() (bool, error) {
	_, err := os.Lstat(filepath.Join(s.Dir, "state.json"))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, fmt.Errorf("state: %w", err)
}

// SaveStateDurable writes the state like SaveState and then fsyncs the
// directory, so that a target generation is durable before it is used.
func (s *Store) SaveStateDurable(st State) error {
	if err := s.SaveState(st); err != nil {
		return err
	}
	d, err := os.Open(s.Dir)
	if err != nil {
		return fmt.Errorf("fsync %s: %w", s.Dir, err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", s.Dir, err)
	}
	return nil
}

// MarshalTarget is the target as shown in status (tests, diagnostics).
func (s TargetSnapshot) String() string {
	b, _ := json.Marshal(s)
	return string(b)
}
