//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendars_view_controller.go -- Calendars (DESIGN-UI.md B18;
// DESIGN-COMPUTE.md §23.6): the calendars that the person's agents may use, adding
// one, which one new events go to, taking one away, and the events of the coming
// days.
//
// Adding goes by steps (SidecarCalendarAdd.StepId): what kind of calendar it is, how
// to reach it, for a server of the person's own its key, and then what the check
// found: which calendar, its name here, and what else its password opens. Nothing is
// written before Save, and Save writes only what the last step showed.
//
// The app password of a calendar, and the address of one that is only read, are
// secrets. They come in by SetSecret alone, which nothing else here is given, and are
// in no snapshot and in no error. They are cleared when the page is hidden, and
// HasSecret says so: the app empties its field then.
//
// A Google or Microsoft calendar is reached through a connection of the person's,
// which Connected services makes (sidecar_connections_view_controller.go). What is
// chosen here is which one.
//
// The words of an event are other people's: an invitation puts anybody's text into a
// calendar. They are shown as text and lead nowhere.

import (
	"bytes"
	"cmp"
	"context"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarCalendarsViewListener interface {
	CalendarsViewChanged()
}

// The kinds of calendar (SidecarCalendarRow.FormId, SidecarCalendarAdd.FormId).
const (
	// iCloud, Fastmail, Nextcloud and other servers: an address, a user name and an
	// app password
	SidecarCalendarFormCaldav = "caldav"
	// an address that shows a calendar and can't change it
	SidecarCalendarFormIcs       = "ics"
	SidecarCalendarFormGoogle    = "google"
	SidecarCalendarFormMicrosoft = "microsoft"
)

// How a calendar was reached the last time its events were read
// (SidecarCalendarRow.StateId).
const (
	SidecarCalendarReached = ""
	// its server takes the password no more: SetAgain
	SidecarCalendarRejected = "rejected"
	// its connection doesn't work on this device: Connected services
	SidecarCalendarNeedsConnection = "needs_connection"
	SidecarCalendarNotReached      = "not_reached"
	// it goes over a device's own connection, which a browser hasn't: the person's
	// apps read it, and ur.io's page doesn't
	SidecarCalendarNeedsApp = "needs_app"
)

// The steps of adding a calendar (SidecarCalendarAdd.StepId).
const (
	SidecarCalendarStepForm    = "form"
	SidecarCalendarStepDetails = "details"
	// the server has a private name of the network: is this its key?
	SidecarCalendarStepKey    = "key"
	SidecarCalendarStepReview = "review"
)

// What is wrong with the name (SidecarCalendarAdd.LabelErrorId).
const (
	SidecarCalendarLabelFine  = ""
	SidecarCalendarLabelTaken = "taken"
	// something else than the letters a to z, digits and dashes
	SidecarCalendarLabelInvalid = "invalid"
)

// What else the app password opens (SidecarCalendarAdd.ReachId), and so where the
// person ends it.
const (
	SidecarCalendarReachNone      = ""
	SidecarCalendarReachIcloud    = "icloud"
	SidecarCalendarReachFastmail  = "fastmail"
	SidecarCalendarReachNextcloud = "nextcloud"
	SidecarCalendarReachOther     = "other"
)

// What is under way (SidecarCalendarsSnapshot.ActId).
const (
	SidecarCalendarActNone    = ""
	SidecarCalendarActSave    = "save"
	SidecarCalendarActRemove  = "remove"
	SidecarCalendarActDefault = "default"
)

// How the last act went (SidecarCalendarsSnapshot.NoticeId).
const (
	SidecarCalendarNoticeNone    = ""
	SidecarCalendarNoticeSaved   = "saved"
	SidecarCalendarNoticeRemoved = "removed"
	// NoticeErrorId says why
	SidecarCalendarNoticeRefused = "refused"
	// it may have been done: the list, once read again, says
	SidecarCalendarNoticeCheck = "check"
)

// Why something was refused (SidecarCalendarAdd.ErrorId,
// SidecarCalendarsSnapshot.NoticeErrorId).
const (
	// the user name or the password
	SidecarCalendarErrorRejected = "rejected"
	// no calendar is there
	SidecarCalendarErrorAddress    = "address"
	SidecarCalendarErrorUnanswered = "unanswered"
	SidecarCalendarErrorTooLarge   = "too_large"
	SidecarCalendarErrorMaxCount   = "max_count"
	// this device may not keep calendars
	SidecarCalendarErrorNotAllowed = "not_allowed"
	// the connection is missing or doesn't work on this device
	SidecarCalendarErrorConnection = "connection"
	// ur.io's page alone: it goes over a device's own connection, so it is set again in
	// an app
	SidecarCalendarErrorNeedsApp = "needs_app"
	// it isn't there any more
	SidecarCalendarErrorGone   = "gone"
	SidecarCalendarErrorFailed = "failed"
)

// One calendar, without its password or address. Immutable.
type SidecarCalendarRow struct {
	Key string `json:"key"`
	// the person's name for it, which their agents use too
	Label string `json:"label"`
	// its own name and its server, "" where Label says it
	Calendar string `json:"calendar"`
	Host     string `json:"host"`
	// a SidecarCalendarForm* value
	FormId    string `json:"form_id"`
	Writable  bool   `json:"writable"`
	IsDefault bool   `json:"is_default"`
	// each device reaches it over its own connection, so its server sees the device's
	// address
	OwnConnection bool `json:"own_connection"`
	// a SidecarCalendar* state
	StateId string `json:"state_id"`
}

type SidecarCalendarRowList struct {
	exportedList[*SidecarCalendarRow]
}

func NewSidecarCalendarRowList() *SidecarCalendarRowList {
	return &SidecarCalendarRowList{
		exportedList: *newExportedList[*SidecarCalendarRow](),
	}
}

// A connection that reaches a calendar.
type SidecarCalendarAccount struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	AccountName string `json:"account_name"`
}

type SidecarCalendarAccountList struct {
	exportedList[*SidecarCalendarAccount]
}

func NewSidecarCalendarAccountList() *SidecarCalendarAccountList {
	return &SidecarCalendarAccountList{
		exportedList: *newExportedList[*SidecarCalendarAccount](),
	}
}

