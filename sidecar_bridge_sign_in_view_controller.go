//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_sign_in_view_controller.go -- a public name's sign-in
// (DESIGN-UI.md's BR5): whether visitors sign in with URnetwork, who gets in, what
// each path asks, who is invited and whether visitors pay.
//
//   - The person edits all of it, and saves once. The save is shown whole before it
//     is made: what changes, and that turning payment off ends what visitors
//     agreed to.
//   - The network's rules hold the paths and the invites, and the publication
//     the rest, on this device or on the other of the person's own that has the
//     name, such as a cloud computer. They are written in the order that opens nothing
//     early: invites, then paths, then the sign-in, which is asked for only once
//     the paths are read back. The first that is refused ends the save, and what
//     was not written stays an edit.
//   - A change made elsewhere to what the person edited drops that edit, and says
//     so. Nothing is written over what was not shown.
//   - A change that waits for an approval is made only once the person asks again.
//   - Turned off, payment still costs the visitors whose connections are open until
//     what they agreed to has ended. The device goes on ending it by itself, and the
//     page says so until it has, however often it is closed and opened.

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Who gets in (SidecarBridgeSignInSnapshot.AudienceId).
const (
	SidecarBridgeAudienceMembers = "members"
	// members, on a device of the network
	SidecarBridgeAudienceDevices = "members-device"
	// anyone with a URnetwork account
	SidecarBridgeAudienceAccounts = "accounts"
	SidecarBridgeAudienceInvited  = "invited"
	// with no sign-in: who has the signed link, or anyone
	SidecarBridgeAudienceLink   = "link"
	SidecarBridgeAudiencePublic = "public"
)

// What a path asks of a visitor (SidecarBridgeSignInRoute.ModeId).
const (
	SidecarBridgeRouteRequired = "required"
	SidecarBridgeRouteOptional = "optional"
	SidecarBridgeRoutePublic   = "public"
)

// Whether visitors pay (SidecarBridgeSignInSnapshot.VisitorsPayId).
const (
	SidecarBridgePayOff      = "off"
	SidecarBridgePayAsk      = "ask"
	SidecarBridgePayRequired = "required"
)

// Why the sign-in itself cannot be changed here
// (SidecarBridgeSignInSnapshot.FixedId). Empty where it can.
const (
	// a device publishes the name that is none of the person's own, or several may
	SidecarBridgeFixedNotPublisher = "not_publisher"
	// no rule gives the name a grant, or the ones there are do not agree
	SidecarBridgeFixedNotGranted = "not_granted"
	// the name's traffic is not http, so no visitor can sign in
	SidecarBridgeFixedNotHttp = "not_http"
	SidecarBridgeFixedExpired = "expired"
)

// The parts of a save, in the order they are written.
const (
	SidecarBridgePartInvites = "invites"
	SidecarBridgePartRoutes  = "routes"
	SidecarBridgePartSignIn  = "sign_in"
)

// A part of a save that is not written, nor tried
// (SidecarBridgeSignInPart.StateId), beside the save's own states.
const SidecarBridgePartLeft = "left"

// Where a save is (SidecarBridgeSignInSave.StateId), beside
// SidecarBridgeStepConfirm, SidecarBridgeStepWorking, SidecarBridgeStepDone,
// SidecarBridgeStepChanged and SidecarBridgeStepFailed.
const (
	// a person approves the change on an approving device, and then it is saved
	// here again
	SidecarBridgeSaveApproval = "approval"
	// visitors pay nothing new, and what they agreed to has not ended yet: it is
	// saved here again to end it at once, and is done by itself once it has ended
	SidecarBridgeSaveCharges = "charges"
)

// What is wrong with a path or an address that is added
// (SidecarBridgeSignInSnapshot.RouteErrorId and InviteErrorId). Empty for
// nothing.
const (
	SidecarBridgeFieldInvalid = "invalid"
	SidecarBridgeFieldHeld    = "held"
	// no more fit
	SidecarBridgeFieldFull = "full"
)

// Why a name's paths and invites may not be changed here
// (SidecarBridgeSignInSnapshot.RulesReasonId, and a save's ErrorId).
const (
	// this device writes nothing of the network's config
	SidecarBridgeRulesDevice = "not_config_writer"
	// the person's role: an Owner, an Admin or a Network admin changes them
	SidecarBridgeRulesRole = "role"
)

type sidecarBridgeSignInSettings struct {
	// The core's own bounds of a name's paths and invites, for what the app can
	// say before it asks. The core decides.
	RouteLimit           int
	RoutePrefixByteLimit int
	InviteLimit          int
	InviteByteLimit      int
	// how long a save waits to read back the paths it wrote
	SettleTimeout time.Duration
}

func defaultSidecarBridgeSignInSettings() *sidecarBridgeSignInSettings {
	return &sidecarBridgeSignInSettings{
		RouteLimit:           64,
		RoutePrefixByteLimit: 256,
		InviteLimit:          64,
		InviteByteLimit:      254,
		SettleTimeout:        30 * time.Second,
	}
}

