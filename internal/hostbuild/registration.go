package hostbuild

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// GCRootsDir is the controller's root directory (§11.1, `<gcroots>`).
const GCRootsDir = "/var/lib/strata-controller/gcroots"

var (
	// buildIDPattern is `hb-<YYYYMMDDTHHMMSSZ>-<6 hex>` (§12.1).
	buildIDPattern = regexp.MustCompile(`^hb-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)
	// storePathPattern is Nix's store-path grammar (§5.3 guard 1).
	storePathPattern = regexp.MustCompile(`^/nix/store/[0-9abcdfghijklmnpqrsvwxyz]{32}-[0-9A-Za-z+._?=-]+$`)
)

// ValidBuildID reports whether id has the build ID form.
func ValidBuildID(id string) bool { return buildIDPattern.MatchString(id) }

// ValidStorePath reports whether p matches Nix's store-path grammar.
func ValidStorePath(p string) bool { return storePathPattern.MatchString(p) }

// BuildRootLink is the build root link of a build (§11.1).
func BuildRootLink(id string) string { return GCRootsDir + "/builds/" + id }

// RegisteredRoot is the part of a build's immutable registration
// (`registration.json`, §12.1) that fixes its expected build root: the build
// ID the registration was written for and the exact expected output path.
type RegisteredRoot struct {
	BuildID string
	OutPath string
}

// ErrRegistration reports registration data that can't provide the
// expected root values; the build can't be classified from it (fail closed).
var ErrRegistration = errors.New("registration does not provide the expected root")

// ExpectedRoot derives the expected root values for the build being
// classified from its registration only. The evidence producer fills
// Evidence.Root.Link and Root.Path from this result and never from the
// observations (output.printedRoot, output.readlink, the link on disk) that
// SC8 and SC10 validate against it. Root.Verified is left unset: it is an
// observation, recorded separately.
func ExpectedRoot(buildID string, reg RegisteredRoot) (Root, error) {
	switch {
	case !ValidBuildID(buildID):
		return Root{}, fmt.Errorf("%w: invalid build ID %q", ErrRegistration, buildID)
	case reg.BuildID == "":
		return Root{}, fmt.Errorf("%w: no build ID recorded", ErrRegistration)
	case reg.BuildID != buildID:
		return Root{}, fmt.Errorf("%w: registration is for build %q, not %q", ErrRegistration, reg.BuildID, buildID)
	case !validOutputPath(reg.OutPath):
		return Root{}, fmt.Errorf("%w: invalid output path %q", ErrRegistration, reg.OutPath)
	}
	return Root{Link: BuildRootLink(buildID), Path: reg.OutPath}, nil
}

// validOutputPath: a store path that isn't a derivation.
func validOutputPath(p string) bool {
	return ValidStorePath(p) && !strings.HasSuffix(p, ".drv")
}

// validExpectedRoot checks the form of recorded expected root values: a
// build root link of a well-formed build ID and an output store path.
func validExpectedRoot(r *Root) bool {
	id, ok := strings.CutPrefix(r.Link, GCRootsDir+"/builds/")
	return ok && ValidBuildID(id) && validOutputPath(r.Path)
}