// A calendar that the check found.
type SidecarCalendarFound struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Writable bool   `json:"writable"`
	// its server says that other people see it too
	IsShared bool `json:"is_shared"`
}

type SidecarCalendarFoundList struct {
	exportedList[*SidecarCalendarFound]
}

func NewSidecarCalendarFoundList() *SidecarCalendarFoundList {
	return &SidecarCalendarFoundList{
		exportedList: *newExportedList[*SidecarCalendarFound](),
	}
}

// The calendar that is being added.
type SidecarCalendarAdd struct {
	// a SidecarCalendarStep* value
	StepId string `json:"step_id"`
	// the kinds that can be added here, SidecarCalendarForm* values, and the one
	// that is
	FormIds *StringList `json:"form_ids"`
	FormId  string      `json:"form_id"`
	// one that is in the list is set again: its name stays
	IsSetAgain bool `json:"is_set_again"`

	Address  string `json:"address"`
	Username string `json:"username"`
	// SetSecret was given one, and it is still held
	HasSecret bool `json:"has_secret"`

	// for Google and Microsoft: the connections that reach a calendar. With none the
	// person makes one in Connected services
	AccountsRead *SidecarReadState           `json:"accounts_read"`
	Accounts     *SidecarCalendarAccountList `json:"accounts"`
	AccountKey   string                      `json:"account_key"`

	// The person can choose between the network, which is chosen ahead, and this
	// device's own connection (SetOwnConnection). Never for Google and Microsoft, whose
	// connection has its own way, nor in ur.io's page, which has no connection of its own
	CanChooseConnection bool `json:"can_choose_connection"`
	OwnConnection       bool `json:"own_connection"`
	// how the check reached its server, a SidecarCalendarOver* value, "" before. The
	// network's rules come before the person's choice, so it can be the other one
	OverId string `json:"over_id"`

	CanCheck bool `json:"can_check"`
	Checking bool `json:"checking"`
	// why the last check or Save was refused, a SidecarCalendarError* value
	ErrorId string `json:"error_id"`

	// what the check found: the server's name, every server it asked, and the key of
	// one of the person's own, to compare and confirm
	Host   string      `json:"host"`
	Hosts  *StringList `json:"hosts"`
	KeyHex string      `json:"key_hex"`
	// the calendars there, and the one to add, "" until the person picks
	Found    *SidecarCalendarFoundList `json:"found"`
	FoundKey string                    `json:"found_key"`
	// a SidecarCalendarReach* value
	ReachId string `json:"reach_id"`

	// what it will be called, "" where what was typed can be no name, and what is
	// wrong with it, a SidecarCalendarLabel* value
	Label        string `json:"label"`
	LabelErrorId string `json:"label_error_id"`
	// new events go to it. It is for one that takes them
	CanBeDefault bool `json:"can_be_default"`
	IsDefault    bool `json:"is_default"`

	CanSave bool `json:"can_save"`
}

// One event. Its words are other people's.
type SidecarCalendarEvent struct {
	Key string `json:"key"`
	// the calendar it is in, by the person's name for it
	CalendarLabel string `json:"calendar_label"`
	Title         string `json:"title"`
	// the day it is listed under, today for one that began before, and the last day
	// it goes on to, as "2026-12-26" in the person's zone
	Day     string `json:"day"`
	LastDay string `json:"last_day"`
	AllDay  bool   `json:"all_day"`
	// 0 for a whole day
	StartMillis int64  `json:"start_millis"`
	EndMillis   int64  `json:"end_millis"`
	Repeats     bool   `json:"repeats"`
	Place       string `json:"place"`
	Organizer   string `json:"organizer"`
	PeopleCount int    `json:"people_count"`
	// the first lines of what is written with it
	Notes string `json:"notes"`
	// the person said that they don't come
	Declined bool `json:"declined"`
}

type SidecarCalendarEventList struct {
	exportedList[*SidecarCalendarEvent]
}

func NewSidecarCalendarEventList() *SidecarCalendarEventList {
	return &SidecarCalendarEventList{
		exportedList: *newExportedList[*SidecarCalendarEvent](),
	}
}

// The page as it is now.
type SidecarCalendarsSnapshot struct {
	Version   int64                   `json:"version"`
	Read      *SidecarReadState       `json:"read"`
	Calendars *SidecarCalendarRowList `json:"calendars"`
	CanAdd    bool                    `json:"can_add"`
	// nil while none is being added
	Add *SidecarCalendarAdd `json:"add"`

	// unavailable where this build can't read events
	EventsRead *SidecarReadState         `json:"events_read"`
	Events     *SidecarCalendarEventList `json:"events"`
	// so many days from today on are shown, and whether there can be more
	DayCount     int  `json:"day_count"`
	CanShowLater bool `json:"can_show_later"`
	ShowingLater bool `json:"showing_later"`
	// there were more events than are shown
	Truncated bool `json:"truncated"`

	// what is under way, a SidecarCalendarAct* value, and of which calendar
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// a SidecarCalendarNotice* value, with the calendar's name
	NoticeId      string `json:"notice_id"`
	NoticeName    string `json:"notice_name"`
	NoticeErrorId string `json:"notice_error_id"`
}

// The connections that reach a calendar, by their kind, and the kinds that can be
// connected here.
type sidecarCalendarAccounts struct {
	byForm  map[string][]*SidecarCalendarAccount
	offered map[string]bool
}

// What the check of a calendar found.
type sidecarCalendarChecked struct {
	host    string
	hosts   []string
	reachId string
	overId  string
	// a private server's key, and whether the person has to confirm it: then there
	// is nothing else
	pin      string
	needsPin bool
	found    []*SidecarCalendarFound
	// the only one there, "" where there are more
	foundKey string
}

func (self *sidecarCalendarChecked) of(key string) *SidecarCalendarFound {
	if self == nil {
		return nil
	}
	for _, found := range self.found {
		if found.Key == key {
			return found
		}
	}
	return nil
}

// The events between two times, and how each calendar answered: a SidecarCalendar*
// state by its label.
type sidecarCalendarAgenda struct {
	events    []*sidecarCalendarListed
	stateIds  map[string]string
	truncated bool
}

