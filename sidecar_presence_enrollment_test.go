//go:build !ios_extension && !js && !ios && !android && !sidecar_http

// QD-2041 on a local synthetic enrollment, the existing WebAuthn signer
// fixture and the real core's registration and double signature checks.
package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A platform with one fresh synthetic key. It does not share the existing
// signer's allow list, even when the device already has a live credential.
type testPresenceRegistration struct {
	key       *testWebAuthnPresenceSigner
	current   func() bool
	mode      string
	creates   int
	proofs    int
	challenge []byte
	handle    []byte
}

// Session and enrollment standing as seen at each native callback.
func (self *testPresenceRegistration) Current() bool {
	return self.current == nil || self.current()
}

// An attestation-none ES256 credential in canonical CBOR for ur.io, with
// user presence, user verification and the attested credential data flag.
func (self *testPresenceRegistration) CreateCredential(challenge, handle []byte) string {
	self.creates++
	self.challenge = bytes.Clone(challenge)
	self.handle = bytes.Clone(handle)
	switch self.mode {
	case "cancel":
		return ""
	case "mutate":
		challenge[0] ^= 1
	case "malformed":
		return "{}"
	}
	client := fmt.Appendf(nil, `{"type":"webauthn.create","origin":"https://ur.io","challenge":%q}`, base64.RawURLEncoding.EncodeToString(challenge))
	point, err := self.key.key.PublicKey.Bytes()
	if err != nil {
		return ""
	}
	rp := sha256.Sum256([]byte("ur.io"))
	auth := append(rp[:], 0x45)
	auth = append(auth, make([]byte, 4+16)...)
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(self.key.keyId)))
	auth = append(auth, self.key.keyId...)
	// EC2, ES256, P-256 and the uncompressed public point's coordinates.
	auth = append(auth, 0xa5, 1, 2, 3, 0x26, 0x20, 1, 0x21, 0x58, 32)
	auth = append(auth, point[1:33]...)
	auth = append(auth, 0x22, 0x58, 32)
	auth = append(auth, point[33:]...)
	object := []byte("\xa3\x63fmt\x64none\x67attStmt\xa0\x68authData\x58")
	object = append(object, byte(len(auth)))
	object = append(object, auth...)
	return PresenceCreationFromWebAuthn(self.key.keyId, client, object)
}

// Fresh proof over the exact bytes requested by the core.
func (self *testPresenceRegistration) ProveCredential(id []byte, message string) string {
	self.proofs++
	if !bytes.Equal(self.key.keyId, id) || self.mode == "decline" {
		return ""
	}
	if self.mode == "other" {
		message = base64.StdEncoding.EncodeToString([]byte("a different act"))
	}
	return self.key.SignWithPresence(message)
}

// The first key proves itself. A later one needs both keys. The authority,
// independently of a posted act, decides which ids are available to the host.
func TestSidecarPresenceRegistration(t *testing.T) {
	testSidecarPresenceRegistration(t, "first")
}

// The next key must be countersigned by the prior live key.
func TestSidecarPresenceRegistrationSecond(t *testing.T) {
	testSidecarPresenceRegistration(t, "second")
}

// Posting alone cannot make a pending key available to the host.
func TestSidecarPresenceRegistrationPending(t *testing.T) {
	testSidecarPresenceRegistration(t, "pending")
}

