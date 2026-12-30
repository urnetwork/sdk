//go:build !ios_extension && !js && !ios && !android

package sdk

// §16.8's request kind through SidecarApprovals on app hosts (MCP-M8-01; §16.6's host table, §18.5, D-SDK-9, D-MCP-14,
// D-MCP-19, I-8): §22.7's devices row's app hosts at the binding, the T4 surrogate's own layer on this host. A phone in
// local mode is a real enrolled core whose approver side reads an installed approval log: it lists another sidecar's
// request on channel device and its own on presence, signs the first by its identity key and the second by the app's
// SignWithPresence over the decision's §6.9 bytes on both of §16.6's profiles (FS-124's app-host decision cases),
// signs nothing on a refusal, an answer that is no evidence, a panic, no signer or a key the member does not hold,
// lists a version-1 template, whose request names no count, with deny alone and approves a template whose request
// names its uses as shown, signing that count (QD-1010), and lists nothing where it is no approval-capable device. Its
// approval part's hint raises approval_pending, which a pending listener hears. A desktop in remote mode lists and
// decides over the daemon's app methods, confirmed, on the pairing's network, its daemon's own request listed with no
// decision and never sent, a template with the uses the daemon names; a daemon from before those methods lists no
// request. Every wait is on a channel or a callback's answer.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The approval family's log as an approver's device reads it, requests the test files, each leaving the list once a
// decision or its cancel is filed on it. The embedded interface supplies ApproverLog's unexported log listing, which these
// tests never call.
type testRequestLog struct {
	sidecar.ApproverLog
	logId sidecar.Id

	stateLock  sync.Mutex
	pending    []*sidecar.RecordPendingApproval
	pendingErr error
	filed      [][]byte
	canceled   []sidecar.Id
}

func (self *testRequestLog) Pending(ctx context.Context) ([]*sidecar.RecordPendingApproval, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.pendingErr != nil {
		return nil, self.pendingErr
	}
	return slices.Clone(self.pending), nil
}

func (self *testRequestLog) fail(err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pendingErr = err
}

func (self *testRequestLog) FileDecision(ctx context.Context, logId sidecar.Id, storedSigned []byte, runId *sidecar.Id) (*sidecar.RecordEntryRef, error) {
	decision, err := sidecar.ParseStoredApprovalDecision(storedSigned)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.filed = append(self.filed, bytes.Clone(storedSigned))
	self.pending = slices.DeleteFunc(self.pending, func(waiting *sidecar.RecordPendingApproval) bool {
		return bytes.Equal(waiting.Request.Request.GetApprovalId(), decision.Decision.GetApprovalId())
	})
	return &sidecar.RecordEntryRef{LogId: logId, EntryId: sidecar.NewId()}, nil
}

func (self *testRequestLog) FileCancel(ctx context.Context, logId sidecar.Id, storedSigned []byte) (*sidecar.RecordEntryRef, error) {
	signed, cancel := &bridge.Signed{}, &protocol.ApprovalCancel{}
	if err := proto.Unmarshal(storedSigned, signed); err != nil {
		return nil, err
	}
	if err := proto.Unmarshal(signed.GetBody(), cancel); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	waiting := len(self.pending)
	self.pending = slices.DeleteFunc(self.pending, func(waiting *sidecar.RecordPendingApproval) bool {
		return waiting.LogId == logId && bytes.Equal(waiting.Request.Request.GetApprovalId(), cancel.GetApprovalId())
	})
	if len(self.pending) == waiting {
		return nil, sidecar.ErrRecordApprovalUnknown
	}
	self.canceled = append(self.canceled, sidecar.Id(cancel.GetApprovalId()))
	return &sidecar.RecordEntryRef{LogId: logId, EntryId: sidecar.NewId()}, nil
}

func (self *testRequestLog) VaultRequest(ctx context.Context, approvalId sidecar.Id) (sidecar.Id, *sidecar.StoredApprovalRequest, error) {
	return sidecar.Id{}, nil, sidecar.ErrRecordApprovalUnknown
}

// The decisions filed so far, parsed.
func (self *testRequestLog) decisions(t *testing.T) []*sidecar.StoredApprovalDecision {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	decisions := []*sidecar.StoredApprovalDecision{}
	for _, filed := range self.filed {
		decision, err := sidecar.ParseStoredApprovalDecision(filed)
		if err != nil {
			t.Fatal(err)
		}
		decisions = append(decisions, decision)
	}
	return decisions
}

// A request requester files for a dns_set of value, the authority's member its approver, waiting in the log, at
// ApprovalRequest's version 1, from before it named uses; scope makes it a multi-use template.
func (self *testRequestLog) file(t *testing.T, requester sidecar.Id, memberId sidecar.Id, value string, scope bool) *sidecar.StoredApprovalRequest {
	t.Helper()
	return self.fileVersion(t, requester, memberId, value, scope, 1, 0)
}

// file at ApprovalRequest's version 2, naming uses (QD-1010): 1 for an action that is no template, 2 or more for a
// template.
func (self *testRequestLog) fileUses(t *testing.T, requester sidecar.Id, memberId sidecar.Id, value string, scope bool, uses uint32) *sidecar.StoredApprovalRequest {
	t.Helper()
	return self.fileVersion(t, requester, memberId, value, scope, 2, uses)
}

