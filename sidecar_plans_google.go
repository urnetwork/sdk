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
		return self.googlePlan(sidecar.DaemonMethodPlanConnect, host, code, nil)
	})
}

// Detach one managed machine. A computer's credentials stay with agy.
func (self *SidecarPlans) DisconnectMachine(id, host string) error {
	return traceWithError(func() error {
		if id != sidecar.PlanIdGoogle || host == "" {
			return sidecar.ErrPlanSigninRefused
		}
		return self.googlePlan(sidecar.DaemonMethodPlanDisconnect, host, "", nil)
	})
}

// The registered system browser is not a Google login holder. Personal
// code entry happens in the app and travels over the private link.
func (self *SidecarPlans) googlePlan(method, host, code string, sandbox *bool) error {
	machine, parseErr := sidecar.ParseId(host)
	if parseErr != nil || machine == (sidecar.Id{}) || machine.String() != host {
		return sidecar.ErrPlanSigninRefused
	}
	if err := self.ctx.Err(); err != nil {
		return err
	}
	args := &sidecar.DaemonPlanParams{Id: sidecar.PlanIdGoogle, Host: host, Code: code, SandboxEnabled: sandbox}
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
	if !answer.ValidFor(host) || answer.NeedsCode && (method == sidecar.DaemonMethodPlanDisconnect || method == sidecar.DaemonMethodPlanSandbox || code != "") {
		return sidecar.ErrPlanSigninRefused
	}
	if answer.NeedsCode {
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

// List verified run hosts, including machines with no Google login.
// Read through a closed type so a newer daemon cannot add a private field.
func (self *SidecarPlans) Machines() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := self.ctx.Err(); err != nil {
			return "", err
		}
		rows := []*sidecar.GooglePlanMachineView{}
		var err error
		if local := self.args.local; local != nil {
			rows, err = local.GooglePlanMachines(self.ctx, sidecar.SidecarActConfirmed)
		} else if remote := self.args.remote; remote != nil {
			args := &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote), Id: sidecar.PlanIdGoogle}
			err = remote.call(self.ctx, sidecar.DaemonMethodPlanMachines, args, true, &rows)
		} else {
			return "", errSidecarModelsNoCore
		}
		if err != nil {
			return "", sidecar.PlanControlError(err)
		}
		seen := map[string]bool{}
		for _, row := range rows {
			if !row.Valid() || seen[row.MachineId] {
				return "", sidecar.ErrPlanSigninRefused
			}
			seen[row.MachineId] = true
		}
		if rows == nil {
			return "[]", nil
		}
		raw, err := json.Marshal(rows)
		return string(raw), err
	})
}

// Set up the plan container only on an eligible agents' enclave selected
// by the person after the full disclosure and explicit setup confirmation.
func (self *SidecarPlans) SetupMachine(id, host string) error {
	return traceWithError(func() error {
		if id != sidecar.PlanIdGoogle {
			return sidecar.ErrPlanSigninRefused
		}
		return self.googlePlan(sidecar.DaemonMethodPlanSetup, host, "", nil)
	})
}

// Change only this machine's terminal sandbox after a separate user act.
func (self *SidecarPlans) SetMachineSandbox(id, host string, enabled bool) error {
	return traceWithError(func() error {
		if id != sidecar.PlanIdGoogle {
			return sidecar.ErrPlanSigninRefused
		}
		return self.googlePlan(sidecar.DaemonMethodPlanSandbox, host, "", &enabled)
	})
}
