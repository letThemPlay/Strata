// Package hostplan runs host build planning and the dry-run (stage 5b-4,
// host-build-design-addendum §5.1–§5.5): it obtains the derivation closure,
// validity and fixed-output paths through internal/nixexec (§2.2 rows 3–5,
// shared gate, version guard) and decides with the pure hostbuild planner.
//
// It is read-only by construction: it has no access to root registration,
// the build journal, profiles or activation, and no operation it can run
// builds, substitutes, fetches or writes to the store. A plan and a
// dry-run report are values returned to the caller; nothing is persisted
// here. Connecting them to the build workflow (rooting the frontier,
// re-planning, the final check, BUILDING) is stage 5b-6/5b-7.
package hostplan

import (
	"context"
	"errors"
	"fmt"

	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// Nix is the subset of nixexec.Runner planning uses: only rows 3, 4 and 5
// and the version guard.
type Nix interface {
	Client(ctx context.Context) (string, string, error)
	Closure(ctx context.Context, top string) ([]byte, error)
	CheckValidity(ctx context.Context, path string) (bool, error)
	QueryOutputs(ctx context.Context, drv string) ([]string, error)
	DryRun(ctx context.Context, top string) (nixexec.DryRunResult, error)
}

// Planner plans host builds.
type Planner struct {
	Nix Nix
	// Attestation returns the daemon invocation of the currently verified
	// attestation (§10.5), or an error if none is accepted. It is read
	// before and after every planning and dry-run operation: a daemon
	// restart or a withdrawn attestation in between refuses.
	Attestation func() (string, error)
}

func refusal(code, format string, a ...any) error {
	return &hostbuild.RefusalError{Code: code, Reason: fmt.Sprintf(format, a...)}
}

// nixContext is the current verified client and attested daemon.
func (p *Planner) nixContext(ctx context.Context) (hostbuild.NixContext, error) {
	if p.Attestation == nil {
		return hostbuild.NixContext{}, refusal(hostbuild.RefusedConfiguration, "no attestation reader")
	}
	inv, err := p.Attestation()
	if err != nil {
		return hostbuild.NixContext{}, refusal(hostbuild.RefusedConfiguration, "daemon attestation: %v", err)
	}
	bin, version, err := p.Nix.Client(ctx)
	if err != nil {
		if errors.Is(err, nixexec.ErrNixVersion) {
			return hostbuild.NixContext{}, refusal(hostbuild.RefusedNixVersion, "%v", err)
		}
		return hostbuild.NixContext{}, fmt.Errorf("nix client: %w", err)
	}
	return hostbuild.NixContext{ClientVersion: version, ClientBinary: bin, DaemonInvocation: inv}, nil
}

// unchanged re-reads the Nix context after the operations: the daemon and
// client must be the ones the result is bound to.
func (p *Planner) unchanged(ctx context.Context, before hostbuild.NixContext) error {
	after, err := p.nixContext(ctx)
	if err != nil {
		return err
	}
	if after.DaemonInvocation != before.DaemonInvocation {
		return refusal(hostbuild.RefusedConfiguration, "the nix-daemon instance changed during planning (%s → %s)",
			before.DaemonInvocation, after.DaemonInvocation)
	}
	return nil
}

// store answers the planner's questions through nixexec (row 4).
type store struct {
	ctx context.Context //nolint:containedctx // one planning call
	nix Nix
}

func (s store) Valid(path string) (bool, error) {
	v, err := s.nix.CheckValidity(s.ctx, path)
	if err != nil {
		return false, fmt.Errorf("validity of %s: %w", path, err)
	}
	return v, nil
}

func (s store) FixedOutputPath(drv string) (string, error) {
	outs, err := s.nix.QueryOutputs(s.ctx, drv)
	if err != nil {
		return "", fmt.Errorf("outputs of %s: %w", drv, err)
	}
	if len(outs) != 1 {
		return "", refusal(hostbuild.RefusedSchema, "fixed-output derivation %s has %d output paths", drv, len(outs))
	}
	return outs[0], nil
}

// Plan plans the build of target (an evaluated system: §3 identity). It
// reads the closure (row 3) and validity (row 4) and returns the
// immutable plan, or a refusal.
func (p *Planner) Plan(ctx context.Context, target hostbuild.TargetIdentity) (*hostbuild.BuildPlan, error) {
	nc, err := p.nixContext(ctx)
	if err != nil {
		return nil, err
	}
	id := hostbuild.PlanIdentity{Target: target, Nix: nc}
	if err := id.Validate(); err != nil {
		return nil, err //nolint:wrapcheck // a refusal
	}
	if err := hostbuild.CheckProvenance(id); err != nil {
		return nil, err //nolint:wrapcheck // a refusal (N48), before any Nix operation
	}
	data, err := p.Nix.Closure(ctx, target.DrvPath)
	if err != nil {
		return nil, fmt.Errorf("derivation closure: %w", err)
	}
	plan, err := hostbuild.Plan(id, data, store{ctx: ctx, nix: p.Nix})
	if err != nil {
		return nil, err //nolint:wrapcheck // a refusal or an operation's error, already described
	}
	if err := p.unchanged(ctx, nc); err != nil {
		return nil, err
	}
	return plan, nil
}

// DryRun runs the dry-run of plan (row 5) after checking that the plan is
// intact and still current (target, client, daemon), and checks its
// output against the plan's build set. It never builds: the report is
// evidence about what a build would attempt.
func (p *Planner) DryRun(ctx context.Context, plan *hostbuild.BuildPlan, current hostbuild.TargetIdentity) (*hostbuild.DryRunReport, error) {
	if err := hostbuild.VerifyPlan(plan); err != nil {
		return nil, refusal(hostbuild.RefusedPlanMismatch, "%v", err)
	}
	nc, err := p.nixContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := hostbuild.CheckFresh(plan, hostbuild.PlanIdentity{Target: current, Nix: nc}); err != nil {
		return nil, err //nolint:wrapcheck // a refusal
	}
	res, err := p.Nix.DryRun(ctx, plan.Identity.Target.DrvPath)
	faultpoint.Hit("dryrun-after-client") // test builds only; a no-op otherwise
	if err != nil {
		return nil, fmt.Errorf("dry-run: %w", err)
	}
	report, err := hostbuild.CheckDryRun(plan, res.Output, res.Exit)
	if err != nil {
		return nil, err //nolint:wrapcheck // a refusal
	}
	if err := p.unchanged(ctx, nc); err != nil {
		return nil, err
	}
	return report, nil
}
