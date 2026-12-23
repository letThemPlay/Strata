package controller

import (
	"fmt"
	"testing"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// TestBuildErrorShutdown: the shutdown outcomes of a resolve (D6) and a
// build's creation (Increment 22) are 503 with their code, never a 409
// refusal or a 500.
func TestBuildErrorShutdown(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		kind string
	}{
		{&buildctl.Refusal{Code: buildctl.CodeUnavailable, Reason: "shutting down"}, 503, "unavailable"},
		{&buildctl.Refusal{Code: buildctl.CodeInterrupted, Reason: "interrupted"}, 503, "interrupted"},
		{buildctl.ErrNotAccepted, 503, "not-accepted"},
		{fmt.Errorf("create: %w", buildctl.ErrNotAccepted), 503, "not-accepted"},
		{buildctl.ErrDetached, 503, "detached"},
		{&buildctl.Refusal{Code: hostbuild.RefusalBusy, Reason: "in progress"}, 409, hostbuild.RefusalBusy},
		{&buildctl.Refusal{Code: "invalid", Reason: "bad"}, 400, "invalid"},
		{fmt.Errorf("disk full"), 500, "internal"},
	} {
		if code, kind := buildError(tc.err); code != tc.code || kind != tc.kind {
			t.Errorf("%v: %d %s, want %d %s", tc.err, code, kind, tc.code, tc.kind)
		}
	}
}
