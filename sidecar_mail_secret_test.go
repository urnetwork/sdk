//go:build !ios_extension && !js && !ios && !android

package sdk

// A login's secrets through ur daemon (sidecar_mail_secret.go): what is sent and
// for whom, what each refusal reads as, and that one that is given up ends its
// session.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/sidecar"
)

// A session over the test's daemon whose reveal waits as a prompt does.
type testSecretChannel struct {
	sidecarControlChannel
	asked  chan struct{}
	closed chan struct{}
}

func (self *testSecretChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method != sidecarControlMethodMailSecretReveal {
		return self.sidecarControlChannel.call(ctx, method, params, confirmed, result)
	}
	close(self.asked)
	<-ctx.Done()
	return ctx.Err()
}

func (self *testSecretChannel) close() {
	close(self.closed)
	self.sidecarControlChannel.close()
}

// A paired app's mail against a fake daemon that answers the three methods with
// what answer says.
func newTestSecretMail(t *testing.T, answer func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool)) (*testRemoteDaemon, sidecarViewPerson, *sidecarMailRemoteBackend) {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = answer
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	// the pairing names the network, and the status after it the sidecar
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	mail, ok := remote.GetMail().backend.(*sidecarMailRemoteBackend)
	if !ok {
		t.Fatalf("the mail's backend is %T", remote.GetMail().backend)
	}
	return daemon, sidecarViewPerson{networkId: daemon.networkId, userId: sidecar.Id{0x31}, memberId: sidecar.Id{0x31}}, mail
}

// The daemon's methods, as this package names them.
var testSecretMethods = []string{
	sidecarControlMethodMailSecretReveal, sidecarControlMethodMailPasswordGenerate, sidecarControlMethodMailPasswordRotate,
}

// The requests of method that the daemon took.
func testSecretRequests(daemon *testRemoteDaemon, method string) []testRemoteDaemonRequest {
	return slices.DeleteFunc(daemon.seen(), func(request testRemoteDaemonRequest) bool { return request.Method != method })
}

// params holds nothing the root's type does not, and reads back as want.
func testSecretParams[T comparable](t *testing.T, params json.RawMessage, want T) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.DisallowUnknownFields()
	var got T
	if err := decoder.Decode(&got); err != nil {
		t.Fatalf("%s: %v", params, err)
	}
	if got != want {
		t.Fatalf("sent %+v, want %+v", got, want)
	}
}

// Each secret is asked for by its login, its field and whose daemon it is, once
// and confirmed, on a session that ends with it.
func TestMailSecretRevealAsksForOneField(t *testing.T) {
	entryId := sidecar.Id{0x21}
	daemon, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailSecretReveal {
			return nil, nil, false
		}
		params := &sidecarControlMailSecretRevealParams{}
		json.Unmarshal(request.Params, params)
		return &sidecar.DaemonMailSecretReply{Value: []byte("a synthetic " + params.Field), UntilMs: 1030}, nil, true
	})
	for _, test := range []struct {
		secret string
		field  sidecar.MailSecretField
	}{
		{secret: SidecarMailSecretPassword, field: sidecar.MailSecretPassword},
		{secret: SidecarMailSecretCode, field: sidecar.MailSecretCode},
		{secret: SidecarMailSecretNotes, field: sidecar.MailSecretNotes},
	} {
		before := len(testSecretRequests(daemon, sidecarControlMethodMailSecretReveal))
		shown, err := mail.revealSecret(t.Context(), person, entryId, test.secret)
		if err != nil || shown.text != "a synthetic "+string(test.field) || shown.expiresMillis != 1030 {
			t.Fatalf("%s: %v", test.secret, err)
		}
		requests := testSecretRequests(daemon, sidecarControlMethodMailSecretReveal)
		if len(requests) != before+1 || !requests[before].UrConfirmed {
			t.Fatalf("%s: %d requests", test.secret, len(requests)-before)
		}
		testSecretParams(t, requests[before].Params, sidecar.DaemonMailSecretRevealParams{
			MemberReviewScope: sidecar.MemberReviewScope{
				Network: daemon.networkId.String(), SidecarId: daemon.sidecarId, Generation: 1, MemberId: person.memberId,
			},
			EntryId: entryId, Field: test.field,
		})
	}
	before := len(daemon.seen())
	for _, secret := range []string{"", "totp", "password,notes"} {
		if shown, err := mail.revealSecret(t.Context(), person, entryId, secret); err == nil || shown != nil {
			t.Errorf("%q was asked for", secret)
		}
	}
	if len(daemon.seen()) != before {
		t.Error("a secret of no known kind reached the daemon")
	}
}