// An event as the source reads it: times where it has them, else the days it begins
// and ends before.
type sidecarCalendarListed struct {
	uid      string
	calendar string
	title    string
	allDay   bool
	start    time.Time
	end      time.Time
	repeats  bool
	place    string
	host     string
	people   int
	notes    string
	declined bool
}

// Why a calendar was refused, a SidecarCalendarError* value.
type sidecarCalendarRefusedError struct {
	id string
}

func (self *sidecarCalendarRefusedError) Error() string {
	return "calendar refused: " + self.id
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarCalendarsSource interface {
	// Of the member the page opened for alone.
	calendars(ctx context.Context) ([]*sidecarDeskCalendar, error)
	// Hears that they changed, while this device can tell; nil where it can't.
	listenCalendars(changed func()) Sub
	accounts(ctx context.Context) (*sidecarCalendarAccounts, error)
	// Hears that other accounts may be offered, by a newer signed list of services; nil
	// where none comes.
	listenAccounts(changed func()) Sub
	// Asks the calendar's server what is there. It writes nothing.
	check(ctx context.Context, request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error)
	// A sidecarCalendarRefusedError says that nothing was written.
	save(ctx context.Context, request *sidecarCalendarLinkRequest) error
	remove(ctx context.Context, label string) error
	setDefault(ctx context.Context, label string) error
	events(ctx context.Context, start time.Time, end time.Time) (*sidecarCalendarAgenda, error)
}

type sidecarCalendarsSettings struct {
	View *sidecarViewSettings
	// So many days of events are shown at first, and added by ShowLater
	DayCount int
	// The core reads 92 days at once.
	DayMaxCount int
	// The most calendars that a member can have, as the core has it.
	MaxCount int
	// The longest name, as the core has it.
	LabelMaxByteCount int
	// This device has a connection of its own to reach a calendar over: every app, and
	// no browser.
	OwnConnection bool
}

func defaultSidecarCalendarsSettings() *sidecarCalendarsSettings {
	return &sidecarCalendarsSettings{
		View:              defaultSidecarViewSettings(),
		DayCount:          30,
		DayMaxCount:       90,
		MaxCount:          8,
		LabelMaxByteCount: 32,
		OwnConnection:     runtime.GOOS != "js",
	}
}

// What the person has said of the calendar that is being added. Never written once
// it is in the state: a change replaces it.
type sidecarCalendarAdding struct {
	formId string
	// the one that is set again, nil for a new one
	again *sidecarDeskCalendar

	address  string
	username string
	secret   *sidecarTeamSecret
	account  *SidecarCalendarAccount
	// over this device's own connection, in place of the network
	ownConnection bool
	// it is set again where there is no such connection: nothing can be asked here
	needsApp bool

	checking bool
	checked  *sidecarCalendarChecked
	// the key the person confirmed
	pin      string
	foundKey string
	errorId  string

	// as it was typed, "" for the name that is proposed
	name string
	// whether new events go to it, once the person said so
	choseDefault bool
	isDefault    bool
}

func (self *sidecarCalendarAdding) oauth() bool {
	return self.formId == SidecarCalendarFormGoogle || self.formId == SidecarCalendarFormMicrosoft
}

func (self *sidecarCalendarAdding) stepId() string {
	switch {
	case self.formId == "":
		return SidecarCalendarStepForm
	case self.checked == nil:
		return SidecarCalendarStepDetails
	case self.checked.needsPin:
		return SidecarCalendarStepKey
	}
	return SidecarCalendarStepReview
}

// Whether there is all that a check needs.
func (self *sidecarCalendarAdding) told() bool {
	switch self.formId {
	case SidecarCalendarFormCaldav:
		return self.address != "" && self.username != "" && self.secret != nil
	case SidecarCalendarFormIcs:
		return self.secret != nil
	}
	return self.oauth() && self.account != nil
}

// Lets go of what a check found, which is of what was typed before.
func (self *sidecarCalendarAdding) uncheck() {
	self.checking, self.checked, self.pin, self.foundKey, self.errorId = false, nil, "", "", ""
}

type sidecarCalendarsState struct {
	read      sidecarRead
	calendars []*sidecarDeskCalendar

	accountsRead sidecarRead
	accounts     *sidecarCalendarAccounts

	eventsRead sidecarRead
	agenda     *sidecarCalendarAgenda
	events     []*SidecarCalendarEvent
	zone       sidecarZone
	dayCount   int
	// what the events that show were read for
	shownDayCount int

	adding *sidecarCalendarAdding

	actId         string
	actKey        string
	noticeId      string
	noticeName    string
	noticeErrorId string
}

func (self *sidecarCalendarsState) dropNotice() {
	self.noticeId, self.noticeName, self.noticeErrorId = "", "", ""
}

func (self *sidecarCalendarsState) calendar(key string) *sidecarDeskCalendar {
	i := slices.IndexFunc(self.calendars, func(calendar *sidecarDeskCalendar) bool { return calendar.repoId == key })
	if key == "" || i < 0 || self.read.hidden != "" {
		return nil
	}
	return self.calendars[i]
}

func (self *sidecarCalendarsState) taken(label string) bool {
	return slices.ContainsFunc(self.calendars, func(calendar *sidecarDeskCalendar) bool { return calendar.label == label })
}

func (self *sidecarCalendarsState) accountsOf(formId string) []*SidecarCalendarAccount {
	if self.accounts == nil || self.accountsRead.hidden != "" {
		return nil
	}
	return self.accounts.byForm[formId]
}

// The kinds that can be added here.
func (self *sidecarCalendarsState) formIds() []string {
	formIds := []string{}
	for _, formId := range []string{SidecarCalendarFormGoogle, SidecarCalendarFormMicrosoft} {
		if len(self.accountsOf(formId)) != 0 || self.accounts != nil && self.accountsRead.hidden == "" && self.accounts.offered[formId] {
			formIds = append(formIds, formId)
		}
	}
	return append(formIds, SidecarCalendarFormCaldav, SidecarCalendarFormIcs)
}

// What the calendar that is being added will be called, and what is wrong with it.
func (self *sidecarCalendarsState) labelOf(adding *sidecarCalendarAdding, settings *sidecarCalendarsSettings) (label string, errorId string) {
	switch {
	case adding.again != nil:
		return adding.again.label, SidecarCalendarLabelFine
	case strings.TrimSpace(adding.name) == "":
		return self.proposedLabel(adding, settings), SidecarCalendarLabelFine
	}
	label, whole := sidecarCalendarLabelOf(adding.name, settings.LabelMaxByteCount)
	switch {
	case !whole || label == "":
		return "", SidecarCalendarLabelInvalid
	case self.taken(label):
		return label, SidecarCalendarLabelTaken
	}
	return label, SidecarCalendarLabelFine
}

// A name for a calendar whose person gave none: its own, else its server's, and a
// number where another has it.
func (self *sidecarCalendarsState) proposedLabel(adding *sidecarCalendarAdding, settings *sidecarCalendarsSettings) string {
	proposed := "calendar"
	names := []string{}
	if found := adding.checked.of(adding.foundKey); found != nil {
		names = append(names, found.Name)
	}
	if adding.oauth() {
		names = append(names, adding.formId)
	} else if adding.checked != nil {
		names = append(names, sidecarCalendarHostName(adding.checked.host))
	}
	for _, name := range names {
		if label, whole := sidecarCalendarLabelOf(name, settings.LabelMaxByteCount); whole && label != "" {
			proposed = label
			break
		}
	}
	label := proposed
	for i := 2; self.taken(label); i += 1 {
		suffix := "-" + strconv.Itoa(i)
		label = strings.TrimRight(proposed[:min(len(proposed), settings.LabelMaxByteCount-len(suffix))], "-") + suffix
	}
	return label
}

// text as a name that a calendar can have: lower case letters, digits and dashes.
// Whether all of it could be kept.
func sidecarCalendarLabelOf(text string, maxByteCount int) (label string, whole bool) {
	whole = true
	written := strings.Builder{}
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case 'a' <= r && r <= 'z' || '0' <= r && r <= '9':
			if dash && written.Len() != 0 {
				written.WriteByte('-')
			}
			dash = false
			written.WriteRune(r)
		case r == '-' || r == '_' || r == '.' || r == '\'' || unicode.IsSpace(r):
			dash = true
		default:
			whole = false
		}
	}
	label = written.String()
	return strings.TrimRight(label[:min(len(label), maxByteCount)], "-"), whole
}

