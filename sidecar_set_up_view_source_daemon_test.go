//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The set-up page's core over ur daemon (sidecar_set_up_view_source_daemon.go), against a fake ur: one unlock for the
// start and for its code, by one session; a client of the account's own once ur asks for one; no word of the code and no
// token anywhere but where it belongs; and each way it can stop.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testSetUpUr struct {
	*testRecoveryUr
	source *sidecarSetUpDaemonSource
	client string
	// under the daemon's stateLock
	row    map[string]any
	starts []*sidecar.DaemonNetworkStartParams
	// what a start is refused with, "" for none
	unlock string
	// how many clients the account made, and the session each method came on last
	mints    int
	sessions map[string]net.Conn
}

func newTestSetUpUr(t *testing.T) *testSetUpUr {
	t.Helper()
	self := &testSetUpUr{testRecoveryUr: newTestRecoveryUr(t), sessions: map[string]net.Conn{}}
	signIn, deviceToken := credentialTestNetworkJwt(t, credentialTestNetworkId), credentialTestClientJwt(t, credentialTestNetworkId, "device")
	clientId := sidecar.NewId()
	self.client = testSidecarChildToken(t, credentialTestNetworkId, clientId.String(), 0)
	_, api := newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/clients":
			return http.StatusOK, map[string]any{"clients": []map[string]any{}}
		case "/network/auth-client":
			args := &sidecarChildMintArgs{}
			if json.Unmarshal(request.body, args) != nil || args.SourceClientId != nil || request.authorization != "Bearer "+signIn {
				return http.StatusForbidden, nil
			}
			self.locked(func() { self.mints += 1 })
			return http.StatusOK, map[string]any{
				"admin_refused": true, "strict_exp": true, "declares_no_egress": true, "by_client_jwt": self.client, "client_id": clientId,
			}
		}
		return http.StatusNotFound, nil
	}))
	api.SetByJwt(signIn)
	api.mutex.Lock()
	api.byJwt, api.networkByJwt = deviceToken, signIn
	api.mutex.Unlock()

	recovery := self.answer
	self.locked(func() {
		self.row = map[string]any{
			"network_id": self.networkId, "sidecar_id": self.sidecarId, "state": "online", "generation": 1,
			"network_start": SidecarNetworkStartAbsent, "network_start_store": "hosted",
		}
		self.beforeAnswer = func(request testRemoteDaemonRequest, conn net.Conn) {
			self.locked(func() { self.sessions[request.Method] = conn })
		}
		self.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			switch request.Method {
			case sidecarControlMethodStatus:
				return map[string]any{"state": "online", "generation": 1, "networks": []map[string]any{self.row}}, nil, true
			case sidecar.DaemonMethodNetworkStart:
				params := &sidecar.DaemonNetworkStartParams{}
				if json.Unmarshal(request.Params, params) != nil || !request.UrConfirmed {
					return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "no"}, true
				}
				self.starts = append(self.starts, params)
				switch {
				case self.unlock != "":
					return &sidecar.DaemonNetworkStartReply{RefusalCode: sidecar.DaemonRecoveryUnlockPrefix + self.unlock}, nil, true
				case params.ClientJwt == "":
					return &sidecar.DaemonNetworkStartReply{NeedsClient: true}, nil, true
				}
				self.row["network_start"] = SidecarNetworkStartAsked
				return &sidecar.DaemonNetworkStartReply{NetworkStart: SidecarNetworkStartAsked}, nil, true
			}
			return recovery(request)
		}
	})
	_, remote := self.app.backends()
	self.source = newSidecarSetUpDaemonSource(self.app, &sidecarSetUpAppHost{owner: self.app, api: api}, remote)
	self.source.pollInterval = 10 * time.Millisecond
	return self
}

func (self *testSetUpUr) locked(act func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	act()
}

func (self *testSetUpUr) set(values map[string]any) {
	self.locked(func() {
		for name, value := range values {
			self.row[name] = value
		}
	})
}

