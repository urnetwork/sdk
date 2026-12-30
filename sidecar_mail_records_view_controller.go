//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_records_view_controller.go -- Burner settings (DESIGN-UI.md B21),
// Fix (B22), and a custom domain's mail with the records to copy (TM10, TM11).
// Burner opens it for every domain, and Team for one, with ShowDomain.
//
// What changes DNS is approved on this device for exactly what shows. A preview,
// the approval of a mail host and a step of the policy are each spent by one act,
// and dropped by the next read of the records, by Stop and by another domain: what
// was reviewed there may not stand any more. An act that had no answer is not made
// again; the records are read.
//
// Fix takes one step at a time. Each key that would replace another is approved by
// itself, ahead of the other changes, which are applied together (UI-90).

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Whether the network's mail is on (SidecarMailRecordsSnapshot.MailState). Keep
// these untyped so gomobile exports them on every app platform.
const (
	SidecarNetworkMailLoading = ""
	SidecarNetworkMailOn      = "on"
	SidecarNetworkMailOff     = "off"
	SidecarNetworkMailUnknown = "unknown"
)

// Mail on this device (SidecarMailRecordsSnapshot.HereState), where the
// network's is on. Keep these untyped so gomobile exports them on every app
// platform.
const (
	// not known, or mail is off for the network
	SidecarMailHereUnknown = ""
	// it receives, or waits to
	SidecarMailHereOn = "on"
	// the person turned it off here
	SidecarMailHereOff = "off"
	// it doesn't receive, and nobody turned it off here
	SidecarMailHereNot = "not_receiving"
)

// Whether another device of the network receives its mail now
// (SidecarMailRecordsSnapshot.Others). Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarMailOthersUnknown = ""
	SidecarMailOthersReceive = "some"
	// nobody else does: senders are told to try again later
	SidecarMailOthersNone = "none"
)

// The act a task is of (SidecarMailRecordsSnapshot.Act). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailRecordsActNone   = ""
	SidecarMailRecordsActTurnOn = "turn_on"
	// for the whole network (TurnOffMail)
	SidecarMailRecordsActTurnOff = "turn_off"
	// turning it on in the place of what another device left (StartAgain)
	SidecarMailRecordsActStartAgain = "start_again"
	SidecarMailRecordsActHereOff    = "turn_off_here"
	SidecarMailRecordsActHereOn     = "turn_on_here"
	// in the place of a device that is gone (ReceiveHere)
	SidecarMailRecordsActReceiveHere = "receive_here"
	SidecarMailRecordsActCheck       = "check"
	SidecarMailRecordsActFix         = "fix"
	SidecarMailRecordsActReplace     = "replace"
	SidecarMailRecordsActHost        = "host"
	SidecarMailRecordsActSetUp       = "set_up"
	SidecarMailRecordsActMx          = "delivery"
	SidecarMailRecordsActProtect     = "protect"
	SidecarMailRecordsActManage      = "manage"
	SidecarMailRecordsActStop        = "stop_managing"
	SidecarMailRecordsActStep        = "step"
)

// Whether the domain's mail host may point at URnetwork (SidecarMailHost.State).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarMailHostLoading = "loading"
	SidecarMailHostFailed  = "failed"
	// the person is to read what DisclosureId says, whole, and allow it
	SidecarMailHostReview   = "review"
	SidecarMailHostApproved = "approved"
	// the domain checks its own hosts, and there is nothing to allow
	SidecarMailHostStrict = "strict"
)

// What allowing a mail host gives (SidecarMailHost.DisclosureId): the app's own
// words for sidecarMailHostDisclosure, and no others.
const SidecarMailHostDisclosureWeak = "weak_host"

// The words the app's own are of. A core whose words are others is not approved
// with them.
const sidecarMailHostDisclosure = "Weak mode points this host into URnetwork's zone by CNAME. CAA discovery " +
	"follows the CNAME, so URnetwork could publish a CAA record there admitting its own certificate authority " +
	"account and obtain certificates for this host."

// What was confirmed is not what stands now.
const SidecarMailErrorRecordsChanged = "records_changed"

// The person may not change it.
const SidecarMailErrorRecordsRole = "records_role"

// This device can't receive the network's mail now, and nothing was changed:
// another one still does, or this one doesn't hold the network's storage.
const SidecarMailErrorReceiveHere = "receive_here"

// Called when the records changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailRecordsViewListener interface {
	MailRecordsChanged()
}

type SidecarMailDomainRow struct {
	// the domain
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// label, alias, scope or custom
	Kind string `json:"kind"`
	// a SidecarMailDomain* value
	PromptId string `json:"prompt_id"`
	FixCount int    `json:"fix_count"`
	// the device that holds what is missing, "" where its name is not known
	Device        string `json:"device"`
	CheckedMillis int64  `json:"checked_millis"`
}

func (self *SidecarMailDomainRow) rowKey() string {
	return self.Key
}

