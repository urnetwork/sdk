//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_publish_name_view_controller.go -- the public names of one computer of
// the person's (DESIGN-UI.md, BR6): the list, and the sheet that gives one of its
// ports a name. Publish files a request on that computer, and nothing is open
// before a person has approved it under Pending approvals: no action here approves.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Why a computer's ports can have no public names (SidecarPublishNameSnapshot.UnavailableId).
const (
	// it runs a version from before this
	SidecarPublishNameUnavailableOldDevice = "old_device"
	// it is a phone or a browser, or runs neither ur nor a Mac's app
	SidecarPublishNameUnavailableNone = "none"
	// a cloud computer that isn't running, or whose agents' part doesn't answer
	SidecarPublishNameUnavailableEnclave = "enclave"
)

// Where a name stands (SidecarPublishedName.StateId).
const (
	// its approval waits for the person
	SidecarPublishNameStateAsking = "asking"
	// approved, and its certificate is on the way
	SidecarPublishNameStateOpening = "opening"
	SidecarPublishNameStateOpen    = "open"
	// it was open before ur or the app started again on the computer, nobody can reach
	// it now, and it opens by itself: SidecarPublishedName.WaitsId says what it waits for
	SidecarPublishNameStateWaiting = "waiting"
	SidecarPublishNameStateEnded   = "ended"
)

// What a waiting name waits for (SidecarPublishedName.WaitsId).
const (
	// the computer to reach the network
	SidecarPublishNameWaitsNetwork = "network"
	// a program on the port
	SidecarPublishNameWaitsPortClosed = "port_closed"
	// the approved program: another one is on the port, or one that the computer can't
	// tell from it
	SidecarPublishNameWaitsChanged = "changed"
	// the plan, or with SidecarPublishedName.Limit a limit of it
	SidecarPublishNameWaitsPlan  = "plan"
	SidecarPublishNameWaitsRules = "rules"
	// the name: another device has it
	SidecarPublishNameWaitsTaken = "taken"
	// it couldn't be opened, and the computer tries again
	SidecarPublishNameWaitsFailed = "failed"
)

// Why a name ended, or was never opened (SidecarPublishedName.EndedId).
const (
	SidecarPublishNameEndedRestarted   = "restarted"
	SidecarPublishNameEndedTime        = "time"
	SidecarPublishNameEndedStopped     = "stopped"
	SidecarPublishNameEndedRefused     = "refused"
	SidecarPublishNameEndedUnanswered  = "unanswered"
	SidecarPublishNameEndedChanged     = "changed"
	SidecarPublishNameEndedPortClosed  = "port_closed"
	SidecarPublishNameEndedRules       = "rules"
	SidecarPublishNameEndedTaken       = "taken"
	SidecarPublishNameEndedCertificate = "certificate"
	// the plan's limit, or a new network's: SidecarPublishedName.Limit says it
	SidecarPublishNameEndedLimit = "limit"
	// of a cloud computer: its internet access was turned off
	SidecarPublishNameEndedNoInternet = "no_internet"
	SidecarPublishNameEndedFailed     = "failed"
)

// Where the sheet's Publish is (SidecarPublishNameForm.StepId), "" before it.
const (
	SidecarPublishNameStepWorking = "working"
	SidecarPublishNameStepFailed  = "failed"
	// what the sheet showed is not what is true now: it shows what is
	SidecarPublishNameStepChanged = "changed"
)

// What is wrong in the sheet (PortErrorId, NameErrorId and ErrorId of
// SidecarPublishNameForm, and ErrorId of SidecarPublishedName).
const (
	// the text is no port, or no name
	SidecarPublishNameErrorInvalid    = "invalid"
	SidecarPublishNameErrorPortClosed = "port_closed"
	SidecarPublishNameErrorPortOwn    = "port_own"
	SidecarPublishNameErrorTaken      = "taken"
	SidecarPublishNameErrorRules      = "rules"
	SidecarPublishNameErrorLimit      = "limit"
	// whether the computer did it isn't known
	SidecarPublishNameErrorNotReached = "not_reached"
	// ErrorId, in the sheet of a cloud computer: it has no internet access
	// (SidecarBridgeSnapshot.Enclave.Internet), so strangers can't reach it either
	SidecarPublishNameErrorNoInternet = "no_internet"
	SidecarPublishNameErrorFailed     = "failed"

	// an own address alone, NameErrorId: this computer has another name with it
	SidecarPublishNameErrorOwnTaken = "own_taken"
	// ErrorId, in the sheet: this computer can't get certificates for own addresses
	SidecarPublishNameErrorOwnNone = "own_none"
	// ErrorId of a name whose address could not be added to the network's zone, or
	// taken out of it: only an Owner or Admin can
	SidecarPublishNameErrorRole = "role"
	// the network's sign-in is missing or asked for again: nothing was changed, and the
	// same press works after it
	SidecarPublishNameErrorSignIn = "sign_in"
	// the plan's DNS entries are used up
	SidecarPublishNameErrorEntries = "entries"
	// a new network can't have one more address before UntilErrorMillis
	SidecarPublishNameErrorFirstDays = "first_days"
	// a restricted network can't have one more address
	SidecarPublishNameErrorRestricted = "restricted"
	// the address leads to another name of the network already
	SidecarPublishNameErrorMapped = "mapped"
	// the server refused the address
	SidecarPublishNameErrorRefused = "address_refused"
)

// Where an own address stands (SidecarPublishedName.OwnStateId), "" for a name with
// none, and for one that asks or has ended.
const (
	// the network's zone doesn't have it, and nothing else is missing: AllowHost
	SidecarPublishNameOwnUnallowed = "unallowed"
	// the server checks it, which takes about ten minutes
	SidecarPublishNameOwnChecking = "checking"
	// records are to be set: with SidecarPublishNameWayAddress the CAA record first,
	// before which the address can't be added, and with either way those that lead here
	SidecarPublishNameOwnRecords = "records"
	// its certificate is on the way
	SidecarPublishNameOwnCertificate = "certificate"
	SidecarPublishNameOwnOpen        = "open"
	// it was in the network's zone and is no more. AllowHost adds it again, with
	// SidecarPublishNameWayAddress once the CAA record is found
	SidecarPublishNameOwnRefused = "refused"
)

// Why an own address waits longer (SidecarPublishedName.OwnProblemId).
const (
	// the terms of the certificate authority changed: publish again
	SidecarPublishNameOwnProblemTerms = "terms"
	// the key of the domain's certificates is on another person's computer
	SidecarPublishNameOwnProblemAccount = "account"
	// the first address of a domain needs a computer of an Owner or Admin
	SidecarPublishNameOwnProblemAdmin = "admin"
	// the domain's CAA records keep the certificate authority from it: one more record
	// is in Records
	SidecarPublishNameOwnProblemCaa = "caa"
)