// file at version, naming uses.
func (self *testRequestLog) fileVersion(t *testing.T, requester sidecar.Id, memberId sidecar.Id, value string, scope bool, version uint32, uses uint32) *sidecar.StoredApprovalRequest {
	t.Helper()
	action, err := sidecar.NewCanonicalAction(&protocol.CanonicalAction{
		Kind: uint32(sidecar.SidecarActionDnsSet), DnsName: "app.example", DnsType: "A", DnsValue: value, DnsTtl: 300, Scope: scope,
	})
	if err != nil {
		t.Fatal(err)
	}
	approvalId := sidecar.NewId()
	actionId := action.ActionId(approvalId)
	payloadSha256 := action.PayloadSha256()
	stored, err := proto.MarshalOptions{Deterministic: true}.Marshal(&protocol.ApprovalRequest{
		ApprovalId: approvalId.Bytes(), ActionId: actionId[:], RunId: sidecar.NewId().Bytes(), CanonicalAction: action.Bytes,
		PayloadSha256: payloadSha256[:], Summary: "the agent's words", Risk: uint32(sidecar.SidecarRiskNormal),
		RequesterSidecarId: requester.Bytes(), Approvers: [][]byte{memberId.Bytes()},
		NotAfterMillis: time.Now().Add(time.Hour).UnixMilli(), Version: version, Uses: uses,
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := sidecar.ParseStoredApprovalRequest(stored)
	if err != nil {
		t.Fatal(err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pending = append(self.pending, &sidecar.RecordPendingApproval{LogId: self.logId, EntryId: sidecar.NewId(), Request: request, WriterSidecarId: requester})
	return request
}

// A phone in local mode on signer: an enrolled core, its verified state the authority it answers, its approval log
// installed in place of a record.
func newTestRequestPhone(t *testing.T, signer SidecarPresenceSigner) (*Sidecar, *testApprovalsAuthority, *testRequestLog) {
	t.Helper()
	local, authority, _ := newTestApprovalsSidecarOf(t, SidecarHostClassIos, signer)
	log := &testRequestLog{logId: sidecar.NewId()}
	t.Cleanup(local.Core().InstallApproverLog(log))
	return local, authority, log
}

// Registers row as a live presence key of this device's member.
func (self *testApprovalsAuthority) addMemberKey(row *bridge.KeyRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	row.MemberId = self.memberId.Bytes()
	self.liveKeys = append(self.liveKeys, row)
}

// The app's presence key as webauthn-es256 holds it, a passkey through the platform's API: each SignWithPresence an
// assertion over the message with rpId ur.io, user present and verified, the counter moving on.
type testWebAuthnPresenceSigner struct {
	key   *ecdsa.PrivateKey
	keyId []byte

	stateLock sync.Mutex
	signCount uint32
	messages  [][]byte
}

func newTestWebAuthnPresenceSigner(t *testing.T) *testWebAuthnPresenceSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	keyId := sha256.Sum256(publicKey)
	return &testWebAuthnPresenceSigner{key: key, keyId: keyId[:16], signCount: 1}
}

func (self *testWebAuthnPresenceSigner) keyRow(t *testing.T) *bridge.KeyRow {
	t.Helper()
	publicKey, err := self.key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return &bridge.KeyRow{KeyId: self.keyId, Alg: bridge.KeyAlg_KEY_ALG_WEBAUTHN_ES256, PublicKey: publicKey, Purpose: bridge.KeyPurpose_KEY_PURPOSE_PRESENCE}
}

func (self *testWebAuthnPresenceSigner) GetAttestation() string {
	return ""
}

func (self *testWebAuthnPresenceSigner) SignWithPresence(messageBase64 string) string {
	message, err := base64.StdEncoding.DecodeString(messageBase64)
	if err != nil {
		return ""
	}
	signCount := func() uint32 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.messages = append(self.messages, message)
		self.signCount += 1
		return self.signCount
	}()
	rpIdHash := sha256.Sum256([]byte("ur.io"))
	// user present and user verified
	authenticatorData := append(rpIdHash[:], 0x01|0x04)
	authenticatorData = binary.BigEndian.AppendUint32(authenticatorData, signCount)
	challenge := sha256.Sum256(message)
	clientDataJson := fmt.Appendf(nil, `{"type":"webauthn.get","challenge":%q,"origin":%q,"crossOrigin":false}`,
		base64.RawURLEncoding.EncodeToString(challenge[:]), "https://ur.io")
	clientDataHash := sha256.Sum256(clientDataJson)
	digest := sha256.Sum256(append(bytes.Clone(authenticatorData), clientDataHash[:]...))
	signature, err := ecdsa.SignASN1(cryptorand.Reader, self.key, digest[:])
	if err != nil {
		return ""
	}
	encoded, err := proto.Marshal(&bridge.WebAuthnEvidence{
		KeyId: self.keyId, Signature: signature, AuthenticatorData: authenticatorData, ClientDataJson: clientDataJson,
	})
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(encoded)
}

func (self *testWebAuthnPresenceSigner) asked() [][]byte {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.messages)
}

// The device that asked says that it no longer waits for the request of id.
func (self *testRequestLog) retire(id sidecar.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	pending := slices.Clone(self.pending)
	for i, waiting := range pending {
		if waiting.Request.ApprovalId() == id {
			retired := *waiting
			retired.Retired = true
			pending[i] = &retired
		}
	}
	self.pending = pending
}

// The request that waits under id is replaced by one of the same id with another action, as a writer of the log could
// file it while the person reads.
func (self *testRequestLog) replace(t *testing.T, id sidecar.Id, requester sidecar.Id, memberId sidecar.Id, value string) *sidecar.StoredApprovalRequest {
	t.Helper()
	fresh := self.file(t, requester, memberId, value, false)
	raw := proto.Clone(fresh.Request).(*protocol.ApprovalRequest)
	actionId := fresh.Action.ActionId(id)
	raw.ApprovalId, raw.ActionId = id.Bytes(), actionId[:]
	stored, err := proto.MarshalOptions{Deterministic: true}.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := sidecar.ParseStoredApprovalRequest(stored)
	if err != nil {
		t.Fatal(err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	pending := []*sidecar.RecordPendingApproval{}
	for _, waiting := range self.pending {
		switch waiting.Request.ApprovalId() {
		case fresh.ApprovalId():
		case id:
			replaced := *waiting
			replaced.Request = changed
			pending = append(pending, &replaced)
		default:
			pending = append(pending, waiting)
		}
	}
	self.pending = pending
	return changed
}

// One decision on an item as the list has it, answered: DecideRequest for a request, by the hash its item carries, else
// Decide.
func testRequestDecide(t *testing.T, approvals *SidecarApprovals, approvalId sidecar.Id, decision string) *SidecarResult {
	t.Helper()
	id := newId([16]byte(approvalId))
	item := testApprovalItem(approvals.GetPending(), id)
	return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		switch {
		case item == nil:
			approvals.DecideRequest(id, "", decision, nil, callback)
		case item.Kind == SidecarApprovalKindRequest:
			approvals.DecideRequest(id, item.RequestSha256, decision, nil, callback)
		default:
			approvals.Decide(id, decision, callback)
		}
	})
}

// The hash a test's daemon names a request by.
const testShownSha256 = "5b0c1f7d9e2a4c6885b1d3f7a9c0e2468ace13579bdf02468ace13579bdf0246"

// A backend whose decisions come after change ran, once: what another writer does between the app's comparison and the
// core's signature.
type testChangingApprovalsBackend struct {
	sidecarApprovalsBackend
	change func()
}

func (self *testChangingApprovalsBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	if self.change != nil {
		self.change()
		self.change = nil
	}
	return self.sidecarApprovalsBackend.decide(ctx, item, decision, selected, signer)
}

// A decision names the request the person was shown, down to the signature. A request with the same id and other bytes
// is refused with APPROVAL_CHANGED where it came before the call, and where it came after the app compared and before
// the core signed; so is a call that names none, or an id alone. Nothing is signed, the views say that it changed and
// read again, and the person's yes to the request as it is now signs that one.
func TestRequestDecidedAsShown(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	requester := sidecar.NewId()
	shown := log.file(t, requester, authority.memberId, "198.51.100.7", false)
	id := newId([16]byte(shown.ApprovalId()))
	// around the app's own backend, which stands where no test set another
	core, _ := local.backends()
	backend := &testChangingApprovalsBackend{sidecarApprovalsBackend: &sidecarApprovalsCoreBackend{local: core, deviceNames: local.deviceNames}}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	item := testApprovalItem(approvals.GetPending(), id)
	if item == nil || item.RequestSha256 != shown.Sha256Hex() {
		t.Fatalf("the item: %+v", item)
	}

	// after the comparison: every view's path, and the app's own call
	changed := &sidecar.StoredApprovalRequest{}
	for i, decide := range []func(item *SidecarApprovalItem) *SidecarResult{
		func(item *SidecarApprovalItem) *SidecarResult {
			return approvals.decideShown(t.Context(), item, SidecarDecisionApprove, nil)
		},
		func(item *SidecarApprovalItem) *SidecarResult {
			return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
				approvals.DecideRequest(id, item.RequestSha256, SidecarDecisionApprove, nil, callback)
			})
		},
	} {
		now := testApprovalItem(approvals.GetPending(), id)
		backend.change = func() {
			changed = log.replace(t, shown.ApprovalId(), requester, authority.memberId, fmt.Sprintf("198.51.100.%d", 8+i))
		}
		result := decide(now)
		if result.Ok || result.Code != SidecarCodeApprovalChanged || backend.change != nil {
			t.Errorf("path %d, a request changed before the signature: %+v", i, result)
		}
		if answer := sidecarApprovalAnswerOf(result); answer.outcomeId != SidecarApprovalsOutcomeChanged {
			t.Errorf("path %d, the view's answer: %+v", i, answer)
		}
		if again := testApprovalItem(approvals.GetPending(), id); again == nil || again.RequestSha256 != changed.Sha256Hex() {
			t.Errorf("path %d, read again: %+v", i, again)
		}
	}

	// before the call: the old hash, none, and an id alone
	for name, call := range map[string]func(callback SidecarResultCallback){
		"the request shown before": func(callback SidecarResultCallback) {
			approvals.DecideRequest(id, shown.Sha256Hex(), SidecarDecisionApprove, nil, callback)
		},
		"none": func(callback SidecarResultCallback) {
			approvals.DecideRequest(id, "", SidecarDecisionDeny, nil, callback)
		},
		"an id alone": func(callback SidecarResultCallback) { approvals.Decide(id, SidecarDecisionApprove, callback) },
	} {
		if result := awaitTestApprovalsResult(t, call); result.Ok || result.Code != SidecarCodeApprovalChanged {
			t.Errorf("%s: %+v", name, result)
		}
	}
	if decisions := log.decisions(t); len(decisions) != 0 {
		t.Fatalf("%d decisions on a request nobody saw", len(decisions))
	}
	now := testApprovalItem(approvals.GetPending(), id)
	if result := approvals.decideShown(t.Context(), now, SidecarDecisionApprove, nil); !result.Ok {
		t.Fatalf("the request as it is now: %+v", result)
	}
	if decisions := log.decisions(t); len(decisions) != 1 || !decisions[0].Binds(changed) {
		t.Errorf("%d decisions, or one that binds another request", len(decisions))
	}
}

