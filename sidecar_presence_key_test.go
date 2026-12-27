//go:build !ios_extension && !js && !ios && !android && !sidecar_http

package sdk

// The device's own presence key over a chip that stands in: P-256 keys in memory, which answer as a phone's would. The
// core is the real one, so what it posts is verified as every reader verifies it.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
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

const testPresenceInstance = "network-one"

// A chip in memory. Each answer is ok unless the test says otherwise.
type testPresenceKeyHost struct {
	stateLock sync.Mutex
	keys      map[string]*ecdsa.PrivateKey
	readyId   string
	// what the person's check ends in, and what a lookup answers of a key that is there
	signId string
	findId string
	// answers each signature in place of a right one, nil for none
	forge func(message []byte) []byte
	// runs while the person is asked
	asking func()
	asks   []string
}

func newTestPresenceKeyHost() *testPresenceKeyHost {
	return &testPresenceKeyHost{
		keys:    map[string]*ecdsa.PrivateKey{},
		readyId: SidecarPresenceKeyOk,
		signId:  SidecarPresenceKeyOk,
		findId:  SidecarPresenceKeyOk,
	}
}

func (self *testPresenceKeyHost) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testPresenceKeyHost) PresenceKeyReady() (readyId string) {
	self.set(func() { readyId = self.readyId })
	if readyId == "panic" {
		panic("the chip crashed")
	}
	return
}

func (self *testPresenceKeyHost) CreatePresenceKey(name string) *SidecarPresenceKeyAnswer {
	key, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		return nil
	}
	point, err := key.PublicKey.Bytes()
	if err != nil {
		return nil
	}
	self.set(func() { self.keys[name] = key })
	return NewSidecarPresenceKeyAnswer(SidecarPresenceKeyOk, point)
}

func (self *testPresenceKeyHost) FindPresenceKey(name string) (findId string) {
	self.set(func() {
		if findId = self.findId; findId == SidecarPresenceKeyOk && self.keys[name] == nil {
			findId = SidecarPresenceKeyLost
		}
	})
	return
}

func (self *testPresenceKeyHost) SignWithPresenceKey(name string, actId string, subjectId string, message []byte) *SidecarPresenceKeyAnswer {
	var key *ecdsa.PrivateKey
	var signId string
	var forge func(message []byte) []byte
	var asking func()
	self.set(func() {
		self.asks = append(self.asks, strings.TrimSpace(actId+" "+subjectId))
		key, signId, forge, asking = self.keys[name], self.signId, self.forge, self.asking
	})
	if asking != nil {
		asking()
	}
	switch {
	case signId == "panic":
		panic("the chip crashed")
	case signId == "nil":
		return nil
	case signId != SidecarPresenceKeyOk:
		return NewSidecarPresenceKeyAnswer(signId, []byte("not a signature"))
	case key == nil:
		return NewSidecarPresenceKeyAnswer(SidecarPresenceKeyLost, nil)
	case forge != nil:
		return NewSidecarPresenceKeyAnswer(SidecarPresenceKeyOk, forge(message))
	}
	digest := sha256.Sum256(message)
	signature, err := key.Sign(cryptorand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		return nil
	}
	return NewSidecarPresenceKeyAnswer(SidecarPresenceKeyOk, signature)
}

func (self *testPresenceKeyHost) RemovePresenceKey(name string) {
	self.set(func() { delete(self.keys, name) })
}

func (self *testPresenceKeyHost) asked() (asks []string) {
	self.set(func() { asks = slices.Clone(self.asks) })
	return
}

func (self *testPresenceKeyHost) names() (names []string) {
	self.set(func() {
		for name := range self.keys {
			names = append(names, name)
		}
	})
	slices.Sort(names)
	return
}

// An enrolled Sidecar whose device keeps its presence keys in host.
type testPresenceKeyWorld struct {
	host      *testPresenceKeyHost
	local     *Sidecar
	authority *testApprovalsAuthority
	api       *testApprovalsApi
	signer    *sidecarPresenceKeySigner
	source    *sidecarPresenceKeyCoreSource
}

func newTestPresenceKeyWorld(t *testing.T) *testPresenceKeyWorld {
	t.Helper()
	return newTestPresenceKeyWorldWith(t, nil)
}