var (
	sidecarBridgeSignInAudiences = []string{SidecarBridgeAudienceMembers, SidecarBridgeAudienceDevices, SidecarBridgeAudienceAccounts, SidecarBridgeAudienceInvited}
	sidecarBridgeOpenAudiences   = []string{SidecarBridgeAudienceLink, SidecarBridgeAudiencePublic}
	sidecarBridgeRouteModes      = []string{SidecarBridgeRouteRequired, SidecarBridgeRouteOptional, SidecarBridgeRoutePublic}
	sidecarBridgePays            = []string{SidecarBridgePayOff, SidecarBridgePayAsk, SidecarBridgePayRequired}
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarBridgeSignInViewListener interface {
	BridgeSignInChanged()
}

// One path, with every path under it that has none of its own.
type SidecarBridgeSignInRoute struct {
	Prefix string `json:"prefix"`
	// a SidecarBridgeRoute* value
	ModeId string `json:"mode_id"`
	// it is not saved as it is shown
	Edited bool `json:"edited"`
	// every name has it
	Fixed bool `json:"fixed"`
}

type SidecarBridgeSignInRouteList struct {
	exportedList[*SidecarBridgeSignInRoute]
}

type SidecarBridgeSignInInvite struct {
	Email  string `json:"email"`
	Edited bool   `json:"edited"`
}

type SidecarBridgeSignInInviteList struct {
	exportedList[*SidecarBridgeSignInInvite]
}

// One part of a save, and what became of it.
type SidecarBridgeSignInPart struct {
	// a SidecarBridgePart* value
	Id string `json:"id"`
	// SidecarBridgePartLeft, SidecarBridgeStepWorking, SidecarBridgeStepDone, or
	// the save's StateId for the part that the save ended at
	StateId string `json:"state_id"`
}

type SidecarBridgeSignInPartList struct {
	exportedList[*SidecarBridgeSignInPart]
}

// A save of what was edited.
type SidecarBridgeSignInSave struct {
	Id int64 `json:"id"`
	// a SidecarBridgeStep* or SidecarBridgeSave* value
	StateId string `json:"state_id"`
	// each part that was edited, in the order they are written
	Parts *SidecarBridgeSignInPartList `json:"parts"`
	// it ends what visitors agreed to pay
	EndsCharges bool `json:"ends_charges"`
	// the part it is at, or ended at
	PartId string `json:"part_id"`
	// names the change to approve, for SidecarBridgeSaveApproval
	ApprovalId string `json:"approval_id"`
	// the refusal of the core
	ErrorId string `json:"error_id"`
}

// The page as it is now.
type SidecarBridgeSignInSnapshot struct {
	Version int64 `json:"version"`
	// not content once the name is not listed any more
	Read *SidecarReadState `json:"read"`

	Host string `json:"host"`
	Port int64  `json:"port"`
	// the device publishes it here, "" elsewhere
	Url           string `json:"url"`
	ExpiresMillis int64  `json:"expires_millis"`

	// the paths and invites may be changed here
	CanEditRules bool `json:"can_edit_rules"`
	// why they may not, a SidecarBridgeRules* value; "" where they may
	RulesReasonId string `json:"rules_reason_id"`
	// a SidecarBridgeFixed* value: why the rest may not, "" where it may
	FixedId string `json:"fixed_id"`

	// visitors sign in with URnetwork, and all below as edited
	SignInOn   bool   `json:"sign_in_on"`
	AudienceId string `json:"audience_id"`
	// a SidecarBridgePay* value
	VisitorsPayId string                         `json:"visitors_pay_id"`
	Routes        *SidecarBridgeSignInRouteList  `json:"routes"`
	Invites       *SidecarBridgeSignInInviteList `json:"invites"`
	RouteErrorId  string                         `json:"route_error_id"`
	InviteErrorId string                         `json:"invite_error_id"`
	// anything is edited, and it can be saved
	Edited  bool `json:"edited"`
	CanSave bool `json:"can_save"`
	// an edit was dropped, since it was changed elsewhere
	EditDropped bool `json:"edit_dropped"`
	// payment was turned off, and what visitors agreed to has not ended yet: the
	// page says so, and has its Save, also with nothing edited
	ChargesPending bool `json:"charges_pending"`

	Save *SidecarBridgeSignInSave `json:"save"`
}

// One name as the source has it. Two are the same when they are equal.
type sidecarBridgeName struct {
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int64  `json:"port"`
	Url       string `json:"url"`
	Published bool   `json:"published"`
	// the one other device of the person's own that publishes it, "" for none
	Publisher   string                   `json:"publisher"`
	Granted     bool                     `json:"granted"`
	Agreed      bool                     `json:"agreed"`
	Audience    string                   `json:"audience"`
	AppMode     string                   `json:"app_mode"`
	OpenRoutes  bool                     `json:"open_routes"`
	VisitorPays string                   `json:"visitor_pays"`
	ExpiresMs   int64                    `json:"expires_ms"`
	Routes      []sidecarBridgeNameRoute `json:"routes"`
	Invites     []string                 `json:"invites"`

	// payment is off, and what visitors agreed to has not ended yet
	ChargesPending bool `json:"charges_pending"`

	// this device writes the network's rules, and where it does not, whether the
	// person's role is why
	writer      bool
	roleRefused bool
}

type sidecarBridgeNameRoute struct {
	Prefix string `json:"prefix"`
	Mode   string `json:"mode"`
}

// The name of this key in a State answer: nil when it is not listed, and an error
// for an answer that cannot be shown.
func sidecarBridgeNameOf(stateJson []byte, name string) (*sidecarBridgeName, error) {
	state := &struct {
		MayEditRules bool                 `json:"may_edit_rules"`
		RoleRefused  bool                 `json:"role_refused"`
		Endpoints    []*sidecarBridgeName `json:"endpoints"`
		Unavailable  *struct {
			Code string `json:"code"`
		} `json:"unavailable"`
	}{}
	if err := json.Unmarshal(stateJson, state); err != nil {
		return nil, err
	}
	if state.Unavailable != nil {
		return nil, sidecarBridgeSignInError(state.Unavailable.Code)
	}
	var found *sidecarBridgeName
	for _, each := range state.Endpoints {
		if each == nil || each.Name != name {
			continue
		}
		if found != nil {
			return nil, errors.New("bridge: a name listed twice")
		}
		found = each
	}
	if found == nil {
		return nil, nil
	}
	if found.Name != sidecarBridgeNameKey(found.Host, found.Port) || !slices.Contains(sidecarBridgePays, found.VisitorPays) {
		return nil, errors.New("bridge: a name that cannot be shown")
	}
	seen := map[string]bool{}
	for _, route := range found.Routes {
		if !strings.HasPrefix(route.Prefix, "/") || !slices.Contains(sidecarBridgeRouteModes, route.Mode) || seen[route.Prefix] {
			return nil, errors.New("bridge: a route that cannot be shown")
		}
		seen[route.Prefix] = true
	}
	if !seen["/"] {
		found.Routes = append([]sidecarBridgeNameRoute{{Prefix: "/", Mode: SidecarBridgeRouteRequired}}, found.Routes...)
	}
	found.writer, found.roleRefused = state.MayEditRules, state.RoleRefused
	return found, nil
}

// The key of a public name, as the core has it.
func sidecarBridgeNameKey(host string, port int64) string {
	return "tls/" + strconv.FormatInt(port, 10) + "/" + host
}

// Why the names could not be read.
func sidecarBridgeSignInError(code string) error {
	switch code {
	case "unsupported", SidecarViewNotBuilt:
		return &sidecarReadError{state: SidecarReadUnavailable, id: code}
	case "wrong_network", "closed":
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
	}
	return &sidecarReadError{id: code}
}

// Why the sign-in is not to change from here, "" where it is: on this device, or
// from here on the other of the person's own that publishes the name.
func (self *sidecarBridgeName) fixed(now time.Time) string {
	switch {
	case !self.Published && self.Publisher == "":
		return SidecarBridgeFixedNotPublisher
	case !self.Granted || !self.Agreed || self.Audience == "":
		return SidecarBridgeFixedNotGranted
	case self.AppMode != "http":
		return SidecarBridgeFixedNotHttp
	case self.ExpiresMs != 0 && self.ExpiresMs <= now.UnixMilli():
		return SidecarBridgeFixedExpired
	}
	return ""
}

// What was edited, each part nil for as it is saved. Immutable: an edit is a new
// value.
type sidecarBridgeEdits struct {
	// with no audience yet, once the sign-in was turned off
	signIn  *sidecarBridgeSignIn
	routes  []sidecarBridgeNameRoute
	invites []string
}

type sidecarBridgeSignIn struct {
	audience string
	pays     string
}

func (self *sidecarBridgeName) signIn() sidecarBridgeSignIn {
	return sidecarBridgeSignIn{audience: self.Audience, pays: self.VisitorPays}
}

// What is shown: what is saved with the edits over it.
func (self *sidecarBridgeEdits) over(name *sidecarBridgeName) (signIn sidecarBridgeSignIn, routes []sidecarBridgeNameRoute, invites []string) {
	signIn, routes, invites = name.signIn(), name.Routes, name.Invites
	if self.signIn != nil {
		signIn = *self.signIn
	}
	if self.routes != nil {
		routes = self.routes
	}
	if self.invites != nil {
		invites = self.invites
	}
	return
}

// The edits without those that say what is saved.
func (self sidecarBridgeEdits) of(name *sidecarBridgeName) sidecarBridgeEdits {
	if self.signIn != nil && *self.signIn == name.signIn() {
		self.signIn = nil
	}
	if self.routes != nil && slices.Equal(self.routes, name.Routes) {
		self.routes = nil
	}
	if self.invites != nil && slices.Equal(self.invites, name.Invites) {
		self.invites = nil
	}
	return self
}

func (self *sidecarBridgeEdits) any() bool {
	return self.signIn != nil || self.routes != nil || self.invites != nil
}

// The source's calls answer with the core's own answer, which says a refusal. An
// error is an outcome that is not known.
type sidecarBridgeSignInSource interface {
	// The names as last read, and whether they were. From memory.
	names() (stateJson []byte, read bool)
	listen(changed func()) Sub
	refresh()

	setInvites(ctx context.Context, name string, emails []string) (*sidecarBridgeSignInAnswer, error)
	setRoutes(ctx context.Context, name string, routesJson []byte) (*sidecarBridgeSignInAnswer, error)
	// Waits until the names that are read next have name with these paths.
	settle(ctx context.Context, name string, routesJson []byte) error
	setSignIn(ctx context.Context, name string, audience string, visitorsPay string) (*sidecarBridgeSignInAnswer, error)
}

type sidecarBridgeSignInAnswer struct {
	Ok           bool   `json:"ok"`
	Rules        string `json:"rules"`
	GrantNeeded  bool   `json:"grant_needed"`
	SignIn       string `json:"sign_in"`
	ChargesEnded bool   `json:"charges_ended"`
	ApprovalId   string `json:"approval_id"`
	Code         string `json:"code"`
}

// A save in the state. Immutable.
type sidecarBridgeSave struct {
	id int64
	// the name as it was shown with the save, and what is written
	name        *sidecarBridgeName
	edits       sidecarBridgeEdits
	endsCharges bool
	// the parts that are written
	written []string

	step       string
	part       string
	approvalId string
	errorId    string
}

type sidecarBridgeSignInState struct {
	read        sidecarRead
	name        *sidecarBridgeName
	edits       sidecarBridgeEdits
	routeError  string
	inviteError string
	dropped     bool
	save        *sidecarBridgeSave
}

// The controller. Safe for concurrent use.
type SidecarBridgeSignInViewController struct {
	*sidecarView[sidecarBridgeSignInState]
	source   sidecarBridgeSignInSource
	settings *sidecarBridgeSignInSettings
	key      string

	sends  sidecarViewSends
	nextId int64
}

// The sign-in of a public name of the person signed in to api: its host and port,
// as its row in the Bridge has them. Close it with the page.
func (self *Sidecar) OpenBridgeSignInViewController(api *Api, host string, port int64) *SidecarBridgeSignInViewController {
	member, key := newSidecarViewMember(self, api), sidecarBridgeNameKey(host, port)
	return newSidecarBridgeSignInViewController(self.ctx, newSidecarBridgeSignInViewSource(self, api, member, key), member, key, defaultSidecarBridgeSignInSettings())
}

func newSidecarBridgeSignInViewController(ctx context.Context, source sidecarBridgeSignInSource, member sidecarViewMember, key string, settings *sidecarBridgeSignInSettings) *SidecarBridgeSignInViewController {
	self := &SidecarBridgeSignInViewController{source: source, settings: settings, key: key}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarBridgeSignInState{}, sidecarViewHooks[sidecarBridgeSignInState]{
		member: member,
		left: func(state *sidecarBridgeSignInState) {
			state.read.fail(&sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}, time.Time{})
		},
		start: func() {
			self.change(func(state *sidecarBridgeSignInState) {
				state.read.begin(false)
			})
			self.keep(self.source.listen(func() {
				self.do(self.readName)
			}))
			self.readName()
		},
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarBridgeSignInViewController) AddListener(listener SidecarBridgeSignInViewListener) Sub {
	return self.listen(listener.BridgeSignInChanged)
}

// Reads the names again, as the person asked.
func (self *SidecarBridgeSignInViewController) Refresh() {
	self.do(func() {
		self.change(func(state *sidecarBridgeSignInState) {
			state.read.begin(true)
		})
		self.source.refresh()
		self.readName()
	})
}

func (self *SidecarBridgeSignInViewController) readName() {
	stateJson, read := self.source.names()
	name, err := sidecarBridgeNameOf(stateJson, self.key)
	if err == nil && !read {
		// nothing was read yet, which says nothing of the name
		return
	}
	self.change(func(state *sidecarBridgeSignInState) {
		if err != nil {
			if state.read.fail(err, time.Time{}) {
				state.name, state.edits, state.save = nil, sidecarBridgeEdits{}, nil
			}
			return
		}
		last := state.name
		sidecarReadAnswered(state, func(state *sidecarBridgeSignInState) *sidecarRead { return &state.read }, time.Now(), func() bool {
			state.name = name
			return name == nil
		})
		if name == nil {
			state.edits, state.save = sidecarBridgeEdits{}, nil
			return
		}
		if last == nil {
			return
		}
		saving := state.save != nil && state.save.step == SidecarBridgeStepWorking
		state.edits = state.edits.of(name)
		if state.edits.signIn != nil && name.signIn() != last.signIn() {
			state.edits.signIn, state.dropped = nil, true
		}
		if state.edits.routes != nil && !slices.Equal(name.Routes, last.Routes) {
			state.edits.routes, state.dropped = nil, true
		}
		if state.edits.invites != nil && !slices.Equal(name.Invites, last.Invites) {
			state.edits.invites, state.dropped = nil, true
		}
		if save := state.save; save != nil && save.step == SidecarBridgeSaveCharges && name.VisitorPays == SidecarBridgePayOff && !name.ChargesPending {
			// what visitors agreed to has ended since
			state.save = save.ended()
		}
		if save := state.save; save != nil && !saving && !save.stands(name) {
			// it is not what the person is about to save
			state.save = nil
		}
	})
}

// The save once what it waited for has ended: the sign-in, which is written last.
func (self *sidecarBridgeSave) ended() *sidecarBridgeSave {
	ended := *self
	ended.written = append(slices.Clip(self.written), SidecarBridgePartSignIn)
	ended.edits.signIn = nil
	ended.part, ended.step = "", SidecarBridgeStepDone
	return &ended
}

// Whether a save can still be made as it is shown, now that the name is this one.
func (self *sidecarBridgeSave) stands(name *sidecarBridgeName) bool {
	switch self.step {
	case SidecarBridgeStepConfirm:
		return name.same(self.name)
	case SidecarBridgeSaveApproval, SidecarBridgeSaveCharges:
		// the sign-in is as it was, or as this save makes it
		return name.signIn() == self.name.signIn() || self.edits.signIn != nil && name.signIn() == *self.edits.signIn
	}
	return true
}

// Whether other is the same name, wherever it was read.
func (self *sidecarBridgeName) same(other *sidecarBridgeName) bool {
	a, b := *self, *other
	routes, invites := slices.Equal(a.Routes, b.Routes), slices.Equal(a.Invites, b.Invites)
	return routes && invites && a.Host == b.Host && a.Port == b.Port && a.Published == b.Published && a.Publisher == b.Publisher && a.Granted == b.Granted && a.Agreed == b.Agreed &&
		a.Audience == b.Audience && a.AppMode == b.AppMode && a.VisitorPays == b.VisitorPays && a.writer == b.writer && a.roleRefused == b.roleRefused && a.ExpiresMs == b.ExpiresMs
}

// Changes the edits of a part, unless a save is out or it may not be edited.
func (self *SidecarBridgeSignInViewController) edit(rules bool, change func(state *sidecarBridgeSignInState)) {
	self.do(func() {
		state := self.current()
		name := state.name
		if name == nil || rules && !name.writer || !rules && name.fixed(time.Now()) != "" || state.save != nil && state.save.step == SidecarBridgeStepWorking {
			return
		}
		self.change(func(state *sidecarBridgeSignInState) {
			state.dropped = false
			// what was to be saved, or was, is not what is shown now
			state.save = nil
			change(state)
			state.edits = state.edits.of(name)
		})
	})
}

// Turns the sign-in on, for the network's members, or off. Off waits for the
// person to choose who else gets in: turning a sign-in off opens the name.
func (self *SidecarBridgeSignInViewController) SetSignInOn(on bool) {
	self.edit(false, func(state *sidecarBridgeSignInState) {
		signIn, _, _ := state.edits.over(state.name)
		if slices.Contains(sidecarBridgeSignInAudiences, signIn.audience) == on {
			return
		}
		next := &sidecarBridgeSignIn{pays: SidecarBridgePayOff}
		if on {
			next.audience = SidecarBridgeAudienceMembers
			if slices.Contains(sidecarBridgeSignInAudiences, state.name.Audience) {
				*next = state.name.signIn()
			}
		}
		state.edits.signIn = next
	})
}

// Chooses who gets in, of those the switch leaves.
func (self *SidecarBridgeSignInViewController) SetAudience(audienceId string) {
	self.edit(false, func(state *sidecarBridgeSignInState) {
		signIn, _, _ := state.edits.over(state.name)
		of := sidecarBridgeOpenAudiences
		if slices.Contains(sidecarBridgeSignInAudiences, signIn.audience) {
			of = sidecarBridgeSignInAudiences
		}
		if slices.Contains(of, audienceId) {
			signIn.audience = audienceId
			state.edits.signIn = &signIn
		}
	})
}

// Sets whether visitors pay, which asks for a sign-in.
func (self *SidecarBridgeSignInViewController) SetVisitorsPay(payId string) {
	self.edit(false, func(state *sidecarBridgeSignInState) {
		signIn, _, _ := state.edits.over(state.name)
		if slices.Contains(sidecarBridgePays, payId) && slices.Contains(sidecarBridgeSignInAudiences, signIn.audience) {
			signIn.pays = payId
			state.edits.signIn = &signIn
		}
	})
}

// Adds a path, which asks for a sign-in until it is set otherwise.
func (self *SidecarBridgeSignInViewController) AddRoute(prefix string) {
	self.edit(true, func(state *sidecarBridgeSignInState) {
		_, routes, _ := state.edits.over(state.name)
		prefix := strings.TrimSpace(prefix)
		switch {
		case !sidecarBridgePrefixFits(prefix, self.settings.RoutePrefixByteLimit):
			state.routeError = SidecarBridgeFieldInvalid
		case slices.ContainsFunc(routes, func(route sidecarBridgeNameRoute) bool { return route.Prefix == prefix }):
			state.routeError = SidecarBridgeFieldHeld
		case self.settings.RouteLimit <= len(routes):
			state.routeError = SidecarBridgeFieldFull
		default:
			state.routeError = ""
			state.edits.routes = sidecarBridgeRoutesInOrder(append(slices.Clone(routes), sidecarBridgeNameRoute{Prefix: prefix, Mode: SidecarBridgeRouteRequired}))
		}
	})
}

func sidecarBridgeRoutesInOrder(routes []sidecarBridgeNameRoute) []sidecarBridgeNameRoute {
	slices.SortFunc(routes, func(a sidecarBridgeNameRoute, b sidecarBridgeNameRoute) int {
		return strings.Compare(a.Prefix, b.Prefix)
	})
	return routes
}

// Whether a prefix is one the core takes: "/", or segments of a decoded path with
// no "/" at its end.
func sidecarBridgePrefixFits(prefix string, byteLimit int) bool {
	if prefix == "/" {
		return true
	}
	segments, ok := strings.CutPrefix(prefix, "/")
	if !ok || byteLimit < len(prefix) || strings.ContainsAny(prefix, "\\%?#") || strings.ContainsFunc(prefix, unicode.IsControl) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(segments, "/"), func(segment string) bool {
		return segment == "" || segment == "." || segment == ".."
	})
}

