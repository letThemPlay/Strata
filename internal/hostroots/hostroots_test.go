//go:build linux && (amd64 || arm64)

package hostroots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Unit tests of the production lifecycle against a fake Nix that has the
// pinned client's filesystem effects ([C] indirect-root-store.cc: temporary
// link, rename, then the daemon's automatic entry) and the K5 stream.
// Crash states inside Nix are modeled by the fake's modes; crash states
// between Strata's own steps are constructed as the durable state a crash
// leaves (journal records and files). Real kills, the real daemon and real
// GC are the VM test (nixos-host-roots).

const (
	pA = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-input-a"
	pB = "/nix/store/1123456789abcdfghijklmnpqrsvwxyz-input-b"
)

var k5Lines = strings.Join([]string{
	`@nix {"action":"start","id":11,"level":6,"parent":0,"text":"querying info about missing paths","type":0}`,
	`@nix {"action":"stop","id":11}`,
	`@nix {"action":"start","id":12,"level":0,"parent":0,"text":"","type":102}`,
	`@nix {"action":"start","id":13,"level":0,"parent":0,"text":"","type":104}`,
	`@nix {"action":"start","id":14,"level":0,"parent":0,"text":"","type":103}`,
	`@nix {"action":"stop","id":14}`,
	`@nix {"action":"stop","id":13}`,
	`@nix {"action":"stop","id":12}`,
}, "\n") + "\n"

type fakeNix struct {
	t     *testing.T
	auto  string
	valid map[string]bool
	mode  string // "", "before-rename", "after-rename", "extra-activity", "exit1"
	// validityErr makes CheckValidity of pA fail (not "invalid": an error).
	validityErr bool
	// onValidity runs inside CheckValidity (a race injection point).
	onValidity func(path string)
	calls      int
	queries    int
	// stream, if set, is the client's stderr after a successful link
	// creation (exit 0); clientErr, if set, is returned instead (the
	// client was killed after creating the link and the entry).
	stream    string
	clientErr error
}

func (f *fakeNix) CheckValidity(_ context.Context, p string) (bool, error) {
	if !nixexec.ValidStorePath(p) {
		return false, nixexec.ErrArgument
	}
	if f.validityErr && p == pA {
		return false, errors.New("cannot connect to the daemon")
	}
	if f.onValidity != nil {
		f.onValidity(p)
	}
	return f.valid[p], nil
}

func (f *fakeNix) RegisterRoot(_ context.Context, link, path string) (nixexec.Result, error) {
	f.calls++
	if !f.valid[path] {
		return nixexec.Result{Exit: 1, Stderr: []byte(k5Lines + `@nix {"action":"msg","level":0,"msg":"no substituter"}` + "\n")}, nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return nixexec.Result{}, err
	}
	// Nix refuses a non-link and a link outside the store, and replaces a
	// link to another store path (K5 case G).
	if fi, err := os.Lstat(link); err == nil && fi.Mode()&os.ModeSymlink == 0 {
		return nixexec.Result{Exit: 1, Stderr: []byte(k5Lines)}, nil
	}
	tmp := link + ".tmp-4242-1804289383"
	if err := os.Symlink(path, tmp); err != nil {
		return nixexec.Result{}, err
	}
	if f.mode == "before-rename" {
		return nixexec.Result{Exit: -1}, nil
	}
	if err := os.Rename(tmp, link); err != nil {
		return nixexec.Result{}, err
	}
	if f.mode == "after-rename" {
		return nixexec.Result{Exit: -1}, nil
	}
	entry := filepath.Join(f.auto, AutoEntryName(link))
	_ = os.Remove(entry)
	if err := os.Symlink(link, entry); err != nil {
		return nixexec.Result{}, err
	}
	switch {
	case f.clientErr != nil:
		return nixexec.Result{Exit: -1, Stderr: []byte(k5Lines)}, f.clientErr
	case f.stream != "":
		return nixexec.Result{Stderr: []byte(f.stream)}, nil
	}
	switch f.mode {
	case "extra-activity":
		return nixexec.Result{Stderr: []byte(k5Lines + `@nix {"action":"start","id":20,"level":0,"parent":0,"text":"","type":105,"fields":["/nix/store/x.drv","",1,1]}` + "\n" + `@nix {"action":"stop","id":20}` + "\n")}, nil
	case "exit1":
		return nixexec.Result{Exit: 1, Stderr: []byte(k5Lines)}, nil
	}
	return nixexec.Result{Stderr: []byte(k5Lines)}, nil
}

// QueryRoots: the daemon's root scan over the automatic entries; like
// Nix it removes stale entries while scanning.
func (f *fakeNix) QueryRoots(_ context.Context, path string) ([]nixexec.RootLine, error) {
	f.queries++
	ents, err := os.ReadDir(f.auto)
	if err != nil {
		return nil, err
	}
	var out []nixexec.RootLine
	for _, e := range ents {
		entry := filepath.Join(f.auto, e.Name())
		link, err := os.Readlink(entry)
		if err != nil {
			continue
		}
		target, err := os.Readlink(link)
		if err != nil {
			_ = os.Remove(entry) // stale
			continue
		}
		if target == path && f.valid[path] {
			out = append(out, nixexec.RootLine{Link: link, Path: target})
		}
	}
	return out, nil
}

// alive reports whether a GC would keep path: some automatic entry leads
// through an existing link to it.
func (f *fakeNix) alive(ctx context.Context, path string) bool { //nolint:unparam // test helper
	roots, _ := f.QueryRoots(ctx, path)
	return len(roots) > 0
}

type env struct {
	t     *testing.T
	m     *Manager
	nix   *fakeNix
	state string
	n     int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "state")
	auto := filepath.Join(root, "auto")
	for _, d := range []string{state, auto} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fn := &fakeNix{t: t, auto: auto, valid: map[string]bool{pA: true, pB: true}}
	return &env{t: t, nix: fn, state: state, m: &Manager{StateDir: state, AutoDir: auto, UID: os.Getuid(), AutoUID: os.Getuid(), Nix: fn}}
}

func clock() func() time.Time {
	t := time.Unix(1_800_000_000, 0)
	return func() time.Time { t = t.Add(time.Second); return t }
}

func (e *env) build() *buildjournal.Journal {
	e.t.Helper()
	e.n++
	id := fmt.Sprintf("hb-20261129T1200%02dZ-abcdef", e.n)
	j, err := buildjournal.Create(filepath.Join(e.state, "builds", id), buildjournal.Registration{BuildID: id, OutPath: pA}, clock(), "b")
	if err != nil {
		e.t.Fatal(err)
	}
	e.append(j, "ADMITTED", nil)
	e.append(j, "STATE", map[string]any{"from": "PENDING", "to": "PLANNING"})
	return j
}

func (e *env) append(j *buildjournal.Journal, typ string, p map[string]any) {
	e.t.Helper()
	if _, err := j.Append(typ, "test", 0, p); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) reopen(j *buildjournal.Journal) *buildjournal.Journal {
	e.t.Helper()
	j2, _, err := buildjournal.Open(j.Dir(), clock(), "b2")
	if err != nil {
		e.t.Fatal(err)
	}
	return j2
}

func (e *env) recover(ctx context.Context, j *buildjournal.Journal) (*buildjournal.Journal, Report) {
	e.t.Helper()
	j = e.reopen(j)
	rep, err := e.m.Recover(ctx, j)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.reopen(j), rep
}

func types(j *buildjournal.Journal) string {
	var t []string
	for _, r := range j.Records() {
		t = append(t, r.Type)
	}
	return strings.Join(t, " ")
}

func rootState(rep Report, link string) RootReport {
	for _, r := range rep.Roots {
		if r.Link == link {
			return r
		}
	}
	return RootReport{}
}

func (e *env) admission(js ...*buildjournal.Journal) hostbuild.Admission {
	e.t.Helper()
	a, err := e.m.Admission(js)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// ---- registration ----

func TestRegisterInputHappyPath(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	if got := types(j); !strings.HasSuffix(got, "ROOT_INTENT ROOT_CREATED") {
		t.Errorf("records %s", got)
	}
	if err := e.m.Verify(ctx, link, pA); err != nil || !e.nix.alive(ctx, pA) {
		t.Errorf("not a verified root: %v", err)
	}
}

func TestRegisterInputRefusals(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	before := types(j)
	for _, p := range []string{"/nix/store/x", pA + "^out", "/tmp/a"} {
		if err := e.m.RegisterInput(ctx, j, p); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", p, err)
		}
	}
	e.nix.valid[pB] = false
	if err := e.m.RegisterInput(ctx, j, pB); !errors.Is(err, ErrRefused) {
		t.Errorf("invalid path: %v", err)
	}
	// Guard 7: an existing link to another store path is never overwritten.
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pB, link); err != nil {
		t.Fatal(err)
	}
	if err := e.m.RegisterInput(ctx, j, pA); !errors.Is(err, ErrRefused) {
		t.Errorf("overwrite not refused: %v", err)
	}
	if got, _ := os.Readlink(link); got != pB {
		t.Errorf("link changed to %s", got)
	}
	if types(j) != before || e.nix.calls != 0 {
		t.Errorf("refusals wrote %q or ran Nix %d times", types(j), e.nix.calls)
	}
}