// Nothing is asked for while the app follows no daemon's Sidecar, or for no
// member.
func TestMailSecretNeedsWhoseItIs(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	mail := remote.GetMail().backend.(*sidecarMailRemoteBackend)
	entryId := sidecar.Id{0x21}
	person := sidecarViewPerson{networkId: daemon.networkId, userId: sidecar.Id{0x31}, memberId: sidecar.Id{0x31}}
	ask := func(when string, person sidecarViewPerson) {
		t.Helper()
		if shown, err := mail.revealSecret(t.Context(), person, entryId, SidecarMailSecretPassword); err == nil || shown != nil {
			t.Errorf("%s: a reveal", when)
		}
		if password, err := mail.generatePassword(t.Context(), person, 24, []string{"lowercase"}); err == nil || password != "" {
			t.Errorf("%s: a new password", when)
		}
		if err := mail.rotatePassword(t.Context(), person, entryId, "a synthetic password", ""); err == nil {
			t.Errorf("%s: a change", when)
		}
	}
	ask("before a sign in", person)
	if _, err := remote.remote.(*sidecarRemoteBackend).pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	ask("for no member", sidecarViewPerson{networkId: daemon.networkId})
	ask("for a member of another network", sidecarViewPerson{networkId: sidecar.Id{0x41}, userId: sidecar.Id{0x31}, memberId: sidecar.Id{0x31}})
	for _, method := range testSecretMethods {
		if sent := len(testSecretRequests(daemon, method)); sent != 0 {
			t.Errorf("%s was sent %d times", method, sent)
		}
	}
}

