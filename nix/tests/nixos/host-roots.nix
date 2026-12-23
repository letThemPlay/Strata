# NixOS VM test: the K6 root lifecycle of PR 5b (host-build-design-addendum
# §5.3, §11, §12; stage 5b-4, K6 slice): RC1–RC8, recovery crash points,
# RS (registration vs execution state), TL (temporary links) and D10
# admission, against the production packages with the real nix-daemon,
# real kills and real garbage-collection liveness.
#
# The test-only driver tools/rootprobe (built with -tags faultinject) runs
# as strata-controller.service itself (a runtime drop-in replaces only
# ExecStart, Type, Restart and adds STRATA_FAULTPOINT), so every sandbox
# property is the unit's own. The two crash points inside the Nix client
# (before its rename, and after the rename but before AddIndirectRoot) need
# strace, which the unit's seccomp filter forbids; those two registrations
# run as the controller UID outside the unit (labelled). GC protection is
# checked with `nix-store --delete <path>`, which refuses a live path.
{ self, pkgs }:
let
  inherit (pkgs) lib busybox;
  rootprobe = pkgs.buildGoModule {
    pname = "strata-rootprobe";
    version = "0";
    inherit (self.packages.${pkgs.stdenv.hostPlatform.system}.strata) src;
    vendorHash = null;
    subPackages = [ "tools/rootprobe" ];
    tags = [ "faultinject" ];
    env.CGO_ENABLED = "0";
    doCheck = false;
  };
  # Test-only LD_PRELOAD interposer on the Nix client's rename (libstdc++'s
  # std::filesystem::rename imports rename dynamically). It acts only on the
  # rename whose destination is STRATA_TEST_RENAME_TARGET (the out-link):
  # "before" kills the client before the rename (the temporary link
  # exists), "after" kills it right after (the link exists, AddIndirectRoot
  # not yet sent). It logs the exact call. No ptrace, so it runs inside the
  # controller unit's seccomp filter.
  renameFault = pkgs.runCommandCC "strata-rename-fault" { } ''
    mkdir -p $out/lib
    cat > f.c <<'EOF'
    #define _GNU_SOURCE
    #include <dlfcn.h>
    #include <signal.h>
    #include <stdio.h>
    #include <stdlib.h>
    #include <string.h>
    #include <unistd.h>
    static int match(const char *n) {
      const char *t = getenv("STRATA_TEST_RENAME_TARGET");
      return t && n && strcmp(t, n) == 0;
    }
    static void act(const char *fn, const char *o, const char *n, const char *phase) {
      const char *m = getenv("STRATA_TEST_RENAME_MODE");
      if (!m || strcmp(m, phase) != 0) return;
      const char *l = getenv("STRATA_TEST_RENAME_LOG");
      if (l) { FILE *f = fopen(l, "a"); if (f) { fprintf(f, "%s %s %s %s %d\n", phase, fn, o, n, getpid()); fclose(f); } }
      kill(getpid(), SIGKILL);
    }
    int rename(const char *o, const char *n) {
      static int (*real)(const char *, const char *);
      if (!real) real = dlsym(RTLD_NEXT, "rename");
      if (match(n)) act("rename", o, n, "before");
      int r = real(o, n);
      if (r == 0 && match(n)) act("rename", o, n, "after");
      return r;
    }
    int renameat(int a, const char *o, int b, const char *n) {
      static int (*real)(int, const char *, int, const char *);
      if (!real) real = dlsym(RTLD_NEXT, "renameat");
      if (match(n)) act("renameat", o, n, "before");
      int r = real(a, o, b, n);
      if (r == 0 && match(n)) act("renameat", o, n, "after");
      return r;
    }
    int renameat2(int a, const char *o, int b, const char *n, unsigned int fl) {
      static int (*real)(int, const char *, int, const char *, unsigned int);
      if (!real) real = dlsym(RTLD_NEXT, "renameat2");
      if (match(n)) act("renameat2", o, n, "before");
      int r = real(a, o, b, n, fl);
      if (r == 0 && match(n)) act("renameat2", o, n, "after");
      return r;
    }
    EOF
    $CC -shared -fPIC -O2 -o $out/lib/librenamefault.so f.c -ldl
  '';
  drvs = pkgs.writeText "rootprobe-drvs.nix" ''
    { nonce ? "0" }:
    let bb = builtins.storePath "${busybox}";
    in derivation {
      name = "rootprobe-''${nonce}";
      system = builtins.currentSystem;
      builder = "''${bb}/bin/sh";
      args = [ "-c" "echo ''${nonce} > $out" ];
    }
  '';
