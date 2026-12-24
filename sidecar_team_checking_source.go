//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_checking_source.go -- where the Team page hears of the check of
// the network's log (sidecar_team_checking.go): the config follower of this
// device's sidecar, in place or through `ur daemon`'s status.

import (
	"context"

	"github.com/urnetwork/connect"
)

// The member device's side. A core without it tells of no check.
type sidecarTeamCheckingCore interface {
	// The check that runs now, nil for none.
	checking(ctx context.Context) (*SidecarTeamChecking, error)
}

func (self *sidecarTeamLocalCore) checking(ctx context.Context) (*SidecarTeamChecking, error) {
	follower := self.local.ConfigFollower()
	if follower == nil {
		return nil, nil
	}
	checking := follower.Status().Checking
	if checking == nil {
		return nil, nil
	}
	return &SidecarTeamChecking{DoneCount: int64(checking.Done), TotalCount: int64(checking.Total)}, nil
}

func (self *sidecarTeamRemoteCore) checking(ctx context.Context) (*SidecarTeamChecking, error) {
	networkId, ok := self.networkId()
	if !ok {
		return nil, nil
	}
	reply := &sidecarControlStatus{}
	if err := self.remote.call(ctx, sidecarControlMethodStatus, nil, false, reply); err != nil {
		return nil, err
	}
	for _, network := range reply.Networks {
		if network.NetworkId == nil || connect.Id(network.NetworkId.id) != networkId || network.ConfigChecking == nil {
			continue
		}
		return &SidecarTeamChecking{DoneCount: network.ConfigChecking.Done, TotalCount: network.ConfigChecking.Total}, nil
	}
	return nil, nil
}

// See sidecarTeamOverviewSource. The core tells no one of its progress, so it is asked: often while a check runs, and
// now and then for one that starts later.
func (self *sidecarTeamCoreSource) listenChecking(changed func(checking *SidecarTeamChecking)) Sub {
	core, ok := self.team.core.(sidecarTeamCheckingCore)
	if !ok {
		return newSub(func() {})
	}
	ctx, cancel := context.WithCancel(self.owner.ctx)
	go connect.HandleError(func() {
		defer cancel()
		sidecarTeamFollowChecking(ctx, self.settings, core.checking, changed)
	})
	return newSub(cancel)
}

// Tells changed of every answer of read that differs from the one before, none at first, until ctx ends.
func sidecarTeamFollowChecking(ctx context.Context, settings *sidecarTeamSourceSettings,
	read func(ctx context.Context) (*SidecarTeamChecking, error), changed func(checking *SidecarTeamChecking)) {
	last := (*SidecarTeamChecking)(nil)
	for {
		checking, err := read(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil && ((checking == nil) != (last == nil) || checking != nil && *checking != *last) {
			last = checking
			changed(checking)
		}
		wait := settings.CheckingIdleInterval
		if last != nil {
			wait = settings.CheckingInterval
		}
		if sidecarViewWait(ctx, wait) != nil {
			return
		}
	}
}
