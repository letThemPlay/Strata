# Host build: S8 and C acceptance criteria

**Status (revision 5, after the owner's fourth review; evidence updated by the MON6, MON4, MON3, MON9, MON12 and BOOT increments, the BOOT2 evidence closure, the pre-GATE increment, the R3/R4 increment, the R5 increment, the R6 increment, the R7 increment, the R8 increment, the R11 increment, the R12 increment, the Q5 increment and the recorded-checks increment, then the G3 increment and recorded checks 2–8 (slice A; C-E1; C-E6; C-E5; MON2; C-E3; MON1, after the owner's Option A decision); the owner's Q4 decision recorded in §5; reconciled in §6): partly approved. Current result: 40 of 42 passed (§6; 39 of 42 until S5's acceptance and the owner's accounting decision of 2026-12-23). C-E7 NOT APPLICABLE by owner decision of 2026-12-23 (not passed; previously unassigned).**

*Header reconciled with §6 (2026-12-18, documentation only):* this
summary had not been updated for the recorded-checks increment (S8-G2,
S8-MON7, S8-MON8, S8-MON11 and C-E2 passed there; §6 and the
implementation notes, "S8 recorded checks"). §6 is the authoritative
inventory: **28 of 42 passed**. No status changed in this reconciliation.

*Updated (G3, 2026-12-18):* S8-G3 passed (U) after the owner's three
approved decisions and the G3-A–G3-D evidence (§1.3 "S8-G3 finding";
implementation notes, "Owner decisions and G3 acceptance"). §6 now
records **29 of 42 passed**.

