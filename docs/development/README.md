# Development

## Environment

All tooling comes from the flake's development shell; nothing needs to be
installed on the host besides Nix (flakes enabled).

```sh
nix develop
```

The shell provides: `go`, `gopls`, `gotools`, `gofumpt`, `golangci-lint`,
`make`, `git`, `nixfmt`, `statix`, `deadnix`, `actionlint`, `shellcheck`,
`govulncheck`, `jq`, `openssh`. It sets `GOTOOLCHAIN=local` so
Go never downloads a different toolchain.

Optional: with direnv, create an untracked `.envrc` containing `use flake`.

## Common tasks

| Command | What it does |
|---|---|
| `make test` | `go test ./...` |
| `make test-race` | Tests with the race detector |
| `make fmt` | Format Go (gofumpt) and Nix (`nix fmt`, nixfmt) |
| `make fmt-check` | Fail if anything is unformatted |
| `make lint` | golangci-lint, statix, deadnix, actionlint (workflows) |
| `make vulncheck` | govulncheck with the pinned Go toolchain; fails on called vulnerabilities not in `.govulncheck-allow` (needs network) |
| `make ir-golden` | Regenerates `internal/ir/testdata/standalone.json`, the IR of `examples/standalone` |
| `make build` | Build binaries into `./bin` with version metadata |
| `make nix-check` | `nix flake check`: every check, including the VM tests |
| `make nix-check-novm` | Evaluates every check and builds all but the VM tests (what CI runs) |
| `make vm-test` | Runs only the NixOS VM tests (`checks.<system>.nixos-*`; needs KVM) |
| `make check` | Format, lint, Go tests and `nix flake check` |

## What `nix flake check` runs

