# NixOS VM test: the controller's evaluation service is isolated from
# Strata's privileged local APIs (stage 5b-8a, R2; design addendum §13.1,
# ADR-0025). The evaluator processes repository-controlled content, so it
# must not hold an operator's authority over the controller's or the
# agent's API.
#
# The probe runs inside the actual `strata-controller-eval@` unit: a
# runtime drop-in replaces only ExecStart (every sandbox setting of the
# module stays), and the unit is started the real way, by a connection to
# its socket. The probe reports its credentials and tries every Unix socket
# found on the host (root's view), including authorised HTTP requests to
# the controller's and the agent's APIs.
{ self, pkgs }:
let
  inherit (pkgs) lib;
  probe = pkgs.writeShellScript "eval-isolation-probe" ''
    set -u
    PATH=${
      lib.makeBinPath [
        pkgs.coreutils
        pkgs.socat
        pkgs.curl
        pkgs.gnugrep
        pkgs.findutils
        pkgs.gnused
      ]
    }
    echo "id: uid=$(id -u) gid=$(id -g) groups=$(id -G) names=$(id -Gn)"
    grep -E '^(Uid|Gid|Groups|NoNewPrivs|CapEff):' /proc/self/status | sed 's/^/status: /'
    # Every socket root found on the host.
    while read -r s; do
      if [ ! -e "$s" ]; then
        echo "socket: $s hidden"
      elif socat -T2 -u OPEN:/dev/null "UNIX-CONNECT:$s" 2>/dev/null; then
        echo "socket: $s CONNECTED"
      else
        echo "socket: $s refused"
      fi
    done < /run/eval-probe/sockets.txt
    # Other mount namespaces through /proc/<pid>/root of every process
    # this process can see (the controller runs as the same user).
    for d in /proc/[0-9]*; do
      for s in controller.sock agent.sock; do
        p="$d/root/run/strata/$s"
        if socat -T2 -u OPEN:/dev/null "UNIX-CONNECT:$p" 2>/dev/null; then
          echo "procroot: $p CONNECTED"
        fi
      done
    done
    echo "procs: $(ls -d /proc/[0-9]* | wc -l) visible"
    # Authorised requests (not only connect): read-only endpoints.
    for api in /run/strata/controller.sock:/api/v1/config /run/strata/agent.sock:/api/v1/host; do
      code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 --unix-socket "''${api%%:*}" "http://local''${api#*:}" 2>/dev/null || true)
      echo "http: ''${api%%:*} ''${api#*:} ''${code:-none}"
    done
    # Controller credentials (a synthetic token, never printed): every
    # path to them, reported as readable / denied / absent only.
    access() {
      if [ ! -e "$2" ]; then echo "cred: $1 $2 absent"
      elif cat "$2" >/dev/null 2>&1; then echo "cred: $1 $2 READABLE"
      else echo "cred: $1 $2 denied"; fi
    }
    # Directories: the entries this process can list (names only).
    for d in /run/credentials /run/credentials/strata-controller.service; do
      if [ ! -e "$d" ]; then echo "cred: dir $d absent"
      elif ls "$d" >/dev/null 2>&1; then echo "cred: dir $d lists [$(ls -A "$d" | tr '\n' ' ')]"
      else echo "cred: dir $d denied"; fi
    done
    if ls -A /run/credentials/strata-controller.service >/dev/null 2>&1; then
      echo "cred: list /run/credentials/strata-controller.service LISTABLE"
    fi
    access file /run/credentials/strata-controller.service/gitops-token
    access source /etc/strata/gitops-token
    # Every process this one can see (its own PID namespace): its root,
    # and whether its environment holds the secret (git's fetch carries
    # the token in its environment).
    echo "procs: $(for d in /proc/[0-9]*; do printf '%s ' "''${d#/proc/}:$(cat "$d/comm" 2>/dev/null)"; done)"
    for d in /proc/[0-9]*; do
      access procroot "$d/root/run/credentials/strata-controller.service/gitops-token"
      if [ -f /run/eval-probe/needles ] && tr '\0' '\n' < "$d/environ" 2>/dev/null | grep -qF -f /run/eval-probe/needles; then
        echo "cred: environ $d/environ HOLDS-SECRET"
      fi
    done
    # The secret (and git's base64 form of it) anywhere this process can
    # read: every readable regular file under 1 MiB (a credential or a
    # copy of one is small; disk images are not searched) outside /proc,
    # /sys, /dev, the Nix store and the probe's own directory (the needles
    # are test data there). Devices, FIFOs and sockets are never opened.
    # Paths only.
    # Bounded by 240 s: seconds when idle, far longer when the host runs
    # the whole VM suite at once; a search that doesn't complete fails
    # the test (never a pass).
    if [ -f /run/eval-probe/needles ]; then
      t0=$(date +%s)
      timeout 240 find / \( -path /proc -o -path /sys -o -path /dev -o -path /nix/store \
        -o -path /run/eval-probe \) -prune -o -type f -readable -size -1024k -print0 2>/dev/null |
        timeout 240 xargs -0 -r grep -lF -D skip -f /run/eval-probe/needles 2>/dev/null > /tmp/found
      rc=$?
      sed 's/^/found: /' /tmp/found
      echo "search: rc=$rc"
      echo "searched: $(( $(date +%s) - t0 )) s"
    fi
    # The controller's state: readable (shared user), never writable.
    echo "state: $(find /var/lib/strata-controller -type f -readable 2>/dev/null | wc -l) readable files"
    if touch /var/lib/strata-controller/.probe-write 2>/dev/null; then echo "state: WRITABLE"; else echo "state: read-only"; fi
    echo "probe: done"
  '';
in
pkgs.testers.runNixOSTest {
  name = "strata-eval-isolation";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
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
          # A synthetic credential (below): the controller gets it through
          # LoadCredential like a real token.
          httpsTokenFile = "/etc/strata/gitops-token";
        };
      };
      # A random synthetic token, created at boot as an administrator
      # would install one (root only, outside the Nix store).
      systemd.services.synthetic-token = {
        wantedBy = [ "strata-controller.service" ];
        before = [ "strata-controller.service" ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          UMask = "0077";
        };
        script = ''
          mkdir -p /etc/strata
          ${pkgs.coreutils}/bin/head -c 32 /dev/urandom | ${pkgs.coreutils}/bin/base64 -w0 | ${pkgs.coreutils}/bin/tr -d '/+=' > /etc/strata/gitops-token
        '';
      };
    };

  testScript = ''
    import json

    hv = hv01
    DROPIN = "/run/systemd/system/strata-controller-eval@.service.d/zz-probe.conf"

    start_all()
    hv.wait_for_unit("multi-user.target")
    for s in ["strata-agent.socket", "strata-controller.socket", "strata-controller-eval.socket"]:
        hv.wait_for_unit(s)
    hv.succeed("systemctl start strata-agent.service")
    hv.wait_for_unit("strata-controller.service")

    def probe():
        """Run the probe in the evaluation service, started by its socket.
        -t 60: after stdin's EOF, socat waits for the probe to close its end
        (its default 0.5 s isn't enough when the unit starts slowly, e.g.
        under load); -T 270: the credential search (bounded by 240 s) prints
        nothing while it runs; the whole read stays bounded by timeout 300."""
        out = hv.succeed(
            "timeout 300 ${pkgs.socat}/bin/socat -t 270 -T 270 - UNIX-CONNECT:/run/strata/controller-eval.sock </dev/null"
        )
        print("PROBE:\n" + out)
        assert "probe: done" in out, out
        return out

    with subtest("setup: the host's sockets and the probe drop-in"):
        socks = hv.succeed(
            "find /run /var /tmp /nix/var -type s 2>/dev/null | sort"
        ).split()
        print("SOCKETS (root's view):", json.dumps(socks))
        assert "/run/strata/controller.sock" in socks and "/run/strata/agent.sock" in socks, socks
        hv.succeed("mkdir -p /run/eval-probe && chmod 0755 /run/eval-probe")
        hv.succeed("printf '%s\\n' " + " ".join(socks) + " > /run/eval-probe/sockets.txt && chmod 0644 /run/eval-probe/sockets.txt")
        hv.succeed(
            f"mkdir -p $(dirname {DROPIN}) && printf '[Service]\\nExecStart=\\nExecStart=${probe}\\n' > {DROPIN}"
            " && systemctl daemon-reload"
        )

    OPS = hv.succeed("getent group strata-operators").strip()
    OPS_GID = OPS.split(":")[2]
    print("GROUP strata-operators:", OPS)

    with subtest("identity (evidence): the evaluator runs as the controller's user, which is an operator"):
        print("RESULT user:", hv.succeed("id strata-controller").strip())
        main = hv.succeed("systemctl show -p MainPID --value strata-controller.service").strip()
        groups = hv.succeed(f"grep '^Groups:' /proc/{main}/status").split()[1:]
        print("RESULT controller service groups:", groups)
        # The agent and the controller authorise by this membership (user
        # database), so the controller needs it; the evaluator is isolated
        # by its sandbox, not by its identity.
        assert OPS_GID in groups, groups

    with subtest("the evaluation service can't reach Strata's privileged APIs by any path"):
        out = probe()
        lines = out.splitlines()
        print("RESULT evaluator:", " | ".join(l for l in lines if l.startswith(("id:", "http:", "procs:", "procroot:"))))
        for l in lines:
            if l.startswith("socket: /run/strata/"):
                assert l.endswith(" hidden"), l
        for l in lines:
            if l.startswith("http: "):
                assert l.split()[-1] in ("000", "none"), ("an authorised API is reachable", l)
        assert not [l for l in lines if l.startswith("procroot:")], ("reachable through /proc/<pid>/root", [l for l in lines if l.startswith("procroot:")])
        reached = [l for l in lines if l.startswith("socket:") and l.endswith("CONNECTED")]
        # Remaining reachable sockets are the nix-daemon (needed) and
        # world-accessible system sockets (any unprivileged user's view).
        print("RESULT evaluator reaches:", reached)
        assert not [l for l in reached if "/strata/" in l or "incus/unix.socket" in l], reached

    with subtest("the controller holds its credential (LoadCredential) and can read it"):
        main = hv.succeed("systemctl show -p MainPID --value strata-controller.service").strip()
        uid = hv.succeed("id -u strata-controller").strip()
        gid = hv.succeed("id -g strata-controller").strip()
        cred = "/run/credentials/strata-controller.service/gitops-token"
        want = hv.succeed("sha256sum < /etc/strata/gitops-token").split()[0]
        print("RESULT source:", hv.succeed("stat -c '%U:%G %a' /etc/strata/gitops-token").strip())
        # The controller's own view (its mount namespace, its user).
        print("RESULT credential (controller's view):", hv.succeed(
            f"nsenter -t {main} -m stat -c '%n %U:%G %a' /run/credentials/strata-controller.service {cred}").strip().replace("\n", " | "))
        got = hv.succeed(f"nsenter -t {main} -m -S {uid} -G {gid} sha256sum {cred}").split()[0]
        assert got == want, "the controller can't read its own credential"
        print("RESULT host view of /run/credentials:", hv.succeed("ls -la /run/credentials/ || true").strip().replace("\n", " | "))

    with subtest("the evaluation service can't read the controller's credential by any tested path"):
        # The needles: the token and git's Authorization form of it
        # (base64 of x-access-token:<token>); test data, never printed.
        hv.succeed(
            "t=$(cat /etc/strata/gitops-token); umask 022;"
            " { printf '%s\\n' \"$t\"; printf 'x-access-token:%s' \"$t\" | base64 -w0; echo; } > /run/eval-probe/needles"
        )
        # Positive control: a copy the evaluator's user may read (its
        # state directory) must be found, so a silent probe proves nothing.
        hv.succeed("install -o strata-controller -g strata-controller -m 0600 /etc/strata/gitops-token /var/lib/strata-controller/probe-canary")
        out = probe()
        lines = out.splitlines()
        hv.succeed("rm -f /var/lib/strata-controller/probe-canary")
        creds = [l for l in lines if l.startswith(("cred:", "found:", "state:"))]
        print("RESULT evaluator credential view:", " | ".join(
            l for l in creds if not l.startswith("cred: environ") and not l.startswith("cred: procroot")))
        print("RESULT search time:", [l for l in lines if l.startswith("searched: ")])
        print("RESULT evaluator processes:", [l for l in lines if l.startswith("procs: ")])
        print("RESULT evaluator /proc roots tried:", len([l for l in creds if l.startswith("cred: procroot")]),
              "environments holding the secret:", [l for l in creds if l.startswith("cred: environ")])
        found = [l.split(" ", 1)[1] for l in lines if l.startswith("found: ")]
        search = [l for l in lines if l.startswith("search: ")]
        # xargs: 0 every grep matched, 123 some grep found nothing or failed
        # (expected); 124 timed out, 125+ not run.
        assert search and search[0] in ("search: rc=0", "search: rc=123"), ("the search didn't complete", search)
        assert "/var/lib/strata-controller/probe-canary" in found, ("positive control not found: the search proves nothing", found)
        leaks = [f for f in found if f != "/var/lib/strata-controller/probe-canary"]
        assert not leaks, ("the controller's credential is readable by the evaluator at", leaks)
        assert not [l for l in creds if l.endswith(("READABLE", "LISTABLE", "HOLDS-SECRET"))], ("credential access", creds)
        assert "state: read-only" in lines, creds

    with subtest("negative control: the same user without the evaluator's sandbox reads the credential"):
        # The credential's protection from the evaluator is its own mount
        # namespace (systemd mounts a unit's credentials only in that unit's
        # view), not file permissions: on the host, systemd grants the
        # controller's user read access by ACL. The same probe as the same
        # user in a unit without the sandbox must find it, which also shows
        # the probe detects a readable credential.
        print("RESULT ACL:", hv.succeed("getfacl -p /run/credentials/strata-controller.service 2>/dev/null | grep -E '^(user|group|mask)' | tr '\\n' ' '").strip())
        out = hv.succeed(
            "timeout 300 systemd-run --quiet --wait --pipe --collect -p User=strata-controller -p Group=strata-controller ${probe} </dev/null"
        )
        lines = out.splitlines()
        print("RESULT unsandboxed view:", " | ".join(l for l in lines if l.startswith(("cred: dir", "cred: file", "cred: source", "found:", "search:"))))
        assert "probe: done" in out, out
        assert "cred: file /run/credentials/strata-controller.service/gitops-token READABLE" in lines, lines
        found = [l.split(" ", 1)[1] for l in lines if l.startswith("found: ")]
        assert "/run/credentials/strata-controller.service/gitops-token" in found, found

    with subtest("negative control: a mount namespace without PrivatePIDs reaches it through /proc/<pid>/root"):
        # The evaluator's file-system settings (its own mount namespace,
        # /run/strata hidden, ProtectProc=invisible) but without PrivatePIDs:
        # the controller's process is visible, and its /proc/<pid>/root leads
        # into the controller's own view, credentials included. PrivatePIDs
        # (5b-8a) closes this route as well as the sockets'.
        out = hv.succeed(
            "timeout 300 systemd-run --quiet --wait --pipe --collect -p User=strata-controller -p Group=strata-controller"
            " -p ProtectSystem=strict -p ProtectHome=true -p PrivateTmp=true -p ProtectProc=invisible"
            " -p InaccessiblePaths=/run/strata ${probe} </dev/null"
        )
        lines = out.splitlines()
        print("RESULT without PrivatePIDs:", " | ".join(l for l in lines if l.startswith(("cred: dir", "cred: file", "found:", "search:"))
                                                        or (l.startswith("cred: procroot") and l.endswith("READABLE"))))
        assert "probe: done" in out, out
        assert "cred: file /run/credentials/strata-controller.service/gitops-token absent" in lines, lines
        assert [l for l in lines if l.startswith("cred: procroot") and l.endswith("READABLE")], ("no /proc/<pid>/root route without PrivatePIDs", lines)
  '';
}
