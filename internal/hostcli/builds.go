package hostcli

// `strata host build | history | show | resolve | recover-root` (design
// addendum §13.3). Until stage 5b-8 the controller doesn't serve these
// routes (404): the CLI then says host builds aren't enabled.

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
const NotEnabled = "host builds aren't enabled on this controller (they arrive with stage 5b-8); nothing was started"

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
	if err == nil && (a.wait && cmd != "build" || a.limit < 1 || a.limit > 100) {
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
		return waitBuild(ctx, c, base, s.ID, a.json, stdout, stderr)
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
		for _, s := range list.Builds {
			_, _ = fmt.Fprintf(stdout, "%-27s %-10s %-26s %-8v %-12s %s\n", s.ID, s.State, orNone(s.Outcome), s.Resolved, short(s.Commit), s.Roots)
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

// waitBuild polls until the build is terminal: exit 0 only for SUCCEEDED,
// 1 for FAILED, 3 for UNCERTAIN, 2 if waiting stops (§13.3).
func waitBuild(ctx context.Context, c *client, base, id string, asJSON bool, stdout, stderr io.Writer) int {
	stopped := func() int {
		_, _ = fmt.Fprintf(stderr, "stopped waiting; build %s continues; its outcome is unknown to this command\n", id)
		return ExitStopped
	}
	for {
		var r buildctl.Record
		if err := c.call(ctx, http.MethodGet, base+"/"+id, nil, &r); err != nil {
			return stopped()
		}
		switch r.State {
		case hostbuild.StateSucceeded, hostbuild.StateFailed, hostbuild.StateUncertain:
			if asJSON {
				_ = printJSON(stdout, r)
			} else {
				printRecord(stdout, r)
			}
			switch r.State {
			case hostbuild.StateSucceeded:
				return cli.ExitOK
			case hostbuild.StateFailed:
				return ExitFailed
			}
			return ExitUncertain
		}
		select {
		case <-ctx.Done():
			return stopped()
		case <-time.After(c.poll):
		}
	}
}

func printRecord(w io.Writer, r buildctl.Record) {
	p := func(f string, a ...any) { _, _ = fmt.Fprintf(w, f, a...) }
	p("Build:        %s\n", r.ID)
	state := r.State
	if r.Outcome != "" {
		state += " (" + r.Outcome + ")"
	}
	if r.Resolved {
		state += ", resolved"
	}
	p("State:        %s\n", state)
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
	if r.Note != "" {
		p("Note:         %s\n", r.Note)
	}
}
