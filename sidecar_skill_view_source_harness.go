//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
)

// Opens the session of an import in the bot's harness, which must still be the
// bot's once it is open.
func (self *sidecarSkillCoreSource) talk(ctx context.Context, request []byte) (*sidecarSkillTalk, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	agentId, err := harness.TalkPack(string(request))
	if err != nil {
		return nil, sidecarProgramsActed(err)
	}
	if self.owner.botHarness() != harness {
		return nil, errSidecarReview
	}
	return &sidecarSkillTalk{agentId: agentId}, nil
}
