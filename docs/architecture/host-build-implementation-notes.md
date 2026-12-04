# PR 5b implementation notes

Implementation baseline:
[host-build-design-addendum.md](host-build-design-addendum.md), revision 14,
plus revision 15: K5 and K7 accepted; the K6 correction (§11.4, §11.5.1,
§11.5.2, §11.7) accepted as a design, not implementation-verified.
This file is the authoritative record of the following, per implementation
increment:

- where the code had to interpret the design;
- the review decisions on those interpretations;
- non-blocking concerns for code review.

Normative clarifications that review accepts are also folded into the
addendum and marked there; the addendum's design decisions are unchanged.

Verification categories are kept apart: unit tests, integration tests, VM
tests, physical validation and merge-time hard gates. A passing unit test
passes no VM, physical or merge-time gate, and no spike result is taken as
proof of the integrated implementation.

## Increment 1: stage 5b-1 (pure classifier, evidence schema) and the pure D10 decision

**Code:** `internal/hostbuild` (a new package; the addendum names none):

- `evidence.go`: the `strata-host-build-evidence/1` schema, its strict decoder and canonical encoder.
- `classify.go`: `Classify`, with rows 1–12, SC1–SC10 and `ClassifierVersion = 1`.
- `admission.go`: `Admit`, §9.4 conditions 1–3.
- `registration.go`: `ExpectedRoot`, which provides the expected root values from the registration, plus the build-ID and store-path grammar.

The package is pure: no controller state, filesystem, process, Nix, journal or
API code, and nothing calls it yet. Only the pure admission decision was pulled
forward from 5b-7. Its wiring (journal replay into `BuildStatus`, the 409
replies, `buildAdmission`) remains in 5b-7.

### Review decisions (Increment 1 review)

| # | Section | Decision |
|---|---|---|
| N1 | §2 schema, row 5 | **Accepted with clarification.** `monitor.buildStarts > 0` → `built`; `== 0` → `already-present`. The count includes only observed build starts attributable to the approved build set B. An unapproved build start is a violation and is never counted, and unrelated Nix activity is never counted. The count is used only when the monitor is complete and valid. Missing, malformed, incomplete or inconsistent monitor evidence can't produce `already-present`. The count selects the outcome label only and never establishes success. *Folded into addendum §2.* |
| N2 | §2 SC8, SC10 | **Accepted with clarification.** `root.link` and `root.path` come only from the immutable registration of the build being classified, never from filesystem observations. The producer verifies that the registration belongs to that build ID. `output.printedRoot` and `output.readlink` are collected independently as observations. The producer never derives expected values from the observations it validates. Missing, malformed or mismatched registration data fails closed. The 5b-6 producer tests must verify this boundary, including a case where the observed root differs from the registered expectation. *Folded into addendum §2.* |
| N3 | §2 row 1 | **Accepted.** Recorded negative evidence is distinct from missing evidence. Inconsistent or ambiguous evidence fails closed. Cases treated as ambiguous: an exit status with both or neither of code and signal; Path A carrying a Path B result, or the reverse; Path B `established` without B5 `clean`; `termination` differing from the final observation; an unknown monitor status or B5 outcome; a malformed kill reason; a malformed expected root (N2). |
| N4 | §2 SC8 | **Accepted.** T5 ordering is checked as `output.checkedAt` strictly after the final observation's `at`. A failure caused by a backwards clock step fails closed (UNCERTAIN), subject to the clock-source assumptions of §10.4. |
| N5 | §2 rows 8, 10, 11; §6 | **Accepted as conservative.** A missing list differing from B is a policy violation (row 8). "Exited with a Nix error" (row 10) means Path A, a non-zero exit code and no kill reason. A death by signal without a recorded kill reason reaches row 12 (UNCERTAIN `unclassified`). |
| N6 | §2 classifier tests | **Accepted.** Randomized safety properties plus row coverage, supplemented by deterministic boundary and precedence tests. There is no second classifier implementation. |
| N7 | §9.4 | **Accepted.** Journal corruption is checked before replayed admission status, so a corrupt journal always blocks, whatever its replayed fields say, including a replayed resolution (open question 9). Both conditions refuse with `refused-orphan-build`. A status admission can't interpret is an error, which the caller must turn into a refusal. |

### Implementation of the decisions

- **N1:** the classifier uses the count only after rows 1 and 3 have passed. Monitor-side attribution (only type-105 starts of a `.drv` in B, on the local machine) is in Increment 2.
- **N2:** `ExpectedRoot(buildID, RegisteredRoot)` refuses a registration that:
  - is for another build;
  - has no build ID or a malformed one;
  - has a missing output path, or one that is a `.drv` or not a store path.

  It returns `Root{Link, Path}` with `Verified` unset (an observation). `Classify` also treats a recorded expected root whose form is wrong as row 1: a link outside `<gcroots>/builds/`, a malformed ID, or a `.drv` path.

### Tests (unit; `go test ./internal/hostbuild`)

| Test | Covers |
|---|---|
| `TestClassifierC1toC15` | C1–C9, C11–C15 |
| `TestClassifierC10` | each required field removed in turn, and the N3 ambiguity cases, from both a successful and a failed base |
| `TestClassifierRows` | every row 1–12 reached |
| `TestControllerRestartFlag` | the restart flag gives `controller-restart` whatever else holds |
| `TestClassifierProperties` | 200,000 random values: determinism; the SUCCEEDED and FAILED invariants; Path B is never SUCCEEDED; row coverage; E8 encode/decode equivalence |
| `TestClassifierPrecedence` | 10 overlapping-condition cases; first row wins |
| `TestClassifierBoundaries` | `checkedAt` equal to, 1 ns after, before, and between observations; `buildStarts` and `unbalancedStarts` at −1, 0 and 1; exit code 0 and 1; a single observation; zero `committedAt` |
| `TestMissingVersusNegative` | 7 fields, each missing (row 1) vs recorded negative (not row 1, not SUCCEEDED) |
| `TestAlreadyPresentNeedsCompleteMonitor` | `buildStarts == 0` with each non-complete status, with missing monitor fields, and with inconsistent monitor evidence: never `already-present` |
| `TestUnapprovedBuildStartIsNotCounted` | a violation prevents SUCCEEDED whatever the count |
| `TestRegistrationProvenance` | registered values vs differing observed values (not SUCCEEDED); registered output differing from the observed one; 7 missing or mismatched registration identities → `ErrRegistration`; malformed recorded expected roots → row 1 |
| `TestDecodeEvidence` | the strict decoder |
| `TestAdmissionAD1toAD6`, `TestAdmissionBusyAndOpen`, `TestAdmissionInvalidStatusFailsClosed` | D10, pure part |

### Gates

None is passed:

- **Matrix row C:** stays PENDING. E1–E7 need the live, shutdown and recovery paths and kill injection (5b-4, 5b-7). E8 is covered only as encode/decode equivalence until those call sites exist.
- **Row AD:** stays PENDING; its VM part needs 5b-4 and 5b-7.
- **5b-6 producer tests (N2):** not yet written.

## Increment 2: stage 5b-2, part 1 (monitor record parser, dry-run parser)

**Code:**

- `internal/hostbuild/strictjson.go`: token-level JSON reading that refuses duplicate keys, excessive nesting and trailing data, with exact integers. It is shared with the derivation decoder.
- `internal/hostbuild/dryrun.go`: `ParseDryRun`, the shared `printMissing` "will be built" parser and `SameSet`.
- `internal/hostbuild/monitor.go`: `StreamMonitor`, the incremental, pure record parser and stream state for §6.
  - `Record(line)` returns true on the stream's first violation, so the caller can kill the client and keep reading.
  - `Finish(StreamEnd)` returns the `monitor` evidence.

Still pure: the caller reads the pipe, splits lines, computes `evidenceSha256` of the raw stream and sets `crashed` and `interrupted` (5b-6). The strict derivation decoder (§4), the rest of 5b-2, is the next increment.

### Tests (unit)

| Test | Covers (§5.5, §6 test lists) |
|---|---|
| `TestMonitorCompleteStreams` | streams of the S6 shape (key sets and types 0, 102–105 observed in the spike log), one and two approved builds, an empty build set, a failed build with an error record |
| `TestMonitorInvalidRecords` | 22 malformed records (missing prefix, plain text, malformed JSON, duplicate key, extra keys, level, id and parent forms, fields, stop or result of an unknown activity, build start with the wrong fields, trailing data, line over 1 MiB, error record with a trace), plus a duplicate start ID → `invalid` |
| `TestMonitorIncomplete` | truncated stream (no EOF, the "exit 0 with the pipe held open" case), missing final newline, a build start without a stop |
| `TestMonitorViolations` | unexpected derivation first, last and after the planned ones; remote build; types 100, 101, 108, 110, 112 and an unknown type; missing list differing, with an extra, lacking one, absent, printed for an empty set, printed twice, with a fetch or unknown section, interrupted, with a plural header for one. Each is a violation, keeps the stream `complete`, and never classifies SUCCEEDED |
| `TestMonitorAttribution` | only approved local starts count; unapproved-only gives count 0 but never `already-present` (N1) |
| `TestRegistrationProfile` | with no allowlist (before K5), every activity type is a violation |
| `TestMonitorFirstViolationReported` | `Record` signals the first violation once |
| `TestParseDryRun` | valid empty, one and two; 18 malformed forms (whitespace only, partial, count mismatch, truncated, header only, plural header for one, leading zero, fetch and unknown sections, warning line, output path, indent, duplicate, CRLF, trailing blank line, bad hash) and a non-zero exit refused |
| `TestStrictDecode` | duplicate nested key, trailing data, depth, empty input |

Mutation check (by hand, then reverted): disabling the approved-set check fails
10 test lines, and an off-by-one in the missing-list count fails
`TestMonitorCompleteStreams`.

### Gates

None is passed. The §6 monitor tests "monitor panic" and "controller kill
mid-build" need the live reader (5b-6). "Registration-client violations"
exists only against the pre-K5 empty allowlist. S1 and the VM tests are
untouched.

### Review decisions (N8–N13)

