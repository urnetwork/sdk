//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_session_thread_source_link.go -- the thread of a session on another device
// or in an enclave (DESIGN-COMPUTE.md, 7.10; T2, T9): its events from a link that
// this source opens (sidecar_harness_thread_link.go), and all before them from the
// run's record in the member's vault, as for a run of this device.
//
//   - The other device lets go of a session's oldest events, and the record comes by
//     the vault, some time after them. So the two may not meet yet. The thread shows
//     what the events have, says that earlier messages are not here, and reads the
//     vault again until they are.
//   - A joined session that ends or is lost stays so until the person tries again. A
//     link to an enclave is opened again as long as it only doesn't answer.
//   - While the thread is hidden the link is kept for a while, since opening it again
//     brings all that the other side keeps, and for as long as another screen shows
//     what its events say: the plan, which on a phone opens over the thread.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// how long a hidden thread keeps its link that no other screen reads
	sidecarThreadLinkKeep = time.Minute
	// between two reads of the vault for what is not here yet, longer after each
	sidecarThreadVaultInterval    = 5 * time.Second
	sidecarThreadVaultIntervalMax = time.Minute
	// how many of a run's entries are looked at for the place where its events begin
	sidecarThreadMeetingNodeCount = 64
)

// The thread of a session that the harness harnessId holds, a SidecarHarnessRow's
// Key: "enclave:<name>" attaches to it, "device:<sidecar id>" joins it, for which
// the id can be the Sidecar's in an enclave too, as a session names its holder.
// ur.io joins none, and attaches to both. One of agentId and runId can be "". It
// opens the link itself, and Close ends it.
func (self *Sidecar) OpenHarnessThreadViewController(api *Api, harnessId string, agentId string, runId string) *SidecarSessionThreadViewController {
	harnessId = sidecarHarnessNameOf(harnessId)
	agentId = idTextOf(agentId)
	runId = idTextOf(runId)
	settings := defaultSidecarThreadSettings()
	member := newSidecarViewMember(self, api)
	source := &sidecarLinkThreadSource{
		record:    newSidecarHarnessThreadSource(self, settings.EventWait),
		harnessId: harnessId,
		eventWait: settings.EventWait,
		callerOf:  func() (*sidecarHarnessCaller, error) { return self.harnessCaller(member) },

		filesElsewhere: sidecarSessionsFilesElsewhereOf(self),
		shown:          self.shownHarnessEvent,
	}
	view := openSidecarLinkThread(self.ctx, source, agentId, runId, settings, defaultSidecarThreadListSettings(), member)
	view.recordNews = &self.recordNews
	return view
}

func openSidecarLinkThread(
	ownerCtx context.Context, source *sidecarLinkThreadSource, agentId string, runId string,
	settings *sidecarThreadSettings, listSettings *sidecarListSettings, member sidecarViewMember,
) *SidecarSessionThreadViewController {
	controller := newSidecarSessionThreadViewController(ownerCtx, source, agentId, runId, settings, defaultSidecarViewSettings(), listSettings, member)
	source.recordCame = controller.recordCame
	source.opening = make(chan struct{}, 1)
	context.AfterFunc(controller.ctx, source.close)
	return controller
}

// The run's record, as the thread of a run of this device reads it.
type sidecarThreadRecord interface {
	page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error)
	part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error)
}

// See the file header.
type sidecarLinkThreadSource struct {
	record    sidecarThreadRecord
	harnessId string
	eventWait time.Duration
	// what the links are opened by
	callerOf func() (*sidecarHarnessCaller, error)
	// whether this app reaches the files of its ur alone, nil for no
	filesElsewhere func() bool
	// an event as the person's list of redacted values has it shown, nil for one it can't check
	shown func(event *sidecar.HarnessEvent) *sidecar.HarnessEvent
	// the record has more than when a page was read from it
	recordCame func()
	// one opening at a time: of two at once each would open a link, and one be left
	opening chan struct{}

	stateLock sync.Mutex
	closed    bool
	runId     string
	link      *sidecarHarnessThreadLink
	// how often the thread is open, which is twice for a moment as it opens again
	openCount int
	// of the last link, for the next to go on from
	log *sidecar.HarnessLinkLog
	// ends the link of a hidden thread
	stopKeep func() bool
	// reads the vault again, until the thread is hidden or what it waits for is here
	stopWaiting context.CancelFunc
}