// Observe each stage of a single synthetic registration.
func testSidecarPresenceRegistration(t *testing.T, scenario string) {
	t.Helper()
	previous := newTestWebAuthnPresenceSigner(t)
	local, authority, api := newTestApprovalsSidecar(t, previous)
	identity := local.Core().Identity()
	network, member := identity.NetworkId.String(), authority.memberId.String()
	row := func(key *testWebAuthnPresenceSigner) *bridge.KeyRow {
		value := key.keyRow(t)
		value.MemberId = authority.memberId.Bytes()
		value.Signer = identity.SidecarId.Bytes()
		value.At = 9
		value.NotAfter = time.Now().Add(time.Hour).UnixMilli()
		return value
	}
	old := row(previous)
	authority.stateLock.Lock()
	authority.covered[bridge.SignedType_SIGNED_KEY_REGISTER] = true
	if scenario == "second" {
		authority.liveKeys = []*bridge.KeyRow{old}
	}
	authority.stateLock.Unlock()
	host := &testPresenceRegistration{key: newTestWebAuthnPresenceSigner(t)}
	fresh := row(host.key)
	committed := false
	host.current = func() bool {
		if !committed && api.postCount() > 0 && scenario != "pending" {
			authority.stateLock.Lock()
			authority.liveKeys = append(authority.liveKeys, fresh)
			authority.stateLock.Unlock()
			committed = true
		}
		return true
	}
	err := local.RegisterPresenceKey(network, member, identity.Generation, "https://ur.io", true, host)
	if scenario == "pending" {
		if !errors.Is(err, sidecar.ErrSidecarActPending) {
			t.Fatalf("pending key: %v", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	posts := api.postedStatements(t)
	if len(posts) != 1 || host.creates != 1 || host.proofs != 1 ||
		len(host.challenge) != sha256.Size || len(host.handle) != sha256.Size ||
		bytes.Equal(host.challenge, host.handle) {
		t.Fatal("missing challenge, user handle or separate key proof")
	}
	signed := posts[0]
	register := &protocol.KeyRegister{}
	if proto.Unmarshal(signed.GetBody(), register) != nil ||
		sidecar.VerifyPresenceRegistration(register, signed) != nil ||
		!bytes.Equal(register.GetKeyId(), fresh.KeyId) ||
		bridge.VerifySigned(signed, bridge.SignedPurposeAuthority, bridge.SignedType_SIGNED_KEY_REGISTER,
			bridge.SignedKeyAlgSigning, identity.IdentityPublicKey) != nil {
		t.Fatal("invalid registration proof or identity signature")
	}
	if scenario == "second" {
		if len(previous.asked()) != 1 || sidecar.VerifyPresenceSigned(signed, bridge.SignedPurposeAuthority,
			bridge.SignedType_SIGNED_KEY_REGISTER, identity.IdentityPublicKey, old) != nil {
			t.Fatal("existing signer did not countersign")
		}
	} else if signed.Webauthn != nil || len(previous.asked()) != 0 {
		t.Fatal("first key used a standing signer")
	}
	ids, err := local.RegisteredPresenceKeyIds(network, member, identity.Generation)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for i := 0; i < ids.Len(); i++ {
		if ids.Get(i) == base64.StdEncoding.EncodeToString(fresh.KeyId) {
			found = true
		}
	}
	if found != committed {
		t.Fatal("pending and committed credentials confused")
	}
}

// Reject unsupported hosts, stale membership and changes during native calls.
// Invalid answers never issue a registration statement.
func TestSidecarPresenceRegistrationRefusals(t *testing.T) {
	local, authority, api := newTestApprovalsSidecar(t, newTestWebAuthnPresenceSigner(t))
	identity := local.Core().Identity()
	network, member := identity.NetworkId.String(), authority.memberId.String()
	generation := identity.Generation
	origin := "https://ur.io"
	if PresenceRegistrationOriginAllowed("") || PresenceRegistrationOriginAllowed("android:apk-key-hash:untrusted") {
		t.Fatal("unconfigured release origin admitted")
	}
	host := &testPresenceRegistration{key: newTestWebAuthnPresenceSigner(t)}
	remote := &Sidecar{ctx: t.Context(), remote: struct{ sidecarBackend }{}, presenceSigner: newTestWebAuthnPresenceSigner(t)}
	for _, owner := range []*Sidecar{nil, {}, {closed: true}, remote} {
		if owner.RegisterPresenceKey(network, member, generation, origin, true, host) == nil {
			t.Fatal("unsupported host")
		}
		if ids, err := owner.RegisteredPresenceKeyIds(network, member, generation); err == nil || ids != nil {
			t.Fatal("unsupported list")
		}
	}
	if local.RegisterPresenceKey(network, member, generation, origin, false, host) == nil ||
		local.RegisterPresenceKey(network, member, generation, "android:apk-key-hash:untrusted", true, host) == nil ||
		local.RegisterPresenceKey(network, member, generation+1, origin, true, host) == nil ||
		local.RegisterPresenceKey(network, sidecar.NewId().String(), generation, origin, true, host) == nil ||
		local.RegisterPresenceKey(sidecar.NewId().String(), member, generation, origin, true, host) == nil ||
		host.creates != 0 {
		t.Fatal("prompted before authorization")
	}
	for _, mode := range []string{"cancel", "mutate", "malformed", "decline", "other", "changed", "expired"} {
		host := &testPresenceRegistration{key: newTestWebAuthnPresenceSigner(t), mode: mode}
		host.current = func() bool {
			return !(mode == "changed" && host.creates > 0 || mode == "expired" && host.proofs > 0)
		}
		if local.RegisterPresenceKey(network, member, generation, origin, true, host) == nil ||
			host.creates != 1 || api.postCount() != 0 {
			t.Fatalf("unexpected registration in %s", mode)
		}
	}
}

// A cancelled or consumed ceremony cannot supply a second key or proof.
func TestSidecarPresenceRegistrationReplay(t *testing.T) {
	host := &testPresenceRegistration{key: newTestWebAuthnPresenceSigner(t)}
	provider := &sidecarPresenceProvider{origin: "https://ur.io", host: host, current: host.Current}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := provider.Register(ctx); err == nil || host.creates != 0 {
		t.Fatal("prompted on cancellation")
	}
	key, err := provider.Register(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Register(t.Context()); err == nil || host.creates != 1 {
		t.Fatal("repeated create")
	}
	if _, err := provider.Assert(t.Context(), []byte("another"), []byte("proof")); err == nil || host.proofs != 0 {
		t.Fatal("wrong credential")
	}
	if _, err := provider.Assert(t.Context(), key.KeyId, []byte("proof")); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Assert(t.Context(), key.KeyId, []byte("proof")); err == nil || host.proofs != 1 || provider.Holds(key.KeyId) {
		t.Fatal("repeated staged proof")
	}
}

// The new key's own proof cannot replace the existing key required by
// the standing authority. Revalidate its device and grant after the get.
func TestSidecarPresenceRegistrationStanding(t *testing.T) {
	testSidecarPresenceRegistrationStanding(t, "other-device")
}

// Recheck the grant after the native prompt returns.
func TestSidecarPresenceRegistrationStandingRevoked(t *testing.T) {
	testSidecarPresenceRegistrationStanding(t, "revoked-after-get")
}

// Try an unusable standing signer with a fresh device and grant.
func testSidecarPresenceRegistrationStanding(t *testing.T, mode string) {
	t.Helper()
	previous := newTestWebAuthnPresenceSigner(t)
	local, authority, api := newTestApprovalsSidecar(t, previous)
	identity := local.Core().Identity()
	old := previous.keyRow(t)
	old.MemberId = authority.memberId.Bytes()
	old.Signer = identity.SidecarId.Bytes()
	old.NotAfter = time.Now().Add(time.Hour).UnixMilli()
	old.At = 1
	if mode == "other-device" {
		old.Signer = sidecar.NewId().Bytes()
	}
	authority.stateLock.Lock()
	authority.liveKeys = []*bridge.KeyRow{old}
	authority.covered[bridge.SignedType_SIGNED_KEY_REGISTER] = true
	authority.stateLock.Unlock()
	host := &testPresenceRegistration{key: newTestWebAuthnPresenceSigner(t)}
	host.current = func() bool {
		if mode == "revoked-after-get" && len(previous.asked()) != 0 {
			authority.stateLock.Lock()
			authority.liveKeys = nil
			authority.stateLock.Unlock()
		}
		return true
	}
	err := local.RegisterPresenceKey(identity.NetworkId.String(), authority.memberId.String(), identity.Generation, "https://ur.io", true, host)
	if err == nil || api.postCount() != 0 || (mode == "other-device" && len(previous.asked()) != 0) ||
		(mode == "revoked-after-get" && len(previous.asked()) != 1) {
		t.Fatal("other or revoked standing key authorized a registration")
	}
}
