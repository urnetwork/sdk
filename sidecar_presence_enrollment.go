//go:build !ios_extension && !js && !sidecar_http

// AN-137 and QD-2041. One foreground native confirmation can create one
// key for its enrolled sidecar. A new key must prove itself independently
// of the established signer's countersignature. No remote fallback.
package sdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The app's one-shot create ceremony and a fresh get with only that new
// credential allowed. Neither method may use a previous authentication.
type SidecarPresenceRegistration interface {
	// False when the user, foreground confirmation or session changes.
	Current() bool
	// Returns PresenceCreationFromWebAuthn's result or empty on refusal.
	CreateCredential(challenge, userHandle []byte) string
	// Returns PresenceEvidenceFromWebAuthnAssertion's result or empty on refusal.
	ProveCredential(keyId []byte, messageBase64 string) string
}

// Refuse a build outside the existing release origin table before showing
// a confirmation. RegisterPresenceKey repeats this check before prompting.
func PresenceRegistrationOriginAllowed(origin string) bool {
	return bridge.WebAuthnOriginAllowed(origin)
}

// The origins of the Android builds whose presence keys the core takes: its one table's (bridge.WebAuthnAndroidOrigins),
// so an app keeps no list of its own. An app compares the origin of its own signing certificate, exactly.
func PresenceAndroidOrigins() *StringList {
	origins := NewStringList()
	origins.addAll(bridge.WebAuthnAndroidOrigins()...)
	return origins
}

// The binding carries the three unmodified creation fields together.
type sidecarPresenceCreation struct {
	KeyId             []byte
	ClientDataJson    []byte
	AttestationObject []byte
}

// Encode only the public result of an attestation-none creation. The
// registration checks all bytes against the challenge it issued.
func PresenceCreationFromWebAuthn(keyId, clientDataJson, attestationObject []byte) string {
	result, _ := traceWithReturn(func() string {
		limit := sidecar.DefaultPresenceAttestationSettings().AttestationMaxByteCount
		if len(keyId) == 0 || len(keyId) > defaultSidecarPresenceAssertionSettings().keyIdMaxByteCount ||
			len(clientDataJson) == 0 || len(clientDataJson) > limit || len(attestationObject) == 0 || len(attestationObject) > limit {
			return ""
		}
		data, err := json.Marshal(sidecarPresenceCreation{KeyId: keyId, ClientDataJson: clientDataJson, AttestationObject: attestationObject})
		if err != nil {
			return ""
		}
		return string(data)
	})
	return result
}

// The original native sidecar, login generation and public identity.
type sidecarPresenceOwner struct {
	ctx      context.Context
	local    *sidecar.Sidecar
	identity *sidecar.SidecarIdentity
	memberId sidecar.Id
}

// Bind this call to the login that opened the owner's screen.
func (self *Sidecar) presenceOwner(networkId, memberId string, generation int64) *sidecarPresenceOwner {
	args := self.computeArgs()
	network, networkErr := sidecar.ParseId(networkId)
	member, memberErr := sidecar.ParseId(memberId)
	if networkErr != nil || memberErr != nil || args.local == nil || args.remote != nil ||
		args.ctx == nil || args.ctx.Err() != nil || generation <= 0 || self.presenceSigner == nil {
		return nil
	}
	id := args.local.Identity()
	if id == nil || id.NetworkId != network || id.Generation != generation {
		return nil
	}
	return &sidecarPresenceOwner{ctx: args.ctx, local: args.local, identity: id, memberId: member}
}

// Require both the authority's current grant and an unchanged enrollment.
func (self *sidecarPresenceOwner) keys() ([][]byte, error) {
	if self == nil || self.ctx.Err() != nil || !reflect.DeepEqual(self.identity, self.local.Identity()) {
		return nil, sidecar.ErrPresenceUnavailable
	}
	id := self.identity
	keys, err := self.local.LocalPresenceKeys(id.NetworkId, self.memberId, id.Generation)
	if err != nil || self.ctx.Err() != nil || !reflect.DeepEqual(id, self.local.Identity()) {
		return nil, sidecar.ErrPresenceUnavailable
	}
	return keys, nil
}

