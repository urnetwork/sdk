//go:build !ios_extension && !js

package sdk

// B8 through `ur daemon`: the daemon checks the Owner, asks the paired receiver and builds the designation, and this
// app's own presence key signs what the daemon answers. Nothing here says yes for the person.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The errors of the receiver's own read, which a daemon answers as their text and an app's own core as themselves.
var sidecarMailStoreErrors = []error{
	sidecar.ErrMailRemoteRefused, sidecar.ErrEvsHolderOffline, sidecar.ErrMailOnReceiver, sidecar.ErrMailNoMailbox, sidecar.ErrMailVaultNotConsented,
	sidecar.ErrMailUnbound,
}

// mail.store.receiver's reply.
type sidecarControlMailStoreReceiverReply struct {
	Receiver *sidecar.MailStoreCandidate   `json:"receiver,omitempty"`
	Refusal  *sidecarControlStorageRefusal `json:"refusal,omitempty"`
}

// A setup call's error as this app's own core gives it, and one refusal for a daemon older than the setup.
func sidecarMailStoreError(err error) error {
	err = sidecarRemoteKnown(sidecarRemoteError(err), sidecarMailStoreErrors...)
	var known *sidecarRemoteKnownError
	switch {
	case errors.Is(err, errSidecarRemoteNoMethod):
		return &sidecarStorageRefusal{code: SidecarErrorUnsupported, message: "this ur daemon does not set up a mail store"}
	case errors.As(err, &known) && sidecarVaultWaiting(err) == "":
		return errors.Join(known.known...)
	}
	return err
}

// See sidecarStorageMailSetup.
func (self *sidecarStorageRemoteBackend) mailStoreOwner(ctx context.Context) (bool, error) {
	reply := &sidecar.DaemonMailStoreAllowedReply{}
	err := self.remote.call(ctx, sidecar.DaemonMethodMailStoreAllowed, &sidecar.DaemonMailStoreParams{Network: self.network()}, false, reply)
	return err == nil && reply.Allowed, sidecarMailStoreError(err)
}

// See sidecarStorageMailSetup.
func (self *sidecarStorageRemoteBackend) mailStoreReceiver(ctx context.Context) (*sidecar.MailStoreCandidate, error) {
	reply := &sidecarControlMailStoreReceiverReply{}
	if err := self.remote.call(ctx, sidecar.DaemonMethodMailStoreReceiver, &sidecar.DaemonMailStoreParams{Network: self.network()}, false, reply); err != nil {
		return nil, sidecarMailStoreError(err)
	}
	if err := reply.Refusal.refusal(); err != nil {
		return nil, err
	}
	return reply.Receiver, nil
}

// See sidecarStorageMailSetup. The daemon asks the receiver again before it answers the bytes signer signs.
func (self *sidecarStorageRemoteBackend) designateMailStoreReceiver(ctx context.Context, expected sidecar.Id, signer SidecarPresenceSigner) error {
	reply := &sidecarControlStorageReply{}
	params := &sidecar.DaemonMailStoreDesignateParams{Network: self.network(), SidecarId: expected}
	refusal, err := sidecarRemotePresenceAct(ctx, self.remote, self.network(), sidecar.DaemonMethodMailStoreDesignateBegin, params,
		sidecar.DaemonMethodMailStoreDesignateFinish, signer, reply)
	switch {
	case errors.Is(err, errSidecarPresenceRefused), errors.Is(err, errSidecarPresenceNoSigner), errors.Is(err, errSidecarPresenceEvidence):
		// nothing was signed: the act lapses on the daemon
		return &sidecarStorageRefusal{code: sidecarStorageRefused, message: err.Error()}
	case err != nil:
		return sidecarMailStoreError(err)
	case refusal != nil:
		return &sidecarStorageRefusal{code: refusal.Code, message: "the daemon refused the act before anything was signed"}
	}
	_, err = reply.answer()
	return err
}
