//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// T67 starts with exactly the text the device's answer named. An acknowledgment
// that could not be read is not a text that changed, or no start would ever get
// past it.
func TestSidecarComputeDisclosureRow(t *testing.T) {
	row := func(change func(view *sidecar.ComputeDisclosureView)) *sidecar.ComputeDisclosureView {
		view := &sidecar.ComputeDisclosureView{
			Id: "enclave:tee-a", Version: 2, Revision: 1, Locale: "en", Asks: true, AsksText: "asks before creating one there",
			Summary: "What the seller of the machine can see.", Scope: sidecar.ComputeDisclosureScopePerson, Acknowledged: 1,
		}
		if change != nil {
			change(view)
		}
		return view
	}
	other := row(func(view *sidecar.ComputeDisclosureView) { view.Id = "enclave:tee-b" })
	list := func(rows ...*sidecar.ComputeDisclosureView) *sidecar.ComputeDisclosureList {
		return &sidecar.ComputeDisclosureList{PolicyVersion: 3, Disclosures: rows}
	}
	for _, test := range []struct {
		name  string
		list  *sidecar.ComputeDisclosureList
		found bool
	}{
		{name: "an earlier version is acknowledged", list: list(other, nil, row(nil)), found: true},
		{name: "no version is acknowledged", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Acknowledged = 0 })), found: true},
		{name: "the acknowledgments were not read", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Scope, view.Acknowledged = "", 0 })), found: true},
		{name: "this version is acknowledged", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Acknowledged = 2 }))},
		{name: "the network's acknowledgment", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Scope = "network" }))},
		{name: "another version", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Version = 3 }))},
		{name: "a text that asks nothing", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Asks = false }))},
		{name: "a text without a summary", list: list(row(func(view *sidecar.ComputeDisclosureView) { view.Summary = "" }))},
		{name: "two texts of one id", list: list(row(nil), row(nil))},
		{name: "no text of the id", list: list(other)},
		{name: "no policy", list: &sidecar.ComputeDisclosureList{Disclosures: []*sidecar.ComputeDisclosureView{row(nil)}}},
		{name: "a policy that can't be used", list: &sidecar.ComputeDisclosureList{PolicyVersion: 3, Unavailable: "policy_unavailable", Disclosures: []*sidecar.ComputeDisclosureView{row(nil)}}},
	} {
		data, err := json.Marshal(test.list)
		connect.AssertEqual(t, err, nil)
		found, err := sidecarComputeDisclosureRow(string(data), "enclave:tee-a", 2)
		if test.found {
			if err != nil || found == nil || found.Version != 2 {
				t.Errorf("%s: the text was refused: %v", test.name, err)
			}
		} else if found != nil || !errors.Is(err, sidecar.ErrDisclosureChanged) {
			t.Errorf("%s: the start went on with it: %v", test.name, err)
		}
	}
	_, err := sidecarComputeDisclosureRow("not json", "enclave:tee-a", 2)
	connect.AssertNotEqual(t, err, nil)
	connect.AssertEqual(t, errors.Is(err, sidecar.ErrDisclosureChanged), false)
}
