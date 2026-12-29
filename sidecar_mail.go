//go:build !ios_extension && (!js || sidecar_page)

// SidecarMail (§18.5, §15.9's app seams, D-SDK-2, D-SDK-31, R-SDK-1; SDK-M8-04): an app's calls on its network's
// mail, each a thin mapping onto the core's MailClient on the local backend, or onto ur daemon's control methods on
// the remote one. Nothing here adds mail logic: aliases, coverage, burners, vault entries and one-time codes are the
// core's, and every check it makes stands behind each call.
//
//	aliases    GetAliases: every address record a reader honors (MailClient.Aliases; the daemon's id.ls)
//	send       Send: §14's outbox unless this host proves (§15.10). On the remote backend, ur daemon's mail.send (§5.8,
//	           owner decision 288), sent unconfirmed: the daemon's gate holds a send naming an outside recipient for an
//	           I-8 approval as it holds a submission (§15.10 step 1), which answers approval_pending:<id> with nothing
//	           sent, and the same draft sent again once a person approved goes; mail to the network's own addresses
//	           goes at once. Both backends return the id of a send accepted for at least one recipient or
//	           recovered from the approval ledger. Its outcomes, check and mail_send event are sidecar_mail_send.go's
//	receiver   the receiver hosting API: the "mail" component, MailClient attached to the core's generations, runs this
//	           device's receiver where policy grants it the listen, only while the sidecar role runs, which on an app
//	           host is while the app is open (§18.4's Listen row; owner decision 197). SetReceiverEnabled is the
//	           indexer designation, not the listen: on the remote backend it files the daemon's IndexerSet for mail at
//	           the member scope (indexer.designate) and retires it (indexer.retire_scope), as a person's confirmed act
//	           (§15.6, §7.9; D-CORE-13); on the local backend it answers MAIL_REFUSED, since an app host receives only
//	           while open and is never an indexer (owner decision 197)
//	coverage   GetReceiverCoverage: indexer, foreground-only or none (§18.5's Coverage), the core's
//	           MailClient.ReceiverCoverage (MAIL-M8-03), on the remote backend the daemon's mail.coverage. Where a
//	           backend cannot tell, it answers foreground-only, which claims no indexer and carries the copy a person
//	           needs while reliable delivery is not shown
//	burners    sidecar_mail_burner.go: CreateBurner, Burn and GetOneTimeCodes
//	vault      sidecar_mail_vault.go: GetVaultEntries and GetUsedAt
//	groups     sidecar_mail_groups.go: the address, group and people calls the book makes
//	book       sidecar_mail_book.go: Book(), Burner's view controller over all of these, its state as JSON, a listener
//	           and the screens' actions, including the member's private inbox preferences
//	read       sidecar_mail_read.go: the backends' mail reads, the core's MailClient inbox calls or ur daemon's mail.list,
//	           mail.read, mail.unread, mail.flags and mail.status; and MarkSeen, the seen flag a person sets, as the
//	           summary card's "Mark these read" does (MAILCAL-M13-10)
//	inbox      sidecar_mail_inbox.go: Inbox(), Burner's view controller for the mail itself: the unread counts, the
//	           lists of All inboxes, one inbox, a category and spam, a message, the flags, Not spam among them, and
//	           mail's status
//	place      sidecar_mail_place.go: GetMailPlace, where the network's mail lives for this device on Community with no
//	           store indexer (D-SDK-41), and the codes every call answers there: MAIL_ON_RECEIVER on a device not
//	           paired with the receiver, EVS_HOLDER_OFFLINE while the paired receiver is away
//
// The member scope (reading): §15.6 files the designation "in a personal network or a member scope". A member
// scope covers this member's mail in a Team, and in a personal network, whose one member is the owner, it covers
// every mailbox while needing only the member's consented device, which a paired daemon is; a network scope would
// need an Owner's or Admin's device in a Team. So the remote backend always designates the member scope.
//
// Every call answers once, on a Go thread, through its callback, or for the synchronous GetAliases and
// GetReceiverCoverage within ReadTimeout on the caller's: Ok when it did what it asked, else a refusal whose Code is
// one of the file's codes and whose Message is for a person. An outward action the core's gate holds comes back
// approval_pending:<id> (sidecarResultOf). A panic in the core reaches the callback as its error, never the app.
//
// Addresses, labels and sites are the person's own and go only between the app and its core or daemon: nothing here
// logs one (I-13), and no credential crosses (I-7). Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// What an app's mail calls are held to.
type sidecarMailSettings struct {
	// The bound of one call that answers through a callback: 30 s, a confirmed designation's signing and filing
	// included.
	CallTimeout time.Duration
	// The person's time for a presence check, beside CallTimeout, in an act that signs a statement and may stop for one:
	// 2 min, past the 60 s ur daemon's own prompt waits and what it signs and sends after it.
	PresenceTimeout time.Duration
	// The bound of GetAliases and GetReceiverCoverage, which answer on the caller's thread: 10 s.
	ReadTimeout time.Duration
	// How often the book, while a listener is held, reads its state to tell a change another device made
	// (sidecar_mail_book.go): 30 s, a Burner screen's patience for another device's edit, each read a mailcfg sync
	// and a vault list. Non-positive tells only the changes the book's own actions make.
	BookRefreshInterval time.Duration
	// How often the inbox, while a listener is held, reads its unread counts to tell a change it heard no hint of
	// (sidecar_mail_inbox.go): another device's flags or ingest, or on the remote backend, which hears none, the
	// daemon's new mail. 30 s, the book's patience, each read a scan of the core's bounded count. Non-positive tells
	// only the inbox's own actions and the local core's hints.
	InboxRefreshInterval time.Duration
	// The bound of the inbox's Wake, an app's vendor wake of class evs (sidecar_mail_remote_wake.go): its ask of the
	// paired receiver and the state's read after it, within the window an OS gives a background push: 25 s, as
	// Support().Wake's.
	WakeTimeout time.Duration
	// The longest one file of a message takes to be read and written (sidecar_mail_file.go): 12 min, a little more than
	// the core and its daemon give it.
	FileTimeout time.Duration
	// The longest one message with files takes to go: 21 min, a little more than its daemon gives it.
	SendFilesTimeout time.Duration
}

// The defaults, a fresh value each call.
func defaultSidecarMailSettings() *sidecarMailSettings {
	return &sidecarMailSettings{
		CallTimeout:          30 * time.Second,
		PresenceTimeout:      2 * time.Minute,
		ReadTimeout:          10 * time.Second,
		BookRefreshInterval:  30 * time.Second,
		InboxRefreshInterval: 30 * time.Second,
		WakeTimeout:          25 * time.Second,
		FileTimeout:          12 * time.Minute,
		SendFilesTimeout:     21 * time.Minute,
	}
}