func (self *SidecarMailDomainRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailDomainRowList struct {
	exportedList[*SidecarMailDomainRow]
}

func NewSidecarMailDomainRowList() *SidecarMailDomainRowList {
	return &SidecarMailDomainRowList{
		exportedList: *newExportedList[*SidecarMailDomainRow](),
	}
}

// The mail host that a custom domain's delegation needs.
type SidecarMailHost struct {
	// a SidecarMailHost* value
	State string `json:"state"`
	// what AllowHost is given
	ReviewId     string `json:"review_id"`
	Host         string `json:"host"`
	Owner        string `json:"owner"`
	DisclosureId string `json:"disclosure_id"`
}

// How a custom domain is protected from mail that fakes it.
type SidecarMailPolicy struct {
	Managed bool `json:"managed"`
	// it was managed, and its record is not replaced yet
	Leaving bool `json:"leaving"`
	// none, quarantine or reject, "" for not known
	Stage       string `json:"stage"`
	SinceMillis int64  `json:"since_millis"`
	// a SidecarMailPolicyHold* value
	HoldId      string `json:"hold_id"`
	HoldCount   int    `json:"hold_count"`
	HoldNetwork string `json:"hold_network"`
}

// One step of the policy, for the person's own approval.
type SidecarMailPolicyStep struct {
	// it is looked at again, or approved
	Loading bool `json:"loading"`
	// OpenStep found none to take now
	None bool `json:"none"`
	// what CopyStep is given, "" for none
	Id      string `json:"id"`
	Owner   string `json:"owner"`
	Current string `json:"current"`
	Next    string `json:"next"`
	// the record to set, once approved: copied as it is
	Record string `json:"record"`
}

// The records to set at a domain's DNS host, or the host's own page for it.
type SidecarMailCopy struct {
	// the SidecarMailRecordsAct* they are of. After stop_managing they replace the
	// CNAME that is there
	Act string `json:"act"`
	// the approval they need is looked at again: show nothing of them yet
	Loading bool `json:"loading"`
	// the DNS host as it calls itself, "" for not known
	Provider string `json:"provider"`
	// opened in the browser on a tap alone, with OpenedProvider; "" for none
	ApplyUrl  string                    `json:"apply_url"`
	ApplyHost string                    `json:"apply_host"`
	Rows      *SidecarMailDnsRecordList `json:"rows"`
}

// The step Fix is at (SidecarMailFix.Step). Keep these untyped so gomobile exports
// them on every app platform.
const (
	// it is read, or could not be, or there is nothing to fix
	SidecarMailFixStepNone    = ""
	SidecarMailFixStepKey     = "key"
	SidecarMailFixStepChanges = "changes"
)

// The step of Fix that shows.
type SidecarMailFix struct {
	Read *SidecarReadState `json:"read"`
	// what ApplyFix, ReplaceKey and SkipKey are given
	Id string `json:"id"`
	// a SidecarMailFixStep* value
	Step string `json:"step"`
	// the one key this step puts back, nil at another, and which it is of how many
	Key        *SidecarMailDnsRecord `json:"key"`
	KeyNumber  int                   `json:"key_number"`
	KeyCount   int                   `json:"key_count"`
	CanReplace bool                  `json:"can_replace"`
	// the other changes, applied together, none until their step
	Changes  *SidecarMailDnsRecordList `json:"changes"`
	CanApply bool                      `json:"can_apply"`
}

// The domain that shows.
type SidecarMailDomainPage struct {
	Domain *SidecarMailDomainRow `json:"domain"`
	// Fix is offered
	CanFix bool `json:"can_fix"`
	// the person may set up and change its mail
	CanChange bool `json:"can_change"`

	RecordList *SidecarListWindow        `json:"record_list"`
	Records    *SidecarMailDnsRecordList `json:"records"`
	CanSearch  bool                      `json:"can_search"`
	Query      string                    `json:"query"`
	Events     *SidecarMailDnsEventList  `json:"events"`
	// SetUpDomain and AddDelivery are offered. A domain that doesn't point its mail at
	// URnetwork yet has neither before Host is allowed
	NeedsSetUp     bool               `json:"needs_set_up"`
	CanAddDelivery bool               `json:"can_add_delivery"`
	Host           *SidecarMailHost   `json:"host"`
	Policy         *SidecarMailPolicy `json:"policy"`
	// the step up that is suggested, by itself once there is one; nil for none, and
	// after CloseStep until the page is shown again
	Step            *SidecarMailPolicyStep `json:"step"`
	CanStopManaging bool                   `json:"can_stop_managing"`
}

// What another of the network's devices began of turning mail on and never
// finished. That device goes on with it by itself, once mail is turned on there.
// Where it is gone, the person has this device start again in its place: no mail
// was kept in what the other one began.
type SidecarMailUnfinished struct {
	// what StartAgain is given
	Id string `json:"id"`
	// the device that began it, "" where its name is not known
	Device string `json:"device"`
	// the person may start again on this device, once they confirm it: an Owner's
	// device, or a Team's Admin's. One's own mailbox, from any device of theirs
	CanStartAgain bool `json:"can_start_again"`
}

type SidecarMailRecordsSnapshot struct {
	Version int64 `json:"version"`
	// the records
	Read *SidecarReadState `json:"read"`
	// a SidecarNetworkMail* value
	MailState string `json:"mail_state"`
	// the person may turn it on, once they confirm what it does
	CanTurnOn bool `json:"can_turn_on"`
	// MailState is off because an Owner or Admin turned mail off for the whole
	// network, which everybody in it is told. CanTurnOn is then theirs alone, by
	// their own sign-in: TurnOnMail, or on ur.io's page NetworkMail's TurnOn
	TurnedOff bool `json:"turned_off"`
	// the person may turn it off for the whole network, once they confirm what it
	// does: TurnOffMail, or on ur.io's page NetworkMail's TurnOff
	CanTurnOff bool `json:"can_turn_off"`
	// the network's own domains, whose MX records are in the person's DNS: what
	// they read before they turn mail off, and on again
	OwnDomains *StringList `json:"own_domains"`
	// nil for nothing. While there is something CanTurnOn and CanTurnOnHere are
	// false
	Unfinished *SidecarMailUnfinished `json:"unfinished"`
	// mail on this device alone: a SidecarMailHere* value. Others, a
	// SidecarMailOthers* value, is what the person hears before they turn it off
	// here, and after
	HereState      string `json:"here_state"`
	CanTurnOffHere bool   `json:"can_turn_off_here"`
	CanTurnOnHere  bool   `json:"can_turn_on_here"`
	// On Community another device has the mail, Receiver, and it doesn't receive now.
	// Where it is gone for good this one can receive from then on: ReceiveHere, once
	// the person confirmed that the mail and the addresses it held don't come along
	CanReceiveHere bool   `json:"can_receive_here"`
	Others         string `json:"others"`
	// mail was just allowed here, and comes in from then on, in unix milliseconds:
	// until then senders try again. 0 for nothing to wait for
	StartsAtMillis int64 `json:"starts_at_millis"`
	// what receives the mail: a SidecarMailIndexer* value, and the device that does
	// on Community, nil for none that is named
	Indexer  string               `json:"indexer"`
	Receiver *SidecarMailReceiver `json:"receiver"`
	// a check runs, and what it finds comes by itself
	Checking bool `json:"checking"`
	CanCheck bool `json:"can_check"`

	// the domains, those that need the person first
	DomainList  *SidecarListWindow        `json:"domain_list"`
	Domains     *SidecarMailDomainRowList `json:"domains"`
	NeedCount   int                       `json:"need_count"`
	Grouped     bool                      `json:"grouped"`
	CanSearch   bool                      `json:"can_search"`
	DomainQuery string                    `json:"domain_query"`

	// nil for none that shows, or one that is not there
	Page *SidecarMailDomainPage `json:"page"`
	// nil while Fix is closed
	Fix *SidecarMailFix `json:"fix"`
	// nil for none
	CopyRecords *SidecarMailCopy `json:"copy"`

	Act string `json:"act"`
	// the domain or record it is of, "" for none
	ActKey string           `json:"act_key"`
	Task   *SidecarMailTask `json:"task"`
}

// The approval of a domain's mail host.
type sidecarDeskMailHost struct {
	state      string
	host       string
	owner      string
	challenge  string
	disclosure string
}

type sidecarDeskPolicyStep struct {
	current   string
	next      string
	challenge string
	record    string
}

type sidecarDeskDomainChange struct {
	provider string
	applyUrl string
	records  []*sidecarDeskRecord
}

// What the screen reads and changes.
type sidecarMailRecordsSource interface {
	readStatus(ctx context.Context) (*sidecarDeskStatus, error)
	readNetworkMail(ctx context.Context) (*sidecarNetworkMail, error)
	// over is the id of what another device left, where the person said to start
	// again, "" for nothing.
	turnOnNetworkMail(ctx context.Context, over string) error
	// Turns mail off for the whole network, or on again after that, by the
	// person's own sign-in.
	switchNetworkMail(ctx context.Context, on bool) error
	// Turns mail off on this device alone.
	turnOffMailHere(ctx context.Context) error
	// Receives the network's mail here from now on, where the device that had it is
	// gone.
	receiveMailHere(ctx context.Context) error
	// A SidecarMailOthers* value
	readOtherReceivers(ctx context.Context) (string, error)
	// The records as the last check found them. A check is asked for first, where
	// the last is old, with refresh.
	readRecords(ctx context.Context, refresh bool) (*sidecarDeskRecords, error)
	checkRecords(ctx context.Context) (*sidecarDeskRecords, error)
	previewFix(ctx context.Context) (*sidecarDeskRecords, error)
	// Applies the preview that reviewId names, or puts back the key that
	// replacement names.
	applyFix(ctx context.Context, reviewId string) (*sidecarDeskRecords, error)
	replaceKey(ctx context.Context, replacement string) (*sidecarDeskRecords, error)

	// Whether the person may change the network's mail now, read anew.
	readMailAdmin(ctx context.Context) (bool, error)
	previewHost(ctx context.Context, domain string) (*sidecarDeskMailHost, error)
	// Allows the host that was previewed, once.
	allowHost(ctx context.Context, domain string, host *sidecarDeskMailHost) (*sidecarDeskMailHost, error)
	previewStep(ctx context.Context, domain string) (*sidecarDeskPolicyStep, error)
	copyStep(ctx context.Context, domain string, challenge string) (*sidecarDeskPolicyStep, error)
	// Asks for the records of groups at the domain.
	domainRecords(ctx context.Context, domain string, groups []string) (*sidecarDeskDomainChange, error)
	manageDomain(ctx context.Context, domain string, manage bool) (*sidecarDeskDomainChange, error)
}

type sidecarMailRecordsSettings struct {
	View *sidecarViewSettings
	// From this many on domains are grouped, and from the second these and a
	// domain's records are searched and shown so many at a time (DESIGN-UI.md,
	// Size-adaptive display).
	MediumCount int
	LargeCount  int
	// While a check runs the records are read each 30 s, the server's own pace, for
	// at most 10 minutes.
	CheckInterval time.Duration
	CheckCount    int
	// how long after a check that was asked for the server makes no other
	CheckPause time.Duration
	// While the page shows, whether the network's mail is on is read each 60 s: an
	// Owner or Admin may turn it off or on elsewhere.
	MailInterval time.Duration
	// The last 30 days are listed (B21), and at most 32 checks of one record.
	EventWait        time.Duration
	RecordEventCount int
	// A step not approved in 5 minutes is dropped, as the core drops it.
	StepWait time.Duration
}

func defaultSidecarMailRecordsSettings() *sidecarMailRecordsSettings {
	return &sidecarMailRecordsSettings{
		View:             defaultSidecarViewSettings(),
		MediumCount:      13,
		LargeCount:       101,
		CheckInterval:    30 * time.Second,
		CheckCount:       20,
		CheckPause:       time.Minute,
		MailInterval:     60 * time.Second,
		EventWait:        30 * 24 * time.Hour,
		RecordEventCount: 32,
		StepWait:         5 * time.Minute,
	}
}

type sidecarMailCopyState struct {
	act    string
	change *sidecarDeskDomainChange
	// they need the domain's host to be allowed
	delegates bool
	opened    bool
}

type sidecarMailFixState struct {
	read    sidecarRead
	records *sidecarDeskRecords
	// the keys put back since Fix was opened, and those the person left as they
	// are, each by its whole change: another key there by then is asked about
	passed []string
}

type sidecarMailRecordsState struct {
	read    sidecarRead
	records *sidecarDeskRecords
	mail    string
	// see SidecarMailRecordsSnapshot.TurnedOff
	turnedOff bool
	// what another device left of turning it on, nil for nothing
	unfinished *sidecarDeskMailUnfinished
	here       string
	// when mail comes in here, 0 for nothing to wait for
	startsAtMillis int64
	others         string
	indexer        string
	book           *sidecarDeskBook
	checking       bool

	domains     sidecarWindow[SidecarMailDomainRow]
	domainQuery string

	domain  string
	rows    sidecarWindow[SidecarMailDnsRecord]
	query   string
	events  *SidecarMailDnsEventList
	host    *sidecarDeskMailHost
	hostErr bool

	step        *sidecarDeskPolicyStep
	stepLoading bool
	// the person asked for one, and is told that there is none
	stepAsked bool
	// the person put it away
	stepClosed bool

	fix  *sidecarMailFixState
	copy *sidecarMailCopyState

	act    string
	actKey string
	task   sidecarMailTask
}

// The mail records. Its methods return at once and are safe for concurrent use.
type SidecarMailRecordsViewController struct {
	*sidecarView[sidecarMailRecordsState]
	source   sidecarMailRecordsSource
	desk     *sidecarMailDesk
	settings *sidecarMailRecordsSettings

	// the view's goroutine's own
	mailAsks   sidecarViewAsks
	mailWaits  sidecarViewAsks
	statusAsks sidecarViewAsks
	otherAsks  sidecarViewAsks
	recordAsks sidecarViewAsks
	checkWaits sidecarViewAsks
	checkCount int
	// when the check that is followed was asked for, and when each domain was looked at before it
	checkAskedAt  time.Time
	checkedBefore map[string]int64
	fixAsks       sidecarViewAsks
	hostAsks      sidecarViewAsks
	stepAsks      sidecarViewAsks
	stepWaits     sidecarViewAsks
	sends         sidecarViewSends
	domainKeep    sidecarRowKeeper[SidecarMailDomainRow]
	rowKeep       sidecarRowKeeper[SidecarMailDnsRecord]
	domainLimit   int
	rowLimit      int
	answeredAt    time.Time
	showing       bool
}

func newSidecarMailRecordsViewController(
	ctx context.Context,
	source sidecarMailRecordsSource,
	desk *sidecarMailDesk,
	settings *sidecarMailRecordsSettings,
) *SidecarMailRecordsViewController {
	self := &SidecarMailRecordsViewController{
		source:      source,
		desk:        desk,
		settings:    settings,
		domainLimit: settings.LargeCount - 1,
		rowLimit:    settings.LargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailRecordsState{indexer: SidecarMailIndexerLoading}, sidecarViewHooks[sidecarMailRecordsState]{
		member: desk.source,
		left: func(state *sidecarMailRecordsState) {
			state.read.hidden = SidecarReadNotAllowed
			state.dropReviews()
			state.fix = nil
			state.copy = nil
		},
		start: self.start,
		stop: func() {
			self.showing = false
			self.change(func(state *sidecarMailRecordsState) {
				state.dropReviews()
				state.stepAsked = false
				state.stepClosed = false
				state.fix = nil
				state.checking = false
			})
		},
	})
	return self
}

// What was reviewed does not stand any more.
func (self *sidecarMailRecordsState) dropReviews() {
	self.host = nil
	self.hostErr = false
	self.step = nil
	self.stepLoading = false
}

func (self *SidecarMailRecordsViewController) AddListener(listener SidecarMailRecordsViewListener) Sub {
	return self.listen(listener.MailRecordsChanged)
}

func (self *SidecarMailRecordsViewController) GetSnapshot() *SidecarMailRecordsSnapshot {
	return self.GetSnapshotSince(0)
}

// The records as they are now, the lists as what changed since the version the
// app holds; 0 for none.
func (self *SidecarMailRecordsViewController) GetSnapshotSince(version int64) *SidecarMailRecordsSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailRecordsSnapshot{
		Version:     nowVersion,
		Read:        now.read.snapshot(),
		MailState:   now.mail,
		Indexer:     now.indexer,
		CanTurnOn:   now.canTurnOn(),
		TurnedOff:   now.turnedOff,
		CanTurnOff:  now.canTurnOff(),
		OwnDomains:  NewStringList(),
		HereState:   now.here,
		Others:      now.others,
		Checking:    now.checking,
		CanCheck:    now.canAct() && (now.mail != SidecarNetworkMailOff || 0 < len(now.records.shown(now.mail))),
		Domains:     NewSidecarMailDomainRowList(),
		DomainQuery: now.domainQuery,
		Act:         now.act,
		ActKey:      now.actKey,
		Task:        now.task.snapshot(),
	}
	if left := now.unfinished; left != nil {
		snapshot.Unfinished = &SidecarMailUnfinished{Id: left.id, Device: sidecarMailLine(left.device), CanStartAgain: left.mayReplace && !now.task.running()}
	}
	if now.here == SidecarMailHereOn {
		snapshot.StartsAtMillis = now.startsAtMillis
	}
	snapshot.CanTurnOffHere = now.here == SidecarMailHereOn && !now.task.running()
	snapshot.CanTurnOnHere = now.canTurnOnHere()
	snapshot.CanReceiveHere = now.canReceiveHere()
	if now.book != nil {
		snapshot.Receiver = now.book.place.receiverOf(snapshot.Read)
	}
	if now.records != nil {
		for _, domain := range now.records.domains {
			if domain.kind == "custom" && domain.departedMillis == 0 {
				snapshot.OwnDomains.Add(domain.domain)
			}
		}
		shown := now.records.shown(now.mail)
		count := len(shown)
		snapshot.Grouped = self.settings.MediumCount <= count
		snapshot.CanSearch = self.settings.LargeCount <= count
		for _, domain := range shown {
			if domain.needsPerson() {
				snapshot.NeedCount += 1
			}
		}
	}
	var heldDomains *sidecarWindow[SidecarMailDomainRow]
	var heldRows *sidecarWindow[SidecarMailDnsRecord]
	if held != nil {
		heldDomains = &held.domains
		if held.domain == now.domain {
			heldRows = &held.rows
		}
	}
	snapshot.DomainList = sidecarListWindowOf(&now.domains, heldDomains, snapshot.Domains.Add)
	if domain := now.shown(); domain != nil {
		snapshot.Page = now.page(domain, heldRows, self.settings)
	}
	if now.fix != nil {
		snapshot.Fix = now.fix.snapshot(now.canAct())
	}
	if now.copy != nil {
		snapshot.CopyRecords = now.copySnapshot()
	}
	return snapshot
}

