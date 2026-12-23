package buildctl

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// S8-R12 (unit): a recover-root interrupted after its durable intent
// (before the registration) or after the registration and verification
// (before ROOT_RECOVERED) is settled by the controller's startup recovery
// (buildctl.Manager.Recover, hostroots step 4b) exactly once, by V alone:
// not verified → ROOT_RECOVERY_REFUSED, nothing created; verified →
// ROOT_RECOVERED {settledAtStartup}. Every link present is a created,
// unreleased root of its build's journal. The interruption is the
// operation's goroutine ending (runtime.Goexit) at the boundary; the real
// process kills are the VM's (V-12a, V-12b).

// accountedCreated is the strict form of accounted: every link under the
// controller's GC-root directory, and every live automatic entry's link,
// is a root its build's journal reports created (not released, not failed,
// not unresolved).
func accountedCreated(t *testing.T, e *env) {
	t.Helper()
	created := map[string]bool{}
	e.m.mu.Lock()
	js := e.m.allLocked()
	e.m.mu.Unlock()
	for _, j := range js {
		rep, err := e.roots.Status(j)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rep.Roots {
			if r.State == "created" {
				created[r.Link] = true
			}
		}
	}
	var bad []string
	_ = filepath.WalkDir(filepath.Join(e.state, "gcroots"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink != 0 && !created[p] {
			bad = append(bad, "link "+p)
		}
		return nil
	})
	ents, _ := os.ReadDir(e.nix.auto)
	for _, en := range ents {
		target, err := os.Readlink(filepath.Join(e.nix.auto, en.Name()))
		if err != nil {
			continue
		}
		if _, err := os.Lstat(target); err == nil && !created[target] {
			bad = append(bad, "GC root "+target)
		}
	}
	if len(bad) > 0 {
		t.Fatalf("links not accounted for as created, unreleased roots: %v", bad)
	}
}

func autoEntry(e *env, link string) bool {
	got, err := os.Readlink(filepath.Join(e.nix.auto, hostroots.AutoEntryName(link)))
	return err == nil && got == link
}