// How an own address is led here (SidecarPublishNameForm.RecordWayId).
const (
	// by A and AAAA records, with a CAA record that names the domain's own certificate
	// account and is required: nobody else can get its certificates
	SidecarPublishNameWayAddress = "address"
	// by one CNAME record, which lets URnetwork get certificates for it too
	SidecarPublishNameWayAlias = "alias"
)

// Why no own domain is offered (SidecarPublishNameForm.DomainsReasonId), "" where one is.
const (
	// the network has proved none: the page of its domains adds one
	SidecarPublishNameDomainsNone = "none"
	// only an Owner or Admin can give a page an own address
	SidecarPublishNameDomainsRole = "role"
	// this app has no sign-in to the network's account, or it ended: after a sign-in,
	// Refresh
	SidecarPublishNameDomainsSignIn = "sign_in"
	// they could not be read: Refresh
	SidecarPublishNameDomainsUnread = "unread"
	// not read yet
	SidecarPublishNameDomainsReading = "reading"
)

// The last of SidecarPublishNameForm.DurationsMillis where a name may stay until the
// person ends it, which the network's rules and its plan decide: there is none on
// Community, nor in a network's first 7 days. It is no time to show in days.
const SidecarPublishNameUntilEndedMillis int64 = 7_884_000_000_000

// What a record is for (SidecarPublishNameRecord.UseId).
const (
	// leads visitors to the page: it opens at none before this one is there
	SidecarPublishNameRecordAddress = "address"
	// lets only the domain's own certificate account get certificates for the address
	SidecarPublishNameRecordCaa = "caa"
	// the same at the domain itself, where it counts for every address under it
	SidecarPublishNameRecordCaaDomain = "caa_domain"
)

var (
	sidecarPublishNameStates = []string{SidecarPublishNameStateAsking, SidecarPublishNameStateOpening, SidecarPublishNameStateOpen, SidecarPublishNameStateWaiting, SidecarPublishNameStateEnded}
	sidecarPublishNameWaits  = []string{
		SidecarPublishNameWaitsNetwork, SidecarPublishNameWaitsPortClosed, SidecarPublishNameWaitsChanged, SidecarPublishNameWaitsPlan,
		SidecarPublishNameWaitsRules, SidecarPublishNameWaitsTaken, SidecarPublishNameWaitsFailed,
	}
	sidecarPublishNameEnds = []string{
		SidecarPublishNameEndedRestarted, SidecarPublishNameEndedTime, SidecarPublishNameEndedStopped, SidecarPublishNameEndedRefused,
		SidecarPublishNameEndedUnanswered, SidecarPublishNameEndedChanged, SidecarPublishNameEndedPortClosed, SidecarPublishNameEndedRules,
		SidecarPublishNameEndedTaken, SidecarPublishNameEndedCertificate, SidecarPublishNameEndedLimit, SidecarPublishNameEndedNoInternet, SidecarPublishNameEndedFailed,
	}
	// the nearest first
	sidecarPublishNameAudiences = []string{
		SidecarBridgeAudienceMembers, SidecarBridgeAudienceDevices, SidecarBridgeAudienceAccounts, SidecarBridgeAudienceInvited,
		SidecarBridgeAudienceLink, SidecarBridgeAudiencePublic,
	}
)

type sidecarPublishNameSettings struct {
	// between two reads of the names while one waits or is being opened, and else
	MoveInterval time.Duration
	IdleInterval time.Duration
	// after a read that failed: twice as long after each one more, up to the most
	RetryMinInterval time.Duration
	RetryMaxInterval time.Duration
	// how long a check of what is typed waits for the next letter
	TypeWait time.Duration
	// how long a name may be published for, beside the longest there is
	Durations []time.Duration
	// what the sheet has chosen as it opens
	Duration time.Duration
	// the address of a name for whoever has it is left out of the snapshot (sidecar_publish_name_page.go)
	LinkApart bool
}

