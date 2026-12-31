//go:build !ios_extension && !js && !ios && !android

// The Book's passkey calls (sidecar_mail_passkeys.go): the requests reach the backend as the core takes them, the
// answers are WebAuthn's JSON in base64url, the refusals carry their codes, a backend without passkeys is unavailable,
// the remote backend sends both calls confirmed with the daemon's params and maps its replies back, and an entry
// carries its passkey's public parts and never its private key. The cryptography is the core's, and its tests verify
// it (sidecar's mail_passkey_test.go).

package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// A synthetic private key, which no answer may carry in any spelling.
var testMailPasskeyKey = bytes.Repeat([]byte("sdk synthetic passkey key"), 2)[:32]

// The book's backend with the passkey calls: what each answers, and the args each took.
type testMailPasskeyBackend struct {
	*testMailBackend
	passkeyLock  sync.Mutex
	created      []*sidecar.MailPasskeyCreateArgs
	asserted     []*sidecar.MailPasskeyAssertionArgs
	passkeyErr   error
	registration *sidecar.MailPasskeyRegistration
	assertion    *sidecar.MailPasskeyAssertion
}

func newTestMailPasskeyBackend() *testMailPasskeyBackend {
	return &testMailPasskeyBackend{
		testMailBackend: newTestMailBookBackend(),
		registration: &sidecar.MailPasskeyRegistration{
			CredentialId: sidecar.Id{0x61}, RpId: "shop.example", UserHandle: []byte("synthetic user handle"),
			AuthenticatorData: []byte("synthetic authenticator data"), AttestationObject: []byte("synthetic attestation object"),
			ClientDataJson: []byte(`{"type":"webauthn.create"}`), PublicKey: []byte("synthetic public key"), PublicKeyAlgorithm: -7,
			Created: time.UnixMilli(1794312000000),
		},
		assertion: &sidecar.MailPasskeyAssertion{
			CredentialId: sidecar.Id{0x61}, AuthenticatorData: []byte("synthetic assertion data"), Signature: []byte("synthetic signature"),
			UserHandle: []byte("synthetic user handle"),
		},
	}
}

func (self *testMailPasskeyBackend) createPasskey(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error) {
	self.passkeyLock.Lock()
	defer self.passkeyLock.Unlock()
	self.created = append(self.created, args)
	if self.passkeyErr != nil {
		return nil, self.passkeyErr
	}
	return self.registration, nil
}

func (self *testMailPasskeyBackend) passkeyAssertion(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error) {
	self.passkeyLock.Lock()
	defer self.passkeyLock.Unlock()
	self.asserted = append(self.asserted, args)
	if self.passkeyErr != nil {
		return nil, self.passkeyErr
	}
	return self.assertion, nil
}

// One passkey call's answer, decoded.
func testMailPasskeyAnswer(t *testing.T, call func(string) (string, error), request string) (*sidecarMailBookPasskeyAnswer, string) {
	t.Helper()
	answerJson, err := call(request)
	if err != nil {
		t.Fatal(err)
	}
	answer := &sidecarMailBookPasskeyAnswer{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
		t.Fatal(err)
	}
	return answer, answerJson
}

