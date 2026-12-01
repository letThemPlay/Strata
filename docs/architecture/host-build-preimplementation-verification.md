# PR 5b: pre-implementation hard-gate verification

**Status:** spike results, 2026-11-26 (sections 1–14) and 2026-11-27
(K1–K4, section 15; verification status by category, section 16). Nothing
here is an implementation of PR 5b; no Strata code, module or test was
changed. Sections 1–14 verified the PR 5b design addendum revision 9;
section 15 verifies points raised in the revision 11 review. The current
design is [host-build-design-addendum.md](host-build-design-addendum.md)
(revision 12); where section 13 below differs from it (the T4 device rule),
revision 12 and section 15 supersede it.

Evidence labels: **[C]** pinned source, file:line · **[D]** demonstrated by a
command or test run for this report, with its output · **[S]** not yet
demonstrated. Verdicts: **PASS** (required behaviour demonstrated), **FAIL**
(contradicts the design), **INCONCLUSIVE** (not completed or insufficient).

## 1. Executive summary

| Gate | Verdict | Notes |
|---|---|---|
| S2 GC roots and GC races | **PASS** | All cases in a VM with the pinned daemon, including both GC synchronisation points |
| S3 output-lock evidence | **PASS with a design correction**; hv-02 confirmation pending | `/proc/locks` is readable in the controller's sandbox and shows the held output lock. The device number must come from the store's mount (`mountinfo`), not from `stat`: on the VM's overlay store they differ |
| S4 cancellation and termination | **PASS** (for `use-cgroups = false`) | Idle rule, self-exit rule, builder cleanup, controller stop/kill, daemon restart, gate exec identity, `/proc` visibility all demonstrated; `use-cgroups = true` not tested |
| S5 daemon attestation | **PASS (feasibility)** | Prototype producer; systemd behaviour, secret exclusion, invalidation, instance binding, publication atomicity, controller restrictions demonstrated. Four matrix cases are implementation tests of the real producer and parser |
| S6 derivation JSON and multi-output | **PASS** | Pinned client fixtures for every output kind; real 3,503-derivation NixOS closure; `!out` selection with the pinned daemon; monitor stream format |
| T-FOD-present | **PASS** | Present fixed-output output not executed, no canary request, no log; missing one is visible before building; substitution and network canaries silent |
| S1 genuine offline build | **PASS for the pre-implementation part** (Case A capability, VM); merge gate open | Four genuinely new derivations of a changed NixOS configuration built offline by the exact command in the controller's sandbox. Strata's implementation doesn't exist yet, so the S1 merge gate remains open |

No gate failed. Design corrections (section 13): T4 lock association by
mount device; require `use-cgroups = false` in the attestation; accept an
empty dry-run; three test-harness facts for the S1 merge test.

## 2. Environment and pinned versions

Inspected read-only before any test:

