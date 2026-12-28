//go:build !ios_extension && (!js || sidecar_page)

// The person's grants of automatic failure reports (DESIGN-COMPUTE §28.6; the core's support_auto.go), on Support()'s
// class as JSON text: off until the person turns them on in the app's UI, each with an end, and what would go shown
// before any goes. A report that went stands in the conversation as any item of the member's does, from
// "automatic report".
//
//	AutomaticReports()                the network's grant, each agent's, whether the network's support settings let
//	                                  them go, and the days a grant takes; remote: support.auto
//	SetAutomaticReports(requestJson)  {"on": true, "agent": "release-bot", "days": 7}: agent empty for the network's,
//	                                  days 0 for the default; off for the network ends every grant. The person's own
//	                                  act, after the app said what a report holds and showed the preview; answers the
//	                                  view; remote: the Confirm method support.auto_set. {"on": true, "indexer": true}
//	                                  is an Owner's or Admin's for the network's indexer enclave alone, whose grant
//	                                  the view's indexer shows with can_set, whether this device may change it
//	PreviewAutomaticReports(code)     the exact reports that would go now, one for each failure the support log holds,
//	                                  or for one code; nothing is sent; remote: support.auto_preview

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The control methods the remote backend calls, as the root's support_daemon.go names them.
const (
	sidecarControlMethodSupportAuto        = "support.auto"
	sidecarControlMethodSupportAutoSet     = "support.auto_set"
	sidecarControlMethodSupportAutoPreview = "support.auto_preview"
)

// The grants of automatic reports as JSON.
func (self *SidecarSupport) AutomaticReports() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		view := &sidecar.SupportAutoView{}
		if remote != nil {
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote)}
			err = remote.call(self.ctx(), sidecarControlMethodSupportAuto, params, false, view)
		} else {
			view, err = client.AutomaticReports(self.ctx())
		}
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(view)
		return string(encoded), err
	})
}

// Turns automatic reports on or off, the person's own act in the app's UI; the answer is the grants then.
func (self *SidecarSupport) SetAutomaticReports(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		args := &sidecar.SupportAutoSetArgs{}
		if err := json.Unmarshal([]byte(requestJson), args); err != nil {
			return "", err
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		view := &sidecar.SupportAutoView{}
		if remote != nil {
			params := &sidecarControlSupportParams{
				Network: sidecarSupportNetwork(remote), Auto: sidecarSupportSwitch(&args.On), Agent: args.Agent, Days: args.Days,
				Indexer: args.Indexer,
			}
			// the person's own act in the app's UI, as support.auto_set asks
			err = remote.call(self.ctx(), sidecarControlMethodSupportAutoSet, params, true, view)
		} else {
			view, err = client.SetAutomaticReports(self.ctx(), args)
		}
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(view)
		return string(encoded), err
	})
}

// The reports that would go now as JSON, code empty for each failure the support log holds.
func (self *SidecarSupport) PreviewAutomaticReports(code string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		preview := &sidecar.SupportAutoPreview{}
		if remote != nil {
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), Code: code}
			err = remote.call(self.ctx(), sidecarControlMethodSupportAutoPreview, params, false, preview)
		} else {
			preview, err = client.PreviewAutomaticReports(self.ctx(), code)
		}
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(preview)
		return string(encoded), err
	})
}
