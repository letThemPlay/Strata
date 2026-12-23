package hostroots

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// The build root (§5.5, §11.1): `<gcroots>/builds/<id>`, created by the
// build client itself (nix-store's realization with --add-root) only after a
// successful build. Its registration step is journaled like an input
// root's (ROOT_INTENT {kind: build} before the client starts; ROOT_CREATED
// or ROOT_FAILED after), with the same N45 durability and V before
// ROOT_CREATED. These functions are the live path only. A build-root
// intent without a result at startup (§21 item 10) is not settled here:
// it stays unresolved and preserved (RS5), pending its design decision.

// ReasonNotCreated is ROOT_FAILED's reason when the client created no build root (it failed, was
// killed, or the output was not built).
const ReasonNotCreated = "not-created"

// BuildLink is the build root link of build id (§11.1).
func (m *Manager) BuildLink(id string) string {
	return filepath.Join(m.StateDir, "gcroots", "builds", id)
}

func (m *Manager) buildsDir() (dir, bool, error) {
	d, err := openChain(m.StateDir, m.UID, "gcroots", "builds")
	if errors.Is(err, syscall.ENOENT) {
		return dir{}, false, nil
	}
	if err != nil {
		return dir{}, false, err
	}
	return d, true, nil
}

// IntendBuildRoot journals the build-root intent before the client starts
// (§12.4: intent before an external effect). The link must be absent: an
// existing entry (another build's, or anything else) refuses, nothing
// written. The client (Nix) would replace a link to another path (K5 G).
func (m *Manager) IntendBuildRoot(j *buildjournal.Journal, path string) (string, error) {
	if err := writable(j); err != nil {
		return "", err
	}
	id, err := buildID(j)
	if err != nil {
		return "", err
	}
	if !nixexec.ValidStorePath(path) {
		return "", fmt.Errorf("%w: %q is not a valid store path", ErrRefused, path)
	}
	link := m.BuildLink(id)
	if r := m.replay(j); r.links[link] != nil {
		return "", fmt.Errorf("%w: build root %s already has a registration", ErrRefused, link)
	}
	d, ok, err := m.buildsDir()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if ok {
		e, err := d.inspect(id)
		d.close()
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrRefused, err)
		}
		if e.Exists {
			return "", fmt.Errorf("%w: %s already exists", ErrRefused, link)
		}
	}
	if err := appendRec(j, "ROOT_INTENT", "root", map[string]any{"kind": KindBuild, "link": link, "path": path}); err != nil {
		return "", err
	}
	return link, nil
}

// CompleteBuildRoot settles the build-root intent after the client was
// reaped (live path), and reports whether the build root is verified
// (SC10):
//
//   - link absent → ROOT_FAILED {not-created}; false;
//   - Strata's own link to exactly path → N45 durable publication, then V
//     and the automatic entry → ROOT_CREATED; true. A durability failure
//     leaves the intent unresolved (no record); a V failure leaves it
//     unresolved too, preserved for recovery (no root is assumed);
//   - anything else → ROOT_MISMATCH, unresolved, preserved; false.
//
// It never re-registers and never removes anything.
func (m *Manager) CompleteBuildRoot(ctx context.Context, j *buildjournal.Journal, path string) (bool, error) {
	if err := writable(j); err != nil {
		return false, err
	}
	id, err := buildID(j)
	if err != nil {
		return false, err
	}
	link := m.BuildLink(id)
	s := m.replay(j).links[link]
	if s == nil || !s.Intent || s.Kind != KindBuild || s.Path != path {
		return false, fmt.Errorf("%w: no build-root intent for %s → %s", ErrRefused, link, path)
	}
	if s.settled() {
		return s.Created, nil
	}
	var e entry
	d, ok, err := m.buildsDir()
	if err != nil {
		return false, err
	}
	if ok {
		e, err = d.inspect(id)
		d.close()
		if err != nil {
			return false, err
		}
	}
	switch {
	case !e.Exists:
		return false, appendRec(j, "ROOT_FAILED", "root", map[string]any{"link": link, "reason": ReasonNotCreated})
	case !e.isOwnLink(m.UID, path):
		return false, m.observe(j, s, "ROOT_MISMATCH", map[string]any{"observed": describe(e)})
	}
	if err := m.publishDurably(link); err != nil {
		return false, nil //nolint:nilerr // N45: not known durable; the intent stays unresolved
	}
	faultpoint.Hit("buildroot-after-publish")
	if err := m.Verify(ctx, link, path); err != nil {
		return false, nil //nolint:nilerr // V failed: unresolved, preserved; never assumed a root
	}
	if err := appendRec(j, "ROOT_CREATED", "root", map[string]any{"link": link, "path": path, "recovered": false}); err != nil {
		return false, err
	}
	return true, nil
}