// The same in an app that makes passkeys too, nil for one that makes none.
func newTestPresenceKeyWorldWith(t *testing.T, passkeys SidecarPresenceSignerSource) *testPresenceKeyWorld {
	t.Helper()
	host := newTestPresenceKeyHost()
	signer, ok := NewSidecarPresenceKeySignersWithPasskeys(host, passkeys).PresenceSigner(testPresenceInstance).(*sidecarPresenceKeySigner)
	if !ok {
		t.Fatal("no signer over a chip that is ready")
	}
	local, authority, api := newTestApprovalsSidecar(t, signer)
	authority.stateLock.Lock()
	authority.covered[bridge.SignedType_SIGNED_KEY_REGISTER] = true
	authority.covered[bridge.SignedType_SIGNED_KEY_REVOKE] = true
	authority.stateLock.Unlock()
	return &testPresenceKeyWorld{
		host: host, local: local, authority: authority, api: api, signer: signer,
		source: &sidecarPresenceKeyCoreSource{
			owner:  local,
			member: testPresenceKeyMember{},
			person: sidecarViewPerson{networkId: local.Core().Identity().NetworkId, memberId: authority.memberId},
		},
	}
}

// A person who stays signed in.
type testPresenceKeyMember struct{}

func (testPresenceKeyMember) current() bool { return true }

// The row the log holds once register landed.
func (self *testPresenceKeyWorld) land(t *testing.T, register *protocol.KeyRegister) {
	t.Helper()
	self.authority.stateLock.Lock()
	defer self.authority.stateLock.Unlock()
	self.authority.liveKeys = append(self.authority.liveKeys, &bridge.KeyRow{
		KeyId: register.GetKeyId(), Alg: register.GetAlg(), PublicKey: register.GetPublicKey(), Purpose: register.GetPurpose(),
		MemberId: register.GetMemberId(), Signer: self.authority.ownId.Bytes(), At: 9, NotAfter: register.GetNotAfter(),
	})
}

// The registrations posted, in order.
func (self *testPresenceKeyWorld) registers(t *testing.T) []*protocol.KeyRegister {
	t.Helper()
	registers := []*protocol.KeyRegister{}
	for _, signed := range self.api.postedStatements(t) {
		if signed.GetType() != uint32(bridge.SignedType_SIGNED_KEY_REGISTER) {
			continue
		}
		register := &protocol.KeyRegister{}
		if err := proto.Unmarshal(signed.GetBody(), register); err != nil {
			t.Fatal(err)
		}
		if err := sidecar.VerifyPresenceRegistration(register, signed); err != nil {
			t.Fatalf("a registration no reader takes: %v", err)
		}
		registers = append(registers, register)
	}
	return registers
}

// Adds a key and lands it.
func (self *testPresenceKeyWorld) add(t *testing.T) *protocol.KeyRegister {
	t.Helper()
	if err := self.source.add(t.Context()); err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		t.Fatal(err)
	}
	registers := self.registers(t)
	if len(registers) == 0 {
		t.Fatal("no registration was posted")
	}
	register := registers[len(registers)-1]
	self.land(t, register)
	return register
}

func (self *testPresenceKeyWorld) standsAt(t *testing.T, want string) sidecarPresenceKeyStanding {
	t.Helper()
	standing, err := self.source.standing(t.Context())
	if err != nil || standing.stateId != want {
		t.Fatalf("the key stands at %q, %v; want %q", standing.stateId, err, want)
	}
	return standing
}

// A chip that can keep no key makes no signer, so another device approves, and no instance reaches another's keys.
func TestSidecarPresenceKeySigners(t *testing.T) {
	if NewSidecarPresenceKeySigners(nil) != nil {
		t.Error("signers over no chip")
	}
	host := newTestPresenceKeyHost()
	signers := NewSidecarPresenceKeySigners(host)
	for _, instance := range []string{"", "a/b", "a\x00"} {
		if signers.PresenceSigner(instance) != nil {
			t.Errorf("a signer for instance %q", instance)
		}
	}
	for _, statusId := range []string{SidecarPresenceKeyOk, SidecarPresenceKeyNoPasscode, SidecarPresenceKeyFailed, "panic", "other"} {
		host.readyId = statusId
		if signers.PresenceSigner(testPresenceInstance) == nil {
			t.Errorf("no signer where the chip says %q: the person is told why at the act", statusId)
		}
	}
	host.readyId = SidecarPresenceKeyUnsupported
	if signers.PresenceSigner(testPresenceInstance) != nil {
		t.Error("a signer on a device with no chip for one")
	}
	// two members of one network on one phone: neither finds or drops the other's key
	mine := &sidecarPresenceKeys{host: host, instance: "network-one-member-one"}
	theirs := &sidecarPresenceKeys{host: host, instance: "network-one-member-two"}
	keyId := bytes.Repeat([]byte{7}, sidecarPresenceKeyIdByteCount)
	host.CreatePresenceKey(mine.name(keyId))
	theirs.host.RemovePresenceKey(theirs.name(keyId))
	if theirs.find(keyId) != SidecarPresenceKeyLost || mine.find(keyId) != SidecarPresenceKeyOk {
		t.Error("a key is reached by another member's instance")
	}
	unbound := &sidecarPresenceKeySigner{keys: &sidecarPresenceKeys{host: host, instance: testPresenceInstance}}
	if unbound.SignWithPresence(base64.StdEncoding.EncodeToString([]byte("act"))) != "" || len(host.asked()) != 0 {
		t.Error("it signed before it had a sidecar")
	}
}