// See SidecarThreadSnapshot.FilesElsewhere.
func (self *sidecarLinkThreadSource) areFilesElsewhere() bool {
	return self.filesElsewhere != nil && strings.HasPrefix(self.harnessId, SidecarHarnessDevice+":") && self.filesElsewhere()
}

// Ends the link and forgets the session's text, for a thread that closed or whose
// member is signed in no more.
func (self *sidecarLinkThreadSource) close() {
	link := func() *sidecarHarnessThreadLink {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		link := self.link
		self.link, self.log = nil, nil
		if self.stopWaiting != nil {
			self.stopWaiting()
			self.stopWaiting = nil
		}
		return link
	}()
	if link != nil {
		link.close()
	}
}

func (self *sidecarLinkThreadSource) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	caller, err := self.callerOf()
	if err != nil {
		return nil, nil, err
	}
	self.stopWait()
	link, isNew, err := self.linkTo(ctx, caller, agentId, runId)
	if err != nil {
		return self.openWithout(ctx, caller, agentId, runId, err)
	}
	if isNew {
		link.catchUp(ctx)
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.openCount += 1
	}()
	opened := link.log.Start()
	start := &sidecarThreadStart{
		agentId:      link.agentId,
		runId:        link.view.session,
		after:        opened.After,
		leafItemId:   opened.LeafEntryId,
		running:      opened.Running,
		standing:     sidecarThreadEventsOf(opened.Standing),
		isBroken:     opened.IsBroken,
		restartCount: opened.RestartCount,
		promptOnly:   link.view.joined,
	}
	if opened.IsBroken || opened.IsWhole {
		start.leafItemId, start.isBehind = self.meet(ctx, link, opened.IsWhole)
	}
	if start.isBehind {
		leafItemId := start.leafItemId
		self.await(func(ctx context.Context) bool {
			// the thread starts again at each entry that comes, or it would show none of
			// them until the two meet, which a long answer can put off for minutes
			if newest, isBehind := self.meet(ctx, link, false); isBehind && (newest == "" || newest == leafItemId) {
				return false
			}
			link.log.Restart()
			return true
		})
	}
	return start, sync.OnceFunc(self.release), nil
}

// The link that the thread has, or a new one. An opening that comes while another is
// under way has the link of that one.
func (self *sidecarLinkThreadSource) linkTo(ctx context.Context, caller *sidecarHarnessCaller, agentId string, runId string) (link *sidecarHarnessThreadLink, isNew bool, err error) {
	select {
	case self.opening <- struct{}{}:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	defer func() { <-self.opening }()
	held, log := func() (*sidecarHarnessThreadLink, *sidecar.HarnessLinkLog) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.stopKeep != nil {
			self.stopKeep()
			self.stopKeep = nil
		}
		return self.link, self.log
	}()
	if held != nil && held.ended() == nil {
		return held, false, nil
	}
	if runId == "" {
		if runId, err = self.runOf(ctx, caller, agentId); err != nil {
			return nil, false, err
		}
	}
	if link, err = caller.openThreadLink(ctx, self.harnessId, runId, log, self.shown); err != nil {
		return nil, false, err
	}
	isClosed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.closed {
			self.link, self.log, self.runId = link, link.log, runId
		}
		return self.closed
	}()
	if isClosed {
		link.close()
		return nil, false, errSidecarThreadLinkLost
	}
	return link, true, nil
}

var (
	errSidecarThreadLinkLost      = errors.New("the link to the session's device ended")
	errSidecarThreadLinkNoSession = errors.New("the harness does not have the session")
)

