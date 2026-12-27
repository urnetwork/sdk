//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_setup_view_controller.go -- setting up a machine in the person's
// own cloud (DESIGN-UI.md CL1 to CL9): the cloud, the sign-in, what to make,
// where and how big with its price, the making, and what was made.
//
// The page is where StepId says, and Back goes to the step before. A price is of
// the choices shown and of no others, and Create makes what one price said: once
// for each price. A machine that is being made has its Key in the snapshot from
// the first step: the app keeps it, and opens the page with it after a restart,
// for the making goes on whether or not the page is there.
//
// The person's cloud sign-in stays in the sdk's core, or the daemon's. What the
// app is given is the project's name alone.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarCloudSetupViewListener interface {
	CloudSetupViewChanged()
}

// The step the page shows (SidecarCloudSetupSnapshot.StepId).
const (
	SidecarCloudSetupCloud = "cloud"
	// what Google will ask for, then the projects
	SidecarCloudSetupAccount = "account"
	SidecarCloudSetupKind    = "kind"
	SidecarCloudSetupPlace   = "place"
	SidecarCloudSetupMaking  = "making"
	SidecarCloudSetupDone    = "done"
)

// What was asked (SidecarCloudSetupSnapshot.ActId).
const (
	SidecarCloudSetupActNone = ""
	// Google's page is open
	SidecarCloudSetupActSignIn = "sign_in"
	// the project was picked: the sign-in ends
	SidecarCloudSetupActProject = "project"
	SidecarCloudSetupActCreate  = "create"
	SidecarCloudSetupActDelete  = "delete"
)

// How the last act went (SidecarCloudSetupSnapshot.NoticeId).
const (
	SidecarCloudSetupNoticeNone = ""
	// NoticeErrorId and NoticeText say why
	SidecarCloudSetupNoticeRefused = "refused"
	// the machine that failed was deleted with what it had
	SidecarCloudSetupNoticeDeleted = "deleted"
	// it may have been done: Refresh says
	SidecarCloudSetupNoticeCheck = "check"
)

// The most projects a snapshot has: a search finds the others.
const SidecarCloudProjectLimit = 100

// How long the choices stand before their price is read.
const sidecarCloudTypingWait = 300 * time.Millisecond

// A project of the person's at Google.
type SidecarCloudProject struct {
	Id   string `json:"id"`
	Name string `json:"name"`
	// Google said that billing is off: nothing can be made in it
	BillingOff bool `json:"billing_off"`
}

type SidecarCloudProjectList struct {
	exportedList[*SidecarCloudProject]
}

func NewSidecarCloudProjectList() *SidecarCloudProjectList {
	return &SidecarCloudProjectList{
		exportedList: *newExportedList[*SidecarCloudProject](),
	}
}

// What the person chose. "" and 0 are not chosen yet.
type SidecarCloudChoice struct {
	CloudId string `json:"cloud_id"`
	KindId  string `json:"kind_id"`
	// it holds the network's storage too
	StoreOn  bool   `json:"store_on"`
	RegionId string `json:"region_id"`
	SizeId   string `json:"size_id"`
	DiskGib  int64  `json:"disk_gib"`
}

// Whether there is enough to ask for a price.
func (self SidecarCloudChoice) whole() bool {
	return self.CloudId != "" && self.KindId != "" && self.RegionId != "" && self.SizeId != "" &&
		SidecarCloudDiskMinGib <= self.DiskGib && self.DiskGib <= SidecarCloudDiskMaxGib
}

// What the choices cost a month at the cloud's list prices, traffic not counted.
type SidecarCloudPrice struct {
	// Create names it
	Version int64 `json:"version"`
	// millionths of a US dollar, 0 where the cloud gave no price
	MonthlyMicros int64 `json:"monthly_micros"`
	MachineMicros int64 `json:"machine_micros"`
	DiskMicros    int64 `json:"disk_micros"`
	// the machine's own disks, and its public address
	BootDiskMicros int64 `json:"boot_disk_micros"`
	AddressMicros  int64 `json:"address_micros"`
	// the day of the cloud's prices, as 2026-12-24, "" where the cloud was asked now
	PricesDate string `json:"prices_date"`
	// the cloud's name for the machine
	MachineName string `json:"machine_name"`
	// tdx or sev-snp for an enclave, which says who vouches for it
	ConfidentialId string `json:"confidential_id"`
	PricedAtMillis int64  `json:"priced_at_millis"`
}