// base64url without padding, as the requests spell bytes.
func testMailPasskeyText(value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

// CreatePasskey hands the core the entry, rp id, user, challenge, origin, UV and replace as bytes, answers WebAuthn's
// RegistrationResponseJSON and tells the listeners; GetPasskeyAssertion hands the platform's hash and the allow list
// and answers AuthenticationResponseJSON without clientDataJSON, telling no one.
func TestMailBookPasskeyCallsMapTheRequestAndAnswer(t *testing.T) {
	backend := newTestMailPasskeyBackend()
	book := newTestSidecarMail(t, backend).Book()
	listener := newTestMailBookListener()
	sub := book.AddListener(listener)
	defer sub.Close()

	entryId := sidecar.Id{0x21}
	createRequest := `{"entry_id":"` + entryId.String() + `","rp_id":"shop.example","user_handle":"` + testMailPasskeyText("synthetic user handle") +
		`","user_name":"shopper","challenge":"` + testMailPasskeyText("a synthetic challenge of 32 b...") +
		`","origin":"https://shop.example","user_verified":true,"replace":true}`
	answer, _ := testMailPasskeyAnswer(t, book.CreatePasskey, createRequest)
	if !answer.Ok || answer.Registration == nil {
		t.Fatalf("the creation %+v", answer)
	}
	registration := answer.Registration
	credentialId := base64.RawURLEncoding.EncodeToString(sidecar.Id{0x61}.Bytes())
	if registration.Id != credentialId || registration.RawId != credentialId || registration.Type != "public-key" ||
		registration.AuthenticatorAttachment != "platform" || registration.Response == nil {
		t.Fatalf("the registration %+v", registration)
	}
	response := registration.Response
	if response.AttestationObject != testMailPasskeyText("synthetic attestation object") ||
		response.AuthenticatorData != testMailPasskeyText("synthetic authenticator data") ||
		response.ClientDataJson != testMailPasskeyText(`{"type":"webauthn.create"}`) ||
		response.PublicKey != testMailPasskeyText("synthetic public key") || response.PublicKeyAlgorithm != -7 ||
		!slices.Equal(response.Transports, []string{"internal"}) || response.Signature != "" {
		t.Fatalf("the registration's response %+v", response)
	}
	listener.await(t)
	backend.passkeyLock.Lock()
	created := backend.created[0]
	backend.passkeyLock.Unlock()
	if created.EntryId != entryId || created.RpId != "shop.example" || string(created.UserHandle) != "synthetic user handle" ||
		created.UserName != "shopper" || string(created.Client.Challenge) != "a synthetic challenge of 32 b..." ||
		created.Client.Origin != "https://shop.example" || !created.Client.UserVerified || created.Client.ClientDataHash != nil || !created.Replace {
		t.Fatalf("the creation's args %+v", created)
	}

	clientDataHash := bytes.Repeat([]byte{0x5a}, 32)
	assertRequest := `{"entry_id":"` + entryId.String() + `","rp_id":"shop.example","client_data_hash":"` +
		base64.RawURLEncoding.EncodeToString(clientDataHash) + `","allow_credentials":["` + credentialId + `"]}`
	answer, _ = testMailPasskeyAnswer(t, book.GetPasskeyAssertion, assertRequest)
	if !answer.Ok || answer.Assertion == nil || answer.Assertion.Id != credentialId || answer.Assertion.Response == nil {
		t.Fatalf("the assertion %+v", answer)
	}
	if response := answer.Assertion.Response; response.ClientDataJson != "" || response.Signature != testMailPasskeyText("synthetic signature") ||
		response.UserHandle != testMailPasskeyText("synthetic user handle") || response.AuthenticatorData != testMailPasskeyText("synthetic assertion data") ||
		response.AttestationObject != "" {
		t.Fatalf("the assertion's response %+v", response)
	}
	backend.passkeyLock.Lock()
	asserted := backend.asserted[0]
	backend.passkeyLock.Unlock()
	if asserted.EntryId != entryId || !bytes.Equal(asserted.Client.ClientDataHash, clientDataHash) || asserted.Client.Challenge != nil ||
		len(asserted.AllowCredentialIds) != 1 || !bytes.Equal(asserted.AllowCredentialIds[0], sidecar.Id{0x61}.Bytes()) {
		t.Fatalf("the assertion's args %+v", asserted)
	}
	if listener.told() {
		t.Fatal("an assertion told the listeners a change")
	}
}

// Each refusal carries its code; a backend without passkey calls is unavailable; a request that does not parse is the
// call's error and reaches no backend.
func TestMailBookPasskeyRefusalsCarryTheirCodes(t *testing.T) {
	backend := newTestMailPasskeyBackend()
	book := newTestSidecarMail(t, backend).Book()
	entryId := sidecar.Id{0x21}.String()
	assertRequest := `{"entry_id":"` + entryId + `","rp_id":"shop.example","challenge":"` + testMailPasskeyText("a synthetic challenge of 32 b...") +
		`","origin":"https://shop.example"}`
	for err, code := range map[error]string{
		sidecar.ErrMailPasskeyStands:     "MAIL_PASSKEY_STANDS",
		sidecar.ErrMailPasskeyRpMismatch: "MAIL_PASSKEY_SITE",
		sidecar.ErrMailPasskeyAbsent:     "MAIL_PASSKEY_ABSENT",
		sidecar.ErrMailPasskeyInvalid:    sidecarMailCodeInvalid,
		sidecar.ErrMailVaultEntryDeleted: sidecarMailCodeInvalid,
		sidecar.ErrMailVaultNotConsented: sidecarMailCodeNotConsented,
		sidecar.ErrMailUnbound:           sidecarMailCodeUnavailable,
	} {
		backend.passkeyLock.Lock()
		backend.passkeyErr = err
		backend.passkeyLock.Unlock()
		answer, _ := testMailPasskeyAnswer(t, book.GetPasskeyAssertion, assertRequest)
		if answer.Ok || answer.Code != code || answer.Assertion != nil {
			t.Errorf("%v answered %+v", err, answer)
		}
	}

	plain := newTestSidecarMail(t, newTestMailBookBackend()).Book()
	if answer, _ := testMailPasskeyAnswer(t, plain.GetPasskeyAssertion, assertRequest); answer.Ok || answer.Code != sidecarMailCodeUnavailable {
		t.Errorf("a backend without passkeys answered %+v", answer)
	}

	backend.passkeyLock.Lock()
	calls := len(backend.created) + len(backend.asserted)
	backend.passkeyLock.Unlock()
	for name, request := range map[string]string{
		"not json":               `{`,
		"an unknown field":       `{"entry_id":"` + entryId + `","rp_id":"shop.example","private_key":"AA"}`,
		"no entry":               `{"rp_id":"shop.example","challenge":"AAAA"}`,
		"no rp id":               `{"entry_id":"` + entryId + `","challenge":"AAAA"}`,
		"a padded challenge":     `{"entry_id":"` + entryId + `","rp_id":"shop.example","challenge":"AA=="}`,
		"standard base64":        `{"entry_id":"` + entryId + `","rp_id":"shop.example","challenge":"a+b/"}`,
		"an empty allowed id":    `{"entry_id":"` + entryId + `","rp_id":"shop.example","allow_credentials":[""]}`,
		"a bad client data hash": `{"entry_id":"` + entryId + `","rp_id":"shop.example","client_data_hash":"!"}`,
	} {
		if _, err := book.GetPasskeyAssertion(request); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := book.CreatePasskey(`{"entry_id":"` + entryId + `","rp_id":"shop.example","user_handle":"AA=="}`); err == nil {
		t.Error("a padded user handle: no error")
	}
	backend.passkeyLock.Lock()
	defer backend.passkeyLock.Unlock()
	if len(backend.created)+len(backend.asserted) != calls {
		t.Fatal("a request that does not parse reached the backend")
	}
}

// On the remote backend both calls go to their daemon methods sent confirmed, with the daemon's params, whose daemon it
// must be among them and no word of the app's that it verified the person, bytes as JSON's base64, and the replies map
// back; a daemon's refusal naming a passkey error carries its code, and one without the unlock says why.
func TestMailBookPasskeyRemoteCallsAreConfirmed(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	refuse, reason := false, ""
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailPasskeyCreate:
			if refuse {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailPasskeyStands.Error()}, true
			}
			if reason != "" {
				return map[string]any{"refused": reason}, nil, true
			}
			return map[string]any{
				"credential_id": sidecar.Id{0x61}.Bytes(), "rp_id": "shop.example", "user_handle": []byte("synthetic user handle"),
				"authenticator_data": []byte("synthetic authenticator data"), "attestation_object": []byte("synthetic attestation object"),
				"public_key": []byte("synthetic public key"), "public_key_algorithm": -7, "created_ms": int64(1794312000000),
			}, nil, true
		case sidecarControlMethodMailPasskeyAssert:
			return map[string]any{
				"credential_id": sidecar.Id{0x61}.Bytes(), "authenticator_data": []byte("synthetic assertion data"),
				"client_data_json": []byte(`{"type":"webauthn.get"}`), "signature": []byte("synthetic signature"),
				"user_handle": []byte("synthetic user handle"),
			}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	book := remote.GetMail().Book()
	entryId := sidecar.Id{0x21}.String()
	member := `","member_id":"` + sidecar.Id{0x31}.String()

	createRequest := `{"entry_id":"` + entryId + member + `","rp_id":"shop.example","user_handle":"` + testMailPasskeyText("synthetic user handle") +
		`","client_data_hash":"` + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, 32)) + `","user_verified":true}`
	answer, _ := testMailPasskeyAnswer(t, book.CreatePasskey, createRequest)
	if !answer.Ok || answer.Registration == nil || answer.Registration.Response.ClientDataJson != "" ||
		answer.Registration.Response.AttestationObject != testMailPasskeyText("synthetic attestation object") {
		t.Fatalf("a remote creation %+v", answer)
	}
	assertRequest := `{"entry_id":"` + entryId + member + `","rp_id":"shop.example","challenge":"` + testMailPasskeyText("a synthetic challenge of 32 b...") +
		`","origin":"https://shop.example","allow_credentials":["` + base64.RawURLEncoding.EncodeToString(sidecar.Id{0x61}.Bytes()) + `"]}`
	answer, _ = testMailPasskeyAnswer(t, book.GetPasskeyAssertion, assertRequest)
	if !answer.Ok || answer.Assertion == nil || answer.Assertion.Response.ClientDataJson != testMailPasskeyText(`{"type":"webauthn.get"}`) ||
		answer.Assertion.Response.Signature != testMailPasskeyText("synthetic signature") {
		t.Fatalf("a remote assertion %+v", answer)
	}
	refuse = true
	if answer, _ := testMailPasskeyAnswer(t, book.CreatePasskey, createRequest); answer.Ok || answer.Code != "MAIL_PASSKEY_STANDS" {
		t.Fatalf("a remote refusal %+v", answer)
	}
	refuse, reason = false, "no_agent"
	if answer, _ := testMailPasskeyAnswer(t, book.CreatePasskey, createRequest); answer.Ok || answer.Code != SidecarUnlockNoAgent || answer.Registration != nil {
		t.Fatalf("a creation without the unlock %+v", answer)
	}
	// an app that names no member of its own reaches no daemon
	nobody := `{"entry_id":"` + entryId + `","rp_id":"shop.example","user_handle":"` + testMailPasskeyText("synthetic user handle") + `"}`
	if answer, _ := testMailPasskeyAnswer(t, book.CreatePasskey, nobody); answer.Ok || answer.Registration != nil {
		t.Fatalf("a creation for nobody %+v", answer)
	}

	// the daemon's params, as the root's mail_passkey_daemon.go reads them strictly
	wantKeys := map[string][]string{
		sidecarControlMethodMailPasskeyCreate: {"client_data_hash", "entry_id", "generation", "member_id", "network", "rp_id", "sidecar_id", "user_handle"},
		sidecarControlMethodMailPasskeyAssert: {"allow_credential_ids", "challenge", "entry_id", "generation", "member_id", "network", "origin", "rp_id", "sidecar_id"},
	}
	seen := 0
	for _, request := range daemon.seen() {
		want, ok := wantKeys[request.Method]
		if !ok {
			continue
		}
		seen += 1
		if !request.UrConfirmed {
			t.Errorf("%s went unconfirmed", request.Method)
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		keys := []string{}
		for key := range params {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, want) {
			t.Errorf("%s's params %q", request.Method, keys)
		}
		if request.Method == sidecarControlMethodMailPasskeyAssert {
			challenge, _ := base64.StdEncoding.DecodeString(params["challenge"].(string))
			if string(challenge) != "a synthetic challenge of 32 b..." || params["origin"] != "https://shop.example" {
				t.Errorf("the assertion's params %v", params)
			}
		}
	}
	if seen != 4 {
		t.Fatalf("%d passkey calls reached the daemon", seen)
	}
}

