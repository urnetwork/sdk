//go:build !ios_extension

// The backend seam behind sdk.Sidecar (D-SDK-2; SDK-M8-02) and the remote backend, which forwards to `ur daemon`'s
// control mode (§5.8) and holds no key, token or state of its own.
//
//	channel   one control session: JSON-RPC 2.0 calls, one at a time, as the daemon answers them. On a desktop it is
//	          the root's DaemonClient on the instance's socket or a sandboxed app's app-group socket
//	          (sidecar_remote_dial.go); on js a host-supplied `ur native-host` port (sidecar_remote_js.go). This file
//	          links no sidecar package, so sdk.wasm shares it and stays under its gate (plan-SDK-small-readings #7)
//	events    a second session holds one long-poll of the daemon's events method open (QD-821), so every event kind of
//	          the core reaches the app in the daemon's order, state among them. The first call takes the ring's cursor,
//	          and status is read after it (subscribe, then read); a gap reads status and emits state, since events
//	          between were lost; a session that ends reads status at once and is dialed again after a backoff that
//	          doubles up to its cap. While the poll answers, its state events move the backend's state and the status
//	          poll stops; while it does not, the poll reads status every StatusPollInterval as before. On js the second
//	          session is the port itself, whose calls take turns
//	state     the daemon's, read by its status method or from its state events and never written here: locked,
//	          unenrolled, offline, online or revoked with its reason, as the daemon's core decided them (D-SDK-14).
//	          With no daemon answering the backend reads offline and starts nothing (R-SDK-9,
//	          plan-SDK-small-readings #9)
//	network   the one the pairing bound (pair's reply), else the daemon's only network, else its first; events of any
//	          other network go nowhere, and one naming a network the last status did not list reads status first
//	generation every status and event names its generation, and one older than the newest this backend took for the
//	          same sidecar_id is dropped, so an answer that crossed a re-pair cannot end the new pairing (D-SDK-14)
//	replies   only the fields this file names are read; nothing else of a reply reaches an app. A refusal's text that
//	          repeats the child's token is replaced before it is surfaced (I-7)
//
// The method names are their owners' (ur daemon's status, CORE-M8-02's pair, BRIDGE-M8-06's forwarding methods,
// QD-821's events), spelled here because the js leg cannot import them; sidecar_remote_test.go holds them equal.

package sdk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// What a Sidecar's calls reach when its core runs in another process: the remote backend. The local backend's calls
// still read the core directly (sidecar.go); folding both behind this one interface is the review phase's.
type sidecarBackend interface {
	// The daemon's sidecar_id for this Sidecar's network, nil before it has one.
	sidecarId() *Id
	// The daemon's state and its reason (§18.5's State), as GetState names them; offline while no daemon answers.
	state() (state string, reason string)
	// The client generation the state belongs to.
	generation() int64
	// Reads the daemon's status now.
	refresh(ctx context.Context) error
	// §5.8's pairing: gives the daemon the child's token, and answers the network and generation it bound.
	pair(ctx context.Context, childJwt string) (*sidecarControlPairReply, error)
	// One control call for a wrapper, the paired network named where the method takes one. confirmed says a person
	// confirmed it in the app's UI (D-CORE-13).
	call(ctx context.Context, method string, params any, confirmed bool, result any) error
	// Ends the control session.
	close()
}

// The pair reply's refusals: another member's child, and the first device of a Team that isn't paid for yet.
const (
	sidecarControlPairRefusedOtherMember = "other_member"
	sidecarControlPairRefusedTeamUnpaid  = "team_unpaid"
)

// The control methods the remote backend calls, as their owners named them.
const (
	sidecarControlMethodStatus            = "status"
	sidecarControlMethodPair              = "pair"
	sidecarControlMethodEnrollment        = "sidecar.enrollment"
	sidecarControlMethodForwardingSetup   = "bridge.forwarding.setup"
	sidecarControlMethodForwardingWitness = "bridge.forwarding.witness"
	// A Community network's pages for the app's VPN component (sidecar_remote_forward_community.go).
	sidecarControlMethodForwardingCommunity = "bridge.forwarding.community"
	sidecarControlMethodEvents              = "events"
)

// The kind of the event that carries a state (§5.4's state kind).
const sidecarControlEventKindState = "state"

// The kinds that say only that a status row's network_start, or its only_device, is another one now.
const (
	sidecarControlEventKindNetworkStart = "network_start"
	sidecarControlEventKindOnlyDevice   = "only_device"
)

// §18.5's states, as the daemon names them.
const (
	sidecarRemoteStateLocked     = "locked"
	sidecarRemoteStateUnenrolled = "unenrolled"
	sidecarRemoteStateOffline    = "offline"
	sidecarRemoteStateOnline     = "online"
	sidecarRemoteStateRevoked    = "revoked"
)

// The one reason a revoked state carries: a SidecarRevoke the daemon's core verified (D-SDK-14).
const sidecarRemoteReasonSigned = "signed"

// What the backend falls to when the daemon answers revoked without its verified reason.
const sidecarRemoteReasonRefused = "refused"

// status's reply, as far as the backend reads it.
type sidecarControlStatus struct {
	// the daemon's release, which is this build's: another is refused at the hello
	Version    string                        `json:"version,omitempty"`
	State      string                        `json:"state"`
	Reason     string                        `json:"reason"`
	Generation int64                         `json:"generation"`
	IdleLocked bool                          `json:"idle_locked"`
	Networks   []sidecarControlNetworkStatus `json:"networks"`
	NoSidecar  string                        `json:"no_sidecar,omitempty"`
	// What else on this computer keeps a readable sign-in (sidecar_daemon_readable_sign_in.go).
	CredentialStores []sidecarControlCredentialStore `json:"credential_stores,omitempty"`
	// Which store holds the daemon's key.
	KeyStore string `json:"key_store,omitempty"`
	// What keeps the daemon from that store: unreached, closed, failed or unknown.
	KeyStoreWait string `json:"key_store_wait,omitempty"`
	// The key store was tried and could not open the keychain, and a pass is set, which would.
	PassOpens bool `json:"pass_opens,omitempty"`
	// How long no other pass is taken, after too many wrong ones.
	PassRetryAfterMs int64 `json:"pass_retry_after_ms,omitempty"`
	// The backend stamps the reply before releasing its control session.
	sequence uint64
}

// Something on this computer that keeps the account's sign-in where other programs read it, in status. ur's own English
// sentence of it stays ur's.
type sidecarControlCredentialStore struct {
	Kind         string `json:"kind"`
	Browser      string `json:"browser,omitempty"`
	Version      string `json:"version,omitempty"`
	CleanVersion string `json:"clean_version,omitempty"`
	Off          bool   `json:"off,omitempty"`
}

// One hosted network in status.
type sidecarControlNetworkStatus struct {
	NetworkId  *Id    `json:"network_id"`
	SidecarId  *Id    `json:"sidecar_id"`
	State      string `json:"state"`
	Reason     string `json:"reason"`
	Generation int64  `json:"generation"`
	// locked by the idle time alone (sidecarRemoteIdle)
	IdleLocked bool `json:"idle_locked"`
	// the old devices a start over kept there (sidecar_start_over_back.go); none from an older daemon
	KeptDevices []*sidecarControlKeptDevice `json:"kept_devices"`
	// how far a new device's check of the network's log is, nil for none (sidecar_team_checking_source.go)
	ConfigChecking *sidecarControlConfigChecking `json:"config_checking,omitempty"`
	// Whether the network has been started, one of SidecarDaemonNetworkStart's, "" while the daemon has not read it.
	NetworkStart string `json:"network_start,omitempty"`
	// The sidecar_id of the device that started it, nil while that is not known.
	NetworkStarter *Id `json:"network_starter,omitempty"`
	// The hash of the recovery code that counts now, in hex, none, or "" while that is not known.
	RecoveryKeyHash string `json:"recovery_key_hash,omitempty"`
	// The hash of a newer one that others still have to sign, in hex, "" for none and from an older daemon.
	RecoveryKeyWaiting string `json:"recovery_key_waiting,omitempty"`
	// When the one that counts was made, in ms since the epoch, 0 for none, where that is not known and from an older daemon.
	RecoveryKeyMadeMs int64 `json:"recovery_key_made_ms,omitempty"`
	// Where the first record would go: hosted, own, or "" while that is not known.
	NetworkStartStore string `json:"network_start_store,omitempty"`
	// What is lost with this computer alone: access, store, or "" for nothing known.
	OnlyDevice string `json:"only_device,omitempty"`
	// The server refused the first record this computer last asked for.
	NetworkStartRefused bool `json:"network_start_refused,omitempty"`
	// why none of them can come back now, "" where one can: the daemon's own word (sidecarDaemonTakeBackRefusal)
	TakeBackState string `json:"take_back_state"`
	// which storage it goes on in after a start over, a SidecarStorageStart* value or ""
	StorageStart string `json:"storage_start,omitempty"`
	// where it stands while it isn't in the network's log, and who can let it in (sidecar_waiting_view_source.go)
	WaitState    string `json:"wait_state,omitempty"`
	WaitBy       string `json:"wait_by,omitempty"`
	WaitRecovers bool   `json:"wait_recovers,omitempty"`
	LogUnread    bool   `json:"log_unread,omitempty"`
	// since when the network's K_sock is overdue to change, unix milliseconds; 0 while it is not
	SocketKeyOverdueSinceMs int64 `json:"socket_key_overdue_since_ms,omitempty"`
}