// The page as it is now.
type SidecarCloudSetupSnapshot struct {
	Version int64 `json:"version"`
	// the clouds'
	Read   *SidecarReadState `json:"read"`
	StepId string            `json:"step_id"`
	// Back goes somewhere
	CanGoBack bool                   `json:"can_go_back"`
	Offers    *SidecarCloudOfferList `json:"offers"`
	Choice    *SidecarCloudChoice    `json:"choice"`
	// the network has no store indexer, and what its devices hold can move to one: this machine can hold its storage
	CanHoldStore bool `json:"can_hold_store"`
	// this app has a browser to sign in to Google with
	CanSignIn bool `json:"can_sign_in"`
	// the page of the sign-in that runs, in the person's own browser (a
	// SidecarSignInPage* id): in a desktop app alone, which OpenSignInPageAgain is for
	SignInPageId string `json:"sign_in_page_id"`

	// Google's project once it is picked. AWS names an account as it is made
	AccountName string `json:"account_name"`
	// those the search finds, SidecarCloudProjectLimit at most, of ProjectCount.
	// ProjectsIn once Google answered
	Projects      *SidecarCloudProjectList `json:"projects"`
	ProjectCount  int32                    `json:"project_count"`
	ProjectsIn    bool                     `json:"projects_in"`
	ProjectSearch string                   `json:"project_search"`

	// where the kind chosen can be, with prices once CompareRegions read them
	Regions     *SidecarCloudRegionList `json:"regions"`
	RegionsRead *SidecarReadState       `json:"regions_read"`
	CanCompare  bool                    `json:"can_compare"`
	// the regions are being timed and priced
	Comparing bool `json:"comparing"`
	// nil until the choices have one
	Price     *SidecarCloudPrice `json:"price"`
	PriceRead *SidecarReadState  `json:"price_read"`

	ActId string `json:"act_id"`
	// the page of the privacy tiers (SidecarModelTiersViewController) is to be shown
	// over this one: nothing of the enclave was made yet. Once it is accepted, here or
	// on another device, the making goes on by itself. CancelCreate is Not now
	NeedsTiers bool `json:"needs_tiers"`
	// what is made, nil before Create
	Machine *SidecarCloudMachine  `json:"machine"`
	Makes   *SidecarCloudMakeList `json:"makes"`
	// the person's own AWS console is open for them to approve the stack
	WaitsForConsole bool `json:"waits_for_console"`
	// the machine waits in Pending approvals
	WaitsForApproval bool `json:"waits_for_approval"`
	// TryAgain goes on with the machine that failed
	CanTryAgain bool `json:"can_try_again"`
	// TryAgain and DeleteMade open Google's sign-in first
	SignsInFirst bool `json:"signs_in_first"`

	NoticeId      string `json:"notice_id"`
	NoticeErrorId string `json:"notice_error_id"`
	NoticeText    string `json:"notice_text"`

	// why Offers is empty (a SidecarCloudMissing* id), "" where a cloud is offered
	// for something else than the page was opened for, and before the clouds are read
	MissingId string `json:"missing_id"`
	// AWS's console waits for the person, who can hand in its link themselves:
	// SetConsoleLink. LinkErrorId is console_link after another link
	CanPasteLink bool   `json:"can_paste_link"`
	LinkErrorId  string `json:"link_error_id"`
	// what DeleteMade left in the person's cloud, with NoticeId deleted
	Left *SidecarCloudPartList `json:"left"`
	// the cloud that Left and a DeleteMade refused with CLOUD_LEFT speak of, "" without
	// one of them: Machine is gone after the delete
	LeftCloudId string `json:"left_cloud_id"`
}

// What the clouds' read answers.
type sidecarCloudSetupReading struct {
	listed []sidecarCloudListed
	// the network has no store indexer and its files can move to one, and what this device holds of its store
	canHoldStore   bool
	storeByteCount int64
	// the network's data is not hosted: its mail goes to the store indexer alone
	unhosted bool
}

// The projects of a Google sign-in, which one of them ends.
type sidecarCloudSignIn struct {
	id       string
	projects []*SidecarCloudProject
}

// A price as the source gives it, with what Create takes for it.
type sidecarCloudPriced struct {
	planId string
	price  SidecarCloudPrice
}

// A refusal of the cloud's, with the app's words for it by id.
type sidecarCloudRefusal struct {
	id   string
	text string
}

func (self *sidecarCloudRefusal) Error() string {
	return self.id
}

// Where the controller reads and acts. An error that is not a
// *sidecarCloudRefusal says that what became of an act is not known. Safe for
// concurrent use.
type sidecarCloudSetupViewSource interface {
	sidecarModelTiersNeed
	reading(ctx context.Context) (*sidecarCloudSetupReading, error)
	// the clouds this app can sign in to in a browser
	signInCloudIds() []string
	// opens Google's sign-in, which is the person's time, and answers the projects;
	// errSidecarCloudLeft when they left it. paged hears of a page in the person's own
	// browser, with what opens it again and whether it opened
	signIn(ctx context.Context, paged func(open func() bool, opened bool)) (*sidecarCloudSignIn, error)
	// drops a sign-in that was answered and left without a project
	leaveSignIn(signInId string)
	// ends a sign-in with a project, answering its name
	pickProject(ctx context.Context, signInId string, projectId string) (string, error)
	// whether the regions of a choice can be compared from here
	compares(choice SidecarCloudChoice) bool
	// what the machine costs in each of regionIds, with how far each is where this device can tell
	regions(ctx context.Context, choice SidecarCloudChoice, regionIds []string) ([]*SidecarCloudRegion, error)
	price(ctx context.Context, choice SidecarCloudChoice, services []string) (*sidecarCloudPriced, error)
	// makes what planId priced, telling each step, until the last. The making
	// itself does not end with ctx
	create(ctx context.Context, planId string, tell func(machine *SidecarCloudMachine)) error
	// goes on with one that was begun, as create
	resume(ctx context.Context, key string, tell func(machine *SidecarCloudMachine)) error
	// signs in to the cloud of one that was begun, as signIn
	signInTo(ctx context.Context, key string, paged func(open func() bool, opened bool)) error
	// deletes one that was begun, and answers what the cloud kept
	erase(ctx context.Context, key string, withStore bool, removed bool) (*sidecarCloudErased, error)
	// hands the sign-in that waits for it the link of AWS's console, false for
	// another link and where none waits
	takeConsoleLink(link string) bool
	// opens that sign-in's page once more
	openConsoleAgain()
}

type sidecarCloudSetupViewState struct {
	read           sidecarRead
	offers         []*SidecarCloudOffer
	canHoldStore   bool
	storeByteCount int64
	unhosted       bool
	// this build makes nothing in any cloud
	isTestVersion  bool
	signInCloudIds []string

	stepId string
	choice SidecarCloudChoice
	// the person typed the disk: it follows the store no more
	diskChosen bool

	accountName   string
	signIn        *sidecarCloudSignIn
	projectSearch string
	signInPageId  string

	regionsRead sidecarRead
	comparing   bool
	regions     []*SidecarCloudRegion
	compares    bool

	priceRead    sidecarRead
	priced       *sidecarCloudPriced
	priceVersion int64

	actId string
	// the plan that is made once the page of the privacy tiers is accepted, "" for none
	tiersPlanId string
	// the machine whose going on waits for it, "" for none
	tiersResumeKey string
	machine        *SidecarCloudMachine
	// what is done next with the machine needs a new sign-in
	signsInFirst bool
	// the link handed in was another one
	linkErrorId string
	// what the last delete left, until the notice is gone, and the cloud it was in
	erased        *sidecarCloudErased
	erasedCloudId string

	noticeId      string
	noticeErrorId string
	noticeText    string
}

