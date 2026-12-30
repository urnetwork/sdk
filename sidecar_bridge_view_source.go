//go:build !ios_extension && !js

package sdk

// sidecar_bridge_view_source.go -- Account › Bridge over this Sidecar's
// listeners (sidecar_listeners.go) and its disclosures, on a core of this process
// or on ur daemon's.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

type sidecarBridgeCoreSource struct {
	*sidecarBridgeHoldReads
	*sidecarBridgeEnclaveActs
	*sidecarBridgeKeyActs
	owner *Sidecar
	api   *Api
}

func newSidecarBridgeViewSource(owner *Sidecar, api *Api) *sidecarBridgeCoreSource {
	self := &sidecarBridgeCoreSource{owner: owner, api: api}
	self.sidecarBridgeHoldReads = newSidecarBridgeHoldReads(owner, api, self.deviceId, true)
	self.sidecarBridgeEnclaveActs = newSidecarBridgeEnclaveActs(owner)
	self.sidecarBridgeKeyActs = newSidecarBridgeKeyActs(owner, api)
	return self
}

// See sidecarBridgeSource.
func (self *sidecarBridgeCoreSource) list(ctx context.Context) ([]byte, error) {
	list, err := self.owner.Listeners().List(`{"include_own_view":true}`)
	return []byte(list), err
}

func (self *sidecarBridgeCoreSource) network() (string, string) {
	if self.api == nil {
		return "", ""
	}
	claims, _ := unverifiedCredentialClaims(self.api.signedIn().byJwt)
	name, _ := claims["network_name"].(string)
	listeners := self.owner.Listeners()
	device := func() sidecarListenersDevice {
		listeners.stateLock.Lock()
		defer listeners.stateLock.Unlock()
		return listeners.device
	}()
	if device == nil {
		return name, ""
	}
	status := device.GetBridgeStatus()
	if status == nil {
		return name, ""
	}
	return name, status.Block
}

func (self *sidecarBridgeCoreSource) deviceId() string {
	if id := self.owner.GetSidecarId(); id != nil {
		return id.String()
	}
	return ""
}

func (self *sidecarBridgeCoreSource) tellsOthers() bool {
	return true
}

func (self *sidecarBridgeCoreSource) disclosure(ctx context.Context) (*SidecarDisclosureText, bool, error) {
	args := *self.owner.computeArgs()
	args.ctx = ctx
	list, err := sidecarDisclosureList(&args, self.owner.disclosureMemoryOf())
	if err != nil {
		return nil, false, err
	}
	for _, view := range list.Disclosures {
		// nothing the person could not have read may be acknowledged
		if view != nil && view.Id == SidecarBridgeDisclosureId && view.Version != 0 && view.Summary != "" && view.AsksText != "" {
			if view.Scope == "" {
				// whose it is to acknowledge did not read, as while the device still opens the person's store
				return nil, false, &sidecarControlError{Message: "the acknowledgments do not read", Start: list.Start}
			}
			return sidecarDisclosureTextOf(view), view.Scope == sidecar.ComputeDisclosureScopePerson, nil
		}
	}
	return nil, false, &sidecarReadError{}
}

type sidecarBridgeDisclosureListener func()

func (self sidecarBridgeDisclosureListener) DisclosuresChanged() {
	self()
}

func (self *sidecarBridgeCoreSource) listenDisclosure(changed func()) Sub {
	return self.owner.AddDisclosuresListener(sidecarBridgeDisclosureListener(changed))
}

func (self *sidecarBridgeCoreSource) openDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return self.owner.OpenDisclosureShown(text.Id, text.TextVersion, text.TextRevision, text.Locale)
}

func (self *sidecarBridgeCoreSource) acknowledgeDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return self.owner.AckDisclosureShown(text.Id, text.TextVersion, text.TextRevision, text.Locale)
}

type sidecarBridgeListsListener struct {
	changed func()
	asked   func()
}

func (self *sidecarBridgeListsListener) OnListenersChanged() {
	self.changed()
}

func (self *sidecarBridgeListsListener) OnUiRequest(requestJson string) {
	self.asked()
}

func (self *sidecarBridgeCoreSource) follow(changed func(), asked func()) (Sub, error) {
	return self.owner.Listeners().AddListener(&sidecarBridgeListsListener{changed: changed, asked: asked})
}

func (self *sidecarBridgeCoreSource) askDevices(ctx context.Context) error {
	return self.owner.Listeners().Refresh("")
}

func (self *sidecarBridgeCoreSource) planRule(ctx context.Context, deviceId string, kind string, proto string, port int64) ([]byte, error) {
	entryJson, err := json.Marshal(&sidecar.ListenersRuleEntry{Sidecar: deviceId, Kind: kind, Proto: proto, Port: port})
	if err != nil {
		return nil, err
	}
	plan, err := self.owner.Listeners().PlanRule(string(entryJson))
	if errors.Is(err, sidecar.ErrListenersRulesUnavailable) {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return []byte(plan), err
}

func (self *sidecarBridgeCoreSource) addRule(ctx context.Context, planId string) ([]byte, error) {
	result, err := self.owner.Listeners().AddRule(planId)
	return []byte(result), err
}

func (self *sidecarBridgeCoreSource) asksAccess() bool {
	return true
}

func (self *sidecarBridgeCoreSource) planAccess(ctx context.Context, deviceId string, kind string, proto string, port int64, forMillis int64) ([]byte, error) {
	entryJson, err := json.Marshal(&sidecar.ListenersRuleEntry{Sidecar: deviceId, Kind: kind, Proto: proto, Port: port})
	if err != nil {
		return nil, err
	}
	access, err := self.owner.Listeners().PlanAccess(string(entryJson), forMillis)
	if errors.Is(err, sidecar.ErrListenersAccessUnavailable) {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return []byte(access), err
}

func (self *sidecarBridgeCoreSource) askAccess(ctx context.Context, ask *sidecar.ListenersAccessAsk) ([]byte, error) {
	askJson, err := json.Marshal(ask)
	if err != nil {
		return nil, err
	}
	access, err := self.owner.Listeners().AskAccess(string(askJson))
	return []byte(access), err
}

func (self *sidecarBridgeCoreSource) cancelAccess(ctx context.Context, entry sidecar.ListenersRuleEntry) ([]byte, error) {
	entryJson, err := json.Marshal(&entry)
	if err != nil {
		return nil, err
	}
	access, err := self.owner.Listeners().CancelAccess(string(entryJson))
	return []byte(access), err
}

func (self *sidecarBridgeCoreSource) hideDevice(ctx context.Context, hide bool) error {
	return self.owner.Listeners().HideDevice(hide)
}

func (self *sidecarBridgeCoreSource) hidePort(ctx context.Context, proto string, port int64, hide bool) error {
	return self.owner.Listeners().Hide(port, proto, hide)
}

func (self *sidecarBridgeCoreSource) labelPort(ctx context.Context, proto string, port int64, text string, serviceType string) error {
	return self.owner.Listeners().Label(port, proto, text, serviceType)
}

func (self *sidecarBridgeCoreSource) confirmDevice(ctx context.Context) error {
	return self.owner.Listeners().Confirm()
}
