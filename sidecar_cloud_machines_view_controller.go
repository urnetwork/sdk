//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_machines_view_controller.go -- the machines in the person's own
// cloud that this device manages, and the one that is open (DESIGN-UI.md CL10).
//
// A machine is started, stopped, resized or deleted by the key this device
// keeps. One the network's store is on is deleted only with the person's explicit
// word for the store too.

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarCloudMachinesViewListener interface {
	CloudMachinesViewChanged()
}

// What was asked (SidecarCloudMachinesSnapshot.ActId).
const (
	SidecarCloudMachineActNone   = ""
	SidecarCloudMachineActSignIn = "sign_in"
	SidecarCloudMachineActStart  = "start"
	SidecarCloudMachineActStop   = "stop"
	SidecarCloudMachineActResize = "resize"
	SidecarCloudMachineActDelete = "delete"
	SidecarCloudMachineActForget = "forget"
)

// How the last act went (SidecarCloudMachinesSnapshot.NoticeId).
const (
	SidecarCloudMachineNoticeNone = ""
	// NoticeErrorId and NoticeText say why
	SidecarCloudMachineNoticeRefused  = "refused"
	SidecarCloudMachineNoticeSignedIn = "signed_in"
	SidecarCloudMachineNoticeResized  = "resized"
	SidecarCloudMachineNoticeDeleted  = "deleted"
	// it is off the list. No cloud was asked, so one that still runs goes on costing
	// money there
	SidecarCloudMachineNoticeForgotten = "forgotten"
	// it may have been done: what is shown once read again says
	SidecarCloudMachineNoticeCheck = "check"
)

type SidecarCloudMachineList struct {
	exportedList[*SidecarCloudMachine]
}

func NewSidecarCloudMachineList() *SidecarCloudMachineList {
	return &SidecarCloudMachineList{
		exportedList: *newExportedList[*SidecarCloudMachine](),
	}
}

// The page as it is now.
type SidecarCloudMachinesSnapshot struct {
	Version  int64                    `json:"version"`
	Read     *SidecarReadState        `json:"read"`
	Machines *SidecarCloudMachineList `json:"machines"`
	// how many of Machines are unfinished enclaves, which stand first: what a page
	// elsewhere says in one line
	UnfinishedCount int `json:"unfinished_count"`
	// how many only a removed device wrote down (SidecarCloudMachine.IsUnchecked)
	UncheckedCount int `json:"unchecked_count"`

	// the machine that is open, nil for none or until it is read, with how its
	// read went
	Machine     *SidecarCloudMachine `json:"machine"`
	MachineKey  string               `json:"machine_key"`
	MachineRead *SidecarReadState    `json:"machine_read"`
	// this device keeps no key for it, or the cloud took it away: SignInHere
	NeedsSignIn bool `json:"needs_sign_in"`
	// this app has a browser to sign in with to the cloud of the machine that is
	// open, or to one of them
	CanSignIn bool `json:"can_sign_in"`
	// the page of the sign-in that runs, in the person's own browser (a
	// SidecarSignInPage* id): in a desktop app alone, which OpenSignInPageAgain is for
	SignInPageId string `json:"sign_in_page_id"`

	// the sizes it can have, and the size and disk that Price is of: at first
	// those it has. The disk only grows
	SizeIds   *StringList        `json:"size_ids"`
	SizeId    string             `json:"size_id"`
	DiskGib   int64              `json:"disk_gib"`
	Price     *SidecarCloudPrice `json:"price"`
	PriceRead *SidecarReadState  `json:"price_read"`
	// the price is of another size or disk than it has: Resize
	CanResize bool `json:"can_resize"`

	// the cloud refused this device when it was asked to delete the machine that is
	// open, or that machine was never finished and this device can't look for it:
	// offer DeleteRemoved, as "I've already deleted it in the cloud's console"
	CanDeleteRemoved bool `json:"can_delete_removed"`

	// the start of the enclave that is open waits for the page of the privacy tiers
	// (SidecarModelTiersViewController), which is to be shown over this one. Once it is
	// accepted the start goes on by itself. CancelStart is Not now
	NeedsTiers bool `json:"needs_tiers"`

	ActId         string `json:"act_id"`
	NoticeId      string `json:"notice_id"`
	NoticeErrorId string `json:"notice_error_id"`
	NoticeText    string `json:"notice_text"`

	// what the machine that was deleted left in the person's cloud, with NoticeId
	// deleted: empty where nothing is. One that Costs may go on costing money, so
	// its page is to be opened
	Left *SidecarCloudPartList `json:"left"`
	// the network still names the deleted machine as its mail computer: an Owner or
	// Admin takes that back before another one can be set up
	LeftIndexer bool `json:"left_indexer"`
	// the cloud that Left, LeftIndexer and a delete refused with CLOUD_LEFT speak of,
	// "" without one of them: the deleted machine is in no list any more
	LeftCloudId string `json:"left_cloud_id"`
	// the machine that is open costs nothing any more and its delete waits:
	// FinishDelete
	CanFinishDelete bool `json:"can_finish_delete"`
	// FinishDelete opens Google's sign-in first
	FinishSignsIn bool `json:"finish_signs_in"`
	// the sign-in waits for the link in AWS's console, which a person can hand in
	// themselves: SetConsoleLink. LinkErrorId is console_link after another link
	CanPasteLink bool   `json:"can_paste_link"`
	LinkErrorId  string `json:"link_error_id"`
}

