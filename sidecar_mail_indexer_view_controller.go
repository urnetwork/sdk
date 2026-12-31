//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_indexer_view_controller.go -- the mail indexer (DESIGN-UI.md B10
// and B11): how one is set up where none stands, and the one that stands, with
// its machine, its month, its keeper, who searches with it, and Stop.
//
// Whether one stands decides which of the two shows, and only an answer decides
// it: while that is not known nothing offers another, which a person could buy.
//
// An enclave is bought in the plan sheets (sidecar_compute_plans_launch.go) and a
// cloud's machine made in its own wizard: this says only which ways there are.
//
// What changes an enclave is reviewed first. The device says what it would do,
// the person confirms that review by its number, and the device is given back the
// review as it came. A review is confirmed once.

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The ways to have an indexer, or to get at the mail without one
// (SidecarMailIndexerOption.Id), in the order they show. Keep these untyped so
// gomobile exports them on every app platform.
const (
	// the always-on computer that receives the network's mail holds its storage
	SidecarMailIndexerComputer = "computer"
	// a machine in the person's own cloud
	SidecarMailIndexerCloud = "cloud"
	// an enclave of URnetwork's sellers: the enclave sheet, which has the prices
	SidecarMailIndexerSellers = "sellers"
	// pair this device with the one that has the mail
	SidecarMailIndexerPair = "pair"
	// move the mail to another device
	SidecarMailIndexerMove = "move"
)

// What a review is of (SidecarMailIndexerReview.Kind). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailIndexerStop   = "stop"
	SidecarMailIndexerDelete = "delete"
	SidecarMailIndexerKeeper = "keeper"
	// it may read this member's mailbox, or no longer
	SidecarMailIndexerMailbox = "mailbox"
)

// Why a review cannot be confirmed as it is (SidecarMailIndexerReview.ErrorId),
// beside the core's codes. Keep these untyped so gomobile exports them on every
// app platform.
const (
	// it changed since it was shown, and is to be reviewed again
	SidecarMailErrorIndexerChanged = "indexer_changed"
	// the provider's disclosure is to be read and accepted first
	SidecarMailErrorIndexerDisclosure = "indexer_disclosure"
	// the device cannot be the keeper
	SidecarMailErrorIndexerKeeper = "indexer_keeper"
	// the balance does not pay for the month: open the credits' sheet
	SidecarMailErrorIndexerUnfunded = "indexer_unfunded"
	// it was done, and another device is still to follow: the grant is not read
	// yet, the mailbox not withdrawn yet, or the machine not removed yet
	SidecarMailErrorIndexerPending = "indexer_pending"
)

// Called when the indexer's screen changed. Read GetSnapshot; the call says
// nothing more, and comes on a Go thread.
type SidecarMailIndexerListener interface {
	MailIndexerChanged()
}

// A way to set one up.
type SidecarMailIndexerOption struct {
	// a SidecarMailIndexer* way
	Id string `json:"id"`
}

type SidecarMailIndexerOptionList struct {
	exportedList[*SidecarMailIndexerOption]
}

func NewSidecarMailIndexerOptionList() *SidecarMailIndexerOptionList {
	return &SidecarMailIndexerOptionList{
		exportedList: *newExportedList[*SidecarMailIndexerOption](),
	}
}

// The computer that can hold the network's storage.
type SidecarMailStoreOffer struct {
	Read *SidecarReadState `json:"read"`
	// what SetUpStore is given, "" while it is not known
	SidecarId string `json:"sidecar_id"`
	Name      string `json:"name"`
	FreeBytes int64  `json:"free_bytes"`
	// what became of it. A refused or unknown one is read again, never sent again
	Task *SidecarMailTask `json:"task"`
}

