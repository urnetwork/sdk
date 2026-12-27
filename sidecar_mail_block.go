//go:build !ios_extension && (!js || sidecar_page)

// Burner's Block Wizard (§15.9.2, §18.5). List wrappers expose the same
// ordered cards, subjects and reasons to native apps and the JSON ABI.
package sdk

import (
	"context"
	"slices"
	"strconv"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A sender as the user sees it, with the most recent subjects first.
type SidecarBlockCard struct {
	Key         string      `json:"key"`
	Name        string      `json:"name"`
	Kind        string      `json:"kind"`
	Verified    bool        `json:"verified"`
	Messages    int32       `json:"messages"`
	Opened      int32       `json:"opened"`
	Subjects    *StringList `json:"subjects"`
	Reasons     *StringList `json:"reasons"`
	Unsubscribe string      `json:"unsubscribe"`
	Why         string      `json:"why"`
	Decision    string      `json:"decision"`
}

// Cards in the order chosen by the mailbox reader.
type SidecarBlockCardList struct {
	exportedList[*SidecarBlockCard]
}

// An empty native list of sender cards.
func NewSidecarBlockCardList() *SidecarBlockCardList {
	return &SidecarBlockCardList{exportedList: *newExportedList[*SidecarBlockCard]()}
}

// Open choices or the confirmed summary, with counts for the summary screen.
type SidecarBlockBatch struct {
	Review        string                `json:"review,omitempty"`
	Version       int64                 `json:"version"`
	Blocked       int32                 `json:"blocked"`
	Kept          int32                 `json:"kept"`
	Later         int32                 `json:"later"`
	Unsubscribing int32                 `json:"unsubscribing"`
	Ok            bool                  `json:"ok"`
	Code          string                `json:"code,omitempty"`
	Message       string                `json:"message,omitempty"`
	Cards         *SidecarBlockCardList `json:"cards"`
	Left          int32                 `json:"left"`
	Resumed       bool                  `json:"resumed"`
	Done          bool                  `json:"done"`
}

// The result of loading, confirming or opening a one-sender batch.
type SidecarBlockBatchCallback connect.ApiCallback[*SidecarBlockBatch]

// A completed decision and the last reported delivery state.
type SidecarBlockEntry struct {
	Card  *SidecarBlockCard `json:"card"`
	State string            `json:"state"`
	Time  int64             `json:"time"`
	// The local reason for an unsuccessful request. No URL or response body.
	Failure string `json:"failure,omitempty"`
	// Set only for the website alternative that the person must open themselves.
	UnsubscribeUrl string `json:"unsubscribe_url,omitempty"`
	SubscribeUrl   string `json:"subscribe_url,omitempty"`
	// The person's rule that made the decision, which blocks nobody. Empty for their own.
	RuleId string `json:"rule_id,omitempty"`
	// Whether the person keeps this list from the rule.
	Kept bool `json:"kept,omitempty"`
}

// Decisions in descending time order.
type SidecarBlockEntryList struct {
	exportedList[*SidecarBlockEntry]
}

// An empty native list of history entries.
func NewSidecarBlockEntryList() *SidecarBlockEntryList {
	return &SidecarBlockEntryList{exportedList: *newExportedList[*SidecarBlockEntry]()}
}

// The active count and the oldest blocks to review when the mailbox reaches capacity.
type SidecarBlockHistory struct {
	Version int64                  `json:"version"`
	Oldest  *SidecarBlockCardList  `json:"oldest"`
	Ok      bool                   `json:"ok"`
	Code    string                 `json:"code,omitempty"`
	Message string                 `json:"message,omitempty"`
	Entries *SidecarBlockEntryList `json:"entries"`
	Count   int32                  `json:"count"`
}

// The result of reading the private decision history.
type SidecarBlockHistoryCallback connect.ApiCallback[*SidecarBlockHistory]

// Copies both slices before handing the card to a native caller.
func sidecarBlockCardOf(card *sidecar.MailBlockCard) *SidecarBlockCard {
	if card == nil {
		return nil
	}
	result := &SidecarBlockCard{
		Key: card.Key, Name: card.Name, Kind: card.Kind, Verified: card.Verified, Messages: card.Messages, Opened: card.Opened,
		Subjects: NewStringList(), Reasons: NewStringList(), Unsubscribe: card.Unsubscribe, Why: card.Why, Decision: card.Decision,
	}
	result.Subjects.addAll(card.Subjects...)
	result.Reasons.addAll(card.Reasons...)
	return result
}

// The private mailbox operations supported by both application backends.
type sidecarMailBlockBackend interface {
	blockRequest(context.Context, *sidecar.MailBlockRequest) (*sidecar.MailBlockResult, error)
}

// A call from a local, bound app to the mailbox reader.
func (self *sidecarMailCoreBackend) blockRequest(ctx context.Context, request *sidecar.MailBlockRequest) (*sidecar.MailBlockResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.BlockRequest(ctx, request)
}

// A confirmed app operation checked against the daemon’s active harness callers. On a session of its own, as a send is,
// since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) blockRequest(ctx context.Context, request *sidecar.MailBlockRequest) (*sidecar.MailBlockResult, error) {
	var reply *sidecar.MailBlockResult
	request.Network = self.network()
	if err := sidecarCallApart(ctx, self.remote, "mail.block", request, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "mail cleanup through its daemon")
	}
	return reply, nil
}