// Where the controller reads and acts. An error that is not a
// *sidecarCloudRefusal says that what became of an act is not known. Safe for
// concurrent use.
type sidecarCloudMachinesViewSource interface {
	sidecarModelTiersNeed
	reading(ctx context.Context) (*sidecarCloudSetupReading, error)
	signInCloudIds() []string
	machines(ctx context.Context) ([]*SidecarCloudMachine, error)
	machine(ctx context.Context, key string) (*SidecarCloudMachine, error)
	price(ctx context.Context, choice SidecarCloudChoice, services []string) (*sidecarCloudPriced, error)
	// signs in to the cloud a machine is in; errSidecarCloudLeft when they left it.
	// paged as signIn's
	signInTo(ctx context.Context, key string, paged func(open func() bool, opened bool)) error
	start(ctx context.Context, key string) error
	stop(ctx context.Context, key string) error
	resize(ctx context.Context, key string, sizeId string, diskGib int64) error
	// deletes a machine, and answers what the cloud kept. removed takes one off the
	// network's record that the person deleted in the cloud's own console, where the
	// cloud lets this device in no more
	erase(ctx context.Context, key string, withStore bool, removed bool) (*sidecarCloudErased, error)
	// hands the sign-in that waits for it the link of AWS's console, false for
	// another link and where none waits
	takeConsoleLink(link string) bool
	// takes one off the list that only a removed device wrote down, and touches no
	// cloud
	forget(ctx context.Context, key string) error
}

type sidecarCloudMachinesViewState struct {
	read     sidecarRead
	machines []*SidecarCloudMachine

	signInCloudIds []string
	signInPageId   string

	key         string
	machineRead sidecarRead
	machine     *SidecarCloudMachine
	needsSignIn bool
	// its start waits for the page of the privacy tiers
	needsTiers bool

	sizeIds      []string
	sizeId       string
	diskGib      int64
	priceRead    sidecarRead
	priced       *SidecarCloudPrice
	priceVersion int64

	actId         string
	noticeId      string
	noticeErrorId string
	noticeText    string
	// the cloud let this device in no more when it was to delete the machine open
	deleteShutOut bool
	// what the last delete left, until the notice is gone
	erased *sidecarCloudErased
	// the cloud of the machine that the last delete was for, until the notice is gone
	erasedCloudId string
	// the link handed in was another one
	linkErrorId string
}

func (self *sidecarCloudMachinesViewState) dropNotice() {
	self.noticeId, self.noticeErrorId, self.noticeText, self.erased, self.erasedCloudId, self.linkErrorId = "", "", "", nil, "", ""
}

func (self *sidecarCloudMachinesViewState) dropPrice() {
	self.priced, self.priceRead = nil, sidecarRead{}
}

