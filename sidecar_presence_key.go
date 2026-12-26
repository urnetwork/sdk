//go:build !ios_extension && !js && !sidecar_http

// The device's own presence key, DESIGN.md §16.6's ecdsa-p256-sha256 profile: a P-256 key in the phone's security chip,
// such as the Secure Enclave, each use of which asks for the person's face, finger or passcode afresh. The app
// implements SidecarPresenceKeyHost, five small calls over the chip, and nothing more. The rest is here: which key an
// act asks for, the evidence, and a key's registration and removal over the core's one flow (presence_provider.go).
//
//	name      instance/key id in hex, so each network's sidecar has its own keys and none answers for another's. A key id
//	          is 16 random bytes. A new key never takes the place of one that may be registered
//	sign      the first live key that this sidecar registered and the chip still holds, read from the core at each act.
//	          The core verifies the signature before it signs anything
//	register  the core's RegisterPresenceKey: the new key proves itself, and a live key of this device countersigns
//	remove    the core's RemovePresenceKey: countersigned by this device's live key, which may be the one that goes
//	passkey   an app whose phone can make a passkey too (Google Play's) gives a signer of those beside the chip. One of
//	          the two keys is enough. The chip's signs where this device has one, else the passkey that it registered
//
// Nothing here logs a key id, a message or a signature.

package sdk

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// How long a key id of this device's is.
const sidecarPresenceKeyIdByteCount = 16

// How long the sidecar goes on under the phone's own prompt, which covers the app as a picker does: time to type a
// passcode, and within what an approval may take (SidecarApprovalsSettings.CallTimeout).
const sidecarPresencePromptTimeout = 2 * time.Minute

// How long it goes on after a signature: the prompt closes before the phone gives the app back, and what was signed is
// sent in between.
const sidecarPresenceSendTimeout = 5 * time.Second

// What the app's chip answered, made by NewSidecarPresenceKeyAnswer.
type SidecarPresenceKeyAnswer struct {
	// a SidecarPresenceKey* value
	StatusId string
	// a new key's public point, SEC 1 uncompressed, or a signature, ASN.1 DER; empty unless StatusId is
	// SidecarPresenceKeyOk
	Value []byte
}

func NewSidecarPresenceKeyAnswer(statusId string, value []byte) *SidecarPresenceKeyAnswer {
	return &SidecarPresenceKeyAnswer{StatusId: statusId, Value: value}
}

// The app's calls over its security chip. Each may run on any thread but the main one, and answers a SidecarPresenceKey*
// value. The key is made inside the chip, usable on this device alone and only once the person is checked: it is never
// exported, synchronised or backed up.
type SidecarPresenceKeyHost interface {
	// Whether a key can be made and used now: SidecarPresenceKeyOk, SidecarPresenceKeyNoPasscode or
	// SidecarPresenceKeyUnsupported. Asks the person nothing.
	PresenceKeyReady() string
	// Makes the key name, and answers its public point. Asks the person nothing.
	CreatePresenceKey(name string) *SidecarPresenceKeyAnswer
	// SidecarPresenceKeyOk where the key name is held, SidecarPresenceKeyLost where it is not, SidecarPresenceKeyFailed
	// where that can't be read now. Asks the person nothing.
	FindPresenceKey(name string) string
	// Asks the person to confirm the act, in the app's own words for actId (a SidecarPresenceAct* value) and subjectId,
	// and signs the SHA-256 of message. Every call asks again. It waits for the person.
	SignWithPresenceKey(name string, actId string, subjectId string, message []byte) *SidecarPresenceKeyAnswer
	// Drops the key name. One that is not there is not an error.
	RemovePresenceKey(name string)
}

// The presence key of a device failed in a way the person is told of.
type sidecarPresenceKeyError struct {
	statusId string
}

func (self *sidecarPresenceKeyError) Error() string {
	return "the device's presence key: " + self.statusId
}

// It signed nothing, as any refused check.
func (self *sidecarPresenceKeyError) Unwrap() error {
	return errSidecarPresenceRefused
}

// See sidecarPresenceFailure.
func (self *sidecarPresenceKeyError) presenceId() string {
	return self.statusId
}

// The signers of an app whose device keeps presence keys in its chip, for NewSidecarAppHost.
func NewSidecarPresenceKeySigners(host SidecarPresenceKeyHost) SidecarPresenceSignerSource {
	if host == nil {
		return nil
	}
	return &sidecarPresenceKeySigners{host: host}
}