func TestRegisterInputFailures(t *testing.T) {
	ctx := t.Context()
	for _, mode := range []string{"extra-activity", "exit1"} {
		e := newEnv(t)
		e.nix.mode = mode
		j := e.build()
		if err := e.m.RegisterInput(ctx, j, pA); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", mode, err)
		}
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		if exists(link) || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_FAILED") {
			t.Errorf("%s: link left (%t) or records %s", mode, exists(link), types(j))
		}
	}
}

// TestRegistrationK5Contract (5b-4, the registration-only contract): a
// registration whose client stream shows anything but the K5 activity set
// (a build, a build log line, substitution, a fixed-output fetch, fields,
// an incomplete stream) or that did not complete (cancellation, timeout)
// is refused: ROOT_FAILED, Strata's link removed, nothing protected, no
// ROOT_CREATED. A registration never counts as a build.
func TestRegistrationK5Contract(t *testing.T) {
	ctx := t.Context()
	rec := func(s string) string { return "@nix " + s + "\n" }
	cases := map[string]struct {
		stream string
		err    error
	}{
		"build (105)":                            {stream: k5Lines + rec(`{"action":"start","id":20,"level":0,"parent":0,"text":"","type":105}`) + rec(`{"action":"stop","id":20}`)},
		"build log line":                         {stream: k5Lines[:strings.LastIndex(strings.TrimSuffix(k5Lines, "\n"), "\n")+1] + rec(`{"action":"result","id":12,"type":101,"fields":["building"]}`) + k5Lines[strings.LastIndex(strings.TrimSuffix(k5Lines, "\n"), "\n")+1:]},
		"substitution (108)":                     {stream: k5Lines + rec(`{"action":"start","id":21,"level":0,"parent":0,"text":"","type":108}`) + rec(`{"action":"stop","id":21}`)},
		"fixed-output fetch (file transfer 101)": {stream: k5Lines + rec(`{"action":"start","id":22,"level":0,"parent":0,"text":"downloading","type":101}`) + rec(`{"action":"stop","id":22}`)},
		"copy (100)":                             {stream: k5Lines + rec(`{"action":"start","id":23,"level":0,"parent":0,"text":"","type":100}`) + rec(`{"action":"stop","id":23}`)},
		"waiting for a build":                    {stream: k5Lines + rec(`{"action":"start","id":24,"level":0,"parent":0,"text":"","type":111}`) + rec(`{"action":"stop","id":24}`)},
		"unexpected fields":                      {stream: strings.Replace(k5Lines, `"type":102}`, `"type":102,"fields":["x"]}`, 1)},
		"incomplete stream":                      {stream: strings.TrimSuffix(k5Lines, "\n")},
		"msg on success":                         {stream: k5Lines + rec(`{"action":"msg","level":0,"msg":"copying path"}`)},
		"client cancelled":                       {err: fmt.Errorf("%w: cancelled: context canceled", nixexec.ErrIncomplete)},
		"client timed out":                       {err: fmt.Errorf("%w: timed out after 2m0s", nixexec.ErrIncomplete)},
		"client output overflow":                 {err: nixexec.ErrOutputLimit},
	}
	for name, c := range cases {
		e := newEnv(t)
		e.nix.stream, e.nix.clientErr = c.stream, c.err
		j := e.build()
		if err := e.m.RegisterInput(ctx, j, pA); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		if exists(link) || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_FAILED") || strings.Contains(types(j), "ROOT_CREATED") {
			t.Errorf("%s: link left (%t) or records %s", name, exists(link), types(j))
		}
		if e.nix.alive(ctx, pA) {
			t.Errorf("%s: the path is protected", name)
		}
	}
	// Control: the exact K5 stream registers.
	e := newEnv(t)
	e.nix.stream = k5Lines
	if err := e.m.RegisterInput(ctx, e.build(), pA); err != nil {
		t.Errorf("K5 stream refused: %v", err)
	}
}

// ---- RC1–RC8 (§11.5.1) ----

func TestRC(t *testing.T) {
	ctx := t.Context()
	type check func(t *testing.T, e *env, j *buildjournal.Journal, rep Report, link string)
	cases := []struct {
		name  string
		setup func(e *env, j *buildjournal.Journal, link string)
		check check
	}{
		{"RC1 crash after ROOT_INTENT, before link creation", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
		}, func(t *testing.T, e *env, _ *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "failed" || r.Reason != ReasonInterruptedNotCreated || exists(link) || e.nix.calls != 0 {
				t.Errorf("%+v calls %d", r, e.nix.calls)
			}
		}},
		{"RC2 crash after temporary-link creation, before rename", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			e.nix.mode = "before-rename"
			_, _ = e.nix.RegisterRoot(ctx, link, pA)
			e.nix.mode = ""
		}, func(t *testing.T, e *env, _ *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "failed" || exists(link) || exists(link+".tmp-4242-1804289383") || e.nix.alive(ctx, pA) {
				t.Errorf("%+v", r)
			}
		}},
		{"RC3 crash after rename, before AddIndirectRoot", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			e.nix.mode = "after-rename"
			_, _ = e.nix.RegisterRoot(ctx, link, pA)
			e.nix.mode = ""
			if e.nix.alive(ctx, pA) {
				t.Fatal("setup: path already protected")
			}
		}, func(t *testing.T, e *env, _ *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "created" || !r.Recovered || !e.nix.alive(ctx, pA) {
				t.Errorf("%+v alive %t", r, e.nix.alive(ctx, pA))
			}
			if err := e.m.Verify(ctx, link, pA); err != nil {
				t.Error(err)
			}
		}},
		{"RC4 crash after registration, before verification", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			_, _ = e.nix.RegisterRoot(ctx, link, pA)
		}, func(t *testing.T, e *env, _ *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "created" || !r.Recovered || !e.nix.alive(ctx, pA) {
				t.Errorf("%+v", r)
			}
		}},
		{"RC5 crash after verification, ROOT_CREATED torn", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			_, _ = e.nix.RegisterRoot(ctx, link, pA)
			f, _ := os.OpenFile(filepath.Join(j.Dir(), buildjournal.JournalFile), os.O_WRONLY|os.O_APPEND, 0)
			_, _ = f.WriteString(`{"seq":5,"prev":"`)
			_ = f.Close()
		}, func(t *testing.T, _ *env, j *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "created" || !r.Recovered {
				t.Errorf("%+v", r)
			}
			q, _ := filepath.Glob(filepath.Join(j.Dir(), "journal.tail-*.quarantine"))
			if len(q) != 1 {
				t.Errorf("torn tail not quarantined: %v", q)
			}
		}},
		{"RC6 output collected before recovery", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			e.nix.mode = "after-rename"
			_, _ = e.nix.RegisterRoot(ctx, link, pA)
			e.nix.mode = ""
			e.nix.valid[pA] = false // GC collected it: the link didn't protect it
		}, func(t *testing.T, e *env, j *buildjournal.Journal, rep Report, link string) {
			r := rootState(rep, link)
			if r.State != "failed" || r.Reason != ReasonTargetInvalid || exists(link) || e.nix.calls != 1 {
				t.Errorf("%+v calls %d (no re-registration may start)", r, e.nix.calls)
			}
			if !strings.Contains(types(j), "ROOT_TARGET_INVALID") {
				t.Error(types(j))
			}
		}},
		{"RC7 link target changed before recovery", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			_ = os.MkdirAll(filepath.Dir(link), 0o700)
			_ = os.Symlink(pB, link)
		}, func(t *testing.T, e *env, _ *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "unresolved" || r.Observation != "ROOT_MISMATCH" {
				t.Errorf("%+v", r)
			}
			if got, _ := os.Readlink(link); got != pB || e.nix.calls != 0 {
				t.Errorf("entry changed (%s) or Nix ran", got)
			}
		}},
		{"RC8 automatic entry missing while P stays valid", func(e *env, j *buildjournal.Journal, link string) {
			if err := e.m.RegisterInput(ctx, j, pA); err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(filepath.Join(e.nix.auto, AutoEntryName(link)))
		}, func(t *testing.T, e *env, _ *buildjournal.Journal, rep Report, link string) {
			if r := rootState(rep, link); r.State != "created" || r.Observation != "ROOT_REREGISTERED" || !e.nix.alive(ctx, pA) {
				t.Errorf("%+v", r)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			j := e.build()
			// Keep the build non-terminal with an UNCERTAIN realization so
			// recovery doesn't release the roots before we inspect them.
			e.append(j, "GATE", map[string]any{"pid": int64(1)})
			link := e.m.InputLink(filepath.Base(j.Dir()), pA)
			c.setup(e, j, link)
			j2, rep := e.recover(ctx, j)
			c.check(t, e, j2, rep, link)
			// Idempotence: a second recovery changes nothing further.
			before := types(j2)
			j3, rep2 := e.recover(ctx, j2)
			if rootState(rep2, link).State != rootState(rep, link).State {
				t.Errorf("second recovery changed the state: %+v → %+v", rootState(rep, link), rootState(rep2, link))
			}
			if extra := strings.TrimPrefix(types(j3), before); strings.Contains(extra, "ROOT_") && !strings.Contains(extra, "ROOT_MISMATCH") {
				t.Errorf("second recovery journaled root records: %s", extra)
			}
			if r := rootState(rep2, link); r.State == "unresolved" && strings.Count(types(j3), "ROOT_MISMATCH") != 1 {
				t.Errorf("observation repeated: %s", types(j3))
			}
		})
	}
}