// The refusal codes of SidecarMail's results (the file's comment). A format value: apps read them.
const (
	// The Sidecar closed, the call's context ended, no daemon answered, this host's core or daemon has no such call
	// yet, or this device waits for the mail's keys.
	sidecarMailCodeUnavailable = "MAIL_UNAVAILABLE"
	// The daemon was busy before it started anything: nothing was sent or made, and the same again may work.
	sidecarMailCodeBusy = "MAIL_BUSY"
	// The core or the daemon refused the call, or the local backend's SetReceiverEnabled (owner decision 197).
	sidecarMailCodeRefused = "MAIL_REFUSED"
	// The call names nothing it can act on: no draft, site, address, entry or message, a message id, folder or cursor
	// out of shape, or a message this device's view does not hold.
	sidecarMailCodeInvalid = "MAIL_INVALID"
	// An Owner or Admin turned mail off for the whole network, so no device turns it on (sidecar_mail_switch.go).
	sidecarMailCodeTurnedOff = "MAIL_TURNED_OFF"
	// This device is not a consented device of the mailbox's owner, who alone reads vault entries (§8.5, §15.8).
	sidecarMailCodeNotConsented = "MAIL_NOT_CONSENTED"
	// This device's member has no mailbox, or the network has no mailcfg: mail is not enabled.
	sidecarMailCodeNoMailbox = "MAIL_NO_MAILBOX"
	// The address is another's already, a burner's use made and burned its burner since, or a category's address was
	// rotated already, so only its current one rotates (§15.9's Rotation).
	sidecarMailCodeTaken = "MAIL_TAKEN"
	// A send that no longer waits is not taken back: it went, it ended, or a computer is sending it.
	sidecarMailCodeNotWaiting = "MAIL_NOT_WAITING"
	// The selected group no longer stands at the address.
	sidecarMailCodeGroupChanged = "group_changed"
	// a file of the message is not on this device as it was attached
	sidecarMailCodeFiles = SidecarMailErrorFiles
)

// GetReceiverCoverage's values (§18.5's Coverage). A format value: apps read them.
const (
	// An IndexerSet designates a mail indexer for this user's mail (§7.9, §15.6).
	SidecarReceiverCoverageIndexer = "indexer"
	// Receivers, but no mail indexer: "A phone alone cannot reliably receive mail: an indexer, an always-on device (a
	// desktop ur daemon, a NAS or VPS), is needed; time-sensitive codes may not arrive" (owner decisions 12, 197).
	SidecarReceiverCoverageForegroundOnly = "foreground-only"
	// No receiver; CreateBurner shows foreground-only's copy (§15.9).
	SidecarReceiverCoverageNone = "none"
)

// The control methods the remote backend calls, as their owners named them (cli's ur id, ur indexer and
// daemon_mail.go; the burner, vault and group ones in their files). The js leg links none of this file.
const (
	sidecarControlMethodIdList           = "id.ls"
	sidecarControlMethodInboxSettings    = "mail.inbox_settings"
	sidecarControlMethodInboxSettingsSet = "mail.inbox_settings.set"
	sidecarControlMethodIndexerDesignate = "indexer.designate"
	sidecarControlMethodIndexerRetire    = "indexer.retire_scope"
	sidecarControlMethodMailCoverage     = "mail.coverage"
)

var (
	// The Sidecar closed, or the call's context ended, before an answer.
	errSidecarMailUnavailable = errors.New("mail is unavailable: the sidecar closed or the call was cancelled")
	// An app host receives only while it is open and is never an indexer (owner decision 197).
	errSidecarMailReceiverLocal = errors.New("an app receives mail only while it is open, so it is never a mail indexer: designate an always-on device, a desktop ur daemon, a NAS or VPS")
)

// A call this host's core or daemon does not have yet: what it waits on, for a person and the report.
type sidecarMailNotLandedError struct {
	call string
}

func (self *sidecarMailNotLandedError) Error() string {
	return fmt.Sprintf("this sidecar cannot %s yet", self.call)
}

// The error for a call that waits on what call names.
func errSidecarMailNotLanded(call string) error {
	return &sidecarMailNotLandedError{call: call}
}

// One address as GetAliases lists it. json in the C ABI and js.
type SidecarAlias struct {
	// The address as mailcfg spells it.
	Address string `json:"address"`
	// admin, id, group, agent, burner or bounce (§15.8's forms).
	Kind string `json:"kind"`
	// Whether a receiver takes its mail: a record a reader honors whose creator policy still grants the listen, and
	// for a burner a live label (§15.9).
	Known bool `json:"known,omitempty"`
}

// A network's addresses.
type SidecarAliasList struct {
	exportedList[*SidecarAlias]
}

// An empty list.
func NewSidecarAliasList() *SidecarAliasList {
	return &SidecarAliasList{
		exportedList: *newExportedList[*SidecarAlias](),
	}
}

// A message an app composes, for Send (§15.10). json in the C ABI and js. Its fields are a reading: §18.5 names the
// type and not its fields, and these are what §15.10's submission takes; attachments come with MAIL-M9-01.
type SidecarDraft struct {
	// One of the network's addresses that policy grants this member's send (§15.10 step 1).
	From string `json:"from"`
	// The recipients, each an RFC 5321 address; at least one among them.
	To  *StringList `json:"to,omitempty"`
	Cc  *StringList `json:"cc,omitempty"`
	Bcc *StringList `json:"bcc,omitempty"`
	// The subject and the plain-text body, UTF-8.
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body,omitempty"`
	// For an answer: the Message-ID it answers and the ids of the thread before that one, oldest first and at most 20,
	// each without its brackets, so mail programs keep the thread together. "" and none for a new message.
	InReplyTo  string      `json:"in_reply_to,omitempty"`
	References *StringList `json:"references,omitempty"`
	// The subject of the message it answers, on one line, for the person who is asked before it goes; "" where it isn't
	// known, and for a new message. It is no part of the message.
	ReplySubject string `json:"reply_subject,omitempty"`

	// The person's "Send again" for a message that wasn't sent because it was sent
	// before: the time they were told (SidecarResult.Value, ms since the epoch), 0
	// otherwise (sidecar.MailSendArgs.AgainMillis).
	AgainMillis int64 `json:"again_ms,omitempty"`

	// From is a category's address: only an answer the person writes on the compose
	// screen has it (sidecar.MailSendArgs.Category)
	category bool
	// the draft its files were attached to, and they (sidecar_mail_attach.go)
	key   string
	files []*sidecar.MailDraftFile
}

