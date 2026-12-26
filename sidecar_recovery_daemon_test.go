//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// A recovery code over ur daemon (sidecar_recovery_daemon.go): the same answers as the app that runs its core gives, a
// new code's words never on the socket, a typed code's words there once and only after the daemon named the signed-in
// person, and an answer of its own for an older ur, another member's, a lost answer and a network with lost keys.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const (
	testRecoveryOverCore   = "its own core"
	testRecoveryOverDaemon = "ur daemon"
)

var testRecoveryBackends = []string{testRecoveryOverCore, testRecoveryOverDaemon}

// The approvals of the app of over on local's core, with signer for its presence key.
func testRecoveryApprovals(t *testing.T, over string, local *Sidecar, signer SidecarPresenceSigner) *SidecarApprovals {
	t.Helper()
	return testRecoveryApp(t, over, local, signer).GetApprovals()
}

func testRecoveryApp(t *testing.T, over string, local *Sidecar, signer SidecarPresenceSigner) *Sidecar {
	t.Helper()
	if over == testRecoveryOverCore {
		return local
	}
	core := local.Core()
	remote, _ := newTestDaemonPairOf(t, core, func(daemon *sidecar.Daemon) []*sidecar.DaemonMethod {
		return append(daemon.RecoveryMethods(), &sidecar.DaemonMethod{
			Name: sidecarControlMethodEnrollment, Network: true,
			Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
				return call.Sidecar.Enrollment(), nil
			},
		})
	})
	memberId, err := sidecar.ParseId(core.Enrollment().MemberId)
	if err != nil {
		t.Fatalf("the core names no member: %v", err)
	}
	remote.presenceSigner = signer
	remote.memberOf = func() sidecar.Id { return memberId }
	return remote
}

// A core that cannot recover yet and words that are no code answer alike over both.
func TestRecoverWithCodeRefusesAlikeOverBothBackends(t *testing.T) {
	for _, over := range testRecoveryBackends {
		t.Run(over, func(t *testing.T) {
			local, _, _ := newTestApprovalsSidecar(t, nil)
			app := testRecoveryApp(t, over, local, nil)
			for _, check := range []struct {
				input []byte
				code  string
			}{
				{[]byte("not a recovery entry"), SidecarCodeRecoveryWords},
				{testSidecarRecoveryInput(t, true), SidecarCodeRecoveryChecksum},
				{testSidecarRecoveryInput(t, false), SidecarCodeRecoveryNotReady},
			} {
				if reply := testSidecarRecover(t, app, check.input); reply.Ok || reply.Phase != "" || reply.Code != check.code {
					t.Errorf("answered %+v, want %s", reply, check.code)
				}
			}
		})
	}
}

// What a fake ur answers a recovery call, and an app of it signed in as a member.
type testRecoveryUr struct {
	*testRemoteDaemon
	app      *Sidecar
	memberId sidecar.Id
	// replies and refusals by method; a method in neither is unknown, and one in drops ends the session
	replies  map[string]any
	refusals map[string]error
	drops    map[string]bool
}

func newTestRecoveryUr(t *testing.T) *testRecoveryUr {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	self := &testRecoveryUr{
		testRemoteDaemon: newTestRemoteDaemon(t, socketPath), memberId: sidecar.NewId(),
		replies: map[string]any{}, refusals: map[string]error{}, drops: map[string]bool{},
	}
	self.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if self.drops[request.Method] {
			for _, conn := range self.conns {
				conn.Close()
			}
			return nil, nil, true
		}
		if refusal := self.refusals[request.Method]; refusal != nil {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refusal.Error()}, true
		}
		reply, ok := self.replies[request.Method]
		return reply, nil, ok
	}
	self.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	remote.memberOf = func() sidecar.Id { return self.memberId }
	self.app = remote
	self.replies[sidecarControlMethodEnrollment] = &sidecar.SidecarEnrollment{
		Version: sidecar.SidecarEnrollmentVersion, Enrolled: true, MemberId: self.memberId.String(),
	}
	self.replies[sidecar.DaemonMethodRecoveryAnchor] = &sidecar.DaemonRecoveryAnchorReply{
		NetworkId: self.networkId, GenesisSha256: make([]byte, 32), MemberId: self.memberId.String(),
	}
	actId := newId(sidecar.NewId())
	self.replies[sidecar.DaemonMethodRecoveryBindBegin] = &sidecarControlPresenceBeginReply{ActId: actId}
	return self
}