func defaultSidecarPublishNameSettings() *sidecarPublishNameSettings {
	return &sidecarPublishNameSettings{
		MoveInterval:     2 * time.Second,
		IdleInterval:     10 * time.Second,
		RetryMinInterval: 2 * time.Second,
		RetryMaxInterval: 30 * time.Second,
		TypeWait:         300 * time.Millisecond,
		Durations:        []time.Duration{time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour},
		Duration:         24 * time.Hour,
		LinkApart:        sidecarPublishNameLinkApart,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarPublishNameViewListener interface {
	PublishNameViewChanged()
}

// One public name of the computer. Its texts are others' words.
type SidecarPublishedName struct {
	Key string `json:"key"`
	// the whole name
	Host string `json:"host"`
	// what opens it, for Open and Copy alone; "" unless it can be opened. Show Host
	Url string `json:"url"`
	// Url is the link for whoever has it, a secret: it is copied as one, and stands
	// in no text, no log and no label. A page's script never has it: Url is "" there,
	// and the key origin's frame copies it (sidecar_publish_name_page.go)
	UrlSecret bool `json:"url_secret"`
	// NewLink makes another one, also where there is none
	CanNewLink bool  `json:"can_new_link"`
	Port       int64 `json:"port"`
	// the program on the port, "" for one that can't be named
	Service string `json:"service"`
	// a SidecarBridgeAudience* value
	AudienceId string `json:"audience_id"`
	// people outside the network may open it
	Strangers bool `json:"strangers"`
	// when it ends, unix milliseconds, 0 for not known, and with UntilEnded
	UntilMillis int64 `json:"until_millis"`
	// it has no end of its own, and stays until the person ends it. False for an ended one
	UntilEnded bool `json:"until_ended"`
	// a SidecarPublishNameState* and, for an ended one, a SidecarPublishNameEnded* value
	StateId string `json:"state_id"`
	EndedId string `json:"ended_id"`
	// for a waiting one a SidecarPublishNameWaits* value
	WaitsId string `json:"waits_id"`
	// with SidecarPublishNameEndedLimit, and with SidecarPublishNameWaitsPlan where it
	// is a limit, else nil: which limit, and what helps
	Limit *SidecarLimitText `json:"limit"`
	// the request to review under Pending approvals, "" for none
	ApprovalId string `json:"approval_id"`
	CanStop    bool   `json:"can_stop"`
	CanAgain   bool   `json:"can_again"`
	CanForget  bool   `json:"can_forget"`
	// it is being stopped or taken off the list, or its link is being made
	Working bool `json:"working"`
	// SidecarPublishNameErrorNotReached where that, or a new link, didn't come through,
	// "" for none. With an own address also Role, SignIn, Entries, FirstDays, Restricted,
	// Mapped and Refused of the SidecarPublishNameError* values
	ErrorId string `json:"error_id"`
	// with SidecarPublishNameErrorFirstDays, until when, unix milliseconds, else 0
	UntilErrorMillis int64 `json:"until_error_millis"`

	// It has an address on a domain of the network's own, which Host is. AlsoHost is
	// the name of ours that opens it too, "" where Own is false
	Own      bool   `json:"own"`
	AlsoHost string `json:"also_host"`
	// a SidecarPublishNameOwn* value, and a SidecarPublishNameOwnProblem* one or ""
	OwnStateId   string `json:"own_state_id"`
	OwnProblemId string `json:"own_problem_id"`
	// a SidecarPublishNameWay* value. Whoever adds an address by Alias is shown what
	// that lets URnetwork do before they press AllowHost: they may not be the one who
	// chose it
	RecordWayId string `json:"record_way_id"`
	// what to set where the domain's DNS is, never nil
	Records *SidecarPublishNameRecordList `json:"records"`
	// when they were last looked for, unix milliseconds, 0 for not yet
	CheckedMillis int64 `json:"checked_millis"`
	// AllowHost adds the address to the network's zone (again)
	CanAllow bool `json:"can_allow"`
	// CheckRecords looks for the records now
	CanCheck bool `json:"can_check"`
}

type SidecarPublishedNameList struct {
	exportedList[*SidecarPublishedName]
}

// One DNS record to set. Name and Value are copied as they are.
type SidecarPublishNameRecord struct {
	// a SidecarPublishNameRecord* value
	UseId string `json:"use_id"`
	// CNAME, A, AAAA or CAA
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
	// it was there at the last look
	Found bool `json:"found"`
}

type SidecarPublishNameRecordList struct {
	exportedList[*SidecarPublishNameRecord]
}

// The sheet that gives a port a name.
type SidecarPublishNameForm struct {
	// as typed; a fact where PortFixed
	PortText    string `json:"port_text"`
	PortFixed   bool   `json:"port_fixed"`
	PortErrorId string `json:"port_error_id"`
	// the program on the port, untrusted; "" for one that can't be named
	Service string `json:"service"`
	// the domains of the network's own that the page can have its address on, never
	// nil. Empty: no choice, and DomainsReasonId is a SidecarPublishNameDomains* value
	Domains         *StringList `json:"domains"`
	DomainsReasonId string      `json:"domains_reason_id"`
	// the one chosen, "" for a name of ours
	Domain string `json:"domain"`
	// with a domain: the SidecarPublishNameWay* values it can take, and the one chosen
	RecordWayIds *StringList `json:"record_way_ids"`
	RecordWayId  string      `json:"record_way_id"`
	// with a domain: the name of ours that opens the page too
	AlsoHost string `json:"also_host"`
	// with a domain: the certificate authority's terms, to which the person agrees by
	// Publish; "" where none are to be agreed to. TermsVersion is what the authority calls
	// this version of them, "" where the address names none: it stands beside the link
	TermsUrl     string `json:"terms_url"`
	TermsVersion string `json:"terms_version"`
	// as typed, or as the computer proposes it. With a domain it is what stands before
	// it, "" for the domain itself
	Name string `json:"name"`
	// the whole name as it will be, "" until that is known
	Host        string `json:"host"`
	NameErrorId string `json:"name_error_id"`
	// the SidecarBridgeAudience* values that the network's rules allow, the nearest first
	AudienceIds *StringList `json:"audience_ids"`
	AudienceId  string      `json:"audience_id"`
	// how long it can be published for, the shortest first, and the one chosen, 0 for
	// none yet. SidecarPublishNameUntilEndedMillis: until the person ends it
	DurationsMillis *Int64List `json:"durations_millis"`
	DurationMillis  int64      `json:"duration_millis"`
	// people outside the network may open it with this choice
	Strangers bool `json:"strangers"`
	// its first certificate puts NetworkHost into the public lists of certificates for good
	ShowsNetwork bool   `json:"shows_network"`
	NetworkHost  string `json:"network_host"`
	// the computer is asked about what was typed
	Reading    bool `json:"reading"`
	CanPublish bool `json:"can_publish"`
	// names all that the sheet shows, for Publish
	Digest string `json:"digest"`
	// a SidecarPublishNameStep* value and, for a failed one, a SidecarPublishNameError* value
	StepId  string `json:"step_id"`
	ErrorId string `json:"error_id"`
}

// The page as it is now.
type SidecarPublishNameSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarPublishNameUnavailable* value: nothing else is shown then
	UnavailableId string `json:"unavailable_id"`
	// untrusted; "" for this computer, and for a name not known
	DeviceName string `json:"device_name"`
	// a cloud computer of the person's, about which the page and the sheet say one line
	// more (publish_name_cloud_note)
	CloudComputer bool `json:"cloud_computer"`
	// the newest first
	Names *SidecarPublishedNameList `json:"names"`
	// nil for no sheet
	Form *SidecarPublishNameForm `json:"form"`
}

// The sheet in the state. Immutable.
type sidecarPublishNameSheet struct {
	// tells one opening of the sheet from another
	id        int64
	portText  string
	portFixed bool
	name      string
	// the name is the person's, and not the one proposed
	nameTyped bool
	// the last name proposed for the port
	proposal string
	// a domain of the network's own, before which name stands, "" for a name of ours, and
	// how its records are to be, "" for the first one offered
	domain      string
	recordWayId string
	audienceId  string
	// as chosen: what is offered can be shorter
	durationMillis int64
	// the computer's last answer, nil for none
	choices     *sidecar.TlsNameChoices
	portErrorId string
	nameErrorId string
	reading     bool
	stepId      string
	errorId     string
}

// The port typed, 0 for none.
func (self *sidecarPublishNameSheet) port() int {
	port, err := strconv.Atoi(strings.TrimSpace(self.portText))
	if err != nil || port < 1 || 65535 < port {
		return 0
	}
	return port
}

func (self *sidecarPublishNameSheet) label() string {
	return strings.ToLower(strings.TrimSpace(self.name))
}

// Says of a problem of the computer's where it lies.
func (self *sidecarPublishNameSheet) refuse(problem string) {
	switch problem {
	case "":
	case sidecar.TlsNameProblemPort:
		self.portErrorId = SidecarPublishNameErrorInvalid
	case sidecar.TlsNameProblemPortClosed:
		self.portErrorId = SidecarPublishNameErrorPortClosed
	case sidecar.TlsNameProblemPortOwn:
		self.portErrorId = SidecarPublishNameErrorPortOwn
	case sidecar.TlsNameProblemName:
		self.nameErrorId = SidecarPublishNameErrorInvalid
	case sidecar.TlsNameProblemTaken:
		self.nameErrorId = SidecarPublishNameErrorTaken
	case sidecar.TlsNameProblemOwnHost:
		self.nameErrorId = SidecarPublishNameErrorInvalid
	case sidecar.TlsNameProblemOwnTaken:
		self.nameErrorId = SidecarPublishNameErrorOwnTaken
	case sidecar.TlsNameProblemOwnNone:
		self.stepId, self.errorId = SidecarPublishNameStepFailed, SidecarPublishNameErrorOwnNone
	case sidecar.TlsNameProblemChanged, sidecar.TlsNameProblemTerms:
		self.stepId = SidecarPublishNameStepChanged
	case sidecar.TlsNameProblemRules:
		self.stepId, self.errorId = SidecarPublishNameStepFailed, SidecarPublishNameErrorRules
	case sidecar.TlsNameProblemLimit:
		self.stepId, self.errorId = SidecarPublishNameStepFailed, SidecarPublishNameErrorLimit
	case sidecar.TlsNameProblemNoInternet:
		self.stepId, self.errorId = SidecarPublishNameStepFailed, SidecarPublishNameErrorNoInternet
	default:
		self.stepId, self.errorId = SidecarPublishNameStepFailed, SidecarPublishNameErrorFailed
	}
}

// What was said of it before the person changed something.
func (self *sidecarPublishNameSheet) clearErrors() {
	self.portErrorId, self.nameErrorId, self.stepId, self.errorId = "", "", "", ""
}

// The audiences offered: one that this version doesn't know can't be shown for
// what it is.
func (self *sidecarPublishNameSheet) audienceIds() []string {
	audienceIds := []string{}
	if self.choices != nil {
		for _, audienceId := range sidecarPublishNameAudiences {
			if slices.Contains(self.choices.Audiences, audienceId) {
				audienceIds = append(audienceIds, audienceId)
			}
		}
	}
	return audienceIds
}

// The one chosen, and the nearest one where that isn't offered. The sheet shows
// which, and Publish is for what it shows.
func (self *sidecarPublishNameSheet) audience() string {
	audienceIds := self.audienceIds()
	switch {
	case slices.Contains(audienceIds, self.audienceId):
		return self.audienceId
	case len(audienceIds) == 0:
		return ""
	}
	return audienceIds[0]
}

// How long it may be published for, the shortest first.
func (self *sidecarPublishNameSettings) durationsMillis(sheet *sidecarPublishNameSheet) []int64 {
	durations := []int64{}
	if sheet.choices == nil || sheet.choices.LongestMs <= 0 {
		return durations
	}
	for _, duration := range self.Durations {
		if duration.Milliseconds() < sheet.choices.LongestMs {
			durations = append(durations, duration.Milliseconds())
		}
	}
	return append(durations, sheet.choices.LongestMs)
}

// The one chosen, or the longest offered below it.
func (self *sidecarPublishNameSettings) durationMillis(sheet *sidecarPublishNameSheet) int64 {
	durations := self.durationsMillis(sheet)
	if len(durations) == 0 {
		return 0
	}
	shown := durations[0]
	for _, duration := range durations {
		if duration <= sheet.durationMillis {
			shown = duration
		}
	}
	return shown
}

func (self *sidecarPublishNameSettings) formOf(state *sidecarPublishNameState) *SidecarPublishNameForm {
	sheet := state.sheet
	if sheet == nil {
		return nil
	}
	form := &SidecarPublishNameForm{
		PortText: sheet.portText, PortFixed: sheet.portFixed, PortErrorId: sheet.portErrorId,
		Name: sheet.name, NameErrorId: sheet.nameErrorId,
		AudienceIds: NewStringList(), AudienceId: sheet.audience(), DurationsMillis: NewInt64List(), DurationMillis: self.durationMillis(sheet),
		Reading: sheet.reading, StepId: sheet.stepId, ErrorId: sheet.errorId, Domains: NewStringList(), RecordWayIds: NewStringList(),
	}
	form.AudienceIds.addAll(sheet.audienceIds()...)
	form.DurationsMillis.addAll(self.durationsMillis(sheet)...)
	form.Strangers = form.AudienceId != "" && sidecarGoAppStrangers(form.AudienceId)
	addressed := form.own(sheet, state.domains)
	if sheet.choices == nil {
		return form
	}
	form.Service = sidecarViewLine(sheet.choices.Service)
	form.ShowsNetwork, form.NetworkHost = sheet.choices.ShowsNetwork, sidecarViewLine(sheet.choices.NetworkHost)
	if label := sheet.label(); sheet.domain == "" && label != "" && sheet.nameErrorId != SidecarPublishNameErrorInvalid && sheet.choices.HostSuffix != "" {
		form.Host = sidecarViewLine(label + sheet.choices.HostSuffix)
	}
	blocked := sheet.stepId == SidecarPublishNameStepWorking || sheet.choices.Problem != "" ||
		sheet.errorId == SidecarPublishNameErrorRules || sheet.errorId == SidecarPublishNameErrorLimit || sheet.errorId == SidecarPublishNameErrorOwnNone
	form.CanPublish = !sheet.reading && !blocked && addressed && sheet.portErrorId == "" && sheet.nameErrorId == "" &&
		sheet.choices.Port == sheet.port() && form.Host != "" && form.AudienceId != "" && 0 < form.DurationMillis
	if form.CanPublish {
		form.Digest = form.digest()
	}
	return form
}

// Names what the person sees, so that Publish is for that and nothing else.
func (self *SidecarPublishNameForm) digest() string {
	shown, err := json.Marshal([]any{
		self.PortText, self.Service, self.Name, self.Host, self.AudienceId, self.DurationMillis, self.Strangers, self.ShowsNetwork, self.NetworkHost,
		self.Domain, self.AlsoHost, self.RecordWayId, self.TermsUrl,
	})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(shown)
	return hex.EncodeToString(digest[:])
}

type sidecarPublishNameState struct {
	read          sidecarRead
	unavailableId string
	deviceName    string
	names         []*sidecar.TlsName
	// by the names' keys: an act of the person's is under way, and what became of
	// the last one. Each change is another map
	working map[string]bool
	errors  map[string]sidecarPublishNameActError
	sheet   *sidecarPublishNameSheet
	// nil until a sheet has asked for them
	domains *sidecarPublishNameDomains
}

func (self *sidecarPublishNameState) name(key string) *sidecar.TlsName {
	for _, name := range self.names {
		if name.Key == key {
			return name
		}
	}
	return nil
}

// Whether a name is on its way to another state.
func (self *sidecarPublishNameState) moves() bool {
	return slices.ContainsFunc(self.names, func(name *sidecar.TlsName) bool {
		// what waits may do so for days
		return name.State != SidecarPublishNameStateOpen && name.State != SidecarPublishNameStateWaiting && name.State != SidecarPublishNameStateEnded
	})
}

// Sets that nothing can be published there.
func (self *sidecarPublishNameState) close(unavailableId string) {
	*self = sidecarPublishNameState{read: self.read, unavailableId: unavailableId, deviceName: self.deviceName}
}

// Changes a map of the state in a copy of it. The zero value takes key out.
func sidecarPublishNameSet[V comparable](values map[string]V, key string, value V) map[string]V {
	next := maps.Clone(values)
	if next == nil {
		next = map[string]V{}
	}
	var zero V
	if value == zero {
		delete(next, key)
	} else {
		next[key] = value
	}
	return next
}

func (self *sidecarPublishNameState) nameOf(name *sidecar.TlsName) *SidecarPublishedName {
	shown := &SidecarPublishedName{
		Key: name.Key, Host: sidecarViewLine(name.Host), Port: int64(name.Port), Service: sidecarViewLine(name.Service),
		AudienceId: name.Audience, Strangers: sidecarGoAppStrangers(name.Audience), UntilMillis: max(name.UntilMs, 0), StateId: name.State,
		Working: self.working[name.Key], ErrorId: self.errors[name.Key].id, UntilErrorMillis: self.errors[name.Key].untilMillis, Records: &SidecarPublishNameRecordList{},
	}
	if !slices.Contains(sidecarPublishNameStates, shown.StateId) {
		// a state of a newer ur's: it can be stopped, and isn't said to be open
		shown.StateId = SidecarPublishNameStateOpening
	}
	switch shown.StateId {
	case SidecarPublishNameStateAsking:
		if name.ApprovalId != nil {
			shown.ApprovalId = name.ApprovalId.String()
		}
	case SidecarPublishNameStateOpen:
		address := name.Url
		if name.Audience == SidecarBridgeAudienceLink {
			address = name.Link
			shown.CanNewLink = !shown.Working
		}
		shown.Url = sidecarPublishNameUrl(name.Host, address)
		shown.UrlSecret = shown.Url != "" && name.Audience == SidecarBridgeAudienceLink
	case SidecarPublishNameStateWaiting:
		shown.WaitsId = name.Waits
		if !slices.Contains(sidecarPublishNameWaits, shown.WaitsId) {
			shown.WaitsId = SidecarPublishNameWaitsFailed
		}
		if shown.WaitsId == SidecarPublishNameWaitsPlan && name.Limit != nil {
			shown.Limit = sidecarLimitTextOf(name.Limit, time.Now())
		}
	case SidecarPublishNameStateEnded:
		shown.EndedId = name.Ended
		if !slices.Contains(sidecarPublishNameEnds, shown.EndedId) {
			shown.EndedId = SidecarPublishNameEndedFailed
		}
		if shown.EndedId == SidecarPublishNameEndedLimit {
			refusal := name.Limit
			if refusal == nil {
				refusal = &sidecar.QuotaRefusal{}
			}
			shown.Limit = sidecarLimitTextOf(refusal, time.Now())
		}
	}
	if name.Own != nil {
		shown.own(name, shown.StateId == SidecarPublishNameStateOpen)
	}
	ended := shown.StateId == SidecarPublishNameStateEnded
	shown.UntilEnded = !ended && shown.UntilMillis == 0
	shown.CanStop, shown.CanAgain, shown.CanForget = !ended && !shown.Working, ended && !shown.Working, ended && !shown.Working
	return shown
}

// address where it opens host, "" for one that would open anything else.
func sidecarPublishNameUrl(host string, address string) string {
	parsed, err := url.Parse(address)
	if err != nil || host == "" || parsed.Scheme != "https" || parsed.User != nil || parsed.Hostname() != host || sidecarViewLine(address) != address {
		return ""
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return ""
	}
	return address
}

// Whether whoever has the address of name may open it, which makes that a secret.
// An audience that this version doesn't know counts as such.
func sidecarPublishNameIsLink(name *sidecar.TlsName) bool {
	return name.Audience == SidecarBridgeAudienceLink || !slices.Contains(sidecarPublishNameAudiences, name.Audience)
}

// The address of the open name key, "" for none.
func (self *SidecarPublishNameViewController) nameLink(key string) string {
	if !self.checkMember() {
		return ""
	}
	state := self.current()
	for _, name := range state.names {
		if name.Key == key {
			return state.nameOf(name).Url
		}
	}
	return ""
}

type sidecarPublishNameAnswer struct {
	names      []*sidecar.TlsName
	deviceName string
}

// The public names of one computer. Safe for concurrent use.
type SidecarPublishNameViewController struct {
	*sidecarView[sidecarPublishNameState]
	settings *sidecarPublishNameSettings
	// nil where nothing can be published
	source sidecarPublishNameSource
	// nil where the person's sign-in isn't at hand: no own domain is offered then
	zone   sidecarPublishNameZone
	reader *sidecarReader[sidecarPublishNameState, *sidecarPublishNameAnswer]
	// see SidecarPublishNameSnapshot.CloudComputer
	cloudComputer bool

	// for the view's goroutine alone
	waits       sidecarViewAsks
	choiceAsks  sidecarViewAsks
	domainAsks  sidecarViewAsks
	retryWait   time.Duration
	lastSheetId int64
	// apart, so that a stop never waits for a request
	publishes sidecarViewSends
	stops     sidecarViewSends
	// and what may wait for the person's sign-in apart from both
	hosts sidecarViewSends
}

// The public names of the computer deviceId (SidecarBridgeDeviceRow.Key, or
// SidecarBridgeEntryRow.DeviceId) of the person signed in to api. For another
// computer than this one it opens a link, for which that computer or this device
// may ask the person: open it only when they go in. Close it with the page.
func (self *Sidecar) OpenPublishNameViewController(api *Api, deviceId string) *SidecarPublishNameViewController {
	deviceId = idTextOf(deviceId)
	member := newSidecarNetworkMember(self, api)
	source, unavailableId := newSidecarPublishNameSource(self, member, deviceId)
	return newSidecarPublishNameViewController(self.ctx, source, newSidecarPublishNameZone(self, api), unavailableId, member, defaultSidecarPublishNameSettings())
}

// The source of a computer's names, or why it has none.
func newSidecarPublishNameSource(owner *Sidecar, member *sidecarNetworkMember, deviceId string) (sidecarPublishNameSource, string) {
	here := owner.GetSidecarId()
	switch {
	case strings.HasPrefix(deviceId, sidecarBridgeEnclaveKey("")):
		return newSidecarPublishNameEnclave(strings.TrimPrefix(deviceId, sidecarBridgeEnclaveKey("")), func() (*sidecarHarnessCaller, error) {
			return owner.harnessCaller(member.signedIn)
		}), ""
	case here == nil || here.String() != deviceId:
		return newSidecarPublishNameThere(deviceId, func() (*sidecarHarnessCaller, error) {
			return owner.harnessCaller(member.signedIn)
		}), ""
	case member.remote == nil && sidecarNamesOwnPorts(owner, member.core):
		return newSidecarPublishNameOwn(member.core), ""
	case member.remote == nil:
		return nil, SidecarPublishNameUnavailableNone
	}
	return &sidecarPublishNameHere{remote: member.remote}, ""
}

// source is nil where unavailableId says why there is none.
func newSidecarPublishNameViewController(
	ctx context.Context,
	source sidecarPublishNameSource,
	zone sidecarPublishNameZone,
	unavailableId string,
	member sidecarViewMember,
	settings *sidecarPublishNameSettings,
) *SidecarPublishNameViewController {
	self := &SidecarPublishNameViewController{settings: settings, source: source, zone: zone}
	_, self.cloudComputer = source.(*sidecarPublishNameEnclave)
	opening := sidecarPublishNameState{unavailableId: unavailableId}
	if unavailableId != "" {
		opening.read.hidden = SidecarReadUnavailable
	}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opening, sidecarViewHooks[sidecarPublishNameState]{
		member: member,
		left: func(state *sidecarPublishNameState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			if self.source == nil {
				return
			}
			self.keep(self.source.follow())
			self.source.again()
			self.reader.ask(true)
			self.check(0)
		},
	})
	self.reader = &sidecarReader[sidecarPublishNameState, *sidecarPublishNameAnswer]{
		view:   self.sidecarView,
		readOf: func(state *sidecarPublishNameState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarPublishNameAnswer, error) {
			return self.readNames(ctx, self.current().deviceName)
		},
		set: func(state *sidecarPublishNameState, answer *sidecarPublishNameAnswer) bool {
			state.unavailableId, state.deviceName = "", answer.deviceName
			state.names = answer.names
			return len(state.names) == 0
		},
		done: self.readAgain,
	}
	return self
}

