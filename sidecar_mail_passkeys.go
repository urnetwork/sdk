//go:build !ios_extension && !js

// Burner's passkeys (AN-8's B6 and B8; DESIGN.md §15.8, owner decision 917; sdk-ui-mail-passkeys): the two Book calls
// a platform's passkey provider relays (Android's credential provider, android-ui-autofill), each the person's act,
// over SidecarMail's backend: the core's MailClient in process, or on the remote backend ur daemon's
// mail.vault.passkey methods, sent confirmed. One passkey belongs to one site's vault entry; its private key stays in
// the core, which makes it, seals it in the entry and signs with it, and no answer here carries it.
//
//	CreatePasskey(json)        {"entry_id", "member_id", "rp_id", "user_handle", "user_name", "challenge", "origin",
//	                           "client_data_hash", "user_verified", "replace"}: a new ES256 passkey for the entry's
//	                           site, answering {"ok": true, "registration": R}, R being WebAuthn's
//	                           RegistrationResponseJSON (WebAuthn §5.1.8) with attestation format none: id, rawId,
//	                           type, authenticatorAttachment platform, response {clientDataJSON, attestationObject,
//	                           authenticatorData, transports, publicKey, publicKeyAlgorithm} and clientExtensionResults
//	GetPasskeyAssertion(json)  {"entry_id", "member_id", "rp_id", "challenge", "origin", "client_data_hash",
//	                           "user_verified", "allow_credentials"}: the entry's passkey's assertion, answering {"ok": true,
//	                           "assertion": A}, A being WebAuthn's AuthenticationResponseJSON: id, rawId, type,
//	                           authenticatorAttachment, response {clientDataJSON, authenticatorData, signature,
//	                           userHandle} and clientExtensionResults
//
// Bytes are base64url without padding, as WebAuthn's JSON writes them: user_handle, challenge, client_data_hash and
// each of allow_credentials in a request, every byte field of an answer. rp_id is the relying party's id, which must
// be a host name of the entry's site (its registrable domain one the entry's urls name) and, for an assertion, the
// passkey's own. The client data comes one of two ways (the core's mail_passkey.go): client_data_hash, the hash a
// browser built, which the platform hands a provider for a privileged caller, with no challenge beside it and the
// origin optional; or challenge and origin, https://<host> under the rp id or an app's android:apk-key-hash:<...>,
// from which the core builds the client data, which the answer then carries as clientDataJSON. Where the platform gave
// the hash, the answer has no clientDataJSON, and the app hands the platform the browser's. user_verified says the app
// verified the person (a biometric or the device's lock) before it asked, which sets UV; the app ties an app origin to
// the site before it asks, as it does for passwords (QD-1828). A second passkey for a site replaces the first only
// with replace, the person's say; without it the answer is MAIL_PASSKEY_STANDS, for the app to ask.
//
// Where ur daemon holds the vault, ur has the person unlock the computer for each call, its prompt naming the site and
// the account (DESIGN.md's owner decision 1102): the call waits for them, up to 2 minutes, on a session of its own,
// member_id names the member signed in to the app, which must be the daemon's, and user_verified is not sent, since ur
// takes nobody's word for it. A call without the unlock answers one of the UNLOCK_ codes of sidecar_mail_unlock.go.
//
// A refusal answers {"ok": false, "code", "message"}: MAIL_PASSKEY_STANDS; MAIL_PASSKEY_SITE for an rp id the entry's
// site does not hold, another passkey's, or an origin that is not the rp id's; MAIL_PASSKEY_ABSENT for an entry
// without a passkey, or one the allow list does not name; MAIL_INVALID for an entry that does not stand or a request
// out of shape the core refuses; MAIL_NOT_CONSENTED on a device that is not the mailbox owner's consented one; and
// SidecarMail's other codes. A request that does not parse is the call's error. Nothing here logs a key, a challenge,
// a user, an origin or a site (I-7, I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's passkey methods, as the root's mail_secret_wire.go names them.
const (
	sidecarControlMethodMailPasskeyCreate = "mail.vault.passkey.create"
	sidecarControlMethodMailPasskeyAssert = "mail.vault.passkey.assert"
)