// An enclave that is the indexer.
type SidecarMailIndexerMachine struct {
	EnclaveId string `json:"enclave_id"`
	Name      string `json:"name"`
	// requested, provisioning, running, stopping, stopped, failed or another of
	// the core's; "" for one it could not say, which is never running
	State string `json:"state"`
	// it runs as far as is known, and does not answer
	Unreachable bool `json:"unreachable"`
	// person, run, balance or loss; "" for none
	StopCause string `json:"stop_cause"`
	Shape     string `json:"shape"`
	Provider  string `json:"provider"`
	Label     string `json:"label"`
	Badge     string `json:"badge"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// its tier is off, by the person or the network: it gets no new work
	TierOff bool `json:"tier_off"`
	// the provider's one line, always shown with the machine; "" for none read
	Disclosure string `json:"disclosure"`
	// 0 for not known. A month is 720 hours, as the reserve counts it
	HourNanoUsd  int64 `json:"hour_nano_usd"`
	MonthNanoUsd int64 `json:"month_nano_usd"`
	// the device that keeps it, "" for none
	KeeperId   string `json:"keeper_id"`
	KeeperName string `json:"keeper_name"`
	// the month set aside for it ends then; 0 for none, or none read
	ReservedUntilMillis int64 `json:"reserved_until_millis"`
	// the next month is set aside too. With ReserveKnown false neither is said
	ReserveRenews bool `json:"reserve_renews"`
	ReserveKnown  bool `json:"reserve_known"`
	// what became of the last change of it
	Task *SidecarMailTask `json:"task"`
}

type SidecarMailIndexerMachineList struct {
	exportedList[*SidecarMailIndexerMachine]
}

func NewSidecarMailIndexerMachineList() *SidecarMailIndexerMachineList {
	return &SidecarMailIndexerMachineList{
		exportedList: *newExportedList[*SidecarMailIndexerMachine](),
	}
}

// A device that answers searches.
type SidecarMailIndexerSearch struct {
	SidecarId string `json:"sidecar_id"`
	Name      string `json:"name"`
	// online, unreachable or busy; "" for not known
	State string `json:"state"`
	// a device of the person's own, which is asked without a question
	Own bool `json:"own"`
	// whose it is otherwise, and whether the person let it be asked
	MemberId string `json:"member_id"`
	Member   string `json:"member"`
	Allowed  bool   `json:"allowed"`
	// what became of the last answer to that
	Task *SidecarMailTask `json:"task"`
}

type SidecarMailIndexerSearchList struct {
	exportedList[*SidecarMailIndexerSearch]
}

func NewSidecarMailIndexerSearchList() *SidecarMailIndexerSearchList {
	return &SidecarMailIndexerSearchList{
		exportedList: *newExportedList[*SidecarMailIndexerSearch](),
	}
}

// What the device says it would do. Confirm takes its Number.
type SidecarMailIndexerReview struct {
	// 0 until the device answered
	Number int64 `json:"number"`
	// a SidecarMailIndexer* review
	Kind      string `json:"kind"`
	EnclaveId string `json:"enclave_id"`
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	// Where it is given the mailbox: who can read the mail there, a
	// SidecarMailReaders* value, by this review's own provider. The app says it
	// above Confirm, whatever the notice says
	Readers string `json:"readers"`
	Label   string `json:"label"`
	Shape   string `json:"shape"`
	// it is given the mailbox, or a keeper; false takes it away
	On       bool   `json:"on"`
	KeeperId string `json:"keeper_id"`
	// the core's own words for a keeper, in English only; "" for none
	Terms             string `json:"terms"`
	CommitmentKnown   bool   `json:"commitment_known"`
	CommitmentNanoUsd int64  `json:"commitment_nano_usd"`
	DisclosureVersion int64  `json:"disclosure_version"`
	CanConfirm        bool   `json:"can_confirm"`
	// why there is no review, or it cannot be confirmed; "" for no reason
	ErrorId string `json:"error_id"`
	// what became of the confirmation
	Task *SidecarMailTask `json:"task"`
}

type SidecarMailIndexerSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarMailIndexer* value (sidecar_mail_desk_data.go): none shows the
	// ways to set one up, standing the one there is, unknown Retry alone
	Indexer string `json:"indexer"`
	// a SidecarBurnerAsk* value where none stands: who can set one up
	Ask string `json:"ask"`
	// Where the network keeps its own storage and no app can make a computer its
	// store: mail then arrives at any hour only on an always-on computer of its own
	// that runs ur, with mail turned on, and the page says so, but not beside a
	// paired computer that has the mail and answers. A SidecarBurnerAsk* value: SidecarBurnerAskSetUp for an Owner, SidecarBurnerAskOwner for anybody
	// else, whom the page tells that an Owner can set it up, in place of Ask
	ComputerAsk string `json:"computer_ask"`
	// Mail is off for the whole network, which is why nothing of a mail computer can be
	// read: said in place of everything below, and of what Read says. Who can turn it
	// on, a SidecarBurnerAsk* value: SidecarBurnerAskSetUp for an Owner or an Admin,
	// whose button opens OpenMailRecordsViewController, SidecarBurnerAskAdmin for
	// anybody else, "" while the role isn't known. MailTurnedOff where an Owner or
	// Admin had turned it off, and it was on before
	MailOff       bool   `json:"mail_off"`
	MailOffAsk    string `json:"mail_off_ask"`
	MailTurnedOff bool   `json:"mail_turned_off"`

	// the ways, all known at once so none moves: with OptionsRead content alone
	OptionsRead *SidecarReadState             `json:"options_read"`
	Options     *SidecarMailIndexerOptionList `json:"options"`
	// nil where this device cannot offer it
	Store *SidecarMailStoreOffer `json:"store"`

	// the device that has the mail where this one does not, "" for this one or not
	// known
	Receiver           string `json:"receiver"`
	ReceiverOnline     bool   `json:"receiver_online"`
	OfflineSinceMillis int64  `json:"offline_since_millis"`
	// this device receives mail, and it answers
	Receiving bool `json:"receiving"`
	Serving   bool `json:"serving"`
	// it cannot
	ReceiverProblem bool `json:"receiver_problem"`
	// It asked a person to let it receive: the approval that waits, "" for none.
	// ReceiverRefused where they said no, after which it asks no more until mail is
	// turned on here again
	ReceiverApprovalId string `json:"receiver_approval_id"`
	ReceiverRefused    bool   `json:"receiver_refused"`
	// When the permission to receive ends, 0 where it has no end: until mail is
	// turned off here, the device is removed or an admin takes it back. OffHere
	// where mail was turned off on this device, though the network has it
	ReceiveEndMillis int64 `json:"receive_end_millis"`
	OffHere          bool  `json:"off_here"`
	StorageFull      bool  `json:"storage_full"`
	// the domains mail is received for, and the inboxes in them
	Domains    *StringList `json:"domains"`
	InboxCount int         `json:"inbox_count"`

	// the enclaves that are the indexer: none where a computer is, with
	// MachineRead content or empty
	MachineRead *SidecarReadState              `json:"machine_read"`
	Machines    *SidecarMailIndexerMachineList `json:"machines"`
	// What every member is told of the cloud computer that receives the network's
	// mail, nil where there is none: always shown, whoever set it up
	Notice *SidecarMailIndexerNotice `json:"notice"`
	// a SidecarMailSaved* value, and that its switch works now: it is never turned on
	// before it is known who can read the mail there. Where SavedMail is "", taking the
	// mailbox away goes by CanChange
	SavedMail    string `json:"saved_mail"`
	CanShareMail bool   `json:"can_share_mail"`
	// what is shown is as the device has it, so its acts work
	CanChange bool `json:"can_change"`
	// what became of the last grant of this member's mailbox, or its withdrawal
	MailboxTask *SidecarMailTask `json:"mailbox_task"`
	// who answers searches. A device that is not told says so by its read, which is
	// then unavailable, never by an empty list
	SearchRead *SidecarReadState             `json:"search_read"`
	Search     *SidecarMailIndexerSearchList `json:"search"`

	// what is to be confirmed, nil for nothing
	Review *SidecarMailIndexerReview `json:"review"`
}

// A saved enclave that reads mail, as the core lists it.
type sidecarDeskMachine struct {
	enclaveId   string
	name        string
	state       string
	unreachable bool
	stopCause   string
	shape       string
	provider    string
	label       string
	badge       string
	tierId      string
	tierOff     bool
	disclosure  string
	hourNanoUsd int64
	keeperId    string
}

// The month set aside for an enclave.
type sidecarDeskReserve struct {
	enclaveId       string
	periodEndMillis int64
	renews          bool
	open            bool
}

type sidecarDeskSearchIndexer struct {
	sidecarId string
	name      string
	state     string
	own       bool
	memberId  string
	member    string
	allowed   bool
}

// Whether this device can make a computer the network's storage, and whether that storage is its devices' own today.
type sidecarDeskStoreSetup struct {
	allowed bool
	own     bool
	// a seller has a computer that may receive this network's mail, and this person
	// may rent it
	seller bool
}

// The computer that can hold the storage.
type sidecarDeskStore struct {
	sidecarId string
	name      string
	freeBytes int64
}

// What to review of an enclave.
type sidecarDeskIndexerAct struct {
	kind      string
	enclaveId string
	name      string
	on        bool
	// the device asked to keep it
	keeperId string
}

// The core's answer to it, which alone confirms it.
type sidecarDeskIndexerReview struct {
	act               sidecarDeskIndexerAct
	name              string
	provider          string
	label             string
	shape             string
	eligible          bool
	terms             string
	commitmentKnown   bool
	commitmentNanoUsd int64
	disclosureVersion int64
	needsDisclosure   bool
	origin            any
}

type sidecarMailIndexerSource interface {
	sidecarIndexerNoticeSource
	readStatus(ctx context.Context) (*sidecarDeskStatus, error)
	// Whether this device can make a computer the network's storage: a Community
	// network's Owner with none, once the devices' files can move there. And
	// whether the network keeps its own storage, on its devices: an error while
	// that isn't known, since what may be offered hangs on it.
	canSetUpStore(ctx context.Context) (sidecarDeskStoreSetup, error)
	readStore(ctx context.Context) (*sidecarDeskStore, error)
	// Exactly the computer that was shown.
	setStore(ctx context.Context, sidecarId string) error
	readMachines(ctx context.Context) ([]*sidecarDeskMachine, error)
	readReserves(ctx context.Context) ([]*sidecarDeskReserve, error)
	// Sets the month aside, or gives it back: whether the balance paid for it.
	setReserve(ctx context.Context, enclaveId string, on bool) (funded bool, err error)
	readSearchIndexers(ctx context.Context) ([]*sidecarDeskSearchIndexer, error)
	allowSearch(ctx context.Context, memberId string, allow bool) error
	// Changes nothing.
	reviewIndexer(ctx context.Context, act sidecarDeskIndexerAct) (*sidecarDeskIndexerReview, error)
	// Exactly the review, after the person's confirmation.
	confirmIndexer(ctx context.Context, review *sidecarDeskIndexerReview) error
}

// The mailbox's own key among the tasks: no id is "".
const sidecarMailIndexerMailboxTask = ""

type sidecarMailIndexerSettings struct {
	View *sidecarViewSettings
	// The hours a month has, as a reserve counts them: 720.
	MonthHourCount int64
	// How often what shows is read again, since no source tells when an enclave
	// changed: 60 s.
	RefreshInterval time.Duration
	// Whether an enclave of URnetwork's sellers may be among the ways: the one switch
	// of it for every app. It is shown only where a seller has one now for this person
	// (sidecarDeskStoreSetup.seller), which the core says by its own switch
	// EnclaveSettings.IndexerMail and the seller's machines.
	SellersOffered bool
}

func defaultSidecarMailIndexerSettings() *sidecarMailIndexerSettings {
	return &sidecarMailIndexerSettings{
		View:            defaultSidecarViewSettings(),
		MonthHourCount:  720,
		RefreshInterval: 60 * time.Second,
		SellersOffered:  true,
	}
}

type sidecarMailIndexerState struct {
	read    sidecarRead
	status  *sidecarDeskStatus
	indexer string

	bookRead    sidecarRead
	book        *sidecarDeskBook
	bookCurrent bool

	// whether a store can be set up here, and whether the network's storage is its
	// devices' own
	allowRead    sidecarRead
	storeAllowed bool
	storeOwn     bool
	// whether a seller's enclave may be one of the ways, and that a seller has one
	sellersOffered bool
	sellerReady    bool
	storeRead      sidecarRead
	store          *sidecarDeskStore
	storeTask      sidecarMailTask

	machineRead sidecarRead
	machines    []*sidecarDeskMachine
	// nil until read
	reserves    []*sidecarDeskReserve
	reserveRead bool
	searchRead  sidecarRead
	search      []*sidecarDeskSearchIndexer
	// nil for none, or not read yet
	notice *sidecarDeskIndexerNotice
	// by enclave id, by member id, and the mailbox's
	tasks map[string]sidecarMailTask

	review       *sidecarDeskIndexerReview
	reviewNumber int64
	reviewError  string
	reviewTask   sidecarMailTask
}

// The mail indexer's screen. Its methods return at once and are safe for
// concurrent use.
type SidecarMailIndexerViewController struct {
	*sidecarView[sidecarMailIndexerState]
	source   sidecarMailIndexerSource
	desk     *sidecarMailDesk
	settings *sidecarMailIndexerSettings

	// the view's goroutine's own
	storeReader   *sidecarReader[sidecarMailIndexerState, *sidecarDeskStore]
	machineReader *sidecarReader[sidecarMailIndexerState, []*sidecarDeskMachine]
	searchReader  *sidecarReader[sidecarMailIndexerState, []*sidecarDeskSearchIndexer]
	statusAsks    sidecarViewAsks
	statusReadAt  time.Time
	refreshWaits  sidecarViewAsks
	allowAsks     sidecarViewAsks
	allowReadAt   time.Time
	reserveAsks   sidecarViewAsks
	noticeAsks    sidecarViewAsks
	reviewAsks    sidecarViewAsks
	sends         sidecarViewSends
}

func newSidecarMailIndexerViewController(
	ctx context.Context,
	source sidecarMailIndexerSource,
	desk *sidecarMailDesk,
	settings *sidecarMailIndexerSettings,
) *SidecarMailIndexerViewController {
	self := &SidecarMailIndexerViewController{
		source:   source,
		desk:     desk,
		settings: settings,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailIndexerState{
		indexer: SidecarMailIndexerLoading, sellersOffered: settings.SellersOffered,
	}, sidecarViewHooks[sidecarMailIndexerState]{
		member: desk.source,
		left: func(state *sidecarMailIndexerState) {
			state.read.hidden = SidecarReadNotAllowed
			state.indexer = SidecarMailIndexerUnknown
			state.notice = nil
		},
		start: self.start,
		forget: func(state *sidecarMailIndexerState) {
			// what was to be confirmed is reviewed again by the one who comes back
			state.closeReview()
		},
	})
	self.storeReader = &sidecarReader[sidecarMailIndexerState, *sidecarDeskStore]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailIndexerState) *sidecarRead { return &state.storeRead },
		read:   source.readStore,
		set: func(state *sidecarMailIndexerState, store *sidecarDeskStore) bool {
			state.store = store
			return false
		},
	}
	self.machineReader = &sidecarReader[sidecarMailIndexerState, []*sidecarDeskMachine]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailIndexerState) *sidecarRead { return &state.machineRead },
		read:   source.readMachines,
		set: func(state *sidecarMailIndexerState, machines []*sidecarDeskMachine) bool {
			state.machines = machines
			return len(machines) == 0
		},
	}
	self.searchReader = &sidecarReader[sidecarMailIndexerState, []*sidecarDeskSearchIndexer]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailIndexerState) *sidecarRead { return &state.searchRead },
		read:   source.readSearchIndexers,
		set: func(state *sidecarMailIndexerState, indexers []*sidecarDeskSearchIndexer) bool {
			state.search = nil
			if sidecarSearchIndexersTold(indexers) {
				state.search = indexers
			}
			return state.search == nil
		},
	}
	return self
}

// Whether a list says who answers searches. A device that is not told gets an
// empty one, and one that names a device twice, or without a name, says nothing
// certain of any.
func sidecarSearchIndexersTold(indexers []*sidecarDeskSearchIndexer) bool {
	ids := map[string]bool{}
	for _, indexer := range indexers {
		if indexer.sidecarId == "" || strings.TrimSpace(indexer.name) == "" || ids[indexer.sidecarId] {
			return false
		}
		ids[indexer.sidecarId] = true
	}
	return len(indexers) != 0
}

func (self *SidecarMailIndexerViewController) AddListener(listener SidecarMailIndexerListener) Sub {
	return self.listen(listener.MailIndexerChanged)
}

// Reads what failed again, or everything where nothing did.
func (self *SidecarMailIndexerViewController) Refresh() {
	self.do(func() {
		if self.desk.current().bookRead.failed {
			self.desk.retry()
		}
		self.readAll(true)
	})
}

// The person confirmed that the computer that shows holds the network's storage.
// sidecarId is the one it was drawn with.
func (self *SidecarMailIndexerViewController) SetUpStore(sidecarId string) {
	sidecarId = idTextOf(sidecarId)
	self.do(func() {
		state := self.current()
		if state.store == nil || state.store.sidecarId != sidecarId || !state.canSetUpStore() {
			return
		}
		self.change(func(state *sidecarMailIndexerState) {
			state.storeTask = sidecarMailTask{state: SidecarMailTaskRunning}
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.setStore(ctx, sidecarId)
		}, func(answered bool, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.change(func(state *sidecarMailIndexerState) {
				state.storeTask = sidecarMailTaskOf(err)
				// the next one is read anew, whatever became of this
				state.store = nil
				state.storeRead = sidecarRead{}
			})
			self.readAll(false)
		})
	})
}

// Asks the device what stopping the enclave, or deleting it, would do.
func (self *SidecarMailIndexerViewController) ReviewStop(enclaveId string) {
	enclaveId = idTextOf(enclaveId)
	self.reviewMachine(enclaveId, sidecarDeskIndexerAct{kind: SidecarMailIndexerStop})
}

func (self *SidecarMailIndexerViewController) ReviewDelete(enclaveId string) {
	enclaveId = idTextOf(enclaveId)
	self.reviewMachine(enclaveId, sidecarDeskIndexerAct{kind: SidecarMailIndexerDelete})
}

// Asks what it means that the device keeps the enclave; "" for no keeper.
func (self *SidecarMailIndexerViewController) ReviewKeeper(enclaveId string, sidecarId string) {
	enclaveId = idTextOf(enclaveId)
	sidecarId = idTextOf(sidecarId)
	self.reviewMachine(enclaveId, sidecarDeskIndexerAct{kind: SidecarMailIndexerKeeper, on: sidecarId != "", keeperId: sidecarId})
}

// Asks what it means that the indexer reads this member's mailbox, or that it no
// longer does. Every member may, also one whose device lists no enclave.
func (self *SidecarMailIndexerViewController) ReviewMailbox(on bool) {
	self.do(func() {
		state := self.current()
		task := state.tasks[sidecarMailIndexerMailboxTask]
		if state.canReviewMailbox(on) && !task.running() {
			self.review(sidecarDeskIndexerAct{kind: SidecarMailIndexerMailbox, on: on})
		}
	})
}

func (self *SidecarMailIndexerViewController) reviewMachine(enclaveId string, act sidecarDeskIndexerAct) {
	self.do(func() {
		state := self.current()
		machine := state.machine(enclaveId)
		task := state.tasks[enclaveId]
		if machine == nil || !state.canChange() || task.running() {
			return
		}
		act.enclaveId = enclaveId
		act.name = machine.name
		self.review(act)
	})
}

func (self *SidecarMailIndexerViewController) review(act sidecarDeskIndexerAct) {
	self.change(func(state *sidecarMailIndexerState) {
		state.closeReview()
		state.review = &sidecarDeskIndexerReview{act: act, name: act.name}
	})
	sidecarViewAsk(self.sidecarView, &self.reviewAsks, func(ctx context.Context) (*sidecarDeskIndexerReview, error) {
		return self.source.reviewIndexer(ctx, act)
	}, func(review *sidecarDeskIndexerReview, err error) {
		self.change(func(state *sidecarMailIndexerState) {
			switch {
			case err != nil:
				state.reviewError = sidecarMailErrorIdOf(err)
				if state.reviewError == "" {
					state.reviewError = SidecarMailErrorIndexerChanged
				}
				return
			case review.act != act:
				state.reviewError = SidecarMailErrorIndexerChanged
				return
			case act.kind == SidecarMailIndexerKeeper && !review.eligible:
				state.reviewError = SidecarMailErrorIndexerKeeper
			case act.kind == SidecarMailIndexerMailbox && act.on && !sidecarMailReadersKnown(review.provider):
				// the person couldn't be told who reads the mail there
				state.reviewError = SidecarMailErrorIndexerChanged
			case act.on && review.needsDisclosure:
				state.reviewError = SidecarMailErrorIndexerDisclosure
			}
			state.reviewNumber += 1
			state.review = review
		})
	})
}

// The person confirmed the review with number.
func (self *SidecarMailIndexerViewController) Confirm(number int64) {
	self.do(func() {
		state := self.current()
		review := state.review
		if !state.canConfirm() || state.reviewNumber != number {
			return
		}
		key := review.act.enclaveId
		if review.act.kind == SidecarMailIndexerMailbox {
			key = sidecarMailIndexerMailboxTask
		}
		setTask := func(task sidecarMailTask) {
			self.change(func(state *sidecarMailIndexerState) {
				if state.review == review {
					// spent, whatever becomes of it
					state.reviewTask = task
				}
				state.setTask(key, task)
			})
		}
		setTask(sidecarMailTask{state: SidecarMailTaskRunning})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.confirmIndexer(ctx, review)
		}, func(answered bool, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			setTask(sidecarMailTaskOf(err))
			self.readAll(false)
		})
	})
}

// Leaves the review. One that was confirmed goes on, and its enclave says what
// became of it.
func (self *SidecarMailIndexerViewController) CloseReview() {
	self.do(func() {
		self.reviewAsks.drop()
		self.change(func(state *sidecarMailIndexerState) {
			state.closeReview()
		})
	})
}

// Sets the enclave's next month aside, or gives what is left back.
func (self *SidecarMailIndexerViewController) SetReserve(enclaveId string, on bool) {
	enclaveId = idTextOf(enclaveId)
	self.do(func() {
		state := self.current()
		task := state.tasks[enclaveId]
		if state.machine(enclaveId) == nil || !state.canChange() || !state.reserveRead || task.running() {
			return
		}
		self.setTask(enclaveId, sidecarMailTask{state: SidecarMailTaskRunning})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return self.source.setReserve(ctx, enclaveId, on)
		}, func(funded bool, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			task := sidecarMailTaskOf(err)
			if err == nil && !funded {
				task = sidecarMailTask{state: SidecarMailTaskRefused, errorId: SidecarMailErrorIndexerUnfunded}
			}
			self.setTask(enclaveId, task)
			self.readReserves()
		})
	})
}

// Lets another member's devices be asked when this person searches, or not.
func (self *SidecarMailIndexerViewController) AllowSearch(memberId string, allow bool) {
	memberId = idTextOf(memberId)
	self.do(func() {
		state := self.current()
		task := state.tasks[memberId]
		if memberId == "" || task.running() || state.searchRead.failed || !slices.ContainsFunc(state.search, func(indexer *sidecarDeskSearchIndexer) bool {
			return !indexer.own && indexer.memberId == memberId && indexer.allowed != allow
		}) {
			return
		}
		self.setTask(memberId, sidecarMailTask{state: SidecarMailTaskRunning})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.allowSearch(ctx, memberId, allow)
		}, func(answered bool, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.setTask(memberId, sidecarMailTaskOf(err))
			self.searchReader.ask(false)
		})
	})
}

func (self *SidecarMailIndexerViewController) setTask(key string, task sidecarMailTask) {
	self.change(func(state *sidecarMailIndexerState) {
		state.setTask(key, task)
	})
}

func (self *SidecarMailIndexerViewController) start() {
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.takeBook()
	self.readAll(false)
}

func (self *SidecarMailIndexerViewController) followDesk() {
	before := self.current().book
	self.takeBook()
	if before != nil && before != self.current().book {
		// who may do what, and whether an indexer stands, can have changed with it
		self.readAll(false)
	}
}

func (self *SidecarMailIndexerViewController) takeBook() {
	desk := self.desk.current()
	self.change(func(state *sidecarMailIndexerState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		state.bookCurrent = desk.bookCurrent
	})
}

// Reads whether one stands, then what its screen shows. asked is whether the
// person asked.
func (self *SidecarMailIndexerViewController) readAll(asked bool) {
	self.refreshWaits.drop()
	self.change(func(state *sidecarMailIndexerState) {
		state.read.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.statusAsks, self.source.readStatus, func(status *sidecarDeskStatus, err error) {
		now := time.Now()
		self.change(func(state *sidecarMailIndexerState) {
			if err != nil {
				state.read.fail(err, self.statusReadAt)
				return
			}
			sidecarReadAnswered(state, func(state *sidecarMailIndexerState) *sidecarRead { return &state.read }, now, func() bool {
				state.status = status
				state.indexer = status.indexer
				if state.notice != nil {
					// it is set up, and in a Team it begins a day later
					state.indexer = SidecarMailIndexerStanding
				}
				return false
			})
		})
		if err == nil {
			self.statusReadAt = now
			switch self.current().indexer {
			case SidecarMailIndexerNone:
				self.readAllowed(asked)
			case SidecarMailIndexerStanding:
				self.readStanding(asked)
			}
			self.readNotice(false)
		}
		sidecarViewAsk(self.sidecarView, &self.refreshWaits, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, self.settings.RefreshInterval)
		}, func(passed bool, err error) {
			if err == nil {
				self.readAll(false)
			}
		})
	})
}

func (self *SidecarMailIndexerViewController) readStanding(asked bool) {
	self.machineReader.ask(asked)
	self.searchReader.ask(asked)
	self.readReserves()
}

// Reads what every member is told, as this device has it, and then again once the
// computer was asked: the notice waits for nobody's answer. What can't be read
// leaves the last one.
func (self *SidecarMailIndexerViewController) readNotice(ask bool) {
	sidecarViewAsk(self.sidecarView, &self.noticeAsks, func(ctx context.Context) (*sidecarDeskIndexerNotice, error) {
		return self.source.readIndexerNotice(ctx, ask)
	}, func(notice *sidecarDeskIndexerNotice, err error) {
		if err != nil {
			return
		}
		stood := self.current().indexer == SidecarMailIndexerStanding
		self.change(func(state *sidecarMailIndexerState) {
			state.notice = notice
			if notice != nil && state.read.hidden == "" {
				state.indexer = SidecarMailIndexerStanding
			}
		})
		if notice == nil {
			return
		}
		if !stood {
			self.readStanding(false)
		}
		if !ask {
			self.readNotice(true)
		}
	})
}

// Reads whether a computer can hold the storage, and which.
func (self *SidecarMailIndexerViewController) readAllowed(asked bool) {
	self.change(func(state *sidecarMailIndexerState) {
		state.allowRead.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.allowAsks, self.source.canSetUpStore, func(setup sidecarDeskStoreSetup, err error) {
		now := time.Now()
		self.change(func(state *sidecarMailIndexerState) {
			if err != nil {
				state.allowRead.fail(err, self.allowReadAt)
				return
			}
			sidecarReadAnswered(state, func(state *sidecarMailIndexerState) *sidecarRead { return &state.allowRead }, now, func() bool {
				state.storeAllowed, state.storeOwn, state.sellerReady = setup.allowed, setup.own, setup.seller
				return false
			})
		})
		if err != nil {
			return
		}
		self.allowReadAt = now
		task := self.current().storeTask
		if setup.allowed && !task.running() {
			self.storeReader.ask(asked)
		}
	})
}

func (self *SidecarMailIndexerViewController) readReserves() {
	sidecarViewAsk(self.sidecarView, &self.reserveAsks, self.source.readReserves, func(reserves []*sidecarDeskReserve, err error) {
		self.change(func(state *sidecarMailIndexerState) {
			state.reserveRead = err == nil
			state.reserves = reserves
		})
	})
}

func (self *sidecarMailIndexerState) closeReview() {
	self.review = nil
	self.reviewError = ""
	self.reviewTask = sidecarMailTask{}
}

func (self *sidecarMailIndexerState) setTask(key string, task sidecarMailTask) {
	tasks := map[string]sidecarMailTask{}
	for each, other := range self.tasks {
		tasks[each] = other
	}
	tasks[key] = task
	self.tasks = tasks
}

func (self *sidecarMailIndexerState) machine(enclaveId string) *sidecarDeskMachine {
	for _, machine := range self.machines {
		if machine.enclaveId == enclaveId {
			return machine
		}
	}
	return nil
}

// The machines are as the device has them.
func (self *sidecarMailIndexerState) canChange() bool {
	return self.indexer == SidecarMailIndexerStanding && !self.read.failed && !self.read.offline &&
		self.machineRead.answered && !self.machineRead.failed && !self.machineRead.offline
}

// A member's mailbox can be given once the notice says who can read the mail there, also
// by the one who set it up. Machines in a cloud of the network's own need none, since no
// seller is there.
func (self *sidecarMailIndexerState) canShareMail() bool {
	if self.notice != nil {
		return self.knowsSavedMail() && sidecarMailReadersKnown(self.notice.Provider)
	}
	return self.canChange() && len(self.machines) != 0 && !slices.ContainsFunc(self.machines, func(machine *sidecarDeskMachine) bool {
		return !sidecar.EnclaveCloudKnown(machine.provider)
	})
}

// The notice says how this member's saved mail stands, and it is as the device has it.
func (self *sidecarMailIndexerState) knowsSavedMail() bool {
	return self.notice != nil && self.notice.savedMail != "" && !self.read.failed && !self.read.offline && self.read.hidden == ""
}

// Taking the mailbox away asks for less: whoever reads it there, it can be ended.
func (self *sidecarMailIndexerState) canReviewMailbox(on bool) bool {
	return self.canShareMail() || !on && (self.knowsSavedMail() || self.canChange() && len(self.machines) != 0)
}

func (self *sidecarMailIndexerState) canConfirm() bool {
	if self.review == nil || self.review.origin == nil || self.reviewError != "" || self.reviewTask.state != SidecarMailTaskNone {
		return false
	}
	if self.review.act.kind == SidecarMailIndexerMailbox {
		return self.canReviewMailbox(self.review.act.on)
	}
	return self.canChange()
}

func (self *sidecarMailIndexerState) canSetUpStore() bool {
	return self.standing() == SidecarMailIndexerNone && self.storeAllowed && self.storeRead.answered && !self.storeRead.failed &&
		!self.storeRead.offline && !self.storeTask.running()
}

// Whether one stands, as far as may be said: that there is none, only while the
// last read said so.
func (self *sidecarMailIndexerState) standing() string {
	switch {
	case self.read.hidden != "":
		return SidecarMailIndexerUnknown
	case self.indexer != SidecarMailIndexerStanding && (self.read.failed || self.read.offline):
		return SidecarMailIndexerUnknown
	}
	return self.indexer
}

// Who can set one up, by a book read since it last changed.
func (self *sidecarMailIndexerState) ask() string {
	if self.standing() != SidecarMailIndexerNone || self.book == nil || !self.bookCurrent {
		return SidecarBurnerAskNone
	}
	return self.book.indexerAsk()
}

// Mail is off for the network, by the last word there is of it. A mailbox that the network
// has not is the same word, whatever read met it.
func (self *sidecarMailIndexerState) mailOff() bool {
	if self.read.hidden == SidecarReadNotAllowed || self.placeMode() == sidecarDeskPlaceElsewhere {
		return false
	}
	if self.status != nil && self.status.off || self.placeMode() == sidecarDeskPlaceOff {
		return true
	}
	return self.book != nil && self.book.unavailable[sidecarDeskPartAddresses] == sidecarMailErrorNoMailbox
}

// See SidecarMailIndexerSnapshot.MailOffAsk.
func (self *sidecarMailIndexerState) mailOffAsk() string {
	return self.book.indexerAsk()
}

func (self *sidecarMailIndexerState) owner() bool {
	return slices.ContainsFunc(self.book.people, func(person *sidecarDeskPerson) bool {
		return person.me && person.role == "owner"
	})
}

// Where the network's mail is, "" where it isn't known.
func (self *sidecarMailIndexerState) placeMode() string {
	if self.book == nil || self.book.place == nil {
		return ""
	}
	return self.book.place.mode
}

// Whether the network's mail is on a device of its own, or would be: its storage is its devices'.
func (self *sidecarMailIndexerState) community() bool {
	mode := self.placeMode()
	return self.storeAllowed || self.storeOwn || mode == sidecarDeskPlaceElsewhere || mode == sidecarDeskPlacePaired
}

// See SidecarMailIndexerSnapshot.ComputerAsk. Not while the mail's place couldn't be read, nor where a device has the mail
// already: one this device isn't paired with is the way, and a paired one that answers may be that computer.
func (self *sidecarMailIndexerState) computerAsk() string {
	ask := self.ask()
	if ask == SidecarBurnerAskNone || !self.allowRead.answered || !self.storeOwn || self.storeAllowed || self.book.misses(sidecarDeskPartPlace) {
		return SidecarBurnerAskNone
	}
	if mode := self.placeMode(); mode == sidecarDeskPlaceElsewhere || mode == sidecarDeskPlacePaired && self.book.place.receiverOnline {
		return SidecarBurnerAskNone
	}
	if self.owner() {
		return SidecarBurnerAskSetUp
	}
	return SidecarBurnerAskOwner
}

// The ways, and the read they are of.
func (self *sidecarMailIndexerState) options() (ids []string, read sidecarRead) {
	read = self.allowRead
	if self.ask() == SidecarBurnerAskAdmin && read.hidden == SidecarReadNotAllowed {
		// the page tells this member whom to ask, which says why already
		read = sidecarRead{answered: true}
	}
	switch {
	case self.standing() != SidecarMailIndexerNone:
		return nil, sidecarRead{}
	case !read.answered:
		return nil, read
	case self.book == nil:
		return nil, self.bookRead
	case self.book.misses(sidecarDeskPartPlace):
		return nil, sidecarRead{failed: true, errorId: self.book.unavailable[sidecarDeskPartPlace]}
	}
	elsewhere := self.placeMode() == sidecarDeskPlaceElsewhere
	community := self.community()
	if self.ask() == SidecarBurnerAskSetUp {
		if self.storeAllowed {
			ids = append(ids, SidecarMailIndexerComputer)
		}
		if !community || self.storeAllowed {
			// where the devices keep the storage, only the computer that holds it receives mail, and none in a cloud can
			// before files can move there (owner decision 1481)
			ids = append(ids, SidecarMailIndexerCloud)
		}
		if !community && self.sellersOffered && self.sellerReady {
			// no seller has a disk that outlives the enclave, which a store needs
			ids = append(ids, SidecarMailIndexerSellers)
		}
	}
	if elsewhere {
		ids = append(ids, SidecarMailIndexerPair)
	}
	if community && self.ask() == SidecarBurnerAskSetUp && self.owner() {
		ids = append(ids, SidecarMailIndexerMove)
	}
	return ids, read
}

func (self *sidecarMailIndexerState) reserveOf(enclaveId string) (reserve *sidecarDeskReserve, known bool) {
	if !self.reserveRead {
		return nil, false
	}
	for _, each := range self.reserves {
		if each.enclaveId == enclaveId && each.open {
			if reserve != nil {
				// two say it: neither is certain
				return nil, false
			}
			reserve = each
		}
	}
	return reserve, true
}

// GetSnapshot is the screen as it is now.
func (self *SidecarMailIndexerViewController) GetSnapshot() *SidecarMailIndexerSnapshot {
	state, version, _ := self.since(0)
	options, optionsRead := state.options()
	mailboxTask := state.tasks[sidecarMailIndexerMailboxTask]
	snapshot := &SidecarMailIndexerSnapshot{
		Version:     version,
		Read:        state.read.snapshot(),
		Indexer:     state.standing(),
		Ask:         state.ask(),
		ComputerAsk: state.computerAsk(),
		OptionsRead: optionsRead.snapshot(),
		Options:     NewSidecarMailIndexerOptionList(),
		MailboxTask: mailboxTask.snapshot(),
		Domains:     NewStringList(),
		MachineRead: state.machineRead.snapshot(),
		Machines:    NewSidecarMailIndexerMachineList(),
		CanChange:   state.canChange(),
		SearchRead:  state.searchSnapshot(),
		Search:      NewSidecarMailIndexerSearchList(),
	}
	if state.mailOff() {
		snapshot.MailOff, snapshot.MailOffAsk = true, state.mailOffAsk()
		snapshot.MailTurnedOff = state.status != nil && state.status.turnedOff
	}
	if state.read.hidden != "" {
		return snapshot
	}
	for _, id := range options {
		snapshot.Options.Add(&SidecarMailIndexerOption{Id: id})
	}
	if state.storeAllowed && snapshot.Ask == SidecarBurnerAskSetUp {
		snapshot.Store = state.storeOffer()
	}
	if status := state.status; status != nil {
		snapshot.Receiving = status.receiving
		snapshot.Serving = status.serving
		snapshot.ReceiverProblem = status.receiverProblem
		snapshot.ReceiverApprovalId = status.receiverApprovalId
		snapshot.ReceiverRefused = status.receiverRefused
		snapshot.ReceiveEndMillis, snapshot.OffHere = status.receiveEndMillis, status.offHere
		snapshot.StorageFull = status.storageFull
	}
	if book := state.book; book != nil {
		if place := book.place; place != nil {
			snapshot.Receiver = sidecarMailLine(place.receiver)
			snapshot.ReceiverOnline = place.receiverOnline
			snapshot.OfflineSinceMillis = place.offlineSinceMillis
		}
		domains := map[string]bool{}
		for _, address := range book.addresses {
			_, domain, ok := strings.Cut(strings.ToLower(address.address), "@")
			if ok && address.known {
				snapshot.InboxCount += 1
				domains[domain] = true
			}
		}
		names := []string{}
		for domain := range domains {
			names = append(names, domain)
		}
		slices.Sort(names)
		for _, domain := range names {
			snapshot.Domains.Add(domain)
		}
	}
	for _, machine := range state.machines {
		snapshot.Machines.Add(self.machineOf(state, machine))
	}
	for _, indexer := range state.search {
		task := state.tasks[indexer.memberId]
		row := &SidecarMailIndexerSearch{
			SidecarId: indexer.sidecarId, Name: sidecarMailLine(indexer.name), Own: indexer.own, MemberId: indexer.memberId,
			Member: sidecarMailLine(indexer.member), Allowed: indexer.allowed, Task: task.snapshot(),
		}
		switch indexer.state {
		case "online", "unreachable", "busy":
			row.State = indexer.state
		}
		snapshot.Search.Add(row)
	}
	if state.notice != nil {
		snapshot.Notice = state.notice.snapshot()
		snapshot.SavedMail = state.notice.savedMail
	}
	snapshot.CanShareMail = state.canReviewMailbox(snapshot.SavedMail != SidecarMailSavedShared) && !mailboxTask.running()
	snapshot.Review = state.reviewSnapshot()
	return snapshot
}

// An answer that names nobody is of a device that is not told, not of none.
func (self *sidecarMailIndexerState) searchSnapshot() *SidecarReadState {
	if self.searchRead.answered && self.search == nil {
		return (&sidecarRead{hidden: SidecarReadUnavailable}).snapshot()
	}
	return self.searchRead.snapshot()
}

func (self *sidecarMailIndexerState) storeOffer() *SidecarMailStoreOffer {
	offer := &SidecarMailStoreOffer{Read: self.storeRead.snapshot(), Task: self.storeTask.snapshot()}
	if self.store != nil {
		offer.SidecarId = self.store.sidecarId
		offer.Name = sidecarMailLine(self.store.name)
		offer.FreeBytes = self.store.freeBytes
	}
	return offer
}

func (self *SidecarMailIndexerViewController) machineOf(state *sidecarMailIndexerState, machine *sidecarDeskMachine) *SidecarMailIndexerMachine {
	task := state.tasks[machine.enclaveId]
	row := &SidecarMailIndexerMachine{
		EnclaveId: machine.enclaveId, Name: sidecarMailLine(machine.name), Unreachable: machine.unreachable, StopCause: machine.stopCause,
		Shape: machine.shape, Provider: machine.provider, Label: sidecarMailLine(machine.label), Badge: machine.badge,
		TierId: machine.tierId, TierOff: machine.tierOff,
		Disclosure: machine.disclosure, KeeperId: machine.keeperId, Task: task.snapshot(),
	}
	if machine.state != "unavailable" {
		row.State = machine.state
	}
	if 0 < machine.hourNanoUsd && machine.hourNanoUsd <= math.MaxInt64/self.settings.MonthHourCount {
		row.HourNanoUsd = machine.hourNanoUsd
		row.MonthNanoUsd = machine.hourNanoUsd * self.settings.MonthHourCount
	}
	for _, indexer := range state.search {
		if machine.keeperId != "" && indexer.sidecarId == machine.keeperId {
			row.KeeperName = sidecarMailLine(indexer.name)
		}
	}
	reserve, known := state.reserveOf(machine.enclaveId)
	row.ReserveKnown = known
	if reserve != nil {
		row.ReserveRenews = reserve.renews
		if machine.state == "running" {
			row.ReservedUntilMillis = reserve.periodEndMillis
		}
	}
	return row
}

func (self *sidecarMailIndexerState) reviewSnapshot() *SidecarMailIndexerReview {
	review := self.review
	if review == nil {
		return nil
	}
	snapshot := &SidecarMailIndexerReview{
		Kind: review.act.kind, EnclaveId: review.act.enclaveId, Name: sidecarMailLine(review.name), Provider: review.provider,
		Label: sidecarMailLine(review.label), Shape: review.shape, On: review.act.on, KeeperId: review.act.keeperId,
		Terms: review.terms, CommitmentKnown: review.commitmentKnown, CommitmentNanoUsd: review.commitmentNanoUsd,
		DisclosureVersion: review.disclosureVersion, CanConfirm: self.canConfirm(), ErrorId: self.reviewError, Task: self.reviewTask.snapshot(),
	}
	if review.act.kind == SidecarMailIndexerMailbox && review.act.on {
		snapshot.Readers = sidecarMailReadersOf(review.provider)
	}
	if review.origin != nil {
		snapshot.Number = self.reviewNumber
	}
	return snapshot
}
