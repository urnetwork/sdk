//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The Worker's remote control, which finds the session of one import.
type testSkillPageHarnesses struct {
	reply      *sidecar.HarnessRemoteReply
	harness    string
	body       string
	operations []string
}

func (self *testSkillPageHarnesses) Call(ctx context.Context, raw json.RawMessage) (any, error) {
	request := &struct {
		Operation string          `json:"operation"`
		Harness   string          `json:"harness"`
		View      string          `json:"view"`
		Body      json.RawMessage `json:"body"`
	}{}
	if err := json.Unmarshal(raw, request); err != nil {
		return nil, err
	}
	self.operations = append(self.operations, request.Operation)
	if request.Operation == "talk_pack" {
		self.harness, self.body = request.Harness, string(request.Body)
		return self.reply, nil
	}
	if request.View != self.reply.View {
		return nil, sidecar.ErrHarnessRpcRefused
	}
	return &sidecar.HarnessRemoteReply{}, nil
}

func (self *testSkillPageHarnesses) Close() {}

// Talk on ur.io says which session the import has, by the core's own check of it, and lets go of the link: the thread
// opens its own. An answer that isn't of this import, or names no cloud computer, opens nothing.
func TestSkillImportTalkOnThePageNamesTheSession(t *testing.T) {
	agent := sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId(), Name: "check"}
	request := `{"input":"check","session":"` + agent.Run.String() + `","review":"` + testSkillPageDigest + `"}`
	for name, change := range map[string]func(reply *sidecar.HarnessRemoteReply){
		"":                    func(reply *sidecar.HarnessRemoteReply) {},
		"another import":      func(reply *sidecar.HarnessRemoteReply) { reply.Agents[0].Name = "other" },
		"another session":     func(reply *sidecar.HarnessRemoteReply) { reply.Agents[0].Run = sidecar.NewId() },
		"another agent":       func(reply *sidecar.HarnessRemoteReply) { reply.Agent = sidecar.NewId().String() },
		"an agent's agent":    func(reply *sidecar.HarnessRemoteReply) { reply.Agents[0].Parent = &agent.Id },
		"no agent":            func(reply *sidecar.HarnessRemoteReply) { reply.Agents = nil },
		"no cloud computer":   func(reply *sidecar.HarnessRemoteReply) { reply.PackTarget = "device:check-2" },
		"a name with a slash": func(reply *sidecar.HarnessRemoteReply) { reply.PackTarget = "enclave:../check" },
		"no name":             func(reply *sidecar.HarnessRemoteReply) { reply.PackTarget = "enclave:" },
	} {
		t.Run(name, func(t *testing.T) {
			harnesses := &testSkillPageHarnesses{reply: &sidecar.HarnessRemoteReply{
				View: sidecar.NewId().String(), Agent: agent.Id.String(), Agents: []sidecar.HarnessManageAgent{agent}, PackTarget: "enclave:check-2",
			}}
			change(harnesses.reply)
			owner := &Sidecar{core: &sidecar.Sidecar{}, ctx: t.Context()}
			owner.SetHarnesses(harnesses)
			talk, err := (&sidecarSkillCoreSource{sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner}}).talk(t.Context(), []byte(request))
			if name == "" {
				connect.AssertEqual(t, nil, err)
				connect.AssertEqual(t, sidecarSkillTalk{agentId: agent.Id.String(), harnessId: "enclave:check-2", runId: agent.Run.String()}, *talk)
				connect.AssertEqual(t, "import:check", harnesses.harness)
				connect.AssertEqual(t, request, harnesses.body)
			} else if err == nil {
				t.Errorf("it opens %+v", *talk)
			}
			// the link of the check never stays
			if !slices.Equal(harnesses.operations, []string{"talk_pack", "unmanage"}) {
				t.Errorf("the harness was asked %q", harnesses.operations)
			}
		})
	}
}

const testSkillPageDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
