//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_name_page_view_controller.go -- Account, Profile, Name (DESIGN-NAMES.md section 2; DESIGN-UI.md N1 to N4):
// the network's name, claiming it with X, and the notice that somebody else claims it.
//
//   - Nothing is claimed by signing in at X. The sign-in answers an offer, which says what a claim would do; the person
//     presses on that, and the server refuses the press when it would do something else by then.
//   - The sign-in at X belongs to one press on one device. The app holds a secret that is in no address, and the browser
//     brings back a code that is in no request before it: a copied address gives its finder nothing, and gives nothing of
//     theirs to whoever sent it. A return that this device didn't ask for is dropped with not_started_here.
//   - Who holds the name decides on their own page: hand it over at once under another name, object, or do nothing.
//     Doing nothing for seven days lets it go.
//   - After a lost answer the page reads what is so before it says anything, and never sends a claim, a new name or an
//     objection again by itself.
//
// It needs a sign-in and no Sidecar. An app calls Start when the page shows, Stop when it is hidden and Close when it
// goes. Every method is safe for concurrent use.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Where an attempt in ur.io's page comes back to, beside the OAuthPlatform* values.
const SidecarNamePlatformWeb = "web"

// Tunables of the page.
type sidecarNamePageSettings struct {
	// how often an open page reads again while a claim or a notice waits
	WaitingRefreshInterval time.Duration
	// how long after the last letter a new name is looked up
	NameCheckDelay time.Duration
	// how long the browser may be at X: the server's own bound
	AttemptTimeout time.Duration
	// the longest text of an objection, in characters
	TextMaxLength int
}

func defaultSidecarNamePageSettings() *sidecarNamePageSettings {
	return &sidecarNamePageSettings{
		WaitingRefreshInterval: 5 * time.Minute,
		NameCheckDelay:         400 * time.Millisecond,
		AttemptTimeout:         10 * time.Minute,
		TextMaxLength:          4000,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarNamePageViewListener interface {
	NamePageChanged()
}

// Hears that the network has another name, once for each: the app shows it everywhere from then on, and renews its
// sign-in (Api.RefreshJwt), whose token carries the name.
type SidecarNameChangedListener interface {
	NetworkNameChanged(networkName string)
}

// The page as it is now. Immutable.
type SidecarNamePageSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// written by a person
	Name string `json:"name"`
	// the address that never changes, "" for none
	LabelHost string `json:"label_host"`
	// a SidecarNameBinding* value
	BindingId string `json:"binding_id"`
	// "@ravenwood", for the network's own people alone; "" for none
	Handle      string `json:"handle"`
	ShowsHandle bool   `json:"shows_handle"`
	// an Owner or Admin. Everybody else reads
	CanAct bool `json:"can_act"`
	// offer Claim with X, and the switch that shows the handle
	CanClaim      bool `json:"can_claim"`
	CanShowHandle bool `json:"can_show_handle"`

	// a SidecarNameStep* value: the sheet over the page
	StepId string `json:"step_id"`
	// why the last thing was not done, a SidecarNameError* value. RetryAtMillis goes with limit
	ErrorId       string `json:"error_id"`
	ErrorMessage  string `json:"error_message"`
	RetryAtMillis int64  `json:"retry_at_millis"`
	// open BrowserUrl in the system's browser each time BrowserUrlVersion rises
	BrowserUrl        string `json:"browser_url"`
	BrowserUrlVersion int64  `json:"browser_url_version"`
	// with SidecarNameStepOffer and Claiming, nil else
	Offer *SidecarNameOffer `json:"offer"`

	// this network's last claim, nil for none
	Claim *SidecarNameClaim `json:"claim"`
	// somebody's claim on this network's name, nil for none
	Notice *SidecarNameNotice `json:"notice"`
	// the sheets of the notice, nil while closed
	HandOver  *SidecarNameHandOver  `json:"hand_over"`
	Objection *SidecarNameObjection `json:"objection"`
	// a name that went to another network in the last 90 days, nil for none
	Moved *SidecarNameMoved `json:"moved"`

	// the public address under the name, nil where there can be none
	Address *SidecarNameAddress `json:"address"`
	// addresses under names the network had, which end
	Retiring *SidecarNameAddressList `json:"retiring"`
	// open cases, and those closed lately
	Cases *SidecarNameCaseRowList `json:"cases"`
	// something is being sent: every button but Close waits
	Working bool `json:"working"`
}

// What a claim would do now.
type SidecarNameOffer struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
	// a SidecarNameOffer* and a SidecarNameReason* value
	OutcomeId string `json:"outcome_id"`
	ReasonId  string `json:"reason_id"`
	// with held: when the name moves unless its holder objects
	MoveAtMillis int64 `json:"move_at_millis"`
	// with released and limit: when it can be claimed
	RetryAtMillis int64 `json:"retry_at_millis"`
	// the network's name now, which it gives up; "" where that changes nothing
	CurrentName string `json:"current_name"`
	// the claim's button
	CanClaim bool `json:"can_claim"`
	// offer the claim by rights instead (Api.OpenSidecarNameRightsViewController)
	CanClaimByRights bool `json:"can_claim_by_rights"`
	// what the person presses on, for Claim
	Digest string `json:"digest"`
}

type SidecarNameClaim struct {
	Id     string `json:"id"`
	Name   string `json:"name"`
	Handle string `json:"handle"`
	// a SidecarNameClaim* and a SidecarNameReason* value
	StateId         string `json:"state_id"`
	ReasonId        string `json:"reason_id"`
	ClaimedAtMillis int64  `json:"claimed_at_millis"`
	MoveAtMillis    int64  `json:"move_at_millis"`
	EndedAtMillis   int64  `json:"ended_at_millis"`
	// open it with Api.OpenSidecarNameCaseViewController; "" for none
	CaseId    string `json:"case_id"`
	CanCancel bool   `json:"can_cancel"`
}