// The recovery calls it got, in order.
func (self *testRecoveryUr) recoveryCalls() []testRemoteDaemonRequest {
	calls := []testRemoteDaemonRequest{}
	for _, request := range self.seen() {
		if strings.HasPrefix(request.Method, "keychain.recovery") || request.Method == sidecar.DaemonMethodRecoveryRecover {
			calls = append(calls, request)
		}
	}
	return calls
}

func (self *testRecoveryUr) create(t *testing.T) *SidecarResult {
	t.Helper()
	result := awaitTestApprovalsResult(t, self.app.GetApprovals().CreateRecoveryCode)
	if result == nil {
		t.Fatal("no answer")
	}
	return result
}

// Each way a binding can fail has a code of its own, hands out no words, and stops where nothing is bound yet. The calls
// carry the member and no word of the code.
func TestCreateRecoveryCodeOverUrNamesWhatWentWrong(t *testing.T) {
	bound := []string{sidecar.DaemonMethodRecoveryAnchor, sidecar.DaemonMethodRecoveryBindBegin, sidecar.DaemonMethodRecoveryBindFinish}
	for _, check := range []struct {
		name  string
		edit  func(ur *testRecoveryUr)
		code  string
		calls int
	}{
		{"an ur without the calls", func(ur *testRecoveryUr) { delete(ur.replies, sidecar.DaemonMethodRecoveryAnchor) }, SidecarErrorUnsupported, 1},
		{"an ur that names nobody", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryAnchor] = &sidecar.DaemonRecoveryAnchorReply{NetworkId: ur.networkId, GenesisSha256: make([]byte, 32)}
		}, SidecarErrorUnsupported, 1},
		{"another member's ur", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryAnchor] = &sidecar.DaemonRecoveryAnchorReply{
				NetworkId: ur.networkId, GenesisSha256: make([]byte, 32), MemberId: sidecar.NewId().String()}
		}, SidecarErrorOtherMember, 1},
		{"nobody signed in", func(ur *testRecoveryUr) { ur.app.memberOf = nil }, SidecarCodeUnavailable, 0},
		{"no genesis", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryAnchor] = &sidecar.DaemonRecoveryAnchorReply{NetworkId: ur.networkId, MemberId: ur.memberId.String()}
		}, SidecarCodeUnavailable, 1},
		{"not ready", func(ur *testRecoveryUr) {
			ur.refusals[sidecar.DaemonMethodRecoveryAnchor] = sidecar.ErrRecoveryBindingNotReady
		}, SidecarCodeFailedPrecondition, 1},
		{"not eligible", func(ur *testRecoveryUr) {
			ur.refusals[sidecar.DaemonMethodRecoveryBindBegin] = sidecar.ErrRecoveryBindingNotEligible
		}, SidecarCodeApprovalNotEligible, 2},
		{"nobody can approve it yet", func(ur *testRecoveryUr) {
			ur.refusals[sidecar.DaemonMethodRecoveryBindBegin] = sidecar.ErrRecoveryBindingRolesOff
		}, SidecarCodeFailedPrecondition, 2},
		{"a computer nobody unlocked", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryBindBegin] = &sidecar.DaemonPresenceBeginReply{Refusal: &sidecar.DaemonDeviceRefusal{Code: "unlock_declined"}}
		}, SidecarUnlockDeclined, 2},
		{"a computer with nothing to ask with", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryBindBegin] = &sidecar.DaemonPresenceBeginReply{Refusal: &sidecar.DaemonDeviceRefusal{Code: "unlock_unsupported"}}
		}, SidecarUnlockUnsupported, 2},
		{"a later ur's reason", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryBindBegin] = &sidecar.DaemonPresenceBeginReply{Refusal: &sidecar.DaemonDeviceRefusal{Code: "unlock_by_a_later_reason"}}
		}, SidecarUnlockFailed, 2},
		{"a first call lost", func(ur *testRecoveryUr) { ur.drops[sidecar.DaemonMethodRecoveryBindBegin] = true }, "", 2},
		{"a refused check", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryBindFinish] = &sidecar.DaemonRecoveryBindReply{RefusalCode: SidecarCodeRevokeCancelled}
		}, SidecarCodeRevokeCancelled, 3},
		{"a second call lost", func(ur *testRecoveryUr) { ur.drops[sidecar.DaemonMethodRecoveryBindFinish] = true }, SidecarCodeRecoveryUnconfirmed, 3},
		{"another code's answer", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryBindFinish] = &sidecar.DaemonRecoveryBindReply{KeySha256: make([]byte, 32)}
		}, SidecarCodeRecoveryUnconfirmed, 3},
	} {
		t.Run(check.name, func(t *testing.T) {
			ur := newTestRecoveryUr(t)
			check.edit(ur)
			result := ur.create(t)
			if result.Ok || result.Value != "" || check.code != "" && result.Code != check.code || result.Code == SidecarCodeRecoveryUnconfirmed && check.code != result.Code {
				t.Errorf("answered ok %t, code %q, want %q", result.Ok, result.Code, check.code)
			}
			calls := ur.recoveryCalls()
			if len(calls) != check.calls {
				t.Fatalf("asked %d calls, want %d", len(calls), check.calls)
			}
			for index, call := range calls {
				if call.Method != bound[index] || index < 2 && !strings.Contains(string(call.Params), ur.memberId.String()) {
					t.Errorf("call %d is %s, or names nobody", index, call.Method)
				}
			}
		})
	}
}