// One of them: sidecar's DaemonKeptDevice, which a page's build doesn't have.
type sidecarControlKeptDevice struct {
	SidecarId        *Id   `json:"sidecar_id"`
	RetainedAtMillis int64 `json:"retained_at_ms"`
	CodeOpens        bool  `json:"code_opens"`
	PassOpens        bool  `json:"pass_opens"`
	Opens            bool  `json:"opens"`
	SetAside         bool  `json:"set_aside"`
}

type sidecarControlConfigChecking struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
	// since when the network's K_sock is overdue to change, unix milliseconds; 0 while it is not
	SocketKeyOverdueSinceMs int64 `json:"socket_key_overdue_since_ms,omitempty"`
}

// pair's params: the child's token, which the app minted and gives up.
type sidecarControlPairParams struct {
	ChildJwt string `json:"child_jwt"`
}

// pair's reply: no token.
type sidecarControlPairReply struct {
	NetworkId  *Id   `json:"network_id"`
	Generation int64 `json:"generation"`
}

// pair's reply where the daemon took no child: "" where it did.
type sidecarControlPairRefusal struct {
	// sidecarControlPairRefused*
	Refused string `json:"refused"`
}

// bridge.forwarding.setup's params: the component's bridge.ForwardingKeys, encoded, public halves only.
type sidecarControlForwardingSetupParams struct {
	Network                string `json:"network,omitempty"`
	Keys                   []byte `json:"keys"`
	ConfirmAfterRevocation bool   `json:"confirm_after_revocation,omitempty"`
}

// bridge.forwarding.setup's reply: the bridge.ForwardingHandOff, encoded, for the app's VPN component alone.
type sidecarControlForwardingSetupReply struct {
	HandOff []byte `json:"hand_off"`
}

// A network-scoped call's params with nothing else.
type sidecarControlNetworkParams struct {
	Network string `json:"network,omitempty"`
}

// bridge.forwarding.witness's reply.
type sidecarControlForwardingWitnessReply struct {
	// The bridge.AuthPin, encoded.
	Pin       []byte `json:"pin"`
	Witnessed bool   `json:"witnessed"`
	Fork      bool   `json:"fork"`
	// The bridge.AuthPin of the base the daemon's sidecar refused, encoded; absent for any other fork.
	Refused []byte `json:"refused,omitempty"`
	// Why a setup is due, empty when none is.
	SetupDue string `json:"setup_due,omitempty"`
	// The zones the component's names answer under (§12.9), empty before the network's label is known.
	NameZones []string `json:"name_zones,omitempty"`
}

// events's params (QD-821).
type sidecarControlEventsParams struct {
	// The cursor of the last reply taken, empty for none, which answers the current cursor at once.
	After string `json:"after,omitempty"`
	// How long the daemon waits for an event past After, in milliseconds; it caps the wait at its own bound.
	WaitMs int64 `json:"wait_ms,omitempty"`
}

// events's reply.
type sidecarControlEventsReply struct {
	Events []*sidecarControlEvent `json:"events"`
	// Where the next call starts.
	Cursor string `json:"cursor"`
	// The events past After are gone: status says where things stand.
	Gap bool `json:"gap,omitempty"`
}

// One event of the daemon's ring: the root's DaemonEvent, its kind, generation and what §5.4's SidecarEvent carries
// for its kind, with the network and sidecar that raised it. Times are unix milliseconds, zero for none.
type sidecarControlEvent struct {
	LoggedOut         bool                        `json:"logged_out,omitempty"`
	NetworkId         *Id                         `json:"network_id,omitempty"`
	OriginSidecarId   *Id                         `json:"origin_sidecar_id,omitempty"`
	Kind              string                      `json:"kind"`
	Generation        int64                       `json:"generation"`
	State             string                      `json:"state,omitempty"`
	Reason            string                      `json:"reason,omitempty"`
	IdleLocked        bool                        `json:"idle_locked,omitempty"`
	GroupId           *Id                         `json:"group_id,omitempty"`
	SidecarId         *Id                         `json:"sidecar_id,omitempty"`
	RepoId            *Id                         `json:"repo_id,omitempty"`
	RefId             *Id                         `json:"ref_id,omitempty"`
	Path              string                      `json:"path,omitempty"`
	DropId            *Id                         `json:"drop_id,omitempty"`
	DropState         string                      `json:"drop_state,omitempty"`
	NotBeforeMs       int64                       `json:"not_before_ms,omitempty"`
	SearchAlarm       string                      `json:"search_alarm,omitempty"`
	RequestId         *Id                         `json:"request_id,omitempty"`
	Outcome           string                      `json:"outcome,omitempty"`
	SendId            *Id                         `json:"send_id,omitempty"`
	ApprovalId        *Id                         `json:"approval_id,omitempty"`
	HeadAlarm         string                      `json:"head_alarm,omitempty"`
	FirstEvidence     []byte                      `json:"first_evidence,omitempty"`
	SecondEvidence    []byte                      `json:"second_evidence,omitempty"`
	Erasure           *sidecarControlEventErasure `json:"erasure,omitempty"`
	EvsAlarm          string                      `json:"evs_alarm,omitempty"`
	EvsAlarmDetail    string                      `json:"evs_alarm_detail,omitempty"`
	Version           uint64                      `json:"version,omitempty"`
	PushId            *Id                         `json:"push_id,omitempty"`
	Count             int                         `json:"count,omitempty"`
	VerifiedSinceMs   int64                       `json:"verified_since_ms,omitempty"`
	RecordAlarm       string                      `json:"record_alarm,omitempty"`
	BridgeAlarm       string                      `json:"bridge_alarm,omitempty"`
	DnsAlarm          string                      `json:"dns_alarm,omitempty"`
	CtAlarm           string                      `json:"ct_alarm,omitempty"`
	MailReceiverAlarm string                      `json:"mail_receiver_alarm,omitempty"`
	AuthFeatures      string                      `json:"auth_features,omitempty"`
	DisclosureId      string                      `json:"disclosure_id,omitempty"`
	Storage           *sidecarControlEventStorage `json:"storage,omitempty"`
}

// An event's erasure: the root's DaemonEventErasure.
type sidecarControlEventErasure struct {
	ErasureId   *Id    `json:"erasure_id"`
	State       string `json:"state"`
	ObjectsLeft int64  `json:"objects_left,omitempty"`
	BytesLeft   int64  `json:"bytes_left,omitempty"`
	UnreachedMs int64  `json:"unreached_ms,omitempty"`
	NextTryMs   int64  `json:"next_try_ms,omitempty"`
	FinishMs    int64  `json:"finish_ms,omitempty"`
}

