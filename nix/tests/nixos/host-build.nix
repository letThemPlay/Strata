# NixOS VM test: host builds through the controller (PR 5b stage 5b-7,
# design addendum §3, §5.4, §9.3, §9.4, §11.6, §11.8, §12, §13).
#
# The controller and CLI are built with the test-only `faultinject` tag,
# which is also what registers the host-build API routes before stage 5b-8
# (§13.1 Enablement); production builds don't serve them (unit test
# TestHostBuildRoutesDisabled).
#
# hv01 serves its own configuration repository over ssh (localhost). The
# repository's flake has no inputs but a static busybox (a locked path
# input), and its `nixosConfigurations.hv01.config.system.build.toplevel`
# is a tiny derivation, so real builds run offline in the VM through the
# production evaluation, planning, root, start-gate and realization code.
# It is not a NixOS system and nothing is activated.
{ self, pkgs }:
let
  inherit (pkgs) lib;
  keys = import (pkgs.path + "/nixos/tests/ssh-keys.nix") pkgs;
  system = pkgs.stdenv.hostPlatform.system;
  bb = pkgs.pkgsStatic.busybox;
  strataTest = pkgs.buildGoModule {
    pname = "strata-test";
    inherit (self.packages.${system}.strata) src version;
    vendorHash = null;
    subPackages = [
      "cmd/strata"
      "cmd/strata-agent"
      "cmd/strata-controller"
      "cmd/strata-host"
    ];
    tags = [ "faultinject" ];
    env.CGO_ENABLED = "0";
    doCheck = false;
    meta.mainProgram = "strata";
  };
  signerPublic =
    lib.concatStringsSep " " (lib.take 2 (lib.splitString " " keys.snakeOilEd25519PublicKey))
    + " alice";
  flakeTemplate = pkgs.writeText "flake-template.nix" ''
    {
      inputs.bb = { url = "path:${bb}"; flake = false; };
      outputs = { self, bb }:
        let
          mk = name: script: derivation {
            inherit name;
            system = "${system}";
            builder = "''${bb}/bin/sh";
            args = [ "-c" script ];
          };
          dep = mk "hb-dep-@NONCE@" "echo dep-@NONCE@ > $out";
          top = mk "hb-top-@NONCE@" "''${bb}/bin/cat ''${dep} > $out";
        in
        { nixosConfigurations.hv01.config.system.build.toplevel = top; };
    }
  '';