| # | Section | Decision | Implementation and tests |
|---|---|---|---|
| N8 | §5.5 | **Accepted.** The dry-run is parsed in the plain-text format the spikes verified: combined stdout and stderr, `substitute false`, `builders ''`, no `--log-format internal-json`. An unexpected warning, an unrecognized line or a malformed record refuses the build (`refused-plan-mismatch`); nothing is silently ignored. | `ParseDryRun`. `TestParseDryRun`: 18 malformed forms. `TestParseDryRunSpikeOutputs`: verbatim pinned-Nix outputs (S6 `mo!out` empty, `cOut!out`, `cDev!out`; S1's four-derivation NixOS system) are accepted; every warning the spikes saw (substituter warnings, the untrusted-substituter notice, `--add-root`, evaluation warnings, a coloured error) is refused. **S1 must verify the parser against real output in the VM.** |
| N9 | §6 | **Accepted provisionally, subject to S1.** The accepted record shapes are those of the pinned source ([C] `logging.cc:242-356`). They are not narrowed because a spike didn't observe a form, and not widened beyond the source. | `StreamMonitor.msg`, `start`, `stop`, `result`; `TestMonitorCompleteStreams` (including a `logEI` error record) and `TestMonitorInvalidRecords`. **S1 must exercise real streams.** |
| N10 | §6 | **Accepted provisionally, subject to S1.** Activity-ID consistency is enforced and not relaxed to suit unexpected streams. A duplicate start ID, or a stop or result for an activity that is not running, makes the stream `invalid`, which classifies UNCERTAIN, never SUCCEEDED. | `TestMonitorInvalidRecords` (stop or result of an unknown ID, duplicate start). **S1 must confirm the relationships hold for the pinned Nix.** |
| N11 | §6 | **Accepted.** The conservative missing-list rules stand and fail closed. The list must be consecutive `msg` records equal to B; a list that is malformed, different, interrupted, repeated, followed by a fetch or unknown section, absent when B is non-empty, or present when B is empty is a violation, detected while the stream runs. | `TestMonitorViolations` (11 missing-list cases) |
| N12 | §5.3 guard 3 | **Accepted, with a hard prerequisite.** The registration profile permits **no** activity types until spike K5 has measured the exact types root registration emits with the pinned Nix, and that evidence has been reviewed and accepted. An empty allowlist means registration is *not yet verified or enabled*. It is not a valid, tested profile. While it is empty, registration, and therefore build execution, is refused. No type is guessed or pre-populated. | `MonitorConfig.Activities` has no registration default; `TestRegistrationProfile` checks that every type is a violation with the empty list. K5 remains a prerequisite for 5b-4 and doesn't block earlier work. |
| N13 | §6 | **Accepted.** A build start counts only as type 105 with exactly `[drvPath, machine, curRound, nrRounds]`, local machine `""`, and `.drv` in B. A start naming a machine is a violation. | `TestMonitorAttribution`, `TestMonitorViolations` (remote build) |

## Increment 3: stage 5b-2, part 2 (strict derivation decoder)

Stage 5b-2 is now complete at unit level.

**Code:** `internal/hostbuild/derivation.go`, `DecodeClosure(data, top)`, implementing §4:

- the wrapper is exactly `{version, derivations}`, with version 4;
- each derivation has exactly the schema keys (plus optional `structuredAttrs`) and the schema types, and version 4;
- each key matches the store-name grammar, and its name matches `name`;
- `inputs` is exactly `{srcs, drvs}`, and each `inputs.drvs` value is exactly `{outputs, dynamicOutputs: {}}`;
- the key set equals the `.drv` closure of `top`, with no extra or missing derivation;
- duplicate keys anywhere are refused (`strictjson.go`);
- the input is bounded to 256 MiB.

Outputs:

- `{path}` is input-addressed;
- `{method, hash}` is fixed, with `method` ∈ {`flat`, `nar`} and an SRI `sha256` or `sha512` hash that decodes strictly to the digest length;
- floating `{method, hashAlgo}`, deferred `{}` and impure `{method, hashAlgo, impure: true}` are recognized, then refused `refused-schema` (since the N14 decision; see below);
- anything else is `refused-schema`.

`NoChroot` and `RequiredSystemFeatures` are read exactly as the pinned Nix reads them. The returned `Closure` is a validated view; Strata keeps no normalized copy.

**Fixtures (`internal/hostbuild/testdata/derivations`):**

- the six single-derivation outputs of the pinned Nix client from the S6 spike (`fixtures/f.nix`, one per output kind);
- `mes-src-closure.json`, the closed 58-derivation sub-closure of `mes-src-0.27.1`, extracted from the real 3,503-derivation NixOS closure of the S1/S6 spike. It includes input-addressed and fixed outputs, a multi-output derivation and input sources, and is re-encoded with sorted keys and unchanged content.

The full 14 MB closure isn't committed. `TestDecodeFullSpikeClosure` runs over it when `STRATA_DRV_CLOSURE` and `STRATA_DRV_CLOSURE_TOP` are set; it is skipped otherwise. Run locally against `/tmp/strata-spikes/t2.json`, it decoded all 3,503 derivations.

**Tests (unit):**

| Test | Covers |
|---|---|
| `TestDecodeRealClosure` | the real 58-derivation sub-closure: count, kinds, multi-output, sources |
| `TestDecodeOutputKinds` | pinned fixtures accepted: fixed (`flat`, SRI), `__noChroot` in env, structured attrs (`__noChroot`, `requiredSystemFeatures`). Floating, deferred and impure: `TestUnsupportedOutputKindsRefused` (N14) |
| `TestDecodeClosureRefusals` | 34 mutations of the real closure plus 6 textual ones and 5 wrong tops, each refused `refused-schema`. The test logs each reason, and each case was checked to fail for the reason it names. Cases include: unknown or missing keys at every level; version 3, `"4"` and 4.5; name differing from the key; older-schema and dynamic `inputs.drvs`; an input using a nonexistent output or none; a missing dependency; an extra derivation outside the closure; output forms with extra keys, a `.drv` path or the store dir; fixed method `text` or `git`, a hex, sha1 or wrong-length hash; a fixed derivation with two outputs; mixed kinds; no outputs; malformed structured options; duplicate keys; trailing data; truncated JSON |
| `TestDerivationOptions` | env `"1"`, `""` and `"true"`; whitespace-separated features, including `recursive-nix`; structured `true` and `false`; structured attrs ignoring env; structured features |
| `TestPackageIsPure` | non-test sources import only allowlisted standard-library packages: no `os`, `os/exec`, `net`, `syscall` or Strata package |

### Gates

Matrix row S6 (decoder, dry-run and monitor tests, "unit + VM") stays
**PENDING**. Its unit part now exists; its VM part does not. S1 and K5 stay
PENDING: no VM or spike was run in this increment.

### Review decisions (N14–N18)

| # | Section | Decision | Implementation and tests |
|---|---|---|---|
| N14 | §4, §5.1, §13.1 | **Accepted: `refused-schema`.** It is used consistently for floating, deferred and impure outputs. They are rejected during schema validation, before planning, root registration or any build. They are never realised, never classified as build failures, and distinguishable from execution outcomes and from other refusals. | `DecodeClosure` recognizes each kind, then refuses it wherever it is in the closure. `TestUnsupportedOutputKindsRefused`: floating and impure (pinned fixtures), a deferred top over a floating input, and a deferred output deep in the real closure, each `refused-schema` naming the kind; each kind recognized as such. `TestRefusalCodesDistinct`: refusal codes are unique and never equal a state or outcome. *Folded into the addendum:* §4 bullet, and a new authoritative refusal-code table in §13.1 (also `hostbuild.RefusalCodes()`). That no build starts is shown at unit level (the decoder returns before anything else can run); the integration test that no client starts belongs to 5b-6/5b-7. |
| N15 | §4 | **Accepted.** Nix's derivation-type invariants are schema rules; invalid or unsupported structures are refused, never normalized. Validation is aligned with the pinned Nix. | `TestDecodeClosureRefusals`: mixed kinds, fixed with two outputs, empty, duplicate or nonexistent input outputs, duplicate sources |
| N16 | §4 | **Accepted.** Nix's option parsing is matched exactly. `env.__noChroot = "true"` is not the boolean true. | `TestDerivationOptions`: env `"1"`, `""` and `"true"`; whitespace-separated features; structured `true`, `false` and absent; structured attrs ignoring env; malformed structured values refused (`TestDecodeClosureRefusals`) |
| N17 | §4, §5.3 | **Accepted.** Names are validated with Nix's store-name grammar, so invalid names can't enter B or a root registration. | Decoder grammar for keys, sources and output paths (`baseNamePattern`); `TestDecodeClosureRefusals` (bad paths, `.drv` outputs, store dir in a base name); `ValidStorePath` used by `ExpectedRoot` |
| N18 | §4 | **Accepted provisionally, evidence retained.** The hash and method consistency holds for the pinned Nix and the tested closure only, and is not generalized. A different valid form met later is investigated against the pinned source before validation changes. | `mes-src-closure.json` fixture and `TestDecodeRealClosure` are kept; `TestDecodeFullSpikeClosure` reruns the full 3,503-derivation closure when provided |

## Increment 4: stage 5b-5 (daemon attestation producer, reader, NixOS drop-in)

Prerequisites: K3 and K4, both done ([D], verification document §15). K5–K7 are
untouched. Root registration and build execution remain disabled, and the
registration activity-type allowlist stays empty (N12).

**Code:**

- `internal/nixattest`, a new package:
  - `document.go`: schema `strata-nix-attest/1`, strict decoder, `IdentityMatches` (N19).
  - `nixconfig.go`: allowlisted values and `CheckSettings`.
  - `context.go`: environment rules, `/proc/<pid>/stat`, the §10.4 window, systemd `Environment=`.
  - `sources.go`: §10.3 tracking.
  - `producer.go`: `Produce`, `DaemonBinary` (N20), `VerifyCurrent`, `Publisher`.
  - `reader.go`: `Read`, `CheckUntrusted`.
  - `linux.go`: the real system, and `ConfigShowArgs` (N21).
  - `commands.go`: the commands below.
- `strata-host nix-attest [--invalidate]`: the producer, root only (N22).
- `strata-controller check-nix-attestation`: the reader as a diagnostic, changing nothing. 5b-7 will call `Read` directly.
- `nix/modules/gitops/nix-attest.nix`: `strata.gitops.nixAttestation.enable` (default off). When on:
  - `nix-daemon.service` gets `Type=exec`, `ExecStartPost=-strata-host nix-attest --nix-package <nix.package.out> …` and `ExecStopPost=-… --invalidate`;
  - tmpfiles creates `/run/strata-nix-attest`, root:strata-controller 0750;
  - assertions require gitops and Nix.

  It makes no trusted-user change, sets no `User=` on the daemon, and changes no other unit. The controller keeps its sandbox, including `ProtectProc=invisible`.
- `flake.nix`: the `nixos-nix-attest` check; `internal/hostbuild/testdata` added to `goSrc`.
- `docs/development/README.md`: a row for the VM test.

**Producer** (root; §10.2 as revised). It invalidates first. Then it requires:

- `$INVOCATION_ID` and `$MAINPID` equal to systemd's `InvocationID`, `MainPID` and `ExecMainPID`;
- the daemon binary `realpath(<nix.package>/bin/nix)`, `ExecStart` = `<its package>/bin/nix-daemon` resolving to that binary, and `/proc/<pid>/exe` = that binary (polled up to 2 s);
- `cmdline` exactly `nix-daemon --daemon`;
- start ticks within the §10.4 window of `T_mono`;
- the environment allowlist, with forbidden names including `NIX_CONFIG_HOME`, and `PATH` equal to the unit's;
- sources with every ctime ≤ `T_real`.

It runs `<nixbin> --extra-experimental-features nix-command config show --json` with the daemon's exact environment and keeps only allowlisted values. It re-checks sources, unit properties, `exe`, start ticks and boot ID. Then it publishes: an `O_EXCL|O_NOFOLLOW` 0600 temporary file, fsync, fchown, fchmod 0640, **a final identity check against the current unit (`VerifyCurrent`)**, rename, directory fsync. Any failure leaves nothing and exits 1, with messages that carry no values.

**Reader** (controller, inside `ProtectProc=invisible`). It runs the file checks (`O_NOFOLLOW`, regular file, root:strata-controller 0640, ≤ 64 KiB, strict schema, `complete`) and then **the N19 identity contract (addendum §10.4)**. It also requires:

- the configured package, the recorded daemon binary and `ExecStart` related as in §10.2 step 2;
- allowlisted environment names, and source ctimes ≤ `T_real`;
- the §10.5 values;
- cgroup corroboration;
- the controller's own `nix store info --json` reporting `"trusted": false`.

`ReaderSystem` has no method that reads a process's `/proc` entry, and a test asserts that. There is no fallback, and no defaults or previous attestations are used.

### Review decisions (N19–N27)

| # | Decision | Implementation and tests |
|---|---|---|
| N19 | **Option (b) accepted; `ProtectProc=invisible` preserved.** The root producer verifies the daemon's PID and process start time against `/proc` and records systemd's identity. The reader compares that with the current unit and never reads the daemon's `/proc`. `InvocationID` alone is insufficient; PID and timestamp relationships are checked. *Exact contract folded into addendum §10.4 (table) and §10.2 steps 2, 7, 8, §10.5.* | `IdentityMatches` and `VerifyCurrent`; `TestN19Identity` (matching current invocation; restart between observation and publication refused with nothing published; systemd unavailable at publication; no final check refused; stale after restart); `TestReaderRefuses`: changed `InvocationID`, `MainPID`, `ExecMainPID` (alone and together), daemon not running, `T_mono` or `T_real` changed or missing, systemd unavailable, rebooted; recorded start ticks or offset inconsistent, recorded ticks, `T_mono`, `ExecMainPID` or boot ID missing; recorded invocation missing (direct); `TestProduceIncomplete`: PID reused mid-observation (start ticks changed); `TestReaderHasNoProcAccess`. Mutations removing the reader's start-time consistency check or the producer's ticks re-read are caught. **VM:** the reader accepts inside `ProtectProc=invisible` while `/proc/<MainPID>` is invisible to the controller (and visible to root) |
| N20 | **Accepted.** Both the configured wrapper (`nixPackage`) and the resolved daemon binary (`daemonNix`) are recorded. The relationship wrapper → `bin/nix` → `<nixbin>`, `ExecStart` = `<package of nixbin>/bin/nix-daemon` → `<nixbin>`, `exe` = `<nixbin>` is enforced by both sides; arbitrary mismatches are refused. | Producer: `ExecStart` naming the wrapper, `bin/nix` unresolvable or outside a store package, the unit's `nix-daemon` resolving elsewhere, `exe` being the wrapper's link. Reader: package resolving elsewhere now, `ExecStart` package differs, `nix-daemon` resolving elsewhere, recorded daemon binary differs. **VM:** pinned wrapper `…1p23…` resolved to `…6nq4…`, accepted |
| N21 | **Accepted.** `--extra-experimental-features nix-command` is a required invocation detail; validation semantics are unchanged. | `TestConfigShowArgs` (exact arguments); **VM:** the pinned binary ran with them and the attestation was published (exact invocation against the pinned version) |
| N22 | **Accepted.** The producer is a `strata-host` subcommand; it refuses unless `euid` is 0, before touching anything. | `TestProducerRequiresRoot`; **VM:** `mallory` and the controller each run it and get "must run as root", with the published file unchanged |
| N23 | **Accepted.** `NIX_CONFIG_HOME` is named in the forbidden list. A dangling include symlink is incomplete evidence. | `TestIncludeCases` (`NIX_CONFIG_HOME`; valid include; missing optional, recorded as missing; missing mandatory; dangling symlink; unreadable), `TestDanglingSources`, `TestProduceIncomplete` ("sources change mid-observation" for an include changing during collection). *Folded into addendum §10.2 step 3* |
| N24 | **Deferred to 5b-4.** The reader's direct `nix store info --json` is temporary and moves behind `nixexec` (Shared, §2.2 row 8) in 5b-4. No second execution mechanism is built in 5b-5. | Pending (see Status) |
| N25 | **Accepted provisionally.** `builders`, hooks and `store` are recorded as booleans only. `sandboxPaths`, `experimentalFeatures` and `trustedUsers` are recorded as values. `buildHookIsDefault` means exactly `[<nixbin>, "__build-remote"]`. `storeDefault` means `store` ∈ {`auto`, `local`}. [D] VM: NixOS renders `builders = null` as empty. | `TestDeriveAndCheckSettings` (21 violations, one each, plus an accepted case) |
| N26 | **Accepted provisionally.** `CLK_TCK` is taken as 100 (`USER_HZ`). The clock offset is read with raw `clock_gettime`. | `TestParseStatAndStart` (window boundaries); the VM producer's window held on every daemon start |
| N27 | **Accepted provisionally.** The option is off by default. When on, `nix-daemon.service` changes from `Type=simple` to `Type=exec`, which keeps socket activation working (K3; VM). | Module evaluation ("off by default; nix-daemon unchanged"); VM socket activation |

### Tests and commands

| Level | Command | Result |
|---|---|---|
| Unit | `nix develop -c make test test-race` (in `internal/nixattest`: `TestProduceIncomplete` 44 cases, `TestReaderRefuses` 22 system and 15 document cases, `TestReaderFileChecks` 11 plus a wrong group, `TestN19Identity`, `TestIncludeCases`, and the rest) | pass, 22 packages |
| Lint | `nix develop -c make fmt-check lint` | 0 issues |
| Module evaluation | `nix build path:$PWD#checks.x86_64-linux.module-eval` | 162/162 (9 attestation cases) |
| VM | `nix build path:$PWD#checks.x86_64-linux.nixos-nix-attest` | 12/12 subtests (below) |
| Regression | the non-VM flake checks; `checks.nixos-gitops` | pass |

**VM subtests:** every reader run is inside the controller's sandbox with `ProtectProc=invisible`.

1. Unit wiring.
2. Publication: root:strata-controller 0640 in 0750, bound to the invocation; settings, sources, only `config.json` present.
3. Secret exclusion: the file, `access-tokens`, the whole boot journal, the reader output.
4. **Reader accepted without the daemon's `/proc` entry.** `/proc/<MainPID>/stat` exists for root and not for the controller; `mainPid` = `execMainPid` = `MainPID`; `nix store info` reports `trusted: false`.
5. Producer root only.
6. Access: another user can't read, the controller can't write or restart the daemon.
7. Tampering: symlink, mode 0644 and a stale copy restored after a restart are refused; a leftover temporary file is removed at restart.
8. Stop invalidates; socket activation republishes.
9. `NIX_CONFIG` in the daemon environment: no attestation, the daemon works.
10. A configuration change without restart is still accepted (by design); after a restart, accepted again.
11. `use-cgroups = true`: published as derived; the `nix-daemon` child cgroup is present and the daemon absent from the service's `cgroup.procs`; refused. After reverting, the child cgroup is removed and the attestation accepted.
12. The controller's own view lacks the secret.

The new files are untracked, so flake checks ran through `path:$PWD#…`. `make vm-test` and `make nix-check` use `.#` and will see them only once they are added to Git.

## Increment 5: stage 5b-3 (T4 lock observation)

Prerequisites: K1 and K2 (done), K7 (accepted 2026-11-29, verification
document §17 "Review outcome"). K5 and the K6 correction are not used. Root
registration and build execution remain disabled; the registration
allowlist stays empty (populated in 5b-4).

**Code:**

- `internal/hostbuild/locks.go` (pure; `TestPackageIsPure` still holds):
  - `LockPath`, `PlannedLocks`: the lexical `L(o) = <realStoreDir>/<base(o)>.lock`, for every output of every build-set derivation, including unrequested outputs. Nothing is resolved.
  - `ParseProcLocks`: the §8.3 grammar, strict.
  - `MountDevice`: the single `mountinfo` entry for a mount ID → `maj:min`.
  - `ObserveT4`: §8.3 steps 1–6 and D13 (§8.4) over a `LockSource`, returning the existing `T4Observation` evidence type. It never returns an error; every failure is "not established" with a reason.
- `internal/hostbuild/lockobs` (Linux, amd64 and arm64): `Source`, the real `LockSource`. It opens the store directory `O_PATH|O_DIRECTORY|O_NOFOLLOW`; `statx` (raw syscall, since the `syscall` package lacks it) with `AT_EMPTY_PATH` and `AT_SYMLINK_NOFOLLOW`, mask `TYPE|INO|MNT_ID`; reads `/proc/self/mountinfo`; and does one 1 MiB `read()` of `/proc/locks` plus a probe `read()`. It interprets nothing.

Nothing calls either yet. Wiring into the re-observation window (§2.1), the attested `realStoreDir` and the `PLAN` record belongs to 5b-6, 5b-4 and 5b-7.

**Interpretations for review:**

| # | Point | Interpretation |
|---|---|---|
| N28 | §8.3 step 2: O1 and O2 differ on the store device | Treated like a step 3 census change: the attempt is repeated, sharing the same budget of at most 3 attempts in all, then not established. The result still always rests on an identical pair. Entries are compared as a multiset **without the ordinal**, because unrelated locks renumber lines. |
| N29 | Test 13, mount information changing | Each census pass (step 1 and step 3) re-reads `mountinfo` and re-resolves the store mount. The store directory's mount ID, its `maj:min`, and every lock's presence, inode, type and mount ID must be identical across the two passes, or the attempt is repeated. A pass in which the mount ID is ambiguous or absent is not established, with no repeat. |
| N30 | Grammar tokens | Type tokens are exactly those of §8.3. The mode (`ADVISORY`, `MANDATORY`, `ACTIVE`, `BREAKING`, `BREAKER`) and access (`READ`, `WRITE`, `UNLCK`) tokens come from the kernel's `lock_get_status` [S]; the kernel source is not pinned locally. A `<none>:0` device, which the kernel prints for a lock without an inode, is outside the grammar, so the observation is malformed. Nested waiters (extra spaces before `->`) are accepted. |
| N31 | Missing lock vs. B1's "fail closed for … missing" | A missing lock is never sufficient by itself, but it is not an outright refusal: it follows D13 (§8.4), "not held" only with **no** entry on the store device, as the addendum specifies. It is recorded `present: false, held: false`, with the D13 reason. |
| N32 | Store directory checks | The store directory's `statx` also requests `STATX_TYPE` and must be a directory. A symbolic-link store directory fails the `O_NOFOLLOW` open. |
| N33 | `stx_dev` | `stx_dev` is recorded in `Statx.Dev` for diagnosis only. A fixture shows an entry on `stx_dev` (0:33) is **not** matched, while the mount device's (0:32) is. |

**Tests:**

| Level | What | Result |
|---|---|---|
| Unit (fixtures) | `TestLockPathLexical`; `TestPlannedLocksAllOutputs` (two outputs incl. unrequested; refusals); `TestParseProcLocksGrammar` (every type, waiters, pid −1, `EOF`, 19 malformed forms); `TestMountDevice` (ambiguous, absent, malformed, truncated); `TestObserveT4Matching` (regular, symlink, unrequested `dev` held; idle; foreign device same inode; `stx_dev` never used; symlink target's lock irrelevant; waiter; any type); `TestObserveT4MissingLocks` (D13: none on device → not held; another lock, waiter, unlinked inode → not established); `TestObserveT4StatRefusals` (symlink, directory, fifo, socket at `L(o)`; masks; mount mismatch; statx, mountinfo failures); `TestObserveT4ProcLocksValidity` (EACCES, second read data, ≥ page, exactly a page, malformed); `TestObserveT4CensusChanges` (O1≠O2 persistent and transient, renumbering only, L4, L5, type change, `maj:min` and mount ID change, mount becoming ambiguous; attempt counts asserted); `TestObserveT4RefusesInvalidPlan` | pass |
| Mutation | removing: held matching; D13; the second-read check; the census comparison; the O1=O2 comparison; the mount-ID check; plus association by `stx_dev`; page bound off by one | all 8 caught |
| Real kernel (developer workstation, kernel 6.18.55; **not VM or physical evidence**) | `lockobs`: `TestStatCensusReal` (regular, missing, symlink at `L(o)`, store-directory symlink refused); `TestHeldFlockReal` (a held `flock` found by mount `maj:min` + `stx_ino`); `TestReadProcLocksSingleRead` | pass. The test filesystem's `stx_dev` (0:37) differed from its mount's `maj:min` (0:33). `/proc/locks` was 5,455 bytes, and the first 1 MiB `read()` returned 4,079: the observation was correctly refused, consistent with K1 |

**Not covered by 5b-3:**

- L1–L5 in the VM during and after real builds. Those need the observer wired to a build (5b-6).
- The controller's `SystemCallFilter` allowing raw `statx`. K2 and K7 ran it in the sandbox from Python; the Go path is a 5b-6 VM test.
- arm64 was compiled (`go vet`) but not run.
- P1 (hv-02, ext4) is PENDING and is not represented by any of the above.

### Increment 5 verification follow-up (2026-11-29)

The 5b-3 implementation was accepted at unit level. This follow-up changes
no production code (`internal/hostbuild/locks.go` and `lockobs` are
unchanged). It adds:

- the test-only driver `tools/lockprobe`;
- the VM test `nixos-lock-observation`;
- the record below.

#### `/proc/locks` support boundary

**Authoritative source [C].** Linux 6.18.64, the kernel of the pinned nixpkgs `2786a2a7`, from `linux-6.18.64.tar.xz` (`/nix/store/9r9i9w375zw6lrys1yml06wdkq9sd4v3-…`):

- `fs/locks.c`: `lock_get_status` (2765–2850), `locks_show`, `locks_translate_pid`, and `locks_start`/`locks_next`/`locks_stop` (2942–2965);
- `fs/seq_file.c`: `seq_read_iter`.

**Evidence by kernel and architecture:**

| Kernel | Arch | Evidence |
|---|---|---|
| 6.18.64 | x86_64 | [C] source above; [D] VM (K1, K2, K7 spikes; `nixos-lock-observation`) |
| 6.18.55 | x86_64 | developer workstation only: real `/proc/locks` parsed by `ParseProcLocks` (84 lines); not a supported target |
| 6.18.x | aarch64 | **not checked** at runtime on arm64 hardware; see "arm64" below |
| any other | any | **not checked**; no support is claimed |

**Grammar accepted** (whitespace-separated, one line per entry, content empty or ending in LF):

`<n>: [-> ]<TYPE> <MODE> <ACCESS> <pid> <maj>:<min>:<ino> <start> <end>`

The source's meaning of each field:

| Field | Source meaning [C] | Parser |
|---|---|---|
| `<n>:` | ordinal (`iter->li_pos`); a waiter repeats its blocker's ordinal | decimal; not compared |
| `-> ` | waiter (blocked request); depth `d` prints `d-1` spaces before `-> ` | accepted at any depth |
| TYPE | `POSIX` (FL_POSIX), `OFDLCK` (FL_POSIX\|FL_OFDLCK), `ACCESS` (FL_POSIX\|FL_ACCESS), `FLOCK`, `LEASE`, `DELEG` (leases and delegations), `UNKNOWN` | accepts `FLOCK POSIX OFDLCK LEASE DELEG` and also `BREAKING` (see N34); **refuses** `ACCESS` and `UNKNOWN` |
| MODE | POSIX/OFD: `ADVISORY`, or `*NOINODE*` with no inode; FLOCK: `ADVISORY`; lease: `BREAKING` (being broken), `ACTIVE` (has a file), `BREAKER`; `UNKNOWN` | accepts `ADVISORY ACTIVE BREAKING BREAKER` and also `MANDATORY` (see N34); **refuses** `*NOINODE*` and `UNKNOWN` |
| ACCESS | `WRITE` (F_WRLCK), `READ` (F_RDLCK), otherwise `UNLCK` (for leases, the target lease type) | `READ WRITE UNLCK` |
| pid | `-1` for OFD; a negative value for remote locks; otherwise the owner's PID **translated into the PID namespace of the `/proc` mount** | `-1` or a non-negative decimal; any other negative value **refused** |
| dev:ino | `%02x:%02x:%lu` of `i_sb->s_dev` and `i_ino`; `<none>:0` without an inode | hex:hex:decimal (any hex length); `<none>:0` **refused** |
| start end | POSIX/OFD: `%Ld EOF` or `%Ld %Ld`; others `0 EOF` | decimal; `EOF` or decimal |

Anything else makes the observation malformed and T4 not established: an unknown token, a wrong field count, a missing final LF, an empty line, or a doubled `->`. The parser is not loosened for unverified formats.

**Consistency [C].** One `read()` runs `locks_start` … `locks_stop` while holding `percpu_down_write(&file_rwsem)` and `blocked_lock_lock`. Every lock change takes `file_rwsem` for read, so the records in one read are one consistent snapshot. The read goes into a seq_file buffer of `PAGE_SIZE`, which `seq_read_iter` grows only when a *single* record overflows it, and it stops at the first overflow. So one read covers at most about a page. The next read re-enters at a record *position*, taking a new snapshot. This is why the §8.3 rule (one read, next read 0 bytes, content shorter than a page) is exactly "a single consistent snapshot". It also explains K1's misses and duplicates across reads. This upgrades addendum §21 item 3 ("kernel-source confirmation … not available") to [C] for 6.18.64.

**New finding: PID-namespace visibility [C].** `locks_show` **omits** every lock whose owner PID translates to 0 in the PID namespace of the `/proc` superblock (`locks_translate_pid(...) == 0 → return 0`). That covers:

- owners not visible in that namespace;
- outside the initial namespace, an owner that has exited while the open file description it locked lives on in another process.

A reader whose `/proc` belongs to a non-initial PID namespace can therefore miss held locks and report T4 established wrongly. Observed: inside the Nix build sandbox (its own PID namespace), the `lockobs` unit test saw a small `/proc/locks` and an established observation, where the workstation itself had 84 entries. The controller today has no PID namespace of its own; `ProtectProc=invisible` mounts a new procfs instance in the initial namespace, and the VM test saw the daemon's locks. **5b-3 does not check this precondition.** See N36.

**Future kernel changes.** On a nixpkgs bump that changes the kernel:

1. Diff `lock_get_status`, `locks_show`, `locks_translate_pid`, the `locks_*` seq operations and `seq_read_iter` against 6.18.64.
2. Re-run `nixos-lock-observation`, plus P1 on hardware.
3. Extend the grammar only with tokens that appear in that source, with a fixture test each.

Until then, an unknown token fails closed. A version guard is proposed (N35).

**Proposals for review** (decided 2026-11-29: N34 and N35 accepted; N36 accepted as a mandatory hard gate with the stricter requirement that namespace identity, not `NSpid` or `/proc/self`, decides; implemented in Increment 6):

| # | Proposal |
|---|---|
| N34 | Tighten the token sets to exactly what 6.18.64 prints: drop type `BREAKING` (a lease *mode*) and mode `MANDATORY` (not printed since mandatory locking was removed). Both currently count as lock entries, so accepting them never establishes T4, but it accepts an unverified format. Tests: a fixture each → malformed. |
| N35 | Record the running kernel release (`uname(2)`) in the T4 evidence, and treat T4 as not established unless it is a release whose `/proc/locks` format was verified as above (initially 6.18.64). Like the §5.3 Nix version guard. |
| N36 | **Precondition for T4:** the reader's `/proc` must be in the initial PID namespace. Proposed check, fail closed, before each observation: `/proc/self/status` `NSpid:` has exactly one value (the process is in the initial namespace), **and** `readlink("/proc/self")` equals `getpid()` (the `/proc` mount belongs to the reader's namespace). Tests: a fixture each; VM: the controller unit passes; a unit with `PrivatePIDs=yes` (if available in systemd 262) or `unshare --pid --mount-proc` is refused. Until decided, this is an **open gap** in 5b-3 behaviour, mitigated only by the controller's unit having no PID namespace. |

#### Bounded read-until-EOF: assessment

**Recommendation: don't adopt it for T4.** Keep the accepted single-read rule.

**Why.** Each `read()` is a separate snapshot positioned by record index (see Consistency). Concatenating reads until EOF joins snapshots taken at different times. A record removed between reads shifts later records, so a lock held throughout can be **missed**; one added can cause duplicates. This is [C] for 6.18.64 and was [D] in K1, where 293 of 298, 126 of 126 and 306 of 321 multi-read observations missed or duplicated continuously held locks.

A design would need the following, and the last point defeats it:

- a hard maximum (e.g. 1 MiB) with overflow refused;
- reads until a 0-byte read, with `EINTR` retried only before any data and any other error refused;
- strict parsing of the joined text, with records split across reads rejoined;
- the same O1/O2 and census bracketing.

Even with all of that, two identical multi-read observations do not prove that no record shifted, because the kernel exposes no generation counter. Equality is necessary but not sufficient. The O1 = O2 rule therefore can't repair it, and the observation would be best effort, not evidence.

**Consequence.** On a host whose `/proc/locks` regularly reaches a page (about 80 entries), T4 is not attainable. P1(b) decides whether hv-02 is such a host (addendum §8.4, D13 attainability). If it is, the remedy is a different, evidenced T4 design, decided separately (for example, observation from a context that can enumerate the daemon's own lock-holding descriptors). It is not a weaker read. No implementation change was made.

#### Controller sandbox: raw `statx` and the store open (B3)

**VM test** `nixos-lock-observation` (`nix/tests/nixos/lock-observation.nix`). The real Go implementation runs as `strata-controller.service` itself. A runtime drop-in replaces only `ExecStart`, `Type` and `Restart`. `systemctl show` of 27 sandbox properties (including `SystemCallFilter`, `SystemCallErrorNumber` (kill), `ProtectProc=invisible`, `User`, `NoNewPrivileges`, `CapabilityBoundingSet`, `RestrictNamespaces`) is asserted identical before and after the drop-in. While running, the probe process had:

- `Uid` 997 (strata-controller);
- `NoNewPrivs: 1`;
- `Seccomp: 2`.

No `status=31/SYS` appeared in the journal.

**Results (run 2026-11-29, executed, not cached):**

- `/nix/store`:
  - `statx` mask included `TYPE|INO|MNT_ID` (`0x173f`);
  - type directory;
  - inode equal to root's `stat`;
  - mount ID resolved through the sandbox's own `mountinfo` to `0:34`, equal to root's `mountpoint -d`;
  - here `stx_dev` was also 0:34, so this VM store doesn't show the overlay split K7 showed.
- Store-directory errors:
  - a symlink as store directory → `ENOTDIR` (`O_DIRECTORY|O_NOFOLLOW`);
  - missing → `ENOENT`;
  - a regular file → `ENOTDIR`;
  - a lock name inside a root-only 0700 directory → `EACCES` from `statx` (the `O_PATH` open itself succeeds), and `ObserveT4` is not established.
- Lock-path types: a symlink, a directory, a regular file and a missing name were each reported with the right type. Through `ObserveT4`, a symlink or a directory at `L(o)` → "not a regular file", not established.
- `/proc/locks` was readable under `ProtectProc=invisible` (141 bytes idle).
- No seccomp denial occurred, so no filter change is needed or proposed.

#### L1–L5 during real builds (B4)

**Same VM test.** Builds ran through the daemon as an unprivileged user. The probe sampled every 50 ms in the controller unit, while root recorded `/proc/locks` every ~20 ms as ground truth. **Invariant checked on every sample:** if the root snapshots immediately before and after a sample both show a planned lock's device and inode held, the sample must report that lock held and T4 not established. Violations: **0** in every phase.

| Phase | Samples | Result |
|---|---|---|
| L1 regular output | 467 | lock seen held (114 samples); final: established after release |
| L2 symbolic-link output | 466 | lock seen held; final established; the output is a symlink resolving elsewhere |
| multiple outputs, only `out` requested | 467 | **both** `out` and the unrequested `dev` locks seen held; final established |
| L3 dependency, plan = top output only | 557 | 149 samples "missing … (D13)" while the dependency's lock was held; top lock seen held later; final established |
| L4 (lock created and deleted around observations) | — | covered by L1–L3: every lifecycle went absent → held → deleted across samples |
| census churn: an entry held 5 s / released 2 s plus two 30 ms churners on existing store files | 1,012 | the long-held entry was in 261 of 351 truth snapshots; **0** samples established while it bracketed the sample; 992 D13-blocked; 20 established in gaps |
| oversize `/proc/locks` (120 locks on tmpfs, 6,159 bytes) | 1 + 1 | "needed more than one read", not established; after release, established |

**Notes:**

- Unlike K7 (0 samples), 1–3 samples per build were established while the *client* still ran. These fell after the daemon released the locks, and the ground-truth invariant held. This is expected: T4 is an instantaneous observation of the planned locks, and it is never used to infer T1, T2 or T3. A missing lock was never treated alone as evidence that a worker or builder stopped; D13 applied.
- **L5** (an inode replaced between `statx` and `/proc/locks`) and ambiguous `mountinfo` (two entries with one mount ID) can't be produced deterministically in a VM. They remain covered by fixtures only (`TestObserveT4CensusChanges`, `TestMountDevice`).
- The probe doesn't report how many attempts an observation used, so whether the churn phase triggered repeats is not observed.
- The VM store is an overlay/virtio store, not ext4: **not P1**.

#### arm64

The `lockobs` and `hostbuild` test binaries were cross-compiled (`GOARCH=arm64`) and run under `qemu-aarch64` 11.1.2 user emulation on the x86_64 workstation: all tests pass. That includes the real `statx` syscall 291 with the arm64 struct layout, translated by qemu to the host kernel. This is **emulated evidence only**: neither an arm64 kernel nor arm64 hardware was used. **arm64 runtime: PENDING.**

#### P1

Physical ext4 validation on hv-02: **PENDING** (hardware not used in this increment). None of the workstation, VM or qemu evidence substitutes for it.

## Increment 6: N34–N36 (T4 parser tightening, kernel support guard, PID-namespace gate)

Scope: the authorised corrections to the accepted 5b-3 code only. Not
wired into build execution; 5b-4 and 5b-6 not started; the read strategy,
D13, the census bracketing, K5, N19 and `ProtectProc=invisible` unchanged.

**Code:**

- `internal/hostbuild/locks.go`:
  - N34 token set.
  - `LockSource.Environment()`; `ProcLocksRead.ProcDev`.
  - `ObserveT4(src, dir, plan, cfg T4Config)`. Each attempt checks the prerequisites before step 1 and after step 3; they must be equal. Every `/proc/locks` read must come from the checked procfs instance.
- `internal/hostbuild/t4prereq.go` (pure):
  - `VerifiedKernels()` (one entry: 6.18.64 x86_64, build-id and store path).
  - `HostKernel` and `DecodeHostKernel`; `ParseBuildID` (strict ELF notes).
  - `checkKernel` (N35); `checkPIDNamespace` (N36).
- `internal/hostbuild/lockobs`:
  - `Environment()`: `uname`, `/sys/kernel/notes`, one `/proc` `O_PATH|O_NOFOLLOW` descriptor with `fstatfs`/`fstat`, `readlinkat("self")`, `self/ns/pid`, `self/status`.
  - `ReadProcLocks` opens `locks` from that descriptor kind and reports its `st_dev`.
  - `ReadHostKernel` (store-resolved, root-owned, strict).
- `nix/modules/gitops/default.nix`: `/etc/strata/kernel-identity.json` (schema, `modDirVersion`, machine, kernel store path) when gitops is enabled.
- `tools/lockprobe` (test only): `env` and `proclocks` modes; `-host-kernel`.
- `nix/tests/nixos/lock-observation.nix`: the N35 and N36 subtests.

**N36 source analysis ([C] Linux 6.18.64):**

| Question | Answer |
|---|---|
| Namespace of the controller's `/proc` | The procfs superblock's `pid_ns` is the mounter's active namespace (`fs/proc/root.c` `proc_init_fs_context`, or a descendant through the new `pidns=` option). systemd mounts `ProtectProc=invisible`'s procfs while setting up the unit; without `PrivatePIDs=` that is the initial namespace. [D] VM: `self/ns/pid` inode `0xEFFFFFFC`, `/proc/self` = `getpid` |
| Daemon's namespace | Initial, by default; [D] with `PrivatePIDs=yes` on `nix-daemon.service`, `0xf000025a` |
| Lock owners | Output locks are `flock(2)` by the daemon's per-connection worker (`flock_make_lock`: `flc_pid = current->tgid`, the global TGID). Builders run in their own PID namespace; their locks are listed under the same rule |
| What `/proc/locks` shows | `locks_show` returns early when `locks_translate_pid(…, proc_pidns) == 0`. In the initial namespace the translation is the identity (positive PIDs never 0; exited owners still shown), so every local lock is listed. Elsewhere, owners not visible there are hidden |
| Settings that can create a mismatch | `PrivatePIDs=` on the observer (tested: hides locks; refused); a procfs bind-mounted from another namespace (refused: `/proc/self` wouldn't resolve); containers. `PrivatePIDs=` on the daemon doesn't (tested) |
| Single `NSpid` in a nested namespace? | Yes: `NSpid` lists numbers from the procfs namespace's level to the task's (`fs/proc/array.c`), so a nested task with its own procfs shows one value. [D] VM: `NSpid 1` |
| `/proc/self` = `getpid()` | Shows only that the procfs namespace and the active namespace agree on the task's number (consistency). Combined with an initial-namespace identity it proves that the procfs namespace is the initial one, because an initial-namespace task is visible only there (`pid_nr_ns`) |
| Namespace identity | Inode of `ns/pid` on nsfs; the initial PID namespace's is the uapi constant `PID_NS_INIT_INO` = `0xEFFFFFFC` (`include/uapi/linux/nsfs.h`); dynamic inodes are ≥ `0xF0000000` (`fs/proc/generic.c` `proc_alloc_inum`) |

**N36 design decision.** The invariant is that the procfs instance used for `/proc/locks` belongs to the namespace in which the daemon and its workers are visible. The initial namespace satisfies that for every owner, so the check is on the procfs instance itself (addendum §8.5.2).

- **No attestation change:** the identity is a kernel ABI constant.
- **N37 (proposed, not implemented, for review):** extend the root producer's attestation with `pidNs: {host: ino of /proc/1/ns/pid, daemon: ino of /proc/<MainPID>/ns/pid}`. The reader would require both to be `PID_NS_INIT_INO`, and equal to its own. This is defence in depth: it would refuse T4 when the daemon runs in an unexpected namespace, although its locks stay visible (VM). It changes the attestation schema (`strata-nix-attest/2`) and the producer, so it needs review first.

**N35 identity source.** The host declaration is root-owned store content from the NixOS module. The running identity is `uname(2)` plus the kernel's own build-id from `/sys/kernel/notes`, readable inside the sandbox ([D]).

The build-id was chosen because a release string can't distinguish builds. `kernel.dev` (660 MB) isn't pulled into host builds: the support list carries the build-id, obtained once from `vmlinux` of the pinned `linuxPackages.kernel.dev` (`readelf -n`).

Kernel-change procedure: diff the cited functions against 6.18.64, then run `nixos-lock-observation` and P1, then add one entry with its build-id.

**Tests:**

| Level | Test | Result |
|---|---|---|
| Unit | `TestLockTokensExact` (exact type and mode sets, 11×9×4 combinations; `BREAKING` and `MANDATORY` lines through `ObserveT4` → malformed); `TestParseProcLocksGrammar` (+7 refused lines: `BREAKING` type, `MANDATORY` with FLOCK and POSIX, `ACCESS`, `UNKNOWN`, `*NOINODE*`, pid −7; pid 0 accepted) | pass |
| Unit | `TestParseBuildID` (7 malformed forms), `TestDecodeHostKernel` (9 refusals), `TestKernelSupportGuard`: supported; unsupported release; unsupported package; aarch64; missing host identity; empty list; missing `uname`; missing or malformed build-id; host/observer release or machine mismatch; **same release, different build**; unreadable evidence. Every refusal stops before any `statx` or `/proc/locks` read | pass |
| Unit | `TestPIDNamespaceGuard`: nested namespace inode; not nsfs; missing namespace identity; not procfs; missing procfs identity; `/proc/self` unresolvable, different or malformed; PID missing; `NSpid` two values, different, missing, repeated, malformed, empty; a **held lock invisible to a nested observer** (empty `/proc/locks`, missing lock file) refused by N36, while the same lock from the initial namespace is held; changes between the before and after checks (procfs instance, namespace, PID reuse, kernel build); `/proc/locks` from another procfs instance | pass |
| Mutation | accept `BREAKING`; accept `MANDATORY`; drop: the init-namespace inode check, nsfs magic, procfs magic, `/proc/self` = `getpid`, `NSpid`, the before/after comparison, the procfs-instance tie, the build-id, host vs running, the host requirement | 12/12 caught |
| Workstation (6.18.55, not supported, not VM) | `TestEnvironmentReal` (init inode `0xeffffffc` observed; production list refuses it); `unshare -Urpf --mount-proc`: the nested probe saw 0 of the outer 82 entries, including a held lock (namespace inode `0xf0000e27`) | pass / observed |
| Nix build sandbox (own PID namespace, no `/sys`) | `lockobs` tests: `Environment()` fails closed; every observation not established | pass |
| VM `nixos-lock-observation` (executed) | N35: in the sandbox, release 6.18.64, x86_64, build-id `4c9e95a9…` = the list, declaration = `qpbd6dab…`; another package, another release, a missing file and a copy outside the store all refuse T4. N36: the controller unit in the initial namespace; **with `PrivatePIDs=yes`: namespace `4026532446`, `/proc/locks` 0 entries while root saw the held lock, `NSpid`/`/proc/self` passed, and T4 refused by N36**; the same lock seen held from the initial namespace; a holder in a child namespace (`unshare --pid`) seen held; **nix-daemon with `PrivatePIDs=yes`** (`0xf000025a`): a full build lifecycle, 461 samples, the lock seen held, 0 ground-truth violations, established after release. All earlier subtests (sandbox `statx`, L1–L4, churn, oversize) still pass | pass |

**Remaining concerns:**

1. Locks with owner PID 0 are hidden everywhere ([C]); this doesn't affect Nix's locks, but a store on a filesystem exported to remote lock clients is unsupported (§8.5.2).
2. The kernel's self-reported build-id is trusted (the kernel is in the TCB).
3. N37 is not implemented: the daemon's namespace isn't attested. Visibility doesn't depend on it.
4. Availability: hosts on any other kernel build (or not yet rebooted into the configured kernel) get no T4. This is intended.
5. P1 (ext4, hv-02) and arm64 runtime are still outstanding.

## Increment 7: N36 procfs-instance verification; N34–N36 disposition

No production code changed: the investigation found no flaw in the N36
invariant. The VM test gained one subtest. The documentation records the
decisions.

**Source investigation ([C] Linux 6.18.64; full text in addendum §8.5.2):**

| Question | Finding |
|---|---|
| How a procfs mount gets its PID namespace | `proc_init_fs_context` sets `ctx->pid_ns = task_active_pid_ns(current)`; `proc_parse_pidns_param` (`pidns=`) may select a descendant (needs `CAP_SYS_ADMIN` over it); `proc_fill_super` stores it in the superblock's `fs_info->pid_ns`; `proc_get_tree` → `get_tree_nodev`: a new superblock per mount; `proc_pid_ns(sb)` reads it |
| Can it differ from the observer's namespace | Yes: `pidns=`, a mount made in another namespace, or a bind mount (which keeps the superblock) |
| `/proc/self` through such an instance | `proc_self_get_link`: `task_tgid_nr_ns(current, proc_pid_ns(sb))`; 0 → `ENOENT` |
| `/proc/self/ns/pid` | Reached through `self` (so it fails with it); reports the task's active namespace (`proc_ns_get_link` → `ns_get_path`), not the instance's |
| `/proc/locks` | `locks_show` filters by `proc_pid_ns` of the file's superblock |
| Do the checks reject it | Yes. With the observer in the initial namespace (inode check), `self` resolves only through an instance whose namespace has level 0 (`pid_nr_ns`; levels are parent + 1), i.e. the initial one. Every read is tied to the checked instance by `st_dev`. |
| Exposure in the threat model | Making another instance appear as the controller's `/proc` needs root (mount or unit configuration). That is outside the controller's own capabilities, and is detected anyway. |

**Adversarial test (VM, executed):** subtest "N36 adversarial" in `nixos-lock-observation`.

1. The test created a child PID namespace (`unshare --pid --fork sleep 601`).
2. It mounted a procfs for it from the initial namespace: `mount -t proc -o pidns=/proc/<child>/ns/pid`. The instance listed only PID 1, and root's `readlink self` there failed.
3. Root held a planned lock.
4. Production `lockobs.Source` was run twice: by an observer in the initial namespace with that instance bind-mounted over `/proc` (`unshare --mount` + `setpriv` to the controller UID); and by the real controller unit with `BindReadOnlyPaths=<instance>:/proc`.

Results:
- **Through the instance:** `/proc/locks` was 0 bytes, while root's showed the held lock. Without N36, D13 would have reported the present, unlisted lock as not held. `Environment()` failed with `readlinkat self: ENOENT`, and `ObserveT4` returned not established ("evidence can't be read"), with `procLocksBytes` 0: no `/proc/locks` read by the observation.
- **Control** (same observer, ordinary `/proc`): the lock was seen held.
- **Inverse** (observer in a child namespace, initial procfs): refused by the inode check.

**Mutation:** disabling the prerequisites and the procfs-instance tie in `locks.go` is caught by the unit tests (`TestKernelSupportGuard`, `TestPIDNamespaceGuard`), which run inside the `strata` package build. The VM test therefore never ran against that mutant: VM-level detection of it is **not demonstrated**.

In the adversarial arrangement, two independent reads fail: `self`, and `self/ns/pid` reached through it. No single mutation of `Environment()` short of bypassing the procfs descriptor would make it pass.

**Limits:**
- The observer outside the unit runs without the unit's seccomp filter. The unit variant covers the sandbox.
- The kernel is 6.18.64 x86_64 in a VM.
- Nothing is wired into build execution.

**Disposition:**
- **N34:** accepted.
- **N35:** accepted for 6.18.64 x86_64 with the compiled entry only.
- **N36:** accepted at the demonstrated level (source, unit, VM).
- **N37:** deferred; no `strata-nix-attest/2`.

## Increment 8: the K6 slice of stage 5b-4 (root lifecycle, journal, nixexec)

Authorised 2026-11-29 as a narrowly scoped part of 5b-4, so that K6 could
be verified against production code. **Out of scope:** the planner,
dry-run, realisation, start gate, T1–T3 collectors, Path B,
`recover-root`, controller integration, API and CLI. 5b-6 has not
started.

**Production code:**

| Package / file | Contents |
|---|---|
| `internal/nixexec` (new) | The Nix-execution package for §2.2 rows 4, 6, 7 and 8. It provides the gate (`Shared`, `Exclusive`; `BuildClient` is left to 5b-6); the fixed environment (`PATH=/run/current-system/sw/bin`, `HOME`, `XDG_CACHE_HOME`, `LC_ALL=C`, `NIX_REMOTE=daemon`); no shell; timeouts; bounded output; and guard 6, i.e. `nix --version` 2.35.6 **and** the resolved binary `6nq4…-nix-2.35.6/bin/nix` (`VerifiedClients`). Its roots-query parser reads stdout only and strictly: `<abs link> -> <store path>` or the literal `{censored}`, which the daemon shows untrusted clients for temporary and runtime roots ([C] `libstore/gc.cc:161,211,326,348`); `{temp:…}` (shown only to trusted clients) is refused |
| `internal/hostbuild/registrationstream.go` | The K5 contract, `CheckRegistrationStream` (exactly one each of 0/102/103/104, parent 0, no fields, all stopped, no `result`, no `msg` on success) and `RegistrationActivities` |
| `internal/buildjournal` (new) | §12.2 encoding: canonical body, hash chain anchored to `registration.json`, `head.json`, size-checked appends, torn-tail quarantine and truncation, `journal-corrupt` (never appended to, never truncated), and a strict set of record types. `registration.json` carries `buildId`, `outPath` and `nixClient` for now; the full §3 identity comes with 5b-7 |
| `internal/hostroots` (new) | `RegisterInput` (guards 1, 2, 7 → `ROOT_INTENT` → client → guards 3–5 → `ROOT_CREATED`; on failure Strata's own link is removed and `ROOT_FAILED` written); `Verify` (V plus the automatic entry `nix32(sha1(Lk))`); `Release`; `CleanupTemporary` (§11.7); `Recover` (§11.5.1 → interrupted release → §12.4 settlement → release after a terminal state → §11.5 table → cleanup → `rmdir` of an empty directory no longer needed); `BuildStatus`, `Status`, `Admission` (execution records only → `hostbuild.Admit`). Filesystem access uses `O_NOFOLLOW` descriptor chains of controller-owned directories, `newfstatat(AT_SYMLINK_NOFOLLOW)`, `readlinkat`, `unlinkat`, and `renameat2(RENAME_NOREPLACE)` |
| `internal/faultpoint` (new) | `Hit`, `Is` and `NixWrapper`: no-ops in normal builds; with build tag `faultinject` (test binaries only), SIGKILL at the named boundary, and a Nix command prefix for strace |
| `internal/nixattest/linux.go` | **N24:** `Host.StoreInfo` runs through `nixexec`, so the verified client and the fixed environment are required (previously an empty environment) |

**Interpretations for review:**

| # | Point | Interpretation |
|---|---|---|
| N38 | Release when a created link can't be removed (it is no longer Strata's link) | No `ROOTS_RELEASED`: `RECOVERY {decision: release-incomplete, preserved}` is journaled and the intent stays pending, so after a `RESOLUTION` admission stays blocked (fail closed). |
| N39 | §11.5.1 step 6 and the §11.5 row 2 re-registration | Guard 7 is re-checked immediately before every recovery re-registration, not only in `RegisterInput`. A mutation run showed that recovery would otherwise rely on case ordering, and Nix replaces a link to another store path (K5 G). |
| N40 | A crash after §11.5.1 step 5's unlink, before `ROOT_FAILED` | Settled by step 3 as specified. The reason is `target-invalid` when the last observation was `ROOT_TARGET_INVALID`, otherwise `interrupted-not-created`. |
| N41 | `TMP_CLEANUP` records | A pass that removes nothing and reports the same entries as the last record writes no new record (idempotent recovery). |
| N42 | Temporary-link removal | Rename the candidate to `.strata-rm-<ino>` (`RENAME_NOREPLACE`), re-inspect (same inode, same owner and target), then unlink; otherwise rename it back. A leftover `.strata-rm-<ino>` is removed only if it is still that inode's attributed link. |
| N43 | §12.4 settlement at startup | No `GATE` → `STATE … → FAILED` and `TERMINAL {FAILED, interrupted-before-build}`. `GATE` without `CLIENT_EXIT` → left unchanged and reported ("Path B required", 5b-6); such a build is non-terminal, so admission is `busy`. |
| N44 | §9.3 after `RESOLUTION` | Recovery always runs the release step (`ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`), even when no root remains, because admission reopens only on `ROOTS_RELEASED` after `RESOLUTION`. A unit test found a version that skipped it and kept admission blocked for ever. |

**Test harness:**
- `tools/rootprobe` (test only) calls these packages.
- The `nixos-host-roots` VM test builds it with `-tags faultinject` and runs it **as `strata-controller.service`** (drop-in: `ExecStart`, `Type`, `Restart` and `STRATA_FAULTPOINT` only).
- The two crash points inside the Nix client (before `rename`; after `rename` but before `AddIndirectRoot`) use `strace` injection (`signal=KILL` at the rename; `delay_exit` at the rename, then SIGKILL). ptrace is outside the unit's seccomp filter, so those two registrations run as the controller UID outside the unit, via `setpriv`; their recovery runs inside the unit. strace's `-P` filter did not match the client's `rename` (observed on the workstation), so injection applies to the client's first rename; the test asserts the resulting state, which would fail if another rename were hit.
- GC protection is checked with real liveness: `nix-store --delete <path>` as root refuses a live path, and deletes it otherwise.

**Results** (unit = production code with a fake Nix that reproduces the client's filesystem effects; VM = real daemon and real kills, executed in this increment):

| Case | Fault / scenario | Unit | VM | Final state (VM) | GC (VM) |
|---|---|---|---|---|---|
| RC1 | kill at `root-after-intent` | PASS | PASS (unit sandbox) | `ROOT_FAILED interrupted-not-created`; no link, no entry | collected |
| RC2 | Nix killed at its `rename` (strace) + Strata killed | PASS | PASS (registration outside the unit) | temporary link removed (`TMP_CLEANUP`), `ROOT_FAILED`, directory removed | collected |
| RC3 | Nix killed after `rename`, before `AddIndirectRoot` | PASS | PASS (registration outside the unit) | re-registered: `RECOVERY`, `ROOT_CREATED recovered`; entry → link | **protected** |
| RC4 | kill at `root-after-client` | PASS | PASS | `ROOT_CREATED recovered` | protected |
| RC5 | `ROOT_CREATED` torn (`journal-torn`) | PASS | PASS | tail quarantined; `ROOT_CREATED recovered` | protected |
| RC6 | RC3's state, then GC | PASS | PASS | before recovery the **path was collected despite the link**; then `ROOT_TARGET_INVALID`, link removed, `ROOT_FAILED target-invalid`, nothing recreated | collected (before recovery) |
| RC7 | link → another path | PASS | PASS | `ROOT_MISMATCH` once, entry unchanged, unresolved | collected (an intent never protects) |
| RC8 | entry deleted by root | PASS | PASS | `ROOT_REREGISTERED`, entry recreated | protected |
| Recovery crashes | kills at `recover-after-register`, `-verify`, `-unlink` (VM); constructed states (unit) | PASS | PASS | settled the same way by the next run | protected / collected as expected |
| RS1 | unresolved intent, never started | PASS | PASS | FAILED `interrupted-before-build`; admission **open**; entry kept | — |
| RS2 | UNCERTAIN with a re-registered root | PASS | PASS | admission blocked through re-registration, daemon restart, refused resolve, `RESOLUTION` (release pending) and a crash mid-release; open only after `ROOTS_RELEASED` | protected until released, then collected |
| RS3 | UNCERTAIN plus an unresolved intent | PASS | — | blocked; both reported | — |
| RS4 | `recover-root` not eligible | **PARTIAL**: the unresolved intent is reported; the endpoint itself is 5b-7 (not implemented) | — | — | — |
| RS5 | build-root intent after `CLIENT_EXIT` | PASS | PASS | unresolved, not recovered, not terminal; admission not open | — |
| Cross-product | registration × {never started, FAILED, SUCCEEDED, UNCERTAIN} | PASS | SUCCEEDED and UNCERTAIN cases | release only after SUCCEEDED or FAILED; UNCERTAIN keeps its roots | — |
| TL1 | Nix's real temporary link (RC2) | PASS | PASS | removed | — |
| TL2 | unrecognised names (bad suffixes, PID 0, PID ≥ limit, n > `RAND_MAX`, other base) | PASS | — | kept | — |
| TL3, TL4 | regular file / wrong target with a temporary name | PASS (TL4 also: inode and ctime untouched) | PASS | kept; cleanup incomplete | — |
| TL5 | kill at `cleanup-after-rename`, then retry | PASS | PASS | `.strata-rm-<ino>` removed on retry | — |
| TL6 | unknown entry | PASS | PASS | kept; directory kept | — |
| TL extra | replacement between inspection and removal; another build's directory | PASS | — | replaced entry kept; other build untouched | — |
| D10 | AD1–AD6 (pure) and root operations | PASS | corrupt journal, restart, resolution (RS2) | a corrupt journal is never touched and blocks | — |

**Mutation checks** (unit; each was caught after the fixes above):

- the automatic-entry check;
- release limited to `ROOT_CREATED`;
- refusal to re-root an invalid output;
- the realisation-step mapping;
- release after `RESOLUTION`;
- both temporary-link checks;
- the inode re-check;
- the K5 contract;
- guard 7, in registration and recovery;
- created-root mismatch;
- intent mismatch;
- the canonical-body check;
- the head check;
- corrupt versus torn tail.

Four initially survived, and each exposed a missing test or a missing guard: N39, the automatic-entry name, release versus an unresolved *own* link, and journal truncation on corruption.

**Not covered:**
- Kills between a journal write and its fsync or `head.json` were not exercised in the VM. A SIGKILL doesn't lose page-cache data, so the torn-write fault stands in, and lag-by-one is unit-tested.
- `recover-after-validity` and `recover-after-state` were not run in the VM.
- Reboot was not exercised: "boot ID changes" are unit-only through reopening.
- Sync point 1 and GC concurrency during registration were not re-run (K6 spike evidence only).
- `recover-root` (RS4) is not implemented.
- Physical hardware: none.

**K6 status: partially verified.** All RC cases and TL1, TL3–TL6 pass at unit and VM level. RS1, RS2 and RS5 pass at unit and VM level. RS3, TL2 and the extra TL cases pass at unit level only. RS4 is partial (5b-7). The D10 invariant held in every case.

## Increment 9: K6 gap closure (TL2, in-unit RC2/RC3, N39/N44 regressions, durability)

No new functionality. The production changes are two test-only fault-point
additions in `faultpoint_inject.go` (the `STRATA_FAULTPOINT_ACTION=stop`
action) and one new fault point in `hostroots` (`release-before-released`,
a no-op in normal builds). New tests are in `hostroots_test.go`,
`journal_test.go` and `nix/tests/nixos/host-roots.nix`. The test-only
`LD_PRELOAD` library is built inside the VM test.

**RC2/RC3 inside the unit.**

- *Why strace couldn't:* ptrace is not in the unit's `SystemCallFilter` (`@system-service ~@privileged ~@resources`). The sandbox was not changed.
- *Alternatives evaluated:* strace outside the unit (the earlier method; registration not sandboxed); strace's `-P` path filter (did not match the client's `rename`); a Strata-side fault point (can't reach inside the Nix client); an `LD_PRELOAD` interposer (chosen).
- *Mechanism:* the pinned client's `libstdc++` imports `rename` dynamically (`nm -D`), so a test-only library loaded through the faultinject-only `STRATA_NIX_WRAPPER` (`env LD_PRELOAD=…`) intercepts exactly the call whose destination is the out-link. It logs `phase, function, old, new, pid`, then SIGKILLs the client before or after the real rename. The production command, the seccomp filter and the sandbox are unchanged.
- *Evidence (VM, executed):* RC2 logged `before rename(<link>.tmp-<pid>-1804289383, <link>)` in the client's own PID; the temporary link existed, the link did not. RC3 logged `after rename(…)`; the link existed with no automatic entry. Both registrations ran **inside** the unit, and recovery settled them as before (RC2 failed and the path was collected; RC3 re-registered and the path protected). The strace variants outside the unit are kept.

**TL2 (VM, executed).** A Nix temporary link was left in-unit by the interposer. The test added unrecognised entries:
- symlinks named `<base>.tmp-12-x`, `.tmp-0012-1`, `.tmp-0-1`, `.tmp-4194304-1`, `.tmp-1-2147483648`, `.tmp`, `other.tmp-1-1`, `.tmpx-1-1`;
- a regular file `<base>.tmp-5-6`.

Cleanup was interrupted (`cleanup-after-rename`), then recovered twice. Results:
- Only Nix's temporary link was removed.
- Every unrecognised entry kept its inode and ctime.
- Another build's directory (`find` with inode and ctime) and all automatic entries were unchanged, and the other build's root still protected its path (GC).
- Execution state stayed PLANNING with realisation uncertain.
- One `TMP_CLEANUP` record: the killed pass wrote none, the retry one, the repeat none (N41).

**N39 regression (unit and VM).**
- *Unit:* a foreign link introduced between step 4's inspection and step 6 (an injection hook inside the validity check) → unresolved, the link unchanged, Nix not run, no automatic entry; one `ROOT_MISMATCH` across repeated recoveries.
- *VM:* a created root's link replaced by a link to another path, then by a root-owned link to the right path. Across a daemon restart and repeated recoveries the link was unchanged, the automatic entries were unchanged (`ls -i`), there was one `ROOT_MISMATCH`, and no re-registration.

**N44 regression (unit and VM).**
- Crash after `RESOLUTION`, before release: completed by the next recovery (unit).
- Crash after the unlink, before `ROOTS_RELEASED` (unit state; VM kill at `release-before-released`): admission stayed blocked until the next recovery wrote `ROOTS_RELEASED`, then opened.
- Repeated recoveries afterwards wrote no records (VM).
- A foreign link at release after `RESOLUTION`: never deleted; `RECOVERY release-incomplete`; no `ROOTS_RELEASED`; admission blocked (unit and VM).
- An unresolved UNCERTAIN build with no root stays blocked (unit and VM).

**Journal durability.**
- *Unit states:* `TestDurabilityStates` covers a record lost before or without writeback; written but not fsynced (present); partially written back (torn → quarantined); fsynced with `head.json` lagging; `head.json` ahead (corrupt); first record lost with no head. Each opens as specified.
- *VM process kills:* at `journal-before-write`, `-after-write` and `-after-fsync` for `ROOT_CREATED`, each recovered to a verified root.

**Hard VM stop (VM, executed; not physical power loss).**
- *Method:* the registration was stopped (SIGSTOP) at the fault point and QEMU exited without a guest shutdown (`machine.crash()`); then boot and recovery. The store's writable layer is on the VM disk for this.
- *hs2, stopped after the write, before the fsync:* the `ROOT_CREATED` record was **lost** (guest page cache). Recovery re-registered and verified; the path was protected.
- *hs1, stopped after the fsync:* the record, the link and the automatic entry survived; the path was protected.
- *Limit:* QEMU's disk writes reach the host's page cache, so a hard stop doesn't model losing data the guest flushed but the device didn't persist. It is not physical power-loss evidence, and reboot with real hardware remains pending.

**Proposal N45 (not implemented).** The pinned Nix client doesn't fsync the out-link or its directory, and the daemon doesn't fsync the automatic entry, so hs1's survival relied on ext4 committing that metadata in the same journal transaction as Strata's fsync (all on one filesystem here and on hv-02). Proposal: before `ROOT_CREATED`, Strata fsyncs `inputs/<id>`, its parents created by Nix, and `/nix/var/nix/gcroots/auto` (read-only descriptors suffice). Without it, a power loss could leave a durable `ROOT_CREATED` whose link is missing; recovery would then report `ROOT_MISSING` (visible, never recreated) rather than protect the path.

**RS4.** No existing production interface can verify it: `recover-root` (§11.6) is a 5b-7 endpoint. Its eligibility input, the reported unresolved intent, is unit-tested; the refusal behaviour isn't. It stays **PARTIAL**, dependent on 5b-7 §11.6 and §13.

**K6 status: partially verified.**
- RC1–RC8: PASS (unit and VM; RC2 and RC3 now also in-unit).
- RS1, RS2, RS5: PASS (unit and VM). RS3: unit. RS4: PARTIAL (5b-7).
- TL1–TL6: PASS (unit and VM).
- N39 and N44 regressions: PASS (unit and VM).
- Journal durability: unit states PASS; process kills PASS (VM); hard-stop PASS (VM). Physical power loss and reboot on hardware: PENDING.

## Increment 10: N45 durable root publication and release ordering

**Source findings ([C] Nix 2.35.6).**
- *Logical link:* created by the **client** (`IndirectRootStore::makeSymlink`): `createDirs` (mkdir of missing parents), `symlink` to `<link>.tmp-<pid>-<n>`, then an atomic `rename` over the link.
- *Automatic entry:* created by the **daemon** (root) on `AddIndirectRoot`, through the same `makeSymlink` in `/nix/var/nix/gcroots/auto/<nix32(sha1(link))>`.
- *No fsync on this path:* none of these operations fsyncs a file or directory. `syncParent` is used only by `writeFile(…, FsSync::Yes)`.
- *Filesystem:* in the VM, `/var/lib/strata-controller` and `/nix/var/nix/gcroots/auto` are both on `/dev/vda` ext4 (`rw,relatime`); on hv-02 both are on the root ext4. The implementation fsyncs each directory independently and assumes nothing about shared filesystems.

**Registration ordering (implemented):**
`ROOT_INTENT` (fsync) → client → K5 stream contract → exit 0 → fsync `inputs/<id>`, `inputs`, `gcroots` and the state directory (each opened `O_NOFOLLOW` through the owned-directory chain) → fsync `auto` and `gcroots` (opened `O_NOFOLLOW`, required to be root-owned directories) → V and the automatic-entry check → `ROOT_CREATED` (fsync, then `head.json`).

New test-only fault points (no-ops in normal builds): `root-before-linkdir-fsync`, `root-after-linkdir-fsync`, `root-before-autodir-fsync`, `root-after-autodir-fsync`.

**Release ordering (implemented):**
`ROOTS_RELEASE_INTENT` → for each link: inspect, `unlinkat` if Strata's own link (`release-before-unlink`, `release-after-unlink`), fsync its directory even if the link was already absent (`release-after-dir-fsync`) → `release-before-released` → `ROOTS_RELEASED`.

- Any fsync failure or foreign link leaves the release incomplete (`RECOVERY release-incomplete`, no `ROOTS_RELEASED`).
- The automatic entry is Nix's: it becomes stale when the link is gone, and the daemon removes it at its next root scan. Strata doesn't touch `auto/` (accepted design), so the auto-entry cleanup boundaries (release items 4 and 5) are Nix-controlled and not injected.

**Failure semantics (N45):** a directory fsync failure during registration or recovery re-registration is a durability failure.
- No `ROOT_CREATED` and no `ROOT_FAILED` are written, and the link is not removed (it is Strata's own and may be a root).
- The registration is refused, the intent stays unresolved, and recovery re-verifies it, including the fsyncs.
- Root-registration state never changes execution state, and D10 is unchanged.

**Tests:**

| Level | Test | Result |
|---|---|---|
| Unit | `TestN45Ordering`: fsync order exactly `inputs/<id>`, `inputs`, `gcroots`, state, `auto`, `auto/..`; no fsync after `ROOT_CREATED` | PASS |
| Unit | `TestN45SyncFailureKeepsIntent` (failure at the link directory and at `auto`): refused, no `ROOT_CREATED`/`ROOT_FAILED`, link kept, unresolved; recovery while fsync still fails stays unresolved; once it works, `ROOT_CREATED recovered` and the path protected | PASS |
| Unit | `TestN45ReleaseSyncs`: an already-absent link's directory fsynced before `ROOTS_RELEASED`; a release fsync failure → no `ROOTS_RELEASED`, admission blocked, then completed | PASS |
| Mutation | durability failure ignored; parents not fsynced; `auto/` not fsynced; durability failure treated as `ROOT_FAILED`; release without fsync; absent link not fsynced | 6/6 caught |
| VM, process kill | registration at `root-before-linkdir-fsync`, `-after-linkdir-fsync`, `-before-autodir-fsync`, `-after-autodir-fsync`, `root-after-verify` (both fsyncs done, before `ROOT_CREATED`), `journal-after-fsync:ROOT_CREATED` | PASS: each → created (re-registered, or already recorded); path protected; execution PLANNING/uncertain unchanged; admission `busy` |
| VM, process kill | release at `release-before-unlink`, `-after-unlink`, `-after-dir-fsync`, `release-before-released`, `journal-after-fsync:ROOTS_RELEASED` (UNCERTAIN + `RESOLUTION`) | PASS: admission open **iff** `ROOTS_RELEASED` was durable; the next recovery completes and opens; repeated recovery writes nothing; path collected |
| VM, hard stop | registration stopped at `root-before-linkdir-fsync` | after reboot **link and automatic entry gone** (not yet durable) → recovery: failed, path collectible; **evidence the fsync is needed** |
| VM, hard stop | registration stopped at `root-after-autodir-fsync` and at `root-after-verify` | link and entry **present** after reboot; recovery: created; path protected |
| VM, hard stop | release stopped at `release-after-unlink` (before fsync) | the **link came back** after reboot; `ROOTS_RELEASED` absent; admission blocked; recovery completed; path collected |
| VM, hard stop | release stopped at `release-before-released` (after fsync) | link absent after reboot; admission blocked until recovery wrote `ROOTS_RELEASED`; collected |
| VM, hard stop | after `ROOTS_RELEASED`'s fsync | record present, link absent, admission open |
| VM | an unrelated root (link inode, ctime, automatic entry) | unchanged; still protecting |

**Limits:**
- A hard VM stop (QEMU exit; guest RAM lost; the host's page cache retains what QEMU wrote) is not physical power loss, and doesn't test device write caches or flush barriers.
- Only ext4 was exercised.
- The release-side automatic-entry removal is Nix's (deferred to its next root scan) and isn't durability-ordered by Strata. A stale entry roots nothing once the link is durably gone.

**Status:** N45 is implementation-verified at unit and VM (hard-stop) level; physical power loss is PENDING. K6 remains **partially verified** only because of RS4 (5b-7) and the physical power-loss gate.

## Increment 11: the remaining parts of stage 5b-4 (Nix boundary, planner, closure metadata, dry-run, `BuildClient` mode)

Authorised 2026-11-30. Scope: planning and the pre-build safety layer
only. **Not implemented:** realisation, the start gate, the monitor of a
build client, T1–T3, the re-observation window (5b-6); controller
integration, the target epoch and generation, `recover-root` (RS4), API and
CLI (5b-7/5b-8); N37. The plan and the dry-run are not connected to root
registration or to any build workflow.

### Pinned-source findings ([C] Nix 2.35.6)

| Operation | Finding |
|---|---|
| Dry-run, `nix-store --realise --dry-run '<drv>!out'` | `opRealise` calls `queryMissing`, then `printMissing`, and returns before `buildPaths` when `--dry-run` is given (`nix-store.cc:150-160`). Over the daemon, `queryMissing` is `wopQueryMissing` (`daemon.cc:976-986`). With the client's `useSubstitutes = false`, which the daemon applies for untrusted clients (`daemon.cc:231`), `Store::queryMissing` only calls `isValidPath`, `queryPartialDerivationOutputMap` and `derivationFromPath`, and never consults a substituter (`misc.cc:179-330`). No root is added, nothing is built, nothing is written. |
| Closure, `nix derivation show --recursive <drv>` | `toDerivations` for an opaque `.drv` (a pure string parse), then `computeFSClosure` and `readDerivation` (`derivation-show.cc:45-60`, `installables.cc:711-730`): reads only |
| Fixed-output paths, `nix-store --query --outputs <drv>` | Without `--force-realise`, `maybeUseOutputs` computes paths from the derivation (`nix-store.cc:254-272`): reads only |

### `nixexec` (Step A)

- **Operation policies** (`policy.go`): every operation is an `Op` with an explicit `Policy`. Each policy states its §2.2 row, whether it is offered, its gate mode, the version guard, when the attestation is required, what the operation may do (evaluate, write derivations, inspect, dry-run, register roots, start builders, substitute, fetch fixed outputs), the monitor contract, and what unexpected output causes. There are no defaults: an operation without a policy, or one that isn't offered, is never run (`ErrUnknownOp`). Row 9 (realisation, `BuildClient`) has a policy and is **not offered**.
- **New operations:** `Closure` (row 3), `QueryOutputs` (row 4), `DryRun` (row 5; combined plain output, N8), and the evaluation operations `Evaluator.EvalIR` and `EvalSystem` (rows 1 and 2). Each takes validated store paths, or a node ID and a repository commit URL, and builds fixed arguments. None accepts an executable or free arguments.
- **Failure kinds:** `ErrStart` (the process did not start), `ErrIncomplete` (killed on its timeout or by cancellation; the output is not interpreted), `ErrOutputLimit`, `ErrMalformed` (output contract), and a non-zero exit in `Result.Exit`.
- **Gate:** `BuildClient` added as §2.2 defines it. It takes only the build slot: a second build client is refused (`ErrBuildSlotBusy`), and shared holders run concurrently. No offered operation uses it.
- **Defect found and fixed (N47):** `nixexec`'s bounded buffer and `nixattest`'s embedded `bytes.Buffer`, which gave them `ReadFrom`. `os/exec`'s pipe copy (`io.Copy`) used `ReadFrom` and bypassed `Write`, so **no output bound was ever applied** (found by `TestProcessFailures`). The buffer is now a field. The controller's own copy was removed with the migration. Regression tests: `TestProcessFailures` (overflow) and `nixattest` `TestRunOutputBound`.

### Evaluation migration

`controller.Evaluator` no longer starts processes. It calls `nixexec.Evaluator` and only interprets the result: a non-zero exit becomes `EvalError` with Nix's message and the offline classification, as before. The arguments, the environment (the service's `PATH`, `HOME`, `XDG_CACHE_HOME`, `LC_ALL=C`, and `NIX_REMOTE=daemon` for system evaluation only), the 8 MiB bound, the timeout and the 5 s `WaitDelay` are unchanged. Unit tests compare the exact argv and environment.

Changes, each for review:

- **(N48)** Evaluation operations have **no version guard**, as before. Their results feed planning, whose own operations are guarded.
- The flake URL must now be exactly the repository's commit URL (`git+file://<clean absolute path>?rev=<40 hex>`), which is what `ServeEval` always built. Anything else is refused before Nix runs.
- A process that fails to start is now an error of its own, not an empty `EvalError`.
- `RemoteEvaluator` holds the controller's `nixGate` shared for the whole request (§2.2 rows 1–2), wired in `run.go`.
- The structured-log key `nix` for Nix's error detail is renamed `nixError`, because the source test (below) refuses a bare Nix tool name as a literal.

### Source-level boundary (row G)

`internal/nixexec/boundary_test.go` parses every non-test Go file of the module (and `nix/modules`, `installer/` `.nix` files) and enforces four rules:

1. **Process-launch capability:** `os/exec` (any alias or dot import), `os.StartProcess`, `syscall`/`x/sys/unix` `Exec`, `ForkExec` and `StartProcess`, `SYS_EXECVE*`/`SYS_CLONE*`/`SYS_FORK`/`SYS_VFORK`, cgo and `plugin`. These are only permitted in named functions of approved packages.
2. **Nix names:** a literal naming a Nix executable (a single word whose path base is `nix`, `nix-store`, `nix-instantiate`, …, `nixos-rebuild`, `switch-to-configuration`), the daemon socket or `NIX_REMOTE`. These are only permitted in `nixexec` and the approved exceptions.
3. **Shells:** a shell as a program (`sh`, `bash`, …, `/usr/bin/env`) is not permitted anywhere in production code.
4. **Modules:** only approved module files may put a Nix client on a service's `PATH` or command line.

**Approved exceptions:**

| Package / file | May | Why |
|---|---|---|
| `internal/nixexec` (`execSpec`) | launch, name Nix | the boundary |
| `internal/gitops` (`git`) | launch | git and ssh; no Nix |
| `internal/hostsetup` (`runCommand`) | launch | `strata-host` setup tools (root); no Nix |
| `internal/install` (`execCommand`, `HashPassword`) | launch, name Nix | the installer (live ISO, root, before Strata runs): `nix`, `nixos-install` |
| `internal/nixattest` (`run`) | launch, name Nix | `systemctl`, and N19's root-only producer running the daemon's own binary (`nix config show`); the controller-side trust check uses `nixexec` (N24) |
| `nix/modules/gitops/default.nix` | Nix on a `PATH` | the evaluation service's `PATH`; its Nix processes are `nixexec`'s evaluation operations |
| `nix/modules/gitops/nix-attest.nix` | Nix package on a command line | N19 producer |

Exempt as test-only: `_test.go` files and `nix/tests`. Test drivers in `tools/` are checked; `rootprobe`'s flag now defaults to `nixexec.DefaultClient`. **Limits:** a name built at run time (`"ni"+"x"`) evades rule 2, but rule 1 still confines where it could run. The module rule applies wherever `nix/modules` is present (`make test`). The package build's filtered source has no `.nix` files, so the rule doesn't apply there.

`TestBoundaryDetectsBypasses` checks 24 representative bypasses (direct, aliased and dot-imported `os/exec`, an `exec.Cmd` literal, `os.StartProcess`, `syscall.ForkExec`/`Exec`, raw `execve` and `clone`, `x/sys/unix`, cgo, `plugin`, shells through a helper, `/usr/bin/env`, a `nix-store` path through a helper, Nix names in fields and slices, the daemon socket, `NIX_REMOTE`, a launch at package level), a launch outside an approved function of an approved package, and clean controls (no false positives on prose, `/nix/store/…`, `nix-command flakes`, `env` keys). Live mutation: `exec.Command("nix")` added to `internal/controller` fails `TestNixExecutionBoundary`.

### Planner and closure metadata (Step B; `internal/hostbuild/plan.go`, pure)

- **Identity:** `PlanIdentity` binds:
  - target fields: repository, branch, pin state, commit, tree, `flake.lock` blob, node, evaluation target, target epoch and generation, `.drv` and output path;
  - Nix fields: the verified client version and binary (guard 6), and the attested daemon `InvocationID`.
  
  Every field is validated by form. The planner verifies, from the derivation JSON, that the top-level `.drv`'s `out` is the evaluated output, and that's the only relation it checks. The epoch and generation are inputs: their producer is 5b-7's target state.
- **Algorithm (§5.1, §5.2):** required = {(top, `out`)}. Breadth-first over required pairs: the path comes from the JSON (input-addressed) or from `--query --outputs` (fixed-output); validity comes from `--check-validity`. An invalid output puts its derivation in B and makes its `inputs.drvs` outputs required. F = {top.drv} ∪ {present required outputs}.
- **Refusals:**
  - schema errors (decoder; floating, deferred, impure, unknown, duplicate keys, unknown fields, missing dependency) → `refused-schema`;
  - a missing fixed-output derivation → `refused-network`;
  - **(N46, for review)** a B derivation with `__noChroot` or requiring `recursive-nix` → `refused-network`. The §13.1 table names no code for either; both give the builder more than the sandbox's network namespace;
  - the top-level output differing from the evaluated one → `refused-plan-mismatch`;
  - a malformed identity → `refused-target-state`;
  - a store or Nix failure is an error, never a refusal or a plan.
- **Closure metadata** (`strata-host-build-closure/1`): the SHA-256 and size of the raw derivation JSON; every required (derivation, output) pair with its path, kind and presence at planning time; and every B derivation with its outputs (multi-output exactly), input derivations and outputs, input sources and required system features. It is part of the plan, so the plan ID covers it. It is not a root, and it says nothing about validity after planning.
- **Plan** (`strata-host-build-plan/1`): B (an explicit empty list for "nothing to build"), F, and three separate explanations:
  - `verified`: facts from the planner's own operations;
  - `inferred`: risks, labelled as such;
  - `advisory`: controller-provided values the plan is bound to but didn't verify.
  
  The plan ID is `sha256:` of the canonical JSON (fixed field order, sorted lists, no maps). `DecodePlan` accepts only that exact canonical form: no duplicate or unknown keys, a matching ID, and a consistent content (`VerifyPlan`).
- **Freshness (`CheckFresh`):** any target difference → `stale`. A plan is never re-targeted: re-evaluation gives a new identity and a new plan. A different client → `refused-nix-version`; a different daemon invocation → `refused-configuration`.

### Dry-run (Step C)

`hostplan.Planner.DryRun` (`internal/hostplan`; it imports only `hostbuild`, `nixexec` and `faultpoint`) runs these steps in order:

1. verifies the plan;
2. reads the attestation and the client;
3. checks freshness;
4. runs row 5;
5. checks the output with `hostbuild.CheckDryRun` (`ParseDryRun`; it must equal B exactly, else `refused-plan-mismatch`; an empty output is the empty set);
6. re-reads the attestation (a daemon restart in between → `refused-configuration`).

An interrupted dry-run is an error with no result. The report is labelled "nothing was built, realised, rooted or activated". `Plan` re-reads the attestation the same way.

**Relation to §5.4:** this dry-run is planning evidence. The build workflow (5b-6/5b-7) must still root F, re-plan and dry-run again after rooting (§5.4 steps 3–5) before BUILDING. Nothing here replaces those steps, and the order is unchanged.

### `BuildClient` mode and the K5 contract (Step D) — naming reconciliation (N49)

The authorisation describes "`BuildClient` gate mode, using the K5 registration contract". In the accepted §2.2, `BuildClient` is row 9's mode (realisation), while root registration is row 6 (`Shared`) under the K5 contract (§5.3 guard 3). No contract was changed:

- `BuildClient` is implemented as §2.2 defines it (build slot only), and no operation is offered under it.
- The registration operation's policy states `Shared`, roots only, no builders, no substitution, no fixed-output fetching, and the K5 monitor. `hostroots` enforces it.

Tests:

- `TestGateModes`;
- `TestPolicyTable`: only row 9 may start builders and use `BuildClient`, and row 9 isn't offered;
- `TestRunRefusesUnofferedOps`;
- `hostroots` `TestRegistrationK5Contract`: a build (105), a build-log `result` (101), substitution (108), a fixed-output fetch (file transfer 101), copy (100), waiting (111), unexpected fields, an incomplete stream, a `msg` on success, cancellation, timeout and output overflow are all refused, with `ROOT_FAILED`, the link removed, nothing protected and no `ROOT_CREATED`. The exact K5 stream registers.

The existing `TestRegistrationStreamK5` covers each type and record form.

**Not covered here:** a daemon restart or an attestation change *during* registration is not checked by `RegisterInput`. That check belongs to the build workflow's Protect step (5b-6/5b-7), as do controller restart cases beyond RC1–RC8.

### Tests

| Test | Covers |
|---|---|
| `nixexec` `TestPolicyTable`, `TestRunRefusesUnofferedOps`, `TestFixedEnvironmentAndArguments`, `TestProcessFailures`, `TestParseOutputs`, `TestGateModes`, `TestEvaluatorOperations` | exact argv and environment (a planted `NIX_CONFIG` and secret don't leak); start, exit, signal, timeout, cancellation and overflow distinguished; argument refusals; evaluation's 5a argv and environment |
| `nixexec` `TestNixExecutionBoundary`, `TestBoundaryDetectsBypasses` | row G |
| `hostbuild` `TestPlanBuildSets`, `TestPlanClosureMetadata`, `TestPlanDeterministic`, `TestPlanRefusals`, `TestDecodePlan`, `TestCheckFresh`, `TestCheckDryRun` | the 9.3 and 9.4 lists |
| `hostplan` `TestPlanAndDryRun`, `TestEmptyBuildSet`, `TestRefusals`, `TestReadOnly` | operation sequence; read-only by policy and imports; attestation before and after |
| `hostroots` `TestRegistrationK5Contract` | the 9.5 list |
| controller `TestEvaluator`, `TestEvaluatorSystem`, `TestServeEvalKinds`, … (unchanged apart from the flake URL argument) | evaluation equivalence |

**Mutation checks (unit, each caught):** a live `exec.Command("nix")` in the controller; a missing fixed output not refused; inputs of B not required; daemon invocation ignored by freshness; the dry-run set comparison skipped; the plan ID not checked; the attestation not re-read; the output bound bypassed; the evaluation flake URL not checked; realisation offered; the build slot not taken; the K5 check skipped in `hostroots`.

**VM (`nixos-host-plan`, test-only `tools/planprobe` as `strata-controller.service`):** executed 2026-11-30 (`/tmp/strata-work/plan-vm5.log`; test script 26.04 s). The setup uses real derivations under the pinned daemon: an input-addressed dependency, a two-output dependency, a fixed-output input made present with `nix-store --add-fixed` (its builder never runs), and a missing fixed-output input. A canary binary cache is configured in the daemon's `substituters`.

| Subtest | Result |
|---|---|
| plan + dry-run, one to build | B = {top}; F = {top.drv, dep, multi out, multi dev, fod}; the fixed-output pair has kind `fixed` and is present; the client is 2.35.6; the dry-run equals B (`matchesPlan`); the top output stays invalid; the store path list, GC roots, profiles, build logs and controller state are **unchanged**; **0 canary requests** |
| determinism | a second plan is byte-identical (same plan ID) |
| multi-output | with `multi`'s `dev` deleted: B = {top, multi}; both outputs are listed in the closure metadata; the dry-run equals B; nothing changed |
| build-set change | `multi` built after planning → the dry-run of the old plan is refused `refused-plan-mismatch` |
| empty build set | everything valid → B = [], F = {top.drv, top out}; the dry-run is empty and matches; nothing changed |
| missing fixed-output input | `refused-network`, no plan; nothing changed |
| stale target | a different commit → `stale` |
| daemon restarted | a new `InvocationID` after planning → `refused-configuration` |
| controller killed during the dry-run | killed at `dryrun-after-client`; nothing changed and nothing to recover; a repeated dry-run gives the same result |
| canary positive control | a client without `substitute false` (`nix-store --realise --dry-run` as a user) reached the canary (1 request), so the zero above is meaningful |

Limits:
- VM only, not hardware;
- synthetic derivations, not a full NixOS closure (the strict decoder was checked against a real 3,503-derivation closure in Increment 3);
- "no builder started" rests on the [C] finding, the output staying invalid, no new build log and an unchanged store path list.

### Status

5b-4 parts in this increment: implemented and verified at unit and VM level, within the scope above. Interpretations N46–N49: resolved in Increment 12.

**Outstanding for 5b-6:**
- the build client (row 9 under `BuildClient`), the start gate, the build monitor, T1–T3 and the window;
- the build-root intent settlement (§21 item 10).

**Outstanding for 5b-7:**
- the target epoch and generation producer;
- the Protect / re-plan / dry-run / final-check order (§5.4);
- the attestation check around registration;
- `recover-root` (RS4).


## Increment 12: N46 and N48 review resolution (5b-4 corrective)

Authorised 2026-11-30 as a narrow corrective increment. Review decisions:

- **N46 is accepted**, and its code and refusal point are documented in addendum §13.1.
- **N48** is resolved by provenance, not by a version guard.
- **N49 is closed:** `BuildClient` remains the realisation gate, and K5 remains the separate registration contract.

5b-6 has not started.

### N46: unsafe derivation features

- **Source check** ([C] Nix 2.35.6, `libstore/derivation-options.cc:36-68, 349-354`). `getBoolAttr` reads `__noChroot` as follows:
  - with structured attrs, it must be a JSON boolean (anything else throws);
  - without them, `env.__noChroot` is true only for exactly `"1"`.

  `getStringSetAttr` reads `requiredSystemFeatures` the same way: a structured array of strings, or `env` split by `tokenizeString` on `" \t\n\r"`.

  The strict decoder already matched all of this, with one exception: it split `env` features with `strings.Fields`, which also splits on `\v`, `\f` and Unicode spaces. **Fixed:** it now splits on exactly Nix's separators. The old behaviour could only refuse more than Nix would use, never less.
- **Why each feature is refused** (addendum §13.1):
  - `__noChroot` disables the sandbox under `sandbox = relaxed` (`unix/build/derivation-builder.cc:1755-1777`), giving the builder the host's network and filesystem;
  - `recursive-nix` starts a Nix daemon inside the build (`derivation-builder.cc:470-473`), which can create paths outside B that the monitor can't see.
- **Refusal point:** in `hostbuild.Plan`, when a derivation would join B, before any plan exists. So there is no rooting, dry-run, BUILDING record or build client. Code `refused-network`. With both features present, `__noChroot` is reported, deterministically. A derivation that isn't built (its required outputs are present) is not refused.
- **Tests:**
  - `TestN46UnsafeFeatures`, 18 cases, each run three times for determinism:
    - `__noChroot`: env `"1"`; env `"true"` (not true for Nix); empty; structured `true`, `false`, string and number (the last two `refused-schema`); structured attrs ignoring env;
    - `recursive-nix`: env (space- and tab-separated); as part of another token (not matched); `\v` (not a separator); structured; structured not an array, and an array item that isn't a string (`refused-schema`);
    - both features (env and structured); a normal derivation;
    - plus a feature on a derivation that isn't built.
  - `hostplan` `TestN46RefusedBeforeAnySideEffect`: only the closure and validity reads happen. The package has no registration or realisation operation (`TestReadOnly`).
  - VM: `nixos-host-plan` subtest "N46" (`__noChroot = true` and `requiredSystemFeatures = [ "recursive-nix" ]`): `refused-network`, no plan, output still invalid, store, roots, profiles, logs and controller state unchanged.

### N48: evaluation provenance

**What was recorded before:** nothing.
- The evaluation service ran `nix` through `PATH`.
- The result carried only `drvPath` and `outPath`.
- The controller's result list was matched on commit, node and target.
- A plan's `NixContext` described the *planning* client, so nothing linked it to the client that evaluated. A plan could have named a verified client that never produced its evaluation.

**Identity model:** the resolved executable path, not a version string.
- `nixexec.Evaluator` looks up the client as `exec.Command` would (the service's `PATH`), resolves every symbolic link once, then **executes that exact path** and returns it (`Result.Client`).
- A link retargeted after resolution can't change what ran.
- A store path (`/nix/store/<hash>-<name>/bin/nix`) is immutable content. Two binaries reporting the same version are different identities.
- No version guard is added to evaluation, so behaviour is otherwise as in PR 5a: same arguments, environment, timeout, kill delay, bound and error handling. The only change is that argv[0] is now the resolved path; Nix dispatches on its base name, `nix`.

**Recording and cache:**
- The service reply's `system` gains `nixClient`.
- `SystemEval.Validate` requires a clean absolute path, so a result without provenance fails as a whole.
- `HostEvaluation.NixClient` records it. It is internal and not serialised, so the API is unchanged.
- Successful results are keyed by (commit, tree, `flake.lock`, node, target, client): the same key replaces the old entry, and a different client is a separate entry.
- `Controller.PlanningEvaluation(client)` returns only a result whose client equals the requested one. A different path, a retargeted link or the same version from another store path is a miss (`ErrNoEvaluation`).
- The status display's "desired" evaluation is not planning input.
- Nix's own evaluation cache is off for system evaluation (`eval-cache false`, PR 5a). IR evaluation is not a planning input.

**Planner:**
- `TargetIdentity.EvaluationClient` is bound in the plan and covered by the plan ID.
- `Validate`: it must be a store client, else `refused-target-state` (missing, unresolved link, non-store, `nix-store`, `..`).
- `CheckProvenance`: it must equal the guard 6 planning client, else `refused-nix-version`. `hostplan` checks this before any Nix operation, `VerifyPlan` before accepting a decoded plan, and `CheckFresh` against the current evaluation.
- A plan is never re-bound: a re-evaluation with another client is `stale`, and a new identity needs a new plan.
- The producer of `EvaluationClient` for a real build is `PlanningEvaluation` (5b-7).

**Tests:**
- `nixexec` `TestN48EvaluatorIdentity`: resolved identity; retargeted link gives a new identity; retarget **between resolution and launch** runs and reports the resolved executable; `PATH` lookup; dangling link (`ErrStart`).
- controller `TestN48PlanningEvaluationProvenance`: same client hit; another store client, an unresolved path and an empty client all miss; two clients' entries are separate; re-evaluation replaces (one entry per key); a result without provenance fails.
- `hostbuild` `TestN48Provenance`:
  - refused: same version from another executable; the planning client changed instead; missing; non-store; unresolved link; `nix-store`; `..`;
  - freshness: another client's current evaluation → `refused-nix-version`; re-evaluated and re-verified under another client → `stale`;
  - a decoded plan with rewritten provenance is invalid.
- `hostplan` `TestN48PlannerProvenance`: refused before any closure read.
- VM (`nixos-host-plan`, executed): the evaluation service's client (`readlink -f ${nix.package}/bin/nix`) and the planning client (`readlink -f /run/current-system/sw/bin/nix`) are the same store executable, `6nq4…-nix-2.35.6/bin/nix`. An evaluation recorded as another client → `refused-nix-version`; an unresolved link → `refused-target-state`; nothing changed.
- `nixos-gitops` (in `nix-check`) exercises the resolved-path evaluation end to end.

**Limits:**
- Identity is the store path. A root user rewriting store contents in place is outside the threat model (as for guard 6).
- A non-store client (tests) still evaluates, as before, but can't produce a plan.

### Mutation checks (each caught)

**N48:**
- provenance check disabled;
- unresolved path reported;
- link executed while the resolved path is reported;
- cache lookup ignoring the client;
- planner checking provenance after reading.

**N46:**
- `__noChroot` not refused;
- `recursive-nix` matched by substring;
- tokenisation by `unicode.IsSpace`;
- any non-empty env `__noChroot` taken as true.

## Increment 13: stage 5b-6 (realisation: start gate, monitor, T1–T4, evidence, recovery)

Authorised 2026-11-30, started from the committed checkpoint `bdf9373` (clean tree; the committed tree is the one that passed the final 5b-4 gates). **Out of scope (5b-7):**
- the target epoch and generation;
- the protect → re-plan → dry-run → final-check orchestration and the BUILDING / FINAL_CHECK records;
- the attestation check around registration;
- `recover-root` (RS4), API and CLI.

Realisation is not reachable from the API, CLI or controller. It runs only from a journal that already shows BUILDING and a FINAL_CHECK for the exact plan.

### What was built

| Component | Where | Behaviour |
|---|---|---|
| Row 9 | `nixexec/realize.go`, `policy.go` | Offered **only** through `StartRealization` under `BuildClient`: it takes the build slot (a second client is refused), checks guard 6 and validates the build ID, `.drv` and link. `run` refuses row 9 (`StartsBuilders`). Exact §5.5 arguments: realise `'<drv>!out'`, `--add-root <link>`, `substitute false`, `builders ''`, `--log-format internal-json` |
| Start gate (§9.1) | `nixexec/realize.go`; `strata-controller build-gate` | The controller's own binary (`os.Executable`) in gate mode, fd 3 pipe, `STRATA_BUILD_ID`. The gate re-validates every argument (store `…/bin/nix-store`, `.drv`, clean link, marker), reads exactly one release byte, then `execve`s (same PID and start ticks). EOF or any other byte → exit 121, Nix never run. Identity = PID + start ticks (stat field 22) + boot ID, read while the child is unreaped. The boundary test allows exactly this `execve` (`gateExec`) and this launch (`startGate`) |
| Realisation step | `internal/hostexec` (new) | **Preconditions (nothing written if any fails):**<br>• plan verified; journal not corrupt;<br>• registration matches the plan;<br>• state BUILDING, FINAL_CHECK = plan ID, no earlier GATE / CLIENT_EXIT / TERMINAL;<br>• every frontier path has `ROOT_CREATED` and passes V *now*;<br>• guard 6 client = the plan's; attested daemon = the plan's;<br>• D10 domain busy with exactly this build.<br>**Then, in order:** build-root `ROOT_INTENT` → gate started → `GATE {pid, startTicks, bootId, invocation}` durable → release → `GATE_RELEASED` → monitor to EOF (kill on violation, overflow, deadline or shutdown) → `CLIENT_EXIT` (Path A) → `MONITOR` events → post-exit attestation → window under `Exclusive` → output (printed root, readlink, T5 validity) → build root (`CompleteBuildRoot`) → `evidence/1.json` (fsync, rename, dir fsync) → `EVIDENCE` → `TERMINAL = Classify` → `STATE` → root release (FAILED: input + build; SUCCEEDED: input). If `GATE` can't be journaled, the gate is aborted |
| Monitor | `hostexec/window.go` (`readStream`) + existing `hostbuild.StreamMonitor` | Build-client profile (types 0, 102, 103, 104, 105, 111), approved set = B, missing list = B. Lines ≤ 1 MiB; raw stream to `monitor.log` (bounded 256 MiB → `incomplete`, client killed); SHA-256 in the evidence. Shutdown → `interrupted`. A zero build-start count is never success by itself (N1) |
| T1 | Path A: `CLIENT_EXIT`. Path B: `hostexec/pathb.go` | Path B evaluates B1–B5 independently: B1/B2 compare the recorded and current invocation; B3 reads the own unit's `cgroup.procs` (`{self}`); B4 recorded PID absent or start ticks differ; B5 is the §9.2 scan, step by step (complete `getdents`, own PID present and read, in-scope by any UID field, `environ` to EOF ≤ 4 MiB with a final NUL, zombies terminated, vanished PIDs confirmed by rescan, ≤ 3 passes, 10 s for the **whole** scan). A reboot establishes B3/B4 only, never B5 |
| T2/T3 | `hostexec/window.go` | **Self-exit rule:** exit status (not a signal), not killed by Strata, monitor complete, no unbalanced start, no violation, daemon invocation unchanged. **Idle rule:** the nix-daemon cgroup subtree is exactly `{MainPID}` of the attestation; an unreadable cgroup, unknown `MainPID` or any other process → not established |
| T4 | existing `hostbuild.ObserveT4` + `lockobs.Source` | The planned lock set is every output of every B derivation (`LockPath`) |
| Window (§2.1) | `observeWindow` | 250 ms interval, 120 s bound (D9), stops at the first observation with T2, T3 and T4 all established; every observation recorded; a timeout is "not established". Injectable clock |
| Build root | `hostroots/buildroot.go` | `IntendBuildRoot`: the link must be absent, then `ROOT_INTENT {kind: build}`. `CompleteBuildRoot`: absent → `ROOT_FAILED not-created`; Strata's link → N45 publication + V + automatic entry → `ROOT_CREATED`; another target → `ROOT_MISMATCH` (preserved); a durability or V failure → unresolved (no record). Never re-registers, never removes |
| Recovery | `hostexec/recover.go` | Runs before `hostroots.Recover`:<br>• TERMINAL → unchanged;<br>• no GATE → nothing (hostroots: FAILED `interrupted-before-build`);<br>• committed EVIDENCE without TERMINAL → `TERMINAL = Classify(snapshot)`, the live result (its SHA-256 is checked; unreadable → RECOVERY, then as below);<br>• GATE without EVIDENCE → `PATH_B` (all of B1–B5, counts, invocations, boot IDs) → snapshot with `controllerRestartedBeforeEvidenceComplete` → UNCERTAIN `controller-restart`.<br>Never re-runs, never SUCCEEDED, never reopens admission. Idempotent |

**Interpretations, for review:**

| # | Point | Interpretation |
|---|---|---|
| N50 | B1/B2 need the controller invocation that started the client | `GATE` carries `invocation` beside `{pid, startTicks, bootId}` (additive) |
| N51 | **Empty build set and T4 (design inconsistency, not changed)** | The accepted 5b-3 `ObserveT4` returns "not established" for an empty planned lock set. With B = ∅, SC4 can't hold, so §2's `SUCCEEDED already-present` is unreachable: every no-op realisation ends UNCERTAIN (row 6, "SC4: T4 not established") and blocks admission until a resolution. [D] VM: exactly this. **Smallest proposed correction:** with B = ∅, T4 is established vacuously ("no planned lock: empty build set"), while the empty-set refusal stays for a non-empty B whose lock set is unexpectedly empty. Alternatively, 5b-7 doesn't realise an empty B at all (§5.5 "nothing is realised beyond root verification"). Decision needed |
| N52 | A client killed by someone else | Not a self-exit (signal); the classifier gives UNCERTAIN `unclassified` (row 12) when T1–T4 hold and the output is invalid without a Strata kill reason. [D] VM: exactly this. Unchanged |

**§21 item 10 (build-root intent without `ROOT_CREATED` at startup) is not implemented. It needs a design decision.** The live path settles the build root itself (`CompleteBuildRoot`). After a crash between `CLIENT_EXIT` and `ROOT_CREATED`, the intent stays **unresolved and preserved**, exactly as RS5 requires today. Because the restart makes the build UNCERTAIN (`controller-restart`, row 2), D10 blocks anyway, and no root is assumed.

**Proposal for review:** settle such an intent with the §11.5.1 sequence used for input roots:
- link absent → `ROOT_FAILED`;
- Strata's link to a valid path → re-register (K5) and verify → `ROOT_CREATED recovered`;
- path invalid → remove own link, `ROOT_FAILED target-invalid`;
- otherwise → `ROOT_MISMATCH` (preserved).

It would never change `TERMINAL`. Adopting it changes accepted RS5, hence the stop.

### Tests

**Unit:**
- `nixexec`:
  - `TestStartGateProtocol`: the test binary is the gate process (real fd 3, identity, release, abort, kill, `Wait` without release, slot busy);
  - `TestStartRealizationRefusals`;
  - `TestGateMainValidation`: 9 malformed invocations plus a missing marker; no byte, or a wrong byte, means no exec;
  - `TestParseStartTicks`; `TestPolicyTable` (row 9 refused by `run`).
- `hostexec`:
  - `TestRealizeSucceeds`: record order; release only after `GATE`; committed snapshot classifies identically;
  - `TestRealizePreconditions`: 9 cases, nothing written and Nix not started;
  - `TestGateNotDurableAborts`;
  - `TestRealizeClassifications`: unapproved derivation → FAILED `policy-violation`; substitution type 108 → violation; truncated stream → `monitor-incomplete`; build failure → `build-failed`; daemon restarted → `daemon-restarted`; worker still running → `completion-not-observed`; T4 held → `termination-unproven`; empty build set → `already-present` (unit, with T4 established by the fake);
  - `TestRealizeShutdown`, `TestRealizeDeadline`, `TestReadStreamBounds`, `TestWindow`, `TestSelfExitRule`;
  - `TestB5Scan`: clean; found; copied marker; prefix only; zombie; partial `environ`; over the bound; bad `Uid` line; own PID missing; persistent vanish; unreadable `environ`; listing error; whole-scan bound;
  - `TestB5VanishedConfirmed`, `TestEvaluatePathB` (incl. PID reuse, reboot with B5 clean and ambiguous);
  - `TestRecover`: no GATE; GATE only with B5 clean and ambiguous; idempotence; committed evidence = live.
- `hostroots`: `TestBuildRootLivePath`. All RC/RS/TL/N39/N44/N45 tests unchanged and passing.

**Defect found by these tests and fixed:** the B5 scan checked its 10 s bound only at the start of a pass, so one slow pass that finished could return `clean`. The bound now covers the whole scan, as §9.2 step 7 requires.

**Mutation checks (each caught):**
- Nix released before the durable `GATE`;
- `GATE` not durable but the gate not aborted;
- a missing or mismatched marker accepted;
- an unexpected derivation accepted;
- an unexpected activity type (108) accepted;
- a truncated stream treated as complete;
- client exit treated as daemon termination (restart ignored);
- workers or builders ignored by the idle rule;
- missing marker evidence taken as T1 (B5 ignored);
- an ambiguous B5 scan ignored;
- the window timeout taken as termination;
- admission reopened before `ROOTS_RELEASED`;
- a root intent taken as protection (V skipped);
- restart recovery treated as live evidence.

Two survived the first run, and each exposed a weak test that I fixed: the fake recorded the last release, not the first; and the B5 mutant was masked by the rescan. A missing journal fsync is not detectable by unit tests. JD's process-kill and hard-VM-stop evidence (Increment 9) covers it.

**VM (`nixos-host-exec`, the real daemon, `tools/execprobe` as `strata-controller.service`):** executed 2026-11-30 (`/tmp/strata-work/exec-vm6.log`, script 85.75 s), all subtests:

| Scenario | Result |
|---|---|
| Success | `SUCCEEDED built` (row 5). Records after FINAL_CHECK: `ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR ROOT_CREATED EVIDENCE TERMINAL STATE ROOTS_RELEASE_INTENT ROOTS_RELEASED`. T1 Path A; T2/T3 self-exit; T4 "no planned lock held"; monitor complete with 1 build start; 1 observation. The output is valid and **protected** by the build root (`nix-store --delete` refused); admission open |
| Empty build set | UNCERTAIN `completion-not-observed`, "SC4: T4 not established" (**N51**); admission blocked |
| Build failure | `FAILED build-failed` (row 10); admission open |
| Killed before `GATE` (`gate-after-start`) | no `GATE`; recovery settles FAILED `interrupted-before-build`; output never built; admission open |
| Killed after the durable `GATE`, before release (`gate-after-record`) | **nix-daemon logged no connection from the gated PID** (Nix never started); recovery: `PATH_B` B1–B5 established (B5 clean), UNCERTAIN `controller-restart` (row 2); admission blocked by this build; a second recovery writes nothing |
| Controller killed mid-build (`systemctl kill -s KILL`, client connected) | Path B established; UNCERTAIN `controller-restart`; `PATH_B` journaled; admission blocked |
| nix-daemon restarted mid-build | the old worker finished the build; UNCERTAIN `daemon-restarted` (row 4); admission blocked |
| Client killed from outside mid-build | UNCERTAIN `unclassified` (row 12, N52); output not valid |
| Frontier input deleted after rooting | refused by the preconditions (frontier V), no `GATE`; recovery: FAILED `interrupted-before-build` |
| Frontier input deleted after the durable `GATE` (probe paused there), so Nix also wants to build it | the monitor's missing-list check found `{top, dep}` ≠ approved `{top}` at record 5, **before any unapproved build start**; client killed (`violation`); `FAILED policy-violation` (row 8) |

**Limits:**
- VM only, not hardware; `use-cgroups = false` only.
- A builder that outlives its worker was not produced: the sandbox kills builders (S4).
- Between UNCERTAIN scenarios the controller state is reset by the test harness, because resolution is 5b-7.
- `ProtectProc=invisible` lets the controller's B5 scan see only its own processes (listed 1). B5 is supplementary by design: §9.2 scope.

### Status

5b-6 is implemented at unit and VM level, except for the §21 item 10 settlement (design decision) and the N51 inconsistency (decision). Neither weakens a gate: both fail closed (unresolved or UNCERTAIN). **5b-6 is not declared complete** until both are decided. *(Superseded by Increment 14: both decided, N50 verified.)*

## Increment 14: 5b-6 review decisions (RS5, N51, N50)

Authorised 2026-12-01 as a narrow corrective increment on the uncommitted 5b-6 work (base `bdf9373`). Nothing of 5b-7 was started; no API, CLI, sandbox, seccomp, D10, K5, K6, N19, N34–N36, N45–N49 or T1–T4 definition changed.

### Decision A: RS5 kept (§21 item 10 settled by "no settlement")

**Decision:** a build-root intent without a durable `ROOT_CREATED` stays **unresolved**. The §11.5.1-style settlement proposed in Increment 13 is **rejected**.

**Code:** no change. `hostroots.Recover` already skips every non-input intent ("§21 item 10; not recovered"), and `Release` touches only created roots. `hostexec.Recover` never reads root state. Only the live path (`CompleteBuildRoot`, while the controller still holds the reaped client's result) records `ROOT_CREATED`, `ROOT_FAILED not-created` or `ROOT_MISMATCH` for a build root.

**Startup rule, as tested:** whatever is at the link (absent, Strata's own link with its automatic entry, own link to an invalid output, foreign link, a regular file), recovery:
- writes no record naming the link (no `ROOT_FAILED`, `ROOT_CREATED`, `RECOVERY`, `ROOT_MISMATCH`);
- makes no registration call and changes neither the link nor its automatic entry;
- reports it `unresolved`, never `created` or `recovered` (no GC-protection claim without `ROOT_CREATED` and the N45 evidence);
- is idempotent.

**State separation (K6):** root registration, build execution, outcome and admission stay separate.
- An unresolved build intent does not by itself create execution uncertainty. With FAILED, admission is open.
- With no evidence, the build is in progress (D10 `busy`).
- With UNCERTAIN, admission is blocked.
- The realisation classification is identical with and without the intent.

**Tests:**
- `hostroots.TestRS5BuildIntentPreserved`: 5 link states × 3 execution states, two recoveries each.
- `hostexec.TestRecoverIgnoresRootIntent`.
- The accepted RS5 subtest of `TestRS` is unchanged.
- Mutation check: letting recovery settle build intents fails the test (30 assertions).

### Decision B: an empty build set never reaches `BuildClient` (N51)

**Decision:** T4 is unchanged; `ObserveT4` still returns "empty planned lock set", not established. 5b-7 detects B = ∅ before realisation and records the no-op through its own accepted path.

**Guard added:** `hostexec.ErrEmptyBuildSet` (wraps `ErrPrecondition`). The check sits in `preconditions`, after `VerifyPlan` and the journal's planning evidence (state BUILDING, `FINAL_CHECK` = plan ID, not yet gated), so a malformed or tampered plan and a missing `FINAL_CHECK` are refused as themselves. It refuses a verified plan whose `BuildSet` or `Closure.BuildSet` is empty **before the build-root intent and before the gate process exists**:
- nothing is written; no gate, no Nix, no stream;
- no `monitor.log` or evidence, no root, no outcome;
- the refusal is deterministic on repeat.

**Refusal code:** it is an internal realisation precondition, **not** a §13.1 API refusal code. §13.1 codes are API-facing and pre-BUILDING, and realisation is not reachable from the API. `RefusalCode` returns `""`; callers test `errors.Is(err, ErrEmptyBuildSet)`. No new API or CLI contract.

**5b-7 requirement (recorded, not implemented):** with B = ∅, 5b-7 must:
- validate the plan and the target output's validity;
- record the successful no-op (`already-present`) through its accepted path;
- never create a build-root intent, a start gate or a realisation operation;
- never call `Realize`.

**Tests:**
- `hostexec.TestRealizeEmptyBuildSet`: refusal, nothing written, no process action, no files, deterministic; a tampered empty plan and a missing `FINAL_CHECK` refused as such; a non-empty B succeeds.
- `hostbuild.TestObserveT4EmptyPlanNotEstablished`: nil and empty, unchanged semantics.
- The former unit case "empty build set → `already-present`" (it only passed because the fake T4 was established) was removed.

### N50: controller InvocationID verified and hardened

**Verification found two gaps, both fixed fail-closed:**
1. The invocation came only from the process environment (`INVOCATION_ID`), with no check that it was the owning unit's or even well formed. An empty value would have been written to `GATE`.
2. Path B treated a `GATE` with a missing PID (0) as "vanished" (B4), and accepted any non-empty, different string as B1/B2.

**Now:**
- **Source:** `Executor.Invocation` (`INVOCATION_ID`), checked against `Executor.UnitInvocation`. That is systemd's `InvocationID` of `strata-controller.service`, read by `nixattest.Host.UnitInvocationID` (`systemctl show -p InvocationID --value`, through the existing N19 `systemctl` launch site; `ParseInvocationID` accepts only 32 lowercase hex characters). It is never caller-supplied.
- **Before `GATE`:** a missing, malformed or unreadable invocation, or one that differs from the unit's, is a precondition refusal. Nothing is written and Nix is not started.
- **Journal:** `GATE {pid, startTicks, bootId, invocation}` in the build's own journal (bound to the build ID by the journal, durable before release).
- **Recovery:** `EvaluatePathB` requires a well-formed `GATE` (pid > 0, startTicks > 0, bootId, a valid invocation) and a current boot ID; otherwise nothing of B1–B4 holds. B1/B2 hold only if the current invocation is valid, **equals the unit's InvocationID now**, and differs from the recorded one. `PATH_B` journals `unitInvocation` too.
- **Role:** supplementary evidence that the starting controller invocation has ended. It never replaces PID, start ticks or boot ID (B4) or the marker scan (B5), and it never proves gate or client termination by itself. A reboot plus a valid invocation still needs B5.

**Tests:**
- `hostexec.TestRealizePreconditions`: 6 N50 cases (missing, malformed, upper case, another unit or invocation, unreadable, no source).
- `TestEvaluatePathB`: the recorded invocation missing or malformed; the current one malformed or not the unit's; the unit's unreadable; pid, start ticks or boot ID missing; no `GATE`; invocation OK but the client alive; invocation OK but B5 found or ambiguous; PID evidence with an invocation mismatch; a reboot without a current invocation.
- `TestValidInvocation`, `TestRecoverN50` (the executor wiring), `nixattest.TestParseInvocationID`.
- VM: see below.

**Mutation checks (each caught):**
- the empty-set guard;
- the invocation format check and the unit-equality check (`Realize`);
- each `GATE` well-formedness field (pid, start ticks, invocation);
- the current boot-ID check;
- the unit-equality check in B1;
- recovery wiring of the unit invocation;
- the parser's hex check;
- (RS5) build-intent settlement.

### VM

`nixos-host-exec` was **executed** 2026-12-01 (`/tmp/strata-work/f-exec.log`, script 69.44 s, exit 0). Every subtest passed. Changes against Increment 13:

| Scenario | Result |
|---|---|
| Empty build set (top output already valid) | Refused by the probe's `realize`: `emptyBuildSet: true`, `precondition: true`, no API code. Records unchanged (last record `FINAL_CHECK`): no `ROOT_INTENT`, `GATE` or `TERMINAL`. No build-root link, no `monitor.log`, no evidence; the output is still valid. The harness's startup recovery then settles the BUILDING build by the accepted "no GATE" rule: FAILED `interrupted-before-build`, never SUCCEEDED; admission open |
| Killed after the durable `GATE` (N50) | `GATE.invocation` is a well-formed ID of the killed invocation; pid and start ticks are present. `PATH_B`: `recordedInvocation` = `GATE.invocation`; the current `invocation` equals systemd's `unitInvocation` and differs from it; `b1`/`b2` true; UNCERTAIN `controller-restart` |
| All other scenarios | Unchanged from Increment 13. Every realisation now also passes the N50 unit-invocation check in the real `strata-controller.service` sandbox (`systemctl show`) |

**Full suites (2026-12-01):** `make vm-test` exit 0; it executed 13 VM tests, including `host-exec` again (151.34 s). `make nix-check` was rerun after a source-changed-during-evaluation abort caused by a documentation edit; that rerun exited 0 and executed 15 VM tests (the 13 plus `installer` and `install-ext4`). All are VM results, not hardware validation.

### Status

Decisions A and B are implemented as decided; N50 is verified and hardened. Gate matrix: addendum §18 (X6, S4, RS). 5b-6 is complete at unit and VM level for its scope. Remaining items belong to 5b-7 (RS4, the no-op path, resolution) or need hardware (power loss, P1, P5).


## Increment 15: stage 5b-7 (controller integration: target identity, build workflow, no-op, resolution, recover-root, API and CLI)

Authorised 2026-12-01 from the committed checkpoint `c2adc1e` (clean
tree). Production API enablement stays 5b-8; nothing of 5b-8 was started.
No host activation, profile or generation switching, reboot or workload
change.

### Decisions (2026-12-01, recorded in the addendum)

1. **API enablement follows §13.1/§20.** The handlers, orchestration and
   CLI are complete; the routes are registered only in builds made with
   the test-only `faultinject` tag (`internal/controller/buildapi_on.go`),
   so unit and VM tests exercise the real handlers. Production builds
   serve none of them (404); the CLI then says host builds aren't enabled.
2. **Target epoch and generation: persisted epoch and counter** (addendum
   §3).
3. **No-op: SUCCEEDED `already-present` with a registered output root**
   of a distinct kind (`output`), its own §11.5.1-style settlement, and
   the `NOOP` commit point (addendum §11.8). RS5 and §11.5.2 rule 7 are
   unchanged: a `kind: build` intent is still never settled by startup
   recovery.

### Safety of the distinct output-root kind (checked before coding)

§11.5.1's settlement is safe for an input root because only the
registration client (§5.3) can have created its link, and registration
can't build (K5). RS5 keeps a `kind: build` intent unresolved because its
link is created by the *realisation* client, whose outcome only
realisation evidence decides. The no-op output root is created only by the
registration client, at `<gcroots>/builds/<id>`, in a build that has no
realisation step. So §11.5.1 applies to it unchanged, with two guards:
the intent must name the build's own build link and registered output,
and the journal must have no realisation record (`GATE` or a `kind: build`
intent). Otherwise it stays unresolved. Temporary-link cleanup in the
shared builds directory touches only `<id>.tmp-<pid>-<n>` names of this
build's own intent whose target is its path (§11.7 rules).

### Interpretations for review

| # | Topic | Interpretation |
|---|---|---|
| N53 | Attestation around root registration | Before every registration (live, startup re-registration, recover-root): the accepted attestation's daemon invocation and the verified client must be the plan's (live) or stable (recovery). After V and the automatic entry and before `ROOT_CREATED`: the same check again. A change after leaves the intent **unresolved**: no `ROOT_CREATED` from the earlier evidence, nothing removed, and §11.5.1 settles it at the next startup. This is stricter than §10.5's list of checkpoints; it adds no new mechanism (the N19 reader). |
| N54 | Final check split | No Nix operation may run under `targetMu` (§2.1). So the final check re-verifies the Nix context and every frontier root first, then under `targetMu` compares the target and evaluation and journals `FINAL_CHECK` (and `BUILDING`). A daemon or client change in between is refused by realisation's preconditions before `GATE`, now with the §13.1 codes (`refused-configuration`, `refused-nix-version`) and still as `ErrPrecondition`; for the no-op, by the registration check (N53). |
| N55 | Refusals end the build FAILED | A refusal after admission ends the build `STATE FAILED` and `TERMINAL {state: FAILED, outcome: <refusal code>, refusal: true, reason}`, then releases every created root. The refusal code is not a `Classify` outcome (§13.1). Other failures before `BUILDING` end with `interrupted-before-build`; a shutdown writes nothing (startup recovery settles it), including a realisation precondition that fails because of the shutdown (corrected in Increment 16). Only a build without `GATE` is ever ended this way. |
| N56 | Vanished frontier path | A frontier path found invalid immediately before its registration is skipped (nothing written), and the re-plan picks it up (§5.4 step 4, §5.5 test list). Coverage still requires a root for every path of the final frontier. |
| N57 | Ordering and IDs | Build IDs have one-second resolution; history, "current" and retention order builds by their `ADMITTED` time (nanoseconds), then by ID. |
| N58 | recover-root order and journaling | §11.6 condition 7's unresolved-intent check is evaluated first, so that RS4's reply names the intent (such an intent exists only in a FAILED build, §11.5.2 rule 5). Each refused attempt is journaled `ROOT_RECOVERY_REFUSED` (record only; roots and classification unchanged). |
| N59 | Journal concurrency | `buildjournal.Journal` now has its own mutex (the §12.2 `jmu`, a leaf), so status reads and appends by the build's goroutine are safe; the orchestrator keeps one handle per build and never reopens a live journal (`Open` would treat a half-written tail as torn). |
| N60 | Admission needs an evaluation (decided: kept, Increment 16) | `registration.json` is written once at admission and must carry the output path (§12.1, §3), so a create request needs a successful evaluation of the current target by the verified planning client (N48). Without one: 409 `refused-target-state` ("evaluate it first"). The build doesn't start an evaluation itself. |

### What was built

- **Target identity** (`internal/controller/target.go`): the epoch and generation, `targetMu` around fetch and head publication, pin and unpin, durable state writes, `TargetSnapshot`, and `FinalCheck` (atomic under `targetMu`, with the §3 `LastApplied` re-verification, at most 3 times). Fail-closed states: D4, a malformed epoch, an inconsistent target, a generation that can't be persisted (then the head isn't published).
- **Orchestrator** (`internal/buildctl`): admission (D10) and creation under one lock; `registration.json` with the full §3 identity, requester UID, controller invocation and Strata version; the §5.4 workflow; the no-op path; resolve; recover-root with §11.6 conditions 1–7; retention (3 most recent SUCCEEDED); `record.json` materialised from the journal and regenerated at startup if it differs; startup recovery (5b-6 realisation recovery, committed no-op completion, root recovery, then retention) before the API is served. If startup recovery fails, host builds are disabled for the process (fail closed); the workload pipeline continues.
- **Roots** (`internal/hostroots`): the `output` kind, `RegisterInputChecked` / `RegisterOutputRoot` with N53, `RecoverRoot` and its startup settlement, startup re-registration (§11.5 row 2) for roots of every kind with N53, and the release of a FAILED build's output root.
- **Resolution** (`internal/hostexec/resolve.go`): §9.3 with Path A or B1–B6, T2/T3/T4 under the exclusive gate (bounded by D9's 600 s), T5, `resolution/1.json`, `RESOLUTION`, then the release. `RESOLVE_REFUSED` on anything not established. Idempotent; an interrupted release is completed by the next resolve or by startup recovery. A `journal-corrupt` build can't be resolved (§21 item 9).
- **API and CLI** (`internal/controller/buildroutes.go`, `internal/hostcli/builds.go`): the §13.2 endpoints and §13.3 commands, exit codes 0/1/2/3, the "not enabled" message.
- **Wiring** (`internal/controller/buildwire.go`, `run.go`; NixOS module): the controller configuration's `hostBuild` section (Nix client, Nix package, systemctl), written only with `strata.gitops.nixAttestation.enable`. The controller unit's sandbox is unchanged (module test).

### Tests

(Results: see "Verification" below.)

- `controller`: `TestTargetEpochAndGeneration`, `TestTargetStateFailsClosed` (D4, lost state, malformed or inconsistent state, persistence failure), `TestFinalCheck` (head moved, pinned, epoch differs, `LastApplied` re-verified), `TestFinalCheckRace` (race detector), `TestBuildSourceAdapter`, `TestHostBuildRoutesDisabled` (production: 404); test build: `TestHostBuildRoutes`, `TestHostBuildRoutesAuthorization` (403).
- `buildctl`: `TestBuildSequence`, `TestNoop` (no `GATE`, client, stream, evidence or build-root intent; a repeated request), `TestNoopRefusals`, `TestFreshnessAtEveryBoundary` (11 cases: target, daemon and client changes at every stage), `TestPlanningRefusals` (dry-run mismatch, malformed, empty, non-zero exit; registration failure; a lost root; re-plan; endless re-plan; no evaluation; `expect`), `TestRealizePrecondition`, `TestAdmission` (busy, refused-orphan-build, refused resolution, restart, not-uncertain, resolution reopens, serialised operations), `TestJournalCorruptBlocks`, `TestCrashRecovery`, `TestCrashAtCommitPoints`, `TestRecoverRootManager` (including RS4 in its natural state, retention), `TestRecordRegeneratedAtStartup`, `TestListAndStatus`.
- `hostroots`: `TestOutputRootLivePath`, `TestRegistrationAttestation`, `TestOutputRootRecovery` (absent, own link, collected, foreign, regular file, temporary link, realisation records, another path, FAILED release), `TestRecoverRoot` (both kinds; missing link, missing entry, collected, foreign, attestation change, interrupted ×2), `TestCreatedBuildRootReregistered`. `TestRS5BuildIntentPreserved` unchanged.
- `hostexec`: `TestResolve` (not established, established, T4 held, attestation unavailable, T5 unknown, not UNCERTAIN, Path B with B5 ambiguous and clean, reboot alone, journal-corrupt, interrupted release).
- `hostcli`: `TestBuildCommands`.
- Module: "gitops: host builds are configured only with the daemon attestation (5b-7)".
- VM `nixos-host-build` (new).

### Verification (2026-12-01)

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c make fmt-check lint test test-race` (after `go clean -testcache`) | 0 | executed: 62 package runs (including the `faultinject` runs of `controller` and `buildctl`), none cached; lint 0 issues |
| `nixos-host-build`, targeted (4 runs while developing) | runs 1–3 failed (harness: the test flake has no workload IR; a restarted controller needs a sync and evaluation; then a real defect, below), run 4 **0** | executed; run 4 test script 57.34 s |
| `make nix-check`, run 1 | **2** | executed `nixos-host-build` (PASS, again), agent, host, host-plan, incus, nix-attest, nic-names, install-ext4 (PASS); **`nixos-host-exec` FAILED** in its 5b-6 subtest "unexpected build activity" (below); the remaining 7 VM builds were stopped by that failure |
| `nixos-host-exec`, targeted rerun | 0 | executed (67.14 s); the subtest passed (`FAILED policy-violation`, missing list differs from B) |
| `make vm-test` | 0 | executed 7: gitops, host-roots, lock-observation, networks, storage, vms, installer; the others from the store |
| `make nix-check`, run 2 | 0 | "all checks passed!"; every VM test from the store (none executed in this run) |

**Defects found by the VM test and fixed:** (1) the 202 summary was read
after the workflow had started (now PENDING by construction); (2) admission
(D10) was decided after the target, so an UNCERTAIN build could be reported
as `refused-target-state` (D10 is now decided first and again atomically
with creation); (3) recover-root's §11.6 condition 3 used the current
target, unavailable after a restart until the next synchronization (it now
uses the controller's configured node and repository); (4) the build order
used one-second IDs (now `ADMITTED` time). Each has a unit regression test.

**Intermittent 5b-6 VM failure (not explained).** In `make nix-check` run 1
(16 VM tests concurrently), `nixos-host-exec`'s scenario in which root
deletes a rooted input (`nix-store --delete --ignore-liveness`, outside the
threat model) while the client is held at the gate ended SUCCEEDED `built`:
the deletion reported success, yet the client's stream showed only the
approved derivation built and the monitor was complete, so Nix evidently
found the input valid when it ran. The classification matches what the
stream shows (no unapproved build was observed); the subtest's premise
(Nix rebuilds the deleted input) didn't hold in that run. The run's full log
was not retained (`nix-check` doesn't print build logs), so the cause is not
established. The same subtest passed in the isolated rerun and in every
5b-6 run. 5b-7 changed no code on that path (realisation, gate, monitor).
It is recorded as an open flaky-test item, not as a pass.
*Resolved in Increment 16:* a race in the test-only fault injection (the
`pause` action), not in realisation; the subtest now asserts its premise.

**Not covered by VM tests (unit only):** a target change in the middle of a
running workflow (the VM test covers the generation moving between builds
and a stale admission), the 11 freshness boundaries, journal corruption,
the reboot case of AD, and production 404 (`TestHostBuildRoutesDisabled`;
the VM runs the test build).

### Status

5b-7 is implemented and verified at unit and VM level, within the scope
above. Production API enablement, S1–S8 merge tests, P1 and P5 are 5b-8;
physical power-loss validation is pending hardware. RS4 is PASS (unit + VM).
Open: N53–N60 for review; the intermittent `nixos-host-exec` result above
(both reviewed in Increment 16).

## Increment 16: 5b-7 review (protected-input investigation; N53–N60)

Authorised 2026-12-01 as a review and verification increment on the
uncommitted 5b-7 tree (baseline `c2adc1e`). No commit; nothing of 5b-8.

**Repository state at the start:** branch `m3/host-build`, HEAD `c2adc1e`;
22 modified tracked files and 22 intent-to-add files, nothing staged, no
untracked files. (Increment 15's final report said 18 and 26: a miscount
of the same set of paths, not a different state.)

### The protected-input result (Increment 15) — root cause

**Test.** `nixos-host-exec`, subtest "unexpected build activity: an
unapproved derivation is detected, never SUCCEEDED" (5b-6). The approved
build set is {`top`}; `top` depends on `dep`, whose output is a rooted
frontier input. The probe (`tools/execprobe`, running as the controller
unit) is held with `STRATA_FAULTPOINT=gate-after-record` and
`STRATA_FAULTPOINT_ACTION=pause`, i.e. after the durable `GATE` and before
the gate's release. Root then deletes `dep`'s output with `nix-store
--delete --ignore-liveness` (a store path, deleted through Nix's GC; outside
the threat model) and continues the probe. Intended property: Nix must then
also build `dep`, the monitor sees an unapproved derivation (missing list ≠
B), the client is killed and the build is never SUCCEEDED. The original
pass condition was only the final classification (not `""`, not SUCCEEDED)
plus the evidence's violation and kill reason; the premise (the input is
gone, the client not yet released) was never checked.

**What the failed run showed.** Only the tail of the `make nix-check` log
was retained (the stored build log was overwritten by the passing rerun of
the same derivation): `SUCCEEDED built` (row 5). Row 5 requires a complete
monitor, no violation, and a missing list exactly equal to B, so Nix's
own missing-list computation found `dep` valid when the client started.
`nix-store --delete` exits 0 only if the path is dead ([C] Nix 2.35.6
`src/libstore/gc.cc`: otherwise "Cannot delete path … since it is still
alive"), and daemon workers re-exec per connection (no stale path-info
cache, [C] `src/nix/unix/daemon.cc`). The two observations were
irreconcilable unless the client had run *before* the deletion.

**Instrumentation (read-only, kept in the test).** Before and after the
deletion and after realisation: guest uptime, `dep`'s validity and inode,
the probe's and the gate process's state and executable, referrers, roots,
the input-root links; the deletion's output; the journal, `monitor.log`
and the daemon journal afterwards. The premise is now asserted (below).

**Reproduction matrix** (sandboxed `nix build` of the check with a nonce
attribute, so every run executed; logs kept under the review's work
directory):

| Runs | Load | Result |
|---|---|---|
| interactive driver, 1 | none | not usable: outside the sandbox the VM sees the whole host store; Nix's "deleting unused links" exhausted virtiofsd's file descriptors and broke the VM's own Nix in the preceding subtest (environment artefact, not the anomaly) |
| `iso1`–`iso3` | alone, sequential | 3/3 PASS: `dep` valid → invalid and absent; FAILED `policy-violation`, missing list {top, dep} ≠ B |
| `L1x1`–`L1x6` | concurrently with each other and 10 other VM tests | 4 PASS; **2 failed the new premise check**: at the deletion the gate process was already a zombie and the daemon had accepted a connection from it (L1x3: daemon log 160.05 s guest time, before the test saw the probe stopped) |
| `L2x1`–`L2x6` (+2 `nixos-host-build`, 8 others) | concurrent, after the fix | 6/6 PASS, gate held (`S`, probe binary) at every deletion; host-build 2/2 PASS |
| `L3x1`–`L3x8` (+2 `nixos-host-build`, 6 others) | concurrent, after the fix | 8/8 PASS, gate held at every deletion; host-build 2/2 PASS; the 6 others PASS |

**Root cause: a race in the test-only fault injection.** The `pause`
action was `kill(getpid(), SIGSTOP)` and return. A process-directed signal
is delivered to a thread that wants it — usually the thread-group leader —
which then starts the group stop; until that reaches the calling thread,
the caller keeps running. In the probe the code after the fault point is
`proc.Release()`: the client was released and ran with `dep` still valid,
built only `top`, and exited, all before the probe actually stopped. The
test then deleted an input nothing needed any more and continued the probe,
which read the complete stream: SUCCEEDED `built` was the true outcome of
what ran. Host experiment (`kill(self, SIGSTOP)` followed by a pipe write,
the parent checking the pipe once the child is stopped): 0/500 when the
caller is on the leader thread (idle and under CPU contention); **478/500**
when the caller is on another thread while the leader sleeps.

Classification: **test harness race** (the fault-injection mechanism, plus a
test that did not assert its premise). Not an implementation defect: `GATE`
was durable before the release, the gate released Nix only on the byte,
the monitor and the classifier reported exactly what Nix did, and no
approved-set, monitor, T4, root or classification rule is involved or
changed.

**Corrections.**

- `internal/faultpoint` (`faultinject` builds only): `pause` registers for
  `SIGCONT` before stopping and returns only after it arrives, so nothing
  after the fault point runs until the test continues the process.
  Regression test `TestPauseIsExact` (helper process; the fault point hit
  from a non-leader thread while the leader sleeps): fails on its first
  trial against the old code, passes 500/500 (and 150/150 with `-race`)
  with the fix; 20 trials in `make test`/`test-race` (both now include
  `./internal/faultpoint/`). Note: merely registering a `SIGCONT` handler
  changes the timing enough that an incomplete mutant passed; the test was
  checked against the exact old code.
- `nixos-host-exec`: the subtest asserts its premise before continuing the
  probe: the gate process is alive, sleeping and still the probe binary
  (not `nix-store`); the daemon saw no connection from it; no
  `GATE_RELEASED`; the deletion exited 0 and `dep` is invalid and absent;
  the probe is still stopped. The intended property (unapproved build
  detected, never SUCCEEDED) is asserted unchanged.
- `nixos-host-build` (the only other `pause` user, the daemon restart during
  root registration, RS4): asserts that the controller stopped exactly
  after the first `ROOT_INTENT`, before `ROOT_CREATED`.
- The `stop` and kill actions are unaffected: the calling goroutine blocks
  (`select {}`) after the signal, so the code after the fault point never
  runs.

### Review corrections (each with a regression test that fails without it)

1. **N52 was defined twice.** Increment 13 already defines N52 (a client
   killed by someone else, committed in `c2adc1e`); Increment 15 reused it
   for "admission needs an evaluation". The new entry is renumbered **N60**
   (implementation notes and addendum §13 note); N53–N59 are unchanged.
2. **Shutdown during realisation's preconditions (N55).** `workflow`
   turned any `ErrPrecondition` from `Realize` into a refusal, even when the
   precondition failed because the controller's context was cancelled
   (the client check then reports `refused-nix-version`). Now a cancelled
   context writes nothing, as N55 states; startup recovery ends the build
   FAILED `interrupted-before-build` (no `GATE`).
   `TestRealizePrecondition` (shutdown case).
3. **No-op completion bound to the final-checked plan.** `completeNoop`
   (live and at startup) checked the `NOOP` evidence's hash, schema,
   validity and root, but not that it is the evidence of this build's
   `FINAL_CHECK` plan and registered output. It now requires evidence plan
   = `FINAL_CHECK` identity = `NOOP` plan, and evidence output =
   registration output = `NOOP` output; otherwise nothing is completed and
   startup recovery ends the build FAILED `interrupted-before-build`.
   Unreachable without rewriting the journal (the hash chain), but §11.8
   requires the committed evidence to verify. `TestCrashAtCommitPoints`
   ("NOOP of another plan").

### Refusal, root release and UNCERTAIN (§4 of the review)

| Point | Finding |
|---|---|
| Where FAILED-by-refusal can be written | `fail` is reached only from `run` (after `replay` shows no `GATE` and no `TERMINAL`) and from `workflow` on a `Realize` `ErrPrecondition` (nothing started, nothing written). Every error `Realize` returns before `GATE` is durable leaves Nix unstarted: the preconditions write nothing; a failure of the build-root intent, of the gate's start or of the `GATE` append happens before the release byte (the gate process, if started, is aborted by closing fd 3). Those after the intent are not `ErrPrecondition`; `run` then ends the build `interrupted-before-build`, exactly as startup recovery does for "no GATE", and a durable build-root intent stays unresolved (RS5) |
| After `GATE` | Never converted to FAILED by the orchestrator: the outcome is realisation's classification (T1–T4, §2) or, after a crash, startup recovery's (Path A/B). A client error alone is never treated as termination |
| Root release | `fail` releases only *created* roots of kinds input, build and output; an unresolved intent (input after an N53 change; build) is never touched (RS5; RS4 names it). UNCERTAIN keeps every root until `RESOLUTION` (T5) and its release; admission reopens only after `ROOTS_RELEASED` (D10, unit + VM) |
| Shutdown | Writes nothing (corrected above); startup recovery settles |
| Startup recovery | Unchanged 5b-6 rules: T1 by Path A or B1–B6, never by process exit alone |

### No-op lifecycle (§5)

Order as implemented and as §11.8 specifies: dry-run empty and = B →
coverage → `FINAL_CHECK {noop: true}` (no `BUILDING`) → `ROOT_INTENT {kind:
output}` → registration (K5, guard 7, N45, V and the automatic entry, N53
after-check) → `ROOT_CREATED` → output validity → V → N53 check →
`noop/1.json` (durable) → `NOOP` (commit point) → `STATE` and `TERMINAL
{SUCCEEDED, already-present, noop}` → input roots released. No
`BuildClient`, gate, stream, `monitor.log`, evidence snapshot or build-root
intent (unit `TestNoop`; VM no-op subtest). Startup settlement of an output
intent requires the build's own build link and registered output, and a
journal without `GATE` or a build intent (otherwise unresolved); ownership
is still checked by §11.5.1's rules (absent / Strata's own link to exactly
the path / foreign or ambiguous left untouched). Idempotent (repeated
recovery writes nothing, `TestCrashAtCommitPoints`, `TestOutputRootRecovery`).
Retention and `recover-root` treat the output root as a build root (§11.8;
`TestRecoverRootManager`, VM retention subtest). RS5 unchanged
(`TestRS5BuildIntentPreserved`).

### Split final check (§6)

| Race | Mechanism |
|---|---|
| Re-plan ↔ dry-run | The dry-run is of the final plan; its set must equal B; every F path is rooted before it (coverage) |
| Dry-run ↔ final check | Roots re-verified (V) and the Nix context compared before `FINAL_CHECK`; the plan ID binds source, target, node, client, daemon, B, F |
| Final check ↔ target change | The target and the evaluation are compared and `FINAL_CHECK` + `BUILDING` journaled under `targetMu`, which every target change (fetch/head, pin, unpin, with the durable generation) also takes (`TestFinalCheckRace`, `-race`). A change after `FINAL_CHECK` does not affect the checked build (§3) |
| Final check ↔ daemon/client change | `Realize`'s preconditions re-check the plan's client and attested daemon, the frontier roots, `FINAL_CHECK` = plan and `BUILDING`, before `GATE` (`refused-nix-version` / `refused-configuration`); a daemon change after `GATE` is row 4 (`daemon-restarted`) |
| Bypass | `Realize` refuses without `BUILDING` and a `FINAL_CHECK` for the exact plan, and never repeats realisation; only `buildctl` (and the test probe) call it |
| Recovery | Never re-runs realisation or the no-op path; a `BUILDING` journal without `GATE` ends FAILED; a `NOOP` completes only with evidence of the final-checked plan (corrected above) |

Verification: unit (`TestFreshnessAtEveryBoundary`, 11 cases;
`TestRealizePrecondition`; `TestFinalCheck`; `TestFinalCheckRace`). VM:
the generation moving between builds, a stale admission, and a daemon
restart during registration; a change between `FINAL_CHECK` and `GATE` is
unit-only.

### N53–N60 review

| # | Design reference | Implementation | Tests | Status |
|---|---|---|---|---|
| N53 attestation around registration | §5.3, §10.5 (stricter: adds checkpoints), §11.5.1 | `hostroots.register`, `RecoverRoot`, `settleIntent`; `buildctl.unchanged` | unit `TestRegistrationAttestation`, `TestFreshnessAtEveryBoundary`; VM daemon restart during registration (L2, L3 under load) | accepted and verified (unit + VM) |
| N54 final check split | §2.1 (no Nix under `targetMu`), §3, §9.1 | `buildctl.finalCheck`, `controller.FinalCheck`, `hostexec` preconditions | unit (above) | accepted; the change between `FINAL_CHECK` and `GATE` is **unit-verified only** |
| N55 refusals end FAILED | §13.1, §11.4, §2 (no `GATE`) | `buildctl.run`, `fail` | unit `TestPlanningRefusals`, `TestRealizePrecondition`, `TestNoopRefusals`; VM refusals | **targeted implementation correction made** (shutdown); then verified |
| N56 vanished frontier path | §5.4 step 4, §5.5 test list | `buildctl.protect` | unit `TestPlanningRefusals` (re-plan) | accepted; **unit-verified only** |
| N57 ordering by `ADMITTED` | §11.4 retention, §13.2 history | `buildctl.newestFirst` | unit; VM retention subtest | accepted and verified |
| N58 recover-root order and journaling | §11.6, §11.5.2 RS4, §12.4 | `buildctl.rootEligibility`, `hostroots.RecoverRoot` | unit `TestRecoverRootManager`, `TestRecoverRoot`; VM RS4 | accepted and verified |
| N59 journal mutex | §12.2 (`jmu`) | `buildjournal.Journal.mu` | unit with `-race` | accepted; **unit-verified only** |
| N60 admission needs an evaluation (was N52) | §12.1 (`registration.json` once, at admission, with the §3 identity incl. `.drv` and output) and §3 (formerly "VALIDATING obtains the evaluated system …"; now "re-confirms the evaluated system and its identity") | `buildctl.current`; VALIDATING re-confirms the evaluation (`fresh`) | unit `TestPlanningRefusals` (no evaluation); VM ("evaluate it first" after a restart and a target change) | **decided (below): kept**; documentation corrected (renumbered; §3 wording; §2.2 row 2); verified unit + VM |

Also reviewed, no change: the epoch and generation (unit
`TestTargetEpochAndGeneration`, `TestTargetStateFailsClosed`; VM: epoch
kept and generation advanced across a new commit); builds refused
until the epoch's first sync in the process (unit; VM after restarts); D4
fails closed with no recovery procedure (none authorised); resolve (unit
`TestResolve`; VM UNCERTAIN → resolve → D10).

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| sandboxed `nixos-host-exec` with a nonce, alone ×3 | 0 ×3 | executed |
| concurrent batch L1 (6 `nixos-host-exec`, 10 others), before the fix | host-exec 4×0, **2×1** (premise check); others 0 | executed |
| concurrent batches L2, L3 after the fix (14 `nixos-host-exec`, 4 `nixos-host-build`, 14 others) | all 0 | executed |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'` | 0 | executed: 64 package runs (incl. the `faultinject` runs of `controller`, `buildctl`, `faultpoint`), none cached; lint 0 issues |
| `golangci-lint run --build-tags faultinject` (`faultpoint`, `controller`, `buildctl`, `tools`) | 1 | not part of `make lint`; 2 findings in this increment's code fixed; 1 remaining, pre-existing (`faultpoint_inject.go` package-comment form, unchanged since `c2adc1e`) |
| `nix build .#checks.x86_64-linux.nixos-host-build` | 0 | executed (11 subtests, 55.98 s) |
| `nix build .#checks.x86_64-linux.nixos-host-exec` | 0 | executed (10 subtests, 69.60 s; gate held at the deletion; FAILED `policy-violation`) |
| `make nix-check` | 0 | "all checks passed!"; executed 15 VM tests (agent, gitops, host, host-build, host-plan, host-roots, incus, installer, install-ext4, lock-observation, networks, nic-names, nix-attest, storage, vms); `nixos-host-exec` from the store (the same derivation as the targeted run) |
| `make vm-test` | 0 | every VM test from the store (none executed in this run) |

After these runs only documentation changed (this section, the status
rows); no code or test changed.

### Status

The protected-input anomaly is explained and corrected (test harness);
the subtest now cannot pass without its premise. Three review corrections
were made, each with a regression test. No accepted contract changed.
N60 decided (below). Still pending: RS3 beyond unit level, physical power
loss, P1, P5, S1–S8 and production API enablement (5b-8). VM results are
not hardware validation.

### N60 decision (2026-12-01)

**Kept: admission requires an existing evaluation; creating a build never
starts one.** A build request needs a successful evaluation of the current
target by the verified client (N48), matching its commit, node and
evaluation target; otherwise it is refused (`refused-target-state` if
there is none, `stale` if it is of another target) and nothing is written.
Admission records the evaluated system's identity, including the `.drv`
and output paths, in `registration.json` (§12.1, unchanged). VALIDATING
re-confirms the evaluated system and its identity against the controller's
current recorded evaluation and runs no Nix; a missing or changed
evaluation ends the build FAILED with that refusal before planning. After
a controller restart the target must be synchronized and evaluated again
in the new process before another build is admitted (PR 5a results are
in memory).

*Rationale:* §12.1 writes the exact build identity, output path included,
once at admission, so the evaluation must exist then; evaluation and build
remain separate, observable operations (CLAUDE.md §6.1.1), and a create
request never hides a long-running evaluation.

*Documentation corrected (no code, test or behaviour change):* addendum §3
("VALIDATING obtains the evaluated system …" → re-confirms the evaluated
system and its identity, with the contract above); §2.2 row 2's caller
column, which listed VALIDATING as a caller of the system evaluation; §22.
The implementation already behaved this way (`buildctl.current`,
`buildctl.fresh`, `Controller.PlanningEvaluation`, which only reads the
recorded result).

## Increment 17: stage 5b-8a (production API enablement)

Authorised 2026-12-02 from `4bba583` (clean tree), after the 5b-8
pre-implementation review. 5b-8a only: no 5b-8b merge evidence, no 5b-8c
hardware validation. No host activation, switching or reboot.

### Decisions (2026-12-02)

| # | Decision |
|---|---|
| D1 | Runtime opt-in, default off: `strata.gitops.hostBuild.enable` |
| D2 | Evaluator isolation is a hard security gate: prove the evaluator's access in a VM first, then the smallest change that removes access to both the controller's and the agent's sockets |
| D3 | Keep root-or-`strata-operators`; no new role |
| D4 | Correct §13.2's create reply to the flat summary the implementation returns |
| D5 | 5b-8a (implementation), 5b-8b (merge evidence), 5b-8c (hardware) are separate; a passing 5b-8a doesn't make the branch merge-ready |
| D6 | Resolve cancellation needs its own design and journal review first; not implemented here (design note below) |

### R2: evaluator isolation, evidence first

Invariant: no process of the evaluation service (which processes
repository-controlled content) can use Strata's privileged local APIs.

**Before** (VM `nixos-eval-isolation`, probe as the actual
`strata-controller-eval@` unit, only `ExecStart` replaced): `uid=997
(strata-controller)`, groups `strata-controller` and `strata-operators`
(the user is a member); `GET /api/v1/config` on the controller's socket
**200**, `GET /api/v1/host` on the agent's socket **200**; its own trigger
socket reachable. The agent trusts that user as the controller for
Git-managed VMs (`--controller-user`). Incus's admin sockets refused; the
other reachable sockets are world-accessible system sockets.

**Attempt 1, identity (rejected by its own test):** removing the user from
`strata-operators` and granting the group to the controller service only
(`SupplementaryGroups`). The evaluator lost the group, but
`nixos-gitops` failed: the agent authorises callers by **user-database**
membership (`api.GroupAuthorizer`), not the process's groups ("uid 997
(strata-controller) is not in group strata-operators"). Every Strata
authoriser here is UID-based, so a group can't separate two processes of
the same user.

**Attempt 2, mount namespace only (rejected by its own test):**
`InaccessiblePaths = /run/strata` hid the sockets, but the probe still
connected to both through `/proc/732/root/run/strata/…` (the controller,
same user, visible under `ProtectProc=invisible`).

**Change:** `InaccessiblePaths = [ "/run/strata" ]` and `PrivatePIDs =
true` on `strata-controller-eval@` (systemd 262 in the VM; the option
exists since 257). **After:** `/run/strata/*` hidden, 3 processes visible
(its own), no `/proc/<pid>/root` route, both API requests fail (`000`);
the nix-daemon socket stays reachable; evaluation unchanged
(`nixos-gitops` 22/22, `nixos-host-build`). The user keeps
`strata-operators`, so the evaluator still holds that gid and the
controller's UID: the isolation is the sandbox, not the identity. A
dedicated evaluator user would add identity separation but needs a new
permission scheme for the controller's repository (the state directory
`/var/lib/strata-controller` is 0700, umask 0077); not done (recommended
for a later stage).

### What changed

- **R1 enablement:** `nix/modules/gitops/host-build.nix` (new): the option
  (default `false`) and its assertions (`gitops.enable`,
  `nixAttestation.enable`); the controller configuration's `hostBuild`
  section only with it (formerly with the attestation alone). Go: the
  compile-time switch (`buildapi_on.go`, `buildapi_off.go`,
  `HostBuildAPI`) is removed; `Server.Handler` registers the routes iff
  `Controller.Builds != nil`, which is only with the section and after
  startup recovery (`Controller.recoverBuilds`, extracted from `serve`;
  a failure clears `Builds`). The handlers and orchestration are
  unchanged; the route tests run in every build.
- **R2:** above (`nix/modules/gitops/default.nix`, eval unit).
- **R4:** `version.Info.FaultInjection` (`"faultInjection"`), from the
  compile-time `faultpoint.Enabled`; the text line says "[test build:
  fault injection]" only when true.
- **R5:** the CLI's `NotEnabled` names the option; usage text updated.
- **R6:** the build handlers refuse (403) when the caller's UID is
  unavailable, before calling anything; nothing is attributed to UID 0.
- **R7:** the audit line of a host-build request adds `code` (refusal or
  error code) and `build` (a build created by the request).
- **R8:** `expect.drvPath`: omitted, or a `.drv` store path by
  `hostbuild.ValidStorePath` (Nix's grammar); else 400.
- **Makefile:** the tagged runs add `./internal/version/`; help text.

Not changed: D10, the build and plan identity, the target epoch and
generation, attestation, the start gate, the monitor, T1–T5, the
journal and its hash chain, root registration and release, RS5, the
no-op, N60, startup recovery before the API, the controller's sandbox
(module test). Nothing reachable activates, switches or reboots.

### D6: resolve cancellation (design note; not implemented)

*Implemented in Increment 18 (stage 5b-8a-D6), with one change to this
note: the evidence file numbering, found necessary for retry.*

Today: the handler passes the request's context. The observation window
(`hostexec.observeWindow`) ignores it and runs to its bound (D9, 600 s);
T5's validity check then fails on the cancelled context and
`RESOLVE_REFUSED` records "T5 unknown". Roots are never released without
`RESOLUTION` (fail closed), but the recorded reason is wrong, and
controller shutdown waits for the window.

Proposal, for review:

1. **Client disconnect** doesn't cancel the operation: resolve runs in the
   controller's context (as a build does), the request waits for it, and a
   disconnected client finds the outcome in the build's record or by
   repeating `resolve` (idempotent; `busy` while it runs).
2. **Shutdown** cancels it: the window checks the context between
   observations, T5 isn't run, and a new record `RESOLVE_INTERRUPTED {uid,
   reason: "shutdown", observations}` is journaled (record only, no root
   change); a kill without it leaves no record, like today.
3. **Outcomes** stay distinct: `RESOLUTION` (resolved; the only record
   after which roots may be released), `RESOLVE_REFUSED` (observation
   complete, conditions not established), `RESOLVE_INTERRUPTED`
   (observation incomplete; never evidence). Startup recovery settles
   nothing for an interrupted resolve: the build stays UNCERTAIN, admission
   stays blocked, the operator retries.
4. **Retry:** `opMu` serialises; the next resolve observes afresh (no
   partial evidence is reused).

This needs: a new journal record type (`buildjournal` known types, §12),
the window's cancellation, and tests for disconnect, shutdown and kill at
each point. It changes the journal schema, so it waits for approval; the
current fail-closed behaviour is kept.

### Tests

- Unit: `controller` `TestHostBuildRoutesNotConfigured`,
  `TestHostBuildRoutesRecoveryFailed`, `TestBuildRoutesCallerRequired`
  (mutation-checked: without the check a build is created as UID 0),
  `TestBuildAuditLine`, `TestCreateExpectDrvPath`; `TestHostBuildRoutes`
  and `TestHostBuildRoutesAuthorization` now untagged; `version`
  `TestFaultInjectionReported`, `TestProductionBuildHasNoFaultInjection`
  (untagged), `TestTestBuildReportsFaultInjection` (tagged); `hostcli`
  exact not-enabled message.
- Module evaluation: off by default (the attestation alone doesn't enable
  it), the section with the option, the controller's sandbox unchanged,
  both assertions, the evaluator's sandbox settings.
- VM: `nixos-eval-isolation` (new), `nixos-host-build-prod` (new, the
  production package), `nixos-host-build` (test build, with the option).

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nixos-eval-isolation`, before the change | 0 (investigation, no assertions yet) | executed: the evaluator got 200 from both APIs |
| `nixos-gitops` with attempt 1 (identity) | **1** | executed: the agent refused the controller (UID-based authoriser) |
| `nixos-eval-isolation`, attempt 2 (mount namespace only) | **1** | executed: both sockets reachable through `/proc/<pid>/root` |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'` (final) | 0 | executed: 66 package runs (incl. the `faultinject` runs of `controller`, `buildctl`, `faultpoint`, `version`), none cached; lint 0 issues. Earlier attempts failed on formatting, two lint findings in the new tests, and the Nix execution boundary test (a module message named the daemon; reworded, the test unchanged) |
| `golangci-lint run --build-tags faultinject` | 1 | 1 finding, pre-existing (`faultpoint_inject.go` package comment, Increment 16) |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed: the production package, its check phase ran 29 Go package tests untagged (incl. `TestProductionBuildHasNoFaultInjection`, `TestHostBuildRoutesNotConfigured`) |
| `nix build .#checks.x86_64-linux.module-eval` | 0 | cases evaluated on the final sources (they run at evaluation time); the results derivation was unchanged, so its build was reused from the store |
| `nixos-host-build-prod` | 0 | executed (10 subtests, 40.98 s) |
| `nixos-eval-isolation` | 0 | executed (3 subtests) |
| `nixos-host-build` | 0 | executed (11 subtests) |
| `nixos-host-exec` | 0 | executed (10 subtests) |
| `nixos-gitops` | 0 | executed (22 subtests): evaluation through the isolated evaluator; the controller reaches the agent |
| documentation: link/anchor/table check of the changed Markdown, `git diff --check` | 0 | executed |

Not run: `make nix-check` and `make vm-test` (the other VM tests don't
depend on the changed code paths beyond the module, which the module
evaluation and the five VM tests cover). After these runs only this
section changed.

### Status

5b-8a is implemented and verified at unit, module and VM level (VM is
not hardware). 5b-8 is **not** complete: 5b-8b (VM merge tests S1–S8,
T-FOD-present, B5, J, K-derived; §18 reconciliation) and 5b-8c (P1, P5 on
hv-02) remain, as do RS3 beyond unit level and physical power-loss
validation. D6 awaits approval of its design. Open recommendation: a
dedicated evaluator identity.

## Increment 18: stage 5b-8a-D6 (resolve cancellation and interruption)

Implements the D6 design of Increment 17 (approved 2026-12-02). It changes
durable journal semantics (one new record type), so the lifecycle and its
crash boundaries were written down, and the journal ordering checked
against the root-release invariant, before the code changed.

### Findings before the change

- The resolve handler passed the request's context. The observation
  window ignored it (it ran to its 600 s bound); T5's validity check then
  failed on the cancelled context and `RESOLVE_REFUSED` recorded "T5
  unknown": an interruption recorded as a completed refusal. Shutdown
  waited for the window. Roots were never released without `RESOLUTION`.
- **Liveness defect (pre-existing, fail-safe):** the resolution evidence
  file was always `resolution/1.json`, written with `O_EXCL` on
  `1.json.tmp`. An attempt stopped after creating either file and before
  `RESOLUTION` (a crash, a kill, a failed append) made every later attempt
  fail ("file exists"), so the build could never be resolved and admission
  stayed blocked. No root was released (the invariant held), but retry
  was impossible. Fixed here (below), because D6's retry semantics require
  it.
- Every decision that releases roots or reopens admission keys on the
  literal record type `RESOLUTION`: `hostexec.viewResolve`,
  `hostroots` replay (startup completion of the release, `BuildStatus` for
  D10), `buildctl` replay (`resolved`, the record view). No code reads a
  `RESOLVE_REFUSED` payload for a decision. A new type is therefore inert
  everywhere except `buildjournal.knownType`.

### Resolve lifecycle and crash boundaries

| # | Transition | Component | Durable record | `opMu` | Roots | Process stops here → startup recovery |
|---|---|---|---|---|---|---|
| 1 | Not accepted: invalid or unknown ID, node, caller, `busy`, controller shutting down | handler, `buildctl.Resolve` | none | not taken (`busy`: another holds it) | unchanged | nothing to do |
| 2 | Accepted: `opMu` taken, the operation started in the controller's context (not the request's), counted by the manager's wait group | `buildctl.Resolve` | none | held | protected | build UNCERTAIN, unresolved; all roots kept; admission blocked |
| 2a | Refused before observing: journal-corrupt, not UNCERTAIN, plan unusable | `hostexec.Resolve` | none (unchanged) | held → released | unchanged | as 2 |
| 3 | Observing: T1 (Path A, or Path B now), attestation, `nixGate` exclusive, T2–T4 every 250 ms up to 600 s, then T5 | `hostexec.Resolve` | none: observations are in memory only | held | protected | as 2 |
| 4 | Evidence complete (T1–T5 established) | `hostexec.Resolve` | `resolution/<n>.json` written and fsynced, **not committed** | held | protected | as 2: an uncommitted file is never evidence and never read; the next attempt uses the next unused `n` |
| 5 | Evidence not established (window complete, or T5 unknown with the controller running) | `hostexec.Resolve` | `RESOLVE_REFUSED {uid, observations}` | held | protected | as 2 |
| 6 | Interrupted: controller shutdown before the evidence is complete (before or during the window, or before T5 answered) | `hostexec.Resolve` | `RESOLVE_INTERRUPTED {uid, reason, stage, observed}` if the append completes; nothing otherwise | held until the append returns | protected | as 2, whether or not the record is durable |
| 7 | Resolution committed | `hostexec.Resolve` | `RESOLUTION {uid, conclusion, sha256, n}` (**the commit point**) | held | still protected | `hostroots` recovery completes the release (§9.4, unchanged) |
| 8 | Roots released | `hostroots.Release` | `ROOTS_RELEASE_INTENT` … `ROOTS_RELEASED` | held | released | intent without `ROOTS_RELEASED`: completed at recovery (unchanged) |
| 9 | Recovered after a restart | `buildctl.Recover`, before the API | only what 7–8 need | no API yet: no operation can run | per the records | — |

Rules:

1. **Client disconnect** ends only the request: the handler returns
   (`503 detached`, seen only in the audit line), the operation continues
   under the controller's context, `opMu` stays held (a new resolve gets
   `busy`), and its outcome is the build's record (`resolution`, or the
   new `lastResolve` field) or a repeated `resolve`.
2. **Controller shutdown** cancels the operation's context. The window
   checks it before every observation and its sleep is cancellable, so it
   stops within one observation (≤ 250 ms plus the observation itself).
   An incomplete window or a T5 not answered → `RESOLVE_INTERRUPTED`; never
   T5 after an interrupted window; never `RESOLVE_REFUSED` for an
   interruption. A shutting-down request waits (≤ 5 s) for that outcome and
   gets `503 interrupted`. Shutdown waits for the operation (the
   controller's `Wait`), so the record is written before exit unless the
   process is killed.
3. Evidence complete before the cancellation (T1–T4 established in a
   finished window and T5 answered) is complete evidence: the resolution
   may be committed. Completeness, not the clock, decides.
4. **Only `RESOLUTION` releases roots**, unchanged: `RESOLVE_INTERRUPTED`
   is in no replay, and has no decision attached to it anywhere.
5. **Retry:** a new attempt observes T1–T5 afresh (nothing of an earlier
   attempt is read; partial observations were never written as evidence).
   Attempts are numbered in the record's `attempt` field (1 + the number
   of earlier `RESOLVE_REFUSED`, `RESOLVE_INTERRUPTED` records); a killed
   attempt leaves no record and gets no number. The evidence file is the
   first unused `resolution/<n>.json`; leftovers of a stopped attempt
   (`<k>.json`, `<k>.json.tmp`) are kept, never read and never evidence.
   `RESOLUTION` names its `n`; a historical `RESOLUTION` without `n` means
   1.

Ordering check (root-release invariant): the only append that precedes a
release is `RESOLUTION` (7 before 8), and `RESOLUTION` is appended only
after the evidence file is durable and T1–T5 were all established in this
attempt. Every other stopping point (1–6) leaves the journal without
`RESOLUTION`, which every replay reads as unresolved. The new record and
the new file numbering add no path to a release.

**Compatibility:** historical journals are read unchanged (no record is
reinterpreted; `attempt` 0 on older resolve records means "not
numbered"). A journal with `RESOLVE_INTERRUPTED` read by an older binary is
journal-corrupt for it (unknown type), so it blocks admission: fail
closed. No format version change: the record format (§12.2) is
unchanged; only the set of known types grows.

### What changed

- `buildjournal`: `RESOLVE_INTERRUPTED` is a known record type (the
  record format, hash chain and verification are unchanged).
- `hostexec`: the window takes an optional context (resolve only; the
  realization window passes none and is unchanged) checked before every
  observation, and reports whether it was cut; the resolve's sleep is
  cancellable. `Resolve` ends an incomplete attempt with
  `RESOLVE_INTERRUPTED` (stages `before-observation`, `window`,
  `before-t5`, `t5`), numbers attempts in the `attempt` field, writes the
  evidence to the first unused `resolution/<n>.json` and records `n` in
  `RESOLUTION`.
- `buildctl`: `Resolve` accepts (lock, not shutting down, request not yet
  ended) and runs the attempt in a goroutine with the controller's context,
  counted by the manager's wait group (the controller's shutdown waits for
  it). The lock is released only after the outcome is journaled and
  `record.json` materialised, and only then is the outcome reported
  (reporting first let an immediate retry see `busy`; found by
  `TestAdmission`). New outcomes: `ErrDetached`, `ErrNotAccepted`,
  `CodeInterrupted`, `CodeUnavailable`. The record gains `lastResolve`.
- `controller`: 503 for `interrupted`, `unavailable`, `detached`,
  `not-accepted` (the code is in the audit line).
- CLI: `strata host show` prints `Last resolve:` for a refused or
  interrupted attempt.

### Tests

- Unit, `hostexec` (`resolve_d6_test.go`): `TestResolveInterrupted` (shutdown
  before the observation, after T1 and the attestation, during the window,
  after a complete window before T5, during T5: `RESOLVE_INTERRUPTED` with
  uid, reason, stage, observed and attempt; no refusal, resolution,
  evidence file, classification change or release; T5 not run after an
  incomplete window; the gate released; then a retry observes afresh, every
  observation later than the interruption, attempt 2, resolution released);
  `TestResolveCompleteBeforeShutdown` (complete evidence → `RESOLUTION`; a
  complete, unestablished window → `RESOLVE_REFUSED`);
  `TestResolveInterruptedNotPersisted` (the append refused, then a torn
  tail: quarantined at reopen, nothing changed, the retry resolves);
  `TestResolveStoppedAttemptLeftovers` (`1.json.tmp`, `1.json`,
  `1.json`+`2.json.tmp` left: committed as the next number, the leftovers
  untouched); `TestResolveAttempts` (refused #1, interrupted #2,
  resolution #3; idempotent after).
- Unit, `buildctl` (`resolve_d6_test.go`): `TestResolveClientDisconnect`
  (before acceptance: nothing started; during the observation: the
  operation's context not cancelled, resolve and recover-root `busy`, roots
  protected and admission blocked until the outcome, the outcome then in the
  record); `TestResolveShutdown` (interrupted within `ShutdownWait`, `Wait`
  returns, no lock leak, nothing accepted while shutting down, restart:
  unresolved and protected, the retry resolves with `RESOLVE_INTERRUPTED` <
  `RESOLUTION` < `ROOTS_RELEASED`, restart after the release: open);
  `TestResolveDetachedThenShutdown`.
- Unit, `hostroots`: `RESOLVE_INTERRUPTED`, well formed and malformed (with
  `RESOLUTION`'s fields), neither reopens admission nor makes recovery
  release anything nor reads as resolved.
- **Mutations (each applied, run, restored byte-for-byte):** M1 `hostroots`
  replay treats `RESOLVE_INTERRUPTED` as `RESOLUTION` → killed (admission
  open); M2 the same in `hostexec.viewResolve` → killed (the retry returned
  the "existing" resolution and released roots); M3 the same in `buildctl`'s
  replay → killed (record resolved); M4 the operation in the request's
  context → killed (the disconnect cancelled it); M5 no check of the cut
  window → killed (the interruption recorded as `RESOLVE_REFUSED`, the
  pre-D6 behaviour; a zero-observation case panics); M6 the fixed
  evidence number → killed (retry fails "file exists"); M7 no T5
  cancellation check → killed (recorded "T5 … context canceled" as a
  refusal); M8 outcome reported before the unlock → killed (`busy`).
- VM, `nixos-host-build` (test build): a real daemon build (busybox
  `sleep`) keeps the idle rule unestablished. Shutdown during the window:
  the controller stopped in 0.1 s; reply `503 interrupted`;
  `RESOLVE_INTERRUPTED {reason: controller-shutdown, stage: window,
  observed ≥ 1, uid 0}`; audit line `status 503, code interrupted`; after
  the restart: unresolved, roots created, none released, `lastResolve`
  interrupted, admission blocked. Client disconnect (curl timed out, exit
  28): the controller active, a second resolve `busy`, nothing recorded
  until the daemon went idle; then the detached attempt recorded its own
  outcome (attempt 2), audit `code detached`. In the run, that outcome was
  `RESOLVE_REFUSED`: T1 (Path B) B3 (the controller's cgroup had other
  processes at that moment) and B5 (an unreadable `environ`), the
  pre-existing fail-closed behaviour the test's retry loop already
  tolerates; the next attempt resolved, with `RESOLVE_INTERRUPTED` <
  `RESOLUTION` < `ROOTS_RELEASED`, admission open.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'` (final Go sources) | 0 | executed: 66 package runs, none cached (incl. the `faultinject` runs); lint 0 issues. An earlier run failed on 4 lint findings in the new code (fixed) |
| `golangci-lint run --build-tags faultinject ./...` | 1 | 1 finding, pre-existing (`faultpoint_inject.go` package comment) |
| mutation runs M1–M8 | — | executed; all killed; files restored and compared |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed (production package; its check phase runs the untagged Go tests) |
| `nixos-host-exec` | 0 | executed (10 subtests) |
| `nixos-host-build-prod` | 0 | executed twice, the second on the final sources (10 subtests) |
| `nixos-host-build` | 1, 1, 0, 0 | executed: 1st, the test script's type check (a variable shadowed the driver's `log`); 2nd, the fixture's busy build failed (`sleep` not on the builder's PATH; `pgrep` matched its own shell), so the daemon was idle and the resolve correctly resolved: the scenario's precondition, not the code; 3rd and 4th (final sources) passed, 14 subtests |
| nixfmt, statix, deadnix; `git diff --check` | 0 | executed |

Not run: `nixos-eval-isolation`, `nixos-gitops` (no code path they cover
changed), `make nix-check`, `make vm-test`. No hardware validation; RS3
remains unit-level; physical power loss pending.

### Status

5b-8a-D6 is implemented and verified at unit (mutation-checked) and VM
level. 5b-8 is **not** complete: 5b-8b and 5b-8c remain, as do RS3 beyond
unit level and physical power-loss validation. ADR-0028 stays Proposed.
Residual: a kill (not a shutdown) during a resolve leaves no record of the
attempt (by design: nothing to settle). *The acceptance/shutdown race
noted here first is closed; see the verification closure below.*

### Verification closure (2026-12-02)

Three gaps of the first 5b-8a-D6 report were closed.

**1. Production package coverage.** The two D6 test files were untracked.
The package's source is a `lib.fileset` of the flake's git source, which
contains tracked and intent-to-add files only, so the package's check
phase never compiled them. They are now intent-to-add (`git add -N`, as
the other new files of 5b-8a; no content staged). Evidence: the
production package build's check phase (`checkFlags = [ "-v" ]`) ran and
passed all 12 tests of the two files (`TestResolveInterrupted`,
`TestResolveCompleteBeforeShutdown`, `TestResolveInterruptedNotPersisted`,
`TestResolveStoppedAttemptLeftovers`, `TestResolveAttempts`;
`TestResolveClientDisconnect`, `TestResolveShutdown`,
`TestResolveDetachedThenShutdown`, `TestResolveShutdownWinsAcceptance`,
`TestResolveAcceptanceWinsShutdown`, `TestResolveAcceptanceShutdownRace`,
`TestRefusalMessageCodeOnce`) in 29 package runs.

**2. Acceptance/shutdown linearisation.** The acknowledged race (a resolve
accepted as shutdown began could `Add` to the wait group after the
shutdown's `Wait` had seen zero, escaping it) is closed:

- `buildctl.Manager.accept` is the linearisation point. Under `acceptMu`
  it refuses (`503 unavailable`, nothing registered) if the shutdown
  transition happened (`closing`) or the controller's context ended;
  refuses `not-accepted` if the request has ended; otherwise registers the
  resolve in a dedicated wait group (`resolves.Add(1)`) **before**
  releasing `acceptMu`. Then the acceptance is logged ("host build resolve
  accepted", build, uid), and only then does the operation start.
- `Manager.Shutdown`, called by the controller's `Run` once its context is
  cancelled (before `Wait`), sets `closing` under `acceptMu` and only then
  waits for `resolves` and the running builds.
- Race-safety: both critical sections take `acceptMu`, so they are totally
  ordered. If `accept` is first, its `Add` precedes Shutdown's transition
  and so its `Wait`: tracked. If Shutdown is first, `accept` sees `closing`:
  refused, nothing registered. `acceptMu` is held only for these checks,
  never during an operation; it is independent of `opMu`, `mu` and the
  controller's locks (taken after `opMu`, never the reverse).
- Unchanged: a client disconnect after acceptance doesn't cancel the
  operation; shutdown (the cancelled context) interrupts an incomplete
  attempt (`RESOLVE_INTERRUPTED`); complete evidence may still commit
  `RESOLUTION` while shutdown waits; a hard kill leaves no record, the
  build unresolved and protected. Build creation keeps its own wait group
  and pattern (outside this change).

Deterministic tests (`buildctl`, also under `-race`):

- **Case A, shutdown wins** (`TestResolveShutdownWinsAcceptance`): the
  transition is observed (a hook after it), then a resolve: `unavailable`;
  no registration (a hook inside `accept` never ran), the operation never
  started, nothing journaled, `opMu` free; with and without the ended
  context, and with the context ended before the transition.
- **Case B, acceptance wins** (`TestResolveAcceptanceWinsShutdown`): a hook
  after acceptance cancels the controller's context and starts Shutdown,
  waiting for its transition, before the resolve starts. The resolve then
  runs; while it is unfinished Shutdown has not returned; Shutdown returns
  only after the one terminal record: `RESOLVE_INTERRUPTED` (incomplete;
  no release; roots protected), or, with complete evidence, `RESOLUTION`,
  `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED` (admission open).
- Supplementary stress (`TestResolveAcceptanceShutdownRace`, 50 rounds,
  `-race`): both orders occurred (one run: 34 refused, 16 accepted and
  tracked); never an accepted resolve without its record at shutdown.
- Mutations: MA (no `closing` check) → Case A fails (deterministic); MB
  (Shutdown doesn't wait for `resolves`) → Case B fails in 20 of 20 runs;
  MC (registration after `accept`, outside `acceptMu`) → Case B fails in
  40 of 40 subtest runs. Restored byte-for-byte.

**3. Successful detached resolve in the VM.** The first disconnect
scenario's refusal came from the controller's startup sync running just
after a restart: its `git`/`ssh` children were in the controller's cgroup
(B3), and `ssh` is non-dumpable (B5 `environ` unreadable). The VM
scenarios are now deterministic:

- Acceptance boundary: the controller's "host build resolve accepted" log
  line (written after registration, before the operation starts). The
  client is a transient unit running curl; stopping the unit after that
  line is the disconnect (audit `code detached`). No sleeps.
- **Refusal (kept, now deterministic):** a process placed in the
  controller's cgroup (what B3 guards against); after acceptance and the
  disconnect, the resolve continued (`busy`, nothing recorded, roots
  protected, admission blocked) until the daemon went idle, then
  `RESOLVE_REFUSED` (attempt 2) with `T1 (Path B): B3: own cgroup has
  [...]`; still unresolved and blocking.
- **Success (new):** the stray removed and the controller quiet (its
  cgroup is exactly its main process, no other process of its user); a
  daemon build keeps the window running; after acceptance the client
  disconnects; the resolve continues (`busy`, no record, roots protected,
  admission blocked); the daemon goes idle; exactly one `RESOLUTION`
  (attempt 3, uid 0, its `resolution/<n>.json` hashing to its `sha256`),
  and the records after acceptance are exactly `RESOLUTION`,
  `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`; whole journal
  `RESOLVE_INTERRUPTED` < `RESOLVE_REFUSED` < `RESOLUTION` <
  `ROOTS_RELEASED`; the build stays `UNCERTAIN`, resolved; no created
  input or build root; admission open. (The build's build-root intent,
  left by the killed realisation, stays `unresolved`: RS5, unchanged.)
  Executed twice (the second with `--rebuild`), identical outcomes.

**Message:** a refused resolve rendered its code twice
(`interrupted: interrupted: …`): `buildctl` put hostexec's whole message
(code included) in the refusal's reason, and `Refusal.Error()` prefixes
the code. The reason is now the conditions alone; the `code` and
`conditions` fields are unchanged (`TestRefusalMessageCodeOnce`; the VM
reply has `interrupted:` once).

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed: 66 package runs, none cached; lint 0 issues |
| focused `go test -race -count=3` of the ordering tests; mutations MA–MC | 0; killed | executed |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed; check phase ran the 12 D6 tests (above) |
| `nixos-host-exec` | 0 | executed (10 subtests) |
| `nixos-host-build-prod` | 0 | executed (10 subtests) |
| `nixos-eval-isolation` | 0 | executed (3 subtests) |
| `nixos-gitops` | 0 | executed (22 subtests) |
| `nixos-host-build` | 1, 1, 0, 0 | executed: 1st, the fixture's stray process was also `sleep 900` (the busy build's stop check waited for it); 2nd, the transient `hb-busy` unit's name wasn't reusable (a killed nix-build left it failed); 3rd and 4th (`--rebuild`) on the final sources passed, 14 subtests |

## Increment 19: build completion and root-release semantics (5b-8a follow-up)

The parallel `make vm-test` run of Increment 18 failed in
`nixos-host-build-prod`'s full build: `strata host build --wait` returned
`SUCCEEDED` while the build's input roots were still `created`. That is not
only test timing: the completion contract callers rely on was undefined.
Design first (below), checked against the current code, then the change.

### Findings (current code)

- Realisation (`hostexec` `commit` → `terminal`): `EVIDENCE` (the commit
  point), `TERMINAL {state}`, `STATE`, then `Roots.Release`: input roots of
  a SUCCEEDED build; input and build roots of a FAILED one. `Release`
  journals `ROOTS_RELEASE_INTENT {links}`, unlinks, then `ROOTS_RELEASED`
  (all unlinked) or `RECOVERY {decision: release-incomplete, preserved}`
  (some link not removable: kept, so still a root).
- No-op (`buildctl` `completeNoop`): `STATE`, `TERMINAL SUCCEEDED
  already-present`, then the input roots' release; the output root stays.
- Refusal before BUILDING (`buildctl` `fail`): `STATE`, `TERMINAL FAILED`,
  then input, build and output roots released.
- UNCERTAIN: nothing released until `RESOLUTION` (D6, unchanged), then
  input and build roots.
- Startup recovery (`hostroots` step 4) completes every one of these:
  roots of the required kinds still created after `TERMINAL` → `Release`;
  a pending intent is completed with its own link list (no second intent);
  after `release-incomplete` the intent stays pending and is retried at the
  next start. Idempotent: an absent link is removed successfully.
- Admission (D10) treats a build as in progress until `TERMINAL`; input
  roots of a finished build don't block. Release only lowers protection of
  a finished build's inputs: a pending or incomplete release keeps more
  roots, never fewer.
- Callers that assume "SUCCEEDED ⇒ inputs released": `strata host build
  --wait` (returns at the first terminal state) and the VM test's full
  build. The API exposes the state and `rootReports`, but no completion
  condition for the release.

### Models

- **A. `SUCCEEDED` is the build's outcome; root release is a separate,
  observable stage.** The state stays exactly what `TERMINAL` records (the
  classification of committed evidence). A new derived field reports the
  release; callers that need it wait for it.
- **B. The visible `SUCCEEDED` is held back until the release is
  journaled.** Rejected: `TERMINAL` is the journal's terminal commit and
  every replay (recovery, retention's "SUCCEEDED builds", recover-root,
  admission) keys on it; B needs a second notion of terminal state, or a
  view that contradicts the journal, and it reinterprets historical
  journals. A release failure (a root kept, which is safe) would make a
  build whose output was built, verified and rooted look not succeeded: a
  false negative about the build, caused by cleanup. And FAILED builds
  release roots too: B would hide failures as well.

**Chosen: A.**

### Contract

The record (and every summary: create, list, show, `configuration`'s
`build`) carries `rootRelease`, derived from the same journal snapshot as
`state`:

| `rootRelease` | When | Roots |
|---|---|---|
| (absent) | not terminal | as the build's stage requires |
| `withheld` | UNCERTAIN, no `RESOLUTION` | every root kept (D6, D10) |
| `pending` | terminal (or resolved), and a required root is still created or a required link is in an intent without `ROOTS_RELEASED` | still roots: protected |
| `incomplete` | the pending intent's release ended `release-incomplete` | the preserved links are still roots; retried at the next controller start |
| `complete` | no required root created, no required link pending; for a resolved UNCERTAIN build, `ROOTS_RELEASED` after `RESOLUTION` | released |

Required kinds: SUCCEEDED, input; FAILED, input, build and output;
resolved UNCERTAIN, input and build. Unresolved intents (RS5) are never
"released": they stay `unresolved` in `rootReports` whatever
`rootRelease` says, which concerns created roots only.

**State-machine acceptance rule.** Per build, `rootRelease` moves only
along: absent → `withheld` → `pending` (UNCERTAIN, at `RESOLUTION`);
absent → `pending` (at `TERMINAL` SUCCEEDED or FAILED); `pending` →
`complete` (`ROOTS_RELEASED` covering every required root) or
`incomplete` (`release-incomplete`); `incomplete` → `complete` or stays
(a retry at startup). `complete` is absorbing for the required kinds. A
record never shows `complete` while a required root is `created`. The
**overall operation is settled** exactly when the state is terminal and
`rootRelease` is not `pending`; `strata host build --wait` returns only
then (the summary's `settled` field since the review below; first a
`Settled()` method). Exit codes are
unchanged (by state; SUCCEEDED is 0 also with `incomplete`, which is
printed and in `--json`: a kept root is a cleanup outcome, not a build
outcome).

- Execution success: `TERMINAL SUCCEEDED` (unchanged).
- Release intent: `ROOTS_RELEASE_INTENT` (unchanged).
- Release completion: `ROOTS_RELEASED` (unchanged).
- Overall completion: terminal ∧ `rootRelease` ≠ `pending`.
- Uncertain or interrupted cleanup: `pending` (interrupted: recovery
  completes it) or `incomplete` (a link couldn't be removed: kept).
- Admission: unchanged. SUCCEEDED and FAILED builds don't block once
  `TERMINAL` is journaled, whatever `rootRelease` is; UNCERTAIN blocks until
  `RESOLUTION` and `ROOTS_RELEASED` (D10, D6).
- Protection: a root is released only by `Release` after `TERMINAL` of
  the right state, or after `RESOLUTION`; nothing changed.

No journal record, state or format changes: `rootRelease` is derived from
existing records, so historical journals read the same way (an old
SUCCEEDED build whose release completed reads `complete`).

### Crash boundaries and the test mechanisms

| Process stops after | Visible before restart | Startup recovery | After |
|---|---|---|---|
| `TERMINAL` (before `STATE`/intent) | SUCCEEDED, `pending` | releases the required roots (one intent, one `ROOTS_RELEASED`) | `complete` |
| `ROOTS_RELEASE_INTENT` (before any unlink, or after some) | SUCCEEDED, `pending` | completes the pending intent's own links (no second intent; an already-removed link is success) | `complete` |
| `release-incomplete` | SUCCEEDED, `incomplete` | retries the pending intent | `complete`, or `incomplete` again (kept) |
| `ROOTS_RELEASED` | `complete` | nothing | `complete` |

Mechanisms: unit tests stop the process by construction (the journal is
the only durable state, so a crash is "the last durable append was X":
the test writes the journal up to X with the real `hostroots` code or by
appending X itself, then starts a new `Manager` on the same directory and
runs `Recover`); a hook in the test executor pauses a live build between
`TERMINAL` and the release. In the VM (test build), the existing fault
points kill the controller with SIGKILL at `exec-after-terminal` and
`release-after-intent`.

### What changed

- `buildctl`: the replay derives `rootRelease` (`withheld`, `pending`,
  `incomplete`, `complete`) from the same journal snapshot as the state;
  `Summary.RootRelease`; `Summary.Settled()`, the one completion
  condition (now the `settled` field: review below). A corrupt journal is `withheld`.
- CLI: `strata host build --wait` waits for `Settled()`; `strata host
  show` prints `Root release:`; stopping the wait after the outcome says
  the release was still pending.
- Executor, journal, recovery and admission: unchanged (no record, state
  or format change).
- `nixos-eval-isolation` (test only): the probe's reader waited only
  socat's default 0.5 s after its stdin's EOF; under the load of the full
  parallel `make vm-test` the sandboxed probe unit started later than that
  and the read came back empty (an `AssertionError` with no message).
  `-t 60` (bounded by `timeout 60`). No isolation assertion changed.

### Tests

- `hostexec` `TestReleaseAfterTerminal`: the release (input roots only)
  is called after `EVIDENCE`, `TERMINAL`, `STATE`; UNCERTAIN releases
  nothing.
- `buildctl` (`release_test.go`), the test executor paused or stopped with
  `runtime.Goexit` exactly where hostexec releases:
  - A `TestReleaseStageAfterSuccess`: paused: SUCCEEDED, `pending`, not
    settled, input roots created, the same in list and status, admission
    open; then `complete`, settled, inputs released, after `TERMINAL`
    exactly `STATE`, `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`.
  - B `TestReleaseCrashAfterTerminal`: before restart `pending`; restart:
    `complete`, one intent, one `ROOTS_RELEASED`; a second restart writes
    nothing.
  - C `TestReleaseCrashDuringRelease`: intent durable, before any unlink
    and after one: restart completes the same intent (one intent), every
    link gone.
  - D `TestReleaseIncomplete`: a link no longer Strata's own (kept, never
    deleted): `incomplete` (settled, kept, admission open); a restart
    retries the same intent (still `incomplete`); once removable,
    `complete`.
  - E `TestReleaseConcurrentObservation`: 8 observers (show, list,
    `Settled`) all saw `pending` before the release was allowed; none saw
    a terminal state without `rootRelease`, settled while pending,
    `complete` then anything else, or settled with created input roots.
  - F `TestReleaseNoopAndResolution`: no-op `complete` with its output
    root kept; UNCERTAIN `withheld` (also after `RESOLVE_INTERRUPTED`),
    `pending` after `RESOLUTION` (D10 `resolution-release-pending`),
    `complete` after recovery; `RESOLUTION` without its `ROOTS_RELEASED`
    and no live root: `pending`, never `complete`.
- `hostcli`: `--wait` polls through `pending` to `complete`; `incomplete`
  printed with exit 0; stopped while pending says so.
- Mutations (applied, run, restored): `Settled` ignoring the release,
  SUCCEEDED always `complete`, the CLI waiting for the state only,
  `incomplete` not reported, a resolution without its `ROOTS_RELEASED`
  read as complete: all killed (the last after adding its case; the
  pending-intent check was removed as redundant: a link in a pending
  intent is always still live).
- VM `nixos-host-build` and `-prod` full build: after `--wait`,
  `rootRelease: complete`, every input link gone, `TERMINAL` <
  `ROOTS_RELEASE_INTENT` < `ROOTS_RELEASED`, `Root release: complete`
  shown; no-op `complete`. `nixos-host-build` (test build): the controller
  killed at `exec-after-terminal`: after the restart SUCCEEDED `complete`;
  after `TERMINAL` no `STATE` (the live executor never got there) and
  exactly one intent and one `ROOTS_RELEASED` (startup recovery's), inputs
  gone, the build root kept, admission open. The intent-durable crash is
  covered by unit C and the existing `nixos-host-roots`
  (`release-after-intent`); that fault point isn't used in
  `nixos-host-build` because every release (also retention at startup)
  hits it.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed: 66 package runs, none cached; lint 0 issues |
| focused `-race` lifecycle tests; mutation runs | 0; killed | executed |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed; its check phase ran the new tests (A–F, `TestReleaseAfterTerminal`, `TestBuildCommands`) after `git add -N` of the two new test files |
| `make nix-check-novm` | 0 | executed |
| `make vm-test` (1st) | **2** | executed: `nixos-eval-isolation` failed (the probe read, above); Nix stopped the other tests |
| `make vm-test` (2nd, final code) | 0 | executed: 16 VM tests (host-build 15 subtests, host-build-prod 10, host-exec 10, eval-isolation 3, gitops 22, host-roots 30, and the rest); `nixos-agent` (7 subtests, passed in the 1st run on these sources) and `nixos-installer` (no driver) from the store |
| documentation checks, `git diff --check` | 0 | executed |

Only this section of the notes changed after the VM runs.

### Status

The completion contract is explicit: SUCCEEDED (or FAILED, UNCERTAIN) is
the outcome; `rootRelease` is the release after it; the operation is
settled when terminal and not `pending`; `--wait` returns only then.
Crash and failure paths stay fail-closed (a pending or incomplete release
keeps roots; recovery is idempotent). 5b-8 is **not** complete: 5b-8b and
5b-8c remain; RS3 beyond unit level and physical power loss pending.
ADR-0028 stays Proposed. Residuals: a release that can never remove a
foreign link stays `incomplete` until an operator removes the link;
`rootRelease` and `rootReports` are read from two snapshots (monotonic:
`rootReports` can only be later, never contradict `complete`); build
creation's registration with shutdown is not linearised (Increment 18).

### Review: snapshot consistency, completion semantics, merge readiness

**Snapshot consistency (corrected).** A record was assembled from up to
three snapshots of the journal's records: the replay for state, outcome
and `rootRelease`; `hostroots.Status` (another `Records()` call) for the
root reports and the `roots` string; and `Show`'s `journalHead`. All are
journal-only (no filesystem read: a link removed between reads changes
nothing until `ROOTS_RELEASED`). Records only grow, so no false `complete`
was possible, but a record could mix states (`rootRelease: pending` next
to roots already `released`, a head newer than the derivation), and
`rootRelease` and the root reports were two derivations. Now:

- One snapshot: `recordOf(j, recs)` derives state, outcome, the root
  reports (`hostroots.StatusOf(j, recs)`), `rootRelease`, `settled` and
  (`Show`) `journalHead` from one `Records()` copy.
- One derivation: `rootRelease` is computed from that snapshot's own root
  reports (a required kind `created` ⇒ not `complete`), so `complete` and
  a created required root can't coexist by construction.
- `settled` is a summary field (it replaces the `Settled()` method),
  computed once (`settled(state, rootRelease)`); `--wait` reads it.
- Fail closed: a root status error now fails the record (it used to give
  empty root reports); an unreadable record is never settled (`List`
  shows it `UNCERTAIN unreadable`, unsettled); a corrupt journal is
  `withheld`; an unknown terminal state is `pending`, never `complete` or
  settled.

Guarantee: every record or summary equals the derivation of one journal
prefix (the snapshot it read), so any interleaving of readers with
appends (the outcome, an intent, an unlink, `ROOTS_RELEASED`, recovery,
resolution) is observed as some prefix. Tests: `TestRecordPrefixes`
derives the record from every prefix of real journals (built; killed
after the outcome and recovered; incomplete then completed; FAILED by
refusal; UNCERTAIN, `RESOLVE_INTERRUPTED`, `RESOLUTION`, release) and
checks: terminal ⇔ `rootRelease` set; `settled` = the derivation; never
settled while pending; only allowed transitions; `complete` never with a
required root created nor without `ROOTS_RELEASED` in the snapshot.
`TestShowIsOneSnapshot`: during a concurrent release every `Show` equals
the derivation of exactly the prefix its own head names.
`TestRecordUnknownTerminalState`. Mutations: `rootRelease` ignoring the
root reports, `settled` ignoring `pending`: killed deterministically; the
head from a later snapshot: killed in 26 of 30 runs (only an append
between the two reads exposes it; the single read is the guarantee).

**Completion semantics.** Outcome: `state`/`outcome` (final once
journaled). Release: `rootRelease`. Finished: `settled`. Exit codes of
`strata host build --wait`, unchanged: 0 SUCCEEDED, 1 FAILED (or a
refusal), 3 UNCERTAIN, 2 stopped waiting; **0 means the outcome
SUCCEEDED, not that the release is complete**. The text output ends with
`Result: …` stating both (`Result: SUCCEEDED; root release complete.`,
`Result: SUCCEEDED, but its root release is INCOMPLETE: …`, `Result:
UNCERTAIN; every root is withheld until the build is resolved …`);
stopped while pending: `… is SUCCEEDED, its root release was still
pending`. With `--json` stdout is only the record (`state`, `outcome`,
`rootRelease`, `settled`, `rootReports`); the administration guide has a
`jq` example. Additive JSON fields only (`rootRelease`, `settled`; also in
the 202 create reply, `settled: false`). The CLI and the controller ship
in one package: a CLI talking to an older controller (no `settled`)
waits until interrupted (deferred, below).

**Combined 5b-8a, D6 and Increment 19 diff review.**

| # | Finding | Class |
|---|---|---|
| 1 | Records mixed journal snapshots (above) | Important: corrected |
| 2 | Docs said `--wait` exit 0 "means SUCCEEDED and nothing else" without saying it isn't the release; no settlement field | Important: corrected (docs, `settled`, `Result:` line) |
| 3 | Authorization: unchanged middleware (root or `strata-operators`) on every route; host-build routes only with the configuration and a completed recovery; fail-closed caller UID | no finding |
| 4 | Evaluator: `InaccessiblePaths=/run/strata`, `PrivatePIDs=true`, `User=strata-controller` kept (module test, VM `nixos-eval-isolation`) | no finding |
| 5 | Audit: uid, method, path, status, code, build ID; no bodies, no Nix output; the resolve acceptance log has build and uid only | no finding |
| 6 | Journal: one new type (`RESOLVE_INTERRUPTED`); `RESOLUTION` gains `n`; resolve records' `attempt`; no format change; old binaries read a new journal as corrupt (fail closed) | no finding |
| 7 | Fault injection compiled only with the `faultinject` tag; production package reports and ignores it (VM) | no finding |
| 8 | Every new test file is tracked or intent-to-add (the package's source includes it; its check phase ran them) | no finding |
| 9 | `--wait` waits as long as the release is `pending`: if the live release can't journal (an append error), it stays pending until the controller restarts (startup recovery completes it); the state is truthful, the wait ends only by interruption | Deferred: a bound or a live retry is a behaviour change |
| 10 | CLI against an older controller (no `settled`): `--wait` never settles | Deferred: one package; documented |
| 11 | Build creation's registration with shutdown isn't linearised (Increment 18) | Deferred |
| 12 | A dedicated evaluator identity (R2 recommendation) | Deferred |
| 13 | Tagged lint: `faultpoint_inject.go` package comment (Increment 16) | Deferred (pre-existing) |

Verification of the review (final sources):

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed: 66 package runs, none cached; lint 0 issues (a first run found one lint issue in a new test; fixed by parsing the whole `--json` output) |
| focused `-race` record, release and CLI tests; mutations | 0; killed | executed |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed; its check phase ran every new test (`TestRecordPrefixes`, `TestShowIsOneSnapshot`, `TestRecordUnknownTerminalState`, the release, resolve and CLI tests): 29 package runs, no failure |
| `make nix-check-novm` | 0 | executed |
| `make vm-test` (the full suite, one run) | 0 | executed: all 17 VM test drivers (host-build 15 subtests, host-build-prod 10, host-exec 10, eval-isolation 3, gitops 22, host-roots 30, host-plan 11, nix-attest 12, lock-observation 17, agent 7, host 8, incus 15, networks 9, nic-names 6, storage 8, vms 19, install-ext4 4); `nixos-installer` has no driver (built by `nix-check-novm`) |

Only this table changed after the runs.

No blocker. Merge readiness of the implementation stage only: the merge
gates (5b-8b VM merge tests, §18 reconciliation; 5b-8c P1, P5 on hv-02)
are not met, so the branch is not merge-ready and ADR-0028 stays
Proposed.

## Increment 20: CLI compatibility and root-release failure observability (5b-8a final hardening)

### Findings (current code)

- **Compatibility.** The controller's API has no version endpoint (the
  version is a free-form `git describe` string, not comparable). A CLI's
  `--wait` decoded the record into Go types: a record without `settled`
  (an older controller) decoded as `settled: false`, so `--wait` polled
  forever. A connection or server error stopped waiting (exit 2) without
  saying why.
- **Release failures (traced).** `hostroots.Release`: (1) the intent
  append fails → nothing removed, error returned; (2) an unlink fails →
  the link kept, `RECOVERY release-incomplete` (durable: `incomplete`);
  (3) the `ROOTS_RELEASED` append fails after unlinks → links gone, intent
  durable, error returned; (4) a torn append → at the next start the tail
  is quarantined (the journal is otherwise as before it). Live, the error
  ends the build's workflow (logged "host build refused or failed"); the
  release is retried only by startup recovery (idempotent: the pending
  intent's own links, an absent link counts as removed); the record stays
  `pending`, unsettled; `--wait` waited until interrupted. Startup
  recovery that can't release fails host-build recovery: the controller
  then serves no host-build route (fail closed), and the CLI said only
  that host builds weren't enabled. Durable evidence distinguishes "intent
  journaled" from "not"; a failed write itself can't be recorded.

### Design

- **Compatibility boundary: strict response validation**, no version
  protocol. `--wait` requires `settled` present and a JSON boolean; absent
  → a compatibility error, non-boolean → a malformed-reply error; either
  stops at once (exit 2), never a guess, never a state-only fallback,
  nothing changed. Other commands decode as before (an older controller's
  `show` and `history` work).
- **Diagnostics in memory, beside the journal.** Per build, the
  controller run keeps whether its workflow or resolution is running
  (begun before the build is visible, ended when it returns) and the last
  release error of this run (recorded when the outcome is journaled but
  the remaining records or the release fail). `Show` and `List` derive
  `rootReleaseDiagnostic` while `rootRelease` is `pending` or
  `incomplete`: `running`, `failed`, `uncertain`, `awaiting-recovery`,
  `incomplete`, with guidance. To never report a just-finished operation
  as stuck, the live state is read before and after the journal snapshot;
  if an operation ran at either read or started or ended in between (a
  generation counter), the condition is `running`. Not in `record.json`
  (which must equal the journal's replay); not durable (lost at a
  restart, when startup recovery has run anyway). It changes no record,
  `rootRelease`, `settled`, admission or root. No force-release.
- **`--wait` stops** (exit 2, the build continues) on a condition other
  than `running` or `incomplete` (the release can't progress in this run),
  printing the record and its guidance; on a connection or server error,
  saying why; and on `--timeout D` (new, optional, default none: the
  previous behaviour), "timed out after D: not a build result". Exit 1 stays
  only `FAILED` or a refusal.
- The not-enabled message also names a failed startup recovery of host
  builds (the controller's log says why).
- Found while testing (a `-race` run): the build's "ended" mark first ran
  after the wait group's `Done` (deferred calls unwind inner first), so
  `Wait` could return while the build still counted as running and a
  `show` said `running`. It now runs inside `run`, before `Done`
  (20 repeated `-race` runs of the release tests pass).

### Tests

- `buildctl` (`diag_test.go`; journal writes fail deterministically: a
  torn record makes the file larger than the journal expects, so the next
  append is refused, and the tail is quarantined at the next start):
  A `TestReleaseIntentWriteFails` (SUCCEEDED, `pending`, unsettled,
  `failed` with the error, no intent, every input link still present,
  admission open, the list says the same, `record.json` without the
  diagnostic; restart: `complete`, one intent, one `ROOTS_RELEASED`); B
  `TestReleaseCompletionWriteFails` (intent durable, links removed,
  `ROOTS_RELEASED` refused: `uncertain`, never complete; restart: the same
  intent completed once); `TestReleaseDiagnosticConditions` (`running`
  while paused, gone after; `awaiting-recovery` and `uncertain` after a
  stop); `TestResolutionReleaseWriteFails` (D6: `RESOLUTION` durable, its
  release refused: `failed`, admission blocked
  `resolution-release-pending`; restart: complete, open);
  `TestDiagnoseReads` (the before/after reads, deterministic).
- `hostcli` `TestWaitContract`: an older controller's record (no
  `settled`): exit 2 after one request, "predates the settlement
  contract", no result printed; `show` of it works; `"settled": "yes"`:
  exit 2 after one request; `settled` false then true: waits, exit 0; a
  500 while polling: exit 2 with the error; `--timeout 300ms` on a running
  build: exit 2 "timed out after 300ms: not a build result", no `FAILED`,
  and `show` still answers; `--timeout` without `--wait`: usage; release
  `failed`, `uncertain`, `awaiting-recovery`: exit 2 after one request with
  the condition, the error and the guidance; `running`: keeps waiting to
  `complete`. The not-enabled message test names the recovery case.
- Mutations (applied, run, restored): a missing `settled` read as false;
  `--wait` ignoring the diagnostic; the release error not noted; the
  generation ignored: all killed (the last after adding
  `TestDiagnoseReads`).
- VM: not extended (a journal-write failure needs a failing disk at an
  exact point; the unit tests reach the same code with the real journal
  and roots). The production VM test checks the new not-enabled message.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed: 66 package runs, none cached; lint 0 issues. Earlier runs: one lint finding (a doc comment) and the ordering defect above, both fixed |
| focused `-race` tests (`-count=20` for the release tests); mutations | 0; killed | executed |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed; its check phase ran every new test (`TestReleaseIntentWriteFails`, `TestReleaseCompletionWriteFails`, `TestReleaseDiagnosticConditions`, `TestResolutionReleaseWriteFails`, `TestDiagnoseReads`, `TestWaitContract`, and the earlier ones): 29 package runs, no failure; `diag.go` and `diag_test.go` intent-to-add |
| `make nix-check-novm` | 0 | executed |
| `make vm-test` (the full suite, one run) | 0 | executed: all 17 VM test drivers, 206 subtests (host-build 15, host-build-prod 10, host-exec 10, eval-isolation 3, gitops 22, host-roots 30, and the rest); `nixos-installer` has no driver |

Only this table changed after the runs.

### Review (combined 5b-8a, D6, Increments 19 and 20)

| # | Finding | Class |
|---|---|---|
| 1 | `--wait` against an older controller waited forever | Important: corrected (strict validation) |
| 2 | A release that couldn't journal left `--wait` waiting until interrupted, with no diagnosis | Important: corrected (diagnostic, guidance, `--wait` stops; `--timeout`) |
| 3 | A failed startup recovery of host builds read as "not enabled" in the CLI | Important: corrected (message) |
| 4 | Diagnostics are process-local and not durable (the journal may be what failed); after a restart only the journal's evidence remains (startup recovery has run by then) | Deferred: by design, documented |
| 5 | No controller health field says why host-build recovery failed (only its log) | Deferred: a status field is new API |
| 6 | Build creation's registration with shutdown isn't linearised (Increment 18) | Deferred |
| 7 | A dedicated evaluator identity (R2 recommendation) | Deferred |
| 8 | Tagged lint finding in `faultpoint_inject.go` (Increment 16) | Deferred (pre-existing) |
| 9 | Authorization, route enablement, evaluator sandbox, audit content, journal format, fault-injection boundary: unchanged by this increment | no finding |

No blocker. RS3 stays unit-level; physical power loss unvalidated; the
merge gates (5b-8b, 5b-8c) are not met; ADR-0028 stays Proposed.

## Increment 21: pre-commit corrections (exit-code documentation, evaluator credential isolation)

Two Important findings of the final combined review, corrected before the
5b-8a commit. No behaviour, API, journal or sandbox setting changed.

### Exit codes (documentation)

`docs/administration/host-deployment.md` said "Exit 1 is only ever the
outcome `FAILED` or a refusal". The CLI (`hostcli.runBuild`'s `fail`,
`cli.ExitError`) also exits 1 when the request itself fails before a
build exists: host builds not enabled (404), the controller unreachable,
or another error reply (400, 5xx, 503 during a shutdown); and invalid
options exit 2 (`cli.ExitUsage`), the same code as a stopped `--wait`.
Corrected: an exit-code table per command in the administration guide
(`#exit-codes`), the addendum's §13.3 `build` row, and the CLI's usage
text. Exit codes are unchanged.

### Evaluator credential isolation (runtime evidence)

The controller's Git credentials come through systemd `LoadCredential`
(`gitops-ssh-key` for `ssh://`, `gitops-token` for `https://`), read from
`--credentials %d`; the token is passed to `git` in its environment
(`GIT_CONFIG_VALUE_0`), never written to a file. `nixos-eval-isolation`
now has a synthetic random token (created at boot, root 0600, outside the
store, never printed) and a probe inside the actual evaluator unit:

| Path or method | Evaluator (actual unit) | Same user, no sandbox | Namespaced, no `PrivatePIDs` |
|---|---|---|---|
| `/run/credentials` | root-only directory (denied) | lists every unit's directory | denied |
| `/run/credentials/strata-controller.service[/gitops-token]` | absent | readable (ACL `user:strata-controller:r-x`) | absent |
| `/etc/strata/gitops-token` (source, root 0600) | denied | denied | denied |
| `/proc/<pid>/root/run/credentials/…` of every visible process | absent (only its own processes are visible) | — | **readable** (the controller's) |
| environment of every visible process | no secret | — | — |
| every readable regular file < 1 MiB outside `/proc`, `/sys`, `/dev`, the store | no secret (token or git's header form) | the credential found | — |
| `/var/lib/strata-controller` | readable (22 files), not writable | — | — |

The controller reads its own copy (its mount namespace and user; hash
compared). A positive control (a copy in the state directory) is found by
the evaluator's search, so the search can detect it. Conclusion: the
credential is **not readable by the evaluator**; that rests on its own
mount namespace and `PrivatePIDs` (each negative control reads it without
one of them), not on file permissions. No sandbox change was needed; the
test fails if either is removed (the `READABLE` assertions) and the module
comment now says so.

**Residual risk (shared user, Important for merge, not closed):** the
evaluator reads the controller's state directory (build journals,
records, repository mirror; no credential found there), and would read
any file the shared user may read in the future; a process of that user
outside the sandbox reads the credential. A dedicated evaluator user
would remove this; it needs the controller to hand the repository to a
second identity (read access to the mirror, the cache directory, the
nix-daemon socket), and stays recommended.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `git diff --check` | 0 | executed |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed (after the usage-text change; no Go source changed since): 66 package runs, none cached; lint 0 issues |
| `nix build .#checks.x86_64-linux.nixos-eval-isolation` (development runs) | 1, then 0 | executed: the first runs exposed probe defects (`sed` missing from the probe's `PATH`, a directory read with `cat`, `find -size -1M` matching only empty files, a FIFO blocking `grep -r`, the probe's own environment counted as a leak), each corrected; the positive control guards against a silent probe |
| `make nix-check-novm` | 0 | executed; it rebuilt the production package (`strata-0.1.0-dev`, its check phase running the Go tests) |
| `make vm-test` (first run) | 2 | executed: `nixos-eval-isolation` failed closed (the search, then bounded by 90 s, didn't complete under the whole suite's load: "the search didn't complete"; no leak); the bound raised to 240 s and the search time reported |
| `make vm-test` (second run, the full suite) | 0 | executed: 12 drivers rebuilt and passed (eval-isolation, gitops, host-build, host-build-prod, host-exec, host-plan, host-roots, lock-observation, networks, nix-attest, storage, vms); the other 5 from the store (identical derivations, passed in the first run); the credential search took 83 s under load |

`nixos-gitops` passing shows the controller's Git fetch over ssh and its
signature verification, and offline evaluation, unchanged. Only this table
changed after the runs.

## Increment 22: build-creation shutdown linearisation

Baseline: `3aceb7d` (the 5b-8a commit), clean tree. 5b-8b and 5b-8c not
started.

### The race (current code)

`Manager.Create` decides D10 under `m.mu`, creates the journal
(registration, `ADMITTED`), publishes it, and only then registers the
workflow with `m.running.Add(1)` and starts it in the controller's
context. `Shutdown` (D6) sets `closing` under `acceptMu`, then waits for
`resolves` and `running`. Nothing orders a build's creation against that
transition, so:

1. A request arriving after the shutdown began still creates a durable
   build (`ADMITTED`), which then starts in a cancelled context.
2. Its `running.Add(1)` may happen after `Shutdown`'s `running.Wait()`
   returned, or concurrently with it while the counter is zero (outside the
   `sync.WaitGroup` contract): the workflow escapes shutdown tracking and
   the process may exit while it runs.
3. A client disconnect is not distinguished before and after the build
   exists.

Durably this was already fail closed: a build without `TERMINAL` blocks
admission (D10, in progress) until startup recovery ends it `FAILED
interrupted-before-build` (no `GATE`) or leaves it to classification
(`GATE`); no root is released before `TERMINAL`. The defect is in-process:
an accepted operation could be untracked, and a refused one (after the
shutdown) could leave state.

### Design

**Linearisation point.** The same as a resolve's (D6): `accept`, under
`acceptMu`, generalised to register in a given wait group (`resolves` for
a resolve, `running` for a build). `Create` calls it while holding `m.mu`,
immediately after the second D10 decision and before anything durable is
written. Under `acceptMu` either:

- **shutdown won** (`closing` set, or the controller's context ended): the
  request is refused `unavailable` (503); nothing is registered or written,
  no journal directory exists, no Nix command ran for it after the target
  check; or
- **creation won**: `running.Add(1)` happens before `acceptMu` is released.
  `Shutdown` sets `closing` under `acceptMu` and only then waits, so its
  `running.Wait()` counts this build; no `Add` can follow its transition.

A request whose own context had already ended (client gone) is refused
`not-accepted` (503) at the same point, with nothing written.

Lock order: `m.mu` → `acceptMu` (`Create`); `Shutdown` takes `acceptMu`
alone and never `m.mu`; a resolve's `accept` holds no other lock. No
cycle. `acceptMu` is held only for the checks and the registration, never
during I/O or Nix.

**After acceptance.** The registration is undone (`running.Done`) only if
creating the journal or `ADMITTED` fails, before the build exists (the
request gets the error; nothing runs). Otherwise the build is created and
its workflow started in the controller's context, never the request's: a
client disconnect after acceptance changes nothing (the 202 reply may be
lost; `strata host history` shows the build). An accepted request always
returns the PENDING summary, even if its client left.

**What shutdown waits for.** Every registered workflow until its `run`
returns. A workflow observes the cancelled controller context at every
stage boundary (explicit checks, below), so it stops before its next
stage, writing nothing more (N55's rule, now checked explicitly instead of
relying on a Nix command failing on a cancelled context):

| Shutdown during | Live | After restart (startup recovery) |
|---|---|---|
| between acceptance and the journal | the journal and `ADMITTED` are still written (accepted), then the workflow stops at once | `FAILED interrupted-before-build`; admission reopens |
| `PENDING`, validating, planning, dry-run, final check | stops at the next boundary; a Nix command in progress (plan, dry-run, root registration) fails on the cancelled context | as above; an unresolved input-root intent is settled by root recovery first; input roots released only after `TERMINAL` |
| protected-input registration | the registration's own intent rules (unchanged) | root recovery settles the intent (RS1–RS4); RS5 unchanged for build-root intents |
| after `FINAL_CHECK`, before the start gate | stops before realization: no build root intent, no `GATE`, no Nix build | `FAILED interrupted-before-build` (no `GATE`) |
| a committed no-op (`NOOP`) | unchanged (the no-op completes or recovery completes it) | unchanged |
| after the start gate (`GATE`) | unchanged: hostexec kills the client (`shutdown`), then T1–T5 classify (SUCCEEDED, FAILED or UNCERTAIN) | unchanged (classification; `GATE` without `CLIENT_EXIT` stays for Path B) |
| `TERMINAL` and root release | not interrupted by the context (journal writes, `Release`); a crash there: startup recovery (Increment 19) | unchanged |

Shutdown therefore returns only when every accepted build is at one of
these documented boundaries. Admission stays blocked (in progress) for a
build stopped before `TERMINAL` until startup recovery settles it; neither
shutdown nor recovery reopens it earlier. No terminal state is added.

**Hard kill.** Unchanged: whatever is journaled is recovered as above. A
kill after acceptance and before the journal directory exists leaves
nothing (no reply was sent: the reply follows `ADMITTED`). A kill after the
directory and registration are written but before `ADMITTED` leaves a
registration-only journal: it keeps admission busy until startup
recovery, which ends it `FAILED interrupted-before-build`
(`TestCreateKilledBeforeAdmitted`).

**Target checks.** Unchanged and outside the boundary: `current` (the
target, its evaluation by the verified client, `expect`) is decided before
acceptance; the identity (epoch, generation, commit, drvPath) is bound in
the registration; `VALIDATING` (`fresh`) and the final check re-verify it.
A stale `expect` is refused before acceptance (nothing registered).

**Not covered.** `recover-root` remains a synchronous operation in the
request's context (its own intent and recovery rules, §11.6); it isn't
tracked by `Shutdown`. Unchanged by this increment.

### What changed

- `buildctl.accept(base, req, wg)`: the D6 linearisation point now takes
  the wait group to register in (`resolves` for a resolve, `running` for a
  build). One mechanism, the same rules.
- `Manager.Create`: calls `accept` under `m.mu` after the second D10
  decision and before the journal; the registration is undone if the
  build can't be created; `running.Add` no longer happens at the end.
  `afterAccept` (test hook) now also runs for a creation.
- `Manager.workflow`: `stage(ctx)` checks before VALIDATING, PLANNING, each
  protect round, the dry-run, the final check, and after it (before the
  no-op commit or the start gate). `run` has the test point `run-start`.
- `controller.buildError`: comments only (503 `unavailable` and
  `not-accepted` already covered creation's refusals).
- No API field, journal record, state, refusal code or exit code is new;
  `POST builds` can now return `503 unavailable`/`not-accepted` (a
  shutdown in progress), documented in §13.2 and the administration guide.
  The CLI exits 1 for them (a failed request; nothing created).

### Tests

`internal/buildctl/create_shutdown_test.go` (forced orders, no sleeps;
every test checks the journal and side effects, not only the error):

| Test | Proves |
|---|---|
| `TestCreateShutdownWins` (3 cases: transition only; context ended and transition; context ended first) | refused `unavailable`; no registration (`inAccept` not run), no build directory, no journal, no root registration, dry-run or realization; `Shutdown` returns at once; admission open |
| `TestCreateAcceptanceWins` | registered, then the transition (forced inside `afterAccept`): the build is still created; `Shutdown` is still waiting while its workflow is held at `run-start` (it would return early if untracked); the journal at shutdown is exactly `[ADMITTED]`; no Nix work; admission busy until recovery; after restart `FAILED interrupted-before-build`, settled, admission open |
| `TestCreateShutdownAtStages` (7 cases: validating, planning, protected-input registration, dry-run, final check, after the final check, a no-op after the final check) | stops at the next boundary: no `TERMINAL`, `NOOP`, `GATE` or release live; no realization; admission busy; after restart `FAILED interrupted-before-build`, releases only after `TERMINAL`, no `GATE`, settled, admission open |
| `TestCreateShutdownAfterGate` (2 cases) | classified UNCERTAIN after the gate: one `TERMINAL` (realization's), no release, `withheld`, admission blocked, also after restart; killed before classification: buildctl writes nothing, `GATE_RELEASED` is the last record, admission busy; recovery infers nothing from the absent process |
| `TestCreateClientDisconnect` (2 cases) | before acceptance: `not-accepted`, no side effect; after acceptance (the request cancelled inside `afterAccept`): `PENDING` returned, the build runs to SUCCEEDED, settled |
| `TestCreateStaleBeforeAcceptance` | a stale `expect` is refused before the boundary: nothing registered or written (moving targets after acceptance: `TestTargetChanges`, unchanged, at every point) |
| `TestCreateFailsAfterAcceptance` | the build directory can't be created after acceptance: the error is returned, the registration undone (`Shutdown` returns), nothing runs |
| `TestCreateKilledBeforeAdmitted` | a registration-only journal (a kill before `ADMITTED`) is settled at restart: `FAILED interrupted-before-build`, admission open |
| `TestCreateAcceptanceShutdownRace` (50 rounds × 3 creations, `-race`) | each creation is refused (`unavailable`, or `busy` by D10) with no directory, or accepted with its workflow ended when `Shutdown` returns; directories = accepted builds; after restart every one settled, admission open. Half the rounds start the shutdown at the first registration, so both orders occur (one run: 63 unavailable, 58 busy, 29 accepted); the test fails if either order never happened |
| `controller.TestBuildErrorShutdown` | 503 `unavailable`, `interrupted`, `not-accepted` (also wrapped), `detached`; 409 `busy`; 400; 500 |

Mutations (each applied alone, then the file restored and compared):

| Mutant | Killed by |
|---|---|
| M1: `running.Add` without `accept` (no boundary) | `TestCreateShutdownWins`, `TestCreateClientDisconnect`, `TestCreateAcceptanceShutdownRace` |
| M2: `accept` ignores `closing` and the controller's context | `TestCreateShutdownWins`, `TestCreateAcceptanceShutdownRace` |
| M3: `stage` never stops | `TestCreateAcceptanceWins`, `TestCreateShutdownAtStages` |
| M4: `Shutdown` doesn't wait for builds | `TestCreateAcceptanceWins`, `TestCreateShutdownAfterGate`, `TestCreateAcceptanceShutdownRace` |
| M5: the last boundary (before the gate) removed | `TestCreateShutdownAtStages` |
| M6: the registration not undone when creation fails | `TestCreateFailsAfterAcceptance` |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| focused: `go test -race -run TestCreate ./internal/buildctl/`; the six mutants | 0; all killed | executed |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed against the final sources: 66 package runs, none cached; lint 0 issues. (The first run failed lint: staticcheck QF1002 in the new test, a tagged switch; corrected, and every check below rerun) |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed: its check phase ran every new test (29 package runs, no failure; the stress test: 72 unavailable, 52 busy, 26 accepted) |
| `make nix-check-novm` | 0 | executed |
| `make vm-test` (the full suite) | 0 | executed: all 17 drivers rebuilt and passed (the package changed), including `nixos-host-build` and `nixos-host-build-prod` (creation, workflow, crashes and recovery with the real controller) and `nixos-eval-isolation` (its search took 110 s under the suite's load) |

No VM test forces the create-versus-shutdown order: a real controller
can't be held between acceptance and its journal from outside; the unit
tests force both orders against the real `buildctl` with fakes for Nix and
the controller. Only this table changed after the runs.

## Increment 23: recover-root lifecycle and retention safety

Baseline: `c9ca94a` (Increment 22), clean tree. Found in the 5b-8b
preflight, which stopped the campaign; 5b-8b resumes after this
increment's review.

### The defect (reproduced)

`recover-root` checks eligibility (SUCCEEDED, within retention, build root
created and not released), journals `RECOVERY {decision: recover-root}`,
re-registers the link through Nix, verifies it and journals
`ROOT_RECOVERED`, holding `opMu`. Retention releases the build and output
roots of SUCCEEDED builds beyond the 3 most recent; it runs in a build's
workflow after its SUCCEEDED outcome (also on the no-op path) and at the
end of startup recovery, **without `opMu`**. The eligibility check and the
registration are therefore a check-then-act that retention can interleave.

Deterministic reproduction (real `buildctl` and `hostroots`, Nix faked,
the order forced by a hook): three no-op builds SUCCEEDED; the oldest, X,
loses its build-root link; `recover-root(X)` is held inside the link's
registration, after `RECOVERY`; a fourth build SUCCEEDED and retention
released X (`ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`); `recover-root`
resumed, recreated the link and reported success. X's journal ended

    … RECOVERY  ROOTS_RELEASE_INTENT  ROOTS_RELEASED  ROOT_RECOVERED

with a live GC root (link and automatic entry) that the journal reports
released: replay keeps a released link released (`ROOT_RECOVERED` only
settles the recovery intent), startup recovery checks only created,
unreleased links (step 5) and removes only temporary links (step 6), so
nothing would ever release it, also after a restart. Root protection
wasn't weakened (an extra root protects more), but root accounting was:
**every root Strata creates must be journaled created and unreleased, and
have an eventual release.**

Also, `recover-root` ran in the request's context and wasn't tracked by
`Shutdown`; only the HTTP server's 10 s drain bounded it before exit.

### Design

**1. Retention under `opMu`.** `retention` takes `opMu` (blocking
`Lock`) for its whole pass: choosing the builds beyond retention, their
root status, and each `Release`. `recover-root` already holds `opMu` for
its whole sequence (eligibility, `RECOVERY`, registration, verification,
`ROOT_RECOVERED` or `ROOT_RECOVERY_REFUSED`). So the two are mutually
exclusive:

- *recovery first*: retention waits; the recovered root is then released
  by retention normally (`ROOT_RECOVERED` before `ROOTS_RELEASE_INTENT`),
  if the build is by then beyond retention;
- *retention first*: a recovery attempted meanwhile gets `busy` (409,
  `opMu` is taken with `TryLock`), nothing written; after it, the build is
  beyond retention or its root released, and eligibility refuses it
  (`ROOT_RECOVERY_REFUSED`, conditions 6 or 7) without creating a link.

A SUCCEEDED outcome journaled between recovery's eligibility check and
its registration (no lock orders build completion) can move the build out
of retention; the recovery then completes and the waiting retention
releases the recovered root, journaled: accounted, with its release.

**2. `recover-root` tracked by shutdown.** It registers at the shared
acceptance point (`accept`, the D6 and Increment 22 point) in the wait
group of `opMu` operations (renamed `ops`, formerly `resolves`), after
`opMu` and before its eligibility check (which may journal a refusal):
shutdown first → `503 unavailable`, nothing journaled, no Nix command;
accepted → `Shutdown` waits for it. It keeps running in the request's
context (unchanged, §11.6: a short synchronous operation): a client
disconnect or the controller's shutdown (which ends the request's
context too) makes its Nix command fail, and it ends refused
(`ROOT_RECOVERY_REFUSED`) or, past registration, is settled by startup
recovery; either way `Shutdown` returns only after it has returned.

### Lock order

The controller's host-build locks, outermost first:

| Order | Lock | Held by | Held across I/O or Nix |
|---|---|---|---|
| 1 | `opMu` | a resolve (its goroutine, until its outcome is journaled), `recover-root` (its whole sequence), `retention` (its pass; new) | yes (journal, Nix, unlinks): it is the operation lock |
| 2 | `nixGate` (RW; `BuildClient` slot separate) | each Nix command (shared), the resolve window (exclusive) | Nix only |
| 3 | `m.mu` | journal map, D10 decisions, `Create`'s acceptance and journal creation | `Create`: journal creation (existing) |
| 4 | `acceptMu` | `accept`, `Shutdown`'s transition | never |
| 5 | per-journal `mu`, `diagMu` | one append, one read; diagnostics | one write (leaves) |

`hostroots` has no lock. Every acquisition follows this order: a resolve
and `recover-root` take `opMu` (`TryLock`), then `acceptMu` (`accept`),
then journal leaves; Nix commands take `nixGate` inside them. `Create`
takes `m.mu` then `acceptMu` and never `opMu`. `retention` takes `opMu`
first, then `m.mu` (journal lookups) and journal leaves; it is called
holding no lock (the workflow after its outcome, the no-op path after its
commit, `Recover` before the API is served), so no goroutine waits for
`opMu` while holding another host-build lock. `Shutdown` holds `acceptMu`
only for its transition, then waits on the wait groups holding nothing.
`sync.Mutex` isn't re-entrant: no `opMu` holder calls `retention` (a
resolve releases through `Release`, `recover-root` registers; neither
reaches `retention`).

Deadlock cases checked: (a) a build's run blocked in retention on `opMu`
while a resolve holds it, and the controller shuts down: the resolve is
interrupted by the cancelled context, journals, releases `opMu`;
retention completes; the run ends; `Shutdown` returns (tested). This
combination can't arise from the API (a resolve exists only for an
UNCERTAIN build, which blocks every new build, D10), but is safe. (b)
`recover-root` holding `opMu` while a build completes: the build's run
waits in retention for the recovery (seconds), then releases; `Shutdown`
waits for both (tested). (c) `Create` during a recovery: `m.mu` and
`acceptMu` only; no wait on `opMu` (tested by building during a held
recovery).

Cost: retention waits at most for one recovery or, never in practice,
one resolve; no other build waits (one build at a time; admission and
creation don't take `opMu`).

### Failure boundaries

| Boundary | Durable intent | Link | Retry | Startup recovery | Retention | Admission |
|---|---|---|---|---|---|---|
| refused before acceptance (shutdown, client gone) or `busy` | none | unchanged | yes | nothing | unaffected | unaffected |
| eligibility refused | `ROOT_RECOVERY_REFUSED` | unchanged (none made) | yes, if eligible later | nothing | proceeds after | unaffected |
| `RECOVERY` append fails | none | none made | yes | nothing | proceeds after | unaffected |
| Nix registration fails or is cancelled | `RECOVERY`, then `ROOT_RECOVERY_REFUSED` | none made, or the journal's own created build root | yes | nothing | proceeds after | unaffected |
| killed after `RECOVERY` | `RECOVERY` unsettled | maybe | after restart | step 4b: verifies → `ROOT_RECOVERED`; else `ROOT_RECOVERY_REFUSED` | at the end of recovery, under `opMu` | unaffected |
| `ROOT_RECOVERED` append fails | `RECOVERY` unsettled | made (the journal's created build root) | after restart | step 4b: `ROOT_RECOVERED` (`settledAtStartup`) | as above | unaffected |

In every row the only link that can exist is the build's own build root,
which the journal records created and unreleased: accounted, released
later by retention (or kept while retained). Recovery never reports
success unless `ROOT_RECOVERED` was journaled after the link verified.
Admission isn't affected: recover-root applies only to SUCCEEDED builds.

### What changed

- `buildctl.retention`: takes `opMu` (blocking) for its pass; test points
  `retention-wait` (before the lock) and `retention-locked`.
- `buildctl.RecoverRoot`: `accept` after `opMu`, before eligibility; the
  registration's `Done` deferred; `afterAccept` test hook. Its `busy`
  message names retention.
- `Manager.resolves` renamed `ops` (resolve and recover-root);
  `controllerCtx` shared by `Resolve` and `RecoverRoot`; `Shutdown` waits
  for `ops` and `running` (unchanged order).
- No journal record, state, field or code is new; `recover-root` can now
  return `503 unavailable`/`not-accepted` (documented, §13.2) and `busy`
  while retention runs.
- Test support: the fake Nix client can fail on a cancelled context, as
  the real one does (`ctxAware`).

### Tests

`internal/buildctl/recoverroot_test.go` (forced orders with hooks and
channels; every test checks the journal's records, the link on disk and
`accounted`, which fails if any link under the controller's GC-root
directory, or any live automatic GC-root entry, is not a root its
journal records created and unreleased):

| Test | Proves |
|---|---|
| `TestRecoverRootRecoveryWinsRetentionWaits` | the reproduced sequence: retention waits (`retention-wait` reached, x's journal still `[RECOVERY]`); then exactly `RECOVERY, ROOT_RECOVERED, ROOTS_RELEASE_INTENT, ROOTS_RELEASED`; the link gone and journaled released; accounted, also after a restart |
| `TestRecoverRootRetentionWins` | while retention holds `opMu`: `busy`, no record, no Nix registration; after it: refused `not-eligible`, `ROOT_RECOVERY_REFUSED` only, no link |
| `TestRecoverRootShutdownWins` (2 cases) | `unavailable`; no record, no registration, no link; lock free; `Shutdown` returns |
| `TestRecoverRootAcceptedShutdownWaits` | accepted, then the shutdown's transition: `Shutdown` is still waiting while the recovery is held in its registration; when it returns, x's journal ends `RECOVERY, ROOT_RECOVERED`; the root created, accounted |
| `TestRecoverRootCancelled` (3 cases) | client gone before acceptance: `not-accepted`, nothing; after acceptance: `RECOVERY, ROOT_RECOVERY_REFUSED`, no link; controller shutdown during the registration (request context derived from the controller's): `Shutdown` returns with `RECOVERY, ROOT_RECOVERY_REFUSED` journaled, no link, accounted (also after a restart) |
| `TestRecoverRootNixFailure` | refused and journaled, no link; a retry succeeds |
| `TestRecoverRootJournalFailure` (2 cases) | the journal fails before `RECOVERY`: an error, no registration, no link, no recover-root intent after a restart; after the registration: an error, `[RECOVERY]` and the link (the build's own created root, accounted); a restart settles it `ROOT_RECOVERED` |
| `TestRecoverRootKilledAfterIntent` | the operation ends after `RECOVERY` (as a kill, `runtime.Goexit`): lock and wait group released; a restart settles it `ROOT_RECOVERY_REFUSED` (4b), no link, accounted |
| `TestRetentionResolveShutdownNoDeadlock` | lock order, case (a): retention waiting for `opMu` held by a resolve; the shutdown interrupts the resolve, retention completes, `Shutdown` returns |

Existing `TestRecoverRootManager` (eligibility conditions, retention
refusal), the D6 and Increment 22 tests pass unchanged.

Mutations (each alone; `ops.go` restored and compared after each):

| Mutant | Killed by |
|---|---|
| M1: retention without `opMu` | `TestRecoverRootRecoveryWinsRetentionWaits`, `TestRecoverRootRetentionWins` |
| M2: recover-root without `opMu` | `TestRecoverRootRecoveryWinsRetentionWaits`, `TestRecoverRootRetentionWins`, `TestResolveClientDisconnect` |
| M3: recover-root without the shutdown registration | `TestRecoverRootShutdownWins`, `TestRecoverRootAcceptedShutdownWaits`, `TestRecoverRootCancelled` |
| M4: `Shutdown` doesn't wait for `ops` | `TestRecoverRootAcceptedShutdownWaits`, `TestResolveAcceptanceWinsShutdown` |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| focused: `go test -race -run 'TestRecoverRoot|TestRetention'`; the four mutants | 0; all killed | executed |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed against the final sources: 66 package runs, none cached; lint 0 issues. (The first run failed lint: a misspelling in a test comment and two `//nolint:contextcheck` directives made unnecessary by `controllerCtx`; corrected, and every check below rerun) |
| `nix build .#packages.x86_64-linux.strata` | 0 | executed: 29 package runs, no failure; its check phase ran the 10 new tests |
| `make nix-check-novm` | 0 | executed |
| `make vm-test` (the full suite) | 0 | executed: all 17 drivers rebuilt (the package changed) and passed, including `nixos-host-build` (retention and `recover-root` with the real controller) and `nixos-host-build-prod` |

Only this table changed after the runs.

### Remaining

- No VM test forces recover-root against retention or shutdown (a real
  controller can't be held inside a registration from outside); unit
  level, against the real `buildctl` and `hostroots`.
- `recover-root` still ends (refused) when its client leaves, unlike a
  resolve: unchanged by design (short, request-scoped; §11.6).

## Status (all increments)

**Completed (evidence above):**

- 5b-1 (pure classifier, evidence schema, D10 decision, unit level).
- 5b-2 (monitor and dry-run parsers, strict derivation decoder, unit level).
- 5b-5 producer, reader and module, at unit, module-evaluation and VM level, with the N19 contract under the real controller sandbox.
- 5b-3 lock observation at unit (fixture) and developer-kernel level (Increment 5), awaiting review.

**Pending:**

| Item | What is missing | Blocks |
|---|---|---|
| K5 | **Accepted 2026-11-29** (spike PASS, VM; verification document §17). Contract in addendum §5.3 guard 3; implemented in `hostroots` (Increment 8), and the registration policy is explicit in `nixexec` (Increment 11); refusals tested in `TestRegistrationK5Contract` | — |
| K6 | Design accepted. **Implementation partially verified** (Increments 8–10): RC1–RC8 PASS (unit + VM, RC2/RC3 also in-unit); RS1, RS2, RS5 PASS (unit + VM), RS3 unit only, **RS4 PASS** (unit + VM, Increment 15); TL1–TL6 PASS (unit + VM); N39, N44 regressions PASS; **N45 implemented and verified (unit + VM hard stop)**; physical power loss PENDING | hardware (power loss); RS3 VM |
| K7 | **Accepted 2026-11-29** (spike PASS, VM; §17). Fixture tests in 5b-3; P1 outstanding | — (5b-3 prerequisite met) |
| N47 | Bounded-output defect (Increment 11): fixed, regression tests | — |
| N24 | Done (Increment 8): `nix store info` through `nixexec` (guard 6, fixed environment, shared gate); the nix-attest VM test covers it | — |
| S5 (matrix) | implementation-level coverage: a daemon restart during a controller read; a daemon restart mid-build (5b-6/5b-7); precedence cases (a user file overriding `nix.conf`, `extra-` appending) | merge |
| P5 | hv-02's nix-daemon environment (physical); the allowlist is evidenced only for the VM | merge-time check |
| C, AD, S6 | the live, recovery and VM parts (E1–E7, AD VM, S6 VM) | merge |
| S1–S4, S7, S8, P1, P2 | build-path, root, lock, termination, restart and physical evidence | merge |
| 5b-3 | unit level **accepted**; controller-sandbox `statx` and L1–L4 VM PASS; N34 accepted; N35 accepted (6.18.64 x86_64 only); N36 accepted at its demonstrated level (Increment 7); N37 deferred; L5 and ambiguous `mountinfo` fixture-only (VM PENDING); arm64 runtime PENDING; P1 PENDING; not integrated into build execution | — |
| 5b-4 | **Implemented** (Increments 8–12): `nixexec` rows 1–8 with explicit operation policies, `BuildClient` mode (row 9 not offered), evaluation migrated with provenance (N48), source test G; journal; root lifecycle and recovery; planner, closure metadata and dry-run, N46 refusals (unit + VM, `nixos-host-plan`). N46, N48, N49 resolved; N47 fixed. Not connected to a build workflow (5b-6/5b-7) | — |
| 5b-6 | **Implemented (Increments 13–14):** start gate, row 9 under `BuildClient`, monitor, T1 (Path A, Path B with B5), T2/T3, window, evidence commit, startup recovery (unit + VM `nixos-host-exec`). Decided in Increment 14: RS5 kept (build-root intents without `ROOT_CREATED` stay unresolved), empty build sets refused before the gate (N51, T4 unchanged), N50 verified and hardened | 5b-7 (no-op path, RS4, resolution); hardware (power loss) |
| 5b-7 | **Implemented (Increment 15):** target epoch and generation, the §5.4 workflow with N53, the no-op path (output root, `NOOP`), resolution, recover-root (RS4 PASS), retention, `record.json`, startup recovery, API handlers and CLI (routes only in test builds), unit + VM `nixos-host-build`. **Reviewed (Increment 16):** the intermittent `nixos-host-exec` result explained (test-only fault-injection race, corrected); three review corrections; N53–N60 reviewed; N60 decided (kept; documentation only) | 5b-8 (API enablement, S1–S8, P1, P5); hardware (power loss) |
| 5b-8a | **Implemented (Increment 17):** runtime opt-in `strata.gitops.hostBuild.enable`, evaluator isolation (R2), production-package VM test, fault-injection capability report, fail-closed caller UID, audit fields, `expect.drvPath`; D6 designed | — |
| 5b-8a hardening | **Implemented (Increment 20):** `--wait` requires the settlement contract (an older controller: a compatibility error), `--timeout`; root-release failure diagnostics and guidance; unit (mutation-checked) | merge (5b-8b, 5b-8c) |
| recover-root lifecycle | **Implemented (Increment 23):** retention serialised with recover-root (`opMu`), recover-root tracked by shutdown; the reproduced root-accounting defect fixed; unit (mutation-checked, `-race`) | merge (5b-8b, 5b-8c) |
| 5b-8a creation/shutdown | **Implemented (Increment 22):** build creation linearised with the controller's shutdown (the D6 point), stage-boundary stops before the start gate; unit (mutation-checked, `-race`) | merge (5b-8b, 5b-8c) |
| 5b-8a pre-commit | **Done (Increment 21):** exit-code documentation corrected; evaluator credential isolation verified at runtime (VM, synthetic token, positive and negative controls); no sandbox change | merge (5b-8b, 5b-8c); dedicated evaluator user recommended |
| 5b-8a follow-up | **Implemented (Increment 19):** completion contract: SUCCEEDED is the outcome, `rootRelease` the release after it, `--wait` until settled; unit (mutation-checked) + VM (full suite) | merge (5b-8b, 5b-8c) |
| 5b-8a-D6 | **Implemented (Increment 18):** controller-owned resolve (client disconnect doesn't cancel it), `RESOLVE_INTERRUPTED` on shutdown, fresh-attempt retry with attempt numbers and numbered evidence files (fixes a pre-existing retry liveness defect); unit (mutation-checked) + VM | merge (5b-8b, 5b-8c) |
| 5b-8b, 5b-8c | not started: VM merge tests (S1–S8, T-FOD-present, B5, J, K-derived); P1, P5 on hv-02 | merge |