func TestSidecarSetUpOverUrIsOneUnlock(t *testing.T) {
	ur := newTestSetUpUr(t)
	ctx := t.Context()
	keySha256, err := sidecarSetUpKeySha256(testSetUpWords)
	if err != nil {
		t.Fatal(err)
	}
	opening, err := ur.source.opening(ctx)
	if err != nil || !opening.may || opening.ownStore || opening.code != "" {
		t.Fatalf("opened as %+v, %v", opening, err)
	}
	if err := ur.source.startNetwork(ctx, testSetUpWords); err != nil {
		t.Fatal(err)
	}
	if ur.source.start() != SidecarNetworkStartAsked {
		t.Errorf("the start reads %q", ur.source.start())
	}
	ur.set(map[string]any{"network_start": SidecarDaemonNetworkStartStarted, "network_starter": ur.sidecarId, "recovery_key_hash": "none"})
	started, err := ur.source.awaitStarted(ctx)
	if err != nil || started.other || started.ownStore || started.starterId != ur.sidecarId.String() {
		t.Fatalf("started as %+v, %v", started, err)
	}
	ur.locked(func() {
		ur.replies[sidecar.DaemonMethodRecoveryBindFinish] = &sidecar.DaemonRecoveryBindReply{KeySha256: keySha256}
		ur.row["recovery_key_hash"] = hex.EncodeToString(keySha256)
	})
	code, err := ur.source.bindCode(ctx, testSetUpWords)
	if err != nil || code != SidecarSetUpCodeOn {
		t.Fatalf("the code is %q, %v", code, err)
	}

	ur.locked(func() {
		if len(ur.starts) != 2 || ur.mints != 1 || ur.starts[0].ClientJwt != "" || ur.starts[1].ClientJwt != ur.client {
			t.Errorf("%d starts with %d clients of the account's", len(ur.starts), ur.mints)
		}
		for _, start := range ur.starts {
			if !bytes.Equal(start.RecoveryKeySha256, keySha256) || start.ExpectedMemberId != ur.memberId.String() {
				t.Error("a start names another code, or nobody")
			}
		}
		// the unlock is its session's own
		session := ur.sessions[sidecar.DaemonMethodNetworkStart]
		for _, method := range []string{sidecar.DaemonMethodRecoveryAnchor, sidecar.DaemonMethodRecoveryBindBegin, sidecar.DaemonMethodRecoveryBindFinish} {
			if session == nil || ur.sessions[method] != session {
				t.Errorf("%s came on another session than the start", method)
			}
		}
		if ur.sessions[sidecarControlMethodStatus] == session {
			t.Error("status waits behind the person")
		}
	})
	if ur.source.host.session != nil {
		t.Error("the session stays after the code")
	}
	words := strings.Fields(testSetUpWords)
	for _, request := range ur.seen() {
		if slices.ContainsFunc(words, func(word string) bool {
			return bytes.Contains(request.line, []byte(`"`+word)) || bytes.Contains(request.line, []byte(word+" "))
		}) {
			t.Errorf("%s carries a word of the code", request.Method)
		}
		if request.Method != sidecar.DaemonMethodNetworkStart && bytes.Contains(request.line, []byte(ur.client)) {
			t.Errorf("%s carries the client's token", request.Method)
		}
	}
}

// A start that the person didn't unlock changes nothing and makes no client. A computer that can't ask says so.
func TestSidecarSetUpOverUrWithoutAnUnlock(t *testing.T) {
	for reason, failure := range map[string]string{
		"declined": SidecarSetUpErrorPresence, "unsupported": SidecarSetUpErrorNoUnlock, "not_installed": SidecarSetUpErrorNoUnlock,
	} {
		ur := newTestSetUpUr(t)
		ur.locked(func() { ur.unlock = reason })
		err := ur.source.startNetwork(t.Context(), testSetUpWords)
		if !errors.Is(err, sidecar.ErrSidecarActPresence) || sidecarSetUpFailureOf(err) != failure || ur.mints != 0 || ur.source.host.session != nil {
			t.Errorf("%s: %v reads %q, with %d clients", reason, err, sidecarSetUpFailureOf(err), ur.mints)
		}
		// the start stood without it, and the code's own unlock is refused alike
		ur.set(map[string]any{"network_starter": ur.sidecarId, "recovery_key_hash": "none"})
		ur.locked(func() {
			ur.replies[sidecar.DaemonMethodRecoveryBindBegin] = &sidecar.DaemonPresenceBeginReply{
				Refusal: &sidecar.DaemonDeviceRefusal{Code: sidecar.DaemonRecoveryUnlockPrefix + reason},
			}
		})
		if code, err := ur.source.bindCode(t.Context(), testSetUpWords); code != SidecarSetUpCodeOff || sidecarSetUpFailureOf(err) != failure {
			t.Errorf("%s: the code is %q, %q", reason, code, sidecarSetUpFailureOf(err))
		}
	}
}