type SidecarNameNotice struct {
	Id      string `json:"id"`
	Name    string `json:"name"`
	StateId string `json:"state_id"`
	// with person: why, so the notice says that nothing moves by itself
	ReasonId       string `json:"reason_id"`
	NoticeAtMillis int64  `json:"notice_at_millis"`
	// when the name moves if nobody objects, 0 where a person decides
	MoveAtMillis int64 `json:"move_at_millis"`
	// whole days left, rounded up; 0 where a person decides or on the last day
	DaysLeft int64 `json:"days_left"`
	// the name the network gets if it picks none
	NextName string `json:"next_name"`
	// what stays: the address that never changes, "" for none
	LabelHost string `json:"label_host"`
	// the address that ends 90 days after the move, "" for none
	AddressHost string `json:"address_host"`
	Objected    bool   `json:"objected"`
	CaseId      string `json:"case_id"`
	CanHandOver bool   `json:"can_hand_over"`
	CanObject   bool   `json:"can_object"`
}

// The sheet that picks a new name and lets the claimed one go.
type SidecarNameHandOver struct {
	// the name that goes
	Name string `json:"name"`
	// put it in the field when the sheet opens
	NewName string `json:"new_name"`
	// the name as it will be, "" while it can't be one
	Normal string `json:"normal"`
	// SidecarNameErrorNameInvalid, NameTaken or NameSame
	NameErrorId string `json:"name_error_id"`
	Checking    bool   `json:"checking"`
	// until when mail to the old address arrives if it goes today, 0 without one
	MailUntilMillis int64  `json:"mail_until_millis"`
	CanSend         bool   `json:"can_send"`
	Digest          string `json:"digest"`
}

// The sheet that objects.
type SidecarNameObjection struct {
	Name     string `json:"name"`
	CanSend  bool   `json:"can_send"`
	LeftOver int64  `json:"left_over"`
	// SidecarNameErrorLink: a link that is none
	ErrorId string `json:"error_id"`
	// the box "I've read who can see my answer"
	Accepted bool `json:"accepted"`
}

type SidecarNameMoved struct {
	Name          string `json:"name"`
	MovedAtMillis int64  `json:"moved_at_millis"`
	// the next change of the name counts toward no limit
	FreeRename bool `json:"free_rename"`
}

type SidecarNameAddress struct {
	Host string `json:"host"`
	// a SidecarNameAddress* value
	StateId     string `json:"state_id"`
	UntilMillis int64  `json:"until_millis"`
	// it never carries mail, only pages
	NoMail bool `json:"no_mail"`
	// turning it on needs the person's word: a certificate makes the name public for good
	CanPublish bool `json:"can_publish"`
	CanEnd     bool `json:"can_end"`
}

type SidecarNameAddressList struct {
	exportedList[*SidecarNameAddress]
}

type SidecarNameCaseRow struct {
	Id     string `json:"id"`
	KindId string `json:"kind_id"`
	Name   string `json:"name"`
	// a SidecarNameCase* state and role
	StateId        string `json:"state_id"`
	RoleId         string `json:"role_id"`
	AnswerByMillis int64  `json:"answer_by_millis"`
	OpenedAtMillis int64  `json:"opened_at_millis"`
	WaitsForAnswer bool   `json:"waits_for_answer"`
}

type SidecarNameCaseRowList struct {
	exportedList[*SidecarNameCaseRow]
}

// The controller's source. Its errors are nameApiError where the server refused.
type sidecarNamePageSource interface {
	status(ctx context.Context) (*nameApiStatus, error)
	xStart(ctx context.Context, args *nameApiXStartArgs) (*nameApiXStartResult, error)
	xFinish(ctx context.Context, args *nameApiXFinishArgs) (*nameApiOffer, error)
	claim(ctx context.Context, args *nameApiClaimArgs) (*nameApiClaimResult, error)
	cancel(ctx context.Context, claimId string) error
	handOver(ctx context.Context, args *nameApiHandOverArgs) (*nameApiHandOverResult, error)
	object(ctx context.Context, args *nameApiObjectArgs) (string, error)
	showHandle(ctx context.Context, show bool) error
	publish(ctx context.Context, name string) error
	unpublish(ctx context.Context, name string) error
}

// One sign-in at X, from the press to the browser's return.
type sidecarNameAttempt struct {
	Platform string `json:"platform"`
	FlowId   string `json:"flow_id"`
	State    string `json:"state"`
	// in no address and no log: it proves that this app asked
	Secret   string `json:"secret"`
	ExpireMs int64  `json:"expire_ms"`
}

type sidecarNamePageState struct {
	read   sidecarRead
	status *nameApiStatus
	// when status was read: the days left count from it, so nothing ticks
	readAtMs int64

	step    string
	err     *nameApiError
	working bool

	browserUrl        string
	browserUrlVersion int64
	offer             *nameApiOffer

	handOver  *sidecarNameHandOverState
	objection *sidecarNameObjectionState
}

type sidecarNameHandOverState struct {
	claimId string
	name    string
	first   string
	normal  string
	errorId string
	// the look that is out, or waits for the last letter
	checking    bool
	mailUntilMs int64
}

type sidecarNameObjectionState struct {
	claimId  string
	name     string
	accepted bool
	length   int
	// the text and links are read when it is sent: they aren't in a snapshot
	errorId string
}

// The controller. Safe for concurrent use.
type SidecarNamePageViewController struct {
	*sidecarView[sidecarNamePageState]
	source   sidecarNamePageSource
	settings *sidecarNamePageSettings
	platform string
	// `ur` alone: the port on this computer that the browser comes back to
	returnPort int64
	now        func() time.Time
	random     func() (string, error)

	// the goroutine's own
	reader  *sidecarReader[sidecarNamePageState, *nameApiStatus]
	sends   sidecarViewSends
	looks   sidecarViewAsks
	waits   sidecarViewAsks
	attempt *sidecarNameAttempt
	// what the objection's fields hold
	objectionText  string
	objectionLinks string
	lastName       string
	renamed        SidecarNameChangedListener
}

