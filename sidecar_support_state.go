//go:build !ios_extension && (!js || sidecar_page)

// Support's state as an app follows it (AN-38, AN-50), beside the conversation (sidecar_support_conversation.go):
//
//	AddStateListener(listener)  State's view and Settings' view together, {"state": ..., "settings": ...}, told once as
//	                            the listener is added and again at each change of either: support opened, went off or
//	                            paused, was reached or lost, or the person's switches or the network's restrictions
//	                            changed, on this device or another. Either is null while the core answers an error for
//	                            it, as State does before the network's verified policy is first read; a state's
//	                            reached_at_ms is the one its change read, which a later read alone never moves, and
//	                            unasked is true while an open support wasn't asked for anything yet, as before the
//	                            person agreed to its notice, so that reached says nothing. Local:
//	                            the core's state watch (the root's support_state_watch.go); remote: ur daemon's
//	                            support.state_watch, long-polled on a session of its own, so the backend's call session
//	                            stays free, until the Sub or the Sidecar closes
//
// The conversation's listener (AddListener) hears a change of the settings too, as an update of type settings with no
// entry, and an app reads Settings again on it. Neither listener carries text for a person: the app's words come from
// the codes. A listener runs on its subscription's own goroutine, so an app slow to take a change stalls nothing else,
// and the change it takes next is the latest.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A listener for support's state: each change's JSON, {"state": State's view, "settings": Settings' view}.
type SidecarSupportStateListener interface {
	OnStateChanged(stateJson string)
}

// The type of the update the conversation's listener hears when the settings change: it names no entry.
const sidecarSupportUpdateTypeSettings = "settings"

// One change as the state listener hears it.
type sidecarSupportState struct {
	State    *sidecar.SupportStateView    `json:"state"`
	Settings *sidecar.SupportSettingsView `json:"settings"`
}

// Adds listener for support's state and settings; Close removes it. It hears the current state first, then each change.
// On the remote backend the daemon's first answer comes before this returns, so a daemon with no support client
// answers its error here rather than a listener that never hears.
func (self *SidecarSupport) AddStateListener(listener SidecarSupportStateListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		client, remote, err := self.backend()
		if err != nil {
			return nil, err
		}
		told := ""
		tell := func(change *sidecar.SupportStateChange) {
			encoded, err := json.Marshal(&sidecarSupportState{State: change.State, Settings: change.Settings})
			if err != nil || string(encoded) == told {
				// a daemon that restarted answers its first revision with what the listener already heard
				return
			}
			told = string(encoded)
			listener.OnStateChanged(told)
		}
		ctx, cancel := context.WithCancel(self.ctx())
		if remote == nil {
			go connect.HandleError(func() { followSupportState(ctx, client, tell) })
			return newSub(cancel), nil
		}
		poll := &sidecarSupportStatePoll{support: self, remote: remote}
		first, err := poll.next(ctx)
		if err != nil {
			poll.close()
			cancel()
			return nil, err
		}
		go connect.HandleError(func() {
			defer poll.close()
			tell(first)
			self.followSupportStateRemote(ctx, poll, tell)
		})
		return newSub(cancel), nil
	})
}

// Tells each change of client's state watch in order, from the current one once the watch has read, until ctx ends or
// the client closes.
func followSupportState(ctx context.Context, client *sidecar.SupportClient, tell func(change *sidecar.SupportStateChange)) {
	told := uint64(0)
	for {
		change, changed := client.StateChange()
		if change.Closed {
			return
		}
		if change.Revision != told {
			told = change.Revision
			tell(change)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// Tells each change the daemon answers after poll's last, in order, until ctx ends or the daemon has no
// support.state_watch; after a failure it calls again once its wait passes.
func (self *SidecarSupport) followSupportStateRemote(ctx context.Context, poll *sidecarSupportStatePoll, tell func(change *sidecar.SupportStateChange)) {
	failureCount := 0
	for ctx.Err() == nil {
		if 0 < failureCount {
			reconnect := connect.NewPacedReconnect(self.watchRetryWait(failureCount))
			select {
			case <-ctx.Done():
				return
			case <-reconnect.After():
			}
		}
		revision := poll.revision
		change, err := poll.next(ctx)
		var refusal *sidecarControlError
		switch {
		case errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound:
			// a daemon with no state watch tells no change
			return
		case err != nil:
			failureCount += 1
			continue
		}
		failureCount = 0
		if change.Revision != revision && ctx.Err() == nil {
			tell(change)
		}
	}
}

// The wait before a long poll calls again after failureCount failures in a row: WatchRetryMinInterval, doubling at
// each failure up to WatchRetryMaxInterval.
func (self *SidecarSupport) watchRetryWait(failureCount int) time.Duration {
	wait := self.settings.WatchRetryMinInterval
	for i := 1; i < failureCount && wait < self.settings.WatchRetryMaxInterval; i += 1 {
		wait *= 2
	}
	return min(wait, self.settings.WatchRetryMaxInterval)
}

// A long poll of the daemon's support.state_watch on a session of its own, with the last revision it answered. Used
// from one goroutine at a time.
type sidecarSupportStatePoll struct {
	support  *SidecarSupport
	remote   sidecarBackend
	channel  sidecarControlChannel
	revision uint64
}

// The daemon's change after revision: at once for the first call, else once the revision moves or the daemon's wait
// ends with it unmoved. A session that fails is closed, and the next call dials another.
func (self *sidecarSupportStatePoll) next(ctx context.Context) (*sidecar.SupportStateChange, error) {
	callCtx, cancel := context.WithTimeout(ctx, self.support.settings.WatchCallTimeout)
	defer cancel()
	params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(self.remote), Revision: self.revision}
	change := &sidecar.SupportStateChange{}
	dialer, ownSession := self.remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ownSession {
		if err := self.remote.call(callCtx, sidecarControlMethodSupportStateWatch, params, false, change); err != nil {
			return nil, err
		}
	} else {
		if self.channel == nil {
			channel, err := dialer.dialOwn(callCtx)
			if err != nil {
				return nil, err
			}
			self.channel = channel
		}
		if err := self.channel.call(callCtx, sidecarControlMethodSupportStateWatch, params, false, change); err != nil {
			var refusal *sidecarControlError
			if !errors.As(err, &refusal) {
				// the session is gone; the next call dials another
				self.close()
			}
			return nil, err
		}
	}
	self.revision = change.Revision
	return change, nil
}

// Closes the poll's session, if one is open.
func (self *sidecarSupportStatePoll) close() {
	if self.channel != nil {
		self.channel.close()
		self.channel = nil
	}
}

// A teller of the settings' changes after the first change it hears, each as the conversation's update of type
// settings. Called from one goroutine.
func sidecarSupportSettingsTeller(tell func(update *sidecar.SupportUpdate)) func(change *sidecar.SupportStateChange) {
	heard := false
	var settings *sidecar.SupportSettingsView
	return func(change *sidecar.SupportStateChange) {
		same := settings == change.Settings || (settings != nil && change.Settings != nil && *settings == *change.Settings)
		if heard && same {
			return
		}
		first := !heard
		heard, settings = true, change.Settings
		if !first {
			tell(&sidecar.SupportUpdate{Product: sidecar.SupportProductUrnetwork, Type: sidecarSupportUpdateTypeSettings})
		}
	}
}