// Register, use and remove, each as the profile's own evidence: a second key is countersigned by the first, and a key
// goes with its own countersignature.
func TestSidecarPresenceKeyLife(t *testing.T) {
	world := newTestPresenceKeyWorld(t)
	world.standsAt(t, SidecarPresenceKeyNone)

	first := world.add(t)
	if first.GetAlg() != bridge.KeyAlg_KEY_ALG_ECDSA_P256_SHA256 || len(first.GetAttestation()) != 0 ||
		len(first.GetKeyId()) != sidecarPresenceKeyIdByteCount || len(first.GetPublicKey()) != 65 ||
		first.GetKeyWebauthn().GetAuthenticatorData() != nil || first.GetKeyWebauthn().GetClientDataJson() != nil {
		t.Fatalf("the registration is not the profile's: %+v", first)
	}
	if names := world.host.names(); len(names) != 1 || names[0] != testPresenceInstance+"/"+hex.EncodeToString(first.GetKeyId()) {
		t.Fatalf("the chip holds %q", names)
	}
	standing := world.standsAt(t, SidecarPresenceKeyOk)
	if standing.key != hex.EncodeToString(first.GetKeyId()) || standing.expiresAtMillis != first.GetNotAfter() || len(standing.others) != 0 {
		t.Fatalf("the page: %+v", standing)
	}

	message := []byte("the bytes of one act")
	evidence, err := sidecarActCheckOf(world.signer, SidecarPresenceActApprove, "mail_send")(message)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(evidence.GetKeyId(), first.GetKeyId()) || evidence.GetAuthenticatorData() != nil || evidence.GetClientDataJson() != nil {
		t.Errorf("the evidence: %+v", evidence)
	}
	digest := sha256.Sum256(message)
	if publicKey, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), first.GetPublicKey()); err != nil || !ecdsa.VerifyASN1(publicKey, digest[:], evidence.GetSignature()) {
		t.Errorf("the signature does not verify: %v", err)
	}
	if asks := world.host.asked(); !slices.Equal(asks, []string{"add_key", "approve mail_send"}) {
		t.Errorf("the person was asked for %q", asks)
	}

	if err := world.source.remove(t.Context(), standing.key); err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		t.Fatal(err)
	}
	posts := world.api.postedStatements(t)
	last := posts[len(posts)-1]
	revoke := &protocol.KeyRevoke{}
	if last.GetType() != uint32(bridge.SignedType_SIGNED_KEY_REVOKE) || proto.Unmarshal(last.GetBody(), revoke) != nil ||
		!bytes.Equal(revoke.GetKeyId(), first.GetKeyId()) || !bytes.Equal(last.GetWebauthn().GetKeyId(), first.GetKeyId()) {
		t.Fatalf("the removal: %+v", last)
	}
	if names := world.host.names(); len(names) != 0 {
		t.Errorf("the chip still holds %q", names)
	}
	if asks := world.host.asked(); asks[len(asks)-1] != "remove_key" {
		t.Errorf("the person was asked for %q", asks)
	}
}