// The run of an agent, by the harness's own list.
func (self *sidecarLinkThreadSource) runOf(ctx context.Context, caller *sidecarHarnessCaller, agentId string) (string, error) {
	row, err := caller.rosterRow(ctx, self.harnessId)
	if err != nil {
		return "", err
	}
	for _, agent := range row.Agents {
		if agentId != "" && agent.Id.String() == agentId && agent.Run != (sidecar.Id{}) {
			return agent.Run.String(), nil
		}
	}
	return "", errSidecarThreadLinkNoSession
}

// Where there is no link: the run's record, with the reason beside it, or the reason
// alone. A thread that was followed is tried again while its harness only doesn't
// answer.
func (self *sidecarLinkThreadSource) openWithout(
	ctx context.Context, caller *sidecarHarnessCaller, agentId string, runId string, linkErr error,
) (*sidecarThreadStart, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	hadLink, heldRunId := func() (bool, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.link != nil, self.runId
	}()
	if runId == "" {
		runId = heldRunId
	}
	linkErrorId := caller.threadLinkErrorId(ctx, self.harnessId, agentId, runId, linkErr)
	if hadLink && linkErrorId == SidecarThreadLinkNotAnswering && !caller.isJoin(self.harnessId) {
		return nil, nil, errSidecarThreadLinkLost
	}
	for _, isLocal := range []bool{true, false} {
		page, err := self.record.page(ctx, &sidecarThreadRecordRequest{runId: runId, nodeCount: 1, localOnly: isLocal})
		if err == nil && 0 < len(page.nodes) {
			start, _, err := sidecarThreadRecordStart(runId)
			if err != nil {
				return nil, nil, err
			}
			start.linkErrorId = linkErrorId
			return start, nil, nil
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	return nil, nil, &sidecarReadError{state: SidecarReadUnavailable, id: linkErrorId}
}

// The entry that the record of a run holds before the first that the link's events
// name, for a thread whose events don't say it. isBehind is whether some message may
// be missing between the two, which is so until the record has an entry that the
// events name. Of a run whose events are all here it is the one of the run before.
func (self *sidecarLinkThreadSource) meet(ctx context.Context, link *sidecarHarnessThreadLink, isWhole bool) (leafItemId string, isBehind bool) {
	request := &sidecarThreadRecordRequest{
		runId:     link.view.session,
		newer:     isWhole,
		nodeCount: sidecarThreadMeetingNodeCount,
		localOnly: true,
	}
	page, err := self.record.page(ctx, request)
	if err != nil {
		return "", !isWhole
	}
	if isWhole && page.parentRunId == "" {
		return "", false
	}
	itemIds := make([]string, 0, len(page.nodes))
	for _, node := range page.nodes {
		entry := &sidecarThreadEntry{}
		if json.Unmarshal(node.item, entry) == nil && entry.Id != "" {
			itemIds = append(itemIds, entry.Id)
		}
	}
	named := slices.IndexFunc(itemIds, link.log.Names)
	switch {
	case 0 < named:
		return itemIds[named-1], false
	case named == 0:
		// the events go back further than what was looked at
		return "", !isWhole && page.hasOlder
	case !isWhole && 0 < len(itemIds):
		return itemIds[len(itemIds)-1], true
	}
	return "", !isWhole
}

func (self *sidecarLinkThreadSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	link := func() *sidecarHarnessThreadLink {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.link
	}()
	if link == nil || link.agentId != agentId {
		return nil, errSidecarThreadLinkLost
	}
	eventWait := time.Duration(0)
	if wait {
		eventWait = self.eventWait
	}
	// what came before the link ended is shown first
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(link.view.life, cancel)()
	read, err := link.log.ViewEvents(readCtx, after, eventWait)
	if err != nil && ctx.Err() == nil && readCtx.Err() != nil {
		read, err = link.log.ViewEvents(ctx, after, 0)
	}
	if err != nil {
		return nil, err
	}
	if 0 < len(read.Events) || read.Gap || link.view.life.Err() == nil {
		return &sidecarThreadEvents{events: sidecarThreadEventsOf(read.Events), next: read.Next, gap: read.Gap}, nil
	}
	if !link.view.joined || sidecarHarnessErrorIs(link.ended(), sidecar.ErrHarnessRemoteMissed) {
		// opening it again says what became of it
		return nil, errSidecarThreadLinkLost
	}
	return &sidecarThreadEvents{
		next:        after,
		ended:       true,
		linkErrorId: link.caller.threadLinkErrorId(ctx, self.harnessId, link.agentId, link.view.session, errSidecarThreadLinkLost),
	}, nil
}

// Ends the link after a while, unless the thread is shown again.
func (self *sidecarLinkThreadSource) release() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.openCount -= 1
	if 0 < self.openCount {
		return
	}
	if self.stopWaiting != nil {
		self.stopWaiting()
		self.stopWaiting = nil
	}
	if self.link != nil && self.link.ended() == nil {
		self.link.caller.views.takeRead(self.link.view)
		self.keepWithLock(self.link)
	}
}

// Lets the link of the hidden thread go after a while, or looks again then where a
// screen asked for its events meanwhile. With stateLock held.
func (self *sidecarLinkThreadSource) keepWithLock(link *sidecarHarnessThreadLink) {
	self.stopKeep = link.caller.clock.AfterFunc(sidecarThreadLinkKeep, func() {
		isDone := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed || self.link != link || self.stopKeep == nil {
				// it is shown again, or the link is gone
				return false
			}
			if link.caller.views.takeRead(link.view) {
				self.keepWithLock(link)
				return false
			}
			return true
		}()
		if isDone {
			link.close()
		}
	})
}

