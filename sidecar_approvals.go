//go:build !ios_extension && !js

// SidecarApprovals (§18.5, D-SDK-9, D-SDK-30, R-SDK-12, I-4, I-8; SDK-M8-05): an app's decisions on what waits for its
// device and its revocation of another of its member's devices, each a thin mapping onto the core's calls on the local
// backend, or onto ur daemon's control methods on the remote one. The signing, the cascade and every rule of who may
// sign what are the core's (§5.6, §7.9, §16.6): nothing here decides a kind, an eligibility or whether an act needs
// presence, and every check the core makes stands behind each call.
//
//	pending   GetPending: every kind the core lists, each with the decisions this device may make on it now. The local
//	          backend reads the core's authority items (Sidecar.PendingApprovals: admissions, admission alarms, recovery
//	          windows, recovery_rebind, recovery_unseen and the cleanup, shown as admissions_near_cap with the list a
//	          revoke signs, which reading it shows here, PreviewCleanup), §16.8's requests (ApprovalApprover as §16.6's
//	          host table's local-mode app row, where the record is bound) and §16.11's access requests this device
//	          decides (DirectoryClient, in a team network). The remote backend reads approvals.list,
//	          approvals.cleanup_list and the daemon's app methods' approvals.app.requests, which list its requests as
//	          the table's remote-mode row: other sidecars' on channel device, the daemon's own with no decision
//	          (D-SDK-9); a daemon from before them lists the authority items alone. §5.8 has no method for access
//	          requests yet (RECORD-M6-23), so a remote-mode app lists none. A revocation proposal appears once the core
//	          lists it as an item (CORE-M6-04's open kind); until then the proposer hands its id to `ur approve`
//	decide    Decide: one decision per item, a person's act in the app's UI, never MCP (D-CORE-13), so it goes to the
//	          core, and over the daemon's Confirm methods, as confirmed. An item is read afresh and must still offer the
//	          decision; this Sidecar then refuses a second Decide of it, also while the first runs (§16.8's single
//	          use), since a request stays listed until its decision is read back. A failure that signed nothing frees
//	          the item for another try. Admissions and OwnerConfirms follow the safety number the item carries. A
//	          request runs MCP-M3-07's path: on the local backend this device's own by presence, its identity key's
//	          signature with the app's signer countersigning the decision's act beside it (D-MCP-43), another's by
//	          device; on the remote one approvals.app.request, device alone. Decide carries no uses: it approves a
//	          request as shown, for the uses the request names, which the item carries as Uses and its text renders
//	          (QD-1010, owner decision 574), a template's count as its agent asked it and 1 for any other action; a
//	          version-1 template's request names no count, so the core lists it with deny alone
//	request   an id alone doesn't say what the person was shown, so a request is decided with its item's
//	          RequestSha256, the hash of its stored bytes, which goes on to the core or the daemon and is compared
//	          once more right before the signature. Another request under the same id, or a call that names none, is
//	          refused with APPROVAL_CHANGED and the list is read again. The views in Go compare the whole item first
//	          (decideShown) and pass the hash on the same way. A daemon from before the hash lists its requests
//	          without one: such an item takes no decision here, and ur approve on that computer does
//	events    a calendar write's request (DESIGN-COMPUTE §23.9; MAILCAL-M13-06) carries its cards, one per event with
//	          its switch, every switch on (SidecarCalendarApprovalCards), the calendar's account as this device's own
//	          copy of the link names it, and why the device signs nothing where that link is gone or points elsewhere:
//	          DecideRequest approves the events the person left on, by their indexes, or with no list every event as
//	          shown; a selection naming none, on any other kind, or past the batch's events is refused, nothing signed
//	files     a message to support that names files carries them (sidecar_approval_files.go): Decide approves it only
//	          on the device that holds them, once each was in the item's text or read with ReadFile
//	devices   GetDevices, PreviewRevokeDevice and RevokeDevice wrap §5.4's calls (D-SDK-30): the plan a person reads,
//	          then RevokeDevice of that plan id, with the plan's key items the person left selected. Refusals carry
//	          §5.6's REVOKE_ codes, FAILED_PRECONDITION while locked or unenrolled, and UNAVAILABLE when nothing could
//	          be reached
//	unlock    what this computer's own agent asks, on a desktop (owner decisions 1151 and 1269): Approve asks the person
//	          for the computer's own unlock, in the system's prompt, and nothing asks before that press. The remote
//	          backend calls approvals.unlock on a session of its own, whose end takes the prompt away; a Mac app asks
//	          through its SidecarPersonUnlock (sidecar_approvals_unlock_mac.go). A refusal carries a SidecarUnlock*
//	          value. Deny is signed as any other, with no prompt. A shared link, a schedule and a repository, which last
//	          and can be taken back, go the same way as channel presence where the computer holds an approval key (1272,
//	          1277). What neither can approve is listed with UnlockRefusedId and deny alone
//	let in    approving an item that lets in a device takes the computer's unlock too, on a desktop (owner decision 1489),
//	          unless the log asks for the presence key: the same prompt, and the same SidecarUnlock* value in a refusal
//	presence  wherever the log covers an act, the app's SidecarPresenceSigner signs its countersigned bytes before any
//	          statement is signed (sidecar_presence.go): in process on the local backend, and on the remote one by §5.8's
//	          two calls, for RevokeDevice and for Decide of an authority item (approvals.decide.begin and .finish,
//	          CORE-M8-03), a first call that answers no bytes being an act the log does not cover or one the daemon's own
//	          prompt countersigns at the second (QD-897). A refusal, or no signer where the log covers the act, answers
//	          REVOKE_CANCELLED with nothing signed. A daemon from before the two calls takes Decide as the one confirmed
//	          approvals.decide, under its own presence prompt, so an act covered by a key only the app holds is not
//	          signed there; one that hosts several networks is not asked, since that call names none, and the person
//	          is told to update ur. A request's decision is no act the log covers: the local backend signs the app's own by
//	          presence, the signer countersigning the act of that one decision beside the identity key's signature, so
//	          a passkey never approves alone (§16.6, D-MCP-43), and the remote one signs none on presence (the decide
//	          row)
//	open      OpenDeviceAdmission lists a colleague's waiting device, which no event raises on an admin's own: the core
//	          reads that device's binding and answers an item with the safety number to compare (TM3)
//	listen    AddPendingListener hears GetPending's list again after each event of a kind that may change it, after
//	          each Decide, and every PendingRefreshInterval while a listener is added, for what no event announces
//
// The page Worker and the extension's hosts never reach these calls: they link no sdk, or answer REVOKE_NOT_CAPABLE
// on js (§18.4, §18.8). Each call answers once, on a Go thread, through its callback, or for the synchronous GetPending
// and GetDevices within ReadTimeout on the caller's, nil when nothing could be read, so an unknown never reads as none.
// A panic in the core reaches the callback as its error, never the app. Nothing here logs an item, a device or a plan,
// and no credential crosses (I-7, I-13). Safe for concurrent use.

package sdk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// What an app's approvals calls are held to.
type sidecarApprovalsSettings struct {
	// The bound of one call that answers through a callback: 2 min, a person's presence check and the act's posts
	// included.
	CallTimeout time.Duration
	// How much longer a call may take in which ur daemon asks the person to unlock the computer: 2 min, as long as it
	// lets its prompt stand.
	UnlockTimeout time.Duration
	// The bound of GetPending and GetDevices, which answer on the caller's thread: 10 s.
	ReadTimeout time.Duration
	// How often the pending list is read again while a listener is added, for a change no event announces, such as a
	// request filed in the approval log: 60 s. 0 reads it at events and decisions alone.
	PendingRefreshInterval time.Duration
	// How soon a listener's reader reads again after a list whose requests could not all be read: 2 s, doubling up to
	// PendingRefreshInterval while they stay unread. 0 waits for the next refresh.
	UnreadRetryInterval time.Duration
	// How many decided approval ids a SidecarApprovals remembers, to refuse a second Decide while the core may still
	// list the item: 1,024, the oldest forgotten first.
	DecidedMaxCount int
	// How often an open other-device reader samples its sign-in and enrolled actor for a permanent change, so its
	// invalidation reaches an idle review: 250 ms.
	OtherDeviceWatchInterval time.Duration
	// How often an open review of other devices asks the daemon that holds it whether it still stands.
	OtherDeviceRemoteWatchInterval time.Duration
}

// The defaults, a fresh value each call.
func defaultSidecarApprovalsSettings() *sidecarApprovalsSettings {
	return &sidecarApprovalsSettings{
		CallTimeout:              2 * time.Minute,
		UnlockTimeout:            2 * time.Minute,
		ReadTimeout:              10 * time.Second,
		PendingRefreshInterval:   60 * time.Second,
		UnreadRetryInterval:      2 * time.Second,
		DecidedMaxCount:          1024,
		OtherDeviceWatchInterval: 250 * time.Millisecond,
		// each is a call on the app's one session with the daemon
		OtherDeviceRemoteWatchInterval: 2 * time.Second,
	}
}