func (self *SidecarBridgeSignInViewController) SetRouteMode(prefix string, modeId string) {
	self.edit(true, func(state *sidecarBridgeSignInState) {
		_, routes, _ := state.edits.over(state.name)
		i := slices.IndexFunc(routes, func(route sidecarBridgeNameRoute) bool { return route.Prefix == prefix })
		if 0 <= i && slices.Contains(sidecarBridgeRouteModes, modeId) {
			routes = slices.Clone(routes)
			routes[i].Mode = modeId
			state.edits.routes = routes
		}
	})
}

// Takes a path away, which then asks what the path above it does. "/" stays.
func (self *SidecarBridgeSignInViewController) RemoveRoute(prefix string) {
	self.edit(true, func(state *sidecarBridgeSignInState) {
		if prefix != "/" {
			_, routes, _ := state.edits.over(state.name)
			state.edits.routes = slices.DeleteFunc(slices.Clone(routes), func(route sidecarBridgeNameRoute) bool { return route.Prefix == prefix })
		}
	})
}

// Invites each address of text, which may have many with commas, spaces or lines
// between them. One that is no address adds none of them.
func (self *SidecarBridgeSignInViewController) AddInvites(text string) {
	self.edit(true, func(state *sidecarBridgeSignInState) {
		_, _, invites := state.edits.over(state.name)
		added := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == ';' })
		next := slices.Clone(invites)
		state.inviteError = ""
		for _, email := range added {
			address, err := mail.ParseAddress(email)
			switch {
			case err != nil || address.Address != email || self.settings.InviteByteLimit < len(email):
				state.inviteError = SidecarBridgeFieldInvalid
				return
			case slices.Contains(next, email):
				state.inviteError = SidecarBridgeFieldHeld
				continue
			}
			next = append(next, email)
		}
		if self.settings.InviteLimit < len(next) {
			state.inviteError = SidecarBridgeFieldFull
			return
		}
		if len(invites) < len(next) {
			state.inviteError = ""
			state.edits.invites = next
		}
	})
}