// The page of whoever is signed in to this Api. platform is one of the OAuthPlatform* values, or
// SidecarNamePlatformWeb on ur.io. Close it with the page.
func (self *Api) OpenSidecarNamePageViewController(platform string) *SidecarNamePageViewController {
	return self.openSidecarNamePage(platform, 0)
}

// For `ur`, whose browser comes back to a port of this computer.
//
//gomobile:noexport
func (self *Api) OpenNamePageForTerminal(returnPort int64) *SidecarNamePageViewController {
	return self.openSidecarNamePage(sidecarNamePlatformTerminal, returnPort)
}

// What `ur` says it is. No app says so.
const sidecarNamePlatformTerminal = "terminal"

func (self *Api) openSidecarNamePage(platform string, returnPort int64) *SidecarNamePageViewController {
	controller := newSidecarNamePageViewController(
		self.ctx,
		newSidecarSupportFormMember(self),
		&sidecarNameApiSource{api: self},
		platform,
		defaultSidecarNamePageSettings(),
	)
	controller.returnPort = returnPort
	return controller
}

func newSidecarNamePageViewController(
	ctx context.Context,
	member sidecarViewMember,
	source sidecarNamePageSource,
	platform string,
	settings *sidecarNamePageSettings,
) *SidecarNamePageViewController {
	self := &SidecarNamePageViewController{
		source:   source,
		settings: settings,
		platform: strings.ToLower(strings.TrimSpace(platform)),
		now:      time.Now,
		random:   sidecarNameRandom,
	}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarNamePageState{}, sidecarViewHooks[sidecarNamePageState]{
		member: member,
		left: func(state *sidecarNamePageState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed, id: SidecarNameErrorNotAllowed}, time.Time{})
		},
		start: func() { self.reader.ask(true) },
		stop: func() {
			self.looks.drop()
			self.waits.drop()
		},
		// a sheet with somebody's words is not shown again by itself
		forget: func(state *sidecarNamePageState) {},
	})
	self.reader = &sidecarReader[sidecarNamePageState, *nameApiStatus]{
		view:   self.sidecarView,
		readOf: func(state *sidecarNamePageState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*nameApiStatus, error) {
			status, err := self.source.status(ctx)
			if err != nil {
				return nil, nameReadError(err)
			}
			return status, nil
		},
		set: func(state *sidecarNamePageState, status *nameApiStatus) bool {
			state.status = status
			state.readAtMs = self.now().UnixMilli()
			state.settle()
			return false
		},
		done: func(err error) { self.statusRead(err) },
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarNamePageViewController) AddListener(listener SidecarNamePageViewListener) Sub {
	return self.listen(listener.NamePageChanged)
}

// Says once for each change that the network has another name.
func (self *SidecarNamePageViewController) SetNameChangedListener(listener SidecarNameChangedListener) {
	self.do(func() { self.renamed = listener })
}

// Reads it all again: pull to refresh, Try again, and after a push about a name.
func (self *SidecarNamePageViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// A status came: tells of another name, and reads again after a while where something waits.
func (self *SidecarNamePageViewController) statusRead(err error) {
	state := self.current()
	if err == nil && state.status != nil {
		name := state.status.NetworkName
		if self.lastName != "" && self.lastName != name && name != "" && self.renamed != nil {
			self.renamed.NetworkNameChanged(name)
		}
		self.lastName = name
	}
	if state.status == nil || !state.waits() {
		self.waits.drop()
		return
	}
	interval := self.settings.WaitingRefreshInterval
	sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, sidecarViewWait(ctx, interval)
	}, func(_ struct{}, err error) {
		if err == nil {
			self.reader.ask(false)
		}
	})
}

// Whether time alone changes what is shown.
func (self *sidecarNamePageState) waits() bool {
	open := func(claim *nameApiClaim) bool {
		return claim != nil && (claim.State == SidecarNameClaimWaiting || claim.State == SidecarNameClaimPerson)
	}
	return open(self.status.Claim) || open(self.status.Notice)
}

// Closes what the last status took away under a sheet.
func (self *sidecarNamePageState) settle() {
	notice := self.status.Notice
	open := func(claimId string) bool {
		return notice != nil && notice.ClaimId == claimId && notice.open()
	}
	if self.handOver != nil && !open(self.handOver.claimId) {
		self.handOver = nil
	}
	if self.objection != nil && !open(self.objection.claimId) {
		self.objection = nil
	}
}

func (self *nameApiClaim) open() bool {
	return self.State == SidecarNameClaimWaiting || self.State == SidecarNameClaimPerson
}

// ---- Claim with X

// The sheet that says what X learns, what is kept and what happens to a name that somebody has.
func (self *SidecarNamePageViewController) OpenClaim() {
	self.do(func() {
		if !self.current().canClaim() {
			return
		}
		self.attempt = nil
		self.change(func(state *sidecarNamePageState) {
			state.step, state.err, state.offer = SidecarNameStepConsent, nil, nil
		})
	})
}

func (self *sidecarNamePageState) canClaim() bool {
	return self.status != nil && self.status.CanAct && self.status.XReady && !self.working &&
		(self.status.Claim == nil || !self.status.Claim.open())
}

// Closes the claim's sheet, wherever it is. A claim that was made stands: Cancel ends that.
func (self *SidecarNamePageViewController) CloseClaim() {
	self.do(func() {
		self.attempt = nil
		self.change(func(state *sidecarNamePageState) {
			if state.step != SidecarNameStepClaiming {
				state.step, state.err, state.offer = SidecarNameStepNone, nil, nil
			}
		})
	})
}

