//go:build sidecar_http || sidecar_page || !js

// The page Worker's requests and its operations (§18.8's messages row): a request names one operation and its
// fields, every one of them checked here before anything is read, so a request the frame let through that this
// Worker would not take still answers invalid and reaches no seam.
//
//	list              repo_id, [ref], [path | path_base64]          a directory's children, as EvsRepo.List verifies them
//	read_view         repo_id, path | path_base64, [ref], [version],  a file's content and what its push signed, and
//	                  [history]                                     with history its versions (EvsRepo.ReadHead, History)
//	record_view       log_id, [after]                               a record log's verified entries (RecordReader)
//	directory_view    [kind], [member_id], [repo_id],               the team directory's current items, filtered
//	                  [active_only], [query], [include_private],    locally (ops_directory.go); or with announcement_id
//	                  [after] | announcement_id,                    the one item, a writer's where two writers use the id
//	                  [writer_sidecar_id]
//	config_view       nothing                                       the verified config's members, sidecars, names,
//	                                                                tags, groups, labels and policy (ops_config.go)
//	drop_states       repo_id, [ref]                                a repo's drops with their states, the paths each
//	                                                                covers and a pending one's device command
//	                                                                (ops_drops.go)
//	sign_out          nothing                                       SidecarRevoke{removed}, the client removed, the
//	                                                                network's state wiped (Sidecar.Logout)
//	search            [query], [repo_id], [scope], [since_ms],       one search's first page as hit views (ops_search.go,
//	                  [until_ms], [fuzzy], [allow_metered],         SDK-M10-04); search_more its next state or page,
//	                  [page_size]                                   search_cancel its end, search_status a repo's or
//	search_more       search_id, [page_size]                        every repo's status, search_policy this browser's
//	search_cancel     search_id                                     policy for all (§18.8's messages row)
//	search_status     [repo_id]
//	search_policy     [repo_id], [policy]
//	enroll            code                                          bind the marked top-level client and report its admission
//	admission_status  nothing                                       this browser's verified admission
//
// The console's directory_view, config_view and drop_states remain reads. The protected member
// page also accepts the typed approval and browser-admission operations.
//
// A field an operation does not take must be empty. ids are uuid strings, versions decimal strings, names UTF-8 text
// or, for bytes that are not UTF-8, base64 (plan-EVS1-ref-name-bytes). Each field's bound is WorkerSettings'.

package sidecarworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// The operations, as requests name them.
const (
	OperationList                    = "list"
	OperationReadView                = "read_view"
	OperationRecordView              = "record_view"
	OperationDirectoryView           = "directory_view"
	OperationConfigView              = "config_view"
	OperationSignOut                 = "sign_out"
	OperationEnroll                  = "enroll"
	OperationAdmissionStatus         = "admission_status"
	OperationApprovalsPending        = "approvals_pending"
	OperationApprovalDecide          = "approval_decide"
	OperationBrowserAdmissionPreview = "browser_admission_preview"
	OperationBrowserAdmissionConfirm = "browser_admission_confirm"
	// The browser's presence (sidecar's page_member_presence.go): its state, an enrollment on the person's
	// confirmation, the browser's answer to a session's ceremony, and a session's cancel.
	OperationPresenceStatus = "presence_status"
	OperationPresenceEnroll = "presence_enroll"
	OperationPresenceAnswer = "presence_answer"
	OperationPresenceCancel = "presence_cancel"
)

