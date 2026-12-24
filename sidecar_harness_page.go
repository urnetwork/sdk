//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_harness_page.go -- the harnesses on the person's other devices and in
// enclaves, as ur.io's page Worker reaches them (DESIGN-COMPUTE.md, 7.10; CO-48):
// by the core's own remote control, the same one that answers the page's requests,
// since a Sidecar has one. It takes no join (QD-2098), so a session on another
// device is attached to like one in an enclave, where this browser may.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The page names nobody where it opens a device, and keeps no session for one: its Worker's core is one member's.
type sidecarHarnessMember struct{}

// See sidecarHarnessMember.
type sidecarHarnessDeviceLink struct{}

// Gives a page's Sidecar the Worker's remote control, before a thread is opened by
// it. It outlives the Sidecar.
func (self *Sidecar) SetHarnesses(harnesses sidecar.HarnessPageRemote) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.harnesses = harnesses
}

func (self *Sidecar) harnessCaller(member sidecarViewMember) (*sidecarHarnessCaller, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.harnesses == nil || self.core == nil {
		return nil, errSidecarThreadUnavailable
	}
	if self.harnessViews == nil {
		self.harnessViews = newSidecarManagedHarnesses()
	}
	core := self.core
	call := sidecarPageHarnessCall(self.harnesses)
	return &sidecarHarnessCaller{
		ctx:          self.ctx,
		clock:        sidecar.RealClock{},
		idleInterval: sidecar.DefaultHarnessSettings().WorkEventInterval,
		views:        self.harnessViews,
		call:         call,
		open:         call,
		isHere: func(agentId sidecar.Id) bool {
			harness, err := core.Harness()
			if err != nil {
				return false
			}
			_, isHere := harness.Agent(agentId)
			return isHere
		},
		enclaves: func(ctx context.Context) ([]*sidecar.EnclaveSummary, error) {
			return core.EnclaveSummaries(ctx, "", "")
		},
	}, nil
}

func sidecarPageHarnessCall(
	harnesses sidecar.HarnessPageRemote,
) func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
	return func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
		request := &struct {
			Operation string `json:"operation"`
			Harness   string `json:"harness,omitempty"`
			View      string `json:"view,omitempty"`
			Body      any    `json:"body,omitempty"`
		}{Operation: operation, Body: body}
		if view != nil {
			request.Harness, request.View = view.name, view.handle
		}
		if operation == "unmanage" {
			// the Worker ends the Sidecar's ctx before its threads, and the control stays: a view is let go of all the same
			ctx = context.WithoutCancel(ctx)
		}
		raw, err := json.Marshal(request)
		if err != nil {
			return nil, errSidecarHarnessRequest
		}
		answer, err := harnesses.Call(ctx, raw)
		if err != nil {
			return nil, err
		}
		reply, ok := answer.(*sidecar.HarnessRemoteReply)
		if !ok || reply == nil || reply.Joined {
			return nil, errSidecarHarnessAgent
		}
		return reply, nil
	}
}

// What the person tells the agent of a thread that OpenHarnessThreadViewController
// opened, by the thread's own link: the page has no SidecarHarness to tell it by. A
// thread of this browser's agents refuses them all, since those take harness_prompt
// and what goes with it. Snapshot.Can says which there are.

// Prompt sends text as the person's next message.
func (self *SidecarSessionThreadViewController) Prompt(text string) error {
	return self.tell(sidecar.HarnessRpcPrompt, text)
}

// Steer sends text for the agent to read after what it does now.
func (self *SidecarSessionThreadViewController) Steer(text string) error {
	return self.tell(sidecar.HarnessRpcSteer, text)
}

// FollowUp sends text for once the agent has no more work.
func (self *SidecarSessionThreadViewController) FollowUp(text string) error {
	return self.tell(sidecar.HarnessRpcFollowUp, text)
}

// Abort ends the agent's turn.
func (self *SidecarSessionThreadViewController) Abort() error {
	return self.tell(sidecar.HarnessRpcAbort, "")
}

func (self *SidecarSessionThreadViewController) tell(mode string, text string) error {
	return traceWithError(func() error {
		if mode != sidecar.HarnessRpcAbort && text == "" {
			return errSidecarHarnessRequest
		}
		source, ok := self.source.(*sidecarLinkThreadSource)
		if !ok {
			return errSidecarHarnessAgent
		}
		return source.tell(mode, text)
	})
}

// RespondUi answers a dialog in Snapshot.Waiting, by its id: one of value,
// confirmed and cancelled, as harness_ui_respond takes them.
func (self *SidecarSessionThreadViewController) RespondUi(requestId string, responseJson string) error {
	return traceWithError(func() error {
		answer := &struct {
			Value     *string `json:"value,omitempty"`
			Confirmed *bool   `json:"confirmed,omitempty"`
			Cancelled bool    `json:"cancelled,omitempty"`
		}{}
		if err := sidecarComputeDecode(responseJson, answer); err != nil {
			return errSidecarHarnessRequest
		}
		source, ok := self.source.(*sidecarLinkThreadSource)
		if !ok {
			return errSidecarHarnessAgent
		}
		return source.respond(&sidecar.HarnessUiResponse{
			Id: requestId, Value: answer.Value, Confirmed: answer.Confirmed, Cancelled: answer.Cancelled,
		})
	})
}

// By the thread's own link, and by no other view of the agent.
func (self *sidecarLinkThreadSource) tell(mode string, text string) error {
	link := self.openLink()
	if link == nil {
		return errSidecarThreadLinkLost
	}
	known, err := link.caller.tell(link.agentId, mode, text)
	if !known {
		return errSidecarHarnessAgent
	}
	return err
}

func (self *sidecarLinkThreadSource) respond(response *sidecar.HarnessUiResponse) error {
	link := self.openLink()
	if link == nil {
		return errSidecarThreadLinkLost
	}
	known, err := link.caller.respond(response)
	if !known {
		return errSidecarHarnessRequest
	}
	return err
}

// The link while it has not ended.
func (self *sidecarLinkThreadSource) openLink() *sidecarHarnessThreadLink {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.link == nil || self.link.ended() != nil {
		return nil
	}
	return self.link
}