// The passkey refusals' codes beside SidecarMail's (the file's comment).
const (
	// The entry holds a passkey and the request did not say replace: the app asks the person.
	sidecarMailCodePasskeyStands = "MAIL_PASSKEY_STANDS"
	// The rp id is not the entry's site's, or not its passkey's, or the origin is not the rp id's.
	sidecarMailCodePasskeySite = "MAIL_PASSKEY_SITE"
	// The entry holds no passkey, or none the request allows.
	sidecarMailCodePasskeyAbsent = "MAIL_PASSKEY_ABSENT"
)

// WebAuthn's words the answers carry.
const (
	sidecarMailPasskeyCredentialType = "public-key"
	sidecarMailPasskeyAttachment     = "platform"
	sidecarMailPasskeyTransport      = "internal"
)

// What a backend makes passkeys with: the core's MailClient, ur daemon's methods, or a test's.
// memberId is the member signed in to the app, whose daemon it must be; a vault in the app itself needs none.
type sidecarMailPasskeyBackend interface {
	createPasskey(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error)
	passkeyAssertion(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error)
}

// A request's client data fields, shared by both calls (the file's comment).
type sidecarMailBookPasskeyClientRequest struct {
	Challenge      string `json:"challenge,omitempty"`
	Origin         string `json:"origin,omitempty"`
	ClientDataHash string `json:"client_data_hash,omitempty"`
	UserVerified   bool   `json:"user_verified,omitempty"`
}

// CreatePasskey's request.
type sidecarMailBookPasskeyCreateRequest struct {
	EntryId    *Id    `json:"entry_id"`
	MemberId   *Id    `json:"member_id,omitempty"`
	RpId       string `json:"rp_id"`
	UserHandle string `json:"user_handle"`
	UserName   string `json:"user_name,omitempty"`
	sidecarMailBookPasskeyClientRequest
	Replace bool `json:"replace,omitempty"`
}

// GetPasskeyAssertion's request.
type sidecarMailBookPasskeyAssertionRequest struct {
	EntryId  *Id    `json:"entry_id"`
	MemberId *Id    `json:"member_id,omitempty"`
	RpId     string `json:"rp_id"`
	sidecarMailBookPasskeyClientRequest
	AllowCredentials []string `json:"allow_credentials,omitempty"`
}

// What either call answers (the file's comment).
type sidecarMailBookPasskeyAnswer struct {
	Ok           bool                              `json:"ok"`
	Code         string                            `json:"code,omitempty"`
	Message      string                            `json:"message,omitempty"`
	Registration *sidecarMailBookPasskeyCredential `json:"registration,omitempty"`
	Assertion    *sidecarMailBookPasskeyCredential `json:"assertion,omitempty"`
}

// WebAuthn's RegistrationResponseJSON or AuthenticationResponseJSON (WebAuthn §5.1.8, §5.1.9).
type sidecarMailBookPasskeyCredential struct {
	Id                      string                          `json:"id"`
	RawId                   string                          `json:"rawId"`
	Type                    string                          `json:"type"`
	AuthenticatorAttachment string                          `json:"authenticatorAttachment"`
	Response                *sidecarMailBookPasskeyResponse `json:"response"`
	ClientExtensionResults  struct{}                        `json:"clientExtensionResults"`
}

// The response of either: a registration's attestation fields, or an assertion's signature and user handle.
type sidecarMailBookPasskeyResponse struct {
	ClientDataJson     string   `json:"clientDataJSON,omitempty"`
	AuthenticatorData  string   `json:"authenticatorData"`
	AttestationObject  string   `json:"attestationObject,omitempty"`
	Transports         []string `json:"transports,omitempty"`
	PublicKey          string   `json:"publicKey,omitempty"`
	PublicKeyAlgorithm int64    `json:"publicKeyAlgorithm,omitempty"`
	Signature          string   `json:"signature,omitempty"`
	UserHandle         string   `json:"userHandle,omitempty"`
}

