//go:build !ios_extension && (!js || sidecar_page)

// Burner's inbox (DESIGN-UI.md's Burner screens B1, B3, B4, B12, B14 and B20; DESIGN.md §15.7, §15.9, §18.5; R-MAIL-13,
// R-MAIL-16; UI-HANDOFF.md section 5.4's sdk-mail-read): the view controller the mail screens bind, made once per
// SidecarMail, so once per Sidecar (SidecarMail.Inbox), beside the book (SidecarMail.Book), whose addresses, groups and
// categories these counts and lists join by address and label. Over SidecarMail's read backend (sidecar_mail_read.go):
// the core's MailClient in process, or ur daemon's methods that call it, so a desktop app shows what its daemon holds
// and both answer the same JSON, the core's sidecar.MailInbox* types. Every structure is JSON text, as gomobile binds
// strings, int64, bool, errors and listener interfaces alone.
//
//	State()              the Inbox folder's unread counts (sidecar.MailInboxUnread): each address with unread mail
//	                     but a burner's, by address with its kind; each burner's, by label, its category's (B1);
//	                     inboxes, unread mail in the member's All inboxes selection (Q-UI-7, QD-1727);
//	                     complete, false once the core's scan bound cut the count, each count then at least what it
//	                     says; the newest message's id and time; and unavailable, the part that could not be read
//	AddListener(l)       OnInboxChanged once an action through the inbox or MarkSeen changed something, at each new
//	                     message the local core writes, and once a refresh, every InboxRefreshInterval while a listener
//	                     is held, reads a State other than the one last answered, another device's change among them;
//	                     on a Go thread, so hop to the UI's
//	List(json)           {"folder", "label", "addresses", "burner_labels", "inboxes", "cursor", "limit"}: one page,
//	                     newest first, of a folder (inbox, sent, spam, trash, archive, all, or label with its label)
//	                     of the messages the selection takes: the member's All inboxes with "inboxes" (B3, each message tagged by
//	                     its address and kind, its receiver label, validated, opportunistic or member-signed, and its
//	                     sign-in code as "code"), one inbox or group by its address (B3's chips, B4's folders), a
//	                     category by its burner's label (B14: every name at the label and at each label its rotations
//	                     left it, each message tagged with the address it reached and the category's current label
//	                     as "category_label", for the screen to group by address; State's burner counts go by that
//	                     current label too), or the
//	                     spam folder (B20: each message's spam_reason, verdict, filter or sender_check, and spam_score,
//	                     parts per thousand). archive is the Archive folder of B4, B14 and B20 (QD-1477): the
//	                     messages carrying the archive label, which inbox leaves out, trash and spam keeping their
//	                     precedence over it; each message's "archived" says it carries the label. Answers {"ok": true,
//	                     "messages", "next_cursor", "unreadable"}, and on the first page "waiting" and "waiting_more":
//	                     the mail that has arrived while a downgrade's grace holds the mailbox read-only (D-MAIL-21),
//	                     with no text and no code, which Read and Flag don't know until it was let in
//	Read(id)             one message, its id as a list names it (B12): {"ok": true, "read": {...}} with its headers,
//	                     its text alone, never an HTML part, so no remote image loads (Q-UI-21), its attachments as
//	                     links, its label's stated basis ("tls_statement"), its code and "reply_from", the address a
//	                     reply goes out from. A read marks nothing seen: the app's Flag or MarkSeen does. Beside it
//	                     "links", the web addresses of its text a tap may open once the person says so (QD-1745), as
//	                     this device reads the text it shows: {"start", "end"} in UTF-16 units, "url" as written and
//	                     "host" in ASCII; an address that hides whose it is has none and stays text
//	Search(json)         {"text", "spam", "trash", "older", "limit"}: the messages a search finds (B3, B4, B5), spam and
//	                     trash left out unless asked, over the latest months, or with "older" the whole mailbox. A
//	                     device paired with the network's mail receiver searches there, and while that is away over
//	                     what it kept. Answers {"ok": true, "hits", "limited", "left_out", "kept"}: each hit's "id" as
//	                     a list names it with its sender, subject, snippet and state; limited, there may be more;
//	                     left_out, what of the mail wasn't searched; kept, the receiver was away (GetMailPlace has its
//	                     line). A blank text is MAIL_INVALID
//	Sends(json)          {"open", "cursor", "limit"}: the person's sends and what became of each (QD-1749, QD-1750),
//	                     newest first: the Sent folder's copies a page at a time, for the outcomes on the copy in Sent
//	                     (B12), or with "open" the sends still on their way or needing the person alone, in one answer,
//	                     for B1's row and the Outbox. Answers {"ok": true, "sends", "next_cursor", "more", "untold",
//	                     "unreadable"}: each send's "send_id" as GetSendResult takes it, its "message" as a list's, and
//	                     "domains", an outcome a recipient domain with §18.5's copy, as GetSendResult answers them. Its
//	                     "state" is needs_attention, on_its_way or sent; unread where its record could not be read now,
//	                     as "untold" says of the answer; and left out where the mailbox keeps no outcome, as for mail
//	                     inside the network, a mail client's submission and a send past 30 days. The mail_send event is
//	                     the cue to read again. No draft is in it: no device keeps one. A Sent copy that List or Read
//	                     answers names its own "send_id"
//	Flag(json)           {"ids", "seen", "flagged", "trash", "archive", "verdict"}: each field given changes on every
//	                     message named, archive true moving it into the Archive folder (B12's Archive button) and
//	                     false back to inbox (its undo), verdict spam, not_spam (B20's Not spam, which teaches the
//	                     mailbox's filter) or none; {"ok": true, "taught", "teach_failed"}, each count left out at 0. A
//	                     person's act: the remote backend sends it confirmed
//	SaveAttachment(id, index, directory)
//	                     one attachment Read listed, to a new file in a folder (sidecar_mail_attachment.go)
//	Status()             {"ok": true, "status": {...}}: mail on, this device's receiver, whether a mail indexer stands
//	                     and §15.6's prompt while none does
//	Wake(callback)       the app's vendor wake of class evs, which a paired receiver's new mail sends while the app is
//	                     closed: the receiver asked for changes once, then State in the result's Value
//	                     (sidecar_mail_remote_wake.go)
//
// An action answers {"ok": false, "code", "message"} for a refusal, the code one of SidecarMail's MAIL_ codes:
// MAIL_INVALID for an id, folder or cursor out of shape or a message this device's view does not hold. An action's
// error is for a request that does not parse alone, and State's for a mail that has closed.
//
// What the screens still lack (sdk-mail-read's report, the Archive folder and B12's Archive button served since
// QD-1477, a category's earlier addresses since sdk-ui-mail-rotate, the person's own spam reports since QD-1819:
// sidecar_mail_spam_report.go's ReportSpam, and "reported" on a message): a spam message's model (B20, the mail tools'
// model is unbuilt, and with it a report no person made), and an unsure call's "maybe", which no threshold defines; a rendered HTML body and Load images (B12), since the core reads the text part alone;
// the indexer's own status at B1's top (COMPUTE §7.6's enclave_status). Nothing here logs an
// address, a subject or a code (I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A listener of the inbox.
type SidecarMailInboxListener interface {
	// The inbox changed: State and the lists answer anew.
	OnInboxChanged()
}