// Each way a check ends without a signature reaches the screen as its own reason, and never as a signature.
func TestSidecarPresenceKeyRefusals(t *testing.T) {
	world := newTestPresenceKeyWorld(t)
	check := sidecarActCheckOf(world.signer, SidecarPresenceActApprove, "")
	fails := func(want string) {
		t.Helper()
		evidence, err := check([]byte("act"))
		if evidence != nil || !errors.Is(err, errSidecarPresenceRefused) || sidecarPresenceIdOf(err) != want {
			t.Errorf("evidence %v, %v with reason %q; want %q", evidence, err, sidecarPresenceIdOf(err), want)
		}
	}
	fails(SidecarPresenceKeyNone)
	register := world.add(t)
	for signId, want := range map[string]string{
		SidecarPresenceKeyRefused: SidecarPresenceKeyRefused, SidecarPresenceKeyNoPasscode: SidecarPresenceKeyNoPasscode,
		SidecarPresenceKeyLockedOut: SidecarPresenceKeyLockedOut, SidecarPresenceKeyLost: SidecarPresenceKeyLost,
		SidecarPresenceKeyFailed: SidecarPresenceKeyFailed, "nil": SidecarPresenceKeyFailed, "panic": SidecarPresenceKeyFailed,
		"": SidecarPresenceKeyFailed, "other": SidecarPresenceKeyFailed,
	} {
		world.host.set(func() { world.host.signId = signId })
		fails(want)
	}
	world.host.set(func() { world.host.signId = SidecarPresenceKeyOk })
	for name, forge := range map[string]func(message []byte) []byte{
		"empty": func(message []byte) []byte { return nil },
		"raw":   func(message []byte) []byte { return make([]byte, 64) },
		"long":  func(message []byte) []byte { return make([]byte, 4096) },
	} {
		world.host.set(func() { world.host.forge = forge })
		if evidence, err := check([]byte("act")); evidence != nil || err == nil {
			t.Errorf("%s: evidence %v, %v", name, evidence, err)
		}
	}
	world.host.set(func() { world.host.forge = nil })

	// the chip answers nothing of it now: no claim that it is lost
	world.host.set(func() { world.host.findId = SidecarPresenceKeyFailed })
	fails(SidecarPresenceKeyFailed)
	world.standsAt(t, SidecarPresenceKeyFailed)
	world.host.set(func() { world.host.findId = SidecarPresenceKeyOk })

	// gone from the chip, as after its passcode was turned off
	world.host.RemovePresenceKey(world.signer.keys.name(register.GetKeyId()))
	fails(SidecarPresenceKeyLost)
	standing := world.standsAt(t, SidecarPresenceKeyLost)
	if standing.key != "" {
		t.Errorf("a lost key can be named: %+v", standing)
	}
	posts := world.api.postCount()
	if err := world.source.remove(t.Context(), hex.EncodeToString(register.GetKeyId())); err == nil || world.api.postCount() != posts {
		t.Errorf("a lost key signed its own removal: %v", err)
	}
	if err := world.source.add(t.Context()); err == nil || world.api.postCount() != posts || len(world.host.names()) != 0 {
		t.Errorf("a key was added beside a lost one, or left behind: %v, %q", err, world.host.names())
	}
}

// Nothing is made without a passcode, nor for a person who left while the device asked, and what was made for nothing
// goes again.
func TestSidecarPresenceKeyAddRefusals(t *testing.T) {
	world := newTestPresenceKeyWorld(t)
	refused := func(want string) {
		t.Helper()
		err := world.source.add(t.Context())
		if err == nil || sidecarPresenceIdOf(err) != want || world.api.postCount() != 0 || len(world.host.names()) != 0 {
			t.Errorf("%v with reason %q, %d posted, %q kept; want %q", err, sidecarPresenceIdOf(err), world.api.postCount(), world.host.names(), want)
		}
	}
	world.host.readyId = SidecarPresenceKeyNoPasscode
	world.standsAt(t, SidecarPresenceKeyNoPasscode)
	refused(SidecarPresenceKeyNoPasscode)
	world.host.readyId = SidecarPresenceKeyOk
	world.host.signId = SidecarPresenceKeyRefused
	refused(SidecarPresenceKeyRefused)
	world.host.signId = SidecarPresenceKeyOk
	memberId := world.authority.memberId
	world.host.asking = func() { world.source.person.memberId = sidecar.NewId() }
	refused("")
	world.source.person.memberId = memberId
	world.host.asking = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := world.source.add(ctx); err == nil || world.api.postCount() != 0 {
		t.Errorf("a cancelled registration: %v", err)
	}
	for _, person := range []sidecarViewPerson{
		{networkId: sidecar.NewId(), memberId: memberId}, {networkId: world.source.person.networkId, memberId: sidecar.NewId()},
	} {
		source := *world.source
		source.person = person
		if _, err := source.standing(t.Context()); err == nil {
			t.Error("another member's page read this device's keys")
		}
	}
}