// One item that waits for this device's decision (§18.5's GetPending), each decided once with Decide. A field is set
// only for the kinds its comment names. json in the C ABI and js.
type SidecarApprovalItem struct {
	// An app delivery review's navigation target. The proof stays in this process.
	ReviewRunId *Id `json:"review_run_id,omitempty"`
	// What that review says and what waits on it, as fields, beside Text, which stays the whole of the request. Nil for
	// any other request, and where an older core sends the text alone.
	DeliveryReview *SidecarDeliveryReview `json:"delivery_review,omitempty"`
	delivery       *sidecarDeliveryCard
	// What Decide and DecideRequest take; nil for a request this device shows refused, which takes no decision.
	ApprovalId *Id `json:"approval_id,omitempty"`
	// request: the hash of the stored request this item shows, in hex, which DecideRequest takes back; empty for one shown
	// refused, and from a daemon that doesn't name it, whose requests take no decision here.
	RequestSha256 string `json:"request_sha256,omitempty"`
	// One of the SidecarApprovalKind values, or a kind a later core adds, which an app shows as it shows a kind it
	// does not know.
	Kind string `json:"kind"`
	// The device it is about: the admitted or alarmed device, a rebind's signer, a recovered device, a request's
	// requester.
	SidecarId *Id `json:"sidecar_id,omitempty"`
	// The member it is about.
	MemberId *Id `json:"member_id,omitempty"`
	// request: the run and the agent that ask, nil for one no agent asked, or from an older daemon.
	RunId   *Id `json:"run_id,omitempty"`
	AgentId *Id `json:"agent_id,omitempty"`
	// request: filed in a run that read content from outside, whose words may be another's (TS1).
	Tainted bool `json:"tainted,omitempty"`
	// request: the device that asked no longer waits for it, as after its run ended. Approving it does nothing, and is
	// answered APPROVAL_RETIRED; false from an older daemon, which doesn't say.
	Retired bool `json:"retired,omitempty"`
	// recovery_window, revocation_proposal and proposal: §7.9's 32-byte proposal_id.
	ProposalId []byte `json:"proposal_id,omitempty"`
	// The entry that opened it: where an alarm's revoke answer revokes from, which PreviewRevokeDevice previews as a
	// compromise from this sinceN.
	Position int64 `json:"position,omitempty"`
	// When it was raised, in unix milliseconds; 0 for none known.
	RaisedMillis int64 `json:"raised_millis,omitempty"`
	// admission and admission_alarm: the 60-digit safety number the person compares with the other device's, shown
	// as 12 groups of 5 in three lines of 4 groups (QD-039); empty where none is known.
	SafetyNumber string `json:"safety_number,omitempty"`
	// admission: how many admins have signed it, and how many it takes (§5.6); 0 for both where it takes one signature
	// or where this device's does not count, which Decisions say.
	SignatureCount   int32 `json:"signature_count,omitempty"`
	SignaturesNeeded int32 `json:"signatures_needed,omitempty"`
	// admission and admission_alarm: the device is a browser, by the mark that it signed itself and that approving gives
	// it. Before the yes an app says what the code served to it can do (SidecarApprovalNoteDoesAdmitBrowser).
	Browser bool `json:"browser,omitempty"`
	// admission of an invited person's first device: the invite this device made, whom approving also lets in; nil for
	// any other device, and where this one holds no invite that the device proved.
	Invite *SidecarApprovalInvite `json:"invite,omitempty"`
	// admission: why this device offers no approval of it, one of the SidecarAdmission reasons (sidecar_admission_reasons.go)
	// or one a later core adds; empty where Decisions alone say it.
	RefusalId string `json:"refusal_id,omitempty"`
	// what its revoke answer does to the device's app: a SidecarSignOutHint* value. Read for a page, not for a decision
	SignOutHintId string `json:"sign_out_hint_id,omitempty"`
	// recovery_unseen: this device refuses that recovery, which a veto was signed against, and follows the network no
	// further until the recovery is reversed, as revoking the recovered device as compromised does, which the screen says
	// beside that answer. False for a recovery that took effect here.
	RecoveryRefused bool `json:"recovery_refused,omitempty"`
	// recovery_window: who can stop it, "owner" for an Owner or another device of that person, "admin" for an Owner or an
	// admin, "" from an older core. Whether this device can is Decisions' deny.
	StopBy string `json:"stop_by,omitempty"`
	// recovery_window: it takes effect at the window's end with no other signature
	Alone bool `json:"alone,omitempty"`
	// recovery_window: denying here doesn't stop it, since a code of the same person's let this device in; it then takes
	// the admins' signatures too
	DenyAsksSignature bool `json:"deny_asks_signature,omitempty"`
	// recovery_window, and the admission that a recovery key began: when the device gets in at the earliest, in unix
	// milliseconds; 0 for none and from an older core
	ActivatesAfterMillis int64 `json:"activates_after_millis,omitempty"`
	// admission, admission_alarm and recovery_window: what the request says of the device, which no one has checked and no decision is
	// about: the name it gave itself, and whose device it is said to be, by their address or as this device's own
	// member. An app shows them as the request's own words, beside the number that the person compares. Each is empty
	// where nothing is known.
	ClaimedDeviceName  string `json:"claimed_device_name,omitempty"`
	ClaimedMemberEmail string `json:"claimed_member_email,omitempty"`
	ClaimedMemberMine  bool   `json:"claimed_member_mine,omitempty"`
	// request: the action's kind as record.proto names it, such as dns_set or mail_send.
	Action string `json:"action,omitempty"`
	// request: a multi-use template, each use's action matching its fields.
	Template bool `json:"template,omitempty"`
	// Offer the separate session choice. An ordinary approval sends just this message.
	MailSession bool `json:"mail_session,omitempty"`
	// request: how many distinct actions an approval covers, which Decide approves as shown and Text renders among the
	// daemon-built fields (QD-1010): a template's count as its agent asked it, 2 or more, and 1 for any other action;
	// 0 for a version-1 template, whose request names none and which lists with deny alone, and for a request shown
	// refused.
	Uses int64 `json:"uses,omitempty"`
	// request: how this device signs it, device, or presence or unlock for this sidecar's own request; empty where it
	// signs none.
	Channel string `json:"channel,omitempty"`
	// request of this computer's own agent: approving asks the person for the computer's own unlock or its approval key, or
	// for both, in the system's prompt, which shows Code too. Denying asks nothing.
	AsksUnlock bool `json:"asks_unlock,omitempty"`
	// with AsksUnlock: the approval key held on this computer is what approves it, not the unlock. UnlockRefusedId says why
	AsksKey bool   `json:"asks_key,omitempty"`
	Code    string `json:"code,omitempty"`
	// request of this computer's own agent: why its unlock can't approve it, a SidecarApprovalUnlockRefused* value, "" for
	// none, and what the network takes in its place: another of the member's devices, or an approval key on this one.
	UnlockRefusedId string `json:"unlock_refused_id,omitempty"`
	InsteadDevice   bool   `json:"instead_device,omitempty"`
	InsteadKey      bool   `json:"instead_key,omitempty"`
	// request: the action as the core built it, with the agent's own words under their untrusted heading (§16.6),
	// printable, for a person. Never a field to act on. proposal: what the act is, that it waits, for whom and until
	// when, or how it ended.
	Text string `json:"text,omitempty"`
	// request: what Text says in words of its own, each sentence by its id; nil for a request shown refused, and where an
	// older core sends the text alone.
	Page *SidecarApprovalPage `json:"page,omitempty"`
	// proposal: waiting, effective, lapsed, vetoed, refused, or closed where this device was away and cannot tell.
	Outcome string `json:"outcome,omitempty"`
	// proposal: when it lapses without the signatures it takes, in unix milliseconds.
	ExpiresMillis int64 `json:"expires_millis,omitempty"`
	// request: why this device shows it refused and takes no approval of it; empty for none.
	Refused string `json:"refused,omitempty"`
	// request: this device's person answered it, and the answer has not gone out yet: the app says so beside the item,
	// which takes no other decision and leaves the list once the answer went.
	AnswerUnsent bool `json:"answer_unsent,omitempty"`
	// access_request: the request, its reason in its untrusted text.
	AccessRequest *SidecarAccessRequest `json:"access_request,omitempty"`
	// request: a teammate's for one of the person's sessions, nil for every other.
	Agent *SidecarApprovalAgent `json:"agent,omitempty"`
	// admissions_near_cap: the list a revoke signs, as this device showed it.
	Cleanup *SidecarCleanupList `json:"cleanup,omitempty"`
	// request, a calendar write: one card per event with its switch, which DecideRequest approves by index (§23.9).
	Calendar *SidecarCalendarApprovalCards `json:"calendar,omitempty"`
	// request, a message to support that names files: each file, and why this device takes no approval of them
	// (sidecar_approval_files.go).
	Files *SidecarApprovalFiles `json:"files,omitempty"`
	// What this device may answer: approve, deny, revoke.
	Decisions *StringList `json:"decisions"`

	// where the backend found it, which Decide dispatches by; never crosses
	source sidecarApprovalSource
	// an admission's: which browsers approving it signs out, nil for none and where only a decision is made
	signsOut *sidecar.SidecarSignsOut
	// an access request that is decided: when the access ends, 0 for as it was asked
	accessUntilMillis int64
	// with AsksUnlock, what was shown, which the approval names; never crosses
	review string
	// the files Decide found shown, for the backend's approval alone
	filesShown []string
	// what the decision's own answer says beyond that it was made: a cleanup's revoke of Workers whose revocation waits
	// for others, in words
	decidedText string
}

// What approving an invited person's first device also does, as this device kept its own invite: never the server's word.
type SidecarApprovalInvite struct {
	InviteId *Id `json:"invite_id"`
	// The address as the inviting person typed it.
	Email string `json:"email"`
	// The role the invite names, and the one approving gives, which differ for an admin role: that is given afterwards.
	Role         string `json:"role"`
	AdmitRole    string `json:"admit_role"`
	MadeMillis   int64  `json:"made_millis"`
	ExpireMillis int64  `json:"expire_millis"`
	// The person is in the network already: approving lets the device in and changes no role.
	MemberStands bool `json:"member_stands,omitempty"`
}

// Where an item comes from, inside a backend.
type sidecarApprovalSource int

const (
	// the core's authority items (Sidecar.PendingApprovals), the cleanup among them
	sidecarApprovalSourceAuthority sidecarApprovalSource = iota + 1
	// §16.8's requests (ApprovalApprover)
	sidecarApprovalSourceRequest
	// §16.11's access requests (DirectoryClient)
	sidecarApprovalSourceAccess
)

// Items, in the order GetPending lists them: the core's authority items, then requests, then access requests.
type SidecarApprovalList struct {
	exportedList[*SidecarApprovalItem]
	// see sidecarApprovalsPending
	requestsErr error
}

// What pending answered.
type sidecarApprovalsPending struct {
	items []*SidecarApprovalItem
	// the sources that could not be read in time, whose items are left out; an error in place of the whole is for an
	// answer with nothing in it at all
	unread []sidecarApprovalSource
	// why the agents' requests couldn't be read, nil where they were or where this Sidecar has none to read. The items
	// are the rest then, or those of the last whole read, so none of them is not "nothing waits".
	requestsErr error
}

// An empty list.
func NewSidecarApprovalList() *SidecarApprovalList {
	return &SidecarApprovalList{
		exportedList: *newExportedList[*SidecarApprovalItem](),
	}
}

// App-implemented: called on a Go thread with what GetPending answers whenever it may have changed, an item raised or
// decided, here or on another device. Calls come one at a time.
type SidecarApprovalListener interface {
	ApprovalsChanged(pending *SidecarApprovalList)
}

// One page Worker on an admin's cleanup list (§7.10's cleanup row). json in the C ABI and js.
type SidecarCleanupWorker struct {
	SidecarId *Id `json:"sidecar_id"`
	// Its member.
	MemberId *Id `json:"member_id"`
	// The entry its admission took effect at, and that entry's time in unix milliseconds, 0 for none known.
	AdmittedPosition int64 `json:"admitted_position,omitempty"`
	AdmittedMillis   int64 `json:"admitted_millis,omitempty"`
	// Its leaf's last change this device shows, in unix milliseconds; 0 for none seen.
	LastChangeMillis int64 `json:"last_change_millis,omitempty"`
	// The counted signatures its revocation needs: 1, or k for an AdminSet member's Worker, whose revocation goes as a
	// proposal other AdminSet devices cosign.
	Signatures int32 `json:"signatures"`
}

// Workers, by member and then oldest admission first.
type SidecarCleanupWorkerList struct {
	exportedList[*SidecarCleanupWorker]
}

// An empty list.
func NewSidecarCleanupWorkerList() *SidecarCleanupWorkerList {
	return &SidecarCleanupWorkerList{
		exportedList: *newExportedList[*SidecarCleanupWorker](),
	}
}

// §7.10's cleanup list as a revoke answer signs it, the one this device showed. json in the C ABI and js.
type SidecarCleanupList struct {
	// What config_admissions counts now, and the cap: 0 for a tier that does not include admissions, -1 for none.
	AdmissionCount int32 `json:"admission_count"`
	AdmissionCap   int32 `json:"admission_cap"`
	// Each member's page Workers but its newest.
	Workers *SidecarCleanupWorkerList `json:"workers"`
	// The revoke runs SignWithPresence.
	Presence bool `json:"presence,omitempty"`
}

// The item's decisions as a bound list.
func newSidecarDecisionList(decisions []string) *StringList {
	list := NewStringList()
	list.addAll(decisions...)
	return list
}

// What SidecarApprovals asks of its backend: the core (sidecarApprovalsCoreBackend), ur daemon's control methods
// (sidecarApprovalsRemoteBackend), or a test's.
type sidecarApprovalsBackend interface {
	// Whose items a read answers now, where a pairing or a login of the daemon's may change it; else zero.
	reader() sidecarApprovalsReader
	// The items waiting for this device's decision. preview shows each cleanup's list as well, which this device then
	// keeps as the one a revoke signs; Decide's own read never does, so it signs what the person was shown.
	pending(ctx context.Context, preview bool) (*sidecarApprovalsPending, error)
	// Decides item, which pending answered: the result's Value, empty for none. selected, nil for none, is a calendar
	// write's events left on, which only an approval of one carries.
	decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error)
	devices(ctx context.Context) ([]*SidecarDevice, error)
	// The name the network shows for the device once it is named, empty for a name taken back.
	nameDevice(ctx context.Context, sidecarId sidecar.Id, name string) (string, error)
	// The plan, or a refusal in it.
	previewRevoke(ctx context.Context, sidecarId sidecar.Id, reason string, lostAt time.Time, sinceN uint64) (*SidecarRevokePlan, error)
	// The plan of an alarm's revoke answer, or a refusal in it.
	previewAlarm(ctx context.Context, approvalId sidecar.Id) (*SidecarRevokePlan, error)
	// When the device of the plan last changed the notes and the settings that count now, nil where the person has
	// nothing to keep.
	revokeKeep(ctx context.Context, planId sidecar.Id) (*sidecarRevokeKeep, error)
	revoke(ctx context.Context, planId sidecar.Id, choice *sidecarRevokeChoice, signer SidecarPresenceSigner) (*sidecarRevokeOutcome, error)
	// The id of the admission item of a device that waits, which pending lists from then on.
	openAdmission(ctx context.Context, sidecarId sidecar.Id, memberId sidecar.Id) (sidecar.Id, error)
}

// What a backend knows of the devices of the person's own that wait to be let in, those of nobody else.
type sidecarApprovalsWaitingBackend interface {
	waitingDevices(ctx context.Context) ([]*sidecar.SidecarWaitingDevice, error)
}

// The approvals of one Sidecar. Safe for concurrent use.
type SidecarApprovals struct {
	ctx      context.Context
	cancel   context.CancelFunc
	backend  sidecarApprovalsBackend
	settings *sidecarApprovalsSettings
	signer   SidecarPresenceSigner

	listeners *connect.CallbackList[SidecarApprovalListener]
	// wakes the listeners' reader; never blocks a sender
	wake chan struct{}

	stateLock sync.Mutex
	// the ids this Sidecar is deciding, and those it decided, oldest first
	deciding map[sidecar.Id]bool
	decided  []sidecar.Id
	// the files that ReadFile read and the app drew, by item, the items oldest first (sidecar_approval_files.go)
	filesSeen      map[sidecar.Id]*sidecarApprovalFilesSeen
	filesSeenOrder []sidecar.Id
	// each source's items as its last whole read listed them, which stand in a list while the source can't be read, whose
	// they are, and whether the last list was such a one
	lastRead   map[sidecarApprovalSource][]*SidecarApprovalItem
	lastReader sidecarApprovalsReader
	unread     bool
	// whether the listeners' reader runs, and what stops the Sidecar's events from waking it
	watching     bool
	removeEvents func()
}

// Whose requests a read lists: the network a daemon's app follows, and this device's identity there. Empty for what is not
// known now, as before the daemon's first status or while a new pairing enrolls.
type sidecarApprovalsReader struct {
	network   string
	sidecarId string
}

// Whether next is known to be another than self, so that nothing read for self is next's to see.
func (self sidecarApprovalsReader) movedTo(next sidecarApprovalsReader) bool {
	return next.network != "" && next.network != self.network || next.sidecarId != "" && self.sidecarId != "" && next.sidecarId != self.sidecarId
}

// Self as next names it, with what next doesn't know kept where both are of one network.
func (self sidecarApprovalsReader) with(next sidecarApprovalsReader) sidecarApprovalsReader {
	if next.network == "" {
		next.network = self.network
	}
	if next.sidecarId == "" && next.network == self.network {
		next.sidecarId = self.sidecarId
	}
	return next
}

