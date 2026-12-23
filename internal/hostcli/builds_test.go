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
	// raw, if set, is GET builds/{id}'s body (an older or broken
	// controller); fail, if set, its HTTP status instead.
	raw  string
	fail int
	// journal, if set, is the journal state the record reports (R-S
	// slice 3: refused, metadata-degraded).
	journal string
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
		b.gets++
		if b.fail != 0 {
			reply(w, b.fail, controller.BuildErrorResponse{Error: "internal: test", Code: "internal"})
			return
		}
		if b.raw != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(b.raw))
			return
		}
		// "STATE", "STATE:rootRelease" or "STATE:rootRelease:condition"; a
		// terminal state without a release has the one a finished build
		// reports (complete; UNCERTAIN withheld).
		st, rel, _ := strings.Cut(b.states[min(b.gets-1, len(b.states)-1)], ":")
		rel, cond, _ := strings.Cut(rel, ":")
		if rel == "" {
			switch st {
			case hostbuild.StateSucceeded, hostbuild.StateFailed:
				rel = buildctl.RootReleaseComplete
			case hostbuild.StateUncertain:
				rel = buildctl.RootReleaseWithheld
			}
		}
		settled := rel != "" && rel != buildctl.RootReleasePending // as the controller derives it
		completion := ""
		if rel == "completion" { // an outcome STATE without TERMINAL (R-S N-1)
			rel, settled, completion = "", false, buildctl.CompletionPending
		}
		rec := buildctl.Record{Summary: buildctl.Summary{ID: bid, State: st, RootRelease: rel, Settled: settled, Completion: completion, OutPath: "/nix/store/" + strings.Repeat("a", 32) + "-x"}}
		if cond != "" {
			rec.RootReleaseDiagnostic = &buildctl.ReleaseDiagnostic{Condition: cond, Error: "journaling ROOTS_RELEASE_INTENT: no space left on device", Guidance: "guidance for " + cond}
		}
		if st == hostbuild.StateUncertain {
			rec.Note = buildctl.UncertainNote
		}
		if b.journal != "" {
			rec.Journal = &buildctl.JournalStatus{State: b.journal, Reason: "INDETERMINATE append of TERMINAL (seq 9) at head: test"}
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
	// Increment 19: --wait returns only when the operation is settled:
	// SUCCEEDED with its root release pending is the outcome, not the end.
	t.Run("--wait SUCCEEDED waits for the root release", func(t *testing.T) {
		pending := hostbuild.StateSucceeded + ":" + buildctl.RootReleasePending
		b := &buildAPI{states: []string{hostbuild.StateBuilding, pending, pending, hostbuild.StateSucceeded}}
		code, out, _ := host(t, b.serve(t), "build", "--wait")
		b.mu.Lock()
		gets := b.gets
		b.mu.Unlock()
		if code != cli.ExitOK || gets != 4 || !strings.Contains(out, "Root release: complete") || strings.Contains(out, "pending") ||
			!strings.Contains(out, "Result: SUCCEEDED; root release complete.") {
			t.Fatalf("%d gets=%d %s", code, gets, out)
		}
	})
	t.Run("--wait SUCCEEDED, release incomplete: said, exit by the outcome", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded + ":" + buildctl.RootReleaseIncomplete}}
		code, out, _ := host(t, b.serve(t), "build", "--wait")
		if code != cli.ExitOK || !strings.Contains(out, "Root release: incomplete") ||
			!strings.Contains(out, "Result: SUCCEEDED, but its root release is INCOMPLETE") || strings.Contains(out, "root release complete") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("--wait stopped while the release is pending: says so", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded + ":" + buildctl.RootReleasePending}}
		socket := b.serve(t)
		go func() {
			for {
				b.mu.Lock()
				if b.gets > 0 {
					b.states = nil // the next GET fails
					b.mu.Unlock()
					return
				}
				b.mu.Unlock()
				time.Sleep(time.Millisecond)
			}
		}()
		code, _, errOut := host(t, socket, "build", "--wait")
		if code != ExitStopped || !strings.Contains(errOut, "SUCCEEDED, its root release was still pending") {
			t.Fatalf("%d %s", code, errOut)
		}
	})
	t.Run("--wait UNCERTAIN: withheld, said", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateUncertain}}
		code, out, _ := host(t, b.serve(t), "build", "--wait")
		if code != ExitUncertain || !strings.Contains(out, "Result: UNCERTAIN; every root is withheld until the build is resolved") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("--wait --json: outcome, release and settlement are fields", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded + ":" + buildctl.RootReleaseIncomplete}}
		code, out, _ := host(t, b.serve(t), "build", "--wait", "--json")
		var got map[string]any
		// Standard output is only the record (no "accepted" line): what
		// automation pipes to a JSON parser.
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		if code != cli.ExitOK || got["state"] != "SUCCEEDED" || got["rootRelease"] != "incomplete" || got["settled"] != true {
			t.Fatalf("%d %v", code, got)
		}
		if _, ok := got["rootReports"]; !ok {
			t.Fatalf("no rootReports: %v", got)
		}
	})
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

