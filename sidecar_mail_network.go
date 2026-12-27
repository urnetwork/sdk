//go:build !ios_extension && (!js || sidecar_page)

// B21 distinguishes the network's mail records from a device's receiver.
// Opening settings can never turn on mail or assign the app as a receiver.
package sdk

import (
	"context"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Read and enable bind to the same selected network as the other mail calls.
type sidecarNetworkMailBackend interface {
	networkMail(ctx context.Context) (*sidecarNetworkMail, error)
	// Turns mail on. over is the id of what another device left unfinished, where the person said to start again in its
	// place, "" for nothing: SidecarMailErrorBegunElsewhere where there is something.
	enableNetworkMail(ctx context.Context, over string) error
	// Receives the network's mail on this device from now on, on Community, where the device that had it is gone: the
	// person confirmed that its mail and addresses don't come along. SidecarMailErrorReceiveHere where the core finds
	// another device that receives, or can't tell, or this device doesn't hold the network's storage.
	receiveMailHere(ctx context.Context) error
}

type sidecarNetworkMail struct {
	// SidecarNetworkMailOn, Off or Unknown
	state string
	// An Owner or Admin turned it off for the whole network, so only their own act turns it on again (sidecar_mail_switch.go)
	turnedOff bool
	// nil for nothing
	unfinished *sidecarDeskMailUnfinished
}

// What another device began of turning mail on and never finished.
type sidecarDeskMailUnfinished struct {
	id string
	// its name, "" for not known
	device string
	// this device may start again in its place
	mayReplace bool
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

// See sidecarNetworkMailBackend.
func (self *sidecarMailCoreBackend) networkMail(ctx context.Context) (*sidecarNetworkMail, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	status, err := self.client.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status == nil {
		return nil, errSidecarMailReadEmpty
	}
	mail := &sidecarNetworkMail{state: sidecarNetworkMailState(status.Enabled, status.Network != nil)}
	mail.turnedOff = mail.state == SidecarNetworkMailOff && !status.Network.TurnedOffTime.IsZero()
	if unfinished := status.Unfinished; unfinished != nil {
		mail.unfinished = &sidecarDeskMailUnfinished{id: unfinished.RepoId.String(), device: unfinished.Device, mayReplace: unfinished.MayReplace}
	}
	return mail, nil
}

// The core enforces the Community storage and receiver preconditions during enable.
func (self *sidecarMailCoreBackend) enableNetworkMail(ctx context.Context, over string) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	enable := self.client.Enable
	if over != "" {
		repoId, err := sidecar.ParseId(over)
		if err != nil {
			return sidecar.ErrMailNotUnfinished
		}
		enable = func(ctx context.Context) (*sidecar.MailEnabled, error) {
			return self.client.EnableOver(ctx, repoId, sidecar.SidecarActConfirmed)
		}
	}
	result, err := enable(ctx)
	if err != nil {
		return err
	}
	if result == nil || result.EnabledTime.UnixMilli() <= 0 {
		return errSidecarMailReadEmpty
	}
	return nil
}

// See sidecarNetworkMailBackend.
func (self *sidecarMailCoreBackend) receiveMailHere(ctx context.Context) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	result, err := self.client.ChooseReceiverHere(ctx, sidecar.SidecarActConfirmed)
	if err != nil {
		return err
	}
	if result == nil || result.EnabledTime.UnixMilli() <= 0 {
		return errSidecarMailReadEmpty
	}
	return nil
}

// Use the daemon's existing mail.status and mail.enable. A malformed or absent reply never confirms a change.
func (self *sidecarMailRemoteBackend) networkMail(ctx context.Context) (*sidecarNetworkMail, error) {
	var status *struct {
		Enabled             *bool `json:"enabled"`
		NetworkKnown        *bool `json:"network_known"`
		TurnedOffTimeMillis int64 `json:"turned_off_time_ms"`
		Unfinished          *struct {
			RepoId     string `json:"repo_id"`
			Device     string `json:"device"`
			MayReplace bool   `json:"may_replace"`
		} `json:"unfinished"`
	}
	params := &sidecarControlMailParams{Network: self.network()}
	if err := self.remote.call(ctx, "mail.status", params, false, &status); err != nil {
		return nil, sidecarMailRemoteErr(err, "read mail status through its daemon")
	}
	if status == nil || status.Enabled == nil || status.NetworkKnown == nil {
		return nil, errSidecarMailReadEmpty
	}
	mail := &sidecarNetworkMail{state: sidecarNetworkMailState(*status.Enabled, *status.NetworkKnown)}
	mail.turnedOff = mail.state == SidecarNetworkMailOff && status.TurnedOffTimeMillis != 0
	if unfinished := status.Unfinished; unfinished != nil && unfinished.RepoId != "" {
		mail.unfinished = &sidecarDeskMailUnfinished{id: unfinished.RepoId, device: unfinished.Device, mayReplace: unfinished.MayReplace}
	}
	return mail, nil
}