// The person's keys on other devices are listed, and removed from here while this device's own key works: the way on
// for a device that lost its key.
func TestSidecarPresenceKeyOfOtherDevice(t *testing.T) {
	world := newTestPresenceKeyWorld(t)
	world.add(t)
	otherId, otherKey := sidecar.NewId(), newTestPresenceSigner(t)
	world.authority.admit(otherId, world.authority.memberId, 6)
	row := otherKey.keyRow(t)
	row.MemberId, row.Signer, row.At = world.authority.memberId.Bytes(), otherId.Bytes(), 10
	row.NotAfter = time.Now().Add(time.Hour).UnixMilli()
	world.authority.stateLock.Lock()
	world.authority.otherKeys = map[sidecar.Id][]*bridge.KeyRow{otherId: {row}}
	world.authority.stateLock.Unlock()
	standing := world.standsAt(t, SidecarPresenceKeyOk)
	if len(standing.others) != 1 || standing.others[0].DeviceId != otherId.String() || standing.others[0].Key != hex.EncodeToString(row.KeyId) {
		t.Fatalf("the others: %+v", standing.others)
	}
	if err := world.source.remove(t.Context(), standing.others[0].Key); err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		t.Fatal(err)
	}
	posts := world.api.postedStatements(t)
	revoke := &protocol.KeyRevoke{}
	if err := proto.Unmarshal(posts[len(posts)-1].GetBody(), revoke); err != nil || !bytes.Equal(revoke.GetKeyId(), row.KeyId) {
		t.Errorf("the removal: %+v, %v", revoke, err)
	}
	if len(world.host.names()) != 1 {
		t.Error("this device's own key went with it")
	}
}

// The passkeys of an app: one signer, or none.
type testPasskeys struct {
	signer SidecarPresenceSigner
}

func (self *testPasskeys) PresenceSigner(instance string) SidecarPresenceSigner {
	return self.signer
}

// Refuses, as a person who cancels the platform's own page.
type testRefusingPasskey struct{}

func (testRefusingPasskey) GetAttestation() string { return "" }

func (testRefusingPasskey) SignWithPresence(messageBase64 string) string { return "" }

// A phone that can have either key gets a signer for whichever is there, and one that can have neither gets none.
func TestSidecarPresenceKeySignersWithPasskeys(t *testing.T) {
	passkey := newTestWebAuthnPresenceSigner(t)
	passkeys := &testPasskeys{signer: passkey}
	host := newTestPresenceKeyHost()
	if signer, ok := NewSidecarPresenceKeySignersWithPasskeys(host, passkeys).PresenceSigner(testPresenceInstance).(*sidecarPresenceKeySigner); !ok || signer.passkey != passkey {
		t.Error("no signer of both keys")
	}
	if NewSidecarPresenceKeySignersWithPasskeys(host, passkeys).PresenceSigner("a/b") != nil {
		t.Error("a signer for an instance that is no name")
	}
	if NewSidecarPresenceKeySignersWithPasskeys(nil, passkeys).PresenceSigner(testPresenceInstance) != passkey {
		t.Error("without a chip the passkey signs alone")
	}
	host.readyId = SidecarPresenceKeyUnsupported
	if signer, ok := NewSidecarPresenceKeySignersWithPasskeys(host, passkeys).PresenceSigner(testPresenceInstance).(*sidecarPresenceKeySigner); !ok || signer.passkey != passkey {
		t.Error("a chip that can keep no key took the passkey away")
	}
	for _, none := range []SidecarPresenceSignerSource{nil, &testPasskeys{}} {
		if NewSidecarPresenceKeySignersWithPasskeys(host, none).PresenceSigner(testPresenceInstance) != nil {
			t.Error("a signer where neither key can be had")
		}
	}
}

