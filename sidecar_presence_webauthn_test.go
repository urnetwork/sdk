//go:build !ios_extension && !js && !ios && !android

package sdk

// AN-5's encoder against the core's checked vectors and the installed app signer on a presence-covered act.

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Supplies the fields a platform authenticator returns to the SDK binding.
func encodeTestWebAuthnAssertion(evidence *bridge.WebAuthnEvidence) string {
	encode := base64.StdEncoding.EncodeToString
	return PresenceEvidenceFromWebAuthnAssertion(
		encode(evidence.GetKeyId()),
		encode(evidence.GetAuthenticatorData()),
		encode(evidence.GetClientDataJson()),
		encode(evidence.GetSignature()),
	)
}

func TestPresenceEvidenceFromWebAuthnAssertionMatchesCoreVectors(t *testing.T) {
	decodeHex := func(value string) []byte {
		data, err := hex.DecodeString(value)
		if err != nil {
			t.Fatal("the core fixture has invalid hex")
		}
		return data
	}
	vectors := &testPresenceVectorFile{}
	if err := json.Unmarshal(testPresenceVectorsJson, vectors); err != nil {
		t.Fatal("the core fixture has invalid JSON")
	}
	var keyRow *bridge.KeyRow
	for _, key := range vectors.Keys {
		if key.Name == "webauthn-es256" {
			keyRow = &bridge.KeyRow{
				KeyId:     decodeHex(key.KeyId),
				Alg:       bridge.KeyAlg_KEY_ALG_WEBAUTHN_ES256,
				PublicKey: decodeHex(key.PublicKey),
				Purpose:   bridge.KeyPurpose_KEY_PURPOSE_PRESENCE,
			}
			break
		}
	}
	if keyRow == nil {
		t.Fatal("the core fixture has no WebAuthn key")
	}
	var accepted, refused bool
	for _, vector := range vectors.Countersignatures {
		if vector.Key != "webauthn-es256" {
			continue
		}
		signed := &bridge.Signed{}
		if err := proto.Unmarshal(decodeHex(vector.Signed), signed); err != nil || signed.GetWebauthn() == nil {
			t.Fatal("the core fixture has an invalid Signed message or no WebAuthn evidence")
		}
		expected := proto.CloneOf(signed.GetWebauthn())
		expected.ActSize = 0
		expected.ActIndex = 0
		expected.ActPath = nil
		expectedWire, err := proto.Marshal(expected)
		if err != nil {
			t.Fatal("the core fixture has malformed evidence")
		}
		encoded := encodeTestWebAuthnAssertion(expected)
		if encoded != base64.StdEncoding.EncodeToString(expectedWire) {
			t.Fatalf("%s changed the assertion bytes", vector.Name)
		}
		signer := &testVectorPresenceSigner{answer: encoded}
		evidence, err := sidecarPresenceCheckOf(signer)([]byte("synthetic act bytes"))
		if err != nil || !proto.Equal(expected, evidence) {
			t.Fatalf("%s failed to cross the app signer", vector.Name)
		}
		evidence.ActSize = signed.GetWebauthn().GetActSize()
		evidence.ActIndex = signed.GetWebauthn().GetActIndex()
		evidence.ActPath = signed.GetWebauthn().GetActPath()
		signed.Webauthn = evidence
		verdict := sidecar.VerifyPresenceCountersignature(signed, vector.Purpose, keyRow)
		if vector.Refusal == "" {
			if verdict != nil {
				t.Fatalf("%s was refused by the core verifier", vector.Name)
			}
			accepted = true
		} else {
			want := testPresenceVectorRefusals[vector.Refusal]
			if want == nil || !errors.Is(verdict, want) {
				t.Fatalf("%s received a different verdict from the core verifier", vector.Name)
			}
			refused = true
		}
	}
	if !accepted || !refused {
		t.Error("the WebAuthn fixtures must cover acceptance and refusal")
	}
}

