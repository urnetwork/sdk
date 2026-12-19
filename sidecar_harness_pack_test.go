//go:build !ios_extension && !js && !sidecar_http

// Only a registered current import may reach a managed personal session.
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
	card       *sidecar.ProgramImportProgress
	reads      int
	opens      int
	watches    int
}

// Use the paired network for the read and the subsequent attachment.
func (self *testTalkBackend) network() string { return "example" }

// Emulate only a personal list, a scoped watch and their cleanup.
func (self *testTalkBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	if method == sidecar.DaemonMethodPackList {
		r, ok := params.(*sidecar.ProgramPackRequest)
		if !ok || r.Input != self.request.Input || confirmed || r.Network != "example" {
			self.unexpected = true
			return sidecar.ErrHarnessRpcRefused
		}
		self.reads++
		*result.(*[]*sidecar.ProgramImportProgress) = []*sidecar.ProgramImportProgress{self.card}
		return nil
	}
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

// The paired grant can select an exact session but cannot upgrade it.
func TestSidecarHarnessTalkPack(t *testing.T) {
	agent := sidecar.HarnessManageAgent{Name: "sample", Model: "personal", Id: sidecar.NewId(), Run: sidecar.NewId()}
	request := sidecar.ProgramImportTalk{Input: agent.Name, Session: agent.Run.String(), Review: sidecar.ProgramSha256{2}}
	card := testPackCard()
	card.Live.Talk = true
	card.Live.TalkSession = request.Session
	card.Live.TalkReview = &request.Review
	backend := &testTalkBackend{request: request, agent: agent, view: sidecar.NewId().String(), card: card}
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
	if backend.reads != 1 || backend.opens != 1 || backend.watches != 1 || backend.unexpected {
		t.Fatal("Talk triggered another effect")
	}
}

// Stale reviews fail before any attachment. A replacement agent or model
// in the daemon's reply never earns a watch or a usable personal route.
func TestSidecarHarnessTalkPackRefusals(t *testing.T) {
	agent := sidecar.HarnessManageAgent{Name: "sample", Model: "personal", Id: sidecar.NewId(), Run: sidecar.NewId()}
	req := sidecar.ProgramImportTalk{Input: "sample", Session: agent.Run.String(), Review: sidecar.ProgramSha256{2}}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	card := testPackCard()
	card.Live.Talk = true
	card.Live.TalkReview = &req.Review
	card.Live.TalkSession = sidecar.NewId().String()
	b := &testTalkBackend{request: req, agent: agent, view: sidecar.NewId().String(), card: card}
	h := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: b}, nil, &sidecarHarnessHost{}, nil)
	refused := func(body string) {
		t.Helper()
		if got, err := h.TalkPack(body); err == nil || got != "" {
			t.Fatal("unverified route", got, err)
		}
	}
	refused(`{"input":"other",` + string(raw[1:]))
	if b.reads != 0 {
		t.Fatal("duplicate action sent")
	}
	refused(string(raw))
	card.Live.TalkSession = req.Session
	card.Live.TalkReview = &sidecar.ProgramSha256{1}
	refused(string(raw))
	card.Live.TalkReview = &req.Review
	card.Live.Talk = false
	refused(string(raw))
	if b.opens != 0 || b.reads != 3 {
		t.Fatal("opened a stale or withdrawn offer")
	}
	card.Live.Talk = true
	b.agent.Model = "changed"
	refused(string(raw))
	b.agent.Model = "personal"
	b.agent.Run = sidecar.NewId()
	refused(string(raw))
	if b.opens != 2 || b.watches != 0 || b.unexpected {
		t.Fatal("another session attached")
	}
}