// The bytes text spells in base64url, padding refused: an empty text is none, and one that does not decode the
// request's refusal.
func sidecarMailPasskeyBytesOf(text string) ([]byte, error) {
	if text == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil {
		return nil, errSidecarMailBookRequest
	}
	return decoded, nil
}

// The core's client data the request names, or the request's refusal.
func (self *sidecarMailBookPasskeyClientRequest) client() (sidecar.MailPasskeyClient, error) {
	challenge, err := sidecarMailPasskeyBytesOf(self.Challenge)
	if err != nil {
		return sidecar.MailPasskeyClient{}, err
	}
	clientDataHash, err := sidecarMailPasskeyBytesOf(self.ClientDataHash)
	if err != nil {
		return sidecar.MailPasskeyClient{}, err
	}
	return sidecar.MailPasskeyClient{ClientDataHash: clientDataHash, Challenge: challenge, Origin: self.Origin, UserVerified: self.UserVerified}, nil
}

// Whether a passkey for rpId is an approval key of ur.io's. It stays with the device's own unlock, so a phone doesn't offer
// Burner for it, and CreatePasskey and GetPasskeyAssertion refuse it.
func SidecarPasskeyApproves(rpId string) bool {
	return sidecar.MailPasskeyApproves(rpId)
}

// The code of a passkey call's refusal: the passkey's own, else SidecarMail's; a daemon's refusal by the error its
// text names, as sidecarMailRemoteCodeOf reads the others.
func sidecarMailPasskeyCodeOf(err error) string {
	named := []struct {
		err  error
		code string
	}{
		{sidecar.ErrMailPasskeyStands, sidecarMailCodePasskeyStands},
		{sidecar.ErrMailPasskeyRpMismatch, sidecarMailCodePasskeySite},
		{sidecar.ErrMailPasskeyAbsent, sidecarMailCodePasskeyAbsent},
		{sidecar.ErrMailPasskeyInvalid, sidecarMailCodeInvalid},
	}
	var unlock *sidecarReadError
	if errors.As(err, &unlock) && SidecarUnlockKindOf(unlock.id) != SidecarUnlockKindNone {
		return unlock.id
	}
	var refusal *sidecarControlError
	for _, name := range named {
		if errors.Is(err, name.err) || (errors.As(err, &refusal) && strings.Contains(refusal.Message, name.err.Error())) {
			return name.code
		}
	}
	return sidecarMailCodeOf(err)
}

// A passkey call's refusal for err.
func sidecarMailPasskeyRefusal(err error) *sidecarMailBookPasskeyAnswer {
	return &sidecarMailBookPasskeyAnswer{Code: sidecarMailPasskeyCodeOf(err), Message: err.Error()}
}

// The book's backend's passkey calls, or errSidecarMailUnavailable where it has none.
func (self *SidecarMailBook) passkeys() (sidecarMailPasskeyBackend, error) {
	passkeys, ok := self.mail.backend.(sidecarMailPasskeyBackend)
	if !ok || passkeys == nil {
		return nil, errSidecarMailUnavailable
	}
	return passkeys, nil
}

