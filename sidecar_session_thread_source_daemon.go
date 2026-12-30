//go:build !ios_extension && !js

package sdk

// sidecar_session_thread_source_daemon.go -- a thread's events and record from the
// daemon that owns the core. The events have a channel of their own, so that
// waiting for one holds no other call of the app.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarThreadDaemonSource struct {
	// one read of the events at a time, on their channel
	pollLock   sync.Mutex
	poll       *sidecarHarnessRemotePoll
	pollRemote sidecarBackend
	// the threads that are open there: the last one's release ends the channel
	openCount int
}

func newSidecarThreadDaemon() sidecarThreadDaemon {
	return &sidecarThreadDaemonSource{}
}

func (self *sidecarThreadDaemonSource) open(ctx context.Context, remote sidecarBackend, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	func() {
		self.pollLock.Lock()
		defer self.pollLock.Unlock()
		self.openCount += 1
	}()
	release := sync.OnceFunc(func() {
		self.pollLock.Lock()
		defer self.pollLock.Unlock()
		self.openCount -= 1
		if self.poll != nil && self.openCount == 0 {
			self.poll.close()
			self.poll = nil
		}
	})
	params := &sidecarControlHarnessEventsParams{Agent: agentId, Thread: true}
	if agentId == "" {
		params.Run = runId
	}
	reply, err := self.call(ctx, remote, params)
	var refusal *sidecarControlError
	switch {
	case err == nil && reply.Thread != nil:
		return sidecarThreadStartOf(reply.Thread), release, nil
	case err != nil && !errors.As(err, &refusal):
		release()
		return nil, nil, err
	}
	if agentId == "" {
		release()
		return sidecarThreadRecordStart(runId)
	}
	// a daemon from an earlier version, or an agent it does not have
	if _, err = self.call(ctx, remote, &sidecarControlHarnessEventsParams{Agent: agentId}); err == nil {
		return &sidecarThreadStart{agentId: agentId, runId: runId, noRecord: true}, release, nil
	}
	release()
	if !errors.As(err, &refusal) {
		return nil, nil, err
	}
	return sidecarThreadRecordStart(runId)
}

// One call for an agent's events, on the thread's own channel.
func (self *sidecarThreadDaemonSource) call(
	ctx context.Context, remote sidecarBackend, params *sidecarControlHarnessEventsParams,
) (*sidecarControlHarnessEventsReply, error) {
	self.pollLock.Lock()
	defer self.pollLock.Unlock()
	if err := ctx.Err(); err != nil {
		// a read that was given up is not to open the channel again
		return nil, err
	}
	if self.poll == nil || self.pollRemote != remote {
		if self.poll != nil {
			self.poll.close()
		}
		self.poll, self.pollRemote = newSidecarHarnessRemotePoll(remote), remote
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer self.poll.endWithBackend(cancel)()
	params.Network = sidecarBackendNetwork(remote)
	reply := &sidecarControlHarnessEventsReply{}
	if err := self.poll.call(ctx, sidecarControlMethodHarnessEvents, params, reply); err != nil {
		return nil, err
	}
	if params.Network != sidecarBackendNetwork(remote) {
		return nil, errSidecarViewNetworkChanged
	}
	return reply, nil
}

func (self *sidecarThreadDaemonSource) events(ctx context.Context, remote sidecarBackend, agentId string, after uint64, wait time.Duration) (*sidecarThreadEvents, error) {
	read, err := self.call(ctx, remote, &sidecarControlHarnessEventsParams{Agent: agentId, After: after, WaitMs: wait.Milliseconds()})
	if err != nil {
		return nil, err
	}
	return &sidecarThreadEvents{events: sidecarThreadEventsOf(read.Events), next: read.Next, gap: read.Gap, closed: read.Closed}, nil
}

func (self *sidecarThreadDaemonSource) page(ctx context.Context, remote sidecarBackend, args *sidecar.SessionPageArgs) (*sidecar.SessionPage, error) {
	return sidecarDaemonCall[sidecar.SessionPage](ctx, remote, sidecar.HarnessDaemonMethodSessionPage, true, func(network string) any {
		return &sidecar.HarnessSessionPageParams{Network: network, SessionPageArgs: *args}
	})
}

func (self *sidecarThreadDaemonSource) part(ctx context.Context, remote sidecarBackend, args *sidecar.SessionPartArgs) (*sidecar.SessionPartRange, error) {
	return sidecarDaemonCall[sidecar.SessionPartRange](ctx, remote, sidecar.HarnessDaemonMethodSessionPart, true, func(network string) any {
		return &sidecar.HarnessSessionPartParams{Network: network, SessionPartArgs: *args}
	})
}

func (self *sidecarThreadDaemonSource) deviceNames(ctx context.Context, remote sidecarBackend) (map[sidecar.Id]string, error) {
	reply, err := sidecarDaemonCall[sidecarControlDevicesListReply](ctx, remote, sidecarControlMethodDevicesList, false, func(network string) any {
		return &sidecarControlDevicesParams{Network: network}
	})
	if err != nil {
		return nil, err
	}
	names := map[sidecar.Id]string{}
	for _, device := range sidecarDevicesOfControl(reply.Devices) {
		names[sidecar.Id(device.SidecarId.id)] = sidecarShownText(device.Name)
	}
	return names, nil
}

func (self *sidecarThreadDaemonSource) stopAskingAway(ctx context.Context, remote sidecarBackend, agentId string) error {
	_, err := sidecarDaemonCall[json.RawMessage](ctx, remote, sidecar.HarnessDaemonMethodStopAskingAway, true, func(network string) any {
		return &sidecar.HarnessStopAskingAwayParams{Network: network, Agent: agentId}
	})
	return err
}

// Told apart: a daemon that has no such method yet, and one that lets the
// person's own app alone read a run's text.
func (self *sidecarThreadDaemonSource) readError(err error) error {
	var refusal *sidecarControlError
	switch {
	case !errors.As(err, &refusal):
		return err
	case refusal.Code == sidecarControlCodeMethodNotFound:
		return errSidecarThreadUnavailable
	case refusal.Message == sidecar.ErrHarnessPersonOnly.Error():
		return &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return err
}
