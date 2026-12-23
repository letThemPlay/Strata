//go:build linux && (amd64 || arm64)

// Package hostroots is the GC-root lifecycle of PR 5b host builds
// (host-build-design-addendum §5.3, §11): input-root registration with the
// §5.3 guards, root verification V (§11.3), release (§11.4), temporary-link
// cleanup (§11.7) and startup recovery (§11.5–§11.5.2), journaled in the
// build journal (§12). Root-registration state and build-execution state
// are tracked separately (§11.5.2): nothing here writes or changes a
// build's execution records except the §12.4 settlement of a build whose
// realization never started.
package hostroots

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Nix is the subset of nixexec.Runner the lifecycle uses.
type Nix interface {
	CheckValidity(ctx context.Context, path string) (bool, error)
	RegisterRoot(ctx context.Context, link, path string) (nixexec.Result, error)
	QueryRoots(ctx context.Context, path string) ([]nixexec.RootLine, error)
}

// Manager owns the controller's roots under StateDir/gcroots.
type Manager struct {
	// StateDir is the controller's state directory (§11.1).
	StateDir string
	// AutoDir is Nix's automatic-root directory (/nix/var/nix/gcroots/auto).
	AutoDir string
	// AutoUID owns AutoDir and its parent (0: root, the daemon).
	AutoUID int
	// UID is the controller's UID: the owner of every Strata link.
	UID int
	Nix Nix
	// Attest returns the daemon invocation of the currently accepted
	// attestation (§10.5). Startup recovery's re-registrations and
	// recover-root require it unchanged around their registration (N53);
	// nil: no check (tests of earlier stages; production sets it).
	Attest func() (string, error)

	// beforeRemove is a test hook between a temporary link's inspection
	// and its removal (nil in production).
	beforeRemove func(name string)
	// syncHook, if set (tests only), runs before each directory fsync and
	// can make it fail.
	syncHook func(path string) error
	// releaseHook, if set (tests only), runs at each Release call.
	releaseHook func()
}

// Kinds of root (§12.2 ROOT_INTENT kind).
const (
	KindInput = "input"
	KindBuild = "build"
	// KindOutput is the no-op build's output root (5b-7, N51 decision):
	// `<gcroots>/builds/<id>` → the build's registered output, created by
	// the §5.3 registration mechanism (never by realization) after the
	// final check of a plan with an empty build set. It has its own
	// interrupted-intent settlement (§11.8); a KindBuild intent is never
	// settled by startup recovery (§11.5.2 rule 7, RS5).
	KindOutput = "output"
)

// Failure and observation reasons.
const (
	ReasonInterruptedNotCreated = "interrupted-not-created"
	ReasonTargetInvalid         = "target-invalid"
)

// ErrRefused is a registration refused before or by Nix (the build would be
// refused refused-input-unprotected, or refused-nix-version).
var ErrRefused = errors.New(hostbuild.RefusedInputUnprotected)

// InputLink is the logical link of an input root (§11.1).
func (m *Manager) InputLink(buildID, path string) string {
	return filepath.Join(m.StateDir, "gcroots", "inputs", buildID, strings.TrimPrefix(path, "/nix/store/"))
}

func (m *Manager) inputDir(buildID string) (dir, error) {
	return openChain(m.StateDir, m.UID, "gcroots", "inputs", buildID)
}

// openInputDirMaybe opens the per-build directory; absent → (dir{}, false, nil).
func (m *Manager) openInputDirMaybe(buildID string) (dir, bool, error) {
	d, err := m.inputDir(buildID)
	if errors.Is(err, syscall.ENOENT) {
		return dir{}, false, nil
	}
	if err != nil {
		return dir{}, false, err
	}
	return d, true, nil
}

func buildID(j *buildjournal.Journal) (string, error) {
	reg, err := j.Registration()
	if err != nil {
		return "", fmt.Errorf("build registration: %w", err)
	}
	return reg.BuildID, nil
}