// The bound event this ring event stands for, as the local backend's listener gets its core's: what the js leg
// delivers, and on the other legs the same values the dispatch makes from the core event (sidecar_remote.go).
func (self *sidecarControlEvent) boundEvent() *SidecarEvent {
	bound := &SidecarEvent{
		Kind:                self.Kind,
		Generation:          self.Generation,
		State:               self.State,
		Reason:              self.Reason,
		IdleLocked:          self.IdleLocked,
		GroupId:             sidecarControlIdOf(self.GroupId),
		SidecarId:           sidecarControlIdOf(self.SidecarId),
		RepoId:              sidecarControlIdOf(self.RepoId),
		RefId:               sidecarControlIdOf(self.RefId),
		Path:                self.Path,
		DropId:              sidecarControlIdOf(self.DropId),
		DropState:           self.DropState,
		NotBeforeMillis:     self.NotBeforeMs,
		SearchAlarm:         self.SearchAlarm,
		RequestId:           sidecarControlIdOf(self.RequestId),
		Outcome:             self.Outcome,
		SendId:              sidecarControlIdOf(self.SendId),
		ApprovalId:          sidecarControlIdOf(self.ApprovalId),
		HeadAlarm:           self.HeadAlarm,
		FirstEvidence:       sidecarControlBytesOf(self.FirstEvidence),
		SecondEvidence:      sidecarControlBytesOf(self.SecondEvidence),
		EvsAlarm:            self.EvsAlarm,
		EvsAlarmDetail:      self.EvsAlarmDetail,
		Version:             int64(self.Version),
		PushId:              sidecarControlIdOf(self.PushId),
		Count:               int64(self.Count),
		VerifiedSinceMillis: self.VerifiedSinceMs,
		RecordAlarm:         self.RecordAlarm,
		BridgeAlarm:         self.BridgeAlarm,
		DnsAlarm:            self.DnsAlarm,
		CtAlarm:             self.CtAlarm,
		MailReceiverAlarm:   self.MailReceiverAlarm,
		AuthFeatures:        self.AuthFeatures,
		DisclosureId:        self.DisclosureId,
		Storage:             self.Storage.boundStatus(),
	}
	if erasure := self.Erasure; erasure != nil {
		bound.Erasure = &SidecarErasure{
			ErasureId:       sidecarControlIdOf(erasure.ErasureId),
			State:           erasure.State,
			ObjectsLeft:     erasure.ObjectsLeft,
			BytesLeft:       erasure.BytesLeft,
			UnreachedMillis: erasure.UnreachedMs,
			NextTryMillis:   erasure.NextTryMs,
			FinishMillis:    erasure.FinishMs,
		}
	}
	return bound
}

// A copy of id, nil for nil.
func sidecarControlIdOf(id *Id) *Id {
	if id == nil {
		return nil
	}
	return newId(id.id)
}

// A copy, nil for none.
func sidecarControlBytesOf(value []byte) []byte {
	if len(value) == 0 {
		return nil
	}
	return append([]byte{}, value...)
}

// Whether a and b name one id, nil naming none.
func sidecarControlSameId(a *Id, b *Id) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Cmp(b) == 0
}

// The daemon's code for a call that needs a person's confirmation and came without one (D-CORE-13).
const sidecarControlCodeConfirmationRequired = -32001

// The daemon's code for a method that ran past its request timeout. The root's DaemonRpcTimeout carries
// !ios && !android, so phones' builds, which link no daemon client, read the number here.
const sidecarControlCodeTimeout = -32003

// The daemon's FAILED_PRECONDITION, §5.8's network-scoped call with no network to act on.
const sidecarControlCodeFailedPrecondition = -32004

// JSON-RPC's method not found: a daemon from before a method.
const sidecarControlCodeMethodNotFound = -32601

// The daemon's codes for a refusal a screen tells apart (the root's DaemonRpcNotAllowed, DaemonRpcNotAvailable and
// DaemonRpcWaiting): the person or this device may not have it, this device has no such thing, and it waits for another
// of the person's devices.
const (
	sidecarControlCodeNotAllowed   = -32020
	sidecarControlCodeNotAvailable = -32021
	sidecarControlCodeWaiting      = -32022
)

// The daemon's refusal of one call: its JSON-RPC error.
type sidecarControlError struct {
	Code    int
	Message string
	// a fixed id for what an app words itself, "" for none
	Reason string
	// the device the reason is about, by its id, "" for none
	HolderId string
	// how many devices the plan lets connect at once, for the reason that says they are
	// all in use
	Limit int64
	// the disclosure that is to be accepted first, for the reason that asks for one
	DisclosureId string
	// where the daemon's Sidecar is with its start, a sidecarStart* value
	Start string
	// why a program's run did not start, the core's own error, nil for any other
	// refusal
	ProgramRun error
	// why a repository gets no plan of a template, likewise
	TemplateRepository error
	// why a session doesn't go on from an entry that nobody checked, likewise
	SessionUnchecked error
}

// The daemon's message, which it writes knowing a same-user agent may read it.
func (self *sidecarControlError) Error() string {
	return self.Message
}

// Whether err is told, or a daemon's answer in its words.
func sidecarControlErrorIs(err error, told error) bool {
	var control *sidecarControlError
	return errors.Is(err, told) || errors.As(err, &control) && control.Message == told.Error()
}

var (
	// No daemon answers: the backend is offline and starts none (R-SDK-9).
	errSidecarRemoteOffline = errors.New("no ur daemon answers this instance's control socket")
	// The same, for a call that never left: a write whose session ends under it may have been made, and this one was not.
	errSidecarRemoteNotSent = errors.Join(errSidecarRemoteOffline)
	// The Sidecar closed.
	errSidecarRemoteClosed = errors.New("the remote-mode sidecar is closed")
	// A pairing the daemon answered without a network or a generation.
	errSidecarRemotePairReply = errors.New("the daemon answered the pairing with no binding")
	// The daemon's sidecar of the network is another member's, so no pairing of this person's takes.
	errSidecarRemotePairOtherMember = errors.New("the daemon's sidecar of this network is another member's")
	// The network is a Team that isn't paid for yet: the same pairing works once it is.
	errSidecarRemotePairTeamUnpaid = errors.New("this team isn't paid for yet")
	// The daemon accepted the child's binding; the SDK has not observed that identity yet.
	errSidecarRemotePairNotReady   = errors.New("the daemon paired but did not publish its sidecar identity")
	errSidecarRemotePairSuperseded = errors.New("the daemon's pairing was superseded before its identity became visible")
	// A pairing's refusal whose text repeated the child's token.
	errSidecarRemotePairRefused = errors.New("the daemon refused the pairing")
)

// One control session.
type sidecarControlChannel interface {
	// Calls method and decodes its result into result when that is not nil. A daemon's refusal is a
	// *sidecarControlError; any other error means the session is gone.
	call(ctx context.Context, method string, params any, confirmed bool, result any) error
	close()
}

// Opens a control session, or fails when no daemon answers. It never starts one.
type sidecarControlDial func(ctx context.Context) (sidecarControlChannel, error)

// The remote backend's tunables.
type sidecarRemoteSettings struct {
	// How often the backend reads the daemon's status while the Sidecar is open.
	StatusPollInterval time.Duration
	// The bound of one control call, its dial included.
	CallTimeout time.Duration
	// The bound of a pairing, which binds on the server.
	PairTimeout time.Duration
	// How long what the person sends right after an idle lock waits for the daemon's client to come back.
	IdleUseTimeout time.Duration
	// js: the longest reply joined from a native host's chunks, the bound the root's DaemonClient reads a line to.
	AnswerMaxByteCount int64
	// js: how many events wait for the listeners before one is dropped.
	EventQueueSize int
	// How long one events call asks the daemon to wait for an event: 20 s, under the daemon's own cap of 25 s
	// (SidecarLocalSettings.EventWaitTimeout), so a poll answers in the daemon's time. The call's bound is this and
	// CallTimeout together.
	EventWaitTimeout time.Duration
	// The first wait before the events session is dialed or called again after it ended or was refused: 250 ms,
	// doubling at each failure in a row up to EventReconnectMaxTimeout, and back to this once a call answers.
	EventReconnectMinTimeout time.Duration
	// The longest such wait: 10 s, the status poll reading the daemon's state meanwhile.
	EventReconnectMaxTimeout time.Duration
}

// The defaults: a status read every 2 s, 30 s a call, 60 s a pairing, 5 s after an idle lock, a 64 MiB reply, 256 queued
// events, and events polled 20 s at a time and dialed again from 250 ms to 10 s apart.
func defaultSidecarRemoteSettings() *sidecarRemoteSettings {
	return &sidecarRemoteSettings{
		StatusPollInterval:       2 * time.Second,
		CallTimeout:              30 * time.Second,
		PairTimeout:              60 * time.Second,
		IdleUseTimeout:           5 * time.Second,
		AnswerMaxByteCount:       64 * 1024 * 1024,
		EventQueueSize:           256,
		EventWaitTimeout:         20 * time.Second,
		EventReconnectMinTimeout: 250 * time.Millisecond,
		EventReconnectMaxTimeout: 10 * time.Second,
	}
}