func (self *sidecarCloudSetupViewState) offer() *SidecarCloudOffer {
	i := slices.IndexFunc(self.offers, func(offer *SidecarCloudOffer) bool { return offer.CloudId == self.choice.CloudId })
	if i < 0 {
		return nil
	}
	return self.offers[i]
}

func (self *sidecarCloudSetupViewState) kind() *SidecarCloudKind {
	if offer := self.offer(); offer != nil {
		return offer.kind(self.choice.KindId)
	}
	return nil
}

// The page of the privacy tiers is to be shown, for what waits for it.
func (self *sidecarCloudSetupViewState) needsTiers() bool {
	return self.tiersPlanId != "" || self.tiersResumeKey != ""
}

func (self *sidecarCloudSetupViewState) dropNotice() {
	self.noticeId, self.noticeErrorId, self.noticeText, self.linkErrorId, self.erased, self.erasedCloudId = "", "", "", "", nil, ""
}

func (self *sidecarCloudSetupViewState) dropRegions() {
	self.regions, self.regionsRead, self.comparing = nil, sidecarRead{}, false
}

func (self *sidecarCloudSetupViewState) dropPrice() {
	self.priced, self.priceRead = nil, sidecarRead{}
}

// Shows how an act that did not go as asked went.
func (self *sidecarCloudSetupViewState) refused(err error) {
	self.noticeId = SidecarCloudSetupNoticeCheck
	if refusal, ok := err.(*sidecarCloudRefusal); ok {
		self.noticeId, self.noticeErrorId, self.noticeText = SidecarCloudSetupNoticeRefused, refusal.id, sidecarShownText(refusal.text)
	}
}

// Whether errorId, which something about the machine was refused with, goes away with
// another sign-in in Google's page. AWS's own page is a part of the making.
func (self *sidecarCloudSetupViewState) asksSignIn(errorId string) bool {
	return self.machine != nil && self.machine.CloudId == SidecarCloudGoogle && sidecarCloudAsksSignIn(errorId)
}

// What a machine of the choices does for the network. One that holds the store
// receives its mail; where another holds it, mail stays there. An enclave gets no
// mail, which the core refuses to one in a person's own cloud
// (sidecar.ErrIndexerEnclaveMail): the network's mail stays where it is.
func (self *sidecarCloudSetupViewState) services() []string {
	switch {
	case self.choice.KindId == SidecarCloudKindAgentsEnclave:
		return nil
	case self.unhosted && !self.choice.StoreOn || self.choice.KindId == SidecarCloudKindIndexerEnclave:
		return []string{"mirror", "search"}
	}
	return []string{"mail", "mirror", "search"}
}

// The step before the one that is shown, "" for none.
func (self *sidecarCloudSetupViewState) backId() string {
	if self.actId != "" || self.machine != nil {
		return ""
	}
	switch self.stepId {
	case SidecarCloudSetupAccount:
		return SidecarCloudSetupCloud
	case SidecarCloudSetupKind:
		if self.choice.CloudId == SidecarCloudGoogle {
			return SidecarCloudSetupAccount
		}
		return SidecarCloudSetupCloud
	case SidecarCloudSetupPlace:
		return SidecarCloudSetupKind
	}
	return ""
}

type SidecarCloudSetupViewController struct {
	*sidecarView[sidecarCloudSetupViewState]
	source    sidecarCloudSetupViewSource
	purposeId string

	// the goroutine's own
	reader  *sidecarReader[sidecarCloudSetupViewState, *sidecarCloudSetupReading]
	compare sidecarViewAsks
	prices  sidecarViewAsks
	acts    sidecarViewSends
	// waits for the page of the privacy tiers
	tierWaits sidecarViewAsks
	// ends the browser's part of a sign-in, nil when none is open
	cancelSignIn context.CancelFunc
	// opens its page again, nil while none is open
	openSignInPage func() bool
	// the machine to go on with, "" for none
	resumeKey string
}

func newSidecarCloudSetupViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarCloudSetupViewSource,
	purposeId string,
	resumeKey string,
	settings *sidecarViewSettings,
) *SidecarCloudSetupViewController {
	self := &SidecarCloudSetupViewController{
		source:    source,
		purposeId: purposeId,
		resumeKey: resumeKey,
	}
	opening := sidecarCloudSetupViewState{stepId: SidecarCloudSetupCloud}
	if resumeKey != "" {
		opening.stepId = SidecarCloudSetupMaking
		opening.machine = &SidecarCloudMachine{Key: resumeKey, StateId: SidecarCloudMachineCreating}
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, opening, sidecarViewHooks[sidecarCloudSetupViewState]{
		member: member,
		left: func(state *sidecarCloudSetupViewState) {
			if signIn := state.signIn; signIn != nil {
				go self.source.leaveSignIn(signIn.id)
			}
			*state = sidecarCloudSetupViewState{stepId: SidecarCloudSetupCloud}
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			self.refresh(false)
			if key := self.resumeKey; key != "" {
				self.resumeKey = ""
				self.resume(key)
			} else if self.current().priced == nil {
				self.askPrice(false)
			}
			self.waitTiers()
		},
		// the comparison ends with the page, and waits for the person to ask again
		stop: func() {
			self.change(func(state *sidecarCloudSetupViewState) { state.comparing = false })
		},
	})
	self.reader = &sidecarReader[sidecarCloudSetupViewState, *sidecarCloudSetupReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCloudSetupViewState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarCloudSetupReading, error) {
			reading, err := self.source.reading(ctx)
			if err != nil {
				return nil, err
			}
			_, err = sidecarCloudOffersOf(reading.listed, self.purposeId)
			return reading, err
		},
		set: self.setReading,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarCloudSetupViewController) AddListener(listener SidecarCloudSetupViewListener) Sub {
	return self.listen(listener.CloudSetupViewChanged)
}