// Runs a passkey call and answers it as JSON, telling the listeners once changed is.
func (self *SidecarMailBook) passkeyAct(changes bool, action func(ctx context.Context, passkeys sidecarMailPasskeyBackend) *sidecarMailBookPasskeyAnswer) (string, error) {
	ctx, cancel, err := self.callCtx()
	if err != nil {
		return sidecarMailBookJson(sidecarMailPasskeyRefusal(err))
	}
	if _, asks := self.mail.backend.(sidecarMailSecretBackend); asks {
		// the person takes longer than a call
		cancel()
		ctx, cancel = sidecar.WithRequestTimeout(self.mail.ctx, nil, sidecarMailRevealTimeout)
	}
	defer cancel()
	var check func() error
	if fill, ok := self.mail.backend.(sidecarMailFillBackend); ok {
		var finish context.CancelFunc
		ctx, finish, check, err = fill.fillReadContext(ctx)
		if err != nil {
			return sidecarMailBookJson(sidecarMailPasskeyRefusal(err))
		}
		defer finish()
	}
	passkeys, err := self.passkeys()
	if err != nil {
		return sidecarMailBookJson(sidecarMailPasskeyRefusal(err))
	}
	answer := action(ctx, passkeys)
	if answer.Ok && changes {
		self.change()
	}
	encoded, err := sidecarMailBookJson(answer)
	if check != nil {
		if canceled := ctx.Err(); canceled != nil {
			return sidecarMailBookJson(sidecarMailPasskeyRefusal(canceled))
		}
		if refused := check(); refused != nil {
			return sidecarMailBookJson(sidecarMailPasskeyRefusal(refused))
		}
	}
	return encoded, err
}

// Makes the entry's passkey and answers its registration (the file's comment).
func (self *SidecarMailBook) CreatePasskey(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookPasskeyCreateRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.EntryId == nil || request.EntryId.id == ([16]byte{}) || request.RpId == "" {
			return "", errSidecarMailBookRequest
		}
		userHandle, err := sidecarMailPasskeyBytesOf(request.UserHandle)
		if err != nil {
			return "", err
		}
		client, err := request.client()
		if err != nil {
			return "", err
		}
		args := &sidecar.MailPasskeyCreateArgs{
			EntryId: sidecar.Id(request.EntryId.id), RpId: request.RpId, UserHandle: userHandle, UserName: request.UserName,
			Client: client, Replace: request.Replace,
		}
		return self.passkeyAct(true, func(ctx context.Context, passkeys sidecarMailPasskeyBackend) *sidecarMailBookPasskeyAnswer {
			registration, err := passkeys.createPasskey(ctx, sidecarMailPasskeyMember(request.MemberId), args)
			if err != nil {
				return sidecarMailPasskeyRefusal(err)
			}
			credentialId := sidecarMailPasskeyText(registration.CredentialId[:])
			response := &sidecarMailBookPasskeyResponse{
				AuthenticatorData:  sidecarMailPasskeyText(registration.AuthenticatorData),
				AttestationObject:  sidecarMailPasskeyText(registration.AttestationObject),
				Transports:         []string{sidecarMailPasskeyTransport},
				PublicKey:          sidecarMailPasskeyText(registration.PublicKey),
				PublicKeyAlgorithm: registration.PublicKeyAlgorithm,
			}
			if registration.ClientDataJson != nil {
				response.ClientDataJson = sidecarMailPasskeyText(registration.ClientDataJson)
			}
			return &sidecarMailBookPasskeyAnswer{Ok: true, Registration: &sidecarMailBookPasskeyCredential{
				Id: credentialId, RawId: credentialId, Type: sidecarMailPasskeyCredentialType,
				AuthenticatorAttachment: sidecarMailPasskeyAttachment, Response: response,
			}}
		})
	})
}

