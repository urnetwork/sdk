//go:build sidecar_http || sidecar_page || !js

// The person's word on a store that another device of their network holds (sidecar D-SOCK-18), for a member's browser that
// joins it and for a quick burner whose mailbox is there: store_join with safety_number alone reads that store, and with
// decision same or different takes the word. It is a yes, so both are the key origin's document's alone, which shows this
// view in its own sheet (owner decision 1441): the frame refuses a page's, and the JavaScript Worker one that isn't the
// document's (worker.js's documentOperations). A page is told of each store by its number and nothing else (AdmissionStore).

package sidecarworker

import (
	"github.com/urnetwork/sidecar"
)

// The operation, as requests name it.
const OperationStoreJoin = "store_join"

// The person's words on a store's number, as a store_join request's decision names them. Format values.
const (
	StoreJoinSame      = "same"
	StoreJoinDifferent = "different"
)

// What a yes opens to the browser that asks, once the store's device admitted it. Format values: the sheet has a sentence
// for each.
const (
	// The network's storage, as a device of the member's.
	StoreJoinOpensNetwork = "network"
	// The one mailbox that is shared with a quick burner.
	StoreJoinOpensMailbox = "mailbox"
)

// The store a person is asked about.
type StoreJoinView struct {
	Number string `json:"number"`
	// The device that holds it, or that founded the log of hosted storage.
	HolderId string `json:"holder_id"`
	// The network's hosted storage.
	Hosted bool   `json:"hosted,omitempty"`
	Opens  string `json:"opens"`
}

// candidate as the person is asked about it, on a browser to which a yes opens opens.
func NewStoreJoinView(candidate *sidecar.StorageJoinCandidate, opens string) *StoreJoinView {
	return &StoreJoinView{Number: candidate.SafetyNumber, HolderId: candidate.HolderId.String(), Hosted: candidate.Hosted, Opens: opens}
}