// One request, as the frame passes it: an operation, the page's correlation id, and the operation's fields.
type Request struct {
	// The page's correlation id, 1 to RequestIdMaxByteCount of [A-Za-z0-9_-], which the reply repeats.
	Id        string `json:"id"`
	Operation string `json:"op"`
	// A repo's or a record log's id; for directory_view, a run in the repo or the repo's own item.
	RepoId string `json:"repo_id,omitempty"`
	LogId  string `json:"log_id,omitempty"`
	// A ref's name as UTF-8; empty reads main.
	Ref string `json:"ref,omitempty"`
	// A path, raw names joined by /: as UTF-8 text, or as base64 of its bytes when they are not UTF-8. Not both.
	Path       string `json:"path,omitempty"`
	PathBase64 string `json:"path_base64,omitempty"`
	// read_view: an older version of the path, decimal; empty or 0 reads the newest.
	Version string `json:"version,omitempty"`
	// read_view: also the path's versions.
	History bool `json:"history,omitempty"`
	// record_view and directory_view: the index of the first entry or item to return, decimal, as a reply's next
	// named it; empty is 0.
	After string `json:"after,omitempty"`
	// enroll: the ur.io session's one-time code (plan-SDK-key-origin-credential, option 2).
	Code string `json:"code,omitempty"`
	// directory_view's filter (§16.11's tools row), each set field narrowing: an item kind (run, worker or repo); the
	// item's member in this device's state; only items shown active now; words each of which must appear in some text
	// field; private markers too.
	Kind           string `json:"kind,omitempty"`
	MemberId       string `json:"member_id,omitempty"`
	ActiveOnly     bool   `json:"active_only,omitempty"`
	Query          string `json:"query,omitempty"`
	IncludePrivate bool   `json:"include_private,omitempty"`
	// directory_view of one item: its announcement id, and the writer whose run or worker item it is where two writers
	// use the id (id_reuse). With an announcement id no filter field or after is taken.
	AnnouncementId  string `json:"announcement_id,omitempty"`
	WriterSidecarId string `json:"writer_sidecar_id,omitempty"`
	// search's (ops_search.go): query is the search's text; a scope (cached, latest or all), a time range in
	// milliseconds since the epoch as decimals, near hits, all past §18.4's metered cap, and the hits a page, a decimal.
	Scope        string `json:"scope,omitempty"`
	SinceMs      string `json:"since_ms,omitempty"`
	UntilMs      string `json:"until_ms,omitempty"`
	Fuzzy        bool   `json:"fuzzy,omitempty"`
	AllowMetered bool   `json:"allow_metered,omitempty"`
	PageSize     string `json:"page_size,omitempty"`
	// search_more's and search_cancel's search, as search's reply named it.
	SearchId string `json:"search_id,omitempty"`
	// search_policy's mode for all: background, wifi_charging, on_demand or never; empty restores the default.
	Policy           string    `json:"policy,omitempty"`
	ApprovalRevision string    `json:"approval_revision,omitempty"`
	ApprovalId       string    `json:"approval_id,omitempty"`
	Decision         string    `json:"decision,omitempty"`
	Selected         []*uint32 `json:"selected,omitempty"`
	// approval_decide on a request for access: the hours it is given for, absent for as long as was asked.
	AccessHours     *int64 `json:"access_hours,omitempty"`
	Confirmation    string `json:"confirmation,omitempty"`
	SafetyNumber    string `json:"safety_number,omitempty"`
	TargetSidecarId string `json:"target_sidecar_id,omitempty"`
	MemberDevice    *bool  `json:"member_device,omitempty"`
	// presence_answer's and presence_cancel's session, as a step named it, and presence_answer's browser fields as
	// base64, each bounded again by sidecar's PagePresenceSettings.
	PresenceSessionId string `json:"presence_session_id,omitempty"`
	CredentialId      []byte `json:"credential_id,omitempty"`
	PublicKeySpki     []byte `json:"public_key_spki,omitempty"`
	ClientDataJson    []byte `json:"client_data_json,omitempty"`
	AuthenticatorData []byte `json:"authenticator_data,omitempty"`
	Signature         []byte `json:"signature,omitempty"`
	// presence_answer's alone, in place of the browser's fields: the person's press, for a step that takes no key. It is no
	// operation of its own, so that whatever holds a page off an answer holds it off this one.
	Pressed bool `json:"pressed,omitempty"`
}

// A request from its JSON, refusing a field this package does not know.
func ParseRequest(requestJson []byte) (*Request, error) {
	decoder := json.NewDecoder(bytes.NewReader(requestJson))
	decoder.DisallowUnknownFields()
	request := &Request{}
	if err := decoder.Decode(request); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("a request is one JSON object")
	}
	return request, nil
}

// The id of a request that did not parse, where it is one a reply may repeat, else empty.
func readableRequestId(requestJson []byte, settings *WorkerSettings) string {
	partial := &struct {
		Id string `json:"id"`
	}{}
	if json.Unmarshal(requestJson, partial) != nil || !validRequestId(partial.Id, settings) {
		return ""
	}
	return partial.Id
}

