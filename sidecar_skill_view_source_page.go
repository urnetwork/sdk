//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Finds the session of an import on its cloud computer. The core checks the import, its card and its session as it
// opens a link, which ends here: the thread opens one of its own, to the harness and the run that this answers.
func (self *sidecarSkillCoreSource) talk(ctx context.Context, request []byte) (*sidecarSkillTalk, error) {
	talk := &sidecar.ProgramImportTalk{}
	if json.Unmarshal(request, talk) != nil || talk.Input == "" || talk.Session == "" {
		return nil, errSidecarHarnessRequest
	}
	caller, err := self.owner.harnessCaller(self)
	if err != nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	view := &sidecarManagedHarness{name: "import:" + talk.Input, session: talk.Session, pack: true}
	reply, err := caller.open(ctx, view, "talk_pack", json.RawMessage(request))
	if err != nil {
		return nil, sidecarProgramsActed(err)
	}
	view.handle = reply.View
	// it only lets go of the link, the session goes on
	defer caller.call(ctx, view, "unmanage", nil)
	name, isEnclave := strings.CutPrefix(reply.PackTarget, SidecarHarnessEnclave+":")
	if !isEnclave || name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, "/\\\r\n\x00") || len(reply.Agents) != 1 {
		return nil, errSidecarHarnessAgent
	}
	agent := reply.Agents[0]
	if agent.Id.String() != reply.Agent || agent.Run.String() != talk.Session || agent.Name != talk.Input || agent.Parent != nil || caller.isHere(agent.Id) {
		return nil, errSidecarHarnessAgent
	}
	return &sidecarSkillTalk{agentId: reply.Agent, harnessId: reply.PackTarget, runId: talk.Session}, nil
}
