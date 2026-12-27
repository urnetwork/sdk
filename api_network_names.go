//go:build !ios_extension && !sidecar_page

package sdk

// The network name's routes (server's names routes; DESIGN-NAMES.md): the name a
// person's network has, claiming it with X, the notice to who holds it, a case
// about a name, and a report of one. The controllers over them are
// sidecar_name_page_view_controller.go, sidecar_name_case_view_controller.go and
// sidecar_name_forms_view_controller.go;
// an app calls those and none of these.
//
// Every answer carries its refusal in error, with one of the SidecarNameError*
// codes. Times are unix milliseconds, 0 for none.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/urnetwork/connect"
)

// How long one call may take. The server asks X while it answers some of them.
const nameApiTimeout = 45 * time.Second

// A refusal of the names routes.
type nameApiError struct {
	Code string `json:"code"`
	// the server's words, in English: only for a code this build doesn't know
	Message string `json:"message"`
	// when to ask again, 0 for never or not known
	RetryAtMillis int64 `json:"retry_at_ms,omitempty"`
}

func (self *nameApiError) Error() string {
	return self.Code + ": " + self.Message
}

type nameApiBinding struct {
	// a SidecarNameBinding* value
	Kind       string `json:"kind"`
	XHandle    string `json:"x_handle,omitempty"`
	ShowHandle bool   `json:"show_handle"`
	SinceMs    int64  `json:"since_ms"`
}

// A claim made with X, as one side of it sees it.
type nameApiClaim struct {
	ClaimId string `json:"claim_id"`
	Name    string `json:"name"`
	// for the claimant alone
	XHandle string `json:"x_handle,omitempty"`
	// a SidecarNameClaim* state, and a SidecarNameReason* value
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	CreateMs int64  `json:"create_ms"`
	// when the name moves unless its holder objects; 0 where a person decides
	MoveMs int64  `json:"move_ms,omitempty"`
	EndMs  int64  `json:"end_ms,omitempty"`
	CaseId string `json:"case_id,omitempty"`
	// for the holder alone: the name the network gets when it picks none
	NextName string `json:"next_name,omitempty"`
	// the holder has objected
	Objected bool `json:"objected,omitempty"`
}

// A name of this network that went to another one.
type nameApiMoved struct {
	Name   string `json:"name"`
	MoveMs int64  `json:"move_ms"`
	// the next rename spends none of the day's
	FreeRename bool `json:"free_rename"`
}

// The network's public address under its name, or one it had.
type nameApiAddress struct {
	Host string `json:"host"`
	// a SidecarNameAddress* value
	State string `json:"state"`
	// retiring: when it ends. waiting: when it can be published
	UntilMs int64 `json:"until_ms,omitempty"`
	// it never carries mail: another network received mail there first
	NoMail bool `json:"no_mail,omitempty"`
}

