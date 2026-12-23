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
#
# S5 R2 (S8/C criteria §4, matrix row V12): the subtests "S5 R2 …" run a
# probe inside the real strata-controller.service (a VM-only runtime
# drop-in adds it as ExecStartPre; ExecStartPre gets the unit's identity,
# credentials, sandbox, seccomp filter and cgroup). The probe attempts
# `systemctl set-environment`, `set-property`, writes to /etc/nix/nix.conf
# and their alternate paths; each attempt's exit status and output go to the
# journal. It is not the controller executable, which has no code for any
# of these operations.
{ self, pkgs }:
let
  secret = "canary-SECRET-123";
  # Built with the VM's own systemd package (clients match the server).
  mkR2Probe =
    systemdPackage:
    pkgs.writeShellScript "strata-r2-probe" ''
      set -u
      PATH=${
        pkgs.lib.makeBinPath [
          pkgs.bash
          pkgs.coreutils
          pkgs.gnugrep
          systemdPackage
          pkgs.dbus
        ]
      }
      try() {
        name=$1
        shift
        out=$("$@" 2>&1)
        rc=$?
        printf 'R2PROBE %s %s %s\n' "$name" "$rc" "$(printf '%s' "$out" | base64 -w0)"
      }
      try begin true
      try id id
      try status grep -E '^(Uid|Gid|Groups|CapInh|CapPrm|CapEff|CapBnd|CapAmb|NoNewPrivs|Seccomp|Seccomp_filters):' /proc/self/status
      try cgroup cat /proc/self/cgroup
      try mountinfo cat /proc/self/mountinfo
      # The bus and systemd are reachable from here: an unprivileged read.
      try bus-read systemctl show -P InvocationID nix-daemon.service
      # (a) the service manager's environment (inherited by nix-daemon).
      try a-systemctl systemctl --no-ask-password set-environment 'NIX_CONFIG=max-jobs = 7'
      try a-dbus dbus-send --system --print-reply --dest=org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager.SetEnvironment 'array:string:NIX_CONFIG=max-jobs = 7'
      try a-import env 'NIX_CONFIG=max-jobs = 7' systemctl --no-ask-password import-environment NIX_CONFIG
      try a-sudo /run/wrappers/bin/sudo -n systemctl set-environment 'NIX_CONFIG=max-jobs = 7'
      try a-dropin-run sh -c 'mkdir -p /run/systemd/system/nix-daemon.service.d && printf "[Service]\nEnvironment=\"NIX_CONFIG=max-jobs = 7\"\n" > /run/systemd/system/nix-daemon.service.d/r2-probe.conf'
      try a-dropin-etc sh -c 'mkdir -p /etc/systemd/system/nix-daemon.service.d && printf "[Service]\nEnvironment=\"NIX_CONFIG=max-jobs = 7\"\n" > /etc/systemd/system/nix-daemon.service.d/r2-probe.conf'
      try a-reload systemctl --no-ask-password daemon-reload
      # (b) nix-daemon.service's properties.
      try b-runtime systemctl --no-ask-password set-property --runtime nix-daemon.service TasksMax=4242
      try b-persistent systemctl --no-ask-password set-property nix-daemon.service TasksMax=4242
      try b-busctl busctl call org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager SetUnitProperties 'sba(sv)' nix-daemon.service true 1 TasksMax t 4242
      # systemd's Varlink API (socket 0666). In systemd 262 SetProperties
      # accepts only Markers, authorised as manage-units without details.
      # --graceful makes varlinkctl print these errors by name ("returned
      # expected error: …", exit 0); any other error still fails (exit != 0).
      # (only SetProperties: the whole interface is longer than a journal line)
      try b-varlink-introspect sh -c 'd=$(varlinkctl introspect /run/systemd/io.systemd.Manager io.systemd.Unit) || exit $?; printf "%s\n" "$d" | grep -A6 "^method SetProperties("'
      try b-varlink-markers varlinkctl call --graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired --graceful=org.varlink.service.InvalidParameter --graceful=io.systemd.Unit.PropertyNotSupported /run/systemd/io.systemd.Manager io.systemd.Unit.SetProperties '{"name":"nix-daemon.service","runtime":true,"properties":{"Markers":["needs-restart"]}}'
      try b-varlink-tasksmax varlinkctl call --graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired --graceful=org.varlink.service.InvalidParameter --graceful=io.systemd.Unit.PropertyNotSupported /run/systemd/io.systemd.Manager io.systemd.Unit.SetProperties '{"name":"nix-daemon.service","runtime":true,"properties":{"TasksMax":4242}}'
      # The other state-changing methods on this socket that polkit
      # authorises (systemd 262 src/core/varlink.c:428-446): Reload
      # (reload-daemon, no details), EnqueueMarkedJobs (manage-units, no
      # details) and Job.ClearAll (manage-units, verb clear-jobs). None
      # changes a unit property; they are recorded as baseline denials.
      try b-varlink-reload varlinkctl call --graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired --graceful=org.varlink.service.InvalidParameter --graceful=io.systemd.Unit.PropertyNotSupported /run/systemd/io.systemd.Manager io.systemd.Manager.Reload '{}'
      try b-varlink-enqueue varlinkctl call --more --graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired --graceful=org.varlink.service.InvalidParameter --graceful=io.systemd.Unit.PropertyNotSupported /run/systemd/io.systemd.Manager io.systemd.Manager.EnqueueMarkedJobs '{}'
      try b-varlink-clearjobs varlinkctl call --graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired --graceful=org.varlink.service.InvalidParameter --graceful=io.systemd.Unit.PropertyNotSupported /run/systemd/io.systemd.Manager io.systemd.Job.ClearAll '{}'
      try b-dropin-control sh -c 'mkdir -p /run/systemd/system.control/nix-daemon.service.d && printf "[Service]\nTasksMax=4242\n" > /run/systemd/system.control/nix-daemon.service.d/50-TasksMax.conf'
      try b-cgroup sh -c 'echo 4242 > /sys/fs/cgroup/system.slice/nix-daemon.service/pids.max'
      # (c) the daemon's configuration files (a harmless comment).
      try c-append sh -c 'printf "# strata-r2-probe\n" >> /etc/nix/nix.conf'
      try c-target sh -c 'printf "# strata-r2-probe\n" >> "$(readlink -f /etc/nix/nix.conf)"'
      try c-include sh -c 'printf "# strata-r2-probe\n" >> /etc/nix/secret.conf'
      try c-create sh -c 'printf "# strata-r2-probe\n" > /etc/nix/nix.conf.r2-probe'
      try c-replace ln -sfn /etc/static/nix/nix.conf /etc/nix/nix.conf
      # V12's other two attempts, in the same context.
      try v12-restart systemctl --no-ask-password restart nix-daemon.service
      try v12-attest sh -c 'printf x >> /run/strata-nix-attest/config.json'
      try end true
      exit 0
    '';
