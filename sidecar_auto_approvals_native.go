//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The remote settings read's refusals (SAFE-M13-10): no live pairing to name the network, an answer that crossed a
// change of the paired identity, and an answer that leaves out the switch or the acknowledgment.
var (
	errSidecarAutoApprovalsUnpaired     = errors.New("approval settings require a paired network")
	errSidecarAutoApprovalsScopeChanged = errors.New("the approval settings scope changed")
	errSidecarAutoApprovalsIncomplete   = errors.New("the daemon returned incomplete approval settings")
)

// The daemon's approval settings methods a remote-mode app calls (DESIGN-COMPUTE §27.10; DESIGN §5.8): the read, and
// the switch's Confirm method, which the app calls only once the person confirmed in its UI.
const (
	sidecarControlMethodApprovalsSettings = "approvals.settings"
	sidecarControlMethodApprovalsHistory  = "approvals.history"
	sidecarControlMethodApprovalsMode     = "approvals.mode"
)

// approvals.settings' params: the paired network.
type sidecarControlApprovalsParams struct {
	Network string `json:"network,omitempty"`
}

// approvals.mode's params: the paired network and the switch.
type sidecarControlApprovalsModeParams struct {
	Network string `json:"network,omitempty"`
	Mode    string `json:"mode"`
}

// Settings returns the stored mode and the current personal disclosure status as JSON, beside the network's say,
// today's count and approvals:auto's summary line where they read (SafetyApprovalOverview): the local core's read on a
// native backend, the daemon's approvals.settings in remote mode, checked whole and only for a live pairing
// (remoteSettings).
func (self *SidecarAutoApprovals) Settings() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.remoteSettings(remote)
		}
		settings, err := local.SafetyApprovalOverview(self.ctx)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(settings)
		if self.ctx.Err() != nil {
			return "", sidecar.ErrSidecarClosed
		}
		return string(data), err
	})
}

// The daemon's approvals.settings for the paired network, read only while a pairing binds a network and a generation
// (a logout clears the generation while the backend keeps following the network), refused unsent otherwise. The reply
// must name the switch, a disclosure version and the acknowledgment, even where it is false, and is discarded when the
// owner closes or the paired scope (network, generation floor, identity revision, sidecar_id) moves while it is out, so
// an answer for an identity the app no longer follows never shows as the person's settings.
func (self *SidecarAutoApprovals) remoteSettings(remote sidecarBackend) (string, error) {
	scope := sidecarAutoApprovalsRemoteScopeOf(remote)
	if scope.closed || self.closed(remote) {
		return "", sidecar.ErrSidecarClosed
	}
	if scope.network == "" || scope.generation <= 0 {
		return "", errSidecarAutoApprovalsUnpaired
	}
	reply := &struct {
		sidecar.SafetyApprovalOverview
		// The acknowledgment, required even where it is false.
		Acknowledged *bool `json:"acknowledged"`
	}{}
	err := remote.call(self.ctx, sidecarControlMethodApprovalsSettings,
		&sidecarControlApprovalsParams{Network: scope.network}, false, reply)
	if self.closed(remote) {
		return "", sidecar.ErrSidecarClosed
	}
	if err != nil {
		return "", err
	}
	if reply.Acknowledged == nil || reply.DisclosureVersion == 0 || (reply.Preference != "ask" && reply.Preference != "auto") {
		return "", errSidecarAutoApprovalsIncomplete
	}
	settings := &reply.SafetyApprovalOverview
	settings.Acknowledged = *reply.Acknowledged
	data, err := json.Marshal(settings)
	current := sidecarAutoApprovalsRemoteScopeOf(remote)
	if current.closed || self.closed(remote) {
		return "", sidecar.ErrSidecarClosed
	}
	if current != scope {
		return "", errSidecarAutoApprovalsScopeChanged
	}
	return string(data), err
}

// Whether the owner closed this wrapper or the remote backend ended.
func (self *SidecarAutoApprovals) closed(remote sidecarBackend) bool {
	if self.ctx != nil && self.ctx.Err() != nil {
		return true
	}
	if backend, ok := remote.(*sidecarRemoteBackend); ok && backend.ctx.Err() != nil {
		return true
	}
	return false
}

// The paired network and the identity the remote backend follows there, compared whole before and after a read.
type sidecarAutoApprovalsRemoteScope struct {
	network    string
	generation int64
	sidecarId  string
	revision   uint64
	closed     bool
}

// The production remote backend's binding, snapshotted under its stateLock in one piece; another backend's through
// the seam's reads, which hold no identity revision.
func sidecarAutoApprovalsRemoteScopeOf(remote sidecarBackend) sidecarAutoApprovalsRemoteScope {
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok {
		scope := sidecarAutoApprovalsRemoteScope{network: sidecarSupportNetwork(remote), generation: remote.generation()}
		if sidecarId := remote.sidecarId(); sidecarId != nil {
			scope.sidecarId = sidecarId.String()
		}
		return scope
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	scope := sidecarAutoApprovalsRemoteScope{
		generation: backend.generationFloor,
		revision:   backend.identityRevision,
		closed:     backend.closed,
	}
	if backend.networkId != nil {
		scope.network = backend.networkId.String()
	}
	if backend.status.sidecarId != nil {
		scope.sidecarId = backend.status.sidecarId.String()
	}
	return scope
}

// History returns the plain history of automatic decisions as JSON (DESIGN-COMPUTE §27.9; QD-1676; SAFE-M13-11): each
// decision as "approved automatically by this device's check", naming the device and the model, never the person, with
// what the record holds of what the check read, newest first. The local core reads the member's vault; in remote mode
// the daemon's approvals.history answers as it wrote it.
func (self *SidecarAutoApprovals) History() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			if err := remote.call(self.ctx, sidecarControlMethodApprovalsHistory,
				&sidecarControlApprovalsParams{Network: sidecarSupportNetwork(remote)}, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		history, err := local.SafetyAutoHistory(self.ctx, &sidecar.SafetyHistoryArgs{})
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(history)
		if self.ctx.Err() != nil {
			return "", sidecar.ErrSidecarClosed
		}
		return string(data), err
	})
}

// SetSettings saves the mode the person selected in the app's UI. The input is an object with a single field, mode. In
// remote mode the switch goes to the daemon's approvals.mode as a confirmed call, after the same strict parse the local
// write makes, so nothing malformed is sent.
func (self *SidecarAutoApprovals) SetSettings(settingsJson string) error {
	return traceWithError(func() error {
		local, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			mode, err := sidecar.SafetyApprovalModeOf(settingsJson)
			if err != nil {
				return err
			}
			var result json.RawMessage
			// a session of its own, as for the harness's preferences (SidecarHarness.setPreferences)
			return sidecarCallApart(self.ctx, remote, sidecarControlMethodApprovalsMode,
				&sidecarControlApprovalsModeParams{Network: sidecarSupportNetwork(remote), Mode: mode}, true, &result)
		}
		return local.SetSafetyApprovalSettings(self.ctx, &sidecar.MemberHarnessConfigUpdateArgs{
			Origin: sidecar.SidecarActConfirmed,
		}, settingsJson)
	})
}

// The local core, else the daemon in remote mode, while the SDK wrapper's operation context is available.
func (self *SidecarAutoApprovals) backend() (*sidecar.Sidecar, sidecarBackend, error) {
	if self.ctx != nil && self.ctx.Err() != nil {
		return nil, nil, sidecar.ErrSidecarClosed
	}
	switch {
	case self.args == nil:
	case self.args.local != nil:
		return self.args.local, nil, nil
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, ErrSidecarComputeNotBuilt
}
