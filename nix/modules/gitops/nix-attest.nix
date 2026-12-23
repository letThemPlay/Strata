# strata.gitops.nixAttestation: the nix-daemon configuration attestation of
# PR 5b (docs/architecture/host-build-design-addendum.md §10, stage 5b-5).
#
# A drop-in on nix-daemon.service runs `strata-host nix-attest` as root
# after the daemon has executed its binary (Type=exec, ExecStartPost), and
# withdraws the attestation when the daemon stops (ExecStopPost). The file
# /run/strata-nix-attest/config.json (root:strata-controller 0640) carries
# only allowlisted, derived values bound to the daemon invocation. Both
# commands are prefixed with `-`: a failed producer never stops the daemon;
# it leaves no attestation, and the controller refuses.
#
# Nothing uses the attestation yet: host builds are not enabled (5b-8).
# Enabling this changes nix-daemon.service's Type from simple to exec, and
# grants the controller nothing in Nix: it stays an untrusted client.
{
  config,
  lib,
  ...
}:
let
  cfg = config.strata;
  a = cfg.gitops.nixAttestation;
  strataHost = lib.getExe' cfg.package "strata-host";
  # nix-daemon.service runs `${config.nix.package.out}/bin/nix-daemon`
  # (nixpkgs nix.nix: nixPackage = cfg.package.out), which is not always
  # the package's default output path.
  # The configured package as NixOS uses it (nix.nix: cfg.package.out). It
  # may be a wrapper: the producer and reader resolve the daemon's binary
  # as realpath(<package>/bin/nix) and require ExecStart to name that
  # binary's package ([D] VM: the pinned nix is such a wrapper).
  produce = "${strataHost} nix-attest --nix-package ${config.nix.package.out} --systemctl ${config.systemd.package}/bin/systemctl --dir ${a.directory}";
in
{
  options.strata.gitops.nixAttestation = {
    enable = lib.mkEnableOption ''
      the nix-daemon configuration attestation (experimental, PR 5b; read
      by host builds, strata.gitops.hostBuild.enable)
    '';
    directory = lib.mkOption {
      type = lib.types.str;
      default = "/run/strata-nix-attest";
      readOnly = true;
      description = "Where the attestation is published (root:strata-controller 0750).";
    };
  };

  config = lib.mkIf a.enable {
    assertions = [
      {
        assertion = cfg.gitops.enable;
        message = "strata.gitops.nixAttestation requires strata.gitops.enable (the strata-controller group reads it).";
      }
      {
        assertion = config.nix.enable;
        message = "strata.gitops.nixAttestation requires nix.enable (it attests nix-daemon.service).";
      }
    ];

    systemd.tmpfiles.rules = [ "d ${a.directory} 0750 root strata-controller -" ];

    systemd.services.nix-daemon.serviceConfig = {
      # ExecStartPost only after the main process has executed its binary
      # (systemd semantics; [D] K3).
      Type = "exec";
      ExecStartPost = [ "-${produce}" ];
      ExecStopPost = [ "-${produce} --invalidate" ];
    };
  };
}