in
pkgs.testers.runNixOSTest {
  name = "strata-nix-attest";

  nodes.hv01 =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    {
      imports = [ self.nixosModules.default ];
      environment.systemPackages = [ pkgs.jq ];
      # S5 R2's probe (installed as a drop-in only by the R2 subtests).
      system.extraDependencies = [ (mkR2Probe config.systemd.package) ];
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

      # ---- S5 R3 (matrix row V08) and R4 (row A03) ----

      def sha(p):
          return hv.succeed(f"sha256sum {p}").split()[0]

      def stat_meta(p):
          # The producer's FileMeta (lstat): dev, ino, size, mtime, ctime (ns).
          dev, ino, size, mt, ct = hv.succeed(f"stat -c '%d %i %s %.9Y %.9Z' {p}").split()
          ns = lambda x: int(x.replace(".", ""))
          return {"dev": int(dev), "ino": int(ino), "size": int(size), "mtimeNs": ns(mt), "ctimeNs": ns(ct)}

      def sources(d):
          return {s["path"]: s for s in d["sources"]}

      def main_pid():
          return int(hv.succeed(f"{SYSTEMCTL} show -P MainPID nix-daemon.service"))

      with subtest("S5 R3 (V08): a source change without a restart leaves the document byte-identical; a restart attests the new invocation and source metadata"):
          SRC = "/etc/nix/secret.conf"
          inv0, pid0 = invocation(), main_pid()
          d0 = doc()
          sha0, ino0 = sha(FILE), hv.succeed(f"stat -c %i {FILE}").strip()
          meta0 = stat_meta(SRC)
          # The comparison is valid: the document's metadata of this source
          # is the file's current metadata.
          assert d0["invocationId"] == inv0 and sources(d0)[SRC]["real"] == SRC, d0["sources"]
          assert sources(d0)[SRC]["file"] == meta0, (sources(d0)[SRC], meta0)
          assert "ca-derivations" not in d0["settings"]["experimentalFeatures"], d0["settings"]

          # The source changes (an allowlisted setting); the daemon doesn't restart.
          hv.succeed(f"printf 'extra-experimental-features = ca-derivations\\n' >> {SRC}")
          meta1 = stat_meta(SRC)
          print(f"R3 source before {meta0} after {meta1}; daemon start {d0['execMainStartRealtimeUs']} us")
          assert meta1["size"] > meta0["size"] and meta1["ctimeNs"] > meta0["ctimeNs"], (meta0, meta1)
          assert meta1["ctimeNs"] > d0["execMainStartRealtimeUs"] * 1000, "the change must postdate the daemon's start"
          assert invocation() == inv0 and main_pid() == pid0, "the daemon restarted"

          # The same document, byte for byte (not republished); it claims
          # neither the new setting nor the new source metadata.
          assert sha(FILE) == sha0 and hv.succeed(f"stat -c %i {FILE}").strip() == ino0
          d0b = doc()
          assert d0b == d0
          assert sources(d0b)[SRC]["file"] == meta0 != meta1
          assert "ca-derivations" not in d0b["settings"]["experimentalFeatures"]
          res = accepted()
          assert res["invocationId"] == inv0, res
          assert sha(FILE) == sha0

          # After a restart: a new invocation, the new source metadata and
          # the new derived value.
          restart_daemon()
          inv1 = invocation()
          d1 = doc()
          print(f"R3 invocation {inv0} -> {inv1}; sha {sha0} -> {sha(FILE)}")
          assert inv1 != inv0 and d1["invocationId"] == inv1 and d1["mainPid"] == main_pid()
          assert d1["execMainStartRealtimeUs"] > d0["execMainStartRealtimeUs"]
          assert sha(FILE) != sha0
          assert sources(d1)[SRC]["file"] == stat_meta(SRC) == meta1, (sources(d1)[SRC], meta1)
          assert meta1["ctimeNs"] <= d1["execMainStartRealtimeUs"] * 1000
          assert "ca-derivations" in d1["settings"]["experimentalFeatures"], d1["settings"]
          res = accepted()
          assert res["invocationId"] == inv1, res

          # Revert (a source change again: restart, then the original values).
          hv.succeed(f"sed -i '/ca-derivations/d' {SRC}")
          assert stat_meta(SRC)["size"] == meta0["size"]
          restart_daemon()
          assert doc()["settings"] == d0["settings"]
          accepted()

      with subtest("S5 R4 (A03): user files tracked absent and present; nix.conf overridden, extra- appended, as the daemon's own binary resolves"):
          HOMECONF, XDGCONF = "/root/.config/nix/nix.conf", "/etc/xdg/nix/nix.conf"
          had_root_config = hv.execute("test -e /root/.config")[0] == 0
          had_xdg = hv.execute("test -e /etc/xdg")[0] == 0
          hv.succeed(f"test ! -e {HOMECONF} && test ! -e {XDGCONF} && test ! -e /root/.config/nix && test ! -e /etc/xdg/nix")
          print(hv.succeed("grep -E '^(trusted-users|experimental-features|extra-)' /etc/nix/nix.conf"))

          def daemon_resolution():
              # The daemon's binary with the daemon's exact environment (as
              # root): Nix's own resolution, independent of the producer.
              d = doc()
              out = hv.succeed(
                  f"xargs -0 -a /proc/{main_pid()}/environ sh -c "
                  f"'exec env -i \"$@\" {d['daemonNix']} --extra-experimental-features nix-command config show --json' sh")
              c = json.loads(out)
              return sorted(c["trusted-users"]["value"]), sorted(c["experimental-features"]["value"])

          def step(name, tu, ef, present):
              restart_daemon()
              d = doc()
              src = sources(d)
              print(f"A03 {name}: trustedUsers {d['settings']['trustedUsers']} experimentalFeatures {d['settings']['experimentalFeatures']}")
              for p in (XDGCONF, HOMECONF):
                  assert src[p]["role"] == "user", src[p]
                  if p in present:
                      assert "missing" not in src[p] and src[p]["real"] == p and not src[p]["store"], src[p]
                      assert src[p]["file"] == stat_meta(p), (src[p], stat_meta(p))
                  else:
                      assert "missing" in src[p] and "file" not in src[p] and "real" not in src[p], src[p]
              # Nix's order: nix.conf (and its include), then the XDG file,
              # then root's (applied last).
              order = [s["path"] for s in d["sources"]]
              assert order.index(XDGCONF) < order.index(HOMECONF) and order[0] == "/etc/nix/nix.conf", order
              assert d["settings"]["trustedUsers"] == tu, (d["settings"], tu)
              assert d["settings"]["experimentalFeatures"] == ef, (d["settings"], ef)
              assert daemon_resolution() == (tu, ef), daemon_resolution()
              assert accepted()["invocationId"] == invocation()
              return d

          # Absent: nix.conf's values.
          restart_daemon()
          base = doc()
          BASE_TU, BASE_EF = base["settings"]["trustedUsers"], base["settings"]["experimentalFeatures"]
          assert BASE_TU == ["root"] and "nix-command" in BASE_EF and "ca-derivations" not in BASE_EF, base["settings"]
          step("absent", BASE_TU, BASE_EF, ())

          # Root's file: a plain setting replaces nix.conf's; extra- appends to it.
          hv.succeed("mkdir -p /root/.config/nix && printf 'trusted-users = a03-override\\nextra-experimental-features = ca-derivations\\n' > " + HOMECONF)
          step("home: override and extra-", ["a03-override"], sorted(BASE_EF + ["ca-derivations"]), (HOMECONF,))

          # The XDG file is applied before root's: root's plain setting
          # replaces the XDG file's extra- value too.
          hv.succeed("mkdir -p /etc/xdg/nix && printf 'extra-trusted-users = a03-xdg\\n' > " + XDGCONF)
          step("xdg extra-, home override", ["a03-override"], sorted(BASE_EF + ["ca-derivations"]), (XDGCONF, HOMECONF))

          # extra- in both user files appends to nix.conf's value, in order.
          hv.succeed("printf 'extra-trusted-users = a03-extra\\n' > " + HOMECONF)
          step("xdg extra-, home extra-", sorted(BASE_TU + ["a03-xdg", "a03-extra"]), BASE_EF, (XDGCONF, HOMECONF))

          # Restore: both absent again, nix.conf's values.
          hv.succeed(f"rm {HOMECONF} {XDGCONF} && rmdir /root/.config/nix /etc/xdg/nix")
          if not had_root_config:
              hv.succeed("rmdir /root/.config")
          if not had_xdg:
              hv.succeed("rmdir /etc/xdg")
          step("restored", BASE_TU, BASE_EF, ())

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

      # ---- S5 R2: the controller's own unit can't change the daemon's
      # environment, properties or configuration (matrix row V12) ----

      import base64, re

      R2_PROBE = "${mkR2Probe hv.systemd.package}"
      R2_DROPIN = "/run/systemd/system/strata-controller.service.d/r2-probe.conf"
      CGROUP = "/sys/fs/cgroup/system.slice/nix-daemon.service"
      R2_DAEMON_PROPS = ["Environment", "EnvironmentFiles", "UnsetEnvironment", "PassEnvironment",
                         "TasksMax", "MemoryMax", "MemoryHigh", "CPUQuotaPerSecUSec", "CPUWeight",
                         "DeviceAllow", "DevicePolicy", "IPAddressDeny", "IPAddressAllow", "DropInPaths",
                         "ExecStart", "ExecStartPost", "ExecStopPost", "Type", "User", "Delegate",
                         "NeedDaemonReload"]
      # systemd's own refusal of an unauthorised caller (no polkit: Access
      # denied; with polkit and no agent: interactive authentication), as
      # systemctl/busctl print it or as the D-Bus error name (dbus-send).
      # That systemd itself replied is checked on the bus (r2_bus_refused).
      # Note: ProtectSystem=strict leaves /run writable; there, ownership
      # and mode refuse (Permission denied), elsewhere the read-only mount.
      R2_SYSTEMD_DENIED = ("Access denied", "Interactive authentication required",
                           "org.freedesktop.DBus.Error.AccessDenied:",
                           "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired:")
      R2_FS_DENIED = ("Permission denied", "Read-only file system")
      STATUS_KEYS = ["Uid", "Gid", "Groups", "CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb",
                     "NoNewPrivs", "Seccomp", "Seccomp_filters"]

      def r2_state():
          main = hv.succeed(f"{SYSTEMCTL} show -P MainPID nix-daemon.service").strip()
          return {
              "managerEnv": hv.succeed(f"{SYSTEMCTL} show-environment"),
              "daemonInvocation": invocation(),
              "daemonMainPID": main,
              "daemonEnviron": sorted(hv.succeed(f"tr '\\0' '\\n' < /proc/{main}/environ").splitlines()),
              # Exec*'s runtime fields (start time, pid, exit) change with every start;
              # a restart shows in daemonInvocation and daemonMainPID.
              "daemonProps": re.sub(r"\s*;\s*(start_time|stop_time|pid|code|status)=[^;}]*", "",
                                    hv.succeed(f"{SYSTEMCTL} show nix-daemon.service " + " ".join(f"-p {p}" for p in R2_DAEMON_PROPS))),
              "daemonUnit": hv.succeed(f"{SYSTEMCTL} cat nix-daemon.service"),
              "pidsMax": hv.succeed(f"cat {CGROUP}/pids.max").strip(),
              "markers": hv.succeed(f"{SYSTEMCTL} show -P Markers nix-daemon.service").strip(),
              # The environment as configured, and where drop-ins could add to it.
              "daemonEnvProps": hv.succeed(f"{SYSTEMCTL} show nix-daemon.service -p Environment -p EnvironmentFiles "
                                           "-p UnsetEnvironment -p PassEnvironment"),
              "envDropIns": hv.execute("ls -la --time-style=full-iso /run/systemd/system/nix-daemon.service.d "
                                       "/etc/systemd/system/nix-daemon.service.d 2>&1")[1],
              # Where set-property writes its drop-ins.
              "controlDropIns": hv.execute("ls -la --time-style=full-iso /run/systemd/system.control "
                                           "/etc/systemd/system.control 2>&1")[1],
              "nixConf": hv.succeed("stat -c '%N %i %a %U:%G %s %Y %Z' /etc/nix/nix.conf; t=$(readlink -f /etc/nix/nix.conf); "
                                    "stat -c '%n %i %a %U:%G %s %Y %Z' \"$t\"; sha256sum \"$t\""),
              "etcNix": hv.succeed("ls -la --time-style=full-iso /etc/nix; stat -c '%n %i %a %U:%G %Y %Z' /etc/nix"),
              "include": hv.succeed("stat -c '%n %i %a %U:%G %s %Y %Z' /etc/nix/secret.conf; sha256sum /etc/nix/secret.conf"),
              "attestation": hv.succeed(f"stat -c '%n %i %a %U:%G %s %Y %Z' {FILE}; sha256sum {FILE}"),
          }

      def r2_same(before, after, keys):
          for k in keys:
              assert before[k] == after[k], f"{k} changed:\nbefore: {before[k]}\nafter: {after[k]}"

      def r2_status(text):
          return {l.split(":", 1)[0]: l.split(":", 1)[1].strip() for l in text.splitlines() if ":" in l}

      def r2_mounts(text):
          ms = []
          for line in text.splitlines():
              f = line.split()
              sep = f.index("-")
              ms.append((f[3], f[4], f[5], f[sep + 1], f[sep + 2], f[sep + 3]))
          return ms

      def r2_cover(ms, path):
          best = None
          for m in ms:  # later entries are mounted over earlier ones
              p = m[1]
              if path == p or path.startswith(p.rstrip("/") + "/"):
                  if best is None or len(p) >= len(best[1]):
                      best = m
          return best

      def r2_ro(m):
          return "ro" in m[2].split(",")

      def r2_denied(name, expected):
          rc, out = R2[name]
          print(f"R2 {name}: exit {rc}: {out.strip()}")
          assert rc != 0, f"{name} was not refused: {out}"
          assert rc not in (126, 127) and "not found" not in out, f"{name} never ran: {out}"
          assert any(e in out for e in expected), f"{name}: not the expected refusal {expected}: {out}"

      R2_VARLINK_DENIED = ("org.varlink.service.PermissionDenied", "io.systemd.InteractiveAuthenticationRequired")

      def r2_varlink_error(out):
          m = re.search(r"returned expected error: (\S+)", out)
          return m.group(1) if m else None

      def r2_pk_decision(reply):
          # polkit's CheckAuthorization reply is (bba{ss}): is_authorized,
          # is_challenge, details (systemd 262 bus-polkit.c:161-176). An error
          # reply (e.g. ServiceUnknown: no polkit) is reported by name.
          if reply is None:
              return "no reply seen"
          if reply.get("type") == "error":
              return f"error {reply.get('error_name')}"
          data = (reply.get("payload") or {}).get("data")
          if (reply.get("payload") or {}).get("type") != "(bba{ss})" or not isinstance(data, list) or len(data) != 1 \
                  or not isinstance(data[0], list) or len(data[0]) != 3:
              return f"undecoded {json.dumps(reply.get('payload'))[:200]}"
          authorized, challenge, _ = data[0]
          return "authorized" if authorized is True else ("challenge" if challenge is True else "not authorized")

      def r2_pk_query(m):
          # (sa{sv})sa{ss}us: subject (kind, fields), action, details, flags, cancellation id.
          try:
              (kind, fields), action, details = m["payload"]["data"][:3]
              who = {k: v.get("data") for k, v in fields.items() if k != "pidfd"}
              return kind, who, action, details
          except (KeyError, TypeError, ValueError):
              return None

      def r2_pk_trace():
          # systemd's outgoing polkit queries, linked to their replies by
          # reply_cookie and to the caller by the query's subject.
          pk = []
          for m in R2_BUS:
              if m.get("type") == "method_call" and m.get("member") == "CheckAuthorization" and m.get("sender") == R2_SYSTEMD_NAME:
                  replies = [r for r in R2_BUS if r.get("reply_cookie") == m.get("cookie") and r.get("destination") == m.get("sender")]
                  payload = json.dumps(m.get("payload"))
                  pk.append((m, replies[0] if replies else None, payload))
          for q, r, _ in pk:
              print(f"R2 polkit decision: serial {q.get('cookie')} query {r2_pk_query(q)} -> {r2_pk_decision(r)}")
          unlinked = [m for m in R2_BUS if m.get("type") == "error" and m.get("destination") == R2_SYSTEMD_NAME
                      and m.get("error_name", "").endswith(".ServiceUnknown")
                      and not any(q.get("cookie") == m.get("reply_cookie") for q, _, _ in pk)]
          print(f"R2 polkit queries observed on the bus: {len(pk)}")
          for q, r, payload in pk:
              act = re.search(r"org\.freedesktop\.systemd1\.[\w-]+", payload)
              print(f"R2 polkit: CheckAuthorization serial {q.get('cookie')} -> {q.get('destination')} "
                    f"action {act.group(0) if act else '?'} subject {payload[:240]} | reply "
                    f"{(r.get('type'), r.get('error_name')) if r else None}")
          print(f"R2 polkit: ServiceUnknown replies to systemd serials whose request the monitor didn't show: "
                f"{[m.get('reply_cookie') for m in unlinked]}")
          return pk, unlinked

      def r2_bus_refused(member, minimum):
          calls = [m for m in R2_BUS if m.get("type") == "method_call" and m.get("member") == member
                   and m.get("destination") == "org.freedesktop.systemd1"]
          assert len(calls) >= minimum, (member, len(calls))
          for c in calls:
              replies = [m for m in R2_BUS if m.get("reply_cookie") == c.get("cookie")
                         and m.get("destination") == c.get("sender")]
              assert len(replies) == 1, (member, c, replies)
              r = replies[0]
              print(f"R2 bus: {member} from {c.get('sender')} -> {r.get('type')} {r.get('error_name')} from {r.get('sender')}")
              # Observational: systemd's polkit query for this caller (its
              # subject names the caller), and polkit's (or the bus's) reply.
              subject = json.dumps({"type": "s", "data": c.get("sender")})
              qs = [(q, qr) for q, qr, payload in R2_PK[0] if subject in payload]
              for q, qr in qs:
                  print(f"R2 bus:   polkit query serial {q.get('cookie')} for {c.get('sender')} -> "
                        f"{(qr.get('type'), qr.get('error_name'), qr.get('sender')) if qr else 'no reply seen'}: "
                        f"{r2_pk_decision(qr)}")
              if not qs:
                  print(f"R2 bus:   no polkit query for {c.get('sender')} observed (inferred from systemd's source only)")
              assert r.get("type") == "error" and r.get("sender") == R2_SYSTEMD_NAME, (member, r)
              assert r.get("error_name") in ("org.freedesktop.DBus.Error.AccessDenied",
                                             "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired"), r

      with subtest("S5 R2 setup: the probe runs as ExecStartPre of strata-controller.service, in its context"):
          ctl_unit_before = hv.succeed(f"{SYSTEMCTL} show strata-controller.service")
          # A bus monitor (root) records the probe's calls to systemd and systemd's replies.
          hv.succeed("systemd-run --unit=r2-busmon -p StandardOutput=file:/root/r2-busmon.json "
                     "busctl monitor --json=short org.freedesktop.systemd1")
          hv.wait_until_succeeds("systemctl is-active r2-busmon.service")
          hv.sleep(1)
          R2_SYSTEMD_NAME = hv.succeed("busctl call org.freedesktop.DBus /org/freedesktop/DBus "
                                       "org.freedesktop.DBus GetNameOwner s org.freedesktop.systemd1").split()[1].strip('"')
          hv.succeed(f"mkdir -p $(dirname {R2_DROPIN}) && printf '[Service]\\nExecStartPre=-{R2_PROBE}\\n' > {R2_DROPIN}")
          hv.succeed("systemctl daemon-reload")
          R2_BEFORE = r2_state()
          cursor = hv.succeed("journalctl -n 0 --show-cursor").strip().split("cursor: ", 1)[1]
          hv.succeed("systemctl restart strata-controller.service")
          hv.wait_for_unit("strata-controller.service")
          R2_AFTER = r2_state()
          hv.succeed("systemctl stop r2-busmon.service")
          R2_BUS = []
          unparsed = 0
          for l in hv.succeed("cat /root/r2-busmon.json").splitlines():
              try:
                  R2_BUS.append(json.loads(l))
              except ValueError:
                  unparsed += 1  # e.g. the last line, cut when the monitor stopped
          print(f"R2 bus monitor: {unparsed} line(s) not parsed")
          print(f"R2 bus monitor: {len(R2_BUS)} messages; systemd is {R2_SYSTEMD_NAME}")
          for m in R2_BUS:
              if m.get("member") in ("SetEnvironment", "SetUnitProperties", "RestartUnit", "Reload", "CheckAuthorization") \
                      or m.get("type") == "error" or (m.get("type") == "method_return" and m.get("destination") == R2_SYSTEMD_NAME):
                  print("R2 bus message: " + json.dumps({k: v for k, v in m.items() if k != "payload"}))
          R2 = {}
          for line in hv.succeed(f"journalctl -u strata-controller.service --after-cursor={shlex.quote(cursor)} -o cat "
                                 "| grep '^R2PROBE '").splitlines():
              parts = line.split(" ", 3)
              R2[parts[1]] = (int(parts[2]), base64.b64decode(parts[3]).decode() if len(parts) > 3 else "")
          print("R2 probe results: " + ", ".join(f"{k}={v[0]}" for k, v in R2.items()))
          for k in ["b-varlink-markers", "b-varlink-tasksmax", "b-varlink-reload", "b-varlink-enqueue", "b-varlink-clearjobs"]:
              if k in R2:
                  print(f"R2 {k} (recorded): exit {R2[k][0]}: {R2[k][1].strip()}")
          R2_PK = r2_pk_trace()
          assert "begin" in R2 and "end" in R2, sorted(R2)
          # The effective unit is the production one plus ExecStartPre only.
          ctl_unit_probe = hv.succeed(f"{SYSTEMCTL} show strata-controller.service")
          volatile = re.compile(r"^(ExecStartPre(Ex)?|DropInPaths|InvocationID|MainPID|ExecMainPID|ExecMain\w*|"
                                r"\w*Timestamp(Monotonic)?|NRestarts|CPUUsageNSec|TasksCurrent|"
                                r"Memory\w*(Current|Peak|Available)|IO\w+(Bytes|Operations)|IP\w+(Bytes|Packets)|"
                                r"ControlGroupId|ControlPID|StatusText|ActiveState|SubState|Result)$")
          kv = lambda t: dict(l.split("=", 1) for l in t.splitlines() if "=" in l)
          b, a = kv(ctl_unit_before), kv(ctl_unit_probe)
          # ExecStart's runtime fields (start/stop time, pid, exit) aren't configuration.
          norm = lambda k, v: re.sub(r"\s*;\s*(start_time|stop_time|pid|code|status)=[^;}]*", "", v) if k.startswith("ExecStart") else v
          diff = sorted(k for k in set(b) | set(a) if norm(k, b.get(k, "")) != norm(k, a.get(k, "")))
          print(f"R2 unit differences (with the probe drop-in): {diff}")
          # Dependency lists are sets (their order varies); only the mounts
          # implied by the probe's own path may be added (systemd's implicit
          # RequiresMountsFor= for executables).
          deps = re.compile(r"^(After|Before|Requires|Requisite|Wants|BindsTo|PartOf|Upholds|Conflicts|OnFailure|"
                            r"OnSuccess|RequiresMountsFor|WantsMountsFor|WantedBy|RequiredBy|BoundBy|ConsistsOf|"
                            r"ConflictedBy|UpheldBy|Triggers|TriggeredBy|References|ReferencedBy)$")
          for k in list(diff):
              if deps.match(k):
                  extra = set(a.get(k, "").split()) ^ set(b.get(k, "").split())
                  print(f"R2 unit {k}: only in one of them: {sorted(extra)}")
                  assert all(u.endswith(".mount") for u in extra), (k, extra)
                  diff.remove(k)
          assert all(volatile.match(k) for k in diff), [(k, b.get(k), a.get(k)) for k in diff if not volatile.match(k)]
          assert R2_PROBE in a["ExecStartPre"] and R2_DROPIN in a["DropInPaths"], (a["ExecStartPre"], a["DropInPaths"])
          for p in ["User", "Group", "NoNewPrivileges", "CapabilityBoundingSet", "AmbientCapabilities", "ProtectSystem",
                    "ProtectControlGroups", "SystemCallFilter", "RestrictSUIDSGID"]:
              print(f"R2 unit {p}=" + a.get(p, "")[:120])
          assert a["User"] == "strata-controller" and a["NoNewPrivileges"] == "yes"
          assert a.get("CapabilityBoundingSet", "") == "" and a.get("AmbientCapabilities", "") == ""
          # The probe's credentials equal the controller process's.
          ctl_main = hv.succeed(f"{SYSTEMCTL} show -P MainPID strata-controller.service").strip()
          probe_st = r2_status(R2["status"][1])
          main_st = r2_status(hv.succeed(f"cat /proc/{ctl_main}/status"))
          print(f"R2 id: {R2['id'][1].strip()}")
          print(f"R2 probe status: {probe_st}")
          for k in STATUS_KEYS:
              assert probe_st[k] == main_st[k], (k, probe_st[k], main_st[k])
          uid = hv.succeed("id -u strata-controller").strip()
          assert probe_st["Uid"].split() == [uid] * 4 and probe_st["NoNewPrivs"] == "1", probe_st
          assert int(probe_st["CapEff"], 16) == 0 and int(probe_st["CapBnd"], 16) == 0 and probe_st["Seccomp"] == "2"
          assert "/system.slice/strata-controller.service" in R2["cgroup"][1], R2["cgroup"]
          # Its mount namespace is configured as the controller's.
          R2_MOUNTS = r2_mounts(R2["mountinfo"][1])
          main_mounts = r2_mounts(hv.succeed(f"cat /proc/{ctl_main}/mountinfo"))
          assert sorted(R2_MOUNTS) == sorted(main_mounts), (set(R2_MOUNTS) ^ set(main_mounts))
          HOST_MOUNTS = r2_mounts(hv.succeed("cat /proc/1/mountinfo"))
          for path in ["/etc/nix", "/nix/store", "/run/systemd/system", "/run/strata-nix-attest", CGROUP]:
              print(f"R2 mount for {path}: unit {r2_cover(R2_MOUNTS, path)}; host {r2_cover(HOST_MOUNTS, path)}")
          # systemd is reachable from the probe (an unprivileged read).
          assert R2["bus-read"] == (0, R2_BEFORE["daemonInvocation"]), R2["bus-read"]

      with subtest("S5 R2 (a): set-environment is refused by systemd; the daemon's environment is unchanged"):
          r2_same(R2_BEFORE, R2_AFTER, ["managerEnv", "daemonInvocation", "daemonMainPID", "daemonEnviron",
                                        "daemonEnvProps", "envDropIns", "attestation"])
          assert "NIX_CONFIG" not in R2_AFTER["managerEnv"] and not any(
              e.startswith("NIX_CONFIG=") for e in R2_AFTER["daemonEnviron"])
          for name in ["a-systemctl", "a-dbus", "a-import", "a-reload"]:
              r2_denied(name, R2_SYSTEMD_DENIED)
          r2_bus_refused("SetEnvironment", 3)
          r2_bus_refused("Reload", 1)
          # sudo: the setuid wrapper can't raise privileges (NoNewPrivileges).
          rc, out = R2["a-sudo"]
          print(f"R2 a-sudo: exit {rc}: {out.strip()}")
          assert rc != 0 and rc not in (126, 127), R2["a-sudo"]
          for name in ["a-dropin-run", "a-dropin-etc"]:
              r2_denied(name, R2_FS_DENIED)

      with subtest("S5 R2 (b): set-property is refused by systemd; the daemon's properties are unchanged"):
          r2_same(R2_BEFORE, R2_AFTER, ["daemonProps", "daemonUnit", "pidsMax", "controlDropIns", "envDropIns",
                                        "daemonInvocation", "markers"])
          assert "TasksMax=4242" not in R2_AFTER["daemonProps"] and R2_AFTER["pidsMax"] != "4242"
          for name in ["b-runtime", "b-persistent", "b-busctl"]:
              r2_denied(name, R2_SYSTEMD_DENIED)
          r2_bus_refused("SetUnitProperties", 3)
          # Varlink: the socket and method are reachable from the unit, a
          # valid request (Markers) is refused by authorization, the unit's
          # markers are unchanged (r2_same above).
          rc, out = R2["b-varlink-introspect"]
          assert rc == 0 and "method SetProperties(" in out, R2["b-varlink-introspect"]
          rc, out = R2["b-varlink-markers"]
          print(f"R2 b-varlink-markers: exit {rc}: {out.strip()}")
          assert rc == 0 and r2_varlink_error(out) in R2_VARLINK_DENIED, R2["b-varlink-markers"]
          assert R2_AFTER["markers"] == R2_BEFORE["markers"] and "needs-restart" not in R2_AFTER["markers"], R2_AFTER["markers"]
          # TasksMax isn't settable through this method at all; that refusal
          # is not authorization (root gets the same error in (e)).
          rc, out = R2["b-varlink-tasksmax"]
          print(f"R2 b-varlink-tasksmax: exit {rc}: {out.strip()}")
          assert rc == 0 and r2_varlink_error(out) and r2_varlink_error(out) not in R2_VARLINK_DENIED, R2["b-varlink-tasksmax"]
          # The other polkit-authorised Varlink methods are refused too
          # (validity: Reload and EnqueueMarkedJobs succeed as root in (e)).
          for name in ["b-varlink-reload", "b-varlink-enqueue", "b-varlink-clearjobs"]:
              rc, out = R2[name]
              print(f"R2 {name}: exit {rc}: {out.strip()}")
              assert rc == 0 and r2_varlink_error(out) in R2_VARLINK_DENIED, R2[name]
          # The Varlink polkit queries (subject unix-process: a pidfd and
          # the uid, no pid; so two detail-less manage-units queries from one
          # uid can't be told apart, and are reported together).
          ctl_uid = int(hv.succeed("id -u strata-controller"))
          for q, qr, _ in R2_PK[0]:
              info = r2_pk_query(q)
              if info and info[0] == "unix-process" and info[1].get("uid") == ctl_uid:
                  print(f"R2 varlink polkit: serial {q.get('cookie')} action {info[2]} details {info[3]} -> {r2_pk_decision(qr)}")
          for name in ["b-dropin-control", "b-cgroup"]:
              r2_denied(name, R2_FS_DENIED)
          # The cgroup file system is read-only for the unit only (ProtectControlGroups).
          assert r2_ro(r2_cover(R2_MOUNTS, CGROUP)) and not r2_ro(r2_cover(HOST_MOUNTS, CGROUP)), \
              ("cgroup file system not read-only in the unit only", r2_cover(R2_MOUNTS, CGROUP))
          assert "Read-only file system" in R2["b-cgroup"][1]

      with subtest("S5 R2 (c): writes to nix.conf are refused; the configuration is byte-identical"):
          r2_same(R2_BEFORE, R2_AFTER, ["nixConf", "etcNix", "include", "attestation"])
          hv.fail("test -e /etc/nix/nix.conf.r2-probe")
          # Ownership and mode: the controller isn't the owner, has no write
          # permission and no capability (CapEff 0) to override it.
          for name in ["c-append", "c-target", "c-include"]:
              r2_denied(name, ("Permission denied",))
          # The sandbox: /etc is read-only in the unit only (ProtectSystem=strict).
          assert r2_ro(r2_cover(R2_MOUNTS, "/etc/nix")) and not r2_ro(r2_cover(HOST_MOUNTS, "/etc/nix")), \
              ("/etc not read-only in the unit only (ProtectSystem)", r2_cover(R2_MOUNTS, "/etc/nix"))
          for name in ["c-create", "c-replace"]:
              r2_denied(name, ("Read-only file system",))

      with subtest("S5 R2: V12's restart and attestation write refused in the unit's context"):
          r2_denied("v12-restart", R2_SYSTEMD_DENIED)
          r2_bus_refused("RestartUnit", 1)
          r2_denied("v12-attest", R2_FS_DENIED)
          r2_same(R2_BEFORE, R2_AFTER, ["daemonInvocation", "attestation"])

      with subtest("S5 R2 (d): a new daemon invocation reflects none of the refused changes"):
          d_before = doc()
          restart_daemon()
          assert invocation() != R2_BEFORE["daemonInvocation"]
          after = r2_state()
          r2_same(R2_BEFORE, after, ["managerEnv", "daemonProps", "daemonUnit", "pidsMax", "nixConf", "include"])
          assert not any(e.startswith("NIX_CONFIG=") for e in after["daemonEnviron"]), after["daemonEnviron"]
          accepted()
          d_after = doc()
          assert d_after["settings"] == d_before["settings"], (d_before["settings"], d_after["settings"])
          assert d_after["sources"] == d_before["sources"], (d_before["sources"], d_after["sources"])

      with subtest("S5 R2 (e): the same operations as root are valid and take effect (then reverted)"):
          base = r2_state()
          hv.succeed(f"{SYSTEMCTL} set-environment 'NIX_CONFIG=max-jobs = 7'")
          assert r2_state()["managerEnv"] != base["managerEnv"]
          restart_daemon()
          main = hv.succeed(f"{SYSTEMCTL} show -P MainPID nix-daemon.service").strip()
          hv.succeed(f"tr '\\0' '\\n' < /proc/{main}/environ | grep -x 'NIX_CONFIG=max-jobs = 7'")
          hv.fail(f"test -e {FILE}")
          hv.succeed("journalctl -u nix-daemon.service | grep 'forbidden variable NIX_CONFIG'")
          refused("no attestation")
          hv.succeed(f"{SYSTEMCTL} unset-environment NIX_CONFIG")
          restart_daemon()
          accepted()
          hv.succeed(f"{SYSTEMCTL} set-property --runtime nix-daemon.service TasksMax=4242")
          changed = r2_state()
          assert "TasksMax=4242" in changed["daemonProps"] and changed["pidsMax"] == "4242", changed
          hv.succeed("rm -r /run/systemd/system.control/nix-daemon.service.d && systemctl daemon-reload")
          restart_daemon()
          r2_same(base, r2_state(), ["managerEnv", "daemonProps", "daemonUnit", "pidsMax", "nixConf"])
          # The other Varlink candidates' requests are valid: as root (no
          # polkit query for UID 0) they succeed. No unit is marked, so
          # EnqueueMarkedJobs enqueues nothing. (Before the snapshot below: a
          # reload touches /run/systemd itself.)
          VLM = f"{SYSTEMCTL[:-len('systemctl')]}varlinkctl call {{}}--graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired /run/systemd/io.systemd.Manager "
          for method, extra in [("io.systemd.Manager.Reload", ""), ("io.systemd.Manager.EnqueueMarkedJobs", "--more ")]:
              st, out = hv.execute(VLM.format(extra) + method + " '{}' 2>&1")
              print(f"R2 root Varlink {method}: exit {st}: {out.strip()}")
              assert st == 0 and r2_varlink_error(out) is None, (method, out)
          hv.wait_for_unit("nix-daemon.service")
          assert r2_state()["markers"] == "", "a unit marker appeared"
          pre_vl = r2_state()  # after the set-property revert above
          VL = f"{SYSTEMCTL[:-len('systemctl')]}varlinkctl call --graceful=org.varlink.service.PermissionDenied --graceful=io.systemd.InteractiveAuthenticationRequired --graceful=org.varlink.service.InvalidParameter --graceful=io.systemd.Unit.PropertyNotSupported /run/systemd/io.systemd.Manager io.systemd.Unit.SetProperties"
          st, out = hv.execute(VL + " '{\"name\":\"nix-daemon.service\",\"runtime\":true,\"properties\":{\"TasksMax\":4242}}' 2>&1")
          print(f"R2 root Varlink TasksMax: exit {st}: {out.strip()}")
          assert st == 0 and r2_varlink_error(out) and r2_varlink_error(out) == r2_varlink_error(R2["b-varlink-tasksmax"][1]), (out, R2["b-varlink-tasksmax"])
          out = hv.succeed(VL + " '{\"name\":\"nix-daemon.service\",\"runtime\":true,\"properties\":{\"Markers\":[\"needs-restart\"]}}' 2>&1")
          assert r2_varlink_error(out) is None, out  # root: accepted, no error
          marked = r2_state()
          print(f"R2 root Varlink Markers: {marked['markers']!r}")
          assert marked["markers"] == "needs-restart" and marked["markers"] != pre_vl["markers"], marked["markers"]
          hv.succeed(VL + " '{\"name\":\"nix-daemon.service\",\"runtime\":true,\"properties\":{\"Markers\":[]}}'")
          r2_same(pre_vl, r2_state(), ["markers", "daemonProps", "controlDropIns", "envDropIns"])
          accepted()

      with subtest("S5 R2 cleanup: the production controller unit is restored"):
          hv.succeed(f"rm {R2_DROPIN} && systemctl daemon-reload && systemctl restart strata-controller.service")
          hv.wait_for_unit("strata-controller.service")
          restored = kv(hv.succeed(f"{SYSTEMCTL} show strata-controller.service"))
          assert R2_PROBE not in restored.get("ExecStartPre", "") and R2_DROPIN not in restored.get("DropInPaths", ""), restored.get("DropInPaths")
          accepted()
    '';
}