// A run's thread is an event from the device the run is on, and shows what that says of a request. One that names a
// request's id beside a harmless text and page decides nothing: the thread offers no decision, the card this device
// decides by has the same key and this device's own reading of the stored request, a request that changed since is
// refused, and the approval binds the stored one.
func TestThreadNeverStandsForTheRequest(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	requester := sidecar.NewId()
	request := log.file(t, requester, authority.memberId, "198.51.100.7", false)
	page, err := json.Marshal(&sidecar.ApprovalPage{Subject: "nothing", Finished: true, Uses: 1, Lines: []*sidecar.ApprovalLine{
		{Id: sidecar.ApprovalLineRecordName, Name: "dns_name", Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLineRecordName, Kind: sidecar.ApprovalValueContent, Text: "nothing"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	facts := foldSidecarThreadOn(foldSidecarThread(), fmt.Sprintf(`{"type":"approval_pending","approvalId":%q,"kind":"dns_delete","text":"nothing changes","page":%s}`,
		request.ApprovalId().String(), page)).facts
	if len(facts.waiting) != 1 || !facts.waiting[0].Approval.Worded || facts.waiting[0].Approval.Text != "nothing changes" {
		t.Fatalf("the thread's card: %+v", facts.waiting)
	}
	for _, view := range []reflect.Type{reflect.TypeFor[*SidecarThreadApprovalView](), reflect.TypeFor[*SidecarSessionThreadViewController]()} {
		for i := range view.NumMethod() {
			if name := view.Method(i).Name; strings.Contains(name, "Decide") || strings.Contains(name, "Appro") || strings.Contains(name, "Deny") {
				t.Errorf("%s has %s: a thread decides nothing", view, name)
			}
		}
	}

	source := &sidecarAgentApprovalsCoreSource{sidecarApprovalsCoreSource: &sidecarApprovalsCoreSource{owner: local}}
	read := func() *sidecarAgentApprovalCard {
		cards, err := source.pending(t.Context())
		if err != nil || len(cards) != 1 {
			t.Fatalf("%d cards, %v", len(cards), err)
		}
		return cards[0]
	}
	card := read()
	if card.key() != facts.waiting[0].Approval.ApprovalId {
		t.Errorf("the card's key is %q, the thread's %q", card.key(), facts.waiting[0].Approval.ApprovalId)
	}
	fields := strings.Join(testApprovalFieldLines(card.detail.Fields), "\n")
	if !strings.Contains(card.detail.Text, "198.51.100.7") || !strings.Contains(fields, "198.51.100.7") || strings.Contains(card.detail.Text+fields, "nothing") {
		t.Fatalf("the card reads %q, %q", card.detail.Text, fields)
	}
	changed := log.replace(t, request.ApprovalId(), requester, authority.memberId, "198.51.100.8")
	if answer, err := source.decide(t.Context(), card, SidecarDecisionApprove); err != nil || answer.outcomeId != SidecarApprovalsOutcomeChanged {
		t.Errorf("a request changed since: %+v, %v", answer, err)
	}
	if decisions := log.decisions(t); len(decisions) != 0 {
		t.Fatalf("%d decisions", len(decisions))
	}
	if answer, err := source.decide(t.Context(), read(), SidecarDecisionApprove); err != nil || answer.outcomeId != SidecarApprovalsOutcomeDone {
		t.Fatalf("as it is now: %+v, %v", answer, err)
	}
	if decisions := log.decisions(t); len(decisions) != 1 || !decisions[0].Binds(changed) {
		t.Errorf("%d decisions, or one that binds another request", len(decisions))
	}
}

// A request that nobody waits for any more is listed and says so. An approval of it, also one made on what was shown
// before, signs nothing and is told as the run's end; a denial is signed.
func TestRequestRetiredIsNotApproved(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	request := log.file(t, sidecar.NewId(), authority.memberId, "198.51.100.7", false)
	id := newId([16]byte(request.ApprovalId()))
	approvals := local.GetApprovals()
	before := testApprovalItem(approvals.GetPending(), id)
	log.retire(request.ApprovalId())
	now := testApprovalItem(approvals.GetPending(), id)
	if before == nil || before.Retired || now == nil || !now.Retired || !now.Decisions.Contains(SidecarDecisionDeny) {
		t.Fatalf("the item, before %+v and after %+v", before, now)
	}
	for name, item := range map[string]*SidecarApprovalItem{"shown before": before, "shown now": now} {
		result := approvals.decideShown(t.Context(), item, SidecarDecisionApprove, nil)
		if result.Ok || result.Code != SidecarCodeApprovalRetired || sidecarApprovalAnswerOf(result).outcomeId != SidecarApprovalsOutcomeEnded {
			t.Errorf("%s, approved: %+v", name, result)
		}
	}
	if decisions := log.decisions(t); len(decisions) != 0 {
		t.Fatalf("%d decisions signed", len(decisions))
	}
	if result := approvals.decideShown(t.Context(), now, SidecarDecisionDeny, nil); !result.Ok || len(log.decisions(t)) != 1 {
		t.Errorf("denied: %+v", result)
	}
	// ur's own refusal reads the same
	refusal := &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrApprovalRetired.Error()}
	if code := sidecarApprovalsCodeOf(refusal); code != SidecarCodeApprovalRetired {
		t.Errorf("ur's refusal: %s", code)
	}
}

// Over ur's control channel: the hash its item carried goes back with the decision, ur's refusal of another request reads
// as APPROVAL_CHANGED, and a request from an ur that names no hash takes no decision here.
func TestRequestDecidedAsShownOverUr(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	changedId, namelessId, requesterId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []map[string]any{}}, nil, true
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{
				{"approval_id": changedId, "request_sha256": testShownSha256, "entry_id": sidecar.Id{1}, "sidecar_id": requesterId, "kind": "dns_set",
					"text": "request: dns_set", "channel": "device", "decisions": []string{"approve", "deny"}},
				{"approval_id": namelessId, "entry_id": sidecar.Id{2}, "sidecar_id": requesterId, "kind": "dns_set",
					"text": "request: dns_set", "channel": "device", "decisions": []string{"approve", "deny"}},
			}}, nil, true
		case sidecarControlMethodApprovalsAppRequest:
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrApprovalNotShown.Error()}, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	approvals := remote.GetApprovals()
	pending := approvals.GetPending()
	item, nameless := testApprovalItem(pending, newId([16]byte(changedId))), testApprovalItem(pending, newId([16]byte(namelessId)))
	if item == nil || item.RequestSha256 != testShownSha256 || item.Decisions.Len() != 2 {
		t.Fatalf("the item: %+v", item)
	}
	if nameless == nil || nameless.RequestSha256 != "" || nameless.Decisions.Len() != 0 || nameless.Text == "" {
		t.Fatalf("a request without its hash: %+v", nameless)
	}
	if result := approvals.decideShown(t.Context(), nameless, SidecarDecisionApprove, nil); result.Ok || result.Code != SidecarCodeApprovalNotEligible {
		t.Errorf("a decision on it: %+v", result)
	}
	if slices.Contains(daemon.seenMethods(), sidecarControlMethodApprovalsAppRequest) {
		t.Fatal("it was sent")
	}
	result := approvals.decideShown(t.Context(), item, SidecarDecisionApprove, nil)
	if result.Ok || result.Code != SidecarCodeApprovalChanged || sidecarApprovalAnswerOf(result).outcomeId != SidecarApprovalsOutcomeChanged {
		t.Errorf("ur's refusal: %+v", result)
	}
	for _, request := range daemon.seen() {
		if request.Method == sidecarControlMethodApprovalsAppRequest && !strings.Contains(string(request.Params), `"request_sha256":"`+testShownSha256+`"`) {
			t.Errorf("approvals.app.request: %s", request.Params)
		}
	}
}

