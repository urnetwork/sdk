//go:build !ios_extension && !sidecar_page

package sdk

// peer_list_off.go -- why the live list of peers is empty (PeerViewController.
// GetListOff). The platform shows a network's devices to each other live while
// it has few enough of them (server model.NetworkPeersMaxRecentClients), and in
// a larger one each device hears of no peer. The list alone can't tell that from
// being the only one online, so once it stays empty the server is asked.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"
)

type peerListOffSettings struct {
	// how long the list stays empty before the server is asked: the peers come
	// a moment after this device connects
	EmptyDelay time.Duration
	// how long an answer holds, for every controller of the api, and how often
	// it is asked again while the list stays empty
	AnswerMaxAge time.Duration
	// how long after a request that failed
	RetryDelay     time.Duration
	RequestTimeout time.Duration
	// time.After, replaced only by tests
	after func(timeout time.Duration) <-chan time.Time
}

func defaultPeerListOffSettings() *peerListOffSettings {
	return &peerListOffSettings{
		EmptyDelay:     5 * time.Second,
		AnswerMaxAge:   time.Hour,
		RetryDelay:     time.Minute,
		RequestTimeout: 30 * time.Second,
		after:          time.After,
	}
}

// Asks whether the list is off while it stays empty, until the controller ends.
func (self *PeerViewController) followListOff() {
	settings := self.listOffSettings
	delay := settings.EmptyDelay
	for {
		// taken before the count is read, so a change in between is heard
		changed := self.connectedMonitor.NotifyChannel()
		var due <-chan time.Time
		if self.GetConnectedCount() == 0 {
			due = settings.after(delay)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-changed:
			delay = settings.EmptyDelay
		case <-due:
			delay = settings.RetryDelay
			if self.readListOff() {
				delay = settings.AnswerMaxAge
			}
		}
	}
}

// Asks once, and says whether that settles it for AnswerMaxAge. A device without
// a network credential can't ask, and its list is on as far as it knows.
func (self *PeerViewController) readListOff() bool {
	api := self.device.GetApi()
	if api == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.listOffSettings.RequestTimeout)
	defer cancel()
	off, err := api.readNetworkPeersOff(ctx, self.listOffSettings.AnswerMaxAge)
	if err != nil {
		return errors.Is(err, ErrNetworkCredentialRequired)
	}
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		// peers that came in the meantime say it better
		off = off && self.connectedCount == 0
		if off == self.listOff {
			return false
		}
		self.listOff = off
		return true
	}()
	if changed {
		self.peersChanged()
	}
	return true
}

func (self *PeerViewController) startListOff() {
	go connect.HandleError(self.followListOff)
}