// The words cross as one text in a buffer that is whole from the start, so clearing it clears them.
func TestRecoveryWordsStandInOneBuffer(t *testing.T) {
	for range 8 {
		code, err := sidecar.NewRecoveryCode(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		words, err := code.Words()
		if err != nil {
			t.Fatal(err)
		}
		text, err := sidecarRecoveryWordsOf(code)
		if err != nil || string(text) != strings.Join(words, " ") || cap(text) != len(text) {
			t.Fatalf("%d of %d bytes, %v", len(text), cap(text), err)
		}
		code.Erase()
		if text, err := sidecarRecoveryWordsOf(code); text != nil || !errors.Is(err, sidecar.ErrRecoveryCodeErased) {
			t.Fatalf("an erased code: %v", err)
		}
	}
}

// What a call that made no code answered, which holds no word of one.
func sidecarResultCodeOf(result *SidecarResult) string {
	if result == nil || result.Ok {
		return ""
	}
	return result.Code + " " + result.Message
}

// The words the app shows are in nothing it sent.
func TestCreateRecoveryCodeSendsNoWord(t *testing.T) {
	signer := newTestPresenceSigner(t)
	local, authority, _ := newTestApprovalsSidecar(t, signer)
	installTestRecoveryCodeConfig(t, local.Core(), authority)
	func() {
		// the log asks for the presence key, so its signature is the person's yes and no unlock is asked
		authority.stateLock.Lock()
		defer authority.stateLock.Unlock()
		authority.liveKeys = []*bridge.KeyRow{signer.keyRow(t)}
		authority.covered[bridge.SignedType_SIGNED_RECOVERY_BIND] = true
	}()
	app := testRecoveryApp(t, testRecoveryOverDaemon, local, signer)
	sent := &testRecoveryDial{}
	backend := app.remote.(*sidecarRemoteBackend)
	sent.dial, backend.dial = backend.dial, sent.open
	result := awaitTestApprovalsResult(t, app.GetApprovals().CreateRecoveryCode)
	if result == nil || !result.Ok {
		t.Fatalf("no code was made: %s", sidecarResultCodeOf(result))
	}
	if len(strings.Fields(result.Value)) != 12 {
		t.Fatal("the answer isn't 12 words")
	}
	if len(sent.methods) != 3 {
		t.Fatalf("the app sent %v", sent.methods)
	}
	for _, word := range strings.Fields(result.Value) {
		if strings.Contains(sent.text, `"`+word) || strings.Contains(sent.text, word+" ") {
			t.Fatal("a word of the new code crossed the socket")
		}
	}
	if strings.Contains(sent.text, base64.StdEncoding.EncodeToString([]byte(result.Value))) {
		t.Fatal("the new code crossed the socket")
	}
}

// A dial whose sessions keep what they send.
type testRecoveryDial struct {
	dial    sidecarControlDial
	methods []string
	text    string
}

type testRecoveryChannel struct {
	sidecarControlChannel
	sent *testRecoveryDial
}

func (self *testRecoveryDial) open(ctx context.Context) (sidecarControlChannel, error) {
	channel, err := self.dial(ctx)
	if err != nil {
		return nil, err
	}
	return &testRecoveryChannel{sidecarControlChannel: channel, sent: self}, nil
}

func (self *testRecoveryChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.sent.methods = append(self.sent.methods, method)
	if encoded, err := json.Marshal(params); err == nil {
		self.sent.text += string(encoded)
	}
	return self.sidecarControlChannel.call(ctx, method, params, confirmed, result)
}

// Getting back in: the words cross once, to an ur that named the signed-in person, and the answer reads as the core's.
func TestRecoverWithCodeOverUr(t *testing.T) {
	recover := func(edit func(ur *testRecoveryUr)) (*SidecarRecoveryResult, []testRemoteDaemonRequest) {
		t.Helper()
		ur := newTestRecoveryUr(t)
		ur.replies[sidecar.DaemonMethodRecoveryRecover] = &sidecar.DaemonRecoverReply{
			Phase: string(sidecar.SidecarRecoveryAnchored), MemberId: ur.memberId, Position: 7, OfferRotate: true,
		}
		edit(ur)
		result := testSidecarRecover(t, ur.app, testSidecarRecoveryInput(t, false))
		return result, ur.recoveryCalls()
	}
	result, calls := recover(func(*testRecoveryUr) {})
	if !result.Ok || result.Phase != SidecarRecoveryPhaseAnchored || result.PostedVersion != 7 || !result.OfferRotate || result.MemberId == nil {
		t.Errorf("a recovered device answers %+v", result)
	}
	words := base64.StdEncoding.EncodeToString(testSidecarRecoveryInput(t, false))
	if len(calls) != 1 || !calls[0].UrConfirmed || !strings.Contains(string(calls[0].Params), words) {
		t.Errorf("the words went in %d calls", len(calls))
	}
	for _, check := range []struct {
		name  string
		edit  func(ur *testRecoveryUr)
		code  string
		phase string
		calls int
	}{
		{"an ur that names nobody", func(ur *testRecoveryUr) {
			ur.replies[sidecarControlMethodEnrollment] = &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion, Enrolled: true}
		}, SidecarErrorUnsupported, "", 0},
		{"another member's ur", func(ur *testRecoveryUr) {
			ur.replies[sidecarControlMethodEnrollment] = &sidecar.SidecarEnrollment{
				Version: sidecar.SidecarEnrollmentVersion, Enrolled: true, MemberId: sidecar.NewId().String()}
		}, SidecarErrorOtherMember, "", 0},
		{"nobody signed in", func(ur *testRecoveryUr) { ur.app.memberOf = func() sidecar.Id { return sidecar.Id{} } }, SidecarCodeRecoveryNotReady, "", 0},
		{"an ur without the call", func(ur *testRecoveryUr) { delete(ur.replies, sidecar.DaemonMethodRecoveryRecover) }, SidecarErrorUnsupported, "", 1},
		{"another code", func(ur *testRecoveryUr) {
			ur.refusals[sidecar.DaemonMethodRecoveryRecover] = sidecar.ErrSidecarRecoveryUnbound
		}, SidecarCodeRecoveryCodeNotCurrent, "", 1},
		{"too many wrong codes", func(ur *testRecoveryUr) {
			ur.refusals[sidecar.DaemonMethodRecoveryRecover] = sidecar.ErrSidecarPassLimited
		}, SidecarCodeRecoveryTooMany, "", 1},
		{"a lost answer", func(ur *testRecoveryUr) { ur.drops[sidecar.DaemonMethodRecoveryRecover] = true }, SidecarCodeRecoveryRetry, "", 1},
		{"a stopped recovery", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryRecover] = &sidecar.DaemonRecoverReply{
				Phase: string(sidecar.SidecarRecoveryStopped), MemberId: ur.memberId, Error: sidecar.ErrSidecarRecoveryStopped.Error()}
		}, SidecarCodeRecoveryStopped, SidecarRecoveryPhaseStopped, 1},
		{"an admission with no anchor yet", func(ur *testRecoveryUr) {
			ur.replies[sidecar.DaemonMethodRecoveryRecover] = &sidecar.DaemonRecoverReply{
				Phase: string(sidecar.SidecarRecoveryAdmitted), MemberId: ur.memberId, Error: errors.New("a synthetic pass that did not run").Error()}
		}, SidecarCodeRecoveryRetry, SidecarRecoveryPhaseAdmitted, 1},
	} {
		result, calls := recover(check.edit)
		if result.Ok || result.Code != check.code || result.Phase != check.phase || len(calls) != check.calls {
			t.Errorf("%s: %+v after %d calls, want %s", check.name, result, len(calls), check.code)
		}
	}
}