func (self *SidecarPublishNameViewController) AddListener(listener SidecarPublishNameViewListener) Sub {
	return self.listen(listener.PublishNameViewChanged)
}

func (self *SidecarPublishNameViewController) GetSnapshot() *SidecarPublishNameSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarPublishNameSnapshot{
		Version: version, Read: state.read.snapshot(), UnavailableId: state.unavailableId, DeviceName: sidecarViewLine(state.deviceName),
		CloudComputer: self.cloudComputer, Names: &SidecarPublishedNameList{}, Form: self.settings.formOf(state),
	}
	for _, name := range state.names {
		shown := state.nameOf(name)
		if self.settings.LinkApart && shown.Url != "" && sidecarPublishNameIsLink(name) {
			shown.Url, shown.UrlSecret = "", true
		}
		snapshot.Names.Add(shown)
	}
	return snapshot
}

func (self *SidecarPublishNameViewController) readNames(ctx context.Context, deviceName string) (*sidecarPublishNameAnswer, error) {
	answer := &sidecar.TlsNames{}
	if err := self.source.ask(ctx, sidecar.TlsMethodNames, func(network string) any { return &sidecar.TlsNamesParams{Network: network} }, answer); err != nil {
		return nil, err
	}
	if deviceName == "" {
		deviceName = self.source.deviceName(ctx)
	}
	return &sidecarPublishNameAnswer{names: sidecarPublishNamesOf(answer), deviceName: deviceName}, nil
}

