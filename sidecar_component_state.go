//go:build !ios_extension && !js

// An app can read whether this SDK instance has attached its Mail or Search component (AN-51).

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarComponentStateAttached = "attached"
	sidecarComponentStateWaiting  = "waiting"
	sidecarComponentStateRefused  = "refused"
)

type sidecarComponentStateReply struct {
	Version int    `json:"v"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
}

// The local attachment state of "mail" or "search", as versioned JSON. A component requested by this instance
// answers waiting until it attaches. Attachment means GetMail or GetSearch can wrap the component. A refusal
// carries a reason, including remote_unavailable where this SDK has no attachment state for the daemon.
func (self *Sidecar) GetComponentState(name string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		state, reason := self.componentState(name)
		encoded, err := json.Marshal(sidecarComponentStateReply{Version: 1, State: state, Reason: reason})
		return string(encoded), err
	})
}

// Reads the snapshot under the same lock that publishes attachments and closes the SDK instance.
func (self *Sidecar) componentState(name string) (string, string) {
	if self == nil {
		return sidecarComponentStateRefused, "closed"
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || (self.ctx != nil && self.ctx.Err() != nil) {
		return sidecarComponentStateRefused, "closed"
	}
	var componentName string
	switch name {
	case "mail":
		componentName = SidecarComponentMail
	case "search":
		componentName = SidecarComponentEvs
	default:
		return sidecarComponentStateRefused, "unsupported_component"
	}
	if self.remote != nil {
		return sidecarComponentStateRefused, "remote_unavailable"
	}
	if self.local == nil || self.settings == nil {
		return sidecarComponentStateRefused, "closed"
	}
	if self.componentFactoryOf == nil {
		return sidecarComponentStateRefused, "not_built"
	}
	if factory, ok := self.componentFactoryOf(componentName); !ok || factory == nil {
		return sidecarComponentStateRefused, "not_built"
	}
	if self.settings.Components == nil || !self.settings.Components.Contains(componentName) {
		return sidecarComponentStateRefused, "not_configured"
	}

	component, attached := self.components[componentName]
	if !attached {
		return sidecarComponentStateWaiting, "attachment_pending"
	}
	switch componentName {
	case SidecarComponentMail:
		if client, ok := component.(*sidecar.MailClient); ok && client != nil {
			return sidecarComponentStateAttached, ""
		}
	case SidecarComponentEvs:
		if evs, ok := component.(*sidecar.EvsComponent); ok && evs != nil {
			return sidecarComponentStateAttached, ""
		}
	}
	return sidecarComponentStateRefused, "component_unavailable"
}