- Repository: branch `main`, commit `ec914c4` (merge of PR #26, M3 slice 5a),
  working tree clean, in sync with `origin/main`. PR 5a is merged.
- nixpkgs: rev `2786a2a72088ecf32aea5b3ec52099e6a7cff78f`
  (`sha256-f/VVvxf5RsQgWVhUtefoca5ktVg0DA2bnkMOcmSnozo=`), source
  `/nix/store/qbr8hmkwvspln5nbs1qch660cfba6a1z-source`.
- Nix: `pkgs.nix.version` of that nixpkgs = **2.35.6**; `nix.src` =
  `/nix/store/zqzyaq01d4paz8gp3xnlzldwmagc33qq-source`; binary
  `/nix/store/1p2387dqm0plf5ijzi79rzzqc7sk31gn-nix-2.35.6`.
- The developer machine's own Nix is 2.35.2 (untrusted client); it was used
  only to build the test VM and to store `.drv` text, never as evidence of
  daemon behaviour.
- Test VM (`pkgs.testers.runNixOSTest` of the pinned nixpkgs): `nix (Nix)
  2.35.6`, kernel 6.18.64, systemd 262, `/nix/store` on overlayfs (host store
  lower, disk upper). The VM has a QEMU user-mode default route
  (`default via 10.0.2.2`); see S1.
- Existing infrastructure: `nix/tests/nixos/*.nix`, `make vm-test` (KVM).

**Controller context.** The spikes ran every "as the controller" command in a
transient unit with the properties of `systemd.services.strata-controller`
(`nix/modules/gitops/default.nix:250-317`): `User=strata-controller`,
`ProtectProc=invisible`, `ProtectControlGroups=yes`, `ProtectSystem=strict`,
`PrivateTmp`, `PrivateDevices`, `NoNewPrivileges`, empty capability sets,
`RestrictNamespaces`, the same `SystemCallFilter` lines, `MemoryMax=1G`,
`TasksMax=64`, `StateDirectory=strata-controller`, `NIX_REMOTE=daemon`. The
controller is not a trusted Nix user (`trusted-users = root`).

**Harness.** Disposable files under `/tmp/strata-spikes` (not committed):
`spike-vm.nix` (VM), `spike.py` (test script), `drvs.nix` (test derivations,
busybox builders), `s1-config.nix` (S1 configurations), `spike-race-vm.nix`
(publication race rerun), `fixtures/f.nix`. Full logs: `spike.log`,
`race.log`. Every claim below quotes them.

## 3. S2: GC roots and garbage collection

**Question.** Can Strata keep required outputs alive with links in
`/var/lib/strata-controller/gcroots/`, re-establish them, survive GC races,
and tell valid, stale and missing roots apart?

**Source [C].** `indirect-root-store.cc:7-44` (atomic link, temporary root
first), `gc.cc:47-52` (automatic entry = nix32(sha1(link path))),
`gc.cc:93-158` (`addTempRoot` via the GC socket), `gc.cc:250-254` (stale
automatic entries removed), `gc.cc:392-400,537` (GC lock, sync points),
`substitution-goal.cc:33`, `daemon.cc:686-711` (`AddPermRoot` trusted only;
`AddIndirectRoot` allowed).

**Results [D]** (controller context unless stated; GC as root):

| Case | Observed |
|---|---|
| `nix-store --realise <drv>!out --add-root …/gcroots/builds/a` | link owned by `strata-controller`; automatic entry `m4xnfswsrijy19h03787rfppkffb0wwg -> /var/lib/strata-controller/gcroots/builds/a`; `--query --roots` lists it (root and controller) |
| `nix-store --gc` (181 paths, 1009.7 MiB freed) | rooted output valid |
| `nix-collect-garbage -d` | rooted output valid |
| Link removed, root re-added for the still-valid output | exit 0; **same** automatic entry name |
| Link removed, then GC | `removing stale link from "/nix/var/nix/gcroots/auto/m4xnfsw…" to "…/builds/a"`, output deleted |
| Re-root a collected output | `error: path '…-spike-quick-s2-a' is required, but there is no substituter that can build it`; exit 1; **no link created** |
| GC paused at `_NIX_TEST_GC_SYNC_2` (after root discovery), client adds root | client completed while GC paused (temporary root via the GC socket); after release: rooted output **valid**, unrooted control **deleted** |
| GC paused at `_NIX_TEST_GC_SYNC_1` (lock held, socket not started), client adds root | client **blocked** while GC paused, completed after release; rooted output **valid**, control **deleted** |
| Build with `--add-root` killed mid-build | no link; temporary-roots file of the worker present during, gone after |
| Root deletes a rooted path (`--delete --ignore-liveness`) | link remains, target invalid and absent: detectable as **stale** |

**Limitations.** One run per race interleaving; overlay store; GC concurrent
with a *building* (not only rooting) client not separately tested (Nix adds
temporary roots for inputs during builds, `derivation-goal.cc:66-67` [C]).

**Verdict: PASS.** Consequences: none; the revision 9 root model holds.
Recovery classification: link present + target valid + listed in
`--query --roots` = valid; link present + target invalid = stale; no link =
missing.

## 4. S3: output-lock evidence

**Question.** Can the controller see whether a planned output lock is held,
associate it with the planned output, and what does absence prove?

**Source [C].** `pathlocks.cc:19,30-44,111-119` (`<out>.lock`, 0600 root,
`flock(LOCK_EX)`, unlink on release); `derivation-building-goal.cc` (locks
per derivation, held until registration).

**Results [D].**

- `/proc/locks` is readable in the controller sandbox (`ProtectProc=invisible`
  hides other users' `/proc/<pid>`: the controller sees 3 PIDs, root 134,
  `/proc/1` absent; `/proc/locks` still lists everyone's locks with PIDs).
- During a build, the per-connection daemon process holds
  `FLOCK ADVISORY WRITE 2408 00:21:397332` (plus Nix database and GC locks).
- **Association:** `stat <out>.lock` in the controller sandbox gives
  `st_dev` 34 (0x22), inode 397332; `/proc/locks` gives device `00:21` (33),
  inode 397332; `findmnt /nix/store` gives `MAJ:MIN 0:33`. The inode matches;
  the device matches the **mount's** `maj:min`, not `stat`'s `st_dev`
  (overlayfs reports its own device to `stat`).
- Normal completion: lock released and the lock file deleted.
- Client SIGKILL, SIGTERM, SIGINT: lock released; the **lock file remains**
  (`-rw------- 1 root root 0 … spike-sleep-s3-SIGKILL.lock`).
- nix-daemon restarted during a build (client alive): the old per-connection
  process (PID 3117) **kept** the lock and finished the build.

**What absence proves.** Only that no process holds an `flock` on that inode
at that moment. It doesn't prove the operation ended: the lock is per
derivation and taken only when that derivation starts building
(`derivation-building-goal.cc` [C]), so a worker between derivations holds no
planned lock. A lock file's existence proves nothing (demonstrated: it
survives interruption). This matches revision 9 (T4 never alone).

**Verdict: PASS with a design correction.** T4 must match
`(maj:min of the mount containing /nix/store from /proc/self/mountinfo,
inode from stat)` exactly; any mismatch or unreadable `/proc/locks` means T4
is not established. On the target ext4 store (`installer/partitioning/ext4.nix`)
`stat` and the mount device should agree, but that is **[S] until checked on
hv-02** (section 11).

## 5. S4: cancellation and termination

**Question.** Can T1–T3 be established, and do builders and per-connection
processes end when the client, controller or daemon is stopped?

**Source [C].** `src/nix/unix/daemon.cc:338-385` (fork per connection),
`daemon.cc:1037` (hang-up interrupts), `derivation-builder.cc:156-181`,
`derivation-builder-impl.hh:55-60` (kill and wait), `entry-points.cc:11-17`,
`daemon.cc:547-567` (reply after the `Worker` is destroyed),
`misc/systemd/nix-daemon.service.in` (`KillMode=process`).

**Results [D].** The idle rule was evaluated in the controller sandbox by
reading every `cgroup.procs` under
`/sys/fs/cgroup/system.slice/nix-daemon.service` and `MainPID` (readable
under `ProtectControlGroups=yes`). Times include ~0.1 s polling overhead.

| Case | Daemon subtree during | Idle after | Builders after | Output |
|---|---|---|---|---|
| Normal completion | `1028 2408 2420 2421` (main, worker, builder sh, sleep) | 0.1 s | none | valid |
| Client SIGKILL | `1028 2646 2658 2659` | 0.1 s | none | invalid |
| Client SIGTERM | `1028 2803 2815 2816` | 0.1 s | none | invalid |
| Client SIGINT | `1028 2960 2972 2973` | 0.09 s | none | invalid |
| Controller unit `systemctl stop` | — | unit gone 0.12 s, idle 0.09 s | none | invalid |
| Controller unit `systemctl kill -s KILL` | — | unit gone 0.12 s, idle 0.1 s | none | invalid |
| nix-daemon restart, client alive | after restart `3117 3129 3130 3182` (old worker + builders, new main 3182); `InvocationID` changed | build finished; client exit 0 | none | **valid** |
| Builder double-forks `setsid sleep 600 &` | — | — | **no** leftover `sleep 600` | valid |
| Self-exit: 10 successful and 10 failing builds | — | each idle ≤ 1 s after the client exited | — | — |

Process identity primitives:

- Same-uid `/proc/<pid>/environ` readable from another controller-sandbox
  unit: `STRATA_BUILD_ID=spike-normal` (and for every case). Non-dumpable
  same-uid process: `environ` read fails (exit 1). Other uid: invisible.
- Start gate: PID 4710, before `exec` comm `sh` starttime 12413; after
  `exec` comm `sleep` starttime 12413, marker still present.
- Own unit's `cgroup.procs` readable. (The printed self-PID was lost to
  systemd's `$$` expansion in the harness; readability is shown, the exact
  `{self}` comparison is an S8 test.)

**Limitations.** `use-cgroups = true` not tested; KillMode leftovers, PID
reuse and reboot are S8 (merge gate); timings are from an idle VM.

**Verdict: PASS** for a daemon with `use-cgroups = false`. Consequences:
the daemon-restart result confirms the conservative D8 rule is necessary (a
restart doesn't stop the build; the old worker keeps serving the
connection), and the idle rule correctly stays unestablished while that
worker exists. Design correction: the attestation must require
`use-cgroups = false` (the only tested configuration) or refuse.

## 6. S5: daemon configuration attestation

**Question.** Can a root-owned, secret-safe attestation bound to the running
daemon instance be produced and read safely, failing closed?

**Source [C].** `globals.cc:111-136` (load order), `configuration.cc:135-155`
(includes; unreadable include silently skipped at 151), `config.cc:73`,
`daemon.cc:218-294` (restricted settings), nixpkgs `nix.nix:467`
(`sandbox-fallback = false`), `nix-daemon.nix:287,306-319`.

**Setup.** A shell prototype producer (`ExecStartPre=-`, the revision 9
protocol: remove, build from an allowlist with `jq`, temporary file 0600,
`chown root:strata-controller`, `chmod 0640`, rename) plus an always-missing
`ExecStartPre=-/run/spike/does-not-exist` and an `ExecStopPost=-`
invalidator; `/etc/nix/secret.conf` (0600) with
`access-tokens = example.com=canary-SECRET-123`, included by `!include`.

**Results [D].**