in
pkgs.testers.runNixOSTest {
  name = "strata-host-build";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
      environment = {
        systemPackages = [
          pkgs.git
          pkgs.jq
        ];
        # The repository is served over ssh to the controller (read only).
        etc."ssh/test_host_key" = {
          source = keys.snakeOilPrivateKey;
          mode = "0600";
        };
        etc."strata/gitops-key" = {
          source = keys.snakeOilEd25519PrivateKey;
          mode = "0600";
        };
      };
      system.extraDependencies = [ bb ];
      nix.settings.substituters = lib.mkForce [ ];
      virtualisation = {
        cores = 2;
        memorySize = 2048;
      };
      networking.interfaces.eth1 = {
        ipv4.addresses = lib.mkForce [ ];
        ipv6.addresses = lib.mkForce [ ];
      };
      users = {
        users = {
          operator = {
            isNormalUser = true;
            extraGroups = [ "strata-operators" ];
          };
          mallory.isNormalUser = true;
          git = {
            isSystemUser = true;
            group = "git";
            home = "/var/lib/git";
            createHome = true;
            shell = "${pkgs.git}/bin/git-shell";
            openssh.authorizedKeys.keys = [ keys.snakeOilEd25519PublicKey ];
          };
        };
        groups.git = { };
      };
      services.openssh = {
        enable = true;
        hostKeys = [
          {
            type = "ecdsa";
            path = "/etc/ssh/test_host_key";
          }
        ];
      };
      strata = {
        enable = true;
        package = strataTest;
        node.id = "hv01";
        agent.enable = true;
        compute.enable = true;
        gitops = {
          enable = true;
          repository = "ssh://git@localhost/srv/git/hv01.git";
          sshKeyFile = "/etc/strata/gitops-key";
          knownHosts = [ "localhost ${keys.snakeOilPublicKey}" ];
          trustedSigners = [ signerPublic ];
          interval = 3600;
          nixAttestation.enable = true;
        };
      };
    };

  testScript = ''
    import json, shlex, time

    hv = hv01
    STATE = "/var/lib/strata-controller"
    UNIT = "strata-controller.service"
    DROPIN = "/run/systemd/system/strata-controller.service.d/zz-fault.conf"

    def as_git(cmd):
        return hv.succeed(f"runuser -u git -- env HOME=/var/lib/git GIT_CONFIG_NOSYSTEM=1 sh -c {shlex.quote(cmd)}")

    def commit(nonce):
        """A signed commit of the flake with this nonce (new derivations)."""
        hv.succeed(f"sed s/@NONCE@/{nonce}/g ${flakeTemplate} > /var/lib/git/work/flake.nix && chown git /var/lib/git/work/flake.nix")
        as_git("cd ~/work && git add -A && nix --extra-experimental-features 'nix-command flakes' flake lock --offline"
               " && git add -A && git -c user.signingkey=/var/lib/git/signer commit -S --quiet -m " + nonce
               + " && git push --quiet /srv/git/hv01.git main")
        return as_git("git -C ~/work rev-parse HEAD").strip()

    def strata(args, user="operator"):
        return hv.execute(f"su {user} -c {shlex.quote('strata ' + args)} 2>&1")

    def ok(args):
        st, out = strata(args)
        assert st == 0, (args, st, out)
        return out

    def show(bid):
        return json.loads(ok(f"host show {bid} --json"))

    def admission():
        return json.loads(ok("host status --json"))["buildAdmission"]

    def records(bid):
        out = []
        for line in hv.succeed(f"cat {STATE}/builds/{bid}/journal").splitlines():
            out.append(json.loads(line.rsplit(" sha256:", 1)[0]))
        return out

    def types(bid):
        return [r["type"] for r in records(bid)]

    def roots(rec, kind=None):
        return [r for r in rec["rootReports"] if kind is None or r["kind"] == kind]

    def restart(fault=None, action=None):
        """Restart the controller, optionally with a fault point (test builds)."""
        hv.succeed(f"systemctl stop {UNIT}; systemctl reset-failed {UNIT} || true")
        if fault:
            env = f"[Service]\nEnvironment=STRATA_FAULTPOINT={fault}\n"
            if action:
                env += f"Environment=STRATA_FAULTPOINT_ACTION={action}\n"
            hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(env)} > {DROPIN}")
        else:
            hv.succeed(f"rm -f {DROPIN}")
        hv.succeed(f"systemctl daemon-reload && systemctl start {UNIT}")
        hv.wait_until_succeeds("su operator -c 'strata host status' >/dev/null")

    def sync():
        """Fetch the target. The test flake declares no workloads (no
        strata.ir), so the workload half of the sync reports an evaluation
        error; the target (the fetched head) is what host builds use."""
        st, out = strata("config sync")
        assert "Head:" in out and ("strata.ir" in out or st == 0), out

    def sync_and_evaluate():
        sync()
        out = ok("host evaluate --json")
        assert json.loads(out)["evaluation"]["state"] == "succeeded", out

    def build_wait():
        st, out = strata("host build --wait --json")
        rec = json.loads(out[out.index("{"):]) if "{" in out else None
        return st, rec, out

    def wait_terminal(bid, timeout=120):
        end = time.time() + timeout
        while time.time() < end:
            st, out = strata(f"host show {bid} --json")
            if st == 0:
                r = json.loads(out)
                if r["state"] in ("SUCCEEDED", "FAILED", "UNCERTAIN"):
                    return r
            time.sleep(1)
        raise Exception(f"{bid} not terminal")

    def controller_pid():
        return hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()

    start_all()
    hv.wait_for_unit("sshd.service")
    hv.wait_for_unit("multi-user.target")
    hv.succeed("systemctl start nix-daemon.service")
    hv.wait_until_succeeds("test -s /run/strata-nix-attest/config.json")
    hv.succeed("mkdir -p /srv/git && chown git:git /srv/git",
               "install -o git -m 600 ${keys.snakeOilEd25519PrivateKey} /var/lib/git/signer")
    as_git("git init --quiet --bare -b main /srv/git/hv01.git && git init --quiet -b main ~/work"
           " && git -C ~/work config user.name Alice && git -C ~/work config user.email alice@example.org"
           " && git -C ~/work config gpg.format ssh")
    current = hv.succeed("readlink /run/current-system").strip()
    profiles = hv.succeed("ls -l /nix/var/nix/profiles/ | sort").strip()

    with subtest("setup: a signed commit, synchronized and evaluated; admission open"):
        v1 = commit("a")
        sync_and_evaluate()
        assert admission()["state"] == "open", admission()

    with subtest("authorization: a non-operator can't reach the controller"):
        st, out = strata("host build", user="mallory")
        assert st != 0 and "permission denied" in out, out
        assert hv.execute(f"ls {STATE}/builds/hb-* 2>/dev/null")[0] != 0

    with subtest("full build: plan, protect, re-plan, dry-run, final check, start gate; SUCCEEDED built"):
        st, b1, out = build_wait()
        print("RESULT build:", json.dumps({k: b1[k] for k in ("id", "state", "outcome", "plan", "dryRun", "finalCheck", "noop")}))
        assert st == 0 and b1["state"] == "SUCCEEDED" and b1["outcome"] == "built", out
        ts = types(b1["id"])
        order = [t for t in ts if t in ("ADMITTED", "PLAN", "DRYRUN", "FINAL_CHECK", "GATE", "TERMINAL")]
        assert order[:2] == ["ADMITTED", "PLAN"] and order.index("DRYRUN") < order.index("FINAL_CHECK") < order.index("GATE") < order.index("TERMINAL"), ts
        assert ts.index("ROOT_CREATED") < ts.index("DRYRUN"), ts
        ident = b1["identity"]
        assert ident["commit"] == v1 and len(ident["targetEpoch"]) == 32 and ident["targetGeneration"] >= 1, ident
        out1 = b1["outPath"]
        link = f"{STATE}/gcroots/builds/{b1['id']}"
        assert hv.succeed(f"readlink {link}").strip() == out1
        assert f"{link} -> {out1}" in hv.succeed(f"nix-store --query --roots {out1}")
        assert all(r["state"] == "released" for r in roots(b1, "input")), b1["rootReports"]
        assert b1["plan"]["buildSet"] == 2 and b1["dryRun"]["equalsB"], b1

    with subtest("no-op: the same target again is SUCCEEDED already-present without any build client"):
        st, b2, out = build_wait()
        print("RESULT noop:", json.dumps({k: b2[k] for k in ("id", "state", "outcome", "noop", "realization", "evidence")}))
        assert st == 0 and b2["outcome"] == "already-present" and b2["noop"] and b2["realization"] == "not-started", out
        ts = types(b2["id"])
        for t in ("GATE", "GATE_RELEASED", "CLIENT_EXIT", "EVIDENCE", "MONITOR"):
            assert t not in ts, ts
        assert "NOOP" in ts and ts.index("FINAL_CHECK") < ts.index("NOOP") < ts.index("TERMINAL"), ts
        assert not [r for r in records(b2["id"]) if r["type"] == "ROOT_INTENT" and r["payload"]["kind"] == "build"]
        hv.fail(f"test -e {STATE}/builds/{b2['id']}/monitor.log")
        out = [r for r in roots(b2, "output")]
        assert len(out) == 1 and out[0]["state"] == "created" and out[0]["path"] == out1, out
        assert f"{STATE}/gcroots/builds/{b2['id']} -> {out1}" in hv.succeed(f"nix-store --query --roots {out1}")
        assert "nothing was built" in ok(f"host show {b2['id']}")

    with subtest("target change: a new commit needs its own evaluation; the generation moves"):
        v2 = commit("b")
        sync()
        st, out = strata("host build")
        assert st == 1 and "refused-target-state" in out, out
        ok("host evaluate")
        st, b3, out = build_wait()
        assert st == 0 and b3["outcome"] == "built", out
        assert b3["identity"]["commit"] == v2 and b3["identity"]["targetGeneration"] > ident["targetGeneration"], b3["identity"]
        assert b3["identity"]["targetEpoch"] == ident["targetEpoch"]
        print("RESULT generations:", ident["targetGeneration"], b3["identity"]["targetGeneration"])

    with subtest("daemon restarted during root registration: no ROOT_CREATED, intent unresolved, refused-configuration; RS4"):
        v3 = commit("c")
        sync_and_evaluate()
        restart(fault="root-after-intent", action="pause")
        # A restarted controller binds builds only after synchronizing its
        # target in this process; host evaluations are in memory (PR 5a).
        sync_and_evaluate()
        pid = controller_pid()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q '^State:.*T' /proc/{pid}/status")
        # The premise: stopped exactly after the first ROOT_INTENT, before
        # the registration (the exact pause, implementation notes
        # Increment 16).
        paused = types(bid)
        assert paused[-1] == "ROOT_INTENT" and "ROOT_CREATED" not in paused, ("premise", paused)
        hv.succeed("systemctl restart nix-daemon.service")
        hv.wait_until_succeeds("test -s /run/strata-nix-attest/config.json")
        hv.succeed(f"kill -CONT {pid}")
        r = wait_terminal(bid)
        print("RESULT daemon-restart:", r["state"], r["outcome"], [(x["kind"], x["state"]) for x in r["rootReports"]])
        assert r["state"] == "FAILED" and r["refusal"]["code"] == "refused-configuration", r
        ts = types(bid)
        assert "ROOT_INTENT" in ts and "ROOT_CREATED" not in ts and "FINAL_CHECK" not in ts and "GATE" not in ts, ts
        unresolved = [x for x in r["rootReports"] if x["state"] == "unresolved"]
        assert len(unresolved) == 1, r["rootReports"]
        hv.succeed(f"test -L {unresolved[0]['link']}")
        # RS4: recover-root names the unresolved intent; nothing changed.
        st, out = strata(f"host recover-root {bid}")
        print("RESULT RS4:", st, out.strip())
        assert st == 1 and "not-eligible" in out and "root registration unresolved" in out, out
        hv.succeed(f"test -L {unresolved[0]['link']}")
        assert types(bid)[-1] == "ROOT_RECOVERY_REFUSED"
        assert admission()["state"] == "open"
        # Startup recovery settles the intent (attestation stable around it).
        restart()
        r = show(bid)
        assert not [x for x in r["rootReports"] if x["state"] == "unresolved"], r["rootReports"]
        assert r["state"] == "FAILED" and admission()["state"] == "open"

    with subtest("crash after the final check, before the client: FAILED interrupted-before-build, never re-run"):
        restart(fault="buildctl-after-final-check")
        sync_and_evaluate()
        st, out = strata("host build")
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q FINAL_CHECK {STATE}/builds/{bid}/journal")
        restart()
        r = show(bid)
        ts = types(bid)
        print("RESULT crash-final-check:", r["state"], r["outcome"])
        assert r["state"] == "FAILED" and r["outcome"] == "interrupted-before-build" and "GATE" not in ts, ts
        assert not [x for x in r["rootReports"] if x["state"] == "created"], r["rootReports"]

    with subtest("controller killed during realization: UNCERTAIN, admission blocked, resolve reopens it"):
        restart(fault="gate-after-released-record")
        sync_and_evaluate()
        st, out = strata("host build")
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal")
        restart()
        u = show(bid)
        print("RESULT uncertain:", u["state"], u["outcome"])
        assert u["state"] == "UNCERTAIN" and u["outcome"] == "controller-restart", u
        assert "nothing was retried or removed" in u["note"]
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        st, out = strata("host build --wait")
        assert st == 1 and "refused-orphan-build" in out and bid in out, out
        # A resolve of a non-UNCERTAIN build is refused.
        st, out = strata(f"host resolve {b1['id']}")
        assert st == 1 and "not-uncertain" in out, out
        for _ in range(30):
            st, out = strata(f"host resolve {bid}")
            if st == 0:
                break
            print("resolve refused (retrying):", out.strip())
            time.sleep(2)
        print("RESULT resolve:", st, out.strip())
        assert st == 0 and "stays UNCERTAIN" in out, out
        r = show(bid)
        assert r["state"] == "UNCERTAIN" and r["resolved"] and r["resolution"]["rootsReleased"], r
        ts = types(bid)
        assert ts.index("RESOLUTION") < ts.index("ROOTS_RELEASED"), ts
        assert admission()["state"] == "open"

    with subtest("no-op committed, crash before TERMINAL: completed at startup from the committed evidence"):
        restart(fault="buildctl-after-noop")
        st, out = strata(f"config pin {v2}")
        assert v2 in out and ("strata.ir" in out or st == 0), out
        ok("host evaluate")
        st, out = strata("host build")
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q NOOP {STATE}/builds/{bid}/journal")
        restart()
        r = show(bid)
        print("RESULT noop-crash:", r["state"], r["outcome"])
        assert r["state"] == "SUCCEEDED" and r["outcome"] == "already-present" and "GATE" not in types(bid), r
        b4 = r
        st, out = strata("config unpin")
        assert "strata.ir" in out or st == 0, out

    with subtest("retention and recover-root"):
        # SUCCEEDED: b1, b2, b3, b4. b1's build root is released by retention.
        r1 = show(b1["id"])
        assert [x["state"] for x in roots(r1, "build")] == ["released"], r1["rootReports"]
        hv.fail(f"test -e {STATE}/gcroots/builds/{b1['id']}")
        st, out = strata(f"host recover-root {b1['id']}")
        assert st == 1 and "not-eligible" in out, out
        # b3's root removed outside Strata: never recreated at startup;
        # recover-root recreates and verifies it.
        link = f"{STATE}/gcroots/builds/{b3['id']}"
        hv.succeed(f"rm {link}")
        restart()
        assert any(x.get("observation") == "ROOT_MISSING" for x in show(b3["id"])["rootReports"])
        hv.fail(f"test -e {link}")
        out = ok(f"host recover-root {b3['id']}")
        print("RESULT recover-root:", out.strip())
        assert "recreated and verified" in out, out
        assert f"{link} -> {b3['outPath']}" in hv.succeed(f"nix-store --query --roots {b3['outPath']}")
        out = ok(f"host recover-root {b3['id']}")
        assert "Nothing to do" in out, out
        assert show(b3["id"])["outcome"] == "built"

    with subtest("history; nothing was activated"):
        out = ok("host history")
        print(out)
        assert hv.succeed("readlink /run/current-system").strip() == current
        assert hv.succeed("ls -l /nix/var/nix/profiles/ | sort").strip() == profiles
        assert admission()["state"] == "open"
  '';
}