func TestPresenceEvidenceFromWebAuthnAssertionRejectsMalformedParts(t *testing.T) {
	settings := defaultSidecarPresenceAssertionSettings()
	encode := base64.StdEncoding.EncodeToString
	keyId := []byte{1}
	authenticatorData := make([]byte, settings.authenticatorDataMinByteCount)
	clientData := []byte(`{"type":"webauthn.get","challenge":"synthetic","origin":"https://example.invalid"}`)
	signature := []byte{0x30, 6, 2, 1, 1, 2, 1, 1}
	parts := [4]string{encode(keyId), encode(authenticatorData), encode(clientData), encode(signature)}
	call := func(parts [4]string) string {
		return PresenceEvidenceFromWebAuthnAssertion(parts[0], parts[1], parts[2], parts[3])
	}
	if call(parts) == "" {
		t.Fatal("the structurally valid assertion was refused")
	}
	for index := range parts {
		for _, malformed := range []string{"", "!!!!", parts[index] + "\n"} {
			bad := parts
			bad[index] = malformed
			if call(bad) != "" {
				t.Errorf("an empty or malformed base64 part at index %d was accepted", index)
			}
		}
	}
	for _, test := range []struct {
		name  string
		index int
		value string
	}{
		{name: "base64 with nonzero pad bits", index: 0, value: "AR=="},
		{name: "base64 without padding", index: 0, value: "AQ"},
		{name: "base64url alphabet", index: 0, value: "_w=="},
		{name: "key id over the config bound", index: 0, value: encode(make([]byte, settings.keyIdMaxByteCount+1))},
		{name: "short authenticator data", index: 1, value: encode(authenticatorData[:len(authenticatorData)-1])},
		{name: "invalid client data JSON", index: 2, value: encode([]byte("{"))},
		{name: "client data array", index: 2, value: encode([]byte("[]"))},
		{name: "missing client data fields", index: 2, value: encode([]byte("{}"))},
		{name: "non-string client data field", index: 2, value: encode([]byte(`{"type":"webauthn.get","challenge":1,"origin":"https://example.invalid"}`))},
		{name: "client data with invalid UTF-8", index: 2, value: encode(bytes.Replace(clientData, []byte("synthetic"), []byte{0xff}, 1))},
		{name: "short DER", index: 3, value: encode(signature[:len(signature)-1])},
		{name: "extra DER field", index: 3, value: encode([]byte{0x30, 9, 2, 1, 1, 2, 1, 1, 2, 1, 1})},
		{name: "trailing DER bytes", index: 3, value: encode(append(bytes.Clone(signature), 0))},
		{name: "negative DER integer", index: 3, value: encode([]byte{0x30, 6, 2, 1, 0xff, 2, 1, 1})},
		{name: "nonminimal DER integer", index: 3, value: encode([]byte{0x30, 7, 2, 2, 0, 1, 2, 1, 1})},
		{name: "oversized DER", index: 3, value: encode(make([]byte, settings.signatureMaxByteCount+1))},
	} {
		bad := parts
		bad[test.index] = test.value
		if call(bad) != "" {
			t.Errorf("%s was accepted", test.name)
		}
	}
	parts[0] = encode(make([]byte, settings.keyIdMaxByteCount))
	if call(parts) == "" {
		t.Error("a key id at the config bound was refused")
	}
}

func TestPresenceEvidenceFromWebAuthnAssertionBoundsEncoding(t *testing.T) {
	settings := defaultSidecarPresenceAssertionSettings()
	encode := base64.StdEncoding.EncodeToString
	keyId := encode([]byte{1})
	authenticatorData := encode(make([]byte, settings.authenticatorDataMinByteCount))
	signature := encode([]byte{0x30, 6, 2, 1, 1, 2, 1, 1})
	if PresenceEvidenceFromWebAuthnAssertion(keyId, authenticatorData, strings.Repeat("A", settings.encodedEvidenceMaxByteCount), signature) != "" {
		t.Error("the encoder took input above the aggregate bound")
	}

	// Padding this valid JSON fills the input budget. The protobuf's field tags and lengths make the answer larger.
	clientData := `{"type":"webauthn.get","challenge":"synthetic","origin":"https://example.invalid"}`
	remainingByteCount := settings.encodedEvidenceMaxByteCount - len(keyId) - len(authenticatorData) - len(signature)
	clientDataByteCount := base64.StdEncoding.DecodedLen(remainingByteCount)
	clientData += strings.Repeat(" ", clientDataByteCount-len(clientData))
	if PresenceEvidenceFromWebAuthnAssertion(keyId, authenticatorData, encode([]byte(clientData)), signature) != "" {
		t.Error("the encoder returned evidence above the bound")
	}
}

