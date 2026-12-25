//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The person's grants, kept in memory.
type testSidecarSupportAuto struct {
	stateLock sync.Mutex
	grants    []*sidecar.SupportAutoGrant
}

func (self *testSidecarSupportAuto) SupportAutoGrants(ctx context.Context) ([]*sidecar.SupportAutoGrant, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.grants, nil
}

func (self *testSidecarSupportAuto) ChangeSupportAutoGrants(ctx context.Context, change func(grants []*sidecar.SupportAutoGrant) []*sidecar.SupportAutoGrant) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.grants = change(self.grants)
	return nil
}

func (self *testSidecarSupportAuto) SupportAgentRefKey(ctx context.Context) (*sidecar.SupportAgentRefKey, error) {
	return nil, sidecar.ErrSupportAutoUnavailable
}

func (self *testSidecarSupportAuto) SupportAutoAgent(name string) (sidecar.Id, error) {
	return sidecar.Id{}, sidecar.ErrSupportAutoAgent
}

func (self *testSidecarSupportAuto) SupportAutoAgentRevoked(agentId sidecar.Id) (bool, error) {
	return false, nil
}

func (self *testSidecarSupportAuto) SupportAutoSelf() (sidecar.Id, error) {
	return sidecar.Id{5}, nil
}

// The disclosure as its person acknowledged it.
type testSidecarSupportDisclosure struct{}

func (self testSidecarSupportDisclosure) SupportDisclosure() (*sidecar.SupportDisclosureState, error) {
	return &sidecar.SupportDisclosureState{Current: 1, Acknowledged: 1}, nil
}

// Automatic reports turn on and off through the local core, off until then.
func TestSidecarSupportAutomaticReportsLocal(t *testing.T) {
	local := newTestSupportEnrolledSidecarWith(t, func(settings *sidecar.SupportSettings) { settings.ServiceEnabled = true })
	client, err := local.Core().Support()
	if err != nil {
		t.Fatal(err)
	}
	auto := &testSidecarSupportAuto{}
	client.SetSources(&sidecar.SupportSources{
		Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true}, Auto: auto, Disclosures: testSidecarSupportDisclosure{},
	})
	support := local.Support()
	off := `{"v":1,"on":false,"agents":[],"network":true,"network_agents":true,"default_days":30,"max_days":90}`
	if view, err := support.AutomaticReports(); err != nil || view != off {
		t.Fatalf("at first: %s, %v", view, err)
	}
	viewJson, err := support.SetAutomaticReports(`{"on":true,"days":7}`)
	view := &sidecar.SupportAutoView{}
	if err != nil || json.Unmarshal([]byte(viewJson), view) != nil || !view.On || view.ExpiresMillis-view.GrantedMillis != 7*24*60*60*1000 {
		t.Fatalf("on: %s, %v", viewJson, err)
	}
	if view, err := support.SetAutomaticReports(`{"on":false}`); err != nil || view != off {
		t.Fatalf("off: %s, %v", view, err)
	}
	if _, err := support.SetAutomaticReports(`{"on":true,"days":91}`); err == nil {
		t.Fatal("a grant past the most days")
	}
	// the preview asks the grants' source for this sidecar's reference, and answers its refusal
	if preview, err := support.PreviewAutomaticReports(""); err == nil {
		t.Fatalf("a preview with no config: %s", preview)
	}
}

// The remote backend calls the daemon's methods, the change alone confirmed.
func TestSidecarSupportAutomaticReportsRemote(t *testing.T) {
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportAuto:    &sidecar.SupportAutoView{V: 1, On: true, Agents: []*sidecar.SupportAutoAgentView{}},
		sidecarControlMethodSupportAutoSet: &sidecar.SupportAutoView{V: 1, Agents: []*sidecar.SupportAutoAgentView{}},
		sidecarControlMethodSupportAutoPreview: &sidecar.SupportAutoPreview{V: 1, Reports: []*sidecar.SupportReportBody{
			{Report: &sidecar.SupportReportFields{Component: "app", Code: "failed"}},
		}},
	})
	support := (&Sidecar{remote: daemon}).Support()
	if view, err := support.AutomaticReports(); err != nil || !strings.Contains(view, `"on":true`) {
		t.Fatalf("the view: %s, %v", view, err)
	}
	if call := daemon.last(t); call.method != sidecarControlMethodSupportAuto || call.confirmed || testSupportParamsOf(t, call).Network != "the paired network" {
		t.Fatalf("it called %+v", call)
	}
	for request, want := range map[string]sidecarControlSupportParams{
		`{"on":true,"agent":"release-bot","days":7}`: {Auto: "on", Agent: "release-bot", Days: 7},
		`{"on":false}`:                {Auto: "off"},
		`{"on":true,"indexer":true}`:  {Auto: "on", Indexer: true},
		`{"on":false,"indexer":true}`: {Auto: "off", Indexer: true},
	} {
		if _, err := support.SetAutomaticReports(request); err != nil {
			t.Fatal(err)
		}
		call := daemon.last(t)
		if took := testSupportParamsOf(t, call); call.method != sidecarControlMethodSupportAutoSet || !call.confirmed ||
			took.Auto != want.Auto || took.Agent != want.Agent || took.Days != want.Days || took.Indexer != want.Indexer {
			t.Fatalf("%s called %+v confirmed %v", request, took, call.confirmed)
		}
	}
	if preview, err := support.PreviewAutomaticReports("app.failed"); err != nil || !strings.Contains(preview, `"code":"failed"`) {
		t.Fatalf("the preview: %s, %v", preview, err)
	}
	if call := daemon.last(t); call.method != sidecarControlMethodSupportAutoPreview || call.confirmed || testSupportParamsOf(t, call).Code != "app.failed" {
		t.Fatalf("it called %+v", call)
	}
}