// RegisterInput registers one input root (§5.3, §5.4 step 3): guards 1, 2
// and 7 before any journal record; ROOT_INTENT; the exact registration
// command (guard 6 in nixexec); the K5 stream contract (guard 3); exit 0
// (guard 4); V and the automatic entry (guard 5); then ROOT_CREATED. On a
// failure after the intent, Strata's own link (if any) is removed and
// ROOT_FAILED journaled. A refusal is returned as an error wrapping
// ErrRefused; nothing is ever created for an invalid path.
func (m *Manager) RegisterInput(ctx context.Context, j *buildjournal.Journal, path string) error {
	return m.RegisterInputChecked(ctx, j, path, nil)
}

// ErrUnresolved marks a registration whose intent was left unresolved (no
// ROOT_CREATED, no ROOT_FAILED, the link kept): a durability failure (N45)
// or a check failing after verification. Startup recovery settles it
// (§11.5.1); nothing assumes the path is protected.
var ErrUnresolved = errors.New("registration intent left unresolved")

// RegisterInputChecked is RegisterInput with a provenance check (5b-7,
// N53: the daemon attestation and the verified Nix client around root
// registration). check runs before the intent (a failure refuses with
// nothing written) and again after V and the automatic entry, immediately
// before ROOT_CREATED. A failure of the second call leaves the intent
// unresolved (ErrUnresolved, wrapping check's error): the registration may
// have been answered by another daemon instance than the one the build is
// bound to, so ROOT_CREATED is never written from the earlier evidence,
// and nothing is removed (the root may exist). nil check: no check.
func (m *Manager) RegisterInputChecked(ctx context.Context, j *buildjournal.Journal, path string, check func() error) error {
	id, err := buildID(j)
	if err != nil {
		return err
	}
	if !nixexec.ValidStorePath(path) { // guard 1
		return fmt.Errorf("%w: %q is not a valid store path", ErrRefused, path)
	}
	return m.register(ctx, j, KindInput, m.InputLink(id, path), path, check)
}

// register is the §5.3 registration of link → path for one kind: guards 2
// and 7 and check before any journal record; ROOT_INTENT; the exact
// registration command (guard 6 in nixexec); the K5 stream contract (guard
// 3); exit 0 (guard 4); N45; V and the automatic entry (guard 5); check;
// then ROOT_CREATED.
func (m *Manager) register(ctx context.Context, j *buildjournal.Journal, kind, link, path string, check func() error) error {
	if err := writable(j); err != nil {
		return err
	}
	if r := m.replay(j); r.links[link] != nil && r.links[link].Intent && !r.links[link].settled() {
		return fmt.Errorf("%w: an earlier registration of %s is unresolved", ErrRefused, link)
	}
	if check != nil {
		if err := check(); err != nil {
			return fmt.Errorf("%w: before registration: %w", ErrRefused, err)
		}
	}
	valid, err := m.Nix.CheckValidity(ctx, path) // guard 2
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if !valid {
		return fmt.Errorf("%w: %s is not valid", ErrRefused, path)
	}
	if err := m.precheckLink(link, path); err != nil { // guard 7
		return err
	}
	if err := appendRec(j, "ROOT_INTENT", "root", map[string]any{"kind": kind, "link": link, "path": path}); err != nil {
		return err
	}
	faultpoint.Hit("root-after-intent")
	if reason, keep := m.registerAndVerify(ctx, link, path); reason != "" {
		if keep {
			// N45: not known durable; the intent stays unresolved and the
			// link stays for recovery to re-verify. No ROOT_CREATED.
			return fmt.Errorf("%w: %w: %s; intent left unresolved for recovery", ErrRefused, ErrUnresolved, reason)
		}
		return m.failLink(j, link, path, reason)
	}
	faultpoint.Hit("root-after-verify")
	if check != nil {
		if err := check(); err != nil {
			return fmt.Errorf("%w: %w: after registration: %w", ErrRefused, ErrUnresolved, err)
		}
	}
	faultpoint.Hit("root-after-check")
	if err := appendRec(j, "ROOT_CREATED", "root", map[string]any{"link": link, "path": path, "recovered": false}); err != nil {
		return err
	}
	return nil
}

// precheck is guard 7: Lk absent, or a symlink (ours) to exactly path.
func (m *Manager) precheck(_, link, path string) error { return m.precheckLink(link, path) }