| Case | Observed | Controller verdict |
|---|---|---|
| Boot | `config.json` root:strata-controller 0640; `invocationId` = unit `InvocationID` (`d8c985de…`) | accept |
| Missing executable | `ExecStartPre … status=203, ignore_errors=yes`; daemon active | — |
| Producer exits 1 | no file; daemon active; root build ok | refuse (missing) |
| Producer SIGKILLed after writing the temporary file | no `config.json`; `.config.json.tmp-<id>` left, **root 0600** (unreadable to the controller); daemon active | refuse (missing) |
| Producer writes nothing (`noop`) | no file (removed by `ExecStopPost` at the restart) | refuse (missing) |
| Stale file from the previous instance restored | `invocationId d8c985de…` vs running `82cddc3a…` | refuse (instance mismatch) |
| `systemctl stop nix-daemon.service` | `ExecStopPost` removed the file | — |
| Include changed without restart | recorded `size 46, mtime/ctime 1795717089`; controller's `stat` now `size 56, ctime 1795717246` | detectable |
| Publication race (separate VM): writer replacing the file 20,000 times; controller reading 5,000 times | `ok=5000 bad=0 missing=0 distinct_versions_seen=1720` | never partial |
| Secret canary | absent from the attestation (0) and from the nix-daemon journal (0); root's `nix config show --json` shows it | — |
| Client vs daemon view | root: `tokens {"example.com":"canary-SECRET-123"}`; controller: `tokens {}` (include unreadable, silently skipped) | confirms the client view is not daemon evidence |
| Controller tries `set-environment`, `restart nix-daemon`, `set-property`, write `nix.conf`, write the attestation | exit 1, 4, 1, 1, 1 | refused |
| Other user reads the attestation | `Permission denied` | — |

The unit as the controller sees it: `FragmentPath=/etc/systemd/system/nix-daemon.service`,
`DropInPaths=/nix/store/…-system-units/nix-daemon.service.d/overrides.conf`,
`ExecStart=…nix-2.35.6/bin/nix-daemon --daemon`, `User=` (root),
`KillMode=process`, `PassEnvironment=` (empty), `Environment` with
`CURL_CA_BUNDLE`, `LOCALE_ARCHIVE`, `PATH`; `show-environment` without
`NIX_*`/`XDG_CONFIG_*`/`HOME` beyond `LANG`, `PATH` (truncated in the log).

**Not covered here (implementation tests of the real producer and parser):**
malformed include parse failure (case 5), daemon restart during the
controller's read (case 7), malformed/unknown-field/symlink documents (case
10), and a daemon restart mid-build classified UNCERTAIN (case 13; its
runtime premise is shown in S4).

**Verdict: PASS (feasibility).** The mechanism works as designed with the
pinned systemd and Nix; the full 13-case matrix must be re-run against the
Go producer (D6) as part of PR 5b.

## 7. S6: derivation JSON and multi-output behaviour

**Source [C].** `derivation-show.cc:55-67`, `derivations.cc:1437-1704`,
`derivation-v4.yaml`, `path-with-outputs.cc:13-25,80-84`,
`derivation-goal.cc:40-80`, `derivation-resolution-goal.cc:39-67`,
`misc.cc:179-330`, `libmain/shared.cc:61-110`, `logging.cc:263-356`.

**Results [D]** (pinned client; VM rows with the pinned daemon).

- Wrapper: `top-level keys: ['derivations', 'version'], version=4`; each
  derivation exactly `args, builder, env, inputs, name, outputs, system,
  version` (plus `structuredAttrs` when used); `inputs.drvs` values
  `{"dynamicOutputs": {}, "outputs": [...]}`.