// The signers of an app whose phone may have a passkey, which passkeys signs with, or a key in its chip: whichever the
// person made there. passkeys may answer none, as in a build whose certificate no passkey is taken from.
func NewSidecarPresenceKeySignersWithPasskeys(host SidecarPresenceKeyHost, passkeys SidecarPresenceSignerSource) SidecarPresenceSignerSource {
	if host == nil {
		return passkeys
	}
	return &sidecarPresenceKeySigners{host: host, passkeys: passkeys}
}

type sidecarPresenceKeySigners struct {
	host SidecarPresenceKeyHost
	// nil in an app that makes no passkeys
	passkeys SidecarPresenceSignerSource
}

// See SidecarPresenceSignerSource. None where the device can have neither key, so another device approves.
func (self *sidecarPresenceKeySigners) PresenceSigner(instance string) SidecarPresenceSigner {
	if instance == "" || strings.ContainsAny(instance, "/\x00") {
		return nil
	}
	var passkey SidecarPresenceSigner
	if self.passkeys != nil {
		passkey = self.passkeys.PresenceSigner(instance)
	}
	keys := &sidecarPresenceKeys{host: self.host, instance: instance}
	if passkey == nil && keys.ready() == SidecarPresenceKeyUnsupported {
		return nil
	}
	return &sidecarPresenceKeySigner{keys: keys, passkey: passkey}
}

// The keys of one sidecar in the chip, named by the instance the app host gives, which is one member's of a network: a
// second member on the same device never finds the first one's.
type sidecarPresenceKeys struct {
	host     SidecarPresenceKeyHost
	instance string
}

func (self *sidecarPresenceKeys) name(keyId []byte) string {
	return self.instance + "/" + hex.EncodeToString(keyId)
}

// One of statusIds as the app gave it, SidecarPresenceKeyFailed for anything else or a panic: a panic that crosses the
// binding would end the app.
func sidecarPresenceKeyStatus(call func() string, statusIds ...string) string {
	statusId, err := traceWithReturn(call)
	if err == nil {
		for _, known := range statusIds {
			if statusId == known {
				return statusId
			}
		}
	}
	return SidecarPresenceKeyFailed
}

func (self *sidecarPresenceKeys) ready() string {
	return sidecarPresenceKeyStatus(self.host.PresenceKeyReady,
		SidecarPresenceKeyOk, SidecarPresenceKeyNoPasscode, SidecarPresenceKeyUnsupported)
}

func (self *sidecarPresenceKeys) find(keyId []byte) string {
	return sidecarPresenceKeyStatus(func() string {
		return self.host.FindPresenceKey(self.name(keyId))
	}, SidecarPresenceKeyOk, SidecarPresenceKeyLost)
}

// The value of an answer that is ok, else the reason it is not.
func (self *sidecarPresenceKeys) answer(call func() *SidecarPresenceKeyAnswer) ([]byte, error) {
	answer, err := traceWithReturn(call)
	if err != nil || answer == nil {
		return nil, &sidecarPresenceKeyError{statusId: SidecarPresenceKeyFailed}
	}
	statusId := sidecarPresenceKeyStatus(func() string { return answer.StatusId },
		SidecarPresenceKeyOk, SidecarPresenceKeyRefused, SidecarPresenceKeyNoPasscode, SidecarPresenceKeyLockedOut,
		SidecarPresenceKeyLost, SidecarPresenceKeyUnsupported)
	if statusId != SidecarPresenceKeyOk {
		return nil, &sidecarPresenceKeyError{statusId: statusId}
	}
	return bytes.Clone(answer.Value), nil
}

// The keys as the core's authenticator, asking for act.
func (self *sidecarPresenceKeys) provider(act sidecarPresenceAct) *sidecarPresenceKeyProvider {
	return &sidecarPresenceKeyProvider{keys: self, act: act}
}

// See sidecar.PresenceProvider.
type sidecarPresenceKeyProvider struct {
	keys *sidecarPresenceKeys
	act  sidecarPresenceAct
	// whether the person who asked is still signed in, nil for an act that has its own check
	current func() bool
	// keeps the sidecar at work while the app is covered, for at most budget or until what it answers is called; nil for
	// a signer with none
	hold func(budget time.Duration) func()
}

func (self *sidecarPresenceKeyProvider) ended(ctx context.Context) bool {
	return ctx.Err() != nil || self.current != nil && !self.current()
}

