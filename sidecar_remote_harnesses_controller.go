//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"github.com/urnetwork/sidecar"
)

// Local observations and signed devices. The list opens no remote session.
func (self *SidecarRemoteHarnesses) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args.local == nil {
			return self.pairedList("")
		}
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		ctx, cancel := context.WithTimeout(self.ctx(), self.settings.ReadTimeout)
		defer cancel()
		view, err := self.args.local.RemoteHarnessList(ctx)
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		if errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
			return `{"refusal":{"code":"refused"}}`, nil
		}
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(view)
		return string(data), err
	})
}

// Notify from a fresh verified list. Closing either the owner or the
// subscription unregisters the callback once, outside any controller lock.
func (self *SidecarRemoteHarnesses) AddListener(listener SidecarRemoteHarnessesListener) Sub {
	sub, _ := traceWithReturn(func() Sub { return self.watchList(listener, self.List, "") })
	return sub
}

// Read with the original member id on every notification. A refusal
// contains no rows, including when the app changed accounts.
func (self *SidecarRemoteHarnesses) AddListenerForMember(expectedMemberId string, listener SidecarRemoteHarnessesListener) Sub {
	expectedMemberId = idTextOf(expectedMemberId)
	sub, _ := traceWithReturn(func() Sub {
		member, err := sidecar.ParseId(expectedMemberId)
		if err != nil || member == (sidecar.Id{}) {
			return newSub(func() {})
		}
		return self.watchList(listener, func() (string, error) { return self.ListForMember(expectedMemberId) }, expectedMemberId)
	})
	return sub
}

// Neither termination nor publication runs while a controller lock is held.
func (self *SidecarRemoteHarnesses) watchList(listener SidecarRemoteHarnessesListener, read func() (string, error), expected string) Sub {
	if listener == nil || self.isClosed() {
		return newSub(func() {})
	}
	if self.args.local == nil {
		return self.watchPaired(expected, listener)
	}
	var closed atomic.Bool
	detach := self.args.local.WatchRemoteHarnesses(func() {
		if closed.Load() || self.isClosed() {
			return
		}
		snapshot, err := read()
		if err == nil && !closed.Load() && !self.isClosed() {
			listener.OnChange(snapshot)
		}
	})
	closeOnce := sync.OnceFunc(func() {
		closed.Store(true)
		if detach != nil {
			detach()
		}
	})
	stop := context.AfterFunc(self.ctx(), closeOnce)
	return newSub(func() { stop(); closeOnce() })
}

// Keep the admitted session until its replacement or owner teardown.
func (self *SidecarRemoteHarnesses) hold(key string, link io.Closer) error {
	self.stateLock.Lock()
	if self.closed {
		self.stateLock.Unlock()
		link.Close()
		return sidecar.ErrSidecarClosed
	}
	if self.links == nil {
		self.links = map[string]io.Closer{}
	}
	old := self.links[key]
	self.links[key] = link
	self.stateLock.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

// Open one of the person's existing native sessions on the selected host.
func (self *SidecarRemoteHarnesses) Attach(harness string, sessionId string) (string, error) {
	harness = sidecarHarnessNameOf(harness)
	return traceWithReturnError(func() (string, error) {
		if self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		id, err := sidecar.ParseId(sessionId)
		if err != nil || id == (sidecar.Id{}) {
			return "", errSidecarRemoteHarnessesRequest
		}
		link, err := self.args.local.AttachRemoteHarness(self.ctx(), harness, id)
		if err != nil {
			return "", err
		}
		row, err := link.SessionAgent(self.ctx())
		if err != nil || row.Run != id {
			link.Close()
			return "", errSidecarRemoteHarnessesRequest
		}
		if err := self.hold("session:"+harness, link); err != nil {
			return "", err
		}
		return row.Id.String(), nil
	})
}

// Keep one read-only management link per admitted target.
func (self *SidecarRemoteHarnesses) Manage(harness string) error {
	harness = sidecarHarnessNameOf(harness)
	return traceWithError(func() error {
		if self.args.local == nil {
			return ErrSidecarComputeNotBuilt
		}
		if self.isClosed() {
			return sidecar.ErrSidecarClosed
		}
		link, err := self.args.local.OpenHarnessManagement(self.ctx(), harness)
		if err != nil {
			return err
		}
		return self.hold("manage:"+harness, link)
	})
}
