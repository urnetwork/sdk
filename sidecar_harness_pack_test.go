//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A confirmed paired caller can open and watch the current session.
// Count every dispatch to detect an implicit prompt, start or generic attach.
type testTalkBackend struct {
	sidecarBackend
	lock       sync.Mutex
	request    sidecar.ProgramImportTalk
	agent      sidecar.HarnessManageAgent
	view       string
	unexpected bool
	opens      int
	watches    int
}

func (self *testTalkBackend) network() string { return "example" }

func (self *testTalkBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	p, ok := params.(*sidecar.HarnessRemoteParams)
	if !ok || !confirmed || method != sidecar.HarnessDaemonMethodRemote || p.Network != "example" {
		self.unexpected = true
		return sidecar.ErrHarnessRpcRefused
	}
	if p.Operation == "talk_pack" {
		var got sidecar.ProgramImportTalk
		if p.View != "" || p.Harness != "import:sample" || json.Unmarshal(p.Body, &got) != nil || got != self.request {
			return sidecar.ErrHarnessRpcRefused
		}
		self.opens++
		reply := result.(*sidecar.HarnessRemoteReply)
		reply.Agent, reply.View, reply.PackTarget = self.agent.Id.String(), self.view, "enclave:sample-2"
		reply.Agents = []sidecar.HarnessManageAgent{self.agent}
		return nil
	}
	if p.View == self.view && p.Harness == "enclave:sample-2" {
		switch p.Operation {
		case "watch":
			var opts sidecar.HarnessWatchOptions
			if json.Unmarshal(p.Body, &opts) != nil || len(opts.Agents) != 1 || opts.Agents[0] != self.agent.Id.String() {
				return sidecar.ErrHarnessRpcRefused
			}
			self.watches++
			return nil
		case "unmanage", "events":
			return nil
		}
	}
	self.unexpected = true
	return sidecar.ErrHarnessRpcRefused
}

func TestSidecarHarnessTalkPack(t *testing.T) {
	agent := sidecar.HarnessManageAgent{Name: "sample", Id: sidecar.NewId(), Run: sidecar.NewId()}
	request := sidecar.ProgramImportTalk{Input: agent.Name, Session: agent.Run.String(), Review: sidecar.ProgramSha256{2}}
	backend := &testTalkBackend{request: request, agent: agent, view: sidecar.NewId().String()}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	for _, bad := range []string{"{}", `{"input":"sample","harness":"enclave:sample"}`} {
		if _, err := view.TalkPack(bad); err == nil {
			t.Fatal("unbound target")
		}
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	id, err := view.TalkPack(string(data))
	if err != nil || id != agent.Id.String() {
		t.Fatal("current target", err)
	}
	if _, err := view.Attach("enclave:sample-2", request.Session); err == nil {
		t.Fatal("route upgrade")
	}
	view.Unmanage("enclave:sample-2")
	backend.lock.Lock()
	defer backend.lock.Unlock()
	if backend.opens != 1 || backend.watches != 1 || backend.unexpected {
		t.Fatal("Talk triggered another effect")
	}
}
