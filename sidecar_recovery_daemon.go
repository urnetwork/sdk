//go:build !ios_extension && !js

package sdk

// A member's recovery code from an app that reaches its sidecar through ur daemon, or runs it itself: the same two acts
// over both, with the same answers.
//
//	a new code   is drawn here and shown here. The core gets the two public keys and the signature that bind it: over the
//	             daemon keychain.recovery_anchor says what to sign, and keychain.recovery_bind.begin and .finish bind it,
//	             the app's presence key countersigning between them where the log asks for one (sidecar_presence.go). No
//	             word of it crosses the socket
//	getting in   the words typed here cross once, in recovery.recover, after the daemon has said that its sidecar is the
//	             signed-in person's. Nothing sends them again
//
// Both go on a session of their own, so the app's other calls don't wait for them, and both name the person the app is
// signed in as, which the daemon checks before it does anything. A daemon from before that check gets neither.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"

	"github.com/urnetwork/sidecar"
)

// CreateRecoveryCode's own code over the daemon, beside SidecarErrorOtherMember and SidecarErrorUnsupported.
const (
	// The answer to the binding was lost, so nobody can say whether the new code is in effect. It isn't shown: the
	// person makes another and keeps the old one until then.
	SidecarCodeRecoveryUnconfirmed = "RECOVERY_UNCONFIRMED"
)

// The binding was sent, and no answer came.
var errSidecarRecoveryUnconfirmed = errors.New("ur did not answer, so it is not known whether the new recovery code is in effect: make another one, and keep the one you have until then")

// The daemon's anchor is not one a code can be bound at.
var errSidecarRecoveryAnchorReply = errors.New("the daemon's answer names no genesis of this network")

// The core's errors that a daemon's refusal of a recovery call can carry.
var sidecarRecoveryDaemonErrs = []error{
	sidecar.ErrSidecarOtherMember,
	sidecar.ErrRecoveryBindingGated, sidecar.ErrRecoveryBindingNotReady, sidecar.ErrRecoveryBindingNotEligible, sidecar.ErrRecoveryBindingRolesOff,
	sidecar.ErrRecoveryKeys,
	sidecar.ErrRecoveryCodeWords, sidecar.ErrRecoveryCodeChecksum,
	sidecar.ErrSidecarRecoveryUnbound, sidecar.ErrSidecarRecoveryOtherCode, sidecar.ErrSidecarRecoveryAdmitted, sidecar.ErrSidecarRecoveryUnavailable,
	sidecar.ErrSidecarRecoveryRefused, sidecar.ErrSidecarRecoveryStopped, sidecar.ErrSidecarRevoked, sidecar.ErrSidecarPassLimited,
	sidecar.ErrSidecarNoIdentity, sidecar.ErrSidecarActNoAuthority, sidecar.ErrSidecarActPresence, sidecar.ErrSidecarActRefused, sidecar.ErrSidecarActMode,
	sidecar.ErrDaemonMethodPersonOnly,
}

// A backend that binds a code drawn in the app. The caller erases code. ErrSidecarActPending comes with the rotation: the
// binding is signed, and its post still goes. errSidecarRecoveryUnconfirmed says that it may be. After any other error
// nothing is bound.
type sidecarRecoveryCodeBinder interface {
	bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, signer SidecarPresenceSigner) (*sidecar.RecoveryRotation, error)
}

// The person the app is signed in as now, zero for nobody and for a Sidecar that was opened without a sign-in.
func (self *Sidecar) signedInMember() sidecar.Id {
	if self.memberOf != nil {
		return self.memberOf()
	}
	_, signIn := sidecarSignedInPerson(self.networkSpace)
	return signIn.MemberId
}

// Binds code, which the caller drew and erases, as the signed-in member's: see sidecarRecoveryCodeBinder.
func (self *SidecarApprovals) bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode) (*sidecar.RecoveryRotation, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	binder, ok := self.backend.(sidecarRecoveryCodeBinder)
	if !ok {
		return nil, errSidecarApprovalsUnavailable
	}
	return binder.bindRecoveryCode(ctx, code, self.signer)
}