// Recovery crashed after its own steps (§11.5.1 properties): each state is
// settled the same way by the next run.
func TestRecoveryCrashIdempotence(t *testing.T) {
	ctx := t.Context()
	steps := []struct {
		name  string
		setup func(e *env, j *buildjournal.Journal, link string)
		want  string
	}{
		{"after RECOVERY re-register, before ROOT_CREATED (step 6–7)", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			_, _ = e.nix.RegisterRoot(ctx, link, pA)
			e.append(j, "RECOVERY", map[string]any{"link": link, "decision": "re-register", "observed": "x"})
		}, "created"},
		{"after ROOT_TARGET_INVALID and unlink, before ROOT_FAILED (step 5)", func(e *env, j *buildjournal.Journal, link string) {
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
			e.append(j, "ROOT_TARGET_INVALID", map[string]any{"link": link, "path": pA})
			e.nix.valid[pA] = false
		}, "failed"},
	}
	for _, s := range steps {
		s := s
		t.Run(s.name, func(t *testing.T) {
			e := newEnv(t)
			j := e.build()
			e.append(j, "GATE", map[string]any{"pid": int64(1)})
			link := e.m.InputLink(filepath.Base(j.Dir()), pA)
			s.setup(e, j, link)
			_, rep := e.recover(ctx, j)
			if r := rootState(rep, link); r.State != s.want {
				t.Errorf("%+v, want %s", r, s.want)
			} else if s.want == "failed" && r.Reason != ReasonTargetInvalid {
				t.Errorf("reason %q, want %s", r.Reason, ReasonTargetInvalid)
			}
		})
	}
	// A version-guard style refusal during step 6: the link is removed and
	// ROOT_FAILED journaled; no other registration.
	e := newEnv(t)
	j := e.build()
	e.append(j, "GATE", map[string]any{"pid": int64(1)})
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
	e.nix.mode = "after-rename"
	_, _ = e.nix.RegisterRoot(ctx, link, pA)
	e.nix.mode = "extra-activity"
	_, rep := e.recover(ctx, j)
	if r := rootState(rep, link); r.State != "failed" || exists(link) {
		t.Errorf("guard failure during recovery: %+v", r)
	}
}

// ---- RS1–RS5 and the state cross-product (§11.5.2) ----

func TestRS(t *testing.T) {
	ctx := t.Context()

	t.Run("RS1 unresolved intent, execution never started", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
		_ = os.MkdirAll(filepath.Dir(link), 0o700)
		_ = os.Symlink(pB, link) // RC7's mismatch: stays unresolved
		j, rep := e.recover(ctx, j)
		if rep.State != hostbuild.StateFailed || rep.Outcome != OutcomeInterruptedBeforeBuild || rootState(rep, link).State != "unresolved" {
			t.Errorf("%+v", rep)
		}
		if a := e.admission(j); a.State != hostbuild.AdmissionOpen {
			t.Errorf("unresolved registration created a D10 block: %+v", a)
		}
		if got, _ := os.Readlink(link); got != pB {
			t.Error("release removed the unresolved entry")
		}
	})

	t.Run("RS2 uncertain execution with created roots; re-registration changes nothing", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		if err := e.m.RegisterInput(ctx, j, pA); err != nil {
			t.Fatal(err)
		}
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateUncertain, "outcome": hostbuild.OutcomeControllerRestart})
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		_ = os.Remove(filepath.Join(e.nix.auto, AutoEntryName(link))) // force a re-registration
		j, rep := e.recover(ctx, j)
		if rep.State != hostbuild.StateUncertain || rootState(rep, link).Observation != "ROOT_REREGISTERED" || !e.nix.alive(ctx, pA) {
			t.Errorf("%+v", rep)
		}
		if a := e.admission(j); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonUnresolvedUncertain {
			t.Errorf("recovered root reopened admission: %+v", a)
		}
	})

	t.Run("RS3 uncertain execution plus an unresolved intent", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		linkB := e.m.InputLink(filepath.Base(j.Dir()), pB)
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": linkB, "path": pB})
		_ = os.MkdirAll(filepath.Dir(linkB), 0o700)
		_ = os.Symlink(pA, linkB)
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateUncertain, "outcome": hostbuild.OutcomeControllerRestart})
		j, rep := e.recover(ctx, j)
		if rep.State != hostbuild.StateUncertain || rootState(rep, linkB).State != "unresolved" {
			t.Errorf("%+v", rep)
		}
		if a := e.admission(j); a.State != hostbuild.AdmissionBlocked {
			t.Errorf("%+v", a)
		}
	})

	t.Run("RS4 recover-root not eligible with an unresolved intent", func(t *testing.T) {
		// recover-root (§11.6) is 5b-7; the eligibility input it needs is
		// the unresolved intent being reported, which is checked here.
		e := newEnv(t)
		j := e.build()
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
		_ = os.MkdirAll(filepath.Dir(link), 0o700)
		_ = os.Symlink(pB, link)
		_, rep := e.recover(ctx, j)
		if rootState(rep, link).State != "unresolved" {
			t.Errorf("%+v", rep)
		}
	})

	t.Run("RS5 build-root intent without ROOT_CREATED after CLIENT_EXIT", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		blink := filepath.Join(e.state, "gcroots", "builds", filepath.Base(j.Dir()))
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindBuild, "link": blink, "path": pA})
		e.append(j, "CLIENT_EXIT", map[string]any{"status": int64(0)})
		j, rep := e.recover(ctx, j)
		if r := rootState(rep, blink); r.State != "unresolved" || r.Recovered {
			t.Errorf("%+v", r)
		}
		if rep.Terminal || e.nix.calls != 0 {
			t.Errorf("recovery classified the build or registered: %+v", rep)
		}
		if a := e.admission(j); a.State == hostbuild.AdmissionOpen {
			t.Errorf("%+v", a)
		}
	})

	t.Run("cross-product: registration × execution", func(t *testing.T) {
		cases := []struct {
			name      string
			terminal  string // "" = realization never started
			wantState string
			wantAdmit string
		}{
			{"created + never started", "", hostbuild.StateFailed, hostbuild.AdmissionOpen},
			{"created + FAILED", hostbuild.StateFailed, hostbuild.StateFailed, hostbuild.AdmissionOpen},
			{"created + SUCCEEDED", hostbuild.StateSucceeded, hostbuild.StateSucceeded, hostbuild.AdmissionOpen},
			{"created + UNCERTAIN", hostbuild.StateUncertain, hostbuild.StateUncertain, hostbuild.AdmissionBlocked},
		}
		for _, c := range cases {
			e := newEnv(t)
			j := e.build()
			if err := e.m.RegisterInput(ctx, j, pA); err != nil {
				t.Fatal(err)
			}
			if c.terminal != "" {
				e.append(j, "GATE", map[string]any{"pid": int64(1)})
				e.append(j, "CLIENT_EXIT", map[string]any{"status": int64(0)})
				e.append(j, "TERMINAL", map[string]any{"state": c.terminal, "outcome": "x"})
			}
			j, rep := e.recover(ctx, j)
			link := e.m.InputLink(filepath.Base(j.Dir()), pA)
			if rep.State != c.wantState || e.admission(j).State != c.wantAdmit {
				t.Errorf("%s: %+v admission %+v", c.name, rep, e.admission(j))
			}
			released := rootState(rep, link).State == "released"
			if released != (c.terminal != hostbuild.StateUncertain) || released == e.nix.alive(ctx, pA) {
				t.Errorf("%s: released %t alive %t", c.name, released, e.nix.alive(ctx, pA))
			}
		}
	})

	t.Run("a registration failure alone creates no execution uncertainty", func(t *testing.T) {
		e := newEnv(t)
		e.nix.mode = "extra-activity"
		j := e.build()
		_ = e.m.RegisterInput(ctx, j, pA)
		st, _ := e.m.BuildStatus(j)
		if st.State != hostbuild.StatePlanning || st.Terminal {
			t.Errorf("%+v", st)
		}
		j, rep := e.recover(ctx, j)
		if rep.State != hostbuild.StateFailed || e.admission(j).State != hostbuild.AdmissionOpen {
			t.Errorf("%+v", rep)
		}
	})
}

// ---- D10 with roots (§9.4, AD1–AD6 plus root operations) ----

