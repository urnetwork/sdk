//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Which of a network's listeners its rules let this Sidecar reach, by the device role's own evaluation: for
// SidecarListeners (sidecar_listeners.go), and for a page's Bridge, which holds no listeners of its own.

import (
	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol"
)

// The IP protocol numbers the device role keys its listed set by.
const (
	sidecarListenersIpprotoTcp uint32 = 6
	sidecarListenersIpprotoUdp uint32 = 17
)

// A listeners protocol's IP protocol number.
func sidecarListenersIpProtocol(proto protocol.ListenersProtocol) uint32 {
	if proto == protocol.ListenersProtocol_LISTENERS_PROTOCOL_UDP {
		return sidecarListenersIpprotoUdp
	}
	return sidecarListenersIpprotoTcp
}

// The listed set's ports as the device role takes them.
func sidecarListenersDevicePorts(ports []sidecar.ListenersListedPort) []sidecardevice.BridgeListedPort {
	listed := make([]sidecardevice.BridgeListedPort, 0, len(ports))
	for _, port := range ports {
		listed = append(listed, sidecardevice.BridgeListedPort{Protocol: sidecarListenersIpProtocol(port.Protocol), Port: port.Port})
	}
	return listed
}

// The viewer's badges by the hook's own code (sidecar.ListenersReachFunction): device.BridgeListenerReach over the
// host's state as this device compiled it and the host's listed set from its file, as ur daemon installs it.
func sidecarListenersReach(query *sidecar.ListenersReachQuery) sidecar.ListenersReach {
	result := sidecardevice.BridgeListenerReach(query.State, sidecarListenersDevicePorts(query.Listed.Ports()), connect.Id(query.Viewer),
		sidecarListenersIpProtocol(query.Protocol), query.Port, query.Now, nil)
	switch result.Verdict {
	case sidecardevice.BridgeListenerReachAllowAll:
		return sidecar.ListenersReach{Verdict: sidecar.ListenersReachAllowAll}
	case sidecardevice.BridgeListenerReachListenersRule:
		return sidecar.ListenersReach{Verdict: sidecar.ListenersReachListenersRule}
	case sidecardevice.BridgeListenerReachRule:
		return sidecar.ListenersReach{Verdict: sidecar.ListenersReachRule, RuleId: result.GrantId}
	case sidecardevice.BridgeListenerReachShared:
		return sidecar.ListenersReach{Verdict: sidecar.ListenersReachShared}
	}
	return sidecar.ListenersReach{Verdict: sidecar.ListenersReachBlocked}
}