// Burner's inbox (the file's comment). Safe for concurrent use.
type SidecarMailInbox struct {
	mail *SidecarMail

	stateLock sync.Mutex
	listeners map[*sidecarMailInboxListen]bool
	// the refresh's end while a listener is held, nil while none is
	refreshCancel context.CancelFunc
	// takes one change an action made, which the refresh tells the listeners
	changed chan struct{}
	// the hash of the State last answered or refreshed, so a refresh tells only a change
	stateSha256 [32]byte
	// the refresh's wait, time.After but where a test drives it
	after func(d time.Duration) <-chan time.Time
}

// One AddListener's listener.
type sidecarMailInboxListen struct {
	listener SidecarMailInboxListener
}

// What the inbox's request parsing refuses: the text names no value the request held.
var errSidecarMailInboxRequest = errors.New("mail inbox: the request is malformed")

// Burner's inbox for this mail, made at the first call and the same one at every call after.
func (self *SidecarMail) Inbox() *SidecarMailInbox {
	inbox, _ := traceWithReturn(func() *SidecarMailInbox {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.inbox == nil {
			self.inbox = &SidecarMailInbox{
				mail: self, listeners: map[*sidecarMailInboxListen]bool{}, changed: make(chan struct{}, 1), after: time.After,
			}
		}
		return self.inbox
	})
	return inbox
}