// The id of the draft that has the message's files, zero for one without files.
func (self *SidecarDraft) filesId() sidecar.Id {
	if len(self.files) == 0 {
		return sidecar.Id{}
	}
	// one that does not parse is zero, and the core refuses files of no draft
	id, _ := sidecar.ParseId(self.key)
	return id
}

// The recipients of draft, To then Cc then Bcc.
func (self *SidecarDraft) recipients() []string {
	recipients := []string{}
	for _, list := range []*StringList{self.To, self.Cc, self.Bcc} {
		if list != nil {
			recipients = append(recipients, list.getAll()...)
		}
	}
	return recipients
}

// What SidecarMail asks of its backend: the core's MailClient (sidecarMailCoreBackend), ur daemon's control methods
// (sidecarMailRemoteBackend), or a test's. Each answers alike on both, the remote one through the daemon's methods
// that call the same MailClient calls.
type sidecarMailBackend interface {
	aliases(ctx context.Context) ([]*SidecarAlias, error)
	// Queues draft, answering its send_id.
	send(ctx context.Context, draft *SidecarDraft) (string, error)
	setReceiverEnabled(ctx context.Context, enabled bool) error
	// One of the SidecarReceiverCoverage values.
	receiverCoverage(ctx context.Context) (string, error)
	// sidecar_mail_burner.go's calls: a burner made, burned, paused or resumed, this member's burners, and the
	// one-time codes.
	createBurner(ctx context.Context, site string) (*sidecarMailBurnerCreated, error)
	burn(ctx context.Context, address string) error
	pauseBurner(ctx context.Context, address string, paused bool) error
	burners(ctx context.Context) ([]*sidecarMailBurnerInfo, error)
	oneTimeCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error)
	// The ones that arrived by mail, none that a login makes.
	mailedCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error)
	// sidecar_mail_vault.go's calls, each the owner's consented devices' alone.
	vaultEntries(ctx context.Context) ([]*SidecarVaultEntry, error)
	vaultEntry(ctx context.Context, entryId sidecar.Id) (*SidecarVaultEntry, error)
	updateVaultEntry(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (*SidecarVaultEntry, error)
	deleteVaultEntry(ctx context.Context, entryId sidecar.Id) error
	usedAt(ctx context.Context, entryId sidecar.Id) ([]*SidecarUsedAt, error)
	// sidecar_mail_groups.go's calls: an id made or removed, a group made, its members added and removed, the groups,
	// and the network's people. A zero expected repo selects the existing address-only call.
	createAlias(ctx context.Context, localPart string) (*SidecarAlias, error)
	deleteAddress(ctx context.Context, localPart string, expectedRepoId sidecar.Id) error
	createGroup(ctx context.Context, localPart string, displayName string, private bool) (sidecar.Id, error)
	addGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error
	removeGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error
	groups(ctx context.Context) ([]*sidecarMailGroup, error)
	people(ctx context.Context) ([]*sidecarMailPerson, error)
	// sidecar_mail_send.go's calls: the core's check of the message Send would make of draft, and the outcomes of
	// the send a send_id names, each per recipient domain.
	checkSend(ctx context.Context, draft *SidecarDraft) (*sidecar.SmtpSendCheck, error)
	sendResult(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error)
}

// A backend that rotates a category's address (§15.9's Rotation; sidecar_mail_burner.go): both of this sdk's do, and a
// test's that does not answers the book's RotateAddress as not landed.
type sidecarMailRotateBackend interface {
	rotateBurner(ctx context.Context, address string, stopNow bool) (*sidecarMailBurnerRotated, error)
}

// The book's private inbox preferences on backends that provide them.
type sidecarMailInboxSettingsBackend interface {
	inboxSettings(ctx context.Context) (map[string]*sidecar.MailInboxPreference, error)
	setInboxSettings(ctx context.Context, update *sidecar.MailInboxPreferenceUpdate) error
}

// One network's mail for an app. Safe for concurrent use.
type SidecarMail struct {
	// Held under stateLock for this network only.
	recordsVersion        int64
	recordsPreview        string
	recordsPreviewVersion int64
	ctx                   context.Context
	cancel                context.CancelFunc
	backend               sidecarMailBackend
	settings              *sidecarMailSettings

	stateLock sync.Mutex
	// The latest version of the owner's block cards and history on this handle.
	blockVersion int64
	// Burner's view controller, made at Book()'s first call (sidecar_mail_book.go)
	book *SidecarMailBook
	// Burner's inbox, made at Inbox()'s first call (sidecar_mail_inbox.go)
	inbox *SidecarMailInbox
}

// A SidecarMail on backend until ctx ends or close.
func newSidecarMail(ctx context.Context, backend sidecarMailBackend, settings *sidecarMailSettings) *SidecarMail {
	// whoever calls it waits for the answer at this app
	cancelCtx, cancel := context.WithCancel(sidecar.WithHolderWait(ctx))
	return &SidecarMail{
		ctx:      cancelCtx,
		cancel:   cancel,
		backend:  backend,
		settings: settings,
	}
}

// Ends every call in flight, which answers MAIL_UNAVAILABLE, and the book's refresh. Safe to call again.
func (self *SidecarMail) close() {
	self.cancel()
}

// Runs call on a goroutine of its own within CallTimeout and answers callback once with what it answers, or with
// call's panic as the error.
func sidecarMailAnswer[T any](self *SidecarMail, call func(ctx context.Context) T, callback connect.ApiCallback[T]) {
	sidecarMailAnswerWithin(self, self.settings.CallTimeout, call, callback)
}

// The time of an act that signs signatures statements, each of which may stop for the person's presence check.
func (self *SidecarMail) signTimeout(signatures int) time.Duration {
	return time.Duration(max(1, signatures)) * (self.settings.CallTimeout + self.settings.PresenceTimeout)
}