func TestAdmissionWithRoots(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	unc := e.build()
	if err := e.m.RegisterInput(ctx, unc, pA); err != nil {
		t.Fatal(err)
	}
	e.append(unc, "GATE", map[string]any{"pid": int64(1)})
	e.append(unc, "TERMINAL", map[string]any{"state": hostbuild.StateUncertain, "outcome": hostbuild.OutcomeControllerRestart})
	blocked := func(why string, js ...*buildjournal.Journal) {
		t.Helper()
		if a := e.admission(js...); a.State != hostbuild.AdmissionBlocked {
			t.Errorf("%s: %+v", why, a)
		}
	}
	blocked("uncertain", unc)
	// Root release alone (without RESOLUTION) doesn't reopen.
	if _, err := e.m.Release(unc, KindInput); err != nil {
		t.Fatal(err)
	}
	unc = e.reopen(unc)
	blocked("after root release without resolution", unc)
	// Recovery and a "restart" (new boot ID on reopen) don't reopen.
	unc, _ = e.recover(ctx, unc)
	blocked("after recovery and restart", unc)
	// A refused resolution doesn't reopen.
	e.append(unc, "RESOLVE_REFUSED", map[string]any{"uid": int64(0), "observations": "T2 not established"})
	blocked("after a refused resolution", unc)
	// An interrupted resolution (D6), well formed or malformed (here with
	// RESOLUTION's fields), is never a resolution: still blocked, and
	// startup recovery releases nothing for it.
	e.append(unc, "RESOLVE_INTERRUPTED", map[string]any{"uid": int64(0), "reason": "controller-shutdown", "stage": "window", "observed": int64(3)})
	e.append(unc, "RESOLVE_INTERRUPTED", map[string]any{"conclusion": "x", "sha256": "y", "evidence": "z"})
	before := len(unc.Records())
	unc, _ = e.recover(ctx, unc)
	blocked("after interrupted resolutions and recovery", unc)
	for _, r := range unc.Records()[before:] {
		if strings.HasPrefix(r.Type, "ROOTS_RELEASE") {
			t.Fatalf("recovery released roots after RESOLVE_INTERRUPTED: %v", types(unc))
		}
	}
	if st, err := e.m.BuildStatus(unc); err != nil || st.Resolution || st.RootsReleased {
		t.Fatalf("an interrupted resolution reads as resolved: %+v %v", st, err)
	}
	// RESOLUTION without ROOTS_RELEASED: still blocked (release pending).
	e.append(unc, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "x", "evidence": "y"})
	if a := e.admission(unc); a.Reason != hostbuild.ReasonResolutionReleasePending {
		t.Errorf("%+v", a)
	}
	// Startup recovery completes the release after RESOLUTION: reopens.
	unc, _ = e.recover(ctx, unc)
	if a := e.admission(unc); a.State != hostbuild.AdmissionOpen {
		t.Errorf("after a completed resolution: %+v (%s)", a, types(unc))
	}
	// A corrupt journal (a modified middle record) blocks, and recovery
	// doesn't touch it.
	d := e.build()
	e.append(d, "STATE", map[string]any{"from": "PLANNING", "to": "PLANNING"})
	p := filepath.Join(d.Dir(), buildjournal.JournalFile)
	b, _ := os.ReadFile(p)
	b = []byte(strings.Replace(string(b), `"to":"PLANNING"`, `"to":"PLANNINX"`, 1))
	_ = os.WriteFile(p, b, 0o600) //nolint:gosec // test directory
	d2, v2, _ := buildjournal.Open(d.Dir(), clock(), "b")
	if v2.Corrupt == "" {
		t.Fatal("setup: journal not corrupt")
	}
	rep, _ := e.m.Recover(ctx, d2)
	if rep.Corrupt == "" {
		t.Error("corrupt journal not reported")
	}
	if a := e.admission(unc, d2); a.State != hostbuild.AdmissionBlocked || a.Reason != hostbuild.ReasonJournalCorrupt {
		t.Errorf("corrupt journal: %+v", a)
	}
}

// ---- TL1–TL6 (§11.7) ----

func TestTL(t *testing.T) {
	ctx := t.Context()
	setup := func(t *testing.T) (*env, *buildjournal.Journal, string, string) {
		e := newEnv(t)
		j := e.build()
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
		e.nix.mode = "before-rename"
		_, _ = e.nix.RegisterRoot(ctx, link, pA)
		e.nix.mode = ""
		return e, j, link, filepath.Dir(link)
	}
	dirEntries := func(d string) []string {
		ents, _ := os.ReadDir(d)
		var n []string
		for _, x := range ents {
			n = append(n, x.Name())
		}
		sort.Strings(n)
		return n
	}
	base := filepath.Base(e0InputBase())

	t.Run("TL1 temporary link of an interrupted registration", func(t *testing.T) {
		e, j, _, d := setup(t)
		j, _ = e.recover(ctx, j)
		c := lastCleanup(j)
		if !c.Bool("complete") || len(c.Strs("removed")) != 1 || exists(d) {
			t.Errorf("%v; dir %v", c.Payload, dirEntries(d))
		}
	})
	t.Run("TL2 unrecognized temporary-looking names preserved", func(t *testing.T) {
		e, j, _, d := setup(t)
		odd := []string{base + ".tmp-12-x", base + ".tmp-0012-1", "other.tmp-1-1", base + ".tmp", base + ".tmp-0-1", base + ".tmp-4194304-1", base + ".tmp-1-2147483648"}
		for _, n := range odd {
			_ = os.Symlink(pA, filepath.Join(d, n))
		}
		j, _ = e.recover(ctx, j)
		c := lastCleanup(j)
		got := dirEntries(d)
		for _, n := range odd {
			if !contains(got, n) {
				t.Errorf("%s removed", n)
			}
		}
		if len(c.Strs("removed")) != 1 || c.Bool("complete") {
			t.Errorf("%v", c.Payload)
		}
	})
	t.Run("TL3 regular file with a temporary name", func(t *testing.T) {
		e, j, _, d := setup(t)
		n := base + ".tmp-77-1"
		_ = os.WriteFile(filepath.Join(d, n), nil, 0o600)
		j, _ = e.recover(ctx, j)
		c := lastCleanup(j)
		if !contains(dirEntries(d), n) || c.Bool("complete") || !contains(c.Strs("remaining"), n) {
			t.Errorf("%v", c.Payload)
		}
	})
	t.Run("TL4 symlink with an unexpected target", func(t *testing.T) {
		e, j, _, d := setup(t)
		n := base + ".tmp-78-1"
		_ = os.Symlink(pB, filepath.Join(d, n))
		var before syscall.Stat_t
		_ = syscall.Lstat(filepath.Join(d, n), &before)
		j, _ = e.recover(ctx, j)
		if c := lastCleanup(j); !contains(dirEntries(d), n) || c.Bool("complete") {
			t.Errorf("%v", c.Payload)
		}
		var after syscall.Stat_t
		_ = syscall.Lstat(filepath.Join(d, n), &after)
		if after.Ino != before.Ino || after.Ctim != before.Ctim {
			t.Error("a foreign entry was renamed or changed (it must not be touched)")
		}
	})
	t.Run("TL5 cleanup interrupted midway, then retried", func(t *testing.T) {
		e, j, link, d := setup(t)
		second := link + ".tmp-99-5"
		_ = os.Symlink(pA, second)
		// Interrupted after its private rename of the first candidate.
		tmp := link + ".tmp-4242-1804289383"
		private := filepath.Join(d, fmt.Sprintf("%s%d", privatePrefix, inode(t, tmp)))
		_ = os.Rename(tmp, private)
		j, _ = e.recover(ctx, j)
		c := lastCleanup(j)
		if !c.Bool("complete") || exists(private) || exists(second) || exists(d) {
			t.Errorf("%v; %v", c.Payload, dirEntries(d))
		}
	})
	t.Run("TL6 directory non-empty after safe cleanup", func(t *testing.T) {
		e, j, _, d := setup(t)
		_ = os.WriteFile(filepath.Join(d, "operator-note"), nil, 0o600)
		j, _ = e.recover(ctx, j)
		c := lastCleanup(j)
		if !c.Bool("complete") || !contains(c.Strs("unknown"), "operator-note") || !exists(filepath.Join(d, "operator-note")) {
			t.Errorf("%v", c.Payload)
		}
	})
	t.Run("replacement between inspection and removal", func(t *testing.T) {
		e, j, link, d := setup(t)
		tmp := link + ".tmp-4242-1804289383"
		e.m.beforeRemove = func(string) {
			_ = os.Remove(tmp)
			_ = os.Symlink(pA, tmp) // same name and target, new inode
		}
		j, _ = e.recover(ctx, j)
		if c := lastCleanup(j); !exists(tmp) || c.Bool("complete") {
			t.Errorf("replaced entry removed: %v %v", c.Payload, dirEntries(d))
		}
	})
	t.Run("wrong build: another build's directory is never touched", func(t *testing.T) {
		e, j, link, _ := setup(t)
		other := e.build()
		od := filepath.Dir(e.m.InputLink(filepath.Base(other.Dir()), pA))
		_ = os.MkdirAll(od, 0o700)
		foreign := filepath.Join(od, filepath.Base(link)+".tmp-5-5")
		_ = os.Symlink(pA, foreign)
		_, _ = e.recover(ctx, j)
		if !exists(foreign) {
			t.Error("another build's temporary link removed")
		}
	})
	t.Run("cleanup failure leaves root and execution state unchanged", func(t *testing.T) {
		e, j, _, d := setup(t)
		n := base + ".tmp-77-1"
		_ = os.WriteFile(filepath.Join(d, n), nil, 0o600)
		j, rep := e.recover(ctx, j)
		if rep.State != hostbuild.StateFailed || e.admission(j).State != hostbuild.AdmissionOpen {
			t.Errorf("%+v", rep)
		}
	})
}

