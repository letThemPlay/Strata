# PR 5b design addendum: host builds (revision 15)

**Status: design, not implemented.** This addendum details M3 slice 5b, the
host build stage of [host-lifecycle.md](host-lifecycle.md) (ADR-0027
accepted; ADR-0028 proposed, finalized when PR 5b is implemented). Nothing
here exists until ARCHITECTURE.md lists it as Implemented. Revisions 1–9 were
reviewed in the development conversation; revisions 10–12 were the first
written texts; revision 13 applies the revision 12 review (C1, C2, I1–I6);
revision 14 corrects D10 admission control from the revision 13 review;
revision 15 records the K5 and K7 acceptance and corrects the GC-root
interruption rules from the K6 findings (the K6 correction is accepted as a
design, not implementation-verified). Spike evidence is recorded in
[host-build-preimplementation-verification.md](host-build-preimplementation-verification.md)
(spikes of 2026-11-26, 2026-11-27 and 2026-11-28); sections 1–14 of that
report describe revision 12 and earlier, and its section numbers refer to
its own text.

**Evidence labels.** **[C]** pinned source, file:line (Nix 2.35.6,
`/nix/store/zqzyaq01d4paz8gp3xnlzldwmagc33qq-source`, paths below relative to
its `src/`; nixpkgs `2786a2a7`,
`/nix/store/qbr8hmkwvspln5nbs1qch660cfba6a1z-source`, which provides systemd
262). **[D]** demonstrated in a disposable spike VM (pinned nixpkgs, kernel
6.18.64, systemd 262, Nix 2.35.6 daemon), as cited. **[P]** physical
validation on hv-02, outstanding. **[I]** implementation-level test, still
required. **[S]** otherwise unverified (kernel and systemd behaviour without
local pinned source is at most [D]). A passing spike is **not** evidence that
the implementation passes its merge gate, and a design correction is not
evidence that anything works.

**Kinds of statement.** *Design requirements* use "must" and are what the
implementation is reviewed against. *Implementation requirements* are marked
[I] and name the test that proves them. *Verified evidence* carries [C] or
[D]. *Outstanding gates* are listed in §18 with status PENDING.

## Change log from revision 14

Documentation only; no spike was run for this revision and no test it names
has been implemented (every new test is PENDING).

1. **K5 accepted (§5.3, §18).** The registration allowlist is fixed from VR
   §17: exactly one start each of activity types 0, 102, 103 and 104, parent
   0, no fields, each stopped, no `result` record, no `msg` record on
   success; anything else fails closed. Guard 6 pins the contract to Nix
   2.35.6 **and** the resolved client binary. Guard 7 (new) makes the
   §11.4 overwrite pre-check explicit, because Nix replaces an existing
   link to another store path (VR §17, K5 case G). The production allowlist
   is populated only in 5b-4.
2. **K7 accepted (§8, §18).** The lexical lock path and the
   mount-`maj:min` association are confirmed in the VM ([D] VR §17);
   matching by `st_dev` would have missed every held lock. Fixture tests
   and P1 remain required.
3. **K6 correction, design accepted in principle (§11.3–11.5.2, §11.7,
   §12.2, §12.4, §15, §18, §21).** (a) A durable `ROOT_INTENT` without `ROOT_CREATED` is
   an incomplete registration, never proof of a root; startup validates
   and, where safe, re-registers it (§11.5.1). §11.5 row 3 no longer claims
   that a correct link to an invalid path is only possible after root
   deletes the path. (b) Nix's temporary links left by a registration
   interrupted before its `rename` are cleaned up only when attributable to
   the build (§11.7); the per-build directory is never assumed empty and
   never deleted recursively; root release and temporary-link cleanup are
   reported separately. (c) `V` reads stdout only, and `--query --roots` is
   not a side-effect-free observation (§11.2, §11.3). (d) GC sync point 1
   is fail-closed: the registration fails without a link (§11.4).
   (e) **Final clarification (§11.5.2, §9.4, §11.4, §11.6):**
   root-registration state, build-execution state and verified roots are
   separate; an unresolved registration is visible, its output is not
   treated as protected, release and `recover-root` respect it, D10 is
   neither weakened nor broadened by it, and recovery never changes a
   build's outcome. Accepted as a design; RC1–RC8 and TL1–TL6 remain
   PENDING (nothing implemented).
4. **T4 prerequisites and parser (§8.3, §8.5; N34–N36, accepted
   decisions, implemented at unit and VM level).** The `/proc/locks` token
   set is exactly Linux 6.18.64's (N34). T4 requires a verified kernel build
   that the host declares (N35) and a procfs instance in the initial PID
   namespace (N36), checked before and after each attempt. The bounded
   single-snapshot read is kept (§8.5.3).

## Change log from revision 13

1. **D10 admission (§9.4).** Revision 13 blocked admission only for an
   unresolved UNCERTAIN build *without T1*, which would admit a new build
   while the daemon worker or builders of an UNCERTAIN build with T1 but
   without T2 or T3 might still run. **Every unresolved UNCERTAIN build now
   blocks admission in its build execution domain, whatever its T1–T4
   status**; admission reopens only after a successful authorised resolution
   has completed, including its root release (§9.3). Admission tests AD1–AD6
   added. The state overview (§2), journal corruption (§12.3), the API status
   and create descriptions (§13.2), D10 (§19), the matrix (§18) and stage
   dependencies (§20) are aligned. The classifier and resolution semantics
   are unchanged.
2. **CLI exit status (§13.3).** `strata host build` without `--wait` exits 0
   for an accepted PENDING request, which is not a build result; with
   `--wait`, exit 0 means SUCCEEDED only.

## Change log from revision 12

1. **C1, rooting without building (§5, §2.2, §6).** `nix-store --realise`
   is never used to root a path: on a `.drv` it builds all outputs and roots
   the outputs, never the `.drv` ([C] `nix/nix-store/nix-store.cc:73-133`,
   `176`). Root registration uses `nix build --out-link <link> <path>`, whose
   argument without `^` is an opaque path that can only be checked for
   validity or substituted, never built ([C], §5.3); substitution is
   disabled. The frontier is now the top-level `.drv` (whose closure is
   every `.drv` and every `inputs.srcs` path) plus every present required
   output. Pre-checks, a registration monitor, post-verification and a
   Nix-version guard make registration fail closed. Spike K5 is required.
2. **C2, one GC-root model (§11).** Roots are indirect, the only kind an
   untrusted client can create ([C] `libstore/daemon.cc:686-699`);
   `--indirect` is a no-op in the pinned source ([C]
   `nix-store.cc:1207-1208`) and is not used. The logical link, the Nix
   automatic entry, discovery, removal, startup repair and collected targets
   are specified; input roots move to a per-build directory. Spike K6 is
   required.
3. **I1, B5 (§9.2).** The full completeness rules are restored: complete
   listing, self-presence, scope, complete `environ` reads, rescans for
   vanished processes, and three outcomes `clean`, `found`, `ambiguous`.
4. **I2, journal (§12).** The hash-chained, append-only build journal is
   restored, with durability, torn-tail quarantine, startup verification,
   the step outcomes `not-started`, `completed`, `uncertain`, and its
   relation to records and evidence snapshots. The evidence commit point is
   the journal's `EVIDENCE` record.
5. **I3, lock path (§8.1–8.2).** The lock path is lexical:
   `<realStoreDir>/<output base name>.lock`, never `realpath(output)` ([C]
   `libstore/build/derivation-building-goal.cc:459-461`,
   `libstore/include/nix/store/local-fs-store.hh:130-133`,
   `libstore/unix/pathlocks.cc:83-84`). Symlink outputs, missing outputs and
   inode changes are handled; `realStoreDir` is attested (§10.5). Spike K7
   and tests L1–L5 are required.
6. **I4, `nixGate` coverage (§2.2).** An exhaustive table of controller Nix
   operations, enforced by a single Nix-execution package; external actors
   are stated and handled fail-closed.
7. **I5, `recover-root` (§11.6).** Nine eligibility conditions; startup
   recovery and the operator operation are separated.
8. **I6, API and CLI (§13).** Complete endpoint and command contract,
   consistent with [host-lifecycle.md §14](host-lifecycle.md#14-api-and-cli).
   `strata host build resolve` becomes `strata host resolve <id>` (the
   command named there); `recover-root` gets an explicit endpoint.
9. **Verification matrix (§18)** with ID, requirement, environment,
   procedure, expected result, status, evidence and gate class; S7 (timing
   and resources) named.
10. Sections renumbered: §12 journal, §13 API and CLI are new; former §12–§20
    are now §14–§22.

## Review findings map

| Finding | Changed sections | Basis |
|---|---|---|
| C1 | §5.1–5.4, §2.2, §6, §18 (K5) | [C]; [D] pending (K5) |
| C2 | §11.1–11.5, §2 (SC10), §5.3, §18 (K6) | [C]; [D] S2 for the shared mechanism; K6 pending |
| I1 | §9.2, §15 | design requirement; [I] |
| I2 | §12, §2, §11.4 | design requirement (encoding as host-lifecycle §12.2–12.3); [I] |
| I3 | §8.1, §8.2, §10.5, §18 (K7, L1–L5) | [C]; [D] S3 for ordinary outputs; K7 pending |
| I4 | §2.2 | [C] for each operation's effects; [I] |
| I5 | §11.6 | design requirement; [I] |
| I6 | §13 | design requirement; consistent with host-lifecycle §14 |

## 1. Scope

PR 5b adds an on-demand, offline build of the host's evaluated NixOS system
(PR 5a evaluation) without activation. It never runs `switch-to-configuration`,
changes a profile, the boot loader or the running system; never reboots;
never fetches inputs; never runs as root; never changes workload lifecycle.
The controller and node agent stay unprivileged; the controller is not a Nix
trusted user. Host build records are separate from workload deployment
records. Workload reconciliation is unchanged. UNCERTAIN builds are never
retried or resolved automatically. SSH approval is deferred to its later
milestone. PR 5b is delivered in stages (§20) with the API disabled until the
final stage.

## 2. States and classification

```
PENDING → VALIDATING → PLANNING ──(refusal | stale | interrupted-before-build)──▶ FAILED
                          └─[final check + BUILDING journal record]→ BUILDING
   BUILDING ── client ends → re-observation window (§2.1) → evidence snapshot written
            → EVIDENCE journal record (commit point) → TERMINAL = Classify(evidence)
   restart before EVIDENCE → Classify({…partial, controllerRestartedBeforeEvidenceComplete: true}) = UNCERTAIN
   restart after EVIDENCE, before TERMINAL → TERMINAL = Classify(committed evidence)   (= live result)
   restart after TERMINAL → unchanged
UNCERTAIN(unresolved) ─resolve: T1–T4 established→ T5 → RESOLUTION → release roots → UNCERTAIN(resolved)
UNCERTAIN(unresolved) ─resolve: anything not established→ refusal; classification and roots unchanged

Admission (§9.4): any UNCERTAIN(unresolved) build, whatever its T1–T4 status, blocks new builds
in its build execution domain; only a completed resolution (ROOTS_RELEASED journaled) reopens it.
```

`Classify(e Evidence) Classification` is the one pure, deterministic
classifier (no clock, filesystem or "is recovery" input), used by the live
path, shutdown, startup recovery and the resolve status display. First
matching row wins:

| # | Condition | State | Outcome |
|---|---|---|---|
| 1 | `controllerRestartedBeforeEvidenceComplete = false` and any required evidence missing or ambiguous | UNCERTAIN | `evidence-incomplete` |
| 2 | `controllerRestartedBeforeEvidenceComplete = true` | UNCERTAIN | `controller-restart` |
| 3 | monitor status ≠ `complete` | UNCERTAIN | `monitor-<status>` |
| 4 | daemon `InvocationID` changed between client start and exit | UNCERTAIN | `daemon-restarted` |
| 5 | **all** of SC1–SC10 hold | SUCCEEDED | `built` / `already-present` |
| 6 | output valid, row 5 not met | UNCERTAIN | `completion-not-observed` |
| 7 | any of T1–T4 not established | UNCERTAIN | `termination-unproven` |
| 8 | T1–T4 established, output invalid, policy violation observed | FAILED | `policy-violation` |
| 9 | T1–T4 established, output invalid, Strata killed the client on its deadline | FAILED | `timed-out` |
| 10 | T1–T4 established, output invalid, client exited with a Nix error | FAILED | `build-failed` |
| 11 | T1–T4 established, output invalid, other recorded kill reason | FAILED | `interrupted` |
| 12 | anything else | UNCERTAIN | `unclassified` |

**Row 5 conditions (each required; none implied by another):**

- **SC1** T1 established through **Path A**, with the recorded client exit
  status equal to **0**.
- **SC2** **T2** established: the daemon has stopped processing the request.
- **SC3** **T3** established: all builders associated with the request have
  terminated.
- **SC4** **T4** established: no planned output lock is held (§8).
- **SC5** monitor status `complete`.
- **SC6** every observed build start has a corresponding stop.
- **SC7** no policy violation observed.
- **SC8** the client printed exactly the requested root link path
  (`<gcroots>/builds/<id>`; with `--add-root`, `nix-store --realise` prints
  the root link, not the store path, [C] `nix-store.cc:96-108, 177-182`,
  [D] S1 log); `readlink` of that link equals the exact expected output path;
  and that path passes the T5 validity check, performed after SC1–SC4 were
  established. No other matching is used.
- **SC9** daemon `InvocationID` unchanged between before the client start and
  after its exit.
- **SC10** the build root passes root verification `V(link, path)` (§11.3).

Missing or ambiguous evidence for any of SC1–SC10 can't produce SUCCEEDED
(rows 1, 6, 7, 12). A valid output without complete completion evidence is
UNCERTAIN (row 6); a valid output alone never establishes success. FAILED
rows require complete evidence (row 1 precedes), a complete monitor (row 3
precedes), T1–T4, an invalid output and a known failure reason. Path B never
reaches SUCCEEDED (SC1). A client exit alone never proves that the daemon
worker or builders stopped (T2, T3). UNCERTAIN is never retried, its roots
and record are never removed automatically, its messages never say nothing
was built, and resolution never turns it into SUCCEEDED. Terminal records
are never reclassified (§12.5).

**Evidence snapshot** (`strata-host-build-evidence/1`, §12.1):
`controllerRestartedBeforeEvidenceComplete`, `committedAt`,
`controllerInvocation`, `bootId`, `client {identity {pid, startTicks,
bootId} | null, gate, t1 {path, exit, pathB}}`, `killReason`, `monitor
{status, records, evidenceSha256, buildStarts, unbalancedStarts, missingListMatches,
violation}`, `observations[] {at, t2, t3, t4 {established, reason, locks[{path,
present, mntId, inode, held}], storeMountId, storeMountDev, procLocksBytes,
deviceLockCount}}`, `termination {t2, t3, t4}` (the final observation),
`daemonInvocation {beforeStart, afterExit}`, `output {printedRoot, readlink,
valid, checkedAt}`, `root {verified, link, path}`. The flag is true only when
startup recovery finds a BUILDING build without a committed `EVIDENCE`
record; the live path writes `false`.

**Accepted implementation clarifications (Increment 1 review; recorded in
[host-build-implementation-notes.md](host-build-implementation-notes.md)
N1–N2):**

- **`monitor.buildStarts`** is the number of observed build starts
  attributable to the approved build set B in the build client's stream.
  An unapproved build start is a violation (§6) and is never counted.
  Row 5's outcome is `built` if `buildStarts > 0` and `already-present` if
  it is 0. The count is used only when the monitor is complete and valid.
  Missing, malformed, incomplete or inconsistent monitor evidence can't
  produce `already-present` (rows 1, 3, 6). The count selects the outcome
  label only; it never establishes success by itself.
- **`root.link` and `root.path`** are the expected root values. They are
  taken only from the immutable `registration.json` of the build being
  classified, after the producer has checked that the registration belongs
  to that build ID. They are never derived from the observations they are
  checked against. `output.printedRoot`, `output.readlink` and
  `root.verified` are collected independently, as observations. Missing,
  malformed or mismatched registration data fails closed: no evidence is
  produced from it, and malformed recorded expected values are row 1.

**Commit protocol.** The snapshot is written to `evidence/<n>.json`
(temporary file, fsync, rename, directory fsync); then the journal record
`EVIDENCE {n, sha256}` is appended and fsynced (§12.2). **That append is the
commit point.** Then `TERMINAL` is appended, then `record.json` is rewritten.
A snapshot file without a matching `EVIDENCE` record is uncommitted: it is
kept for audit and never used for classification. Strata's existing
`writeAtomic` doesn't fsync the directory
(`internal/controller/deployments.go:126-140`) [C]; build files add it,
workload records are unchanged.

**Startup recovery** (before the API is served; the journal is authoritative,
§12): journals are verified (§12.3); terminal builds unchanged; BUILDING with
a committed `EVIDENCE` → `Classify(snapshot)`; BUILDING without →
UNCERTAIN `controller-restart` with the Path B result recorded (§9.2);
PENDING/VALIDATING/PLANNING → FAILED `interrupted-before-build` and that
build's input roots released (no client identity exists, so Nix never ran,
§9.1); then interrupted root releases are completed and roots checked
(§11.5). Startup recovery never recreates a missing logical root link and
never moves a build to SUCCEEDED.

**Classifier tests [I]:** C1–C10, E1–E8 (revision 9), C11–C14 (revision 11:
each of T2, T3, T4 alone not established, and T1 by Path B, with everything
else successful → not SUCCEEDED), C15 (client printed a store path instead
of the root link, or `readlink` differs → not SUCCEEDED).

### 2.1 T2–T4 re-observation window

After the client has been reaped and the monitor has reached its final
status, and **before** the evidence commit:

1. The build keeps the build slot (no other host build is admitted; one build
   at a time, D10).
2. The post-exit attestation check (§10.5) runs first, under `nixGate` in
   shared mode, and releases it.
3. The controller acquires `nixGate` exclusively (§2.2). Acquiring it waits
   for in-flight shared holders (bounded by the evaluation timeout) and
   blocks new ones.
4. With the gate held, T2, T3 and T4 are observed repeatedly (every 250 ms)
   for up to the D9 bound (default 120 s), stopping at the first observation
   in which all three are established. Each observation is recorded.
5. The gate is released; the final observation is the evidence. A timeout is
   recorded as "not established", never as success.

**Lock order:** `syncMu → targetMu → hostMu → c.mu`; `nixGate` is taken
shared by Nix operations (§2.2), which run under `syncMu` (workload sync) or
without any of these locks, and never while holding `targetMu`, `hostMu` or
`c.mu`. The exclusive holder holds none of the four and takes only `c.mu`
briefly (to record observations). No path takes `syncMu`, `targetMu` or
`hostMu` while holding `nixGate`. Order: `syncMu → nixGate(shared)`;
`nixGate(exclusive) → c.mu`. The per-build journal mutex `jmu` (§12.2) is a
leaf: it may be taken while holding any of these and takes none. The
lock-order checker (§3) includes `nixGate` and `jmu`. If acquiring the gate
exceeds its bound, the window records "not established" (UNCERTAIN).

### 2.2 Nix operation coverage and `nixGate`

**Enforcement.** Every Nix process the controller (or the evaluation service
on its behalf) starts, and every connection to the daemon socket, goes
through one package (`internal/nixexec`, proposed), whose entry points take a
required gate mode: `Shared`, `BuildClient` or `Exclusive`. No other package
may start `nix`, `nix-store` or `nix-instantiate`, or open the daemon socket;
a source test [I] fails the build if one does. A new Nix operation can't be
added without choosing a mode and a row in this table.

*Implemented (stage 5b-4, implementation notes Increment 11):* each row
is an operation with an explicit policy in `internal/nixexec`. The policy
states the gate mode, version guard, attestation, permitted effects and
monitor contract, and there are no defaults. Row 9 is listed and not
offered. The source test is `internal/nixexec/boundary_test.go`; its
approved exceptions are the installer, the root-only attestation producer
(N19), and the evaluation service's `PATH`.

| # | Operation (command) | Caller | Gate | GC roots | Builds / substitution | Output locks | Can affect T2–T4 observation |
|---|---|---|---|---|---|---|---|
| 1 | Workload IR evaluation (`nix eval --json …strata.ir`, offline, pure, no IFD, `substitute false`) | `Controller.sync` → `RemoteEvaluator.IR` → evaluation service | Shared, for the whole request | temporary roots of its daemon worker only | none (IFD off); copies the flake source into the store | may hold `<path>.lock` of a source path being added ([C] `libstore/local-store.cc:1268-1276`) | yes: its worker is in the daemon cgroup (T2/T3 idle rule) and its locks are on the store device (D13) |
| 2 | Host system evaluation (`nix derivation show`, PR 5a) | `Controller.EvaluateHost` → `RemoteEvaluator.System` (VALIDATING only re-confirms the recorded result and runs no Nix, §3 N60) | Shared | temporary only | writes `.drv` files; no build | may hold `.drv` path locks while adding | yes, as row 1 |
| 3 | Derivation closure metadata (`nix derivation show --recursive <top.drv>`) | planner (§5.2) | Shared | none | none (reads) | none | yes: worker present while it runs |
| 4 | Validity checks (`nix-store --check-validity`), fixed-output paths (`nix-store --query --outputs`) | planner, root verification, T5 | Shared | none | none | none | worker present while it runs |
| 5 | Dry-run (`nix-store --realise --dry-run '<top.drv>!out'`) | planner (§5.4) | Shared | none | none: returns before `buildPaths` ([C] `nix-store.cc:170-174`) | none | worker present while it runs |
| 6 | Root registration (`nix build --out-link`, §5.3) | planner, startup repair, `recover-root` | Shared | creates one indirect root | none possible for an opaque path ([C] §5.3); `substitute false` | none for a valid path ([C] `libstore/build/substitution-goal.cc:29-38`) | worker present while it runs |
| 7 | Root verification (`nix-store --query --roots <path>`) | §11.3 | Shared | none created; the daemon removes **stale** automatic entries while scanning ([C] `libstore/gc.cc:251-255`) | none | none | worker present while it runs |
| 8 | Trust check (`nix store info --json`) | attestation reader (§10.5) | Shared | none | none | none | worker present while it runs |
| 9 | Build realisation (`nix-store --realise '<top.drv>!out' --add-root …`, §5.5) | build (BUILDING) | `BuildClient`: not shared; the build slot serialises it; shared holders may run concurrently | creates `builds/<id>` after success | the approved build set only | all planned locks | it is the operation being observed |
| 10 | T2–T4 observation (reads `/proc`, cgroup files; no Nix process) | re-observation window (§2.1), resolve (§9.3) | **Exclusive** | none | none | none | it is the observation |
| 11 | Root release (unlink; no Nix process) | §11.4 | none needed | removes Strata's link only | none | none | no |
| 12 | Status, history and show (records only; no Nix process) | API GET handlers | none | none | none | none | no |

Rows 1 and 2 run in the evaluation service (`strata-controller-eval@`, same
UID, socket 0600 reachable only by the controller), which acts only on
controller requests; the controller holds the shared gate from sending the
request until the reply, by which time the service's `nix` process has been
reaped. Startup recovery runs before the API and before any sync and takes
the shared gate for rows 4, 6 and 7.

**Why the gate matters.** None of rows 1–8 can make an unestablished T2–T4
look established: a worker process anywhere in the daemon cgroup fails the
idle rule, and any lock on the store device fails the D13 rule (§8.4). The
gate exists so that the controller's own operations don't make T2–T4
unattainable during the window, and so that no controller operation runs
between observations of one window.

**External actors** (root's Nix commands, `nix-gc.service`,
`nix-optimise.service`, other permitted users, the daemon's own automatic
garbage collection) are **not** serialised by `nixGate`, which only orders
the controller's own operations. Their effects are fail-closed by
construction: their daemon workers and builders are in the daemon cgroup (T2,
T3 not established), their locks are on the store device (T4 not
established), garbage collection can't remove rooted paths (§11), and their
builds of approved outputs are covered by the per-output rules. A busy host
therefore yields UNCERTAIN, never a false SUCCEEDED; operators should not
schedule garbage collection during host builds. Root deleting rooted paths
(`--delete --ignore-liveness`) or rewriting Strata's files is outside the
threat model and is detected where possible (§11.5, §12.3).

## 3. Target identity and freshness

