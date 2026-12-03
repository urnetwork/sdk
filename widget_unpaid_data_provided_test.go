// The home screen widgets' unpaid data provided line
// (widget_unpaid_data_provided.go): an answer whose newest settled epoch left
// data unpaid carries the line with the network's figure, and an answer with
// nothing unpaid to tell about carries none.
package sdk

import (
	"encoding/json"
	"testing"
)

// The server's answer for a network one of whose devices had no payout wallet
// in the newest settled epoch carries the epoch and the network's unpaid data
// exactly, past 2^53, from the wire form.
func TestWidgetUnpaidDataProvidedCarriesTheNetworkUnpaidData(t *testing.T) {
	result := &GetProviderStatusResult{}
	if err := json.Unmarshal([]byte(providerStatusProvidedTestJson()), result); err != nil {
		t.Fatal(err)
	}
	unpaid := WidgetUnpaidDataProvidedForProviderStatus(result)
	want := WidgetUnpaidDataProvided{Epoch: 9, UnpaidByteCount: 9007199254740993}
	if unpaid == nil || *unpaid != want {
		t.Fatalf("unpaid = %+v, want %+v", unpaid, want)
	}
}

// A network with more devices than the totals read still shows what was read.
func TestWidgetUnpaidDataProvidedFromTruncatedTotals(t *testing.T) {
	result := &GetProviderStatusResult{
		Providers: NewProviderStatusList(),
		Provided: &ProviderStatusNetworkProvided{
			Epoch:           12,
			UsageByteCount:  4096,
			UnpaidByteCount: 1024,
			Truncated:       true,
		},
	}
	unpaid := WidgetUnpaidDataProvidedForProviderStatus(result)
	want := WidgetUnpaidDataProvided{Epoch: 12, UnpaidByteCount: 1024}
	if unpaid == nil || *unpaid != want {
		t.Fatalf("unpaid = %+v, want %+v", unpaid, want)
	}
}

// No line without an answer, from a server that predates the figures, before
// the server has read a settled epoch, and while nothing in the epoch went
// unpaid: every device had a payout wallet, or the network provided nothing.
func TestWidgetUnpaidDataProvidedWithNothingUnpaid(t *testing.T) {
	cases := []struct {
		name   string
		result *GetProviderStatusResult
	}{
		{name: "no answer", result: nil},
		{name: "no figures", result: &GetProviderStatusResult{Providers: NewProviderStatusList()}},
		{name: "no settled epoch", result: &GetProviderStatusResult{
			Provided: &ProviderStatusNetworkProvided{Epoch: 0, UsageByteCount: 2048, UnpaidByteCount: 1024},
		}},
		{name: "every device paid", result: &GetProviderStatusResult{
			Provided: &ProviderStatusNetworkProvided{Epoch: 9, UsageByteCount: 2048, UnpaidByteCount: 0},
		}},
		{name: "nothing provided", result: &GetProviderStatusResult{
			Provided: &ProviderStatusNetworkProvided{Epoch: 9},
		}},
		{name: "a negative figure", result: &GetProviderStatusResult{
			Provided: &ProviderStatusNetworkProvided{Epoch: 9, UnpaidByteCount: -1},
		}},
	}
	for _, c := range cases {
		if unpaid := WidgetUnpaidDataProvidedForProviderStatus(c.result); unpaid != nil {
			t.Errorf("%s: unpaid = %+v, want no line", c.name, unpaid)
		}
	}
}