func (self *sidecarCloudMachinesViewState) dropMachine() {
	self.key, self.machine, self.machineRead, self.needsSignIn, self.needsTiers = "", nil, sidecarRead{}, false, false
	self.sizeIds, self.sizeId, self.diskGib = nil, "", 0
	self.deleteShutOut = false
	self.dropPrice()
}

func (self *sidecarCloudMachinesViewState) canSignIn() bool {
	if self.machine == nil {
		return len(self.signInCloudIds) != 0
	}
	return slices.Contains(self.signInCloudIds, self.machine.CloudId)
}

func (self *sidecarCloudMachinesViewState) canResize() bool {
	machine := self.machine
	return machine != nil && self.priced != nil && (self.sizeId != machine.SizeId || self.diskGib != machine.DiskByteCount>>30)
}

type SidecarCloudMachinesViewController struct {
	*sidecarView[sidecarCloudMachinesViewState]
	source sidecarCloudMachinesViewSource

	// the goroutine's own
	reader *sidecarReader[sidecarCloudMachinesViewState, []*SidecarCloudMachine]
	open   sidecarViewAsks
	sizes  sidecarViewAsks
	prices sidecarViewAsks
	acts   sidecarViewSends
	// the wait for the page of the privacy tiers
	tierWaits sidecarViewAsks
	// ends the sign-in that runs, and opens its page again; nil when none does
	cancelSignIn   context.CancelFunc
	openSignInPage func() bool
}

func newSidecarCloudMachinesViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarCloudMachinesViewSource,
	settings *sidecarViewSettings,
) *SidecarCloudMachinesViewController {
	self := &SidecarCloudMachinesViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarCloudMachinesViewState{}, sidecarViewHooks[sidecarCloudMachinesViewState]{
		member: member,
		left: func(state *sidecarCloudMachinesViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.machineRead.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			self.refresh(false)
			self.waitTiers()
		},
	})
	self.reader = &sidecarReader[sidecarCloudMachinesViewState, []*SidecarCloudMachine]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCloudMachinesViewState) *sidecarRead { return &state.read },
		read:   source.machines,
		set: func(state *sidecarCloudMachinesViewState, machines []*SidecarCloudMachine) bool {
			state.machines = slices.Clone(machines)
			slices.SortStableFunc(state.machines, func(a *SidecarCloudMachine, b *SidecarCloudMachine) int {
				switch {
				case a.IsUnfinished == b.IsUnfinished:
					return 0
				case a.IsUnfinished:
					return -1
				}
				return 1
			})
			return len(machines) == 0
		},
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarCloudMachinesViewController) AddListener(listener SidecarCloudMachinesViewListener) Sub {
	return self.listen(listener.CloudMachinesViewChanged)
}

// Reads which clouds this device can sign in to now: the browser may have come or
// gone since the page last read it.
func (self *SidecarCloudMachinesViewController) readSignInClouds() {
	signInCloudIds := self.source.signInCloudIds()
	self.change(func(state *sidecarCloudMachinesViewState) { state.signInCloudIds = signInCloudIds })
}

func (self *SidecarCloudMachinesViewController) refresh(asked bool) {
	self.readSignInClouds()
	self.reader.ask(asked)
	self.readMachine(asked, 0)
}

// Reads the machines again, and the one that is open: the person's Retry or
// pull.
func (self *SidecarCloudMachinesViewController) Refresh() {
	self.do(func() { self.refresh(true) })
}

// Opens the machine of key, one of Machines or one a page elsewhere names.
func (self *SidecarCloudMachinesViewController) Open(key string) {
	self.do(func() {
		if key == "" || self.current().key == key || self.current().actId != "" {
			return
		}
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.dropNotice()
			state.dropMachine()
			state.key = key
			if i := slices.IndexFunc(state.machines, func(machine *SidecarCloudMachine) bool { return machine.Key == key }); 0 <= i {
				state.setMachine(state.machines[i])
			}
		})
		self.readMachine(false, 0)
	})
}

// Closes the machine that is open.
func (self *SidecarCloudMachinesViewController) CloseMachine() {
	self.do(func() {
		if self.current().actId != "" {
			return
		}
		self.open.drop()
		self.sizes.drop()
		self.prices.drop()
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.dropMachine()
			state.dropNotice()
		})
	})
}

