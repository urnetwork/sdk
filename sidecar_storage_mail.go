//go:build !ios_extension && !js

// B8 opens a separate authenticated app role for the Owner's store setup.
// The fill itself has no storage capability and performs no designation.

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The in-process core and ur daemon (sidecar_storage_mail_remote.go) both do this. Every operation uses the current
// sign-in and the app's own signer.
type sidecarStorageMailSetup interface {
	mailStoreOwner(context.Context) (bool, error)
	mailStoreReceiver(context.Context) (*sidecar.MailStoreCandidate, error)
	designateMailStoreReceiver(context.Context, sidecar.Id, SidecarPresenceSigner) error
}

// Whether this local device may offer setup. No receiver call.
func (self *sidecarStorageLocalBackend) mailStoreOwner(ctx context.Context) (bool, error) {
	ok := false
	err := self.work(func() error { ok = self.local.CanSetUpMailStore(); return nil })
	return err == nil && ok, nil
}

// The setup an Owner may use now, else the refusal or the fault. No receiver call.
func (self *SidecarStorage) mailSetup(ctx context.Context) (sidecarStorageMailSetup, error) {
	refused := &sidecarStorageRefusal{code: sidecarStorageRefused, message: "store setup unavailable"}
	backend, ok := self.backend.(sidecarStorageMailSetup)
	if !ok || ctx.Err() != nil {
		return nil, refused
	}
	if owner, err := backend.mailStoreOwner(ctx); err != nil {
		return nil, err
	} else if !owner {
		return nil, refused
	}
	return backend, nil
}

// The verified receiver, freshly challenged over this device's own pairing.
func (self *sidecarStorageLocalBackend) mailStoreReceiver(ctx context.Context) (*sidecar.MailStoreCandidate, error) {
	var answer *sidecar.MailStoreCandidate
	err := self.work(func() error {
		var err error
		answer, err = self.local.MailStoreReceiver(ctx, sidecar.Id{})
		return err
	})
	return answer, sidecarStorageLocalErr(err)
}

// Confirm the exact receiver shown. A new challenge precedes the ordinary storage signer.
func (self *sidecarStorageLocalBackend) designateMailStoreReceiver(ctx context.Context, expected sidecar.Id, signer SidecarPresenceSigner) error {
	return sidecarStorageLocalErr(self.work(func() error {
		return self.local.DesignateMailStoreReceiver(ctx, expected, sidecar.SidecarActConfirmed, sidecarActCheckOf(signer, SidecarPresenceActMailStore, ""))
	}))
}

// Check the current Owner's eligibility for the store setup entry without contacting a peer. A daemon without the
// setup answers the code SidecarErrorUnsupported, here and in the two calls below.
func (self *SidecarStorage) CanSetUpMailStore(callback SidecarResultCallback) {
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		_, err := self.mailSetup(ctx)
		self.answer(callback, "", err)
		return nil
	})
}

// Return the current, verified daemon in Value as JSON with sidecar_id, optional name and free_bytes.
// There is no cached or manually entered target.
func (self *SidecarStorage) GetMailStoreReceiver(callback SidecarResultCallback) {
	self.run1(self.faultOf(callback), func(ctx context.Context) error {
		backend, err := self.mailSetup(ctx)
		if err != nil {
			self.answer(callback, "", err)
			return nil
		}
		candidate, err := backend.mailStoreReceiver(ctx)
		if err == nil {
			// the role may have changed while the receiver answered
			_, err = self.mailSetup(ctx)
		}
		if err == nil && (candidate == nil || candidate.SidecarId == (sidecar.Id{}) || candidate.FreeBytes <= 0) {
			err = &sidecarStorageRefusal{code: sidecarStorageRefused, message: "no eligible receiver"}
		}
		var raw []byte
		if err == nil {
			raw, err = json.Marshal(candidate)
		}
		self.answer(callback, string(raw), err)
		return nil
	})
}

// The Owner confirmed the displayed receiver on this device, and proves it with the app's own presence key.
// Pairing, migration and any approvals remain separate.
func (self *SidecarStorage) SetMailStoreReceiver(expected *Id, callback SidecarResultCallback) {
	if expected == nil || expected.id == ([16]byte{}) {
		self.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a receiver is required"})
		return
	}
	target := sidecar.Id(expected.id)
	self.runSigned(self.faultOf(callback), func(ctx context.Context) error {
		backend, err := self.mailSetup(ctx)
		if err != nil {
			self.answer(callback, "", err)
			return nil
		}
		err = backend.designateMailStoreReceiver(ctx, target, self.signer)
		self.answer(callback, "", err)
		if err == nil {
			self.Refresh()
		}
		return nil
	})
}
