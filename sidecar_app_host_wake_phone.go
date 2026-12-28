//go:build !ios_extension && !js

package sdk

// What a wake reads on a phone, and what of it stays on file (sidecar_app_host_wake.go).

import (
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const sidecarAppToldSuffix = ".told"

func (self *sidecarAppPhone) told(instance string) *sidecarAppToldRecord {
	if record, ok := readSidecarAppFiles[*sidecarAppToldRecord](self, sidecarAppToldSuffix)[instance]; ok && record != nil {
		maps.DeleteFunc(record.Many, func(_ string, many *sidecarAppToldMany) bool { return many == nil })
		return record
	}
	return &sidecarAppToldRecord{}
}

func (self *sidecarAppPhone) keepTold(instance string, record *sidecarAppToldRecord) error {
	return self.keepFileBeside(instance, sidecarAppToldSuffix, record)
}

func (self *sidecarAppLocal) waiting(ctx context.Context, asksName bool, answer func(waiting *sidecarAppWaiting)) {
	go func() {
		waiting, _ := traceWithReturn(func() *sidecarAppWaiting {
			local, _ := self.owner.backends()
			if local == nil || !self.owner.beginLocalWork() {
				return nil
			}
			defer self.owner.localWork.Done()
			nameIds := func() []string { return nil }
			if asksName {
				nameIds = self.readName(ctx)
			}
			var list *SidecarApprovalList
			if approvals := self.owner.GetApprovals(); approvals != nil {
				list = approvals.readPending()
			}
			waiting := sidecarAppWaitingOf(list)
			waiting.answeredIds = self.answeredRequests(ctx)
			waiting.mail, waiting.mailFromMillis = self.waitingMail(ctx, true)
			waiting.ends, waiting.nameIds = self.waitingEnds(ctx), nameIds()
			if ctx.Err() != nil || list == nil && waiting.mail == nil && waiting.ends == nil && waiting.nameIds == nil {
				return nil
			}
			return waiting
		})
		answer(waiting)
	}()
}

// How long the ends on the other devices may take to read: the rest of a wake doesn't wait for them.
const sidecarAppWakeEndsTimeout = 8 * time.Second

// What ended on the person's other devices, nil where none of it can be read now.
func (self *sidecarAppLocal) waitingEnds(ctx context.Context) []sidecarAppWaitingEnd {
	local, _ := self.owner.backends()
	if local == nil {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, sidecarAppWakeEndsTimeout)
	defer cancel()
	// a device whose file can't be read is left out, and its ends are news once it can
	ends, err := local.WakeEnds(readCtx)
	if err != nil && len(ends) == 0 {
		return nil
	}
	return sidecarAppWaitingEndsOf(ends)
}

// What waits in list for a person's word on this phone, and what of it is about their account's security, nothing for nil.
func sidecarAppWaitingOf(list *SidecarApprovalList) *sidecarAppWaiting {
	waiting := &sidecarAppWaiting{}
	if list == nil {
		return waiting
	}
	waiting.approvalsWhole = list.requestsErr == nil
	for _, item := range list.getAll() {
		switch kindId, targetId := sidecarAppNoticeKindOf(item); kindId {
		case SidecarWakeNoticeApproval:
			waiting.approvalIds = append(waiting.approvalIds, targetId)
		case SidecarWakeNoticeHeld:
			waiting.heldIds = append(waiting.heldIds, targetId)
		case SidecarWakeNoticeSecurity:
			waiting.securityIds = append(waiting.securityIds, targetId)
		}
	}
	return waiting
}

// What this device asked its team for and was answered, the newest first; nil where there is no team's directory or it can't be
// read now.
func (self *sidecarAppLocal) answeredRequests(ctx context.Context) []string {
	local, _ := self.owner.backends()
	if local == nil {
		return nil
	}
	directory := &sidecarDirectoryCoreBackend{local: local}
	if !directory.standing() {
		return nil
	}
	asked, err := directory.requests(ctx, &sidecar.DirectoryRequestFilter{
		Mine: true, States: []sidecar.DirectoryRequestState{sidecar.DirectoryRequestApproved, sidecar.DirectoryRequestDenied},
	})
	if err != nil {
		return nil
	}
	return sidecarAppAnsweredOf(asked)
}

func sidecarAppAnsweredOf(asked []*sidecarDirectoryAsked) []string {
	ids := []string{}
	// the core's are the older first
	for _, request := range slices.Backward(asked) {
		if len(ids) < sidecarAppWakeAnswerMax && request != nil && request.Stub != nil {
			ids = append(ids, request.Stub.RequestId)
		}
	}
	return ids
}

// The inbox's newest mail, nil where it can't be read as it is now, and since when that is all there is. With asks a receiver that this phone is paired with is
// asked for changes first, and one that is away leaves nothing to tell of.
func (self *sidecarAppLocal) waitingMail(ctx context.Context, asks bool) (mail []sidecarAppWaitingMail, fromMillis int64) {
	core := self.owner.GetMail()
	if core == nil || core.callErr() != nil {
		return nil, 0
	}
	backend, err := core.readBackend()
	if err != nil {
		return nil, 0
	}
	if paired, ok := backend.(sidecarMailWakeBackend); ok && asks {
		if _, err := paired.wakeRemote(ctx); err != nil {
			return nil, 0
		}
	}
	settings, ok := backend.(sidecarMailInboxSettingsBackend)
	if !ok {
		return nil, 0
	}
	preferences, err := settings.inboxSettings(ctx)
	if err != nil {
		return nil, 0
	}
	page, err := backend.listMessages(ctx, &sidecarMailListRequest{Limit: sidecarAppWakeMailMax})
	if err != nil || page == nil {
		return nil, 0
	}
	return sidecarAppWaitingMailOf(page.Messages, preferences), sidecarAppMailFromMillis(page)
}

// Since when page has all that is in the inbox. One with a message that this device can't read yet doesn't say what left it.
func sidecarAppMailFromMillis(page *sidecar.MailInboxPage) int64 {
	switch count := len(page.Messages); {
	case page.Unreadable != 0, page.NextCursor != "" && count == 0:
		return math.MaxInt64
	case page.NextCursor != "":
		return int64(page.Messages[count-1].TimeMillis) + 1
	}
	return 0
}

// An address without preferences has its notifications on, as a burner's names always do.
func sidecarAppWaitingMailOf(messages []*sidecar.MailInboxMessage, preferences map[string]*sidecar.MailInboxPreference) []sidecarAppWaitingMail {
	mails := []sidecarAppWaitingMail{}
	for _, message := range messages {
		preference := preferences[strings.ToLower(message.Address)]
		mails = append(mails, sidecarAppWaitingMail{
			id: message.Id, timeMillis: int64(message.TimeMillis), read: message.Seen,
			quiet: message.Seen || message.Spam || message.Trash || preference != nil && !preference.Notify,
		})
	}
	return mails
}

// Hears the approvals that wait, as a listener of theirs.
type sidecarAppPendingListener func(pending *SidecarApprovalList)

// See SidecarApprovalListener.
func (self sidecarAppPendingListener) ApprovalsChanged(pending *SidecarApprovalList) {
	self(pending)
}

// Hears that a request of this device's own was answered.
type sidecarAppAnswerListener func()

// See SidecarEventListener.
func (self sidecarAppAnswerListener) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventAccessDecided) {
		self()
	}
}

