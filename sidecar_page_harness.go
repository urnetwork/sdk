//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_page_harness.go -- the harness in the core of ur.io's page Worker, which the Worker opens with the network, for
// the controllers that read it.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/urnetwork/sidecar"
)

type sidecarPageHarness struct {
	ctx     context.Context
	owner   *Sidecar
	core    *sidecar.Sidecar
	harness *sidecar.Harness
}

// Unavailable is an answer that stays until the screen reads again: the page is signed out, locked or a burner, or the
// harness has not opened yet.
func sidecarPageHarnessOf(owner *Sidecar) (*sidecarPageHarness, error) {
	if core, _ := owner.viewBackends(); core != nil {
		if harness, err := core.Harness(); err == nil {
			return &sidecarPageHarness{ctx: owner.ctx, owner: owner, core: core, harness: harness}, nil
		}
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// Opens nothing: an agent that is not open here is not found.
func (self *sidecarPageHarness) agent(agentId string) (sidecar.HarnessAgent, error) {
	if id, err := sidecar.ParseId(agentId); err == nil {
		if agent, ok := self.harness.Agent(id); ok {
			return agent, nil
		}
	}
	return nil, sidecar.ErrHarnessAgentUnknown
}

// The member's admission on this page's verified rows, with the state it stands in: nil where the page has none, as one
// that was opened as a burner.
func (self *sidecarPageHarness) admission() (*sidecar.ConfigState, *sidecar.AclSidecar) {
	return sidecarPageAdmission(self.core)
}

func sidecarPageAdmission(core *sidecar.Sidecar) (*sidecar.ConfigState, *sidecar.AclSidecar) {
	replica := core.MemberReplica()
	if replica == nil {
		return nil, nil
	}
	config := replica.Config()
	if config == nil {
		return nil, nil
	}
	state := config.State()
	return state, sidecar.PageDeviceAdmission(state, core.Identity(), false)
}

// The harnesses of a member, who is the one that this page is admitted as.
func sidecarPageHarnessesOf(ctx context.Context, core *sidecar.Sidecar, memberId sidecar.Id) (*sidecarHarnessesAnswer, error) {
	list, err := core.RemoteHarnessListForMember(ctx, memberId)
	if errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		return &sidecarHarnessesAnswer{refused: true}, nil
	}
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	return sidecarHarnessesAnswerOf(string(encoded))
}

// The member's devices' names by their ids, those that can be read.
func (self *sidecarPageHarness) deviceNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	devices, err := self.core.Devices()
	if err != nil {
		return names
	}
	for _, device := range devices {
		names[device.SidecarId.String()] = sidecarSessionLine(device.Name)
	}
	return names
}

// The names of the other devices that can answer what waits in the page's runs: for a browser that was let in to read
// alone, and for one without a passkey, which its own requests ask for.
func sidecarOwnerAnswerDevices(ctx context.Context, owner *Sidecar) sidecarAnswerDevices {
	core, _ := owner.viewBackends()
	if core == nil {
		return sidecarAnswerDevices{}
	}
	devices, err := core.Devices()
	if err != nil {
		return sidecarAnswerDevices{}
	}
	return sidecarAnswerDevicesOf(sidecarDevicesOf(devices), nil)
}

// The harness's events, without the text that streams. The harness ends a listener whose queue is full, so it listens
// again and says that events were lost. Safe for concurrent use.
type sidecarPageEvents struct {
	harness *sidecar.Harness
	receive func(event *sidecar.HarnessEvent)
	behind  func()

	stateLock sync.Mutex
	closed    bool
	// the listener that counts: one may end before the harness gave its unsubscribe
	generation  uint64
	unsubscribe func()
}

func listenSidecarPageEvents(harness *sidecar.Harness, receive func(event *sidecar.HarnessEvent), behind func()) *sidecarPageEvents {
	self := &sidecarPageEvents{harness: harness, receive: receive, behind: behind}
	self.listen()
	return self
}

func (self *sidecarPageEvents) listen() {
	self.stateLock.Lock()
	self.generation += 1
	generation := self.generation
	self.stateLock.Unlock()
	unsubscribe := self.harness.SubscribeUntilBehind(func(event *sidecar.HarnessEvent) {
		if event.Type != sidecar.HarnessEventMessageUpdate && !self.isClosed() {
			self.receive(event)
		}
	}, func() {
		if !self.isClosed() {
			self.listen()
			self.behind()
		}
	})
	self.stateLock.Lock()
	counts := !self.closed && generation == self.generation
	if counts {
		self.unsubscribe = unsubscribe
	}
	self.stateLock.Unlock()
	if !counts {
		unsubscribe()
	}
}

func (self *sidecarPageEvents) isClosed() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.closed
}

func (self *sidecarPageEvents) close() {
	self.stateLock.Lock()
	unsubscribe := self.unsubscribe
	self.closed, self.unsubscribe = true, nil
	self.stateLock.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
}
