# strata.gitops: the Strata controller (M3, ADR-0025). It synchronizes the
# host's configuration repository, verifies commit signatures, evaluates
# the IR of `nixosConfigurations.<node>.config.strata.ir` offline (in a
# separate service without network) and plans
# it against the node through the agent, and applies approved plans
# (ADR-0026).
{
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (lib) mkOption types;
  cfg = config.strata;
  g = cfg.gitops;
  isSSH = lib.hasPrefix "ssh://" g.repository;
  inStore = p: p != null && lib.hasPrefix "/nix/store" (toString p);

  knownHosts = pkgs.writeText "strata-gitops-known-hosts" (lib.concatLines g.knownHosts);
  settings = {
    node = cfg.node.id;
    inherit (g)
      repository
      branch
      trustedSigners
      autoApply
      ;
    intervalSeconds = g.interval;
    evalTimeoutSeconds = g.evalTimeout;
  }
  // lib.optionalAttrs (g.keepDeployments != null) { inherit (g) keepDeployments; }
  // lib.optionalAttrs isSSH {
    knownHostsFile = "${knownHosts}";
    sshKey = "gitops-ssh-key";
  }
  // lib.optionalAttrs (g.httpsTokenFile != null) { token = "gitops-token"; }
  # Host builds (design addendum §13.1, stage 5b-8a): written only with
  # strata.gitops.hostBuild.enable (./host-build.nix). The controller serves
  # the host-build API only with this section, after its startup recovery.
  // lib.optionalAttrs g.hostBuild.enable {
    hostBuild = {
      nixClient = "${config.nix.package.out}/bin/nix";
      nixPackage = "${config.nix.package.out}";
      systemctl = "${config.systemd.package}/bin/systemctl";
    };
  };
  controllerConfig = pkgs.writeText "strata-controller.json" (builtins.toJSON g.settings);
