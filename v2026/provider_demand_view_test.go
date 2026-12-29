//go:build !ios_extension

package sdk

import (
	"errors"
	"testing"
)

// The demand area under the provider plots, one rule for every app (owner
// 2026-12-08: "Fix now, through the SDK"). With a poll that has no status for
// this device, Android and Linux said provider_status_unavailable while Apple
// hid the chart and Windows the row.

func TestProviderDemandViewFor(t *testing.T) {
	histogram := func(counts ...int64) *ProviderAppearanceHistogram {
		list := NewInt64List()
		list.addAll(counts...)
		return &ProviderAppearanceHistogram{AppearancesPerMinute: list}
	}
	cases := []struct {
		name        string
		loaded      bool
		fetchFailed bool
		status      *ProviderStatus
		expected    ProviderDemandView
	}{
		{name: "before a poll", expected: ProviderDemandView{Area: ProviderDemandAreaLoading}},
		{
			name:        "a first poll failed",
			fetchFailed: true,
			expected:    ProviderDemandView{Area: ProviderDemandAreaUnavailable, OffersRetry: true},
		},
		{
			// shown under the provider plots' gate, not hidden; asking again
			// changes nothing for minutes
			name:     "no status for this device",
			loaded:   true,
			expected: ProviderDemandView{Area: ProviderDemandAreaUnavailable},
		},
		{
			name:     "a status without a histogram",
			loaded:   true,
			status:   &ProviderStatus{},
			expected: ProviderDemandView{Area: ProviderDemandAreaUnavailable, ShowsWhy: true, OffersRetry: true},
		},
		{
			name:     "a histogram without counts",
			loaded:   true,
			status:   &ProviderStatus{Appearances: &ProviderAppearanceHistogram{}},
			expected: ProviderDemandView{Area: ProviderDemandAreaEmpty, ShowsWhy: true},
		},
		{
			name:     "every minute 0",
			loaded:   true,
			status:   &ProviderStatus{Appearances: histogram(0, 0, 0)},
			expected: ProviderDemandView{Area: ProviderDemandAreaEmpty, ShowsWhy: true},
		},
		{
			name:     "offered",
			loaded:   true,
			status:   &ProviderStatus{Appearances: histogram(0, 3, 0)},
			expected: ProviderDemandView{Area: ProviderDemandAreaBars, ShowsWhy: true},
		},
		{
			// a failed poll after a success keeps the last snapshot
			name:        "offered, then a failed poll",
			loaded:      true,
			fetchFailed: true,
			status:      &ProviderStatus{Appearances: histogram(1)},
			expected:    ProviderDemandView{Area: ProviderDemandAreaBars, ShowsWhy: true},
		},
	}
	for _, c := range cases {
		view := ProviderDemandViewFor(c.loaded, c.fetchFailed, c.status)
		if view == nil || *view != c.expected {
			t.Errorf("%s: %+v, want %+v", c.name, view, c.expected)
		}
	}
}

// The controller's own readings give the same view: loading, unavailable with
// a retry after a failed first poll, unavailable for a device with no status
// of its own, and the bars once this device has its status.
func TestProviderStatusViewControllerDemandView(t *testing.T) {
	vc, fetches, _, _ := newProviderStatusTestController(t)
	if view := vc.GetDemandView(); view.Area != ProviderDemandAreaLoading {
		t.Fatalf("before a poll: %+v", view)
	}
	vc.Start()
	vc.step()
	fetches.callback(0).Result(nil, errors.New("503"))
	if view := vc.GetDemandView(); view.Area != ProviderDemandAreaUnavailable || !view.OffersRetry || view.ShowsWhy {
		t.Fatalf("a failed first poll: %+v", view)
	}

	other, otherFetches, _, _ := newProviderStatusTestController(t)
	other.clientId = mustParseTestId(t, "00000000-0000-0000-0000-0000000000ff")
	other.Start()
	other.step()
	otherFetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 2), nil)
	if view := other.GetDemandView(); view.Area != ProviderDemandAreaUnavailable || view.OffersRetry || view.ShowsWhy {
		t.Fatalf("no status for this device: %+v, want unavailable without a retry", view)
	}

	own, ownFetches, _, _ := newProviderStatusTestController(t)
	own.Start()
	own.step()
	ownFetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 2), nil)
	if view := own.GetDemandView(); view.Area != ProviderDemandAreaBars || !view.ShowsWhy || view.OffersRetry {
		t.Fatalf("this device's status: %+v", view)
	}
}
