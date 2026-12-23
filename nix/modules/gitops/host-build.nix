# strata.gitops.hostBuild: the controller's host-build API (design addendum
# §13, stage 5b-8a). Off by default. When enabled, the controller's
# configuration gets its `hostBuild` section (./default.nix) and the
# controller serves the host-build routes after its startup recovery.
# Building never activates, switches or reboots anything.
{ config, lib, ... }:
let
  g = config.strata.gitops;
in
{
  options.strata.gitops.hostBuild.enable = lib.mkEnableOption ''
    the controller's host-build API (`strata host build`, `history`, `show`,
    `resolve`, `recover-root`): building the host's NixOS system for the
    current target without activating it. Requires
    `strata.gitops.nixAttestation.enable`'';

  config = lib.mkIf g.hostBuild.enable {
    assertions = [
      {
        assertion = g.enable;
        message = "strata.gitops.hostBuild.enable requires strata.gitops.enable (host builds are the controller's).";
      }
      {
        assertion = g.nixAttestation.enable;
        message = "strata.gitops.hostBuild.enable requires strata.gitops.nixAttestation.enable (a build needs the attested Nix daemon).";
      }
    ];
  };
}
