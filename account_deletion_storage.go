//go:build !ios_extension && !sidecar_page

package sdk

// account_deletion_storage.go -- what the delete-account sheet says of the network's mail, saved logins, sessions and
// files (owner decision 1167). Deleting the account deletes what we store of them, for good and with no way back, and
// the app can't open what is on the person's own devices any more. A person reads that before they confirm.
//
//	hosted       the network's store is with us
//	own_devices  it is on the network's own devices, and we have no copy
//	either       one sentence for both places: a part is here and a part there, as after a plan that ended, or it
//	             isn't known. What couldn't be read, asked twice, says this, never nothing
//	""           the network has no sidecar, so there is nothing of them, and the sheet is as it was before them
//
// Where the store is follows the limits of the network's plan and is read as every device reads it
// (sidecar.StorageModeOfLimits). ur.io and the browser extension link this file and not the core, so the reading is
// written here too; TestAccountDeletionStorageReadsLimitsAsTheCore holds the two together.
//
// A Team sign-in deletes the person's own network, which it can't ask about, so it reads as not known.
//
// Nothing offers an export here: an exported copy opens only with the network's keys, which go with the account.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/urnetwork/connect"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	AccountDeletionStorageNone       = ""
	AccountDeletionStorageHosted     = "hosted"
	AccountDeletionStorageOwnDevices = "own_devices"
	AccountDeletionStorageEither     = "either"
)

// Where the network's own content is, as one check read it.
type accountDeletionStorage struct {
	// an AccountDeletionStorage* value
	id string
	// it was read: what is not known doesn't replace what was
	known bool
}

// Of the limits api answers for a network's plan (sidecar.QuotaLimits), what says where its store is.
type accountDeletionLimits struct {
	Tier            string           `json:"tier"`
	Limits          map[string]int64 `json:"limits"`
	StoredByteCount int64            `json:"stored_byte_count"`
	// nil from an api before the field
	StorageHosted *bool `json:"storage_hosted"`
}

// An AccountDeletionStorage* value: hosted, or the network's own devices, or none where the limits don't say.
func (self *accountDeletionLimits) storageId() string {
	hosted := true
	switch {
	case self == nil:
		return AccountDeletionStorageNone
	case self.StorageHosted != nil:
		hosted = *self.StorageHosted
	case self.Tier == "free":
		hosted = false
	case self.Tier == "pro":
		// a compute plan has hosted storage too, and its limit says so
		storage, ok := self.Limits["storage"]
		hosted = !ok || storage != 0
	case self.Tier != "team":
		return AccountDeletionStorageNone
	}
	if hosted {
		return AccountDeletionStorageHosted
	}
	return AccountDeletionStorageOwnDevices
}

var accountDeletionStorageUnknown = accountDeletionStorage{id: AccountDeletionStorageEither}

// Asks once more where the first answer didn't come: the deletion needs the server too.
func (self *AccountDeletionViewController) checkStorage() accountDeletionStorage {
	target, ok := self.personalTarget()
	if !ok {
		return accountDeletionStorageUnknown
	}
	for range 2 {
		if storage, err := self.readStorage(target); err == nil {
			return storage
		}
	}
	return accountDeletionStorageUnknown
}

func (self *AccountDeletionViewController) readStorage(target networkRenewalTarget) (accountDeletionStorage, error) {
	ctx, cancel := self.requestContext(self.settings.StorageTimeout)
	defer cancel()

	service, err := self.api.sidecarAvailabilityFor(ctx, target)
	var status *connect.HttpStatusError
	switch {
	case errors.As(err, &status) && status.StatusCode == http.StatusNotFound:
		// a server from before the sidecar
		return accountDeletionStorage{known: true}, nil
	case err != nil:
		return accountDeletionStorageUnknown, err
	}

	limits, storedByteCount, err := self.networkStorage(ctx, target)
	storageId := limits.storageId()
	switch {
	case !service.Available && (err != nil || storedByteCount == 0):
		return accountDeletionStorage{known: true}, nil
	case err != nil:
		return accountDeletionStorageUnknown, err
	case storageId == AccountDeletionStorageNone:
		// a plan this app doesn't know: asking again answers the same
		return accountDeletionStorageUnknown, nil
	case storageId == AccountDeletionStorageHosted:
		return accountDeletionStorage{id: AccountDeletionStorageHosted, known: true}, nil
	case 0 < storedByteCount:
		return accountDeletionStorage{id: AccountDeletionStorageEither, known: true}, nil
	}
	return accountDeletionStorage{id: AccountDeletionStorageOwnDevices, known: true}, nil
}

// The limits of the network's plan, and how much of its content we store.
func (self *AccountDeletionViewController) networkStorage(ctx context.Context, target networkRenewalTarget) (*accountDeletionLimits, int64, error) {
	// one day of usage: the fewest the route answers with
	body, err := self.api.getHttpGetRawWithAdmission(self.api.admitDeletion(target), target.generation)(
		ctx, fmt.Sprintf("%s/network/usage?count=1", self.api.apiUrl), target.byJwt,
	)
	if err != nil {
		return nil, 0, err
	}
	usage := struct {
		Limits          *accountDeletionLimits `json:"limits"`
		StoredByteCount *int64                 `json:"stored_byte_count"`
	}{}
	if err := json.Unmarshal(body, &usage); err != nil {
		return nil, 0, err
	}
	if usage.Limits == nil || usage.StoredByteCount == nil {
		return nil, 0, errors.New("an answer without the network's storage")
	}
	return usage.Limits, max(*usage.StoredByteCount, usage.Limits.StoredByteCount), nil
}