func (self *SidecarBridgeSignInViewController) RemoveInvite(email string) {
	self.edit(true, func(state *sidecarBridgeSignInState) {
		_, _, invites := state.edits.over(state.name)
		// not nil, which is for no edit
		state.edits.invites = append([]string{}, slices.DeleteFunc(slices.Clone(invites), func(held string) bool { return held == email })...)
		state.inviteError = ""
	})
}

// Drops every edit.
func (self *SidecarBridgeSignInViewController) RevertEdits() {
	self.do(func() {
		self.change(func(state *sidecarBridgeSignInState) {
			if state.save == nil || state.save.step != SidecarBridgeStepWorking {
				state.edits, state.save = sidecarBridgeEdits{}, nil
				state.routeError, state.inviteError, state.dropped = "", "", false
			}
		})
	})
}

// What a save writes: what was edited, and the sign-in as it is while what visitors
// agreed to has not ended yet, since saving it ends that.
func (self *sidecarBridgeSignInState) toSave() sidecarBridgeEdits {
	edits := self.edits
	if name := self.name; edits.signIn == nil && name != nil && name.ChargesPending && name.fixed(time.Now()) == "" {
		signIn := name.signIn()
		edits.signIn = &signIn
	}
	return edits
}

func (self *sidecarBridgeSignInState) canSave() bool {
	edits := self.toSave()
	return self.name != nil && edits.any() && (edits.signIn == nil || edits.signIn.audience != "") &&
		(self.save == nil || self.save.step != SidecarBridgeStepWorking)
}

