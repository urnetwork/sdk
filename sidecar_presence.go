//go:build !ios_extension && !js

// SignWithPresence wiring (§18.5's SidecarPresenceSigner, D-SDK-30, §5.6's approval and presence countersignature,
// §6.9's WebAuthnEvidence; owner decisions 185, 187; SDK-M8-05): the app's presence key, a Secure Enclave or platform
// FIDO key, signs the act's countersigned bytes wherever §7.9's presence row covers an act this device signs. Whether
// it does is the log's, never the caller's: nothing here decides that an act needs presence or may skip it.
//
//	local    sidecarPresenceCheckOf: the core's act calls the check with its countersigned bytes before it signs any
//	         statement (identity_act.go). The app's SignWithPresence gets them as standard base64 and answers standard
//	         base64 of §6.9's WebAuthnEvidence, encoded, which the act verifies against a live presence key of this
//	         sidecar's before it signs. "" is the person's refusal; a panic, an answer that does not decode, or no
//	         signer at all is the same, and the act signs nothing (REVOKE_CANCELLED)
//	remote   §5.8's two calls (sidecarRemotePresenceAct): the first, confirmed, makes the daemon build the act and
//	         answer its countersigned bytes and an act id, signing nothing; the app signs the bytes here; the second,
//	         confirmed, sends the evidence back under that id, and only then does the daemon sign, each statement
//	         carrying the countersignature. A first answer with no bytes is an act the log does not cover, which the
//	         second call signs on the person's confirmation alone. An empty signature, or no signer, ends it after the
//	         first call, so the daemon signs nothing and the act it built lapses
//	wire     for a revocation, devices.revoke.begin takes devices.revoke's params ({network, plan_id, revoke_key_ids})
//	         and answers {act_id, countersigned, refusal}; devices.revoke.finish takes {network, act_id, evidence} and
//	         answers devices.revoke's reply. CORE-M8-03 serves both (this is the shape the sdk calls); a daemon from
//	         before them answers the first method not found, and the app then takes the one confirmed devices.revoke,
//	         under the daemon's own presence prompt
//
// The bytes and the evidence go only between the core or the daemon and the app's signer: nothing here logs either.

package sdk

import (
	"context"
	"encoding/base64"
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

var (
	// The app has no presence signer, so another device approves: an act the log covers is not signed here.
	errSidecarPresenceNoSigner = errors.New("this app holds no presence key, so another device approves")
	// The person refused the presence check, or the key failed: SignWithPresence answered "".
	errSidecarPresenceRefused = errors.New("the presence check was refused")
	// SignWithPresence answered something that is no base64 of an encoded WebAuthnEvidence naming a key.
	errSidecarPresenceEvidence = errors.New("the presence key's answer is no WebAuthnEvidence")
)

// Why a presence check of the person's did not pass, or stands (SidecarApprovalsSnapshot.OutcomePresenceId and its like).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarPresenceKeyOk = "ok"
	// this device holds no presence key: add one, or another device approves
	SidecarPresenceKeyNone = "none"
	// the person cancelled, or was not recognised
	SidecarPresenceKeyRefused = "refused"
	// the device has no passcode, so it can check nobody
	SidecarPresenceKeyNoPasscode = "no_passcode"
	// too many tries failed: the device wants its passcode first
	SidecarPresenceKeyLockedOut = "locked_out"
	// the network counts on a key that this device no longer has: another device removes it
	SidecarPresenceKeyLost = "lost"
	// it can't be read or used now
	SidecarPresenceKeyFailed = "failed"
	// this device can keep no such key
	SidecarPresenceKeyUnsupported = "unsupported"
)

// What the person confirms (SidecarPresenceKeyHost.SignWithPresenceKey), which the app says in its own words. None is an
// act with no words here: the app says that it is a change to the network.
const (
	SidecarPresenceActNone = ""
	// subjectId is the item's action, or its kind where it is no agent's request
	SidecarPresenceActApprove = "approve"
	SidecarPresenceActDeny    = "deny"
	// a sensitive answer, for the site and the agent the dialog named (T42)
	SidecarPresenceActPrivateInput = "private_input"
	SidecarPresenceActRevokeDevice = "revoke_device"
	SidecarPresenceActRemoveMember = "remove_member"
	SidecarPresenceActRecoveryCode = "recovery_code"
	SidecarPresenceActStoreIndexer = "store_indexer"
	SidecarPresenceActMailStore    = "mail_store"
	SidecarPresenceActPairDevice   = "pair_device"
	SidecarPresenceActUnpairDevice = "unpair_device"
	SidecarPresenceActAddKey       = "add_key"
	SidecarPresenceActRemoveKey    = "remove_key"
)