func e0InputBase() string { return pA[len("/nix/store/"):] }

// lastCleanup returns the last TMP_CLEANUP record, with "removed"
// replaced by the union over every TMP_CLEANUP record of the journal.
// The automatic entry must be the one named nix32(sha1(Lk)): a root
// reachable only through an entry under another name isn't verified.
func TestVerifyRequiresExpectedAutoEntry(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	if err := os.Rename(filepath.Join(e.nix.auto, AutoEntryName(link)), filepath.Join(e.nix.auto, "other-name")); err != nil {
		t.Fatal(err)
	}
	if !e.nix.alive(ctx, pA) {
		t.Fatal("setup: the renamed entry should still root the path")
	}
	if err := e.m.Verify(ctx, link, pA); err == nil {
		t.Error("verified without the expected automatic entry")
	}
}

// A created root whose link was replaced: recovery reports ROOT_MISMATCH
// and never re-registers (Nix would replace the foreign link).
func TestCreatedRootMismatchPreserved(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	e.append(j, "GATE", map[string]any{"pid": int64(1)})
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	_ = os.Remove(link)
	_ = os.Symlink(pB, link)
	calls := e.nix.calls
	_, rep := e.recover(ctx, j)
	if r := rootState(rep, link); r.Observation != "ROOT_MISMATCH" {
		t.Errorf("%+v", r)
	}
	if got, _ := os.Readlink(link); got != pB || e.nix.calls != calls {
		t.Errorf("foreign link changed (%s) or Nix ran", got)
	}
}

// An unresolved intent whose entry is Strata's own link to P (the
// validity check failed, so recovery couldn't settle it) is never removed
// by release (§11.5.2 rule 4).
func TestReleaseSkipsUnresolvedOwnLink(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pB); err != nil {
		t.Fatal(err)
	}
	link := e.m.InputLink(filepath.Base(j.Dir()), pA)
	e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
	_, _ = e.nix.RegisterRoot(ctx, link, pA)
	e.nix.validityErr = true
	j, rep := e.recover(ctx, j)
	if r := rootState(rep, link); r.State != "unresolved" {
		t.Fatalf("%+v", r)
	}
	if rep.State != hostbuild.StateFailed || rootState(rep, e.m.InputLink(filepath.Base(j.Dir()), pB)).State != "released" {
		t.Errorf("%+v", rep)
	}
	if got, _ := os.Readlink(link); got != pA {
		t.Errorf("release removed the unresolved intent's link (%q)", got)
	}
}

func lastCleanup(j *buildjournal.Journal) buildjournal.Record {
	var r buildjournal.Record
	var removed []string
	for _, x := range j.Records() {
		if x.Type == "TMP_CLEANUP" {
			r = x
			removed = append(removed, x.Strs("removed")...)
		}
	}
	p := map[string]any{}
	for k, v := range r.Payload {
		p[k] = v
	}
	p["removed"] = removed
	r.Payload = p
	return r
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func inode(t *testing.T, p string) uint64 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return st.Ino
}

func TestAutoEntryName(t *testing.T) {
	// Known value: nix32 of SHA-1("") is the Nix encoding of
	// da39a3ee5e6b4b0d3255bfef95601890afd80709.
	if got := AutoEntryName(""); len(got) != 32 {
		t.Fatalf("%q", got)
	}
	if nix32([]byte{0}) != "00" || nix32([]byte{0xff}) != "7z" {
		t.Errorf("%q %q", nix32([]byte{0}), nix32([]byte{0xff}))
	}
}

// ---- N39 regressions: recovery never overwrites a foreign link ----

func TestN39ForeignLinkRegression(t *testing.T) {
	ctx := t.Context()
	t.Run("foreign link introduced between inspection and re-registration", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		link := e.m.InputLink(filepath.Base(j.Dir()), pA)
		e.append(j, "ROOT_INTENT", map[string]any{"kind": KindInput, "link": link, "path": pA})
		e.nix.mode = "after-rename"
		_, _ = e.nix.RegisterRoot(ctx, link, pA)
		e.nix.mode = ""
		calls := e.nix.calls
		e.nix.onValidity = func(string) { // step 5 runs after step 4's inspection
			_ = os.Remove(link)
			_ = os.Symlink(pB, link)
			e.nix.onValidity = nil
		}
		j, rep := e.recover(ctx, j)
		if r := rootState(rep, link); r.State != "unresolved" {
			t.Errorf("%+v", r)
		}
		if got, _ := os.Readlink(link); got != pB || e.nix.calls != calls {
			t.Errorf("foreign link replaced (%s) or Nix ran (%d)", got, e.nix.calls-calls)
		}
		if exists(filepath.Join(e.nix.auto, AutoEntryName(link))) {
			t.Error("automatic entry registered for the foreign link")
		}
		if !strings.Contains(types(j), "RECOVERY") {
			t.Error(types(j))
		}
		// Repeated recovery (a restart): unchanged, one ROOT_MISMATCH.
		j, rep = e.recover(ctx, j)
		j, _ = e.recover(ctx, j)
		if got, _ := os.Readlink(link); got != pB || strings.Count(types(j), "ROOT_MISMATCH") != 1 || rootState(rep, link).State != "unresolved" {
			t.Errorf("after repeated recovery: %s, %s", got, types(j))
		}
	})
}

// ---- N44 regressions: resolution and release recovery ----

func uncertainWithRoot(ctx context.Context, t *testing.T, e *env) (*buildjournal.Journal, string) {
	t.Helper()
	j := e.build()
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	e.append(j, "GATE", map[string]any{"pid": int64(1)})
	e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateUncertain, "outcome": hostbuild.OutcomeControllerRestart})
	return j, e.m.InputLink(filepath.Base(j.Dir()), pA)
}

func TestN44ResolutionReleaseRegression(t *testing.T) {
	ctx := t.Context()
	open := func(e *env, j *buildjournal.Journal) bool { return e.admission(j).State == hostbuild.AdmissionOpen }

	t.Run("crash after RESOLUTION, before release", func(t *testing.T) {
		e := newEnv(t)
		j, link := uncertainWithRoot(ctx, t, e)
		e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
		if open(e, j) {
			t.Fatal("open before release")
		}
		j, _ = e.recover(ctx, j)
		if !open(e, j) || exists(link) || e.nix.alive(ctx, pA) {
			t.Errorf("%s", types(j))
		}
	})
	t.Run("crash after all unlinks, before ROOTS_RELEASED", func(t *testing.T) {
		e := newEnv(t)
		j, link := uncertainWithRoot(ctx, t, e)
		e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
		e.append(j, "ROOTS_RELEASE_INTENT", map[string]any{"links": []string{link}})
		_ = os.Remove(link)
		if open(e, j) {
			t.Fatal("open without ROOTS_RELEASED")
		}
		j, _ = e.recover(ctx, j)
		if !open(e, j) || !strings.HasSuffix(types(j), "ROOTS_RELEASED") && !strings.Contains(types(j), "ROOTS_RELEASED") {
			t.Errorf("%s", types(j))
		}
		// Repeated recovery after ROOTS_RELEASED adds nothing.
		before := types(j)
		j, _ = e.recover(ctx, j)
		if types(j) != before || !open(e, j) {
			t.Errorf("repeated recovery wrote %s", strings.TrimPrefix(types(j), before))
		}
	})
	t.Run("foreign link at release after RESOLUTION: never deleted, admission stays blocked", func(t *testing.T) {
		e := newEnv(t)
		j, link := uncertainWithRoot(ctx, t, e)
		e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
		_ = os.Remove(link)
		_ = os.Symlink(pB, link)
		for i := 0; i < 2; i++ {
			j, _ = e.recover(ctx, j)
		}
		if got, _ := os.Readlink(link); got != pB {
			t.Errorf("foreign link changed to %q", got)
		}
		if open(e, j) || strings.Contains(types(j), "ROOTS_RELEASED") {
			t.Errorf("admission reopened or ROOTS_RELEASED written: %s", types(j))
		}
		if !strings.Contains(types(j), "RECOVERY") {
			t.Error(types(j))
		}
		// O1: one incomplete outcome after the two recoveries; a third
		// leaves the journal unchanged.
		if got := o1Incomplete(j); len(got) != 1 {
			t.Errorf("release-incomplete records %v: %s", got, types(j))
		}
		before := types(j)
		j, _ = e.recover(ctx, j)
		if types(j) != before {
			t.Errorf("a third recovery wrote %s", strings.TrimPrefix(types(j), before))
		}
	})
	t.Run("unresolved UNCERTAIN build with no valid root stays blocked", func(t *testing.T) {
		e := newEnv(t)
		j := e.build()
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateUncertain, "outcome": hostbuild.OutcomeControllerRestart})
		j, _ = e.recover(ctx, j)
		if open(e, j) {
			t.Error("reopened")
		}
	})
}