func (self *SidecarCloudSetupViewController) refresh(asked bool) {
	signInCloudIds := self.source.signInCloudIds()
	self.change(func(state *sidecarCloudSetupViewState) { state.signInCloudIds = signInCloudIds })
	self.reader.ask(asked)
}

// Reads the clouds again: the person's Retry or pull.
func (self *SidecarCloudSetupViewController) Refresh() {
	self.do(func() { self.refresh(true) })
}

func (self *SidecarCloudSetupViewController) setReading(state *sidecarCloudSetupViewState, reading *sidecarCloudSetupReading) bool {
	state.offers, _ = sidecarCloudOffersOf(reading.listed, self.purposeId)
	state.canHoldStore = reading.canHoldStore
	state.storeByteCount = reading.storeByteCount
	state.unhosted = reading.unhosted
	state.isTestVersion = len(reading.listed) == 0
	return len(state.offers) == 0
}

// Changes the choices, and drops what was read for others.
func (self *SidecarCloudSetupViewController) choose(choose func(state *sidecarCloudSetupViewState)) {
	if self.current().actId != "" || self.current().machine != nil {
		return
	}
	before := self.current().choice
	self.change(func(state *sidecarCloudSetupViewState) {
		state.dropNotice()
		state.tiersPlanId, state.tiersResumeKey = "", ""
		choose(state)
		choice := &state.choice
		choice.StoreOn = choice.StoreOn && state.canHoldStore && choice.KindId == SidecarCloudKindIndexer
		if !state.diskChosen {
			choice.DiskGib = SidecarCloudDiskMinGib
			if choice.StoreOn {
				choice.DiskGib = sidecarCloudDiskOf(state.storeByteCount)
			}
		}
	})
	now := self.current().choice
	if now == before {
		return
	}
	if now.CloudId != before.CloudId || now.KindId != before.KindId || now.SizeId != before.SizeId || now.DiskGib != before.DiskGib {
		self.compare.drop()
		self.change(func(state *sidecarCloudSetupViewState) { state.dropRegions() })
	}
	compares := self.source.compares(now)
	self.change(func(state *sidecarCloudSetupViewState) {
		state.dropPrice()
		state.compares = compares
	})
	self.askPrice(true)
}

// Reads the price of the choices once they are whole. One that is typed waits
// for the typing to end.
func (self *SidecarCloudSetupViewController) askPrice(settle bool) {
	self.prices.drop()
	state := self.current()
	if !state.choice.whole() || state.stepId != SidecarCloudSetupPlace || state.machine != nil || state.actId != "" {
		return
	}
	choice, services := state.choice, state.services()
	self.change(func(state *sidecarCloudSetupViewState) { state.priceRead.begin(!settle) })
	sidecarViewAsk(self.sidecarView, &self.prices, func(ctx context.Context) (*sidecarCloudPriced, error) {
		if settle {
			if err := sidecarViewWait(ctx, sidecarCloudTypingWait); err != nil {
				return nil, err
			}
		}
		return self.source.price(ctx, choice, services)
	}, func(priced *sidecarCloudPriced, err error) {
		now := time.Now()
		self.change(func(state *sidecarCloudSetupViewState) {
			if err != nil {
				state.dropPrice()
				state.priceRead.fail(sidecarCloudReadErr(err), time.Time{})
				return
			}
			state.priceVersion += 1
			sidecarReadAnswered(state, func(state *sidecarCloudSetupViewState) *sidecarRead { return &state.priceRead }, now, func() bool {
				state.priced = priced
				return false
			})
		})
	})
}

// A refusal as a read's error, with the app's words for it.
func sidecarCloudReadErr(err error) error {
	if refusal, ok := err.(*sidecarCloudRefusal); ok {
		if refusal.id == SidecarCloudErrorNotOffered || refusal.id == SidecarCloudErrorNotReleased {
			return &sidecarReadError{state: SidecarReadUnavailable, id: refusal.id}
		}
		return &sidecarReadError{id: refusal.id}
	}
	return err
}

// Chooses a cloud. Google is signed in to first; AWS asks for that as the
// machine is made.
func (self *SidecarCloudSetupViewController) ChooseCloud(cloudId string) {
	self.do(func() {
		state := self.current()
		if state.stepId != SidecarCloudSetupCloud ||
			!slices.ContainsFunc(state.offers, func(offer *SidecarCloudOffer) bool { return offer.CloudId == cloudId }) {
			return
		}
		if signIn := state.signIn; signIn != nil && state.choice.CloudId != cloudId {
			self.source.leaveSignIn(signIn.id)
		}
		self.choose(func(state *sidecarCloudSetupViewState) {
			if state.choice.CloudId != cloudId {
				state.choice, state.diskChosen = SidecarCloudChoice{CloudId: cloudId}, false
				state.accountName, state.signIn, state.projectSearch = "", nil, ""
			}
			state.stepId = SidecarCloudSetupKind
			if cloudId == SidecarCloudGoogle && state.accountName == "" {
				state.stepId = SidecarCloudSetupAccount
			}
			if kinds := state.offer().Kinds.getAll(); len(kinds) == 1 {
				state.choice.KindId = kinds[0].Id
			}
		})
	})
}