// Whose approvals the daemon lists for this app: the network the pairing bound, or the one it follows before any, as when
// ur paired the daemon, and its device there.
func (self *sidecarRemoteBackend) approvalsReader() sidecarApprovalsReader {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	reader := sidecarApprovalsReader{}
	if networkId := self.followedWithLock(); networkId != nil {
		reader.network = networkId.String()
	}
	if self.status.sidecarId != nil {
		reader.sidecarId = self.status.sidecarId.String()
	}
	return reader
}

// SidecarApprovals on backend until ctx ends or close.
func newSidecarApprovals(ctx context.Context, backend sidecarApprovalsBackend, settings *sidecarApprovalsSettings, signer SidecarPresenceSigner) *SidecarApprovals {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &SidecarApprovals{
		ctx:       cancelCtx,
		cancel:    cancel,
		backend:   backend,
		settings:  settings,
		signer:    signer,
		listeners: connect.NewCallbackList[SidecarApprovalListener](),
		wake:      make(chan struct{}, 1),
		deciding:  map[sidecar.Id]bool{},
		lastRead:  map[sidecarApprovalSource][]*SidecarApprovalItem{},
	}
}

// Ends every call in flight, which answers UNAVAILABLE, and the listeners' reader. Safe to call again.
func (self *SidecarApprovals) close() {
	self.cancel()
	self.stateLock.Lock()
	removeEvents := self.removeEvents
	self.removeEvents = nil
	self.stateLock.Unlock()
	if removeEvents != nil {
		removeEvents()
	}
}

// This Sidecar's approvals (§18.5), on either backend; nil once the Sidecar closed.
func (self *Sidecar) GetApprovals() *SidecarApprovals {
	approvals, err := traceWithReturn(func() *SidecarApprovals {
		local, remote := self.backends()
		existing, settings, backend, closed := func() (*SidecarApprovals, *sidecarApprovalsSettings, sidecarApprovalsBackend, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.approvals, self.approvalsSettings, self.approvalsBackend, self.closed
		}()
		if closed {
			return nil
		}
		if existing != nil {
			return existing
		}
		if settings == nil {
			settings = defaultSidecarApprovalsSettings()
		}
		if backend == nil {
			switch {
			case local != nil:
				backend = &sidecarApprovalsCoreBackend{local: local, deviceNames: self.deviceNames, unlocker: self.approvalUnlocker}
			case remote != nil:
				backend = &sidecarApprovalsRemoteBackend{remote: remote, member: self.signedInMember, deviceNames: self.deviceNames}
			default:
				return nil
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil
		}
		if self.approvals == nil {
			approvals := newSidecarApprovals(self.ctx, backend, settings, self.presenceSigner)
			// the events that may change what waits wake its listeners
			approvals.removeEvents = self.events.addListener(&sidecarApprovalsEventListener{approvals: approvals})
			self.approvals = approvals
		}
		return self.approvals
	})
	if err != nil {
		return nil
	}
	return approvals
}

// The Sidecar's events, as the approvals hear them.
type sidecarApprovalsEventListener struct {
	approvals *SidecarApprovals
}

// See SidecarEventListener: an event of a kind that may change what waits wakes the listeners' reader.
func (self *sidecarApprovalsEventListener) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && slices.Contains(sidecarApprovalEventKinds, event.Kind) {
		self.approvals.wakeListeners()
	}
}

// The call's context ended or the approvals closed.
func (self *SidecarApprovals) callErr() error {
	if self.ctx.Err() != nil {
		return errSidecarApprovalsUnavailable
	}
	return nil
}

// Runs call on a goroutine of its own within CallTimeout and answers callback once with what it answers, or with
// call's panic as the error.
func sidecarApprovalsAnswer[T any](self *SidecarApprovals, call func(ctx context.Context) T, callback connect.ApiCallback[T]) {
	sidecarApprovalsAnswerWithin(self, self.settings.CallTimeout, call, callback)
}

// sidecarApprovalsAnswer within timeout, for a call in which the person is asked something on the way.
func sidecarApprovalsAnswerWithin[T any](self *SidecarApprovals, timeout time.Duration, call func(ctx context.Context) T, callback connect.ApiCallback[T]) {
	go func() {
		result, err := traceWithReturnError(func() (T, error) {
			ctx, cancel := sidecar.WithRequestTimeout(self.ctx, nil, timeout)
			defer cancel()
			return call(ctx), nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}

// The items that wait for this device's decision now (the file's pending row), each with the decisions this device may
// make on it, read within ReadTimeout on the caller's thread. Nil when they could not be read, so an answer that is not
// known never reads as none; where only some of them could not, GetPendingUnread says so.
func (self *SidecarApprovals) GetPending() *SidecarApprovalList {
	list, err := traceWithReturn(func() *SidecarApprovalList {
		return self.readPending()
	})
	if err != nil {
		return nil
	}
	return list
}

// GetPending's read: the backend's items with their cleanup lists shown, nil when they could not be read.
func (self *SidecarApprovals) readPending() *SidecarApprovalList {
	if self.callErr() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.ReadTimeout)
	defer cancel()
	pending, _, err := self.readItems(ctx)
	if err != nil {
		return nil
	}
	self.bindDeliveries(pending.items)
	list := NewSidecarApprovalList()
	list.requestsErr = pending.requestsErr
	for _, item := range pending.items {
		list.Add(item)
	}
	return list
}

// Whether the list GetPending answered last, or a listener heard last, may lack requests: they could not be read in
// time, as while a device catches up with a record that hundreds of runs write to. The list then holds the requests of
// the last whole read, which Decide checks again. The app says that it is still reading, never that nothing waits; the
// next read goes on where this one stopped.
func (self *SidecarApprovals) GetPendingUnread() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.unread
}

// One read for a list: the backend's items, and for each source it could not read those of its last whole read that
// this Sidecar has not decided since. An app paired with another network meanwhile, or as another device, lists nothing
// of the one before, and a read that the pairing cut in two, whose items may be of either, is made again. Answers whose
// items they are as well, since a pairing may come as they are handed on.
func (self *SidecarApprovals) readItems(ctx context.Context) (*sidecarApprovalsPending, sidecarApprovalsReader, error) {
	reader := self.backend.reader()
	pending, err := self.backend.pending(ctx, true)
	now := self.backend.reader()
	if err == nil && reader.movedTo(now) {
		reader = now
		pending, err = self.backend.pending(ctx, true)
		if now = self.backend.reader(); err == nil && reader.movedTo(now) {
			err = errSidecarApprovalsUnavailable
		}
	}
	if err != nil {
		return nil, reader, err
	}
	// a device whose identity became known as it read
	reader = reader.with(now)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.lastReader.movedTo(reader) {
		clear(self.lastRead)
	}
	self.lastReader = self.lastReader.with(reader)
	self.unread = 0 < len(pending.unread)
	read := map[sidecarApprovalSource][]*SidecarApprovalItem{}
	for _, item := range pending.items {
		// a delivery's card is bound to the read it came with
		if item.Action != sidecarDeliveryReview {
			copied := *item
			read[item.source] = append(read[item.source], &copied)
		}
	}
	for _, source := range []sidecarApprovalSource{sidecarApprovalSourceRequest, sidecarApprovalSourceAccess} {
		if !slices.Contains(pending.unread, source) {
			self.lastRead[source] = read[source]
			continue
		}
		for _, item := range self.lastRead[source] {
			if item.ApprovalId == nil || !slices.Contains(self.decided, sidecar.Id(item.ApprovalId.id)) {
				copied := *item
				pending.items = append(pending.items, &copied)
			}
		}
	}
	for _, item := range pending.items {
		self.markFilesWithLock(item)
	}
	// the list's order: the authority items, then requests, then access requests
	slices.SortStableFunc(pending.items, func(a *SidecarApprovalItem, b *SidecarApprovalItem) int { return int(a.source) - int(b.source) })
	return pending, reader, nil
}

// Calls listener with GetPending's list whenever it may have changed (the file's listen row), on a Go thread, until
// the answer closes. Nothing is read while no listener is added.
func (self *SidecarApprovals) AddPendingListener(listener SidecarApprovalListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil || self.callErr() != nil {
			return newSub(func() {})
		}
		listenerId := self.listeners.Add(listener)
		start := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.watching {
				return false
			}
			self.watching = true
			return true
		}()
		if start {
			go self.watchPending()
		}
		// the new listener hears where things stand
		self.wakeListeners()
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				self.listeners.Remove(listenerId)
			})
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Wakes the listeners' reader without waiting.
func (self *SidecarApprovals) wakeListeners() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// The listeners' reader: at each wake, every PendingRefreshInterval, and UnreadRetryInterval after a list that lacked
// requests, the pending list read once and handed to each listener added then, each call under trace, until the approvals
// close. A list that can't be read leaves the listeners the one they have, unless that one is of another network.
func (self *SidecarApprovals) watchPending() {
	var refresh <-chan time.Time
	if 0 < self.settings.PendingRefreshInterval {
		ticker := time.NewTicker(self.settings.PendingRefreshInterval)
		defer ticker.Stop()
		refresh = ticker.C
	}
	var unreadRetry <-chan time.Time
	unreadWait := time.Duration(0)
	// whether a list was handed out, and whose the last one was
	heard, heardReader := false, sidecarApprovalsReader{}
	for {
		readCtx := self.ctx
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-refresh:
			// nobody asked just now (sidecar.WithoutHolderWait)
			readCtx = sidecar.WithoutHolderWait(self.ctx)
		case <-unreadRetry:
			// nor by this clock, which follows a read that lacked a source
			readCtx = sidecar.WithoutHolderWait(self.ctx)
		}
		listeners := self.listeners.Get()
		if len(listeners) == 0 {
			continue
		}
		pending, reader := func() (*sidecarApprovalsPending, sidecarApprovalsReader) {
			ctx, cancel := context.WithTimeout(sidecarQuiet(readCtx), self.settings.ReadTimeout)
			defer cancel()
			pending, reader, err := self.readItems(ctx)
			if err != nil {
				return nil, self.backend.reader()
			}
			return pending, reader
		}()
		if pending == nil && heard && heardReader.movedTo(reader) {
			// nothing is known of this network yet, and what the listeners show is not its own
			pending = &sidecarApprovalsPending{items: []*SidecarApprovalItem{}, requestsErr: errSidecarApprovalsUnread}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.unread = true
			}()
		}
		unreadRetry = nil
		if self.GetPendingUnread() && 0 < self.settings.UnreadRetryInterval {
			unreadWait = max(self.settings.UnreadRetryInterval, min(2*unreadWait, self.settings.PendingRefreshInterval))
			unreadRetry = time.After(unreadWait)
		} else {
			unreadWait = 0
		}
		if pending == nil {
			// nothing could be read: the listeners keep the list they have
			continue
		}
		heard, heardReader = true, heardReader.with(reader)
		for _, listener := range listeners {
			if self.ctx.Err() != nil {
				return
			}
			// each listener its own list, so one that edits it changes nothing another sees
			list := NewSidecarApprovalList()
			list.requestsErr = pending.requestsErr
			for _, item := range pending.items {
				copied := *item
				list.Add(&copied)
			}
			// The native item belongs only to this listener. Apply the
			// same duplicate and original-object checks as GetPending.
			self.bindDeliveries(list.getAll())
			trace(func() {
				listener.ApprovalsChanged(list)
			})
		}
	}
}

// Takes id for one Decide: false when this Sidecar decided it or is deciding it.
func (self *SidecarApprovals) claim(id sidecar.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.deciding[id] || slices.Contains(self.decided, id) {
		return false
	}
	self.deciding[id] = true
	return true
}

// Ends id's Decide: decided keeps it from another, the oldest decided id going past DecidedMaxCount; else another may
// try again.
func (self *SidecarApprovals) release(id sidecar.Id, decided bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.deciding, id)
	if !decided {
		return
	}
	self.decided = append(self.decided, id)
	if overflow := len(self.decided) - max(self.settings.DecidedMaxCount, 1); 0 < overflow {
		self.decided = slices.Delete(self.decided, 0, overflow)
	}
}

// Decides one item that is no request: decision is approve, deny or revoke, one the item offers this device (the file's
// decide row). A person's act in the app's UI. The result is Ok once the decision is made, its statements signed and
// kept even where a post's answer was lost, which then goes again on its own; a refusal carries one of the SidecarCode
// values. Where a revoke waits for other Owners or Admins, Value is authority_pending:<proposal_id>, a cleanup's several
// ids with commas between them, and Message says what was done, what waits and until when. A request takes DecideRequest,
// which names what the person was shown, and is refused here (APPROVAL_CHANGED).
func (self *SidecarApprovals) Decide(approvalId *Id, decision string, callback SidecarResultCallback) {
	self.decide(approvalId, decision, nil, nil, callback)
}