// The person read the sheet and goes on to X. The snapshot's BrowserUrl follows.
func (self *SidecarNamePageViewController) ContinueToX() {
	self.do(func() {
		if self.current().step != SidecarNameStepConsent {
			return
		}
		secret, err := self.random()
		if err != nil {
			self.stepFailed(err)
			return
		}
		attempt := &sidecarNameAttempt{Platform: self.platform, Secret: secret}
		self.attempt = attempt
		self.change(func(state *sidecarNamePageState) {
			state.step, state.err = SidecarNameStepOpening, nil
		})
		sum := sha256.Sum256([]byte(secret))
		args := &nameApiXStartArgs{
			Platform:          self.platform,
			ReturnPort:        self.returnPort,
			SecretSha256:      hex.EncodeToString(sum[:]),
			Consent:           true,
			DisclosureVersion: SidecarNameXDisclosureVersion,
		}
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*nameApiXStartResult, error) {
			return self.source.xStart(ctx, args)
		}, func(result *nameApiXStartResult, err error) {
			if self.attempt != attempt {
				// closed meanwhile, or begun again
				return
			}
			if err != nil {
				self.stepFailed(err)
				return
			}
			attempt.FlowId, attempt.State, attempt.ExpireMs = result.FlowId, result.State, result.ExpireMs
			self.change(func(state *sidecarNamePageState) {
				state.step = SidecarNameStepBrowser
				state.browserUrl = result.Url
				state.browserUrlVersion += 1
			})
		})
	})
}

// Back to the sheet before X, with why.
func (self *SidecarNamePageViewController) stepFailed(err error) {
	self.attempt = nil
	refusal := nameErrorOf(err)
	self.change(func(state *sidecarNamePageState) {
		state.step, state.err, state.offer = SidecarNameStepConsent, refusal, nil
	})
}

// Whether an address the app was opened with is a return from X for a name. Give it to HandleReturn of the page that is
// open, else open the page and give it to that one's.
func IsSidecarNameReturnUrl(returnUrl string) bool {
	_, ok := sidecarNameReturnOf(returnUrl)
	return ok
}

// What the browser brought: <scheme>://oauth/x-name?..., or ur.io's own page with the same after a #, or a port of this
// computer for `ur`.
func sidecarNameReturnOf(returnUrl string) (url.Values, bool) {
	parsed, err := url.Parse(strings.TrimSpace(returnUrl))
	if err != nil {
		return nil, false
	}
	values := parsed.Query()
	switch {
	case (parsed.Scheme == "ur" || parsed.Scheme == "urnetwork") && parsed.Host == "oauth" && strings.TrimSuffix(parsed.Path, "/") == "/x-name":
	case parsed.Scheme == "http" && parsed.Hostname() == "127.0.0.1" && parsed.Path == "/x-name":
	case parsed.Scheme == "https" && parsed.Path == "/auth/x/callback" && parsed.Fragment != "":
		if values, err = url.ParseQuery(parsed.Fragment); err != nil || !values.Has("name_claim") {
			return nil, false
		}
	default:
		return nil, false
	}
	return values, values.Get("state") != ""
}

// The browser came back. It reads what a claim would do; nothing is claimed. A return that this page didn't ask for
// changes nothing but ErrorId, not_started_here.
func (self *SidecarNamePageViewController) HandleReturn(returnUrl string) {
	values, ok := sidecarNameReturnOf(returnUrl)
	if !ok {
		return
	}
	self.do(func() {
		attempt := self.attempt
		if attempt == nil || attempt.State == "" ||
			subtle.ConstantTimeCompare([]byte(attempt.State), []byte(values.Get("state"))) != 1 {
			self.change(func(state *sidecarNamePageState) {
				state.err = &nameApiError{Code: SidecarNameErrorNotStartedHere}
			})
			return
		}
		if attempt.ExpireMs != 0 && attempt.ExpireMs <= self.now().UnixMilli() {
			self.stepFailed(&nameApiError{Code: SidecarNameErrorExpired})
			return
		}
		if code := values.Get("error"); code != "" {
			self.stepFailed(&nameApiError{Code: sidecarNameXErrorOf(code)})
			return
		}
		self.change(func(state *sidecarNamePageState) {
			state.step, state.err = SidecarNameStepChecking, nil
		})
		args := &nameApiXFinishArgs{FlowId: attempt.FlowId, Secret: attempt.Secret, Code: values.Get("code")}
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*nameApiOffer, error) {
			return self.source.xFinish(ctx, args)
		}, func(offer *nameApiOffer, err error) {
			if self.attempt != attempt {
				return
			}
			if err != nil {
				self.stepFailed(err)
				return
			}
			self.attempt = nil
			self.change(func(state *sidecarNamePageState) {
				state.step, state.offer = SidecarNameStepOffer, offer
			})
		})
	})
}

// What came back instead of a code.
func sidecarNameXErrorOf(code string) string {
	switch code {
	case "access_denied", "cancelled":
		return SidecarNameErrorXCancelled
	case "not_configured":
		return SidecarNameErrorXOff
	case "expired":
		return SidecarNameErrorExpired
	}
	return SidecarNameErrorXFailed
}

// The attempt that is at X, for RestoreAttempt of the next page after the system ended the app meanwhile; "" for none.
// It is a secret: keep it with the app's saved state and in no log.
func (self *SidecarNamePageViewController) SaveAttempt() string {
	answer := make(chan string, 1)
	self.do(func() {
		if self.attempt == nil || self.attempt.State == "" {
			answer <- ""
			return
		}
		encoded, _ := json.Marshal(self.attempt)
		answer <- string(encoded)
	})
	select {
	case saved := <-answer:
		return saved
	case <-self.ctx.Done():
		return ""
	}
}