// The inbox's state (the file's comment).
type sidecarMailInboxState struct {
	sidecar.MailInboxUnread
	Unavailable []*sidecarMailBookUnavailable `json:"unavailable,omitempty"`
}

// What a read or an action answers (the file's comment); each fills the fields it names. List answers its page as
// sidecarMailInboxPageAnswer.
type sidecarMailInboxAnswer struct {
	Ok      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// Read's message.
	Read *sidecar.MailInboxRead `json:"read,omitempty"`
	// Read's addresses a tap may open, in the text's order.
	Links []*sidecar.MailWebLink `json:"links,omitempty"`
	// Flag's teaching of the mailbox's filter.
	Taught      int `json:"taught,omitempty"`
	TeachFailed int `json:"teach_failed,omitempty"`
	// Status's.
	Status *sidecarMailStatus `json:"status,omitempty"`
}

// List's answer: a page, its messages named even when there are none.
type sidecarMailInboxPageAnswer struct {
	Ok       bool                        `json:"ok"`
	Messages []*sidecar.MailInboxMessage `json:"messages"`
	// What the next page's cursor is; "" after the last.
	NextCursor string `json:"next_cursor,omitempty"`
	// Records the core passed over as unreadable, never shown.
	Unreadable int `json:"unreadable"`
	// sidecar.MailInboxPage's: what has arrived and is not let in yet, and whether more waits than it names.
	Waiting     []*sidecar.MailInboxMessage `json:"waiting,omitempty"`
	WaitingMore bool                        `json:"waiting_more,omitempty"`
}

// Search's answer, its hits named even when there are none.
type sidecarMailInboxSearchAnswer struct {
	Ok      bool                   `json:"ok"`
	Hits    []*sidecar.MailFindHit `json:"hits"`
	Limited bool                   `json:"limited"`
	LeftOut *sidecar.SearchLeftOut `json:"left_out,omitempty"`
	Kept    bool                   `json:"kept,omitempty"`
}

// Sends' answer, its sends named even when there are none.
type sidecarMailInboxSendsAnswer struct {
	Ok    bool                    `json:"ok"`
	Sends []*sidecarMailInboxSend `json:"sends"`
	// What the next page's cursor is; "" after the last, and always with open.
	NextCursor string `json:"next_cursor,omitempty"`
	// With open: more are open than one answer holds, the newest kept.
	More bool `json:"more,omitempty"`
	// Some outcomes could not be read now.
	Untold bool `json:"untold,omitempty"`
	// Records the core passed over as unreadable, never shown.
	Unreadable int `json:"unreadable"`
}

// One send of it (sidecar.MailSendEntry), each domain as GetSendResult answers one, its copy among it.
type sidecarMailInboxSend struct {
	SendId     *sidecar.Id               `json:"send_id,omitempty"`
	State      string                    `json:"state,omitempty"`
	TimeMillis uint64                    `json:"time_millis"`
	Message    *sidecar.MailInboxMessage `json:"message,omitempty"`
	Domains    []*SidecarSendDomain      `json:"domains"`
}

// The answer to a read or an action that ended in err.
func sidecarMailInboxRefusal(err error) *sidecarMailInboxAnswer {
	return &sidecarMailInboxAnswer{Code: sidecarMailCodeOf(err), Message: err.Error()}
}