// A phone that can make no passkey makes the chip's key, and that one signs from then on. The passkey is never asked.
func TestSidecarPresenceKeyInPlaceOfAPasskey(t *testing.T) {
	passkey := newTestWebAuthnPresenceSigner(t)
	world := newTestPresenceKeyWorldWith(t, &testPasskeys{signer: passkey})
	world.standsAt(t, SidecarPresenceKeyNone)
	if world.local.ownPresenceId() != SidecarPresenceKeyNone {
		t.Error("a phone without any key says that it can approve")
	}
	register := world.add(t)
	if register.GetAlg() != bridge.KeyAlg_KEY_ALG_ECDSA_P256_SHA256 {
		t.Fatalf("the key is %s", register.GetAlg())
	}
	world.standsAt(t, SidecarPresenceKeyOk)
	evidence, err := sidecarActCheckOf(world.signer, SidecarPresenceActApprove, "mail_send")([]byte("act"))
	if err != nil || !bytes.Equal(evidence.GetKeyId(), register.GetKeyId()) || len(evidence.GetClientDataJson()) != 0 {
		t.Errorf("the evidence: %+v, %v", evidence, err)
	}
	if asks := world.host.asked(); !slices.Equal(asks, []string{"add_key", "approve mail_send"}) || len(passkey.asked()) != 0 {
		t.Errorf("the chip was asked for %q, the passkey %d times", asks, len(passkey.asked()))
	}
}

// A passkey that this device registered is its approval key: nothing else is offered, it signs, and it goes with its
// own countersignature. The chip is asked for nothing.
func TestSidecarPresenceKeyIsAPasskey(t *testing.T) {
	passkey := newTestWebAuthnPresenceSigner(t)
	passkeys := &testPasskeys{signer: passkey}
	world := newTestPresenceKeyWorldWith(t, passkeys)
	row := passkey.keyRow(t)
	row.Signer, row.At, row.NotAfter = world.authority.ownId.Bytes(), 9, time.Now().Add(time.Hour).UnixMilli()
	world.authority.addMemberKey(row)

	standing := world.standsAt(t, SidecarPresenceKeyOk)
	if standing.key != hex.EncodeToString(row.KeyId) || standing.expiresAtMillis != row.NotAfter || len(standing.others) != 0 {
		t.Fatalf("the page: %+v", standing)
	}
	if state := (&sidecarPresenceKeyViewState{standing: standing}); state.canAdd() {
		t.Error("a phone with a passkey is offered another key")
	}
	if world.local.ownPresenceId() != SidecarPresenceKeyOk {
		t.Error("a phone with a passkey says that another device approves")
	}
	message := []byte("the bytes of one act")
	evidence, err := sidecarActCheckOf(world.signer, SidecarPresenceActApprove, "")(message)
	if err != nil || !bytes.Equal(evidence.GetKeyId(), row.KeyId) || len(evidence.GetClientDataJson()) == 0 {
		t.Fatalf("the evidence: %+v, %v", evidence, err)
	}
	if asked := passkey.asked(); len(asked) != 1 || !bytes.Equal(asked[0], message) {
		t.Errorf("the passkey signed %q", asked)
	}

	// a person who cancels signed nothing, and no other key signs in its place
	world.signer.passkey = testRefusingPasskey{}
	if evidence, err := sidecarActCheckOf(world.signer, SidecarPresenceActApprove, "")(message); evidence != nil || !errors.Is(err, errSidecarPresenceRefused) {
		t.Errorf("a cancelled passkey: %+v, %v", evidence, err)
	}
	world.signer.passkey = passkey

	if err := world.source.remove(t.Context(), standing.key); err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		t.Fatal(err)
	}
	posts := world.api.postedStatements(t)
	last := posts[len(posts)-1]
	revoke := &protocol.KeyRevoke{}
	if last.GetType() != uint32(bridge.SignedType_SIGNED_KEY_REVOKE) || proto.Unmarshal(last.GetBody(), revoke) != nil ||
		!bytes.Equal(revoke.GetKeyId(), row.KeyId) || !bytes.Equal(last.GetWebauthn().GetKeyId(), row.KeyId) {
		t.Fatalf("the removal: %+v", last)
	}
	if asks := world.host.asked(); len(asks) != 0 || len(world.host.names()) != 0 {
		t.Errorf("the chip was asked for %q", asks)
	}
	// nor is the chip needed: a phone that can keep no key in one approves with its passkey all the same
	world.host.set(func() { world.host.readyId = SidecarPresenceKeyUnsupported })
	world.standsAt(t, SidecarPresenceKeyOk)

	// an app that makes no passkeys can't sign with one: the key is lost to it, as before
	world.signer.passkey = nil
	if statusId, _ := world.signer.standing(); statusId != SidecarPresenceKeyLost {
		t.Errorf("a passkey without its platform stands at %q", statusId)
	}
}

