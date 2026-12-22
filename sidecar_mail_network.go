//go:build !ios_extension && !js

// B21 distinguishes the network's mail records from a device's receiver.
// Opening settings can never turn on mail or assign the app as a receiver.
package sdk

import (
	"context"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Read, enable and disable bind to the same selected network as the other mail calls.
type sidecarNetworkMailBackend interface {
	networkMail(ctx context.Context, enable bool) (string, error)
	networkMailOff(ctx context.Context) (string, error)
}

// Unknown is never a prompt to create another mailbox.
func sidecarNetworkMailState(enabled, known bool) string {
	if enabled {
		return "on"
	}
	if known {
		return "off"
	}
	return "unknown"
}

// The core enforces the Community storage and receiver preconditions during enable.
func (self *sidecarMailCoreBackend) networkMail(ctx context.Context, enable bool) (string, error) {
	if self.client == nil {
		return "", sidecar.ErrMailUnbound
	}
	if enable {
		result, err := self.client.Enable(ctx)
		if err != nil {
			return "", err
		}
		if result == nil || result.EnabledTime.UnixMilli() <= 0 {
			return "", errSidecarMailReadEmpty
		}
		return "on", nil
	}
	status, err := self.client.Status(ctx)
	if err != nil {
		return "", err
	}
	if status == nil {
		return "", errSidecarMailReadEmpty
	}
	return sidecarNetworkMailState(status.Enabled, status.Network != nil), nil
}

// Turn the network's mail off through the core.
func (self *sidecarMailCoreBackend) networkMailOff(ctx context.Context) (string, error) {
	if self.client == nil {
		return "", sidecar.ErrMailUnbound
	}
	if err := self.client.Disable(ctx); err != nil {
		return "", err
	}
	return "off", nil
}

// Turn the network's mail off through the daemon's mail.disable. Only a reply that says it is off confirms the change.
func (self *sidecarMailRemoteBackend) networkMailOff(ctx context.Context) (string, error) {
	var result *struct {
		Enabled *bool `json:"enabled"`
	}
	if err := self.remote.call(ctx, "mail.disable", &sidecarControlMailParams{Network: self.network()}, true, &result); err != nil {
		return "", sidecarMailRemoteErr(err, "turn mail off through its daemon")
	}
	if result == nil || result.Enabled == nil || *result.Enabled {
		return "", errSidecarMailReadEmpty
	}
	return "off", nil
}

// Use the daemon's existing mail.status and mail.enable. A malformed or absent reply never confirms a change.
func (self *sidecarMailRemoteBackend) networkMail(ctx context.Context, enable bool) (string, error) {
	params := &sidecarControlMailParams{Network: self.network()}
	if enable {
		var result *struct {
			EnabledTimeMillis int64 `json:"enabled_time_ms"`
		}
		if err := self.remote.call(ctx, "mail.enable", params, true, &result); err != nil {
			return "", sidecarMailRemoteErr(err, "enable mail through its daemon")
		}
		if result == nil || result.EnabledTimeMillis <= 0 {
			return "", errSidecarMailReadEmpty
		}
		return "on", nil
	}
	var status *struct {
		Enabled      *bool `json:"enabled"`
		NetworkKnown *bool `json:"network_known"`
	}
	if err := self.remote.call(ctx, "mail.status", params, false, &status); err != nil {
		return "", sidecarMailRemoteErr(err, "read mail status through its daemon")
	}
	if status == nil || status.Enabled == nil || status.NetworkKnown == nil {
		return "", errSidecarMailReadEmpty
	}
	return sidecarNetworkMailState(*status.Enabled, *status.NetworkKnown), nil
}

// Never infer network status from the presence of a local listener.
func (self *SidecarMail) networkMail(callback SidecarResultCallback, call func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error)) {
	sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
		if err := self.callErr(); err != nil {
			return sidecarMailResultOf("", err)
		}
		backend, ok := self.backend.(sidecarNetworkMailBackend)
		if !ok {
			return sidecarMailResultOf("", errSidecarMailUnavailable)
		}
		value, err := call(ctx, backend)
		return sidecarMailResultOf(value, err)
	}, connect.ApiCallback[*SidecarResult](callback))
}

// Return on, off or unknown in Value. This read cannot enable mail.
func (self *SidecarMail) GetNetworkMailState(callback SidecarResultCallback) {
	trace(func() {
		self.networkMail(callback, func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error) {
			return backend.networkMail(ctx, false)
		})
	})
}

// Explicitly enable network mail after the owner confirms the change.
func (self *SidecarMail) EnableNetworkMail(callback SidecarResultCallback) {
	trace(func() {
		self.networkMail(callback, func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error) {
			return backend.networkMail(ctx, true)
		})
	})
}

// Explicitly turn network mail off after the owner confirms the change: the
// network's addresses take no mail from then on, and its messages stay. Value
// is off.
func (self *SidecarMail) DisableNetworkMail(callback SidecarResultCallback) {
	trace(func() {
		self.networkMail(callback, func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error) {
			return backend.networkMailOff(ctx)
		})
	})
}