// sidecarMailAnswer within timeout of the call's own work (sidecar_config_save.go).
func sidecarMailAnswerWithin[T any](self *SidecarMail, timeout time.Duration, call func(ctx context.Context) T, callback connect.ApiCallback[T]) {
	go func() {
		result, err := traceWithReturnError(func() (T, error) {
			ctx, cancel := sidecar.WithRequestTimeout(self.ctx, nil, timeout)
			defer cancel()
			return call(ctx), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// Whether err leaves it open that what was asked for was done: it was asked, and no answer came.
func sidecarMailMayBeDone(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, errSidecarMailReadEmpty) || errors.Is(err, errSidecarRemoteClosed) ||
		errors.Is(err, sidecar.ErrMailSendUncertain) || errors.Is(err, sidecar.ErrMailConfigUncertain) ||
		errors.As(err, &refusal) && refusal.Code == sidecarControlCodeTimeout
}

// The error of a part that a view reads, with the reason where the person's storage is moving (sidecarViewCall): a part
// that fails fails no read, which is what the view's own call would have told of.
func sidecarMailPartError(ctx context.Context, err error) error {
	_, told := sidecarViewCall(ctx, func(context.Context) (struct{}, error) { return struct{}{}, err })
	return told
}

// Nothing was sent now: this same message was sent at this time. SidecarDraft's
// AgainMillis sends it once more.
const SidecarMailErrorSentBefore = "MAIL_SENT_BEFORE"

type sidecarMailSentBeforeError struct {
	at time.Time
}

func (self *sidecarMailSentBeforeError) Error() string {
	return "not sent: this same message was sent on " + self.at.UTC().Format(time.RFC3339)
}

// The code of err (the file's comment): "" for none. That the logins or their storage can't be used now
// (sidecarVaultWaiting) comes before a code that says no more than that it failed, except where it may have been done.
func sidecarMailCodeOf(err error) string {
	var notLanded *sidecarMailNotLandedError
	var refusal *sidecarControlError
	var before *sidecarMailSentBeforeError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &before):
		return SidecarMailErrorSentBefore
	case errors.Is(err, sidecar.ErrMailBlockFull):
		return "MAIL_BLOCK_FULL"
	case errors.Is(err, sidecar.ErrMailBlockChoice), errors.Is(err, sidecar.ErrMailListRuleInvalid):
		return sidecarMailCodeInvalid
	case errors.Is(err, sidecar.ErrMailTurnedOff):
		return sidecarMailCodeTurnedOff
	case errors.Is(err, sidecar.ErrMailListRuleChanged):
		return sidecarMailCodeRuleChanged
	case errors.Is(err, sidecar.ErrMailListRuleNotHere):
		return sidecarMailCodeRuleNotHere
	case errors.Is(err, sidecar.ErrMailListRuleBusy):
		return sidecarMailCodeBusy
	case errors.Is(err, sidecar.ErrMemberTeamScopeBusy):
		return sidecarMailCodeBusy
	case errors.Is(err, sidecar.ErrMailConfigGroupChanged):
		return sidecarMailCodeGroupChanged
	case errors.Is(err, sidecar.ErrMailDraftFileAbsent), errors.Is(err, sidecar.ErrMailDraftFilesTooLarge):
		return sidecarMailCodeFiles
	case errors.Is(err, sidecar.ErrMailForwardAddressRefused):
		return SidecarMailErrorForwardAddress
	case errors.Is(err, sidecar.ErrMailForwardCodeWrong):
		return SidecarMailErrorForwardCode
	case errors.Is(err, sidecar.ErrMailForwardNoCode):
		return SidecarMailErrorForwardNoCode
	case errors.Is(err, sidecar.ErrMailForwardBurnerRefused):
		return SidecarMailErrorForwardSource
	case errors.Is(err, sidecar.ErrMailForwardNotSent):
		return SidecarMailErrorForwardNotSent
	case errors.Is(err, sidecar.ErrMailForwardNone):
		return sidecarMailCodeInvalid
	case errors.Is(err, sidecar.ErrMailReceiverChoice):
		return SidecarMailErrorReceiveHere
	case errors.Is(err, sidecar.ErrSmtpTlsAllowanceFull):
		return SidecarMailErrorAllowedFull
	case errors.Is(err, sidecar.ErrMailOnReceiver):
		// the mail is on a receiver this device is not paired with (sidecar_mail_place.go)
		return sidecarMailCodeOnReceiver
	case !sidecarMailMayBeDone(err) && sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case errors.Is(err, sidecar.ErrEvsHolderOffline):
		// the paired receiver is away: an act, or a read this device did not keep, never queued
		return sidecarMailCodeHolderOffline
	case errors.Is(err, errSidecarMailUnavailable), errors.Is(err, sidecar.ErrSidecarClosed),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, errSidecarRemoteOffline), errors.Is(err, errSidecarRemoteClosed),
		errors.Is(err, sidecar.ErrMailUnbound), errors.Is(err, sidecar.ErrMailSendUnavailable),
		// the repo's key is not here yet: a device just admitted waits for another of its person's to send it
		errors.Is(err, sidecar.ErrGkmUnavailable),
		errors.Is(err, sidecar.ErrApprovalNoLookup), errors.As(err, &notLanded), errors.Is(err, errSidecarMailReadEmpty):
		return sidecarMailCodeUnavailable
	case errors.Is(err, errSidecarMailReceiverLocal):
		return sidecarMailCodeRefused
	case errors.Is(err, sidecar.ErrMailVaultNotConsented), errors.Is(err, sidecar.ErrMailInboxPreferenceNotConsented):
		return sidecarMailCodeNotConsented
	case errors.Is(err, sidecar.ErrMailNoMailbox), errors.Is(err, sidecar.ErrMailNoConfig):
		return sidecarMailCodeNoMailbox
	case errors.Is(err, sidecar.ErrMailConfigAddressTaken), errors.Is(err, sidecar.ErrMailConfigBurned),
		errors.Is(err, sidecar.ErrMailConfigRotated):
		return sidecarMailCodeTaken
	case errors.Is(err, sidecar.ErrMailSendNotWaiting):
		return sidecarMailCodeNotWaiting
	case errors.Is(err, sidecar.ErrMailClientInvalid), errors.Is(err, sidecar.ErrMailVaultEntryInvalid),
		errors.Is(err, sidecar.ErrMailVaultEntryAbsent), errors.Is(err, sidecar.ErrMailVaultEntryDeleted),
		errors.Is(err, sidecar.ErrMailSendInvalid), errors.Is(err, sidecar.ErrMailSendUnknown),
		errors.Is(err, sidecar.ErrMailBurnerInvalid), errors.Is(err, sidecar.ErrMailConfigInvalid),
		errors.Is(err, sidecar.ErrMailConfigAddressAbsent), errors.Is(err, sidecar.ErrMailLocalPartInvalid),
		errors.Is(err, sidecar.ErrMailLocalPartReserved), errors.Is(err, sidecar.ErrMailReposInvalid),
		errors.Is(err, sidecar.ErrMailReposAbsent), errors.Is(err, sidecar.ErrMailViewEntryAbsent),
		errors.Is(err, sidecar.ErrMailViewArgsInvalid), errors.Is(err, sidecar.ErrMailFlagChangeInvalid),
		errors.Is(err, sidecar.ErrSmtpTlsRequest), errors.Is(err, sidecar.ErrSmtpTlsAllowanceEnded):
		return sidecarMailCodeInvalid
	case errors.Is(err, sidecar.ErrMailConfigNoGrant):
		return SidecarMailErrorNotAllowed
	case errors.Is(err, sidecar.ErrMailBegunElsewhere):
		// ahead of ErrMailConfigUnseated, which it comes with
		return SidecarMailErrorBegunElsewhere
	case errors.Is(err, sidecar.ErrMailNotUnfinished):
		return SidecarMailErrorRecordsChanged
	case errors.Is(err, sidecar.ErrMailConfigNotSynced), errors.Is(err, sidecar.ErrMailConfigUnseated),
		errors.Is(err, sidecar.ErrMailConfigNoZone), errors.Is(err, sidecar.ErrMailConfigNoGate),
		errors.Is(err, sidecar.ErrMailReposNoState):
		return sidecarMailCodeUnavailable
	case errors.As(err, &refusal):
		return sidecarMailRemoteCodeOf(refusal)
	}
	return sidecarMailCodeRefused
}

