//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_source.go -- where a thread's events and record come
// from: this process's core, which is all there is in ur.io's page Worker, or the
// daemon that owns it (sidecar_session_thread_source_daemon.go).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// The thread of a run, for the member signed in to api: an agent's current one with runId "", or with agentId "" the
// run alone, live where an agent on this device is at it, as at a program's that just started, and its record where none
// is. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenSessionThreadViewController(api *Api, agentId string, runId string) *SidecarSessionThreadViewController {
	agentId = idTextOf(agentId)
	runId = idTextOf(runId)
	settings := defaultSidecarThreadSettings()
	view := newSidecarSessionThreadViewController(self.ctx, newSidecarHarnessThreadSource(self, settings.EventWait), agentId, runId,
		settings, defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), newSidecarViewMember(self, api))
	view.recordNews = &self.recordNews
	return view
}

type sidecarHarnessThreadSource struct {
	owner     *Sidecar
	eventWait time.Duration
	// nil where a Sidecar has no daemon
	daemon sidecarThreadDaemon
}

// The same reads, asked of a daemon.
type sidecarThreadDaemon interface {
	open(ctx context.Context, remote sidecarBackend, agentId string, runId string) (*sidecarThreadStart, func(), error)
	events(ctx context.Context, remote sidecarBackend, agentId string, after uint64, wait time.Duration) (*sidecarThreadEvents, error)
	page(ctx context.Context, remote sidecarBackend, args *sidecar.SessionPageArgs) (*sidecar.SessionPage, error)
	part(ctx context.Context, remote sidecarBackend, args *sidecar.SessionPartArgs) (*sidecar.SessionPartRange, error)
	// see sidecarThreadDevices and sidecarThreadStopsAsking
	deviceNames(ctx context.Context, remote sidecarBackend) (map[sidecar.Id]string, error)
	stopAskingAway(ctx context.Context, remote sidecarBackend, agentId string) error
	// what a screen tells apart of the daemon's errors
	readError(err error) error
}

func newSidecarHarnessThreadSource(owner *Sidecar, eventWait time.Duration) *sidecarHarnessThreadSource {
	return &sidecarHarnessThreadSource{owner: owner, eventWait: eventWait, daemon: newSidecarThreadDaemon()}
}

// The core in this process, or the daemon that has it. Neither is there before
// the Sidecar is enrolled.
func (self *sidecarHarnessThreadSource) backends() (core *sidecar.Sidecar, remote sidecarBackend) {
	core, remote = self.owner.viewBackends()
	if self.daemon == nil {
		remote = nil
	}
	return core, remote
}

// See sidecarThreadAnswerDevices.
func (self *sidecarHarnessThreadSource) answerDevices(ctx context.Context) sidecarAnswerDevices {
	return sidecarOwnerAnswerDevices(ctx, self.owner)
}

var errSidecarThreadUnavailable = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarHarnessThreadSource) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	if agentId == "" {
		if _, _, err := sidecarThreadRecordStart(runId); err != nil {
			return nil, nil, err
		}
	}
	core, remote := self.backends()
	switch {
	case core != nil:
		return self.openLocal(core, agentId, runId)
	case remote != nil:
		return self.daemon.open(ctx, remote, agentId, runId)
	case agentId == "":
		return sidecarThreadRecordStart(runId)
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
	if err != nil && agentId == "" {
		return sidecarThreadRecordStart(runId)
	}
	if err != nil {
		return nil, nil, sidecarThreadLocalError(core, err)
	}
	id, err := sidecar.ParseId(agentId)
	if run, runErr := sidecar.ParseId(runId); agentId == "" && runErr == nil {
		if agentOfRun, ok := harness.AgentOfRun(run); ok {
			id, err = agentOfRun, nil
		}
	}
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

func (self *sidecarHarnessThreadSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	eventWait := time.Duration(0)
	if wait {
		eventWait = self.eventWait
	}
	core, remote := self.backends()
	switch {
	case core != nil:
		harness, err := core.Harness()
		if err != nil {
			return nil, sidecarThreadLocalError(core, err)
		}
		return readSidecarHarnessThread(ctx, harness, agentId, after, eventWait)
	case remote != nil:
		return self.daemon.events(ctx, remote, agentId, after, eventWait)
	}
	return nil, errSidecarThreadUnavailable
}

func (self *sidecarHarnessThreadSource) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	args, err := sidecarThreadPageArgsOf(request)
	if err != nil {
		return nil, err
	}
	core, remote := self.backends()
	var page *sidecar.SessionPage
	switch {
	case core != nil:
		if page, err = core.SessionPage(ctx, args); err != nil {
			return nil, sidecarThreadLocalError(core, err)
		}
	case remote != nil:
		if page, err = self.daemon.page(ctx, remote, args); err != nil {
			return nil, self.daemon.readError(err)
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
	if page.UncheckedFrom != nil {
		answer.uncheckedFromId, answer.uncheckedCount = page.UncheckedFrom.String(), page.UncheckedCount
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
			unchecked:  read.Unchecked,
			copied:     read.Copied,
			item:       read.Item,
			parts:      map[string]*sidecarThreadNodePart{},
		}
		switch {
		case read.Invalid != "":
			node.gone = SidecarThreadGoneInvalid
		case read.State == sidecar.RecordEntryErased:
			node.gone = SidecarThreadGoneErased
		case read.State == sidecar.RecordEntryHidden:
			node.gone = SidecarThreadGoneHidden
			if read.HiddenBy != nil {
				node.hiddenById = read.HiddenBy.String()
			}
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
	core, remote := self.backends()
	var read *sidecar.SessionPartRange
	var err error
	switch {
	case core != nil:
		read, err = core.SessionPart(ctx, args)
	case remote != nil:
		read, err = self.daemon.part(ctx, remote, args)
	default:
		return nil, errSidecarThreadUnavailable
	}
	if err == nil {
		return &sidecarThreadPart{data: read.Data, byteCount: read.Count}, nil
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
	return nil, self.daemon.readError(err)
}

// What a screen tells apart of the core's errors: a vault that is locked. The rest
// is a read that failed.
func sidecarThreadLocalError(core *sidecar.Sidecar, err error) error {
	if status := core.Status(); status.State == sidecar.SidecarStateLocked && !status.IdleLocked {
		return &sidecarReadError{state: SidecarReadLocked}
	}
	return err
}
