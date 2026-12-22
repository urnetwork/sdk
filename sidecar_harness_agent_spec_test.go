//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A remote agent starts with the tools, instructions and run budget its person set. A spec the daemon cannot hold the
// agent to, a budget by day or month, is refused before anything is sent: an agent never starts with more than its
// person chose.
func TestSidecarHarnessRemoteAgentKeepsItsSpec(t *testing.T) {
	sent := []*sidecar.HarnessAgentParams{}
	agent, run := sidecar.NewId(), sidecar.NewId()
	backend := &sidecarHarnessSpecBackend{answer: func(method string, params any, result any) error {
		if method != sidecarControlMethodHarnessAgent {
			return errors.New("unexpected fixture control method")
		}
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		read := &sidecar.HarnessAgentParams{}
		if err := json.Unmarshal(encoded, read); err != nil {
			return err
		}
		sent = append(sent, read)
		reply := result.(*sidecarControlHarnessAgentReply)
		reply.Agent, reply.Run, reply.Name, reply.Created = agent.String(), run.String(), "fix", true
		return nil
	}}
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{`{"model":"m","budget":{"day":1}}`, `{"model":"m","tools":["read"],"budget":{"month":1}}`} {
		if _, err := view.NewAgent(spec); !errors.Is(err, errSidecarHarnessRemoteUnbuilt) || len(sent) != 0 {
			t.Fatalf("%s: %v after %d calls", spec, err, len(sent))
		}
	}
	if _, err := view.NewAgent(`{"model":"m","name":"fix","tools":["read"],"instructions":"Fix the test.","budget":{"run":0.25}}`); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || !slices.Equal(sent[0].Tools, []string{"read"}) || sent[0].Instructions != "Fix the test." || sent[0].RunBudgetUsd != "0.25" || sent[0].Name != "fix" {
		t.Fatalf("the daemon was sent %+v", sent)
	}
}

// A remote backend whose control calls a function answers.
type sidecarHarnessSpecBackend struct {
	sidecarBackend
	answer func(method string, params any, result any) error
}

// See sidecarBackend.
func (self *sidecarHarnessSpecBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.answer(method, params, result)
}