// Whether id is 1 to RequestIdMaxByteCount of [A-Za-z0-9_-].
func validRequestId(id string, settings *WorkerSettings) bool {
	if id == "" || settings.RequestIdMaxByteCount < len(id) {
		return false
	}
	for _, c := range []byte(id) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// The checks every request passes, whatever its operation.
func checkRequest(request *Request, settings *WorkerSettings) error {
	if !validRequestId(request.Id, settings) {
		return errors.New("a request id is 1 to RequestIdMaxByteCount of [A-Za-z0-9_-]")
	}
	return nil
}

// The request's fields an operation reads, checked.
type requestFields struct {
	repoId  sidecar.Id
	logId   sidecar.Id
	refName []byte
	path    string
	version uint64
	after   int
	// directory_view's: a repo filter, nil for none, and the rest of the filter; or the one item's id and writer
	repoIdFilter    *sidecar.Id
	kind            sidecar.DirectoryAnnouncementKind
	memberId        *sidecar.Id
	activeOnly      bool
	query           string
	includePrivate  bool
	announcementId  *sidecar.Id
	writerSidecarId *sidecar.Id
	// search's (ops_search.go)
	search          *searchFields
	approvalId      *sidecar.Id
	selected        []uint32
	accessHours     int64
	targetSidecarId *sidecar.Id
	// presence_answer's and presence_cancel's session id, in its canonical text
	presenceSessionId string
}

// Which fields an operation takes, beyond Id and Operation.
type requestShape struct {
	// repo_id required, or taken as an optional filter
	repoId       bool
	repoIdFilter bool
	logId        bool
	ref          bool
	path         bool
	version      bool
	history      bool
	after        bool
	code         bool
	// directory_view's filter and its one item
	kind            bool
	memberId        bool
	activeOnly      bool
	query           bool
	includePrivate  bool
	announcementId  bool
	writerSidecarId bool
	// search's (ops_search.go): its query fields, its page size, its search id and its policy
	searchQuery      bool
	searchPageSize   bool
	searchId         bool
	searchPolicy     bool
	approvalRevision bool
	approvalDecision bool
	browserAdmission bool
	confirmation     bool
	// presence_enroll's confirmation alone; presence_answer's and presence_cancel's session; presence_answer's fields
	presenceConfirmation bool
	presenceSession      bool
	presenceAnswer       bool
}

// An optional id field: nil when empty, else the id it parses to.
func optionalRequestId(text string) (*sidecar.Id, error) {
	if text == "" {
		return nil, nil
	}
	id, err := sidecar.ParseId(text)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// request's fields under shape, each held to settings' bounds: each field shape does not take is empty, and each it
// takes parses.
func (self requestShape) fields(request *Request, settings *WorkerSettings) (*requestFields, error) {
	fields := &requestFields{}
	refuse := func(set bool, takes bool) bool {
		return set && !takes
	}
	if refuse(request.RepoId != "", self.repoId || self.repoIdFilter) || refuse(request.LogId != "", self.logId) || refuse(request.Ref != "", self.ref) ||
		refuse(request.Path != "" || request.PathBase64 != "", self.path) || refuse(request.Version != "", self.version) ||
		refuse(request.History, self.history) || refuse(request.After != "", self.after) || refuse(request.Code != "", self.code) ||
		refuse(request.Kind != "", self.kind) || refuse(request.MemberId != "", self.memberId) || refuse(request.ActiveOnly, self.activeOnly) ||
		refuse(request.Query != "", self.query) || refuse(request.IncludePrivate, self.includePrivate) ||
		refuse(request.AnnouncementId != "", self.announcementId) || refuse(request.WriterSidecarId != "", self.writerSidecarId) ||
		refuse(request.Scope != "" || request.SinceMs != "" || request.UntilMs != "" || request.Fuzzy || request.AllowMetered, self.searchQuery) ||
		refuse(request.PageSize != "", self.searchPageSize) || refuse(request.SearchId != "", self.searchId) ||
		refuse(request.Policy != "", self.searchPolicy) || refuse(request.ApprovalRevision != "", self.approvalRevision) ||
		refuse(request.ApprovalId != "" || request.Decision != "" || request.Selected != nil || request.AccessHours != nil, self.approvalDecision) ||
		refuse(request.TargetSidecarId != "" || request.MemberDevice != nil, self.browserAdmission) ||
		refuse(request.Confirmation != "", self.confirmation || self.presenceConfirmation) ||
		refuse(request.SafetyNumber != "", self.confirmation) || refuse(request.PresenceSessionId != "", self.presenceSession) ||
		refuse(request.CredentialId != nil || request.PublicKeySpki != nil || request.ClientDataJson != nil ||
			request.AuthenticatorData != nil || request.Signature != nil || request.Pressed, self.presenceAnswer) {
		return nil, errors.New("a field this operation does not take")
	}
	if self.repoId {
		repoId, err := sidecar.ParseId(request.RepoId)
		if err != nil {
			return nil, err
		}
		fields.repoId = repoId
	} else if self.repoIdFilter {
		repoId, err := optionalRequestId(request.RepoId)
		if err != nil {
			return nil, err
		}
		fields.repoIdFilter = repoId
	}
	if self.logId {
		logId, err := sidecar.ParseId(request.LogId)
		if err != nil {
			return nil, err
		}
		fields.logId = logId
	}
	if request.Ref != "" {
		if settings.RequestRefMaxByteCount < len(request.Ref) || !utf8.ValidString(request.Ref) {
			return nil, errors.New("a ref is up to RequestRefMaxByteCount bytes of UTF-8")
		}
		fields.refName = []byte(request.Ref)
	}
	switch {
	case request.Path != "" && request.PathBase64 != "":
		return nil, errors.New("a path is text or base64, not both")
	case request.PathBase64 != "":
		path, err := base64.StdEncoding.Strict().DecodeString(request.PathBase64)
		if err != nil {
			return nil, err
		}
		fields.path = string(path)
	default:
		if !utf8.ValidString(request.Path) {
			return nil, errors.New("a text path is UTF-8")
		}
		fields.path = request.Path
	}
	if settings.RequestPathMaxByteCount < len(fields.path) {
		return nil, errors.New("a path is up to RequestPathMaxByteCount bytes")
	}
	if request.Version != "" {
		version, err := strconv.ParseUint(request.Version, 10, 64)
		if err != nil {
			return nil, err
		}
		fields.version = version
	}
	if request.After != "" {
		after, err := strconv.Atoi(request.After)
		if err != nil || after < 0 {
			return nil, errors.New("after is a decimal index")
		}
		fields.after = after
	}
	if request.Code != "" && (settings.RequestCodeMaxByteCount < len(request.Code) || !printableAscii(request.Code)) {
		return nil, errors.New("a code is up to RequestCodeMaxByteCount printable ASCII bytes")
	}
	if request.Kind != "" {
		kind, ok := directoryKindNamed(request.Kind)
		if !ok {
			return nil, errors.New("a kind is run, worker or repo")
		}
		fields.kind = kind
	}
	var err error
	if fields.memberId, err = optionalRequestId(request.MemberId); err != nil {
		return nil, err
	}
	if request.Query != "" && (settings.RequestQueryMaxByteCount < len(request.Query) || !utf8.ValidString(request.Query)) {
		return nil, errors.New("a query is up to RequestQueryMaxByteCount bytes of UTF-8")
	}
	fields.query = request.Query
	fields.activeOnly = request.ActiveOnly
	fields.includePrivate = request.IncludePrivate
	if fields.announcementId, err = optionalRequestId(request.AnnouncementId); err != nil {
		return nil, err
	}
	if fields.writerSidecarId, err = optionalRequestId(request.WriterSidecarId); err != nil {
		return nil, err
	}
	if self.searchQuery || self.searchPageSize || self.searchId || self.searchPolicy {
		if fields.search, err = searchFieldsOf(request, settings); err != nil {
			return nil, err
		}
	}
	if request.ApprovalRevision != "" && !pageApprovalDigestValid(request.ApprovalRevision) {
		return nil, errors.New("invalid approval revision")
	}
	if self.confirmation && (!pageApprovalDigestValid(request.Confirmation) || len(request.SafetyNumber) > settings.RequestCodeMaxByteCount) {
		return nil, errors.New("invalid approval confirmation")
	}
	if self.approvalDecision {
		fields.approvalId, err = optionalRequestId(request.ApprovalId)
		if err != nil || fields.approvalId == nil || *fields.approvalId == (sidecar.Id{}) {
			return nil, errors.New("invalid approval id")
		}
		switch request.Decision {
		case sidecar.SidecarDecisionApprove, sidecar.SidecarDecisionDeny, sidecar.SidecarDecisionRevoke:
		default:
			return nil, errors.New("invalid approval decision")
		}
		if request.Selected != nil {
			fields.selected = make([]uint32, len(request.Selected))
			for i, index := range request.Selected {
				if index == nil {
					return nil, errors.New("a selected event needs an explicit index")
				}
				fields.selected[i] = *index
			}
		}
		if request.AccessHours != nil {
			if *request.AccessHours <= 0 || request.Decision != sidecar.SidecarDecisionApprove {
				return nil, errors.New("invalid hours of access")
			}
			fields.accessHours = *request.AccessHours
		}
	}
	if self.browserAdmission {
		fields.targetSidecarId, err = optionalRequestId(request.TargetSidecarId)
		if err != nil || fields.targetSidecarId == nil || *fields.targetSidecarId == (sidecar.Id{}) || request.MemberDevice == nil {
			return nil, errors.New("invalid browser admission target")
		}
	}
	if self.presenceConfirmation && !pageApprovalDigestValid(request.Confirmation) {
		return nil, errors.New("invalid presence confirmation")
	}
	if self.presenceSession {
		sessionId, err := sidecar.ParseId(request.PresenceSessionId)
		if err != nil || sessionId == (sidecar.Id{}) || sessionId.String() != request.PresenceSessionId {
			return nil, errors.New("invalid presence session")
		}
		fields.presenceSessionId = request.PresenceSessionId
	}
	if self.presenceAnswer && request.Pressed {
		if request.CredentialId != nil || request.PublicKeySpki != nil || request.ClientDataJson != nil || request.AuthenticatorData != nil || request.Signature != nil {
			return nil, errors.New("a press names no credential")
		}
	} else if self.presenceAnswer && (len(request.CredentialId) == 0 || len(request.ClientDataJson) == 0) {
		return nil, errors.New("a presence answer names its credential and client data")
	}
	return fields, nil
}

func pageApprovalDigestValid(value string) bool {
	if len(value) != hex.EncodedLen(sha256.Size) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// Whether s is printable ASCII, with no space.
func printableAscii(s string) bool {
	for _, c := range []byte(s) {
		if c <= ' ' || '~' < c {
			return false
		}
	}
	return true
}

// One operation: the fields it takes, and how it answers a request that passed them.
type workerOperation struct {
	shape requestShape
	// a path is required
	needsPath bool
	// what the fields must hold together beyond their shape, nil for nothing
	check func(fields *requestFields) error
	run   func(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply
}

// The request's fields under the operation's shape, checked against settings' bounds.
func (self *workerOperation) fields(request *Request, settings *WorkerSettings) (*requestFields, error) {
	fields, err := self.shape.fields(request, settings)
	if err != nil {
		return nil, err
	}
	if self.needsPath && fields.path == "" {
		return nil, errors.New("this operation reads a path")
	}
	if self.check != nil {
		if err := self.check(fields); err != nil {
			return nil, err
		}
	}
	return fields, nil
}

// The browser's original operations by name, including those used by the read-only console.
var workerOperations = map[string]*workerOperation{
	OperationList: {
		shape: requestShape{repoId: true, ref: true, path: true},
		run:   runList,
	},
	OperationReadView: {
		shape:     requestShape{repoId: true, ref: true, path: true, version: true, history: true},
		needsPath: true,
		run:       runReadView,
	},
	OperationRecordView: {
		shape: requestShape{logId: true, after: true},
		run:   runRecordView,
	},
	OperationDirectoryView: {
		shape: requestShape{
			repoIdFilter: true, kind: true, memberId: true, activeOnly: true, query: true, includePrivate: true, after: true,
			announcementId: true, writerSidecarId: true,
		},
		check: checkDirectoryViewFields,
		run:   runDirectoryView,
	},
	OperationConfigView: {
		run: runConfigView,
	},
	OperationSignOut: {
		run: runSignOut,
	},
	OperationEnroll: {
		shape: requestShape{code: true},
		run:   runEnroll,
	},
	OperationAdmissionStatus: {
		run: runAdmissionStatus,
	},
	OperationSearch: {
		shape: requestShape{repoIdFilter: true, query: true, searchQuery: true, searchPageSize: true},
		run:   runSearch,
	},
	OperationSearchMore: {
		shape: requestShape{searchId: true, searchPageSize: true},
		check: checkSearchIdField,
		run:   runSearchMore,
	},
	OperationSearchCancel: {
		shape: requestShape{searchId: true},
		check: checkSearchIdField,
		run:   runSearchCancel,
	},
	OperationSearchStatus: {
		shape: requestShape{repoIdFilter: true},
		run:   runSearchStatus,
	},
	OperationSearchPolicy: {
		shape: requestShape{repoIdFilter: true, searchPolicy: true},
		run:   runSearchPolicy,
	},
	OperationDropStates: {
		shape: requestShape{repoId: true, ref: true},
		run:   runDropStates,
	},
}

// The protected member page uses the core's typed approval channel.
var pageApprovalOperations = map[string]*workerOperation{
	OperationApprovalsPending: {
		shape: requestShape{approvalRevision: true},
		run:   runPageApprovalOperation,
	},
	OperationApprovalDecide: {
		shape: requestShape{approvalDecision: true, confirmation: true},
		run:   runPageApprovalOperation,
	},
	OperationBrowserAdmissionPreview: {
		shape: requestShape{browserAdmission: true},
		run:   runPageApprovalOperation,
	},
	OperationBrowserAdmissionConfirm: {
		shape: requestShape{browserAdmission: true, confirmation: true},
		run:   runPageApprovalOperation,
	},
	OperationPresenceStatus: {
		run: runPageApprovalOperation,
	},
	OperationPresenceEnroll: {
		shape: requestShape{presenceConfirmation: true},
		run:   runPageApprovalOperation,
	},
	OperationPresenceAnswer: {
		shape: requestShape{presenceSession: true, presenceAnswer: true},
		run:   runPageApprovalOperation,
	},
	OperationPresenceCancel: {
		shape: requestShape{presenceSession: true},
		run:   runPageApprovalOperation,
	},
}

func runPageApprovalOperation(worker *Worker, ctx context.Context, request *Request, fields *requestFields, _ *workerStep) *Reply {
	if worker.args.PageApprovals == nil || worker.args.Ephemeral {
		return refusalReply(request.Id, CodeUnavailable)
	}
	channel, err := worker.args.PageApprovals()
	if err != nil {
		return pageApprovalRefusal(request.Id, err)
	}
	reply := &Reply{Id: request.Id, Ok: true}
	switch request.Operation {
	case OperationApprovalsPending:
		reply.Approvals, err = channel.Pending(ctx, request.ApprovalRevision)
	case OperationApprovalDecide:
		// a card that takes this device's presence answers its session's first ceremony
		reply.PresenceStep, err = channel.DecideWithPresence(ctx, sidecar.PageApprovalDecision{ApprovalId: *fields.approvalId,
			Decision: request.Decision, Confirmation: request.Confirmation, SafetyNumber: request.SafetyNumber, Selected: fields.selected,
			AccessHours: fields.accessHours})
	case OperationBrowserAdmissionPreview:
		reply.BrowserAdmission, err = channel.PreviewBrowserAdmission(ctx, *fields.targetSidecarId, *request.MemberDevice)
	case OperationBrowserAdmissionConfirm:
		reply.PresenceStep, err = channel.ConfirmBrowserAdmissionWithPresence(ctx, *fields.targetSidecarId, *request.MemberDevice,
			request.SafetyNumber, request.Confirmation)
	case OperationPresenceStatus:
		reply.Presence, err = channel.PresenceStatus(ctx)
	case OperationPresenceEnroll:
		reply.PresenceStep, err = channel.EnrollPresence(ctx, request.Confirmation)
	case OperationPresenceAnswer:
		if request.Pressed {
			reply.PresenceStep, err = channel.PressPresence(ctx, fields.presenceSessionId)
			break
		}
		reply.PresenceStep, err = channel.AnswerPresence(ctx, fields.presenceSessionId, sidecar.PagePresenceAnswer{
			CredentialId: request.CredentialId, PublicKeySpki: request.PublicKeySpki, ClientDataJson: request.ClientDataJson,
			AuthenticatorData: request.AuthenticatorData, Signature: request.Signature})
	case OperationPresenceCancel:
		err = channel.CancelPresence(ctx, fields.presenceSessionId)
	}
	if errors.Is(err, sidecar.ErrSidecarActPending) {
		reply.DecisionPending = true
	} else if err != nil {
		return pageApprovalRefusal(request.Id, err)
	}
	return reply
}

func pageApprovalRefusal(id string, err error) *Reply {
	var revokeError *sidecar.DeviceRevokeError
	switch {
	case errors.As(err, &revokeError) && revokeError.Code == sidecar.DeviceRevokeCodeLosesFiles:
		return refusalReply(id, CodeLosesFiles)
	case errors.Is(err, sidecar.ErrSidecarApprovalUnknown), errors.Is(err, sidecar.ErrPagePresenceSession):
		return refusalReply(id, CodeNotFound)
	case errors.Is(err, sidecar.ErrPagePresenceBusy):
		return refusalReply(id, CodePresenceBusy)
	case errors.Is(err, sidecar.ErrPagePresenceAnswer), errors.Is(err, sidecar.ErrApprovalOwnRequest), errors.Is(err, sidecar.ErrApprovalRetired):
		return refusalReply(id, CodeRefused)
	case errors.Is(err, sidecar.ErrSidecarApprovalDecision), errors.Is(err, sidecar.ErrBrowserAdmissionConfirmation), errors.Is(err, sidecar.ErrSidecarSignsOutChanged),
		errors.Is(err, sidecar.ErrApprovalSelected):
		return refusalReply(id, CodeInvalid)
	case errors.Is(err, sidecar.ErrSidecarApprovalNotEligible), errors.Is(err, sidecar.ErrSidecarApprovalAuthority),
		errors.Is(err, sidecar.ErrSidecarActPresence):
		return refusalReply(id, CodeRefused)
	case errors.Is(err, sidecar.ErrSidecarActNoAuthority), errors.Is(err, sidecar.ErrEvsNoConfig):
		return refusalReply(id, CodeUnavailable)
	default:
		return refusalReply(id, codeOf(err))
	}
}

// A directory's children (§11.7's name row), each name checked against its token by List.
func runList(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply {
	repo, err := worker.args.Repo(fields.repoId)
	if err != nil {
		return errorReply(err)
	}
	listing, err := repo.List(ctx, &sidecar.EvsReadArgs{RefName: fields.refName, Path: fields.path})
	if err != nil {
		return errorReply(err)
	}
	view := &ListingView{
		RepoId:      fields.repoId.String(),
		RefId:       listing.RefId.String(),
		Path:        nameViewOf([]byte(listing.Path)),
		HeadVersion: strconv.FormatUint(listing.HeadVersion, 10),
		Entries:     []*ListingEntryView{},
	}
	for _, entry := range listing.Entries {
		if err := step.step(ctx); err != nil {
			return errorReply(err)
		}
		if worker.settings.ListMaxEntryCount <= len(view.Entries) {
			view.Truncated = true
			break
		}
		view.Entries = append(view.Entries, &ListingEntryView{Name: nameViewOf(entry.Name), Kind: evsEntryKindName(entry.Kind)})
	}
	return &Reply{Ok: true, Listing: view}
}

// A file's content at its head or at an older version, verified against its signed statement (§11.9), and with
// history its versions.
func runReadView(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply {
	repo, err := worker.args.Repo(fields.repoId)
	if err != nil {
		return errorReply(err)
	}
	content := &workerContent{ctx: ctx, maxByteCount: worker.settings.ReadMaxByteCount, step: step}
	info, err := repo.ReadHead(ctx, &sidecar.EvsReadArgs{RefName: fields.refName, Path: fields.path, Version: fields.version}, content)
	if content.overflowed {
		return refusalReply("", CodeTooLarge)
	}
	if err != nil {
		return errorReply(err)
	}
	view := fileViewOf(fields.repoId, info, content.buffer.Bytes())
	if request.History {
		if err := step.step(ctx); err != nil {
			return errorReply(err)
		}
		history, err := repo.History(ctx, &sidecar.EvsReadArgs{RefName: fields.refName, Path: fields.path})
		if err != nil {
			return errorReply(err)
		}
		view.Versions = []*VersionView{}
		for _, version := range history.Versions {
			if err := step.step(ctx); err != nil {
				return errorReply(err)
			}
			view.Versions = append(view.Versions, versionViewOf(version))
		}
	}
	return &Reply{Ok: true, File: view}
}

// Where ReadHead writes a file's content: kept up to the bound, and a step between writes, so a long read yields.
type workerContent struct {
	ctx          context.Context
	maxByteCount int64
	step         *workerStep
	buffer       bytes.Buffer
	overflowed   bool
}

// Keeps p, or refuses once the content passes the bound, which ends the read.
func (self *workerContent) Write(p []byte) (int, error) {
	if self.maxByteCount < int64(self.buffer.Len())+int64(len(p)) {
		self.overflowed = true
		return 0, errWorkerTooLarge
	}
	self.buffer.Write(p)
	if err := self.step.step(self.ctx); err != nil {
		return len(p), err
	}
	return len(p), nil
}

// A record log's verified entries (RECORD.md section 5.5), a page at a time.
func runRecordView(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply {
	records, err := worker.args.Records()
	if err != nil {
		return errorReply(err)
	}
	if err := records.Sync(ctx, fields.logId); err != nil {
		return errorReply(err)
	}
	if err := step.step(ctx); err != nil {
		return errorReply(err)
	}
	entries := records.Entries(fields.logId)
	view := &RecordView{
		LogId:      fields.logId.String(),
		EntryCount: len(entries),
		Entries:    []*RecordEntryView{},
	}
	for i := fields.after; i < len(entries); i++ {
		if err := step.step(ctx); err != nil {
			return errorReply(err)
		}
		if worker.settings.RecordMaxEntryCount <= len(view.Entries) {
			view.Next = strconv.Itoa(i)
			break
		}
		view.Entries = append(view.Entries, recordEntryViewOf(entries[i]))
	}
	if worker.args.RecordReadable != nil && !worker.args.RecordReadable(fields.logId) {
		return refusalReply("", CodeRefused)
	}
	return &Reply{Ok: true, Record: view}
}

// Signs this Worker out (§18.8's sign-out, §5.6): Logout signs SidecarRevoke{removed} for its own sidecar_id, removes
// its client and wipes the network's state, and only then is the Worker done. A sign-out that cannot land wipes
// nothing and the Worker keeps serving, so the page may ask again with the same request, which posts the same
// statement. Nothing enrolled answers ok, since there is nothing to sign out, so a relayed sign_out repeated after a
// hand-over answers as the first did.
func runSignOut(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply {
	return worker.SignOut(ctx, worker.args.Sidecar.Logout)
}

// The same with the sign-out that the person chose where they said more than yes to it, as that this browser's storage
// goes too (the core's LogoutWith).
func (self *Worker) SignOut(ctx context.Context, logout func(ctx context.Context) error) *Reply {
	self.signOutLock.Lock()
	defer self.signOutLock.Unlock()
	if self.isSignedOut() {
		return refusalReply("", CodeSignedOut)
	}
	view := &SignOutView{}
	if identity := self.args.Sidecar.Identity(); identity != nil {
		view.SidecarId = identity.SidecarId.String()
	}
	if err := logout(ctx); err != nil && !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		return errorReply(err)
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.signedOut = true
	}()
	if self.args.SignedOut != nil {
		self.args.SignedOut()
	}
	return &Reply{Ok: true, SignOut: view}
}

func runEnroll(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply {
	if worker.args.Ephemeral || worker.args.Enroll == nil || worker.args.Admission == nil {
		return refusalReply("", CodeUnavailable)
	}
	if request.Code == "" {
		return refusalReply("", CodeInvalid)
	}
	// the mint and the binding sign: not before the browser's TLS group read X25519MLKEM768 (tls_group.go)
	if err := worker.waitTlsGroup(ctx); err != nil {
		return errorReply(err)
	}
	if err := worker.args.Enroll(ctx, request.Code); err != nil && !errors.Is(err, sidecar.ErrSidecarEnrolled) {
		return errorReply(err)
	}
	return runAdmissionStatus(worker, ctx, request, fields, step)
}

func runAdmissionStatus(worker *Worker, ctx context.Context, request *Request, fields *requestFields, step *workerStep) *Reply {
	if worker.args.Admission == nil {
		return refusalReply("", CodeUnavailable)
	}
	return &Reply{Ok: true, Admission: worker.args.Admission()}
}