// Shows the save of what was edited, to be confirmed. After one that waits for an
// approval, or for charges to end, it shows the same save again, also where nothing
// is edited and the charges alone are left.
func (self *SidecarBridgeSignInViewController) OpenSave() {
	self.do(func() {
		state := self.current()
		if !state.canSave() {
			return
		}
		self.nextId += 1
		signIn, _, _ := state.edits.over(state.name)
		save := &sidecarBridgeSave{
			id: self.nextId, name: state.name, edits: state.toSave(), step: SidecarBridgeStepConfirm,
			endsCharges: signIn.pays == SidecarBridgePayOff && (state.name.VisitorPays != SidecarBridgePayOff || state.name.ChargesPending),
		}
		if !state.edits.any() {
			save.step, save.part = SidecarBridgeSaveCharges, SidecarBridgePartSignIn
		}
		self.setSave(save)
	})
}

func (self *SidecarBridgeSignInViewController) setSave(save *sidecarBridgeSave) {
	self.change(func(state *sidecarBridgeSignInState) {
		state.save = save
	})
}

// Closes a save that is not being made. What was edited stays.
func (self *SidecarBridgeSignInViewController) CloseSave(id int64) {
	self.do(func() {
		if save := self.current().save; save != nil && save.id == id && save.step != SidecarBridgeStepWorking {
			self.setSave(nil)
		}
	})
}

