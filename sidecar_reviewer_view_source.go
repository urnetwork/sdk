//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_reviewer_view_source.go -- the reviewers of this device's core or its
// daemon, and of the core in ur.io's page Worker. A member's settings need no
// open bot.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

type sidecarReviewerCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
}

func newSidecarReviewerSource(owner *Sidecar, api *Api) sidecarReviewerSource {
	return &sidecarReviewerCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
	}
}

// One call of the daemon about reviewers.
func sidecarDaemonReviewer[T any](ctx context.Context, remote sidecarBackend, params *sidecar.HarnessReviewerParams) (*T, error) {
	return sidecarDaemonCall[T](ctx, remote, sidecar.HarnessDaemonMethodReviewer, true, func(network string) any {
		asked := *params
		asked.Network = network
		return &asked
	})
}

// What a screen reads of an answer, or of the error in its place.
func sidecarSettingAnswer(value any, err error) ([]byte, error) {
	if err != nil {
		return nil, sidecarHarnessMemoryError(err)
	}
	return json.Marshal(value)
}

func (self *sidecarReviewerCoreSource) reviewers(ctx context.Context) ([]byte, error) {
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		reviewers, err := core.HarnessReviewers(ctx)
		return sidecarSettingAnswer(reviewers, err)
	case remote != nil:
		reviewers, err := sidecarDaemonReviewer[sidecar.HarnessReviewers](ctx, remote, &sidecar.HarnessReviewerParams{Read: true})
		return sidecarSettingAnswer(reviewers, err)
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarReviewerCoreSource) program(ctx context.Context, programId string) ([]byte, error) {
	return sidecarProgramsAnswer(self.owner.Programs().showWithCtx(ctx, programId))
}

func (self *sidecarReviewerCoreSource) quote(ctx context.Context, target sidecarReviewerTarget, model string) ([]byte, error) {
	params := &sidecar.HarnessReviewerParams{Agent: target.agent, Program: target.program, Model: model, Inspect: true, Template: target.isDraft}
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil && target.isDraft:
		preview, err := core.HarnessReviewerTemplatePreview(ctx, model)
		return sidecarSettingAnswer(preview, err)
	case core != nil:
		preview, err := core.HarnessReviewerPreview(ctx, params)
		return sidecarSettingAnswer(preview, err)
	case remote != nil:
		preview, err := sidecarDaemonReviewer[sidecar.HarnessReviewerPreview](ctx, remote, params)
		return sidecarSettingAnswer(preview, err)
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarReviewerCoreSource) setReviewer(ctx context.Context, target sidecarReviewerTarget, model string, quote string) error {
	params := &sidecar.HarnessReviewerParams{Agent: target.agent, Program: target.program, Model: model, Quote: quote}
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		return core.SetHarnessReviewer(ctx, params, true)
	case remote != nil:
		_, err := sidecarDaemonReviewer[json.RawMessage](ctx, remote, params)
		return err
	}
	return &sidecarReadError{state: SidecarReadUnavailable}
}