// Where the daemon's sidecar stands, as the backend last read it.
type sidecarRemoteStatus struct {
	state      string
	reason     string
	generation int64
	sidecarId  *Id
	// its daemon's keychain was closed by the idle time alone, which reads as offline
	idleLocked bool
}

// Where the daemon's keychain is after its ten idle minutes (DESIGN.md §5.9's auto-lock). They move no state here: what
// an app shows stays, and the next request that somebody asked for opens it.
type sidecarRemoteIdle string

const (
	sidecarRemoteIdleNone   sidecarRemoteIdle = ""
	sidecarRemoteIdleLocked sidecarRemoteIdle = "locked"
	// open again, its client not online yet
	sidecarRemoteIdleResuming sidecarRemoteIdle = "resuming"
)

type sidecarQuietKey struct{}

// The ctx of what nobody asked for, such as a timed look: the daemon takes it for no use of the keychain.
func sidecarQuiet(ctx context.Context) context.Context {
	return context.WithValue(ctx, sidecarQuietKey{}, true)
}

func isSidecarQuiet(ctx context.Context) bool {
	quiet, _ := ctx.Value(sidecarQuietKey{}).(bool)
	return quiet
}

// The remote backend over a control channel. Safe for concurrent use.
type sidecarRemoteBackend struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *sidecarRemoteSettings
	dial     sidecarControlDial
	// called with each change of the state, its reason or its generation that a status read finds; it must not block.
	// fresh marks the first of a sidecar this backend did not follow before (takeFreshWithLock)
	stateChanged func(generation int64, state string, reason string, fresh bool)
	// called with each event of the followed network the events long-poll takes, in order, fresh as above; it must
	// not block
	eventReceived func(event *sidecarControlEvent, fresh bool)
	// nil, or called each time the events long-poll begins or stops answering, which is whether the daemon is there;
	// it must not block. Set before followEvents starts.
	carryChanged func()
	pollDone     chan struct{}
	// closed once followEvents has returned, its session closed
	eventsDone chan struct{}

	// One call at a time, as the daemon answers them. Guards the channel and the status reply sequence.
	callLock            sync.Mutex
	channel             sidecarControlChannel
	channelEpoch        uint64
	statusReplySequence uint64
	// Report one connection edge on the next status call. The desktop app owns no ring.
	statusReached     bool
	statusUnreachable bool

	stateLock sync.Mutex
	status    sidecarRemoteStatus
	// tells of each state event taken
	stateEventMonitor *connect.Monitor
	// under stateLock, idleMonitor telling of each change
	idle        sidecarRemoteIdle
	idleMonitor *connect.Monitor
	// The daemon's answer after something that somebody asked for and that the idle lock stayed shut for, nil for none:
	// its key store was closed meanwhile, or only a pass opens it. With idle locked alone.
	idleShut *sidecarControlStatus
	// a read for idleShut is under way
	idleShutLooks bool
	// the daemon's keys are locked, as it last said, and how often it said so anew
	keysLocked bool
	lockCount  uint64
	// the newest generation taken for status's sidecar_id, from a status or a pairing: nothing older is taken
	generationFloor int64
	// A status read that crosses a pairing or state event must not clear the resulting identity.
	identityRevision uint64
	// The newest accepted control reply. An event refresh can use it when an ordinary read overtakes it.
	acceptedStatus *sidecarControlStatus
	// Events still queued at a reconnect can predate the logout already observed in status.
	loggedOutSidecarId *Id
	// the network the pairing bound, nil before one
	networkId  *Id
	latestPair *sidecarControlPairReply
	// The networks in the last status and its first row, which an unpaired backend follows. Its revision also
	// advances when the first row leaves and returns with the same identity.
	statusNetworkIds    []*Id
	statusFirstNetwork  sidecarControlNetworkStatus
	statusFirstRevision uint64
	// the events long-poll answers, so its state events move the state and status reads by anything else leave it
	eventsCarryState bool
	// the next state or event emitted is the first of a sidecar this backend did not follow before: a pairing moved
	// it to another network's
	freshPending bool
	closed       bool
}

var _ sidecarBackend = (*sidecarRemoteBackend)(nil)

// A backend that dials with dial, offline until its first status. stateChanged and eventReceived may be nil. The
// caller starts run and followEvents.
func newSidecarRemoteBackend(ctx context.Context, dial sidecarControlDial, settings *sidecarRemoteSettings,
	stateChanged func(generation int64, state string, reason string, fresh bool), eventReceived func(event *sidecarControlEvent, fresh bool)) *sidecarRemoteBackend {
	cancelCtx, cancel := context.WithCancel(ctx)
	if stateChanged == nil {
		stateChanged = func(generation int64, state string, reason string, fresh bool) {}
	}
	if eventReceived == nil {
		eventReceived = func(event *sidecarControlEvent, fresh bool) {}
	}
	return &sidecarRemoteBackend{
		ctx:           cancelCtx,
		cancel:        cancel,
		settings:      settings,
		dial:          dial,
		stateChanged:  stateChanged,
		eventReceived: eventReceived,
		pollDone:      make(chan struct{}),
		eventsDone:    make(chan struct{}),
		status:        sidecarRemoteStatus{state: sidecarRemoteStateOffline},
		idleMonitor:   connect.NewMonitor(),

		stateEventMonitor: connect.NewMonitor(),
	}
}

// Notes what the daemon says of its keychain, with the state it says.
func (self *sidecarRemoteBackend) noteIdleWithLock(state string, idleLocked bool) {
	locked := idleLocked || state == sidecarRemoteStateLocked
	if locked && !self.keysLocked {
		self.lockCount++
	}
	self.keysLocked = locked
	switch {
	case idleLocked:
		self.setIdleWithLock(sidecarRemoteIdleLocked)
	case state != sidecarRemoteStateOffline:
		self.setIdleWithLock(sidecarRemoteIdleNone)
	case self.idle != sidecarRemoteIdleNone:
		self.setIdleWithLock(sidecarRemoteIdleResuming)
	}
}

func (self *sidecarRemoteBackend) setIdleWithLock(idle sidecarRemoteIdle) {
	if self.idle != idle {
		self.idle, self.idleShut = idle, nil
		self.idleMonitor.NotifyAll()
	}
}

// How often the daemon's keys have locked, which ends what a person's yes opened there.
func (self *sidecarRemoteBackend) lockCountNow() uint64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lockCount
}

// See idleShut.
func (self *sidecarRemoteBackend) idleShutNow() *sidecarControlStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.idleShut
}

// The person opened the keychain: the daemon's event of it may be a moment behind.
func (self *sidecarRemoteBackend) forgetIdleShut() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.idleShut != nil {
		self.idleShut = nil
		self.idleMonitor.NotifyAll()
	}
}

// Takes a status that the daemon answered after a use: one that still names the idle lock says that the use didn't open it.
func (self *sidecarRemoteBackend) noteUse(reply *sidecarControlStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if row, hosted := self.statusOf(reply, self.networkId); !hosted || !row.idleLocked || self.idle != sidecarRemoteIdleLocked || self.closed {
		return
	}
	told := self.idleShut != nil
	self.idleShut = reply
	if !told {
		self.idleMonitor.NotifyAll()
	}
}

// After a call that somebody asked for: whether the idle lock is still shut, which its answer alone doesn't say. The call
// doesn't wait for it, and nothing is read where the keychain wasn't locked or is known to stay shut.
func (self *sidecarRemoteBackend) lookAfterUse(ctx context.Context, method string, err error) {
	var refusal *sidecarControlError
	if isSidecarQuiet(ctx) || method == sidecarControlMethodStatus || err != nil && !errors.As(err, &refusal) {
		return
	}
	looks := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.idle != sidecarRemoteIdleLocked || self.idleShut != nil || self.idleShutLooks || self.closed {
			return false
		}
		self.idleShutLooks = true
		return true
	}()
	if !looks {
		return
	}
	go connect.HandleError(func() {
		defer func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.idleShutLooks = false
		}()
		if reply, err := self.refreshStatus(sidecarQuiet(self.ctx)); err == nil {
			self.noteUse(reply)
		}
	})
}

func (self *sidecarRemoteBackend) idleNow() sidecarRemoteIdle {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.idle
}