// What a server is known by: "fastmail" of caldav.fastmail.com.
func sidecarCalendarHostName(host string) string {
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return host
	}
	name := parts[len(parts)-2]
	if 2 < len(parts) && len(name) <= 3 {
		// as in example.co.uk
		return parts[len(parts)-3]
	}
	return name
}

// Whether new events go to the calendar that is being added: as the person said,
// else where none takes them yet.
func (self *sidecarCalendarsState) becomesDefault(adding *sidecarCalendarAdding) bool {
	found := adding.checked.of(adding.foundKey)
	switch {
	case found == nil || !found.Writable:
		return false
	case adding.choseDefault:
		return adding.isDefault
	case adding.again != nil:
		return adding.again.chosen
	}
	return !slices.ContainsFunc(self.calendars, func(calendar *sidecarDeskCalendar) bool { return calendar.chosen && calendar.writable })
}

func (self *sidecarCalendarsState) canAdd(settings *sidecarCalendarsSettings) bool {
	return self.read.answered && self.read.hidden == "" && len(self.calendars) < settings.MaxCount
}

func (self *sidecarCalendarsState) canCheck() bool {
	return self.adding != nil && self.actId == "" && !self.adding.checking && self.adding.told() && !self.adding.needsApp
}

func (self *sidecarCalendarsState) canSave(settings *sidecarCalendarsSettings) bool {
	adding := self.adding
	if adding == nil || self.actId != "" || adding.checking || !adding.told() || adding.stepId() != SidecarCalendarStepReview ||
		adding.checked.of(adding.foundKey) == nil {
		return false
	}
	_, labelErrorId := self.labelOf(adding, settings)
	return labelErrorId == SidecarCalendarLabelFine
}

// What a check or a save asks for. It has the secret: it is made for the call and
// kept nowhere.
func (self *sidecarCalendarsState) request(settings *sidecarCalendarsSettings) *sidecarCalendarLinkRequest {
	adding := self.adding
	label, _ := self.labelOf(adding, settings)
	if label == "" {
		// a check needs one, and the person is asked for a better one after it
		label = self.proposedLabel(adding, settings)
	}
	request := &sidecarCalendarLinkRequest{
		Label:    label,
		Form:     sidecar.CalendarLinkForm(adding.formId),
		Egress:   adding.egress(),
		Pin:      adding.pin,
		Calendar: adding.foundKey,
		Default:  self.becomesDefault(adding),
	}
	switch adding.formId {
	case SidecarCalendarFormCaldav:
		request.Address, request.Username, request.Secret = adding.address, adding.username, adding.secret.text()
	case SidecarCalendarFormIcs:
		request.Secret, request.Calendar = adding.secret.text(), ""
	default:
		request.Connection = adding.account.Label
	}
	return request
}

// Calendars. Its methods return at once and are safe for concurrent use.
type SidecarCalendarsViewController struct {
	*sidecarView[sidecarCalendarsState]
	source   sidecarCalendarsSource
	settings *sidecarCalendarsSettings

	// the view's goroutine's own
	reader   *sidecarReader[sidecarCalendarsState, []*sidecarDeskCalendar]
	accounts *sidecarReader[sidecarCalendarsState, *sidecarCalendarAccounts]
	agenda   *sidecarReader[sidecarCalendarsState, *sidecarCalendarAgenda]
	checks   sidecarViewAsks
	acts     sidecarViewSends
}

func newSidecarCalendarsViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarCalendarsSource,
	settings *sidecarCalendarsSettings,
) *SidecarCalendarsViewController {
	self := &SidecarCalendarsViewController{
		source:   source,
		settings: settings,
	}
	opening := sidecarCalendarsState{dayCount: settings.DayCount}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, opening, sidecarViewHooks[sidecarCalendarsState]{
		member: member,
		left: func(state *sidecarCalendarsState) {
			state.read.hidden = SidecarReadNotAllowed
			state.eventsRead.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		forget: func(state *sidecarCalendarsState) {
			state.forgetSecret()
			if state.read.hidden != "" {
				state.calendars, state.agenda, state.events, state.adding = nil, nil, nil, nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarCalendarsState, []*sidecarDeskCalendar]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCalendarsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) ([]*sidecarDeskCalendar, error) {
			calendars, err := source.calendars(ctx)
			if err == nil && !sidecarDeskCalendarsTold(calendars) {
				err = &sidecarReadError{}
			}
			return calendars, err
		},
		set: func(state *sidecarCalendarsState, calendars []*sidecarDeskCalendar) bool {
			state.calendars = calendars
			return len(calendars) == 0
		},
		done: func(err error) {
			if err == nil {
				self.readEvents(false)
			}
		},
	}
	self.accounts = &sidecarReader[sidecarCalendarsState, *sidecarCalendarAccounts]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCalendarsState) *sidecarRead { return &state.accountsRead },
		read:   source.accounts,
		set: func(state *sidecarCalendarsState, accounts *sidecarCalendarAccounts) bool {
			state.accounts = accounts
			state.findAccount()
			return len(accounts.byForm) == 0
		},
	}
	self.agenda = &sidecarReader[sidecarCalendarsState, *sidecarCalendarAgenda]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCalendarsState) *sidecarRead { return &state.eventsRead },
		read: func(ctx context.Context) (*sidecarCalendarAgenda, error) {
			state := self.current()
			today := state.zone.midnight(time.Now())
			return source.events(ctx, today, today.AddDate(0, 0, state.dayCount))
		},
		set: func(state *sidecarCalendarsState, agenda *sidecarCalendarAgenda) bool {
			state.agenda, state.shownDayCount = agenda, state.dayCount
			state.showEvents(time.Now())
			return len(state.events) == 0
		},
	}
	return self
}

// The first moment of at's day.
func (self sidecarZone) midnight(at time.Time) time.Time {
	at = self.at(at.UnixMilli())
	return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location())
}

// Clears the secret in place, and with it what was checked by it: Save would need it.
func (self *sidecarCalendarsState) forgetSecret() {
	if self.adding == nil {
		return
	}
	adding := *self.adding
	adding.checking = false
	if adding.secret != nil {
		adding.secret.clear()
		adding.secret = nil
		adding.uncheck()
	}
	self.adding = &adding
}

func (self *SidecarCalendarsViewController) AddListener(listener SidecarCalendarsViewListener) Sub {
	return self.listen(listener.CalendarsViewChanged)
}

func (self *SidecarCalendarsViewController) start() {
	if sub := self.source.listenCalendars(func() {
		self.do(func() { self.reader.ask(false) })
	}); sub != nil {
		self.keep(sub)
	}
	if sub := self.source.listenAccounts(func() {
		self.do(func() { self.accounts.ask(false) })
	}); sub != nil {
		self.keep(sub)
	}
	self.reader.ask(false)
	// the person may come back from Connected services
	self.accounts.ask(false)
}

// Reads the events of the calendars there are.
func (self *SidecarCalendarsViewController) readEvents(asked bool) {
	if len(self.current().calendars) != 0 {
		self.agenda.ask(asked)
		return
	}
	self.agenda.drop()
	self.change(func(state *sidecarCalendarsState) {
		state.agenda, state.events = nil, nil
		if state.eventsRead.hidden == "" {
			state.eventsRead.answer(true)
		}
	})
}

// Reads the page again: the person's Retry or pull.
func (self *SidecarCalendarsViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		self.accounts.ask(true)
		if self.current().read.answered {
			self.readEvents(true)
		}
	})
}

// The person's time zone, by its IANA name and its offset from UTC now, which
// counts where the name is not known. Set it before Start, and as it changes.
func (self *SidecarCalendarsViewController) SetTimeZone(name string, offsetSeconds int) {
	zone := sidecarZoneOf(name, offsetSeconds)
	self.do(func() {
		before := self.current().zone
		if before.name == zone.name && before.offsetSeconds == zone.offsetSeconds {
			return
		}
		self.change(func(state *sidecarCalendarsState) {
			state.zone = zone
			state.showEvents(time.Now())
		})
		if self.current().eventsRead.answered {
			self.readEvents(false)
		}
	})
}

// Shows the events of more days.
func (self *SidecarCalendarsViewController) ShowLater() {
	self.do(func() {
		state := self.current()
		if !state.canShowLater(self.settings) {
			return
		}
		self.change(func(state *sidecarCalendarsState) {
			state.dayCount = min(state.dayCount+self.settings.DayCount, self.settings.DayMaxCount)
		})
		self.readEvents(true)
	})
}

func (self *sidecarCalendarsState) canShowLater(settings *sidecarCalendarsSettings) bool {
	return self.eventsRead.answered && self.dayCount == self.shownDayCount && self.dayCount < settings.DayMaxCount &&
		len(self.calendars) != 0 && (self.agenda == nil || !self.agenda.truncated)
}

// The layout of a day, as an event's Day has it.
const sidecarCalendarDayLayout = "2006-01-02"