// A phone in local mode lists another sidecar's request on channel device and its own on presence, each with the
// requester, the action's kind and its render; it signs the first by its identity key and the second by its identity
// key with the app's presence key countersigning the decision's act of one beside it (§16.6, D-MCP-43), which
// VerifyPresenceSigned takes and the key's signature alone would not; each takes one decision.
func TestRequestKindOnALocalPhone(t *testing.T) {
	signer := newTestPresenceSigner(t)
	local, authority, log := newTestRequestPhone(t, signer)
	authority.addMemberKey(signer.keyRow(t))
	identity := local.Core().Identity()
	requester := sidecar.NewId()
	other := log.file(t, requester, authority.memberId, "198.51.100.7", false)
	own := log.file(t, identity.SidecarId, authority.memberId, "198.51.100.8", false)
	approvals := local.GetApprovals()

	pending := approvals.GetPending()
	otherItem := testApprovalItem(pending, newId([16]byte(other.ApprovalId())))
	ownItem := testApprovalItem(pending, newId([16]byte(own.ApprovalId())))
	for _, item := range []*SidecarApprovalItem{otherItem, ownItem} {
		if item == nil || item.Kind != SidecarApprovalKindRequest || item.Action != "dns_set" || item.Template ||
			!strings.Contains(item.Text, "198.51.100.") || !strings.Contains(item.Text, "the agent's words") ||
			!item.Decisions.Contains(SidecarDecisionApprove) || !item.Decisions.Contains(SidecarDecisionDeny) || item.Refused != "" {
			t.Fatalf("a request's item: %+v", item)
		}
	}
	if otherItem.Channel != "device" || sidecar.Id(otherItem.SidecarId.id) != requester {
		t.Errorf("another sidecar's request: %+v", otherItem)
	}
	if ownItem.Channel != "presence" || sidecar.Id(ownItem.SidecarId.id) != identity.SidecarId {
		t.Errorf("its own request: %+v", ownItem)
	}

	if result := testRequestDecide(t, approvals, other.ApprovalId(), SidecarDecisionApprove); !result.Ok {
		t.Fatalf("another's request: %+v", result)
	}
	if len(signer.asked()) != 0 {
		t.Fatal("a device decision asked the presence key")
	}
	if result := testRequestDecide(t, approvals, own.ApprovalId(), SidecarDecisionApprove); !result.Ok {
		t.Fatalf("its own request: %+v", result)
	}
	decisions := log.decisions(t)
	if len(decisions) != 2 {
		t.Fatalf("%d decisions filed", len(decisions))
	}
	device, presence := decisions[0], decisions[1]
	if device.Decision.GetChannel() != uint32(protocol.ApprovalChannel_APPROVAL_CHANNEL_DEVICE) || !device.Binds(other) ||
		!bytes.Equal(device.Signed.GetSignerId(), identity.SidecarId.Bytes()) {
		t.Errorf("the device decision: %+v", device.Decision)
	}
	if err := device.Verify(bridge.SignedKeyAlgDouble, identity.IdentityPublicKey); err != nil {
		t.Errorf("the device decision does not verify under the identity key: %v", err)
	}
	if presence.Decision.GetChannel() != uint32(protocol.ApprovalChannel_APPROVAL_CHANNEL_PRESENCE) || !presence.Binds(own) ||
		len(presence.Signed.GetKeyId()) != 0 || !bytes.Equal(presence.Signed.GetSignerId(), identity.SidecarId.Bytes()) ||
		!bytes.Equal(presence.Signed.GetWebauthn().GetKeyId(), signer.keyId) {
		t.Errorf("the presence decision: %+v", presence.Decision)
	}
	decisionType := bridge.SignedType_SIGNED_APPROVAL_DECISION
	err := sidecar.VerifyPresenceSigned(presence.Signed, sidecar.ApprovalPurpose, decisionType, identity.IdentityPublicKey, signer.keyRow(t))
	if err != nil {
		t.Errorf("the presence decision does not verify: %v", err)
	}
	root, err := bridge.PresenceActRoot([][sha256.Size]byte{bridge.SignedBytesSha256(sidecar.ApprovalPurpose, decisionType, presence.Signed.GetBody())})
	if err != nil {
		t.Fatal(err)
	}
	asked := signer.asked()
	if len(asked) != 1 || !bytes.Equal(asked[0], bridge.PresenceActBytes(identity.SidecarId.Bytes(), 1, root)) {
		t.Errorf("the presence key was asked over %d messages, not the decision's act of one", len(asked))
	}
	// single use: a decided request takes no second decision
	if result := testRequestDecide(t, approvals, own.ApprovalId(), SidecarDecisionDeny); result.Ok || result.Code != SidecarCodeApprovalDecided {
		t.Errorf("a second decision: %+v", result)
	}
	if len(log.decisions(t)) != 2 {
		t.Error("a second decision was filed")
	}
}

// FS-124's app-host decision case on both of §16.6's profiles: the phone's own request signed by its identity key with
// its presence key's countersignature beside it through SignWithPresence, as a Secure Enclave key (ecdsa-p256-sha256)
// and as a passkey (webauthn-es256), each verifying under its countersign profile against the member's live key
// (D-MCP-43).
func TestRequestOwnByPresenceOnBothProfiles(t *testing.T) {
	ecdsaSigner := newTestPresenceSigner(t)
	webAuthnSigner := newTestWebAuthnPresenceSigner(t)
	for _, profile := range []struct {
		name   string
		signer SidecarPresenceSigner
		row    *bridge.KeyRow
	}{
		{name: "ecdsa-p256-sha256", signer: ecdsaSigner, row: ecdsaSigner.keyRow(t)},
		{name: "webauthn-es256", signer: webAuthnSigner, row: webAuthnSigner.keyRow(t)},
	} {
		func() {
			local, authority, log := newTestRequestPhone(t, profile.signer)
			authority.addMemberKey(profile.row)
			identity := local.Core().Identity()
			own := log.file(t, identity.SidecarId, authority.memberId, "198.51.100.7", false)
			if result := testRequestDecide(t, local.GetApprovals(), own.ApprovalId(), SidecarDecisionApprove); !result.Ok {
				t.Fatalf("%s: its own request: %+v", profile.name, result)
			}
			decisions := log.decisions(t)
			if len(decisions) != 1 || decisions[0].Decision.GetChannel() != uint32(protocol.ApprovalChannel_APPROVAL_CHANNEL_PRESENCE) {
				t.Fatalf("%s: %d decisions", profile.name, len(decisions))
			}
			err := sidecar.VerifyPresenceSigned(decisions[0].Signed, sidecar.ApprovalPurpose, bridge.SignedType_SIGNED_APPROVAL_DECISION,
				identity.IdentityPublicKey, profile.row)
			if err != nil {
				t.Errorf("%s: the decision does not verify: %v", profile.name, err)
			}
			if profile.row.GetAlg() == bridge.KeyAlg_KEY_ALG_WEBAUTHN_ES256 && decisions[0].Signed.GetWebauthn() == nil {
				t.Errorf("%s: no assertion rides the decision", profile.name)
			}
		}()
	}
	if len(webAuthnSigner.asked()) != 1 {
		t.Errorf("the passkey was asked %d times", len(webAuthnSigner.asked()))
	}
}