// Draws a code and binds it. Its words are in the rotation only where the binding is signed.
func (self *SidecarApprovals) newRecoveryCode(ctx context.Context) (*sidecar.RecoveryRotation, error) {
	code, err := sidecar.NewRecoveryCode(rand.Reader)
	if err != nil {
		return nil, err
	}
	defer code.Erase()
	// before the binding, which erases the code: words that can't be read would leave the person with a code in effect
	// that nobody knows
	words, err := code.Words()
	if err != nil {
		return nil, err
	}
	rotation, err := self.bindRecoveryCode(ctx, code)
	if rotation == nil || err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		clear(words)
		return nil, err
	}
	rotation.Words = words
	return rotation, err
}

// code's 12 words as one text, in a buffer that the caller clears. It has its whole size from the start, since one that
// grows leaves a copy behind, and a string can't be cleared at all. Each word by itself is the word list's own. Copies
// that nothing here reaches stay until they are collected: the JSON encoder's own buffer, and the text a typed code is
// parsed from.
func sidecarRecoveryWordsOf(code *sidecar.RecoveryCode) ([]byte, error) {
	words, err := code.Words()
	if err != nil {
		return nil, err
	}
	defer clear(words)
	// a space between two words
	byteCount := len(words) - 1
	for _, word := range words {
		byteCount += len(word)
	}
	text := make([]byte, 0, byteCount)
	for i, word := range words {
		if 0 < i {
			text = append(text, ' ')
		}
		text = append(text, word...)
	}
	return text, nil
}

// The public half of code for the network whose Signed Genesis has this hash, and the hash its binding is known by.
func sidecarRecoveryBindingOf(code *sidecar.RecoveryCode, networkId sidecar.Id, genesisSha256 []byte) (*sidecar.RecoveryBinding, []byte, error) {
	keys, err := code.Keys()
	if err != nil {
		return nil, nil, err
	}
	defer keys.Erase()
	genesisSig, err := keys.SignGenesis(networkId, genesisSha256)
	if err != nil {
		return nil, nil, err
	}
	return &sidecar.RecoveryBinding{
		SigningPublicKey: keys.SigningPublicKey(), XwingPublicKey: keys.XwingPublicKey(), GenesisSig: genesisSig,
	}, keys.KeySha256(), nil
}

// See sidecarRecoveryCodeBinder.
func (self *sidecarApprovalsCoreBackend) bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, signer SidecarPresenceSigner) (*sidecar.RecoveryRotation, error) {
	networkId, genesisSha256, err := self.local.RecoveryAnchor()
	if err != nil {
		return nil, err
	}
	binding, _, err := sidecarRecoveryBindingOf(code, networkId, genesisSha256)
	if err != nil {
		return nil, err
	}
	rotation, err := self.local.BindRecovery(ctx, binding, false, sidecar.SidecarActConfirmed,
		sidecarActCheckOf(signer, SidecarPresenceActRecoveryCode, ""))
	self.local.AwaitRecoveryWraps(ctx, rotation)
	return rotation, err
}

// See sidecarRecoveryCodeBinder.
func (self *sidecarApprovalsRemoteBackend) bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, signer SidecarPresenceSigner) (*sidecar.RecoveryRotation, error) {
	scope, err := sidecarRecoveryScopeOf(self.remote, self.member)
	if err != nil {
		return nil, err
	}
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	return sidecarBindRecoveryCodeOn(ctx, session, scope, code, signer)
}

