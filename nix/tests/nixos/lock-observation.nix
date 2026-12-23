# NixOS VM test: the stage 5b-3 lock observation (T4,
# docs/architecture/host-build-design-addendum.md §8) in the real
# controller sandbox and during real builds.
#
#   hv01 - Strata host with the controller service (gitops enabled).
#
# The real Go implementation (internal/hostbuild ObserveT4 over
# internal/hostbuild/lockobs) is driven by the test-only tools/lockprobe,
# run *as strata-controller.service itself*: a runtime drop-in replaces only
# ExecStart, Type and Restart, so every sandbox property, including
# SystemCallFilter and ProtectProc=invisible, is the unit's own. Builds run
# through the nix-daemon as an ordinary user. Root records /proc/locks in
# parallel as ground truth. Nothing here wires the observer into Strata's
# build execution, and the VM store (overlayfs) is not physical ext4 (P1).
{ self, pkgs }:
let
  inherit (pkgs) lib busybox;
  hvKernel = "${pkgs.linuxPackages.kernel}";
  lockprobe = pkgs.buildGoModule {
    pname = "strata-lockprobe";
    version = "0";
    inherit (self.packages.${pkgs.stdenv.hostPlatform.system}.strata) src;
    vendorHash = null;
    subPackages = [ "tools/lockprobe" ];
    env.CGO_ENABLED = "0";
    doCheck = false;
  };
  drvs = pkgs.writeText "lockprobe-drvs.nix" ''
    { nonce ? "0" }:
    let
      bb = builtins.storePath "${busybox}";
      mk = name: outputs: script: derivation {
        name = "lockprobe-''${name}-''${nonce}";
        system = builtins.currentSystem;
        builder = "''${bb}/bin/sh";
        args = [ "-c" script ];
        PATH = "''${bb}/bin";
        inherit outputs;
      };
    in rec {
      regular = mk "regular" [ "out" ] "sleep 6; echo regular > $out";
      symlink = mk "symlink" [ "out" ] "sleep 6; ln -s ''${bb} $out";
      mo = mk "mo" [ "out" "dev" ] "sleep 6; echo mo > $out; ln -s ''${bb} $dev";
      dep = mk "dep" [ "out" ] "sleep 8; echo dep > $out";
      top = mk "top" [ "out" ] "cat ''${dep} > $out; sleep 1";
    }
  '';