// Whether a refusal goes away once this device has a key of its own again.
func sidecarCloudAsksSignIn(errorId string) bool {
	return errorId == SidecarCloudErrorSignIn || errorId == SidecarCloudErrorSignInEnded || errorId == SidecarCloudErrorAccessRemoved || errorId == SidecarCloudErrorOtherAccount
}

// How long a machine that is starting or stopping is left before it is read
// again.
const sidecarCloudMachineWait = 5 * time.Second

func (self *SidecarCloudMachinesViewController) readMachine(asked bool, wait time.Duration) {
	key := self.current().key
	if key == "" {
		return
	}
	self.change(func(state *sidecarCloudMachinesViewState) { state.machineRead.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.open, func(ctx context.Context) (*SidecarCloudMachine, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		return self.source.machine(ctx, key)
	}, func(machine *SidecarCloudMachine, err error) {
		now := time.Now()
		self.change(func(state *sidecarCloudMachinesViewState) {
			// what is known of a machine can be read without the key that an act was refused for
			state.needsSignIn = sidecarCloudAsksSignIn(state.noticeErrorId)
			if refusal, ok := err.(*sidecarCloudRefusal); ok {
				state.needsSignIn = state.needsSignIn || sidecarCloudAsksSignIn(refusal.id)
			}
			if err != nil {
				state.machineRead.fail(sidecarCloudReadErr(err), time.Time{})
				return
			}
			sidecarReadAnswered(state, func(state *sidecarCloudMachinesViewState) *sidecarRead { return &state.machineRead }, now, func() bool {
				state.setMachine(machine)
				return false
			})
		})
		if err != nil || machine.IsUnchecked {
			return
		}
		if self.current().sizeIds == nil {
			self.readSizes()
		}
		if self.current().priced == nil {
			self.askPrice(false)
		}
		switch machine.StateId {
		case SidecarCloudMachineStarting, SidecarCloudMachineStopping:
			self.readMachine(false, sidecarCloudMachineWait)
		}
	})
}

// Shows machine as it was read. The size and disk the person set stand.
func (self *sidecarCloudMachinesViewState) setMachine(machine *SidecarCloudMachine) {
	if last := self.machine; last == nil || self.sizeId == last.SizeId && self.diskGib == last.DiskByteCount>>30 {
		if self.sizeId != machine.SizeId || self.diskGib != machine.DiskByteCount>>30 {
			self.dropPrice()
		}
		self.sizeId, self.diskGib = machine.SizeId, machine.DiskByteCount>>30
	}
	self.machine = machine
}

// Reads the sizes that the machine's cloud has for its kind.
func (self *SidecarCloudMachinesViewController) readSizes() {
	sidecarViewAsk(self.sidecarView, &self.sizes, self.source.reading, func(reading *sidecarCloudSetupReading, err error) {
		if err != nil {
			return
		}
		offers, err := sidecarCloudOffersOf(reading.listed, SidecarCloudForAny)
		if err != nil {
			return
		}
		self.change(func(state *sidecarCloudMachinesViewState) {
			if state.machine == nil {
				return
			}
			for _, offer := range offers {
				if offer.CloudId == state.machine.CloudId && offer.kind(state.machine.KindId) != nil {
					state.sizeIds = offer.SizeIds.getAll()
				}
			}
		})
	})
}

func (self *SidecarCloudMachinesViewController) askPrice(settle bool) {
	self.prices.drop()
	state := self.current()
	machine := state.machine
	if machine == nil {
		return
	}
	choice := SidecarCloudChoice{
		CloudId: machine.CloudId, KindId: machine.KindId, RegionId: machine.RegionId, SizeId: state.sizeId, DiskGib: state.diskGib,
	}
	if !choice.whole() || choice.DiskGib < machine.DiskByteCount>>30 {
		return
	}
	self.change(func(state *sidecarCloudMachinesViewState) { state.priceRead.begin(!settle) })
	sidecarViewAsk(self.sidecarView, &self.prices, func(ctx context.Context) (*sidecarCloudPriced, error) {
		if settle {
			if err := sidecarViewWait(ctx, sidecarCloudTypingWait); err != nil {
				return nil, err
			}
		}
		return self.source.price(ctx, choice, nil)
	}, func(priced *sidecarCloudPriced, err error) {
		now := time.Now()
		self.change(func(state *sidecarCloudMachinesViewState) {
			if err != nil {
				state.dropPrice()
				state.priceRead.fail(sidecarCloudReadErr(err), time.Time{})
				return
			}
			state.priceVersion += 1
			sidecarReadAnswered(state, func(state *sidecarCloudMachinesViewState) *sidecarRead { return &state.priceRead }, now, func() bool {
				state.priced = &priced.price
				return false
			})
		})
	})
}

// Sets the size and disk to price for the machine that is open. The disk only
// grows.
func (self *SidecarCloudMachinesViewController) SetSize(sizeId string, diskGib int64) {
	self.do(func() {
		state := self.current()
		if state.machine == nil || state.actId != "" || !slices.Contains(state.sizeIds, sizeId) && sizeId != state.machine.SizeId ||
			state.sizeId == sizeId && state.diskGib == diskGib {
			return
		}
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.dropNotice()
			state.dropPrice()
			state.sizeId, state.diskGib = sizeId, diskGib
		})
		self.askPrice(true)
	})
}