// requestJson into request, strictly: a field it does not name refuses.
func sidecarMailInboxDecode(requestJson string, request any) error {
	if err := sidecarMailBookDecode(requestJson, request); err != nil {
		return errSidecarMailInboxRequest
	}
	return nil
}

// A call's context within CallTimeout of the call's own work (sidecar_config_save.go), and the read backend, or the error
// the call answers.
func (self *SidecarMailInbox) callCtx() (context.Context, context.CancelFunc, sidecarMailReadBackend, error) {
	if err := self.mail.callErr(); err != nil {
		return nil, nil, nil, err
	}
	backend, err := self.mail.readBackend()
	if err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := sidecar.WithRequestTimeout(self.mail.ctx, nil, self.mail.settings.CallTimeout)
	return ctx, cancel, backend, nil
}

// Runs a read or an action and answers what it answers as JSON, telling the listeners once an action that answered
// ok changed something.
func (self *SidecarMailInbox) answer(acts bool, call func(ctx context.Context, backend sidecarMailReadBackend) (any, bool)) (string, error) {
	ctx, cancel, backend, err := self.callCtx()
	if err != nil {
		return sidecarMailBookJson(sidecarMailInboxRefusal(err))
	}
	defer cancel()
	answer, ok := call(ctx, backend)
	if acts && ok {
		self.change()
	}
	return sidecarMailBookJson(answer)
}

// Tells the refresh an action changed the inbox, dropping the word if one is waiting already.
func (self *SidecarMailInbox) change() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// The inbox now (the file's comment), as JSON.
func (self *SidecarMailInbox) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := self.mail.callErr(); err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(self.mail.ctx, self.mail.settings.CallTimeout)
		defer cancel()
		_, encoded, err := self.answered(ctx)
		return string(encoded), err
	})
}

