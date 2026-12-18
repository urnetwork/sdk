//go:build !ios_extension && !js

// Managed Google AI connections on a selected machine. The listener
// receives only the address or install instructions. A relay code is a
// single, short-lived answer, never a browser callback or stored field.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The host displays the machine's sign-in or update request on T61.
type SidecarPlanMachineListener interface {
	PlanMachine(eventJson string)
}

// Subscribe to relay presentations independently of the plan list.
func (self *SidecarPlans) AddMachineListener(listener SidecarPlanMachineListener) Sub {
	sub, _ := traceWithReturn(func() Sub {
		id := self.machines.Add(listener)
		return newSub(func() { self.machines.Remove(id) })
	})
	return sub
}

// Answer Google's code request on exactly the machine that printed it.
func (self *SidecarPlans) SendCode(id, host, code string) error {
	return traceWithError(func() error {
		if id != sidecar.PlanIdGoogle || host == "" || code == "" {
			return sidecar.ErrPlanSigninRefused
		}
		return self.googlePlan(sidecar.DaemonMethodPlanConnect, host, code)
	})
}

// Detach one managed machine. A computer's credentials stay with agy.
func (self *SidecarPlans) DisconnectMachine(id, host string) error {
	return traceWithError(func() error {
		if id != sidecar.PlanIdGoogle || host == "" {
			return sidecar.ErrPlanSigninRefused
		}
		return self.googlePlan(sidecar.DaemonMethodPlanDisconnect, host, "")
	})
}

// The registered system browser is not a Google login holder. Personal
// code entry happens in the app and travels over the private link.
func (self *SidecarPlans) googlePlan(method, host, code string) error {
	if err := self.ctx.Err(); err != nil {
		return err
	}
	args := &sidecar.DaemonPlanParams{Id: sidecar.PlanIdGoogle, Host: host, Code: code}
	answer := &sidecar.GooglePlanChallenge{}
	var err error
	if local := self.args.local; local != nil {
		answer, err = local.GooglePlanControl(self.ctx, sidecar.SidecarActConfirmed, method, args)
	} else if remote := self.args.remote; remote != nil {
		args.Network = sidecarSupportNetwork(remote)
		err = remote.call(self.ctx, method, args, true, answer)
	} else {
		return errSidecarModelsNoCore
	}
	if err != nil {
		return sidecar.PlanControlError(err)
	}
	if answer != nil && (answer.NeedsCode || answer.Install != "") {
		raw, err := json.Marshal(answer)
		if err != nil {
			return sidecar.ErrPlanSigninRefused
		}
		for _, listener := range self.machines.Get() {
			connect.HandleError(func() { listener.PlanMachine(string(raw)) })
		}
		return nil
	}
	return self.completed(nil)
}