Identity is (controller epoch, generation, commit, pin state, tracked ref);
the counter alone is never proof. The exact build identity binds repository,
commit, tree, `flake.lock` blob, node, target epoch and generation,
evaluation target, `.drv` path and output path, and is written once in the
build's `registration.json` (§12.1). Lock order `syncMu → targetMu → hostMu
→ c.mu` (plus `nixGate`, `jmu`, §2.1). `targetMu` covers the actual Git ref
update (`Repo.Fetch`), `c.head`, pin and unpin with `state.Pinned`
persistence, and the final check; it is released before `syncLocked`.
**Evaluation and admission (N60, decided 2026-12-01).** Evaluation and
build creation are separate operations; creating a build never starts an
evaluation. A build request requires an existing successful evaluation of
the current target (PR 5a evaluation path, by the verified client, N48)
whose commit, node and evaluation target match the current target; without
one the request is refused `refused-target-state` and nothing is written;
an evaluation of another target is refused `stale`. Admission records the
evaluated system's identity, including its `.drv` and output paths, in the
build identity (`registration.json`, §12.1). VALIDATING re-confirms the
evaluated system and its identity: it compares the controller's current
recorded evaluation with the admitted one and runs no evaluation; if the
evaluation is missing by then (`refused-target-state`) or changed or
mismatched (`stale`), the build ends FAILED with that refusal before
planning, so always before any build execution. After a controller
restart, host evaluations are not persisted (PR 5a): the target must be
synchronized in the new process and evaluated again before another build
is admitted. Freshness is rechecked in the final check
immediately before BUILDING; the final check and the BUILDING journal record
are atomic under `targetMu`; a moved target gives `stale`. Builds are refused
until the epoch's first sync; a missing `state.json` with existing records
gives `refused-target-state` (D4); a corrupt one stops the controller
(existing). `LastApplied` changes are re-verified (3 retries, then `stale`).
All Nix arguments are fixed or strictly validated store paths; nothing is
passed through a shell; no flake input is fetched. Tests [I]: unit race,
real-Git race, restart cases, lock-order checker.

**Target epoch and generation (decided 2026-12-01, stage 5b-7;
implementation notes Increment 15).** The *target epoch* is a random
128-bit ID created when the controller's state is first created and
persisted in `state.json`. Lost or recreated state gives a new epoch; an
old epoch is never reused. While build records exist and the state has no
epoch (state missing or recreated), no epoch is minted and builds are
refused `refused-target-state` (D4). The *target generation* is a counter
in the same state, incremented under `targetMu` at every change of the
target (the branch head moving the target, pin, unpin) and persisted
durably (file fsync, rename, directory fsync) before the new target is
published; a restart with an unchanged target keeps both. The controller's
systemd `InvocationID` is not the epoch: a restart doesn't invalidate
plans whose persisted target is still current. A plan is stale if the
epoch or the generation differs, as well as commit, tree, lock, node or
evaluation client. Builds are refused until the epoch's first successful
synchronization in the controller process; a malformed epoch or an
inconsistent target in the state refuses builds (fail closed) without
affecting the workload pipeline. The final check compares the target under
`targetMu`; Nix operations (attestation reader, client guard, root
verification) run before it, outside `targetMu`, and the gap between them
and the `FINAL_CHECK` record is closed by realisation's own preconditions
(the plan's client and attested daemon, §9.1), which refuse with
`refused-nix-version` or `refused-configuration` before any `GATE`.

## 4. Derivation JSON

Raw `nix derivation show --recursive` output is
`{"version": 4, "derivations": {<base>.drv: {…}}}` [C]
`nix/derivation-show.cc:55-67`; [D] pinned binary (the command's
documentation is stale). Strata validates this raw output strictly and keeps
no normalised copy:

- wrapper exactly `{version, derivations}`, `version` = 4; key set equals the
  `.drv` closure; each key's name matches `name`;
- derivation exactly `name, version, outputs, inputs, system, builder, args,
  env` (+ optional `structuredAttrs`) with the schema types
  (`derivation-v4.yaml`) [C]; `inputs` exactly `{srcs, drvs}`;
  `inputs.drvs` values exactly `{outputs, dynamicOutputs: {}}`;
- outputs: `{path}` input-addressed; `{method, hash}` fixed-output with
  `method` ∈ {`flat`, `nar`} and SRI `sha256`/`sha512`; `{method,
  hashAlgo}` (floating), `{}` (deferred), `{method, hashAlgo, impure}`
  (impure) recognised then refused `refused-schema` (N14, §13.1); anything
  else `refused-schema`;
- duplicate object keys refused (token-level decoder); `__noChroot` and
  `requiredSystemFeatures` parsed from `env` or `structuredAttrs`, else
  `refused-schema`.

[D] Nix's own reader accepts unknown and duplicate keys (last wins), so the
strict decoder is required. [D] The real 3,503-derivation closure used only
the two derivation key sets, `{path}` and `{hash, method}` outputs (methods
`flat` and `nar`), 2,335 with `structuredAttrs`, 156 `builtin:` fixed-output
builders, no dynamic outputs.

## 5. Planning, input roots, dry-run and realisation

### 5.1 Planner

Required = {(top, `out`)}; a required output whose path is established and
valid is present; otherwise its derivation joins the build set **B** and the
outputs named in its `inputs.drvs` become required. Output paths:
input-addressed from JSON; fixed-output from `nix-store --query --outputs`.
Floating, deferred, impure and unknown outputs are refused categorically. A
build-set derivation must be input-addressed, without `__noChroot`, not
requiring `recursive-nix`; a missing fixed-output derivation is
`refused-network`; existing fixed-output outputs are relied on per
T-FOD-present (§7) and are never executed to satisfy the build. Executed
derivations ⊆ approved set is the safety property.

### 5.2 Paths that must be rooted (the frontier F)

| Path | Why it must survive until the build ends | How it is kept |
|---|---|---|
| The top-level `.drv` | Nix reads it to start the build | its own root |
| Every `.drv` in the top-level closure, including every `.drv` of B and every input `.drv` Nix loads | Nix loads the derivation of each goal it creates | the top-level `.drv`'s closure: a `.drv`'s references are its `inputs.drvs` and `inputs.srcs` ([C] GC keeps the closure of a root, `libstore/gc.cc`) |
| Every `inputs.srcs` path of B | copied into the build | the top-level `.drv`'s closure, as above |
| Every present required output, including present fixed-output outputs | B's inputs; not in any `.drv` closure | one root each; a root keeps the path's runtime closure |

So **F = {top.drv} ∪ {present required outputs}**. B's own outputs are absent
by definition and are not rooted before the build; Nix holds temporary roots
for them while it builds, and the build root (§5.5) holds the top-level
output afterwards. The planner checks that the closure of top.drv (from step
1) contains every `.drv` and `inputs.srcs` path of B; otherwise
`refused-input-unprotected`.

### 5.3 Root registration mechanism (C1)

**Hazard (rejected).** `nix-store --realise <path> --add-root <link>`: for a
`.drv` argument without `!`, `toDerivedPath` gives all outputs, `opRealise`
builds them (`store->buildPaths`), and `realisePath` roots the **outputs**,
not the `.drv` ([C] `nix/nix-store/nix-store.cc:73-110, 162-177`;
`libstore/path-with-outputs.cc:20-25`). It is never used for rooting. It is
used only for the approved build (§5.5).

**Selected mechanism.** One invocation per frontier path:

```
nix --extra-experimental-features nix-command build \
  --out-link <gcroots>/inputs/<id>/<base> \
  --option substitute false --option builders '' \
  --log-format internal-json \
  <path>
```

with `<path>` a validated store path without `^` or `!`, `NIX_REMOTE=daemon`,
the evaluator's fixed environment, no shell. Pinned semantics [C]:

1. An argument containing `/` is parsed as a store path first
   (`libcmd/installables.cc:494-499`). Without `^` it becomes
   `DerivedPath::Opaque` — for a `.drv` too
   (`libcmd/installable-derived-path.cc:29-37`). For a path already in the
   store directory, `followLinksToStore` does no filesystem access
   (`libstore/store-api.cc:145-173`), so parsing is a pure string operation.
2. The daemon turns an opaque path into a path-substitution goal only
   (`libstore/build/worker.cc:130-140`), never a derivation goal. The goal
   adds a temporary root, then returns `AlreadyValid` if the path is valid
   (`libstore/build/substitution-goal.cc:29-38`). With `substitute = false`
   (sent in the client settings and applied for untrusted clients,
   `libstore/daemon.cc:799, 231`) there are no substituters
   (`libstore/build/worker.cc:31-33`) and an invalid path fails with "no
   substituter that can build it" (`substitution-goal.cc:154-164`).
3. Only after success does the client create the link: `createOutLinks`
   calls `addPermRoot` for the opaque path with the exact `--out-link` path
   (index 0, no suffix, `libcmd/command.cc:414-424`); `addPermRoot` adds a
   temporary root, refuses to replace a non-symlink, writes the link
   atomically and registers it with the daemon (`AddIndirectRoot`)
   (`libstore/indirect-root-store.cc:7-45`, `libstore/uds-remote-store.cc:106-111`).

So registration can check validity and create a root, and can't build,
substitute or fetch. This is established from source and demonstrated by
spike **K5** ([D] VR §17; accepted 2026-11-29): links to a `.drv` and to
output paths were created with the output still invalid, no builder
process, no build log and no canary request; absent paths failed with "no
substituter" and no link; the rejected mechanism built (control N1).

**Fail-closed guards (each required):**

1. **Argument.** The path matches Nix's store-path grammar
   (`^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-[0-9A-Za-z+._?=-]+$`, the
   existing `storePath` pattern) and contains no `^` or `!`; otherwise
   Strata doesn't run Nix. This also prevents the flake-reference fallback
   that `parseInstallables` attempts when store-path parsing fails
   (`libcmd/installables.cc:500-521`).
2. **Pre-check.** `nix-store --check-validity <path>` exits 0 (row 4, §2.2).
3. **Registration monitor (K5 contract, accepted).** The internal-json
   stream is parsed strictly (§6). It is valid only if it contains
   **exactly one** `start` each of activity types **0, 102, 103 and 104**,
   each with `parent` 0 and no `fields`, each with exactly one matching
   `stop`; **no `result` record** of any type; and, when the exit status
   is 0, **no `msg` record**. The `text` of the type 0 activity ("querying
   info about missing paths") and the IDs are not relied on. Any other
   type (including 100, 101, 105, 108, 110, 111, 112), a repeated or
   missing type, `fields`, a non-zero parent, a `result`, a start without
   a stop, a stop without a start or an unparseable record is a violation:
   the root, if created, is removed (§11.4) and the build is refused
   `refused-input-unprotected`. [D] VR §17: every successful and failing
   registration emitted exactly this set; the rejected `nix-store --realise`
   control emitted 105. A failing registration (exit non-zero) is refused
   by guard 4 whatever its stream.
4. **Result.** Exit 0; stdout is not relied on.
5. **Post-verification.** `V(link, path)` (§11.3).
6. **Version guard.** The mechanism and the guard 3 contract are verified
   only for the pinned Nix client. The controller records the **resolved**
   client binary (`realpath` of the `nix` it executes, a store path such as
   `…-nix-2.35.6/bin/nix`, not the `nix.package` wrapper) and its version;
   if the version differs from the one K5 covered (Nix 2.35.6) or the
   resolved binary differs from the one recorded for that version, builds
   are refused `refused-nix-version` until the mechanism is re-verified.
7. **Overwrite pre-check.** Immediately before running the command, `Lk`
   is inspected without following links (§11.7 directory rules): absent →
   proceed; a symbolic link whose target equals `<path>` exactly →
   proceed (idempotent re-registration, [D] K5 case F); anything else →
   refuse, nothing changed. This guard is required because Nix itself
   **replaces** an existing link to a different store path ([C]
   `indirect-root-store.cc:36-39` refuses only non-links and links outside
   the store; [D] K5 case G).

A registration that fails any guard creates no usable root and the build is
refused; no builder, substitution or network activity occurs during
registration (by construction, guarded by 3).

### 5.4 Order

Each step uses only the results of earlier steps; all Nix operations take
`nixGate` shared (§2.2):

1. **Closure.** Validate the strict `derivation show --recursive` output of
   the evaluated top-level derivation (§4).
2. **Plan.** Compute B and F (§5.1–5.2) using `--check-validity`; presence
   observed at evaluation time is not relied on.
3. **Protect.** For each path in F: journal `ROOT_INTENT {kind: input,
   link, path}`, register (§5.3), verify, journal `ROOT_CREATED`. Any
   failure → `refused-input-unprotected`, no build.
4. **Re-plan.** Recompute B and F with the same rules. If either changed
   (for example a present output disappeared before it was rooted), protect
   the new frontier paths and repeat from step 4, at most 3 times; otherwise
   `refused-input-unprotected`.
5. **Dry-run.** Its build set must equal B exactly (below).
6. **Coverage.** Every path in F has a verified root. (The dry-run lists only
   derivations to build; the present paths it depends on are, by the
   per-output rule shared by the planner and Nix [C], exactly F's outputs;
   `.drv` and `inputs.srcs` paths are covered by the top-level `.drv` root,
   [C] `libstore/misc.cc:179-330`.) Any unrooted frontier path →
   `refused-input-unprotected`.
7. **Final check and realisation.** In the final check (§3) the frontier
   roots are re-verified; then the BUILDING record is journaled and the
   client is started through the start gate (§9.1).

Roots are released after the terminal state for SUCCEEDED and FAILED builds
and kept for unresolved UNCERTAIN builds (§11.4). The monitor only detects
execution after a builder starts; input protection is what prevents an
unapproved execution caused by a disappearing input.

**Creation and shutdown (Increment 22).** A build's creation is
linearised with the controller's shutdown at the same point as a resolve's
(§9.3, D6): after the target checks and the second D10 decision, and
before anything durable is written, the request is either refused
(`503 unavailable`: the shutdown came first; `503 not-accepted`: its client
had already gone), with nothing registered, written or run, or accepted
and registered with the shutdown's tracking. An accepted build is then
created (registration, `ADMITTED`) and runs in the controller's context:
its client leaving changes nothing. Before the start gate the workflow
checks the controller's context at every step boundary (before
VALIDATING, PLANNING, each protect round, the dry-run, the final check,
and after it): once shutting down it stops there and writes nothing more;
startup recovery ends it `FAILED interrupted-before-build`, releasing its
roots after `TERMINAL`. After the start gate, realization's shutdown rule
(the client killed, T1–T5 classification) is unchanged. Shutdown waits
for every accepted build to reach one of these points; until recovery the
build keeps admission busy. Crash boundaries: implementation notes,
Increment 22.

### 5.5 Realisation and dry-run commands

**Build (exact):**

```
nix-store --realise '<top.drv>!out' --add-root <gcroots>/builds/<id> \
  --option substitute false --option builders '' --log-format internal-json
