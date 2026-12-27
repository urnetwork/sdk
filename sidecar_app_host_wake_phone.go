//go:build !ios_extension && !js

package sdk

// What a wake reads on a phone, and what of it stays on file (sidecar_app_host_wake.go).

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const sidecarAppToldSuffix = ".told"

func (self *sidecarAppPhone) told(instance string) *sidecarAppToldRecord {
	if record, ok := readSidecarAppFiles[*sidecarAppToldRecord](self, sidecarAppToldSuffix)[instance]; ok && record != nil {
		return record
	}
	return &sidecarAppToldRecord{}
}

func (self *sidecarAppPhone) keepTold(instance string, record *sidecarAppToldRecord) error {
	return self.keepFileBeside(instance, sidecarAppToldSuffix, record)
}

func (self *sidecarAppLocal) waiting(ctx context.Context, answer func(waiting *sidecarAppWaiting)) {
	go func() {
		waiting, _ := traceWithReturn(func() *sidecarAppWaiting {
			local, _ := self.owner.backends()
			if local == nil || !self.owner.beginLocalWork() {
				return nil
			}
			defer self.owner.localWork.Done()
			var list *SidecarApprovalList
			if approvals := self.owner.GetApprovals(); approvals != nil {
				list = approvals.readPending()
			}
			waiting := sidecarAppWaitingOf(list)
			waiting.answeredIds = self.answeredRequests(ctx)
			waiting.mail, waiting.mailFromMillis = self.waitingMail(ctx, true)
			if ctx.Err() != nil || list == nil && waiting.mail == nil {
				return nil
			}
			return waiting
		})
		answer(waiting)
	}()
}

// The approvals of list that a person can answer on this phone, nothing for nil. A held delivery isn't one: only the device
// that holds it can let it go, so nobody is woken for it.
func sidecarAppWaitingOf(list *SidecarApprovalList) *sidecarAppWaiting {
	waiting := &sidecarAppWaiting{}
	if list == nil {
		return waiting
	}
	waiting.approvalsWhole = list.requestsErr == nil
	for _, item := range list.getAll() {
		if item.ApprovalId != nil && item.Action != sidecarDeliveryReview && item.Decisions != nil && 0 < item.Decisions.Len() {
			waiting.approvalIds = append(waiting.approvalIds, item.ApprovalId.String())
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
