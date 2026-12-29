// The provider status binding and view controller against a fake api: the
// wire shape, polling, stop, listener updates and failed polls.
package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const providerStatusTestOwnClientId = "00000000-0000-0000-0000-0000000000a1"
const providerStatusTestOtherClientId = "00000000-0000-0000-0000-0000000000a2"

// The server's GET /network/provider-status answer for a network of two
// provider clients, the caller's own first, as the server marshals it.
func providerStatusTestJson(ownReason string, ownCount int) string {
	counts := make([]string, 60)
	for i := range counts {
		counts[i] = "0"
	}
	counts[59] = fmt.Sprint(ownCount)
	counts[10] = "4"
	return fmt.Sprintf(`{
		"providers": [
			{
				"client_id": %q,
				"reason": %q,
				"reason_text": "Building reliability.",
				"admission": {
					"connected": true,
					"location_valid": true,
					"provide_public": true,
					"reliability_ok": false,
					"speed_test_done": true,
					"egress": "pass",
					"egress_measured_at": "2026-10-04T11:00:00Z"
				},
				"ranking": [
					{"name": "reliability_1h", "has_value": true, "value": 0.99, "has_minimum": true, "minimum": 0.95, "has_maximum": false, "maximum": 0, "passes": true, "count": 0, "total": 0, "explanation": "How steadily this device stayed connected over the last hour: 0.99."},
					{"name": "reliability_12h", "has_value": true, "value": 0.31, "has_minimum": true, "minimum": 0.7, "has_maximum": false, "maximum": 0, "passes": false, "count": 0, "total": 0, "explanation": "How steadily this device stayed connected over the last 12 hours: 0.31."},
					{"name": "url_checks", "has_value": true, "value": 0.95, "has_minimum": true, "minimum": 0.8, "has_maximum": false, "maximum": 0, "passes": true, "count": 19, "total": 20, "explanation": "Test sites that loaded: 19 of 20."}
				],
				"country": {"country_code": "us", "country": "United States", "observed_country_code": "us", "explanation": "Clients who choose United States can be offered this device."},
				"evaluate_time": "2026-10-04T12:00:00Z",
				"appearances": {"start_minute": 29851140, "bucket_seconds": 60, "appearances_per_minute": [%s]}
			},
			{
				"client_id": %q,
				"reason": "not_connected",
				"reason_text": "This device isn't connected right now.",
				"admission": {"connected": false, "location_valid": false, "provide_public": true, "reliability_ok": true, "speed_test_done": false, "egress": "unprobed"},
				"ranking": [],
				"evaluate_time": "2026-10-04T12:00:00Z"
			}
		],
		"truncated": true
	}`, providerStatusTestOwnClientId, ownReason, strings.Join(counts, ","), providerStatusTestOtherClientId)
}

// The binding decodes the server's answer field for field: both providers,
// the gates, the ranking numbers, the country and the histogram.
func TestGetProviderStatusDecodeMatchesServer(t *testing.T) {
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/network/provider-status" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, providerStatusTestJson(ProviderStatusReasonReliabilityWarmingUp, 7))
	}))

	callback, c := connect.NewBlockingApiCallback[*GetProviderStatusResult](context.Background())
	api.GetProviderStatus(callback)
	r := awaitApiResult(t, c, "GetProviderStatus never returned")
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	result := r.Result
	if !result.Truncated || result.Providers == nil || result.Providers.Len() != 2 {
		t.Fatalf("result = %+v", result)
	}
	own := result.Providers.Get(0)
	if own.ClientId.String() != providerStatusTestOwnClientId || own.Reason != ProviderStatusReasonReliabilityWarmingUp || own.ReasonText != "Building reliability." {
		t.Fatalf("own = %+v", own)
	}
	if own.Admission == nil || !own.Admission.Connected || own.Admission.ReliabilityOk || own.Admission.Egress != ProviderEgressPass ||
		own.Admission.EgressMeasuredAt == nil || own.Admission.EgressMeasuredAt.UnixMilli() != time.Date(2026, 10, 4, 11, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("admission = %+v", own.Admission)
	}
	if own.Ranking == nil || own.Ranking.Len() != 3 {
		t.Fatalf("ranking = %+v", own.Ranking)
	}
	urlChecks := own.Ranking.Get(2)
	if urlChecks.Name != ProviderStatusNumberUrlChecks || urlChecks.Count != 19 || urlChecks.Total != 20 || !urlChecks.HasMinimum || urlChecks.Minimum != 0.8 || !urlChecks.Passes {
		t.Fatalf("url_checks = %+v", urlChecks)
	}
	if halfDay := own.Ranking.Get(1); halfDay.Passes || halfDay.Value != 0.31 || halfDay.Explanation == "" {
		t.Fatalf("reliability_12h = %+v", halfDay)
	}
	if own.Country == nil || own.Country.Country != "United States" || own.Country.ObservedCountryCode != "us" {
		t.Fatalf("country = %+v", own.Country)
	}
	if own.EvaluateTime == nil || own.Appearances == nil || own.Appearances.StartMinute != 29851140 || own.Appearances.BucketSeconds != 60 {
		t.Fatalf("appearances = %+v", own.Appearances)
	}
	counts := own.Appearances.AppearancesPerMinute
	if counts == nil || counts.Len() != 60 || counts.Get(59) != 7 || counts.Get(10) != 4 || counts.Get(0) != 0 {
		t.Fatalf("counts = %+v", counts)
	}
	other := result.Providers.Get(1)
	if other.Appearances != nil || other.Country != nil || other.Ranking.Len() != 0 || other.Admission.Egress != ProviderEgressUnprobed {
		t.Fatalf("other = %+v", other)
	}
}

// A fake api: each poll is recorded and answered when the test says.
type providerStatusTestFetches struct {
	stateLock sync.Mutex
	callbacks []GetProviderStatusCallback
}

// Records a poll; the test answers it through callback(i).
func (self *providerStatusTestFetches) fetch(callback GetProviderStatusCallback) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.callbacks = append(self.callbacks, callback)
}

// How many polls were made.
func (self *providerStatusTestFetches) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.callbacks)
}

// The callback of the i-th poll, from 0.
func (self *providerStatusTestFetches) callback(i int) GetProviderStatusCallback {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.callbacks[i]
}

// Counts the controller's change notifications.
type providerStatusTestListener struct {
	changes atomic.Int32
}

// Counts one notification.
func (self *providerStatusTestListener) ProviderStatusChanged() {
	self.changes.Add(1)
}

// The decoded answer of providerStatusTestJson.
func newProviderStatusTestResult(t *testing.T, ownReason string, ownCount int) *GetProviderStatusResult {
	t.Helper()
	result := &GetProviderStatusResult{}
	if err := json.Unmarshal([]byte(providerStatusTestJson(ownReason, ownCount)), result); err != nil {
		t.Fatal(err)
	}
	return result
}

// One wait the run loop armed for its next poll: the delay it asked for, and
// the channel that fires it.
type providerStatusTestWait struct {
	delay time.Duration
	fire  chan time.Time
}