// openLinkDirMaybe opens the controller-owned directory of link (below
// StateDir, no link followed); absent → (dir{}, false, nil).
func (m *Manager) openLinkDirMaybe(link string) (dir, bool, error) {
	d, err := openChain(m.StateDir, m.UID, relComponents(m.StateDir, filepath.Dir(link))...)
	if errors.Is(err, syscall.ENOENT) {
		return dir{}, false, nil
	}
	if err != nil {
		return dir{}, false, err
	}
	return d, true, nil
}

// precheckLink is guard 7 for any of Strata's links.
func (m *Manager) precheckLink(link, path string) error {
	d, ok, err := m.openLinkDirMaybe(link)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if !ok {
		return nil
	}
	defer d.close()
	e, err := d.inspect(filepath.Base(link))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if e.Exists && !e.isOwnLink(m.UID, path) {
		return fmt.Errorf("%w: %s exists and is not a link to %s", ErrRefused, link, path)
	}
	return nil
}

// registerAndVerify runs the registration client and checks guards 3–5,
// with the N45 durable publication between the client and verification.
// It returns "" on success, otherwise the failure reason; keepIntent is
// true when the failure is a durability failure (the link is Strata's and
// may be a root, but isn't known to be durable): the intent then stays
// unresolved for recovery to re-verify, and nothing is removed.
func (m *Manager) registerAndVerify(ctx context.Context, link, path string) (reason string, keepIntent bool) {
	res, err := m.Nix.RegisterRoot(ctx, link, path)
	faultpoint.Hit("root-after-client")
	if err != nil {
		return "client: " + err.Error(), false
	}
	lines, complete := splitLines(res.Stderr)
	if err := hostbuild.CheckRegistrationStream(lines, res.Exit, complete); err != nil {
		return "monitor: " + err.Error(), false
	}
	if res.Exit != 0 {
		return fmt.Sprintf("client exited %d", res.Exit), false
	}
	if err := m.publishDurably(link); err != nil {
		return "durability: " + err.Error(), true
	}
	if err := m.Verify(ctx, link, path); err != nil {
		return "verification: " + err.Error(), false
	}
	return "", false
}

// publishDurably is N45: neither the Nix client (out-link: createDirs,
// symlink, rename) nor the daemon (automatic entry: symlink, rename) fsyncs
// ([C] indirect-root-store.cc:7-17, gc.cc:47-52), so Strata makes both
// directory entries durable before ROOT_CREATED: every controller-owned
// directory from the state directory down to the link's directory (Nix may
// have created any of them), innermost first; then the automatic-root
// directory and its parent (owned by AutoUID). Each directory is opened
// without following a link and checked to be a directory with the expected
// owner. Any failure is returned; nothing is retried by a weaker path.
func (m *Manager) publishDurably(link string) error {
	comps := relComponents(m.StateDir, filepath.Dir(link))
	faultpoint.Hit("root-before-linkdir-fsync")
	for i := len(comps); i >= 0; i-- {
		d, err := openChain(m.StateDir, m.UID, comps[:i]...)
		if err != nil {
			return err
		}
		err = m.fsyncDir(d)
		d.close()
		if err != nil {
			return err
		}
	}
	faultpoint.Hit("root-after-linkdir-fsync")
	faultpoint.Hit("root-before-autodir-fsync")
	for _, p := range []string{m.AutoDir, filepath.Dir(m.AutoDir)} {
		fd, err := syscall.Open(p, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("opening %s: %w", p, err)
		}
		d := dir{fd: fd, path: p}
		err = d.checkOwned(m.AutoUID)
		if err == nil {
			err = m.fsyncDir(d)
		}
		d.close()
		if err != nil {
			return err
		}
	}
	faultpoint.Hit("root-after-autodir-fsync")
	return nil
}

func (m *Manager) fsyncDir(d dir) error {
	if m.syncHook != nil {
		if err := m.syncHook(d.path); err != nil {
			return fmt.Errorf("fsync %s: %w", d.path, err)
		}
	}
	return d.sync()
}

func splitLines(b []byte) ([][]byte, bool) {
	if len(b) == 0 {
		return nil, true
	}
	complete := b[len(b)-1] == '\n'
	s := strings.TrimSuffix(string(b), "\n")
	var out [][]byte
	for _, l := range strings.Split(s, "\n") {
		out = append(out, []byte(l))
	}
	return out, complete
}

