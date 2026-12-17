package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// The Burner and Bot beta's early access (mmm/SIDECAR-BETA.md; the handoff
// mmm/design/sidecar-beta/HANDOFF.md §4.1 and §4.3): the plan response's
// `early_access` field, the request and leave calls, and the beta snapshot
// every app reads.
//
// The account decides, not the build (owner, 2026-12-16, Q1): an admitted
// row on the server is the beta flag. An app turns Burner and Bot on only
// while the snapshot says admitted (and the sidecar's own availability
// agrees); a beta build signed in with an account that is not in shows the
// request card and nothing else. Admission sends no email or push (Q9): the
// app sees it at its next plan read, and the snapshot is rebuilt from each one.
//
// Every type here is gomobile-safe: times are RFC 3339 strings, the program
// map is a list with a lookup, and links are plain strings.

// Early access programs (the keys of the plan response's `early_access`, and
// the `program` of the request and leave calls).
const (
	EarlyAccessProgramSidecar = "sidecar"
)

// The server's states for a network on a program's list
// (EarlyAccessProgram.State).
const (
	EarlyAccessStateOut        = "out"
	EarlyAccessStateGuest      = "guest"
	EarlyAccessStateWaitlisted = "waitlisted"
	EarlyAccessStateAdmitted   = "admitted"
)

// Why adding people is paused (EarlyAccessProgram.PauseReason): a key the
// apps translate, never free text (G13).
const (
	EarlyAccessPauseReasonCapacity = "capacity"
	EarlyAccessPauseReasonFixing   = "fixing"
	EarlyAccessPauseReasonReview   = "review"
)

// What a client shows for a program (EarlyAccessSnapshot.View), one decision
// for every app (mmm/SIDECAR-BETA.md §4's rows).
const (
	// nothing: the plan response does not carry the program (requests are not
	// open, Q3; an older server; no plan read yet)
	EarlyAccessViewHidden = "hidden"
	// a guest account: "create an account first", no Request beta (Q18)
	EarlyAccessViewGuest = "guest"
	// not on the list: the request card with Request beta
	EarlyAccessViewRequest = "request"
	// on the waitlist, with the place in line when HasPlace
	EarlyAccessViewWaiting = "waiting"
	// on the waitlist while adding people is paused, with the reason line
	EarlyAccessViewPaused = "paused"
	// in the beta: Burner and Bot on, the links for other devices, Leave
	EarlyAccessViewAdmitted = "admitted"
)

// The error.code of an early access refusal. error.message is for people
// and may change.
const (
	// guest accounts cannot ask for the beta; the app shows the guest state
	// and asks the person to create an account (Q18)
	EarlyAccessErrorGuest          = "guest"
	EarlyAccessErrorClosed         = "closed"
	EarlyAccessErrorRateLimited    = "rate_limited"
	EarlyAccessErrorNotSignInToken = "not_sign_in_token"
)

// A request or leave call without a program, refused before any request.
var ErrEarlyAccessProgramRequired = errors.New("early access: a program is required")

// A member's beta links, only ever sent for an admitted account (Q1, Q14):
// TestFlight's public link for iPhone, iPad and Mac, the Play testing opt-in
// page, and a desktop download when one ships (Q12).
type EarlyAccessLinks struct {
	Testflight string `json:"testflight,omitempty"`
	Play       string `json:"play,omitempty"`
	Desktop    string `json:"desktop,omitempty"`
}

// The caller's entry for one program in the plan response's `early_access`
// object.
type EarlyAccessProgram struct {
	// the key it came under (not on the wire inside the entry)
	Program string `json:"-"`
	// One of the EarlyAccessState values. An older server can omit out.
	State string `json:"state"`
	// The configured daily admissions for this program, shared across accounts.
	DailyAdmit int64 `json:"daily_admit"`
	// when the network asked, RFC 3339
	RequestTime string `json:"request_time,omitempty"`
	// adding people is paused, and why (an EarlyAccessPauseReason* key)
	Paused      bool   `json:"paused"`
	PauseReason string `json:"pause_reason,omitempty"`
	// while waitlisted only (SB-3): the network's place in the daily job's
	// first-come order, 1 at the front, and how many are waiting. Real counts,
	// never rounded or estimated (G3)
	Position int64 `json:"position,omitempty"`
	Waiting  int64 `json:"waiting,omitempty"`
	// for an admitted network only
	Links *EarlyAccessLinks `json:"links,omitempty"`
}

// The plan response's `early_access` object as a list (gomobile binds no
// maps), keyed on the wire by program.
type EarlyAccessProgramList struct {
	exportedList[*EarlyAccessProgram]
}

