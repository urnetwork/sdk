//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_other_holder.go -- the question about a device that URnetwork's servers have as the one with the network's
// storage, and that this device never heard of (sidecar's storage_holder_other.go; owner decision 1661). It comes after the
// person's first yes, on three pages: a full copy that was to take the lost device's place (SidecarStorageCopiesSnapshot), a
// restore that was to end (SidecarStorageRestoreSnapshot), and a cloud computer that was to open the storage
// (SidecarStorageEnclaveSnapshot). Each shows OtherHolder while the question is open, in one and the same dialog:
//
//	title   "Do you still have {name}?" (storage_other_holder_title)
//	text    "URnetwork's servers know another device as the one with your network's storage: {name}, in your network since
//	        {date}. This device hasn't heard of it yet, so your storage probably moved there later."
//	        (storage_other_holder_body), and
//	        "If you still have it, use it instead: your storage is there, with everything newer. If it's lost, or you don't
//	        know it, you can sign it out for good and go on here. What was saved only there stays on it."
//	        (storage_other_holder_loss)
//	yes     ConfirmHolderLost(Key): "Sign it out and go on" (storage_other_holder_confirm), drawn as what can't be undone
//	no      CancelHolderLost: "I still have it" (storage_other_holder_keep), the default, which Escape and a tap outside take
//
// The yes signs that device out for good and sends what was refused again: the person says nothing twice.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The device that the question is about. Immutable.
type SidecarStorageOtherHolder struct {
	// ConfirmHolderLost names it: another device is another question
	Key string `json:"key"`
	// its own name, "" for none: "a device without a name ({short_id})" (storage_other_holder_unnamed)
	Name    string `json:"name"`
	ShortId string `json:"short_id"`
	// when it joined the network, 0 where nobody knows: then the text says nothing of it (storage_other_holder_body_undated)
	SinceMillis int64 `json:"since_millis"`
}

// How many characters of an id stand for a device without a name, as in ur and in ur.io's list of devices.
const sidecarStorageOtherHolderShortIdCount = 8

// The device that page asks about, the zero value for none.
func sidecarStorageOtherHolderOf(page *sidecar.StorageCopies) (holder SidecarStorageOtherHolder) {
	if page == nil || page.OtherHolderId == nil {
		return
	}
	key := page.OtherHolderId.String()
	return SidecarStorageOtherHolder{
		Key: key, Name: sidecarShownName(page.OtherHolderName), ShortId: key[:min(sidecarStorageOtherHolderShortIdCount, len(key))], SinceMillis: page.OtherHolderSinceMs,
	}
}

// For a snapshot: nil for the zero value and for the one that the person said no to.
func (self SidecarStorageOtherHolder) shown(kept string) *SidecarStorageOtherHolder {
	if self.Key == "" || self.Key == kept {
		return nil
	}
	return &self
}

// Where a page reads the device and says the word. Safe for concurrent use.
type sidecarStorageOtherHolderSource interface {
	// the zero value for none
	otherHolder(ctx context.Context) (SidecarStorageOtherHolder, error)
	// signs the device of key out for good
	holderLost(ctx context.Context, key string) error
}