// failLink removes Strata's own link (only a controller-owned symlink to
// exactly path, in the link's own directory) and journals ROOT_FAILED.
func (m *Manager) failLink(j *buildjournal.Journal, link, path, reason string) error {
	if err := m.removeOwnLinkAt(link, path); err != nil {
		return fmt.Errorf("%w: %s; the link could not be removed: %w", ErrRefused, reason, err)
	}
	faultpoint.Hit("root-after-unlink")
	if err := appendRec(j, "ROOT_FAILED", "root", map[string]any{"link": link, "reason": reason}); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s", ErrRefused, reason)
}

// errNotOurs: the entry at a link isn't Strata's own link to the path.
var errNotOurs = errors.New("entry is not Strata's own link to the recorded path")

func (m *Manager) removeOwnLink(_, link, path string) error { return m.removeOwnLinkAt(link, path) }

// removeOwnLinkAt removes link only if it is Strata's own link to exactly
// path, in its controller-owned directory; absent counts as removed.
func (m *Manager) removeOwnLinkAt(link, path string) error {
	d, ok, err := m.openLinkDirMaybe(link)
	if err != nil || !ok {
		return err
	}
	defer d.close()
	name := filepath.Base(link)
	e, err := d.inspect(name)
	if err != nil {
		return err
	}
	if !e.Exists {
		return nil
	}
	if !e.isOwnLink(m.UID, path) {
		return errNotOurs
	}
	if err := syscall.Unlinkat(d.fd, name); err != nil && !errors.Is(err, syscall.ENOENT) {
		return fmt.Errorf("unlinkat %s: %w", link, err)
	}
	return m.fsyncDir(d)
}

// Verify is V(Lk, P) (§11.3) plus the automatic entry: Lk is a
// controller-owned symlink to exactly P; P is valid; the roots query's
// stdout has exactly one line for Lk, naming P; and the automatic entry
// nix32(sha1(Lk)) points to Lk. stderr is never used.
func (m *Manager) Verify(ctx context.Context, link, path string) error {
	d, err := openChain(m.StateDir, m.UID, relComponents(m.StateDir, filepath.Dir(link))...)
	if err != nil {
		return err
	}
	e, err := d.inspect(filepath.Base(link))
	d.close()
	if err != nil {
		return err
	}
	if !e.isOwnLink(m.UID, path) {
		return fmt.Errorf("%s is not a controller-owned link to %s", link, path)
	}
	valid, err := m.Nix.CheckValidity(ctx, path)
	if err != nil {
		return fmt.Errorf("validity of %s: %w", path, err)
	}
	if !valid {
		return fmt.Errorf("%s is not valid", path)
	}
	roots, err := m.Nix.QueryRoots(ctx, path)
	if err != nil {
		return fmt.Errorf("roots of %s: %w", path, err)
	}
	n := 0
	for _, r := range roots {
		if r.Link == link {
			n++
			if r.Path != path {
				return fmt.Errorf("roots query lists %s -> %s", link, r.Path)
			}
		}
	}
	if n != 1 {
		return fmt.Errorf("roots query lists %s %d times, want 1", link, n)
	}
	return m.checkAutoEntry(link)
}

func (m *Manager) checkAutoEntry(link string) error {
	ad, err := syscall.Open(m.AutoDir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("automatic roots directory can't be read: %w", err)
	}
	defer func() { _ = syscall.Close(ad) }()
	t, err := readlinkat(ad, AutoEntryName(link))
	if err != nil {
		return fmt.Errorf("automatic entry for %s: %w", link, err)
	}
	if t != link {
		return fmt.Errorf("automatic entry for %s points to %s", link, t)
	}
	return nil
}

func relComponents(root, p string) []string {
	rel := strings.TrimPrefix(strings.TrimPrefix(p, root), "/")
	if rel == "" {
		return nil
	}
	return strings.Split(rel, "/")
}

// ---- release (§11.4) and temporary links (§11.7) ----