// Checks the handle and maps an absent backend or reply to the standard mail errors.
func (self *SidecarMail) blockRequest(ctx context.Context, request *sidecar.MailBlockRequest) (*sidecar.MailBlockResult, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	backend, ok := self.backend.(sidecarMailBlockBackend)
	if !ok {
		return nil, errSidecarMailUnavailable
	}
	reply, err := backend.blockRequest(ctx, request)
	if err != nil {
		return reply, err
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	return reply, nil
}

// A native snapshot needs its own version even when a binding compares
// list objects without examining their elements.
func (self *SidecarMail) nextBlockVersion() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockVersion++
	return self.blockVersion
}

// Builds the summary here so every application counts the same choices.
func (self *SidecarMail) blockBatch(request *sidecar.MailBlockRequest, callback SidecarBlockBatchCallback) {
	sidecarMailAnswer(self, func(ctx context.Context) *SidecarBlockBatch {
		reply, err := self.blockRequest(ctx, request)
		if err == nil && reply.Batch == nil {
			err = errSidecarMailReadEmpty
		}
		if err != nil {
			result := sidecarMailResultOf("", err)
			return &SidecarBlockBatch{Code: result.Code, Message: result.Message}
		}
		answer := &SidecarBlockBatch{Ok: true, Review: reply.Batch.Review, Version: self.nextBlockVersion(), Cards: NewSidecarBlockCardList(), Left: reply.Batch.Left, Resumed: reply.Batch.Resumed, Done: reply.Batch.Done}
		for _, card := range reply.Batch.Cards {
			answer.Cards.Add(sidecarBlockCardOf(card))
			switch card.Decision {
			case "keep":
				answer.Kept++
			case "later":
				answer.Later++
			case "block":
				answer.Blocked++
			case "unsubscribe_block":
				answer.Unsubscribing++
				answer.Blocked++
			}
		}
		return answer
	}, connect.ApiCallback[*SidecarBlockBatch](callback))
}

// Hands the wizard the email addresses in the device's contacts, where the person lets the app read them: it offers a
// card for none of them (DESIGN §15.9.2, D-BW-12). An app calls it before it shows B18's count or opens the wizard. Each
// call replaces the last, and an empty list is for a person who no longer allows it. The addresses stay in the memory of
// this device's process.
func (self *SidecarMail) SetContactAddresses(addresses *StringList, callback SidecarResultCallback) {
	contacts := []string{}
	if addresses != nil {
		contacts = slices.Clone(addresses.getAll())
	}
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			_, err := self.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "contacts", Contacts: contacts})
			return sidecarMailResultOf("", err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// Read B18's count without creating a batch. Value holds the decimal number of cards.
func (self *SidecarMail) GetBlockPreviewCount(callback SidecarResultCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			result, err := self.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "count"})
			if err != nil {
				return sidecarMailResultOf("", err)
			}
			if result.Count == nil || *result.Count < 0 {
				return sidecarMailResultOf("", errSidecarMailReadEmpty)
			}
			return sidecarMailResultOf(strconv.FormatInt(int64(*result.Count), 10), nil)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// Open B20's Spam senders, resuming an earlier unfinished cleanup first.
