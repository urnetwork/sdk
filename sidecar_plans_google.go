//go:build !ios_extension && (!js || sidecar_page)

// Managed Google AI connections on a selected machine. The listener
// receives only the address or install instructions. A relay code is a
// single, short-lived answer, never a browser callback or stored field.
package sdk

import (
	"context"
	"encoding/json"
	"errors"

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
	answer, err := self.googlePlanChallenge(self.ctx, method, host, code, sandbox)
	if err != nil || answer == nil {
		return err
	}
	raw, err := json.Marshal(answer)
	if err != nil {
		return sidecar.ErrPlanSigninRefused
	}
	for _, listener := range self.machines.Get() {
		connect.HandleError(func() { listener.PlanMachine(string(raw)) })
	}
	return nil
}

// The machine's request for a code, nil when the act was completed.
func (self *SidecarPlans) googlePlanChallenge(ctx context.Context, method, host, code string, sandbox *bool) (*sidecar.GooglePlanChallenge, error) {
	machine, parseErr := sidecar.ParseId(host)
	if parseErr != nil || machine == (sidecar.Id{}) || machine.String() != host {
		return nil, sidecar.ErrPlanSigninRefused
	}
	if err := errors.Join(self.ctx.Err(), ctx.Err()); err != nil {
		return nil, err
	}
	ctx, cancel := sidecarWithEither(self.ctx, ctx)
	defer cancel()
	args := &sidecar.DaemonPlanParams{Id: sidecar.PlanIdGoogle, Host: host, Code: code, SandboxEnabled: sandbox}
	answer := &sidecar.GooglePlanChallenge{}
	var err error
	if local := self.args.local; local != nil {
		answer, err = local.GooglePlanControl(ctx, sidecar.SidecarActConfirmed, method, args)
	} else if remote := self.args.remote; remote != nil {
		args.Network = sidecarSupportNetwork(remote)
		err = remote.call(ctx, method, args, true, answer)
	} else {
		return nil, errSidecarModelsNoCore
	}
	if err != nil {
		return nil, sidecarPlanControlError(err)
	}
	if !answer.ValidFor(host) || answer.NeedsCode && (method == sidecar.DaemonMethodPlanDisconnect || method == sidecar.DaemonMethodPlanSandbox || code != "") {
		return nil, sidecar.ErrPlanSigninRefused
	}
	if answer.NeedsCode {
		return answer, nil
	}
	return nil, self.completed(nil)
}

// List verified run hosts, including machines with no Google login.
// Read through a closed type so a newer daemon cannot add a private field.
func (self *SidecarPlans) Machines() (string, error) {
	return traceWithReturnError(func() (string, error) {
		rows, err := self.machineViews(self.ctx)
		if err != nil {
			return "", err
		}
		if rows == nil {
			return "[]", nil
		}
		raw, err := json.Marshal(rows)
		return string(raw), err
	})
}

// Machines for a caller whose read ends with ctx.
func (self *SidecarPlans) machineViews(ctx context.Context) ([]*sidecar.GooglePlanMachineView, error) {
	if err := errors.Join(self.ctx.Err(), ctx.Err()); err != nil {
		return nil, err
	}
	ctx, cancel := sidecarWithEither(self.ctx, ctx)
	defer cancel()
	rows := []*sidecar.GooglePlanMachineView{}
	var err error
	if local := self.args.local; local != nil {
		rows, err = local.GooglePlanMachines(ctx, sidecar.SidecarActConfirmed)
	} else if remote := self.args.remote; remote != nil {
		args := &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote), Id: sidecar.PlanIdGoogle}
		err = remote.call(ctx, sidecar.DaemonMethodPlanMachines, args, true, &rows)
	} else {
		return nil, errSidecarModelsNoCore
	}
	if err != nil {
		return nil, sidecarPlanControlError(err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if !row.Valid() || seen[row.MachineId] {
			return nil, sidecar.ErrPlanSigninRefused
		}
		seen[row.MachineId] = true
	}
	return rows, nil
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