// An empty list for the program entries in a balance answer.
func NewEarlyAccessProgramList() *EarlyAccessProgramList {
	return &EarlyAccessProgramList{
		exportedList: *newExportedList[*EarlyAccessProgram](),
	}
}

// The caller's entry for a program, or nil when the response does not carry
// it.
func (self *EarlyAccessProgramList) ForProgram(program string) *EarlyAccessProgram {
	for _, p := range self.values {
		if p != nil && p.Program == program {
			return p
		}
	}
	return nil
}

// Keep only non-null program entries, in stable program order.
func (self *EarlyAccessProgramList) UnmarshalJSON(b []byte) error {
	var programEntries map[string]*EarlyAccessProgram
	if err := json.Unmarshal(b, &programEntries); err != nil {
		return err
	}
	self.values = nil
	programs := make([]string, 0, len(programEntries))
	for program := range programEntries {
		programs = append(programs, program)
	}
	sortStrings(programs)
	for _, program := range programs {
		p := programEntries[program]
		if p == nil {
			continue
		}
		p.Program = program
		self.values = append(self.values, p)
	}
	return nil
}

// Keeps the wire shape (an object keyed by program), which is
// what the web reads.
func (self *EarlyAccessProgramList) MarshalJSON() ([]byte, error) {
	programEntries := map[string]*EarlyAccessProgram{}
	for _, p := range self.values {
		if p != nil {
			programEntries[p.Program] = p
		}
	}
	return json.Marshal(programEntries)
}

// What an app shows for a program, built from one plan read. It only ever
// narrows what the server sent: links only while admitted and only as https
// addresses, the place in line only while waitlisted, a pause reason only from
// the closed set.
type EarlyAccessSnapshot struct {
	// A controller advances this whenever its snapshot changes.
	Version int64  `json:"version"`
	Program string `json:"program"`
	// one of the EarlyAccessView* values
	View string `json:"view"`
	// the plan response carries the program, so requests are open (Q3)
	Offered bool `json:"offered"`
	// the account is a guest, which cannot ask (Q18)
	Guest bool `json:"guest"`
	// The server's state, "" when no known state is present.
	State string `json:"state"`
	// The configured daily admissions for this program, shared across accounts.
	DailyAdmit int64 `json:"daily_admit"`
	// RFC 3339, "" when not on the list
	RequestTime string `json:"request_time"`
	Paused      bool   `json:"paused"`
	// one of the EarlyAccessPauseReason* keys, "" when not paused or the
	// server sent a key this sdk does not know (show the paused line alone)
	PauseReason string `json:"pause_reason"`
	// while waitlisted; 0 otherwise. Show them only when HasPlace
	Position int64 `json:"position"`
	Waiting  int64 `json:"waiting"`
	// a member's links, "" for each one not sent and always "" when not
	// admitted
	TestflightUrl string `json:"testflight_url"`
	PlayUrl       string `json:"play_url"`
	DesktopUrl    string `json:"desktop_url"`
}

// The snapshot for program from a plan response (nil before the first plan
// read) and whether the account is a guest. Prefer
// SubscriptionBalanceViewController.GetEarlyAccess, which takes both from the
// controller's last read.
func NewEarlyAccessSnapshot(program string, result *SubscriptionBalanceResult, guest bool) *EarlyAccessSnapshot {
	snapshot := newEarlyAccessSnapshot(program, result, guest)
	snapshot.Version = 1
	return snapshot
}