// The entry's passkey's assertion (the file's comment).
func (self *SidecarMailBook) GetPasskeyAssertion(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookPasskeyAssertionRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.EntryId == nil || request.EntryId.id == ([16]byte{}) || request.RpId == "" {
			return "", errSidecarMailBookRequest
		}
		client, err := request.client()
		if err != nil {
			return "", err
		}
		allowed := [][]byte{}
		for _, credential := range request.AllowCredentials {
			credentialId, err := sidecarMailPasskeyBytesOf(credential)
			if err != nil || len(credentialId) == 0 {
				return "", errSidecarMailBookRequest
			}
			allowed = append(allowed, credentialId)
		}
		args := &sidecar.MailPasskeyAssertionArgs{
			EntryId: sidecar.Id(request.EntryId.id), RpId: request.RpId, Client: client, AllowCredentialIds: allowed,
		}
		return self.passkeyAct(false, func(ctx context.Context, passkeys sidecarMailPasskeyBackend) *sidecarMailBookPasskeyAnswer {
			assertion, err := passkeys.passkeyAssertion(ctx, sidecarMailPasskeyMember(request.MemberId), args)
			if err != nil {
				return sidecarMailPasskeyRefusal(err)
			}
			credentialId := sidecarMailPasskeyText(assertion.CredentialId[:])
			response := &sidecarMailBookPasskeyResponse{
				AuthenticatorData: sidecarMailPasskeyText(assertion.AuthenticatorData),
				Signature:         sidecarMailPasskeyText(assertion.Signature),
				UserHandle:        sidecarMailPasskeyText(assertion.UserHandle),
			}
			if assertion.ClientDataJson != nil {
				response.ClientDataJson = sidecarMailPasskeyText(assertion.ClientDataJson)
			}
			return &sidecarMailBookPasskeyAnswer{Ok: true, Assertion: &sidecarMailBookPasskeyCredential{
				Id: credentialId, RawId: credentialId, Type: sidecarMailPasskeyCredentialType,
				AuthenticatorAttachment: sidecarMailPasskeyAttachment, Response: response,
			}}
		})
	})
}

// The member a request names, zero for none.
func sidecarMailPasskeyMember(memberId *Id) sidecar.Id {
	if memberId == nil {
		return sidecar.Id{}
	}
	return sidecar.Id(memberId.id)
}

// See sidecarMailPasskeyBackend: MailClient.CreatePasskey. The app unlocked the device before it asked.
func (self *sidecarMailCoreBackend) createPasskey(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.CreatePasskey(ctx, args)
}

// See sidecarMailPasskeyBackend: MailClient.PasskeyAssertion.
func (self *sidecarMailCoreBackend) passkeyAssertion(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.PasskeyAssertion(ctx, args)
}

// The passkey methods' params and replies, as the root's mail_secret_wire.go names them; the daemon reads params
// strictly, and bytes travel as JSON's base64.
type sidecarControlMailPasskeyClientParams struct {
	ClientDataHash []byte `json:"client_data_hash,omitempty"`
	Challenge      []byte `json:"challenge,omitempty"`
	Origin         string `json:"origin,omitempty"`
}

type sidecarControlMailPasskeyCreateParams struct {
	sidecarControlMailScope
	EntryId    sidecar.Id `json:"entry_id"`
	RpId       string     `json:"rp_id"`
	UserHandle []byte     `json:"user_handle"`
	UserName   string     `json:"user_name,omitempty"`
	sidecarControlMailPasskeyClientParams
	Replace bool `json:"replace,omitempty"`
}

type sidecarControlMailPasskeyAssertParams struct {
	sidecarControlMailScope
	EntryId sidecar.Id `json:"entry_id"`
	RpId    string     `json:"rp_id"`
	sidecarControlMailPasskeyClientParams
	AllowCredentialIds [][]byte `json:"allow_credential_ids,omitempty"`
}

type sidecarControlMailPasskeyRegistrationReply struct {
	CredentialId       []byte `json:"credential_id"`
	RpId               string `json:"rp_id"`
	UserHandle         []byte `json:"user_handle"`
	AuthenticatorData  []byte `json:"authenticator_data"`
	AttestationObject  []byte `json:"attestation_object"`
	ClientDataJson     []byte `json:"client_data_json,omitempty"`
	PublicKey          []byte `json:"public_key"`
	PublicKeyAlgorithm int64  `json:"public_key_algorithm"`
	CreatedMs          int64  `json:"created_ms"`
	sidecarControlUnlockRefusal
}

type sidecarControlMailPasskeyAssertionReply struct {
	CredentialId      []byte `json:"credential_id"`
	AuthenticatorData []byte `json:"authenticator_data"`
	ClientDataJson    []byte `json:"client_data_json,omitempty"`
	Signature         []byte `json:"signature"`
	UserHandle        []byte `json:"user_handle"`
	sidecarControlUnlockRefusal
}

