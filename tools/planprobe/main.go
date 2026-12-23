//go:build linux && (amd64 || arm64)

// Command planprobe is a test-only driver for stage 5b-4's planning and
// dry-run (host-build-design-addendum §5.1–§5.5): it calls the production
// packages (internal/hostplan over internal/nixexec, the attestation
// reader of internal/nixattest) so that the VM test can run them as
// strata-controller.service itself. It is not part of the strata package
// and is not used by production code. Every result is one JSON line on
// stdout.
//
//	planprobe [flags] plan TARGET.json
//	planprobe [flags] dryrun PLAN.json TARGET.json
//
// TARGET.json is a hostbuild.TargetIdentity; PLAN.json a plan as printed
// by `plan` (its canonical form).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostplan"
	"github.com/letthemplay/Strata/internal/nixattest"
	"github.com/letthemplay/Strata/internal/nixexec"
)

func main() {
	state := flag.String("state", "/var/lib/strata-controller", "controller state directory (HOME)")
	client := flag.String("client", nixexec.DefaultClient, "the Nix client binary")
	pkg := flag.String("nix-package", "", "the configured Nix package (attestation)")
	systemctl := flag.String("systemctl", "", "systemctl (attestation)")
	flag.Parse()
	a := flag.Args()
	if len(a) < 2 || *pkg == "" || *systemctl == "" {
		fail("usage")
	}
	runner := &nixexec.Runner{Nix: *client, Home: *state, Gate: &nixexec.Gate{}}
	p := &hostplan.Planner{Nix: runner, Attestation: func() (string, error) {
		res := nixattest.Check(*pkg, *systemctl, nixattest.DefaultDir+"/"+nixattest.FileName, "strata-controller")
		if !res.Accepted {
			return "", errors.New(res.Reason)
		}
		return res.InvocationID, nil
	}}
	ctx := context.Background()
	out := map[string]any{"faultinject": faultpoint.Enabled}
	report := func(err error) {
		if err != nil {
			out["error"] = err.Error()
			out["code"] = hostbuild.RefusalCode(err)
		}
	}
	switch a[0] {
	case "plan":
		plan, err := p.Plan(ctx, readTarget(a[1]))
		report(err)
		if plan != nil {
			out["plan"] = json.RawMessage(plan.Encode())
		}
	case "dryrun":
		if len(a) != 3 {
			fail("usage")
		}
		data, err := os.ReadFile(a[1])
		if err != nil {
			fail(err.Error())
		}
		plan, err := hostbuild.DecodePlan(bytes.TrimSuffix(data, []byte("\n")))
		if err != nil {
			report(err)
			break
		}
		r, err := p.DryRun(ctx, plan, readTarget(a[2]))
		report(err)
		if r != nil {
			out["dryRun"] = r
		}
	default:
		fail("unknown command " + a[0])
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

func readTarget(path string) hostbuild.TargetIdentity {
	data, err := os.ReadFile(path) //nolint:gosec // a test-only driver reads the file it is given
	if err != nil {
		fail(err.Error())
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var t hostbuild.TargetIdentity
	if err := dec.Decode(&t); err != nil {
		fail(err.Error())
	}
	return t
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "planprobe:", msg)
	os.Exit(2)
}