func (self *sidecarMailRecordsState) shown() *sidecarDeskDomain {
	return self.records.domain(self.domain)
}

// The person changes this network's mail: an Owner, or an Admin of a Team.
func (self *sidecarMailRecordsState) admin() bool {
	return self.book.changesMail()
}

func (self *sidecarMailRecordsState) canTurnOn() bool {
	return self.mail == SidecarNetworkMailOff && self.unfinished == nil && self.admin() && !self.task.running()
}

// Not before the network's own domains are known: the person is told of them
// first.
func (self *sidecarMailRecordsState) canTurnOff() bool {
	return self.mail == SidecarNetworkMailOn && self.admin() && self.canAct()
}

// Over what another device left the core turns nothing on: StartAgain does that,
// and has this device receive again too.
func (self *sidecarMailRecordsState) canTurnOnHere() bool {
	return self.here == SidecarMailHereOff && self.unfinished == nil && !self.task.running() && !self.canReceiveHere()
}

// The mail is on a device that no longer receives it, and nobody else does. The core
// asks again before it does anything.
func (self *sidecarMailRecordsState) canReceiveHere() bool {
	if self.mail != SidecarNetworkMailOn || self.others != SidecarMailOthersNone || self.unfinished != nil || self.task.running() {
		return false
	}
	if self.here != SidecarMailHereNot && self.here != SidecarMailHereOff || self.book == nil {
		return false
	}
	place := self.book.place
	return place != nil && (place.mode == sidecarDeskPlacePaired || place.mode == sidecarDeskPlaceElsewhere) && !place.receiverOnline
}

func (self *sidecarDeskBook) changesMail() bool {
	if self == nil || self.misses(sidecarDeskPartPeople) {
		return false
	}
	return slices.ContainsFunc(self.people, func(person *sidecarDeskPerson) bool {
		return person.me && (person.role == "owner" || person.role == "admin")
	})
}

