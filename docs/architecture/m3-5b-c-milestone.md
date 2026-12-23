# M3-5b-C: merge-ready host builds (milestone gates)

**Status: approved milestone, not started (2026-12-23).** This document
records:

- the owner's approval and decisions;
- the merge gates that follow from them;
- the O4 inspection, which is a proposal awaiting a decision.

It changes no acceptance status. Background and rationale are in the
[post-S8 review](post-s8-review-2026-12-23.md).

Authoritative records, unchanged:

- the [design addendum](host-build-design-addendum.md): §17 physical
  validation, §18 gates, §20 stages;
- the [S8/C criteria](host-build-s8-c-proposal.md) §6 inventory: 40
  passed, 1 excluded (S8-M13), 1 not applicable (C-E7), 0 unassigned;
- the [implementation notes](host-build-implementation-notes.md).

## 1. Owner decisions (2026-12-23)

1. **Milestone:** M3-5b-C, merge-ready host builds, is approved, subject
   to its documented merge gates.
2. **Concurrent GC:** a real test of the production concurrency path is
   required before merge. Spike evidence alone is insufficient.
3. **Physical power loss:** testing is deferred to M4 hardware
   validation. The existing VM hard-stop tests remain required, and the
   physical power-loss limitation must remain explicit.
4. **L5 and RS3:** VM-level tests are required before merge.
5. **O5:** secret-exclusion checks become an M5 API-entry requirement.
6. **O4:** remains open, pending inspection of its exact original
   criterion and evidence. It is not reclassified (§4 below is the
   inspection, for owner review).

These answer review decisions D-1 to D-4 and D-6. D-5 (preserving the
working tree in commits) is in progress as a separate owner-reviewed
commit plan.

## 2. Scope

**In scope:** bringing stage 5b-8 (addendum §20: 5b-8b, 5b-8c) to its
merge gates as amended by §1. Then merging `m3/host-build`, finalizing
ADR-0028, and making ARCHITECTURE.md consistent.

**Out of scope:**

- host activation, reboot orchestration and rollback implementation;
- the executor, approvals, the manifest and input fetching (M4);
- O1–O5;
- the Varlink limitation;
- arm64 and other kernels;
- physical power-loss testing (deferred to M4, decision 3).

## 3. Merge-gate checklist

Statuses: **PENDING** (not done), **EXISTING** (recorded evidence exists
and must be rerun on the merge candidate, gate 3.11), **DEFERRED** (owner
decision).

| # | Gate | Required evidence | Pass condition | Status |
|---|---|---|---|---|
| 3.1 | Lock-order checker (addendum §2.1, §18 G) | a unit-level checker over the production lock acquisitions (`syncMu`, `targetMu`, `hostMu`, `nixGate` shared and exclusive, `c.mu`, `jmu`), run by `make test`; **a negative mutation**: one production acquisition inverted, which the checker must catch, then restored and hash-verified | the checker passes on the production tree and fails on the mutant | PENDING |
| 3.2 | Window exclusion (§18 G) | a test that the realization window's exclusive `nixGate` hold excludes rows 1–8 on the production path | it passes, with a mutation caught | PENDING (unit gate-level test exists: `internal/nixexec/ops_test.go`) |
| 3.3 | L5 VM test (§18 L1–L5, S3) | a VM case in `nixos-lock-observation`: the lock inode is replaced between `statx` and `/proc/locks` | "repeat, then not established", never established on the replaced inode | PENDING (fixture only today) |
| 3.4 | RS3 VM test (§18 RS, addendum §11.5.2) | a VM case for RS3 through the production controller or `hostroots` path | the §11.5.2 RS3 outcome, with the journal and roots as specified | PENDING (unit only today) |
| 3.5 | Concurrent GC on the production path (§18 S2, K6) | a VM test in which a real `nix-store --gc` (or `--delete`) runs concurrently with the production registration, publication and release at the §11.4 synchronization points, through the production code. Fault points may only be used to hold a point open, not to replace the code under test | roots protect what they name at every point; nothing unrooted is relied on; no root is lost; the outcomes match §11.4 | PENDING (spike only: VR §3, K6) |
| 3.6 | Hardware procedure (§17) | a section in `docs/installation/hardware-validation.md` for P1 (a), P1 (b) and P5 (and P3), with commands, what to record and redaction of environment values | reviewed before the run | PENDING |
| 3.7 | P1 on hv-02 (§17; merge-time hard gate) | (a) store mount and `L(o)` association during a controlled build; (b) the `/proc/locks` census, idle and under normal operation, at several times | recorded separately from VM results, with machine, kernel and date | PENDING |
| 3.8 | D13 decision (§19) | owner decision from P1 (b) | D13 confirmed, or re-decided with a recorded design change; the merge stays blocked until then | PENDING (depends on 3.7) |
| 3.9 | P5 on hv-02 (§17) | nix-daemon environment variable names (values redacted), and whether `HOME`/`XDG_*` are present | the allowlist (§10.2) is confirmed or extended with evidence | PENDING |
| 3.10 | Existing required validation | uncached `go clean -testcache && make fmt-check lint test test-race`; `make nix-check-novm`; the existing 5b VM suites (`nixos-host-roots`, `nixos-host-plan`, `nixos-host-exec`, `nixos-host-build`, `nixos-host-build-prod`, `nixos-host-boot`, `nixos-lock-observation`, `nixos-eval-isolation`, `nixos-nix-attest`), including the VM hard-stop tests (JD, N45, S8) | all pass | EXISTING (on earlier trees; rerun in 3.11) |
| 3.11 | Exact merge-commit validation | 3.10 plus 3.1–3.5, run on **the exact commit to be merged**, one VM suite at a time from `path:$PWD`. Each run reported as executed (not cached), with its derivation path and exit status | all pass on that commit; any later change to the commit voids this gate | PENDING |
| 3.12 | §18 reconciliation | every §18 row current; S5, S8 and C rows updated to the recorded statuses; no status raised without cited evidence | no stale row; S8 still reads 40/1/1/0 unless new evidence changes it | PENDING |
| 3.13 | ADR-0028 and ARCHITECTURE.md | ADR-0028 Accepted; ARCHITECTURE.md's header, status table, M3 plan and M3 status agree (today the header and M3 plan say slice 5 is "planned") | consistent text; reviewed | PENDING |
| 3.14 | Physical power loss | — | the limitation stays explicit in §18 (JD, N45), the implementation notes and host-lifecycle.md; it is carried to M4 hardware validation | **DEFERRED to M4** (decision 3); VM hard stops remain required (3.10) |
| 3.15 | Merge | the owner merges the PR | `main` builds | PENDING |