| Check | Description |
|---|---|
| `build` | Builds all four binaries and runs `go test` on every package |
| `go-fmt` | gofumpt formatting |
| `go-lint` | golangci-lint with `.golangci.yml` (offline) |
| `nix-fmt` | nixfmt formatting of all `.nix` files |
| `nix-lint` | statix and deadnix |
| `actions-lint` | actionlint (with shellcheck) on `.github/workflows` |
| `examples` | Evaluates `examples/standalone/host.nix` with the Strata modules, validates its IR with `strata-controller validate-ir` and requires it to equal `internal/ir/testdata/standalone.json` (regenerate with `make ir-golden`) |
| `module-eval` | Evaluates NixOS configurations using the Strata modules: option validation, assertions, generated config |
| `nixos-agent` | NixOS VM test: boots a host with the agent and checks identity, hardware report, privileges, reload and shutdown (needs KVM) |
| `nixos-host` | NixOS VM test with three nodes: admin SSH and sudo, refused password/root logins, firewall isolation of the management services, node exporter, Incus without networks, KVM (needs KVM) |
| `nixos-incus` | NixOS VM test of Incus on a compute host: the agent's identity runs a container in the Strata project and is refused privileged and nested containers, host paths and devices, low-level settings, other projects and project, server, trust and pool changes; the API listens on loopback only; `strata-incus-setup` reverts project changes and stale trust; the declared dir pool is the project's default (needs KVM) |
| `nixos-storage` | NixOS VM test of storage pools with seven extra disks: ZFS mirror, LVM-thin and dir pools used by the agent's identity; refusal of a disk with a filesystem, the system disk and a changed driver; adoption of a hand-made zpool; removing a pool keeps its data; a foreign volume group stays inactive across a reboot (needs KVM) |
| `nixos-networks` | NixOS VM test of guest networks with a peer on untagged and VLAN 20/30 segments: guests reach only their own network; the host has no address on any guest-facing interface; a guest tagging VLAN 20 on an untagged network does not reach it (with a positive control); undeclared networks and macvlan on the management NIC are refused; a declared change moves a network; a removed network stays while used; reboot (needs KVM) |
| `nixos-vms` | NixOS VM test of `strata vm` as the admin: a NixOS guest (built locally from nixpkgs' Incus VM image module) is created from a spec, boots, reaches a peer and sees its data disk; stop, restart, forced stop; an empty VM; refusals (non-operator user, existing VM, undeclared pool, remote images, image downloads); owner, protection and drift shown, `update`/`delete` refused for a Git-owned VM; the agent's host inventory; audit entries; autostart after a host reboot. Needs **nested** virtualization and fails without it |
| `nixos-nic-names` | NixOS VM test of interface names pinned to MAC addresses: two hosts with the same NICs in opposite order both name them `mgmt0`/`uplink0` by MAC; management (SSH, node exporter, firewall) and the guest bridge work on the pinned names; unpinned NICs keep their kernel names (needs KVM) |
| `nixos-gitops` | NixOS VM test of the controller with a Git server node over ssh: a signed commit is fetched, evaluated (in the service without network) and planned; CLI VMs unreconcilable or unmanaged; unsigned and foreign-signed commits refused and never evaluated; an invalid workload reported; a `flake.lock` change reported as a host change; periodic synchronization; approval creates Git-owned VMs and records the deployment; `strata vm` refused on them; an edit applied as an update; a force-push refused; drift restored; protection, and deletion only with `--allow-delete` keeping data volumes; adoption; pin/unpin; `autoApply = "safe"`; record pruning; state and history across a reboot; host evaluation (the target commit's system matches an independent instantiation, a failure leaves workload planning alone, different commits give different systems, nothing on the host changes); audit (needs KVM) |
| `nixos-nix-attest` | NixOS VM test of the nix-daemon configuration attestation (PR 5b stage 5b-5, experimental; read by host builds): the producer as `ExecStartPost` with `Type=exec` publishes a root:strata-controller 0640 file bound to the daemon invocation; a planted secret appears in neither the file nor the journal; the reader, as the controller inside its own sandbox (`ProtectProc=invisible`), accepts through systemd's identity without access to the daemon's `/proc` entry; the producer is root-only; a symbolic link, a wrong mode or a stale copy is refused; stop invalidates, socket activation republishes; a forbidden variable leaves no attestation and the daemon running; `use-cgroups = true` is refused (needs KVM) |
| `nixos-lock-observation` | NixOS VM test of the stage 5b-3 lock observation (T4, PR 5b, experimental; not wired into builds): the test-only `tools/lockprobe` runs as `strata-controller.service` itself (a drop-in replaces only `ExecStart`/`Type`/`Restart`), so raw `statx`, the `O_PATH\|O_NOFOLLOW` store open and `/proc/locks` reads run under the unit's seccomp filter and `ProtectProc=invisible`; error cases (symlinked, missing, non-directory, unsearchable store directory; symlink or directory at the lock path); L1–L4 during real daemon builds (regular, symbolic-link, two-output with the unrequested output, dependency/D13), census churn and an oversize `/proc/locks`, each checked against root's `/proc/locks` ground truth; N35 kernel support guard (declared, running and verified kernel builds agree; mismatches refused) and N36 PID-namespace gate (a controller with `PrivatePIDs=yes` sees no held lock and is refused; a holder in a child namespace and a nix-daemon with `PrivatePIDs=yes` are seen holding locks; a child-namespace procfs (`pidns=`) presented as `/proc` to an initial-namespace observer, and to the controller unit via `BindReadOnlyPaths=`, hides the held lock and is refused). Overlay/virtio store, not physical ext4 (needs KVM) |
| `nixos-host-roots` | NixOS VM test of the K6 slice of PR 5b stage 5b-4 (experimental; not wired into the controller): input-root registration through `nix build --out-link` with the K5 stream contract, V and the automatic entry, release, temporary-link cleanup and startup recovery, run as `strata-controller.service` (test-only `tools/rootprobe`, built with `-tags faultinject`). RC1–RC8 with real kills (two Nix-internal crash points through strace, outside the unit), recovery and release crash points, registration vs execution state and D10 admission, GC liveness checked with `nix-store --delete`, RC2/RC3 also inside the unit through a test-only `LD_PRELOAD` rename interposer, TL2, N39/N44 regressions, N45 durable publication and release ordering (process kills and hard VM stops at each fsync boundary), and hard VM stops (`machine.crash()`; not physical power loss) (needs KVM) |
| `nixos-host-plan` | NixOS VM test of PR 5b stage 5b-4's planning (experimental; not wired into the controller): plans and dry-runs of real derivations (multi-output, present and missing fixed-output inputs, an empty build set) through `internal/nixexec` as `strata-controller.service` (test-only `tools/planprobe`, built with `-tags faultinject`); stale-target and daemon-restart refusals; a controller kill during the dry-run; read-only evidence (store path list, GC roots, profiles, build logs, controller state unchanged; a canary substituter with a positive control) (needs KVM) |
| `nixos-host-exec` | NixOS VM test of PR 5b stage 5b-6's realisation (experimental; not wired into the controller): real builds through the start gate as `strata-controller.service` (test-only `tools/execprobe`, built with `-tags faultinject`), the build-client monitor, T1 Path A and Path B, the T2–T4 window, the build root, evidence and terminal classification; an empty build set refused before the gate (N51); the GATE invocation checked against systemd's InvocationID (N50); gate crash points with proof that Nix never started, controller kill, daemon restart, external client kill, an unapproved build detected by the monitor, D10 admission (needs KVM) |
| `nixos-host-build` | NixOS VM test of PR 5b stages 5b-7 and 5b-8a (controller integration; the API enabled by `strata.gitops.hostBuild.enable`): the controller and CLI built with `-tags faultinject` as the real `strata-controller.service`, a signed repository served over ssh to localhost whose flake's `toplevel` is a tiny derivation (static busybox input). Full workflow (plan, protect, re-plan, dry-run, final check, start gate) to SUCCEEDED, `--wait` returning only once the root release is settled (`rootRelease: complete`, inputs unlinked, the release journaled after `TERMINAL`; also in `nixos-host-build-prod`); a controller killed after `TERMINAL` and before the release (startup recovery releases, once); the no-op path (SUCCEEDED `already-present`, output root, no build client); target epoch and generation; a nix-daemon restart during root registration (no `ROOT_CREATED`, unresolved intent, `refused-configuration`) and RS4; crashes after the final check and after the `NOOP` commit point; a controller kill during realisation (UNCERTAIN, D10 blocked); with a real daemon build keeping the resolve window busy, a controller shutdown during the window (`RESOLVE_INTERRUPTED`, `503 interrupted`, roots kept, still blocked); client disconnects after the logged acceptance: with a process in the controller's cgroup, the resolve continues to `RESOLVE_REFUSED` (B3, fail closed), and with the controller quiet, it continues to exactly one `RESOLUTION`, then `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`, admission open; retention and `recover-root`; nothing activated (needs KVM) |
| `nixos-host-build-prod` | The same file with `production = true` (stage 5b-8a): the actual production package (no `faultinject` tag), the same workflow without fault scenarios; the binaries report `faultInjection: false`; builds with `STRATA_FAULTPOINT` set (kill and pause) complete normally; a second node with the daemon attestation but without `hostBuild.enable` serves no host-build route (404) and the CLI names the option (needs KVM) |
| `nixos-eval-isolation` | NixOS VM test of the evaluation service's isolation (stage 5b-8a, R2): a probe as the actual `strata-controller-eval@` unit (only `ExecStart` replaced) reports its identity and tries every socket on the host, authorised requests to the controller's and the agent's APIs, and every `/proc/<pid>/root/run/strata` path; `/run/strata` must be hidden and no route reach them. Credentials: with a synthetic `httpsTokenFile` token, the controller reads its `LoadCredential` copy; the evaluator can't read or list it, nor the root-only source, nor find the token (or git's header form) in any file it can read under 1 MiB or in any visible process environment, with a positive control (a copy in the state directory is found) and two negative controls (the same user without the sandbox, and a namespaced unit without `PrivatePIDs`, both read it); the state directory is readable, not writable (needs KVM) |
| `reference-host` | Builds the reference host: the `host` template plus `nix/hosts/reference.nix` |
| `nixos-install-ext4` | x86_64 only. Formats an empty disk with the `ext4` layout, installs the reference host and boots it with UEFI firmware, twice (needs KVM) |
| `installer-system` | Builds the installer ISO's NixOS system (the image itself: `nix build .#iso`) |
| `nixos-installer` | x86_64 only. Boots the installer ISO (test variant) under UEFI with no outside network, checks `plan`, a refused confirmation, and `apply`; then boots the installed disk alone and checks services and that `/etc/nixos` reproduces the running system (needs KVM; the slowest check) |

Nix flakes only see files tracked by Git. Run `git add` on new files before
`nix flake check` or `nix build`, otherwise they are silently ignored.

## Conventions

- Go: standard library first; `context.Context` for cancellable operations;
  wrap errors with context; no global mutable state; structured logging via
  `log/slog`. Command entrypoints are thin `main` functions that delegate to
  testable code taking explicit `io.Writer`s.
- Tests: table-driven, cover failure paths, and never depend on production
  hardware or link-time values.
- Nix: formatted with `nixfmt`, linted with `statix` and `deadnix`.

## CI

`.github/workflows/ci.yml` runs `make nix-check-novm`, then format check,
lint, tests, race-detector tests and `make vulncheck` inside the development
shell. Two more workflows (ADR-0022):

- `codeql.yml`: CodeQL `security-extended` for Go and for the workflows, on
  pushes to `main`, pull requests and weekly. Results are under Security ->
  Code scanning.
- `govulncheck.yml`: weekly and on `main`, uploads govulncheck findings to
  code scanning.

Workflow actions are pinned to commit SHAs with the version in a comment;
Dependabot updates both. Run `make lint` after editing a workflow.

## Dependency updates

Dependabot (`.github/dependabot.yml`) opens pull requests for GitHub
Actions (weekly), flake inputs (monthly, one grouped pull request) and Go
modules (weekly). **A `flake.lock` update changes the kernel, Incus, ZFS,
QEMU and the Go toolchain: run `make vm-test` locally before merging it**,
as for any module change.

### Go vulnerabilities and the allow-list

`make vulncheck` fails when govulncheck finds a vulnerability in code
Strata calls. The Go toolchain comes from `flake.lock`, so a standard
library fix usually means merging (or making) a `flake.lock` update. If
nixpkgs does not have the fix yet, add the ID to `.govulncheck-allow`:

```text
GO-2026-6859 2026-12-31 why the impact is acceptable until the fix lands
```

The date is the last day the entry applies; after it, CI fails again. The
gate also prints entries that are no longer reported, so remove those.

### Repository settings

These are set in the GitHub UI (Settings -> Advanced Security), not in the
repository:

- Dependabot alerts and Dependabot security updates: on.
- Secret scanning and push protection: on.
- Private vulnerability reporting: on (see `SECURITY.md`).
- CodeQL **default setup: off**; `codeql.yml` is the advanced setup, and
  the two conflict.
- Optional: a ruleset on `main` requiring the `nix flake check`,
  `CodeQL (go)` and `CodeQL (actions)` checks.

**CI does not run the NixOS VM tests** (ADR-0016). It evaluates them, so a
broken test definition still fails CI, but it does not boot them. Run them
locally before you push a change to the Nix modules, the installer, the ISO
or the tests, and say in the pull request that they passed:

```sh
make vm-test       # or: make nix-check (everything)
```

## NixOS VM tests

VM tests live in `nix/tests/nixos/` and run as part of `nix flake check`
and `make vm-test`, locally only. They need KVM (`/dev/kvm` and the `kvm`/`nixos-test` Nix system features).
To debug one interactively:

```sh
nix build .#checks.x86_64-linux.nixos-agent.driverInteractive
./result/bin/nixos-test-driver   # then: start_all(), hv01.shell_interact()
```