// Opens Google's sign-in, which the page said the access of first.
func (self *SidecarCloudSetupViewController) SignIn() {
	self.do(func() {
		state := self.current()
		if state.stepId != SidecarCloudSetupAccount || state.actId != "" {
			return
		}
		signInCloudIds := self.source.signInCloudIds()
		signsIn := slices.Contains(signInCloudIds, SidecarCloudGoogle)
		self.change(func(state *sidecarCloudSetupViewState) {
			state.dropNotice()
			state.signInCloudIds = signInCloudIds
			if !signsIn {
				state.refused(&sidecarCloudRefusal{id: SidecarCloudErrorNoBrowser})
				return
			}
			state.actId = SidecarCloudSetupActSignIn
			state.signIn, state.projectSearch, state.accountName = nil, "", ""
		})
		if !signsIn {
			return
		}
		if before := state.signIn; before != nil {
			self.source.leaveSignIn(before.id)
		}
		// ends when the page closes, not when it is hidden: the browser hides it
		left, cancel := context.WithCancel(self.ctx)
		self.cancelSignIn = cancel
		paged := func(open func() bool, opened bool) {
			self.do(func() {
				if left.Err() != nil {
					return
				}
				self.openSignInPage = open
				self.change(func(state *sidecarCloudSetupViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
			})
		}
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarCloudSignIn, error) {
			ctx, end := context.WithCancel(ctx)
			defer end()
			defer context.AfterFunc(left, end)()
			return self.source.signIn(ctx, paged)
		}, func(signIn *sidecarCloudSignIn, err error) {
			gaveUp := left.Err() != nil
			cancel()
			self.cancelSignIn, self.openSignInPage = nil, nil
			if signIn != nil {
				if gaveUp {
					self.source.leaveSignIn(signIn.id)
				} else {
					// what it answered goes with the page
					context.AfterFunc(self.ctx, func() { self.source.leaveSignIn(signIn.id) })
				}
			}
			self.change(func(state *sidecarCloudSetupViewState) {
				state.actId, state.signInPageId = "", SidecarSignInPageNone
				switch {
				case gaveUp, err == errSidecarCloudLeft:
				case err == nil:
					state.signIn = signIn
				default:
					state.refused(err)
				}
			})
		})
	})
}