- Output kinds, pinned client (fixtures in a disposable chroot store, so the
  host daemon wasn't involved):

  | Fixture | `outputs` |
  |---|---|
  | input-addressed | `{"out":{"path":"…"}}` |
  | fixed-output | `{"out":{"hash":"sha256-…","method":"flat"}}` |
  | floating CA | `{"out":{"hashAlgo":"sha256","method":"nar"}}` |
  | deferred (depends on floating CA) | `{"out":{}}` |
  | impure | `{"out":{"hashAlgo":"sha256","impure":true,"method":"nar"}}` |
  | `__noChroot` | `env.__noChroot = "1"` |
  | `builtin:fetchurl` | `builder: "builtin:fetchurl"`, fixed-output |
  | structured attributes | `structuredAttrs: {"__noChroot": true, "requiredSystemFeatures": ["kvm"], "nested": {"a":1}, …}` |

- **Real NixOS closure** (`nix derivation show --recursive` of the S1
  configuration, 3,503 derivations, 14 MB): only the two derivation key sets
  above (2,335 with `structuredAttrs`); only `{path}` (3,366) and
  `{hash, method}` (1,498; methods `flat` 1,251, `nar` 247) outputs; no
  non-empty `dynamicOutputs`; no `__noChroot`; 156 `builtin:` builders (all
  fixed-output). Structured attributes are therefore the common case, and
  revision 9's `flat`/`nar` restriction covers this closure.
- **Nix's reader is lenient:** `nix derivation add` accepted an unknown
  top-level key and a duplicated identical key (exit 0); with a duplicated
  `name` of a different value the last one won silently and the add failed
  only on the output-path check (`should be '…-spike-dup-second'`). Strata's
  own strict decoder is required.
- **Output selection, pinned daemon** (multi-output `mo` with `out` valid,
  `dev` deleted): dry-run `cOut!out` → only `c-out`; `cDev!out` → `mo` and
  `c-dev`; `mo!out` → nothing (empty output); bare `mo.drv` → `mo`.
  Realising `cOut!out` built only `c-out` and left `dev` invalid; realising
  `cDev!out` rebuilt `mo`, and `mo.out` kept `registrationTime 1795717099`.
- **Monitor stream, pinned daemon:** every line had the `@nix ` prefix; last
  line newline-terminated; activity types seen {0, 102, 103, 104, 105}; record
  key sets `{action,level,msg}`, `{action,fields,id,type}`, `{action,id}`,
  start records with or without `fields`; every start had a stop, including
  for a failing build; build starts named exactly the expected derivations.

**Verdict: PASS.** Consequences: the strict schema stands; the dry-run
parser must accept empty output (nothing to build); type 111 was not
observed (allowed by the design, not demonstrated).

## 8. T-FOD-present

**Results [D]** (VM, pinned daemon, controller context, canary HTTP servers
on 127.0.0.1:8081 substituter, 8082 fixed-output, 8083 ordinary builder;
every fixed-output builder first requests the 8082 canary):

| Case | Observed |
|---|---|
| Present output (added by root with `nix-store --add-fixed`) | path equal to Nix's computed output (`…-strata-tfod`); dry-run of the consumer lists only the consumer; build ran only the consumer; 8082 canary empty; `nix-store --read-log` of the fixed-output derivation: `build log … is not available` |
| Missing output | dry-run lists the fixed-output derivation and the consumer: detectable before any build |
| Present output deleted (invalid) | listed again, like missing |
| Positive control: realise the missing case (what Strata refuses to do) | the fixed-output builder ran and 8082 logged `GET /executed-missing-tfod` |
| `substitute=false` | 8081 empty |
| Positive control `substitute=true` | 8081 logged `GET /nix-cache-info` |
| Untrusted `extra-substituters http://127.0.0.1:8083` | `warning: ignoring untrusted substituter …`; 8083 empty |
| Ordinary builder fetching 8083 | output `unreachable`; 8083 empty |

**Limitations.** A registered-but-corrupted fixed-output path wasn't
produced (Nix verifies hashes at registration, [C]); the present output was
placed by root rather than by an earlier fetch (same registration path and
content address).

**Verdict: PASS.**

## 9. S1: genuine offline build

**Procedure.** A minimal NixOS configuration (`boot.isContainer`, pinned
nixpkgs) evaluated twice on the host by the pinned client: `nonce = "base"`
and `nonce = "s1-1795716643-73481311"`. The changed build set is the
derivations of the second not in the first: 4 (`etc-strata-s1-nonce`,
`etc`, `activate`, `nixos-system-s1`). Only their 85 required input outputs
were realised on the host and placed in the VM store
(`virtualisation.additionalPaths`); the changed outputs were never built on
the host. The derivation closure (3,991 paths) was registered in the VM by
root with `nix-store --import` (the existing `gitops.nix` VM test registers
derivations the same way, because of the VM store overlay).

**Results [D]** (controller context, pinned daemon):

- Before: target output `…-nixos-system-s1-26.11pre-git` invalid, absent.
- Dry-run of `<drv>!out` with substitution off: exactly the 4 derivations;
  equal to the planner set.
- `nix-store --option substitute false --option builders '' --log-format
  internal-json --realise '<drv>!out' --add-root …/gcroots/builds/s1`: exit
  0; build activities = the same 4 derivations.
- After: output valid; `etc/strata-s1-nonce` contains the nonce; a build log
  exists for each of the 4; root link and `--query --roots` present.
- Canaries 8081, 8082, 8083: no new requests.
- `/run/current-system`, `/nix/var/nix/profiles`, `/boot`, `nix.conf`:
  unchanged (no activation).

**Limitations.** Not through Strata's implementation (none exists); inputs
pre-placed and derivations registered by the harness; a small container
configuration, not hv-02's; the VM has a user-mode default route, so
"offline" rests on `substitute=false`, the empty build set of fixed-output
derivations and the sandbox's network namespace for the 4 builders, with the
canaries as evidence, not on the absence of a route.

**Verdict: PASS for the pre-implementation capability check (Case A, VM).**
The S1 **merge gate remains open**: it requires the same result through the
implemented Strata build path (or hv-02 Case B).

## 10. Cross-cutting findings

| Concern | Evidence | Status |
|---|---|---|
| GC removes an output Strata believes protected | S2: no case where a rooted path was deleted; stale roots detectable | demonstrated [D] |
| Restart marks an uncertain build failed or successful without evidence | design (classifier, Path B); S4 shows a daemon restart doesn't stop the build | design; S8 is the merge test |
| Monitor accepts truncated or malformed output | stream format pinned (S6); rejection is the implementation's monitor tests | implementation test |
| Client timeout mistaken for daemon termination | S4: subtree evidence distinguishes them; a restarted daemon's old worker keeps building | demonstrated [D] |
| Attestation tied to `InvocationID` | S5 stale-file mismatch; `INVOCATION_ID` equals the unit's | demonstrated [D] |
| Evaluated target immutable during the build | realisation addresses a `.drv` path, not the Git ref; target locking is Strata code | design; implementation tests |
| No new flake inputs fetched | the build path never evaluates; substitution and network canaries silent | demonstrated for realisation [D] |
| Missing fixed-output derivations refused | detectable by dry-run before building (T-FOD) | Nix side [D]; refusal is Strata code |
| No activation, profile or boot change | S1 before/after unchanged | demonstrated [D] |
| Workload reconciliation unaffected | not exercised (no Strata code) | implementation tests |

## 11. Physical validation still required (hv-02)

These are for you to run; nothing here was run on hardware.

**P1: lock device association (S3), now.** As root on hv-02, with a
throwaway derivation whose builder sleeps:

```console
# f=$(mktemp -d)/s.nix; echo 'derivation { name = "p1-'$RANDOM'"; system = "x86_64-linux"; builder = "/bin/sh"; args = ["-c" "read -t 30 x < /dev/zero; echo > $out"]; }' > $f
# d=$(nix-instantiate $f); o=$(nix-store -q --outputs $d)
# nix-store --realise $d & sleep 5
# stat -c 'stat dev=%d ino=%i' $o.lock; findmnt -n -o MAJ:MIN,FSTYPE --target /nix/store; grep ":$(stat -c %i $o.lock) " /proc/locks
# wait
```

Expected: one `FLOCK … WRITE` line whose `maj:min` (hex) equals
`findmnt`'s `MAJ:MIN` and whose inode equals `stat`'s; record whether
`stat`'s `dev` also equals it (it should, on ext4). (If `/bin/sh`'s `read -t`
isn't available in the sandbox shell, any builder that waits 30 s will do.)

**P2: S1 Case B (merge gate fallback), after implementation.** A
nonce-changed hv-02 configuration built by `strata host build`; record the
derivation and output paths, `nix-store --check-validity` failing before,
the build record's executed set and dry-run, `nix-store --read-log` per new
derivation, the attestation check, outbound-connection counters (a
temporary nftables counter you add and remove), the daemon journal, output
validity and `--query --roots`.

**P3: S4 timings under real load, after implementation.** Repeat the S4
table on hv-02 with a realistic build; record idle times.

**P4: S8 reboot cases (M10–M13), after implementation.** These can run in a
VM; on hardware only if you want physical reboot evidence.

## 12. Failed and inconclusive tests

- Failed: none.
- Inconclusive or not run: S3 on a non-overlay store (P1); `use-cgroups =
  true`; S5 cases 5, 7, 10, 13 against the real producer; a corrupted
  registered fixed-output path; S1 through Strata's implementation; the
  `{self}`-exact form of B3 (harness `$$` expansion). S7 and S8 were not in
  scope.
- Harness defects fixed during the work (not findings): a `.drv` in
  `additionalPaths` makes the VM image builder want that graph's outputs
  (replaced by `nix-store --import`); the first publication-race run failed
  on shell quoting (`ok=0 bad=300`) and was rerun with Python scripts
  (`ok=5000 bad=0`).

## 13. Recommended design changes

Small corrections to revision 9; none changes an accepted decision.

1. **T4 association (S3).** Match `/proc/locks` entries on the store mount's
   `maj:min` (from `/proc/self/mountinfo`) and the lock file's inode (from
   `stat`), not on `stat`'s `st_dev`. A mismatch or unreadable file means T4
   is not established.
2. **`use-cgroups` (S4).** Add `use-cgroups` to the attestation allowlist and
   require `false`, the only tested configuration.
3. **Dry-run parser (S6).** "Nothing to build" is an empty output and must
   be accepted as an empty set.
4. **S1 merge test harness.** It must register derivations the way the
   implemented eval service does (not a root import), pre-place only the
   inputs of the changed set, and report the VM's network route honestly.

## 14. Readiness assessment

All pre-implementation hard gates (S2, S3, S4, S5, S6, T-FOD-present and the
manual part of S1) have passing VM evidence with the pinned Nix 2.35.6,
subject to the four corrections above and hv-02 check P1 for S3. Merge gates
(S1 through Strata, S8, the classifier tests) are by design still open.

PR 5b is ready for an implementation-authorisation decision once you have
reviewed this report, accepted or amended the corrections in section 13, and
run P1 on hv-02 (or accepted it as a merge-time check). Implementation has
not started.

## 15. K1–K4 (2026-11-27)

