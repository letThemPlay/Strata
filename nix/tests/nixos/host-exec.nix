# NixOS VM test: host build realization of PR 5b (design addendum §2, §2.1,
# §5.5, §6, §8, §9, §12; stage 5b-6): the start gate, the build-client
# monitor, T1 (Path A; Path B after a controller kill), the T2–T4 window,
# the build root, the evidence commit, the terminal classification, D10.
#
# The test-only driver tools/execprobe (built with -tags faultinject) runs
# as strata-controller.service itself. Its `prepare` command stands in for
# the 5b-7 workflow (journal, plan, input roots, BUILDING, FINAL_CHECK).
# Between scenarios that leave an unresolved UNCERTAIN build (which blocks
# admission until a resolution, not implemented before 5b-7), the
# controller's build state is reset (test harness only).
{ self, pkgs }:
let
  inherit (pkgs) lib busybox;
  # hostexec.MaxMonitorLog (256 << 20 bytes): the monitor's stream bound.
  maxMonitorLog = 268435456;
  # The in-window fault point (hostexec.FaultWindowObservation, S8-MON6).
  windowFault = "exec-window-after-observation";
  execprobe = pkgs.buildGoModule {
    pname = "strata-execprobe";
    version = "0";
    inherit (self.packages.${pkgs.stdenv.hostPlatform.system}.strata) src;
    vendorHash = null;
    subPackages = [ "tools/execprobe" ];
    tags = [ "faultinject" ];
    env.CGO_ENABLED = "0";
    doCheck = false;
  };
  drvs = pkgs.writeText "execprobe-drvs.nix" ''
    { nonce ? "0" }:
    let
      bb = builtins.storePath "${busybox}";
      mk = name: script: derivation {
        inherit name;
        system = builtins.currentSystem;
        builder = "''${bb}/bin/sh";
        args = [ "-c" script ];
      };
    in rec {
      dep = mk "exec-dep-''${nonce}" "echo dep > $out";
      top = mk "exec-top-''${nonce}" "''${bb}/bin/cat ''${dep} > $out";
      slow = mk "exec-slow-''${nonce}" "''${bb}/bin/sleep 12; ''${bb}/bin/cat ''${dep} > $out";
      fail = mk "exec-fail-''${nonce}" "echo failing; exit 1";
      # S8-MON3: a builder printing 72000 lines of 4000 bytes (288 MB of
      # build log; with the client's internal-json framing about 293 MB),
      # beyond the monitor's real bound (hostexec.MaxMonitorLog, 256 MiB).
      loud = derivation {
        name = "exec-loud-''${nonce}";
        system = builtins.currentSystem;
        builder = "''${bb}/bin/sh";
        line = builtins.concatStringsSep "" (builtins.genList (_: "x") 4000);
        # It reads dep, so dep is a rooted input of its plan.
        args = [ "-c" "''${bb}/bin/cat ''${dep} > /dev/null; ''${bb}/bin/yes \"$line\" | ''${bb}/bin/head -n 72000; ''${bb}/bin/cat ''${dep} > $out" ];
      };
    }
  '';
