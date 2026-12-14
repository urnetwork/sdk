//go:build !ios_extension && !js

// An app can read whether this SDK instance has attached its Mail or Search component, and hear when one does (AN-51).
//
//	GetComponentState(name)       the snapshot, as versioned JSON: attached, waiting or refused with a reason
//	AddComponentsListener(l)      OnComponentsChanged after a component that waited for the enrollment attaches, so the
//	                              app reads GetComponentState, GetMail or GetSearch again
//
// An app adds the listener first and reads the snapshot after: a change before the read is in it, and one after it is
// told. The listener runs on a goroutine of the SDK's own, under none of its locks, so it may call back into the
// Sidecar. Nothing here runs in the VPN extension.

package sdk

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarComponentStateAttached = "attached"
	sidecarComponentStateWaiting  = "waiting"
	sidecarComponentStateRefused  = "refused"
)

type sidecarComponentStateReply struct {
	Version int    `json:"v"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
}

// A listener for this Sidecar's components: told after a component it requested attaches, so the app reads
// GetComponentState, GetMail or GetSearch again. Changes made while a call runs are told once after it returns.
type SidecarComponentsListener interface {
	OnComponentsChanged()
}

// The local attachment state of "mail" or "search", as versioned JSON. A component requested by this instance
// answers waiting until it attaches. Attachment means GetMail or GetSearch can wrap the component. A refusal
// carries a reason, including remote_unavailable where this SDK has no attachment state for the daemon.
func (self *Sidecar) GetComponentState(name string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		state, reason := self.componentState(name)
		encoded, err := json.Marshal(sidecarComponentStateReply{Version: 1, State: state, Reason: reason})
		return string(encoded), err
	})
}

// Reads the snapshot under the same lock that publishes attachments and closes the SDK instance.
func (self *Sidecar) componentState(name string) (string, string) {
	if self == nil {
		return sidecarComponentStateRefused, "closed"
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || (self.ctx != nil && self.ctx.Err() != nil) {
		return sidecarComponentStateRefused, "closed"
	}
	var componentName string
	switch name {
	case "mail":
		componentName = SidecarComponentMail
	case "search":
		componentName = SidecarComponentEvs
	default:
		return sidecarComponentStateRefused, "unsupported_component"
	}
	if self.remote != nil {
		return sidecarComponentStateRefused, "remote_unavailable"
	}
	if self.local == nil || self.settings == nil {
		return sidecarComponentStateRefused, "closed"
	}
	if self.componentFactoryOf == nil {
		return sidecarComponentStateRefused, "not_built"
	}
	if factory, ok := self.componentFactoryOf(componentName); !ok || factory == nil {
		return sidecarComponentStateRefused, "not_built"
	}
	if self.settings.Components == nil || !self.settings.Components.Contains(componentName) {
		return sidecarComponentStateRefused, "not_configured"
	}

	component, attached := self.components[componentName]
	if !attached {
		return sidecarComponentStateWaiting, "attachment_pending"
	}
	switch componentName {
	case SidecarComponentMail:
		if client, ok := component.(*sidecar.MailClient); ok && client != nil {
			return sidecarComponentStateAttached, ""
		}
	case SidecarComponentEvs:
		if evs, ok := component.(*sidecar.EvsComponent); ok && evs != nil {
			return sidecarComponentStateAttached, ""
		}
	}
	return sidecarComponentStateRefused, "component_unavailable"
}

// Adds listener for the components' attachment (SidecarComponentsListener) until Close on the answer. No call starts
// after the Sidecar's Close returns. On the remote backend, whose snapshot answers remote_unavailable and never
// changes, the listener is never called.
func (self *Sidecar) AddComponentsListener(listener SidecarComponentsListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if self == nil || self.componentsNotify == nil || listener == nil {
			return newSub(func() {})
		}
		remove := self.componentsNotify.add(listener)
		var once sync.Once
		return newSub(func() {
			once.Do(remove)
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Tells the components listeners of each offered change on one goroutine of its own, so no listener runs under a lock
// of the Sidecar or on the thread that enrolled it, and a slow listener holds up no attachment. At most one change
// waits while a round of calls runs; the offers made meanwhile are told in one more round after it. Safe for
// concurrent use.
type sidecarComponentsNotify struct {
	ctx       context.Context
	cancel    context.CancelFunc
	listeners *connect.CallbackList[SidecarComponentsListener]
	// the change waiting for the next round, if any
	changed chan struct{}
	// closed once the delivering goroutine has returned
	done chan struct{}
}

// A notify that delivers until ctx ends or close.
func newSidecarComponentsNotify(ctx context.Context) *sidecarComponentsNotify {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &sidecarComponentsNotify{
		ctx:       cancelCtx,
		cancel:    cancel,
		listeners: connect.NewCallbackList[SidecarComponentsListener](),
		changed:   make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	go self.run()
	return self
}

// Marks a change with zero wait, so it may be called under any lock.
func (self *sidecarComponentsNotify) offer() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// Calls every listener once per round until ctx ends, each call guarded: a listener that panics loses its own call,
// never the app or the other listeners.
func (self *sidecarComponentsNotify) run() {
	defer close(self.done)
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.changed:
		}
		for _, listener := range self.listeners.Get() {
			if self.ctx.Err() != nil {
				return
			}
			trace(listener.OnComponentsChanged)
		}
	}
}

// Adds listener, until the answer is called.
func (self *sidecarComponentsNotify) add(listener SidecarComponentsListener) func() {
	listenerId := self.listeners.Add(listener)
	return func() {
		self.listeners.Remove(listenerId)
	}
}

// Ends delivery without waiting, so a listener may call it: no listener call starts after it returns, though one
// already running finishes.
func (self *sidecarComponentsNotify) close() {
	self.cancel()
}
