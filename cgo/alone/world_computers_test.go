//go:build sidecar_alone

package alone

// world_computers_test.go -- the seller of cloud computers in the server of the journeys (server
// sidecare2e/alone_world_computers_test.go): what becomes of the ones that a network asks for, and what it was asked.

import (
	"net/url"
	"testing"
	"time"
)

// What becomes of a computer that was asked for.
const (
	computerNever    = "never"    // it is always about to start
	computerStranger = "stranger" // it starts, and isn't the one it says it is
	computerGone     = "gone"     // the seller takes it away while it starts
	computerNoRoom   = "no_room"  // the seller has none left
)

// The seller and the machine that the journeys rent, and what the seller itself takes for an hour of it.
const (
	computerSeller          = "cathedral"
	computerShape           = "cpu-1"
	computerSellersHourUsd  = usd * 5 / 1000
	computerSellersTemplate = "sealed-1x2"
)

// How long a computer may take to start before it is given up: a quarter of an hour by the design, and the housekeeping after it.
const computerStartWait = 20 * time.Minute

// A computer as the seller has it.
type soldComputer struct {
	Id       string   `json:"id"`
	Template string   `json:"template"`
	State    string   `json:"state"`
	Given    []string `json:"given"`
	Deleted  bool     `json:"deleted"`
	Error    string   `json:"error"`
}

func (self *World) computersDo(t *testing.T, networkId string, does string) {
	t.Helper()
	self.ask(t, "/computers/next", url.Values{"network_id": {networkId}, "does": {does}})
}

// Every computer that the seller was asked for in the network's name.
func (self *World) computers(t *testing.T, networkId string) (sold []soldComputer) {
	t.Helper()
	self.tell(t, "/computers/asked", url.Values{"network_id": {networkId}}, &sold)
	return sold
}