// The code of a daemon's refusal, which carries its handler's text and the daemon's own codes: a method the daemon
// does not have, a call with no network to act on (FAILED_PRECONDITION) and one past its time are unavailable; a
// handler's failure reads by the root's mail error its text names, the daemon writing the error's text and the sdk
// holding the same values; anything else is refused. A refusal's text goes nowhere but its Message.
func sidecarMailRemoteCodeOf(refusal *sidecarControlError) string {
	switch refusal.Code {
	case sidecarControlCodeMethodNotFound, sidecarControlCodeFailedPrecondition, sidecarControlCodeTimeout:
		return sidecarMailCodeUnavailable
	}
	// the daemon's remote mail refusals carry their two codes in their text, as the core's errors spell them
	switch {
	case strings.Contains(refusal.Message, sidecar.MailOnReceiverCode), strings.Contains(refusal.Message, sidecar.ErrMailOnReceiver.Error()):
		return sidecarMailCodeOnReceiver
	case strings.Contains(refusal.Message, sidecar.EvsHolderOfflineCode), strings.Contains(refusal.Message, sidecar.ErrEvsHolderOffline.Error()):
		return sidecarMailCodeHolderOffline
	}
	for _, named := range []struct {
		err  error
		code string
	}{
		{sidecar.ErrMailForwardAddressRefused, SidecarMailErrorForwardAddress},
		{sidecar.ErrMailForwardCodeWrong, SidecarMailErrorForwardCode},
		{sidecar.ErrMailForwardNoCode, SidecarMailErrorForwardNoCode},
		{sidecar.ErrMailForwardBurnerRefused, SidecarMailErrorForwardSource},
		{sidecar.ErrMailForwardNotSent, SidecarMailErrorForwardNotSent},
		{sidecar.ErrMailForwardNone, sidecarMailCodeInvalid},
		{sidecar.ErrMailReceiverChoice, SidecarMailErrorReceiveHere},
		{sidecar.ErrSmtpTlsAllowanceFull, SidecarMailErrorAllowedFull},
		{sidecar.ErrMailConfigGroupChanged, sidecarMailCodeGroupChanged},
		{sidecar.ErrMailTurnedOff, sidecarMailCodeTurnedOff},
		{sidecar.ErrMailDraftFileAbsent, sidecarMailCodeFiles},
		{sidecar.ErrMailDraftFilesTooLarge, sidecarMailCodeFiles},
		{sidecar.ErrMemberTeamScopeBusy, sidecarMailCodeBusy},
		{sidecar.ErrMailSendUnavailable, sidecarMailCodeUnavailable},
		{sidecar.ErrMailUnbound, sidecarMailCodeUnavailable},
		{sidecar.ErrGkmUnavailable, sidecarMailCodeUnavailable},
		{sidecar.ErrApprovalNoLookup, sidecarMailCodeUnavailable},
		{sidecar.ErrMailConfigNoGrant, SidecarMailErrorNotAllowed},
		// ahead of ErrMailConfigUnseated, which it comes with
		{sidecar.ErrMailBegunElsewhere, SidecarMailErrorBegunElsewhere},
		{sidecar.ErrMailNotUnfinished, SidecarMailErrorRecordsChanged},
		{sidecar.ErrMailConfigNotSynced, sidecarMailCodeUnavailable},
		{sidecar.ErrMailConfigUnseated, sidecarMailCodeUnavailable},
		{sidecar.ErrMailConfigNoZone, sidecarMailCodeUnavailable},
		{sidecar.ErrMailConfigNoGate, sidecarMailCodeUnavailable},
		{sidecar.ErrMailReposNoState, sidecarMailCodeUnavailable},
		{sidecar.ErrMailVaultNotConsented, sidecarMailCodeNotConsented},
		{sidecar.ErrMailInboxPreferenceNotConsented, sidecarMailCodeNotConsented},
		{sidecar.ErrMailNoMailbox, sidecarMailCodeNoMailbox},
		{sidecar.ErrMailNoConfig, sidecarMailCodeNoMailbox},
		{sidecar.ErrMailConfigAddressTaken, sidecarMailCodeTaken},
		{sidecar.ErrMailConfigBurned, sidecarMailCodeTaken},
		{sidecar.ErrMailConfigRotated, sidecarMailCodeTaken},
		{sidecar.ErrMailBlockFull, "MAIL_BLOCK_FULL"},
		{sidecar.ErrMailBlockChoice, sidecarMailCodeInvalid},
		{sidecar.ErrMailListRuleInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailListRuleChanged, sidecarMailCodeRuleChanged},
		{sidecar.ErrMailListRuleNotHere, sidecarMailCodeRuleNotHere},
		{sidecar.ErrMailListRuleBusy, sidecarMailCodeBusy},
		{sidecar.ErrMailSendUnknown, sidecarMailCodeInvalid},
		{sidecar.ErrMailSendNotWaiting, sidecarMailCodeNotWaiting},
		{sidecar.ErrMailSendInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailClientInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailVaultEntryInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailVaultEntryAbsent, sidecarMailCodeInvalid},
		{sidecar.ErrMailVaultEntryDeleted, sidecarMailCodeInvalid},
		{sidecar.ErrMailBurnerInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailConfigInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailConfigAddressAbsent, sidecarMailCodeInvalid},
		{sidecar.ErrMailLocalPartInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailLocalPartReserved, sidecarMailCodeInvalid},
		{sidecar.ErrMailReposInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailReposAbsent, sidecarMailCodeInvalid},
		{sidecar.ErrMailViewEntryAbsent, sidecarMailCodeInvalid},
		{sidecar.ErrMailViewArgsInvalid, sidecarMailCodeInvalid},
		{sidecar.ErrMailFlagChangeInvalid, sidecarMailCodeInvalid},
	} {
		if strings.Contains(refusal.Message, named.err.Error()) {
			return named.code
		}
	}
	return sidecarMailCodeRefused
}