**Environment.** Disposable VMs (`pkgs.testers.runNixOSTest` of the pinned
nixpkgs `2786a2a7`): kernel 6.18.64, systemd 262, Nix 2.35.6 daemon,
`/nix/store` on overlayfs (`0:33`), `/` on ext4 `/dev/vda` (`253:0`).
Harness under `/tmp/strata-k` (not committed): `k-vm.nix`, `k.py`, `k1.py`,
`k1b.py`, `k1-vm.nix`, `k2.py`, `holder.py`, `producer-k3.sh`, `kt-vm.nix`;
logs `k.log`, `k1.log`, `k1b.log`, `kt.log`. The controller context is a
transient unit with the controller service's sandbox properties (as in
section 2). hv-02 kernel and filesystem were not tested (P1, P5).

Harness defects fixed during the runs (not findings): `/nix/store` is
read-only even for root on NixOS (store tests ran in a private mount
namespace with the store remounted read-write, as the daemon does); Python
3.14's default `forkserver` start method re-ran the K1 script (switched to
`fork`); repeated restarts hit systemd's default start limit (the K3 drop-in
sets `StartLimitIntervalSec=0`).

### K1: `/proc/locks`

| Test | Observed [D] |
|---|---|
| `flock` held, file unlinked (ext4) | `FLOCK ADVISORY WRITE 912 fd:00:266 0 EOF`, `nlink=0`: still listed |
| same on the overlay store | `00:21:266`: still listed |
| `flock` waiter | `2: -> FLOCK ADVISORY WRITE 914 fd:00:266 0 EOF` |
| `POSIX` waiter | `1: -> POSIX ADVISORY WRITE 893 fd:00:256 0 EOF` |
| OFD lock | `1: OFDLCK ADVISORY WRITE -1 fd:00:257 0 EOF` |
| lease | `1: LEASE ACTIVE READ 903 fd:00:258 0 EOF` |
| delegation | not exercised (NFS server state) |
| 3,000 held locks + 8 churning processes, 148 KB file | reads missing ≥ 1 held lock / reads with duplicated entries: Python read-to-EOF 293/293 of 298; 512-byte reads 126/126 of 126; 64 KiB reads 306/303 of 321; 0 unparsed lines |
| consecutive complete observations of the device | under churn identical 0, different 200; quiet identical 200 |
| 30 held locks (file ≤ 1,835 bytes) + churn on the same device | single `read()` of 1 MiB: 7,132 reads, 0 missing, 0 duplicated (4,440 returned the whole file in the first read); 512-byte reads: 2,772 of 4,920 missing |
| same, churn on tmpfs | single read: 7,875 reads, 0 missing (4,716 whole in the first read); 512-byte reads: 3,226 of 5,532 missing |

**Verdict: D13's premises PASS; the revision 11 observation rule FAILS.**
Locks on unlinked inodes are listed; waiter lines and every testable type
were captured. But observations made of several reads are not consistent
under churn: held locks are missed and others duplicated. Single-read
whole-file observations under one page were consistent in this test.
Revision 12 therefore accepts only single-read, whole-file, sub-page
observations, in identical pairs; larger files mean T4 is not established.
Kernel source was not available to confirm the mechanism.

### K2: mount identity in the controller sandbox

| Path (controller sandbox) | Observed [D] |
|---|---|
| `mountinfo` entries for `/nix/store` | two stacked: IDs 499 and 500, both `0:33`, overlay |
| `/nix/store` | `statx` mount ID 500 (mask has `STATX_MNT_ID`), `stx_dev` 0:33 |
| live build lock `…-spike-sleep-k2.lock` | mount ID 500 → `0:33`; `stx_dev` and `st_dev` 0:34; `stx_ino` 283; `/proc/locks` `00:21:283` (0x21 = 33) |
| controller-held lock on its state directory | mount ID 532 (its own bind mount, `253:0`, ext4); `/proc/locks` `fd:00:280` |
| missing lock path | `ENOENT` |
| same paths as root in the host namespace | mount IDs 41 and 62 (different namespace), same devices |

**Verdict: PASS.** `statx` mount ID plus the controller's own `mountinfo`
gives the device `/proc/locks` uses, even with stacked mounts (where the
revision 11 mount-point rule would have been ambiguous); `st_dev`/`stx_dev`
of store files differ on overlay. Mount IDs are namespace-local. Physical
ext4 behaviour on hv-02 is P1.

### K3: systemd startup and daemon environment

- Unit: `Type=simple` (no `Type` in `nix-daemon.service.in`),
  `KillMode=process`, `ExecStart=@…/nix-2.35.6/bin/nix-daemon nix-daemon
  --daemon`, `Environment` `CURL_CA_BUNDLE`, `LOCALE_ARCHIVE`, `PATH`,
  `TZDIR`, socket-activated.
- `ExecStartPost=-` with `Type=simple` and with `Type=exec`, 30 restarts
  each: the first read of `/proc/$MAINPID/exe` was the Nix binary in 30/30
  in both modes; `cmdline` `nix-daemon --daemon`; `MAINPID` and
  `INVOCATION_ID` provided and equal to `systemctl show`.
- Environment names (values of non-secret systemd variables recorded,
  others redacted): `CURL_CA_BUNDLE INVOCATION_ID IO_PRESSURE_WATCH
  IO_PRESSURE_WRITE JOURNAL_STREAM LANG LISTEN_FDNAMES LISTEN_FDS LISTEN_PID
  LISTEN_PIDFDID LOCALE_ARCHIVE MEMORY_PRESSURE_WATCH MEMORY_PRESSURE_WRITE
  PATH SYSTEMD_EXEC_PID TZDIR USER`; no `HOME`, no `XDG_*`, no `NIX_*`.
  Examples: `LISTEN_FDS=1`, `LISTEN_FDNAMES=nix-daemon.socket`,
  `MEMORY_PRESSURE_WATCH=/sys/fs/cgroup/system.slice/nix-daemon.service/memory.pressure`.
- Start time: `/proc` start ticks 65885 (CLK_TCK 100) vs
  `ExecMainStartTimestampMonotonic` 658858735 µs: −8.7 ms; second mode −8.0 ms;
  CLOCK_BOOTTIME − CLOCK_MONOTONIC −7 µs.
- Producer exiting 1 under `Type=exec`: `status=1` recorded, daemon active,
  root build ok; a controller build via socket activation after a stop ok.
- Daemon-handshake trust (separate run): controller `nix store info --json`
  `{"trusted":false,"url":"daemon","version":"2.35.6"}`; root via the daemon
  `Trusted: 1`.

**Verdict: PASS (VM).** `Type=exec` with `ExecStartPost` works with socket
activation; no race was observed with `Type=simple` either, but only
`Type=exec` makes the ordering a systemd guarantee [S, systemd semantics]. The
environment allowlist is evidence-based for this VM; hv-02 is P5.

### K4: `use-cgroups`

- `nix config show --json` (daemon's own binary, daemon's environment):
  `"use-cgroups": {"value": false, "defaultValue": false,
  "experimentalFeature": null, …}`.
- With `NIX_CONFIG` enabling `cgroups` and `use-cgroups = true` in the
  daemon's environment (test drop-in): the daemon's cgroup became
  `/system.slice/nix-daemon.service/nix-daemon`; a build ran in
  `…/nix-build-uid-30001`; both visible from the controller sandbox;
  `nix config show` with the daemon's exact environment reported `true`,
  with root's own environment `false`.