*Updated (slice A, 2026-12-18):* S8-MON5, S8-MON10, C-E4 and C-E8
passed (unit; test code only, criteria unchanged; implementation notes, "S8 recorded checks 2"). §6 now
records **33 of 42 passed**. MON1 stays open pending the owner's
decision (its pass condition versus the observed row 12).
*[Subsequently (2026-12-23): the owner approved Option A; MON1's criterion was reworded to the externally killed client and MON1 passed (U and V); S8 is now 39 of 42 — the MON1 update below, §1.5, §6, and implementation notes, "S8 recorded checks 8: MON1 (owner decision Option A)".]*

*Updated (C-E1, 2026-12-21):* C-E1 passed (V, its required level; VM
test code only, criterion unchanged; implementation notes, "S8 recorded
checks 3"). §6 now records **34 of 42 passed**. C-E6 has provisional
reachable-state VM evidence and is **not passed**, pending the owner's
decision on its evidence level. C-E5 is unchanged.

*Updated (C-E6, 2026-12-21):* C-E6's wording clarified to the policy the
implementation enforces (a conjunction: `TERMINAL` SUCCEEDED and the
applicable success evidence verified; §2.3) and C-E6 passed (U, its
accepted level; test code only; implementation notes, "S8 recorded
checks 4"). §6 now records **35 of 42 passed**. C-E5 is unchanged.

*Updated (C-E5, 2026-12-21):* C-E5 passed (U, its required level; test
code only, criterion unchanged; the real executor and the real record
view, `Manager.Show`; implementation notes, "S8 recorded checks 5"). §6
now records **36 of 42 passed**.

*Updated (MON2, 2026-12-21):* S8-MON2 passed (U and V, its required
levels; test code and the test-only `execprobe` driver only, criterion
unchanged; owner decision Q-MON2: U an actual unapproved build start
through the real executor, V the production missing-list guard, which
acts before any unapproved build start; implementation notes, "S8
recorded checks 6"). §6 now records **37 of 42 passed**.

*Updated (C-E3, 2026-12-22):* C-E3 passed (U and V, its required
levels; criterion unchanged, not amended to accept row 1). It needed a
**narrow production change** (`internal/hostexec/executor.go`: the
post-exit validity check and build-root completion on
`context.WithoutCancel`, each Nix process still bounded by the runner's
2-minute timeout; no timeout, unit or classifier change), after the C-E3
Step 0 diagnostic had shown row 1 `evidence-incomplete` on the unfixed
path (implementation notes, "C-E3 Step 0" and "S8 recorded checks 7").
§6 now records **38 of 42 passed**. MON1 stays open (owner decision).
*[Subsequently: decided and passed; see the MON1 update below.]*

*Updated (MON1, 2026-12-23):* the owner decided the open MON1 question
(its pass condition versus the observed `complete` monitor status and
row 12) by approving **Option A**: MON1's criterion is reworded to the
externally killed client (§1.5; the superseded wording is kept there).
S8-MON1 passed (U and V, its required levels; test code only, no
production, classifier or monitor change; implementation notes, "S8
recorded checks 8"). §6 now records **39 of 42 passed**.

*Updated (Q3, 2026-12-23; documentation only):* the owner decided Q3.
S5's unrecoverable revision 9 "13-case" list is superseded by a 28-row
traceability matrix (26 mandatory, 2 supporting; §4). **S5 stays
WITHHELD** until its mandatory evidence and four negative controls are
done and reviewed (§4, closure campaign R1–R5). The count is unchanged:
**39 of 42 passed**.

*Updated (S5 R1, 2026-12-23; documentation only):* campaign item R1 is
done. The current-tree `nixos-nix-attest` VM test **passed** (12 of 12
subtests; §4, "R1 result (2026-12-23)"). R2–R5 remain outstanding, so
**S5 stays WITHHELD** and the count is unchanged: **39 of 42 passed**.

*Updated (S5 R2, 2026-12-23; test code and documentation):* campaign item
R2 is done. In the VM, the controller's own unit context was refused
`set-environment`, `set-property` and writes to `nix.conf`, and the
daemon's state was verified unchanged. Each refusal was attributed to its
boundary, and five negative controls were caught (§4, "R2 result
(2026-12-23)"). R3–R5 remain outstanding, so **S5 stays WITHHELD** and the
count is unchanged: **39 of 42 passed**.

*Updated (S5 R2 follow-up, 2026-12-23; test code and documentation):*
**R2 is provisional.** A read-only review of the authorization evidence
found two problems: the negative-control table was misworded, and
systemd's Varlink interface had not been tested.

The follow-up added a Varlink attempt and logged systemd's polkit queries
(§4, "R2 follow-up (2026-12-23)"). In the VM:

- the controller's Varlink `SetProperties` request is refused by
  authorization and changes nothing;
- the earlier D-Bus and file-system evidence holds;
- all five negative controls remain valid.

A Varlink negative control can't be granted narrowly (systemd 262 passes
no unit or verb to polkit for Varlink), so that acceptance item is
unresolved. R2 stays provisional, **S5 stays WITHHELD**, and the count is
unchanged: **39 of 42 passed**.

*Updated (S5 R3–R5, 2026-12-23; test code and documentation):* R3, R4 and
R5 **passed** (§4, "R3, R4 and R5 results (2026-12-23)"):

- R3: V08's byte identity without a restart, and the new invocation and
  source metadata after one (VM);
- R4: A03's present user files, precedence and `extra-` appending (unit,
  and additionally VM);
- R5: all four negative controls caught at their intended assertions.

R2 remains provisional, so **S5 stays WITHHELD** and the count is
unchanged: **39 of 42 passed**.

*Updated (S5 R2 disposition, 2026-12-23; test code and documentation):*
R2 is classified **provisional, owner decision required** (§4, "R2
disposition and S5 acceptance review (2026-12-23)"):

- no Varlink operation in systemd 262 can be granted as narrowly as NC-B;
- polkit's decisions are now observed directly;
- 25 of the 26 mandatory S5 rows pass, and V12 is open on that decision.

**S5 stays WITHHELD**; the count is unchanged: **39 of 42 passed**.

*Updated (S5 acceptance, 2026-12-23; documentation, plus one
`nixos-host-exec` run):* the owner approved the R2 criterion 6
disposition. R2 is assessed against V12's original five attempts and
**passed**; the Varlink negative control is recorded as not safely
testable, not as passed. All 26 mandatory S5 rows pass, and **S5 is
ACCEPTED** (§4, "Owner decision on R2 criterion 6, and S5 acceptance
(2026-12-23)"). The §6 count stays **39 of 42** by owner instruction (see
the accounting note there). *[Superseded the same day by the owner's
accounting decision below: 40 of 42.]*

*Updated (S8 accounting, 2026-12-23; documentation only):* the owner
decided that accepted S5 counts as a passed row of the 42-row inventory
(§6, "S8 accounting decision (2026-12-23)"). **Current result: 40 of 42
passed**; S8-M13 is excluded and C-E7 unassigned. No test was run, and no
other status changed. *[Later the same day: C-E7 reclassified NOT APPLICABLE
by owner decision; see the next note.]*

*Updated (C-E7 reclassification, 2026-12-23; documentation only):* the
owner reclassified C-E7 from UNASSIGNED to **NOT APPLICABLE** (§2.3,
"C-E7 reclassification (2026-12-23)"). **Current result: 40 of 42
passed**; 1 excluded by design (S8-M13), 1 not applicable (C-E7), 0
unassigned. C-E7 is not passed and is not counted as passed. This is an
owner-approved classification, not a test result; no test was run, and
no other status changed.

| Group | Status |
|---|---|
| S8-R1–R12 (restart at each workflow state) | **APPROVED** with the amendments of revision 2 (owner review 2); **S8-R1 PASSED** (VM, pre-GATE increment); **S8-R3, S8-R4 PASSED** (VM, R3/R4 increment); **S8-R5 PASSED** (VM, R5 increment); **S8-R6 PASSED** (VM, R6 increment); **S8-R7 PASSED** (VM, R7 increment); **S8-R8 PASSED** (VM, R8 increment); **S8-R9 PASSED** (U + VM, R9 increment); **S8-R10-a, S8-R10-b PASSED** (U + VM, R10 increment); **S8-R11 PASSED** (U + VM, R11 increment); **S8-R12 PASSED** (U + VM, R12 increment); **S8-R2 PASSED** (VM, Q5 increment: Q5 resolved, §1.2) |
| S8-G1–G3 (start-gate boundaries) | **APPROVED** (owner review 2); **S8-G1 PASSED** (VM, Q5 increment); **S8-G2 PASSED** (VM, recorded check, recorded-checks increment); **S8-G3 PASSED** (U, G3 increment: owner decisions, §1.3 "S8-G3 finding") |
| S8-BOOT1–BOOT4 (reboot recovery, new) | **APPROVED** with amendments (owner review 3); U-BOOT1–U-BOOT3 resolved; **all four PASSED** (VM, `nixos-host-boot`, BOOT increment) |
| S8-MON1–MON12 (monitor and realization failures; proposed in revision 2 as "S8-M1–M12") | **APPROVED** with five clarifications (owner review 4); **S8-MON3 PASSED** (VM + unit, MON3 increment), **S8-MON9 PASSED** (VM + unit, MON9 increment), **S8-MON12 PASSED** (VM + unit, MON12 increment), **S8-MON4 PASSED** (VM, MON4 increment), **S8-MON6 PASSED** (VM + unit, MON6 increment), **S8-MON7, S8-MON8, S8-MON11 PASSED** (unit, recorded checks, recorded-checks increment); **S8-MON5, S8-MON10 PASSED** (unit, recorded checks 2, slice A); **S8-MON2 PASSED** (U + VM, recorded checks 6); **S8-MON1 PASSED** (U + VM, criterion reworded by owner decision Option A, recorded checks 8) |
| S8-M13 (revision 2) | **EXCLUDED**: no objective design requirement supports it |
| C1–C15 | existing classifier tests (unchanged) |
| C-E1–C-E6 (path equivalence) | **APPROVED** (owner review 2); **C-E2 PASSED** (VM, recorded check, recorded-checks increment); **C-E4 PASSED** (unit + existing VM integration, slice A); **C-E1 PASSED** (VM, recorded checks 3); **C-E6 PASSED** (unit, wording clarified, recorded checks 4); **C-E5 PASSED** (unit, recorded checks 5); **C-E3 PASSED** (U + V, production fix, recorded checks 7) |
| C-E7 | **NOT APPLICABLE** (owner decision 2026-12-23: no seventh production path into `hostbuild.Classify`; no acceptance condition; not passed; §2.3 "C-E7 reclassification"). *Previously:* **intentionally unassigned** (owner review 2) |
| C-E8 (encode/decode equivalence) | **APPROVED** (owner review 2); **PASSED** (unit, slice A) |
| S5 (daemon-effective configuration attestation; 28-row matrix, Q3 decided 2026-12-23) | **WITHHELD**: mandatory evidence and negative controls outstanding (§4); *updated 2026-12-23:* R1, R3, R4 and R5 passed, R2 provisional (Varlink negative control unresolved); *disposition 2026-12-23:* 25 of 26 mandatory rows PASS, V12 OPEN pending an owner decision on R2 criterion 6 (§4); ***ACCEPTED 2026-12-23*** (owner decision; 26/26 mandatory rows; §4); counted in §6 from the owner's accounting decision of 2026-12-23 (**40 of 42**) |

Approved means approved as an acceptance criterion. Passing needs
executed evidence that satisfies the approved criterion, recorded in the
implementation notes. **Only S8-R1, S8-R2 and S8-G1 (§1.3), S8-R3, S8-R4, S8-R5, S8-R6, S8-R7, S8-R8, S8-R9, S8-R10-a, S8-R10-b, S8-R11 and S8-R12 (§1.3), S8-BOOT1–BOOT4 (§1.4), S8-MON3, S8-MON4, S8-MON6, S8-MON9 and S8-MON12 (§1.5
"Evidence status"), S8-G2, S8-MON7, S8-MON8, S8-MON11 and C-E2 (recorded-checks increment), S8-G3 (§1.3, G3 increment), S8-MON5, S8-MON10, C-E4 and C-E8 (recorded checks 2, slice A), and C-E1 (recorded checks 3), and C-E6 (recorded checks 4), and C-E5 (recorded checks 5), and S8-MON2 (recorded checks 6), and C-E3 (recorded checks 7), and S8-MON1 (recorded checks 8), and S5 (accepted 2026-12-23, §4; counted by the owner's accounting decision, §6) are passed: 40 of 42 (§6)**; the other two rows are not passed (S8-M13 excluded by design; C-E7 not applicable by owner decision of 2026-12-23, unassigned until then). S8 as a
whole is **not complete**.
*Updated 2026-12-23:* S5 is accepted (§4), and is not added to this count
by owner instruction (§6 Totals note). *[Superseded the same day: the
owner decided S5 counts; 40 of 42 (§6, "S8 accounting decision").
Until then this sentence read "are passed: 39 of 42 (§6)" and "(S8-M13
excluded, C-E7 unassigned, S5 withheld)".]*

## 0. Why this exists, and what it is not

The [design addendum](host-build-design-addendum.md) defines S8 (restart
and recovery, §15) partly as "R1–R12, M1–M13 and G1–G3 as specified in
revision 9", and gate C (§2, §18) by "C1–C10, E1–E8 (revision 9)".
Revision 9's text was never committed: no revision of the addendum (from
`bdf9373` on), no other repository document and no record on the
development machine defines R1–R12, M1–M13, G1–G3 or E1–E8 (36 IDs).

**This is a new specification derived from the current design and source;
it replaces the missing one and does not reconstruct or authenticate
revision 9.** The approvals above concern these new criteria only. The
new IDs (S8-R…, S8-G…, S8-BOOT…, S8-MON…, C-E…) deliberately differ from
the historical ones, which remain **unassigned historical IDs**.

Repository evidence about the historical IDs (the only evidence):

- VR (pre-implementation verification) §11, P4: "**S8 reboot cases
  (M10–M13)**, after implementation. These can run in a VM; on hardware
  only if you want physical reboot evidence." No other committed text
  names M10–M13; none defines them. Hence the separate reboot matrix
  (§1.4) and the renamed monitor group (§1.5): the historical M range
  included reboot cases that a monitor group must not silently drop.
- VR's coverage table lists "E1–E8" under "Restart recovery (Path B),
  classifier"; the implementation notes (Increment 1) say "E1–E7 need the
  live, shutdown and recovery paths and kill injection … E8 is covered
  only as encode/decode equivalence". The historical E1–E8 mapping is
  **unrecoverable**; C-E1–C-E6 and C-E8 are new criteria (§2).
- C1–C10 were interpreted when 5b-1 was implemented; C11–C15 come from
  revisions 11–12.

Terms: **Proposed**, **Approved**, **Excluded**, **Unassigned**,
**Executed** (run, named in the implementation notes), **Passed**
(executed evidence satisfying an approved criterion). Levels: **U** unit,
**V** NixOS VM (real Nix daemon and controller unit; process kills,
`machine.crash()` hard stops, VM reboots), **H** physical hardware.
**Physical power-loss durability is a separate, outstanding validation
item (P-hardware): a controlled VM reboot or `machine.crash()` is not
power loss.**

## 1. S8: restart and recovery

### 1.1 Already defined (not part of this specification)

Reconciled as their own §18 rows: B5 (§9.2), J (§12.5), the §11.5 startup
root recovery table, RC1–RC8, RS1–RS5, TL1–TL6, AD1–AD6, and §15's
cross-cutting assertions (a changed boot ID alone never establishes B5, T1
or T2/T3; refusals leave the classification and roots unchanged).

### 1.2 S8-R: restart at each workflow state — APPROVED

Pass conditions are observable in the build's journal, its files, `strata
host show --json` (`state`, `outcome`, `rootRelease`, `settled`, root
reports), admission (`buildAdmission`), the Nix store and the nix-daemon's
journal. "Restart" here is a controller process restart (stop or kill,
then start) in the same boot; reboots are §1.4.

**S8-R1 — interrupted before the start gate, in PENDING, VALIDATING or
PLANNING.** §2, §12.4, §11.4.
- *R1-a outcome:* startup recovery journals `STATE→FAILED` and
  `TERMINAL{FAILED, interrupted-before-build}`; no `GATE`; never re-run.
- *R1-b root release (separate):* the input roots' release is journaled
  after `TERMINAL` (`ROOTS_RELEASE_INTENT`, then `ROOTS_RELEASED`) and
  `rootRelease` is `complete`, or `pending`/`incomplete` with `settled`
  reflecting it. A terminal outcome alone never proves a release.
- Candidate: U `TestCreateShutdownAtStages`, `TestCreateAcceptanceWins`.
  **Merge-required: V** hard kill during PLANNING, then restart.

**S8-R2 — crash after the final check, before `GATE`.** §9.1, §12.4.
- Persisted boundary (`buildctl.finalCheck`, `hostexec.Realize`):
  `FINAL_CHECK`, then a separate `STATE{PLANNING→BUILDING}`; then
  `ROOT_INTENT{kind: build}`; then the client started held at the start
  gate (spawned, not released); then `GATE`; then the release. A crash in
  any of the four windows before `GATE` leaves no `GATE`.
- *Outcome:* realization step `not-started` →
  `TERMINAL{FAILED, interrupted-before-build}`; a build-root intent
  without `ROOT_CREATED` stays unresolved (RS5).
- *Nix-non-execution evidence:* no `GATE`; B's outputs invalid; no build
  log for B; and the **Q5 criterion** below.
- **Q5 criterion (accepted, Q5 increment; supersedes the original
  wording).** After `FINAL_CHECK`, and until a durable `GATE` exists, no
  build client is released and no build-execution operation is
  initiated. Every process the controller starts (its user, wherever it
  is in the process tree) may only:
  1. run `Realize`'s documented read-only daemon checks, each exactly as
     listed, with the plan's verified Nix client: `nix-store
     --check-validity F` and `nix-store --query --roots F` for each
     frontier path F (`hostroots.Verify`), and `nix --extra-experimental-features
     nix-command store info --json --store daemon` (the attestation's
     N24 check). These are the only permitted nix-daemon connections;
  2. run the local commands that open no store connection: `nix
     --version` (guard 6, the attestation reader's own Runner) and
     `systemctl show` (N50 and the attestation's unit reads);
  3. be the held start-gate process (the controller binary, `build-gate`
     with this plan's exact arguments), which execs nothing and connects
     nothing while held.

  Any other Nix command and any other daemon connection fails the
  criterion, whether or not it is build-capable: the criterion is an
  allowlist, not a list of build commands. Each permitted check is
  attributed individually (command, resolved executable, parent process,
  time). The approved build client is the gate process whose identity
  `GATE` records; it may exec Nix only after `GATE` is durable. It is the
  only process that may realise the approved build set. `GATE_RELEASED`
  is journaled *after* the release: it records the release and does not
  precede it.
- *Original wording (superseded by Q5):* "no accepted nix-daemon
  connection from a process of the controller unit's cgroup after
  `FINAL_CHECK`". It forbade, by design, the three read-only checks above.
- Candidate: V `host-build` "crash after the final check, before the
  client"; V `host-exec` "gate: killed before GATE". **Merge-required: V**
  the daemon-connection assertion for the before-`GATE` windows (it
  exists only after `GATE`).

**S8-R3 — `GATE` without `EVIDENCE` → Path B; UNCERTAIN
`controller-restart`; never re-run.** §2, §9.2. Pass: `PATH_B`,
`EVIDENCE`, `TERMINAL{UNCERTAIN, controller-restart}`; no second `GATE`;
roots kept; admission blocked. Candidate: U `TestRecover`; V `host-exec`
"gate: killed after the durable GATE", "controller killed mid-build".

**S8-R4 — an evidence file without `EVIDENCE` is ignored.** §12.5. Pass:
as R3; the stray file byte-identical; recovery's evidence under a
different number. Candidate: U `TestRecoverEvidenceFileWithoutRecord`; V
`host-exec` "killed between the evidence file and EVIDENCE".

**S8-R5 — committed `EVIDENCE` without `TERMINAL` → `Classify` of that
evidence, equal to the live result.** §2. Candidate: U `TestRecover`.
**Merge-required: V** kill at `exec-after-evidence`, restart, compare.

**S8-R6 — `TERMINAL` present → unchanged; root release a separate
stage.** §2, §11.4, §12.5. Candidate: U `TestRecover` idempotence,
`TestReleaseCrashAfterTerminal`; V `host-build` "killed after the
outcome, before the root release".

**S8-R7 — committed `NOOP` without `TERMINAL` → completed from its
committed evidence; distinct from ordinary builds.** §11.8. Candidate: V
`host-build` "no-op committed, crash before TERMINAL".

**S8-R8 — daemon restart mid-build → never SUCCEEDED**
(`TERMINAL{UNCERTAIN, daemon-restarted}`). §2, D8. Candidate: V
`host-exec` "daemon restart mid-build".

**S8-R9 — boot identity after a reboot (per observation).** §9.2, §15.
Source: `hostexec.EvaluatePathB`. A malformed `GATE` identity or an
unknown current boot ID establishes nothing (fail closed); B1/B2 compare
controller invocations, independently of the boot; a changed boot ID
establishes **B3** and **B4** only; **B5** is never established by it
(the scan runs; Path B needs it clean); the recovery classification stays
row 2 UNCERTAIN; a resolve still needs T1–T5 in the new boot. Pass: the
`PATH_B` record shows `recordedBootId` ≠ `bootId`, `b3` and `b4` true and
the `b5` outcome; no `RESOLUTION` or root release follows from the boot
change; admission blocked. Candidate: U `resolve_test` "a reboot (changed
boot ID) alone never establishes B5", `pathb_test`. Its VM evidence is the
reboot matrix (§1.4: S8-BOOT1, BOOT3).

**S8-R10 — resolve interrupted.** §9.3. Both cases preserve roots and
keep admission blocked until a resolution completes (`RESOLUTION`, then
`ROOTS_RELEASED`):
- *R10-a graceful* (controller shutdown): `RESOLVE_INTERRUPTED{stage,
  observed}`; no `RESOLUTION`. Candidate: U `TestResolveInterrupted`; V
  `host-build` D6 shutdown subtest.
- *R10-b hard kill*: no record of the attempt; nothing settled for it at
  restart; the next attempt is numbered after the recorded ones; an
  uncommitted resolution file is kept and never read. Candidate: U
  `TestResolveStoppedAttemptLeftovers`, `TestResolveAttempts`.
  **Merge-required: V** kill during the resolve window.

**S8-R11 — `RESOLUTION` without `ROOTS_RELEASED` → the release completes
at startup; admission opens only after it is journaled.** §9.3, §9.4.
Candidate: U hostroots N44 tests, `TestReleaseNoopAndResolution`; V
`host-roots` "N44 regression".

**S8-R12 — `recover-root` interrupted.** §11.6, §12.4. Recovery may
recreate the build root; **no unaccounted-for link may remain** (any link
present is the build's created, unreleased root in its journal); a link
is reported recovered only after it verified and `ROOT_RECOVERED` was
journaled; at startup an unsettled intent is settled exactly once.
Candidate: U `TestRecoverRootJournalFailure`,
`TestRecoverRootKilledAfterIntent`, the `accounted` invariant.
**Merge-required: V** hard kills at `recover-root-after-intent` and
`recover-root-after-verify`, restart, `accounted` on the real store.

### 1.3 S8-G: start-gate boundaries — APPROVED

| ID | Behaviour | Pass condition | Candidate | Level |
|---|---|---|---|---|
| S8-G1 | killed before `GATE` is durable | no `GATE`; FAILED `interrupted-before-build`; B's outputs invalid (R2's Q5 criterion applies) | `host-exec` "gate: killed before GATE" | V |
| S8-G2 | killed after the durable `GATE`, before release | the daemon never accepted a connection from the gated PID; UNCERTAIN `controller-restart`; admission blocked | `host-exec` "gate: killed after the durable GATE" | V |
| S8-G3 | `GATE` journaling fails | **G3-A–G3-D** (owner decisions, 2026-12-18; §1.3 "S8-G3 finding"): the held client is released only on COMMITTED; on any other outcome it is aborted ("Nix not started") and nothing is built. A: verified cleanup (NOT_COMMITTED): no `GATE`, journal usable. B: `head.json` repaired (COMMITTED): exactly one `GATE`, `head.json` current, released only then. C: durable `GATE`, INDETERMINATE: refused, nothing compensating, adopted at startup, Path B, no Nix start in recovery, roots and admission fail closed. D: cleanup unproven, INDETERMINATE: refused, no further write or truncation, restart required. *Original wording (historical):* "no `GATE`; the held client aborted ("Nix not started"); nothing built" | `TestGateFailedAppendCleanup`, `TestGateHeadFailureRepaired`, `TestGateHeadFailureAborts` (`hostexec`); `TestGateCleanupWorkflow`, `TestGateIndeterminateWorkflow` (`buildctl`); originally `TestGateNotDurableAborts` | U (unit acceptable) |

#### S8-G2 recorded check (recorded-checks increment)

**Passed** (VM; process kill; not power loss). Criterion (unchanged): killed
after the durable `GATE`, before release → the daemon never accepted a
connection from the gated PID; UNCERTAIN `controller-restart`; admission
blocked. Evidence: `nixos-host-exec` "gate: killed after the durable GATE,
before release", executed fresh (derivation `1azq0f4y…-vm-test-run-strata-host-exec`,
built, not reused; exit 0). Clause by clause:

- *Killed after the durable `GATE`, before release:* the test-only fault
  point `gate-after-record` SIGKILLs the process after `GATE` is
  journaled and before the release byte; `Result=signal` is asserted.
- *The gated PID:* `pid` is read from the journal's `GATE` payload (the
  gate helper's PID, `startTicks`, boot ID asserted by N50).
- *No accepted connection from it:* `assert pid and not daemon_saw(pid)`
  (nix-daemon's journal has no `accepted connection from pid <pid>,`);
  also `not valid(out_of(top3))`.
- *UNCERTAIN `controller-restart`:* the recovery's classification is
  `UNCERTAIN controller-restart` (row 2), Path B established.
- *Admission blocked:* `admission()["state"] == "blocked"` with
  `blockingBuild == bid`.

Why the daemon log is evidence of "never accepted":
- Nix 2.35.6 (the VM's `nix.package`) logs `accepted connection from pid
  %1%, …` for every connection its accept loop hands over, before
  forking the worker (`src/nix/unix/daemon.cc:348`). The PID is the
  connecting process's, from `SO_PEERCRED`.
- The VM runs `nix-daemon --daemon` without `--force-trusted` (with it,
  the PID would be `<unknown>`), and with `allowed-users = ["*"]`, so no
  authorization refusal happens before the line.
- journald has no rate-limit override; the run's console (journal
  forwarded) shows 395 such lines and no "Suppressed" message.
- Positive control in the same run: the "client killed from outside"
  subtest waited for and found `accepted connection from pid 8303,` (its
  gated client, after release).
- By construction, after a controller death before release, the gate
  helper reads EOF on fd 3 and returns `gateAborted` without exec
  (`nixexec.gateMain`). The helper itself makes no daemon connection.

Limits:
- The harness is `tools/execprobe` running as `strata-controller.service`
  (the approved candidate for this row), not the full controller. Its
  recovery is the executor's, not the controller's startup recovery.
  The criterion names no harness. Supporting full-controller evidence:
  `nixos-host-build` S8-R3 (a) (same fault point, independent audit
  observer: the gated PID is the gate helper, dies with the unit, no
  `realise` contact; UNCERTAIN `controller-restart`; admission blocked).
- `daemon_saw` is evaluated once, after the kill and before recovery.
  The gated PID isn't printed in the log, so the absence was checked by
  the test, not re-derived from the console.
- Process kill in one boot; not power loss or hardware.

#### S8-G3 finding: durable-GATE failure semantics (resolved; S8-G3 passed 2026-12-18)

**Resolution (2026-12-18).** The owner explicitly approved three decisions:

1. **Verified pre-commit cleanup:** a failed append proven NOT_COMMITTED
   by the slice 5a cleanup satisfies G3's safety intent.
2. **Durability boundary:** the record fsync establishes durability. The
   held client may proceed only when the append returns COMMITTED,
   including a successful `head.json` update or repair. INDETERMINATE
   aborts the client, even if the durable record may later be adopted.
3. **Unverifiable cleanup:** the result is INDETERMINATE. The journal
   object stays refused until restart and recovery; no further writes or
   build execution through it.

The criterion (§1.3 table) now states the four resulting cases, G3-A to
G3-D; its original wording is kept there as historical. The approval
settled the policy. The pass rests on an implementation audit (no
defect) and unit evidence for every case: implementation notes, "S8-G3",
"Owner decisions and G3 acceptance (2026-12-18)". **S8-G3 passed (U).**
The text below is the finding as recorded before the decisions
(historical).

*Historical:* **S8-G3 stays open.** Its criterion is unchanged (owner decision: it is not
narrowed to failures before the record is durable, and it is not credited
from `TestGateNotDurableAborts`'s failure mode). Implementation notes, "S8-G3:
durable-GATE failure semantics".

`Realize` treats every error from `Append("GATE")` as "GATE not durable": it
aborts the held client (`Abort` closes the release pipe; the gate process
exits without exec, so Nix is not started) and returns "journaling GATE (Nix
not started)". But `Append` can fail at three distinct points:

- **A — before a complete record is written** (journal corrupt, size drift,
  open/stat failure; or a short write, which leaves a torn tail that
  reopening quarantines). No `GATE`. This is the mode
  `TestGateNotDurableAborts` exercises (size drift); the test asserts the
  error, the abort and no release, **not** the absence of `GATE`.
  *Current behaviour (R-S slices 3 and 5a; annotation 2026-12-18):* a
  corrupt or already-refused journal, size drift, a failed `stat` and a
  journal path that is a symbolic link are REFUSED (the journal object
  refuses every later append); a short write is followed by the slice 5a
  verified cleanup (NOT_COMMITTED when proven, otherwise INDETERMINATE
  and refused). None of these leaves a `GATE` in process. The test's
  scope is unchanged.
- **B — after the journal fsync, when `head.json` can't be replaced.**
  `Append` returns the record *and* an error; the `GATE` is **durable** (the
  journal accepts a head lagging by one record, §12.3). Demonstrated
  (overlay experiment): the client aborted, Nix not started, yet the
  reopened journal has a valid `GATE`, and recovery classifies the build
  UNCERTAIN `controller-restart` (Path B), blocking admission until
  resolution. **This contradicts "no `GATE`".**
  *Current behaviour (R-S slice 4; annotation 2026-12-18):* a failed
  `head.json` update is followed by one synchronous repair. If the repair
  succeeds, the append is COMMITTED and the client is released normally
  (no failure). Only if both fail does `Append` return the record with an
  INDETERMINATE error (`Durable`): the client is aborted (Nix not
  started), the journal object is refused, and after a restart the
  durable `GATE` is adopted and settled by Path B (UNCERTAIN
  `controller-restart`). The window is narrower; the contradiction with
  "no `GATE`" remains for that case.
- **C — the journal fsync reports an error.** Durability is
  **indeterminate**. In process, the record is not in the in-memory
  journal, but the complete line is in the file (page cache); the next
  append is refused (size drift). A restart without reboot reads the line:
  UNCERTAIN (simulated by an overlay experiment). After a reboot the line
  may be absent (FAILED `interrupted-before-build`), present (UNCERTAIN) or
  torn (quarantined).
  *Update (R-S slice 5a, 2026-12-17; implementation notes, "R-S slice
  5a"):* in process, a write or fsync error is now followed by a verified
  cleanup. When it proves the attempted bytes and removes them (forensic
  copy, truncation, fsync, verification), the append is not committed,
  the journal stays usable, the client is aborted and the workflow
  records FAILED with no `GATE` (owner decision D2); when it can't, the
  outcome stays indeterminate as described above. This is unit evidence
  only (crash cases are slice 5b); **G3 stays open**, its criterion and
  the count unchanged.
  *Update (R-S slice 5b, 2026-12-18; implementation notes, "R-S slice
  5b"):* crash evidence for that cleanup, on `DRYRUN` and `ROOT_CREATED`
  (not on `GATE`): same-boot process kills at each of the 12 cleanup
  crash points (fault-injection builds only), and two hard VM stops. In
  every tested state the existing recovery rules applied (a complete
  surviving record adopted, a partial one quarantined as a torn tail,
  nothing after a completed truncation). This is not physical power-loss
  evidence, and after a reboot the outcome for unsynced bytes is not
  controlled. It is implementation evidence only, not G3 acceptance:
  **G3 stays open**, its criterion and the count unchanged.

  *What remains for G3 (2026-12-18, documentation only; no owner decision
  made here; historical, resolved by the decisions above):* modes A and C now leave no `GATE` whenever the failure is
  proven to be before the record's durability point and the slice 5a
  cleanup succeeds. "No `GATE`" can't be guaranteed (1) after a
  `head.json` update and its synchronous repair both fail (mode B: the
  `GATE` is durable), and (2) when the cleanup itself can't be proven
  (mode C: durability unknown). Whether G3's criterion should treat these
  cases differently is the owner's decision; the criterion is unchanged
  (implementation notes, "S8-G3", "Status after R-S slices 3–5b").

In all three cases Nix was not started (in process, certain: no release
byte was written). The durable journal can't show that. A, B and C are all
on the safe side (never SUCCEEDED; an uncertain state blocks admission).
The open question is truthfulness and the "no `GATE`" clause. The
production design is outstanding: the alternatives, the proposed
invariant and the owner decisions needed are in the implementation notes.

#### S8-R1, S8-R2, S8-G1 evidence (pre-GATE increment)

`nixos-host-build` (default variant: the full controller, test package
with `faultinject`, real Nix daemon). Each case: the controller is stopped
(SIGSTOP) at a named, existing fault point, the durable boundary is
checked, then the **whole unit is SIGKILLed** (`systemctl kill
--signal=KILL`: the controller and every process of its cgroup, the held
client included) and the controller started again; its ordinary startup
recovery settles the build; a further restart changes nothing. These are
process kills in one boot (§1.2), not reboots or power loss. No product
code or fault point was added or changed.

**Daemon-contact observer (test-only, this VM).** Linux audit
(`security.audit`, `auditd`, default variant only) with a rule added at
run time for the controller's user: every `execve` (with argv) and every
`connect()`. A daemon contact is a `connect()` to
`/nix/var/nix/daemon-socket/socket`; it is the **controller unit's** when
the connecting process is the unit's main process or its child (ppid =
MainPID: the controller's `exec.Command` children, which stay in its
cgroup; the start-gate process is one and, after its exec, is the Nix
client); its command is that process's last `execve`. This separates (1)
the gate process existing (its exec of the controller binary), (2) a Nix
client launched (an exec of Nix in that or another child), (3) a daemon
connection (`connect()` accepted) and (4) a build (`nix-store --realise`
without `--dry-run`; outputs and build logs). The evaluation service has
the same user but its own unit (parent PID 1): never counted as the
controller's. Cross-checks: the daemon's own journal ("accepted connection
from pid P, user strata-controller") must be a subset of the audited
connections; the kernel's lost-record counter stays 0; the records are
parsed in the VM and the transfer is checked complete (trailer count).
Audit times have millisecond resolution; a connection in the
`FINAL_CHECK` millisecond counts as after it.

| Case | Fault point (stop) | Durable records at the stop (from `ADMITTED`) | Root state at the stop | Controller daemon contacts after `FINAL_CHECK` | After recovery |
|---|---|---|---|---|---|
| R1 (a) | `root-after-intent` (PLANNING, first input-root intent) | `ADMITTED STATE STATE PLAN ROOT_INTENT{input}` | intent, link absent | — (no `FINAL_CHECK`); planning's queries only, no dry-run, no realise | `ROOT_FAILED STATE{→FAILED} TERMINAL{FAILED, interrupted-before-build} RECOVERY`; the intent settled from the filesystem (not created); no unresolved root |
| R1 (b) | `journal-after-fsync:DRYRUN` (PLANNING, after the dry-run) | `… PLAN ROOT_INTENT ROOT_CREATED DRYRUN` | input roots created (links present) | — (no `FINAL_CHECK`); planning's queries, root registration and the dry-run, no realise | `STATE TERMINAL ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY`; the created input roots released after `TERMINAL`, links gone |
| R2 window 1 | `journal-after-fsync:FINAL_CHECK` | `… DRYRUN FINAL_CHECK` (still PLANNING) | input roots created | **none** | as R1 (b) |
| R2 window 2 | `buildctl-after-final-check` | `… FINAL_CHECK STATE{→BUILDING}` | input roots created | **none** | as R1 (b) |
| R2 window 3 | `exec-after-root-intent` | `… STATE ROOT_INTENT{build}` | build-root intent, no link | **3, read-only**: `nix-store --check-validity F`, `nix-store --query --roots F` (F the frontier path), `nix store info --json --store daemon` (the attestation's N24 trust check) — `Realize`'s preconditions | as R1 (b); the build-root intent reported `unresolved` (RS5), no link |
| R2 window 4 / G1 | `gate-after-start` | `… STATE ROOT_INTENT{build}` | as window 3 | **3, the same read-only preconditions**; the start-gate process (alive, sleeping, `strata-controller build-gate --client …/nix-store …`, child of the controller) has exactly one exec (its own start), no `connect()`, and the daemon logged no connection from it | as window 3 |

In every case: no `GATE`, `GATE_RELEASED`, `CLIENT_EXIT`, `MONITOR`,
`EVIDENCE`, `PATH_B` or `NOOP`; one `TERMINAL`, written by recovery
(step `recovery`) right after its `STATE{→FAILED}`; `rootRelease`
`complete`; no link of the build left (input directory empty, no build
link); no output of B valid and no build log of B; no `nix-store
--realise` (build) by the controller's user after the stop; admission open
(a FAILED build never blocks, §9.4); a second restart leaves the journal
byte-identical. Positive control (same run, "killed after the outcome …"):
for a real build the observer sees the gate process exec `nix-store
--realise` and connect after `FINAL_CHECK`, attributed to the controller,
and the daemon logged the same PID. Negative control (a test-only mutant,
not committed: the held client released before `GATE` when the window-4
fault point is configured): window 4 fails at the daemon-contact assertion
(a controller `realise` contact after `FINAL_CHECK`).

**Result.** R1: **passed** (both PLANNING points; R1-a outcome and R1-b
release as approved). R2: the four windows, no `GATE`, the outcome and RS5,
B's outputs invalid and no build log — shown; the last Nix-non-execution
item, "no accepted nix-daemon connection from a process of the controller
unit's cgroup after `FINAL_CHECK`", holds in windows 1–2 and **does not
hold** in windows 3–4 (three read-only precondition connections, by
design: `Realize` re-verifies the frontier roots and the attested daemon
right before the gate). G1 inherits that assertion. R2 and G1 are
therefore **executed, not passed**, pending the owner's decision (Q5; resolved below). No
build client and no build ever reached the daemon before `GATE` in any
case.

#### Q5 resolution: S8-R2 and S8-G1 (Q5 increment)

The criterion is the Q5 criterion of §1.2 (S8-R2), which supersedes the
original wording. The owner proposed it; this increment applied three
corrections (implementation notes, "Q5"):
- the release follows the durable `GATE`, and `GATE_RELEASED` is
  journaled after the release, not before it;
- the read-only checks are listed exactly, since `nix-store --query` with
  `--force-realise` realises in the pinned Nix 2.35.6;
- every other command and connection is a violation (an allowlist), not
  only commands recognised as build-capable.

**Evidence** (`nixos-host-build`, default variant, full controller; the
same four windows and stops as above):
- **Uid-wide check at each window's stop.** Every successful `execve`
  and every daemon `connect()` by the controller's user since
  `FINAL_CHECK` is classified against the allowlist by its exact argv,
  its kernel-resolved executable (audit `exe`) and its parent. Each
  connection must come from a direct child of the controller and be one
  of the permitted checks.
- **Cgroup and daemon log at the stop.** The controller unit's cgroup
  holds exactly the controller, plus the held helper in window 4. The
  daemon's log of accepted controller-user connections must contain only
  audited ones.

Results:

| Window | Execs after `FINAL_CHECK` | Daemon connections after `FINAL_CHECK` | Cgroup at the stop |
|---|---|---|---|
| 1 (`FINAL_CHECK` durable) | none | none | controller |
| 2 (`STATE{→BUILDING}`) | none | none | controller |
| 3 (`ROOT_INTENT{build}`) | `systemctl show` ×2, `--check-validity F`, `--query --roots F`, `nix --version`, `nix store info` | `--check-validity F`, `--query --roots F`, `store info` (all accepted; parent the controller; executable the verified `nix`) | controller |
| 4 / G1 (client held) | as window 3, plus the gate helper (exact argv) | as window 3; none from the helper (the daemon's log agrees) | controller, helper |

**Positive control** ("killed after the outcome …", a real build). The
approved client is attributed independently by three sources:
- `GATE`'s PID;
- the audit's two execs of that PID:
  - first the controller binary, a child of the controller, at or
    before `GATE`;
  - then `nix-store` with exactly this plan's §5.5 arguments and the
    verified executable, **at or after `GATE`**, before its
    connection;
- the daemon's log.

`GATE` precedes `GATE_RELEASED`. No other realisation by the
controller's user happened from `FINAL_CHECK` to `TERMINAL`.

Observed:
- run 4: the exec 7 ms after `GATE`, the connection 36 ms after the exec;
- regression run: the exec 5 ms after `GATE`, the connection 30 ms after
  the exec.

**Negative controls** (VM, mutants not committed, each applied alone and
restored with its checksum verified):
- **NC1:** the approved client released before `GATE` (window 4). Caught
  by window 4's no-realise assertion: the gate process exec'd `nix-store
  --realise …hb-top-pregate.drv!out` and the daemon accepted its
  connection, before any `GATE`.
- **NC2:** an unauthorised `nix-store -r` (short flag) by a grandchild of
  the controller (`sh -c '( … )'`) after `FINAL_CHECK`, before `GATE`.
  - On the **original** test it passed (exit 0): the earlier allowlist
    counted only direct children, and its build detector didn't know
    `-r`.
  - On the Q5 test it failed at the Q5 check: `sh` not permitted,
    `nix-store -r` build-capable, and the grandchild's accepted
    connection not permitted.

**Result.** R2: **passed** (VM process kills in one boot; not power loss
or hardware). G1: **passed** (window 4; inherits R2's Q5 criterion).

#### S8-R3, S8-R4 evidence (R3/R4 increment)

Approved pass conditions, verbatim (§1.2): **R3** "`PATH_B`, `EVIDENCE`,
`TERMINAL{UNCERTAIN, controller-restart}`; no second `GATE`; roots kept;
admission blocked" for "`GATE` without `EVIDENCE` → Path B; UNCERTAIN
`controller-restart`; never re-run"; **R4** "as R3; the stray file
byte-identical; recovery's evidence under a different number". §1.2's
common terms apply: a controller process restart in the same boot,
observed in the journal, the build's files, `strata host show --json`,
`buildAdmission`, the store and the daemon.

The earlier candidates (`host-exec` "gate: killed after the durable GATE",
MON4, "killed between the evidence file and EVIDENCE") run the test driver
`execprobe`'s `recover` (hostexec only), not the controller's startup
recovery, and observe no `show` fields; `host-build` "controller killed
during realization" checks state, outcome and admission only. They remain
supporting evidence, not the recorded check.

`nixos-host-build` (default variant: the full controller, `faultinject`
test package, real Nix daemon), after the pre-GATE subtests. Each case:
the build is stopped at the boundary — at an existing fault point with
`STRATA_FAULTPOINT_ACTION=pause` (exact: nothing after the point runs),
or, mid-build, by SIGSTOP of the main process after `GATE_RELEASED` while
the builder runs — the durable state and the live processes are
recorded, then the **whole unit is SIGKILLed** (`systemctl kill
--signal=KILL`; the gate helper or Nix client with it) and started
normally (no fault point): its startup recovery (`buildctl.Recover` →
`hostexec.Recover` → `hostroots.Recover`, before the API is served)
settles the build. Same boot; new main PID and unit invocation. The same
Linux audit observer as the pre-GATE subtests (rule re-added for this
section) shows no build client after the kill. No product code or fault
point was added or changed.

| Case | Boundary (stop) | Durable records at the stop (after `FINAL_CHECK`) | Alive at the kill | Roots at the kill | Records added by recovery |
|---|---|---|---|---|---|
| R3 (a) | `gate-after-record` (pause) | `STATE ROOT_INTENT{build} GATE` | gate helper (the controller binary, held; never Nix) | input created; build intent, no link | `PATH_B EVIDENCE{1} TERMINAL STATE RECOVERY` |
| R3 (b) | mid-build: `GATE_RELEASED` durable, then SIGSTOP of the main process | `STATE ROOT_INTENT GATE GATE_RELEASED` | Nix client (`nix-store --realise …hb-top-r3b.drv!out`, accepted by the daemon) and top's builder | as (a) | as (a) |
| R3 (c) | `exec-after-build-root` (pause): last point before the evidence file | `… GATE_RELEASED CLIENT_EXIT MONITOR ROOT_CREATED{build}` | — (client exited) | input and build root created | as (a) |
| R4 | `exec-after-evidence-file` (pause) | as (c); `evidence/1.json` written (the live snapshot: Path A, exit 0), no `EVIDENCE` | — | as (c) | `PATH_B EVIDENCE{2} TERMINAL STATE RECOVERY` |

Asserted in every case (run 5):

- records up to the stop unchanged; recovery's records follow them with
  consecutive sequence numbers, this boot's ID, times after the kill;
  `PATH_B` first, then `EVIDENCE`, `TERMINAL`, `STATE{BUILDING→UNCERTAIN}`,
  and only a trailing `RECOVERY{record-regenerated}`;
- `PATH_B`: `recordedInvocation` = `GATE`'s; `invocation` =
  `unitInvocation` = the new unit invocation ≠ the recorded one; boot ID
  unchanged (same boot); B1, B2 (observed in all four: B1–B4, B5 `clean`,
  established — not a pass condition);
- `EVIDENCE`: its file's sha256 equals the record's; the snapshot has
  `controllerRestartedBeforeEvidenceComplete: true`, T1 path B, and
  `GATE`'s client identity;
- `TERMINAL{UNCERTAIN, controller-restart, evidence: n}`; `show`:
  UNCERTAIN `controller-restart`, not resolved, the "nothing was retried
  or removed" note;
- never re-run: one `GATE`, `GATE_RELEASED` as at the stop, one
  `EVIDENCE`, one `TERMINAL`; no `nix-store --realise` exec and no daemon
  connection of one by the controller's user after the kill (audit; no
  record lost);
- roots kept: no `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`, `ROOT_FAILED`,
  `ROOT_MISSING` or `ROOT_MISMATCH` added; every input root's link to its
  path, reported `created`, its path not deletable (`nix-store --delete`
  refused); the build root's link exactly as at the kill (absent in (a),
  (b): intent reported `unresolved`; present in (c), R4: `created`, output
  not deletable); `rootRelease` `withheld`, `settled` true (§12.5: withheld
  is not pending);
- admission `blocked` by this build; `strata host build --wait` refused
  `refused-orphan-build` naming it, no build directory created;
- idempotent: a second restart leaves the journal and every evidence file
  byte-identical and `show` (state, outcome, `rootRelease`, root reports)
  and admission unchanged.

R3 (a) additionally: B unexecuted (no output of B valid, no build log of
B). R4 additionally: `evidence/1.json` byte-identical (sha256) and with the
same size, mtime and inode after recovery; recovery's snapshot is
`evidence/2.json` (`EVIDENCE{n: 2}`, the only `EVIDENCE`); the stray
file's live result (Path A) is never used. Each scenario ends with an
explicit resolution (cleanup, not part of R3/R4), so the next build is
admitted.

Negative control (VM, a test-only mutant, not kept: recovery removes the
stray evidence file before committing): R3 (a)–(c) pass, R4 fails at the
evidence-number assertion (`EVIDENCE{n: 1}`, expected 2).

**Result.** R3: **passed** (VM process kill in one boot, three boundaries
covering `GATE` without `EVIDENCE`: client held, Nix building, client
exited and build root created; not power loss). R4: **passed** (same
conditions). No wording ambiguity was found that needed an owner decision.

#### S8-R5 evidence (R5 increment)

Approved, verbatim (§1.2): "committed `EVIDENCE` without `TERMINAL` →
`Classify` of that evidence, equal to the live result"; merge-required V:
"kill at `exec-after-evidence`, restart, compare". Authority (addendum
§2): "restart after EVIDENCE, before TERMINAL → TERMINAL =
Classify(committed evidence) (= live result)". Root release and admission
are not R5 conditions (the release after the outcome is S8-R6).

**Reading of "the live result" (not an owner question).** The killed
build has no live `TERMINAL`; per §2 the live result is the live path's
`Classify` of the same evidence, which is how U `TestRecover` checks it
(a completed build's journal truncated after `EVIDENCE`, recovered,
`DeepEqual` with the live classification). The VM shows it three ways:
recovery classifies the committed snapshot itself (its number, no Path B,
no new evidence); its `TERMINAL` equals the record view's own `Classify`
of the committed file (`show`'s `classification`, §13.2); and it equals the
live `TERMINAL` (and classifier row) of an uninterrupted twin build of the
same kind in the same run.

`nixos-host-build` (default variant, full controller), after "retention
and recover-root" (two more SUCCEEDED builds earlier would change which
builds `buildctl.Retain` = 3 keeps there). Per case: the twin builds
uninterrupted; then a build of the same kind is paused at
`exec-after-evidence` (existing fault point, `pause`: `EVIDENCE` durable,
nothing after it run), the whole unit SIGKILLed, started normally in the
same boot; a further restart.

| Case | Twin's live `TERMINAL` (row) | Durable at the stop (after `FINAL_CHECK`) | Committed evidence | Records added by recovery | Recovered `TERMINAL` (row) |
|---|---|---|---|---|---|
| R5 (a) | SUCCEEDED `built` (5) | `STATE ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR ROOT_CREATED EVIDENCE{1}` | Path A, exit 0, monitor complete, output valid, no restart flag | `TERMINAL{evidence: 1} STATE ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY` | SUCCEEDED `built` (5) |
| R5 (b) | FAILED `build-failed` (10) | `… CLIENT_EXIT MONITOR ROOT_FAILED EVIDENCE{1}` | Path A, exit 1, monitor complete, output invalid, no restart flag | as (a) | FAILED `build-failed` (10) |

Asserted in both: `EVIDENCE` commits its file (sha256) and is the last
record at the stop, without `TERMINAL`, `PATH_B` or `RECOVERY`; same boot,
new unit invocation; records up to the stop unchanged and recovery's
records consecutive, this boot, after the kill; the first two added are
`TERMINAL`, `STATE{BUILDING→state}`; no `PATH_B`, `EVIDENCE`, `GATE`,
`GATE_RELEASED`, `CLIENT_EXIT` or `MONITOR` added; every evidence file
byte-identical; `TERMINAL.evidence` = the committed number,
`classifierVersion` = the twin's; `TERMINAL{state, outcome}` = `show`'s
`classification` of the committed file = `show`'s state and outcome = the
twin's live `TERMINAL`; row = the twin's row; a second restart leaves the
journal byte-identical and `show` unchanged. Recorded, not R5 conditions:
`rootRelease` `complete`, `settled`, the release after `TERMINAL`,
admission open. Two outcomes, so a recovery that ignores the evidence
can't pass both (run 1 showed it: a test error built the FAILED case's
killed build from the succeeding template, and the comparison with the
FAILED twin failed).

Negative control (VM, test-only mutant, not kept: recovery ignores the
committed evidence and takes Path B): every earlier subtest passes; R5 (a)
fails at its first recovery assertion (`PATH_B EVIDENCE TERMINAL …`
added; UNCERTAIN `controller-restart`).

**Result.** R5: **passed** (VM process kill in one boot; not power
loss). C-E2 ("`TERMINAL` = `Classify` of the same committed evidence = the
live result", V "S8-R5's test") now has this V evidence; its status is not
changed in this increment (§6).

#### S8-R6 evidence (R6 increment)

Approved, verbatim (§1.2): "`TERMINAL` present → unchanged; root release
a separate stage. §2, §11.4, §12.5"; candidate V `host-build` "killed
after the outcome, before the root release". Authority: addendum §2
"restart after TERMINAL → unchanged"; §11.4 *Ordering* (`TERMINAL`, then
`ROOTS_RELEASE_INTENT {links}`, the release — inputs of SUCCEEDED; inputs
and build root of FAILED — then `ROOTS_RELEASED`; SUCCEEDED build roots
only by retention; unresolved UNCERTAIN keeps every root) and *N45* (a
durable `ROOTS_RELEASED` never precedes the removal of every released
link); §11.5 "interrupted releases … are completed"; §12.5 ("A `TERMINAL`
record is final"; `rootRelease` `withheld`/`pending`/`incomplete`/`complete`;
`settled`). "Restart" is §1.2's: a controller process kill and start in
the same boot.

**Reading (not an owner question).** The wording gives no further
boundary list; recovery distinguishes a release without an intent (after
`TERMINAL`, before or after `STATE`) from an interrupted intent (links
present, or already removed), so each is tested separately, for the three
release shapes (SUCCEEDED: inputs; FAILED: inputs and build root, here
`ROOT_FAILED` so inputs only; UNCERTAIN: withheld). "Unchanged" is read as
§12.5: the journal up to the stop, its one `TERMINAL` and the evidence are
not rewritten, re-derived or extended by realization records; the release
completing after it is the separate stage. `pending` (terminal, release
not done, not settled) exists only while the controller runs, before its
release; after a kill startup recovery completes the release before the
API is served, so `pending` is shown by U `TestReleaseCrashAfterTerminal`
and `TestReleaseCrashDuringRelease` (before the restart), not by the VM.
Each test build has one input root (its top-level `.drv`), so "after the
first unlink" coincides with "before `ROOTS_RELEASED`" in the VM; the
partial case (some links removed) is U `TestReleaseCrashDuringRelease`.

`nixos-host-build` (default variant, full controller), after S8-R5, same
segment. Per case: the build is paused (exact) at the boundary, the whole
unit SIGKILLed, started normally (same boot), then started once more.

| Case | Stop (fault point, `pause`) | Last durable record | Roots at the stop (link present, listed by `nix-store --query --roots`) | Records added by recovery | Result |
|---|---|---|---|---|---|
| R6 (a) SUCCEEDED | `exec-after-terminal` | `TERMINAL` (no `STATE`) | input yes/yes; build yes/yes | `ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY` | `built`; input released; build root kept |
| R6 (b) SUCCEEDED | `journal-before-write:ROOTS_RELEASE_INTENT` | `STATE{BUILDING→SUCCEEDED}` | as (a) | as (a) | as (a) |
| R6 (c) SUCCEEDED | `release-after-intent` | `ROOTS_RELEASE_INTENT` | as (a) | `ROOTS_RELEASED RECOVERY` (the same intent completed) | as (a) |
| R6 (d) SUCCEEDED | `release-before-released` | `ROOTS_RELEASE_INTENT` | input no/no (unlinked, not journaled); build yes/yes; input directory present | `ROOTS_RELEASED RECOVERY` | as (a) |
| R6 (e) FAILED | `exec-after-terminal` | `TERMINAL` | input yes/yes; build `ROOT_FAILED`, no link | `ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY` | `build-failed`; input released |
| R6 (f) UNCERTAIN | `exec-after-terminal` in startup recovery's own `terminal()` (a build killed after `GATE`, client held; the next start's Path B paused after its `TERMINAL`, before the API) | `TERMINAL{UNCERTAIN, controller-restart}` | input yes/yes; build intent unresolved, no link | `RECOVERY` only | `withheld`; every root kept; admission blocked; then resolved (cleanup) |

The trailing `RECOVERY` is `{record-regenerated, "record.json differed
from the journal's replay"}` (payload asserted); it is optional in the
assertion, nothing else is.

Asserted in every case: one `TERMINAL` at the stop and after; the records
up to the stop unchanged; recovery's records consecutive, this boot, after
the kill, exactly as listed; none of `TERMINAL`, `STATE`, `EVIDENCE`,
`PATH_B`, `GATE`, `GATE_RELEASED`, `CLIENT_EXIT`, `MONITOR`, `RESOLUTION`,
`ROOT_INTENT`, `ROOT_CREATED`, `ROOT_FAILED`, `ROOT_MISSING`,
`ROOT_MISMATCH`, `ROOT_TARGET_INVALID`, `ROOT_REREGISTERED` added; the
evidence files byte-identical; `show`'s state and outcome = `TERMINAL`'s =
its `classification` of the committed file. SUCCEEDED and FAILED: exactly
one `ROOTS_RELEASE_INTENT` and one `ROOTS_RELEASED`, after `TERMINAL`,
both naming exactly the build's created input links (and a FAILED build's
created build root: none here); every released link absent, not listed by
Nix's root scan, reported `released`; the per-build input directory
removed; `rootRelease` `complete`, `settled` true, no release diagnostic,
in `show --json`, in `record.json` on disk and in `show`'s "Root release:
complete"; SUCCEEDED: the build root not in the release, `created`, its
link to the output, listed by the root scan, `nix-store --delete` of the
output refused; FAILED: the build root `failed`, no link; admission open.
UNCERTAIN: no release record; `withheld`, `settled` (§12.5); every input
link present, listed, its path not deletable; admission blocked by the
build. A second restart: the journal byte-identical; `show`'s state,
outcome, classification, `rootRelease`, `settled` and root reports
unchanged; every link's presence unchanged.

At every stop the test also checks §11.4 N45: no durable
`ROOTS_RELEASED` names a link that still exists. Negative control (VM,
test-only mutant, not kept: `ROOTS_RELEASED` journaled right after the
intent, before the fault point and the unlinks): every earlier subtest
passes (incl. R5 and R6 (a), (b)); R6 (c) fails at that check
("`ROOTS_RELEASED` durable while [the input link] still exist"). A first
control placed the early record after the fault point and so did not
exercise (c) (only (d)'s stop assertion failed); recorded in the
implementation notes, not counted.

**Result.** R6: **passed** (VM process kill in one boot; not power loss).
Related, not credited here: the existing "killed after the outcome,
before the root release" subtest (a self-kill at `exec-after-terminal`)
still passes; R3's second restarts (`TERMINAL{UNCERTAIN}` with `STATE`
present, unchanged).

#### S8-R7 evidence (R7 increment)

Approved, verbatim (§1.2): "**S8-R7 — committed `NOOP` without
`TERMINAL` → completed from its committed evidence; distinct from
ordinary builds.** §11.8. Candidate: V `host-build` "no-op committed,
crash before TERMINAL"." Evidence required: V. Authority: addendum §11.8
*No-op sequence* — `FINAL_CHECK {identity, noop: true}` (no `BUILDING`),
the output root registered (`ROOT_INTENT {kind: output}`, `ROOT_CREATED`
after V), `noop/1.json` written durably, then `NOOP {n, sha256, planId,
outPath}`, "**the commit point**", then `STATE` and `TERMINAL {SUCCEEDED,
already-present, noop: true}`, then the input roots' release; "No `GATE`,
build stream, `monitor.log`, build-root intent or evidence snapshot is
created; `Realize` is never called"; "Startup recovery completes a
committed `NOOP` whose evidence verifies (like a committed `EVIDENCE`,
§2); an uncommitted or damaged one ends FAILED `interrupted-before-build`
(nothing was built). It never runs the no-op path again."; *Release*: "a
SUCCEEDED no-op's output root is a build root for retention (§11.4)"; §12
table: `NOOP` = "no-op commit point". "Crash" is read as §1.2's restart: a
controller process kill and start in the same boot.

**Reading (not an owner question).** "Committed `NOOP` without
`TERMINAL`" has two durable shapes in the live sequence: `NOOP` last
(before `STATE`) and `NOOP` + `STATE{→SUCCEEDED}` (before `TERMINAL`);
both are tested. "Completed from its committed evidence" is read as:
recovery's outcome is SUCCEEDED `already-present` `noop: true` (equal to a
live no-op's), only after `noop/1.json` verifies against its `NOOP`
record, this build's final-checked plan and registered output, and the
output root's `ROOT_CREATED`. "Distinct from ordinary builds" is read as:
no `Classify`, no Path B, no `GATE`/`EVIDENCE`/build-root intent, no
build client, dry-run or root registration, never the no-op path again
(no second evidence file, no new `FINAL_CHECK`/`ROOT_*`). The other side
of the commit point — uncommitted (`noop/1.json` durable, no `NOOP`) and
damaged — is §11.8's and tested as R7's boundary, (c) and (d), so a
test can't pass by treating every no-op as committed.

`nixos-host-build` (default variant, full controller), after S8-R6, same
segment. A target is built once (`built`), so each later build of it is a
no-op. Per case: the build is paused (exact) at the boundary, the whole
unit SIGKILLed, started normally (same boot), then started once more. The
Linux audit rule of S8-R2 (execve and connect by the controller's user) is
active for the whole section; no audit record lost.

| Case | Stop (fault point, `pause`) | Last durable records | Roots at the stop (link present, listed by `nix-store --query --roots`) | Records added by recovery | Result |
|---|---|---|---|---|---|
| R7 (a) committed | `buildctl-after-noop` | `FINAL_CHECK{noop} ROOT_INTENT{output} ROOT_CREATED NOOP` | 2 inputs yes/yes; output yes/yes | `STATE{PLANNING→SUCCEEDED} TERMINAL{SUCCEEDED, already-present, noop} ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY` | SUCCEEDED `already-present`; inputs released; output root kept; = a live no-op |
| R7 (b) committed, `STATE` durable | `journal-before-write:TERMINAL` | … `NOOP STATE{PLANNING→SUCCEEDED}` | as (a) | `STATE{SUCCEEDED→SUCCEEDED}` (finding F1; **superseded** by R-S N-1: recovery now adds no `STATE` here, see F1 below) `TERMINAL{…} ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY` | as (a) |
| R7 (c) §11.8 uncommitted | `journal-before-write:NOOP` | … `ROOT_CREATED` (`noop/1.json` on disk, no `NOOP`) | as (a) | `STATE{PLANNING→FAILED} TERMINAL{FAILED, interrupted-before-build} ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY` | FAILED; inputs and the output root released; the file never read |
| R7 (d) §11.8 damaged | `buildctl-after-noop`, then `noop/1.json` overwritten with `{}` while stopped | as (a) | as (a) | as (c) | FAILED, never SUCCEEDED; roots as (c) |

The trailing `RECOVERY` is `{record-regenerated, "record.json differed
from the journal's replay"}` (payload asserted); optional in the
assertion, nothing else is.

Asserted at every stop: exactly one `FINAL_CHECK`, `noop: true`; the
output root's intent and `ROOT_CREATED` (link `gcroots/builds/<id>` → the
output); no `TERMINAL`, no `STATE` to `BUILDING`, no `GATE`,
`GATE_RELEASED`, `CLIENT_EXIT`, `MONITOR`, `EVIDENCE`, `PATH_B`, release
record or build-root intent; no `evidence/` or `monitor.log`; the output
valid; every link present and listed by the root scan; `noop/1.json`
present (the only file), and where `NOOP` is durable its `n` = 1, `planId`
= the final check's identity, `outPath` = the output, `sha256` = the
file's.

Asserted after recovery: the records up to the stop unchanged; recovery's
records consecutive, this boot, after the kill, exactly as listed; none of
`GATE`, `GATE_RELEASED`, `CLIENT_EXIT`, `MONITOR`, `EVIDENCE`, `PATH_B`,
`NOOP`, `FINAL_CHECK`, `DRYRUN`, `PLAN`, `RESOLUTION`, `ROOT_INTENT`,
`ROOT_CREATED`, `ROOT_FAILED`, `ROOT_MISSING`, `ROOT_MISMATCH`,
`ROOT_TARGET_INVALID`, `ROOT_REREGISTERED` added; exactly one `TERMINAL`,
with the payload listed; one recovery `STATE` to its state; `TERMINAL` <
`ROOTS_RELEASE_INTENT` < `ROOTS_RELEASED`; `noop/` still only `1.json`,
byte-identical to the stop; no `evidence/`, no `monitor.log`; **no exec
by the controller's user since the kill of a build client
(`nix-store --realise`), dry-run, root registration
(`nix build --out-link`) or the start-gate helper** (audit); the output
still valid; `show --json`, `record.json` on disk and `show` agree:
state and outcome as `TERMINAL`, `realization` `not-started`, `noop`
true, `rootRelease` `complete`, `settled` true, "Root release: complete".
The release names exactly the build's created input links (SUCCEEDED) or
those and the output link (FAILED); every released link absent and not
listed by the root scan; the per-build input directory removed; admission
open. SUCCEEDED: `evidence` = `{noop, 1, NOOP's sha256}`, `classification`
null, the no-op note ("nothing was built …"); the output root `created`,
its link to the output, listed, `nix-store --delete` of the output
refused. FAILED: no `STATE` to SUCCEEDED anywhere; `classification` null,
no no-op note; the output root `released`, absent, not listed. A second
restart: the journal byte-identical; `show`'s state, outcome,
classification, evidence, `noop`, `realization`, `rootRelease`, `settled`
and root reports unchanged; every link's presence unchanged; still no
build exec. (a) also: a live no-op of the same target, built after the
recovery, has the same `TERMINAL` payload and the same state, outcome,
`noop`, `realization`, `classification`, note, `rootRelease` and
`settled`.

**Findings (no product change; R7's conditions hold).**
- **F1** (journal fidelity, minor). `completeNoop` appends `STATE{from:
  <replayed state>, to: SUCCEEDED}` before `TERMINAL`; after a kill
  between the live `STATE` and `TERMINAL` (R7 (b)), recovery's `STATE` is
  `{SUCCEEDED→SUCCEEDED}`, not a transition (§12 table: `STATE` = "every
  state transition"). Impact: the state history (`states`) lists
  SUCCEEDED twice; outcome, `TERMINAL`, roots, admission unaffected.
  Minimal correction (not made): append `STATE` only when the replayed
  state is not already SUCCEEDED. Owner decision whether to correct.
  **Superseded (R-S N-1, owner-approved, 2026-12-16):** the correction
  was made (`completeNoop` appends `STATE` only when the replayed state is
  not SUCCEEDED). The R7 (b) VM expectation that encoded F1 was corrected
  accordingly: recovery adds `TERMINAL ROOTS_RELEASE_INTENT
  ROOTS_RELEASED` (plus `RECOVERY` when `record.json` differed) and the
  journal holds exactly one `STATE` to SUCCEEDED (the durable one). This
  corrects a previously accepted test expectation; it is not a change to
  the approved N-1 invariant, and S8-R7's pass conditions are unchanged
  (implementation notes, "R-S slices 1–2").
- **F2** (projection). The record's `evidence` names the journal's commit
  record without verifying the file (the same for `EVIDENCE`, where only
  `classification` needs a verified file): in (d) a FAILED build shows
  `evidence {noop, 1, <NOOP's sha256>}`, which the damaged file no longer
  matches. Outcome and note correct; asserted as observed.

Negative controls: unit MR16–MR20 and VM controls (test-only mutants of
`buildctl`, not kept): implementation notes, S8-R7.

**Result.** R7: **passed** (VM process kill in one boot; not power loss).
Related, not credited here: the earlier "no-op committed, crash before
TERMINAL" subtest (self-kill at `buildctl-after-noop`; state and outcome
only) still passes.

#### S8-R8 evidence (R8 increment)

Approved, verbatim (§1.2): "**S8-R8 — daemon restart mid-build → never
SUCCEEDED** (`TERMINAL{UNCERTAIN, daemon-restarted}`). §2, D8. Candidate:
V `host-exec` "daemon restart mid-build"." Evidence required: V.
Authority: addendum §2 `Classify` row 4 ("daemon `InvocationID` changed
between client start and exit → UNCERTAIN `daemon-restarted`"; rows 1–3
precede it) and **SC9** (SUCCEEDED requires the daemon `InvocationID`
unchanged between before the client start and after its exit); §2
"UNCERTAIN is never retried, its roots and record are never removed
automatically … resolution never turns it into SUCCEEDED"; §8 [D] "A
daemon restart does **not** terminate a build: the old per-connection
process continued and the build succeeded (`KillMode=process`) … a daemon
restart during a build classifies UNCERTAIN (D8)"; §19 D8. Unlike R1–R7
the controller is not restarted: the nix-daemon is (`systemctl restart`,
same boot).

**Owner decisions (R8 review).** (1) For the controlled scenario the exact
`TERMINAL{UNCERTAIN, daemon-restarted}` (row 4) is required, with "never
SUCCEEDED" as the invariant; rows 1–3 keep their precedence — a run in
which the post-exit attestation is unavailable is classified by them and
does not prove row 4. (2) The primary evidence is the full controller
(`nixos-host-build`, real `strata host build`); `host-exec` is supporting
executor-level evidence only. (3) Every boundary fact is observed
independently (systemd, `/proc`, the daemon's journal, the store), not
from the driver's timing. Scope: same-boot daemon restart during a
successful build; not a daemon crash, power loss or a failed build.

`nixos-host-build` (default variant), "S8-R8", last in its segment (after
S8-R7): a new target with a 47 s builder (`flakeTemplateSlow`), built by
`strata host build`; once `GATE_RELEASED` is durable and the builder runs:

| Fact | Independent observation (run R8-final) |
|---|---|
| 1. the approved client started | the `GATE` process (pid and start ticks) is the plan's verified Nix client (`readlink /proc/<pid>/exe` = the plan's `clientBinary`), argv `nix-store --realise <top>.drv!out`; the daemon's journal accepted its connection; the plan binds the daemon invocation observed by `systemctl show` |
| 2. the derivation executing | top's builder (`sh -c "sleep 47; …"`) runs under a `nix-daemon` worker whose parent is the daemon's MainPID |
| 3. the daemon's identity changes | `systemctl restart nix-daemon.service`; `InvocationID` and `MainPID` before ≠ after |
| 4. the old worker continues | client, worker and builder: the same processes (start ticks) right after the restart; no `CLIENT_EXIT` yet |
| 5. the client exits after the restart | `CLIENT_EXIT {status: 0}` journaled after the restart returned; client and worker gone |
| 6. the output valid | `nix-store --check-validity` of the output; the evidence's `output.valid` true |

Asserted then: the evidence file (sha256 = `EVIDENCE`'s) has
`daemonInvocation` = `{beforeStart: <before>, afterExit: <after>}` (the two
systemd observations), Path A exit 0, monitor `complete`, no kill reason,
`controllerRestartedBeforeEvidenceComplete` false; exactly one `TERMINAL`
= `{UNCERTAIN, daemon-restarted, evidence: n}`; the record's
classification row 4; no `STATE` to SUCCEEDED; `GATE_RELEASED` <
`CLIENT_EXIT` < `MONITOR` < `EVIDENCE` < `TERMINAL`; one `GATE`, one
`EVIDENCE`, no `PATH_B` or `RESOLUTION`; no release record, `rootRelease`
`withheld`, `settled` true, not resolved; every input root and the build
root `created`, present, listed by `nix-store --query --roots`, their
paths not deletable (the build root → the valid output); `show --json`,
`record.json` and `show` agree (UNCERTAIN, `daemon-restarted`, withheld;
the UNCERTAIN note); admission blocked by the build. A controller restart:
the journal unchanged (at most a `RECOVERY record-regenerated`), the
record unchanged, a new build refused `refused-orphan-build`. Then
`strata host resolve` (after the old worker exited): `RESOLUTION`,
`ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`; still UNCERTAIN
`daemon-restarted`, resolved; the same one `TERMINAL`; never SUCCEEDED.

Observed (run 3, the final run; run 1 the same shape): daemon `InvocationID` `7da38b67…` / MainPID 2701 before, `15b6b6f4…` / 35573 after; the client pid 35446 (`/nix/store/…-nix-2.35.6/bin/nix`, `nix-store --realise …hb-top-r8.drv!out`); builder `sh` 35474 under worker `nix-daemon` 35452, child of 2701; records after `FINAL_CHECK`: `STATE ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT{status: 0} MONITOR ROOT_CREATED EVIDENCE TERMINAL{UNCERTAIN, daemon-restarted, evidence 1} STATE{BUILDING→UNCERTAIN}`; evidence `daemonInvocation` = `{7da38b67…, 15b6b6f4…}`, Path A exit 0, monitor `complete`, output valid; after the resolve: `RESOLUTION ROOTS_RELEASE_INTENT ROOTS_RELEASED`, UNCERTAIN `daemon-restarted`, resolved.

Supporting (`nixos-host-exec` "daemon restart mid-build", executor level,
hardened in this increment): the restart lands while `slow`'s builder runs
(observed, not a fixed sleep), `InvocationID` before ≠ after, the builder
still runs after it, `CLIENT_EXIT` after the restart; classification
`{UNCERTAIN, daemon-restarted, row 4}`, evidence `daemonInvocation` = the
two observations, Path A exit 0, output valid; admission blocked.

Negative controls: implementation notes, S8-R8 (unit MR21–MR23; VM
controls MR23, MR21; MR22 reported for what it shows).

**Result.** R8: **passed** (VM, same-boot daemon restart; not a daemon
crash, power loss or hardware).

#### S8-R9 evidence (R9 increment)

Approved, verbatim (§1.2): "**S8-R9 — boot identity after a reboot (per
observation).** §9.2, §15. Source: `hostexec.EvaluatePathB`. A malformed
`GATE` identity or an unknown current boot ID establishes nothing (fail
closed); B1/B2 compare controller invocations, independently of the boot;
a changed boot ID establishes **B3** and **B4** only; **B5** is never
established by it (the scan runs; Path B needs it clean); the recovery
classification stays row 2 UNCERTAIN; a resolve still needs T1–T5 in the
new boot." Evidence required: U; V via §1.4 (the inventory credits R9's VM
part to BOOT1/BOOT3). Authority: addendum §9.2 ("A changed boot ID
establishes B3 and B4 only; it never establishes B5, T1, T2 or T3"), §15,
§2 row 2, §9.3.

**Owner decisions (R9 review).** (A1, reading A) "Establishes nothing" on
the fail-closed identity path means B1–B4 false and Path B/T1 not
established; B5 stays the independent scan's outcome and is reported as
scanned (no product change). (A2, option 1) explicit V1 assertions in
BOOT1 and a VM negative control (MR27); no artificial VM case keeping a
marker process across a real reboot (a process can't survive one).

Unit (`internal/hostexec/r9_reboot_test.go`; each input has the GATE on
`boot-1`, the controller on `boot-2`, and same-boot evidence that would
*refuse* B3/B4 — the old client PID in the unit cgroup, a process with the
recorded PID and start ticks — so only the boot change can establish them):

| Test | Shows |
|---|---|
| U1 `TestR9FailClosedIdentity` | every malformed/unavailable identity (GATE pid 0 or negative, start ticks 0, boot ID, invocation missing, malformed or upper-case; no GATE; current boot ID missing), with the boot changed: B1–B4 all false, not established, the fail-closed reason; B5 the scan's outcome (clean or ambiguous) |
| U2 `TestR9InvocationIndependentOfBoot` | reboot with the old invocation still current, a unit-invocation mismatch, an unreadable unit invocation: B1/B2 false, B3/B4 true, not established, a B1/B2 reason |
| U3 `TestR9RebootEstablishesB3B4` | reboot: B3/B4 true despite the contradicting same-boot evidence (premise: in the same boot that evidence refuses both) |
| U4 `TestR9RebootNeverEstablishesB5` | reboot with B5 `found`, `ambiguous`, no outcome: B1–B4 true, not established, B5 reason, the scan result unchanged |
| U5 `TestR9RecoverAfterReboot` | `Recover`, B5 clean (established) and ambiguous (not): records `GATE PATH_B EVIDENCE TERMINAL STATE`; `PATH_B` `recordedBootId` boot-1 ≠ `bootId` boot-2, invocations, b1–b4, b5, `established`; the evidence (sha256-checked) has the restart flag and T1 Path B; `TERMINAL{UNCERTAIN, controller-restart}`, row 2; no `RESOLUTION`/`ROOTS_RELEASE*`, nothing released, every root `created`, admission (`hostroots` D10) blocked by the build; a second recovery changes nothing |
| U6 `TestR9ResolveAfterReboot` | `Resolve` after that recovery: B5 ambiguous → refused "T1 (Path B): B5: ambiguous …" (no B3 reason); B5 clean but the T2–T4 window not held → refused T2/T4, not T1; B5 clean, T5 unanswered → refused T5. Each refusal appends exactly one `RESOLVE_REFUSED` (§9.3; earlier records unchanged), classification, roots and admission unchanged. Then, as a new attempt (2) with B5 clean and the window held: `RESOLUTION`, then the input and build roots released; the resolution file (sha256-checked) shows T1 Path B established with B3/B4 and this attempt's B5 scan, T2–T4 from this attempt's window, T5; still UNCERTAIN `controller-restart` |

VM (`nixos-host-boot` "S8-BOOT1", V1 assertions added): `recordedBootId`
= the GATE's ≠ `bootId` = the new boot; b3, b4 true; B5 `clean` with its
scan counts (`b5Listed`, `b5Read` > 0); b1, b2 true with
`recordedInvocation` = the GATE's ≠ `invocation` = `unitInvocation`;
`established`, no reasons; UNCERTAIN `controller-restart`, the evidence's
restart flag; before the explicit resolve (after a further controller
restart) no `RESOLUTION`, `ROOTS_RELEASE_INTENT` or `ROOTS_RELEASED`,
roots protected, admission blocked by the build (and a new build refused
`refused-orphan-build`). Then a resolve in the new boot (`fresh_resolve`:
exactly `RESOLUTION ROOTS_RELEASE_INTENT ROOTS_RELEASED`, new evidence
file). BOOT3 (a)/(b): an interrupted resolve settles nothing across a
hard stop or graceful reboot, admission stays blocked, the next attempt is
new and resolves in the new boot.

Observed (final positive run): `PATH_B` `{b1, b2, b3, b4: true, b5:
clean, b5Listed 1, b5InScope 1, b5Read 1, established: true, reasons: [],
recordedBootId bcd34110…, bootId 55f8f1b8…, recordedInvocation
11c5eb1e…, invocation = unitInvocation a717df6f…}`; after boot `GATE
PATH_B EVIDENCE TERMINAL STATE RECOVERY`, UNCERTAIN `controller-restart`;
resolution attempt 1; BOOT3a new attempt 1; BOOT3b `RESOLVE_INTERRUPTED`
(attempt 1, `controller-shutdown`, stage window), new attempt 2.

Negative controls: implementation notes, S8-R9 (unit MR24–MR29; VM
control MR27; MR29 unit-only).

**Result.** R9: **passed** (U + VM; controlled VM hard stops and reboots,
not physical power loss or hardware).

#### S8-R10 evidence (R10 increment)

Approved, verbatim (§1.2): "**S8-R10 — resolve interrupted.** §9.3. Both
cases preserve roots and keep admission blocked until a resolution
completes (`RESOLUTION`, then `ROOTS_RELEASED`): *R10-a graceful*
(controller shutdown): `RESOLVE_INTERRUPTED{stage, observed}`; no
`RESOLUTION`. … *R10-b hard kill*: no record of the attempt; nothing
settled for it at restart; the next attempt is numbered after the
recorded ones; an uncommitted resolution file is kept and never read. …
**Merge-required: V** kill during the resolve window." Authority:
addendum §9.3 ("Lifetime, interruption and retry"), §9.4.

**Owner decision (R10 review, option 1).** A test-only fault point,
`resolve-after-evidence-file` (`hostexec.FaultResolveAfterEvidenceFile`),
between the durable evidence file and `RESOLUTION`, so the VM shows a real
uncommitted file; a no-op without the `faultinject` tag. Q4 stays open and
is not used: BOOT3 is not credited to R10-b. (Q4 has since been decided,
not credited: §5.)

**R10-a (graceful).** Unit (existing, real `hostexec.Resolve`):
`TestResolveInterrupted` — each stage (`before-observation`, `window` at 0
and 3 observations, `before-t5`, `t5`): exactly one
`RESOLVE_INTERRUPTED{uid, reason controller-shutdown, stage, observed}`,
attempt 1; no `RESOLVE_REFUSED`/`RESOLUTION`; classification and roots
unchanged; no evidence file; no T5 after an incomplete observation; a retry
observes afresh (attempt 2, `RESOLUTION`). `buildctl` `TestResolveShutdown`
(the manager with its test executor): interrupted, protected, blocked,
still so after a restart; the retry's `RESOLUTION` precedes
`ROOTS_RELEASED`; admission opens. `hostroots` `TestAdmissionWithRoots`:
an interrupted resolve is never read as a resolution, and recovery
releases nothing for it. VM `nixos-host-build` "D6: controller shutdown
during the resolve window" (V-a added): `RESOLVE_INTERRUPTED` (observed:
attempt 1, `{observed 4, reason controller-shutdown, stage window, uid
0}`), `503 interrupted`, no `RESOLUTION`; after an explicit restart no
record added (observed: none), the interrupted record as journaled, no
`RESOLUTION`/`ROOTS_RELEASE*`, roots protected, `lastResolve` interrupted,
admission blocked; the next D6 subtests: `RESOLVE_REFUSED`, then
`RESOLUTION`, `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`, admission open.

**R10-b (hard kill).** Unit: `TestResolveEvidenceFaultPoint` (faultinject;
the real `Resolve` in a child process killed by the fault point): a
complete, renamed `resolution/1.json`, no temporary file, no
`RESOLUTION`/`RESOLVE_*`/release; neighbours distinct
(`resolve-after-window`: no file; `resolve-after-resolution`:
`RESOLUTION`); recovery appends nothing, unresolved, roots `created`,
admission blocked; the retry is attempt 1, commits `2.json` and
`RESOLUTION{n: 2}`, releases only after it, `1.json` byte-identical.
`TestResolveEvidenceFaultPointInert` (default build): the fault point named
with any action changes nothing. `buildctl` `TestRecoverKilledResolveLeftovers`
(the controller's startup recovery, buildctl and hostroots, twice): a
killed attempt's `1.json` and `2.json.tmp` kept byte-identical, nothing
appended, unresolved, protected, blocked, no `lastResolve`. Existing:
`TestResolveStoppedAttemptLeftovers`, `TestResolveAttempts`.
VM `nixos-host-build`, after D6 (same boot; the unit's 10 s automatic
restart cancelled at once and `NRestarts` checked, so "before the restart"
is the journal as the killed process left it):
- **V-b1** "S8-R10-b (V-b1): hard kill during the resolve window …": a new
  UNCERTAIN build; a graceful interruption first (`RESOLVE_INTERRUPTED`
  #1, recorded); then a resolve accepted and observing (busy daemon; a
  second resolve `busy`), `systemctl kill --signal=KILL`; before the
  restart no record, no resolution file, no release; the restart adds no
  record, roots protected, `lastResolve` still #1, admission blocked; the
  retry is attempt **2** (after the 1 recorded), `RESOLUTION`,
  `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`, admission open.
- **V-b2** "S8-R10-b (V-b2): hard kill after the resolution evidence file,
  before RESOLUTION …": the controller killed by
  `resolve-after-evidence-file` (SIGKILL); `resolution/1.json` (schema,
  T1 Path B, T5) and no record; the restart adds no record and leaves
  `1.json` byte-identical (sha256); the retry is attempt 1 and commits
  **`2.json`**, `RESOLUTION{n: 2}` (its sha256 = `2.json`'s), then the
  release; `1.json` unchanged (bytes and sha256); admission open.

Admission opening after `ROOTS_RELEASED` is R10's "until a resolution
completes"; R11 (a `RESOLUTION` without `ROOTS_RELEASED` at startup) is
not claimed here.

Negative controls: implementation notes, S8-R10 (unit MR30–MR34, MR32b;
VM controls MR30, MR31, MR32b, MR34, MR33).

**Result.** R10-a: **passed** (U + VM). R10-b: **passed** (U + VM, same
boot process kill; not power loss or hardware).

#### S8-R11 evidence (R11 increment)

Approved, verbatim (§1.2): "**S8-R11 — `RESOLUTION` without
`ROOTS_RELEASED` → the release completes at startup; admission opens only
after it is journaled.** §9.3, §9.4." "Startup" is the controller's
startup recovery (`buildctl.Manager.Recover`, which runs
`hostroots.Manager.Recover` for each build) before the API is served
(`controller/run.go`: `recoverBuilds`, then the systemd listener);
"restart" is a same-boot controller process restart (§1.2). No production
code and no fault point were added or changed; the existing fault points
`resolve-after-resolution`, `release-after-intent` and
`release-before-released` are used.

**Owner decision (R11 review).** The `host-roots` "N44 regression" (the
test-only rootprobe, a hand-written `RESOLUTION`, `hostroots` recovery
called directly, admission over one build) is supporting evidence, not
R11's V evidence: it exercises neither the controller's startup nor
`buildAdmission`.

**Unit** (`internal/buildctl/r11_test.go`; the real `buildctl.Manager`,
its `Recover` and `Admission`, the real `hostroots.Manager`, fake Nix):
`TestR11StartupCompletesResolutionRelease` builds the three durable
states a kill can leave between `RESOLUTION` and `ROOTS_RELEASED` at the
journal level — (A) `RESOLUTION` only; (B) and its `ROOTS_RELEASE_INTENT`;
(C) the intent with the links already unlinked — and asserts, before the
restart, admission `blocked` `resolution-release-pending` for the build,
`rootRelease` `pending`, not settled, `resolution.rootsReleased` false;
after the restart: added exactly `ROOTS_RELEASE_INTENT, ROOTS_RELEASED`
(A) or `ROOTS_RELEASED` (B, C) (a `RECOVERY record-regenerated` aside),
the earlier records unchanged, one intent, one `ROOTS_RELEASED`, both
naming the created links, ordered after `RESOLUTION`; the links absent;
admission `open`; UNCERTAIN, resolved, `complete`, settled; a second
restart leaves the journal byte-identical. `TestR11ForeignLinkKeepsBlocked`:
a link replaced by a foreign target is never removed, no `ROOTS_RELEASED`,
admission blocked across two restarts (the number of `RECOVERY
release-incomplete` records is not asserted: O1, §8). (Since the O1 fix:
exactly one such record, and restart 2 adds nothing over restart 1; the
existing assertions are unchanged.)

**VM** `nixos-host-build` (full controller; after S8-R10-b; process kills
in one boot; every other build's journal checked unchanged at each step):
- **V-11a** "S8-R11 (V-11a): hard kill after RESOLUTION, before the
  release …": a real resolve killed by `resolve-after-resolution`; the
  journal ends `RESOLUTION` (attempt, `n`, sha256 = the file's), the links
  present. The controller is started with `release-before-released`
  (pause action): startup recovery's own release stops after its unlinks;
  there the journal has exactly one new record, `ROOTS_RELEASE_INTENT`
  (the created links, written after the kill), no `ROOTS_RELEASED`, the
  links gone. A real request (`GET …/configuration`, curl on the
  controller's socket) is then made: it stays in the listening socket's
  accept queue (`ss`, Recv-Q ≥ 1) and unanswered for 5 s while paused;
  after `SIGCONT` it is answered `200`, `buildAdmission` `open`, after
  `ROOTS_RELEASED` (its `at` before the answer); one intent; a further
  restart adds no settling record and a second leaves the journal
  byte-identical.
- **V-11b** "S8-R11 (V-11b): hard kill after the resolve's intent and
  unlinks, before ROOTS_RELEASED …": the startup with the fault point
  settled nothing; a real resolve killed by `release-before-released`; the
  journal ends `RESOLUTION, ROOTS_RELEASE_INTENT` (the created links), the
  links absent; the restart adds `ROOTS_RELEASED` only (same links, no
  second intent; written after the kill), admission `open`, UNCERTAIN,
  resolved; a second restart leaves the journal byte-identical.

While the controller is down admission isn't observable through the API;
V-11a's held request shows it is not answered before `ROOTS_RELEASED` is
journaled, and the unit states (A)–(C), which are every intermediate
durable state, show it blocked in each.

Negative controls: implementation notes, S8-R11 (unit MR35–MR38; VM
controls MR35 and MR38).

**Result.** R11: **passed** (U + VM, same-boot process kills; not power
loss or hardware). O1 is a separate follow-up (§8; since fixed, not an
R11 criterion).

**V-11b reliability (follow-up; not a new pass).** The harness now has a
startup barrier: `lastSync` set, the same `MainPID`, the quiet check, the
same `MainPID` again. V-11b also asserts GC-root accounting and admission
blocked before the resolve.

Two independent controls:
- **A:** a resolve held behind an evaluation holding the Nix gate makes
  no progress, then completes;
- **B:** a B3 refusal, `409 not-established`, with only `RESOLVE_REFUSED`
  appended and nothing released.

`nixos-host-build` then passed ten consecutive executed runs. MR35 was
caught by V-11a and MR38 by V-11b. The six regressions passed. Details:
implementation notes, "S8-R11 V-11b reliability campaign". The R11
status and the totals (§6) are unchanged.

#### S8-R12 evidence (R12 increment)

Approved, verbatim (§1.2): "**S8-R12 — `recover-root` interrupted.**
§11.6, §12.4. Recovery may recreate the build root; **no unaccounted-for
link may remain** (any link present is the build's created, unreleased
root in its journal); a link is reported recovered only after it verified
and `ROOT_RECOVERED` was journaled; at startup an unsettled intent is
settled exactly once." "Startup" is the controller's startup recovery
(`buildctl.Manager.Recover` → `hostroots.Manager.Recover` step 4b,
`settleRecoverRoot`) before the API is served; "restart" is a same-boot
controller process restart. No production code and no fault point were
added or changed; the existing fault points `recover-root-after-intent`
and `recover-root-after-verify` are used. BOOT4 (machine reboots) is
**not** credited (Q4 not invoked; since decided, not credited: §5).

**Owner decisions (R12 review).** Q-R12-1: `accounted` is the stricter
real-store invariant — every link under the controller's `gcroots/`
directory is a root its build's journal reports `created`, with the same
target, and each has its GC root (`nix-store --gc --print-roots`), and
every GC root under that directory has its link; it was not weakened for
unrelated roots (none failed it). Q-R12-2: "reported recovered only after
`ROOT_RECOVERED`" is asserted directly (the client's reply time and the
record's `at`, the reply held while the controller is paused before the
record). Q-R12-3: four mutations MR39–MR42, each with a VM control.

**Unit** (`internal/buildctl/r12_test.go`; real `buildctl.Manager` and
`hostroots.Manager`, fake Nix): `TestR12StartupSettlesRecoverRootOnce`,
case (A) the operation stopped after the intent, before the registration,
and (B) after the link's verification, before `ROOT_RECOVERED`. At the
boundary: exactly one new record, the intent (`RECOVERY{recover-root}`,
link, path); the build SUCCEEDED; nothing unaccounted. After the restart:
exactly one settling record, the first added — (A)
`ROOT_RECOVERY_REFUSED` (condition "interrupted; …"), the link absent;
(B) `ROOT_RECOVERED{settledAtStartup}` with the intent's link, path and
uid, the link and its automatic entry present, the root verifying and
reported `created`. A second restart leaves the journal byte-identical. A
later request: (A) recreates (`RECOVERY`, `ROOT_RECOVERED`); (B) nothing
to do, no record. Both accounting checks hold at every step.

**VM** `nixos-host-build` (full controller; after S8-R11; process kills
in one boot; every other build's journal checked unchanged):
- **V-12a** "S8-R12 (V-12a): hard kill after the recover-root intent,
  before the registration …" on a retained built build whose root link
  was removed (observation `ROOT_MISSING`): a real `strata host
  recover-root` (operator) stopped at `recover-root-after-intent`, the
  controller SIGKILLed; the client fails (no success message); the journal
  ends with the intent, the link absent and unrooted. The restart adds
  exactly one settling record, first, `ROOT_RECOVERY_REFUSED` "interrupted"
  (written after the kill), no second intent; SUCCEEDED; `accounted`; a
  second restart leaves the journal byte-identical. A retry, paused at
  `recover-root-after-verify` (link already rooted, nothing after its
  intent): the client has no reply for 3 s; after `SIGCONT` it reports
  "Build root recreated and verified" and the single `ROOT_RECOVERED` (no
  `settledAtStartup`) has `at` before the reply; after a restart the link
  is rooted, one automatic entry, `created`, `accounted`.
- **V-12b** "S8-R12 (V-12b): hard kill after the link's verification,
  before ROOT_RECOVERED …" on the retained no-op build (output root): the
  kill at `recover-root-after-verify` leaves the intent last, the link
  present, pointing at the output, rooted, one automatic entry. The
  restart adds exactly one settling record, first,
  `ROOT_RECOVERED{settledAtStartup: true}` with the intent's link, path and
  uid (written after the kill); root `created`; `accounted`; a second
  restart leaves the journal byte-identical; a later `host recover-root`
  reports "Nothing to do" and adds nothing.

`accounted` results (fresh run): 2 links and 2 GC roots after V-12a's
restart, 3 and 3 after its retry and throughout V-12b; 3 created roots in
22 builds; nothing unaccounted.

Negative controls: implementation notes, S8-R12 (MR39–MR42, unit and VM).

**Result.** R12: **passed** (U + VM, same-boot process kills; not power
loss or hardware; BOOT4 not credited). Admission was recorded (`open`),
not asserted: it is not an R12 condition.

### 1.4 S8-BOOT: reboot recovery — APPROVED with amendments (owner review 3)

Approved as new acceptance criteria derived from the current design; they
do not reconstruct revision 9 or define the historical M10–M13. **Approved
is not passed:** a BOOT criterion passes only with executed evidence
satisfying it (table "Evidence status" below); all four have it since the
BOOT increment (BOOT2's `RECOVERY` payload checked in the BOOT2 evidence
closure).

**A reboot is not a process restart.** What changes (source and design):
the boot ID (journal records and `GATE` carry it; §12.2, §9.1); every
process ends, including nix-daemon workers (after a controller restart a
build's daemon worker may still run in the daemon's cgroup, which is why
T2/T3 are observed; after a reboot none survives); `/run` is emptied (the
daemon attestation is republished for the new daemon invocation, §10; the
sockets under `/run/strata` are recreated by their systemd socket
units); `/proc/locks` is empty; systemd invocation IDs change. What
persists: the controller's state directory and the store, with the
durability that each record and link reached before the stop (§12.2,
N45); GC roots under the controller's state directory and their automatic
entries (K6 [D]: across a reboot). Startup recovery runs before the API is
served, on every boot.

**How the reboot happens matters.** A graceful reboot stops the
controller first (its shutdown: D6, Increments 22, 23), which can change
the durable state before the boot; a hard stop (`machine.crash()`, then
start) doesn't. Each case below names the durable state *immediately
before the boot*; tests must create that state (normally a hard stop at a
fault point, then a real boot).

**Controlled VM reboots and `machine.crash()` hard stops are not physical
power loss.** Passing a BOOT criterion in the VM says nothing about
power-loss durability, which remains the separate, outstanding P-hardware
item.

#### Approved criteria

| ID | Durable state before the boot | Expected startup recovery | Terminal classification | Roots | Admission reopens | Journal evidence | Owner amendments (review 3) |
|---|---|---|---|---|---|---|---|
| S8-BOOT1 | build with a durable `GATE`, no `EVIDENCE` (maybe `GATE_RELEASED`, `CLIENT_EXIT`, `MONITOR`) | Path B with the new boot ID: B3, B4 established by the reboot; B1/B2 by the new invocation; B5 scanned; then Path B evidence (restart flag set) committed and classified; never re-run | UNCERTAIN `controller-restart` (row 2) | every root kept (input, build; §11.4) | only after an authorised resolution in a later boot: T1–T5 observed afresh, `RESOLUTION`, `ROOTS_RELEASED` (§9.4); not by the reboot | `PATH_B{recordedBootId ≠ bootId, b3, b4, b5…}`, `EVIDENCE`, `TERMINAL{UNCERTAIN, controller-restart}`, `STATE`; no `ROOTS_RELEASE*`; no second `GATE` | the test verifies explicitly that: B5 is **performed** after the reboot (the `PATH_B` record shows the scan, not an inference); the changed boot ID does not by itself establish B5; the build is never automatically retried (no second `GATE`, no new realisation); incomplete evidence never becomes SUCCEEDED; the required roots stay protected |
| S8-BOOT2 | a root release pending: `ROOTS_RELEASE_INTENT` without `ROOTS_RELEASED` (a SUCCEEDED or FAILED build's release, or a resolved UNCERTAIN build's after `RESOLUTION`) | §11.4 step 2: the same release completed (links named by the intent removed if present; absent is success), `ROOTS_RELEASED` journaled | unchanged (`TERMINAL` never rewritten) | links not named by the intent kept; named links may be removed (the release was permitted by the durable `TERMINAL`/`RESOLUTION`) | SUCCEEDED/FAILED: never blocked by its release (§9.4); resolved UNCERTAIN: only after `ROOTS_RELEASED` | `ROOTS_RELEASED` after the intent; `rootRelease` `complete` | a **full-controller** VM test exercises startup recovery and checks journal state, root state and admission together; the component-level `host-roots` N45 evidence is supporting only (U-BOOT3); the terminal outcome and root-release completion stay distinct (the outcome is never rewritten; release completion is reported separately) |
| S8-BOOT3 | a resolve interrupted: (a) hard stop: no record of the attempt, maybe an uncommitted `resolution/<n>.json`; (b) graceful reboot: `RESOLVE_INTERRUPTED` journaled by the shutdown | nothing settled for the attempt; the build stays unresolved UNCERTAIN; a later resolve is a new attempt observing T1 (Path B: B3/B4 by the reboot, B5 scanned), the T2–T4 window and T5 in the new boot | UNCERTAIN (unchanged); a later `RESOLUTION` never changes it | every root kept | only after a completed resolution and `ROOTS_RELEASED` | (a) no new record at boot; (b) `RESOLVE_INTERRUPTED`; no `RESOLUTION`; next attempt numbered after the recorded ones | **both** variants are required, (a) hard stop and (b) graceful reboot; in both, roots are kept and admission stays blocked until resolution and root release complete; the next resolve attempt is distinct (new number) and observes its evidence afresh in the new boot |
| S8-BOOT4 | a recover-root interrupted: `RECOVERY{decision: recover-root}` unsettled; the build root link and its automatic entry possibly present | §12.4 step 4b: the link verifies → `ROOT_RECOVERED{settledAtStartup}`; else `ROOT_RECOVERY_REFUSED`; temporary links attributable to the build cleaned (§11.7) | unchanged (SUCCEEDED) | no unaccounted-for link (S8-R12) | not affected (recover-root applies only to SUCCEEDED builds) | exactly one settling record after the intent | **two** hard-stop points are required: after the recovery intent (fault point `recover-root-after-intent`), and after link verification but before `ROOT_RECOVERED` is durable (`recover-root-after-verify`); in both, startup recovery settles the operation correctly and no unaccounted-for link remains |

#### Evidence status

Columns: the existing **candidate** evidence (supporting, at the level
shown); the **missing merge-required** evidence; **executed** evidence
satisfying the approved criterion (run and named in the implementation
notes); **passed**.

| ID | Criterion | Existing candidate evidence | Missing merge-required evidence | Executed | Passed |
|---|---|---|---|---|---|
| S8-BOOT1 | APPROVED | U Path B with a changed boot ID (`pathb_test`, `resolve_test`); V Path B after a **process** kill (`host-exec`) | — (supplied: see "S8-BOOT evidence" below) | **V** `nixos-host-boot` "S8-BOOT1: hard stop after the durable GATE …" (executed, passed) | **yes** (VM; not physical power loss) |
| S8-BOOT2 | APPROVED | V `host-roots` "N45 hard stops during release" (`machine.crash()`, boot, recovery; a resolved UNCERTAIN build; the root manager run in the controller unit, not the full controller) — supporting only | — (supplied: see "S8-BOOT evidence" below) | **V** `nixos-host-boot` "S8-BOOT2: hard stop after ROOTS_RELEASE_INTENT …" (executed, passed; full controller; the `RECOVERY` payload asserted, BOOT2 evidence closure); **U** `TestRecoverCompletesPendingBuildRootRelease` | **yes** (VM; not physical power loss) |
| S8-BOOT3 | APPROVED | U `TestResolveStoppedAttemptLeftovers`, `TestResolveAttempts`, `TestResolveInterrupted`; V D6 graceful **process** shutdown (`host-build`) | — (supplied: see "S8-BOOT evidence" below) | **V** `nixos-host-boot` "S8-BOOT3 (a): hard stop during the resolve window …" and "S8-BOOT3 (b): graceful reboot during the resolve window …" (executed, passed) | **yes** (VM; not physical power loss) |
| S8-BOOT4 | APPROVED | U Increment 23 tests (process level) | — (supplied: see "S8-BOOT evidence" below) | **V** `nixos-host-boot` "S8-BOOT4 (a): hard stop after the recover-root intent …" and "S8-BOOT4 (b): hard stop after link verification …" (executed, passed) | **yes** (VM; not physical power loss) |

#### S8-BOOT evidence (BOOT increment)

`nixos-host-boot`: a third variant of `nix/tests/nixos/host-build.nix`
(the full controller, test package with the `faultinject` tag, real Nix
daemon, the operator CLI and API) with the store's writable layer on the
VM disk. A **hard stop**: the controller is stopped (SIGSTOP) at a named,
existing fault point, the boundary is checked from durable records and
process state, then QEMU is killed without a guest shutdown
(`hv.crash()`) and the VM booted again. A **graceful reboot**:
`hv.shutdown()` (poweroff: every unit stopped), then a boot. After each
boot the controller's own startup recovery (at boot, before its API is
served) settles state; the test then inspects it. No product code or
fault point was added or changed.

- **BOOT2** (first; fault point `release-after-intent`): a new SUCCEEDED
  build stopped right after its own input-root `ROOTS_RELEASE_INTENT`
  (after `TERMINAL`; no `ROOTS_RELEASED`; the named links still present).
  After the boot: SUCCEEDED `built`, `rootRelease` `complete`; exactly one
  `TERMINAL`, one `ROOTS_RELEASE_INTENT`, one `ROOTS_RELEASED` after it,
  naming the same links, which are gone; the build root (not named) kept,
  its link and GC root intact; admission open; a further restart changes
  nothing. **Recovery payload (BOOT2 evidence closure):** the boot adds
  exactly two records, consecutive and directly after the intent, both
  with the new boot ID (the intent and `TERMINAL` carry the old one):
  `ROOTS_RELEASED` (step `release`, `links` = the intent's links), written
  by `hostroots.(*Manager).Recover` step 2 (§11.4: the pending release
  completed through `Release`, which reuses the intent's links and writes
  no new intent); then `RECOVERY` (step `recovery`, attempt 0, payload
  exactly `{decision: record-regenerated, observed: "record.json differed
  from the journal's replay"}`), written by `buildctl.(*Manager).Recover`
  after root recovery because the `record.json` on disk (durable from
  before the stop, `rootRelease` not `complete`) no longer equaled the
  journal's replay; `record.json` is then rewritten (same build `id`,
  SUCCEEDED, `rootRelease` `complete`, as `host show`). So the trailing
  `RECOVERY` is the record-view regeneration (§12.5, J "record.json
  regenerated"), **not** the root-release settlement, which is
  `ROOTS_RELEASED`; it names no build because a journal belongs to one
  build (`registration.json` `buildId`). The test asserts all of this; on
  the next restart nothing is added (the record is current).
- **BOOT1** (fault point `gate-after-record`: the `GATE` durable, the
  client held before release): records end `… ROOT_INTENT GATE`, no
  `GATE_RELEASED`; the held client is the controller's gate helper, not
  Nix, and the daemon never accepted its connection. After the boot:
  `GATE PATH_B EVIDENCE TERMINAL STATE RECOVERY` (the trailing `RECOVERY` is, by source, `buildctl` startup recovery's `record-regenerated`, as in BOOT2; its payload is not asserted in BOOT1 — outstanding, see §6); `PATH_B` with the recorded boot
  ID ≠ the new one, B1–B4 true, **B5 `clean` from this boot's scan**
  (listed 1, read 1); Path B evidence (restart flag, T1 path B, B5
  clean); UNCERTAIN `controller-restart`; one `GATE`, no
  `GATE_RELEASED`/`CLIENT_EXIT`; roots kept (input links present);
  admission blocked (`refused-orphan-build`); a further restart changes
  nothing; then an explicit resolve in the new boot → `RESOLUTION`,
  `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`; still UNCERTAIN, resolved;
  admission open. (The changed boot ID alone never establishing B5 is
  `TestEvaluatePathB`'s reboot cases.)
- **BOOT3 (a)**, hard stop: a new UNCERTAIN build; a resolve accepted and
  in its window (a second resolve is busy; a daemon build keeps T2/T3
  from being established; no resolve record; no resolution file); hard
  stop. After the boot: no record of the attempt, no resolution file
  added, roots kept, admission blocked; a new resolve → `RESOLUTION` as
  attempt 1 (numbered after the recorded attempts: none), evidence file 1
  (the first unused), then the release; admission open.
- **BOOT3 (b)**, graceful reboot: as (a), the daemon build ordered to stop
  after the controller. Observed outcome (two runs): `RESOLVE_INTERRUPTED`
  attempt 1, `controller-shutdown`, stage `window`, 4 observations — the
  shutdown completed in time (the other accepted safe outcome, no record,
  did not occur); no `RESOLUTION`; roots kept; admission blocked; a new
  resolve → `RESOLUTION` attempt 2, evidence 1; release; admission open.
- **BOOT4 (a)** (fault point `recover-root-after-intent`): the BOOT2
  build's root removed outside Strata (`ROOT_MISSING`); recover-root
  stopped right after its durable `RECOVERY{recover-root}` (nothing after
  it, no link). After the boot: exactly `ROOT_RECOVERY_REFUSED` ("at
  startup the root does not verify"); no `ROOT_RECOVERED`; no link, no
  automatic GC-root entry, not a root of the output; SUCCEEDED, admission
  open; a further restart settles nothing again; the operator's retry
  recreates and verifies it (`ROOT_RECOVERED`).
- **BOOT4 (b)** (fault point `recover-root-after-verify`): removed again;
  stopped after registration and verification (link present and a GC
  root of the output; nothing after the intent). After the boot: exactly
  one `ROOT_RECOVERED` with `settledAtStartup: true` (followed by a `RECOVERY`, by source `record-regenerated`, payload not asserted); link, automatic
  entry (one) and GC root agree; the build root reported created with no
  observation; a further restart settles nothing again; recover-root
  reports nothing to do.
- **U** (BOOT increment): `TestRecoverCompletesPendingBuildRootRelease`
  (`hostroots`): a pending build-root release of a SUCCEEDED build with
  no unreleased input root is completed by startup recovery's step 2,
  once. Mutation checks (sources restored, `pathb.go` and `hostroots`
  unmodified against HEAD): a reboot accepted in place of a clean B5 →
  `TestEvaluatePathB`, `TestResolve`; a release intent treated as
  completed → seven `hostroots`/`buildctl` tests; step 2 removed → only
  the new test (it survived every existing test); an interrupted resolve
  window used as evidence → `TestResolveInterrupted`; startup settlement
  without verification (the settle line only) → `TestRecoverRoot`,
  `TestRecoverRootKilledAfterIntent`; a settled recover-root replayed as
  unsettled → `TestRecoverRoot`.
- **Harness measures and findings** (implementation notes, BOOT
  increment): the VM sets Nix's `fsync-store-paths`; the test's git
  fixture, the controller's GitOps mirror and the evaluation service's
  cache are fsynced by the test after each commit/sync, before the
  scenario's boundary writes; `after_boot` doesn't wait for
  `multi-user.target`. Each works around a crash-safety gap found here
  outside host builds (reported, not fixed). On ext4 an fsync can also
  commit other pending writes, so these measures can make more state
  durable than the product alone would; BOOT tests recovery from the
  durable state at each boundary, while the durability of Strata's own
  writes is N45/J (`host-roots`, unit). Controlled VM stops and reboots
  are not physical power loss.

#### Owner decisions on the former unresolved items (review 3)

- **U-BOOT1 — resolved: either safe outcome is accepted.** A graceful
  reboot during realization runs the controller's shutdown path first
  (C-E3): it may commit evidence classified `UNCERTAIN
  monitor-interrupted` (row 3); if systemd's stop timeout cuts the
  shutdown short, recovery follows BOOT1. Both outcomes must preserve the
  roots and must never produce SUCCEEDED from incomplete evidence. Tests
  assert this safety invariant, not a timing-dependent exact outcome.
- **U-BOOT2 — resolved: no additional mandatory cases.** Before-`GATE`
  and no-op recovery are covered by S8-R1/R2 and S8-R7; a pending
  registration stays covered by the existing root-recovery (§11.5, RC)
  and journal requirements. No further reboot case is added unless an
  explicit design requirement justifies it.
- **U-BOOT3 — resolved: full-controller VM evidence is required for
  BOOT2.** The component-level `host-roots` N45 evidence remains
  supporting evidence only.

### 1.5 S8-MON: monitor and realization failures — APPROVED (owner review 4)

A new, separately named group (proposed in revision 2 as "S8-M1–M12"),
**approved** by the owner (review 4) with the five clarifications below.
It does **not** replace or relabel the historical M1–M13 range (whose
M10–M13 were reboot cases: §1.4), and its IDs are separate from the
S8-BOOT IDs. S8-M13 of revision 2 stays **excluded** (no objective design
requirement). **Approved is not passed:** an S8-MON criterion passes only
with executed evidence satisfying it ("Evidence status" below); only
S8-MON1, MON2, MON3, MON4, MON5, MON6, MON7, MON8, MON9, MON10, MON11 and MON12 have
it (MON7, MON8, MON11: recorded-checks increment; MON5, MON10: recorded
checks 2, slice A; MON2: recorded checks 6; MON1: recorded checks 8).

#### Approved criteria

| ID | Behaviour | Observable pass condition | Owner clarification (review 4) |
|---|---|---|---|
| S8-MON1 | externally killed client during a build (owner decision Option A, 2026-12-23; superseded wording below the table) | The evidence must record the actual client exit signal and whether Strata issued a kill. The monitor status must accurately reflect stream observation: a stream reaching EOF with complete records is `complete`; a truncated or otherwise incomplete stream is `incomplete`. The committed evidence must be hash-checked, decoded and classified using the production classifier, and `TERMINAL` must equal that actual classification. For the observed external-SIGKILL case, where the stream is complete and no Strata kill reason exists, the expected result is UNCERTAIN `unclassified`, row 12. The build must never be reported as SUCCEEDED. Its roots must remain protected and admission must remain blocked. | the outcome must be **the actual classifier result** for the committed evidence (`TERMINAL` = `Classify` of `evidence/<n>.json`) (review 4, kept); levels U and V |
| S8-MON2 | unapproved derivation built | a `MONITOR` violation event; not SUCCEEDED | — |
| S8-MON3 | monitor overflow | `MONITOR` event `kill: monitor-overflow`; evidence `monitor.status` `incomplete`; not SUCCEEDED | — |
| S8-MON4 | controller killed while the monitor runs | Path B at restart (S8-R3); the partial `monitor.log` never classified | the partial `monitor.log` is never treated as completed evidence nor classified on its own; recovery follows the Path B rules. May share infrastructure with MON6, with a distinguishable fault point and assertions |
| S8-MON5 | T2–T4 not established within the 120 s bound | termination not established; not SUCCEEDED | — |
| S8-MON6 | window interrupted by a controller kill | as S8-R3 | distinguishable from MON4: the kill interrupts the **T2–T4 observation window** (after the client's exit), not the monitor; partial window observations never establish termination. May share infrastructure with MON4, with a distinguishable fault point and assertions |
| S8-MON7 | `InvocationID` changed between gate and exit | not SUCCEEDED (C8) | — |
| S8-MON8 | build start without stop | not SUCCEEDED (C9) | — |
| S8-MON9 | executed set ≠ B (missing-list mismatch) | evidence `monitor.missingListMatches` false; not SUCCEEDED | the VM test demonstrates an **actual** executed-set mismatch against B in a real build; an injected or fabricated `missingListMatches` value does not satisfy it |
| S8-MON10 | evidence incomplete | each required field removed → row 1 | — |
| S8-MON11 | client printed a store path, or `readlink` differs | not SUCCEEDED (C15) | — |
| S8-MON12 | T4 guard fails (N35 kernel support, N36 PID namespace) | T4 not established; the build not SUCCEEDED | the VM test exercises the failed T4 guard **through the real build path** and shows the build cannot become SUCCEEDED; the standalone probe is supporting evidence only |

*S8-MON1, superseded wording (owner review 4; replaced by owner decision
Option A, 2026-12-23; kept for the record):* behaviour "monitor stream
incomplete (client killed)"; pass condition "evidence `monitor.status` ≠
`complete`; `TERMINAL` UNCERTAIN row 3 (or row 1)"; clarification "the row
1 or row 3 outcome must be **the actual classifier result** for the
committed evidence (`TERMINAL` = `Classify` of `evidence/<n>.json`); it is
not permission to accept either outcome arbitrarily". Superseded because
a client killed by someone other than Strata closes its pipe after its
last complete line: the monitor correctly records `complete`, and the
production classifier gives row 12, not row 3 or row 1 (design note N52;
implementation notes, "S8 recorded checks 8").

#### Evidence status

Columns as in §1.4: existing **candidate** evidence and its level; the
**missing merge-required** evidence; **executed** evidence satisfying the
approved criterion (run and named in the implementation notes);
**passed**. "Unit acceptable" means a unit test may satisfy the criterion;
it is still candidate evidence until checked against the approved
criterion and recorded.

| ID | Criterion | Existing candidate evidence | Level of existing evidence | Missing merge-required evidence | Executed | Passed |
|---|---|---|---|---|---|---|
| S8-MON1 | APPROVED (reworded, Option A) | C1, C2 (classifier, `incomplete` → row 3; not the external kill); `host-exec` "client killed from outside" | U, V | — (supplied: see below) | **U** **new** `TestMON1ExternallyKilledClient`; **V** `nixos-host-exec` "client killed from outside mid-build: never SUCCEEDED" strengthened (recorded checks 8; executed; NC-MON1-U and NC-MON1-V caught) | **yes** (U + VM) |
| S8-MON2 | APPROVED | C5–C7; `host-exec` "unexpected build activity" | U, V | — (recorded check supplied: see below) | **U** **new** `TestMON2UnapprovedBuildStart` (an actual build start of a derivation outside B through the real executor: the `MONITOR` events `violation`, `kill: violation`, `final: …` with the committed violation; `TERMINAL` = `Classify` of the hash-checked committed file = FAILED `policy-violation` row 8); **V** `nixos-host-exec` "unexpected build activity" strengthened (the production missing-list guard, before any unapproved build start: the same `MONITOR` events; the committed file hash-checked and classified by the production code via the test-only `execprobe classify`; `TERMINAL` = it = FAILED `policy-violation` row 8) (recorded checks 6; executed; NC-MON2-U and NC-MON2-V caught) | **yes** (U + VM) |
| S8-MON3 | APPROVED | `readStream` bound test (`executor_test.go`) | U | — (supplied: see below) | **V** `nixos-host-exec` "MON3: a real build's client stream exceeds the monitor bound" (executed, passed); **U** `TestReadStreamBoundary`, `TestRealizeMonitorOverflow` (mutation-checked) | **yes** (VM + unit) |
| S8-MON4 | APPROVED | `host-exec` "controller killed mid-build" (before the MON4 increment: synchronised on the daemon's connection only, not on the monitor) | V | — (supplied by strengthening that subtest; see below) | **V** `nixos-host-exec` "MON4: controller killed mid-build while the monitor runs" (executed, passed) | **yes** (VM evidence; not physical power loss) |
| S8-MON5 | APPROVED | window tests | U | unit acceptable | **U** `TestWindow`, **new** `TestRealizeWindowBoundNotEstablished` (Realize runs the window to its bound; committed termination not established; `TERMINAL` = `Classify` of the file, never SUCCEEDED), `TestRealizeT4GuardRefused`, `TestRealizeClassifications`, C11–C13 (slice A; negative control NC4 caught) | **yes** (unit) |
| S8-MON6 | APPROVED | `host-exec` kill cases (these kill during the build, MON4's state; they don't distinguish MON6) | V | — (supplied: the test-only fault point `exec-window-after-observation`, see below) | **V** `nixos-host-exec` "MON6: controller killed inside the T2–T4 window" (executed, passed); **U** `TestWindowFaultPoint` (faultinject build), `TestWindowFaultPointInert` (normal build) | **yes** (VM evidence; not physical power loss) |
| S8-MON7 | APPROVED | C8 | U | unit acceptable | **U** `TestClassifierC1toC15` case C8 (recorded-checks increment; executed uncached; negative control NC-MON7 caught) | **yes** (unit) |
| S8-MON8 | APPROVED | C9 | U | unit acceptable | **U** `TestClassifierC1toC15` case C9 (recorded-checks increment; executed uncached; negative control NC-MON8 caught) | **yes** (unit) |
| S8-MON9 | APPROVED | monitor unit tests (the mismatch); V the positive case (S1: executed = B) | U (negative), V (positive) | — (supplied: see below) | **V** `nixos-host-exec` "MON9: Nix's real build set lacks an approved derivation" and the extra direction asserted in "unexpected build activity" (executed, passed); **U** `TestMissingListMatchesFlag` (mutation-checked) | **yes** (VM + unit) |
| S8-MON10 | APPROVED | C10 | U | unit acceptable | **U** **new** `TestClassifierRequiredFieldsRow1` (each required field removed alone, every evidence path, row 1 with exactly that check's reason; every required-field check reached), `TestClassifierC10` (slice A; NC1, NC1b caught) | **yes** (unit) |
| S8-MON11 | APPROVED | C15a/b | U | unit acceptable | **U** `TestClassifierC1toC15` cases C15a, C15b (recorded-checks increment; executed uncached; negative control NC-MON11 caught) | **yes** (unit) |
| S8-MON12 | APPROVED | unit (`TestKernelSupportGuard`, `TestPIDNamespaceGuard`); `lock-observation` N35/N36 run the **probe** (V), not a build — supporting only | U, V (probe only) | — (supplied: see below) | **V** `nixos-host-exec` "MON12: the T4 kernel-support guard (N35) refuses every observation of a real build" (executed, passed); **U** `TestRealizeT4GuardRefused` (mutation-checked) | **yes** (VM + unit; N35 path in the build; N36 at unit and probe level only) |

**S8-MON2 evidence (recorded checks 6; owner decision Q-MON2).** The
criterion ("unapproved derivation built" → "a `MONITOR` violation event;
not SUCCEEDED") is unchanged. U: an actual build start of `dep`, outside
B = {top}, with Nix's missing list equal to B (`missingListMatches`
true), through the production executor, monitor, journal and evidence
commit; detected by the monitor's build-start check. V: the production
missing-list guard identifies `dep` from Nix's missing list and Strata
kills the client **before any unapproved build start**; this VM scenario
does not show an unapproved derivation being built (owner decision
Q-MON2). Both assert the production `MONITOR` events, an independent
read and SHA-256 check of the committed evidence file, the production
decoder and `Classify` = FAILED `policy-violation` (row 8) = `TERMINAL`.
Implementation notes, "S8 recorded checks 6".

**S8-MON1 evidence (recorded checks 8; owner decision Option A).** U
`TestMON1ExternallyKilledClient`: the production executor, monitor,
journal, evidence commit, decoder, classifier and admission decision
(`hostroots.Manager.Admission`); the client double's stream is B's
missing list and top's build start, every line complete, then EOF; its
exit is `Signal: "killed"`; Strata never kills it. V `nixos-host-exec`
"client killed from outside mid-build: never SUCCEEDED": the test
SIGKILLs the real Nix client (the `GATE` record's PID, its start ticks
and executable checked first) while the real daemon runs its build. Both
assert the committed evidence (read and SHA-256-checked against
`EVIDENCE`; decoded and classified by production code): `monitor.status`
`complete`, the exit signal `killed`, an empty `killReason`,
`output.valid` false; the only `MONITOR` event `final: complete` (no
`kill:`); `Classify` = UNCERTAIN `unclassified` (row 12) = `TERMINAL`;
never SUCCEEDED; no root released; admission blocked by the build. The
daemon's `accepted connection from pid <PID>` line (after a journal
cursor taken before the build) is supporting evidence that the killed
process was this build's connected client; it is not committed evidence
and no production code reads it. Implementation notes, "S8 recorded
checks 8".

**S8-MON12 evidence (MON12 increment).** T4 (§8) is observed by
`hostbuild.ObserveT4` in every realization-window observation. Before and
after each attempt it checks its prerequisites: N35, the running
kernel's uname and GNU build-id must equal the host's root-owned store
declaration (`/etc/strata/kernel-identity.json`, written by the NixOS
module) and an entry of the pinned support list (`VerifiedKernels`); N36,
the observer must be in the initial PID namespace with a consistent
procfs. Any refusal returns T4 not established with the guard's reason,
before `/proc/locks` is read. The window keeps observing to its bound;
`Realize` copies the last observation's T4 into the termination evidence
as is. Classifier: SC4 fails → never row 5; with a valid output → row 6
UNCERTAIN `completion-not-observed`.

- **Guard exercised (V)** — N35's support-list check, in the real build
  path (`nixos-host-exec`, `execprobe` as `strata-controller.service`,
  real daemon and monitor): for one realization the host declaration is
  replaced by a well-formed, root-owned (`root 444`, in the store via
  `nix-store --add`) declaration with the running kernel's release and
  machine but another kernel package (a custom kernel reporting the same
  release, which the pinning exists for) — uname matches, the support list
  doesn't; nothing else reads the declaration. The module's declaration is
  restored right after (checked) and is used for the recovery. No product
  code, fault point or limit changed.
- **Observed:** all 80 observations over the 20 s window refused with
  "kernel support (N35): kernel 6.18.64 (x86_64, /nix/store/000…-linux-6.18.64-unverified)
  is not in the verified support list"; termination T4 not established
  with that reason; T2/T3 established (self-exit), T1 path A exit 0,
  monitor complete with a matching list, output valid, build root
  verified — so T4 is the only missing condition. Classification
  UNCERTAIN `completion-not-observed`, row 6, reasons exactly
  `["SC4: T4 not established"]`; `TERMINAL` for evidence 1; records
  `ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR ROOT_CREATED EVIDENCE
  TERMINAL STATE`; one `GATE`; no `ROOTS_RELEASE_INTENT`; input root links
  present, `dep` and the output not deletable; admission blocked; recovery
  (with the genuine declaration) `terminal-unchanged`; status inspection;
  journal and evidence unchanged. Positive control: the "success" subtest
  of the same run establishes T4 ("no planned lock held") with the
  module's declaration.
- **U** `TestRealizeT4GuardRefused`: a realization whose every T4
  observation carries the N35 refusal, T1–T3 established, output valid:
  row 6 with SC4 the only failed condition, T4 not established with the
  reason in the termination and every observation, T2/T3 kept, the window
  observing to its bound, committed evidence classifying the same, no
  root released. Existing guard units: `TestKernelSupportGuard` (every
  N35 refusal), `TestPIDNamespaceGuard` (every N36 refusal).
  Mutation checks (sources restored): refusal copied as established
  (`Realize`) → `TestRealizeT4GuardRefused`, `TestRealizeClassifications`;
  SC4 dropped from the success conditions → nine tests incl.
  `TestRealizeT4GuardRefused`, `TestClassifierC1toC15`, the resolve tests;
  N35 support-list refusal bypassed → `TestKernelSupportGuard`; the window
  ending without T4 → `TestRealizeT4GuardRefused`.
- **Limit:** the VM exercises N35 (support list) only. N36 (PID namespace)
  is covered by `TestPIDNamespaceGuard` and the `lock-observation` probe,
  not by a build: a controller in a private PID namespace would also fail
  T2 and the Path B process checks, so it would not isolate T4.

**S8-MON9 evidence (MON9 increment).** The executed-set contract
(source): B is the plan's `buildSet` — the `.drv` paths the planner's
`nix-store --realise --dry-run` reported as to be built, fixed in the plan
(and its plan ID) before `FINAL_CHECK` and the gate. During the
realization the monitor (`hostbuild.StreamMonitor`, `CheckMissingList`)
compares the client's own "will be built" list — the set of derivations
Nix itself decided to execute, printed before building — with B as exact
sets (`SameSet`: an extra and a missing derivation are both mismatches;
derivation paths compared verbatim after strict parsing; duplicates, a
malformed, interrupted or absent list, and a build start before the list
are mismatches). Separately, every type-105 build start must be a local
build of a derivation in B (an unapproved start is a violation that keeps
`missingListMatches` true). The first violation kills the client
(`violation`); `missingListMatches` is false for any list mismatch.
Classification: `violationObserved` (SC7) makes row 5 unreachable; the
row then follows from the evidence — output valid → 6 (UNCERTAIN
`completion-not-observed`), termination not established → 7 (UNCERTAIN
`termination-unproven`), else 8 (FAILED `policy-violation`).

- **V, missing direction** (`nixos-host-exec` "MON9: Nix's real build set
  lacks an approved derivation …"): `slow` (depends on `dep`); B
  established by the planner while `dep` is unbuilt: B = {dep, slow}
  (from `plan.json`). The probe is stopped at the existing
  `gate-after-record` point (durable `GATE`; the held client hasn't
  reached the daemon; no `GATE_RELEASED`); another user builds `dep`
  through the daemon (now valid); the probe continues. Nix's real list,
  as the monitor read it (`monitor.log`): "this derivation will be built:
  slow" — no build start at all. Evidence: `missingListMatches` false,
  violation "missing list [slow] differs from the approved build set",
  kill reason `violation`, `CLIENT_EXIT` by signal, monitor `complete`,
  `buildStarts` 0. Classification FAILED `policy-violation`, row 8 —
  equal to the row the evidence requires (output invalid, T2–T4
  established); `TERMINAL` for evidence 1; one `GATE`; records `…
  ROOT_FAILED EVIDENCE TERMINAL STATE ROOTS_RELEASE_INTENT
  ROOTS_RELEASED` (FAILED: the release follows `TERMINAL`); admission
  open (a FAILED build never blocks); recovery `terminal-unchanged`;
  status inspection; journal and evidence unchanged.
- **V, extra direction** (the existing "unexpected build activity"
  subtest, assertions added): B = {top}; the rooted input `dep` deleted
  while the client is held; Nix's real list {dep, top}; now also asserted:
  `missingListMatches` false and the violation naming `dep`
  (FAILED `policy-violation`, row 8, as before).
- **U** `TestMissingListMatchesFlag`: every list mismatch (extra,
  missing, different, none, interrupted, cut by the stream's end) sets the
  flag false and never classifies SUCCEEDED; an unapproved start after a
  matching list is a violation with the flag true; the exact set matches.
  Mutation checks (sources restored): list comparison removed → this test
  and `TestMonitorViolations` fail; unapproved start ignored → four tests
  fail; the flag forced true → only this test fails; the flag dropped
  from `violationObserved` → three classifier tests fail.
- Not observed, and not claimed: a derivation outside B actually
  executing — the monitor kills the client at the first mismatch, before
  any build starts (by design).

**S8-MON3 evidence (MON3 increment).** The bound is
`hostexec.MaxMonitorLog` = 256 MiB (268 435 456 bytes) of the build
client's raw internal-json stream, enforced in `readStream`
(`internal/hostexec/window.go`): every byte is hashed and counted; bytes
are written to `monitor.log` only while the count is within the bound;
the first byte beyond it signals `monitor-overflow` once, and `Realize`
kills the client (kill reason `monitor-overflow`) while reading continues
to EOF; `Realize` then sets `monitor.status` to `incomplete` for an
overflowed stream, whatever the stream's end looked like. Classifier row 3
(monitor not complete) → UNCERTAIN `monitor-incomplete`. No limit was
changed.

- **V** (`nixos-host-exec`, real Nix daemon, `execprobe` as
  `strata-controller.service`): a test-only derivation `loud` (busybox
  `yes` of a 4000-byte line, 72 000 lines, about 288 MB of build log;
  it reads `dep`, a rooted input) built through the real gate and
  monitor. Nix forwards each build-log line as an internal-json `result`
  record (type 101) — a valid record for the running build activity — so
  the stream (about 293 MB) passes the real bound. Observed: records
  `ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR MONITOR MONITOR
  ROOT_FAILED EVIDENCE TERMINAL STATE`; `CLIENT_EXIT {signal: killed}`;
  `MONITOR` events `monitor-overflow`, `kill: monitor-overflow`,
  `final: incomplete`; evidence `killReason` `monitor-overflow`,
  `monitor.status` `incomplete`; `monitor.log` 268 435 383 bytes (within
  one 64 KiB read of the bound, never beyond it) while the evidence's
  `monitor.evidenceSha256` (the whole stream) differs from the log's hash
  (the stream continued past the bound); a type-105 build start in the
  log; classification UNCERTAIN `monitor-incomplete`, row 3, never
  SUCCEEDED; `TERMINAL` = the classification for evidence 1; one `GATE`;
  no `ROOTS_RELEASE_INTENT`; input root links present and `dep` not
  deletable (the build output, if valid, not deletable; here the build
  root was `ROOT_FAILED`: the killed build produced no output); admission
  blocked; startup recovery `terminal-unchanged`; status inspection; the
  journal and evidence unchanged by both.
- **U** `TestReadStreamBoundary`: a stream of exactly the bound is
  complete and logged in full; one byte more overflows, is signaled once,
  is never logged beyond the bound and is hashed to EOF.
  `TestRealizeMonitorOverflow`: a realization whose stream (64 KiB result
  records) exceeds `MaxMonitorLog` but is otherwise valid, balanced and
  complete is UNCERTAIN `monitor-incomplete` (row 3), the client killed,
  `kill: monitor-overflow` and `final: incomplete` journaled, evidence
  `incomplete`/`monitor-overflow`, `monitor.log` within the bound, no root
  released. Mutation-checked: removing the overflow check fails both new
  tests and `TestReadStreamBounds`; not propagating overflow to the
  monitor status fails `TestRealizeMonitorOverflow` (no other test
  detects it); reporting a truncated final line as complete fails the
  existing `TestRealizeClassifications`.

**S8-MON4 evidence (MON4 increment).** The existing `host-exec`
subtest, strengthened (no product code or fault point changed). The
interruption is a SIGKILL of the whole controller unit (`systemctl kill
--signal=KILL`, which also ends the build client in the unit's cgroup)
while the monitor's read loop is consuming the client's stream:

- **Synchronisation:** after `GATE_RELEASED`, the test waits until
  `monitor.log` — written by the monitor's read loop line by line, before
  each record is processed — holds the type-105 build start of the slow
  derivation (its builder sleeps 12 s); before the kill, the journal has
  neither `CLIENT_EXIT` nor `MONITOR`.
- **Boundary at the kill (durable):** records end `… FINAL_CHECK
  ROOT_INTENT GATE GATE_RELEASED`; `monitor.log` has the build start
  without its stop (the stream was cut mid-build); no `CLIENT_EXIT`, no
  `MONITOR`, no evidence directory; unit `Result=signal`. A lost race
  (the build finishing first) would fail these assertions, not pass them.
- **Recovery:** decision `uncertain-controller-restart`; `PATH_B EVIDENCE
  TERMINAL STATE`; Path B evidence (restart flag, T1 path B) with **no
  monitor result**, no observations, no termination; `monitor.log`
  byte-identical after recovery (never completed evidence, never
  classified); `TERMINAL` = the recovery's classification (UNCERTAIN
  `controller-restart`, row 2) and evidence number; no
  `ROOTS_RELEASE_INTENT`; the input output valid and not deletable (the
  build output, if valid, not deletable); admission blocked; one `GATE`; a
  second recovery `terminal-unchanged` with `TERMINAL` unchanged.
- **Distinct from MON6:** MON4's durable boundary is before
  `CLIENT_EXIT` (monitoring active); MON6's is after `CLIENT_EXIT` and the
  final `MONITOR` record, at `exec-window-after-observation`. MON4 uses no
  fault point; MON6's is not reused.

**S8-MON6 evidence (MON6 increment).** The fault point
`exec-window-after-observation` (`hostexec.FaultWindowObservation`) is
hit inside the realization's T2–T4 loop (`observeWindow`), with `nixGate`
held exclusively: after T2, T3 and T4 have each been observed and the
observation appended (in memory), before the window decides whether all
three are established, before the bound check and before the next
interval. It lies after `exec-after-client-exit` (before the window,
before the final `MONITOR` records) and before `exec-after-window` (after
the window returns and the gate is released); only the realization
window sets it (the resolve window has none). Nothing of the window is
durable there: observations and termination reach evidence only through
the commit after `exec-after-window` and `exec-after-build-root`. It
exists only in `faultinject` builds (`faultpoint.Hit` is a no-op
otherwise; the production `strata-controller` has no `faultpoint`
symbol).

- **V** (`nixos-host-exec`, the `execprobe` driver as
  `strata-controller.service`, real Nix daemon): a real build paused at
  the fault point; the paused process is the configured one; durable
  records end `… FINAL_CHECK ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT
  MONITOR` (final `complete`), no evidence directory, the client gone
  (MON4's kill has no `CLIENT_EXIT`); SIGKILL in the window (unit result
  `signal`); no record written after it; recovery: decision
  `uncertain-controller-restart`, `PATH_B EVIDENCE TERMINAL STATE`, Path B
  evidence with `controllerRestartedBeforeEvidenceComplete`, T1 path B, no
  observations and no termination, `TERMINAL` = the recovery's
  classification (UNCERTAIN `controller-restart`, row 2) for that
  evidence number; one `GATE`; no root release; input and build outputs
  protected; admission blocked; a second recovery `terminal-unchanged`.
- **U** `TestWindowFaultPoint`: in a child process the first observation
  is partial (T4 not established); the kill comes after it and before a
  second observation or the window's return; `exec-after-client-exit`
  kills before any observation, `exec-after-window` after the complete
  second one; a window without the fault point configured is never
  killed by it; recovery as in V. Mutation-checked (the point moved
  before T4, or not set by the realization: the test fails).
  `TestWindowFaultPointInert`: without the tag, `STRATA_FAULTPOINT`
  naming the point (any action) changes neither the observations nor the
  realization.
- **Limit:** in the VM the content of the in-memory observation at the
  kill is not observable (it is never durable); the partial-observation
  case is shown at unit level. The VM shows that whatever the window
  observed before the kill was never committed and established nothing.

## 2. C: classifier

### 2.1 C1–C15 (unchanged)

`TestClassifierC1toC15`, `TestClassifierC10`, `TestClassifierRows`,
`TestClassifierProperties` (U), on `hostbuild.Classify`.

### 2.2 Production call sites (source inspection)

| # | Production call site | Paths |
|---|---|---|
| 1 | `hostexec.(*Executor).terminal` (`internal/hostexec/executor.go`) | **P1** live realization (`Realize` → `commit(j, ev, 1)`); **P2** controller shutdown during realization (same `Realize`: `kill("shutdown")`, `monitor.status = interrupted`, the same `commit` → `terminal`); **P3** startup recovery of committed evidence without `TERMINAL` (`recover.go`, `x.terminal(j, ev, n)`); **P4** startup recovery by Path B (`recover.go`, `x.commit(j, ev, n)`, `ControllerRestartedBeforeEvidenceComplete: true`) |
| 2 | the record view (`internal/buildctl/view.go`, `record`): `classification` recomputed from the committed evidence file named by `EVIDENCE` | **P5** |
| 3 | `recover-root` eligibility condition 2 (`internal/buildctl/ops.go`, `rootEligibility`) | **P6** |

- **Test-only calls** (`*_test.go`: the classifier tests; the recovery
  tests comparing with the live result) are not production paths.
- **Paths that don't call `Classify`:** the no-op path (`NOOP` evidence;
  P6's condition 2 checks it instead, C-E6 as clarified);
  admission and `BuildStatus` (`hostroots`, from the journaled `TERMINAL`
  state); resolve (`RESOLUTION`'s conclusion); "interrupted-before-build"
  (a recovery rule without evidence).

### 2.3 C-E criteria

| ID | Status | Path | Pass condition | Candidate evidence | Merge evidence required |
|---|---|---|---|---|---|
| C-E1 | **APPROVED** | P1 live | `TERMINAL{state, outcome}` = `Classify(evidence/<n>.json)` for SUCCEEDED, FAILED and UNCERTAIN live outcomes | V S1, `host-exec` (states asserted, equality not) | **V** equality assertion — supplied; **passed** (recorded checks 3, §6) |
| C-E2 | **APPROVED** | P3 recovery of committed evidence | `TERMINAL` = `Classify` of the same committed evidence = the live result | U `TestRecover` | **V** (S8-R5's test) — supplied; **passed** (recorded-checks increment, §6) |
| C-E3 | **APPROVED** | P2 shutdown | the shutdown path commits evidence (same `commit`); `TERMINAL` = `Classify` of it; `monitor.status` `interrupted` → row 3 UNCERTAIN, never SUCCEEDED | U `TestCE3ShutdownAcceptance`, `TestCE3Step0ShutdownDiagnostic`, `TestCE3CompleteBuildRootDetached`; V `host-build` "S8 C-E3 (a)", "(b)" (recorded checks 7) | **U and V** (a graceful controller stop during a build) — supplied after a production fix; **passed** (recorded checks 7, §6) |
| C-E4 | **APPROVED** | P4 Path B | `TERMINAL` = `Classify` of the Path B evidence; the documented rule (§2 row 2: the restart flag → UNCERTAIN `controller-restart` before every other row) tested over all Path B inputs | U `TestControllerRestartFlag`, `TestClassifierProperties` (random inputs), `TestRecover`; V `host-exec` | — (U property + V integration exist); recorded, **passed** (slice A: the flag rule on every sample, `TestRecover`'s `TERMINAL` = `Classify` of the committed file; §6) |
| C-E5 | **APPROVED** | P5 record view | the record's `classification` = `Classify` of the committed file = `TERMINAL` | V S1 prints both; U `TestRecordViewClassificationEqualsCommittedEvidence`, `TestRecordViewClassificationUntrustedEvidence` (recorded checks 5) | **U** equality assertion (V in C-E1's test) — supplied; **passed** (recorded checks 5, §6) |
| C-E6 | **APPROVED** (wording clarified 2026-12-21, below) | P6 recover-root eligibility | condition 2 holds only when `TERMINAL` is SUCCEEDED **and** the applicable success evidence verifies: for a realized build, the committed evidence file named by `EVIDENCE` exists, matches its recorded sha256, decodes under the supported schema and `Classify` of it is SUCCEEDED; for a no-op build, the committed no-op evidence named by `NOOP` exists, matches its recorded sha256 and passes the production no-op checks. Missing, malformed, hash-mismatched, unsupported or inconsistent evidence fails closed; a SUCCEEDED classification never overrides a FAILED or UNCERTAIN `TERMINAL` | U `TestRecoverRootManager`; U `TestRecoverRootCondition2TruthTable`, `TestRecoverRootCondition2EvidenceFailsClosed`, `TestRecoverRootCondition2Noop` (recorded checks 4); V reachable-state assertions (recorded checks 3, supporting) | unit acceptable — supplied; **passed** (recorded checks 4, §6) |
| C-E7 | **NOT APPLICABLE** (owner decision 2026-12-23; *previously* **UNASSIGNED**, owner review 2) | — | No acceptance condition. Source inspection found no seventh production call site or path; no artificial obligation is created to fill the gap. *Re-verified 2026-12-23 on the current tree: still three call sites and six paths ("C-E7 re-verification" below); reclassified the same day ("C-E7 reclassification" below).* | — | — |
| C-E8 | **APPROVED** | encode/decode | `Classify(decode(encode(e))) = Classify(e)` | U `TestClassifierProperties` | unit acceptable; recorded, **passed** (slice A: every one of 200,000 samples, row 1 included; §6) |

**C-E7 re-verification (2026-12-23).**

**What C-E7 is.** It has no requirement and no acceptance condition.

- **Source:** owner review 2 (implementation notes, "Owner review 2
  (decisions recorded; criteria revision 3)"): "C-E7 intentionally
  unassigned: source inspection found no seventh production call site;
  none is invented. The historical E1–E8 mapping is unrecoverable."
- **History:** the C-E IDs are new path-equivalence criteria, one per
  production path into `hostbuild.Classify` (§2.2). They are not a
  reconstruction of the historical E1–E8 (§0). C-E7 is the number left
  over when the paths ran out.
- **Status meaning:** "UNASSIGNED" is the owner's decision that no
  criterion exists. It is not a pending test.

**Re-verification of the decision's basis** (source inspection only; no
test or build was run):

- **Production calls of `hostbuild.Classify`** (non-test Go files,
  excluding `tools/`). Exactly three, as in §2.2:
  1. `internal/hostexec/executor.go:597` (`(*Executor).terminal`);
  2. `internal/buildctl/view.go:197` (the record view, P5);
  3. `internal/buildctl/ops.go:307` (`rootEligibility` condition 2, P6).
- **Paths into `terminal`.** Still P1–P4:
  - `commit` from `Realize` at `executor.go:530` covers P1 (live) and P2
    (shutdown: same `Realize` and `commit`);
  - `recover.go:74` covers P3 (committed `EVIDENCE` without `TERMINAL`);
  - `recover.go:114` covers P4 (Path B commit).
- **Other callers.** `tools/execprobe/main.go:182` is the test-only VM
  driver: its header says it is "not part of the strata package and not
  used by production code", and only `nix/tests/nixos/host-exec.nix`
  builds it. The rest are `_test.go` files.
- **Result:** no seventh production call site or path exists on the
  current tree, so the owner's premise still holds.

**Gap assessment:**

| Item | Classification |
|---|---|
| A C-E7 acceptance condition | none exists (owner decision); nothing to implement or test |
| Path equivalence over every production path into `Classify` | implemented and evidenced by C-E1–C-E6 (P1–P6), each passed (§6) |
| A seventh production path | not present (source re-verified 2026-12-23) |

**Status:** C-E7 stays **UNASSIGNED**. No implementation, test, criterion
or accounting change was made, and the S8 total stays **40 of 42**.

C-E7 can't become "passed" without an owner decision, because there is
nothing to pass. Possible owner decisions, none made here:

- keep it unassigned (the inventory can then never show 42 of 42);
- reclassify it, as S8-M13 was, for example "not applicable: no seventh
  path", which changes the accounting, not the evidence;
- assign it a new criterion if a seventh production path is ever added
  (for example, a new caller of `Classify`).

*[Superseded the same day by the owner's decision: C-E7 is NOT APPLICABLE
("C-E7 reclassification (2026-12-23)" below). The status above records
the re-verification as it stood before that decision.]*

**C-E7 reclassification (2026-12-23).** Documentation only; no test,
build or VM run. Owner decision, verbatim:

> No seventh production path into `hostbuild.Classify` exists in the current production source tree. C-E1–C-E6 cover all six identified production paths. C-E7 has no acceptance condition and must not be treated as a pending test or an acceptance failure.

**Classification:** C-E7 is **NOT APPLICABLE**. Until this decision it
was UNASSIGNED (owner review 2; re-verified 2026-12-23, above). What this
means, and what it does not:

- **An owner-approved classification, not a test result.** No C-E7 test
  or criterion exists, and none is invented here.
- **Not passed.** C-E7 has no acceptance condition, and it is not
  counted as passed.
- **The reason** is the absence of a seventh production path into
  `hostbuild.Classify`, as established by the source inspection above.
  It is not a failed, skipped or deferred test.
- **C-E1–C-E6 remain passed** and cover the six identified production
  paths P1–P6 (§2.2; §6).
- **Revision 9's E1–E8 mapping remains unrecoverable** (§0). This
  decision does not reconstruct it.
- **Point in time.** The classification rests on the inspection of the
  production source tree on 2026-12-23: three call sites and six paths.
  A new production caller of `hostbuild.Classify`, or a new production
  path into an existing call site, triggers a reassessment. Such a path
  needs a newly defined acceptance criterion and its own executed
  evidence before it can be counted.
- **Accounting (§6):** 40 passed, 1 excluded by design (S8-M13), 1 not
  applicable (C-E7), 0 unassigned. Each of the 42 rows is counted once,
  and the total stays **40 of 42**. S8 is not complete.

**C-E6 wording clarification (2026-12-21).** The approved wording was
"condition 2 holds iff `Classify` of the committed evidence is
SUCCEEDED". Read literally, that is false for the implementation and for
the intended policy: `rootEligibility` requires `TERMINAL` SUCCEEDED
first (so a FAILED or UNCERTAIN `TERMINAL` is refused even over evidence
that classifies SUCCEEDED), and a no-op build's condition 2 rests on its
no-op evidence, which is not classified. The criterion is a
**conjunction** of terminal success and applicable evidence success, not
a claim that the evidence classification alone decides eligibility. The
clarification changes no production behaviour and no other criterion;
the normal workflow writes `TERMINAL` = `Classify` of the evidence it
commits (C-E1, C-E2, C-E4), so the two conjuncts disagree only in
deliberately constructed defensive fixtures.

## 3. Outstanding merge requirements

The first bullet's items are neither executed nor passed; the full
per-criterion inventory is §6.

- **Approved criteria (S8-R, S8-G, C-E):** none outstanding (C-E3, U and V: done, passed, recorded checks 7, after a production fix). (C-E2's recorded check and S8-G2's: done, passed, recorded-checks increment; C-E1's equality: done, passed, recorded checks 3; C-E5's U equality: done, passed, recorded checks 5.)
- **Approved criteria (S8-BOOT, §1.4 "Evidence status"):** supplied and
  passed (`nixos-host-boot`, BOOT increment). A graceful reboot during a
  build (U-BOOT1) was not tested; if tested, it asserts U-BOOT1's safety
  invariant only.
- **Approved criteria (S8-MON, §1.5 "Evidence status"):** no S8-MON VM
  test outstanding: S8-MON3, S8-MON4, S8-MON6, S8-MON9, S8-MON12 supplied
  and passed (§1.5); S8-MON2's recorded check (U and V) done, passed,
  recorded checks 6. S8-MON1 passed (U and V, recorded checks 8; criterion reworded by owner decision Option A).
- **Unit acceptable** (the VM suite exercises the surrounding path): pure
  classifier inputs; (C-E6: passed, recorded checks 4; C-E8, S8-MON5, MON10: passed, slice A; S8-G3:
  passed, G3 increment; MON7, MON8, MON11: passed, recorded-checks
  increment);
  lock and state-machine tests; evidence-field mutations.
- **Outside S8/C:** physical power-loss durability (P-hardware); hv-02
  validation (5b-8c).

## 4. S5: accepted 2026-12-23 (withheld until then)

**Q3 — decided (owner, 2026-12-23).** The owner approved a tiered
replacement matrix for S5 (daemon-effective configuration attestation).
**S5 stays WITHHELD** until every mandatory row has its evidence on the
current tree and the four negative controls below are done and reviewed;
the decision resolves Q3, not S5. The S8 count is unchanged (39 of 42).
*Updated 2026-12-23:* that is now the case, with the owner decision on R2
criterion 6. **S5 is ACCEPTED** ("Owner decision on R2 criterion 6, and
S5 acceptance (2026-12-23)" below). The S8 count is now **40 of 42**
(§6, "S8 accounting decision (2026-12-23)").

- **Superseded:** the "13-case matrix" of the revision 9 §10 list. That
  list is **unrecoverable** (revision 9 was never committed; implementation
  notes, "5b-8b campaign (part 1)") and is no longer required. S5's
  procedure "13-case matrix and §10 tests with the Go producer" now reads
  "the 28-row S5 traceability matrix below, with the Go producer".
- **The matrix has 28 rows, not 13:** VR §6's 13 result rows (V01–V13);
  VR's 4 separately numbered cases (N05, N07, N10, N13; VR §6 "Not covered
  here" and VR §12), which are **not** VR §6 table rows 5, 7, 10, 13; and
  the 11 test groups of addendum §10.5 "Tests [I]" (A01–A11). ("VR" is
  [host-build-preimplementation-verification.md](host-build-preimplementation-verification.md).)
- **26 mandatory, 2 supporting.** Overlapping rows are kept, not merged
  (column "Overlaps").
- **Gate level: VM.** Rows involving systemd, daemon identity, permissions,
  files or the real daemon need VM evidence (level "V"). Pure parser and
  policy rows may use unit evidence where mapped here (level "U"); the VM
  gate does not require every parser assertion to be repeated in a VM.
- **Evidence status** is in the notes ("S8 Q3 decision: S5 matrix"). The
  `nixos-nix-attest` run of 2026-12-14 (12/12) was on an **earlier tree**
  and is not current-tree evidence (R1). *Updated 2026-12-23:* R1 is done;
  a current-tree run passed (12/12; "R1 result (2026-12-23)" below).

#### S5 traceability matrix (approved)

| ID | Source (original wording) | Tier | Pass condition | Level | Overlaps |
|---|---|---|---|---|---|
| V01 | VR §6 row "Boot" (`config.json` root:strata-controller 0640; `invocationId` = unit `InvocationID`) | mandatory | at daemon start a complete attestation is published root:`strata-controller` 0640 in a 0750 directory, bound to the running invocation and main PID; the reader accepts | V | A06 |
| V02 | VR §6 row "Missing executable" (`ExecStartPre … status=203, ignore_errors=yes`; daemon active) | **supporting** | not applicable as a mandatory case: the NixOS module supplies a store-path executable; producer-failure safety is V03's | — | V03 |
| V03 | VR §6 row "Producer exits 1" (no file; daemon active; refuse) | mandatory | a producer failure publishes nothing, the daemon keeps running, the reader refuses ("no attestation") | V | V05, A01 |
| V04 | VR §6 row "Producer SIGKILLed after writing the temporary file" (root 0600 temporary file left; refuse) | mandatory | a leftover temporary file is never accepted and is safely removed (at the next start or invalidation); a real producer kill is additional (O3); no test-only production fault point without separate approval | V | V09 |
| V05 | VR §6 row "Producer writes nothing (`noop`)" (refuse) | **supporting** | duplicate of V03 | — | V03 |
| V06 | VR §6 row "Stale file from the previous instance restored" (instance mismatch; refuse) | mandatory | a valid document from an earlier invocation is refused | V | A06, N07 |
| V07 | VR §6 row "`systemctl stop nix-daemon.service`" (`ExecStopPost` removed the file) | mandatory | stopping the daemon removes the attestation and the reader refuses; a restart publishes for the new invocation | V | — |
| V08 | VR §6 row "Include changed without restart" (prototype verdict "detectable") | mandatory | after a source change without a daemon restart the attestation still identifies the same running invocation; the published document stays **byte-identical** and does not claim the changed configuration was loaded; after a restart a new attestation identifies the new invocation and updated source metadata. (The prototype's "detectable" meant only that a `stat` could see the change; the reader deliberately doesn't re-inspect sources, §10.5.) | V | A04 |
| V09 | VR §6 row "Publication race" (5,000 reads, 20,000 replacements; never partial) | mandatory | a partial or torn document is **refused, never accepted**; Go-producer concurrency in a VM is additional (O1); the prototype result is not Go-producer evidence | U (+ source) | V04, N10 |
| V10 | VR §6 row "Secret canary" (absent from attestation and journal) | mandatory | the planted secret is absent from the attestation, the journal and the reader's output | V | A11 |
| V11 | VR §6 row "Client vs daemon view" (the client view is not daemon evidence) | mandatory | the controller's own `nix config show` lacks the root-only setting; only the attestation is used | V | A01 |
| V12 | VR §6 row "Controller tries `set-environment`, `restart nix-daemon`, `set-property`, write `nix.conf`, write the attestation" (refused) | mandatory | each of the five attempts fails | V | V13 |
| V13 | VR §6 row "Other user reads the attestation" (`Permission denied`) | mandatory | a user other than root and the controller group can't read it | V | V12 |
| N05 | VR case 5 "malformed include parse failure" | mandatory | a malformed include (syntax error, two paths, loop) makes the attestation incomplete; nothing is published | U | A02 |
| N07 | VR case 7 "daemon restart during the controller's read" | mandatory | **sequential**: a document whose invocation no longer matches the running daemon (restart between the file read and the identity check, or a restored old file) is refused; a genuinely concurrent restart/read race is additional (O2) and is not covered by the sequential evidence | U + V | V06 |
| N10 | VR case 10 "malformed/unknown-field/symlink documents" | mandatory | a truncated document, trailing data, an unknown field, another schema, a symbolic link, wrong mode or owner, oversize, or a directory is refused | U (malformed, unknown field) + V (symlink, mode) | V09 |
| N13 | VR case 13 "a daemon restart mid-build classified UNCERTAIN" | mandatory | a daemon restart during a build gives `TERMINAL` UNCERTAIN `daemon-restarted` (row 4), `daemonInvocation` before ≠ after; admission blocked | V | (supports S8-R8; not credited to it) |
| A01 | §10.5 "client view differing from the daemon's (root-only include; `NIX_CONFIG` in the daemon environment → refused)" | mandatory | as V11; and `NIX_CONFIG` in the daemon environment → nothing published, reader refuses | V | V11, V03 |
| A02 | §10.5 "includes (`include`, `!include`, relative, missing optional, missing mandatory, unreadable)" | mandatory | valid and relative includes tracked; a missing optional include recorded missing; a missing mandatory or unreadable include → incomplete | U | N05 |
| A03 | §10.5 "precedence (`nix.conf` overridden by a user file; `extra-` appending; `--option` in `ExecStart` → refused)" | mandatory | user-file candidates (present or missing) tracked as sources; derived values are the daemon binary's own resolution with the daemon's environment; `--option` in `ExecStart` refused | U | A04 |
| A04 | §10.5 "a source changed after daemon start (`ctime` > start → incomplete) and a candidate created or deleted after start (ancestor `ctime` → incomplete)" | mandatory | both → incomplete | U | V08 |
| A05 | §10.5 "a symbolic link in a chain replaced" | mandatory | → incomplete | U | — |
| A06 | §10.5 "stale or mismatched `InvocationID`, `MainPID` or start identity → refused" | mandatory | refused | U + V | V01, V06 |
| A07 | §10.5 "an unknown environment variable → incomplete" | mandatory | → incomplete | U | A01 |
| A08 | §10.5 "`use-cgroups` false accepted, true refused, missing refused, step 6 `false` with the daemon in a `nix-daemon` child cgroup refused" | mandatory | as stated | U + V (`true`) | — |
| A09 | §10.5 "a non-default `store` setting → refused" | mandatory | refused | U | — |
| A10 | §10.5 "`nix store info` reporting trusted → refused" | mandatory | refused | U | — |
| A11 | §10.5 "a planted secret never in the attestation, journal, API or logs" | mandatory | absent from the attestation, the journal and the reader's output; API and controller logs are additional (O5) | V | V10 |

#### Closure campaign (not started at the Q3 decision; complete 2026-12-23)

| Item | Status |
|---|---|
| R1 — rerun `nixos-nix-attest` on the current tree | required; **done 2026-12-23: PASS** (R1 result below) |
| R2 — VM: the controller's `systemctl set-environment`, `set-property` and a write to `nix.conf` are refused (V12) | required; **done 2026-12-23: PASS** (R2 result below); *updated 2026-12-23:* **provisional**, Varlink negative control unresolved (R2 follow-up below); *updated 2026-12-23 (disposition):* **provisional, owner decision required**: no narrowly grantable Varlink control exists (R2 disposition below); *owner decision 2026-12-23:* **PASS** on V12's five attempts; criterion 6 recorded as not safely testable, not passed (below) |
| R3 — VM: V08's byte-identity before restart and the new invocation and source metadata after | required; **done 2026-12-23: PASS** (R3–R5 results below) |
| R4 — verify A03 precedence and A08 child-cgroup coverage; add missing unit tests if absent | required (A08 verified covered at unit level, notes; A03's present-user-file and `extra-` cases not found); **done 2026-12-23: PASS** (R3–R5 results below) |
| R5 — the four negative controls (below) | required; **done 2026-12-23: PASS** (R3–R5 results below) |
| R6 — case-by-case mapping in this proposal and the notes | documentation decision (this matrix; notes "S8 Q3 decision: S5 matrix") |
| O1 — Go-producer publication concurrency in a VM | additional |
| O2 — concurrent daemon restart racing a read | additional |
| O3 — a real producer kill during publication | additional |
| O4 — a VM test for the missing executable | additional |
| O5 — API and controller-log secret checks | additional |

**R1 result (2026-12-23).** The current-tree `nixos-nix-attest` VM test
**passed**. This is VM evidence only and does not, on its own, satisfy any
row's other outstanding items.

- **Command:** `nix build --print-build-logs --no-link
  "path:$PWD#checks.x86_64-linux.nixos-nix-attest"`.
- **Source:** `path:$PWD`, which includes the working tree's modified and
  untracked files (HEAD `3dd0279` plus uncommitted changes).
- **Test derivation:**
  `/nix/store/scfghqcrhlzfnfq0yh0kcm0jf9r8fqzf-vm-test-run-strata-nix-attest.drv`.
- **Executed, not cached:** the dry-run closure did not contain the test
  derivation, so it was built and executed. 23 derivations were built,
  including the test run, the VM, the system closure and the units.
- **Package reuse:** the `strata` package was reused from the store
  (`/nix/store/mp3296…-strata-0.1.0-dev`). It was reportedly built earlier,
  during MON1, from the same Go sources. That is package reuse, not
  VM-test caching.
- **Execution window:** 2026-12-23 10:41:07–10:41:34 UTC.
- **Subtests:** 12 passed, 0 failed, 0 skipped or unreached.
- **What ran:** the Go producer, through the `nix-daemon` unit's
  `ExecStartPost` (publication) and `ExecStopPost` (invalidation), and the
  production reader.
- **Reader environment:** the reader ran in a `systemd-run` transient unit
  with the controller's sandbox properties and identity. It did **not** run
  inside `strata-controller.service`.
- **Evaluated configuration:** the controller unit had `KillMode=mixed`.
- **Not exercised:** no build or root registration occurred in this suite.
- **Original log:** the local run log was `/tmp/r1/vm.log` on the
  development machine. It is a temporary file, not committed and not
  portable evidence.

**Row mapping and limitations:**

- V09, N05, A02–A05, A07 and A09 remain unit-mapped.
- N13 is covered by `nixos-host-exec`.
- A10's refusal is unit-level only; this run shows only the positive
  `trusted: false` path.
- **V08 is not satisfied.** The run did not establish:
  - a byte-identical attestation across a configuration edit without a
    restart;
  - that no claim is made about the changed configuration;
  - updated invocation and source metadata after the restart.

  R3 remains outstanding.
- A08 is covered by the existing unit-level false-value/child-cgroup test
  plus this run's `use-cgroups = true` case. R4 is limited to A03.

**Campaign status after R1:**

- R2, R3, R4 and R5 remain outstanding.
- The R6 mapping remains complete.
- **S5 stays WITHHELD**, and the count stays at **39 of 42**.

Per-row detail: implementation notes, "S8 Q3 decision: S5 matrix", "R1
result (2026-12-23)".

**R2 result (2026-12-23).** Campaign item R2 **passed**. Test code changed
(`nix/tests/nixos/nix-attest.nix`: 8 new subtests "S5 R2 …" after R1's 12,
unchanged); no production code or module changed.

- **Context:** a VM-only runtime drop-in adds a probe as `ExecStartPre=`
  of the real `strata-controller.service`. It runs with the unit's
  identity, credentials, sandbox, seccomp filter and cgroup. The probe is
  **not** the controller executable, which has no code for these
  operations. Equivalence is checked in the VM:
  - the effective unit equals production except `ExecStartPre`, its
    drop-in path and runtime fields;
  - the probe's UID, GID, groups, capabilities (all 0), `NoNewPrivs` and
    seccomp equal the controller process's;
  - its mount table equals the controller process's.
- **Refused attempts and their boundaries:**
  - **`set-environment`** (`systemctl`, raw `SetEnvironment` and
    `import-environment`), `daemon-reload`, **`set-property`**
    (`--runtime`, persistent and raw `SetUnitProperties`) and
    `restart nix-daemon`: systemd's own authorization. A root bus monitor
    shows each call reaching systemd, and systemd answering `AccessDenied`
    after its polkit query found no polkit.
  - **Writes to `nix.conf`:** appending to it, to its store target or to
    the included file is refused by ownership and mode (`Permission
    denied`; the controller isn't the owner and has no capabilities).
    Creating a file in `/etc/nix` or replacing the link is refused by
    `ProtectSystem=strict` (`Read-only file system`); `/etc` is read-only
    in the unit only.
  - **Alternate paths:**
    - `sudo` is refused by `NoNewPrivileges`;
    - drop-ins under `/run/systemd` are refused by ownership, because
      `ProtectSystem=strict` leaves `/run` writable;
    - drop-ins under `/etc/systemd` are refused by the read-only mount;
    - the daemon's `pids.max` is refused by `ProtectControlGroups`;
    - the attestation write is refused by mode 0640.
- **State verified unchanged:**
  - the service manager's environment;
  - the daemon's invocation, environment, unit properties, unit text,
    drop-in directories and `pids.max`;
  - `nix.conf` (link, store target, SHA-256 and metadata), `/etc/nix` and
    the included file;
  - the attestation.

  After a daemon restart, the new invocation has no `NIX_CONFIG`, keeps
  its properties, and its attestation is accepted with the same settings
  and sources.
- **The attempts are valid and meaningful:** the same `set-environment`
  and `set-property` commands, run as root, take effect (the producer then
  refuses `NIX_CONFIG`; `TasksMax` and `pids.max` change) and are reverted.
- **Negative controls** (scratch copies, test-only, none kept), each caught
  in its own subtest for its own reason:

  | Control | Test-only weakening | Caught by |
  |---|---|---|
  | NC-A | enables polkit and **adds a rule granting** the controller `set-environment`; this removes the protection by making the operation authorized | (a): manager environment changed |
  | NC-B | enables polkit and **adds a rule granting** the controller `set-property` on `nix-daemon.service` only; this removes the protection by making that operation authorized | (b): `TasksMax=4242`, a `system.control` drop-in |
  | NC-C1 | the ownership layer: `nix.conf` a real 0666 file | (c): `Read-only file system`, not `Permission denied` |
  | NC-C2 | the sandbox layer: `ProtectSystem=true` | (c): `/etc` writable in the unit |
  | NC-C3 | both layers | (c): `nix.conf` changed (byte-identity) |

  *Corrected 2026-12-23:* this column was headed "What it removes", and
  NC-A and NC-B read as if a polkit rule were removed. Neither removes a
  rule: each enables polkit and adds a narrowly scoped granting rule.

- **Final run:** `nix build --print-build-logs --no-link
  "path:$PWD#checks.x86_64-linux.nixos-nix-attest"`, test derivation
  `/nix/store/fjbxdrq29gxbyqdvlfaq2vncd1q0rmrj-vm-test-run-strata-nix-attest.drv`.
  It was **executed**, not cached, at 2026-12-23 11:13:41–11:14:10 UTC:
  exit 0, 20 of 20 subtests (R1's 12 and R2's 8), 0 failed. The `strata`
  package was reused from the store (`mp3296…`). Original local logs are in
  `/tmp/r2/` (not committed, not portable).

**Rows:** V12 is satisfied: all five of its attempts failed in the
controller unit's own context, at level V. Root's refused `NIX_CONFIG` in
(e) only illustrates V03/A01; it is not counted toward them.

**Limitations:**

- VM evidence only, without polkit; NC-B shows that with polkit present
  and no rule, systemd still refuses.
- `/run` is writable under `ProtectSystem=strict`, so drop-ins there
  depend on ownership alone.
- The agent API was inspected statically only. It has no host or Nix
  operations.

**Campaign status after R2:**

- R3, R4 and R5 remain outstanding.
- **S5 stays WITHHELD**, and the count stays at **39 of 42**.

Detail: implementation notes, "S8 Q3 decision: S5 matrix", "R2 result
(2026-12-23)".

**R2 follow-up (2026-12-23): Varlink, polkit-query logging and wording.**
Only test code changed (`nix/tests/nixos/nix-attest.nix`).

- **Authorization model** (systemd 262, `src/shared/bus-polkit.c`):
  - a caller with UID 0 is allowed without asking polkit;
  - otherwise systemd asks polkit over D-Bus (`CheckAuthorization`);
  - "unknown service" counts as polkit absent, and absent means deny.

  Three cases were exercised:

  | Case | Where | Result |
  |---|---|---|
  | **polkit unavailable** | baseline: not enabled, no activation file | denied |
  | **polkit active, no granting rule** | NC-A's and NC-B's other attempts | denied ("interactive authentication") |
  | **polkit active, granting rule** | NC-A's `set-environment`, NC-B's `set-property` | allowed and detected |

  A denying rule was not tested.
- **Varlink** (`/run/systemd/io.systemd.Manager`, `io.systemd.Unit.SetProperties`):
  - In systemd 262 this method can change only `Markers`.
  - It is authorized as `manage-units` with **no details**: no unit and
    no verb.
  - `TasksMax` is rejected as `org.varlink.service.InvalidParameter`
    before authorization, for any caller, root included.
- **Varlink results** (subtest (b)):
  - The socket and method are reachable from the controller's unit.
  - The valid request
    `{"name":"nix-daemon.service","runtime":true,"properties":{"Markers":["needs-restart"]}}`
    is refused with **`org.varlink.service.PermissionDenied`**.
  - systemd's matching polkit query (`manage-units`, no details, subject a
    `unix-process` pidfd) got `ServiceUnknown`.
  - The unit's `Markers` and every drop-in directory are unchanged.
- **Varlink validity** (subtest (e), as root): the same `Markers` request
  takes effect (`needs-restart`) and is cleared. Root's `TasksMax` request
  gets the same `InvalidParameter`.
- **Varlink negative control: unresolved.** NC-B's narrow rule does not
  match a query without details, so under NC-B the Varlink request is
  still refused (`io.systemd.InteractiveAuthenticationRequired`).
  Granting it would need a rule for all of the controller's detail-less
  `manage-units` queries (any unit, `StartTransient`, job operations),
  which is broader than the operation and unit. No such control was
  built.
- **Logging:** systemd's `CheckAuthorization` queries are now captured
  (9 per run). Each D-Bus refusal is linked to its own query through the
  query's subject name, and to the reply through `reply_cookie`. In the
  baseline every query got `ServiceUnknown`. The Varlink query is linked
  by its unique subject type and action, not by a name. The replies' own
  authorization result (payload) isn't printed.
- **Runs:**
  - Final: `/nix/store/0d4fwbvcns0i6zjir84ahyh5psjqdccr-vm-test-run-strata-nix-attest.drv`,
    **executed** 2026-12-23 11:43:05–11:43:36 UTC: exit 0, 20 of 20.
    The `strata` package was reused.
  - Negative controls against the same test, 11:44:13–11:46:43 UTC: each
    executed and failed (exit 1) in its own subtest for its own reason.

**Campaign status after the R2 follow-up:**

- **R2 is provisional.** Its only open item is a Varlink negative control,
  which can't be built narrowly.
- R3, R4 and R5 remain outstanding.
- **S5 stays WITHHELD**; the count stays at **39 of 42**.

Detail: implementation notes, "R2 follow-up (2026-12-23)".

**R3, R4 and R5 results (2026-12-23).** Test code only
(`nix/tests/nixos/nix-attest.nix`, `internal/nixattest/nixattest_test.go`).
No production code or configuration changed.

- **R3 (V08), VM**, subtest "S5 R3 (V08): a source change without a
  restart leaves the document byte-identical; a restart attests the new
  invocation and source metadata". It replaces the earlier
  acceptance-only subtest. It proves:
  - **the change is real and observed:** a line
    `extra-experimental-features = ca-derivations` is appended to
    `/etc/nix/secret.conf` (an `!include` of `nix.conf`). Its size and
    `ctime` change, and the new `ctime` is later than the daemon's start;
  - **no restart:** the `InvocationID` and `MainPID` are unchanged;
  - **byte identity:** the document's SHA-256 and inode are unchanged,
    before and after the reader runs;
  - **no claim of the change:** the document's metadata for the source is
    still the old `stat` (it equals the pre-change metadata and differs
    from the current one), and the new setting is absent from its derived
    values. The reader accepts it for the **same** invocation, because it
    deliberately doesn't re-inspect sources (§10.5);
  - **after a restart:** a new `InvocationID`, matching systemd, with the
    unit's `MainPID`, a later start, and a different SHA-256. The
    source's metadata equals the file's current `stat` (dev, inode, size,
    `mtime` and `ctime` in ns), and the setting is now derived. The reader
    accepts the new invocation;
  - the change is then reverted and the settings return to the original
    ones.
- **R4 (A03).** The pinned Nix 2.35.6 source (`libstore/globals.cc:111-136`,
  `libutil/configuration.cc:27-42`, `175-197`) applies `nix.conf`, then the
  user files in reverse candidate order (`/etc/xdg/nix/nix.conf`, then
  `~/.config/nix/nix.conf` last). A later plain setting **replaces** the
  value, and `extra-X` **appends** to the current value. This matches the
  criterion; there is no discrepancy.
  - **Unit (row level U):** `TestProduceUserFiles`. The user files are
    tracked absent and present, in Nix's order, with their metadata. The
    derived values are exactly the daemon binary's `nix config show`
    output, run with the daemon's exact environment. A case where the
    files say otherwise but the binary reports the defaults shows the
    producer doesn't merge settings itself. A present user file changed
    after the daemon's start is incomplete.
  - **VM (additional):** subtest "S5 R4 (A03): …", with the real daemon
    and real files. The user files are absent, then:
    - root's file `trusted-users = a03-override` plus
      `extra-experimental-features = ca-derivations` gives
      `trustedUsers` `[a03-override]` (`nix.conf`'s `root` is replaced)
      and the experimental features with `ca-derivations` appended;
    - an XDG file `extra-trusted-users = a03-xdg` with root's override
      still gives `[a03-override]`, because root's file is applied last;
    - `extra-` in both user files gives `[a03-extra, a03-xdg, root]`,
      appended to `nix.conf`'s value;
    - removing both files restores `nix.conf`'s values.

    At each step the document's values equal an independent run of the
    daemon's binary with the daemon's environment (as root), and the
    reader accepts the document. The names `a03-*` are not real users, so
    nothing was granted.
- **R5, the four negative controls**, each a single mutation in an
  isolated copy of the tree:

  | # | Regression (§4) | Mutation (one line, in a copy) | Unit result | VM result |
  |---|---|---|---|---|
  | 1 | the reader ignores `InvocationID` | `reader.go` `Read`: `props.InvocationID = doc.InvocationID` before `IdentityMatches` (reader only; the producer's check is untouched) | **caught**: `TestReaderRefuses` "stale invocation (daemon restarted)" and "invocation ID missing" (`err = <nil>`); `TestN19Identity` "stale after restart" (reason not "another nix-daemon invocation") | **caught**: "tampering…" fails at `refused("another nix-daemon invocation")`; the reason was "attested MainPID differs from the unit's MainPID" |
  | 2 | the reader opens without `O_NOFOLLOW` | `reader.go` `readFile`: `O_NOFOLLOW` removed from the open flags | **caught**: `TestReaderFileChecks` "symbolic link" (`err = <nil>`) | **caught**: "tampering…" fails at `refused("opening the attestation")`; the link was **accepted** |
  | 3 | the producer accepts an unknown environment variable | `context.go` `CheckEnv`: `if !allowed[n]` → `if false && !allowed[n]` | **caught**: `TestProduceIncomplete` "unknown variable" (`err = <nil>`); `TestProduceAccepted` (`NOTIFY_SOCKET` accepted) | not run: A07 is a unit-level row, and the VM has no unknown-variable case |
  | 4 | the reader accepts `use-cgroups = true` | `nixconfig.go` `CheckSettings`: `if s.UseCgroups` → `if false && s.UseCgroups` | **caught**: `TestReaderRefuses` "use-cgroups true" (`err = <nil>`); `TestDeriveAndCheckSettings` "use-cgroups true" (no violation) | **caught**: "use-cgroups = true…" fails at `refused("use-cgroups is true")`; the reason was "daemon is not in its service cgroup (use-cgroups?)" |

  - Every mutated copy compiled and passed `go vet`. No unrelated test
    failed: only the tests named above failed.
  - The VM copies also set `doCheck = false` in `nix/packages/strata.nix`,
    the precedent of earlier campaigns. Otherwise the package's own unit
    tests stop the build before the VM runs. This has no runtime effect.
  - In the VM, controls 1 and 4 were **still refused**, by another check
    (`MainPID`; cgroup placement). They count as caught because the
    tests pin the refusal reason. This also shows the defence in depth:
    each regression alone doesn't make the reader accept.
  - The unit controls were rerun after the test file's final formatting
    (`gofumpt`, layout only), with the same results. The working tree
    never carried a mutation; the copies were made with `tar` excluding
    `.git`.

- **Runs** (all 2026-12-23, `path:` flakes):

  | Run | Source | Derivation | Window (UTC) | Result |
  |---|---|---|---|---|
  | positive (development) | working tree | `k8i7ddd1kcqmgydaf9dy10yxjfz01l15` | 14:30:46–14:33:39 | **executed**, exit 0, 21/21 |
  | control 1 (VM) | copy `/tmp/r345/mutv-1` | `20b4c3cb10b3p43s8zz5dzp4m8chjjb2` | 14:34:38–14:35:07 | executed, exit 1 at the intended assertion |
  | control 2 (VM) | copy `/tmp/r345/mutv-2` | `m1l2b00nnhqvk3p67hwsbp3lrj6lv0zx` | 14:35:13–14:35:40 | executed, exit 1 at the intended assertion |
  | control 4 (VM) | copy `/tmp/r345/mutv-4` | `8kvgk3wxki14j9cf7lyf1yi5ina9vhbq` | 14:35:46–14:36:23 | executed, exit 1 at the intended assertion |

  Derivations are `/nix/store/<hash>-vm-test-run-strata-nix-attest.drv`.
  Each control's dry run listed its test derivation and a rebuilt
  `strata` package, so none was a cache hit. The final positive run on the
  documented tree is reported with the campaign's final validation, not
  here (documentation edits change the test derivation).

  The Go checks after the change (`go clean -testcache && make fmt-check
  lint test`) exited 0: 35 package runs `ok`, none cached, none failed.

**Campaign status after R3–R5:**

- R1 passed. **R2 is provisional**: its Varlink negative control is
  unresolved.
- R3, R4 and R5 **passed**.
- The matrix's mandatory rows now all have their required evidence,
  except that V12's R2 entry is provisional.
- **S5 stays WITHHELD**, pending R2's open item and the owner's review.
  The count stays at **39 of 42**.

Detail: implementation notes, "R3, R4 and R5 results (2026-12-23)".

**R2 disposition and S5 acceptance review (2026-12-23).** Test code only
(`nix/tests/nixos/nix-attest.nix`). No production code or configuration
changed. Historical R2 entries above are kept as they were written.

**The R2 criterion.** The authoritative R2 requirement is the campaign row
("the controller's `systemctl set-environment`, `set-property` and a write
to `nix.conf` are refused (V12)") and V12's pass condition ("each of the
five attempts fails"). Neither mentions Varlink. "Criterion 6" ("the
Varlink negative control demonstrates a real property change under its
narrowly scoped granting rule, or the report explicitly identifies why
this cannot be safely demonstrated and leaves the criterion unresolved")
was added by the owner's R2 follow-up task. It requires a Varlink
operation that **changes** a property under the **same narrow** grant as
NC-B; its own fallback is to leave it unresolved. **Ambiguity for the
owner:** whether criterion 6 is a mandatory part of R2/V12 acceptance, or
an investigation criterion of the follow-up whose "unresolved" outcome
doesn't block R2.

**Evidence, by kind** (VM, this task's runs unless noted):

- **Baseline D-Bus denial:** `SetEnvironment`, `SetUnitProperties`,
  `RestartUnit` and `Reload` from the controller's unit: `AccessDenied`;
  the daemon's environment and properties unchanged (R2 (a), (b)).
- **Baseline file-system denial:** `nix.conf` and its include, the
  control drop-ins and `pids.max`: refused (read-only, permissions); the
  configuration byte-identical (R2 (b), (c)).
- **Baseline Varlink denial:** the valid `SetProperties` request
  (`Markers: [needs-restart]`): `org.varlink.service.PermissionDenied`;
  markers unchanged. Root's identical request takes effect (validity).
- **`TasksMax` over Varlink:** `InvalidParameter`, for root too. Rejected
  before authorization, so **not** authorization evidence.
- **NC-A and NC-B** (each enables polkit and **adds a granting rule**):
  the granted D-Bus operation succeeds and the test fails where intended
  (NC-A in (a), NC-B in (b)); everything not granted is challenged.
- **NC-C1–C3** (file-system weakenings): caught in (c) (R2 result, R2
  follow-up; not rerun here).
- **Varlink negative control: unresolved** (below).

**Varlink investigation** (systemd 262 source
`/nix/store/hgvj3r5rf0hxx242vx92z8p6a0bzr3zf-source`, and runtime):

  | Method (socket `/run/systemd/io.systemd.Manager`) | Source (systemd 262) | Request | polkit action and details | Controller, baseline | Under NC-B | Root | Narrow NC-B grant? |
  |---|---|---|---|---|---|---|---|
  | `io.systemd.Unit.SetProperties` | `src/core/varlink-unit.c:1857-1908` | `name`, `runtime`, `properties` (only `Markers`, `:1840-1855`) | `manage-units`, **no details** | `PermissionDenied`; markers unchanged | `InteractiveAuthenticationRequired` (polkit: challenge) | `Markers` set and cleared | **no**: no unit or verb to match |
  | `io.systemd.Manager.EnqueueMarkedJobs` | `src/core/varlink-manager.c:329-` | none (`more`) | `manage-units`, **no details** | `PermissionDenied` | `InteractiveAuthenticationRequired` (challenge) | succeeds, nothing marked | no; and it restarts or reloads every marked unit |
  | `io.systemd.Manager.Reload` | `src/core/varlink-manager.c:246-288` | none | `reload-daemon`, no details | `PermissionDenied` | `InteractiveAuthenticationRequired` (challenge) | succeeds | not a unit-property operation |
  | `io.systemd.Manager.Reexecute` | `src/core/varlink-manager.c:290-327` | none | `reload-daemon`, no details | not run (disruptive) | not run | not run | not a unit-property operation |
  | `io.systemd.Job.ClearAll` | `src/core/varlink-job.c:222-245` | none | `manage-units`, verb `clear-jobs`, no unit | `PermissionDenied` | `InteractiveAuthenticationRequired` (challenge) | not run | not a unit-property operation; affects every job |
  | `io.systemd.Job.Cancel` | `src/core/varlink-job.c:179-220` | `id` of an existing job (checked before polkit) | `manage-units`, unit + verb `cancel` | not run (needs a pending job) | — | — | grantable per unit, but it cancels a job, not a property change |
  | `io.systemd.Unit.StartTransient` | `src/core/varlink-unit.c:1632-` | a transient unit's full context | `manage-units`, the new unit + verb `start` | not run | — | — | creates a new unit; outside R2's scope (transient units, "Not exercised") |
  | `PowerOff`, `Reboot`, `Halt`, `KExec`, `SoftReboot` | `src/core/varlink-manager.c:422-487` | none (`SoftReboot`: `root`) | none: `varlink_check_privileged_peer` (root only) | not run (disruptive) | — | — | no polkit path at all |

  The bound method list is `src/core/varlink.c:428-446`. There is no
  Varlink `SetEnvironment`, no unit start, stop or restart, and no other
  property setter.

- Only `SetProperties` changes a unit property, and only `Markers`.
- Its polkit query has no details, the same as `EnqueueMarkedJobs`'s.
  polkit therefore can't tell the two apart (same action, same subject,
  no details), so **no rule can grant one without the other**.
- A rule that grants them lets the controller mark **any** unit and then
  restart or reload every marked unit (for example `nix-daemon`, `sshd`
  or the agent). That is far beyond NC-B's scope (`set-property` on
  `nix-daemon.service`) and is not permitted.
- **No valid, meaningful and narrowly grantable Varlink control exists in
  systemd 262.** Criterion 6 can't be demonstrated without broadening
  authorization.

**polkit decisions, observed directly.** The test now decodes polkit's
`CheckAuthorization` reply `(bba{ss})` (is_authorized, is_challenge;
systemd `bus-polkit.c:161-176`). Each query is linked to its reply by
`reply_cookie`, and to its D-Bus operation by the subject's bus name. The
decoding is observational: a monitor gap can't fail the test.

| Run | D-Bus queries | Varlink queries (subject `unix-process`, uid 997) |
|---|---|---|
| baseline | all 9: error `ServiceUnknown` (no polkit) | all 4: error `ServiceUnknown` |
| NC-A | `set-environment` ×3: **authorized**; `reload-daemon`, `set-property` ×3, `restart`: **challenge** | all 4: **challenge** |
| NC-B | `set-property` on `nix-daemon.service` ×3: **authorized**; `set-environment` ×3, `reload-daemon`, `restart`: **challenge** | all 4: **challenge** |

- **Observed:** each reply's result. That includes the challenge for
  every detail-less `manage-units` query under NC-B, which covers the
  `SetProperties` request.
- **Not distinguishable:** the Varlink subject carries a pidfd and a uid
  but no pid. So the two detail-less `manage-units` queries
  (`SetProperties`, `EnqueueMarkedJobs`) can't be told apart. Both were
  challenged, so each request's decision is still observed.
- **Earlier runs** (R2 result, R2 follow-up) recorded only the reply
  type; their decisions remain inferred, as stated there.

**Runs** (2026-12-23, `path:` flakes; derivations
`/nix/store/<hash>-vm-test-run-strata-nix-attest.drv`):

| Run | Derivation | Window (UTC) | Result |
|---|---|---|---|
| positive, development | `83ss2shdcnb7mxnj2vb437frxakiypqs` | 15:03:18–15:03:52 | executed; exit 1, a test-fixture error: a comparison after a root `Reload` saw `/run/systemd`'s own timestamp change. Fixed by moving the root calls before the snapshot. Not counted |
| positive | `6cndbid06b5m4ymsx0jnll98y2pqf0jz` | 15:04:19–15:04:53 | **executed**, exit 0, 21/21 |
| NC-A (copy) | `mcr9qi7h2n0cbw9jmijblb41hq4ik462` | 15:05:05–15:05:39 | executed, exit 1 in R2 (a): managerEnv changed |
| NC-B (copy) | `wns0clakgxp5y160pi4v1yjzc718jz0v` | 15:05:45–15:06:18 | executed, exit 1 in R2 (b): daemonProps changed; Varlink still refused |

**R2 classification: B. PROVISIONAL, OWNER DECISION REQUIRED.**

- The implementation and the baseline denials are sound: V12's five
  attempts are refused, and the Varlink path is refused too.
- Criterion 6 can't be tested without broadening authorization. Whether
  it is part of R2's acceptance is ambiguous.
- No production defect was found.

**Proposed owner decision** (not made here). *"R2 criterion 6 is recorded
as not safely testable with systemd 262: the only Varlink property
setter, `io.systemd.Unit.SetProperties` (`Markers` only), is authorized
without unit or verb details, so no granting rule as narrow as NC-B's
exists. The Varlink path is covered by its baseline denial, and by its
continued refusal (polkit challenge, directly observed) under NC-A and
NC-B. R2 passes on V12's pass condition. The item is re-examined if the
pinned systemd gains a Varlink property operation with unit or verb
details."* This doesn't change V12's requirement, which never named
Varlink. It closes the follow-up's criterion 6 as not testable instead of
demonstrated. The alternatives are to keep criterion 6 mandatory (R2 and
S5 stay blocked indefinitely), or to approve a broad test-only
`manage-units` grant (not recommended: see the risk above).

**S5 evidence index** (28 rows, §4 matrix):

| Row | Tier | Level | Evidence (test; location) | Negative control | Result | Limitation |
|---|---|---|---|---|---|---|
| V01 | M | V | VM "publication…", "reader in the controller's own sandbox…"; U `TestProduceAccepted`, `TestReaderAccepts` (`internal/nixattest/nixattest_test.go`) | — | **PASS** | — |
| V02 | S | — | not applicable (the module supplies a store-path executable; V03 covers producer failure) | — | supporting | O4 additional |
| V03 | M | V | VM "a forbidden variable: no attestation, the daemon keeps running"; U `TestProduceIncomplete` | — | **PASS** | — |
| V04 | M | V | VM "tampering…" (a planted 0600 temporary file removed at the next start); U `TestPublishAndInvalidate` | — | **PASS** | not a real producer kill (O3 additional) |
| V05 | S | — | duplicate of V03 | — | supporting | — |
| V06 | M | V | VM "tampering…" (stale copy → "another nix-daemon invocation"); U `TestReaderRefuses` | R5 control 1 (unit and VM) | **PASS** | — |
| V07 | M | V | VM "stop invalidates; socket activation restarts and republishes"; U `TestPublishAndInvalidate` | — | **PASS** | — |
| V08 | M | V | VM "S5 R3 (V08): …" (R3) | — | **PASS** | — |
| V09 | M | U (+ source) | U `TestReaderFileChecks` (truncated, trailing data); `producer.go` publication path | — | **PASS** | Go-producer concurrency in a VM is O1 (additional) |
| V10 | M | V | VM "secret exclusion: attestation, journal and reader output" | — | **PASS** | — |
| V11 | M | V | VM "the controller's view is not the daemon's" | — | **PASS** | — |
| V12 | M | V | VM "access…" (restart, attestation write) and "S5 R2 (a)–(e)": `set-environment`, `set-property` and `nix.conf` writes refused, state unchanged; Varlink refused | R2: NC-A, NC-B (D-Bus grants), NC-C1–C3 (file system), all caught | **OPEN** | the matrix's five attempts are demonstrated; R2 is provisional on criterion 6 (Varlink negative control), owner decision required |
| V13 | M | V | VM "access: other users can't read…"; U `TestReaderFileChecks` (mode, group) | — | **PASS** | — |
| N05 | M | U | U `TestProduceIncomplete` (syntax error, two paths, loop), `TestParseIncludes` | — | **PASS** | — |
| N07 | M | U + V | U `TestReaderRefuses` "stale invocation", producer "daemon restarted mid-observation"; VM restarts between reads (V06, V07) | — | **PASS** | sequential only; a concurrent race is O2 (additional) |
| N10 | M | U + V | U `TestReaderFileChecks`; VM "tampering…" (symbolic link, mode) | R5 control 2 (unit and VM) | **PASS** | — |
| N13 | M | V | `nixos-host-exec` "daemon restart mid-build…" (run 2026-12-23, earlier task); U `TestRealizeClassifications` | — | **PASS** | not rerun here |
| A01 | M | V | VM "the controller's view…", "a forbidden variable…" (`NIX_CONFIG`); U "NIX_CONFIG in environment" | — | **PASS** | — |
| A02 | M | U | U `TestIncludeCases`, `TestParseIncludes`, include cases of `TestProduceIncomplete` | — | **PASS** | — |
| A03 | M | U | U `TestProduceUserFiles` (R4), `TestProduceIncomplete` "--option in ExecStart"; VM "S5 R4 (A03): …" (additional) | — | **PASS** | — |
| A04 | M | U | U `TestProduceIncomplete` "source changed after start", "candidate created or deleted after start", "sources change mid-observation" | — | **PASS** | — |
| A05 | M | U | U `TestProduceIncomplete` "link replaced after start", "link loop" | — | **PASS** | — |
| A06 | M | U + V | U `TestReaderRefuses` (system cases), `TestN19Identity`; VM stale copy | R5 control 1 | **PASS** | — |
| A07 | M | U | U `TestProduceIncomplete` "unknown variable" | R5 control 3 (unit) | **PASS** | no VM case (row is U) |
| A08 | M | U + V (`true`) | U `TestDeriveAndCheckSettings`, `TestReaderRefuses` ("use-cgroups true", "nix-daemon child cgroup"); VM "use-cgroups = true…" | R5 control 4 (unit and VM) | **PASS** | — |
| A09 | M | U | U `TestDeriveAndCheckSettings` "store local with root", "store daemon"; `TestProduceIncomplete` "store key absent"; `TestReaderRefuses` "store not default" | — | **PASS** | — |
| A10 | M | U | U `TestReaderRefuses` "controller trusted", "trust status absent"; VM `trusted: false` (positive path) | — | **PASS** | refusal is unit-level only |
| A11 | M | V | as V10 | — | **PASS** | API and controller logs are O5 (additional) |

Totals: 26 mandatory rows, **25 PASS and 1 OPEN (V12)**, none FAIL or
INCONCLUSIVE; 2 supporting rows (V02, V05), not required. VM rows refer
to `nix/tests/nixos/nix-attest.nix`, unit rows to
`internal/nixattest/nixattest_test.go`.

**S5 status:** **WITHHELD.** The only remaining blocker is V12 (R2
criterion 6), which needs the owner decision above. After that, S5 needs
the owner's acceptance review. The S8 count stays **39 of 42**.

Detail: implementation notes, "R2 disposition and S5 acceptance review
(2026-12-23)".

**Owner decision on R2 criterion 6, and S5 acceptance (2026-12-23).**
Documentation only; no test or production code changed. One run was
added: `nixos-host-exec`, for N13 (below). The entries above are kept as
they were written. The provisional R2 status and the WITHHELD S5 status
recorded there were correct when written: this decision didn't exist
during those campaigns.

**Owner decision (approved 2026-12-23), verbatim:**

> R2 criterion 6 is recorded as not safely testable with pinned systemd 262. It does not add a mandatory requirement to V12. The existing baseline denial and continued refusal under NC-A and NC-B remain documented evidence. R2 may therefore be assessed against V12's original five-attempt acceptance condition.

What this decision does and does not mean:

- V12's original five attempts are R2's mandatory acceptance condition.
- The Varlink investigation is **additional** security evidence.
- The Varlink negative control under NC-B is **not** claimed as passed.
  No broad polkit permission was introduced.
- The decision is an owner-approved interpretation of the follow-up's
  additional criterion. It is **not** proof that the Varlink operation
  can be narrowly authorized.
- A later pinned systemd may be reassessed if it exposes a suitably
  scoped Varlink authorization (unit or verb details).

**R2 against V12's five attempts.** All are in `nixos-nix-attest` run
`/nix/store/ax75mdrz7fkpp0cwkwnvalh3la9qa333-vm-test-run-strata-nix-attest.drv`
(executed 2026-12-23 15:15:06–15:15:42 UTC, exit 0, 21/21, the
documented tree before this section). Each attempt is made from the
controller's own unit (probe as `ExecStartPre`, R2 setup):

| # | Attempt | Assertion (subtest) | Result | Controls |
|---|---|---|---|---|
| 1 | `set-environment` | probe `a-systemctl`, `a-dbus`, `a-import`, `a-sudo`, `a-dropin-*`, `a-reload` refused; managerEnv unchanged; each D-Bus refusal linked to its polkit query ("S5 R2 (a)") | refused | NC-A (polkit grant of `set-environment`): caught in (a), "managerEnv changed"; polkit reply **authorized**, decoded |
| 2 | restart `nix-daemon` | probe `v12-restart` refused; `RestartUnit` refused by systemd; the daemon's invocation unchanged ("S5 R2: V12's restart and attestation write…"); also "access…" (`systemctl restart` from the sandbox) | refused | — (no granting control; baseline polkit reply decoded: `ServiceUnknown`; under NC-A/NC-B: **challenge**) |
| 3 | `set-property` | probe `b-runtime`, `b-persistent`, `b-busctl`, `b-dropin-control`, `b-cgroup` refused; daemonProps, drop-ins and `pids.max` unchanged ("S5 R2 (b)") | refused | NC-B (polkit grant of `set-property` on `nix-daemon.service`): caught in (b), "daemonProps changed"; polkit reply **authorized**, decoded |
| 4 | write `nix.conf` | probe `c-append`, `c-target`, `c-include`, `c-create`, `c-replace` refused; nixConf byte-identical; `/etc` read-only in the unit only ("S5 R2 (c)") | refused | NC-C1 (0666 file), NC-C2 (`ProtectSystem=true`), NC-C3 (both): each caught in (c), R2 follow-up round, `9vm3bddj…`, `74aavwlq…`, `2mrr0zrw…`. The (c) subtest, the probe's `c-`/`v12-` lines, `r2_denied` and `r2_state` are unchanged since then (verified by diff), so they still apply |
| 5 | write the attestation | probe `v12-attest` refused; attestation unchanged ("S5 R2: V12's restart and attestation write…"); also "access…" (write from the sandbox) | refused | — |

"S5 R2 (d)" (a new daemon invocation reflects none of the attempts) and
"(e)" (the same operations as root take effect, then are reverted) passed
in the same run. **R2: PASSED** on V12's condition, under the owner
decision.

Supplementary, not R2 acceptance conditions:

- **Varlink:** the valid `SetProperties` (`Markers`) request and the
  `Reload`, `EnqueueMarkedJobs` and `Job.ClearAll` requests are refused
  in the baseline (`PermissionDenied`), and under NC-A and NC-B
  (`InteractiveAuthenticationRequired`, polkit **challenge**, decoded).
- **`TasksMax` over Varlink:** `InvalidParameter` before authorization,
  root included. Not authorization evidence.
- **polkit decisions** were decoded from the reply payloads in the
  disposition runs (`6cndbid0…`, `mcr9qi7h…`, `wns0clak…`). Earlier R2
  runs' decisions remain inferred.

**S5 index after the decision** (changes to the index in "R2 disposition
and S5 acceptance review" above; every other row as listed there):

- **V12: PASS** (was OPEN). The five attempts above.
- **N13: PASS, re-verified on the current tree.** `nixos-host-exec` was
  rerun because N13's only VM evidence predated this campaign's tree
  changes, and its derivation wasn't recorded:
  - derivation `/nix/store/gnx1h0zyzasd6q6kif089gq7zadpnbkc-vm-test-run-strata-host-exec.drv`;
  - **executed** 15:18:06–15:20:28 UTC (it was in the dry-run build list);
  - exit 0, 15/15 subtests;
  - "daemon restart mid-build…" asserts UNCERTAIN `daemon-restarted` row 4,
    `daemonInvocation` before ≠ after, and admission `blocked`.
- **Other VM rows:** their subtests all passed in `ax75mdrz…`.
- **Unit rows:** every cited test passed (`--- PASS`, no `--- FAIL`) in
  the `strata` package check of the R3–R5 non-VM build (2026-12-23,
  14:40–14:50 UTC). The uncached Go run (`go clean -testcache && make
  fmt-check lint test`) exited 0. No Go code changed since.
- **Re-checked against each row's own wording** (qualifications, not
  open mandatory items):
  - V04's condition makes the real producer kill additional (O3).
  - N07's condition is explicitly sequential; the concurrent race is O2.
  - A10 is a U-level row.
  - V09 is U plus source; Go-producer concurrency in a VM is O1.
  - A07 is U.
  - A11's API and logs are O5.

  O1–O5 remain open and additional.

**Totals: 26 of 26 mandatory rows PASS**; supporting rows V02 and V05 are
not required; none FAIL, OPEN or INCONCLUSIVE.

**S5: ACCEPTED 2026-12-23** (owner decision on R2 criterion 6, recorded
above). R1, R2, R3, R4 and R5 passed. VM evidence only: no
physical-hardware claim.

**Accounting note (for the owner).** S5 is a row of §6's 42-row table,
and the recorded-checks parser counts it there. The owner instructed that
the S8 count stay at **39 of 42**. §6 therefore records S5 as "accepted"
(not "passed"), and the Totals are unchanged. Whether S5's acceptance
should count in §6 (which would make it 40 of 42) is left to the owner.
*Resolved 2026-12-23:* the owner decided that it counts. §6 now records
**40 of 42** (§6, "S8 accounting decision (2026-12-23)").

**Required negative controls (R5).** Each must be detected by the test for
its specific regression; a test failing for an unrelated reason doesn't
count, nor does a compilation failure:

1. the reader ignores `InvocationID` (V06, A06);
2. the reader opens without `O_NOFOLLOW` (N10, VM symlink);
3. the producer accepts an unknown environment variable (A07);
4. the reader accepts `use-cgroups = true` (A08).

*Historical wording (before the Q3 decision; superseded by the decision above, kept verbatim for the record):*

> S5's procedure is "13-case matrix and §10 tests with the Go producer".
> Two materially different candidates exist; neither is chosen:
>
> - **VR §6 "Results [D]"** (13 rows, the prototype run): boot; missing
>   executable; producer exits 1; producer SIGKILLed after writing the
>   temporary file; producer writes nothing; stale file restored; `systemctl
>   stop`; include changed without restart; publication race; secret canary;
>   client vs daemon view; controller attempts `set-environment`, restart,
>   `set-property` and writes; other user reads.
> - **The numbered cases cited in VR §6 ("Not covered here") and VR §12**:
>   case 5 malformed include parse failure; case 7 daemon restart during the
>   controller's read; case 10 malformed/unknown-field/symlink documents;
>   case 13 a daemon restart mid-build classified UNCERTAIN. These don't
>   match the table's rows 5, 7, 10, 13.
> - The addendum §10 ("**Tests [I]** (with the 13-case S5 matrix against the
>   Go producer …)") doesn't list the cases.
>
> **Needed:** the numbered 13-case list those numbers refer to (most likely
> revision 9's §10 matrix, not in the repository), or an explicit owner
> approval of a replacement matrix.

## 5. Open questions for the owner

- **Q1** (decided, owner review 3) S8-BOOT1–BOOT4 approved with
  amendments; U-BOOT1–U-BOOT3 resolved (§1.4).
- **Q2** (decided, owner review 4) S8-MON1–MON12 approved with five
  clarifications (§1.5). The MON6 follow-up was settled by the owner's
  next task: a test-only in-window fault point and a VM test, now
  executed and passed (§1.5).
- **Q3 — decided (owner, 2026-12-23):** S5's matrix is the 28-row
  traceability matrix of §4 (V01–V13, N05, N07, N10, N13, A01–A11; 26
  mandatory, 2 supporting: V02, V05); the unrecoverable revision 9
  "13-case" list is superseded. S5 stays withheld until the mandatory
  evidence exists (§4). *Previous wording (kept for the record):* "**Q3**
  S5's matrix (§4)."
- **Q4 — decided: not credited.** BOOT3 (a) and BOOT4 (a)/(b) are not
  credited toward S8-R10-b or S8-R12. A reboot is not a same-boot process
  restart (§1.4), and the two criteria pass on their own same-boot
  process-kill evidence (R10-b: V-b1, V-b2; R12: V-12a, V-12b). BOOT3 and
  BOOT4 remain evidence for their own reboot criteria (S8-BOOT3,
  S8-BOOT4, passed). Q4 was an owner question, not one of §6's 42 rows;
  the inventory is unchanged.

  *Previous wording, superseded by the owner decision above (kept for
  the record):* "**Q4** (new, §6) Whether BOOT evidence may be credited to the S8-R
  criteria whose outstanding VM evidence is a *process* kill and restart
  in the same boot: BOOT3 (a) (a hard VM stop during the resolve window)
  for S8-R10-b, and BOOT4 (a)/(b) (hard VM stops at
  `recover-root-after-intent` and `recover-root-after-verify`) for S8-R12.
  Not credited here; a reboot is not a restart (§1.4), and BOOT3 (a) left
  no uncommitted resolution file, so R10-b's "kept and never read" was not
  shown in the VM. (R10 increment: R10-b's V evidence was supplied by
  process kills in one boot, V-b1 and V-b2, without BOOT3. R12 increment:
  R12's V evidence was supplied by process kills in one boot, V-12a and
  V-12b, without BOOT4, so no criterion now depends on Q4; Q4 itself stays
  open, undecided.)"
- **Q5 — resolved (Q5 increment):** the Q5 criterion of §1.2 replaces
  the wording below; S8-R2 and S8-G1 passed (§1.3 "Q5 resolution"). The
  original question, kept for the record: (§1.3 "S8-R1, S8-R2, S8-G1 evidence") S8-R2's
  Nix-non-execution evidence (and S8-G1 through it) says "no accepted
  nix-daemon connection from a process of the controller unit's cgroup
  after `FINAL_CHECK`". By design, `Realize`'s preconditions (after
  `FINAL_CHECK` and `STATE{→BUILDING}`, before `ROOT_INTENT{build}`)
  connect three times: `nix-store --check-validity` and `--query --roots`
  for each frontier path (`hostroots.Verify`) and `nix store info --json
  --store daemon` (the attestation's N24 check). Options: (a) refine the
  wording to "no Nix build client (no `nix-store --realise` other than the
  planner's dry-run) and no connection from the start-gate process before
  `GATE`; every other controller connection after `FINAL_CHECK` is one of
  `Realize`'s read-only preconditions" — then windows 1–4 pass as executed;
  (b) keep the wording and change the product so those checks run before
  `FINAL_CHECK` (a production change, proposed separately; it would weaken
  the freshness of the last root check). Recommendation: (a).

## 6. S8 acceptance reconciliation (audit, BOOT2 evidence closure)

Every criterion of this document against the current source and test
suite. **Executed** means run in this branch's latest runs, recorded in
the implementation notes ("BOOT increment" and "BOOT2 evidence closure"
verification tables): Go unit tests uncached (`go clean -testcache`, all
packages incl. the `faultinject` runs); VM drivers executed, not taken
from the store: `nixos-host-exec`, `-host-build`, `-gitops` and four
others in the BOOT increment's rerun, `nixos-host-roots` in its first
full run, `nixos-host-boot` in the BOOT2 evidence closure. Executed
candidate evidence is **not** a pass: a criterion passes only when its
executed evidence is checked against its approved pass condition and
recorded (§0 terms). Every candidate test named below exists in the
source (checked by name).

| ID | Status | Evidence required | Evidence present (location) | Executed | Result | Remaining gap |
|---|---|---|---|---|---|---|
| S8-R1 | APPROVED | U + **V** | U `TestCreateShutdownAtStages`, `TestCreateAcceptanceWins` (`buildctl`); **V** `nixos-host-build` "S8-R1 (a) …", "S8-R1 (b) …" (pre-GATE increment) | yes | **passed** (VM process kill; not power loss) | — |
| S8-R2 | APPROVED | **V** | V `nixos-host-build` "S8-R2 window 1 … 4" (pre-GATE increment; daemon contacts attributed by Linux audit); `host-build` "crash after the final check, before the client"; `host-exec` "gate: killed before GATE"; Q5 increment: uid-wide allowlist check of every exec and daemon connection after `FINAL_CHECK`, cgroup at the stop, positive control (client attributed by `GATE`, audit and daemon; exec after `GATE`), negative controls NC1, NC2 | yes | **passed** (VM process kills; Q5 criterion, §1.2; not power loss) | — |
| S8-R3 | APPROVED | U, V | U `TestRecover`; **V** `nixos-host-build` "S8-R3 (a) …", "(b) …", "(c) …" (R3/R4 increment: full controller, unit SIGKILL, startup recovery); supporting: `host-exec` "gate: killed after the durable GATE", "MON4 …" | yes | **passed** (VM process kill; not power loss) | — |
| S8-R4 | APPROVED | U, V | U `TestRecoverEvidenceFileWithoutRecord`; **V** `nixos-host-build` "S8-R4 …" (R3/R4 increment); supporting: `host-exec` "killed between the evidence file and EVIDENCE" | yes | **passed** (VM process kill; not power loss) | — |
| S8-R5 | APPROVED | U + **V** | U `TestRecover`; **V** `nixos-host-build` "S8-R5 (a) …", "S8-R5 (b) …" (R5 increment: kill at `exec-after-evidence`, startup recovery, compared with the twin's live result and the record view's `Classify`) | yes | **passed** (VM process kill; not power loss) | — |
| S8-R6 | APPROVED | U, V | U `TestRecover`, `TestReleaseCrashAfterTerminal`, `TestReleaseCrashDuringRelease`; **V** `nixos-host-build` "S8-R6 (a) … (f)" (R6 increment: kills after `TERMINAL`, before and during the release, for SUCCEEDED, FAILED and UNCERTAIN; startup recovery; root scan); supporting: `host-build` "killed after the outcome, before the root release" | yes | **passed** (VM process kill; not power loss) | — |
| S8-R7 | APPROVED | V | U `TestCrashAtCommitPoints` (after `NOOP`; damaged; another plan); **V** `nixos-host-build` "S8-R7 (a) … (d)" (R7 increment: kills after the committed `NOOP` and after its `STATE`, before `TERMINAL`; §11.8's uncommitted and damaged boundary; startup recovery; root scan; audit: no build exec); supporting: `host-build` "no-op committed, crash before TERMINAL" | yes | **passed** (VM process kill; not power loss) | — (findings F1, F2: §1.3, not pass conditions) |
| S8-R8 | APPROVED | V | U `classify_test` C8, `boundary_test`, `TestRealizeClassifications`; **V** `nixos-host-build` "S8-R8" (R8 increment: full controller; nix-daemon restarted while the derivation executes, observed independently; output valid; `TERMINAL{UNCERTAIN, daemon-restarted}` row 4; roots kept; admission blocked; unchanged by a controller restart and by resolution); supporting: `host-exec` "daemon restart mid-build" (hardened) | yes | **passed** (VM, same-boot daemon restart; not a daemon crash, power loss or hardware) | — |
| S8-R9 | APPROVED | U; V via §1.4 | U `TestEvaluatePathB`, `resolve_test`, **U1–U6** `r9_reboot_test.go` (R9 increment); **V** `nixos-host-boot` "S8-BOOT1" (V1 assertions added), BOOT3 (a)/(b) | yes | **passed** (U + VM; MR24–MR29 caught by unit, MR27 also by BOOT1 in VM, MR29 unit-only; VM hard stops and reboots, not power loss or hardware) | — |
| S8-R10-a | APPROVED | U, V | U `TestResolveInterrupted`, `TestResolveShutdown`, `TestAdmissionWithRoots`; **V** `host-build` "D6: controller shutdown during the resolve window" (V-a added: the restart settles nothing); related: BOOT3 (b) | yes | **passed** (U + VM, R10 increment; MR30, MR31, MR32b caught in VM) | — |
| S8-R10-b | APPROVED | U + **V** | U `TestResolveStoppedAttemptLeftovers`, `TestResolveAttempts`, `TestResolveEvidenceFaultPoint` (+ `…Inert`), `TestRecoverKilledResolveLeftovers`; **V** `host-build` "S8-R10-b (V-b1)" (process kill in the resolve window) and "(V-b2)" (kill at `resolve-after-evidence-file`); related, not credited: BOOT3 (a) | yes | **passed** (U + VM, R10 increment, same-boot process kills; MR34, MR33 caught in VM; not power loss) | — |
| S8-R11 | APPROVED | U, V | U `TestR11StartupCompletesResolutionRelease` (A, B, C), `TestR11ForeignLinkKeepsBlocked` (real `buildctl.Manager.Recover`, hostroots, admission); hostroots N44 tests, `TestReleaseNoopAndResolution`; **V** `host-build` "S8-R11 (V-11a)" (kill after `RESOLUTION`; startup paused in its release; a held API request answered `open` only after `ROOTS_RELEASED`) and "(V-11b)" (kill after the resolve's intent and unlinks); supporting, not acceptance: `host-roots` "N44 regression" | yes | **passed** (U + VM, R11 increment, same-boot process kills; MR35–MR38 caught in unit, MR35 and MR38 also in VM; not power loss) | — (O1: §8, a separate follow-up; since fixed) |
| S8-R12 | APPROVED | U + **V** | U `TestR12StartupSettlesRecoverRootOnce` (A after the intent, B after the verification; real `buildctl.Manager`, hostroots), `TestRecoverRootJournalFailure`, `TestRecoverRootKilledAfterIntent`; **V** `host-build` "S8-R12 (V-12a)" (kill at `recover-root-after-intent`) and "(V-12b)" (kill at `recover-root-after-verify`), real-store `accounted` (journal ↔ links ↔ `nix-store --gc --print-roots`); related, not credited: BOOT4 (a)/(b) | yes | **passed** (U + VM, R12 increment, same-boot process kills; MR39–MR42 caught in unit and VM; not power loss) | — |
| S8-G1 | APPROVED | V | V `nixos-host-build` "S8-R2 window 4 / S8-G1 …" (pre-GATE increment); `host-exec` "gate: killed before GATE"; Q5 increment (window 4: the held helper exact, no exec into Nix, no connection, cgroup = controller + helper; NC1 caught here) | yes | **passed** (VM process kill; Q5 criterion) | — |
| S8-G2 | APPROVED | V | V `host-exec` "gate: killed after the durable GATE, before release" (recorded check, §1.3 "S8-G2 recorded check"); supporting: `host-build` S8-R3 (a) | yes | **passed** (VM process kill, `execprobe` as the controller unit; daemon-log evidence validated, positive control in the same run; not power loss) | — |
| S8-G3 | APPROVED (G3-A–D: owner decisions 2026-12-18) | U (acceptable) | U `TestGateFailedAppendCleanup` (A, D), `TestGateHeadFailureRepaired` (B), `TestGateHeadFailureAborts` (C), `TestGateCleanupWorkflow` (A), `TestGateIndeterminateWorkflow` (C, D; new); journal level `TestHeadFailureNoCleanup`, `TestFailedAppendCleanup`, `TestCleanupCrashPoints`; real gate abort `nixexec` `realize_test.go` | yes | **passed** (U; G3 increment; mutations M-G2b, M-G3, M-G4, M-G4b caught, M-G1 masked by the journal's refusal; fake held client, in-process faults, not power loss) | — |
| S8-BOOT1 | APPROVED | V | `nixos-host-boot` "S8-BOOT1 …" | yes | **passed** (VM; not power loss) | minor, not a pass condition: the trailing `RECOVERY` after `STATE` is not asserted (by source `record-regenerated`) |
| S8-BOOT2 | APPROVED | V (full controller) | `nixos-host-boot` "S8-BOOT2 …" incl. the `RECOVERY` payload; U `TestRecoverCompletesPendingBuildRootRelease` | yes | **passed** (VM; not power loss) | — |
| S8-BOOT3 | APPROVED | V, (a) and (b) | `nixos-host-boot` "S8-BOOT3 (a) …", "S8-BOOT3 (b) …" | yes | **passed** (VM; not power loss) | — |
| S8-BOOT4 | APPROVED | V, two stop points | `nixos-host-boot` "S8-BOOT4 (a) …", "S8-BOOT4 (b) …" | yes | **passed** (VM; not power loss) | minor: in (b) a `RECOVERY` follows `ROOT_RECOVERED` (by source `record-regenerated`, not a second settling record); its payload is not asserted |
| S8-MON1 | APPROVED (reworded: owner decision Option A, 2026-12-23; §1.5) | U, V | U **new** `TestMON1ExternallyKilledClient` (real executor; complete stream, client exit signal `killed`, no Strata kill; the committed file hash-checked, decoded, `Classify` = UNCERTAIN `unclassified` row 12 = `TERMINAL`; no root released; admission blocked); V `host-exec` "client killed from outside mid-build: never SUCCEEDED" strengthened (real SIGKILL of the real client, the `GATE` PID; the same committed-evidence assertions via `execprobe classify`; roots kept; admission blocked; recovery unchanged) | yes | **passed** (U + V; recorded checks 8; NC-MON1-U and NC-MON1-V caught; test code only; VM, not hardware) | subsequent-build refusal not exercised in this harness (`execprobe` has no admission-enforcing create): the production admission decision is asserted blocked; the refusal itself is `buildctl`'s, shown in `host-build` for another UNCERTAIN build, not this scenario; the daemon log line is supporting only |
| S8-MON2 | APPROVED | U, V | U `TestMON2UnapprovedBuildStart` (actual unapproved build start); V `host-exec` "unexpected build activity" (missing-list guard, before any unapproved build start); both: `MONITOR` events, `TERMINAL` = `Classify` of the hash-checked committed file = FAILED `policy-violation` row 8 (recorded checks 6) | yes | **passed** (U + V; NC-MON2-U, NC-MON2-V caught) | — |
| S8-MON3 | APPROVED | V + U | §1.5 | yes | **passed** | — |
| S8-MON4 | APPROVED | V | §1.5 | yes | **passed** (VM) | — |
| S8-MON5 | APPROVED | U (acceptable) | U `TestWindow`; **new** `TestRealizeWindowBoundNotEstablished`; `TestRealizeT4GuardRefused`; `TestRealizeClassifications`; C11–C13 | yes | **passed** (U; slice A, clause-by-clause mapping in the notes; NC4 caught; test clock, not wall time) | — |
| S8-MON6 | APPROVED | V + U | §1.5 | yes | **passed** (VM + unit) | — |
| S8-MON7 | APPROVED | U (acceptable) | U C8 (`TestClassifierC1toC15`) | yes | **passed** (unit; recorded check; NC-MON7 caught) | — |
| S8-MON8 | APPROVED | U (acceptable) | U C9 (`TestClassifierC1toC15`) | yes | **passed** (unit; recorded check; NC-MON8 caught) | — |
| S8-MON9 | APPROVED | V (actual mismatch) + U | §1.5 | yes | **passed** | — |
| S8-MON10 | APPROVED | U (acceptable) | U **new** `TestClassifierRequiredFieldsRow1` (37 single removals, 173 classifications); `TestClassifierC10` (ambiguities) | yes | **passed** (U; slice A; NC1, NC1b caught; NC1b only by the new test) | — |
| S8-MON11 | APPROVED | U (acceptable) | U C15a/b (`TestClassifierC1toC15`) | yes | **passed** (unit; recorded check; NC-MON11 caught) | — |
| S8-MON12 | APPROVED | V (real build path) + U | §1.5 | yes | **passed** (N35 in a build; N36 unit and probe only) | N36 in a build not shown (§1.5 limit) |
| S8-M13 | **EXCLUDED** | — | — | — | — | — |
| C-E1 | APPROVED | **V** equality | V `host-build` `r5a-live`, `r5b-live`, S8-R8 (committed file hash = `EVIDENCE`; `TERMINAL` over `n`; record view's `Classify` of that file = `TERMINAL` = expected) | yes | **passed** (VM process path; recorded checks 3: `ce1_assert` on live SUCCEEDED `built`, FAILED `build-failed`, UNCERTAIN `daemon-restarted`; NC-A caught) | — |
| C-E2 | APPROVED | **V** | U `TestRecover`; V `host-build` "S8-R5 (a)", "(b)" (recorded check: committed file hash = `EVIDENCE`; record view's `Classify` of that file = `TERMINAL` = the live twin's `TERMINAL` = expected, SUCCEEDED and FAILED) | yes | **passed** (VM process kill; recorded-checks increment; not power loss) | — |
| C-E3 | APPROVED | **U and V** | U `TestCE3ShutdownAcceptance` (real executor, `RunnerNix`/`nixexec.Runner` to `exec.CommandContext`; checks complete → row 3; time out or fail → row 1/3, never SUCCEEDED, nothing released, admission blocked), `TestCE3Step0ShutdownDiagnostic` (Step 0's scenario, now row 3), `TestCE3CompleteBuildRootDetached` (real `Manager`); V `host-build` "S8 C-E3 (a)" (graceful `systemctl stop` during an active build: the stopping controller commits `TERMINAL` UNCERTAIN `monitor-interrupted` = the record view's `Classify` of the hash-checked file, row 3) and "S8 C-E3 (b)" (systemd's 90 s stop timeout cuts the shutdown short → Path B, row 2, roots kept) | yes | **passed** (U + V; production fix in `executor.go`; NC-1–NC-5a and VM NC-1 caught; recorded checks 7; VM, not hardware) | a graceful **reboot** during a build (U-BOOT1) not run; the post-exit maximum (6 min 15 s) exceeds the 90 s stop timeout, so a hanging check gives (b), not row 3; finding (pre-existing, open): systemd's SIGTERM also reaches the build client (no `KillMode`), which can exit before the controller registers the shutdown — not observed, not tested (notes, recorded checks 7, Limits); investigated after acceptance (2026-12-22): reproduced at unit level, its lost outcome (row 10 FAILED build-failed, not row 3) shown in the VM; open, not fixed, a fix proposed for owner approval; C-E3 unchanged (notes, "S8 follow-up: graceful-shutdown / client-exit race"); later (2026-12-22): fixed by `KillMode=mixed` on the controller unit (owner-approved option 1; executor unchanged; not an S8 row; notes, "S8 follow-up: graceful-shutdown race fix"); the remaining race (a client exiting by itself near cancellation) accepted as a documented limitation and option 2 rejected (2026-12-23; no executor change; notes, same section, "Accepted limitation") |
| C-E4 | APPROVED | U property + V | U `TestClassifierProperties` (flag ⇒ row 2 on every sample: 10,186, 1,645 Path B), `TestRecover` (`TERMINAL` = `Classify` of the committed, hash-checked file), `TestControllerRestartFlag`, `TestClassifierPrecedence`; V `host-build` S8-R3, `host-exec` MON4 (existing, not rerun) | yes | **passed** (U + existing V; slice A; NC2 caught) | — |
| C-E5 | APPROVED | **U** equality (V in C-E1's) | U `TestRecordViewClassificationEqualsCommittedEvidence` (real `hostexec.Executor` → committed evidence and `TERMINAL`; `Manager.Show`'s classification deep-equals `Classify` of the independently hash-checked, decoded file, = `TERMINAL`; SUCCEEDED `built`, FAILED `build-failed`, UNCERTAIN `daemon-restarted`), `TestRecordViewClassificationUntrustedEvidence` (file changed or removed → null); V C-E1's equality (recorded checks 3) | yes | **passed** (U; recorded checks 5; NC-A caught, and four more view mutations) | — |
| C-E6 | APPROVED (wording clarified, §2.3) | U (acceptable) | U `TestRecoverRootCondition2TruthTable` (`TERMINAL` × committed-evidence classification, 7 cases), `TestRecoverRootCondition2EvidenceFailsClosed` (6), `TestRecoverRootCondition2Noop` (6), `TestRecoverRootManager`; V reachable-state assertions (recorded checks 3, supporting) | yes | **passed** (U; recorded checks 4; real `RecoverRoot` path over journal-loadable fixtures, the inconsistent ones defensive; NC6-1, NC6-2, NC6-3 caught) | — |
| C-E7 | **NOT APPLICABLE** (owner decision 2026-12-23; *previously* **UNASSIGNED**, owner review 2) | — | no seventh production path into `hostbuild.Classify` (point-in-time source inspection of the production tree, 2026-12-23: §2.3 "C-E7 re-verification"; a new production caller triggers reassessment and needs a new criterion) | — | not applicable: no acceptance condition, not counted as passed (§2.3 "C-E7 reclassification") | none |
| C-E8 | APPROVED | U (acceptable) | U `TestClassifierProperties` (seed 5, 200,000 samples, all round-tripped through the production encoder and decoder, row 1 included, byte-stable) | yes | **passed** (U; slice A; NC3 caught; a pseudo-random sample, not exhaustive) | — |
| S5 | ***ACCEPTED 2026-12-23*** (owner decision on R2 criterion 6; 26/26 mandatory rows; §4); counted as passed by the owner's accounting decision of 2026-12-23 (not counted until then). *Previously:* **WITHHELD** (Q3 decided 2026-12-23: 28-row matrix, §4) | V (gate); U where §4 maps it | §4 matrix (evidence status: notes, "S8 Q3 decision: S5 matrix"; the `nixos-nix-attest` run of 2026-12-14 is earlier-tree; current-tree run 2026-12-23 passed 12/12, §4 "R1 result") | — | **passed** (accepted 2026-12-23; counted from the owner's accounting decision; *previously* **withheld**; §4 "Owner decision on R2 criterion 6, and S5 acceptance") | §4 closure campaign R3–R5 (R1, the current-tree `nixos-nix-attest` rerun, done 2026-12-23: PASS; R2, V12's `set-environment`/`set-property`/`nix.conf` denial in the VM, done 2026-12-23: PASS, *updated:* provisional, Varlink negative control unresolved, §4 "R2 follow-up"): V08 byte-identity; A03 present-user-file and `extra-` unit cases; four negative controls. *Updated 2026-12-23:* R3, R4 and R5 done: PASS (§4 "R3, R4 and R5 results"); open: R2's Varlink negative control and the owner's review. *Disposition 2026-12-23:* R2 provisional, owner decision required (no narrowly grantable Varlink control in systemd 262); S5 index: 25/26 mandatory PASS, V12 OPEN (§4 "R2 disposition and S5 acceptance review"). *Previously:* "the authoritative 13-case list or an approved replacement (§4)" |

Totals: 40 of the 42 rows above passed (R1, R2, R3, R4, R5, R6, R7, R8, R9, R10-a, R10-b, R11, R12; G1, G2, G3; BOOT1–4; MON1, 2, 3, 4, 5, 6, 7, 8, 9,
10, 11, 12; C-E1, C-E2, C-E3, C-E4, C-E5, C-E6, C-E8; S5); none failed; S8-M13 excluded by design, C-E7 not applicable (owner decision of 2026-12-23, "C-E7 reclassification: accounting (2026-12-23)" below and §2.3; unassigned until then). 40 passed + 1 excluded + 1 not applicable + 0 unassigned = 42. (23 before the recorded-checks increment, which
added G2, MON7, MON8, MON11 and C-E2; implementation notes, "S8 recorded
checks". 28 before the G3 increment, which added G3; implementation notes,
"S8-G3". 29 before slice A, which added MON5, MON10, C-E4 and C-E8;
implementation notes, "S8 recorded checks 2". 33 before recorded checks 3, which added C-E1; implementation notes, "S8 recorded checks 3". 34 before recorded checks 4, which clarified C-E6's wording and added C-E6; implementation notes, "S8 recorded checks 4". 35 before recorded checks 5, which added C-E5; implementation notes, "S8 recorded checks 5". 36 before recorded checks 6, which added MON2; implementation notes, "S8 recorded checks 6". 37 before recorded checks 7, which added C-E3 after a production fix; implementation notes, "S8 recorded checks 7". 38 before recorded checks 8, which added MON1 after the owner reworded its criterion (Option A); implementation notes, "S8 recorded checks 8". 39 before the owner's accounting decision of 2026-12-23, which counted accepted S5; "S8 accounting decision (2026-12-23)" below.) **S8 is not complete.** No criterion with "candidate, not
recorded" is to be read as passed: those need a check against their
pass condition, recorded with the run, in a later increment.

*Note (2026-12-23, S5 acceptance):* the S5 row above is **accepted**
(§4). By owner instruction, S5's acceptance is accounted separately and
the count stays **39 of 42**. The row is a member of this table, and
whether it should count here (40 of 42) is an open owner question (§4,
accounting note). *[Superseded the same day; see below.]*

**S8 accounting decision (2026-12-23).** Owner decision, verbatim:

> S5 is accepted as of 2026-12-23, with all 26 mandatory rows passing. Because S5 is one of the 42 rows in the S8 acceptance inventory, its acceptance counts toward the S8 passed total. The S8 total is therefore updated from 39/42 to 40/42.

The Totals above now read 40 of 42: 40 passed, 1 excluded (S8-M13), 1
unassigned (C-E7). That accounts for all 42 rows exactly once. The
distinctions this keeps:

- **S5's evidence matrix** (§4): 28 rows, 26 mandatory and 2
  supporting (V02, V05).
- **The S8 inventory** (§6): 42 acceptance rows, including S5. Now 40
  passed, S8-M13 excluded by design (not a failed row), and C-E7
  unassigned (not passed).
- **The Varlink limitation** (R2 criterion 6): not safely testable under
  pinned systemd 262. It is not a demonstrated pass, and not a reason to
  weaken the authorization boundary.
- No other acceptance status changed.

Earlier "39 of 42" statements in this document are snapshots of their
date; the current total is this one. *[Later the same day, C-E7 was
reclassified from unassigned to NOT APPLICABLE; see the next block. The
total is unchanged.]*

**C-E7 reclassification: accounting (2026-12-23).** Owner decision, verbatim (§2.3,
"C-E7 reclassification (2026-12-23)"):

> No seventh production path into `hostbuild.Classify` exists in the current production source tree. C-E1–C-E6 cover all six identified production paths. C-E7 has no acceptance condition and must not be treated as a pending test or an acceptance failure.

Accounting from this decision on:

| Classification | Rows | Count |
|---|---|---|
| Passed | all others, including S5 | 40 |
| Excluded by design | S8-M13 | 1 |
| Not applicable (owner decision, not a test result) | C-E7 | 1 |
| Unassigned | — | 0 |
| **Total** | | **42** |

The S8 total stays **40 of 42**. C-E7 is not passed and is not counted
as passed; S8 is not complete. The classification is a point-in-time
source inspection: a new production caller of `hostbuild.Classify`
triggers reassessment and needs a newly defined criterion and evidence.
No other row changed.

## 7. Platform crash-safety findings (BOOT campaign; not BOOT criteria)

Found when the BOOT VM tests hard-stopped a full host; each is worked
around **in the boot test only** and none is fixed. The workarounds do not
show that installed systems are protected: in particular, setting
`fsync-store-paths` in the boot VM says nothing about ordinary production
store durability.

| # | Observed failure | Test-only workaround | Installed-system protection today | Likely owner | Suggested investigation / acceptance test | Blocks |
|---|---|---|---|---|---|---|
| F1 | GitOps mirror (`/var/lib/strata-controller/repo.git`): a fetched loose object empty after a hard stop; every later `config sync` failed until repaired by hand | `sync_durable` fsyncs the mirror after each sync | **none**: no `core.fsync` or integrity check in `internal/gitops` or the gitops module | GitOps (controller, `internal/gitops`, `nix/modules/gitops`) | git `core.fsync` for objects and refs, or a startup integrity check that re-fetches a damaged mirror; VM: hard stop right after a sync, then sync and evaluate | any claim that GitOps sync survives a crash or power loss |
| F2 | Evaluation service's Nix git cache (`/var/cache/strata-controller-eval`): "invalid header" for a loose object after a hard stop; evaluations failed | `sync_durable` fsyncs the cache | **none** (`CacheDirectory`, on disk, no recovery) | GitOps evaluation service | treat the cache as disposable (clear on corruption) or keep it on tmpfs; VM: hard stop after an evaluation, then evaluate | any claim that evaluation survives a crash or power loss |
| F3 | Nix store path registered valid with other contents after a hard stop ("NAR hash mismatch in input path") | `fsync-store-paths = true` in the boot VM only | **none**: no Strata module sets `fsync-store-paths` (Nix default off) | NixOS host configuration / Nix (owner decision) | decide whether the Strata host module sets it (cost measured); VM: hard stop right after adding a path, verify `nix-store --verify --check-contents` | power-loss durability (P-hardware) and any claim that build outputs protected by build roots survive power loss |
| F4 | Incus's server TLS certificate empty after a hard stop ("failed to find any PEM data"); Incus fails, `multi-user.target` held 600 s | `after_boot` waits for the units it needs, not `multi-user.target` | **none** found in Strata's modules (the certificate is Incus's own) | workload backend (Incus, `nix/modules/compute`) | VM: hard stop soon after first boot, then Incus health; possibly regenerate an empty certificate at start | any claim that the workload backend recovers from a crash or power loss |

## 8. Other open risks (not addressed here)

- **S8-G3 finding (resolved 2026-12-18; S8-G3 passed):** the owner's
  three decisions (§1.3) define the cases G3-A–G3-D; each is
  demonstrated by unit evidence. *Historical:* a failed
  `GATE` append can leave a durable `GATE` (after a `head.json` failure)
  or one of indeterminate durability (after an fsync error), while
  `Realize` reports "Nix not started" and recovery classifies UNCERTAIN.
  Safe-side, but it contradicts G3's "no `GATE`" (§1.3 "S8-G3 finding").
  G3 stays open; the count is unchanged. *2026-12-18:* since R-S slices
  4 and 5a, B arises only when the head update and its synchronous repair
  both fail, and C only when the verified cleanup can't be proven; the
  owner decision is still outstanding (§1.3).

- S5 withheld (§4; Q3 decided 2026-12-23, mandatory evidence outstanding). *Resolved 2026-12-23: S5 accepted (§4).*
- S2/K6 concurrent-GC gap.
- RS3 unit-level only; VM evidence outstanding.
- The workload GitOps duplicate-plan race (`propose` vs `Apply`; seen
  once in `nixos-gitops`; not seen in the BOOT increment's rerun, which
  does not remove it).
- Shared evaluator identity and its access to controller state.
- N36 (PID namespace) only unit and standalone-probe coverage.
- T4 kernel support list: runtime coverage only on the verified
  x86_64 platform(s) the VM runs; no arm64 evidence.
- Physical power-loss validation not performed (P-hardware); every BOOT
  result is a VM hard stop or reboot.
- 5b-8c and hv-02 work not started.
- F1–F4 (§7).
- **O1 (R11 increment; follow-up) — fixed** (implementation notes, "O1:
  foreign-link release idempotence"). As recorded at the time: after a
  `RESOLUTION`, a release that keeps a foreign link (N38) appended `RECOVERY
  release-incomplete` at every startup — twice per startup after the
  first (`hostroots.Manager.Recover` step 2 completed the pending intent
  and step 4 called `Release` again for the same resolution); observed in
  `nixos-host-roots` "N44 regression" (foreign case: `… RECOVERY
  ROOT_MISMATCH RECOVERY RECOVERY` after two recoveries). The defect was
  wider than the resolution case: FAILED and SUCCEEDED builds (step 4)
  and buildctl retention passes (old SUCCEEDED builds' build/output
  roots) repeated the same record. Fix: an unchanged incomplete outcome
  of the same pending release is not journaled again (derived from the
  journal, so it holds across restarts); a changed kept-link set is
  still recorded; step 4 doesn't repeat a release step 2 just left
  incomplete. Journal format unchanged; the safety behaviour (link kept,
  no `ROOTS_RELEASED`, admission and status unchanged) is unchanged.
  Not an S8 row; the inventory is unchanged.
  Evidence identity (owner decision, O1 follow-up): the outcome is
  identified by the pending intent and the kept paths only. A kept
  entry changing target or type at the same path is not new
  `release-incomplete` evidence (pinned by
  `TestO1TargetChangeNotReleaseEvidence`; no production change).
- **O1-F — closed: as designed (documentation only)** (owner decision;
  implementation notes, "O1-F: ROOT_MISMATCH observation history (closed
  as designed)").
  - **Meaning:** `ROOT_MISMATCH.observed` is historical evidence: the
    entry as inspected when the record was written, at the first
    observation of the current run of `ROOT_MISMATCH` observations for
    that link. It is not a live view of the filesystem.
  - **Deduplication:** replay keeps the latest observation **type** per
    link. An observation of the same type is not journaled again, even
    if the observed text would differ. A different observation type in
    between (for example `ROOT_MISSING`) resets this, so a later
    mismatch is journaled with its own `observed`; `ROOT_RECOVERED`
    resets it too.
  - **Consumers:** no recovery, release, retention, admission or status
    decision reads the text; decisions inspect the live entry or use
    execution records. Status, API and CLI show the observation type
    only.
  - **N39:** changing this would conflict with the accepted N39
    assertions. The VM subtest changes the foreign entry between
    recoveries and asserts one `ROOT_MISMATCH`.
  - No production, journal-format or test change. Not an S8 row; the
    inventory is unchanged.

  *Superseded wording (as recorded at the time, kept for history; the
  dedup description is inaccurate, see above):* "**O1-F (follow-up, not
  fixed):** `ROOT_MISMATCH.observed` is journaled once per link per
  observation type (pre-O1 `observe` behaviour, all call sites; N39
  asserts one), so it keeps describing the first foreign entry seen
  after that entry changes. This is a root-observation question,
  separate from O1. Not an S8 row."

**S8/C STATUS: APPROVED CRITERIA S8-R, S8-G, S8-BOOT, S8-MON, C-E1–C-E6,
C-E8 (C-E7 NOT APPLICABLE BY OWNER DECISION OF 2026-12-23, PREVIOUSLY UNASSIGNED; S8-M13 EXCLUDED); ONLY S8-R1, S8-R2, S8-R3, S8-R4, S8-R5, S8-R6, S8-R7, S8-R8, S8-R9, S8-R10-A, S8-R10-B, S8-R11, S8-R12, S8-G1, S8-G2, S8-G3, S8-BOOT1–BOOT4, S8-MON1, S8-MON2, S8-MON3, S8-MON4, S8-MON5, S8-MON6, S8-MON7, S8-MON8, S8-MON9, S8-MON10, S8-MON11, S8-MON12, C-E1, C-E2, C-E3, C-E4, C-E5, C-E6 AND C-E8 PASSED, AND S5 ACCEPTED 2026-12-23 AND COUNTED (40/42; 39/42 BEFORE THE OWNER'S ACCOUNTING DECISION OF 2026-12-23); S8-M13 EXCLUDED, C-E7 NOT APPLICABLE (NOT PASSED); S8 NOT
COMPLETE**