// Waits until done answers for where the keychain is.
func (self *sidecarRemoteBackend) awaitIdle(ctx context.Context, done func(idle sidecarRemoteIdle) bool) error {
	for {
		changed := self.idleMonitor.NotifyChannel()
		if done(self.idleNow()) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-self.ctx.Done():
			return errSidecarRemoteClosed
		case <-changed:
		}
	}
}

// See sidecarViewUser. Each request opens the daemon's keychain by itself, so only what sends waits: for the client,
// and one time only, since after ctx the network itself is what keeps it away.
func (self *sidecarRemoteBackend) use(ctx context.Context, sends bool) {
	if !sends || self.idleNow() == sidecarRemoteIdleNone {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.IdleUseTimeout)
	defer cancel()
	if self.refresh(ctx) != nil {
		return
	}
	// one that stays shut waits for the person, and the call says so
	if self.awaitIdle(ctx, func(idle sidecarRemoteIdle) bool { return idle == sidecarRemoteIdleNone || self.idleShutNow() != nil }) != nil {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.idle == sidecarRemoteIdleResuming {
			self.setIdleWithLock(sidecarRemoteIdleNone)
		}
	}
}

// See sidecarViewUser.
func (self *sidecarRemoteBackend) awaitUse(ctx context.Context) {
	self.awaitIdle(ctx, func(idle sidecarRemoteIdle) bool { return idle != sidecarRemoteIdleLocked })
}

// Reads the daemon's status at once and then every StatusPollInterval until the backend closes, a turn passing while
// the events long-poll carries the state (pollStatus). A read that fails leaves the backend offline, and the next one
// dials again.
func (self *sidecarRemoteBackend) run() {
	defer close(self.pollDone)
	ctx := sidecarQuiet(self.ctx)
	self.refresh(ctx)
	ticker := time.NewTicker(self.settings.StatusPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-ticker.C:
			self.pollStatus(ctx)
		}
	}
}

// One turn of the status poll: a read, unless the events long-poll answers, whose state events stand for it (QD-821).
func (self *sidecarRemoteBackend) pollStatus(ctx context.Context) {
	if self.eventsCarry() {
		return
	}
	self.refresh(ctx)
}

// Whether the events long-poll answers, so its state events carry the state.
func (self *sidecarRemoteBackend) eventsCarry() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.eventsCarryState
}

// Notes whether the events long-poll answers.
func (self *sidecarRemoteBackend) setEventsCarry(carry bool) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		changed := self.eventsCarryState != carry
		self.eventsCarryState = carry
		return changed
	}()
	if changed && self.carryChanged != nil {
		self.carryChanged()
	}
}

// Keeps one events long-poll open on a session of its own until the backend closes (QD-821; see the file's comment):
// takes the cursor and reads status, then hands each event of the followed network to eventReceived in order; reads
// status and emits state after a gap; and after a session that ended or a refusal, reads status at once and calls again
// after a backoff, dialing again where the session ended.
func (self *sidecarRemoteBackend) followEvents() {
	defer close(self.eventsDone)
	ctx := sidecarQuiet(self.ctx)
	var channel sidecarControlChannel
	defer func() {
		if channel != nil {
			channel.close()
		}
		self.setEventsCarry(false)
	}()
	cursor := ""
	failureCount := 0
	for self.ctx.Err() == nil {
		if 0 < failureCount {
			backoff := self.settings.EventReconnectMinTimeout
			for i := 1; i < failureCount && backoff < self.settings.EventReconnectMaxTimeout; i += 1 {
				backoff *= 2
			}
			reconnect := connect.NewPacedReconnect(min(backoff, self.settings.EventReconnectMaxTimeout))
			select {
			case <-self.ctx.Done():
				return
			case <-reconnect.After():
			}
		}
		if channel == nil {
			dialCtx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
			opened, err := self.dial(dialCtx)
			cancel()
			if err != nil {
				failureCount += 1
				continue
			}
			channel = opened
		}
		params := &sidecarControlEventsParams{After: cursor}
		if cursor != "" {
			params.WaitMs = self.settings.EventWaitTimeout.Milliseconds()
		}
		// a reply with no event comes at once only for the cursor, a gap or a daemon that does not wait: the next call
		// waits for this, so none of them turns the loop hot
		paced := connect.NewPacedReconnect(self.settings.EventReconnectMinTimeout)
		reply := &sidecarControlEventsReply{}
		callCtx, cancel := context.WithTimeout(ctx, self.settings.EventWaitTimeout+self.settings.CallTimeout)
		err := channel.call(callCtx, sidecarControlMethodEvents, params, false, reply)
		cancel()
		if err == nil && reply.Cursor == "" {
			// no place to go on from: a broken answer, kept apart from the session
			err = &sidecarControlError{Message: "the daemon's events answer named no cursor"}
		}
		if err != nil {
			var refusal *sidecarControlError
			if !errors.As(err, &refusal) {
				// the session is gone, and with it whatever its answer would have said
				channel.close()
				channel = nil
			}
			if self.ctx.Err() != nil {
				return
			}
			// the poll reads status again, and this reads it now, offline among what it may find
			self.setEventsCarry(false)
			self.refreshFromEvents(ctx, false)
			failureCount += 1
			continue
		}
		failureCount = 0
		switch {
		case cursor == "" || reply.Gap:
			// subscribed, or anew past a gap: status says where things stand, and every event from the cursor on
			// follows it
			gap := cursor != ""
			cursor = reply.Cursor
			self.setEventsCarry(true)
			self.refreshFromEvents(ctx, gap)
		default:
			cursor = reply.Cursor
			self.setEventsCarry(true)
			self.applyEvents(reply.Events)
		}
		if len(reply.Events) == 0 {
			select {
			case <-self.ctx.Done():
				return
			case <-paced.After():
			}
		}
	}
}

// Takes a reply's events in order. Each of the followed network reaches eventReceived, a state one first moving the
// backend's state, and one of an older generation of the same sidecar is dropped (D-SDK-14). One naming a network the
// last status did not list reads status first, once a reply, so the network an enrollment or a pairing just added is
// followed from its first event; one whose news is in status does too, so who hears it finds it in networkRow.
func (self *sidecarRemoteBackend) applyEvents(events []*sidecarControlEvent) {
	refreshed := false
	for _, event := range events {
		if event == nil {
			continue
		}
		inStatus := event.Kind == sidecarControlEventKindNetworkStart || event.Kind == sidecarControlEventKindOnlyDevice
		if !refreshed && (inStatus || !self.knowsNetwork(event.NetworkId)) {
			// for the networks: the state stays the events', unless the read moves the network followed
			refreshed = true
			self.refresh(sidecarQuiet(self.ctx))
		}
		if taken, fresh := self.takeEvent(event); taken {
			self.eventReceived(event, fresh)
		}
	}
}

// Whether networkId is one the last status named or the pairing bound; nil, a sidecar's before enrollment, always is.
func (self *sidecarRemoteBackend) knowsNetwork(networkId *Id) bool {
	if networkId == nil {
		return true
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if sidecarControlSameId(self.networkId, networkId) {
		return true
	}
	for _, statusNetworkId := range self.statusNetworkIds {
		if sidecarControlSameId(statusNetworkId, networkId) {
			return true
		}
	}
	return false
}

// Whether event is the followed network's and not of an older generation of its sidecar, moving the floor, the
// sidecar_id and, for a state event, the state, which it makes read as a status's does, and whether it is the first of
// a sidecar this backend did not follow before. The event's own state is rewritten to match, so a listener and
// GetState agree.
func (self *sidecarRemoteBackend) takeEvent(event *sidecarControlEvent) (bool, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return false, false
	}
	if !sidecarControlSameId(event.NetworkId, self.followedWithLock()) {
		return false, false
	}
	if event.OriginSidecarId != nil && sidecarControlSameId(event.OriginSidecarId, self.loggedOutSidecarId) {
		return false, false
	}
	current := self.status
	sameSidecar := current.sidecarId == nil || event.OriginSidecarId == nil || current.sidecarId.Cmp(event.OriginSidecarId) == 0
	if event.LoggedOut && event.Kind == sidecarControlEventKindState && event.State == sidecarRemoteStateUnenrolled {
		if !sameSidecar || event.Generation < self.generationFloor {
			return false, false
		}
		self.loggedOutSidecarId = sidecarControlIdOf(event.OriginSidecarId)
		if self.loggedOutSidecarId == nil {
			self.loggedOutSidecarId = current.sidecarId
		}
		self.status = sidecarRemoteStatus{state: sidecarRemoteStateUnenrolled}
		self.generationFloor = 0
		self.identityRevision++
		event.Generation = 0
		return true, self.takeFreshWithLock(true)
	}
	if sameSidecar && event.Generation < self.generationFloor {
		return false, false
	}
	if !sameSidecar || current.sidecarId == nil {
		self.status.sidecarId = sidecarControlIdOf(event.OriginSidecarId)
	}
	if !sameSidecar || self.generationFloor < event.Generation {
		self.generationFloor = event.Generation
	}
	if event.Kind == sidecarControlEventKindState {
		self.identityRevision++
		self.noteIdleWithLock(event.State, event.IdleLocked)
		if event.IdleLocked {
			return false, false
		}
		event.State, event.Reason = sidecarRemoteStateOf(event.State, event.Reason)
		self.status.state, self.status.reason, self.status.generation = event.State, event.Reason, event.Generation
		self.stateEventMonitor.NotifyAll()
	}
	return true, self.takeFreshWithLock(!sameSidecar)
}