// Runs one act on the machine that is open, and reads it again.
func (self *SidecarCloudMachinesViewController) act(key string, actId string, doneId string, act func(ctx context.Context) error) {
	self.actThen(key, actId, doneId, act, func() {})
}

// act, with ended run before its answer shows; false where it did not begin.
func (self *SidecarCloudMachinesViewController) actThen(key string, actId string, doneId string, act func(ctx context.Context) error, ended func()) bool {
	state := self.current()
	if state.machine == nil && actId != SidecarCloudMachineActSignIn || state.key != key || state.actId != "" {
		return false
	}
	self.open.drop()
	self.change(func(state *sidecarCloudMachinesViewState) {
		state.dropNotice()
		state.actId = actId
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, act(ctx)
	}, func(_ bool, err error) {
		ended()
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.actId = ""
			refusal, refused := err.(*sidecarCloudRefusal)
			switch {
			case err == nil:
				state.noticeId = doneId
				if actId == SidecarCloudMachineActDelete || actId == SidecarCloudMachineActForget {
					state.machines = slices.DeleteFunc(slices.Clone(state.machines), func(machine *SidecarCloudMachine) bool { return machine.Key == key })
					state.dropMachine()
				}
				if actId == SidecarCloudMachineActResize {
					// what is read next is what it has
					state.machine = nil
				}
			case err == errSidecarCloudLeft:
			case errors.Is(err, errSidecarModelTiersNeeded):
				state.needsTiers = true
			case refused:
				state.noticeId, state.noticeErrorId, state.noticeText = SidecarCloudMachineNoticeRefused, refusal.id, sidecarShownText(refusal.text)
				state.needsSignIn = state.needsSignIn || sidecarCloudAsksSignIn(refusal.id)
				if actId == SidecarCloudMachineActDelete {
					// of one that was never finished nobody but the person may know whether anything is there
					state.deleteShutOut = refusal.id == SidecarCloudErrorAccessRemoved ||
						refusal.id == SidecarCloudErrorSignIn && state.machine != nil && state.machine.IsUnfinished
				}
			default:
				state.noticeId = SidecarCloudMachineNoticeCheck
			}
		})
		self.reader.ask(false)
		self.readMachine(false, 0)
		self.waitTiers()
	})
	return true
}

// Signs in to the machine's cloud on this device, which then keeps a key of its
// own for it.
func (self *SidecarCloudMachinesViewController) SignInHere(key string) {
	self.do(func() {
		self.readSignInClouds()
		if !self.current().canSignIn() {
			self.change(func(state *sidecarCloudMachinesViewState) {
				state.noticeId, state.noticeErrorId = SidecarCloudMachineNoticeRefused, SidecarCloudErrorNoBrowser
			})
			return
		}
		if self.cancelSignIn != nil {
			return
		}
		left, paged, done := self.beginSignIn()
		if !self.actThen(key, SidecarCloudMachineActSignIn, SidecarCloudMachineNoticeSignedIn, func(ctx context.Context) error {
			return self.signInWithin(ctx, left, key, paged)
		}, done) {
			done()
		}
	})
}