// ReleaseResult reports root release and temporary-link cleanup separately.
type ReleaseResult struct {
	Released  []string `json:"released"`
	Preserved []string `json:"preserved,omitempty"`
	Complete  bool     `json:"complete"`
	// Unchanged: incomplete, and identical to the pending release's last
	// recorded outcome, so nothing was journaled (O1).
	Unchanged bool    `json:"unchanged,omitempty"`
	Cleanup   Cleanup `json:"cleanup"`
	DirGone   bool    `json:"dirRemoved"`
}

// Release releases the build's created, unreleased roots of the given
// kinds: ROOTS_RELEASE_INTENT {links}; unlinkat of each (only Strata's own
// link to the recorded path; an absent link counts as released); fsync;
// ROOTS_RELEASED {links} only if every one was released, otherwise RECOVERY
// release-incomplete (the intent stays pending). Entries of unresolved
// intents are never touched. Then temporary-link cleanup and rmdir of the
// directory only if empty.
func (m *Manager) Release(j *buildjournal.Journal, kinds ...string) (ReleaseResult, error) {
	if m.releaseHook != nil {
		m.releaseHook()
	}
	if err := writable(j); err != nil {
		return ReleaseResult{}, err
	}
	id, err := buildID(j)
	if err != nil {
		return ReleaseResult{}, err
	}
	r := m.replay(j)
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	var links []string
	for _, l := range r.order {
		s := r.links[l]
		if s.Created && !s.Released && want[s.Kind] {
			links = append(links, l)
		}
	}
	if len(r.pendingRelease) > 0 {
		links = r.pendingRelease
	} else if err := appendRec(j, "ROOTS_RELEASE_INTENT", "release", map[string]any{"links": links}); err != nil {
		return ReleaseResult{}, err
	}
	faultpoint.Hit("release-after-intent")
	var res ReleaseResult
	for i, l := range links {
		s := r.links[l]
		if s == nil {
			res.Preserved = append(res.Preserved, l)
			continue
		}
		if err := m.removeOwnLinkAny(l, s.Path); err != nil {
			res.Preserved = append(res.Preserved, l)
			continue
		}
		res.Released = append(res.Released, l)
		if i == 0 {
			faultpoint.Hit("release-after-first-unlink")
		}
	}
	faultpoint.Hit("release-before-released")
	switch {
	case len(res.Preserved) == 0:
		res.Complete = true
		if err := appendRec(j, "ROOTS_RELEASED", "release", map[string]any{"links": links}); err != nil {
			return res, err
		}
	case len(r.pendingRelease) > 0 && r.pendingIncomplete != nil && slices.Equal(sortedCopy(res.Preserved), r.pendingIncomplete):
		// O1: a retry of the same pending release (same intent) that kept
		// exactly the links its last outcome recorded: that outcome is
		// already durable; another identical record would only grow the
		// journal at every startup or retention pass.
		res.Unchanged = true
	default:
		if err := appendRec(j, "RECOVERY", "release", map[string]any{
			"decision": decisionReleaseIncomplete, "preserved": res.Preserved,
		}); err != nil {
			return res, err
		}
	}
	res.Cleanup, err = m.CleanupTemporary(j)
	if err != nil {
		return res, err
	}
	res.DirGone = m.removeDirIfEmpty(id)
	return res, nil
}

// removeOwnLinkAny removes link if it is Strata's own link to path, in
// whichever controller-owned directory below StateDir it is.
func (m *Manager) removeOwnLinkAny(link, path string) error {
	d, err := openChain(m.StateDir, m.UID, relComponents(m.StateDir, filepath.Dir(link))...)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.close()
	name := filepath.Base(link)
	e, err := d.inspect(name)
	if err != nil {
		return err
	}
	switch {
	case !e.Exists:
		// Already absent (perhaps unlinked by an earlier, interrupted
		// release whose fsync didn't happen): make the absence durable.
	case !e.isOwnLink(m.UID, path):
		return errNotOurs
	default:
		faultpoint.Hit("release-before-unlink")
		if err := syscall.Unlinkat(d.fd, name); err != nil && !errors.Is(err, syscall.ENOENT) {
			return fmt.Errorf("unlinkat %s: %w", link, err)
		}
		faultpoint.Hit("release-after-unlink")
	}
	if err := m.fsyncDir(d); err != nil {
		return err
	}
	faultpoint.Hit("release-after-dir-fsync")
	return nil
}