in
pkgs.testers.runNixOSTest {
  name = "strata-host-exec";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
      users.users.builder.isNormalUser = true;
      system.extraDependencies = [ busybox ];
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
          repository = "https://git.invalid/hv01.git";
          trustedSigners = [
            "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl alice"
          ];
          nixAttestation.enable = true;
        };
      };
    };

  testScript =
    { nodes, ... }:
    let
      hv = nodes.hv01;
    in
    ''
      import json, shlex, itertools

      hv = hv01
      PROBE = "${lib.getExe' execprobe "execprobe"}"
      DRVS = "${drvs}"
      NIXPKG = "${hv.nix.package.out}"
      SYSTEMCTL = "${hv.systemd.package}/bin/systemctl"
      UNIT = "strata-controller.service"
      DROPIN = "/run/systemd/system/strata-controller.service.d/zz-execprobe.conf"
      RUN = "/run/execprobe"
      OUT = RUN + "/out.jsonl"
      STATE = "/var/lib/strata-controller"
      ids = itertools.count(1)

      def ep(args, fault=None, expect_kill=False, block=True, action=None):
          """execprobe as strata-controller.service itself."""
          hv.succeed(f"systemctl stop {UNIT}; systemctl reset-failed {UNIT} || true; rm -f {OUT}")
          env = f"Environment=STRATA_FAULTPOINT={fault}\n" if fault else ""
          env += f"Environment=STRATA_FAULTPOINT_ACTION={action}\n" if action else ""
          conf = ("[Service]\nType=oneshot\nRestart=no\nExecStart=\n"
                  f"ExecStart={PROBE} -nix-package {NIXPKG} -systemctl {SYSTEMCTL} -window 20s {args}\n"
                  f"StandardOutput=truncate:{OUT}\nStandardError=journal\n{env}")
          hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(conf)} > {DROPIN} && systemctl daemon-reload")
          if not block:
              hv.succeed(f"systemctl start --no-block {UNIT}")
              return None
          st, _ = hv.execute(f"systemctl start {UNIT}")
          if expect_kill:
              res = hv.succeed(f"systemctl show -p Result --value {UNIT}").strip()
              assert st != 0 and res == "signal", (st, res)
              return None
          assert st == 0, hv.succeed(f"journalctl -u {UNIT} -n 40 --no-pager")
          return json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])

      def inst(nonce, attr):
          return hv.succeed(f"runuser -u builder -- nix-instantiate {DRVS} --argstr nonce {nonce} -A {attr}").strip()

      def out_of(drv):
          return hv.succeed(f"nix-store --query --outputs {drv}").split()[0]

      def valid(p):
          return hv.execute(f"nix-store --check-validity {p}")[0] == 0

      def deletable(p):
          st, _ = hv.execute(f"nix-store --delete {p} 2>&1")
          return st == 0

      def new_id():
          return f"hb-20261130T12{next(ids):04d}Z-abcdef"

      def target(drv, bid):
          t = {"repository": "https://git.invalid/hv01.git", "branch": "main", "pinned": False,
               "commit": "1" * 40, "tree": "2" * 40, "flakeLock": "3" * 40, "node": "hv01",
               "evaluationTarget": 'nixosConfigurations."hv01".config.system.build.toplevel',
               "targetEpoch": "vm-epoch", "targetGeneration": 1, "drvPath": drv, "outPath": out_of(drv),
               "evaluationClient": CLIENT}
          path = f"{RUN}/{bid}.json"
          hv.succeed(f"printf %s {shlex.quote(json.dumps(t))} > {path} && chmod 0644 {path}")
          return path

      def prepare(drv):
          bid = new_id()
          r = ep(f"prepare {bid} {target(drv, bid)}")
          assert "error" not in r, r
          return bid

      def records(bid):
          return ep(f"status {bid}")["records"]

      def admission():
          return ep("admission")["admission"]

      def payload(bid, typ):
          """The payload of the last record of type typ."""
          found = None
          for line in hv.succeed(f"cat {STATE}/builds/{bid}/journal").splitlines():
              body = json.loads(line.rsplit(" sha256:", 1)[0])
              if body["type"] == typ:
                  found = body["payload"]
          return found

      def gate_pid(bid):
          g = payload(bid, "GATE")
          return g["pid"] if g else None

      def is_invocation(s):
          return isinstance(s, str) and len(s) == 32 and all(c in "0123456789abcdef" for c in s)

      def daemon_saw(pid):
          """Whether nix-daemon accepted a connection from pid."""
          return hv.execute(f"journalctl -u nix-daemon.service --no-pager | grep -q 'accepted connection from pid {pid},'")[0] == 0

      def reset():
          """Test harness only: a fresh controller build state."""
          hv.succeed(f"systemctl stop {UNIT} || true; rm -rf {STATE}/builds {STATE}/gcroots")

      start_all()
      hv.wait_for_unit("multi-user.target")
      hv.succeed("systemctl start nix-daemon.service")
      hv.wait_until_succeeds("test -s /run/strata-nix-attest/config.json")
      hv.succeed(f"mkdir -p {RUN} && chmod 0755 {RUN}")
      CLIENT = hv.succeed("readlink -f /run/current-system/sw/bin/nix").strip()

      def setup(n):
          dep = inst(n, "dep")
          hv.succeed(f"runuser -u builder -- nix-store --realise {dep}")
          return dep

      with subtest("success: gate, monitor, Path A, self-exit, T4, build root; SUCCEEDED built"):
          setup("s")
          top = inst("s", "top")
          bid = prepare(top)
          r = ep(f"realize {bid}")
          print("RESULT success:", json.dumps(r))
          assert "error" not in r and r["classification"]["state"] == "SUCCEEDED" and r["classification"]["outcome"] == "built", r
          recs = records(bid)
          tail = recs[recs.index("FINAL_CHECK") + 1:]
          print("RESULT success records:", tail)
          assert tail[:3] == ["ROOT_INTENT", "GATE", "GATE_RELEASED"], tail
          assert "EVIDENCE" in tail and "TERMINAL" in tail and tail.index("EVIDENCE") < tail.index("TERMINAL"), tail
          assert valid(out_of(top)) and not deletable(out_of(top)), "the build root does not protect the output"
          ev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/evidence/1.json"))
          print("RESULT success evidence: T1", ev["client"]["t1"]["path"], "T2", ev["termination"]["t2"], "T4", ev["termination"]["t4"],
                "monitor", ev["monitor"]["status"], ev["monitor"]["buildStarts"], "observations", len(ev["observations"]))
          assert admission()["state"] == "open", admission()

      with subtest("empty build set: refused before the build-root intent and the gate (N51); T4 unchanged"):
          bid = prepare(top)
          before = records(bid)
          r = ep(f"realize {bid}")
          print("RESULT empty:", json.dumps(r))
          assert r.get("emptyBuildSet") is True and r.get("precondition") is True and r.get("code", "") == "", r
          assert r["classification"]["state"] == "", r
          assert records(bid) == before and before[-1] == "FINAL_CHECK", (before, records(bid))
          hv.fail(f"test -e {STATE}/gcroots/builds/{bid}")
          hv.fail(f"test -e {STATE}/builds/{bid}/monitor.log")
          hv.fail(f"test -e {STATE}/builds/{bid}/evidence")
          assert valid(out_of(top))
          # 5b-7 never gets here (it records the no-op itself); the test
          # harness settles the BUILDING build by the accepted startup rule
          # for "no GATE": FAILED interrupted-before-build, never SUCCEEDED.
          ep(f"recover {bid}")
          st = ep(f"status {bid}")
          assert "interrupted-before-build" in json.dumps(st) and "SUCCEEDED" not in json.dumps(st), st
          assert admission()["state"] == "open", admission()

      with subtest("build failure: FAILED build-failed; roots released"):
          f = inst("f", "fail")
          bid = prepare(f)
          r = ep(f"realize {bid}")
          print("RESULT failure:", json.dumps(r["classification"]))
          assert r["classification"]["state"] == "FAILED" and r["classification"]["outcome"] == "build-failed", r
          assert admission()["state"] == "open"

      with subtest("gate: killed before GATE → Nix never started; FAILED interrupted-before-build"):
          top2 = inst("g1", "top"); setup("g1")
          bid = prepare(top2)
          ep(f"realize {bid}", fault="gate-after-start", expect_kill=True)
          assert "GATE" not in records(bid)
          r = ep(f"recover {bid}")
          print("RESULT gate-after-start:", json.dumps(r["realization"]), records(bid)[-3:])
          assert "interrupted-before-build" in json.dumps(ep(f"status {bid}")), ep(f"status {bid}")
          assert not valid(out_of(top2)) and admission()["state"] == "open"

      with subtest("gate: killed after the durable GATE, before release → Nix never started; UNCERTAIN"):
          top3 = inst("g2", "top"); setup("g2")
          bid = prepare(top3)
          ep(f"realize {bid}", fault="gate-after-record", expect_kill=True)
          pid = gate_pid(bid)
          assert pid and not daemon_saw(pid), f"nix-daemon saw a connection from the gated pid {pid}"
          assert not valid(out_of(top3))
          r = ep(f"recover {bid}")
          print("RESULT gate-after-record:", json.dumps(r["realization"]))
          c = r["realization"]["classification"]
          assert c["state"] == "UNCERTAIN" and c["outcome"] == "controller-restart", r
          assert r["realization"]["pathB"]["Established"], r
          # N50: GATE carries the starting controller invocation (systemd's
          # InvocationID of strata-controller.service, verified before
          # GATE); recovery compares it with the unit's current one.
          g, pb = payload(bid, "GATE"), payload(bid, "PATH_B")
          print("RESULT N50:", g["invocation"], pb["invocation"], pb["unitInvocation"], pb["b1"])
          assert is_invocation(g["invocation"]) and g["pid"] > 0 and g["startTicks"] > 0 and g["bootId"], g
          assert pb["recordedInvocation"] == g["invocation"] and pb["invocation"] == pb["unitInvocation"], pb
          assert pb["invocation"] != g["invocation"] and pb["b1"] and pb["b2"], pb
          adm = admission()
          assert adm["state"] == "blocked" and adm["blockingBuild"] == bid, adm
          again = ep(f"recover {bid}")
          assert again["realization"]["decision"] == "terminal-unchanged", again
          reset()

      with subtest("killed between the evidence file and EVIDENCE: the file is ignored, recovery commits its own (J, 5b-8b)"):
          setup("ev")
          topev = inst("ev", "top")
          bid = prepare(topev)
          ep(f"realize {bid}", fault="exec-after-evidence-file", expect_kill=True)
          assert "EVIDENCE" not in records(bid), records(bid)
          stray = hv.succeed(f"sha256sum < {STATE}/builds/{bid}/evidence/1.json").split()[0]
          r = ep(f"recover {bid}")
          print("RESULT evidence-file-without-record:", json.dumps(r["realization"]))
          assert "error" not in r, r
          c = r["realization"]["classification"]
          assert c["state"] == "UNCERTAIN" and c["outcome"] == "controller-restart", r
          ev = payload(bid, "EVIDENCE")
          assert ev["n"] == 2, ev  # never the stray file's number
          assert hv.succeed(f"sha256sum < {STATE}/builds/{bid}/evidence/1.json").split()[0] == stray
          recs = records(bid)
          assert recs.count("EVIDENCE") == 1 and recs.index("PATH_B") < recs.index("EVIDENCE") < recs.index("TERMINAL"), recs
          adm = admission()
          assert adm["state"] == "blocked" and adm["blockingBuild"] == bid, adm
          reset()

      with subtest("MON4: controller killed mid-build while the monitor runs → Path B; UNCERTAIN controller-restart; blocks admission"):
          dep = setup("k")
          slow = inst("k", "slow")
          bid = prepare(slow)
          bdir = f"{STATE}/builds/{bid}"
          mlog = f"{bdir}/monitor.log"

          def jtypes():
              return [json.loads(l.rsplit(" sha256:", 1)[0])["type"] for l in hv.succeed(f"cat {bdir}/journal").splitlines()]

          def slow_build_ids():
              """Activity ids of type-105 build starts of slow's derivation,
              and the ids stopped, in the raw stream the monitor has read."""
              starts, stops = set(), set()
              for l in hv.succeed(f"cat {mlog} 2>/dev/null || true").splitlines():
                  if not l.startswith("@nix "):
                      continue
                  try:
                      rec = json.loads(l[5:])
                  except ValueError:
                      continue
                  if rec.get("action") == "start" and rec.get("type") == 105 and (rec.get("fields") or [None])[0] == slow:
                      starts.add(rec["id"])
                  elif rec.get("action") == "stop":
                      stops.add(rec["id"])
              return starts, stops

          ep(f"realize {bid}", block=False)
          hv.wait_until_succeeds(f"grep -q GATE_RELEASED {bdir}/journal")
          # The monitor is reading the stream: monitor.log (written by the
          # monitor's read loop, line by line, before each record is
          # processed) holds the start of slow's build (it sleeps 12 s).
          hv.wait_until_succeeds(f"grep -q '\"type\":105' {mlog}", timeout=60)
          started, _ = slow_build_ids()
          assert started, "the monitor has not read slow's build start"
          before_kill = jtypes()
          assert "CLIENT_EXIT" not in before_kill and "MONITOR" not in before_kill, before_kill
          hv.succeed(f"systemctl kill --signal=KILL {UNIT}")
          hv.wait_until_succeeds(f"! systemctl is-active {UNIT}")
          assert hv.succeed(f"systemctl show -p Result --value {UNIT}").strip() == "signal"

          # Durable state at the kill: during monitoring, before the
          # client's exit; the stream was cut mid-build (slow's build start
          # has no stop); no monitor result, no window, no evidence.
          at_kill = jtypes()
          print("RESULT MON4 records at the kill:", at_kill)
          tail = at_kill[at_kill.index("FINAL_CHECK") + 1:]
          assert tail == ["ROOT_INTENT", "GATE", "GATE_RELEASED"], tail
          started, stopped = slow_build_ids()
          assert started and not (started & stopped), ("the monitored build finished before the kill", started, stopped)
          hv.fail(f"test -e {bdir}/evidence")
          mlog_sha = hv.succeed(f"sha256sum {mlog}").split()[0]

          r = ep(f"recover {bid}")
          print("RESULT controller killed:", json.dumps(r["realization"]))
          assert "error" not in r, r
          assert r["realization"]["decision"] == "uncertain-controller-restart", r
          c = r["realization"]["classification"]
          assert c["state"] == "UNCERTAIN" and c["outcome"] == "controller-restart", r
          after = jtypes()[len(at_kill):]
          print("RESULT MON4 records after recovery:", after)
          assert after[:4] == ["PATH_B", "EVIDENCE", "TERMINAL", "STATE"], after
          assert "CLIENT_EXIT" not in jtypes() and "MONITOR" not in jtypes(), "MON4 kills during the build, before the client's exit"
          # The partial monitor.log is neither completed evidence nor
          # classified: Path B evidence carries no monitor result, no
          # observations, no termination; recovery leaves the log as it was.
          n = payload(bid, "EVIDENCE")["n"]
          ev = json.loads(hv.succeed(f"cat {bdir}/evidence/{n}.json"))
          assert ev["controllerRestartedBeforeEvidenceComplete"] is True and ev["client"]["t1"]["path"] == "B", ev
          assert ev.get("monitor") is None and not ev.get("observations") and ev.get("termination") is None, ev
          assert hv.succeed(f"sha256sum {mlog}").split()[0] == mlog_sha, "recovery changed monitor.log"
          t = payload(bid, "TERMINAL")
          assert (t["state"], t["outcome"], t["evidence"]) == (c["state"], c["outcome"], n), (t, c, n)
          # Roots kept (UNCERTAIN): no release; the input stays protected.
          assert "ROOTS_RELEASE_INTENT" not in jtypes()
          assert valid(out_of(dep)) and not deletable(out_of(dep)), "input root lost"
          if valid(out_of(slow)):
              assert not deletable(out_of(slow)), "build output not protected"
          assert admission()["state"] == "blocked"
          # No retry: one GATE; a second recovery changes nothing.
          before = jtypes()
          r2 = ep(f"recover {bid}")
          assert r2["realization"]["decision"] == "terminal-unchanged", r2
          assert [x for x in jtypes() if x in ("GATE", "EVIDENCE", "TERMINAL")] == [x for x in before if x in ("GATE", "EVIDENCE", "TERMINAL")]
          assert jtypes().count("GATE") == 1 and payload(bid, "TERMINAL") == t
          reset()

      with subtest("MON6: controller killed inside the T2–T4 window → Path B; the window's observations establish nothing"):
          dep = setup("w")
          topw = inst("w", "top")
          bid = prepare(topw)
          ep(f"realize {bid}", fault="${windowFault}", action="pause", block=False)
          journal = f"{STATE}/builds/{bid}/journal"
          hv.wait_until_succeeds(f"grep -q CLIENT_EXIT {journal}", timeout=120)
          main = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
          # Stopped at the fault point, which is hit only inside the
          # realization window (unit test TestWindowFaultPoint).
          hv.wait_until_succeeds(f"grep -q '^State:.*T' /proc/{main}/status", timeout=60)
          assert hv.succeed(f"readlink /proc/{main}/exe").strip().endswith("/bin/execprobe")
          assert "STRATA_FAULTPOINT=${windowFault}" in hv.succeed(f"tr '\\0' '\\n' < /proc/{main}/environ")

          def jtypes():
              return [json.loads(l.rsplit(" sha256:", 1)[0])["type"] for l in hv.succeed(f"cat {journal}").splitlines()]

          # Durable state inside the window: the client's exit and the
          # monitor's final record (both before the window) and nothing
          # after it (no build-root completion, no evidence). MON4's kill
          # (during the build) has no CLIENT_EXIT.
          inside = jtypes()
          print("RESULT MON6 records inside the window:", inside)
          tail = inside[inside.index("FINAL_CHECK") + 1:]
          assert tail == ["ROOT_INTENT", "GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR"], tail
          assert payload(bid, "MONITOR")["event"].startswith("final: complete"), payload(bid, "MONITOR")
          hv.fail(f"test -e {STATE}/builds/{bid}/evidence")
          gpid = gate_pid(bid)
          assert hv.execute(f"test -e /proc/{gpid}")[0] != 0, "the build client is still running"

          # Kill the stopped controller inside the window.
          hv.succeed(f"kill -KILL {main}")
          # A oneshot unit whose main process dies by a signal ends "failed".
          hv.wait_until_succeeds(f"! systemctl is-active {UNIT}", timeout=60)
          assert hv.succeed(f"systemctl show -p Result --value {UNIT}").strip() == "signal"
          assert hv.execute(f"test -e /proc/{main}")[0] != 0, "the controller survived the kill"
          assert jtypes() == inside, "records were written after the in-window kill"
          hv.fail(f"test -e {STATE}/builds/{bid}/evidence")

          # Startup recovery: Path B; UNCERTAIN controller-restart.
          r = ep(f"recover {bid}")
          print("RESULT MON6 recovery:", json.dumps(r["realization"]))
          assert "error" not in r, r
          assert r["realization"]["decision"] == "uncertain-controller-restart", r
          c = r["realization"]["classification"]
          assert c["state"] == "UNCERTAIN" and c["outcome"] == "controller-restart", c
          after = jtypes()[len(inside):]
          print("RESULT MON6 records after recovery:", after)
          assert after[:4] == ["PATH_B", "EVIDENCE", "TERMINAL", "STATE"], after
          assert jtypes().count("GATE") == 1 and "SUCCEEDED" not in json.dumps(payload(bid, "TERMINAL"))
          # The committed evidence is Path B's: no window observation and no
          # termination from the killed invocation; TERMINAL is its
          # classification.
          n = payload(bid, "EVIDENCE")["n"]
          ev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/evidence/{n}.json"))
          assert ev["controllerRestartedBeforeEvidenceComplete"] is True, ev
          assert not ev.get("observations") and ev.get("termination") is None, ev
          assert ev["client"]["t1"]["path"] == "B", ev["client"]["t1"]
          t = payload(bid, "TERMINAL")
          assert (t["state"], t["outcome"], t["evidence"]) == (c["state"], c["outcome"], n), (t, c, n)
          assert payload(bid, "PATH_B")["recordedInvocation"] != payload(bid, "PATH_B")["invocation"]
          print("RESULT MON6 PATH_B:", json.dumps(payload(bid, "PATH_B")))

          # Roots kept (UNCERTAIN): the input root and the build root.
          assert "ROOTS_RELEASE_INTENT" not in jtypes()
          assert valid(out_of(dep)) and not deletable(out_of(dep)), "input root lost"
          assert valid(out_of(topw)) and not deletable(out_of(topw)), "build output not protected"
          # Admission blocked by the unresolved UNCERTAIN build; a second
          # recovery changes nothing and never re-runs the build.
          assert admission()["state"] == "blocked"
          before = jtypes()
          r2 = ep(f"recover {bid}")
          assert r2["realization"]["decision"] == "terminal-unchanged", r2
          assert [x for x in jtypes() if x in ("GATE", "EVIDENCE", "TERMINAL")] == [x for x in before if x in ("GATE", "EVIDENCE", "TERMINAL")]
          assert jtypes().count("GATE") == 1
          reset()

      with subtest("MON3: a real build's client stream exceeds the monitor bound → killed, monitor incomplete, never SUCCEEDED"):
          dep = setup("o")
          loud = inst("o", "loud")
          bid = prepare(loud)
          bdir = f"{STATE}/builds/{bid}"
          LIMIT = ${toString maxMonitorLog}

          def jtypes():
              return [json.loads(l.rsplit(" sha256:", 1)[0])["type"] for l in hv.succeed(f"cat {bdir}/journal").splitlines()]

          def monitor_events():
              return [json.loads(l.rsplit(" sha256:", 1)[0])["payload"]["event"] for l in hv.succeed(f"cat {bdir}/journal").splitlines()
                      if json.loads(l.rsplit(" sha256:", 1)[0])["type"] == "MONITOR"]

          r = ep(f"realize {bid}")
          print("RESULT MON3 realization:", json.dumps(r))
          assert "error" not in r, r
          c = r["classification"]
          # Row 3: the monitor is not complete → UNCERTAIN monitor-incomplete.
          assert (c["state"], c["outcome"], c["row"]) == ("UNCERTAIN", "monitor-incomplete", 3), c
          recs = jtypes()
          tail = recs[recs.index("FINAL_CHECK") + 1:]
          print("RESULT MON3 records:", tail)
          assert tail[:4] == ["ROOT_INTENT", "GATE", "GATE_RELEASED", "CLIENT_EXIT"], tail
          assert "EVIDENCE" in tail and "TERMINAL" in tail and recs.count("GATE") == 1, tail
          # The real reader saw the build and overflowed: the client was
          # killed by the monitor; monitor.log stops at the bound (within
          # one 64 KiB read) while the evidence's hash covers the whole,
          # longer stream.
          ev = json.loads(hv.succeed(f"cat {bdir}/evidence/1.json"))
          mon = ev["monitor"]
          size = int(hv.succeed(f"stat -c %s {bdir}/monitor.log"))
          logsha = hv.succeed(f"sha256sum {bdir}/monitor.log").split()[0]
          events = monitor_events()
          print("RESULT MON3 monitor:", mon["status"], "kill:", ev["killReason"], "log bytes:", size, "bound:", LIMIT, "events:", events)
          print("RESULT MON3 client exit:", json.dumps(payload(bid, "CLIENT_EXIT")))
          assert hv.succeed(f"grep -c '\"type\":105' {bdir}/monitor.log").strip() != "0", "no build start was monitored"
          assert LIMIT - 65536 <= size <= LIMIT, (size, LIMIT)
          assert mon["evidenceSha256"] != logsha, "the stream did not continue past the logged bound"
          assert ev["killReason"] == "monitor-overflow", ev["killReason"]
          assert "monitor-overflow" in events and "kill: monitor-overflow" in events, events
          assert events[-1].startswith("final: incomplete"), events
          assert mon["status"] == "incomplete", mon["status"]
          assert payload(bid, "CLIENT_EXIT").get("signal"), "the client was not killed"
          # TERMINAL is the classification of the committed evidence.
          t = payload(bid, "TERMINAL")
          assert (t["state"], t["outcome"], t["evidence"]) == (c["state"], c["outcome"], 1), (t, c)
          assert payload(bid, "EVIDENCE")["n"] == 1
          # Roots kept (UNCERTAIN): no release; the input stays protected.
          assert "ROOTS_RELEASE_INTENT" not in recs
          assert hv.succeed(f"ls {STATE}/gcroots/inputs/{bid}/").strip(), "no input root links"
          assert valid(out_of(dep)) and not deletable(out_of(dep)), "input root lost"
          if valid(out_of(loud)):
              assert not deletable(out_of(loud)), "build output not protected"
          assert admission()["state"] == "blocked"
          # Recovery and inspection change nothing; no retry.
          r2 = ep(f"recover {bid}")
          assert r2["realization"]["decision"] == "terminal-unchanged", r2
          assert jtypes() == recs and payload(bid, "TERMINAL") == t, "recovery changed the journal"
          st = ep(f"status {bid}")
          assert jtypes() == recs and json.loads(hv.succeed(f"cat {bdir}/evidence/1.json")) == ev
          print("RESULT MON3 status:", json.dumps(st.get("report", {}))[:400])
          reset()

      with subtest("MON9: Nix's real build set lacks an approved derivation → missing list mismatch, killed, never SUCCEEDED"):
          # B is established by the planner while dep is not built, so
          # B = {dep, slow}. While the probe is stopped right after the
          # durable GATE (client held, Nix not started), another user
          # builds dep through the daemon. Nix itself then decides to
          # build only slow: its real "will be built" list differs from B.
          slowm = inst("m", "slow")
          depm = hv.succeed(f"nix-store --query --references {slowm} | grep -- '-exec-dep-m.drv$'").strip()
          assert not valid(out_of(depm))
          bid = prepare(slowm)
          bdir = f"{STATE}/builds/{bid}"
          plan = json.loads(hv.succeed(f"cat {bdir}/plan.json"))
          B = sorted(plan["buildSet"])
          print("RESULT MON9 approved B:", B)
          assert B == sorted([depm, slowm]), B

          def jtypes():
              return [json.loads(l.rsplit(" sha256:", 1)[0])["type"] for l in hv.succeed(f"cat {bdir}/journal").splitlines()]

          ep(f"realize {bid}", fault="gate-after-record", action="pause", block=False)
          hv.wait_until_succeeds(f"grep -q GATE {bdir}/journal", timeout=120)
          main = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
          hv.wait_until_succeeds(f"grep -q '^State:.*T' /proc/{main}/status")
          gpid = gate_pid(bid)
          assert gpid and not daemon_saw(gpid), "premise: the held client reached the daemon"
          hv.fail(f"grep -q GATE_RELEASED {bdir}/journal")
          hv.succeed(f"runuser -u builder -- nix-store --realise {depm}")
          assert valid(out_of(depm)), "premise: dep was not built"
          assert hv.succeed(f"grep ^State: /proc/{main}/status").split()[1] == "T", "premise: the probe resumed early"
          hv.succeed(f"kill -CONT {main}")
          hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx inactive", timeout=180)
          r = json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])
          print("RESULT MON9 realization:", json.dumps(r))
          assert "error" not in r, r
          c = r["classification"]

          # Nix's actual list, as the real monitor read it (monitor.log).
          lines = []
          for l in hv.succeed(f"cat {bdir}/monitor.log").splitlines():
              rec = json.loads(l[5:]) if l.startswith("@nix ") else {}
              if rec.get("action") == "msg":
                  lines.append(rec["msg"])
          i = next(k for k, m in enumerate(lines) if m.endswith("will be built:"))
          header = lines[i]
          listed = sorted(m[2:] for m in lines[i + 1:] if m.startswith("  /nix/store/"))
          starts = []
          for l in hv.succeed(f"cat {bdir}/monitor.log").splitlines():
              rec = json.loads(l[5:]) if l.startswith("@nix ") else {}
              if rec.get("action") == "start" and rec.get("type") == 105:
                  starts.append(rec["fields"][0])
          print("RESULT MON9 Nix list:", header, listed, "build starts:", starts)
          assert header == "this derivation will be built:" and listed == [slowm], (header, listed)
          assert listed != B and depm not in starts, (listed, B, starts)

          ev = json.loads(hv.succeed(f"cat {bdir}/evidence/1.json"))
          mon = ev["monitor"]
          print("RESULT MON9 monitor:", json.dumps({k: mon.get(k) for k in ("status", "missingListMatches", "violation", "buildStarts")}), "kill:", ev["killReason"])
          assert mon["missingListMatches"] is False, mon
          assert "differs from the approved build set" in mon["violation"] and slowm in mon["violation"], mon["violation"]
          assert ev["killReason"] == "violation", ev["killReason"]
          assert payload(bid, "CLIENT_EXIT").get("signal"), "the client was not killed"

          # Never SUCCEEDED; the row follows from the committed evidence:
          # output valid → 6; termination not established → 7; else 8.
          assert c["state"] != "SUCCEEDED", c
          term = ev["termination"]
          established = all(term[k]["established"] for k in ("t2", "t3", "t4"))
          if ev["output"]["valid"]:
              want = ("UNCERTAIN", "completion-not-observed", 6)
          elif not established:
              want = ("UNCERTAIN", "termination-unproven", 7)
          else:
              want = ("FAILED", "policy-violation", 8)
          print("RESULT MON9 classification:", c, "expected from evidence:", want)
          assert (c["state"], c["outcome"], c["row"]) == want, (c, want)
          t = payload(bid, "TERMINAL")
          assert (t["state"], t["outcome"], t["evidence"]) == (c["state"], c["outcome"], 1), (t, c)

          recs = jtypes()
          tail = recs[recs.index("FINAL_CHECK") + 1:]
          print("RESULT MON9 records:", tail)
          assert recs.count("GATE") == 1, recs
          if c["state"] == "FAILED":
              # FAILED: the root release follows TERMINAL; admission open.
              assert tail.index("TERMINAL") < tail.index("ROOTS_RELEASE_INTENT") < tail.index("ROOTS_RELEASED"), tail
              assert admission()["state"] == "open"
          else:
              # UNCERTAIN: every root kept; admission blocked.
              assert "ROOTS_RELEASE_INTENT" not in recs
              assert hv.succeed(f"ls {STATE}/gcroots/inputs/{bid}/").strip()
              assert admission()["state"] == "blocked"
          assert not valid(out_of(slowm)) or not deletable(out_of(slowm))
          # Recovery and inspection change nothing; no retry.
          r2 = ep(f"recover {bid}")
          assert r2["realization"]["decision"] == "terminal-unchanged", r2
          ep(f"status {bid}")
          assert jtypes() == recs and payload(bid, "TERMINAL") == t
          assert json.loads(hv.succeed(f"cat {bdir}/evidence/1.json")) == ev
          reset()

      with subtest("MON12: the T4 kernel-support guard (N35) refuses every observation of a real build → T4 not established, never SUCCEEDED"):
          dep = setup("g")
          topg = inst("g", "top")
          bid = prepare(topg)
          bdir = f"{STATE}/builds/{bid}"
          decl = "/etc/strata/kernel-identity.json"
          orig_link = hv.succeed(f"readlink {decl}").strip()
          real = json.loads(hv.succeed(f"cat {decl}"))
          rel, mach = hv.succeed("uname -r").strip(), hv.succeed("uname -m").strip()
          # The module's declaration matches the running kernel (the success
          # subtest established T4 with it).
          assert (real["release"], real["machine"]) == (rel, mach), (real, rel, mach)
          # A well-formed, root-owned store declaration of the same release
          # and machine but another kernel package (a custom kernel
          # reporting the same release): uname matches, the verified
          # support list doesn't. Only N35's support-list check refuses.
          fake_pkg = "/nix/store/00000000000000000000000000000000-linux-" + rel + "-unverified"
          fake = {"schema": "strata-kernel-identity/1", "release": rel, "machine": mach, "package": fake_pkg}
          hv.succeed(f"mkdir -p /run/mon12 && printf %s {shlex.quote(json.dumps(fake))} > /run/mon12/kernel-identity.json")
          fake_path = hv.succeed("nix-store --add /run/mon12/kernel-identity.json").strip()
          assert hv.succeed(f"stat -c '%U %a %F' {fake_path}").strip() == "root 444 regular file"
          refusal = f"kernel support (N35): kernel {rel} ({mach}, {fake_pkg}) is not in the verified support list"

          def jtypes():
              return [json.loads(l.rsplit(" sha256:", 1)[0])["type"] for l in hv.succeed(f"cat {bdir}/journal").splitlines()]

          hv.succeed(f"ln -sfn {fake_path} {decl}")
          try:
              r = ep(f"realize {bid}")
          finally:
              hv.succeed(f"ln -sfn {orig_link} {decl}")
          assert hv.succeed(f"readlink {decl}").strip() == orig_link and json.loads(hv.succeed(f"cat {decl}")) == real
          print("RESULT MON12 realization:", json.dumps(r))
          assert "error" not in r, r
          c = r["classification"]

          ev = json.loads(hv.succeed(f"cat {bdir}/evidence/1.json"))
          term, obs = ev["termination"], ev["observations"]
          print("RESULT MON12 termination:", json.dumps(term))
          print("RESULT MON12 observations:", len(obs), "first T4:", json.dumps(obs[0]["t4"]), "span s:", obs[0]["at"], obs[-1]["at"])
          # The real guard refused every observation, with its own reason;
          # T4 is recorded not established; T1–T3 independently established.
          assert term["t4"]["established"] is False and term["t4"]["reason"] == refusal, term["t4"]
          assert len(obs) > 1 and all(o["t4"]["established"] is False and o["t4"]["reason"] == refusal for o in obs), obs[:2]
          assert term["t2"]["established"] and term["t3"]["established"] and term["t2"]["reason"].startswith("self-exit"), term
          assert ev["client"]["t1"]["path"] == "A" and ev["client"]["t1"]["exit"]["code"] == 0, ev["client"]["t1"]
          assert ev["monitor"]["status"] == "complete" and ev["monitor"]["missingListMatches"] is True and not ev["monitor"]["violation"], ev["monitor"]
          assert ev["output"]["valid"] is True and ev["root"]["verified"] is True, (ev["output"], ev["root"])
          # The classifier contract for this evidence: success fails on SC4
          # alone; the output is valid → row 6 UNCERTAIN
          # completion-not-observed (T4 unproven, so completion isn't).
          assert c["state"] != "SUCCEEDED", c
          assert (c["state"], c["outcome"], c["row"], c["reasons"]) == ("UNCERTAIN", "completion-not-observed", 6, ["SC4: T4 not established"]), c
          t = payload(bid, "TERMINAL")
          assert (t["state"], t["outcome"], t["evidence"]) == (c["state"], c["outcome"], 1), (t, c)

          # UNCERTAIN: every root kept, admission blocked, one GATE.
          recs = jtypes()
          print("RESULT MON12 records:", recs[recs.index("FINAL_CHECK") + 1:])
          assert recs.count("GATE") == 1 and "ROOTS_RELEASE_INTENT" not in recs, recs
          assert hv.succeed(f"ls {STATE}/gcroots/inputs/{bid}/").strip()
          assert valid(out_of(dep)) and not deletable(out_of(dep)), "input root lost"
          assert valid(out_of(topg)) and not deletable(out_of(topg)), "build output not protected"
          assert admission()["state"] == "blocked"
          # Startup recovery (with the module's declaration restored) and
          # inspection don't turn the refused T4 into success.
          r2 = ep(f"recover {bid}")
          assert r2["realization"]["decision"] == "terminal-unchanged", r2
          ep(f"status {bid}")
          assert jtypes() == recs and payload(bid, "TERMINAL") == t
          assert json.loads(hv.succeed(f"cat {bdir}/evidence/1.json")) == ev
          reset()

      with subtest("daemon restart mid-build: the old worker continues; UNCERTAIN daemon-restarted"):
          setup("d")
          slow = inst("d", "slow")
          bid = prepare(slow)
          ep(f"realize {bid}", block=False)
          hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal")
          # S8-R8 supporting evidence (executor level): the restart lands
          # while slow's builder runs (observed, not timed), the daemon's
          # identity changes, the client exits after it.
          hv.wait_until_succeeds("pgrep -f '[s]leep 12;'", timeout=60)
          inv0 = hv.succeed("systemctl show -p InvocationID --value nix-daemon.service").strip()
          assert '"CLIENT_EXIT"' not in hv.succeed(f"cat {STATE}/builds/{bid}/journal"), "the client already exited"
          hv.succeed("systemctl restart nix-daemon.service")
          t1 = int(hv.succeed("date +%s%3N").strip())
          inv1 = hv.succeed("systemctl show -p InvocationID --value nix-daemon.service").strip()
          hv.succeed("pgrep -f '[s]leep 12;'")  # the old worker's builder still runs
          assert is_invocation(inv0) and is_invocation(inv1) and inv0 != inv1, (inv0, inv1)
          hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx inactive", timeout=180)
          r = json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])
          print("RESULT daemon restarted:", json.dumps(r))
          c = r["classification"]
          print("RESULT daemon restarted outcome:", c["outcome"], c.get("reasons"))
          assert (c["state"], c["outcome"], c["row"]) == ("UNCERTAIN", "daemon-restarted", 4), r
          ev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/evidence/1.json"))
          assert ev["daemonInvocation"] == {"beforeStart": inv0, "afterExit": inv1}, ev["daemonInvocation"]
          assert ev["client"]["t1"]["path"] == "A" and ev["client"]["t1"]["exit"]["code"] == 0 and ev["output"]["valid"] is True, ev
          ce_at = None
          for line in hv.succeed(f"cat {STATE}/builds/{bid}/journal").splitlines():
              body = json.loads(line.rsplit(" sha256:", 1)[0])
              if body["type"] == "CLIENT_EXIT":
                  ce_at = body["at"] // 1_000_000
          assert ce_at is not None and ce_at >= t1, (ce_at, t1)
          assert valid(out_of(slow)) and payload(bid, "TERMINAL")["outcome"] == "daemon-restarted"
          assert admission()["state"] == "blocked"
          reset()

      with subtest("client killed from outside mid-build: never SUCCEEDED"):
          # S8-MON1 (Option A): an external SIGKILL of the real Nix client
          # (not issued by Strata) while the real daemon builds for it.
          # The committed evidence is hash-checked here and classified by
          # the production decoder and classifier (execprobe classify,
          # independent of the executor's TERMINAL); TERMINAL must equal
          # it; roots kept; admission blocked.
          dep = setup("c")
          slow = inst("c", "slow")
          bid = prepare(slow)
          bdir = f"{STATE}/builds/{bid}"
          # Daemon log position before this build's client exists: only
          # lines after it count (no stale line, no PID of another run or
          # subtest).
          mon1_cursor = hv.succeed("journalctl -u nix-daemon.service -n 0 --show-cursor --no-pager -q").strip().split("cursor: ", 1)[1]
          ep(f"realize {bid}", block=False)
          hv.wait_until_succeeds(f"grep -q GATE_RELEASED {bdir}/journal")
          gate = payload(bid, "GATE")
          pid = gate["pid"]
          hv.wait_until_succeeds(f"journalctl -u nix-daemon.service --after-cursor={shlex.quote(mon1_cursor)} --no-pager | grep -q 'accepted connection from pid {pid},'")
          mon1_accepted = hv.succeed(f"journalctl -u nix-daemon.service --after-cursor={shlex.quote(mon1_cursor)} --no-pager | grep 'accepted connection from pid {pid},'").strip()
          print("EVIDENCE MON1 daemon accepted connection (supporting, not committed evidence):", mon1_accepted)
          # Mid-build: slow's builder runs (it sleeps 12 s).
          hv.wait_until_succeeds("pgrep -f '[s]leep 12;'", timeout=60)
          # The PID about to be killed is this build's gated client, now
          # the real Nix client: GATE's start time and the executable.
          mon1_ticks = int(hv.succeed(f"cut -d' ' -f22 /proc/{pid}/stat").strip())
          mon1_exe = hv.succeed(f"readlink /proc/{pid}/exe").strip()
          print("EVIDENCE MON1 killed process:", pid, "startTicks", mon1_ticks, "GATE", json.dumps(gate), "exe", mon1_exe)
          assert mon1_ticks == gate["startTicks"], ("not the gated process", mon1_ticks, gate)
          assert mon1_exe == CLIENT, ("not the registered Nix client", mon1_exe, CLIENT)
          assert '"CLIENT_EXIT"' not in hv.succeed(f"cat {bdir}/journal"), "the client already exited"
          hv.succeed(f"kill -9 {pid}")
          hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx inactive", timeout=180)
          r = json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])
          print("RESULT client killed:", json.dumps(r["classification"]))
          assert r["classification"]["state"] != "SUCCEEDED" and not valid(out_of(slow)), r

          # The committed records.
          mon1_body = [json.loads(line.rsplit(" sha256:", 1)[0]) for line in hv.succeed(f"cat {bdir}/journal").splitlines()]
          mon1_kinds = [b["type"] for b in mon1_body]
          mon1_ce = [b for b in mon1_body if b["type"] == "CLIENT_EXIT"]
          mon1_mon = [[b["step"], b["payload"].get("event")] for b in mon1_body if b["type"] == "MONITOR"]
          print("RESULT MON1 records:", mon1_kinds[mon1_kinds.index("FINAL_CHECK") + 1:])
          print("RESULT MON1 CLIENT_EXIT:", json.dumps([b["payload"] for b in mon1_ce]), "MONITOR events:", json.dumps(mon1_mon))
          assert len(mon1_ce) == 1 and mon1_ce[0]["payload"] == {"signal": "killed"}, ("CLIENT_EXIT", mon1_ce)
          assert mon1_mon == [["realization", "final: complete "]], ("MONITOR events: want only the final complete status, no kill:", mon1_mon)
          mon1_evs = [b for b in mon1_body if b["type"] == "EVIDENCE"]
          mon1_terms = [b for b in mon1_body if b["type"] == "TERMINAL"]
          assert len(mon1_evs) == 1 and len(mon1_terms) == 1, ("EVIDENCE/TERMINAL records", mon1_kinds)
          mon1_e1, mon1_t1 = mon1_evs[0], mon1_terms[0]
          assert mon1_e1["step"] == "realization" and mon1_t1["step"] == "realization", (mon1_e1, mon1_t1)
          assert mon1_e1["payload"]["n"] == 1 and mon1_t1["payload"]["evidence"] == mon1_e1["payload"]["n"], (mon1_e1["payload"], mon1_t1["payload"])
          assert mon1_kinds.index("CLIENT_EXIT") < mon1_kinds.index("MONITOR") < mon1_kinds.index("EVIDENCE") < mon1_kinds.index("TERMINAL"), mon1_kinds

          # The committed evidence file: hash-checked against EVIDENCE, then
          # read (only after the check) and classified by production code.
          mon1_evf = f"{bdir}/evidence/{mon1_e1['payload']['n']}.json"
          mon1_sha = hv.succeed(f"sha256sum {mon1_evf}").split()[0]
          assert mon1_sha == mon1_e1["payload"]["sha256"], ("evidence file sha256", mon1_sha, "EVIDENCE", mon1_e1["payload"]["sha256"])
          mon1_cl = ep(f"classify {mon1_evf} {mon1_sha}")
          print("RESULT MON1 classify(committed evidence):", json.dumps(mon1_cl))
          assert "error" not in mon1_cl and mon1_cl["sha256"] == mon1_sha, mon1_cl
          ev = json.loads(hv.succeed(f"cat {mon1_evf}"))
          assert hv.succeed(f"sha256sum {mon1_evf}").split()[0] == mon1_sha, "evidence file changed while read"
          print("RESULT MON1 evidence: monitor", json.dumps(ev["monitor"]), "killReason", json.dumps(ev.get("killReason", "")),
                "t1", json.dumps(ev["client"]["t1"]), "output", json.dumps(ev["output"]), "termination", json.dumps(ev["termination"]))
          assert mon1_cl["monitor"]["status"] == "complete" and ev["monitor"]["status"] == "complete", ("monitor.status", mon1_cl["monitor"])
          assert mon1_cl["monitor"] == ev["monitor"], (mon1_cl["monitor"], ev["monitor"])
          assert not ev["monitor"].get("violation"), ev["monitor"]
          assert mon1_cl["killReason"] == "" and ev.get("killReason", "") == "", ("killReason (Strata issued no kill)", mon1_cl["killReason"])
          assert ev["client"]["t1"]["path"] == "A" and ev["client"]["t1"]["exit"] == {"code": None, "signal": "killed"}, ev["client"]["t1"]
          assert ev["output"]["valid"] is False, ev["output"]
          mon1_c = mon1_cl["classification"]
          assert (mon1_c["state"], mon1_c["outcome"], mon1_c["row"]) == ("UNCERTAIN", "unclassified", 12), ("Classify(committed evidence)", mon1_c)
          assert [mon1_t1["payload"]["state"], mon1_t1["payload"]["outcome"]] == [mon1_c["state"], mon1_c["outcome"]], ("TERMINAL", mon1_t1["payload"], "Classify", mon1_c)
          assert r["classification"] == mon1_c, ("Realize returned", r["classification"], "Classify(committed evidence)", mon1_c)
          assert "SUCCEEDED" not in json.dumps([b["payload"] for b in mon1_body if b["type"] in ("TERMINAL", "STATE")])

          # Safety: UNCERTAIN keeps every root; admission blocked by this build.
          assert "ROOTS_RELEASE_INTENT" not in mon1_kinds and "ROOTS_RELEASED" not in mon1_kinds, mon1_kinds
          assert hv.succeed(f"ls {STATE}/gcroots/inputs/{bid}/").strip(), "no input root links"
          assert valid(out_of(dep)) and not deletable(out_of(dep)), "input root lost"
          mon1_adm = admission()
          print("RESULT MON1 admission:", json.dumps(mon1_adm))
          assert mon1_adm["state"] == "blocked" and mon1_adm["blockingBuild"] == bid, mon1_adm
          # Recovery and inspection change nothing.
          mon1_r2 = ep(f"recover {bid}")
          assert mon1_r2["realization"]["decision"] == "terminal-unchanged", mon1_r2
          assert payload(bid, "TERMINAL") == mon1_t1["payload"] and admission()["state"] == "blocked"
          assert hv.succeed(f"sha256sum {mon1_evf}").split()[0] == mon1_sha
          reset()

      with subtest("refused before the gate: a frontier input lost after rooting (precondition)"):
          dep = setup("p")
          topp = inst("p", "top")
          bid = prepare(topp)
          hv.succeed(f"nix-store --delete --ignore-liveness {out_of(dep)}")
          r = ep(f"realize {bid}")
          print("RESULT precondition:", r.get("error", "")[:200])
          assert "precondition" in r.get("error", "") and "GATE" not in records(bid), r
          # Startup recovery settles it (no GATE: Nix never started).
          ep(f"recover {bid}")
          assert "interrupted-before-build" in json.dumps(ep(f"status {bid}")) and admission()["state"] == "open"

      with subtest("unexpected build activity: an unapproved derivation is detected, never SUCCEEDED"):
          dep = setup("u")
          top4 = inst("u", "top")
          bid = prepare(top4)
          # The approved build set is {top}. While the probe is stopped
          # right after the durable GATE (before release), root deletes the
          # rooted input (outside the threat model), so Nix also builds it.
          ep(f"realize {bid}", fault="gate-after-record", action="pause", block=False)
          hv.wait_until_succeeds(f"grep -q GATE {STATE}/builds/{bid}/journal", timeout=120)
          main = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
          hv.wait_until_succeeds(f"grep -q '^State:.*T' /proc/{main}/status")
          d = out_of(dep)
          gpid = gate_pid(bid)

          def snap(tag):
              # Read-only evidence (monotonic uptime first); never changes
              # the store, the roots or the processes.
              print(f"EVIDENCE {tag}:", hv.execute(
                  "cat /proc/uptime; "
                  f"echo valid=$(nix-store --check-validity {d} >/dev/null 2>&1 && echo yes || echo no); "
                  f"stat -c 'ino=%i dev=%d' {d} 2>&1; "
                  f"echo main=$(grep ^State: /proc/{main}/status 2>&1); "
                  f"echo gate=$(grep ^State: /proc/{gpid}/status 2>&1) exe=$(readlink /proc/{gpid}/exe 2>&1); "
                  f"nix-store -q --referrers {d} 2>&1; nix-store -q --roots {d} 2>&1; "
                  f"ls -l {STATE}/gcroots/inputs/{bid}/ 2>&1")[1])

          snap("before-delete")
          # The premise, part 1: the client is still held at the gate (the
          # gate process is alive and has not exec'd Nix; nothing reached
          # the daemon; no GATE_RELEASED). Before the faultpoint fix
          # (Increment 16) a self-directed SIGSTOP could let the probe run
          # past the fault point and release the gate before it stopped.
          gexe = hv.execute(f"readlink /proc/{gpid}/exe")[1].strip()
          gstate = hv.execute(f"grep ^State: /proc/{gpid}/status")[1].split()
          assert gexe.endswith("/bin/execprobe") and len(gstate) > 1 and gstate[1] in ("S", "D"), ("premise: the gate was released", gexe, gstate)
          assert gpid and not daemon_saw(gpid), "premise: the gated client reached the daemon before release"
          hv.fail(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal")
          st, out = hv.execute(f"nix-store --delete --ignore-liveness {d} 2>&1")
          print("EVIDENCE delete:", st, out.strip()[-600:])
          snap("after-delete")
          # The premise, part 2: the rooted input is gone
          # (by store validity and filesystem, not by the deletion's exit
          # status) while the controller is still stopped before release.
          assert st == 0 and not valid(d) and hv.execute(f"test -e {d}")[0] != 0, "premise: the input was not deleted"
          assert hv.succeed(f"grep ^State: /proc/{main}/status").split()[1] == "T", "premise: the controller resumed before the deletion"
          hv.succeed(f"kill -CONT {main}")
          hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx inactive", timeout=180)
          r = json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])
          print("RESULT unexpected build:", json.dumps(r))
          snap("after-realization")
          print("EVIDENCE records:", records(bid))
          print("EVIDENCE monitor.log:", hv.execute(f"cat {STATE}/builds/{bid}/monitor.log")[1][-3000:])
          print("EVIDENCE daemon:", hv.execute("journalctl -u nix-daemon.service -o short-monotonic --no-pager | tail -n 15")[1])
          print("EVIDENCE top valid:", valid(out_of(top4)))
          assert r["classification"]["state"] not in ("", "SUCCEEDED"), r
          ev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/evidence/1.json"))
          print("RESULT unexpected build monitor:", ev["monitor"]["violation"], "kill:", ev["killReason"])
          assert ev["monitor"]["violation"] and ev["killReason"] == "violation", ev["monitor"]
          # S8-MON9 (the extra direction): Nix's real list has dep, which B
          # lacks; the executed-set comparison itself failed.
          print("RESULT unexpected build missingListMatches:", ev["monitor"]["missingListMatches"])
          assert ev["monitor"]["missingListMatches"] is False, ev["monitor"]
          assert "differs from the approved build set" in ev["monitor"]["violation"] and dep in ev["monitor"]["violation"], ev["monitor"]["violation"]

          # S8-MON2 (VM level, owner decision Q-MON2): the production
          # missing-list guard identified dep, outside the approved build
          # set {top}, from Nix's missing list. This scenario does not show
          # an unapproved derivation being built: the guard acts on the
          # list, before any unapproved build start (the unit test
          # TestMON2UnapprovedBuildStart covers an actual build start).
          # Asserted: the violation committed as the production MONITOR
          # events; the committed evidence file read and hash-checked here,
          # classified by the production decoder and classifier (execprobe
          # classify, independent of the executor's TERMINAL);
          # TERMINAL = that classification = FAILED policy-violation (row 8).
          mon2_viol = ev["monitor"]["violation"]
          assert mon2_viol.startswith("record ") and " missing list [" in mon2_viol and "build start" not in mon2_viol, ("not the missing-list guard", mon2_viol)
          mon2_body = [json.loads(line.rsplit(" sha256:", 1)[0]) for line in hv.succeed(f"cat {STATE}/builds/{bid}/journal").splitlines()]
          mon2_kinds = [b["type"] for b in mon2_body]
          mon2_mon = [[b["step"], b["payload"].get("event")] for b in mon2_body if b["type"] == "MONITOR"]
          mon2_want_mon = [["realization", "violation"], ["realization", "kill: violation"],
                           ["realization", ("final: " + ev["monitor"]["status"] + " " + mon2_viol)[:512]]]
          print("RESULT MON2 MONITOR events:", json.dumps(mon2_mon))
          assert mon2_mon == mon2_want_mon, ("MONITOR events", mon2_mon, "want", mon2_want_mon)
          mon2_ce, mon2_first_mon, mon2_evi = mon2_kinds.index("CLIENT_EXIT"), mon2_kinds.index("MONITOR"), mon2_kinds.index("EVIDENCE")
          assert mon2_ce < mon2_first_mon and mon2_kinds[mon2_first_mon:mon2_first_mon + 3] == ["MONITOR"] * 3 and mon2_first_mon + 3 <= mon2_evi, ("MONITOR order", mon2_kinds)
          mon2_evs = [b for b in mon2_body if b["type"] == "EVIDENCE"]
          mon2_terms = [b for b in mon2_body if b["type"] == "TERMINAL"]
          assert len(mon2_evs) == 1 and len(mon2_terms) == 1, ("EVIDENCE/TERMINAL records", mon2_kinds)
          mon2_e1, mon2_t1 = mon2_evs[0], mon2_terms[0]
          assert mon2_e1["step"] == "realization" and mon2_t1["step"] == "realization", (mon2_e1, mon2_t1)
          assert mon2_e1["payload"]["n"] == 1 and mon2_t1["payload"]["evidence"] == mon2_e1["payload"]["n"], (mon2_e1["payload"], mon2_t1["payload"])
          mon2_evf = f"{STATE}/builds/{bid}/evidence/{mon2_e1['payload']['n']}.json"
          mon2_sha = hv.succeed(f"sha256sum {mon2_evf}").split()[0]
          assert mon2_sha == mon2_e1["payload"]["sha256"], ("evidence file sha256", mon2_sha, "EVIDENCE", mon2_e1["payload"]["sha256"])
          mon2_cl = ep(f"classify {mon2_evf} {mon2_sha}")
          print("RESULT MON2 classify(committed evidence):", json.dumps(mon2_cl))
          assert "error" not in mon2_cl and mon2_cl["sha256"] == mon2_sha, mon2_cl
          mon2_c = mon2_cl["classification"]
          assert mon2_c == {"state": "FAILED", "outcome": "policy-violation", "row": 8}, ("Classify(committed evidence)", mon2_c)
          assert [mon2_t1["payload"]["state"], mon2_t1["payload"]["outcome"]] == [mon2_c["state"], mon2_c["outcome"]], ("TERMINAL", mon2_t1["payload"], "Classify", mon2_c)
          assert r["classification"] == mon2_c, ("Realize returned", r["classification"], "Classify(committed evidence)", mon2_c)
          assert mon2_cl["killReason"] == "violation" and mon2_cl["monitor"] == ev["monitor"], mon2_cl
          mon2_dep_starts = hv.succeed(f"grep -c '\"type\":105,\"fields\":\\[\"{dep}\"' {STATE}/builds/{bid}/monitor.log || true").strip()
          print("EVIDENCE MON2 build-start records of dep in monitor.log:", mon2_dep_starts)
    '';
}