// Build the value before its producer assigns the next version.
func newEarlyAccessSnapshot(program string, result *SubscriptionBalanceResult, guest bool) *EarlyAccessSnapshot {
	snapshot := &EarlyAccessSnapshot{
		Program: program,
		View:    EarlyAccessViewHidden,
		Guest:   guest,
	}
	if result == nil || result.EarlyAccess == nil {
		return snapshot
	}
	entry := result.EarlyAccess.ForProgram(program)
	if entry == nil {
		return snapshot
	}
	snapshot.Offered = true
	if 0 < entry.DailyAdmit {
		snapshot.DailyAdmit = entry.DailyAdmit
	}
	snapshot.Paused = entry.Paused
	if entry.Paused {
		snapshot.PauseReason = earlyAccessPauseReason(entry.PauseReason)
	}
	// A guest may never see a stale admission, links or another account's place.
	if guest || result.Guest || entry.State == EarlyAccessStateGuest {
		snapshot.Guest = true
		snapshot.State = EarlyAccessStateGuest
		snapshot.View = EarlyAccessViewGuest
		return snapshot
	}
	snapshot.State = entry.State
	switch entry.State {
	case EarlyAccessStateAdmitted:
		snapshot.View = EarlyAccessViewAdmitted
		snapshot.RequestTime = entry.RequestTime
		if entry.Links != nil {
			snapshot.TestflightUrl = earlyAccessLink(entry.Links.Testflight)
			snapshot.PlayUrl = earlyAccessLink(entry.Links.Play)
			snapshot.DesktopUrl = earlyAccessLink(entry.Links.Desktop)
		}
	case EarlyAccessStateWaitlisted:
		snapshot.View = EarlyAccessViewWaiting
		if entry.Paused {
			snapshot.View = EarlyAccessViewPaused
		}
		snapshot.RequestTime = entry.RequestTime
		if 0 < entry.Position {
			snapshot.Position = entry.Position
		}
		if 0 < entry.Waiting {
			snapshot.Waiting = entry.Waiting
		}
	case EarlyAccessStateOut:
		snapshot.View = EarlyAccessViewRequest
	default:
		// An omitted or unfamiliar state grants no access.
		snapshot.State = ""
		snapshot.View = EarlyAccessViewRequest
	}
	return snapshot
}

// A key from the closed set, "" otherwise.
func earlyAccessPauseReason(reason string) string {
	switch reason {
	case EarlyAccessPauseReasonCapacity, EarlyAccessPauseReasonFixing, EarlyAccessPauseReasonReview:
		return reason
	default:
		return ""
	}
}

// An absolute https address with a host and no credentials, "" otherwise.
func earlyAccessLink(link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return link
}

// Whether the account is in the beta: the only thing that
// turns Burner and Bot on (Q1).
func (self *EarlyAccessSnapshot) IsAdmitted() bool {
	return self.View == EarlyAccessViewAdmitted
}

// Whether the account is on the waitlist, paused or not.
func (self *EarlyAccessSnapshot) IsWaitlisted() bool {
	return self.View == EarlyAccessViewWaiting || self.View == EarlyAccessViewPaused
}

// Whether Request beta may be offered: requests are open,
// the account is not a guest and is not on the list.
func (self *EarlyAccessSnapshot) CanRequest() bool {
	return self.View == EarlyAccessViewRequest
}

// Whether Leave the waitlist or Leave the beta may be offered.
func (self *EarlyAccessSnapshot) CanLeave() bool {
	return self.IsWaitlisted() || self.IsAdmitted()
}

// Whether the place in line can be shown: waitlisted, with
// a place of at least 1 and no more than the number waiting. A pair that
// does not fit (one of the counts missing, or a waiting count read before
// the network's own request reached it) shows neither figure; the sdk never
// adjusts them (G3).
func (self *EarlyAccessSnapshot) HasPlace() bool {
	return self.IsWaitlisted() && 1 <= self.Position && self.Position <= self.Waiting
}

// Whether any beta link may be shown (admitted only).
func (self *EarlyAccessSnapshot) HasLinks() bool {
	return self.TestflightUrl != "" || self.PlayUrl != "" || self.DesktopUrl != ""
}

// The request time as unix milliseconds, 0 when absent or unreadable.
func (self *EarlyAccessSnapshot) RequestTimeUnixMillis() int64 {
	if self.RequestTime == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, self.RequestTime)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// The early_access.left event's `from` for leaving now:
// EarlyAccessLeftFromBeta for a member, EarlyAccessLeftFromWaitlist for a
// waitlisted account, "" when there is nothing to leave.
func (self *EarlyAccessSnapshot) LeftFrom() string {
	switch {
	case self.IsAdmitted():
		return EarlyAccessLeftFromBeta
	case self.IsWaitlisted():
		return EarlyAccessLeftFromWaitlist
	default:
		return ""
	}
}

// The plan response's entry for program, nil when the response does not
// carry it.
func (self *SubscriptionBalanceResult) EarlyAccessProgram(program string) *EarlyAccessProgram {
	if self.EarlyAccess == nil {
		return nil
	}
	return self.EarlyAccess.ForProgram(program)
}

// The beta snapshot for program from the controller's last plan read, rebuilt
// on every read: SubscriptionBalanceChangeListener fires after each one, and
// there is no push (Q9). Before the first read, and after Stop, it is
// EarlyAccessViewHidden.
func (self *SubscriptionBalanceViewController) GetEarlyAccess(program string) *EarlyAccessSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	guest := self.jwtGuest || (self.loaded && self.serverGuest)
	snapshot := newEarlyAccessSnapshot(program, self.lastResult, guest)
	snapshot.Version = self.earlyAccessVersions.of(snapshot)
	return snapshot
}

