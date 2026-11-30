# NixOS VM test: host build planning, closure metadata and dry-run of
# PR 5b (host-build-design-addendum §5.1–§5.5, §2.2 rows 3–5; stage 5b-4).
#
# The test-only driver tools/planprobe (built with -tags faultinject) runs
# as strata-controller.service itself (a runtime drop-in replaces only
# ExecStart, Type and Restart), so the planner, the dry-run and the
# attestation reader run under the unit's own sandbox, through
# internal/nixexec, against the real nix-daemon. It shows:
#
#  - plans for real derivations: one to build, a multi-output dependency
#    with one output missing, an empty build set, a missing fixed-output
#    input (refused-network);
#  - the dry-run equals the plan, and detects a build-set change;
#  - stale targets and a daemon restart are refused;
#  - read-only: the store's path list, GC roots, profiles, build logs and
#    the controller's state are unchanged; the planned output stays
#    invalid; a canary substituter configured in the daemon receives no
#    request (positive control: a client that doesn't send
#    `substitute false` reaches it).
{ self, pkgs }:
let
  inherit (pkgs) lib busybox;
  planprobe = pkgs.buildGoModule {
    pname = "strata-planprobe";
    version = "0";
    inherit (self.packages.${pkgs.stdenv.hostPlatform.system}.strata) src;
    vendorHash = null;
    subPackages = [ "tools/planprobe" ];
    tags = [ "faultinject" ];
    env.CGO_ENABLED = "0";
    doCheck = false;
  };
  drvs = pkgs.writeText "planprobe-drvs.nix" ''
    { nonce ? "0" }:
    let
      bb = builtins.storePath "${busybox}";
      mk = name: script: extra: derivation ({
        inherit name;
        system = builtins.currentSystem;
        builder = "''${bb}/bin/sh";
        args = [ "-c" script ];
      } // extra);
      fixed = name: content: derivation {
        inherit name;
        system = builtins.currentSystem;
        builder = "''${bb}/bin/sh";
        args = [ "-c" "echo must-not-run > $out" ];
        outputHashMode = "flat";
        outputHashAlgo = "sha256";
        outputHash = builtins.hashString "sha256" content;
      };
    in rec {
      dep = mk "plan-dep-''${nonce}" "echo dep > $out" { };
      multi = mk "plan-multi-''${nonce}" "echo o > $out; echo d > $dev" { outputs = [ "out" "dev" ]; };
      fod = fixed "plan-fod-''${nonce}" "fod\n";
      fodMissing = fixed "plan-fod-missing-''${nonce}" "missing\n";
      top = mk "plan-top-''${nonce}" "''${bb}/bin/cat ''${dep} ''${multi} ''${multi.dev} ''${fod} > $out" { };
      noChroot = mk "plan-nochroot-''${nonce}" "echo x > $out" { __noChroot = true; };
      recursive = mk "plan-recursive-''${nonce}" "echo x > $out" { requiredSystemFeatures = [ "recursive-nix" ]; };
      top2 = mk "plan-top2-''${nonce}" "''${bb}/bin/cat ''${dep} ''${fodMissing} > $out" { };
    }
  '';
  canaryRoot = pkgs.runCommand "canary-root" { } "mkdir $out";
in
pkgs.testers.runNixOSTest {
  name = "strata-host-plan";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
      users.users.builder.isNormalUser = true;
      system.extraDependencies = [ busybox ];
      # A substituter the daemon trusts: any request reaches the canary.
      nix.settings.substituters = lib.mkForce [ "http://127.0.0.1:8081" ];
      systemd.services.canary = {
        wantedBy = [ "multi-user.target" ];
        serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 -m http.server 8081 --bind 127.0.0.1 --directory ${canaryRoot}";
      };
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
      import json, shlex

      hv = hv01
      PROBE = "${lib.getExe' planprobe "planprobe"}"
      DRVS = "${drvs}"
      NIXPKG = "${hv.nix.package.out}"
      SYSTEMCTL = "${hv.systemd.package}/bin/systemctl"
      UNIT = "strata-controller.service"
      DROPIN = "/run/systemd/system/strata-controller.service.d/zz-planprobe.conf"
      RUN = "/run/planprobe"
      OUT = RUN + "/out.jsonl"
      STATE = "/var/lib/strata-controller"

      def pp(args, fault=None, expect_kill=False):
          """planprobe as strata-controller.service itself."""
          hv.succeed(f"systemctl stop {UNIT}; systemctl reset-failed {UNIT} || true; rm -f {OUT}")
          env = f"Environment=STRATA_FAULTPOINT={fault}\n" if fault else ""
          conf = ("[Service]\nType=oneshot\nRestart=no\nExecStart=\n"
                  f"ExecStart={PROBE} -nix-package {NIXPKG} -systemctl {SYSTEMCTL} {args}\n"
                  f"StandardOutput=truncate:{OUT}\nStandardError=journal\n{env}")
          hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(conf)} > {DROPIN} && systemctl daemon-reload")
          st, _ = hv.execute(f"systemctl start {UNIT}")
          if expect_kill:
              res = hv.succeed(f"systemctl show -p Result --value {UNIT}").strip()
              assert st != 0 and res == "signal", (st, res)
              return None
          assert st == 0, hv.succeed(f"journalctl -u {UNIT} -n 30 --no-pager")
          return json.loads(hv.succeed(f"cat {OUT}").strip().splitlines()[-1])

      def inst(nonce, attr):
          return hv.succeed(f"runuser -u builder -- nix-instantiate {DRVS} --argstr nonce {nonce} -A {attr}").strip()

      def outputs(drv):
          return hv.succeed(f"nix-store --query --outputs {drv}").split()

      def valid(p):
          return hv.execute(f"nix-store --check-validity {p}")[0] == 0

      def target(drv, name="target", commit="1" * 40, client=None):
          t = {"repository": "https://git.invalid/hv01.git", "branch": "main", "pinned": False,
               "commit": commit, "tree": "2" * 40, "flakeLock": "3" * 40, "node": "hv01",
               "evaluationTarget": 'nixosConfigurations."hv01".config.system.build.toplevel',
               "targetEpoch": "vm-epoch", "targetGeneration": 1, "drvPath": drv, "outPath": outputs(drv)[0],
               "evaluationClient": client or EVAL_CLIENT}
          path = f"{RUN}/{name}.json"
          hv.succeed(f"printf %s {shlex.quote(json.dumps(t))} > {path} && chmod 0644 {path}")
          return path

      def save_plan(r, name="plan"):
          path = f"{RUN}/{name}.json"
          # Go's canonical encoding: compact, UTF-8, <, > and & escaped.
          raw = json.dumps(r["plan"], separators=(",", ":"), ensure_ascii=False)
          raw = raw.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
          hv.succeed(f"printf %s {shlex.quote(raw)} > {path} && chmod 0644 {path}")
          return path

      def snapshot():
          """Everything planning must not change."""
          return {
              "store paths": hv.succeed("ls -A /nix/store | sort | sha256sum").split()[0],
              "store path count": hv.succeed("ls -A /nix/store | wc -l").strip(),
              "gc roots": hv.succeed("find /nix/var/nix/gcroots -printf '%p -> %l\\n' | sort"),
              "profiles": hv.succeed("find /nix/var/nix/profiles -printf '%p -> %l\\n' | sort; readlink /run/current-system /run/booted-system"),
              "build logs": hv.succeed("find /nix/var/log/nix -type f | sort"),
              "controller state": hv.succeed(f"find {STATE} -path {STATE}/.cache -prune -o -printf '%p %y %s %T@\\n' | sort"),
          }

      def canary():
          return int(hv.succeed("journalctl -u canary.service --no-pager -o cat | grep -c '\"GET ' || true").strip() or 0)

      def unchanged(before, what):
          after = snapshot()
          for k in before:
              assert before[k] == after[k], f"{what}: {k} changed:\n{before[k]}\n---\n{after[k]}"
          print(f"RESULT {what}: store/roots/profiles/logs/controller state unchanged")

      start_all()
      hv.wait_for_unit("multi-user.target")
      hv.wait_for_unit("canary.service")
      hv.wait_for_open_port(8081)
      hv.succeed(f"mkdir -p {RUN} && chmod 0755 {RUN}")
      # nix-daemon is socket-activated: the attestation exists once it runs.
      hv.succeed("systemctl start nix-daemon.service")
      hv.wait_until_succeeds("test -s /run/strata-nix-attest/config.json")

      # N48: the evaluation service runs `nix` from its unit PATH
      # (nix.package); its resolved executable is the evaluation's
      # provenance and must be the verified planning client.
      EVAL_CLIENT = hv.succeed("readlink -f ${hv.nix.package}/bin/nix").strip()
      PLAN_CLIENT = hv.succeed("readlink -f /run/current-system/sw/bin/nix").strip()
      print(f"RESULT N48 clients: evaluation service {EVAL_CLIENT}; planning {PLAN_CLIENT}")
      assert EVAL_CLIENT == PLAN_CLIENT and EVAL_CLIENT.startswith("/nix/store/") and EVAL_CLIENT.endswith("/bin/nix")

      N = "a"
      top, top2 = inst(N, "top"), inst(N, "top2")
      dep, multi, fod = inst(N, "dep"), inst(N, "multi"), inst(N, "fod")
      multi_out, multi_dev = sorted(outputs(multi), key=lambda p: p.endswith("-dev"))
      hv.succeed(f"runuser -u builder -- nix-store --realise {dep} {multi}")
      # The fixed-output input is present without its derivation running.
      hv.succeed(f"mkdir -p /tmp/fx && printf 'fod\\n' > /tmp/fx/plan-fod-{N} && nix-store --add-fixed sha256 /tmp/fx/plan-fod-{N}")
      fod_out = outputs(fod)[0]
      assert valid(fod_out) and valid(multi_dev) and not valid(outputs(top)[0])
      T = target(top)

      with subtest("plan and dry-run: one derivation to build; read-only, offline"):
          before, c0 = snapshot(), canary()
          r = pp(f"plan {T}")
          assert "error" not in r, r
          plan = r["plan"]
          print("RESULT plan:", json.dumps({k: plan[k] for k in ("planId", "buildSet", "frontier")}))
          assert plan["buildSet"] == [top], plan["buildSet"]
          assert sorted(plan["frontier"]) == sorted([top, outputs(dep)[0], multi_out, multi_dev, fod_out]), plan["frontier"]
          req = {(x["drv"], x["output"]): x for x in plan["closure"]["required"]}
          assert req[(fod, "out")]["path"] == fod_out and req[(fod, "out")]["kind"] == "fixed" and req[(fod, "out")]["present"]
          assert req[(multi, "dev")]["present"] and req[(top, "out")]["present"] is False
          assert plan["identity"]["nix"]["clientVersion"] == "2.35.6"
          for s in ("verified", "inferred", "advisory"):
              print(f"  {s}:", [x["statement"] for x in plan[s]])
          P = save_plan(r)
          d = pp(f"dryrun {P} {T}")
          assert "error" not in d, d
          dr = d["dryRun"]
          print("RESULT dry-run:", json.dumps(dr))
          assert dr["matchesPlan"] and dr["wouldBuild"] == [top] and not dr["empty"] and dr["planId"] == plan["planId"]
          assert "nothing was built" in dr["note"]
          assert not valid(outputs(top)[0]), "the planned output became valid"
          unchanged(before, "plan + dry-run")
          assert canary() == c0, "a substituter was contacted"
          print(f"RESULT canary: {canary() - c0} requests during planning and dry-run")

      with subtest("determinism: the same inputs give the same plan"):
          again = pp(f"plan {T}")["plan"]
          assert again == plan, "plans differ"
          print("RESULT determinism: identical plan", again["planId"])

      with subtest("multi-output: one output of a dependency missing"):
          hv.succeed(f"nix-store --delete {multi_dev}")
          before = snapshot()
          r = pp(f"plan {T}")
          assert "error" not in r, r
          assert r["plan"]["buildSet"] == sorted([multi, top]), r["plan"]["buildSet"]
          lib_ = next(x for x in r["plan"]["closure"]["buildSet"] if x["drv"] == multi)
          assert [o["name"] for o in lib_["outputs"]] == ["dev", "out"], lib_
          d = pp(f"dryrun {save_plan(r, 'plan-multi')} {T}")
          assert "error" not in d and d["dryRun"]["wouldBuild"] == sorted([multi, top]), d
          assert not valid(multi_dev)
          unchanged(before, "multi-output plan + dry-run")
          print("RESULT multi-output: B =", r["plan"]["buildSet"])

      with subtest("build-set change detected: a planned output became valid"):
          stale_plan = save_plan(r, "plan-before-build")
          hv.succeed(f"runuser -u builder -- nix-store --realise {multi}")
          d = pp(f"dryrun {stale_plan} {T}")
          assert d.get("code") == "refused-plan-mismatch", d
          print("RESULT build-set change:", d["error"][:200])

      with subtest("empty build set: everything valid"):
          hv.succeed(f"runuser -u builder -- nix-store --realise {top}")
          before = snapshot()
          r = pp(f"plan {T}")
          assert "error" not in r and r["plan"]["buildSet"] == [], r
          assert r["plan"]["frontier"] == sorted([top, outputs(top)[0]]), r["plan"]["frontier"]
          d = pp(f"dryrun {save_plan(r, 'plan-empty')} {T}")
          assert "error" not in d and d["dryRun"]["empty"] and d["dryRun"]["wouldBuild"] == [], d
          unchanged(before, "empty plan + dry-run")
          print("RESULT empty build set:", json.dumps(d["dryRun"]))

      with subtest("missing fixed-output input: refused-network, nothing run"):
          before = snapshot()
          r = pp(f"plan {target(top2, 'target2')}")
          assert r.get("code") == "refused-network" and "plan" not in r, r
          unchanged(before, "refused-network")
          print("RESULT missing fixed-output:", r["error"][:200])

      with subtest("N46: __noChroot and recursive-nix in the build set: refused-network, nothing run"):
          drvs_ = {attr: inst(N, attr) for attr in ("noChroot", "recursive")}
          before = snapshot()
          for attr, d in drvs_.items():
              r = pp(f"plan {target(d, 'target-' + attr)}")
              assert r.get("code") == "refused-network" and "plan" not in r, r
              assert not valid(outputs(d)[0])
              print(f"RESULT N46 {attr}:", r["error"][:200])
          unchanged(before, "N46 refusals")

      with subtest("N48: an evaluation by another Nix client is refused"):
          before = snapshot()
          other = "/nix/store/0000000000000000000000000000000z-nix-2.35.6/bin/nix"
          r = pp(f"plan {target(top, 'target-other-client', client=other)}")
          assert r.get("code") == "refused-nix-version" and "plan" not in r, r
          r2 = pp(f"plan {target(top, 'target-no-client', client='/run/current-system/sw/bin/nix')}")
          assert r2.get("code") == "refused-target-state" and "plan" not in r2, r2
          unchanged(before, "N48 refusals")
          print("RESULT N48 other client:", r["error"][:200])
          print("RESULT N48 unresolved client:", r2["error"][:160])

      with subtest("stale target and changed daemon are refused"):
          # A fresh plan with something to build.
          hv.succeed(f"nix-store --delete {outputs(top)[0]}")
          r = pp(f"plan {T}")
          P = save_plan(r, "plan-fresh")
          d = pp(f"dryrun {P} {target(top, 'target-moved', commit='4' * 40)}")
          assert d.get("code") == "stale", d
          print("RESULT stale:", d["error"][:160])
          inv0 = json.loads(hv.succeed("cat /run/strata-nix-attest/config.json"))["invocationId"]
          hv.succeed("systemctl restart nix-daemon.service")
          hv.wait_until_succeeds(f"test \"$(${pkgs.jq}/bin/jq -r .invocationId /run/strata-nix-attest/config.json)\" != {inv0}")
          d = pp(f"dryrun {P} {T}")
          assert d.get("code") == "refused-configuration", d
          print("RESULT daemon restarted:", d["error"][:160])

      with subtest("controller killed during the dry-run: nothing to recover"):
          r = pp(f"plan {T}")
          P = save_plan(r, "plan-kill")
          before = snapshot()
          pp(f"dryrun {P} {T}", fault="dryrun-after-client", expect_kill=True)
          unchanged(before, "killed dry-run")
          d = pp(f"dryrun {P} {T}")
          assert "error" not in d and d["dryRun"]["wouldBuild"] == [top], d
          assert not valid(outputs(top)[0])
          print("RESULT killed dry-run: repeated dry-run", json.dumps(d["dryRun"]["wouldBuild"]))

      with subtest("positive control: without `substitute false` the canary is reached"):
          c0 = canary()
          hv.execute(f"runuser -u builder -- nix-store --realise --dry-run '{top}!out' 2>&1")
          c1 = canary()
          print(f"RESULT canary positive control: {c1 - c0} requests")
          assert c1 > c0, "the canary substituter was not reached: the negative result proves nothing"
    '';
}