// Makes the save that is shown, once. One that waited for an approval, or for the
// charges to end, is made again.
func (self *SidecarBridgeSignInViewController) ConfirmSave(id int64) {
	self.do(func() {
		state := self.current()
		save := state.save
		if save == nil || save.id != id || state.name == nil {
			return
		}
		switch save.step {
		case SidecarBridgeStepConfirm:
			if !state.name.same(save.name) {
				self.endSave(save, "", SidecarBridgeStepChanged, "", "")
				return
			}
		case SidecarBridgeSaveApproval, SidecarBridgeSaveCharges:
		default:
			return
		}
		working := *save
		working.step, working.approvalId, working.errorId = SidecarBridgeStepWorking, "", ""
		self.setSave(&working)
		self.write(&working)
	})
}

// Writes the parts that are left, one after the other. One that is refused ends
// the save.
func (self *SidecarBridgeSignInViewController) write(save *sidecarBridgeSave) {
	next := *save
	switch {
	case save.edits.invites != nil:
		next.part = SidecarBridgePartInvites
	case save.edits.routes != nil:
		next.part = SidecarBridgePartRoutes
	case save.edits.signIn != nil:
		next.part = SidecarBridgePartSignIn
	default:
		self.endSave(save, "", SidecarBridgeStepDone, "", "")
		return
	}
	part, edits := next.part, next.edits
	self.setSave(&next)
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarBridgeSignInAnswer, error) {
		switch part {
		case SidecarBridgePartInvites:
			return self.source.setInvites(ctx, self.key, edits.invites)
		case SidecarBridgePartRoutes:
			routesJson, err := json.Marshal(edits.routes)
			if err != nil {
				return nil, err
			}
			answer, err := self.source.setRoutes(ctx, self.key, routesJson)
			if err != nil || !answer.Ok {
				return answer, err
			}
			// the sign-in that is asked for next takes its open paths from what is
			// read
			settleCtx, cancel := context.WithTimeout(ctx, self.settings.SettleTimeout)
			defer cancel()
			return answer, self.source.settle(settleCtx, self.key, routesJson)
		}
		return self.source.setSignIn(ctx, self.key, edits.signIn.audience, edits.signIn.pays)
	}, func(answer *sidecarBridgeSignInAnswer, err error) {
		step, errorId := sidecarBridgeSaveStep(part, next.endsCharges, answer, err)
		if step != SidecarBridgeStepDone {
			approvalId := ""
			if step == SidecarBridgeSaveApproval {
				approvalId = answer.ApprovalId
			}
			self.endSave(&next, part, step, approvalId, errorId)
			return
		}
		written := next
		written.written = append(slices.Clip(next.written), part)
		switch part {
		case SidecarBridgePartInvites:
			written.edits.invites = nil
		case SidecarBridgePartRoutes:
			written.edits.routes = nil
			// a path that asks for no sign-in opens only once the publication
			// says it may
			if answer.GrantNeeded && written.edits.signIn == nil && next.name.fixed(time.Now()) == "" {
				signIn := next.name.signIn()
				written.edits.signIn = &signIn
			}
		default:
			written.edits.signIn = nil
		}
		self.drop(part)
		self.write(&written)
	})
}