// A SidecarResult for a call that answered value or err: sidecarResultOf's, its approval_pending:<id> included, with
// the file's code for a refusal that has none.
func sidecarMailResultOf(value string, err error) *SidecarResult {
	result := sidecarResultOf(value, err)
	var before *sidecarMailSentBeforeError
	if errors.As(err, &before) {
		result.Value = strconv.FormatInt(before.at.UnixMilli(), 10)
	}
	if err != nil && result.Code == "" && !strings.HasPrefix(result.Value, sidecarApprovalPendingPrefix) {
		result.Code = sidecarMailCodeOf(err)
	}
	return result
}

// A refusal of a call whose arguments name nothing it can act on.
func sidecarMailInvalid(message string) *SidecarResult {
	return &SidecarResult{Code: sidecarMailCodeInvalid, Message: message}
}

// The call's context ended or the SidecarMail closed.
func (self *SidecarMail) callErr() error {
	if self.ctx.Err() != nil {
		return errSidecarMailUnavailable
	}
	return nil
}

// Every address record a reader honors (§15.8; `ur id ls`), each Known only while policy grants its creator the
// listen, read within ReadTimeout on the caller's thread. An empty list where none could be read.
func (self *SidecarMail) GetAliases() *SidecarAliasList {
	list, err := traceWithReturn(func() *SidecarAliasList {
		list := NewSidecarAliasList()
		if self.callErr() != nil {
			return list
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.ReadTimeout)
		defer cancel()
		aliases, err := self.backend.aliases(ctx)
		if err != nil {
			return list
		}
		for _, alias := range aliases {
			list.Add(alias)
		}
		return list
	})
	if err != nil {
		return NewSidecarAliasList()
	}
	return list
}

