//go:build js && wasm && sidecar_page

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
	"google.golang.org/protobuf/proto"
)

func browserPresenceTestClientData(t *testing.T, kind, origin string, challenge []byte, crossed bool) []byte {
	t.Helper()
	data := map[string]any{"type": kind, "challenge": base64.RawURLEncoding.EncodeToString(challenge), "crossOrigin": crossed}
	if origin != "" {
		data["origin"] = origin
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestBrowserPresenceRegistrationChecksES256AndConsumesReply(t *testing.T) {
	for _, curve := range []elliptic.Curve{elliptic.P256(), elliptic.P384()} {
		t.Run(curve.Params().Name, func(t *testing.T) {
			ceremony, err := newBrowserPresenceCreate(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			prompt := ceremony.prompt()
			if len(prompt.Challenge) != sha256.Size || len(prompt.UserId) != 16 || len(prompt.CredentialId) != 0 {
				t.Fatal("invalid registration prompt")
			}
			privateKey, err := ecdsa.GenerateKey(curve, rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			spki, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			id := []byte("credential")
			reply := browserPresenceRegistration{CredentialId: id, PublicKeySpki: spki,
				ClientDataJson: browserPresenceTestClientData(t, "webauthn.create", "https://ur.io", prompt.Challenge, false)}
			prompt.Challenge[0] ^= 1
			key, err := ceremony.completeRegistration(reply)
			if curve != elliptic.P256() {
				if !errors.Is(err, errBrowserPresenceCeremony) || key != nil {
					t.Fatalf("non-ES256 registration returned %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			point, err := privateKey.PublicKey.Bytes()
			digest := sha256.Sum256(id)
			if err != nil || !bytes.Equal(point, key.PublicKey) || !bytes.Equal(digest[:16], key.KeyId) || !bytes.Equal(id, key.CredentialId) {
				t.Fatal("registration changed the credential or its public key")
			}
			id[0] ^= 1
			if !bytes.Equal(digest[:16], browserPresenceKeyId(key.CredentialId)) {
				t.Fatal("registration retained mutable reply data")
			}
			if again, err := ceremony.completeRegistration(reply); again != nil || !errors.Is(err, errBrowserPresenceCeremony) {
				t.Fatalf("registration reply replay returned %v", err)
			}
			for _, bad := range []struct{ name, origin string }{
				{name: "another origin", origin: "https://page.presence.test"},
				{name: "key origin", origin: "https://sidecar.ur.io"},
				{name: "missing origin"},
			} {
				t.Run(bad.name, func(t *testing.T) {
					ceremony, err := newBrowserPresenceCreate(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					reply := browserPresenceRegistration{CredentialId: key.CredentialId, PublicKeySpki: spki,
						ClientDataJson: browserPresenceTestClientData(t, "webauthn.create", bad.origin, ceremony.prompt().Challenge, false)}
					if rejected, err := ceremony.completeRegistration(reply); rejected != nil || !errors.Is(err, errBrowserPresenceCeremony) {
						t.Fatalf("unlisted registration origin returned %v", err)
					}
				})
			}
		})
	}
}

func browserPresenceTestDecisionBytes(t *testing.T, selected uint32) []byte {
	t.Helper()
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(&protocol.ApprovalDecision{Selected: []uint32{selected}})
	if err != nil {
		t.Fatal(err)
	}
	statement := bridge.SignedBytesSha256(sidecar.ApprovalPurpose, bridge.SignedType_SIGNED_APPROVAL_DECISION, body)
	root, err := bridge.PresenceActRoot([][sha256.Size]byte{statement})
	if err != nil {
		t.Fatal(err)
	}
	return bridge.PresenceActBytes([]byte("fixture device"), 1, root)
}

func TestBrowserPresenceAssertionBindsTheExactDecisionAndCredential(t *testing.T) {
	selectedZero := browserPresenceTestDecisionBytes(t, 0)
	selectedOne := browserPresenceTestDecisionBytes(t, 1)
	keyProof := bridge.SignedBytes(sidecar.PresenceKeyProofPurpose, bridge.SignedType_SIGNED_KEY_REGISTER, []byte("fixture registration"))
	for _, c := range []struct {
		name      string
		operation browserPresenceOperation
		message   []byte
		answer    []byte
		wrongId   bool
		crossed   bool
		canceled  bool
		ok        bool
	}{
		{name: "event zero explicitly selected", operation: browserPresenceDecide, message: selectedZero, answer: selectedZero, ok: true},
		{name: "registration proof", operation: browserPresenceProveRegistration, message: keyProof, answer: keyProof, ok: true},
		{name: "selection changed", operation: browserPresenceDecide, message: selectedZero, answer: selectedOne},
		{name: "registration proof submitted for decision", operation: browserPresenceDecide, message: selectedZero, answer: keyProof},
		{name: "other credential", operation: browserPresenceDecide, message: selectedZero, answer: selectedZero, wrongId: true},
		{name: "nested ceremony", operation: browserPresenceDecide, message: selectedZero, answer: selectedZero, crossed: true},
		{name: "originating context canceled", operation: browserPresenceDecide, message: selectedZero, answer: selectedZero, canceled: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			id := []byte("fixture credential")
			ceremony, err := newBrowserPresenceAssertion(ctx, c.operation, id, c.message)
			if err != nil {
				t.Fatal(err)
			}
			request := ceremony.prompt()
			expected := sha256.Sum256(c.message)
			if !bytes.Equal(request.Challenge, expected[:]) || !bytes.Equal(request.CredentialId, id) || len(request.UserId) != 0 {
				t.Fatal("prompt differs from the native message or credential")
			}
			answer := sha256.Sum256(c.answer)
			if c.wrongId {
				id = []byte("other credential")
			}
			if c.canceled {
				cancel()
			}
			reply := browserPresenceAssertion{CredentialId: id,
				ClientDataJson: browserPresenceTestClientData(t, "webauthn.get", "https://page.presence.test", answer[:], c.crossed),
				// Candidate bytes only. The shared verifier checks their signature.
				AuthenticatorData: bytes.Repeat([]byte{1}, 37), Signature: bytes.Repeat([]byte{2}, 8)}
			evidence, err := ceremony.completeAssertion(reply)
			if !c.ok {
				wantErr := error(errBrowserPresenceCeremony)
				if c.canceled {
					wantErr = context.Canceled
				}
				if evidence != nil || !errors.Is(err, wantErr) {
					t.Fatalf("refusal returned %v, want %v", err, wantErr)
				}
			} else if err != nil || !bytes.Equal(evidence.GetKeyId(), browserPresenceKeyId(id)) ||
				!bytes.Equal(evidence.GetAuthenticatorData(), reply.AuthenticatorData) ||
				!bytes.Equal(evidence.GetClientDataJson(), reply.ClientDataJson) || !bytes.Equal(evidence.GetSignature(), reply.Signature) {
				t.Fatalf("candidate evidence changed: %v", err)
			}
			if again, err := ceremony.completeAssertion(reply); again != nil || !errors.Is(err, errBrowserPresenceCeremony) {
				t.Fatalf("assertion reply replay returned %v", err)
			}
		})
	}
}
