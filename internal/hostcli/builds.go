package hostcli

// `strata host build | history | show | resolve | recover-root` (design
// addendum §13.3). A controller without host builds configured
// (strata.gitops.hostBuild.enable) doesn't serve these routes (404): the
// CLI then says host builds aren't enabled.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/cli"
	"github.com/letthemplay/Strata/internal/controller"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostexec"
)

// Exit statuses of `strata host build --wait` (§13.3, D3).
const (
	ExitFailed    = 1
	ExitStopped   = 2
	ExitUncertain = 3
)

// NotEnabled is printed when the controller doesn't serve host builds.
const NotEnabled = "host builds aren't enabled on this controller: the host-build API is off unless the host's NixOS configuration sets strata.gitops.hostBuild.enable (if it is set, the controller's startup recovery of host builds failed: see journalctl -u strata-controller). Nothing was started"

var (
	buildIDPattern      = regexp.MustCompile(`^hb-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)
	deploymentIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)
)

// apiError is a non-2xx reply.
type apiError struct {
	Status int
	Body   controller.BuildErrorResponse
}

func (e *apiError) Error() string {
	if e.Body.Error != "" {
		return e.Body.Error
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// call sends a request with an optional JSON body; a non-2xx reply is an
// *apiError.
func (c *client) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://strata-controller"+path, rd)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, syscall.EACCES):
			return fmt.Errorf("cannot connect to %s: permission denied (members of the strata-operators group may use it)", c.socket)
		case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ECONNREFUSED):
			return fmt.Errorf("cannot connect to %s: the Strata controller is not running on this host (strata.gitops.enable)", c.socket)
		}
		return fmt.Errorf("cannot connect to %s: %w", c.socket, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read reply: %w", err)
	}
	if resp.StatusCode >= 400 {
		e := &apiError{Status: resp.StatusCode}
		_ = json.Unmarshal(data, &e.Body)
		return e
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("malformed reply: %w", err)
	}
	return nil
}

// buildArgs parses flags anywhere among the arguments.
type buildArgs struct {
	json, wait bool
	limit      int
	timeout    time.Duration
	socket     string
	node       string
	pos        []string
}

func parseBuildArgs(args []string) (buildArgs, error) {
	a := buildArgs{limit: 20, socket: envOr("STRATA_CONTROLLER_SOCKET", DefaultSocket)}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		val := func() (string, error) {
			if k, v, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(k, "-") {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", arg)
			}
			i++
			return args[i], nil
		}
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") {
			a.pos = append(a.pos, arg)
			continue
		}
		var err error
		switch name {
		case "json":
			a.json = true
		case "wait":
			a.wait = true
		case "timeout":
			var v string
			if v, err = val(); err == nil {
				a.timeout, err = time.ParseDuration(v)
				if err == nil && a.timeout <= 0 {
					err = fmt.Errorf("--timeout must be positive")
				}
			}
		case "limit":
			var v string
			if v, err = val(); err == nil {
				a.limit, err = strconv.Atoi(v)
			}
		case "socket":
			a.socket, err = val()
		case "node":
			a.node, err = val()
		default:
			err = fmt.Errorf("unknown option %s", arg)
		}
		if err != nil {
			return a, err
		}
	}
	return a, nil
}

func isBuildCommand(cmd string) bool {
	switch cmd {
	case "build", "history", "show", "resolve", "recover-root":
		return true
	}
	return false
}

func runBuild(ctx context.Context, cmd string, args []string, stdout, stderr io.Writer) int {
	a, err := parseBuildArgs(args)
	want := map[string]int{"build": 0, "history": 0, "show": 1, "resolve": 1, "recover-root": 1}[cmd]
	if err == nil && len(a.pos) != want {
		err = fmt.Errorf("expected %d argument(s)", want)
	}
	if err == nil && (a.wait && cmd != "build" || a.timeout > 0 && !a.wait || a.limit < 1 || a.limit > 100) {
		err = errors.New("invalid options")
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "strata host %s: %v\n%s", cmd, err, usage)
		return cli.ExitUsage
	}
	fail := func(err error) int {
		var ae *apiError
		switch {
		case errors.As(err, &ae) && ae.Status == http.StatusNotFound && ae.Body.Code != "not_found":
			_, _ = fmt.Fprintf(stderr, "strata host %s: %s\n", cmd, NotEnabled)
		case errors.As(err, &ae) && ae.Status == http.StatusConflict:
			msg := ae.Body.Error
			if !strings.HasPrefix(msg, ae.Body.Code) {
				msg = ae.Body.Code + ": " + msg
			}
			if ae.Body.BuildID != "" && !strings.Contains(msg, ae.Body.BuildID) {
				msg += " (build " + ae.Body.BuildID + ")"
			}
			_, _ = fmt.Fprintf(stderr, "strata host %s: refused: %s\n", cmd, msg)
			for _, c := range ae.Body.Conditions {
				_, _ = fmt.Fprintf(stderr, "  not established: %s\n", c)
			}
		default:
			_, _ = fmt.Fprintf(stderr, "strata host %s: %v\n", cmd, err)
		}
		return cli.ExitError
	}
	if cmd == "resolve" && !buildIDPattern.MatchString(a.pos[0]) && deploymentIDPattern.MatchString(a.pos[0]) {
		_, _ = fmt.Fprintf(stderr, "strata host resolve: deployment resolution arrives with host deployments (M4)\n")
		return cli.ExitError
	}
	if want == 1 && !buildIDPattern.MatchString(a.pos[0]) {
		_, _ = fmt.Fprintf(stderr, "strata host %s: %q is not a build ID (hb-…)\n", cmd, a.pos[0])
		return cli.ExitUsage
	}
	c := newClient(a.socket)
	name, err := c.node(ctx, a.node)
	if err != nil {
		return fail(err)
	}
	base := "/api/v1/nodes/" + url.PathEscape(name) + "/builds"
	switch cmd {
	case "build":
		var s buildctl.Summary
		if err := c.call(ctx, http.MethodPost, base, struct{}{}, &s); err != nil {
			return fail(err)
		}
		if !a.wait {
			if a.json {
				return printJSON(stdout, s)
			}
			_, _ = fmt.Fprintf(stdout, "Build %s accepted (PENDING). This is not a build result; see `strata host show %s`.\n", s.ID, s.ID)
			return cli.ExitOK
		}
		if !a.json {
			_, _ = fmt.Fprintf(stdout, "Build %s accepted (PENDING); waiting for its outcome...\n", s.ID)
		}
		return waitBuild(ctx, c, base, s.ID, a.json, a.timeout, stdout, stderr)
	case "history":
		var list struct {
			Builds []buildctl.Summary `json:"builds"`
			Next   *string            `json:"next"`
		}
		if err := c.call(ctx, http.MethodGet, base+"?limit="+strconv.Itoa(a.limit), nil, &list); err != nil {
			return fail(err)
		}
		if a.json {
			return printJSON(stdout, list)
		}
		_, _ = fmt.Fprintf(stdout, "%-27s %-10s %-26s %-8s %-12s %s\n", "ID", "STATE", "OUTCOME", "RESOLVED", "COMMIT", "ROOTS")
		pending := false
		for _, s := range list.Builds {
			_, _ = fmt.Fprintf(stdout, "%-27s %-10s %-26s %-8v %-12s %s\n", s.ID, stateLabel(s), orNone(s.Outcome), s.Resolved, short(s.Commit), s.Roots)
			pending = pending || s.Completion == buildctl.CompletionPending
		}
		if pending {
			_, _ = fmt.Fprintln(stdout, "* completion pending: no TERMINAL record yet; the outcome is not final (startup recovery completes it)")
		}
		return cli.ExitOK
	case "show":
		var r buildctl.Record
		if err := c.call(ctx, http.MethodGet, base+"/"+a.pos[0], nil, &r); err != nil {
			return fail(err)
		}
		if a.json {
			return printJSON(stdout, r)
		}
		printRecord(stdout, r)
		return cli.ExitOK
	case "resolve":
		c.http.Timeout = 660 * time.Second
		var res hostexec.Resolution
		if err := c.call(ctx, http.MethodPost, base+"/"+a.pos[0]+"/resolve", struct{}{}, &res); err != nil {
			return fail(err)
		}
		if a.json {
			return printJSON(stdout, res)
		}
		_, _ = fmt.Fprintf(stdout, "Build %s resolved (it stays UNCERTAIN; it is never SUCCEEDED).\nConclusion: %s\n", a.pos[0], res.Conclusion)
		if res.RootsReleased {
			_, _ = fmt.Fprintln(stdout, "Its roots were released: new builds are admitted again.")
		} else {
			_, _ = fmt.Fprintln(stdout, "Its root release is not complete: admission stays blocked until it completes (at the next controller start at the latest).")
		}
		return cli.ExitOK
	case "recover-root":
		var res buildctl.RootResult
		if err := c.call(ctx, http.MethodPost, base+"/"+a.pos[0]+"/recover-root", struct{}{}, &res); err != nil {
			return fail(err)
		}
		if a.json {
			return printJSON(stdout, res)
		}
		if res.Changed {
			_, _ = fmt.Fprintf(stdout, "Build root recreated and verified: %s -> %s\n", res.Root.Link, res.Root.Path)
		} else {
			_, _ = fmt.Fprintf(stdout, "Nothing to do: the build root verifies: %s -> %s\n", res.Root.Link, res.Root.Path)
		}
		return cli.ExitOK
	}
	return cli.ExitUsage
}

// waitBuild polls until the build's operation is settled (the record's
// settled field, derived by the controller: terminal and its root release
// not pending; Increment 19): exit 0 only for SUCCEEDED, 1 for FAILED, 3
// for UNCERTAIN, 2 if waiting stops (§13.3). The exit code is the build's
// outcome; the root release is printed (and in --json), and "incomplete"
// is said, never hidden.
//
// Waiting stops (exit 2, the build continues, nothing is changed) on: a
// reply without the settlement contract (an older controller: a
// compatibility error, never a guess from the state alone) or a malformed
// one; a connection or server error; the timeout (if set); an interrupt;
// or a root release that can't progress in this controller run (its
// diagnostic: failed, uncertain, awaiting-recovery), with its guidance.
func waitBuild(ctx context.Context, c *client, base, id string, asJSON bool, timeout time.Duration, stdout, stderr io.Writer) int {
	parent := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var last *buildctl.Record
	stopped := func(why string) int {
		switch {
		case last == nil:
			_, _ = fmt.Fprintf(stderr, "stopped waiting (%s); build %s continues; its outcome is unknown to this command\n", why, id)
		case last.Completion == buildctl.CompletionPending:
			_, _ = fmt.Fprintf(stderr, "stopped waiting (%s); build %s reached %s but its TERMINAL record is not journaled: the outcome is not final; not settled. Startup recovery completes it: strata host show %s\n", why, id, last.State, id)
		case last.RootRelease == buildctl.RootReleasePending:
			_, _ = fmt.Fprintf(stderr, "stopped waiting (%s); build %s is %s, its root release was still pending; not settled. It continues: strata host show %s\n", why, id, last.State, id)
		default:
			_, _ = fmt.Fprintf(stderr, "stopped waiting (%s); build %s is %s and continues: strata host show %s\n", why, id, last.State, id)
		}
		return ExitStopped
	}
	why := func(err error) string {
		switch {
		case timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil:
			return "timed out after " + timeout.String() + ": not a build result"
		case parent.Err() != nil:
			return "interrupted"
		case err != nil:
			return err.Error()
		}
		return "stopped"
	}
	for {
		var raw json.RawMessage
		if err := c.call(ctx, http.MethodGet, base+"/"+id, nil, &raw); err != nil {
			return stopped(why(err))
		}
		r, err := decodeWaitRecord(raw)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "strata host build: %v\n", err)
			return stopped("incompatible or malformed reply")
		}
		last = &r
		if js := r.Journal; js != nil && js.State == buildjournal.StateRefused.String() {
			// R-S slice 3: nothing more is recorded for the build in this
			// controller process and its last record's commit may be
			// indeterminate: never reported as a result, settled or not.
			if asJSON {
				_ = printJSON(stdout, r)
			} else {
				printRecord(stdout, r)
			}
			return stopped("the build's journal is refused in this controller run; nothing more is recorded until the controller restarts, whose startup recovery settles the build")
		}
		if r.Settled {
			if asJSON {
				_ = printJSON(stdout, r)
			} else {
				printRecord(stdout, r)
				_, _ = fmt.Fprintln(stdout, resultLine(r))
			}
			switch r.State {
			case hostbuild.StateSucceeded:
				return cli.ExitOK
			case hostbuild.StateFailed:
				return ExitFailed
			}
			return ExitUncertain
		}
		if d := r.RootReleaseDiagnostic; d != nil && d.Condition != buildctl.ReleaseRunning && d.Condition != buildctl.ReleaseIncomplete {
			// The outcome is known; its release can't progress in this
			// controller run: waiting longer can't settle it.
			if asJSON {
				_ = printJSON(stdout, r)
			} else {
				printRecord(stdout, r)
			}
			return stopped("the root release can't progress in this controller run: " + d.Condition)
		}
		select {
		case <-ctx.Done():
			return stopped(why(nil))
		case <-time.After(c.poll):
		}
	}
}

// ErrPreSettlement is returned when the controller's build record has no
// settled field: the controller predates the settlement contract.
var ErrPreSettlement = errors.New("the controller's build record has no \"settled\" field: the controller predates the settlement contract --wait needs " +
	"(a build's outcome, then its root release). The CLI and the controller come from the same Strata package: restart the controller " +
	"after an upgrade (systemctl restart strata-controller). strata host show works meanwhile")

// decodeWaitRecord decodes a record for --wait, requiring the settlement
// contract: settled present and a JSON boolean. Nothing is guessed.
func decodeWaitRecord(raw []byte) (buildctl.Record, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return buildctl.Record{}, fmt.Errorf("malformed reply: %w", err)
	}
	settled, ok := fields["settled"]
	switch {
	case !ok:
		return buildctl.Record{}, ErrPreSettlement
	case string(settled) != "true" && string(settled) != "false":
		return buildctl.Record{}, fmt.Errorf("malformed reply: \"settled\" is not a boolean (%.40s)", settled)
	}
	var r buildctl.Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return buildctl.Record{}, fmt.Errorf("malformed reply: %w", err)
	}
	return r, nil
}

// stateLabel is the displayed state: an outcome state whose TERMINAL
// record is not journaled is marked, never shown as a final outcome.
func stateLabel(s buildctl.Summary) string {
	if s.Completion == buildctl.CompletionPending {
		return s.State + "*"
	}
	return s.State
}

// resultLine is --wait's last line: the outcome and the root release, so
// that an incomplete release never reads as a plain success. The exit code
// is the outcome only.
func resultLine(r buildctl.Record) string {
	state := r.State
	if r.Resolved {
		state += " (resolved)"
	}
	switch r.RootRelease {
	case buildctl.RootReleaseIncomplete:
		return "Result: " + state + ", but its root release is INCOMPLETE: some roots are still held " +
			"(retried at the next controller start); the exit code reports the build outcome only."
	case buildctl.RootReleaseWithheld:
		return "Result: " + state + "; every root is withheld until the build is resolved (strata host resolve " + r.ID + ")."
	}
	return "Result: " + state + "; root release " + r.RootRelease + "."
}

func printRecord(w io.Writer, r buildctl.Record) {
	p := func(f string, a ...any) { _, _ = fmt.Fprintf(w, f, a...) }
	p("Build:        %s\n", r.ID)
	state := stateLabel(r.Summary)
	if r.Outcome != "" {
		state += " (" + r.Outcome + ")"
	}
	if r.Completion == buildctl.CompletionPending {
		state += ": completion pending (no TERMINAL record yet: the outcome is not final; startup recovery completes it)"
	}
	if r.Resolved {
		state += ", resolved"
	}
	p("State:        %s\n", state)
	if js := r.Journal; js != nil {
		switch js.State {
		case buildjournal.StateRefused.String():
			p("Journal:      REFUSED in this controller run: nothing more is recorded for this build until the controller restarts; admission is blocked (journal-refused)\n              %s\n", js.Reason)
		case buildjournal.StateMetadataDegraded.String():
			p("Journal:      metadata-degraded (a durable record beyond head.json, not yet adopted; startup recovery adopts it before anything else; admission is blocked (journal-metadata-degraded))\n")
		default:
			p("Journal:      %s: %s\n", js.State, js.Reason)
		}
	}
	switch r.RootRelease {
	case buildctl.RootReleasePending:
		p("Root release: pending (the outcome is final; the release isn't journaled complete)\n")
	case buildctl.RootReleaseIncomplete:
		p("Root release: incomplete: some roots couldn't be removed and are still held (retried at the next controller start)\n")
	case buildctl.RootReleaseComplete:
		p("Root release: complete\n")
	case buildctl.RootReleaseWithheld:
		p("Root release: withheld (every root is kept until the build is resolved)\n")
	}
	if d := r.RootReleaseDiagnostic; d != nil {
		p("Release:      %s", d.Condition)
		if d.Error != "" {
			p(" (this controller run's error at %s: %s)", d.ErrorAt.Format(time.RFC3339), d.Error)
		}
		p("\n              %s\n", d.Guidance)
	}
	if r.Refusal != nil {
		p("Refused:      %s: %s\n", r.Refusal.Code, r.Refusal.Reason)
	}
	if id := r.Identity; id != nil {
		pin := ""
		if id.Pinned {
			pin = " (pinned)"
		}
		p("Commit:       %s%s, tree %s, flake.lock %s\n", id.Commit, pin, short(id.Tree), short(id.FlakeLock))
		p("Target:       epoch %s, generation %d\n", short(id.TargetEpoch), id.TargetGeneration)
		p("Derivation:   %s\n", id.DrvPath)
	}
	p("Output:       %s\n", r.OutPath)
	if r.Plan != nil {
		p("Plan:         %s: %d to build, %d frontier paths (%d plan(s))\n", short(r.Plan.ID), r.Plan.BuildSet, r.Plan.Frontier, r.Plan.N)
	}
	if r.DryRun != nil {
		p("Dry-run:      equals the plan: %v; empty: %v\n", r.DryRun.EqualsB, r.DryRun.Empty)
	}
	p("Final check:  %v\n", r.FinalCheck)
	if r.NoOp {
		p("No-op:        nothing to build; no build client ran\n")
	} else {
		p("Realization:  %s\n", r.Realization)
	}
	if c := r.Class; c != nil {
		p("Classified:   %s %s (row %d)\n", c.State, c.Outcome, c.Row)
		for _, reason := range c.Reasons {
			p("              %s\n", reason)
		}
	}
	if len(r.RootReports) > 0 {
		p("Roots (from the journal; a root is \"created\" only once verified):\n")
		for _, rr := range r.RootReports {
			extra := ""
			if rr.State == "unresolved" {
				extra = " — root registration unresolved: not a root, its path is not protected"
			}
			if rr.Observation != "" {
				extra += " [" + rr.Observation + "]"
			}
			p("  %-7s %-10s %s -> %s%s\n", rr.Kind, rr.State, rr.Link, rr.Path, extra)
		}
	}
	if res := r.Resolution; res != nil {
		p("Resolution:   %s (roots released: %v)\n", res.Conclusion, res.RootsReleased)
	}
	if a := r.LastResolve; a != nil && a.Outcome != buildctl.ResolveResolved {
		switch a.Outcome {
		case buildctl.ResolveInterrupted:
			p("Last resolve: attempt %d interrupted (%s, %s) at %s: nothing was established; resolve again\n",
				a.Attempt, a.Reason, a.Stage, a.At.Format(time.RFC3339))
		default:
			p("Last resolve: attempt %d refused at %s: %s\n", a.Attempt, a.At.Format(time.RFC3339), strings.Join(a.Observations, "; "))
		}
	}
	if r.Note != "" {
		p("Note:         %s\n", r.Note)
	}
}
