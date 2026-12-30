//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_human_input_remote.go -- the private dialog (T42) of the Windows and Linux
// apps, whose agents run in ur's daemon (DESIGN-COMPUTE 37.15): the app shows what the
// daemon's own queue holds for the person (human.pending) and hands the answer back
// (human.submit), as ur secrets answer does in a terminal. The daemon asks for the
// person's presence key, or for this computer's unlock where it holds none, and no
// value waits in the app meanwhile.
//
//	when      from the first page that opens the dialog until the Sidecar closes, on a
//	          control session of its own, since the shared one carries the app's calls
//	who       the daemon of this computer alone. No other device's daemon has a queue
//	          that answers over a link
//	quiet     the wait is no use of the daemon by the person, so its keychain locks itself as before
//	elsewhere a request that a terminal answers leaves the app's dialog meanwhile, and
//	          comes back where that answer was not confirmed

import (
	"context"
	"errors"
	"maps"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The daemon's methods, by the names it registers them under.
const (
	sidecarControlMethodHumanPending = "human.pending"
	sidecarControlMethodHumanSubmit  = "human.submit"
	sidecarControlMethodHumanDecline = "human.decline"
)

// How a submit ended, as human.submit names it.
const (
	sidecarControlHumanUnverified = "unverified"
	sidecarControlHumanAnswering  = "answering"
	sidecarControlHumanClosed     = "closed"
)

// human.pending's params and reply. The requests' unsigned names stand beside each.
type sidecarControlHumanPendingParams struct {
	Network string `json:"network,omitempty"`
	After   string `json:"after,omitempty"`
	WaitMs  int64  `json:"wait_ms,omitempty"`
}

type sidecarControlHumanRequest struct {
	Request    sidecar.HumanInputRequest `json:"request"`
	AgentName  string                    `json:"agent_name"`
	DeviceName string                    `json:"device_name"`
	SavedNames []string                  `json:"saved_names"`
	SavedFor   map[string]string         `json:"saved_for"`
	Resembles  string                    `json:"resembles"`
	Answering  bool                      `json:"answering"`
	Once       bool                      `json:"once"`
}

type sidecarControlHumanPendingReply struct {
	Cursor   string                        `json:"cursor"`
	Requests []*sidecarControlHumanRequest `json:"requests"`
}

type sidecarControlHumanSubmitParams struct {
	Network string                    `json:"network,omitempty"`
	Shown   sidecar.HumanInputRequest `json:"shown"`
	Values  [][]byte                  `json:"values"`
	Uses    []string                  `json:"uses"`
}

type sidecarControlHumanSubmitReply struct {
	Outcome string `json:"outcome"`
}

type sidecarControlHumanDeclineParams struct {
	Network   string     `json:"network,omitempty"`
	RequestId sidecar.Id `json:"request_id"`
}

// The request as a dialog draws and answers it.
func (self *sidecarControlHumanRequest) shown() *sidecar.HumanInputRequest {
	request := self.Request
	request.AgentName, request.DeviceName, request.Resembles, request.Once = self.AgentName, self.DeviceName, self.Resembles, self.Once
	request.SavedNames, request.SavedFor = self.SavedNames, maps.Clone(self.SavedFor)
	return &request
}

// The dialog of this app's own Sidecar, or of the daemon's that a desktop app follows, nil for neither.
func (self *Sidecar) inputDialogs() *sidecarInputDialogs {
	if self.host != nil {
		return self.host.human
	}
	_, remote := self.backends()
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok || backend.dial == nil {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil
	}
	if self.remoteInputs == nil {
		self.remoteInputs = newSidecarInputDialogsOf(backend.ctx, nil)
		go (&sidecarRemoteInputs{ctx: backend.ctx, backend: backend, dialogs: self.remoteInputs}).follow()
	}
	return self.remoteInputs
}

// The daemon's queue in the app's dialog.
type sidecarRemoteInputs struct {
	ctx     context.Context
	backend *sidecarRemoteBackend
	dialogs *sidecarInputDialogs
}

// One request of the daemon's in the dialog.
type sidecarRemoteInput struct {
	cancel context.CancelFunc
	// the person answered it here
	answered atomic.Bool
	// it left the dialog for an answer elsewhere, which is no end of it
	elsewhere atomic.Bool
}

// Shows what waits in the daemon until the Sidecar closes, or the daemon turns out not to know the method.
func (self *sidecarRemoteInputs) follow() {
	shown := map[sidecar.Id]*sidecarRemoteInput{}
	settings := self.backend.settings
	backoff := settings.EventReconnectMinTimeout
	var session sidecarControlChannel
	defer func() {
		for _, input := range shown {
			input.cancel()
		}
		if session != nil {
			session.close()
		}
	}()
	after := ""
	read := func() error {
		callCtx, cancel := context.WithTimeout(sidecarQuiet(self.ctx), settings.EventWaitTimeout+settings.CallTimeout)
		defer cancel()
		if session == nil {
			dialed, err := self.backend.dialOwn(callCtx)
			if err != nil {
				return err
			}
			session, after = dialed, ""
		}
		reply := &sidecarControlHumanPendingReply{}
		params := &sidecarControlHumanPendingParams{Network: self.backend.network(), After: after, WaitMs: settings.EventWaitTimeout.Milliseconds()}
		if err := session.call(callCtx, sidecarControlMethodHumanPending, params, false, reply); err != nil {
			return err
		}
		after = reply.Cursor
		self.take(shown, reply.Requests)
		return nil
	}
	for self.ctx.Err() == nil {
		err := read()
		if err == nil {
			backoff = settings.EventReconnectMinTimeout
			continue
		}
		var refusal *sidecarControlError
		if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
			return
		}
		if session != nil {
			session.close()
			session = nil
		}
		reconnect := connect.NewPacedReconnect(backoff)
		backoff = min(2*backoff, max(settings.EventReconnectMaxTimeout, time.Millisecond))
		select {
		case <-self.ctx.Done():
			return
		case <-reconnect.After():
		}
	}
}