type nameApiCaseRow struct {
	CaseId string `json:"case_id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Role   string `json:"role"`
	// what the person may still do ends then
	AnswerByMs int64 `json:"answer_by_ms,omitempty"`
	CreateMs   int64 `json:"create_ms"`
}

type nameApiStatus struct {
	Error       *nameApiError `json:"error,omitempty"`
	NetworkName string        `json:"network_name"`
	// an Owner or Admin, who may change the name
	CanAct bool `json:"can_act"`
	// the server can send people to X
	XReady bool `json:"x_ready"`
	// the address that never changes, "" for none
	LabelHost string            `json:"label_host,omitempty"`
	Binding   *nameApiBinding   `json:"binding,omitempty"`
	Claim     *nameApiClaim     `json:"claim,omitempty"`
	Notice    *nameApiClaim     `json:"notice,omitempty"`
	Moved     *nameApiMoved     `json:"moved,omitempty"`
	Address   *nameApiAddress   `json:"address,omitempty"`
	Retiring  []*nameApiAddress `json:"retiring,omitempty"`
	Cases     []*nameApiCaseRow `json:"cases,omitempty"`
}

type nameApiXStartArgs struct {
	Platform string `json:"platform"`
	// `ur` alone: the port on this computer that the browser comes back to
	ReturnPort int64 `json:"return_port,omitempty"`
	// SHA-256 of the attempt's secret, which stays with the app
	SecretSha256 string `json:"secret_sha256"`
	// the person read what X learns and what is kept
	Consent           bool  `json:"consent"`
	DisclosureVersion int64 `json:"disclosure_version"`
}

type nameApiXStartResult struct {
	Error  *nameApiError `json:"error,omitempty"`
	FlowId string        `json:"flow_id"`
	// X's own page, with the state of this request
	Url      string `json:"url"`
	State    string `json:"state"`
	ExpireMs int64  `json:"expire_ms"`
}

type nameApiXFinishArgs struct {
	FlowId string `json:"flow_id"`
	Secret string `json:"secret"`
	// what the browser brought back
	Code string `json:"code"`
}

// What a claim would do now, from a fresh sign-in at X. Nothing is claimed.
type nameApiOffer struct {
	Error   *nameApiError `json:"error,omitempty"`
	ProofId string        `json:"proof_id"`
	XHandle string        `json:"x_handle"`
	Name    string        `json:"name"`
	// a SidecarNameOffer* value, and a SidecarNameReason* value
	Outcome       string `json:"outcome"`
	Reason        string `json:"reason,omitempty"`
	MoveMs        int64  `json:"move_ms,omitempty"`
	RetryAtMs     int64  `json:"retry_at_ms,omitempty"`
	ExpireMs      int64  `json:"expire_ms"`
	CurrentName   string `json:"current_name"`
	CurrentHostMs int64  `json:"current_host_until_ms,omitempty"`
}

type nameApiClaimArgs struct {
	ProofId string `json:"proof_id"`
	// what the person was shown and pressed on: another outcome is refused as changed
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

type nameApiClaimResult struct {
	Error *nameApiError `json:"error,omitempty"`
	Claim *nameApiClaim `json:"claim,omitempty"`
	// with changed: what a claim would do now
	Offer *nameApiOffer `json:"offer,omitempty"`
}

type nameApiClaimIdArgs struct {
	ClaimId string `json:"claim_id"`
}

type nameApiHandOverArgs struct {
	ClaimId string `json:"claim_id"`
	// the name that goes, as the person saw it
	Name    string `json:"name"`
	NewName string `json:"new_name"`
	// look only, and change nothing
	CheckOnly bool `json:"check_only,omitempty"`
}

type nameApiHandOverResult struct {
	Error       *nameApiError `json:"error,omitempty"`
	NetworkName string        `json:"network_name"`
	// until when mail to the old address arrives, 0 without one
	MailUntilMs int64 `json:"mail_until_ms,omitempty"`
}

type nameApiObjectArgs struct {
	ClaimId           string   `json:"claim_id"`
	Text              string   `json:"text"`
	Links             []string `json:"links,omitempty"`
	DisclosureVersion int64    `json:"disclosure_version"`
}

type nameApiShowHandleArgs struct {
	Show bool `json:"show"`
}

type nameApiDoneResult struct {
	Error  *nameApiError `json:"error,omitempty"`
	CaseId string        `json:"case_id,omitempty"`
}

// One case about a name. CaseKey is for somebody with no account here, from the
// link in their mail; a person signed in to a side of it needs none.
type nameApiCaseArgs struct {
	CaseId  string `json:"case_id"`
	CaseKey string `json:"case_key,omitempty"`
}

type nameApiCaseEntry struct {
	EntryId string `json:"entry_id"`
	TimeMs  int64  `json:"time_ms"`
	// a SidecarNameCaseBy* value and a SidecarNameCaseEntry* value
	By    string   `json:"by"`
	Kind  string   `json:"kind"`
	Text  string   `json:"text,omitempty"`
	Links []string `json:"links,omitempty"`
}

type nameApiDecision struct {
	// a SidecarNameDecision* value
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
	TimeMs  int64  `json:"time_ms"`
	// when the name moves, 0 where it stays or has moved
	MoveMs int64 `json:"move_ms,omitempty"`
}

type nameApiAppeal struct {
	// you, or other_side
	By       string           `json:"by"`
	Text     string           `json:"text,omitempty"`
	TimeMs   int64            `json:"time_ms"`
	Decision *nameApiDecision `json:"decision,omitempty"`
}

type nameApiCase struct {
	CaseId string `json:"case_id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	// a SidecarNameCaseRole* value
	Role  string `json:"role"`
	State string `json:"state"`
	// a SidecarNameGround* value
	Ground     string `json:"ground,omitempty"`
	Mark       string `json:"mark,omitempty"`
	MarkOffice string `json:"mark_office,omitempty"`
	MarkNumber string `json:"mark_number,omitempty"`
	// the public evidence, which both sides see
	Links []string `json:"links,omitempty"`
	// for the claimant alone: the words to put on the official profile
	ProfileToken string `json:"profile_token,omitempty"`
	CreateMs     int64  `json:"create_ms"`
	AnswerByMs   int64  `json:"answer_by_ms,omitempty"`
	DecideByMs   int64  `json:"decide_by_ms,omitempty"`
	AppealByMs   int64  `json:"appeal_by_ms,omitempty"`
	CanAnswer    bool   `json:"can_answer"`
	CanExtend    bool   `json:"can_extend"`
	Extended     bool   `json:"extended"`
	CanAppeal    bool   `json:"can_appeal"`
	CanWithdraw  bool   `json:"can_withdraw"`
	// a name that waits for a claimant without a network: until when, and whether the caller's network can have it
	TakeByMs int64               `json:"take_by_ms,omitempty"`
	CanTake  bool                `json:"can_take,omitempty"`
	Entries  []*nameApiCaseEntry `json:"entries,omitempty"`
	Decision *nameApiDecision    `json:"decision,omitempty"`
	Appeal   *nameApiAppeal      `json:"appeal,omitempty"`
}