// Takes what SaveAttempt answered, where nothing was begun since. Call it before HandleReturn.
func (self *SidecarNamePageViewController) RestoreAttempt(saved string) {
	attempt := &sidecarNameAttempt{}
	if err := json.Unmarshal([]byte(saved), attempt); err != nil || attempt.State == "" || attempt.Secret == "" || attempt.Platform != self.platform {
		return
	}
	self.do(func() {
		if self.attempt != nil || self.current().step != SidecarNameStepNone || attempt.ExpireMs <= self.now().UnixMilli() {
			return
		}
		self.attempt = attempt
		self.change(func(state *sidecarNamePageState) { state.step = SidecarNameStepBrowser })
	})
}

// Claims the name as the offer with digest says. Another outcome by then is shown as a new offer, with changed.
func (self *SidecarNamePageViewController) Claim(digest string) {
	self.do(func() {
		state := self.current()
		if state.step != SidecarNameStepOffer || state.offer == nil || digest == "" || state.offer.digest() != digest || !state.offer.canClaim() {
			return
		}
		offer := state.offer
		self.change(func(state *sidecarNamePageState) {
			state.step, state.err = SidecarNameStepClaiming, nil
		})
		args := &nameApiClaimArgs{ProofId: offer.ProofId, Name: offer.Name, Outcome: offer.Outcome, Reason: offer.Reason}
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*nameApiClaimResult, error) {
			return self.source.claim(ctx, args)
		}, func(result *nameApiClaimResult, err error) {
			refusal := nameErrorOf(err)
			self.change(func(state *sidecarNamePageState) {
				state.err = refusal
				switch {
				case refusal == nil:
					state.step, state.offer = SidecarNameStepNone, nil
				case refusal.Code == SidecarNameErrorChanged && result != nil && result.Offer != nil:
					state.step, state.offer = SidecarNameStepOffer, result.Offer
				case refusal.Code == SidecarNameErrorUnknown:
					// what became of it is on the page once it is read
					state.step, state.offer = SidecarNameStepNone, nil
				case refusal.Code == SidecarNameErrorOffline:
					state.step = SidecarNameStepOffer
				default:
					state.step, state.offer = SidecarNameStepConsent, nil
				}
			})
			self.reader.ask(false)
		})
	})
}

// What the person pressed on: every fact of the offer.
func (self *nameApiOffer) digest() string {
	encoded, _ := json.Marshal([]any{self.ProofId, self.XHandle, self.Name, self.Outcome, self.Reason, self.MoveMs, self.CurrentName})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:16])
}

func (self *nameApiOffer) canClaim() bool {
	return self.Outcome != SidecarNameOfferNo && self.Outcome != ""
}

// Ends this network's claim with id. It can be claimed again after 30 days, which the question before it says.
func (self *SidecarNamePageViewController) CancelClaim(id string) {
	self.do(func() {
		state := self.current()
		if state.working || state.status == nil || state.status.Claim == nil || state.status.Claim.ClaimId != id || !state.status.Claim.open() {
			return
		}
		self.work(func(ctx context.Context) error { return self.source.cancel(ctx, id) }, nil)
	})
}

// Sends one act, shows that it runs, and reads the page again after it, whatever the answer.
func (self *SidecarNamePageViewController) work(act func(ctx context.Context) error, done func(state *sidecarNamePageState)) {
	self.change(func(state *sidecarNamePageState) { state.working, state.err = true, nil })
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, act(ctx)
	}, func(_ struct{}, err error) {
		refusal := nameErrorOf(err)
		self.change(func(state *sidecarNamePageState) {
			state.working, state.err = false, refusal
			if refusal == nil && done != nil {
				done(state)
			}
		})
		self.reader.ask(false)
	})
}

// Shows "claimed with X: @handle" on invitations and consent screens, or stops. Off unless a person turns it on.
func (self *SidecarNamePageViewController) SetShowsHandle(show bool) {
	self.do(func() {
		state := self.current()
		if state.working || !state.canShowHandle() || state.status.Binding.ShowHandle == show {
			return
		}
		self.work(func(ctx context.Context) error { return self.source.showHandle(ctx, show) }, func(state *sidecarNamePageState) {
			status, binding := *state.status, *state.status.Binding
			binding.ShowHandle = show
			status.Binding = &binding
			state.status = &status
		})
	})
}

func (self *sidecarNamePageState) canShowHandle() bool {
	return self.status != nil && self.status.CanAct && self.status.Binding != nil &&
		self.status.Binding.Kind == SidecarNameBindingX && self.status.Binding.XHandle != ""
}

// ---- the notice

// The sheet that picks another name and hands the claimed one over at once.
func (self *SidecarNamePageViewController) OpenHandOver() {
	self.do(func() {
		notice := self.current().openNotice()
		if notice == nil || notice.Reason == SidecarNameReasonDecided || notice.Reason == SidecarNameReasonBrand {
			return
		}
		self.change(func(state *sidecarNamePageState) {
			state.err, state.objection = nil, nil
			state.handOver = &sidecarNameHandOverState{claimId: notice.ClaimId, name: notice.Name, first: notice.NextName}
		})
		self.lookUp(notice.NextName, 0)
	})
}

// The notice, where the person may answer it.
func (self *sidecarNamePageState) openNotice() *nameApiClaim {
	if self.status == nil || !self.status.CanAct || self.working || self.status.Notice == nil || !self.status.Notice.open() {
		return nil
	}
	return self.status.Notice
}

// The new name, as it is typed.
func (self *SidecarNamePageViewController) SetNewName(text string) {
	self.do(func() {
		if self.current().handOver != nil {
			self.lookUp(text, self.settings.NameCheckDelay)
		}
	})
}

