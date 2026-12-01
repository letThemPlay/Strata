package hostcli

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/cli"
	"github.com/letthemplay/Strata/internal/controller"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
)

const bid = "hb-20261201T120000Z-abcdef"

// buildAPI is a fake controller serving the host-build routes.
type buildAPI struct {
	mu        sync.Mutex
	createErr *controller.BuildErrorResponse
	states    []string // successive states returned by GET builds/{id}
	gets      int
	resolve   *controller.BuildErrorResponse
	posts     []string
}

func (b *buildAPI) serve(t *testing.T) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "c.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/nodes", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, []controller.NodeInfo{{ID: "hv-01"}})
	})
	mux.HandleFunc("POST /api/v1/nodes/hv-01/builds", func(w http.ResponseWriter, _ *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.posts = append(b.posts, "create")
		if b.createErr != nil {
			reply(w, 409, b.createErr)
			return
		}
		reply(w, 202, buildctl.Summary{ID: bid, State: hostbuild.StatePending})
	})
	mux.HandleFunc("GET /api/v1/nodes/hv-01/builds/{id}", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if r.PathValue("id") != bid {
			reply(w, 404, controller.BuildErrorResponse{Error: "no such build", Code: "not_found"})
			return
		}
		st := b.states[min(b.gets, len(b.states)-1)]
		b.gets++
		rec := buildctl.Record{Summary: buildctl.Summary{ID: bid, State: st, OutPath: "/nix/store/" + strings.Repeat("a", 32) + "-x"}}
		if st == hostbuild.StateUncertain {
			rec.Note = buildctl.UncertainNote
		}
		reply(w, 200, rec)
	})
	mux.HandleFunc("POST /api/v1/nodes/hv-01/builds/{id}/resolve", func(w http.ResponseWriter, _ *http.Request) {
		if b.resolve != nil {
			reply(w, 409, b.resolve)
			return
		}
		reply(w, 200, hostexec.Resolution{Resolved: true, Conclusion: "terminated", RootsReleased: true})
	})
	mux.HandleFunc("POST /api/v1/nodes/hv-01/builds/{id}/recover-root", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 409, controller.BuildErrorResponse{Error: "not-eligible: 7: root registration unresolved: /x -> /nix/store/y", Code: "not-eligible"})
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return socket
}

func TestBuildCommands(t *testing.T) {
	t.Run("accepted without --wait: exit 0 means only accepted", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StatePending}}
		code, out, _ := host(t, b.serve(t), "build")
		if code != cli.ExitOK || !strings.Contains(out, "accepted (PENDING). This is not a build result") {
			t.Fatalf("%d %s", code, out)
		}
	})
	for _, tc := range []struct {
		state string
		code  int
	}{
		{hostbuild.StateSucceeded, cli.ExitOK},
		{hostbuild.StateFailed, ExitFailed},
		{hostbuild.StateUncertain, ExitUncertain},
	} {
		t.Run("--wait "+tc.state, func(t *testing.T) {
			b := &buildAPI{states: []string{hostbuild.StateValidating, hostbuild.StateBuilding, tc.state}}
			code, out, _ := host(t, b.serve(t), "build", "--wait")
			if code != tc.code || !strings.Contains(out, tc.state) {
				t.Fatalf("%d %s", code, out)
			}
			if tc.state == hostbuild.StateUncertain && !strings.Contains(out, "nothing was retried or removed") {
				t.Error(out)
			}
		})
	}
	t.Run("--wait, the connection is lost: exit 2, outcome unknown", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateBuilding}}
		socket := b.serve(t)
		b.mu.Lock()
		b.states = nil // GET panics in the handler: the connection fails
		b.mu.Unlock()
		code, _, errOut := host(t, socket, "build", "--wait")
		if code != ExitStopped || !strings.Contains(errOut, "its outcome is unknown to this command") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("409 refused-orphan-build names the blocking build", func(t *testing.T) {
		b := &buildAPI{createErr: &controller.BuildErrorResponse{Error: "refused-orphan-build: build " + bid + ": unresolved-uncertain", Code: "refused-orphan-build", BuildID: bid}}
		code, _, errOut := host(t, b.serve(t), "build", "--wait")
		if code != cli.ExitError || !strings.Contains(errOut, bid) || !strings.Contains(errOut, "refused-orphan-build") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("resolve: refused lists the conditions; exit 1", func(t *testing.T) {
		b := &buildAPI{resolve: &controller.BuildErrorResponse{Error: "not-established", Code: "not-established", Conditions: []string{"T2: worker busy"}}}
		code, _, errOut := host(t, b.serve(t), "resolve", bid)
		if code != cli.ExitError || !strings.Contains(errOut, "not established: T2: worker busy") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("resolve: resolved; stays UNCERTAIN", func(t *testing.T) {
		b := &buildAPI{}
		code, out, _ := host(t, b.serve(t), "resolve", bid)
		if code != cli.ExitOK || !strings.Contains(out, "stays UNCERTAIN") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("resolve a deployment ID: M4", func(t *testing.T) {
		b := &buildAPI{}
		code, _, errOut := host(t, b.serve(t), "resolve", "20261201T120000Z-abcdef")
		if code != cli.ExitError || !strings.Contains(errOut, "(M4)") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("recover-root: not eligible names the condition", func(t *testing.T) {
		b := &buildAPI{}
		code, _, errOut := host(t, b.serve(t), "recover-root", bid)
		if code != cli.ExitError || !strings.Contains(errOut, "root registration unresolved") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("show: unknown build is not 'not enabled'", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded}}
		code, _, errOut := host(t, b.serve(t), "show", "hb-20261201T120000Z-000000")
		if code != cli.ExitError || strings.Contains(errOut, "aren't enabled") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("usage", func(t *testing.T) {
		b := &buildAPI{}
		s := b.serve(t)
		for _, args := range [][]string{{"show"}, {"show", "x"}, {"history", "--limit", "0"}, {"history", "--wait"}} {
			if code, _, _ := host(t, s, args...); code != cli.ExitUsage {
				t.Errorf("%v: %d", args, code)
			}
		}
	})
}