// The network this backend follows: the pairing's, else the first the last status named, nil for none.
func (self *sidecarRemoteBackend) followedWithLock() *Id {
	if self.networkId != nil {
		return self.networkId
	}
	return self.statusFirstNetwork.NetworkId
}

// Whether what is emitted now is the first of a sidecar this backend did not follow before: another sidecar_id than
// the one it followed (changed), or the first since a pairing moved it to another network's. Taking it clears the
// pairing's mark.
func (self *sidecarRemoteBackend) takeFreshWithLock(changed bool) bool {
	fresh := changed || self.freshPending
	self.freshPending = false
	return fresh
}

// A state and reason as this sdk reads them: a state it does not know reads offline, a daemon that runs no sidecar
// among them, and revoked without the reason only a verified SidecarRevoke carries reads unenrolled(refused), since
// nothing but signed means revoked (D-SDK-14).
func sidecarRemoteStateOf(state string, reason string) (string, string) {
	switch state {
	case sidecarRemoteStateLocked, sidecarRemoteStateUnenrolled, sidecarRemoteStateOffline, sidecarRemoteStateOnline:
		return state, reason
	case sidecarRemoteStateRevoked:
		if reason != sidecarRemoteReasonSigned {
			return sidecarRemoteStateUnenrolled, sidecarRemoteReasonRefused
		}
		return state, reason
	}
	return sidecarRemoteStateOffline, ""
}

// See sidecarBackend.
func (self *sidecarRemoteBackend) sidecarId() *Id {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.status.sidecarId
}

// See sidecarBackend.
func (self *sidecarRemoteBackend) state() (string, string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.status.state, self.status.reason
}

// See sidecarBackend.
func (self *sidecarRemoteBackend) generation() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.status.generation
}

// The network the pairing bound, as a control call's network argument: empty before a pairing, so the daemon picks by
// §5.8's rule.
func (self *sidecarRemoteBackend) network() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.networkId == nil {
		return ""
	}
	return self.networkId.String()
}

// See sidecarBackend. While the events long-poll carries the state, a read from here moves the sidecar_id and the
// networks and leaves the state to the events, so an answer that crossed an event cannot undo it. One at a generation
// that no event has told of yet, as right after a pairing, is newer than all of them and moves the state too, unless it
// says unenrolled: the daemon names its keychain's generation there, while its client is still the one before (QD-797).
func (self *sidecarRemoteBackend) refresh(ctx context.Context) error {
	_, err := self.refreshStatus(ctx)
	return err
}

// refresh, with the daemon's whole answer, which says more than the state this backend keeps of it.
func (self *sidecarRemoteBackend) refreshStatus(ctx context.Context) (*sidecarControlStatus, error) {
	revision := self.revision()
	reply := &sidecarControlStatus{}
	if err := self.callBounded(ctx, self.settings.CallTimeout, sidecarControlMethodStatus, nil, false, reply); err != nil {
		return nil, err
	}
	self.applyStatusAt(reply, false, false, revision)
	if !isSidecarQuiet(ctx) {
		self.noteUse(reply)
	}
	return reply, nil
}

// A status read by the events long-poll, between its calls, so no event of its own crosses it: it moves the state as
// a read with no long-poll does, and with always it emits the state even unchanged, as after a gap, whose lost events
// may have moved it and back.
func (self *sidecarRemoteBackend) refreshFromEvents(ctx context.Context, always bool) error {
	for {
		revision := self.revision()
		reply := &sidecarControlStatus{}
		if err := self.callBounded(ctx, self.settings.CallTimeout, sidecarControlMethodStatus, nil, false, reply); err != nil {
			return err
		}
		if self.applyStatusAt(reply, true, always, revision) {
			return nil
		}
		// another read named the sidecar meanwhile and left the state to this one: no later event would bring it
	}
}

// See sidecarBackend.
func (self *sidecarRemoteBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.callBounded(ctx, self.settings.CallTimeout, method, params, confirmed, result)
}

// A control session of a wrapper's own, for a long poll held open apart from the calls, whose one session it would
// otherwise hold (support.watch, sidecar_support_conversation.go). The caller closes it. Fails when no daemon answers.
func (self *sidecarRemoteBackend) dialOwn(ctx context.Context) (sidecarControlChannel, error) {
	if self.ctx.Err() != nil {
		return nil, errSidecarRemoteClosed
	}
	return self.dial(ctx)
}

// One call to the daemon with a session of its own and no bound, for an act that waits for a person or for work with
// times of its own: the shared session answers nothing else meanwhile, and ends at its bound. A session that ends before
// the answer, as at a daemon's restart, reads offline, as the shared one's does, and one that the app's own Close ended
// reads closed; a daemon's refusal is its own. A backend that opens no session of its own takes the shared one's.
func sidecarCallApart(ctx context.Context, remote sidecarBackend, method string, params any, confirmed bool, result any) error {
	return sidecarCallsApart(ctx, remote, func(call sidecarControlCall) error {
		return call(ctx, method, params, confirmed, result)
	})
}

// One call to the daemon, as a backend's and a control session's are.
type sidecarControlCall func(ctx context.Context, method string, params any, confirmed bool, result any) error

// See sidecarCallApart: work's calls, one after another, on one session of their own, which the daemon holds an act of
// several calls to. The session ends with work.
func sidecarCallsApart(ctx context.Context, remote sidecarBackend, work func(call sidecarControlCall) error) error {
	dialer, ok := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ok {
		return work(remote.call)
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return sidecarSessionEndedErr(remote, err)
	}
	defer channel.close()
	return work(func(ctx context.Context, method string, params any, confirmed bool, result any) error {
		err := channel.call(ctx, method, params, confirmed, result)
		var refusal *sidecarControlError
		if err == nil || errors.As(err, &refusal) {
			return err
		}
		return sidecarSessionEndedErr(remote, err)
	})
}

// What a call answers whose own control session did not open or ended before the answer, with err, no refusal of the
// daemon's: offline, or closed once the app's own Close ended it, since the daemon may answer still.
func sidecarSessionEndedErr(remote sidecarBackend, err error) error {
	if own, ok := remote.(*sidecarRemoteBackend); ok && own.ctx.Err() != nil {
		return errSidecarRemoteClosed
	}
	return errors.Join(errSidecarRemoteOffline, err)
}

// One call within timeout, dialing a session when none is open. A session that fails is dropped and the backend reads
// offline, so the next call dials again; a daemon's refusal keeps the session.
func (self *sidecarRemoteBackend) callBounded(ctx context.Context, timeout time.Duration, method string, params any, confirmed bool, result any) error {
	return self.callBoundedThen(ctx, timeout, method, params, confirmed, result, nil)
}

// An app's connection edge on the control socket. Older daemons ignore these optional status fields.
type sidecarAppStatusParams struct {
	AppReached    bool `json:"app_reached,omitempty"`
	AppWasOffline bool `json:"app_was_offline,omitempty"`
}

// Runs onAnswer under the same call lock after the daemon accepts the request.
func (self *sidecarRemoteBackend) callBoundedThen(ctx context.Context, timeout time.Duration, method string, params any, confirmed bool, result any, onAnswer func() error) error {
	return self.callBoundedWhile(ctx, timeout, method, params, confirmed, result, nil, onAnswer)
}