// 5b-8a final hardening: --wait needs the settlement contract and never
// waits on a release that can't progress; it stops, changing nothing.
func TestWaitContract(t *testing.T) {
	const old = `{"id":"` + bid + `","state":"SUCCEEDED","outcome":"built","resolved":false,"outPath":"/nix/store/x","roots":"1 released"}`
	gets := func(b *buildAPI) int { b.mu.Lock(); defer b.mu.Unlock(); return b.gets }
	t.Run("older controller (no settled): prompt compatibility error, no guess", func(t *testing.T) {
		b := &buildAPI{raw: old}
		code, out, errOut := host(t, b.serve(t), "build", "--wait")
		if code != ExitStopped || gets(b) != 1 || !strings.Contains(errOut, "predates the settlement contract") ||
			strings.Contains(out, "Result:") || strings.Contains(out, "SUCCEEDED") {
			t.Fatalf("%d gets=%d %q %q", code, gets(b), out, errOut)
		}
	})
	t.Run("older controller: show and history still work", func(t *testing.T) {
		b := &buildAPI{raw: old}
		code, out, _ := host(t, b.serve(t), "show", bid)
		if code != cli.ExitOK || !strings.Contains(out, "SUCCEEDED") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("malformed settled: prompt error", func(t *testing.T) {
		b := &buildAPI{raw: `{"id":"` + bid + `","state":"SUCCEEDED","settled":"yes"}`}
		code, _, errOut := host(t, b.serve(t), "build", "--wait")
		if code != ExitStopped || gets(b) != 1 || !strings.Contains(errOut, `"settled" is not a boolean`) {
			t.Fatalf("%d %q", code, errOut)
		}
	})
	t.Run("settled false, then true", func(t *testing.T) {
		pending := hostbuild.StateSucceeded + ":" + buildctl.RootReleasePending
		b := &buildAPI{states: []string{pending, hostbuild.StateSucceeded}}
		if code, _, _ := host(t, b.serve(t), "build", "--wait"); code != cli.ExitOK || gets(b) != 2 {
			t.Fatalf("%d gets=%d", code, gets(b))
		}
	})
	t.Run("server error while polling: stops, says why", func(t *testing.T) {
		b := &buildAPI{fail: 500}
		code, _, errOut := host(t, b.serve(t), "build", "--wait")
		if code != ExitStopped || gets(b) != 1 || !strings.Contains(errOut, "internal: test") || !strings.Contains(errOut, "outcome is unknown") {
			t.Fatalf("%d %q", code, errOut)
		}
	})
	t.Run("timeout: stops waiting, not a result; show still answers", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateBuilding}}
		socket := b.serve(t)
		code, out, errOut := host(t, socket, "build", "--wait", "--timeout", "300ms")
		if code != ExitStopped || !strings.Contains(errOut, "timed out after 300ms: not a build result") ||
			strings.Contains(out, "FAILED") || strings.Contains(out, "Result:") {
			t.Fatalf("%d %q %q", code, out, errOut)
		}
		if code, out, _ := host(t, socket, "show", bid); code != cli.ExitOK || !strings.Contains(out, hostbuild.StateBuilding) {
			t.Fatalf("show: %d %s", code, out)
		}
	})
	t.Run("--timeout needs --wait", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateBuilding}}
		if code, _, _ := host(t, b.serve(t), "build", "--timeout", "1s"); code != cli.ExitUsage {
			t.Fatalf("%d", code)
		}
	})
	for _, cond := range []string{buildctl.ReleaseFailed, buildctl.ReleaseUncertain, buildctl.ReleaseAwaitingRecovery} {
		t.Run("release "+cond+": stops with its guidance", func(t *testing.T) {
			b := &buildAPI{states: []string{hostbuild.StateSucceeded + ":" + buildctl.RootReleasePending + ":" + cond}}
			code, out, errOut := host(t, b.serve(t), "build", "--wait")
			if code != ExitStopped || gets(b) != 1 || !strings.Contains(errOut, "can't progress in this controller run: "+cond) ||
				!strings.Contains(errOut, "its root release was still pending; not settled") ||
				!strings.Contains(out, "Release:      "+cond) || !strings.Contains(out, "guidance for "+cond) ||
				!strings.Contains(out, "no space left on device") || strings.Contains(out, "Result:") {
				t.Fatalf("%d %q %q", code, out, errOut)
			}
		})
	}
	t.Run("release running: keeps waiting", func(t *testing.T) {
		running := hostbuild.StateSucceeded + ":" + buildctl.RootReleasePending + ":" + buildctl.ReleaseRunning
		b := &buildAPI{states: []string{running, running, hostbuild.StateSucceeded}}
		if code, out, _ := host(t, b.serve(t), "build", "--wait"); code != cli.ExitOK || gets(b) != 3 || !strings.Contains(out, "root release complete") {
			t.Fatalf("%d gets=%d %s", code, gets(b), out)
		}
	})
}

