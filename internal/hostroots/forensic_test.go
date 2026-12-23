package hostroots

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
)

// R-S slice 5b: the forensic copies a failed-append cleanup leaves (or
// leaves incomplete, when it is killed) are inert for roots and admission.
// The same build state, in two identical environments, one of them with
// forensic copies in the build directory (empty, partial, a complete
// record line, a complete copy of the journal itself): status, admission
// and recovery decide the same, no root is registered or released because
// of them, and the copies are never changed, removed or added to.
func TestForensicCopiesInert(t *testing.T) {
	ctx := t.Context()
	setups := map[string]func(e *env) (*buildjournal.Journal, string){
		"planning with a committed root": func(e *env) (*buildjournal.Journal, string) {
			j := e.build()
			if err := e.m.RegisterInput(ctx, j, pA); err != nil {
				t.Fatal(err)
			}
			return j, e.m.InputLink(filepath.Base(j.Dir()), pA)
		},
		"uncertain with a root": func(e *env) (*buildjournal.Journal, string) {
			return uncertainWithRoot(ctx, t, e)
		},
		"resolved, roots to release": func(e *env) (*buildjournal.Journal, string) {
			j, link := uncertainWithRoot(ctx, t, e)
			e.append(j, "RESOLUTION", map[string]any{"uid": int64(0), "conclusion": "c", "evidence": "e"})
			return j, link
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			type result struct {
				status, admission, recovered, admissionAfter, root string
				linkBefore, linkAfter                              bool
			}
			run := func(plant bool) (result, map[string][]byte, map[string][]byte) {
				e := newEnv(t)
				j, link := setup(e)
				planted := map[string][]byte{}
				if plant {
					jb, err := os.ReadFile(filepath.Join(j.Dir(), buildjournal.JournalFile))
					if err != nil {
						t.Fatal(err)
					}
					n := len(j.Records()) + 1
					rel := fmt.Sprintf(`{"seq":%d,"type":"ROOTS_RELEASED","payload":{"links":[%q]}} sha256:00`+"\n", n, link)
					for i, b := range [][]byte{nil, []byte(rel[:len(rel)/2]), []byte(rel), jb} {
						p := filepath.Join(j.Dir(), fmt.Sprintf("journal.append-%d-%d.quarantine", n, 1_800_000_000_000_000_000+i))
						if err := os.WriteFile(p, b, 0o600); err != nil { //nolint:gosec // the test's own temporary directory
							t.Fatal(err)
						}
						planted[filepath.Base(p)] = b
					}
				}
				var r result
				r.linkBefore = exists(link)
				j = e.reopen(j)
				st, err := e.m.BuildStatus(j)
				if err != nil {
					t.Fatal(err)
				}
				r.status = fmt.Sprintf("%+v", st.JournalRefused)
				a := e.admission(j)
				r.admission = fmt.Sprintf("%s/%s", a.State, a.Reason)
				j, rep := e.recover(ctx, j)
				r.recovered = types(j)
				rs := rootState(rep, link)
				r.root = fmt.Sprintf("%s/%s/%v", rs.State, rs.Reason, rs.Recovered)
				a = e.admission(j)
				r.admissionAfter = fmt.Sprintf("%s/%s", a.State, a.Reason)
				r.linkAfter = exists(link)
				// A second recovery: nothing more.
				j2, _ := e.recover(ctx, j)
				if types(j2) != r.recovered {
					t.Fatalf("a second recovery wrote: %s → %s", r.recovered, types(j2))
				}
				ents, err := os.ReadDir(j.Dir())
				if err != nil {
					t.Fatal(err)
				}
				got := map[string][]byte{}
				for _, de := range ents {
					if q, _ := filepath.Match("journal.append-*.quarantine", de.Name()); q {
						b, err := os.ReadFile(filepath.Join(j.Dir(), de.Name()))
						if err != nil {
							t.Fatal(err)
						}
						got[de.Name()] = b
					}
				}
				return r, planted, got
			}
			want, _, none := run(false)
			if len(none) != 0 {
				t.Fatalf("forensic copies without a failed append: %v", none)
			}
			got, planted, copies := run(true)
			if got != want {
				t.Fatalf("forensic copies changed a decision:\n with    %+v\n without %+v", got, want)
			}
			if fmt.Sprint(copies) != fmt.Sprint(planted) {
				t.Fatalf("forensic copies changed, removed or added:\n%q\n%q", copies, planted)
			}
			t.Logf("%+v", got)
		})
	}
}