// A held UI can require the exact original session before sending. The
// condition runs under the call lock, before any attempt to reconnect.
func (self *sidecarRemoteBackend) callBoundedWhile(ctx context.Context, timeout time.Duration, method string, params any, confirmed bool, result any, beforeSend func() error, onAnswer func() error) error {
	err := self.callInTurn(ctx, timeout, method, params, confirmed, result, beforeSend, onAnswer)
	self.lookAfterUse(ctx, method, err)
	return err
}

// callBoundedWhile's call.
func (self *sidecarRemoteBackend) callInTurn(ctx context.Context, timeout time.Duration, method string, params any, confirmed bool, result any, beforeSend func() error, onAnswer func() error) error {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// a close ends a call in flight
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()

	self.callLock.Lock()
	defer self.callLock.Unlock()
	if self.ctx.Err() != nil {
		return errSidecarRemoteClosed
	}
	// A caller's budget includes its turn in the queue. It must not send an already
	// canceled request or disturb the healthy session used by the call ahead of it.
	if err := callCtx.Err(); err != nil {
		return err
	}
	if beforeSend != nil {
		if err := beforeSend(); err != nil {
			return err
		}
	}
	if self.channel == nil {
		channel, err := self.dial(callCtx)
		if err != nil {
			self.statusUnreachable = true
			self.applyOffline()
			return errors.Join(errSidecarRemoteNotSent, err)
		}
		self.channel = channel
		self.channelEpoch++
	}
	// Keep status reads passive. No extra request, credential or diagnostic text crosses the session.
	report := method == sidecarControlMethodStatus && params == nil && (!self.statusReached || self.statusUnreachable)
	if report {
		params = &sidecarAppStatusParams{AppReached: true, AppWasOffline: self.statusUnreachable}
	}
	err := self.channel.call(callCtx, method, params, confirmed, result)
	if err == nil {
		if report {
			self.statusReached, self.statusUnreachable = true, false
		}
		if status, ok := result.(*sidecarControlStatus); method == sidecarControlMethodStatus && ok {
			self.statusReplySequence++
			status.sequence = self.statusReplySequence
		}
		if onAnswer != nil {
			return onAnswer()
		}
		return nil
	}
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		// here too, since a source may answer with what it has, or make another error of it
		sidecarViewStartOf(ctx).note(refusal)
		return refusal
	}
	self.channel.close()
	self.channel = nil
	if self.ctx.Err() != nil {
		return errSidecarRemoteClosed
	}
	self.statusUnreachable = true
	self.applyOffline()
	return errors.Join(errSidecarRemoteOffline, err)
}

// See sidecarBackend. The token is in the request alone: the reply names the binding, and a refusal that repeats it is
// replaced.
func (self *sidecarRemoteBackend) pair(ctx context.Context, childJwt string) (*sidecarControlPairReply, error) {
	if childJwt == "" {
		return nil, errors.New("a pairing needs the child's token")
	}
	answer := &struct {
		sidecarControlPairReply
		sidecarControlPairRefusal
	}{}
	reply := &answer.sidecarControlPairReply
	err := self.callBoundedThen(
		ctx, self.settings.PairTimeout, sidecarControlMethodPair, &sidecarControlPairParams{ChildJwt: childJwt}, true, answer,
		func() error {
			if answer.Refused == sidecarControlPairRefusedOtherMember {
				return errSidecarRemotePairOtherMember
			}
			if answer.Refused == sidecarControlPairRefusedTeamUnpaid {
				return errSidecarRemotePairTeamUnpaid
			}
			if reply.NetworkId == nil || reply.Generation <= 0 {
				return errSidecarRemotePairReply
			}
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.latestPair = reply
			self.identityRevision++
			if !sidecarControlSameId(self.networkId, reply.NetworkId) {
				// The paired network's first event replaces the previously followed network's state.
				self.networkId = reply.NetworkId
				self.status.sidecarId = nil
				self.generationFloor = reply.Generation
				self.freshPending = true
			} else if self.generationFloor < reply.Generation {
				self.generationFloor = reply.Generation
			}
			return nil
		},
	)
	if err != nil {
		if strings.Contains(err.Error(), childJwt) {
			return nil, errSidecarRemotePairRefused
		}
		return nil, err
	}
	return reply, nil
}

// Pair replies from the keychain. Its exact identity may appear in status after the reply, and its client later still:
// until the daemon has moved to that, its status says unenrolled beside the new generation, of the client that the
// pairing replaced or of the sign-in it had none of. Its next state event has status read again at once.
// Use a separate read-only session so other local control calls cannot delay cancellation.
func (self *sidecarRemoteBackend) waitForPairIdentity(ctx context.Context, pair *sidecarControlPairReply, sidecarId *Id) error {
	waitError := func(err error) error {
		if self.ctx.Err() != nil {
			return errSidecarRemoteClosed
		}
		if cause := ctx.Err(); cause != nil {
			err = cause
		}
		return errors.Join(errSidecarRemotePairNotReady, err)
	}
	if _, _, err := self.pairIdentityState(pair, sidecarId); err != nil {
		return err
	}
	channel, err := self.dialOwn(ctx)
	if err != nil {
		return waitError(err)
	}
	defer channel.close()
	poll := time.NewTicker(self.settings.StatusPollInterval)
	defer poll.Stop()
	for {
		moved := self.stateEventMonitor.NotifyChannel()
		revision, _, err := self.pairIdentityState(pair, sidecarId)
		if err != nil {
			return err
		}
		status := &sidecarControlStatus{}
		if err := channel.call(ctx, sidecarControlMethodStatus, nil, false, status); err != nil {
			return waitError(err)
		}
		observed, hosted := self.statusOf(status, pair.NetworkId)
		match := status.NoSidecar == "" && hosted && sidecarControlSameId(observed.sidecarId, sidecarId)
		if match && observed.generation > pair.Generation {
			return errSidecarRemotePairSuperseded
		}
		state, _ := sidecarRemoteStateOf(observed.state, observed.reason)
		if match && observed.generation == pair.Generation && state != sidecarRemoteStateUnenrolled {
			self.applyStatusAt(status, false, false, revision)
			_, ready, err := self.pairIdentityState(pair, sidecarId)
			if err != nil {
				return err
			}
			if ready {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return waitError(ctx.Err())
		case <-moved:
		case <-poll.C:
		}
	}
}

// Captures a revision only while this Pair still owns the selected network, and whether this backend is at the pair's
// sidecar and generation, enrolled. What opens once the pairing ended belongs to that enrollment: at the one before, a
// view would be over with the new client's first event, and at none it would be over from the start.
func (self *sidecarRemoteBackend) pairIdentityState(pair *sidecarControlPairReply, sidecarId *Id) (uint64, bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return 0, false, errSidecarRemoteClosed
	}
	if self.latestPair != pair || !sidecarControlSameId(self.networkId, pair.NetworkId) ||
		self.generationFloor > pair.Generation || sidecarControlSameId(self.loggedOutSidecarId, sidecarId) {
		return 0, false, errSidecarRemotePairSuperseded
	}
	ready := sidecarControlSameId(self.status.sidecarId, sidecarId) && self.status.generation == pair.Generation &&
		self.status.state != sidecarRemoteStateUnenrolled
	return self.identityRevision, ready, nil
}

// Relays forwarding's setup for the app's VPN component (§18.6; BRIDGE-M8-06): the component's public keys out and
// the hand-off back, both as their encoded messages. confirmAfterRevocation carries the person's confirmation in the
// app's UI of setting forwarding up again after another signer's revocation.
func (self *sidecarRemoteBackend) forwardingSetup(ctx context.Context, keys []byte, confirmAfterRevocation bool) ([]byte, error) {
	reply := &sidecarControlForwardingSetupReply{}
	params := &sidecarControlForwardingSetupParams{Network: self.network(), Keys: keys, ConfirmAfterRevocation: confirmAfterRevocation}
	if err := self.call(ctx, sidecarControlMethodForwardingSetup, params, confirmAfterRevocation, reply); err != nil {
		return nil, err
	}
	if len(reply.HandOff) == 0 {
		return nil, errors.New("the daemon answered forwarding's setup with no hand-off")
	}
	return reply.HandOff, nil
}

