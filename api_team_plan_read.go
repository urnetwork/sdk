//go:build !sidecar_page

package sdk

// api_team_plan_read.go -- what a Team's plan page read of its billing, for whoever on this device waits for the Team to be paid
// for (sidecar_desktop_host.go): the payment often lands some seconds after the person came back from the page that took it.

import (
	"github.com/urnetwork/connect"
)

type apiTeamPlanListener interface {
	// networkId is the network that was asked about, and on is whether something bills its plan.
	teamPlanRead(networkId string, on bool)
}

func (self *Api) addTeamPlanListener(listener apiTeamPlanListener) Sub {
	id := self.teamPlanListeners.Add(listener)
	return newSub(func() { self.teamPlanListeners.Remove(id) })
}

func (self *Api) teamPlanRead(networkId string, on bool) {
	for _, listener := range self.teamPlanListeners.Get() {
		connect.HandleError(func() { listener.teamPlanRead(networkId, on) })
	}
}
