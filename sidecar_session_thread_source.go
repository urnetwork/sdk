//go:build !ios_extension && !js

package sdk

// sidecar_session_thread_source.go -- where a thread's events and record come
// from: this process's core, or the daemon that owns it over a channel of its own,
// so that waiting for an event holds no other call of the app.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The thread of a run, for the member signed in to api: an agent's current one
// with runId "", or with agentId "" a run that has no agent on this device. It ends
// with Close, or with the Sidecar.
func (self *Sidecar) OpenSessionThreadViewController(api *Api, agentId string, runId string) *SidecarSessionThreadViewController {
	settings := defaultSidecarThreadSettings()
	return newSidecarSessionThreadViewController(self.ctx, newSidecarHarnessThreadSource(self, settings.EventWait), agentId, runId,
		settings, defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), newSidecarViewMember(self, api))
}

type sidecarHarnessThreadSource struct {
	owner     *Sidecar
	eventWait time.Duration

	// one read of a daemon's events at a time, on its channel
	pollLock   sync.Mutex
	poll       *sidecarHarnessRemotePoll
	pollRemote sidecarBackend
	// threads opened there: the last one's release ends the channel
	openCount int
}

func newSidecarHarnessThreadSource(owner *Sidecar, eventWait time.Duration) *sidecarHarnessThreadSource {
	return &sidecarHarnessThreadSource{owner: owner, eventWait: eventWait}
}

// See sidecarThreadAnswerDevices.
func (self *sidecarHarnessThreadSource) answerDevices(ctx context.Context) sidecarAnswerDevices {
	return sidecarOwnerAnswerDevices(ctx, self.owner)
}

// The names of the devices that can answer what waits in owner's runs.
func sidecarOwnerAnswerDevices(ctx context.Context, owner *Sidecar) sidecarAnswerDevices {
	approvals := owner.GetApprovals()
	if approvals == nil {
		return sidecarAnswerDevices{}
	}
	devices, err := approvals.backend.devices(ctx)
	if err != nil {
		return sidecarAnswerDevices{}
	}
	return sidecarAnswerDevicesOf(devices, nil)
}

var errSidecarThreadUnavailable = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarHarnessThreadSource) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	if agentId == "" {
		return sidecarThreadRecordStart(runId)
	}
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		return self.openLocal(core, agentId, runId)
	case remote != nil:
		return self.openRemote(ctx, remote, agentId, runId)
	}
	return nil, nil, errSidecarThreadUnavailable
}

// The start of a run that no agent here is at.
func sidecarThreadRecordStart(runId string) (*sidecarThreadStart, func(), error) {
	if _, err := sidecar.ParseId(runId); err != nil {
		return nil, nil, errSidecarThreadUnavailable
	}
	return &sidecarThreadStart{runId: runId, isRecord: true}, nil, nil
}

func (self *sidecarHarnessThreadSource) openLocal(core *sidecar.Sidecar, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	harness, err := core.Harness()
	if err != nil {
		return nil, nil, sidecarThreadLocalError(core, err)
	}
	id, err := sidecar.ParseId(agentId)
	if err != nil {
		return sidecarThreadRecordStart(runId)
	}
	start, release, err := openSidecarHarnessThread(harness, id)
	if errors.Is(err, sidecar.ErrHarnessAgentUnknown) {
		return sidecarThreadRecordStart(runId)
	}
	if err != nil {
		return nil, nil, sidecarThreadLocalError(core, err)
	}
	return start, release, nil
}

func openSidecarHarnessThread(harness *sidecar.Harness, agentId sidecar.Id) (*sidecarThreadStart, func(), error) {
	opened, release, err := harness.OpenThread(agentId)
	if err != nil {
		return nil, nil, err
	}
	// the run may ask, since the person looks at it
	detach := harness.UiBroker().AttachPerson(opened.RunId)
	return sidecarThreadStartOf(opened), func() {
		detach()
		release()
	}, nil
}

func readSidecarHarnessThread(ctx context.Context, harness *sidecar.Harness, agentId string, after uint64, wait time.Duration) (*sidecarThreadEvents, error) {
	id, err := sidecar.ParseId(agentId)
	if err != nil {
		return nil, err
	}
	read, err := harness.ViewEvents(ctx, id, after, wait)
	if err != nil {
		return nil, err
	}
	return &sidecarThreadEvents{events: sidecarThreadEventsOf(read.Events), next: read.Next, gap: read.Gap, closed: read.Closed}, nil
}

func sidecarThreadStartOf(opened *sidecar.HarnessViewStart) *sidecarThreadStart {
	return &sidecarThreadStart{
		agentId:    opened.AgentId.String(),
		runId:      opened.RunId.String(),
		after:      opened.After,
		leafItemId: opened.LeafNodeId,
		running:    opened.Running,
		standing:   sidecarThreadEventsOf(opened.Standing),
	}
}