// Every reason the daemon gives has its own id, one it does not have yet reads as
// a prompt that failed, and none shows a value that came with it.
func TestMailSecretRefusalsReadAsTheirReason(t *testing.T) {
	reason, value := "", ""
	daemon, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailSecretReveal {
			return nil, nil, false
		}
		return map[string]any{"refused": reason, "value": []byte(value)}, nil, true
	})
	ids := map[string]bool{}
	ask := func(asked string) string {
		t.Helper()
		// the fake daemon reads both under its lock
		func() {
			daemon.stateLock.Lock()
			defer daemon.stateLock.Unlock()
			reason = asked
		}()
		shown, err := mail.revealSecret(t.Context(), person, sidecar.Id{0x21}, SidecarMailSecretPassword)
		var readError *sidecarReadError
		if shown != nil || !errors.As(err, &readError) {
			t.Fatalf("%q: %v", asked, err)
		}
		return readError.id
	}
	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		value = "a synthetic password"
	}()
	source, err := os.ReadFile(filepath.Join("..", "sidecar", "person_unlock_reason.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range regexp.MustCompile(`PersonUnlock[A-Za-z]+ PersonUnlockReason = "([^"]+)"`).FindAllStringSubmatch(string(source), -1) {
		known := sidecar.PersonUnlockReason(match[1])
		id := ask(string(known))
		if ids[id] || SidecarUnlockKindOf(id) == SidecarUnlockKindNone {
			t.Errorf("%s reads as %q", known, id)
		}
		ids[id] = true
		if (known == sidecar.PersonUnlockFailed) != (id == SidecarUnlockFailed) {
			t.Errorf("%s has no id of its own", known)
		}
	}
	if len(ids) != len(sidecarUnlockIds) {
		t.Errorf("%d reasons, and %d ids", len(ids), len(sidecarUnlockIds))
	}
	if id := ask("a later daemon's reason"); id != SidecarUnlockFailed {
		t.Errorf("an unknown reason reads as %q", id)
	}

	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		reason, value = "", ""
	}()
	if shown, err := mail.revealSecret(t.Context(), person, sidecar.Id{0x21}, SidecarMailSecretPassword); err == nil || shown != nil {
		t.Error("an empty answer was shown")
	}
}

// While a network has lost its keys on this computer each of the daemon's methods
// reads as that, a change as refused with nothing made. The app's own network has a
// name, and any other the id alone, with words of its own.
func TestMailSecretNamesTheNetworkThatLostItsKeys(t *testing.T) {
	entryId := sidecar.Id{0x21}
	lostId := sidecar.Id{0x51}
	daemon, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		networkId := lostId
		switch request.Method {
		case sidecarControlMethodMailSecretReveal, sidecarControlMethodMailPasswordGenerate:
			return &sidecar.DaemonMailSecretReply{Refused: sidecar.PersonUnlockKeysLost, LostNetworkId: &networkId}, nil, true
		case sidecarControlMethodMailPasswordRotate:
			return &sidecar.DaemonMailPasswordRotateReply{Refused: sidecar.PersonUnlockKeysLost, LostNetworkId: &networkId}, nil, true
		}
		return nil, nil, false
	})
	app := &SidecarMail{backend: mail}
	// the account's sign-in names its person
	api := &Api{networkByJwt: credentialTestNetworkJwt(t, person.networkId.String())}
	asks := []func() error{
		func() error {
			_, err := mail.revealSecret(t.Context(), person, entryId, SidecarMailSecretPassword)
			return err
		},
		func() error {
			_, err := mail.generatePassword(t.Context(), person, 24, []string{"lowercase"})
			return err
		},
		func() error {
			return mail.rotatePassword(t.Context(), person, entryId, "a synthetic password", "")
		},
	}
	for _, lost := range []struct {
		networkId sidecar.Id
		errorId   string
		name      string
	}{
		{networkId: sidecar.Id{0x51}, errorId: SidecarUnlockKeysLostOther},
		{networkId: person.networkId, errorId: SidecarUnlockKeysLost, name: "credential-test"},
	} {
		func() {
			// the fake daemon reads it under its lock
			daemon.stateLock.Lock()
			defer daemon.stateLock.Unlock()
			lostId = lost.networkId
		}()
		for i, ask := range asks {
			mail.lostNetworkId = nil
			if app.LostNetwork(api) != nil {
				t.Fatal("a network is named before anything was refused")
			}
			if err := ask(); sidecarMailErrorIdOf(err) != lost.errorId {
				t.Fatalf("%d, %s: refused as %v", i, lost.errorId, err)
			}
			named := app.LostNetwork(api)
			if named == nil || sidecar.Id(named.NetworkId.id) != lost.networkId || named.Name != lost.name {
				t.Fatalf("%d, %s: the network is %+v", i, lost.errorId, named)
			}
		}
	}
	// a name with a line break is one line
	mail.lostNetworkId = &person.networkId
	broken := &Api{networkByJwt: credentialTestJwt(t, gojwt.MapClaims{"network_id": person.networkId.String(), "user_id": credentialTestUserId, "network_name": "credential\ntest"})}
	if named := app.LostNetwork(broken); named == nil || named.Name != "credential test" {
		t.Errorf("the network is named as %+v", named)
	}
	if task := sidecarMailTaskOf(mail.rotatePassword(t.Context(), person, entryId, "a synthetic password", "")); task.state != SidecarMailTaskRefused {
		t.Errorf("a change that was refused reads as %q", task.state)
	}
}

// A reveal that is given up, or whose Sidecar closes, ends its session, which
// takes the prompt off the screen. The app's other calls go on while it waits.
func TestMailSecretRevealEndsItsSession(t *testing.T) {
	for _, closes := range []bool{false, true} {
		_, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			if request.Method == sidecarControlMethodMailCoverage {
				return map[string]any{"coverage": "indexer"}, nil, true
			}
			return nil, nil, false
		})
		backend := mail.remote.(*sidecarRemoteBackend)
		dial := backend.dial
		channel := &testSecretChannel{asked: make(chan struct{}), closed: make(chan struct{})}
		// the app's own session stands already, so only the reveal dials
		backend.dial = func(ctx context.Context) (sidecarControlChannel, error) {
			opened, err := dial(ctx)
			channel.sidecarControlChannel = opened
			return channel, err
		}
		ctx, cancel := context.WithCancel(t.Context())
		answers := make(chan error, 1)
		go func() {
			shown, err := mail.revealSecret(ctx, person, sidecar.Id{0x21}, SidecarMailSecretPassword)
			if shown != nil {
				err = nil
			}
			answers <- err
		}()
		testSecretWait(t, "the prompt", channel.asked)
		if err := backend.call(t.Context(), sidecarControlMethodMailCoverage, &sidecarControlMailParams{}, false, &sidecarControlMailCoverageReply{}); err != nil {
			t.Fatalf("another call while the prompt stands: %v", err)
		}
		if closes {
			backend.close()
		} else {
			cancel()
		}
		testSecretWait(t, "the session's end", channel.closed)
		if err := <-answers; err == nil {
			t.Error("a reveal that was given up was shown")
		}
		cancel()
	}
}

func testSecretWait(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("%s did not come", what)
	}
}

// A password is drawn by the length and classes the screen has, and set with its
// note. A login that is gone reads as that, from the daemon and from the core.
func TestMailPasswordDrawnAndChangedThroughTheDaemon(t *testing.T) {
	entryId := sidecar.Id{0x21}
	gone := false
	daemon, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailPasswordGenerate:
			return &sidecar.DaemonMailSecretReply{Value: []byte("a drawn password")}, nil, true
		case sidecarControlMethodMailPasswordRotate:
			if gone {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "rotate: " + sidecar.ErrMailSecretNoLogin.Error()}, true
			}
			return &sidecar.DaemonMailSecretReply{}, nil, true
		}
		return nil, nil, false
	})
	scope := sidecar.MemberReviewScope{Network: daemon.networkId.String(), SidecarId: daemon.sidecarId, Generation: 1, MemberId: person.memberId}
	password, err := mail.generatePassword(t.Context(), person, 24, []string{"lowercase", "digits"})
	if err != nil || password != "a drawn password" {
		t.Fatalf("a new password: %v", err)
	}
	requests := testSecretRequests(daemon, sidecarControlMethodMailPasswordGenerate)
	drawn := &sidecar.DaemonMailPasswordGenerateParams{}
	if len(requests) != 1 || !requests[0].UrConfirmed || json.Unmarshal(requests[0].Params, drawn) != nil ||
		drawn.MemberReviewScope != scope || drawn.Length != 24 || !slices.Equal(drawn.Classes, []string{"lowercase", "digits"}) {
		t.Fatalf("drawn by %+v", drawn)
	}
	if err := mail.rotatePassword(t.Context(), person, entryId, "a drawn password", "changed on 23 Dec"); err != nil {
		t.Fatal(err)
	}
	requests = testSecretRequests(daemon, sidecarControlMethodMailPasswordRotate)
	if len(requests) != 1 || !requests[0].UrConfirmed {
		t.Fatalf("%d changes", len(requests))
	}
	testSecretParams(t, requests[0].Params, sidecar.DaemonMailPasswordRotateParams{
		MemberReviewScope: scope, EntryId: entryId, Password: "a drawn password", Note: "changed on 23 Dec",
	})
	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		gone = true
	}()
	if err := mail.rotatePassword(t.Context(), person, entryId, "a drawn password", ""); !sidecarMailLoginGone(err) {
		t.Errorf("a login that is gone: %v", err)
	}
	for err, want := range map[error]bool{
		sidecar.ErrMailSecretNoLogin: true, sidecar.ErrMailVaultEntryAbsent: true, sidecar.ErrMailVaultEntryDeleted: true,
		sidecar.ErrMailUnbound: false, nil: false,
	} {
		if sidecarMailLoginGone(err) != want {
			t.Errorf("%v reads as gone %v", err, !want)
		}
	}
}

// The sdk's names are the daemon's.
func TestMailSecretWireMatchesTheRoot(t *testing.T) {
	if names := []string{
		sidecar.DaemonMethodMailSecretReveal, sidecar.DaemonMethodMailPasswordGenerate, sidecar.DaemonMethodMailPasswordRotate,
	}; !slices.Equal(testSecretMethods, names) {
		t.Errorf("%v, want %v", testSecretMethods, names)
	}
	if sidecarControlMethodMailPasskeyCreate != sidecar.DaemonMethodMailPasskeyCreate || sidecarControlMethodMailPasskeyAssert != sidecar.DaemonMethodMailPasskeyAssert {
		t.Error("a passkey method has another name at the daemon")
	}
	encoded, err := json.Marshal(&sidecar.DaemonMailSecretReply{Value: []byte("a value"), UntilMs: 7, Refused: sidecar.PersonUnlockEnded})
	if err != nil {
		t.Fatal(err)
	}
	reply := &sidecarControlMailSecretReply{}
	if err := json.Unmarshal(encoded, reply); err != nil || string(reply.Value) != "a value" || reply.UntilMs != 7 || reply.Refused != "ended" {
		t.Errorf("%s reads as %+v", encoded, reply)
	}
}

// The category's screen asks ur daemon for each secret and draws and changes a
// password through it, for the member that is signed in, and reads nothing of an
// entry in its place. A change whose answer was lost is unknown, and one of a
// login that is gone says so.
func TestMailCategorySourceUsesTheDaemonsVault(t *testing.T) {
	entryId := sidecar.Id{0x21}
	outcome := ""
	daemon, person, backend := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailSecretReveal:
			switch outcome {
			case "declined":
				return &sidecar.DaemonMailSecretReply{Refused: sidecar.PersonUnlockDeclined}, nil, true
			case "absent":
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailSecretAbsent.Error()}, true
			}
			return &sidecar.DaemonMailSecretReply{Value: []byte("a synthetic password")}, nil, true
		case sidecarControlMethodMailPasswordGenerate:
			return &sidecar.DaemonMailSecretReply{Value: []byte("a drawn password")}, nil, true
		case sidecarControlMethodMailPasswordRotate:
			switch outcome {
			case "gone":
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailSecretNoLogin.Error()}, true
			case "lost":
				// no JSON-RPC response at all: the reply line does not parse as one
				return json.RawMessage("}"), nil, true
			}
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	})
	set := func(next string) {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		outcome = next
	}
	source := newTestMailOwnerSource(t, backend)
	source.owner.remote = backend.remote
	source.sidecarViewMember = &sidecarViewSignedIn{person: person}
	if !source.unlocksItself() {
		t.Fatal("the app would ask for the unlock")
	}
	if shown, err := source.readSecret(t.Context(), entryId.String(), SidecarMailSecretPassword); err != nil || shown.text != "a synthetic password" {
		t.Fatalf("a password: %v", err)
	}
	set("declined")
	if shown, err := source.readSecret(t.Context(), entryId.String(), SidecarMailSecretNotes); shown != nil || sidecarMailErrorIdOf(err) != SidecarUnlockDeclined {
		t.Fatalf("a declined prompt: %v", err)
	}
	set("absent")
	if shown, err := source.readSecret(t.Context(), entryId.String(), SidecarMailSecretNotes); err != nil || shown == nil || shown.text != "" {
		t.Fatalf("a login with no notes: %+v, %v", shown, err)
	}
	if password, err := source.drawPassword(t.Context(), &sidecarDeskPasswordRules{length: 24, digits: true}); err != nil || password != "a drawn password" {
		t.Fatalf("a new password: %v", err)
	}
	for _, test := range []struct {
		outcome string
		code    string
		unknown bool
		done    bool
	}{
		{outcome: "", done: true},
		{outcome: "gone", code: SidecarMailErrorLogin},
		{outcome: "lost", code: sidecarMailCodeUnavailable, unknown: true},
	} {
		set(test.outcome)
		err := source.rotatePassword(t.Context(), entryId.String(), "a drawn password", "changed on 23 Dec")
		var refusal *sidecarMailRefusal
		switch {
		case test.done && err != nil, !test.done && (!errors.As(err, &refusal) || refusal.code != test.code || refusal.unknown != test.unknown):
			t.Errorf("%q: %v, %+v", test.outcome, err, refusal)
		}
	}
	for _, method := range daemon.seenMethods() {
		if method == sidecarControlMethodMailVaultGet || method == sidecarControlMethodMailVaultList || method == sidecarControlMethodMailCodes {
			t.Errorf("%s was called", method)
		}
	}
}
