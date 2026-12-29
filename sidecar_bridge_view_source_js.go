//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_bridge_view_source_js.go -- Account › Bridge on ur.io, over the core of
// the page's Worker: the network's lists to read (sidecar_bridge_page.go). The page
// publishes nothing of itself, so listeners:publish is never asked for. What is changed
// here is the network's policy, by a rule, and the person's enclaves, each confirmed by
// the person's passkey.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// See sidecarBridgeSource.
type sidecarBridgePageSource struct {
	*sidecarBridgeHoldReads
	*sidecarBridgeEnclaveActs
	*sidecarBridgeKeyActs
	owner *Sidecar
}

func newSidecarBridgeViewSource(owner *Sidecar, api *Api) *sidecarBridgePageSource {
	self := &sidecarBridgePageSource{owner: owner}
	self.sidecarBridgeHoldReads = newSidecarBridgeHoldReads(owner, api, self.deviceId, true)
	self.sidecarBridgeEnclaveActs = newSidecarBridgePageEnclaveActs(owner)
	self.sidecarBridgeKeyActs = newSidecarBridgeKeyActs(owner, api)
	return self
}

// The page's core makes the enclave and stops it, as an app's does. The request is this
// browser's own, so the passkey of the person's that it holds for the device approves it,
// and a browser that holds none leaves it to their other devices.
func newSidecarBridgePageEnclaveActs(owner *Sidecar) *sidecarBridgeEnclaveActs {
	return &sidecarBridgeEnclaveActs{
		launcher: func(ctx context.Context) (sidecarBridgeLauncher, error) {
			core, _ := owner.viewBackends()
			if core == nil {
				return nil, errSidecarViewUnavailable
			}
			return core.EnclaveLauncher()
		},
		approve:        owner.approvePageRequest,
		approveTimeout: func() time.Duration { return sidecarPageApproveTimeout },
		enclaves:       owner.pageEnclaves,
	}
}

// The core's lists, judged for this viewer with no host bound. That lasts until the
// core closes: a page has none to bind, and a second Bridge finds the first one's.
func (self *sidecarBridgePageSource) lists() (*sidecar.ListenersComponent, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	listeners, err := core.Listeners()
	if err != nil {
		return nil, err
	}
	if _, err := listeners.ViewAlone(sidecarListenersReach); err != nil && !errors.Is(err, sidecar.ErrListenersBound) {
		return nil, err
	}
	return listeners, nil
}

func (self *sidecarBridgePageSource) list(ctx context.Context) ([]byte, error) {
	listeners, err := self.lists()
	if err != nil {
		return nil, err
	}
	list, err := listeners.AppList(ctx, nil)
	if err != nil {
		return nil, sidecarBridgePageError(err)
	}
	return json.Marshal(sidecarBridgePageList(list))
}

// The page has the network's name, and no address of its own.
func (self *sidecarBridgePageSource) network() (string, string) {
	return "", ""
}

func (self *sidecarBridgePageSource) deviceId() string {
	return ""
}

func (self *sidecarBridgePageSource) tellsOthers() bool {
	return false
}

func (self *sidecarBridgePageSource) disclosure(ctx context.Context) (*SidecarDisclosureText, bool, error) {
	return nil, false, errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) listenDisclosure(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarBridgePageSource) openDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) acknowledgeDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) follow(changed func(), asked func()) (Sub, error) {
	listeners, err := self.lists()
	if err != nil {
		return nil, err
	}
	viewer, err := listeners.Viewer()
	if err != nil {
		return nil, err
	}
	end, err := viewer.Open(changed)
	if err != nil {
		return nil, err
	}
	return newSub(end), nil
}

func (self *sidecarBridgePageSource) askDevices(ctx context.Context) error {
	listeners, err := self.lists()
	if err != nil {
		return err
	}
	return listeners.AppRefresh(ctx, "")
}

func (self *sidecarBridgePageSource) planRule(ctx context.Context, deviceId string, kind string, proto string, port int64) ([]byte, error) {
	listeners, err := self.lists()
	if err != nil {
		return nil, err
	}
	plan, err := listeners.PlanRule(ctx, &sidecar.ListenersRuleEntry{Sidecar: deviceId, Kind: kind, Proto: proto, Port: port})
	switch {
	case errors.Is(err, sidecar.ErrListenersRulesUnavailable):
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	case err != nil:
		return nil, err
	}
	return json.Marshal(sidecarBridgePagePlan(plan, self.owner.pagePresenceHeld()))
}

// The core asks the person's passkey for the rule (pageSavePresence), and closing the
// screen ends the question.
func (self *sidecarBridgePageSource) addRule(ctx context.Context, planId string) ([]byte, error) {
	listeners, err := self.lists()
	if err != nil {
		return nil, err
	}
	result, err := listeners.AddRule(ctx, sidecar.SidecarActConfirmed, false, planId)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func (self *sidecarBridgePageSource) asksAccess() bool {
	return false
}

func (self *sidecarBridgePageSource) planAccess(ctx context.Context, deviceId string, kind string, proto string, port int64, forMillis int64) ([]byte, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) askAccess(ctx context.Context, ask *sidecar.ListenersAccessAsk) ([]byte, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) cancelAccess(ctx context.Context, entry sidecar.ListenersRuleEntry) ([]byte, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) hideDevice(ctx context.Context, hide bool) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) hidePort(ctx context.Context, proto string, port int64, hide bool) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) labelPort(ctx context.Context, proto string, port int64, text string, serviceType string) error {
	return errSidecarViewNotBuilt()
}

func (self *sidecarBridgePageSource) confirmDevice(ctx context.Context) error {
	return errSidecarViewNotBuilt()
}