type sidecarAppInboxListener func()

// See SidecarMailInboxListener.
func (self sidecarAppInboxListener) OnInboxChanged() {
	self()
}

func (self *sidecarAppLocal) followWaiting(seen func(waiting *sidecarAppWaiting)) (stop func()) {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	subs := []Sub{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		subs = append(subs, approvals.AddPendingListener(sidecarAppPendingListener(func(pending *SidecarApprovalList) {
			seen(sidecarAppWaitingOf(pending))
		})))
	}
	wake := make(chan struct{}, 1)
	read := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	if mail := self.owner.GetMail(); mail != nil {
		subs = append(subs, mail.Inbox().AddListener(sidecarAppInboxListener(read)))
	}
	subs = append(subs, self.owner.AddEventListener(sidecarAppAnswerListener(read)))
	read()
	go connect.HandleError(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
			if answeredIds := self.answeredRequests(ctx); answeredIds != nil && ctx.Err() == nil {
				seen(&sidecarAppWaiting{answeredIds: answeredIds})
			}
			if mail, fromMillis := self.waitingMail(ctx, false); mail != nil && ctx.Err() == nil {
				seen(&sidecarAppWaiting{mail: mail, mailFromMillis: fromMillis})
			}
			if ends := self.waitingEnds(ctx); ends != nil && ctx.Err() == nil {
				seen(&sidecarAppWaiting{ends: ends})
			}
		}
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			for _, sub := range subs {
				sub.Close()
			}
		})
	}
}