// Makes a key. What the app answers is held to the profile: a point on P-256, uncompressed.
func (self *sidecarPresenceKeyProvider) Register(ctx context.Context) (*sidecar.PresenceKeyHandle, error) {
	if self.ended(ctx) {
		return nil, sidecar.ErrPresenceUnavailable
	}
	if statusId := self.keys.ready(); statusId != SidecarPresenceKeyOk {
		return nil, &sidecarPresenceKeyError{statusId: statusId}
	}
	keyId := make([]byte, sidecarPresenceKeyIdByteCount)
	if _, err := rand.Read(keyId); err != nil {
		return nil, err
	}
	publicKey, err := self.keys.answer(func() *SidecarPresenceKeyAnswer {
		return self.keys.host.CreatePresenceKey(self.keys.name(keyId))
	})
	if err == nil {
		if _, err = ecdsa.ParseUncompressedPublicKey(elliptic.P256(), publicKey); err != nil {
			err = sidecar.ErrPresenceKeyInvalid
		}
	}
	if err != nil {
		// it may have made one before it failed
		self.Remove(keyId)
		return nil, err
	}
	return &sidecar.PresenceKeyHandle{
		KeyId: keyId, Alg: bridge.KeyAlg_KEY_ALG_ECDSA_P256_SHA256, PublicKey: publicKey,
	}, nil
}

func (self *sidecarPresenceKeyProvider) Holds(keyId []byte) bool {
	return len(keyId) == sidecarPresenceKeyIdByteCount && self.keys.find(keyId) == SidecarPresenceKeyOk
}

// Asks the person, and answers the signature as the profile's evidence: no authenticator data and no client data, which
// the verifiers refuse beside an ecdsa-p256-sha256 key.
func (self *sidecarPresenceKeyProvider) Assert(ctx context.Context, keyId []byte, message []byte) (*bridge.WebAuthnEvidence, error) {
	return self.assertBy(ctx, keyId, message, func() ([]byte, error) {
		return self.keys.answer(func() *SidecarPresenceKeyAnswer {
			return self.keys.host.SignWithPresenceKey(self.keys.name(keyId), self.act.id, self.act.subjectId, bytes.Clone(message))
		})
	})
}

// Assert, by a prompt of sign's.
func (self *sidecarPresenceKeyProvider) assertBy(ctx context.Context, keyId []byte, message []byte, sign func() ([]byte, error)) (*bridge.WebAuthnEvidence, error) {
	if self.ended(ctx) || len(keyId) != sidecarPresenceKeyIdByteCount || len(message) == 0 {
		return nil, sidecar.ErrPresenceNoKey
	}
	if self.hold != nil {
		defer self.hold(sidecarPresencePromptTimeout)()
	}
	signature, err := sign()
	if err != nil {
		return nil, err
	}
	settings := defaultSidecarPresenceAssertionSettings()
	if settings.signatureMaxByteCount < len(signature) ||
		!sidecarPresenceAssertionSignatureShape(signature, settings.signatureScalarMaxByteCount) {
		return nil, errSidecarPresenceEvidence
	}
	if self.ended(ctx) {
		// the sidecar closed, or its person left, while the prompt was up
		return nil, sidecar.ErrPresenceUnavailable
	}
	if self.hold != nil {
		self.hold(sidecarPresenceSendTimeout)
	}
	return &bridge.WebAuthnEvidence{KeyId: bytes.Clone(keyId), Signature: signature}, nil
}

func (self *sidecarPresenceKeyProvider) Remove(keyId []byte) error {
	return traceWithError(func() error {
		self.keys.host.RemovePresenceKey(self.keys.name(keyId))
		return nil
	})
}

// The signer of one open Sidecar over the chip's keys. It signs nothing before bind.
type sidecarPresenceKeySigner struct {
	keys *sidecarPresenceKeys
	// signs with a passkey that this device registered, nil in an app that makes none
	passkey SidecarPresenceSigner

	stateLock sync.Mutex
	ctx       context.Context
	local     *sidecar.Sidecar
}

// Gives it the Sidecar it was made for, once.
func (self *sidecarPresenceKeySigner) bind(ctx context.Context, local *sidecar.Sidecar) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.local == nil {
		self.ctx, self.local = ctx, local
	}
}

func (self *sidecarPresenceKeySigner) bound() (context.Context, *sidecar.Sidecar) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.ctx, self.local
}