// Works out the events that show, in a state that is being changed.
func (self *sidecarCalendarsState) showEvents(now time.Time) {
	self.events = nil
	if self.agenda == nil {
		return
	}
	today := self.zone.midnight(now).Format(sidecarCalendarDayLayout)
	keys := map[string]int{}
	for _, listed := range self.agenda.events {
		event := &SidecarCalendarEvent{
			CalendarLabel: listed.calendar,
			Title:         sidecarShownName(listed.title),
			AllDay:        listed.allDay,
			Repeats:       listed.repeats,
			Place:         sidecarShownName(listed.place),
			Organizer:     sidecarShownName(listed.host),
			PeopleCount:   max(0, listed.people),
			Notes:         strings.TrimSpace(sidecarShownText(listed.notes)),
			Declined:      listed.declined,
		}
		// it ends before its end, so one that ends at midnight is not of that day
		if listed.allDay {
			event.Day = listed.start.Format(sidecarCalendarDayLayout)
			event.LastDay = max(event.Day, listed.end.AddDate(0, 0, -1).Format(sidecarCalendarDayLayout))
		} else {
			event.StartMillis, event.EndMillis = listed.start.UnixMilli(), max(listed.start.UnixMilli(), listed.end.UnixMilli())
			event.Day = self.zone.at(event.StartMillis).Format(sidecarCalendarDayLayout)
			event.LastDay = max(event.Day, self.zone.at(event.EndMillis-1).Format(sidecarCalendarDayLayout))
		}
		if event.LastDay < today {
			continue
		}
		event.Key = strings.Join([]string{listed.calendar, listed.uid, event.Day, strconv.FormatInt(event.StartMillis, 10)}, "\n")
		event.Day = max(event.Day, today)
		if keys[event.Key] += 1; 1 < keys[event.Key] {
			event.Key += "\n" + strconv.Itoa(keys[event.Key])
		}
		self.events = append(self.events, event)
	}
	slices.SortStableFunc(self.events, func(a *SidecarCalendarEvent, b *SidecarCalendarEvent) int {
		return cmp.Or(
			cmp.Compare(a.Day, b.Day),
			cmp.Compare(a.StartMillis, b.StartMillis),
			cmp.Compare(a.Title, b.Title),
			cmp.Compare(a.Key, b.Key),
		)
	})
}

// Changes what the person has said of the calendar that is being added. Nothing
// while it is written.
func (self *SidecarCalendarsViewController) say(change func(state *sidecarCalendarsState, adding *sidecarCalendarAdding)) {
	self.change(func(state *sidecarCalendarsState) {
		if state.adding == nil || state.actId == SidecarCalendarActSave {
			return
		}
		adding := *state.adding
		change(state, &adding)
		state.adding = &adding
	})
}

// The same for what a check asked with: what it found is let go of.
func (self *SidecarCalendarsViewController) sayDetails(change func(state *sidecarCalendarsState, adding *sidecarCalendarAdding)) {
	if self.current().actId == SidecarCalendarActSave {
		return
	}
	self.checks.drop()
	self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
		adding.uncheck()
		change(state, adding)
	})
}

// Begins to add a calendar.
func (self *SidecarCalendarsViewController) OpenAdd() {
	self.do(func() {
		if self.current().actId != "" || !self.current().canAdd(self.settings) {
			return
		}
		self.checks.drop()
		self.change(func(state *sidecarCalendarsState) {
			state.forgetSecret()
			state.dropNotice()
			state.adding = &sidecarCalendarAdding{}
		})
	})
}

// Sets the calendar of key again, whose server takes its password no more: with a new
// one, under the same name and over the same connection. A Google or Microsoft one is connected again in Connected
// services.
func (self *SidecarCalendarsViewController) SetAgain(key string) {
	self.do(func() {
		calendar := self.current().calendar(key)
		if calendar == nil || self.current().actId != "" || calendar.form != SidecarCalendarFormCaldav && calendar.form != SidecarCalendarFormIcs {
			return
		}
		self.checks.drop()
		self.change(func(state *sidecarCalendarsState) {
			state.forgetSecret()
			state.dropNotice()
			adding := &sidecarCalendarAdding{formId: calendar.form, again: calendar, ownConnection: calendar.ownConnection()}
			adding.needsApp = adding.ownConnection && !self.settings.OwnConnection
			if calendar.form == SidecarCalendarFormCaldav {
				adding.address = calendar.host
			}
			state.adding = adding
		})
	})
}

// Closes it without adding anything. One that is being saved goes on, and the notice
// says how that went.
func (self *SidecarCalendarsViewController) CloseAdd() {
	self.do(func() {
		self.checks.drop()
		self.change(func(state *sidecarCalendarsState) {
			state.forgetSecret()
			state.adding = nil
		})
	})
}

// Goes a step back: from what the check found to what was typed, from there to the
// kinds, and from the kinds out.
func (self *SidecarCalendarsViewController) Back() {
	self.do(func() {
		state := self.current()
		if state.adding == nil || state.actId == SidecarCalendarActSave {
			return
		}
		self.checks.drop()
		self.change(func(state *sidecarCalendarsState) {
			adding := *state.adding
			switch step := adding.stepId(); {
			case step == SidecarCalendarStepKey || step == SidecarCalendarStepReview:
				adding.uncheck()
				state.adding = &adding
			case step == SidecarCalendarStepDetails && adding.again == nil:
				state.forgetSecret()
				state.adding = &sidecarCalendarAdding{}
			default:
				state.forgetSecret()
				state.adding = nil
			}
		})
	})
}

// Chooses the kind of the calendar. Where one connection alone reaches it, it is
// checked at once.
func (self *SidecarCalendarsViewController) ChooseForm(formId string) {
	self.do(func() {
		state := self.current()
		if state.adding == nil || state.adding.again != nil || !slices.Contains(state.formIds(), formId) {
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
			if adding.formId != formId {
				adding.secret.clear()
				*adding = sidecarCalendarAdding{formId: formId, name: adding.name}
			}
		})
		self.change(func(state *sidecarCalendarsState) { state.findAccount() })
		if self.current().adding.oauth() {
			self.check()
		}
	})
}

// Chooses the connection of the calendar that is being added where there is one
// alone, and lets go of one that is no more. In a state that is being changed.
func (self *sidecarCalendarsState) findAccount() {
	if self.adding == nil || !self.adding.oauth() || self.actId == SidecarCalendarActSave {
		return
	}
	accounts := self.accountsOf(self.adding.formId)
	if self.adding.account != nil && slices.ContainsFunc(accounts, func(account *SidecarCalendarAccount) bool { return account.Key == self.adding.account.Key }) {
		return
	}
	adding := *self.adding
	if adding.account != nil {
		adding.account = nil
		adding.uncheck()
	}
	if len(accounts) == 1 {
		adding.account = accounts[0]
	}
	self.adding = &adding
}

// The server of the calendar, or its address there.
func (self *SidecarCalendarsViewController) SetAddress(address string) {
	self.do(func() {
		address := strings.TrimSpace(address)
		if adding := self.current().adding; adding == nil || adding.address == address {
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) { adding.address = address })
	})
}

