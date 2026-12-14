//go:build !ios_extension && !js

// AN-5's assertion encoder for native SidecarPresenceSigner implementations. A platform authenticator returns the
// bytes, and the SDK puts them into §6.9's WebAuthnEvidence for either backend. The core checks the live key, RP ID,
// flags, ceremony, origin, challenge and signature before the act can proceed.

package sdk

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

type sidecarPresenceAssertionSettings struct {
	// The largest registered key id, matching the config log's KeyRegister rule.
	keyIdMaxByteCount int
	// The authenticator data's fixed fields, matching the core's WebAuthn verifier.
	authenticatorDataMinByteCount int
	// A P-256 signature scalar's maximum unsigned width, in bytes.
	signatureScalarMaxByteCount int
	// The maximum bytes in the P-256 signature's DER representation.
	signatureMaxByteCount int
	// Bounds the binding's allocations using the daemon's default request limit.
	encodedEvidenceMaxByteCount int
}

func defaultSidecarPresenceAssertionSettings() *sidecarPresenceAssertionSettings {
	signatureScalarMaxByteCount := 32
	return &sidecarPresenceAssertionSettings{
		keyIdMaxByteCount:             64,
		authenticatorDataMinByteCount: sha256.Size + 1 + 4, // RP ID hash, flags and signature counter
		signatureScalarMaxByteCount:   signatureScalarMaxByteCount,
		// The DER sequence and each integer have a tag and a length. Each integer can need one sign octet.
		signatureMaxByteCount:       2 + 2*(2+1+signatureScalarMaxByteCount),
		encodedEvidenceMaxByteCount: int(sidecar.DefaultSidecarSettings().LocalSettings.RequestByteCount),
	}
}

// Encodes the registered key id and the platform assertion as standard padded base64 of §6.9's WebAuthnEvidence.
// Each input uses standard padded base64 without line breaks. An empty result means an input has invalid shape or
// exceeds a size bound. The exact authenticator bytes, JSON and signature go to the core for verification.
func PresenceEvidenceFromWebAuthnAssertion(keyIdBase64 string, authenticatorDataBase64 string, clientDataJsonBase64 string, signatureBase64 string) string {
	answer, _ := traceWithReturn(func() string {
		settings := defaultSidecarPresenceAssertionSettings()
		encoding := base64.StdEncoding.Strict()
		if len(keyIdBase64) > encoding.EncodedLen(settings.keyIdMaxByteCount) ||
			len(signatureBase64) > encoding.EncodedLen(settings.signatureMaxByteCount) {
			return ""
		}
		remainingByteCount := settings.encodedEvidenceMaxByteCount
		for _, part := range []string{keyIdBase64, authenticatorDataBase64, clientDataJsonBase64, signatureBase64} {
			if len(part) == 0 || len(part) > remainingByteCount || strings.ContainsAny(part, "\r\n") {
				return ""
			}
			remainingByteCount -= len(part)
		}

		keyId, err := encoding.DecodeString(keyIdBase64)
		if err != nil || len(keyId) > settings.keyIdMaxByteCount {
			return ""
		}
		authenticatorData, err := encoding.DecodeString(authenticatorDataBase64)
		if err != nil || len(authenticatorData) < settings.authenticatorDataMinByteCount {
			return ""
		}
		clientDataJson, err := encoding.DecodeString(clientDataJsonBase64)
		if err != nil || !utf8.Valid(clientDataJson) {
			return ""
		}
		var clientData struct {
			Type      string `json:"type"`
			Challenge string `json:"challenge"`
			Origin    string `json:"origin"`
		}
		if err := json.Unmarshal(clientDataJson, &clientData); err != nil ||
			clientData.Type == "" || clientData.Challenge == "" || clientData.Origin == "" {
			return ""
		}
		signature, err := encoding.DecodeString(signatureBase64)
		if err != nil || len(signature) > settings.signatureMaxByteCount ||
			!sidecarPresenceAssertionSignatureShape(signature, settings.signatureScalarMaxByteCount) {
			return ""
		}
		evidence := &bridge.WebAuthnEvidence{
			KeyId:             keyId,
			AuthenticatorData: authenticatorData,
			ClientDataJson:    clientDataJson,
			Signature:         signature,
		}
		if encoding.EncodedLen(proto.Size(evidence)) > settings.encodedEvidenceMaxByteCount {
			return ""
		}
		wire, err := proto.Marshal(evidence)
		if err != nil {
			return ""
		}
		return encoding.EncodeToString(wire)
	})
	return answer
}

// Reads the two minimally encoded, nonnegative P-256 integers in an assertion's DER signature.
func sidecarPresenceAssertionSignatureShape(signature []byte, scalarMaxByteCount int) bool {
	der := cryptobyte.String(signature)
	var sequence cryptobyte.String
	var r, s []byte
	return der.ReadASN1(&sequence, cryptobyteasn1.SEQUENCE) && der.Empty() &&
		sequence.ReadASN1Integer(&r) && len(r) <= scalarMaxByteCount &&
		sequence.ReadASN1Integer(&s) && len(s) <= scalarMaxByteCount &&
		sequence.Empty()
}
