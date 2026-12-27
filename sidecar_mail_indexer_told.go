//go:build !ios_extension && !js

package sdk

// sidecar_mail_indexer_told.go -- that the person was told of the cloud computer that
// receives the network's mail (sidecar_mail_indexer_notice.go), as this device keeps
// it: which notice, for which member. A sign-out takes it away with the account's
// other settings.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
)

const indexerNoticeToldFileName = ".mail_indexer_told"

type indexerNoticeToldState struct {
	NetworkId string `json:"network_id"`
	MemberId  string `json:"member_id"`
	Key       string `json:"key"`
}

// The notice this member was told last here, "" for none.
func (self *LocalState) getIndexerNoticeTold(networkId string, memberId string) string {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, indexerNoticeToldFileName))
	if err != nil {
		return ""
	}
	var state indexerNoticeToldState
	if json.Unmarshal(data, &state) != nil || networkId == "" || memberId == "" || state.NetworkId != networkId || state.MemberId != memberId {
		return ""
	}
	return state.Key
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) setIndexerNoticeTold(networkId string, memberId string, key string) error {
	data, err := json.Marshal(&indexerNoticeToldState{NetworkId: networkId, MemberId: memberId, Key: key})
	if err != nil {
		return err
	}
	return self.writeSignedIn(func() error {
		return self.writePreferenceBytesWithLock(indexerNoticeToldFileName, data)
	})
}

func (self *sidecarMailOwnerSource) enclaves() *SidecarEnclaves {
	return self.owner.Enclaves()
}

func (self *sidecarMailOwnerSource) indexerNoticeTold(ctx context.Context) (string, error) {
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return "", errSidecarViewLeft
	}
	store, networkId, memberId := member.stored()
	if store == nil {
		return "", errSidecarViewLeft
	}
	return store.getIndexerNoticeTold(networkId, memberId), nil
}

// See sidecarIndexerNoticeSource.
func (self *sidecarMailOwnerSource) keepIndexerNoticeTold(ctx context.Context, key string) error {
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return errSidecarViewLeft
	}
	store, networkId, memberId := member.stored()
	if store == nil {
		return errSidecarViewLeft
	}
	return store.setIndexerNoticeTold(networkId, memberId, key)
}