func sidecarThreadEventsOf(encoded []json.RawMessage) []*sidecarThreadEvent {
	events := make([]*sidecarThreadEvent, 0, len(encoded))
	for _, raw := range encoded {
		if event := sidecarThreadEventOf(raw); event != nil {
			events = append(events, event)
		}
	}
	return events
}

func (self *sidecarHarnessThreadSource) openRemote(ctx context.Context, remote sidecarBackend, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	opened := func() int {
		self.pollLock.Lock()
		defer self.pollLock.Unlock()
		self.openCount += 1
		return self.openCount
	}()
	release := func() {
		self.pollLock.Lock()
		defer self.pollLock.Unlock()
		if self.poll != nil && self.openCount == opened {
			self.poll.close()
			self.poll = nil
		}
	}
	reply, err := self.remoteEvents(ctx, remote, &sidecarControlHarnessEventsParams{Agent: agentId, Thread: true})
	var refusal *sidecarControlError
	switch {
	case err == nil && reply.Thread != nil:
		return sidecarThreadStartOf(reply.Thread), release, nil
	case err != nil && !errors.As(err, &refusal):
		return nil, nil, err
	}
	// a daemon from an earlier version, or an agent it does not have
	if _, err = self.remoteEvents(ctx, remote, &sidecarControlHarnessEventsParams{Agent: agentId}); err == nil {
		return &sidecarThreadStart{agentId: agentId, runId: runId, noRecord: true}, release, nil
	}
	release()
	if !errors.As(err, &refusal) {
		return nil, nil, err
	}
	return sidecarThreadRecordStart(runId)
}

// One call for an agent's events, on the thread's own channel.
func (self *sidecarHarnessThreadSource) remoteEvents(
	ctx context.Context, remote sidecarBackend, params *sidecarControlHarnessEventsParams,
) (*sidecarControlHarnessEventsReply, error) {
	self.pollLock.Lock()
	defer self.pollLock.Unlock()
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

func (self *sidecarHarnessThreadSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	eventWait := time.Duration(0)
	if wait {
		eventWait = self.eventWait
	}
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		harness, err := core.Harness()
		if err != nil {
			return nil, sidecarThreadLocalError(core, err)
		}
		return readSidecarHarnessThread(ctx, harness, agentId, after, eventWait)
	case remote != nil:
		read, err := self.remoteEvents(ctx, remote, &sidecarControlHarnessEventsParams{Agent: agentId, After: after, WaitMs: eventWait.Milliseconds()})
		if err != nil {
			return nil, err
		}
		return &sidecarThreadEvents{events: sidecarThreadEventsOf(read.Events), next: read.Next, gap: read.Gap, closed: read.Closed}, nil
	}
	return nil, errSidecarThreadUnavailable
}

func (self *sidecarHarnessThreadSource) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	args, err := sidecarThreadPageArgsOf(request)
	if err != nil {
		return nil, err
	}
	core, remote := self.owner.viewBackends()
	var page *sidecar.SessionPage
	switch {
	case core != nil:
		if page, err = core.SessionPage(ctx, args); err != nil {
			return nil, sidecarThreadLocalError(core, err)
		}
	case remote != nil:
		page, err = sidecarDaemonCall[sidecar.SessionPage](ctx, remote, sidecar.HarnessDaemonMethodSessionPage, true, func(network string) any {
			return &sidecar.HarnessSessionPageParams{Network: network, SessionPageArgs: *args}
		})
		if err != nil {
			return nil, sidecarThreadRemoteError(err)
		}
	default:
		return nil, errSidecarThreadUnavailable
	}
	return sidecarThreadRecordPageOf(page), nil
}

func sidecarThreadPageArgsOf(request *sidecarThreadRecordRequest) (*sidecar.SessionPageArgs, error) {
	runId, err := sidecar.ParseId(request.runId)
	if err != nil {
		return nil, err
	}
	args := &sidecar.SessionPageArgs{
		RunId:     runId,
		Inclusive: request.inclusive,
		Newer:     request.newer,
		NodeCount: request.nodeCount,
		ByteCount: request.byteCount,
		LocalOnly: request.localOnly,
	}
	switch {
	case request.seq != 0:
		entryId, err := sidecar.ParseId(request.entryId)
		if err != nil {
			return nil, err
		}
		args.From = &sidecar.SessionPagePosition{Seq: request.seq, EntryId: entryId}
	case request.nodeId != "":
		nodeId, err := sidecar.ParseId(request.nodeId)
		if err != nil {
			return nil, err
		}
		args.FromNodeId = &nodeId
	default:
		args.FromItemId = request.itemId
	}
	return args, nil
}