// Decides one request the person was shown, by its id and its item's RequestSha256 (the file's request row): decision is
// approve or deny, and events a calendar write's cards left on, by their indexes (the file's events row), nil for the
// whole request as shown. For MailSession only, show Send with [0] and Send only this one with nil.
// Call only after the person chooses in the app. Another request waiting under the id, or no
// RequestSha256, is refused with APPROVAL_CHANGED; an empty list, a list on any other kind or a denial, or an
// index past the cards, with INVALID_ARGUMENT. Nothing is signed then, and GetPending has the request as it is now.
func (self *SidecarApprovals) DecideRequest(approvalId *Id, requestSha256 string, decision string, events *Int64List, callback SidecarResultCallback) {
	trace(func() {
		timeout := self.settings.CallTimeout
		if decision == SidecarDecisionApprove {
			timeout = self.approveTimeout()
		}
		sidecarApprovalsAnswerWithin(self, timeout, func(ctx context.Context) *SidecarResult {
			decided, err := self.decideRequestWithCtx(ctx, approvalId, requestSha256, decision, events)
			return decided.resultIn(ctx, err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

func (self *SidecarApprovals) decideRequestWithCtx(ctx context.Context, approvalId *Id, requestSha256 string, decision string, events *Int64List) (sidecarApprovalDecided, error) {
	if approvalId == nil {
		return sidecarApprovalDecided{}, cmp.Or(self.callErr(), errSidecarApprovalsArgument)
	}
	var selected []uint32
	if events != nil {
		if events.Len() == 0 {
			return sidecarApprovalDecided{}, errSidecarApprovalEvents
		}
		for _, index := range events.getAll() {
			if index < 0 || math.MaxUint32 < index {
				return sidecarApprovalDecided{}, errSidecarApprovalEvents
			}
			selected = append(selected, uint32(index))
		}
	}
	return self.decideItem(ctx, sidecar.Id(approvalId.id), decision, selected, nil, func(item *SidecarApprovalItem) error {
		if item.source != sidecarApprovalSourceRequest {
			return errSidecarApprovalUnknown
		}
		if requestSha256 == "" || item.RequestSha256 != requestSha256 {
			return sidecar.ErrApprovalNotShown
		}
		return nil
	})
}

// Decide and DecideDelivery: selected nil for none, shown the review the person read, nil for any other item.
func (self *SidecarApprovals) decide(approvalId *Id, decision string, selected []uint32, shown *sidecarDeliveryCard, callback SidecarResultCallback) {
	trace(func() {
		sidecarApprovalsAnswerWithin(self, self.decideTimeout(decision), func(ctx context.Context) *SidecarResult {
			decided, err := self.decideWithCtx(ctx, approvalId, decision, selected, shown)
			return decided.resultIn(ctx, err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// Opens the admission of a device the network lists and no admission names, as sidecarId, whose it is said to be, so an
// admin sees a colleague's waiting device (DESIGN-UI.md TM3; owner decision 110). The core reads the device's own
// binding and refuses one that names another member, or whose admission this device's signature would not count for.
// Signs nothing. The result's Value is the item's approval id, which GetPending lists from then on with its safety
// number.
func (self *SidecarApprovals) OpenDeviceAdmission(sidecarId *Id, memberId *Id, callback SidecarResultCallback) {
	trace(func() {
		if sidecarId == nil || memberId == nil {
			sidecarApprovalsAnswer(self, func(ctx context.Context) *SidecarResult {
				return sidecarApprovalsResultOf("", errSidecarApprovalsArgument)
			}, connect.ApiCallback[*SidecarResult](callback))
			return
		}
		device, member := sidecar.Id(sidecarId.id), sidecar.Id(memberId.id)
		sidecarApprovalsAnswer(self, func(ctx context.Context) *SidecarResult {
			approvalId, err := self.openAdmission(ctx, device, member)
			if err != nil {
				return sidecarApprovalsResultIn(ctx, "", err)
			}
			return sidecarApprovalsResultOf(approvalId.String(), nil)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// OpenDeviceAdmission's call, which wakes the listeners once the item is there.
func (self *SidecarApprovals) openAdmission(ctx context.Context, sidecarId sidecar.Id, memberId sidecar.Id) (sidecar.Id, error) {
	if err := self.callErr(); err != nil {
		return sidecar.Id{}, err
	}
	approvalId, err := self.backend.openAdmission(ctx, sidecarId, memberId)
	if err == nil {
		self.wakeListeners()
	}
	return approvalId, err
}

func (self *SidecarApprovals) decideWithCtx(ctx context.Context, approvalId *Id, decision string, selected []uint32, shown *sidecarDeliveryCard) (sidecarApprovalDecided, error) {
	if approvalId == nil {
		return sidecarApprovalDecided{}, cmp.Or(self.callErr(), errSidecarApprovalsArgument)
	}
	return self.decideItem(ctx, sidecar.Id(approvalId.id), decision, selected, shown, func(item *SidecarApprovalItem) error {
		if shown == nil && item.source == sidecarApprovalSourceRequest {
			// an id says nothing about what the person was shown
			return sidecar.ErrApprovalNotShown
		}
		return nil
	})
}

// Keeps a decision's words, and answers its result's Value: authority_pending:<proposal_id>, further ids after commas,
// for the statements that wait for others.
func (self *SidecarApprovalItem) decidedWaits(proposalIds []string, text string) string {
	self.decidedText = text
	if len(proposalIds) == 0 {
		return ""
	}
	return sidecarAuthorityPendingPrefix + strings.Join(proposalIds, ",")
}

// This member's admitted devices, this one first (§5.4's Devices), read within ReadTimeout on the caller's thread. Nil
// when they could not be read: locked, unenrolled, no verified state yet, or no daemon answering.
func (self *SidecarApprovals) GetDevices() *SidecarDeviceList {
	list, err := traceWithReturn(func() *SidecarDeviceList {
		if self.callErr() != nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.ReadTimeout)
		defer cancel()
		devices, err := self.backend.devices(ctx)
		if err != nil {
			return nil
		}
		list := NewSidecarDeviceList()
		for _, device := range devices {
			list.Add(device)
		}
		return list
	})
	if err != nil {
		return nil
	}
	return list
}

// Names one of the network's devices for everyone who reads its config, or takes its name back with an empty one
// (§7.7): the person's confirmed act on an Owner's or Admin's device, answered once the config that holds it is
// published. The device's private name comes from it. The result's Value is the name the network shows, which has a
// suffix where a device admitted earlier has the same. INVALID_ARGUMENT for a name that is no label a device may have
// and for a device the network does not hold. No server is sent a name.
func (self *SidecarApprovals) NameDevice(sidecarId *Id, name string, callback SidecarResultCallback) {
	trace(func() {
		var id sidecar.Id
		named := sidecarId != nil
		if named {
			id = sidecar.Id(sidecarId.id)
		}
		sidecarApprovalsAnswer(self, func(ctx context.Context) *SidecarResult {
			if err := self.callErr(); err != nil {
				return sidecarApprovalsResultOf("", err)
			}
			if !named {
				return sidecarApprovalsResultOf("", errSidecarApprovalsArgument)
			}
			return sidecarApprovalsResultOf(self.backend.nameDevice(ctx, id, name))
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// §5.6's plan of revoking sidecarId, another of this member's devices: reason lost or compromise; for compromise,
// lostAtMillis the loss time the person gave, whose first entry at or after it is the proposed since_n, and sinceN a
// position the person moved it to, 0 for the proposed one; lost ignores both. Signs nothing. A refusal answers a plan
// whose Code names it.
func (self *SidecarApprovals) PreviewRevokeDevice(sidecarId *Id, reason string, lostAtMillis int64, sinceN int64, callback SidecarRevokePlanCallback) {
	trace(func() {
		var id sidecar.Id
		named := sidecarId != nil
		if named {
			id = sidecar.Id(sidecarId.id)
		}
		sidecarApprovalsAnswer(self, func(ctx context.Context) *SidecarRevokePlan {
			if !named {
				return sidecarRevokeRefusalOf(cmp.Or(self.callErr(), errSidecarApprovalsArgument))
			}
			return self.previewRevoke(ctx, id, reason, lostAtMillis, sinceN)
		}, connect.ApiCallback[*SidecarRevokePlan](callback))
	})
}

// See PreviewRevokeDevice.
func (self *SidecarApprovals) previewRevoke(ctx context.Context, id sidecar.Id, reason string, lostAtMillis int64, sinceN int64) *SidecarRevokePlan {
	if err := self.callErr(); err != nil {
		return sidecarRevokeRefusalOf(err)
	}
	if sinceN < 0 || lostAtMillis < 0 || (reason != SidecarRevokeLost && reason != SidecarRevokeCompromise) {
		return sidecarRevokeRefusalOf(errSidecarApprovalsArgument)
	}
	lostAt := time.Time{}
	if lostAtMillis != 0 {
		lostAt = time.UnixMilli(lostAtMillis)
	}
	plan, err := self.backend.previewRevoke(ctx, id, reason, lostAt, uint64(sinceN))
	if err != nil {
		return sidecarRevokeRefusalOf(err)
	}
	return plan
}

// The plan of an alarm's revoke answer (PreviewApprovalRevoke), a refusal in it.
func (self *SidecarApprovals) previewAlarm(ctx context.Context, approvalId sidecar.Id) *SidecarRevokePlan {
	if err := self.callErr(); err != nil {
		return sidecarRevokeRefusalOf(err)
	}
	plan, err := self.backend.previewAlarm(ctx, approvalId)
	if err != nil {
		return sidecarRevokeRefusalOf(err)
	}
	return plan
}

// Signs the plan planId names, which PreviewRevokeDevice answered and the person confirmed after the plan's copy
// (D-SDK-30): SignWithPresence over the act's bytes where the plan's Presence is set, then §5.6's statements, each with
// its countersignature. revokeKeys are the plan's key items the person left selected. The result names the
// SidecarRevoke's entry, its position in decimal, or authority_pending:<proposal_id> while other AdminSet devices'
// cosigns are due; Ok with no Value is a revocation signed whose post goes again. Refusals carry §5.6's REVOKE_ codes:
// REVOKE_LOSES_FILES for a plan with a LossId, which only the page of the other devices signs
// (SidecarOtherDevicesViewController.RevokeLosing).
func (self *SidecarApprovals) RevokeDevice(planId *Id, revokeKeys *SidecarRevokeItemList, callback SidecarResultCallback) {
	trace(func() {
		var id sidecar.Id
		named := planId != nil
		if named {
			id = sidecar.Id(planId.id)
		}
		keyIds := [][]byte{}
		if revokeKeys != nil {
			for _, item := range revokeKeys.getAll() {
				if item != nil && 0 < len(item.Id) {
					keyIds = append(keyIds, slices.Clone(item.Id))
				}
			}
		}
		sidecarApprovalsAnswer(self, func(ctx context.Context) *SidecarResult {
			if !named {
				return sidecarApprovalsResultOf("", cmp.Or(self.callErr(), errSidecarApprovalsArgument))
			}
			result, _ := self.revoke(ctx, id, &sidecarRevokeChoice{keyIds: keyIds})
			return result
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// See RevokeDevice. What it did comes with the result, nil for nothing.
func (self *SidecarApprovals) revoke(ctx context.Context, planId sidecar.Id, choice *sidecarRevokeChoice) (*SidecarResult, *sidecarRevokeOutcome) {
	if err := self.callErr(); err != nil {
		return sidecarApprovalsResultOf("", err), nil
	}
	outcome, err := self.backend.revoke(ctx, planId, choice, self.signer)
	self.wakeListeners()
	result := sidecarRevokeResultOf(ctx, outcome, err)
	if err == nil && outcome != nil && 0 < len(outcome.proposalId) {
		waiting := self.waitingProposal(ctx, func(waiting *SidecarApprovalItem) bool {
			return bytes.Equal(waiting.ProposalId, outcome.proposalId)
		})
		if waiting != nil {
			result.Message = waiting.Text
		}
	}
	return result, outcome
}

// What the person is asked to keep of the plan's device, nil for nothing.
func (self *SidecarApprovals) revokeKeep(ctx context.Context, planId sidecar.Id) (*sidecarRevokeKeep, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	return self.backend.revokeKeep(ctx, planId)
}

// The error of a daemon's refusal, nil for none.
func sidecarDeviceRefusalErrOf(refusal *sidecarControlDeviceRefusal) error {
	if refusal == nil {
		return nil
	}
	return &sidecarDeviceRefusalError{code: refusal.Code, position: refusal.Position}
}

// sidecarApprovalsBackend over the core: its approvals, its approver of requests, its directory and its device calls,
// each asked for at each call, since the core's record and directory come after the Sidecar opens.
type sidecarApprovalsCoreBackend struct {
	local *sidecar.Sidecar
	// what holds the devices' names, nil for none
	deviceNames *sidecarDeviceNameStore
	// how a computer's app approves what its own agent asks; nil, or answers nil, on a phone, whose key does
	unlocker func() sidecarApprovalUnlocker
}

// The core's row of §16.6's host table for this app, and what approves this computer's own requests, nil on a phone.
func (self *sidecarApprovalsCoreBackend) host(approver *sidecar.ApprovalApprover) (*sidecar.ApprovalApprover, sidecarApprovalUnlocker) {
	if self.unlocker != nil {
		if unlocker := self.unlocker(); unlocker != nil {
			return unlocker.host(approver), unlocker
		}
	}
	return approver.ForHost(sidecar.ApprovalHostAppLocal), nil
}

// The core's kind for an app's: the cleanup is §18.5's admissions_near_cap.
func sidecarApprovalKindOfCore(kind string) string {
	if kind == sidecar.SidecarApprovalCleanup {
		return SidecarApprovalKindAdmissionsNearCap
	}
	return kind
}

// See sidecarApprovalsBackend: a Sidecar in the app is of one network for good.
func (self *sidecarApprovalsCoreBackend) reader() sidecarApprovalsReader {
	return sidecarApprovalsReader{}
}

// An authority item of the core's list, but a cleanup's list and what an admission's request says of the device, which
// are read on their own.
func sidecarApprovalItemOfCore(coreItem *sidecar.SidecarApprovalItem) *SidecarApprovalItem {
	item := &SidecarApprovalItem{
		ApprovalId:   newId([16]byte(coreItem.ApprovalId)),
		Kind:         sidecarApprovalKindOfCore(coreItem.Kind),
		SidecarId:    sidecarIdOf(coreItem.SidecarId),
		MemberId:     sidecarIdOf(coreItem.MemberId),
		ProposalId:   sidecarBytesOf(coreItem.ProposalId),
		Position:     int64(coreItem.Position),
		RaisedMillis: sidecarMillisOf(coreItem.RaisedAt),
		SafetyNumber: coreItem.SafetyNumber,
		Decisions:    newSidecarDecisionList(coreItem.Decisions),
		source:       sidecarApprovalSourceAuthority,

		SignatureCount:   int32(coreItem.SignatureCount),
		SignaturesNeeded: int32(coreItem.SignaturesNeeded),
		Browser:          coreItem.Browser,
		RefusalId:        sidecarAdmissionReasonOf(sidecar.SidecarAdmissionRefusalId(coreItem.Refusal)),
		StopBy:           coreItem.StopBy,
		Alone:            coreItem.Alone,

		DenyAsksSignature:    coreItem.DenyAsksSignature,
		ActivatesAfterMillis: sidecarMillisOf(coreItem.ActivatesAfter),
		RecoveryRefused:      coreItem.Refused,
	}
	if proposal := coreItem.Proposal; proposal != nil {
		item.Text, item.Outcome, item.ExpiresMillis = proposal.Text, proposal.Outcome, sidecarMillisOf(proposal.NotAfter)
	}
	if invite := coreItem.Invite; invite != nil {
		item.Invite = &SidecarApprovalInvite{
			InviteId: newId([16]byte(invite.InviteId)), Email: invite.Email, Role: sidecarMailRoleWord(invite.Role),
			AdmitRole: sidecarMailRoleWord(invite.AdmitRole), MadeMillis: sidecarMillisOf(invite.MadeAt),
			ExpireMillis: sidecarMillisOf(invite.ExpireAt), MemberStands: invite.MemberStands,
		}
	}
	return item
}

// See sidecarApprovalsBackend: the core's authority items first, then its requests where the record is bound, then
// the access requests this device decides where the network has a directory. The core's own refusal of the authority
// items is the answer; a record or a directory that is not there lists nothing of its kind, and one that cannot be read
// now is named unread, so the authority items still reach the person, and requestsErr says what the record's read met.
func (self *sidecarApprovalsCoreBackend) pending(ctx context.Context, preview bool) (*sidecarApprovalsPending, error) {
	coreItems, err := self.local.PendingApprovals()
	if err != nil {
		return nil, err
	}
	claims, signsOut := map[sidecar.Id]sidecar.SidecarAdmissionClaims{}, map[sidecar.Id]*sidecar.SidecarSignsOut{}
	signOuts := map[sidecar.Id]string{}
	if preview {
		// what is only shown isn't waited for by a decision
		claims, signsOut = self.local.AdmissionClaims(ctx, coreItems), self.local.AdmissionSignsOut(ctx, coreItems)
		signOuts = self.local.ApprovalSignOuts(ctx, coreItems)
	}
	unread := []sidecarApprovalSource{}
	items := []*SidecarApprovalItem{}
	for _, coreItem := range coreItems {
		item, claimed := sidecarApprovalItemOfCore(coreItem), claims[coreItem.ApprovalId]
		item.ClaimedDeviceName, item.ClaimedMemberEmail, item.ClaimedMemberMine = claimed.DeviceName, claimed.MemberEmail, claimed.MemberMine
		item.signsOut, item.SignOutHintId = signsOut[coreItem.ApprovalId], signOuts[coreItem.ApprovalId]
		if preview && coreItem.Kind == sidecar.SidecarApprovalCleanup {
			// the list a revoke signs, kept by the core as the one shown; a list that cannot be read now leaves the
			// item without one, and its revoke refuses until it is shown
			if list, err := self.local.PreviewCleanup(ctx, coreItem.ApprovalId); err == nil {
				item.Cleanup = sidecarCleanupListOf(list)
			}
		}
		items = append(items, item)
	}
	var requestsErr error
	if approver, err := self.local.ApprovalApprover(); err == nil {
		host, unlocker := self.host(approver)
		// the app shows its person the item's text whole, so a text file stands in it
		requests, err := host.WithFileText().Pending(ctx)
		// a device that reads no approval log is asked nothing
		if err != nil && !sidecarApprovalsNoneOf(err) {
			requestsErr = err
			unread = append(unread, sidecarApprovalSourceRequest)
		}
		for _, request := range requests {
			item := sidecarRequestItemOf(request)
			if unlocker != nil {
				item.setUnlock(request.Review, request.Code, string(request.UnlockRefused), request.Instead)
			}
			items = append(items, item)
		}
	}
	directory := &sidecarDirectoryCoreBackend{local: self.local}
	if directory.standing() {
		asked, err := directory.requests(ctx, &sidecar.DirectoryRequestFilter{Decidable: true})
		if err != nil && !sidecarApprovalsNoneOf(err) {
			unread = append(unread, sidecarApprovalSourceAccess)
		}
		items = append(items, sidecarAccessItemsOf(asked)...)
	}
	return &sidecarApprovalsPending{items: items, unread: unread, requestsErr: requestsErr}, nil
}

// Whether a source's error says that it holds nothing for this device, which is a whole answer: a personal network has no
// team directory, and a device that does not read the record has no requests in it.
func sidecarApprovalsNoneOf(err error) bool {
	return errors.Is(err, sidecar.ErrDirectoryNone) || errors.Is(err, sidecar.ErrRecordNotReader)
}

// The items of §16.11's access requests this device decides now, approve or deny; none for one it does not decide.
func sidecarAccessItemsOf(requests []*sidecarDirectoryAsked) []*SidecarApprovalItem {
	items := []*SidecarApprovalItem{}
	for _, asked := range requests {
		if asked == nil || asked.Stub == nil || !asked.Stub.Decidable {
			continue
		}
		requestId, err := sidecar.ParseId(asked.Stub.RequestId)
		if err != nil {
			continue
		}
		items = append(items, &SidecarApprovalItem{
			ApprovalId:    newId([16]byte(requestId)),
			Kind:          SidecarApprovalKindAccessRequest,
			SidecarId:     sidecarDirectoryIdOfText(asked.Stub.RequesterSidecarId),
			AccessRequest: sidecarAccessRequestOf(asked),
			Decisions:     newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny}),
			source:        sidecarApprovalSourceAccess,
		})
	}
	return items
}

// The item of one of §16.8's requests: an approval id, its render's text and the uses it names, the channel this device
// signs it on, and the decisions it offers; or, shown refused, why, with none.
func sidecarRequestItemOf(request *sidecar.SidecarRequestItem) *SidecarApprovalItem {
	item := &SidecarApprovalItem{
		Kind:    SidecarApprovalKindRequest,
		Refused: request.Refused,

		RaisedMillis: sidecarMillisOf(request.RaisedAt),

		Channel:   sidecarApprovalChannelName(request.Channel),
		Decisions: newSidecarDecisionList(request.Decisions),
		source:    sidecarApprovalSourceRequest,

		AnswerUnsent: request.AnswerUnsent,
	}
	if request.Render != nil {
		item.ApprovalId = newId([16]byte(request.ApprovalId))
		item.RequestSha256 = request.RequestSha256
		item.Action = request.Render.KindName
		item.Template = request.Render.Template
		item.MailSession = request.Render.MailSession
		item.Uses = int64(request.Render.Uses)
		item.Text = request.Render.Text()
		item.Page = sidecarApprovalPageOf(request.Render.Page(), request.Calendar)
		item.SidecarId = sidecarIdOfValue(request.Render.RequesterSidecarId)
		item.RunId = sidecarIdOfValue(request.Render.RunId)
		item.AgentId = sidecarIdOfValue(request.Render.AgentId)
		item.Tainted = request.Render.Tainted
		item.Retired = request.Retired
		item.Calendar = sidecarCalendarCardsOf(request.Calendar)
		item.Agent = sidecarApprovalAgentOf(request.TeamAgent)
		item.Files = sidecarApprovalFilesOf(request.Files)
		if item.Action == sidecarDeliveryReview {
			card, _ := json.Marshal(request.Delivery)
			item.deliveryCard(sidecarIdOfValue(request.Render.RunId), request.ReviewBinding, false)
			item.deliveryReview(card)
		}
	}
	return item
}

// A cleanup list as an item carries it.
func sidecarCleanupListOf(list *sidecar.SidecarCleanupList) *SidecarCleanupList {
	bound := &SidecarCleanupList{
		AdmissionCount: int32(list.AdmissionCount),
		AdmissionCap:   int32(list.AdmissionCap),
		Workers:        NewSidecarCleanupWorkerList(),
		Presence:       list.Presence,
	}
	for _, member := range list.Members {
		for _, worker := range member.Workers {
			bound.Workers.Add(&SidecarCleanupWorker{
				SidecarId:        newId([16]byte(worker.SidecarId)),
				MemberId:         newId([16]byte(member.MemberId)),
				AdmittedPosition: int64(worker.AdmittedAt),
				AdmittedMillis:   sidecarMillisOf(worker.AdmittedTime),
				LastChangeMillis: sidecarMillisOf(worker.LastChange),
				Signatures:       int32(worker.Signatures),
			})
		}
	}
	return bound
}

// See sidecarApprovalsBackend: the item's own path, as the person's confirmation, under the app's presence check where
// the log covers what the decision signs.
func (self *sidecarApprovalsCoreBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	id := sidecar.Id(item.ApprovalId.id)
	actId, subjectId := SidecarPresenceActApprove, cmp.Or(item.Action, item.Kind)
	switch decision {
	case SidecarDecisionDeny:
		actId = SidecarPresenceActDeny
	case SidecarDecisionRevoke:
		actId, subjectId = SidecarPresenceActRevokeDevice, ""
	}
	check := sidecarActCheckOf(signer, actId, subjectId)
	if selected != nil && item.source != sidecarApprovalSourceRequest {
		return "", errSidecarApprovalEvents
	}
	switch item.source {
	case sidecarApprovalSourceAuthority:
		if self.unlocker != nil {
			if unlocker := self.unlocker(); unlocker != nil {
				ctx = unlocker.lettingIn(ctx)
			}
		}
		revocation, err := self.local.DecideApprovalCleanup(ctx, id, decision, sidecar.SidecarActConfirmed, check)
		return item.decidedWaits(revocation.ProposalIds(), revocation.Text()), sidecarLettingInErrOf(err)
	case sidecarApprovalSourceRequest:
		approver, err := self.local.ApprovalApprover()
		if err != nil {
			return "", err
		}
		host, unlocker := self.host(approver)
		if item.AsksUnlock && decision == SidecarDecisionApprove {
			if unlocker == nil {
				// no request of a phone's asks for an unlock
				return "", sidecar.ErrApprovalNotShown
			}
			return "", unlocker.approve(ctx, id, item.review, selected, item.filesShown)
		}
		return "", host.Decide(ctx, id, &sidecar.SidecarRequestDecision{Decision: decision, RequestSha256: item.RequestSha256,
			Selected: selected, FilesShown: item.filesShown, ReviewBinding: item.deliveryProof()}, sidecar.SidecarActConfirmed, check)
	case sidecarApprovalSourceAccess:
		client := self.local.Directory()
		if client == nil {
			return "", errSidecarApprovalUnknown
		}
		_, err := client.Decide(ctx, &sidecar.DirectoryDecideArgs{
			RequestId: id, Approve: decision == SidecarDecisionApprove, GrantExpiresMillis: item.accessUntilMillis, Check: check,
		})
		return "", err
	}
	return "", errSidecarApprovalUnknown
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsCoreBackend) devices(ctx context.Context) ([]*SidecarDevice, error) {
	return self.deviceNames.reading(self.memberDevices)
}

func (self *sidecarApprovalsCoreBackend) memberDevices() ([]*SidecarDevice, error) {
	memberDevices, err := self.local.Devices()
	if err != nil {
		return nil, err
	}
	return sidecarDevicesWithRevokes(self.local, sidecarDevicesOf(memberDevices)), nil
}

// See sidecarApprovalsWaitingBackend.
func (self *sidecarApprovalsCoreBackend) waitingDevices(ctx context.Context) ([]*sidecar.SidecarWaitingDevice, error) {
	return self.local.WaitingDevices(ctx)
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsCoreBackend) nameDevice(ctx context.Context, sidecarId sidecar.Id, name string) (string, error) {
	return self.local.SetDeviceName(ctx, sidecarId, name, sidecar.SidecarActConfirmed)
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsCoreBackend) previewRevoke(ctx context.Context, sidecarId sidecar.Id, reason string, lostAt time.Time, sinceN uint64) (*SidecarRevokePlan, error) {
	plan, err := self.local.PreviewDeviceRevoke(ctx, sidecarId, reason, lostAt, sinceN)
	if err != nil {
		return nil, err
	}
	return sidecarRevokePlanOf(plan), nil
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsCoreBackend) previewAlarm(ctx context.Context, approvalId sidecar.Id) (*SidecarRevokePlan, error) {
	plan, err := self.local.PreviewApprovalRevoke(ctx, approvalId)
	if err != nil {
		return nil, err
	}
	return sidecarRevokePlanOf(plan), nil
}

// See sidecarApprovalsBackend: the core signs, as the person's confirmation, under the app's presence check.
func (self *sidecarApprovalsCoreBackend) revoke(ctx context.Context, planId sidecar.Id, choice *sidecarRevokeChoice, signer SidecarPresenceSigner) (*sidecarRevokeOutcome, error) {
	return sidecarCoreRevoke(ctx, self.local, planId, choice, sidecarActCheckOf(signer, SidecarPresenceActRevokeDevice, ""))
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsCoreBackend) revokeKeep(ctx context.Context, planId sidecar.Id) (*sidecarRevokeKeep, error) {
	return sidecarCoreRevokeKeep(ctx, self.local, planId)
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsCoreBackend) openAdmission(ctx context.Context, sidecarId sidecar.Id, memberId sidecar.Id) (sidecar.Id, error) {
	return self.local.OpenDeviceAdmission(ctx, sidecarId, memberId)
}

// The control methods the remote backend calls, as their owners named them: cli's ur approve, the root's app request
// methods (daemon_approvals_app.go) and its devices methods with CORE-M8-03's two calls of a revocation
// (sidecar_presence.go). Each takes the pairing's network, for a daemon that hosts several, but the approvals.decide of
// a daemon from before the two calls, which takes none and decides on its only network's sidecar: one that hosts more is
// not asked.
const (
	sidecarControlMethodApprovalsList         = "approvals.list"
	sidecarControlMethodApprovalsOpen         = "approvals.open"
	sidecarControlMethodApprovalsDecide       = "approvals.decide"
	sidecarControlMethodApprovalsDecideBegin  = "approvals.decide.begin"
	sidecarControlMethodApprovalsDecideFinish = "approvals.decide.finish"
	sidecarControlMethodApprovalsCleanupList  = "approvals.cleanup_list"
	sidecarControlMethodApprovalsAppRequests  = "approvals.app.requests"
	sidecarControlMethodApprovalsAppRequest   = "approvals.app.request"
	sidecarControlMethodDevicesList           = "devices.list"
	sidecarControlMethodDevicesWaiting        = "devices.waiting"
	sidecarControlMethodDevicesName           = "devices.name"
	sidecarControlMethodDevicesPreview        = "devices.preview"
	sidecarControlMethodDevicesKeep           = "devices.keep"
	sidecarControlMethodDevicesRevoke         = "devices.revoke"
	sidecarControlMethodDevicesRevokeBegin    = "devices.revoke.begin"
	sidecarControlMethodDevicesRevokeFinish   = "devices.revoke.finish"
)

// approvals.list's item, as cli's ur approve answers it.
type sidecarControlApprovalItem struct {
	ApprovalId   *Id      `json:"approval_id"`
	Kind         string   `json:"kind"`
	SidecarId    *Id      `json:"sidecar_id,omitempty"`
	MemberId     *Id      `json:"member_id,omitempty"`
	Position     uint64   `json:"position,omitempty"`
	RaisedMillis int64    `json:"raised_ms,omitempty"`
	SafetyNumber string   `json:"safety_number,omitempty"`
	Refused      bool     `json:"refused,omitempty"`
	ProposalId   string   `json:"proposal_id,omitempty"`
	Outcome      string   `json:"outcome,omitempty"`
	NotAfterMs   int64    `json:"not_after_ms,omitempty"`
	Text         string   `json:"text,omitempty"`
	Decisions    []string `json:"decisions"`
	SignOut      string   `json:"sign_out,omitempty"`

	SignatureCount   int                   `json:"signature_count,omitempty"`
	SignaturesNeeded int                   `json:"signatures_needed,omitempty"`
	Browser          bool                  `json:"browser,omitempty"`
	Invite           *sidecarControlInvite `json:"invite,omitempty"`
	RefusalId        string                `json:"refusal_id,omitempty"`
	StopBy           string                `json:"stop_by,omitempty"`
	Alone            bool                  `json:"alone,omitempty"`
	ActivatesAfterMs int64                 `json:"activates_after_ms,omitempty"`

	DenyAsksSignature bool `json:"deny_asks_signature,omitempty"`

	ClaimedDeviceName  string `json:"claimed_device_name,omitempty"`
	ClaimedMemberEmail string `json:"claimed_member_email,omitempty"`
	ClaimedMemberMine  bool   `json:"claimed_member_mine,omitempty"`

	SignsOut *sidecar.SidecarSignsOut `json:"signs_out,omitempty"`
}

// approvals.list's invite, as the daemon's members methods name one (sidecar/daemon_member_invites.go).
type sidecarControlInvite struct {
	InviteId     *Id    `json:"invite_id"`
	Email        string `json:"email"`
	Role         int32  `json:"role"`
	AdmitRole    int32  `json:"admit_role"`
	MadeAtMs     int64  `json:"made_at_ms"`
	ExpireAtMs   int64  `json:"expire_at_ms"`
	MemberStands bool   `json:"member_stands,omitempty"`
}

// approvals.open's params.
type sidecarControlOpenAdmissionParams struct {
	SidecarId *Id `json:"sidecar_id"`
	MemberId  *Id `json:"member_id"`
}

// approvals.open's reply.
type sidecarControlOpenAdmissionReply struct {
	ApprovalId *Id `json:"approval_id"`
}

// approvals.list's reply.
type sidecarControlApprovalsReply struct {
	Items []*sidecarControlApprovalItem `json:"items"`
}

// approvals.decide's params, which take no network, and approvals.cleanup_list's, with the pairing's and no decision.
type sidecarControlDecideParams struct {
	Network    string `json:"network,omitempty"`
	ApprovalId *Id    `json:"approval_id"`
	Decision   string `json:"decision,omitempty"`
	// the browsers that the person was shown as signed out by it, empty for none; absent, it signs out nobody
	SignsOut *[]sidecar.Id `json:"signs_out,omitempty"`
}

// approvals.decide.begin's params: one item, one decision, on the pairing's network.
type sidecarControlApprovalsDecideBeginParams struct {
	Network    string `json:"network,omitempty"`
	ApprovalId *Id    `json:"approval_id"`
	Decision   string `json:"decision"`
	// as sidecarControlDecideParams'
	SignsOut *[]sidecar.Id `json:"signs_out,omitempty"`
}

// approvals.decide.finish's reply.
type sidecarControlApprovalsDecideReply struct {
	// The decision's statements are signed and kept, and a post's answer was lost: they go again with the same bytes.
	Pending bool `json:"pending,omitempty"`
	// A cleanup's revoke that others must sign too: what waits, by proposal_id, and in words.
	ProposalIds []string `json:"proposal_ids,omitempty"`
	Text        string   `json:"text,omitempty"`
	// §5.6's refusal: REVOKE_CANCELLED for a check that failed, was refused or sent no evidence, REVOKE_REFUSED for a
	// statement api refused, and a revoke answer's own codes.
	Refusal *sidecarControlDeviceRefusal `json:"refusal,omitempty"`
}

// approvals.cleanup_list's reply.
type sidecarControlCleanupListReply struct {
	AdmissionCount int                            `json:"admission_count"`
	AdmissionCap   int                            `json:"admission_cap"`
	Members        []*sidecarControlCleanupMember `json:"members"`
	Presence       bool                           `json:"presence,omitempty"`
}

// One member's part of the cleanup list.
type sidecarControlCleanupMember struct {
	MemberId *Id                            `json:"member_id"`
	Workers  []*sidecarControlCleanupWorker `json:"workers"`
}

// One page Worker of the cleanup list.
type sidecarControlCleanupWorker struct {
	SidecarId      *Id    `json:"sidecar_id"`
	AdmittedAt     uint64 `json:"admitted_at"`
	AdmittedTimeMs int64  `json:"admitted_time_ms,omitempty"`
	LastChangeMs   int64  `json:"last_change_ms,omitempty"`
	Signatures     int    `json:"signatures"`
}

// approvals.app.requests' params: the pairing's network.
type sidecarControlRequestsParams struct {
	Network string `json:"network,omitempty"`
}

// approvals.app.requests' item.
type sidecarControlRequestItem struct {
	ReviewRunId   *Id             `json:"review_run_id,omitempty"`
	ReviewBinding string          `json:"review_binding,omitempty"`
	Delivery      json.RawMessage `json:"delivery,omitempty"`
	ApprovalId    *Id             `json:"approval_id,omitempty"`
	// The hash of the stored request, in hex; empty from a daemon that does not name it.
	RequestSha256 string `json:"request_sha256,omitempty"`
	EntryId       *Id    `json:"entry_id"`
	// When its requester filed it, by that device's clock; 0 from a daemon that does not say.
	RaisedMillis int64 `json:"raised_ms,omitempty"`
	// The requesting sidecar.
	SidecarId *Id    `json:"sidecar_id,omitempty"`
	RunId     *Id    `json:"run_id,omitempty"`
	AgentId   *Id    `json:"agent_id,omitempty"`
	Tainted   bool   `json:"tainted,omitempty"`
	Retired   bool   `json:"retired,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Template  bool   `json:"template,omitempty"`
	// Offer the separate session choice. An ordinary approval sends just this message.
	MailSession bool `json:"mail_session,omitempty"`
	// The uses the request names (QD-1010); 0, left out, for none.
	Uses uint32 `json:"uses,omitempty"`
	Text string `json:"text,omitempty"`
	// What the text says in words of its own (DaemonApprovalsAppItem.Page).
	Page    *sidecar.ApprovalPage `json:"page,omitempty"`
	Refused string                `json:"refused,omitempty"`
	Channel string                `json:"channel,omitempty"`
	// Of the daemon's own request: what an approval by the computer's unlock names, and the code its prompt shows; or why
	// the unlock can't approve it, and what the network takes in its place. All empty from an older daemon.
	Review        string   `json:"review,omitempty"`
	Code          string   `json:"code,omitempty"`
	UnlockRefused string   `json:"unlock_refused,omitempty"`
	Instead       []string `json:"instead,omitempty"`
	Decisions     []string `json:"decisions"`
	// The person answered it, and the answer has not gone out yet.
	AnswerUnsent bool `json:"answer_unsent,omitempty"`
	// A calendar write's cards (daemon_approvals_app.go's DaemonApprovalsAppItem.Calendar).
	Calendar *sidecar.CalendarActionCards `json:"calendar,omitempty"`
	// A teammate's request for one of the person's sessions (DaemonApprovalsAppItem.TeamAgent).
	TeamAgent *sidecar.TeamAgentRequestFacts `json:"team_agent,omitempty"`
	// A message to support's files (DaemonApprovalsAppItem.Files); nil for a request that names none, and from an older daemon.
	Files *sidecar.SupportFileCards `json:"files,omitempty"`
}

// approvals.app.requests' reply.
type sidecarControlRequestsReply struct {
	Items []*sidecarControlRequestItem `json:"items"`
	// The daemon could not read them now: Items tells nothing.
	Unread bool `json:"unread,omitempty"`
}

// approvals.app.request's params: one item, one decision, on the pairing's network, and a calendar write's events
// left on, absent for every event as shown.
type sidecarControlRequestDecideParams struct {
	ReviewBinding string    `json:"review_binding,omitempty"`
	Network       string    `json:"network,omitempty"`
	ApprovalId    *Id       `json:"approval_id"`
	RequestSha256 string    `json:"request_sha256"`
	Decision      string    `json:"decision"`
	Selected      *[]uint32 `json:"selected,omitempty"`
}

// §5.6's refusal as the devices methods carry it.
type sidecarControlDeviceRefusal struct {
	Code     string `json:"code"`
	Position uint64 `json:"position,omitempty"`
}

// devices.list's params, and every devices method's network.
type sidecarControlDevicesParams struct {
	Network string `json:"network,omitempty"`
}

// One device as devices.list answers it.
type sidecarControlDevice struct {
	SidecarId    *Id    `json:"sidecar_id"`
	Name         string `json:"name,omitempty"`
	This         bool   `json:"this,omitempty"`
	ReadOnly     bool   `json:"read_only,omitempty"`
	Ephemeral    bool   `json:"ephemeral,omitempty"`
	CanApprove   bool   `json:"can_approve,omitempty"`
	State        string `json:"state"`
	RevokeReason string `json:"revoke_reason,omitempty"`
	AdmittedAtMs int64  `json:"admitted_at_ms,omitempty"`
	LastChangeMs int64  `json:"last_change_ms,omitempty"`

	KeepsFilesFromMs int64                `json:"keeps_files_from_ms,omitempty"`
	LetIn            *sidecar.DeviceLetIn `json:"let_in,omitempty"`
}

// devices.list's reply.
type sidecarControlDevicesListReply struct {
	Devices []*sidecarControlDevice `json:"devices"`
	// the removed ones whose notes and settings are still being saved, and those whose weren't kept
	Saving  []*Id `json:"saving,omitempty"`
	NotKept []*Id `json:"not_kept,omitempty"`
}

// devices.name's params: an empty name takes the device's name back.
type sidecarControlDevicesNameParams struct {
	Network string `json:"network,omitempty"`
	Device  string `json:"device"`
	Name    string `json:"name,omitempty"`
}

// devices.name's reply.
type sidecarControlDevicesNameReply struct {
	Name string `json:"name,omitempty"`
}

// devices.preview's params.
type sidecarControlDevicesPreviewParams struct {
	Network  string `json:"network,omitempty"`
	Device   string `json:"device"`
	Reason   string `json:"reason"`
	LostAtMs int64  `json:"lost_at_ms,omitempty"`
	SinceN   uint64 `json:"since_n,omitempty"`
	// in place of the four before it: an alarm, whose revoke answer the plan is
	ApprovalId *Id `json:"approval_id,omitempty"`
}

// One row of a plan as a reply carries it, its id in hex.
type sidecarControlDeviceRevokeItem struct {
	Effect   string `json:"effect"`
	Kind     string `json:"kind"`
	Id       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Position uint64 `json:"position,omitempty"`
}

// A plan as devices.preview answers it.
type sidecarControlDeviceRevokePlan struct {
	PlanId      *Id                               `json:"plan_id"`
	SidecarId   *Id                               `json:"sidecar_id"`
	Name        string                            `json:"name,omitempty"`
	Reason      string                            `json:"reason"`
	SinceN      uint64                            `json:"since_n,omitempty"`
	SinceTimeMs int64                             `json:"since_time_ms,omitempty"`
	Items       []*sidecarControlDeviceRevokeItem `json:"items"`
	Signatures  int                               `json:"signatures"`
	Presence    bool                              `json:"presence,omitempty"`
	Loses       *sidecarControlDeviceRevokeLoses  `json:"loses,omitempty"`
	SignOut     string                            `json:"sign_out,omitempty"`
}

// What no device could open any more after a plan, its digest in hex.
type sidecarControlDeviceRevokeLoses struct {
	Projects    int    `json:"projects,omitempty"`
	Vaults      int    `json:"vaults,omitempty"`
	Others      int    `json:"others,omitempty"`
	KeepsFromN  uint64 `json:"keeps_from_n"`
	KeepsFromMs int64  `json:"keeps_from_ms,omitempty"`
	Digest      string `json:"digest"`
}

// devices.preview's reply.
type sidecarControlDevicesPreviewReply struct {
	Plan    *sidecarControlDeviceRevokePlan `json:"plan,omitempty"`
	Refusal *sidecarControlDeviceRefusal    `json:"refusal,omitempty"`
}

// devices.revoke's params, and devices.revoke.begin's.
type sidecarControlDevicesRevokeParams struct {
	Network      string   `json:"network,omitempty"`
	PlanId       *Id      `json:"plan_id"`
	RevokeKeyIds []string `json:"revoke_key_ids,omitempty"`
	Loses        string   `json:"loses,omitempty"`
	Keep         bool     `json:"keep,omitempty"`
}

// devices.keep's params and reply.
type sidecarControlDevicesKeepParams struct {
	Network string `json:"network,omitempty"`
	PlanId  *Id    `json:"plan_id"`
}

type sidecarControlDevicesKeepReply struct {
	MemoryMs int64 `json:"memory_ms,omitempty"`
	ConfigMs int64 `json:"config_ms,omitempty"`
}

// What was kept of a removed device's notes and settings, as devices.revoke's reply says it.
type sidecarControlDeviceRevokeKept struct {
	Memory   bool     `json:"memory,omitempty"`
	Config   bool     `json:"config,omitempty"`
	Saving   bool     `json:"saving,omitempty"`
	SetAgain []string `json:"set_again,omitempty"`
}

// devices.revoke's reply, and devices.revoke.finish's.
type sidecarControlDevicesRevokeReply struct {
	Position      uint64                            `json:"position,omitempty"`
	ProposalId    string                            `json:"proposal_id,omitempty"`
	Joined        []*sidecarControlDeviceRevokeItem `json:"joined,omitempty"`
	RevokedKeyIds []string                          `json:"revoked_key_ids,omitempty"`
	Pending       bool                              `json:"pending,omitempty"`
	StillSignedIn bool                              `json:"still_signed_in,omitempty"`
	Kept          *sidecarControlDeviceRevokeKept   `json:"kept,omitempty"`
	Refusal       *sidecarControlDeviceRefusal      `json:"refusal,omitempty"`
}

// sidecarApprovalsBackend over ur daemon's control methods (sidecar_backend.go). Reads go unconfirmed; a decision and
// a revocation, the person's act in the app's UI, go confirmed (D-CORE-13).
type sidecarApprovalsRemoteBackend struct {
	remote sidecarBackend
	// The person the app is signed in as, zero for nobody.
	member func() sidecar.Id
	// what holds the devices' names, nil for none
	deviceNames *sidecarDeviceNameStore
}

// See sidecarApprovalsBackend: whose items the daemon answers now, the zero reader of a backend that names none.
func (self *sidecarApprovalsRemoteBackend) reader() sidecarApprovalsReader {
	if named, ok := self.remote.(interface{ approvalsReader() sidecarApprovalsReader }); ok {
		return named.approvalsReader()
	}
	return sidecarApprovalsReader{}
}

// The network the pairing bound, as a devices method's network argument, empty before a pairing.
func (self *sidecarApprovalsRemoteBackend) network() string {
	if named, ok := self.remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}

// See sidecarApprovalsBackend: approvals.list, each cleanup's list where preview asks for it, and
// approvals.app.requests.
func (self *sidecarApprovalsRemoteBackend) pending(ctx context.Context, preview bool) (*sidecarApprovalsPending, error) {
	network := self.network()
	reply := &sidecarControlApprovalsReply{}
	if err := self.remote.call(ctx, sidecarControlMethodApprovalsList, &sidecarControlNetworkParams{Network: network}, false, reply); err != nil {
		return nil, err
	}
	unread := []sidecarApprovalSource{}
	items := []*SidecarApprovalItem{}
	for _, replyItem := range reply.Items {
		if replyItem == nil || replyItem.ApprovalId == nil {
			continue
		}
		item := &SidecarApprovalItem{
			ApprovalId:    sidecarControlIdOf(replyItem.ApprovalId),
			Kind:          sidecarApprovalKindOfCore(replyItem.Kind),
			SidecarId:     sidecarControlIdOf(replyItem.SidecarId),
			MemberId:      sidecarControlIdOf(replyItem.MemberId),
			Position:      int64(replyItem.Position),
			RaisedMillis:  replyItem.RaisedMillis,
			SafetyNumber:  replyItem.SafetyNumber,
			Decisions:     newSidecarDecisionList(replyItem.Decisions),
			SignOutHintId: replyItem.SignOut,
			source:        sidecarApprovalSourceAuthority,

			SignatureCount:   int32(replyItem.SignatureCount),
			SignaturesNeeded: int32(replyItem.SignaturesNeeded),
			Browser:          replyItem.Browser,
			RefusalId:        sidecarAdmissionReasonOf(replyItem.RefusalId),
			StopBy:           replyItem.StopBy,
			Alone:            replyItem.Alone,

			DenyAsksSignature:    replyItem.DenyAsksSignature,
			ActivatesAfterMillis: replyItem.ActivatesAfterMs,
			RecoveryRefused:      replyItem.Refused,

			Outcome:       replyItem.Outcome,
			ExpiresMillis: replyItem.NotAfterMs,
			Text:          replyItem.Text,

			ClaimedDeviceName:  replyItem.ClaimedDeviceName,
			ClaimedMemberEmail: replyItem.ClaimedMemberEmail,
			ClaimedMemberMine:  replyItem.ClaimedMemberMine,

			signsOut: replyItem.SignsOut,
		}
		if proposalId, err := hex.DecodeString(idDigitsOf(replyItem.ProposalId)); err == nil && 0 < len(proposalId) {
			item.ProposalId = proposalId
		}
		if invite := replyItem.Invite; invite != nil && invite.InviteId != nil {
			item.Invite = &SidecarApprovalInvite{
				InviteId: invite.InviteId, Email: invite.Email, Role: sidecarMailRoleWord(bridge.MemberRole(invite.Role)),
				AdmitRole: sidecarMailRoleWord(bridge.MemberRole(invite.AdmitRole)), MadeMillis: invite.MadeAtMs,
				ExpireMillis: invite.ExpireAtMs, MemberStands: invite.MemberStands,
			}
		}
		if preview && replyItem.Kind == sidecar.SidecarApprovalCleanup {
			list := &sidecarControlCleanupListReply{}
			params := &sidecarControlDecideParams{Network: network, ApprovalId: replyItem.ApprovalId}
			if err := self.remote.call(ctx, sidecarControlMethodApprovalsCleanupList, params, false, list); err == nil {
				item.Cleanup = sidecarCleanupListOfControl(list)
			}
		}
		items = append(items, item)
	}
	var requestsErr error
	requests := &sidecarControlRequestsReply{}
	params := &sidecarControlRequestsParams{Network: network}
	if err := self.remote.call(ctx, sidecarControlMethodApprovalsAppRequests, params, false, requests); err != nil {
		var refusal *sidecarControlError
		// a daemon with no record, or from before the app methods, serves no requests: it lists the authority items
		// alone. One whose record waits for its vault says so, and may hold requests
		if !errors.As(err, &refusal) {
			requests.Unread = true
		}
		if sidecarVaultWaiting(err) != "" {
			requests.Unread, requestsErr = true, err
		}
	}
	if requests.Unread {
		requestsErr = cmp.Or(requestsErr, errSidecarApprovalsUnread)
		unread = append(unread, sidecarApprovalSourceRequest)
	}
	for _, request := range requests.Items {
		if request == nil {
			continue
		}
		item := &SidecarApprovalItem{
			ApprovalId:    sidecarControlIdOf(request.ApprovalId),
			RequestSha256: request.RequestSha256,
			Kind:          SidecarApprovalKindRequest,

			RaisedMillis: request.RaisedMillis,

			SidecarId:   sidecarControlIdOf(request.SidecarId),
			RunId:       sidecarControlIdOf(request.RunId),
			AgentId:     sidecarControlIdOf(request.AgentId),
			Tainted:     request.Tainted,
			Retired:     request.Retired,
			Action:      request.Kind,
			Template:    request.Template,
			MailSession: request.MailSession,
			Uses:        int64(request.Uses),
			Channel:     request.Channel,
			Text:        request.Text,
			Page:        sidecarApprovalPageOf(request.Page, request.Calendar),
			Refused:     request.Refused,
			Decisions:   newSidecarDecisionList(request.Decisions),
			Calendar:    sidecarCalendarCardsOf(request.Calendar),
			Agent:       sidecarApprovalAgentOf(request.TeamAgent),
			Files:       sidecarApprovalFilesOf(request.Files),
			source:      sidecarApprovalSourceRequest,

			AnswerUnsent: request.AnswerUnsent,
		}
		item.setUnlock(request.Review, request.Code, request.UnlockRefused, request.Instead)
		if item.RequestSha256 == "" {
			// a decision has to name the request that was shown
			item.Decisions = newSidecarDecisionList(nil)
			item.AsksUnlock = false
		}
		if item.Action == sidecarDeliveryReview {
			item.deliveryCard(sidecarControlIdOf(request.ReviewRunId), request.ReviewBinding, true)
			item.deliveryReview(request.Delivery)
		}
		items = append(items, item)
	}
	directory := &sidecarDirectoryRemoteBackend{remote: self.remote}
	asked, err := directory.requests(ctx, &sidecar.DirectoryRequestFilter{Decidable: true})
	var refusal *sidecarControlError
	if err != nil && (!errors.As(err, &refusal) || sidecarVaultWaiting(err) != "") {
		// a daemon that refuses the call has no directory, or is from before it, and one that waits for its vault may
		// hold requests
		unread = append(unread, sidecarApprovalSourceAccess)
	}
	items = append(items, sidecarAccessItemsOf(asked)...)
	return &sidecarApprovalsPending{items: items, unread: unread, requestsErr: requestsErr}, nil
}

// A cleanup list as approvals.cleanup_list answered it.
func sidecarCleanupListOfControl(list *sidecarControlCleanupListReply) *SidecarCleanupList {
	bound := &SidecarCleanupList{
		AdmissionCount: int32(list.AdmissionCount),
		AdmissionCap:   int32(list.AdmissionCap),
		Workers:        NewSidecarCleanupWorkerList(),
		Presence:       list.Presence,
	}
	for _, member := range list.Members {
		if member == nil {
			continue
		}
		for _, worker := range member.Workers {
			if worker == nil {
				continue
			}
			bound.Workers.Add(&SidecarCleanupWorker{
				SidecarId:        sidecarControlIdOf(worker.SidecarId),
				MemberId:         sidecarControlIdOf(member.MemberId),
				AdmittedPosition: int64(worker.AdmittedAt),
				AdmittedMillis:   worker.AdmittedTimeMs,
				LastChangeMillis: worker.LastChangeMs,
				Signatures:       int32(worker.Signatures),
			})
		}
	}
	return bound
}

// See sidecarApprovalsBackend: the daemon's Confirm methods of the item's kind, confirmed: an authority item's by §5.8's
// two calls, the app's signer countersigning the bytes the first answers, else, on a daemon from before them, the one
// approvals.decide under the daemon's own presence prompt (the file's presence row), refused where that daemon hosts
// more than one network, since the call cannot name the paired one; a request's on channel device alone (the
// remote-mode row).
func (self *sidecarApprovalsRemoteBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	if selected != nil && item.source != sidecarApprovalSourceRequest {
		return "", errSidecarApprovalEvents
	}
	switch item.source {
	case sidecarApprovalSourceAuthority:
		network := self.network()
		begin := &sidecarControlApprovalsDecideBeginParams{Network: network, ApprovalId: item.ApprovalId, Decision: decision, SignsOut: sidecarControlSignsOut(ctx)}
		reply := &sidecarControlApprovalsDecideReply{}
		// the daemon may ask the person to unlock the computer before the first call answers (approveUnlocking)
		session := newSidecarRemoteSession(self.remote)
		defer session.close()
		refusal, err := sidecarRemotePresenceAct(ctx, session, network, sidecarControlMethodApprovalsDecideBegin, begin,
			sidecarControlMethodApprovalsDecideFinish, signer, reply)
		if errors.Is(sidecarRemoteError(err), errSidecarRemoteNoMethod) {
			params := &sidecarControlDecideParams{ApprovalId: item.ApprovalId, Decision: decision, SignsOut: sidecarControlSignsOut(ctx)}
			return "", sidecarCallsApart(ctx, self.remote, func(call sidecarControlCall) error {
				status := &sidecarControlStatus{}
				if err := call(ctx, sidecarControlMethodStatus, nil, false, status); err != nil {
					return err
				}
				if 1 < len(status.Networks) {
					return errSidecarApprovalDaemonOld
				}
				return call(ctx, sidecarControlMethodApprovalsDecide, params, true, nil)
			})
		}
		if err != nil {
			return "", err
		}
		if refusal == nil {
			refusal = reply.Refusal
		}
		if refusal != nil {
			return "", sidecarLettingInRefusalOf(refusal)
		}
		value := item.decidedWaits(reply.ProposalIds, reply.Text)
		if reply.Pending {
			return value, sidecar.ErrSidecarActPending
		}
		return value, nil
	case sidecarApprovalSourceRequest:
		if item.AsksUnlock && decision == SidecarDecisionApprove {
			return "", self.approveUnlocking(ctx, item, selected)
		}
		params := &sidecarControlRequestDecideParams{Network: self.network(), ApprovalId: item.ApprovalId, RequestSha256: item.RequestSha256, Decision: decision, ReviewBinding: item.deliveryProof()}
		if selected != nil {
			params.Selected = &selected
		}
		return "", sidecarCallApart(ctx, self.remote, sidecarControlMethodApprovalsAppRequest, params, true, nil)
	case sidecarApprovalSourceAccess:
		method := sidecarControlMethodDirectoryDeny
		if decision == SidecarDecisionApprove {
			method = sidecarControlMethodDirectoryApprove
		}
		return "", self.remote.call(ctx, method, &sidecarControlDirectoryDecideParams{
			Network: self.network(), RequestId: sidecar.Id(item.ApprovalId.id), GrantExpiresMillis: item.accessUntilMillis,
		}, true, nil)
	}
	return "", errSidecarApprovalUnknown
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsRemoteBackend) devices(ctx context.Context) ([]*SidecarDevice, error) {
	return self.deviceNames.reading(func() ([]*SidecarDevice, error) {
		reply := &sidecarControlDevicesListReply{}
		if err := self.remote.call(ctx, sidecarControlMethodDevicesList, &sidecarControlDevicesParams{Network: self.network()}, false, reply); err != nil {
			return nil, err
		}
		return sidecarDevicesMarked(sidecarDevicesOfControl(reply.Devices), sidecarControlIdsOf(reply.Saving), sidecarControlIdsOf(reply.NotKept)), nil
	})
}

// devices.waiting's reply. Its params are devices.list's.
type sidecarControlDevicesWaitingReply struct {
	Devices []*sidecar.SidecarWaitingDevice `json:"devices"`
}

// See sidecarApprovalsWaitingBackend.
func (self *sidecarApprovalsRemoteBackend) waitingDevices(ctx context.Context) ([]*sidecar.SidecarWaitingDevice, error) {
	reply := &sidecarControlDevicesWaitingReply{}
	if err := self.remote.call(ctx, sidecarControlMethodDevicesWaiting, &sidecarControlDevicesParams{Network: self.network()}, false, reply); err != nil {
		return nil, err
	}
	return reply.Devices, nil
}

// A daemon's devices, those it named.
func sidecarDevicesOfControl(replied []*sidecarControlDevice) []*SidecarDevice {
	devices := []*SidecarDevice{}
	for _, device := range replied {
		if device == nil || device.SidecarId == nil {
			continue
		}
		devices = append(devices, &SidecarDevice{
			SidecarId:        sidecarControlIdOf(device.SidecarId),
			Name:             device.Name,
			This:             device.This,
			ReadOnly:         device.ReadOnly,
			Ephemeral:        device.Ephemeral,
			CanApprove:       device.CanApprove,
			State:            device.State,
			RevokeReason:     device.RevokeReason,
			AdmittedMillis:   device.AdmittedAtMs,
			LastChangeMillis: device.LastChangeMs,

			KeepsFilesFromMillis: device.KeepsFilesFromMs,
			LetIn:                sidecarDeviceLetInOf(device.LetIn),
		})
	}
	return devices
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsRemoteBackend) nameDevice(ctx context.Context, sidecarId sidecar.Id, name string) (string, error) {
	reply := &sidecarControlDevicesNameReply{}
	params := &sidecarControlDevicesNameParams{Network: self.network(), Device: sidecarId.String(), Name: name}
	if err := sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodDevicesName, params, reply); err != nil {
		return "", err
	}
	return reply.Name, nil
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsRemoteBackend) previewRevoke(ctx context.Context, sidecarId sidecar.Id, reason string, lostAt time.Time, sinceN uint64) (*SidecarRevokePlan, error) {
	params := &sidecarControlDevicesPreviewParams{
		Network:  self.network(),
		Device:   sidecarId.String(),
		Reason:   reason,
		LostAtMs: sidecarMillisOf(lostAt),
		SinceN:   sinceN,
	}
	return self.previewWith(ctx, params)
}

// See sidecarApprovalsBackend.
func (self *sidecarApprovalsRemoteBackend) previewAlarm(ctx context.Context, approvalId sidecar.Id) (*SidecarRevokePlan, error) {
	return self.previewWith(ctx, &sidecarControlDevicesPreviewParams{Network: self.network(), ApprovalId: newId([16]byte(approvalId))})
}

func (self *sidecarApprovalsRemoteBackend) previewWith(ctx context.Context, params *sidecarControlDevicesPreviewParams) (*SidecarRevokePlan, error) {
	reply := &sidecarControlDevicesPreviewReply{}
	if err := self.remote.call(ctx, sidecarControlMethodDevicesPreview, params, false, reply); err != nil {
		return nil, err
	}
	return sidecarRevokePlanOfControl(reply)
}

// A daemon's plan, or its typed refusal as an error.
func sidecarRevokePlanOfControl(reply *sidecarControlDevicesPreviewReply) (*SidecarRevokePlan, error) {
	if err := sidecarDeviceRefusalErrOf(reply.Refusal); err != nil {
		return nil, err
	}
	plan := reply.Plan
	if plan == nil || plan.PlanId == nil {
		return nil, errors.New("the daemon answered the preview with no plan")
	}
	bound := &SidecarRevokePlan{
		PlanId:        sidecarControlIdOf(plan.PlanId),
		SidecarId:     sidecarControlIdOf(plan.SidecarId),
		Name:          plan.Name,
		Reason:        plan.Reason,
		SinceN:        int64(plan.SinceN),
		SinceMillis:   plan.SinceTimeMs,
		Items:         NewSidecarRevokeItemList(),
		Signatures:    int32(plan.Signatures),
		Presence:      plan.Presence,
		SignOutHintId: plan.SignOut,
	}
	if loses := plan.Loses; loses != nil {
		bound.LostProjectCount, bound.LostVaultCount, bound.LostOtherCount = int64(loses.Projects), int64(loses.Vaults), int64(loses.Others)
		bound.LossId, bound.KeepsFromN, bound.KeepsFromMillis = loses.Digest, int64(loses.KeepsFromN), loses.KeepsFromMs
	}
	for _, item := range plan.Items {
		if item == nil {
			continue
		}
		id, err := hex.DecodeString(idDigitsOf(item.Id))
		if err != nil {
			return nil, fmt.Errorf("the daemon's plan names a row id that is no hex")
		}
		bound.Items.Add(&SidecarRevokeItem{Effect: item.Effect, Kind: item.Kind, Name: item.Name, Id: id, Position: int64(item.Position)})
	}
	return bound, nil
}

// See sidecarApprovalsBackend. A daemon from before the method asks nothing and keeps nothing.
func (self *sidecarApprovalsRemoteBackend) revokeKeep(ctx context.Context, planId sidecar.Id) (*sidecarRevokeKeep, error) {
	params := &sidecarControlDevicesKeepParams{Network: self.network(), PlanId: newId([16]byte(planId))}
	reply := &sidecarControlDevicesKeepReply{}
	err := self.remote.call(ctx, sidecarControlMethodDevicesKeep, params, false, reply)
	var unknown *sidecarControlError
	if errors.As(err, &unknown) && unknown.Code == sidecarControlCodeMethodNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return newSidecarRevokeKeep(reply.MemoryMs, reply.ConfigMs), nil
}

// See sidecarApprovalsBackend: §5.8's two calls, devices.revoke.begin and devices.revoke.finish, the app signing the
// act's countersigned bytes between them (sidecar_presence.go); a daemon from before them, which does not know the
// first, takes the one confirmed devices.revoke, under its own presence prompt.
func (self *sidecarApprovalsRemoteBackend) revoke(ctx context.Context, planId sidecar.Id, choice *sidecarRevokeChoice, signer SidecarPresenceSigner) (*sidecarRevokeOutcome, error) {
	params := &sidecarControlDevicesRevokeParams{Network: self.network(), PlanId: newId([16]byte(planId)), Keep: choice.isKept, Loses: choice.lossId}
	for _, keyId := range choice.keyIds {
		params.RevokeKeyIds = append(params.RevokeKeyIds, hex.EncodeToString(keyId))
	}
	reply := &sidecarControlDevicesRevokeReply{}
	refusal, err := sidecarRemotePresenceAct(ctx, self.remote, params.Network, sidecarControlMethodDevicesRevokeBegin, params,
		sidecarControlMethodDevicesRevokeFinish, signer, reply)
	var unknown *sidecarControlError
	if errors.As(err, &unknown) && unknown.Code == sidecarControlCodeMethodNotFound {
		reply = &sidecarControlDevicesRevokeReply{}
		err = sidecarCallApart(ctx, self.remote, sidecarControlMethodDevicesRevoke, params, true, reply)
		refusal = nil
	}
	if err != nil {
		return nil, err
	}
	if refusal == nil {
		refusal = reply.Refusal
	}
	outcome := &sidecarRevokeOutcome{position: reply.Position, pending: reply.Pending, stillSignedIn: reply.StillSignedIn}
	if kept := reply.Kept; kept != nil && choice.isKept {
		outcome.kept = &sidecarRevokeKept{hasNotes: kept.Memory, hasSettings: kept.Config, isSaving: kept.Saving, setAgain: kept.SetAgain}
	}
	if reply.ProposalId != "" {
		proposalId, err := hex.DecodeString(idDigitsOf(reply.ProposalId))
		if err != nil {
			return nil, errors.New("the daemon's answer names a proposal id that is no hex")
		}
		outcome.proposalId = proposalId
	}
	return outcome, sidecarDeviceRefusalErrOf(refusal)
}

// See sidecarApprovalsBackend: confirmed, as the person's act in the app's UI, since the daemon keeps the item. A daemon
// from before the method refuses, and the device waits as it did.
func (self *sidecarApprovalsRemoteBackend) openAdmission(ctx context.Context, sidecarId sidecar.Id, memberId sidecar.Id) (sidecar.Id, error) {
	params := &sidecarControlOpenAdmissionParams{SidecarId: newId([16]byte(sidecarId)), MemberId: newId([16]byte(memberId))}
	reply := &sidecarControlOpenAdmissionReply{}
	if err := self.remote.call(ctx, sidecarControlMethodApprovalsOpen, params, true, reply); err != nil {
		return sidecar.Id{}, err
	}
	if reply.ApprovalId == nil {
		return sidecar.Id{}, errors.New("the daemon opened the admission and named no item")
	}
	return sidecar.Id(reply.ApprovalId.id), nil
}

// The channel's name as ur approve prints it, empty where this device signs none.
func sidecarApprovalChannelName(channel protocol.ApprovalChannel) string {
	switch channel {
	case protocol.ApprovalChannel_APPROVAL_CHANNEL_DEVICE:
		return "device"
	case protocol.ApprovalChannel_APPROVAL_CHANNEL_PRESENCE:
		return "presence"
	case protocol.ApprovalChannel_APPROVAL_CHANNEL_UNLOCK:
		return "unlock"
	}
	return ""
}

var (
	_ sidecarApprovalsBackend = (*sidecarApprovalsCoreBackend)(nil)
	_ sidecarApprovalsBackend = (*sidecarApprovalsRemoteBackend)(nil)

	_ sidecarApprovalsWaitingBackend = (*sidecarApprovalsCoreBackend)(nil)
	_ sidecarApprovalsWaitingBackend = (*sidecarApprovalsRemoteBackend)(nil)
)