// Asks the server whether the network can have the name, once nothing was typed for delay.
func (self *SidecarNamePageViewController) lookUp(text string, delay time.Duration) {
	sheet := *self.current().handOver
	name := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(text)), " ", "-")
	sheet.normal, sheet.errorId, sheet.checking = "", "", name != ""
	self.change(func(state *sidecarNamePageState) { state.handOver = &sheet })
	if name == "" {
		self.looks.drop()
		return
	}
	args := &nameApiHandOverArgs{ClaimId: sheet.claimId, Name: sheet.name, NewName: name, CheckOnly: true}
	sidecarViewAskOnce(self.sidecarView, &self.looks, func(ctx context.Context) (*nameApiHandOverResult, error) {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
		return self.source.handOver(ctx, args)
	}, func(result *nameApiHandOverResult, err error) {
		refusal := nameErrorOf(err)
		self.change(func(state *sidecarNamePageState) {
			if state.handOver == nil {
				return
			}
			sheet := *state.handOver
			sheet.checking = false
			switch {
			case refusal == nil:
				sheet.normal, sheet.mailUntilMs = result.NetworkName, result.MailUntilMs
			case slices.Contains([]string{SidecarNameErrorNameInvalid, SidecarNameErrorNameTaken, SidecarNameErrorNameSame}, refusal.Code):
				sheet.errorId = refusal.Code
			default:
				state.err = refusal
			}
			state.handOver = &sheet
		})
	})
}

// Hands the claimed name over now and takes the new one, as the sheet with digest showed. It can't be taken back.
func (self *SidecarNamePageViewController) HandOverName(digest string) {
	self.do(func() {
		state := self.current()
		if state.working || state.handOver == nil || digest == "" || state.handOver.digest() != digest {
			return
		}
		sheet := *state.handOver
		self.work(func(ctx context.Context) error {
			_, err := self.source.handOver(ctx, &nameApiHandOverArgs{ClaimId: sheet.claimId, Name: sheet.name, NewName: sheet.normal})
			return err
		}, func(state *sidecarNamePageState) { state.handOver = nil })
	})
}

// "" while it can't be sent.
func (self *sidecarNameHandOverState) digest() string {
	if self.checking || self.normal == "" || self.errorId != "" {
		return ""
	}
	sum := sha256.Sum256([]byte(self.claimId + "\n" + self.name + "\n" + self.normal))
	return hex.EncodeToString(sum[:16])
}

func (self *SidecarNamePageViewController) CloseHandOver() {
	self.do(func() {
		self.looks.drop()
		self.change(func(state *sidecarNamePageState) { state.handOver = nil })
	})
}

// The sheet that objects: a person of ours then decides, and until then nothing moves.
func (self *SidecarNamePageViewController) OpenObjection() {
	self.do(func() {
		notice := self.current().openNotice()
		if notice == nil || notice.Objected {
			return
		}
		self.objectionText, self.objectionLinks = "", ""
		self.change(func(state *sidecarNamePageState) {
			state.err, state.handOver = nil, nil
			state.objection = &sidecarNameObjectionState{claimId: notice.ClaimId, name: notice.Name}
		})
	})
}

// Its fields, as they are typed. A text isn't needed; links are one to a line. accepted is the box that says who reads it.
func (self *SidecarNamePageViewController) SetObjection(text string, links string, accepted bool) {
	self.do(func() {
		if self.current().objection == nil {
			return
		}
		self.objectionText, self.objectionLinks = text, links
		self.change(func(state *sidecarNamePageState) {
			sheet := *state.objection
			sheet.accepted, sheet.length, sheet.errorId = accepted, utf8.RuneCountInString(text), ""
			if _, ok := sidecarNameLinks(links); !ok {
				sheet.errorId = SidecarNameErrorLink
			}
			state.objection = &sheet
		})
	})
}

func (self *SidecarNamePageViewController) CloseObjection() {
	self.do(func() {
		self.objectionText, self.objectionLinks = "", ""
		self.change(func(state *sidecarNamePageState) { state.objection = nil })
	})
}

func (self *sidecarNameObjectionState) canSend(settings *sidecarNamePageSettings) bool {
	return self.accepted && self.errorId == "" && self.length <= settings.TextMaxLength
}

// Objects. The claim stops at once and a case opens.
func (self *SidecarNamePageViewController) SendObjection() {
	self.do(func() {
		state := self.current()
		if state.working || state.objection == nil || !state.objection.canSend(self.settings) {
			return
		}
		links, _ := sidecarNameLinks(self.objectionLinks)
		args := &nameApiObjectArgs{
			ClaimId:           state.objection.claimId,
			Text:              strings.TrimSpace(self.objectionText),
			Links:             links,
			DisclosureVersion: SidecarNamesDisclosureVersion,
		}
		self.work(func(ctx context.Context) error {
			_, err := self.source.object(ctx, args)
			return err
		}, func(state *sidecarNamePageState) {
			self.objectionText, self.objectionLinks = "", ""
			state.objection = nil
		})
	})
}

// ---- the public address

// Publishes <name>.ur.network. The app asked first and said that a certificate makes the name public for good. host is
// the one it showed.
func (self *SidecarNamePageViewController) PublishAddress(host string) {
	self.address(host, func(address *nameApiAddress) bool { return address.State == SidecarNameAddressOff }, self.source.publish)
}

// Ends the published address: it goes on for 90 days, then nobody of this network can have it again.
func (self *SidecarNamePageViewController) EndAddress(host string) {
	self.address(host, func(address *nameApiAddress) bool {
		return address.State == SidecarNameAddressOn || address.State == SidecarNameAddressOpening
	}, self.source.unpublish)
}

func (self *SidecarNamePageViewController) address(host string, may func(address *nameApiAddress) bool, act func(ctx context.Context, name string) error) {
	self.do(func() {
		state := self.current()
		if state.working || state.status == nil || !state.status.CanAct || state.status.Address == nil ||
			state.status.Address.Host != host || !may(state.status.Address) {
			return
		}
		name, _, ok := strings.Cut(host, ".")
		if !ok {
			return
		}
		self.work(func(ctx context.Context) error { return act(ctx, name) }, nil)
	})
}