// ---- N45: durable publication and release ordering ----

func TestN45Ordering(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j := e.build()
	var synced []string
	e.m.syncHook = func(p string) error {
		if strings.Contains(types(e.reopen(j)), "ROOT_CREATED") {
			t.Errorf("fsync of %s after ROOT_CREATED", p)
		}
		synced = append(synced, p)
		return nil
	}
	if err := e.m.RegisterInput(ctx, j, pA); err != nil {
		t.Fatal(err)
	}
	id := filepath.Base(j.Dir())
	want := []string{
		filepath.Join(e.state, "gcroots", "inputs", id),
		filepath.Join(e.state, "gcroots", "inputs"),
		filepath.Join(e.state, "gcroots"),
		e.state,
		e.nix.auto,
		filepath.Dir(e.nix.auto),
	}
	if strings.Join(synced, " ") != strings.Join(want, " ") {
		t.Errorf("fsync order\n got %v\nwant %v", synced, want)
	}
}

func TestN45SyncFailureKeepsIntent(t *testing.T) {
	ctx := t.Context()
	for _, failAt := range []string{"inputs", "auto"} {
		t.Run(failAt, func(t *testing.T) {
			e := newEnv(t)
			j := e.build()
			e.append(j, "GATE", map[string]any{"pid": int64(1)})
			e.m.syncHook = func(p string) error {
				if filepath.Base(p) == failAt || (failAt == "inputs" && strings.Contains(p, "/inputs/")) {
					return syscall.EIO
				}
				return nil
			}
			err := e.m.RegisterInput(ctx, j, pA)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "durability") {
				t.Fatalf("%v", err)
			}
			link := e.m.InputLink(filepath.Base(j.Dir()), pA)
			got := types(e.reopen(j))
			if strings.Contains(got, "ROOT_CREATED") || strings.Contains(got, "ROOT_FAILED") || !exists(link) {
				t.Errorf("records %s, link %t", got, exists(link))
			}
			st, _ := e.m.Status(e.reopen(j))
			if rootState(st, link).State != "unresolved" {
				t.Errorf("%+v", st)
			}
			// Recovery while fsync still fails: unresolved, link kept.
			j, rep := e.recover(ctx, j)
			if rootState(rep, link).State != "unresolved" || !exists(link) {
				t.Errorf("%+v", rep)
			}
			// Once fsync works, recovery re-verifies and records the root.
			e.m.syncHook = nil
			_, rep = e.recover(ctx, j)
			if r := rootState(rep, link); r.State != "created" || !r.Recovered || !e.nix.alive(ctx, pA) {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestN45ReleaseSyncs(t *testing.T) {
	ctx := t.Context()
	t.Run("absent link (earlier unsynced unlink): its directory is fsynced before ROOTS_RELEASED", func(t *testing.T) {
		e := newEnv(t)
		j, link := uncertainWithRoot(ctx, t, e)
		e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
		e.append(j, "ROOTS_RELEASE_INTENT", map[string]any{"links": []string{link}})
		_ = os.Remove(link)
		syncedDir := false
		e.m.syncHook = func(p string) error {
			if p == filepath.Dir(link) {
				if strings.Contains(types(e.reopen(j)), "ROOTS_RELEASED") {
					t.Error("directory fsynced after ROOTS_RELEASED")
				}
				syncedDir = true
			}
			return nil
		}
		j, _ = e.recover(ctx, j)
		if !syncedDir || e.admission(j).State != hostbuild.AdmissionOpen {
			t.Errorf("synced %t, %s", syncedDir, types(j))
		}
	})
	t.Run("release fsync failure: no ROOTS_RELEASED, admission stays blocked", func(t *testing.T) {
		e := newEnv(t)
		j, link := uncertainWithRoot(ctx, t, e)
		e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
		e.m.syncHook = func(p string) error {
			if p == filepath.Dir(link) {
				return syscall.EIO
			}
			return nil
		}
		j, _ = e.recover(ctx, j)
		if strings.Contains(types(j), "ROOTS_RELEASED") || e.admission(j).State == hostbuild.AdmissionOpen {
			t.Errorf("%s", types(j))
		}
		e.m.syncHook = nil
		j, _ = e.recover(ctx, j)
		if e.admission(j).State != hostbuild.AdmissionOpen {
			t.Errorf("%s", types(j))
		}
	})
}

// TestBuildRootLivePath (5b-6): the build-root intent is journaled before
// the client; afterwards the link the client created is published durably
// and verified (ROOT_CREATED), an absent link is ROOT_FAILED not-created,
// and a link to another path is ROOT_MISMATCH, unresolved and preserved.
// Nothing is ever re-registered or removed here.
func TestBuildRootLivePath(t *testing.T) {
	ctx := t.Context()
	// Created by the client (as nix-store --add-root does: link + entry).
	e := newEnv(t)
	j := e.build()
	link, err := e.m.IntendBuildRoot(j, pA)
	if err != nil || link != e.m.BuildLink(filepath.Base(j.Dir())) {
		t.Fatalf("intent: %s %v", link, err)
	}
	if _, err := e.nix.RegisterRoot(ctx, link, pA); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); !ok || err != nil {
		t.Fatalf("created: %v %v", ok, err)
	}
	if got := types(j); !strings.HasSuffix(got, "ROOT_INTENT ROOT_CREATED") || !e.nix.alive(ctx, pA) {
		t.Errorf("records %s", got)
	}
	// Idempotent.
	if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); !ok || err != nil || strings.Count(types(j), "ROOT_CREATED") != 1 {
		t.Errorf("second completion: %v %v %s", ok, err, types(j))
	}
	// The link already exists: no intent.
	j2 := e.build()
	l2 := e.m.BuildLink(filepath.Base(j2.Dir()))
	if err := os.Symlink(pB, l2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.IntendBuildRoot(j2, pA); !errors.Is(err, ErrRefused) || strings.Contains(types(j2), "ROOT_INTENT") {
		t.Errorf("existing link: %v %s", err, types(j2))
	}

	// Not created (build failed or killed).
	e = newEnv(t)
	j = e.build()
	if _, err := e.m.IntendBuildRoot(j, pA); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_FAILED") {
		t.Errorf("absent: %v %v %s", ok, err, types(j))
	}

	// A link to another path: mismatch, preserved, unresolved.
	e = newEnv(t)
	j = e.build()
	link, _ = e.m.IntendBuildRoot(j, pA)
	_ = os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink(pB, link); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); ok || err != nil || !strings.HasSuffix(types(j), "ROOT_INTENT ROOT_MISMATCH") {
		t.Errorf("mismatch: %v %v %s", ok, err, types(j))
	}
	if got, _ := os.Readlink(link); got != pB {
		t.Errorf("foreign link changed: %s", got)
	}

	// A link without its automatic entry is not a root: unresolved.
	e = newEnv(t)
	j = e.build()
	link, _ = e.m.IntendBuildRoot(j, pA)
	_ = os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink(pA, link); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.m.CompleteBuildRoot(ctx, j, pA); ok || err != nil || strings.Contains(types(j), "ROOT_CREATED") {
		t.Errorf("link without entry: %v %v %s", ok, err, types(j))
	}
}

// TestRS5BuildIntentPreserved: a build-root intent left without
// ROOT_CREATED by a crash (the live CompleteBuildRoot never ran) stays
// unresolved at startup, whatever is at the link: no re-registration, no
// removal, no ROOT_FAILED/ROOT_CREATED/RECOVERY/ROOT_MISMATCH for it, no
// GC protection claimed; repeated recovery changes nothing. Execution and
// admission follow the build's own classification (RS5, §11.5.2).
func TestRS5BuildIntentPreserved(t *testing.T) {
	ctx := t.Context()
	type fs struct {
		name  string
		setup func(e *env, blink string)
	}
	entries := []fs{
		{"link absent", func(*env, string) {}},
		{"Strata's own link to a valid output, with its automatic entry", func(e *env, blink string) {
			if _, err := e.nix.RegisterRoot(context.Background(), blink, pA); err != nil {
				e.t.Fatal(err)
			}
		}},
		{"Strata's own link to an invalid output", func(e *env, blink string) {
			_ = os.MkdirAll(filepath.Dir(blink), 0o700)
			_ = os.Symlink(pA, blink)
			e.nix.valid[pA] = false
		}},
		{"foreign link (another path)", func(_ *env, blink string) {
			_ = os.MkdirAll(filepath.Dir(blink), 0o700)
			_ = os.Symlink(pB, blink)
		}},
		{"ambiguous entry (a regular file)", func(_ *env, blink string) {
			_ = os.MkdirAll(filepath.Dir(blink), 0o700)
			_ = os.WriteFile(blink, []byte("x"), 0o600)
		}},
	}
	executions := []struct {
		name      string
		recs      []string // after ROOT_INTENT {build}
		terminal  string   // "" = none
		wantState string
		wantAdmit string
	}{
		{"client exited, no evidence (realization uncertain)", []string{"CLIENT_EXIT"}, "", hostbuild.StateBuilding, hostbuild.AdmissionBusy},
		{"UNCERTAIN controller-restart", []string{"CLIENT_EXIT"}, hostbuild.StateUncertain, hostbuild.StateUncertain, hostbuild.AdmissionBlocked},
		{"FAILED (the build root is released only if created)", []string{"CLIENT_EXIT"}, hostbuild.StateFailed, hostbuild.StateFailed, hostbuild.AdmissionOpen},
	}
	snapshot := func(p string) string {
		fi, err := os.Lstat(p)
		if err != nil {
			return "absent"
		}
		tgt, _ := os.Readlink(p)
		return fmt.Sprintf("%v %s %d", fi.Mode(), tgt, inode(t, p))
	}
	for _, x := range executions {
		for _, f := range entries {
			name := x.name + " / " + f.name
			e := newEnv(t)
			j := e.build()
			if err := e.m.RegisterInput(ctx, j, pB); err != nil {
				t.Fatal(err)
			}
			e.append(j, "STATE", map[string]any{"from": "PLANNING", "to": "BUILDING"})
			blink := e.m.BuildLink(filepath.Base(j.Dir()))
			e.append(j, "ROOT_INTENT", map[string]any{"kind": KindBuild, "link": blink, "path": pA})
			e.append(j, "GATE", map[string]any{"pid": int64(1)})
			for _, r := range x.recs {
				e.append(j, r, map[string]any{"status": int64(0)})
			}
			if x.terminal != "" {
				e.append(j, "TERMINAL", map[string]any{"state": x.terminal, "outcome": "x"})
				e.append(j, "STATE", map[string]any{"from": hostbuild.StateBuilding, "to": x.terminal})
			}
			f.setup(e, blink)
			calls, before, entry := e.nix.calls, snapshot(blink), snapshot(filepath.Join(e.nix.auto, AutoEntryName(blink)))
			n := len(j.Records())
			var rep Report
			for i := range 2 {
				j, rep = e.recover(ctx, j)
				for _, r := range j.Records()[n:] {
					if r.Str("link") == blink || (r.Type == "TERMINAL" && x.terminal == "") {
						t.Errorf("%s: recovery %d wrote %s %v", name, i, r.Type, r.Payload)
					}
				}
				if e.nix.calls != calls {
					t.Errorf("%s: recovery %d registered a root", name, i)
				}
				if got := snapshot(blink); got != before {
					t.Errorf("%s: recovery %d changed the link: %s → %s", name, i, before, got)
				}
				if got := snapshot(filepath.Join(e.nix.auto, AutoEntryName(blink))); got != entry {
					t.Errorf("%s: recovery %d changed the automatic entry: %s → %s", name, i, entry, got)
				}
				r := rootState(rep, blink)
				if r.State != "unresolved" || r.Recovered || r.Kind != KindBuild {
					t.Errorf("%s: recovery %d reported %+v (never created, never GC protection)", name, i, r)
				}
				if rep.State != x.wantState || rep.Terminal != (x.terminal != "") {
					t.Errorf("%s: recovery %d execution %s terminal %v", name, i, rep.State, rep.Terminal)
				}
				if a := e.admission(j); a.State != x.wantAdmit {
					t.Errorf("%s: recovery %d admission %+v, want %s", name, i, a, x.wantAdmit)
				}
				n = len(j.Records())
			}
			if st, err := e.m.Status(j); err != nil || rootState(st, blink).State != "unresolved" {
				t.Errorf("%s: status %+v %v", name, rootState(st, blink), err)
			}
		}
	}
}

// ---- O1: a release that keeps a foreign link is idempotent across
// startups (S8/C criteria §8 O1) ----

const pForeign = "/nix/store/2123456789abcdfghijklmnpqrsvwxyz-foreign"

// o1Setup is a terminal build (state) with created input roots for paths,
// each link then replaced by a symlink to pForeign: no longer Strata's own
// link, so no release may remove it (N38).
func o1Setup(ctx context.Context, t *testing.T, e *env, state string, resolved bool, paths ...string) (*buildjournal.Journal, []string) {
	t.Helper()
	j := e.build()
	var links []string
	for _, p := range paths {
		if err := e.m.RegisterInput(ctx, j, p); err != nil {
			t.Fatal(err)
		}
		links = append(links, e.m.InputLink(filepath.Base(j.Dir()), p))
	}
	switch state {
	case hostbuild.StateFailed:
		e.append(j, "STATE", map[string]any{"from": "PLANNING", "to": hostbuild.StateFailed})
		e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateFailed, "outcome": "build-failed"})
	case hostbuild.StateSucceeded:
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateSucceeded, "outcome": "built"})
	default:
		e.append(j, "GATE", map[string]any{"pid": int64(1)})
		e.append(j, "TERMINAL", map[string]any{"state": hostbuild.StateUncertain, "outcome": hostbuild.OutcomeControllerRestart})
	}
	if resolved {
		e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
	}
	for _, l := range links {
		if err := os.Remove(l); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(pForeign, l); err != nil {
			t.Fatal(err)
		}
	}
	return j, links
}