```

via the start gate (§9.1), `NIX_REMOTE=daemon`, no shell. A bare `.drv` is
never passed. The link is created only after a successful build
([C] `nix-store.cc:174-182`; [D] S2: an interrupted build left no link).

**Dry-run.** `nix-store --realise --dry-run '<top.drv>!out'` with the same
options, parsed strictly against `printMissing` [C] `libmain/shared.cc:61-110`:

- **Empty output is valid and means an empty build set: nothing to build.**
  It is not a parse failure, and the top-level derivation is never
  substituted for it ([D] `mo!out` with all wanted outputs valid printed
  nothing).
- Otherwise exactly one header, "this derivation will be built:" or "these N
  derivations will be built:", then exactly N lines `  /nix/store/<base>.drv`.
- Any other content is a parse failure: a "will be fetched" or "don't know
  how to build" section, a count mismatch, a truncated list, whitespace-only
  or partial output, a non-zero exit, unexpected lines.
- The parsed set must equal B exactly. Both empty means nothing is realised
  beyond root verification. Mismatch or parse failure gives
  `refused-plan-mismatch` and no build starts.

*Implemented (5b-7, implementation notes Increment 15):* the order above
is the controller's build workflow (`internal/buildctl`). Each plan is
written to `plans/<n>.json` and journaled `PLAN {n, planId, sha256,
bSha256, fSha256}`. A frontier path found invalid immediately before its
registration is not registered (nothing written) and the re-plan picks it
up (step 4; the §5.5 test "a present output deleted between steps 2 and
3"); coverage (step 6) still requires a verified root for every path of
the final frontier. Every registration is preceded and followed by a
check that the attested daemon instance and the verified client are the
plan's (N53): a change before refuses with nothing written; a change
after V leaves the intent **unresolved** (no `ROOT_CREATED`, nothing
removed, §11.5.1 settles it at startup) and the build is refused
`refused-configuration` (or `refused-nix-version`).

**Tests [I]:** valid empty set accepted; malformed empty-looking response
refused; non-empty response with an unexpected derivation refused; valid
response equal to B accepted; count mismatch and truncation refused; a
present output deleted between steps 2 and 3 (re-plan); registration
failure (refusal); a frontier path deleted by GC after step 3 (still valid:
rooted); a `.drv` of B missing from the top-level closure (refusal); each
§5.3 guard failing (argument with `^` or `!`, non-store path, invalid path,
monitor violation, verification failure, different Nix version) → refusal
with no root left behind.

## 6. Monitor

Started on the client's stderr before any data is read. Records parsed
strictly: `@nix ` prefix, line ≤ 1 MiB, actions `start`, `stop`, `result`,
`msg` with their exact fields ([C] `libutil/logging.cc:263-356`; [D] key sets
`{action,level,msg}`, `{action,fields,id,type}`, `{action,id}`, start with or
without `fields`). **Build client:** activity types {0, 102, 103, 104, 105,
111} (type 111 not yet observed); types 100, 101, 108, 110, 112, an
unapproved build start, or a missing list differing from B are violations:
the client is killed and reading continues to EOF. **Root registration
client (§5.3):** the K5-observed set only; any build, substitution, copy,
transfer or fetch activity is a violation. Completion: EOF after the client
is reaped, every record valid, last line complete. Status `invalid`,
`incomplete`, `crashed` or `interrupted` always classifies UNCERTAIN (§2).
Detection follows builder start ([C]
`libstore/build/derivation-building-goal.cc:880-891, 1022`); the monitor
detects and classifies, it doesn't prevent a builder from launching before
it sees the event. Tests [I]: malformed, truncated, missing newline,
unexpected derivation first/last/after planned ones, types 101 and 108,
differing missing list, exit 0 with pipe open, monitor panic, controller
kill mid-build, registration-client violations.

## 7. Output policy and network

[D] (T-FOD-present): a present fixed-output output equal to Nix's computed
path is not executed, makes no canary request, has no build log; a missing
or deleted one appears in the dry-run before any build; Nix itself would
execute a missing one and reach the network (positive control), so Strata's
refusal and input roots (§5) are necessary. [D] `substitute=false` makes no
substituter request; an untrusted extra substituter is ignored; an ordinary
builder can't reach a loopback canary. [C] untrusted clients can't change
restricted settings (`libstore/daemon.cc:218-294`); sandboxed builders get a
network namespace (`linux-derivation-builder.cc:576-577`). `builders = ""` is
sent per connection and attested (§10.5). Ordinary builder isolation is a
network namespace, not physical disconnection of the host.

## 8. Termination evidence (T1–T5)

| # | Condition | Evidence | Label |
|---|---|---|---|
| T1 | Strata's client exited | Path A or Path B (§9) | Path A Strata; Path B [S] → S8 |
| T2 | daemon stopped processing the request | self-exit rule (client exited by itself after a reply, monitor complete and balanced; never after a restart) or idle rule (nix-daemon cgroup subtree = `{MainPID}`) | [C]; [D] S4 (`use-cgroups = false`); [I] |
| T3 | builders terminated | same rules | [D] S4, incl. a double-forking builder; [I] |
| T4 | no planned output lock held | §8.1–8.4 | [D] S3, K1, K2 (VM); [P] P1; [I] |
| T5 | output validity | `nix-store --check-validity`, only after T1–T4 | [C] |

[D] A daemon restart does **not** terminate a build: the old per-connection
process continued and the build succeeded (`KillMode=process`, [C]
`misc/systemd/nix-daemon.service.in`). T2/T3 stay unestablished while it
exists; a daemon restart during a build classifies UNCERTAIN (D8). T2 and T3
are never inferred from T4; T4 is supplementary evidence, not proof that the
operation ended.

### 8.1 Planned lock set and lock path (I3)

**What Nix locks [C].** Before building a derivation, the daemon's worker
collects, for **every** output with a known path, `toRealPath(outputPath)`
(`libstore/build/derivation-building-goal.cc:448-466`); `toRealPath` is
`realStoreDir / <store path base name>`, a string operation on the store
path, not a filesystem resolution
(`libstore/include/nix/store/local-fs-store.hh:125-133`). `lockPaths` appends
`.lock` and opens that file with `O_CREAT`, mode 0600
(`libstore/unix/pathlocks.cc:83-93, 15-24`), and takes `flock(LOCK_EX)`
(`pathlocks.cc:38-60`). Outputs without a known path (floating, deferred)
lock `<drvPath>.<output>.lock` instead (`derivation-building-goal.cc:462-464`);
they are refused by the planner (§5.1), so they never occur. The same
`<path>.lock` file is also locked when a path is added to the store
(`libstore/local-store.cc:1056-1064, 1268-1276`); such a holder counts as
held (conservative).

**Strata's lock path:**
`L(o) = <realStoreDir> + "/" + base(o) + ".lock"`, where `base(o)` is the
validated base name of output path `o` and `realStoreDir` is `/nix/store`,
established by the attestation (the daemon's `store` setting is the default
local store, with no `real` or `root` parameter, and `NIX_STORE_DIR` is
absent; §10.5). If the attestation doesn't establish `realStoreDir`, T4 is
not established.

- `L(o)` is computed from the store path string only. It never follows the
  output: `realpath(output)` (revision 12) was wrong for symlink outputs
  (it names the link target's lock) and fails for absent outputs.
- **Symlink outputs:** the output may be a symbolic link; its lock file
  `L(o)` is a separate regular file named after the output's own path.
- **Missing outputs** (normal before and during a build) don't affect `L(o)`.
- **No time-of-check gap in the path:** no filesystem lookup is involved in
  computing `L(o)`; the lock file itself is observed by `statx` relative to
  a store directory descriptor (§8.2) and bracketed (§8.3 step 3).

**Planned lock set:** `L(o)` for **every** output of **every** derivation in
B, including outputs not requested. Recorded in PLANNING (`PLAN` journal
record, §12.2).

### 8.2 Store mount identity ([D] K2)

1. The controller opens the store directory once per observation with
   `open("/nix/store", O_PATH | O_DIRECTORY | O_NOFOLLOW)` and calls
   `statx(storefd, "", AT_EMPTY_PATH, STATX_MNT_ID | STATX_INO)` on it, and
   `statx(storefd, base(o) + ".lock", AT_SYMLINK_NOFOLLOW, STATX_TYPE |
   STATX_INO | STATX_MNT_ID)` for each planned lock. The returned mask must
   include the requested fields.
2. A present lock file must be a regular file; a symbolic link or any other
   type at `L(o)` → T4 not established.
3. Every present lock file's mount ID must equal the store directory's mount
   ID. For a missing lock file (`ENOENT`) the store directory's mount ID is
   used (lock files live directly in the store directory).
4. In the controller's own `/proc/self/mountinfo`, exactly one entry must
   have that mount ID; its `maj:min` is the store device. Mount IDs are per
   mount namespace and are never compared across processes.
5. The inode is `stx_ino` from the same `statx`. `stat.st_dev` and
   `stx_dev` are **not** used as the device.

[D] K2, controller sandbox: `/proc/self/mountinfo` listed **two** stacked
entries for `/nix/store` (IDs 499 and 500), so a mount-point rule would be
ambiguous; `statx` returned mount ID 500 for both `/nix/store` and a live
build's lock file; entry 500 has `maj:min` 0:33; `/proc/locks` showed the
build lock as `00:21:283` (0x21 = 33, inode 283 = `stx_ino`); `stx_dev` and
`st_dev` of the lock file were 0:34. A missing path gave `ENOENT`.

[D] K7 (VR §17; accepted 2026-11-29), regular, symbolic-link and
two-output derivations built by the controller: every planned lock,
including the unrequested output's, was a regular file at the lexical
`L(o)` on the store directory's mount (ID 728, `maj:min` 0:32, two stacked
`mountinfo` entries); `/proc/locks` showed them as `00:20:<ino>`;
`stx_dev`/`st_dev` were 0:33, so a `st_dev` match would have reported every
held lock as not held. `realpath(o)` failed during the build and named
another file afterwards for symbolic-link outputs. Physical ext4 is P1.

T4 is not established if `statx` fails (other than `ENOENT` on a lock file),
the mask lacks a requested field, a lock path isn't a regular file, mount IDs
differ, no or several `mountinfo` entries match, or `mountinfo` can't be
parsed.

### 8.3 `/proc/locks` observation ([D] K1)

**Grammar.** Each line: `<n>: [-> ]<TYPE> <MODE> <ACCESS> <pid> <maj>:<min>:<ino>
<start> <end>`, with `<TYPE>` ∈ {`FLOCK`, `POSIX`, `OFDLCK`, `LEASE`,
`BREAKING`, `DELEG`}, `<maj>` and `<min>` hexadecimal, `<ino>` decimal,
`<pid>` a decimal integer (`-1` for OFD locks), `<end>` decimal or `EOF`.
`-> ` marks a waiter, which counts as an entry on its device. [D] K1
observed `FLOCK`, `POSIX`, `OFDLCK` (pid `-1`), `LEASE ACTIVE READ`, and
waiter lines for `FLOCK` and `POSIX`; `DELEG` and `BREAKING` were not
observable (NFS server state) and are accepted as tokens only [S]. Any line
outside the grammar → the observation is malformed. Nix's output locks are
`FLOCK` (§8.1), but any type on the lock's device and inode counts as held.

**A single observation is valid only if** `/proc/locks` is opened, one
`read()` with a buffer of at least 1 MiB returns the whole file, the next
`read()` returns 0 bytes, and the content is shorter than the system page
size (`sysconf(_SC_PAGESIZE)`). [D] K1: under concurrent lock churn, every
observation built from multiple reads (Python read-to-EOF, 512-byte or
64 KiB reads) of a 148 KB file **missed** some of 3,000 continuously held
locks and **duplicated** others (293/298, 126/126, 306/321 observations);
with about 30 held locks (≤ 1,835 bytes), the 9,156 single-read whole-file
observations missed none, while 512-byte reads of the same small file still
missed locks in over half of their observations. This is demonstrated
behaviour on kernel 6.18.64, and [C] Linux 6.18.64 explains it: each
`read()` runs one `locks_start`…`locks_stop` pass holding `file_rwsem` for
write and `blocked_lock_lock` (`fs/locks.c:2942-2965`), into a seq_file
buffer of one page (`fs/seq_file.c` `seq_read_iter`); the next read restarts
at a record position in a new pass. A file of a page or more can't be
observed reliably, so T4 is then not established (§8.5.3).

**Accepted tokens (N34, [C] `lock_get_status`, `fs/locks.c:2765-2850`):**
TYPE ∈ {`FLOCK`, `POSIX`, `OFDLCK`, `LEASE`, `DELEG`}; MODE ∈ {`ADVISORY`,
`ACTIVE`, `BREAKING`, `BREAKER`}; ACCESS ∈ {`READ`, `WRITE`, `UNLCK`}; pid
`-1` or non-negative. Tokens 6.18.64 can print that are refused (the
observation is malformed): type `ACCESS`, `UNKNOWN`; mode `*NOINODE*`,
`UNKNOWN`; device `<none>:0`; other negative pids (remote locks). Type
`BREAKING` and mode `MANDATORY`, which 6.18.64 never prints, are refused.
(The grammar line above lists `BREAKING` and `DELEG` among types from
revision 12; `BREAKING` is a lease mode, not a type.)

**T4 observation:**

1. `statx` the planned lock files and the store directory (§8.2).
2. Two valid single observations O1 and O2, taken consecutively, whose
   entries on the store device are identical.
3. `statx` again; any present lock file whose inode, type or mount ID
   changed, or a missing one that appeared, or a present one that
   disappeared → repeat from 1 (at most 3 times), then not established.
4. A **present** planned lock is held if O1 (and O2) contain an entry with
   the store device and its inode.
5. A **missing** planned lock is handled by D13 (§8.4).
6. T4 is established only if every planned lock is not held.

### 8.4 Missing lock files (D13, conditional)

**Pinned-source facts [C].** Lock files are created with `O_CREAT` when a
lock is acquired (`libstore/unix/pathlocks.cc:15-24`); they are deleted only
by their holder, after the outputs were found valid or registered
(`derivation-building-goal.cc:496-497, 854-855`; `PathLocks::unlock`,
`pathlocks.cc:131-142`); `deleteLockFile` unlinks the file while the lock is
still held (`pathlocks.cc:26-36`); a waiter can acquire the lock on the
unlinked inode and retries (`pathlocks.cc:105-121`).

**[D] K1:** a lock held on an unlinked file remains in `/proc/locks` with
its device and inode, on ext4 (`fd:00:266`, `nlink=0`) and on the overlay
store (`00:21:266`). [D] S3: lock files were gone after successful builds and
remained after interruptions.

**Rule.** A missing planned lock file counts as "not held" only if, in the
same valid observation pair (§8.3), there is **no entry of any kind** (any
type, holder or waiter) on the store device. Otherwise T4 is not established.
A lock on the unlinked inode, if one exists, is an entry on that device, so
the rule can't miss it, provided the observation is valid (§8.3).

The rule describes only the observed instant; it doesn't show that the
derivation finished or that no activity remains, and never substitutes for
T1–T3. It is not weakened to make SUCCEEDED reachable.

**Attainability [P].** hv-02's store shares its ext4 filesystem with
`/nix/var` and the rest of the system (`installer/partitioning/ext4.nix`):
Nix database locks and unrelated services' locks on that device block the
rule while held, and the page-size bound (§8.3) blocks it when the system
holds more than roughly 80 locks. P1 (§17) measures both. If P1 shows that a
lock-free store device or a sub-page `/proc/locks` is not regularly
attainable, D13 is replaced by a different, evidenced T4 design; it is not
silently weakened.

**Tests [I].** Matcher unit tests on fixture text: grammar (every type,
waiters, pid `-1`, `EOF`), malformed lines, store-device entry with matching
inode (held), same inode on another device (not held), an overlay case where
`stx_dev` differs from the mount device; observation validity (multi-read,
≥ page size, non-identical pair → not established); missing-lock rule (no
device entry → not held; any device entry, including a waiter or a lock on an
inode no path names → not established); `statx` failures and mount-ID
mismatch; L1–L5 (§18). VM integration during and after real builds.
Physical: P1.

### 8.5 Prerequisites of T4 (N35, N36) and the read strategy

Both prerequisites are checked immediately before §8.3 step 1 and again
after step 3, from the same procfs instance that `/proc/locks` is read from
(identified by its `st_dev`, which every read must match). If either fails,
or any of their evidence differs between the two checks, T4 is **not
established**, with the reason. Neither ever makes T4 more likely to be
established, and neither is evidence for T1–T3.

#### 8.5.1 Kernel support guard (N35)

`/proc/locks` format and semantics are verified per kernel build, not per
release string: a custom or downstream kernel can report the same `uname`
release with different `/proc/locks` behaviour. T4 requires all of:

1. **Host declaration:** `/etc/strata/kernel-identity.json`, written by the
   NixOS gitops module into the store (root-owned, immutable): schema,
   the configured kernel's release (`modDirVersion`), machine and store
   path. It must resolve into `/nix/store`, be a regular root-owned file
   without group or other write access, and decode strictly. It describes
   the **configured** kernel, not the running one.
2. **Running kernel, self-reported:** `uname(2)` release and machine, and
   the GNU build-id of the running kernel image from `/sys/kernel/notes`
   (exactly one 20-byte `GNU` `NT_GNU_BUILD_ID` note; notes parsed
   strictly).
3. **Support list:** an explicit entry (release, machine, build-id, kernel
   store path) compiled into Strata whose store path equals the
   declaration's, whose release and machine equal both the declaration's
   and `uname`'s, and whose build-id equals the running kernel's.

Initial list: Linux 6.18.64, x86_64, build-id
`4c9e95a93b62e51e32666b026a5b77da8a4b63ed`,
`/nix/store/qpbd6dabgk9zhg2i8f47shfkl89i5ag4-linux-6.18.64` (nixpkgs
`2786a2a7` `linuxPackages.kernel`; the VM tests and the reference host use
it). Missing, unreadable or malformed identity, a declaration that
disagrees with the running kernel (another kernel booted, or not rebooted
after a kernel change), and any kernel not listed → not established. No
arm64 entry exists: arm64 has not been verified at runtime (cross-compiled
and qemu-user results don't count). An entry is added only after the
kernel-change procedure in the implementation notes.

**Limits.** The build-id is the running kernel's own statement; the kernel
is inside the trusted computing base. The declaration is not proof of the
running kernel; the build-id comparison is what ties the running image to
the verified build.

#### 8.5.2 PID-namespace visibility (N36, hard gate)

**Requirement [C] (Linux 6.18.64).** `locks_show` skips every lock whose
owner PID translates to 0 in the PID namespace of the procfs superblock
being read (`fs/locks.c` `locks_show`, `locks_translate_pid`). The owner PID
is the global TGID of the task that took the lock (`flock_make_lock`:
`flc_pid = current->tgid`). In the **initial** PID namespace the
translation returns it unchanged, so every local lock with a positive owner
is listed **whatever namespace its owner is in** (nix-daemon, its
per-connection workers, sandboxed builders, or an exited owner whose open
file description lives on). In any other namespace, locks of owners not
visible there are hidden, and a held lock can look absent. So T4 requires:
**the procfs instance used for `/proc/locks` belongs to the initial PID
namespace.** The daemon's and workers' own namespaces then don't affect
visibility ([D] VM: nix-daemon with `PrivatePIDs=yes`, and a holder in a
child namespace, were both seen holding their locks).

**Check** (from one `/proc` descriptor opened `O_PATH | O_DIRECTORY |
O_NOFOLLOW`, the same instance `/proc/locks` is opened from):

1. `/proc` is procfs (`fstatfs` type `PROC_SUPER_MAGIC`).
2. `self/ns/pid` is on nsfs (`NSFS_MAGIC`) and its inode is
   `PID_NS_INIT_INO` (`0xEFFFFFFC`, uapi `include/uapi/linux/nsfs.h`):
   the observer's PID namespace is the initial one. This is a kernel ABI
   identity; dynamically allocated namespace inodes start at `0xF0000000`
   (`fs/proc/generic.c`), so no other PID namespace can have it.
3. `readlinkat(/proc, "self")` resolves, and equals `getpid()`: the
   observer is visible in the procfs instance's namespace. A task of the
   initial namespace is visible only in the initial namespace
   (`pid_nr_ns`), so with step 2 this proves the procfs instance belongs to
   the initial namespace. On its own it proves only procfs consistency.
4. Supplementary: `NSpid` in `self/status` is exactly one value equal to
   `getpid()`. On its own it proves only that the observer's level equals
   the procfs level ([D] VM: a nested controller had `NSpid` `1` =
   `getpid` = `/proc/self`; only step 2 refused it).

**Procfs-instance association ([C] Linux 6.18.64).** Each procfs mount is
its own superblock (`fs/proc/root.c` `proc_get_tree` → `get_tree_nodev`)
whose `pid_ns` is fixed at mount time: the mounter's active namespace
(`proc_init_fs_context`), or a descendant named by the `pidns=` option
(`proc_parse_pidns_param`, which requires `CAP_SYS_ADMIN` over it). It can
therefore differ from the observer's namespace (a bind mount keeps the
superblock). Through an instance, `self` resolves to
`task_tgid_nr_ns(current, proc_pid_ns(sb))` or fails with `ENOENT`
(`fs/proc/self.c`); `<pid>` directories are looked up in the instance's
namespace (`fs/proc/base.c` `proc_pid_lookup`); `self/ns/pid` reports the
*task's* active namespace (`fs/proc/namespaces.c` → `ns_get_path`); and
`/proc/locks` filters by the instance's namespace (`locks_show`). Step 2
fixes the observer's namespace as the initial one (level 0); step 3 then
requires the observer to be visible in the instance's namespace, which
`pid_nr_ns` allows only for that namespace's level ≤ 0, i.e. the initial
namespace (`kernel/pid.c`; child levels are parent + 1,
`kernel/pid_namespace.c`). So steps 2 and 3, read through the same
descriptor `/proc/locks` is opened from (and tied by `st_dev`), establish
the **instance's** namespace, not only the observer's.

**Adversarial check ([D] VM, executed).** A procfs mounted by root with
`pidns=` of a child namespace was bind-mounted over `/proc` for an observer
in the initial namespace (production `lockobs.Source`, literal `/proc`), and
separately given to the real controller unit with `BindReadOnlyPaths=`
(its seccomp filter and `ProtectProc=invisible` in force). Through that
instance `/proc/locks` was empty while root's listed the held planned lock;
`readlinkat(self)` failed with `ENOENT`, the prerequisites couldn't be
read, and T4 was not established before any `/proc/locks` read by the
observation. The inverse (an observer in a child namespace with the initial
procfs) was refused by step 2.

The controller reads nothing of another process: `ProtectProc=invisible`
and the N19 boundary are unchanged, and no attestation change is required
for visibility. A root-attested daemon PID-namespace identity (N37) is
**deferred** defence in depth: the source analysis and the VM showed no
visibility gap that it would close.

**Disposition (2026-11-29):** N34 accepted (unit and full `ObserveT4`
path); N35 accepted for Linux 6.18.64 x86_64 with the compiled build-id and
store path only; N36 accepted to the level shown here (source analysis,
unit tests, and the executed VM cases including the adversarial
procfs-instance case); N37 deferred. None of these is integration with
build execution, physical validation (P1) or arm64 support.

**Residual [C].** Locks whose owner PID is 0 (kernel-internal, for example
lock managers serving remote clients) are hidden in every namespace; Nix's
output locks are `flock(2)` by a userspace task (positive TGID), so they are
always listed. A store directory on a filesystem exported to remote lock
clients is not supported.

#### 8.5.3 Read strategy (decision kept)

T4 uses one bounded snapshot: one `read()` with a 1 MiB buffer, the next
`read()` returning 0 bytes, content shorter than a page. A short read (the
next read returns data) or a page or more of content → not established. A
bounded read-until-EOF is **rejected**: each `read()` is a separate locked
pass positioned by record index, so concatenated reads mix snapshots and
can miss a continuously held lock or duplicate one ([C] §8.3; [D] K1), and
two identical multi-read observations can't prove a stable snapshot
because the kernel exposes no change counter. If P1 shows that a sub-page
`/proc/locks` isn't regularly attainable on hv-02, an alternative T4 design
is a separate architecture decision taken after P1; the read is not
weakened.

## 9. T1 paths, start gate, resolution and admission

### 9.1 Start gate and Path A

**Start gate (D12).** After the BUILDING record is journaled, the controller
starts the client through its own binary in gate mode with fd 3 and
`STRATA_BUILD_ID=<id>`, journals `GATE {pid, startTicks, bootId}` durably,
then releases the gate (journal `GATE_RELEASED` after the write to fd 3),
which `execve`s `nix-store`. [D] PID and start time are unchanged across
`exec`. No `GATE` record means Nix never started (step outcome
`not-started`, §12.4); a `GATE` record without `CLIENT_EXIT` means Nix may
have started (`uncertain`).

*Implemented (5b-6, implementation notes Increment 13):* the gate process
is `strata-controller build-gate` (it re-validates every argument and
needs exactly one release byte on fd 3), and `GATE` also records the
controller `invocation` that started it (N50, for Path B's B1/B2).

*N50 (accepted 2026-12-01; implementation notes Increment 14):* the
invocation is the controller's `INVOCATION_ID`, accepted only if it is a
well-formed systemd ID (32 lowercase hex) **and** equals the
`InvocationID` systemd reports for `strata-controller.service` at that
moment; otherwise realisation is refused before `GATE` (nothing written,
Nix not started). At recovery, B1/B2 hold only if the current invocation
passes the same check and differs from the recorded one. A `GATE` with a
missing or malformed pid, start ticks, boot ID or invocation establishes
none of B1–B4. The invocation is supplementary: it never replaces PID,
start ticks and boot ID (B4) or the marker scan (B5), and never proves
gate or client termination by itself.

**Path A:** `cmd.Wait` returned for this client, with PID, start ticks, boot
ID and exit status or signal journaled (`CLIENT_EXIT`).

### 9.2 Path B and B5

**Path B** (after a controller restart; an alternative proof, not
`cmd.Wait`); T1 only if all of B1–B6 are established independently:

| # | Condition | Notes | Label |
|---|---|---|---|
| B1 | previous invocation finished stopping | unit active under a new `InvocationID` | [S] → S8 |
| B2 | previous invocation not current | `InvocationID` differs from the record | [S] → S8 |
| B3 | no previous-invocation process in the unit cgroup | `cgroup.procs` = `{self}` at startup | [D] readable (S4); [S] → S8 |
| B4 | recorded client identity absent | PID missing, or (start ticks, boot ID) differ; or no identity (no `GATE` record) | [S] → S8 |
| B5 | supplementary: no visible process carries the marker | complete scan, below; only `clean` establishes B5 | [D] same-uid `environ` readable, non-dumpable unreadable, other uid invisible (S4); [S] → S8 |
| B6 | association | all results journaled with build ID, invocations and boot IDs | Strata |

**B5 scan.** Scope: processes whose real, effective, saved or filesystem UID
(`/proc/<pid>/status` `Uid:` line) equals the controller's UID. (The client
runs with that UID and executes nothing setuid; processes of other UIDs are
invisible under the controller's `/proc` restrictions and outside B5's
scope, which is why B5 is supplementary.) The scan must:

1. **Enumerate the complete listing:** read `/proc` with `getdents64` until
   it returns 0; any error → `ambiguous`.
2. **Confirm self-presence:** the scanner's own PID is in the listing and its
   own `environ` is read successfully by step 4 (it must not contain the
   marker; if it does → `found`).
3. **Identify the scope:** for every numeric entry, read `status`; `ENOENT`
   or `ESRCH` → the PID is *vanished* (step 6); any other error, or an
   unparseable `Uid:` line → `ambiguous`. Record start ticks from `stat`.
4. **Read each in-scope `environ` completely:** read to EOF with a 4 MiB
   bound; the content must be empty or end with NUL. A zombie (`stat` state
   `Z` or `X`) has exited and is recorded as terminated. `EACCES`, `EPERM`
   (for example non-dumpable), `EIO`, exceeding the bound or a missing final
   NUL → `ambiguous`; `ENOENT`/`ESRCH` → vanished.
5. **Detect markers:** split on NUL; an entry exactly
   `STRATA_BUILD_ID=<id>` → `found` (a copied marker, for example in an
   operator's shell, is `found` too; the marker is not a secure identity).
6. **Rescan:** list `/proc` again. Every vanished PID must be absent, or
   present with different start ticks (PID reuse, then scanned as a new
   process). Every PID in the new listing that wasn't scanned with the same
   start ticks is scanned (steps 3–5). Repeat until a pass adds nothing, at
   most 3 passes; still unsettled → `ambiguous`.
7. **Bound:** the whole scan finishes within 10 s; otherwise `ambiguous`.

**Outcomes:** `clean` (every condition above held and no marker was found),
`found`, `ambiguous`. The outcome and its counts (listed, in scope, read,
vanished and confirmed, zombies, reasons) are journaled. Only `clean`
establishes B5; `found` and `ambiguous` prevent Path B from establishing T1.
A marker's absence is never inferred from an environment that couldn't be
read.

A changed boot ID establishes B3 and B4 only; it never establishes B5, T1,
T2 or T3. B5 is evaluated independently after a reboot, and a reboot alone
never unblocks the build execution domain. The marker gives no protection
against equally or more privileged processes.

**Tests [I]:** unreadable environment (non-dumpable same-UID process) →
`ambiguous`; partial read (fixture without final NUL, bound exceeded) →
`ambiguous`; a PID disappearing between listing and read, confirmed gone by
the rescan → not ambiguous; one that reappears with the same start ticks →
rescanned; a listing error injected → `ambiguous`; scanner's own PID missing
(fixture) → `ambiguous`; a copied marker in an unrelated process → `found`;
scan timeout → `ambiguous`; zombie with the marker's parent gone →
terminated; a reboot with every other condition met → B5 still evaluated.

### 9.3 Resolve

`POST /api/v1/nodes/{node}/builds/{id}/resolve` (`strata host resolve <id>`;
contract §13). It evaluates T1 (Path A if journaled, otherwise all of
B1–B6), T2/T3 by the idle rule and T4 (§8), with `nixGate` exclusive (§2.1,
row 10); anything not established → 409 `not-established` naming the
conditions; classification and roots unchanged (the refused attempt is
audited, and journaled as `RESOLVE_REFUSED` with its observations).
Otherwise: T5; `RESOLUTION {conclusion, evidence sha256}` is journaled; then
`ROOTS_RELEASE_INTENT`; the roots are released; then `ROOTS_RELEASED`.
Startup recovery completes any release with an intent and no completion
(release is idempotent: removing an absent link is success). The build stays
UNCERTAIN (resolved), never SUCCEEDED. Admission reopens only when
`ROOTS_RELEASED` has been journaled (§9.4).

**Lifetime, interruption and retry (stage 5b-8a-D6; decision D6 of the 5b-8 review, 2026-12-02).** An accepted
resolve runs in the controller's context, never the request's, and holds
the resolve/recover-root lock (`busy` for others) until its outcome is
journaled and materialised:

- A **client disconnect** ends only the request (`503 detached`, in the
  audit line); the resolve continues to its outcome, which the build's
  record shows (`resolution`, `lastResolve`) and a repeated resolve reports.
  A request that ended before acceptance starts nothing (`not-accepted`).
- A **controller shutdown** cancels it. The window checks the cancellation
  before every observation (its sleep is cancellable). If the evidence is
  not complete (before or during the window, or before T5 answered), the
  attempt ends `RESOLVE_INTERRUPTED {uid, reason: controller-shutdown,
  stage, observed}` → `503 interrupted`: an incomplete observation, never
  evidence and never a refusal; no T5 after an interrupted window. Evidence
  completed before the cancellation is complete evidence (completeness
  decides, not the clock). While shutting down nothing is accepted
  (`503 unavailable`). Shutdown waits for the record; a kill leaves no
  record.
- **Acceptance is linearised with shutdown.** Accepting a resolve
  (registering it with the controller's shutdown tracking) and the
  shutdown's transition (no more acceptance) are mutually exclusive
  steps: every resolve is either refused because the shutdown came first
  (nothing registered, nothing journaled) or accepted and registered
  before the shutdown's transition, so the shutdown waits for its outcome.
  No accepted resolve escapes shutdown tracking.
- **Only `RESOLUTION` precedes a release of roots.** `RESOLVE_REFUSED` and
  `RESOLVE_INTERRUPTED` are history: no replay derives a resolution, a
  release or admission from them. Startup recovery settles nothing for
  them: the build stays unresolved UNCERTAIN with its roots, blocking.
- **Retry** is a new attempt that observes T1–T5 afresh; nothing of an
  earlier attempt is read. Each ended attempt has exactly one record,
  numbered in its `attempt` field (1 + the earlier `RESOLVE_REFUSED` and
  `RESOLVE_INTERRUPTED`). The evidence is the first unused
  `resolution/<n>.json`, named by `RESOLUTION {…, n}`; a stopped attempt's
  uncommitted file is kept and never read (a historical `RESOLUTION`
  without `n` means 1).

Crash boundaries: implementation notes, Increment 18.

### 9.4 Admission (D10)

The build execution domain is the host, its nix-daemon and its store;
controller-wide today; independent per-node domains are never inferred from
node IDs. One build at a time in the domain.

**Rule.** A new build is admitted only if, in its domain:

1. no build is in progress (PENDING, VALIDATING, PLANNING or BUILDING, or
   terminal with its evidence and classification not yet committed) →
   otherwise `409 busy`;
2. **no unresolved UNCERTAIN build exists, whatever its T1–T4 status** →
   otherwise `409 refused-orphan-build`; and
3. no build journal is `journal-corrupt` (§12.3) → otherwise
   `409 refused-orphan-build`.

T1 alone is not enough: after the client exits, the daemon worker or builders
may still run (T2, T3), so an UNCERTAIN build with T1 can still occupy the
domain. Even with T1–T4 established, the build stays blocking until it is
resolved, because only resolution records that conclusion (with T5) and
releases its roots under §9.3.

**Reopening.** Admission reopens for a blocking build only after a
successful, authorised resolution (§9.3) has completed: T1–T4 established in
the resolution's own observation, T5 performed, `RESOLUTION` journaled, the
roots released and `ROOTS_RELEASED` journaled. A resolution interrupted after
`RESOLUTION` keeps admission blocked until startup recovery completes the
release. Nothing else reopens it: not a refused or failed resolution (no
change to admission), not a reboot or changed boot ID, not a controller or
daemon restart, not a valid output, not elapsed time. Roots and records of a
blocking build stay protected until §9.3 releases them (§11.4).
Root-registration state (§11.5.2) neither adds nor removes a block: an
unresolved registration of a non-blocking build doesn't block, and a
recovered, settled or released root of a blocking build doesn't reopen.

Replies name the blocking build and condition (§14); the status field
`buildAdmission` (§13.2) reports `busy` or `blocked` with the build and
reason.

**Tests [I] (AD1–AD6):**

| # | Domain state | Expected |
|---|---|---|
| AD1 | unresolved UNCERTAIN, T1 not established | refused `refused-orphan-build`; `buildAdmission` `blocked` |
| AD2 | unresolved UNCERTAIN, T1 established, T2 not established | refused `refused-orphan-build` |
| AD3 | unresolved UNCERTAIN, T1 established, T3 not established | refused `refused-orphan-build` |
| AD4 | unresolved UNCERTAIN, T1–T4 established in its evidence, not resolved | refused `refused-orphan-build` |
| AD5 | the build of AD4 after a successful resolution (`ROOTS_RELEASED` journaled) | admitted |
| AD6 | a `journal-corrupt` build | refused `refused-orphan-build` |

Each refusal case also asserts that the blocking build's record, journal and
roots are unchanged, and that a refused resolve, a reboot (changed boot ID)
and a controller restart leave admission blocked; AD5 also asserts that a
resolution interrupted between `RESOLUTION` and `ROOTS_RELEASED` keeps
admission blocked until startup recovery completes the release.

## 10. Daemon-effective configuration attestation

### 10.1 Limitation (pinned source)

No interface lets a client read the running daemon's in-memory settings: the
worker protocol has no settings query, and a client's settings are applied
per connection with restricted settings ignored for untrusted clients
(`libstore/daemon.cc:218-294`) [C]. A client's own view isn't daemon
evidence: [D] S5, the controller's view lacked a token the daemon's files
carried (an unreadable include is silently skipped, `configuration.cc:151`
[C]); [D] K4, root's own `nix config show` reported `use-cgroups = false`
while the daemon (with `NIX_CONFIG` in its environment) used `true`.

What the pinned source establishes [C]: every Nix process, the daemon
included, loads its settings once at initialisation (`initNix` →
`initLibStore` → `loadConfFile`, `libmain/shared.cc:163-171`,
`libstore/globals.cc:583-591`): `$NIX_CONF_DIR/nix.conf` (default
`/etc/nix`), then the user files (`NIX_USER_CONF_FILES`, else
`$XDG_CONFIG_HOME/nix/nix.conf` and each `$XDG_CONFIG_DIRS/nix/nix.conf`),
then `NIX_CONFIG` (`globals.cc:111-136`, `libutil/users.cc:37-49`); the home
directory falls back to the passwd entry when `HOME` is unset or not owned
(`users.cc:31-56`); `include` and `!include` resolve relative to the
including file (`configuration.cc:135-155`); later sources override earlier
ones; command-line `--option` overrides all (`libmain/common-args.cc:42`);
local settings are one global object, not overridden by store parameters
(`local-settings.hh:166-176`, `local-store.cc:78-81`); per-connection
workers are forks of the daemon (`nix/unix/daemon.cc:338-385`) and
inherit its settings. `nix config show` opens no store and contacts no
daemon (`CmdConfigShow : Command`, `nix/config.cc:27`).

The daemon's effective values are therefore **derived** by running the
daemon's own Nix binary with the daemon's exact startup context over sources
proven unchanged since the daemon started. They are not **observed** in
daemon memory. Two values are additionally **observed** from the running
daemon: `use-cgroups` (cgroup placement) and the controller's trust status
(handshake). Client-side `nix config show` is never authoritative.

### 10.2 Producer

A Strata NixOS module drop-in on `nix-daemon.service`:
`Type=exec`; `ExecStartPost=-<strata-nix-attest>`;
`ExecStopPost=-<strata-nix-attest --invalidate>`. With `Type=exec`, systemd
runs `ExecStartPost` only after the main process has executed its binary
(systemd semantics [S]; [D] K3: socket activation still worked; in 30
restarts each, `ExecStartPost` saw `/proc/$MAINPID/exe` already the Nix
binary under both `Type=simple` and `Type=exec`; a producer exiting 1 left
the daemon active). As a second guard, step 2 polls (up to 2 s) until
`/proc/<MainPID>/exe` is the expected binary. Steps; any failure → remove
temporary files, publish nothing, exit non-zero:

1. Remove the previous attestation and temporary files.
2. **Startup context (observed).** `$INVOCATION_ID` and `$MAINPID` (both
   provided to `ExecStartPost`, [D] K3) must equal `systemctl show -p
   InvocationID,MainPID,ExecMainPID`. **Daemon binary (N20):** the
   configured `nix.package` may be a wrapper over a component package ([D]
   VM: the pinned `nix` is one), so `<nixbin>` = `realpath(<nix.package>/bin/nix)`,
   which must be `/nix/store/<one component>/bin/nix`; the unit's
   `ExecStart` path must be `<package of nixbin>/bin/nix-daemon` and resolve
   to `<nixbin>`. From `/proc/<MainPID>`: `exe` must be `<nixbin>`;
   `cmdline` exactly `nix-daemon --daemon` (argv[0] `nix-daemon`, no other
   argument, [D] K3); `environ` read into memory; start ticks and boot ID
   recorded and checked against `ExecMainStartTimestampMonotonic` (§10.4,
   identity contract below). Both `nix.package` and `<nixbin>` are recorded.
3. **Environment (observed).** Every variable name must be in the allowlist
   below; `NIX_CONFIG`, `NIX_CONF_DIR`, `NIX_USER_CONF_FILES`,
   `NIX_STATE_DIR`, `NIX_STORE_DIR`, `NIX_REMOTE`, `NIX_CONFIG_HOME` (N23,
   [C] `users.cc` `getConfigDir`), `XDG_CONFIG_HOME`, `XDG_CONFIG_DIRS` and
   `HOME` must be absent. Values are never written,
   except that `PATH` must equal the unit's `Environment=PATH`.
4. **Sources** (§10.3) recorded.
5. **Unchanged since start:** every non-store source and every recorded
   ancestor directory and symbolic link has `ctime` ≤ `ExecMainStartTimestamp`
   (§10.4).
6. **Derived values.** Run `<nixbin> --extra-experimental-features
   nix-command config show --json` as root (the flag is required by the
   pinned binary; it only adds `nix-command` to the reported experimental
   features, N21) with an environment equal to the daemon's (from step 2,
   `NOTIFY_SOCKET` removed), working directory `/`, no other arguments;
   read the output into memory;
   keep only the allowlisted fields (§10.5); discard the rest.
7. **Re-check:** repeat steps 4–5 and require identical metadata; re-read
   the unit properties, `exe`, the start ticks and the boot ID and require
   them unchanged.
8. Write the document to a root-only 0600 temporary file, `fchown`
   root:`strata-controller`, `fchmod` 0640, re-read the unit properties and
   require the identity contract to hold (below), rename to
   `/run/strata-nix-attest/config.json` (directory root:`strata-controller`
   0750), fsync the directory. `complete: true` only if every step succeeded.

**Environment allowlist (observed, [D] K3, VM).** Systemd-injected:
`INVOCATION_ID`, `JOURNAL_STREAM`, `LISTEN_FDS`, `LISTEN_PID`,
`LISTEN_FDNAMES`, `LISTEN_PIDFDID`, `SYSTEMD_EXEC_PID`,
`MEMORY_PRESSURE_WATCH`, `MEMORY_PRESSURE_WRITE`, `IO_PRESSURE_WATCH`,
`IO_PRESSURE_WRITE`, `USER`. From the unit (`nix-daemon.nix:306-311`):
`CURL_CA_BUNDLE`, `LOCALE_ARCHIVE`, `PATH`, `TZDIR`. From the service
manager environment: `LANG`. None of these is read by Nix's configuration
loader (§10.1). `HOME` was absent, so the passwd home (`/root`) applies. Any
other name (for example proxy variables from `networking.proxy`, or
`nix.envVars`) makes the attestation incomplete until it is evidenced and
added; hv-02's actual environment is captured by P5.

### 10.3 Source tracking

- **Paths:** `/etc/nix/nix.conf`; the candidate user files computed with
  Nix's rules from the daemon environment (with K3's environment:
  `/root/.config/nix/nix.conf` and `/etc/xdg/nix/nix.conf`); every included
  file, resolved relative to its including file.
- **Resolution chains:** for each path, every component that is a symbolic
  link is recorded with `lstat` (path, `dev`, `ino`, `ctime`) and its
  `readlink` target, then the final real path. Store paths are identified by
  their real path (immutable content); non-store final files record `dev`,
  `ino`, `size`, `mtime`, `ctime`.
- **Missing candidates and `!include` targets:** recorded as missing with the
  nearest existing ancestor directory (path, `dev`, `ino`, `ctime`) and the
  first missing component. A missing mandatory `include` → incomplete (Nix
  would have failed). An existing but unreadable file → incomplete.
- **During the observation:** steps 4 and 7 must give identical metadata.

### 10.4 Clock sources

- **Monotonic (boot-relative):** `ExecMainStartTimestampMonotonic`
  (CLOCK_MONOTONIC, µs); `/proc/<pid>/stat` field 22 (start time in clock
  ticks since boot; `sysconf(_SC_CLK_TCK)`). Conversion:
  `start_mono_us = ticks × 10⁶ / CLK_TCK − (CLOCK_BOOTTIME − CLOCK_MONOTONIC)`
  (the offset read at check time). Accepted when
  `−(1 tick + 50 ms) ≤ start_mono_us − ExecMainStartTimestampMonotonic ≤ 1 tick`.
  [D] K3: −8.7 ms and −8.0 ms (the process starts at fork, slightly before
  systemd's timestamp); offset −7 µs (no suspend). A suspend between daemon
  start and the check changes the offset; the result is then refused.
- **Wall clock:** `ExecMainStartTimestamp` and file `ctime` (CLOCK_REALTIME)
  are compared only with each other. Monotonic values are never compared with
  wall-clock values.
- **Residual risk:** a backward wall-clock step between daemon start and the
  producer's run could hide a source change made in that window
  (milliseconds, since the producer runs at start). Root changing files and
  faking times is outside the threat model.
- **Process identity:** (PID, start ticks, boot ID) for the client and the
  daemon; never PID alone. For the daemon, the root producer observes it and
  the controller checks it through systemd (identity contract, below).

**Daemon identity contract (N19, option (b); implementation notes N19).**
The controller keeps `ProtectProc=invisible`, so it can't read the
daemon's `/proc` entry and never tries to; there is no fallback.

| | Producer (root) | Reader (controller) |
|---|---|---|
| Observed | systemd `InvocationID`, `MainPID`, `ExecMainPID`, `ExecMainStartTimestampMonotonic` (`T_mono`, µs, CLOCK_MONOTONIC), `ExecMainStartTimestamp` (`T_real`, µs, CLOCK_REALTIME); `/proc/<MainPID>/stat` start ticks; `off` = CLOCK_BOOTTIME − CLOCK_MONOTONIC; boot ID | systemd's current `InvocationID`, `MainPID`, `ExecMainPID`, `T_mono`, `T_real`; the current boot ID |
| Requires | `$INVOCATION_ID` = `InvocationID`; `$MAINPID` = `MainPID` = `ExecMainPID`; `−(1 tick + 50 ms) ≤ ticks × 10⁶/CLK_TCK − off − T_mono ≤ 1 tick`; all of these unchanged at step 7 and again immediately before the rename (step 8) | every recorded and current value present (non-empty, non-zero); recorded = current for `InvocationID`, `MainPID`, `ExecMainPID`, `T_mono`, `T_real`; `MainPID` = `ExecMainPID` on both sides; recorded boot ID = current; the recorded ticks, `off` and `T_mono` satisfy the window (consistency of the producer's evidence) |
| Records | `invocationId`, `mainPid`, `execMainPid`, `execMainStartMonotonicUs`, `execMainStartRealtimeUs`, `startTicks`, `bootMinusMonoUs`, `bootId` | — |
| Otherwise | no attestation | refused: missing, stale (another invocation), inconsistent or mismatched |

`InvocationID` alone is never sufficient. Within one invocation systemd's
`MainPID` is the process the producer verified as root; if that process
exits, the unit leaves the running state (`MainPID` 0, refused) and any
restart has a new `InvocationID`. Monotonic values are compared only with
monotonic values, wall-clock values only with wall-clock values.

### 10.5 Field sources and reader

Categories: **(1)** derived from configuration sources (§10.2 step 6);
**(2)** observed from the running daemon or its startup context; **(3)**
observed from systemd; **(4)** not establishable.

| Field | Required | Source | Validation |
|---|---|---|---|
| `invocationId`, `mainPid`, `startTicks`, `bootId` | match running unit | (3) + (2) | §10.2 step 2, §10.4 |
| `argv`, `nixPackage` | exact | (2) | `cmdline`, `exe` |
| `envNames` | allowlist; forbidden absent | (2) | §10.2 step 3 |
| `sources[]` | unchanged since start | (1) metadata | §10.3, §10.2 steps 5, 7 |
| `sandbox` | `true` | (1) | present in step 6 output |
| `sandboxFallback` | `false` | (1) | present |
| `useCgroups` | **`false`** | (1) **and** (2) | step 6 value `false` ([D] K4: key present, `{"value":false,"defaultValue":false,…}`); **and** the reader observes `MainPID` in the service cgroup's own `cgroup.procs` and no child cgroup named `nix-daemon` (a daemon with `use-cgroups` moves itself there before accepting connections, [C] `daemon.cc:262-279`; [D] K4: moved to `…/nix-daemon.service/nix-daemon`, builds in `…/nix-build-uid-30001`, both visible from the controller sandbox) |
| `storeDefault` (new, I3) | `true` | (1) **and** (2) | step 6 `store` value is the default local store (`auto`, or `local` with no `real`/`root` parameter), and `NIX_STORE_DIR` absent (§10.2 step 3); establishes `realStoreDir = /nix/store` for §8.1. The key's presence and default in the pinned binary's JSON are [I] (S5 tests) |
| `buildersEmpty` | `true` | (1); per connection the controller also sends `builders ''` [C] | both |
| `externalBuildersEmpty`, `preBuildHookEmpty`, `postBuildHookEmpty`, `buildHookIsDefault`, `runDiffHook = false` | as stated | (1) | booleans only |
| `impureEnvEmpty`, `allowedImpureHostDepsEmpty` | `true` | (1) | booleans only |
| `sandboxPaths` | only `/nix/store` sources | (1) | classified |
| `experimentalFeatures` | no `recursive-nix` | (1) | names only |
| `trustedUsers` | doesn't grant the controller | (1) **and** (2) | step 6 list; **and** the controller's `nix store info --json` reports `"trusted": false`, sent by the daemon in the handshake ([C] `daemon.cc:1087`, `store-info.cc:31-41`; [D] controller `{"trusted":false,…}`, root `Trusted: 1`) |
| daemon's in-memory values | — | (4) | not establishable; derived values stated as derived |
| `complete` | `true` | — | — |

A required value absent from the step 6 output, or unparseable, →
incomplete. The raw step 6 output, environment values (other than `PATH`
equality) and file contents are never written to disk, the journal, the API
or messages. Only allowlisted values are persisted.

`use-cgroups = true` is **unverified and unsupported**: the T2/T3 rules were
demonstrated only with `use-cgroups = false` (S4); a `true`, missing or
contradictory value refuses the build.

**Stale cgroup.** A child cgroup named `nix-daemon` left by an earlier
`use-cgroups = true` instance (possible when that instance's processes
survive a restart, `KillMode=process`) makes the check refuse. This is
intended fail-closed behaviour. ([D] K4: after a clean restart with no
surviving processes, systemd removed the child cgroup.)

**Reader** (controller). It doesn't re-inspect configuration source files:
the attestation describes the settings the running instance loaded, later
file changes take effect only through a daemon restart, and a restart gives
a new `InvocationID`. It verifies: the file is a regular file
root:`strata-controller` 0640, ≤ 64 KiB, opened with `O_NOFOLLOW`; strict
schema (unknown fields refused); `complete: true`; the daemon identity
contract above (no `/proc` access to the daemon, N19); the recorded
`nix.package` equals the configured one and `<nixbin>` and `ExecStart`
relate as in step 2 (N20); the producer-recorded source metadata is present and consistent
(every recorded `ctime` ≤ start); the required values above; the cgroup
corroboration; `nix store info --json` trust. Checked in PLANNING, in the
final check, before the client starts and after it exits (§2.1 step 2). Any
failure → `refused-configuration` (before BUILDING) or missing evidence
(after; row 1).

[D] S5 (prototype as `ExecStartPre`) and K3 (`ExecStartPost`, `Type=exec`):
the daemon always started; no acceptable file after a failed producer; a
killed producer left only a root 0600 temporary file; `ExecStopPost`
invalidated; a previous instance's file was refused by `InvocationID`;
`INVOCATION_ID` and `MAINPID` available; the secret appeared in neither the
attestation nor the journal; 5,000 reads during 20,000 replacements never saw
a partial file; the controller couldn't change daemon settings or the files.

**Tests [I]** (with the 13-case S5 matrix against the Go producer and
parser, as `ExecStartPost` with `Type=exec`; *the "13-case S5 matrix" is
superseded by owner decision Q3, 2026-12-23: the 28-row matrix of
[proposal](host-build-s8-c-proposal.md) §4, in which the groups below are
rows A01–A11*): client view differing from the
daemon's (root-only include; `NIX_CONFIG` in the daemon environment →
refused); includes (`include`, `!include`, relative, missing optional,
missing mandatory, unreadable); precedence (`nix.conf` overridden by a user
file; `extra-` appending; `--option` in `ExecStart` → refused); a source
changed after daemon start (`ctime` > start → incomplete) and a candidate
created or deleted after start (ancestor `ctime` → incomplete); a symbolic
link in a chain replaced; stale or mismatched `InvocationID`, `MainPID` or
start identity → refused; an unknown environment variable → incomplete;
`use-cgroups` false accepted, true refused, missing refused, step 6 `false`
with the daemon in a `nix-daemon` child cgroup refused; a non-default
`store` setting → refused; `nix store info` reporting trusted → refused; a
planted secret never in the attestation, journal, API or logs.

## 11. GC roots (C2)

### 11.1 Model

All PR 5b roots are **indirect roots** created through the daemon by the
unprivileged controller. This is the only kind available to it: the daemon
refuses `AddPermRoot` from untrusted clients and accepts `AddIndirectRoot`
([C] `libstore/daemon.cc:686-711`). `nix-store --indirect` is a no-op in the
pinned source ([C] `nix/nix-store/nix-store.cc:1207-1208`) and is not used;
every `--add-root` and `--out-link` root created by a client goes through
`IndirectRootStore::addPermRoot` ([C] `libstore/indirect-root-store.cc:20-45`).
Direct roots (a link inside `/nix/var/nix/gcroots/` itself) are not used by
PR 5b. (The future root executor's roots in `host-lifecycle.md` §11 are a
separate, later design.)

| Item | Path | Owner | Created by |
|---|---|---|---|
| Root directory | `/var/lib/strata-controller/gcroots/` (`<gcroots>`) | `strata-controller`, inside the 0700 `StateDirectory` | controller |
| Build root (top-level output) | `<gcroots>/builds/<id>` | `strata-controller` | `nix-store --realise … --add-root` after a successful build (§5.5) |
| Input roots (frontier, §5.2) | `<gcroots>/inputs/<id>/<base>` (one directory per build; the top-level `.drv` is `<base>` ending in `.drv`) | `strata-controller` | `nix build --out-link` (§5.3) |
| Nix automatic entry | `/nix/var/nix/gcroots/auto/<h>`, `h = nix32(sha1(<logical link path>))`, a symlink to the logical link | root (daemon) | the daemon, on `AddIndirectRoot` ([C] `libstore/gc.cc:47-52`) |

### 11.2 Discovery

The collector scans `/nix/var/nix/gcroots/`; for `auto/<h>` it reads the
target (the logical link path); if that exists and is a symbolic link whose
target is in the store, the store path is a root, recorded under the
**logical link path**; if the logical link doesn't exist, the automatic entry
is stale and the daemon unlinks it ([C] `libstore/gc.cc:242-263`). A root
whose store path is invalid is skipped ("skipping invalid root",
`gc.cc:219-226`). The daemon (root) reads the controller's 0700 state
directory; the path is the same in both mount namespaces
(`StateDirectory=strata-controller`).

Expected relations for a root of store path `P` at logical link `Lk`:

- `readlink(Lk) == P` exactly;
- `readlink(/nix/var/nix/gcroots/auto/nix32(sha1(Lk))) == Lk` (Nix-managed;
  observed in tests, never written by Strata);
- `nix-store --query --roots P` output contains the line `Lk -> P`
  ([D] S2 listed the logical link, not the automatic entry).

**The roots query is not a passive observation** ([D] K6, VR §17): it runs
the same root scan, so it **removes stale automatic entries** (a controller
query printed `removing stale link from "/nix/var/nix/gcroots/auto/…"` and
the entry was gone afterwards), and it writes diagnostics about **other**
roots (`skipping invalid root …`, `removing stale link …`) to **stderr**.
Strata therefore never treats the query as side-effect free, never runs it
merely to inspect state that it must preserve as evidence, and never
interprets its stderr (§11.3).

### 11.3 Root verification `V(Lk, P)`

All required: `lstat(Lk)` is a symbolic link owned by the controller's UID;
`readlink(Lk) == P`; `nix-store --check-validity P` exits 0; `nix-store
--query --roots P` lists exactly `Lk -> P` (row 7, §2.2). A missing
automatic entry shows up as the last condition failing.

**Stdout-only contract for the roots query.** The query must exit 0; its
**stdout** is parsed strictly as lines `<link> -> <store path>` (each line
ends in LF; `<link>` absolute; `<store path>` matches the store-path
grammar; any other stdout line is a parse failure → V fails), and V
requires that the set of lines whose store path is `P` contains `Lk -> P`
and no other line naming `Lk`. Other roots of `P` (another build's link,
a user's root) are permitted and recorded. **stderr is never parsed, never
used as evidence and never makes V hold or fail**; it is captured (bounded)
for the operator log only. A non-zero exit, a truncated stream or an
unparseable stdout line makes V fail (fail closed). [D] K6: stderr carried
diagnostics about unrelated roots while stdout was exact.

**Automatic entry.** Where V's result is used to settle an uncertain
registration (§11.5.1), Strata additionally requires
`readlink(/nix/var/nix/gcroots/auto/nix32(sha1(Lk))) == Lk` (read-only;
Strata never writes there). If the controller cannot read the entry, the
check fails closed. [I] 5b-4 VM test: the entry is readable from the
controller sandbox (K6 observed it as root only).

### 11.4 Creation, release and ordering

- **Creation:** only by the commands in §5.3 and §5.5, preceded by a
  `ROOT_INTENT` and followed by `ROOT_CREATED` journal records (§12.2). An
  existing link at `Lk` is never overwritten by a different target: Strata
  refuses if `Lk` exists unless `readlink(Lk) == P` (§5.3 guard 7; Nix
  would replace it). Links are never renamed.
- **A symlink alone is not proof of a GC root, and `ROOT_INTENT` alone is
  not proof that registration succeeded.** Nix creates the link
  (`<Lk>.tmp-<pid>-<n>`, then `rename`) **before** it registers the
  indirect root ([C] `indirect-root-store.cc:7-17, 41-42`); [D] K6: a
  registration killed after the `rename` left a link with the exact target
  and no automatic entry, and a following GC deleted the path. Only
  `ROOT_CREATED`, written after V holds, records a root.
- **GC during registration fails closed.** [D] K6: with the collector
  paused at `_NIX_TEST_GC_SYNC_1`, a registration blocked, the collector
  then deleted the path, and the registration failed (exit 1, "no
  substituter") **without creating a link**, twice; at `_NIX_TEST_GC_SYNC_2`
  it succeeded and the path survived. A failed registration is a refusal
  (§5.3, §5.4 re-plan); Strata never retries it by rooting a path that is
  no longer valid, and the refusal is never converted into success by
  recovery. ([D] S2 recorded success at sync point 1 for `nix-store
  --add-root`; that is one possible outcome, not a guarantee.)
- **Release:** `unlinkat` of each link the journal recorded as created
  (`ROOT_CREATED`; never an entry of an unresolved intent, §11.5.2)
  with the §11.7 directory rules (no link followed, nothing outside the
  build's own directory), then fsync of the directory; then cleanup of attributable
  temporary links (§11.7); then `rmdir` of the per-build `inputs/<id>/`
  directory **only if it is empty**. A non-empty directory is left in
  place and reported; it is never deleted recursively and unknown entries
  are never removed to make it empty. The automatic entry becomes stale and
  Nix removes it at its next root scan (§11.2). Strata never creates, edits
  or deletes entries in `/nix/var/nix/gcroots/`.
- **Durable publication and release (N45, accepted 2026-11-30).**
  *Invariant:* a durable `ROOT_CREATED` never precedes durable publication
  of both the logical link and its automatic entry, and a durable
  `ROOTS_RELEASED` never precedes durable removal of every released link.
  [C] Neither the Nix client (out-link: `createDirs`, temporary symlink,
  `rename`; `indirect-root-store.cc:7-17`) nor the daemon (automatic entry:
  the same `makeSymlink` in `auto/`, on `AddIndirectRoot`; `gc.cc:47-52`,
  `daemon.cc:701-706`) fsyncs; `syncParent` is used only by `writeFile`
  with `FsSync::Yes`. So, after the client exits 0 and its stream passes,
  Strata fsyncs every controller-owned directory from the state directory
  down to the link's directory (innermost first; Nix may have created any
  of them), then `/nix/var/nix/gcroots/auto` and its parent (root-owned),
  each opened `O_NOFOLLOW` and checked for type and owner; then V; then
  `ROOT_CREATED`. A failed fsync is a durability failure: no
  `ROOT_CREATED`, no `ROOT_FAILED`, the link is not removed, the intent
  stays unresolved and recovery re-verifies it (§11.5.1). At release,
  each released link's directory is fsynced after the `unlinkat`, also
  when the link was already absent (an earlier unsynced unlink), before
  `ROOTS_RELEASED`; a failed fsync leaves the release incomplete (no
  `ROOTS_RELEASED`; admission stays blocked after a `RESOLUTION`). The
  automatic entry of a released link is removed by Nix at its next root
  scan (stale, §11.2); Strata never touches `auto/`, so release durability
  covers the logical link only, which is what makes the entry stale.
  *Assumption:* directory fsync makes a directory's entries durable (Linux
  ext4, as on hv-02 and in the VM tests); fsync of a directory on a
  read-only bind mount (the controller's view of `/nix/var`) is permitted
  ([D] VM).
- **Reported separately:** *root release* (every created link of the build
  removed, `ROOTS_RELEASED`) and *temporary-link cleanup* (`complete` or
  `incomplete` with the remaining entry names, `TMP_CLEANUP`). Release
  completes even when cleanup is incomplete; cleanup is never reported
  complete while a known temporary entry remains.
- **Ordering.** For SUCCEEDED and FAILED builds: `TERMINAL` is journaled;
  then `ROOTS_RELEASE_INTENT {links}`; the input roots are released (and,
  for FAILED, the build root if present); then `ROOTS_RELEASED`. SUCCEEDED
  build roots are released only by retention, with the same intent and
  completion records. Unresolved UNCERTAIN builds keep all roots. Builds
  that end FAILED `interrupted-before-build` at startup have their input
  roots released the same way.
- **Retention:** the build roots of the three most recent SUCCEEDED builds,
  plus all roots of in-progress and unresolved UNCERTAIN builds. Records are
  always retained after roots are pruned; roots are what retention releases.
  Roots for target, previous and last-known-good systems of host deployments
  (M4) are distinct and belong to the executor (`host-lifecycle.md` §11).

### 11.5 Startup root recovery

Before the API is served, for every root a build's journal says should exist
(created and not released):

| Observation | Meaning | Action |
|---|---|---|
| `V(Lk, P)` holds | valid | none |
| `Lk` correct, `P` valid, not listed by `--query --roots` | the automatic entry is missing | re-register the same link to the same path with the §5.3 command and guards (protective only: it doesn't change what is rooted); journal `ROOT_REREGISTERED`; verify |
| `Lk` correct, `P` invalid | the target was collected although `ROOT_CREATED` was journaled: `P` was deleted by root (`--delete --ignore-liveness`) or the automatic entry was removed and a GC ran before startup. (A correct link to an invalid path **without** `ROOT_CREATED` is an interrupted registration, [D] K6, and is handled by §11.5.1, not this table.) | journal `ROOT_TARGET_INVALID`; no recreation (an absent output can't be re-rooted without building); shown in status |
| `Lk` missing | the link was removed outside Strata | journal `ROOT_MISSING`; **not** recreated at startup; shown in status; `recover-root` (§11.6) may recreate a SUCCEEDED build's root |
| `Lk` exists with another target, or isn't a symbolic link | tampering or a defect | journal `ROOT_MISMATCH`; nothing changed; the build is shown as needing attention; for an unresolved UNCERTAIN build the domain stays blocked |

This table applies to roots with a durable `ROOT_CREATED`. Interrupted
registrations (`ROOT_INTENT` without `ROOT_CREATED` or `ROOT_FAILED`) are
settled first, by §11.5.1. Interrupted releases (`ROOTS_RELEASE_INTENT`
without `ROOTS_RELEASED`) are completed (§11.4, §11.7). No startup action
removes the roots or evidence of an unresolved UNCERTAIN build, or creates a
root for a path whose logical link is missing.

### 11.5.1 Interrupted registration: `ROOT_INTENT` without `ROOT_CREATED`

**Rule.** A durable `ROOT_INTENT` without `ROOT_CREATED` (and without
`ROOT_FAILED` for the same link) is an **incomplete registration, not proof
that a GC root exists**. Startup recovery validates it and, where safe,
re-registers it; otherwise it settles it as not created or leaves it
unresolved. It never invents a root, never recreates a missing link and
never roots a collected or invalid output.

**Scope.** Input roots (`kind: input`, §5.3). These intents exist only
before the build's `BUILDING` record (§5.4 step 3); a build-root intent
(`kind: build`, §5.5) belongs to the realisation step and is settled with it
(§12.4; §21 item 10, decided: such an intent is never settled by
startup recovery, §11.5.2 rule 7).

**Sequence** (before the API is served, for each such intent, in journal
order; every Nix operation through `nixexec` with `nixGate` shared):

1. **Load and validate.** The build's journal verifies (§12.3); a
   `journal-corrupt` build is not touched (recovery unresolved). The intent
   parses; `path` (`P`) matches the store-path grammar without `^` or `!`;
   `link` (`Lk`) equals exactly `<gcroots>/inputs/<id>/<base(P)>` for this
   build's `<id>` from `registration.json`. Any mismatch → recovery
   **unresolved** (`RECOVERY {observed, decision: unresolved}`), nothing
   changed.
2. **Inspect without following links.** Open `<gcroots>`, `inputs` and
   `<id>` with `openat(…, O_PATH | O_DIRECTORY | O_NOFOLLOW)` from the
   state directory; each must be a directory owned by the controller's UID
   (otherwise unresolved). `fstatat(dirfd, base(P), AT_SYMLINK_NOFOLLOW)`.
   A missing `inputs/<id>` directory counts as an absent link.
3. **Link absent** (`ENOENT`): registration did not complete. Clean up
   attributable temporary links (§11.7). Journal and fsync `ROOT_FAILED
   {link, reason: "interrupted-not-created"}`. The step is `not-started`;
   no root is created.
4. **Link present:** it must be a symbolic link, owned by the controller's
   UID, with `readlinkat` equal to `P` **exactly** (byte equality).
   Otherwise — a regular file, a directory, another owner, another target —
   journal `ROOT_MISMATCH {link, observed}`; **nothing is changed** (the
   entry is preserved as evidence); recovery is **unresolved** and the
   build is shown as needing attention.
5. **Output validity, independently:** `nix-store --check-validity P`.
   - The command can't run or exits with an unexpected status → unresolved,
     nothing changed.
   - `P` invalid (collected, as [D] K6 showed after a GC) → journal
     `ROOT_TARGET_INVALID {link, path}`. `P` is **not** re-rooted and not
     recreated. The link was established in step 4 as Strata's own (this
     build's directory, controller-owned, target equal to the intent's
     path) and can't be a root of an invalid path ([C] `gc.cc:219-226`), so
     it is removed (`unlinkat`, fsync of the directory) and `ROOT_FAILED
     {link, reason: "target-invalid"}` is journaled. If removal fails →
     unresolved.
6. **Re-register** with the exact §5.3 command and **all** §5.3 guards,
   including the K5 monitor contract and the version guard. Guard 7 passes
   because the link already points to `P`; Nix's re-registration of an
   unchanged link is idempotent ([D] K5 case F, K6). `RECOVERY {observed,
   decision: "re-register"}` is journaled first. The original
   `ROOT_INTENT` remains the step's intent.
7. **Verify** `V(Lk, P)` (§11.3, stdout only) **and** the automatic entry
   (`auto/nix32(sha1(Lk))` → `Lk`) and `readlinkat(Lk) == P` again.
8. **Only then** append and fsync `ROOT_CREATED {link, path, recovered:
   true}`.
9. **Failure in 6 or 7** (guard refusal, monitor violation, non-zero exit,
   V or entry check failing): `P` is not re-rooted by any other means. The
   link, still established as Strata's own by step 4 (re-checked without
   following links), is removed and `ROOT_FAILED {link, reason}` journaled,
   as for a live registration failure (§5.3). If the link no longer
   satisfies step 4, or removal fails → `ROOT_MISMATCH` or unresolved,
   nothing further changed.
10. **Mismatching entries** are removed only when step 4's ownership and
    identity are established (Strata's own link, exact intended target);
    an entry with another target, type or owner is never removed
    automatically. Ambiguous ownership, identity or filesystem state fails
    closed (unresolved, preserved, reported).

**After settlement** every registration of the build is `completed`
(`ROOT_CREATED`), `not-started` (`ROOT_FAILED`) or **unresolved**. The
build's own state is decided separately, by its realisation step (§12.4),
as described next.

#### 11.5.2 Root-registration state and build-execution state are separate

Three things are tracked separately and never inferred from one another:

| State | Decided by | Records |
|---|---|---|
| **Build-execution state** | the realisation step only (§12.4): `GATE`, `CLIENT_EXIT`, Path B, `TERMINAL`, `RESOLUTION` | `STATE`, `TERMINAL`, `RESOLUTION` |
| **Root-registration state**, per intended link | the registration step only (§5.3, §11.5.1): `not-started`, `completed` or **unresolved** | `ROOT_INTENT`, `ROOT_CREATED`, `ROOT_FAILED`, `ROOT_MISMATCH`, `RECOVERY` |
| **Verified root** | `ROOT_CREATED` after V and the automatic-entry check (§11.3) | `ROOT_CREATED` |

Rules:

1. **Registration does not execute derivations** (§5.3, [D] K5). A
   registration that is proven `not-started`, or that is unresolved,
   establishes nothing about a Nix worker or builder of the build: it
   neither creates nor removes a D10 condition (§9.4). Admission is decided
   by §9.4 from build-execution state alone.
2. **An unresolved registration stays visible.** The build's status lists
   each unresolved intent (link, path, observation) as `root registration
   unresolved`, and the procedure runs again at every startup until it
   settles or an operator restores the expected state. It is never shown as
   a root and never counted by root verification, coverage (§5.4 step 6),
   SC8/SC10 or retention.
3. **Its output is not protected.** Strata treats the path named by an
   unresolved intent as **not** protected from garbage collection: no
   decision assumes it stays valid because a link exists (K6: a link without
   an automatic entry did not prevent collection). Its validity is checked
   when it is needed, never assumed.
4. **Operations respect it.** Root release (§11.4) releases only links with
   `ROOT_CREATED`; it never removes, and never reports as released, an entry
   of an unresolved intent; `ROOTS_RELEASED` states the links it released
   and the build status keeps the unresolved intents listed beside it.
   Temporary-link cleanup (§11.7) never removes the link `Lk` itself.
   `recover-root` (§11.6) is `not-eligible` while the build has an
   unresolved intent. Nothing relies on the path being valid because of the
   intent.
5. **D10 is independent.** If build execution is uncertain (realisation
   step `uncertain`, or `TERMINAL` UNCERTAIN unresolved, or
   `journal-corrupt`), §9.4 blocks admission **whatever** the root states:
   a settled, recovered or released root never weakens or reopens that
   block, and only §9.3 resolution does. Conversely, an unresolved
   registration of a build whose execution is not uncertain does not block
   admission (D10 is not broadened). With the ordering of §5.4 an input-root
   intent can only be unresolved in a build without `BUILDING`, whose
   realisation step is `not-started` (FAILED `interrupted-before-build`,
   not blocking); a journal in which such an intent coexists with `GATE`
   is classified by its realisation step (`uncertain` → UNCERTAIN,
   blocking) and its root intent stays unresolved, both reported.
6. **Recovery never changes the build outcome.** `ROOT_CREATED {recovered:
   true}` records a verified root only. It never changes `TERMINAL`, never
   turns UNCERTAIN into SUCCEEDED or FAILED, never supplies T1–T5 evidence
   and never resolves a build; the evidence snapshot and classification
   are unchanged by it.
7. **Build-root intents (`kind: build`) are not recovered** by §11.5.1
   (§21 item 10, decided 2026-12-01: this rule is final; no automatic
   re-registration, link removal, `ROOT_FAILED` or `ROOT_CREATED`). Such
   an intent without
   `ROOT_CREATED` is reported as `root registration unresolved`; it is never
   treated as recovered or as a verified root (the evidence's root
   verification is not set by startup), `recover-root` refuses it, and the
   build's state follows its realisation step and classification only.

**Tests [I] (RS1–RS5, 5b-4/5b-7; all PENDING):**

| # | State | Expected |
|---|---|---|
| RS1 | unresolved input-root intent (RC7) in a build without `BUILDING` | build FAILED `interrupted-before-build`; admission **admitted** (no D10 condition); the intent listed as `root registration unresolved`; release removes only created links and leaves the entry |
| RS2 | realisation `uncertain` (UNCERTAIN, unresolved) whose input roots were all `ROOT_CREATED`, one then re-registered by §11.5 | admission **refused** `refused-orphan-build`; the re-registration changes neither `TERMINAL` nor admission |
| RS3 | RS2 plus an unresolved intent | refused; both conditions reported independently |
| RS4 | unresolved intent; `recover-root` requested | 409 `not-eligible` naming the unresolved intent; nothing changed |
| RS5 | build-root intent without `ROOT_CREATED` after `CLIENT_EXIT` | reported unresolved; root verification not set by startup; `recover-root` refuses; state from classification only |

**Properties.**

- A symbolic link alone is not proof of a GC root; `ROOT_INTENT` alone is
  not proof that registration succeeded; only `ROOT_CREATED` after step 7
  records a root.
- A missing or invalid output is never recreated or re-rooted.
- **Idempotent and restartable:** every step is a read, or an action whose
  repetition has the same effect (re-registration of an unchanged link,
  `unlinkat` of a link that may already be gone), and the settled outcomes
  are journaled last. A crash at any point leaves an intent without a
  result again (or a settled intent), so the next startup repeats the
  sequence safely; a crash after the link was removed in step 5 or 9 but
  before `ROOT_FAILED` is settled at the next startup by step 3.
- Recovery never writes in `/nix/var/nix/gcroots/` and never follows a
  link while inspecting or removing.

**Tests [I] (RC1–RC8, 5b-4; all PENDING).** Fault injection at each point,
then startup recovery; each asserts the journal records, the link, the
automatic entry, `P`'s validity and that no build, substitution or canary
request occurs:

| # | Crash point / state before recovery | Expected settlement |
|---|---|---|
| RC1 | after `ROOT_INTENT`, before link creation (no link, no temporary link) | `ROOT_FAILED interrupted-not-created`; nothing created |
| RC2 | after temporary-link creation, before `rename` (`<Lk>.tmp-<pid>-<n>` → `P`, no `Lk`) | temporary link removed (§11.7); `ROOT_FAILED interrupted-not-created`; no root |
| RC3 | after `rename`, before `AddIndirectRoot` (`Lk` → `P`, no automatic entry, `P` valid) | re-registered; entry → `Lk`; V holds; `ROOT_CREATED recovered`; survives a GC |
| RC4 | after registration, before verification (`Lk` → `P`, entry present) | re-registration idempotent; V holds; `ROOT_CREATED recovered` |
| RC5 | after verification, before `ROOT_CREATED` is durable (the append torn or unsynced) | torn tail quarantined (§12.3); then as RC4 |
| RC6 | output collected before recovery (RC3's state, then GC) | `ROOT_TARGET_INVALID`; link removed; `ROOT_FAILED target-invalid`; `P` stays invalid; no re-root attempt (no registration process started) |
| RC7 | link target changed before recovery (`Lk` → another store path, and separately: a regular file, another owner) | `ROOT_MISMATCH`; entry unchanged; unresolved; not released; same result at the next startup |
| RC8 | automatic entry missing while `P` stays valid (entry deleted by root after RC4's state) | re-registered; entry recreated (same name); `ROOT_CREATED recovered` |

Plus: a crash injected **during** recovery after each of steps 5, 6, 7 and
9 → the next startup reaches the same settlement (idempotence); the version
guard failing during step 6 → link removed, `ROOT_FAILED`, no other
registration; the automatic entry unreadable → step 7 fails closed.

### 11.6 `recover-root` (operator operation, I5)

`POST /api/v1/nodes/{node}/builds/{id}/recover-root` (§13). It recreates the
**build root** of one build, only if all of these are established:

1. The build's journal verifies (§12.3: chain, head, no corruption), and
   `record.json` equals the journal's replay.
2. The journal's `EVIDENCE` snapshot hash matches the snapshot file, and the
   `TERMINAL` record is SUCCEEDED with that evidence (SC1–SC10 recorded).
3. `registration.json` binds this node, the repository, commit, target epoch
   and generation, and the build execution domain the controller serves now.
4. The output path to root equals `registration.json`'s output path and the
   path SC8 recorded.
5. `nix-store --check-validity` reports the path valid now.
6. The build is within retention (§11.4): one of the three most recent
   SUCCEEDED builds.
7. The build's root was not released by retention or superseded
   (`ROOTS_RELEASED` for the build root absent), the build has no
   unresolved root intent (§11.5.2), and the logical link is
   missing or its automatic entry is missing (otherwise there is nothing to
   do: 200, `changed: false`).
8. The root is recreated with the §5.3 mechanism and guards at the original
   logical path `<gcroots>/builds/<id>`.
9. `V(Lk, P)` holds afterwards.

Any condition missing or ambiguous → 409 `not-eligible` naming it, nothing
changed. It never applies to FAILED, UNCERTAIN or resolved builds, never
roots a path other than the recorded output, and never builds. Each
attempt is audited and journaled (`ROOT_RECOVERED` or
`ROOT_RECOVERY_REFUSED`). History and show requests are read-only and never
create, repair or remove roots.

**Serialisation and lifetime (Increment 23).** Conditions 6 and 7 and the
recreation are one check-then-act: `recover-root` holds the
resolve/recover-root lock for the whole sequence, and retention (§11.4)
takes the same lock for its whole pass, so a root retention released is
never recreated, and a recovered root is released by a later retention
(journaled after `ROOT_RECOVERED`). A recovery attempted while retention
runs is `busy`. It is accepted at the shared acceptance point with the
controller's shutdown (§5.4, §9.3): while shutting down `503
unavailable`, nothing journaled; once accepted, the shutdown waits for
it. It runs in the request's context: a client disconnect or the
shutdown makes its Nix registration fail and it ends refused, or, if
killed, startup recovery settles its intent (§12.4).

[D] (S2, with `nix-store --realise --add-root` on outputs, the same
`addPermRoot` path): roots survive `nix-store --gc` and
`nix-collect-garbage -d`; re-adding reuses the automatic entry; a removed
link's entry and output are collected; re-rooting a collected output fails
without a link; at both GC synchronisation points the newly rooted path
survived and unrooted controls were collected; an interrupted build left no
link; a stale root is detectable. [D] K6 (VR §17) shows the same with `nix
build --out-link` for `.drv` and output roots, across a controller restart,
a daemon restart and a reboot, plus the interruption states that §11.4,
§11.5.1 and §11.7 now handle and the fail-closed sync point 1 outcome.

*Implemented (5b-7):* condition 7's unresolved-intent part is checked
first, so that RS4's reply names the intent whatever the build's state (an
unresolved input-root intent exists only in a build that never reached
`BUILDING`, §11.5.2 rule 5, i.e. a FAILED build). A refused attempt is
journaled `ROOT_RECOVERY_REFUSED {uid, condition}` and changes nothing
else. The intent of the operation is `RECOVERY {decision: recover-root,
uid, link, path}`, journaled before Nix runs; an interrupted attempt is
settled at startup by V only (§12.4: holds → `ROOT_RECOVERED`; otherwise
`ROOT_RECOVERY_REFUSED`, the operator may retry). The attestation is
required unchanged around the re-registration (N53). It applies to build
roots of both kinds (`build`, realised; `output`, no-op, §11.8). Startup
(§11.5 row 2) re-registers a created root of any kind whose automatic
entry is missing, with the same attestation check.

### 11.7 Temporary links of interrupted registrations

**Origin [C].** Before the `rename`, Nix creates the link under the name
`<Lk>.tmp-<pid>-<n>`, where `<pid>` is the registering client's process ID
and `<n>` the value of `rand()` (unseeded; the first value is 1804289383),
both decimal, and its target is `printStorePath(P)`
(`libstore/indirect-root-store.cc:7-17`). The name is generated by the Nix
client that Strata runs, not by Strata. [D] K6: a registration killed
before the `rename` left `<Lk>.tmp-<pid>-1804289383`, which is not a root
(no automatic entry; GC collected the path) and made `rmdir` of the
per-build directory fail with `ENOTEMPTY`. A leftover temporary link can
also make a later registration by a process with the same PID fail
("creating symlink", fail closed).

**Rule.** Strata removes only known temporary links that can be
confidently attributed to a registration of the same build; it never
empties the directory by deleting unknown entries.

A directory entry is a **candidate** only if all hold:

1. It is in the build's own `<gcroots>/inputs/<id>/` (or, for a build
   root, `<gcroots>/builds/`), reached by `openat(…, O_PATH | O_DIRECTORY |
   O_NOFOLLOW)` from the state directory, each directory owned by the
   controller's UID.
2. Its name is exactly `<base>` + `.tmp-` + `<pid>` + `-` + `<n>`, where
   `<base>` is the base name of a link named by one of **this build's**
   `ROOT_INTENT` records, and `<pid>` and `<n>` are non-empty decimal
   strings without a sign or leading zero (`0|[1-9][0-9]*`), `<pid>` below the
   kernel limit `PID_MAX_LIMIT` (4194304), `<n>` ≤ 2147483647 (`RAND_MAX`). Nothing else is
   recognised (other suffixes, `.tmp` alone, extra components).
3. `fstatat(AT_SYMLINK_NOFOLLOW)` shows a **symbolic link** owned by the
   controller's UID.
4. `readlinkat` equals **exactly** the `path` of the `ROOT_INTENT` whose
   link has that `<base>` (the target Nix writes).
5. There is no in-flight registration of that link (cleanup runs only at
   startup recovery, or at release after the build's registrations have
   ended).

A candidate is removed with `unlinkat(dirfd, name, 0)` and the directory
is fsynced. Removal of a candidate that has meanwhile disappeared
(`ENOENT`) counts as removed. Every other entry — an unrecognised name
even if it looks temporary, a regular file or directory with a temporary
name, a symbolic link with an unexpected target or owner, any entry
outside the build's directory — is **preserved** and listed.

**Status.** `TMP_CLEANUP {removed: [names], remaining: [names], complete:
bool}` is journaled after each cleanup pass. `complete` is true only if no
entry matching rule 2 remains; entries that never matched rule 2 are
reported as `unknown entries` and keep the directory in place but do not
make the temporary-link cleanup incomplete. The build status shows root
release and temporary-link cleanup separately, and the directory is
removed only if it is empty after both (`rmdir`, never recursive). Cleanup
is idempotent; an interrupted pass is simply repeated.

**Tests [I] (TL1–TL6, 5b-4; all PENDING):**

| # | Case | Expected |
|---|---|---|
| TL1 | temporary link left by a registration killed before `rename` | removed; `TMP_CLEANUP complete`; directory removed if otherwise empty |
| TL2 | unrecognised temporary-looking name (`<base>.tmp-12-x`, `<base>.tmp-0012-1`, `<other>.tmp-1-1`, `<base>.tmp`) | preserved; listed; cleanup of recognised entries unaffected |
| TL3 | regular file named `<base>.tmp-<pid>-<n>` | preserved; `TMP_CLEANUP incomplete`; directory kept |
| TL4 | symbolic link named `<base>.tmp-<pid>-<n>` with an unexpected target (or owner) | preserved; `TMP_CLEANUP incomplete`; directory kept |
| TL5 | cleanup interrupted after removing one of two candidates, then retried | second pass removes the rest; `complete`; same final state as an uninterrupted pass |
| TL6 | directory still non-empty after safe cleanup (an unknown entry) | root release reported complete, cleanup reported with the remaining entry, directory kept, nothing else removed |

### 11.8 No-op output root (decided 2026-12-01, stage 5b-7)

A build whose verified plan has an empty build set (N51, §21 item 12) is
not realised. Its output is kept by an **output root** (`ROOT_INTENT
{kind: output}`): the logical link `<gcroots>/builds/<id>` → the build's
registered output, created by the §5.3 registration mechanism with every
guard (the K5 stream contract, guard 7, N45 durable publication, V and the
automatic entry, N53), never by realisation; registration can't build
([C] §5.3, [D] K5). It is a distinct kind with its own interrupted-intent
settlement: §11.5.1 applied to it in the build root's directory, because
the only actor that may have created the link is the registration client.
It is settled only in a journal without realisation records (no `GATE`, no
`kind: build` intent); otherwise it stays unresolved (fail closed). A
`kind: build` intent is never settled by startup recovery (§11.5.2 rule 7,
RS5, unchanged). Release: a FAILED build's output root is released with
its other roots; a SUCCEEDED no-op's output root is a build root for
retention (§11.4) and `recover-root` (§11.6). A logical link is never
taken as proof of protection: only `ROOT_CREATED` after V is.

**No-op sequence.** After the dry-run (empty, equal to B) and coverage,
the final check journals `FINAL_CHECK {identity, noop: true}` (no
`BUILDING`); then the output root is registered; the output's validity,
the root (V) and the plan's Nix context are re-checked; the no-op evidence
`noop/1.json` (plan, empty dry-run hash, output valid, root verified,
daemon and client) is written durably and journaled `NOOP {n, sha256,
planId, outPath}`, **the commit point**; then `STATE` and `TERMINAL
{SUCCEEDED, already-present, noop: true}`, then the input roots' release.
No `GATE`, build stream, `monitor.log`, build-root intent or evidence
snapshot is created; `Realize` is never called (its N51 refusal is kept).
If the output is invalid, missing or its root can't be verified, the build
is refused (`refused-input-unprotected`, or the provenance code) and ends
FAILED; it never becomes `already-present`. Startup recovery completes a
committed `NOOP` whose evidence verifies (like a committed `EVIDENCE`,
§2); an uncommitted or damaged one ends FAILED `interrupted-before-build`
(nothing was built). It never runs the no-op path again.

## 12. Build journal and records (I2)

The encoding follows the executor journal of
[host-lifecycle.md §12.2–12.3](host-lifecycle.md#122-journal-encoding-and-hash-chain),
so one encoder, validator and torn-tail procedure serve both.

### 12.1 Layout and responsibilities

`/var/lib/strata-controller/builds/<id>/` (controller, 0700), `<id>` =
`hb-<YYYYMMDDTHHMMSSZ>-<6 hex>` (disjoint from deployment IDs):

| File | Written | Responsibility |
|---|---|---|
| `registration.json` | once, at admission | exact build identity (§3), requester UID, controller invocation, Strata version, Nix client path; the journal's anchor |
| `journal` | append-only | **authoritative** ordered history: every state transition, step intent and result, decision and operator action |
| `head.json` | after each append | `{seq, hash}` of the last fsynced record |
| `evidence/<n>.json` | once each | evidence snapshots (§2); immutable; committed only by an `EVIDENCE` record |
| `monitor.log` | during BUILDING | raw internal-json stream; its SHA-256 is in the snapshot |
| `record.json` | after state changes | materialised view for reads; derived from the journal, never authoritative |

Every file is written to a temporary name, fsynced, renamed and its directory
fsynced; the journal is appended (`O_APPEND`, `write`, `fsync`) and then
`head.json` is replaced.

### 12.2 Records, hash chain and durability

One record per line: `<body> SP sha256:<hex> LF`, `<hex>` the SHA-256 of the
exact bytes of `<body>`; `<body>` canonical JSON with keys `seq`, `prev`,
`at`, `bootId`, `type`, `step`, `attempt`, `payload` (payload keys sorted),
integers only; `seq` starts at 1 and increases by exactly 1; `prev` is the
previous record's hash, and the first record's `prev` is the SHA-256 of
`registration.json`. A record is durable when its `fsync` returns. Appends
for one build are serialised by `jmu` (§2.1); the writer keeps the expected
file size and refuses to append if the actual size differs.

**Amendment (R-S slice 4; implementation notes, "R-S slice 4").** The
record's `fsync` is its durability point; an append is reported committed
only when `head.json` also durably names it (its update, or one
synchronous repair after a failed update); otherwise the outcome is
indeterminate and the journal object refuses further appends in that
process. `head.json` is metadata derived from the journal, not a source
of truth. A valid record exactly one beyond `head.json` (or the only
record, with no `head.json`) found at startup is adopted before any other
recovery step: the file is checked byte for byte against the verified
records, the journal fsynced and `head.json` replaced (temporary file,
fsync, rename, directory fsync); no record is written. A failed adoption
refuses the journal and stops recovery (host builds unavailable). Every
operation with an effect outside the journal (root links, the start gate)
repairs first and is refused if that fails; a journal not yet adopted
blocks admission (`journal-metadata-degraded`).

**Amendment (R-S slice 5a; implementation notes, "R-S slice 5a").** A
record write or record fsync error is followed, on the same descriptor
and under the same locks, by a verified cleanup: the file's size must be
exactly what the attempt can have produced, the bytes after the
journal's end are read back and must be exactly the attempt's, they are
copied to a forensic file (`journal.append-<seq>-<ns>.quarantine`,
exclusive create, mode 0600, fsynced with its directory), the journal is
truncated to its previous size and fsynced, and the result re-verified.
Only then is the append reported not committed with the journal usable;
otherwise it is indeterminate and the journal object refuses further
appends. Forensic copies have no recovery authority and are never read.
Appends refuse a journal path that is a symbolic link, not a regular
file, or not the file the object verified. Nothing changes after the
record's fsync (the slice 4 amendment).

**Amendment (R-S slice 5b; implementation notes, "R-S slice 5b").** No
rule changes. Crash evidence for the slice 5a cleanup, from
fault-injection builds only: same-boot process kills at each of its 12
crash points (after a record write error and after a record fsync
error), and hard VM stops at two of them. In every tested state the
existing rules recovered: the records `head.json` names were kept byte
for byte; a complete attempted record left in the file was adopted once
(slice 4), a partial one was a torn tail (§12.3), and after the
truncation nothing remained; the forensic copy, complete, partial or
empty, was never read and decided nothing. A same-boot kill keeps the
page cache, and the outcome of a reboot for unsynced bytes is not
controlled; not physical power loss, and not evidence that the device
honours flushes. G3 is not affected (S8/C criteria §1.3).

**Append outcomes (summary of R-S slices 3–5a; reconciliation note
2026-12-18, no rule change).** Each append returns exactly one outcome:
**COMMITTED** (the record fsynced and `head.json` naming it, by its update
or one synchronous repair); **NOT_COMMITTED** (nothing of the record
remains: rejected before writing, or a write or fsync error whose
verified cleanup proved the attempt removed; the journal stays usable);
**INDETERMINATE** (the attempt's durability or effect can't be
established: a cleanup that can't be proven, or a durable record whose
`head.json` update and repair both failed, `Durable`); **REFUSED**
(nothing written: a corrupt or already-refused journal, size drift, or a
journal path that fails the identity checks). INDETERMINATE and REFUSED
make that journal object refuse every later append for the rest of the
process (permanent; never persisted); a restart opens a new object from
the files, and Open's verification, adoption (slice 4) and torn-tail
rules (§12.3) apply. Implementation notes, "R-S slice 3" to "R-S slice
5a".

| Record type | Written when |
|---|---|
| `ADMITTED {uid}` | build accepted (PENDING) |
| `STATE {from, to}` | every state transition, including BUILDING (atomic with the final check, §3) and terminal states |
| `PLAN {bSha256, fSha256, lockSetSha256}` | PLANNING result |
| `ROOT_INTENT {kind, link, path}`, `ROOT_CREATED {link, path, recovered}`, `ROOT_FAILED {link, reason}` | each root registration (§5.3); `recovered: true` and the reasons `interrupted-not-created`, `target-invalid` come from §11.5.1 |
| `TMP_CLEANUP {removed, remaining, complete}` | each temporary-link cleanup pass (§11.7) |
| `DRYRUN {sha256, equalsB}` | dry-run (§5.5) |
| `FINAL_CHECK {identity}` | final check passed |
| `GATE {pid, startTicks, bootId}`, `GATE_RELEASED` | start gate (§9.1) |
| `MONITOR {event}` | violations, kills and the final monitor status only (the raw stream is `monitor.log`) |
| `CLIENT_EXIT {status | signal}` | Path A |
| `PATH_B {b1…b6, b5 outcome and counts}` | startup recovery |
| `EVIDENCE {n, sha256}` | **evidence commit point** |
| `TERMINAL {state, outcome, classifierVersion, evidence n}` | terminal classification |
| `ROOTS_RELEASE_INTENT {links}`, `ROOTS_RELEASED` | §11.4 |
| `ROOT_REREGISTERED`, `ROOT_MISSING`, `ROOT_TARGET_INVALID`, `ROOT_MISMATCH` | §11.5, §11.5.1 |
| `RESOLVE_REFUSED {uid, observations}`, `RESOLVE_INTERRUPTED {uid, reason, stage, observed}`, `RESOLUTION {uid, conclusion, sha256, n}` | §9.3; `attempt` is the resolve attempt's number (5b-8a-D6; 0 on earlier records); `RESOLVE_INTERRUPTED` (5b-8a-D6) is never evidence and never precedes a release |
| `ROOT_RECOVERED {uid}`, `ROOT_RECOVERY_REFUSED {uid, condition}` | §11.6 |
| `RECOVERY {observed, decision}` | each startup decision |
| `NOOP {n, sha256, planId, outPath}` | no-op commit point (§11.8, 5b-7) |
| `RECOVERY {decision: recover-root, uid, link, path}` | recover-root intent (§11.6, 5b-7) |

### 12.3 Verification at startup and torn tails

Every build journal is read from the start. A record is valid if its line
ends in LF, has the `<body> sha256:<hex>` form, its hash matches, and its
`seq` and `prev` continue the chain.

| Damage | Detected by |
|---|---|
| Modified record | its hash; and the next record's `prev` |
| Missing record | a gap in `seq`, or a `prev` mismatch |
| Reordered or duplicated record | `seq` not increasing by 1, or a `prev` mismatch |
| Lost trailing records | `head.json` beyond the last valid record (head may lag by at most one record; that record is adopted, R-S slice 4) |
| Altered registration | the first record's `prev` |

**Torn tail:** if nothing valid follows the first invalid line, the bytes
from it to the end are copied to `journal.tail-<time>.quarantine` (fsynced)
and the journal is truncated there (`ftruncate`, fsync). If valid records
follow an invalid one, it isn't a torn tail: nothing is truncated, the build
is marked `journal-corrupt`, it is treated as unresolved UNCERTAIN with T1
not established, it blocks admission (§9.4 condition 3), and its files are
retained.

**Forensic copies (R-S slices 5a, 5b).** `journal.append-<seq>-<ns>.quarantine`
files (a failed append's bytes, slice 5a) are not part of the journal:
verification never reads them, they don't count as records, mark nothing
corrupt and are never truncated, completed or removed, whatever their
contents (a cleanup killed while writing one leaves it empty or partial).

`record.json` that differs from the replay is regenerated from the journal
and the difference journaled (`RECOVERY`).

**Integrity scope.** The chain detects accidental damage, crashes and
partial writes. It does not protect against a process with the controller's
UID or root rewriting the journal, `head.json` and `registration.json`
together; PR 5b provides no protected anchor. Each append is also logged to
the system journal with `seq` and hash, as an audit witness for
after-the-fact comparison (not used for startup decisions).

### 12.4 Step outcomes

For each step with an effect outside Strata's files (root registration,
realisation, root release, resolution, root recovery) the **intent** is
journaled before the step starts. A step is in exactly one of:

- **`not-started`:** no durable intent;
- **`completed`:** a durable result record (`ROOT_CREATED`, `CLIENT_EXIT`,
  `ROOTS_RELEASED`, `RESOLUTION`, `ROOT_RECOVERED`);
- **`uncertain`:** a durable intent without a result.

| Step | `uncertain` is settled by | Decision |
|---|---|---|
| Root registration (input root; independent of the realisation row, §11.5.2) | the §11.5.1 sequence (never `V` alone: a link without an automatic entry is not a root) | link absent → not-started (`ROOT_FAILED`); Strata's own link to a valid `P` → re-registered, verified, completed (`ROOT_CREATED recovered`); `P` invalid → link removed, not-started, never re-rooted; anything else → `ROOT_MISMATCH`, unresolved, preserved |
| Realisation (`GATE` without `CLIENT_EXIT`) | Path B (§9.2) | always UNCERTAIN `controller-restart`; never re-run |
| Root release | `fstatat(AT_SYMLINK_NOFOLLOW)` of the links | idempotent: release the rest, journal `ROOTS_RELEASED`; then temporary-link cleanup (§11.7), reported separately |
| Resolution (`RESOLUTION` without `ROOTS_RELEASED`) | links | complete the release |
| Root recovery | `V(Lk, P)` | holds → completed; else not-started (operator may retry) |

The realisation step is never repeated; the build's terminal outcome is
`TERMINAL` (§2), and its realisation step outcome maps to build states as
follows: `not-started` → FAILED `interrupted-before-build` (or the recorded
refusal); `completed` → `Classify(evidence)`; `uncertain` → UNCERTAIN.

### 12.5 Terminal records

A `TERMINAL` record is final: no later record changes the state or outcome.
`RESOLUTION` adds the resolved flag to an UNCERTAIN build; it never changes
the state. Live execution, shutdown, startup recovery and resolution all
classify with the same `Classify` over committed evidence.

**Outcome and root release (Increment 19, 5b-8a follow-up).** The state is
the build's outcome; the root release that follows it (§11.4: input roots
of SUCCEEDED; input, build and output roots of FAILED; input and build
roots after `RESOLUTION`) is a separate stage, reported as `rootRelease`,
derived from the same journal snapshot as the state: `withheld`
(UNCERTAIN, not resolved: every root kept), `pending` (a required root is
still a root, or a resolution's `ROOTS_RELEASED` is missing), `incomplete`
(`RECOVERY release-incomplete`: the kept links are still roots; retried at
startup), `complete`. It moves only absent → `withheld` → `pending`, absent
→ `pending`, `pending` → `complete` | `incomplete`, `incomplete` →
`complete`; `complete` is never shown while a required root is created.
The operation is **settled** when the state is terminal and `rootRelease`
is not `pending`, reported as the summary's `settled` field (the one
derivation the CLI uses). Every record or summary (state, outcome, root
reports, `rootRelease`, `settled`, `journalHead`) is derived from one
snapshot of the journal's records, so it never mixes journal states; an
unreadable record is never settled, a corrupt journal is `withheld`, and
an unknown terminal state is never `complete`.

**Release diagnostics (5b-8a final hardening).** While `rootRelease` is
`pending` or `incomplete`, `show` and the list add
`rootReleaseDiagnostic {condition, inProgress, intentJournaled, error,
errorAt, guidance}`: what this controller run knows beyond the journal
(in memory, not durable, never in `record.json`; it changes no state,
root or admission). `condition`: `running` (the build's workflow or
resolution is running now, or started or ended while the record was
read), `failed` (a release error in this run before any intent: nothing
removed), `uncertain` (intent journaled without `ROOTS_RELEASED`, nothing
running: links it names may be removed, the release being permitted),
`awaiting-recovery` (nothing running, no intent, no error), `incomplete`.
The guidance is to fix the cause and restart the controller (startup
recovery completes the same release); never to remove roots or store
paths by hand. No force-release exists. Admission (§9.4) is unchanged: it never waits for a
SUCCEEDED or FAILED build's release, which only lowers protection of a
finished build's inputs. No record or format changed; historical
journals derive the same way. Crash boundaries: implementation notes,
Increment 19.

**Tests [I] (J1–J12):** crash after each record type (kill between write and
fsync, between append and `head.json`, between snapshot rename and
`EVIDENCE`); torn final line → quarantined and truncated; invalid line
followed by valid ones → `journal-corrupt`, domain blocked, nothing
truncated; modified, missing, reordered and duplicated records detected;
altered `registration.json` detected; `head.json` ahead of the journal;
`record.json` deleted or altered → regenerated; append refused when the file
size differs; `TERMINAL` never rewritten by recovery; evidence file without
`EVIDENCE` record ignored.

## 13. API and CLI (I6)

This is the host-build part of the contract in
[host-lifecycle.md §14](host-lifecycle.md#14-api-and-cli)
(`/api/v1/nodes/{node}/builds[/{id}]`, CLI `strata host build | history |
show | resolve`); it adds the `resolve` and `recover-root` sub-resources and
the `strata host recover-root` command (recommended additions to that
document's §14, not made here). There is no OpenAPI document yet.

### 13.1 Common rules

- **Transport and authentication:** the controller socket (root:
  `strata-operators` 0660), `SO_PEERCRED`, `GroupAuthorizer`; every request
  audited by the existing middleware (UID, method, path, status); mutating
  requests also journal the caller UID.
- **Node:** `{node}` must equal the controller's node, else 404 `not_found`
  (existing `ErrUnknownNode`).
- **IDs:** `^hb-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`, else 400 `invalid`;
  unknown → 404.
- **Bodies:** JSON ≤ 4 KiB, unknown fields refused (existing `decode`).
- **Errors:** `{error, code}` (existing `api.ErrorResponse`); refusals carry
  the outcome name (for example `refused-orphan-build`) in `code`.
- **Enablement (stage 5b-8a, decided 2026-12-02):** a runtime opt-in,
  `strata.gitops.hostBuild.enable` (default `false`; requires
  `strata.gitops.enable` and `strata.gitops.nixAttestation.enable`, module
  assertions). Only then does the controller's configuration have its
  `hostBuild` section, and the routes are registered only with that
  section and after host-build startup recovery completed; otherwise
  (option unset, or recovery failed) none is registered: 404, and the CLI
  says host builds aren't enabled and names the option. The daemon
  attestation alone enables nothing. The same handlers serve every build;
  the test-only `faultinject` tag compiles in fault injection only and
  plays no part in enablement. Production packages are built without it
  (`strata version --json`: `"faultInjection": false`).
- **Evaluator isolation (stage 5b-8a, R2):** the evaluation service runs as
  the controller's user, which the controller and the agent authorise (the
  user is in `strata-operators`), and processes repository content. It is
  therefore isolated by its sandbox: `/run/strata` is inaccessible and it
  has its own PID namespace (the controller's `/proc/<pid>/root` would
  otherwise lead back to the sockets). VM test `nixos-eval-isolation`.
  The same two settings keep the controller's Git credential from it
  (checked before the 5b-8a commit, at runtime, with a synthetic token):
  systemd's ACL grants the controller's user read access to
  `/run/credentials/strata-controller.service` on the host, but the
  evaluator's own mount namespace doesn't contain it, and without
  `PrivatePIDs` the controller's `/proc/<pid>/root` would reach it (both
  shown by negative controls in the test). **Residual risk (shared user,
  not closed):** the evaluator can read, not write, the controller's state
  directory (`/var/lib/strata-controller`: build journals, records,
  repository mirror; the test found no credential there, and the controller passes the token to git only in the environment), and any file the
  shared user may read in the future; a process of that user outside the
  sandbox would read the credential. A dedicated evaluator user would
  remove this and stays recommended (not done in 5b).

**Refusal codes (authoritative list).** Every refusal happens before BUILDING:
no Nix build client has started, nothing was realised, and the refusal is
not a build outcome (not SUCCEEDED, FAILED or UNCERTAIN, and not a
`Classify` result). Each code appears in the `code` field (§13.1 Errors)
and is defined here; the sections named give the conditions. The same list
is `hostbuild.RefusalCodes()` in code. *(Consolidated after the
Increment 3 review; implementation notes N14.)*

| Code | Refused when | Section |
|---|---|---|
| `busy` | a build is in progress in the domain | §9.4 condition 1 |
| `refused-orphan-build` | an unresolved UNCERTAIN or `journal-corrupt` build exists | §9.4 conditions 2–3 |
| `refused-target-state` | `state.json` is missing while records exist (D4) | §3 |
| `stale` | the target moved, or `expect` differs from the current target | §3, §13.2 |
| `refused-schema` | derivation JSON fails the strict schema (§4), **including any floating, deferred or impure output, anywhere in the closure: recognised, then refused by the decoder before planning** | §4, §5.1 |
| `refused-network` | a missing fixed-output derivation would have to run; a build-set derivation with `__noChroot` or requiring `recursive-nix` (N46, below) | §5.1, §13.1 |
| `refused-input-unprotected` | a frontier path can't be rooted or verified | §5.2–5.4 |
| `refused-nix-version` | the Nix client isn't the version K5 covered; the evaluation a plan depends on was produced by another Nix executable than the verified planning client (N48, below) | §5.3 guard 6, §13.1 |
| `refused-plan-mismatch` | the dry-run doesn't parse or doesn't equal B | §5.5 |
| `refused-configuration` | the daemon attestation or a configuration check fails | §10.5 |

**Unsafe derivation features (N46, accepted 2026-11-30).** A derivation
that would be built (a member of B, §5.1) is refused `refused-network` if
it has `__noChroot` or requires the `recursive-nix` system feature. Both
are read from the strictly decoded derivation exactly as the pinned Nix
reads them ([C] `libstore/derivation-options.cc:36-68, 349-354`):

- with `structuredAttrs`, `__noChroot` must be a JSON boolean and
  `requiredSystemFeatures` an array of strings (any other type is
  `refused-schema`), and `env` is ignored;
- otherwise `env.__noChroot` is true only if it is exactly `"1"`, and
  `env.requiredSystemFeatures` is split on exactly `" \t\n\r"` (Nix's
  `tokenizeString`).

`recursive-nix` must be a whole token: substrings and other features are
not matched.

**Why each feature is refused:**

- **`__noChroot`** disables the sandbox for that build when the daemon's
  `sandbox` is `relaxed`
  ([C] `unix/build/derivation-builder.cc:1755-1777`). The build would then
  share the host's network and filesystem, which breaks the isolation the
  offline policy assumes (§7): network-namespace isolation of ordinary
  builders. (With `sandbox = true`, which the attestation requires, Nix
  refuses such a build itself; Strata's refusal is earlier and doesn't
  depend on that setting.)
- **`recursive-nix`** makes the builder start a Nix daemon for the build
  ([C] `derivation-builder.cc:470-473`). The builder could then build or
  add store paths that are not in the approved set B and are invisible to
  the build client's monitor (§6). That breaks the executed ⊆ approved
  property and the monitoring assumptions.

**When:** the refusal is made by the planner while it computes B (§5.4
step 2), before any root registration, dry-run, BUILDING record or build
client. No plan exists, so nothing can be rooted or run from it. The
feature is irrelevant on a derivation whose required outputs are present:
it is not built, and it is not refused.

**Evaluation provenance (N48, accepted 2026-11-30).** Evaluation (§2.2
rows 1–2) has no version guard. Every evaluation result records the
executable that produced it:

- the client is looked up in the evaluation service's `PATH`, every
  symbolic link is resolved once, and that exact path is executed and
  recorded;
- a plan accepts the result only if that path is a store client
  (`/nix/store/<hash>-<name>/bin/nix`, immutable content) and equals the
  verified planning client (guard 6); otherwise `refused-nix-version`, and
  missing or malformed provenance is `refused-target-state`.

The plan binds the evaluation client (`target.evaluationClient`). Changing
it later makes the plan `stale`. The controller's planning lookup of
evaluation results is keyed by the client, so a result from another
executable is never reused.

### 13.2 Endpoints

| Endpoint | Request | Response | Codes | Mutates | Idempotency and concurrency |
|---|---|---|---|---|---|
| `POST /api/v1/nodes/{node}/builds` (create and start) | `{}` or `{"expect": {"commit": "<40 hex>", "drvPath": "<store path>"}}` | 202 build summary `{id, state: "PENDING", resolved, node, commit, tree, flakeLock, outPath, createdAt, roots, settled: false}` (the same flat summary as the list; corrected 2026-12-02, D4) | 202; 400; 403; 404; 409 `busy` (`buildId` of the build in progress), `refused-orphan-build` (ID and reason of the blocking build: any unresolved UNCERTAIN build, whatever its T1–T4 status, or a `journal-corrupt` build; §9.4), `stale` (`expect` differs from the current target); 503 `unavailable` (the controller is shutting down) or `not-accepted` (the request had ended): nothing created (§5.4, Increment 22); 500 | yes: creates a build | not idempotent by key; a repeated request while one runs gets 409 `busy` with its ID; one build at a time; admission per §9.4 (D10) |
| `GET /api/v1/nodes/{node}/builds?limit=N&before=<id>` (list) | query only; `limit` 1–100 (default 20) | 200 `{builds: [summary], next: id | null}`, newest first; summary = `{id, state, outcome, resolved, commit, outPath, createdAt, completedAt, roots, rootRelease, settled}` (`rootRelease`, §12.5, absent before the terminal state; `settled`, §12.5; all derived from one journal snapshot) | 200; 400; 403; 404 | no (no Nix operation, no root change) | read-only |
| `GET /api/v1/nodes/{node}/builds/{id}` (retrieve) | — | 200 full record: identity, states and times, plan summary (B size, frontier size), dry-run result, monitor status, T1–T5 and SC1–SC10 results, classification, evidence summary and hash, roots and their last verification, resolution, `lastResolve {outcome: resolved | refused | interrupted, attempt, seq, at, uid, reason, stage, observations}` (the latest resolve attempt that ended with a record; 5b-8a-D6), `journalHead` | 200; 400; 403; 404 | no | read-only |
| `GET /api/v1/nodes/{node}/configuration` (current status; existing PR 5a resource) | — | adds `build {current: summary | null, lastSucceeded: summary | null}` and `buildAdmission {state: "open" | "busy" | "blocked", blockingBuild, reason}`: `busy` while a build is in progress; `blocked` while any unresolved UNCERTAIN build (whatever its T1–T4 status) or `journal-corrupt` build exists, with `reason` (`unresolved-uncertain`, `resolution-release-pending`, `journal-corrupt`, and `journal-refused`: a build journal refused in this controller run, checked first, whatever the build's state; R-S slice 3, implementation notes; then `journal-metadata-degraded`: a record beyond `head.json` not yet adopted, R-S slice 4); `open` otherwise (§9.4). Build summaries carry `journal {state, reason}` when the journal isn't usable (`metadata-degraded`, `refused`, `corrupt`; not in `record.json`) | as existing | no | read-only |
| `POST /api/v1/nodes/{node}/builds/{id}/resolve` | `{}` | 200 `{id, resolved: true, conclusion, rootsReleased}`; admission reopens only once the release is complete (§9.4) | 200 (also when already resolved: returns the existing resolution, no change); 400; 403; 404; 409 `not-uncertain`, `not-established` (conditions listed), `busy` (another resolve or the window holds the gate); 503 `interrupted` (controller shutdown before the evidence was complete: `RESOLVE_INTERRUPTED`, nothing established), `unavailable` (shutting down, nothing started), `detached` / `not-accepted` (the request ended after / before acceptance; audit only); 500 | yes, only on success | synchronous for the request, bounded by D9 (600 s); the resolve itself runs in the controller's context, so a client disconnect never cancels it (§9.3); idempotent once resolved; one at a time |
| `POST /api/v1/nodes/{node}/builds/{id}/recover-root` | `{}` | 200 `{id, root: {link, path, verified}, changed}` | 200 (`changed: false` when the root is already valid); 400; 403; 404; 409 `not-eligible` (condition, §11.6), `busy` (a resolve, another recover-root or retention runs); 503 `unavailable` (shutting down) or `not-accepted` (the request had ended): nothing journaled (Increment 23); 500 | yes, only when eligible and needed | idempotent |

Build summaries and records state UNCERTAIN, FAILED and SUCCEEDED
distinctly; an UNCERTAIN record with a valid output says "output path valid
in the store; this does not establish that the build succeeded".

### 13.3 CLI

| Command | Behaviour |
|---|---|
| `strata host build [--wait] [--json]` | Creates a build. Without `--wait`: prints "Build <id> accepted (PENDING). This is not a build result; see `strata host show <id>`." and exits 0; **this exit 0 means only that the request was accepted as PENDING, not that anything was built**. With `--wait`: polls the record until the operation is **settled** (terminal state and `rootRelease` not `pending`, §12.5; since Increment 19) and prints state, outcome, root release and output path; exit **0 only for SUCCEEDED**, 1 for FAILED, **3 for UNCERTAIN** (D3); the exit code is the outcome: a SUCCEEDED build whose release is `incomplete` exits 0 and says so. It needs the settlement contract: a record without `settled` (an older controller) or with a non-boolean one stops it at once with a compatibility or malformed-reply error (exit 2), never a guess from the state. It also stops with exit 2, changing nothing, on a connection or server error, `--timeout D` ("timed out after D: not a build result"), an interrupt, or a `rootReleaseDiagnostic` condition other than `running`/`incomplete` (the release can't progress in this controller run; its guidance printed): "stopped waiting (<why>); build <id> continues; its outcome is unknown to this command" or, once the outcome is known, "… is SUCCEEDED, its root release was still pending; not settled". A 409 prints the reason (and blocking build) and exits 1; any other failure of the request before acceptance (host builds not enabled, the controller unreachable, a 4xx or 5xx reply, including `503` during a shutdown) also exits 1, with no build created: exit 1 alone doesn't identify a FAILED build. Invalid options exit 2 (usage) before anything is sent; the same code as a stopped wait. With `--wait`, exit 0 means the outcome is SUCCEEDED and nothing else: not that the root release is complete (`rootRelease`; a last line `Result: …` states both). |
| `strata host history [--limit N] [--json]` | Lists builds newest first: ID, state, outcome, resolved, commit, output, roots. Read-only. |
| `strata host show <id> [--json]` | Shows one record, with T1–T5, SC1–SC10, monitor status, roots and resolution; for UNCERTAIN it states that Nix may have built and registered outputs and that nothing was retried or removed. Read-only. |
| `strata host resolve <id> [--json]` | For a build ID (`hb-…`): calls resolve and waits (up to 660 s); exit 0 resolved, 1 refused or interrupted (conditions printed). If the CLI is interrupted, the resolve continues; `strata host show <id>` shows its outcome (`Last resolve:`). For a deployment ID: refused with "deployment resolution arrives with host deployments (M4)", the same command `host-lifecycle.md` §12.7 defines for deployments. |
| `strata host recover-root <id> [--json]` | Calls recover-root; prints the verified root or the failed condition; exit 0 or 1. |

`strata host status` (PR 5a) additionally shows the current build and
`buildAdmission`. No CLI output treats the client process's exit or a valid
output path as success.

*Implemented (5b-7, implementation notes Increment 15):* the §13.2
endpoints and §13.3 commands are implemented (`internal/controller`,
`internal/hostcli`). **Enablement is unchanged:** the routes are
registered only in builds made with the test-only `faultinject` tag;
production builds serve none of them (404) and the CLI then says host
builds aren't enabled; production enablement is 5b-8. *Superseded in
5b-8a:* enablement is the runtime opt-in of §13.1, in every build. A 409 body adds
`buildId` (the blocking build) and `conditions` (the conditions not
established) to `{error, code}`. A create request needs a successful
evaluation of the current target by the verified planning client (N48):
without one it is refused `refused-target-state` (N60, implementation
notes). The configuration resource's `build` and `buildAdmission` fields
appear only where the routes are enabled. Mutating requests journal the
caller UID (`ADMITTED`, `RESOLVE_REFUSED`, `RESOLUTION`,
`ROOT_RECOVERED`, `ROOT_RECOVERY_REFUSED`, recover-root intent); a
refused create writes nothing.

## 14. Messages

UNCERTAIN messages state that Nix may have built and registered outputs and
that nothing was retried or removed; `refused-orphan-build` names the
blocking build and condition; `refused-input-unprotected` names the path
that couldn't be protected and the failed guard; `refused-nix-version` names
the client binary; `refused-configuration` names the failed check (for
example "`use-cgroups` is true", "nix-daemon's environment contains
`NIX_CONFIG`") and never a secret value. No message proposes `nixos-rebuild`.

## 15. Restart recovery tests (S8)

R1–R12, M1–M13 and G1–G3 as specified in revision 9, all [I], plus the B5
tests (§9.2), the journal tests J1–J12 (§12.5), the startup root
recovery cases (§11.5), the interrupted-registration cases RC1–RC8
(§11.5.1), the state-separation cases RS1–RS5 (§11.5.2) and the temporary-link cases TL1–TL6 (§11.7). Every test asserts that a changed boot ID alone never
establishes B5, T1 or T2/T3, and that refusals leave the classification and
roots unchanged.

## 16. S1 merge test

The S1 merge gate requires a genuinely new derivation built offline **by the
implemented Strata build path**:

1. **Configuration:** a changed NixOS configuration with a unique nonce,
   committed and signed in the test repository, evaluated by the controller
   (PR 5a path).
2. **Registration:** the changed derivations are written by the implemented
   evaluation service through the nix-daemon, exactly as in production. No
   root `nix-store --import` or other registration shortcut. If the VM store
   overlay prevents the production path from working, that is reported as a
   harness limitation and the test doesn't count until resolved.
3. **Inputs:** only the required input outputs of the changed derivation set
   are pre-placed. The changed derivations' outputs are absent and invalid
   before the build (recorded).
4. **Build:** `strata host build --wait` through the controller, with §5
   (input roots by `nix build --out-link`, dry-run, gate, `!out`,
   `substitute false`, empty `builders`, monitor, attestation admitted).
5. **Recorded:** the exact dry-run set, B and the executed build set
   (equal); input roots verified (including the top-level `.drv` root); no
   build or substitution activity during registration; output validity;
   `nix-store --read-log` for each executed derivation; root link and
   `--query --roots`; the build record (SUCCEEDED, evidence complete,
   SC1–SC10) and a verified journal.
6. **No activation:** `/run/current-system`, `/run/booted-system`,
   `/nix/var/nix/profiles`, `/boot` and boot loader entries unchanged.
7. **Network:** substitution, fixed-output and ordinary-builder canaries
   record no requests; the report states the VM's routes and doesn't claim
   physical disconnection.

Passing alternative: hv-02 Case B (P2). Case C blocks the merge (D7). The
pre-implementation VM evidence (S1 spike) showed the capability, not the
integrated Strata path.

## 17. Physical validation

| # | What | When | Status |
|---|---|---|---|
| P1 | hv-02 locks: (a) during a controlled build, the store mount (`statx` mount ID, `mountinfo` `maj:min`, filesystem type), the lock file `L(o)`'s `stx_ino` and `stx_dev`, the matching `/proc/locks` entry, whether `stx_dev` equals the mount device; (b) census with nix-daemon idle and during normal operation, at several times: total `/proc/locks` size and entry count, and every entry on the store device (holder PID and command, as root) | **merge-time hard gate** | PENDING |
| P2 | hv-02 Case B S1 if the VM route isn't used | merge gate alternative | PENDING |
| P3 | hv-02 S4 timings and S7 resources under real load | merge (measurement) | PENDING |
| P4 | S8 reboot cases on hardware | optional | NOT APPLICABLE (optional) |
| P5 | hv-02 nix-daemon environment variable names (values redacted) and `HOME`/`XDG_*` presence, to confirm the allowlist (§10.2) | merge-time check | PENDING |

VM results are never reported as physical validation.

## 18. Verification matrix and gates

Status: **PASS** (evidence exists), **FAIL**, **PENDING** (outstanding
action), **NOT APPLICABLE**. "Spike PASS" means the pre-implementation
question passed in a disposable VM; the implementation test is a separate
row or column and is PENDING unless stated. Evidence locations: *VR* =
[host-build-preimplementation-verification.md](host-build-preimplementation-verification.md).

| ID | Requirement | Environment | Procedure | Expected | Status | Evidence | Gate |
|---|---|---|---|---|---|---|---|
| K5 | C1: root registration is root-only | disposable VM, pinned Nix, controller sandbox, canary substituter and builder | valid `.drv` whose output is absent and whose builder would write a marker and contact a canary: run the §5.3 command as the controller; repeat for a valid output path, a symlink store path, a syntactically valid absent path and an absent `.drv`; negative control: `nix-store --realise <drv> --add-root` | link → `.drv`, `--query --roots` lists it, output still invalid, no builder process, no build log, no canary request, internal-json activity types recorded (fixes the §5.3 allowlist); absent paths: non-zero exit, "no substituter", no link, no request; control builds (hazard shown) | **spike PASS (VM), accepted 2026-11-29**; implementation **PASS** (K-derived, 5b-8b reconciliation): the §5.3 guard 3 contract enforced on every registration (`hostroots`, unit `TestRegistrationK5Contract`; VM `nixos-host-roots` baseline in the controller sandbox) and S1 (no build or substitution activity during registration; canaries 0) | VR §17; implementation notes, Increments 8, 11, 5b-8b campaign | pre-implementation for 5b-4: met; merge |
| K6 | C2: GC-root lifecycle | disposable VM, pinned Nix | for a `.drv` root and an output root made by `nix build --out-link`: create; GC; check survival; `unlink` the logical link; GC; check collection; record `readlink`, `auto/` entry name and target, `--query --roots` before and after; startup cases of §11.5 (automatic entry deleted by root → re-registration; link missing; target deleted with `--ignore-liveness`) | survives while rooted; collectable after removal when no other root; `auto/nix32(sha1(Lk)) → Lk`; `--query --roots` shows `Lk -> P` then nothing; stale entry removed by Nix | spike run 2026-11-28: FAIL as specified, design corrected (revision 15), **design accepted** 2026-11-29; implementation (K-derived): RC1–RC8, RS1–RS5, TL1–TL6, N45 **PASS** unit + VM; **gap**: no implementation-level GC racing the §11.4 synchronisation points (S2) | VR §3, §17; implementation notes, Increments 8–10, 5b-8b campaign | pre-implementation design review for 5b-4: met; implementation: partially verified; merge |
| K7 | I3: lock path for symlink and regular outputs | disposable VM | build derivations with a regular output, a symlink output and two outputs; during the build `statx` `L(o)` and match `/proc/locks`; compare with `realpath` | `L(o)` is a regular file whose inode is in `/proc/locks` on the store device for every output; `realpath` fails (absent) or names another file | **spike PASS (VM), accepted 2026-11-29**; implementation (K-derived): fixture tests PASS (5b-3), VM L1 regular and L2 symbolic-link output, two outputs **PASS** (`nixos-lock-observation`); **P1 PENDING** (5b-8c, hardware) | VR §4, §17; implementation notes, Increments 5–6 | before 5b-3: met; merge |
| L1–L5 | I3 implementation | unit + VM | L1 ordinary output; L2 symlink output; L3 missing output (D13 path); L4 lock created and deleted around observations; L5 lock inode replaced between `statx` and `/proc/locks` | L1/L2 held during build, not held after; L3 → D13 rule; L4 consistent; L5 → repeat, then not established | unit PASS (fixtures); VM: L1–L4 PASS (`nixos-lock-observation`, not wired into builds); L5 and ambiguous `mountinfo` fixture-only, VM PENDING | implementation notes, Increment 5–6 | merge |
| N34 | `/proc/locks` token set = Linux 6.18.64 | unit | grammar fixtures; exact token-set test; `ObserveT4` path; mutations | `BREAKING`, `MANDATORY`, `ACCESS`, `UNKNOWN`, `*NOINODE*`, `<none>:0`, negative pids other than −1 refused | **accepted**: unit PASS | implementation notes, Increments 6–7 | merge |
| N35 | kernel support guard | unit + VM | §8.5.1 cases | not established unless declared, running and listed builds agree | **accepted for 6.18.64 x86_64 only**: unit PASS; VM PASS; all other kernels and arm64 unsupported | implementation notes, Increments 6–7 | merge |
| N36 | PID-namespace visibility of the procfs instance (hard gate) | source + unit + VM | §8.5.2 cases incl. the adversarial child-namespace procfs | not established unless the procfs instance is the initial namespace's | **accepted at the demonstrated level**: [C] analysis; unit PASS; VM PASS (executed 2026-11-29) incl. nested controller, child-namespace procfs as `/proc` (also in the controller unit); not integrated into build execution | implementation notes, Increments 6–7 | merge |
| N37 | attested daemon PID namespace | — | — | — | **deferred** (defence in depth; not required by N36) | implementation notes, Increment 6 | — |
| S1 | offline build through the Strata path | VM (implementation) or hv-02 (P2) | §16 | SUCCEEDED; dry-run = B = executed; no canary request; no activation | **PASS** VM, both packages (5b-8b): `nixos-host-build-prod` (production package) and `nixos-host-build`, subtest "S1 merge test (§16)": a signed nonce commit evaluated by the controller's evaluation service (no import shortcut); B's outputs absent and the fixed-output input present before; dry-run = B = executed build set (the monitor's build starts); top-level `.drv` and fixed-output roots created before the build; `nix-store --read-log` for each executed derivation; root link and `--query --roots`; record SUCCEEDED (classifier row 5: SC1–SC10), settled; journal re-verified at a restart; `current-system`, `booted-system`, profiles and `/boot` unchanged (the test VM has no `/boot` and no boot loader); substitution and network canaries 0 requests during the build, with positive controls (2 and 1); VM routes recorded (no physical disconnection claimed). x86_64 only | implementation notes, 5b-8b campaign | merge |
| S2 | GC roots, races, recovery, release ordering | VM | input and build roots, GC races, §11.4–11.7, K6 cases | as §11 | **PASS for the defined §11.4–11.7 states** (unit + VM: RC1–RC8, RS1–RS5, TL1–TL6, N45 with process kills and hard VM stops, GC liveness by `nix-store --delete` in every state, release ordering after `TERMINAL`, retention/recover-root serialisation, Increment 23). **Gap:** a GC running concurrently at the §11.4 synchronisation points has spike evidence only (VR §3; K6 with the same `nix build --out-link` mechanism), no implementation-level test | VR §3, §17; implementation notes, Increments 8–10, 23, 5b-8b campaign | merge |
| RC | interrupted registration recovery | unit + VM fault injection | RC1–RC8 and the recovery-crash cases (§11.5.1) | §11.5.1 table | **PASS** at unit and VM level (`nixos-host-roots`, real kills and GC liveness; RC2/RC3's Nix-internal crash both inside the unit via an LD_PRELOAD rename interposer and outside it via strace) | implementation notes, Increments 8–9 | 5b-4; merge (S8) |
| RS | registration vs execution state | unit + VM | RS1–RS5 (§11.5.2) | §11.5.2 table | RS1, RS2, RS5 PASS (unit + VM); RS3 PASS (unit); **RS4 PASS** (unit + VM `nixos-host-build`, 5b-7: 409 `not-eligible` naming the unresolved intent, nothing changed) | implementation notes, Increments 8, 15 | merge |
| TL | temporary-link cleanup | unit + VM | TL1–TL6 (§11.7) | §11.7 table | TL1–TL6 PASS (unit + VM) | implementation notes, Increments 8–9 | 5b-4; merge |
| JD | journal durability (§12.2 ordering) | unit + VM | durability states; process kills at each append boundary; hard VM stop | §12.2–12.3 | unit, process-kill and hard-VM-stop PASS; **physical power loss PENDING** | implementation notes, Increment 9 | merge (S8) |
| N45 | durable root publication and release (§11.4) | unit + VM | fsync ordering and failure tests; process kills and hard VM stops at every new boundary; GC liveness | §11.4 N45 | **implementation-verified at unit and VM level** (hard VM stop, not physical power loss); physical power loss PENDING | implementation notes, Increment 10 | merge (S8, P-hardware) |
| S3 | output-lock association and idle census | VM; hv-02 (P1) | matcher, observation, D13 tests, L1–L5 | §8 | spike PASS (VR §4, §15 K1, K2); implementation: matcher and observation unit PASS; VM L1–L4, census churn, oversize `/proc/locks`, N35/N36 **PASS** (`nixos-lock-observation`); T4 established from real locks in real builds (`nixos-host-exec`, S1). **Gaps:** L5 (inode replaced between `statx` and `/proc/locks`) fixture-only; P1 on hv-02 (5b-8c). 6.18.64 x86_64 only | VR §4, §15; implementation notes, Increments 5–7, 13–14 | merge |
| S4 | cancellation and daemon-worker termination | VM | T1–T3 collectors, window, refusal unless `use-cgroups = false` | §8, §2.1 | spike PASS (VR §5); implementation **PASS** unit + VM (`nixos-host-exec`: self-exit, idle, daemon restart, controller kill, external client kill) | VR §5; implementation notes, Increments 13–14 | merge |
| X6 | 5b-6 realisation (start gate, monitor, T1 Path A/B, window, evidence, recovery) | unit + VM | gate crash points, Nix-not-started proof, monitor violations, Path B, classifications, RS5 preservation, empty-set refusal, N50, mutations | §2, §5.5, §6, §8, §9, §11.5.2, §12 | **PASS** unit + VM (Increments 13–14). §21 item 10 decided (RS5 kept), N51 decided (empty B refused before the gate; T4 unchanged), N50 accepted and hardened. The no-op path itself is 5b-7. The intermittent SUCCEEDED of the "unexpected build activity" subtest (Increment 15) was a race in the test-only `pause` fault action, not in realisation; corrected, the premise is now asserted, re-verified under concurrent VM load (Increment 16) | implementation notes, Increments 13–14, 16 | merge |
| X7 | 5b-7 controller integration (target epoch and generation, §5.4 workflow, N53, no-op, resolution, recover-root, API/CLI) | unit + VM | target race and restart cases, freshness at every boundary, daemon and client changes, crash at every durable transition, no-op commit point, RS4, retention | §3, §5.4, §9.3, §11.6, §11.8, §13 | **PASS** unit + VM (`nixos-host-build`, executed) | implementation notes, Increment 15 | merge |
| X8 | 5b-8a production enablement (runtime opt-in, production package, fault injection excluded) | unit + module + VM | option default and assertions; routes only when configured and recovered; production binary reports and ignores fault points; the full workflow through the production package | §13.1 | **PASS** unit + module + VM (`nixos-host-build-prod`, executed) | implementation notes, Increment 17 | merge |
| EI | evaluator isolation (R2) | VM | the actual `strata-controller-eval@` unit: identity, every host socket, authorised API requests, `/proc/<pid>/root` | §13.1, ADR-0025 | **PASS** VM (`nixos-eval-isolation`, executed): before the change the evaluator got 200 from the controller's and the agent's APIs; after, `/run/strata` hidden, no route through `/proc`, both requests fail; the controller's Git credential (synthetic token) unreadable by every tested path, with a positive control and two negative controls (no sandbox; no `PrivatePIDs`: both read it); state directory readable, not writable (residual risk: dedicated evaluator user recommended) | implementation notes, Increment 17 | merge |
| RI | resolve lifetime and interruption (5b-8a-D6) | unit + VM | client disconnect before/after acceptance and during observation; shutdown before observation, after T1, during the window, before and during T5, with complete evidence; `RESOLVE_INTERRUPTED` not persisted (failed and torn append); stopped attempt's uncommitted evidence file; retry; attempt numbering; busy and lock release; restart after interruption and after release; `RESOLVE_INTERRUPTED` (also malformed) never resolves, releases or reopens ; acceptance/shutdown linearisation, both orders forced | §9.3, §12.2, §13.2 | **PASS** unit (`hostexec`, `buildctl`, `hostroots`; mutation-checked; also in the production package's check phase) + VM (`nixos-host-build`: real daemon-busy window; shutdown → `RESOLVE_INTERRUPTED`; disconnect after the logged acceptance → `RESOLVE_REFUSED` (B3, deterministic) and → exactly one `RESOLUTION` before `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`) | implementation notes, Increment 18 | merge |
| S5 | daemon-effective configuration attestation | VM | 13-case matrix and §10 tests with the Go producer, `Type=exec` drop-in — *superseded by owner decision Q3 (2026-12-23): the 28-row S5 traceability matrix (V01–V13, N05, N07, N10, N13, A01–A11; 26 mandatory, 2 supporting: V02, V05), with the Go producer; the revision 9 list is unrecoverable and no longer required ([proposal](host-build-s8-c-proposal.md) §4)* | §10 | **PASS withheld; Q3 decided 2026-12-23** (matrix: [proposal](host-build-s8-c-proposal.md) §4; still withheld until the mandatory evidence and four negative controls exist. R1, the current-tree `nixos-nix-attest` rerun, **passed 2026-12-23** (12/12; the 2026-12-14 run was on an earlier tree; evidence and limitations: [proposal](host-build-s8-c-proposal.md) §4 "R1 result (2026-12-23)" and implementation notes, "R1 result (2026-12-23)"). R2, V12's `set-environment`/`set-property`/`nix.conf` denial in the controller unit's own context, **passed 2026-12-23** ([proposal](host-build-s8-c-proposal.md) §4 "R2 result (2026-12-23)"; implementation notes, "R2 result (2026-12-23)"). Outstanding: R3 V08's byte-identity and post-restart metadata, R4 A03's precedence unit cases (user file, `extra-`) only, R5 the four negative controls; implementation notes, "S8 Q3 decision: S5 matrix"). *Corrected 2026-12-23:* R2 is **provisional, owner decision required** (Varlink negative control not narrowly testable); R3, R4 and R5 **passed**; S5 index 25/26 mandatory PASS, V12 OPEN ([proposal](host-build-s8-c-proposal.md) §4 "R2 disposition and S5 acceptance review (2026-12-23)"). ***Accepted 2026-12-23:*** with the owner decision on R2 criterion 6 (not safely testable; R2 assessed against V12's five attempts: **passed**), all 26 mandatory rows pass and **S5 is ACCEPTED** ([proposal](host-build-s8-c-proposal.md) §4 "Owner decision on R2 criterion 6, and S5 acceptance (2026-12-23)"). By the owner's accounting decision (2026-12-23), S5 counts in the S8 inventory: **40 of 42** ([proposal](host-build-s8-c-proposal.md) §6). *Before the decision:* **Evidence mapped, PASS withheld (ambiguous criterion):** VM `nixos-nix-attest` (12 subtests: publication and instance binding, secret exclusion, reader in the controller sandbox, root-only producer, access, tampering incl. symlink and stale copy, stop/restart invalidation, forbidden variable, change without restart, `use-cgroups`, controller vs daemon view) and unit (`TestIncludeCases`, `TestReaderRefuses` incl. a restarted daemon, reader file checks); a daemon restart mid-build UNCERTAIN in `nixos-host-exec`. The "13-case matrix" isn't uniquely defined (VR §6's 13 result rows vs the case numbers 5, 7, 10, 13 in VR §6 and §12): the numbered list, or the owner's decision, is needed ([proposal](host-build-s8-c-proposal.md) §4) | VR §6, §12; [proposal](host-build-s8-c-proposal.md) §4; implementation notes, 5b-8b campaign | merge |
| S6 | derivation JSON and multi-output | unit + VM | decoder, dry-run (incl. empty set), monitor tests | §4–§6 | **PASS** unit + VM: decoder, planner and dry-run (incl. empty set, multi-output; `nixos-host-plan`); build-client monitor (unit; VM `nixos-host-exec` success and unexpected build activity; S1's executed set = B) | VR §7; implementation notes, Increments 3, 11, 13–14, 5b-8b campaign | merge |
| S7 | timing and resources | VM + hv-02 (P3) | build duration, memory peak, store growth, root count, window and resolve durations | recorded; within D9 bounds | **VM part recorded (5b-8b), hv-02 part (P3) PENDING:** S1 build 3.9–18.8 s (creation to outcome; alone vs under the whole suite's load), its window within one observation, controller `MemoryPeak` 20–21 MB, B's outputs 256 bytes, 3 GC-root links; the D6 resolve 2.0 s, window 1.6 s over 7 observations, asserted within D9 (600 s, 120 s), in `nixos-host-build`. A tiny derivation: not representative of a NixOS system build | implementation notes, 5b-8b campaign | merge (measurement) |
| S8 | restart and recovery | VM | R1–R12, M1–M13, G1–G3, J1–J12, B5 tests, AD1–AD6 restart and reboot assertions, §11.5 | §2, §9, §11.5, §12 | **Open (not complete).** The historical R1–R12, M1–M13, G1–G3 ("revision 9") are undefined in the repository and remain unassigned (VR §11 only says M10–M13 were reboot cases). New specification (not a reconstruction), [S8/C criteria](host-build-s8-c-proposal.md) revision 5: S8-R1–R12 and S8-G1–G3 **APPROVED** (owner review 2); **S8-R1 PASSED** (VM, `nixos-host-build`: hard kills of the whole controller unit at two PLANNING points, startup recovery FAILED `interrupted-before-build`, roots released, never run); **S8-R3 and S8-R4 PASSED** (VM, `nixos-host-build`: hard kills of the whole controller unit after the durable `GATE` and before `EVIDENCE` at three boundaries, and between the evidence file and `EVIDENCE`; startup recovery: `PATH_B`, `EVIDENCE`, UNCERTAIN `controller-restart`, roots kept, admission blocked, never re-run, the stray file untouched); **S8-R5 PASSED** (VM, `nixos-host-build`: a kill after the committed `EVIDENCE`, before `TERMINAL`; startup recovery's `TERMINAL` is `Classify` of that evidence and equals an uninterrupted twin's live result, for SUCCEEDED and FAILED); **S8-R6 PASSED** (VM, `nixos-host-build`: kills after `TERMINAL` and before or during the root release, for SUCCEEDED, FAILED and UNCERTAIN; startup recovery leaves `TERMINAL` unchanged and completes the release as a separate stage — links removed and no longer Nix roots, the SUCCEEDED build root kept — or withholds it for UNCERTAIN); **S8-R7 PASSED** (VM, `nixos-host-build`: kills after a no-op's committed `NOOP` and after its `STATE`, before `TERMINAL`; startup recovery completes it from the verified no-op evidence as SUCCEEDED `already-present`, equal to a live no-op, with no build client, gate or realization record, the output root kept; an uncommitted or damaged one ends FAILED `interrupted-before-build`); **S8-R8 PASSED** (VM, `nixos-host-build`: the nix-daemon restarted while a build's derivation executes, observed independently; the old worker finishes and the output is valid, yet the outcome is `TERMINAL{UNCERTAIN, daemon-restarted}` (row 4, the evidence's InvocationIDs = systemd's), roots kept, admission blocked, unchanged by a controller restart and by resolution; never SUCCEEDED); **S8-R9 PASSED** (U + VM, `nixos-host-boot` S8-BOOT1 and BOOT3: after a reboot `PATH_B` records the recorded and current boot IDs, B3/B4 by the boot change, B1/B2 by the invocation, B5 scanned; row 2 UNCERTAIN `controller-restart`; nothing resolved or released by the reboot, admission blocked; a resolve observes T1–T5 afresh in the new boot; unit: a malformed identity establishes none of B1–B4, a reboot never establishes B5 or B1/B2); **S8-R10-a and S8-R10-b PASSED** (U + VM, `nixos-host-build`: a graceful shutdown during the resolve window journals `RESOLVE_INTERRUPTED{stage, observed}` and a restart settles nothing; a process kill in the window, or at the test-only fault point `resolve-after-evidence-file` after the durable evidence file and before `RESOLUTION`, leaves no record of the attempt, a restart settles nothing, the uncommitted file is kept byte-identical and never read, and the retry is numbered after the recorded attempts and commits the next evidence number; roots kept and admission blocked until `RESOLUTION` and `ROOTS_RELEASED`); **S8-R11 PASSED** (U + VM, `nixos-host-build`: a `RESOLUTION` without `ROOTS_RELEASED`, left by a real resolve killed after `RESOLUTION` or after its intent and unlinks, is completed by the controller's startup recovery with one intent; admission opens only after `ROOTS_RELEASED` — a request held during that recovery is answered `open` only after it; a foreign link is never removed and keeps admission blocked; follow-up O1, repeated `RECOVERY release-incomplete` records, not fixed); **S8-R12 PASSED** (U + VM, `nixos-host-build`: a real `host recover-root` killed after its intent or after the link's verification, before `ROOT_RECOVERED`, is settled exactly once by the controller's startup recovery — `ROOT_RECOVERY_REFUSED` when the link doesn't verify, `ROOT_RECOVERED{settledAtStartup}` when it does; no unaccounted-for link on the real store (journal `created` roots, links and `nix-store --gc --print-roots` agree); success reported only after `ROOT_RECOVERED`; BOOT4 not credited); **S8-R2 and S8-G1 PASSED** (VM, `nixos-host-build`, Q5 increment: Q5 resolved. After `FINAL_CHECK` and before a durable `GATE`, the controller's processes ran only `Realize`'s three documented read-only daemon checks, in exact form, plus local non-connecting commands and the held gate process: an allowlist over every exec and daemon connection of its user. The approved client execs Nix only after `GATE`; positive control and negative controls NC1, NC2. The original "no accepted nix-daemon connection … after `FINAL_CHECK`" is superseded); S8-BOOT1–BOOT4 reboot recovery **APPROVED with amendments** (owner review 3; U-BOOT1–U-BOOT3 resolved) and **PASSED** (VM, `nixos-host-boot`: full controller, hard stops at the existing fault points and a graceful reboot, startup recovery at boot); S8-MON1–MON12 monitor and realization failures **APPROVED with five clarifications** (owner review 4; separate from the historical M1–M13 and from S8-BOOT; no S8-MON VM test outstanding; **S8-MON12 PASSED**, VM + unit, the N35 kernel-support guard refusing T4 in a real build; **S8-MON9 PASSED**, VM + unit, Nix's real build set differing from B in both directions; **S8-MON3 PASSED**, VM + unit, a real build's stream beyond the 256 MiB monitor bound; **S8-MON4 PASSED**, VM, a kill during monitoring before `CLIENT_EXIT`; **S8-MON6 PASSED**, VM + unit, with the test-only in-window fault point `exec-window-after-observation`); S8-M13 **EXCLUDED**. No other approved S8 criterion passed as a gate (full inventory: [S8/C criteria](host-build-s8-c-proposal.md) §6); merge-required VM tests listed there. Controlled VM reboots and hard stops are not physical power-loss validation (P-hardware, outstanding). Defined components in their own rows (B5, J, RC, RS, TL, AD) | [S8/C criteria](host-build-s8-c-proposal.md) | merge |
| T-FOD-present | present fixed-output not executed; missing refused | VM | planner refusal and present-output tests | §5.1, §7 | **PASS** VM: missing fixed-output input refused (`refused-network`, `nixos-host-plan`); a present fixed-output input relied on and **not executed** during a real build (S1 subtest: not in the executed set; its builder would have requested the network canary: 0 requests, positive control 1) | VR §8; implementation notes, Increment 11, 5b-8b campaign | merge |
| N46 | unsafe derivation features refused (§13.1) | unit + VM | schema forms of `__noChroot` and `recursive-nix`, both, controls; refusal before any rooting, dry-run or build | `refused-network`, no plan, no side effect | **PASS** unit + VM | implementation notes, Increment 12 | merge |
| N48 | evaluation provenance (§13.1) | unit + VM | resolved-executable identity, retarget race, cache key, planner mismatch, missing provenance | plan only for the verified client's evaluation | **PASS** unit + VM (deployed evaluation and planning clients resolve to the same store executable) | implementation notes, Increment 12 | merge |
| PL | planner, closure metadata, dry-run (5b-4) | unit + VM | plan identity, freshness, strict closure metadata, dry-run = B, read-only evidence (store, roots, profiles, logs, controller state, canary) | §3, §5.1–§5.5 | **PASS** unit + VM (executed 2026-11-30); not connected to the §5.4 build order (5b-6/5b-7); N46–N49 for review | implementation notes, Increment 11 | merge |
| D13 | missing-lock rule | unit + VM + hv-02 | §8.4 tests; P1 (b) | rule holds; attainable on hv-02 | conditional; PENDING | VR §15 (K1 premises) | merge (via P1) |
| B5 | completeness, reboot, copied marker | unit + VM | §9.2 tests | §9.2 outcomes | **PASS** (all ten §9.2 tests, unit; one added in 5b-8b: a PID reappearing with the same start ticks is rescanned, mutation-checked) + VM (the real scanner over `/proc` in Path B recovery, `nixos-host-exec`, clean outcomes only; found/ambiguous outcomes are unit-level) | implementation notes, Increments 13–14, 5b-8b campaign | merge (S8) |
| J | journal | unit + VM crash | J1–J12 | §12 | **PASS** for the ten §12.5 test descriptions (mapped by content: J1–J12 numbering isn't given), unit + VM: durability states, torn tail, corrupt journal blocks, damage forms, altered registration, head ahead/behind, `record.json` regenerated, size drift, `TERMINAL` never rewritten; **the crash between an evidence file's rename and `EVIDENCE` found a defect** (startup recovery reused the stray file's number and failed at every restart; fixed, unit + VM `nixos-host-exec`). "Crash after each record type" is covered at the named fault points, not literally for every record type | implementation notes, Increment 9, 5b-8b campaign | merge (S8) |
| AD | D10 admission | unit + VM | AD1–AD6 (§9.4): unresolved UNCERTAIN without T1; with T1 but not T2; with T1 but not T3; with T1–T4 but unresolved; after successful resolution; `journal-corrupt` | AD1–AD4, AD6 refused `refused-orphan-build`; AD5 admitted; blocking records, journals and roots unchanged | **PASS** unit (`buildctl` `TestAdmission`, `TestJournalCorruptBlocks`, `hostbuild` admission tests) + VM (`nixos-host-build`: UNCERTAIN after a controller kill blocks, a refused resolve and a restart keep it blocked, resolution reopens). Reboot case: unit only | implementation notes, Increment 15 | merge |
| G | `nixGate` coverage | unit | source test (no Nix outside `nixexec`); window excludes rows 1–8; lock-order checker | §2.2 | source test **PASS** (unit, with 24 bypass mutations and a live mutation); rows 1–8 shared and `BuildClient` slot unit PASS; window exclusion and lock-order checker PENDING (5b-6/5b-7) | implementation notes, Increment 11 | merge |
| A | API and CLI contract | unit + VM | every §13 endpoint and code, CLI exit codes, routes absent unless enabled | §13 | **implemented (5b-7), PASS** unit + VM; **production enablement implemented (5b-8a), PASS** unit (routes untagged; not configured and failed recovery give 404; fail-closed caller UID; audit fields; `expect.drvPath`) + VM (`nixos-host-build-prod`, the production package: enabled and disabled nodes) | implementation notes, Increments 15, 17 | merge |
| C | classifier | unit | C1–C15, E1–E8 | §2 | **C1–C15 PASS** (unit, the pure classifier). Historical E1–E8 unrecoverable. New path-equivalence criteria (from source: `Classify`'s three production call sites, six paths): C-E1–C-E6 and C-E8 **APPROVED** (owner review 2), C-E7 **intentionally unassigned**; not yet executed: merge evidence required for C-E1, C-E2, C-E3, C-E5 ([S8/C criteria](host-build-s8-c-proposal.md) §2–§3). C is not passed | implementation notes, Increment 1; [S8/C criteria](host-build-s8-c-proposal.md) | 5b-1; merge |
| P1 | hv-02 lock association and census | hv-02 | §17 | §17 | PENDING | — | **merge-time hard gate** |
| P5 | hv-02 daemon environment | hv-02 | §17 | allowlist confirmed or extended with evidence | PENDING | — | merge-time check |
| P2 | hv-02 Case B S1 | hv-02 | §16 on hardware | as S1 | PENDING | — | alternative to S1 |
| `use-cgroups = true` | — | — | — | refused | NOT APPLICABLE: unverified and unsupported; refused by §10.5 | — | — |

No gate is passed by a spike or by design text. Proposed criteria in the
[S8/C criteria](host-build-s8-c-proposal.md) are not gates until the owner
approves them; approved criteria pass only with executed evidence.

**Not reconciled (stale; noted 2026-12-18, documentation only).** This
matrix has not been reconciled since the S8 recorded-checks increment or
with R-S slices 1–5b. In particular, the S8 row omits S8-G2, S8-MON7,
S8-MON8, S8-MON11 and C-E2 (passed) and describes O1 as not fixed (since
fixed); the C row predates C-E2's pass; the JD and J rows predate the
R-S append outcomes, head repair and adoption, and the failed-append
cleanup and its crash evidence. The authoritative S8/C inventory is
[S8/C criteria](host-build-s8-c-proposal.md) §6 (**39 of 42 passed** at the time of this note; *2026-12-23: 40 of 42, after S5's acceptance and the owner's accounting decision, [S8/C criteria](host-build-s8-c-proposal.md) §6*; *2026-12-23, later: C-E7 reclassified NOT APPLICABLE by owner decision (no seventh production path into `Classify`; not passed; still 40 of 42), [S8/C criteria](host-build-s8-c-proposal.md) §2.3 and §6*;
S8-G3 passed 2026-12-18; C-E1, C-E5, C-E6 and S8-MON2 passed 2026-12-21; C-E3 passed 2026-12-22, after a production fix; S8-MON1 passed 2026-12-23, after the owner reworded its criterion (Option A); 38 of 42 before MON1); the R-S evidence is in the implementation notes ("R-S
slices 1–2" to "R-S slice 5b"). This note changes no status in the
matrix: the matrix's own S8 and C rows remain historical and stale (they
do not record, among others, the C-E3 and S8-MON1 passes; the C row
still lists C-E3 as outstanding); for current acceptance status use
§6 of the S8/C criteria ("§6", "Totals" and the final "S8/C STATUS"
line), not this matrix.

## 19. Decisions

Unchanged, awaiting approval with PR 5b authorisation: D1 attestation
producer; D2 `UNCERTAIN` (recorded in ADR-0028 with PR 5b; CLAUDE.md §9
change is yours); D3 CLI exit code 3; D4 refuse when `state.json` is missing
with records; D5 single realisation; D6 Go producer; D7 S1 Case C blocks the
merge; D8 daemon restart during a build → UNCERTAIN; D9 120 s window and idle
wait, 600 s resolve wait; D10 one build execution domain, controller-wide
today, in which **every unresolved UNCERTAIN build blocks admission whatever its
T1–T4 status** and only a completed authorised resolution (roots released)
reopens it (corrected in revision 14, §9.4); D11 `STRATA_BUILD_ID` marker,
supplementary; D12 start gate. Accepted
in revision 10: T4 mount-device association; `use-cgroups = false`; empty
dry-run; S1 merge-test fidelity; P1 as a merge-time hard gate.

**D13** (missing-lock rule, §8.4): **conditional** on P1 (b).

**D14** (producer as `ExecStartPost` with a `Type=exec` drop-in, §10):
supported by K3 and K4; acceptable, with P5 confirming the hv-02 environment
before merge.

**Proposed in revision 13:**

- **D15** root registration by `nix build --out-link` on an opaque path,
  with the §5.3 guards, and frontier = top-level `.drv` plus present required
  outputs (C1); conditional on K5. *K5 accepted 2026-11-29; the guard 3
  contract and guard 6 (resolved binary) and guard 7 (overwrite pre-check)
  added in revision 15.*
- **D16** indirect roots only, per-build input directories, startup repair
  limited to re-registering an unchanged link (C2); conditional on K6.
  *Revision 15 (design accepted): an intent without `ROOT_CREATED` is an
  incomplete registration settled by §11.5.1; root-registration and
  build-execution state are separate (§11.5.2); attributable temporary links
  are cleaned by §11.7; release and cleanup reported separately.*
- **D17** API and CLI contract of §13, including `strata host resolve <id>`
  dispatching by ID form and `strata host recover-root` (I6).

## 20. Implementation stages

Each stage is a separately reviewable PR with its own tests; the host build
API stays disabled until 5b-8 (since 5b-8a: off unless explicitly enabled);
all merge gates apply to 5b-8: a passing 5b-8a doesn't make the branch
merge-ready, 5b-8b and 5b-8c are reported separately. Authorisation of
every stage is a separate decision.

| Stage | Content | Depends on |
|---|---|---|
| 5b-1 | Pure classifier, evidence schema, C1–C15, E1–E8 | — |
| 5b-2 | Strict derivation decoder, dry-run parser, monitor record parser | — |
| 5b-3 | `/proc/locks` grammar and observation, lexical lock path, `statx`/`mountinfo` store identity, D13 matcher (unit tests on fixtures) | K1, K2, K7 (accepted); revision 14 accepted |
| 5b-4 | `nixexec` package and gate modes (incl. N24); planner; root registration, verification, release, startup root recovery (§11.5–11.5.2), temporary-link cleanup (§11.7); journal (§12) | 5b-2; K5 (accepted); K6 design (revision 15, accepted); its own authorisation |
| 5b-5 | Attestation producer (Go), `Type=exec` module drop-in, reader | K3, K4 (done); revision 14 accepted |
| 5b-6 | Start gate, realisation, monitor, T1–T3 collectors, B5 scan, re-observation window | 5b-1–5b-5 |
| 5b-7 | Controller integration: state machine, target identity, admission, resolve, recover-root, CLI (API disabled) | 5b-6 |
| 5b-8a | API enablement: runtime opt-in (§13.1), evaluator isolation, production-package VM test, fault-injection capability report, fail-closed caller UID, audit fields, `expect.drvPath` validation (implementation gates: unit, module and VM tests) | 5b-7 |
| 5b-8a-D6 | Resolve lifetime and interruption (§9.3): controller-owned resolve, `RESOLVE_INTERRUPTED`, fresh-attempt retry with numbered evidence files (implementation gates: unit and VM tests) | 5b-8a |
| 5b-8b | Merge evidence: VM merge tests (S1–S8, T-FOD-present, B5, J, K-derived tests); §18 reconciled | 5b-8a |
| 5b-8c | Physical validation on hv-02: P1, P5 (recorded separately from VM results) | 5b-8a |

## 21. Unresolved questions

1. Whether P1 (b) shows a lock-free store device and a sub-page `/proc/locks`
   regularly attainable on hv-02 (decides D13).
2. hv-02's nix-daemon environment (P5).
3. *(Closed: [C] Linux 6.18.64 confirms the single-pass, one-page read
   behaviour, §8.3; other kernels are unsupported, §8.5.1.)*
4. *(Closed in revision 15: K5 accepted; §5.3 guard 3.)*
5. *(Closed: the K6 correction is accepted as a design; implementation
   tests RC1–RC8, TL1–TL6 pending.)*
6. *(Closed in revision 15: K7 accepted; P1 remains.)*
7. Whether the `store` key and its default appear in the pinned binary's
   `nix config show --json` as assumed by §10.5 (S5 implementation tests; if
   absent, `realStoreDir` isn't established and T4 fails closed).
8. Performance of one registration process per frontier path (S7); batching
   is not specified until measured.
9. How a successful resolution of a `journal-corrupt` build is recorded,
   given that §12.3 forbids appending after a non-torn invalid record. Until
   specified, such a build can't be resolved and keeps admission blocked
   (fail-closed, §9.4 condition 3).
10. *(Closed 2026-12-01: a build-root intent without a durable
    `ROOT_CREATED` stays unresolved and preserved at startup, §11.5.2
    rule 7 and RS5 unchanged. The proposed §11.5.1-style settlement was
    rejected. Only the live path records its result.)*
11. *(Closed: N36 specified in §8.5.2, implemented and accepted at its
    demonstrated level; N37 deferred.)*
12. *(Closed 2026-12-01, N51: an empty build set never reaches the
    `BuildClient` operation. Realisation refuses it before the build-root
    intent and the gate. 5b-7 detects B = ∅ before realisation and records
    the no-op (`already-present`) through its own path without a gate.
    T4's empty-planned-lock-set rule, §8, is unchanged.)*

## 22. Scope of this revision

**5b-8a final hardening (2026-12-04; implementation notes Increment 20):**
§12.5 release diagnostics; §13.3 `--wait`: the settlement contract
required, `--timeout`, stopping on a release that can't progress. No
record, state, admission or root change.

**5b-8a follow-up (2026-12-02; implementation notes Increment 19):**
§12.5 outcome and root release (`rootRelease`, settled); §13.2 summary;
§13.3 `--wait` waits until settled. No record, state or admission change.

**Stage 5b-8a-D6 (2026-12-02; implementation notes Increment 18):** §9.3
lifetime, interruption and retry, and (verification closure) the
acceptance/shutdown linearisation; §12.2 `RESOLVE_INTERRUPTED`, `RESOLUTION`'s
`n`, the resolve records' `attempt`; §13.2 retrieve (`lastResolve`) and
resolve (503 codes; the resolve's own context) rows, §13.3 resolve; §18 new
RI row; §20 5b-8a-D6 row. Only `RESOLUTION` precedes a release of roots, as
before. Unchanged: D10, the build and plan identity, the target epoch and
generation, attestation, the start gate, the monitor, T1–T5, the journal
format and hash chain, root registration and release, RS5, the no-op, N60,
startup recovery before the API, the route opt-in, evaluator isolation,
the controller's sandbox.

**Stage 5b-8a (2026-12-02; implementation notes Increment 17):** §13.1
Enablement (runtime opt-in `strata.gitops.hostBuild.enable`) and evaluator
isolation; §13.2 create reply corrected to the flat summary (D4, the
implementation's reply); §13 implementation note superseded; §18 A, new X8
and EI rows; §20 5b-8 split into 5b-8a (implementation), 5b-8b (merge
evidence) and 5b-8c (hardware), all merge gates still applying before the
branch merges. Unchanged: D10, the build and plan identity, the target
epoch and generation, attestation, the start gate, the monitor, T1–T5,
the journal, root registration and release, RS5, the no-op, N60, startup
recovery before the API, the controller's sandbox.

**5b-7 review (2026-12-01; implementation notes Increment 16):** no
design text changed. §13 implementation note: the interpretation formerly
numbered N52 (a duplicate of Increment 13's N52) is N60. §18 X6 row: the
test-only fault-injection race behind the intermittent `nixos-host-exec`
result. N60 decided: §3 now states that a build request needs an existing
evaluation of the current target, admission records its identity (§12.1,
unchanged), and VALIDATING re-confirms the evaluated system and its
identity without evaluating; §2.2 row 2's caller column corrected
accordingly. Documentation only; no behaviour changed.

**Stage 5b-7 decisions and implementation (2026-12-01):** §3 target
epoch and generation (decided: persisted epoch and counter); new §11.8
(decided: the no-op is SUCCEEDED `already-present` with a registered output
root of a distinct kind); §5.4, §11.6 and §13 implementation notes; §12.2
`NOOP` and the recover-root intent; §18 rows. Unchanged: §13.1 enablement
(routes only in test builds until 5b-8), D10, RS5 and §11.5.2 rule 7, K5,
K6 ownership and N45 ordering, N19, N34–N36, N46–N51, T1–T4, B1–B6, the
monitor, the start gate and the Nix execution boundary.

**5b-6 review decisions (2026-12-01):** §9.1 N50 note; §11.5
scope and §11.5.2 rule 7 (§21 item 10 decided: RS5 kept); §21 items 10
and 12 closed (12: N51, empty build set refused before realisation; the
no-op is 5b-7's); §18 S4 and X6 rows. RS1–RS5, T1–T4, D10, K5, K6 and §13.1
unchanged.

**Stage 5b-6 (2026-11-30; implementation, not a design revision):** §9.1
implementation note (gate subcommand, N50 `invocation` in `GATE`); §18 S4
and new X6 rows. Not changed: §21 item 10 (still open; proposal in the
implementation notes, Increment 13) and the T4 empty-lock-set rule (N51,
reported for decision).

**N46 and N48 (2026-11-30):** §13.1 refusal table and explanation;
§18 N46 and N48 rows. These resolve the review items: N46's code and
refusal point are accepted, and N48 adds evaluation provenance in place of
a version guard. N49 is resolved: `BuildClient` remains the realisation
gate, and K5 remains the separate registration contract.

**Remaining 5b-4 parts (2026-11-30; implementation, not a design
revision):** §2.2 implementation note; §18 G, S6, T-FOD-present and the
new PL row. N46 (the refusal code for `__noChroot` and `recursive-nix`
in B) and N49 (the `BuildClient` naming) are interpretations recorded in
the implementation notes, Increment 11, for review. No accepted contract
changed.

**N45 (2026-11-30):** §11.4 durable publication and release ordering
added (accepted correction from the hard-VM-stop finding); §18 N45 row.

**K6 slice of 5b-4 (implementation, not a design revision):** code in
`internal/nixexec`, `internal/buildjournal`, `internal/hostroots`; test
results in the implementation notes, Increment 8; §18 RC, RS and TL rows
updated. No design text changed; N38–N44 (implementation notes) record the
interpretations for review.

**Revision 15, item 4 (N34–N36):** §8.3 token set and read explanation,
new §8.5, §18 rows N34–N36 and L1–L5 status, §21 items 3 and 11. The
corresponding code is in `internal/hostbuild` (`locks.go`, `t4prereq.go`),
`internal/hostbuild/lockobs`, and the gitops module's kernel declaration.

**Revision 15:** design text only. It records the K5 and K7 acceptance
(§5.3, §8, §18–§21) and the K6 correction (§11.2–§11.7, §12.2, §12.4, §15,
§18–§21), which awaits re-review. No test named in it has been implemented
or run; RC1–RC8 and TL1–TL6 are PENDING. No code, NixOS module or other
document was changed by it, apart from the verification report and the
implementation notes.

**Revision 14:**

Design text only. No Strata code, test, NixOS module, PR 5a, CLAUDE.md, ADR,
`host-lifecycle.md` or roadmap was changed; no spike was run for revisions 13
or 14; PR 5b implementation has not started. Revision 14 changes only D10
admission (§2 overview, §9.3–9.4, §12.3, §13.2–13.3, §18, §19, §20, §21
item 9) and the CLI exit-status wording.
