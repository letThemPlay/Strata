# NixOS VM test: host builds through the controller (PR 5b stages 5b-7 and
# 5b-8a, design addendum §3, §5.4, §9.3, §9.4, §11.6, §11.8, §12, §13).
#
# The host-build API is enabled by strata.gitops.hostBuild.enable (§13.1
# Enablement). Two checks share this file:
# - nixos-host-build: the controller and CLI built with the test-only
#   `faultinject` tag, for the crash and pause scenarios;
# - nixos-host-build-prod (production = true): the actual production
#   package (no tag), without fault scenarios; it shows the fault points
#   are inert and that a second node with only the daemon attestation
#   (hostBuild.enable unset) serves no host-build route.
#
# hv01 serves its own configuration repository over ssh (localhost). The
# repository's flake has no inputs but a static busybox (a locked path
# input), and its `nixosConfigurations.hv01.config.system.build.toplevel`
# is a tiny derivation, so real builds run offline in the VM through the
# production evaluation, planning, root, start-gate and realization code.
# It is not a NixOS system and nothing is activated.
{
  self,
  pkgs,
  production ? false,
  # nixos-host-boot: the test package (faultinject) with the store's
  # writable layer on the VM disk; only the S8-BOOT reboot subtests run
  # after the common ones.
  boot ? false,
}:
let
  inherit (pkgs) lib;
  keys = import (pkgs.path + "/nixos/tests/ssh-keys.nix") pkgs;
  system = pkgs.stdenv.hostPlatform.system;
  bb = pkgs.pkgsStatic.busybox;
  strataProd = self.packages.${system}.strata;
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
  # A build that keeps a nix-daemon worker (and its builder) running, so
  # the resolve window's idle rule (T2/T3) stays unestablished while a test
  # interrupts or detaches the resolve (D6). Never completes; stopped by the
  # test. builtins.storePath gives the builder its context (sandbox).
  busyDrv = pkgs.writeText "hb-busy.nix" ''
    derivation {
      name = "hb-busy";
      system = "${system}";
      builder = (builtins.storePath "${bb}") + "/bin/sh";
      args = [ "-c" "exec ${bb}/bin/sleep 900" ];
    }
  '';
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
  # S8-R3 (b): as flakeTemplate, but top's builder runs for 47 s, so a
  # hard kill lands while the build client and the daemon's worker run.
  flakeTemplateSlow = pkgs.writeText "flake-template-slow.nix" ''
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
          top = mk "hb-top-@NONCE@" "''${bb}/bin/sleep 47; ''${bb}/bin/cat ''${dep} > $out";
        in
        { nixosConfigurations.hv01.config.system.build.toplevel = top; };
    }
  '';
  # S8-R5: as flakeTemplate, but top's builder fails (a FAILED live outcome).
  flakeTemplateFail = pkgs.writeText "flake-template-fail.nix" ''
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
          top = mk "hb-top-@NONCE@" "''${bb}/bin/cat ''${dep}; echo failing; exit 1";
        in
        { nixosConfigurations.hv01.config.system.build.toplevel = top; };
    }
  '';
  # S1 merge test (addendum §16): the changed set B is {dep, top}; their
  # inputs are busybox and a fixed-output derivation whose output is
  # pre-placed (present, T-FOD-present): if its builder ever ran, it would
  # request the network canary (a fixed-output builder has network). dep's
  # ordinary builder tries the canary too: the sandbox must keep it off the
  # host's loopback.
  flakeTemplateS1 = pkgs.writeText "flake-template-s1.nix" ''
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
          fod = derivation {
            name = "hb-s1-fod";
            system = "${system}";
            builder = "''${bb}/bin/sh";
            args = [ "-c" "''${bb}/bin/wget -q -T 5 -O /dev/null http://127.0.0.1:8082/fod-executed; printf fod-content > $out" ];
            outputHashMode = "flat";
            outputHashAlgo = "sha256";
            outputHash = builtins.hashString "sha256" "fod-content";
          };
          dep = mk "hb-s1-dep-@NONCE@" "''${bb}/bin/wget -q -T 2 -O /dev/null http://127.0.0.1:8082/builder-dep && echo REACHED; echo dep-@NONCE@ > $out";
          top = mk "hb-s1-top-@NONCE@" "echo building top; ''${bb}/bin/cat ''${dep} ''${fod} > $out";
        in
        { nixosConfigurations.hv01.config.system.build.toplevel = top; };
    }
  '';
  # The positive control's fixed-output derivation: built by root outside
  # Strata, its builder reaches the network canary (it proves a fixed-output
  # builder could have been seen).
  fodControl = pkgs.writeText "hb-s1-fod-control.nix" ''
    derivation {
      name = "hb-s1-fod-control";
      system = "${system}";
      builder = (builtins.storePath "${bb}") + "/bin/sh";
      args = [ "-c" "${bb}/bin/wget -q -T 5 -O /dev/null http://127.0.0.1:8082/fod-control; printf control > $out" ];
      outputHashMode = "flat";
      outputHashAlgo = "sha256";
      outputHash = builtins.hashString "sha256" "control";
    }
  '';
  canaryRoot = pkgs.runCommand "hb-canary-root" { } "mkdir $out";
  # S8-R1/R2/G1 observer: parses the audit records of one rule (file in
  # argv[1], key argv[2]) inside the VM and prints one JSON object per
  # syscall event, then a trailer with the counts, so a test can check that
  # it received every event. An event is identified by its timestamp and
  # serial together (as ausearch does).
  auditParse = pkgs.writeText "hb-audit-parse.py" ''
    import json, re, sys

    def value(v):
        if v.startswith('"'):
            return v[1:-1]
        try:
            return bytes.fromhex(v).decode(errors="replace")
        except ValueError:
            return v

    key = '"' + sys.argv[2] + '"'
    evs = {}
    ids = set()
    with open(sys.argv[1], encoding="utf-8", errors="replace") as fh:
        for line in fh.read().split("\n"):
            m = re.match(r"type=(\w+) msg=audit[(](\d+)[.](\d+):(\d+)[)]: (.*)", line)
            if not m:
                continue
            typ, sec, ms, serial, rest = m.groups()
            eid = sec + "." + ms + ":" + serial
            e = evs.setdefault(eid, {"ts_ms": int(sec) * 1000 + int(ms), "serial": int(serial)})
            f = dict(re.findall(r'(\w+)=("[^"]*"|[^\s\x1d]+)', rest.split("\x1d")[0]))
            if typ == "SYSCALL" and f.get("key") == key:
                ids.add(eid)
                e.update(syscall=int(f["syscall"]), success=f["success"] == "yes", pid=int(f["pid"]),
                         ppid=int(f["ppid"]), uid=f["uid"], exe=value(f["exe"]))
            elif typ == "EXECVE":
                # An argument too long for one field is split: "<split>".
                e["argv"] = [value(f["a%d" % i]) if ("a%d" % i) in f else "<split>" for i in range(int(f["argc"]))]
            elif typ == "SOCKADDR":
                try:
                    raw = bytes.fromhex(f.get("saddr", ""))
                except ValueError:
                    raw = b""
                if raw[:2] == b"\x01\x00":
                    e["path"] = raw[2:].split(b"\0")[0].decode(errors="replace")
    out = sorted((e for e in evs.values() if "syscall" in e), key=lambda e: (e["ts_ms"], e["serial"]))
    for e in out:
        print(json.dumps(e))
    print(json.dumps({"end": len(out), "ids": len(ids)}))
  '';