func sidecarThreadRecordPageOf(page *sidecar.SessionPage) *sidecarThreadRecordPage {
	answer := &sidecarThreadRecordPage{
		nodes:     make([]*sidecarThreadNode, 0, len(page.Nodes)),
		hasOlder:  page.HasOlder,
		hasNewer:  page.HasNewer,
		awayCount: page.AwayCount,
		unsynced:  page.Unsynced,
	}
	if page.Parent != nil {
		answer.parentRunId, answer.parentNodeId = page.Parent.RunId.String(), page.Parent.NodeId.String()
	}
	for _, read := range page.Nodes {
		node := &sidecarThreadNode{
			seq:        read.Seq,
			entryId:    read.EntryId.String(),
			nodeId:     read.NodeId.String(),
			timeMillis: read.TimeMillis,
			untrusted:  read.Untrusted,
			copied:     read.Copied,
			item:       read.Item,
			parts:      map[string]*sidecarThreadNodePart{},
		}
		switch {
		case read.Invalid != "":
			node.gone = SidecarThreadGoneInvalid
		case read.State == sidecar.RecordEntryErased:
			node.gone = SidecarThreadGoneErased
		case slices.Contains([]sidecar.RecordEntryState{sidecar.RecordEntryExpired, sidecar.RecordEntryArchived,
			sidecar.RecordEntryDropped, sidecar.RecordEntryLost}, read.State):
			node.gone = SidecarThreadGoneExpired
		case read.State == sidecar.RecordEntryForked:
			node.gone = SidecarThreadGoneInvalid
		case len(read.Item) == 0:
			node.gone = SidecarThreadGoneAway
		}
		if node.gone != "" {
			node.item = nil
		}
		from := read.SessionPagePosition
		if read.PartsFrom != nil {
			from = *read.PartsFrom
		}
		node.partsSeq, node.partsEntryId = from.Seq, from.EntryId.String()
		for _, part := range read.Parts {
			node.parts[part.Pointer] = &sidecarThreadNodePart{byteCount: int64(part.Size), omitted: part.Omitted}
		}
		answer.nodes = append(answer.nodes, node)
	}
	return answer
}

func (self *sidecarHarnessThreadSource) part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error) {
	runId, runErr := sidecar.ParseId(request.runId)
	entryId, entryErr := sidecar.ParseId(request.entryId)
	if err := cmp.Or(runErr, entryErr); err != nil {
		return nil, err
	}
	args := &sidecar.SessionPartArgs{
		RunId:               runId,
		SessionPagePosition: sidecar.SessionPagePosition{Seq: request.seq, EntryId: entryId},
		Pointer:             request.pointer,
		Offset:              request.offset,
		FromEnd:             request.fromEnd,
		Count:               request.byteCount,
		LocalOnly:           request.localOnly,
	}
	core, remote := self.owner.viewBackends()
	var read *sidecar.SessionPartRange
	var err error
	switch {
	case core != nil:
		read, err = core.SessionPart(ctx, args)
	case remote != nil:
		read, err = sidecarDaemonCall[sidecar.SessionPartRange](ctx, remote, sidecar.HarnessDaemonMethodSessionPart, true, func(network string) any {
			return &sidecar.HarnessSessionPartParams{Network: network, SessionPartArgs: *args}
		})
	default:
		return nil, errSidecarThreadUnavailable
	}
	if err == nil {
		return &sidecarThreadPart{data: read.Data}, nil
	}
	for reason, partErr := range map[string]error{
		SidecarThreadGoneAway:    sidecar.ErrSessionPartAway,
		SidecarThreadGoneErased:  sidecar.ErrSessionPartGone,
		SidecarThreadGoneInvalid: sidecar.ErrSessionPartUnknown,
	} {
		var refusal *sidecarControlError
		// a daemon's refusal has the error's words
		if errors.Is(err, partErr) || errors.As(err, &refusal) && refusal.Message == partErr.Error() {
			return &sidecarThreadPart{gone: reason}, nil
		}
	}
	if core != nil {
		return nil, sidecarThreadLocalError(core, err)
	}
	return nil, sidecarThreadRemoteError(err)
}

// What a screen tells apart of the core's errors: a vault that is locked. The rest
// is a read that failed.
func sidecarThreadLocalError(core *sidecar.Sidecar, err error) error {
	if core.Status().State == sidecar.SidecarStateLocked {
		return &sidecarReadError{state: SidecarReadLocked}
	}
	return err
}

// Of a daemon's: one that has no such method yet, and one that lets the person's
// own app alone read a run's text.
func sidecarThreadRemoteError(err error) error {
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