// Standard padded base64 of the live credential ids registered by this
// device. A pending registration never enters a signer's allow list.
func (self *Sidecar) RegisteredPresenceKeyIds(networkId, memberId string, generation int64) (*StringList, error) {
	return traceWithReturnError(func() (*StringList, error) {
		if self == nil || !self.beginLocalWork() {
			return nil, sidecar.ErrSidecarClosed
		}
		defer self.localWork.Done()
		keys, err := self.presenceOwner(networkId, memberId, generation).keys()
		if err != nil {
			return nil, err
		}
		result := NewStringList()
		for _, key := range keys {
			result.Add(base64.StdEncoding.EncodeToString(key))
		}
		return result, nil
	})
}

// Pin the native registration and its staged id for the core's single
// registration call. A proof may be taken only for this credential.
type sidecarPresenceProvider struct {
	origin    string
	host      SidecarPresenceRegistration
	current   func() bool
	stateLock sync.Mutex
	keyId     []byte
	used      bool
}

// One fresh credential. Keep a separate copy of the challenge in case a
// native callback modifies the bytes it received.
func (self *sidecarPresenceProvider) Register(ctx context.Context) (*sidecar.PresenceKeyHandle, error) {
	if ctx.Err() != nil || !self.current() || !bridge.WebAuthnOriginAllowed(self.origin) {
		return nil, sidecar.ErrPresenceUnavailable
	}
	self.stateLock.Lock()
	if self.used {
		self.stateLock.Unlock()
		return nil, sidecar.ErrPresenceUnavailable
	}
	self.used = true
	self.stateLock.Unlock()
	challenge := make([]byte, sha256.Size)
	user := make([]byte, sha256.Size)
	if _, err := rand.Read(challenge); err != nil {
		return nil, err
	}
	if _, err := rand.Read(user); err != nil {
		return nil, err
	}
	answer, err := traceWithReturn(func() string { return self.host.CreateCredential(bytes.Clone(challenge), user) })
	if err != nil || ctx.Err() != nil || len(answer) == 0 || len(answer) > defaultSidecarPresenceAssertionSettings().encodedEvidenceMaxByteCount || !self.current() {
		return nil, errSidecarPresenceRefused
	}
	var created sidecarPresenceCreation
	if json.Unmarshal([]byte(answer), &created) != nil ||
		PresenceCreationFromWebAuthn(created.KeyId, created.ClientDataJson, created.AttestationObject) != answer {
		return nil, sidecar.ErrPresenceKeyInvalid
	}
	handle, err := sidecar.PresenceKeyFromWebAuthnCreation(self.origin, challenge, created.KeyId, created.ClientDataJson, created.AttestationObject)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	self.keyId = bytes.Clone(handle.KeyId)
	self.stateLock.Unlock()
	return handle, nil
}

// A key id is eligible for its own proof, never for a standing approval.
func (self *sidecarPresenceProvider) Holds(id []byte) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(id) > 0 && bytes.Equal(self.keyId, id)
}