func sidecarPublishNamesOf(answer *sidecar.TlsNames) []*sidecar.TlsName {
	return slices.DeleteFunc(answer.Names, func(name *sidecar.TlsName) bool { return name == nil || name.Key == "" })
}

// Reads the names once more after a while: soon while one waits or is opened.
func (self *SidecarPublishNameViewController) readAgain(err error) {
	if self.unavailable(err) {
		// it stays so until the person asks again
		self.waits.drop()
		return
	}
	state := self.current()
	wait := self.settings.IdleInterval
	switch {
	case err != nil:
		self.retryWait = min(cmp.Or(2*self.retryWait, self.settings.RetryMinInterval), self.settings.RetryMaxInterval)
		wait = self.retryWait
	case state.moves():
		wait = self.settings.MoveInterval
	}
	if err == nil {
		self.retryWait = 0
	}
	self.asking(true, func() {
		if sheet := state.sheet; err == nil && sheet != nil && sheet.choices == nil && sheet.errorId == SidecarPublishNameErrorNotReached {
			// the computer answers again
			self.check(0)
		}
		sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, sidecarViewWait(ctx, wait)
		}, func(_ struct{}, err error) {
			if err == nil {
				self.reader.ask(false)
			}
		})
	})
}

// Shows that the computer can publish nothing, where err says so.
func (self *SidecarPublishNameViewController) unavailable(err error) bool {
	var readError *sidecarReadError
	if !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		return false
	}
	unavailableId := SidecarPublishNameUnavailableNone
	if readError.id == SidecarPublishNameUnavailableOldDevice {
		unavailableId = readError.id
	}
	self.choiceAsks.drop()
	self.change(func(state *sidecarPublishNameState) {
		state.close(unavailableId)
		state.read.fail(err, time.Time{})
	})
	return true
}