func (m *Manager) removeDirIfEmpty(id string) bool {
	d, err := openChain(m.StateDir, m.UID, "gcroots", "inputs")
	if err != nil {
		return false
	}
	defer d.close()
	const atRemoveDir = 0x200
	p, err := syscall.BytePtrFromString(id)
	if err != nil {
		return false
	}
	// unlinkat(2) with AT_REMOVEDIR: removes only an empty directory.
	_, _, e := syscall.Syscall(syscall.SYS_UNLINKAT, uintptr(d.fd), uintptr(unsafePointer(p)), atRemoveDir)
	if e != 0 {
		return errors.Is(e, syscall.ENOENT)
	}
	_ = d.sync()
	return true
}

// Cleanup is the temporary-link cleanup status (§11.7).
type Cleanup struct {
	Removed   []string `json:"removed"`
	Remaining []string `json:"remaining"` // names matching the temporary grammar, kept
	Unknown   []string `json:"unknown"`   // other entries (not candidates), kept
	Complete  bool     `json:"complete"`
}

var tmpSuffix = regexp.MustCompile(`^\.tmp-(0|[1-9][0-9]*)-(0|[1-9][0-9]*)$`)

const (
	pidMaxLimit = 4194304
	randMax     = 2147483647
)

// CleanupTemporary removes Nix's temporary links (`<Lk>.tmp-<pid>-<n>`)
// in the build's own input directory that are confidently attributable to
// this build (§11.7): the name is a base of one of this build's
// ROOT_INTENT links plus exactly that suffix; the entry is a symlink owned
// by the controller whose target is exactly that intent's path. A
// candidate is renamed (RENAME_NOREPLACE) to a private name, re-inspected
// (same inode, still the same link), and only then unlinked; if it changed
// in between it is renamed back and kept. Nothing else is removed.
// TMP_CLEANUP is journaled.
func (m *Manager) CleanupTemporary(j *buildjournal.Journal) (Cleanup, error) {
	if err := writable(j); err != nil {
		return Cleanup{}, err
	}
	id, err := buildID(j)
	if err != nil {
		return Cleanup{}, err
	}
	r := m.replay(j)
	bases := map[string]string{} // base name → intended path
	for _, l := range r.order {
		s := r.links[l]
		if s.Kind == KindInput && filepath.Dir(l) == filepath.Join(m.StateDir, "gcroots", "inputs", id) {
			bases[filepath.Base(l)] = s.Path
		}
	}
	c := Cleanup{Removed: []string{}, Remaining: []string{}, Unknown: []string{}}
	d, ok, err := m.openInputDirMaybe(id)
	if err != nil {
		return c, err
	}
	if ok {
		defer d.close()
		names, err := d.names()
		if err != nil {
			return c, err
		}
		sort.Strings(names)
		paths := map[string]bool{}
		for _, p := range bases {
			paths[p] = true
		}
		for _, name := range names {
			if strings.HasPrefix(name, privatePrefix) {
				// Left by a cleanup interrupted between its rename and
				// unlink: removed only if it is still the same attributed link.
				if m.removePrivate(d, name, paths) {
					c.Removed = append(c.Removed, name)
				} else {
					c.Remaining = append(c.Remaining, name)
				}
				continue
			}
			path, matched := attribute(name, bases)
			switch {
			case bases[name] != "":
				continue // a logical link: not a cleanup matter
			case !matched:
				if looksTemporary(name) {
					c.Remaining = append(c.Remaining, name)
				} else {
					c.Unknown = append(c.Unknown, name)
				}
				continue
			}
			if m.removeTemporary(d, name, path) {
				c.Removed = append(c.Removed, name)
				faultpoint.Hit("cleanup-after-first-remove")
			} else {
				c.Remaining = append(c.Remaining, name)
			}
		}
	}
	c.Complete = len(c.Remaining) == 0
	if len(c.Removed) == 0 && sameCleanup(r.lastCleanup, c) {
		return c, nil // nothing changed since the last record: idempotent, no new record
	}
	if err := appendRec(j, "TMP_CLEANUP", "release", map[string]any{
		"removed": c.Removed, "remaining": c.Remaining, "unknown": c.Unknown, "complete": c.Complete,
	}); err != nil {
		return c, err
	}
	return c, nil
}

