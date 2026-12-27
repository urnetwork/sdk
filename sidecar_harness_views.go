//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_harness_views.go -- the views of the harnesses on the person's other
// devices and in enclaves (DESIGN-COMPUTE.md, 7.10), and the one way that a
// thread's link, a prompt and an answer reach them: the app's SidecarHarness
// (sidecar_harness_management.go), or the core of ur.io's page Worker
// (sidecar_harness_page.go).

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// All views reached by one SidecarHarness. Lifecycle changes are
// serialized separately from event delivery and callback registration.
type sidecarManagedHarnesses struct {
	client  *sidecar.HarnessRemoteControl
	changes sync.Mutex
	lock    sync.Mutex
	hosts   map[string]*sidecarManagedHarness
	agents  map[string]*sidecarManagedHarness
	dialogs map[string]*sidecarManagedHarness
	// the views of open threads, by agent, the last opened last. An agent that ever had one stays, with none
	threads map[string][]*sidecarManagedHarness
	// each device's own session with ur daemon, by the device's name
	devices map[string]*sidecarHarnessDeviceLink
	// the views that wait for the person's permission
	asking map[*sidecarManagedHarness]bool
}

// The view that takes what the person tells an agent: the thread's that shows it, else the one that manages it. known is
// whether the agent was ever another device's, also with no view left.
func (self *sidecarManagedHarnesses) viewOf(agentId string) (view *sidecarManagedHarness, known bool) {
	self.lock.Lock()
	defer self.lock.Unlock()
	threads, threaded := self.threads[agentId]
	for _, thread := range slices.Backward(threads) {
		if thread.life.Err() == nil {
			return thread, true
		}
	}
	view, known = self.agents[agentId]
	return view, known || threaded
}

// The view the person's own acts on a run go through: the one that manages its agent, else the thread's that shows it.
func (self *sidecarManagedHarnesses) managingViewOf(agentId string) (view *sidecarManagedHarness, known bool) {
	self.lock.Lock()
	view, known = self.agents[agentId]
	self.lock.Unlock()
	if view != nil && view.life.Err() == nil {
		return view, true
	}
	return self.viewOf(agentId)
}

// The events of another device's agent, of the open thread that shows it, the last opened. Nil without one: a screen beside
// the thread that shows what they say, the plan for one (HarnessLinkLog.Work), has nothing to show. A screen that goes on
// asking for them, more often than each sidecarThreadLinkKeep, has the link kept while its thread is hidden.
func (self *sidecarManagedHarnesses) threadLogOf(agentId string) *sidecar.HarnessLinkLog {
	self.lock.Lock()
	defer self.lock.Unlock()
	for _, thread := range slices.Backward(self.threads[agentId]) {
		if thread.life.Err() == nil {
			thread.isRead = true
			return thread.log
		}
	}
	return nil
}

// Whether a screen has asked for the events of a thread's view since the last call of this.
func (self *sidecarManagedHarnesses) takeRead(view *sidecarManagedHarness) bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	isRead := view.isRead
	view.isRead = false
	return isRead
}

// One authenticated view and its event reader. Closing a view never
// closes the underlying agent or recycles its id locally.
type sidecarManagedHarness struct {
	name     string
	handle   string
	agent    string
	session  string
	joined   bool
	pack     bool
	network  string
	watching bool
	// in whose name a device is opened, nil where nobody was named
	member *sidecarHarnessMember
	// a device's own session with ur daemon, nil in process
	device *sidecarHarnessDeviceLink
	life   context.Context
	stop   context.CancelFunc
	// a thread's view: the person told the agent something, so an answer is near
	told chan struct{}
	// a thread's view: the agent's events. Set before the view is one of the threads
	log *sidecar.HarnessLinkLog
	// a thread's view: a screen beside the thread asked for the events (takeRead). With the state's lock held
	isRead bool
	// what the view watches, once it does. With the changes lock held
	options *sidecar.HarnessWatchOptions
	// it ended of events it missed, and another takes its place. With the state's lock held
	missed bool
}

func newSidecarManagedHarnesses() *sidecarManagedHarnesses {
	return &sidecarManagedHarnesses{
		hosts:   map[string]*sidecarManagedHarness{},
		agents:  map[string]*sidecarManagedHarness{},
		dialogs: map[string]*sidecarManagedHarness{},
		threads: map[string][]*sidecarManagedHarness{},
		devices: map[string]*sidecarHarnessDeviceLink{},
		asking:  map[*sidecarManagedHarness]bool{},
	}
}

// See the file header. Immutable.
type sidecarHarnessCaller struct {
	ctx   context.Context
	clock sidecar.Clock
	// between two reads of a view that brings nothing
	idleInterval time.Duration
	views        *sidecarManagedHarnesses
	// a session on another device is joined, which takes a prompt and nothing else.
	// A page attaches to it as to one in an enclave (QD-2098)
	joinsDevices bool
	// in whose name a device is joined, nil where nobody is named
	member *sidecarHarnessMember
	call   func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error)
	// the call that opens a view, with the person's permission where that takes one
	open func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error)
	// whether an agent is one of this device's own
	isHere func(agentId sidecar.Id) bool
	// the person's enclaves, each with why it stopped where that is known
	enclaves func(ctx context.Context) ([]*sidecar.EnclaveSummary, error)
}

func (self *sidecarHarnessCaller) isJoin(harnessId string) bool {
	return self.joinsDevices && strings.HasPrefix(harnessId, SidecarHarnessDevice+":")
}