type testEncodingWebAuthnPresenceSigner struct {
	*testWebAuthnPresenceSigner
	mode            atomic.Int32
	encodedEvidence atomic.Bool
}

func (self *testEncodingWebAuthnPresenceSigner) SignWithPresence(messageBase64 string) string {
	self.encodedEvidence.Store(false)
	mode := testPresenceMode(self.mode.Load())
	if mode == testPresencePanic {
		panic("synthetic presence signer panic")
	}
	wire, err := base64.StdEncoding.DecodeString(self.testWebAuthnPresenceSigner.SignWithPresence(messageBase64))
	if err != nil || len(wire) == 0 {
		return ""
	}
	evidence := &bridge.WebAuthnEvidence{}
	if err := proto.Unmarshal(wire, evidence); err != nil {
		return ""
	}
	switch mode {
	case testPresenceGarbage:
		// DER with r=0 has integer shape and cannot verify as an ECDSA signature.
		evidence.Signature = []byte{0x30, 6, 2, 1, 0, 2, 1, 1}
	case testPresenceRefuse:
		evidence.AuthenticatorData = []byte{0}
	}
	answer := encodeTestWebAuthnAssertion(evidence)
	self.encodedEvidence.Store(answer != "")
	return answer
}

func TestPresenceEvidenceFromWebAuthnAssertionOnInstalledSigner(t *testing.T) {
	signer := &testEncodingWebAuthnPresenceSigner{testWebAuthnPresenceSigner: newTestWebAuthnPresenceSigner(t)}
	local, authority, api := newTestApprovalsSidecar(t, signer)
	target := sidecar.NewId()
	authority.admit(target, authority.memberId, 6)
	keyRow := signer.keyRow(t)
	authority.addMemberKey(keyRow)
	authority.stateLock.Lock()
	authority.covered[bridge.SignedType_SIGNED_SIDECAR_REVOKE] = true
	authority.stateLock.Unlock()

	approvals := local.GetApprovals()
	plan := awaitTestRevokePlan(t, approvals, newId([16]byte(target)), SidecarRevokeLost, 0, 0)
	if plan.Code != "" || !plan.Presence || plan.PlanId == nil {
		t.Fatal("the synthetic device revocation did not require presence")
	}
	revoke := func() *SidecarResult {
		return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
			approvals.RevokeDevice(plan.PlanId, nil, callback)
		})
	}
	for _, mode := range []testPresenceMode{testPresenceRefuse, testPresenceGarbage, testPresencePanic} {
		signer.mode.Store(int32(mode))
		result := revoke()
		if result.Ok || result.Code != SidecarCodeRevokeCancelled || result.Value != "" || api.postCount() != 0 {
			t.Errorf("mode %d did not cancel without posting", mode)
		}
		if signer.encodedEvidence.Load() != (mode == testPresenceGarbage) {
			t.Errorf("mode %d had the wrong encoding result", mode)
		}
	}

	signer.mode.Store(int32(testPresenceSign))
	if !revoke().Ok || !signer.encodedEvidence.Load() {
		t.Fatal("valid platform evidence did not complete the revocation")
	}
	statements := api.postedStatements(t)
	if len(statements) != 1 {
		t.Fatalf("posted %d statements after the valid assertion", len(statements))
	}
	if err := sidecar.VerifyPresenceCountersignature(statements[0], bridge.SignedPurposeAuthority, keyRow); err != nil {
		t.Error("the posted statement's attached assertion did not verify")
	}
}
