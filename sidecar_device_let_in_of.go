//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// What the core says let a device in, nil where the log can't tell, and for a way that this app doesn't know.
func sidecarDeviceLetInOf(letIn *sidecar.DeviceLetIn) *SidecarDeviceLetIn {
	if letIn == nil {
		return nil
	}
	switch letIn.Way {
	case SidecarLetInFirst, SidecarLetInOwn, SidecarLetInPerson, SidecarLetInKey:
	default:
		return nil
	}
	return &SidecarDeviceLetIn{
		WayId: letIn.Way, Person: sidecarShownText(letIn.Person), KeyName: sidecarShownText(letIn.KeyName), Role: sidecarShownText(letIn.Role),
		AtMillis: letIn.AtMs, KeyStands: letIn.KeyStands,
	}
}

// Of the network's delegations, those by which an auth key's devices are let in without a question at this moment.
func sidecarTeamLettingIn(states []*sidecar.DelegationState) []*sidecar.DelegationState {
	return slices.DeleteFunc(states, func(state *sidecar.DelegationState) bool {
		return len(state.ForwardSidecarId) != 0 || state.GoApp || state.EndedAt != 0 || state.AdmissionsLeft == 0
	})
}