in
pkgs.testers.runNixOSTest {
  name = "strata-lock-observation";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
      users.users.builder.isNormalUser = true;
      system.extraDependencies = [ busybox ];
      # Test-only kernel declarations that disagree with the running kernel
      # (N35); the real one is /etc/strata/kernel-identity.json.
      environment.etc."strata-test/kernel-other-package.json".text = builtins.toJSON {
        schema = "strata-kernel-identity/1";
        release = "6.18.64";
        machine = "x86_64";
        package = "${busybox}";
      };
      environment.etc."strata-test/kernel-other-release.json".text = builtins.toJSON {
        schema = "strata-kernel-identity/1";
        release = "6.18.65";
        machine = "x86_64";
        package = "/nix/store/qpbd6dabgk9zhg2i8f47shfkl89i5ag4-linux-6.18.64";
      };
      # Offline: builds never substitute.
      nix.settings.substituters = lib.mkForce [ ];
      virtualisation = {
        cores = 2;
        memorySize = 2048;
      };
      networking.interfaces.eth1 = {
        ipv4.addresses = lib.mkForce [ ];
        ipv6.addresses = lib.mkForce [ ];
      };
      strata = {
        enable = true;
        node.id = "hv01";
        agent.enable = true;
        compute.enable = true;
        gitops = {
          enable = true;
          # Never reachable: the controller's synchronization is irrelevant.
          repository = "https://git.invalid/hv01.git";
          trustedSigners = [
            "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl alice"
          ];
        };
      };
    };

  testScript = ''
    import json, shlex, collections

    hv = hv01
    PROBE = "${lib.getExe' lockprobe "lockprobe"}"
    DRVS = "${drvs}"
    UNIT = "strata-controller.service"
    DROPIN = "/run/systemd/system/strata-controller.service.d/zz-lockprobe.conf"
    OUT = "/run/lockprobe/out.jsonl"
    SANDBOX_PROPS = ("User,Group,NoNewPrivileges,CapabilityBoundingSet,AmbientCapabilities,"
                     "SystemCallFilter,SystemCallArchitectures,SystemCallErrorNumber,ProtectProc,"
                     "ProtectSystem,ProtectHome,PrivateTmp,PrivateDevices,ProtectKernelTunables,"
                     "ProtectKernelModules,ProtectKernelLogs,ProtectControlGroups,ProtectClock,"
                     "ProtectHostname,RestrictNamespaces,RestrictRealtime,RestrictSUIDSGID,"
                     "LockPersonality,RestrictAddressFamilies,MemoryMax,TasksMax,UMask")

    def props():
        return hv.succeed(f"systemctl show {UNIT} -p {SANDBOX_PROPS}")

    def run_probe(args, block=True, extra=""):
        """Run lockprobe as strata-controller.service itself (all sandbox properties kept;
        `extra` adds test-only properties such as PrivatePIDs=yes)."""
        hv.succeed(f"systemctl stop {UNIT}; systemctl reset-failed {UNIT} || true")
        conf = ("[Service]\nType=oneshot\nRestart=no\nExecStart=\n"
                f"ExecStart={PROBE} {args}\nStandardOutput=truncate:{OUT}\nStandardError=journal\n{extra}")
        hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(conf)} > {DROPIN} && systemctl daemon-reload")
        if not block:
            hv.succeed(f"systemctl start --no-block {UNIT}")
            hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx activating")
            return None
        st, _ = hv.execute(f"systemctl start {UNIT}")
        assert st == 0, hv.succeed(f"journalctl -u {UNIT} -n 30 --no-pager; systemctl status {UNIT} || true")
        return [json.loads(l) for l in hv.succeed(f"cat {OUT}").splitlines() if l.strip()]

    def wait_probe():
        hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -Eqx 'inactive|failed'", timeout=120)
        res = hv.succeed(f"systemctl show -p Result --value {UNIT}").strip()
        assert res == "success", (res, hv.succeed(f"journalctl -u {UNIT} -n 30 --no-pager"))
        return [json.loads(l) for l in hv.succeed(f"cat {OUT}").splitlines() if l.strip()]

    def store_dev():
        maj, mnr = hv.succeed("mountpoint -d /nix/store").strip().split(":")
        return int(maj), int(mnr)

    def truth_start():
        hv.succeed("systemd-run --unit=lock-truth --collect -p Environment=PATH=/run/current-system/sw/bin /bin/sh -c "
                   + shlex.quote("while :; do echo \"T $(date +%s%N)\"; cat /proc/locks; echo \"E $(date +%s%N)\"; sleep 0.02; done > /run/lockprobe/truth.log"))

    def truth_stop():
        hv.succeed("systemctl stop lock-truth")
        snaps: list[tuple[int, int, set[tuple[int, int, int]]]] = []
        t0: int | None = None
        held: set[tuple[int, int, int]] = set()
        for line in hv.succeed("cat /run/lockprobe/truth.log").splitlines():
            if line.startswith("T "):
                t0, held = int(line[2:]), set()
            elif line.startswith("E ") and t0 is not None:
                snaps.append((t0, int(line[2:]), held))
                t0 = None
            elif t0 is not None:
                f = line.split()
                dev = f[6] if f[1] == "->" else f[5]
                mj, mn, ino = dev.split(":")
                held.add((int(mj, 16), int(mn, 16), int(ino)))
        return snaps

    def analyse(name, samples, snaps, sdev):
        """Every sample bracketed by root snapshots that both show a planned lock
        held (same device and inode) must report it held and T4 not established."""
        stats, violations, seen_held = collections.Counter(), [], set()
        for s in samples:
            o = s["obs"]
            stats["established" if o["established"] else o["reason"].split(":")[0]] += 1
            for l in o.get("locks") or []:
                if l["held"]:
                    seen_held.add(l["path"])
            before = [x for x in snaps if x[1] < s["startNs"]]
            after = [x for x in snaps if x[0] > s["endNs"]]
            if not before or not after:
                continue
            for l in o.get("locks") or []:
                k = (sdev[0], sdev[1], l["inode"])
                if l["present"] and k in before[-1][2] and k in after[0][2] and (o["established"] or not l["held"]):
                    violations.append((s["startNs"], l["path"], o["reason"]))
        print(f"{name}: {len(samples)} samples, {len(snaps)} truth snapshots; {dict(stats)}; held seen: {sorted(seen_held)}")
        assert not violations, violations[:5]
        return stats, seen_held

    def instantiate(attr, nonce):
        drv = hv.succeed(f"runuser -u builder -- nix-instantiate {DRVS} -A {attr} --argstr nonce {nonce}").strip()
        outs = hv.succeed(f"nix-store -q --outputs {drv}").split()
        return drv, outs

    def build(drv):
        t0 = int(hv.succeed("date +%s%N"))
        st, out = hv.execute(f"runuser -u builder -- nix-store --realise '{drv}!out' 2>&1")
        t1 = int(hv.succeed("date +%s%N"))
        assert st == 0, out
        return t0, t1

    def lifecycle(name, attr, plan_outputs, nonce, seconds=25):
        drv, outs = instantiate(attr, nonce)
        plan = plan_outputs(outs) if callable(plan_outputs) else outs
        truth_start()
        run_probe(f"observe -loop {seconds}s -interval 50ms /nix/store " + " ".join(plan), block=False)
        pid = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
        status = hv.succeed(f"grep -E '^(Uid|Seccomp|NoNewPrivs):' /proc/{pid}/status")
        print(f"{name}: probe process {pid} status:\n{status}")
        assert "Seccomp:\t2" in status and "NoNewPrivs:\t1" in status, status
        hv.succeed("sleep 1")
        t0, t1 = build(drv)
        samples = wait_probe()
        snaps = truth_stop()
        sdev = store_dev()
        assert samples[0]["obs"]["storeMountDev"] in ("", f"{sdev[0]}:{sdev[1]}"), samples[0]
        stats, held = analyse(name, samples, snaps, sdev)
        during = [s for s in samples if s["startNs"] > t0 and s["endNs"] < t1]
        est_during = sum(1 for s in during if s["obs"]["established"])
        print(f"{name}: {len(during)} samples while the client ran, {est_during} established")
        last = samples[-1]["obs"]
        print(f"{name}: final observation: {last['established']} ({last['reason']})")
        return samples, stats, held, plan, outs

    start_all()
    hv.wait_for_unit("multi-user.target")
    hv.succeed("mkdir -p /run/lockprobe && chmod 0755 /run/lockprobe")

    with subtest("probe runs as the real controller unit, with its seccomp filter and ProtectProc=invisible"):
        before = props()
        run_probe("census /nix/store none.lock")
        after = props()
        print(after)
        assert before == after, (before, after)
        assert "ProtectProc=invisible" in after and "User=strata-controller" in after, after
        assert "SystemCallFilter=" in after and "NoNewPrivileges=yes" in after, after
        hv.fail(f"journalctl -u {UNIT} --no-pager | grep -E 'status=31/SYS|code=killed'")

    with subtest("statx and O_PATH|O_NOFOLLOW of the store in the sandbox"):
        r = run_probe("census /nix/store none.lock")[0]
        print(r)
        st = r["store"]
        assert st["Mask"] & 0x1101 == 0x1101, st          # TYPE|INO|MNT_ID
        assert st["Mode"] & 0o170000 == 0o040000, st       # directory
        assert r["locks"][0]["Missing"], r
        sdev = store_dev()
        assert r["storeDev"] == f"{sdev[0]}:{sdev[1]}", (r, sdev)
        root_ino = int(hv.succeed("stat -c %i /nix/store"))
        assert st["Ino"] == root_ino, (st, root_ino)
        print("store stx_dev", st["Dev"], "mount maj:min", r["storeDev"])

    with subtest("denied and error cases in the sandbox"):
        hv.succeed("ln -sfn /nix/store /run/lockprobe/store-link; touch /run/lockprobe/file; "
                   "mkdir -p -m 0700 /run/lockprobe/private; "
                   "mkdir -p -m 0755 /run/lockprobe/fake; ln -sfn /etc/hostname /run/lockprobe/fake/sym.lock; "
                   "mkdir -p /run/lockprobe/fake/dir.lock; touch /run/lockprobe/fake/reg.lock")
        cases = [
            ("store directory is a symlink", "census /run/lockprobe/store-link x.lock", ("ELOOP", "ENOTDIR")),
            ("store directory missing", "census /run/lockprobe/absent x.lock", ("ENOENT",)),
            ("store directory is a file", "census /run/lockprobe/file x.lock", ("ENOTDIR",)),
            ("lock in an unsearchable directory", "census /run/lockprobe/private x.lock", ("EACCES",)),
        ]
        for name, args, errnos in cases:
            r = run_probe(args)[0]
            print(name, r)
            assert r.get("errno") in errnos, (name, r)
        r = run_probe("census /run/lockprobe/fake sym.lock dir.lock reg.lock missing.lock")[0]
        print("types", r)
        modes = [l["Mode"] & 0o170000 for l in r["locks"]]
        assert modes[:3] == [0o120000, 0o040000, 0o100000] and r["locks"][3]["Missing"], r
        # Through ObserveT4: symlink and directory at L(o) are refused.
        hv.succeed("ln -sfn /etc/hostname /run/lockprobe/fake/0123456789abcdfghijklmnpqrsvwxyz-sym.lock; "
                   "mkdir -p /run/lockprobe/fake/0123456789abcdfghijklmnpqrsvwxyz-dir.lock")
        for base, reason in [("sym", "not a regular file"), ("dir", "not a regular file")]:
            o = run_probe(f"observe /run/lockprobe/fake /nix/store/0123456789abcdfghijklmnpqrsvwxyz-{base}")[0]["obs"]
            print(base, o)
            assert not o["established"] and reason in o["reason"], o
        o = run_probe("observe /run/lockprobe/private /nix/store/0123456789abcdfghijklmnpqrsvwxyz-x")[0]["obs"]
        print("unsearchable", o)
        assert not o["established"] and "permission denied" in o["reason"], o
        hv.fail(f"journalctl -u {UNIT} --no-pager | grep -E 'status=31/SYS'")

    with subtest("idle store: established, /proc/locks a single read"):
        _, outs = instantiate("regular", "idle")
        o = run_probe("observe /nix/store " + " ".join(outs))[0]["obs"]
        print(o)
        assert o["established"] and o["procLocksBytes"] < 4096, o

    with subtest("L1: regular output, held during the build, released after"):
        samples, stats, held, plan, outs = lifecycle("L1 regular", "regular", None, "l1")
        assert outs[0] + ".lock" in held, held
        assert samples[-1]["obs"]["established"], samples[-1]

    with subtest("L2: symbolic-link output"):
        samples, stats, held, plan, outs = lifecycle("L2 symlink", "symlink", None, "l2")
        assert outs[0] + ".lock" in held, held
        assert samples[-1]["obs"]["established"], samples[-1]
        assert hv.succeed(f"test -L {outs[0]} && readlink -f {outs[0]}").strip() != outs[0]

    with subtest("multiple outputs, only out requested: dev's lock observed too"):
        samples, stats, held, plan, outs = lifecycle("multi", "mo", None, "mo")
        assert len(outs) == 2 and all(o + ".lock" in held for o in outs), (outs, held)
        assert samples[-1]["obs"]["established"], samples[-1]

    with subtest("L3: dependency build, top-level lock absent: D13 blocks"):
        samples, stats, held, plan, outs = lifecycle("L3 dependency", "top", None, "l3", seconds=30)
        assert any("(D13)" in s["obs"]["reason"] for s in samples), stats
        assert samples[-1]["obs"]["established"], samples[-1]

    with subtest("census churn on the store device: D13 blocks while an entry persists; repeats"):
        # NixOS mounts /nix/store read-only outside the daemon, so lock
        # *existing* store files (flock(2) needs no write access): X is held
        # 5 s then released 2 s, repeatedly; Y and Z churn every ~30 ms.
        X = "${busybox}/bin/busybox"
        Y = DRVS
        Z = PROBE
        sdev = store_dev()
        x_key = (sdev[0], sdev[1], int(hv.succeed(f"stat -c %i {X}")))
        _, outs = instantiate("regular", "churn")
        truth_start()
        hv.succeed("systemd-run --unit=lock-hold --collect -p Environment=PATH=/run/current-system/sw/bin /bin/sh -c "
                   + shlex.quote(f"while :; do flock -s {X} -c 'sleep 5'; sleep 2; done"))
        hv.succeed("systemd-run --unit=lock-churn --collect -p Environment=PATH=/run/current-system/sw/bin /bin/sh -c "
                   + shlex.quote(f"while :; do flock -s {Y} -c 'sleep 0.03'; flock -s {Z} -c 'sleep 0.02'; done"))
        run_probe("observe -loop 15s -interval 10ms /nix/store " + " ".join(outs), block=False)
        samples = wait_probe()
        hv.succeed("systemctl stop lock-churn lock-hold")
        snaps = truth_stop()
        stats, _ = analyse("churn", samples, snaps, sdev)
        with_x = sum(1 for sn in snaps if x_key in sn[2])
        assert with_x > 0 and with_x < len(snaps), (with_x, len(snaps))
        d13_violations = []
        for smp in samples:
            before = [x for x in snaps if x[1] < smp["startNs"]]
            after = [x for x in snaps if x[0] > smp["endNs"]]
            if before and after and x_key in before[-1][2] and x_key in after[0][2] and smp["obs"]["established"]:
                d13_violations.append(smp["startNs"])
        print(f"churn: X held in {with_x}/{len(snaps)} truth snapshots; D13 violations {len(d13_violations)}")
        assert not d13_violations, d13_violations[:5]
        assert any("(D13)" in smp["obs"]["reason"] for smp in samples), stats
        assert any(smp["obs"]["established"] for smp in samples), stats

    with subtest("oversize /proc/locks: not established; established again after release"):
        hv.succeed("mkdir -p /run/lockprobe/many && for i in $(seq 120); do "
                   "systemd-run --unit=hold-$i --collect -p Environment=PATH=/run/current-system/sw/bin flock /run/lockprobe/many/$i -c 'sleep 600'; done")
        hv.wait_until_succeeds("test $(wc -l < /proc/locks) -ge 120")
        size = int(hv.succeed("cat /proc/locks | wc -c"))
        _, outs = instantiate("regular", "oversize")
        o = run_probe("observe /nix/store " + " ".join(outs))[0]["obs"]
        print(size, o)
        assert not o["established"] and ("more than one read" in o["reason"] or "page" in o["reason"]), o
        hv.succeed("for i in $(seq 120); do systemctl stop hold-$i; done")
        o = run_probe("observe /nix/store " + " ".join(outs))[0]["obs"]
        print(o)
        assert o["established"], o

    INIT_PID_NS = 0xEFFFFFFC
    VERIFIED_BUILD_ID = "4c9e95a93b62e51e32666b026a5b77da8a4b63ed"

    with subtest("N35: running kernel identity in the sandbox matches the declaration and the support list"):
        e = run_probe("env")[0]
        print(e)
        assert e["release"] == "6.18.64" and e["machine"] == "x86_64", e
        assert e["buildId"] == VERIFIED_BUILD_ID, e
        assert e["hostKernel"]["package"] == "${hvKernel}", e
        assert e["hostKernel"]["release"] == "6.18.64", e
        root_notes_id = hv.succeed("od -An -tx1 -v /sys/kernel/notes | tr -d ' \\n'")
        assert VERIFIED_BUILD_ID in root_notes_id, "root's /sys/kernel/notes lacks the build-id"

    with subtest("N35: a declaration that disagrees with the running kernel refuses T4"):
        _, outs = instantiate("regular", "n35")
        for decl, reason in [("/etc/strata-test/kernel-other-package.json", "not in the verified support list"),
                             ("/etc/strata-test/kernel-other-release.json", "differs from the host's declared"),
                             ("/run/lockprobe/absent.json", "host kernel identity unavailable")]:
            o = run_probe(f"observe -host-kernel {decl} /nix/store " + " ".join(outs))[0]["obs"]
            print(decl, o)
            assert not o["established"] and reason in o["reason"], (decl, o)
        hv.succeed("cp /etc/strata/kernel-identity.json /run/lockprobe/copy.json")
        o = run_probe("observe -host-kernel /run/lockprobe/copy.json /nix/store " + " ".join(outs))[0]["obs"]
        print("copy outside the store", o)
        assert not o["established"] and "host kernel identity unavailable" in o["reason"], o

    with subtest("N36: the controller unit is in the initial PID namespace; its /proc is that namespace's"):
        e = run_probe("env")[0]
        print(e)
        assert e["pidNsIno"] == INIT_PID_NS and e["pidNsMagic"] == 0x6e736673 and e["procMagic"] == 0x9fa0, e
        assert e["procSelf"] == str(e["getpid"]) and e["nspid"] == str(e["getpid"]), e
        root_ns = hv.succeed("stat -L -c %i /proc/1/ns/pid").strip()
        assert int(root_ns) == INIT_PID_NS, root_ns

    # A planned lock in a scratch "store" held by root, for the visibility cases.
    BASE = "0123456789abcdfghijklmnpqrsvwxyz-n36"
    hv.succeed(f"mkdir -p -m 0755 /run/lockprobe/n36 && touch /run/lockprobe/n36/{BASE}.lock")
    n36_ino = int(hv.succeed(f"stat -c %i /run/lockprobe/n36/{BASE}.lock"))

    def holder_start(unit, cmd):
        hv.succeed(f"systemd-run --unit={unit} --collect -p Environment=PATH=/run/current-system/sw/bin {cmd}")
        hv.wait_until_succeeds(f"grep -q ':{n36_ino} ' /proc/locks")

    with subtest("N36: a controller in a nested PID namespace can't see a held lock, and T4 is refused"):
        holder_start("n36-hold", f"flock /run/lockprobe/n36/{BASE}.lock -c 'sleep 600'")
        assert hv.succeed(f"grep -c ':{n36_ino} ' /proc/locks").strip() == "1"
        e = run_probe("env", extra="PrivatePIDs=yes\n")[0]
        print("nested env", e)
        assert e["pidNsIno"] != INIT_PID_NS, e
        view = run_probe("proclocks", extra="PrivatePIDs=yes\n")[0]
        nested_seen = [x for x in (view.get("entries") or []) if x["Inode"] == n36_ino]
        print(f"nested view: {len(view.get('entries') or [])} entries, {len(nested_seen)} for the held lock; root sees 1")
        assert nested_seen == [], view
        o = run_probe(f"observe /run/lockprobe/n36 /nix/store/{BASE}", extra="PrivatePIDs=yes\n")[0]["obs"]
        print("nested observe", o)
        assert not o["established"] and "PID namespace visibility (N36)" in o["reason"], o
        o = run_probe(f"observe /run/lockprobe/n36 /nix/store/{BASE}")[0]["obs"]
        print("initial-namespace observe", o)
        assert not o["established"] and o["locks"][0]["held"], o
        hv.succeed("systemctl stop n36-hold")

    with subtest("N36: a lock owner in a child PID namespace is visible to the controller"):
        holder_start("n36-child", f"unshare --pid --fork --mount-proc flock /run/lockprobe/n36/{BASE}.lock -c 'sleep 600'")
        pid = hv.succeed("systemctl show -p MainPID --value n36-child").strip()
        child_ns = hv.succeed("for p in $(pgrep -f 'sleep 600'); do stat -L -c %i /proc/$p/ns/pid; done | sort -u").split()
        print("holder namespaces", child_ns, "unit pid", pid)
        assert any(int(x) != INIT_PID_NS for x in child_ns), child_ns
        o = run_probe(f"observe /run/lockprobe/n36 /nix/store/{BASE}")[0]["obs"]
        print(o)
        assert not o["established"] and o["locks"][0]["held"], o
        hv.succeed("systemctl stop n36-child")
        o = run_probe(f"observe /run/lockprobe/n36 /nix/store/{BASE}")[0]["obs"]
        assert o["established"], o

    with subtest("N36: nix-daemon (and its workers) in a private PID namespace: locks still seen held"):
        hv.succeed("mkdir -p /run/systemd/system/nix-daemon.service.d && "
                   "printf '[Service]\\nPrivatePIDs=yes\\n' > /run/systemd/system/nix-daemon.service.d/zz-pidns.conf && "
                   "systemctl daemon-reload && systemctl restart nix-daemon.socket nix-daemon.service")
        hv.wait_for_unit("nix-daemon.service")
        dpid = hv.succeed("systemctl show -p MainPID --value nix-daemon.service").strip()
        dns = int(hv.succeed(f"stat -L -c %i /proc/{dpid}/ns/pid"))
        print("daemon pid", dpid, "pid ns", hex(dns))
        assert dns != INIT_PID_NS, dns
        samples, stats, held, plan, outs = lifecycle("daemon in a private PID namespace", "regular", None, "pidns")
        assert outs[0] + ".lock" in held, held
        assert samples[-1]["obs"]["established"], samples[-1]
        hv.succeed("rm /run/systemd/system/nix-daemon.service.d/zz-pidns.conf && systemctl daemon-reload && "
                   "systemctl restart nix-daemon.socket nix-daemon.service")

    # Adversarial N36 case: a procfs instance associated with a *child* PID
    # namespace, presented as /proc to an observer whose active namespace is
    # the initial one. The production Source (literal "/proc") is run
    # unchanged; root only prepares the mount namespace and drops to the
    # controller's UID with setpriv (no controller unit, so no seccomp: the
    # point is which procfs instance /proc is).
    with subtest("N36 adversarial: child-namespace procfs as /proc for an initial-namespace observer"):
        hv.succeed("systemd-run --unit=pfs-child --collect -p Environment=PATH=/run/current-system/sw/bin "
                   "unshare --pid --fork sleep 601")
        hv.wait_until_succeeds("pgrep -x -f 'sleep 601'")
        cpid = hv.succeed("pgrep -x -f 'sleep 601'").split()[0]
        cns = int(hv.succeed(f"stat -L -c %i /proc/{cpid}/ns/pid"))
        assert cns != INIT_PID_NS, cns
        hv.succeed(f"mkdir -p /run/lockprobe/childproc && mount -t proc -o pidns=/proc/{cpid}/ns/pid proc /run/lockprobe/childproc")
        listing = hv.succeed("ls /run/lockprobe/childproc | grep -E '^[0-9]+$' | sort -n | tr '\\n' ' '")
        root_self = hv.execute("readlink /run/lockprobe/childproc/self")
        print(f"child procfs: pid dirs [{listing}]; root's readlink self there: {root_self}")
        assert root_self[0] != 0, "an initial-namespace task resolved self in the child procfs"
        holder_start("pfs-hold", f"flock /run/lockprobe/n36/{BASE}.lock -c 'sleep 600'")

        def observer(args):
            cmd = ("unshare --mount --propagation private sh -c "
                   + shlex.quote("mount --bind /run/lockprobe/childproc /proc && exec setpriv --reuid strata-controller "
                                 f"--regid strata-controller --clear-groups {PROBE} {args}"))
            st, out = hv.execute(cmd)
            print(f"observer {args}: exit {st}: {out.strip()}")
            assert st == 0, out
            return json.loads(out.strip().splitlines()[-1])

        view = observer("proclocks")
        seen = [x for x in (view.get("entries") or []) if x["Inode"] == n36_ino]
        root_view = int(hv.succeed(f"grep -c ':{n36_ino} ' /proc/locks"))
        print(f"held lock: root's /proc/locks {root_view}, child procfs {len(seen)} of {len(view.get('entries') or [])} entries")
        assert root_view == 1 and seen == [], view
        e = observer("env")
        assert "error" in e and "self" in e["error"], e
        o = observer(f"observe /run/lockprobe/n36 /nix/store/{BASE}")["obs"]
        assert not o["established"] and "can't be read" in o["reason"], o
        assert o["procLocksBytes"] == 0 and o["locks"] is None, o
        # Control: the same observer setup with the ordinary /proc sees the lock held.
        st, out = hv.execute("setpriv --reuid strata-controller --regid strata-controller --clear-groups "
                             f"{PROBE} observe /run/lockprobe/n36 /nix/store/{BASE}")
        o = json.loads(out.strip().splitlines()[-1])["obs"]
        print("control (initial procfs)", o)
        assert not o["established"] and o["locks"][0]["held"], o

        # Inverse arrangement: an observer in a child namespace with the
        # initial namespace's procfs (no --mount-proc).
        st, out = hv.execute("unshare --pid --fork setpriv --reuid strata-controller --regid strata-controller "
                             f"--clear-groups {PROBE} observe /run/lockprobe/n36 /nix/store/{BASE}")
        o = json.loads(out.strip().splitlines()[-1])["obs"]
        print("child observer, initial procfs", o)
        assert not o["established"] and "not in the initial PID namespace" in o["reason"], o

        # The same child procfs given to the real controller unit in place of /proc.
        r = run_probe("env", extra="BindReadOnlyPaths=/run/lockprobe/childproc:/proc\n")
        print("controller unit with BindReadOnlyPaths=childproc:/proc:", r)
        if r and "error" in r[0]:
            o = run_probe(f"observe /run/lockprobe/n36 /nix/store/{BASE}",
                          extra="BindReadOnlyPaths=/run/lockprobe/childproc:/proc\n")[0]["obs"]
            print("controller unit observe", o)
            assert not o["established"], o
        else:
            print("systemd kept its own procfs at /proc for the unit (bind not effective); env:", r)
            assert r[0]["pidNsIno"] == INIT_PID_NS and r[0]["procSelf"] == str(r[0]["getpid"]), r
        hv.succeed("systemctl stop pfs-hold pfs-child; umount /run/lockprobe/childproc")

    hv.fail(f"journalctl -u {UNIT} --no-pager | grep -E 'status=31/SYS'")
  '';
}