func (self *sidecarLinkThreadSource) stopWait() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.stopWaiting != nil {
		self.stopWaiting()
		self.stopWaiting = nil
	}
}

// Reads the vault until found says that what the thread waits for is here.
func (self *sidecarLinkThreadSource) await(found func(ctx context.Context) bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.link == nil || self.closed {
		return
	}
	if self.stopWaiting != nil {
		self.stopWaiting()
	}
	link := self.link
	ctx, cancel := context.WithCancel(link.view.life)
	self.stopWaiting = cancel
	go func() {
		defer cancel()
		request := &sidecarThreadRecordRequest{runId: link.view.session, nodeCount: 1}
		for interval := sidecarThreadVaultInterval; ; interval = min(2*interval, sidecarThreadVaultIntervalMax) {
			// it brings the run's newest entries to this device
			if _, err := self.record.page(ctx, request); err == nil && ctx.Err() == nil && found(ctx) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-link.caller.clock.After(interval):
			}
		}
	}()
}

// A page of the record. One from an entry that is not here yet has nothing, and says
// that it is not all: the vault is read again until it is.
func (self *sidecarLinkThreadSource) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	page, err := self.record.page(ctx, request)
	link, runId := func() (*sidecarHarnessThreadLink, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.link, self.runId
	}()
	isHere := err == nil && (0 < len(page.nodes) || request.newer || !page.unsynced)
	if isHere || ctx.Err() != nil || link == nil || request.runId != runId || request.seq != 0 || request.nodeId != "" {
		return page, err
	}
	var readError *sidecarReadError
	if errors.As(err, &readError) && readError.state == SidecarReadUnavailable {
		// a daemon that cannot read a record at all
		return page, err
	}
	asked := *request
	asked.localOnly, asked.nodeCount = true, 1
	self.await(func(ctx context.Context) bool {
		page, err := self.record.page(ctx, &asked)
		if err != nil || len(page.nodes) == 0 {
			return false
		}
		self.recordCame()
		return true
	})
	return &sidecarThreadRecordPage{unsynced: true}, nil
}

func (self *sidecarLinkThreadSource) part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error) {
	return self.record.part(ctx, request)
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