// TestCompletionPending (R-S N-1): an outcome state whose TERMINAL record
// is not journaled is never shown or waited out as a final outcome.
func TestCompletionPending(t *testing.T) {
	pending := hostbuild.StateSucceeded + ":completion"
	t.Run("--wait waits through a pending completion", func(t *testing.T) {
		b := &buildAPI{states: []string{pending, pending, hostbuild.StateSucceeded}}
		code, out, _ := host(t, b.serve(t), "build", "--wait")
		b.mu.Lock()
		gets := b.gets
		b.mu.Unlock()
		if code != cli.ExitOK || gets != 3 || strings.Contains(out, "completion pending") ||
			!strings.Contains(out, "Result: SUCCEEDED; root release complete.") {
			t.Fatalf("%d gets=%d %s", code, gets, out)
		}
	})
	t.Run("--wait stopped while completion is pending: not final", func(t *testing.T) {
		b := &buildAPI{states: []string{pending}}
		code, out, errOut := host(t, b.serve(t), "build", "--wait", "--timeout", "300ms")
		if code != ExitStopped || strings.Contains(out, "Result:") || !strings.Contains(errOut, "the outcome is not final; not settled") {
			t.Fatalf("%d %s %s", code, out, errOut)
		}
	})
	t.Run("show marks it", func(t *testing.T) {
		b := &buildAPI{states: []string{pending}}
		code, out, _ := host(t, b.serve(t), "show", bid)
		if code != cli.ExitOK || !strings.Contains(out, "State:        SUCCEEDED*: completion pending (no TERMINAL record yet") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("show of a final SUCCEEDED is unchanged", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded}}
		code, out, _ := host(t, b.serve(t), "show", bid)
		if code != cli.ExitOK || !strings.Contains(out, "State:        SUCCEEDED\n") || strings.Contains(out, "*") {
			t.Fatalf("%d %s", code, out)
		}
	})
}