// An answer that needs this device's own key is offered only where the key can sign.
func TestSidecarApprovalElsewhere(t *testing.T) {
	card := func(channel string) *sidecarApprovalCard {
		decisions := NewStringList()
		decisions.addAll(SidecarDecisionApprove, SidecarDecisionDeny)
		return sidecarApprovalCardOf(&SidecarApprovalItem{Kind: SidecarApprovalKindRequest, Action: "mail_send", Channel: channel, Decisions: decisions}, nil)
	}
	own, others := card(sidecarApprovalPresenceChannel), card("device")
	own.elsewhere(SidecarPresenceKeyNone)
	others.elsewhere(SidecarPresenceKeyNone)
	if own.row.CanDecide || own.detail.CanApprove || own.detail.CanDeny || own.row.ElsewhereId != SidecarPresenceKeyNone || own.detail.ElsewhereId != SidecarPresenceKeyNone {
		t.Errorf("an own request with no key: %+v", own.detail)
	}
	if !others.row.CanDecide || !others.detail.CanApprove || others.row.ElsewhereId != "" {
		t.Errorf("another device's request: %+v", others.detail)
	}

	world := newTestPresenceKeyWorld(t)
	if id := world.local.ownPresenceId(); id != SidecarPresenceKeyNone {
		t.Errorf("no key: %q", id)
	}
	world.add(t)
	if id := world.local.ownPresenceId(); id != SidecarPresenceKeyOk {
		t.Errorf("a key: %q", id)
	}
	if id := (&Sidecar{local: world.local.Core()}).ownPresenceId(); id != SidecarPresenceKeyUnsupported {
		t.Errorf("no signer: %q", id)
	}
	if id := (&Sidecar{remote: struct{ sidecarBackend }{}}).ownPresenceId(); id != SidecarPresenceKeyOk {
		t.Errorf("a daemon signs: %q", id)
	}
}

// Keys and changes of a page, each held until the test lets it go.
type testPresenceKeyViewSource struct {
	stateLock sync.Mutex
	stands    sidecarPresenceKeyStanding
	err       error
	changes   []string
}

func (self *testPresenceKeyViewSource) follow(ctx context.Context, changed func()) {}

func (self *testPresenceKeyViewSource) standing(ctx context.Context) (sidecarPresenceKeyStanding, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stands, nil
}

func (self *testPresenceKeyViewSource) make(change string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changes = append(self.changes, change)
	return self.err
}

func (self *testPresenceKeyViewSource) add(ctx context.Context) error { return self.make("add") }

func (self *testPresenceKeyViewSource) remove(ctx context.Context, key string) error {
	return self.make("remove " + key)
}

// The page offers what the key's standing allows, runs one change at a time, and says what came of it.
func TestSidecarPresenceKeyView(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testPresenceKeyViewSource{stands: sidecarPresenceKeyStanding{stateId: SidecarPresenceKeyNone}}
		page := newSidecarPresenceKeyViewController(ownerCtx, testPresenceKeyMember{}, source, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
		sidecarViewSettle()
		if view := page.GetSnapshot(); view.StateId != SidecarPresenceKeyNone || !view.CanAdd || view.CanRemove || view.OutcomeId != "" {
			t.Fatalf("no key: %+v", view)
		}
		page.Remove("")
		page.Remove("ab")
		sidecarViewSettle()
		if len(source.changes) != 0 {
			t.Errorf("removed what is not there: %q", source.changes)
		}
		for _, end := range []struct {
			err       error
			outcomeId string
			presence  string
		}{
			{&sidecarPresenceKeyError{statusId: SidecarPresenceKeyLockedOut}, SidecarPresenceKeyOutcomeNotConfirmed, SidecarPresenceKeyLockedOut},
			{sidecar.ErrSidecarApprovalNotEligible, SidecarPresenceKeyOutcomeRefused, ""},
			{sidecar.ErrSidecarActPending, SidecarPresenceKeyOutcomeSending, ""},
			{nil, SidecarPresenceKeyOutcomeAdded, ""},
		} {
			source.stateLock.Lock()
			source.err = end.err
			source.stateLock.Unlock()
			page.Add()
			sidecarViewSettle()
			if view := page.GetSnapshot(); view.OutcomeId != end.outcomeId || view.OutcomePresenceId != end.presence || view.ChangingId != "" {
				t.Errorf("%v: %+v", end.err, view)
			}
		}
		page.DismissOutcome()
		source.stateLock.Lock()
		source.stands = sidecarPresenceKeyStanding{stateId: SidecarPresenceKeyOk, key: "0a", others: []*SidecarPresenceKeyRow{{Key: "0b"}}}
		source.changes = nil
		source.stateLock.Unlock()
		page.Refresh()
		sidecarViewSettle()
		page.Add()
		page.Remove("0c")
		page.Remove("0b")
		sidecarViewSettle()
		page.Remove("")
		sidecarViewSettle()
		if !slices.Equal(source.changes, []string{"remove 0b", "remove 0a"}) {
			t.Errorf("the changes: %q", source.changes)
		}
		source.stateLock.Lock()
		source.stands = sidecarPresenceKeyStanding{stateId: SidecarPresenceKeyLost}
		source.stateLock.Unlock()
		page.Refresh()
		sidecarViewSettle()
		if view := page.GetSnapshot(); view.CanAdd || view.CanRemove {
			t.Errorf("a lost key: %+v", view)
		}
	})
}