// Asks for program's beta and, once the server takes it,
// reads the plan again so GetEarlyAccess shows the waitlist.
func (self *SubscriptionBalanceViewController) RequestEarlyAccess(program string, callback EarlyAccessCallback) {
	self.api.EarlyAccessRequest(&EarlyAccessArgs{Program: program}, self.refreshAfterEarlyAccess(callback))
}

// Leaves program's waitlist or beta and, once the server
// takes it, reads the plan again, which turns Burner and Bot off. Nothing on
// the device is deleted (Q19).
func (self *SubscriptionBalanceViewController) LeaveEarlyAccess(program string, callback EarlyAccessCallback) {
	self.api.EarlyAccessLeave(&EarlyAccessArgs{Program: program}, self.refreshAfterEarlyAccess(callback))
}

// Only an accepted action requires a fresh plan.
func (self *SubscriptionBalanceViewController) refreshAfterEarlyAccess(callback EarlyAccessCallback) EarlyAccessCallback {
	return connect.NewApiCallback[*EarlyAccessResult](func(result *EarlyAccessResult, err error) {
		if err == nil && result != nil && result.Error == nil {
			self.Refresh()
		}
		if callback != nil {
			callback.Result(result, err)
		}
	})
}

// ----- the request and leave calls -----

// Both actions take only the program key.
type EarlyAccessArgs struct {
	// the program, EarlyAccessProgramSidecar
	Program string `json:"program"`
}

// An application refusal delivered in a successful response.
type EarlyAccessError struct {
	// One of the EarlyAccessError values for a recognized refusal.
	Code    string `json:"code"`
	Message string `json:"message"`
}

// The guest refusal (Q18): show the guest state, not an error.
func (self *EarlyAccessError) IsGuest() bool {
	return self.Code == EarlyAccessErrorGuest
}

// The server returns an empty object for an accepted request or leave.
type EarlyAccessResult struct {
	// set when the server refused; nil when it took the call
	Error *EarlyAccessError `json:"error,omitempty"`
}

// Whether the server refused because the account is a guest.
func (self *EarlyAccessResult) IsGuestRefusal() bool {
	return self.Error != nil && self.Error.IsGuest()
}

// Receives either the server answer or a transport failure.
type EarlyAccessCallback connect.ApiCallback[*EarlyAccessResult]

// Puts the signed-in network on program's waitlist
// (POST /early-access/request). A guest is refused with
// EarlyAccessErrorGuest. The state shows at the next plan read.
func (self *Api) EarlyAccessRequest(args *EarlyAccessArgs, callback EarlyAccessCallback) {
	self.earlyAccessPost("/early-access/request", args, callback)
}

// Takes the signed-in network off program's waitlist or out of its beta (POST
// /early-access/leave). Asking again later joins at the end of the list (Q19).
func (self *Api) EarlyAccessLeave(args *EarlyAccessArgs, callback EarlyAccessCallback) {
	self.earlyAccessPost("/early-access/leave", args, callback)
}

// One tap is one operation. Retries share its key and cannot cross a
// sign-in, even if a second login has the same network id.
func (self *Api) earlyAccessPost(path string, args *EarlyAccessArgs, callback EarlyAccessCallback) {
	var body EarlyAccessArgs
	if args != nil {
		body.Program = strings.TrimSpace(args.Program)
	}
	target := self.captureNetworkTarget()
	runAsyncApiRequest[*EarlyAccessResult](callback, func(callback connect.ApiCallback[*EarlyAccessResult]) {
		if body.Program == "" {
			callback.Result(nil, ErrEarlyAccessProgramRequired)
			return
		}
		admit := func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return &connect.RequestNotSentError{Err: err}
			}
			if !self.networkTargetCurrent(target) {
				return &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST %s", ErrNetworkCredentialRequired, path)}
			}
			return nil
		}
		operation := connect.NewIdempotentOperation(self.idempotentOperationSettings)
		post := operation.HttpPostRaw(self.getHttpPostRawWithAdmission(admit, target.generation))
		connect.HttpPostWithRawFunction(
			self.ctx,
			post,
			strings.TrimRight(self.apiUrl, "/")+path,
			&body,
			target.byJwt,
			&EarlyAccessResult{},
			connect.NewApiCallback[*EarlyAccessResult](func(result *EarlyAccessResult, err error) {
				if err == nil && !self.networkTargetCurrent(target) {
					callback.Result(nil, ErrNetworkCredentialRequired)
					return
				}
				callback.Result(result, err)
			}),
		)
	})
}