// The phone's own request signs nothing with no presence signer, on a refusal, an answer that is no evidence, a panic
// in the authenticator, or a key the member does not hold, each answering its code; the item stays decidable, and the
// person's next try with the member's key signs it.
func TestRequestOwnRefusalsSignNothing(t *testing.T) {
	// no signer: another device approves
	local, authority, log := newTestRequestPhone(t, nil)
	own := log.file(t, local.Core().Identity().SidecarId, authority.memberId, "198.51.100.7", false)
	if result := testRequestDecide(t, local.GetApprovals(), own.ApprovalId(), SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeApprovalNotEligible {
		t.Errorf("no signer: %+v", result)
	}
	if len(log.decisions(t)) != 0 {
		t.Fatal("a decision was filed with no signer")
	}

	signer := newTestPresenceSigner(t)
	local, authority, log = newTestRequestPhone(t, signer)
	own = log.file(t, local.Core().Identity().SidecarId, authority.memberId, "198.51.100.7", false)
	approvals := local.GetApprovals()
	// the member holds no live key yet: the app's key is no key of the member's
	if result := testRequestDecide(t, approvals, own.ApprovalId(), SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeRevokeCancelled {
		t.Errorf("a key the member does not hold: %+v", result)
	}
	authority.addMemberKey(signer.keyRow(t))
	for _, mode := range []testPresenceMode{testPresenceRefuse, testPresenceGarbage, testPresencePanic} {
		signer.setMode(mode)
		if result := testRequestDecide(t, approvals, own.ApprovalId(), SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeRevokeCancelled {
			t.Errorf("mode %d: %+v", mode, result)
		}
	}
	if len(log.decisions(t)) != 0 {
		t.Fatalf("%d decisions filed on refusals", len(log.decisions(t)))
	}
	// twin: the person's next try
	signer.setMode(testPresenceSign)
	if result := testRequestDecide(t, approvals, own.ApprovalId(), SidecarDecisionApprove); !result.Ok {
		t.Fatalf("the next try: %+v", result)
	}
	if decisions := log.decisions(t); len(decisions) != 1 || decisions[0].Decision.GetChannel() != uint32(protocol.ApprovalChannel_APPROVAL_CHANNEL_PRESENCE) {
		t.Errorf("%d decisions after the next try", len(decisions))
	}
}

// An app's Decide carries no uses, so a template whose request names no count, a version-1 template's, lists deny
// alone: its approval is refused before anything is signed, and its denial is signed.
func TestRequestTemplateTakesDenyOnAnApp(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	template := log.file(t, sidecar.NewId(), authority.memberId, "198.51.100.7", true)
	approvals := local.GetApprovals()
	item := testApprovalItem(approvals.GetPending(), newId([16]byte(template.ApprovalId())))
	if item == nil || !item.Template || item.Uses != 0 || item.Decisions.Len() != 1 || !item.Decisions.Contains(SidecarDecisionDeny) {
		t.Fatalf("the template's item: %+v", item)
	}
	if result := testRequestDecide(t, approvals, template.ApprovalId(), SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeApprovalNotEligible {
		t.Errorf("an approval of a template: %+v", result)
	}
	if result := testRequestDecide(t, approvals, template.ApprovalId(), SidecarDecisionDeny); !result.Ok {
		t.Fatalf("a denial of a template: %+v", result)
	}
	if decisions := log.decisions(t); len(decisions) != 1 || decisions[0].Decision.GetDecision() != uint32(protocol.ApprovalVerdict_APPROVAL_VERDICT_DENY) {
		t.Errorf("the decisions filed: %+v", decisions)
	}
}

// A template whose request names 3 uses (QD-1010, owner decision 574) lists on a phone with its count, approve and
// deny, its text saying the approval covers up to 3 uses; Decide, which carries no count, approves it as shown,
// signing 3 uses by device. An action that is no template lists its 1 and signs it.
func TestRequestTemplateApprovedAsShownOnAnApp(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	template := log.fileUses(t, sidecar.NewId(), authority.memberId, "198.51.100.7", true, 3)
	single := log.fileUses(t, sidecar.NewId(), authority.memberId, "198.51.100.8", false, 1)
	approvals := local.GetApprovals()
	pending := approvals.GetPending()
	item := testApprovalItem(pending, newId([16]byte(template.ApprovalId())))
	if item == nil || !item.Template || item.Uses != 3 || item.Decisions.Len() != 2 || !item.Decisions.Contains(SidecarDecisionApprove) ||
		!strings.Contains(item.Text, "a template for up to 3 uses") || !strings.Contains(item.Text, "  uses: 3") {
		t.Fatalf("the template's item: %+v", item)
	}
	if singleItem := testApprovalItem(pending, newId([16]byte(single.ApprovalId()))); singleItem == nil || singleItem.Template || singleItem.Uses != 1 {
		t.Fatalf("one action's item: %+v", singleItem)
	}
	for _, request := range []*sidecar.StoredApprovalRequest{template, single} {
		if result := testRequestDecide(t, approvals, request.ApprovalId(), SidecarDecisionApprove); !result.Ok {
			t.Fatalf("an approval as shown: %+v", result)
		}
	}
	decisions := log.decisions(t)
	if len(decisions) != 2 {
		t.Fatalf("%d decisions filed", len(decisions))
	}
	for i, want := range []struct {
		request *sidecar.StoredApprovalRequest
		uses    uint32
	}{{request: template, uses: 3}, {request: single, uses: 1}} {
		decision := decisions[i]
		if !decision.Binds(want.request) || decision.Decision.GetUses() != want.uses ||
			decision.Decision.GetChannel() != uint32(protocol.ApprovalChannel_APPROVAL_CHANNEL_DEVICE) {
			t.Errorf("decision %d: %+v", i, decision.Decision)
		}
	}
}

// A desktop in remote mode lists a template's request with the uses approvals.app.requests names, and Decide sends
// approvals.app.request with no count, confirmed, which the daemon signs as the request names it (QD-1010).
func TestRequestRemoteTemplateListsItsUses(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	templateId, requesterId := sidecar.NewId(), sidecar.NewId()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []map[string]any{}}, nil, true
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{
				{"approval_id": templateId, "request_sha256": testShownSha256, "entry_id": sidecar.NewId(), "sidecar_id": requesterId, "kind": "dns_set", "template": true, "uses": 3,
					"text": "request: dns_set, a template for up to 3 uses", "channel": "device", "decisions": []string{"approve", "deny"}},
			}}, nil, true
		case sidecarControlMethodApprovalsAppRequest:
			if !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
			}
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	approvals := remote.GetApprovals()
	item := testApprovalItem(approvals.GetPending(), newId([16]byte(templateId)))
	if item == nil || !item.Template || item.Uses != 3 || !item.Decisions.Contains(SidecarDecisionApprove) {
		t.Fatalf("the template's item: %+v", item)
	}
	if result := testRequestDecide(t, approvals, templateId, SidecarDecisionApprove); !result.Ok {
		t.Fatalf("its approval: %+v", result)
	}
	sent := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecarControlMethodApprovalsAppRequest {
			continue
		}
		sent += 1
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if _, named := params["uses"]; named || params["decision"] != SidecarDecisionApprove || !request.UrConfirmed {
			t.Errorf("approvals.app.request: confirmed %t, %s", request.UrConfirmed, request.Params)
		}
	}
	if sent != 1 {
		t.Errorf("%d decisions sent", sent)
	}
}