// Opens the page of the sign-in that runs once more, for a person who closed it or
// whose browser never showed it.
func (self *SidecarCloudSetupViewController) OpenSignInPageAgain() {
	self.do(func() {
		if open := self.openSignInPage; open != nil {
			go func() {
				opened := open()
				self.do(func() {
					if self.openSignInPage != nil {
						self.change(func(state *sidecarCloudSetupViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
					}
				})
			}()
		}
	})
}

// Leaves Google's sign-in, with what it answered.
func (self *SidecarCloudSetupViewController) CancelSignIn() {
	self.do(func() {
		if self.cancelSignIn != nil {
			self.cancelSignIn()
			return
		}
		state := self.current()
		if state.signIn == nil || state.actId != "" {
			return
		}
		self.source.leaveSignIn(state.signIn.id)
		self.change(func(state *sidecarCloudSetupViewState) { state.signIn, state.projectSearch = nil, "" })
	})
}

// Shows the projects that have text in their name or id, "" for all.
func (self *SidecarCloudSetupViewController) SearchProjects(text string) {
	self.do(func() {
		self.change(func(state *sidecarCloudSetupViewState) {
			state.projectSearch = strings.TrimSpace(sidecarShownText(text))
		})
	})
}

// Ends the sign-in with the project to use.
func (self *SidecarCloudSetupViewController) ChooseProject(projectId string) {
	self.do(func() {
		state := self.current()
		signIn := state.signIn
		if signIn == nil || state.actId != "" || state.stepId != SidecarCloudSetupAccount ||
			!slices.ContainsFunc(signIn.projects, func(project *SidecarCloudProject) bool { return project.Id == projectId && !project.BillingOff }) {
			return
		}
		self.change(func(state *sidecarCloudSetupViewState) {
			state.dropNotice()
			state.actId = SidecarCloudSetupActProject
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (string, error) {
			return self.source.pickProject(ctx, signIn.id, projectId)
		}, func(accountName string, err error) {
			self.change(func(state *sidecarCloudSetupViewState) {
				// one sign-in ends once, whatever came of it
				state.actId, state.signIn, state.projectSearch = "", nil, ""
				if err != nil {
					state.refused(err)
					return
				}
				state.accountName = sidecarShownText(accountName)
				state.stepId = SidecarCloudSetupKind
			})
		})
	})
}

// Chooses what to make. Next goes on.
func (self *SidecarCloudSetupViewController) ChooseKind(kindId string) {
	self.do(func() {
		offer := self.current().offer()
		if offer == nil || offer.kind(kindId) == nil {
			return
		}
		self.choose(func(state *sidecarCloudSetupViewState) {
			if state.choice.KindId != kindId {
				state.choice.KindId, state.choice.RegionId = kindId, ""
			}
		})
	})
}

// Chooses that the machine holds the network's storage, or not.
func (self *SidecarCloudSetupViewController) SetStoreOn(on bool) {
	self.do(func() {
		self.choose(func(state *sidecarCloudSetupViewState) { state.choice.StoreOn = on })
	})
}

// Goes on from what to make to where and how big, or from an account that is
// signed in to what to make.
func (self *SidecarCloudSetupViewController) Next() {
	self.do(func() {
		state := self.current()
		switch {
		case state.stepId == SidecarCloudSetupAccount && state.accountName != "":
			self.choose(func(state *sidecarCloudSetupViewState) { state.stepId = SidecarCloudSetupKind })
		case state.stepId == SidecarCloudSetupKind && state.kind() != nil:
			self.choose(func(state *sidecarCloudSetupViewState) {
				state.stepId = SidecarCloudSetupPlace
				if regionIds := state.kind().RegionIds.getAll(); len(regionIds) == 1 {
					state.choice.RegionId = regionIds[0]
				}
				if state.choice.SizeId == "" {
					state.choice.SizeId = state.offer().SizeIds.Get(0)
				}
			})
			if self.current().priced == nil {
				self.askPrice(false)
			}
		}
	})
}

// Goes back a step. The choices stay.
func (self *SidecarCloudSetupViewController) Back() {
	self.do(func() {
		self.choose(func(state *sidecarCloudSetupViewState) {
			if backId := state.backId(); backId != "" {
				state.stepId = backId
			}
		})
	})
}

// Chooses where.
func (self *SidecarCloudSetupViewController) ChooseRegion(regionId string) {
	self.do(func() {
		kind := self.current().kind()
		if kind == nil || !slices.Contains(kind.RegionIds.getAll(), regionId) {
			return
		}
		self.choose(func(state *sidecarCloudSetupViewState) { state.choice.RegionId = regionId })
	})
}

// Chooses the machine's size.
func (self *SidecarCloudSetupViewController) ChooseSize(sizeId string) {
	self.do(func() {
		offer := self.current().offer()
		if offer == nil || !slices.Contains(offer.SizeIds.getAll(), sizeId) {
			return
		}
		self.choose(func(state *sidecarCloudSetupViewState) { state.choice.SizeId = sizeId })
	})
}

// Sets the disk as it is typed. One out of SidecarCloudDiskMinGib to
// SidecarCloudDiskMaxGib has no price.
func (self *SidecarCloudSetupViewController) SetDiskGib(diskGib int64) {
	self.do(func() {
		self.choose(func(state *sidecarCloudSetupViewState) {
			state.choice.DiskGib, state.diskChosen = max(diskGib, 0), true
		})
	})
}

// Reads what the machine costs in each region and how far each is. The cloud
// sees this device connect to each, which the page says first. On ur.io it reads the
// prices alone, connects to none and needs no word before it: a page reaches each
// region by the same way out, which says nothing of the distance.
func (self *SidecarCloudSetupViewController) CompareRegions() {
	self.do(func() {
		state := self.current()
		kind := state.kind()
		if kind == nil || !state.compares || state.stepId != SidecarCloudSetupPlace || state.machine != nil || self.compare.asking() {
			return
		}
		choice, regionIds := state.choice, kind.RegionIds.getAll()
		self.change(func(state *sidecarCloudSetupViewState) {
			state.comparing = true
			state.regionsRead.begin(true)
		})
		sidecarViewAsk(self.sidecarView, &self.compare, func(ctx context.Context) ([]*SidecarCloudRegion, error) {
			regions, err := self.source.regions(ctx, choice, regionIds)
			if err != nil {
				return nil, err
			}
			if regions = sidecarCloudRegionsOf(regions, regionIds); regions == nil {
				return nil, errSidecarViewUnavailable
			}
			return regions, nil
		}, func(regions []*SidecarCloudRegion, err error) {
			now := time.Now()
			self.change(func(state *sidecarCloudSetupViewState) {
				if err != nil {
					state.dropRegions()
					state.regionsRead.fail(sidecarCloudReadErr(err), time.Time{})
					return
				}
				state.comparing = false
				sidecarReadAnswered(state, func(state *sidecarCloudSetupViewState) *sidecarRead { return &state.regionsRead }, now, func() bool {
					state.regions = regions
					return false
				})
			})
			i := slices.IndexFunc(regions, func(region *SidecarCloudRegion) bool { return region.Preferred })
			if err == nil && 0 <= i && self.current().choice.RegionId == "" {
				self.choose(func(state *sidecarCloudSetupViewState) { state.choice.RegionId = regions[i].Id })
			}
		})
	})
}

// Reads the price again: the person's Retry.
func (self *SidecarCloudSetupViewController) RefreshPrice() {
	self.do(func() { self.askPrice(false) })
}

// Makes what priceVersion priced, once.
func (self *SidecarCloudSetupViewController) Create(priceVersion int64) {
	self.do(func() {
		state := self.current()
		priced := state.priced
		if priced == nil || state.priceVersion != priceVersion || state.stepId != SidecarCloudSetupPlace || state.actId != "" || state.needsTiers() || state.machine != nil {
			return
		}
		if cloudId := state.choice.CloudId; cloudId == SidecarCloudAmazon && !slices.Contains(self.source.signInCloudIds(), cloudId) {
			// its console makes the machine and answers in a browser: without one it would
			// stand begun, with nothing that ends it
			self.change(func(state *sidecarCloudSetupViewState) {
				state.dropNotice()
				state.refused(&sidecarCloudRefusal{id: SidecarCloudErrorNoBrowser})
			})
			return
		}
		self.prices.drop()
		self.compare.drop()
		self.change(func(state *sidecarCloudSetupViewState) {
			state.dropPrice()
			state.comparing = false
		})
		self.create(priced.planId)
	})
}

// Makes what was priced as planId. An enclave needs the page of the privacy tiers
// first, which its choices then wait for.
func (self *SidecarCloudSetupViewController) create(planId string) {
	enclave := sidecarCloudIsEnclave(self.current().choice.KindId)
	self.make(func(ctx context.Context, tell func(machine *SidecarCloudMachine)) error {
		if enclave {
			if err := self.source.askModelTiers(ctx); err != nil {
				return err
			}
		}
		return self.source.create(ctx, planId, tell)
	}, func() {
		self.change(func(state *sidecarCloudSetupViewState) { state.tiersPlanId = planId })
		self.waitTiers()
	})
}

// Goes on with a making that waits for the page of the privacy tiers.
func (self *SidecarCloudSetupViewController) waitTiers() {
	if !self.current().needsTiers() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.tierWaits, self.source.waitModelTiers, func(accepted bool, err error) {
		planId, resumeKey := self.current().tiersPlanId, self.current().tiersResumeKey
		if !accepted || err != nil || planId == "" && resumeKey == "" {
			return
		}
		self.change(func(state *sidecarCloudSetupViewState) { state.tiersPlanId, state.tiersResumeKey = "", "" })
		if resumeKey != "" {
			self.resume(resumeKey)
			return
		}
		self.prices.drop()
		self.create(planId)
	})
}

// Leaves a making that waits for the page of the privacy tiers. The choices stay.
func (self *SidecarCloudSetupViewController) CancelCreate() {
	self.do(func() {
		self.tierWaits.drop()
		self.change(func(state *sidecarCloudSetupViewState) { state.tiersPlanId, state.tiersResumeKey = "", "" })
	})
}

// Goes on with the machine that failed. It makes nothing twice.
func (self *SidecarCloudSetupViewController) TryAgain() {
	self.do(func() {
		machine := self.current().machine
		if machine != nil && machine.StateId == SidecarCloudMachineFailed && self.current().actId == "" && !self.current().needsTiers() {
			self.resume(machine.Key)
		}
	})
}

// Goes on with a machine that was begun. An enclave needs the page first, as a new
// one does; one opened by its key alone is not known to be one until it is read.
func (self *SidecarCloudSetupViewController) resume(key string) {
	machine := self.current().machine
	enclave := machine != nil && machine.Key == key && sidecarCloudIsEnclave(machine.KindId)
	signIn, ok := self.signInFirst(key)
	if !ok {
		return
	}
	self.make(func(ctx context.Context, tell func(machine *SidecarCloudMachine)) error {
		if enclave {
			if err := self.source.askModelTiers(ctx); err != nil {
				return err
			}
		}
		if err := signIn(ctx, SidecarCloudSetupActCreate); err != nil {
			return err
		}
		return self.source.resume(ctx, key, tell)
	}, func() {
		self.change(func(state *sidecarCloudSetupViewState) { state.tiersResumeKey = key })
		self.waitTiers()
	})
}

// Gives what signs in to Google for the machine of key before an act, where the act
// needs it, and then goes on as actId. It is false, and the page says why, where this
// app has no browser for it.
func (self *SidecarCloudSetupViewController) signInFirst(key string) (signIn func(ctx context.Context, actId string) error, ok bool) {
	if !self.current().signsInFirst {
		return func(ctx context.Context, actId string) error { return nil }, true
	}
	if !slices.Contains(self.source.signInCloudIds(), SidecarCloudGoogle) {
		self.change(func(state *sidecarCloudSetupViewState) {
			state.dropNotice()
			state.refused(&sidecarCloudRefusal{id: SidecarCloudErrorNoBrowser})
		})
		return nil, false
	}
	// ends when the page closes, not when it is hidden: the browser hides it
	left, cancel := context.WithCancel(self.ctx)
	self.cancelSignIn = cancel
	paged := func(open func() bool, opened bool) {
		self.do(func() {
			if left.Err() != nil {
				return
			}
			self.openSignInPage = open
			self.change(func(state *sidecarCloudSetupViewState) { state.signInPageId = sidecarSignInPageOf(opened) })
		})
	}
	return func(ctx context.Context, actId string) error {
		self.do(func() {
			self.change(func(state *sidecarCloudSetupViewState) { state.actId = SidecarCloudSetupActSignIn })
		})
		ctx, end := context.WithCancel(ctx)
		defer end()
		defer context.AfterFunc(left, end)()
		err := self.source.signInTo(ctx, key, paged)
		if err != nil && left.Err() != nil {
			err = errSidecarCloudLeft
		}
		cancel()
		self.do(func() {
			self.cancelSignIn, self.openSignInPage = nil, nil
			self.change(func(state *sidecarCloudSetupViewState) {
				state.signInPageId = SidecarSignInPageNone
				if err == nil {
					state.signsInFirst, state.actId = false, actId
				}
			})
		})
		return err
	}, true
}

// Follows one making to its end. needsTiers is called for one that was refused
// before anything of it, for want of the page of the privacy tiers.
func (self *SidecarCloudSetupViewController) make(run func(ctx context.Context, tell func(machine *SidecarCloudMachine)) error, needsTiers func()) {
	self.change(func(state *sidecarCloudSetupViewState) {
		state.dropNotice()
		state.actId = SidecarCloudSetupActCreate
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, run(ctx, func(machine *SidecarCloudMachine) {
			self.do(func() {
				self.change(func(state *sidecarCloudSetupViewState) { state.told(machine) })
			})
		})
	}, func(_ bool, err error) {
		self.change(func(state *sidecarCloudSetupViewState) {
			state.actId = ""
			if err != nil && err != errSidecarCloudLeft && !errors.Is(err, errSidecarModelTiersNeeded) {
				state.refused(err)
			}
		})
		if errors.Is(err, errSidecarModelTiersNeeded) {
			needsTiers()
		}
		self.askPrice(false)
	})
}

// Shows a machine as it was last told of. One that was refused before anything
// was made is none: the choices stay for a new price.
func (self *sidecarCloudSetupViewState) told(machine *SidecarCloudMachine) {
	if machine.Key == "" {
		if machine.StateId == SidecarCloudMachineFailed {
			self.refused(&sidecarCloudRefusal{id: machine.ErrorId, text: machine.ErrorText})
			if self.stepId == SidecarCloudSetupMaking {
				// it was shown while the person was asked for it
				self.machine, self.signsInFirst, self.stepId = nil, false, SidecarCloudSetupPlace
			}
		}
		return
	}
	shown := *machine
	if last := self.machine; last != nil && last.Key == machine.Key {
		if shown.MonthlyMicros == 0 {
			shown.MonthlyMicros = last.MonthlyMicros
		}
		if shown.StepId == "" && shown.StateId == SidecarCloudMachineFailed {
			shown.StepId = last.StepId
		}
	}
	if shown.AccountName == "" {
		shown.AccountName = self.accountName
	}
	self.machine = &shown
	self.signsInFirst = shown.StateId == SidecarCloudMachineFailed && (self.asksSignIn(shown.ErrorId) ||
		// from the next step on, this device has a key of its own for the machine
		sidecarCloudSignInEndsWithMaking && shown.CloudId == SidecarCloudGoogle && slices.Contains([]string{"", SidecarCloudMakeInvite, SidecarCloudMakeCreate}, shown.StepId))
	self.stepId = SidecarCloudSetupMaking
	if shown.StateId != SidecarCloudMachineCreating && shown.StateId != SidecarCloudMachineFailed {
		self.stepId = SidecarCloudSetupDone
	}
}

// Deletes what the machine that failed left behind, and goes back to the
// choices.
func (self *SidecarCloudSetupViewController) DeleteMade() {
	self.do(func() {
		machine := self.current().machine
		if machine == nil || machine.StateId != SidecarCloudMachineFailed || self.current().actId != "" {
			return
		}
		signIn, ok := self.signInFirst(machine.Key)
		if !ok {
			return
		}
		self.change(func(state *sidecarCloudSetupViewState) {
			state.dropNotice()
			state.actId = SidecarCloudSetupActDelete
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarCloudErased, error) {
			if err := signIn(ctx, SidecarCloudSetupActDelete); err != nil {
				return nil, err
			}
			return self.source.erase(ctx, machine.Key, false, false)
		}, func(erased *sidecarCloudErased, err error) {
			self.change(func(state *sidecarCloudSetupViewState) {
				state.actId = ""
				if err == errSidecarCloudLeft {
					return
				}
				state.erasedCloudId = machine.CloudId
				if err != nil {
					state.refused(err)
					state.signsInFirst = state.signsInFirst || state.asksSignIn(state.noticeErrorId)
					return
				}
				state.machine, state.signsInFirst = nil, false
				state.noticeId, state.erased = SidecarCloudSetupNoticeDeleted, erased
				state.stepId = SidecarCloudSetupPlace
				if state.kind() == nil {
					state.stepId = SidecarCloudSetupCloud
				}
			})
			self.askPrice(false)
		})
	})
}

// The notice was seen.
func (self *SidecarCloudSetupViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarCloudSetupViewState) { state.dropNotice() })
	})
}

