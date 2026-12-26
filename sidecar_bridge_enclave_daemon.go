//go:build !ios_extension && !js

package sdk

// sidecar_bridge_enclave_daemon.go -- New enclave on Account › Bridge as an app asks
// for it (sidecar_bridge_enclave_source.go): over the core of this process or ur
// daemon's, with the approvals of this device.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods for it (the root's cli/cmd_enclave_again.go).
const (
	sidecarControlMethodEnclaveAgainOffer  = "enclave.again_offer"
	sidecarControlMethodEnclaveAgain       = "enclave.again"
	sidecarControlMethodEnclaveAgainWait   = "enclave.again_wait"
	sidecarControlMethodEnclaveAgainCancel = "enclave.again_cancel"
)

// How long a wait on a daemon that doesn't answer rests before it asks again.
const sidecarBridgeWaitInterval = 2 * time.Second

type sidecarControlEnclaveAgainParams struct {
	Network   string                     `json:"network,omitempty"`
	Offer     *sidecar.EnclaveAgainOffer `json:"offer,omitempty"`
	EnclaveId *sidecar.Id                `json:"enclave_id,omitempty"`
}

type sidecarBridgeRemoteLauncher struct {
	ctx    context.Context
	remote sidecarBackend
}

func (self *sidecarBridgeRemoteLauncher) AgainOffer(ctx context.Context) (*sidecar.EnclaveAgainOffer, error) {
	return sidecarDaemonCall[sidecar.EnclaveAgainOffer](ctx, self.remote, sidecarControlMethodEnclaveAgainOffer, false, func(network string) any {
		return &sidecarControlEnclaveAgainParams{Network: network}
	})
}

func (self *sidecarBridgeRemoteLauncher) AgainAnswer(ctx context.Context, shown sidecar.EnclaveAgainOffer, origin sidecar.SidecarActOrigin) (*sidecar.EnclaveAgainAnswer, error) {
	return sidecarDaemonCall[sidecar.EnclaveAgainAnswer](ctx, self.remote, sidecarControlMethodEnclaveAgain, origin == sidecar.SidecarActConfirmed, func(network string) any {
		return &sidecarControlEnclaveAgainParams{Network: network, Offer: &shown}
	})
}

// It lasts as long as the person takes, so it has a session of its own: the app's other
// calls go on meanwhile. One that was cut off asks again.
func (self *sidecarBridgeRemoteLauncher) AgainWait(ctx context.Context, id sidecar.Id) (*sidecar.EnclaveAgainState, error) {
	for {
		params := &sidecarControlEnclaveAgainParams{Network: sidecarSupportNetwork(self.remote), EnclaveId: &id}
		state := &sidecar.EnclaveAgainState{}
		var err error
		if remote, ok := self.remote.(*sidecarRemoteBackend); ok {
			err = remote.callOnOwnSession(ctx, sidecarControlMethodEnclaveAgainWait, params, state)
		} else {
			err = self.remote.call(ctx, sidecarControlMethodEnclaveAgainWait, params, false, state)
		}
		var refusal *sidecarControlError
		if err == nil || errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteClosed) {
			return state, err
		}
		if err := sidecarViewWait(ctx, sidecarBridgeWaitInterval); err != nil {
			return nil, err
		}
	}
}

func (self *sidecarBridgeRemoteLauncher) AgainCancel(id sidecar.Id, origin sidecar.SidecarActOrigin) error {
	params := &sidecarControlEnclaveAgainParams{Network: sidecarSupportNetwork(self.remote), EnclaveId: &id}
	return self.remote.call(self.ctx, sidecarControlMethodEnclaveAgainCancel, params, origin == sidecar.SidecarActConfirmed, &sidecarEnclaveLaunchResult{})
}

func newSidecarBridgeEnclaveActs(owner *Sidecar) *sidecarBridgeEnclaveActs {
	return &sidecarBridgeEnclaveActs{
		launcher: func(ctx context.Context) (sidecarBridgeLauncher, error) {
			core, remote := owner.viewBackends()
			switch {
			case core != nil:
				return core.EnclaveLauncher()
			case remote != nil:
				return &sidecarBridgeRemoteLauncher{ctx: ctx, remote: remote}, nil
			}
			return nil, errSidecarViewUnavailable
		},
		approve: func(ctx context.Context, approvalId sidecar.Id, requestSha256 string) error {
			approvals := owner.GetApprovals()
			if approvals == nil {
				return errSidecarViewUnavailable
			}
			_, err := approvals.decideRequestWithCtx(ctx, newId(approvalId), requestSha256, SidecarDecisionApprove, nil)
			return err
		},
		approveTimeout: func() time.Duration {
			if approvals := owner.GetApprovals(); approvals != nil {
				return approvals.approveTimeout()
			}
			return 0
		},
		enclaves: func(ctx context.Context) *SidecarEnclaves { return owner.Enclaves() },
	}
}