type nameApiCaseResult struct {
	Error *nameApiError `json:"error,omitempty"`
	Case  *nameApiCase  `json:"case,omitempty"`
}

type nameApiCaseActArgs struct {
	CaseId  string `json:"case_id"`
	CaseKey string `json:"case_key,omitempty"`
	// answer, extend, appeal, withdraw or take
	Act string `json:"act"`
	// this press's own: sent again it does nothing twice
	ActId             string   `json:"act_id"`
	Text              string   `json:"text,omitempty"`
	Links             []string `json:"links,omitempty"`
	DisclosureVersion int64    `json:"disclosure_version,omitempty"`
}

type nameApiRightsArgs struct {
	ActId      string   `json:"act_id"`
	Name       string   `json:"name"`
	Ground     string   `json:"ground"`
	Mark       string   `json:"mark,omitempty"`
	MarkOffice string   `json:"mark_office,omitempty"`
	MarkNumber string   `json:"mark_number,omitempty"`
	Text       string   `json:"text,omitempty"`
	Links      []string `json:"links,omitempty"`
	// the claimant, and whom they act for when it is somebody else
	ClaimantName      string `json:"claimant_name"`
	Represents        string `json:"represents,omitempty"`
	ContactEmail      string `json:"contact_email"`
	Locale            string `json:"locale,omitempty"`
	DisclosureVersion int64  `json:"disclosure_version"`
}

type nameApiReportArgs struct {
	ActId string `json:"act_id"`
	Name  string `json:"name"`
	// a SidecarNameReport* category
	Category string   `json:"category"`
	Text     string   `json:"text,omitempty"`
	Links    []string `json:"links,omitempty"`
	// a SidecarNameReportPlace* value
	Place             string `json:"place"`
	ContactEmail      string `json:"contact_email,omitempty"`
	Locale            string `json:"locale,omitempty"`
	DisclosureVersion int64  `json:"disclosure_version"`
}