// Leaves the sign-in that runs.
func (self *SidecarCloudMachinesViewController) CancelSignIn() {
	self.do(func() {
		if self.cancelSignIn != nil {
			self.cancelSignIn()
		}
	})
}

// Opens the page of the sign-in that runs once more, for a person who closed it or
// whose browser never showed it.
func (self *SidecarCloudMachinesViewController) OpenSignInPageAgain() {
	self.do(func() {
		if open := self.openSignInPage; open != nil {
			go func() {
				opened := open()
				self.do(func() {
					if self.openSignInPage != nil {
						self.change(func(state *sidecarCloudMachinesViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
					}
				})
			}()
		}
	})
}

// Starts the machine, which its cloud bills for. An enclave needs the page of the
// privacy tiers first (NeedsTiers).
func (self *SidecarCloudMachinesViewController) StartMachine(key string) {
	self.do(func() {
		if !self.current().needsTiers {
			self.start(key)
		}
	})
}

func (self *SidecarCloudMachinesViewController) start(key string) {
	machine := self.current().machine
	if machine == nil || machine.StateId != SidecarCloudMachineStopped {
		return
	}
	enclave := sidecarCloudIsEnclave(machine.KindId)
	if enclave && machine.TierOff {
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.dropNotice()
			state.noticeId, state.noticeErrorId = SidecarCloudMachineNoticeRefused, SidecarCloudErrorTierOff
		})
		return
	}
	self.act(key, SidecarCloudMachineActStart, SidecarCloudMachineNoticeNone, func(ctx context.Context) error {
		if enclave {
			if err := self.source.askModelTiers(ctx); err != nil {
				return err
			}
		}
		return self.source.start(ctx, key)
	})
}

// Goes on with a start that waits for the page, once it is accepted.
func (self *SidecarCloudMachinesViewController) waitTiers() {
	if !self.current().needsTiers {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.tierWaits, self.source.waitModelTiers, func(accepted bool, err error) {
		if state := self.current(); accepted && err == nil && state.needsTiers {
			self.change(func(state *sidecarCloudMachinesViewState) { state.needsTiers = false })
			self.start(state.key)
		}
	})
}

// Leaves a start that waits for the page of the privacy tiers.
func (self *SidecarCloudMachinesViewController) CancelStart() {
	self.do(func() {
		self.tierWaits.drop()
		self.change(func(state *sidecarCloudMachinesViewState) { state.needsTiers = false })
	})
}

// Stops the machine. The devices of a store that it holds work from what they
// keep.
func (self *SidecarCloudMachinesViewController) StopMachine(key string) {
	self.do(func() {
		if machine := self.current().machine; machine != nil && machine.StateId == SidecarCloudMachineRunning {
			self.act(key, SidecarCloudMachineActStop, SidecarCloudMachineNoticeNone, func(ctx context.Context) error { return self.source.stop(ctx, key) })
		}
	})
}

// Moves the machine to the size and disk that priceVersion priced. It stops for
// that.
func (self *SidecarCloudMachinesViewController) Resize(priceVersion int64) {
	self.do(func() {
		state := self.current()
		if !state.canResize() || state.priceVersion != priceVersion {
			return
		}
		self.act(state.key, SidecarCloudMachineActResize, SidecarCloudMachineNoticeResized, func(ctx context.Context) error {
			return self.source.resize(ctx, state.key, state.sizeId, state.diskGib)
		})
	})
}

// Deletes the machine and its disk. withStore is the person's explicit "Delete
// the store too", without which one that holds the network's store stands.
func (self *SidecarCloudMachinesViewController) Delete(key string, withStore bool) {
	self.do(func() { self.deleteWith(key, withStore, false) })
}

// Takes the machine off the list, once the person says that they deleted it in
// the cloud's own console. Only where CanDeleteRemoved offers it.
func (self *SidecarCloudMachinesViewController) DeleteRemoved(key string, withStore bool) {
	self.do(func() {
		if self.current().deleteShutOut {
			self.deleteWith(key, withStore, true)
		}
	})
}