// An act as the person is asked for it: a SidecarPresenceAct* value and what it is about, "" for none.
type sidecarPresenceAct struct {
	id        string
	subjectId string
}

// A signer that names the act to the person, and says why it signed nothing. An app's own signer does neither.
type sidecarActSigner interface {
	// §6.9's WebAuthnEvidence over message, encoded
	signAct(act sidecarPresenceAct, message []byte) ([]byte, error)
}

// A signer that says beforehand whether it could sign.
type sidecarStandingSigner interface {
	// a SidecarPresenceKey* value, and the key it would ask for when that is SidecarPresenceKeyOk
	standing() (statusId string, keyId []byte)
}

// An error that says why the person's check did not pass.
type sidecarPresenceFailure interface {
	error
	// a SidecarPresenceKey* value
	presenceId() string
}

// Why the check that ended in err did not pass, a SidecarPresenceKey* value; "" for an error of another kind, and where
// the app's signer does not say.
func sidecarPresenceIdOf(err error) string {
	var failure sidecarPresenceFailure
	if errors.As(err, &failure) {
		return failure.presenceId()
	}
	return ""
}

// A signer that needs the core it signs for, given once as the Sidecar opens.
type sidecarBoundSigner interface {
	bind(ctx context.Context, local *sidecar.Sidecar)
}

// Calls signer's SignWithPresence over message, under trace, since a panic that crosses the binding would exit the
// app: the evidence's encoded bytes, or an error for no signer, a refusal, a panic or an answer that does not decode.
// The bytes are checked as far as their shape: a key_id and a signature. Whether they verify is the act's to say.
func sidecarSignWithPresence(signer SidecarPresenceSigner, message []byte) ([]byte, error) {
	return sidecarSignActWithPresence(signer, sidecarPresenceAct{id: SidecarPresenceActNone}, message)
}

// sidecarSignWithPresence, naming act to a signer that shows it.
func sidecarSignActWithPresence(signer SidecarPresenceSigner, act sidecarPresenceAct, message []byte) ([]byte, error) {
	if signer == nil {
		return nil, errSidecarPresenceNoSigner
	}
	if actSigner, ok := signer.(sidecarActSigner); ok {
		return traceWithReturnError(func() ([]byte, error) {
			return actSigner.signAct(act, message)
		})
	}
	answer, err := traceWithReturn(func() string {
		return signer.SignWithPresence(base64.StdEncoding.EncodeToString(message))
	})
	if err != nil {
		return nil, errSidecarPresenceRefused
	}
	if answer == "" {
		return nil, errSidecarPresenceRefused
	}
	encoded, err := base64.StdEncoding.Strict().DecodeString(answer)
	if err != nil {
		return nil, errSidecarPresenceEvidence
	}
	evidence := &bridge.WebAuthnEvidence{}
	if err := proto.Unmarshal(encoded, evidence); err != nil || len(evidence.GetKeyId()) == 0 || len(evidence.GetSignature()) == 0 {
		return nil, errSidecarPresenceEvidence
	}
	return encoded, nil
}

// The core's presence check over the app's signer: the act's countersigned bytes in, §6.9's evidence out. Nil for no
// signer, so an act the log covers answers ErrSidecarActPresence with nothing signed, as it does for a refusal.
func sidecarPresenceCheckOf(signer SidecarPresenceSigner) sidecar.SidecarPresenceCheck {
	return sidecarActCheckOf(signer, SidecarPresenceActNone, "")
}