// Takes the last ErrorId off the page.
func (self *SidecarNamePageViewController) DismissError() {
	self.do(func() { self.change(func(state *sidecarNamePageState) { state.err = nil }) })
}

// ---- the snapshot

func (self *SidecarNamePageViewController) GetSnapshot() *SidecarNamePageSnapshot {
	return self.GetSnapshotSince(0)
}

// The whole snapshot, whatever version the app holds.
func (self *SidecarNamePageViewController) GetSnapshotSince(version int64) *SidecarNamePageSnapshot {
	state, now, _ := self.since(version)
	return state.snapshot(now, self.settings)
}

func (self *sidecarNamePageState) snapshot(version int64, settings *sidecarNamePageSettings) *SidecarNamePageSnapshot {
	snapshot := &SidecarNamePageSnapshot{
		Version:           version,
		Read:              self.read.snapshot(),
		StepId:            self.step,
		BrowserUrl:        self.browserUrl,
		BrowserUrlVersion: self.browserUrlVersion,
		Working:           self.working || self.step == SidecarNameStepOpening || self.step == SidecarNameStepChecking || self.step == SidecarNameStepClaiming,
		Retiring:          &SidecarNameAddressList{exportedList: *newExportedList[*SidecarNameAddress]()},
		Cases:             &SidecarNameCaseRowList{exportedList: *newExportedList[*SidecarNameCaseRow]()},
	}
	if self.step != SidecarNameStepBrowser {
		snapshot.BrowserUrl = ""
	}
	if self.err != nil {
		snapshot.ErrorId, snapshot.ErrorMessage, snapshot.RetryAtMillis = self.err.Code, self.err.Message, self.err.RetryAtMillis
	}
	if self.offer != nil {
		snapshot.Offer = self.offer.snapshot()
	}
	status := self.status
	if status == nil {
		return snapshot
	}
	snapshot.Name, snapshot.LabelHost, snapshot.CanAct = status.NetworkName, status.LabelHost, status.CanAct
	snapshot.CanClaim, snapshot.CanShowHandle = self.canClaim(), self.canShowHandle()
	if binding := status.Binding; binding != nil {
		snapshot.BindingId, snapshot.Handle, snapshot.ShowsHandle = binding.Kind, sidecarNameHandle(binding.XHandle), binding.ShowHandle
	}
	if claim := status.Claim; claim != nil {
		snapshot.Claim = &SidecarNameClaim{
			Id: claim.ClaimId, Name: claim.Name, Handle: sidecarNameHandle(claim.XHandle), StateId: claim.State, ReasonId: claim.Reason,
			ClaimedAtMillis: claim.CreateMs, MoveAtMillis: claim.MoveMs, EndedAtMillis: claim.EndMs, CaseId: claim.CaseId,
			CanCancel: status.CanAct && claim.open(),
		}
	}
	if notice := status.Notice; notice != nil {
		answers := self.openNotice() != nil
		shown := &SidecarNameNotice{
			Id: notice.ClaimId, Name: notice.Name, StateId: notice.State, ReasonId: notice.Reason, NoticeAtMillis: notice.CreateMs,
			MoveAtMillis: notice.MoveMs, NextName: notice.NextName, LabelHost: status.LabelHost, Objected: notice.Objected, CaseId: notice.CaseId,
			// a decided or a protected name is a person's to give
			CanHandOver: answers && notice.Reason != SidecarNameReasonDecided && notice.Reason != SidecarNameReasonBrand, CanObject: answers && !notice.Objected,
		}
		if left := notice.MoveMs - self.readAtMs; notice.MoveMs != 0 && 0 < left {
			const dayMs = 24 * 60 * 60 * 1000
			shown.DaysLeft = (left + dayMs - 1) / dayMs
		}
		if status.Address != nil && (status.Address.State == SidecarNameAddressOn || status.Address.State == SidecarNameAddressOpening) {
			shown.AddressHost = status.Address.Host
		}
		snapshot.Notice = shown
	}
	if sheet := self.handOver; sheet != nil {
		digest := sheet.digest()
		snapshot.HandOver = &SidecarNameHandOver{
			Name: sheet.name, NewName: sheet.first, Normal: sheet.normal, NameErrorId: sheet.errorId, Checking: sheet.checking,
			MailUntilMillis: sheet.mailUntilMs, Digest: digest, CanSend: digest != "" && !self.working,
		}
	}
	if sheet := self.objection; sheet != nil {
		snapshot.Objection = &SidecarNameObjection{
			Name: sheet.name, Accepted: sheet.accepted, ErrorId: sheet.errorId, LeftOver: int64(settings.TextMaxLength - sheet.length),
			CanSend: sheet.canSend(settings) && !self.working,
		}
	}
	if moved := status.Moved; moved != nil {
		snapshot.Moved = &SidecarNameMoved{Name: moved.Name, MovedAtMillis: moved.MoveMs, FreeRename: moved.FreeRename}
	}
	if status.Address != nil {
		snapshot.Address = status.Address.snapshot(status.CanAct && !self.working)
	}
	for _, address := range status.Retiring {
		snapshot.Retiring.Add(address.snapshot(false))
	}
	for _, row := range status.Cases {
		snapshot.Cases.Add(&SidecarNameCaseRow{
			Id: row.CaseId, KindId: row.Kind, Name: row.Name, StateId: row.State, RoleId: row.Role, AnswerByMillis: row.AnswerByMs,
			OpenedAtMillis: row.CreateMs,
			WaitsForAnswer: status.CanAct && (row.State == SidecarNameCaseAnswering && row.Role == SidecarNameCaseRoleHolder ||
				row.State == SidecarNameCaseIncomplete && row.Role == SidecarNameCaseRoleClaimant),
		})
	}
	return snapshot
}

