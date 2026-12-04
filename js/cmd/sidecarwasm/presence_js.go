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
	"sync/atomic"

	"github.com/urnetwork/sidecar/protocol/bridge"
)

const (
	browserPresenceCredentialIdMaxBytes = 1023 // CTAP2 credential ID limit
	browserPresenceClientDataMaxBytes   = 4096
	browserPresenceAuthDataMaxBytes     = 4096
	browserPresenceSpkiMaxBytes         = 256
	browserPresenceKeyIdBytes           = 16 // same derivation as the native FIDO provider
	browserPresenceUserIdBytes          = 16
)

type browserPresenceOperation string

const (
	browserPresenceCreate            browserPresenceOperation = "create"
	browserPresenceProveRegistration browserPresenceOperation = "prove_registration"
	browserPresenceDecide            browserPresenceOperation = "decide"
)

var errBrowserPresenceCeremony = errors.New("invalid browser presence ceremony")

// The prompt sent to the protected top-level document. A proof prompt carries
// only a challenge hash and the credential it names.
type browserPresenceRequest struct {
	Operation    browserPresenceOperation `json:"operation"`
	Challenge    []byte                   `json:"challenge"`
	UserId       []byte                   `json:"user_id,omitempty"`
	CredentialId []byte                   `json:"credential_id,omitempty"`
}

type browserPresenceRegistration struct {
	CredentialId   []byte `json:"credential_id"`
	PublicKeySpki  []byte `json:"public_key_spki"`
	ClientDataJson []byte `json:"client_data_json"`
}

type browserPresenceAssertion struct {
	CredentialId      []byte `json:"credential_id"`
	ClientDataJson    []byte `json:"client_data_json"`
	AuthenticatorData []byte `json:"authenticator_data"`
	Signature         []byte `json:"signature"`
}

type browserPresenceKey struct {
	KeyId        []byte
	CredentialId []byte
	PublicKey    []byte // SEC 1 uncompressed P-256 point for KeyRegister
}

// A single attempt bound to the originating call's lifetime. A caller still
// needs to verify the exact log entry and live key when it commits the result.
type browserPresenceCeremony struct {
	ctx      context.Context
	request  browserPresenceRequest
	consumed atomic.Bool
}

func newBrowserPresenceCreate(ctx context.Context) (*browserPresenceCeremony, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var random [sha256.Size + browserPresenceUserIdBytes]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	return &browserPresenceCeremony{ctx: ctx, request: browserPresenceRequest{
		Operation: browserPresenceCreate,
		Challenge: random[:sha256.Size],
		UserId:    random[sha256.Size:],
	}}, nil
}

// message is the native registration proof's signed bytes or the approval
// act's countersigned bytes. The protected page never supplies message.
func newBrowserPresenceAssertion(ctx context.Context, operation browserPresenceOperation, credentialId, message []byte) (*browserPresenceCeremony, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if (operation != browserPresenceProveRegistration && operation != browserPresenceDecide) ||
		len(credentialId) == 0 || browserPresenceCredentialIdMaxBytes < len(credentialId) || len(message) == 0 {
		return nil, errBrowserPresenceCeremony
	}
	digest := sha256.Sum256(message)
	return &browserPresenceCeremony{ctx: ctx, request: browserPresenceRequest{
		Operation:    operation,
		Challenge:    digest[:],
		CredentialId: bytes.Clone(credentialId),
	}}, nil
}

func (self *browserPresenceCeremony) prompt() browserPresenceRequest {
	request := self.request
	request.Challenge = bytes.Clone(request.Challenge)
	request.UserId = bytes.Clone(request.UserId)
	request.CredentialId = bytes.Clone(request.CredentialId)
	return request
}

func (self *browserPresenceCeremony) claim() error {
	if !self.consumed.CompareAndSwap(false, true) {
		return errBrowserPresenceCeremony
	}
	return self.ctx.Err()
}

func (self *browserPresenceCeremony) completeRegistration(reply browserPresenceRegistration) (*browserPresenceKey, error) {
	if err := self.claim(); err != nil {
		return nil, err
	}
	if self.request.Operation != browserPresenceCreate || len(reply.CredentialId) == 0 ||
		browserPresenceCredentialIdMaxBytes < len(reply.CredentialId) || len(reply.PublicKeySpki) == 0 ||
		browserPresenceSpkiMaxBytes < len(reply.PublicKeySpki) ||
		!browserPresenceClientDataMatches(reply.ClientDataJson, "webauthn.create", self.request.Challenge) {
		return nil, errBrowserPresenceCeremony
	}
	if err := bridge.CheckWebAuthnRegistrationClientData(reply.ClientDataJson); err != nil {
		return nil, errBrowserPresenceCeremony
	}
	parsed, err := x509.ParsePKIXPublicKey(reply.PublicKeySpki)
	if err != nil {
		return nil, errBrowserPresenceCeremony
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errBrowserPresenceCeremony
	}
	point, err := key.Bytes()
	if err != nil {
		return nil, errBrowserPresenceCeremony
	}
	return &browserPresenceKey{
		KeyId:        browserPresenceKeyId(reply.CredentialId),
		CredentialId: bytes.Clone(reply.CredentialId),
		PublicKey:    point,
	}, nil
}

// Returns candidate evidence for the existing presence verifier. Its origin,
// RP, UP/UV flags, DER signature and registered key remain verifier inputs.
func (self *browserPresenceCeremony) completeAssertion(reply browserPresenceAssertion) (*bridge.WebAuthnEvidence, error) {
	if err := self.claim(); err != nil {
		return nil, err
	}
	if self.request.Operation == browserPresenceCreate || !bytes.Equal(reply.CredentialId, self.request.CredentialId) ||
		len(reply.AuthenticatorData) < sha256.Size+5 || browserPresenceAuthDataMaxBytes < len(reply.AuthenticatorData) ||
		len(reply.Signature) < 8 || 72 < len(reply.Signature) ||
		!browserPresenceClientDataMatches(reply.ClientDataJson, "webauthn.get", self.request.Challenge) {
		return nil, errBrowserPresenceCeremony
	}
	return &bridge.WebAuthnEvidence{
		KeyId:             browserPresenceKeyId(reply.CredentialId),
		AuthenticatorData: bytes.Clone(reply.AuthenticatorData),
		ClientDataJson:    bytes.Clone(reply.ClientDataJson),
		Signature:         bytes.Clone(reply.Signature),
	}, nil
}

func browserPresenceKeyId(credentialId []byte) []byte {
	digest := sha256.Sum256(credentialId)
	return digest[:browserPresenceKeyIdBytes]
}

func browserPresenceClientDataMatches(data []byte, kind string, challenge []byte) bool {
	if len(data) == 0 || browserPresenceClientDataMaxBytes < len(data) {
		return false
	}
	var clientData struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		CrossOrigin bool   `json:"crossOrigin"`
		TopOrigin   string `json:"topOrigin"`
	}
	return json.Unmarshal(data, &clientData) == nil && clientData.Type == kind &&
		clientData.Challenge == base64.RawURLEncoding.EncodeToString(challenge) &&
		!clientData.CrossOrigin && clientData.TopOrigin == ""
}