// An edit that is written is one no more.
func (self *SidecarBridgeSignInViewController) drop(part string) {
	self.change(func(state *sidecarBridgeSignInState) {
		switch part {
		case SidecarBridgePartInvites:
			state.edits.invites = nil
		case SidecarBridgePartRoutes:
			state.edits.routes = nil
		default:
			state.edits.signIn = nil
		}
	})
}

func (self *SidecarBridgeSignInViewController) endSave(save *sidecarBridgeSave, part string, step string, approvalId string, errorId string) {
	ended := *save
	ended.part, ended.step, ended.approvalId, ended.errorId = part, step, approvalId, errorId
	self.setSave(&ended)
	self.readName()
}

// What an answer of the core comes to for a part: SidecarBridgeStepDone once it is
// written, else where the save ends and the refusal's id.
func sidecarBridgeSaveStep(part string, endsCharges bool, answer *sidecarBridgeSignInAnswer, err error) (step string, errorId string) {
	switch {
	case err != nil || answer == nil:
		return SidecarBridgeStepFailed, ""
	case answer.Ok && answer.Code == "":
		if part != SidecarBridgePartSignIn {
			if answer.Rules == "saved" || answer.Rules == "unchanged" {
				return SidecarBridgeStepDone, ""
			}
			return SidecarBridgeStepFailed, ""
		}
		switch {
		case answer.SignIn != "saved":
			return SidecarBridgeStepFailed, ""
		case endsCharges && !answer.ChargesEnded:
			return SidecarBridgeSaveCharges, ""
		}
		return SidecarBridgeStepDone, ""
	case answer.Ok:
		return SidecarBridgeStepFailed, answer.Code
	}
	switch answer.Code {
	case "approval_pending":
		if answer.ApprovalId == "" {
			return SidecarBridgeStepFailed, ""
		}
		return SidecarBridgeSaveApproval, ""
	case "charges_pending":
		return SidecarBridgeSaveCharges, ""
	case "stale", "unknown_name", "wrong_network":
		return SidecarBridgeStepChanged, answer.Code
	}
	return SidecarBridgeStepFailed, answer.Code
}