// The counts now, and as JSON. They are the last ones answered, so the refresh tells what changes from them.
func (self *SidecarMailInbox) answered(ctx context.Context) (*sidecarMailInboxState, []byte, error) {
	state := self.read(ctx)
	encoded, err := json.Marshal(state)
	if err != nil {
		return nil, nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stateSha256 = sha256.Sum256(encoded)
	return state, encoded, nil
}

// Reads the counts, a refusal named in Unavailable rather than failing the state.
func (self *SidecarMailInbox) read(ctx context.Context) *sidecarMailInboxState {
	backend, err := self.mail.readBackend()
	if err != nil {
		return sidecarMailInboxStateOf(nil, err)
	}
	unread, err := backend.unread(ctx)
	if err != nil {
		err = sidecarMailPartError(ctx, err)
	}
	return sidecarMailInboxStateOf(unread, err)
}

// Renders the same counts and refusal details for a state read and a wake.
func sidecarMailInboxStateOf(unread *sidecar.MailInboxUnread, err error) *sidecarMailInboxState {
	state := &sidecarMailInboxState{MailInboxUnread: sidecar.MailInboxUnread{
		Addresses: []*sidecar.MailInboxUnreadAddress{}, Burners: []*sidecar.MailInboxUnreadBurner{},
	}}
	unavailable := func(err error) {
		state.Unavailable = append(state.Unavailable, &sidecarMailBookUnavailable{Part: "unread", Code: sidecarMailCodeOf(err), Message: err.Error(), err: err})
	}
	if err != nil {
		unavailable(err)
		return state
	}
	if unread == nil {
		unavailable(errSidecarMailReadEmpty)
		return state
	}
	state.MailInboxUnread = *unread
	// The local read's freshness is for wake admission only.
	state.Fresh = nil
	if state.Addresses == nil {
		state.Addresses = []*sidecar.MailInboxUnreadAddress{}
	}
	if state.Burners == nil {
		state.Burners = []*sidecar.MailInboxUnreadBurner{}
	}
	return state
}

// Adds listener (the file's comment); the Sub removes it. The first listener starts the refresh and the last one's
// removal ends it.
func (self *SidecarMailInbox) AddListener(listener SidecarMailInboxListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil || self.mail.callErr() != nil {
			return newSub(func() {})
		}
		listen := &sidecarMailInboxListen{listener: listener}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.listeners[listen] = true
			if self.refreshCancel == nil {
				ctx, cancel := context.WithCancel(self.mail.ctx)
				self.refreshCancel = cancel
				go connect.HandleError(func() { self.refresh(ctx) })
			}
		}()
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.listeners, listen)
				if len(self.listeners) == 0 && self.refreshCancel != nil {
					self.refreshCancel()
					self.refreshCancel = nil
				}
			})
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Tells the listeners of each change until ctx ends: one an action made, and one the local core's hint raised, at
// once; and every InboxRefreshInterval a State read that differs from the last one answered. A non-positive interval
// refreshes only after actions and hints.
func (self *SidecarMailInbox) refresh(ctx context.Context) {
	var hints func() (uint64, <-chan struct{})
	if backend, err := self.mail.readBackend(); err == nil {
		hints = backend.hints
	}
	lastRevision := uint64(0)
	if hints != nil {
		lastRevision, _ = hints()
	}
	for {
		// subscribed in the same read as the revision, so no hint between them is lost
		var hinted <-chan struct{}
		if hints != nil {
			var revision uint64
			revision, hinted = hints()
			if revision != lastRevision {
				lastRevision = revision
				self.tell(ctx)
				continue
			}
		}
		var wait <-chan time.Time
		if interval := self.mail.settings.InboxRefreshInterval; 0 < interval {
			wait = self.after(interval)
		}
		select {
		case <-ctx.Done():
			return
		case <-self.changed:
			self.tell(ctx)
		case <-hinted:
			// the next turn reads the revision this closed for, and tells it
		case <-wait:
			readCtx, cancel := context.WithTimeout(ctx, self.mail.settings.CallTimeout)
			encoded, err := json.Marshal(self.read(readCtx))
			cancel()
			if err != nil || ctx.Err() != nil {
				continue
			}
			stateSha256 := sha256.Sum256(encoded)
			moved := func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if self.stateSha256 == stateSha256 {
					return false
				}
				self.stateSha256 = stateSha256
				return true
			}()
			if moved {
				self.tell(ctx)
			}
		}
	}
}

// Calls each listener's OnInboxChanged, no lock held, unless ctx ended.
func (self *SidecarMailInbox) tell(ctx context.Context) {
	listeners := func() []SidecarMailInboxListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		listeners := []SidecarMailInboxListener{}
		for listen := range self.listeners {
			listeners = append(listeners, listen.listener)
		}
		return listeners
	}()
	for _, listener := range listeners {
		if ctx.Err() != nil {
			return
		}
		connect.HandleError(listener.OnInboxChanged)
	}
}

// One page of a folder of the messages a selection takes (the file's comment). Changes nothing, so tells no listener.
func (self *SidecarMailInbox) List(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailListRequest{}
		if err := sidecarMailInboxDecode(requestJson, request); err != nil {
			return "", err
		}
		if _, _, err := request.parse(); err != nil {
			return sidecarMailBookJson(sidecarMailInboxRefusal(err))
		}
		return self.answer(false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			page, err := backend.listMessages(ctx, request)
			if err != nil {
				return sidecarMailInboxRefusal(err), false
			}
			answer := &sidecarMailInboxPageAnswer{
				Ok: true, Messages: page.Messages, NextCursor: page.NextCursor, Unreadable: page.Unreadable,
				Waiting: page.Waiting, WaitingMore: page.WaitingMore,
			}
			if answer.Messages == nil {
				answer.Messages = []*sidecar.MailInboxMessage{}
			}
			return answer, true
		})
	})
}