// The binding of code on session, which stays open: an unlock that the person gave in it for this code stands for it.
func sidecarBindRecoveryCodeOn(ctx context.Context, session *sidecarRemoteSession, scope *sidecar.DaemonRecoveryScope, code *sidecar.RecoveryCode, signer SidecarPresenceSigner) (*sidecar.RecoveryRotation, error) {
	anchor := &sidecar.DaemonRecoveryAnchorReply{}
	if err := session.call(ctx, sidecar.DaemonMethodRecoveryAnchor, scope, false, anchor); err != nil {
		return nil, sidecarRecoveryDaemonErr(err)
	}
	if err := sidecarRecoveryMemberErr(scope, anchor.MemberId); err != nil {
		return nil, err
	}
	if len(anchor.GenesisSha256) != sha256.Size || scope.Network != "" && anchor.NetworkId.String() != scope.Network {
		return nil, errSidecarRecoveryAnchorReply
	}
	binding, keySha256, err := sidecarRecoveryBindingOf(code, anchor.NetworkId, anchor.GenesisSha256)
	if err != nil {
		return nil, err
	}
	params := &sidecar.DaemonRecoveryBindParams{
		DaemonRecoveryScope: *scope,
		SigningPublicKey:    binding.SigningPublicKey, XwingPublicKey: binding.XwingPublicKey, GenesisSig: binding.GenesisSig,
	}
	finish, refusal, err := sidecarRemotePresenceBegin(ctx, session.call, scope.Network, sidecar.DaemonMethodRecoveryBindBegin, params, signer)
	if err != nil {
		return nil, sidecarRecoveryDaemonErr(err)
	}
	if refusal != nil {
		return nil, sidecarDeviceRefusalErrOf(refusal)
	}
	reply := &sidecar.DaemonRecoveryBindReply{}
	switch err := sidecarRemoteError(session.call(ctx, sidecar.DaemonMethodRecoveryBindFinish, finish, true, reply)); {
	case sidecarRemoteUnanswered(err):
		return nil, errSidecarRecoveryUnconfirmed
	case err != nil:
		return nil, sidecarRecoveryDaemonErr(err)
	case reply.RefusalCode != "":
		return nil, sidecarDeviceRefusalErrOf(&sidecarControlDeviceRefusal{Code: reply.RefusalCode})
	case !bytes.Equal(reply.KeySha256, keySha256):
		// the answer is about another code than the one drawn here
		return nil, errSidecarRecoveryUnconfirmed
	case reply.Pending:
		return reply.Rotation(false), sidecar.ErrSidecarActPending
	}
	return reply.Rotation(false), nil
}

// Whose sidecar a recovery call is for, or ErrSidecarNoIdentity while nobody is signed in to the app.
func sidecarRecoveryScopeOf(remote sidecarBackend, member func() sidecar.Id) (*sidecar.DaemonRecoveryScope, error) {
	memberId := sidecar.Id{}
	if member != nil {
		memberId = member()
	}
	if memberId == (sidecar.Id{}) {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	scope := &sidecar.DaemonRecoveryScope{ExpectedMemberId: memberId.String()}
	if named, ok := remote.(interface{ network() string }); ok {
		scope.Network = named.network()
	}
	return scope, nil
}

// Whether the daemon, which says that its sidecar is named's, is the person's. One that names nobody is from before the
// check, and is asked nothing more.
func sidecarRecoveryMemberErr(scope *sidecar.DaemonRecoveryScope, named string) error {
	switch named {
	case "":
		return errSidecarRemoteNoMethod
	case scope.ExpectedMemberId:
		return nil
	}
	return sidecar.ErrSidecarOtherMember
}

// A daemon's refusal with the core's errors it carries.
func sidecarRecoveryDaemonErr(err error) error {
	return sidecarRemoteKnown(sidecarRemoteError(err), sidecarRecoveryDaemonErrs...)
}

// RecoverWithCode over the daemon. It erases code before the words cross.
func sidecarRecoverOverDaemon(ctx context.Context, remote sidecarBackend, member func() sidecar.Id, code *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error) {
	scope, err := sidecarRecoveryScopeOf(remote, member)
	if err != nil {
		return nil, err
	}
	session := newSidecarRemoteSession(remote)
	defer session.close()
	// whose sidecar it is, before a word leaves the app
	var enrollment sidecar.SidecarEnrollment
	if err := session.call(ctx, sidecarControlMethodEnrollment, &sidecarControlNetworkParams{Network: scope.Network}, false, &enrollment); err != nil {
		return nil, sidecarRecoveryDaemonErr(err)
	}
	if err := sidecarRecoveryMemberErr(scope, enrollment.MemberId); err != nil {
		return nil, err
	}
	words, err := sidecarRecoveryWordsOf(code)
	if err != nil {
		return nil, err
	}
	defer clear(words)
	code.Erase()
	params := &sidecar.DaemonRecoverParams{DaemonRecoveryScope: *scope, Words: words}
	reply := &sidecar.DaemonRecoverReply{}
	if err := session.call(ctx, sidecar.DaemonMethodRecoveryRecover, params, true, reply); err != nil {
		return nil, sidecarRecoveryDaemonErr(err)
	}
	if reply.Error == "" {
		return reply.Recovery(), nil
	}
	return reply.Recovery(), sidecarRemoteKnown(&sidecarControlError{Message: reply.Error}, sidecarRecoveryDaemonErrs...)
}
