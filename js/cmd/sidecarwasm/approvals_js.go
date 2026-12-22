//go:build js && wasm && sidecar_page

// ur.io's page Worker's own approval gate (sidecar's page_approval_gate.go; CO-48, DESIGN-COMPUTE D-HARN-15). An outward
// call of the page's Harness waits here for its person, whom the page's approval channel asks. The gate is installed once
// the browser is admitted, and withdrawn with the network.

package main

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The part's name in the network's status.
const pageApprovalsComponentName = "approvals"

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageApprovalsComponentName, start: startPageApprovals})
}

// The network's gate, which its goroutine installs and removes.
type pageApprovals struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Waits for the browser's admission. A network opened without member operations, and a quick burner, file nothing.
func startPageApprovals(network *pageNetwork) (pageComponent, error) {
	if !network.memberDevice || network.ephemeral {
		return nil, sidecar.ErrSidecarApprovalNotEligible
	}
	ctx, cancel := context.WithCancel(network.ctx)
	self := &pageApprovals{cancel: cancel, done: make(chan struct{})}
	// an event only wakes the loop, since its goroutine must not block; capacity one, so events coalesce
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	removeEvents := network.local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	go func() {
		defer close(self.done)
		defer removeEvents()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
			remove, err := network.installApprovalGate(ctx)
			if err != nil {
				continue
			}
			<-ctx.Done()
			if remove != nil {
				remove()
			}
			return
		}
	}()
	return self, nil
}

// Installs the gate over the network's member replica once it stands. An error where the browser is not admitted yet.
func (self *pageNetwork) installApprovalGate(ctx context.Context) (func(), error) {
	if self.local.Identity() == nil {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	if _, _, err := self.standingReplica(); err != nil {
		follower := self.local.ConfigFollower()
		if follower == nil {
			return nil, err
		}
		if _, err := follower.WaitStanding(ctx); err != nil {
			return nil, err
		}
	}
	self.replicaLock.Lock()
	replica := self.replica
	self.replicaLock.Unlock()
	if replica == nil {
		return nil, sidecar.ErrSidecarClosed
	}
	return replica.InstallPageApprovalGate(ctx)
}

// Withdraws the gate at sign-out, as the network's credentials are.
func (self *pageApprovals) SignedOut() {
	self.Close()
}

// Ends the wait, or takes the gate off the Sidecar.
func (self *pageApprovals) Close() {
	self.cancel()
	<-self.done
}