// Reads the names again, and what the sheet shows.
func (self *SidecarPublishNameViewController) Refresh() {
	self.do(func() {
		if self.source == nil || self.stopped {
			return
		}
		self.source.again()
		self.reader.ask(true)
		self.check(0)
		self.readDomains()
	})
}

// Changes the sheet in a copy of it, unless there is none or it works.
func (self *SidecarPublishNameViewController) edit(change func(sheet *sidecarPublishNameSheet)) bool {
	held := self.current().sheet
	if held == nil || held.stepId == SidecarPublishNameStepWorking {
		return false
	}
	self.changeSheet(held.id, change)
	return true
}

// Changes the sheet of an opening, where it is still open.
func (self *SidecarPublishNameViewController) changeSheet(id int64, change func(sheet *sidecarPublishNameSheet)) {
	self.change(func(state *sidecarPublishNameState) {
		if state.sheet == nil || state.sheet.id != id {
			return
		}
		sheet := *state.sheet
		change(&sheet)
		state.sheet = &sheet
	})
}

func (self *SidecarPublishNameViewController) open(sheet *sidecarPublishNameSheet) {
	if self.source == nil || self.current().unavailableId != "" {
		return
	}
	self.lastSheetId += 1
	sheet.id = self.lastSheetId
	self.change(func(state *sidecarPublishNameState) { state.sheet = sheet })
	self.check(0)
	self.readDomains()
}