// The params of a client data. The app's word that it verified the person stays here: ur asks them itself.
func sidecarControlMailPasskeyClientOf(client sidecar.MailPasskeyClient) sidecarControlMailPasskeyClientParams {
	return sidecarControlMailPasskeyClientParams{ClientDataHash: client.ClientDataHash, Challenge: client.Challenge, Origin: client.Origin}
}

// Whose the daemon is that this app is attached to, which must be memberId's on the network it follows.
func (self *sidecarMailRemoteBackend) passkeyScope(memberId sidecar.Id) (*sidecarControlMailScope, error) {
	networkId, err := sidecar.ParseId(self.networkSelection().network)
	if err != nil {
		return nil, errSidecarRemoteOffline
	}
	return self.mailScope(sidecarViewPerson{networkId: networkId, memberId: memberId})
}

// See sidecarMailPasskeyBackend: mail.vault.passkey.create, for which ur asks the person. The daemon's write may wait for a
// key's log, and says so, which holds the bound too.
func (self *sidecarMailRemoteBackend) createPasskey(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error) {
	scope, err := self.passkeyScope(memberId)
	if err != nil {
		return nil, err
	}
	params := &sidecarControlMailPasskeyCreateParams{
		sidecarControlMailScope: *scope, EntryId: args.EntryId, RpId: args.RpId, UserHandle: args.UserHandle,
		UserName: args.UserName, sidecarControlMailPasskeyClientParams: sidecarControlMailPasskeyClientOf(args.Client), Replace: args.Replace,
	}
	reply := &sidecarControlMailPasskeyRegistrationReply{}
	if err := self.askPerson(ctx, sidecarControlMethodMailPasskeyCreate, params, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "make a passkey through its daemon")
	}
	if reply.Refused != "" {
		return nil, self.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	}
	credentialId, err := sidecar.IdFromBytes(reply.CredentialId)
	if err != nil || len(reply.AuthenticatorData) == 0 || len(reply.AttestationObject) == 0 || len(reply.PublicKey) == 0 {
		return nil, errSidecarMailUnavailable
	}
	return &sidecar.MailPasskeyRegistration{
		CredentialId: credentialId, RpId: reply.RpId, UserHandle: reply.UserHandle, AuthenticatorData: reply.AuthenticatorData,
		AttestationObject: reply.AttestationObject, ClientDataJson: reply.ClientDataJson, PublicKey: reply.PublicKey,
		PublicKeyAlgorithm: reply.PublicKeyAlgorithm, Created: time.UnixMilli(reply.CreatedMs),
	}, nil
}

// See sidecarMailPasskeyBackend: mail.vault.passkey.assert, for which ur asks the person.
func (self *sidecarMailRemoteBackend) passkeyAssertion(ctx context.Context, memberId sidecar.Id, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error) {
	scope, err := self.passkeyScope(memberId)
	if err != nil {
		return nil, err
	}
	params := &sidecarControlMailPasskeyAssertParams{
		sidecarControlMailScope: *scope, EntryId: args.EntryId, RpId: args.RpId,
		sidecarControlMailPasskeyClientParams: sidecarControlMailPasskeyClientOf(args.Client), AllowCredentialIds: args.AllowCredentialIds,
	}
	reply := &sidecarControlMailPasskeyAssertionReply{}
	if err := self.askPerson(ctx, sidecarControlMethodMailPasskeyAssert, params, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "sign with a passkey through its daemon")
	}
	if reply.Refused != "" {
		return nil, self.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	}
	credentialId, err := sidecar.IdFromBytes(reply.CredentialId)
	if err != nil || len(reply.AuthenticatorData) == 0 || len(reply.Signature) == 0 {
		return nil, errSidecarMailUnavailable
	}
	return &sidecar.MailPasskeyAssertion{
		CredentialId: credentialId, AuthenticatorData: reply.AuthenticatorData, ClientDataJson: reply.ClientDataJson,
		Signature: reply.Signature, UserHandle: reply.UserHandle,
	}, nil
}
