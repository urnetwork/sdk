//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

func testDisclosureView(id string, version uint32) *sidecar.ComputeDisclosureView {
	return &sidecar.ComputeDisclosureView{Id: id, Version: version, Revision: 1, Locale: "en", Asks: true, AsksText: "asks before use", Summary: "what it sees"}
}

func testDisclosureReadOf(t *testing.T, groupId string, names map[sidecar.Id]string, views ...*sidecar.ComputeDisclosureView) (*sidecarDisclosureRead, error) {
	t.Helper()
	listJson, err := json.Marshal(&sidecar.ComputeDisclosureList{PolicyVersion: 9, Locale: "en", Disclosures: views})
	connect.AssertEqual(t, err, nil)
	return sidecarDisclosureReadOf(string(listJson), groupId, names, nil)
}

func TestSidecarDisclosureStandings(t *testing.T) {
	person := func(change func(view *sidecar.ComputeDisclosureView)) string {
		view := testDisclosureView("inference:ap", 3)
		view.Scope = sidecar.ComputeDisclosureScopePerson
		change(view)
		read, err := testDisclosureReadOf(t, SidecarDisclosureGroupPerson, nil, view)
		connect.AssertEqual(t, err, nil)
		return fmt.Sprint(read.items[0].standingId, " ", read.items[0].canAcknowledge)
	}
	connect.AssertEqual(t, person(func(view *sidecar.ComputeDisclosureView) {}), "needed true")
	connect.AssertEqual(t, person(func(view *sidecar.ComputeDisclosureView) { view.Acknowledged = 3 }), "acknowledged false")
	connect.AssertEqual(t, person(func(view *sidecar.ComputeDisclosureView) { view.Acknowledged, view.Covered = 2, true }), "earlier true")
	connect.AssertEqual(t, person(func(view *sidecar.ComputeDisclosureView) { view.Acknowledged = 2 }), "needed true")
	connect.AssertEqual(t, person(func(view *sidecar.ComputeDisclosureView) { view.Asks = false }), "asks_nothing false")
	// one that could not be read is not one that is missing
	connect.AssertEqual(t, person(func(view *sidecar.ComputeDisclosureView) { view.Scope = "" }), "unknown false")

	deviceId := sidecar.NewId()
	network := func(entry *sidecar.ComputeNetworkDisclosure) *sidecarDisclosureItem {
		view := testDisclosureView("inference:ap", 3)
		view.Network = entry
		read, err := testDisclosureReadOf(t, SidecarDisclosureGroupNetwork, map[sidecar.Id]string{deviceId: "Desk"}, view)
		connect.AssertEqual(t, err, nil)
		return read.items[0]
	}
	connect.AssertEqual(t, network(nil).standingId, SidecarDisclosureNeeded)
	connect.AssertEqual(t, network(&sidecar.ComputeNetworkDisclosure{Version: 3, Refusal: "signer"}).standingId, SidecarDisclosureNeeded)
	connect.AssertEqual(t, network(&sidecar.ComputeNetworkDisclosure{Version: 2, Taken: true, Stands: true, InGrace: true}).standingId, SidecarDisclosureEarlier)
	item := network(&sidecar.ComputeNetworkDisclosure{Version: 3, Taken: true, Stands: true, SidecarId: deviceId, SignedAtMs: 7})
	connect.AssertEqual(t, item.standingId, SidecarDisclosureAcknowledged)
	connect.AssertEqual(t, item.ackDeviceName, "Desk")
	connect.AssertEqual(t, item.ackAtMillis, int64(7))
}

// A list with a text the person could not have read whole shows nothing.
func TestSidecarDisclosureReadRefusesWhatDoesNotHoldTogether(t *testing.T) {
	good := testDisclosureView("inference:ap", 3)
	for name, change := range map[string]func(view *sidecar.ComputeDisclosureView){
		"no id":      func(view *sidecar.ComputeDisclosureView) { view.Id = "" },
		"twice":      func(view *sidecar.ComputeDisclosureView) { view.Id = good.Id },
		"no version": func(view *sidecar.ComputeDisclosureView) { view.Version = 0 },
		"no words":   func(view *sidecar.ComputeDisclosureView) { view.Summary = "" },
		"no locale":  func(view *sidecar.ComputeDisclosureView) { view.Locale = "" },
	} {
		view := testDisclosureView("search:web", 1)
		change(view)
		if _, err := testDisclosureReadOf(t, SidecarDisclosureGroupPerson, nil, good, view); err == nil {
			t.Errorf("%s: it was shown", name)
		}
	}
	for _, listJson := range []string{"", "[]", `{"policy_version":0,"disclosures":[]}`, `{"policy_version":1,"unavailable":"other"}`} {
		if _, err := sidecarDisclosureReadOf(listJson, SidecarDisclosureGroupPerson, nil, nil); err == nil {
			t.Errorf("%q was shown", listJson)
		}
	}
}

// Only what is refused before anything is signed is said to be refused.
func TestSidecarDisclosureAckErrors(t *testing.T) {
	for _, test := range []struct {
		err      error
		noticeId string
	}{
		{fmt.Errorf("%w: a newer one", sidecar.ErrDisclosureChanged), SidecarDisclosuresNoticeChanged},
		{sidecar.ErrDisclosureAckRefused, SidecarDisclosuresNoticeRefused},
		{sidecar.ErrNetworkDisclosureRefused, SidecarDisclosuresNoticeRefused},
		{sidecar.ErrNetworkDisclosureUncovered, SidecarDisclosuresNoticeRefused},
		{sidecar.ErrNetworkDisclosureRowsChanged, SidecarDisclosuresNoticeRefused},
		{sidecar.ErrNetworkDisclosureUnconfirmed, SidecarDisclosuresNoticeCheck},
		{errSidecarDisclosureSignInChanged, SidecarDisclosuresNoticeCheck},
		{errors.New("the connection went"), SidecarDisclosuresNoticeCheck},
	} {
		connect.AssertEqual(t, sidecarDisclosuresNoticeOf(sidecarDisclosureAckError(test.err)), test.noticeId)
	}
	connect.AssertEqual(t, sidecarDisclosureAckError(nil), nil)
}

// A disclosure that another device takes offers nothing here, and says so only where it still waits.
func TestSidecarDisclosuresPageLeavesSomeToAnotherDevice(t *testing.T) {
	views := []*sidecar.ComputeDisclosureView{testDisclosureView("approvals:auto", 1), testDisclosureView("inference:ap", 3), testDisclosureView("enclave:gcp", 1)}
	for _, view := range views {
		view.Scope = sidecar.ComputeDisclosureScopePerson
	}
	views[2].Acknowledged = 1
	read, err := testDisclosureReadOf(t, SidecarDisclosureGroupPerson, nil, views...)
	connect.AssertEqual(t, err, nil)
	read.acknowledgeElsewhere(func(id string) bool { return id == "inference:ap" })
	offers := map[string]string{}
	for _, item := range read.items {
		offers[item.text.Id] = fmt.Sprint(item.canAcknowledge, " ", item.ackElsewhere)
	}
	connect.AssertEqual(t, offers, map[string]string{"approvals:auto": "false true", "inference:ap": "true false", "enclave:gcp": "false false"})
}