// Another device was first, and a store that takes no log: the session of a code that is never bound ends.
func TestSidecarSetUpOverUrThatEndsWithoutACode(t *testing.T) {
	for _, refused := range []bool{false, true} {
		ur := newTestSetUpUr(t)
		if err := ur.source.startNetwork(t.Context(), testSetUpWords); err != nil || ur.source.host.session == nil {
			t.Fatalf("the start: %v", err)
		}
		first := sidecar.NewId()
		if refused {
			ur.set(map[string]any{"network_start_refused": true})
		} else {
			ur.set(map[string]any{"network_starter": first})
		}
		started, err := ur.source.awaitStarted(t.Context())
		if refused != errors.Is(err, errSidecarSetUpRefused) || !refused && (err != nil || !started.other || started.starterId != first.String()) {
			t.Errorf("refused %t: %+v, %v", refused, started, err)
		}
		if ur.source.host.session != nil {
			t.Error("its session stays open")
		}
	}
}

// What the page reads of a device that stands in its network, and of one with its network's own store.
func TestSidecarSetUpOverUrReadsTheRow(t *testing.T) {
	ur := newTestSetUpUr(t)
	for _, check := range []struct {
		row  map[string]any
		want sidecarSetUpOpening
	}{
		{map[string]any{"recovery_key_hash": "none"}, sidecarSetUpOpening{code: SidecarSetUpCodeNone}},
		{map[string]any{"recovery_key_hash": strings.Repeat("ab", 32)}, sidecarSetUpOpening{code: SidecarSetUpCodeOn, counts: true}},
		{map[string]any{"recovery_key_hash": strings.Repeat("ab", 32), "recovery_key_made_ms": int64(1_790_000_000_000)}, sidecarSetUpOpening{code: SidecarSetUpCodeOn, counts: true, madeMs: 1_790_000_000_000}},
		// each row changes the one before it, so the time of the code that counts stays while another waits
		{map[string]any{"recovery_key_waiting": strings.Repeat("cd", 32)}, sidecarSetUpOpening{code: SidecarSetUpCodeApproval, counts: true, madeMs: 1_790_000_000_000}},
		{map[string]any{"recovery_key_hash": "none", "recovery_key_made_ms": 0}, sidecarSetUpOpening{code: SidecarSetUpCodeApproval}},
		{map[string]any{"recovery_key_hash": "", "network_start_store": "own"}, sidecarSetUpOpening{may: true, ownStore: true}},
	} {
		ur.set(check.row)
		opening, err := ur.source.opening(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, *opening, check.want)
	}
}

// A computer with an app or a browser extension that keeps a readable sign-in says so: the person updates it, and no
// connection is blamed. The core's own refusal and the daemon's answer read alike.
func TestSidecarSetUpBesideAReadableSignIn(t *testing.T) {
	own := &sidecar.SidecarHostCredentialStoreError{Stores: []sidecar.SidecarHostCredentialStore{{Kind: "extension", Browser: "Firefox"}}}
	overUr := &sidecarControlError{Message: own.Error(), Reason: sidecar.SidecarHostCredentialStoreRefused}
	for name, err := range map[string]error{"here": own, "over ur": sidecarRemoteKnown(overUr, sidecarNetworkStartDaemonErrs...)} {
		if id := sidecarSetUpFailureOf(fmt.Errorf("synthetic: %w", err)); id != SidecarSetUpErrorHostStore {
			t.Errorf("%s: the page says %q", name, id)
		}
		if result := sidecarResultOf("", err); result.Ok || result.Code != SidecarErrorHostStore || !strings.Contains(result.Message, "Firefox") {
			t.Errorf("%s: the result is %+v", name, result)
		}
	}
}