func (self *SidecarCloudMachinesViewController) deleteWith(key string, withStore bool, removed bool) {
	machine := self.current().machine
	if machine == nil || machine.Key != key || self.current().actId != "" {
		return
	}
	if machine.IsUnchecked {
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.noticeId, state.noticeErrorId, state.noticeText = SidecarCloudMachineNoticeRefused, SidecarCloudErrorUnchecked, ""
		})
		return
	}
	if machine.HoldsStore && !withStore {
		self.change(func(state *sidecarCloudMachinesViewState) {
			state.noticeId, state.noticeErrorId, state.noticeText = SidecarCloudMachineNoticeRefused, SidecarCloudErrorHoldsStore, ""
		})
		return
	}
	self.erase(key, withStore, removed, false)
}

// Takes a machine that only a removed device wrote down (IsUnchecked) off the
// list, on every device, once the person confirmed that: it touches no cloud, and a
// machine that still runs goes on costing money.
func (self *SidecarCloudMachinesViewController) Forget(key string) {
	self.do(func() {
		if machine := self.current().machine; machine != nil && machine.Key == key && machine.IsUnchecked {
			self.act(key, SidecarCloudMachineActForget, SidecarCloudMachineNoticeForgotten, func(ctx context.Context) error { return self.source.forget(ctx, key) })
		}
	})
}

// The notice was seen.
func (self *SidecarCloudMachinesViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarCloudMachinesViewState) { state.dropNotice() })
	})
}

// The page now.
func (self *SidecarCloudMachinesViewController) GetSnapshot() *SidecarCloudMachinesSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, whole whatever the app holds: it has no list that is long.
func (self *SidecarCloudMachinesViewController) GetSnapshotSince(heldVersion int64) *SidecarCloudMachinesSnapshot {
	state, version, _ := self.since(heldVersion)
	snapshot := &SidecarCloudMachinesSnapshot{
		Version:          version,
		Read:             state.read.snapshot(),
		Machines:         NewSidecarCloudMachineList(),
		Machine:          state.machine,
		MachineKey:       state.key,
		MachineRead:      state.machineRead.snapshot(),
		NeedsSignIn:      state.needsSignIn,
		CanSignIn:        state.canSignIn(),
		SignInPageId:     state.signInPageId,
		SizeIds:          NewStringList(),
		SizeId:           state.sizeId,
		DiskGib:          state.diskGib,
		PriceRead:        state.priceRead.snapshot(),
		CanResize:        state.canResize() && state.actId == "",
		NeedsTiers:       state.needsTiers,
		CanDeleteRemoved: state.deleteShutOut && state.actId == "",
		ActId:            state.actId,
		NoticeId:         state.noticeId,
		NoticeErrorId:    state.noticeErrorId,
		NoticeText:       state.noticeText,
		Left:             NewSidecarCloudPartList(),
		CanFinishDelete:  state.machine != nil && state.machine.StateId == SidecarCloudMachineEmptied && state.actId == "",
		CanPasteLink:     sidecarCloudTakesLinks && state.actId == SidecarCloudMachineActSignIn && state.machine != nil && state.machine.CloudId == SidecarCloudAmazon,
		LinkErrorId:      state.linkErrorId,
	}
	snapshot.FinishSignsIn = snapshot.CanFinishDelete && state.machine.CloudId == SidecarCloudGoogle
	if state.erased != nil {
		snapshot.Left.addAll(state.erased.parts...)
		snapshot.LeftIndexer = state.erased.indexerStands
	}
	snapshot.LeftCloudId = sidecarCloudLeftIn(state.erasedCloudId, state.erased, state.noticeErrorId)
	snapshot.Machines.addAll(state.machines...)
	for _, machine := range state.machines {
		if machine.IsUnfinished {
			snapshot.UnfinishedCount += 1
		}
		if machine.IsUnchecked {
			snapshot.UncheckedCount += 1
		}
	}
	snapshot.SizeIds.addAll(state.sizeIds...)
	if state.priced != nil {
		price := *state.priced
		price.Version = state.priceVersion
		snapshot.Price = &price
	}
	return snapshot
}
