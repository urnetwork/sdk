//go:build !sidecar_http && (sidecar_page || !js)

package sidecarworker

import (
	"github.com/urnetwork/sidecar"
)

// candidate as the person is asked about it, on a browser to which a yes opens opens.
func NewStoreJoinView(candidate *sidecar.StorageJoinCandidate, opens string) *StoreJoinView {
	return &StoreJoinView{Number: candidate.SafetyNumber, HolderId: candidate.HolderId.String(), Hosted: candidate.Hosted, Opens: opens}
}
