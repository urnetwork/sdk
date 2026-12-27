//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_lost_keys_daemon.go -- the page of lost keys (sidecar_lost_keys_view_controller.go) on a computer whose
// sidecar ur daemon runs. A daemon with lost keys is attached to no app, so the page opens from the SidecarDaemon and not
// from a Sidecar, and it asks the way that its other acts do (sidecar_keys_lost_daemon.go): on a session of its own, once
// the daemon has named the signed-in person. The code, the pass and the app's token cross once each, and never before that.
//
//   - Starting new leaves the computer not_paired: the page is at its end, and Pair enrolls the computer as a new device.
//   - Who lets the new device in is the network's log at api, which the daemon reads with the token of the app's own
//     device client, since a lost device has none.

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// The page of this computer's lost keys, while the snapshot's reason is keystore_lost: Sidecar.OpenLostKeysViewController
// for the person this hold is signed in as. hasCodePage: the app has the page where a device that waits to be let in takes
// the recovery code. Close it with the page; it ends with this hold too, as where a sign-out ends the daemon under an open page.
func (self *SidecarDaemon) OpenLostKeysViewController(hasCodePage bool) *SidecarLostKeysViewController {
	return newSidecarLostKeysViewController(self.ctx, &sidecarLostKeysDaemonSource{hold: self}, newSidecarAccountRowsMember(self.api), hasCodePage)
}

// The page's calls on the daemon.
type sidecarLostKeysDaemonSource struct {
	hold *SidecarDaemon
}

// See sidecarLostKeysSource. api is asked nothing for it.
func (self *sidecarLostKeysDaemonSource) lost(ctx context.Context) (*sidecarLostKeysAnswer, error) {
	reply, err := self.ask(ctx, nil)
	switch {
	case errors.Is(err, sidecar.ErrSidecarStartOverNothingLost):
		return nil, nil
	case errors.Is(err, sidecar.ErrSidecarOtherMember):
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarErrorOtherMember}
	case errors.Is(err, errSidecarRemoteNoMethod):
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarErrorUnsupported}
	case err != nil:
		return nil, err
	}
	return &sidecarLostKeysAnswer{
		hasPassField: reply.Lost.PassOpens,
		hasCodeField: reply.Lost.RecoveryCopy,
		nextTryIn:    time.Duration(reply.Lost.NextTryInMillis) * time.Millisecond,
	}, nil
}

// See sidecarLostKeysSource.
func (self *sidecarLostKeysDaemonSource) admission(ctx context.Context) (*sidecar.SidecarStartOverAdmission, error) {
	byJwt := []byte(self.hold.clientJwt())
	if len(byJwt) == 0 {
		return nil, errors.New("the app holds no device client token to read the network's log with")
	}
	defer clear(byJwt)
	reply, err := self.ask(ctx, byJwt)
	if err != nil {
		return nil, err
	}
	if reply.Admission == nil {
		return nil, errors.New("api didn't answer who lets a new device in")
	}
	return reply.Admission.Admission(), nil
}

// What the daemon says of the lost keys, and with byJwt who lets a new device in.
func (self *sidecarLostKeysDaemonSource) ask(ctx context.Context, byJwt []byte) (*sidecar.DaemonKeychainStartOverAdmissionReply, error) {
	identity, reason := self.hold.identity()
	if reason != "" {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: reason}
	}
	owner, remote, err := self.hold.open(identity)
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	// the page asks by itself, which is no use of the keychain
	ctx = sidecarQuiet(ctx)
	scope, session, err := sidecarKeysLostSession(ctx, remote, owner.signedInMember)
	if err != nil {
		return nil, err
	}
	defer session.close()
	reply := &sidecar.DaemonKeychainStartOverAdmissionReply{}
	params := &sidecar.DaemonKeychainStartOverAdmissionParams{DaemonRecoveryScope: *scope, ByJwt: byJwt}
	if err := session.call(ctx, sidecar.DaemonMethodKeychainStartOverAdmission, params, false, reply); err != nil {
		return nil, sidecarKeysLostDaemonErr(err)
	}
	return reply, nil
}

