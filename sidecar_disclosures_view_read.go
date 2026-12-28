//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_disclosures_view_read.go -- what the core's list says to Disclosures, on an app's device and on ur.io's page:
// where each acknowledgment stands, and what an acknowledgment that failed means.

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// What the core or the daemon said of the disclosures does not hold together,
// so none is shown.
var errSidecarDisclosures = errors.New("the disclosures are incomplete")

// The Sidecar's word that its disclosures changed.
type sidecarDisclosuresHears func()

func (self sidecarDisclosuresHears) DisclosuresChanged() {
	self()
}

// A review's list as its group shows it. One with a text the person could not
// have read whole is a failed read: nothing of it may be acknowledged.
func sidecarDisclosureReadOf(listJson string, groupId string, names map[sidecar.Id]string, proof any) (*sidecarDisclosureRead, error) {
	list := &sidecar.ComputeDisclosureList{}
	if err := json.Unmarshal([]byte(listJson), list); err != nil {
		return nil, errSidecarDisclosures
	}
	switch {
	case list.Unavailable == sidecar.ComputeDisclosureCodePolicyUnavailable:
		return nil, sidecar.ErrComputeDisclosurePolicyUnavailable
	case list.Unavailable != "" || list.PolicyVersion == 0:
		return nil, errSidecarDisclosures
	}
	read := &sidecarDisclosureRead{proof: proof}
	ids := map[string]bool{}
	for _, view := range list.Disclosures {
		if view == nil || view.Id == "" || ids[view.Id] || view.Version == 0 || view.Locale == "" || view.Summary == "" || view.AsksText == "" {
			return nil, errSidecarDisclosures
		}
		ids[view.Id] = true
		item := &sidecarDisclosureItem{groupId: groupId, text: sidecarDisclosureTextOf(view)}
		if groupId == SidecarDisclosureGroupPerson {
			item.standingId = sidecarPersonDisclosureStanding(view)
		} else {
			item.standingId = sidecarNetworkDisclosureStanding(view)
			item.text.Acknowledged = item.standingId == SidecarDisclosureAcknowledged
			item.text.Covered = item.standingId != SidecarDisclosureNeeded
			// the mark is the person's, on their own
			item.text.Changed = false
			if network := view.Network; network != nil && network.Taken {
				item.ackAtMillis = network.SignedAtMs
				item.ackDeviceName = names[network.SidecarId]
			}
		}
		item.canAcknowledge = item.standingId == SidecarDisclosureEarlier || item.standingId == SidecarDisclosureNeeded
		read.items = append(read.items, item)
	}
	return read, nil
}

// Where the person's own acknowledgment stands. One the core could not read is
// not one that is missing.
func sidecarPersonDisclosureStanding(view *sidecar.ComputeDisclosureView) string {
	switch {
	case !view.Asks:
		return SidecarDisclosureAsksNothing
	case view.Scope != sidecar.ComputeDisclosureScopePerson:
		return SidecarDisclosureUnknown
	case view.Version <= view.Acknowledged:
		return SidecarDisclosureAcknowledged
	case view.Covered && view.Acknowledged != 0:
		return SidecarDisclosureEarlier
	}
	return SidecarDisclosureNeeded
}

// Where the network's acknowledgment stands.
func sidecarNetworkDisclosureStanding(view *sidecar.ComputeDisclosureView) string {
	network := view.Network
	switch {
	case !view.Asks:
		return SidecarDisclosureAsksNothing
	case network == nil || !network.Taken || !network.Stands:
		return SidecarDisclosureNeeded
	case view.Version <= network.Version:
		return SidecarDisclosureAcknowledged
	}
	return SidecarDisclosureEarlier
}

// An acknowledgment's error as the page tells it apart: only what the core
// refuses before anything is signed is refused. After any other it may be saved.
func sidecarDisclosureAckError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrDisclosureChanged):
		return &sidecarReadError{id: sidecarDisclosureChangedId}
	case errors.Is(err, sidecar.ErrDisclosureAckRefused), errors.Is(err, sidecar.ErrNetworkDisclosureRefused),
		errors.Is(err, sidecar.ErrNetworkDisclosureUncovered), errors.Is(err, sidecar.ErrNetworkDisclosureRowsChanged):
		return &sidecarReadError{id: SidecarDisclosuresNoticeRefused}
	}
	return err
}