func (self *SidecarCalendarsViewController) SetUsername(username string) {
	self.do(func() {
		username := strings.TrimSpace(username)
		if adding := self.current().adding; adding == nil || adding.username == username {
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) { adding.username = username })
	})
}

// The app password, or the address of a calendar that is only read: a secret, in no
// snapshot. The bytes are copied, so the app clears its own. Empty for none.
func (self *SidecarCalendarsViewController) SetSecret(secret []byte) {
	held := newSidecarTeamSecret(bytes.Clone(bytes.TrimSpace(secret)))
	self.do(func() {
		state := self.current()
		if state.adding == nil || state.adding.oauth() || state.actId == SidecarCalendarActSave || self.stopped {
			held.clear()
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
			adding.secret.clear()
			adding.secret = held
		})
	})
}

// Chooses the connection that reaches the calendar.
func (self *SidecarCalendarsViewController) ChooseAccount(key string) {
	self.do(func() {
		state := self.current()
		if state.adding == nil || !state.adding.oauth() {
			return
		}
		accounts := state.accountsOf(state.adding.formId)
		i := slices.IndexFunc(accounts, func(account *SidecarCalendarAccount) bool { return account.Key == key })
		if i < 0 {
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) { adding.account = accounts[i] })
	})
}

// Asks the calendar's server what is there. Nothing is written.
func (self *SidecarCalendarsViewController) Check() {
	self.do(self.check)
}

// Says that keyHex is the key of the person's own server, as the page showed it, and
// checks on.
func (self *SidecarCalendarsViewController) ConfirmKey(keyHex string) {
	self.do(func() {
		adding := self.current().adding
		if adding == nil || adding.stepId() != SidecarCalendarStepKey || keyHex == "" || adding.checked.pin != keyHex {
			return
		}
		self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) { adding.pin = keyHex })
		self.check()
	})
}

func (self *SidecarCalendarsViewController) check() {
	if !self.current().canCheck() {
		return
	}
	request := self.current().request(self.settings)
	// what is there is asked for, not the one that was picked before
	request.Calendar, request.Default = "", false
	self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
		adding.checking, adding.errorId = true, ""
	})
	sidecarViewAsk(self.sidecarView, &self.checks, func(ctx context.Context) (*sidecarCalendarChecked, error) {
		return self.source.check(ctx, request)
	}, func(checked *sidecarCalendarChecked, err error) {
		self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
			pin := adding.pin
			adding.uncheck()
			switch {
			case err != nil:
				adding.errorId = sidecarCalendarErrorId(err)
			case checked.needsPin && (checked.pin == "" || pin != "") || !checked.needsPin && len(checked.found) == 0:
				adding.errorId = SidecarCalendarErrorAddress
			default:
				adding.checked, adding.pin, adding.foundKey = checked, pin, checked.foundKey
				if adding.again != nil && adding.foundKey == "" {
					adding.foundKey = checked.named(adding.again.calendar)
				}
			}
		})
	})
}

// The one calendar of that name, "" for none or more.
func (self *sidecarCalendarChecked) named(name string) string {
	key := ""
	for _, found := range self.found {
		if found.Name == sidecarShownName(name) {
			if key != "" {
				return ""
			}
			key = found.Key
		}
	}
	return key
}

func sidecarCalendarErrorId(err error) string {
	if refused, ok := err.(*sidecarCalendarRefusedError); ok {
		return refused.id
	}
	return SidecarCalendarErrorFailed
}

// Picks the calendar to add among those the check found.
func (self *SidecarCalendarsViewController) ChooseFound(key string) {
	self.do(func() {
		adding := self.current().adding
		if adding == nil || adding.checked.of(key) == nil {
			return
		}
		self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
			adding.foundKey, adding.errorId = key, ""
		})
	})
}

// What the person calls the calendar, as they typed it: Label says what becomes of
// it. "" for the name that is proposed.
func (self *SidecarCalendarsViewController) SetName(name string) {
	self.do(func() {
		self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) { adding.name = name })
	})
}

// Whether new events go to the calendar that is being added.
func (self *SidecarCalendarsViewController) SetAddDefault(isDefault bool) {
	self.do(func() {
		self.say(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
			adding.choseDefault, adding.isDefault = true, isDefault
		})
	})
}

// Adds the calendar as the last step shows it.
func (self *SidecarCalendarsViewController) Save() {
	self.do(func() {
		state := self.current()
		if !state.canSave(self.settings) {
			return
		}
		adding := state.adding
		request := state.request(self.settings)
		self.change(func(state *sidecarCalendarsState) {
			state.dropNotice()
			state.actId = SidecarCalendarActSave
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
			return true, self.source.save(ctx, request)
		}, func(_ bool, err error) {
			request.Secret = ""
			self.change(func(state *sidecarCalendarsState) { state.saved(adding, request.Label, err) })
			self.reader.ask(false)
		})
	})
}

func (self *sidecarCalendarsState) saved(adding *sidecarCalendarAdding, label string, err error) {
	self.actId = SidecarCalendarActNone
	if err == nil {
		self.forgetSecret()
		self.adding = nil
		self.noticeId, self.noticeName = SidecarCalendarNoticeSaved, label
		return
	}
	errorId := sidecarCalendarErrorId(err)
	if self.adding == nil || errorId == SidecarCalendarErrorFailed {
		// nobody knows whether it was written, or the page has let go of it
		self.forgetSecret()
		self.adding = nil
		self.noticeId, self.noticeName, self.noticeErrorId = SidecarCalendarNoticeRefused, label, errorId
		if errorId == SidecarCalendarErrorFailed {
			self.noticeId, self.noticeErrorId = SidecarCalendarNoticeCheck, ""
		}
		return
	}
	next := *self.adding
	switch errorId {
	case SidecarCalendarErrorRejected, SidecarCalendarErrorAddress, SidecarCalendarErrorConnection:
		// what was typed is wrong now
		next.uncheck()
	}
	next.errorId = errorId
	self.adding = &next
}