// See sidecarNetworkMailBackend.
func (self *sidecarMailRemoteBackend) enableNetworkMail(ctx context.Context, over string) error {
	return self.enableMail(ctx, &sidecarControlMailEnableParams{Over: over})
}

// See sidecarNetworkMailBackend.
func (self *sidecarMailRemoteBackend) receiveMailHere(ctx context.Context) error {
	return self.enableMail(ctx, &sidecarControlMailEnableParams{ReceiveHere: true})
}

type sidecarControlMailEnableParams struct {
	sidecarControlMailParams
	Over        string `json:"over,omitempty"`
	ReceiveHere bool   `json:"receive_here,omitempty"`
}

// The daemon files the network's mail repos under the person's yes and may ask them for a presence check, so the call
// has a session of its own (sidecarCallApart).
func (self *sidecarMailRemoteBackend) enableMail(ctx context.Context, params *sidecarControlMailEnableParams) error {
	params.Network = self.network()
	var result *struct {
		EnabledTimeMillis int64 `json:"enabled_time_ms"`
	}
	if err := sidecarCallApart(ctx, self.remote, "mail.enable", params, true, &result); err != nil {
		return sidecarMailRemoteErr(err, "enable mail through its daemon")
	}
	if result == nil || result.EnabledTimeMillis <= 0 {
		return errSidecarMailReadEmpty
	}
	return nil
}

// Never infer network status from the presence of a local listener.
func (self *SidecarMail) networkMail(timeout time.Duration, callback SidecarResultCallback, ask func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error)) {
	sidecarMailAnswerWithin(self, timeout, func(ctx context.Context) *SidecarResult {
		if err := self.callErr(); err != nil {
			return sidecarMailResultOf("", err)
		}
		backend, ok := self.backend.(sidecarNetworkMailBackend)
		if !ok {
			return sidecarMailResultOf("", errSidecarMailUnavailable)
		}
		return sidecarMailResultOf(ask(ctx, backend))
	}, connect.ApiCallback[*SidecarResult](callback))
}

// Return on, off or unknown in Value. This read cannot enable mail.
func (self *SidecarMail) GetNetworkMailState(callback SidecarResultCallback) {
	trace(func() {
		self.networkMail(self.settings.CallTimeout, callback, func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error) {
			mail, err := backend.networkMail(ctx)
			if err != nil {
				return "", err
			}
			return mail.state, nil
		})
	})
}

// Explicitly enable network mail after the owner confirms the change.
func (self *SidecarMail) EnableNetworkMail(callback SidecarResultCallback) {
	trace(func() {
		self.networkMail(self.signTimeout(1), callback, func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error) {
			if err := backend.enableNetworkMail(ctx, ""); err != nil {
				return "", err
			}
			return SidecarNetworkMailOn, nil
		})
	})
}

// Make this device the one that receives the network's mail, after the owner confirms that the device that did is
// gone: a Community network's mail lives on its receiver, so this device starts a new mailbox. Refused while another
// of the network's devices still receives. Value is on. An app turns the network's mail off, and on again after that,
// from the mail records alone (sidecar_mail_switch.go), as the person signed in.
func (self *SidecarMail) ReceiveNetworkMailHere(callback SidecarResultCallback) {
	trace(func() {
		self.networkMail(self.signTimeout(1), callback, func(ctx context.Context, backend sidecarNetworkMailBackend) (string, error) {
			if err := backend.receiveMailHere(ctx); err != nil {
				return "", err
			}
			return SidecarNetworkMailOn, nil
		})
	})
}