in
pkgs.testers.runNixOSTest {
  name = "strata-host-roots";

  nodes.hv01 =
    { lib, ... }:
    {
      imports = [ self.nixosModules.default ];
      users.users.builder.isNormalUser = true;
      system.extraDependencies = [ busybox ];
      environment.systemPackages = [ pkgs.strace ];
      nix.settings.substituters = lib.mkForce [ ];
      virtualisation = {
        cores = 2;
        memorySize = 2048;
        # The store's writable layer is on the VM disk, so outputs survive
        # the hard stops (power-loss subtests).
        writableStoreUseTmpfs = false;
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
        };
      };
    };

  testScript = ''
    import json, shlex, itertools

    hv = hv01
    PROBE = "${lib.getExe' rootprobe "rootprobe"}"
    DRVS = "${drvs}"
    UNIT = "strata-controller.service"
    DROPIN = "/run/systemd/system/strata-controller.service.d/zz-rootprobe.conf"
    OUT = "/run/rootprobe/out.jsonl"
    STATE = "/var/lib/strata-controller"
    AUTO = "/nix/var/nix/gcroots/auto"
    ids = itertools.count(1)

    RENAME_SO = "${renameFault}/lib/librenamefault.so"

    def rp(args, fault=None, expect_kill=False, extra_env=(), block=True):
        """rootprobe as strata-controller.service itself."""
        hv.succeed(f"systemctl stop {UNIT}; systemctl reset-failed {UNIT} || true; rm -f {OUT}")
        env = f"Environment=STRATA_FAULTPOINT={fault}\n" if fault else ""
        env += "".join(f'Environment="{e}"\n' for e in extra_env)
        conf = ("[Service]\nType=oneshot\nRestart=no\nExecStart=\n"
                f"ExecStart={PROBE} {args}\nStandardOutput=truncate:{OUT}\nStandardError=journal\n{env}")
        hv.succeed(f"mkdir -p $(dirname {DROPIN}) && printf %s {shlex.quote(conf)} > {DROPIN} && systemctl daemon-reload")
        if not block:
            hv.succeed(f"systemctl start --no-block {UNIT}")
            return None
        st, _ = hv.execute(f"systemctl start {UNIT}")
        if expect_kill:
            res = hv.succeed(f"systemctl show -p Result --value {UNIT}").strip()
            assert st != 0 and res == "signal", (st, res)
            return None
        assert st == 0, hv.succeed(f"journalctl -u {UNIT} -n 20 --no-pager")
        out = hv.succeed(f"cat {OUT}").strip().splitlines()
        return json.loads(out[-1])

    def rp_outside(args, env):
        """rootprobe as the controller UID outside the unit (strace cases)."""
        return hv.execute(f"cd / && setpriv --reuid strata-controller --regid strata-controller --clear-groups "
                          f"env {env} {PROBE} {args}")

    def new_build():
        bid = f"hb-20261129T{next(ids):06d}Z-abcdef"
        rp(f"create {bid}")
        return bid

    def output(nonce):
        drv = hv.succeed(f"runuser -u builder -- nix-instantiate {DRVS} --argstr nonce {nonce}").strip()
        return hv.succeed(f"runuser -u builder -- nix-store --realise {drv}").strip()

    def link_of(bid, p):
        return f"{STATE}/gcroots/inputs/{bid}/{p[len('/nix/store/'):]}"

    def deletable(p):
        """Real GC liveness: --delete refuses a live (rooted) path. Deletes it otherwise."""
        st, out = hv.execute(f"nix-store --delete {p} 2>&1")
        print(f"  nix-store --delete {p}: exit {st}: {out.strip()[-120:]}")
        if st == 0:
            assert hv.execute(f"test -e {p}")[0] != 0
        return st == 0

    def status(bid):
        return rp(f"status {bid}")

    def root(rep, link):
        return next((r for r in rep["roots"] if r["link"] == link), None)

    def recover(bid, fault=None):
        if fault:
            rp(f"recover {bid}", fault=fault, expect_kill=True)
            return None
        r = rp(f"recover {bid}")
        assert "error" not in r, r
        return r["report"]

    def admission(*bids):
        return rp("admission " + " ".join(bids))["admission"]

    def auto_target(link):
        name = rp(f"autoname {link}")["name"]
        st, out = hv.execute(f"readlink {AUTO}/{name}")
        return out.strip() if st == 0 else None

    def gate(bid):
        rp(f"append {bid} GATE '{{\"pid\":1}}'")

    def record(name, bid, link, p, rep, gc):
        s = status(bid)
        print(f"RESULT {name}: records={' '.join(s['records'])}; root={root(rep, link) if rep else None}; "
              f"link={hv.execute(f'readlink {link}')[1].strip() or 'absent'}; auto={auto_target(link)}; "
              f"execution={rep['state'] if rep else '?'}/{rep['realization'] if rep else '?'}; GC-deletable={gc}")

    start_all()
    hv.wait_for_unit("multi-user.target")
    hv.succeed("mkdir -p /run/rootprobe")

    with subtest("baseline: live registration in the sandbox; automatic entry; K5 contract; GC liveness"):
        bid = new_build()
        p = output("base")
        r = rp(f"register {bid} {p}")
        print(r)
        assert "error" not in r, r
        link = link_of(bid, p)
        assert auto_target(link) == link, "automatic entry nix32(sha1(link)) does not point to the link"
        assert rp(f"verify {link} {p}").get("verified"), "V failed"
        assert not deletable(p), "a registered root did not protect its path"
        s = status(bid)
        assert s["records"][-2:] == ["ROOT_INTENT", "ROOT_CREATED"], s

    with subtest("refusals: invalid path, existing foreign link (guard 7)"):
        bid = new_build()
        r = rp(f"register {bid} /nix/store/0123456789abcdfghijklmnpqrsvwxyz-absent")
        assert "refused-input-unprotected" in r["error"], r
        p = output("g7")
        link = link_of(bid, p)
        other = output("g7-other")
        hv.succeed(f"setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c "
                   f"'mkdir -p $(dirname {link}) && ln -s {other} {link}'")
        r = rp(f"register {bid} {p}")
        assert "refused-input-unprotected" in r["error"], r
        assert hv.succeed(f"readlink {link}").strip() == other
        assert "ROOT_INTENT" not in status(bid)["records"]

    with subtest("RC1: crash after ROOT_INTENT, before link creation"):
        bid = new_build(); gate(bid); p = output("rc1"); link = link_of(bid, p)
        rp(f"register {bid} {p}", fault="root-after-intent", expect_kill=True)
        assert status(bid)["records"][-1] == "ROOT_INTENT"
        rep = recover(bid)
        assert root(rep, link)["state"] == "failed" and root(rep, link)["reason"] == "interrupted-not-created", rep
        gc = deletable(p)
        assert gc, "nothing should protect the path"
        record("RC1", bid, link, p, rep, gc)

    with subtest("RC2 (strace, outside the unit): crash after the temporary link, before rename; TL1"):
        bid = new_build(); gate(bid); p = output("rc2"); link = link_of(bid, p)
        wrapper = ("/run/current-system/sw/bin/strace -f -qq -o /dev/null " +
                   " -e trace=rename,renameat,renameat2 -e inject=rename,renameat,renameat2:signal=KILL")
        st, out = rp_outside(f"register {bid} {p}", f"STRATA_FAULTPOINT=root-after-client STRATA_NIX_WRAPPER={shlex.quote(wrapper)}")
        print("RC2 register:", st, out.strip()[-200:])
        tmps = hv.succeed(f"ls -A {STATE}/gcroots/inputs/{bid}").split()
        print("RC2 directory after the crash:", tmps)
        assert any(t.startswith(p[len('/nix/store/'):] + ".tmp-") for t in tmps) and hv.execute(f"test -L {link}")[0] != 0, tmps
        assert status(bid)["records"][-1] == "ROOT_INTENT"
        rep = recover(bid)
        assert root(rep, link)["state"] == "failed", rep
        assert hv.execute(f"ls -A {STATE}/gcroots/inputs/{bid}")[1].strip() == "", "temporary link left"
        gc = deletable(p)
        assert gc
        record("RC2", bid, link, p, rep, gc)

    def rc3_state(nonce):
        bid = new_build(); gate(bid); p = output(nonce); link = link_of(bid, p)
        wrapper = ("/run/current-system/sw/bin/strace -f -qq -o /dev/null " +
                   " -e trace=rename,renameat,renameat2 -e inject=rename,renameat,renameat2:delay_exit=30000000")
        cmd = (f"cd / && setpriv --reuid strata-controller --regid strata-controller --clear-groups env "
               f"STRATA_FAULTPOINT=root-after-client STRATA_NIX_WRAPPER={shlex.quote(wrapper)} {PROBE} register {bid} {p}")
        hv.succeed(f"systemd-run --unit=rc3-{nonce} --collect -p Environment=PATH=/run/current-system/sw/bin /bin/sh -c {shlex.quote(cmd)}")
        hv.wait_until_succeeds(f"test -L {link}", timeout=60)
        hv.succeed("pkill -KILL -x nix")
        hv.wait_until_fails(f"systemctl is-active rc3-{nonce}", timeout=60)
        assert auto_target(link) is None, "automatic entry exists: the crash point was missed"
        assert status(bid)["records"][-1] == "ROOT_INTENT"
        return bid, p, link

    with subtest("RC3 (strace, outside the unit): crash after rename, before AddIndirectRoot"):
        bid, p, link = rc3_state("rc3")
        rep = recover(bid)
        r = root(rep, link)
        assert r["state"] == "created" and r["recovered"], rep
        assert auto_target(link) == link
        gc = deletable(p)
        assert not gc, "recovered root did not protect the path"
        record("RC3", bid, link, p, rep, gc)

    with subtest("RC4: crash after registration, before verification"):
        bid = new_build(); gate(bid); p = output("rc4"); link = link_of(bid, p)
        rp(f"register {bid} {p}", fault="root-after-client", expect_kill=True)
        assert auto_target(link) == link and status(bid)["records"][-1] == "ROOT_INTENT"
        rep = recover(bid)
        assert root(rep, link)["state"] == "created" and root(rep, link)["recovered"], rep
        gc = deletable(p)
        assert not gc
        record("RC4", bid, link, p, rep, gc)

    with subtest("RC5: crash after verification, ROOT_CREATED torn"):
        bid = new_build(); gate(bid); p = output("rc5"); link = link_of(bid, p)
        rp(f"register {bid} {p}", fault="journal-torn:ROOT_CREATED", expect_kill=True)
        rep = recover(bid)
        assert root(rep, link)["state"] == "created" and root(rep, link)["recovered"], rep
        q = hv.succeed(f"ls {STATE}/builds/{bid}/ | grep -c quarantine").strip()
        assert q == "1", q
        gc = deletable(p)
        assert not gc
        record("RC5", bid, link, p, rep, gc)

    with subtest("RC6: output collected before recovery (link without automatic entry doesn't protect)"):
        bid, p, link = rc3_state("rc6")
        gc = deletable(p)
        assert gc, "GC refused to collect a path whose registration was interrupted: unexpected protection"
        rep = recover(bid)
        r = root(rep, link)
        assert r["state"] == "failed" and r["reason"] == "target-invalid", rep
        assert hv.execute(f"test -L {link}")[0] != 0
        assert "ROOT_TARGET_INVALID" in status(bid)["records"]
        assert hv.execute(f"test -e {p}")[0] != 0, "collected output was recreated"
        record("RC6", bid, link, p, rep, gc)

    with subtest("RC7: link target changed before recovery"):
        bid = new_build(); gate(bid); p = output("rc7"); link = link_of(bid, p); other = output("rc7-other")
        rp(f"append {bid} ROOT_INTENT '{json.dumps({'kind': 'input', 'link': link, 'path': p})}'")
        hv.succeed(f"setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c "
                   f"'mkdir -p $(dirname {link}) && ln -s {other} {link}'")
        rep = recover(bid)
        r = root(rep, link)
        assert r["state"] == "unresolved" and r["observation"] == "ROOT_MISMATCH", rep
        assert hv.succeed(f"readlink {link}").strip() == other
        rep2 = recover(bid)
        assert status(bid)["records"].count("ROOT_MISMATCH") == 1
        gc = deletable(p)
        assert gc, "an unresolved intent protected its path"
        record("RC7", bid, link, p, rep2, gc)

    with subtest("RC8: automatic entry missing while P stays valid"):
        bid = new_build(); gate(bid); p = output("rc8"); link = link_of(bid, p)
        assert "error" not in rp(f"register {bid} {p}")
        name = rp(f"autoname {link}")["name"]
        hv.succeed(f"rm {AUTO}/{name}")
        rep = recover(bid)
        r = root(rep, link)
        assert r["state"] == "created" and r["observation"] == "ROOT_REREGISTERED", rep
        assert auto_target(link) == link
        gc = deletable(p)
        assert not gc
        record("RC8", bid, link, p, rep, gc)

    with subtest("recovery crash points are settled by the next recovery"):
        bid, p, link = rc3_state("rcr1")
        recover(bid, fault="recover-after-register")
        rep = recover(bid)
        assert root(rep, link)["state"] == "created", rep
        assert not deletable(p)
        bid, p, link = rc3_state("rcr2")
        recover(bid, fault="recover-after-verify")
        rep = recover(bid)
        assert root(rep, link)["state"] == "created", rep
        bid, p, link = rc3_state("rcr3")
        assert deletable(p)
        recover(bid, fault="recover-after-unlink")
        rep = recover(bid)
        assert root(rep, link)["state"] == "failed" and root(rep, link)["reason"] == "target-invalid", rep
        print("RESULT recovery-crash: recover-after-register, recover-after-verify, recover-after-unlink settled")

    with subtest("RS: SUCCEEDED build releases input roots; release crash midway is completed"):
        bid = new_build(); p = output("rs-ok"); link = link_of(bid, p)
        assert "error" not in rp(f"register {bid} {p}")
        gate(bid)
        rp(f"append {bid} CLIENT_EXIT '{{\"status\":0}}'")
        rp(f"append {bid} TERMINAL '{{\"state\":\"SUCCEEDED\",\"outcome\":\"built\"}}'")
        recover(bid, fault="release-after-intent")
        assert not deletable(p), "root released before the release step ran"
        rep = recover(bid)
        assert root(rep, link)["state"] == "released" and rep["state"] == "SUCCEEDED", rep
        assert hv.execute(f"test -e {STATE}/gcroots/inputs/{bid}")[0] != 0, "empty per-build directory left"
        gc = deletable(p)
        assert gc
        assert admission(bid)["state"] == "open"
        record("RS-succeeded", bid, link, p, rep, gc)

    with subtest("RS2/D10: UNCERTAIN build; recovered root doesn't reopen; resolution does"):
        bid = new_build(); p = output("rs2"); link = link_of(bid, p)
        assert "error" not in rp(f"register {bid} {p}")
        gate(bid)
        rp(f"append {bid} TERMINAL '{{\"state\":\"UNCERTAIN\",\"outcome\":\"controller-restart\"}}'")
        hv.succeed(f"rm {AUTO}/{rp(f'autoname {link}')['name']}")
        rep = recover(bid)
        assert root(rep, link)["observation"] == "ROOT_REREGISTERED" and rep["state"] == "UNCERTAIN", rep
        a = admission(bid)
        assert a["state"] == "blocked" and a["reason"] == "unresolved-uncertain", a
        assert not deletable(p), "UNCERTAIN build's root released"
        hv.succeed("systemctl restart nix-daemon")
        recover(bid)
        assert admission(bid)["state"] == "blocked", "restart reopened admission"
        rp(f"append {bid} RESOLVE_REFUSED '{{\"uid\":0,\"observations\":\"T2\"}}'")
        assert admission(bid)["state"] == "blocked"
        rp(f"append {bid} RESOLUTION '{{\"uid\":0,\"conclusion\":\"t\",\"evidence\":\"e\"}}'")
        a = admission(bid)
        assert a["reason"] == "resolution-release-pending", a
        rep = recover(bid, fault="release-after-first-unlink")
        assert admission(bid)["state"] == "blocked", "admission reopened before ROOTS_RELEASED"
        rep = recover(bid)
        assert admission(bid)["state"] == "open", status(bid)
        gc = deletable(p)
        assert gc
        record("RS2", bid, link, p, rep, gc)

    with subtest("RS1/RS3/RS5: unresolved registrations vs execution state"):
        b1 = new_build(); p1 = output("rs1"); l1 = link_of(b1, p1); o1 = output("rs1-other")
        rp(f"append {b1} ROOT_INTENT '{json.dumps({'kind': 'input', 'link': l1, 'path': p1})}'")
        hv.succeed(f"setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c "
                   f"'mkdir -p $(dirname {l1}) && ln -s {o1} {l1}'")
        rep1 = recover(b1)
        assert rep1["state"] == "FAILED" and rep1["outcome"] == "interrupted-before-build", rep1
        assert root(rep1, l1)["state"] == "unresolved"
        assert admission(b1)["state"] == "open", "unresolved registration created a D10 block"
        assert hv.succeed(f"readlink {l1}").strip() == o1
        b5 = new_build(); p5 = output("rs5"); l5 = f"{STATE}/gcroots/builds/{b5}"
        gate(b5)
        rp(f"append {b5} ROOT_INTENT '{json.dumps({'kind': 'build', 'link': l5, 'path': p5})}'")
        rp(f"append {b5} CLIENT_EXIT '{{\"status\":0}}'")
        rep5 = recover(b5)
        assert root(rep5, l5)["state"] == "unresolved" and not rep5["terminal"], rep5
        assert admission(b1, b5)["state"] != "open"
        print(f"RESULT RS1: {rep1['state']}/{rep1['outcome']} root={root(rep1, l1)} admission(b1)=open")
        print(f"RESULT RS5: root={root(rep5, l5)} notes={rep5.get('notes')} admission(b1,b5)={admission(b1, b5)}")

    with subtest("TL: cleanup crash midway; unknown entries preserved"):
        bid = new_build(); gate(bid); p = output("tl"); link = link_of(bid, p)
        wrapper = ("/run/current-system/sw/bin/strace -f -qq -o /dev/null " +
                   " -e trace=rename,renameat,renameat2 -e inject=rename,renameat,renameat2:signal=KILL")
        rp_outside(f"register {bid} {p}", f"STRATA_FAULTPOINT=root-after-client STRATA_NIX_WRAPPER={shlex.quote(wrapper)}")
        d = f"{STATE}/gcroots/inputs/{bid}"
        base = p[len('/nix/store/'):]
        hv.succeed(f"setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c "
                   f"'touch {d}/{base}.tmp-77-1; ln -s /nix/store/0123456789abcdfghijklmnpqrsvwxyz-x {d}/{base}.tmp-78-1; "
                   f"touch {d}/operator-note'")
        recover(bid, fault="cleanup-after-rename")
        left = hv.succeed(f"ls -A {d}").split()
        print("TL after interrupted cleanup:", left)
        assert any(x.startswith(".strata-rm-") for x in left), left
        rep = recover(bid)
        left = sorted(hv.succeed(f"ls -A {d}").split())
        print("TL after retry:", left)
        assert left == sorted([f"{base}.tmp-77-1", f"{base}.tmp-78-1", "operator-note"]), left
        s = status(bid)
        print(f"RESULT TL: kept={left} records={' '.join(s['records'])}")

    with subtest("D10: a corrupt journal blocks admission and is not touched"):
        bid = new_build()
        rp(f"append {bid} STATE '{{\"from\":\"PLANNING\",\"to\":\"PLANNING\"}}'")
        j = f"{STATE}/builds/{bid}/journal"
        hv.succeed(f"sed -i '2s/PLANNING/PLANNINX/' {j}")
        before = hv.succeed(f"sha256sum {j}")
        rep = recover(bid)
        assert rep.get("journalCorrupt"), rep
        assert hv.succeed(f"sha256sum {j}") == before
        a = admission(bid)
        assert a["state"] == "blocked" and a["reason"] == "journal-corrupt", a

    def rename_env(link, mode, log):
        return [f"STRATA_NIX_WRAPPER=/run/current-system/sw/bin/env LD_PRELOAD={RENAME_SO} "
                f"STRATA_TEST_RENAME_TARGET={link} STRATA_TEST_RENAME_MODE={mode} STRATA_TEST_RENAME_LOG={log}"]

    def rename_log(log):
        line = hv.succeed(f"cat {log}").strip().splitlines()
        assert len(line) == 1, line
        phase, fn, old, new_, pid = line[0].split()
        return phase, fn, old, new_, pid

    with subtest("RC2 inside the unit: Nix client killed before its out-link rename (LD_PRELOAD)"):
        bid = new_build(); gate(bid); p = output("rc2u"); link = link_of(bid, p)
        rlog = f"{STATE}/rename-rc2u.log"
        rp(f"register {bid} {p}", fault="root-after-client", expect_kill=True, extra_env=rename_env(link, "before", rlog))
        phase, fn, old, new_, pid = rename_log(rlog)
        print(f"RC2u interrupted call: {phase} {fn}({old}, {new_}) in pid {pid}")
        assert phase == "before" and new_ == link and old.startswith(link + f".tmp-{pid}-"), (old, new_)
        assert hv.execute(f"test -L {old}")[0] == 0 and hv.execute(f"test -L {link}")[0] != 0
        assert auto_target(link) is None and status(bid)["records"][-1] == "ROOT_INTENT"
        rep = recover(bid)
        assert root(rep, link)["state"] == "failed" and hv.execute(f"test -e {old}")[0] != 0, rep
        gc = deletable(p)
        assert gc
        record("RC2-in-unit", bid, link, p, rep, gc)

    with subtest("RC3 inside the unit: Nix client killed right after its out-link rename (LD_PRELOAD)"):
        bid = new_build(); gate(bid); p = output("rc3u"); link = link_of(bid, p)
        rlog = f"{STATE}/rename-rc3u.log"
        rp(f"register {bid} {p}", fault="root-after-client", expect_kill=True, extra_env=rename_env(link, "after", rlog))
        phase, fn, old, new_, pid = rename_log(rlog)
        print(f"RC3u interrupted after: {fn}({old}, {new_}) in pid {pid}")
        assert phase == "after" and new_ == link and old.startswith(link + f".tmp-{pid}-")
        assert hv.succeed(f"readlink {link}").strip() == p and auto_target(link) is None
        assert status(bid)["records"][-1] == "ROOT_INTENT"
        rep = recover(bid)
        assert root(rep, link)["state"] == "created" and root(rep, link)["recovered"], rep
        assert auto_target(link) == link
        gc = deletable(p)
        assert not gc
        record("RC3-in-unit", bid, link, p, rep, gc)

    with subtest("TL2 in the VM: unrecognised temporary-looking entries; interrupted and repeated cleanup"):
        bid = new_build(); gate(bid); p = output("tl2"); link = link_of(bid, p)
        rlog = f"{STATE}/rename-tl2.log"
        rp(f"register {bid} {p}", fault="root-after-client", expect_kill=True, extra_env=rename_env(link, "before", rlog))
        _, _, nix_tmp, _, _ = rename_log(rlog)
        d = f"{STATE}/gcroots/inputs/{bid}"
        base = p[len('/nix/store/'):]
        odd_links = [f"{base}.tmp-12-x", f"{base}.tmp-0012-1", f"{base}.tmp-0-1", f"{base}.tmp-4194304-1",
                     f"{base}.tmp-1-2147483648", f"{base}.tmp", "other.tmp-1-1", f"{base}.tmpx-1-1"]
        hv.succeed("setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c " + shlex.quote(
            "; ".join(f"ln -s {p} {d}/{n}" for n in odd_links) + f"; touch {d}/{base}.tmp-5-6"))
        # An unrelated build's root and directory, to check they stay unchanged.
        ob = new_build(); op = output("tl2-other")
        assert "error" not in rp(f"register {ob} {op}")
        snap = lambda: hv.succeed(f"cd {STATE}/gcroots/inputs && find . -printf '%p %y %i %C@ %l\\n' | sort")
        def odd_snap():
            return hv.succeed(f"cd {d} && for n in {' '.join(shlex.quote(x) for x in odd_links)} {base}.tmp-5-6; do stat -c '%n %i %Z %N' \"$n\"; done")
        before_odd = odd_snap()
        before_other = hv.succeed(f"cd {STATE}/gcroots/inputs/{ob} && find . -printf '%p %y %i %C@ %l\\n' | sort")
        before_auto = hv.succeed(f"ls -i {AUTO} | sort")
        recover(bid, fault="cleanup-after-rename")
        left = hv.succeed(f"ls -A {d}").split()
        assert any(x.startswith(".strata-rm-") for x in left) and nix_tmp.split('/')[-1] not in left, left
        rep = recover(bid)
        rep2 = recover(bid)
        s = status(bid)
        left = sorted(hv.succeed(f"ls -A {d}").split())
        print("TL2 left:", left)
        assert left == sorted(odd_links + [f"{base}.tmp-5-6"]), left
        assert odd_snap() == before_odd, "an unrecognised entry was renamed or modified"
        assert hv.succeed(f"cd {STATE}/gcroots/inputs/{ob} && find . -printf '%p %y %i %C@ %l\\n' | sort") == before_other
        auto_now = hv.succeed(f"ls -i {AUTO} | sort")
        assert set(before_auto.split("\n")) - set(auto_now.split("\n")) == set(), "an automatic entry was removed"
        assert root(rep2, link)["state"] == "failed" and rep2["state"] == "PLANNING" and rep2["realization"] == "uncertain", rep2
        assert s["records"].count("TMP_CLEANUP") == 1, s["records"]  # killed pass: none; retry: one; repeat: none (N41)
        assert not deletable(op), "the unrelated build's root was affected"
        print(f"RESULT TL2: kept={left}; records={' '.join(s['records'])}")

    with subtest("N39 regression: recovery never overwrites a foreign link (target, owner, repeated, restart)"):
        bid = new_build(); p = output("n39"); link = link_of(bid, p); other = output("n39-other")
        assert "error" not in rp(f"register {bid} {p}")
        gate(bid)
        auto_before = hv.succeed(f"ls -i {AUTO} | sort")
        hv.succeed(f"setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c 'rm {link} && ln -s {other} {link}'")
        rep = recover(bid)
        assert root(rep, link)["observation"] == "ROOT_MISMATCH", rep
        assert hv.succeed(f"readlink {link}").strip() == other
        # Correct target, foreign owner.
        hv.succeed(f"rm {link} && ln -s {p} {link} && chown -h root:root {link}")
        hv.succeed("systemctl restart nix-daemon")
        for _ in range(2):
            rep = recover(bid)
        assert hv.succeed(f"stat -c %U {link}").strip() == "root" and hv.succeed(f"readlink {link}").strip() == p
        assert hv.succeed(f"ls -i {AUTO} | sort") == auto_before, "an automatic entry was added or changed"
        recs = status(bid)["records"]
        assert recs.count("ROOT_MISMATCH") == 1 and "ROOT_REREGISTERED" not in recs, recs
        print(f"RESULT N39: records={' '.join(recs)}; link owner root, target unchanged; automatic entries unchanged")

    with subtest("N44 regression: resolution and release recovery"):
        bid = new_build(); p = output("n44"); link = link_of(bid, p)
        assert "error" not in rp(f"register {bid} {p}")
        gate(bid)
        rp(f"append {bid} TERMINAL '{{\"state\":\"UNCERTAIN\",\"outcome\":\"controller-restart\"}}'")
        rp(f"append {bid} RESOLUTION '{{\"uid\":0,\"conclusion\":\"t\",\"evidence\":\"e\"}}'")
        assert admission(bid)["state"] == "blocked"
        recover(bid, fault="release-before-released")
        assert hv.execute(f"test -L {link}")[0] != 0, "link still present after the unlink step"
        assert admission(bid)["state"] == "blocked", "admission reopened without ROOTS_RELEASED"
        rep = recover(bid)
        assert admission(bid)["state"] == "open"
        n = len(status(bid)["records"])
        recover(bid); recover(bid)
        assert len(status(bid)["records"]) == n, "repeated recovery after ROOTS_RELEASED wrote records"
        assert deletable(p)
        # A foreign link at release after RESOLUTION is never deleted.
        b2 = new_build(); p2 = output("n44f"); l2 = link_of(b2, p2); o2 = output("n44f-other")
        assert "error" not in rp(f"register {b2} {p2}")
        gate(b2)
        rp(f"append {b2} TERMINAL '{{\"state\":\"UNCERTAIN\",\"outcome\":\"controller-restart\"}}'")
        rp(f"append {b2} RESOLUTION '{{\"uid\":0,\"conclusion\":\"t\",\"evidence\":\"e\"}}'")
        hv.succeed(f"setpriv --reuid strata-controller --regid strata-controller --clear-groups sh -c 'rm {l2} && ln -s {o2} {l2}'")
        recover(b2); recover(b2)
        assert hv.succeed(f"readlink {l2}").strip() == o2
        a = admission(b2)
        assert a["state"] == "blocked" and "ROOTS_RELEASED" not in status(b2)["records"], (a, status(b2))
        print(f"RESULT N44: {' '.join(status(bid)['records'])}; foreign case: {' '.join(status(b2)['records'])} admission={a}")

    with subtest("journal process-crash points around ROOT_CREATED"):
        for fp in ["journal-before-write:ROOT_CREATED", "journal-after-write:ROOT_CREATED", "journal-after-fsync:ROOT_CREATED"]:
            bid = new_build(); gate(bid); p = output("j" + fp.split(":")[0][-5:]); link = link_of(bid, p)
            rp(f"register {bid} {p}", fault=fp, expect_kill=True)
            rep = recover(bid)
            r = root(rep, link)
            assert r["state"] == "created", (fp, rep)
            assert not deletable(p), fp
            print(f"RESULT {fp}: {' '.join(status(bid)['records'])}; recovered={r.get('recovered', False)}")

    # ---- R-S slice 5b: a process kill inside the failed-append cleanup of
    # ROOT_CREATED (slice 5a) ----
    # Fault-injection build only: journal-cleanup-<point>:ROOT_CREATED
    # makes the record's fsync fail (complete line written, not fsynced),
    # journal-wcleanup-<point>:ROOT_CREATED its write (half the line); the
    # cleanup runs to <point>, where rootprobe is killed (SIGKILL). The
    # build already has one committed input root; a foreign build's root
    # exists too. Same boot.
    import base64

    def rs5_files(bid):
        d = f"{STATE}/builds/{bid}"
        jb = base64.b64decode(hv.succeed(f"base64 -w0 {d}/journal"))
        qs = hv.succeed(f"cd {d} && for f in journal.append-*.quarantine; do [ -e \"$f\" ] && echo \"$f $(sha256sum < \"$f\" | cut -d' ' -f1)\"; done; true")
        hd = json.loads(hv.succeed(f"cat {d}/head.json"))["seq"]
        return jb, dict(l.split() for l in qs.splitlines()), hd

    def rs5_recs(jb):
        return [json.loads(l.rsplit(b" sha256:", 1)[0]) for l in jb.split(b"\n") if l]

    def rs5_listing(bid):
        return hv.succeed(f"cd {STATE}/builds/{bid} && find . -type f -print0 | sort -z | xargs -0 sha256sum")

    with subtest("R-S5b roots: process kill in the cleanup of a failed ROOT_CREATED (a second input root) → the committed root stays protected; the second settled by the existing intent rules; the forensic copy registers and releases nothing; foreign roots untouched; a second recovery writes nothing"):
        for failure, point in (("fsync", "after-read"), ("fsync", "after-quarantine-dirsync"),
                               ("write", "quarantine-partial"), ("write", "after-truncate")):
            fp = ("journal-cleanup-" if failure == "fsync" else "journal-wcleanup-") + point + ":ROOT_CREATED"
            nonce = f"rs5{failure[0]}{point[-8:]}"
            truncated = point == "after-truncate"
            fb = new_build(); fpath = output(nonce + "f"); fl = link_of(fb, fpath)
            assert "error" not in rp(f"register {fb} {fpath}")
            foreign_before = hv.succeed(f"stat -c '%i %Z %N' {fl}; readlink {AUTO}/{rp(f'autoname {fl}')['name']}")
            bid = new_build(); gate(bid)
            p1 = output(nonce + "a"); l1 = link_of(bid, p1)
            assert "error" not in rp(f"register {bid} {p1}")
            l1_before = hv.succeed(f"stat -c '%i %Z %N' {l1}; readlink {AUTO}/{rp(f'autoname {l1}')['name']}")
            p2 = output(nonce + "b"); l2 = link_of(bid, p2)
            rp(f"register {bid} {p2}", fault=fp, expect_kill=True)
            assert hv.succeed(f"systemctl show -p ExecMainStatus --value {UNIT}").strip() == "9", "not a SIGKILL"
            # The state at the kill, from the files (nothing opened yet).
            jb, qs, hd = rs5_files(bid)
            lines = jb.split(b"\n")
            prefix = b"".join(l + b"\n" for l in lines[:hd])
            attempted = jb[len(prefix):]
            committed = rs5_recs(prefix)
            print(f"RESULT RS5-roots {fp} at the kill: head {hd}; {len(attempted)} bytes after s0; copies {sorted(qs)}")
            assert [r["payload"]["link"] for r in committed if r["type"] == "ROOT_CREATED"] == [l1], committed
            assert committed[-1]["type"] == "ROOT_INTENT" and committed[-1]["payload"]["link"] == l2, committed[-1]
            if truncated:
                assert attempted == b"", attempted
            elif failure == "fsync":
                assert attempted.count(b"\n") == 1 and attempted.endswith(b"\n") and rs5_recs(attempted)[0]["type"] == "ROOT_CREATED", attempted
            else:
                assert attempted and b"\n" not in attempted and b'"ROOT_CREATED"' in attempted, attempted
            assert len(qs) == (0 if point == "after-read" else 1), qs
            # Registered and verified before ROOT_CREATED: both links live.
            assert hv.succeed(f"readlink {l2}").strip() == p2 and auto_target(l2) == l2
            assert not deletable(p1), "the committed root stopped protecting at the kill"
            assert admission(bid)["state"] != "open", admission(bid)
            # Recovery (a fresh process).
            rep = recover(bid)
            r1, r2 = root(rep, l1), root(rep, l2)
            jb2, qs2, hd2 = rs5_files(bid)
            recs = rs5_recs(jb2)
            types2 = [r["type"] for r in recs]
            adopted = failure == "fsync" and not truncated
            c2 = [r for r in recs if r["type"] == "ROOT_CREATED" and r["payload"]["link"] == l2]
            print(f"RESULT RS5-roots {fp} after recovery: r1={r1['state']} r2={r2['state']}/{r2.get('recovered')}; {types2[hd:]}")
            assert jb2.startswith(prefix), "a record before s0 was lost or rewritten"
            assert r1["state"] == "created" and not r1.get("recovered"), r1
            assert r2["state"] == "created" and len(c2) == 1 and c2[0]["payload"]["recovered"] == (not adopted), (r2, c2)
            if adopted:
                assert jb2.startswith(prefix + attempted), "the adopted record was rewritten"
            for t in ("ROOT_FAILED", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"):
                assert t not in types2, (t, types2)
            assert [r["payload"]["link"] for r in recs if r["type"] == "ROOT_CREATED"].count(l1) == 1
            assert qs2 == qs, ("the forensic copy changed", qs, qs2)
            assert hd2 == len(recs), (hd2, len(recs))
            assert hv.succeed(f"stat -c '%i %Z %N' {l1}; readlink {AUTO}/{rp(f'autoname {l1}')['name']}") == l1_before, "the committed root's link changed"
            assert not deletable(p1) and not deletable(p2), "a root stopped protecting after recovery"
            assert hv.succeed(f"stat -c '%i %Z %N' {fl}; readlink {AUTO}/{rp(f'autoname {fl}')['name']}") == foreign_before
            assert not deletable(fpath)
            assert admission(bid)["state"] == "busy", admission(bid)
            before = rs5_listing(bid)
            recover(bid)
            assert rs5_listing(bid) == before, "a second recovery wrote"

    with subtest("D10: unresolved UNCERTAIN build with no root blocks"):
        bid = new_build(); gate(bid)
        rp(f"append {bid} TERMINAL '{{\"state\":\"UNCERTAIN\",\"outcome\":\"controller-restart\"}}'")
        recover(bid)
        assert admission(bid)["state"] == "blocked"

    # Hard VM stops (QEMU exits without guest shutdown): what reached the
    # virtual disk survives; the guest's page cache does not. This is not a
    # physical power interruption (the host keeps what QEMU wrote).
    def hard_stop_case(name, fp):
        bid = new_build(); gate(bid); p = output(name); link = link_of(bid, p)
        rp(f"register {bid} {p}", fault=fp, extra_env=["STRATA_FAULTPOINT_ACTION=stop"], block=False)
        hv.wait_until_succeeds(f"grep -q 'State:.*T' /proc/$(systemctl show -p MainPID --value {UNIT})/status", timeout=60)
        hv.crash()
        hv.start()
        hv.wait_for_unit("multi-user.target")
        hv.succeed("mkdir -p /run/rootprobe")
        st = status(bid)
        link_present = hv.execute(f"test -L {link}")[0] == 0
        entry = auto_target(link)
        print(f"{name} after hard stop at {fp}: records={' '.join(st['records'])}; link={'present' if link_present else 'absent'}; auto={entry}")
        rep = recover(bid)
        r = root(rep, link)
        gc = deletable(p)
        print(f"RESULT hard-stop {fp}: after recovery root={r}; GC-deletable={gc}")
        return st, link_present, entry, r, gc

    with subtest("hard stop after ROOT_CREATED's fsync: the root survives"):
        st, link_present, entry, r, gc = hard_stop_case("hs1", "journal-after-fsync:ROOT_CREATED")
        assert st["records"][-1] == "ROOT_CREATED", st
        assert link_present and entry is not None, "ROOT_CREATED is durable but the root it records is not"
        assert r["state"] == "created" and not gc

    with subtest("hard stop after ROOT_CREATED's write, before its fsync: settled either way"):
        st, link_present, entry, r, gc = hard_stop_case("hs2", "journal-after-write:ROOT_CREATED")
        assert r["state"] == "created" and not gc, r

    # ---- N45: durable publication and release ordering ----

    print("N45 filesystems:", hv.succeed(f"findmnt -no TARGET,SOURCE,FSTYPE,OPTIONS -T {STATE}; findmnt -no TARGET,SOURCE,FSTYPE,OPTIONS -T {AUTO}"))
    ub = new_build(); up = output("n45-unrelated"); ul = link_of(ub, up)
    assert "error" not in rp(f"register {ub} {up}")
    unrelated_before = hv.succeed(f"stat -c '%i %Z %N' {ul}; readlink {AUTO}/{rp(f'autoname {ul}')['name']}")

    def uncertain_resolved(nonce):
        bid = new_build(); p = output(nonce); link = link_of(bid, p)
        assert "error" not in rp(f"register {bid} {p}")
        gate(bid)
        rp(f"append {bid} TERMINAL '{{\"state\":\"UNCERTAIN\",\"outcome\":\"controller-restart\"}}'")
        rp(f"append {bid} RESOLUTION '{{\"uid\":0,\"conclusion\":\"t\",\"evidence\":\"e\"}}'")
        return bid, p, link

    with subtest("N45 registration: process kill at each durability boundary"):
        for fp in ["root-before-linkdir-fsync", "root-after-linkdir-fsync", "root-before-autodir-fsync",
                   "root-after-autodir-fsync", "root-after-verify", "journal-after-fsync:ROOT_CREATED"]:
            bid = new_build(); gate(bid); p = output("k" + fp.replace(":", "")[-12:]); link = link_of(bid, p)
            rp(f"register {bid} {p}", fault=fp, expect_kill=True)
            before = status(bid)["records"]
            rep = recover(bid)
            r = root(rep, link)
            assert r["state"] == "created" and auto_target(link) == link, (fp, rep)
            assert rep["state"] == "PLANNING" and rep["realization"] == "uncertain", rep
            assert admission(bid)["state"] == "busy", admission(bid)
            gc = deletable(p)
            assert not gc, fp
            print(f"RESULT N45-kill {fp}: before={' '.join(before)}; after={' '.join(status(bid)['records'])}; protected")

    with subtest("N45 release: process kill at each boundary; admission only after ROOTS_RELEASED"):
        for fp in ["release-before-unlink", "release-after-unlink", "release-after-dir-fsync",
                   "release-before-released", "journal-after-fsync:ROOTS_RELEASED"]:
            bid, p, link = uncertain_resolved("r" + fp.replace(":", "")[-12:])
            recover(bid, fault=fp)
            recs = status(bid)["records"]
            durable_released = "ROOTS_RELEASED" in recs
            adm = admission(bid)
            a = adm["state"]
            if fp == "journal-after-fsync:ROOTS_RELEASED":
                # Killed after the record's fsync, before head.json's
                # update: ROOTS_RELEASED is durable but not yet adopted (the
                # probe opens the journal without startup recovery), so
                # admission stays blocked journal-metadata-degraded until
                # recovery adopts it (R-S slice 4; open only after).
                assert durable_released and a == "blocked" and adm.get("reason") == "journal-metadata-degraded", (fp, recs, adm)
            else:
                assert (a == "open") == durable_released, (fp, recs, a)
            recover(bid)
            assert admission(bid)["state"] == "open" and hv.execute(f"test -L {link}")[0] != 0, fp
            n = len(status(bid)["records"])
            recover(bid)
            assert len(status(bid)["records"]) == n, f"{fp}: repeated recovery wrote records"
            gc = deletable(p)
            assert gc, fp
            print(f"RESULT N45-release-kill {fp}: after kill={' '.join(recs)} admission={a}; after recovery open; collected")

    def hard_stop(cmd, fp, name):
        rp(cmd, fault=fp, extra_env=["STRATA_FAULTPOINT_ACTION=stop"], block=False)
        hv.wait_until_succeeds(f"grep -q 'State:.*T' /proc/$(systemctl show -p MainPID --value {UNIT})/status", timeout=60)
        hv.crash()
        hv.start()
        hv.wait_for_unit("multi-user.target")
        hv.succeed("mkdir -p /run/rootprobe")
        print(f"{name}: hard stop at {fp} done")

    with subtest("N45 hard stops during registration"):
        for fp, guaranteed in [("root-before-linkdir-fsync", False), ("root-after-autodir-fsync", True), ("root-after-verify", True)]:
            bid = new_build(); gate(bid); p = output("h" + fp[-12:]); link = link_of(bid, p)
            hard_stop(f"register {bid} {p}", fp, "reg")
            recs = status(bid)["records"]
            link_present = hv.execute(f"test -L {link}")[0] == 0
            entry = auto_target(link)
            print(f"  after stop at {fp}: records={' '.join(recs)} link={'present' if link_present else 'absent'} auto={entry is not None}")
            assert "ROOT_CREATED" not in recs, recs
            if guaranteed:
                assert link_present and entry == link, f"{fp}: publication fsynced but not durable"
            rep = recover(bid)
            r = root(rep, link)
            gc = deletable(p)
            assert (r["state"] == "created") == (not gc), (r, gc)
            assert r["state"] in ("created", "failed"), r
            print(f"RESULT N45-hardstop {fp}: link_after_stop={link_present} auto_after_stop={entry is not None}; recovered={r['state']}; GC-deletable={gc}")

    with subtest("N45 hard stops during release"):
        for fp, link_must_be_gone, released_durable in [("release-after-unlink", False, False),
                                                         ("release-before-released", True, False),
                                                         ("journal-after-fsync:ROOTS_RELEASED", True, True)]:
            bid, p, link = uncertain_resolved("hr" + fp.replace(":", "")[-10:])
            hard_stop(f"recover {bid}", fp, "rel")
            recs = status(bid)["records"]
            link_present = hv.execute(f"test -L {link}")[0] == 0
            adm = admission(bid)
            a = adm["state"]
            print(f"  after stop at {fp}: records={' '.join(recs)} link={'present' if link_present else 'absent'} admission={adm}")
            if link_must_be_gone:
                assert not link_present, f"{fp}: unlink fsynced but the link came back"
            assert ("ROOTS_RELEASED" in recs) == released_durable or not released_durable, recs
            if released_durable:
                # Durable but not yet adopted (head.json one behind; the
                # probe opens without startup recovery): blocked
                # journal-metadata-degraded until recovery adopts it, then
                # open (R-S slice 4).
                assert "ROOTS_RELEASED" in recs and a == "blocked" and adm.get("reason") == "journal-metadata-degraded", (recs, adm)
            else:
                assert a == "blocked", a
            recover(bid)
            assert admission(bid)["state"] == "open" and hv.execute(f"test -L {link}")[0] != 0
            gc = deletable(p)
            assert gc
            print(f"RESULT N45-hardstop {fp}: link_after_stop={link_present}; admission_after_stop={a}; after recovery open; collected")

    with subtest("N45: unrelated root unchanged and still protecting"):
        assert hv.succeed(f"stat -c '%i %Z %N' {ul}; readlink {AUTO}/{rp(f'autoname {ul}')['name']}") == unrelated_before
        assert not deletable(up)

    hv.fail(f"journalctl -u {UNIT} --no-pager | grep -E 'status=31/SYS'")
  '';
}