// Opens the sheet for a port, which the person can't change in it, or for one that
// they type: 0.
func (self *SidecarPublishNameViewController) OpenForm(port int64) {
	self.do(func() {
		sheet := &sidecarPublishNameSheet{audienceId: SidecarBridgeAudienceMembers, durationMillis: self.settings.Duration.Milliseconds()}
		if 1 <= port && port <= 65535 {
			sheet.portText, sheet.portFixed = strconv.FormatInt(port, 10), true
		}
		self.open(sheet)
	})
}

// Opens the sheet with what an ended name had.
func (self *SidecarPublishNameViewController) OpenAgain(key string) {
	self.do(func() {
		name := self.current().name(key)
		if name == nil || name.State != SidecarPublishNameStateEnded {
			return
		}
		sheet := &sidecarPublishNameSheet{
			portText: strconv.Itoa(name.Port), name: sidecarViewLine(name.Name), nameTyped: name.Name != "", audienceId: name.Audience,
			durationMillis: cmp.Or(max(name.ExpiresMs, 0), self.settings.Duration.Milliseconds()),
		}
		if own := name.Own; own != nil {
			sheet.name, sheet.nameTyped = sidecarViewLine(sidecarPublishNameBefore(own)), true
			sheet.domain, sheet.recordWayId = own.Domain, sidecarPublishNameWayOf(own.Mode)
		}
		self.open(sheet)
	})
}

// Closes the sheet. A request that was filed stands in the list.
func (self *SidecarPublishNameViewController) CloseForm() {
	self.do(func() {
		self.choiceAsks.drop()
		self.domainAsks.drop()
		self.change(func(state *sidecarPublishNameState) { state.sheet = nil })
	})
}

// The port's field as it is typed.
func (self *SidecarPublishNameViewController) SetPort(text string) {
	self.do(func() {
		sheet := self.current().sheet
		if sheet == nil || sheet.portFixed || sheet.portText == text {
			return
		}
		if self.edit(func(sheet *sidecarPublishNameSheet) {
			sheet.clearErrors()
			// another port's program, and the name proposed for it
			sheet.portText, sheet.choices, sheet.proposal = text, nil, ""
			if !sheet.nameTyped && sheet.domain == "" {
				sheet.name = ""
			}
			if sheet.port() == 0 && strings.TrimSpace(text) != "" {
				sheet.portErrorId = SidecarPublishNameErrorInvalid
			}
		}) {
			self.check(self.settings.TypeWait)
		}
	})
}

// The name's field as it is typed.
func (self *SidecarPublishNameViewController) SetName(text string) {
	self.do(func() {
		if sheet := self.current().sheet; sheet == nil || sheet.name == text {
			return
		}
		if self.edit(func(sheet *sidecarPublishNameSheet) {
			portErrorId := sheet.portErrorId
			sheet.clearErrors()
			sheet.portErrorId, sheet.name, sheet.nameTyped = portErrorId, text, true
		}) {
			self.check(self.settings.TypeWait)
		}
	})
}

// Who may open the name, and for how long, each one of those offered.
func (self *SidecarPublishNameViewController) SetChoice(audienceId string, durationMillis int64) {
	self.do(func() {
		sheet := self.current().sheet
		if sheet == nil || !slices.Contains(sheet.audienceIds(), audienceId) || !slices.Contains(self.settings.durationsMillis(sheet), durationMillis) {
			return
		}
		self.edit(func(sheet *sidecarPublishNameSheet) {
			sheet.audienceId, sheet.durationMillis = audienceId, durationMillis
			if sheet.stepId == SidecarPublishNameStepChanged {
				sheet.stepId = ""
			}
		})
	})
}

// Asks the computer about the port and the name in the sheet, once the person has
// stopped typing for wait. The answer to what they typed before is dropped.
func (self *SidecarPublishNameViewController) check(wait time.Duration) {
	self.choiceAsks.drop()
	sheet := self.current().sheet
	if sheet == nil || sheet.stepId == SidecarPublishNameStepWorking {
		return
	}
	id, port, name, ownHost, ownDomain := sheet.id, sheet.port(), "", sheet.ownHost(), sheet.domain
	if sheet.nameTyped && ownHost == "" {
		name = sheet.label()
	}
	asks := port != 0 && (name != "" || !sheet.nameTyped || ownHost != "")
	self.changeSheet(id, func(sheet *sidecarPublishNameSheet) { sheet.reading = asks })
	if !asks {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.choiceAsks, func(ctx context.Context) (*sidecar.TlsNameChoices, error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		choices := &sidecar.TlsNameChoices{}
		err := self.source.ask(ctx, sidecar.TlsMethodNameChoices, func(network string) any {
			return &sidecar.TlsNameChoicesParams{Network: network, Port: port, Name: name, OwnHost: ownHost, OwnDomain: ownDomain}
		}, choices)
		if err == nil && ownHost != "" && choices.OwnHost == "" && choices.Problem == "" {
			// a ur from before own addresses passes over what it doesn't know
			choices.Problem = sidecar.TlsNameProblemOwnNone
		}
		if err == nil && (choices.Port != port || name != "" && choices.Name != "" && choices.Name != name ||
			choices.OwnHost != ownHost && choices.Problem == "") {
			err = errSidecarPublishNameAnswer
		}
		return choices, err
	}, func(choices *sidecar.TlsNameChoices, err error) {
		if self.unavailable(err) {
			return
		}
		self.changeSheet(id, func(sheet *sidecarPublishNameSheet) {
			sheet.reading = false
			if err != nil {
				sheet.choices = nil
				sheet.stepId, sheet.errorId = SidecarPublishNameStepFailed, sidecarPublishNameActErrorId(err)
				return
			}
			if sheet.stepId == SidecarPublishNameStepFailed {
				sheet.stepId, sheet.errorId = "", ""
			}
			sheet.portErrorId, sheet.nameErrorId, sheet.choices = "", "", choices
			if !sheet.nameTyped && ownHost == "" {
				sheet.name = sidecarViewLine(choices.Name)
				sheet.proposal = sheet.name
			}
			sheet.refuse(choices.Problem)
		})
	})
}

// What an act that failed says: the computer refused it, or isn't known to have
// taken it.
func sidecarPublishNameActErrorId(err error) string {
	var refusal *sidecarControlError
	if errors.Is(err, errSidecarPublishNameRefused) || errors.As(err, &refusal) {
		return SidecarPublishNameErrorFailed
	}
	return SidecarPublishNameErrorNotReached
}