// The keys as the core's authenticator for act, at work under the phone's prompt.
func (self *sidecarPresenceKeySigner) provider(act sidecarPresenceAct) *sidecarPresenceKeyProvider {
	provider := self.keys.provider(act)
	provider.hold = func(budget time.Duration) func() {
		_, local := self.bound()
		if local == nil {
			return func() {}
		}
		_, release, err := local.OpenForegroundWindow(sidecar.SidecarWindowPicker, budget.Milliseconds())
		if err != nil || release == nil {
			return func() {}
		}
		return release
	}
	return provider
}

// Where this device's key stands: SidecarPresenceKeyOk with the key id to ask for, SidecarPresenceKeyNone,
// SidecarPresenceKeyLost where the network counts on a key the chip no longer has, or SidecarPresenceKeyFailed.
func (self *sidecarPresenceKeySigner) standing() (statusId string, keyId []byte) {
	statusId, keyId, _ = self.standingKey()
	return statusId, keyId
}

// standing, and whether the key is a passkey. The platform holds that one, and only the network says that it is there.
func (self *sidecarPresenceKeySigner) standingKey() (statusId string, keyId []byte, isPasskey bool) {
	_, local := self.bound()
	if local == nil {
		return SidecarPresenceKeyFailed, nil, false
	}
	provider := self.provider(sidecarPresenceAct{})
	keyId, err := local.HeldPresenceKeyId(provider)
	if err == nil {
		return SidecarPresenceKeyOk, keyId, false
	}
	if !errors.Is(err, sidecar.ErrPresenceNoKey) {
		return SidecarPresenceKeyFailed, nil, false
	}
	identity := local.Identity()
	registered, err := local.PresenceKeys(nil)
	if err != nil || identity == nil {
		return SidecarPresenceKeyFailed, nil, false
	}
	registered = slices.DeleteFunc(registered, func(key *sidecar.SidecarPresenceKey) bool {
		return key.RegisteringSidecarId != identity.SidecarId
	})
	if self.passkey != nil {
		for _, key := range registered {
			if key.Alg == bridge.KeyAlg_KEY_ALG_WEBAUTHN_ES256 || key.Alg == bridge.KeyAlg_KEY_ALG_WEBAUTHN_RS256 {
				return SidecarPresenceKeyOk, key.KeyId, true
			}
		}
	}
	statusId = SidecarPresenceKeyNone
	for _, key := range registered {
		if self.keys.find(key.KeyId) == SidecarPresenceKeyFailed {
			// it can't be read now, which says nothing of its loss
			return SidecarPresenceKeyFailed, nil, false
		}
		statusId = SidecarPresenceKeyLost
	}
	return statusId, nil, false
}

// See sidecarActSigner.
func (self *sidecarPresenceKeySigner) signAct(act sidecarPresenceAct, message []byte) ([]byte, error) {
	statusId, keyId, isPasskey := self.standingKey()
	if statusId != SidecarPresenceKeyOk {
		return nil, &sidecarPresenceKeyError{statusId: statusId}
	}
	if isPasskey {
		return sidecarSignActWithPresence(self.passkey, act, message)
	}
	ctx, _ := self.bound()
	evidence, err := self.provider(act).Assert(ctx, keyId, message)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(evidence)
}

// See SidecarPresenceSigner. The profile carries no attestation.
func (self *sidecarPresenceKeySigner) GetAttestation() string {
	return ""
}

// See SidecarPresenceSigner: an act with no words of its own.
func (self *sidecarPresenceKeySigner) SignWithPresence(messageBase64 string) string {
	message, err := base64.StdEncoding.Strict().DecodeString(messageBase64)
	if err != nil {
		return ""
	}
	encoded, err := self.signAct(sidecarPresenceAct{}, message)
	if err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(encoded)
}

// Whether this device's own presence key can sign, so an answer that needs it can be given here: a SidecarPresenceKey*
// value. SidecarPresenceKeyOk where a daemon signs, whose computer has a key of its own.
func (self *Sidecar) ownPresenceId() string {
	local, _ := self.backends()
	if local == nil {
		return SidecarPresenceKeyOk
	}
	switch signer := self.presenceSigner.(type) {
	case nil:
		return SidecarPresenceKeyUnsupported
	case sidecarStandingSigner:
		statusId, _ := signer.standing()
		return statusId
	}
	// an app's own signer: the platform holds its keys, and the network says which it registered
	identity := local.Identity()
	keys, err := local.PresenceKeys(nil)
	if err != nil || identity == nil {
		return SidecarPresenceKeyFailed
	}
	for _, key := range keys {
		if key.RegisteringSidecarId == identity.SidecarId {
			return SidecarPresenceKeyOk
		}
	}
	return SidecarPresenceKeyNone
}
