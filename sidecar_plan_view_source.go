//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_plan_view_source.go -- the plan of a program's run, on whichever of
// the member's devices it runs.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

type sidecarProgramPlanSource struct {
	sidecarViewMember
	programs  *SidecarPrograms
	programId string
	runId     string
}

func newSidecarProgramPlanSource(owner *Sidecar, api *Api, programId string, runId string) sidecarPlanSource {
	return &sidecarProgramPlanSource{
		sidecarViewMember: newSidecarViewMember(owner, api),
		programs:          owner.Programs(),
		programId:         programId,
		runId:             runId,
	}
}

type sidecarProgramPlanFollower struct {
	source *sidecarProgramPlanSource
	ctx    context.Context
	told   func(encoded []byte, err error)
	// the revision of the last plan told
	revision int64
}

// The program did something: its page has the plan of the run it shows.
func (self *sidecarProgramPlanFollower) OnStatus(statusJson string) {
	encoded, err := self.source.programs.showWithCtx(self.ctx, self.source.programId)
	if self.ctx.Err() != nil {
		return
	}
	var page sidecarJsonObject
	if err == nil {
		page = newSidecarJsonObject([]byte(encoded))
	}
	self.revision = max(self.revision, sidecarPlanRevision(page.object("work")))
	self.told(sidecarProgramPlanState(page, self.source.runId, self.revision), nil)
}

func (self *sidecarProgramPlanSource) follow(told func(encoded []byte, err error)) (Sub, error) {
	ctx, cancel := context.WithCancel(self.programs.ctx())
	sub, err := self.programs.Subscribe(self.programId, &sidecarProgramPlanFollower{source: self, ctx: ctx, told: told})
	if err != nil {
		cancel()
		return nil, sidecarProgramsReadError(err)
	}
	return newSub(func() {
		cancel()
		sub.Close()
	}), nil
}

func (self *sidecarProgramPlanSource) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	object := newSidecarJsonObject(query)
	object.setText("run", self.runId)
	encoded, err := self.programs.itemsWithCtx(ctx, self.programId, string(object.encode()))
	// a daemon's refusal is its message, which begins with the id
	var refusal *sidecarControlError
	if errors.Is(err, sidecar.ErrProgramItemsElsewhere) || errors.As(err, &refusal) && strings.HasPrefix(refusal.Message, sidecarPlanItemsElsewhere+":") {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: sidecarPlanItemsElsewhere}
	}
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return newSidecarJsonObject([]byte(encoded))["page"], nil
}

// A program's page has no earlier goals of its run.
func (self *sidecarProgramPlanSource) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	return []byte(`{"goals":[]}`), nil
}