func (self *SidecarMail) GetSpamBlockBatch(callback SidecarBlockBatchCallback) {
	trace(func() { self.blockBatch(&sidecar.MailBlockRequest{Action: "spam"}, callback) })
}

// Return the unfinished batch first, otherwise up to twelve senders.
func (self *SidecarMail) GetBlockBatch(callback SidecarBlockBatchCallback) {
	trace(func() { self.blockBatch(&sidecar.MailBlockRequest{Action: "batch"}, callback) })
}

// Show one sender without staging anything. Cancel needs no cleanup.
func (self *SidecarMail) PreviewBlockSender(messageId *Id, callback SidecarBlockBatchCallback) {
	trace(func() { self.senderCard("preview_sender", messageId, callback) })
}

// Commit only the revisions in the reviewed summary. A stale review requires another explicit confirmation.
func (self *SidecarMail) FinishReviewedBlockBatch(review string, callback SidecarBlockBatchCallback) {
	trace(func() {
		self.blockBatch(&sidecar.MailBlockRequest{Action: "finish_reviewed", Review: review}, callback)
	})
}

// Start a batch for the sender of this message alone.
func (self *SidecarMail) BlockSender(messageId *Id, callback SidecarBlockBatchCallback) {
	trace(func() { self.senderCard("sender", messageId, callback) })
}

// Keep the same message binding when an owner moves from a preview to a choice.
func (self *SidecarMail) senderCard(action string, messageId *Id, callback SidecarBlockBatchCallback) {
	request := &sidecar.MailBlockRequest{Action: action}
	if messageId != nil {
		id := sidecar.Id(messageId.id)
		request.MessageId = &id
	}
	self.blockBatch(request, callback)
}

// Commit this batch. Open decisions have no effect on delivery.
func (self *SidecarMail) FinishBlockBatch(callback SidecarBlockBatchCallback) {
	trace(func() { self.blockBatch(&sidecar.MailBlockRequest{Action: "finish"}, callback) })
}

// Save a choice on an open card. A later call may change it before Done.
func (self *SidecarMail) DecideBlock(key, decision string, callback SidecarResultCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			_, err := self.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "decide", Key: key, Choice: decision})
			return sidecarMailResultOf("", err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// Remove the active tag and keep the former choice in the history.
func (self *SidecarMail) Unblock(key string, callback SidecarResultCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			_, err := self.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "unblock", Key: key})
			return sidecarMailResultOf("", err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// Read the outcomes and the oldest active blocks in one snapshot.
func (self *SidecarMail) GetBlockHistory(callback SidecarBlockHistoryCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarBlockHistory {
			reply, err := self.blockRequest(ctx, &sidecar.MailBlockRequest{Action: "history"})
			if err == nil && reply.History == nil {
				err = errSidecarMailReadEmpty
			}
			if err != nil {
				result := sidecarMailResultOf("", err)
				return &SidecarBlockHistory{Code: result.Code, Message: result.Message}
			}
			answer := &SidecarBlockHistory{Ok: true, Version: self.nextBlockVersion(), Oldest: NewSidecarBlockCardList(), Entries: NewSidecarBlockEntryList(), Count: reply.History.Count}
			for _, entry := range reply.History.Entries {
				answer.Entries.Add(&SidecarBlockEntry{Card: sidecarBlockCardOf(entry.Card), State: entry.State, Time: entry.Time, SubscribeUrl: entry.SubscribeUrl, UnsubscribeUrl: entry.UnsubscribeUrl, Failure: entry.Failure, RuleId: entry.RuleId, Kept: entry.Kept})
			}
			for index := answer.Entries.Len() - 1; index >= 0 && answer.Oldest.Len() < 3; index-- {
				entry := answer.Entries.Get(index)
				if entry.State != "unblocked" && (entry.Card.Decision == "block" || entry.Card.Decision == "unsubscribe_block") {
					answer.Oldest.Add(entry.Card)
				}
			}
			return answer
		}, connect.ApiCallback[*SidecarBlockHistory](callback))
	})
}