// The snapshot now.
func (self *SidecarBridgeSignInViewController) GetSnapshot() *SidecarBridgeSignInSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarBridgeSignInSnapshot{
		Version:       version,
		Read:          state.read.snapshot(),
		Routes:        &SidecarBridgeSignInRouteList{},
		Invites:       &SidecarBridgeSignInInviteList{},
		RouteErrorId:  state.routeError,
		InviteErrorId: state.inviteError,
		Edited:        state.edits.any(),
		CanSave:       state.canSave(),
		EditDropped:   state.dropped,
	}
	name := state.name
	if name == nil {
		return snapshot
	}
	snapshot.Host, snapshot.Port = sidecarViewLine(name.Host), name.Port
	snapshot.Url = name.shownUrl()
	snapshot.ExpiresMillis = name.ExpiresMs
	snapshot.CanEditRules = name.writer
	switch {
	case name.writer:
	case name.roleRefused:
		snapshot.RulesReasonId = SidecarBridgeRulesRole
	default:
		snapshot.RulesReasonId = SidecarBridgeRulesDevice
	}
	snapshot.FixedId = name.fixed(time.Now())
	snapshot.ChargesPending = name.ChargesPending
	signIn, routes, invites := state.edits.over(name)
	snapshot.SignInOn = slices.Contains(sidecarBridgeSignInAudiences, signIn.audience)
	snapshot.AudienceId, snapshot.VisitorsPayId = signIn.audience, signIn.pays
	for _, route := range routes {
		snapshot.Routes.Add(&SidecarBridgeSignInRoute{
			Prefix: route.Prefix, ModeId: route.Mode, Fixed: route.Prefix == "/", Edited: !slices.Contains(name.Routes, route),
		})
	}
	for _, email := range invites {
		snapshot.Invites.Add(&SidecarBridgeSignInInvite{Email: email, Edited: !slices.Contains(name.Invites, email)})
	}
	if save := state.save; save != nil {
		snapshot.Save = &SidecarBridgeSignInSave{
			Id: save.id, StateId: save.step, PartId: save.part, ApprovalId: save.approvalId, ErrorId: save.errorId, EndsCharges: save.endsCharges,
			Parts: save.parts(),
		}
	}
	return snapshot
}

// The parts of the save with what became of each.
func (self *sidecarBridgeSave) parts() *SidecarBridgeSignInPartList {
	left := map[string]bool{
		SidecarBridgePartInvites: self.edits.invites != nil,
		SidecarBridgePartRoutes:  self.edits.routes != nil,
		SidecarBridgePartSignIn:  self.edits.signIn != nil,
	}
	parts := &SidecarBridgeSignInPartList{}
	for _, id := range []string{SidecarBridgePartInvites, SidecarBridgePartRoutes, SidecarBridgePartSignIn} {
		switch {
		case left[id] && id == self.part:
			parts.Add(&SidecarBridgeSignInPart{Id: id, StateId: self.step})
		case left[id]:
			parts.Add(&SidecarBridgeSignInPart{Id: id, StateId: SidecarBridgePartLeft})
		case slices.Contains(self.written, id):
			parts.Add(&SidecarBridgeSignInPart{Id: id, StateId: SidecarBridgeStepDone})
		}
	}
	return parts
}

// The name's address, "" unless it is an https one of this name alone.
func (self *sidecarBridgeName) shownUrl() string {
	parsed, err := url.Parse(self.Url)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		parsed.Hostname() != self.Host && !strings.HasPrefix(parsed.Hostname(), self.Host+".") {
		return ""
	}
	return self.Url
}