// attribute matches name against `<base>.tmp-<pid>-<n>` for a known base.
func attribute(name string, bases map[string]string) (string, bool) {
	i := strings.LastIndex(name, ".tmp-")
	if i <= 0 {
		return "", false
	}
	base, suffix := name[:i], name[i:]
	path, ok := bases[base]
	if !ok {
		return "", false
	}
	m := tmpSuffix.FindStringSubmatch(suffix)
	if m == nil {
		return "", false
	}
	pid, err1 := strconv.ParseUint(m[1], 10, 64)
	n, err2 := strconv.ParseUint(m[2], 10, 64)
	if err1 != nil || err2 != nil || pid == 0 || pid >= pidMaxLimit || n > randMax {
		return "", false
	}
	return path, true
}

// looksTemporary: a name with a ".tmp" component that wasn't attributed;
// reported as remaining (incomplete cleanup) rather than unknown.
func looksTemporary(name string) bool { return strings.Contains(name, ".tmp-") }

func (m *Manager) removeTemporary(d dir, name, path string) bool {
	e, err := d.inspect(name)
	if err != nil || !e.isOwnLink(m.UID, path) {
		return false
	}
	if m.beforeRemove != nil {
		m.beforeRemove(name)
	}
	private := fmt.Sprintf("%s%d", privatePrefix, e.Ino)
	if err := renameNoReplaceAt(d.fd, name, private); err != nil {
		return false
	}
	e2, err := d.inspect(private)
	if err != nil || e2.Ino != e.Ino || !e2.isOwnLink(m.UID, path) {
		_ = renameNoReplaceAt(d.fd, private, name) // put it back; never clobbers
		return false
	}
	faultpoint.Hit("cleanup-after-rename")
	if err := syscall.Unlinkat(d.fd, private); err != nil {
		_ = renameNoReplaceAt(d.fd, private, name)
		return false
	}
	return d.sync() == nil
}

const privatePrefix = ".strata-rm-"

// removePrivate removes a leftover private name: a controller-owned symlink
// whose inode is the one in its name and whose target is one of this
// build's intended paths.
func (m *Manager) removePrivate(d dir, name string, paths map[string]bool) bool {
	ino, err := strconv.ParseUint(strings.TrimPrefix(name, privatePrefix), 10, 64)
	if err != nil {
		return false
	}
	e, err := d.inspect(name)
	if err != nil || !e.Exists || !e.Symlink || e.Owner != m.UID || e.Ino != ino || !paths[e.Target] {
		return false
	}
	if err := syscall.Unlinkat(d.fd, name); err != nil {
		return false
	}
	return d.sync() == nil
}

func sameCleanup(last *buildjournal.Record, c Cleanup) bool {
	if last == nil {
		return len(c.Remaining) == 0 && len(c.Unknown) == 0
	}
	eq := func(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }
	return eq(last.Strs("remaining"), c.Remaining) && eq(last.Strs("unknown"), c.Unknown) && last.Bool("complete") == c.Complete
}

// writable refuses an operation that has an effect outside the journal
// (a root link, its removal) when the journal refuses appends (refused or
// corrupt, R-S slice 3), before any such effect: no root effect follows a
// journal that can't record it, including effects that would rest on a
// record committed before the refusal (a pending release intent). A
// journal whose head.json lags is repaired first (RepairHead, R-S slice
// 4): no root effect rests on a record not yet adopted; a failed repair
// refuses the journal and the operation.
func writable(j *buildjournal.Journal) error {
	if err := j.RepairHead(); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	return nil
}

// appendRec appends one journal record. The error wraps the journal's
// *buildjournal.AppendError (%w): callers act on nil only, and a caller's
// own wrapping keeps the outcome (errors.Is / errors.As).
func appendRec(j *buildjournal.Journal, typ, step string, p map[string]any) error {
	if _, err := j.Append(typ, step, 0, p); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	return nil
}

// decisionReleaseIncomplete is the RECOVERY decision of a release that kept
// a link (the intent stays pending).
const decisionReleaseIncomplete = "release-incomplete"

// sortedCopy is ss sorted, never nil (a recorded empty set is not "none").
func sortedCopy(ss []string) []string {
	out := slices.Clone(ss)
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}
