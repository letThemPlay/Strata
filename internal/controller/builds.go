package controller

// Host builds (design addendum §13): the controller's side of
// internal/buildctl. The API routes are registered only when the
// configuration enables host builds and their startup recovery completed
// (§13.1 "Enablement", stage 5b-8a).

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// buildSource adapts the controller to buildctl.Source.
type buildSource struct{ c *Controller }

func targetRefusal(err error) error {
	switch {
	case errors.Is(err, ErrStale):
		return &buildctl.Refusal{Code: hostbuild.RefusedStale, Reason: strings.TrimPrefix(err.Error(), ErrStale.Error()+": ")}
	case errors.Is(err, ErrTargetState):
		return &buildctl.Refusal{Code: hostbuild.RefusedTargetState, Reason: strings.TrimPrefix(err.Error(), ErrTargetState.Error()+": ")}
	}
	return err
}

func toBuildTarget(s TargetSnapshot) buildctl.Target {
	return buildctl.Target{
		Epoch: s.Epoch, Generation: s.Generation, Commit: s.Commit, Pinned: s.Pinned,
		Repository: s.Repository, Branch: s.Branch, Node: s.Node, LastApplied: s.LastApplied,
	}
}

func (b buildSource) Target() (buildctl.Target, error) {
	s, err := b.c.TargetSnapshot()
	if err != nil {
		return buildctl.Target{}, targetRefusal(err)
	}
	return toBuildTarget(s), nil
}

func (b buildSource) Evaluation(client string) (buildctl.Evaluation, error) {
	ev, err := b.c.PlanningEvaluation(client)
	if err != nil {
		return buildctl.Evaluation{}, err
	}
	return buildctl.Evaluation{
		Commit: ev.Source.Commit, Tree: ev.Source.Tree, FlakeLock: ev.Source.FlakeLock, Node: ev.Source.Node,
		EvaluationTarget: ev.Source.Target, DrvPath: ev.DrvPath, OutPath: ev.OutPath, NixClient: ev.NixClient,
	}, nil
}

func (b buildSource) FinalCheck(ctx context.Context, want buildctl.Target, fn func() error) error {
	snap := TargetSnapshot{
		Epoch: want.Epoch, Generation: want.Generation, Commit: want.Commit, Pinned: want.Pinned,
		Repository: want.Repository, Branch: want.Branch, Node: want.Node, LastApplied: want.LastApplied,
	}
	return targetRefusal(b.c.FinalCheck(ctx, snap, fn))
}

// BuildSource returns the controller as buildctl's Source.
func (c *Controller) BuildSource() buildctl.Source { return buildSource{c: c} }

// buildError maps buildctl errors to HTTP replies (§13.1 Errors: the
// refusal code in `code`).
func buildError(err error) (int, string) {
	var r *buildctl.Refusal
	switch {
	case errors.As(err, &r) && r.Code == "invalid":
		return 400, r.Code
	case errors.As(err, &r) && (r.Code == buildctl.CodeInterrupted || r.Code == buildctl.CodeUnavailable):
		// A controller shutdown (D6; build creation, Increment 22):
		// interrupted (RESOLVE_INTERRUPTED, nothing established) or not
		// accepted (nothing started or written). Retry after the restart.
		return 503, r.Code
	case errors.Is(err, buildctl.ErrDetached):
		// The request ended before its resolve did (client disconnect):
		// the resolve continues; this reply is for the audit line.
		return 503, "detached"
	case errors.Is(err, buildctl.ErrNotAccepted):
		// The request had ended before its acceptance (a resolve or a
		// build's creation): nothing was started or written.
		return 503, "not-accepted"
	case errors.As(err, &r):
		return 409, r.Code
	case errors.Is(err, buildctl.ErrNotFound), errors.Is(err, ErrUnknownNode):
		return 404, "not_found"
	}
	return 500, "internal"
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func gitID(s string) bool { return len(s) == 40 && strings.Trim(s, "0123456789abcdef") == "" }
