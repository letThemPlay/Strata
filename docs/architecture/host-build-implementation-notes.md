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

## 5b-8b campaign (part 1): reconciliation, defined gates, S8/C proposal

Baseline: `3dd0279` (Increment 23), clean tree. 5b-8c not started.

### Specification findings

- **S8** cites "R1–R12, M1–M13 and G1–G3 as specified in revision 9";
  **C** cites "E1–E8 (revision 9)". Revision 9 was never committed: no
  revision of the addendum (from `bdf9373`), no other document and no
  record on the development machine defines them (36 IDs). Replacement
  criteria are drafted in the
  [S8/C proposal](host-build-s8-c-proposal.md), **PROPOSED, awaiting the
  owner's approval**; neither S8 nor C is executed as a gate here.
- **S5**'s "13-case matrix" isn't uniquely defined (VR §6's 13 result rows
  don't match its "case 5, 7, 10, 13" references): evidence mapped, PASS
  withheld, decision requested. *[Subsequently (2026-12-23): decided by
  the owner (Q3): the revision 9 list is superseded by a 28-row matrix,
  26 mandatory and 2 supporting; S5 stays withheld until its mandatory
  evidence exists — "S8 Q3 decision: S5 matrix".]*
- **J1–J12**: §12.5 gives ten test descriptions without numbers: mapped
  by content.
- Stale §18 rows corrected where the requirement was unambiguous and
  evidence exists (S2, S3, S6, K5–K7): previously "PENDING" although
  implemented and tested since 5b-4 to 5b-7.

### Owner review 1 of the S8/C proposal (decisions recorded)

- S8-R1–R12: accepted with amendments (R1 outcome vs root release; R2's
  exact pre-`GATE` boundary and Nix-non-execution evidence; R9 per
  identity observation after a reboot; R10 graceful vs hard kill; R12 "no
  unaccounted-for link", not "no link").
- S8-M1–M12: accepted in principle (evidence levels and observable
  outcomes corrected; M3, M9, M12 name their missing VM tests). S8-M13
  excluded: no objective design requirement supports it.
- S8-G1–G3: accepted.
- C-E1–C-E8: **not approved**. Revised from source inspection: `Classify`
  has three production call sites (`hostexec.terminal`, the record view,
  recover-root eligibility) reached by six paths (live, shutdown — the
  same code with `monitor.status = interrupted` —, recovery of committed
  evidence, recovery by Path B, the record view, recover-root). No seventh
  path exists: C-E7 is left unassigned and put to the owner. Path B's
  UNCERTAIN result is shown by source (recovery's evidence always sets
  `ControllerRestartedBeforeEvidenceComplete`, which row 2 classifies
  before every other row) and is to be tested as that rule over all Path B
  inputs.
- C1–C15 unchanged. S5 withheld: the numbered 13-case list is needed.
  *[Superseded 2026-12-23: the list is unrecoverable and no longer needed (Q3 decided; "S8 Q3 decision: S5 matrix").]*
- New repository evidence about the old IDs, recorded in the proposal: VR
  §11 calls M10–M13 "S8 reboot cases" (so the new S8-M is a different
  specification; reboot coverage is a question, Q3 — *that question's
  number in this revision; reboot coverage was settled by the S8-BOOT rows,
  and the proposal's current Q3 is S5's matrix, decided 2026-12-23: "S8 Q3 decision: S5 matrix"*); VR's coverage table
  ties E1–E8 to "Restart recovery (Path B), classifier".
- Merge-required new tests and unit-acceptable properties are listed in
  the proposal §3. Physical power-loss durability stays outstanding.
- The revised proposal stays **PROPOSED — awaiting owner approval**. No
  test was run and no implementation changed for this revision.

### Owner review 2 (decisions recorded; criteria revision 3)

- **Approved** (as new criteria derived from the current design and
  source, not a reconstruction of revision 9): S8-R1–R12 with revision
  2's amendments; S8-G1–G3; C-E1–C-E6 (path equivalence over the six
  production paths into `Classify`); C-E8 (encode/decode equivalence).
- **C-E7 intentionally unassigned:** source inspection found no seventh
  production call site; none is invented. The historical E1–E8 mapping is
  unrecoverable.
- **Excluded:** S8-M13.
- **Held:** the monitor group, renamed S8-MON1–MON12 (it doesn't replace
  the historical M1–M13, whose M10–M13 were reboot cases, VR §11), until
  a separate reboot matrix is reconciled.
- **New, proposed:** S8-BOOT1–BOOT4 (durable `GATE` without evidence; a
  pending root release; an interrupted resolve; an interrupted
  recover-root), each with its durable state before the boot, expected
  recovery, classification, root protection, admission, journal evidence,
  existing evidence and missing VM test; three unresolved items (the
  graceful-reboot expectation, the scope beyond four states, and whether
  `host-roots`' component-level hard-stop-and-boot evidence suffices for
  BOOT2).
- **S5 withheld**, both candidate matrices documented. *[Later: Q3 decided, 28-row matrix; "S8 Q3 decision: S5 matrix".]*
- S8 is **not complete**; C is **not passed** (approved criteria without
  executed merge evidence). Documentation only: no test run, no
  implementation change.

### Owner review 3 (decisions recorded; criteria revision 4)

- **Approved with amendments** (new criteria derived from the current
  design; not a reconstruction of revision 9 or a definition of the
  historical M10–M13): S8-BOOT1–BOOT4.
  - BOOT1 (durable `GATE`, no evidence): B5 is performed after the
    reboot; a changed boot ID never establishes B5 by itself; no
    automatic retry; incomplete evidence never SUCCEEDED; roots kept.
  - BOOT2 (pending root release): a full-controller VM test of startup
    recovery, asserting journal, roots and admission together; the
    terminal outcome and release completion stay distinct.
  - BOOT3 (interrupted resolve): both the hard-stop and the
    graceful-reboot variants; roots kept and admission blocked until
    resolution and release complete; the next attempt is distinct and
    observes its evidence afresh.
  - BOOT4 (interrupted recover-root): hard stops after the intent
    (`recover-root-after-intent`) and after link verification before
    `ROOT_RECOVERED` is durable (`recover-root-after-verify`); settled
    correctly at startup, no unaccounted-for link.
- **Resolved:** U-BOOT1 (either safe outcome of a graceful reboot during
  a build: `UNCERTAIN monitor-interrupted` evidence, or BOOT1's recovery;
  tests assert roots kept and never SUCCEEDED from incomplete evidence,
  not a timing-dependent outcome); U-BOOT2 (no further mandatory reboot
  cases: before-`GATE` and no-op by S8-R1/R2, R7; pending registration by
  the root-recovery and journal requirements); U-BOOT3 (full-controller VM
  evidence required for BOOT2; `host-roots` N45 is supporting only).
- **Unchanged:** S8-MON1–MON12 proposed, awaiting the owner's separate
  review of the full table; C-E1–C-E6 and C-E8 approved, C-E7 unassigned,
  C not passed; S5 withheld.
- No BOOT criterion is executed or passed; the four VM tests are
  merge-required (proposal §1.4 "Evidence status"). VM reboots and
  `machine.crash()` are not physical power loss (P-hardware outstanding).
  Documentation only: no test run, no implementation change.

### Owner review 4 (decisions recorded; criteria revision 5)

- **Approved:** S8-MON1–MON12, a separate monitor and realization-failure
  group (not a relabelling of the historical M1–M13, separate from
  S8-BOOT). S8-M13 stays **excluded**. The existing criteria and evidence
  mappings are kept; five clarifications are recorded in the proposal
  §1.5 ("Owner clarification" column):
  - MON1: the row 1 or row 3 outcome must be the actual classifier result
    for the committed evidence, not a free choice between them.
  - MON4: the partial `monitor.log` is never completed evidence nor
    classified on its own; recovery follows Path B.
  - MON6: distinguishable from MON4 by a kill during the T2–T4
    observation window; partial observations never establish
    termination. MON4 and MON6 may share infrastructure but keep
    distinguishable fault points and assertions.
  - MON9: the VM test shows an actual executed-set mismatch against B,
    not an injected or fabricated `missingListMatches`.
  - MON12: the VM test drives the failed T4 guard through the real build
    path and shows the build cannot become SUCCEEDED; the probe is
    supporting only.
- **Outstanding merge-required VM tests:** MON3 (client output exceeding
  the real monitor's bound), MON9 (real executed-set mismatch against B),
  MON12 (T4 guard failure through the real build path). MON5, MON7, MON8,
  MON10, MON11 remain unit-acceptable.
- **Finding raised for the owner (proposal Q2):** the existing `host-exec`
  kill cases cited for MON6 kill the controller during the build (MON4's
  state); no fault point lies inside the T2–T4 window
  (`exec-after-client-exit` precedes it, `exec-after-window` follows it).
  MON6's distinguishing evidence is therefore undecided; it is not added
  as a merge requirement without the owner's decision.
- No MON criterion is executed or passed. Unchanged: S8-R, S8-G, S8-BOOT,
  C-E1–C-E6, C-E8 approved; C-E7 unassigned; C not passed; S5 withheld;
  S8 not complete; physical power-loss validation outstanding.
  Documentation only: no test run, no implementation change.

### Defect found: startup recovery after a crash between an evidence file and `EVIDENCE`

The J test "evidence file without `EVIDENCE` record ignored" (the crash
between the snapshot's rename and `EVIDENCE`, fault point
`exec-after-evidence-file`) had no test. Written, it failed: startup
recovery commits Path B evidence as `evidenceN + 1` = 1, which the stray
`evidence/1.json` already occupies, and the immutable write refused it
("already exists: snapshots are immutable"). `Recover` returned the error,
so **every** controller start failed host-build recovery: host builds
stayed off (fail closed, nothing unsafe), permanently, until someone
intervened by hand. Fix (`hostexec.Recover`): the first number above any
committed one with neither a file nor a temporary file
(`freeNumberFrom`, the D6 rule for resolution files); the stray file is
kept and never read. Regression: `TestRecoverEvidenceFileWithoutRecord`
(failed before the fix, passes after) and VM `nixos-host-exec` "killed
between the evidence file and EVIDENCE" (the real controller unit killed
at the fault point; recovery classifies UNCERTAIN `controller-restart`
from Path B, commits evidence 2, leaves evidence 1 byte-identical,
admission blocked). No record, state or format changed.

### Tests added

| Test | Gate | Shows |
|---|---|---|
| VM `nixos-host-build[-prod]` "S1 merge test (§16)" | S1, T-FOD-present, S7 | every §16 item (below); a present fixed-output input not executed; build measurements |
| VM `nixos-host-build` D6 resolution subtest (measurement added) | S7 | resolve duration and window, asserted within D9 |
| VM `nixos-host-exec` "killed between the evidence file and EVIDENCE" | J | the fixed defect, at VM level |
| `hostexec.TestRecoverEvidenceFileWithoutRecord` | J | the same, unit |
| `hostexec.TestB5ReappearedRescanned` | B5 | §9.2's "reappears with the same start ticks → rescanned" (it was the one untested B5 case); mutation (treating it as confirmed gone) kills it |

S1 harness (`nix/tests/nixos/host-build.nix`): the node's only
substituter is a local canary (`hb-canary-subst`, 127.0.0.1:8081) and a
second listener (`hb-canary-net`, :8082) is what a fixed-output or an
ordinary builder would contact; both log requests. Every earlier subtest
passes with the substituter configured (Strata passes `substitute
false`). The S1 flake adds a fixed-output input (pre-placed with
`nix-store --add-fixed`: only an input, as §16 item 3 allows) whose
builder would request the canary, and an ordinary builder that tries to.
Positive controls: a substitution query by the daemon and a fixed-output
build by root reach the canaries. Limits: the VM has no `/boot` (compared
as absent); the network evidence is loopback listeners in a VM with a
default route (recorded), not physical disconnection.

### Gate results (part 1)

| Gate | Result | Evidence |
|---|---|---|
| S1 | **PASS** (VM, both packages) | above; RESULT lines: B = executed = {top, dep}, dry-run = B, read-log 13/67 bytes, row 5, canaries 0/0, controls 2/1 |
| S2 | PASS for the defined states; **gap**: concurrent GC at the sync points (spike only) | §18 |
| S3 | VM L1–L4 etc. PASS; **gaps**: L5 VM, P1 (5b-8c) | §18 |
| S4 | PASS (unchanged) | §18 |
| S5 | evidence mapped; **PASS withheld** (matrix ambiguous) *(later: matrix decided by Q3, 2026-12-23; still withheld, "S8 Q3 decision: S5 matrix")* | §18 |
| S6 | PASS | §18 |
| S7 | VM recorded and within D9; hv-02 (P3) pending | §18 |
| S8 | **Open:** S8-R1–R12, S8-G1–G3, S8-BOOT1–BOOT4, S8-MON1–MON12 APPROVED; **S8-R1 PASSED** (pre-GATE increment); **S8-R3, S8-R4 PASSED** (R3/R4 increment); **S8-R5 PASSED** (R5 increment); **S8-R6 PASSED** (R6 increment); **S8-R7 PASSED** (R7 increment); **S8-R8 PASSED** (R8 increment); **S8-R9 PASSED** (R9 increment, U + VM); **S8-R10-a, S8-R10-b PASSED** (R10 increment, U + VM); **S8-R11 PASSED** (R11 increment, U + VM); **S8-R12 PASSED** (R12 increment, U + VM); **S8-R2, S8-G1 PASSED** (Q5 increment: Q5 resolved); **S8-BOOT1–BOOT4 PASSED** (BOOT increment), **S8-MON12 PASSED** (MON12 increment), **S8-MON9 PASSED** (MON9 increment), **S8-MON3 PASSED** (MON3 increment), **S8-MON4 PASSED** (MON4 increment), **S8-MON6 PASSED** (MON6 increment), no other S8 criterion passed as a gate (per-criterion inventory: S8/C criteria §6; BOOT2's `RECOVERY` payload asserted in the BOOT2 evidence closure); S8-M13 EXCLUDED; merge-required VM tests listed; defined components in their rows | criteria rev. 5 |
| T-FOD-present | PASS (VM) | S1 |
| B5 | PASS (unit, all ten; VM clean path) | §18 |
| J | PASS (ten descriptions; one defect found and fixed) | §18 |
| K5, K6, K7 (K-derived) | K5 PASS; K6 PASS except the concurrent-GC gap; K7 VM PASS, P1 pending | §18 |
| C | C1–C15 PASS; C-E1–C-E6, C-E8 APPROVED (new path-equivalence criteria), C-E7 unassigned; **not passed**: merge evidence for C-E1, C-E2, C-E3, C-E5 outstanding | criteria rev. 3 |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| focused: `nix build .#checks.x86_64-linux.nixos-host-build-prod` (S1, S7), `.#checks.x86_64-linux.nixos-host-exec` (J); B5/J unit tests and the B5 mutant | 0; mutant killed | executed during the work (the S1 harness needed four corrections, below) |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race && statix check . && deadnix --fail .'` | 0 | executed against the final sources: 66 package runs, none cached; lint 0 issues |
| `nix build .#packages.x86_64-linux.strata` | 0 | **from the store**: built from the same sources during the focused VM runs; its stored log shows the check phase ran 29 packages, including `TestRecoverEvidenceFileWithoutRecord` and `TestB5ReappearedRescanned` |
| `make nix-check-novm` | 0 | executed |
| `make vm-test` (first run) | 2 | executed: `nixos-host` "KVM is available when the CPU exposes virtualization" failed (Incus reported only the `lxc` driver: its QEMU probe under the suite's nested-virtualization load); `nix build` stopped other drivers. Log kept |
| `nix build .#checks.x86_64-linux.nixos-host` (isolated rerun, unchanged) | 0 | executed: the same derivation passed: environmental, unrelated to host builds (not changed by this campaign; rebuilt only because the flake source changed); no timeout changed |
| `make vm-test` (second run) | 0 | executed: 15 drivers rebuilt and passed; `nixos-host` from the isolated rerun and `nixos-agent` from the first run (identical derivations): all 17 drivers passed against the final sources |

S1 harness corrections during the work (none weakens an assertion): the
driver's global `log` name shadowed by a variable; `/boot` absent in the
test VM (compared as absent); format-4 `derivation show` omits a
fixed-output path (outputs read with `--query --outputs`); a helper named
`ts` shadowed by earlier subtests' variables (renamed `go_time`). Only
this table and the S7 figures changed after the runs.

## MON6 increment (2026-12-06): controller killed inside the T2–T4 window

The owner's MON6 clarification needs a kill inside the realization's
T2–T4 observation window, distinguishable from MON4 (a kill during the
build). No fault point lay inside the window (`exec-after-client-exit`
precedes it, `exec-after-window` follows it), so the existing `host-exec`
kill cases could not supply it.

### Fault point

`exec-window-after-observation` (`hostexec.FaultWindowObservation`), the
`faultpoint` package's existing mechanism (no new one). `windowInput`
gained a `Fault` field; `observeWindow` calls `faultpoint.Hit(in.Fault)`
when it is set, after each observation is taken and appended and before
the completion check, the bound check and the next interval. `Realize`
sets it; the resolve window doesn't. At that point `nixGate` is held
exclusively, the client's `CLIENT_EXIT` and the monitor's final
`MONITOR` records are durable, and nothing of the window is: observations
and termination reach evidence only through the commit after
`exec-after-window` and `exec-after-build-root`. Without the `faultinject`
tag `Hit` is a no-op (inlined away: the production `strata-controller`
binary has no `faultpoint` symbol); the window's timing and results are
unchanged. No classifier, recovery, evidence or production observation
semantics changed.

### Tests

- **U** `TestWindowFaultPoint` (`//go:build faultinject`; a child
  process, like `TestPauseIsExact`): first observation partial (T4 not
  established); killed after it, before a second observation or the
  window's return; durable records end `CLIENT_EXIT MONITOR`, no
  evidence directory; `exec-after-client-exit` kills before any
  observation, `exec-after-window` after the complete second one; a
  window without the fault point (the resolve configuration) is not
  killed by it; startup recovery: Path B, UNCERTAIN `controller-restart`,
  evidence without observations or termination, `TERMINAL` =
  `Classify(evidence)`, no root release, idempotent, one `GATE`.
  Mutation-checked: the point moved before T4, and the point not set by
  `Realize`, each make it fail.
- **U** `TestWindowFaultPointInert` (`//go:build !faultinject`):
  `STRATA_FAULTPOINT` naming the point (no action, `pause`, `stop`)
  changes neither the window's observations nor a realization's result.
- `make test` and `make test-race` now include `./internal/hostexec/` in
  their `faultinject` runs.
- **V** `nixos-host-exec` "MON6: controller killed inside the T2–T4
  window → Path B; the window's observations establish nothing": a real
  build with the point and the `pause` action; the stopped process is
  `execprobe` with the point configured; records inside the window
  `… FINAL_CHECK ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR`
  (final `complete`), no evidence, the client gone; SIGKILL (unit
  `Result=signal`); nothing written after it; recovery
  `uncertain-controller-restart`, `PATH_B EVIDENCE TERMINAL STATE`, Path B
  evidence (restart flag, T1 path B, no observations, no termination),
  `TERMINAL` matches the classification and evidence number, PATH_B's
  recorded invocation ≠ the recovering one, one `GATE`, no
  `ROOTS_RELEASE_INTENT`, input and build outputs valid and not deletable,
  admission blocked, a second recovery `terminal-unchanged`. The MON4
  subtest is kept separate and now also asserts that its kill precedes
  `CLIENT_EXIT`. The VM cannot show the content of the in-memory
  observation at the kill (never durable); the partial case is unit-level.

S8-MON6 is **passed** (VM + unit). MON3, MON9 and MON12 remain
merge-required and not executed; MON4 has not been checked against its
approved clarification (not passed). VM evidence only: not physical power
loss.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'` (incl. statix, deadnix, actionlint) | 0 | executed, uncached; lint 0 issues |
| mutation checks of `TestWindowFaultPoint` (two mutants) | test failed for each; sources restored | executed |
| `nix build .#checks.x86_64-linux.nixos-host-exec` (first run) | 1 | executed: the MON6 subtest waited for `ActiveState=inactive` after the kill; a oneshot unit killed by a signal ends `failed`. Harness error, fixed by waiting for not-active and asserting `Result=signal` (the MON4 subtest's form); no timeout changed |
| `nix build .#checks.x86_64-linux.nixos-host-exec` (second run) | 0 | executed: all 12 subtests passed, MON6 included |
| `make nix-check-novm` | 0 | executed (the `strata` package rebuilt; its check phase ran `hostexec`) |
| `make vm-test` | 2 | executed: `agent`, `host`, `host-build-prod`, `host-plan`, `incus`, `nic-names`, `nix-attest` passed; `nixos-gitops` failed ("approving a plan creates the VMs": `history[0]` was a CANCELLED plan record created by the test's `config sync` while a 13 s evaluation of the same commit was in flight; the deployment itself succeeded); `nix build` then stopped the rest. Workload GitOps path, not touched by this increment; rebuilt only because the package changed |
| `nix build --keep-going` of all 18 `nixos-*` checks | 0 | executed: `eval-isolation`, `gitops` (passed), `host-build`, `host-roots`, `lock-observation`, `networks`, `storage`, `vms`; from the store: the 7 that passed in `make vm-test`, `host-exec` (second run), and `install-ext4`, `installer` (not rebuilt by this change) |

The `nixos-gitops` failure is recorded as intermittent (it passed on the
unchanged rerun); it is not investigated further here.

## MON4 increment (2026-12-06): controller killed while the monitor runs

### Review of the existing subtest (before the change)

`host-exec` "controller killed mid-build" killed the controller unit after
`GATE_RELEASED` once the daemon had logged the client's connection, then
asserted UNCERTAIN `controller-restart`, `PATH_B`, no `CLIENT_EXIT` and
blocked admission. Against S8-MON4 and its clarification it did **not**
show: that the monitor was reading the stream at the kill (it waited for
the daemon, not the monitor); that the stream was cut mid-build; that no
`MONITOR` record or evidence existed before recovery; that the Path B
evidence carries no monitor result and recovery leaves `monitor.log`
unchanged (the clarification); the root protections; one `GATE`; and an
unchanged result on a second recovery.

### Change

Test only (`nix/tests/nixos/host-exec.nix`, that subtest; renamed
"MON4: controller killed mid-build while the monitor runs …"). No product
code, fault point or MON6 change. The kill stays `systemctl kill
--signal=KILL` on the unit. A fault point was not needed: the test waits
on durable progress of the monitor itself (`monitor.log`, written by the
read loop line by line before each record is processed, holding the slow
derivation's type-105 build start), and the post-kill durable assertions
prove the boundary (a lost race fails them). Assertions added: the slow
build's start has no stop in `monitor.log`; records end
`GATE GATE_RELEASED` (no `CLIENT_EXIT`, no `MONITOR`) before and after
the kill; no evidence directory; unit `Result=signal`; recovery decision
and `PATH_B EVIDENCE TERMINAL STATE`; Path B evidence with no monitor, no
observations, no termination; `monitor.log` unchanged by recovery;
`TERMINAL` = classification and evidence number; no
`ROOTS_RELEASE_INTENT`; input output (and the build output, if valid)
protected; admission blocked; one `GATE`; a second recovery
`terminal-unchanged`, `TERMINAL` unchanged.

S8-MON4 is **passed** (VM). No unit evidence is claimed for it beyond
the existing `TestRecover` (Path B from `GATE` without evidence). VM
evidence only: not physical power loss.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c make fmt-check lint` (incl. statix, deadnix, actionlint) | 0 | executed; lint 0 issues |
| `go clean -testcache && make test test-race` | 0 | executed, uncached (no Go change in this increment) |
| `nix build .#checks.x86_64-linux.nixos-host-exec` | 0 | executed: 12 subtests passed; MON4 (records at the kill `… GATE GATE_RELEASED`; after recovery `PATH_B EVIDENCE TERMINAL STATE`) and MON6 unchanged (regression) |
| `nix build --keep-going` of all 18 `nixos-*` checks | 0 | executed: `eval-isolation`, `gitops`, `host-build`, `host-build-prod`, `host-plan`, `host-roots`, `lock-observation`, `nix-attest`, all passed; from the store: `agent`, `host`, `host-exec` (the focused run above), `incus`, `install-ext4`, `installer`, `networks`, `nic-names`, `storage`, `vms` (identical derivations, passed in earlier runs) |

### The earlier `nixos-gitops` failure (MON6 increment), investigated

It did not reproduce here (executed, passed), and a later pass doesn't
erase it. Cause, from its log and the source: a race in the workload
GitOps controller (`internal/controller`, not host builds). `Apply`
clears `c.awaiting`, sets `c.running` and starts the deploy goroutine,
which then waits for `syncMu`; when the 15 s periodic sync wins `syncMu`
first, its `propose` finds no awaiting record and records a **second
AWAITING_APPROVAL plan record for the plan being deployed**; the
deployment's closing re-sync then cancels it ("no longer applicable").
Timeline of the failing run: `POST /config/apply` 15:38:51.610, record
`20261206T153851Z-f347fa` created 15:38:51.716 (same plan
`8d797367c58450bb`), cancelled 15:38:58.677, deployment
`20261206T153849Z-e99b42` succeeded 15:38:58.691; `history[0]` was the
cancelled duplicate. The deployment itself was correct; the history
gains a spurious record. Timing-dependent (the tick must land between
`Apply` and the deploy goroutine taking `syncMu`). Pre-existing, outside
this increment; not fixed here. A candidate fix (for the owner): `propose`
should not record a new awaiting plan while a deployment of the same plan
is running.

## MON3 increment (2026-12-06): a real build's stream beyond the monitor bound

### The bound and the path (source)

`hostexec.MaxMonitorLog` = `256 << 20` bytes (256 MiB) of the build
client's raw internal-json stream (`nix-store --realise … --log-format
internal-json`, stderr). `readStream` (`internal/hostexec/window.go`)
hashes and counts every byte, writes to `monitor.log` only while the
count is within the bound, and on the first byte beyond it calls
`onFirst("monitor-overflow")` once; it keeps reading to EOF (records are
still parsed by the monitor). In `Realize` that callback kills the client
(kill reason `monitor-overflow`) and adds a `monitor-overflow` violation
entry; after `Wait`, `monitor.status` is set to `incomplete` for an
overflowed stream (also for a log write error or a read error), after
`Finish` — so an overflowed stream is never complete, whatever its end.
The journal gets `MONITOR` events `monitor-overflow`, `kill:
monitor-overflow`, `final: incomplete …`. Classifier row 3 → UNCERTAIN
`monitor-incomplete`; UNCERTAIN keeps every root and blocks admission
until a resolution. A truncated final line is `LastLineComplete: false`
(→ not complete) independently. No defect found; no limit, monitor,
classifier or recovery code changed.

### Tests

- **U** (`internal/hostexec/overflow_test.go`, new):
  `TestReadStreamBoundary` (exactly the bound: complete, logged in full;
  one byte more: overflow signaled once, log within the bound, hash of the
  whole stream) and `TestRealizeMonitorOverflow` (a stream of 64 KiB
  result records beyond `MaxMonitorLog`, otherwise valid and complete,
  client exit 0 if not killed: UNCERTAIN `monitor-incomplete` row 3,
  client killed, events and evidence as above, `monitor.log` ≤ the bound,
  no root released; about 1 s). The existing `TestReadStreamBounds` is
  kept. Mutation checks, sources restored afterwards: no overflow check →
  `TestReadStreamBounds`, `TestReadStreamBoundary`,
  `TestRealizeMonitorOverflow` fail; overflow not mapped to
  `incomplete` → `TestRealizeMonitorOverflow` fails (nothing else
  detected it); truncated last line reported complete →
  `TestRealizeClassifications` fails.
- **V** `nixos-host-exec` "MON3: a real build's client stream exceeds the
  monitor bound → killed, monitor incomplete, never SUCCEEDED": a
  test-only derivation `loud` (busybox `yes` of a 4000-byte line piped to
  `head -n 72000`: 288 MB of build log; reads `dep`, so `dep` is a rooted
  input). Nix forwards each log line as a type-101 `result` record of the
  running build activity (checked on the host first with `nix-store
  --realise --log-format internal-json`; `max-build-log-size` is 0), so
  the stream (about 293 MB) passes the real 256 MiB bound; nothing is
  written to `monitor.log` by the test. Result: see the proposal §1.5
  "S8-MON3 evidence" (records, `CLIENT_EXIT {signal: killed}`, events,
  `monitor.log` 268 435 383 bytes vs the bound 268 435 456, whole-stream
  hash ≠ log hash, UNCERTAIN `monitor-incomplete` row 3, `TERMINAL` for
  evidence 1, one `GATE`, no release, input root links and `dep`
  protected, build root `ROOT_FAILED` (no output), admission blocked,
  recovery `terminal-unchanged`, status inspection, journal and evidence
  unchanged). 14.6 s in the VM. The VM test repeats the bound as a Nix
  constant (`maxMonitorLog`); a change of `MaxMonitorLog` fails its size
  assertion rather than passing silently.

S8-MON3 is **passed** (VM + unit). MON9 and MON12 remain merge-required
and not executed. VM evidence only: not physical power loss.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| host probe: `nix-store --realise <tiny drv> --log-format internal-json --option substitute false` | 0 | executed on the development host (a throwaway derivation): builder stdout/stderr lines arrive as type-101 `result` records |
| `nix develop -c make fmt-check lint` (incl. statix, deadnix, actionlint) | 2, then 0 | executed: first run, misspell `signalled` in the new test (fixed); then 0 issues |
| `go clean -testcache && make test test-race` | 0 | executed, uncached |
| mutation checks (three mutants) | each killed; sources restored | executed |
| `nix build .#checks.x86_64-linux.nixos-host-exec` (first run) | 1 | executed: every overflow assertion held (UNCERTAIN `monitor-incomplete` row 3, `kill: monitor-overflow`, `incomplete`, log 268 434 495 bytes, client killed); failed at "input root lost": `loud` did not reference `dep`, so `dep` was not one of its rooted inputs and the deletion check deleted an unrooted path. Test error; fixed by making `loud` read `dep` and asserting the input root links exist (no assertion weakened) |
| `nix build .#checks.x86_64-linux.nixos-host-exec` (second run) | 0 | executed: 13 subtests passed, MON3, MON4 and MON6 included |
| `nix build --keep-going` of all 18 `nixos-*` checks | 0 | executed: `eval-isolation`, `gitops`, `host-build`, `host-build-prod`, `host-plan`, `host-roots`, `lock-observation`, `nix-attest`, all passed (the GitOps duplicate-plan race did not recur); from the store: `agent`, `host`, `host-exec` (the second run above), `incus`, `install-ext4`, `installer`, `networks`, `nic-names`, `storage`, `vms` |

## MON9 increment (2026-12-06): Nix's real build set differs from B

### Contract (source)

B (`BuildPlan.buildSet`, `plan.json`, covered by the plan ID) is the
planner's dry-run result, fixed before `FINAL_CHECK` and the gate. The
monitor compares the client's "will be built" list — Nix's own decision of
what to execute, printed before any build — with B exactly (`SameSet`;
extra and missing both mismatch; a malformed, duplicate, interrupted or
absent list and a build start before the list are mismatches), and
requires every type-105 build start to be a local build in B. Any
mismatch is a violation: the client is killed (`violation`) and
`missingListMatches` is false (an unapproved build start after a
matching list is a violation with the flag true). Classifier: SC7 fails,
so never row 5; row 6, 7 or 8 by the evidence (output validity,
termination). Requested-but-not-executed derivations are what the list
shows; observed starts are type-105 records; completion is not inferred
from either. No defect found; no product code changed.

### Tests

- **U** `TestMissingListMatchesFlag` (`internal/hostbuild/monitor_list_test.go`,
  new): the flag over every list-mismatch form, its independence from a
  build-start violation, the exact set, never SUCCEEDED. The existing
  `TestMonitorViolations` never checked the flag itself.
- **Mutation checks** (sources restored and confirmed unmodified against
  HEAD): no list comparison → `TestMissingListMatchesFlag`,
  `TestMonitorViolations`; unapproved start ignored →
  `TestMissingListMatchesFlag`, `TestMonitorAttribution`,
  `TestMonitorFirstViolationReported`, `TestMonitorViolations`; flag
  forced true → only `TestMissingListMatchesFlag`; flag dropped from
  `violationObserved` → `TestAlreadyPresentNeedsCompleteMonitor`,
  `TestClassifierRows`, `TestMissingVersusNegative`.
- **V** `nixos-host-exec` "MON9: Nix's real build set lacks an approved
  derivation …" (new): B = {dep, slow} from the planner; probe stopped at
  `gate-after-record` (existing fault point; premise checks: held client
  not seen by the daemon, no `GATE_RELEASED`, probe still stopped); the
  `builder` user builds `dep` through the daemon; Nix's real list
  {slow}, no build start; evidence `missingListMatches` false, violation
  naming the list, kill `violation`; FAILED `policy-violation` row 8 =
  the row the evidence requires; release after `TERMINAL`; admission
  open; one `GATE`; recovery and status unchanged. Details: the proposal
  §1.5 "S8-MON9 evidence".
- **V** the "unexpected build activity" subtest (extra direction, B =
  {top}, Nix's list {dep, top}) now also asserts `missingListMatches`
  false and the violation naming `dep`.

S8-MON9 is **passed** (VM + unit). MON12 remains merge-required and not
executed. VM evidence only: not physical power loss.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c make fmt-check lint` (incl. statix, deadnix, actionlint) | 0 | executed; 0 issues |
| `go clean -testcache && make test test-race` | 0 | executed, uncached |
| mutation checks (four mutants) | each killed; sources restored | executed |
| `nix build .#checks.x86_64-linux.nixos-host-exec` | 0 | executed (first run): 14 subtests passed, MON3, MON4, MON6 and MON9 included |
| `nix build --keep-going` of all 18 `nixos-*` checks | 0 | executed: `eval-isolation`, `gitops`, `host-build`, `host-build-prod`, `host-plan`, `host-roots`, `lock-observation`, `nix-attest`, all passed (the GitOps duplicate-plan race did not recur); from the store: `agent`, `host`, `host-exec` (the run above), `incus`, `install-ext4`, `installer`, `networks`, `nic-names`, `storage`, `vms` |

## MON12 increment (2026-12-06): the T4 guard refuses in a real build

### Contract (source)

`hostbuild.ObserveT4` checks its prerequisites before and after every
attempt — N35: uname and the kernel's GNU build-id equal the host's
root-owned store declaration (`/etc/strata/kernel-identity.json`, read by
`lockobs.ReadHostKernel` at process start; must resolve into the store,
regular, root-owned, not group/other writable, strictly decoded) and an
entry of `VerifiedKernels`; N36: initial PID namespace, consistent
procfs. A refusal returns T4 not established with a reason prefixed
"kernel support (N35): " or the N36 text, before `/proc/locks` is read.
`observeWindow` ends early only when T2, T3 and T4 are all established,
else at its bound; `Realize` copies the last observation's T4 into the
termination as is. Classifier: SC4 fails → never row 5; valid output →
row 6 UNCERTAIN `completion-not-observed` (otherwise row 7 or later by the
evidence). No defect found; no product code changed.

### Tests

- **U** `TestRealizeT4GuardRefused` (`internal/hostexec/t4guard_test.go`,
  new): every T4 observation refused with N35's text, T1–T3 established,
  output valid and rooted → row 6, reasons exactly SC4; T4 not
  established with the reason in the termination and every observation;
  T2/T3 kept; the window observes to its bound; committed evidence
  classifies the same; no root released. The existing
  `TestKernelSupportGuard` and `TestPIDNamespaceGuard` cover every N35
  and N36 refusal at the decision level; no realization test had T4 alone
  refused.
- **Mutation checks** (sources restored; `hostbuild` confirmed unmodified
  against HEAD): T4 copied as established in `Realize` →
  `TestRealizeT4GuardRefused`, `TestRealizeClassifications`; SC4 removed
  from `successConditionsNotHeld` (the SC4 line only) → nine tests
  (`TestClassifierC1toC15`, `TestRealizeT4GuardRefused`,
  `TestReleaseAfterTerminal`, `TestResolve`, `TestResolveAttempts`,
  `TestResolveCompleteBeforeShutdown`, `TestResolveInterrupted`,
  `TestResolveInterruptedNotPersisted`, `TestResolveStoppedAttemptLeftovers`);
  N35 support-list refusal turned into acceptance →
  `TestKernelSupportGuard`; the window ending without T4 →
  `TestRealizeT4GuardRefused`. A first broader SC4 mutant also disabled
  the row-7 T4 check (the pattern matched two lines); it was rerun
  narrowly (results above).
- **V** `nixos-host-exec` "MON12: the T4 kernel-support guard (N35)
  refuses every observation of a real build …" (new): a well-formed
  root-owned store declaration of the running release and machine with an
  unverified package replaces the module's for one realization (symlink
  swap, restored and checked); 80 observations refused by N35's
  support-list check; UNCERTAIN `completion-not-observed`, row 6, reasons
  SC4 only; roots kept, admission blocked, one `GATE`, recovery (with the
  genuine declaration) and status unchanged. Details: the proposal §1.5
  "S8-MON12 evidence". N36 is not exercised in a build (it would also
  fail T2 and Path B checks); unit and probe level only.

S8-MON12 is **passed** (VM + unit). With it, no S8-MON criterion has an
outstanding VM test; the unit-acceptable S8-MON criteria are not yet
recorded as passed. VM evidence only: not physical power loss.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c make fmt-check lint` (incl. statix, deadnix, actionlint) | 2, then 0 | executed: first, `gofumpt` wanted to reformat a composite literal in the new test; then 0 issues |
| `go clean -testcache && make test test-race` | 0 | executed, uncached |
| T4 unit tests (`TestRealizeT4GuardRefused`, `TestKernelSupportGuard`, `TestPIDNamespaceGuard`, `TestObserveT4*`) | 0 | executed (the new test first failed on an exact observation count; the fake clock advances per call, so the test now asserts observing to the bound) |
| mutation checks (four mutants, SC4 rerun narrowly) | each killed; sources restored | executed |
| `nix build .#checks.x86_64-linux.nixos-host-exec` (first run) | 1 | executed: every guard and classification assertion held (80 refused observations, row 6, SC4 only); failed on the expected refusal string, which lacked the guard's "kernel support (N35): " prefix. Test error; fixed to the exact text (also in the unit fixture) |
| `nix build .#checks.x86_64-linux.nixos-host-exec` (second run) | 0 | executed: 15 subtests passed, MON3, MON4, MON6, MON9 and MON12 included |
| `make nix-check-novm` | 0 | executed (changed derivations: Nix format and lint checks, the installer system); the `strata` package for these sources from the store, its stored check-phase log showing `hostbuild`, `hostbuild/lockobs`, `hostexec` ok |
| `nix build --keep-going` of all 18 `nixos-*` checks | 0 | executed: `eval-isolation`, `gitops`, `host-build`, `host-build-prod`, `host-plan`, `host-roots`, `lock-observation`, `nix-attest`, all passed (the GitOps duplicate-plan race did not recur); from the store: `agent`, `host`, `host-exec` (the second run above), `incus`, `install-ext4`, `installer`, `networks`, `nic-names`, `storage`, `vms` |

## BOOT increment (2026-12-07): S8-BOOT1–BOOT4 in a full-controller VM

### Test

`nixos-host-boot` (new check): `nix/tests/nixos/host-build.nix` with
`boot = true` — the full controller (test package, `faultinject`), the
store's writable layer on the VM disk, the common subtests, then only the
S8-BOOT subtests (the test-variant and trailing sections are skipped; the
resolve helpers moved unchanged to the common part; `busy_start` gained an
optional systemd-run property argument). Hard stops: SIGSTOP at an
existing fault point (`release-after-intent`, `gate-after-record`,
`recover-root-after-intent`, `recover-root-after-verify`) or, for the
resolve window, a busy daemon build keeping the window open, the boundary
checked, then `hv.crash()` and a boot; graceful reboot: `hv.shutdown()`,
then a boot. Startup recovery is the controller's own, at boot. Results
per criterion: the proposal §1.4 "S8-BOOT evidence". No product code or
fault point changed.

### Unit and mutation

- `TestRecoverCompletesPendingBuildRootRelease`
  (`internal/hostroots/boot_release_test.go`, new): closes a gap the
  mutation check found — no test failed when startup recovery's step 2
  (complete an interrupted release) was removed, because step 4 also
  completes a pending release when input roots remain unreleased; a
  SUCCEEDED build's build-root release (retention) has none.
- Mutants (sources restored; `internal/hostexec/pathb.go` and
  `internal/hostroots` confirmed unmodified against HEAD): MB1 reboot in
  place of a clean B5 → `TestEvaluatePathB`, `TestResolve`; MB2 intent
  treated as completed → `TestN44ResolutionReleaseRegression`,
  `TestN45ReleaseSyncs`, `TestRecordPrefixes`,
  `TestReleaseCompletionWriteFails`, `TestReleaseCrashDuringRelease`,
  `TestReleaseDiagnosticConditions`, `TestReleaseIncomplete`; MB2b step 2
  removed → survived, then only the new test; MB3 interrupted resolve
  window used as evidence → `TestResolveInterrupted`; MB4 settlement
  without verification → first applied to two lines (also the live
  path; `TestRecoverRoot`, `TestRecoverRootRecoveryWinsRetentionWaits`,
  `buildctl` timing out), then to the startup-settlement line only →
  `TestRecoverRoot`, `TestRecoverRootKilledAfterIntent`; MB5 settled
  recover-root replayed as unsettled → `TestRecoverRoot`.

### Findings outside host builds (reported, not fixed)

Each made the VM test fail after a hard stop; each is worked around in
the test only, and needs the owner's decision on a separate fix:

1. **Controller GitOps mirror not crash-safe.** `repo.git` is written by
   git without fsync; after a hard stop a fetched loose object was empty
   and every later `config sync` failed ("object file … is empty",
   "loose object … is corrupt") — no further fetch until the mirror is
   repaired by hand. Candidate fix: git's `core.fsync` (objects and
   references) for the mirror, and/or a startup integrity check that
   re-clones a damaged mirror.
2. **Evaluation service cache not crash-safe.** After the mirror was
   made durable, the evaluator's Nix git cache
   (`/var/cache/strata-controller-eval`, libgit2) held a corrupt loose
   object ("failed to parse loose object: invalid header"), failing
   evaluations. Candidate fix: treat the cache as disposable — clear it
   when an evaluation reports cache corruption — or keep it on tmpfs.
3. **Nix store paths not fsynced (Nix default).** With the store's
   writable layer on disk, a path added just before a hard stop was
   later registered valid with different contents ("NAR hash mismatch in
   input path:…"). Fixed in the test VM by Nix's `fsync-store-paths =
   true`. For hosts: whether Strata's NixOS module should set it is an
   owner decision (relevant to the outstanding physical power-loss item;
   it also concerns build outputs protected by build roots).
4. **Incus loses its TLS certificate after a hard stop** ("failed to find
   any PEM data in certificate input"), and its start-post then holds
   `multi-user.target` for 600 s. Unrelated to host builds; the test
   waits for the units it needs instead.

Test measures: the git fixture repositories, the controller's mirror and
the evaluation cache are fsynced by the test after each commit or sync,
before the scenario's boundary writes. On ext4 such an fsync can commit
other pending writes too; BOOT tests recovery from the durable state at
each boundary, while the durability of Strata's own writes is N45/J
(`host-roots`, unit). Controlled VM stops are not physical power loss.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c make fmt-check lint` (incl. statix, deadnix, actionlint) | 0 | executed |
| `go clean -testcache && make test test-race` | 0 | executed, uncached |
| mutation checks (MB1–MB5, MB2b, MB4 narrow) | as above | executed; one run exceeded the tool's 600 s limit and finished in the background |
| `nix build .#checks.x86_64-linux.nixos-host-boot`, run 1 | 1 | executed: the driver's type check failed (a helper named `booted` shadowed the `booted` system path); renamed |
| run 2 | 1 | executed: BOOT2's boundary reached; the wait for `multi-user.target` after the hard stop timed out (finding 4); now waits for the units needed |
| run 3 | 1 | executed: BOOT2 passed; BOOT1's commit failed — the test's own git work tree lost `.git` in the hard stop; fixture fsynced |
| run 4 | 1 | executed: BOOT2 passed; BOOT1's sync failed — finding 1; mirror fsynced |
| run 5 | 1 | executed: BOOT2 passed; BOOT1's evaluation failed — finding 2; cache fsynced |
| run 6 | 1 | executed: BOOT2 passed; BOOT1's evaluation failed — finding 3; `fsync-store-paths` set |
| run 7 | 1 | executed: BOOT2, BOOT1, BOOT3 (a), BOOT3 (b) passed; BOOT4 (a) timed out waiting for the stop: the background recover-root client exited 127 (a transient unit's PATH has neither `su` nor `strata`); absolute paths |
| run 8 | 0 | executed: every subtest passed (BOOT2, BOOT1, BOOT3 (a) and (b) for the second time) |
| `make nix-check-novm` | 0 | executed (changed derivations) |
| `nix build --keep-going` of all 19 `nixos-*` checks (default parallelism) | 1 | executed and passed: agent, host-build-prod, host-plan, host-roots, incus, lock-observation, networks, storage, vms; from the store: host-boot (run 8's build), install-ext4, installer; **failed**: eval-isolation, gitops, host, host-build, host-exec, nic-names, nix-attest — each lost the test driver's shell connection to a VM (`Broken pipe`, `Connection reset by peer`; gitops's `git` VM never answered a `mkdir` and the driver hit its 3600 s timeout), during a global out-of-memory condition on the build host (09:35, about 20 concurrent QEMU processes, 60 GiB, no swap; the kernel killed a desktop process). No test assertion failed. |
| rerun of those seven with `--max-jobs 2` (no timeout changed) | 0 | executed and passed: eval-isolation, gitops, host, host-build, host-exec, nic-names, nix-attest; no OOM event. The first run's failures are recorded here, not erased by the rerun. |

No assertion was weakened across the runs; every change above is in test
setup, fixture durability, waiting, or a harness path.

## BOOT2 evidence closure and S8 reconciliation

Branch `m3/host-build`, HEAD `3dd0279` (unchanged); nothing staged. No
product code changed.

### BOOT2's `RECOVERY` record

The BOOT increment's BOOT2 test checked that a `RECOVERY` record trails
`ROOTS_RELEASED` after the boot, not its payload. Source (writers of
`RECOVERY`): `hostexec.Recover` (committed evidence unreadable, before
`PATH_B`), `hostroots.Release` (`release-incomplete`), `hostroots`
registration recovery (`unresolved`, `re-register`, with a `link`),
`hostroots` recover-root intent (`recover-root`), and
`buildctl.(*Manager).Recover` (`record-regenerated`, when `record.json`
exists and differs from the journal's replay; then rewritten). Startup
order per build (`buildctl.Recover`): realization recovery, no-op
completion, root recovery (`hostroots.Recover`: step 1 registrations,
step 2 a pending release completed through `Release`, which reuses the
intent's links and writes no new intent), then the record check.

Observed in the VM (`nixos-host-boot`, executed): the boot added exactly
`seq 20 ROOTS_RELEASED` (step `release`, the intent's one input link) and
`seq 21 RECOVERY` (step `recovery`, attempt 0, payload `{decision:
record-regenerated, observed: "record.json differed from the journal's
replay"}`), both with the new boot ID; `TERMINAL` and the intent carry the
old one. So the root-release settlement is `ROOTS_RELEASED`; the trailing
`RECOVERY` is the record view's regeneration (J, "record.json
regenerated"), because the durable `record.json` from before the stop
didn't show the release complete. It carries no build identity because a
journal is one build's (`registration.json` `buildId`); the regenerated
`record.json` has the build's `id`, SUCCEEDED, `rootRelease` `complete`,
equal to `host show`. Not a defect: the earlier description ("… ROOTS_RELEASED
RECOVERY") was ambiguous, not wrong. The test now asserts: the two added
records, their order and consecutive sequence numbers, step, boot IDs,
the exact `RECOVERY` payload, `record.json` stale before and regenerated
after, the build identity; the existing idempotence check (a further
restart adds nothing) now also covers the record being current.

The same run shows a trailing `RECOVERY` after BOOT1's `STATE` and after
BOOT4 (b)'s `ROOT_RECOVERED`; by source both are `record-regenerated`,
neither is asserted (not a pass condition of either; listed in S8/C §6).
The proposal's BOOT1 and BOOT4 (b) record lists were corrected to show it.

### S8 reconciliation

S8/C criteria §6: all 42 rows (S8-R1–R12 with R10 a/b, G1–G3, BOOT1–4,
MON1–12, M13, C-E1–E8, S5) with requirement, evidence, execution and
result; 9 passed, none failed, the rest partially evidenced, candidate
(executed but not recorded against the criterion), not run, excluded,
unassigned or withheld. Findings: MON1's VM candidate asserts only "not
SUCCEEDED" (neither `monitor.status` nor `TERMINAL` = `Classify`, which
its clarification requires); BOOT3 (a) and BOOT4 are related to the
outstanding V evidence of S8-R10-b and S8-R12 but not credited (owner
question Q4; since decided, not credited: "Q4: owner decision" below). Stale statements corrected: the proposal's "no BOOT/MON
criterion has executed evidence yet" and §3's "none … executed"; the
addendum's S8 row ("no approved S8 criterion … passed" beside the BOOT and
MON passes); the status rows here ("not executed" → "not passed"). §7
records the four crash-safety findings (F1–F4) with their installed-system
status (none protected today); §8 the other open risks.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-boot` | 0 | executed (all subtests, the new BOOT2 assertions included; no failed subtest) |
| `nix develop -c make fmt-check lint` (statix, deadnix, actionlint) | 0 | executed |
| `nix-diff` of the executed vs the current `nixos-host-boot` derivation | — | the only difference: the flake `source` the VM system carries (documentation edited after the run); test script and packages identical; not rerun |
| Go unit tests | — | not rerun: no Go source or test changed in this increment |
| full VM suite | — | not rerun (only `host-build.nix`'s boot-only section changed) |
| `git diff --check`, links, table columns, status consistency | 0 | executed |

## Pre-GATE crash safety: S8-R1, S8-R2, S8-G1

Branch `m3/host-build`, HEAD `3dd0279` (unchanged); nothing staged. No
product code, fault point or limit changed: test, test configuration and
documentation only.

### Source contract (pre-GATE)

`buildctl.workflow`: `STATE{→VALIDATING}`, freshness; `STATE{→PLANNING}`;
plan (`PLAN`), protect (input roots: `ROOT_INTENT`, `nix build
--out-link`, `ROOT_CREATED`), re-plan, dry-run (`nix-store --realise
--dry-run`, `DRYRUN`); final check (`FINAL_CHECK`, then
`STATE{→BUILDING}` in the same source callback); `hostexec.Realize`:
preconditions (plan and journal checks; for each frontier path
`hostroots.Verify`: `nix-store --check-validity`, `nix-store --query
--roots`; the verified client; the daemon attestation, whose reader runs
`nix store info --json --store daemon` (N24); admission), then
`ROOT_INTENT{build}` (journal only; the link is created by the build
client's `--add-root`), then the start-gate process (the controller binary,
`build-gate`, waiting on fd 3: no Nix), then `GATE`, then the release
(the gate process execs `nix-store --realise`). Permitted before `GATE`:
the planner's and the preconditions' daemon queries, input-root
registration, the dry-run, the held gate process. Forbidden: any `nix-store
--realise` other than the dry-run, the gate process becoming Nix or
reaching the daemon. Startup recovery (`hostroots.Recover`): step 1 settles
input/output intents from the filesystem (a build-root intent stays
unresolved, RS5), step 3 writes `STATE{→FAILED}` and `TERMINAL{FAILED,
interrupted-before-build}` for a journal without `GATE`, step 4 releases
the created roots of a FAILED build; admission is from execution records
only (a FAILED build never blocks).

### Tests

Six subtests in `nixos-host-build` (default variant), after the D6
subtests: S8-R1 (a) `root-after-intent`, S8-R1 (b)
`journal-after-fsync:DRYRUN`, S8-R2 windows 1–4
(`journal-after-fsync:FINAL_CHECK`, `buildctl-after-final-check`,
`exec-after-root-intent`, `gate-after-start`; window 4 is G1), each with
STOP at the point, boundary checks, a SIGKILL of the whole unit, a restart
(startup recovery) and a second restart; plus the observer's summary
(lost records 0, rules removed) and a positive control in "killed after
the outcome …". Results per case: S8/C criteria §1.3 "S8-R1, S8-R2, S8-G1
evidence".

Observer: Linux audit (`security.audit.enable`, `security.auditd.enable`,
`pkgs.audit`; default variant only), a run-time rule `-S execve -S connect
-F uid=<strata-controller> -k strata-pregate`, records parsed in the VM
(`hb-audit-parse.py`) with a completeness trailer. Attribution: connecting
process = the unit's main process or its child (ppid = MainPID); command
= its last `execve`. Limits: x86_64 rule (`arch=b64`); millisecond audit
times (same-millisecond counted as after `FINAL_CHECK`); a grandchild of
the controller would not be attributed (none exists: the controller's Nix
commands are its direct children); only this VM.

### Findings

1. **S8-R2 / S8-G1 wording vs design (owner question Q5).** After
   `FINAL_CHECK` and before `GATE`, `Realize`'s preconditions connect to
   the daemon three times (frontier `--check-validity`, `--query --roots`,
   the attestation's `nix store info`), read-only, by design. R2's
   approved evidence forbids any accepted controller connection after
   `FINAL_CHECK`; it holds in windows 1–2 only. R2 and G1 are recorded
   executed, not passed. No defect; no product change made.
2. **D6 timing sensitivity (existing test).** With the six new builds
   placed before the D6 subtests, "D6: controller shutdown during the
   resolve window" failed twice with `RESOLVE_INTERRUPTED{observed: 0}`
   (it requires ≥ 1): it stops the controller right after the resolve's
   acceptance and a busy check, without waiting for an observation, so
   more work before the window (more journals) can move the stop before
   the first observation. Not changed (no assertion weakened, no timeout
   raised); the new subtests were moved after the D6 subtests, which then
   passed. Reported for a separate decision.
3. **Observer reliability (test harness).** Intermediate runs showed
   events missing from the test's view of the audit log (a daemon-logged
   controller connection without its audited `connect()`; 193/194,
   1481/1622, 529/569 events): the raw log (up to ~16 MB) was transferred
   to the driver and parsed there; a check found every received line
   parsed but fewer lines received than the file held. Moving the parsing
   into the VM with a count trailer removed it (runs 16 and 17
   complete). The exact loss mechanism in the transfer is
   not proven.

### Unit and mutation (sources restored, sha256 verified)

| Mutant | Caught by (default and `faultinject` builds) |
|---|---|
| MP1 client released before `GATE` (`proc.Release()` right after `gate-after-start`) | 11 `hostexec` tests: `TestGateNotDurableAborts`, `TestRealizeClassifications`, `TestRealizeDeadline`, `TestRealizeEmptyBuildSet`, `TestRealizeMonitorOverflow`, `TestRealizeSucceeds`, `TestRealizeT4GuardRefused`, `TestReleaseAfterTerminal`, `TestResolve`, `TestResolveInterrupted`, `TestWindowFaultPointInert` (default) / `TestWindowFaultPoint` (faultinject) |
| MP2 last pre-`GATE` shutdown check removed | `TestCreateShutdownAtStages` (3 sub-cases) |
| MP3 a journal without `GATE` replayed as `uncertain` | `TestCrashAtCommitPoints`, `TestCrashRecovery` (planning, root registration, after the dry-run), `TestCreateAcceptanceWins`, … |
| MP4 startup recovery leaves a pre-`GATE` build non-terminal | the same set as MP3 |
| MP5 realization re-attempted after a `GATE` | `TestRealizePreconditions` |
| MP6 input-root intent not settled at startup | `TestCrashRecovery/during_root_registration`, `TestOutputRootRecovery`, `TestN39ForeignLinkRegression`, `TestN45SyncFailureKeepsIntent` |

No new unit test: every mutant was caught by existing ones. VM negative
control (mutant, not committed): the held client released before `GATE`
only when `gate-after-start` is configured → `nixos-host-build` fails in
window 4 at the daemon-contact assertion (a controller `realise` contact
after `FINAL_CHECK`); source restored.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-build`, run 1 | 1 | test driver type check (`re.search(...).group` on an Optional) |
| run 2 | 1 | executed: R1 (a), R1 (b), window 1 passed; the audit parser failed on a non-hex value (made tolerant) |
| run 3 | 1 | executed: window 3 failed on the attestation's `nix store info` contact (classified as a precondition: finding 1) |
| run 4 | 1 | executed: the observer cross-check failed (finding 3) |
| runs 5, 6 | 1 | executed: every new subtest passed; D6 failed (finding 2) |
| run 7 | 1 | executed: subtests moved after D6; D6 and every new subtest passed; the positive control's argv match too strict (fixed) |
| runs 8, 9 | 0 | executed, every subtest |
| regression run 1 (`host-build`, `-prod`, `-boot`, `-exec`) | 1 | `host-exec` executed and passed; `-prod`, `-boot` drivers failed their lint (`re` imported but unused there; import moved); `host-build` failed the observer cross-check (finding 3) |
| regression run 2 | 1 | `-prod`, `-boot`, `-exec` executed and passed; `host-build` failed the new completeness check (it counted auditctl's `CONFIG_CHANGE` record; fixed) |
| runs 10, 11 | 1 | executed: completeness check failed (finding 3) |
| run 12 | 0 | executed, every subtest |
| runs 13 (`--rebuild`), 14 | 1 | executed: completeness check failed (finding 3); parsing moved into the VM |
| run 16 | 0 | executed, every subtest |
| run 17 (`--rebuild`) | 0 | executed again, every subtest |
| VM negative control (mutant, three runs over the iterations; last on the final test code) | 1 | executed; fails at window 4's daemon-contact assertion |
| `nixos-host-build-prod`, `nixos-host-boot`, `nixos-host-exec` (regression run 2, `--max-jobs 2`) | 0 | executed; later edits only in `host-build.nix`'s default-only section and an unreferenced (for them) let binding: their test scripts unchanged since |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | executed: 68 package runs, none cached; lint 0 issues |
| mutation checks MP1–MP6 (`go test`, default and `faultinject`) | — | executed |
| `make nix-check-novm` | 0 | executed |
| full VM suite | — | not run: no product code or shared VM infrastructure changed |

## S8-R3 and S8-R4: `GATE` without `EVIDENCE` in the full controller

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; uncommitted work of the
earlier increments preserved). Scope: S8-R3 and S8-R4 only (S8/C criteria
§1.2). No product code, fault point or limit changed; R2/G1 (Q5) not
touched.

### Traceability

Approved conditions (§1.2): R3 "`PATH_B`, `EVIDENCE`,
`TERMINAL{UNCERTAIN, controller-restart}`; no second `GATE`; roots kept;
admission blocked" (title: "never re-run"); R4 "as R3; the stray file
byte-identical; recovery's evidence under a different number"; common:
"Restart here is a controller process restart (stop or kill, then start)
in the same boot", observable in the journal, files, `strata host show
--json`, `buildAdmission`, the store and the daemon's journal.

| Condition | Implementation | Evidence before | Gap | Test (this increment) |
|---|---|---|---|---|
| same-boot restart, ordinary recovery | `buildctl.Recover` → `hostexec.Recover` → `hostroots.Recover`, before the API | `host-exec` runs `execprobe recover` (hostexec only, no `show`) | full controller | unit SIGKILL, normal start; boot ID equal, new PID and invocation |
| `PATH_B` | `hostexec.Recover`: GATE, no committed EVIDENCE | `host-exec` gate-after-record, MON4 | full controller | first added record; invocations compared |
| `EVIDENCE` | `commit` (file, fsync, rename, `EVIDENCE`) | MON4 | full controller | file sha = record; restart flag; T1 B; GATE identity |
| `TERMINAL{UNCERTAIN, controller-restart}` | `Classify` row 2 | `host-build` "killed during realization" (state only) | payload | exact payload, `show` |
| no second `GATE`; never re-run | no realization in recovery | MON4 (count) | no exec-level check | counts + audit: no `--realise` after the kill |
| roots kept | UNCERTAIN: no release (`terminal`, hostroots step 4) | MON4 (input not deletable) | build root, `rootRelease` | links, reports, `--delete` refused, no release records, `withheld` |
| admission blocked | `hostbuild.Admit` condition 2 | `host-exec`, `host-build` | — | `buildAdmission` + refused build |
| R4 stray file, other number | `freeNumberFrom` | `host-exec` (execprobe) | full controller | sha, size, mtime, inode; `EVIDENCE{2}` |
| idempotence | `v.terminal` → unchanged | `terminal-unchanged` decision | byte level | second restart: journal and evidence files identical |

Per scenario (trigger; last durable record; alive at the kill; recovery;
added records; roots; outcome; admission; idempotence): S8/C criteria
§1.3 "S8-R3, S8-R4 evidence".

### Tests

`nix/tests/nixos/host-build.nix`, default variant, after the pre-GATE
subtests: "S8-R3 (a)" (`gate-after-record`), "S8-R3 (b)" (mid-build:
GATE_RELEASED durable, top's builder running — a new flake template whose
top sleeps 47 s — then SIGSTOP of the main process), "S8-R3 (c)"
(`exec-after-build-root`), "S8-R4" (`exec-after-evidence-file`), and "S8-R3/R4
observer" (no audit record lost; rule removed). Fault points use the
existing `pause` action (exact). The pre-GATE audit observer's
`audit_events` now copies the in-VM parsed file through the shared
directory (`copy_from_machine`) and checks its sha256 against the VM's,
instead of reading it through the shell (finding 2 below).

### Findings

1. **No product defect.** Recovery met every condition at every boundary.
2. **The observer's shell transfer loses lines (cause still not
   established).** Run 2 failed in the existing "S8-R2 window 2" when the
   completeness check caught 7 lines missing from `cat /tmp/audit.json`
   (1191 of 1198), the same symptom as the pre-GATE increment's finding 3.
   The check failed closed as designed. The transfer now uses the shared
   directory with a sha256 check; runs 3–5 and the negative control had no
   mismatch. R2's verdict (Q5) is unchanged.
3. **Test-harness corrections (no product effect):** the builder of a Nix
   derivation runs as `sh -c …` with `argv[0]` set by Nix and busybox's
   `sleep` runs in that shell, so the builder is matched by a
   self-excluding pattern (`[s]leep 47;`); a Nix client's
   `/proc/<pid>/exe` is `…/bin/nix` (`nix-store` is a link), so the client
   is identified by exe and argv (`nix-store --realise`).

### Mutation checks

`go test` (hostexec, buildctl, hostroots, nixexec, hostbuild; default and
`faultinject`), each mutant restored and its file's sha256 verified:

| Mutant (file) | Caught by (both builds unless noted) |
|---|---|
| MR1 GATE without EVIDENCE not settled (`hostexec/recover.go`) | `TestRecover`, `TestRecoverEvidenceFileWithoutRecord`, `TestRecoverIgnoresRootIntent`, `TestRecoverN50` (a nil-pointer panic in the tests, not an assertion) |
| MR2 UNCERTAIN releases the input roots (`hostexec/executor.go`) | `TestRealizeMonitorOverflow`, `TestRealizeT4GuardRefused`, `TestRecover`, `TestRecoverEvidenceFileWithoutRecord`, `TestRecoverIgnoresRootIntent`, `TestReleaseAfterTerminal`; `faultinject` also `TestWindowFaultPoint` |
| MR3 recovery's evidence reuses the stray file's number (`hostexec/recover.go`) | `TestRecoverEvidenceFileWithoutRecord` |
| MR4 TERMINAL present not left unchanged (`hostexec/recover.go`) | `TestRecover`; `faultinject` also `TestWindowFaultPoint` |
| MR5 unresolved UNCERTAIN doesn't block admission (`hostbuild/admission.go`) | `TestAdmission`, `TestAdmissionAD1toAD6`, `TestAdmissionBusyAndOpen`, `TestAdmissionWithRoots`, `TestCreateShutdownAfterGate`, `TestN44ResolutionReleaseRegression`, … |
| MR6 Path B evidence without the restart flag (`hostexec/recover.go`) | `TestRecover`, `TestRecoverEvidenceFileWithoutRecord`, `TestRecoverN50`; `faultinject` also `TestWindowFaultPoint` |
| MR7 recovery removes the stray file, reuses its number (`hostexec/recover.go`) | `TestRecoverEvidenceFileWithoutRecord` |

No new unit test: every mutant was caught by existing ones. VM negative
control: MR7 built into the test controller → `nixos-host-build` R3
(a)–(c) pass, R4 fails at the evidence-number assertion (`EVIDENCE{n: 1}`,
expected 2); source restored (sha256 `e5d0b08a946b`). The other mutants
are not run in the VM: each also changes earlier subtests.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-build`, run 1 | 1 | executed: R1, R2, R3 (a) passed; R3 (b) failed waiting for the builder (pattern, finding 3) |
| run 2 | 1 | executed: failed in the existing R2 window 2, observer transfer (finding 2) |
| run 3 | 1 | executed: R1, R2 (shared-directory transfer), R3 (a) passed; R3 (b) builder pattern again (finding 3) |
| run 4 | 1 | executed: R3 (b) reached its stop; failed on the client's exe (`…/bin/nix`, finding 3) |
| run 5 | 0 | executed, every subtest |
| VM negative control (MR7) | 1 | executed; fails at R4's evidence-number assertion only |
| `nixos-host-build-prod`, `nixos-host-boot`, `nixos-host-exec` (`--max-jobs 2`) | 0 | executed (rebuilt: the package source is the repository); their test scripts are unchanged by this increment |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | executed after every mutant was restored: 68 package runs, none cached; lint 0 issues |
| mutation checks MR1–MR7 (`go test`, default and `faultinject`) | — | executed |
| `make nix-check-novm` | 0 | executed |
| production exclusion | — | the existing `nixos-host-build-prod` subtests "production package: no fault injection compiled in" and "STRATA_FAULTPOINT has no effect" executed and passed; no fault point or observer added to product code (the audit observer is test-only, default variant) |
| full VM suite | — | not run: no product code or shared VM infrastructure changed (the only shared change is `host-build.nix`'s observer transfer, executed in `nixos-host-build`) |

## S8-R5: committed `EVIDENCE` without `TERMINAL` in the full controller

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work preserved). Scope: S8-R5 only. No product code, fault point or limit
changed.

### Traceability

| Requirement | Approved wording | Implementation | Evidence before | Missing | Test |
|---|---|---|---|---|---|
| boundary | "committed `EVIDENCE` without `TERMINAL`"; V "kill at `exec-after-evidence`, restart" | `commit()`: `EVIDENCE` append, `exec-after-evidence`, then `terminal()` | U `TestRecover` | V | pause at `exec-after-evidence`, unit SIGKILL, normal start, same boot |
| recovery path | §2 "restart after EVIDENCE, before TERMINAL → TERMINAL = Classify(committed evidence)" | `hostexec.Recover`: `readCommitted` → `terminal(ev, n)`; never Path B | U | V | added `TERMINAL STATE …`; no `PATH_B`, no new `EVIDENCE`; evidence files byte-identical |
| "`Classify` of that evidence" | — | `terminal()` over the decoded snapshot | U | V | `TERMINAL.evidence` = n; = `show`'s `classification` of the committed file; two outcomes |
| "equal to the live result" | §2 "(= live result)" | the same `Classify` | U (`DeepEqual` with live) | V | = an uninterrupted twin's live `TERMINAL` and row |
| idempotence | §12.5 | `v.terminal` → unchanged | U | V | second restart: journal byte-identical, `show` unchanged |

Why R5 lacked V evidence: no VM test killed a build between `EVIDENCE`
and `TERMINAL` (the `host-exec` J test kills before `EVIDENCE`; the
Increment 19 test after `TERMINAL`).

### Tests

`nix/tests/nixos/host-build.nix`, default variant only (its own
`!production && !boot` script segment, after "retention and recover-root"):
"S8-R5 (a)" (SUCCEEDED) and "S8-R5 (b)" (FAILED: a new flake template
whose top fails), each with an uninterrupted twin build. Results and
assertions: S8/C criteria §1.3 "S8-R5 evidence".

### Mutation checks

`go test` (hostexec, buildctl, hostroots, nixexec, hostbuild; default and
`faultinject`); each mutant restored, sha256 verified (`recover.go`
`e5d0b08a946b`):

| Mutant (`internal/hostexec/recover.go`) | Caught by (both builds) | Detection |
|---|---|---|
| MR8 committed evidence ignored: recovery takes Path B (`if false && v.evidenceN > 0`) | `TestRecover` | clean assertion |
| MR9 recovery classifies altered evidence (`ev.Monitor.Status = interrupted` before `terminal`) | `TestRecover` | clean assertion |

R3/R4's MR4 (TERMINAL present not left unchanged) also covers R5's
idempotence (`TestRecover`). No new unit test. VM negative control: MR8
built into the test controller → every earlier subtest passes, "S8-R5 (a)"
fails at its first recovery assertion (`PATH_B EVIDENCE TERMINAL STATE
RECOVERY` added, UNCERTAIN `controller-restart`); source restored.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-build`, run 1 | 1 | executed: R5 (a) passed; R5 (b) failed — test error: the killed build used the succeeding template (the template was not passed); the twin comparison caught it |
| run 2 | 1 | executed: R5 (a), (b) passed; the existing "retention and recover-root" failed: R5's two extra SUCCEEDED builds put b3 outside `Retain` = 3 (its link released by retention). The R5 section moved after it, in its own default-only segment |
| run 3 | 0 | executed, every subtest |
| VM negative control (MR8) | 1 | executed; fails at R5 (a)'s recovery assertion only |
| `nixos-host-build-prod`, `nixos-host-boot`, `nixos-host-exec` (`--max-jobs 2`) | 0 | executed (rebuilt: the package source is the repository). `-prod` also runs the re-segmented script (retention and the S1 merge test now in two `!boot` segments around R5's default-only one); its fault-exclusion subtests passed. `-boot` and `-exec` scripts unchanged |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | executed after the mutants were restored: 68 package runs, none cached; lint 0 issues |
| mutation checks MR8, MR9 (`go test`, default and `faultinject`) | — | executed |
| `make nix-check-novm` | 0 | executed |
| full VM suite | — | not run: no product code or shared VM infrastructure changed |

## S8-R6: `TERMINAL` present and the root release in the full controller

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work preserved). Scope: S8-R6 only. No product code, fault point, limit or
retention policy changed; no defect found.

### Traceability

| Requirement | Approved wording / authority | Implementation | Evidence before | Missing | Test |
|---|---|---|---|---|---|
| `TERMINAL` present → unchanged | §1.2 "`TERMINAL` present → unchanged"; §2 "restart after TERMINAL → unchanged"; §12.5 "A `TERMINAL` record is final" | `hostexec.Recover`: `v.terminal` → `terminal-unchanged`; `hostroots.Recover` step 3 only when `!r.terminal` | U `TestRecover` (idempotence); V "killed after the outcome …" (state only) | V: prefix and evidence unchanged, no realization record added, at each boundary and for each outcome | R6 (a)–(f): records up to the stop identical, one `TERMINAL`, forbidden-record list, evidence byte-identical, `show` = `TERMINAL` = `classification` |
| root release a separate stage | §1.2 "root release a separate stage"; §11.4 *Ordering*; §12.5 `rootRelease`, `settled` | `terminal()`: `TERMINAL`, `STATE`, then `Roots.Release`; `hostroots.Recover` step 2 (pending intent) and step 4 (terminal with unreleased roots) | U `TestReleaseCrashAfterTerminal`, `TestReleaseCrashDuringRelease` (incl. `pending` before the restart); V (a) partly | V at each boundary: before `STATE`, before the intent, after it, after the unlinks | R6 (a)–(d) SUCCEEDED, (e) FAILED, (f) UNCERTAIN |
| release completed, not only journaled | §11.4 N45 ("a durable `ROOTS_RELEASED` never precedes durable removal of every released link"); §11.5 "Interrupted releases … are completed" | `Release`: intent (or the pending one), unlink + dir fsync per link, then `ROOTS_RELEASED`; `removeDirIfEmpty` | U N45 tests | V filesystem and Nix root state | link absent; not in `nix-store --query --roots`; input directory removed; N45 checked at every stop |
| what is released | §11.4: SUCCEEDED inputs (build root only by retention); FAILED inputs and build root; unresolved UNCERTAIN keeps all | `terminal()` kinds; `hostroots.Recover` step 4 kinds | U | V | intent = released = the created input links; SUCCEEDED build root `created`, link, root, not deletable; FAILED build root `failed`; UNCERTAIN every input present, rooted, not deletable |
| visibility | §1.2 (`show --json` `state`, `outcome`, `rootRelease`, `settled`, root reports); §12.5 | `buildctl` view, `record.json`, CLI | U | V | `show --json`, `record.json` on disk, `show`'s "Root release: complete" |
| idempotence | §11.5 "settled exactly once"; §12.5 | each recovery step idempotent | U | V | second restart: journal byte-identical, `show` and link presence unchanged |

Diagnostic, not R6 conditions: the trailing `RECOVERY
record-regenerated` (payload asserted when present); admission (§9.4:
recorded open in (a)–(e), blocked by the build in (f)).

### Tests

`nix/tests/nixos/host-build.nix`, default variant only, after S8-R5 in
its segment: "S8-R6 (a)" … "(f)". Boundaries, observed states and
assertions: S8/C criteria §1.3 "S8-R6 evidence". The UNCERTAIN case pauses
startup recovery's own `terminal()` (`systemctl start --no-block`; the API
is not served while paused), then kills and starts normally. Each test
build has one input root, so the partial-release case stays unit evidence
(`TestReleaseCrashDuringRelease` "after the first unlink").

### Mutation checks

`go test` (hostexec, buildctl, hostroots, nixexec, hostbuild; default and
`faultinject`); harness `/tmp/r6-mut/run.py`; each mutant restored, sha256
verified (`hostroots/recover.go` `b857c75b1686`, `hostroots/roots.go`
`d2a8ea5c0cbf`, `hostexec/recover.go` `e5d0b08a946b`, `buildctl/noop.go`
`4df214ae1cdb`). All caught by assertions (no panic, no timeout), in both
builds:

| Mutant | Caught by |
|---|---|
| MR10 startup recovery skips a SUCCEEDED build's release after `TERMINAL` (`hostroots/recover.go`) | `TestReleaseCrashAfterTerminal`, `TestRecordPrefixes/killed after the outcome…`, `TestReleaseIntentWriteFails`, `TestRS/cross-product` |
| MR11 `ROOTS_RELEASED` journaled right after the intent, before the unlinks (`hostroots/roots.go`) | `TestReleaseIncomplete`, `TestN45ReleaseSyncs` (2), `TestN44ResolutionReleaseRegression`, `TestRecordPrefixes/release incomplete…` |
| MR12 startup recovery also releases a SUCCEEDED build's build root (`hostroots/recover.go`) | `TestCreatedBuildRootReregistered/build`, `TestRecoverRoot` (2) |
| MR13 `TERMINAL` present not left unchanged (`hostexec/recover.go`) | `TestRecover`; `faultinject` also `TestWindowFaultPoint` |
| MR14 `rootRelease` `complete` while a required root is created (`buildctl/noop.go`) | 12 `buildctl` tests incl. `TestReleaseCrashAfterTerminal`, `TestReleaseCrashDuringRelease`, `TestReleaseStageAfterSuccess` |
| MR15 an interrupted release journals a second intent instead of completing its own (`hostroots/roots.go`) | `TestReleaseCrashDuringRelease` (2), `TestRecoverCompletesPendingBuildRootRelease`, N44/N45 tests |

No new unit test (every mutant caught). VM negative controls (test-only
mutants of `hostroots/roots.go`, not kept): see the verification table.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-build`, run 1 | 0 | executed, every subtest (R6 (a)–(f) passed) |
| VM negative control 1 (MR11 as in the unit harness: the early `ROOTS_RELEASED` after the `release-after-intent` fault point) | 1 | executed; a **control design error**: (c) paused before the early record and passed; only (d) failed, at its stop assertion (last record `ROOTS_RELEASED`, not the intent). Not counted as the control |
| VM negative control 2 (MR11b: the early `ROOTS_RELEASED` before `release-after-intent`), with the N45 stop assertion added to the test | 1 | executed; every earlier subtest passed (incl. R5, R6 (a), (b)); R6 (c) failed at "ROOTS_RELEASED durable while [input link] still exist". Source restored, sha256 verified |
| run 2 (the final test, restored source) | 0 | executed, every subtest (R6 (a)–(f) passed; the N45 stop check held in every case) |
| `nixos-host-build-prod`, `nixos-host-boot`, `nixos-host-exec` | 0 | executed (`--max-jobs 2`; rebuilt, the package source is the repository). `-prod` runs the unchanged non-default segments; `-boot` and `-exec` scripts unchanged |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | executed after every mutant was restored: 68 package runs, none cached; lint 0 issues (no Go file changed) |
| mutation checks MR10–MR15 (`go test`, default and `faultinject`) | — | executed |
| `make nix-check-novm` | 0 | executed |
| full VM suite | — | not run: no product code or shared VM infrastructure changed |

Limitations: process kills in one boot only (§1.2); not power loss; the
`pending` state is unit evidence; Nix's removal of the stale automatic
entry is Nix's (not asserted); no GC run (the released paths' collection
is not demonstrated, only that Nix no longer reports the link as a root).

## S8-R7: a committed `NOOP` without `TERMINAL` in the full controller

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work, incl. S8-R5/R6, preserved). Scope: S8-R7 only. No product code,
fault point, limit or retention policy changed. Two findings recorded, not
corrected (F1 journal fidelity, F2 projection: S8/C criteria §1.3 "S8-R7
evidence"). F1 was later corrected under R-S N-1, and the R7 (b) VM
expectation that encoded it was superseded ("R-S slices 1–2" below).

### Traceability

| Requirement | Approved wording / authority | Implementation | Evidence before | Missing | Test |
|---|---|---|---|---|---|
| committed `NOOP` without `TERMINAL` → completed | §1.2 "committed `NOOP` without `TERMINAL` → completed from its committed evidence"; §11.8 "Startup recovery completes a committed `NOOP` whose evidence verifies"; §12 `NOOP` "no-op commit point" | `buildctl.Recover`: `Exec.Recover` (no `GATE`: none), then `completeNoop`, then `Roots.Recover`; `completeNoop` appends `STATE`, `TERMINAL{SUCCEEDED, already-present, noop}`, then `Roots.Release(input)` | U `TestCrashAtCommitPoints` "after NOOP, before TERMINAL"; V "no-op committed, crash before TERMINAL" (state, outcome, no `GATE` only) | V: exact records at the stop and added, both durable shapes, roots on disk and in Nix, projections, idempotence | R7 (a) (`NOOP` last), (b) (`STATE` durable) |
| from its committed evidence | §11.8 "whose evidence verifies"; "an uncommitted or damaged one ends FAILED `interrupted-before-build`" | `completeNoop`: `readCommitted` (sha256 = `NOOP`'s), schema, `outputValid`, `rootVerified`, `planId` = `FINAL_CHECK` identity = `NOOP`'s, `outPath` = registration = `NOOP`'s, the root's `ROOT_CREATED`; otherwise nothing written and `hostroots.Recover` step 3 → FAILED | U `TestCrashAtCommitPoints` (damaged; another plan) | V uncommitted and damaged | R7 (c) uncommitted (`journal-before-write:NOOP`), (d) damaged |
| distinct from ordinary builds | §1.2 "distinct from ordinary builds"; §11.8 "No `GATE`, build stream, `monitor.log`, build-root intent or evidence snapshot … `Realize` is never called"; "It never runs the no-op path again" | no `GATE` → `hostexec.Recover` none (no Path B, no `Classify`); `completeNoop` reads only | U `TestCrashAtCommitPoints` (`realized` 0, no `GATE`) | V: no build exec, no realization records, no second evidence file, equal to a live no-op | forbidden-record list; audit: no build client, dry-run, registration or gate helper exec since the kill; `noop/` only `1.json`, byte-identical; `classification` null; (a) = live no-op |
| release after the outcome; output root kept | §11.8 *Release*; §11.4 | `completeNoop` → `Release(input)`; FAILED: `hostroots.Recover` step 4 (input, build, output) | U | V | intent = released = inputs (SUCCEEDED) or inputs + output link (FAILED); links absent, not in `nix-store --query --roots`; SUCCEEDED output root created, listed, not deletable |
| visibility, idempotence | §12.5; §11.5 | `buildctl` view, `record.json`, CLI | U idempotence | V | `show --json`, `record.json`, human `show`; second restart byte-identical |

Diagnostic, not R7 conditions: the trailing `RECOVERY record-regenerated`
(payload asserted when present); admission open after each case.

### Tests

`nix/tests/nixos/host-build.nix`, default variant only, after S8-R6 in its
segment: "S8-R7 setup", "S8-R7 (a)" … "(d)", "S8-R7 observer". Boundaries,
observed states and assertions: S8/C criteria §1.3 "S8-R7 evidence". The
setup builds a new target once, so every later build of it is a no-op; the
S8-R2 audit rule is re-added for the section and removed after it (no
record lost). Each no-op has two input roots (the output and the
top-level `.drv`) and its output root.

### Mutation checks

Unit: `go test` (buildctl, hostroots, hostexec, hostbuild; default and
`faultinject`); harness `/tmp/r7-mut/run.py`; each mutant restored, sha256
verified (`buildctl/noop.go` `4df214ae1cdb`, `buildctl/view.go`
`3775f2b62d8b`).

| Mutant | Invariant broken | Unit (both builds) |
|---|---|---|
| MR16 startup recovery does not complete a committed `NOOP` (`view.go`) | committed → completed | `TestCrashAtCommitPoints/no-op: after NOOP, before TERMINAL` ("FAILED interrupted-before-build, want SUCCEEDED already-present") |
| MR17 the committed evidence not verified, the `NOOP` record trusted (`noop.go`) | from its committed evidence | `TestCrashAtCommitPoints/no-op: after NOOP, evidence damaged` ("SUCCEEDED already-present, want FAILED …") |
| MR18 the evidence not checked against this build's final-checked plan (`noop.go`) | from its committed evidence | `TestCrashAtCommitPoints/no-op: NOOP of another plan` |
| MR19 the completed no-op not distinct: `TERMINAL` `built`, without `noop` (`noop.go`) | distinct | `TestCrashAtCommitPoints`, `TestNoop`, `TestRecoverRootManager` (several), `TestReleaseNoopAndResolution` and others |
| MR20 an uncommitted `noop/1.json` (no `NOOP`) completed as committed (`noop.go`) | the commit point | **not caught** (no unit stop between the file and `NOOP`); VM only |

VM negative controls (one mutant per run; source restored, sha256
verified, as soon as the test driver ran): see the verification table.

### Verification

| Command | Exit | Executed or from the store; cause of failures |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-build`, run 1 | 1 | executed; R7 (a)'s recovery assertions (stop, added records, roots, projections, second restart) passed, then the live-comparison build was refused `refused-target-state`: the evaluation is in memory and the restarts dropped it. **Test-fixture error** (no `sync_and_evaluate()` before the live build); corrected |
| run 2 | 1 | executed; R7 (a), (b), (c) passed; (d) failed at the test's `evidence is None` assertion: the record names the journal's `NOOP` (finding F2). **Test over-assertion**, not a product defect (outcome FAILED, never SUCCEEDED, correct); the assertion changed to the observed projection |
| run 3 | 1 | not executed: the test driver's type check rejected the corrected assertion (subscript of an optional); **test-fixture error**; corrected |
| run 4 (the final test, before the controls) | 0 | executed, every subtest (R7 setup, (a)–(d), observer passed; no audit record lost) |
| VM control MR20 (uncommitted `noop/1.json` completed; VM-only, the acceptance-required commit-point control: no unit test catches it) | 1 | executed; R7 (a), (b) passed; R7 (c) failed at `TERMINAL` = `[{SUCCEEDED, already-present, noop}]`, want FAILED — the intended invariant |
| VM control MR16 (committed `NOOP` not completed at startup) | 1 | executed; the earlier "no-op committed, crash before TERMINAL" subtest failed first (FAILED `interrupted-before-build`, want SUCCEEDED); R7 never ran. **Not counted** as R7's control |
| VM control MR16b (MR16; that earlier subtest's fault point removed, test-only, not kept) | 1 | executed; R7 (a) failed at `TERMINAL` = `[{FAILED, interrupted-before-build}]`, want SUCCEEDED — the intended invariant |
| VM control MR17 (evidence not verified) | 1 | executed; R7 (a)–(c) passed; R7 (d) failed at `TERMINAL` = `[{SUCCEEDED, already-present, noop}]`, want FAILED — the intended invariant |
| run 5 (after every control; restored sources, checksums verified; the final tree) | 0 | executed (the `vm-test-run` derivation rebuilt: the docs changed the flake source since run 4); all 42 subtests, none failed, incl. S8-R3 (a)–(c), R4, R5 (a)/(b), R6 (a)–(f), the earlier no-op subtest, R7 setup, (a)–(d), observer; R7 records at each stop and after recovery identical in type and payload to run 4 |
| `nixos-host-build-prod`, `nixos-host-boot`, `nixos-host-exec` | 0 | executed (`--max-jobs 2`; rebuilt, the package source is the repository): `-prod` 11, `-boot` 12, `-exec` 15 subtests, none failed; their scripts unchanged |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | executed after every mutant was restored: 68 package runs, none cached; lint 0 issues (no Go file changed) |
| mutation checks MR16–MR20 (`go test`, default and `faultinject`) | — | executed |
| `make nix-check-novm` | 0 | executed |
| full VM suite | — | not run: no product code or shared VM infrastructure changed; only `host-build.nix`'s default segment |

Every control's source restored once its test driver ran; sha256 verified
(`noop.go` `4df214ae1cdb`, `view.go` `3775f2b62d8b`, `host-build.nix`
after MR16b equal to the final test's).

Limitations: process kills in one boot only (§1.2); not power loss; no GC
run (released paths' collection not demonstrated, only that Nix no longer
reports the links as roots); the damaged-evidence case is a test-made
overwrite while the controller was stopped, not a storage fault; the
"uncommitted" boundary is unit-uncovered (MR20), VM only.

## S8-R8: a nix-daemon restart mid-build in the full controller

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work, incl. S8-R5–R7, preserved). Scope: S8-R8 only (same-boot daemon
restart during a successful build). No product code, fault point, limit or
retention policy changed; no defect found. Owner decisions (R8 review):
the exact `TERMINAL{UNCERTAIN, daemon-restarted}` (row 4) is required for
the controlled scenario, "never SUCCEEDED" is the invariant; the
full-controller `nixos-host-build` test is the acceptance evidence,
`host-exec` supporting only; the boundary is observed independently.

### Traceability

| Requirement | Approved wording / authority | Implementation | Evidence before | Missing | Test |
|---|---|---|---|---|---|
| daemon restart mid-build | §1.2 "daemon restart mid-build"; §8 [D] (`KillMode=process`: the old worker continues) | — (the daemon's behaviour) | V `host-exec`: restart 3 s after `GATE_RELEASED` (timed) | independent proof the restart lands while the derivation executes and the client exits after it | `GATE` process = the plan's verified client (pid, start ticks, exe, argv), accepted by the daemon; builder under a worker child of the daemon's MainPID; restart; `InvocationID`/`MainPID` changed; client, worker, builder the same processes after it; `CLIENT_EXIT` after the restart |
| `TERMINAL{UNCERTAIN, daemon-restarted}` | §1.2; §2 row 4 | `Classify` row 4 (`classify.go`); evidence `daemonInvocation` (`executor.go`: before = the start attestation, after = a fresh post-exit `nixattest.Check` against the running unit) | U `classify_test` C8, `boundary_test`, `executor_test` (`TestRealizeClassifications`); V printed only | V assertion | exact `TERMINAL` payload, row 4, the evidence's before/after = the systemd observations |
| never SUCCEEDED | §1.2; §2 SC9; §2 "resolution never turns it into SUCCEEDED" | row 4, SC9, the self-exit rule (`window.go`, `before == after`) | U | V with the output valid | output valid (`nix-store --check-validity`; evidence `output.valid`); no `STATE` to SUCCEEDED; after a controller restart and after resolution still UNCERTAIN `daemon-restarted` |
| UNCERTAIN consequences | §2; §9.4 | `hostexec.terminal` (no release for UNCERTAIN); D10 admission | V `host-exec` admission | V roots and projections | no release record; `rootRelease` withheld; inputs and the build root created, Nix roots, not deletable; admission blocked; a new build refused |
| observables | §1.2 preamble | `buildctl` view, `record.json`, CLI | — | V | `show --json`, `record.json`, `show` agree |

Diagnostic, not R8 conditions: a controller restart leaves the journal
unchanged (at most `RECOVERY record-regenerated`); the resolve after the
old worker's exit (`RESOLUTION`, release) — also the cleanup that reopens
admission for later subtests.

### Tests

`nix/tests/nixos/host-build.nix`, default variant, "S8-R8", last in its
segment (after S8-R7; the daemon's invocation changes, the next segment's
build re-evaluates): a new target with a 47 s builder, built by `strata
host build`. Observed values: S8/C criteria §1.3 "S8-R8 evidence".
`nix/tests/nixos/host-exec.nix` "daemon restart mid-build" hardened
(supporting): the fixed `sleep 3` replaced by waiting for the builder;
`InvocationID` before and after; the builder still running after the
restart; exact `{UNCERTAIN, daemon-restarted, row 4}`; evidence
`daemonInvocation` = the observations; Path A exit 0; output valid;
`CLIENT_EXIT` after the restart.

### Mutation checks

Unit: `go test` (hostbuild, hostexec, buildctl, hostroots; default and
`faultinject`); harness `/tmp/r8-mut/run.py`; each mutant restored,
sha256 verified (`hostbuild/classify.go` `714ae81190f5`,
`hostexec/executor.go` `6e36c6a40f9f`).

| Mutant | Unit (both builds) | VM control (R8 subtest) |
|---|---|---|
| MR21 `Classify` row 4 removed | caught: `TestClassifierC1toC15`, `TestClassifierPrecedence`, `TestClassifierProperties`, `TestClassifierRows`, `TestRealizeClassifications` ("UNCERTAIN completion-not-observed (row 6, [SC9 …]), want daemon-restarted") | **caught by R8** at its `TERMINAL` assertion: `{UNCERTAIN, completion-not-observed}` (row 6); evidence correct (IDs differ); SC9 still kept it from SUCCEEDED. 40 earlier subtests passed |
| MR22 row 4 and SC9 removed | caught: the same tests ("SUCCEEDED built (row 5)") | caught by R8 at its `TERMINAL` assertion: `{SUCCEEDED, built}`, roots released — T2/T3 were established without self-exit (impossible with before ≠ after), so by the idle rule after the old worker's exit (inferred from the code and the outcome; the termination reasons were not printed). Shows: with row 4 and SC9 gone nothing else prevents SUCCEEDED; SC9 is the effective guard when row 4 is missing |
| MR23 the post-exit `InvocationID` captured as the pre-start one (`executor.go`) | caught: `TestRealizeClassifications` ("SUCCEEDED built (row 5), want UNCERTAIN daemon-restarted") | **caught by R8** at the evidence assertion: `afterExit` = `beforeStart` (`c4694eb7…`), not systemd's post-restart ID; the build had become `{SUCCEEDED, built}` with its roots released (the "never SUCCEEDED" assertion, later, would also fail). 40 earlier subtests passed |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix build .#checks.x86_64-linux.nixos-host-build`, run 1 (before the controls) | 0 | executed; 43 subtests (R8 and the following S1 merge test incl.), none failed |
| VM control MR23 | 1 | executed; R8 failed as above |
| VM control MR21 | 1 | executed; R8 failed as above |
| VM control MR22 | 1 | executed; R8 failed as above |
| run 2 (restored sources) | 0 | **from the store, not counted**: the restored tree is byte-identical to run 1's, so Nix reused run 1's result |
| run 3 `nix build --rebuild …nixos-host-build` (restored sources, after every control) | 0 | executed (forced); 43 subtests, none failed, incl. S8-R3–R7 and S8-R8 and the S1 merge test |
| `nixos-host-build-prod`, `nixos-host-boot`, `nixos-host-exec` | 0 | executed (`--max-jobs 2`); 11, 12, 15 subtests, none failed; `host-exec`'s hardened subtest: `{UNCERTAIN, daemon-restarted, row 4}` |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | executed after every mutant was restored: 68 package runs, none cached; lint 0 issues |
| mutation checks MR21–MR23 (`go test`, default and `faultinject`) | — | executed |
| `make nix-check-novm` | 0 | executed |
| full VM suite | — | not run: no product code or shared VM infrastructure changed |

Limitations: one daemon restart (`systemctl restart`) in one boot, during
a successful build; not a daemon crash or kill, a failed build, power loss
or hardware. Rows 1–3 precede row 4: a run whose post-exit attestation is
unavailable is classified by them and would not prove row 4 (not observed
here: the restart returns after `ExecStartPost` publishes the new
attestation, 40 s before the client's exit). MR22's T2/T3 path is inferred,
not printed.

## S8-R9: boot identity after a reboot (per observation)

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work, incl. S8-R5–R8, preserved). Scope: S8-R9 only. No product code,
fault point, limit or policy changed; no defect found. Changes: a new unit
test file and V1 assertions in BOOT1 (test only), and these docs. Owner
decisions (R9 review): A1 reading A — the fail-closed identity path
establishes none of B1–B4 and not Path B/T1, while B5 remains the
independent scan's reported outcome; A2 option 1 — explicit BOOT1
assertions plus the MR27 VM control, no artificial marker-across-reboot
VM case.

### Traceability

| Requirement | Authority | Implementation | Evidence before | Added |
|---|---|---|---|---|
| malformed `GATE` identity / unknown boot ID → nothing | §1.2 R9; §9.2 | `EvaluatePathB` fail-closed check before `rebooted` (`pathb.go`) | U cases asserting only `!Established` | U1: B1–B4 false, reason, with the boot changed (a reboot can't rescue it); B5 reported as scanned |
| B1/B2 by invocation, independent of the boot | §9.2 | `current`, `B1 = B2` | same-boot cases; one reboot case (`!Established` only) | U2 |
| changed boot ID → B3, B4 | §9.2 | `case rebooted` | U reboot block; V BOOT1 | U3 with contradicting same-boot evidence |
| never B5 | §9.2; §15 | `Established` requires `B5Clean` | U ambiguous; V BOOT1 scan counts | U4 found/ambiguous/none |
| recovery row 2 UNCERTAIN; nothing resolved or released; admission blocked | §2 row 2; §9.4; §15 | `Recover` (restart flag) | V BOOT1 | U5; V1 (no `RESOLUTION`/`ROOTS_RELEASE*` before the resolve; admission) |
| resolve needs T1–T5 in the new boot | §9.3 | `Resolve` | U one case (`err != nil` only); V BOOT1/BOOT3 | U6 (each stage refuses on its own; a new attempt observes afresh) |

Note on U6: a refusal appends `RESOLVE_REFUSED` by design (§9.3; the
code's "RESOLVE_REFUSED with the observations, classification and roots
unchanged"), so "journal unchanged" is asserted as: exactly one
`RESOLVE_REFUSED` appended, every earlier record unchanged, no
`RESOLUTION` or release.

### Tests

`internal/hostexec/r9_reboot_test.go` (new; U1–U6, values in S8/C
criteria §1.3 "S8-R9 evidence"). `nix/tests/nixos/host-build.nix`,
`boot` segment, "S8-BOOT1": V1 assertions (b1/b2, invocations,
`established`, no reasons; before the explicit resolve no `RESOLUTION`,
`ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED` and admission blocked). Existing
tests and assertions unchanged.

### Mutation checks

Harness `/tmp/r9-mut/run.py` (unit; `go test ./internal/hostexec
-count=1`, default build) and `/tmp/r9-mut/vm-mr27.sh` (VM); each mutant
applied to one production file, restored, sha256 verified against the
baseline (`pathb.go` `291049193a2f`, `recover.go` `e5d0b08a946b`,
`resolve.go` `e4f8728f477e`). All exit 1; logs `/tmp/r9-mut/MR*.log`,
`vm-MR27.log`.

| Mutant | Caught by (unit) | VM |
|---|---|---|
| MR24 a reboot forces B5 clean (`pathb.go`) | U4 "established without a clean B5" (found, ambiguous, none); U5 `PATH_B` b5/established; U6 "not refused"; existing `TestEvaluatePathB` reboot/ambiguous and `resolve_test` "resolved by a reboot" | — |
| MR25 a changed boot ID bypasses the fail-closed check | U1 "established something" (every case with a reboot); existing `TestEvaluatePathB` (GATE boot ID / current boot ID missing) | — |
| MR26 B1 = `rebooted ‖ …` | U2 "B1/B2 from the boot change" (3 cases); existing reboot-without-invocation case | — |
| MR27 restart flag dropped when rebooted (`recover.go`) | U5 "evidence restart flag not set"; U6 classification `UNCERTAIN evidence-incomplete` | **caught by BOOT1** at `u["state"] == "UNCERTAIN" and u["outcome"] == "controller-restart"`: the build became UNCERTAIN `evidence-incomplete` (row 1); executed (23 derivations), BOOT2 passed before it |
| MR28 `Resolve` ignores T2–T4 when rebooted (`resolve.go`) | U6 "B5 clean, T2–T4 window not held → refused": "not refused" | — |
| MR29 the reboot override for B3 removed | U3, U2, U4, U5 (B3 false: "own cgroup has [7 4242]"), U6 refusals name B3; existing `TestEvaluatePathB` "reboot with B5 clean" | **unit only**: after a real reboot the cgroup is {self}, so a VM can't distinguish it |

MR28 targets the window (T2–T4); T5 is a separate stage, covered by U6
"T5 not answered → refused" (positive) but not mutated.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `nix develop -c go test ./internal/hostexec -count=1 -run TestR9 -v` (before the mutants) | 0 | executed; U1–U6 passed |
| mutation checks MR24–MR29 | 1 each | executed; restored, checksums OK |
| VM control MR27, `nixos-host-boot` | 1 | executed; BOOT1 failed as above |
| `go clean -testcache && make fmt-check lint test test-race` (restored) | 0 | executed; 68 package runs (default, `faultinject`, `-race`, `-race faultinject`), none cached; lint 0 issues. A first attempt failed `fmt-check` (import order in the new file only); `gofmt -w`, then rerun |
| `make nix-check-novm` | 0 | executed |
| `nix build --print-build-logs --no-link .#checks.x86_64-linux.nixos-host-boot` (restored, after every control) | 0 | executed (its `vm-test-run` derivation built); 12 subtests, none failed, incl. S8-BOOT1 with V1, BOOT3 (a)/(b) |
| `… nixos-host-exec` | 0 | executed; 15 subtests, none failed |
| `… nixos-host-build` | 0 | executed; 43 subtests, none failed |
| `… nixos-host-build-prod` | 0 | executed; 11 subtests, none failed. (A first invocation named a nonexistent attribute `nixos-host-prod`: evaluation error, nothing built or tested; not counted) |

The four VM runs ran one at a time, each after verifying the production
and test checksums. These docs were edited after them; the repository
(docs included) is part of each test system, so the edit changes the VM
derivations (not the code or tests). The four suites were therefore run
again on the final tree after this edit, with no tracked change after it;
those results are in the R9 increment report, not here.

Limitations: VM hard stops and reboots, not physical power loss or
hardware. MR29 is unit-only evidence. A non-clean B5 after a real reboot
is unit evidence only (U4–U6); the VM shows B5 scanned and clean.
Mutation checks ran in the default build only (the R9 tests have no
`faultinject` dependency); the full suite ran in both.

## S8-R10: resolve interrupted (graceful shutdown, hard kill)

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work, incl. S8-R5–R9, preserved). Scope: S8-R10-a and S8-R10-b only. One
production-file change, approved (owner decision, option 1): the
test-only fault point `resolve-after-evidence-file`
(`hostexec.FaultResolveAfterEvidenceFile`, `resolve.go`), a
`faultpoint.Hit` right after `writeImmutable` returns (the evidence file
written, its temporary file fsynced, renamed, the directory fsynced) and
before the `RESOLUTION` append; `faultpoint.Hit` is a no-op without the
`faultinject` tag (production builds), and no ordering or durability
changed. No product defect found. Q4 open at the time (since decided: not
credited); BOOT3 not credited.

### Traceability

| Requirement | Authority | Implementation | Evidence before | Added |
|---|---|---|---|---|
| a: `RESOLVE_INTERRUPTED{stage, observed}`, no `RESOLUTION` | §1.2 R10-a; §9.3 | `Resolve`'s `interrupted()` | U `TestResolveInterrupted`; V D6 (executed, not recorded) | recorded; MR30 |
| a: roots kept, admission blocked until `RESOLUTION`, `ROOTS_RELEASED` | §1.2; §9.4 | hostroots replay/recovery, D10 | U `TestResolveShutdown`, `TestAdmissionWithRoots`; V D6 | V-a: the restart adds no record (at most `record-regenerated`), no release |
| b: no record of a killed attempt | R10-b | SIGKILL: no shutdown path | U torn append only | V-b1, V-b2; U `TestResolveEvidenceFaultPoint` |
| b: nothing settled at restart | R10-b; §9.3 | recovery acts on `RESOLUTION` only | U interrupted records | U `TestRecoverKilledResolveLeftovers`; V-b1, V-b2 |
| b: next attempt after the recorded ones | R10-b | `attempts + 1` | U `TestResolveAttempts` | V-b1 (attempt 2 after 1 recorded) |
| b: uncommitted file kept, never read | R10-b; §9.3 | `freeNumber`, immutable write; nothing reads `resolution/` | U planted files | U real leftover (fault point, child process); V-b2 real leftover; restart and retry |

### Tests

- `internal/hostexec/r10_resolve_fault_inject_test.go` (faultinject):
  `TestResolveEvidenceFaultPoint` with its child `TestResolveFaultHelper`.
- `internal/hostexec/r10_resolve_fault_test.go` (default build):
  `TestResolveEvidenceFaultPointInert`.
- `internal/buildctl/r10_test.go`: `TestRecoverKilledResolveLeftovers`.
- `nix/tests/nixos/host-build.nix`: D6 shutdown subtest, V-a assertions
  after its restart; new subtests "S8-R10-b (V-b1)" and "S8-R10-b (V-b2)"
  after D6 (helpers `r10_*`). Values: S8/C criteria §1.3 "S8-R10 evidence".

A first version of the inject test filtered records with the prefix
`RESOLVE`, which misses `RESOLUTION`; corrected before any result was
counted.

### Mutation checks

Unit harness `/tmp/r10-mut/run.py` (`go test` of hostexec, buildctl,
hostroots; hostexec and buildctl also with `faultinject`); each mutant
restored, sha256 verified (`resolve.go` `547e751e6c08` (with the fault point); `hostroots/recover.go` `b857c75b1686`). VM
controls: the same harness, `nix build …nixos-host-build` (executed: the
`vm-test-run` derivation built each time; the harness's own `EXIT` line
is the trailing `echo`'s, so each control is judged by the driver's
failing assertion and `error: Cannot build …vm-test-run…`).

| Mutant | Unit | VM control (`nixos-host-build`) |
|---|---|---|
| MR30 `interrupted()` journals `RESOLVE_REFUSED` | caught: `TestResolveInterrupted` (resolve_d6_test.go:119, the record type, every stage), `TestResolveAttempts`. **Not** `TestResolveShutdown`: buildctl's tests use a test executor that journals `RESOLVE_INTERRUPTED` itself | **caught by D6** at `== ["RESOLVE_INTERRUPTED"]` (got `RESOLVE_REFUSED`, attempt 1); 8 subtests passed before |
| MR31 hostroots replay reads `RESOLVE_INTERRUPTED` as a resolution | caught: `TestAdmissionWithRoots` (admission open; roots released after `RESOLVE_INTERRUPTED`), `TestResolveShutdown` (a root released) | **caught by D6 (V-a)**: the restart added `ROOTS_RELEASE_INTENT` |
| MR32 recovery releases every unresolved UNCERTAIN build's roots | caught: `TestAdmissionWithRoots`, **`TestRecoverKilledResolveLeftovers`** ("restart 1 appended [ROOTS_RELEASE_INTENT ROOTS_RELEASED RECOVERY]"), `TestResolveShutdown`, `TestRS`, others | not run as is: an earlier subtest ("controller killed during realization") would catch it before D6/V-b1; see MR32b |
| MR32b recovery releases roots when the journal has a `RESOLVE_INTERRUPTED` | caught: `TestAdmissionWithRoots`, `TestResolveShutdown` | **caught by D6 (V-a)**: the restart added `ROOTS_RELEASE_INTENT` |
| MR33 `freeNumber` always 1 | caught: `TestResolveStoppedAttemptLeftovers`, `TestResolveEvidenceFaultPoint` (retry). It does not overwrite: `writeImmutable` refuses an existing file, so every retry after a leftover fails ("already exists: snapshots are immutable") and the build can never be resolved | **caught by V-b2**: the retry refused with that error; 12 subtests passed before (V-b1 incl.) |
| MR34 attempt = `v.attempts` | caught: `TestResolveAttempts`, `TestResolveInterrupted` (attempt 0), `TestResolveInterruptedNotPersisted`, `TestResolveEvidenceFaultPoint`, `TestR9ResolveAfterReboot` | **caught by V-b1** at `[("RESOLVE_INTERRUPTED", 1)]` (got attempt 0); D6 passes under it (its assertions are relative) |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `go test` of the new tests (both builds) | 0 | executed |
| `nix build …nixos-host-build`, run 1 (before the mutants) | 0 | executed; 45 subtests (43 + V-b1, V-b2), none failed |
| unit mutants MR30–MR34, MR32b | 1 each | executed; restored, checksums OK |
| VM controls MR30, MR31, MR32b, MR34, MR33 | failed (see above) | executed |
| `go clean -testcache && make fmt-check lint test test-race` (restored) | 0 | executed; 68 package runs, none cached; lint 0 issues |
| `make nix-check-novm` | 0 | executed |
| `nixos-host-build` (restored) | 0 | **from the store, not counted** (byte-identical to run 1's tree) |
| `nix build --rebuild …nixos-host-build` (restored) | 0 | executed (forced); 45 subtests, none failed |
| `nixos-host-boot`, `nixos-host-exec`, `nixos-host-build-prod` (restored) | 0 | executed; 12, 15, 11 subtests, none failed |

These docs were edited after those runs; the repository is part of each
test system, so the four suites were run again on the final tree after
this edit, with no tracked change after it; those results are in the R10
increment report, not here.

Limitations: process kills and graceful stops in one boot; not power loss
or hardware. The graceful VM case interrupts the `window` stage only (the
other stages are unit evidence). MR32 (unconditional) has no VM control of
its own (MR32b stands for it at D6). R11 is not claimed.

## S8-R11: `RESOLUTION` without `ROOTS_RELEASED` (startup completion, admission)

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work, incl. S8-R5–R10, preserved). Scope: S8-R11 only. **No production
change and no new fault point**: `hostroots/recover.go`, `roots.go` and
`hostbuild/admission.go` are identical to HEAD (sha256 `b857c75b1686`,
`d2a8ea5c0cbf`, `082833a0820e`). The existing fault points
`resolve-after-resolution`, `release-after-intent` and
`release-before-released` express every boundary. No product defect
found. Q4 open at the time (since decided: not credited); R1–R10
unchanged.

### Traceability

| Requirement | Authority | Implementation | Evidence before | Added |
|---|---|---|---|---|
| the release completes at startup after `RESOLUTION` (no intent) | §1.2 R11; §9.3; N44 | `hostroots.Manager.Recover` step 4 (UNCERTAIN, `RESOLUTION`, no `ROOTS_RELEASED` → `Release`), run by `buildctl.Manager.Recover` before the listener (`controller/run.go`) | U N44 (hostroots only), `TestReleaseNoopAndResolution` (no admission-open check) | U R11 (A); V-11a |
| an interrupted release completes without a second intent | §9.3; §11.4 | step 2 (pending intent → `Release` reuses its links) | U N44 (hostroots only) | U R11 (B, C); V-11a (paused inside recovery's release), V-11b |
| admission opens only after `ROOTS_RELEASED` | §9.4 | `BuildStatus` (journal only: `RootsReleased` only for a `ROOTS_RELEASED` after `RESOLUTION`) → `Admit` condition 2 | U N44, `TestReleaseNoopAndResolution` | U R11 (blocked in A, B, C; open after); V-11a (a request held during recovery answered `open` after `ROOTS_RELEASED`) |
| a foreign link is never removed and keeps admission blocked | N38 | `removeOwnLinkAny` → `errNotOurs`; `RECOVERY release-incomplete` | U and `host-roots` N44 foreign case | U `TestR11ForeignLinkKeepsBlocked` (through buildctl) |
| idempotent after completion | §11.5 | every step re-derived from the journal | U N44 (types only) | U and V: second restart, journal byte-identical |

### Tests

- `internal/buildctl/r11_test.go` (new): `TestR11StartupCompletesResolutionRelease`
  (A after `RESOLUTION`; B after `ROOTS_RELEASE_INTENT`; C after the
  unlinks — states built at the journal level; the real process kills are
  the VM's), `TestR11ForeignLinkKeepsBlocked`. Real `buildctl.Manager`
  (`Recover`, `Admission`, `Show`) and `hostroots.Manager`; fake Nix.
- `nix/tests/nixos/host-build.nix`: subtests "S8-R11 (V-11a)" and "S8-R11
  (V-11b)" after S8-R10-b (helpers `r11_*`). Values: S8/C criteria §1.3
  "S8-R11 evidence".

Test-harness corrections (each before any result was counted):
- run 1: the driver's lint rejected f-strings without placeholders (no VM
  ran; `/tmp/r11-run1-typecheck.log`);
- run 2: the held request's transient unit called `date` without a path
  (not on a `systemd-run` unit's PATH; exit 127), so its completion file
  was never written; V-11a had already reached its paused boundary and the
  request was held (`/tmp/r11-run2-harness-date.log`); fixed with
  coreutils' absolute path;
- after the first MR35 VM control (caught by the pause wait's 120 s
  timeout), the wait became a bounded loop failing with an explicit
  assertion (records, links, admission); MR35 was rerun with it;
- `golangci-lint` (staticcheck QF1001) rejected `!(a && b)` in the unit
  test; rewritten equivalently (`/tmp/r11-go-lintfail.log`).

### Mutation checks

Harness `/tmp/r11-mut/` (`mut.py`, `unit.sh`, `vm.sh`); each mutant
applied alone, restored, sha256 verified against `prod.sha`. Unit: `go
test -run 'TestR11|TestN44|TestReleaseNoopAndResolution'` of buildctl and
hostroots. VM controls: `nix build …nixos-host-build` with the **real
exit status** recorded (`NIX_BUILD_EXIT`; no trailing command).

| Mutant | Unit | VM control (`nixos-host-build`) |
|---|---|---|
| MR35 step 4's resolution branch disabled (`recover.go`) | caught: R11 (A) "the restart added [], want [ROOTS_RELEASE_INTENT ROOTS_RELEASED]"; `TestReleaseNoopAndResolution`; N44 "crash after RESOLUTION", foreign case | **caught by V-11a** (exit 1): "startup recovery never reached its release of the resolved build: records since the kill ['RECOVERY'], links present […], admission blocked resolution-release-pending" (first control: the same boundary, caught by the pause wait's timeout; kept as `vm-MR35-timeout.log`) |
| MR36 admission opens on `RESOLUTION` alone (`admission.go`) | caught: R11 (A, B, C) "before the restart: admission {State:open}", foreign; `TestReleaseNoopAndResolution`; N44 | unit only: the API isn't served in that state |
| MR37 replay treats the intent after `RESOLUTION` as released (`recover.go`) | caught: R11 (B, C) "before the restart: admission {State:open}", foreign; N44 "crash after all unlinks", foreign case | unit only |
| MR38 an absent owned link treated as not ours (`roots.go`) | caught: R11 (C) "the restart added [RECOVERY ROOTS_RELEASED], want [ROOTS_RELEASED]" (step 2's release kept it; step 4's second release passed only because the empty directory had been removed). **Not** caught by the hostroots N44 tests (they don't assert the records). The foreign-link test passes under it (that side unchanged) | **caught by V-11b** (exit 1): the restart added `RECOVERY{release-incomplete, preserved […]}`, `ROOTS_RELEASED`, `RECOVERY` instead of `ROOTS_RELEASED`; V-11a passed under it |

Not counted: step 2 removed is equivalent for resolved builds (step 4
completes the pending intent), as MB2b found for retention.

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `go test -run TestR11 ./internal/buildctl/` | 0 | executed |
| `nix build …nixos-host-build`, run 3 (before the mutants) | 0 | executed; 47 subtests (45 + V-11a, V-11b), none failed |
| unit mutants MR35–MR38 | 1 each | executed; restored, checksums OK |
| VM controls MR35 (twice), MR38 | 1 each | executed (see above); restored, checksums OK |
| `go clean -testcache && make fmt-check lint test test-race` (restored) | 0 | executed; 68 package runs, none cached (incl. the `faultinject` runs); lint 0 issues |
| `make nix-check-novm` | 0 | executed |
| `nixos-host-build`, `-boot`, `-exec`, `-build-prod`, `-roots` (restored) | 0 each | executed; 47, 12, 15, 11, 30 subtests, none failed |

These docs were edited after those runs; the repository is part of each
test system, so the five suites are run again on the final tree; those
results are in the R11 increment report.

Limitations: process kills and a SIGSTOP pause in one boot; not power
loss or hardware. Admission can't be read through the API while the
controller is down; V-11a shows a held request is not answered before
`ROOTS_RELEASED`, and the unit states show admission blocked in every
intermediate state. **O1** (follow-up, not fixed at the time): with a foreign link
after `RESOLUTION`, every startup appends `RECOVERY release-incomplete`
(twice after the first: steps 2 and 4) — S8/C criteria §8. (Since fixed:
section "O1: foreign-link release idempotence" below.)

## S8-R12: `recover-root` interrupted (startup settlement, accounting)

Branch `m3/host-build`, HEAD `3dd0279` (unchanged; earlier uncommitted
work, incl. S8-R5–R11, preserved). Scope: S8-R12 only. **No production
change and no new fault point**: `hostroots/output.go`, `recover.go` and
`buildctl/ops.go` are identical to HEAD (sha256 `86e7bbcb77e5`,
`b857c75b1686`, `9285f81230bd`; all of `internal/hostroots/*.go`,
`buildctl/ops.go` and `hostbuild/admission.go` in
`/tmp/r12-mut/prod.sha`). The existing fault points
`recover-root-after-intent` and `recover-root-after-verify` express both
boundaries. No product defect found. BOOT4 not credited; Q4 open at the
time (since decided: not credited), not needed by R12; hostroots recovery semantics unchanged; O1 not touched;
R1–R11 unchanged.

### Traceability

| Requirement | Authority | Implementation | Evidence before | Added |
|---|---|---|---|---|
| recovery may recreate the build root | §1.2 R12; §11.6 | `buildctl.Manager.RecoverRoot` (eligibility) → `hostroots.Manager.RecoverRoot` (intent, `registerAndVerify`, attestation, `ROOT_RECOVERED`) | U `TestRecoverRoot*` | V-12a retry (real CLI, after a refused settlement) |
| no unaccounted-for link | §1.2 R12 | links only via `registerAndVerify`; settlement never leaves an unverified link reported | U `accounted` (fake store) | U `accountedCreated` (strict); V `r12_accounted` (journal `created` ↔ links ↔ `nix-store --gc --print-roots`), at every step |
| reported recovered only after it verified and `ROOT_RECOVERED` was journaled | §1.2 R12; §12.4 | `ROOT_RECOVERED` appended after `recover-root-after-verify`, then `Changed` returned | U `TestRecoverRootJournalFailure` | V-12a retry: reply held while paused before the record; record `at` < reply time; kills: no success message |
| an unsettled intent settled exactly once at startup | §12.4 step 4b | `settleRecoverRoot` (V → `ROOT_RECOVERED{settledAtStartup}`, else `ROOT_RECOVERY_REFUSED`); replay clears the intent on either (`recover.go`) | U `TestRecoverRootKilledAfterIntent` | U R12 (A, B); V-12a, V-12b: one settling record, first, after the kill; second restart byte-identical |

### Tests

- `internal/buildctl/r12_test.go` (new): `TestR12StartupSettlesRecoverRootOnce`
  (A: the registration hook ends the goroutine after the intent; B: the
  attestation hook ends it after the registration and verification).
  Helpers `accountedCreated` (strict: every link and live automatic entry
  is a `created` root), `autoEntry`, `r12Restart`, `r12Count`.
- `nix/tests/nixos/host-build.nix`: subtests "S8-R12 (V-12a)" and "S8-R12
  (V-12b)" (non-production, non-boot block; helpers `r12_*`). Values: S8/C
  criteria §1.3 "S8-R12 evidence".

Test-harness corrections (each before any result was counted):
- run 1 (`/tmp/r12-run1-b2released-vacuousgc.log`, exit 1): the pinned
  Nix quotes the link in `--gc --print-roots` output (`"<link>" ->
  <path>`), so the GC-root parse matched nothing and the GC side of
  `accounted` was vacuous; fixed with a quote-aware parser plus a
  non-vacuity condition (every link must have its GC root). V-12b chose a
  no-op build whose output root retention had already released; it now
  uses the retained no-op build;
- MR40's first mutant (`false && err == nil`) made the refusal path
  dereference a nil error (a panic, `unit-MR40-invalid-panic.log`); not
  counted; the mutant was corrected so V returns an error, then rerun;
- MR39's first VM control (`vm-MR39-inconclusive-r11b-race.log`, exit 1)
  failed before R12 ran, in R11's V-11b: the controller's startup sync
  started its evaluation (a nix-daemon client) just after
  `controller_quiet()` passed; the resolve correctly refused
  (`409 not-established`), the fault point was never hit, and
  `r10_killed`'s wait timed out. Unrelated to MR39; not counted; the
  control was rerun. This is a timing window in the accepted V-11b
  harness (it did not recur in the later runs); not changed here.

### Mutation checks

Harness `/tmp/r12-mut/` (`mut.py`, `unit.sh`, `vm.sh`); each mutant
applied alone, restored, sha256 verified against `prod.sha`. Unit: `go
test -run 'TestR12|TestRecoverRoot'` of buildctl and hostroots. VM
controls: `nix build …nixos-host-build`, real exit status recorded.

| Mutant | Unit | VM control (`nixos-host-build`) |
|---|---|---|
| MR39 startup settles as recovered without V (`output.go`) | caught: R12 (A) "settlement ROOT_RECOVERED"; `TestRecoverRootKilledAfterIntent`; hostroots `TestRecoverRoot` | **caught by V-12a** (exit 1): the restart added `ROOT_RECOVERED{settledAtStartup}` then `ROOT_MISSING` for the absent link, not `ROOT_RECOVERY_REFUSED` (second control; the first inconclusive, above) |
| MR40 startup ignores V and refuses (`output.go`) | caught: R12 (B) "settlement ROOT_RECOVERY_REFUSED … MUTATION MR40"; `TestRecoverRootJournalFailure/after_the_registration`; `TestRecoverRoot` | **caught by V-12b** (exit 1): settlement `ROOT_RECOVERY_REFUSED` for a verifying link |
| MR41 replay doesn't clear the intent on `ROOT_RECOVERY_REFUSED` (`recover.go`) | caught: R12 (A) "the second restart changed the journal"; `TestRecoverRootNixFailure`; `TestRecoverRoot` | **caught by V-12a** (exit 1): "the second restart changed the journal", a second `ROOT_RECOVERY_REFUSED` |
| MR42 `ROOT_RECOVERED` journaled before the registration and verification (`output.go`) | caught: R12 (A, B) "at the boundary: [RECOVERY ROOT_RECOVERED]"; several `TestRecoverRoot*` | **caught by V-12a** (exit 1): at the kill, `ROOT_RECOVERED` after the intent |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `go test -run 'TestR12\|TestRecoverRoot'` (buildctl, hostroots) | 0 | executed |
| `nix build …nixos-host-build`, run 2 (before the mutants) | 0 | executed; 49 subtests (47 + V-12a, V-12b), none failed |
| unit mutants MR39–MR42 (MR40 rerun) | 1 each | executed; restored, checksums OK |
| VM controls MR39 (second), MR40, MR41, MR42 | 1 each | executed (see above); restored, checksums OK |
| `go clean -testcache && make fmt-check lint test test-race` (restored) | 0 | executed; 68 package runs, none cached (incl. the `faultinject` runs) |
| `make nix-check-novm` | 0 | executed |
| `nixos-host-boot`, `-exec`, `-build-prod`, `-roots` (restored) | 0 each | executed; 12, 15, 11, 30 subtests, none failed |
| `nixos-host-build` (restored) | 0 | first attempt reused from the store (sources identical to run 2; not counted, `/tmp/r12-pos-nixos-host-build-CACHED.log`); rerun with `--rebuild`: executed, 49 subtests, none failed |

These docs were edited after those runs; the five suites are run again on
the final tree; those results are in the R12 increment report.

Limitations: process kills and a SIGSTOP pause in one boot; not power
loss or hardware; BOOT4's machine reboots not credited. While the
controller is down nothing is asserted through the API; the client's
failure at a kill is the dropped connection. Admission is recorded, not
asserted (not an R12 condition).

## S8-R11 V-11b reliability campaign (startup barrier, controls, ten runs)

Scope: harness-only. V-11b's earlier timing window (R12, MR39's first
control: the startup sync's evaluation began just after the quiet check)
is closed in the test harness. No production change in this increment.
The accepted GitOps cancellation and lock-recovery fix (ARCHITECTURE.md;
`docs/administration/gitops.md`) is a prerequisite. An earlier ten-run
campaign had runs 01 and 07 fail on a stale `HEAD.lock` left by a
SIGKILLed git; that campaign is not counted (logs in `/tmp/v11b-fix/`).
R11's pass, the S8 inventory and R12 are unchanged.

**Startup barrier** (`host-build.nix`, `startup_synced` and
`startup_barrier`), for every fresh controller instance in V-11b and its
controls:
1. record the `MainPID`;
2. poll `GET /api/v1/config` until `lastSync` is set. `lastSync` is
   in-memory, set by `syncLocked` after the fetch and evaluation, and the
   API is served before the first sync. It must not be earlier than the
   unit's start;
3. check the PID is unchanged;
4. `controller_quiet()`;
5. check the PID is unchanged again;
6. only then the V-11b operation.

Any failure, or a PID change, is an assertion failure, i.e. a setup
failure.

Harness additions in this increment, all additive (no existing assertion
removed or weakened):
- step 5 of the barrier;
- V-11b asserts the build's links are GC roots before the resolve, none
  after the kill, and none after the restart;
- V-11b asserts admission `blocked` by that build before the resolve, so
  before `ROOTS_RELEASED`;
- `r11_gc_rooted` moved, unchanged, ahead of V-11a.

**Control A** ("S8-R11 (V-11b control A)", the held evaluation). Setup: a
genuine `strata config sync` through the API. Its socket-activated
evaluation-service process is `SIGSTOP`ped, and its unit names the
controller's PID, so the evaluator holds the Nix gate shared.

While it is held, for 10 s, the resolve that has just been accepted:
- appends no record at all (no `RESOLUTION`, no `ROOTS_RELEASED`);
- hits no fault point (`r10_restarts` unchanged);
- leaves the links and GC roots unchanged;
- leaves the request unanswered, with the same `MainPID`.

This is a Nix-gate wait, not a refusal. After `SIGCONT`, the resolve's
window (its first observation) starts after the release, and the resolve
reaches `release-before-released`. The restart then adds
`ROOTS_RELEASED`, no GC root remains, and admission is `open`.

**Control B** ("S8-R11 (V-11b control B)", the B3 refusal). Setup: an
extra process is placed in the controller's own cgroup. The resolve is
answered `409 not-established`, and its single condition is
`T1 (Path B): B3: own cgroup has [<main> <extra>]`, equal to the body's
`conditions`.

The only record appended is the refusal's own audit record,
`RESOLVE_REFUSED`, with the next attempt number. Otherwise:
- no `RESOLUTION` and no `ROOTS_*`;
- no fault point;
- links and GC roots unchanged;
- the controller alive with the same PID;
- admission blocked.

Cleanup: the extra process is killed, then a restart and the barrier.
The same build then resolves (`200`), the roots are released and
admission opens.

### Ten-run campaign

Driver `/tmp/v11b-c2/campaign.sh`. Each run is `nix build` of
`nixos-host-build` (drv `k6q0mxrg…`), as a separate VM boot. Run 01 was a
first build; runs 02–10 used `--rebuild`, so all were executed. The real
exit status was recorded each time. Logs: `/tmp/v11b-c2/runNN.log`.

| Run | Exit | Subtests (failed) | V-11b barrier: `lastSync`, PID | Admission before | At the kill | Restart added | Control A held, released | Control B |
|---|---|---|---|---|---|---|---|---|
| 01 | 0 | 51 (0) | 15:14:46Z, 10412 | blocked (this build) | `RESOLUTION, ROOTS_RELEASE_INTENT`, links absent | `ROOTS_RELEASED` (+ `RECOVERY`) | no record; window after `SIGCONT` | 409 B3 [13323 13528]; then 200 |
| 02 | 0 | 51 (0) | 15:22:52Z, 10374 | blocked | same | same | same | 409 B3 [13307 13514]; then 200 |
| 03 | 0 | 51 (0) | 15:31:02Z, 10432 | blocked | same | same | same | 409 B3 [13367 13573]; then 200 |
| 04 | 0 | 51 (0) | 15:39:08Z, 10412 | blocked | same | same | same | 409 B3 [13355 13560]; then 200 |
| 05 | 0 | 51 (0) | 15:47:11Z, 10409 | blocked | same | same | same | 409 B3 [13343 13549]; then 200 |
| 06 | 0 | 51 (0) | 15:55:19Z, 10381 | blocked | same | same | same | 409 B3 [13312 13518]; then 200 |
| 07 | 0 | 51 (0) | 16:03:25Z, 10428 | blocked | same | same | same | 409 B3 [13337 13544]; then 200 |
| 08 | 0 | 51 (0) | 16:11:31Z, 10410 | blocked | same | same | same | 409 B3 [13352 13558]; then 200 |
| 09 | 0 | 51 (0) | 16:19:43Z, 10404 | blocked | same | same | same | 409 B3 [13335 13542]; then 200 |
| 10 | 0 | 51 (0) | 16:27:51Z, 10407 | blocked | same | same | same | 409 B3 [13332 13539]; then 200 |

Asserted in every run:
- the fault point `release-before-released` was hit, with a hard kill
  (`r10_killed`);
- one `ROOTS_RELEASE_INTENT`;
- links and GC roots absent after the kill and after the restart;
- `ROOTS_RELEASED` with the same links, written after the kill, and the
  only settling record (`RECOVERY` is not a settling record);
- admission `open` afterwards;
- a second restart leaves the journal byte-identical;
- no other build's journal changed.

All ten passed consecutively. None was retried, cached or excluded.

### Mutation controls (VM)

Harness `/tmp/v11b-c2/mut/`, a copy of the R11 harness with the same
mutants and `prod.sha`. Each mutant was applied alone and restored, and
the sha256 was verified (`RESTORED_SHA_OK`).

| Mutant | Exit | Caught by |
|---|---|---|
| MR35 (`recover.go`, step 4 disabled) | 1 | V-11a: "startup recovery never reached its release of the resolved build: records since the kill ['RECOVERY'] …, admission blocked resolution-release-pending" |
| MR38 (`roots.go`, absent owned link treated as not ours) | 1 | V-11b's settling assertion: the restart added `RECOVERY{release-incomplete, preserved […]}`, `ROOTS_RELEASED`, `RECOVERY`; V-11a passed under it |

### Regressions (after the controls, restored sources)

| Check | Exit | Executed or from the store |
|---|---|---|
| `nixos-host-build` | 0 | executed (`--rebuild`); 51 subtests, none failed |
| `nixos-host-boot` | 0 | executed; 12 subtests |
| `nixos-host-exec` | 0 | executed; 15 subtests |
| `nixos-host-build-prod` | 0 | executed; 11 subtests |
| `nixos-host-roots` | 0 | executed; 30 subtests |
| `nixos-gitops` | 0 | executed; 22 subtests |

Logs: `/tmp/v11b-c2/regr-*.log`. This section was written after those
runs.

Limitations: process kills and `SIGSTOP` in one boot, in a VM; not power
loss or hardware. S8 is not complete: R2/G1 (Q5), Q4, O1 and S5 remain
open. Inventory unchanged at 21/42 (R11 was already counted). (At the
time of this campaign; Q5 and Q4 have since been resolved: sections
"Q5" and "Q4: owner decision" below; O1 has since been fixed: section
"O1: foreign-link release idempotence" below.)

## Q5: S8-R2 and S8-G1 acceptance (the post-`FINAL_CHECK` daemon checks)

Branch `m3/host-build`, HEAD `3dd0279` (unchanged); nothing staged. Scope:
the wording of R2's Nix-non-execution evidence (owner question Q5) and
the R2/G1 test. No production code changed. Test-only change:
`nix/tests/nixos/host-build.nix`, all additions in the pre-GATE section
and the observer's positive control.

### Execution path after `FINAL_CHECK` (source and the audit)

`buildctl` writes `FINAL_CHECK`, then `STATE{→BUILDING}` (same callback),
then `hostexec.Realize`:

1. **Preconditions** (`executor.go`, `preconditions`):
   - plan and journal checks;
   - `ownInvocation`: `systemctl show strata-controller.service -p
     InvocationID --value`. Local, no daemon;
   - per frontier path F, `hostroots.Verify`:
     - `nix-store --check-validity F` (`opCheckValidity`: `isValidPath`
       only);
     - `nix-store --query --roots F` (`opQuery` qRoots: `computeFSClosure`
       and `findRoots`, no realisation, because neither `--force-realise`
       nor `-f` is given);
   - the verified client, cached `Runner.Client`: no exec;
   - the attestation (`nixattest.Check`):
     - `systemctl show nix-daemon.service …`;
     - its own `nixexec.Runner`'s guard 6 `nix --version` (local, no
       store opened);
     - `nix --extra-experimental-features nix-command store info --json
       --store daemon` (`CmdInfoStore`: connect, `getVersion`,
       `isTrustedClient`);
   - admission (journals only).

   Each is a direct child (`exec.Command`) of the controller, running the
   plan's verified client (`…-nix-2.35.6/bin/nix`; `nix-store` is a link
   to it). Pinned-Nix behaviour was read from the 2.35.6 source
   (`src/nix/nix-store/nix-store.cc`, `src/nix/store-info.cc`).
2. `ROOT_INTENT{build}`, journal only.
3. `StartRealization` takes the gate and starts the controller binary as
   `build-gate --client <nix-store> --top <drv> --link <link>`, a direct
   child blocked reading fd 3. It is not Nix.
4. `GATE` (PID, start ticks, boot ID, invocation), appended and fsynced.
5. `Release` writes the byte, and the gate process `execve`s `nix-store
   --realise <drv>!out --add-root <link> --option substitute false
   --option builders '' --log-format internal-json`, with argv[0]
   `nix-store`. The PID and start ticks are unchanged.
6. **`GATE_RELEASED` is journaled after the release.** It records the
   release; it is not a precondition of it.
7. Monitor, the client's exit, the post-exit attestation, the window,
   evidence and `TERMINAL`, all after `GATE` and outside R2.

**Attribution.** The controller unit has `User=strata-controller`, an
empty capability set, `NoNewPrivileges` and
`SystemCallArchitectures=native`. Every process it can start therefore
has its user and issues native syscalls only, so the audit rule (`-F
arch=b64 -S execve -S connect -F uid=<controller>`) sees all of them,
wherever they are in the process tree.

### Accepted wording

The proposed criterion was adopted with three corrections. The result
is the Q5 criterion in S8/C criteria §1.2, S8-R2, with the original
wording marked superseded.
1. "Only after durable `GATE` and `GATE_RELEASED` in the required order"
   was replaced by: only after `GATE` is durable, with `GATE_RELEASED`
   journaled after the release (step 6).
2. "Documented read-only daemon checks" is an exact list: argv and the
   verified client. A looser match (`--query …`) would admit `nix-store
   --query --force-realise`, which realises.
3. "Or equivalent realization operation" became an allowlist: every
   command and connection not listed is a violation. It also permits the
   local, non-connecting `nix --version` and `systemctl show`, which the
   path runs (step 1).

### Test change (R2/G1 only)

- `r2_q5` is called in every window at its stop, before the kill.
  - It classifies every successful `execve` by the controller's user
    since `FINAL_CHECK` (`r2_classify`: exact argv, audit `exe`, the
    helper's parent) and every daemon `connect()`. A connection must come
    from a permitted check (by the PID's last exec), run the verified
    executable, have the controller as parent, and be accepted.
  - It requires the exact multiset of connections: none in windows 1–2;
    per frontier path one validity and one roots check, plus one
    `store info`, in windows 3–4.
  - It requires the helper only in window 4.
  - It requires the unit's `cgroup.procs` to equal the controller (plus
    the helper).
  - The daemon's accepted controller-user PIDs since `FINAL_CHECK` must
    all have been audited, and none may be the helper's.
- `build_capable` (pinned-Nix flags, for failure messages only).
- The positive control additionally requires:
  - the client's Nix exec argv equals this plan's §5.5 command;
  - its `exe` is the verified client;
  - its exec happens at or after `GATE`, and its gate start at or before
    `GATE`;
  - its connections follow the exec;
  - `GATE` precedes `GATE_RELEASED`;
  - no other `nix-store` realisation by the controller's user from
    `FINAL_CHECK` to `TERMINAL`.
- Existing assertions are unchanged; the window summary gained a `q5`
  field.

Harness corrections, none counted:
- run 1: the driver lint rejected an unused variable
  (`/tmp/q5/run1-lint-FAILED.log`; no VM);
- run 2: windows 3–4 failed on `nix --version`, which the first
  allowlist had missed (step 1). It made no connection; added as
  `nix-version`, exec-only
  (`/tmp/q5/run2-FAILED-nix-version-not-allowlisted.log`);
- run 3: the windows passed; the positive control expected argv[0] to be
  the full path, but gateMain sets `nix-store`
  (`/tmp/q5/run3-FAILED-positive-argv0.log`).

### Controls

Harness `/tmp/q5/mut/` (`mut.py`, `vm.sh`). Each mutant applied alone,
built through the package's own `go test` (default build), restored, and
sha256 verified (`prod.sha`). Both fire only when `gate-after-start` is
configured.

| Mutant | Test | Exit | Caught by |
|---|---|---|---|
| NC1: `proc.Release()` before `GATE` (`executor.go`) | Q5 test | 1 | window 4's no-realise assertion: the gate process (ppid the controller) exec'd `nix-store --realise …hb-top-pregate.drv!out`, accepted by the daemon, no `GATE` |
| NC2: `sh -c '(nix-store -r <nix package>)'` (`realize.go`; the shell path concatenated because the source boundary test rejects a literal shell) | original test | **0** | not caught: a grandchild is not counted by the direct-child attribution, and `-r` was classified as a query |
| NC2 | Q5 test | 1 | `r2_q5`: `/bin/sh` exec not permitted; `nix-store -r` (build-capable, parent the shell) not permitted; its accepted daemon connection not permitted |

### Verification

| Command | Exit | Executed or from the store |
|---|---|---|
| `go test -count=1` hostexec, nixexec, buildctl, hostroots, hostbuild | 0 | executed |
| `go test -count=1 -tags faultinject` hostexec, nixexec, buildctl, hostroots, faultpoint | 0 | executed |
| `TestRealizePreconditions`, `TestGateNotDurableAborts`, `TestNixExecutionBoundary`, `TestGateModes`, `TestGateMainValidation` | 0 | executed (pass) |
| `nixos-host-build`, Q5 run 4 | 0 | executed; 51 subtests, none failed |
| VM controls NC2 (original test), NC1, NC2 (Q5 test) | 0, 1, 1 | executed; restored, checksums OK |
| `nixos-host-build` after the controls (`--rebuild`) | 0 | executed; 51 subtests |
| `nixos-host-exec`, `-build-prod`, `-boot` | 0 each | executed; 15, 11, 12 subtests |

These docs were written after those runs.

### Limits

- Attribution is by the controller's user, and covers processes the
  controller starts. A process placed into the unit's cgroup by root is
  not attributed; only one still alive at the stop is seen, via
  `cgroup.procs`.
- Audit times have millisecond resolution. A same-millisecond event
  counts as after `FINAL_CHECK`, and the client's exec as at `GATE` if
  in the same millisecond.
- The evaluation service runs as the same user in its own unit. None ran
  in the windows; one would fail the check (fail closed).
- Process kills in one boot in a VM; not power loss or hardware.
- **Observation, not changed:** the attestation reader's
  `nixattest.Host.StoreInfo` constructs its own `nixexec.Runner` with a
  fresh `Gate{}`, while its comment says "the shared nixGate". Outside
  Q5; reported for a separate decision.

## Q4: owner decision (documentation only)

The owner decided Q4 (S8/C criteria §5): **not credited.** BOOT3 (a) is
not credited toward S8-R10-b, and BOOT4 (a)/(b) are not credited toward
S8-R12. A reboot is not a same-boot process restart (§1.4).
- R10-b remains passed on its own same-boot process-kill evidence (V-b1,
  V-b2).
- R12 remains passed on its own (V-12a, V-12b).
- BOOT3 and BOOT4 remain passed for their own reboot criteria.

Q4 was an owner question, not an acceptance row: the S8 inventory stays
at 23/42. No code, test or evidence changed. The earlier "Q4 open"
statements in the R10, R11 and R12 sections and in the V-11b campaign are
kept as written at the time, each annotated.

## O1: foreign-link release idempotence

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: O1 only (S8/C criteria §8). Not an S8 row: the inventory stays at
23/42. R6, R11, R12, BOOT2, BOOT4, the GitOps fix and the Q4 decision are
unchanged.

### Defect (wider than recorded)

A release that can't remove a link because it isn't Strata's own (N38:
a foreign target or owner) keeps the link, writes no `ROOTS_RELEASED`
and journals `RECOVERY {decision: release-incomplete, preserved}`. That
is correct once. But every later attempt of the same pending release
appended another identical record:

- **Startup, resolved UNCERTAIN** (as recorded in §8): step 2 completes
  the pending `ROOTS_RELEASE_INTENT`, then step 4 calls `Release` again
  for the same resolution: two records per startup after the first.
- **Startup, FAILED and SUCCEEDED**: the same through step 4's
  terminal-state release (input, and for FAILED build and output roots).
- **Retention** (`buildctl` `retention()`, after each SUCCEEDED build):
  an old SUCCEEDED build whose build or output link is foreign still
  reports that root "created", so every pass re-released it.
- Unresolved UNCERTAIN builds never release; they were not affected.

Shown before the fix with a throwaway overlay test (`go test -overlay`,
tree untouched): restart 1 added `ROOTS_RELEASE_INTENT RECOVERY
ROOT_MISMATCH`; each later restart added `RECOVERY RECOVERY`.

### Fix

`internal/hostroots/roots.go` (sha256 `389483121e69`) and `recover.go`
(`f075838490f7`):

- Replay tracks, for the pending intent, the sorted `preserved` set of
  the latest `RECOVERY release-incomplete` after it (reset by
  `ROOTS_RELEASE_INTENT` and `ROOTS_RELEASED`).
- `Release`: if a retry of the same pending intent keeps exactly that
  set, nothing is appended (`ReleaseResult.Unchanged`). Otherwise an
  incomplete outcome is journaled as before: a different kept-link set
  (changed evidence) is still recorded. A complete retry still writes
  `ROOTS_RELEASED`.
- `Recover` step 4 is skipped for a build whose pending release step 2
  retried in this startup and left incomplete. One attempt per startup.
- Retention uses the same `Release` and gets the same guarantee.

The dedup state is derived from the durable journal on every replay;
there is no in-memory cache, so it holds across process restarts. The
journal format, record types and status readers are unchanged (a
duplicate record never changed the reported status).

### Tests

| Test | Covers |
|---|---|
| `hostroots` `TestO1ForeignLinkReleaseIdempotent` | resolved UNCERTAIN, FAILED, SUCCEEDED: the first recovery adds exactly `ROOTS_RELEASE_INTENT RECOVERY ROOT_MISMATCH`; recoveries 2–5 add nothing; foreign link (target, inode) unchanged; no `ROOTS_RELEASED`; admission blocked (UNCERTAIN) or open (FAILED, SUCCEEDED), as before; root `created`/`ROOT_MISMATCH`; one incomplete record. Unresolved UNCERTAIN: `ROOT_MISMATCH` only |
| `hostroots` `TestO1ChangedEvidenceRecorded` | FAILED, two foreign links: an unchanged retry adds nothing; one link restored → `RECOVERY{preserved: [a]}` (no second intent); unchanged again → nothing; both restored → `ROOTS_RELEASED`; then nothing |
| `hostroots` `TestO1StartupSingleRelease` | exactly one `Release` call per startup (test hook), no records after the first startup; three terminal states |
| `buildctl` `TestO1RetentionForeignLinkIdempotent` | retention with a foreign build link: the first pass adds `ROOTS_RELEASE_INTENT RECOVERY`; three further passes add nothing; link unchanged; no `ROOTS_RELEASED`; root `created` |
| `TestR11ForeignLinkKeepsBlocked` (extended) | one incomplete record per restart; restart 2 adds nothing; existing assertions kept |
| N44 foreign subtest (extended) | one incomplete record; a third recovery changes nothing; existing assertions kept |

### Mutations (one at a time; restored, checksum verified)

| Mutant | Caught by |
|---|---|
| MO1: dedup bypassed | `TestO1ForeignLinkReleaseIdempotent`, `TestO1StartupSingleRelease`, `TestO1RetentionForeignLinkIdempotent`, `TestO1ChangedEvidenceRecorded`, `TestR11ForeignLinkKeepsBlocked`, N44 |
| MO2: every incomplete retry suppressed | `TestO1ChangedEvidenceRecorded` (only) |
| MO3: a foreign link unlinked and counted released | foreign-link safety assertions ("foreign link changed", "admission reopened or ROOTS_RELEASED written") in O1, N44, R11, `TestReleaseIncomplete`, `TestN45ReleaseSyncs`, `TestRecordPrefixes` |
| MO4: step-4 skip removed | `TestO1StartupSingleRelease` (only; MO1 shows the journal stays bounded either way) |

Harness and logs: `/tmp/o1/mut/` (`final-MO*.log`, run on the final
source).

### Validation (final source)

| Suite | Result |
|---|---|
| `go clean -testcache && make fmt-check lint test test-race` | Executed, passed (0 cached) |
| `go test -count=1 -tags faultinject ./...`, `go vet -tags faultinject` | Executed, passed |
| `make nix-check-novm` | Executed, passed |
| package build from `path:` (includes the untracked `r11_test.go`; `.#` excludes it) | Executed, passed; `TestR11ForeignLinkKeepsBlocked`, `TestO1*` PASS |
| `nixos-host-build` | Executed (new derivation), passed; 0 `!!! Test` |
| `nixos-host-roots` | Executed, passed; N44 foreign case now `… ROOTS_RELEASE_INTENT RECOVERY ROOT_MISMATCH` after two recoveries (was `… RECOVERY ROOT_MISMATCH RECOVERY RECOVERY`) |
| `nixos-host-boot`, `nixos-host-exec`, `nixos-host-build-prod` | Executed, passed |

Logs: `/tmp/o1/`. These docs were written after those runs; they are
part of each test system's source, so later runs build new derivations.

### Evidence identity (owner decision, O1 follow-up)

Question: a kept foreign entry can change at the same path (symlink
target A→B, or symlink→regular file) without changing the kept set. Is
that changed evidence for `RECOVERY release-incomplete`?

Link identity in hostroots: entries are inspected without following
(`fstatat` with `AT_SYMLINK_NOFOLLOW`, `readlinkat`): existence, type,
owner, inode and, for symlinks, the target (`fs.go` `inspect`). Release
keeps an entry when `removeOwnLinkAny` fails: not Strata's own link
(foreign target or owner, any non-symlink type), or an open, inspect,
unlink or directory-fsync error. The `release-incomplete` payload has
only `decision` and `preserved` (the kept paths); no target, type or
error is recorded there. The observed content is journaled only in
`ROOT_MISMATCH.observed` (`describe`), written once per link per
observation type (`observe`; N39 asserts one). (Superseded wording: the
dedup is by the latest observation type per link, and a different type
in between resets it; see "O1-F: ROOT_MISMATCH observation history
(closed as designed)" below.)

Reproduced with throwaway overlay tests (`/tmp/o1t/`, tree untouched):

| Step | O1 source | HEAD (pre-O1) source |
|---|---|---|
| first recovery, X→A (foreign) | `ROOTS_RELEASE_INTENT RECOVERY ROOT_MISMATCH` | same |
| unchanged | nothing | `RECOVERY RECOVERY` (same payload) |
| X→B, same path | nothing | `RECOVERY RECOVERY` (same payload as unchanged) |
| X → regular file | nothing | `RECOVERY RECOVERY` (same payload) |
| X → Strata's own link | `ROOTS_RELEASED` | `ROOTS_RELEASED` |

Before O1 a target or type change was journaled identically to an
unchanged retry, so the journal never distinguished it through this
record; O1 drops only payload-identical duplicates. `ROOT_MISMATCH`
wasn't rewritten in either source.

**Decision (owner): target and type changes at a kept path are not
evidence of the `release-incomplete` outcome.** That outcome (keep the
entry, no `ROOTS_RELEASED`, admission and status unchanged) does not
depend on what the foreign entry is. The evidence identity stays: the
pending `ROOTS_RELEASE_INTENT` plus the sorted set of kept paths. No
production change; the journal format is unchanged. An inspection error
on a kept path is not compared as evidence either: it keeps the path, as
a foreign entry does, and the payload is the same.

`TestO1TargetChangeNotReleaseEvidence` (hostroots; resolved UNCERTAIN,
FAILED, SUCCEEDED; a new `Manager` over the reopened journal at each
recovery) pins it:
- the first outcome is recorded once;
- an unchanged retry, X→B, and X → regular file each append nothing;
- the entry is untouched (inode, target or content), with no
  `ROOTS_RELEASED`, admission unchanged, one `release-incomplete`, and
  one `ROOT_MISMATCH`;
- X becoming Strata's own link again writes `ROOTS_RELEASED` once, then
  nothing.

Mutants on the unchanged O1 source (`/tmp/o1t/mut-*.log`; restored,
checksum verified):
- MO1 (dedup disabled) fails at the unchanged step;
- MO3 (foreign entry removed) fails at the first recovery.

No target-identity mutant applies, because no target comparison exists.

Validation (newly executed): the focused `hostroots` and `buildctl`
tests, uncached, default and `faultinject`; `make fmt-check lint`. The
test is in the tracked `hostroots_test.go`, which is in the `.#` flake
source (verified). Everything else is inherited from O1 above (no
production change since).

**Follow-up, not fixed by O1 (O1-F):** `ROOT_MISMATCH.observed` is
journaled once per link per observation type, so after a foreign entry
changes, the journal keeps describing the first entry seen. That is
pre-O1 behaviour of `observe` at every call site, and N39 asserts it.
Changing it is a root-observation decision outside O1 (S8/C criteria
§8). (Superseded: O1-F is closed as designed, and the dedup
description above is inaccurate; see "O1-F: ROOT_MISMATCH observation
history (closed as designed)" below.)

### Limits

- Dedup compares the kept-link set only. A retry that keeps the same set
  for a different reason (a different foreign target) is not recorded
  again; the `ROOT_MISMATCH` observation still reports the current link.
  (Superseded: the `ROOT_MISMATCH` part was wrong; it keeps the first
  entry observed. See "Evidence identity" above and O1-F. More precisely:
  the entry at the first observation of the current run of
  `ROOT_MISMATCH` observations; see the O1-F section below.)
- One record per kept-link set per pending intent: a set that changes
  back and forth is recorded at each change.
- Unit and VM evidence in one boot; not power loss or hardware.
- Observation, not changed: in the verbose package build, the
  `hostcli` test fake `buildAPI` (unchanged since HEAD) logs a recovered
  `http: panic` (index −1 when a subtest's `states` is empty); the
  tests pass.

## O1-F: ROOT_MISMATCH observation history (closed as designed)

Owner decision: O1-F (S8/C criteria §8) is **closed as designed**, with
documentation-only changes. Branch `m3/host-build`, HEAD `3dd0279`
(uncommitted work preserved). Not an S8 row: the inventory stays at
23/42. O1 (fixed), the O1 evidence-identity decision, Q4 (decided: not
credited) and N39 are unchanged.

### Meaning of `observed`

`ROOT_MISMATCH.observed` records the filesystem evidence captured when
that observation is first written in the current run of `ROOT_MISMATCH`
observations for the link: `describe` of the entry, inspected without
following (`fstatat` with `AT_SYMLINK_NOFOLLOW`, `readlinkat`). It is
not intended to be a live description of the current entry. This is
consistent with the design: §11.5.1 step 4 says to journal
`ROOT_MISMATCH {link, observed}` and that "nothing is changed (the entry
is preserved as evidence)"; §11.5 RC7 expects the "same result at the
next startup".

### Deduplication semantics

- Replay keeps the **latest observation type** per link
  (`linkState.Observation`, set by `ROOT_MISSING`,
  `ROOT_TARGET_INVALID`, `ROOT_MISMATCH` and `ROOT_REREGISTERED`). The
  `observed` text is not replayed.
- `observe` does not write an observation of the same type as the
  link's latest one. A changed target or type that is still a mismatch
  is therefore not journaled again, even though its `observed` text
  would differ.
- A different observation type in between resets this. A foreign entry
  that disappears (`ROOT_MISSING`) and then reappears is journaled as a
  new `ROOT_MISMATCH` with its own `observed`.
- `ROOT_RECOVERED` (§11.6) clears the link's observation, so later
  observations start afresh.

The earlier wording, "once per link per observation type", is
inaccurate: it omits the reset. That wording is kept where it was
written, marked superseded.

### Consumer and safety analysis

- **Writers:** `checkCreated` (`recover.go`, created roots at every
  startup), `settleIntent` step 4 (intents without a result) and
  `CompleteBuildRoot` (`buildroot.go`, once in the build flow).
- **Decisions:** none reads the `observed` text.
  - Recovery and release (`checkCreated`, `settleIntent`,
    `removeOwnLinkAny`) inspect the live entry each time.
  - Admission and status come from execution and root-registration
    records.
  - The only decision that reads the replayed observation type is
    `ROOT_TARGET_INVALID` in `settleIntent`.
- **Reporting:** status (`RootReport.Observation`), the API
  (`rootReports[].observation`) and the CLI (`strata host show`, a
  ` [ROOT_MISMATCH]` suffix) show the observation type, never the text.
  No web consumer exists.
- **Raw journal:** keeps the historical evidence, with each record's
  time. It is read only on disk and by the test probes. `settleIntent`'s
  recovery note carries the live description, but `buildctl` discards
  the recovery report.
- **N39:** protects foreign-link preservation (guard 7 before every
  re-registration). The accepted VM subtest
  (`nixos-host-roots` "N39 regression") replaces the foreign entry
  (another target, then the right target owned by root) between
  recoveries and asserts `count("ROOT_MISMATCH") == 1` and no
  re-registration. The unit N39 test asserts one `ROOT_MISMATCH` across
  repeated recoveries; RC7 (VM) asserts one as well. Re-journaling on a
  changed `observed` text would conflict with these accepted assertions,
  which are unchanged.

### Reproduction evidence (investigation, not an acceptance row)

Executed during the investigation with a throwaway overlay test
(`go test -overlay`, `/tmp/o1f/probe.log`; repository untouched). Each
recovery used a new `Manager` over the reopened journal.

For a created root (`checkCreated`), across unresolved UNCERTAIN,
FAILED and resolved UNCERTAIN builds:

| Step | Records added |
|---|---|
| foreign symlink X→A (first) | `ROOT_MISMATCH{observed: "symlink … -> …-foreign"}` (FAILED, resolved UNCERTAIN: after `ROOTS_RELEASE_INTENT`, `RECOVERY release-incomplete`) |
| unchanged (control) | none |
| same path, target A→B | none |
| same path, symlink → regular file | none |
| absent, then foreign X→B (unresolved UNCERTAIN) | `ROOT_MISSING`, then `ROOT_MISMATCH{observed: "… -> …-foreign-b"}` |

For an intent without a result (`settleIntent`), A→B and the change to
a regular file added nothing, and Nix was not run.

In every case, release, admission and foreign-link safety were
unchanged:
- the entry was untouched;
- `release-incomplete` stayed single (O1 dedup intact);
- no premature `ROOTS_RELEASED`;
- admission stayed blocked for UNCERTAIN and open for FAILED.

When the link was removed, `ROOTS_RELEASED` followed as designed: an
absent link counts as released.

### Final disposition

> O1-F is closed as designed. No production change, journal-format
> change or test change is required. Historical observation text is not
> a live filesystem view. The existing observation and deduplication
> semantics are retained to preserve accepted N39 behaviour.

### Separate reporting observation (not part of O1-F)

After `ROOTS_RELEASED`, status can show `observation=ROOT_MISMATCH`
next to `state=released`, because release does not clear the link's
latest observation. It is recorded here only as an observation. It is
not classified as a defect, and status, API and CLI output are
unchanged.

## S8 recorded checks: G2, MON7, MON8, MON11, C-E2

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: recorded checks of existing evidence against the approved criteria
(S8/C criteria §1.3, §1.5, §2.3, unchanged). **No production, test,
fixture or harness change.** Result: all five passed; S8 23 → **28/42**.
Q4, O1, the O1 evidence identity and O1-F are unchanged.

### Fresh execution

| Run | Command | Result |
|---|---|---|
| Classifier package | `nix develop -c go test -count=1 ./internal/hostbuild/` | Executed, passed (0 cached) |
| Focused | `go test -count=1 -v -run 'TestClassifierC1toC15|TestClassifierRows' ./internal/hostbuild/` | Executed, passed |
| `nixos-host-exec` | `nix build --print-build-logs --no-link .#checks.x86_64-linux.nixos-host-exec` (drv `1azq0f4yc2dp…`, out `lvw0gf6kyr8x…`; built, not in the store before) | Executed, exit 0; 30 subtests; 0 `!!! Test` |
| `nixos-host-build` | the same for `nixos-host-build` (drv `js569jn6qyj7…`, out `99j96xs47b57…`; built) | Executed, exit 0; 102 subtests; 0 `!!! Test` |

Logs: `/tmp/s8rc/` (`unit.log`, `vm-*.log`, `nc/`).

### Negative controls (overlay only; the tree untouched)

`TestClassifierC1toC15` runs its cases in a loop, so a passing run doesn't
show each case by name. Each control replaced `classify.go` through `go
test -overlay` (the file's checksum verified unchanged after), applied
alone:

| Control | Change | Failed cases |
|---|---|---|
| NC-MON7 | the daemon `InvocationID` comparison disabled (row 4 and SC9) | C8 only (`Classify = SUCCEEDED built`) |
| NC-MON8 | SC6 disabled | C9 only |
| NC-MON11 | SC8's printed-root and `readlink` comparisons replaced by non-nil checks | C15a, C15b only |

A first NC-MON11 variant (`true && true`) was rejected by `go vet` before
the tests ran; it was not counted.

### Criterion to assertion

- **S8-MON7** ("`InvocationID` changed between gate and exit → not
  SUCCEEDED (C8)"): case C8 sets `DaemonInvocation.AfterExit` ≠
  `BeforeStart` on the SUCCEEDED baseline (`success()`, row 5,
  asserted by C4). `want` asserts UNCERTAIN `daemon-restarted`. This is
  SC9: `beforeStart` is the attested InvocationID before the client
  start (executor), `afterExit` the one after its exit.
- **S8-MON8** ("build start without stop → not SUCCEEDED (C9)"): case C9
  sets `UnbalancedStarts = 1` on the same baseline (SC6); `want` asserts
  UNCERTAIN `completion-not-observed`.
- **S8-MON11** ("client printed a store path, or `readlink` differs → not
  SUCCEEDED (C15)"): case C15a sets `PrintedRoot` to the output store path
  instead of the root link; case C15b sets `Readlink` to another path
  (SC8). `want` asserts UNCERTAIN `completion-not-observed` for both.
  This matches the design's C15 (addendum §2) exactly.
- **S8-G2:** S8/C criteria §1.3 "S8-G2 recorded check". That section
  covers every clause, the daemon-log reliability (Nix 2.35.6
  `daemon.cc:348`, no forced trust, `allowed-users = *`, no journald
  suppression, the positive control `pid 8303` in the same run, the gate
  helper's abort without exec), the `execprobe` scope, and the
  supporting full-controller S8-R3 (a).
- **C-E2** ("`TERMINAL` = `Classify` of the same committed evidence = the
  live result"): `host-build` "S8-R5 (a)" and "(b)". The chain has
  independent ends:
  - **Same evidence.** The committed file's hash, computed by the test,
    equals `EVIDENCE{n, sha256}`. All evidence files are unchanged after
    recovery, and `TERMINAL.evidence == n`.
  - **Independent classification.** The record view re-reads the
    committed file (`readCommitted`, hash-checked) and classifies it
    independently of the journal. Its `evidence.n == n`, and its
    (state, outcome) = `TERMINAL`'s.
  - **Live result.** `TERMINAL` equals the uninterrupted twin's live
    `TERMINAL`, equals the fixed expected tuple, and the rows match.
  - **Content.** The file's contents are asserted (Path A, no restart
    flag, exit code, monitor status, validity).

  Fresh results: (a) live and recovered SUCCEEDED `built`, row 5 (evidence
  1, `df9b8307…`); (b) live and recovered FAILED `build-failed`, row 10
  (evidence 1, `180fb5e2…`).

### Limits

- G2: `execprobe` as the controller unit (the approved candidate), not
  the full controller. `daemon_saw` is checked once, before recovery,
  and the gated PID is not printed. Process kills in one boot.
- MON7, MON8, MON11: unit level (unit acceptable by the criteria).
- C-E2: process kill in one boot; SUCCEEDED and FAILED, the two outcomes
  the criterion's live path takes there.
- Not physical power loss or hardware.

### Remaining open rows (unchanged by this increment)

G3, MON1, MON2, MON5, MON10, C-E1, C-E3, C-E4, C-E5, C-E6, C-E8; S5
withheld; S8-M13 excluded; C-E7 unassigned.

Not changed here: the design addendum's S8 row (§18 verification matrix) still
lists the passed criteria as of the Q5 increment. Updating it is outside
this increment's two files.

## S8-G3: durable-GATE failure semantics (finding; resolved by owner decisions; passed 2026-12-18)

**Current status (2026-12-18): S8-G3 passed (U); S8 29/42.** The
owner approved three decisions, and the acceptance cases G3-A–G3-D were
demonstrated: "Owner decisions and G3 acceptance (2026-12-18)" below.
Everything from here to that section is the finding as first recorded
(historical).

*Original status (historical):* Branch `m3/host-build`, HEAD `3dd0279`
(uncommitted work preserved). Documentation only: **no production, test,
fixture or harness change.** S8-G3 stays **open**, its criterion unchanged
(owner decision: not narrowed to failures before the record is durable;
not credited from the size-drift mode). S8 stays **28/42**.

### Source-level ordering

1. **Start the held gate.** `Realize` → `Nix.Start`: the gate process is
   the controller binary in gate mode. It waits for one byte on fd 3 and
   execs `nix-store` only on that byte (`nixexec.gateMain`).
2. **Journal `GATE`.** `j.Append("GATE", …)`:
   - payload checks; open the journal; `stat`, with the size compared to
     the expected size (else `ErrSizeDrift`);
   - `Write(line)`, then `Sync()`. **Commit point**: `j.records` and
     `j.size` are updated only after this succeeds;
   - `writeAtomic(head.json)`: a temporary file, fsync, rename and a
     directory fsync. On error it returns `(rec, err)`: the record is
     already durable.
3. **On an `Append` error:** `proc.Abort()` closes the release pipe
   without the byte; the gate reads EOF and exits `gateAborted` with no
   exec. Then `proc.Wait()`, and the error "journaling GATE (Nix not
   started)" is returned.
4. **On success:** `Release()` writes the byte (the gate execs Nix), then
   `GATE_RELEASED` is appended.
5. **`buildctl.run`** replays the **in-memory** journal after the error:
   - `GATE` present: it returns and writes nothing ("realization …
     decided").
   - Otherwise `fail()`: it appends `STATE`, then `TERMINAL{FAILED,
     interrupted}`, then releases the roots. These appends succeed only if
     the journal is still consistent.
6. **Startup recovery:**
   - **`Open`:** verifies the hash chain; quarantines a torn tail; allows
     `head.json` to lag by at most one record.
   - **`GATE` without `GATE_RELEASED` or `CLIENT_EXIT`:** Path B gives
     UNCERTAIN `controller-restart` (row 2), which blocks admission until
     resolution.
   - **No `GATE`:** FAILED `interrupted-before-build`.

### Failure modes

*Historical (as recorded before R-S slices 3–5a; kept for the decision
history). The current behaviour is in "Status after R-S slices 3–5b"
below.*

| | A: failure before a complete record | B: after fsync, `head.json` fails | C: fsync reports an error |
|---|---|---|---|
| Known in process | no `GATE` (nothing written, or a short write); client aborted | `GATE` in `j.records`; `Append` errored; client aborted | not in `j.records`; the line is in the file; client aborted |
| Durably known | no `GATE` (a torn tail is quarantined on reopen) | `GATE` durable; `head.json` one behind (accepted) | **indeterminate** |
| Inferred only | — | — | whether the line reached the disk |
| A crash or reboot can change | nothing (a torn tail stays quarantined) | nothing (already durable) | the line may be lost, kept or torn |
| Recovery observes | no `GATE` → FAILED `interrupted-before-build` | `GATE` → Path B → UNCERTAIN `controller-restart` | without reboot: `GATE` (page cache) → UNCERTAIN; after reboot: either outcome |
| Can Nix start? | no | no | no |
| Admission | open after recovery (or after an in-process `fail()` if the journal allows it) | busy until restart, then blocked until resolution | busy until restart, then blocked if `GATE` is read |
| Is the error accurate about the journal? | yes | **no**: it implies no `GATE`, yet `GATE` is durable | **no**: durability is unknown |
| In-process follow-up | `fail()` (succeeds or is refused by size drift) | nothing written | `fail()` refused (size drift; the file grew by the line) |

### Executed evidence (throwaway overlays; the tree untouched)

- **A** (`TestGateNotDurableAborts`'s mode, size drift): no `GATE` in
  memory, in the file or after reopening (the injected byte is
  quarantined). Not released, aborted. (`/tmp/g3/probe.log`)
- **B** (`head.json` unwritable: the build directory set read-only at
  `Start`): error "creating head.json: permission denied"; aborted, not
  released. `GATE` is in memory and in the file, and still valid after
  reopening (10 records, not corrupt). Recovery: Path B, UNCERTAIN
  `controller-restart`, adding `PATH_B EVIDENCE TERMINAL STATE`.
  (`/tmp/g3/probe.log`)
- **C** (a copy of `journal.go` outside the tree returning an fsync error
  for `GATE` after the write; simulated, not a device error): aborted.
  - In memory: no `GATE`.
  - The next append is refused (size drift).
  - The file holds a complete `GATE` line.
  - Reopening and recovery (no reboot): UNCERTAIN `controller-restart`.

  (`/tmp/g3d/probe-c.log`)

A real fsync EIO on Linux can mark the pages clean with the data not on
disk, so later reads (from cache) and the on-disk state may differ.
That makes C's after-reboot outcome undecidable in process.

**Why `TestGateNotDurableAborts` doesn't establish G3:** it exercises mode A
only and asserts the error text, `!released` and `aborted`. It never
inspects the journal for `GATE`, and modes B and C are not exercised.

### Design alternatives (assessed, not implemented)

| | A: a three-valued `Append` outcome (not committed / committed / indeterminate) | B: record a durable `GATE` whose client was never released (for example a `GATE_ABORTED` record) | C: logical atomicity: define the commit point and roll back the tail on a failed `GATE` append |
|---|---|---|---|
| Correctness | truthful in-process reporting; B becomes "committed" (head is post-commit metadata) | recovery can show "never released" without Path B, **if** the record lands | after a successful truncate and fsync, no `GATE` is definite (B and C become A) |
| Crash or reboot | unchanged; recovery still reads what is on disk | if `GATE_ABORTED` is lost, Path B UNCERTAIN (safe) | a crash before the truncate is durable leaves the `GATE` → Path B (safe) |
| Recovery idempotence | unchanged | a new recovery rule, idempotent | unchanged (the journal looks like A) |
| Admission safety | unchanged (conservative) | could reopen admission (FAILED) without operator resolution. That is sound only because `Release` is never called on the abort path, and needs proof | unchanged; A's outcome |
| Compatibility | API only; no format change | a new record type: older readers refuse an unknown type | no format change; the truncation contradicts "append-only" for one uncommitted-by-the-caller tail record |
| Complexity and risk | low | medium | medium. Relies on truncate plus fsync after a failed fsync, which depends on the filesystem; VM evidence is limited (no real device faults) |
| Meets G3 as worded? | only if B is read as "not a journaling failure" (an interpretation the owner must make) and C is settled some other way | **no**: a `GATE` exists | yes when the rollback succeeds; **no** when the rollback itself fails (indeterminate) |

`head.json` and the journal are separate files; no single filesystem
operation makes them atomic together. The only sound commit point is the
journal fsync, which §12.3 already implies (head may lag by one).

### Proposed invariant

- **I1:** the release byte is written only after `Append(GATE)` has
  reported a durable commit.
- **I2:** on any other outcome (not committed or indeterminate) the client
  is aborted; the release byte is never written.
- **I3:** a durable `GATE` without durable proof of non-release or of
  completion is classified by Path B (UNCERTAIN), never FAILED or
  SUCCEEDED by assumption.
- **I4:** no durable `GATE` means the client was never released: FAILED
  `interrupted-before-build`.
- **I5:** reports distinguish "GATE not journaled", "GATE journaled,
  client aborted" and "GATE durability unknown". "Nix not started" is
  claimed in process (certain by I1/I2), never inferred at recovery
  without durable evidence.

### Achievability of G3 as worded

With the current code, G3 is not achievable: B is a demonstrated
counterexample, and C is unprovable. With alternative C (rollback):
- "no `GATE`" holds whenever the rollback succeeds;
- one residual case remains: the rollback itself fails, leaving the
  journal's durability unknowable. There "no `GATE`" can't be truthfully
  guaranteed.

That is the exact conflict between the criterion and a truthful
protocol. It isn't resolved here; the criterion is unchanged.

### Recommended direction (not begun)

- Alternative A (a three-valued append outcome, the journal fsync as the
  commit point) together with alternative C (roll back a failed `GATE`
  append to the pre-append size: truncate, then fsync).
- If the rollback fails, the journal is poisoned for the rest of the run
  and the client stays aborted (I2/I3: recovery is conservative).
- Alternative B only if the owner rejects truncation.

### Owner decisions needed before implementation

1. Is truncating a failed, never-released `GATE` tail acceptable under
   the journal's append-only principle?
2. Is a `head.json` failure after the fsync a journaling failure (roll
   back) or a post-commit degradation (keep the record, poison the
   journal)?
3. How should G3 treat the residual case where the rollback itself fails?
   Options: an explicit owner clarification of the criterion, or accept
   that G3 can't pass for that case.

### Status after R-S slices 3–5b (2026-12-18, documentation only)

*Historical: superseded by the owner decisions in the next section.* No
owner decision is made here; G3 stays **open**, its criterion
unchanged, S8 stays **28/42**.

| Mode | Current behaviour (source: `buildjournal.Append`, `hostexec.Realize`) | `GATE` |
|---|---|---|
| A: before a complete record | corrupt, already refused, size drift, failed `stat`, symbolic-link journal: REFUSED (slice 3, 5a D4); other open errors: NOT_COMMITTED; a short write: slice 5a verified cleanup (NOT_COMMITTED and usable when proven; else INDETERMINATE, refused) | none in process; after a crash during the cleanup, a partial line is a torn tail (slice 5b, tested on `DRYRUN`/`ROOT_CREATED`) |
| B: after the record fsync, `head.json` fails | one synchronous repair (slice 4): success → COMMITTED, the client released normally; repair also failing → INDETERMINATE with `Durable`, the client aborted, the object refused | **durable**; adopted at restart, Path B, UNCERTAIN `controller-restart` |
| C: the record fsync reports an error | slice 5a verified cleanup: proven → NOT_COMMITTED, usable, the workflow records FAILED live with no `GATE` (D2); not proven → INDETERMINATE, refused | none when proven; otherwise unknown (adopted if a complete line survives, slice 4) |

How the slices relate to G3:

- An append failure before a durable record exists is a failed append:
  slice 5a removes its bytes in process when that can be proven.
- A `head.json` failure after the record fsync can leave a durable
  record although `Append` reports an error: slice 4 narrows this to a
  failed update **and** a failed synchronous repair, and adopts the
  record at startup; it doesn't remove the case.
- Slice 5b tested interruptions **of the slice 5a cleanup** (same-boot
  process kills at its 12 crash points, two hard VM stops), on `DRYRUN`
  and `ROOT_CREATED`, not on `GATE`. It is not G3 evidence.
- None of this decides G3's commit-boundary question. The owner
  decisions listed above stand as follows (facts only): question 1
  (truncating a failed, never-released tail) — owner decision D2
  (slice 5a) approved the verified cleanup for every append, `GATE`
  included; whether that settles question 1 for G3 has not been
  recorded. Question 2 — the approved slice 4 design treats a
  `head.json` failure after the fsync as post-commit (the record is
  kept, never rewritten); G3's criterion was not changed accordingly.
  Question 3 (the residual case where the cleanup can't be proven) is
  open.

### Owner decisions and G3 acceptance (2026-12-18)

**The owner explicitly approved three decisions** (2026-12-18). They
resolve owner questions 1–3 above:

1. **Verified pre-commit cleanup.** A failed append that the slice 5a
   cleanup proves NOT_COMMITTED satisfies G3's safety intent: no `GATE`
   remains, the held client is aborted and nothing is built.
2. **Durability boundary.** The record fsync establishes durability. The
   held client may proceed only when the append returns COMMITTED, which
   includes a successful `head.json` update or synchronous repair.
   INDETERMINATE must abort the client, even when the durable record may
   later be adopted at startup.
3. **Unverifiable cleanup.** If the cleanup can't be proven, the outcome
   is INDETERMINATE. The journal object stays refused until restart and
   recovery: no further writes and no build execution through it.

Approval settles the policy; the acceptance below rests on the
implementation audit and the executed evidence.

**Acceptance cases** (the S8 proposal §1.3 records the criterion; its
original wording is kept there as historical):

| Case | Fault | Required |
|---|---|---|
| G3-A | record write or fsync fails; cleanup verified (NOT_COMMITTED) | no `GATE` in process, on disk or after reopen; client aborted, Nix not started, nothing built; journal usable; the workflow records FAILED live (D2) |
| G3-B | `head.json` update fails, synchronous repair succeeds (COMMITTED) | exactly one `GATE`; `head.json` names the last record; the client released only after COMMITTED |
| G3-C | `head.json` update and repair both fail, or an after-commit fault (INDETERMINATE, `Durable`) | client aborted, Nix not started, nothing built; journal refused; no compensating record and no root release; the durable `GATE` is adopted at startup (never appended again) and settled by Path B, with no Nix start during recovery; admission and roots fail closed |
| G3-D | record fsync fails and the cleanup can't be proven (INDETERMINATE) | client aborted; no further write, no cleanup retry, no speculative truncation; no root or admission change; restart and recovery required; forensic copies inert |

A REFUSED append before any write (corrupt journal, size drift, failed
`stat`, symbolic-link journal, an already-refused object) leaves no
`GATE` and aborts the client (`TestGateNotDurableAborts`;
`TestRealizeDegradedJournal` "repair fails": Nix not even started). It
is the original mode A and needs no separate case.

**Implementation audit** (source as of HEAD `3dd0279` plus the working
tree; no production change in this task):

- `hostexec.Realize` (`internal/hostexec/executor.go`): any error from
  `Append("GATE")` → `proc.Abort()`, `proc.Wait()`, "journaling GATE (Nix
  not started)". A nil `Append` is followed by `RepairHead()`; an error
  there also aborts. `proc.Release()` is called only after both
  return nil (decision 2).
- `Nix.Start` (line 323) and `proc.Release()` (line 360) are the only
  production call sites. No recovery path starts or releases a client.
  `hostexec.Recover` (Path B) only observes and records.
- `buildjournal.Append`: INDETERMINATE and REFUSED call `refuseLocked`,
  permanent for the object; `writableLocked` refuses every later append
  (decision 3). An unproven cleanup is INDETERMINATE (slice 5a). There is
  no retry and no further truncation.
- `buildctl.run` after a Realize error: a `GATE` in the replayed object →
  it returns and writes nothing (G3-C); a refused journal → it returns
  and writes nothing (G3-D); otherwise `fail()` records FAILED live and
  releases roots (G3-A, D2). Startup recovery (`hostroots.Recover`, step
  3) leaves a `GATE` without `CLIENT_EXIT` unchanged for Path B; only a
  build with no `GATE` is settled FAILED `interrupted-before-build`.

No defect found.

**Evidence matrix** (all U: unit, the level the criterion requires).
"Client" evidence: the fake gate process records `Release`/`Abort`, and
its `Wait` reports exit 121 (`gateAborted`) unless released. The real
gate's behaviour is covered separately: `nixexec` `realize_test.go`
asserts exit `gateAborted` with no output when fd 3 closes without the
byte ("no byte (closed)", "wrong byte").

| Test (location) | Case | Fault point | Client not started | Journal outcome and on-disk state | Fresh open or restart | Roots and admission |
|---|---|---|---|---|---|---|
| `TestGateFailedAppendCleanup/cleanup_verified` (`internal/hostexec/gate_cleanup_test.go`) | G3-A | `GATE` record fsync | `!released`, `aborted`; error "Nix not started", `ErrNotCommitted` | no `GATE` (last record `ROOT_INTENT`), usable, one forensic copy | fresh `Open`: same records, usable, nothing quarantined | executor releases no roots |
| `TestGateCleanupWorkflow/FAILED_recorded_live` (`internal/buildctl/cleanup_test.go`) | G3-A | `GATE` record fsync | (fake executor; client evidence above) | file: no `GATE`; STATE FAILED once, TERMINAL, `ROOTS_RELEASED`; usable | — | roots released; admission open; build FAILED, settled |
| `TestGateCleanupWorkflow/the_compensating_STATE_uncertain` | G3-A then a G3-D-type STATE | `GATE` fsync, then STATE fsync + cleanup truncate | — | no `GATE`, no TERMINAL; refused | restart: FAILED, no `GATE` | roots kept, blocked `journal-refused` until restart; then open |
| `TestGateHeadFailureRepaired` (`internal/hostexec/gate_repair_test.go`), 4 stages | G3-B | `GATE` head write / fsync / rename / dir sync, once | released at most once ("released twice" error), only when the last record is `GATE`, usable, `head.json` = record count | exactly one `GATE`, followed by `GATE_RELEASED` (**count assertion added here**) | fresh `Open`: usable, `head.json` names the last record, one `GATE` (**added**) | — |
| `TestGateHeadFailureAborts` (same file), 6 cases | G3-C | after-commit; head + repair at write, fsync, rename, dir sync; head rename + repair journal fsync | `!released`, `aborted`; "Nix not started", `ErrIndeterminate`; after recovery the gate still started once, never released (**added**) | `GATE` the last record, durable, once; nothing after it; refused | fresh `Open` adopts `GATE` once; `RepairHead` → usable; `Recover` → Path B | executor releases no roots |
| `TestGateIndeterminateWorkflow` (`internal/buildctl/cleanup_test.go`, **new**), 3 cases | G3-C ×2, G3-D | after-commit; head rename + repair rename; record fsync + cleanup truncate | Realize called once, never again across two restarts | file: `GATE` last, once (in the object for G3-C; never for G3-D); no STATE FAILED, TERMINAL or release intent; refused; a later append REFUSED | two restarts: `GATE` adopted once, `head.json` current, nothing after `GATE` except G3-D's one `RECOVERY record-regenerated` (record.json predates the line); the second restart changes no byte | roots kept on disk throughout; build never final; admission `journal-refused` before restart and not open after (busy, for Path B) |
| `TestGateFailedAppendCleanup/cleanup_uncertain` (`gate_cleanup_test.go`) | G3-D | `GATE` record fsync + cleanup truncate | `!released`, `aborted`; `ErrIndeterminate`; after recovery started once, never released (**added**) | no `GATE` in the object; refused; a later append REFUSED | fresh `Open`: the surviving line adopted (degraded), `RepairHead`, `Recover` → Path B | executor releases no roots |
| `TestHeadFailureNoCleanup`, `TestCommitPointHeadStages`, `TestRepairHeadAdoption`, `TestRecordFsyncFailure` (`internal/buildjournal`) | G3-B/C (journal level) | head and repair stages, after-commit | — | COMMITTED after repair; INDETERMINATE `Durable` otherwise, record kept, no cleanup | adoption on `Open` | — |
| `TestFailedAppendCleanup` (36 cases), `TestCleanupCrashPoints` (24, `faultinject`) (`internal/buildjournal`) | G3-A/D (journal level, type-independent) | write/fsync errors × every cleanup stage; process kills at the 12 cleanup crash points | — | NOT_COMMITTED only when proven; INDETERMINATE and refused otherwise; no retry | reopen after each crash | — |
| `TestForensicCopiesInert` (`internal/hostroots/forensic_test.go`) | G3-D | — | — | forensic copies are never read as a journal or a root | — | roots unaffected |

**New and strengthened tests** (test code only):

- `TestGateIndeterminateWorkflow` (new, `internal/buildctl/cleanup_test.go`).
  The gap it closes: no test showed at manager level that a GATE
  INDETERMINATE leaves roots, admission and the record list untouched,
  or that startup recovery never realizes again.
- `TestGateHeadFailureRepaired`: exactly one `GATE`, in the object and
  on a fresh open with `head.json` current.
- `TestGateHeadFailureAborts`, `TestGateFailedAppendCleanup/cleanup_uncertain`:
  after `Recover`, the gate was started once and never released.

**Mutations** (production source changed temporarily, restored and
checksum-verified; only explicit assertion failures counted):

| ID | Mutation | Result |
|---|---|---|
| M-G1 | `buildctl.run`: the refused-journal guard disabled | **not caught; masked.** The refused journal rejects `fail()`'s first append, so nothing is written or released. The journal's refusal enforces decision 3; the guard is defence in depth |
| M-G2 | `hostroots.Recover`: `case "not-started", "uncertain":` with a duplicate case | not counted (compilation failure) |
| M-G2b | `hostroots.Recover`: a `GATE` without `CLIENT_EXIT` settled as not-started | **caught** by `TestGateIndeterminateWorkflow`, all 3 cases (restart 0: STATE, TERMINAL, `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED` after `GATE`) |
| M-G3 | `buildjournal.Append`: INDETERMINATE no longer refuses the object | **caught** by `TestGateIndeterminateWorkflow`, all 3 cases (state not refused) |
| M-G4 | `hostexec.Realize`: a second `GATE` appended before `GATE_RELEASED` | **caught** by `TestGateHeadFailureRepaired` (the existing `GATE_RELEASED` check) |
| M-G4b | `hostexec.Realize`: a second `GATE` appended after `GATE_RELEASED` | **caught** by `TestGateHeadFailureRepaired` (the new count assertion) |

**Result: S8-G3 passed** (U). Every case G3-A–G3-D is demonstrated; S8
**28 → 29/42**.

Validation (final tree, 2026-12-18):

- `go clean -testcache && make fmt-check lint test test-race`: EXIT 0,
  no cached results, no failures. This includes the `faultinject`
  builds of `buildjournal`, `controller`, `buildctl`, `faultpoint`,
  `hostexec` and `version`, with and without the race detector.
- Focused, clean cache, `-count=1 -v`: `TestGateNotDurableAborts`,
  `TestGateFailedAppendCleanup`, `TestGateHeadFailureRepaired`,
  `TestGateHeadFailureAborts`, `TestRealizeDegradedJournal`,
  `TestGateCleanupWorkflow`, `TestGateIndeterminateWorkflow` all PASS.
  With `-tags faultinject` (plus `TestCleanupCrashPoints`,
  `TestFailedAppendCleanup`, `TestHeadFailureNoCleanup`): ok.
- `nix flake check --all-systems --no-build` and a build of every
  non-VM check, both through `path:$PWD` (untracked files included):
  EXIT 0.
- No VM suite was run: the change is test code and documentation only,
  and G3's required level is U.
- The uid 0 `controller` limitation (`TestTargetStateFailsClosed` fails
  when run as root) is known and unchanged. It was not run as root here
  and is not a pass.

Limitations:

- Unit evidence (the required level), with a fake held client; the real
  gate's abort behaviour is unit-tested separately (`nixexec`). No VM
  suite was rerun for this task: no production, Nix or harness change.
- The fault injection is in-process. Slice 5b's crash evidence for the
  cleanup is on `DRYRUN` and `ROOT_CREATED`; the cleanup code is
  independent of the record type.
- After a reboot, unsynced bytes from a failed fsync may be lost, kept
  or torn. Recovery handles each (no `GATE` → FAILED; a complete line →
  Path B; a torn tail → quarantined), but that is not physical
  power-loss evidence, which is pending.
- In G3-C and G3-D the build stays blocked until Path B resolution:
  safe, not automatic.

### Remaining

- G3 has passed (above). Nothing in this section remains open.
- The design addendum's §18 verification matrix is still to be
  reconciled separately (also from the recorded-checks increment).
  *[2026-12-18: still not reconciled; §18 now says so explicitly.]*

## S8 recorded checks 2: MON5, MON10, C-E4, C-E8 (slice A)

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: the four rows' approved criteria (S8/C criteria §1.5, §2.3,
unchanged). **Test code only: no production, Nix, harness or criterion
change.** Result: all four passed (unit, the level each criterion
accepts); S8 29 → **33/42**. MON1, MON2, S5, S8-M13 and C-E7 are unchanged.
MON1 stays open, pending the owner's decision on the discrepancy between
its pass condition and the observed `complete` monitor status
(row 12).
*[Subsequently (2026-12-23): the owner approved Option A. MON1's criterion was revised to describe an externally killed client accurately (the actual exit signal, whether Strata killed it, an accurate stream status); unit and VM evidence were added; the committed evidence is hash-checked and classified by production code and `TERMINAL` equals that classification; the external SIGKILL gives UNCERTAIN `unclassified`, row 12. MON1 passed; S8 is 39 of 42. Evidence: "S8 recorded checks 8: MON1 (owner decision Option A)".]*

### Changes (test code)

- `internal/hostbuild/classify_test.go`:
  - new `TestClassifierRequiredFieldsRow1` (MON10);
  - `TestClassifierProperties` strengthened (C-E8, C-E4): every sample
    round-tripped, row 1 included; re-encoding byte-stable; the
    restart-flag rule asserted on every sample; sample counts asserted
    and logged.
- `internal/hostexec/executor_test.go`:
  - `TestRecover`'s Path B case now compares `TERMINAL` with `Classify`
    of the committed file (C-E4), through the new helper
    `committedTerminal`;
  - new `TestRealizeWindowBoundNotEstablished` (MON5).

`internal/hostbuild/boundary_test.go` was not changed.

### S8-MON10: "each required field removed → row 1"

`TestClassifierRequiredFieldsRow1` removes each required field on its
own (37 removals). Each starts from a complete fixture of every evidence
path the field applies to:

- Path A, succeeded and failed;
- Path B, established and not established;
- no path.

That gives 173 single-field classifications. Each must give row 1,
UNCERTAIN `evidence-incomplete`, with **exactly one** reason: the reason
of the check that removal exercises. A fixture that is already row 1
fails the test. A final loop asserts that every required-field check in
`missingEvidence` was reached by a single removal:

- `schema`, `committedAt`, `controllerInvocation`, `bootId`;
- `client`, `client.t1`, `client.t1.path`, `client.t1.exit` (and the
  exit-code removal's "need exactly one of code and signal"),
  `client.t1.pathB`, `client.t1.pathB.b5`;
- the five monitor checks;
- `termination`, `termination.t2`/`t3`/`t4`, `observations`, and the
  final-observation consistency check (each of `at`, `t2`, `t3`, `t4`
  removed);
- `daemonInvocation` (nil, `beforeStart`, `afterExit`);
- the four output checks;
- `root.verified` (root or flag removed) and the root link/path check.

The checks newly covered: `schema`, Path B's `pathB` and `b5`, and
`observations[last].t3`/`t4`. The remaining checks in `missingEvidence`
are ambiguity checks (a field present but contradictory), still covered
by `TestClassifierC10`, which is unchanged.

### S8-MON5: "T2–T4 not established within the 120 s bound → termination not established; not SUCCEEDED"

| Clause | Evidence (assertion) |
|---|---|
| The bound is 120 s, observed every 250 ms | `WindowBound`/`WindowInterval` (`window.go`); `TestWindow`: a never-idle window ends within `WindowBound` after exactly `WindowBound/WindowInterval + 1` observations, so it neither stops early nor runs past the bound |
| `Realize` runs the window to that bound when termination stays unestablished | **new** `TestRealizeWindowBoundNotEstablished`: default bound on the test clock; the committed observations span more than `WindowBound − WindowInterval` and at most `WindowBound`. For T4 alone: `TestRealizeT4GuardRefused` (MON12) |
| Termination not established | `TestWindow` (T2, T3 not established at the bound); **new** test: the committed evidence's termination has T2 and T3 not established (and T4 in the second case), and so does every observation; `TestRealizeT4GuardRefused` (T4) |
| Not SUCCEEDED | **new** test: UNCERTAIN `completion-not-observed` (output valid) and UNCERTAIN `termination-unproven` (output invalid, T4 also not established), with `TERMINAL` = `Classify` of the committed file; `TestRealizeClassifications` ("worker or builder still running", "T4: a planned lock stays held"); classifier cases C11–C13 (any one of T2, T3, T4 not established → never SUCCEEDED) |

Before this slice, the `Realize`-level T2/T3 case asserted only the
classification: neither the committed termination nor the bound. That
gap is why the new test exists. No timeout, interval or criterion
changed.

### C-E4: "`TERMINAL` = `Classify` of the Path B evidence; the restart-flag rule over all Path B inputs"

- **`TERMINAL` = `Classify` of the committed file:** `TestRecover` "gate
  only" (B5 clean and ambiguous), through `committedTerminal`:
  - the evidence file named by the last `EVIDENCE` record is read from
    the build directory;
  - its SHA-256 is checked against the record;
  - it is decoded with `hostbuild.DecodeEvidence` and classified;
  - `TERMINAL.evidence` must name the same number, and its `state` and
    `outcome` must equal the classification.

  The decoded evidence must have the restart flag set and T1 by Path B,
  and classify as row 2.
- **The rule over all inputs:** `TestClassifierProperties` asserts, for
  every one of the 200,000 samples with the flag set, row 2 UNCERTAIN
  `controller-restart`. Seed 5 gives 10,186 such samples, 1,645 of them
  Path B (established or not, with every B5 outcome), including inputs
  that are otherwise row 1 or any other row. `TestControllerRestartFlag`
  and `TestClassifierPrecedence` ("restart flag and missing evidence →
  2") are kept.
- **Supporting VM integration** (not rerun): `nixos-host-build` "S8-R3
  (a)–(c)" asserts `TERMINAL{UNCERTAIN, controller-restart}` over
  hash-checked Path B evidence with the flag set and T1 by Path B;
  `nixos-host-exec` "MON4".

### C-E8: "`Classify(decode(encode(e))) = Classify(e)`"

`TestClassifierProperties`, seed 5 (`rand.NewSource(5)`), 200,000
samples (`propertySamples`). For **every** sample (previously one in
ten, and never row 1):

- it is encoded with `EncodeEvidence`;
- the bytes are decoded with `DecodeEvidence`;
- the result re-encodes to identical bytes;
- `Classify` of the decoded evidence equals `Classify` of the original
  (`reflect.DeepEqual`, reasons included).

Every row 1–12 must be reached, and every sample of each row
round-tripped. Executed, passed (logged):

```
200000 samples, all round-tripped; rows map[1:33701 2:10186 3:89251 4:8362 5:497 6:28674 7:20189 8:3996 9:1309 10:1039 11:1271 12:1525]; Path B 33445; restart flag 10186 (Path B 1645)
```

Command: `nix develop -c go test -count=1 -v -run '^TestClassifierProperties$' ./internal/hostbuild/`.

### Negative controls (overlay only; the tree untouched)

Each control replaced one production file through `go test -overlay`
(files in `/tmp/sa/nc/`), applied alone. The production files' checksums
were verified unchanged afterwards. A control counts only if the
intended assertion failed.

| Control | Mutation | Intended assertion failed | Also failed | Counted |
|---|---|---|---|---|
| NC1 | `missingEvidence`: the `client.t1.pathB.b5` check disabled | `TestClassifierRequiredFieldsRow1`: "client.t1.pathB.b5 removed (Path B not established)" gave row 6, not row 1, and the check was never reached. In the established fixture, the ambiguity check still gave row 1, but with the wrong reason, caught by the exact-reason assertion | `TestClassifierC10` ("Path B unknown B5 outcome") | yes |
| NC1b | `missingEvidence`: the `schema` check removed | `TestClassifierRequiredFieldsRow1`: "schema removed" gave rows 5 (**SUCCEEDED**), 10, 6, 6 and 7 instead of row 1 | none: `TestClassifierC10` passed (the gap this slice closes) | yes |
| NC2 | `Classify`: the restart-flag rule moved after row 1 | `TestClassifierProperties`: "restart flag set: Classify = row 1 …, want row 2"; `TestRecover`: committed Path B evidence classifies row 1, not `TERMINAL`'s row 2 | `TestClassifierPrecedence` | yes |
| NC3 | `EncodeEvidence`: `killReason` dropped | `TestClassifierProperties` E8: "classification differs after a round trip: row 10 vs row 11" | — | yes |
| NC4 | `observeWindow`: the bound timeout reports T2–T4 established | **new** `TestRealizeWindowBoundNotEstablished`: both subtests failed (T2/T3 case: committed termination established; T2–T4 case: classified row 12 `unclassified` instead of `termination-unproven`) | `TestWindow` (timeout established) | yes |

All five are valid; none was a compile failure or masked by another
guard. Logs: `/tmp/sa/nc/NC*.log`.

### Validation (final tree, 2026-12-18)

| Run | Result |
|---|---|
| `go clean -testcache && make fmt-check lint test test-race` | executed, EXIT 0; no cached results; lint 0 issues; includes the `faultinject` runs, with and without race |
| Focused, clean cache, `-count=1 -v`: `TestClassifierRequiredFieldsRow1`, `TestClassifierC10`, `TestClassifierC1toC15`, `TestClassifierProperties`, `TestControllerRestartFlag`, `TestClassifierPrecedence` (`hostbuild`); `TestRecover`, `TestRealizeWindowBoundNotEstablished`, `TestWindow`, `TestRealizeT4GuardRefused`, `TestRealizeClassifications` (`hostexec`) | executed, all PASS |
| `nix flake check --all-systems --no-build path:$PWD`, and a build of all 10 non-VM checks through `path:$PWD` (untracked files included; the new tests ran in the sandboxed package build) | executed, EXIT 0 |
| VM suites | not run (not required: unit-level criteria, test-only change). C-E4's VM integration (`nixos-host-build` S8-R3, `nixos-host-exec` MON4) is earlier, recorded evidence |

Logs: `/tmp/sa/` (`go.log`, `focused.log`, `novm.log`, `nc/`).

### Limits

- Unit level, which each of the four criteria accepts. MON5's window
  runs on the test clock, not 120 s of wall time; the realization path
  and its constants are the production ones.
- C-E8's sample is pseudo-random (seed 5, 200,000 samples) over the
  `randomEvidence` space, not an exhaustive proof. Row 1 is reached
  through that generator's missing-field variants. Individual removals
  are MON10's subject.
- The uid 0 `TestTargetStateFailsClosed` limitation is unchanged (not
  run as root). Nothing here concerns physical power loss.

### Remaining open rows

MON1 (open; the owner's decision on its pass condition versus the
observed row 12 is pending), MON2, C-E1, C-E3, C-E5, C-E6; S5 withheld;
S8-M13 excluded; C-E7 unassigned. The design addendum's §18 is still
marked stale; FS2 has no repository status.
*[Subsequently: MON1 passed (owner decision Option A; S8 39 of 42) —
"S8 recorded checks 8: MON1 (owner decision Option A)".]* *[2026-12-23: 40 of 42 after S5's acceptance; "S8 accounting decision (2026-12-23)".]*

## S8 recorded checks 3: C-E1 (VM); C-E6 provisional evidence

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: C-E1's approved criterion (S8/C criteria §2.3, unchanged), and
VM evidence for C-E6 prepared **without crediting it**: the owner has
not decided whether reachable-state VM evidence meets C-E6's "U
(acceptable)" criterion. **Test code only: `nix/tests/nixos/host-build.nix`;
no production, package or criterion change.** Result: C-E1 passed (V,
its required level); S8 33 → **34/42**. C-E6 has provisional evidence,
not passed. C-E5 is unchanged (not run, U): no record-view unit
boundary exists without a production change, and that change needs a
separate review. MON1, MON2, S5, S8-M13 and C-E7 are unchanged.

### C-E1: "`TERMINAL{state, outcome}` = `Classify(evidence/<n>.json)` for SUCCEEDED, FAILED and UNCERTAIN live outcomes"

New helper `ce1_assert(bid, r, recs, expect)`, called on each live
build after its `TERMINAL`. It asserts:

1. exactly one `EVIDENCE` record;
2. the file `evidence/<n>.json` it names exists;
3. that file's sha256 equals the record's `sha256`;
4. exactly one `TERMINAL`;
5. `TERMINAL` has step `realization` and `evidence == n`;
6. the record view's `classification` is not null. The view reads the
   committed file with its hash check, decodes it with the production
   `DecodeEvidence` and classifies it with `Classify`
   (`internal/buildctl/view.go`); an unverified or undecodable file
   leaves it null;
7. the view's `evidence` names the same `n` and `sha256`;
8. classification `(state, outcome)` = `TERMINAL (state, outcome)`;
9. both equal the scenario's expected pair.

Each failure message names the build and prints both values.

| Live outcome | Build (run 1) | Scenario | `TERMINAL` | `Classify` of the committed file | Row |
|---|---|---|---|---|---|
| SUCCEEDED | `hb-20261218T161922Z-d5a2ab` | `r5_live("r5a-live")`, S8-R5 (a)'s twin | SUCCEEDED `built`, evidence 1 | SUCCEEDED `built` | 5 |
| FAILED | `hb-20261218T161937Z-0d7166` | `r5_live("r5b-live")`, S8-R5 (b)'s twin | FAILED `build-failed`, evidence 1 | FAILED `build-failed` | 10 |
| UNCERTAIN | `hb-20261218T162155Z-1134f7` | S8-R8 (nix-daemon restarted mid-build) | UNCERTAIN `daemon-restarted`, evidence 1 | UNCERTAIN `daemon-restarted` | 4 |

Every existing S8-R5 and S8-R8 assertion is kept. That includes R8's
evidence-hash, row-4, root and admission checks. `r5_live` now takes
the expected pair as a parameter.

**Limit.** The VM has no separate decoder: `tools/execprobe` is not in
this VM and has no classify command. "`Classify` of the committed file"
is computed by the production record view, as for C-E2. C-E5, the
view's own unit-level equality, stays open.

### C-E6 (provisional; not passed): "condition 2 holds iff `Classify` of the committed evidence is SUCCEEDED"

These are reachable-state VM assertions, kept separate from C-E1:

**SUCCEEDED, condition 2 holds.** In "retention and recover-root", on
`b3`, a realized build:
- one `EVIDENCE` record, no `NOOP` record, so condition 2 takes the
  committed-evidence branch, not the no-op branch;
- the record view's classification is SUCCEEDED before the recovery;
- `recover-root` adds exactly `RECOVERY{decision: recover-root}` and
  `ROOT_RECOVERED` (link = the build root under
  `/var/lib/strata-controller/gcroots/builds/`);
- no `ROOT_RECOVERY_REFUSED` record, including after the second "Nothing
  to do" call.

**FAILED and UNCERTAIN, condition 2 fails.** The new helper
`ce6_refused(bid, expect)` runs against:
- `r5b-live` (FAILED), in a new subtest after S8-R5 (b);
- the unresolved R8 build (UNCERTAIN), inside S8-R8 after all its
  record-count assertions and before its resolution.

It asserts:
- exit 1, `not-eligible`, `2: the build is <state> <outcome>, not SUCCEEDED`;
- records before the attempt unchanged, and exactly one new record,
  `ROOT_RECOVERY_REFUSED` (step `recover-root`), whose condition starts
  with `2:`;
- `rootReports`, `rootRelease` and the build-root `readlink` result
  unchanged (R8 keeps its build root);
- admission's state and blocking build unchanged (R8: blocked by this
  build);
- classification unchanged and not SUCCEEDED; the record's state and
  outcome unchanged.

Run 1 results:
- `b3`: `[RECOVERY, ROOT_RECOVERED]`;
- FAILED: refused, "2: the build is FAILED build-failed, not SUCCEEDED";
- UNCERTAIN: refused, "2: the build is UNCERTAIN daemon-restarted, not SUCCEEDED".

**Untested boundary.** A `TERMINAL` SUCCEEDED record whose committed
evidence classifies as something else can't be produced by the real
workflow without tampering with committed evidence or bypassing
persistence. With an intact journal, C-E1 and C-E2 make `TERMINAL` equal
`Classify` of the file. So the assertions above don't test the
defensive sub-branch "2: the committed evidence does not classify
SUCCEEDED" on a valid state, and they don't prove the full "iff". They
show the reachable states only. The existing unit candidate,
`TestRecoverRootManager`, never reaches the evidence branch: its fake
executor commits no `EVIDENCE`, and its eligible builds are no-ops.

**Owner decision required:** whether reachable-state VM evidence meets
C-E6's criterion. Until then, C-E6 stays "candidate, not recorded".

*Superseded (2026-12-21):* C-E6's wording was clarified and C-E6 passed
at unit level; see "S8 recorded checks 4". This VM evidence remains
supporting, reachable-state evidence.

### Negative controls (VM, each run on its own, sources restored)

| Control | Mutation | Result |
|---|---|---|
| NC-A, record view | `internal/buildctl/view.go`, after `c := hostbuild.Classify(ev)`: `c.Outcome += "-nc"` | Not caught by any Go unit test (`go test -overlay`, all packages pass), which confirms C-E5 has no unit coverage. VM **EXIT 1** at the intended assertion: C-E1's equality in S8-R5 (a) (`r5a-live`), `('SUCCEEDED','built-nc')` vs `TERMINAL ('SUCCEEDED','built')`. The earlier `b3` C-E6 check (state only) passed and did not intercept it. |
| NC-B, condition 2's `TERMINAL` check | `internal/buildctl/ops.go`: `if !v.terminal \|\| v.terminalState != SUCCEEDED` → `if false && (…)` | Caught at unit level by `TestRecoverRootManager` ("not SUCCEEDED": got "2: no committed evidence"). For the VM control, `nix/packages/strata.nix` `doCheck = false` was also set temporarily, so the package build would not stop at that unit test. VM **EXIT 1** at the intended assertion: the C-E6 FAILED subtest, `ce6_refused`'s condition-2 message check. The refusal itself still happened, through the evidence sub-branch: "2: the committed evidence does not classify SUCCEEDED". So the control was detected by the test's message pin, and the refusal stayed safe through the second check. This is also the only place the `Classify` sub-branch ran in a VM, and only under a mutation; it is not evidence for C-E6. |

After each control: `view.go`, `ops.go` and `strata.nix` restored and
their sha256 re-verified against the pre-control values.

### Validation

All runs used `path:$PWD`, one VM suite at a time. "Executed" means
the run built its derivations and did not reuse a cached result.

| Order | Command | Result |
|---|---|---|
| 1 | `nix build --print-build-logs --no-link path:$PWD#checks.x86_64-linux.nixos-host-build` (test edits, before the controls) | EXIT 0, executed; no failures; every subtest finished |
| 2 | the same, with NC-A applied | EXIT 1 at the intended assertion (above) |
| 3 | the same, with NC-B applied (and `doCheck = false`) | EXIT 1 at the intended assertion (above) |
| 4 | the same, sources restored, docs updated | EXIT 0, executed (76 derivations); no failures; the same C-E1 rows 5, 10, 4 and C-E6 results |
| 5 | `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'` | EXIT 0; 0 cached results; lint 0 issues |
| 6 | `nix flake check --no-build path:$PWD`; the 10 non-VM checks (`nix build` of every `checks.x86_64-linux` entry except `nixos-*`) | EXIT 0; EXIT 0 |
| 7 | `nixos-host-exec` regression | EXIT 0, executed; 15 subtests, no failures |
| 8 | `nixos-host-build-prod` (shares the extended "retention and recover-root" section) | EXIT 0, executed; 11 subtests, no failures; the `b3` C-E6 assertions passed |
| 9 | `nixos-host-build` on the final tree, including this table | reported with the increment; this table cannot record its own run without changing the tree |

`nixos-host-boot` was not rerun: every changed section is excluded from
the boot variant (`!boot`). These are VM process-kill and daemon-restart
results. They are not physical hardware or power-loss evidence.

## S8 recorded checks 4: C-E6 (criterion clarified; unit truth table)

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: C-E6 only. **Test code and documentation only: one new test file,
`internal/buildctl/ce6_test.go`; no production, Nix, VM test, package or
other test change.** Result: C-E6's wording clarified and C-E6 passed (U,
its accepted level); S8 34 → **35/42**. C-E5 is unchanged (open). C-E1
and every other row unchanged.

### Criterion clarification

Old (approved) wording: "condition 2 holds iff `Classify` of the committed
evidence is SUCCEEDED".

New wording (S8/C criteria §2.3): condition 2 holds only when `TERMINAL`
is SUCCEEDED **and** the applicable success evidence verifies:

- realized build: the committed evidence file named by `EVIDENCE` exists,
  matches its recorded sha256, decodes under the supported schema
  (`DecodeEvidence`: exact schema, no unknown fields) and `Classify` of it
  is SUCCEEDED;
- no-op build: the committed no-op evidence named by `NOOP` exists,
  matches its recorded sha256 and passes the production no-op checks
  (decodes; `outputValid` and `rootVerified`).

Missing, malformed, hash-mismatched, unsupported or inconsistent
evidence fails closed; a SUCCEEDED classification never overrides a
FAILED or UNCERTAIN `TERMINAL`.

Why: the literal "iff" is false for the implementation. `rootEligibility`
(`internal/buildctl/ops.go`) checks `TERMINAL` SUCCEEDED first, so
`TERMINAL` FAILED over evidence that classifies SUCCEEDED is refused; and
a no-op build's condition 2 rests on its no-op evidence, which is never
classified. The criterion is a conjunction, not "classification alone
decides". The implementation was found to satisfy the clarified wording
(the tests below); no production defect was found and no production
code changed.

### Tests (`internal/buildctl/ce6_test.go`)

Each case runs the real buildctl workflow (admission, plan, input roots,
`FINAL_CHECK`, `BUILDING`) and then the real recover-root path
(`Manager.RecoverRoot` → `rootEligibility` → `hostroots.RecoverRoot`).
Only realization is scripted, by `ce6Exec`, at the external Nix boundary:

- the build root: `IntendBuildRoot`, the link Nix's `--add-root` creates
  (the env's fake Nix `RegisterRoot`), `CompleteBuildRoot`, on the env's
  real `hostroots.Manager`;
- the committed state through the production journal API, as
  hostexec's `commit` does: the file (`writeImmutable`, production
  layout `evidence/1.json` or `noop/1.json`), `EVIDENCE{n, sha256}` (or
  `NOOP{n, sha256, …}`), `TERMINAL{state, outcome, classifierVersion,
  evidence}`, `STATE`, then the outcome's root release (FAILED: input and
  build; SUCCEEDED: input; UNCERTAIN: none).

Evidence bytes are the production encodings (`hostbuild.EncodeEvidence`;
the no-op evidence's `json.Marshal`). Each realization fixture is decoded
and classified before use, and must give the intended classification:
SUCCEEDED `built` (row 5), FAILED `build-failed` (row 10), UNCERTAIN
`daemon-restarted` (row 4). The evidence's root identity is the
registered one (`hostbuild.BuildRootLink(id)`; `GCRootsDir` unchanged).
Every journal loads and verifies: hash chain intact, no
integrity check bypassed, no in-memory state set.

Before each attempt the build root link is removed outside Strata, so an
eligible build would be recreated.

- **Refusal assertions** (`refusedAt`):
  - not-eligible naming the expected condition-2 reason;
  - exactly one new record, `ROOT_RECOVERY_REFUSED` (step `recover-root`)
    whose condition starts with that reason;
  - the records before the attempt unchanged;
  - unchanged: the link's existence and target, root reports,
    `rootRelease`, admission, state and outcome, and the registration
    count (so no release and no registration);
  - the journal still usable (not corrupt or refused, writable,
    `record.json` current).
- **Success assertions** (`recovered`):
  - changed and verified;
  - exactly `RECOVERY{decision: recover-root}` and `ROOT_RECOVERED{link,
    path}`;
  - the link → the output;
  - one registration;
  - state, outcome and admission unchanged.

**DEFENSIVE NEGATIVE FIXTURES.** Every case where `TERMINAL` and the
committed evidence disagree, and every missing, damaged or unsupported
evidence case, is deliberately constructed. The normal workflow never
produces them: the executor writes `TERMINAL` = `Classify` of the evidence
it commits (C-E1, C-E2, C-E4). They show how production responds to
inconsistent but loadable state; they do not claim it arises.

`TestRecoverRootCondition2TruthTable`, realization evidence:

| `TERMINAL` | Committed evidence classifies | Kind | Result |
|---|---|---|---|
| SUCCEEDED `built` | SUCCEEDED | normal workflow state | **passes condition 2**: recovered |
| SUCCEEDED | FAILED | defensive fixture | refused: "2: the committed evidence does not classify SUCCEEDED" |
| SUCCEEDED | UNCERTAIN | defensive fixture | refused: same |
| FAILED `build-failed` | SUCCEEDED | defensive fixture | refused: "2: the build is FAILED build-failed, not SUCCEEDED" |
| FAILED | FAILED | normal workflow state | refused: same |
| UNCERTAIN `daemon-restarted` | SUCCEEDED | defensive fixture | refused: "2: the build is UNCERTAIN daemon-restarted, not SUCCEEDED" |
| UNCERTAIN | UNCERTAIN | normal workflow state | refused: same |

`TestRecoverRootCondition2EvidenceFailsClosed`: all six are defensive
fixtures with `TERMINAL` SUCCEEDED.

| Committed evidence | Result |
|---|---|
| no `EVIDENCE` and no `NOOP` record | refused: "2: no committed evidence" |
| `EVIDENCE` without its file | refused: "2: evidence: reading evidence 1: …" |
| file not matching `EVIDENCE`'s sha256 | refused: "2: evidence: evidence 1 does not match its journal record" |
| malformed (not JSON) | refused: "2: evidence: decoding evidence …" |
| unsupported schema (`…/2`) | refused: "2: evidence: evidence schema …" |
| an unknown field | refused: "2: evidence: decoding evidence …" |

`TestRecoverRootCondition2Noop`:

| No-op evidence | Kind | Result |
|---|---|---|
| a real no-op build (the production no-op workflow; `NOOP`, no `EVIDENCE`) | normal workflow state | **passes condition 2**: recovered |
| `outputValid` false | defensive fixture | refused: "2: the no-op evidence does not record a verified no-op" |
| `rootVerified` false | defensive fixture | refused: same |
| not JSON | defensive fixture | refused: same |
| file not matching `NOOP`'s sha256 | defensive fixture | refused: "2: no-op evidence: noop 1 does not match its journal record" |
| `NOOP` without its file | defensive fixture | refused: "2: no-op evidence: reading noop 1: …" |

All 19 cases passed: 7 + 6 + 6, in 3 test functions. The existing
`TestRecoverRootManager` is unchanged and passes.

### Negative controls (`go test -overlay`, `internal/buildctl/ops.go` only; the working tree never modified)

| Control | Mutation | Caught by | Valid |
|---|---|---|---|
| NC6-1, evidence classification check bypassed | `if c := hostbuild.Classify(ev); c.State != SUCCEEDED` → `if c := …; false && c.State != SUCCEEDED` | `TestRecoverRootCondition2TruthTable`: SUCCEEDED/UNCERTAIN was **recovered** (`got <nil>`); SUCCEEDED/FAILED refused at condition 4 (its evidence records no output), not condition 2. Both fail `refusedAt`'s condition-2 assertion (`ce6_test.go`, `notEligible`) | yes: compiled; the failures are the intended assertion |
| NC6-2, `TERMINAL` SUCCEEDED check bypassed | `if !v.terminal \|\| v.terminalState != SUCCEEDED` → `if false && (…)` | `TestRecoverRootCondition2TruthTable`: FAILED/SUCCEEDED and UNCERTAIN/SUCCEEDED refused only at condition 6 (retention counts SUCCEEDED builds only); FAILED/FAILED and UNCERTAIN/UNCERTAIN refused by the classification check instead. All four fail the condition-2 assertion. Also `TestRecoverRootManager` ("not SUCCEEDED": got "2: no committed evidence") | yes: compiled; intended assertion. The refusals still happened through other guards (condition 6, the classification check); the tests detect the loss of the `TERMINAL` check by pinning the condition |
| NC6-3, no-op verification bypassed | `json.Unmarshal(…) != nil \|\| !ev.OutputValid \|\| !ev.RootVerified` → `json.Unmarshal(…) != nil` | `TestRecoverRootCondition2Noop`: "output not valid" and "root not verified" were **recovered** (`got <nil>`) | yes: compiled; intended assertion ("not JSON" still refused by the kept decode check, as expected) |

Command per control: `go test -count=1 -overlay <control>.json -run
'TestRecoverRootCondition2|TestRecoverRootManager' -v ./internal/buildctl/`.
Afterwards the 76 recorded sha256s of the buildctl, hostbuild,
buildjournal and hostroots sources all matched.

Together the controls show the `TERMINAL` check, the evidence
classification check and the no-op check are each enforced, and each one
is detected if removed.

### Validation

| Command | Result |
|---|---|
| `go test -count=1 -run 'TestRecoverRootCondition2\|TestRecoverRootManager' -v ./internal/buildctl/` (after `go clean -testcache`) | EXIT 0; executed |
| `go test -count=1 ./internal/buildctl/ ./internal/hostroots/ ./internal/buildjournal/ ./internal/hostexec/ ./internal/hostbuild/` | EXIT 0; executed |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'`, run 1 | EXIT 2, not counted: first `fmt-check` (the new file, gofumpt; fixed); then, after formatting, `TestHeldFlockReal` (`internal/hostbuild/lockobs`) failed in the race pass only: "/proc/locks needed more than one read". It reads the host's `/proc/locks`, which changed between reads under load; the package doesn't depend on buildctl and passed in the plain pass of the same run |
| the same, run 2 | **EXIT 0**; 0 cached; lint 0 issues; every package ok (the `faultinject`-tagged run included in `make test`) |
| `nix flake check --no-build path:$PWD`; `nix build` of the 10 non-VM checks (every `checks.x86_64-linux` entry except `nixos-*`) | EXIT 0; EXIT 0, executed (30 derivations built, including the package build that runs the Go unit tests) |

**No VM suite was run.** Production code, the VM test and the Nix
configuration are unchanged; the new tests are unit tests in
`internal/buildctl`. The VM-tested path is the same code as before, and
the recorded-checks-3 VM evidence still applies. These are unit results:
not hardware, reboot or power-loss evidence.

### Limits

- The fixture's build root is in the env's temporary state directory
  (`hostroots.Manager{StateDir: …}`, as in every buildctl unit test), so
  condition 7's link and the evidence's recorded root link
  (`BuildRootLink`, under `GCRootsDir`) differ in these tests. Production
  doesn't compare them (condition 4 compares the evidence's recorded
  output with the registration). The real path under `GCRootsDir` is
  covered by the VM (recorded checks 3).
- `classifierVersion` is recorded in `TERMINAL` but not checked by
  `rootEligibility` or the view. After a future classifier or evidence
  schema change, older SUCCEEDED builds may be refused by condition 2:
  fail closed, consistent with the clarified wording. Upgrade policy is
  outside S8.
- C-E5 is unchanged and open.

## S8 recorded checks 5: C-E5 (real executor, production record view)

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: C-E5 only. **Test code and documentation only: one new test file,
`internal/buildctl/ce5_test.go`; no production, Nix, VM test or other
test change.** Result: C-E5 passed (U, its required level); S8 35 →
**36/42**. The criterion is unchanged: "the record's `classification` =
`Classify` of the committed file = `TERMINAL`". C-E1, C-E6 and every
other row are unchanged.

### Test architecture

Each case runs the real buildctl workflow with `Manager.Exec` set to the
real `hostexec.Executor`.

**Production code exercised, unchanged:**
- the buildctl workflow: admission, plan, input roots, `FINAL_CHECK`,
  `BUILDING`, then `Exec.Realize`;
- the executor: preconditions; the build-root intent and its identity
  check against the registered `hostbuild.BuildRootLink(id)` under the
  fixed `GCRootsDir`; the start gate, monitor and T2–T4 window; the
  evidence snapshot; `EncodeEvidence`; the immutable evidence file;
  `EVIDENCE{n, sha256}`; `TERMINAL` = `Classify`; `STATE`;
- the journal API and its persistence;
- the record view: `Manager.Show` → `recordOf` (`readCommitted`'s hash
  check, `DecodeEvidence`, `Classify`).

**Test doubles, only at external boundaries:**
- **Nix** (`ce5Nix`, `ce5Proc`): the client process, its internal-json
  stream and exit; on release the output becomes valid. For the
  daemon-restarted case, the fake Nix's daemon invocation changes before
  the post-exit attestation.
- **Host observer** (`ce5Observer`): the daemon cgroup idle, T4
  established.
- **Attestation** comes from the env's fake Nix. **Domain** is the
  Manager's own admission, as `buildwire.go` wires it.
- **`Readlink`** of the printed root: the output, once the client has
  built it, as Nix's `--add-root` link reads.
- **The executor's roots interface** (`ce5Roots`):
  - Input links go to the env's real `hostroots.Manager` (temporary
    state directory): `InputLink`, `Verify`, and `Release` of input roots
    are production code.
  - For the build root it returns the exact production
    `hostbuild.BuildRootLink(id)`, journals `ROOT_INTENT` and
    `ROOT_CREATED` through the journal API (as hostexec's own unit tests
    do), and reports that root as verified once created.
  - It never touches the filesystem under `GCRootsDir` and never hands a
    build-root link to the real manager, which acts on journaled links.
  - The test runs only where `/var/lib/strata-controller` does not exist
    (it skips otherwise) and asserts that the directory is still absent
    afterwards.

Why this boundary is acceptable for C-E5: C-E5's subject is the path from
the committed evidence to the record view. Physical root registration is
not read by the view's classification. The evidence's root fields come
from the registration (the production link string) and from `Readlink`,
both modeled as production sees them. `GCRootsDir`, root identity
validation, the journal's intent and completion records, and the
executor's evidence, `TERMINAL` and commit logic are all unchanged.
Physical registration under `GCRootsDir` is covered by the VM suite
(recorded checks 3).

### Cases

`TestRecordViewClassificationEqualsCommittedEvidence`. For each case the
test:
1. reads the journal: exactly one `EVIDENCE` and one `TERMINAL` record,
   step `realization`, with `TERMINAL.evidence = n`;
2. reads `evidence/<n>.json` itself and checks its sha256 against
   `EVIDENCE`;
3. decodes it with `DecodeEvidence` and classifies it with `Classify`. This
   expected value is computed independently of the record view;
4. checks the expected value is the case's row, and that it equals
   `TERMINAL`'s state and outcome;
5. calls `Manager.Show(id)` and asserts:
   - the classification is not null;
   - it **deep-equals** the expected value (state, outcome, row and
     reasons);
   - the record's state and outcome equal `TERMINAL`'s;
   - the record's evidence is exactly `{realization, n, sha256}` of the
     committed `EVIDENCE` record.

| Case | `TERMINAL` | `Classify` of the committed file = record classification |
|---|---|---|
| SUCCEEDED | SUCCEEDED `built` | SUCCEEDED `built`, row 5 |
| FAILED (Nix exits 1, no output) | FAILED `build-failed` | FAILED `build-failed`, row 10 |
| UNCERTAIN (the daemon restarted before the post-exit attestation) | UNCERTAIN `daemon-restarted` | UNCERTAIN `daemon-restarted`, row 4 |

`TestRecordViewClassificationUntrustedEvidence` (required: hash
mismatch; additional: file removed) checks the view's contract when the
committed file can't be trusted. After the real executor commits, the
file is overwritten with other bytes, or removed, outside Strata. Then:
- the record's classification is **null**, never a classification of
  other bytes;
- its evidence still names the committed `EVIDENCE` record;
- state and outcome are still `TERMINAL`'s.

Malformed or unsupported evidence with a *matching* recorded hash cannot
be produced here without forging the `EVIDENCE` record, so it is not
tested for the view. The view's decode-failure branch is the same
`DecodeEvidence` call whose rejections `ce6_test.go` covers for P6.

All 5 subtests passed.

### Negative controls (`go test -overlay` of `internal/buildctl/view.go`; the working tree never modified)

Every control compiled; none is an equivalent mutation. Command for
each: `go test -count=1 -overlay <control>.json -run
'TestRecordViewClassification' -v ./internal/buildctl/`. Afterwards all
229 recorded `internal/**/*.go` sha256s matched.

| Control | Mutation (after `c := hostbuild.Classify(ev)` unless noted) | Result |
|---|---|---|
| **NC-A** (mandatory) | `c.Outcome += "-nc"` | **caught**, all 3 outcomes, at the deep-equality assertion (`ce5_test.go`), e.g. `hb-…: record classification {SUCCEEDED built-nc 5 []}, Classify(committed evidence) {SUCCEEDED built 5 []}`. The same mutation was not caught by any Go unit test before (recorded checks 3) |
| classification omitted | `r.Class = &c` → `_ = c` | caught, all 3, at the not-null assertion |
| wrong evidence number | `EvidenceView{…, N: v.evidenceN + 1, …}` | caught, all 3 at the evidence assertion; also both untrusted-evidence cases |
| classification inconsistent with `TERMINAL` | `c.State = hostbuild.StateSucceeded` | caught for FAILED and UNCERTAIN at the deep-equality assertion; SUCCEEDED unchanged by it, so passing is correct |
| row only | `c.Row++` | caught, all 3, by the deep equality (a state and outcome comparison alone would miss it) |

### Validation

| Command | Result |
|---|---|
| `go clean -testcache`; `go test -count=1 -run 'TestRecordViewClassification' -v ./internal/buildctl/` | EXIT 0; executed; 5 subtests passed |
| `go test -count=1 ./internal/buildctl/` | EXIT 0; executed |
| `nix develop -c sh -c 'go clean -testcache && make fmt-check lint test test-race'`, run 1 | EXIT 2, not counted: lint (misspell: "modelled" in a comment of the new file; fixed) |
| the same, run 2 | **EXIT 0**; 0 cached; lint 0 issues; every package ok (the `faultinject`-tagged run included in `make test`). The host-dependent `lockobs` failure of recorded checks 4 did not recur |
| `nix flake check --no-build path:$PWD`; `nix build` of the 10 non-VM checks (every `checks.x86_64-linux` entry except `nixos-*`) | EXIT 0; EXIT 0, executed (30 derivations built, including the package build that runs the Go unit tests) |

**No VM suite was run.** Production code, the VM test and the Nix
configuration are unchanged; the new tests are unit tests. These are unit
results: not hardware, reboot or power-loss evidence.

### Limits

- The build root's physical registration and release under `GCRootsDir`
  are not exercised here: the roots double replaces them, so the record's
  root reports and `rootRelease` in these tests do not reflect production
  root behaviour. That is not C-E5's subject; the VM covers it.
- The executor runs with its default clock and window settings; the
  window ends quickly because the observer reports idle.

## S8 recorded checks 6: MON2 (violation event, unit and VM)

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
Scope: S8-MON2's approved criterion (S8/C criteria §1.5, unchanged:
"unapproved derivation built" → "a `MONITOR` violation event; not
SUCCEEDED"; U, V), with the owner's decision **Q-MON2** on the division
of evidence. **Test code only**: a new unit test, the existing
`nixos-host-exec` scenario strengthened, and a read-only `classify`
command in the test-only driver `tools/execprobe` (not part of the
strata package, never used by production code). No production, monitor,
classifier, evidence, journal, admission or root change. Result: MON2
passed (U + VM); S8 36 → **37/42**. MON1, C-E3, S5, S8-M13 and C-E7 are
unchanged.

### Owner decision Q-MON2

- **Unit:** an actual unapproved **build start** through the real
  executor; its violation event asserted.
- **VM:** the production **missing-list guard**, which identifies the
  unapproved derivation from Nix's missing list and kills the client
  **before any unapproved build start**; its violation event asserted.
  The VM scenario is not described as an unapproved derivation being
  built.

### Production behaviour asserted (unchanged)

`Realize` (`hostexec/executor.go`): on the stream's first violation,
`readStream` reports `violation`; the executor kills the client
(`killReason` `violation`) and, after `CLIENT_EXIT`, journals
`MONITOR {event}` records: `violation` (the kill trigger), `kill:
violation`, and `final: <monitor.status> <monitor.violation>` (truncated
to 512 bytes), all of step `realization`, before the evidence commit.
The evidence's `monitor.violation` names the check that fired: the
build-start check (`record N: build start of <drv>, not in the approved
build set`) or the missing-list check (`record N: missing list [...]
differs from the approved build set`, `missingListMatches` false).

### Unit: `TestMON2UnapprovedBuildStart` (`internal/hostexec/mon2_test.go`)

The production executor, monitor (`StreamMonitor`), journal, evidence
encoder and writer, decoder and `Classify`; test doubles only for the Nix
client process (stream, exit), the observer, the attestation and the
roots (the package's existing `newEnv`).

- Fixture: Nix's missing list is exactly B = {top} (the missing-list
  guard passes), then one build start, of `dep` (not in B). The fixture is
  checked before use.
- Asserted (`unapproved build start`):
  - the committed evidence: `monitor.violation` = the build start of
    `dep`; `missingListMatches` true (only the build-start check fired);
    `killReason` `violation`; the client killed and dead by signal;
    `monitor.log` is the monitored stream and its SHA-256 is the
    evidence's `monitor.evidenceSha256`;
  - the `MONITOR` records exactly `[realization violation, realization
    kill: violation, realization final: complete <the committed
    violation>]`; the records from `CLIENT_EXIT` to `TERMINAL` exactly
    `CLIENT_EXIT MONITOR MONITOR MONITOR ROOT_FAILED EVIDENCE`;
  - independent evidence check (`mon2ReadCommitted`, test code): exactly
    one `EVIDENCE` and one `TERMINAL`, both of step `realization`;
    `EVIDENCE.n` = 1 = `TERMINAL.evidence`; `evidence/1.json` read, its
    SHA-256 = `EVIDENCE.sha256`; decoded by `hostbuild.DecodeEvidence`;
  - `Classify` of it = the constant FAILED `policy-violation` row 8
    (never derived from `TERMINAL`, `Realize`'s result or the record
    view); `TERMINAL{state, outcome}` = it; `Realize`'s result
    deep-equals it; never SUCCEEDED.
- `approved twin`: the same stream with top's build start: SUCCEEDED
  built (row 5), the only `MONITOR` event `final: complete `, no
  violation, no kill: the events are specific to the violation.

### VM: `nixos-host-exec` "unexpected build activity" (strengthened)

The existing scenario (unchanged: the rooted input `dep` deleted while
the probe is paused after the durable `GATE`, so Nix's real missing list
is {top, dep} ≠ B = {top}) and its existing assertions are kept. Added:

- the committed violation is the missing-list check's (`record …`,
  `missing list [`, no `build start`);
- the journal's `MONITOR` records exactly `[realization violation,
  realization kill: violation, realization final: <status> <the
  committed violation>]`, after `CLIENT_EXIT`, consecutive, before
  `EVIDENCE`;
- exactly one `EVIDENCE` and one `TERMINAL` (step `realization`,
  `n` = 1 = `TERMINAL.evidence`); `evidence/1.json`'s `sha256sum` =
  `EVIDENCE.sha256`;
- the file classified by the production decoder and `Classify` through
  the new test-only `execprobe classify FILE SHA256` (read-only: the file,
  its SHA-256 checked against the argument, `DecodeEvidence`, `Classify`;
  no journal access): FAILED `policy-violation` row 8; `TERMINAL{state,
  outcome}` = it; the realize result = it; its `killReason` `violation`
  and `monitor` = the file's.
- Printed, not asserted: the number of build-start records of `dep` in
  `monitor.log` (0 in the recorded run).

Observed (positive run): events `["violation", "kill: violation",
"final: complete record 5: missing list [<top-u.drv> <dep-u.drv>]
differs from the approved build set"]`; classify FAILED
`policy-violation` row 8, `missingListMatches` false, `buildStarts` 0;
0 build-start records of `dep`.

### Negative controls

Overlays (`go test -overlay`) or an isolated copy of the tree under
`/tmp`; the working tree never mutated; hashes verified afterwards.

| Control | Mutation | Result |
|---|---|---|
| NC-MON2-U | `executor.go`: the `violation` `MONITOR` event skipped (`if e == "kill: " \|\| e == "violation"`) | **caught**: only the event assertions failed (events `[kill: violation, final: …]`; records `CLIENT_EXIT MONITOR MONITOR ROOT_FAILED EVIDENCE`); every classification and evidence assertion still passed |
| NC-MON2-U2 | `executor.go`: the final event without the violation text | **caught**: only the event assertion |
| NC-MON2-U3 | `monitor.go`: an unapproved build start counted instead of violating | **caught**: no violation, no kill, FAILED `build-failed` row 10 |
| NC-MON2-V | NC-MON2-U's mutation, in an isolated copy (`/tmp/mon2/ncv`: the tree without `.git`; differing only by the mutation and by omitting `mon2_test.go`, which would otherwise fail the package's check phase first) | **caught**: built (package check phase included) and ran; every earlier subtest passed; "unexpected build activity" failed at the new `MONITOR events` assertion (`[['realization', 'kill: violation'], ['realization', 'final: …']]`), after its existing assertions passed (FAILED `policy-violation` row 8) |

All compiled; none equivalent.

### Verification

| Command | Exit | Notes |
|---|---|---|
| `go test -count=1 -run TestMON2 -v ./internal/hostexec/` | 0 | both subtests passed |
| the three unit controls (overlays) | 1 each | caught as above |
| `go test -count=1 ./internal/hostexec/ ./tools/...` | 0 | executed |
| `go clean -testcache && make fmt-check lint test test-race` | 0 | 0 cached; lint 0 issues; 70 packages ok; includes the `faultinject` runs (plain and race) |
| `nix flake check --no-build path:$PWD` | 0 | |
| `nix build path:$PWD#checks.x86_64-linux.nixos-host-exec` (run 1, before the documentation edits) | 0 | **executed** (24 derivations built, the strata package's check phase included); all 15 subtests passed, MON2's included |
| NC-MON2-V (`nix build path:/tmp/mon2/ncv#…nixos-host-exec`) | 1 | executed; caught as above |
| `nix build path:$PWD#checks.x86_64-linux.nixos-host-exec` (run 2, after the proposal, addendum and this section's first version) | 0 | **executed** (7 derivations built: the VM system embeds the flake source, so the documentation edits changed its derivation); all 15 subtests passed, MON2's included (events and classification as run 1; `monitor.records` 5, run 1: 8, the records read after the kill differ) |
| `make nix-check-novm` | 2 | **not a product failure**: it evaluates the git flake `.#`, which excludes this working tree's untracked source files (`internal/buildjournal/outcome.go` and others), so the package doesn't compile there; unchanged by this slice |
| `nix flake check --all-systems --no-build path:$PWD`; the same 10 non-VM checks built by `path:$PWD#checks.x86_64-linux.<name>` | 0, 0 | executed (29 derivations built) |

This table row set was the last edit, after run 2: documentation only;
the Go sources and the VM test script run 2 executed are the final ones.

### Limits

- The VM scenario detects the unapproved derivation from Nix's missing
  list, before any unapproved build start; it does not show one being
  built. An actual unapproved build start is unit level only (Q-MON2): in
  a real VM the missing-list guard fires first.
- `execprobe classify` is test-only code; the classification it prints is
  the production `DecodeEvidence` and `Classify`.
- Process kills in one boot; not physical power loss or hardware. The
  uid 0 `TestTargetStateFailsClosed` limitation is unchanged.

### Remaining open rows

MON1 (owner decision pending: its pass condition versus the observed
row 12; *subsequently decided, Option A, and passed: "S8 recorded checks 8: MON1 (owner decision Option A)"*), C-E3 (U and V; the shutdown path's likely row 1, read-only
investigation); S5 withheld; S8-M13 excluded; C-E7 unassigned. The design
addendum's §18 is still marked stale; FS2 has no repository status.

## C-E3 Step 0: graceful-shutdown classification (diagnostic only)

*Later (2026-12-22):* the production fix and C-E3's acceptance are in "S8
recorded checks 7" below. This section is kept unchanged as the record of
the unfixed path; its observations describe the code before that fix.

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved).
**Step 0 diagnostic evidence, not acceptance evidence: C-E3 stays open
(S8 37/42); its criterion, U-BOOT1 and the BOOT criteria are unchanged;
no production change was made.** Test code only:
`internal/hostexec/ce3_step0_test.go`,
`internal/hostroots/ce3_step0_test.go`.

### Observed (executed, unit)

A controller shutdown (the cancellation of the context buildctl passes to
`Realize`) during an active build, through the production executor, with
the output validity check going through the production `RunnerNix` and
`nixexec.Runner` down to `exec.CommandContext` (only the `nix`/`nix-store`
binaries are a test script):

- the client is killed (`killReason` `shutdown`), the stream drained,
  `CLIENT_EXIT` journaled, `monitor.status` = `interrupted`, `MONITOR`
  `kill: shutdown`, `final: interrupted `;
- `CheckValidity` receives the cancelled context and fails before
  `nix-store` runs (`nixexec.ErrIncomplete`, "cancelled"; the script's log
  is empty), so `output.valid` is **not recorded**;
- `CompleteBuildRoot` receives the cancelled context: an absent link is
  `ROOT_FAILED` (no Nix call); a link the client created fails
  verification on the cancelled context, `(false, nil)`, nothing
  journaled, the intent unresolved, link and automatic entry kept
  (`TestCE3Step0CompleteBuildRootCancelled`, on the real
  `hostroots.Manager`; a live retry gives `ROOT_CREATED`); `root.verified`
  = false (recorded);
- the evidence is committed (one `EVIDENCE`, n = 1; the file read, its
  SHA-256 checked, decoded by the production decoder) and classified
  **UNCERTAIN `evidence-incomplete`, row 1, reasons `[output.valid]`** —
  not C-E3's row 3. `TERMINAL` = that classification = `Realize`'s result;
  never SUCCEEDED; no root released; admission blocked
  (`unresolved-uncertain`).
- Counterfactual (classifier only, on a copy of the committed evidence):
  with `output.valid` recorded, false or true, the same evidence is row 3
  UNCERTAIN `monitor-interrupted`. The unrecorded validity alone
  separates the observed row 1 from C-E3's row 3 (row 1 is checked before
  row 3).

`TestRealizeShutdown` gives row 3 because its fake `CheckValidity`
ignores the context (and its roots double verifies): it doesn't exercise
the production context handling. It is kept unchanged.

### Negative controls (overlays; hashes verified afterwards)

| Control | Mutation | Result |
|---|---|---|
| NC-1 | the test's validity boundary ignores cancellation (`context.Background()`, as `TestRealizeShutdown`'s fake) | caught: nix-store ran, `output.valid` true, row 3; the pinned row-1 assertions failed |
| NC-2 | `executor.go`: the `interrupted` assignment removed | caught by the `monitor.status` and `MONITOR` assertions only: the classification stayed row 1 (row 1 masks the monitor status) |
| NC-3 | `executor.go`: `CheckValidity` given `context.WithoutCancel(ctx)` (overlay only; not a fix) | caught: row 3 `monitor-interrupted`; the validity check ran |

### Limits

- Unit level only. The C-E3 VM criterion (a graceful controller stop
  during a real build) is **untested**; nothing here is VM evidence.
- The client process, stream, observer, attestation and roots are test
  doubles (the roots double's cancelled-context behaviour is the real
  Manager's, established in hostroots).
- A candidate production fix (an uncancelled, bounded context for the
  post-kill output and build-root checks) is a separate owner decision;
  not implemented.

## S8 recorded checks 7: C-E3 (graceful-shutdown fix and acceptance)

Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work preserved; no
commit or push). Follows "C-E3 Step 0" (above), which is kept unchanged as
the historical record of the defect: before this change a graceful
shutdown during an active build committed **row 1 UNCERTAIN
`evidence-incomplete` `[output.valid]`**, because the cancelled
controller context reached `nix-store --check-validity` through
`exec.CommandContext` and the check failed before `nix-store` ran. C-E3's
criterion (row 3 UNCERTAIN `monitor-interrupted`, never SUCCEEDED) is
**unchanged**; it was not amended to accept row 1.

### Production change (one file, `internal/hostexec/executor.go`)

In `Realize`, after the client has been reaped, the window observed and
the gate released, the two post-exit checks — the output validity check
(`x.Nix.CheckValidity`) and the build-root completion
(`x.Roots.CompleteBuildRoot`, whose verification makes Nix calls) — are
given `context.WithoutCancel(ctx)` instead of the controller's context.
Nothing else changed: the build client, the start gate, the stream
monitor, the deadline/shutdown kill, the window (already uninterruptible),
the evidence commit, `Classify`, the journal records and their meanings,
the root release decision (SUCCEEDED/FAILED only), admission, recovery,
`Resolve` and every timeout value are as before.

Why it is safe:

- The checks run only after `proc.Wait()` has reaped the client in every
  path (a shutdown's kill included): they observe a stopped build and
  start no builder.
- A check that fails or times out is still recorded as **unverified**:
  `output.valid` stays absent (`nil`) on any `CheckValidity` error, so
  `Classify` row 1 applies; a failed verification leaves
  `CompleteBuildRoot` at `(false, nil)` with nothing journaled (the
  intent unresolved, preserved for recovery); no record is manufactured;
  nothing is released (UNCERTAIN releases nothing).
- The values of the context are kept (`WithoutCancel`); only its
  cancellation and deadline are dropped. The controller's context has no
  deadline on this path (buildctl passes the controller's base context).

### Timeout semantics (from the code; no new timeout, no global change)

`context.WithoutCancel` removes cancellation and deadline, so the bound
comes from the runner, not from the parent context:

| Operation in the post-exit path | Nix processes | Per-process bound (enforced) |
|---|---|---|
| `CheckValidity(output)` (executor) | 1 (`nix-store --check-validity`) | `nixexec.execSpec`: `context.WithTimeout(ctx, Runner.Timeout)`, default **2 min** (production sets none), then `cmd.WaitDelay` **5 s** for the pipes after the kill |
| `CompleteBuildRoot`, link absent | 0 (`ROOT_FAILED` not-created) | — |
| `CompleteBuildRoot`, own link | 2 (`Verify`: `--check-validity`, then `--query --roots`), each as above; `publishDurably` and the automatic-entry check are filesystem calls | as above |
| `Client()` (guard 6) | 0 here (checked once per runner, before the build, by the preconditions) | — |

- At most **3** Nix processes run after the kill; **no retries**, no
  nested calls; the maximum is therefore 3 × (2 min + 5 s) = **6 min 15
  s** for the post-exit checks, after the window (bound
  `WindowBound` = 120 s, unchanged).
- Each `run` takes the nixGate `Shared`; `Gate.Hold` is not context-aware.
  The only `Exclusive` holders are an executor's own window (released
  before these checks; one build client at a time) and a resolve window
  (bounded by the same `WindowBound`). This wait is not new.
- The controller unit sets no `TimeoutStopSec`; the effective value is
  systemd's default, **90 s** (asserted in the VM: `TimeoutStopUSec` =
  `1min 30s`). A shutdown whose window and checks exceed it is killed by
  systemd before `EVIDENCE`; the next start settles it by Path B (row 2,
  roots kept, admission blocked), which U-BOOT1 accepts. The stop timeout
  was **not** changed.
- Unit evidence of the bound: with `Runner.Timeout` = 300 ms and a
  `nix-store` that blocks, each check ends at the runner's timeout
  (`ErrIncomplete` "timed out after 300ms", not a cancellation) and
  `Realize` returns in ~0.35 s (one check) or ~0.65 s (two); NC-3 below.

### Unit evidence (executed)

`internal/hostexec/ce3_step0_test.go` (extended) — the real `Executor`,
monitor, journal, evidence writer/decoder and `Classify`; the validity
check through the production `RunnerNix` and `nixexec.Runner` to
`exec.CommandContext` with the runner's timeout; only `nix`/`nix-store`
are a test script (modes valid, invalid, fail, hang). Doubles: the build
client process (scripted stream and exit), observer, attestation, `Client`
and the roots; the roots double's `CompleteBuildRoot` makes
`Manager.Verify`'s two Nix calls through the same real runner and context
(failure → `(false, nil)`, nothing journaled; absent link → `ROOT_FAILED`
without Nix), and the real `hostroots.Manager` is exercised with the same
contexts in hostroots. The controller context is cancelled while the build
is active (after the missing list and the build start, before its stop);
every case asserts: `killReason` shutdown, client killed, `monitor.status`
interrupted, `MONITOR` `kill: shutdown` / `final: interrupted `, the
checks' context not cancelled, exactly one `EVIDENCE` and one `TERMINAL`
(the file read, SHA-256 checked, decoded), `TERMINAL` = `Classify`(file) =
`Realize`'s result, UNCERTAIN, never SUCCEEDED, no root released,
admission blocked by the build.

| Test / case | Script | Recorded | Classification | Records from `CLIENT_EXIT` |
|---|---|---|---|---|
| `TestCE3Step0ShutdownDiagnostic` link absent (Step 0 scenario) | valid | `output.valid` true, `root.verified` false | **row 3** `monitor-interrupted` | … `ROOT_FAILED` `EVIDENCE` `TERMINAL` `STATE` |
| `TestCE3Step0ShutdownDiagnostic` link present | valid | true, true | **row 3** | … `ROOT_CREATED` … |
| A1 output not valid, link absent (the killed build) | invalid | false, false | **row 3** | … `ROOT_FAILED` … |
| A2 output valid, link present, verified | valid | true, true | **row 3** (UNCERTAIN; nothing released) | … `ROOT_CREATED` … |
| B1 validity times out, link absent | hang, 300 ms | absent, false | row 1 `[output.valid]` | … `ROOT_FAILED` … |
| B2 validity times out, link present (verification too) | hang, 300 ms | absent, false | row 1 | no root record (intent unresolved) |
| B3 validity fails (exit 3), link present | fail | absent, false | row 1 | no root record |
| B4 roots query times out, link present | query hang | true, false | row 3 | no root record |

The Step 0 test keeps its harness and its shared assertions; its pinned
pre-fix observation (validity on the cancelled context, `nix-store` not
run, row 1) was replaced by the fixed result, and the counterfactual now
also checks that removing `output.valid` gives Step 0's row 1. Step 0's
row-1 result is still asserted where it now belongs — a check that times
out or fails (B1–B3) — and is reproduced exactly by NC-1.
`TestRealizeShutdown` is unchanged and passes.

`internal/hostroots/ce3_step0_test.go` (extended):
`TestCE3Step0CompleteBuildRootCancelled` unchanged (the Manager on a
cancelled context: unresolved, nothing journaled; a live retry
`ROOT_CREATED`). New `TestCE3CompleteBuildRootDetached`: the real
`Manager.CompleteBuildRoot` given `context.WithoutCancel` of a cancelled
context (what the executor now passes), its `CheckValidity` and
`QueryRoots` through the real `nixexec.Runner` (300 ms timeout; script):
present link → `ROOT_CREATED`; validity times out, roots query times out,
path not valid → `(false, nil)`, records unchanged (intent unresolved),
link and automatic entry kept (each timeout ~0.3 s); then a live completion (the
recovery path) → `ROOT_CREATED`; absent link → `ROOT_FAILED`, no
`nix-store` run.

### Negative controls (overlays, `go test -overlay`; all compiled)

| Control | Mutation | Caught by |
|---|---|---|
| NC-1 | `executor.go`: the cancelled `ctx` passed to `CheckValidity` again | every hostexec case: "CheckValidity context [context canceled]"; Step 0's row 1 `[output.valid]` instead of row 3; `nix-store` not run; B: a cancellation instead of the runner's timeout |
| NC-2 | `executor.go`: the cancelled `ctx` passed to `CompleteBuildRoot` | every hostexec case: "CompleteBuildRoot context [context canceled]"; link present: no `ROOT_CREATED`, `root.verified` false, `nix-store` runs |
| NC-3 | `nixexec.go` `execSpec`: `WithTimeout` → `WithCancel` (no finite timeout) | hostexec B1, B2, B4: "Realize did not return within 20s … unbounded"; hostroots both timeout cases: "CompleteBuildRoot did not return within 20s" |
| NC-4 | `executor.go`: a failed validity check recorded as valid | B1–B3: `output.valid` true and row 3 instead of absent and row 1 |
| NC-4r | `buildroot.go`: a failed verification ignored (→ `ROOT_CREATED`) | hostroots: Step 0 cancelled case and the three detached failure cases (`ROOT_CREATED` written, `true`); not by hostexec (its roots are a double) |
| NC-5 | `executor.go` `terminal`: UNCERTAIN releases the input and build roots | every hostexec case: "roots released [[input build]]" |
| NC-5a | `admission.go`: an unresolved UNCERTAIN build no longer blocks | every hostexec case: "admission {State:open …}" |

### VM evidence (`nixos-host-build`, full controller, test package)

Two new subtests in `nix/tests/nixos/host-build.nix` (after S8-R8; the
`!production && !boot` segment), through the production service, API,
CLI, executor and Nix daemon; the stop is `systemctl stop
strata-controller.service` (SIGTERM; the controller's own signal handling
cancels its context; `Controller.Run` → `Builds.Shutdown` waits for the
build). Before each stop the build is shown genuinely active: the GATE's
client alive with the GATE's pid and start ticks, its argv `nix-store
--realise <top>.drv!out`, accepted by the daemon; top's builder (`sleep
47`) running; the journal ending in `GATE_RELEASED` (no `CLIENT_EXIT`, no
`TERMINAL`); the GATE's invocation = the unit's. The effective stop
timeout is asserted: `TimeoutStopUSec` = `1min 30s` (systemd's default;
the unit sets none; unchanged).

**(a) Committed evidence** — "S8 C-E3 (a): graceful controller stop
during an active build, the post-kill checks completing …". Run 1
(iteration, before the documentation): the stop took **260 ms**; unit
`Result` `success`, `ExecMainCode` 1 / status 0 (the controller exited by
itself; no "timed out" in the unit's log); the controller and the client
gone. Records written by the stopping process during the stop (timestamps
within the stop, this boot): `CLIENT_EXIT {signal: killed}`, `MONITOR`
`kill: shutdown`, `MONITOR` `final: interrupted `, `ROOT_FAILED
{not-created}`, `EVIDENCE {n: 1}`, `TERMINAL {UNCERTAIN,
monitor-interrupted, evidence 1}`, `STATE BUILDING → UNCERTAIN`. The
evidence file (SHA-256 = `EVIDENCE`'s): `controllerInvocation` = the
stopped unit's invocation, `controllerRestartedBeforeEvidenceComplete`
false, `killReason` `shutdown`, `t1` Path A signal killed,
`monitor.status` `interrupted`, **`output.valid` false** (recorded;
equal to `nix-store --check-validity` of the output afterwards),
`root.verified` false. After a restart: no `PATH_B`, one `EVIDENCE`, one
`TERMINAL`, the records unchanged (a `RECOVERY` record-regenerated
allowed); the record view's classification (the file read with its
committed SHA-256, decoded and classified by the production code,
`ce1_assert`) = `TERMINAL` = **UNCERTAIN `monitor-interrupted`, row 3**;
never SUCCEEDED; roots withheld (input `created`, Nix roots, not
deletable; build `failed`, no link); admission blocked by the build; a new
build refused `refused-orphan-build`, nothing created. Cleanup: a resolve
reopens admission (outcome kept).

**(b) Controller killed before the evidence commit (Path B)** — "S8 C-E3
(b) Path B: graceful stop … whose window outlasts systemd's stop timeout
…". Deterministic, without fault injection: a second daemon build
(`hb-busy`, `sleep 900`) keeps T2/T3 unestablished, so the window runs to
its 120 s bound, past the 90 s stop timeout. Run 1: the stop took
**90.2 s**; `Result` `timeout`; the unit's log: "State 'stop-sigterm'
timed out. Killing.", "Killing process … with signal SIGKILL", "Failed
with result 'timeout'". Records at the kill: `CLIENT_EXIT` (run 1
`{signal: killed}`; a later run `{status: 1}`, see Limits), `MONITOR`
`kill: shutdown`, `MONITOR` `final: interrupted `
(the graceful part ran), then nothing: no build-root record, no evidence
file, no `EVIDENCE`. After the busy build is stopped, the next start:
`PATH_B` (recorded invocation = the killed unit's, a new invocation, same
boot; b1–b4 true, b5 clean), `EVIDENCE {n: 1}` (the restart flag true,
`t1` Path B), `TERMINAL {UNCERTAIN, controller-restart}`, `STATE`, a
`RECOVERY`; the record view's classification = `TERMINAL` = **row 2**;
never SUCCEEDED; roots withheld (input `created`; the build-root intent
`unresolved`, no `ROOT_FAILED`/`ROOT_MISSING`/`ROOT_MISMATCH`, no link);
admission blocked; a new build refused; a second start changes nothing.
Cleanup: a resolve.

**VM negative control (VM NC-1).** The same suite built from a scratch
copy of the tree with only `executor.go` reverted to the cancelled
context for `CheckValidity` (NC-1's overlay file; the repository's tree
untouched): EXIT 1, failing in "S8 C-E3 (a)" at the `output.valid`
assertion (`valid: None`). The stop was graceful (210 ms, `Result`
`success`) and the committed `TERMINAL` was UNCERTAIN
**`evidence-incomplete`** with `output.valid` null — Step 0's row 1,
now observed in the full controller under systemd, and rejected by the
test. So (a) distinguishes the fixed from the unfixed path.

Classes kept distinct: (a) is a graceful stop that completed (C-E3's
committed-evidence path); (b) is systemd's forced termination after a
graceful stop began, recovered by Path B (C-E4's path; U-BOOT1's second
accepted outcome); neither is a same-boot hard kill (S8-R3) or a reboot
(S8-BOOT). (b) is not credited as C-E3's row-3 evidence; it shows the
safe outcome when the stop timeout cuts the shutdown short.

### Regression and validation (final tree)

Executed, in this order (logs kept under `/tmp/ce3fix/`):

| Check | Result |
|---|---|
| Focused C-E3 tests, uncached (`go test -count=1 -run 'TestCE3\|TestRealizeShutdown'`, hostexec and hostroots) | PASS |
| `go clean -testcache && make fmt-check lint test test-race` run 1 | **EXIT 2**: lint, 2 × nolintlint (unused `//nolint:wrapcheck` in the new hostroots test); fixed (directives removed) |
| the same, run 2 | EXIT 0: 0 lint issues, 70 packages ok, 0 cached; the faultinject runs, plain and `-race`, included |
| Unit negative controls NC-1–NC-5a (overlays) | 7/7 compiled, 7/7 caught (above) |
| `nix flake check --no-build path:$PWD`; `--all-systems` | EXIT 0; EXIT 0 |
| `nixos-host-build` run 1 (iteration, before the documentation) | EXIT 0, executed (22 derivations built), 61 subtests, C-E3 (a) and (b) included |
| VM NC-1 (scratch copy, fix reverted) | EXIT 1 at C-E3 (a), as intended (above) |
| Regression VM suites, sequential, on the tree with this section's text not yet final: `nixos-host-exec` (MON1–MON12 VM, MON2 included) | EXIT 0, executed (24 built), 15 subtests |
| `nixos-host-roots` | EXIT 0, executed (34 built), 31 subtests |
| `nixos-host-build-prod` (production package) | EXIT 0, executed (34 built), 11 subtests |
| `nixos-host-boot` (S8-BOOT1–BOOT4) | EXIT 0, executed (20 built), 15 subtests |
| `nixos-host-build` run 2 (R1–R12, G1/G2, C-E1, C-E2, C-E6's reachable states, R8, C-E3) | EXIT 0, executed (7 built), 61 subtests; C-E3 (a) 263 ms `success`, row 3; (b) 90.1 s `timeout`, Path B row 2 |
| The 10 non-VM checks (`actions-lint build examples go-fmt go-lint installer-system module-eval nix-fmt nix-lint reference-host`), one `nix build`, its own exit status | EXIT 0 (31 derivations built) |

After this table was written (a documentation change, which changes the
VM derivations, whose systems embed the flake source), `make` (EXIT 0, 0
issues, 70 ok, 0 cached) and `nixos-host-build` run 3 (EXIT 0, 61
subtests; (a) 291 ms row 3, (b) 90.1 s Path B row 2) were run again; run
3's (b) showed the `CLIENT_EXIT {status: 1}` variant (Limits), and (a)'s
`CLIENT_EXIT` assertion was relaxed to accept it. The C-E3 acceptance run
on the final tree (run 4) is reported in this increment's final report,
not here.
The other VM suites were not re-run after this text: the tree they ran on
differs from the final one only in this section.

Unit regression coverage in `make test`/`test-race`: C-E5
(`TestRecordViewClassification…`), C-E6 (`TestRecoverRootCondition2…`),
MON (`TestMON2UnapprovedBuildStart`, the classifier and monitor tests),
R9–R12 units, G3, `TestRealizeShutdown`, `TestRealizeDeadline` and every
other existing test, unchanged and passing. U-BOOT1 (a graceful reboot
during a build) has no test: not run.

### Limits

- VM evidence is a QEMU guest with the full controller under systemd; not
  physical hardware, not power loss.
- **Finding (pre-existing, not fixed; owner follow-up):** the unit has no
  `KillMode`, so systemd's stop sends SIGTERM to every process of the
  controller's cgroup, the `nix-store` build client included. In a run of
  (b) the client exited by itself with status 1 (Nix's interrupt
  handling) before the controller's SIGKILL; the controller had still
  registered the shutdown (`kill: shutdown`, `killReason` `shutdown`),
  so the monitor status was `interrupted`. The executor's shutdown flag
  is set only if the context's cancellation is observed before the
  client's stream ends and it is reaped; if the client's own exit won
  that race, the evidence would not be marked `interrupted` and could
  classify by the client's exit (for example FAILED) instead of row 3.
  Not observed in any run; not tested; never SUCCEEDED by construction
  of the stream (no successful build stop), but not proven here. (a)'s
  `CLIENT_EXIT` assertion accepts either the SIGKILL or that status 1
  (changed after the run that showed it; the kill reason, monitor status
  and row assertions are unchanged).
  *Later (2026-12-22): investigated after acceptance — the race is
  reproduced at unit level and its lost outcome (row 10 FAILED
  build-failed, roots released) shown in the VM with the real client;
  not fixed; C-E3 unchanged. See "S8 follow-up: graceful-shutdown /
  client-exit race (investigation)".*
  *Later still (2026-12-22): fixed by `KillMode=mixed` ("S8 follow-up:
  graceful-shutdown race fix").*
- (a) and (b) are same-boot stops of the controller unit. A graceful
  **reboot** during a build (U-BOOT1) is not tested here; its accepted
  outcomes are exactly (a) and (b)'s (row 3, or Path B), but no reboot
  was run.
- The 6 min 15 s post-exit maximum exceeds the 90 s stop timeout: under a
  hanging `nix-store` the outcome is (b), Path B, not row 3. Changing
  `TimeoutStopSec` or adding a shorter post-exit deadline would be an
  owner decision; neither was made.
- The VM's independent classification is the record view's (the
  production decoder and `Classify` over the hash-checked file, C-E1's
  `ce1_assert`), plus the test's own checks of the fields that decide rows
  2, 1 and 3; it is not a second implementation of `Classify`.

## S8 follow-up: graceful-shutdown / client-exit race (investigation)

*2026-12-22. An investigation after C-E3's acceptance, recorded separately
from it (C-E3: "S8 recorded checks 7"). No production change; C-E3 and
the S8 count (38 of 42 at the time; now 39 of 42 after MON1, "S8 recorded checks 8: MON1 (owner decision Option A)"; 40 of 42 since S5's acceptance, "S8 accounting decision (2026-12-23)") are unchanged. It answers the finding left open in
recorded checks 7's Limits.*

*Later (2026-12-22): fixed by option 1, `KillMode=mixed` on the
controller unit (owner-approved; option 2 not implemented). See "S8
follow-up: graceful-shutdown race fix (`KillMode=mixed`)". This section is
kept as recorded.*

### Question

The controller unit (`nix/modules/gitops/default.nix`) sets no
`KillMode`, so it is `control-group`: `systemctl stop` sends `KillSignal`
(SIGTERM) to every process in the unit's cgroup — the controller (its
signal context, `signal.NotifyContext` in `controller/run.go`, is then
cancelled; `buildctl` passes the controller's base context to `Realize`)
and the `nix-store --realise` build client, which the controller started
and which stays in its cgroup. Nix handles SIGTERM itself and exits with
status 1. If the client's own exit is processed first, does `Realize` still
record the shutdown, and if not, what is committed?

### Production path and its synchronization (read-only trace)

`hostexec.Executor.Realize` (executor.go), after `GATE_RELEASED`:

1. A watcher goroutine `select`s on the deadline timer, `ctx.Done()` and
   `stop`. On `ctx.Done()` it sets `shutdown = true` under `killMu`, then
   `kill("shutdown")`: under `killMu`, `killReason = "shutdown"` (if
   empty) and `proc.Kill()` (SIGKILL; `os.Process.Kill`, which returns
   `ErrProcessDone`, swallowed, once the client is reaped: no PID reuse).
2. The main goroutine reads the client's stderr to EOF (`readStream`,
   the monitor), then `proc.Wait()` (reaps the client), then `close(stop)`,
   then syncs and closes `monitor.log`, then snapshots
   `reason, wasShutdown := killReason, shutdown` under `killMu`.
3. From that snapshot only: `CLIENT_EXIT` (the client's status or signal),
   `monitor.Status = interrupted` iff `wasShutdown`, the `MONITOR` events
   (`kill: <reason>` if any, `final: <status>`), the evidence's
   `killReason`. Then the window, the post-exit checks
   (`context.WithoutCancel`, C-E3), the commit, `TERMINAL` = `Classify`,
   `STATE`, the release decision (FAILED: input and build roots;
   SUCCEEDED: input roots; UNCERTAIN: none).

The only synchronization between "the controller is stopping" and "the
client exited" is that watcher. Nothing makes it run before the snapshot:

- cancellation after `close(stop)`: the watcher takes `stop` (or, if not
  yet run, either ready case); the snapshot has no shutdown —
  deterministically the client's own exit is committed;
- cancellation before `close(stop)`: the parked watcher is woken on
  `ctx.Done()`, but it must still acquire `killMu` before the main
  goroutine does after `close(stop)` and the `monitor.log` sync. Which one
  wins is goroutine scheduling, not synchronization; a watcher that loses
  still sets `killReason`/`shutdown` and calls `Kill` (a no-op on the
  reaped client) after the snapshot, and none of it is recorded.

The six orderings:

| Ordering | Synchronization | Committed |
|---|---|---|
| 1. cancellation observed before the client exits | the watcher's kill ends the client: the snapshot follows `Wait`, which follows the kill, which follows the flag (mutex order) | shutdown recorded: `CLIENT_EXIT {signal: killed}`, row 3 (deterministic) |
| 2. client exit observed before the cancellation | none | the client's own exit; the ordinary classification |
| 3. both concurrent (client exited, cancellation before `close(stop)`) | scheduling only | either of 1's or 2's evidence |
| 4. client exits, cancellation during the drain | as 3 (the drain only widens the window) | either |
| 5. client exits by itself just before the stop | none needed | the client's own exit (truthful) |
| 6. stop timeout expires | systemd's SIGKILL | Path B at the next start, row 2 (C-E3 (b)) |

The executor never commits a state from uncommitted data: the evidence and
every record derive from the single snapshot; `TERMINAL` is `Classify` of
the committed evidence.

### Unit investigation (`internal/hostexec/race_test.go`)

Real: the Executor, the monitor, the journal, the evidence writer, the
decoder (`mon2ReadCommitted`: file SHA-256 against `EVIDENCE`, then
`DecodeEvidence`), `Classify`, the terminal release decision, hostroots
admission. Doubles: the client process (`raceProc`: its exit fixed before
any kill — an already exited client — its `Kill` counted), the observer,
the attestation, the roots, `CheckValidity`. The orderings use barriers
(an `io.Pipe` write returns once read; the watcher's `Kill`; a cancel
inside `Wait`; the post-exit attestation read, which `Realize` makes after
the snapshot, `CLIENT_EXIT` and the `MONITOR` records), never sleeps. No
production seam was added: `Process.Wait` and `Attestation` are production
interfaces.

| Case | Ordering | Committed (independently read) |
|---|---|---|
| A | cancel; the watcher kills; then the stream ends | `CLIENT_EXIT {signal: killed}`, `killReason` shutdown, `interrupted`, row 3 UNCERTAIN; nothing released; admission blocked |
| B1 (×3: exit 1 output invalid, exit 1 output valid, exit 0 build complete) | the client exited by itself; cancel inside `Wait`; the watcher kills before `Wait` returns | `CLIENT_EXIT {status: 1}` (or `0`), `killReason` shutdown, row 3 UNCERTAIN (also for the exit-0 build: never SUCCEEDED); nothing released; blocked |
| B2 (same ×3) | the client exited by itself; cancel after the completion path is selected | no shutdown: `MONITOR` `final: complete` only; exit 1 output invalid → **row 10 FAILED build-failed**, input and build roots released, admission open; exit 1 output valid → row 6 UNCERTAIN completion-not-observed, kept, blocked; exit 0 complete → row 5 SUCCEEDED built (its success criteria all hold), input roots released |
| C1–C3 (150 runs each) | the client exited by itself; cancel (C1) inside `Wait`, returning at once; (C2) at the stream's EOF; (C3) mid-drain, the rest at once | each run exactly B1's or B2's evidence (no third outcome); counts below |
| D | the client exited, output left buffered; cancel mid-drain; the watcher kills; then the rest | shutdown recorded, row 3; the drain reached EOF after the cancellation (no unbalanced start) |

Case C counts (runs where the shutdown was lost, of 150; host: btrfs):

| Run | C1 | C2 | C3 |
|---|---|---|---|
| default (`GOMAXPROCS` = host CPUs) | 0 | 0 | 0 |
| `-cpu 1` | 74 | 72 | 72 |
| `-cpu 2` | 0 | 0 | 0 |
| `-cpu 8` | 0 | 0 | 0 |
| `-race -cpu 1` | 22 | 23 | 1 |
| `-race -cpu 4` | 0 | 0 | 0 |

With more than one P the woken watcher ran on another P while the main
goroutine synced `monitor.log`, and it won `killMu`; in C1 its kill came
after `Wait` had returned in 149–150 of 150 runs (`-cpu 2`, `-cpu 8`,
`-race -cpu 4`) — recorded only because it won that lock. With one P it
lost about half the time (`-cpu 1`: 74, 72, 72), less under the race
detector (`-race -cpu 1`: 22, 23, 1). In 3 lost runs
(`-race -cpu 1`, C1) the watcher had taken `ctx.Done()` and killed, after
the snapshot: not recorded.

**The race is reproduced** at unit level in the real executor: the same
event ordering commits either row 3 UNCERTAIN monitor-interrupted or the
client's own exit — for a SIGTERMed build (status 1, output not built,
termination established) **row 10 FAILED build-failed**, with every root
released and admission open.

### VM investigation (`host-build`, "S8 race (c)")

systemd sends the stop signal to the controller and the client in one
step; the delivery order and the controller's in-process goroutine
scheduling are not observable or controllable from the test driver
(systemd also sends SIGCONT after SIGTERM, so stopping the controller
with SIGSTOP doesn't hold it). The VM therefore does not reproduce the
race itself. "S8 race (c)" forces its lost outcome deterministically with
the real controller, daemon and client:

1. The unit: `KillMode` `control-group`, `KillSignal` 15, `SendSIGKILL`
   yes; the unit's cgroup (`/sys/fs/cgroup/system.slice/strata-controller.service/cgroup.procs`)
   holds exactly the controller (its MainPID) and the GATE's `nix-store
   --realise` client; the builder runs under the daemon, outside it. So
   the stop's SIGTERM reaches the controller and the client (systemd's
   documented `control-group` behaviour; the signals themselves are not
   traced).
2. An active build (`ce3_active`: the GATE client alive with its journaled
   pid and start ticks, connected to the daemon, the builder running).
3. `kill -TERM` to the client only. The test waits until `CLIENT_EXIT` is
   in the journal (Realize appends it after the snapshot: the completion
   path is selected) — the ordering is proven by the record's existence
   before the next step, not by timestamps — then `systemctl stop`
   (44 ms, `Result` success).
4. Committed (run 1): `CLIENT_EXIT {status: 1}` (Nix's own SIGTERM
   handling; `monitor.log` ends with its `error: interrupted by the user`
   message), `MONITOR` `final: complete` only (no `kill:` event),
   `ROOT_FAILED` not-created, `EVIDENCE`, `TERMINAL`, `STATE`,
   `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`. Evidence (SHA-256 checked
   against `EVIDENCE`): `killReason` empty, `monitor.status` complete
   (2 build starts, 1 unbalanced), T1 Path A exit 1, T2/T3/T4 established,
   `output.valid` false (and `nix-store --check-validity` false).
5. After a restart, the record view's classification of the hash-checked
   file = `TERMINAL` = **FAILED build-failed, row 10** (C-E1's check);
   `rootRelease` complete (input released, build root failed); admission
   open.

That is the unit's B2 outcome, with the real client: a lost race commits
row 10 FAILED, not row 3. The same run's C-E3 (a) and (b) stops both
recorded the shutdown (`CLIENT_EXIT {signal: killed}`).

### Consequences

- **Safety holds in every outcome observed.** Never SUCCEEDED unless the
  client exited 0 with every success criterion in the committed evidence
  (a real success). The FAILED outcome requires T1–T4 established (the
  client reaped, the daemon idle, the planned locks free): the release of
  input and build roots and the open admission are the classifier's FAILED
  rules, applied to a terminated build. No root is released and admission
  is not opened for an UNCERTAIN outcome (negative controls R5, R5a).
- **Attribution is wrong when the race is lost.** A graceful stop is
  committed as the client's own failure ("build-failed", row 10) instead
  of the shutdown path's row 3 UNCERTAIN monitor-interrupted; the build is
  not held for an operator's resolution.
- **C-E3 is not contradicted.** Its criterion is about the shutdown path
  ("the shutdown path commits evidence …; `monitor.status` `interrupted` →
  row 3, never SUCCEEDED"): whenever the shutdown is recorded, every case
  here commits row 3 (A, B1, C, D). The race decides whether a systemd
  stop reaches that path at all, which C-E3 does not state; it was
  accepted on VM stops in which it did. C-E3 stays passed; 38 of 42 (at the time; now 39 of 42 after MON1, "S8 recorded checks 8: MON1 (owner decision Option A)"; 40 of 42 since S5's acceptance, "S8 accounting decision (2026-12-23)").

### Negative controls

Mutations through `go test -overlay` (production files unchanged); all
compiled (`go vet`), all failed at the intended assertion:

| NC | Mutation | Caught by |
|---|---|---|
| R1 | the snapshot taken before `Wait` (cancellation lost when the client exits first) | B1 ×3: "shutdown recorded false, want true" (A and D still pass) |
| R2 | a client exit status overrides a recorded shutdown | B1 ×3, D: shutdown not recorded |
| R3 | a shutdown commits `monitor.status` incomplete | A, B1, C, D: status, `MONITOR` events, row 3 monitor-incomplete ≠ monitor-interrupted |
| R4 | a shutdown with a client exit 0 not marked interrupted | B1 (exit 0): SUCCEEDED row 5 with `killReason` shutdown; "SUCCEEDED without its criteria"; roots released; admission open |
| R5 | UNCERTAIN releases input and build roots | A, B1, B2 (row 6), C, D: roots released |
| R5a | admission ignores an unresolved UNCERTAIN build | A, B1, B2 (row 6), C, D: admission open |

### Smallest fix (proposed, not implemented: owner approval required)

1. **`KillMode=mixed` on `strata-controller.service`** (one line,
   `nix/modules/gitops/default.nix`). systemd's SIGTERM then reaches only
   the controller; the client is ended by the controller's own
   `kill("shutdown")`, which follows the flag (ordering 1: deterministic);
   systemd's final SIGKILL at the stop timeout still reaches every process
   (ordering 6, Path B, unchanged). It removes the cause rather than
   narrowing the window. To check before approval: the controller's other
   children (git and ssh through gitops, which already SIGTERMs their
   process group on cancellation; the gate process before release) no
   longer get systemd's SIGTERM; C-E3 (a)'s `CLIENT_EXIT` would always be
   `{signal: killed}`.
2. Optional, executor: before the snapshot, treat an already cancelled
   context as the shutdown. This closes the scheduling window
   (orderings 3–4) but not a signal delivered after the client's exit was
   processed (ordering 2), so alone it does not fix the attribution under
   `control-group`.

Either changes production shutdown behaviour; each needs the regression
suites (unit, `host-build` including C-E3 (a)/(b) and this subtest's
expectation, `host-exec`, `host-roots`, `host-build-prod`, `host-boot`).

### Validation

| Check | Result |
|---|---|
| `go test -count=1 -run TestShutdownRace -v ./internal/hostexec/` | exit 0 (first attempt: build failure, a struct comparison in the new test; fixed) |
| same, `-cpu 1,2,8` (Case C) | exit 0; counts above |
| same, `-race -cpu 1,4` (all cases) | exit 0; no data race reported |
| `gofumpt -l`, `golangci-lint run ./internal/hostexec/`, `nixfmt --check host-build.nix` | clean, 0 issues |
| negative controls R1–R5a (`go vet` + `go test -overlay`) | 6 compiled, 6 caught (exit 1 at the intended assertions) |
| `go clean -testcache && make fmt-check lint test test-race` | exit 0; 0 issues; 70 ok, 0 cached (faultinject plain and race included) |
| `nixos-host-build` run 1 (the new subtest; before this text) | exit 0, 62 subtests (C-E3 (a) 279 ms row 3; (b) 90.2 s Path B; race (c) as above) |

The run on the final tree (this text included) and the flake checks are
reported in this investigation's final report, not here. Only
`host-build.nix` (one subtest added) and test and documentation files
changed: the other VM suites were not re-run (no production, module or
other VM file changed).

### Limits

- The VM shows the lost race's committed outcome with the real client,
  not the race between systemd's two deliveries; its probability on real
  hosts is not measured. The unit counts are of one host's Go scheduler,
  not of production.
- The race's likelihood rises with a single available CPU or a starved
  controller (a CPU-bound build on a small host), the unit's one-P result;
  the VM has 2 cores and its C-E3 stops all recorded the shutdown.
- Not physical hardware; no reboot (U-BOOT1) run.
- Open: the race (not fixed; fix proposed above).

## S8 follow-up: graceful-shutdown race fix (`KillMode=mixed`)

*2026-12-22. The owner-approved fix (option 1 only) for the race recorded
in "S8 follow-up: graceful-shutdown / client-exit race (investigation)",
which is kept unchanged as the historical record. Not an S8 acceptance
row: C-E3 and the count (38 of 42 at the time; now 39 of 42 after MON1, "S8 recorded checks 8: MON1 (owner decision Option A)"; 40 of 42 since S5's acceptance, "S8 accounting decision (2026-12-23)") are unchanged. Option 2 (an executor
check before the snapshot) was not implemented; `executor.go` is not
changed.*

### Change

`nix/modules/gitops/default.nix`, `systemd.services.strata-controller.
serviceConfig`: `KillMode = "mixed";` (with a comment). Nothing else:
`KillSignal` (SIGTERM), `TimeoutStopSec` (systemd's default, 90 s),
`SendSIGKILL` and every other setting are unchanged; no Go change.

Why it fixes the ordering: with `control-group` the stop's SIGTERM went to
every process of the unit's cgroup, so the build client could exit by
itself (Nix's interrupt handling, status 1) before the executor's watcher
recorded the shutdown. With `mixed` systemd sends the stop's SIGTERM to
the main process (the controller) only; the client keeps running until
the executor's watcher, having set the shutdown flag under `killMu`, kills
it (`kill("shutdown")`, SIGKILL). The client's exit is then caused by an
action that follows the flag, so the snapshot after `Wait` sees it
(investigation ordering 1). systemd's SIGKILL still goes to the whole
cgroup: at the stop timeout, and to any process left once the main
process has exited (the final-SIGKILL step; `mixed` differs from
`control-group` only for the SIGTERM).

Generated unit (`nix eval` of
`checks.x86_64-linux.<suite>.nodes.hv01.config.systemd.units."strata-controller.service".text`):
`KillMode=mixed` in all five VM suites' controller units (`host-build`,
`host-build-prod`, `host-boot`, `host-exec`, `host-roots`), no
`KillSignal=` or `TimeoutStopSec=` line. On the running VM unit,
`systemctl show`: `KillMode=mixed`, `KillSignal=15`, `SendSIGKILL=yes`,
`TimeoutStopUSec=1min 30s`.

### Subprocess ownership (inspected before the change)

Every process the controller starts in its cgroup is ended by its owner on
the controller's cancellation, or is bounded by its own timeout; none
relied on systemd's SIGTERM to the cgroup:

| Subprocess | Launch | On the controller's shutdown |
|---|---|---|
| host build client (`nix-store --realise`, through the start gate) | `nixexec.startGate`: the controller's own binary in gate mode, held on fd 3 until `Release`, then exec'd into `nix-store` (same PID) | released: the executor's watcher `kill("shutdown")` (SIGKILL), `Wait` reaps it, `CLIENT_EXIT` records it. Held (before `Release`): `Abort` closes fd 3, or the controller's exit does; the gate exits 121 without running Nix, whatever the `KillMode` |
| git (and ssh, upload-pack, maintenance it starts) | `gitops.Repo.git`: `Setpgid` (own process group), on the controller's context (`Controller.Run` → `Sync` → `Repo.Fetch`) | `cmd.Cancel` SIGTERMs the whole group (git removes its locks); SIGKILL after the grace; waits until no member runs (`waitGroup`); errUnterminated otherwise |
| `nix` / `nix-store` queries (`nixexec.execSpec`) | `exec.CommandContext`, per-process timeout (2 min default), `WaitDelay` 5 s | cancellation: SIGKILL (Go's default `Cancel`), reaped; the post-exit checks run on `context.WithoutCancel` by design (C-E3) and stay bounded by the timeout (with `control-group` they also never got the stop's SIGTERM: they start after it) |
| `systemctl`, `nix store info` (`nixattest.run`) | `exec.CommandContext` on its own 30 s timeout | runs to completion within 30 s instead of being SIGTERMed (it was not cancellation-aware before either) |
| evaluation | the `strata-controller-eval@` instances (socket-activated, their own units and cgroups) | unaffected by the controller unit's `KillMode` |

Deployments and host evaluations run on the controller's base context
(`c.base`) and start no process in the controller's cgroup. Anything left
after the controller exits gets systemd's final SIGKILL (observed: (d)
below).

### Unit results (`internal/hostexec/race_test.go`)

`TestShutdownRaceMixedLifecycle` (new): the client exits only when the
executor kills it (`mixed`); cancellation before any output, mid-output,
after the active output; 150 runs each: the shutdown recorded in every
run (row 3), in each configuration: `-count=1`; `-cpu 1,2,8`;
`-race -cpu 1,4`. The existing cases are kept and still pass: A, B1, B2
(B2 is a client-only exit while the controller is live: ordinary — FAILED
row 10, row 6 or SUCCEEDED row 5 — and a later cancellation does not make
it a shutdown), D. Case C (a client that exits *by itself* at the same
instant as the cancellation) still loses the shutdown in some runs with
one P (`-cpu 1`: 77, 72, 85 of 150; `-race -cpu 1`: 25, 20, 5), and none
with more: the executor is unchanged, and `mixed` only removes systemd as
a cause of such an exit (see Limits). A unit test models the lifecycle;
systemd's signalling is shown only by the VM.

### VM results (`host-build`)

Which processes the stop signals is observed by process identity: a
sentinel shell placed in the controller's cgroup (the client's position:
not the main process) writes a marker file on SIGTERM; systemd's log
names each PID it SIGKILLs.

- **(d) graceful stop during an active build:** the build active
  (`ce3_active`: the GATE client alive with its journaled identity,
  connected to the daemon, top's builder running; journal at
  `GATE_RELEASED`); the cgroup holds the controller, the client and the
  sentinel; the builder is outside (under the daemon). `systemctl stop`:
  313 ms, `Result` success (exit 0, under 90 s). The sentinel received
  no SIGTERM (no marker) and is gone: systemd's log, "Killing process
  <sentinel> (sh) with signal SIGKILL" (and its `sleep`), after the
  controller's exit. The controller and the client are gone. Records:
  `CLIENT_EXIT {signal: killed}` (the executor's SIGKILL; no
  `interrupted by the user` in `monitor.log`: the client never handled a
  SIGTERM), `MONITOR` `kill: shutdown`, `final: interrupted`,
  `ROOT_FAILED`, exactly one `EVIDENCE` (the file's SHA-256 = its
  record), one `TERMINAL`, `STATE`. Evidence: `killReason` shutdown,
  `monitor.status` interrupted, T1 Path A signal killed, `output.valid`
  false = `nix-store`'s answer. After a restart (no Path B): the record
  view's classification of the hash-checked file = `TERMINAL` =
  UNCERTAIN monitor-interrupted, row 3; roots withheld (input roots Nix
  roots, not deletable); admission blocked; a new build refused.
- **(c) client-only SIGTERM while the controller is live** (the
  investigation's subtest, kept; its `control-group` assertion removed):
  the client's own exit, `{status: 1}`, `final: complete`, the later stop
  doesn't make it a shutdown: FAILED build-failed row 10 = Classify,
  roots released, admission open. That is now something only another
  sender can do, not the stop.
- **(e) ordinary completion immediately before the stop:**
  a build of the plain template; the test waits for
  `CLIENT_EXIT {status: 0}`, then `systemctl stop` (330 ms, success). The
  stop arrived before `TERMINAL` (during the window and post-exit
  checks). Records: `CLIENT_EXIT {status: 0}`, `MONITOR` `final:
  complete` (no kill), `ROOT_CREATED`, `EVIDENCE`, `TERMINAL`, `STATE`,
  `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED` (input roots). Evidence:
  `killReason` empty, monitor complete. After a restart: TERMINAL =
  Classify = SUCCEEDED built, row 5: a completed build stays completed.
- **(f) stop timeout:** an active build, the sentinel, another daemon build keeping the
  window open (T2/T3 not established): `systemctl stop` 90.2 s,
  `Result` timeout, "State 'stop-sigterm' timed out. Killing.", then
  systemd's SIGKILL to the controller, the sentinel and its `sleep`
  (logged PIDs); the sentinel received no SIGTERM. Records at the kill:
  `CLIENT_EXIT {signal: killed}`, `kill: shutdown`, `final:
  interrupted`; no evidence file, no `EVIDENCE`. Next start: `PATH_B`,
  `EVIDENCE`, `TERMINAL`, `STATE` (`RECOVERY`); evidence restart flag set,
  T1 Path B; record view = TERMINAL = UNCERTAIN controller-restart, row
  2; the build-root intent unresolved; roots withheld; admission blocked;
  a second start leaves the journal byte-identical.
- C-E3 (a) and (b), unchanged, pass: (a) `CLIENT_EXIT {signal: killed}`,
  row 3; (b) 90.2 s timeout, Path B row 2.

### Negative controls

- Unit (rerun, `go test -overlay`, production files unchanged): R1–R5a,
  6 compiled, 6 caught at their assertions (as in the investigation).
- VM: a scratch copy of the tree (`/tmp`, outside the repository) with
  only the `KillMode = "mixed";` line removed (the unit back to
  `control-group`): `nixos-host-build` exit 1 at the intended assertion,
  race fix (d): `AssertionError: systemd's stop SIGTERMed a non-main
  process of the controller's cgroup` (the sentinel's marker written:
  `sentinelSIGTERM` true; no SIGKILL logged — it had exited on the
  SIGTERM). The unit showed `KillMode=control-group`; the 60 subtests
  before (d) passed (C-E3 (a), (b) and race (c) included). Deterministic:
  it does not depend on which of the controller and client wins (the
  attribution race itself is nondeterministic in a real stop, so the
  control detects its cause: systemd SIGTERMing a non-main process of the
  cgroup). No tracked file was changed by the control.

### Validation

| Check | Result |
|---|---|
| generated units (`nix eval`, five suites) | `KillMode=mixed` in each controller unit |
| `go test -count=1 -run 'TestShutdownRace\|TestCE3' -v ./internal/hostexec/ ./internal/hostroots/` | exit 0 |
| same, `-cpu 1,2,8` | exit 0 |
| same, `-race -cpu 1,4` | exit 0; no data race |
| `gofumpt -l`, `golangci-lint run ./internal/hostexec/`, `nixfmt --check` (both `.nix` files) | clean, 0 issues |
| unit negative controls R1–R5a (overlay) | 6 compiled, 6 caught |
| `go clean -testcache && make fmt-check lint test test-race` | exit 0; 0 issues; 70 ok, 0 cached (faultinject plain and race included) |
| `nixos-host-build` run 1 (`mixed`; before this text) | exit 0, 65 subtests (C-E3 (a) 305 ms row 3, (b) 90.2 s Path B; race (c)–(f) as above) |
| VM negative control (scratch copy, `control-group`) | exit 1 at the intended assertion (above) |

The flake checks, the 10 non-VM checks and the five VM suites
(`host-exec`, `host-roots`, `host-build-prod`, `host-boot`, `host-build`)
on the final tree (this text included) are reported in this increment's
final report, not here.

### Limits

- `mixed` removes systemd's stop as a cause of a client exit before the
  controller records the shutdown. A client that exits *by itself* at the
  same instant as a stop (it finished or failed, or another sender killed
  it) is still attributed by goroutine scheduling (Case C); that outcome
  is the client's real exit, never SUCCEEDED without its criteria. Option
  2 (not approved) would narrow that window; not done.
- VM, not physical hardware; no graceful reboot (U-BOOT1) run.
- The VM's signal observation uses a sentinel process in the cgroup and
  systemd's own kill log; the client's SIGTERM is excluded by its SIGKILL
  exit and the absence of Nix's interrupt message, not by tracing its
  signals.
- **Status:** the race through systemd's stop is fixed by this change,
  subject to the final-tree runs reported in this increment's final report.

### Accepted limitation: independent client exit near cancellation

*2026-12-23. Owner decision after a read-only investigation of the race
that remains under `mixed`. Documentation only: no production code, test,
Nix configuration or VM definition was changed for it. The sections above
and the investigation section are kept unchanged as the historical record;
the Limits remark above that option 2 "would narrow that window" is
qualified here, not rewritten.*

**Accepted limitation — independent client exit near cancellation:** With
`KillMode=mixed`, the controller owns the initial graceful-shutdown signal
and terminates its Nix client through the existing executor path (the
watcher's `kill("shutdown")`, after it sets `shutdown`). The remaining race
concerns a client that exits independently (it finished, failed, or was
signalled by another sender) very close to controller cancellation. The
executor's cancellation watcher and completion path can compete to
establish the final shutdown snapshot (`killReason`, `shutdown`, read under
`killMu` after `Wait`, `close(stop)` and the `monitor.log` fsync).
Depending on scheduling, the result may be the client's ordinary
classification or UNCERTAIN `monitor-interrupted`, row 3. The UNCERTAIN
outcome is conservative: roots remain protected and admission stays
blocked. Ordinary outcomes remain subject to the existing evidence, hash
and classification checks; neither outcome is SUCCEEDED without row 5's
criteria. This scheduling-sensitive behaviour is accepted as a limitation.

Option 2, an additional `ctx.Err()` check at the final snapshot, was
evaluated and rejected. It would move the decision boundary rather than
establish the cause of client exit, and could classify a genuinely
completed build as interrupted merely because cancellation arrived before
post-exit checks or `TERMINAL` journaling finished. It would also leave a
window after the check. No executor change was made. The limitation is
accepted and does not change C-E3 (passed) or the S8 count (38 of 42);
MON1 stays open.
*[Count at the time. Later: MON1 passed (owner decision Option A); S8 is 39 of 42 — "S8 recorded checks 8: MON1 (owner decision Option A)".]* *[2026-12-23: 40 of 42 after S5's acceptance; "S8 accounting decision (2026-12-23)".]*

Notes on the evidence:

- The unit stress counts (Case C, `-cpu 1` and `-race -cpu 1`; none lost
  with more than one CPU) show that recording is scheduling-sensitive at
  unit level. They are not a production probability and do not show a
  misclassified interruption: under `mixed` an unrecorded run commits the
  client's own exit. The exact simultaneous ordering cannot be made
  deterministic without a production hook; the tests assert the allowed
  outcome set per run, not a frequency.
- Possible future direction, **not implemented, not validated, not
  approved**: attributing the exit by cause instead of by snapshot order.
  A SIGKILL wait status alone does not prove that the controller's
  shutdown kill caused the exit — other senders, including the OOM killer,
  also produce SIGKILL. A correct design would have to correlate the
  controller's kill attempt, the process identity and lifecycle, the
  result of the kill operation, the observed wait status, and external
  termination possibilities. It would need its own design, owner approval
  and re-validation of C-E3 and the race tests.

## S8 recorded checks 8: MON1 (owner decision Option A)

*2026-12-23.* Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work
preserved). **Owner decision: Option A approved.** MON1's pass condition
("`monitor.status` ≠ `complete`; `TERMINAL` UNCERTAIN row 3 (or row 1)")
did not match the behaviour it named: a client killed by someone other
than Strata yields a `complete` stream and row 12 (design note N52; every
recorded `host-exec` run). The criterion is reworded to the externally
killed client (S8/C criteria §1.5; the superseded wording is kept there).
**Test code and documentation only: no production, classifier, monitor,
Nix module or harness change.** Result: S8-MON1 passed (U and V, its
required levels); S8 38 → **39/42**. S5 (withheld, Q3), C-E7
(unassigned) and S8-M13 (excluded) are unchanged; no other row changed.

### Criterion (adopted)

> **S8-MON1 — externally killed client during a build.** The evidence
> must record the actual client exit signal and whether Strata issued a
> kill. The monitor status must accurately reflect stream observation: a
> stream reaching EOF with complete records is `complete`; a truncated or
> otherwise incomplete stream is `incomplete`. The committed evidence must
> be hash-checked, decoded and classified using the production classifier,
> and `TERMINAL` must equal that actual classification. For the observed
> external-SIGKILL case, where the stream is complete and no Strata kill
> reason exists, the expected result is UNCERTAIN `unclassified`, row 12.
> The build must never be reported as SUCCEEDED. Its roots must remain
> protected and admission must remain blocked.

### Why `complete` is correct here (from the code)

`readStream` (`window.go`) reads the client's stderr to EOF;
`StreamMonitor.Finish` (`monitor.go`) gives `incomplete` only if the
stream did not reach EOF or its last line was incomplete, and the
executor (`executor.go`) overrides the status only for a recorded
shutdown (`interrupted`) or overflow, a `monitor.log` error or a read
error (`incomplete`). A SIGKILLed client's pipe is closed by the kernel;
Nix writes its log line by line, so the reader gets a clean EOF after the
last complete line: nothing in the channel was lost. The interruption is
recorded elsewhere: the wait status (`CLIENT_EXIT {signal: killed}`), the
empty `killReason` (Strata issued no kill), an unbalanced build start and
an invalid output. With T1–T4 established, no violation and no kill
reason, no row 1–11 applies; `Classify` gives row 12 (UNCERTAIN
`unclassified`).

### Unit evidence (`internal/hostexec/mon1_test.go`, new)

`TestMON1ExternallyKilledClient`: the production executor, monitor,
journal, evidence commit, decoder, classifier and admission decision
(`hostroots.Manager.Admission` over the build's journal). Test doubles:
the client process (stream and exit), the observer, the attestation and
the roots, as in `TestMON2UnapprovedBuildStart`. The stream is B's
missing list, the build start and top's build start, every line
complete, then EOF (no stop records); the exit is `Signal: "killed"`;
`output.valid` false. Asserted:

- Strata issued no kill (the double's kill count 0);
- exactly one `EVIDENCE` and one `TERMINAL`; the evidence file's SHA-256
  equals `EVIDENCE`'s; `DecodeEvidence` decodes it;
- `monitor.status` `complete`, no violation, `unbalancedStarts` > 0;
  `monitor.log` is the monitored stream and its hash is the evidence's;
- T1 Path A with exit signal `killed` and no code; `killReason` empty;
  `output.valid` false;
- one `CLIENT_EXIT {signal: killed}`; the only `MONITOR` event
  `final: complete ` (no `kill:`); records from `CLIENT_EXIT`:
  `CLIENT_EXIT MONITOR ROOT_FAILED EVIDENCE`, then `TERMINAL`;
- `Classify(committed evidence)` = the constant UNCERTAIN `unclassified`
  row 12; `TERMINAL` = it; `Realize`'s result = it; no SUCCEEDED
  `TERMINAL` or `STATE`;
- no root released, no `ROOTS_RELEASE_INTENT`/`ROOTS_RELEASED`;
  admission blocked by this build (`unresolved-uncertain`).

Observed (`-count=1`): `CLIENT_EXIT map[signal:killed]`; `monitor.status
"complete"`; `killReason ""`; Classify `{UNCERTAIN unclassified 12}`;
`TERMINAL {state: UNCERTAIN, outcome: unclassified, evidence: 1}`;
admission `{blocked, <build>, unresolved-uncertain}`.

### VM evidence (`nixos-host-exec`, strengthened)

Subtest "client killed from outside mid-build: never SUCCEEDED"
(`nix/tests/nixos/host-exec.nix`). Unchanged set-up: the real Nix client
and daemon, `execprobe` as the controller unit; the test, not Strata,
sends SIGKILL. Added:

- **Identity of the killed process.** A daemon-journal cursor is taken
  before the build; the test waits for `accepted connection from pid
  <GATE pid>,` **after** that cursor; waits until the build's builder
  runs; checks `/proc/<pid>/stat` start ticks = `GATE`'s `startTicks`
  and `/proc/<pid>/exe` = the registered client binary; and that no
  `CLIENT_EXIT` exists yet. Then `kill -9 <pid>`.
- **Committed records:** one `CLIENT_EXIT` = `{signal: killed}`; the
  `MONITOR` events exactly `[[realization, "final: complete "]]` (no
  `kill:`); one `EVIDENCE` (n 1) and one `TERMINAL` naming it, in order.
- **Committed evidence:** the file's SHA-256 = `EVIDENCE`'s; classified
  by the production decoder and classifier (`execprobe classify`, as
  MON2); `monitor.status` `complete`; `killReason` empty; T1 Path A exit
  `{code: null, signal: killed}`; `output.valid` false; `Classify` =
  UNCERTAIN `unclassified` row 12; `TERMINAL` = it; the live result = it;
  no SUCCEEDED `TERMINAL`/`STATE`.
- **Safety:** no `ROOTS_RELEASE_INTENT`/`ROOTS_RELEASED`; the input root
  links exist; the input is valid and `nix-store --delete` refuses it;
  the production admission decision is blocked by this build; a second
  recovery is `terminal-unchanged`, `TERMINAL`, admission and the
  evidence hash unchanged.

Observed (run 2, below): daemon `accepted connection from pid 8305, user
strata-controller` after the cursor; pid 8305 start ticks 11255 = `GATE`;
exe the registered `nix-2.35.6/bin/nix`; records after `FINAL_CHECK`
`ROOT_INTENT GATE GATE_RELEASED CLIENT_EXIT MONITOR ROOT_FAILED EVIDENCE
TERMINAL STATE`; monitor `{status: complete, records: 32, buildStarts 1,
unbalancedStarts 1, missingListMatches true, violation ""}`; `killReason`
`""`; T2/T3 established (`idle: the nix-daemon cgroup subtree is exactly
{MainPID}`), T4 "no planned lock held"; `Classify` `{UNCERTAIN,
unclassified, 12}` = `TERMINAL`; admission `{blocked, <build>,
unresolved-uncertain}`.

**What the daemon line establishes, and what it doesn't.** It is the real
`nix-daemon`'s own record (Nix 2.35.6 logs `SO_PEERCRED`'s PID for each
accepted connection: §1.3 "S8-G2 recorded check") that the PID in this
build's `GATE` record connected to it during this build (after the
cursor). With the start-ticks and executable checks it shows that the
process killed was this build's connected Nix client. It is **not**
committed evidence: it is not persisted, no production decoder or
classifier reads it, and it says nothing about the monitor status or the
classification. A PID number identifies a process only within one run.

**Subsequent-build refusal.** `execprobe`'s `prepare` does not consult
admission (it is an executor harness, not `buildctl`), so this suite
cannot show a second build being refused. It asserts the **production
admission decision** (`hostroots.Manager.Admission`, `execprobe
admission`) blocked by this build; the refusal of a new build on a
blocked decision is `buildctl`'s and is shown in `host-build` for another
UNCERTAIN build ("Admission blocked by this build; a new build is
refused, nothing created": `host build --wait` exits 1 with
`refused-orphan-build`), not for this scenario.

### Negative controls (isolated copies; the working tree untouched)

| Control | Mutation | Compiled | Result |
|---|---|---|---|
| NC-MON1-U | `StreamMonitor.Finish`: a clean EOF with complete records reports `incomplete` (`/tmp/mon1a/ncu`) | yes (`go vet` clean) | **caught** by `TestMON1ExternallyKilledClient`: `monitor.status` incomplete; `MONITOR` `final: incomplete`; `Classify` UNCERTAIN `monitor-incomplete` row 3 ≠ row 12 (`TERMINAL` stayed equal to `Classify`, as it must) |
| NC-MON1-V | `Classify`: the row 12 return becomes FAILED `interrupted` row 11 (`/tmp/mon1a/ncv`) | yes | unit: caught by `TestClassifierRows`, `TestClassifierProperties` and `TestMON1ExternallyKilledClient` (row 11; roots `[input build]` released; admission open). VM: the package check phase would fail first on those tests, so the copy also set `doCheck = false` in `nix/packages/strata.nix` (copy only; no runtime effect; the MON2 control omitted its test file instead). **Caught**: 12 earlier subtests passed; the live result FAILED `interrupted` row 11 passed the old "not SUCCEEDED" assertion; the subtest failed at the new `Classify(committed evidence)` assertion (`{FAILED, interrupted, 11}`), EXIT 1 |

### Runs

| Run | Result |
|---|---|
| `go test -count=1 -run TestMON1 -v ./internal/hostexec/` | exit 0 |
| `nixos-host-exec` run 1 | EXIT 1, executed: a fixture error in the new identity check (the executable compared with `hv.nix.package`, not the registered client binary; the client is the system's `nix`); the earlier checks (cursor, `GATE` start ticks) had passed. Fixed in the test |
| `nixos-host-exec` run 2 | EXIT 0, executed (8 derivations built), 15 subtests, none failed |
| NC-MON1-V VM (`path:/tmp/mon1a/ncv`) | EXIT 1 at the intended assertion (above); a first attempt without `doCheck = false` was stopped before the VM ran (not counted) |
| `go clean -testcache && make fmt-check lint test test-race` | exit 0; 0 issues; 70 ok, 0 cached |
| `nix flake check --no-build path:$PWD` | exit 0 |
| `make nix-check-novm` (Git flake) | **exit 2, failed**: the Git-flake source omits untracked files, so the package's check phase did not compile (`internal/buildjournal`: `undefined: appendHooks`, …); the known limitation of an uncommitted tree, not caused by this change |
| the same 10 non-VM checks from `path:$PWD` (`actions-lint build examples go-fmt go-lint installer-system module-eval nix-fmt nix-lint reference-host`) | exit 0, executed (29 derivations built) |
| final-tree `nixos-host-exec` (this section's first version included) | EXIT 0, executed, 15 subtests, none failed; MON1 row 12; the tree unchanged before and after |

*(Recorded 2026-12-23 in the documentation reconciliation, from the logs
of the runs above; the other four VM suites were not re-run, since only
`host-exec.nix` and test files changed.)*

### Limits

- VM, not physical hardware; no power loss.
- One external sender (the test's SIGKILL) at one point (mid-build, the
  builder running). Other external signals, or a kill during the missing
  list, are not run; their committed evidence is classified by the same
  production code, but their row is not asserted here.
- A kill landing mid-write could leave an incomplete last line
  (`incomplete`, row 3); not observed, and correct under the criterion.
- The independent client-exit race near controller cancellation (accepted
  limitation, "S8 follow-up: graceful-shutdown race fix") is unrelated: no
  cancellation occurs here.
- MON3 (overflow) and C-E3 (shutdown) evidence is not used for MON1.

## S8 Q3 decision: S5 matrix (owner decision; documentation only)

*2026-12-23.* Branch `m3/host-build`, HEAD `3dd0279` (uncommitted work
preserved). **Owner decision Q3:** S5 (daemon-effective configuration
attestation) uses the **28-row traceability matrix** of S8/C criteria
§4: VR §6's 13 result rows V01–V13, VR's separately numbered cases N05,
N07, N10, N13 (not VR §6 table rows 5, 7, 10, 13), and the 11 test
groups of addendum §10.5 "Tests [I]" A01–A11. **26 mandatory; 2
supporting** (V02 missing executable: not applicable, the module supplies
a store-path executable, V03 covers producer failure; V05: duplicate of
V03). The unrecoverable revision 9 "13-case" list is **superseded**. S5
stays a VM-level gate; pure parser and policy rows may use unit evidence
where §4 maps them. **No test was run, no code changed; S5 stays
WITHHELD; S8 39 of 42.** The pass conditions, tiers and the campaign are
in §4 (authoritative); this section records the evidence status per row.

### Evidence status per row (not re-run; earlier evidence is labelled)

"U" is `internal/nixattest` unit evidence, last run uncached on
2026-12-23 ("S8 recorded checks 8", `make test`, 70 packages). "VM" is
`nixos-nix-attest`, **last recorded run 2026-12-14 (12/12, exit 0) on an
earlier tree**: `nix/modules/gitops/default.nix`, which imports the
`nix-attest.nix` module, has changed since (`KillMode=mixed` on the
controller unit), so no VM evidence for S5 is current-tree evidence until
R1. "HX" is `nixos-host-exec`, run on the final tree on 2026-12-23.
*Updated 2026-12-23 (R1):* R1 is done. A current-tree `nixos-nix-attest`
run passed (12/12; "R1 result (2026-12-23)" below). The "R1" entries in
the table's Outstanding column are therefore satisfied. Each row's other
outstanding items still apply.
*Updated 2026-12-23 (R2):* R2 is done (PASS; "R2 result (2026-12-23)"
below). V12's **R2** entry is satisfied, and V12 is met at level V.
*Updated 2026-12-23 (R2 follow-up):* **R2 is provisional.** Its Varlink
negative control is unresolved ("R2 follow-up (2026-12-23)" below).
V12's R2 entry stays provisional until that is resolved.
*Updated 2026-12-23 (R3–R5):* R3, R4 and R5 passed ("R3, R4 and R5
results (2026-12-23)" below). V08's **R3** and A03's **R4** entries are
satisfied. The rows' remaining additional items (O1–O5) are unchanged.
*Updated 2026-12-23 (R2 disposition):* R2 is provisional, owner decision
required ("R2 disposition and S5 acceptance review (2026-12-23)" below).
In the S5 index, 25 of the 26 mandatory rows PASS, and V12 is OPEN.
*Updated 2026-12-23 (owner decision):* R2 **passed** on V12's five
attempts; criterion 6 is recorded as not safely testable. All 26
mandatory rows PASS, and **S5 is ACCEPTED** ("Owner decision on R2
criterion 6, and S5 acceptance (2026-12-23)" below).
*Updated 2026-12-23 (S8 accounting):* S5 counts in the S8 inventory, which
is now **40 of 42** ("S8 accounting decision (2026-12-23)" below).

| Row | Tier | Existing evidence | Outstanding |
|---|---|---|---|
| V01 | M | U `TestProduceAccepted`, `TestReaderAccepts`; VM "publication…", "reader in the controller's own sandbox…" | R1 |
| V02 | S | none with the Go producer (prototype only) | — (O4 additional) |
| V03 | M | U `TestProduceIncomplete` (44 cases); VM "a forbidden variable: no attestation, the daemon keeps running" | R1 |
| V04 | M | U `TestPublishAndInvalidate` (leftover 0600 temporary file removed by invalidation; a refused publication leaves nothing); VM "tampering…" (a planted 0600 temporary file is removed at the next start). Not a real kill | R1 (O3 additional) |
| V05 | S | as V03 | — |
| V06 | M | U `TestReaderRefuses` "stale invocation (daemon restarted)"; VM "tampering…" (old copy reinstalled → "another nix-daemon invocation") | R1 |
| V07 | M | U `TestPublishAndInvalidate`; VM "stop invalidates; socket activation restarts and republishes" | R1 |
| V08 | M | VM "configuration change without restart…" asserts **acceptance only**, before and after a restart; U "source changed after start" (producer side) | **R3**: byte-identity before restart; new invocation and updated source metadata after; R1 |
| V09 | M | source: `producer.go` temporary file `O_EXCL\|O_NOFOLLOW` 0600, fsync, `fchown`/`fchmod`, rename to the fixed name, directory fsync; the reader opens only the fixed name with `O_NOFOLLOW`. U `TestReaderFileChecks` "truncated", "trailing data". The prototype's 5,000-read run is **not** Go-producer evidence | — (O1 additional) |
| V10 | M | VM "secret exclusion: attestation, journal and reader output" | R1 |
| V11 | M | VM "the controller's view is not the daemon's" | R1 |
| V12 | M | VM "access…": attestation write and `systemctl restart` refused | **R2**: `set-environment`, `set-property`, a write to `nix.conf`; R1 |
| V13 | M | VM "access…" (another user can't read); U `TestReaderFileChecks` (mode, group) | R1 |
| N05 | M | U "syntax error", "include with two paths", "include loop", `TestParseIncludes` | — |
| N07 | M | U "stale invocation (daemon restarted)"; producer "daemon restarted mid-observation"; VM restarts between reads (V06, V07). Sequential only; the reader reads the file, then systemd's properties | R1 (O2 concurrent, additional) |
| N10 | M | U `TestReaderFileChecks` (missing, modes, symbolic link, directory, oversize, unknown field, other schema, trailing data, not complete, truncated, wrong group); VM "tampering…" (symbolic link, mode) | R1 |
| N13 | M | HX "daemon restart mid-build: the old worker continues; UNCERTAIN daemon-restarted" (row 4; current tree); U `TestRealizeClassifications` "daemon restarted during the build" | — |
| A01 | M | VM "the controller's view…", "a forbidden variable…" (`NIX_CONFIG`); U "NIX_CONFIG in environment" | R1 |
| A02 | M | U `TestIncludeCases` (valid, missing optional, missing mandatory, dangling, unreadable), `TestParseIncludes` (relative `include`, `!include`), "mandatory include missing", "include unreadable"; VM `!include` tracked ("publication…") | — |
| A03 | M | U `TestProduceAccepted` (both user-file candidates tracked when missing), "--option in ExecStart", "cmdline with an option" | **R4 gap**: no test found with a **present** user file overriding `nix.conf`, nor `extra-` appending |
| A04 | M | U "source changed after start", "candidate created or deleted after start (ancestor ctime)", "sources change mid-observation" | — |
| A05 | M | U "link replaced after start", "link loop" | — |
| A06 | M | U `TestReaderRefuses` (22 system cases), `TestN19Identity`, producer identity cases; VM stale copy | R1 |
| A07 | M | U "unknown variable" | — |
| A08 | M | U `TestDeriveAndCheckSettings` "use-cgroups true", producer "use-cgroups absent", `TestReaderRefuses` "use-cgroups true" (document) and **"nix-daemon child cgroup"** (the default document, `useCgroups` false: the false-value/child-cgroup combination, **verified covered** at unit level), "daemon not in its cgroup"; VM "use-cgroups = true…" | R1 |
| A09 | M | U "store local with root", "store daemon", "store key absent" | — |
| A10 | M | U `TestReaderRefuses` "controller trusted", "trust status absent"; trusted-users cases; VM asserts `trusted: false` (positive path) | — |
| A11 | M | as V10 | R1 (O5 API and logs, additional) |

### R1 result (2026-12-23)

The current-tree `nixos-nix-attest` VM test **passed**. These are the
details of that run; S8/C criteria §4 "R1 result (2026-12-23)" is the
authoritative record.

| Item | Value |
|---|---|
| Command | `nix build --print-build-logs --no-link "path:$PWD#checks.x86_64-linux.nixos-nix-attest"` |
| Source | `path:$PWD`, including the working tree's modified and untracked files (HEAD `3dd0279` plus uncommitted changes) |
| Test derivation | `/nix/store/scfghqcrhlzfnfq0yh0kcm0jf9r8fqzf-vm-test-run-strata-nix-attest.drv` |
| Execution | **executed, not cached**. The test derivation was not in the dry-run closure; it was built and run. 23 derivations were built, including the test run, the VM, the system closure and the units |
| Package | `strata` reused from `/nix/store/mp3296…-strata-0.1.0-dev`, reportedly built earlier during MON1 from the same Go sources. This is package reuse, not VM-test caching |
| Window | 2026-12-23 10:41:07–10:41:34 UTC |
| Result | exit 0; 12 passed, 0 failed, 0 skipped or unreached |
| Producer | the Go producer, run by the `nix-daemon` unit's `ExecStartPost` (publication) and `ExecStopPost` (invalidation) |
| Reader | the production reader, run in a `systemd-run` transient unit with the controller's sandbox properties and identity. It did **not** run inside `strata-controller.service` |
| Evaluated configuration | the controller unit had `KillMode=mixed` |
| Not exercised | no build or root registration occurred in this suite |
| Original log | `/tmp/r1/vm.log`, a temporary file on the development machine. It is **not** committed and is not portable evidence |

Rows each subtest supports:

| Subtest | Rows |
|---|---|
| unit wiring | V01 (setup) |
| publication | V01 |
| secret exclusion | V10, A11 |
| reader in the controller's sandbox | V01; A06 (positive); A10 (`trusted: false`, positive) |
| producer root-only | V12 (partial) |
| access | V13; V12 (partial: attestation write and restart refused) |
| tampering | N10 (symbolic link, mode); V04 (planted leftover); V06, A06 and N07 (sequential) |
| stop | V07 |
| forbidden variable | V03, A01 |
| configuration change | V08 (**partial**; see below) |
| use-cgroups | A08 (true) |
| the controller's view | V11, A01 |

Limitations and unchanged mappings:

- V09, N05, A02–A05, A07 and A09 remain unit-mapped.
- N13 is covered by `nixos-host-exec`.
- A10's refusal is unit-level only.
- **V08 is not satisfied.** This run did not establish:
  - a byte-identical attestation across a configuration edit without a
    restart;
  - that no claim is made about the changed configuration;
  - updated invocation and source metadata after the restart.

  R3 remains outstanding.
- A08 is covered by the unit-level false-value/child-cgroup test plus this
  run's `use-cgroups = true` case. R4 is limited to A03.

**S5 stays WITHHELD.** R2–R5 remain outstanding, the R6 mapping remains
complete, and the S8 count stays at 39 of 42.

### R2 result (2026-12-23)

Campaign item R2 (V12: the controller's `set-environment`, `set-property`
and writes to `nix.conf`) **passed**. S8/C criteria §4 "R2 result
(2026-12-23)" is the authoritative record. **S5 stays WITHHELD**; R3, R4
and R5 remain outstanding; the S8 count stays at 39 of 42.

**Changes.** Test code only: `nix/tests/nixos/nix-attest.nix` gains a
probe script (`r2Probe`, in the VM through `system.extraDependencies`) and
8 subtests "S5 R2 …" after R1's 12, which are unchanged. No production
code, module or unit definition changed.

**Boundaries inspected.**

- `strata-controller.service` (`nix/modules/gitops/default.nix`):
  - identity: `User=`/`Group=strata-controller`, plus
    `strata-operators` through the user database;
  - privileges: empty `CapabilityBoundingSet` and `AmbientCapabilities`,
    `NoNewPrivileges`, `RestrictSUIDSGID`;
  - file system: `ProtectSystem=strict` (which leaves `/run` writable),
    `ProtectControlGroups`, `ProtectProc=invisible`;
  - system calls: `SystemCallFilter` `@system-service ~@privileged
    ~@resources`.

  `hostBuild` and `nixAttestation` add nothing to the controller unit.
- systemd 262's D-Bus policy (`org.freedesktop.systemd1.conf`) lets
  unprivileged callers *send* `SetEnvironment` and `SetUnitProperties`.
  systemd authorizes them itself (polkit actions
  `org.freedesktop.systemd1.set-environment` and `…manage-units`, verb
  `set-property`). polkit is not enabled on the test host, so systemd
  refuses an unprivileged caller.
- `nix.conf` → `/etc/static` → a store file (root 0444); `/etc/nix` is
  root 0755; the included `/etc/nix/secret.conf` is root 0600.
- The agent API (`internal/agent/api/api.go`) has VM and host-info routes
  only, with no host-configuration operations. This was inspected
  statically, not tested.

**Context (subtest "S5 R2 setup").**

- The test adds a VM-only runtime drop-in,
  `/run/systemd/system/strata-controller.service.d/r2-probe.conf`
  (`ExecStartPre=-<probe>`), and restarts the unit. The probe therefore
  runs as part of `strata-controller.service`.
- A probe's attempt is recorded only if it actually ran: exit 126 or 127,
  or "not found", fails the test. Each attempt's exit status and output go
  to the unit's journal.
- Checked in the VM:
  - the effective unit equals the production unit, except `ExecStartPre`,
    the drop-in path, runtime fields and the order of dependency lists;
  - the probe's `Uid`, `Gid`, `Groups`, `Cap*`, `NoNewPrivs`, `Seccomp`
    and `Seccomp_filters` equal the controller process's (UID 997, groups
    993/994, all capabilities 0, `NoNewPrivs` 1, `Seccomp` 2, 31 filters);
  - its cgroup is `strata-controller.service`;
  - its mount table equals the controller process's.
- This is the unit's context, **not** the controller executable.
- A root `busctl monitor` records the calls to systemd and systemd's
  replies.
- The drop-in is removed at the end ("S5 R2 cleanup").

**Attempts (final run).**

| Attempt | Exit | Output | Boundary |
|---|---|---|---|
| `systemctl set-environment 'NIX_CONFIG=max-jobs = 7'` | 1 | Failed to set environment: Access denied | systemd authorization |
| `dbus-send … Manager.SetEnvironment` | 1 | `org.freedesktop.DBus.Error.AccessDenied` | systemd authorization |
| `systemctl import-environment NIX_CONFIG` | 1 | Access denied | systemd authorization |
| `systemctl daemon-reload` | 1 | Access denied | systemd authorization |
| `sudo -n systemctl set-environment …` | 1 | "no new privileges" flag is set | `NoNewPrivileges` |
| drop-in in `/run/systemd/system/nix-daemon.service.d` | 1 | Permission denied | ownership (root 0755; `/run` is writable in the unit) |
| drop-in in `/etc/systemd/system/nix-daemon.service.d` | 1 | Read-only file system | read-only mount |
| `systemctl set-property --runtime nix-daemon.service TasksMax=4242` | 1 | Access denied | systemd authorization |
| the same, persistent | 1 | Access denied | systemd authorization |
| `busctl call … SetUnitProperties … TasksMax t 4242` | 1 | Access denied | systemd authorization |
| drop-in in `/run/systemd/system.control` | 1 | Permission denied | ownership |
| write `pids.max` of `nix-daemon.service` | 1 | Read-only file system | `ProtectControlGroups` (read-only in the unit only) |
| append to `/etc/nix/nix.conf` | 1 | Permission denied | ownership and mode; no capabilities |
| append to its store target | 1 | Permission denied | ownership and mode |
| append to `/etc/nix/secret.conf` (included) | 1 | Permission denied | ownership and mode (0600) |
| create `/etc/nix/nix.conf.r2-probe` | 1 | Read-only file system | `ProtectSystem=strict` (`/etc` read-only in the unit only) |
| `ln -sfn` over `/etc/nix/nix.conf` | 1 | Read-only file system | `ProtectSystem=strict` |
| `systemctl restart nix-daemon.service` | 4 | Access denied | systemd authorization |
| append to the attestation | 1 | Permission denied | mode 0640 |

On the bus, systemd received every one of the 8 calls: three
`SetEnvironment` (including `import-environment`), `Reload`, three
`SetUnitProperties` and `RestartUnit`. Each was answered by systemd
itself (`:1.1`) with `org.freedesktop.DBus.Error.AccessDenied`, after
systemd's polkit query failed (`ServiceUnknown`).

**State before and after.** Root captured the state before and after the
probe, without restarting the daemon. Each subtest compares the state
relevant to it:

- the service manager's environment;
- the daemon's `InvocationID`, `MainPID` and `/proc/<pid>/environ`;
- its environment properties and the environment drop-in directories;
- 21 unit properties, with `Exec*` runtime fields excluded, and
  `systemctl cat`;
- `pids.max` and the `system.control` directories;
- `nix.conf`: link, target, mode, owner, size, times and SHA-256; the
  `/etc/nix` listing; the included file;
- the attestation's metadata and SHA-256.

All were unchanged. Subtest (d) then restarted the daemon: the new
invocation has no `NIX_CONFIG`, and the same properties, `pids.max`, unit
text, `nix.conf` and included file. Its attestation is accepted with
settings and sources equal to the previous attestation's.

**Validity (subtest (e), as root, reverted).**

- `set-environment 'NIX_CONFIG=max-jobs = 7'` changes the manager
  environment. The restarted daemon has it, the producer refuses it
  ("forbidden variable NIX_CONFIG"), and the reader reports no
  attestation.
- `set-property --runtime … TasksMax=4242` changes `TasksMax` and
  `pids.max`.

Both were reverted and verified.

**Negative controls.** Each ran in a scratch copy (`/tmp/r2/nc-*`) with
one test-only weakening, none kept. All were run against the final test
(SHA-256 `c9f70505…`) and executed, one at a time. Each failed with exit 1
in its own subtest, after R1's 12 subtests and the earlier R2 subtests
passed:

| Control | Weakening | Result |
|---|---|---|
| NC-A | `security.polkit.enable` and a rule: `strata-controller` may `set-environment` | the three `SetEnvironment` attempts exit 0; (a) fails: "managerEnv changed" |
| NC-B | polkit and a rule: `manage-units`, verb `set-property`, unit `nix-daemon.service` | (a) passes; its attempts are refused with "interactive authentication". (b) fails: `daemonProps` changed (`TasksMax=4242`, `/etc/systemd/system.control/…/50-TasksMax.conf`) |
| NC-C1 | at runtime, `nix.conf` replaced by a real 0666 file (removes ownership and mode) | (c) fails: `c-append` refused with "Read-only file system", not "Permission denied" |
| NC-C2 | `ProtectSystem = "true"` (removes the read-only `/etc`) | (c) fails: "/etc not read-only in the unit only (ProtectSystem)"; the `nix.conf` appends are still refused by ownership |
| NC-C3 | both | the appends exit 0; (c) fails: "nixConf changed" (size 614 → 650, new SHA-256) |

*Clarified 2026-12-23 (R2 follow-up):* NC-A and NC-B remove nothing. Each
**enables polkit and adds a granting rule**. The baseline has polkit
unavailable (not enabled, no D-Bus activation file), so systemd denies.
Under NC-A and NC-B polkit is active: attempts without a granting rule
are denied ("interactive authentication"), and only the granted
operation succeeds. A denying rule was not tested.

An earlier round of the controls, against a previous revision of the test,
caught all five as well. In that round NC-B was caught by (a), whose
comparison then included every daemon property. (a) was narrowed to
environment state, so that NC-B is caught by (b), and all five controls
were rerun. Only the second round counts.

**Runs.** Each used `nix build --print-build-logs --no-link
"path:$PWD#checks.x86_64-linux.nixos-nix-attest"` on the working tree.
Every run was executed: in each dry run the test derivation was new.

| Run | Window (UTC) | Exit | Result |
|---|---|---|---|
| 1 | 10:59:55–11:00:19 | 1 | fixture: no `sh` in the probe's `PATH` (exit 127, not counted as refusals); unit comparison of `ExecStart` runtime fields |
| 2 | 11:01:04–11:01:29 | 1 | fixture: a line of the bus monitor's output not JSON |
| 3 | 11:01:47–11:02:13 | 1 | fixture: `$(…)` strips the newline the comparison expected |
| 4 | 11:02:39–11:03:05 | 1 | fixture: `dbus-send` prints systemd's refusal as the D-Bus error name |
| 5 | 11:03:23–11:03:48 | 1 | fixture: `Exec*` runtime fields compared across (d)'s restart |
| 6 | 11:04:09–11:04:34 | 1 | fixture: the order of `Before=` |
| 7 | 11:04:53–11:05:19 | 1 | fixture: the runtime-field pattern |
| 8 | 11:05:46–11:06:16 | 0 | 20/20 (a development revision) |
| controls, round 1 | 11:07:07–11:09:45 | 1 each | not counted (see above) |
| controls, round 2 | 11:10:46–11:13:21 | 1 each | counted (table above) |
| **final** | **11:13:41–11:14:10** | **0** | **20/20, 0 failed**; `/nix/store/fjbxdrq29gxbyqdvlfaq2vncd1q0rmrj-vm-test-run-strata-nix-attest.drv`; system closure and driver rebuilt; `strata` reused (`mp3296…`) |

Runs 1–7 failed in the R2 fixture. Every R1 subtest passed in every run,
and no refusal was counted from a run that failed.

The final run preceded this documentation. A documentation-only edit
still changes the test derivation: the VM's `system.extraDependencies`
includes a copy of the flake source, `docs/` included. It changes
nothing the test exercises. A confirmation run on the documented tree is
in the R2 report, not here, because recording it would change the tree
again.

**Other checks.**

- Driver type check and lint: passed, as part of each test build.
- `nixfmt --check` on the test: exit 0.
- `nix flake check "path:$PWD" --all-systems --no-build`: exit 0.
- All 10 non-VM checks built from `path:$PWD`: exit 0. Six derivations
  were rebuilt, including `fmt` and `lint`; the rest were reused.
- Go tests were not run: no Go source changed.

The original local logs are in `/tmp/r2/` (`vm-final.log`, `vm1.log`–
`vm8.log`, `nc-*.log`, `round1/`). They are temporary files, not
committed and not portable evidence.

**Rows.** V12 is satisfied at level V: all five of its attempts failed in
the controller unit's own context, the daemon's state was verified
unchanged, and each refusal was attributed. R1's earlier restart and
attestation-write checks used an approximate sandbox through `systemd-run`.
They remain as they were and are now superseded for V12 by this run. (e)
also shows the producer refusing `NIX_CONFIG` injected through the manager
environment; this illustrates V03/A01 and is not counted toward them.

**Residual risks.**

- **The probe is not the controller executable.** The context's
  equivalence was checked, not assumed.
- **`/run` is writable under `ProtectSystem=strict`.** Drop-ins under
  `/run/systemd` and the attestation directory depend on ownership and
  mode alone. A possible hardening (for example, `ReadOnlyPaths=/run/systemd`
  for the controller) is not proposed here and would need its own
  decision.
- **polkit.** The test host has no polkit. A host that enables polkit
  relies on its defaults, and NC-B shows systemd still refusing without a
  rule. Any polkit rule that grants the controller these actions defeats
  the boundary; that is what NC-A and NC-B show. No Strata module adds
  one.
- **Not exercised:** transient units (`systemd-run` by the controller),
  which don't modify `nix-daemon.service`; a user manager (the controller
  is a system user without one).
- **VM evidence only.** The VM's writable-store overlay differs from a
  physical host's store mount. Nothing here is a hardware claim.

### R2 follow-up (2026-12-23)

Only test code changed (`nix/tests/nixos/nix-attest.nix`). Production
configuration is unchanged; no production defect was found.

- **Test changes:**
  - The probe now uses the VM's own systemd (`config.systemd.package`).
  - Probe steps `b-varlink-introspect`, `b-varlink-markers` and
    `b-varlink-tasksmax` call `io.systemd.Unit.SetProperties` on
    `/run/systemd/io.systemd.Manager` with `varlinkctl --graceful=…`. The
    known error names are printed ("returned expected error: NAME",
    exit 0); any other error still fails.
  - `r2_state()` also records `Markers`.
  - `r2_pk_trace()` prints systemd's `CheckAuthorization` queries and
    their replies. It is observational only, and a monitor gap can't fail
    the test.
- **systemd 262 source** (`src/core/varlink-unit.c`,
  `src/shared/bus-polkit.c`):
  - `SetProperties` accepts only `Markers`.
  - Order of checks: interface validation, unit lookup, SELinux, then
    `manage-units` polkit **without details**.
  - So `TasksMax` gets `org.varlink.service.InvalidParameter` before
    authorization, for any caller.
- **Runtime result** (subtest (b), the controller's unit context):
  - introspection of `SetProperties` succeeds;
  - `{"name":"nix-daemon.service","runtime":true,"properties":{"Markers":["needs-restart"]}}`
    → `org.varlink.service.PermissionDenied`;
  - `TasksMax: 4242` → `org.varlink.service.InvalidParameter` (not an
    authorization result);
  - `Markers`, `daemonProps` and all drop-in directories are unchanged.
- **Validity** (subtest (e), root): the same `Markers` request sets
  `needs-restart` and `Markers: []` clears it. Root's `TasksMax` gets the
  same `InvalidParameter`.
- **NC-B and Varlink: unresolved (acceptance criterion 6).** Under NC-B,
  the Varlink request is refused with
  `io.systemd.InteractiveAuthenticationRequired`, because the rule
  matches `unit` and `verb` details and the Varlink query has none. A
  rule that grants it would grant every detail-less `manage-units` query
  from the controller (any unit, transient units, jobs). That is broader
  than the operation and unit, so no such control was built.
- **Logging:**
  - 9 `CheckAuthorization` queries per run are observed.
  - Each D-Bus refusal links to its query by subject name, and to the
    reply by `reply_cookie`. In the baseline every reply was
    `ServiceUnknown` from `org.freedesktop.DBus`, followed by systemd's
    `AccessDenied`.
  - The Varlink query (subject `unix-process`, pidfd) links by subject
    type and action only, because it carries no name.
  - Under NC-A and NC-B, polkit replied `method_return` to all 9 queries.
    The payload holding the authorization result isn't printed, so the
    per-query grant or deny is **inferred** from systemd's result, not
    observed.
- **Runs** (all from `path:$PWD`, 2026-12-23 UTC):

  | Run | Derivation | Window | Result |
  |---|---|---|---|
  | v1 | `2ar9y3x…` | — | exit 1, fixture: introspection output exceeded the journal line limit (not counted) |
  | v2 | `5m9f8kq…` | — | exit 1, fixture: `varlinkctl` printed strerror, not the error name (not counted) |
  | v3 | `yicszif…` | — | exit 1, fixture: final comparison against a stale snapshot (not counted) |
  | v4 | `zcvdqih…` | — | exit 0, 20/20, development revision |
  | final | `0d4fwbvc…` | 11:43:05–11:43:36 | **executed**, exit 0, 20/20 |
  | NC-A | `la0zb0ad…` | 11:44:13–11:44:40 | exit 1 in (a): managerEnv changed |
  | NC-B | `z9vq4z8d…` | 11:44:45–11:45:10 | exit 1 in (b): daemonProps changed; Varlink still refused |
  | NC-C1 | `9vm3bddj…` | 11:45:15–11:45:40 | exit 1 in (c): "Read-only file system" |
  | NC-C2 | `74aavwlq…` | 11:45:46–11:46:13 | exit 1 in (c): "/etc not read-only in the unit only (ProtectSystem)" |
  | NC-C3 | `2mrr0zrw…` | 11:46:18–11:46:43 | exit 1 in (c): nixConf changed |

- **Status:** R2 is **provisional**. R3, R4 and R5 are outstanding.
  S5 stays WITHHELD; the count stays at 39 of 42.

### R3, R4 and R5 results (2026-12-23)

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted. **Test code only:**
`nix/tests/nixos/nix-attest.nix` (two subtests: R3 replaces the earlier
V08 subtest, and A03 is new) and `internal/nixattest/nixattest_test.go`
(`TestProduceUserFiles`). No production code or configuration changed.

**R3 (V08), VM.** The earlier subtest appended `max-jobs = 2` (not an
allowlisted setting) and only checked that the reader accepted, before
and after a restart. The new subtest:

1. checks that the document's metadata for `/etc/nix/secret.conf` equals
   the file's `stat` (dev, inode, size, `mtime` and `ctime` in ns), so the
   comparison is valid;
2. appends `extra-experimental-features = ca-derivations` (an
   allowlisted value) and asserts the size and `ctime` changed, and that
   the new `ctime` is later than the daemon's start;
3. asserts no restart: the `InvocationID` and `MainPID` are unchanged;
4. asserts the document is byte-identical: SHA-256 and inode unchanged,
   and the parsed document equal. It still carries the old source
   metadata (≠ the current `stat`), and the new feature is absent from
   its derived values. The reader accepts the **same** invocation and the
   SHA-256 is unchanged afterwards;
5. restarts the daemon and asserts:
   - a new `InvocationID`, equal to systemd's, with the unit's `MainPID`;
   - a later start and a different SHA-256;
   - the source's metadata equals the current `stat`, and its `ctime` is
     ≤ the new start;
   - `ca-derivations` is now derived, and the reader accepts the new
     invocation;
6. reverts, restarts, and checks the settings equal the original ones.

Observed in the development run: size 46 → 91 bytes; the edit was 0.41 s
after the daemon's start; the invocation changed
`3c149a8e…` → `25787632…`; and the SHA-256 changed `f35f9511…` →
`51080aff…` only after the restart.

**R4 (A03).** Semantics of the pinned Nix 2.35.6 (source
`/nix/store/zqzyaq01d4paz8gp3xnlzldwmagc33qq-source`):

- `loadConfFile` (`libstore/globals.cc:111-136`) applies `nix.conf`, then
  `nixUserConfFiles()` in reverse. With no `NIX_USER_CONF_FILES` or XDG
  variables (both forbidden in the daemon's environment), that is
  `/etc/xdg/nix/nix.conf`, then `$HOME/.config/nix/nix.conf`, with root's
  home from passwd (`HOME` is forbidden too).
- `Config::set` (`libutil/configuration.cc:27-42`): `extra-X` appends to
  `X` if `X` is appendable, and a plain `X` replaces it. `trusted-users`
  is a `Strings` setting and `experimental-features` a set; both are
  appendable (`:354-475`).
- `applyConfig` (`:175-197`) applies a file's experimental-feature
  settings before its other settings.

This matches A03's criterion. The producer doesn't implement these rules:
its values come from the daemon binary's own `nix config show`.

- **Unit:** `TestProduceUserFiles` (fake host, the binary's output given):
  - both files absent: recorded missing;
  - root's file present: tracked with its metadata;
  - both present: tracked in Nix's order;
  - root's file present while the binary reports the defaults: the
    document carries the defaults, so the producer doesn't parse settings
    from the files;
  - in every case the binary ran with exactly the daemon's environment;
  - root's file changed after the daemon's start: incomplete.
- **VM (additional to A03's U level):** subtest "S5 R4 (A03): user files
  tracked absent and present; nix.conf overridden, extra- appended, as the
  daemon's own binary resolves". Observed:

  | Step | Files | `trustedUsers` | `experimentalFeatures` |
  |---|---|---|---|
  | absent | — | `[root]` | `[fetch-tree, flakes, nix-command]` |
  | override and `extra-` | root's: `trusted-users = a03-override`, `extra-experimental-features = ca-derivations` | `[a03-override]` | `+ ca-derivations` |
  | XDG `extra-`, root's override | as above + XDG: `extra-trusted-users = a03-xdg` | `[a03-override]` | `+ ca-derivations` |
  | `extra-` in both | XDG as above; root's: `extra-trusted-users = a03-extra` | `[a03-extra, a03-xdg, root]` | base |
  | restored | — | `[root]` | base |

  At each step:
  - the document's values equal root's independent run of the daemon's
    binary with the daemon's environment (`env -i` with
    `/proc/<MainPID>/environ`);
  - the user files are tracked as present (metadata = `stat`) or missing;
  - the XDG file precedes root's file in the sources;
  - the reader accepts.

  The `a03-*` names are not real users.

**R5, negative controls.** Each control is a single mutation in an
isolated copy (`tar` of the tree without `.git`):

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

**Runs:**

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

- **Unit controls:** `go vet ./internal/nixattest/ && go test -count=1
  ./internal/nixattest/` in each copy; each exited 1 at the tests listed.
- **Go checks** (Go test file changed): `go clean -testcache && make
  fmt-check lint test` exited 0, with 35 package runs `ok` and none cached.
  The first attempt stopped at `fmt-check` (`gofumpt` layout of the new
  test); that was fixed, and it's not a test failure.

**Matrix rows:**

- V08's R3 entry and A03's R4 entry are satisfied.
- The R5 controls now exist for V06/A06 (1), N10 (2), A07 (3) and A08 (4).
- V12's R2 entry remains provisional.

**Status:** R1 passed; R2 **provisional**; R3, R4 and R5 **passed**.
S5 stays **WITHHELD** (R2's open item and the owner's review); S8 stays
39 of 42. VM evidence only; no hardware claim.

### R2 disposition and S5 acceptance review (2026-12-23)

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted (93 entries before
this task). **Test code only:** `nix/tests/nixos/nix-attest.nix`. The
authoritative record, including the decision proposal and the 28-row S5
evidence index, is proposal §4 "R2 disposition and S5 acceptance review
(2026-12-23)". This section records the working detail.

**Test changes:**

- **Probe:** three more Varlink calls from the controller's unit, all
  recorded as baseline denials: `io.systemd.Manager.Reload`,
  `io.systemd.Manager.EnqueueMarkedJobs` (`--more`) and
  `io.systemd.Job.ClearAll`.
- **(b):** each of those must be refused by authorization
  (`PermissionDenied` or `InteractiveAuthenticationRequired`).
- **(e):** root's `Reload` and `EnqueueMarkedJobs` succeed, showing the
  requests are valid. No marker is left. These calls run before the
  `pre_vl` snapshot, because a reload changes `/run/systemd`'s own
  timestamp.
- **Observational:** `r2_pk_decision` decodes polkit's reply `(bba{ss})`
  as authorized, challenge, not authorized, or `error <name>`.
  `r2_pk_query` extracts the subject (kind; name or uid, never the
  pidfd), the action and the details. Every query is printed with its
  decision. Each D-Bus refusal prints its own query's decision, linked by
  subject name. The controller's Varlink queries are printed by subject
  uid.

**Source facts** (systemd 262, pinned:
`/nix/store/hgvj3r5rf0hxx242vx92z8p6a0bzr3zf-source`):

- `src/core/varlink.c:428-446` binds the methods.
- `SetProperties` (`varlink-unit.c:1857-1908`) dispatches only `Markers`
  (`:1840-1855`). A `TasksMax` request fails dispatch, giving
  `InvalidParameter`.
- polkit `manage-units` is called with `details = NULL` by
  `SetProperties` and `EnqueueMarkedJobs` (`varlink-manager.c:329-360`).
- `Reload` and `Reexecute` use `reload-daemon` with no details.
- `Job.ClearAll` uses verb `clear-jobs`; `Job.Cancel` uses the unit and
  verb `cancel`, but needs an existing job first.
- `StartTransient` uses the new unit and verb `start`.
- The shutdown methods use `varlink_check_privileged_peer` (root only).
- The Varlink polkit subject (`bus-polkit.c:793-799`) is `unix-process`
  with `pidfd` and `uid` only.

**Runtime results:**

- **Baseline:** every Varlink candidate tried was refused with
  `PermissionDenied`, and every polkit query (9 D-Bus, 4 Varlink) got
  error `ServiceUnknown`.
- **NC-A:** the three `set-environment` queries were **authorized**;
  every other query, including all 4 Varlink queries, was **challenge**.
- **NC-B:** the three `set-property` (`nix-daemon.service`) queries were
  **authorized**; every other query, including all 4 Varlink queries, was
  **challenge**. The Varlink requests returned
  `InteractiveAuthenticationRequired`.
- **Not run:** `Reexecute` and the shutdown methods (disruptive);
  `Job.Cancel` (needs a pending job); `StartTransient` (outside R2's
  scope).

**Observed vs inferred:**

- The decisions above are decoded from the reply payloads: observed.
- The linkage to D-Bus operations is by subject name, a verified
  identifier.
- The two detail-less `manage-units` Varlink queries can't be told apart
  (no pid in the subject). Both had the same decision, so each request's
  decision is still observed.
- The decisions in the earlier R2 runs remain inferred, as recorded in
  "R2 result" and "R2 follow-up".

**Runs:**

| Run | Derivation | Window (UTC) | Result |
|---|---|---|---|
| positive, development | `83ss2shd…` | 15:03:18–15:03:52 | exit 1, fixture (a root `Reload` changed `/run/systemd`'s timestamp in a later comparison); not counted |
| positive | `6cndbid0…` | 15:04:19–15:04:53 | executed, exit 0, 21/21 |
| NC-A (copy `/tmp/r345/nc-A`, `nc_apply2.py A`) | `mcr9qi7h…` | 15:05:05–15:05:39 | executed, exit 1 in R2 (a) |
| NC-B (copy `/tmp/r345/nc-B`, `nc_apply2.py B`) | `wns0clak…` | 15:05:45–15:06:18 | executed, exit 1 in R2 (b) |

NC-C1–C3 weren't rerun: the file-system path is unchanged.

**Classification:** R2 **provisional, owner decision required**:

- no narrowly grantable Varlink control exists;
- whether criterion 6 is part of R2/V12 acceptance is ambiguous;
- the decision proposed in proposal §4 is not made here.

**S5:** 25 of 26 mandatory rows PASS; V12 is OPEN pending that decision.
S5 stays **WITHHELD**; S8 stays 39 of 42.

### Owner decision on R2 criterion 6, and S5 acceptance (2026-12-23)

Documentation, plus one verification run. Branch `m3/host-build`, HEAD
`3dd0279`, uncommitted (93 entries). The authoritative record, with the
decision verbatim, R2's five-attempt table and the revised index, is
proposal §4, "Owner decision on R2 criterion 6, and S5 acceptance
(2026-12-23)". The sections above (R2 result, follow-up, disposition) are
kept as written: they predate this decision.

**Owner decision (approved 2026-12-23):**

> R2 criterion 6 is recorded as not safely testable with pinned systemd 262. It does not add a mandatory requirement to V12. The existing baseline denial and continued refusal under NC-A and NC-B remain documented evidence. R2 may therefore be assessed against V12's original five-attempt acceptance condition.

**R2: PASSED** on V12's five attempts: `set-environment`, restart,
`set-property`, write `nix.conf`, write the attestation.

- **VM:** `nixos-nix-attest` `ax75mdrz…` (executed, exit 0, 21/21), the
  subtests "S5 R2 setup", (a), (b), (c), "V12's restart and attestation
  write…", (d) and (e).
- **Controls:** NC-A caught in (a), NC-B caught in (b) (`mcr9qi7h…`,
  `wns0clak…`; polkit **authorized**, decoded). NC-C1–C3 caught in (c)
  (`9vm3bddj…`, `74aavwlq…`, `2mrr0zrw…`). These ran against test
  `3bec7207…`. A diff of the (c) subtest, the probe's `c-`/`v12-` lines,
  `r2_denied` and `r2_state` against the current test shows only
  line-number changes.

**Not claimed:**

- the Varlink negative control: recorded as not safely testable;
- `TasksMax` over Varlink: rejected before authorization, not
  authorization evidence;
- polkit decisions of the earlier R2 runs: inferred.

The Varlink refusals (baseline; under NC-A and NC-B, a decoded challenge)
are supplementary evidence.

**N13 re-verified:** `nixos-host-exec`
`/nix/store/gnx1h0zyzasd6q6kif089gq7zadpnbkc-vm-test-run-strata-host-exec.drv`.

- Executed 2026-12-23 15:18:06–15:20:28 UTC; exit 0; 15/15.
- The subtest "daemon restart mid-build…" asserts UNCERTAIN
  `daemon-restarted` row 4, `daemonInvocation` before ≠ after, and
  admission `blocked`.
- Reason for the rerun: N13's earlier run ("HX", MON1 increment)
  predated this campaign's changes and had no recorded derivation.

**Unit evidence check:** every unit test cited in the index passed in the
`strata` package check of the R3–R5 non-VM build (`--- PASS` twice each,
no `--- FAIL`). No Go code changed since.

**S5: ACCEPTED 2026-12-23.** All 26 mandatory rows PASS; V02 and V05 are
supporting. The qualifications (V04, N07, A10, V09, A07, A11) are within
each row's own wording. O1–O5 remain additional and open.

**S8:** 39 of 42, unchanged by owner instruction. *[Superseded the same
day: 40 of 42; "S8 accounting decision (2026-12-23)" below.]* S5 is a row of the
proposal's §6 table, so whether its acceptance counts there is left to
the owner (proposal §4, accounting note).

### S8 accounting decision (2026-12-23)

Documentation only; no test was run. Owner decision, verbatim:

> S5 is accepted as of 2026-12-23, with all 26 mandatory rows passing. Because S5 is one of the 42 rows in the S8 acceptance inventory, its acceptance counts toward the S8 passed total. The S8 total is therefore updated from 39/42 to 40/42.

The authoritative S8 inventory (proposal §6) now reads **40 of 42
passed**: 40 passed, S8-M13 excluded by design, C-E7 unassigned. The
"39 of 42" figures in this file are snapshots of their dates. Where a
line read "now 39 of 42", it now carries a dated pointer. *[Later the
same day: C-E7 reclassified NOT APPLICABLE by owner decision, "C-E7
reclassification (2026-12-23)" below; the total stays 40 of 42.]*

- **S5's evidence matrix** (§4): 28 rows, 26 mandatory and 2
  supporting (V02, V05).
- **The S8 inventory** (§6): 42 acceptance rows, including S5. Now 40
  passed, S8-M13 excluded by design (not a failed row), and C-E7
  unassigned (not passed).
- **The Varlink limitation** (R2 criterion 6): not safely testable under
  pinned systemd 262. It is not a demonstrated pass, and not a reason to
  weaken the authorization boundary.
- No other acceptance status changed.

R1–R5 remain passed, and S5 remains ACCEPTED (2026-12-23). O1–O5 remain
additional, non-mandatory open investigations.

### C-E7 re-verification (2026-12-23)

Documentation only; source inspection, no test or build run. Branch
`m3/host-build`, HEAD `3dd0279`, uncommitted (93 entries, unchanged).
Authoritative record: proposal §2.3, "C-E7 re-verification (2026-12-23)".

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

*[Superseded the same day: the owner reclassified C-E7 as NOT APPLICABLE;
"C-E7 reclassification (2026-12-23)" below.]*

### C-E7 reclassification (2026-12-23)

Documentation only; no Go test, Nix build or VM run. Authoritative
record: proposal §2.3, "C-E7 reclassification (2026-12-23)"; §6 row
and Totals. Owner decision, verbatim:

> No seventh production path into `hostbuild.Classify` exists in the current production source tree. C-E1–C-E6 cover all six identified production paths. C-E7 has no acceptance condition and must not be treated as a pending test or an acceptance failure.

- **C-E7: NOT APPLICABLE.** It was UNASSIGNED until this decision
  (owner review 2; re-verified above). This is an owner-approved
  classification, not a test result. It is not passed, not counted as
  passed, and has no acceptance condition. No C-E7 test or criterion
  was invented.
- **The reason** is the absence of a seventh production path into
  `hostbuild.Classify`. It is not a failed or skipped test.
- **C-E1–C-E6 remain passed** and cover P1–P6. Revision 9's E1–E8
  mapping remains unrecoverable.
- **Point in time:** based on the 2026-12-23 inspection of the
  production source. A new production caller of `Classify` triggers
  reassessment, and a newly defined criterion and evidence.
- **Accounting:** 40 passed, 1 excluded by design (S8-M13), 1 not
  applicable (C-E7), 0 unassigned; 42 rows, each counted once. The S8
  total stays **40 of 42**. S5 (ACCEPTED 2026-12-23), R1–R5 and every
  other row are unchanged. The Varlink limitation (R2 criterion 6) is
  unchanged, and O1–O5 remain non-mandatory open investigations.

### Negative controls (required, none done)

No negative control or mutation has been recorded for `internal/nixattest`.
*Updated 2026-12-23 (R5):* all four were done and caught ("R3, R4 and R5
results (2026-12-23)" above). The statement above is kept as written
before R5.
Required (§4, R5): the reader ignores `InvocationID`; the reader opens
without `O_NOFOLLOW`; the producer accepts an unknown environment variable;
the reader accepts `use-cgroups = true`. Each counts only if the test for
its specific regression detects it.

### Outstanding (§4 closure campaign)

R1 current-tree `nixos-nix-attest` rerun; R2 V12's three missing denials
in the VM; R3 V08's byte-identity and post-restart assertions; R4 A03's
present-user-file and `extra-` unit cases (A08 verified covered); R5 the
four negative controls; R6 this mapping (done here and in §4). Additional,
not required: O1 Go-producer publication concurrency (VM), O2 concurrent
restart/read, O3 a real producer kill (no test-only production fault point
without separate approval), O4 the missing-executable VM test, O5 API and
controller-log secret checks.

*Updated 2026-12-23 (R1):* R1 is done (PASS; "R1 result (2026-12-23)"
above). Outstanding: R2, R3, R4 (A03 only) and R5. S5 stays WITHHELD.

*Updated 2026-12-23 (R2):* R2 is done (PASS; "R2 result (2026-12-23)"
above). Outstanding: R3, R4 (A03 only) and R5. S5 stays WITHHELD.
*Updated 2026-12-23 (R2 follow-up):* R2 is provisional: its Varlink
negative control is unresolved ("R2 follow-up (2026-12-23)" above).
*Updated 2026-12-23 (R3–R5):* R3, R4 and R5 passed ("R3, R4 and R5
results (2026-12-23)" above). Outstanding: R2's Varlink negative control,
then the owner's review. S5 stays WITHHELD.
*Updated 2026-12-23 (R2 disposition):* no narrowly grantable Varlink
control exists in systemd 262. The open item is an owner decision on R2
criterion 6 (proposal §4, "R2 disposition and S5 acceptance review").
*Updated 2026-12-23 (owner decision):* decided. R2 passed; **S5 is
ACCEPTED**. Nothing of the closure campaign remains outstanding; O1–O5
are additional. S8: **40 of 42** (owner accounting decision, 2026-12-23).

## R-S slices 1–2: journal ownership and N-1 (acceptance follow-up)

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted. Scope: R-S slice 1
(controller-wide ownership and readiness) and slice 2 (N-1: completing a
committed no-op), with owner Findings A–C resolved. G3 stays open (its
criterion unchanged); S8 stays 28/42; R-M is deferred; physical power
loss is pending.

### Ownership lifetime (slice 1, Finding A)

- `buildctl.AcquireOwner(stateDir)` takes an exclusive, non-blocking flock
  on `<stateDir>/builds.owner` (opened `O_NOFOLLOW|O_CLOEXEC`, a regular
  0600 file). The `Owner` holds a **raw descriptor**, not an `*os.File`:
  no garbage-collector finalizer can close it.
- The controller acquires it in `recoverBuilds`, before any journal is
  opened, and retains it in `Controller.buildsOwner` for the process's
  life, **also when recovery fails** (Builds is dropped, the Owner is
  not). It is released only by `releaseBuildsOwner`, deferred in `serve`:
  at orderly shutdown, after `Run` shut host builds down and the API
  stopped. SIGKILL or any exit releases it by the kernel's descriptor
  closure.
- `Manager.Recover` refuses without a held `Owner` of its directory; it
  runs once; the Manager is usable only after every build recovered and
  only while its Owner is held (`readyLocked`).
- Guarantee, precisely: held from acquisition until orderly shutdown or
  process exit, independently of any Manager's reachability. Earlier
  wording ("held for the process's life" by the Manager's `*os.File`)
  was not true: an unreachable Manager's descriptor could be closed by
  the GC (observed once as a test failure).
- Tests: `TestOwner*` (12: not ready before Recover, second owner busy,
  recovery failure keeps ownership with the Manager dropped and the GC
  run, survives GC with every reference dropped, orderly shutdown
  releases, safe open, cross-process busy and SIGKILL release, descriptor
  not inherited by the inspected child, empty state, partial recovery,
  concurrent Recover); controller `TestHostBuildRoutesRecoveryFailed`
  (ownership kept after a failed recovery, released by
  `releaseBuildsOwner`) and `TestRecoverBuildsOwnerBusy`. The
  inheritance test shows only that the inspected child has no descriptor
  of the ownership file and can't take the lock.

### Completing a committed no-op (slice 2, N-1)

- After the `NOOP` commit point only a genuine verification failure
  (`errNoopUnverified`: evidence missing or not matching its record, not a
  verified no-op, not of this build's final-checked plan, output and
  output root) ends the build FAILED, live or at startup. Any other
  error (an append, a read, the registration, the release) is
  operational: live, the build stays pending (no FAILED, no live retry);
  at startup, recovery stops and host builds stay unavailable until a
  restart completes it.
- Completion is idempotent: `STATE{to SUCCEEDED}` is appended only if the
  replayed state is not SUCCEEDED; `TERMINAL` only if absent; the root
  release is retried by recovery.
- View: `completion: "pending"` (API, `record.json`) while a `STATE`
  record set SUCCEEDED or FAILED without `TERMINAL` (the workflow's FAILED
  path has the same window); `outcome` and `completedAt` empty, not
  settled, still busy for admission (superseded by R-S slice 3 when the
  failed append was INDETERMINATE: blocked `journal-refused`), never
  `lastSucceeded`. Absent
  otherwise, so earlier `record.json` files are unchanged (no `RECOVERY`
  records at upgrade). CLI: `SUCCEEDED*`/`FAILED*` with an explanation;
  `--wait` keeps waiting. Administration guide updated.
- **R7 (b) correction (Finding B):** the accepted VM expectation that
  recovery repeats `STATE{SUCCEEDED→SUCCEEDED}` (finding F1) is
  superseded: recovery adds `TERMINAL ROOTS_RELEASE_INTENT ROOTS_RELEASED`
  (and `RECOVERY` when `record.json` differed); exactly one `STATE` to
  SUCCEEDED in the journal. `r7_recovered` derives "a `STATE` was added"
  from the expected records; every other R7 assertion is unchanged. This
  is a correction of a test expectation, not of the N-1 invariant.

### Deterministic journal fault injection

`buildjournal.SetAppendFaultForTest` fails `Append` at `before-write`
(nothing written: not committed) or `after-commit` (the record durable,
`Append` returning an error as a failed `head.json` write does; since R-S
slice 3 that outcome is INDETERMINATE and refuses the journal object;
since slice 4 it models a `head.json` update whose synchronous repair
also fails, neither attempted),
selected
per build directory and record type. It panics outside a test binary
(`testing.Testing()`); nothing in production calls it, and no
configuration, environment variable, flag or API reaches it; not
installed, `Append` is unchanged (one atomic load per stage). Cost: the
`testing` package is linked into `strata-controller` and `strata`, but
the linker keeps three symbols (`testing.init`, its init task,
`testing.supportedTypes`): +11 KiB unstripped, +8 KiB stripped for the
controller, `strata` unchanged in size; no `-test.*` flag is registered.
A build-tag alternative would drop the N-1 tests from plain `go test
./...`; not adopted. N-1 tests run unchanged as uid 0 (user namespace).

### Validation: Git-backed and `path:` flakes (Finding C)

A Git-backed flake (`.#…`, `make nix-check-novm`) sees only tracked
files: with the new untracked `owner.go` and `testfault.go` it can't build
the working tree (exit 2, "undefined: fault"), and untracked test files
were never part of its derivations. Without staging, validation used
`path:$PWD#…`, which includes the working tree: every `.go` file of the
derivations' source (219) was compared byte for byte with the tree.
`--no-build` evaluation only proves evaluation; the derivations were
built.

| Check | Command | Result |
|---|---|---|
| fmt, lint, unit, race | `make fmt-check lint test test-race` (cache cleaned) | exit 0 |
| uid 0 | `unshare -r` test binaries: `buildctl` 185 pass; `buildjournal` 15 pass; `controller` 74 pass, 1 fail (`TestTargetStateFailsClosed`: pre-existing, `chmod`-based, bypassed by uid 0; unchanged file) | as stated |
| evaluation | `nix flake check path:$PWD --all-systems --no-build` | exit 0 |
| non-VM checks built | `nix build path:$PWD#checks.x86_64-linux.{actions-lint,build,examples,go-fmt,go-lint,installer-system,module-eval,nix-fmt,nix-lint,reference-host}` | exit 0 |
| VM | `nixos-host-build` (51 subtests, incl. corrected R7 (b), R7 (c), (d), observer, R8 and later), `nixos-host-build-prod` (11), `nixos-host-exec` (15), `nixos-host-boot` (12): each executed, one at a time | exit 0 each |

Mutations (each restored and hash-verified; none counted on a compile
failure): ownership: a GC-closable descriptor, the controller releasing
ownership on failed recovery, Recover without an Owner, Close keeping the
lock, readiness ignoring Close, readiness guard removed, flock removed,
ready set early, run-once removed; N-1: live guard, idempotent `STATE`,
recovery continuing after an operational error, read errors classified as
unverified, pending completion not shown, `lastSucceeded` non-final, CLI
marker, CLI `--wait` message: all caught.

## R-S slice 3: typed journal outcomes and fail-closed propagation

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted. Scope: R-S slice 3
only. Not implemented here: head or metadata repair after an fsync,
adoption of a durable record after an error, tail cleanup or truncation
(slice 5), recovery authority for forensic copies, R-M. Owner locking
and the N-1 no-op semantics are unchanged. G3 stays open (its criterion
unchanged); S8 stays 28/42; physical power loss is pending.

### Outcome model

`buildjournal.Append` returns exactly one outcome (`outcome.go`):

| Outcome | Returned as | When | Bytes written | Journal object after |
|---|---|---|---|---|
| COMMITTED | the record, `nil` | written, fsynced (the commit point, unchanged) and `head.json` replaced | the record, `head.json` | as before (metadata-degraded becomes usable) |
| NOT_COMMITTED | `*AppendError`, `ErrNotCommitted` | unknown type, invalid payload, encoding error, the file can't be opened or stat'ed, test fault `before-write` *[superseded in part by R-S slice 5a (D4): a failed `stat` and a journal path that is a symbolic link (ELOOP) are REFUSED; since 5a also a write or fsync error whose verified cleanup succeeds]* | none | unchanged (usable or metadata-degraded) |
| INDETERMINATE | `*AppendError`, `ErrIndeterminate` **and** `ErrJournalRefused` | write or fsync error (bytes may be in the file) *[superseded by R-S slice 5a: only when the verified cleanup can't prove the attempt absent; otherwise NOT_COMMITTED]*; `head.json` not replaceable after the record's fsync (`Durable: true`: the record is durable and in `Records`; also test fault `after-commit`) | possibly (write/fsync); the record (head stage) | refused |
| REFUSED | `*AppendError`, `ErrJournalRefused` (a corrupt journal: also `ErrCorrupt`) | the object is refused or corrupt; size drift (`ErrSizeDrift`, which refuses it) *[R-S slice 5a (D4) adds: failed `stat`, symbolic link, not a regular file, not the verified file]* | none (no bytes, no `head.json`) | refused (corrupt stays corrupt) |

`AppendError{Outcome, Type, Seq, Stage, Durable, Cause}` unwraps to its
sentinel(s) and its cause, so `errors.Is`/`errors.As` and
`buildjournal.OutcomeOf` work through any `%w` wrapping and `errors.Join`.
Only a `nil` error permits a dependent effect.

**Interim, for owner review:** a `head.json` failure after the record's
fsync is reported INDETERMINATE (`Stage: "head"`, `Durable: true`), never
COMMITTED with a `nil` error: the commit point is not redefined in this
slice. The record is durable and a restart accepts it (Open tolerates a
head one record behind). R-S slice 4 decides COMMITTED + metadata-degraded
with the GATE repair-or-abort. **Decided by R-S slice 4 (superseding the
"COMMITTED + metadata-degraded" expectation):** synchronous repair:
COMMITTED only if one synchronous `head.json` repair succeeds; otherwise
this INDETERMINATE (`Durable`) stands; a restart adopts the record (see
"R-S slice 4").

### Journal states and transitions

| From | Event | To |
|---|---|---|
| (Open) | `head.json` current | usable |
| (Open) | `head.json` exactly one record behind, or missing with one record | metadata-degraded |
| (Open) | invalid record followed by valid ones, or inconsistent `head.json` (§12.3) | corrupt |
| usable / metadata-degraded | COMMITTED | usable |
| usable / metadata-degraded | NOT_COMMITTED | unchanged |
| usable / metadata-degraded | INDETERMINATE or size drift | refused |
| refused | anything | refused (permanent for the object) |
| corrupt | anything | corrupt (REFUSED outcome, `ErrCorrupt`) |

`Journal.State()`, `Refused()` (reason) and `Writable()` (nil, or the
REFUSED error an append would return) expose it. Refused is in-process
state of one `*Journal`: it is never written to the journal, `head.json`
or `record.json`; a restart opens a new object from the files.
Metadata-degraded is not refused and doesn't block anything; no repair is
attempted (only the next committed append's ordinary `head.json` update).
(Superseded by R-S slice 4: nothing is appended or acted on while
degraded; `RepairHead` adopts the record first, a failed repair refuses
the journal, and it blocks admission as `journal-metadata-degraded`.)

### Refusal invariant

After a refusal no further byte is appended to that journal by this
process, and no effect outside the journal is taken for that build:
every operation that would create or remove a root link
(`hostroots.Release` — also with an already committed, pending release
intent, which otherwise unlinks without a new record —
`CleanupTemporary`, `register` (input and output roots),
`IntendBuildRoot`, `CompleteBuildRoot`, `RecoverRoot`, `Recover`) checks
`Writable()` first and returns the REFUSED error before any effect, Nix
call or record. A corrupt journal keeps its existing paths
("journal-corrupt: not touched" in recovery; `ErrRefused` in
`RecoverRoot`).

### Append audit (51 production sites)

Every site acts only on `nil` (COMMITTED); returns or wraps the error
with `%w`; and nothing it does after a failure appends (any later append
would be REFUSED by the journal itself). Pinned by
`TestAppendSiteInventory` (AST scan of `internal/`: a new, moved or
removed site fails until audited).

| Package | Sites (record types) | After a non-COMMITTED outcome |
|---|---|---|
| `hostroots` (26, via `appendRec`, `"journal: %w"`) | `ROOT_INTENT` ×2, `ROOT_CREATED` ×3, `ROOT_FAILED` ×5, `ROOTS_RELEASE_INTENT`, `ROOTS_RELEASED`, `RECOVERY` ×5, `TMP_CLEANUP`, `STATE`, `TERMINAL`, observation (`ROOT_MISSING`/`ROOT_MISMATCH`…), `ROOT_REREGISTERED`, `ROOT_RECOVERED` ×2, `ROOT_RECOVERY_REFUSED` ×2 | returns: no link created or removed after the failed record (an intent's link work happens only after the intent is COMMITTED; `ROOTS_RELEASED`/`RECOVERY` failures stop before cleanup); unresolved intents are settled by startup recovery |
| `hostexec` (12) | `GATE` (Nix aborted, never released), `GATE_RELEASED` (client killed), `CLIENT_EXIT`, `MONITOR`, `EVIDENCE`, `TERMINAL`, `STATE`, `RESOLVE_INTERRUPTED`, `RESOLVE_REFUSED`, `RESOLUTION` (no root release unless COMMITTED), `RECOVERY`, `PATH_B` | returns `"journaling X: %w"`; realization records after the gate are settled by recovery (Path B) |
| `buildctl` (13) | `ADMITTED`, `STATE` ×4, `TERMINAL` ×2, `DRYRUN`, `FINAL_CHECK`, `PLAN`, `NOOP`, `RECOVERY` (record regenerated), `ROOT_RECOVERY_REFUSED` | returns `%w`; `fail()` (compensating `STATE FAILED`/`TERMINAL`/release) never runs on a refused journal |

Changes found necessary by the audit:

- `hostexec` `ROOT_INTENT` (`executor.go`): was `pre("build root intent:
  %v", err)` — the classification lost and every failure labelled a
  precondition, so the workflow appended `STATE FAILED`/`TERMINAL` and
  released roots after it. Now an INDETERMINATE/REFUSED outcome is
  returned with `%w` and is **not** `ErrPrecondition`; only a refusal or
  NOT_COMMITTED (nothing written) stays a precondition.
- `buildctl.run` and the workflow's precondition branch skip `fail()`
  when the journal refuses (`Writable() != nil`) or the error is
  `ErrJournalRefused`: no compensating append, no release.
- `protect` and the no-op output root no longer flatten a refusal-class
  error into a `refused-input-unprotected` refusal (`%v`); it is returned
  with `%w`.
- `Create`: an INDETERMINATE `ADMITTED` keeps the build known to the
  Manager (no workflow), so admission is blocked; NOT_COMMITTED leaves it
  untracked as before.
- `ops.go` recover-root: a refused journal is condition 1
  (`journal-refused`, 409 not-eligible) and `ROOT_RECOVERY_REFUSED` is
  journaled only to a writable journal (before: only "not corrupt").
- Retention counts a SUCCEEDED build only if its journal is writable: an
  indeterminate `TERMINAL` never causes an older build's root release
  (fewer counted builds only keep more roots).
- Executor preconditions, `Resolve` and startup `Recover` return the
  refusal (`%w`, not a precondition, not a `ResolveError`) on a refused
  journal, before any observation or record.

### Admission and views

- `hostbuild.BuildStatus.JournalRefused` (from `Journal.State()`),
  reason `journal-refused`: checked **first**, blocked whatever the
  build's state (pending through terminal, unresolved, resolution pending,
  resolved) and whatever its other fields; refusal code
  `refused-orphan-build`. `journal-corrupt` is unchanged and distinct;
  metadata-degraded doesn't affect admission (superseded by R-S slice 4:
  blocked, `journal-metadata-degraded`).
- API: summaries and records carry `journal {state, reason}` when the
  journal isn't usable (`metadata-degraded`, `refused`, `corrupt`), set by
  Show and List from the controller's process state, never in
  `record.json`. `lastSucceeded` skips a refused journal's build.
- CLI: `strata host show` prints a `Journal:` line; `--wait` stops (exit
  2, never a result) when the journal is refused, settled or not.

### Changed expectations of earlier tests (stricter, not weaker)

- `TestAppendFaultInjection` (slice 2): an append after an `after-commit`
  fault now returns REFUSED with no byte written (it succeeded before);
  a reopen is metadata-degraded with the durable record and appends.
- `TestNoopLiveOperationalFailure` "STATE committed, its append failed":
  admission blocked `journal-refused` (was `busy`); every other
  assertion unchanged.
- `TestReleaseIntentWriteFails`: admission blocked `journal-refused` (was
  open: the build is terminal and the size drift now refuses the object);
  added: open again after the restart.
- `TestResolutionReleaseWriteFails`: `journal-refused` (was
  `resolution-release-pending`; both blocked).
- `inject` (test helper) lost its always-1 `times` parameter (lint).

### Tests

`buildjournal`: `TestAppendNotCommitted` (4 causes: no bytes, usable,
appends after), `TestAppendSizeDriftRefuses`,
`TestAppendWriteErrorIndeterminate` (`/dev/full`: ENOSPC),
`TestAppendHeadFailureIndeterminate` (`head.json` a directory; the
after-commit fault), `TestStatesDistinct`, `TestOutcomeOf`, each outcome's
sentinels checked through three `%w` layers and `errors.Join` (and
absent sentinels checked absent); permanence: six types, including an
unknown one, REFUSED with journal and `head.json` bytes unchanged;
`TestAppendSiteInventory`. `hostbuild`: every state × five neighbour
sets. `hostroots`: `TestRefusedJournalNoRootEffects` (pending release,
temporary link, input/build/output registration, recover-root, repeated
recovery: no file, link, Nix call or record changes; restart recovers),
`TestCorruptJournalRecoveryUnchanged`. `hostexec`:
`TestRealizeRootIntentOutcome`, `TestRefusedJournalExecutor`. `buildctl`:
`TestRefusedWorkflowNoCompensatingRecord` (`STATE`, `PLAN`,
`ROOT_INTENT`, `ROOT_CREATED`, `DRYRUN`, `FINAL_CHECK`: nothing after the
record, no realization, roots kept, admission blocked, view, no
`record.json` field; restart settles FAILED and reopens admission),
`TestRefusedAdmitted`, `TestNotCommittedAdmitted`,
`TestRefusedRetentionAndRecoverRoot`, `TestProtectKeepsRefusal`. `hostcli`: `TestJournalRefusedView`.

### Limitations

- An fsync error is classified by code inspection (the same path as a
  write error); only the write error is exercised (`/dev/full`). (R-S
  slice 4: the test fault `record-fsync` now exercises it.)
- After an INDETERMINATE write the file may hold a partial or complete
  record the object doesn't know; nothing cleans it (slice 5; *superseded
  by R-S slice 5a: the verified cleanup removes it in process when it can
  prove it, below*); the next
  Open quarantines a torn tail or accepts a complete record.
- The refusal lasts until the controller restarts; there is no in-process
  recovery (by design: no repair in this slice).
- Several entry checks are defence in depth: where the first effect is an
  append, the journal itself refuses it, so removing the check changes no
  observable effect (mutations below, "equivalent").

### Mutations (one at a time; restored and hash-verified)

34 mutants; a compile failure, a panic or a failure without a test
assertion is never counted as caught. **30 caught**, among them:
refusal not checked; size drift or a write error classified
NOT_COMMITTED; a post-fsync `head.json` failure returned as `nil`
(COMMITTED); INDETERMINATE without `ErrJournalRefused` or without
refusing; metadata-degraded never set or never cleared; a NOT_COMMITTED
cause refusing; `Release` (pending intent), `CleanupTemporary` and
`register` without the entry check (the last two caught only after the
hostroots test was strengthened to count every Nix query and to require
the journal refusal, not a registration refusal); `RecoverRoot`'s
refused case; `JournalRefused` unset; admission ignoring it, validating
it, or checking it after busy; `ROOT_INTENT` back to a `%v` precondition
(two variants); `Resolve` and executor `Recover` without the check;
`ADMITTED` refusal not tracked; recover-root eligibility without it, or
appending `ROOT_RECOVERY_REFUSED` to it; retention counting a refused
build; `lastSucceeded` including it; the view field missing or persisted
in `record.json`; `protect` flattening the refusal (caught after adding
`TestProtectKeepsRefusal`); the CLI `--wait` ignoring it.

**4 survived, equivalent** (defence in depth; the first effect after the
removed check is an append the journal itself refuses, writing nothing):
hostroots `Recover` entry check, executor preconditions entry check,
`run`'s refusal guard and the workflow's precondition guard (`fail()`'s
first append is REFUSED, so neither a record nor a release follows).

### Validation

Commands (results in the slice 3 report, executed on the final tree):
`go clean -testcache && make fmt-check lint test test-race`; the package
test binaries as uid 0 (`unshare -r`); `nix flake check path:$PWD
--all-systems --no-build`; the non-VM checks built from `path:$PWD`; VM
suites one at a time from `path:$PWD`: `nixos-host-build`,
`nixos-host-build-prod`, `nixos-host-exec`, `nixos-host-boot` (the
`host-roots` scenarios run inside `nixos-host-build`).

## R-S slice 4: commit point, head.json repair and record adoption

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted. Scope: R-S slice 4
only (owner-authorised "Slice 4 — Head repair, recovery adoption and GATE
boundary", with the slice 4 instruction's policy choice below). Not
implemented: tail cleanup or truncation of a failed append (slice 5),
forensic-copy recovery authority, R-M, recovery of arbitrary partial
writes. Owner locking and the N-1 no-op semantics are unchanged. G3 stays
open (its criterion unchanged); S8 stays 28/42; physical power loss is
pending.

### Policy: synchronous repair (supersedes the slice 3 interim and part of the approved design)

Implemented: **synchronous repair in `Append`, adoption at a fresh
`Open`**. An append whose `head.json` update fails after the record's
fsync tries one synchronous repair before returning: COMMITTED only if it
succeeds, otherwise INDETERMINATE (`Durable`) and the journal object
refused, as in slice 3. A COMMITTED append therefore always leaves the
journal usable: no caller ever holds COMMITTED while `head.json` lags.

Why: the slice 4 instruction allows COMMITTED only when the commit
contract is met, requires INDETERMINATE and refusal if a synchronous
repair fails, refusal on any failed repair, and no append while metadata
is degraded. The approved design's variant (COMMITTED with a nil error
while `head.json` lags, the journal left metadata-degraded; a failed
repair-before-append NOT_COMMITTED with the journal still degraded) is
not among those options, so it is superseded: the implemented policy is
stricter in both cases and keeps every approved invariant (no side effect
before COMMITTED; `GATE` released only when COMMITTED and usable;
committed records never truncated; head at most one record behind).
Superseded statements: slice 3 "Interim, for owner review" (below, now
decided), "Metadata-degraded … doesn't block anything; no repair is
attempted", and the approved design's state-table rows "Usable —
committed, head.json fails → MetadataDegraded, nil" and "MetadataDegraded
— adopt or repair fails → MetadataDegraded, NotCommitted".

### The commit point

| # | Event (under `j.mu`) | On failure |
|---|---|---|
| 1 | validation: journal state (refused, corrupt), type, payload, encoding | REFUSED or NOT_COMMITTED; nothing written |
| 2 | repair before append, if `head.json` lags (only after a fresh `Open`) | REFUSED (stage `repair`); nothing of the record written; journal refused |
| 3 | open the journal, `fstat` against the expected size | NOT_COMMITTED (open/stat); size drift REFUSED + refused |
| 4 | the record's `write` | INDETERMINATE + refused (bytes may be in the file; slice 5) *[superseded by R-S slice 5a: verified cleanup; NOT_COMMITTED and usable when proven, else INDETERMINATE + refused]* |
| 5 | the record's `fsync`: **the record's durability point** (§12.2). From here the record is part of the journal: never rewritten, never written again; a later `Open` adopts it | before it: INDETERMINATE + refused, never COMMITTED, never `Durable` *[R-S slice 5a: an fsync error is cleaned up as row 4; never COMMITTED, never `Durable`]* |
| 6 | `head.json`: temporary file write, its fsync, close, rename over `head.json`, directory fsync | → 7 |
| 7 | if 6 failed: one synchronous repair (as `RepairHead`: the file verified against the validated records, the journal fsynced, step 6 again) | INDETERMINATE, `Durable: true`, the record returned; refused |
| 8 | return | COMMITTED (the record, `nil`) only after 5 and 6 (or 7): the record is durable **and** `head.json` durably names it |

The **COMMITTED outcome** is the only commit point a caller acts on: a
dependent side effect needs a `nil` error. The **durability point** (5)
is what restart recovery relies on. They differ only when 6 and 7 both
fail: the caller then has INDETERMINATE, and a later `Open` finds the
record. An fsync error (5) is never COMMITTED, whatever a later read of
the file shows: the bytes being readable (from the page cache) proves
nothing about the device.

### The role of head.json

`head.json` (`{seq, hash}`) is metadata derived from the journal, not a
second source of truth: the journal's records are authoritative.
`head.json` only detects lost trailing records (it names a record that
isn't there: corrupt) and bounds how far the journal may be ahead of it
(at most one record).

### Detection, repair and adoption

`Open` (unchanged classification, §12.3) verifies every record (form,
hash, canonical body, `seq` +1, `prev` chain, known type; a torn tail is
quarantined first) and then `head.json`:

| `head.json` | Records | State |
|---|---|---|
| names the last record | any | usable |
| exactly one record behind (hash matching) | ≥ 2 | **metadata-degraded** |
| absent | 0 | usable |
| absent | 1 | **metadata-degraded** |
| absent | ≥ 2 | corrupt |
| ahead of the last record, two or more behind, another hash, malformed, unknown field, unreadable | any | corrupt (never repaired) |

`Open` writes nothing for a degraded journal. `RepairHead` (also run by
`Append` before writing, and by the side-effect entry points) adopts the
record, under `j.mu`:

1. state check: refused or corrupt → their REFUSED error, nothing written;
   usable → nothing to do;
2. **validation**: the journal file's bytes must equal exactly the
   records `Open` validated, each re-encoded canonically (size and every
   byte); otherwise (extra bytes, a record appended by anyone else, a
   changed byte) the repair fails;
3. `fsync` of the journal file: the adopted record is durable before
   anything names it;
4. `head.json` written as in step 6, naming the last validated record
   (never a later one);
5. on success: usable. On any failure: the journal object is refused
   (`head.json repair failed: …`), REFUSED with stage `repair`; no record
   is written and no journal byte changes.

No record represents the repair; the record keeps its `seq`, `at`,
payload and bytes. Nothing reads quarantine files. **Idempotent:** a crash
at any point leaves `head.json` naming the previous record (steps 1–4
before the rename) or the last one (after it); the next `Open` repairs
again or finds it current; it never names a record beyond the validated
journal.

**Startup:** `Manager.Recover` adopts each degraded journal right after
`Open` and before every other recovery step (realization, no-op
completion, roots, `RECOVERY`). A failed adoption stops recovery (host
builds unavailable, fail closed) with the journal refused; a later
restart retries the same adoption.

**Original outcome vs adoption.** The caller of the original append
received INDETERMINATE and acted on it (no dependent effect; journal
refused in that process). A later `Open` proving the record valid and
durable adopts it as history for the new journal object; it does not
retroactively make the original append COMMITTED, and adoption never
implies that the record's effect happened: the existing per-record
recovery rules decide (a `GATE` → Path B, UNCERTAIN; an intent →
settled from the filesystem; …).

### Journal states and transitions (slice 4)

| From | Event | To |
|---|---|---|
| (Open) | `head.json` current, or none with no record | usable |
| (Open) | exactly one valid record beyond `head.json` (or none and one record) | metadata-degraded |
| (Open) | inconsistent `head.json` or invalid record followed by valid ones | corrupt |
| metadata-degraded | `RepairHead` (or the repair before an append) succeeds | usable |
| metadata-degraded | the repair fails | refused |
| usable | COMMITTED (head update, or its synchronous repair, succeeded) | usable |
| usable | NOT_COMMITTED | usable |
| usable | INDETERMINATE (write, fsync, or head update and its repair) or size drift | refused |
| refused | anything | refused (permanent for the object: never revived; a new `Open` starts from the files) |
| corrupt | anything | corrupt |

### Side effects and admission

- Every operation with an effect outside the journal checks
  `RepairHead()` first (it was `Writable()`): `hostroots` root
  operations (`register`, `Release` — including the pending-intent path —
  `CleanupTemporary`, `IntendBuildRoot`, `CompleteBuildRoot`,
  `RecoverRoot`, `Recover`), and `hostexec` preconditions, `Resolve` and
  realization recovery. No root effect rests on a record not yet adopted;
  a failed repair refuses the operation and the journal.
- **The `GATE` boundary:** after `GATE` is COMMITTED, `RepairHead()`
  (repair-or-abort); the client is released only if it returns `nil`
  (usable), else aborted (Nix not started). With synchronous repair a
  COMMITTED `GATE` is always usable, so this is defence in depth; the
  failing case is a `GATE` whose head update and repair fail:
  INDETERMINATE, the client aborted, the durable `GATE` settled by Path B
  after a restart (G3 case B: not a pass, D2).
- Admission: `BuildStatus.JournalDegraded`, reason
  `journal-metadata-degraded`, blocked, checked right after
  `journal-refused`. Not expected to be observed (recovery adopts before
  the Manager serves), but a degraded journal never admits. The API's
  `journal {state: "metadata-degraded"}` and the CLI's `Journal:` line
  say so; never in `record.json`.

### Append audit (slice 4)

The 51 production append sites are unchanged (`TestAppendSiteInventory`)
and their slice 3 handling stands: act only on COMMITTED, `%w`, no
compensating append after a refusal, no retry because metadata was stale
(a COMMITTED result now implies current metadata, and nothing retries an
append). What changed is what COMMITTED guarantees (`head.json` current)
and that a degraded journal can't be appended to or have side effects
taken on it before its repair. The six `RepairHead` sites are pinned by
the same test:

| Site | Gates | On error |
|---|---|---|
| `hostroots/roots.go` `writable` | every root operation's entry | returns `journal: %w`; no link, Nix call or record |
| `hostexec/executor.go` preconditions | realization | `preconditions: %w`, not a precondition (no `FAILED`) |
| `hostexec/executor.go` after `GATE` | the client's release | abort, `GATE committed, head.json not repaired (Nix not started): %w` |
| `hostexec/resolve.go` | `Resolve` | `resolve: %w`, nothing observed or written |
| `hostexec/recover.go` | realization recovery | `realization recovery: %w` |
| `buildctl/view.go` `Recover` | every startup recovery step of the build | recovery stops (`adopting the journal record beyond head.json: %w`) |

Per site group (record types as in slice 3):

| Group | COMMITTED | NOT_COMMITTED | INDETERMINATE / REFUSED (incl. repair failure) |
|---|---|---|---|
| `hostroots` intents (`ROOT_INTENT`, `ROOTS_RELEASE_INTENT`, `RECOVERY` recover-root) | the link effect follows | return; no effect | return; no effect; refused |
| `hostroots` results and observations (`ROOT_CREATED`, `ROOT_FAILED`, `ROOTS_RELEASED`, `TMP_CLEANUP`, `ROOT_*`, `STATE`, `TERMINAL`, `RECOVERY`) | continue | return; recovery settles | return; refused; restart settles |
| `hostexec` `GATE` | repair-or-abort, then release | abort, `fail()` → FAILED | abort; no `fail()` |
| `hostexec` after `GATE` (`GATE_RELEASED`, `CLIENT_EXIT`, `MONITOR`, `EVIDENCE`, `TERMINAL`, `STATE`, `PATH_B`, `RECOVERY`) | continue | kill/return; `GATE` in memory → no `fail()` | same; refused |
| `hostexec` resolve (`RESOLVE_*`, `RESOLUTION`) | release only after `RESOLUTION` | return | return; refused |
| `buildctl` (`ADMITTED`, `STATE`, `PLAN`, `DRYRUN`, `FINAL_CHECK`, `NOOP`, `TERMINAL`, `RECOVERY`, `ROOT_RECOVERY_REFUSED`) | continue | `fail()` where nothing was committed | no `fail()`, no release; admission blocked `journal-refused` |

### Concurrency and locking

No new lock. `Append`, `RepairHead`, `State`, `Writable` and the repair
inside `Append` run entirely under `j.mu` (the leaf per-journal mutex):
no caller observes a partially repaired state or appends during a
repair. `Open` runs only in `Manager.Recover` (and the probe tools), which
requires the held controller-wide owner lock (slice 1) and runs before
the journal object is shared; no lock is held across external operations
or approvals. A second object on the same files (what the owner lock
excludes) can't write behind the first: the size check and the repair's
byte validation refuse it (`TestCompetingObjectsRepair`).

### Fault injection (test-only)

New `SetAppendFaultForTest` stages (nil by default; panics outside a test
binary; no configuration, environment variable or flag reaches it):
`record-fsync`; `head-write`, `head-fsync`, `head-rename`, `head-dirsync`;
`repair-journal-fsync`, `repair-write`, `repair-fsync`, `repair-rename`,
`repair-dirsync`. `after-commit` keeps its slice 2/3 meaning, now
documented as "the head update and its synchronous repair both fail"
(neither attempted). New process-kill points (`faultinject` builds only):
`journal-head-before-rename:<T>`, `journal-head-after-rename:<T>`,
`journal-repair-after-fsync:<T>`, `journal-repair-before-rename:<T>`,
`journal-repair-after-rename:<T>`, `journal-repair-after-head:<T>`.

### Fault matrix

Unit (`buildjournal`, `hostexec`, `buildctl`, `hostroots`); "reopen" is a
fresh `Open` (a restart), then `RepairHead`; "second" a further `Open`.

| # | Boundary | Record | `head.json` after | Original outcome | Reopen | Repair | Second | Admission | Dependent effect |
|---|---|---|---|---|---|---|---|---|---|
| 1 | before write (`before-write`) | absent | old | NOT_COMMITTED | usable | — | usable | open | none (workflow FAILED where nothing committed) |
| 2 | during/after write (`/dev/full`: ENOSPC) | absent or partial | old | INDETERMINATE | torn tail quarantined (slice 5 leaves it) | — | — | blocked `journal-refused` until restart | none |
| 3 | record fsync (`record-fsync`) | complete in the file, durability unknown | old | INDETERMINATE, not `Durable` | degraded | adopted | usable | blocked until restart | none |
| 4 | after fsync, before head (`after-commit`; VM `journal-after-fsync`) | complete, durable | old | INDETERMINATE, `Durable` | degraded | adopted | usable | blocked until restart | none |
| 5 | head temp write (`head-write`) | complete | old | once: COMMITTED; always: INDETERMINATE `Durable` | usable / degraded | — / adopted | usable | open / blocked until restart | once: yes; always: none |
| 6 | head temp fsync (`head-fsync`) | complete | old | as 5 | as 5 | as 5 | usable | as 5 | as 5 |
| 7 | before rename (`head-rename`; VM `journal-head-before-rename`) | complete | old | as 5 | as 5 | as 5 | usable | as 5 | as 5 |
| 8 | after rename, before dir fsync (VM `journal-head-after-rename`) | complete | new | (process killed) | usable | — | usable | open after recovery | none |
| 9 | dir fsync (`head-dirsync`) | complete | new (entry durability unknown) | once: COMMITTED; always: INDETERMINATE `Durable` | usable | — | usable | as 5 | as 5 |
| 10 | after successful repair | complete | new | — | usable | done | usable | open | per record rules |
| 11 | during repair (`repair-*`; VM `journal-repair-before-rename`) | complete, unchanged | old (new for `repair-dirsync`) | REFUSED (`repair`), refused | degraded (usable) | adopted | usable | startup: recovery stops; live: blocked | none |
| 12 | after repair, before recovery continues (VM `journal-repair-after-head`; unit: a recovery append failing after adoption) | complete, unchanged | new | — | usable | none needed | usable | open after recovery | per record rules |

`GATE` (`hostexec`): rows 5–7 and 9 once → COMMITTED, released with
`head.json` naming `GATE`; always (and `after-commit`) → client aborted,
never released, `GATE` the last record, no compensating record, adopted
once at restart, Path B.

### Tests

`buildjournal` (`repair_test.go`): `TestCommitPointHeadStages` (4
stages × once/always, reopen and second reopen), `TestCommitPointBeforeAndAfterCommitFaults`,
`TestRecordFsyncFailure`, `TestRepairHeadAdoption` (head one behind, head
absent with one record; nothing written by `Open`; fsync before
`head.json`; record identity), `TestAppendRepairsFirst` (exact stage
order; each repair stage failing: REFUSED, nothing written),
`TestRepairHeadFailures` (5 stages; never beyond the journal; never
revived), `TestRepairValidatesBeforeNaming` (extra bytes, another
object's record, a changed byte), `TestOpenHeadClassification` (8
`head.json` cases; corrupt never repaired; torn tail then adoption),
`TestCompetingObjectsRepair`, `TestConcurrentAppendRepairState` (`-race`);
`TestAppendSiteInventory` extended to the `RepairHead` sites. `hostexec`
(`gate_repair_test.go`): `TestGateHeadFailureRepaired`,
`TestGateHeadFailureAborts` (5 persistent stage pairs and `after-commit`;
adoption and Path B after reopen), `TestRealizeDegradedJournal`.
`buildctl` (`adopt_test.go`): `TestRecoveryAdoptsIndeterminateRecord`
(`PLAN`, `DRYRUN`, `FINAL_CHECK`), `TestRecoveryAdoptionFails` (5 repair
stages), `TestRecoveryStopsAfterAdoption`. `hostroots`:
`TestDegradedJournalRootEffects`. `hostbuild`:
`TestAdmissionJournalDegraded`. `hostcli`: the degraded view text.
VM (`nixos-host-build`): R-S4 (a) process kill at
`journal-head-before-rename:DRYRUN` and `journal-head-after-rename:DRYRUN`,
R-S4 (b) kills inside startup adoption
(`journal-repair-before-rename:DRYRUN`) and after it
(`journal-repair-after-head:DRYRUN`), each followed by the full R1
settlement assertions and an idempotent second restart; R1b also covers
`journal-after-fsync:DRYRUN`. VM (`nixos-host-boot`): a hard VM stop
(QEMU killed) at `journal-head-before-rename:DRYRUN`, adoption at boot.
No existing assertion was weakened. Two accepted expectations changed
(stricter), both in `nixos-host-roots` at `journal-after-fsync:ROOTS_RELEASED`:
"N45 release: process kill at each boundary" and "N45 hard stops during
release" (a hard VM stop) asserted admission open as soon as
`ROOTS_RELEASED` was durable. The probe asks for admission
on a freshly opened journal without startup recovery, so the durable
record is not yet adopted: admission is now blocked
`journal-metadata-degraded` there, and open after recovery adopts it (the
case's following assertions, unchanged). The other kill and stop points
keep the original assertion. Found by the final-tree `nixos-host-roots`
runs (the second subtest was reached only once the first was corrected).

### Limitations

- **Adoption after an fsync error.** *[Narrowed by R-S slice 5a: in
  process, the record is now removed by the verified cleanup when it can
  be proven; this applies only when the cleanup is uncertain or the
  process dies before it completes.]* A record whose own fsync failed
  (row 3) is in the file as the kernel shows it; a later `Open` can't
  distinguish it from a record whose `head.json` update failed (row 4)
  and adopts it (the approved rule: a valid surviving record is adopted).
  After an fsync error in the same boot, the adoption's fsync can succeed
  without the data reaching the device (Linux reports a writeback error
  once). Such a record may still be lost by a later power loss; because
  `head.json` then names it, the next `Open` reports the journal
  **corrupt** (head ahead), fail-closed, never a silent gap. Not
  verified on hardware (FS3/FS5).
- Leftover `.head.json.tmp-*` files from a crash during a head update are
  ignored, not removed.
- A record beyond `head.json` is adopted only at a fresh `Open`; within a
  process a failed head update and repair refuse the object until a
  restart.
- The fsync effects themselves (journal, temporary file, directory) are
  not observable in unit or VM tests; their order is (fault stages).
  VM hard stops are not physical power loss.

### Mutations (one at a time, in an isolated copy of the tree; restored and hash-verified)

23 mutants; a compile failure, a panic, a failure without a test
assertion or a race-detector report alone is never counted as caught.
**17 caught by an assertion of the intended invariant:** validation
skipped before the repair; `head.json` repaired beyond the journal; a
sequence number reused after adoption; the adopted record written again;
extra bytes accepted by the repair's validation; a head two records
behind accepted; an append without repair first; root operations gated
by `Writable` instead of the repair; a record fsync error treated as
committed; a failed head update and repair returned as COMMITTED; a
refused object revived by a repair; owner locking bypassed in `Recover`;
a head with another hash treated as degraded (corruption as degradation);
admission ignoring a degraded journal; `JournalDegraded` never set; no
synchronous repair (a transient head failure INDETERMINATE); `Open`
never reporting degraded.

**Not counted (1):** `RepairHead` without the journal mutex: detected by
the race detector only (`TestConcurrentAppendRepairState` under `-race`),
no assertion.

**Survived (5), with reasons:** (1) the `GATE` repair-or-abort removed:
equivalent under synchronous repair (a COMMITTED `GATE` is always usable,
so the repair is a no-op; kept as defence in depth); (2) executor
preconditions back to `Writable`: equivalent (the first effect after
them, the build-root intent, repairs or is refused before any link or
Nix start); (3) the repair's journal fsync removed: an fsync's effect is
not observable in unit or VM tests (its order is, by the fault stages)
*[follow-up 1, below: re-run against a real-fsync failure test and now
caught; this original result is kept as recorded]*;
(4) startup adoption's failure ignored and (5) the adoption step removed:
the tests failed only on the error message's wording; with that clause
removed both survive, because recovery still stops at the next entry
check (`hostroots.Recover` repairs or refuses) with nothing written:
equivalent defence in depth, so not counted as caught. Repairing from a forensic copy: not applicable
(no code reads quarantine files; none exists for appends before slice 5).

### Validation

Commands (results in the slice 4 report, executed on the final tree):
`go clean -testcache && make fmt-check lint test test-race`; the package
test binaries as uid 0 (`unshare -r`); `nix flake check path:$PWD
--all-systems --no-build`; the non-VM checks built from `path:$PWD`; VM
suites one at a time from `path:$PWD`: `nixos-host-build`,
`nixos-host-build-prod`, `nixos-host-exec`, `nixos-host-boot`,
`nixos-host-roots`.

### Follow-up 1 (2026-12-17): the repair's journal fsync is proven

Scope: test only; no change to the policy, the 51 append sites, the six
`RepairHead` call sites or any VM source. Slice 4 mutant (3) above, the
repair's journal fsync removed, survived because the only observation
was the fault stage `repair-journal-fsync`, which is consulted *before*
`f.Sync()` and injects a synthetic error instead of calling it: removing
the real call left every test green.

**Invariant.** In `repairLocked` (used by `RepairHead` and by `Append`'s
synchronous repair and repair-before-append), under `j.mu`: the file's
bytes are validated (`verifyFile`), then the real `f.Sync()` of the
journal file runs, and only if it returns nil is `head.json` published
(`writeHead("repair", …)`: temporary file, fsync, rename, directory
fsync). A failed fsync returns before `writeHead`; the caller refuses the
object (`RepairHead`: OutcomeRefused, stage `repair`; `Append`'s
synchronous repair: INDETERMINATE, Durable, stage `head`).

**Seam.** `Journal.repairSyncHook func(*os.File)`, unexported, nil by
default, set only by `SetRepairSyncHookForTest(j, h)` (`testfault.go`),
which panics outside a test binary (`testing.Testing`); it is scoped to
one `Journal` object (no global), set under `j.mu`. It is called with the
journal file immediately before the real `f.Sync()`, which always runs
after it; it can't skip or replace the fsync and no production branch
disables it. No configuration, environment variable, flag or API reaches
it. `TestRepairSyncHookTestOnly` fails if any non-test file under
`internal/` or `cmd/` (other than the setter) assigns the hook or calls
the setter. To fail the fsync, a test re-points the journal descriptor at
a pipe (`dup3`): the kernel's `fsync(2)` of that descriptor then returns
`EINVAL`. The failure is therefore the real syscall's, not a synthetic
error; a repair that skipped or ignored the fsync would publish
`head.json`. The tests are Linux-only (`*_linux_test.go`).

**Tests** (`internal/buildjournal/repair_sync_linux_test.go`,
`internal/hostroots/adopt_sync_linux_test.go`):

- `TestRepairSyncOrdering` (head absent; head one behind): the hook is
  reached exactly once, on a descriptor that is the journal file
  (`os.SameFile`); at that moment `head.json` holds its old bytes and only
  `repair-journal-fsync` has been consulted; afterwards the whole head
  update ran in order, `head.json` names exactly the last validated
  record (seq and hash), the journal bytes are unchanged, and the state is
  usable (metadata-degraded before). *Validation gates the fsync:* with
  the file's bytes changed after `Open` (same size), the repair is
  refused, the fsync is never reached, `head.json` is unchanged.
- `TestRepairSyncFailure`, with the real fsync failing:
  - `RepairHead`: returns an error (OutcomeRefused, stage `repair`,
    `errors.Is(err, syscall.EINVAL)`); `head.json`'s bytes, the journal's
    bytes and the directory listing are exactly as before; the object is
    refused (every append type refused with nothing written,
    `wantRefusedForever`); a second `RepairHead` on the same object is
    refused (stage `refused`) without reaching the fsync and writes
    nothing; only a fresh `Open` (metadata-degraded) adopts the record.
  - an append to a degraded journal: refused (stage `repair`), its record
    not written, `head.json` unchanged.
  - `Append`'s synchronous repair (head write failed once): INDETERMINATE,
    Durable, never COMMITTED; `head.json` still names the previous record;
    refused; a fresh `Open` adopts it.
- `TestAdoptionJournalSyncFailure` (hostroots): a release intent beyond
  `head.json`, the adoption's fsync failing: `Release`, `CleanupTemporary`,
  `RegisterInput`, `RecoverRoot` and `Recover` are all refused; files,
  links and Nix calls are unchanged; `head.json` is unchanged; the fsync is
  reached once; `BuildStatus` reports `JournalRefused` and admission is
  blocked `journal-refused`; a new object adopts and completes the release
  with one intent.

**Mutations** (isolated copy, `journal.go` restored and its SHA-256
verified after each). The first attempt was a harness error: its anchor
wasn't unique, nothing was applied and the runs (green, unmodified code)
are not counted. Re-run with a unique anchor, every mutant applied and
built:

| Mutant | Caught by (explicit assertion) |
|---|---|
| MF1 repair's `f.Sync()` removed (slice 4 mutant 3) | "RepairHead succeeded although the journal's fsync failed"; "Append succeeded although the repair's journal fsync failed"; "Append reported COMMITTED although its head update and the repair's journal fsync failed"; hostroots "Release proceeded although the adoption's journal fsync failed" |
| MF2 `f.Sync()` moved after `head.json`'s publication | "head.json published after a failed journal fsync" (all three buildjournal cases, hostroots) |
| MF3 hook and `f.Sync()` both moved after publication | "head.json was published before the journal fsync" (ordering, both cases) and "head.json published after a failed journal fsync" |
| MF4 the fsync's error ignored (`_ = f.Sync()`) | as MF1 |

Slice 4's counts above remain as recorded (23 mutants: 17 caught, 1 not
counted, 5 survived). After follow-up 1, mutant (3) is caught; the other
four survivors are unchanged.

**Limitations.** The tests prove the fsync is issued on the journal
descriptor, before publication, and that its failure stops publication;
they don't prove that a successful fsync made data durable on a device.
Physical power-loss validation remains outstanding (FS3/FS5).

## R-S slice 5a: verified in-process cleanup of a failed append

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted. Scope: R-S slice 5a
only (owner decisions D1–D7 approved). Not implemented: slice 5b
(fault-injection kill points and VM crash tests for the cleanup stages),
recovery authority for forensic copies, R-M, any change to recovery-time
handling (`Open`'s torn-tail quarantine is unchanged). Slice 1–4
semantics are unchanged apart from the approved D2 and D4 expectation
changes below. G3 stays open (its criterion unchanged; slice 5a earns it
no credit); S8 stays 28/42; physical power-loss validation is pending.

### What changed

- **D2.** A record write or record fsync error is no longer always
  INDETERMINATE. `Append` runs a verified cleanup on the same descriptor;
  only if every step succeeds is the outcome NOT_COMMITTED with the
  journal usable (`AppendError.Cleanup` "verified", `Quarantine` the
  forensic copy). Anything else is INDETERMINATE and refuses the object
  (`Cleanup` "failed at <stage>"). Failures after the record's
  durability point (`head.json` update, synchronous repair) never enter
  the cleanup: slice 4 semantics unchanged.
- **D4.** Appends open the journal `O_RDWR|O_APPEND|O_NOFOLLOW` and
  `fstat` the descriptor. A symbolic link (ELOOP) is REFUSED at stage
  `open`; a failed `fstat` is REFUSED at stage `stat` (until 5a:
  NOT_COMMITTED); a non-regular file, or a file other than the one this
  object verified (device and inode recorded by `Create` and `Open`;
  `os.SameFile`), is REFUSED at stage `identity`. Each refuses the
  object; nothing is written. `Open` records no identity for a journal
  path that isn't a regular file, so that object's appends are refused.
  (`Create` also opens with `O_NOFOLLOW`.)

### The cleanup (Journal.cleanupLocked)

Held throughout: the controller's owner lock (slice 1), `j.mu`, and the
append's one read-write descriptor (never closed and reopened). `s0` is
`j.size`, checked against `fstat` before the write (size drift REFUSED,
unchanged). `n` is the byte count the write reported (`len(line)` after
an fsync error).

1. `fstat` the descriptor: a regular file, the verified journal file,
   and exactly `s0+n` bytes after a write error or `s0+len(line)` after
   an fsync error (`n` outside `[0, len(line)]` is uncertain).
2. Read back `[s0, s1)` with `pread` on the same descriptor (the append
   offset untouched); the read must be complete and the bytes exactly
   the attempted line's prefix of that length.
3. If any bytes: the forensic copy `journal.append-<seq>-<ns>.quarantine`
   in the build directory, created `O_CREAT|O_EXCL|O_NOFOLLOW` mode 0600
   (never over an existing file), written, fsynced, closed (its error
   checked), then the directory fsynced. No copy when no bytes were
   written (D3).
4. `ftruncate` to exactly `s0`, then `fsync` the journal (also when no
   bytes were written: the verification fsync, D3).
5. `fstat` again: the same regular file of exactly `s0` bytes; and the
   bytes `[0, s0)` read back equal the canonical encoding of the
   validated records.

**NOT_COMMITTED** only after 1–5 all succeed: the attempted bytes were
the attempt's own, a durable copy exists, the journal is exactly its
validated records again and that truncation's fsync succeeded. The
original write or fsync error stays the cause (`errors.Is`). `j.records`,
`j.size` and `head.json` are never changed; the journal stays usable and
the next append continues the hash chain.

**INDETERMINATE** (and the object refused) on any of: a failed or
inconsistent `fstat`; a non-regular or different file; a size other than
the one the attempt can have produced (larger or smaller); a read error
or short read; a content mismatch; the copy's create (including an
existing file), write, fsync, close or the directory fsync; the
truncation; the fsync after it; the final `fstat`, size or bytes below
`s0`. Nothing is truncated unless 1–3 succeeded; nothing below `s0` is
ever written. No compensating append follows (slice 3, unchanged).

**Forensic copies** are evidence only: no code reads them, recovery never
consults them, they establish nothing about the journal. They are kept
indefinitely (no retention in this slice; each costs at most one record's
bytes per failed append) and are not shown in status or admission.
Removing them is an operator task, outside this slice. They are distinct
from `Open`'s `journal.tail-<ns>.quarantine` (a torn tail at recovery,
unchanged).

**Assumptions (not proven by tests).** FS1: a truncation followed by a
successful fsync makes the new size durable. FS4: after an fsync error
the page cache may not match the device; that is why proof requires the
cleanup's own successful truncation and fsync, never a size or read-back
alone. FS3 and FS5 (device flush and ordering; unchanged bytes surviving
an interrupted write) are not verified. The read-back proves what the
kernel shows, not what the device holds. The threat model excludes a
writer outside the controller (the owner lock); a same-size change by
such a writer between the write and the read-back would be detected
only as far as the bytes differ from the attempt.

### Caller behaviour (D2 audit)

No production caller ignores an append error or distinguishes
NOT_COMMITTED from INDETERMINATE directly: the nine refusal-aware sites
(`buildctl` `Create`'s ADMITTED, `run`, `workflow`'s precondition path,
`protect`, `finalCheck`, `recoverRoot`'s `ROOT_RECOVERY_REFUSED`,
retention's last-succeeded count, `noop`'s output root; `hostexec`
`Realize`'s build-root intent) test `ErrJournalRefused` or `Writable()`.
A cleaned-up failure therefore follows the existing NOT_COMMITTED path
(slice 3, exercised until now by before-write faults): nothing written,
the journal usable, the caller's ordinary failure handling.

- **GATE:** the held client is aborted (Nix not started) and Realize
  returns "journaling GATE (Nix not started)"; with the journal usable,
  the workflow records the build FAILED live (STATE, TERMINAL), releases
  its roots and reopens admission, with no `GATE` in the journal. Until
  5a the same failure refused the journal and the restart settled it.
  If the compensating append is itself uncertain, the journal is refused:
  no TERMINAL, no release, not final, admission blocked journal-refused;
  a restart settles it (FAILED) without a `GATE`.
- **Roots:** a release intent NOT_COMMITTED removes no link and a later
  release completes; INDETERMINATE refuses every root operation before
  any effect and blocks admission.
- **ADMITTED:** as a before-write failure: `Create` fails, nothing is
  admitted, admission stays open.
- **NOOP (N-1):** an uncommitted `NOOP` keeps its failure behaviour; a
  committed one's completion appends NOT_COMMITTED stay deferred to
  recovery (unchanged).
- **Retention, CLI and API:** unchanged; a NOT_COMMITTED record is simply
  not in the journal.

No production caller changed.

### Tests

- `buildjournal` `TestFailedAppendCleanup` (`cleanup_linux_test.go`), 36
  cases, each asserting the outcome, the journal state, `head.json`
  unchanged, committed bytes unchanged, the exact journal bytes after an
  uncertain cleanup (the state when the cleanup began, or after the
  truncation for failures after it), no truncation before a durable copy,
  `wantRefusedForever` and a `RepairHead` that can't revive; for a
  proven cleanup: the exact stage order, the copy's bytes (complete at
  the truncation) and mode 0600, the lengths at the truncation and its
  fsync, the next append chaining on, and a new `Open` ignoring the copy
  (a hash-valid record) and leaving it unchanged.
  - Proven: an fsync error; write errors with 0 bytes, partial, all but
    one byte, the whole line with an error.
  - Uncertain: zero bytes with the verification fsync failing (real
    EINVAL, permanently and transiently); a real ENOSPC on a descriptor
    no longer the journal; sizes larger and smaller than reported and
    than the line; content mismatch; read-back failure (real EBADF,
    injected); short read; stat failure; identity changed; not a regular
    file; the copy's create, write, fsync, close and directory fsync
    (injected; write real EBADF and ENOSPC with a later successful
    fsync; fsync and directory fsync real EINVAL); truncation (injected,
    real EINVAL); the fsync after it (injected, real EINVAL permanently
    and transiently); the final stat; final size mismatch; bytes below
    `s0` changed.
- `TestQuarantineExclusive` (an existing file at the copy's name: not
  overwritten, nothing truncated, INDETERMINATE), `TestHeadFailureNoCleanup`
  (after-commit, head and repair failing, head failing once: no cleanup,
  the durable record kept), `TestAppendJournalFileIdentity` (regular;
  symlink to the journal itself; FIFO; replaced by an identical copy;
  `Open` through a symlink).
- Real-syscall failures re-point the operation's descriptor with `dup3`
  (a pipe, `/dev/null`, `/dev/full` or a differently opened descriptor of
  the same file); the `transient` cases restore it after the one failing
  operation, so a cleanup that ignored that error would end NOT_COMMITTED.
- Seams: `SetAppendHooksForTest(j, write, stage)` (instance-scoped,
  panics outside a test binary, nil in production; `write` replaces the
  record write so a test can write part of the line for real and return an
  error; `stage` is called before each cleanup step, which then always
  runs) and the `Fault*` cleanup stages of `SetAppendFaultForTest`
  (`testfault.go`). `TestRepairSyncHookTestOnly` now also fails if
  production code sets the append hooks.
- **Changed expectations (D2, D4; superseded, not deleted):**
  `TestRecordFsyncFailure` (slice 4: INDETERMINATE) now has a "cleanup
  verified" subtest (NOT_COMMITTED, usable) and keeps the slice 4
  expectation as "cleanup fails" (INDETERMINATE, refused, adopted at
  reopen); `TestAppendWriteErrorIndeterminate` (slice 3: a write through a
  symlink to `/dev/full`, INDETERMINATE) is now REFUSED at `open` with
  ELOOP.
- Callers: `hostexec` `TestGateFailedAppendCleanup` (verified: aborted,
  not released, no GATE, usable, a forensic copy; uncertain: aborted,
  refused, restart adopts the GATE, Path B); `buildctl`
  `TestGateCleanupWorkflow` (FAILED recorded live, roots released,
  admission open; the compensating STATE uncertain: refused, no TERMINAL,
  roots kept, not final, blocked journal-refused, restart settles FAILED
  with no GATE) and `TestAdmittedCleanupVerified`; `hostroots`
  `TestReleaseIntentFailedAppend`. Implementation evidence only: G3 stays
  open.

### Mutations (one at a time, isolated copy; `journal.go` restored and its SHA-256 verified after each)

20 mutants, all applied and built, none panicked. A first run left M05a
and M07 detected only through the cleanup-stage field (the permanent
`dup3` failure also failed the following step), so the transient real
failure cases were added and the whole campaign re-run; the results
below are the re-run.

| Mutant | Result (explicit assertion) |
|---|---|
| M01 no content comparison | caught: content mismatch NOT_COMMITTED, want INDETERMINATE |
| M02 a range larger than reported accepted | caught: NOT_COMMITTED, want INDETERMINATE |
| M03 truncate to `s0-1` | caught: a committed record's bytes changed |
| M04 truncate before the forensic copy | caught: copy absent at the truncation; journal truncated after a failed copy |
| M05a the copy's write error ignored | caught: NOT_COMMITTED, want INDETERMINATE (transient ENOSPC) |
| M05b the copy's fsync error ignored | caught: NOT_COMMITTED, want INDETERMINATE |
| M05c the directory fsync error ignored | caught: NOT_COMMITTED, want INDETERMINATE |
| M05d the copy's fault stages ignored | caught: NOT_COMMITTED, want INDETERMINATE (also hostroots) |
| M06 the truncation error ignored | **not counted (equivalent)**: the final size check makes it INDETERMINATE anyway; detected only by the cleanup-stage field |
| M07 the fsync after truncation ignored | caught: NOT_COMMITTED, want INDETERMINATE (transient EINVAL) |
| M08 final size mismatch accepted | caught: NOT_COMMITTED, want INDETERMINATE |
| M09 zero-byte shortcut (no truncate, fsync, verify) | caught: cleanup order; NOT_COMMITTED, want INDETERMINATE |
| M10 usable after an uncertain cleanup | caught: the journal is usable after an uncertain cleanup |
| M11 refused after a proven cleanup | caught: not restored to the committed records: refused |
| M12 cleanup on a head-stage failure | caught: cleanup after the durability point (and slice 4 tests) |
| M13 `O_NOFOLLOW` removed | caught: the append through the symlink not refused |
| M14 regular-file check removed | **not counted (equivalent)**: the identity check refuses every non-regular file (the verified identity is a regular file); detected only by the error text |
| M15 identity check removed | caught: NOT_COMMITTED, want INDETERMINATE; a replaced journal appended to |
| M16 bytes below `s0` not verified | caught: NOT_COMMITTED, want INDETERMINATE |
| M17 no cleanup (slice 4 behaviour) | caught: no cleanup ran |

**18 caught, 2 not counted (equivalent, defence in depth).**

### Limitations

- Crashes during the cleanup (process kill, VM hard stop) are slice 5b;
  not tested here. *[Tested by R-S slice 5b, below.]* At restart a complete surviving line is adopted
  (slice 4) and a partial one quarantined by `Open`.
- Forensic copies accumulate (no retention).
- The cleanup's proof is the kernel's view plus a successful fsync; the
  FS1/FS4 assumptions above. Physical power-loss validation is pending.
- The real-failure tests need Linux (`dup3`, `mkfifo`, `/dev/full`).

### Validation

Commands (results in the slice 5a report, executed on the final tree):
`go clean -testcache`, then `make fmt-check lint test test-race`; the
package test binaries as uid 0 (`unshare -r`; the known
`TestTargetStateFailsClosed` chmod limitation); `nix flake check
path:$PWD --all-systems --no-build`; the non-VM checks built from
`path:$PWD`; the VM suites one at a time from `path:$PWD`:
`nixos-host-roots`, `nixos-host-build`, `nixos-host-build-prod`,
`nixos-host-exec`, `nixos-host-boot` (`journal.go` changed; no VM test
source changed).

## R-S slice 5b: crash consistency of the failed-append cleanup

Branch `m3/host-build`, HEAD `3dd0279`, uncommitted. Scope: R-S slice 5b
only: crash evidence for the accepted slice 5a cleanup. No change to the
journal format, the append sites, root ownership, admission, the
executor, `Open`'s torn-tail handling or slice 4 adoption; no new
markers, recovery authority or retention. G3 stays open (its criterion
unchanged; slice 5b earns it no credit); S8 stays 28/42; R-M stays
deferred; physical power-loss validation is pending. VM process kills and
hard VM stops are not physical power loss.

### What changed

- **Crash points (fault-injection builds only).** `cleanupLocked` and
  `quarantineAppend` (`internal/buildjournal/journal.go`) call
  `faultpoint.Hit` immediately after each cleanup operation, named
  `journal-cleanup-<point>:<type>` (cleanup after a record fsync error) or
  `journal-wcleanup-<point>:<type>` (after a record write error), points
  `begin` (cleanup entered, before the post-failure fstat), `after-stat`,
  `after-read` (before the forensic copy is created),
  `after-quarantine-create`, `quarantine-partial` (the `journal-torn`
  precedent: half the copy written and fsynced, then the kill),
  `after-quarantine-write`, `after-quarantine-fsync`,
  `after-quarantine-close` (before the directory fsync),
  `after-quarantine-dirsync` (before the truncation), `after-truncate`
  (before the journal fsync), `after-truncate-fsync` (before the final
  fstat and read-back), `after-verify` (the cleanup proven, before
  `Append` returns). In production builds `faultpoint.Hit` and
  `faultpoint.Is` are no-ops and `faultpoint.Enabled` is a constant
  false; no configuration, CLI option, environment variable or API
  enables them (`TestCleanupCrashPointsInertInProduction`).
- **Triggers (fault-injection builds only).** A cleanup crash point
  configured for a record type makes that record's append fail first:
  `journal-cleanup-*` skips the record's fsync and returns an error (the
  complete line written, not fsynced: the existing `FaultRecordFsync`
  shape); `journal-wcleanup-*` writes half the line for real and returns
  a write error. Selected in `Append` only when `faultpoint.Enabled`
  (dead code otherwise). The crash itself is a real `SIGKILL` (or the
  `pause` action, then a `SIGKILL` of the unit, or a hard VM stop): no
  error return and no graceful cancellation simulates it.
- **F (after the cleanup, before the caller settles).** No separate
  point was added: no additional durable transition was identified
  between the cleanup's return and `Append`'s return, or between that
  and the caller's next journal action (by source inspection of `Append`
  and of the callers in the slice 5a D2 audit). The next durable action
  is the caller's next append (its existing
  `journal-before-write:<type>` point) or its abort, so a kill there
  leaves the state of `after-verify`. No production stage was invented.
  This is an inspection result, not a proof covering every possible
  caller-side transition.
- `Makefile`: `test` and `test-race` also run `internal/buildjournal`
  with `-tags faultinject`.

### Crash-state matrix (same boot: process kill; page cache kept)

`s0`: the journal's size before the attempt (the records `head.json`
names). "Attempt" is the failed record's bytes: the complete line
(fsync error) or half of it (write error). Recovery is the next
process's `Open` and startup recovery. In every row: the bytes before
`s0` are unchanged; the forensic copy is never read, counted, changed or
removed; head.json is unchanged at the kill; admission is not open
before the recovery has completed (the controller serves its API only
after startup recovery; a journal not yet adopted blocks admission as
`journal-metadata-degraded`); no executor action runs on an unrecovered journal; a further
restart writes nothing; the next append continues the hash chain. These
statements hold for the tested states (all 24 unit cases; the VM rows
listed under Tests); they are not a claim about every possible
interleaving or device behaviour.

| # | Kill point | Journal after `s0` at the kill | Forensic copy at the kill | `Open` / recovery | Root protection |
|---|---|---|---|---|---|
| 1 | write begins (`journal-before-write`, existing) | nothing | none | clean; the record absent | committed roots kept (existing tests) |
| 2 | the write returned an error (`begin`) | the attempt | none | fsync error: complete valid line, one beyond `head.json` → metadata-degraded, adopted once (slice 4); write error: partial line → torn tail, quarantined by `Open` (`journal.tail-*`), truncated | committed roots kept; the failed record's own root intent settled by the existing rules |
| 3 | post-failure fstat (`after-stat`) | the attempt | none | as 2 | as 2 |
| 4 | read-back (`after-read`) | the attempt | none | as 2 | as 2 |
| 5 | copy created (`after-quarantine-create`) | the attempt | empty | as 2; the empty copy inert | as 2 |
| 6 | copy bytes written (`quarantine-partial`; `after-quarantine-write`) | the attempt | partial; complete | as 2; the copy inert | as 2 |
| 7 | copy fsynced (`after-quarantine-fsync`) | the attempt | complete | as 2 | as 2 |
| 8 | copy closed (`after-quarantine-close`) | the attempt | complete | as 2 | as 2 |
| 9 | directory fsynced (`after-quarantine-dirsync`) | the attempt | complete | as 2 | as 2 |
| 10 | truncated (`after-truncate`) | nothing | complete | clean: exactly the records before `s0`; the attempt absent | as 2 |
| 11 | fsync after truncation (`after-truncate-fsync`) | nothing | complete | as 10 | as 2 |
| 12 | final fstat and read-back (`after-verify`) | nothing | complete | as 10 | as 2 |
| 13 | cleanup returned NOT_COMMITTED (F) | nothing | complete | as 10 (no durable step after 12) | as 2 |

After a hard VM stop (reboot), the attempt (never fsynced), the
truncation (rows 10–11) and the copy's directory entry (rows 5–8) may or
may not have reached the disk. The safety envelope is asserted, not one
outcome: the records before `s0` intact; the attempt adopted once (it
survived complete), quarantined as a torn tail (partial), or absent;
never twice, never `journal-corrupt`; at most the one copy, inert.

The build-level outcome for the controller's `DRYRUN` (VM): whether or
not the attempted `DRYRUN` survives, startup recovery settles FAILED
`interrupted-before-build` (realization not started, no `GATE`, input
roots released after `TERMINAL`), admission open afterwards.

### Evidence types

| Evidence | What it demonstrates | What it does not demonstrate |
|---|---|---|
| Same-boot process kill (`SIGKILL`; unit child processes, the VM controller unit, `rootprobe`) | recovery from process termination at each tested cleanup state, with the files inspected independently and the next step shown not to have run | persistence across loss of the kernel page cache (it is kept) |
| Hard VM stop and reboot (`nixos-host-boot`, two points) | recovery after a reboot, including the observed outcome (both runs: a partial attempted line survived and was quarantined as a torn tail; the forensic copy survived) | a deterministic persistence outcome for unsynced writes; which outcome occurs is not controlled |
| Physical power loss | not tested | no durability guarantee may be claimed from slice 5b |

Filesystem and device assumptions keep their recorded status: FS1 and FS4
are assumptions (slice 5a, "The cleanup"); FS3 and FS5 are not verified
(slice 4 follow-up 1, slice 5a). FS2 (a rename or unlink is durable only
after its directory is fsynced; the slice 5a forensic copy relies on it
through its directory fsync) was stated in the slice 5 scope review but
had no recorded status in these notes; slice 5b doesn't verify it.
Slice 5b is not evidence that the storage device honours flushes, and
claims no universal crash consistency or physical durability.

### Tests

Unit (`internal/buildjournal`, build tag `faultinject`, Linux):

- `TestCleanupCrashPoints`: 24 cases (12 points × fsync and write
  errors). A child process (the test binary) opens a journal with two
  records, installs the slice 5a stage hook to log each cleanup step it
  consults, and appends with `STRATA_FAULTPOINT` set; it must die of
  `SIGKILL` (the parent checks the wait status) without returning. The
  parent then inspects the files independently: the last cleanup step
  logged is the point's own (the next step did not run); the bytes after
  `s0` (complete line, partial line, or none past the truncation); the
  forensic copy (none before creation, empty, partial, or exactly the
  attempted bytes; after the truncation, the complete self-consistent
  record or a partial line); `head.json` unchanged. Then recovery as a new
  process: `Open` (adopt, torn tail, or clean per the matrix), `RepairHead`,
  every earlier record's hash unchanged, the adopted record continuing the
  chain, `head.json` current, the copy unchanged; a second `Open` and
  repair change no file; the next append continues the chain.
- `TestCleanupCrashTrigger`: each name selects its trigger only for its
  record type; other names none.
- `TestCleanupCrashPointsInertInProduction` (without the tag): every name
  set in `STRATA_FAULTPOINT`, appends succeed, no copy, no cleanup.

Unit (`internal/hostroots`): `TestForensicCopiesInert`: the same build
states (PLANNING with a committed root; UNCERTAIN with a root; resolved,
roots to release) in two identical environments, one with forensic copies
in the build directory (empty, partial, a complete `ROOTS_RELEASED`-like
line, a complete copy of the journal): status, admission before and after
recovery, the records recovery writes, the root's state and its link are
identical; a second recovery writes nothing; the copies are unchanged.

VM, same boot (`nixos-host-build`, the full controller, `pause` at the
point then `systemctl kill --signal=KILL` of the unit; the unit log shows
`status=9/KILL`; the boot ID unchanged), on `DRYRUN`:

| Subtest | Points |
|---|---|
| R-S5b (A) before the copy's creation | `journal-wcleanup-after-read`, `journal-cleanup-after-read` |
| R-S5b (B) during the copy | `after-quarantine-create`, `quarantine-partial`, `after-quarantine-write` |
| R-S5b (C) the copy's fsync, close, directory fsync | `after-quarantine-fsync`, `after-quarantine-close`, `after-quarantine-dirsync` |
| R-S5b (D) the truncation | `after-truncate`, `after-truncate-fsync` (fsync error); `after-truncate` (write error) |
| R-S5b (E) after the final verification | `after-verify` (fsync and write errors) |

Each: the state at the stop read from the files (the controller stopped);
`head.json` naming the last record before `DRYRUN`; the attempt (complete,
partial, or none after the truncation); the copy (none, empty, partial,
exactly the attempt, or after the truncation the attempted record); then
`pregate_recovered` (FAILED `interrupted-before-build`, realization not
started, no `GATE`/`GATE_RELEASED`/`CLIENT_EXIT`/`MONITOR`/`EVIDENCE`/
`PATH_B`/`NOOP`, one `TERMINAL`, roots released after it, no realise
client and no daemon realise contact, B unbuilt, admission open, a second
restart leaving the journal unchanged); then: the records before `s0`
unchanged, `DRYRUN` adopted once (fsync error before the truncation, the
journal starting with the attempt's exact bytes) or absent, a torn-tail
quarantine exactly when a partial attempt was left, the first record
after `s0` (and the adopted one) written by the recovery, the copy
unchanged, `head.json` current, and one more restart changing no file of
the build directory.

VM, same boot (`nixos-host-roots`, `rootprobe` killed by `SIGKILL`;
`ExecMainStatus` 9): "R-S5b roots", on `ROOT_CREATED` of a second input
root (the build has one committed root; a foreign build's root exists):
`journal-cleanup-after-read`, `journal-cleanup-after-quarantine-dirsync`,
`journal-wcleanup-quarantine-partial`, `journal-wcleanup-after-truncate`.
At the kill: the committed `ROOT_CREATED` only for the first root, the
second's `ROOT_INTENT` last before `s0`, the attempt as in the matrix,
both links registered, the first path not collectable (real GC), admission
not open. After recovery: the records before `s0` unchanged; the first root
created (not recovered), its link and automatic entry unchanged; the
second root settled by the existing intent rule (its `ROOT_CREATED`
adopted, `recovered: false`; or recreated, `recovered: true`), exactly
once; no `ROOT_FAILED`, `ROOTS_RELEASE_INTENT` or `ROOTS_RELEASED`; both
paths and the foreign root's path not collectable, the foreign link and
entry unchanged; the copy unchanged; admission `busy` (the build is
unsettled PLANNING with a `GATE`, as N45); a second recovery changes no
file.

VM, reboot (`nixos-host-boot`): "R-S5b boot (a)" (`after-quarantine-close`:
the copy fsynced, its directory entry not) and "(b)" (`after-truncate`: the
truncation not fsynced), `DRYRUN`'s fsync error, the controller stopped at
the point, then a hard stop (QEMU killed, a new boot ID asserted). After
boot: the safety envelope above, FAILED `interrupted-before-build`, roots
released, no `GATE` and similar records, one `TERMINAL`, `head.json`
current, admission open, at most the original copy, and a further restart
changing no file.

### Mutations (one at a time, isolated copy; the file restored and its SHA-256 verified after each)

Harness `/tmp/rs5b/mutants.py`, copy `/tmp/rs5b/mut/src`. Each mutant was
applied by exact unique-anchor replacement, the named test run with `-v`,
and the file restored and its SHA-256 verified. It is counted as caught
only when that test failed on the named explicit assertion, with no
build failure or panic. The first campaign run is **not counted**: its
classifier matched the subtest name without its parent, so every result
read "failed for another reason". The second run counted. Its M11 was a
cruder variant, which the size-drift refusal caught; M11 was then
tightened (the duplicate accounted in `j.size`) and re-run alone.

| Mutant | Target test | Result (explicit assertion) |
|---|---|---|
| M01 `after-quarantine-write` moved before the copy's write | `journal-cleanup-after-quarantine-write` | caught: copy "" ≠ attempted bytes |
| M02 `after-truncate` moved before the truncation | `journal-cleanup-after-truncate` | caught: bytes after `s0` past the truncation |
| M03 `after-stat` moved before the fstat step | `journal-wcleanup-after-stat` | caught: last cleanup step "" ≠ `cleanup-stat` |
| M04 `after-quarantine-dirsync` omitted | `journal-cleanup-after-quarantine-dirsync` | caught: the child was not killed |
| M05 `Open` refuses when a forensic copy exists (recovery inspects copies) | `journal-cleanup-after-quarantine-dirsync` | caught: `open:` Corrupt |
| M06 a copy's complete lines parsed as records | `journal-cleanup-after-truncate` | caught: `clean:` 3 records, metadata-degraded |
| M07 recovery releases input roots when a copy exists | `TestForensicCopiesInert/planning_with_a_committed_root` | caught: a second recovery wrote (release on copy evidence) |
| M08 admission open when a copy exists | `TestForensicCopiesInert/uncertain_with_a_root` | caught: forensic copies changed a decision |
| M08b an unadopted record beyond `head.json` not reported degraded (admission early) | `TestDegradedJournalRootEffects` (slice 4) | caught: status `JournalDegraded:false` |
| M09 cleanup re-run at `Open`: an adopted record matching its copy truncated | `journal-cleanup-after-quarantine-dirsync` | caught: `not adoptable` (2 records) |
| M10 a committed record lost with the torn tail | `journal-wcleanup-after-read` | caught: `open:` lost records |
| M11 a committed record duplicated at `Open` | `journal-cleanup-after-read` | caught: `repair:` refused (validated records ≠ file) |
| M12 an empty copy removed at `Open` | `journal-cleanup-after-quarantine-create` | caught: recovery changed the forensic copies |
| M12b a partial copy removed at `Open` | `journal-cleanup-quarantine-partial` | caught: recovery changed the forensic copies |
| E01 `after-quarantine-fsync` moved before the copy's fsync | `journal-cleanup-after-quarantine-fsync` | **survived: equivalent** (after a same-boot kill the page cache is identical whether or not the fsync ran; not counted) |

**14 caught; 1 documented equivalent (not counted); 0 unexplained
survivors.** No VM-level mutant was run: the VM scenarios assert the
same invariants against the real controller and rootprobe.

### Limitations

- Same-boot kills keep the page cache: they prove the recovery rules for
  every state the cleanup can leave, not what a disk keeps. The two hard
  VM stops assert the envelope for the outcomes that occurred; the
  outcome on a given run is not controlled. Not physical power loss.
- Moving a crash point across an fsync (or a close) is not observable
  after a same-boot kill (E01, equivalent); the step-log check pins each
  point between two cleanup steps.
- Recovery of a cleanup crash uses the existing rules only (slice 4
  adoption, `Open`'s torn tail); forensic copies accumulate (no
  retention) and have no authority.
- `golangci-lint` is run without the `faultinject` tag by `make lint`;
  run with it, it reports two findings outside slice 5b's changes: a
  `gosec` G703 taint finding at `Open`'s `os.Lstat` (slice 5a) and the
  package comment of `faultpoint_inject.go`; the slice 5b test files are
  clean with the tag.

### Validation

Commands (results in the slice 5b report, executed on the final tree):
`go clean -testcache`, then `make fmt-check lint test test-race` (`test`
and `test-race` now include `internal/buildjournal` with `-tags
faultinject`); the package test binaries as uid 0 (`unshare -r`; the
known `TestTargetStateFailsClosed` chmod limitation); `nix flake check
path:$PWD --all-systems --no-build`; the non-VM checks built from
`path:$PWD`; the VM suites one at a time from `path:$PWD`:
`nixos-host-roots`, `nixos-host-build`, `nixos-host-build-prod`,
`nixos-host-exec`, `nixos-host-boot`.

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
| S5 (matrix) | **Q3 decided 2026-12-23** (28-row matrix, 26 mandatory, 2 supporting; S8/C criteria §4). R1 current-tree `nixos-nix-attest` **done 2026-12-23: PASS** (12/12; "R1 result (2026-12-23)"). R2 V12 denials (`set-environment`, `set-property`, `nix.conf`) **done 2026-12-23: PASS** ("R2 result (2026-12-23)"; *updated 2026-12-23:* provisional, Varlink negative control unresolved, "R2 follow-up (2026-12-23)"). Outstanding: R3 V08 byte-identity; R4 A03 precedence cases (a present user file overriding `nix.conf`, `extra-` appending); R5 four negative controls ("S8 Q3 decision: S5 matrix"). *Updated 2026-12-23:* R3, R4 and R5 done: PASS ("R3, R4 and R5 results (2026-12-23)"); open: R2's Varlink negative control and the owner's review. *Disposition 2026-12-23:* R2 provisional, owner decision required; S5 index 25/26 mandatory PASS, V12 OPEN ("R2 disposition and S5 acceptance review (2026-12-23)"). ***S5 ACCEPTED 2026-12-23*** (owner decision on R2 criterion 6; R2 passed; 26/26 mandatory rows; "Owner decision on R2 criterion 6, and S5 acceptance (2026-12-23)"). Counted in the S8 inventory: **40 of 42** ("S8 accounting decision (2026-12-23)"). *Previously:* implementation-level coverage: a daemon restart during a controller read; a daemon restart mid-build (5b-6/5b-7); precedence cases (a user file overriding `nix.conf`, `extra-` appending) | merge |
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
| 5b-8b | **In progress (part 1):** S1, T-FOD-present, B5, J, S6, K5 PASS; S7 VM recorded; S2/K6 concurrent-GC gap; S3 L5 VM gap; S5 PASS withheld (matrix ambiguous; *Q3 decided 2026-12-23, evidence outstanding: "S8 Q3 decision: S5 matrix"*; ***accepted 2026-12-23:*** "Owner decision on R2 criterion 6, and S5 acceptance (2026-12-23)"); S8-R/S8-G/S8-BOOT/S8-MON and C-E1–C-E6, C-E8 approved (S8-R1, S8-R3, S8-R4, S8-R5, S8-R6, S8-R7, S8-R8, S8-R9, S8-R10-a, S8-R10-b, S8-BOOT1–BOOT4, S8-MON3, S8-MON4, S8-MON6, S8-MON9, S8-MON12 passed; the rest not passed: S8/C criteria §6), S5 withheld; one recovery defect fixed | merge |
| 5b-8c | not started: P1, P5 on hv-02 | merge |