// See sidecarLostKeysSource.
func (self *sidecarLostKeysDaemonSource) unlock(ctx context.Context, words *sidecarTeamSecret) *sidecarLostKeysEnd {
	return self.act(ctx, func(answers sidecarKeysLostAnswer) {
		words.use(func(value []byte) { self.hold.UnlockWithRecoveryCode(value, answers) })
	})
}

// See sidecarLostKeysSource.
func (self *sidecarLostKeysDaemonSource) unlockWithPass(ctx context.Context, pass *sidecarTeamSecret) *sidecarLostKeysEnd {
	return self.act(ctx, func(answers sidecarKeysLostAnswer) {
		pass.use(func(value []byte) { self.hold.unlockLostKeysWithPass(value, answers) })
	})
}

// See sidecarLostKeysSource.
func (self *sidecarLostKeysDaemonSource) startNew(ctx context.Context) *sidecarLostKeysEnd {
	return self.act(ctx, func(answers sidecarKeysLostAnswer) { self.hold.StartOverAsNewDevice(answers) })
}

// One of the hold's acts, each of which copies what it is given and answers once. An act goes on where the page closed.
func (self *sidecarLostKeysDaemonSource) act(ctx context.Context, begin func(answers sidecarKeysLostAnswer)) *sidecarLostKeysEnd {
	answers := make(sidecarKeysLostAnswer, 1)
	begin(answers)
	select {
	case result := <-answers:
		return sidecarLostKeysEndOf(result)
	case <-ctx.Done():
		return nil
	}
}

// See sidecarLostKeysSource. The hold's snapshot says when the keys are lost, back or given up.
func (self *sidecarLostKeysDaemonSource) watch(changed func()) Sub {
	return self.hold.AddListener(sidecarLostKeysDaemonChanges(changed))
}

type sidecarLostKeysDaemonChanges func()

func (self sidecarLostKeysDaemonChanges) OnSidecarDaemonChanged() {
	self()
}

// UnlockWithRecoveryCode with the pass that the lost keys had, by the call that ur unlock makes. The pass opens every
// network of this computer that it was set for.
func (self *SidecarDaemon) unlockLostKeysWithPass(pass []byte, callback SidecarResultCallback) {
	kept := bytes.Clone(pass)
	go func() {
		defer clear(kept)
		self.keysLostAct(callback, SidecarDaemonBusyRecover, SidecarCodeRecoveryNotReady, sidecarDaemonKeysAreLost, func(owner *Sidecar, answered SidecarResultCallback) {
			_, remote := owner.backends()
			answered.Result(sidecarLostPassResultOf(sidecarUnlockWithPassOverDaemon(owner.ctx, remote, owner.signedInMember, kept)), nil)
		})
	}()
}

// Opens the lost keys with pass, which crosses once the daemon has named the signed-in person.
func sidecarUnlockWithPassOverDaemon(ctx context.Context, remote sidecarBackend, member func() sidecar.Id, pass []byte) error {
	_, session, err := sidecarKeysLostSession(ctx, remote, member)
	if err != nil {
		return err
	}
	defer session.close()
	params := &sidecarControlUnlockParams{Pass: pass}
	if err := session.call(ctx, sidecarControlMethodUnlock, params, false, nil); err != nil {
		return sidecarRemoteKnown(sidecarKeysLostDaemonErr(err), sidecar.ErrDaemonUnlockRefused)
	}
	return nil
}

// Ok, or the refusal's code alone.
func sidecarLostPassResultOf(err error) *SidecarResult {
	switch {
	case err == nil:
		return &SidecarResult{Ok: true}
	case errors.Is(err, sidecar.ErrSidecarPassRefused):
		return sidecarRecoveryUnlockRefusal(SidecarCodeLostKeysWrongPass)
	case errors.Is(err, sidecar.ErrDaemonUnlockRefused):
		// asked by an agent's program
		return sidecarRecoveryUnlockRefusal(SidecarCodeRecoveryRefused)
	}
	return sidecarRecoveryUnlockRefusal(sidecarRecoveryUnlockCode(err))
}