// Sends new events to the calendar of key, where an agent names none.
func (self *SidecarCalendarsViewController) SetDefault(key string) {
	self.do(func() {
		if calendar := self.current().calendar(key); calendar != nil && calendar.writable && !calendar.chosen {
			self.act(SidecarCalendarActDefault, calendar, self.source.setDefault)
		}
	})
}

// Takes the calendar of key away from this person's devices and agents. Nothing in it
// changes. The app asks first.
func (self *SidecarCalendarsViewController) Remove(key string) {
	self.do(func() {
		if calendar := self.current().calendar(key); calendar != nil {
			self.act(SidecarCalendarActRemove, calendar, self.source.remove)
		}
	})
}

func (self *SidecarCalendarsViewController) act(actId string, calendar *sidecarDeskCalendar, write func(ctx context.Context, label string) error) {
	if self.current().actId != "" {
		return
	}
	self.change(func(state *sidecarCalendarsState) {
		state.dropNotice()
		state.actId, state.actKey = actId, calendar.repoId
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, write(ctx, calendar.label)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarCalendarsState) {
			state.actId, state.actKey = "", ""
			switch errorId := sidecarCalendarErrorId(err); {
			case err == nil && actId == SidecarCalendarActRemove:
				state.calendars = slices.DeleteFunc(slices.Clone(state.calendars), func(held *sidecarDeskCalendar) bool { return held.repoId == calendar.repoId })
				state.noticeId, state.noticeName = SidecarCalendarNoticeRemoved, calendar.label
			case err == nil:
			case errorId == SidecarCalendarErrorFailed:
				state.noticeId, state.noticeName = SidecarCalendarNoticeCheck, calendar.label
			default:
				state.noticeId, state.noticeName, state.noticeErrorId = SidecarCalendarNoticeRefused, calendar.label, errorId
			}
		})
		self.reader.ask(false)
	})
}

// The notice was seen.
func (self *SidecarCalendarsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarCalendarsState) { state.dropNotice() })
	})
}

func (self *SidecarCalendarsViewController) GetSnapshot() *SidecarCalendarsSnapshot {
	return self.GetSnapshotSince(0)
}

// The whole page now, whatever version the app holds.
func (self *SidecarCalendarsViewController) GetSnapshotSince(version int64) *SidecarCalendarsSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarCalendarsSnapshot{
		Version:       nowVersion,
		Read:          now.read.snapshot(),
		Calendars:     NewSidecarCalendarRowList(),
		CanAdd:        now.canAdd(self.settings),
		EventsRead:    now.eventsRead.snapshot(),
		Events:        NewSidecarCalendarEventList(),
		DayCount:      now.shownDayCount,
		CanShowLater:  now.canShowLater(self.settings),
		ShowingLater:  now.shownDayCount != 0 && now.dayCount != now.shownDayCount && !now.eventsRead.failed,
		Truncated:     now.agenda != nil && now.agenda.truncated,
		ActId:         now.actId,
		ActKey:        now.actKey,
		NoticeId:      now.noticeId,
		NoticeName:    now.noticeName,
		NoticeErrorId: now.noticeErrorId,
	}
	for _, calendar := range now.calendars {
		snapshot.Calendars.Add(now.row(calendar, self.settings))
	}
	snapshot.Events.addAll(now.events...)
	if now.adding != nil {
		snapshot.Add = now.add(self.settings)
	}
	return snapshot
}

func (self *sidecarCalendarsState) row(calendar *sidecarDeskCalendar, settings *sidecarCalendarsSettings) *SidecarCalendarRow {
	shown := calendar.snapshot()
	row := &SidecarCalendarRow{
		Key: shown.RepoId, Label: shown.Label, Calendar: shown.Calendar, Host: shown.Host,
		FormId: calendar.form, Writable: shown.Writable, IsDefault: shown.IsDefault, OwnConnection: calendar.ownConnection(),
	}
	if self.agenda != nil {
		row.StateId = self.agenda.stateIds[calendar.label]
	}
	if row.StateId == SidecarCalendarRejected && (calendar.form == SidecarCalendarFormGoogle || calendar.form == SidecarCalendarFormMicrosoft) {
		row.StateId = SidecarCalendarNeedsConnection
	}
	if row.StateId == SidecarCalendarNotReached && row.OwnConnection && !settings.OwnConnection {
		row.StateId = SidecarCalendarNeedsApp
	}
	return row
}

func (self *sidecarCalendarsState) add(settings *sidecarCalendarsSettings) *SidecarCalendarAdd {
	adding := self.adding
	found := adding.checked.of(adding.foundKey)
	add := &SidecarCalendarAdd{
		StepId:              adding.stepId(),
		FormIds:             NewStringList(),
		FormId:              adding.formId,
		IsSetAgain:          adding.again != nil,
		Address:             adding.address,
		Username:            adding.username,
		HasSecret:           adding.secret != nil,
		AccountsRead:        self.accountsRead.snapshot(),
		Accounts:            NewSidecarCalendarAccountList(),
		CanChooseConnection: adding.ownWay() && settings.OwnConnection,
		OwnConnection:       adding.ownConnection,
		CanCheck:            self.canCheck(),
		Checking:            adding.checking,
		ErrorId:             adding.errorId,
		Hosts:               NewStringList(),
		Found:               NewSidecarCalendarFoundList(),
		FoundKey:            adding.foundKey,
		CanBeDefault:        found != nil && found.Writable,
		IsDefault:           self.becomesDefault(adding),
		CanSave:             self.canSave(settings),
	}
	add.FormIds.addAll(self.formIds()...)
	if adding.needsApp {
		add.ErrorId = SidecarCalendarErrorNeedsApp
	}
	if adding.oauth() {
		add.Accounts.addAll(self.accountsOf(adding.formId)...)
	}
	if adding.account != nil {
		add.AccountKey = adding.account.Key
	}
	if checked := adding.checked; checked != nil {
		add.Host, add.KeyHex, add.ReachId, add.OverId = checked.host, checked.pin, checked.reachId, checked.overId
		add.Hosts.addAll(checked.hosts...)
		add.Found.addAll(checked.found...)
		add.Label, add.LabelErrorId = self.labelOf(adding, settings)
	}
	return add
}