// Opens what is new in requests and closes what is not there anymore.
func (self *sidecarRemoteInputs) take(shown map[sidecar.Id]*sidecarRemoteInput, requests []*sidecarControlHumanRequest) {
	waiting := map[sidecar.Id]bool{}
	for _, request := range requests {
		requestId := request.Request.RequestId
		input := shown[requestId]
		if request.Answering && (input == nil || !input.answered.Load()) {
			// a terminal answers it
			if input != nil {
				input.elsewhere.Store(true)
			}
			continue
		}
		waiting[requestId] = true
		if input == nil {
			ctx, cancel := context.WithCancel(self.ctx)
			input = &sidecarRemoteInput{cancel: cancel}
			shown[requestId] = input
			go self.show(ctx, input, request.shown())
		}
	}
	for requestId, input := range shown {
		if !waiting[requestId] {
			input.cancel()
			delete(shown, requestId)
		}
	}
}

// Has the person answer request until the daemon took an answer, they declined, or it waits no longer, which ends ctx.
func (self *sidecarRemoteInputs) show(ctx context.Context, input *sidecarRemoteInput, request *sidecar.HumanInputRequest) {
	for {
		answer, err := self.dialogs.prompt(ctx, request)
		if ctx.Err() != nil {
			clearSidecarPrivateInputs(answer)
			if input.elsewhere.Load() {
				self.dialogs.end("", "")
			}
			return
		}
		if err != nil {
			params := &sidecarControlHumanDeclineParams{Network: self.backend.network(), RequestId: request.RequestId}
			// one that didn't reach the daemon leaves the request there, which a terminal still shows
			sidecarCallApart(self.ctx, self.backend, sidecarControlMethodHumanDecline, params, true, &struct{}{})
			return
		}
		input.answered.Store(true)
		reply := &sidecarControlHumanSubmitReply{}
		params := &sidecarControlHumanSubmitParams{Network: self.backend.network(), Shown: *request, Values: answer.Values, Uses: answer.Uses}
		// the request leaves the daemon's list, and so ends ctx, as the answer is taken
		err = sidecarCallApart(self.ctx, self.backend, sidecarControlMethodHumanSubmit, params, true, reply)
		clearSidecarPrivateInputs(answer)
		switch {
		case err == nil && (reply.Outcome == sidecarControlHumanUnverified || reply.Outcome == sidecarControlHumanAnswering), err != nil && ctx.Err() == nil:
			// nothing was sent, and the daemon keeps the request: not confirmed, or a terminal was sooner
			request.Unverified = true
			continue
		case err != nil || reply.Outcome == sidecarControlHumanClosed:
			reason := SidecarHumanInputWithdrawn
			if request.NotAfterMs <= time.Now().UnixMilli() {
				reason = SidecarHumanInputExpired
			}
			self.dialogs.end(reason, "")
		}
		return
	}
}