// Asks the computer for the name that the sheet shows, whose Digest is digest. It
// files the request, which a person has to approve, and the sheet closes.
func (self *SidecarPublishNameViewController) Publish(digest string) {
	self.do(func() {
		state := self.current()
		sheet := state.sheet
		form := self.settings.formOf(state)
		if form == nil || !form.CanPublish || form.Digest != digest {
			return
		}
		id := sheet.id
		params := &sidecar.TlsNamePublishParams{
			Port: sheet.port(), Service: sheet.choices.Service, Name: sheet.label(), Audience: form.AudienceId, ExpiresMs: form.DurationMillis,
		}
		if ownHost := sheet.ownHost(); ownHost != "" {
			params.Name, params.OwnHost, params.OwnDomain = sheet.choices.Name, ownHost, sheet.domain
			params.OwnMode, params.Terms = sidecarPublishNameModeOf(form.RecordWayId), sheet.choices.Terms
		}
		self.edit(func(sheet *sidecarPublishNameSheet) {
			sheet.clearErrors()
			sheet.stepId = SidecarPublishNameStepWorking
		})
		sidecarViewSend(self.sidecarView, &self.publishes, func(ctx context.Context) (*sidecar.TlsNamePublished, error) {
			return self.act(ctx, sidecar.TlsMethodNamePublish, func(network string) any {
				params.Network = network
				return params
			})
		}, func(answer *sidecar.TlsNamePublished, err error) {
			if errors.Is(err, errSidecarViewLeft) || self.unavailable(err) {
				return
			}
			changed := false
			self.changeSheet(id, func(sheet *sidecarPublishNameSheet) {
				sheet.stepId = ""
				if err != nil {
					sheet.stepId, sheet.errorId = SidecarPublishNameStepFailed, sidecarPublishNameActErrorId(err)
					return
				}
				sheet.refuse(answer.Problem)
				changed = sheet.stepId == SidecarPublishNameStepChanged
			})
			if err == nil && answer.Problem == "" {
				self.change(func(state *sidecarPublishNameState) {
					if state.sheet != nil && state.sheet.id == id {
						state.sheet = nil
					}
				})
				self.show(answer.Name)
			}
			if changed {
				self.check(0)
			}
			self.reader.ask(false)
		})
	})
}

// One act on the names, asked once. An answer has a problem or a name.
func (self *SidecarPublishNameViewController) act(ctx context.Context, method string, paramsOf func(network string) any) (*sidecar.TlsNamePublished, error) {
	answer := &sidecar.TlsNamePublished{}
	if err := self.source.ask(ctx, method, paramsOf, answer); err != nil {
		return nil, err
	}
	if answer.Problem == "" && (answer.Name == nil || answer.Name.Key == "") {
		return nil, errSidecarPublishNameAnswer
	}
	return answer, nil
}

// Sets a name as an act answered it, in its place or as the newest.
func (self *SidecarPublishNameViewController) show(name *sidecar.TlsName) {
	self.change(func(state *sidecarPublishNameState) {
		names := slices.Clone(state.names)
		if at := slices.IndexFunc(names, func(held *sidecar.TlsName) bool { return held.Key == name.Key }); 0 <= at {
			names[at] = name
		} else {
			names = slices.Insert(names, 0, name)
		}
		state.names, state.read.empty = names, false
	})
}

func (self *SidecarPublishNameViewController) drop(key string) {
	self.change(func(state *sidecarPublishNameState) {
		state.names = slices.DeleteFunc(slices.Clone(state.names), func(held *sidecar.TlsName) bool { return held.Key == key })
		state.read.empty = len(state.names) == 0
	})
}

// Ends a name at once, or takes its request back. It needs no approval.
func (self *SidecarPublishNameViewController) StopName(key string) {
	self.do(func() {
		self.actOn(&self.stops, key, false, func(ctx context.Context, paramsOf func(network string) any) (func(), error) {
			answer := &sidecar.TlsNamePublished{}
			if err := self.source.ask(ctx, sidecar.TlsMethodNameStop, paramsOf, answer); err != nil {
				return nil, err
			}
			if answer.Problem != "" {
				return nil, errSidecarPublishNameRefused
			}
			if answer.Name == nil {
				// one that was opened at the terminal, which leaves nothing on the list
				return func() { self.drop(key) }, nil
			}
			return func() { self.show(answer.Name) }, nil
		})
	})
}

// Makes the link of an open name for whoever has it anew. The one before ends at
// once, for everyone who came by it. It needs no approval.
func (self *SidecarPublishNameViewController) NewLink(key string) {
	self.do(func() {
		if name := self.current().name(key); name == nil || !self.current().nameOf(name).CanNewLink {
			return
		}
		self.actOn(&self.stops, key, false, func(ctx context.Context, paramsOf func(network string) any) (func(), error) {
			answer, err := self.act(ctx, sidecar.TlsMethodNameLink, paramsOf)
			if err != nil {
				return nil, err
			}
			if answer.Problem != "" || answer.Name.Key != key {
				return nil, errSidecarPublishNameRefused
			}
			return func() { self.show(answer.Name) }, nil
		})
	})
}

// Takes a name that has ended off the list, and its own address out of the network's
// zone.
func (self *SidecarPublishNameViewController) ForgetName(key string) {
	self.do(func() {
		name := self.current().name(key)
		self.actOn(&self.hosts, key, true, func(ctx context.Context, paramsOf func(network string) any) (func(), error) {
			if err := self.removeHost(ctx, name); err != nil {
				return nil, err
			}
			answer := &sidecar.TlsNames{}
			if err := self.source.ask(ctx, sidecar.TlsMethodNameForget, paramsOf, answer); err != nil {
				return nil, err
			}
			return func() {
				self.change(func(state *sidecarPublishNameState) {
					state.names = sidecarPublishNamesOf(answer)
					state.read.empty = len(state.names) == 0
				})
			}, nil
		})
	})
}

// Does one act on a name that has ended, or hasn't. act answers what shows its answer.
func (self *SidecarPublishNameViewController) actOn(sends *sidecarViewSends, key string, ended bool, act func(ctx context.Context, paramsOf func(network string) any) (func(), error)) {
	state := self.current()
	name := state.name(key)
	if name == nil || state.working[key] || (name.State == SidecarPublishNameStateEnded) != ended {
		return
	}
	self.change(func(state *sidecarPublishNameState) {
		state.working, state.errors = sidecarPublishNameSet(state.working, key, true), sidecarPublishNameSet(state.errors, key, sidecarPublishNameActError{})
	})
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (func(), error) {
		return act(ctx, func(network string) any { return &sidecar.TlsNameKeyParams{Network: network, Key: key} })
	}, func(show func(), err error) {
		if errors.Is(err, errSidecarViewLeft) || self.unavailable(err) {
			return
		}
		self.change(func(state *sidecarPublishNameState) {
			state.working, state.errors = sidecarPublishNameSet(state.working, key, false), sidecarPublishNameSet(state.errors, key, sidecarPublishNameActErrorOf(err))
		})
		if err == nil && show != nil {
			show()
		}
		self.reader.ask(false)
	})
}