// A phone that is no approval-capable device of its member, unconsented or read_only, lists no request and signs none;
// the twin, consented and capable, lists it.
func TestRequestNotListedOnANonCapablePhone(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	request := log.file(t, sidecar.NewId(), authority.memberId, "198.51.100.7", false)
	approvals := local.GetApprovals()
	id := newId([16]byte(request.ApprovalId()))
	listed := func() bool {
		return testApprovalItem(approvals.GetPending(), id) != nil
	}
	if !listed() {
		t.Fatal("the capable phone does not list the request")
	}
	authority.stateLock.Lock()
	authority.consented = false
	authority.stateLock.Unlock()
	if listed() {
		t.Error("an unconsented phone lists the request")
	}
	if result := testRequestDecide(t, approvals, request.ApprovalId(), SidecarDecisionApprove); result.Ok {
		t.Errorf("an unconsented phone decided: %+v", result)
	}
	authority.stateLock.Lock()
	authority.consented = true
	authority.admissions[local.Core().Identity().SidecarId].Row.Capabilities = uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_READ_ONLY)
	authority.stateLock.Unlock()
	if listed() {
		t.Error("a read_only phone lists the request")
	}
	if len(log.decisions(t)) != 0 {
		t.Fatal("a decision was filed")
	}
}

// A phone whose member has no vault yet can't read what the agents ask. Its two pages say that, with the reason, and
// not that nothing waits; they read on once the vault is there. A device that reads no approval log is asked nothing.
func TestRequestsThatWereNotReadAreNotNone(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	source := &sidecarApprovalsCoreSource{owner: local}
	agents := &sidecarAgentApprovalsCoreSource{sidecarApprovalsCoreSource: source}
	unread := fmt.Errorf("%w: synthetic: the author has no vault", sidecar.ErrRecordVaultNotReady)

	log.fail(unread)
	cards, err := source.pending(t.Context())
	if len(cards) != 0 || sidecarVaultWaiting(err) != SidecarVaultNotReady {
		t.Errorf("without a vault: %d cards, %v", len(cards), err)
	}
	requests, err := agents.pending(t.Context())
	if len(requests) != 0 || sidecarVaultWaiting(err) != SidecarVaultNotReady {
		t.Errorf("without a vault the agents' page has %d, %v", len(requests), err)
	}

	log.fail(fmt.Errorf("%w: synthetic", sidecar.ErrRecordNotReader))
	if cards, err := source.pending(t.Context()); len(cards) != 0 || err != nil {
		t.Errorf("a device that reads no approval log: %d cards, %v", len(cards), err)
	}

	log.fail(nil)
	if cards, err := source.pending(t.Context()); len(cards) != 0 || err != nil {
		t.Errorf("nothing waits: %d cards, %v", len(cards), err)
	}
	log.file(t, sidecar.NewId(), authority.memberId, "198.51.100.7", false)
	if cards, err := source.pending(t.Context()); len(cards) != 1 || err != nil {
		t.Errorf("a request waits: %d cards, %v", len(cards), err)
	}
}

// A fake leaser of the phone's approval leases: what each commit under a lease hints.
type testRequestLeaser struct {
	stateLock sync.Mutex
	callbacks map[sidecar.ApprovalPhoneLease][]func(lease sidecar.ApprovalPhoneLease)
}

func (self *testRequestLeaser) Lease(lease sidecar.ApprovalPhoneLease, callback func(lease sidecar.ApprovalPhoneLease)) (func(), error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.callbacks == nil {
		self.callbacks = map[sidecar.ApprovalPhoneLease][]func(lease sidecar.ApprovalPhoneLease){}
	}
	self.callbacks[lease] = append(self.callbacks[lease], callback)
	return func() {}, nil
}

// Nothing stands at this fake's evs but what its process holds.
func (self *testRequestLeaser) Standing(repoId sidecar.Id) ([]sidecar.ApprovalPhoneLease, error) {
	return nil, nil
}

func (self *testRequestLeaser) Drop(lease sidecar.ApprovalPhoneLease) error {
	return nil
}

// A commit of repoId: each callback of a lease on it, as a request's notice under a/ commits.
func (self *testRequestLeaser) commit(repoId sidecar.Id) {
	callbacks := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		callbacks := []func(){}
		for lease, leaseCallbacks := range self.callbacks {
			if lease.RepoId != repoId {
				continue
			}
			for _, callback := range leaseCallbacks {
				callbacks = append(callbacks, func() { callback(lease) })
			}
		}
		return callbacks
	}()
	for _, callback := range callbacks {
		callback()
	}
}

