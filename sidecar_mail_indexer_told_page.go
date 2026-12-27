//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_indexer_told_page.go -- where ur.io's page keeps that the person was
// told of the cloud computer that receives the network's mail: beside its choice
// "Send when approved" (sidecar_mail_send_choice_page.go), sealed under the network.

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarPageIndexerToldFile = "mail-indexer-told"
	// a record's bound: 1 KiB, and it holds four ids
	sidecarPageIndexerToldMaxByteCount = 1024
)

// What this browser's device was told. One set up again starts without.
type sidecarPageIndexerTold struct {
	NetworkId sidecar.Id `json:"network_id"`
	SidecarId sidecar.Id `json:"sidecar_id"`
	Key       string     `json:"key"`
}

// The notice this device was told last, "" for none or a record that can't be read.
func (self sidecarPageIndexerTold) read(store sidecar.SidecarStore) (string, error) {
	input, err := store.Open(sidecarPageIndexerToldFile)
	if errors.Is(err, sidecar.ErrSidecarStoreAbsent) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, sidecarPageIndexerToldMaxByteCount))
	if err != nil {
		return "", err
	}
	kept := sidecarPageIndexerTold{}
	if json.Unmarshal(data, &kept) != nil || kept.NetworkId != self.NetworkId || kept.SidecarId != self.SidecarId {
		return "", nil
	}
	return kept.Key, nil
}

func (self sidecarPageIndexerTold) keep(store sidecar.SidecarStore) error {
	data, err := json.Marshal(&self)
	if err != nil {
		return err
	}
	output, err := store.Create(sidecarPageIndexerToldFile)
	if err != nil {
		return err
	}
	defer output.Close()
	if _, err := output.Write(data); err != nil {
		return err
	}
	return output.Commit()
}
