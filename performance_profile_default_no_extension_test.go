//go:build !ios_extension

// The tests of performance_profile_default_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of performance_profile_default_test.go
// builds there.
package sdk

import (
	"context"
	"testing"
	"time"
)

// A device with post-quantum encryption on, the default, lists only the
// locations with post-quantum supply: its initial browse and its searches go
// to find-provider-locations with require_modern_provider, as the platform
// receives them. Turning post-quantum off asks again with the latest filter,
// for every location, and turning it on asks again for the post-quantum list.
// Before, a post-quantum device listed every location, the ones it could
// never connect to included.
func TestLocationsViewControllerListsPostQuantumLocations(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	requests := testingLocationsRequestsApi(t, device.GetApi())

	vc := device.OpenLocationsViewController()
	defer device.CloseLocationsViewController(vc)
	vc.Start()
	want := func(description string) {
		t.Helper()
		if got := requests.next(t, ctx); got != description {
			t.Fatalf("the controller asked %q, want %q", got, description)
		}
	}
	want("POST find-provider-locations post-quantum ")
	vc.FilterLocations("sample")
	want("POST find-provider-locations post-quantum sample")

	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto})
	want("POST find-provider-locations sample")
	vc.FilterLocations("")
	want("GET provider-locations")

	device.SetPerformanceProfile(testingDefaultPerformanceProfile())
	want("POST find-provider-locations post-quantum ")
}