// One message (the file's comment). Marks nothing seen, so tells no listener.
func (self *SidecarMailInbox) Read(messageId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ref, err := sidecar.ParseMailMessageRef(messageId)
		if err != nil {
			return sidecarMailBookJson(sidecarMailInboxRefusal(err))
		}
		return self.answer(false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			read, err := backend.readMessage(ctx, ref)
			if err != nil {
				return sidecarMailInboxRefusal(err), false
			}
			return &sidecarMailInboxAnswer{Ok: true, Read: read, Links: sidecar.MailWebLinks(read.Text, nil)}, true
		})
	})
}

// The messages a search finds (the file's comment). Changes nothing, so tells no listener.
func (self *SidecarMailInbox) Search(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailSearchRequest{}
		if err := sidecarMailInboxDecode(requestJson, request); err != nil {
			return "", err
		}
		return self.answer(false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			result, err := backend.find(ctx, &sidecar.MailFindArgs{
				Text: request.Text, Spam: request.Spam, Trash: request.Trash, Older: request.Older, Limit: request.Limit,
			})
			if err != nil {
				return sidecarMailInboxRefusal(err), false
			}
			return &sidecarMailInboxSearchAnswer{
				Ok: true, Hits: append([]*sidecar.MailFindHit{}, result.Hits...), Limited: result.Limited, LeftOut: result.LeftOut, Kept: result.Kept,
			}, true
		})
	})
}

// The person's sends and what became of each (the file's comment). Changes nothing, so tells no listener.
func (self *SidecarMailInbox) Sends(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailSendsRequest{}
		if err := sidecarMailInboxDecode(requestJson, request); err != nil {
			return "", err
		}
		if _, err := request.parse(); err != nil {
			return sidecarMailBookJson(sidecarMailInboxRefusal(err))
		}
		return self.answer(false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			page, err := backend.listSends(ctx, request)
			if err != nil {
				return sidecarMailInboxRefusal(err), false
			}
			answer := &sidecarMailInboxSendsAnswer{
				Ok: true, Sends: []*sidecarMailInboxSend{}, NextCursor: page.NextCursor, More: page.More, Untold: page.Untold, Unreadable: page.Unreadable,
			}
			now := time.Now()
			for _, send := range page.Sends {
				domains := sidecarSendResultDomainsOf(&sidecar.SmtpSendResult{Domains: send.Domains}, now).getAll()
				answer.Sends = append(answer.Sends, &sidecarMailInboxSend{
					SendId: send.SendId, State: send.State, TimeMillis: send.TimeMillis, Message: send.Message,
					Domains: append([]*SidecarSendDomain{}, domains...),
				})
			}
			return answer, true
		})
	})
}

// Flag's request: the messages by their ids, and what changes of each.
type sidecarMailInboxFlagRequest struct {
	Ids []string `json:"ids"`
	sidecar.MailInboxFlags
}

// Each change given on every message named (the file's comment).
func (self *SidecarMailInbox) Flag(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailInboxFlagRequest{}
		if err := sidecarMailInboxDecode(requestJson, request); err != nil {
			return "", err
		}
		refs, err := sidecarMailRefsOf(request.Ids)
		if err != nil {
			return sidecarMailBookJson(sidecarMailInboxRefusal(err))
		}
		if len(refs) == 0 {
			return sidecarMailBookJson(&sidecarMailInboxAnswer{Code: sidecarMailCodeInvalid, Message: "name each message by its id, as a list names it"})
		}
		flags := request.MailInboxFlags
		return self.answer(true, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			result, err := backend.setFlags(ctx, refs, &flags)
			if err != nil {
				return sidecarMailInboxRefusal(err), false
			}
			return &sidecarMailInboxAnswer{Ok: true, Taught: result.Taught, TeachFailed: result.TeachFailed}, true
		})
	})
}

// Mail's status (the file's comment). Changes nothing, so tells no listener.
func (self *SidecarMailInbox) Status() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.answer(false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			status, err := backend.status(ctx)
			if err != nil {
				return sidecarMailInboxRefusal(err), false
			}
			return &sidecarMailInboxAnswer{Ok: true, Status: status}, true
		})
	})
}
