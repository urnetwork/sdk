//go:build js && wasm && sidecar_page

// ur.io's page Worker's own approval gate (sidecar's page_approval_gate.go; CO-48, DESIGN-COMPUTE D-HARN-15). An outward
// call of the page's Harness waits here for its person, whom the page's approval channel asks. The gate is installed once
// the browser is admitted, and withdrawn with the network. It reads one member replica, so a browser that joins another
// device's store, which retires that replica, gets a gate over the one the join opened.

package main

import (
	"context"

	"github.com/urnetwork/connect"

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
	removeEvents := network.local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	go connect.HandleError(func() {
		defer close(self.done)
		defer removeEvents()
		runPageApprovalGate(ctx, wake, func() <-chan struct{} {
			_, changed := network.local.WatchMemberReplica()
			return changed
		}, network.installApprovalGate)
	})
	return self, nil
}

// Installs a gate as soon as there is one to install, and again each time the replica it reads retired, until ctx ends. A
// refused install is tried again at the next wake or change of the network's replica. install answers the gate's removal,
// nil where a gate already stands, and the end of the replica it reads. Its ctx ends with that gate, which ends the
// gate's polling of a store the browser left.
func runPageApprovalGate(ctx context.Context, wake <-chan struct{}, changed func() <-chan struct{}, install func(ctx context.Context) (func(), <-chan struct{}, error)) {
	for ctx.Err() == nil {
		// armed first, so no change is missed
		moved := changed()
		gateCtx, end := context.WithCancel(ctx)
		remove, retired, err := install(gateCtx)
		if err != nil {
			end()
			select {
			case <-ctx.Done():
			case <-wake:
			case <-moved:
			}
			continue
		}
		select {
		case <-ctx.Done():
		case <-retired:
		}
		if remove != nil {
			remove()
		}
		end()
	}
}

// Installs the gate over the network's member replica once it stands, and answers its removal and the replica's end. An
// error where the browser is not admitted yet.
func (self *pageNetwork) installApprovalGate(ctx context.Context) (func(), <-chan struct{}, error) {
	if self.local.Identity() == nil {
		return nil, nil, sidecar.ErrSidecarNoIdentity
	}
	if _, _, err := self.standingReplica(); err != nil {
		follower := self.local.ConfigFollower()
		if follower == nil {
			return nil, nil, err
		}
		if _, err := follower.WaitStanding(ctx); err != nil {
			return nil, nil, err
		}
	}
	self.replicaLock.Lock()
	replica := self.replica
	self.replicaLock.Unlock()
	if replica == nil {
		return nil, nil, sidecar.ErrSidecarClosed
	}
	remove, err := replica.InstallPageApprovalGate(ctx)
	return remove, replica.Done(), err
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