in
{
  imports = [
    ./nix-attest.nix
    ./host-build.nix
  ];

  options.strata.gitops = {
    enable = lib.mkEnableOption "the Strata controller: declarative workloads from a Git repository";

    repository = mkOption {
      type = types.strMatching "(https|ssh)://[^ ]+";
      example = "ssh://git@git.example.org/infra/hv-01.git";
      description = "The host's configuration repository (https:// or ssh://; read only).";
    };
    branch = mkOption {
      type = types.strMatching "[A-Za-z0-9][A-Za-z0-9._/-]{0,199}";
      default = "main";
      description = "Branch to track.";
    };
    sshKeyFile = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "/etc/strata/gitops-key";
      description = ''
        Private SSH key (a read-only deploy key) for an ssh:// repository.
        A file on the host, outside the Nix store; passed to the controller
        with systemd's LoadCredential.
      '';
    };
    knownHosts = mkOption {
      type = types.listOf types.str;
      default = [ ];
      example = [ "git.example.org ssh-ed25519 AAAA..." ];
      description = "known_hosts lines pinning the SSH host key of the repository's server (required for ssh://).";
    };
    httpsTokenFile = mkOption {
      type = types.nullOr types.str;
      default = null;
      description = "File with an access token for an https:// repository (outside the Nix store; LoadCredential).";
    };
    trustedSigners = mkOption {
      type = types.listOf (
        types.strMatching "(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh.com|sk-ecdsa-sha2-nistp256@openssh.com) [A-Za-z0-9+/]+=*( .*)?"
      );
      example = [ "ssh-ed25519 AAAA... alice" ];
      description = ''
        SSH public keys ("TYPE KEY [NAME]") that sign commits. Only a commit
        signed by one of them is evaluated (git commit -S with
        gpg.format=ssh).
      '';
    };
    interval = mkOption {
      type = types.ints.between 10 86400;
      default = 300;
      description = "Seconds between synchronizations (`strata config sync` synchronizes at once).";
    };
    autoApply = mkOption {
      type = types.enum [
        "none"
        "safe"
      ];
      default = "none";
      description = ''
        "none": every plan waits for approval (`strata config apply`).
        "safe": plans without restarts, deletions, restores and
        unreconcilable items are applied without approval (recorded as
        approved by "auto"); the others still wait.
      '';
    };
    keepDeployments = mkOption {
      type = types.nullOr types.ints.positive;
      default = null;
      example = 200;
      description = ''
        How many finished deployment records to keep (the oldest are
        removed). null: keep every record. Plans awaiting approval and
        deployments in progress are never removed.
      '';
    };
    evalTimeout = mkOption {
      type = types.ints.between 10 3600;
      default = 300;
      description = "Seconds one evaluation of the configuration may take.";
    };
    settings = mkOption {
      type = types.attrs;
      internal = true;
      readOnly = true;
      default = settings;
      description = "The controller's configuration (for tests).";
    };
  };

  config = lib.mkIf g.enable {
    assertions = [
      {
        assertion = cfg.agent.enable && cfg.compute.enable;
        message = "strata.gitops requires strata.agent.enable and strata.compute.enable.";
      }
      {
        assertion = g.trustedSigners != [ ];
        message = "strata.gitops.trustedSigners: at least one key is required; unsigned commits are never evaluated.";
      }
      {
        assertion = !isSSH || (g.sshKeyFile != null && g.knownHosts != [ ]);
        message = "strata.gitops: an ssh:// repository needs sshKeyFile and knownHosts (the server's host key).";
      }
      {
        assertion = isSSH -> g.httpsTokenFile == null;
        message = "strata.gitops.httpsTokenFile is for https:// repositories.";
      }
      {
        assertion = !isSSH -> g.sshKeyFile == null;
        message = "strata.gitops.sshKeyFile is for ssh:// repositories.";
      }
      {
        assertion = !(inStore g.sshKeyFile) && !(inStore g.httpsTokenFile);
        message = "strata.gitops: credential files must not be in the Nix store (it is world-readable).";
      }
    ];

    users.users.strata-controller = {
      isSystemUser = true;
      group = "strata-controller";
      # Reaches the agent's API socket. (The agent and the controller
      # authorise callers by this membership in the user database, so the
      # evaluation service, which runs as the same user, is isolated by its
      # sandbox instead: R2, below.)
      extraGroups = [ "strata-operators" ];
      home = "/var/lib/strata-controller";
    };
    users.groups.strata-controller = { };

    # The host's declared kernel (PR 5b, T4 kernel support guard N35): the
    # configured kernel's release, machine and store path, as immutable,
    # root-owned store content. The controller compares it with the running
    # kernel's uname and build-id and with its verified support list; it is
    # a declaration of the configured kernel, not proof of the running one.
    environment.etc."strata/kernel-identity.json".text = builtins.toJSON {
      schema = "strata-kernel-identity/1";
      release = config.boot.kernelPackages.kernel.modDirVersion;
      machine = pkgs.stdenv.hostPlatform.uname.processor;
      package = "${config.boot.kernelPackages.kernel}";
    };

    systemd = {
      sockets.strata-controller = {
        description = "Strata controller local API";
        wantedBy = [ "sockets.target" ];
        socketConfig = {
          ListenStream = "/run/strata/controller.sock";
          SocketUser = "root";
          SocketGroup = "strata-operators";
          SocketMode = "0660";
          DirectoryMode = "0755";
          Service = "strata-controller.service";
        };
      };

      # Evaluation runs in its own service per request (socket activation),
      # with no network: whatever the configuration contains, Nix cannot
      # download anything (ADR-0025). Only the controller may connect.
      sockets.strata-controller-eval = {
        description = "Strata controller evaluation service";
        wantedBy = [ "sockets.target" ];
        socketConfig = {
          ListenStream = "/run/strata/controller-eval.sock";
          SocketUser = "strata-controller";
          SocketGroup = "strata-controller";
          SocketMode = "0600";
          DirectoryMode = "0755";
          Accept = true;
          MaxConnections = 2;
        };
      };

      services."strata-controller-eval@" = {
        description = "Strata controller evaluation (one commit)";
        after = [ "nix-daemon.socket" ];
        path = [
          config.nix.package
          pkgs.git
        ];
        serviceConfig = {
          User = "strata-controller";
          Group = "strata-controller";
          ExecStart = "${lib.getExe' cfg.package "strata-controller"} eval-service --state-dir /var/lib/strata-controller --cache-dir /var/cache/strata-controller-eval --timeout ${toString g.evalTimeout}";
          StandardInput = "socket";
          StandardOutput = "socket";
          StandardError = "journal";
          CacheDirectory = "strata-controller-eval";
          CacheDirectoryMode = "0700";
          UMask = "0077";
          RuntimeMaxSec = g.evalTimeout + 60;
          # Evaluating a NixOS configuration needs memory; bound it.
          MemoryMax = "4G";
          TasksMax = 64;

          # Isolated from Strata's privileged local APIs (5b-8a, R2): it
          # processes repository content, but runs as the controller's user,
          # which the controller and the agent authorise. So it must not
          # reach their sockets, nor start further evaluations through its
          # own: /run/strata is hidden (its connection is an inherited file
          # descriptor; nothing there is opened), and its own PID namespace
          # hides the controller's processes, whose /proc/<pid>/root would
          # otherwise lead back to /run/strata and to the controller's
          # credentials (/run/credentials/strata-controller.service, which
          # systemd's ACL lets this user read on the host; in this unit's
          # own mount namespace it is absent), and which it could signal.
          # Both are checked at runtime by nixos-eval-isolation. The
          # controller's state directory stays readable (same user; read
          # only here): a dedicated evaluator user would separate it.
          InaccessiblePaths = [ "/run/strata" ];
          PrivatePIDs = true;
          PrivateNetwork = true;
          IPAddressDeny = "any";
          # The nix-daemon socket only.
          RestrictAddressFamilies = [ "AF_UNIX" ];
          # The repository is read only.
          ProtectSystem = "strict";
          ProtectHome = true;
          PrivateTmp = true;
          PrivateDevices = true;
          CapabilityBoundingSet = "";
          AmbientCapabilities = "";
          NoNewPrivileges = true;
          ProtectKernelTunables = true;
          ProtectKernelModules = true;
          ProtectKernelLogs = true;
          ProtectControlGroups = true;
          ProtectClock = true;
          ProtectHostname = true;
          ProtectProc = "invisible";
          RestrictNamespaces = true;
          RestrictRealtime = true;
          RestrictSUIDSGID = true;
          LockPersonality = true;
          SystemCallArchitectures = "native";
          SystemCallFilter = [
            "@system-service"
            "~@privileged"
            "~@resources"
          ];
        };
      };

      services.strata-controller = {
        description = "Strata controller (configuration from Git)";
        wantedBy = [ "multi-user.target" ];
        after = [
          "network-online.target"
          "strata-agent.socket"
          "strata-controller-eval.socket"
          "strata-controller.socket"
        ];
        wants = [
          "network-online.target"
          "strata-controller-eval.socket"
        ];
        requires = [ "strata-controller.socket" ];
        path = [
          pkgs.git
          pkgs.openssh
        ];
        serviceConfig = {
          Type = "simple";
          User = "strata-controller";
          Group = "strata-controller";
          ExecStart = "${lib.getExe' cfg.package "strata-controller"} run --config ${controllerConfig} --state-dir /var/lib/strata-controller --credentials %d";
          Restart = "on-failure";
          RestartSec = 10;
          # A stop's SIGTERM goes to the controller only; it ends its own
          # children (the host build client through the executor's
          # shutdown kill, git's process group, nix-store queries). With
          # control-group, systemd also SIGTERMed the build client, which
          # could exit before the controller recorded the shutdown (an
          # ordinary FAILED instead of UNCERTAIN monitor-interrupted:
          # implementation notes, "S8 follow-up: graceful-shutdown /
          # client-exit race"). systemd's SIGKILL (stop timeout, or any
          # process left after the controller exits) still reaches the
          # whole cgroup.
          KillMode = "mixed";
          Sockets = [ "strata-controller.socket" ];
          StateDirectory = "strata-controller";
          StateDirectoryMode = "0700";
          UMask = "0077";
          LoadCredential =
            lib.optional (g.sshKeyFile != null) "gitops-ssh-key:${g.sshKeyFile}"
            ++ lib.optional (g.httpsTokenFile != null) "gitops-token:${g.httpsTokenFile}";

          MemoryMax = "1G";
          TasksMax = 64;

          CapabilityBoundingSet = "";
          AmbientCapabilities = "";
          NoNewPrivileges = true;
          # Git over https/ssh; the agent's and the evaluation service's sockets.
          RestrictAddressFamilies = [
            "AF_UNIX"
            "AF_INET"
            "AF_INET6"
          ];
          ProtectSystem = "strict";
          ProtectHome = true;
          PrivateTmp = true;
          PrivateDevices = true;
          ProtectKernelTunables = true;
          ProtectKernelModules = true;
          ProtectKernelLogs = true;
          ProtectControlGroups = true;
          ProtectClock = true;
          ProtectHostname = true;
          ProtectProc = "invisible";
          RestrictNamespaces = true;
          RestrictRealtime = true;
          RestrictSUIDSGID = true;
          LockPersonality = true;
          SystemCallArchitectures = "native";
          SystemCallFilter = [
            "@system-service"
            "~@privileged"
            "~@resources"
          ];
        };
      };
    };
  };
}