func r12Restart(t *testing.T, e *env, id string) *buildjournal.Journal {
	t.Helper()
	restart(t, e)
	j, err := e.m.journal(id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func r12Count(j *buildjournal.Journal, from int, typ string) int {
	n := 0
	for _, r := range j.Records()[from:] {
		if r.Type == typ {
			n++
		}
	}
	return n
}

func TestR12StartupSettlesRecoverRootOnce(t *testing.T) {
	for _, tc := range []struct {
		name     string
		verified bool // the boundary: after the registration and verification
	}{
		{"A after the intent, before the registration", false},
		{"B after the verification, before ROOT_RECOVERED", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, x, link := recoverEnv(t)
			jx, _ := e.m.journal(x)
			n := len(jx.Records())
			path := ""
			for _, rr := range show(t, e.m, x).RootReports {
				if rr.Link == link {
					path = rr.Path
				}
			}
			if path == "" || onDisk(link) || autoEntry(e, link) {
				t.Fatalf("setup: path %q, link %v, auto %v", path, onDisk(link), autoEntry(e, link))
			}

			// The interruption: the operation's goroutine ends at the
			// boundary (its deferred unlock, Done and materialize run).
			var once sync.Once
			if tc.verified {
				var registered atomic.Bool
				setNixHook(e, "register", func() { registered.Store(true) })
				setNixHook(e, "attest", func() {
					if registered.Load() { // the attestation re-check after V
						once.Do(runtime.Goexit)
					}
				})
			} else {
				setNixHook(e, "register", func() { once.Do(runtime.Goexit) })
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = e.m.RecoverRoot(context.Background(), x, 1000)
			}()
			<-done
			setNixHook(e, "register", nil)
			setNixHook(e, "attest", nil)

			// At the boundary: the intent only.
			if ts := since(types(jx), n); !slices.Equal(ts, []string{"RECOVERY"}) || recoverIntents(jx, n) != 1 {
				t.Fatalf("at the boundary: %v", ts)
			}
			intent := jx.Records()[n]
			if intent.Str("link") != link || intent.Str("path") != path {
				t.Fatalf("intent %+v", intent.Payload)
			}
			if tc.verified {
				if got, err := os.Readlink(link); err != nil || got != path || !autoEntry(e, link) {
					t.Fatalf("at the boundary: link %q (%v), auto %v", got, err, autoEntry(e, link))
				}
			} else if onDisk(link) || autoEntry(e, link) {
				t.Fatalf("at the boundary: link %v, auto %v", onDisk(link), autoEntry(e, link))
			}
			opFree(t, e.m)
			if r := show(t, e.m, x); r.State != hostbuild.StateSucceeded {
				t.Fatalf("%+v", r.Summary)
			}
			accounted(t, e)
			accountedCreated(t, e)
			shutdownNow(t, e.m)

			// The restart: settled once, by V.
			jx = r12Restart(t, e, x)
			added := jx.Records()[n+1:]
			var settle []buildjournal.Record
			for _, r := range added {
				if r.Type == "ROOT_RECOVERED" || r.Type == "ROOT_RECOVERY_REFUSED" {
					settle = append(settle, r)
				}
			}
			if len(settle) != 1 || added[0].Seq != settle[0].Seq || recoverIntents(jx, n) != 1 {
				t.Fatalf("after the restart: %v", since(types(jx), n))
			}
			s := settle[0]
			if tc.verified {
				if s.Type != "ROOT_RECOVERED" || !s.Bool("settledAtStartup") || s.Str("link") != link || s.Str("path") != path {
					t.Fatalf("settlement %s %+v", s.Type, s.Payload)
				}
				if uid, _ := s.Payload["uid"].(int64); uid != 1000 {
					t.Fatalf("uid %v", s.Payload["uid"])
				}
				if got, _ := os.Readlink(link); got != path || !autoEntry(e, link) {
					t.Fatalf("after the restart: link %q, auto %v", got, autoEntry(e, link))
				}
				if err := e.roots.Verify(context.Background(), link, path); err != nil {
					t.Fatalf("V: %v", err)
				}
				for _, rr := range show(t, e.m, x).RootReports {
					if rr.Link == link && (rr.State != "created" || rr.Observation != "") {
						t.Fatalf("root report %+v", rr)
					}
				}
			} else {
				if s.Type != "ROOT_RECOVERY_REFUSED" || !strings.HasPrefix(s.Str("condition"), "interrupted") {
					t.Fatalf("settlement %s %+v", s.Type, s.Payload)
				}
				if r12Count(jx, n, "ROOT_RECOVERED") != 0 || onDisk(link) || autoEntry(e, link) {
					t.Fatalf("after the restart: %v link %v auto %v", since(types(jx), n), onDisk(link), autoEntry(e, link))
				}
			}
			if r := show(t, e.m, x); r.State != hostbuild.StateSucceeded {
				t.Fatalf("%+v", r.Summary)
			}
			t.Logf("admission (recorded, not an R12 condition): %s", admission(t, e.m))
			accounted(t, e)
			accountedCreated(t, e)

			// A second restart settles nothing again.
			b, err := os.ReadFile(filepath.Join(jx.Dir(), buildjournal.JournalFile))
			if err != nil {
				t.Fatal(err)
			}
			jx = r12Restart(t, e, x)
			if b2, _ := os.ReadFile(filepath.Join(jx.Dir(), buildjournal.JournalFile)); !bytes.Equal(b, b2) {
				t.Fatalf("the second restart changed the journal: %v", since(types(jx), n))
			}
			if onDisk(link) != tc.verified {
				t.Fatalf("after the second restart: link %v", onDisk(link))
			}
			accountedCreated(t, e)

			// The operator's retry: recreated (A) or nothing to do (B).
			m0 := len(jx.Records())
			res, err := e.m.RecoverRoot(context.Background(), x, 1000)
			switch {
			case err != nil:
				t.Fatalf("retry: %v", err)
			case tc.verified && (res.Changed || len(jx.Records()) != m0):
				t.Fatalf("retry after a recovered root: %+v %v", res, since(types(jx), m0))
			case !tc.verified && (!res.Changed || !slices.Equal(since(types(jx), m0), []string{"RECOVERY", "ROOT_RECOVERED"})):
				t.Fatalf("retry: %+v %v", res, since(types(jx), m0))
			}
			if err := e.roots.Verify(context.Background(), link, path); err != nil {
				t.Fatalf("after the retry, V: %v", err)
			}
			accounted(t, e)
			accountedCreated(t, e)
		})
	}
}