func o1Added(j *buildjournal.Journal, from int) []buildjournal.Record { return j.Records()[from:] }

func o1Types(rs []buildjournal.Record) string {
	var t []string
	for _, r := range rs {
		t = append(t, r.Type)
	}
	return strings.Join(t, " ")
}

func o1Incomplete(j *buildjournal.Journal) [][]string {
	var out [][]string
	for _, r := range j.Records() {
		if r.Type == "RECOVERY" && r.Str("decision") == "release-incomplete" {
			out = append(out, r.Strs("preserved"))
		}
	}
	return out
}

// o1Foreign checks every link is still the same foreign symlink (target and
// inode).
func o1Foreign(t *testing.T, links []string, inodes map[string]uint64) {
	t.Helper()
	for _, l := range links {
		if got, err := os.Readlink(l); err != nil || got != pForeign {
			t.Fatalf("foreign link %s changed: %q %v", l, got, err)
		}
		if inodes[l] != inode(t, l) {
			t.Fatalf("foreign link %s replaced (inode)", l)
		}
	}
}

func TestO1ForeignLinkReleaseIdempotent(t *testing.T) {
	ctx := t.Context()
	for _, c := range []struct {
		name      string
		state     string
		resolved  bool
		release   bool // startup recovery attempts a release of the input root
		admission string
	}{
		{"resolved UNCERTAIN", hostbuild.StateUncertain, true, true, hostbuild.AdmissionBlocked},
		{"FAILED", hostbuild.StateFailed, false, true, hostbuild.AdmissionOpen},
		{"SUCCEEDED", hostbuild.StateSucceeded, false, true, hostbuild.AdmissionOpen},
		{"unresolved UNCERTAIN (roots kept, never released)", hostbuild.StateUncertain, false, false, hostbuild.AdmissionBlocked},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			j, links := o1Setup(ctx, t, e, c.state, c.resolved, pA)
			inodes := map[string]uint64{links[0]: inode(t, links[0])}
			n := len(j.Records())
			var rep Report
			j, rep = e.recover(ctx, j)
			first := o1Added(j, n)
			want := "ROOT_MISMATCH"
			if c.release {
				want = "ROOTS_RELEASE_INTENT RECOVERY ROOT_MISMATCH"
			}
			if o1Types(first) != want {
				t.Fatalf("first recovery added %q, want %q", o1Types(first), want)
			}
			if c.release {
				if in := first[0].Strs("links"); len(in) != 1 || in[0] != links[0] {
					t.Fatalf("intent %v", in)
				}
				if got := o1Incomplete(j); len(got) != 1 || len(got[0]) != 1 || got[0][0] != links[0] {
					t.Fatalf("release-incomplete %v", got)
				}
			}
			if r := rootState(rep, links[0]); r.State != "created" || r.Observation != "ROOT_MISMATCH" {
				t.Fatalf("first recovery: root %+v", r)
			}
			o1Foreign(t, links, inodes)
			stable := len(j.Records())
			for i := 2; i <= 5; i++ {
				j, rep = e.recover(ctx, j)
				if added := o1Added(j, stable); len(added) != 0 {
					t.Fatalf("recovery %d added %s", i, o1Types(added))
				}
				o1Foreign(t, links, inodes)
				if strings.Contains(types(j), "ROOTS_RELEASED") {
					t.Fatalf("recovery %d: ROOTS_RELEASED with a foreign link kept: %s", i, types(j))
				}
				if a := e.admission(j); a.State != c.admission {
					t.Fatalf("recovery %d: admission %+v, want %s", i, a, c.admission)
				}
				if r := rootState(rep, links[0]); r.State != "created" || r.Observation != "ROOT_MISMATCH" {
					t.Fatalf("recovery %d: root %+v", i, r)
				}
			}
			if c.release && len(o1Incomplete(j)) != 1 {
				t.Fatalf("release-incomplete records: %v", o1Incomplete(j))
			}
		})
	}
}