// Sends draft (§15.10): same-network recipients by deposit, internet ones through §14's outbox unless this host
// proves, the result naming its send_id, whose outcomes per recipient domain GetSendResult reads and mail_send
// announces as each changes, from the outbox too (sidecar_mail_send.go). An outward action, so a recipient no grant
// covers comes back approval_pending:<id>.
func (self *SidecarMail) Send(draft *SidecarDraft, callback SidecarResultCallback) {
	trace(func() {
		// the draft's lists are the caller's to reuse once Send returns
		draftCopy := sidecarMailCopyDraft(draft)
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			if err := self.callErr(); err != nil {
				return sidecarMailResultOf("", err)
			}
			if draftCopy == nil || len(draftCopy.recipients()) == 0 || draftCopy.From == "" {
				return sidecarMailInvalid("a message needs a From address and at least one recipient")
			}
			sendId, err := self.backend.send(ctx, draftCopy)
			return sidecarMailResultOf(sendId, err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// A copy of list, nil for nil.
func sidecarMailCopyList(list *StringList) *StringList {
	if list == nil {
		return nil
	}
	copied := NewStringList()
	copied.addAll(list.getAll()...)
	return copied
}

// Files (enabled) or retires this Sidecar's daemon's IndexerSet for mail (§15.6, §7.9): a remote-mode app's paired
// daemon is an always-on receiver, and a person's confirmed act in the app's UI makes it this member's mail indexer.
// The local backend answers MAIL_REFUSED, since an app host receives only while open and is never an indexer (owner
// decision 197); its receiver still listens while the app is open, where policy grants it.
func (self *SidecarMail) SetReceiverEnabled(enabled bool, callback SidecarResultCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			if err := self.callErr(); err != nil {
				return sidecarMailResultOf("", err)
			}
			return sidecarMailResultOf("", self.backend.setReceiverEnabled(ctx, enabled))
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// indexer, foreground-only or none (§18.5's Coverage, §15.9), read within ReadTimeout on the caller's thread. It says
// nothing of sending, whose limits are CheckSend's and GetSendResult's. Where the backend cannot tell, foreground-only
// (the file's comment).
func (self *SidecarMail) GetReceiverCoverage() string {
	coverage, err := traceWithReturn(func() string {
		if self.callErr() != nil {
			return SidecarReceiverCoverageForegroundOnly
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.ReadTimeout)
		defer cancel()
		coverage, err := self.backend.receiverCoverage(ctx)
		if err != nil {
			return SidecarReceiverCoverageForegroundOnly
		}
		switch coverage {
		case SidecarReceiverCoverageIndexer, SidecarReceiverCoverageForegroundOnly, SidecarReceiverCoverageNone:
			return coverage
		}
		// a value this sdk does not know claims no indexer
		return SidecarReceiverCoverageForegroundOnly
	})
	if err != nil {
		return SidecarReceiverCoverageForegroundOnly
	}
	return coverage
}

// The word ur id ls uses for a kind.
func sidecarMailAliasKind(kind protocol.MailAddressKind) string {
	switch kind {
	case protocol.MailAddressKind_MAIL_ADDRESS_ADMIN:
		return "admin"
	case protocol.MailAddressKind_MAIL_ADDRESS_ID:
		return "id"
	case protocol.MailAddressKind_MAIL_ADDRESS_GROUP:
		return "group"
	case protocol.MailAddressKind_MAIL_ADDRESS_AGENT:
		return "agent"
	case protocol.MailAddressKind_MAIL_ADDRESS_BURNER:
		return "burner"
	case protocol.MailAddressKind_MAIL_ADDRESS_BOUNCE:
		return "bounce"
	}
	return "unknown"
}

// sidecarMailBackend over the core's MailClient: each call is the MailClient call of the same name, and a nil client,
// as before the mail component attached, answers ErrMailUnbound.
type sidecarMailCoreBackend struct {
	client *sidecar.MailClient
	// whether this device may make another one the network's storage; nil: it never may, as a page
	canSetUpStore func() bool
}

// The native core's preferences for the member's own mailbox.
func (self *sidecarMailCoreBackend) inboxSettings(ctx context.Context) (map[string]*sidecar.MailInboxPreference, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.InboxSettings(ctx)
}

// The native core's authorized change to one inbox.
func (self *sidecarMailCoreBackend) setInboxSettings(ctx context.Context, update *sidecar.MailInboxPreferenceUpdate) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.SetInboxSettings(ctx, update)
}

// See sidecarMailBackend.
func (self *sidecarMailCoreBackend) aliases(ctx context.Context) ([]*SidecarAlias, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	lookups, err := self.client.Aliases(ctx)
	if err != nil {
		return nil, err
	}
	aliases := []*SidecarAlias{}
	for _, lookup := range lookups {
		aliases = append(aliases, &SidecarAlias{Address: lookup.Address, Kind: sidecarMailAliasKind(lookup.Kind), Known: lookup.Known})
	}
	return aliases, nil
}

// Submits through the same core gate as the daemon's mail.send.
func (self *sidecarMailCoreBackend) send(ctx context.Context, draft *SidecarDraft) (string, error) {
	if self.client == nil {
		return "", sidecar.ErrMailUnbound
	}
	result, err := self.client.SubmitSend(sidecarMailPersonActs(ctx), sidecarMailSendArgsOf(draft))
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", errSidecarMailSendEmpty
	}
	return sidecarMailSubmitted(result)
}

// The public send id. A recorded approval replay names the committed effect alone. A fresh
// send also names recipients, of whom at least one must have been delivered or queued.
func sidecarMailSubmitted(result *sidecar.MailSendResult) (string, error) {
	if !result.SentBefore.IsZero() {
		return "", &sidecarMailSentBeforeError{at: result.SentBefore}
	}
	if result.SendId != (sidecar.Id{}) {
		if len(result.Recipients) == 0 {
			return result.SendId.String(), nil
		}
		for _, recipient := range result.Recipients {
			if recipient != nil && (recipient.Outcome == sidecar.MailSendDelivered || recipient.Outcome == sidecar.MailSendQueued) {
				return result.SendId.String(), nil
			}
		}
	}
	for _, recipient := range result.Recipients {
		if recipient != nil && recipient.Limit != nil {
			return "", &sidecarMailKeptInside{limit: recipient.Limit}
		}
	}
	return "", errors.New("no recipient accepted the message")
}

// No recipient accepted the message, and limit is what keeps the network's mail inside.
type sidecarMailKeptInside struct {
	limit *sidecar.QuotaRefusal
}

func (self *sidecarMailKeptInside) Error() string {
	return "no recipient accepted the message: " + self.limit.LimitKey
}

// The words of the limit that err met, nil for none.
func sidecarMailLimitOf(err error) *SidecarLimitText {
	var inside *sidecarMailKeptInside
	if !errors.As(err, &inside) {
		return nil
	}
	return sidecarLimitTextOf(inside.limit, time.Now())
}

// See sidecarMailBackend: an app host is never a mail indexer (owner decision 197).
func (self *sidecarMailCoreBackend) setReceiverEnabled(ctx context.Context, enabled bool) error {
	return errSidecarMailReceiverLocal
}

// See sidecarMailBackend: MailClient.ReceiverCoverage, whose words are the sdk's.
func (self *sidecarMailCoreBackend) receiverCoverage(ctx context.Context) (string, error) {
	if self.client == nil {
		return "", sidecar.ErrMailUnbound
	}
	coverage, err := self.client.ReceiverCoverage(ctx)
	if err != nil {
		return "", err
	}
	return string(coverage), nil
}

// sidecarMailBackend over ur daemon's control methods (sidecar_backend.go): ur id's, ur indexer's and ur burner's,
// the send methods (sidecar_mail_send.go) and the Burner methods of cli's daemon_mail.go. A method the daemon does not
// have, as an older daemon's, answers errSidecarMailNotLanded naming what waits on it (sidecarMailRemoteErr).
type sidecarMailRemoteBackend struct {
	remote sidecarBackend
	// Set only on temporary backends for a Book.State snapshot or an inbox wake.
	bookSelection *sidecarMailNetworkSelection

	stateLock sync.Mutex
	// the network of the daemon's last keys_lost (sidecar_mail_secret.go)
	lostNetworkId *sidecar.Id

	heldLock sync.Mutex
	// the daemon's action that waits for each approval (sidecar_mail_completion_remote.go)
	approvalIdActions map[sidecar.Id]*sidecarMailHeldAction
}

// An action that `ur daemon` holds until its approval is answered, on the network it was started for.
type sidecarMailHeldAction struct {
	network  string
	actionId sidecar.Id
}

// Ordinary calls use the pairing's network. Snapshots and wakes pin reads to the followed network.
func (self *sidecarMailRemoteBackend) network() string {
	if self.bookSelection != nil {
		return self.bookSelection.network
	}
	if named, ok := self.remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}

// The selected network and the remote handle's current identity revision.
type sidecarMailNetworkSelection struct {
	network  string
	revision uint64
}

// Snapshots the followed network and its identity together so a reply can be checked against it.
func (self *sidecarMailRemoteBackend) networkSelection() sidecarMailNetworkSelection {
	if backend, ok := self.remote.(*sidecarRemoteBackend); ok {
		backend.stateLock.Lock()
		defer backend.stateLock.Unlock()
		if network := backend.followedWithLock(); network != nil && !backend.closed {
			return sidecarMailNetworkSelection{network: network.String(), revision: backend.identityRevision}
		}
		return sidecarMailNetworkSelection{}
	}
	if named, ok := self.remote.(interface{ network() string }); ok {
		return sidecarMailNetworkSelection{network: named.network()}
	}
	return sidecarMailNetworkSelection{}
}

// Private preferences need an explicit network, including on a fresh handle before its first status poll.
func (self *sidecarMailRemoteBackend) inboxSettingsSelection(ctx context.Context) (sidecarMailNetworkSelection, error) {
	selection := self.networkSelection()
	if self.bookSelection != nil {
		if selection != *self.bookSelection {
			return selection, errSidecarMailUnavailable
		}
		return selection, nil
	}
	if selection.network == "" {
		if err := self.remote.refresh(ctx); err != nil {
			return selection, err
		}
		selection = self.networkSelection()
	}
	if selection.network == "" {
		return selection, errSidecarMailUnavailable
	}
	return selection, nil
}

// id.ls's params and reply, as cli's ur id names them.
type sidecarControlIdParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarControlIdAddress struct {
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Known   bool   `json:"known"`
}

type sidecarControlIdListReply struct {
	Addresses []*sidecarControlIdAddress `json:"addresses"`
}

// indexer.designate's and indexer.retire_scope's params, as cli's ur indexer names them: the daemon reads them
// strictly, so nothing else rides along.
type sidecarControlIndexerParams struct {
	Scope    int32   `json:"scope"`
	Services []int32 `json:"services,omitempty"`
}

// See sidecarMailBackend.
func (self *sidecarMailRemoteBackend) aliases(ctx context.Context) ([]*SidecarAlias, error) {
	reply := &sidecarControlIdListReply{}
	if err := self.remote.call(ctx, sidecarControlMethodIdList, &sidecarControlIdParams{Network: self.network()}, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list addresses through its daemon")
	}
	aliases := []*SidecarAlias{}
	for _, address := range reply.Addresses {
		if address == nil {
			continue
		}
		aliases = append(aliases, &SidecarAlias{Address: address.Address, Kind: address.Kind, Known: address.Known})
	}
	return aliases, nil
}

// Calls on a session of its own where the backend has them, so the app's other
// calls do not wait for a file; leave closes it.
func (self *sidecarMailRemoteBackend) ownCall(ctx context.Context) (call func(ctx context.Context, method string, params any, reply any) error, leave func(), err error) {
	dialer, ok := self.remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ok {
		return func(ctx context.Context, method string, params any, reply any) error {
			return self.remote.call(ctx, method, params, false, reply)
		}, func() {}, nil
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context, method string, params any, reply any) error {
		return channel.call(ctx, method, params, false, reply)
	}, func() { channel.close() }, nil
}

// See sidecarMailBackend: ur daemon's mail.send on the pairing's network (the file's comment), sent unconfirmed: I-8's
// approval is the daemon's gate's, which no word of the app's stands in for. A send the gate holds answers
// *sidecar.ApprovalPendingError, approval_pending:<id> to the app, and one that went its send_id; a null answer, or one
// naming neither, is none. The daemon's write may wait for a key's log, so the call has a session of its own, bounded by
// its caller's CallTimeout of the daemon's own work (sidecar_config_save.go): given up while the daemon still sends, a
// message would be sent again by the person.
func (self *sidecarMailRemoteBackend) send(ctx context.Context, draft *SidecarDraft) (string, error) {
	var reply *sidecarControlMailSendReply
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailSend, sidecarControlMailDraftOf(self.network(), draft), false, &reply); err != nil {
		return "", sidecarMailRemoteErr(err, "send mail through its daemon")
	}
	switch {
	case reply == nil:
		return "", errSidecarMailSendEmpty
	case reply.ApprovalId != nil:
		return "", &sidecar.ApprovalPendingError{ApprovalId: *reply.ApprovalId}
	case reply.SendId == nil:
		return "", errSidecarMailSendEmpty
	}
	result := &sidecar.MailSendResult{SendId: *reply.SendId, SentBefore: sidecarControlSentBefore(reply.SentBeforeMillis)}
	for _, recipient := range reply.Recipients {
		if recipient == nil {
			result.Recipients = append(result.Recipients, nil)
			continue
		}
		result.Recipients = append(result.Recipients, &sidecar.MailSendRecipient{Outcome: sidecar.MailSendOutcome(recipient.Outcome), Limit: recipient.Limit})
	}
	return sidecarMailSubmitted(result)
}

// See sidecarMailBackend: the daemon's IndexerSet for mail at the member scope (the file's comment), confirmed, since
// the bound call is the person's act in the app's UI.
func (self *sidecarMailRemoteBackend) setReceiverEnabled(ctx context.Context, enabled bool) error {
	scope := int32(protocol.IndexerScope_INDEXER_SCOPE_MEMBER)
	if enabled {
		params := &sidecarControlIndexerParams{Scope: scope, Services: []int32{int32(protocol.IndexerService_INDEXER_SERVICE_MAIL)}}
		return sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodIndexerDesignate, params, nil)
	}
	return sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodIndexerRetire, &sidecarControlIndexerParams{Scope: scope}, nil)
}