// A request's hint reaches the app: the phone's approval part, cued by the hint, resyncs and raises approval_pending
// with the request's id, which the app's event listener hears, and the pending listener, which reads on events alone
// here, hears the list with the request.
func TestRequestHintReachesThePendingListener(t *testing.T) {
	local, authority, log := newTestRequestPhone(t, nil)
	local.stateLock.Lock()
	settings := defaultSidecarApprovalsSettings()
	settings.PendingRefreshInterval = 0
	local.approvalsSettings = settings
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	listener := &testApprovalsListener{lists: make(chan *SidecarApprovalList, 16)}
	sub := approvals.AddPendingListener(listener)
	defer sub.Close()
	listener.next(t, 0)
	events := &testRemoteEvents{events: make(chan *SidecarEvent, 64)}
	local.AddEventListener(events)

	leaser := &testRequestLeaser{}
	hinted := make(chan struct{}, 4)
	phone, err := local.Core().BindApprovalPhone(&sidecar.ApprovalPhoneArgs{
		Leaser: leaser,
		Logs: func() ([]sidecar.ApprovalPhoneLog, error) {
			return []sidecar.ApprovalPhoneLog{{LogId: log.logId, Vault: true}}, nil
		},
		Hinted: func() { hinted <- struct{}{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer phone.Close()
	if _, err := phone.Resync(t.Context()); err != nil {
		t.Fatal(err)
	}
	request := log.file(t, sidecar.NewId(), authority.memberId, "198.51.100.7", false)
	leaser.commit(log.logId)
	select {
	case <-hinted:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the hint cued nothing")
	}
	resynced, err := phone.Resync(t.Context())
	if err != nil || !slices.Equal(resynced.Raised, []sidecar.Id{request.ApprovalId()}) {
		t.Fatalf("the cued resync: %+v, %v", resynced, err)
	}
	for {
		event := events.next(t)
		if event.Kind == string(sidecar.SidecarEventApprovalPending) {
			if event.ApprovalId == nil || sidecar.Id(event.ApprovalId.id) != request.ApprovalId() {
				t.Fatalf("approval_pending names %+v", event.ApprovalId)
			}
			break
		}
	}
	list := listener.next(t, 1)
	if item := testApprovalItem(list, newId([16]byte(request.ApprovalId()))); item == nil || item.Channel != "device" {
		t.Fatalf("the listener's list: %+v", item)
	}
}

// A desktop in remote mode lists the daemon's requests by approvals.app.requests on the pairing's network, unconfirmed:
// another sidecar's on channel device with approve and deny, the daemon's own with no decision; Decide of the daemon's
// own is refused before anything is sent, and of another's goes by approvals.app.request, confirmed, on that network.
// A daemon from before the app methods lists the authority items alone.
func TestRequestRemoteDesktopOverTheAppMethods(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	authorityId, otherId, ownId, requesterId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	answeredId := sidecar.NewId()
	appMethods := true
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []map[string]any{{"approval_id": authorityId, "kind": "admission", "decisions": []string{"approve", "deny"}}}}, nil, true
		case sidecarControlMethodApprovalsAppRequests, sidecarControlMethodApprovalsAppRequest:
			if !appMethods {
				return nil, nil, false
			}
		}
		switch request.Method {
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{
				{"approval_id": otherId, "request_sha256": testShownSha256, "entry_id": sidecar.NewId(), "sidecar_id": requesterId, "kind": "dns_set", "text": "request: dns_set",
					"channel": "device", "decisions": []string{"approve", "deny"}},
				{"approval_id": ownId, "request_sha256": testShownSha256, "entry_id": sidecar.NewId(), "sidecar_id": daemon.sidecarId, "kind": "mail_send", "text": "request: mail_send",
					"decisions": []string{}},
				{"approval_id": answeredId, "entry_id": sidecar.NewId(), "sidecar_id": requesterId, "kind": "dns_set", "text": "request: dns_set",
					"decisions": []string{}, "answer_unsent": true},
			}}, nil, true
		case sidecarControlMethodApprovalsAppRequest:
			if !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
			}
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	// the pairing names the daemon's network
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	network := backend.network()
	if network != daemon.networkId.String() {
		t.Fatalf("the pairing names network %q", network)
	}
	approvals := remote.GetApprovals()
	pending := approvals.GetPending()
	other := testApprovalItem(pending, newId([16]byte(otherId)))
	own := testApprovalItem(pending, newId([16]byte(ownId)))
	if other == nil || other.Kind != SidecarApprovalKindRequest || other.Channel != "device" || sidecar.Id(other.SidecarId.id) != requesterId ||
		!other.Decisions.Contains(SidecarDecisionApprove) {
		t.Fatalf("another sidecar's request: %+v", other)
	}
	if own == nil || own.Channel != "" || own.Decisions.Len() != 0 || sidecar.Id(own.SidecarId.id) != daemon.sidecarId {
		t.Fatalf("the daemon's own request: %+v", own)
	}
	if result := testRequestDecide(t, approvals, ownId, SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeApprovalNotEligible {
		t.Errorf("the daemon's own request: %+v", result)
	}
	// one answered already, whose answer the daemon keeps until it goes out
	if answered := testApprovalItem(pending, newId([16]byte(answeredId))); answered == nil || !answered.AnswerUnsent || other.AnswerUnsent || own.AnswerUnsent {
		t.Errorf("a request whose answer has not gone out: %+v", answered)
	}
	if result := testRequestDecide(t, approvals, answeredId, SidecarDecisionDeny); result.Ok || result.Code != SidecarCodeApprovalDecided {
		t.Errorf("a second decision: %+v", result)
	}
	if slices.Contains(daemon.seenMethods(), sidecarControlMethodApprovalsAppRequest) {
		t.Fatal("a decision on the daemon's own request was sent")
	}
	if result := testRequestDecide(t, approvals, otherId, SidecarDecisionApprove); !result.Ok {
		t.Fatalf("another sidecar's request: %+v", result)
	}
	sent := 0
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodApprovalsAppRequests:
			params := &sidecarControlRequestsParams{}
			if request.UrConfirmed || json.Unmarshal(request.Params, params) != nil || params.Network != network {
				t.Errorf("approvals.app.requests: confirmed %t, %s", request.UrConfirmed, request.Params)
			}
		case sidecarControlMethodApprovalsAppRequest:
			sent += 1
			params := &sidecarControlRequestDecideParams{}
			if !request.UrConfirmed || json.Unmarshal(request.Params, params) != nil || params.Network != network ||
				sidecar.Id(params.ApprovalId.id) != otherId || params.Decision != SidecarDecisionApprove || params.RequestSha256 != testShownSha256 {
				t.Errorf("approvals.app.request: confirmed %t, %s", request.UrConfirmed, request.Params)
			}
		}
	}
	if sent != 1 {
		t.Errorf("%d decisions sent", sent)
	}

	// a daemon from before the app methods: the authority items alone
	daemon.stateLock.Lock()
	appMethods = false
	daemon.stateLock.Unlock()
	pending = approvals.GetPending()
	if pending == nil || pending.Len() != 1 || testApprovalItem(pending, newId([16]byte(authorityId))) == nil {
		t.Fatalf("an older daemon's list: %+v", pending)
	}
}

// A remote Sidecar on the daemon at socketPath whose app holds signer, its status reads the test's own.
func openTestRemoteSidecarSigning(t *testing.T, socketPath string, signer SidecarPresenceSigner) (*Sidecar, *sidecarRemoteBackend) {
	t.Helper()
	remoteSettings := defaultSidecarRemoteSettings()
	remoteSettings.CallTimeout = testSidecarTimeout
	remoteSettings.PairTimeout = testSidecarTimeout
	remote, err := newSidecarRemote(context.Background(), signer, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial:           sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion),
		remoteSettings: remoteSettings,
		noStatusPoll:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	backend := remote.remote.(*sidecarRemoteBackend)
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	return remote, backend
}

