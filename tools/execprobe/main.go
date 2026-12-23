//go:build linux && (amd64 || arm64)

// Command execprobe is a test-only driver for stage 5b-6 (realization:
// start gate, monitor, T1–T4, evidence, recovery). The VM test runs it as
// strata-controller.service itself, built with -tags faultinject. It is not
// part of the strata package and not used by production code.
//
// `prepare` stands in for the 5b-7 workflow, which doesn't exist yet: it
// creates the build journal, plans through hostplan, registers the
// frontier's input roots through hostroots, and journals BUILDING and the
// FINAL_CHECK. It writes the plan to the build directory (test artifact).
//
//	execprobe [flags] prepare ID TARGET.json
//	execprobe [flags] realize ID
//	execprobe [flags] recover ID
//	execprobe [flags] status ID
//	execprobe [flags] admission
//	execprobe [flags] classify EVIDENCE.json SHA256
//	execprobe build-gate ...   (the start gate's process)
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostbuild/lockobs"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostplan"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixattest"
	"github.com/letthemplay/Strata/internal/nixexec"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == nixexec.GateCommand {
		os.Exit(nixexec.GateMain(os.Args[2:]))
	}
	state := flag.String("state", "/var/lib/strata-controller", "controller state directory")
	client := flag.String("client", nixexec.DefaultClient, "the Nix client binary")
	pkg := flag.String("nix-package", "", "the configured Nix package (attestation)")
	systemctl := flag.String("systemctl", "", "systemctl (attestation)")
	deadline := flag.Duration("deadline", 10*time.Minute, "build deadline")
	window := flag.Duration("window", hostexec.WindowBound, "re-observation bound")
	flag.Parse()
	a := flag.Args()
	if len(a) < 1 || *pkg == "" || *systemctl == "" {
		fail("usage")
	}
	runner := &nixexec.Runner{Nix: *client, Home: *state, Gate: &nixexec.Gate{}}
	m := &hostroots.Manager{StateDir: *state, AutoDir: "/nix/var/nix/gcroots/auto", UID: os.Getuid(), Nix: runner}
	attest := func() (hostexec.Attested, error) {
		r := nixattest.Check(*pkg, *systemctl, nixattest.DefaultDir+"/"+nixattest.FileName, "strata-controller")
		if !r.Accepted {
			return hostexec.Attested{}, errors.New(r.Reason)
		}
		return hostexec.Attested{InvocationID: r.InvocationID, MainPID: r.MainPID}, nil
	}
	boot, err := buildjournal.BootID()
	if err != nil {
		fail(err.Error())
	}
	buildsDir := filepath.Join(*state, "builds")
	open := func(id string) *buildjournal.Journal {
		j, v, err := buildjournal.Open(filepath.Join(buildsDir, id), time.Now, boot)
		if err != nil {
			fail(err.Error())
		}
		if v.Quarantined != "" {
			fmt.Fprintln(os.Stderr, "execprobe: torn tail quarantined:", v.Quarantined)
		}
		return j
	}
	all := func() []*buildjournal.Journal {
		ents, _ := os.ReadDir(buildsDir)
		var js []*buildjournal.Journal
		for _, e := range ents {
			if hostbuild.ValidBuildID(e.Name()) {
				js = append(js, open(e.Name()))
			}
		}
		return js
	}
	kernel, _ := lockobs.ReadHostKernel(lockobs.DefaultHostKernelPath)
	t4cfg := hostbuild.T4Config{Kernels: hostbuild.VerifiedKernels(), Host: kernel}
	x := &hostexec.Executor{
		Nix: hostexec.RunnerNix{Runner: runner}, Roots: m, Gate: runner.Gate, Attestation: attest,
		Domain: func() (hostbuild.Admission, error) { return m.Admission(all()) },
		Observer: hostexec.CgroupObserver{Root: hostexec.DaemonCgroup, T4F: func(l []hostbuild.PlannedLock) hostbuild.T4Observation {
			return hostbuild.ObserveT4(lockobs.Source{}, "/nix/store", l, t4cfg)
		}},
		Invocation: os.Getenv("INVOCATION_ID"), BootID: boot, Now: time.Now,
		UnitInvocation: func() (string, error) {
			return nixattest.Host{Systemctl: *systemctl}.UnitInvocationID("strata-controller.service")
		},
		Deadline: *deadline, WindowBound: *window,
	}
	ctx := context.Background()
	out := map[string]any{"faultinject": faultpoint.Enabled}
	report := func(err error) {
		if err != nil {
			out["error"] = err.Error()
			out["code"] = hostbuild.RefusalCode(err)
			out["precondition"] = errors.Is(err, hostexec.ErrPrecondition)
			out["emptyBuildSet"] = errors.Is(err, hostexec.ErrEmptyBuildSet)
		}
	}
	switch a[0] {
	case "prepare":
		report(prepare(ctx, a[1], a[2], buildsDir, boot, runner, m, attest))
	case "realize":
		j := open(a[1])
		data, err := os.ReadFile(filepath.Join(j.Dir(), "plan.json"))
		if err != nil {
			fail(err.Error())
		}
		plan, err := hostbuild.DecodePlan(data)
		if err != nil {
			fail(err.Error())
		}
		c, err := x.Realize(ctx, j, plan)
		report(err)
		out["classification"] = c
	case "recover":
		j := open(a[1])
		r, err := x.Recover(j)
		report(err)
		out["realization"] = r
		if err == nil {
			rep, err := m.Recover(ctx, open(a[1]))
			report(err)
			out["roots"] = rep
		}
	case "status":
		j := open(a[1])
		rep, err := m.Status(j)
		report(err)
		out["report"] = rep
		var recs []string
		for _, r := range j.Records() {
			recs = append(recs, r.Type)
		}
		out["records"] = recs
	case "admission":
		adm, err := m.Admission(all())
		report(err)
		out["admission"] = adm
	case "classify":
		// Read-only: an evidence file checked against the SHA-256 its
		// EVIDENCE record commits, decoded by the production decoder and
		// classified by the production classifier (S8-MON2's VM check;
		// independent of the executor's own TERMINAL).
		if len(a) != 3 {
			fail("usage: classify EVIDENCE.json SHA256")
		}
		data, err := os.ReadFile(a[1])
		if err != nil {
			fail(err.Error())
		}
		sum := sha256.Sum256(data)
		out["sha256"] = hex.EncodeToString(sum[:])
		if out["sha256"] != a[2] {
			out["error"] = "sha256 mismatch"
			break
		}
		ev, err := hostbuild.DecodeEvidence(data)
		if err != nil {
			out["error"] = "decode: " + err.Error()
			break
		}
		out["classification"] = hostbuild.Classify(ev)
		out["monitor"] = ev.Monitor
		out["killReason"] = ev.KillReason
	default:
		fail("unknown command " + a[0])
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

// prepare stands in for the 5b-7 workflow (test only).
func prepare(ctx context.Context, id, targetFile, buildsDir, boot string, runner *nixexec.Runner, m *hostroots.Manager,
	attest func() (hostexec.Attested, error),
) error {
	data, err := os.ReadFile(targetFile) //nolint:gosec // test driver
	if err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var t hostbuild.TargetIdentity
	if err := dec.Decode(&t); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	bin, _, err := runner.Client(ctx)
	if err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	j, err := buildjournal.Create(filepath.Join(buildsDir, id), buildjournal.Registration{BuildID: id, OutPath: t.OutPath, NixClient: bin}, time.Now, boot)
	if err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	app := func(typ string, p map[string]any) error {
		if _, err := j.Append(typ, "probe", 0, p); err != nil {
			return fmt.Errorf("prepare: %w", err)
		}
		return nil
	}
	if err := app("ADMITTED", map[string]any{"uid": 0}); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	if err := app("STATE", map[string]any{"from": "PENDING", "to": "PLANNING"}); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	p := &hostplan.Planner{Nix: runner, Attestation: func() (string, error) {
		a, err := attest()
		return a.InvocationID, err
	}}
	plan, err := p.Plan(ctx, t)
	if err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	if err := os.WriteFile(filepath.Join(j.Dir(), "plan.json"), plan.Encode(), 0o600); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	for _, f := range plan.Frontier {
		if err := m.RegisterInput(ctx, j, f); err != nil {
			return fmt.Errorf("prepare: %w", err)
		}
	}
	if err := app("STATE", map[string]any{"from": "PLANNING", "to": "BUILDING"}); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	if err := app("FINAL_CHECK", map[string]any{"identity": plan.PlanID}); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	return nil
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "execprobe:", msg)
	os.Exit(2)
}
