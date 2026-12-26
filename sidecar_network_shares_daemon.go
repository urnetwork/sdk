//go:build !ios_extension && !js

package sdk

// sidecar_network_shares_daemon.go -- the shares with other networks over the daemon that has the member's core
// (sidecar's bridge_share_wire.go). An act goes as confirmed: the app asked the person for it.

import (
	"context"
	"errors"
	"net/netip"

	"github.com/urnetwork/sidecar"
)

// See sidecarNetworkSharesDaemon.
type sidecarNetworkSharesDaemonCalls struct {
	remote sidecarBackend
}

func sidecarNetworkSharesDaemonOf(remote sidecarBackend) sidecarNetworkSharesDaemon {
	return &sidecarNetworkSharesDaemonCalls{remote: remote}
}

func (self *sidecarNetworkSharesDaemonCalls) list(ctx context.Context) (*sidecar.BridgeShareList, error) {
	reply, err := sidecarDaemonCall[sidecar.DaemonBridgeSharesReply](ctx, self.remote, sidecar.DaemonMethodBridgeShares, false, func(network string) any {
		return &sidecar.DaemonBridgeSharesParams{Network: network}
	})
	if err != nil {
		return nil, err
	}
	return reply.List, nil
}

func (self *sidecarNetworkSharesDaemonCalls) candidates(ctx context.Context) ([]*sidecar.BridgeShareCandidate, error) {
	reply, err := sidecarDaemonCall[sidecar.DaemonBridgeSharesReply](ctx, self.remote, sidecar.DaemonMethodBridgeShares, false, func(network string) any {
		return &sidecar.DaemonBridgeSharesParams{Network: network, Candidates: true}
	})
	if err != nil {
		return nil, err
	}
	return reply.Candidates, nil
}

func (self *sidecarNetworkSharesDaemonCalls) invite(ctx context.Context, named []*sidecarNetworkShareNamed) (*sidecarNetworkShareInvited, error) {
	targets := []*sidecar.DaemonBridgeShareTargetParams{}
	for _, target := range named {
		targets = append(targets, &sidecar.DaemonBridgeShareTargetParams{
			Host: target.host.String(), Prefix: target.prefix.String(), Protocol: target.protocol, FirstPort: target.port, LastPort: target.port,
		})
	}
	reply, err := sidecarDaemonCall[sidecar.DaemonBridgeInviteReply](ctx, self.remote, sidecar.DaemonMethodBridgeInvite, true, func(network string) any {
		return &sidecar.DaemonBridgeInviteParams{Network: network, Targets: targets}
	})
	switch {
	case err != nil:
		return nil, err
	case reply.Code == "":
		return nil, errors.New("the daemon didn't say the invite's code")
	}
	return &sidecarNetworkShareInvited{code: reply.Code, endsAtMillis: sidecarNetworkShareMillis(reply.ExpireTime)}, nil
}

func (self *sidecarNetworkSharesDaemonCalls) look(ctx context.Context, code string) (*sidecar.BridgeShareOffer, error) {
	return sidecarDaemonCall[sidecar.BridgeShareOffer](ctx, self.remote, sidecar.DaemonMethodBridgeLookInvite, true, func(network string) any {
		return &sidecar.DaemonBridgeLookInviteParams{Network: network, Code: code}
	})
}

func (self *sidecarNetworkSharesDaemonCalls) accept(ctx context.Context, code string, digest string) error {
	reply, err := sidecarDaemonCall[sidecar.DaemonBridgeAcceptInviteReply](ctx, self.remote, sidecar.DaemonMethodBridgeAcceptInvite, true, func(network string) any {
		return &sidecar.DaemonBridgeAcceptInviteParams{Network: network, Code: code, Digest: digest}
	})
	if err != nil {
		return err
	}
	switch sidecar.BridgeShareAcceptStatus(reply.Status) {
	case sidecar.BridgeShareAcceptStatusActive:
		return nil
	case sidecar.BridgeShareAcceptStatusRefusedNoSpace:
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNoRoom}
	case sidecar.BridgeShareAcceptStatusRefusedTooLarge:
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeTooLarge}
	}
	return errors.New("the daemon didn't say what became of the invite")
}

