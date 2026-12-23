package hostbuild

// Refusal codes: the authoritative list in code, matching the table in
// host-build-design-addendum.md §13.1. Every refusal happens before
// BUILDING (no Nix build client has started) and is reported in the API's
// `code` field. A refusal is never a build outcome: it is not SUCCEEDED,
// FAILED or UNCERTAIN, and not a classification by Classify.
//
// RefusedSchema (derivation.go), RefusalBusy and RefusalOrphanBuild
// (admission.go) are defined next to the code that produces them.
const (
	RefusedTargetState      = "refused-target-state"
	RefusedStale            = "stale"
	RefusedNetwork          = "refused-network"
	RefusedInputUnprotected = "refused-input-unprotected"
	RefusedNixVersion       = "refused-nix-version"
	RefusedPlanMismatch     = "refused-plan-mismatch"
	RefusedConfiguration    = "refused-configuration"
)

// RefusalCodes returns every refusal code, in §13.1 order.
func RefusalCodes() []string {
	return []string{
		RefusalBusy, RefusalOrphanBuild, RefusedTargetState, RefusedStale,
		RefusedSchema, RefusedNetwork, RefusedInputUnprotected, RefusedNixVersion,
		RefusedPlanMismatch, RefusedConfiguration,
	}
}