// Take a fresh assertion over the core's registration bytes. The core
// checks the complete signature before creating the identity signature.
func (self *sidecarPresenceProvider) Assert(ctx context.Context, keyId, message []byte) (*bridge.WebAuthnEvidence, error) {
	if ctx.Err() != nil || !self.current() {
		return nil, sidecar.ErrPresenceNoKey
	}
	self.stateLock.Lock()
	if len(keyId) == 0 || !bytes.Equal(self.keyId, keyId) {
		self.stateLock.Unlock()
		return nil, sidecar.ErrPresenceNoKey
	}
	self.keyId = nil
	self.stateLock.Unlock()
	answer, err := traceWithReturn(func() string {
		return self.host.ProveCredential(bytes.Clone(keyId), base64.StdEncoding.EncodeToString(message))
	})
	if err != nil || ctx.Err() != nil || answer == "" || len(answer) > defaultSidecarPresenceAssertionSettings().encodedEvidenceMaxByteCount || !self.current() {
		return nil, errSidecarPresenceRefused
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(answer)
	evidence := &bridge.WebAuthnEvidence{}
	if err != nil || proto.Unmarshal(raw, evidence) != nil || !bytes.Equal(evidence.KeyId, keyId) ||
		len(evidence.Signature) == 0 || len(evidence.AuthenticatorData) == 0 || len(evidence.ClientDataJson) == 0 ||
		len(evidence.ProtoReflect().GetUnknown()) != 0 {
		return nil, errSidecarPresenceEvidence
	}
	encode := base64.StdEncoding.EncodeToString
	if !self.matches(evidence, message) ||
		PresenceEvidenceFromWebAuthnAssertion(encode(evidence.KeyId), encode(evidence.AuthenticatorData),
			encode(evidence.ClientDataJson), encode(evidence.Signature)) != answer {
		return nil, errSidecarPresenceEvidence
	}
	return evidence, nil
}

// Require the same origin throughout the ceremony and an unambiguous
// client-data object. The core verifies each challenge and signature.
func (self *sidecarPresenceProvider) matches(evidence *bridge.WebAuthnEvidence, message []byte) bool {
	canonical, err := sidecar.CanonicalJson(evidence.GetClientDataJson())
	digest := sha256.Sum256(message)
	var client map[string]any
	if err != nil || json.Unmarshal(canonical, &client) != nil || client["origin"] != self.origin ||
		client["type"] != "webauthn.get" || client["challenge"] != base64.RawURLEncoding.EncodeToString(digest[:]) {
		return false
	}
	if cross, present := client["crossOrigin"]; present && cross != false {
		return false
	}
	_, hasTopOrigin := client["topOrigin"]
	return !hasTopOrigin
}

// The platform controls deletion. The app never stores a pending id.
func (self *sidecarPresenceProvider) Remove(id []byte) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if bytes.Equal(self.keyId, id) {
		self.keyId = nil
	}
	return nil
}

// Register only on an explicit local confirmation. The core applies the
// existing first-key rule and countersigns with a current older key where
// required. A queued act is not reported as an immediately usable signer.
func (self *Sidecar) RegisterPresenceKey(networkId, memberId string, generation int64, origin string, confirmed bool, host SidecarPresenceRegistration) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrSidecarActMode
		}
		if self == nil || host == nil || !bridge.WebAuthnOriginAllowed(origin) {
			return sidecar.ErrPresenceUnavailable
		}
		if !self.beginLocalWork() {
			return sidecar.ErrSidecarClosed
		}
		defer self.localWork.Done()
		owner := self.presenceOwner(networkId, memberId, generation)
		current := func() bool {
			if _, err := owner.keys(); err != nil {
				return false
			}
			ready, err := traceWithReturn(host.Current)
			return err == nil && ready
		}
		if !current() {
			return sidecar.ErrPresenceUnavailable
		}
		provider := &sidecarPresenceProvider{origin: origin, host: host, current: current}
		check := sidecarActCheckOf(self.presenceSigner, SidecarPresenceActAddKey, "")
		key, err := owner.local.RegisterPresenceKey(owner.ctx, provider, sidecar.SidecarActConfirmed, func(message []byte) (*bridge.WebAuthnEvidence, error) {
			before, err := owner.keys()
			if err != nil || len(before) == 0 || !current() || check == nil {
				return nil, errSidecarPresenceRefused
			}
			evidence, err := check(message)
			if err != nil || !current() || !provider.matches(evidence, message) {
				return nil, errSidecarPresenceRefused
			}
			held := func(id []byte) bool { return bytes.Equal(id, evidence.GetKeyId()) }
			after, err := owner.keys()
			if err != nil || !slices.ContainsFunc(before, held) || !slices.ContainsFunc(after, held) {
				return nil, errSidecarPresenceRefused
			}
			return evidence, nil
		})
		if err != nil {
			return err
		}
		if key == nil || key.Position == 0 || !current() {
			return sidecar.ErrPresenceUnavailable
		}
		keys, err := owner.keys()
		if err != nil {
			return err
		}
		for _, id := range keys {
			if bytes.Equal(id, key.KeyId) {
				return nil
			}
		}
		return sidecar.ErrSidecarActPending
	})
}
