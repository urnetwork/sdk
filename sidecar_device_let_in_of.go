//go:build !ios_extension && (!js || sidecar_page)

package sdk

import "github.com/urnetwork/sidecar"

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
