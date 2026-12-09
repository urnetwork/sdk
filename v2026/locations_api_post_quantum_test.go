//go:build !ios_extension

package sdk

// The location browse an app opens on its api, with no device in its own
// process: a desktop app with no session, or an apple app, whose device runs in
// its network extension (Api.OpenLocationsViewController). The app tells it the
// post-quantum setting of the profile it connects with, and it lists what a
// device's controller lists under the same profile.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

// An api whose provider location requests are recorded as the platform
// receives them, each answered with an empty list.
func testingLocationsRequestsApi(t *testing.T, api *Api) *testingLocationsRequests {
	t.Helper()
	requests := &testingLocationsRequests{request: make(chan struct{}, 1)}
	empty := []byte(`{"groups":[],"locations":[],"devices":[]}`)
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, _ string) ([]byte, error) {
		requests.record("GET " + filepath.Base(requestUrl))
		return empty, nil
	})
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, _ string) ([]byte, error) {
		fields := map[string]any{}
		if err := json.Unmarshal(body, &fields); err != nil {
			return nil, err
		}
		requireModernProvider, _ := fields["require_modern_provider"].(bool)
		query, _ := fields["query"].(string)
		if requireModernProvider {
			requests.record("POST " + filepath.Base(requestUrl) + " post-quantum " + query)
		} else {
			requests.record("POST " + filepath.Base(requestUrl) + " " + query)
		}
		return empty, nil
	})
	return requests
}

// With post-quantum on, the default, the controller an app opens on its api
// lists only the locations with post-quantum supply, the initial browse and a
// search alike. Turning post-quantum off asks again with the latest filter, for
// every location, and turning it on asks again for the post-quantum list.
// Before, an app without a device had no controller it could open (the
// api-only constructor takes a context, which neither gomobile nor cgo binds):
// apple fetched the list itself and the desktop apps ported the fetch, none of
// them with the filter, so they listed every location, the ones a post-quantum
// device can never connect to included.
func TestApiLocationsViewControllerListsPostQuantumLocations(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	api := newApi(t.Context(), nil, "https://picker.invalid")
	t.Cleanup(api.Close)
	requests := testingLocationsRequestsApi(t, api)
	want := func(description string) {
		t.Helper()
		if got := requests.next(t, ctx); got != description {
			t.Fatalf("the controller asked %q, want %q", got, description)
		}
	}

	vc := api.OpenLocationsViewController()
	defer vc.Close()
	vc.Start()
	want("POST find-provider-locations post-quantum ")
	vc.FilterLocations("sample")
	want("POST find-provider-locations post-quantum sample")

	vc.SetPostQuantumEncryption(false)
	want("POST find-provider-locations sample")
	vc.FilterLocations("")
	want("GET provider-locations")

	vc.SetPostQuantumEncryption(true)
	want("POST find-provider-locations post-quantum ")
}

// The setting an app tells before the first request is the one that request
// lists under: an app with post-quantum off asks for every location at once,
// with no post-quantum request first.
func TestApiLocationsViewControllerFirstRequestHasTheToldSetting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	api := newApi(t.Context(), nil, "https://picker.invalid")
	t.Cleanup(api.Close)
	requests := testingLocationsRequestsApi(t, api)

	vc := api.OpenLocationsViewController()
	defer vc.Close()
	vc.SetPostQuantumEncryption(false)
	vc.Start()
	if got := requests.next(t, ctx); got != "GET provider-locations" {
		t.Fatalf("the controller asked %q first, want every location", got)
	}
}

// A device's controller follows the device's profile: a setting told to it
// changes nothing, and its next search still lists under the device's
// post-quantum profile.
func TestDeviceLocationsViewControllerIgnoresToldPostQuantumSetting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	requests := testingLocationsRequestsApi(t, device.GetApi())
	want := func(description string) {
		t.Helper()
		if got := requests.next(t, ctx); got != description {
			t.Fatalf("the controller asked %q, want %q", got, description)
		}
	}

	vc := device.OpenLocationsViewController()
	defer device.CloseLocationsViewController(vc)
	vc.Start()
	want("POST find-provider-locations post-quantum ")
	vc.SetPostQuantumEncryption(false)
	vc.FilterLocations("sample")
	want("POST find-provider-locations post-quantum sample")
}