// An entry carries its passkey's public parts into SidecarVaultEntry, the Book's Entry and State's site, and its
// private key into none of them, on either backend's mapping.
func TestMailVaultEntryCarriesThePasskeysPublicPartsAlone(t *testing.T) {
	core := sidecarVaultEntryOf(&protocol.VaultEntry{
		EntryId: sidecar.Id{0x21}.Bytes(), Address: "shop@otter-4821.net.example", Urls: []string{"https://shop.example"},
		State: protocol.VaultEntryState_VAULT_ENTRY_LIVE,
		Passkey: &protocol.VaultPasskey{
			CredentialId: sidecar.Id{0x61}.Bytes(), RpId: "shop.example", UserHandle: []byte("synthetic user handle"), UserName: "shopper",
			PrivateKey: testMailPasskeyKey, Created: 3000,
		},
	})
	remote := (&sidecarControlMailVaultEntry{
		EntryId: newId([16]byte{0x21}), Address: "shop@otter-4821.net.example", Urls: []string{"https://shop.example"}, State: "live",
		Passkey: &sidecarControlMailVaultPasskey{
			CredentialId: sidecar.Id{0x61}.Bytes(), RpId: "shop.example", UserHandle: []byte("synthetic user handle"), UserName: "shopper", CreatedMs: 3000,
		},
	}).bound()
	for name, entry := range map[string]*SidecarVaultEntry{"core": core, "remote": remote} {
		if !entry.HasPasskey || entry.PasskeyCredentialId != base64.RawURLEncoding.EncodeToString(sidecar.Id{0x61}.Bytes()) ||
			entry.PasskeyRpId != "shop.example" || entry.PasskeyUserHandle != testMailPasskeyText("synthetic user handle") ||
			entry.PasskeyUserName != "shopper" || entry.PasskeyCreatedMillis != 3000 {
			t.Errorf("%s: %+v", name, entry)
		}
		bookEntry, err := json.Marshal(sidecarMailBookEntryOf(entry))
		if err != nil {
			t.Fatal(err)
		}
		site, err := json.Marshal(sidecarMailBookSiteOf(entry))
		if err != nil {
			t.Fatal(err)
		}
		bound, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(bookEntry), `"passkey":{"credential_id":"`) || !strings.Contains(string(site), `"has_passkey":true`) {
			t.Errorf("%s: entry %s, site %s", name, bookEntry, site)
		}
		for _, text := range []string{string(bookEntry), string(site), string(bound)} {
			for _, spelling := range []string{
				string(testMailPasskeyKey), base64.StdEncoding.EncodeToString(testMailPasskeyKey),
				base64.RawURLEncoding.EncodeToString(testMailPasskeyKey), hex.EncodeToString(testMailPasskeyKey),
			} {
				if strings.Contains(text, spelling) {
					t.Errorf("%s: the private key crossed", name)
				}
			}
		}
	}
	none := sidecarVaultEntryOf(&protocol.VaultEntry{EntryId: sidecar.Id{0x22}.Bytes(), State: protocol.VaultEntryState_VAULT_ENTRY_LIVE})
	if none.HasPasskey || sidecarMailBookEntryOf(none).Passkey != nil {
		t.Error("an entry without a passkey shows one")
	}
}