type nameApiAddressArgs struct {
	Name string `json:"name"`
}

// Every names route, in one place: the tests hold it to the server's.
const (
	nameRouteStatus     = "/network/name"
	nameRouteXStart     = "/network/name/x-start"
	nameRouteXFinish    = "/network/name/x-finish"
	nameRouteClaim      = "/network/name/claim"
	nameRouteCancel     = "/network/name/claim-cancel"
	nameRouteHandOver   = "/network/name/hand-over"
	nameRouteObject     = "/network/name/object"
	nameRouteShowHandle = "/network/name/show-handle"
	nameRouteRights     = "/names/claim"
	nameRouteReport     = "/names/report"
	nameRouteCase       = "/names/case"
	nameRouteCaseAct    = "/names/case-act"
	nameRoutePublish    = "/network/dns/alias-claim"
	nameRouteUnpublish  = "/network/dns/alias-release"
)

func nameApiGet[R any](ctx context.Context, api *Api, route string, result *R) (*R, error) {
	ctx, cancel := context.WithTimeout(ctx, nameApiTimeout)
	defer cancel()
	return connect.HttpGetWithRawFunction(
		ctx,
		api.getHttpGetRaw(),
		fmt.Sprintf("%s%s", api.apiUrl, route),
		api.GetByJwt(),
		result,
		connect.NewNoopApiCallback[*R](),
	)
}

// One call is one operation: a request whose answer was lost is sent again under
// the call's own key, and does nothing twice.
func nameApiPost[R any](ctx context.Context, api *Api, route string, args any, result *R) (*R, error) {
	ctx, cancel := context.WithTimeout(ctx, nameApiTimeout)
	defer cancel()
	return connect.HttpPostWithRawFunction(
		ctx,
		connect.NewIdempotentOperation(api.idempotentOperationSettings).HttpPostRaw(api.getHttpPostRaw()),
		fmt.Sprintf("%s%s", api.apiUrl, route),
		args,
		api.GetByJwt(),
		result,
		connect.NewNoopApiCallback[*R](),
	)
}

// What a call's failure is to the person: the server's refusal by its code, no
// connection, or an answer that was lost, after which nobody knows.
func nameErrorOf(err error) *nameApiError {
	var refusal *nameApiError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal):
		return refusal
	}
	switch ApiErrorKindFor(err) {
	case ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress:
		return &nameApiError{Code: SidecarNameErrorUnknown}
	}
	if sidecarIsOffline(sidecarComputeApiReadError(err)) {
		return &nameApiError{Code: SidecarNameErrorOffline}
	}
	return &nameApiError{Code: SidecarNameErrorFailed}
}

// What a read's failure is to the screen.
func nameReadError(err error) error {
	switch refusal := nameErrorOf(err); {
	case refusal == nil:
		return nil
	case refusal.Code == SidecarNameErrorOffline:
		return &sidecarReadError{offline: true, cause: err}
	case refusal.Code == SidecarNameErrorNotAllowed, refusal.Code == SidecarNameErrorNoCase:
		return &sidecarReadError{state: SidecarReadNotAllowed, id: refusal.Code, cause: err}
	case refusal.Code == SidecarNameErrorUnavailable:
		return &sidecarReadError{state: SidecarReadUnavailable, id: refusal.Code, cause: err}
	default:
		return &sidecarReadError{id: refusal.Code, cause: err}
	}
}

// The error of an answer, nil for none: a nil *nameApiError in an error isn't nil.
func nameRefusal(refusal *nameApiError, err error) error {
	if err != nil {
		return err
	}
	if refusal != nil {
		return refusal
	}
	return nil
}