// The person's only device asks for a recovery code before the first key, and makes one without it only when told so.
func TestSidecarPresenceKeyViewAsksForARecoveryCodeFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testPresenceKeyViewSource{stands: sidecarPresenceKeyStanding{stateId: SidecarPresenceKeyNone, asksRecoveryCode: true}}
		page := newSidecarPresenceKeyViewController(ownerCtx, testPresenceKeyMember{}, source, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
		sidecarViewSettle()
		if view := page.GetSnapshot(); !view.CanAdd || !view.AsksRecoveryCode {
			t.Fatalf("no key and no code: %+v", view)
		}
		page.Add()
		sidecarViewSettle()
		if len(source.changes) != 0 {
			t.Fatalf("a key was made unasked: %q", source.changes)
		}
		page.AddWithoutRecoveryCode()
		sidecarViewSettle()
		if !slices.Equal(source.changes, []string{"add"}) {
			t.Errorf("the changes: %q", source.changes)
		}
		// the person made a code meanwhile
		source.stateLock.Lock()
		source.stands.asksRecoveryCode = false
		source.changes = nil
		source.stateLock.Unlock()
		page.Refresh()
		sidecarViewSettle()
		page.Add()
		sidecarViewSettle()
		if view := page.GetSnapshot(); view.AsksRecoveryCode || !slices.Equal(source.changes, []string{"add"}) {
			t.Errorf("with a code: %+v, %q", view, source.changes)
		}
	})
}

// The phone's own prompt covers the app, which then reports that it left. The sidecar goes on for as long as the
// person is asked, past the grace of a leaving app, and a moment longer to send what they signed. A refusal ends it.
func TestSidecarPresenceKeyPromptKeepsTheSidecarUp(t *testing.T) {
	local, clock := openForegroundTestSdk(t, SidecarHostClassIos, false)
	host := newTestPresenceKeyHost()
	signer := &sidecarPresenceKeySigner{keys: &sidecarPresenceKeys{host: host, instance: testPresenceInstance}}
	signer.bind(local.ctx, local.Core())
	keyId := bytes.Repeat([]byte{7}, sidecarPresenceKeyIdByteCount)
	host.CreatePresenceKey(signer.keys.name(keyId))
	local.SetForeground(true)
	pausedAsking := true
	host.asking = func() {
		local.SetForeground(false)
		clock.Advance(sidecarPresencePromptTimeout - time.Second)
		pausedAsking = local.GetPaused()
	}
	provider := signer.provider(sidecarPresenceAct{id: SidecarPresenceActApprove})
	if _, err := provider.Assert(t.Context(), keyId, []byte("act")); err != nil {
		t.Fatal(err)
	}
	if pausedAsking {
		t.Error("the sidecar paused under the prompt")
	}
	if local.GetPaused() {
		t.Error("the sidecar paused before what was signed is sent")
	}
	clock.Advance(sidecarPresenceSendTimeout)
	if !local.GetPaused() {
		t.Error("the prompt is gone, and the sidecar stays up in the background")
	}

	local.SetForeground(true)
	host.signId = SidecarPresenceKeyRefused
	if _, err := provider.Assert(t.Context(), keyId, []byte("act")); err == nil {
		t.Fatal("a refused act was signed")
	}
	if !local.GetPaused() {
		t.Error("the person refused, and the sidecar stays up in the background")
	}
}
