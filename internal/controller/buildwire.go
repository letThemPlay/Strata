package controller

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostbuild/lockobs"
	"github.com/letthemplay/Strata/internal/hostexec"
	"github.com/letthemplay/Strata/internal/hostplan"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixattest"
	"github.com/letthemplay/Strata/internal/nixexec"
	"github.com/letthemplay/Strata/internal/version"
)

// newBuilds wires the host build machinery (5b-7): one nixexec runner on
// the controller's nixGate, the attestation reader (N19), the root
// lifecycle, the planner, realization (5b-6) and the orchestrator.
func newBuilds(c *Controller, hb HostBuildConfig, stateDir string, gate *nixexec.Gate, log *slog.Logger) *buildctl.Manager {
	runner := &nixexec.Runner{Nix: hb.NixClient, Home: stateDir, Gate: gate}
	attest := func() (hostexec.Attested, error) {
		r := nixattest.Check(hb.NixPackage, hb.Systemctl, filepath.Join(nixattest.DefaultDir, nixattest.FileName), "strata-controller")
		if !r.Accepted {
			return hostexec.Attested{}, errors.New(r.Reason)
		}
		return hostexec.Attested{InvocationID: r.InvocationID, MainPID: r.MainPID}, nil
	}
	attestInv := func() (string, error) {
		a, err := attest()
		return a.InvocationID, err
	}
	roots := &hostroots.Manager{
		StateDir: stateDir, AutoDir: "/nix/var/nix/gcroots/auto", UID: os.Getuid(), Nix: runner, Attest: attestInv,
	}
	boot, err := buildjournal.BootID()
	if err != nil {
		log.Warn("host builds: boot ID unreadable", "error", err)
	}
	kernel, _ := lockobs.ReadHostKernel(lockobs.DefaultHostKernelPath)
	t4cfg := hostbuild.T4Config{Kernels: hostbuild.VerifiedKernels(), Host: kernel}
	deadline := time.Duration(hb.DeadlineSeconds) * time.Second
	m := &buildctl.Manager{
		Dir: stateDir, Source: c.BuildSource(), Roots: roots, Nix: runner, Attest: attestInv,
		Node: c.Config.Node, Repository: c.Config.Repository,
		Planner:    &hostplan.Planner{Nix: runner, Attestation: attestInv},
		Invocation: os.Getenv("INVOCATION_ID"), StrataVersion: version.Get().Version, BootID: boot,
		Now: time.Now, Log: log,
	}
	m.Exec = &hostexec.Executor{
		Nix: hostexec.RunnerNix{Runner: runner}, Roots: roots, Gate: gate, Attestation: attest,
		Domain: m.Admission,
		Observer: hostexec.CgroupObserver{Root: hostexec.DaemonCgroup, T4F: func(l []hostbuild.PlannedLock) hostbuild.T4Observation {
			return hostbuild.ObserveT4(lockobs.Source{}, "/nix/store", l, t4cfg)
		}},
		Invocation: os.Getenv("INVOCATION_ID"), BootID: boot, Now: time.Now, Deadline: deadline,
		UnitInvocation: func() (string, error) {
			return nixattest.Host{Systemctl: hb.Systemctl}.UnitInvocationID("strata-controller.service")
		},
	}
	return m
}
