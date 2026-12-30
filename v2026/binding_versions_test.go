package sdk

// binding_versions_test.go -- each value the apps keep that holds a list
// carries a version a change of the list alone moves, so the binding's equals
// tells the change apart (snapshot_versions.go). Each of these failed before
// the version: the two values were equal through bindingEqual.

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Each window the api answers carries its version: a change of its counts
// alone, the rest of the window the same, is a new window through the binding.
func TestReliabilityWindowVersionFollowsTheCounts(t *testing.T) {
	var answers atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		count := answers.Add(1)
		_, _ = w.Write([]byte(`{"reliability_window":{"mean_reliability_weight":0.5,"bucket_duration_seconds":60,` +
			`"client_counts":[` + string(rune('0'+count)) + `]}}`))
	})
	_, api := newTestApi(t, handler)
	window := func() *ReliabilityWindow {
		results := make(chan *GetNetworkReliabilityResult, 1)
		errs := make(chan error, 1)
		api.GetNetworkReliability(connect.NewApiCallback[*GetNetworkReliabilityResult](func(result *GetNetworkReliabilityResult, err error) {
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}))
		select {
		case result := <-results:
			if result.ReliabilityWindow == nil {
				t.Fatal("no window")
			}
			return result.ReliabilityWindow
		case err := <-errs:
			t.Fatal(err)
		case <-time.After(15 * time.Second):
			t.Fatal(errors.New("the window did not come"))
		}
		return nil
	}
	if bindingEqual(t, window(), window()) {
		t.Fatal("a change of the counts alone is the window before through the binding")
	}
}

// A change of the excused buckets alone, the rest of the window the same, is
// a new window through the binding: an app that kept the window before would
// draw a gap the server no longer reports, or miss one it does.
func TestReliabilityWindowVersionFollowsTheExcusedBuckets(t *testing.T) {
	var answers atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		excused := "false"
		if answers.Add(1) == 2 {
			excused = "true"
		}
		_, _ = w.Write([]byte(`{"reliability_window":{"mean_reliability_weight":0.5,"bucket_duration_seconds":60,` +
			`"reliability_weights":[0.5,0.5],"excused":[false,` + excused + `]}}`))
	})
	_, api := newTestApi(t, handler)
	window := func() *ReliabilityWindow {
		results := make(chan *GetNetworkReliabilityResult, 1)
		errs := make(chan error, 1)
		api.GetNetworkReliability(connect.NewApiCallback[*GetNetworkReliabilityResult](func(result *GetNetworkReliabilityResult, err error) {
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}))
		select {
		case result := <-results:
			if result.ReliabilityWindow == nil {
				t.Fatal("no window")
			}
			return result.ReliabilityWindow
		case err := <-errs:
			t.Fatal(err)
		case <-time.After(15 * time.Second):
			t.Fatal(errors.New("the window did not come"))
		}
		return nil
	}
	first := window()
	second := window()
	if second.Excused == nil || !second.Excused.Get(1) {
		t.Fatal("the window does not carry the excused bucket the api answered")
	}
	if bindingEqual(t, first, second) {
		t.Fatal("a change of the excused buckets alone is the window before through the binding")
	}
}