// The person's text for an agent of another harness, or the end of its turn. known
// is false for an agent that never was one. Even after disconnect, a previously
// managed id cannot select one of the local Harness's agents.
func (self *sidecarHarnessCaller) tell(agentId string, mode string, text string) (known bool, err error) {
	view, known := self.views.viewOf(agentId)
	if !known {
		return false, nil
	}
	if view == nil || view.life.Err() != nil || view.joined && (view.agent != agentId || mode != sidecar.HarnessRpcPrompt || text == "") {
		return true, errSidecarHarnessAgent
	}
	_, err = self.call(view.life, view, "command", &sidecar.HarnessRemoteCommand{Agent: agentId, Mode: mode, Text: text})
	if view.told != nil {
		select {
		case view.told <- struct{}{}:
		default:
		}
	}
	return true, err
}

// Whether err is the word of the view, or of its daemon, that the host is dialed again and nothing was sent.
func sidecarManagedReconnects(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrHarnessRemoteReconnecting) || errors.As(err, &refusal) && refusal.Message == sidecar.ErrHarnessRemoteReconnecting.Error()
}

// Only the originating view may answer this request. A local answer
// never follows a previous response. One that was not sent, since the
// host is dialed again, leaves the request open for the next.
func (self *sidecarHarnessCaller) respond(response *sidecar.HarnessUiResponse) (known bool, err error) {
	view, known := func() (*sidecarManagedHarness, bool) {
		self.views.lock.Lock()
		defer self.views.lock.Unlock()
		view, known := self.views.dialogs[response.Id]
		if known {
			self.views.dialogs[response.Id] = nil
		}
		return view, known
	}()
	if !known {
		return false, nil
	}
	if view == nil || view.life.Err() != nil || view.joined || response.Acknowledged {
		return true, errSidecarHarnessRequest
	}
	_, err = self.call(view.life, view, "respond_ui", response)
	if sidecarManagedReconnects(err) {
		self.views.lock.Lock()
		defer self.views.lock.Unlock()
		if view.life.Err() == nil {
			self.views.dialogs[response.Id] = view
		}
	}
	return true, err
}

// The member's list's row of a harness, by its key or, for one in an enclave, by the
// id of the Sidecar there.
func (self *sidecarHarnessCaller) rosterRow(ctx context.Context, harnessId string) (*sidecar.RemoteHarnessListEntry, error) {
	filter := map[string]string{}
	name, isEnclave := strings.CutPrefix(harnessId, SidecarHarnessEnclave+":")
	if isEnclave {
		// no other harness is asked
		filter["enclave"] = name
	}
	reply, err := self.call(ctx, nil, "list", filter)
	if err != nil {
		return nil, err
	}
	if reply.List != nil {
		for _, row := range reply.List.Harnesses {
			if row != nil && (row.Id == harnessId || row.SidecarId != "" && SidecarHarnessDevice+":"+row.SidecarId == harnessId) {
				return row, nil
			}
		}
	}
	return nil, sidecar.ErrRemoteHarnessUnavailable
}

// Why a harness gives no link to a session, as far as this device can tell: a
// SidecarThreadLink* value, or the reason of this one device's own that it was refused for.
func (self *sidecarHarnessCaller) threadLinkErrorId(ctx context.Context, harnessId string, agentId string, runId string, err error) string {
	var refusal *sidecarReadError
	switch {
	case errors.As(err, &refusal) && refusal.id != "":
		return refusal.id
	case sidecarHarnessErrorIs(err, sidecar.ErrHarnessRemoteOutdated):
		return SidecarThreadLinkOlder
	case errors.Is(err, errSidecarThreadLinkNoSession):
		return SidecarThreadLinkSessionEnded
	}
	row, err := self.rosterRow(ctx, harnessId)
	switch {
	case err != nil:
		return SidecarThreadLinkNotAnswering
	case row.Reach == "denied":
		return SidecarThreadLinkDenied
	case row.State == "unavailable":
		return self.stoppedErrorId(ctx, harnessId)
	case row.State != "reachable" && row.State != "running":
		return SidecarThreadLinkNotAnswering
	}
	for _, agent := range row.Agents {
		if agent.Run.String() == runId || runId == "" && agent.Id.String() == agentId {
			return SidecarThreadLinkNotAnswering
		}
	}
	return SidecarThreadLinkSessionEnded
}

func (self *sidecarHarnessCaller) stoppedErrorId(ctx context.Context, harnessId string) string {
	name, isEnclave := strings.CutPrefix(harnessId, SidecarHarnessEnclave+":")
	if !isEnclave {
		return SidecarThreadLinkStopped
	}
	enclaves, err := self.enclaves(ctx)
	if err != nil {
		return SidecarThreadLinkStopped
	}
	stoppedBy := func(cause string) bool {
		return slices.ContainsFunc(enclaves, func(enclave *sidecar.EnclaveSummary) bool {
			return enclave != nil && enclave.Name == name && enclave.StopCause == cause
		})
	}
	switch {
	case stoppedBy(SidecarBridgeStopHold):
		return SidecarThreadLinkStoppedHold
	case stoppedBy(string(sidecar.EnclaveStopBalance)):
		return SidecarThreadLinkStoppedCredit
	}
	return SidecarThreadLinkStopped
}

// Whether err says what is, in this process or as a daemon's words.
func sidecarHarnessErrorIs(err error, is error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, is) || errors.As(err, &refusal) && refusal.Message == is.Error()
}
