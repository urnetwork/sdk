//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// A metadata-only view for T41 on the current Sidecar. The app calls
// EraseSavedSecret with the entry it showed at confirmation. Only a
// verified dialog in the daemon can open a saved value for a call.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The control methods and their wire parameters also build on mobile,
// which links no desktop daemon.
const (
	sidecarControlMethodSecretsList   = "secrets.list"
	sidecarControlMethodSecretsRemove = "secrets.remove"
)

// The list request carries only a network. Removal includes the exact
// displayed metadata. No operation supplies or receives a saved value.
type sidecarControlSecretsParams struct {
	Network string               `json:"network"`
	Shown   *sidecar.HumanSecret `json:"shown,omitempty"`
}

// Returns a JSON array of name, type, destination, saved and last-use
// times. Decode into the typed view before crossing the application bridge.
func (self *SidecarRedactions) SavedSecrets() (string, error) {
	return traceWithReturnError(func() (string, error) {
		entries, err := self.savedSecrets(nil)
		if err != nil {
			return "", err
		}
		if entries == nil {
			entries = []sidecar.HumanSecret{}
		}
		data, err := json.Marshal(entries)
		return string(data), err
	})
}

// After confirmation, pass the complete item from SavedSecrets. A stale
// item must be refreshed before it can be removed.
func (self *SidecarRedactions) EraseSavedSecret(shownJson string) error {
	return traceWithError(func() error {
		var shown sidecar.HumanSecret
		if json.Unmarshal([]byte(shownJson), &shown) != nil || shown.Name == "" || shown.SavedAtMs <= 0 || shown.Destination.Origin == "" {
			return sidecar.ErrHumanInputField
		}
		_, err := self.savedSecrets(&shown)
		return err
	})
}

// Check the lifetime on both sides of a call. A paired network switch
// invalidates even a successful list reply.
func (self *SidecarRedactions) savedSecrets(shown *sidecar.HumanSecret) ([]sidecar.HumanSecret, error) {
	if !self.available() {
		return nil, sidecar.ErrSidecarClosed
	}
	var entries []sidecar.HumanSecret
	var err error
	switch {
	case self.args.local != nil:
		if shown == nil {
			entries, err = self.args.local.SavedHumanInputs(self.ctx)
		} else {
			err = self.args.local.EraseSavedHumanInput(self.ctx, *shown)
		}
	case self.args.remote != nil:
		remote := self.args.remote
		scope := sidecarAutoApprovalsRemoteScopeOf(remote)
		if !self.available() || scope.closed {
			return nil, sidecar.ErrSidecarClosed
		}
		if scope.network == "" {
			return nil, sidecar.ErrHumanInputUnavailable
		}
		params := &sidecarControlSecretsParams{Network: scope.network, Shown: shown}
		if shown == nil {
			err = remote.call(self.ctx, sidecarControlMethodSecretsList, params, false, &entries)
		} else {
			err = remote.call(self.ctx, sidecarControlMethodSecretsRemove, params, true, &struct{}{})
		}
		if scope != sidecarAutoApprovalsRemoteScopeOf(remote) {
			return nil, sidecar.ErrSidecarClosed
		}
	default:
		return nil, ErrSidecarComputeNotBuilt
	}
	if !self.available() {
		return nil, sidecar.ErrSidecarClosed
	}
	return entries, err
}