func (self *sidecarNetworkSharesDaemonCalls) preview(
	ctx context.Context, shareId sidecar.Id, nameOf func(host sidecar.Id) string,
) (*sidecarNetworkSharePreview, error) {
	shown, err := sidecarDaemonCall[sidecar.DaemonBridgeSharePreview](ctx, self.remote, sidecar.DaemonMethodBridgeActivate, true, func(network string) any {
		return &sidecar.DaemonBridgeActivateParams{Network: network, ShareId: shareId}
	})
	switch {
	case err != nil:
		return nil, err
	case shown.PreviewDigest == "" || shown.ShareId != shareId:
		return nil, errors.New("the daemon didn't show the share")
	}
	preview := &sidecarNetworkSharePreview{
		checkNumber: shown.ShareKeyFingerprint, source: shown.PreviewDigest,
		isReady: shown.Status == string(sidecar.BridgeShareAcceptStatusActive) && shown.ShareKeyFingerprint != "",
	}
	if shown.AcceptingNetworkId != nil {
		preview.networkId = sidecarNetworkShareIdText(*shown.AcceptingNetworkId)
	}
	for _, target := range shown.Targets {
		prefix, err := netip.ParsePrefix(target.Prefix)
		if err != nil {
			// never less than what the share holds
			return nil, errors.New("the daemon showed a target that can't be read")
		}
		preview.targets = append(preview.targets, sidecarNetworkShareTargetOf(&sidecar.BridgeShareListTarget{
			Index: target.Index, Host: target.HostSidecarId, Prefix: prefix, Protocol: target.Protocol, Ports: target.Ports,
		}, nameOf(target.HostSidecarId)))
	}
	return preview, nil
}

func (self *sidecarNetworkSharesDaemonCalls) turnOn(ctx context.Context, shareId sidecar.Id, preview *sidecarNetworkSharePreview, lifetimeSeconds int64) error {
	digest, ok := preview.source.(string)
	if !ok || digest == "" {
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
	}
	return sidecarNetworkShareFiled(sidecarDaemonCall[sidecar.DaemonBridgeFilingReply](ctx, self.remote, sidecar.DaemonMethodBridgeActivate, true, func(network string) any {
		return &sidecar.DaemonBridgeActivateParams{Network: network, ShareId: shareId, PreviewDigest: digest, LifetimeSeconds: lifetimeSeconds}
	}))
}

func (self *sidecarNetworkSharesDaemonCalls) use(ctx context.Context, shareId sidecar.Id) error {
	return sidecarNetworkShareFiled(sidecarDaemonCall[sidecar.DaemonBridgeFilingReply](ctx, self.remote, sidecar.DaemonMethodBridgeUseShare, true, func(network string) any {
		return &sidecar.DaemonBridgeNetworkShareParams{Network: network, ShareId: shareId}
	}))
}

func (self *sidecarNetworkSharesDaemonCalls) end(ctx context.Context, shareId sidecar.Id) error {
	_, err := sidecarDaemonCall[sidecar.BridgeShareEnded](ctx, self.remote, sidecar.DaemonMethodBridgeEndShare, true, func(network string) any {
		return &sidecar.DaemonBridgeNetworkShareParams{Network: network, ShareId: shareId}
	})
	return err
}

// The daemon's answer to an act that an approval may hold.
func sidecarNetworkShareFiled(reply *sidecar.DaemonBridgeFilingReply, err error) error {
	if err == nil && reply.ApprovalPendingId != nil {
		return &sidecarNetworkShareRefusal{approvalId: reply.ApprovalPendingId.String()}
	}
	return err
}