// What shows is what the network has, as far as is known, and nothing runs.
func (self *sidecarMailRecordsState) canAct() bool {
	return self.records != nil && self.read.answered && !self.read.failed && !self.read.offline && !self.task.running()
}

func (self *sidecarDeskDomain) row() *SidecarMailDomainRow {
	return &SidecarMailDomainRow{
		Key: self.domain, Kind: self.kind, PromptId: self.promptId(), FixCount: self.fixCount(), Device: sidecarMailLine(self.device),
		CheckedMillis: self.checkedMillis,
	}
}

func (self *sidecarMailRecordsState) page(
	domain *sidecarDeskDomain,
	held *sidecarWindow[SidecarMailDnsRecord],
	settings *sidecarMailRecordsSettings,
) *SidecarMailDomainPage {
	canChange := domain.canChange(self.admin())
	page := &SidecarMailDomainPage{
		Domain:    domain.row(),
		CanFix:    domain.canFix() && self.canAct(),
		CanChange: canChange && self.canAct(),
		Records:   NewSidecarMailDnsRecordList(),
		CanSearch: settings.LargeCount <= len(domain.records),
		Query:     self.query,
		Events:    self.events,
	}
	page.RecordList = sidecarListWindowOf(&self.rows, held, page.Records.Add)
	if page.Events == nil {
		page.Events = NewSidecarMailDnsEventList()
	}
	if !domain.custom() || domain.departed() {
		return page
	}
	page.Policy = &SidecarMailPolicy{
		Managed: domain.management == "managed", Leaving: domain.management == "leaving", Stage: domain.stage, SinceMillis: domain.sinceMillis,
	}
	page.Policy.HoldId, page.Policy.HoldCount, page.Policy.HoldNetwork = sidecarMailPolicyHoldOf(domain.hold)
	if !canChange {
		return page
	}
	if needsSetUp := domain.needsDelegation(); !needsSetUp || self.host.ready() {
		page.NeedsSetUp = needsSetUp
		page.CanAddDelivery = domain.canIncludeDelivery()
	}
	page.CanStopManaging = page.Policy.Managed && self.canAct()
	page.Host = &SidecarMailHost{State: SidecarMailHostLoading}
	switch {
	case self.host != nil:
		page.Host = &SidecarMailHost{State: self.host.state, Host: self.host.host, Owner: self.host.owner}
		if self.host.state == SidecarMailHostReview {
			page.Host.ReviewId = self.host.challenge
			page.Host.DisclosureId = SidecarMailHostDisclosureWeak
		}
	case self.hostErr:
		page.Host.State = SidecarMailHostFailed
	}
	if self.step != nil || self.stepLoading || self.stepAsked {
		page.Step = &SidecarMailPolicyStep{Loading: self.stepLoading, None: !self.stepLoading && self.step == nil}
		if self.step != nil {
			page.Step.Id = self.step.challenge
			page.Step.Owner = "_dmarc." + domain.domain + "."
			page.Step.Current = self.step.current
			page.Step.Next = self.step.next
			page.Step.Record = self.step.record
		}
	}
	return page
}

func (self *sidecarMailFixState) snapshot(canAct bool) *SidecarMailFix {
	fix := &SidecarMailFix{Read: self.read.snapshot(), Changes: NewSidecarMailDnsRecordList()}
	if self.records == nil {
		return fix
	}
	fix.Id = self.id()
	if keys := self.keys(); 0 < len(keys) {
		fix.Step = SidecarMailFixStepKey
		fix.Key = keys[0].row(sidecarMailRecordKeys(keys)[0], false)
		fix.KeyNumber = len(self.passed) + 1
		fix.KeyCount = len(self.passed) + len(keys)
		fix.CanReplace = canAct
		return fix
	}
	records := self.records.changes()
	for i, key := range sidecarMailRecordKeys(records) {
		fix.Changes.Add(records[i].row(key, false))
	}
	if 0 < fix.Changes.Len() {
		fix.Step = SidecarMailFixStepChanges
		fix.CanApply = canAct && self.records.reviewId != ""
	}
	return fix
}

// The keys still to be asked about, the next first.
func (self *sidecarMailFixState) keys() []*sidecarDeskRecord {
	return slices.DeleteFunc(self.records.replacements(), func(record *sidecarDeskRecord) bool {
		return slices.Contains(self.passed, record.change())
	})
}

// The key that shows, nil where it is not the one named.
func (self *sidecarMailFixState) key(fixId string, key string) *sidecarDeskRecord {
	if self == nil || self.records == nil || self.id() != fixId {
		return nil
	}
	keys := self.keys()
	if len(keys) == 0 || sidecarMailRecordKeys(keys)[0] != key {
		return nil
	}
	return keys[0]
}

// Nothing is left once the keys were gone through.
func (self *sidecarMailFixState) ended() bool {
	return self.records != nil && 0 < len(self.passed) && len(self.keys()) == 0 && len(self.records.changes()) == 0
}

// Names the preview that shows, its key replacements with it.
func (self *sidecarMailFixState) id() string {
	parts := []string{self.records.reviewId}
	for _, record := range self.records.replacements() {
		parts = append(parts, record.replacement)
	}
	return strings.Join(parts, " ")
}

func (self *sidecarMailRecordsState) copySnapshot() *SidecarMailCopy {
	copied := &SidecarMailCopy{Act: self.copy.act, Rows: NewSidecarMailDnsRecordList()}
	if self.copy.delegates && !self.host.allows(self.copy.change, self.shown()) {
		copied.Loading = true
		return copied
	}
	copied.Provider = sidecarMailLine(self.copy.change.provider)
	copied.ApplyUrl = self.copy.change.applyUrl
	copied.ApplyHost = sidecarMailLinkHost(copied.ApplyUrl)
	records := self.copy.change.records
	for i, key := range sidecarMailRecordKeys(records) {
		row := records[i].row(key, true)
		if domain := self.shown(); domain != nil {
			for _, record := range domain.records {
				if record.owner == records[i].owner && record.kind == records[i].kind && record.want == records[i].want {
					// how it stands there now
					row.StateId = sidecarMailRecordStateOf(record.state)
				}
			}
		}
		copied.Rows.Add(row)
	}
	return copied
}

// Shows the page of one domain; "" for none.
func (self *SidecarMailRecordsViewController) ShowDomain(domain string) {
	self.do(func() {
		domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
		if self.current().domain == domain {
			return
		}
		self.rowLimit = self.settings.LargeCount - 1
		self.dropAsks()
		sidecarViewSet(self.sidecarView, func(state *sidecarMailRecordsState) {
			state.domain = domain
			state.query = ""
			state.stepAsked = false
			state.stepClosed = false
			state.dropReviews()
			state.copy = nil
			state.rows = sidecarWindow[SidecarMailDnsRecord]{}
			if !state.task.running() {
				state.act, state.actKey, state.task = SidecarMailRecordsActNone, "", sidecarMailTask{}
			}
			self.workOut(state)
		})
		self.readHost()
		self.readStep(false)
		self.awaitListed()
	})
}

func (self *SidecarMailRecordsViewController) dropAsks() {
	self.hostAsks.drop()
	self.stepAsks.drop()
	self.stepWaits.drop()
}