- After returning to the default and restarting (no surviving processes),
  systemd removed the child cgroup.

**Verdict: PASS.** The key exists in the pinned binary's JSON; cgroup
placement corroborates it independently; root's own environment is not a
substitute for the daemon's.

## 16. Verification status by category

| Claim | Pinned source | Disposable spike | VM integration test | hv-02 | Not yet verified | Implementation test required |
|---|---|---|---|---|---|---|
| `!out` output selection; per-output goals | yes | yes (pinned daemon) | — | — | — | yes |
| Strict derivation schema needed (lenient Nix reader) | yes | yes | — | — | — | yes |
| Empty dry-run = nothing to build | yes | yes | — | — | — | yes |
| GC roots and races | yes | yes (S2) | — | — | — | yes |
| Input roots cover the frontier before the dry-run | yes (rules) | partly (S2) | — | — | — | yes |
| Planned lock set = all outputs | yes | — | — | — | — | yes |
| Store device via `statx` mount ID | — | yes (K2) | — | P1 | ext4 on hv-02 | yes |
| `/proc/locks` grammar, waiters, lock types | — | yes (K1) | — | — | DELEG, BREAKING | yes |
| Locks on unlinked inodes listed | — | yes (K1) | — | — | kernel source | — |
| Single-read sub-page observations consistent | — | yes (K1) | — | — | kernel source | yes |
| D13 attainable on hv-02 | — | — | — | P1 (b) | yes | — |
| Termination rules (`use-cgroups = false`) | yes | yes (S4) | — | P3 | `use-cgroups = true` (excluded) | yes |
| Daemon restart doesn't stop builds | yes | yes (S4) | — | — | — | yes |
| Settings loaded once; precedence; home fallback | yes | yes (S5, K4) | — | — | — | yes |
| `Type=exec` + `ExecStartPost` | — | yes (K3) | — | — | systemd source | yes |
| Daemon environment allowlist | — | yes (K3, VM) | — | P5 | hv-02 | yes |
| `use-cgroups` key and cgroup corroboration | yes | yes (K4) | — | — | — | yes |
| Trust from the handshake | yes | yes | — | — | — | yes |
| Attestation secret exclusion, atomic publication | — | yes (S5) | — | — | Go producer | yes |
| Present fixed-output not executed | yes | yes (T-FOD) | — | — | corrupted registered path | yes |
| Genuine offline build | yes | yes (S1 capability) | — | P2 (alternative) | through Strata | yes (S1 merge test) |
| Restart recovery (Path B), classifier | — | partly (S4 primitives) | — | — | yes | yes (S8, C1–C15, E1–E8) |

No VM integration test of the Strata implementation exists yet: the
implementation hasn't started. Every merge gate remains open.

## 17. K5–K7 (2026-11-28)

Evidence for review. Nothing here changes a gate status in the addendum
(§18 there); K5, K6 and K7 stay PENDING until the evidence is accepted. No
production code was changed by these spikes; the registration allowlist in
`internal/hostbuild` remains empty.

**Environment.** One disposable VM (`pkgs.testers.runNixOSTest` of the
pinned nixpkgs `2786a2a7`): kernel 6.18.64, systemd 262, `nix (Nix) 2.35.6`
for the client and daemon (`/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6`,
the component package behind the `1p2387dq…` wrapper). Daemon settings:
`sandbox = true`, `keep-outputs = false`, `keep-derivations = true`,
`use-cgroups = false`, `trusted-users = [root]`, `substituters =
[http://127.0.0.1:8081]` (a canary that logs every request; a second canary
on 8082 is contacted by the test fixed-output builders, which have network).
`/nix/store` is overlayfs (`0:32`) over an erofs store image
(`useNixStoreImage`, upper layer on disk); this differs from K1–K4, whose
lower layer was the host store (the K2 devices were `0:33`/`0:34`). Page size
4096. hv-02 was not tested.

