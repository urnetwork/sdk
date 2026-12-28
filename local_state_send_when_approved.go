//go:build !ios_extension && !js

package sdk

// local_state_send_when_approved.go -- the person's choice "Send when approved"
// (DESIGN-UI.md B2, B9 and B12; QD-2011; owner, 2026-12-22): this device sends a
// message, or makes an address, the moment they approve it. It is off until they
// choose it on this device, as on every install from before there was one.
//
// The record names the member who chose, so it is nobody else's where another
// signs in without a sign-out, and a sign-out removes it with the account's
// other settings.

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const sendWhenApprovedFileName = ".send_when_approved"

type sendWhenApprovedState struct {
	NetworkId string `json:"network_id"`
	MemberId  string `json:"member_id"`
}

// Whether this member chose it here. False where the record cannot be read.
func (self *LocalState) getSendWhenApproved(networkId string, memberId string) bool {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, sendWhenApprovedFileName))
	if err != nil {
		return false
	}
	var state sendWhenApprovedState
	return json.Unmarshal(data, &state) == nil && networkId != "" && memberId != "" &&
		state == sendWhenApprovedState{NetworkId: networkId, MemberId: memberId}
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) setSendWhenApproved(networkId string, memberId string, on bool) error {
	var data []byte
	if on {
		var err error
		if data, err = json.Marshal(&sendWhenApprovedState{NetworkId: networkId, MemberId: memberId}); err != nil {
			return err
		}
	}
	return self.writeSignedIn(func() error {
		// none removes the record
		return self.writePreferenceBytesWithLock(sendWhenApprovedFileName, data)
	})
}