func (self *nameApiOffer) snapshot() *SidecarNameOffer {
	offer := &SidecarNameOffer{
		Handle: sidecarNameHandle(self.XHandle), Name: self.Name, OutcomeId: self.Outcome, ReasonId: self.Reason,
		MoveAtMillis: self.MoveMs, RetryAtMillis: self.RetryAtMs, CanClaim: self.canClaim(), Digest: self.digest(),
	}
	if self.CurrentName != self.Name {
		offer.CurrentName = self.CurrentName
	}
	if !offer.CanClaim {
		offer.Digest, offer.CurrentName = "", ""
		offer.CanClaimByRights = !slices.Contains([]string{
			SidecarNameReasonReserved, SidecarNameReasonClaimOpen, SidecarNameReasonLimit, SidecarNameReasonStanding,
		}, self.Reason)
	}
	return offer
}

func (self *nameApiAddress) snapshot(canAct bool) *SidecarNameAddress {
	return &SidecarNameAddress{
		Host: self.Host, StateId: self.State, UntilMillis: self.UntilMs, NoMail: self.NoMail,
		CanPublish: canAct && self.State == SidecarNameAddressOff,
		CanEnd:     canAct && (self.State == SidecarNameAddressOn || self.State == SidecarNameAddressOpening),
	}
}

// The handle as X writes it, "" for none.
func sidecarNameHandle(handle string) string {
	if handle == "" {
		return ""
	}
	return "@" + handle
}

// 32 random bytes, base64url without padding.
func sidecarNameRandom() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

const (
	sidecarNameLinkMaxCount  = 10
	sidecarNameLinkMaxLength = 500
)

// The links of a field, one to a line: https pages without a name or password in them. False when one is none.
func sidecarNameLinks(text string) ([]string, bool) {
	links := []string{}
	for _, line := range strings.FieldsFunc(text, func(c rune) bool { return c == '\n' || c == '\r' || c == ' ' || c == '\t' }) {
		if !strings.Contains(line, "://") {
			line = "https://" + line
		}
		parsed, err := url.Parse(line)
		if err != nil || parsed.Scheme != "https" && parsed.Scheme != "http" || parsed.User != nil ||
			!strings.Contains(parsed.Hostname(), ".") || sidecarNameLinkMaxLength < len(line) {
			return nil, false
		}
		if !slices.Contains(links, line) {
			links = append(links, line)
		}
	}
	return links, len(links) <= sidecarNameLinkMaxCount
}

// ---- the source over the Api

type sidecarNameApiSource struct {
	api *Api
}

func (self *sidecarNameApiSource) status(ctx context.Context) (*nameApiStatus, error) {
	status, err := nameApiGet(ctx, self.api, nameRouteStatus, &nameApiStatus{})
	if err != nil {
		return nil, err
	}
	return status, nameRefusal(status.Error, nil)
}

func (self *sidecarNameApiSource) xStart(ctx context.Context, args *nameApiXStartArgs) (*nameApiXStartResult, error) {
	result, err := nameApiPost(ctx, self.api, nameRouteXStart, args, &nameApiXStartResult{})
	if err != nil {
		return nil, err
	}
	if result.Error == nil && !strings.HasPrefix(result.Url, "https://x.com/") {
		// the app opens this address in the person's browser: nothing else goes there
		return nil, &nameApiError{Code: SidecarNameErrorXFailed}
	}
	return result, nameRefusal(result.Error, nil)
}

func (self *sidecarNameApiSource) xFinish(ctx context.Context, args *nameApiXFinishArgs) (*nameApiOffer, error) {
	result, err := nameApiPost(ctx, self.api, nameRouteXFinish, args, &nameApiOffer{})
	if err != nil {
		return nil, err
	}
	return result, nameRefusal(result.Error, nil)
}

func (self *sidecarNameApiSource) claim(ctx context.Context, args *nameApiClaimArgs) (*nameApiClaimResult, error) {
	result, err := nameApiPost(ctx, self.api, nameRouteClaim, args, &nameApiClaimResult{})
	if err != nil {
		return nil, err
	}
	return result, nameRefusal(result.Error, nil)
}

func (self *sidecarNameApiSource) done(ctx context.Context, route string, args any) (string, error) {
	result, err := nameApiPost(ctx, self.api, route, args, &nameApiDoneResult{})
	if err != nil {
		return "", err
	}
	return result.CaseId, nameRefusal(result.Error, nil)
}

func (self *sidecarNameApiSource) cancel(ctx context.Context, claimId string) error {
	_, err := self.done(ctx, nameRouteCancel, &nameApiClaimIdArgs{ClaimId: claimId})
	return err
}

func (self *sidecarNameApiSource) handOver(ctx context.Context, args *nameApiHandOverArgs) (*nameApiHandOverResult, error) {
	result, err := nameApiPost(ctx, self.api, nameRouteHandOver, args, &nameApiHandOverResult{})
	if err != nil {
		return nil, err
	}
	return result, nameRefusal(result.Error, nil)
}

func (self *sidecarNameApiSource) object(ctx context.Context, args *nameApiObjectArgs) (string, error) {
	return self.done(ctx, nameRouteObject, args)
}

func (self *sidecarNameApiSource) showHandle(ctx context.Context, show bool) error {
	_, err := self.done(ctx, nameRouteShowHandle, &nameApiShowHandleArgs{Show: show})
	return err
}

func (self *sidecarNameApiSource) publish(ctx context.Context, name string) error {
	_, err := self.done(ctx, nameRoutePublish, &nameApiAddressArgs{Name: name})
	return err
}

func (self *sidecarNameApiSource) unpublish(ctx context.Context, name string) error {
	_, err := self.done(ctx, nameRouteUnpublish, &nameApiAddressArgs{Name: name})
	return err
}
