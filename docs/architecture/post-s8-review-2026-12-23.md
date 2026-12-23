# Post-S8 engineering review and next-milestone proposal (2026-12-23)

**Status: review and proposal. Nothing in this document is implemented
by it, approves anything, or changes an acceptance status.** It inspects
the repository after S8 accounting was reconciled, and recommends the
next milestone for the owner to decide.

Authoritative records are unchanged. This review cites them and does not
replace them:

- [ARCHITECTURE.md](../../ARCHITECTURE.md): roadmap, ADRs and current
  status.
- [Host lifecycle design](host-lifecycle.md).
- [Host-build design addendum](host-build-design-addendum.md): its §18
  gates and §20 stages.
- [S8/C criteria](host-build-s8-c-proposal.md): its §6 is the S8
  inventory.
- [Implementation notes](host-build-implementation-notes.md).

**S8 accounting, as recorded and unchanged here:** 40 passed; 1 excluded
by design (S8-M13); 1 not applicable (C-E7, owner decision 2026-12-23);
0 unassigned; 42 rows. S5 ACCEPTED (2026-12-23); R1–R5 passed; C-E1–C-E6
passed; O1–O5 open and non-mandatory. The Varlink limitation under pinned
systemd 262 remains documented.

## Contents

1. [Method and repository baseline](#1-method-and-repository-baseline)
2. [Implementation state](#2-implementation-state)
3. [Outstanding investigations: O1–O5 and Varlink](#3-outstanding-investigations-o1o5-and-varlink)
4. [Critical gaps, ranked](#4-critical-gaps-ranked)
5. [Proposed milestone: M3 slice 5b closure](#5-proposed-milestone-m3-slice-5b-closure)
6. [Challenge](#6-challenge)
7. [Decisions needed from the owner](#7-decisions-needed-from-the-owner)
8. [What follows](#8-what-follows)

## 1. Method and repository baseline

### How the review was done

The review was done by inspection only:

- No Go test, Nix build or VM test was run for it.
- Statements labelled *verified* were checked against the source tree on
  2026-12-23.
- Statements labelled *recorded* come from the documents above, and were
  not re-executed.

### Baseline

| Item | Value (2026-12-23) |
|---|---|
| Branch | `m3/host-build` |
| HEAD | `3dd0279` (fix(buildctl): serialize root recovery with retention) |
| Commits ahead of `main` | 6 |
| Commits ahead of `origin/m3/host-build` | 3 (`3aceb7d`, `c9ca94a`, `3dd0279`; `origin/m3/host-build` is `4bba583`) |
| Staged | nothing |
| Working tree | 93 entries: 46 modified tracked files, 47 untracked paths |
| Uncommitted volume | about 14,800 inserted lines in tracked files (`git diff --stat HEAD`), plus about 14,200 lines in untracked files |
| Active builds or tests | none found |

The uncommitted work includes, among other things:

- every R-S slice (journal commit point, head repair, failed-append
  cleanup);
- the S8 increments after the last commit, the S5 closure campaign, the
  C-E reclassification, and their tests: for example
  `internal/buildctl/{r10,r11,r12,ce5,ce6,owner,adopt,cleanup}_test.go`
  and `internal/buildctl/owner.go`.

Section 4 ranks this as gap 1.

## 2. Implementation state

Legend:

- **IT:** implemented and tested.
- **IV:** implemented, validation incomplete.
- **P:** partial.
- **PL:** planned, not implemented.
- **D:** deliberately deferred.
- **B:** blocked by a decision.

Evidence is *verified* (source checked) or *recorded* (documents).

### 2.1 Host lifecycle

| Area | State | Evidence and qualification |
|---|---|---|
| Host configuration evaluation (5a) | **IT**, merged, hardware-validated | *Recorded:* ADR-0028 note 5a; hv-02 measurement. *Verified:* `internal/hostcli` `status`, `evaluate` |
| Build planning, dry-run and realization (5b-1 to 5b-8a) | **IV**: implemented on an unmerged branch | *Verified:* `internal/{hostbuild,hostplan,hostexec,nixexec,buildctl}`, CLI `build/history/show/resolve/recover-root` (`internal/hostcli/builds.go:164`). *Recorded:* §18 rows S1, S4, S6, X6, X7, X8, PL PASS (VM). Merge gates 5b-8b (partial) and 5b-8c (not started) are open |
| Build provenance and attestation | **IV** | *Recorded:* S5 ACCEPTED (26/26 mandatory rows, VM and unit); N48 evaluation provenance PASS. P5 (the hv-02 daemon environment) is still pending |
| Root registration and retention | **IV** | *Recorded:* S2, RC, RS, TL, N45 PASS at unit and VM level. Gaps: concurrent GC at the §11.4 synchronization points has spike evidence only; RS3 is unit only; physical power loss is pending |
| Durable journal and crash recovery | **IV** | *Recorded:* J, JD (process kill and hard VM stop), R-S slices 1–5b, S8 40/42. Not tested: physical power loss. Hard VM stops keep the guarantees of the virtual disk, not of a real device |
| Approval and admission | **P** | Build admission (D10, AD1–AD6) is **IT** (unit + VM). Host-deployment approvals (ADR-0030: approval socket, digests, TTL, invalidation) are **PL** |
| Activation and reboot | **PL** | *Verified:* no non-test Go file calls `switch-to-configuration` or writes the system profile. `strata-host` has only `incus-setup` (`cmd/strata-host/main.go`). ADR-0031 is Proposed |
| Generation tracking and health verification | **PL** | Builds record `outPath` and drift against `/run/current-system` (5a). There is no deployment record, health verification or generation history |
| Rollback and recovery boundaries | **PL** (designed) | host-lifecycle.md §8–§10 and ADR-0031. Nothing is implemented |
| Host manifest, `configurationRevision`, input fetching | **PL** | *Verified:* no `host.strata.dev` or `configurationRevision` in Nix or Go sources (ADR-0029 Proposed) |
| Privileged executor | **PL** | ADR-0030 Proposed. `strata-host exec` does not exist |

### 2.2 Workload control plane

| Area | State | Evidence and qualification |
|---|---|---|
| IR and validation | **IT** (VMs only), hardware-validated | ADR-0023; `internal/ir` |
| Desired vs actual, planning, approval | **IT** (VMs only) | ADR-0024 and ADR-0026; `internal/planner`, `internal/reconciler` |
| Reconciliation and drift | **IT** (VMs only) | Drift reported by the agent. The power state is not declared (M3 limitation) |
| Inventory and scheduling | **D** | Single node. Scheduling is M6 |
| Incus integration | **IT** for VMs | `internal/incus`; restricted project and identity (ADR-0017); M2 hardware acceptance |
| Persistent workload storage | **P** | Pools on dedicated disks (ADR-0018). Volume management is **PL** (M4); kept data volumes block a same-name VM |
| Node agent security boundary | **IT** | ADR-0007, ADR-0017, ADR-0020. The agent is unprivileged, uses a restricted Incus identity and a local API |
| Workload continuity without the controller | **IT** by construction | Incus runs the instances; the controller is a client. *Recorded* in M3 hardware validation (state kept across a reboot) |
| System and OCI containers | **PL** (M4) | — |

### 2.3 Platform and operational readiness

| Area | State | Evidence and qualification |
|---|---|---|
| Installation | **IT**, hardware-validated (Intel TS140, AMD GMKtec M6 Ultra) | ADR-0009, ADR-0014 |
| Upgrade path | **P** | Hosts are updated by hand with `nixos-rebuild` (the "host changes" section of gitops.md). Strata deployment is M4 |
| Hardware discovery | **IT** (experimental) | ADR-0008 |
| Host storage and networking | **IT** (experimental) | ADR-0011, ADR-0018, ADR-0019. NAT, routed networks and bonds are **PL** |
| Secrets and credentials | **P** | Git credentials by file and evaluator credential isolation (VM). SOPS/age integration is not implemented |
| Authentication and authorization | **P** | Local uid and peer credentials, plus operator groups. Accounts and RBAC are **PL** (M5) |
| API and dashboard | **PL** | *Verified:* `cmd/strata-api` only reports build information; there is no `web/` directory |
| Audit and observability | **P** | Build and deployment records, audit fields, node exporter. Loki and Grafana are not integrated |
| Backup and recovery | **PL** (M7) | — |
| Documentation and operator workflows | **IV** | Operator documentation for builds exists (`docs/administration/host-deployment.md`). ARCHITECTURE.md's header and M3 plan still call slice 5b "planned", which contradicts its own status table (§4, gap 7). The addendum §18 matrix is stale and says so |

## 3. Outstanding investigations: O1–O5 and Varlink

Sources:

- the definitions are in the S8/C criteria §4, "Closure campaign";
- the qualifications are in "R1 result" and the evidence index;
- the Varlink item is in §4, "R2 follow-up" and "Owner decision on R2
  criterion 6".

| Item | Origin | Still relevant | Safety boundary | Mandatory for a future milestone | Closable now | Recommendation |
|---|---|---|---|---|---|---|
| O1: Go-producer publication concurrency in a VM | V09 passed at unit and source level only | yes, weakly | attestation integrity (torn read). The mandatory row is already covered by the reader's refusal of partial documents | no | no: it needs a VM run | keep open; take it up when `nixos-nix-attest` next changes |
| O2: a daemon restart racing a read | N07 is explicitly sequential | yes | attestation freshness. The reader's stale-invocation check bounds it | no for 5b. Re-examine before ADR-0030's executor relies on the attestation | no | keep open; record it as an input to the executor's design |
| O3: a real producer kill during publication | V04 used a planted temporary file | yes, weakly | none new: the planted-file case is the same state | no | no | keep open; low value |
| O4: a VM test for the missing executable | V02 is supporting; the module always supplies a store path | marginal | none | no | possibly, by owner decision: the configuration is unreachable through the module | offer it to the owner as "not applicable", in the same way as C-E7. Do not create a test only to close it |
| O5: secret checks for the API and controller logs | A11 covered the attestation, journal and reader | **yes** | secret leakage, a security boundary | no for 5b. **Should be mandatory before M5** exposes an API server | no | promote to a requirement of the M5 entry criteria, not of the next milestone |
| Varlink negative control (R2 criterion 6) | systemd 262 sends `manage-units` to polkit without the unit or verb, for `SetProperties` and `EnqueueMarkedJobs` | yes | the controller's systemd authority. The positive denials (V12's five attempts) passed; only the negative control cannot be built | no | no: limited by systemd | keep documented. Re-check on every systemd update (ADR-0002's nixpkgs pin). Never grant polkit rules to close it |

None of these items blocks the recommended milestone, and none is
promoted here.

## 4. Critical gaps, ranked

The gaps are ranked by the brief's priorities: data safety first, then
host safety, then security, correctness, visibility and features.

1. **About 29,000 lines of unpushed work, most of it uncommitted
   (data safety, project level).** The S8, S5 and R-S evidence and
   their tests exist only in one working tree, and 3 commits are
   unpushed. A disk or tree mishap would lose the basis of the 40/42
   accounting. This is not a product defect, but it is the largest data
   risk the review found. Committing and pushing is the owner's action,
   on request.
2. **The 5b merge gates are open, so ADR-0028 stays Proposed (host
   safety and correctness).** The gate status is recorded in the
   addendum §18 and §20:
   - 5b-8c (hv-02) has not started. It covers P1, a **merge-time hard
     gate** on which D13 depends, and P5.
   - 5b-8b items not yet passed:
     - G: no lock-order checker exists in the source tree (verified: no
       such test exists). The gate's window-exclusion test is unit level
       only.
     - S3 L5: fixture only.
     - S2: the concurrent-GC gap.
     - RS3: unit only.
     - S7 P3: the hardware measurement is pending, and the VM measurement
       used a tiny derivation, not a NixOS system.
   - The §18 matrix itself is stale (its S5, S8 and C rows).
3. **No procedure exists for P1 and P5 (host safety, verifiability).**
   `docs/installation/hardware-validation.md` has no 5b section. The
   hardware gate can't be executed reproducibly until one is written.
4. **Physical power loss is not evidenced (data safety).** The JD and
   N45 rows have VM hard stops only; their gate column reads "merge (S8,
   P-hardware)". An owner decision is needed on whether this blocks the
   merge or is deferred, because P4 (S8 reboot cases on hardware) is
   already optional.
5. **D13 depends on P1 (b) (correctness).** If hv-02's `/proc/locks`
   census doesn't support the missing-lock rule, the design changes. That
   is the largest uncertainty of the next milestone (§5.10).
6. **Host deployment does not exist (a feature gap, not a defect).** This
   covers the manifest, fetching, the executor, approvals, activation,
   health verification and rollback (M4 slices 1–5). It is **premature**
   until gaps 1–5 are closed:
   - the executor's GC retention and provenance are designed to build on
     the build slice;
   - the build slice is not merged or hardware-validated;
   - activation also needs ADR-0029 and ADR-0030, neither implemented.
7. **The architecture status is inconsistent (operator visibility).**
   ARCHITECTURE.md's header and M3 plan say slice 5 is "planned", and
   the host lifecycle architecture "not implemented". Its own status
   table says 5b is "Implemented, not merged".

Not a gap: the workload plane's M2 and M3 scope is merged and
hardware-validated. Containers and volumes (M4) are features, not
safety gaps.

**Defects found by this review:** none in the product code. Items 1, 3
and 7 are process and documentation defects.

## 5. Proposed milestone: M3 slice 5b closure

### 5.1 Name and objective

**M3-5b-C: merge-ready host builds.** Bring the host build slice on
`m3/host-build` to its own declared merge gates, the addendum §18 and
§20 stages 5b-8b and 5b-8c. Then merge it, and finalize ADR-0028
without widening its scope. The outcome is one verifiable capability:
*a NixOS host configuration from Git is built, rooted, recorded and
recoverable, on merged code, validated in VMs and on hv-02, with no
activation.*

### 5.2 Why this comes first

- It is CLAUDE.md's M3 acceptance ("host configurations can be evaluated
  and built independently of activation"). M3 is not complete for its
  v0.3.0 scope until it is merged.
- M4 activation builds on it. The executor's GC retention, the target
  `outPath` and the build records presuppose a merged, validated build
  path (ADR-0028's consequences; ADR-0030 retention).
- It reduces the largest data risk (gap 1) and the largest design
  uncertainty (D13 and P1) before more code is layered on them.
- It is bounded. Almost all of the code exists; what remains is evidence,
  two small tests, a hardware procedure, a hardware run and
  documentation.

### 5.3 Repository areas likely to change

- `docs/architecture/host-build-design-addendum.md`: §18 reconciliation,
  §19 D13 outcome, §17 P-rows.
- `docs/architecture/host-build-implementation-notes.md`: new increment
  records.
- `docs/installation/hardware-validation.md`: a new 5b section (P1, P5,
  P3).
- `ARCHITECTURE.md`: status, M3 plan and status, ADR-0028 status.
- `docs/administration/host-deployment.md`: remove "not yet merged".
- Tests only:
  - a lock-order checker (unit) in `internal/nixexec` and
    `internal/hostexec`, or in a new test-only helper;
  - an L5 VM case in `nix/tests/nixos/lock-observation.nix`;
  - an RS3 VM case in `nix/tests/nixos/host-roots.nix`;
  - optionally, a concurrent-GC VM case.
- Production code **only** if a test or the hardware run finds a defect,
  each as a separately justified fix.

### 5.4 Prerequisites

- The owner commits and pushes the current working tree in reviewable
  units (gap 1). This is a prerequisite and not part of the milestone's
  engineering, because commits are the owner's call.
- Access to hv-02, with the build enabled (`strata.gitops.hostBuild.enable`)
  on a test configuration.
- Owner decisions D-1 to D-4 (§7).

### 5.5 Scope

1. Reconcile §18: every row current, with S5 ACCEPTED, S8 at 40/42 (as
   accounted), and C updated (C-E1 to C-E6 and C-E8 passed, C-E7 not
   applicable). No status is raised without cited evidence.
2. G: a lock-order checker that covers `nixGate` and `jmu` (§2.1),
   exercised on the production lock paths, with a mutation control. Also
   the window-exclusion test at the level the gate requires.
3. S3 L5: a VM case in which the lock inode is replaced between `statx`
   and `/proc/locks`, giving "repeat, then not established". RS3 at VM
   level.
4. S2 concurrent GC: either an implementation-level VM test of GC at the
   §11.4 synchronization points, or an owner-recorded deferral with its
   risk stated (D-2).
5. Write the hardware procedure for P1 (a) and (b), P5 and P3, then
   execute it on hv-02 and record the results separately from the VM
   results. Decide D13 from P1 (b).
6. Finalize ADR-0028 (Accepted). Update ARCHITECTURE.md's status, M3
   plan and M3 status consistently. Open the PR; the owner merges it.

### 5.6 Non-goals

- Any activation, reboot, rollback, executor, approval socket, manifest
  or input fetching (M4).
- O1–O5 and the Varlink limitation (§3), except recording O2 and O5 as
  inputs to later milestones.
- arm64, and kernels other than 6.18.64 (N35 stays as accepted).
- P2, unless the S1 VM route is rejected; P4 (optional).
- New API surface, or a PostgreSQL or REST server.
- Changes to S8 or S5 acceptance statuses or criteria.
- Any widening of controller privileges, polkit rules or sandboxing.

### 5.7 Invariants

- A build never activates, never writes the system profile or the boot
  loader, and never runs as root. The controller stays unprivileged and
  outside `trusted-users`.
- No production test hooks. Fault injection stays behind its build tag,
  and the production package reports and ignores it (X8).
- An UNCERTAIN build blocks admission until resolved from evidence
  (D10). A build failure leaves the running system unchanged.
- GC roots are released only after `TERMINAL` and in a durable order
  (N45). Retention never removes the roots of an unresolved record.
- VM results are never reported as hardware validation. Hardware results
  are recorded separately, with machine, kernel and date.

### 5.8 Tests

- **Unit:**
  - the lock-order checker, with a mutation that inverts one acquisition
    and must be caught;
  - window exclusion;
  - `go clean -testcache && make fmt-check lint test test-race`, with 0
    cached runs.
- **VM:**
  - L5 (`nixos-lock-observation`);
  - RS3 (`nixos-host-roots`);
  - the optional concurrent-GC case;
  - a final run of the 5b suite on the merge candidate, one at a time
    from `path:$PWD`: `nixos-host-roots`, `nixos-host-plan`,
    `nixos-host-exec`, `nixos-host-build`, `nixos-host-build-prod`,
    `nixos-host-boot`, `nixos-lock-observation`, `nixos-eval-isolation`
    and `nixos-nix-attest`;
  - `nix flake check path:$PWD`.
- **Production paths:** every new VM case drives the production
  controller, or `tools/execprobe` only where the existing suites already
  do. Each case states which binaries it runs.

### 5.9 Physical hardware (hv-02)

| Check | What to record | Pass condition |
|---|---|---|
| P1 (a) | During a controlled build: the store mount (`statx` mount ID, `mountinfo` `maj:min`, filesystem type), `L(o)`'s `stx_ino` and `stx_dev`, the matching `/proc/locks` entry, and whether `stx_dev` equals the mount device | the association holds, as in the VM (§8, K7) |
| P1 (b) | A census with nix-daemon idle and during normal operation, at several times: the size and entry count of `/proc/locks`, and every entry on the store device | D13's premises hold (a lock-free store device and a sub-page `/proc/locks` regularly attainable), or the deviation is recorded and D13 is re-decided |
| P5 | nix-daemon environment variable names (values redacted), and whether `HOME` and `XDG_*` are present | the allowlist (§10.2) is confirmed, or extended with evidence |
| P3 / S7 | the build duration, memory peak, store growth and root count of a **real NixOS system** build, and the window and resolve durations | recorded; within D9 (120 s window, 600 s resolve) |
| Smoke | one real host-configuration build through the production package, then `show`, `history` and a restart of the controller | SUCCEEDED, rooted, recorded, unchanged after the restart, no activation (`/run/current-system` unchanged) |

### 5.10 Acceptance criteria

The milestone is complete only when all of these hold:

1. Every §18 row with gate "merge" is PASS, or carries a dated,
   owner-recorded deferral naming its risk. No row is stale.
2. P1 (a), P1 (b) and P5 are executed on hv-02 and recorded in
   hardware-validation.md. D13 is decided from P1 (b).
3. The lock-order checker exists, runs in `make test`, and catches its
   mutation. L5 and RS3 pass in VMs.
4. The full 5b VM suite and `nix flake check` pass on the exact merge
   candidate commit. Each run is reported as executed, not cached, with
   the derivation path.
5. ADR-0028 is Accepted. ARCHITECTURE.md's header, status table, M3 plan
   and M3 status agree. The S8 inventory still reads 40/1/1/0.
6. The branch is merged by the owner, and `main` builds.

### 5.11 Risks and rollback

| Risk | Effect | Mitigation and rollback |
|---|---|---|
| P1 (b) contradicts D13 on hv-02 | design change, more effort; T4 fails closed (UNCERTAIN), never unsafe | record it, keep the merge blocked, and propose a D13 revision as a separate owner decision |
| A new test finds a defect | a code fix, and a rerun of the affected suites | fix with a regression test and a mutation, per earlier practice |
| hv-02 unavailable | 5b-8c stalls | everything else proceeds. The merge waits; it is not reported as complete |
| A merge conflict with `main` | rework | low: on 2026-12-23 the local `main` and `origin/main` had no commits that the branch lacks (not fetched for this review) |
| Rollback | the feature stays off by default (`strata.gitops.hostBuild.enable = false`) | reverting the merge restores 5a behaviour, and no host state depends on 5b |

### 5.12 Estimated effort

About **2–4 engineering weeks**, plus the owner's review time:

| Work | Estimate |
|---|---|
| §18 reconciliation and documentation | 2–3 days |
| Lock-order checker and window exclusion | 2–4 days |
| L5 and RS3 VM cases | 3–5 days |
| Optional concurrent GC | 3–5 days |
| Hardware procedure and run | 3–5 days |
| Final suite and PR | 2–3 days |

Uncertainty:

- **P1 (b):** if D13 fails on hv-02, add 1–3 weeks for a design
  revision.
- **The concurrent-GC test** may need new fault points.
- **Each VM run** takes minutes to tens of minutes.

## 6. Challenge

| Question | Answer |
|---|---|
| Does it depend on an unproven assumption? | Yes: D13's premises on hv-02. The milestone *tests* that assumption instead of building on it, and fails closed if it is false |
| Does it duplicate NixOS or Incus? | No. Builds go through nix-daemon; no activation or instance logic is added |
| Does it create a new privileged boundary? | No. The controller stays unprivileged; the hardware procedure is run by an operator as root, outside Strata |
| Is it safe after a controller or host failure? | The build path's recovery is what S8 accepted (40/42). Physical power loss is the remaining unknown (D-3) |
| Do tests exercise production paths? | The S1, X8 and S8 runs use the production controller and package. The new cases must state their binaries (§5.8). The lock-order checker must instrument the real locks, not copies |
| Does it need hardware evidence? | Yes: P1 and P5 are defined as hardware gates, and a VM cannot give them |
| Are the criteria measurable and resistant to false positives? | Each criterion names a run, a record or a mutation that must be caught. "Owner-recorded deferral" is explicit, so a deferral can't be read as a pass |
| Is it the smallest useful step? | It is the smallest step that makes host builds a *merged* capability. Smaller alternatives (only committing, or only reconciling §18) leave ADR-0028 Proposed and the hardware gate open. Larger alternatives (starting M4) stack root-level code on an unmerged, hardware-unvalidated base |

The alternative considered and rejected was to start M4 slice 1 (the
manifest, `configurationRevision`, input fetching and the host planner).
It is read-only and unprivileged, so it could in principle run in
parallel. It is rejected as the *next* milestone because:

- it would land on top of an unmerged branch, compounding gap 1;
- its planner would consume build outputs whose hardware behaviour (P1)
  is unknown.

It is the natural successor (§8).

## 7. Decisions needed from the owner

*Decided 2026-12-23:* M3-5b-C is approved. Concurrent GC needs a real
production-path test. Physical power loss is deferred to M4 hardware
validation. L5 and RS3 need VM tests. O5 is an M5 API-entry requirement.
O4 stays open pending inspection. The decisions and the resulting gates
are in [M3-5b-C milestone gates](m3-5b-c-milestone.md). The list below
is kept as originally proposed.

- **D-1:** approve M3-5b-C as the next milestone, or name another.
- **D-2:** S2 concurrent GC: require an implementation-level test, or
  defer it with its risk recorded. The spike evidence exists (VR §3,
  K6).
- **D-3:** physical power loss (JD and N45): a merge gate, or deferred to
  M4's hardware validation, where the executor's journal needs the same
  evidence.
- **D-4:** whether RS3 at VM level and L5 are required for the merge, or
  stay unit and fixture level, as the gate column currently implies.
- **D-5 (independent of the milestone):** commit and push the current
  working tree. This is gap 1, and it is recommended before any further
  work.
- **D-6 (optional):** O4 as "not applicable"; O5 as an entry criterion
  for M5.

## 8. What follows

This section is a sketch, not a commitment.

After M3-5b-C, the order in ARCHITECTURE.md's M4 plan holds:

1. **M4 slice 1:** the manifest, `configurationRevision`,
   `strata-host-fetch` and the static host planner (ADR-0029). It is
   read-only.
2. **M4 slice 2:** `strata-host exec` and approvals (ADR-0030). This is
   the first new root boundary. O2 is an input to its attestation reuse.
3. **M4 slices 3–4:** activation with the revert timer, health
   verification, reboot and boot recovery (ADR-0031). Each is
   hardware-validated on hv-02 before it is described as automatic.
4. **Then** volumes, LVM-thin and ZFS, and containers.

Activation is not proposed before the executor and approvals exist. The
build slice's acceptance does not imply that deployment is safe.