**Controller context.** As in section 2: a transient unit with the
controller service's sandbox properties (`ProtectProc=invisible`, empty
capabilities, the same `SystemCallFilter`, `StateDirectory=strata-controller`,
`UMask=0077`), with the evaluator's fixed environment (`env -i PATH HOME
XDG_CACHE_HOME LC_ALL=C NIX_REMOTE=daemon`, `internal/controller/eval.go`).
Exception: the strace-based interruption cases (K6) ran as the
`strata-controller` user via `runuser`, without the sandbox, because ptrace
is needed; the Nix-level semantics (untrusted client, daemon) are the same.

**Harness** (not committed): `/tmp/strata-spikes/k567/` — `k-vm.nix`,
`k.py`, `drvs.nix`, `k7probe.py` (the §8.2–§8.4 observation in Python with
`statx` via libc), `holder.py`. Evidence logs: `k-run5.log` (complete run)
and `k-run6.log` (complete run after the harness fixes below; quoted here
unless stated). Runs 1–4 failed for harness reasons and contain no
evidence: no `PATH` in the transient unit; GC walking the host store through
the overlay's lower layer until the VM ran out of file descriptors (fixed
with the store image); a read-only store image (fixed with
`writableStore`); a background loop holding the driver's pipe open; a
`vde_switch` start failure. Run 5 defects fixed in run 6: the V check merged
stderr into `--query --roots` output; the concurrent-client case had broken
quoting; the GC stress case registered unprotected paths (all failed, so it
proved nothing).

Reproduce: `cd /tmp/strata-spikes/k567 && nix build --impure -f k-vm.nix
driver -o driver && mkdir vmstate && cd vmstate &&
../driver/bin/nixos-test-driver < /dev/null > ../k.log 2>&1`.

### K5: registration activity types

**Command** (§5.3, exact), as the controller:
`nix --extra-experimental-features nix-command build --out-link
<gcroots>/inputs/<id>/<base> --option substitute false --option builders ''
--log-format internal-json <path>`.

**Raw stream** (case A; every successful case is identical apart from IDs):

```
@nix {"action":"start","id":4733053960192,"level":6,"parent":0,"text":"querying info about missing paths","type":0}
@nix {"action":"stop","id":4733053960192}
@nix {"action":"start","id":4733053960193,"level":0,"parent":0,"text":"","type":102}
@nix {"action":"start","id":4733053960194,"level":0,"parent":0,"text":"","type":104}
@nix {"action":"start","id":4733053960195,"level":0,"parent":0,"text":"","type":103}
@nix {"action":"stop","id":4733053960195}
@nix {"action":"stop","id":4733053960194}
@nix {"action":"stop","id":4733053960193}
```

Interpreted: one type 0 activity (level 6, text "querying info about
missing paths") started and stopped; then 102 (realise), 104 (builds) and
103 (copy paths), each level 0, parent 0, no `fields`, stopped in reverse
order. **No `result` records** (so no progress counts at all), no `msg`
records on success, stdout empty, exit 0.

| Case | Exit | Start types | Link | Auto entry | Path valid / outputs | Canary 8081 / 8082 | Builder processes | Build log |
|---|---|---|---|---|---|---|---|---|
| A `.drv` (fixed-output; builder would contact 8082), output absent | 0 | 0, 102, 104, 103 | → `.drv` | → link | `.drv` valid; output still invalid | none / none | none | none |
| A, twice more to new links | 0 | same | → `.drv` | one per link | output invalid | none / none | none | none |
| F: same link again (re-registration) | 0 | same | unchanged | same name | output invalid | none / none | none | none |
| B: valid output path | 0 | same | → path | → link | valid | none / none | none | — |
| C: valid store path that is a symbolic link | 0 | same | → path | → link | valid | none / none | none | — |
| I: `.drv` with an input `.drv` and a source | 0 | same | → `.drv` | → link | input outputs not built | none / none | none | none |
| D: syntactically valid absent path | 1 | same | none | none | invalid | none / none | none | — |
| E: syntactically valid absent `.drv` | 1 | same | none | none | invalid | none / none | none | — |
| J: `.drv` while user `other` builds concurrently (its own stream had 0, 102, 103, 104, **105**) | 0 | same | → `.drv` | → link | output invalid | none / none | none | none |
| G: existing link to a **different** store path | 0 | same | **replaced** (→ new path) | same name | — | none / none | none | — |
| H: regular file at the link path | 1 | same | file unchanged | none | — | none / none | none | — |

D and E printed (as `msg` records) "don't know how to build these paths:" and
"path '…' is required, but there is no substituter that can build it"; H
printed "cannot create symlink …; already exists". `--query --roots`
listed `Lk -> P` for every created link. "Builder processes" is a 20 ms
sampler of `nixbld*` and `wget` processes during each run.

**Controls (hazards shown).**

| Control | Result |
|---|---|
| N1 `nix-store --realise <drv> --add-root …` (the rejected mechanism) | **built**: start types 0, 102, 103, 104, **105**; canary 8082 `GET /k5-fod-k5n1`; build log present; link → the **output**, not the `.drv` |
| N2 `nix build '<drv>^out'` | **built**: types include 105; canary 8082 request |
| N3 `nix build '<drv>!out'` | exit 1: "getting status of …drv!out: No such file or directory"; no activity, no build, no flake fallback |
| N4 absent path with substitution allowed | canary 8081 `GET /nix-cache-info` (the canary does detect substituter contact) |

**Assessment.** Meets the matrix row: link → `.drv`, `--query --roots`
lists it, output still invalid, no builder process, no build log, no
canary request, activity types recorded; absent paths exit non-zero with
"no substituter", no link, no request; the control builds. The design's
expectation ("none, or only 102/103/104 with zero counts") holds, plus one
type 0 activity it didn't name. The activity-type set is the same for
success and failure (failure is distinguished by the exit status and by
§5.3 guard 5).

**Proposed allowlist (for review; not implemented).** For the registration
client, a stream is valid only if it contains exactly one start each of
types 0, 102, 103 and 104, all with `parent` 0 and no `fields`, each
stopped; **no `result` record of any type**; and, when the exit status is 0,
no `msg` record. Anything else (another type, a repeated type, a result, a
missing stop) is a violation. The `text` of the type 0 activity isn't relied
on. Tests: the eight-line stream accepted; each type removed, repeated, or
with `fields` or a non-zero parent → violation; any `result` → violation;
any 105, 100, 101, 108, 110, 111, 112 start → violation; the N1 stream →
violation; a truncated stream (missing stop) → incomplete; D/E/H streams
with exit 1 → refusal regardless of the monitor.

**Differences from the design.** Type 0 is present and must be allowed.
G shows that `nix build --out-link` **replaces** an existing link to a
different store path ([C] `indirect-root-store.cc:36-42` refuses only
non-links and links outside the store), so §11.4's "never overwritten by a
different target" depends entirely on Strata's pre-check. §5.3 guard 6
should record the resolved client binary (`6nq4…`), not the `nix.package`
wrapper.

**Status: PASS (VM).** Ready for review. Not covered: the implementation's
monitor (5b-4 tests); other Nix versions (guard 6).

### K6: GC-root lifecycle

| Case | Observed [D] |
|---|---|
| `.drv` root and output root by `nix build --out-link` | links owned by `strata-controller` (uid 997); `auto/<nix32(sha1(Lk))>` → `Lk` for both (computed name matched); `--query --roots` (controller) `Lk -> P` exactly; per-build directory created by Nix, mode 0755, inside the 0700 state directory |
| `nix-store --gc` | `.drv` and its references (input `.drv`, busybox source) valid; output root valid; unrooted control deleted; the input `.drv`'s outputs not kept (`keep-outputs = false`) |
| new controller process; `nix-daemon` restart + GC; VM reboot + GC | links, automatic entries and V unchanged; nothing rooted deleted |
| release: `unlink(Lk)`, then GC | the next `--query --roots` (even the controller's) printed `removing stale link from "/nix/var/nix/gcroots/auto/…"` on **stderr** and removed the entry; GC deleted the output |
| re-register a collected output | exit 1 "no substituter"; no link; no canary request |
| registration delayed after `rename` (strace), SIGKILL | **link exists with the exact target, no automatic entry**; `--query --roots` empty; V fails on its last condition; a following GC **deleted the path** (the link then dangles) |
| same, then re-registered with the same link before GC | automatic entry created (same name); V holds; survives GC and the reboot |
| registration delayed before `rename`, SIGKILL | no link; a temporary link `<Lk>.tmp-<pid>-1804289383` remains (not a root: no automatic entry; path collected); `rmdir` of the per-build directory fails `ENOTEMPTY` |
| SIGKILL at 0–300 ms (16 attempts) | at 0 ms: nothing; otherwise complete (link + entry); the window above wasn't hit without strace |
| release interrupted after `unlink` (repeat) | `rm` ENOENT, `rmdir` succeeds; entry removed by the next root scan |
| link removed outside Strata | V fails (`lstat`); entry stale; removed by the next `--query --roots`; GC deletes the path |
| link → path deleted by root (`--delete --ignore-liveness`) | V fails (validity); `--query --roots` stderr `skipping invalid root …`; re-registration exit 1 "no substituter", link unchanged, no canary request; the entry stays while the link exists |
| automatic entry deleted by root | V fails (roots); re-registration recreates it (same name), V holds, survives GC |
| GC paused at `_NIX_TEST_GC_SYNC_2`, registration | completed while paused; path valid after GC; V holds; unrooted control deleted. Same for a `.drv` root |
| GC paused at `_NIX_TEST_GC_SYNC_1`, registration (twice) | registration **blocked** while paused; after release GC **deleted the path** and the registration **failed** (exit 1, no link) |
| continuous GC loop, 20 registrations of paths protected by a temporary root-owned root until registered | 10 exit 0, all valid with V after a final GC; 10 failed with "no substituter" and left no link (the concurrent GC most likely collected their freshly instantiated `.drv` before the setup build; not confirmed per case) |

**Discrepancies requiring review.**

1. **§11.5 row 3 is wrong as written.** "Lk correct, P invalid" is not only
   possible after root deletes `P`: an interrupted registration (after the
   link's `rename`, before `AddIndirectRoot`) leaves a correct-looking link
   that isn't a root, and GC can then collect `P`. Before GC the state is
   "Lk correct, P valid, not listed" (row 2). These states arise with a
   `ROOT_INTENT` that has no `ROOT_CREATED`; §11.5 must say what startup does
   for an intent without creation (smallest decision: treat it as never
   created — remove the link if its target equals the intent's path, leave
   any other content as `ROOT_MISMATCH` — or re-register it).
2. **§11.4 release can't assume the per-build directory becomes empty.** An
   interrupted registration can leave `<Lk>.tmp-<pid>-<n>`. Smallest
   decision: release also removes symbolic links in `inputs/<id>/` whose name
   is `<base>.tmp-<digits>-<digits>` for a `<base>` the journal intended, or
   leaves the directory and reports it.
3. **V must read stdout only** (§11.3): `--query --roots` writes diagnostics
   about **other** roots (`skipping invalid root`, `removing stale link`) to
   stderr, and the query itself removes stale automatic entries (§11.2
   names only GC).
4. **Sync point 1 differs from S2's record.** S2 reported the client
   completing with its path valid; here, twice, the path was collected and
   registration failed. The outcome is fail-closed and §5.4 already handles
   it (registration failure → refusal; re-plan), but VR §3's sync-1 line
   shouldn't be read as "registration always succeeds".
5. **Overwrite** (from K5 G): Nix replaces an existing link to another store
   path; the §11.4 pre-check is the only protection.

Not demonstrated (Strata behaviour, 5b-4 tests): journal-driven startup
recovery, refusal to recreate a missing root, `recover-root`.

**Status: FAIL as specified.** The matrix row's expected outcomes all hold,
but the interruption cases contradict §11.5 row 3 and the §11.4 release
rule. Not ready for acceptance until discrepancies 1 and 2 are decided (no
re-run needed for that; 5b-4 tests then cover them).

### K7: symlink-output lock path

Builds as the controller (`nix-store --realise '<drv>!out'`) of a regular
output, a symbolic-link output, and a two-output derivation (`out` regular,
`dev` a symbolic link; only `out` requested); the probe ran in the
controller sandbox.

| Observation | Value [D] |
|---|---|
| store directory | `statx` mount ID 728, mask has `MNT_ID`/`INO`, `stx_dev` 0:32; `mountinfo` two stacked entries (727, 728), both `0:32` overlay; mount ID → exactly one entry |
| lock files during the build (all four, incl. the unrequested `dev`) | regular empty files at the lexical `L(o)`; inodes 131171, 131172, 131175, 131176; mount ID 728; **`stx_dev`/`st_dev` 0:33** |
| `/proc/locks` | `FLOCK ADVISORY WRITE <pid> 00:20:<ino>` for each (0x20 = 32); 20 lines, 1,053 bytes |
| match by mount `maj:min` + `stx_ino` | all four held |
| match by `st_dev` (comparison) | **none held** — the unsafe direction |
| `realpath(o)` during the build | fails (absent) for every output |
| after the build | lock files gone; T4 established; `realpath` of the symlink outputs = busybox, whose `.lock` ≠ `L(o)`; `dev` valid although not requested |
| 50 ms loop, 578 samples over the lifecycle | held (all four) until 106.31; one sample with only the symlink lock held at 106.36; established from 106.43; client exits 106.31–106.40; **0 samples established while a client ran** |
| dependency: top output's lock while its dependency builds | top lock absent; D13 blocks it (dependency's lock is an entry on the store device); 505 samples: dependency held → top held → established after the client exited; **0 established while running**. A per-lock rule without D13 would have reported the top lock "not held" |
| 120 extra locks (`/proc/locks` 5,821 bytes) | not established: the second `read()` returned data |
| lock on ext4 `/var/lib` (dev 253:0) | ignored (another device); established |
| `/proc/locks` inaccessible (`InaccessiblePaths`) | not established (`EACCES`) |

**Assessment.** Meets the matrix row: `L(o)` is a regular file whose inode
is in `/proc/locks` on the store device for every output; `realpath` fails
during the build and names another file afterwards for symlink outputs. The
mount-`maj:min` association is necessary: `st_dev` would have missed every
held lock. An absent lock wasn't sufficient (dependency case).

Not exercised at runtime (fixture tests in 5b-3): the census-change repeat
(§8.3 step 3; no transition fell between two `statx` passes in 1,083
samples); zero or several `mountinfo` entries for the mount ID; an
unreadable `mountinfo`; a symbolic link at `L(o)`; a lock on an unlinked
inode (K1 covers it). ext4 on hv-02 is P1.

**Status: PASS (VM).** No implementation change is required before 5b-3
beyond what §8.2–§8.4 specify. Ready for review.

### Review outcome (2026-11-29)

| Spike | Review decision | Consequence |
|---|---|---|
| K5 | **Accepted for 5b-4.** The registration contract is exactly one start each of types 0, 102, 103 and 104, parent 0, no fields, each stopped, no `result` records, no `msg` records on success; pinned to Nix 2.35.6 and the resolved client binary; anything else fails closed | folded into addendum revision 15, §5.3 guards 3, 6 and 7; the production allowlist is populated only in 5b-4 |
| K7 | **Accepted for 5b-3.** Lexical `L(o)`; `/proc/locks` matched by the store mount's `maj:min` and the lock inode, never `st_dev` | addendum §8.2 note; fixture tests in 5b-3; P1 still required |
| K6 | **Not accepted** at first review: discrepancies 1 (intent without creation) and 2 (temporary links) had to be corrected; 3–5 accepted as clarifications. **Design accepted in principle (second review, 2026-11-29)**, subject to the registration/execution-state clarification, made in addendum §11.5.2 | design corrected in addendum revision 15 (§11.2–§11.5.2, §11.7, §12.4). Accepted as a **design only**: no re-run was made and nothing is implemented; RC1–RC8, RS1–RS5 and TL1–TL6 are PENDING |

This section's evidence is unchanged by the review; the statuses above are
the review's decisions, not new measurements. The K6 *implementation*
verification (production code, VM `nixos-host-roots`) is recorded in the
implementation notes, Increments 8–14, not here.

## 18. Kernel-source evidence for T4 (2026-11-29)

Source inspection only, of Linux 6.18.64 (`linux-6.18.64.tar.xz`, the
pinned nixpkgs kernel, `/nix/store/9r9i9w375zw6lrys1yml06wdkq9sd4v3-…`). It
explains K1 and K7 rather than adding runtime evidence; the runtime
verification is the implementation's VM test (implementation notes,
Increments 5 and 6).

- `/proc/locks` is produced by `locks_start`/`locks_show`/`locks_stop`
  (`fs/locks.c:2942-2965`) under `file_rwsem` (write) and
  `blocked_lock_lock`, one pass per `read()`, into a one-page seq_file
  buffer (`fs/seq_file.c` `seq_read_iter`). This is the K1 multi-read
  behaviour.
- `lock_get_status` (`fs/locks.c:2765-2850`) defines the line format and
  tokens (addendum §8.3, N34).
- `locks_show` skips locks whose owner PID translates to 0 in the procfs
  instance's PID namespace (`locks_translate_pid`); owner PIDs are global
  TGIDs (`flock_make_lock`). Hence the N36 requirement (addendum §8.5.2).
- `PID_NS_INIT_INO = 0xEFFFFFFC` (uapi `include/uapi/linux/nsfs.h`);
  dynamic namespace inodes start at `0xF0000000` (`fs/proc/generic.c`).
- A procfs instance's PID namespace is fixed per superblock at mount time
  (`fs/proc/root.c`); `self` resolves in it or fails (`fs/proc/self.c`).
  This is what makes the N36 check bind to the instance (addendum §8.5.2).