// Shows the domains that match alone; "" for all.
func (self *SidecarMailRecordsViewController) SearchDomains(query string) {
	self.do(func() {
		self.domainLimit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailRecordsState) {
			state.domainQuery = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

func (self *SidecarMailRecordsViewController) LoadMoreDomains() {
	self.do(func() {
		if self.current().domains.hasOlder {
			self.domainLimit += self.settings.LargeCount - 1
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// Shows the records of the domain that match alone; "" for all.
func (self *SidecarMailRecordsViewController) SearchRecords(query string) {
	self.do(func() {
		self.rowLimit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailRecordsState) {
			state.query = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

func (self *SidecarMailRecordsViewController) LoadMoreRecords() {
	self.do(func() {
		if self.current().rows.hasOlder {
			self.rowLimit += self.settings.LargeCount - 1
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

func (self *SidecarMailRecordsViewController) start() {
	self.showing = true
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
	if opened := self.current().copy; opened != nil && opened.opened {
		// back from the DNS host's page
		self.change(func(state *sidecarMailRecordsState) {
			state.copy = nil
		})
		self.check()
	} else {
		self.readRecords(true)
	}
	self.readMail()
	self.followMail()
}

// Follows whether the network's mail is on and whether another device takes it, which
// may change elsewhere while the page shows. A read that fails leaves what shows.
func (self *SidecarMailRecordsViewController) followMail() {
	if !self.showing {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.mailWaits, func(ctx context.Context) (*sidecarNetworkMail, error) {
		if err := sidecarViewWait(ctx, self.settings.MailInterval); err != nil {
			return nil, err
		}
		return self.source.readNetworkMail(ctx)
	}, func(mail *sidecarNetworkMail, err error) {
		now := self.current()
		if err == nil && !now.task.running() && mail.state != SidecarNetworkMailUnknown && (mail.state != now.mail || mail.turnedOff != now.turnedOff) {
			// which domains there are, and mail on this device, change with it
			self.readMail()
			self.readRecords(false)
		} else {
			// a device that the person lets take mail, or turns off, changes nothing of the network's own
			self.readOthers(func(state *sidecarMailRecordsState) {})
		}
		self.followMail()
	})
}

func (self *SidecarMailRecordsViewController) followDesk() {
	desk := self.desk.current()
	before := self.current().admin()
	sidecarViewSet(self.sidecarView, func(state *sidecarMailRecordsState) {
		state.book = desk.book
		if state.admin() != before {
			state.dropReviews()
			self.workOut(state)
		}
	})
	if self.current().admin() != before {
		self.dropAsks()
		self.readHost()
		self.readStep(false)
	}
}

func (self *SidecarMailRecordsViewController) readMail() {
	sidecarViewAsk(self.sidecarView, &self.mailAsks, self.source.readNetworkMail, func(mail *sidecarNetworkMail, err error) {
		self.change(func(state *sidecarMailRecordsState) {
			switch {
			case err == nil:
				self.setMail(state, mail.state)
				state.unfinished, state.turnedOff = mail.unfinished, mail.turnedOff
			case state.mail == SidecarNetworkMailLoading:
				state.mail = SidecarNetworkMailUnknown
			}
		})
	})
	sidecarViewAsk(self.sidecarView, &self.statusAsks, self.source.readStatus, func(status *sidecarDeskStatus, err error) {
		self.change(func(state *sidecarMailRecordsState) {
			state.indexer, state.here, state.startsAtMillis = SidecarMailIndexerUnknown, SidecarMailHereUnknown, 0
			if err == nil {
				state.indexer, state.here, state.startsAtMillis = status.indexer, status.here(), status.startsAtMillis
			}
		})
	})
	self.readOthers(func(state *sidecarMailRecordsState) {
		state.others = SidecarMailOthersUnknown
	})
}

// Whether another device takes the network's mail. failed says what shows where that didn't read.
func (self *SidecarMailRecordsViewController) readOthers(failed func(state *sidecarMailRecordsState)) {
	sidecarViewAsk(self.sidecarView, &self.otherAsks, self.source.readOtherReceivers, func(others string, err error) {
		self.change(func(state *sidecarMailRecordsState) {
			if err != nil {
				failed(state)
				return
			}
			state.others = others
		})
	})
}

// Whether mail is on says which domains show.
func (self *SidecarMailRecordsViewController) setMail(state *sidecarMailRecordsState, mail string) {
	if state.mail == mail {
		return
	}
	state.mail = mail
	if state.records != nil {
		self.workOut(state)
		state.read.empty = len(state.records.shown(mail)) == 0
	}
}

func (self *SidecarMailRecordsViewController) readRecords(refresh bool) {
	sidecarViewAsk(self.sidecarView, &self.recordAsks, func(ctx context.Context) (*sidecarDeskRecords, error) {
		return self.source.readRecords(ctx, refresh)
	}, func(records *sidecarDeskRecords, err error) {
		if err != nil {
			self.change(func(state *sidecarMailRecordsState) {
				state.read.fail(err, self.answeredAt)
			})
			return
		}
		self.take(records)
		self.awaitListed()
	})
}

// Takes the records of a read, or of an act.
func (self *SidecarMailRecordsViewController) take(records *sidecarDeskRecords) {
	self.answeredAt = time.Now()
	before := self.current()
	showed := before.step != nil || before.stepLoading
	self.dropAsks()
	sidecarViewSet(self.sidecarView, func(state *sidecarMailRecordsState) {
		sidecarReadAnswered(state, func(state *sidecarMailRecordsState) *sidecarRead { return &state.read }, self.answeredAt, func() bool {
			state.records = records
			self.workOut(state)
			return len(records.shown(state.mail)) == 0
		})
		// what was reviewed is of the records before
		state.dropReviews()
	})
	self.readHost()
	self.readStep(showed)
}

// Works out the lists of a state that is being changed.
func (self *SidecarMailRecordsViewController) workOut(state *sidecarMailRecordsState) {
	domains := slices.Clone(state.records.shown(state.mail))
	kinds := []string{"label", "alias", "scope", "custom"}
	slices.SortStableFunc(domains, func(a *sidecarDeskDomain, b *sidecarDeskDomain) int {
		switch {
		case a.needsPerson() != b.needsPerson():
			if a.needsPerson() {
				return -1
			}
			return 1
		case a.kind != b.kind:
			return slices.Index(kinds, a.kind) - slices.Index(kinds, b.kind)
		}
		return strings.Compare(a.domain, b.domain)
	})
	large := self.settings.LargeCount <= len(domains)
	query := strings.ToLower(state.domainQuery)
	rows := []*SidecarMailDomainRow{}
	for _, domain := range domains {
		if !large || sidecarMailMatches(query, domain.domain) {
			rows = append(rows, domain.row())
		}
	}
	count := len(rows)
	state.domains = self.domainKeep.keep(&state.domains, rows[:min(count, self.domainLimit)], count)

	records := []*SidecarMailDnsRecord{}
	state.events = nil
	if domain := state.shown(); domain != nil {
		large := self.settings.LargeCount <= len(domain.records)
		query := strings.ToLower(state.query)
		hostReady := state.host.ready()
		for i, key := range sidecarMailRecordKeys(domain.records) {
			record := domain.records[i]
			if !large || sidecarMailMatches(query, record.owner, record.kind, record.want) {
				records = append(records, record.row(key, domain.canCopy(record, state.admin(), hostReady)))
			}
		}
		state.events = domain.eventRows(state.admin(), time.Now(), self.settings)
	}
	count = len(records)
	state.rows = self.rowKeep.keep(&state.rows, records[:min(count, self.rowLimit)], count)
}

// Reads whether the mail host of the custom domain that shows is allowed.
func (self *SidecarMailRecordsViewController) readHost() {
	state := self.current()
	domain := state.shown()
	if !self.showing || domain == nil || !domain.canChange(state.admin()) {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.hostAsks, func(ctx context.Context) (*sidecarDeskMailHost, error) {
		return self.source.previewHost(ctx, domain.domain)
	}, func(host *sidecarDeskMailHost, err error) {
		if err == nil && !host.valid(domain) {
			err = &sidecarReadError{id: SidecarMailErrorRecordsChanged}
		}
		self.setHost(host, err)
	})
}

func (self *SidecarMailRecordsViewController) setHost(host *sidecarDeskMailHost, err error) {
	sidecarViewSet(self.sidecarView, func(state *sidecarMailRecordsState) {
		state.host = nil
		state.hostErr = err != nil
		if err == nil {
			state.host = host
		}
		if state.copy != nil && state.copy.delegates && !(state.host.ready() && state.host.allows(state.copy.change, state.shown())) {
			state.copy = nil
		}
		self.workOut(state)
	})
}

func (self *sidecarDeskMailHost) ready() bool {
	return self != nil && (self.state == SidecarMailHostApproved || self.state == SidecarMailHostStrict)
}

// It is of the records that show, and asks for nothing the app has no words for.
func (self *sidecarDeskMailHost) valid(domain *sidecarDeskDomain) bool {
	if self.host != "mta-sts."+domain.domain || !strings.HasPrefix(self.owner, "mta-sts.") || !strings.HasSuffix(self.owner, ".") ||
		!self.matches(domain.records) {
		return false
	}
	switch self.state {
	case SidecarMailHostReview:
		return self.challenge != "" && self.disclosure == sidecarMailHostDisclosure
	case SidecarMailHostApproved, SidecarMailHostStrict:
		return self.challenge == "" && self.disclosure == ""
	}
	return false
}

// The records point the host at its owner alone: with one CNAME, or for a domain
// that checks its own hosts with an address of each kind.
func (self *sidecarDeskMailHost) matches(records []*sidecarDeskRecord) bool {
	markers := []*sidecarDeskRecord{}
	hosts := []*sidecarDeskRecord{}
	for _, record := range records {
		switch record.owner {
		case "_" + self.host + ".":
			markers = append(markers, record)
		case self.host + ".":
			hosts = append(hosts, record)
		}
	}
	if len(markers) != 1 || markers[0].kind != "CNAME" || markers[0].want != "_"+self.owner {
		return false
	}
	if self.state == SidecarMailHostStrict {
		kinds := []string{}
		for _, record := range hosts {
			if strings.TrimSpace(record.want) == "" {
				return false
			}
			kinds = append(kinds, record.kind)
		}
		slices.Sort(kinds)
		return slices.Equal(kinds, []string{"A", "AAAA"})
	}
	return len(hosts) == 1 && hosts[0].kind == "CNAME" && hosts[0].want == self.owner
}

// The records or the page of change are of this host as it was allowed.
func (self *sidecarDeskMailHost) allows(change *sidecarDeskDomainChange, domain *sidecarDeskDomain) bool {
	return self.ready() && domain != nil && self.host == "mta-sts."+domain.domain &&
		(change.applyUrl != "" || self.matches(change.records))
}

// Allows the mail host as it shows, after the person read what that gives.
func (self *SidecarMailRecordsViewController) AllowHost(reviewId string) {
	self.do(func() {
		state := self.current()
		domain := state.shown()
		host := state.host
		if host == nil || host.state != SidecarMailHostReview || host.challenge != reviewId || !state.canAct() {
			return
		}
		// spent, whatever comes of it
		self.change(func(state *sidecarMailRecordsState) {
			state.host = nil
		})
		sidecarMailRecordsAct(self, SidecarMailRecordsActHost, domain.domain, true, func(ctx context.Context) (*sidecarDeskMailHost, error) {
			return self.source.allowHost(ctx, domain.domain, host)
		}, func(allowed *sidecarDeskMailHost, err error) {
			switch {
			case err == nil && allowed.state == SidecarMailHostApproved && allowed.host == host.host && allowed.owner == host.owner && allowed.valid(domain) &&
				self.current().shown() == domain:
				self.setHost(allowed, nil)
			default:
				self.readHost()
			}
		})
	})
}

// Looks for the next step of the domain's policy again, after CloseStep, and says
// where there is none. The page looks for it by itself (TM10's Step up with my
// approval).
func (self *SidecarMailRecordsViewController) OpenStep() {
	self.do(func() {
		if state := self.current(); state.step != nil || state.stepLoading {
			return
		}
		self.change(func(state *sidecarMailRecordsState) {
			state.stepAsked = true
			state.stepClosed = false
		})
		self.readStep(true)
	})
}

// Puts the step away until the page is shown again.
func (self *SidecarMailRecordsViewController) CloseStep() {
	self.do(func() {
		self.stepAsks.drop()
		self.stepWaits.drop()
		self.change(func(state *sidecarMailRecordsState) {
			state.stepAsked = false
			state.stepClosed = true
			state.step = nil
			state.stepLoading = false
		})
	})
}

// Looks for the step that is suggested. The page says that it looks only where
// one showed before or was asked for: most domains have none to take, and why
// there is none is not known.
func (self *SidecarMailRecordsViewController) readStep(says bool) {
	state := self.current()
	domain := state.shown()
	if !self.showing || state.stepClosed || domain == nil || !domain.canStep(state.admin()) {
		return
	}
	self.change(func(state *sidecarMailRecordsState) {
		state.step = nil
		state.stepLoading = says
	})
	self.waitStep()
	sidecarViewAsk(self.sidecarView, &self.stepAsks, func(ctx context.Context) (*sidecarDeskPolicyStep, error) {
		return self.source.previewStep(ctx, domain.domain)
	}, func(step *sidecarDeskPolicyStep, err error) {
		self.change(func(state *sidecarMailRecordsState) {
			state.stepLoading = false
			if err == nil && step.up() && step.challenge != "" && step.record == "" {
				state.step = step
			}
		})
	})
}

// Drops a step that is not approved in time, which began before it was asked for,
// and looks at it again. Where none showed, none is looked for until the records
// are read again.
func (self *SidecarMailRecordsViewController) waitStep() {
	sidecarViewAsk(self.sidecarView, &self.stepWaits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.StepWait)
	}, func(waited bool, err error) {
		if err != nil {
			return
		}
		self.stepAsks.drop()
		showed := self.current().step != nil
		self.change(func(state *sidecarMailRecordsState) {
			state.step = nil
			state.stepLoading = false
		})
		if showed {
			self.readStep(true)
		}
	})
}

// The person approves its policy themselves, from the one record there is.
func (self *sidecarDeskDomain) canStep(admin bool) bool {
	if !self.canChange(admin) || self.management != "" {
		return false
	}
	kinds := []string{}
	for _, record := range self.records {
		if record.owner == "_dmarc."+self.domain+"." {
			kinds = append(kinds, record.kind)
		}
	}
	return slices.Equal(kinds, []string{"TXT"})
}

func (self *sidecarDeskPolicyStep) up() bool {
	return self.current == "none" && self.next == "quarantine" || self.current == "quarantine" && self.next == "reject"
}

// Approves the step that shows, once. Its Record is then there to copy.
func (self *SidecarMailRecordsViewController) CopyStep(stepId string) {
	self.do(func() {
		state := self.current()
		step := state.step
		if step == nil || step.challenge == "" || step.challenge != stepId || !state.canAct() {
			return
		}
		domain := state.shown()
		self.change(func(state *sidecarMailRecordsState) {
			state.step = nil
			state.stepLoading = true
		})
		sidecarMailRecordsAct(self, SidecarMailRecordsActStep, domain.domain, false, func(ctx context.Context) (*sidecarDeskPolicyStep, error) {
			copied, err := self.source.copyStep(ctx, domain.domain, step.challenge)
			if err == nil && (copied.current != step.current || copied.next != step.next || copied.challenge != "" || copied.record == "") {
				err = &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
			}
			return copied, err
		}, func(copied *sidecarDeskPolicyStep, err error) {
			// what expired or was dropped meanwhile stays so
			if state := self.current(); state.stepClosed || state.shown() != domain || !self.stepWaits.asking() {
				return
			}
			if err != nil {
				// the approval is spent: another is asked for
				self.readStep(true)
				return
			}
			self.change(func(state *sidecarMailRecordsState) {
				state.stepLoading = false
				state.step = copied
			})
		})
	})
}

// Turns the network's mail on: the person confirmed what that does.
func (self *SidecarMailRecordsViewController) TurnOnMail() {
	self.do(func() {
		state := self.current()
		if !state.canTurnOn() {
			return
		}
		sidecarMailRecordsAct(self, SidecarMailRecordsActTurnOn, "", true, func(ctx context.Context) (bool, error) {
			// it may have been turned on elsewhere, and unknown is not off
			mail, err := self.source.readNetworkMail(ctx)
			switch {
			case err != nil:
				return false, sidecarMailNotDone(err)
			case mail.state == SidecarNetworkMailOn:
				return true, nil
			case mail.state != SidecarNetworkMailOff:
				return false, &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
			case mail.turnedOff:
				if !state.turnedOff {
					// turned off meanwhile, which the person has not read
					return false, &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
				}
				return true, self.source.switchNetworkMail(ctx, true)
			}
			return true, self.source.turnOnNetworkMail(ctx, "")
		}, self.turnedOn)
	})
}

// Turns mail off for the whole network, for an Owner or Admin who confirmed what
// that does. Its addresses and saved mail stay, and work again when one of them
// turns it on. TurnOffHere is for this device alone.
func (self *SidecarMailRecordsViewController) TurnOffMail() {
	self.do(func() {
		if !self.current().canTurnOff() {
			return
		}
		sidecarMailRecordsAct(self, SidecarMailRecordsActTurnOff, "", true, func(ctx context.Context) (bool, error) {
			return true, self.source.switchNetworkMail(ctx, false)
		}, func(_ bool, err error) {
			if err == nil {
				self.change(func(state *sidecarMailRecordsState) {
					state.turnedOff = true
					self.setMail(state, SidecarNetworkMailOff)
				})
			}
			self.readMail()
			self.readRecords(false)
		})
	})
}

// Turns the mail on from this device in the place of what another one left: id is
// Unfinished's, and the person confirmed that this device starts again. The core
// says itself who may, and changes nothing where the other device has finished it
// meanwhile or something else stands there.
func (self *SidecarMailRecordsViewController) StartAgain(id string) {
	self.do(func() {
		state := self.current()
		if left := state.unfinished; left == nil || left.id != id || !left.mayReplace || state.task.running() {
			return
		}
		sidecarMailRecordsAct(self, SidecarMailRecordsActStartAgain, "", false, func(ctx context.Context) (bool, error) {
			return true, self.source.turnOnNetworkMail(ctx, id)
		}, self.turnedOn)
	})
}

func (self *SidecarMailRecordsViewController) turnedOn(on bool, err error) {
	if err == nil {
		self.change(func(state *sidecarMailRecordsState) {
			state.unfinished, state.turnedOff = nil, false
			self.setMail(state, SidecarNetworkMailOn)
		})
	}
	self.readMail()
	self.readRecords(true)
}

func (self *sidecarDeskStatus) here() string {
	switch {
	case !self.enabled:
		return SidecarMailHereUnknown
	case self.offHere:
		return SidecarMailHereOff
	case self.receiving || self.receiverApprovalId != "":
		return SidecarMailHereOn
	}
	return SidecarMailHereNot
}

// Turns mail off on this device alone: the person confirmed what that does,
// which Others tells them. It receives and sends no more at once, and what waits
// in the Outbox stays.
func (self *SidecarMailRecordsViewController) TurnOffHere() {
	self.do(func() {
		if state := self.current(); state.here != SidecarMailHereOn || state.task.running() {
			return
		}
		self.actHere(SidecarMailRecordsActHereOff, SidecarMailHereOff, self.source.turnOffMailHere)
	})
}

// Turns mail on again on a device where the person turned it off, which asks
// them for the permission to receive again.
func (self *SidecarMailRecordsViewController) TurnOnHere() {
	self.do(func() {
		if !self.current().canTurnOnHere() {
			return
		}
		self.actHere(SidecarMailRecordsActHereOn, SidecarMailHereOn, func(ctx context.Context) error {
			return self.source.turnOnNetworkMail(ctx, "")
		})
	})
}

// Has this device receive the network's mail from now on in the place of the one
// that had it: the person confirmed that it is gone for good, and that its mail and
// its addresses don't come along. The core refuses it where another device still
// receives (SidecarMailErrorReceiveHere).
func (self *SidecarMailRecordsViewController) ReceiveHere() {
	self.do(func() {
		if !self.current().canReceiveHere() {
			return
		}
		self.actHere(SidecarMailRecordsActReceiveHere, SidecarMailHereOn, self.source.receiveMailHere)
	})
}

func (self *SidecarMailRecordsViewController) actHere(act string, to string, write func(ctx context.Context) error) {
	sidecarMailRecordsAct(self, act, "", false, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(_ bool, err error) {
		if err == nil {
			self.change(func(state *sidecarMailRecordsState) {
				state.here = to
			})
		}
		self.readMail()
		self.readRecords(false)
	})
}

// Asks the server to check now, and reads what it finds as it comes.
func (self *SidecarMailRecordsViewController) CheckNow() {
	self.do(self.check)
}

func (self *SidecarMailRecordsViewController) check() {
	if self.current().task.running() {
		return
	}
	sidecarMailRecordsAct(self, SidecarMailRecordsActCheck, "", false, self.source.checkRecords, self.acted)
}

// What an act answered shows, and the check it began is followed.
func (self *SidecarMailRecordsViewController) acted(records *sidecarDeskRecords, err error) {
	if err != nil {
		self.readRecords(false)
		return
	}
	self.take(records)
	self.awaitCheck()
}

// Reads the records until every domain was looked at after what they say now.
func (self *SidecarMailRecordsViewController) awaitCheck() {
	self.checkCount, self.checkAskedAt = 0, time.Now()
	self.checkedBefore = map[string]int64{}
	if records := self.current().records; records != nil {
		for _, domain := range records.domains {
			self.checkedBefore[domain.domain] = domain.checkedMillis
		}
	}
	self.followCheck()
}

// A domain that was shown to be the network's a moment ago is listed with its first check. The page that was opened for it waits
// for that.
func (self *SidecarMailRecordsViewController) awaitListed() {
	if state := self.current(); state.domain != "" && state.records != nil && state.shown() == nil && !state.checking && !state.task.running() {
		self.awaitCheck()
	}
}

// Whether the check that is awaited is in the records. The server looks at most once a minute: a check asked for within a minute
// of another is that one.
func (self *SidecarMailRecordsViewController) checkDone() bool {
	state := self.current()
	if self.checkCount == 0 || state.records == nil || len(state.records.domains) == 0 || state.domain != "" && state.shown() == nil {
		return false
	}
	recent := self.checkAskedAt.Add(-self.settings.CheckPause).UnixMilli()
	return !slices.ContainsFunc(state.records.domains, func(domain *sidecarDeskDomain) bool {
		moved := self.checkedBefore[domain.domain] < domain.checkedMillis
		return !domain.departed() && !moved && (self.checkCount < 2 || domain.checkedMillis < recent)
	})
}

func (self *SidecarMailRecordsViewController) followCheck() {
	if !self.showing {
		return
	}
	running := self.checkCount < self.settings.CheckCount && !self.checkDone()
	self.change(func(state *sidecarMailRecordsState) {
		state.checking = running
	})
	if !running {
		return
	}
	self.checkCount += 1
	sidecarViewAsk(self.sidecarView, &self.checkWaits, func(ctx context.Context) (*sidecarDeskRecords, error) {
		if err := sidecarViewWait(ctx, self.settings.CheckInterval); err != nil {
			return nil, err
		}
		return self.source.readRecords(ctx, false)
	}, func(records *sidecarDeskRecords, err error) {
		if err == nil && !self.current().task.running() {
			self.take(records)
		}
		self.followCheck()
	})
}

// Opens Fix (B22): what it would change. Open already, it is read again where it
// could not be.
func (self *SidecarMailRecordsViewController) OpenFix() {
	self.do(func() {
		state := self.current()
		switch {
		case state.task.running():
		case state.fix == nil:
			self.readFix(nil)
		case state.fix.read.failed:
			self.readFix(state.fix.passed)
		}
	})
}

func (self *SidecarMailRecordsViewController) CloseFix() {
	self.do(self.closeFix)
}

func (self *SidecarMailRecordsViewController) closeFix() {
	self.fixAsks.drop()
	self.change(func(state *sidecarMailRecordsState) {
		state.fix = nil
	})
}

// Reads what Fix would change, past the keys it went through.
func (self *SidecarMailRecordsViewController) readFix(passed []string) {
	self.change(func(state *sidecarMailRecordsState) {
		state.fix = &sidecarMailFixState{passed: passed}
	})
	sidecarViewAsk(self.sidecarView, &self.fixAsks, self.source.previewFix, func(records *sidecarDeskRecords, err error) {
		if err == nil && 0 < len(records.fixes) && records.changes() == nil {
			// it would change what does not show
			err = &sidecarReadError{id: SidecarMailErrorRecordsChanged}
		}
		self.change(func(state *sidecarMailRecordsState) {
			if state.fix == nil {
				return
			}
			fix := &sidecarMailFixState{passed: passed}
			if err != nil {
				fix.read.fail(err, time.Time{})
			} else {
				fix.read.answer(len(records.changes()) == 0 && len(records.replacements()) == 0)
				fix.records = records
			}
			if fix.ended() {
				fix = nil
			}
			state.fix = fix
		})
	})
}

// Applies the changes of Fix that show, once.
func (self *SidecarMailRecordsViewController) ApplyFix(fixId string) {
	self.do(func() {
		state := self.current()
		if state.fix == nil || state.fix.records == nil || state.fix.id() != fixId || !state.fix.snapshot(state.canAct()).CanApply {
			return
		}
		reviewId := state.fix.records.reviewId
		self.closeFix()
		sidecarMailRecordsAct(self, SidecarMailRecordsActFix, "", false, func(ctx context.Context) (*sidecarDeskRecords, error) {
			return self.source.applyFix(ctx, reviewId)
		}, self.acted)
	})
}

// Puts back the key that shows, once. Fix then reads what is left and goes on to
// it. One that was not put back closes Fix, and the task says why.
func (self *SidecarMailRecordsViewController) ReplaceKey(fixId string, key string) {
	self.do(func() {
		state := self.current()
		fix := state.fix
		record := fix.key(fixId, key)
		if record == nil || !state.canAct() {
			return
		}
		sidecarMailRecordsAct(self, SidecarMailRecordsActReplace, key, false, func(ctx context.Context) (*sidecarDeskRecords, error) {
			return self.source.replaceKey(ctx, record.replacement)
		}, func(records *sidecarDeskRecords, err error) {
			self.acted(records, err)
			switch {
			case self.current().fix != fix:
				// it was closed meanwhile
			case err != nil:
				self.closeFix()
			default:
				self.readFix(append(slices.Clone(fix.passed), record.change()))
			}
		})
	})
}

// Leaves the key that shows as it is, and goes on to what is left.
func (self *SidecarMailRecordsViewController) SkipKey(fixId string, key string) {
	self.do(func() {
		state := self.current()
		record := state.fix.key(fixId, key)
		if record == nil || state.task.running() {
			return
		}
		next := *state.fix
		next.passed = append(slices.Clone(next.passed), record.change())
		if next.ended() {
			self.closeFix()
			return
		}
		self.change(func(state *sidecarMailRecordsState) {
			state.fix = &next
		})
	})
}

// Asks for what points the custom domain's mail at URnetwork, with its MX where
// withDelivery is true and CanAddDelivery says there is none to replace.
func (self *SidecarMailRecordsViewController) SetUpDomain(domain string, withDelivery bool) {
	self.do(func() {
		shown := self.changing(domain)
		if shown == nil || !shown.needsDelegation() || !self.current().host.ready() || withDelivery && !shown.canIncludeDelivery() {
			return
		}
		groups := []string{"delegate"}
		if withDelivery {
			groups = append(groups, "mx")
		}
		self.askDomain(shown, SidecarMailRecordsActSetUp, func(ctx context.Context) (*sidecarDeskDomainChange, error) {
			// the approval of its host stands, and is of these records
			host, err := self.source.previewHost(ctx, shown.domain)
			if err != nil {
				return nil, sidecarMailNotDone(err)
			}
			if !host.ready() || !host.valid(shown) {
				return nil, &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
			}
			change, err := self.source.domainRecords(ctx, shown.domain, groups)
			if err == nil && !host.allows(change, shown) {
				err = &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
			}
			return change, err
		})
	})
}

// Asks for the domain's MX alone.
func (self *SidecarMailRecordsViewController) AddDelivery(domain string) {
	self.do(func() {
		if shown := self.changing(domain); shown != nil && shown.canIncludeDelivery() {
			self.askDomain(shown, SidecarMailRecordsActMx, func(ctx context.Context) (*sidecarDeskDomainChange, error) {
				return self.source.domainRecords(ctx, shown.domain, []string{"mx"})
			})
		}
	})
}

// Asks for the record that only adds to the policy there is (Step up with my
// approval).
func (self *SidecarMailRecordsViewController) ProtectDomain(domain string) {
	self.do(func() {
		if shown := self.changing(domain); shown != nil && shown.management == "" {
			self.askDomain(shown, SidecarMailRecordsActProtect, func(ctx context.Context) (*sidecarDeskDomainChange, error) {
				return self.source.domainRecords(ctx, shown.domain, []string{"dmarc"})
			})
		}
	})
}

// Has URnetwork manage the policy: one record points there, and it is stepped up
// as the reports allow.
func (self *SidecarMailRecordsViewController) ManageDomain(domain string) {
	self.do(func() {
		if shown := self.changing(domain); shown != nil && shown.management == "" {
			self.askDomain(shown, SidecarMailRecordsActManage, func(ctx context.Context) (*sidecarDeskDomainChange, error) {
				change, err := self.source.manageDomain(ctx, shown.domain, true)
				if err != nil {
					return nil, err
				}
				// it is managed now. The DNS host's own page is for that one record, and
				// the record is copied where the host has none
				if page, err := self.source.domainRecords(ctx, shown.domain, []string{"managed"}); err == nil && page.applyUrl != "" {
					return page, nil
				}
				return change, nil
			})
		}
	})
}

// Ends the management: the record to put in its place is then there to copy.
func (self *SidecarMailRecordsViewController) StopManaging(domain string) {
	self.do(func() {
		if shown := self.changing(domain); shown != nil && shown.management == "managed" {
			self.askDomain(shown, SidecarMailRecordsActStop, func(ctx context.Context) (*sidecarDeskDomainChange, error) {
				return self.source.manageDomain(ctx, shown.domain, false)
			})
		}
	})
}

// The custom domain that shows, where the person may change it now.
func (self *SidecarMailRecordsViewController) changing(domain string) *sidecarDeskDomain {
	state := self.current()
	shown := state.shown()
	if shown == nil || shown.domain != domain || !shown.canChange(state.admin()) || !state.canAct() {
		return nil
	}
	return shown
}

func (self *SidecarMailRecordsViewController) askDomain(
	shown *sidecarDeskDomain,
	act string,
	ask func(ctx context.Context) (*sidecarDeskDomainChange, error),
) {
	delegates := act == SidecarMailRecordsActSetUp
	sidecarMailRecordsAct(self, act, shown.domain, true, func(ctx context.Context) (*sidecarDeskDomainChange, error) {
		change, err := ask(ctx)
		if err == nil && !change.valid(shown.domain, act) {
			err = &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
		}
		return change, err
	}, func(change *sidecarDeskDomainChange, err error) {
		if err == nil && self.current().domain == shown.domain {
			self.change(func(state *sidecarMailRecordsState) {
				state.copy = &sidecarMailCopyState{act: act, change: change, delegates: delegates}
			})
		}
		if act == SidecarMailRecordsActManage || act == SidecarMailRecordsActStop {
			self.readRecords(false)
		}
	})
}

// The records or the page are of the domain, and of nothing that was not asked
// for. The page itself is checked where it is asked for.
func (self *sidecarDeskDomainChange) valid(domain string, act string) bool {
	if (self.applyUrl != "") == (0 < len(self.records)) || self.applyUrl != "" && sidecarMailWebsite(self.applyUrl) == "" {
		return false
	}
	for _, record := range self.records {
		if !strings.HasSuffix("."+record.owner, "."+domain+".") || record.kind == "" || record.want == "" || record.replacement != "" ||
			record.owner == "mta-sts."+domain+"." && act != SidecarMailRecordsActSetUp {
			return false
		}
	}
	if self.applyUrl == "" && (act == SidecarMailRecordsActManage || act == SidecarMailRecordsActStop) {
		kind := "TXT"
		if act == SidecarMailRecordsActManage {
			kind = "CNAME"
		}
		return len(self.records) == 1 && self.records[0].owner == "_dmarc."+domain+"." && self.records[0].kind == kind
	}
	return self.applyUrl == "" || act != SidecarMailRecordsActStop
}

// The app opened ApplyUrl: the records are checked when the person is back.
func (self *SidecarMailRecordsViewController) OpenedProvider() {
	self.do(func() {
		self.change(func(state *sidecarMailRecordsState) {
			if state.copy != nil && state.copy.change.applyUrl != "" {
				opened := *state.copy
				opened.opened = true
				state.copy = &opened
			}
		})
	})
}

func (self *SidecarMailRecordsViewController) CloseCopy() {
	self.do(func() {
		self.change(func(state *sidecarMailRecordsState) {
			state.copy = nil
		})
	})
}

// Takes away what the last act came to.
func (self *SidecarMailRecordsViewController) DismissTask() {
	self.do(func() {
		self.change(func(state *sidecarMailRecordsState) {
			if !state.task.running() {
				state.act, state.actKey, state.task = SidecarMailRecordsActNone, "", sidecarMailTask{}
			}
		})
	})
}

// Reads everything again, for the person's Retry or pull.
func (self *SidecarMailRecordsViewController) Refresh() {
	self.do(func() {
		self.change(func(state *sidecarMailRecordsState) {
			state.read.begin(true)
		})
		self.desk.retry()
		self.readMail()
		self.readRecords(true)
		if fix := self.current().fix; fix != nil && fix.read.failed {
			self.readFix(fix.passed)
		}
	})
}

// Makes one act, once, and only one at a time. The person's right to it is read
// anew first where admin is true: what the book says may be old.
func sidecarMailRecordsAct[T any](
	self *SidecarMailRecordsViewController,
	act string,
	key string,
	admin bool,
	write func(ctx context.Context) (T, error),
	done func(answer T, err error),
) {
	// a read on its way is of before it
	self.recordAsks.drop()
	self.checkWaits.drop()
	self.change(func(state *sidecarMailRecordsState) {
		state.act, state.actKey, state.task = act, key, sidecarMailTask{state: SidecarMailTaskRunning}
		state.read.refreshing = false
		state.checking = false
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (T, error) {
		if admin {
			var none T
			allowed, err := self.source.readMailAdmin(ctx)
			if err != nil {
				return none, sidecarMailNotDone(err)
			}
			if !allowed {
				return none, &sidecarMailRefusal{code: SidecarMailErrorRecordsRole}
			}
		}
		return write(ctx)
	}, func(answer T, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.change(func(state *sidecarMailRecordsState) {
			state.task = sidecarMailTaskOf(err)
		})
		done(answer, err)
	})
}