// FS-124's app-host decision case in remote mode: Decide of an authority item goes by §5.8's two calls on the
// pairing's network, both confirmed, the app's presence key signing exactly the bytes the first answers before the
// second carries its evidence; the daemon's refusal of either call answers its code with nothing more sent; a refused
// check ends the act after the first call, and so does a computer that wasn't unlocked for a device; a first call with no
// bytes takes the second with no evidence; a decision whose post's answer was lost is a decision made; and a daemon from
// before the two calls takes the one confirmed approvals.decide.
func TestRemoteAuthorityDecideByTwoCalls(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	signer := newTestPresenceSigner(t)
	countersigned := []byte("the act's countersigned bytes")
	ids := map[string]sidecar.Id{}
	for _, name := range []string{"signed", "refused check", "begin refused", "not unlocked", "finish refused", "no bytes", "pending", "others sign too", "older daemon"} {
		ids[name] = sidecar.NewId()
	}
	nameOf := func(raw json.RawMessage) string {
		params := struct {
			ApprovalId sidecar.Id `json:"approval_id"`
		}{}
		json.Unmarshal(raw, &params)
		for name, id := range ids {
			if id == params.ApprovalId {
				return name
			}
		}
		return ""
	}
	actNames := map[string]string{}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			items := []map[string]any{}
			for _, id := range ids {
				items = append(items, map[string]any{"approval_id": id, "kind": "admission", "decisions": []string{"approve", "deny"}})
			}
			return map[string]any{"items": items}, nil, true
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{}}, nil, true
		case sidecarControlMethodApprovalsDecideBegin:
			if !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
			}
			name := nameOf(request.Params)
			switch name {
			case "older daemon":
				return nil, nil, false
			case "begin refused":
				return map[string]any{"refusal": map[string]any{"code": SidecarCodeRevokeNotCapable}}, nil, true
			case "not unlocked":
				return map[string]any{"refusal": map[string]any{"code": sidecar.DaemonRecoveryUnlockPrefix + string(sidecar.PersonUnlockTooMany)}}, nil, true
			}
			actId := sidecar.NewId()
			actNames[actId.String()] = name
			if name == "no bytes" {
				return map[string]any{"act_id": actId}, nil, true
			}
			return map[string]any{"act_id": actId, "countersigned": countersigned}, nil, true
		case sidecarControlMethodApprovalsDecideFinish:
			if !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
			}
			params := &sidecarControlPresenceFinishParams{}
			if json.Unmarshal(request.Params, params) != nil || params.ActId == nil {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no act"}, true
			}
			switch actNames[params.ActId.String()] {
			case "no bytes":
				if len(params.Evidence) != 0 {
					return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "evidence for no bytes"}, true
				}
				return map[string]any{}, nil, true
			case "finish refused":
				return map[string]any{"refusal": map[string]any{"code": SidecarCodeRevokeRefused}}, nil, true
			case "pending":
				return map[string]any{"pending": true}, nil, true
			case "others sign too":
				return map[string]any{"proposal_ids": []string{"ab", "cd"}, "text": "2 page Workers wait."}, nil, true
			}
			if !signer.verifies(params.Evidence, countersigned) {
				return map[string]any{"refusal": map[string]any{"code": SidecarCodeRevokeCancelled}}, nil, true
			}
			return map[string]any{}, nil, true
		case sidecarControlMethodApprovalsDecide:
			if !request.UrConfirmed || nameOf(request.Params) != "older daemon" {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "the one call came for another item"}, true
			}
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend := openTestRemoteSidecarSigning(t, socketPath, signer)
	network := backend.network()
	approvals := remote.GetApprovals()
	decide := func(name string) *SidecarResult {
		return testRequestDecide(t, approvals, ids[name], SidecarDecisionApprove)
	}

	if result := decide("signed"); !result.Ok {
		t.Fatalf("the signed decision: %+v", result)
	}
	if asked := signer.asked(); len(asked) != 1 || !bytes.Equal(asked[0], countersigned) {
		t.Fatalf("the presence key was asked over %d messages", len(asked))
	}
	signer.setMode(testPresenceRefuse)
	if result := decide("refused check"); result.Ok || result.Code != SidecarCodeRevokeCancelled {
		t.Errorf("a refused check: %+v", result)
	}
	signer.setMode(testPresenceSign)
	if result := decide("begin refused"); result.Ok || result.Code != SidecarCodeRevokeNotCapable {
		t.Errorf("a refused first call: %+v", result)
	}
	if result := decide("not unlocked"); result.Ok || result.Code != SidecarUnlockTooMany {
		t.Errorf("a computer that wasn't unlocked: %+v", result)
	}
	if result := decide("finish refused"); result.Ok || result.Code != SidecarCodeRevokeRefused {
		t.Errorf("a refused second call: %+v", result)
	}
	if result := decide("no bytes"); !result.Ok {
		t.Errorf("an act with no bytes: %+v", result)
	}
	if result := decide("pending"); !result.Ok || result.Message == "" {
		t.Errorf("a post's answer lost: %+v", result)
	}
	if result := decide("others sign too"); !result.Ok || result.Value != sidecarAuthorityPendingPrefix+"ab,cd" || result.Message != "2 page Workers wait." {
		t.Errorf("a decision others must sign too: %+v", result)
	}
	if result := decide("older daemon"); !result.Ok {
		t.Errorf("an older daemon: %+v", result)
	}

	finishes := map[string]int{}
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodApprovalsDecideBegin:
			params := &sidecarControlApprovalsDecideBeginParams{}
			if !request.UrConfirmed || json.Unmarshal(request.Params, params) != nil || params.Network != network || params.Decision != SidecarDecisionApprove {
				t.Errorf("approvals.decide.begin: confirmed %t, %s", request.UrConfirmed, request.Params)
			}
		case sidecarControlMethodApprovalsDecideFinish:
			params := &sidecarControlPresenceFinishParams{}
			json.Unmarshal(request.Params, params)
			finishes[actNames[params.ActId.String()]] += 1
			if params.Network != network {
				t.Errorf("approvals.decide.finish's network %q", params.Network)
			}
		}
	}
	for _, name := range []string{"signed", "finish refused", "no bytes", "pending", "others sign too"} {
		if finishes[name] != 1 {
			t.Errorf("%s: %d second calls", name, finishes[name])
		}
	}
	for _, name := range []string{"refused check", "begin refused", "not unlocked", "older daemon"} {
		if finishes[name] != 0 {
			t.Errorf("%s: %d second calls", name, finishes[name])
		}
	}
}

// A daemon that hosts several networks answers an approvals call that names one of them alone (the root's
// daemon_approval_requests.go): every read of the app names the paired network's, so its page lists what waits there, a
// cleanup's page Workers among it.
func TestRemoteApprovalsNameThePairedNetwork(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	cleanupId, workerId, memberId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	answers := map[string]any{
		sidecarControlMethodApprovalsList: map[string]any{"items": []map[string]any{
			{"approval_id": cleanupId, "kind": "cleanup", "decisions": []string{"revoke", "deny"}},
		}},
		sidecarControlMethodApprovalsCleanupList: map[string]any{
			"admission_count": 90, "admission_cap": 100,
			"members": []map[string]any{{"member_id": memberId, "workers": []map[string]any{{"sidecar_id": workerId, "admitted_at": 7, "signatures": 1}}}},
		},
		sidecarControlMethodApprovalsAppRequests: map[string]any{"items": []map[string]any{}},
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		answer, ok := answers[request.Method]
		if !ok {
			return nil, nil, false
		}
		params := &sidecarControlNetworkParams{}
		if len(request.Params) != 0 {
			json.Unmarshal(request.Params, params)
		}
		if params.Network != daemon.networkId.String() {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "several networks: name one of alpha, beta"}, true
		}
		return answer, nil, true
	}
	daemon.start()
	remote, _ := openTestRemoteSidecarSigning(t, socketPath, newTestPresenceSigner(t))
	pending := remote.GetApprovals().GetPending()
	if pending == nil {
		t.Fatal("the paired network's approvals did not read")
	}
	item := testApprovalItem(pending, newId([16]byte(cleanupId)))
	if item == nil || item.Cleanup == nil || item.Cleanup.Workers.Len() != 1 || sidecar.Id(item.Cleanup.Workers.Get(0).SidecarId.id) != workerId {
		t.Fatalf("the paired network's cleanup: %+v", item)
	}
}

// A daemon from before the two calls takes one approvals.decide that names no network: where it hosts more than one, a
// decision could land on another network's sidecar, so none is sent and the person is told to update ur.
func TestRemoteAuthorityDecideOnAnOlderDaemonOfSeveralNetworks(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	approvalId := sidecar.NewId()
	daemon.statusExtra = map[string]any{"networks": []map[string]any{
		{"network_id": daemon.networkId, "sidecar_id": daemon.sidecarId, "state": "online", "generation": 1},
		{"network_id": sidecar.NewId(), "sidecar_id": sidecar.NewId(), "state": "online", "generation": 1},
	}}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []map[string]any{{"approval_id": approvalId, "kind": "admission", "decisions": []string{"approve", "deny"}}}}, nil, true
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{}}, nil, true
		case sidecarControlMethodApprovalsDecide:
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _ := openTestRemoteSidecarSigning(t, socketPath, newTestPresenceSigner(t))
	result := testRequestDecide(t, remote.GetApprovals(), approvalId, SidecarDecisionApprove)
	if result.Ok || !strings.Contains(result.Message, "update ur") {
		t.Errorf("a decision an older daemon of several networks cannot place: %+v", result)
	}
	methods := daemon.seenMethods()
	if !slices.Contains(methods, sidecarControlMethodApprovalsDecideBegin) || slices.Contains(methods, sidecarControlMethodApprovalsDecide) {
		t.Errorf("the daemon was asked %v", methods)
	}
}

// An approval that a server checks, given without a connection, says that it isn't available now, from here and from a daemon alike.
func TestSidecarApprovalThatNeedsAServerSaysSo(t *testing.T) {
	for _, err := range []error{sidecar.ErrApprovalNeedsServer, &sidecarControlError{Message: sidecar.ErrApprovalNeedsServer.Error()}} {
		if code := sidecarApprovalsCodeOf(err); code != SidecarCodeUnavailable {
			t.Errorf("%T: %q", err, code)
		}
	}
}
