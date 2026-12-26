//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_send_choice_page.go -- where ur.io's page keeps the choice "Send when
// approved" (DESIGN-UI.md B2, B9 and B12): sealed under the network, whose removal
// from this browser takes it along.

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarPageMailDirectory        = "mail-screens"
	sidecarPageMailClass            = "record"
	sidecarPageSendWhenApprovedFile = "send-when-approved"
	// a record's bound: 1 KiB, and it holds two ids
	sidecarPageSendWhenApprovedMaxByteCount = 1024
)

// The device whose person chose it. One set up again in this browser starts without.
type sidecarPageSendWhenApproved struct {
	NetworkId sidecar.Id `json:"network_id"`
	SidecarId sidecar.Id `json:"sidecar_id"`
}

// Whether the person of this device chose it. A record that can't be read is no
// choice; a store that fails is an error, and neither is a yes.
func (self *sidecarPageSendWhenApproved) isKept(store sidecar.SidecarStore) (bool, error) {
	input, err := store.Open(sidecarPageSendWhenApprovedFile)
	if errors.Is(err, sidecar.ErrSidecarStoreAbsent) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, sidecarPageSendWhenApprovedMaxByteCount))
	if err != nil {
		return false, err
	}
	kept := sidecarPageSendWhenApproved{}
	return json.Unmarshal(data, &kept) == nil && kept == *self, nil
}

func (self *sidecarPageSendWhenApproved) keep(store sidecar.SidecarStore, on bool) error {
	if !on {
		return store.Remove(sidecarPageSendWhenApprovedFile)
	}
	data, err := json.Marshal(self)
	if err != nil {
		return err
	}
	output, err := store.Create(sidecarPageSendWhenApprovedFile)
	if err != nil {
		return err
	}
	defer output.Close()
	if _, err := output.Write(data); err != nil {
		return err
	}
	return output.Commit()
}
