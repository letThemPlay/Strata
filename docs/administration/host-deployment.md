# Host configuration

**Status: experimental, M3 slice 5.** Strata can evaluate a host's NixOS
configuration from Git and compare it with the system the host runs, and,
when enabled, **build** it ([building](#building); slice 5b, implemented on
its branch, not yet merged). **It does not deploy host configurations**:
deployment (activation, reboot, verification, rollback) is M4
([design](../architecture/host-lifecycle.md), ADR-0027). Until then host
changes are applied by hand ([host changes](gitops.md#host-changes)).

Workloads (VMs) are separate: see [configuration from Git](gitops.md).

## What evaluation does

`strata host evaluate` evaluates
`nixosConfigurations.<node>.config.system.build.toplevel` of the commit
the controller targets: the branch head, or the pinned commit
(`strata config pin`). It:

1. checks the commit as synchronization does: signed by a trusted key, and
   descending from the last applied commit (not for a pinned commit);
2. records the source: repository, branch, commit, tree, `flake.lock`
   blob, signer, node and the evaluated attribute;
3. evaluates the system in the controller's evaluation service: no
   network, offline, pure, no import-from-derivation, no substitution, the
   same memory cap and timeout as workload evaluation
   (`strata.gitops.evalTimeout`);
4. reports the system's derivation and output path.

Evaluation **writes the system's derivations (`.drv` files) to the Nix
store**. It builds nothing, activates nothing, and changes neither the
running system, the system profile, the boot loader nor any workload. An
evaluation is bound to the commit it started with: if the controller's
target moves meanwhile (a new commit, a pin), it fails and must be run
again. One evaluation runs at a time.

Results are kept in the controller's memory: after the controller
restarts, the status is `unknown` until the next evaluation.

## Status

```console
$ strata host evaluate
Evaluating 900e78cb2287 (evaluation 20261126T131402Z-4bee07)...
Node:                hv-02
Repository:          ssh://git@github.com/OWNER/hv-01.git (branch main)
Target commit:       900e78cb2287ce8fdab262f643888366cde29e1f
Evaluation:          20261126T131402Z-4bee07, of 900e78cb2287: succeeded in 9.6 s (2026-11-26T13:14:11Z)
Desired system:      /nix/store/…-nixos-system-hv-02-26.11…
  Commit:            900e78cb2287ce8fdab262f643888366cde29e1f (signed by kelvin)
  Tree, flake.lock:  …, …
  Derivation:        /nix/store/…-nixos-system-hv-02-26.11….drv
Running system:      /nix/store/…-nixos-system-hv-02-26.11…
Booted system:       /nix/store/…-nixos-system-hv-02-26.11…

Configuration drift: in-sync
Boot state:          current

Note: Strata can evaluate host configurations but does not deploy them yet.
```

`strata host status` shows the same without evaluating; `--json` prints
it as JSON, `strata host evaluate --no-wait` returns once it started.
Members of `strata-operators` use them, through the controller's socket.

Two separate properties:

| Property | Compares | Values |
|---|---|---|
| **Configuration drift** | The desired system (the evaluated target commit) with the **running** system (`/run/current-system`) | `in-sync`; `differs` (the host runs a different system than Git declares, for example after a manual `nixos-rebuild` or before a host change is applied); `unknown` (the target commit has no successful evaluation, it is being evaluated, or the running system can't be read) |
| **Boot state** | The **running** system with the **booted** one (`/run/booted-system`) | `current`; `reboot-pending` (a configuration was activated without a reboot: the kernel in use is the booted system's); `unknown` (a link can't be read) |

The running system is what is active now; the booted system is what the
host started with. They differ after `nixos-rebuild switch` until the next
reboot.

## Building

**Off by default.** Enable it in the host's NixOS configuration:

```nix
strata.gitops = {
  nixAttestation.enable = true; # required: every build checks the nix-daemon
  hostBuild.enable = true;
};
```

Without `hostBuild.enable` the controller has no build routes and
`strata host build` says host builds aren't enabled and names the option.
Enabling it changes nothing on the host by itself.

A build realises the evaluated target's NixOS system in the Nix store and
keeps it with a GC root. **It never activates, switches, or reboots
anything, and it doesn't touch the system profile or the boot loader.**

1. Evaluate the current target first (`strata host evaluate`). A build
   needs that evaluation: without one, `strata host build` is refused
   (`refused-target-state`); creating a build never starts an evaluation.
   After a controller restart, synchronize and evaluate again.
2. `strata host build` is accepted (`PENDING`) and runs in the
   controller; `--wait` follows it to its end: its outcome, then the
   release of the GC roots it no longer needs (below). Once accepted, it
   continues if you interrupt the command or lose the connection. While
   the controller is shutting down, a build request is refused
   (`unavailable`, exit 1) and creates nothing. If the controller stops
   before an accepted build starts building, the build stops there and
   ends `FAILED` (`interrupted-before-build`) when the controller starts
   again; nothing was built.
3. One build runs at a time. Before anything is built, the inputs are
   protected by GC roots, the plan is checked (dry-run, final check of the
   target and the Nix client and daemon), and any problem refuses the
   build with a named code: nothing is built, the build ends `FAILED` with
   that code, and its roots are released. (A request refused before it
   is accepted, for example while another build runs, leaves no record.)

| Command | Does |
|---|---|
| `strata host build [--wait [--timeout D]] [--json]` | Start a build of the current target. With `--wait`, return once the outcome is known and its root release is no longer pending (or stop, exit 2: see above). Exit codes: [below](#exit-codes) |
| `strata host history [--limit N]`, `strata host show ID` | Builds, newest first; one build's record (read only) |
| `strata host resolve ID` | For an `UNCERTAIN` build: check, from evidence, that nothing is still running for it, then release its roots. It stays `UNCERTAIN` |
| `strata host recover-root ID` | Recreate a `SUCCEEDED` build's missing GC root, only if its output is still valid |

**Outcomes.** `SUCCEEDED built` (or `already-present`: nothing needed
building); `FAILED` (a build error or a refusal); **`UNCERTAIN`**: Strata
couldn't prove the build finished (for example the controller restarted
during it). Nix may have built and registered outputs; nothing was
retried or removed. **New builds are refused until it is resolved**
(`strata host resolve ID`). A `SUCCEEDED` build is not a deployment.

**Resolving.** A resolve watches the Nix daemon for up to 10 minutes. If
your client goes away (Ctrl-C, a lost connection), the resolve carries on;
`strata host show ID` shows its outcome (`Resolution:` or `Last resolve:`),
and another resolve meanwhile reports `busy`. If the controller stops
during a resolve, the resolve is recorded as **interrupted**: nothing was
established, the build stays `UNCERTAIN` with its roots, and new builds
stay refused. Run `strata host resolve ID` again after the restart; it
checks everything afresh. Only a completed resolution releases a build's
roots.

**Outcome, then root release.** The state (`SUCCEEDED`, `FAILED`,
`UNCERTAIN`) is the build's outcome and doesn't change. After it, Strata
releases the roots the build no longer needs (a `SUCCEEDED` build's input
roots). `strata host show` and `--json` report this as `Root release` /
`rootRelease`: `pending` (still being released; the roots still protect
their paths), `complete`, `incomplete` (a root couldn't be removed and is
kept; retried when the controller starts), or `withheld` (an `UNCERTAIN`
build keeps every root until it is resolved). `strata host build --wait`
returns once the outcome is known and the release is no longer pending;
its exit code is the outcome: **exit 0 means the build SUCCEEDED, not
that its root release is complete**. Its last line says both
(`Result: SUCCEEDED; root release complete.`, or
`Result: SUCCEEDED, but its root release is INCOMPLETE: …`). If the
controller stops between the two, it finishes the release when it starts.

For automation, use `--json` (standard output is then only the build's
record) and its fields, never the text: `state` (the outcome), `outcome`,
`rootRelease` (`pending`, `complete`, `incomplete`, `withheld`), `settled`
(the operation is finished), `completion` and `rootReports` (each root's
state).

`completion` is present only as `"pending"`: a `STATE` record has moved
the build to `SUCCEEDED` or `FAILED`, but its `TERMINAL` record is not yet
journaled (for example, the append failed after a committed no-op). The
outcome is then **not final**: `outcome` and `completedAt` are empty,
`settled` is false, the build still blocks new builds (`busy`, or
`journal-refused` when the failed append left its journal refused, below)
and it is never the configuration's `lastSucceeded`. Startup recovery completes it.
`strata host show` and `history` mark such a state with `*`; `--wait`
keeps waiting. Treat `state` as an outcome only when `completion` is
absent:

```sh
rec=$(strata host build --wait --json); rc=$?
state=$(jq -r .state <<<"$rec")
release=$(jq -r .rootRelease <<<"$rec")
if [ "$rc" -eq 0 ] && [ "$state" = SUCCEEDED ]; then
  echo "built"                                  # the build succeeded
  case "$release" in
    complete)   echo "root release complete" ;;
    incomplete) echo "cleanup incomplete: roots still held" ;;
  esac
fi
```

`strata host show ID --json` returns the same record at any time.

**What `--wait` needs, and when it stops.** `--wait` needs a controller
that reports `settled` (the same Strata package as the CLI). An older
controller's record has no `settled`: `--wait` stops at once with a
compatibility error (exit 2) instead of guessing from the state; `strata
host show` still works. `--wait` also stops with exit 2, changing nothing
(the build carries on; query it with `strata host show ID`), when:
`--timeout` (for example `--timeout 30m`) runs out ("timed out after …:
not a build result"); the connection or the controller fails; you
interrupt it; or the root release can't progress in this controller run
(below). A timeout is never exit 1.

**When a journal write fails (`journal-refused`).** If a write to a
build's journal fails in a way that can't prove whether the record was
stored (a write or fsync error, `head.json` not replaceable, or the file
changed size behind the controller), the controller stops recording
anything for that build in this run: no compensating `FAILED` record, no
root removed or created, no resolve or recover-root for it, and the
journal files are left as they are. New builds are refused
(`refused-orphan-build`, admission reason `journal-refused`) whatever the
build's state. `strata host show` prints `Journal: REFUSED …`
(`--json`: `journal: {state: "refused", reason}`; not stored in
`record.json`), and `--wait` stops (exit 2) rather than report a result.
Fix the cause (for example free disk space), then restart the
controller: startup recovery reads the build from its files and settles
it. After a crash between a record's write and its head file's update,
startup recovery adopts that record (it checks it, flushes the journal
and repairs `head.json`; nothing is rewritten or recorded twice) before
anything else. If that repair fails, recovery stops and host builds stay
unavailable until a restart repairs it (look for "adopting the journal
record beyond head.json" in the controller's log, and fix the cause, for
example a full disk). `journal: {state: "metadata-degraded"}` (a record
not yet adopted) is therefore not expected while the controller serves;
should it appear, it blocks admission (`journal-metadata-degraded`).
(Before R-S slice 4 it was informational and blocked nothing.) `corrupt`
is `journal-corrupt` as before.

**When a root release fails.** The release runs after the outcome and
records itself in the build's journal. If that write fails (a full or
failing disk), the outcome stays what it is, the release stays `pending`
and nothing claims it completed. Such a failure also leaves the build's
journal **refused** for the rest of the controller run (below), so new
builds are blocked (`journal-refused`) until the controller restarts and
its startup recovery completes the release. (Before R-S slice 3 new
builds were still admitted here.) `strata host show` adds a `Release:` line (`--json`:
`rootReleaseDiagnostic`) with what this controller run knows; it isn't
stored, because the journal may be what failed:

| Condition | Meaning |
|---|---|
| `running` | the release is running: wait |
| `failed` | it failed before anything was removed: every root still protects its path |
| `uncertain` | its start was recorded but not its end: some of its links may already be removed (that release was allowed), the others are kept |
| `awaiting-recovery` | nothing is releasing it in this run; every root is kept |
| `incomplete` | links that couldn't be removed are kept (also recorded in the journal) |

The error, if any, is shown, and logged by the controller ("host build
root release failed"). What to do: fix the cause (free disk space,
`journalctl -u strata-controller`), then restart the controller
(`systemctl restart strata-controller`): its startup recovery finishes the
same release, from what the journal records, without removing anything
twice. **Don't remove roots, links under the controller's state
directory, or store paths by hand** to make a release "complete": the
journal can't account for that. If the controller's startup recovery of
host builds itself fails, host builds are off until it succeeds (the
commands say so; the reason is in the controller's log).

The build roots of the 3 most recent `SUCCEEDED` builds are kept; older
ones are released, so their outputs can be garbage-collected.

Members of `strata-operators` (and root) may use these commands; every
request is audited (caller UID, request, status, refusal code, build ID)
and the build's journal records who started, resolved or recovered it.

### Exit codes

The exit code alone doesn't identify a failed build: exit 1 also means
that the request itself failed or was refused, before any build existed.
Automation should read the `--json` record (`state`, `settled`,
`rootRelease`) whenever it gets one.

| Exit | `strata host build --wait` | `strata host build` (no `--wait`) | `show`, `history`, `resolve`, `recover-root` |
|---|---|---|---|
| `0` | the build `SUCCEEDED` (its root release may be `incomplete`: see `rootRelease`) | accepted (`PENDING`): not a build result | done (`resolve`: resolved; the build stays `UNCERTAIN`) |
| `1` | the build is `FAILED` (a build error, or a refusal after acceptance: the record names its code), **or** the build request failed before acceptance: refused (`409` with its code, for example `busy`), host builds not enabled (`404`), the controller unreachable, or another error reply (`400`, `5xx`, including `503` while it shuts down); no build was created then, and no record is printed | the request was refused or failed (as for `--wait`); nothing was started | refused or failed (`resolve`: also `not-established` or `interrupted`; the conditions are printed) |
| `2` | waiting stopped without a settled result: `--timeout`, an interrupt, a lost connection or controller error while polling, an older or malformed controller reply, or a root release that can't progress; the build continues. Also an invalid invocation (usage error), before anything is sent | invalid invocation (usage error), before anything is sent | invalid invocation (usage error) |
| `3` | the build is `UNCERTAIN` (resolved or not) | — | — |

With `--wait`, standard error says which case ended it ("refused: …",
"stopped waiting (…)", or the request's error). With `--json`, standard
output is the record when waiting ended on one (settled, or a root release
that can't progress), and empty otherwise.

## Limitations

- **No deployment** (M4). `differs` is reported, not corrected; a build
  only prepares the system in the store.
- **New flake inputs can't be evaluated:** a commit that changes
  `flake.lock` needs inputs that aren't on the host, and evaluation has no
  network. It fails with "changes flake.lock … apply it with nixos-rebuild
  first". Fetching inputs is M4.
- Configurations that need import-from-derivation can't be evaluated.
- Evaluation reads `/run/current-system` and `/run/booted-system` from
  the controller; in M4 the agent reports them.

## API

On the controller's socket (`/run/strata/controller.sock`):

| Request | Reply |
|---|---|
| `GET /api/v1/nodes` | `[{"id": "<node>"}]` |
| `GET /api/v1/nodes/{node}/configuration` | The status: target, latest evaluation, desired system, observed systems, `configurationDrift`, `bootState` |
| `POST /api/v1/nodes/{node}/configuration/evaluate` | `202` with the evaluation (running); `409` while one runs; `404` for another node |
| `POST /api/v1/nodes/{node}/builds` (with `hostBuild.enable`) | `202` with the build summary (`PENDING`); `409` with the refusal code (`busy`, `refused-orphan-build`, `refused-target-state`, `stale`, …); `503 unavailable` while the controller shuts down (nothing created; retry after it restarts) |
| `GET /api/v1/nodes/{node}/builds[?limit=N&before=ID]`, `GET …/builds/{id}` | Build summaries, newest first; one build's record |
| `POST …/builds/{id}/resolve`, `POST …/builds/{id}/recover-root` | See [building](#building); `409` with the reason when not possible; resolve: `503 interrupted` when a controller shutdown interrupted it (resolve again); both: `503 unavailable` while the controller shuts down (nothing started); recover-root: `409 busy` also while older builds' roots are being released (retry) |

The build routes and fields follow the
[design addendum §13](../architecture/host-build-design-addendum.md#13-api-and-cli-i6).