// mail.coverage's params and reply, as cli's daemon_mail.go names them.
type sidecarControlMailParams struct {
	Network string `json:"network,omitempty"`
}

// Request to change the member's preferences for one inbox on the paired network.
type sidecarControlInboxSettingsParams struct {
	Network string `json:"network,omitempty"`
	sidecar.MailInboxPreferenceUpdate
}

// The daemon's confirmed read of the member's private preferences.
func (self *sidecarMailRemoteBackend) inboxSettings(ctx context.Context) (map[string]*sidecar.MailInboxPreference, error) {
	selection, err := self.inboxSettingsSelection(ctx)
	if err != nil {
		return nil, err
	}
	var preferences map[string]*sidecar.MailInboxPreference
	params := &sidecarControlMailParams{Network: selection.network}
	err = self.remote.call(ctx, sidecarControlMethodInboxSettings, params, true, &preferences)
	if selection != self.networkSelection() {
		return nil, errSidecarMailUnavailable
	}
	if err != nil {
		return nil, sidecarMailRemoteErr(err, "read inbox settings through its daemon")
	}
	if preferences == nil {
		return nil, errSidecarMailReadEmpty
	}
	return preferences, nil
}

// The daemon's confirmed change to one inbox, with explicit false values preserved. On a session of its own, as a send is,
// since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) setInboxSettings(ctx context.Context, update *sidecar.MailInboxPreferenceUpdate) error {
	selection, err := self.inboxSettingsSelection(ctx)
	if err != nil {
		return err
	}
	params := &sidecarControlInboxSettingsParams{Network: selection.network, MailInboxPreferenceUpdate: *update}
	err = sidecarCallApart(ctx, self.remote, sidecarControlMethodInboxSettingsSet, params, true, nil)
	if selection != self.networkSelection() {
		return errSidecarMailUnavailable
	}
	return sidecarMailRemoteErr(err, "change inbox settings through its daemon")
}

type sidecarControlMailCoverageReply struct {
	Coverage string `json:"coverage"`
	Copy     string `json:"copy,omitempty"`
}

// See sidecarMailBackend: the daemon's mail.coverage, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) receiverCoverage(ctx context.Context) (string, error) {
	reply := &sidecarControlMailCoverageReply{}
	if err := self.remote.call(ctx, sidecarControlMethodMailCoverage, &sidecarControlMailParams{Network: self.network()}, false, reply); err != nil {
		return "", sidecarMailRemoteErr(err, "tell its daemon's receiver coverage")
	}
	return reply.Coverage, nil
}

var (
	_ sidecarMailBackend              = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailBackend              = (*sidecarMailRemoteBackend)(nil)
	_ sidecarMailInboxSettingsBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailInboxSettingsBackend = (*sidecarMailRemoteBackend)(nil)
)

// Takes the native call's grant before its worker starts. The worker uses its normal Mail call timeout.
func sidecarMailFillAnswer[T any](mail *SidecarMail, call func(context.Context) T, callback connect.ApiCallback[T]) {
	if backend, ok := mail.backend.(*sidecarMailCoreBackend); ok && backend.client != nil {
		withFill := backend.client.CaptureForegroundFillRead()
		sidecarMailAnswer(mail, func(ctx context.Context) T { return call(withFill(ctx)) }, callback)
		return
	}
	sidecarMailAnswer(mail, call, callback)
}

// Whether the login was gone, burned or without a password when it was to be
// changed, here or at the daemon.
func sidecarMailLoginGone(err error) bool {
	var refusal *sidecarControlError
	for _, gone := range []error{sidecar.ErrMailSecretNoLogin, sidecar.ErrMailVaultEntryAbsent, sidecar.ErrMailVaultEntryDeleted} {
		if errors.Is(err, gone) || errors.As(err, &refusal) && strings.Contains(refusal.Message, gone.Error()) {
			return true
		}
	}
	return false
}