Each new test (3.1–3.5) states which production binaries and code paths
it exercises, and carries at least one mutation or negative control,
following earlier increments' practice.

## 4. O4 inspection (proposal for owner review; not decided)

### 4.1 Original criterion

O4 is the S5 closure campaign's item "a VM test for the missing
executable" (additional; [S8/C criteria](host-build-s8-c-proposal.md)
§4). It belongs to matrix row **V02**:

> V02 | VR §6 row "Missing executable" (`ExecStartPre … status=203,
> ignore_errors=yes`; daemon active) | **supporting** | not applicable as
> a mandatory case: the NixOS module supplies a store-path executable;
> producer-failure safety is V03's

The source is the pre-implementation spike
([verification report](host-build-preimplementation-verification.md) §6).
Its prototype deliberately added an always-missing
`ExecStartPre=-/run/spike/does-not-exist` next to a shell producer. It
observed exit status 203 with `ignore_errors=yes` and the daemon active.
It recorded **no controller verdict** ("—"). The case showed that a
missing producer can't stop nix-daemon. It was not a reader requirement.

### 4.2 The implementation

`nix/modules/gitops/nix-attest.nix` runs the producer as
`ExecStartPost = [ "-${produce}" ]` and `ExecStopPost = [ "-${produce}
--invalidate" ]`, with `Type = "exec"`. `produce` interpolates
`lib.getExe' cfg.package "strata-host"`, a Nix store path.

- **Can the executable be missing?** Only outside the module's control.
  The interpolated store path is a dependency of the generated unit and
  so part of the system closure; GC can't collect it while the system is
  current. Only store corruption, manual deletion or an unsupported
  configuration could remove it.
- **What would happen?** The `-` prefix means a failed `ExecStartPost`
  is recorded and ignored: the daemon stays active, as the spike
  showed for `ExecStartPre`. Nothing is published, and the reader
  refuses ("no attestation"), the state **V03** produces and tests
  (mandatory, PASS, VM). A missing invalidator at stop could leave an
  earlier document in place. The reader refuses it as from another
  invocation: **V06** (mandatory, PASS, VM, with R5 control 1), and V07
  for the ordinary stop path.

### 4.3 Assessment

- **Is the original condition reachable?** Not through the module; only
  by store damage or out-of-band changes.
- **Would its consequence be unsafe?** No. Its states (nothing
  published; a stale document) are covered by mandatory rows V03 and V06,
  which passed in VMs and fail closed.
- **What is not evidenced?**
  - Exit status 203 specifically, in the implemented `ExecStartPost`
    position. VM evidence exists only for exit 1 (V03) and for the
    spike's `ExecStartPre`.
  - That systemd's `-` prefix treats 203 like any other failure is
    systemd's documented behaviour ([S]), shown at [D] level for
    `ExecStartPre` only.

### 4.4 Proposed dispositions (owner to choose)

- **(a) NOT APPLICABLE**, with the reason: "The missing-executable
  condition is not reachable through the NixOS module (the producer is
  a store path in the system closure); its possible consequences are
  covered by V03 and V06, which passed." This would keep V02's history
  and the original spike record, and mark O4 not applicable, not passed.
  Residual: the 203-in-`ExecStartPost` behaviour stays [S]/[D].
- **(b) Keep it open as an additional item** (the status quo), with no
  milestone obligation.
- **(c) Close it by test:** a VM case in `nixos-nix-attest` in which a
  test-only node overrides the drop-in to name a non-existent executable.
  It would assert the daemon stays active, nothing is published and the
  reader refuses. It needs no production change. It would evidence the
  residual directly. Its cost is one VM subtest.

No disposition is recorded until the owner decides. O4 is not part of
M3-5b-C's gates.

## 5. Hardware access and dependencies

- **hv-02** (GMKtec M6 Ultra, AMD Ryzen 5 7640HS; ext4 system disk) with:
  - kernel 6.18.64 x86_64, the only kernel N35 accepts. Its kernel is
    not recorded in the hardware-validation results and must be checked
    before the run; another kernel makes T4 "not established", by
    design;
  - root access for the P1 census and P5, run by an operator outside
    Strata;
  - a test host flake with `strata.gitops.hostBuild.enable = true`;
  - a branch build of the merge candidate deployed by hand
    (`nixos-rebuild`), as host deployment is M4.
- A real NixOS system closure to build for P3 and the smoke build.
- Owner availability for the D13 decision (3.8) and the merge (3.15).
- The preserved working tree (D-5) is committed and pushed before new
  milestone code is written.