// sidecarPresenceCheckOf for one act, which a signer that shows it names to the person.
func sidecarActCheckOf(signer SidecarPresenceSigner, actId string, subjectId string) sidecar.SidecarPresenceCheck {
	if signer == nil {
		return nil
	}
	act := sidecarPresenceAct{id: actId, subjectId: subjectId}
	return func(countersignedBytes []byte) (*bridge.WebAuthnEvidence, error) {
		encoded, err := sidecarSignActWithPresence(signer, act, countersignedBytes)
		if err != nil {
			return nil, err
		}
		evidence := &bridge.WebAuthnEvidence{}
		if err := proto.Unmarshal(encoded, evidence); err != nil {
			return nil, errSidecarPresenceEvidence
		}
		return evidence, nil
	}
}

// The first of §5.8's two calls' answer: the act the daemon built and its countersigned bytes, or §5.6's refusal. The
// shape a daemon serving the two calls answers (CORE-M8-03).
type sidecarControlPresenceBeginReply struct {
	// What the second call names the act by: the daemon keeps the act's statements under it until then.
	ActId *Id `json:"act_id,omitempty"`
	// The act's countersigned bytes (§7.9's presence row): empty for an act the log does not cover.
	Countersigned []byte `json:"countersigned,omitempty"`
	// §5.6's refusal before anything was built.
	Refusal *sidecarControlDeviceRefusal `json:"refusal,omitempty"`
}

// The second call's params: the act, and the evidence, empty for an act the log does not cover.
type sidecarControlPresenceFinishParams struct {
	Network string `json:"network,omitempty"`
	ActId   *Id    `json:"act_id"`
	// §6.9's WebAuthnEvidence, encoded, as SignWithPresence answered it.
	Evidence []byte `json:"evidence,omitempty"`
}

// The daemon answered the first call with neither an act nor a refusal.
var errSidecarPresenceBeginReply = errors.New("the daemon's first call of the act named no act")

// What calls a daemon: the app's one session (sidecarBackend) or one of a wrapper's own (sidecarRemoteSession).
type sidecarRemoteCaller interface {
	call(ctx context.Context, method string, params any, confirmed bool, result any) error
}

// §5.8's two calls (the file's comment): beginMethod with beginParams, confirmed, then, once signer signed the
// countersigned bytes the daemon answered, finishMethod with the evidence, confirmed, decoding its answer into result.
// §5.6's refusal of the first call is answered in refusal, with nothing sent after it. A refusal of the presence check,
// or no signer where the act has bytes to sign, ends the act after the first call with errSidecarPresenceRefused or
// errSidecarPresenceNoSigner, nothing signed.
func sidecarRemotePresenceAct(
	ctx context.Context,
	remote sidecarRemoteCaller,
	network string,
	beginMethod string,
	beginParams any,
	finishMethod string,
	signer SidecarPresenceSigner,
	result any,
) (refusal *sidecarControlDeviceRefusal, err error) {
	finish, refusal, err := sidecarRemotePresenceBegin(ctx, remote, network, beginMethod, beginParams, signer)
	if finish == nil {
		return refusal, err
	}
	return nil, remote.call(ctx, finishMethod, finish, true, result)
}

// The first of the two calls and the signer's answer to it: what the second one sends, or nil with the refusal or the
// error that ended the act with nothing signed.
func sidecarRemotePresenceBegin(
	ctx context.Context,
	remote sidecarRemoteCaller,
	network string,
	beginMethod string,
	beginParams any,
	signer SidecarPresenceSigner,
) (*sidecarControlPresenceFinishParams, *sidecarControlDeviceRefusal, error) {
	begin := &sidecarControlPresenceBeginReply{}
	if err := remote.call(ctx, beginMethod, beginParams, true, begin); err != nil {
		return nil, nil, err
	}
	if begin.Refusal != nil {
		return nil, begin.Refusal, nil
	}
	if begin.ActId == nil {
		return nil, nil, errSidecarPresenceBeginReply
	}
	finish := &sidecarControlPresenceFinishParams{Network: network, ActId: begin.ActId}
	if 0 < len(begin.Countersigned) {
		evidence, err := sidecarSignWithPresence(signer, begin.Countersigned)
		if err != nil {
			// the daemon signs nothing: the act it built lapses unsent
			return nil, nil, err
		}
		finish.Evidence = evidence
	}
	return finish, nil, nil
}