// Relays forwarding's witness hint (§18.6): the daemon's pin, whether it is the witnessed one, a fork, and why a setup
// is due.
func (self *sidecarRemoteBackend) forwardingWitness(ctx context.Context) (*sidecarControlForwardingWitnessReply, error) {
	reply := &sidecarControlForwardingWitnessReply{}
	if err := self.call(ctx, sidecarControlMethodForwardingWitness, &sidecarControlNetworkParams{Network: self.network()}, false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarBackend. A call in flight ends, the session closes and the status reads stop.
func (self *sidecarRemoteBackend) close() {
	alreadyClosed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return true
		}
		self.closed = true
		return false
	}()
	if alreadyClosed {
		return
	}
	self.cancel()
	self.callLock.Lock()
	defer self.callLock.Unlock()
	if self.channel != nil {
		self.channel.close()
		self.channel = nil
	}
}

// The row of reply this backend follows: the paired network's, unenrolled when the daemon hosts it no longer; before
// a pairing the daemon's only network, else its first, which the reply's own fields name.
func (self *sidecarRemoteBackend) statusOf(reply *sidecarControlStatus, networkId *Id) (sidecarRemoteStatus, bool) {
	rowStatus := func(row *sidecarControlNetworkStatus) sidecarRemoteStatus {
		status := sidecarRemoteStatus{state: row.State, reason: row.Reason, generation: row.Generation, sidecarId: row.SidecarId}
		if row.IdleLocked {
			status.state, status.reason, status.idleLocked = sidecarRemoteStateOffline, "", true
		}
		return status
	}
	if networkId != nil {
		for i := range reply.Networks {
			if row := &reply.Networks[i]; row.NetworkId != nil && row.NetworkId.Cmp(networkId) == 0 {
				return rowStatus(row), true
			}
		}
		return sidecarRemoteStatus{state: sidecarRemoteStateUnenrolled}, false
	}
	if len(reply.Networks) == 1 {
		return rowStatus(&reply.Networks[0]), true
	}
	return rowStatus(&sidecarControlNetworkStatus{
		State: reply.State, Reason: reply.Reason, Generation: reply.Generation, IdleLocked: reply.IdleLocked,
	}), true
}

// The followed network's row in the last status, as the daemon sent it, but for a state an event moved since; false
// where the last status named none.
func (self *sidecarRemoteBackend) networkRow() (sidecarControlNetworkStatus, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	networkId := self.followedWithLock()
	if self.acceptedStatus == nil || networkId == nil {
		return sidecarControlNetworkStatus{}, false
	}
	for i := range self.acceptedStatus.Networks {
		if row := &self.acceptedStatus.Networks[i]; sidecarControlSameId(row.NetworkId, networkId) {
			return *row, true
		}
	}
	return sidecarControlNetworkStatus{}, false
}

// Which pairing or state event was current when a status request started.
func (self *sidecarRemoteBackend) revision() uint64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.identityRevision
}

// Applies an authoritative response for the same selection that issued the request. False where that selection changed
// meanwhile, so that nothing of reply was looked at.
func (self *sidecarRemoteBackend) applyStatusAt(reply *sidecarControlStatus, fromEvents bool, always bool, revision uint64) bool {
	fresh, same := false, true
	emitted, next := func() (bool, sidecarRemoteStatus) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return false, self.status
		}
		if revision != self.identityRevision {
			same = false
			return false, self.status
		}
		if accepted := self.acceptedStatus; accepted != nil && reply.sequence != 0 && reply.sequence <= accepted.sequence {
			if !fromEvents || reply.sequence == accepted.sequence {
				return false, self.status
			}
			// An event refresh still supplies state. The newer ordinary read may have deferred it.
			reply = accepted
		}
		// A daemon with no running core cannot report which enrollments still exist.
		if reply.NoSidecar != "" {
			self.setIdleWithLock(sidecarRemoteIdleNone)
			if reply.sequence != 0 {
				self.acceptedStatus = reply
			}
			if self.status.state != sidecarRemoteStateOffline || self.status.reason != "" {
				self.status.state, self.status.reason = sidecarRemoteStateOffline, ""
				self.identityRevision++
			} else if !always {
				return false, self.status
			}
			fresh = self.takeFreshWithLock(false)
			return true, self.status
		}
		next, hosted := self.statusOf(reply, self.networkId)
		var first sidecarControlNetworkStatus
		if len(reply.Networks) != 0 {
			first = reply.Networks[0]
		}
		previous := self.statusFirstNetwork
		firstNetworkSame := sidecarControlSameId(previous.NetworkId, first.NetworkId)
		firstSidecarSame := sidecarControlSameId(previous.SidecarId, first.SidecarId)
		sameNetwork := self.networkId != nil || firstNetworkSame
		current := self.status
		sameSidecar := sameNetwork && (current.sidecarId == nil || next.sidecarId == nil || current.sidecarId.Cmp(next.sidecarId) == 0)
		generation := next.generation
		observedSidecarId := next.sidecarId
		if self.networkId == nil && first.NetworkId != nil {
			generation = first.Generation
			observedSidecarId = first.SidecarId
			if previous.SidecarId != nil && first.SidecarId != nil {
				sameSidecar = firstNetworkSame && firstSidecarSame
			}
			if firstNetworkSame && firstSidecarSame && generation < previous.Generation {
				return false, current
			}
		}
		// A status row can still name the removed identity while the daemon finishes detaching its sidecar.
		if observedSidecarId != nil && sidecarControlSameId(observedSidecarId, self.loggedOutSidecarId) {
			return false, self.status
		}
		// After a paired logout, the daemon may still list the old generation without its sidecar_id.
		if self.networkId != nil && self.generationFloor == 0 && next.sidecarId == nil && next.generation > 0 {
			return false, self.status
		}
		if hosted && sameSidecar && generation < self.generationFloor {
			return false, current
		}
		if reply.sequence != 0 {
			self.acceptedStatus = reply
		}
		self.statusNetworkIds = nil
		for i := range reply.Networks {
			if networkId := reply.Networks[i].NetworkId; networkId != nil {
				self.statusNetworkIds = append(self.statusNetworkIds, networkId)
			}
		}
		if !firstNetworkSame || !firstSidecarSame || previous.Generation != first.Generation {
			self.statusFirstRevision++
		}
		self.statusFirstNetwork = first
		next.state, next.reason = sidecarRemoteStateOf(next.state, next.reason)
		if !hosted {
			self.setIdleWithLock(sidecarRemoteIdleNone)
			if current.sidecarId != nil {
				self.loggedOutSidecarId = current.sidecarId
			}
			self.generationFloor = 0
			self.status = next
			changed := current.sidecarId != nil || current.state != next.state || current.generation != 0 || current.reason != ""
			if changed {
				self.identityRevision++
			}
			fresh = self.takeFreshWithLock(changed)
			return changed || always, next
		}
		if sameSidecar && next.sidecarId == nil {
			next.sidecarId = current.sidecarId
		}
		if self.eventsCarryState && !fromEvents && sameNetwork &&
			(next.generation == current.generation || next.state == sidecarRemoteStateUnenrolled) {
			// the events move the state of the generation that this backend is at, and end it; this read names the
			// sidecar alone
			if !sidecarControlSameId(current.sidecarId, next.sidecarId) {
				self.identityRevision++
			}
			self.status.sidecarId = next.sidecarId
			return false, self.status
		}
		self.generationFloor = generation
		self.noteIdleWithLock(next.state, next.idleLocked)
		if next.idleLocked && sameSidecar && current.state == sidecarRemoteStateOnline {
			next.state = current.state
		}
		self.status = next
		changed := next.state != current.state || next.reason != current.reason || next.generation != current.generation || !sidecarControlSameId(current.sidecarId, next.sidecarId)
		if changed {
			self.identityRevision++
		}
		emitted := always || changed
		if emitted {
			fresh = self.takeFreshWithLock(!sameSidecar)
		}
		return emitted, next
	}()
	if emitted {
		self.stateChanged(next.generation, next.state, next.reason, fresh)
	}
	return same
}

// No daemon answers: offline, the sidecar_id and generation kept for when one does. While the events long-poll
// answers, the daemon does, and a call that failed on the other session leaves the state as the events have it.
func (self *sidecarRemoteBackend) applyOffline() {
	fresh := false
	changed, next := func() (bool, sidecarRemoteStatus) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.eventsCarryState || self.status.state == sidecarRemoteStateOffline {
			return false, self.status
		}
		self.status.state, self.status.reason = sidecarRemoteStateOffline, ""
		self.setIdleWithLock(sidecarRemoteIdleNone)
		fresh = self.takeFreshWithLock(false)
		return true, self.status
	}()
	if changed {
		self.stateChanged(next.generation, next.state, next.reason, fresh)
	}
}