// TestO1ChangedEvidenceRecorded: the deduplication is by the pending
// release and its kept-link set, not by "an incomplete outcome exists": a
// retry that keeps a different set is journaled, and once every link is
// Strata's own again the release completes.
func TestO1ChangedEvidenceRecorded(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j, links := o1Setup(ctx, t, e, hostbuild.StateFailed, false, pA, pB)
	j, _ = e.recover(ctx, j)
	if got := o1Incomplete(j); len(got) != 1 || strings.Join(got[0], " ") != strings.Join(links, " ") {
		t.Fatalf("first outcome %v, want %v", got, links)
	}
	intents := strings.Count(types(j), "ROOTS_RELEASE_INTENT")
	// Unchanged: nothing more.
	n := len(j.Records())
	j, _ = e.recover(ctx, j)
	if added := o1Added(j, n); len(added) != 0 {
		t.Fatalf("unchanged retry added %s", o1Types(added))
	}
	// The second link is Strata's own again: the retry removes it and keeps
	// only the first, a different outcome, which is recorded once.
	if err := os.Remove(links[1]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pB, links[1]); err != nil {
		t.Fatal(err)
	}
	n = len(j.Records())
	j, _ = e.recover(ctx, j)
	added := o1Added(j, n)
	// The new outcome (only the first link kept), then the existing
	// observation that the second link, still unreleased under the
	// pending intent, is absent.
	if o1Types(added) != "RECOVERY ROOT_MISSING" || strings.Join(added[0].Strs("preserved"), " ") != links[0] ||
		added[1].Str("link") != links[1] {
		t.Fatalf("changed retry added %s %v", o1Types(added), added)
	}
	if exists(links[1]) {
		t.Fatal("Strata's own link not released")
	}
	if strings.Count(types(j), "ROOTS_RELEASE_INTENT") != intents {
		t.Fatalf("a second intent: %s", types(j))
	}
	n = len(j.Records())
	j, _ = e.recover(ctx, j)
	if added := o1Added(j, n); len(added) != 0 {
		t.Fatalf("unchanged retry after the change added %s", o1Types(added))
	}
	// The first link becomes Strata's own too: the release completes.
	if err := os.Remove(links[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pA, links[0]); err != nil {
		t.Fatal(err)
	}
	n = len(j.Records())
	j, _ = e.recover(ctx, j)
	if got := o1Types(o1Added(j, n)); !strings.HasPrefix(got, "ROOTS_RELEASED") {
		t.Fatalf("completed retry added %q", got)
	}
	if exists(links[0]) || len(o1Incomplete(j)) != 2 {
		t.Fatalf("after completion: link %v, outcomes %v", exists(links[0]), o1Incomplete(j))
	}
	n = len(j.Records())
	j, _ = e.recover(ctx, j)
	if added := o1Added(j, n); len(added) != 0 {
		t.Fatalf("recovery after ROOTS_RELEASED added %s", o1Types(added))
	}
}

// TestO1StartupSingleRelease: within one startup, step 4 doesn't retry the
// pending release step 2 just retried and left incomplete.
func TestO1StartupSingleRelease(t *testing.T) {
	ctx := t.Context()
	for _, c := range []struct {
		name     string
		state    string
		resolved bool
	}{
		{"resolved UNCERTAIN", hostbuild.StateUncertain, true},
		{"FAILED", hostbuild.StateFailed, false},
		{"SUCCEEDED", hostbuild.StateSucceeded, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			calls := 0
			e.m.releaseHook = func() { calls++ }
			j, _ := o1Setup(ctx, t, e, c.state, c.resolved, pA)
			n := len(j.Records())
			j, _ = e.recover(ctx, j) // no pending release yet: step 4 only
			if calls != 1 || o1Types(o1Added(j, n)) != "ROOTS_RELEASE_INTENT RECOVERY ROOT_MISMATCH" {
				t.Fatalf("first startup: %d release calls, added %s", calls, o1Types(o1Added(j, n)))
			}
			for i := 2; i <= 4; i++ {
				calls, n = 0, len(j.Records())
				j, _ = e.recover(ctx, j) // step 2 retries; step 4 must not
				if calls != 1 {
					t.Fatalf("startup %d: %d release calls, want 1 (step 2 only)", i, calls)
				}
				if added := o1Added(j, n); len(added) != 0 {
					t.Fatalf("startup %d added %s", i, o1Types(added))
				}
			}
		})
	}
}

// TestO1TargetChangeNotReleaseEvidence pins the O1 evidence identity (owner
// decision, O1 follow-up): a RECOVERY release-incomplete outcome is
// identified by the pending intent and the set of kept link paths only. A
// kept foreign entry that changes its symlink target (A→B) or its type
// (symlink→regular file) at the same path is still kept for the same
// reason, so the retry appends nothing. The link's observed content is
// ROOT_MISMATCH's evidence, journaled once per link as before (N39);
// that record going stale is a separate follow-up, not changed here. Each
// recovery uses a new Manager over the reopened journal (restart: the
// dedup is derived from journal records only).
func TestO1TargetChangeNotReleaseEvidence(t *testing.T) {
	ctx := t.Context()
	const pForeignB = "/nix/store/3123456789abcdfghijklmnpqrsvwxyz-foreign-b"
	for _, c := range []struct {
		name      string
		state     string
		resolved  bool
		admission string
	}{
		{"resolved UNCERTAIN", hostbuild.StateUncertain, true, hostbuild.AdmissionBlocked},
		{"FAILED", hostbuild.StateFailed, false, hostbuild.AdmissionOpen},
		{"SUCCEEDED", hostbuild.StateSucceeded, false, hostbuild.AdmissionOpen},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			j, links := o1Setup(ctx, t, e, c.state, c.resolved, pA)
			x := links[0]
			restart := func() *buildjournal.Journal {
				m := e.m
				e.m = &Manager{StateDir: m.StateDir, AutoDir: m.AutoDir, UID: m.UID, AutoUID: m.AutoUID, Nix: m.Nix}
				j, _ = e.recover(ctx, j)
				return j
			}
			// check: the entry at x is untouched (same inode, same content),
			// no ROOTS_RELEASED, admission as before, one release-incomplete
			// naming x, one ROOT_MISMATCH.
			check := func(step string, ino uint64, target, content string) {
				t.Helper()
				if got := inode(t, x); got != ino {
					t.Fatalf("%s: entry at %s replaced (inode %d, want %d)", step, x, got, ino)
				}
				if target != "" {
					if got, err := os.Readlink(x); err != nil || got != target {
						t.Fatalf("%s: link changed: %q %v", step, got, err)
					}
				} else if got, err := os.ReadFile(x); err != nil || string(got) != content {
					t.Fatalf("%s: file changed: %q %v", step, got, err)
				}
				if strings.Contains(types(j), "ROOTS_RELEASED") {
					t.Fatalf("%s: ROOTS_RELEASED with a kept entry: %s", step, types(j))
				}
				if a := e.admission(j); a.State != c.admission {
					t.Fatalf("%s: admission %+v, want %s", step, a, c.admission)
				}
				if got := o1Incomplete(j); len(got) != 1 || len(got[0]) != 1 || got[0][0] != x {
					t.Fatalf("%s: release-incomplete records %v", step, got)
				}
				if n := strings.Count(types(j), "ROOT_MISMATCH"); n != 1 {
					t.Fatalf("%s: %d ROOT_MISMATCH records: %s", step, n, types(j))
				}
			}
			unchanged := func(step string, ino uint64, target, content string) {
				t.Helper()
				n := len(j.Records())
				j = restart()
				if added := o1Added(j, n); len(added) != 0 {
					t.Fatalf("%s: added %s", step, o1Types(added))
				}
				check(step, ino, target, content)
			}

			n := len(j.Records())
			j = restart()
			if got := o1Types(o1Added(j, n)); got != "ROOTS_RELEASE_INTENT RECOVERY ROOT_MISMATCH" {
				t.Fatalf("first recovery added %q", got)
			}
			ino := inode(t, x)
			check("X->A first", ino, pForeign, "")
			unchanged("X->A unchanged", ino, pForeign, "")

			// Same path, changed target: still foreign, same kept set.
			if err := os.Remove(x); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(pForeignB, x); err != nil {
				t.Fatal(err)
			}
			ino = inode(t, x)
			unchanged("X->B", ino, pForeignB, "")
			unchanged("X->B unchanged", ino, pForeignB, "")

			// Same path, changed type: a regular file is kept, never removed.
			if err := os.Remove(x); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(x, []byte("foreign file"), 0o600); err != nil {
				t.Fatal(err)
			}
			ino = inode(t, x)
			unchanged("X regular file", ino, "", "foreign file")
			unchanged("X regular file unchanged", ino, "", "foreign file")

			// Control: the kept set changing (X becomes Strata's own link
			// again) is still acted on: the release completes once.
			if err := os.Remove(x); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(pA, x); err != nil {
				t.Fatal(err)
			}
			n = len(j.Records())
			j = restart()
			if got := o1Types(o1Added(j, n)); got != "ROOTS_RELEASED" {
				t.Fatalf("own link restored: added %q, want ROOTS_RELEASED", got)
			}
			if exists(x) {
				t.Fatal("own link not removed")
			}
			n = len(j.Records())
			j = restart()
			if added := o1Added(j, n); len(added) != 0 {
				t.Fatalf("after ROOTS_RELEASED: added %s", o1Types(added))
			}
		})
	}
}
