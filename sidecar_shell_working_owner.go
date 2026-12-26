//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The daemon's answer for Bot's icon, from its memory (sidecar agents_working_daemon.go).
const sidecarControlMethodAgentsWorking = "agents.working"

// The wait after each answer of agents.working before it is asked again.
const sidecarShellWorkingPollInterval = time.Second

type sidecarControlAgentsWorkingParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarControlAgentsWorkingReply struct {
	Working bool `json:"working"`
	// an agent waits for the person; false from an older ur, which doesn't say
	NeedsYou bool `json:"needs_you"`
}

// See sidecarShellOwner. In process both icons, and Bot's dot, follow what the core tells. Over a daemon Bot's asks it once a second,
// and Burner's is still, since no mail is heard of there.
func (self *sidecarShellCoreOwner) listenWorking(changed sidecarShellWorkingChanged) Sub {
	local, remote, closed := self.owner.areasBackends()
	if closed || local == nil && remote == nil {
		return newSub(func() {})
	}
	ctx := self.owner.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	if remote != nil {
		go connect.HandleError(func() { self.askWorking(ctx, remote, changed) })
		return newSub(cancel)
	}
	stop := sidecarShellWatchAgents(local, changed)
	go connect.HandleError(func() {
		<-ctx.Done()
		stop()
	})
	wake := newSidecarAreasWake()
	removes := []func(){sidecarMailListenSending(wake.offer)}
	if self.owner.componentsNotify != nil {
		removes = append(removes, self.owner.componentsNotify.add(wake))
	}
	go connect.HandleError(func() {
		defer func() {
			for _, remove := range removes {
				remove()
			}
		}()
		(&sidecarShellMailMoves{
			mail: func() sidecarShellMail {
				if mail := self.owner.attachedMail(); mail != nil {
					return mail
				}
				return nil
			},
			sending: func() bool { return sidecarMailSending(self.owner) },
			wake:    wake,
		}).follow(ctx, changed.burner)
	})
	return newSub(cancel)
}

// What the mail component tells of its work.
type sidecarShellMail interface {
	// rises at each message this device takes in, and closes the channel
	ImapHints() (uint64, chan struct{})
	Unsubscribing() (sidecar.MailUnsubscribing, chan struct{})
}

// What moves Burner's icon.
type sidecarShellMailMoves struct {
	// the mail attached now, nil for none, and whether a message is being sent
	mail    func() sidecarShellMail
	sending func() bool
	// offered at a change of either
	wake sidecarAreasWake
}

// Tells of it until ctx ends: a yes and a no for a message this device takes in, and a yes for as long as one is sent or a list
// is asked to unsubscribe.
func (self *sidecarShellMailMoves) follow(ctx context.Context, changed func(working bool)) {
	var mail sidecarShellMail
	revision, startedCount := uint64(0), uint64(0)
	told := false
	for {
		var arrived, unsubscribed <-chan struct{}
		working, moved := self.sending(), false
		now := self.mail()
		if now != nil {
			nowRevision, arrives := now.ImapHints()
			unsubscribing, unsubscribes := now.Unsubscribing()
			arrived, unsubscribed = arrives, unsubscribes
			// what a client had counted before it was followed moves nothing
			moved = now == mail && (revision < nowRevision || startedCount < unsubscribing.Started)
			working = working || 0 < unsubscribing.Running
			revision, startedCount = nowRevision, unsubscribing.Started
		}
		mail = now
		if moved || working && !told {
			changed(true)
		}
		if !working && (moved || told) {
			changed(false)
		}
		told = working
		select {
		case <-ctx.Done():
			return
		case <-self.wake:
		case <-arrived:
		case <-unsubscribed:
		}
	}
}

// Tells Bot's, and its dot, as the daemon answers them. One that can't be asked says no to both, and one without the
// method, an older ur, is asked again once it was replaced.
func (self *sidecarShellCoreOwner) askWorking(ctx context.Context, remote sidecarBackend, changed sidecarShellWorkingChanged) {
	replaced := newSidecarAreasWake()
	if self.owner.events != nil {
		defer self.owner.events.addListener(&sidecarAreasStateWake{wake: replaced})()
	}
	told := sidecarControlAgentsWorkingReply{}
	for ctx.Err() == nil {
		select {
		case <-replaced:
		default:
		}
		reply := &sidecarControlAgentsWorkingReply{}
		params := &sidecarControlAgentsWorkingParams{Network: sidecarSupportNetwork(remote)}
		err := sidecarRemoteError(remote.call(ctx, sidecarControlMethodAgentsWorking, params, false, reply))
		if err != nil {
			*reply = sidecarControlAgentsWorkingReply{}
		}
		if reply.Working != told.Working {
			changed.bot(reply.Working)
		}
		if reply.NeedsYou != told.NeedsYou {
			changed.botNeedsYou(reply.NeedsYou)
		}
		told = *reply
		if errors.Is(err, errSidecarRemoteNoMethod) {
			select {
			case <-ctx.Done():
			case <-replaced:
			}
			continue
		}
		if sidecarViewWait(ctx, sidecarShellWorkingPollInterval) != nil {
			return
		}
	}
}
