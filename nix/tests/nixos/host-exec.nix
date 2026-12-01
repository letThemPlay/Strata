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

      with subtest("controller killed mid-build → Path B; UNCERTAIN controller-restart; blocks admission"):
          setup("k")
          slow = inst("k", "slow")
          bid = prepare(slow)
          ep(f"realize {bid}", block=False)
          hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal")
          pid = gate_pid(bid)
          hv.wait_until_succeeds(f"journalctl -u nix-daemon.service --no-pager | grep -q 'accepted connection from pid {pid},'")
          hv.succeed(f"systemctl kill --signal=KILL {UNIT}")
          hv.wait_until_succeeds(f"! systemctl is-active {UNIT}")
          r = ep(f"recover {bid}")
          print("RESULT controller killed:", json.dumps(r["realization"]))
          c = r["realization"]["classification"]
          assert c["state"] == "UNCERTAIN" and c["outcome"] == "controller-restart", r
          assert "PATH_B" in records(bid)
          assert admission()["state"] == "blocked"
          reset()

      with subtest("daemon restart mid-build: the old worker continues; UNCERTAIN daemon-restarted"):
          setup("d")
          slow = inst("d", "slow")
          bid = prepare(slow)
          ep(f"realize {bid}", block=False)
          hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal")
          hv.sleep(3)
          hv.succeed("systemctl restart nix-daemon.service")
          hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx inactive", timeout=180)
          r = json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])
          print("RESULT daemon restarted:", json.dumps(r))
          c = r["classification"]
          assert c["state"] == "UNCERTAIN", r
          print("RESULT daemon restarted outcome:", c["outcome"], c.get("reasons"))
          assert admission()["state"] == "blocked"
          reset()

      with subtest("client killed from outside mid-build: never SUCCEEDED"):
          setup("c")
          slow = inst("c", "slow")
          bid = prepare(slow)
          ep(f"realize {bid}", block=False)
          hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal")
          pid = gate_pid(bid)
          hv.wait_until_succeeds(f"journalctl -u nix-daemon.service --no-pager | grep -q 'accepted connection from pid {pid},'")
          hv.sleep(2)
          hv.succeed(f"kill -9 {pid}")
          hv.wait_until_succeeds(f"systemctl show -p ActiveState --value {UNIT} | grep -qx inactive", timeout=180)
          r = json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])
          print("RESULT client killed:", json.dumps(r["classification"]))
          assert r["classification"]["state"] != "SUCCEEDED" and not valid(out_of(slow)), r
          if r["classification"]["state"] == "UNCERTAIN":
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
    '';
}