in
pkgs.testers.runNixOSTest {
  name =
    if production then
      "strata-host-build-prod"
    else if boot then
      "strata-host-boot"
    else
      "strata-host-build";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
      environment = {
        systemPackages = [
          pkgs.git
          pkgs.jq
        ]
        ++ lib.optional (!production && !boot) pkgs.audit;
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
      # S1 canaries (§16 item 7): the daemon's only substituter is a local
      # canary (any substitution request reaches it); a second listener is
      # what a fixed-output or ordinary builder would contact. Both log
      # every request to the journal.
      nix.settings = {
        substituters = lib.mkForce [ "http://127.0.0.1:8081" ];
      }
      # S8-BOOT: with the writable store layer on disk, Nix's default
      # (store path contents not fsynced) can leave a path added just before
      # a hard stop truncated but registered valid; later evaluations then
      # fail ("NAR hash mismatch"). Nix's own durability setting, boot
      # variant only.
      // lib.optionalAttrs boot { fsync-store-paths = true; };
      systemd.services = {
        hb-canary-subst = {
          wantedBy = [ "multi-user.target" ];
          serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 -m http.server 8081 --bind 127.0.0.1 --directory ${canaryRoot}";
        };
        hb-canary-net = {
          wantedBy = [ "multi-user.target" ];
          serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 -m http.server 8082 --bind 127.0.0.1 --directory ${canaryRoot}";
        };
      };
      # S8-R1/R2/G1 (default variant only): Linux audit attributes every
      # nix-daemon connection and every exec of the controller's user to
      # the process, its parent and its command line (rules added by the
      # test at run time). A test-only observer of the VM; the controller is
      # unchanged.
      security = lib.mkIf (!production && !boot) {
        audit = {
          enable = true;
          backlogLimit = 8192;
        };
        auditd.enable = true;
      };
      virtualisation = {
        cores = 2;
        memorySize = 2048;
        # S8-BOOT: outputs and roots must survive hard stops and reboots.
        writableStoreUseTmpfs = !boot;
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
        package = if production then strataProd else strataTest;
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
          hostBuild.enable = true;
        };
      };
    };
  # Production variant only: the daemon attestation without
  # hostBuild.enable (no host-build routes).
  imports = lib.optional production {
    nodes.off =
      { lib, ... }:
      {
        imports = [ self.nixosModules.default ];
        environment.systemPackages = [ pkgs.curl ];
        nix.settings.substituters = lib.mkForce [ ];
        virtualisation.memorySize = 1536;
        networking.interfaces.eth1 = {
          ipv4.addresses = lib.mkForce [ ];
          ipv6.addresses = lib.mkForce [ ];
        };
        users.users.operator = {
          isNormalUser = true;
          extraGroups = [ "strata-operators" ];
        };
        strata = {
          enable = true;
          package = strataProd;
          node.id = "off";
          agent.enable = true;
          compute.enable = true;
          gitops = {
            enable = true;
            repository = "https://git.invalid/off.git";
            trustedSigners = [ signerPublic ];
            nixAttestation.enable = true;
          };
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

    def commit(nonce, template="${flakeTemplate}"):
        """A signed commit of the flake with this nonce (new derivations)."""
        hv.succeed(f"sed s/@NONCE@/{nonce}/g {template} > /var/lib/git/work/flake.nix && chown git /var/lib/git/work/flake.nix")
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
    booted = hv.succeed("readlink /run/booted-system").strip()
    profiles = hv.succeed("ls -l /nix/var/nix/profiles/ | sort").strip()
    boot = hv.succeed("(ls -lR /boot 2>&1 || true) | sort").strip()

    def go_time(s):
        """A Go RFC 3339 timestamp (nanoseconds) as seconds since the epoch."""
        import datetime, re
        s = re.sub(r"(\.\d{6})\d+", r"\1", s).replace("Z", "+00:00")
        return datetime.datetime.fromisoformat(s).timestamp()

    def canary(unit):
        """Requests the canary listener has logged (http.server logs each)."""
        return int(hv.succeed(f"journalctl -u {unit} --no-pager -o cat | grep -c '\"GET ' || true").strip() or 0)

    def busy_start(props=""):
        """A daemon build that keeps the daemon busy (T2/T3 not established).
        props: extra systemd-run options (S8-BOOT3 orders it before the
        controller, so a graceful shutdown stops the controller first)."""
        hv.succeed(f"systemd-run --collect --unit=hb-busy {props} /run/current-system/sw/bin/nix-build --no-out-link ${busyDrv}")
        # Anchored: the builder's own command line, never this shell's.
        hv.wait_until_succeeds("pgrep -f '^${bb}/bin/sleep 900'", timeout=60)

    def busy_stop():
        # --collect, and reset-failed: the name is reusable (a killed
        # nix-build exits non-zero).
        hv.succeed("systemctl stop hb-busy; systemctl reset-failed hb-busy 2>/dev/null || true")
        hv.wait_until_fails("pgrep -f '^${bb}/bin/sleep 900'", timeout=60)

    def resolve_bg(bid, name):
        """POST resolve as root from a transient unit (stopping the unit is the
        client's disconnect); code and body in /tmp/<name>.*"""
        cmd = (f"${pkgs.curl}/bin/curl -s -o /tmp/{name}.body -w '%{{http_code}}' --max-time 900"
               f" --unix-socket /run/strata/controller.sock -X POST -d '{{}}'"
               f" http://c/api/v1/nodes/hv01/builds/{bid}/resolve > /tmp/{name}.code")
        hv.succeed(f"systemd-run --unit={name} /bin/sh -c {shlex.quote(cmd)}")

    def accepted(bid):
        """Acceptance log lines of bid's resolves (the acceptance boundary:
        logged after the resolve is registered, before it starts)."""
        return int(hv.succeed(
            f"journalctl -u {UNIT} -o cat | grep -F 'host build resolve accepted' | grep -c -F {bid} || true").strip())

    def wait_accepted(bid, before):
        hv.wait_until_succeeds(
            f"test $(journalctl -u {UNIT} -o cat | grep -F 'host build resolve accepted' | grep -c -F {bid}) -gt {before}",
            timeout=60)

    def controller_quiet():
        """The controller's cgroup is exactly its main process and no other
        process runs as its user (no startup sync's git or ssh, no
        evaluation): what Path B's B3 and B5 observe is stable."""
        cg = hv.succeed(f"systemctl show -p ControlGroup --value {UNIT}").strip()
        hv.wait_until_succeeds(
            f"main=$(systemctl show -p MainPID --value {UNIT});"
            f" test \"$(cat /sys/fs/cgroup{cg}/cgroup.procs)\" = \"$main\""
            " && test \"$(pgrep -u strata-controller)\" = \"$main\"", timeout=120)

    def startup_synced(timeout=120):
        """The current controller process has completed its startup sync.
        `GET /api/v1/config` reports `lastSync`, held in memory only (zero
        when the process starts) and set by syncLocked after that sync's
        fetch and evaluation have returned (controller.go); the API is
        served before Run's first Sync, so `host status` answering doesn't
        imply it. The MainPID is the same before and after, and lastSync
        is not before the process's start (whole seconds; RFC 3339): the
        value is this process's. Returns (lastSync, MainPID)."""
        main = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
        assert main.isdigit() and main != "0", ("no controller main process", main)
        started = int(hv.succeed(f"date -d \"$(systemctl show -p ExecMainStartTimestamp --value {UNIT})\" +%s").strip())
        end = time.time() + timeout
        last, err = None, None
        while time.time() < end:
            st, out = hv.execute("${pkgs.curl}/bin/curl -sf --max-time 30"
                                 " --unix-socket /run/strata/controller.sock http://c/api/v1/config")
            if st == 0:
                try:
                    last = json.loads(out)
                except ValueError as e:
                    err = ("malformed status", out[:400], str(e))
                if last and last.get("lastSync"):
                    break
            else:
                err = ("GET /api/v1/config failed", st)
            time.sleep(0.5)
        after = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
        assert last is not None and last.get("lastSync"), ("the controller's startup sync did not complete", timeout, last, err)
        assert after == main, ("the controller's main process changed while waiting for its startup sync", main, after)
        synced = int(hv.succeed(f"date -d {shlex.quote(last['lastSync'])} +%s").strip())
        assert synced >= started, ("lastSync predates the current process", last["lastSync"], started)
        return last["lastSync"], main

    def startup_barrier():
        """The startup sync barrier, then the quiet check, then the same
        MainPID again: the quiet process is the one whose sync completed.
        Returns (lastSync, MainPID)."""
        synced, main = startup_synced()
        controller_quiet()
        after = hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip()
        assert after == main, ("the controller's main process changed during the quiet check", main, after)
        return synced, main

    def ns(ts):
        """An RFC 3339 timestamp (nanoseconds allowed) in ns since the epoch."""
        return int(hv.succeed(f"date -d {shlex.quote(ts)} +%s%N").strip())

    def resolve_records(bid):
        return [r for r in records(bid) if r["type"] in ("RESOLVE_REFUSED", "RESOLVE_INTERRUPTED", "RESOLUTION")]

    def wait_outcome(bid, n0, timeout=120):
        end = time.time() + timeout
        while len(resolve_records(bid)) == n0 and time.time() < end:
            time.sleep(1)
        return resolve_records(bid)[n0:]

    def protected(r):
        assert r["state"] == "UNCERTAIN" and not r["resolved"] and "resolution" not in r, r
        assert [x for x in r["rootReports"] if x["state"] == "created"], r["rootReports"]
        assert not [x for x in r["rootReports"] if x["state"] == "released"], r["rootReports"]

    def audit_lines():
        return [json.loads(l) for l in hv.succeed(f"journalctl -u {UNIT} -o cat | grep -F '\"msg\":\"audit\"' | grep -F /resolve || true").splitlines()]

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
        # Increment 19: SUCCEEDED is the outcome; the root release is its
        # own stage, and --wait returns only once the operation is settled
        # (terminal, root release not pending). So here: complete, every
        # input root released, the release journaled after the outcome.
        assert b1["rootRelease"] == "complete", b1["rootRelease"]
        assert roots(b1, "input") and all(r["state"] == "released" for r in roots(b1, "input")), b1["rootReports"]
        for r in roots(b1, "input"):
            hv.fail(f"test -e {r['link']}")
        assert ts.index("TERMINAL") < ts.index("ROOTS_RELEASE_INTENT") < ts.index("ROOTS_RELEASED"), ts
        assert "Root release: complete" in ok(f"host show {b1['id']}")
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
        assert b2["rootRelease"] == "complete", b2["rootRelease"]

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

  ''
  + lib.optionalString (!production && !boot) ''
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

    with subtest("controller killed during realization: UNCERTAIN, admission blocked"):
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
        uncertain_bid = bid

    with subtest("D6: controller shutdown during the resolve window → RESOLVE_INTERRUPTED; roots kept; admission blocked"):
        bid = uncertain_bid
        busy_start()
        n0 = len(resolve_records(bid))
        a0 = accepted(bid)
        resolve_bg(bid, "d6-shutdown")
        wait_accepted(bid, a0)
        # Accepted and observing: a second resolve is busy (it never starts).
        st, out = strata(f"host resolve {bid}")
        assert st == 1 and "busy" in out, out
        assert len(resolve_records(bid)) == n0
        t0 = time.time()
        hv.succeed(f"systemctl stop {UNIT}")
        stop_s = time.time() - t0
        print(f"RESULT d6 shutdown: controller stopped in {stop_s:.1f}s")
        assert stop_s < 30, stop_s
        hv.wait_until_succeeds("test -s /tmp/d6-shutdown.code", timeout=30)
        code = hv.succeed("cat /tmp/d6-shutdown.code").strip()
        body = hv.succeed("cat /tmp/d6-shutdown.body")
        print("RESULT d6 shutdown reply:", code, body.strip())
        assert code == "503" and json.loads(body)["code"] == "interrupted", (code, body)
        assert json.loads(body)["error"].count("interrupted:") == 1, body
        rr = resolve_records(bid)[n0:]
        assert [r["type"] for r in rr] == ["RESOLVE_INTERRUPTED"], rr
        p = rr[0]["payload"]
        assert p["reason"] == "controller-shutdown" and p["stage"] == "window" and p["observed"] >= 1 and p["uid"] == 0, p
        assert "RESOLUTION" not in types(bid)
        audit = audit_lines()[-1]
        assert audit["status"] == 503 and audit["code"] == "interrupted" and audit["uid"] == 0, audit
        print("RESULT d6 RESOLVE_INTERRUPTED:", rr[0]["attempt"], json.dumps(p))
        t_stop = records(bid)
        restart()
        # S8-R10-a (V-a): the restart settles nothing for the interrupted
        # attempt: at most a regenerated record; the RESOLVE_INTERRUPTED
        # record as journaled; no RESOLUTION, no root release.
        added = records(bid)[len(t_stop):]
        print("RESULT d6 records added by the restart:", [(x["type"], x["payload"].get("decision")) for x in added])
        assert all(x["type"] == "RECOVERY" and x["payload"].get("decision") == "record-regenerated" for x in added), added
        assert records(bid)[:len(t_stop)] == t_stop
        assert resolve_records(bid)[n0:] == rr, resolve_records(bid)[n0:]
        assert not {"RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"} & set(types(bid)), types(bid)
        r = show(bid)
        protected(r)
        assert r["lastResolve"]["outcome"] == "interrupted" and r["lastResolve"]["attempt"] == rr[0]["attempt"], r["lastResolve"]
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a

    with subtest("D6: client disconnect after acceptance, T1 not established → the resolve continues; RESOLVE_REFUSED (fail closed)"):
        bid = uncertain_bid
        controller_quiet()
        # A process left in the controller's cgroup (what B3 guards against):
        # T1 (Path B) is deterministically not established.
        cg = hv.succeed(f"systemctl show -p ControlGroup --value {UNIT}").strip()
        hv.succeed("systemd-run --unit=d6-stray --property=Type=exec ${bb}/bin/sleep 901")
        stray = hv.succeed("systemctl show -p MainPID --value d6-stray").strip()
        hv.succeed(f"echo {stray} > /sys/fs/cgroup{cg}/cgroup.procs")
        n0 = len(resolve_records(bid))
        a0 = accepted(bid)
        resolve_bg(bid, "d6-refuse")
        wait_accepted(bid, a0)
        hv.succeed("systemctl stop d6-refuse")  # the client disconnects after acceptance
        hv.wait_until_succeeds(f"journalctl -u {UNIT} -o cat | grep -F '\"code\":\"detached\"' | grep -F -q {bid}", timeout=30)
        st, out = strata(f"host resolve {bid}")
        assert st == 1 and "busy" in out, out
        protected(show(bid))
        assert len(resolve_records(bid)) == n0, "an outcome before the resolve ended"
        busy_stop()
        rr = wait_outcome(bid, n0)
        print("RESULT d6 detached refused:", [(r["type"], r["attempt"], r["payload"]) for r in rr])
        assert len(rr) == 1 and rr[0]["type"] == "RESOLVE_REFUSED", rr
        assert any("B3" in o for o in rr[0]["payload"]["observations"]), rr
        hv.succeed(f"kill {stray}")
        r = show(bid)
        protected(r)
        assert r["lastResolve"]["outcome"] == "refused", r["lastResolve"]
        assert admission()["state"] == "blocked"

    with subtest("D6: client disconnect after acceptance, stable evidence → the resolve continues to RESOLUTION; roots released only after it"):
        bid = uncertain_bid
        busy_start()
        controller_quiet()
        n0 = len(resolve_records(bid))
        t0 = len(records(bid))
        a0 = accepted(bid)
        resolve_bg(bid, "d6-success")
        wait_accepted(bid, a0)
        hv.succeed("systemctl stop d6-success")  # the client disconnects after acceptance
        hv.wait_until_succeeds(f"journalctl -u {UNIT} -o cat | grep -F '\"code\":\"detached\"' | grep -F {bid} | wc -l | grep -qx 2", timeout=30)
        # The resolve continues in the controller: busy, nothing recorded,
        # the roots protected, admission still blocked.
        st, out = strata(f"host resolve {bid}")
        assert st == 1 and "busy" in out, out
        protected(show(bid))
        assert admission()["state"] == "blocked"
        assert len(records(bid)) == t0, "recorded before the resolve ended"
        busy_stop()  # the daemon goes idle: T2–T4 established
        rr = wait_outcome(bid, n0)
        print("RESULT d6 detached resolved:", [(r["type"], r["attempt"]) for r in rr])
        assert [r["type"] for r in rr] == ["RESOLUTION"], rr
        hv.wait_until_succeeds(f"grep -q ROOTS_RELEASED {STATE}/builds/{bid}/journal", timeout=60)
        new = [x["type"] for x in records(bid)[t0:]]
        print("RESULT d6 detached records:", new)
        assert new == ["RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], new
        ts = types(bid)
        assert ts.index("RESOLVE_INTERRUPTED") < ts.index("RESOLVE_REFUSED") < ts.index("RESOLUTION") < ts.index("ROOTS_RELEASED"), ts
        assert ts.count("RESOLUTION") == 1, ts
        res = rr[0]
        assert res["attempt"] == resolve_records(bid)[n0 - 1]["attempt"] + 1 and res["payload"]["uid"] == 0, res
        n = res["payload"]["n"]
        got = hv.succeed(f"sha256sum {STATE}/builds/{bid}/resolution/{n}.json").split()[0]
        assert got == res["payload"]["sha256"], (got, res["payload"])
        # S7 (measurement): the resolve's duration (its evidence's start to
        # RESOLUTION) and its window, within D9 (600 s resolve, 120 s window).
        rev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/resolution/{n}.json"))
        obs = [go_time(o["at"]) for o in rev["observations"]]
        resolve_s = res["at"] / 1e9 - go_time(rev["at"])
        window_s = obs[-1] - obs[0] if obs else 0.0
        print(f"RESULT S7 resolve: {resolve_s:.1f} s, window {window_s:.1f} s over {len(obs)} observations (D9: 600 s, 120 s)")
        assert 0 <= resolve_s <= 600 and window_s <= 120
        r = show(bid)
        print("RESULT d6 resolved record:", r["state"], r["resolved"], r["roots"], r["lastResolve"])
        assert r["state"] == "UNCERTAIN" and r["resolved"] and r["resolution"]["rootsReleased"], r
        assert r["lastResolve"]["outcome"] == "resolved", r["lastResolve"]
        assert not [x for x in r["rootReports"] if x["state"] == "created" and x["kind"] in ("input", "build")], r["rootReports"]
        assert admission()["state"] == "open"

    # ---- S8-R10-b: hard kills of a resolve (same boot) ----
    #
    # A resolve killed (SIGKILL) leaves no record of its attempt; startup
    # recovery settles nothing for it; the next attempt is numbered after
    # the recorded ones; a killed attempt's uncommitted evidence file (the
    # test-only fault point resolve-after-evidence-file, after the file is
    # durable and before RESOLUTION) is kept and never read (§9.3). The unit
    # restarts on failure after 10 s: a kill is followed at once by a stop,
    # which cancels that restart, so what is checked "before the restart"
    # is the journal as the killed process left it (NRestarts unchanged).

    def r10_files(bid):
        return hv.succeed(f"ls {STATE}/builds/{bid}/resolution 2>/dev/null || true").split()

    def r10_sha(bid, f):
        return hv.succeed(f"sha256sum {STATE}/builds/{bid}/resolution/{f}").split()[0]

    def r10_uncertain(nonce):
        """A new UNCERTAIN controller-restart build (a kill after
        GATE_RELEASED, as above), its roots kept, admission blocked."""
        restart(fault="gate-after-released-record")
        commit(nonce)
        sync_and_evaluate()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal", timeout=120)
        restart()
        u = show(bid)
        assert u["state"] == "UNCERTAIN" and u["outcome"] == "controller-restart", u
        protected(u)
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        return bid

    def r10_killed(nrestarts):
        """The controller died of SIGKILL; its pending automatic restart is
        cancelled; nothing restarted it in between."""
        hv.wait_until_succeeds(f"journalctl -u {UNIT} -o cat | grep -F 'Main process exited, code=killed, status=9/KILL' | wc -l | grep -qvx {nrestarts['kills']}", timeout=120)
        hv.succeed(f"systemctl stop {UNIT}")
        assert not hv.execute(f"systemctl is-active --quiet {UNIT}")[0] == 0
        n = hv.succeed(f"systemctl show -p NRestarts --value {UNIT}").strip()
        assert n == nrestarts["n"], (n, nrestarts)

    def r10_restarts():
        return {
            "n": hv.succeed(f"systemctl show -p NRestarts --value {UNIT}").strip(),
            "kills": hv.succeed(f"journalctl -u {UNIT} -o cat | grep -c -F 'Main process exited, code=killed, status=9/KILL' || true").strip(),
        }

    def r10_restart_settles_nothing(bid, before, lr0):
        """After a restart: at most a regenerated record; nothing resolved
        or released; roots protected; admission blocked; lastResolve as
        before."""
        restart()
        added = records(bid)[len(before):]
        print("RESULT R10 records added by the restart:", [(x["type"], x["payload"].get("decision")) for x in added])
        assert records(bid)[:len(before)] == before
        assert all(x["type"] == "RECOVERY" and x["payload"].get("decision") == "record-regenerated" for x in added), added
        assert not {"RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"} & set(types(bid)), types(bid)
        r = show(bid)
        protected(r)
        assert r.get("lastResolve") == lr0, (r.get("lastResolve"), lr0)
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a

    def r10_resolve(bid, n0, attempt):
        """A new attempt in this boot: exactly RESOLUTION (numbered attempt),
        then ROOTS_RELEASE_INTENT, ROOTS_RELEASED; admission open."""
        controller_quiet()
        t0 = len(records(bid))
        out = ok(f"host resolve {bid}")
        print("RESULT R10 resolve:", out.strip()[:200])
        rr = resolve_records(bid)[n0:]
        assert [x["type"] for x in rr] == ["RESOLUTION"] and rr[0]["attempt"] == attempt, rr
        hv.wait_until_succeeds(f"grep -q ROOTS_RELEASED {STATE}/builds/{bid}/journal", timeout=60)
        new = [x["type"] for x in records(bid)[t0:]]
        assert new == ["RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], new
        res = rr[0]["payload"]
        assert r10_sha(bid, f"{res['n']}.json") == res["sha256"], res
        r = show(bid)
        assert r["state"] == "UNCERTAIN" and r["resolved"] and r["resolution"]["rootsReleased"], r
        assert admission()["state"] == "open", admission()
        return rr[0]

    with subtest("S8-R10-b (V-b1): hard kill during the resolve window → no record; nothing settled at restart; the next attempt numbered after the recorded ones"):
        bid = r10_uncertain("r10b1")
        # A recorded attempt first (graceful, as D6): RESOLVE_INTERRUPTED #1.
        busy_start()
        a0 = accepted(bid)
        resolve_bg(bid, "r10b1-graceful")
        wait_accepted(bid, a0)
        hv.succeed(f"systemctl stop {UNIT}")
        hv.wait_until_succeeds("test -s /tmp/r10b1-graceful.code", timeout=30)
        rr = resolve_records(bid)
        assert [(x["type"], x["attempt"]) for x in rr] == [("RESOLVE_INTERRUPTED", 1)], rr
        restart()
        # The killed attempt (2), in the window: accepted, observing.
        n0 = len(resolve_records(bid))
        lr0 = show(bid).get("lastResolve")
        f0 = r10_files(bid)
        before = records(bid)
        rs = r10_restarts()
        a0 = accepted(bid)
        resolve_bg(bid, "r10b1-killed")
        wait_accepted(bid, a0)
        st, out = strata(f"host resolve {bid}")
        assert st == 1 and "busy" in out, out
        assert records(bid) == before, "recorded before the kill"
        hv.succeed(f"systemctl kill --signal=KILL {UNIT}")
        r10_killed(rs)
        # Before the restart: the killed attempt has no record.
        after = records(bid)
        print("RESULT R10-b1 records after the kill:", [x["type"] for x in after[len(before):]], "files", r10_files(bid))
        assert after == before, [x["type"] for x in after[len(before):]]
        assert r10_files(bid) == f0, (f0, r10_files(bid))
        assert not {"RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"} & set(types(bid)), types(bid)
        hv.succeed("systemctl stop r10b1-killed r10b1-graceful 2>/dev/null || true")
        r10_restart_settles_nothing(bid, before, lr0)
        busy_stop()
        res = r10_resolve(bid, n0, n0 + 1)
        print("RESULT R10-b1 retry:", res["attempt"], "after", n0, "recorded; evidence", res["payload"]["n"])

    with subtest("S8-R10-b (V-b2): hard kill after the resolution evidence file, before RESOLUTION → the file kept, never read; nothing settled; the retry commits the next number"):
        bid = r10_uncertain("r10b2")
        restart(fault="resolve-after-evidence-file")
        n0 = len(resolve_records(bid))
        lr0 = show(bid).get("lastResolve")
        f0 = r10_files(bid)
        assert f0 == [], f0
        before = records(bid)
        rs = r10_restarts()
        controller_quiet()
        a0 = accepted(bid)
        resolve_bg(bid, "r10b2")
        wait_accepted(bid, a0)
        # Killed by the fault point: T1–T5 established, the evidence file
        # written and durable, RESOLUTION not appended.
        r10_killed(rs)
        files = r10_files(bid)
        print("RESULT R10-b2 files at the kill:", files)
        assert files == ["1.json"], files
        leftover = hv.succeed(f"cat {STATE}/builds/{bid}/resolution/1.json")
        sha1 = r10_sha(bid, "1.json")
        ev = json.loads(leftover)
        assert ev["schema"] == "strata-host-build-resolution/1" and ev["t5"] is not None and ev["t1"]["path"] == "B", ev
        after = records(bid)
        print("RESULT R10-b2 records after the kill:", [x["type"] for x in after[len(before):]])
        assert after == before, [x["type"] for x in after[len(before):]]
        hv.succeed("systemctl stop r10b2 2>/dev/null || true")
        r10_restart_settles_nothing(bid, before, lr0)  # also drops the fault point
        assert r10_files(bid) == ["1.json"] and r10_sha(bid, "1.json") == sha1, "the uncommitted file changed at restart"
        res = r10_resolve(bid, n0, n0 + 1)
        print("RESULT R10-b2 retry:", res["attempt"], "evidence", res["payload"]["n"], "files", r10_files(bid))
        assert res["payload"]["n"] == 2, res
        assert r10_files(bid) == ["1.json", "2.json"], r10_files(bid)
        assert r10_sha(bid, "1.json") == sha1, "the retry changed the uncommitted file"
        assert hv.succeed(f"cat {STATE}/builds/{bid}/resolution/1.json") == leftover

    # ---- S8-R11: RESOLUTION without ROOTS_RELEASED (same boot) ----
    #
    # The full controller; real resolves killed (SIGKILL fault points)
    # between RESOLUTION and ROOTS_RELEASED; the real startup recovery
    # (buildctl, then hostroots) completes the release before the API is
    # served; admission read from the controller (buildAdmission). Every
    # other build's journal is checked unchanged across each step.

    def r11_others(bid):
        ids = [d for d in hv.succeed(f"ls {STATE}/builds").split() if d != bid]
        return hv.succeed("sha256sum " + " ".join(f"{STATE}/builds/{d}/journal" for d in ids)) if ids else ""

    def r11_journal_sha(bid):
        return hv.succeed(f"sha256sum {STATE}/builds/{bid}/journal").split()[0]

    def r11_links(bid):
        return sorted(r["link"] for r in roots(show(bid)) if r["state"] == "created" and r["kind"] in ("input", "build"))

    def r11_backlog():
        """Pending connections on the controller's listening socket (its
        accept queue: Recv-Q of a listening Unix socket)."""
        for line in hv.succeed("ss -xlH").splitlines():
            f = line.split()
            if "/run/strata/controller.sock" in f:
                return int(next(x for x in f if x.isdigit()))
        raise Exception("controller socket not listening: " + hv.succeed("ss -xlH"))

    def r11_present(links):
        return [l for l in links if hv.execute(f"test -L {l}")[0] == 0]

    def r11_settling(recs):
        """Records other than the record view's regeneration."""
        return [x for x in recs if not (x["type"] == "RECOVERY" and x["payload"].get("decision") == "record-regenerated")]

    def r11_released(bid, links):
        """Released, resolved, still UNCERTAIN; admission open."""
        r = show(bid)
        assert r["state"] == "UNCERTAIN" and r["resolved"] and r["resolution"]["rootsReleased"], r
        assert r["rootRelease"] == "complete" and r["settled"], r
        assert all(x["state"] == "released" for x in roots(r) if x["link"] in links), roots(r)
        a = admission()
        assert a["state"] == "open", a
        return a

    def r11_restart_identical(bid, others):
        """A further restart changes neither this journal nor any other."""
        sha = r11_journal_sha(bid)
        restart()
        assert r11_journal_sha(bid) == sha, ("the restart changed the journal", types(bid))
        assert r11_others(bid) == others, "another build's journal changed"
        r11_released(bid, [])

    def r11_gc_rooted(links):
        """The links that are GC roots (`nix-store --gc --print-roots`;
        the pinned Nix may quote the link)."""
        rooted = set()
        for line in hv.succeed("nix-store --gc --print-roots").splitlines():
            if " -> " in line:
                rooted.add(line.split(" -> ")[0].strip().strip('"'))
        return [l for l in links if l in rooted]

    with subtest("S8-R11 (V-11a): hard kill after RESOLUTION, before the release → startup recovery completes it; a request held during that recovery is answered open only after ROOTS_RELEASED"):
        bid = r10_uncertain("r11a")
        restart(fault="resolve-after-resolution")
        links = r11_links(bid)
        assert links and r11_present(links) == links, (links, r11_present(links))
        others = r11_others(bid)
        n0 = len(resolve_records(bid))
        before = records(bid)
        rs = r10_restarts()
        controller_quiet()
        a0 = accepted(bid)
        resolve_bg(bid, "r11a")
        wait_accepted(bid, a0)
        # Killed by the fault point right after the durable RESOLUTION.
        r10_killed(rs)
        t_kill = int(hv.succeed("date +%s%N"))
        hv.succeed("systemctl stop r11a 2>/dev/null || true")
        killed = records(bid)
        added = killed[len(before):]
        print("RESULT R11a records at the kill:", [x["type"] for x in added])
        assert killed[:len(before)] == before
        assert [x["type"] for x in added] == ["RESOLUTION"] and added[0]["attempt"] == n0 + 1, added
        res = added[0]["payload"]
        assert r10_sha(bid, f"{res['n']}.json") == res["sha256"], res
        assert r11_present(links) == links, ("a link removed before any release", r11_present(links))
        assert r11_others(bid) == others, "another build's journal changed"
        # Startup with recovery's own release paused after its unlinks,
        # before ROOTS_RELEASED (the fault point's pause action: SIGSTOP,
        # resumed by SIGCONT). Not restart(): it waits for the API.
        env = "[Service]\nEnvironment=STRATA_FAULTPOINT=release-before-released\nEnvironment=STRATA_FAULTPOINT_ACTION=pause\n"
        hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(env)} > {DROPIN}")
        hv.succeed(f"systemctl daemon-reload && systemctl start {UNIT}")
        pid = controller_pid()
        stopped = f"grep -Eq '^State:[[:space:]]+T' /proc/{pid}/status"
        end = time.time() + 120
        while hv.execute(stopped)[0] != 0 and time.time() < end:
            time.sleep(1)
        if hv.execute(stopped)[0] != 0:
            raise AssertionError(f"startup recovery never reached its release of the resolved build: records since the kill "
                                 f"{types(bid)[len(killed):]}, links present {r11_present(links)}, admission {admission()}")
        paused = records(bid)
        new = paused[len(killed):]
        print("RESULT R11a records at the paused startup:", [x["type"] for x in new], "links present", r11_present(links))
        assert paused[:len(killed)] == killed
        assert [x["type"] for x in new] == ["ROOTS_RELEASE_INTENT"], new
        assert sorted(new[0]["payload"]["links"]) == links, (new[0]["payload"], links)
        assert new[0]["at"] > t_kill, (new[0]["at"], t_kill)
        assert r11_present(links) == [], ("the paused release's unlinks", r11_present(links))
        assert r11_others(bid) == others, "another build's journal changed"
        # A real API request through the controller's socket, held: the
        # listener isn't served before recovery ends.
        cmd = ("${pkgs.curl}/bin/curl -s -o /tmp/r11a-status.body -w '%{http_code}' --max-time 600"
               " --unix-socket /run/strata/controller.sock http://c/api/v1/nodes/hv01/configuration > /tmp/r11a-status.code;"
               " ${pkgs.coreutils}/bin/date +%s%N > /tmp/r11a-status.t")
        hv.succeed(f"systemd-run --unit=r11a-status /bin/sh -c {shlex.quote(cmd)}")
        # Queued on the listening socket (accept queue), not answered.
        end = time.time() + 30
        while r11_backlog() < 1 and time.time() < end:
            time.sleep(1)
        assert r11_backlog() >= 1, hv.succeed("ss -xlH")
        time.sleep(5)
        assert r11_backlog() >= 1, "the held request left the accept queue before the resume"
        assert hv.execute("test -s /tmp/r11a-status.code")[0] != 0, hv.succeed("cat /tmp/r11a-status.code /tmp/r11a-status.body || true")
        hv.succeed("systemctl is-active --quiet r11a-status")
        assert "ROOTS_RELEASED" not in types(bid), types(bid)
        assert hv.succeed(f"grep -E '^State:' /proc/{pid}/status").split()[1] == "T"
        hv.succeed(f"kill -CONT {pid}")
        hv.wait_until_succeeds("test -s /tmp/r11a-status.t", timeout=120)
        code = hv.succeed("cat /tmp/r11a-status.code").strip()
        answered = int(hv.succeed("cat /tmp/r11a-status.t").strip())
        body = json.loads(hv.succeed("cat /tmp/r11a-status.body"))
        done = records(bid)
        rel = [x for x in done if x["type"] == "ROOTS_RELEASED"]
        print("RESULT R11a held request:", code, body.get("buildAdmission"), "records after the resume:", [x["type"] for x in done[len(paused):]])
        assert code == "200" and body["buildAdmission"]["state"] == "open", (code, body.get("buildAdmission"))
        assert [x["type"] for x in r11_settling(done[len(paused):])] == ["ROOTS_RELEASED"], done[len(paused):]
        assert len(rel) == 1 and sorted(rel[0]["payload"]["links"]) == links, rel
        assert [x["type"] for x in done].count("ROOTS_RELEASE_INTENT") == 1, types(bid)
        assert rel[0]["at"] < answered, (rel[0]["at"], answered)
        assert r11_present(links) == [], r11_present(links)
        assert r11_others(bid) == others, "another build's journal changed"
        restart()  # drops the fault point
        assert records(bid)[:len(done)] == done
        assert r11_settling(records(bid)[len(done):]) == [], records(bid)[len(done):]
        a = r11_released(bid, links)
        print("RESULT R11a after restart:", types(bid)[len(before):], "admission", a)
        r11_restart_identical(bid, others)

    with subtest("S8-R11 (V-11b): hard kill after the resolve's intent and unlinks, before ROOTS_RELEASED → startup recovery journals ROOTS_RELEASED, no second intent; admission open"):
        bid = r10_uncertain("r11b")
        # The startup with the fault point configured settles nothing (no
        # release pending anywhere): the kill must come from this resolve.
        others = r11_others(bid)
        before = records(bid)
        restart(fault="release-before-released")
        assert records(bid)[:len(before)] == before and r11_settling(records(bid)[len(before):]) == [], types(bid)
        assert r11_others(bid) == others, "another build's journal changed at the fault startup"
        links = r11_links(bid)
        assert links and r11_present(links) == links, (links, r11_present(links))
        assert r11_gc_rooted(links) == links, ("the build's links are not GC roots", r11_gc_rooted(links))
        n0 = len(resolve_records(bid))
        before = records(bid)
        rs = r10_restarts()
        # The startup sync (its fetch and evaluation) has completed in this
        # process before the quiet check: the API is served before it starts.
        synced, main = startup_barrier()
        # Before the resolve (and so before ROOTS_RELEASED): this UNCERTAIN
        # build blocks admission.
        a_before = admission()
        assert a_before["state"] == "blocked" and a_before["blockingBuild"] == bid, a_before
        a0 = accepted(bid)
        resolve_bg(bid, "r11b")
        wait_accepted(bid, a0)
        r10_killed(rs)
        t_kill = int(hv.succeed("date +%s%N"))
        print("RESULT R11b startup sync:", synced, "pid", main, "then quiet, same pid; admission before", a_before,
              "; resolve accepted; killed at the fault point")
        hv.succeed("systemctl stop r11b 2>/dev/null || true")
        killed = records(bid)
        added = killed[len(before):]
        print("RESULT R11b records at the kill:", [x["type"] for x in added], "links present", r11_present(links))
        assert killed[:len(before)] == before
        assert [x["type"] for x in added] == ["RESOLUTION", "ROOTS_RELEASE_INTENT"] and added[0]["attempt"] == n0 + 1, added
        assert sorted(added[1]["payload"]["links"]) == links, (added[1]["payload"], links)
        assert r11_present(links) == [], ("the resolve's unlinks", r11_present(links))
        assert r11_gc_rooted(links) == [], ("still GC roots after the unlinks", r11_gc_rooted(links))
        assert r11_others(bid) == others, "another build's journal changed"
        restart()
        done = records(bid)
        new = r11_settling(done[len(killed):])
        print("RESULT R11b records added by the restart:", [x["type"] for x in done[len(killed):]])
        assert done[:len(killed)] == killed
        assert [x["type"] for x in new] == ["ROOTS_RELEASED"], new
        assert sorted(new[0]["payload"]["links"]) == links and new[0]["at"] > t_kill, new
        assert [x["type"] for x in done].count("ROOTS_RELEASE_INTENT") == 1, types(bid)
        assert r11_present(links) == [] and r11_gc_rooted(links) == [], (r11_present(links), r11_gc_rooted(links))
        a = r11_released(bid, links)
        print("RESULT R11b after restart: admission", a)
        assert r11_others(bid) == others, "another build's journal changed"
        r11_restart_identical(bid, others)

    def r11_resolve_now(bid, name, max_time=300):
        """POST resolve as root, waiting for the answer: (HTTP code, body)."""
        code = hv.succeed(
            f"${pkgs.curl}/bin/curl -s -o /tmp/{name}.body -w '%{{http_code}}' --max-time {max_time}"
            f" --unix-socket /run/strata/controller.sock -X POST -d '{{}}'"
            f" http://c/api/v1/nodes/hv01/builds/{bid}/resolve").strip()
        return code, json.loads(hv.succeed(f"cat /tmp/{name}.body"))

    with subtest("S8-R11 (V-11b control A): a resolve issued while an evaluation holds the controller's Nix gate makes no progress until the evaluation ends"):
        bid = r10_uncertain("r11ga")
        others = r11_others(bid)
        restart(fault="release-before-released")
        synced, main = startup_barrier()
        links = r11_links(bid)
        assert links and r11_present(links) == links and r11_gc_rooted(links) == links, (links, r11_present(links))
        n0 = len(resolve_records(bid))
        before = records(bid)
        rs = r10_restarts()
        # A genuine evaluation (a real sync through the API), its
        # evaluation-service process stopped: RemoteEvaluator.call holds
        # the gate shared from before its connection until the reply, and
        # the service is socket-activated per connection, so a live
        # service process whose unit names the controller's PID as its peer
        # means the gate is held.
        held = None
        for attempt in range(5):
            hv.succeed(f"systemd-run --unit=r11ga-sync{attempt} --collect /run/wrappers/bin/su operator -c '/run/current-system/sw/bin/strata config sync'")
            pid = hv.succeed("for n in $(seq 1 20000); do p=$(pgrep -n -u strata-controller -f eval-service) && { kill -STOP $p && echo $p; break; }; done; true").strip()
            if pid and hv.execute(f"grep -Eq '^State:[[:space:]]+T' /proc/{pid}/status")[0] == 0:
                held = (attempt, pid)
                break
            print(f"RESULT R11ga attempt {attempt}: the evaluation ended before it was held")
            hv.wait_until_succeeds(f"! systemctl is-active --quiet r11ga-sync{attempt}", timeout=120)
            controller_quiet()
        assert held, "no evaluation could be held in 5 attempts"
        attempt, pid = held
        unit = hv.succeed(f"cat /proc/{pid}/cgroup").strip()
        assert "strata-controller-eval@" in unit and f"-{main}_" in unit, ("the held evaluation is not the controller's", unit, main)
        hv.succeed(f"systemctl is-active --quiet r11ga-sync{attempt}")  # the sync request is unanswered
        print("RESULT R11ga evaluation held:", pid, unit, "attempt", attempt)
        a0 = accepted(bid)
        resolve_bg(bid, "r11ga")
        wait_accepted(bid, a0)
        time.sleep(10)
        # While held: no record, no fault point, links unchanged, the request unanswered.
        assert records(bid) == before, ("the resolve progressed while the evaluation held the gate", types(bid)[len(before):])
        assert hv.succeed(f"grep -E '^State:' /proc/{pid}/status").split()[1] == "T"
        hv.succeed(f"systemctl is-active --quiet {UNIT}")
        assert hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip() == main
        assert r10_restarts() == rs, ("the controller was killed or restarted while the evaluation was held", r10_restarts(), rs)
        hv.succeed("systemctl is-active --quiet r11ga")
        assert hv.execute("test -s /tmp/r11ga.code")[0] != 0, hv.succeed("cat /tmp/r11ga.code /tmp/r11ga.body || true")
        assert r11_present(links) == links and r11_gc_rooted(links) == links, (r11_present(links), r11_gc_rooted(links))
        assert r11_others(bid) == others, "another build's journal changed"
        t_cont = int(hv.succeed("date +%s%N"))
        hv.succeed(f"kill -CONT {pid}")
        # Released: the resolve proceeds through its window and release to
        # the configured fault point (a SIGKILL after the unlinks).
        r10_killed(rs)
        hv.succeed("systemctl stop r11ga 2>/dev/null || true")
        hv.wait_until_succeeds(f"! systemctl is-active --quiet r11ga-sync{attempt}", timeout=120)
        killed = records(bid)
        added = killed[len(before):]
        assert killed[:len(before)] == before
        assert [x["type"] for x in added] == ["RESOLUTION", "ROOTS_RELEASE_INTENT"] and added[0]["attempt"] == n0 + 1, added
        ev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/resolution/{added[0]['payload']['n']}.json"))
        first = ns(ev["observations"][0]["at"])
        print("RESULT R11ga after the release: records", [x["type"] for x in added], "evidence at", ev["at"],
              "first observation", ev["observations"][0]["at"], "t_cont", t_cont)
        assert first > t_cont, ("the resolve's window (under the exclusive gate) began before the evaluation was released", first, t_cont)
        assert ns(ev["at"]) < t_cont, ("the resolve hadn't started before the release", ev["at"], t_cont)
        assert added[0]["at"] > t_cont and added[1]["at"] > t_cont, added
        assert sorted(added[1]["payload"]["links"]) == links, added[1]
        assert r11_present(links) == [], r11_present(links)
        restart()
        done = records(bid)
        assert [x["type"] for x in r11_settling(done[len(killed):])] == ["ROOTS_RELEASED"], done[len(killed):]
        assert r11_gc_rooted(links) == [], r11_gc_rooted(links)
        a = r11_released(bid, links)
        print("RESULT R11ga after restart: admission", a)
        assert r11_others(bid) == others, "another build's journal changed"

    with subtest("S8-R11 (V-11b control B): an extra process in the controller's own cgroup → the resolve is refused not-established on B3 alone; nothing released"):
        bid = r10_uncertain("r11gb")
        others = r11_others(bid)
        restart(fault="release-before-released")
        synced, main = startup_barrier()
        links = r11_links(bid)
        assert links and r11_present(links) == links and r11_gc_rooted(links) == links, (links, r11_present(links))
        n0 = len(resolve_records(bid))
        before = records(bid)
        rs = r10_restarts()
        cg = hv.succeed(f"systemctl show -p ControlGroup --value {UNIT}").strip()
        extra = hv.succeed(f"setsid sleep 600 </dev/null >/dev/null 2>&1 & p=$!; echo $p > /sys/fs/cgroup{cg}/cgroup.procs; echo $p").strip()
        procs = hv.succeed(f"cat /sys/fs/cgroup{cg}/cgroup.procs").split()
        assert sorted(procs) == sorted([main, extra]), (procs, main, extra)
        assert hv.succeed(f"cat /proc/{extra}/cgroup").strip().endswith(cg), hv.succeed(f"cat /proc/{extra}/cgroup")
        code, body = r11_resolve_now(bid, "r11gb")
        alive = hv.execute(f"test -d /proc/{extra} && grep -qx {extra} /sys/fs/cgroup{cg}/cgroup.procs")[0] == 0
        added = records(bid)[len(before):]
        print("RESULT R11gb refusal:", code, body, "records", [(x["type"], x["payload"]) for x in added], "extra alive", alive)
        assert alive, "the extra process left the controller's cgroup during the request"
        assert code == "409" and body["code"] == "not-established", (code, body)
        assert [x["type"] for x in added] == ["RESOLVE_REFUSED"] and added[0]["attempt"] == n0 + 1, added
        obs = added[0]["payload"]["observations"]
        want = "T1 (Path B): B3: own cgroup has ["
        assert len(obs) == 1 and obs[0].startswith(want) and obs[0].endswith("]"), obs
        assert sorted(obs[0][len(want):-1].split()) == sorted([main, extra]), (obs, main, extra)
        assert body["conditions"] == obs, (body, obs)
        hv.succeed(f"systemctl is-active --quiet {UNIT}")
        assert hv.succeed(f"systemctl show -p MainPID --value {UNIT}").strip() == main
        assert r10_restarts() == rs, ("the fault point fired", r10_restarts(), rs)
        assert r11_present(links) == links and r11_gc_rooted(links) == links, (r11_present(links), r11_gc_rooted(links))
        assert r11_others(bid) == others, "another build's journal changed"
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        hv.succeed(f"kill {extra}")
        hv.wait_until_succeeds(f"! test -d /proc/{extra}", timeout=30)
        controller_quiet()
        # With B3's process gone, the same build resolves (no fault point).
        restart()
        startup_barrier()
        code, body = r11_resolve_now(bid, "r11gb2")
        added = records(bid)[len(before):]
        print("RESULT R11gb after the cleanup:", code, [x["type"] for x in added])
        assert code == "200" and body["resolved"], (code, body)
        assert [x["type"] for x in r11_settling(added)] == ["RESOLVE_REFUSED", "RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], added
        assert r11_gc_rooted(links) == [], r11_gc_rooted(links)
        r11_released(bid, links)
        assert r11_others(bid) == others, "another build's journal changed"

    # ---- S8-R1, S8-R2, S8-G1: hard kills before the durable GATE ----
    #
    # Observer (test-only, this VM): Linux audit rules for the controller's
    # user (uid of strata-controller.service and of the gate helper and Nix
    # clients it starts): every execve (with its argv) and every connect().
    # A daemon connection is a connect() to the nix-daemon socket; it is
    # the controller's when the connecting process is the unit's main
    # process or its child (ppid = MainPID: exec.Command children; the gate
    # helper is one, and its Nix client is the same process after exec);
    # its command is the process's last execve before the connect. The
    # daemon's own journal ("accepted connection from pid P, user U") is
    # cross-checked against it, and the kernel's lost-record counter must
    # stay 0. Audit times have millisecond resolution; a connection in the
    # same millisecond as FINAL_CHECK counts as after it (conservative).
    # Placed after the D6 subtests, which synchronize on the resolve's
    # acceptance only and so run here in the state they always had. A new
    # commit: B (dep, top of this nonce) unbuilt.
    import hashlib, re

    commit("pregate")
    DAEMON_SOCKET = "/nix/var/nix/daemon-socket/socket"
    CTRL_UID = hv.succeed("id -u strata-controller").strip()
    hv.succeed("systemctl is-active auditd.service")
    hv.succeed(f"auditctl -a always,exit -F arch=b64 -S execve -S connect -F uid={CTRL_UID} -k strata-pregate")
    print("RESULT audit rules:", hv.succeed("auditctl -l").strip())

    def audit_barrier():
        """Wait until every audit record emitted so far is in the log."""
        token = "strata-barrier-" + str(time.time_ns())
        hv.succeed(f"auditctl -m {token}")
        hv.wait_until_succeeds(f"cat /var/log/audit/audit.log* | grep -q {token}", timeout=30)

    def audit_events():
        """The rule's syscall events, in time order. Parsed in the VM
        (''${auditParse}); the file is copied out through the shared
        directory (not the shell: large shell outputs lost lines, see
        the implementation notes) and must match its in-VM sha256; the
        trailer's count must equal the events received, so a truncated
        transfer fails instead of dropping events."""
        audit_barrier()
        hv.succeed("cat /var/log/audit/audit.log* > /tmp/audit.all"
                   " && ${pkgs.python3}/bin/python3 ${auditParse} /tmp/audit.all strata-pregate > /tmp/audit.json")
        vm_sum = hv.succeed("sha256sum /tmp/audit.json").split()[0]
        n_file = int(hv.succeed("wc -l < /tmp/audit.json").strip())
        hv.copy_from_machine("/tmp/audit.json", "hb-audit")
        copied = hv.out_dir / "hb-audit" / "audit.json"
        data = copied.read_bytes()
        copied.unlink()
        assert hashlib.sha256(data).hexdigest() == vm_sum, "audit events: the copy differs from the VM's file"
        lines = [l for l in data.decode().split("\n") if l]
        out = [json.loads(l) for l in lines]
        trailer = out.pop() if out and "end" in out[-1] else {}
        assert trailer and trailer["end"] == len(out) == trailer["ids"] and len(lines) == n_file, \
            ("audit events", len(out), "trailer", trailer, "lines", len(lines), "in file", n_file)
        return out

    def nix_kind(argv):
        """realise: a build client (nix-store --realise without --dry-run);
        dry-run: the planner's dry-run (§5.5); register-root: root
        registration (nix build --out-link of a valid path); query: any
        other command (--check-validity, --query ...)."""
        if "--realise" in argv:
            return "dry-run" if "--dry-run" in argv else "realise"
        if "build" in argv and "--out-link" in argv:
            return "register-root"
        if argv[-5:] == ["store", "info", "--json", "--store", "daemon"]:
            return "attestation-check"
        return "query"

    def daemon_contacts(main_pid, since_ms=0):
        """Every connect() to the daemon socket by the controller's user
        since since_ms: pid, ppid, whether it is the controller unit's
        (main process or its child), the process's command (its last
        execve), and the command's kind."""
        last = {}
        out = []
        for e in audit_events():
            if e["syscall"] == 59 and e["success"]:
                last[e["pid"]] = e.get("argv", [])
            elif e["syscall"] == 42 and e.get("path") == DAEMON_SOCKET and e["ts_ms"] >= since_ms:
                argv = last.get(e["pid"], [])
                out.append({"pid": e["pid"], "ppid": e["ppid"], "ts_ms": e["ts_ms"], "accepted": e["success"],
                            "controller": e["pid"] == main_pid or e["ppid"] == main_pid,
                            "argv": argv, "kind": nix_kind(argv)})
        return out

    def execs(since_ms=0):
        return [e for e in audit_events() if e["syscall"] == 59 and e["success"] and e["ts_ms"] >= since_ms]

    def daemon_accepted_pids(user="strata-controller", since_ms=None):
        """PIDs the nix-daemon logged as accepted connections of user
        (since since_ms, to the second, rounded down)."""
        since = f" --since @{since_ms // 1000}" if since_ms is not None else ""
        log = hv.succeed(f"journalctl -u nix-daemon.service --no-pager -o cat{since}")
        return {int(p) for p in re.findall(r"accepted connection from pid (\d+), user " + user + r"\b", log)}

    def audit_lost():
        m = re.search(r"lost (\d+)", hv.succeed("auditctl -s"))
        assert m is not None, "auditctl -s has no lost counter"
        return int(m.group(1))

    # Accepted controller-user connections the daemon logged before the
    # audit rule existed (the rule was added just above).
    BEFORE_AUDIT = daemon_accepted_pids()

    def at_ms(bid, typ):
        rs = [r for r in records(bid) if r["type"] == typ]
        return rs[-1]["at"] // 1_000_000 if rs else None

    def plan_of(bid):
        n = max(int(f.split(".")[0]) for f in hv.succeed(f"ls {STATE}/builds/{bid}/plans").split())
        return json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/plans/{n}.json"))

    def out_valid(path):
        return hv.execute(f"nix-store --check-validity {path}")[0] == 0

    def b_unexecuted(B):
        """No output of B is valid and no build log of B exists."""
        for d in B:
            for o in hv.succeed(f"nix-store --query --outputs {d}").split():
                assert not out_valid(o), (d, o)
            base = d.rsplit("/", 1)[1]
            hv.fail(f"ls /nix/var/log/nix/drvs/{base[:2]}/{base[2:]}*")

    def gate_helpers(main_pid):
        """Live children of the controller that are the start-gate helper."""
        out = []
        for c in hv.succeed(f"cat /proc/{main_pid}/task/*/children").split():
            st, cmd = hv.execute(f"tr '\\0' ' ' < /proc/{c}/cmdline")
            if st == 0 and " build-gate " in f" {cmd} ":
                out.append((int(c), cmd.strip(), hv.succeed(f"readlink /proc/{c}/exe").strip(),
                            hv.succeed(f"grep '^State:' /proc/{c}/status").strip()))
        return out

    def stopped_at(pid):
        hv.wait_until_succeeds(f"grep -q '^State:.*T' /proc/{pid}/status", timeout=180)

    def kill_unit():
        """A hard kill of the whole controller unit (every process of its
        cgroup), then wait until it is inactive."""
        hv.succeed(f"systemctl kill --signal=KILL {UNIT}")
        hv.wait_until_succeeds(f"! systemctl is-active --quiet {UNIT}", timeout=60)

    def pregate(fault, label, action="stop"):
        """A build stopped (SIGSTOP) at fault, before any durable GATE."""
        restart(fault=fault, action=action)
        sync_and_evaluate()
        pid = int(controller_pid())
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        stopped_at(pid)
        ts = types(bid)
        print(f"RESULT {label} records at the stop:", ts[ts.index("ADMITTED"):])
        return pid, bid

    def pregate_recovered(pid, bid, label, stop_ms, B, expect_build_intent):
        """After the kill: the ordinary startup recovery (a restart, no
        fault point) settles the build; then a second restart changes
        nothing. Returns the recovered record."""
        kill_unit()
        killed_ms = int(hv.succeed("date +%s%3N").strip())
        restart()
        r = show(bid)
        ts = types(bid)
        recs = records(bid)
        print(f"RESULT {label} after recovery:", r["state"], r["outcome"], r["rootRelease"],
              [(x["kind"], x["state"]) for x in r["rootReports"]], ts[ts.index("ADMITTED"):])
        # FAILED interrupted-before-build from the recovery's own records.
        assert r["state"] == "FAILED" and r["outcome"] == "interrupted-before-build", r
        assert r["realization"] == "not-started", r
        for t in ("GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR", "EVIDENCE", "PATH_B", "NOOP"):
            assert t not in ts, (t, ts)
        assert ts.count("TERMINAL") == 1 and ts.count("ADMITTED") == 1, ts
        st_rec = [x for x in recs if x["type"] == "STATE"][-1]
        term = [x for x in recs if x["type"] == "TERMINAL"][0]
        assert st_rec["step"] == "recovery" and st_rec["payload"]["to"] == "FAILED", st_rec
        assert term["step"] == "recovery" and term["payload"] == {"state": "FAILED", "outcome": "interrupted-before-build"}, term
        last_state = len(ts) - 1 - ts[::-1].index("STATE")
        assert ts[last_state + 1] == "TERMINAL" and recs[last_state]["step"] == "recovery", ts
        # Roots: every created input root released after TERMINAL; no link
        # of the build left that isn't a created, unreleased root.
        assert r["rootRelease"] == "complete", r
        assert not [x for x in r["rootReports"] if x["state"] == "created"], r["rootReports"]
        if "ROOT_CREATED" in ts:
            assert ts.index("TERMINAL") < ts.index("ROOTS_RELEASE_INTENT") < ts.index("ROOTS_RELEASED"), ts
        for x in r["rootReports"]:
            hv.fail(f"test -e {x['link']}")
        hv.fail(f"test -e {STATE}/gcroots/builds/{bid}")
        assert hv.succeed(f"ls -A {STATE}/gcroots/inputs/{bid} 2>/dev/null || true").strip() == "", "input links left"
        build_intents = [x for x in r["rootReports"] if x["kind"] == "build"]
        assert [x["state"] for x in build_intents] == (["unresolved"] if expect_build_intent else []), r["rootReports"]
        # Never resumed or retried: no realise client of the controller's
        # user after the stop, B never executed.
        assert not [e for e in execs(stop_ms) if nix_kind(e.get("argv", [])) == "realise"], execs(stop_ms)
        assert not [c for c in daemon_contacts(0, killed_ms) if c["kind"] == "realise"], daemon_contacts(0, killed_ms)
        b_unexecuted(B)
        assert admission()["state"] == "open", admission()
        # Idempotent: a second startup recovery adds nothing.
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"
        assert show(bid)["state"] == "FAILED" and admission()["state"] == "open"
        return r

    with subtest("S8-R1 (a): hard kill during PLANNING, after an input-root intent, before its registration → FAILED interrupted-before-build; never run"):
        pid, bid = pregate("root-after-intent", "R1a")
        ts, recs = types(bid), records(bid)
        stop_ms = int(hv.succeed("date +%s%3N").strip())
        state = [x["payload"]["to"] for x in recs if x["type"] == "STATE"][-1]
        assert state == "PLANNING" and ts[-1] == "ROOT_INTENT" and recs[-1]["payload"]["kind"] == "input", ts
        assert "ROOT_CREATED" not in ts and "FINAL_CHECK" not in ts and "GATE" not in ts and "DRYRUN" not in ts, ts
        hv.fail(f"test -e {recs[-1]['payload']['link']}")  # the intent's link not created yet
        assert not gate_helpers(pid), gate_helpers(pid)
        contacts = [c for c in daemon_contacts(pid, at_ms(bid, "ADMITTED")) if c["controller"]]
        print("RESULT R1a controller daemon contacts:", [(c["kind"], c["argv"][1:3]) for c in contacts])
        assert not [c for c in contacts if c["kind"] in ("realise", "dry-run")], contacts
        B = plan_of(bid)["buildSet"]
        assert B, "B empty"
        pregate_recovered(pid, bid, "R1a", stop_ms, B, expect_build_intent=False)
        # The input intent settled from the filesystem (link absent: not
        # created), not left unresolved.
        assert not [x for x in show(bid)["rootReports"] if x["state"] == "unresolved"], show(bid)["rootReports"]

    with subtest("S8-R1 (b): hard kill during PLANNING, after the durable DRYRUN (input roots created) → FAILED interrupted-before-build; roots released; never run"):
        pid, bid = pregate("journal-after-fsync:DRYRUN", "R1b")
        ts, recs = types(bid), records(bid)
        stop_ms = int(hv.succeed("date +%s%3N").strip())
        state = [x["payload"]["to"] for x in recs if x["type"] == "STATE"][-1]
        assert state == "PLANNING" and ts[-1] == "DRYRUN" and "FINAL_CHECK" not in ts and "GATE" not in ts, ts
        created = [x["payload"]["link"] for x in recs if x["type"] == "ROOT_CREATED"]
        assert created and not [x for x in recs if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"], ts
        for l in created:
            hv.succeed(f"test -L {l}")
        assert not gate_helpers(pid)
        contacts = [c for c in daemon_contacts(pid, at_ms(bid, "ADMITTED")) if c["controller"]]
        print("RESULT R1b controller daemon contacts:", [(c["kind"], c["argv"][1:3]) for c in contacts])
        # Planning's own daemon use: queries, root registration and the
        # dry-run (§5.5); never a realisation.
        assert [c for c in contacts if c["kind"] == "dry-run"] and not [c for c in contacts if c["kind"] == "realise"], contacts
        B = plan_of(bid)["buildSet"]
        r = pregate_recovered(pid, bid, "R1b", stop_ms, B, expect_build_intent=False)
        assert sorted(x["link"] for x in r["rootReports"] if x["kind"] == "input" and x["state"] == "released") == sorted(created), r["rootReports"]

    # ---- R-S slice 4: a durable record beyond head.json, adopted ----
    # The record's durability point is its fsync; head.json is then
    # replaced (temporary file, fsync, rename, directory fsync). A kill
    # between the two leaves head.json one record behind: startup recovery
    # adopts the record (journal fsynced, head.json repaired, no record
    # written) before any other step. Same boot (process kill); the boot
    # suite repeats (a) with a hard VM stop.

    def head_seq(bid):
        return json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/head.json"))["seq"]

    def journal_bytes(bid):
        return hv.succeed(f"cat {STATE}/builds/{bid}/journal")

    def paused_recovery(fault):
        """Start the controller paused at fault inside its startup recovery
        (the pause action: exact for the calling goroutine). Not restart():
        the API is served only after recovery."""
        env = f"[Service]\nEnvironment=STRATA_FAULTPOINT={fault}\nEnvironment=STRATA_FAULTPOINT_ACTION=pause\n"
        hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(env)} > {DROPIN}")
        hv.succeed(f"systemctl daemon-reload && systemctl start {UNIT}")
        pid = controller_pid()
        stopped_at(pid)
        return pid

    def rs4_adopted(bid, at_stop, label):
        """After recovery: the journal at the stop is a prefix (nothing
        rewritten), DRYRUN once, head.json naming the last record."""
        ts = types(bid)
        print(f"RESULT {label} after recovery: head {head_seq(bid)} of {len(ts)};", ts[ts.index("DRYRUN"):])
        assert journal_bytes(bid).startswith(at_stop), "a record before the stop was rewritten"
        assert ts.count("DRYRUN") == 1, ts
        assert head_seq(bid) == len(ts), (head_seq(bid), len(ts))

    with subtest("R-S4 (a): hard kill during DRYRUN's head.json update (before / after its rename) → DRYRUN durable; startup recovery adopts it once, head.json current; FAILED interrupted-before-build"):
        for fp, lag in (("journal-head-before-rename:DRYRUN", 1), ("journal-head-after-rename:DRYRUN", 0)):
            label = "RS4a-" + fp.split(":")[0][len("journal-head-"):]
            pid, bid = pregate(fp, label, action="pause")
            stop_ms = int(hv.succeed("date +%s%3N").strip())
            ts = types(bid)
            print(f"RESULT {label} at the stop: head {head_seq(bid)} of {len(ts)}")
            assert ts[-1] == "DRYRUN" and head_seq(bid) == len(ts) - lag, (fp, ts, head_seq(bid))
            at_stop = journal_bytes(bid)
            B = plan_of(bid)["buildSet"]
            pregate_recovered(pid, bid, label, stop_ms, B, expect_build_intent=False)
            rs4_adopted(bid, at_stop, label)

    with subtest("R-S4 (b): hard kill during startup adoption (inside the repair, before head.json's rename; after the repair, before recovery continues) → the next startup completes it; nothing written twice"):
        pid, bid = pregate("journal-after-fsync:DRYRUN", "RS4b", action="pause")
        stop_ms = int(hv.succeed("date +%s%3N").strip())
        ts = types(bid)
        n = len(ts)
        assert ts[-1] == "DRYRUN" and head_seq(bid) == n - 1, (ts, head_seq(bid))
        at_stop = journal_bytes(bid)
        B = plan_of(bid)["buildSet"]
        kill_unit()
        paused_recovery("journal-repair-before-rename:DRYRUN")
        print("RESULT RS4b paused inside the repair: head", head_seq(bid), "of", len(types(bid)))
        assert journal_bytes(bid) == at_stop and head_seq(bid) == n - 1, (types(bid), head_seq(bid))
        kill_unit()
        pid = paused_recovery("journal-repair-after-head:DRYRUN")
        print("RESULT RS4b paused after the repair: head", head_seq(bid), "of", len(types(bid)))
        assert journal_bytes(bid) == at_stop and head_seq(bid) == n, (types(bid), head_seq(bid))
        pregate_recovered(pid, bid, "RS4b", stop_ms, B, expect_build_intent=False)
        rs4_adopted(bid, at_stop, "RS4b")

    # ---- R-S slice 5b: a hard kill inside the failed-append cleanup ----
    # (slice 5a: after a record write or fsync error, the attempted bytes
    # are copied to a forensic file, fsynced, then truncated away). Fault-
    # injection build only: journal-cleanup-<point>:DRYRUN makes DRYRUN's
    # record fsync fail (the complete line written, not fsynced),
    # journal-wcleanup-<point>:DRYRUN its write (half the line written);
    # the cleanup then runs to <point>, where the controller is paused and
    # the whole unit killed (SIGKILL). Same boot. The startup recovery
    # (a fresh process) must: keep every byte before s0 (the records
    # head.json names); adopt a complete attempted record (slice 4 rule) or
    # quarantine a partial one as the torn tail (Open's rule), or find
    # nothing after s0; never read, count, change or remove the forensic
    # copy; settle FAILED interrupted-before-build (never run, roots
    # released, no GATE); open admission only after that; and a further
    # startup writes nothing.

    import base64

    def rs5_boot_id():
        return hv.succeed("cat /proc/sys/kernel/random/boot_id").strip()

    def rs5_journal(bid):
        """(complete lines, tail bytes after the last newline) of the journal."""
        raw = hv.succeed(f"base64 -w0 {STATE}/builds/{bid}/journal")
        b = base64.b64decode(raw)
        i = b.rfind(b"\n") + 1
        return b[:i], b[i:]

    def rs5_quarantines(bid):
        """{name: sha256 and size} of the build directory's forensic copies."""
        out = hv.succeed(f"cd {STATE}/builds/{bid} && for f in journal.append-*.quarantine; do [ -e \"$f\" ] && echo \"$f $(stat -c %s \"$f\") $(sha256sum < \"$f\" | cut -d' ' -f1)\"; done; true")
        return {l.split()[0]: (int(l.split()[1]), l.split()[2]) for l in out.splitlines()}

    def rs5_quarantine_bytes(bid, name):
        return base64.b64decode(hv.succeed(f"base64 -w0 {STATE}/builds/{bid}/{name}"))

    def rs5_listing(bid):
        return hv.succeed(f"cd {STATE}/builds/{bid} && find . -type f -print0 | sort -z | xargs -0 sha256sum")

    RS5_TRUNCATED = ("after-truncate", "after-truncate-fsync", "after-verify")
    RS5_NO_COPY = ("begin", "after-stat", "after-read")

    def rs5_case(failure, point):
        fp = ("journal-cleanup-" if failure == "fsync" else "journal-wcleanup-") + point + ":DRYRUN"
        label = f"RS5-{failure}-{point}"
        boot = rs5_boot_id()
        restart(fault=fp, action="pause")
        sync_and_evaluate()
        pid = int(controller_pid())
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        stopped_at(pid)
        stop_ms = int(hv.succeed("date +%s%3N").strip())
        # The state at the stop, read from the files (the controller is
        # stopped: no API).
        lines, tail = rs5_journal(bid)
        recs = [json.loads(l.rsplit(b" sha256:", 1)[0]) for l in lines.splitlines()]
        hd = head_seq(bid)
        prefix = b"".join(l + b"\n" for l in lines.splitlines()[:hd])
        s0 = len(prefix)
        qs = rs5_quarantines(bid)
        print(f"RESULT {label} at the stop: head {hd} of {len(recs)} complete lines; tail {len(tail)} bytes;",
              [r["type"] for r in recs][-3:], qs)
        # head.json names the last record before DRYRUN: DRYRUN never
        # committed (its fsync or write failed).
        assert recs[hd - 1]["type"] != "DRYRUN" and "DRYRUN" not in [r["type"] for r in recs[:hd]], recs
        truncated = point in RS5_TRUNCATED
        attempted = lines[s0:] + tail
        if truncated:
            assert attempted == b"", ("bytes after s0 past the truncation", attempted)
        elif failure == "fsync":
            # Exactly the complete DRYRUN line after s0, nothing else.
            assert tail == b"" and len(recs) == hd + 1 and recs[hd]["type"] == "DRYRUN", (recs[hd:], tail)
        else:
            assert len(recs) == hd and 0 < len(tail) and b"\n" not in tail and b'"DRYRUN"' in tail, tail
        if point in RS5_NO_COPY:
            assert qs == {}, qs
        else:
            assert len(qs) == 1, qs
            (qname, (qsize, _)), = qs.items()
            assert qname.startswith(f"journal.append-{hd + 1}-"), qname
            q = rs5_quarantine_bytes(bid, qname)
            if point == "after-quarantine-create":
                assert q == b"", q
            elif point == "quarantine-partial":
                assert 0 < len(q) < len(attempted) and attempted.startswith(q), (q, attempted)
            elif not truncated:
                assert q == attempted, (q, attempted)
            else:
                assert b'"DRYRUN"' in q and (q.endswith(b"\n") == (failure == "fsync")), q
        B = plan_of(bid)["buildSet"]
        since = hv.succeed("date '+%Y-%m-%d %H:%M:%S'").strip()
        pregate_recovered(pid, bid, label, stop_ms, B, expect_build_intent=False)
        # The process died of SIGKILL (not a graceful exit), in this boot.
        assert "status=9/KILL" in hv.succeed(f"journalctl -u {UNIT} --since '{since}' --no-pager"), "not a SIGKILL"
        assert rs5_boot_id() == boot, "not the same boot"
        after_lines, after_tail = rs5_journal(bid)
        ts = types(bid)
        print(f"RESULT {label} after recovery:", ts[hd - 1:hd + 3], rs5_quarantines(bid))
        assert after_tail == b"" and after_lines.startswith(prefix), "a record before s0 was lost or rewritten"
        adopted = failure == "fsync" and not truncated
        assert ts.count("DRYRUN") == (1 if adopted else 0), ts
        if adopted:
            assert after_lines.startswith(prefix + attempted), "the adopted record was rewritten"
        # After s0 (and the adopted record): only the recovery's records.
        first = records(bid)[hd + (1 if adopted else 0)]
        assert first["step"] == "recovery", first
        torn = hv.succeed(f"ls {STATE}/builds/{bid} | grep -c '^journal\\.tail-.*\\.quarantine$' || true").strip()
        assert torn == ("1" if failure == "write" and not truncated else "0"), torn
        # The forensic copy: inert (unchanged, not removed, nothing added).
        assert rs5_quarantines(bid) == qs, (qs, rs5_quarantines(bid))
        assert head_seq(bid) == len(ts), (head_seq(bid), len(ts))
        # One more startup: nothing in the build directory changes.
        before = rs5_listing(bid)
        restart()
        assert rs5_listing(bid) == before, "a further startup wrote"
        assert show(bid)["state"] == "FAILED" and admission()["state"] == "open"
        return bid

    with subtest("R-S5b (A): hard kill in the cleanup before the forensic copy is created (record write error; record fsync error) → bytes before s0 kept; a partial record torn-tail quarantined, a complete one adopted; FAILED interrupted-before-build; no copy"):
        rs5_case("write", "after-read")
        rs5_case("fsync", "after-read")

    with subtest("R-S5b (B): hard kill after the copy's creation; during its write (partial copy); after its write, before its fsync → the copy (empty, partial, complete) inert; complete record adopted; FAILED interrupted-before-build"):
        for point in ("after-quarantine-create", "quarantine-partial", "after-quarantine-write"):
            rs5_case("fsync", point)

    with subtest("R-S5b (C): hard kill after the copy's fsync; after its close (before the directory fsync); after the directory fsync → copy inert; record adopted; FAILED interrupted-before-build"):
        for point in ("after-quarantine-fsync", "after-quarantine-close", "after-quarantine-dirsync"):
            rs5_case("fsync", point)

    with subtest("R-S5b (D): hard kill after the directory fsync (before the truncation: adopted); after the truncation, before the journal fsync; after that fsync, before the final check (record write error and record fsync error) → nothing after s0; FAILED interrupted-before-build"):
        rs5_case("fsync", "after-truncate")
        rs5_case("fsync", "after-truncate-fsync")
        rs5_case("write", "after-truncate")

    with subtest("R-S5b (E): hard kill after the final verification, before Append returns (record fsync error; record write error) → the journal exactly the records before s0; copy inert; FAILED interrupted-before-build"):
        rs5_case("fsync", "after-verify")
        rs5_case("write", "after-verify")

    # Q5 (S8-R2/G1 accepted wording, S8/C criteria §1.2): after FINAL_CHECK
    # and before a durable GATE, a process started by the controller may
    # run only Realize's documented read-only daemon checks, each in its
    # exact form with the plan's verified Nix client, and the held
    # start-gate process. Any other Nix command (in particular a
    # build-capable one), or a daemon connection by a process whose command
    # is not one of those checks, fails. Uid-wide, not by process tree:
    # every process the controller starts runs as its user (User=, empty
    # capability set, NoNewPrivileges), wherever it is in the tree, so a
    # grandchild or a re-parented process is still seen.
    def build_capable(argv):
        """For the failure messages: a Nix invocation that can build or
        realise in the pinned Nix (2.35.6, src/nix/nix-store/nix-store.cc):
        nix-store --realise/--realize/-r, --query with
        --force-realise/--force-realize/-f, a combined short flag holding r
        or f; any `nix` command other than the attestation's `store info` and `--version`;
        nix-build, nix-shell, nix-env, nix-instantiate."""
        prog = argv[0].rsplit("/", 1)[-1] if argv else ""
        if prog == "nix-store":
            return any(a in ("--realise", "--realize", "--force-realise", "--force-realize")
                       or (re.fullmatch(r"-[A-Za-z]+", a) is not None and ("r" in a or "f" in a)) for a in argv[1:])
        if prog == "nix":
            return argv[1:] not in (["--extra-experimental-features", "nix-command", "store", "info", "--json", "--store", "daemon"], ["--version"])
        return prog in ("nix-build", "nix-shell", "nix-env", "nix-instantiate")

    def r2_classify(e, plan, main_pid, ctl_exe, build_link):
        """The permitted kind of an exec event after FINAL_CHECK, or None.
        Exact argv; the executable resolved by the kernel (audit exe):
        nix-store is a link to the plan's verified `nix`."""
        client = plan["identity"]["nix"]["clientBinary"]
        store = client.rsplit("/", 1)[0] + "/nix-store"
        argv, exe = e.get("argv", []), e.get("exe")
        F = plan["frontier"]
        if exe == client:
            if argv[:2] == [store, "--check-validity"] and len(argv) == 3 and argv[2] in F:
                return "check-validity"
            if argv[:3] == [store, "--query", "--roots"] and len(argv) == 4 and argv[3] in F:
                return "query-roots"
            if argv == [client, "--extra-experimental-features", "nix-command", "store", "info", "--json", "--store", "daemon"]:
                return "store-info"
            if argv == [client, "--version"]:
                # Guard 6's version check by the attestation reader's own
                # Runner before `store info` (nixattest.Host.StoreInfo):
                # local, no store opened; it must make no connection.
                return "nix-version"
            return None
        if exe == ctl_exe and e["ppid"] == main_pid and argv == [
                ctl_exe, "build-gate", "--client", store, "--top", plan["identity"]["target"]["drvPath"], "--link", build_link]:
            return "gate-helper"
        if exe.rsplit("/", 1)[-1] == "systemctl" and argv[1:2] == ["show"]:
            return "systemctl-show"  # the N50 and attestation unit reads; not a Nix client
        return None

    def r2_q5(label, bid, main_pid, fc, plan, expect_helper):
        """The Q5 check of one window at its stop (the controller SIGSTOPped
        at the fault point): every exec and every daemon connection by the
        controller's user since FINAL_CHECK, classified; the controller
        unit's cgroup at the stop; the daemon's own log. Returns a summary."""
        evs = audit_events()
        ctl_exe = hv.succeed(f"readlink /proc/{main_pid}/exe").strip()
        bi = [x for x in records(bid) if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"]
        build_link = bi[0]["payload"]["link"] if bi else None
        last = {}
        execs_after, bad = [], []
        for e in evs:
            if e["syscall"] == 59 and e["success"]:
                k = r2_classify(e, plan, main_pid, ctl_exe, build_link) if e["ts_ms"] >= fc else "before-final-check"
                last[e["pid"]] = (k, e)
                if e["ts_ms"] >= fc:
                    execs_after.append((k, e["pid"], e["ppid"], e.get("argv", [])))
                    if k is None:
                        bad.append(("exec not permitted after FINAL_CHECK", "build-capable" if build_capable(e.get("argv", [])) else "unknown",
                                    e["pid"], e["ppid"], e["exe"], e.get("argv", [])))
        conns = []
        for e in evs:
            if e["syscall"] == 42 and e.get("path") == DAEMON_SOCKET and e["ts_ms"] >= fc:
                k, x = last.get(e["pid"], (None, None))
                conns.append((k, e["pid"], e["ppid"], e["success"], e["exe"]))
                if k not in ("check-validity", "query-roots", "store-info") or e["exe"] != plan["identity"]["nix"]["clientBinary"] \
                        or e["ppid"] != main_pid:
                    bad.append(("daemon connection not permitted after FINAL_CHECK", k, e["pid"], e["ppid"], e["exe"],
                                x.get("argv") if x else None, "build-capable" if x and build_capable(x.get("argv", [])) else ""))
        print(f"RESULT {label} Q5 execs after FINAL_CHECK:", [(k, p, pp, a[:3]) for k, p, pp, a in execs_after])
        print(f"RESULT {label} Q5 daemon connections after FINAL_CHECK:", conns)
        assert not bad, (f"{label}: Q5", bad)
        # Exactly Realize's preconditions (windows 3-4) or nothing (1-2),
        # each accepted, from a direct child of the controller.
        kinds = sorted(k for k, _, _, ok, _ in conns if ok)
        F = plan["frontier"]
        want = sorted(["check-validity"] * len(F) + ["query-roots"] * len(F) + ["store-info"]) if build_link else []
        assert kinds == want and all(ok for _, _, _, ok, _ in conns), (label, conns, want)
        helpers = [p for k, p, _, _ in execs_after if k == "gate-helper"]
        assert len(helpers) == (1 if expect_helper else 0), (label, execs_after)
        # The cgroup at the stop: the controller, and (window 4) the held
        # helper; nothing else in the unit runs (a process that ran and
        # exited is in the audit above).
        cg = hv.succeed(f"systemctl show -p ControlGroup --value {UNIT}").strip()
        procs = sorted(int(p) for p in hv.succeed(f"cat /sys/fs/cgroup{cg}/cgroup.procs").split())
        assert procs == sorted([main_pid] + helpers), (label, procs, main_pid, helpers)
        # The daemon's own log: every connection of the controller's user it
        # accepted since FINAL_CHECK's second is one the audit saw (since
        # then, or before FINAL_CHECK within that second).
        audited = {e["pid"] for e in evs if e["syscall"] == 42 and e.get("path") == DAEMON_SOCKET and e["ts_ms"] >= fc - 1000}
        unseen = daemon_accepted_pids(since_ms=fc) - audited
        assert not unseen, (label, "daemon-logged connections the audit didn't see", unseen)
        for p in helpers:
            assert p not in daemon_accepted_pids(since_ms=fc), (label, "the daemon accepted a connection from the gate helper", p)
        return {"connections": kinds, "execs": sorted({k for k, _, _, _ in execs_after}), "cgroup": len(procs)}

    # R2's four windows before GATE (FINAL_CHECK → STATE BUILDING →
    # ROOT_INTENT{build} → client started held → GATE) and G1.
    pregate_results = {}

    def pregate_window(fault, label, expect_last, expect_build_intent, expect_helper):
        pid, bid = pregate(fault, label)
        ts, recs = types(bid), records(bid)
        stop_ms = int(hv.succeed("date +%s%3N").strip())
        assert ts[-len(expect_last):] == expect_last, (label, ts)
        assert "GATE" not in ts and "GATE_RELEASED" not in ts, ts
        bi = [x for x in recs if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"]
        assert len(bi) == (1 if expect_build_intent else 0), recs
        fc = at_ms(bid, "FINAL_CHECK")
        after = [c for c in daemon_contacts(pid, fc) if c["controller"]]
        allc = [c for c in daemon_contacts(pid, at_ms(bid, "ADMITTED")) if c["controller"]]
        print(f"RESULT {label} controller daemon contacts after FINAL_CHECK:", [(c["kind"], c["argv"][1:]) for c in after])
        # Never a build client. Every contact after FINAL_CHECK is one of
        # Realize's read-only preconditions (§9.1): the frontier roots'
        # verification (--check-validity, --query --roots of a frontier
        # path) and the daemon attestation's trust check (N24, `nix store
        # info --json --store daemon`).
        plan = plan_of(bid)
        assert not [c for c in allc if c["kind"] == "realise"], allc
        for c in after:
            frontier_query = c["kind"] == "query" and c["argv"][1] in ("--check-validity", "--query") and c["argv"][-1] in plan["frontier"]
            assert frontier_query or c["kind"] == "attestation-check", c
        q5 = r2_q5(label, bid, pid, fc, plan, expect_helper)
        if bi:
            hv.fail(f"test -e {bi[0]['payload']['link']}")  # created only by the Nix client's --add-root
        helpers = gate_helpers(pid)
        print(f"RESULT {label} gate helpers:", helpers)
        if expect_helper:
            # The client started held: the controller's own binary waiting
            # on its gate pipe (not Nix), never exec'd into Nix.
            assert len(helpers) == 1, helpers
            hpid, cmd, exe, state = helpers[0]
            assert exe.endswith("/bin/strata-controller") and "--client" in cmd and "nix-store" in cmd, helpers
            # Its only exec is its own start (the controller binary).
            hx = [e for e in execs(fc) if e["pid"] == hpid]
            assert len(hx) == 1 and hx[0]["exe"].endswith("/bin/strata-controller") and hx[0]["ppid"] == pid, hx
            assert hpid not in daemon_accepted_pids(since_ms=fc), f"nix-daemon accepted a connection from the gate helper {hpid}"
            assert not [c for c in daemon_contacts(0, fc) if c["pid"] == hpid], "the gate helper connected"
        else:
            assert not helpers, helpers
        # Consistency of the two observers: every accepted controller-user
        # connection the daemon logged is one the audit saw.
        seen = {c["pid"] for c in daemon_contacts(0)}
        missing = daemon_accepted_pids() - seen - BEFORE_AUDIT
        if missing:
            for mp in sorted(missing)[:3]:
                print(f"RESULT observer gap pid {mp}:", hv.succeed(f"cat /var/log/audit/audit.log* | grep -E ' (pid|ppid)={mp} ' | head -4 || true").strip()[:1500])
        assert not missing, missing
        pregate_results[label] = {"q5": q5, "after_final_check": len(after), "commands": sorted({" ".join(c["argv"][1:4] if c["kind"] == "query" else c["argv"][3:5]) for c in after})}
        pregate_recovered(pid, bid, label, stop_ms, plan["buildSet"], expect_build_intent)

    with subtest("S8-R2 window 1: hard kill after the durable FINAL_CHECK, before STATE BUILDING → no daemon contact after FINAL_CHECK; FAILED interrupted-before-build"):
        pregate_window("journal-after-fsync:FINAL_CHECK", "R2w1", ["DRYRUN", "FINAL_CHECK"], False, False)
        assert pregate_results["R2w1"]["after_final_check"] == 0, pregate_results

    with subtest("S8-R2 window 2: hard kill after STATE BUILDING, before the build-root intent → no daemon contact after FINAL_CHECK; FAILED interrupted-before-build"):
        pregate_window("buildctl-after-final-check", "R2w2", ["FINAL_CHECK", "STATE"], False, False)
        assert pregate_results["R2w2"]["after_final_check"] == 0, pregate_results

    with subtest("S8-R2 window 3: hard kill after ROOT_INTENT{build}, before the client starts → no build client; FAILED interrupted-before-build; build-root intent unresolved (RS5)"):
        pregate_window("exec-after-root-intent", "R2w3", ["STATE", "ROOT_INTENT"], True, False)

    with subtest("S8-R2 window 4 / S8-G1: hard kill with the client started and held, before GATE → the helper never became Nix nor reached the daemon; FAILED interrupted-before-build"):
        pregate_window("gate-after-start", "R2w4-G1", ["STATE", "ROOT_INTENT"], True, True)

    with subtest("S8-R2/G1 observer: no audit record lost"):
        print("RESULT pregate summary:", pregate_results)
        print("RESULT audit events of the rule:", len(audit_events()))
        print("RESULT audit logs:", hv.succeed("ls -l /var/log/audit").strip().replace("\n", " | "))
        assert audit_lost() == 0, hv.succeed("auditctl -s")
        # The rules end with this section: the subtests below run as
        # before (the positive control below adds its rule only around
        # its own build).
        hv.succeed("auditctl -D -k strata-pregate")
        assert hv.succeed("auditctl -l").strip() == "No rules", hv.succeed("auditctl -l")

    # ---- S8-R3, S8-R4: hard kills after the durable GATE, before EVIDENCE ----
    #
    # Criteria: docs/architecture/host-build-s8-c-proposal.md §1.2. The full
    # controller is stopped at an exact boundary (fault point, "pause":
    # nothing after it runs) or, mid-build, after GATE_RELEASED while the
    # builder runs; then the whole unit is killed (SIGKILL to every process
    # of its cgroup: the controller, the gate helper or Nix client) and
    # started normally in the same boot: its startup recovery (before the
    # API is served) settles the build. The same audit rule as above shows
    # that no build client of the controller's user ran after the kill.
    # Each scenario ends with an explicit resolution (not part of R3/R4),
    # so the next build is admitted.
    hv.succeed(f"auditctl -a always,exit -F arch=b64 -S execve -S connect -F uid={CTRL_UID} -k strata-pregate")

    def boot_id():
        return hv.succeed("cat /proc/sys/kernel/random/boot_id").strip()

    def unit_invocation():
        return hv.succeed(f"systemctl show -p InvocationID --value {UNIT}").strip()

    def last_payload(bid, typ):
        rs = [x for x in records(bid) if x["type"] == typ]
        return rs[-1]["payload"] if rs else None

    def postgate(label, nonce, fault=None, template="${flakeTemplate}"):
        """A build stopped after its durable GATE: paused at fault, or (no
        fault) running Nix after GATE_RELEASED."""
        restart(fault=fault, action="pause" if fault else None)
        commit(nonce, template)
        sync_and_evaluate()
        pid = int(controller_pid())
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        if fault:
            stopped_at(pid)
        return pid, bid

    def postgate_state(pid, bid, label):
        """What is durable and alive at the stop, before the kill."""
        recs = records(bid)
        ts = [x["type"] for x in recs]
        gate = last_payload(bid, "GATE")
        print(f"RESULT {label} records at the stop:", ts[ts.index("FINAL_CHECK"):])
        assert ts.count("GATE") == 1 and gate and "EVIDENCE" not in ts and "TERMINAL" not in ts and "PATH_B" not in ts, ts
        assert [x["payload"]["to"] for x in recs if x["type"] == "STATE"][-1] == "BUILDING", ts
        assert gate["pid"] > 0 and gate["bootId"] == boot_id() and gate["invocation"] == unit_invocation(), (gate, unit_invocation())
        inputs = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and "/inputs/" in x["payload"]["link"]]
        assert inputs, "no input root created"
        for x in inputs:
            assert hv.succeed(f"readlink {x['link']}").strip() == x["path"], x
        bi = [x["payload"] for x in recs if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"]
        assert len(bi) == 1, recs
        blink = bi[0]["link"]
        st, target = hv.execute(f"readlink {blink}")
        ev_files = hv.succeed(f"ls -A {STATE}/builds/{bid}/evidence 2>/dev/null || true").split()
        s = {"pid": pid, "invocation": unit_invocation(), "boot": boot_id(), "gate": gate, "records": recs,
             "inputs": inputs, "build_link": blink, "build_target": target.strip() if st == 0 else None,
             "build_created": "ROOT_CREATED" in [x["type"] for x in recs if x["payload"].get("link") == blink],
             "evidence_files": ev_files, "plan": plan_of(bid)}
        print(f"RESULT {label} at the stop:", json.dumps({k: s[k] for k in ("pid", "invocation", "boot", "gate", "build_link", "build_target", "build_created", "evidence_files")}))
        return s

    def postgate_recovered(bid, label, s, n_expected):
        """The kill, the ordinary startup recovery, and R3's pass conditions;
        then a second recovery changes nothing. Returns the record."""
        gpid = s["gate"]["pid"]
        kill_unit()
        killed_ms = int(hv.succeed("date +%s%3N").strip())
        assert hv.execute(f"test -e /proc/{gpid}")[0] != 0, f"the gated client {gpid} survived the kill"
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal").count("\n") == len(s["records"]), "written after the stop"
        restart()
        new_pid = int(controller_pid())
        r = show(bid)
        recs = records(bid)
        ts = [x["type"] for x in recs]
        added = recs[len(s["records"]):]
        print(f"RESULT {label} after recovery:", r["state"], r["outcome"], r["rootRelease"], r["settled"],
              [(x["kind"], x["state"]) for x in r["rootReports"]], [x["type"] for x in added])
        # Same boot, a new process and invocation of the unit.
        assert boot_id() == s["boot"] and new_pid != s["pid"] and unit_invocation() != s["invocation"]
        # The journal up to the stop is unchanged; recovery's records follow
        # it, in this boot, after the kill.
        assert recs[:len(s["records"])] == s["records"], "records before the kill changed"
        assert [x["type"] for x in added][:4] == ["PATH_B", "EVIDENCE", "TERMINAL", "STATE"], added
        rest = added[4:]
        assert [x["type"] for x in rest] in ([], ["RECOVERY"]), added
        if rest:
            assert rest[0]["payload"] == {"decision": "record-regenerated", "observed": "record.json differed from the journal's replay"}, rest
        for i, x in enumerate(added):
            assert x["seq"] == s["records"][-1]["seq"] + 1 + i and x["bootId"] == s["boot"] and x["at"] // 1_000_000 >= killed_ms, x
        # PATH_B: the recorded GATE invocation against the new one.
        pb = added[0]["payload"]
        print(f"RESULT {label} PATH_B:", json.dumps(pb))
        assert pb["recordedInvocation"] == s["gate"]["invocation"] and pb["invocation"] == pb["unitInvocation"] == unit_invocation(), pb
        assert pb["invocation"] != pb["recordedInvocation"] and pb["recordedBootId"] == pb["bootId"] == s["boot"], pb
        assert pb["b1"] and pb["b2"], pb
        # EVIDENCE: recovery's own snapshot, committed.
        ev_rec = added[1]["payload"]
        assert ev_rec["n"] == n_expected, (ev_rec, n_expected)
        evf = f"{STATE}/builds/{bid}/evidence/{ev_rec['n']}.json"
        assert hv.succeed(f"sha256sum {evf}").split()[0] == ev_rec["sha256"], ev_rec
        ev = json.loads(hv.succeed(f"cat {evf}"))
        g = s["gate"]
        assert ev["controllerRestartedBeforeEvidenceComplete"] is True and ev["client"]["t1"]["path"] == "B", ev["client"]
        assert ev["client"]["identity"] == {"pid": g["pid"], "startTicks": g["startTicks"], "bootId": g["bootId"]}, ev["client"]
        # TERMINAL{UNCERTAIN, controller-restart} over that evidence; STATE.
        t = added[2]["payload"]
        assert (t["state"], t["outcome"], t["evidence"]) == ("UNCERTAIN", "controller-restart", ev_rec["n"]), t
        assert added[3]["payload"] == {"from": "BUILDING", "to": "UNCERTAIN"}, added[3]
        assert r["state"] == "UNCERTAIN" and r["outcome"] == "controller-restart" and not r["resolved"], r
        assert "nothing was retried or removed" in r["note"], r["note"]
        # Never re-run: one GATE; no build client of the controller's user
        # after the kill, no daemon connection of one.
        assert ts.count("GATE") == 1 and ts.count("TERMINAL") == 1 and ts.count("EVIDENCE") == 1, ts
        assert ts.count("GATE_RELEASED") == [x["type"] for x in s["records"]].count("GATE_RELEASED"), ts
        assert not [e for e in execs(killed_ms) if nix_kind(e.get("argv", [])) == "realise"], execs(killed_ms)
        assert not [c for c in daemon_contacts(0, killed_ms) if c["kind"] == "realise"], daemon_contacts(0, killed_ms)
        # Roots kept: no release; the input roots still roots; the build
        # root's link as it was at the kill; rootRelease withheld.
        for typ in ("ROOTS_RELEASE_INTENT", "ROOTS_RELEASED", "ROOT_FAILED", "ROOT_MISSING", "ROOT_MISMATCH"):
            assert typ not in [x["type"] for x in added], (typ, added)
        assert r["rootRelease"] == "withheld" and r["settled"] is True, r
        rep = {x["link"]: x for x in r["rootReports"]}
        for x in s["inputs"]:
            assert rep[x["link"]]["state"] == "created", rep[x["link"]]
            assert hv.succeed(f"readlink {x['link']}").strip() == x["path"], x
            assert hv.execute(f"nix-store --delete {x['path']} 2>&1")[0] != 0, f"input {x['path']} not protected"
        st, target = hv.execute(f"readlink {s['build_link']}")
        assert (target.strip() if st == 0 else None) == s["build_target"], (s["build_link"], target)
        assert rep[s["build_link"]]["state"] == ("created" if s["build_created"] else "unresolved"), rep[s["build_link"]]
        if s["build_created"]:
            assert hv.execute(f"nix-store --delete {s['build_target']} 2>&1")[0] != 0, "build output not protected"
        # Admission blocked by this build; a new build is refused, nothing created.
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        dirs = hv.succeed(f"ls {STATE}/builds").split()
        st, out = strata("host build --wait")
        assert st == 1 and "refused-orphan-build" in out and bid in out, out
        assert hv.succeed(f"ls {STATE}/builds").split() == dirs
        # Idempotent: a second startup recovery adds nothing.
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        ev_before = hv.succeed(f"cd {STATE}/builds/{bid}/evidence && sha256sum *")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"
        assert hv.succeed(f"cd {STATE}/builds/{bid}/evidence && sha256sum *") == ev_before
        r2 = show(bid)
        assert (r2["state"], r2["outcome"], r2["rootRelease"], r2["rootReports"]) == (r["state"], r["outcome"], r["rootRelease"], r["rootReports"]), r2
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        return r

    def postgate_resolve(bid):
        """Cleanup (not part of R3/R4): an explicit resolution reopens admission."""
        hv.wait_until_fails("pgrep -f '[s]leep 47;'", timeout=90)
        controller_quiet()
        n0 = len(resolve_records(bid))
        out = ok(f"host resolve {bid}")
        print("RESULT resolve:", out.strip()[:200])
        assert [x["type"] for x in resolve_records(bid)[n0:]] == ["RESOLUTION"], resolve_records(bid)[n0:]
        hv.wait_until_succeeds(f"grep -q ROOTS_RELEASED {STATE}/builds/{bid}/journal", timeout=60)
        assert admission()["state"] == "open", admission()

    with subtest("S8-R3 (a): hard kill after the durable GATE, client held (Nix never started) → Path B; UNCERTAIN controller-restart; roots kept; admission blocked"):
        pid, bid = postgate("R3a", "r3a", fault="gate-after-record")
        s = postgate_state(pid, bid, "R3a")
        ts = [x["type"] for x in s["records"]]
        assert ts[-1] == "GATE" and "GATE_RELEASED" not in ts, ts
        held = hv.succeed(f"readlink /proc/{s['gate']['pid']}/exe").strip()
        assert held.endswith("/bin/strata-controller"), held  # the gate helper, not Nix
        assert s["build_target"] is None and not s["build_created"], s
        postgate_recovered(bid, "R3a", s, 1)
        b_unexecuted(s["plan"]["buildSet"])
        postgate_resolve(bid)

    with subtest("S8-R3 (b): hard kill mid-build (after GATE_RELEASED; the Nix client and the daemon's builder running) → Path B; UNCERTAIN controller-restart; roots kept; admission blocked"):
        pid, bid = postgate("R3b", "r3b", template="${flakeTemplateSlow}")
        hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal", timeout=120)
        try:
            # top's builder (dep builds first, in well under a second).
            hv.wait_until_succeeds("pgrep -f '[s]leep 47;'", timeout=60)
        except Exception:
            print("RESULT R3b no builder:", types(bid)[-6:], hv.succeed("ps -eo user,pid,ppid,args | grep -v ' ps ' | tail -40"),
                  hv.succeed("ls -lR /nix/var/log/nix/drvs | tail -20"))
            raise
        hv.succeed(f"kill -STOP {pid}")  # freeze the journal for the snapshot; the client keeps building
        s = postgate_state(pid, bid, "R3b")
        ts = [x["type"] for x in s["records"]]
        assert ts[ts.index("FINAL_CHECK") + 1:] == ["STATE", "ROOT_INTENT", "GATE", "GATE_RELEASED"], ts
        gpid = s["gate"]["pid"]
        client = hv.succeed(f"readlink /proc/{gpid}/exe").strip()
        argv = hv.succeed(f"tr '\\0' '\\n' < /proc/{gpid}/cmdline").split("\n")
        print("RESULT R3b live client:", gpid, client, argv[:3])
        # nix-store is a link to the nix binary: the exe is .../bin/nix.
        assert client.endswith("/bin/nix") and argv[0].rsplit("/", 1)[-1] == "nix-store" and nix_kind(argv) == "realise", (client, argv)
        assert gpid in daemon_accepted_pids(since_ms=at_ms(bid, "GATE")), "the client is not connected to the daemon"
        hv.succeed("pgrep -f '[s]leep 47;'")  # still building at the kill
        postgate_recovered(bid, "R3b", s, 1)
        postgate_resolve(bid)

    with subtest("S8-R3 (c): hard kill after the client's exit, the window and the build root, before the evidence file → Path B; UNCERTAIN controller-restart; build root kept"):
        pid, bid = postgate("R3c", "r3c", fault="exec-after-build-root")
        s = postgate_state(pid, bid, "R3c")
        ts = [x["type"] for x in s["records"]]
        assert "CLIENT_EXIT" in ts and "MONITOR" in ts and ts[-1] == "ROOT_CREATED", ts
        assert s["build_created"] and s["build_target"] and s["evidence_files"] == [], s
        postgate_recovered(bid, "R3c", s, 1)
        postgate_resolve(bid)

    with subtest("S8-R4: hard kill between the evidence file and EVIDENCE → the file ignored, byte-identical; recovery's evidence under another number; as R3"):
        pid, bid = postgate("R4", "r4", fault="exec-after-evidence-file")
        s = postgate_state(pid, bid, "R4")
        assert s["evidence_files"] == ["1.json"] and s["records"][-1]["type"] == "ROOT_CREATED", s
        stray = f"{STATE}/builds/{bid}/evidence/1.json"
        stray_sum = hv.succeed(f"sha256sum {stray}").split()[0]
        stray_stat = hv.succeed(f"stat -c '%s %Y %i' {stray}").strip()
        stray_ev = json.loads(hv.succeed(f"cat {stray}"))
        print("RESULT R4 stray evidence:", stray_sum, stray_stat, stray_ev["client"]["t1"])
        assert stray_ev["controllerRestartedBeforeEvidenceComplete"] is False, stray_ev
        r = postgate_recovered(bid, "R4", s, 2)
        assert hv.succeed(f"sha256sum {stray}").split()[0] == stray_sum and hv.succeed(f"stat -c '%s %Y %i' {stray}").strip() == stray_stat
        assert sorted(hv.succeed(f"ls -A {STATE}/builds/{bid}/evidence").split()) == ["1.json", "2.json"]
        assert [x["payload"]["n"] for x in records(bid) if x["type"] == "EVIDENCE"] == [2]
        # The stray file's live classification is never used.
        assert r["outcome"] == "controller-restart"
        postgate_resolve(bid)

    with subtest("S8-R3/R4 observer: no audit record lost"):
        assert audit_lost() == 0, hv.succeed("auditctl -s")
        hv.succeed("auditctl -D -k strata-pregate")
        assert hv.succeed("auditctl -l").strip() == "No rules", hv.succeed("auditctl -l")

    with subtest("killed after the outcome, before the root release: SUCCEEDED; startup recovery releases (Increment 19)"):
        restart(fault="exec-after-terminal")
        commit("t19")
        sync_and_evaluate()
        hv.succeed(f"auditctl -a always,exit -F arch=b64 -S execve -S connect -F uid={CTRL_UID} -k strata-pregate")
        main_pid = int(controller_pid())
        st, out = strata("host build")
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q TERMINAL {STATE}/builds/{bid}/journal", timeout=120)
        # Positive control of the S8-R2/G1 observer (the audit rule is still
        # in place): a real build's gate released after GATE; the observer
        # sees the gated process exec the Nix build client and that client
        # connect to the daemon, after FINAL_CHECK, attributed to the
        # controller (its child), and the daemon logged the same PID.
        gpid = [x for x in records(bid) if x["type"] == "GATE"][0]["payload"]["pid"]
        ctl = [c for c in daemon_contacts(main_pid, at_ms(bid, "FINAL_CHECK")) if c["pid"] == gpid]
        print("RESULT observer positive control:", [(c["kind"], c["controller"], c["accepted"], c["argv"][1:2]) for c in ctl])
        assert ctl and all(c["kind"] == "realise" and c["controller"] for c in ctl) and any(c["accepted"] for c in ctl), ctl
        assert gpid in daemon_accepted_pids(since_ms=at_ms(bid, "FINAL_CHECK")), gpid
        hv.succeed("auditctl -D -k strata-pregate")
        gx = [e for e in execs(at_ms(bid, "FINAL_CHECK")) if e["pid"] == gpid]
        assert len(gx) == 2 and gx[0]["exe"].endswith("/bin/strata-controller") and gx[1]["argv"][0].rsplit("/", 1)[-1] == "nix-store" \
            and nix_kind(gx[1]["argv"]) == "realise", gx
        # Q5 positive control: the approved build client, attributed
        # independently by the journal (GATE's PID), the audit (the gated
        # process's two execs, its connection) and the daemon's log; its
        # exec of Nix is the exact §5.5 command of this plan with the
        # verified client, at or after GATE (durable before the release);
        # its connection follows that exec; GATE_RELEASED, journaled after
        # the release, follows GATE. No other realisation by the
        # controller's user from FINAL_CHECK to TERMINAL.
        plan = plan_of(bid)
        client = plan["identity"]["nix"]["clientBinary"]
        blink = [x for x in records(bid) if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"][0]["payload"]["link"]
        # argv[0] is "nix-store" (gateMain); the executable is the client's.
        want = ["nix-store", "--realise", plan["identity"]["target"]["drvPath"] + "!out", "--add-root", blink,
                "--option", "substitute", "false", "--option", "builders", "", "--log-format", "internal-json"]
        assert gx[1]["argv"] == want and gx[1]["exe"] == client and gx[0]["ppid"] == main_pid, (gx, want)
        assert gx[1]["ts_ms"] >= at_ms(bid, "GATE"), ("the client exec'd Nix before GATE", gx[1]["ts_ms"], at_ms(bid, "GATE"))
        assert gx[0]["ts_ms"] <= at_ms(bid, "GATE"), ("the gate process started after GATE", gx[0]["ts_ms"])
        assert all(c["ts_ms"] >= gx[1]["ts_ms"] for c in ctl), (ctl, gx[1]["ts_ms"])
        ts = types(bid)
        assert ts.count("GATE") == 1 and ts.index("GATE") < ts.index("GATE_RELEASED"), ts
        others = [(e["pid"], e.get("argv")) for e in execs(at_ms(bid, "FINAL_CHECK"))
                  if e["pid"] != gpid and (e.get("argv") or [""])[0].rsplit("/", 1)[-1] == "nix-store" and build_capable(e.get("argv", []))]
        assert not others, ("another realisation by the controller's user", others)
        print("RESULT Q5 positive control: client", gpid, "exec at", gx[1]["ts_ms"], "GATE at", at_ms(bid, "GATE"),
              "connections at", [c["ts_ms"] for c in ctl], "argv exact; daemon logged it; no other realisation")
        restart()
        r = show(bid)
        rec = records(bid)
        ts = [x["type"] for x in rec]
        t = ts.index("TERMINAL")
        print("RESULT killed after TERMINAL:", r["state"], r["outcome"], r["rootRelease"], ts[t:])
        assert r["state"] == "SUCCEEDED" and r["outcome"] == "built" and r["rootRelease"] == "complete", r
        # The live executor writes STATE right after TERMINAL; it was killed
        # before: the release was startup recovery's, once.
        assert "STATE" not in ts[t + 1:], ts[t:]
        assert ts.count("ROOTS_RELEASE_INTENT") == 1 and ts.count("ROOTS_RELEASED") == 1, ts
        assert t < ts.index("ROOTS_RELEASE_INTENT") < ts.index("ROOTS_RELEASED"), ts
        assert roots(r, "input") and all(x["state"] == "released" for x in roots(r, "input")), r["rootReports"]
        for x in roots(r, "input"):
            hv.fail(f"test -e {x['link']}")
        assert [x["state"] for x in roots(r, "build")] == ["created"], r["rootReports"]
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

  ''
  + lib.optionalString production ''
    with subtest("production package: no fault injection compiled in"):
        exe = hv.succeed(f"readlink -f /proc/{controller_pid()}/exe").strip()
        print("RESULT controller executable:", exe)
        assert exe.startswith("${strataProd}/"), exe
        for b in (exe, "${strataProd}/bin/strata"):
            v = json.loads(hv.succeed(f"{b} version --json"))
            print("RESULT version:", b, v)
            assert v["faultInjection"] is False, v

    with subtest("production package: STRATA_FAULTPOINT has no effect (kill and pause actions)"):
        restart(fault="buildctl-after-final-check")
        sync_and_evaluate()
        pid = controller_pid()
        st, b4, out = build_wait()
        assert st == 0 and b4["state"] == "SUCCEEDED" and b4["outcome"] == "already-present", out
        assert controller_pid() == pid, "the controller was killed at a fault point"
        restart(fault="root-after-intent", action="pause")
        sync_and_evaluate()
        pid = controller_pid()
        st, b5, out = build_wait()
        assert st == 0 and b5["outcome"] == "already-present", out
        assert controller_pid() == pid and hv.succeed(f"grep ^State: /proc/{pid}/status").split()[1] != "T"
        print("RESULT fault points inert:", b4["id"], b5["id"])
        restart()

    with subtest("disabled: the daemon attestation alone serves no host-build route (production package)"):
        off.wait_for_unit("strata-controller.service")
        off.wait_until_succeeds("su operator -c 'strata host status' >/dev/null")
        st, out = off.execute("su operator -c 'strata host build' 2>&1")
        print("RESULT disabled CLI:", st, out.strip())
        assert st == 1 and out.strip() == "strata host build: host builds aren't enabled on this controller: the host-build API is off unless the host's NixOS configuration sets strata.gitops.hostBuild.enable (if it is set, the controller's startup recovery of host builds failed: see journalctl -u strata-controller). Nothing was started", out
        for method, path in [("POST", "builds"), ("GET", "builds"), ("GET", "builds/hb-20261202T120000Z-abcdef"),
                             ("POST", "builds/hb-20261202T120000Z-abcdef/resolve"), ("POST", "builds/hb-20261202T120000Z-abcdef/recover-root")]:
            code = off.succeed(f"curl -s -o /tmp/body -w '%{{http_code}}' -X {method} --unix-socket /run/strata/controller.sock http://c/api/v1/nodes/off/{path}").strip()
            body = off.succeed("cat /tmp/body")
            assert code == "404" and "not_found" not in body, (method, path, code, body)
        cfg = off.succeed("curl -s --unix-socket /run/strata/controller.sock http://c/api/v1/nodes/off/configuration")
        assert "buildAdmission" not in cfg and '"build"' not in cfg, cfg
        off.fail("test -e /var/lib/strata-controller/builds")
        assert json.loads(off.succeed("strata version --json"))["faultInjection"] is False

  ''
  + lib.optionalString boot ''
    # S8-BOOT1–BOOT4 (criteria: docs/architecture/host-build-s8-c-proposal.md
    # §1.4). The full controller (test package, faultinject) with the store's
    # writable layer on the VM disk. A hard stop: the controller is stopped
    # (SIGSTOP) at a named fault point, then QEMU is killed without a guest
    # shutdown (hv.crash()) and the VM booted again; what reached the
    # virtual disk survives, the guest's page cache doesn't. Not physical
    # power loss. A graceful reboot: hv.shutdown() (poweroff: every unit
    # stopped), then a boot. After every boot the controller's own startup
    # recovery (at boot, before its API is served) is what settles state.

    def boot_id():
        return hv.succeed("cat /proc/sys/kernel/random/boot_id").strip()

    def fixture_durable():
        """fsync the test's own git repositories (fixture, not Strata state:
        git doesn't fsync, and a hard stop would lose them). Done while the
        controller has no boundary write in flight."""
        hv.succeed("find /var/lib/git /srv/git -xdev \\( -type f -o -type d \\) -print0 | xargs -0 sync --")

    def sync_durable():
        """sync_and_evaluate, then fsync the controller's GitOps mirror and
        the evaluation service's cache. Workaround for defects found here,
        outside host builds: the mirror (repo.git, git) and the evaluator's
        Nix git cache (libgit2) are written without fsync, so after a hard
        stop a fetch ("object file … is empty") or an evaluation ("failed
        to parse loose object") fails from then on. Done before the
        scenario's boundary writes."""
        sync_and_evaluate()
        hv.succeed(f"find {STATE}/repo.git /var/cache/strata-controller-eval -xdev \\( -type f -o -type d \\) -print0 | xargs -0 sync --")

    def commit_durable(nonce):
        v = commit(nonce)
        fixture_durable()
        return v

    fixture_durable()

    def after_boot():
        """After a boot: the daemon and its attestation (as at the first
        boot), and the controller's API (served only after its startup
        recovery). Not multi-user.target: after a hard stop Incus (unrelated
        to host builds) can lose its unsynced TLS certificate and hold that
        target for its 600 s start timeout."""
        hv.wait_for_unit("sshd.service")
        hv.wait_for_unit("strata-controller.service")
        hv.succeed("systemctl start nix-daemon.service")
        hv.wait_until_succeeds("test -s /run/strata-nix-attest/config.json")
        hv.wait_until_succeeds("su operator -c 'strata host status' >/dev/null", timeout=180)

    def hard_stop():
        b = boot_id()
        hv.crash()
        hv.start()
        after_boot()
        assert boot_id() != b, "no new boot"

    def stopped(pid):
        hv.wait_until_succeeds(f"grep -q '^State:.*T' /proc/{pid}/status", timeout=180)

    def daemon_saw(pid):
        return hv.execute(f"journalctl -u nix-daemon.service --no-pager | grep -q 'accepted connection from pid {pid},'")[0] == 0

    def payload(bid, typ):
        found = None
        for r in records(bid):
            if r["type"] == typ:
                found = r["payload"]
        return found

    def counts(bid, *typs):
        ts = types(bid)
        return {x: ts.count(x) for x in typs}

    def new_uncertain(nonce):
        """An UNCERTAIN controller-restart build (a process kill after
        GATE_RELEASED, as in nixos-host-build), its roots kept."""
        restart(fault="gate-after-released-record")
        commit_durable(nonce)
        sync_durable()
        st, out = strata("host build")
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal", timeout=120)
        restart()
        u = show(bid)
        assert u["state"] == "UNCERTAIN" and u["outcome"] == "controller-restart", u
        protected(u)
        return bid

    def resolution_files(bid):
        return hv.succeed(f"ls -a {STATE}/builds/{bid}/resolution 2>/dev/null || true").split()

    def fresh_resolve(bid, n0):
        """A new resolve in this boot: observes T1–T5 afresh; RESOLUTION,
        then the roots released; admission reopens."""
        controller_quiet()
        files = resolution_files(bid)
        t0 = len(records(bid))
        out = ok(f"host resolve {bid}")
        print("RESULT resolve:", out.strip()[:300])
        rr = resolve_records(bid)[n0:]
        assert [r["type"] for r in rr] == ["RESOLUTION"], rr
        hv.wait_until_succeeds(f"grep -q ROOTS_RELEASED {STATE}/builds/{bid}/journal", timeout=60)
        new = [x["type"] for x in records(bid)[t0:]]
        assert new == ["RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], new
        res = rr[0]
        n = res["payload"]["n"]
        assert f"{n}.json" not in files, ("the new attempt's evidence reused a file", n, files)
        got = hv.succeed(f"sha256sum {STATE}/builds/{bid}/resolution/{n}.json").split()[0]
        assert got == res["payload"]["sha256"], (got, res["payload"])
        r = show(bid)
        assert r["state"] == "UNCERTAIN" and r["resolved"] and r["resolution"]["rootsReleased"], r
        assert admission()["state"] == "open", admission()
        return res

    with subtest("S8-BOOT2: hard stop after ROOTS_RELEASE_INTENT of a SUCCEEDED build's release → the full controller completes it at boot"):
        restart(fault="release-after-intent", action="stop")
        commit_durable("boot2")
        sync_durable()
        pid = controller_pid()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid2 = out.split()[1]
        stopped(pid)
        # The boundary: stopped right after the durable intent of this
        # build's own release (its input roots), after TERMINAL.
        ts = types(bid2)
        print("RESULT BOOT2 records at the stop:", ts[ts.index("FINAL_CHECK") + 1:])
        assert ts[-1] == "ROOTS_RELEASE_INTENT" and "ROOTS_RELEASED" not in ts, ts
        assert payload(bid2, "TERMINAL")["state"] == "SUCCEEDED" and ts.index("TERMINAL") < ts.index("ROOTS_RELEASE_INTENT"), ts
        named = payload(bid2, "ROOTS_RELEASE_INTENT")["links"]
        assert named and all("/gcroots/inputs/" in l for l in named), named
        for l in named:
            hv.succeed(f"test -L {l}")  # still roots: nothing released yet
        out2 = hv.succeed(f"readlink {STATE}/gcroots/builds/{bid2}").strip()
        # record.json at the stop: durable, written before the intent; it
        # doesn't show the release complete.
        record_file = f"{STATE}/builds/{bid2}/record.json"
        stale = json.loads(hv.succeed(f"cat {record_file}"))
        assert stale.get("rootRelease") != "complete", stale.get("rootRelease")
        old_boot = boot_id()
        nrec = len(records(bid2))
        hard_stop()
        r = show(bid2)
        ts = types(bid2)
        print("RESULT BOOT2 after boot:", r["state"], r["outcome"], r["rootRelease"], ts[ts.index("TERMINAL"):])
        # Exactly two records added, both by this boot's ordinary startup
        # recovery (no build, no new intent): hostroots Recover step 2
        # completes the pending release (ROOTS_RELEASED, step "release");
        # then buildctl Recover finds record.json differing from the
        # journal's replay and regenerates it (RECOVERY record-regenerated,
        # step "recovery"). The RECOVERY record is the record.json
        # regeneration, not the release; the release is ROOTS_RELEASED.
        added = records(bid2)[nrec:]
        print("RESULT BOOT2 records added at boot:", json.dumps([{k: x[k] for k in ("seq", "bootId", "type", "step", "attempt", "payload")} for x in added]))
        new_boot = boot_id()
        assert [(x["type"], x["step"]) for x in added] == [("ROOTS_RELEASED", "release"), ("RECOVERY", "recovery")], added
        assert all(x["bootId"] == new_boot != old_boot for x in added), (old_boot, new_boot, added)
        assert all(x["bootId"] == old_boot for x in records(bid2)[:nrec] if x["type"] in ("TERMINAL", "ROOTS_RELEASE_INTENT")), records(bid2)[:nrec]
        assert added[0]["seq"] + 1 == added[1]["seq"] and added[0]["seq"] == records(bid2)[nrec - 1]["seq"] + 1, added
        assert added[1]["attempt"] == 0 and added[1]["payload"] == {
            "decision": "record-regenerated", "observed": "record.json differed from the journal's replay",
        }, added[1]
        regenerated = json.loads(hv.succeed(f"cat {record_file}"))
        assert regenerated["rootRelease"] == "complete" and regenerated["state"] == "SUCCEEDED", regenerated
        assert regenerated["id"] == bid2 == r["id"], (regenerated.get("id"), r.get("id"))
        assert json.loads(hv.succeed(f"cat {STATE}/builds/{bid2}/registration.json"))["buildId"] == bid2
        # The same release completed once by startup recovery; the outcome
        # unchanged and distinct from the release.
        assert r["state"] == "SUCCEEDED" and r["outcome"] == "built" and r["rootRelease"] == "complete", r
        assert counts(bid2, "TERMINAL", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED") == {"TERMINAL": 1, "ROOTS_RELEASE_INTENT": 1, "ROOTS_RELEASED": 1}, ts
        assert ts.index("TERMINAL") < ts.index("ROOTS_RELEASE_INTENT") < ts.index("ROOTS_RELEASED"), ts
        assert sorted(payload(bid2, "ROOTS_RELEASED")["links"]) == sorted(named), payload(bid2, "ROOTS_RELEASED")
        for l in named:
            hv.fail(f"test -e {l}")
        assert all(x["state"] == "released" for x in roots(r, "input")), r["rootReports"]
        # Roots the intent didn't name are kept: the build root.
        assert [x["state"] for x in roots(r, "build")] == ["created"], r["rootReports"]
        assert hv.succeed(f"readlink {STATE}/gcroots/builds/{bid2}").strip() == out2 == r["outPath"]
        assert f"{STATE}/gcroots/builds/{bid2} -> {out2}" in hv.succeed(f"nix-store --query --roots {out2}")
        assert admission()["state"] == "open"
        before = types(bid2)
        restart()
        assert types(bid2) == before and show(bid2)["rootRelease"] == "complete", "a second recovery changed the build"

    with subtest("S8-BOOT1: hard stop after the durable GATE (Nix never started) → Path B at boot, UNCERTAIN; resolved in the new boot"):
        restart(fault="gate-after-record", action="stop")
        commit_durable("boot1")
        sync_durable()
        pid = controller_pid()
        st, out = strata("host build")
        bid = out.split()[1]
        stopped(pid)
        ts = types(bid)
        print("RESULT BOOT1 records at the stop:", ts[ts.index("FINAL_CHECK") + 1:])
        assert ts[-1] == "GATE" and "GATE_RELEASED" not in ts, ts
        gate = payload(bid, "GATE")
        gpid = gate["pid"]
        # Nix never started: the held client hasn't exec'd Nix and never
        # reached the daemon.
        gexe = hv.execute(f"readlink /proc/{gpid}/exe")[1].strip()
        print("RESULT BOOT1 held client:", gpid, gexe, "boot", gate["bootId"])
        assert gexe and not gexe.endswith(("/nix-store", "/nix")), gexe
        assert not daemon_saw(gpid), "premise: the held client reached the daemon"
        assert gate["bootId"] == boot_id()
        hard_stop()
        new_boot = boot_id()
        u = show(bid)
        ts = types(bid)
        pb = payload(bid, "PATH_B")
        print("RESULT BOOT1 after boot:", u["state"], u["outcome"], ts[ts.index("GATE"):])
        print("RESULT BOOT1 PATH_B:", json.dumps(pb))
        assert u["state"] == "UNCERTAIN" and u["outcome"] == "controller-restart", u
        assert ts[ts.index("GATE") + 1:ts.index("GATE") + 5] == ["PATH_B", "EVIDENCE", "TERMINAL", "STATE"], ts
        # B3/B4 established by the reboot; B5 by a fresh scan of this boot's
        # /proc (its counts), not by the boot ID change.
        assert pb["recordedBootId"] == gate["bootId"] != pb["bootId"] == new_boot, pb
        assert pb["b3"] and pb["b4"] and pb["b5"] == "clean" and pb["b5Listed"] > 0 and pb["b5Read"] > 0, pb
        # S8-R9 (V1): B1/B2 compare controller invocations (the recorded
        # one is not current; the current one is the unit's), not the boot.
        assert pb["b1"] and pb["b2"], pb
        assert pb["recordedInvocation"] == gate["invocation"] != pb["invocation"] == pb["unitInvocation"], (gate, pb)
        assert pb["established"] and pb["reasons"] == [], pb
        ev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/evidence/{payload(bid, 'EVIDENCE')['n']}.json"))
        assert ev["controllerRestartedBeforeEvidenceComplete"] and ev["client"]["t1"]["path"] == "B", ev["client"]
        assert ev["client"]["t1"]["pathB"]["b5"] == "clean", ev["client"]["t1"]
        # Never re-run; roots kept; admission blocked.
        assert ts.count("GATE") == 1 and "GATE_RELEASED" not in ts and "CLIENT_EXIT" not in ts, ts
        assert not daemon_saw(gpid)
        protected(u)
        for x in roots(u, "input"):
            hv.succeed(f"test -L {x['link']}")
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        st, out = strata("host build --wait")
        assert st == 1 and "refused-orphan-build" in out, out
        before = counts(bid, "GATE", "PATH_B", "EVIDENCE", "TERMINAL", "STATE")
        restart()
        assert counts(bid, "GATE", "PATH_B", "EVIDENCE", "TERMINAL", "STATE") == before, "a second recovery re-ran recovery"
        protected(show(bid))
        # S8-R9 (V1): the boot change resolved and released nothing: no
        # RESOLUTION, no ROOTS_RELEASE_INTENT/ROOTS_RELEASED before the
        # explicit resolve; admission still blocked by this build.
        ts = types(bid)
        assert not {"RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"} & set(ts), ts
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        # The explicit resolution, in the new boot.
        res = fresh_resolve(bid, len(resolve_records(bid)))
        print("RESULT BOOT1 resolution:", res["attempt"], res["payload"]["n"])
        assert types(bid).count("GATE") == 1

    with subtest("S8-BOOT3 (a): hard stop during the resolve window → no record of the attempt; roots kept; a new attempt resolves"):
        bid = new_uncertain("boot3a")
        busy_start()
        n0 = len(resolve_records(bid))
        a0 = accepted(bid)
        resolve_bg(bid, "b3a")
        wait_accepted(bid, a0)
        # In the window: a second resolve is busy; the daemon can't be idle
        # (hb-busy), so the window can't end established; nothing recorded.
        st, out = strata(f"host resolve {bid}")
        assert st == 1 and "busy" in out, out
        assert len(resolve_records(bid)) == n0
        files = resolution_files(bid)
        t_before = types(bid)
        print("RESULT BOOT3a before the stop:", n0, "attempts recorded; resolution files", files)
        hv.crash()
        hv.start()
        after_boot()
        ts = types(bid)
        print("RESULT BOOT3a after boot:", ts[len(t_before):])
        assert resolve_records(bid)[n0:] == [] and "RESOLUTION" not in ts, ts
        assert resolution_files(bid) == files, (files, resolution_files(bid))
        u = show(bid)
        protected(u)
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        res = fresh_resolve(bid, n0)
        # The interrupted attempt left no record: the new one is numbered
        # after the recorded ones.
        print("RESULT BOOT3a new attempt:", res["attempt"], "evidence", res["payload"]["n"])
        assert res["attempt"] == n0 + 1, (res["attempt"], n0)

    with subtest("S8-BOOT3 (b): graceful reboot during the resolve window → interrupted, nothing settled; a new attempt resolves"):
        bid = new_uncertain("boot3b")
        busy_start("--property=Before=strata-controller.service")
        n0 = len(resolve_records(bid))
        a0 = accepted(bid)
        resolve_bg(bid, "b3b")
        wait_accepted(bid, a0)
        st, out = strata(f"host resolve {bid}")
        assert st == 1 and "busy" in out, out
        assert len(resolve_records(bid)) == n0
        b = boot_id()
        hv.shutdown()
        hv.start()
        after_boot()
        assert boot_id() != b
        rr = resolve_records(bid)[n0:]
        print("RESULT BOOT3b after the graceful reboot:", [(r["type"], r["attempt"], r["payload"]) for r in rr])
        assert "RESOLUTION" not in types(bid), types(bid)
        # Either safe shutdown outcome: RESOLVE_INTERRUPTED journaled by the
        # controller's shutdown, or (cut short) no record at all.
        assert [r["type"] for r in rr] in (["RESOLVE_INTERRUPTED"], []), rr
        if rr:
            assert rr[0]["payload"]["reason"] == "controller-shutdown" and rr[0]["attempt"] == n0 + 1, rr
        u = show(bid)
        protected(u)
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        res = fresh_resolve(bid, n0 + len(rr))
        print("RESULT BOOT3b new attempt:", res["attempt"], "evidence", res["payload"]["n"])
        assert res["attempt"] == n0 + len(rr) + 1, (res["attempt"], n0, rr)

    def recover_root_bg(bid, name):
        # Absolute paths: a transient unit's PATH has neither su (a NixOS
        # wrapper) nor strata.
        cmd = f"/run/wrappers/bin/su operator -c '/run/current-system/sw/bin/strata host recover-root {bid}' > /tmp/{name}.out 2>&1"
        hv.succeed(f"systemd-run --collect --unit={name} /bin/sh -c {shlex.quote(cmd)}")

    def missing_build_root(bid):
        """The build root removed outside Strata; a restart records it
        missing (never recreated at startup)."""
        link = f"{STATE}/gcroots/builds/{bid}"
        hv.succeed(f"rm {link}")
        restart()
        assert any(x.get("observation") == "ROOT_MISSING" for x in show(bid)["rootReports"])
        hv.fail(f"test -e {link}")
        return link

    def after_intent(bid):
        """Records after the last recover-root intent."""
        rec = records(bid)
        i = max(k for k, r in enumerate(rec) if r["type"] == "RECOVERY" and r["payload"].get("decision") == "recover-root")
        return rec[i], [r["type"] for r in rec[i + 1:]]

    with subtest("S8-BOOT4 (a): hard stop after the recover-root intent → settled at boot (not recovered); no link"):
        out2 = show(bid2)["outPath"]
        link = missing_build_root(bid2)
        restart(fault="recover-root-after-intent", action="stop")
        pid = controller_pid()
        recover_root_bg(bid2, "rr-a")
        stopped(pid)
        intent, rest = after_intent(bid2)
        print("RESULT BOOT4a at the stop:", intent["payload"], rest)
        assert rest == [] and intent["payload"]["link"] == link, (intent, rest)
        hv.fail(f"test -e {link}")  # before registration
        hard_stop()
        intent2, rest = after_intent(bid2)
        print("RESULT BOOT4a after boot:", rest, [r["payload"] for r in records(bid2) if r["type"] in ("ROOT_RECOVERED", "ROOT_RECOVERY_REFUSED")][-1:])
        assert intent2["seq"] == intent["seq"] and rest[:1] == ["ROOT_RECOVERY_REFUSED"], rest
        assert "ROOT_RECOVERED" not in rest, rest
        hv.fail(f"test -e {link}")
        assert link not in hv.succeed(f"nix-store --query --roots {out2} 2>/dev/null || true"), "an unaccounted-for root"
        assert hv.succeed(f"find /nix/var/nix/gcroots/auto -lname {link} | wc -l").strip() == "0"
        r = show(bid2)
        assert r["state"] == "SUCCEEDED" and admission()["state"] == "open", r
        before = types(bid2)
        restart()
        assert after_intent(bid2)[1] == rest, "a second recovery settled the intent again"
        # The operator may retry: the live operation recreates and verifies it.
        out = ok(f"host recover-root {bid2}")
        assert "recreated and verified" in out, out
        assert f"{link} -> {out2}" in hv.succeed(f"nix-store --query --roots {out2}")
        assert after_intent(bid2)[1] == ["ROOT_RECOVERED"]

    with subtest("S8-BOOT4 (b): hard stop after link verification, before ROOT_RECOVERED → settled at boot (recovered); journal and link agree"):
        out2 = show(bid2)["outPath"]
        link = missing_build_root(bid2)
        restart(fault="recover-root-after-verify", action="stop")
        pid = controller_pid()
        recover_root_bg(bid2, "rr-b")
        stopped(pid)
        intent, rest = after_intent(bid2)
        print("RESULT BOOT4b at the stop:", intent["payload"], rest)
        # The boundary: registered and verified, nothing recorded after the
        # intent (ROOT_RECOVERED not durable).
        assert rest == [], rest
        assert hv.succeed(f"readlink {link}").strip() == out2
        assert f"{link} -> {out2}" in hv.succeed(f"nix-store --query --roots {out2}")
        hard_stop()
        intent2, rest = after_intent(bid2)
        settled = [r for r in records(bid2) if r["type"] in ("ROOT_RECOVERED", "ROOT_RECOVERY_REFUSED")][-1]
        print("RESULT BOOT4b after boot:", rest, settled["payload"])
        assert intent2["seq"] == intent["seq"] and rest[:1] == ["ROOT_RECOVERED"] and rest.count("ROOT_RECOVERED") == 1, rest
        assert settled["type"] == "ROOT_RECOVERED" and settled["payload"]["settledAtStartup"] is True, settled
        assert hv.succeed(f"readlink {link}").strip() == out2
        assert f"{link} -> {out2}" in hv.succeed(f"nix-store --query --roots {out2}")
        assert hv.succeed(f"find /nix/var/nix/gcroots/auto -lname {link} | wc -l").strip() == "1"
        r = show(bid2)
        assert [x["state"] for x in roots(r, "build")] == ["created"] and not [x for x in roots(r, "build") if x.get("observation")], r["rootReports"]
        restart()
        assert after_intent(bid2)[1] == rest, "a second recovery settled the intent again"
        out = ok(f"host recover-root {bid2}")
        assert "Nothing to do" in out, out

    with subtest("R-S4 boot: hard stop during DRYRUN's head.json update, before its rename → at boot DRYRUN adopted once, head.json current; FAILED interrupted-before-build"):
        restart(fault="journal-head-before-rename:DRYRUN", action="pause")
        commit_durable("rs4boot")
        sync_durable()
        pid = controller_pid()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        stopped(pid)
        ts = types(bid)
        hd = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/head.json"))["seq"]
        at_stop = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        print("RESULT RS4-boot at the stop: head", hd, "of", len(ts), ts[ts.index("ADMITTED"):])
        assert ts[-1] == "DRYRUN" and hd == len(ts) - 1, (ts, hd)
        hard_stop()
        u = show(bid)
        ts = types(bid)
        hd = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/head.json"))["seq"]
        print("RESULT RS4-boot after boot:", u["state"], u["outcome"], "head", hd, "of", len(ts), ts[ts.index("DRYRUN"):])
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal").startswith(at_stop), "a record before the stop was lost or rewritten"
        assert ts.count("DRYRUN") == 1 and hd == len(ts), (ts, hd)
        assert u["state"] == "FAILED" and u["outcome"] == "interrupted-before-build", u
        assert "GATE" not in ts, ts
        assert admission()["state"] == "open", admission()
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"

    # R-S slice 5b at a hard stop: DRYRUN's record fsync fails (fault
    # injection; the complete line written, never fsynced), and the
    # cleanup is stopped (a) after the forensic copy's fsync and close,
    # before the directory fsync, (b) after the truncation, before the
    # journal's fsync; then QEMU is killed and the VM booted (a new boot
    # ID). What survives is not fixed (the line, the truncation and the
    # copy's directory entry were never fsynced): the safety envelope is
    # asserted, not one outcome. Not physical power loss.
    import base64

    def rs5_boot(point):
        fp = f"journal-cleanup-{point}:DRYRUN"
        restart(fault=fp, action="pause")
        commit_durable(f"rs5boot-{point}")
        sync_durable()
        pid = controller_pid()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        stopped(pid)
        d = f"{STATE}/builds/{bid}"
        hd = json.loads(hv.succeed(f"cat {d}/head.json"))["seq"]
        at_stop = base64.b64decode(hv.succeed(f"base64 -w0 {d}/journal"))
        prefix = b"".join(l + b"\n" for l in at_stop.split(b"\n")[:hd])
        qs = hv.succeed(f"ls {d} | grep '^journal\\.append-' || true").split()
        print(f"RESULT RS5-boot-{point} at the stop: head {hd}; {len(at_stop) - len(prefix)} bytes after s0; copies", qs)
        assert len(qs) == 1, qs
        tail = at_stop[len(prefix):]
        assert b'"DRYRUN"' not in prefix, prefix
        if point == "after-truncate":
            assert tail == b"", tail
        else:
            assert tail.count(b"\n") == 1 and tail.endswith(b"\n") and b'"DRYRUN"' in tail, tail
        b0 = boot_id()
        hard_stop()
        assert boot_id() != b0
        after = base64.b64decode(hv.succeed(f"base64 -w0 {d}/journal"))
        u = show(bid)
        ts = types(bid)
        qs2 = hv.succeed(f"ls {d} | grep '^journal\\.append-' || true").split()
        torn = hv.succeed(f"ls {d} | grep -c '^journal\\.tail-' || true").strip()
        print(f"RESULT RS5-boot-{point} after boot:", u["state"], u["outcome"], "DRYRUN", ts.count("DRYRUN"), "copies", qs2, "torn tails", torn)
        # Envelope: every record before s0 kept, unchanged; the attempted
        # DRYRUN either adopted once (it survived complete), or quarantined
        # as a torn tail (partial), or absent; never twice, never corrupt.
        assert after.startswith(prefix), "a record before s0 was lost or rewritten"
        assert ts.count("DRYRUN") <= 1 and (ts.count("DRYRUN") == 0 or ts[hd] == "DRYRUN"), ts
        assert torn in ("0", "1") and not (torn == "1" and ts.count("DRYRUN") == 1), (torn, ts)
        assert records(bid)[hd + ts.count("DRYRUN")]["step"] == "recovery", ts[hd:]
        assert u["state"] == "FAILED" and u["outcome"] == "interrupted-before-build", u
        assert u["rootRelease"] == "complete" and not [x for x in u["rootReports"] if x["state"] == "created"], u
        for t in ("GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR", "EVIDENCE", "PATH_B", "NOOP"):
            assert t not in ts, (t, ts)
        assert ts.count("TERMINAL") == 1, ts
        # The copy: survived or not (its directory entry was not fsynced in
        # (a)), never more than the one, never used by recovery.
        assert set(qs2) <= set(qs), (qs, qs2)
        assert json.loads(hv.succeed(f"cat {d}/head.json"))["seq"] == len(ts)
        assert admission()["state"] == "open", admission()
        before = hv.succeed(f"cd {d} && find . -type f -print0 | sort -z | xargs -0 sha256sum")
        restart()
        assert hv.succeed(f"cd {d} && find . -type f -print0 | sort -z | xargs -0 sha256sum") == before, "a second startup wrote"

    with subtest("R-S5b boot (a): hard stop in the cleanup after the forensic copy's fsync and close, before the directory fsync → at boot: records before s0 kept; DRYRUN adopted once, torn-tail quarantined or absent; FAILED interrupted-before-build; copy inert"):
        rs5_boot("after-quarantine-close")

    with subtest("R-S5b boot (b): hard stop in the cleanup after the truncation, before the journal fsync → at boot: records before s0 kept; DRYRUN adopted once, torn-tail quarantined or absent; FAILED interrupted-before-build; copy inert"):
        rs5_boot("after-truncate")

    with subtest("S8-BOOT: nothing was activated; admission open"):
        assert hv.succeed("readlink /run/current-system").strip() == current
        assert hv.succeed("ls -l /nix/var/nix/profiles/ | sort").strip() == profiles
        assert admission()["state"] == "open"
  ''
  + lib.optionalString (!boot) ''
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
        # C-E6 (provisional, reachable states; not an acceptance credit):
        # b3 is a realized build, so condition 2 takes the committed-evidence
        # branch (EVIDENCE, no NOOP), which the record view classifies
        # SUCCEEDED before the recovery.
        ce6_pre = records(b3["id"])
        ce6_t = [x["type"] for x in ce6_pre]
        assert ce6_t.count("EVIDENCE") == 1 and "NOOP" not in ce6_t, (b3["id"], ce6_t)
        ce6_c = show(b3["id"])["classification"]
        assert ce6_c is not None and ce6_c["state"] == "SUCCEEDED", (b3["id"], ce6_c)
        out = ok(f"host recover-root {b3['id']}")
        print("RESULT recover-root:", out.strip())
        assert "recreated and verified" in out, out
        ce6_added = records(b3["id"])[len(ce6_pre):]
        print("RESULT C-E6 b3 records added by recover-root:", [(x["type"], x["step"]) for x in ce6_added])
        assert [(x["type"], x["step"]) for x in ce6_added] == [("RECOVERY", "recover-root"), ("ROOT_RECOVERED", "recover-root")], (b3["id"], ce6_added)
        assert ce6_added[0]["payload"]["decision"] == "recover-root" and ce6_added[1]["payload"]["link"] == link, (b3["id"], ce6_added)
        assert f"{link} -> {b3['outPath']}" in hv.succeed(f"nix-store --query --roots {b3['outPath']}")
        out = ok(f"host recover-root {b3['id']}")
        assert "Nothing to do" in out, out
        assert show(b3["id"])["outcome"] == "built"
        assert "ROOT_RECOVERY_REFUSED" not in types(b3["id"]), types(b3["id"])

    def ce6_refused(bid, expect):
        """C-E6 (provisional, reachable states; not an acceptance credit): a
        recover-root of a realized build whose committed evidence classifies
        expect (not SUCCEEDED) is refused at condition 2, journaled once as
        ROOT_RECOVERY_REFUSED; roots, links, admission and the classification
        unchanged."""
        r0, recs0, a0 = show(bid), records(bid), admission()
        blink = f"{STATE}/gcroots/builds/{bid}"
        link0 = hv.execute(f"readlink {blink}")
        assert r0["classification"] is not None and (r0["classification"]["state"], r0["classification"]["outcome"]) == expect, (bid, r0["classification"], expect)
        st, out = strata(f"host recover-root {bid}")
        print(f"RESULT C-E6 {bid} recover-root:", st, out.strip())
        assert st == 1 and "not-eligible" in out and f"2: the build is {expect[0]} {expect[1]}, not SUCCEEDED" in out, (bid, st, out)
        added = records(bid)[len(recs0):]
        assert records(bid)[:len(recs0)] == recs0, (bid, "records before the attempt changed")
        assert [(x["type"], x["step"]) for x in added] == [("ROOT_RECOVERY_REFUSED", "recover-root")], (bid, added)
        assert added[0]["payload"]["condition"].startswith("2: the build is "), (bid, added[0]["payload"])
        r1, a1 = show(bid), admission()
        assert r1["rootReports"] == r0["rootReports"] and r1["rootRelease"] == r0["rootRelease"], (bid, r0["rootReports"], r1["rootReports"])
        assert hv.execute(f"readlink {blink}") == link0, (bid, link0)
        assert (a1["state"], a1.get("blockingBuild")) == (a0["state"], a0.get("blockingBuild")), (bid, a0, a1)
        assert r1["classification"] == r0["classification"] and r1["classification"]["state"] != "SUCCEEDED", (bid, r1["classification"])
        assert (r1["state"], r1["outcome"]) == (r0["state"], r0["outcome"]), (bid, r1["state"], r1["outcome"])
        return added[0]

  ''
  + lib.optionalString (!production && !boot) ''
    # ---- S8-R12: recover-root interrupted (same boot) ----
    #
    # After "retention and recover-root" (b3 and b4 among the retained
    # SUCCEEDED builds). A real `strata host recover-root` stopped (SIGSTOP) at
    # recover-root-after-intent or recover-root-after-verify, the whole unit
    # SIGKILLed, its automatic restart cancelled, then started normally:
    # startup recovery (step 4b) settles the intent by V. Each case ends
    # with the build root created and verified (R5 onwards unchanged).

    def r12_accounted(label):
        """Every link under the controller's GC-root directory, and every
        root `nix-store --gc --print-roots` reports whose link is there,
        is a root its build's journal reports created (not released,
        failed or unresolved), to the same store path."""
        created, seen = {}, {}
        for b in hv.succeed(f"ls {STATE}/builds").split():
            for r in show(b)["rootReports"]:
                seen.setdefault(r["link"], []).append((b, r["kind"], r["state"], r.get("observation")))
                if r["state"] == "created":
                    created[r["link"]] = r["path"]
        links = sorted(hv.succeed(f"find {STATE}/gcroots -type l").split())
        gc = {l: p for l, p in r12_roots(hv.succeed("nix-store --gc --print-roots")) if l.startswith(f"{STATE}/gcroots/")}
        bad = []
        for l in links:
            if l not in created:
                bad.append(("link", l, seen.get(l)))
            elif hv.succeed(f"readlink {l}").strip() != created[l]:
                bad.append(("link target", l, created[l]))
            elif l not in gc:
                bad.append(("link without its GC root", l, created[l]))
        for l, p in gc.items():
            if l not in links:
                bad.append(("GC root without its link", l, p))
            elif created.get(l) != p:
                bad.append(("GC root", l, p, seen.get(l)))
        print(f"RESULT R12 accounted {label}: {len(links)} links, {len(gc)} GC roots under gcroots/, "
              f"{len(created)} created roots in {len(set(b for v in seen.values() for b, *_ in v))} builds; unaccounted: {bad}")
        assert not bad, bad
        return links, gc

    def r12_roots(text):
        """(link, store path) of `nix-store --gc --print-roots` or
        `--query --roots` lines (the link quoted or not)."""
        out = []
        for line in text.splitlines():
            if " -> " in line:
                l, p = line.split(" -> ", 1)
                out.append((l.strip().strip('"'), p.strip()))
        return out

    def r12_auto_entries(link):
        return int(hv.succeed(f"find /nix/var/nix/gcroots/auto -lname {link} | wc -l").strip())

    def r12_rooted(link, out):
        return (link, out) in r12_roots(hv.succeed(f"nix-store --query --roots {out}"))

    def r12_after_intent(bid):
        rec = records(bid)
        idx = [k for k, r in enumerate(rec) if r["type"] == "RECOVERY" and r["payload"].get("decision") == "recover-root"]
        return rec[idx[-1]], rec[idx[-1] + 1:], len(idx)

    def r12_client(bid, name):
        """The operator's request from a transient unit (absolute paths: its
        PATH has neither su nor strata); exit status and completion time."""
        cmd = (f"/run/wrappers/bin/su operator -c '/run/current-system/sw/bin/strata host recover-root {bid}' > /tmp/{name}.out 2>&1;"
               f" echo $? > /tmp/{name}.rc; ${pkgs.coreutils}/bin/date +%s%N > /tmp/{name}.t")
        hv.succeed(f"systemd-run --collect --unit={name} /bin/sh -c {shlex.quote(cmd)}")

    def r12_client_done(name, timeout=120):
        hv.wait_until_succeeds(f"test -s /tmp/{name}.t", timeout=timeout)
        return int(hv.succeed(f"cat /tmp/{name}.rc").strip()), hv.succeed(f"cat /tmp/{name}.out"), int(hv.succeed(f"cat /tmp/{name}.t").strip())

    def r12_missing(b):
        """The build root removed outside Strata; a restart records it
        missing (never recreated at startup)."""
        link, out = f"{STATE}/gcroots/builds/{b['id']}", b["outPath"]
        r = show(b["id"])
        assert r["state"] == "SUCCEEDED" and [x["state"] for x in roots(r) if x["link"] == link] == ["created"], r["rootReports"]
        hv.succeed(f"rm {link}")
        restart()
        assert [x.get("observation") for x in show(b["id"])["rootReports"] if x["link"] == link] == ["ROOT_MISSING"]
        hv.fail(f"test -e {link}")
        assert not r12_rooted(link, out)
        return link, out

    def r12_kill_at(b, fault, name):
        """recover-root of b stopped at fault, the unit SIGKILLed; returns
        the records before it, the intent and what follows it."""
        bid = b["id"]
        restart(fault=fault, action="stop")
        others = r11_others(bid)
        before = records(bid)
        pid = controller_pid()
        rs = r10_restarts()
        r12_client(bid, name)
        hv.wait_until_succeeds(f"grep -Eq '^State:[[:space:]]+T' /proc/{pid}/status", timeout=120)
        intent, rest, k = r12_after_intent(bid)
        assert records(bid)[:len(before)] == before and intent["seq"] > before[-1]["seq"], "no new intent at the stop"
        hv.succeed(f"systemctl kill --signal=KILL {UNIT}")
        r10_killed(rs)
        t_kill = int(hv.succeed("date +%s%N"))
        rc, out, _ = r12_client_done(name)
        killed = records(bid)
        print(f"RESULT {name} at the kill: intent {intent['payload']}, after it {[x['type'] for x in rest]}; client rc={rc}: {out.strip()[:200]}")
        assert rc != 0 and "recreated and verified" not in out and "Nothing to do" not in out, (rc, out)
        assert r11_others(bid) == others, "another build's journal changed"
        return others, before, killed, intent, rest, k, t_kill

    with subtest("S8-R12 (V-12a): hard kill after the recover-root intent, before the registration → settled once at restart (not recovered); nothing unaccounted; a retry recovers, reported only after ROOT_RECOVERED"):
        b = b3
        bid = b["id"]
        link, out = r12_missing(b)
        others, before, killed, intent, rest, k, t_kill = r12_kill_at(b, "recover-root-after-intent", "r12a")
        assert rest == [] and intent["payload"]["link"] == link and intent["payload"]["path"] == out, (intent, rest)
        hv.fail(f"test -e {link}")
        assert not r12_rooted(link, out)
        restart()
        done = records(bid)
        added = done[len(killed):]
        settle = [x for x in added if x["type"] in ("ROOT_RECOVERED", "ROOT_RECOVERY_REFUSED")]
        print("RESULT R12a after the restart:", [(x["type"], x["payload"]) for x in added])
        assert done[:len(killed)] == killed
        assert [x["type"] for x in settle] == ["ROOT_RECOVERY_REFUSED"] and settle[0] == added[0], added
        assert settle[0]["payload"]["condition"].startswith("interrupted") and settle[0]["at"] > t_kill, settle
        assert r12_after_intent(bid)[2] == k, "another intent"
        hv.fail(f"test -e {link}")
        assert not r12_rooted(link, out)
        r = show(bid)
        assert r["state"] == "SUCCEEDED", r
        print("RESULT R12a admission (recorded, not an R12 condition):", admission())
        r12_accounted("R12a after the restart")
        assert r11_others(bid) == others, "another build's journal changed"
        sha = r11_journal_sha(bid)
        restart()
        assert r11_journal_sha(bid) == sha, ("the second restart changed the journal", types(bid)[len(killed):])
        assert r11_others(bid) == others, "another build's journal changed"
        hv.fail(f"test -e {link}")
        # The operator's retry, paused after its verification: no reply
        # before ROOT_RECOVERED is journaled.
        restart(fault="recover-root-after-verify", action="pause")
        pid = controller_pid()
        n1 = len(records(bid))
        r12_client(bid, "r12a-retry")
        hv.wait_until_succeeds(f"grep -Eq '^State:[[:space:]]+T' /proc/{pid}/status", timeout=120)
        intent2, rest2, k2 = r12_after_intent(bid)
        time.sleep(3)
        assert hv.execute("test -s /tmp/r12a-retry.rc")[0] != 0, "the client got a reply before ROOT_RECOVERED"
        assert k2 == k + 1 and intent2["seq"] >= n1 and rest2 == [], (k2, rest2)
        assert hv.succeed(f"readlink {link}").strip() == out and r12_rooted(link, out)
        hv.succeed(f"kill -CONT {pid}")
        rc, cout, t_reply = r12_client_done("r12a-retry")
        rec = [x for x in records(bid)[n1:] if x["type"] == "ROOT_RECOVERED"]
        print(f"RESULT R12a retry: rc={rc} {cout.strip()[:160]}; after its intent {[x['type'] for x in r12_after_intent(bid)[1]]}")
        assert rc == 0 and "recreated and verified" in cout, (rc, cout)
        assert len(rec) == 1 and rec[0]["at"] < t_reply and "settledAtStartup" not in rec[0]["payload"], (rec, t_reply)
        restart()
        assert r12_rooted(link, out) and r12_auto_entries(link) == 1
        assert [x["state"] for x in roots(show(bid)) if x["link"] == link] == ["created"]
        r12_accounted("R12a after the retry")

    with subtest("S8-R12 (V-12b): hard kill after the link's verification, before ROOT_RECOVERED → settled once at restart (recovered at startup); nothing unaccounted; nothing to do afterwards"):
        b = b4  # the retained no-op (output root); b2's root was released by retention
        bid = b["id"]
        link, out = r12_missing(b)
        others, before, killed, intent, rest, k, t_kill = r12_kill_at(b, "recover-root-after-verify", "r12b")
        assert rest == [] and intent["payload"]["link"] == link and intent["payload"]["path"] == out, (intent, rest)
        assert hv.succeed(f"readlink {link}").strip() == out
        assert r12_rooted(link, out) and r12_auto_entries(link) == 1
        restart()
        done = records(bid)
        added = done[len(killed):]
        settle = [x for x in added if x["type"] in ("ROOT_RECOVERED", "ROOT_RECOVERY_REFUSED")]
        print("RESULT R12b after the restart:", [(x["type"], x["payload"]) for x in added])
        assert done[:len(killed)] == killed
        assert [x["type"] for x in settle] == ["ROOT_RECOVERED"] and settle[0] == added[0], added
        p = settle[0]["payload"]
        assert p.get("settledAtStartup") is True and p["link"] == link and p["path"] == out and p["uid"] == intent["payload"]["uid"], p
        assert settle[0]["at"] > t_kill, settle
        assert r12_after_intent(bid)[2] == k, "another intent"
        assert hv.succeed(f"readlink {link}").strip() == out and r12_rooted(link, out) and r12_auto_entries(link) == 1
        r = show(bid)
        assert r["state"] == "SUCCEEDED", r
        assert [(x["state"], x.get("observation")) for x in roots(r) if x["link"] == link] == [("created", None)], r["rootReports"]
        print("RESULT R12b admission (recorded, not an R12 condition):", admission())
        r12_accounted("R12b after the restart")
        assert r11_others(bid) == others, "another build's journal changed"
        sha = r11_journal_sha(bid)
        restart()
        assert r11_journal_sha(bid) == sha, ("the second restart changed the journal", types(bid)[len(killed):])
        assert r11_others(bid) == others, "another build's journal changed"
        cout = ok(f"host recover-root {bid}")
        print("RESULT R12b later request:", cout.strip()[:160])
        assert "Nothing to do" in cout, cout
        assert r11_journal_sha(bid) == sha, "the later request changed the journal"
        assert r12_rooted(link, out) and r12_auto_entries(link) == 1
        r12_accounted("R12b after the later request")

    # ---- S8-R5: committed EVIDENCE without TERMINAL ----
    #
    # After "retention and recover-root": its SUCCEEDED builds stay the
    # three most recent (buildctl.Retain) there.
    #
    # Criterion: S8/C criteria §1.2 S8-R5 ("Classify of that evidence, equal
    # to the live result"; V: "kill at exec-after-evidence, restart,
    # compare"). Per outcome: an uninterrupted twin build gives the live
    # result; then a build of the same kind is paused at exec-after-evidence
    # (EVIDENCE durable, no TERMINAL), the whole unit SIGKILLed and started
    # normally (same boot): startup recovery classifies the committed
    # evidence. Two outcomes (SUCCEEDED built, FAILED build-failed), so a
    # recovery that ignores the evidence can't pass both.
    def ce1_assert(bid, r, recs, expect):
        """C-E1: for a live outcome, TERMINAL{state, outcome} = Classify of the
        committed evidence/<n>.json (the record view's classification: the
        file read with its committed sha256, decoded and classified by the
        production code) = expect."""
        evs = [x for x in recs if x["type"] == "EVIDENCE"]
        assert len(evs) == 1, (bid, "EVIDENCE records", [x["type"] for x in recs])
        e = evs[0]["payload"]
        evf = f"{STATE}/builds/{bid}/evidence/{e['n']}.json"
        assert hv.execute(f"test -f {evf}")[0] == 0, (bid, "no evidence file", evf)
        sha = hv.succeed(f"sha256sum {evf}").split()[0]
        assert sha == e["sha256"], (bid, "evidence file sha256", sha, "committed", e["sha256"])
        terms = [x for x in recs if x["type"] == "TERMINAL"]
        assert len(terms) == 1, (bid, "TERMINAL records", [x["payload"] for x in terms])
        t = terms[0]
        assert t["step"] == "realization" and t["payload"]["evidence"] == e["n"], (bid, "TERMINAL", t, "EVIDENCE", e)
        c = r["classification"]
        assert c is not None, (bid, "record view classification is null", r.get("evidence"))
        assert r["evidence"]["n"] == e["n"] and r["evidence"]["sha256"] == e["sha256"], (bid, r["evidence"], e)
        got_t, got_c = (t["payload"]["state"], t["payload"]["outcome"]), (c["state"], c["outcome"])
        assert got_c == got_t, (bid, "Classify(evidence)", got_c, "TERMINAL", got_t)
        assert got_t == tuple(expect), (bid, "TERMINAL", got_t, "Classify(evidence)", got_c, "expected", tuple(expect))
        print(f"RESULT C-E1 {bid}:", json.dumps({"evidence": e, "terminal": t["payload"], "classification": c}))

    def r5_live(nonce, template, expect):
        restart()
        commit(nonce, template)
        sync_and_evaluate()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        wait_terminal(bid)
        hv.wait_until_succeeds(f"su operator -c 'strata host show {bid} --json' | jq -e .settled", timeout=60)
        r = show(bid)
        t = [x for x in records(bid) if x["type"] == "TERMINAL"]
        assert len(t) == 1 and t[0]["step"] == "realization", t
        print(f"RESULT R5 live {nonce}:", r["state"], r["outcome"], r["classification"], t[0]["payload"])
        ce1_assert(bid, r, records(bid), expect)
        return r, t[0]["payload"]

    def r5_case(label, nonce, template, live_r, live_t, expect):
        pid, bid = postgate(label, nonce, fault="exec-after-evidence", template=template)
        recs = records(bid)
        ts = [x["type"] for x in recs]
        print(f"RESULT {label} records at the stop:", ts[ts.index("FINAL_CHECK"):])
        assert ts[-1] == "EVIDENCE" and ts.count("EVIDENCE") == 1, ts
        for typ in ("TERMINAL", "PATH_B", "RECOVERY"):
            assert typ not in ts, (typ, ts)
        assert "CLIENT_EXIT" in ts and ts.count("GATE") == 1, ts
        n = recs[-1]["payload"]["n"]
        evf = f"{STATE}/builds/{bid}/evidence/{n}.json"
        assert hv.succeed(f"sha256sum {evf}").split()[0] == recs[-1]["payload"]["sha256"], "EVIDENCE does not commit its file"
        ev = json.loads(hv.succeed(f"cat {evf}"))
        # The live path's snapshot: no restart flag, Path A.
        assert ev["controllerRestartedBeforeEvidenceComplete"] is False and ev["client"]["t1"]["path"] == "A", ev["client"]
        files = hv.succeed(f"cd {STATE}/builds/{bid}/evidence && sha256sum *")
        boot0, inv0 = boot_id(), unit_invocation()
        print(f"RESULT {label} committed evidence:", n, recs[-1]["payload"]["sha256"],
              {"exit": ev["client"]["t1"].get("exit"), "monitor": ev["monitor"]["status"], "valid": ev["output"]["valid"]})
        kill_unit()
        killed_ms = int(hv.succeed("date +%s%3N").strip())
        restart()
        assert boot_id() == boot0 and unit_invocation() != inv0
        r = show(bid)
        recs2 = records(bid)
        added = recs2[len(recs):]
        print(f"RESULT {label} after recovery:", r["state"], r["outcome"], r["classification"], r["rootRelease"], r["settled"],
              [x["type"] for x in added])
        assert recs2[:len(recs)] == recs, "records before the kill changed"
        for i, x in enumerate(added):
            assert x["seq"] == recs[-1]["seq"] + 1 + i and x["bootId"] == boot0 and x["at"] // 1_000_000 >= killed_ms, x
        # Recovery classified the committed evidence: TERMINAL over n, then
        # STATE; no Path B, no new evidence, the files unchanged.
        at = [x["type"] for x in added]
        assert at[:2] == ["TERMINAL", "STATE"], at
        for typ in ("PATH_B", "EVIDENCE", "GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR"):
            assert typ not in at, (typ, at)
        assert hv.succeed(f"cd {STATE}/builds/{bid}/evidence && sha256sum *") == files, "evidence files changed"
        t = added[0]["payload"]
        assert t["evidence"] == n and t["classifierVersion"] == live_t["classifierVersion"], (t, live_t)
        assert added[1]["payload"] == {"from": "BUILDING", "to": t["state"]}, added[1]
        # = Classify of that evidence: the record view classifies the
        # committed file itself (§13.2), independently of the journal.
        c = r["classification"]
        assert r["evidence"]["n"] == n and (t["state"], t["outcome"]) == (c["state"], c["outcome"]), (t, c, r["evidence"])
        assert (r["state"], r["outcome"]) == (t["state"], t["outcome"]), r
        # = the live result (the uninterrupted twin's TERMINAL and row).
        assert (t["state"], t["outcome"]) == (live_t["state"], live_t["outcome"]) == expect, (t, live_t, expect)
        assert c["row"] == live_r["classification"]["row"], (c, live_r["classification"])
        # The outcome's own root release followed TERMINAL (R6's subject).
        assert r["settled"] and r["rootRelease"] == "complete", r
        ts2 = [x["type"] for x in recs2]
        assert ts2.index("TERMINAL") < ts2.index("ROOTS_RELEASE_INTENT") < ts2.index("ROOTS_RELEASED"), ts2
        assert admission()["state"] == "open", admission()
        # Idempotent: a second startup recovery adds nothing.
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"
        r2 = show(bid)
        assert (r2["state"], r2["outcome"], r2["classification"], r2["rootRelease"]) == (r["state"], r["outcome"], c, r["rootRelease"]), r2
        return ev

    with subtest("S8-R5 (a): hard kill after the committed EVIDENCE, before TERMINAL (SUCCEEDED live result) → TERMINAL = Classify of that evidence = the live result"):
        live_r, live_t = r5_live("r5a-live", "${flakeTemplate}", ("SUCCEEDED", "built"))
        ev = r5_case("R5a", "r5a", "${flakeTemplate}", live_r, live_t, ("SUCCEEDED", "built"))
        assert ev["client"]["t1"]["exit"]["code"] == 0 and ev["monitor"]["status"] == "complete" and ev["output"]["valid"] is True, ev

    with subtest("S8-R5 (b): hard kill after the committed EVIDENCE, before TERMINAL (FAILED live result) → TERMINAL = Classify of that evidence = the live result"):
        live_r, live_t = r5_live("r5b-live", "${flakeTemplateFail}", ("FAILED", "build-failed"))
        ev = r5_case("R5b", "r5b", "${flakeTemplateFail}", live_r, live_t, ("FAILED", "build-failed"))
        assert ev["client"]["t1"]["exit"]["code"] not in (0, None) and ev["output"]["valid"] is False, ev

    with subtest("C-E6 (provisional, reachable states): recover-root of the live FAILED build (R5b's twin) → not-eligible at condition 2; nothing else changed"):
        ce6_refused(live_r["id"], ("FAILED", "build-failed"))

    # ---- S8-R6: TERMINAL present → unchanged; root release a separate stage ----
    #
    # Criterion: S8/C criteria §1.2 S8-R6 (§2 "restart after TERMINAL →
    # unchanged"; §11.4 ordering and release; §12.5 rootRelease/settled).
    # Restart = a hard kill of the whole unit, then a normal start, same boot
    # (§1.2). Per case the build is paused (exact) at one boundary after its
    # TERMINAL, the unit SIGKILLed, and started normally: the journal up to
    # the stop is unchanged (one TERMINAL, never rewritten or re-derived);
    # the release is completed by startup recovery as its own stage, and the
    # links it names are really gone (filesystem and Nix's root scan), the
    # build root of a SUCCEEDED build kept and still a root; UNCERTAIN keeps
    # every root (withheld). A further restart changes nothing.
    def qroots(path):
        """Links Nix's root scan reports for path (`<link> -> <path>`)."""
        out = hv.succeed(f"nix-store --query --roots {path}")
        return {l.split(" -> ")[0] for l in out.splitlines() if " -> " in l}

    def present(link):
        return hv.execute(f"test -L {link}")[0] == 0

    def r6_links(bid, recs):
        inputs = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and "/inputs/" in x["payload"]["link"]]
        bi = [x["payload"] for x in recs if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"]
        assert inputs and len(bi) == 1, recs
        blink = bi[0]["link"]
        bcreated = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and x["payload"]["link"] == blink]
        return inputs, blink, (bcreated[0]["path"] if bcreated else None)

    def r6_snapshot(bid, label):
        """What is durable at the stop: records, evidence files, and each
        root's link and Nix root status."""
        recs = records(bid)
        ts = [x["type"] for x in recs]
        inputs, blink, bpath = r6_links(bid, recs)
        fs = {x["link"]: (present(x["link"]), x["link"] in qroots(x["path"])) for x in inputs}
        if bpath:
            fs[blink] = (present(blink), blink in qroots(bpath))
        s = {"records": recs, "inputs": inputs, "build_link": blink, "build_path": bpath, "fs": fs,
             "boot": boot_id(), "invocation": unit_invocation(),
             "evidence": hv.succeed(f"cd {STATE}/builds/{bid}/evidence && sha256sum *"),
             "dir": hv.execute(f"test -d {STATE}/gcroots/inputs/{bid}")[0] == 0}
        print(f"RESULT {label} at the stop:", ts[ts.index("TERMINAL") - 1:] if "TERMINAL" in ts else ts[-3:],
              json.dumps({"fs": fs, "inputsDir": s["dir"], "buildLink": blink, "buildPath": bpath}))
        assert ts.count("TERMINAL") == 1, ts
        # §11.4 N45: a durable ROOTS_RELEASED never precedes the removal of
        # a link it names.
        for x in recs:
            if x["type"] == "ROOTS_RELEASED":
                left = [l for l in x["payload"]["links"] if present(l)]
                assert not left, f"ROOTS_RELEASED durable while {left} still exist"
        return s

    def r6_recovered(bid, label, s, expect_added):
        """The kill, the normal start's recovery, R6's conditions, and a
        second restart. Returns show's record."""
        terminal = [x for x in s["records"] if x["type"] == "TERMINAL"][0]
        kill_unit()
        killed_ms = int(hv.succeed("date +%s%3N").strip())
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal").count("\n") == len(s["records"]), "written after the stop"
        restart()
        assert boot_id() == s["boot"] and unit_invocation() != s["invocation"]
        r = show(bid)
        recs = records(bid)
        ts = [x["type"] for x in recs]
        added = recs[len(s["records"]):]
        at = [x["type"] for x in added]
        print(f"RESULT {label} after recovery:", r["state"], r["outcome"], r["rootRelease"], r["settled"], at,
              [(x["kind"], x["state"]) for x in r["rootReports"]])
        # TERMINAL present → unchanged: the journal up to the stop is
        # unchanged; recovery's records follow it, in this boot, after the
        # kill; nothing re-classifies, re-runs or re-registers.
        assert recs[:len(s["records"])] == s["records"], "records before the kill changed"
        core = at[:-1] if at and at[-1] == "RECOVERY" else at
        assert core == expect_added, (at, expect_added)
        if core != at:
            assert added[-1]["payload"] == {"decision": "record-regenerated", "observed": "record.json differed from the journal's replay"}, added
        for i, x in enumerate(added):
            assert x["seq"] == s["records"][-1]["seq"] + 1 + i and x["bootId"] == s["boot"] and x["at"] // 1_000_000 >= killed_ms, x
        for typ in ("TERMINAL", "STATE", "EVIDENCE", "PATH_B", "GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR", "RESOLUTION",
                    "ROOT_INTENT", "ROOT_CREATED", "ROOT_FAILED", "ROOT_MISSING", "ROOT_MISMATCH", "ROOT_TARGET_INVALID", "ROOT_REREGISTERED"):
            assert typ not in at, (typ, at)
        assert ts.count("TERMINAL") == 1 and hv.succeed(f"cd {STATE}/builds/{bid}/evidence && sha256sum *") == s["evidence"], ts
        t = terminal["payload"]
        assert (r["state"], r["outcome"]) == (t["state"], t["outcome"]), (r, t)
        assert (r["classification"]["state"], r["classification"]["outcome"]) == (t["state"], t["outcome"]), r["classification"]
        rep = {x["link"]: x for x in r["rootReports"]}
        inputs = [x["link"] for x in s["inputs"]]
        disk = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/record.json"))
        human = ok(f"host show {bid}")
        if t["state"] in ("SUCCEEDED", "FAILED"):
            # The release, a separate stage after TERMINAL: one intent, one
            # completion, naming exactly the build's created input links (a
            # FAILED build's build root too, if created; none here).
            intents = [x["payload"]["links"] for x in recs if x["type"] == "ROOTS_RELEASE_INTENT"]
            done = [x["payload"]["links"] for x in recs if x["type"] == "ROOTS_RELEASED"]
            assert len(intents) == 1 and len(done) == 1, ts
            assert ts.index("TERMINAL") < ts.index("ROOTS_RELEASE_INTENT") < ts.index("ROOTS_RELEASED"), ts
            want = inputs + ([s["build_link"]] if t["state"] == "FAILED" and s["build_path"] else [])
            assert sorted(intents[0]) == sorted(done[0]) == sorted(want), (intents, done, want)
            # Not a journal claim alone: each released link is gone, Nix's
            # root scan no longer reports it, the per-build input directory
            # is removed.
            for x in s["inputs"]:
                assert rep[x["link"]]["state"] == "released", rep[x["link"]]
                assert not present(x["link"]) and x["link"] not in qroots(x["path"]), x
            assert hv.execute(f"test -e {STATE}/gcroots/inputs/{bid}")[0] != 0, "input directory left"
            assert r["rootRelease"] == "complete" and r["settled"] is True and "rootReleaseDiagnostic" not in r, r
            assert (disk.get("rootRelease"), disk.get("settled")) == ("complete", True), disk
            assert "Root release: complete" in human, human
            if t["state"] == "SUCCEEDED":
                # The build root is not the outcome's release (retention's):
                # kept, still a root, protected.
                assert s["build_path"] and s["build_link"] not in done[0], s
                assert rep[s["build_link"]]["state"] == "created", rep[s["build_link"]]
                assert hv.succeed(f"readlink {s['build_link']}").strip() == s["build_path"]
                assert s["build_link"] in qroots(s["build_path"]), s["build_link"]
                assert hv.execute(f"nix-store --delete {s['build_path']} 2>&1")[0] != 0, "build output not protected"
            else:
                assert s["build_path"] is None and rep[s["build_link"]]["state"] == "failed" and not present(s["build_link"]), rep
            assert admission()["state"] == "open", admission()
        else:
            # UNCERTAIN, unresolved: withheld, every root kept.
            assert t["state"] == "UNCERTAIN" and "ROOTS_RELEASE_INTENT" not in ts and "ROOTS_RELEASED" not in ts, ts
            assert r["rootRelease"] == "withheld" and r["settled"] is True, r
            assert (disk.get("rootRelease"), disk.get("settled")) == ("withheld", True), disk
            for x in s["inputs"]:
                assert rep[x["link"]]["state"] == "created" and present(x["link"]) and x["link"] in qroots(x["path"]), x
                assert hv.execute(f"nix-store --delete {x['path']} 2>&1")[0] != 0, f"input {x['path']} not protected"
            a = admission()
            assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        fs = {l: present(l) for l in inputs + [s["build_link"]]}
        # Idempotent: a second startup recovery adds nothing and changes no root.
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"
        r2 = show(bid)
        keys = ("state", "outcome", "classification", "rootRelease", "settled", "rootReports")
        assert {k: r2.get(k) for k in keys} == {k: r.get(k) for k in keys}, r2
        assert {l: present(l) for l in fs} == fs, fs
        return r

    def r6_case(label, nonce, fault, template, last, expect_added):
        pid, bid = postgate(label, nonce, fault=fault, template=template)
        s = r6_snapshot(bid, label)
        ts = [x["type"] for x in s["records"]]
        assert ts[-1] == last, (ts[-3:], last)
        return bid, s, r6_recovered(bid, label, s, expect_added)

    with subtest("S8-R6 (a): hard kill after TERMINAL, before STATE and the release (SUCCEEDED) → TERMINAL unchanged; startup recovery releases the input roots; build root kept"):
        bid, s, r = r6_case("R6a", "r6a", "exec-after-terminal", "${flakeTemplate}", "TERMINAL", ["ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"])
        assert all(v == (True, True) for v in s["fs"].values()) and s["dir"], s["fs"]
        assert r["state"] == "SUCCEEDED" and r["outcome"] == "built", r

    with subtest("S8-R6 (b): hard kill after STATE, before ROOTS_RELEASE_INTENT (SUCCEEDED) → as (a)"):
        bid, s, r = r6_case("R6b", "r6b", "journal-before-write:ROOTS_RELEASE_INTENT", "${flakeTemplate}", "STATE", ["ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"])
        assert s["records"][-1]["payload"] == {"from": "BUILDING", "to": "SUCCEEDED"}, s["records"][-1]
        assert all(v == (True, True) for v in s["fs"].values()), s["fs"]

    with subtest("S8-R6 (c): hard kill after ROOTS_RELEASE_INTENT, before any unlink (SUCCEEDED) → the same intent completed; links removed"):
        bid, s, r = r6_case("R6c", "r6c", "release-after-intent", "${flakeTemplate}", "ROOTS_RELEASE_INTENT", ["ROOTS_RELEASED"])
        assert all(v == (True, True) for v in s["fs"].values()), s["fs"]

    with subtest("S8-R6 (d): hard kill after the unlinks, before ROOTS_RELEASED (SUCCEEDED) → completed without a second intent"):
        bid, s, r = r6_case("R6d", "r6d", "release-before-released", "${flakeTemplate}", "ROOTS_RELEASE_INTENT", ["ROOTS_RELEASED"])
        # Removed but not yet recorded: no input link left, nor a root;
        # the build root untouched; the directory not yet removed.
        assert all(s["fs"][x["link"]] == (False, False) for x in s["inputs"]) and s["fs"][s["build_link"]] == (True, True) and s["dir"], s["fs"]
        assert r["rootRelease"] == "complete", r

    with subtest("S8-R6 (e): hard kill after TERMINAL, before STATE and the release (FAILED) → TERMINAL unchanged; input roots released"):
        bid, s, r = r6_case("R6e", "r6e", "exec-after-terminal", "${flakeTemplateFail}", "TERMINAL", ["ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"])
        assert r["state"] == "FAILED" and r["outcome"] == "build-failed", r

    with subtest("S8-R6 (f): hard kill after recovery's own TERMINAL (UNCERTAIN), before STATE → unchanged; withheld; every root kept"):
        # A build stopped after its durable GATE (client held), killed; the
        # next start's recovery (Path B) is paused right after its TERMINAL
        # (before the API is served) and killed; then a normal start.
        pid, bid = postgate("R6f", "r6f", fault="gate-after-record")
        kill_unit()
        hv.succeed(f"systemctl stop {UNIT}; systemctl reset-failed {UNIT} || true")
        hv.succeed(f"printf %s {shlex.quote('[Service]' + chr(10) + 'Environment=STRATA_FAULTPOINT=exec-after-terminal' + chr(10) + 'Environment=STRATA_FAULTPOINT_ACTION=pause' + chr(10))} > {DROPIN}")
        hv.succeed(f"systemctl daemon-reload && systemctl start --no-block {UNIT}")
        hv.wait_until_succeeds(f"p=$(systemctl show -p MainPID --value {UNIT}); [ \"$p\" != 0 ] && grep -q '^State:.*T' /proc/$p/status", timeout=180)
        s = r6_snapshot(bid, "R6f")
        ts = [x["type"] for x in s["records"]]
        assert ts[-3:] == ["PATH_B", "EVIDENCE", "TERMINAL"], ts
        assert s["records"][-1]["payload"]["state"] == "UNCERTAIN" and s["records"][-1]["payload"]["outcome"] == "controller-restart", s["records"][-1]
        assert all(v == (True, True) for k, v in s["fs"].items() if k != s["build_link"]), s["fs"]
        hv.succeed(f"rm -f {DROPIN}")
        r = r6_recovered(bid, "R6f", s, [])
        assert r["state"] == "UNCERTAIN" and r["outcome"] == "controller-restart" and not r["resolved"], r
        # Cleanup (not part of R6): an explicit resolution reopens admission.
        postgate_resolve(bid)

    # S8-R7 (§11.8): a committed NOOP without TERMINAL is completed at
    # startup from its committed evidence (SUCCEEDED already-present, noop),
    # distinct from an ordinary build: no Classify, no GATE, no build client,
    # no realization records, the no-op path never run again. A hard kill of
    # the controller unit (SIGKILL, the same boot) at the boundary, then a
    # normal start. (c) and (d) are §11.8's other side of the commit point
    # (uncommitted; damaged): FAILED interrupted-before-build, never
    # SUCCEEDED. Not physical power loss.
    R7_FORBIDDEN = ("GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR", "EVIDENCE", "PATH_B", "NOOP", "FINAL_CHECK", "DRYRUN",
                    "PLAN", "RESOLUTION", "ROOT_INTENT", "ROOT_CREATED", "ROOT_FAILED", "ROOT_MISSING", "ROOT_MISMATCH",
                    "ROOT_TARGET_INVALID", "ROOT_REREGISTERED")

    def r7_build_execs(since_ms):
        """Execs by the controller's user since since_ms that build or
        register: a build client, a dry-run, a root registration, the
        start-gate helper."""
        return [(e["pid"], e.get("argv", [])) for e in execs(since_ms)
                if nix_kind(e.get("argv", [])) in ("realise", "dry-run", "register-root") or "build-gate" in e.get("argv", [])]

    def r7_case(label, fault, last):
        """A no-op build of the prepared target, stopped (SIGSTOP) at fault:
        what is durable at the stop, then the hard kill."""
        restart(fault=fault, action="pause")
        sync_and_evaluate()
        pid = int(controller_pid())
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        stopped_at(pid)
        recs = records(bid)
        ts = [x["type"] for x in recs]
        bdir = f"{STATE}/builds/{bid}"
        fc = [x["payload"] for x in recs if x["type"] == "FINAL_CHECK"]
        oi = [x["payload"] for x in recs if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "output"]
        olink = f"{STATE}/gcroots/builds/{bid}"
        ocreated = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and x["payload"]["link"] == olink]
        inputs = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and "/inputs/" in x["payload"]["link"]]
        noops = [x["payload"] for x in recs if x["type"] == "NOOP"]
        files = hv.succeed(f"ls -A {bdir}/noop 2>/dev/null || true").split()
        sums = hv.succeed(f"cd {bdir}/noop && sha256sum *") if files else ""
        fs = {x["link"]: (present(x["link"]), x["link"] in qroots(x["path"])) for x in inputs}
        fs[olink] = (present(olink), olink in qroots(R7_OUT))
        disk = json.loads(hv.succeed(f"cat {bdir}/record.json"))
        s = {"records": recs, "inputs": inputs, "olink": olink, "noop": noops, "files": files, "sums": sums, "fs": fs,
             "boot": boot_id(), "invocation": unit_invocation()}
        print(f"RESULT {label} at the stop:", ts[ts.index("FINAL_CHECK"):], json.dumps(
            {"fs": fs, "noopFiles": files, "record.json": [disk.get("state"), disk.get("outcome")]}))
        # The no-op path up to the boundary: final check (noop), the output
        # root registered and created, no BUILDING, no realization records,
        # no TERMINAL; the output valid and rooted by its own link.
        assert ts[-1] == last, (ts[-3:], last)
        assert fc == [fc[0]] and fc[0]["noop"] is True, fc
        assert [x["link"] for x in oi] == [olink] and len(ocreated) == 1 and ocreated[0]["path"] == R7_OUT, (oi, ocreated)
        assert "TERMINAL" not in ts and not [x for x in recs if x["type"] == "STATE" and x["payload"]["to"] == "BUILDING"], ts
        for t in ("GATE", "GATE_RELEASED", "CLIENT_EXIT", "MONITOR", "EVIDENCE", "PATH_B", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"):
            assert t not in ts, (t, ts)
        assert not [x for x in recs if x["type"] == "ROOT_INTENT" and x["payload"]["kind"] == "build"], ts
        hv.fail(f"test -e {bdir}/evidence")
        hv.fail(f"test -e {bdir}/monitor.log")
        assert out_valid(R7_OUT) and hv.succeed(f"readlink {olink}").strip() == R7_OUT, fs
        assert all(v == (True, True) for v in fs.values()), fs
        # The commit point: noop/1.json is written durably before NOOP.
        assert files == ["1.json"], files
        if noops:
            assert len(noops) == 1 and noops[0]["n"] == 1 and noops[0]["outPath"] == R7_OUT and noops[0]["planId"] == fc[0]["identity"], noops
            assert sums.split()[0] == noops[0]["sha256"], (sums, noops)
        kill_unit()
        s["killed_ms"] = int(hv.succeed("date +%s%3N").strip())
        assert hv.succeed(f"cat {bdir}/journal").count("\n") == len(recs), "written after the stop"
        return bid, s

    def r7_recovered(bid, label, s, expect_added, expect_terminal):
        """A normal start (startup recovery) after the kill; the exact
        records it added; the roots on disk and in Nix's root scan; nothing
        built or registered; the projections; a second restart."""
        restart()
        assert boot_id() == s["boot"] and unit_invocation() != s["invocation"]
        r = show(bid)
        recs = records(bid)
        ts = [x["type"] for x in recs]
        added = recs[len(s["records"]):]
        at = [x["type"] for x in added]
        bdir = f"{STATE}/builds/{bid}"
        print(f"RESULT {label} after recovery:", r["state"], r["outcome"], r["rootRelease"], r["settled"], at,
              json.dumps([x["payload"] for x in added if x["type"] in ("STATE", "TERMINAL")]),
              [(x["kind"], x["state"]) for x in r["rootReports"]])
        assert recs[:len(s["records"])] == s["records"], "records before the kill changed"
        core = at[:-1] if at and at[-1] == "RECOVERY" else at
        assert core == expect_added, (at, expect_added)
        if core != at:
            assert added[-1]["payload"] == {"decision": "record-regenerated", "observed": "record.json differed from the journal's replay"}, added
        for i, x in enumerate(added):
            assert x["seq"] == s["records"][-1]["seq"] + 1 + i and x["bootId"] == s["boot"] and x["at"] // 1_000_000 >= s["killed_ms"], x
        for t in R7_FORBIDDEN:
            assert t not in at, (t, at)
        terms = [x["payload"] for x in recs if x["type"] == "TERMINAL"]
        assert terms == [expect_terminal], terms
        st = [x["payload"] for x in added if x["type"] == "STATE"]
        if "STATE" in expect_added:
            assert len(st) == 1 and st[0]["to"] == expect_terminal["state"], st
        else:
            # The outcome's STATE was durable before the kill: recovery
            # never appends it again (R-S N-1, idempotent completion).
            assert not st, st
        assert ts.index("TERMINAL") < ts.index("ROOTS_RELEASE_INTENT") < ts.index("ROOTS_RELEASED"), ts
        # Never the no-op path again: no second evidence file, the
        # committed one unchanged; no realization artefacts.
        assert hv.succeed(f"ls -A {bdir}/noop").split() == ["1.json"] and hv.succeed(f"cd {bdir}/noop && sha256sum *") == s["sums"]
        hv.fail(f"test -e {bdir}/evidence")
        hv.fail(f"test -e {bdir}/monitor.log")
        # Nothing was built or registered by the restarted controller.
        built = r7_build_execs(s["killed_ms"])
        assert not built, built
        assert out_valid(R7_OUT)
        assert (r["state"], r["outcome"]) == (expect_terminal["state"], expect_terminal["outcome"]), r
        assert r["realization"] == "not-started" and r["noop"] is True, (r["realization"], r["noop"])
        # The release, a separate stage after TERMINAL, of exactly the
        # outcome's kinds; each released link really gone.
        intents = [x["payload"]["links"] for x in recs if x["type"] == "ROOTS_RELEASE_INTENT"]
        done = [x["payload"]["links"] for x in recs if x["type"] == "ROOTS_RELEASED"]
        inputs = [x["link"] for x in s["inputs"]]
        succeeded = expect_terminal["state"] == "SUCCEEDED"
        want = inputs + ([] if succeeded else [s["olink"]])
        assert len(intents) == 1 and len(done) == 1 and sorted(intents[0]) == sorted(done[0]) == sorted(want), (intents, done, want)
        rep = {x["link"]: x for x in r["rootReports"]}
        for x in s["inputs"]:
            assert rep[x["link"]]["state"] == "released" and not present(x["link"]) and x["link"] not in qroots(x["path"]), x
        assert hv.execute(f"test -e {STATE}/gcroots/inputs/{bid}")[0] != 0, "input directory left"
        disk = json.loads(hv.succeed(f"cat {bdir}/record.json"))
        human = ok(f"host show {bid}")
        assert r["rootRelease"] == "complete" and r["settled"] is True and "rootReleaseDiagnostic" not in r, r
        assert (disk.get("state"), disk.get("outcome"), disk.get("rootRelease"), disk.get("settled")) == \
            (r["state"], r["outcome"], "complete", True), disk
        assert "Root release: complete" in human, human
        if succeeded:
            # Completed from the committed evidence: the record names it; the
            # output root is the SUCCEEDED no-op's build root (retention's),
            # kept, still a root, protected.
            assert r["evidence"] == {"kind": "noop", "n": 1, "sha256": s["noop"][0]["sha256"]}, r["evidence"]
            assert "nothing was built" in human and "nothing was built" in r.get("note", ""), human
            assert rep[s["olink"]]["state"] == "created" and hv.succeed(f"readlink {s['olink']}").strip() == R7_OUT
            assert s["olink"] in qroots(R7_OUT) and hv.execute(f"nix-store --delete {R7_OUT} 2>&1")[0] != 0
        else:
            # Never SUCCEEDED; nothing read as evidence; the output root
            # released with the build's other roots.
            assert "SUCCEEDED" not in [x["payload"].get("to") for x in recs if x["type"] == "STATE"], ts
            # The record's `evidence` names the journal's commit record, if
            # any (unverified, as for EVIDENCE: finding F2); never the
            # damaged file, and no no-op note.
            if s["noop"]:
                nsha = s["noop"][0]["sha256"]
                assert r.get("evidence") == {"kind": "noop", "n": 1, "sha256": nsha} and nsha != s["sums"].split()[0], (r.get("evidence"), s["sums"])
            else:
                assert r.get("evidence") is None, r.get("evidence")
            assert r.get("classification") is None and "nothing was built" not in r.get("note", ""), r
            assert rep[s["olink"]]["state"] == "released" and not present(s["olink"]) and s["olink"] not in qroots(R7_OUT), rep[s["olink"]]
        assert admission()["state"] == "open", admission()
        # Idempotent: a second startup recovery adds nothing and changes no root.
        fs = {l: present(l) for l in inputs + [s["olink"]]}
        before = hv.succeed(f"cat {bdir}/journal")
        restart()
        assert hv.succeed(f"cat {bdir}/journal") == before, "a second recovery changed the journal"
        r2 = show(bid)
        keys = ("state", "outcome", "classification", "evidence", "noop", "realization", "rootRelease", "settled", "rootReports")
        assert {k: r2.get(k) for k in keys} == {k: r.get(k) for k in keys}, r2
        assert {l: present(l) for l in fs} == fs, fs
        assert not r7_build_execs(s["killed_ms"])
        return r

    R7_SUCCEEDED = {"state": "SUCCEEDED", "outcome": "already-present", "noop": True}
    R7_FAILED = {"state": "FAILED", "outcome": "interrupted-before-build"}

    with subtest("S8-R7 setup: a target built once (its output valid), so its next build is a no-op"):
        restart()
        commit("r7")
        sync_and_evaluate()
        st, b0, out = build_wait()
        assert st == 0 and b0["state"] == "SUCCEEDED" and b0["outcome"] == "built", out
        R7_OUT = b0["outPath"]
        hv.succeed(f"auditctl -a always,exit -F arch=b64 -S execve -S connect -F uid={CTRL_UID} -k strata-pregate")

    with subtest("S8-R7 (a): hard kill after the committed NOOP, before STATE and TERMINAL → completed from the committed evidence: SUCCEEDED already-present, distinct from an ordinary build"):
        bid, s = r7_case("R7a", "buildctl-after-noop", "NOOP")
        prior = [x["payload"]["to"] for x in s["records"] if x["type"] == "STATE"][-1]
        r = r7_recovered(bid, "R7a", s, ["STATE", "TERMINAL", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], R7_SUCCEEDED)
        assert [x["payload"] for x in records(bid) if x["type"] == "STATE"][-1] == {"from": prior, "to": "SUCCEEDED"}
        # Equal to the live result: a live no-op of the same target (the
        # evaluation is in memory: re-evaluated after the restarts).
        sync_and_evaluate()
        st, live, out = build_wait()
        assert st == 0 and live["noop"], out
        lt = [x["payload"] for x in records(live["id"]) if x["type"] == "TERMINAL"]
        keys = ("state", "outcome", "noop", "realization", "classification", "note", "rootRelease", "settled")
        print("RESULT R7a live no-op:", json.dumps({k: live.get(k) for k in keys}))
        assert lt == [R7_SUCCEEDED] and {k: live.get(k) for k in keys} == {k: r.get(k) for k in keys}, (live, r)
        assert live["evidence"]["kind"] == "noop" and live["outPath"] == r["outPath"] == R7_OUT

    with subtest("S8-R7 (b): hard kill after the no-op's STATE, before TERMINAL → completed from the committed evidence (SUCCEEDED already-present)"):
        bid, s = r7_case("R7b", "journal-before-write:TERMINAL", "STATE")
        assert s["records"][-1]["payload"]["to"] == "SUCCEEDED" and s["records"][-2]["type"] == "NOOP", s["records"][-2:]
        # Corrected expectation (R-S N-1, owner-approved; supersedes the
        # earlier F1 assertion that recovery repeats the durable STATE as
        # SUCCEEDED → SUCCEEDED): recovery appends only what is missing.
        r = r7_recovered(bid, "R7b", s, ["TERMINAL", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], R7_SUCCEEDED)
        to_succeeded = [x for x in records(bid) if x["type"] == "STATE" and x["payload"]["to"] == "SUCCEEDED"]
        assert len(to_succeeded) == 1 and to_succeeded[0] == s["records"][-1], to_succeeded
        assert not [x for x in records(bid) if x["type"] == "STATE" and x["payload"]["from"] == "SUCCEEDED"], records(bid)

    with subtest("S8-R7 (c) §11.8: hard kill after noop/1.json, before the NOOP record (uncommitted) → FAILED interrupted-before-build; the evidence file never read"):
        bid, s = r7_case("R7c", "journal-before-write:NOOP", "ROOT_CREATED")
        assert not s["noop"], s["noop"]
        r7_recovered(bid, "R7c", s, ["STATE", "TERMINAL", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], R7_FAILED)

    with subtest("S8-R7 (d) §11.8: hard kill after the committed NOOP; its evidence damaged while stopped → FAILED interrupted-before-build, never SUCCEEDED"):
        bid, s = r7_case("R7d", "buildctl-after-noop", "NOOP")
        f = f"{STATE}/builds/{bid}/noop/1.json"
        hv.succeed(f"chmod u+w {f} && printf '{{}}' > {f}")
        s["sums"] = hv.succeed(f"cd {STATE}/builds/{bid}/noop && sha256sum *")
        assert s["sums"].split()[0] != s["noop"][0]["sha256"]
        r7_recovered(bid, "R7d", s, ["STATE", "TERMINAL", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"], R7_FAILED)

    with subtest("S8-R7 observer: no audit record lost"):
        assert audit_lost() == 0, hv.succeed("auditctl -s")
        hv.succeed("auditctl -D -k strata-pregate")
        assert hv.succeed("auditctl -l").strip() == "No rules", hv.succeed("auditctl -l")

    # S8-R8 (§2 row 4, SC9, §8 [D], D8): nix-daemon restarted (same boot,
    # the controller running) while the build's derivation executes. The old
    # per-connection worker keeps building (KillMode=process) and the output
    # becomes valid; the daemon InvocationID changed between the client's
    # start and its exit, so the outcome is TERMINAL{UNCERTAIN,
    # daemon-restarted}, never SUCCEEDED. Every boundary fact is observed
    # independently (systemd, /proc, the daemon's journal, the store), not
    # assumed from the driver's timing. Last in its segment (the daemon's
    # invocation changes; later builds re-evaluate).
    def daemon_unit():
        p: dict[str, str] = {}
        for l in hv.succeed("systemctl show -p InvocationID -p MainPID nix-daemon.service").strip().splitlines():
            k, _, v = l.partition("=")
            p[k] = v
        return p["InvocationID"], int(p["MainPID"])

    def proc_start(pid):
        """Start ticks (stat field 22) of pid, or None if it is gone."""
        st, out = hv.execute(f"cat /proc/{pid}/stat 2>/dev/null")
        return int(out.rsplit(")", 1)[1].split()[19]) if st == 0 and out.strip() else None

    def ancestry(pid):
        """(pid, comm, ppid) from pid up to init."""
        out = []
        while pid > 1:
            comm = hv.succeed(f"cat /proc/{pid}/comm").strip()
            ppid = int(hv.succeed(f"ps -o ppid= -p {pid}").strip())
            out.append((pid, comm, ppid))
            pid = ppid
        return out

    def now_ms():
        return int(hv.succeed("date +%s%3N").strip())

    with subtest("S8-R8: nix-daemon restarted mid-build (same boot, controller running) → TERMINAL{UNCERTAIN, daemon-restarted}; the output valid; never SUCCEEDED; roots kept; admission blocked"):
        restart()
        commit("r8", template="${flakeTemplateSlow}")
        sync_and_evaluate()
        inv0, main0 = daemon_unit()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal", timeout=120)
        hv.wait_until_succeeds("pgrep -f '[s]leep 47;'", timeout=60)
        plan = plan_of(bid)
        # 1. The approved build client: the GATE's process (pid and start
        # ticks), the plan's verified Nix client running nix-store --realise,
        # accepted by this daemon instance; the plan bound to its invocation.
        gate = last_payload(bid, "GATE")
        gpid = gate["pid"]
        argv = hv.succeed(f"tr '\\0' '\\n' < /proc/{gpid}/cmdline").split("\n")
        client = hv.succeed(f"readlink /proc/{gpid}/exe").strip()
        assert proc_start(gpid) == gate["startTicks"], (proc_start(gpid), gate)
        assert client == hv.succeed(f"readlink -f {plan['identity']['nix']['clientBinary']}").strip(), (client, plan["identity"]["nix"])
        assert argv[0].rsplit("/", 1)[-1] == "nix-store" and nix_kind(argv) == "realise", argv
        assert gpid in daemon_accepted_pids(since_ms=at_ms(bid, "GATE")), "the client is not connected to the daemon"
        assert plan["identity"]["nix"]["daemonInvocation"] == inv0, (plan["identity"]["nix"], inv0)
        # 2. The derivation executing: top's builder, under a worker that is
        # a child of this daemon instance's main process.
        builder = int(hv.succeed("pgrep -o -f '[s]leep 47;'").strip())
        chain = ancestry(builder)
        workers = [p for p, comm, pp in chain if pp == main0]
        print("RESULT R8 before the restart:", json.dumps({"daemon": [inv0, main0], "client": [gpid, client, argv[:3]],
              "builder": builder, "chain": chain, "records": types(bid)[types(bid).index("FINAL_CHECK"):]}))
        assert len(workers) == 1 and [c for p, c, _ in chain if p == workers[0]] == ["nix-daemon"], chain
        worker = workers[0]
        starts = {"client": proc_start(gpid), "worker": proc_start(worker), "builder": proc_start(builder)}
        assert "CLIENT_EXIT" not in types(bid) and "TERMINAL" not in types(bid), types(bid)
        # 3. The restart; the daemon's identity changes.
        t0 = now_ms()
        hv.succeed("systemctl restart nix-daemon.service")
        t1 = now_ms()
        inv1, main1 = daemon_unit()
        print("RESULT R8 restart:", json.dumps({"before": [inv0, main0], "after": [inv1, main1], "ms": [t0, t1]}))
        assert len(inv1) == 32 and inv1 != inv0 and main1 != main0 and main1 > 0, (inv0, inv1, main0, main1)
        # 4. The old worker, its builder and the client continue (the same
        # processes, by start ticks); the client has not exited yet.
        after = {"client": proc_start(gpid), "worker": proc_start(worker), "builder": proc_start(builder)}
        assert after == starts and None not in after.values(), (starts, after)
        assert "CLIENT_EXIT" not in types(bid), types(bid)
        r = wait_terminal(bid, timeout=180)
        assert isinstance(r, dict), r
        recs = records(bid)
        ts = [x["type"] for x in recs]
        print("RESULT R8 records:", ts[ts.index("FINAL_CHECK"):], json.dumps([x["payload"] for x in recs if x["type"] in ("CLIENT_EXIT", "TERMINAL", "STATE")]))
        # 5. The client exited after the restart, by itself, status 0; the
        # output is valid (Nix built it through the old worker).
        ce = [x for x in recs if x["type"] == "CLIENT_EXIT"]
        assert len(ce) == 1 and ce[0]["at"] // 1_000_000 >= t1 and ce[0]["payload"] == {"status": 0}, ce
        assert proc_start(gpid) is None and proc_start(worker) is None, "the client or the old worker still runs"
        out_path = r["outPath"]
        assert out_valid(out_path), out_path
        # 6. The evidence: Path A, exit 0, monitor complete, output valid,
        # the daemon's InvocationID before the start and after the exit =
        # systemd's observations, different.
        ev_rec = last_payload(bid, "EVIDENCE")
        evf = f"{STATE}/builds/{bid}/evidence/{ev_rec['n']}.json"
        assert hv.succeed(f"sha256sum {evf}").split()[0] == ev_rec["sha256"], ev_rec
        ev = json.loads(hv.succeed(f"cat {evf}"))
        print("RESULT R8 evidence:", json.dumps({k: ev.get(k) for k in ("controllerRestartedBeforeEvidenceComplete", "daemonInvocation", "killReason")}),
              json.dumps({"t1": ev["client"]["t1"], "monitor": ev["monitor"].get("status"), "output": ev["output"]}))
        assert ev["daemonInvocation"] == {"beforeStart": inv0, "afterExit": inv1}, ev["daemonInvocation"]
        assert ev["controllerRestartedBeforeEvidenceComplete"] is False and not ev["killReason"], ev
        assert ev["client"]["t1"]["path"] == "A" and ev["client"]["t1"]["exit"]["code"] == 0, ev["client"]["t1"]
        assert ev["monitor"]["status"] == "complete" and ev["output"]["valid"] is True, (ev["monitor"], ev["output"])
        # TERMINAL{UNCERTAIN, daemon-restarted} (row 4) over that evidence;
        # never SUCCEEDED anywhere.
        terms = [x["payload"] for x in recs if x["type"] == "TERMINAL"]
        assert len(terms) == 1 and (terms[0]["state"], terms[0]["outcome"], terms[0]["evidence"]) == ("UNCERTAIN", "daemon-restarted", ev_rec["n"]), terms
        assert "SUCCEEDED" not in [x["payload"].get("to") for x in recs if x["type"] == "STATE"], ts
        assert (r["state"], r["outcome"]) == ("UNCERTAIN", "daemon-restarted") and r["classification"]["row"] == 4, r["classification"]
        ce1_assert(bid, r, recs, ("UNCERTAIN", "daemon-restarted"))
        assert ts.index("GATE_RELEASED") < ts.index("CLIENT_EXIT") < ts.index("MONITOR") < ts.index("EVIDENCE") < ts.index("TERMINAL"), ts
        assert ts.count("GATE") == 1 and ts.count("EVIDENCE") == 1 and "PATH_B" not in ts and "RESOLUTION" not in ts, ts
        # UNCERTAIN keeps every root: no release; inputs and the build root
        # present, Nix roots, their paths not deletable.
        assert "ROOTS_RELEASE_INTENT" not in ts and "ROOTS_RELEASED" not in ts, ts
        assert r["rootRelease"] == "withheld" and r["settled"] is True and not r["resolved"], r
        rep = {x["link"]: x for x in r["rootReports"]}
        inputs = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and "/inputs/" in x["payload"]["link"]]
        blink = f"{STATE}/gcroots/builds/{bid}"
        assert inputs and rep[blink]["state"] == "created" and hv.succeed(f"readlink {blink}").strip() == out_path, rep
        for x in inputs + [{"link": blink, "path": out_path}]:
            assert rep[x["link"]]["state"] == "created" and present(x["link"]) and x["link"] in qroots(x["path"]), x
            assert hv.execute(f"nix-store --delete {x['path']} 2>&1")[0] != 0, f"{x['path']} not protected"
        # Projections agree.
        disk = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/record.json"))
        human = ok(f"host show {bid}")
        assert (disk["state"], disk["outcome"], disk["rootRelease"], disk["settled"]) == ("UNCERTAIN", "daemon-restarted", "withheld", True), disk
        assert "UNCERTAIN" in human and "daemon-restarted" in human and "nothing was retried or removed" in r["note"], (human, r["note"])
        # Admission blocked by this build.
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        # A controller restart: TERMINAL unchanged, still UNCERTAIN; a new
        # build refused.
        before = recs
        restart()
        recs2 = records(bid)
        assert recs2[:len(before)] == before and [x["type"] for x in recs2[len(before):]] in ([], ["RECOVERY"]), recs2[len(before):]
        r2 = show(bid)
        assert (r2["state"], r2["outcome"], r2["rootRelease"], r2["rootReports"]) == (r["state"], r["outcome"], r["rootRelease"], r["rootReports"]), r2
        st, out = strata("host build --wait")
        assert st == 1 and "refused-orphan-build" in out and bid in out, out
        # C-E6 (provisional, reachable states; separate from S8-R8's
        # criterion): recover-root of this unresolved UNCERTAIN build is
        # refused at condition 2; its kept roots, the blocked admission and
        # the classification unchanged. Adds one ROOT_RECOVERY_REFUSED
        # (step recover-root), after every R8 record-count assertion above;
        # the resolution below counts only resolve records.
        ce6_refused(bid, ("UNCERTAIN", "daemon-restarted"))
        # Resolution (the old worker has exited) releases the roots and keeps
        # the outcome: resolved UNCERTAIN daemon-restarted, never SUCCEEDED.
        postgate_resolve(bid)
        r3 = show(bid)
        recs3 = records(bid)
        print("RESULT R8 resolved:", r3["state"], r3["outcome"], r3["resolved"], r3["rootRelease"], [x["type"] for x in recs3[len(recs2):]])
        assert (r3["state"], r3["outcome"], r3["resolved"]) == ("UNCERTAIN", "daemon-restarted", True), r3
        assert [x["payload"] for x in recs3 if x["type"] == "TERMINAL"] == terms
        assert "SUCCEEDED" not in [x["payload"].get("to") for x in recs3 if x["type"] == "STATE"]

    # S8 C-E3 (criteria: docs/architecture/host-build-s8-c-proposal.md): a
    # graceful stop of the controller (systemctl stop: SIGTERM, the
    # production shutdown: the controller's context cancelled, Realize's
    # kill("shutdown"), the stream drained, the window, then the post-exit
    # checks on a context the shutdown doesn't cancel, each Nix process
    # bounded by the runner's timeout) during an active build (top's
    # builder running under the daemon). Two outcomes, both safe, chosen
    # deterministically by the daemon's state: (a) the window ends (the
    # daemon idle) within systemd's stop timeout, so the stopping
    # controller commits the evidence itself: row 3; (b) another daemon
    # build keeps T2/T3 unestablished, so the window runs to its 120 s
    # bound, past the unit's TimeoutStopSec (systemd's default, 90 s,
    # unchanged), so systemd kills the controller before EVIDENCE and the
    # next start settles it by Path B: row 2.
    def ce3_active(nonce):
        """A build in progress: the GATE's client alive (pid, start ticks),
        nix-store --realise accepted by the daemon, top's builder running;
        no CLIENT_EXIT yet."""
        restart()
        commit(nonce, template="${flakeTemplateSlow}")
        sync_and_evaluate()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q GATE_RELEASED {STATE}/builds/{bid}/journal", timeout=120)
        hv.wait_until_succeeds("pgrep -f '[s]leep 47;'", timeout=60)
        gate = last_payload(bid, "GATE")
        gpid = gate["pid"]
        argv = hv.succeed(f"tr '\\0' '\\n' < /proc/{gpid}/cmdline").split("\n")
        assert proc_start(gpid) == gate["startTicks"], (proc_start(gpid), gate)
        assert argv[0].rsplit("/", 1)[-1] == "nix-store" and nix_kind(argv) == "realise", argv
        assert gpid in daemon_accepted_pids(since_ms=at_ms(bid, "GATE")), "the client is not connected to the daemon"
        builder = int(hv.succeed("pgrep -o -f '[s]leep 47;'").strip())
        ts = types(bid)
        assert ts[-1] == "GATE_RELEASED" and "CLIENT_EXIT" not in ts and "TERMINAL" not in ts, ts
        main = int(controller_pid())
        inv = unit_invocation()
        assert gate["invocation"] == inv, (gate, inv)
        print(f"RESULT C-E3 {nonce} active:", json.dumps({"bid": bid, "client": [gpid, argv[:3]], "builder": builder,
              "controller": [main, inv], "records": ts[ts.index("FINAL_CHECK"):]}))
        return bid, gate, main, inv

    def ce3_stop(timeout):
        """systemctl stop of the controller (SIGTERM; systemd's SIGKILL
        after TimeoutStopSec); its duration, the unit's result and the
        unit's log during the stop."""
        t0 = now_ms()
        hv.succeed(f"systemctl stop {UNIT}", timeout=timeout)
        t1 = now_ms()
        p: dict[str, str] = {}
        for l in hv.succeed(f"systemctl show -p Result -p ExecMainCode -p ExecMainStatus -p ActiveState {UNIT}").strip().splitlines():
            k, _, v = l.partition("=")
            p[k] = v
        log = hv.succeed(f"journalctl -u {UNIT} --no-pager -o cat --since @{t0 // 1000}")
        return t0, t1, p, log

    def ce3_evidence(bid):
        ev_rec = last_payload(bid, "EVIDENCE")
        evf = f"{STATE}/builds/{bid}/evidence/{ev_rec['n']}.json"
        assert hv.succeed(f"sha256sum {evf}").split()[0] == ev_rec["sha256"], ev_rec
        return ev_rec, json.loads(hv.succeed(f"cat {evf}"))

    def ce3_kept(bid, r, build_state):
        """UNCERTAIN keeps every root: no release; the input roots created,
        Nix roots, not deletable; the build root's report; admission blocked
        by this build; a new build refused, nothing created."""
        recs = records(bid)
        ts = [x["type"] for x in recs]
        assert "ROOTS_RELEASE_INTENT" not in ts and "ROOTS_RELEASED" not in ts, ts
        assert r["rootRelease"] == "withheld" and r["settled"] is True and not r["resolved"], r
        rep = {x["link"]: x for x in r["rootReports"]}
        inputs = [x["payload"] for x in recs if x["type"] == "ROOT_CREATED" and "/inputs/" in x["payload"]["link"]]
        assert inputs, recs
        for x in inputs:
            assert rep[x["link"]]["state"] == "created" and present(x["link"]) and x["link"] in qroots(x["path"]), x
            assert hv.execute(f"nix-store --delete {x['path']} 2>&1")[0] != 0, f"{x['path']} not protected"
        blink = f"{STATE}/gcroots/builds/{bid}"
        assert rep[blink]["state"] == build_state and not present(blink), (rep[blink], build_state)
        a = admission()
        assert a["state"] == "blocked" and a["blockingBuild"] == bid, a
        dirs = hv.succeed(f"ls {STATE}/builds").split()
        st, out = strata("host build --wait")
        assert st == 1 and "refused-orphan-build" in out and bid in out, out
        assert hv.succeed(f"ls {STATE}/builds").split() == dirs

    with subtest("S8 C-E3 (a): graceful controller stop during an active build, the post-kill checks completing → the stopping controller commits TERMINAL{UNCERTAIN, monitor-interrupted} (row 3) = Classify(evidence); never SUCCEEDED; roots kept; admission blocked"):
        tss = hv.succeed(f"systemctl show -p TimeoutStopUSec --value {UNIT}").strip()
        print("RESULT C-E3 TimeoutStopUSec:", tss)
        assert tss == "1min 30s", tss
        bid, gate, main, inv = ce3_active("ce3a")
        n0 = len(records(bid))
        t0, t1, p, log = ce3_stop(300)
        print("RESULT C-E3 (a) stop:", json.dumps({"ms": t1 - t0, "unit": p}))
        # A graceful stop: the controller exited by itself (status 0)
        # within the stop timeout; systemd did not kill it.
        assert p["Result"] == "success" and p["ActiveState"] == "inactive" and (p["ExecMainCode"], p["ExecMainStatus"]) == ("1", "0"), p
        assert "timed out" not in log and t1 - t0 < 90_000, (t1 - t0, log)
        assert hv.execute(f"test -e /proc/{main}")[0] != 0 and hv.execute(f"test -e /proc/{gate['pid']}")[0] != 0
        recs = records(bid)
        added = recs[n0:]
        at = [x["type"] for x in added]
        print("RESULT C-E3 (a) records:", at, json.dumps([x["payload"] for x in added if x["type"] != "EVIDENCE"]))
        # Written by the stopping process, during the stop, in this boot.
        for x in added:
            assert t0 <= x["at"] // 1_000_000 <= t1 and x["bootId"] == boot_id(), (x, t0, t1)
        # The client stopped by the shutdown, its stream read to the end,
        # the monitor interrupted; the build root not created (the client
        # never finished); then the commit. CLIENT_EXIT: the controller's
        # SIGKILL, or the client's own exit status 1 when systemd's SIGTERM
        # (KillMode control-group: every process of the unit) reached it
        # first (observed in (b)); never 0. The kill reason is the
        # controller's either way (MONITOR, evidence).
        assert at == ["CLIENT_EXIT", "MONITOR", "MONITOR", "ROOT_FAILED", "EVIDENCE", "TERMINAL", "STATE"], at
        assert added[0]["payload"] in ({"signal": "killed"}, {"status": 1}), added[0]
        assert [x["payload"]["event"] for x in added[1:3]] == ["kill: shutdown", "final: interrupted "], added[1:3]
        assert added[3]["payload"]["reason"] == "not-created", added[3]
        ev_rec, ev = ce3_evidence(bid)
        print("RESULT C-E3 (a) evidence:", json.dumps({k: ev.get(k) for k in ("controllerInvocation", "controllerRestartedBeforeEvidenceComplete", "killReason")}),
              json.dumps({"t1": ev["client"]["t1"], "monitor": ev["monitor"], "output": ev["output"], "root": ev["root"]}))
        assert ev["controllerInvocation"] == inv and ev["controllerRestartedBeforeEvidenceComplete"] is False, ev
        assert ev["killReason"] == "shutdown" and ev["monitor"]["status"] == "interrupted", ev
        t1x = ev["client"]["t1"]["exit"]
        assert ev["client"]["t1"]["path"] == "A" and ((t1x["signal"], t1x["code"]) in (("killed", None), ("", 1))), ev["client"]
        # The post-kill checks ran: output.valid and root.verified recorded
        # (Step 0, before the fix: output.valid absent, row 1); the recorded
        # validity is what nix-store reports for the output now.
        out_path = ev["root"]["path"]
        assert isinstance(ev["output"]["valid"], bool) and ev["output"]["valid"] == out_valid(out_path), (ev["output"], out_valid(out_path))
        assert ev["root"]["verified"] is False, ev["root"]
        # TERMINAL over that evidence: row 3 (the classifier's rows 2 and 1
        # don't apply: no restart flag, the evidence complete; row 3: the
        # monitor's status is not complete); STATE; never SUCCEEDED.
        t = added[5]["payload"]
        assert (t["state"], t["outcome"], t["evidence"]) == ("UNCERTAIN", "monitor-interrupted", ev_rec["n"]), t
        assert added[6]["payload"] == {"from": "BUILDING", "to": "UNCERTAIN"}, added[6]
        # The next start: TERMINAL unchanged (committed by the stopping
        # process; no Path B); the record view's classification (the file
        # read with its committed sha256, decoded and classified) = TERMINAL.
        restart()
        recs2 = records(bid)
        assert recs2[:len(recs)] == recs and [x["type"] for x in recs2[len(recs):]] in ([], ["RECOVERY"]), recs2[len(recs):]
        ts2 = [x["type"] for x in recs2]
        assert "PATH_B" not in ts2 and ts2.count("TERMINAL") == 1 and ts2.count("EVIDENCE") == 1 and ts2.count("GATE") == 1, ts2
        assert "SUCCEEDED" not in [x["payload"].get("to") for x in recs2 if x["type"] == "STATE"], ts2
        r = show(bid)
        print("RESULT C-E3 (a) after restart:", r["state"], r["outcome"], json.dumps(r["classification"]), r["rootRelease"],
              [(x["kind"], x["state"]) for x in r["rootReports"]])
        ce1_assert(bid, r, recs2, ("UNCERTAIN", "monitor-interrupted"))
        assert r["classification"]["row"] == 3 and (r["state"], r["outcome"]) == ("UNCERTAIN", "monitor-interrupted"), r
        ce3_kept(bid, r, "failed")
        # Cleanup (not part of C-E3): a resolution reopens admission.
        postgate_resolve(bid)
        r3 = show(bid)
        assert (r3["state"], r3["outcome"], r3["resolved"]) == ("UNCERTAIN", "monitor-interrupted", True), r3

    with subtest("S8 C-E3 (b) Path B: graceful stop during an active build whose window outlasts systemd's stop timeout (another daemon build) → systemd's SIGKILL before EVIDENCE; at the next start Path B: TERMINAL{UNCERTAIN, controller-restart} = Classify(evidence); roots kept; admission blocked"):
        bid, gate, main, inv = ce3_active("ce3b")
        busy_start()
        n0 = len(records(bid))
        t0, t1, p, log = ce3_stop(400)
        print("RESULT C-E3 (b) stop:", json.dumps({"ms": t1 - t0, "unit": p}), [l for l in log.splitlines() if "timed out" in l or "Killing" in l or "result" in l])
        # Forced: systemd's stop timeout expired; the controller was killed.
        assert p["Result"] == "timeout" and p["ActiveState"] in ("inactive", "failed"), p
        assert "State 'stop-sigterm' timed out. Killing." in log and t1 - t0 >= 89_000, (t1 - t0, log)
        assert hv.execute(f"test -e /proc/{main}")[0] != 0 and hv.execute(f"test -e /proc/{gate['pid']}")[0] != 0
        recs = records(bid)
        added = recs[n0:]
        at = [x["type"] for x in added]
        print("RESULT C-E3 (b) records at the kill:", at, json.dumps([x["payload"] for x in added]))
        # The graceful part ran (the client killed by the shutdown, the
        # stream read, the monitor interrupted); then the window, killed in
        # it: no build-root record, no evidence file, no EVIDENCE.
        assert at == ["CLIENT_EXIT", "MONITOR", "MONITOR"], at
        assert [x["payload"]["event"] for x in added[1:3]] == ["kill: shutdown", "final: interrupted "], added[1:3]
        assert hv.succeed(f"ls -A {STATE}/builds/{bid}/evidence 2>/dev/null || true").split() == [], "an evidence file"
        busy_stop()
        hv.wait_until_fails("pgrep -f '[s]leep 47;'", timeout=90)
        restart()
        recs2 = records(bid)
        added2 = recs2[len(recs):]
        at2 = [x["type"] for x in added2]
        print("RESULT C-E3 (b) after restart:", at2, json.dumps(added2[0]["payload"]) if added2 else None)
        assert recs2[:len(recs)] == recs, "records before the kill changed"
        assert at2[:4] == ["PATH_B", "EVIDENCE", "TERMINAL", "STATE"] and at2[4:] in ([], ["RECOVERY"]), at2
        pb = added2[0]["payload"]
        assert pb["recordedInvocation"] == inv and pb["invocation"] != inv and pb["recordedBootId"] == pb["bootId"] == boot_id(), pb
        ev_rec, ev = ce3_evidence(bid)
        assert ev_rec["n"] == 1 and ev["controllerRestartedBeforeEvidenceComplete"] is True and ev["client"]["t1"]["path"] == "B", ev
        t = added2[2]["payload"]
        assert (t["state"], t["outcome"], t["evidence"]) == ("UNCERTAIN", "controller-restart", ev_rec["n"]), t
        assert added2[3]["payload"] == {"from": "BUILDING", "to": "UNCERTAIN"}, added2[3]
        ts2 = [x["type"] for x in recs2]
        assert ts2.count("GATE") == 1 and ts2.count("TERMINAL") == 1 and ts2.count("EVIDENCE") == 1, ts2
        assert "SUCCEEDED" not in [x["payload"].get("to") for x in recs2 if x["type"] == "STATE"], ts2
        r = show(bid)
        print("RESULT C-E3 (b) record:", r["state"], r["outcome"], json.dumps(r["classification"]), r["rootRelease"],
              [(x["kind"], x["state"]) for x in r["rootReports"]])
        ce1_assert(bid, r, recs2, ("UNCERTAIN", "controller-restart"))
        assert r["classification"]["row"] == 2, r["classification"]
        # The build-root intent: unresolved, preserved (no result record).
        for typ in ("ROOT_FAILED", "ROOT_MISSING", "ROOT_MISMATCH"):
            assert typ not in at + at2, (typ, at, at2)
        ce3_kept(bid, r, "unresolved")
        # A second start changes nothing.
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"
        postgate_resolve(bid)
        r3 = show(bid)
        assert (r3["state"], r3["outcome"], r3["resolved"]) == ("UNCERTAIN", "controller-restart", True), r3

    # ---- S8 follow-up: the graceful-shutdown / client-exit race ----
    #
    # The investigation (implementation notes, "S8 follow-up: graceful-
    # shutdown / client-exit race"): with KillMode control-group, systemd's
    # stop SIGTERMed every process of the unit's cgroup, the nix-store
    # client included, which then exits by itself (status 1); Realize
    # records the shutdown only if its watcher sees the controller's
    # cancellation before the snapshot that follows the client's reaping,
    # otherwise the client's own exit is committed (reproduced at unit
    # level: internal/hostexec/race_test.go). The fix (approved, option 1):
    # KillMode=mixed, so the stop's SIGTERM reaches the controller only and
    # the client ends by the executor's shutdown kill. Not an S8 acceptance
    # row; C-E3 is unchanged.
    #
    # (c) is the investigation's subtest: the client alone SIGTERMed while
    # the controller is live (no longer something a stop does), its exit
    # journaled, then the stop: the client's own exit stays ordinary.
    with subtest("S8 race (c): the nix-store client alone SIGTERMed while the controller is live, its exit journaled before the controller's stop → the client's own exit committed, no shutdown recorded: TERMINAL{FAILED, build-failed} (row 10) = Classify(evidence), roots released, admission open; the later stop does not make it a shutdown"):
        props = {}
        for l in hv.succeed(f"systemctl show -p KillMode -p KillSignal -p SendSIGKILL -p ControlGroup {UNIT}").strip().splitlines():
            k, _, v = l.partition("=")
            props[k] = v
        print("RESULT race unit:", json.dumps(props))
        bid, gate, main, inv = ce3_active("racec")
        gpid = gate["pid"]
        procs = sorted(int(x) for x in hv.succeed(f"cat /sys/fs/cgroup{props['ControlGroup']}/cgroup.procs").split())
        builder = int(hv.succeed("pgrep -o -f '[s]leep 47;'").strip())
        print("RESULT race cgroup:", json.dumps({"procs": procs, "controller": main, "client": gpid, "builder": builder}))
        # The client runs in the controller's cgroup; the builder under the
        # daemon. (The unit's KillMode is asserted in (d).)
        assert main in procs and gpid in procs and builder not in procs, (procs, main, gpid, builder)
        n0 = len(records(bid))
        hv.succeed(f"kill -TERM {gpid}")
        hv.wait_until_succeeds(f"grep -q CLIENT_EXIT {STATE}/builds/{bid}/journal", timeout=60)
        ce_at = [x for x in records(bid) if x["type"] == "CLIENT_EXIT"][0]
        t0, t1, p, log = ce3_stop(300)
        print("RESULT race stop:", json.dumps({"ms": t1 - t0, "unit": p, "clientExitBeforeStop": ce_at["at"] // 1_000_000 <= t0}))
        assert p["Result"] == "success" and "timed out" not in log, (p, log)
        recs = records(bid)
        added = recs[n0:]
        at = [x["type"] for x in added]
        print("RESULT race records:", at, json.dumps([x["payload"] for x in added if x["type"] != "EVIDENCE"]))
        print("RESULT race monitor.log tail:", json.dumps(hv.succeed(f"tail -n 4 {STATE}/builds/{bid}/monitor.log").splitlines()))
        # The client's own exit (SIGTERM handled by nix-store: status 1),
        # journaled before the stop began; no kill by the controller.
        assert added[0]["type"] == "CLIENT_EXIT" and added[0]["payload"] == {"status": 1}, added[0]
        assert ce_at["at"] // 1_000_000 <= t0, (ce_at, t0)
        mon = [x["payload"]["event"] for x in added if x["type"] == "MONITOR"]
        assert not [e for e in mon if e.startswith("kill: ")], mon
        assert "SUCCEEDED" not in [x["payload"].get("to") for x in recs if x["type"] == "STATE"], at
        ev_rec, ev = ce3_evidence(bid)
        print("RESULT race evidence:", json.dumps({"killReason": ev.get("killReason"), "t1": ev["client"]["t1"], "monitor": ev["monitor"],
              "termination": ev["termination"], "output": ev["output"], "root": ev["root"]}))
        assert ev["controllerInvocation"] == inv and ev["controllerRestartedBeforeEvidenceComplete"] is False, ev
        assert ev.get("killReason", "") == "" and ev["monitor"]["status"] != "interrupted", ev
        assert ev["client"]["t1"]["path"] == "A" and ev["client"]["t1"]["exit"]["code"] == 1, ev["client"]
        assert ev["output"]["valid"] is False and out_valid(ev["root"]["path"]) is False, ev["output"]
        restart()
        r = show(bid)
        print("RESULT race record:", r["state"], r["outcome"], json.dumps(r["classification"]), r["rootRelease"],
              [(x["kind"], x["state"]) for x in r["rootReports"]])
        ce1_assert(bid, r, records(bid), ("FAILED", "build-failed"))
        assert r["classification"]["row"] == 10, r["classification"]
        # FAILED: every root released (termination established), admission
        # open: the build is not held for an operator's resolution.
        ts = types(bid)
        assert "ROOTS_RELEASE_INTENT" in ts and "ROOTS_RELEASED" in ts and r["rootRelease"] == "complete", (ts, r["rootRelease"])
        a = admission()
        print("RESULT race admission:", json.dumps(a))
        assert a["state"] == "open", a

    # The fix's acceptance (KillMode=mixed). Which processes systemd's stop
    # signals is observed by process identity: a sentinel shell is placed
    # in the controller's cgroup (where the build client runs, not the main
    # process) and records any SIGTERM it receives in a marker file; its
    # disappearance without a marker is systemd's SIGKILL (the unit's log
    # names the PIDs it SIGKILLs). With KillMode control-group the sentinel
    # gets the stop's SIGTERM and writes the marker: the VM negative
    # control (a scratch copy without KillMode) fails at that assertion.
    def km_unit():
        props = {}
        for l in hv.succeed(f"systemctl show -p KillMode -p KillSignal -p SendSIGKILL -p TimeoutStopUSec -p ControlGroup {UNIT}").strip().splitlines():
            k, _, v = l.partition("=")
            props[k] = v
        return props

    def km_sentinel(tag, cg):
        mark = f"/tmp/km-sentinel-{tag}"
        hv.succeed(f"rm -f {mark}")
        spid = int(hv.succeed(f"sh -c 'trap \"echo TERM > {mark}; exit 0\" TERM; while :; do sleep 0.1; done' </dev/null >/dev/null 2>&1 & echo $!").strip())
        hv.succeed(f"echo {spid} > /sys/fs/cgroup{cg}/cgroup.procs")
        assert hv.succeed(f"cat /proc/{spid}/cgroup").strip() == f"0::{cg}", (spid, cg)
        return spid, mark

    def km_signals(spid, mark):
        """(the sentinel received SIGTERM, the sentinel still runs)"""
        st, out = hv.execute(f"cat {mark}")
        return st == 0 and out.strip() == "TERM", hv.execute(f"test -e /proc/{spid}")[0] == 0

    def km_killed(log):
        return [l for l in log.splitlines() if "Killing process" in l]

    with subtest("S8 race fix (d): KillMode=mixed, graceful stop during an active build → the stop's SIGTERM reaches the controller only (a sentinel in the unit's cgroup receives none, and is SIGKILLed once the controller has exited); the controller kills and reaps the client (CLIENT_EXIT signal killed, no Nix interrupt message); one EVIDENCE, one TERMINAL = Classify(evidence) = UNCERTAIN monitor-interrupted (row 3); roots kept; admission blocked"):
        bid, gate, main, inv = ce3_active("kmd")
        props = km_unit()
        cg = props["ControlGroup"]
        gpid = gate["pid"]
        spid, mark = km_sentinel("d", cg)
        procs = sorted(int(x) for x in hv.succeed(f"cat /sys/fs/cgroup{cg}/cgroup.procs").split())
        builder = int(hv.succeed("pgrep -o -f '[s]leep 47;'").strip())
        print("RESULT race fix (d) before:", json.dumps({"unit": props, "procs": procs, "controller": main, "client": gpid, "sentinel": spid, "builder": builder}))
        assert main in procs and gpid in procs and spid in procs and builder not in procs, (procs, main, gpid, spid, builder)
        n0 = len(records(bid))
        t0, t1, p, log = ce3_stop(300)
        term, alive = km_signals(spid, mark)
        print("RESULT race fix (d) stop:", json.dumps({"ms": t1 - t0, "unit": p, "sentinelSIGTERM": term, "sentinelAlive": alive}), km_killed(log))
        # The stop's SIGTERM did not reach a non-main process of the cgroup
        # (the client's position); the sentinel left after the controller's
        # exit did not outlive the stop.
        assert not term, "systemd's stop SIGTERMed a non-main process of the controller's cgroup"
        assert not alive, "a process left in the controller's cgroup outlived the stop"
        assert p["Result"] == "success" and p["ActiveState"] == "inactive" and (p["ExecMainCode"], p["ExecMainStatus"]) == ("1", "0"), p
        assert "timed out" not in log and t1 - t0 < 90_000, (t1 - t0, log)
        assert hv.execute(f"test -e /proc/{main}")[0] != 0 and hv.execute(f"test -e /proc/{gpid}")[0] != 0
        assert (props["KillMode"], props["KillSignal"], props["SendSIGKILL"], props["TimeoutStopUSec"]) == ("mixed", "15", "yes", "1min 30s"), props
        recs = records(bid)
        added = recs[n0:]
        at = [x["type"] for x in added]
        mlog = hv.succeed(f"cat {STATE}/builds/{bid}/monitor.log")
        print("RESULT race fix (d) records:", at, json.dumps([x["payload"] for x in added if x["type"] != "EVIDENCE"]))
        for x in added:
            assert t0 <= x["at"] // 1_000_000 <= t1 and x["bootId"] == boot_id(), (x, t0, t1)
        assert at == ["CLIENT_EXIT", "MONITOR", "MONITOR", "ROOT_FAILED", "EVIDENCE", "TERMINAL", "STATE"], at
        # The controller observed the stop (its only cancellation source is
        # SIGINT/SIGTERM) and its executor killed the client: SIGKILL, not
        # the client's own SIGTERM handling (status 1, Nix's "interrupted by
        # the user" in the stream).
        assert added[0]["payload"] == {"signal": "killed"}, added[0]
        assert [x["payload"]["event"] for x in added[1:3]] == ["kill: shutdown", "final: interrupted "], added[1:3]
        assert "interrupted by the user" not in mlog, mlog[-400:]
        ev_rec, ev = ce3_evidence(bid)
        print("RESULT race fix (d) evidence:", json.dumps({"killReason": ev.get("killReason"), "t1": ev["client"]["t1"], "monitor": ev["monitor"], "output": ev["output"], "root": ev["root"]}))
        assert ev["controllerInvocation"] == inv and ev["controllerRestartedBeforeEvidenceComplete"] is False, ev
        assert ev["killReason"] == "shutdown" and ev["monitor"]["status"] == "interrupted", ev
        assert ev["client"]["t1"]["path"] == "A" and (ev["client"]["t1"]["exit"]["signal"], ev["client"]["t1"]["exit"]["code"]) == ("killed", None), ev["client"]
        assert isinstance(ev["output"]["valid"], bool) and ev["output"]["valid"] == out_valid(ev["root"]["path"]), ev["output"]
        t = added[5]["payload"]
        assert (t["state"], t["outcome"], t["evidence"]) == ("UNCERTAIN", "monitor-interrupted", ev_rec["n"]), t
        assert added[6]["payload"] == {"from": "BUILDING", "to": "UNCERTAIN"}, added[6]
        restart()
        recs2 = records(bid)
        assert recs2[:len(recs)] == recs and [x["type"] for x in recs2[len(recs):]] in ([], ["RECOVERY"]), recs2[len(recs):]
        ts2 = [x["type"] for x in recs2]
        assert "PATH_B" not in ts2 and ts2.count("TERMINAL") == 1 and ts2.count("EVIDENCE") == 1, ts2
        r = show(bid)
        print("RESULT race fix (d) record:", r["state"], r["outcome"], json.dumps(r["classification"]), r["rootRelease"])
        ce1_assert(bid, r, recs2, ("UNCERTAIN", "monitor-interrupted"))
        assert r["classification"]["row"] == 3, r["classification"]
        ce3_kept(bid, r, "failed")
        postgate_resolve(bid)

    with subtest("S8 race fix (e): a build that completed by itself before the stop (CLIENT_EXIT status 0 journaled first) → no shutdown made of it: TERMINAL{SUCCEEDED, built} = Classify(evidence); no kill; not interrupted"):
        restart()
        commit("kme", template="${flakeTemplate}")
        sync_and_evaluate()
        st, out = strata("host build")
        assert st == 0 and "accepted (PENDING)" in out, out
        bid = out.split()[1]
        hv.wait_until_succeeds(f"grep -q CLIENT_EXIT {STATE}/builds/{bid}/journal", timeout=300)
        ce = [x for x in records(bid) if x["type"] == "CLIENT_EXIT"][0]
        t0, t1, p, log = ce3_stop(300)
        recs = records(bid)
        terms = [x for x in recs if x["type"] == "TERMINAL"]
        print("RESULT race fix (e):", json.dumps({"ms": t1 - t0, "unit": p, "clientExit": ce["payload"], "clientExitBeforeStop": ce["at"] // 1_000_000 <= t0,
              "terminalBeforeStop": bool(terms) and terms[0]["at"] // 1_000_000 <= t0}), [x["type"] for x in recs[[x["type"] for x in recs].index("CLIENT_EXIT"):]])
        assert ce["payload"] == {"status": 0} and ce["at"] // 1_000_000 <= t0, (ce, t0)
        assert p["Result"] == "success" and "timed out" not in log, (p, log)
        mon = [x["payload"]["event"] for x in recs if x["type"] == "MONITOR"]
        assert mon == ["final: complete "], mon
        ev_rec, ev = ce3_evidence(bid)
        assert ev.get("killReason", "") == "" and ev["monitor"]["status"] == "complete", ev
        assert len(terms) == 1 and (terms[0]["payload"]["state"], terms[0]["payload"]["outcome"]) == ("SUCCEEDED", "built"), terms
        restart()
        r = show(bid)
        print("RESULT race fix (e) record:", r["state"], r["outcome"], json.dumps(r["classification"]), r["rootRelease"])
        ce1_assert(bid, r, records(bid), ("SUCCEEDED", "built"))
        assert r["classification"]["row"] == 5, r["classification"]

    with subtest("S8 race fix (f): KillMode=mixed, stop timeout (another daemon build keeps the window open past 90 s) → no SIGTERM to the cgroup's other processes; systemd's SIGKILL at the timeout ends every remaining process, the sentinel included; at the next start Path B: TERMINAL{UNCERTAIN, controller-restart} (row 2) = Classify(evidence); roots kept; admission blocked; a second start changes nothing"):
        bid, gate, main, inv = ce3_active("kmf")
        cg = km_unit()["ControlGroup"]
        spid, mark = km_sentinel("f", cg)
        busy_start()
        n0 = len(records(bid))
        t0, t1, p, log = ce3_stop(400)
        term, alive = km_signals(spid, mark)
        print("RESULT race fix (f) stop:", json.dumps({"ms": t1 - t0, "unit": p, "sentinelSIGTERM": term, "sentinelAlive": alive}), km_killed(log))
        assert not term, "systemd's stop SIGTERMed a non-main process of the controller's cgroup"
        assert not alive, "a process of the controller's cgroup survived the stop timeout's SIGKILL"
        assert p["Result"] == "timeout" and p["ActiveState"] in ("inactive", "failed"), p
        assert "State 'stop-sigterm' timed out. Killing." in log and t1 - t0 >= 89_000, (t1 - t0, log)
        assert hv.execute(f"test -e /proc/{main}")[0] != 0 and hv.execute(f"test -e /proc/{gate['pid']}")[0] != 0
        recs = records(bid)
        added = recs[n0:]
        at = [x["type"] for x in added]
        print("RESULT race fix (f) records at the kill:", at, json.dumps([x["payload"] for x in added]))
        assert at == ["CLIENT_EXIT", "MONITOR", "MONITOR"], at
        assert added[0]["payload"] == {"signal": "killed"}, added[0]
        assert [x["payload"]["event"] for x in added[1:3]] == ["kill: shutdown", "final: interrupted "], added[1:3]
        assert hv.succeed(f"ls -A {STATE}/builds/{bid}/evidence 2>/dev/null || true").split() == [], "an evidence file"
        busy_stop()
        hv.wait_until_fails("pgrep -f '[s]leep 47;'", timeout=90)
        restart()
        recs2 = records(bid)
        at2 = [x["type"] for x in recs2[len(recs):]]
        print("RESULT race fix (f) after restart:", at2)
        assert recs2[:len(recs)] == recs, "records before the kill changed"
        assert at2[:4] == ["PATH_B", "EVIDENCE", "TERMINAL", "STATE"] and at2[4:] in ([], ["RECOVERY"]), at2
        ev_rec, ev = ce3_evidence(bid)
        assert ev_rec["n"] == 1 and ev["controllerRestartedBeforeEvidenceComplete"] is True and ev["client"]["t1"]["path"] == "B", ev
        r = show(bid)
        print("RESULT race fix (f) record:", r["state"], r["outcome"], json.dumps(r["classification"]), r["rootRelease"])
        ce1_assert(bid, r, recs2, ("UNCERTAIN", "controller-restart"))
        assert r["classification"]["row"] == 2, r["classification"]
        ce3_kept(bid, r, "unresolved")
        before = hv.succeed(f"cat {STATE}/builds/{bid}/journal")
        restart()
        assert hv.succeed(f"cat {STATE}/builds/{bid}/journal") == before, "a second recovery changed the journal"
        postgate_resolve(bid)

  ''
  + lib.optionalString (!boot) ''
    with subtest("S1 merge test (§16): a new derivation built offline by the Strata path, with its evidence"):
        hv.wait_for_unit("hb-canary-subst.service")
        hv.wait_for_unit("hb-canary-net.service")
        hv.wait_until_succeeds("${pkgs.curl}/bin/curl -sf -o /dev/null http://127.0.0.1:8081/ && ${pkgs.curl}/bin/curl -sf -o /dev/null http://127.0.0.1:8082/")
        print("RESULT S1 routes:", hv.succeed("ip -o route; ip -o -6 route").strip().replace("\n", " | "))
        # 3. Inputs: only the inputs of B are pre-placed: busybox (system
        # closure) and the fixed-output input (present: T-FOD-present).
        hv.succeed("mkdir -p /tmp/s1 && printf fod-content > /tmp/s1/hb-s1-fod && nix-store --add-fixed sha256 /tmp/s1/hb-s1-fod")
        vs1 = commit("s1", template="${flakeTemplateS1}")
        sync_and_evaluate()  # 1, 2: the controller's evaluation service registers the derivations
        ev = json.loads(ok("host status --json"))["evaluation"]
        top_drv, top_out = ev["drvPath"], ev["outPath"]
        shown = json.loads(hv.succeed(f"nix --extra-experimental-features nix-command derivation show --recursive {top_drv}"))
        drvs = shown.get("derivations", shown)  # Nix 2.35: {version, derivations}, store-relative paths
        def p(x): return x if x.startswith("/nix/store/") else "/nix/store/" + x
        outs = {p(d): hv.succeed(f"nix-store --query --outputs {p(d)}").split() for d in drvs}  # v4 omits fixed outputs' paths
        names = {d: v["name"] for d, v in drvs.items()}
        fod_drv = next(p(d) for d, v in drvs.items() if v["name"] == "hb-s1-fod")
        dep_drv = next(p(d) for d, v in drvs.items() if v["name"].startswith("hb-s1-dep-"))
        def valid(path): return hv.execute(f"nix-store --check-validity {path}")[0] == 0
        before = {d: [valid(o) for o in os] for d, os in outs.items()}
        print("RESULT S1 validity before:", json.dumps({names[next(k for k in drvs if p(k) == d)]: v for d, v in before.items()}))
        assert not any(before[p(top_drv)]) and not any(before[dep_drv]), before  # B's outputs absent
        assert all(before[fod_drv]), before  # the fixed-output input present
        c_sub, c_net = canary("hb-canary-subst"), canary("hb-canary-net")
        st, b, out = build_wait()  # 4
        assert st == 0 and b["state"] == "SUCCEEDED" and b["outcome"] == "built", out
        bid = b["id"]
        # 5. The dry-run set = B = the executed build set.
        plan = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/plans/1.json"))
        B = sorted(p(d) for d in plan["buildSet"])
        executed = set()
        for line in hv.succeed(f"cat {STATE}/builds/{bid}/monitor.log").splitlines():
            if line.startswith("@nix "):
                a = json.loads(line[5:])
                if a.get("action") == "start" and a.get("type") == 105:
                    executed.add(a["fields"][0])
        print("RESULT S1 sets:", json.dumps({"B": B, "executed": sorted(executed), "dryRunEqualsB": b["dryRun"]["equalsB"], "plans": b["plan"]["plans"]}))
        assert B == sorted([p(top_drv), dep_drv]) and sorted(executed) == B and b["dryRun"]["equalsB"], (B, executed)
        assert fod_drv not in executed  # T-FOD-present: the present fixed-output input was not executed
        # Input roots (the top-level .drv root and the fixed-output output),
        # verified before the build: ROOT_CREATED for each.
        created = [r["payload"]["path"] for r in records(bid) if r["type"] == "ROOT_CREATED"]
        assert p(top_drv) in created and outs[fod_drv][0] in created, created
        # Output validity, the build logs, the root.
        assert valid(top_out) and all(valid(o) for o in outs[dep_drv])
        for d in B:
            blog = hv.succeed(f"nix-store --read-log {d}")
            print(f"RESULT S1 read-log {names[next(k for k in drvs if p(k) == d)]}: {len(blog)} bytes")
        assert "REACHED" not in hv.succeed(f"nix-store --read-log {dep_drv}"), "an ordinary builder reached the host network"
        link = f"{STATE}/gcroots/builds/{bid}"
        assert f"{link} -> {top_out}" in hv.succeed(f"nix-store --query --roots {top_out}")
        # The record: SUCCEEDED from complete evidence (the classifier's
        # SUCCEEDED row requires SC1–SC10), settled.
        print("RESULT S1 record:", json.dumps({k: b[k] for k in ("state", "outcome", "classification", "evidence", "rootRelease", "settled")}))
        assert b["classification"]["state"] == "SUCCEEDED" and not b["classification"].get("reasons") and b["evidence"]["kind"] != "noop", b["classification"]
        assert b["settled"] and b["rootRelease"] == "complete", b
        # S7 (measurement, VM): build duration, its T2–T4 window, the
        # controller's memory peak, store growth (B's outputs) and root count.
        rev = json.loads(hv.succeed(f"cat {STATE}/builds/{bid}/evidence/{b['evidence']['n']}.json"))
        obs = [go_time(o["at"]) for o in rev["observations"]]
        build_s = go_time(b["completedAt"]) - go_time(b["createdAt"])
        window_s = obs[-1] - obs[0] if obs else 0.0
        mem = hv.succeed(f"systemctl show -p MemoryPeak --value {UNIT}").strip()
        info = json.loads(hv.succeed(f"nix --extra-experimental-features nix-command path-info --json {top_out} {' '.join(outs[dep_drv])}"))
        items = info.values() if isinstance(info, dict) else info
        grown = sum(int(i.get("narSize", 0)) for i in items if isinstance(i, dict))
        nroots = int(hv.succeed(f"find {STATE}/gcroots -type l | wc -l").strip())
        print(f"RESULT S7 build: {build_s:.1f} s (create to outcome), window {window_s:.1f} s over {len(obs)} observations, "
              f"controller MemoryPeak {mem} bytes, B's outputs {grown} bytes, {nroots} GC-root links (D9 window 120 s)")
        assert 0 < build_s and window_s <= 120 and nroots > 0
        # A verified journal: startup recovery verifies every journal
        # (chain, head); the record then reads it without corruption.
        n = len(records(bid))
        restart()
        r = show(bid)
        assert "journalCorrupt" not in r and r["journalHead"]["seq"] == n and r["state"] == "SUCCEEDED", r.get("journalCorrupt")
        # 6. No activation.
        assert hv.succeed("readlink /run/current-system").strip() == current
        assert hv.succeed("readlink /run/booted-system").strip() == booted
        assert hv.succeed("ls -l /nix/var/nix/profiles/ | sort").strip() == profiles
        assert hv.succeed("(ls -lR /boot 2>&1 || true) | sort").strip() == boot
        # 7. Network: no substitution, fixed-output or builder request.
        d_sub, d_net = canary("hb-canary-subst") - c_sub, canary("hb-canary-net") - c_net
        print(f"RESULT S1 canaries during the build: substituter {d_sub}, network {d_net} (VM loopback listeners, not physical disconnection)")
        assert d_sub == 0 and d_net == 0
        # Positive controls: the canaries do see requests (else the zeros
        # prove nothing): a substitution query by the daemon, and a
        # fixed-output builder run by root outside Strata.
        busy = hv.succeed("nix-instantiate ${busyDrv}").strip()
        hv.execute(f"nix-store --realise --dry-run {busy} 2>&1")
        hv.succeed("nix-build --no-out-link ${fodControl}")
        p_sub, p_net = canary("hb-canary-subst") - c_sub, canary("hb-canary-net") - c_net
        print(f"RESULT S1 positive controls: substituter {p_sub}, network {p_net}")
        assert p_sub > 0 and p_net > 0, "a canary didn't record its positive control"

    with subtest("history; nothing was activated"):
        out = ok("host history")
        print(out)
        assert hv.succeed("readlink /run/current-system").strip() == current
        assert hv.succeed("ls -l /nix/var/nix/profiles/ | sort").strip() == profiles
        assert admission()["state"] == "open"
  '';
}