// The page now.
func (self *SidecarCloudSetupViewController) GetSnapshot() *SidecarCloudSetupSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, whole whatever the app holds: it has no list that is long.
func (self *SidecarCloudSetupViewController) GetSnapshotSince(heldVersion int64) *SidecarCloudSetupSnapshot {
	state, version, _ := self.since(heldVersion)
	choice := state.choice
	snapshot := &SidecarCloudSetupSnapshot{
		Version:   version,
		Read:      state.read.snapshot(),
		StepId:    state.stepId,
		CanGoBack: state.backId() != "",
		Offers:    NewSidecarCloudOfferList(),
		Choice:    &choice,
		// an enclave administers no folder, so it can't take the storage over
		CanHoldStore:  state.canHoldStore && (choice.KindId == "" || choice.KindId == SidecarCloudKindIndexer),
		CanSignIn:     slices.Contains(state.signInCloudIds, SidecarCloudGoogle),
		SignInPageId:  state.signInPageId,
		AccountName:   state.accountName,
		Projects:      NewSidecarCloudProjectList(),
		ProjectsIn:    state.signIn != nil,
		ProjectSearch: state.projectSearch,
		Regions:       NewSidecarCloudRegionList(),
		RegionsRead:   state.regionsRead.snapshot(),
		CanCompare:    state.compares,
		Comparing:     state.comparing,
		PriceRead:     state.priceRead.snapshot(),
		ActId:         state.actId,
		NeedsTiers:    state.needsTiers(),
		Machine:       state.machine,
		Makes:         NewSidecarCloudMakeList(),
		NoticeId:      state.noticeId,
		NoticeErrorId: state.noticeErrorId,
		NoticeText:    state.noticeText,
		LinkErrorId:   state.linkErrorId,
		Left:          NewSidecarCloudPartList(),
	}
	if state.erased != nil {
		snapshot.Left.addAll(state.erased.parts...)
	}
	snapshot.LeftCloudId = sidecarCloudLeftIn(state.erasedCloudId, state.erased, state.noticeErrorId)
	if state.isTestVersion {
		snapshot.MissingId = SidecarCloudMissingTestVersion
	}
	snapshot.Offers.addAll(state.offers...)
	if state.signIn != nil {
		found := sidecarCloudProjectsFound(state.signIn.projects, state.projectSearch)
		snapshot.ProjectCount = int32(len(found))
		snapshot.Projects.addAll(found[:min(len(found), SidecarCloudProjectLimit)]...)
	}
	if state.regions != nil {
		snapshot.Regions.addAll(state.regions...)
	} else if kind := state.kind(); kind != nil {
		for _, regionId := range kind.RegionIds.getAll() {
			snapshot.Regions.Add(&SidecarCloudRegion{Id: regionId})
		}
	}
	if state.priced != nil {
		price := state.priced.price
		price.Version = state.priceVersion
		snapshot.Price = &price
	}
	if machine := state.machine; machine != nil {
		snapshot.Makes.addAll(sidecarCloudMakesOf(machine)...)
		making := machine.StateId == SidecarCloudMachineCreating
		snapshot.WaitsForConsole = machine.waitsForConsole()
		snapshot.CanPasteLink = sidecarCloudTakesLinks && snapshot.WaitsForConsole
		snapshot.WaitsForApproval = making && (machine.asks || machine.StepId == SidecarCloudMakeAdmit)
		snapshot.CanTryAgain = machine.StateId == SidecarCloudMachineFailed && state.actId == "" &&
			machine.ErrorId != SidecarCloudErrorDenied && machine.ErrorId != SidecarCloudErrorEvidence
		snapshot.SignsInFirst = state.signsInFirst && machine.StateId == SidecarCloudMachineFailed
	}
	return snapshot
}

// The projects with text in their name or id, in Google's order.
func sidecarCloudProjectsFound(projects []*SidecarCloudProject, text string) []*SidecarCloudProject {
	if text == "" {
		return projects
	}
	text = strings.ToLower(text)
	found := []*SidecarCloudProject{}
	for _, project := range projects {
		if strings.Contains(strings.ToLower(project.Id), text) || strings.Contains(strings.ToLower(project.Name), text) {
			found = append(found, project)
		}
	}
	return found
}
