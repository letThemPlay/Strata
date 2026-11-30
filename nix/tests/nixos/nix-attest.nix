# NixOS VM test: the nix-daemon configuration attestation (PR 5b stage 5b-5,
# docs/architecture/host-build-design-addendum.md §10).
#
#   hv01 - Strata host with strata.gitops.nixAttestation enabled and a
#          root-only included Nix configuration file holding a planted
#          secret (as in spike S5).
#
# It exercises the real producer (`strata-host nix-attest` as
# nix-daemon.service's ExecStartPost, Type=exec) and the real reader
# (`strata-controller check-nix-attestation`) as the controller user, both
# in the controller's own sandbox (ProtectProc=invisible) and with only
# ProtectProc relaxed. Host builds are not enabled; nothing here builds or
# registers roots.
{ self, pkgs }:
let
  secret = "canary-SECRET-123";
in
pkgs.testers.runNixOSTest {
  name = "strata-nix-attest";

  nodes.hv01 =
    { lib, pkgs, ... }:
    {
      imports = [ self.nixosModules.default ];
      environment.systemPackages = [ pkgs.jq ];
      users.users.mallory.isNormalUser = true;
      virtualisation = {
        cores = 2;
        memorySize = 2048;
      };
      networking.interfaces.eth1 = {
        ipv4.addresses = lib.mkForce [ ];
        ipv6.addresses = lib.mkForce [ ];
      };
      # A root-only file included by nix.conf, with a planted secret and a
      # mutable place for configuration changes during the test.
      environment.etc."nix/secret.conf" = {
        text = "access-tokens = example.com=${secret}\n";
        mode = "0600";
      };
      nix.extraOptions = "!include /etc/nix/secret.conf\n";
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
          nixAttestation.enable = true;
        };
      };
    };

  testScript =
    { nodes, ... }:
    let
      hv = nodes.hv01;
      nixPkg = "${hv.nix.package.out}";
      systemctl = "${hv.systemd.package}/bin/systemctl";
      controller = lib': lib'.getExe' hv.strata.package "strata-controller";
    in
    ''
      import json, shlex

      hv = hv01

      NIXPKG = "${nixPkg}"
      SYSTEMCTL = "${systemctl}"
      CTL = "${controller pkgs.lib}"
      STRATA_HOST = "${pkgs.lib.getExe' hv.strata.package "strata-host"}"
      FILE = "/run/strata-nix-attest/config.json"
      SECRET = "${secret}"

      # The controller's own sandbox (strata-controller.service) and
      # identity, including ProtectProc=invisible.
      SANDBOX = ("-p User=strata-controller -p Group=strata-controller "
                 "-p SupplementaryGroups=strata-operators -p NoNewPrivileges=yes "
                 "-p CapabilityBoundingSet= -p ProtectSystem=strict -p ProtectHome=yes "
                 "-p PrivateTmp=yes -p PrivateDevices=yes -p ProtectControlGroups=yes "
                 "-p ProtectKernelTunables=yes -p ProtectKernelModules=yes "
                 "-p 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6'")

      def as_controller(cmd, protect_proc="invisible"):
          return hv.execute(
              f"systemd-run --wait --pipe --quiet --collect {SANDBOX} -p ProtectProc={protect_proc} "
              f"-- /bin/sh -c {shlex.quote(cmd)}")

      def check(protect_proc="invisible"):
          st, out = as_controller(
              f"{CTL} check-nix-attestation --nix-package {NIXPKG} --systemctl {SYSTEMCTL}", protect_proc)
          res = json.loads(out.strip().splitlines()[-1])
          print(f"reader (ProtectProc={protect_proc}): exit {st}: {res}")
          assert (st == 0) == res["accepted"], (st, res)
          return res

      def accepted(protect_proc="invisible"):
          res = check(protect_proc)
          assert res["accepted"], res
          return res

      def refused(fragment, protect_proc="invisible"):
          res = check(protect_proc)
          assert not res["accepted"] and fragment in res["reason"], (fragment, res)
          return res

      def invocation():
          return hv.succeed(f"{SYSTEMCTL} show -P InvocationID nix-daemon.service").strip()

      def doc():
          return json.loads(hv.succeed(f"cat {FILE}"))

      def start_daemon():
          hv.succeed("NIX_REMOTE=daemon nix-store -q --hash /run/current-system >/dev/null")  # socket activation
          hv.wait_for_unit("nix-daemon.service")

      def restart_daemon():
          # Many restarts in a few seconds: clear the start rate limit.
          hv.succeed("systemctl reset-failed nix-daemon.service nix-daemon.socket; systemctl restart nix-daemon.service")
          hv.wait_for_unit("nix-daemon.service")

      hv.wait_for_unit("multi-user.target")
      start_daemon()

      with subtest("unit: Type=exec, producer and invalidator wired"):
          print(hv.execute("journalctl -u nix-daemon.service --no-pager | grep -i 'nix-attest\\|status=' | tail -20")[1])
          print(hv.succeed(f"{SYSTEMCTL} show nix-daemon.service -p Type -p ExecStart -p ExecStartPost -p ExecStopPost -p Environment"))
          assert hv.succeed(f"{SYSTEMCTL} show -P Type nix-daemon.service").strip() == "exec"

      with subtest("publication: root:strata-controller 0640 in a 0750 directory, bound to the invocation"):
          print(hv.succeed("stat -c '%U:%G %a %F' /run/strata-nix-attest " + FILE))
          assert hv.succeed("stat -c '%U:%G %a' /run/strata-nix-attest").strip() == "root:strata-controller 750"
          assert hv.succeed(f"stat -c '%U:%G %a %F' {FILE}").strip() == "root:strata-controller 640 regular file"
          d = doc()
          print(json.dumps(d, indent=1))
          assert d["complete"] and d["invocationId"] == invocation()
          assert d["mainPid"] == int(hv.succeed(f"{SYSTEMCTL} show -P MainPID nix-daemon.service"))
          assert d["argv"] == ["nix-daemon", "--daemon"] and d["nixPackage"] == NIXPKG
          s = d["settings"]
          assert s["sandbox"] == "true" and not s["useCgroups"] and s["storeDefault"] and s["buildersEmpty"], s
          assert [x["role"] for x in d["sources"]][:2] == ["nix.conf", "!include"], d["sources"]
          assert hv.succeed("ls -A /run/strata-nix-attest").split() == ["config.json"]
          hv.succeed("journalctl -u nix-daemon.service | grep 'nix-attest: published for invocation'")

      with subtest("secret exclusion: attestation, journal and reader output"):
          hv.succeed(f"grep -c {SECRET} /etc/nix/secret.conf")
          hv.fail(f"grep -q {SECRET} {FILE}")
          hv.fail(f"grep -q access-tokens {FILE}")
          hv.fail(f"journalctl -b | grep -q {SECRET}")
          st, out = as_controller(f"{CTL} check-nix-attestation --nix-package {NIXPKG} --systemctl {SYSTEMCTL}")
          assert SECRET not in out

      with subtest("reader in the controller's own sandbox (ProtectProc=invisible): accepted without the daemon's /proc entry"):
          main = hv.succeed(f"{SYSTEMCTL} show -P MainPID nix-daemon.service").strip()
          # The controller can't see the daemon's process; root can.
          hv.succeed(f"test -e /proc/{main}/stat")
          st, _ = as_controller(f"test -e /proc/{main}/stat")
          assert st != 0, "the daemon's /proc entry is visible in the controller sandbox"
          res = accepted()
          assert res["invocationId"] == invocation()
          d = doc()
          assert d["mainPid"] == d["execMainPid"] == int(main) and d["startTicks"] > 0, d
          out = as_controller(f"{NIXPKG}/bin/nix --extra-experimental-features nix-command store info --json --store daemon")[1]
          print(out)
          assert json.loads(out)["trusted"] is False

      with subtest("the producer is root-only"):
          before = hv.succeed(f"stat -c %i {FILE}")
          st, out = hv.execute(f"su mallory -c '{STRATA_HOST} nix-attest --invalidate' 2>&1")
          print(out)
          assert st != 0 and "must run as root" in out
          st, _ = as_controller(f"{STRATA_HOST} nix-attest --invalidate")
          assert st != 0
          assert hv.succeed(f"stat -c %i {FILE}") == before
          accepted()

      with subtest("access: other users can't read; the controller can't write"):
          hv.fail(f"su mallory -c 'cat {FILE}'")
          st, _ = as_controller(f"touch /run/strata-nix-attest/x || echo > {FILE}")
          assert st != 0
          st, _ = as_controller(f"{SYSTEMCTL} restart nix-daemon.service")
          assert st != 0

      with subtest("tampering: symbolic link, mode, stale copy restored"):
          old_inv = invocation()
          hv.succeed(f"cp -a {FILE} /root/old.json && mv {FILE} /run/strata-nix-attest/real.json && ln -s real.json {FILE}")
          refused("opening the attestation")
          hv.succeed(f"rm {FILE} && mv /run/strata-nix-attest/real.json {FILE} && chmod 0644 {FILE}")
          refused("mode")
          hv.succeed(f"chmod 0640 {FILE}")
          accepted()
          # A leftover root 0600 temporary file (killed producer) is removed
          # at the next start.
          hv.succeed("install -m 0600 /dev/null /run/strata-nix-attest/.config.json.tmp-old")
          restart_daemon()
          assert invocation() != old_inv
          assert hv.succeed("ls -A /run/strata-nix-attest").split() == ["config.json"]
          assert doc()["invocationId"] == invocation()
          accepted()
          hv.succeed(f"install -m 0640 -o root -g strata-controller /root/old.json {FILE}")
          refused("another nix-daemon invocation")
          restart_daemon()
          accepted()

      with subtest("stop invalidates; socket activation restarts and republishes"):
          hv.succeed("systemctl stop nix-daemon.service")
          hv.fail(f"test -e {FILE}")
          refused("no attestation")
          as_controller(f"{NIXPKG}/bin/nix --extra-experimental-features nix-command store info --store daemon")
          hv.wait_for_unit("nix-daemon.service")
          hv.wait_until_succeeds(f"test -e {FILE}")
          assert doc()["invocationId"] == invocation()
          accepted()

      with subtest("a forbidden variable: no attestation, the daemon keeps running"):
          hv.succeed("mkdir -p /run/systemd/system/nix-daemon.service.d")
          hv.succeed("printf '[Service]\\nEnvironment=NIX_CONFIG=sandbox-fallback\\\\x20=\\\\x20false\\n' > /run/systemd/system/nix-daemon.service.d/test.conf")
          hv.succeed("systemctl daemon-reload")
          restart_daemon()
          hv.fail(f"test -e {FILE}")
          print(hv.succeed("journalctl -u nix-daemon.service -n 20 | grep nix-attest"))
          hv.succeed("journalctl -u nix-daemon.service | grep 'no attestation published: attestation incomplete: forbidden variable NIX_CONFIG'")
          hv.succeed("NIX_REMOTE=daemon nix-store -q --hash /run/current-system")  # the daemon works
          refused("no attestation")
          hv.succeed("rm -r /run/systemd/system/nix-daemon.service.d && systemctl daemon-reload")
          restart_daemon()
          accepted()

      with subtest("configuration change without restart: the attestation still describes the running daemon"):
          hv.succeed("echo 'max-jobs = 2' >> /etc/nix/secret.conf")
          accepted()
          restart_daemon()
          accepted()

      with subtest("use-cgroups = true: published as derived, refused by value and by cgroup placement"):
          hv.succeed("printf 'extra-experimental-features = cgroups\\nuse-cgroups = true\\n' >> /etc/nix/secret.conf")
          restart_daemon()
          hv.succeed("NIX_REMOTE=daemon nix-store -q --hash /run/current-system")
          print(hv.succeed("cat /sys/fs/cgroup/system.slice/nix-daemon.service/cgroup.procs; ls /sys/fs/cgroup/system.slice/nix-daemon.service/"))
          assert doc()["settings"]["useCgroups"] is True
          # K4's placement: a nix-daemon child cgroup, the service's own
          # cgroup.procs without the daemon.
          hv.succeed("test -d /sys/fs/cgroup/system.slice/nix-daemon.service/nix-daemon")
          main = hv.succeed(f"{SYSTEMCTL} show -P MainPID nix-daemon.service").strip()
          assert main not in hv.succeed("cat /sys/fs/cgroup/system.slice/nix-daemon.service/cgroup.procs").split()
          refused("use-cgroups is true")
          # Revert; after a clean restart systemd removes the child cgroup.
          hv.succeed("sed -i '/cgroups/d' /etc/nix/secret.conf")
          restart_daemon()
          print(hv.succeed("ls /sys/fs/cgroup/system.slice/nix-daemon.service/"))
          hv.fail("test -e /sys/fs/cgroup/system.slice/nix-daemon.service/nix-daemon")
          accepted()

      with subtest("the controller's view is not the daemon's"):
          out = as_controller(f"{NIXPKG}/bin/nix --extra-experimental-features nix-command config show access-tokens")[1]
          assert SECRET not in out
    '';
}
