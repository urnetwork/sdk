package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/connect"
)

func locationsRequestApi(t *testing.T, read func(context.Context, string) ([]byte, error)) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://picker.invalid")
	api.setHttpGetRaw(func(ctx context.Context, _ string, _ string) ([]byte, error) { return read(ctx, "") })
	api.setHttpPostRaw(func(ctx context.Context, _ string, body []byte, _ string) ([]byte, error) {
		var args FindLocationsArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		return read(ctx, args.Query)
	})
	t.Cleanup(func() { testingCloseAndJoin(t, "api", api) })
	return api
}
func locationsRequestBody(name string) []byte {
	return []byte(`{"groups":[],"devices":[],"locations":[{"location_id":"00000000-0000-0000-0000-000000000101","location_type":"country","name":"` + name + `","provider_count":1,"match_distance":1}]}`)
}
func TestLocationsApiPanicAlwaysCompletes(t *testing.T) {
	for _, search := range []bool{false, true} {
		t.Run(map[bool]string{false: "initial", true: "search"}[search], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := locationsRequestApi(t, func(context.Context, string) ([]byte, error) { panic("synthetic private transport payload") })
				done := make(chan error, 2)
				callback := connect.NewApiCallback(func(_ *FindLocationsResult, err error) { done <- err })
				if search {
					api.FindProviderLocations(&FindLocationsArgs{Query: "query"}, callback)
				} else {
					api.GetProviderLocations(callback)
				}
				synctest.Wait()
				select {
				case err := <-done:
					if err == nil || strings.Contains(err.Error(), "private") {
						t.Fatalf("unsafe terminal result: %v", err)
					}
				default:
					t.Fatal("request panic left picker callback unresolved")
				}
				if len(done) != 0 {
					t.Fatal("callback delivered twice")
				}
			})
		})
	}
}

func TestLocationsForeignCallbackPanicIsDeliveredOnlyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := locationsRequestApi(t, func(context.Context, string) ([]byte, error) { return locationsRequestBody("Valid"), nil })
		calls := 0
		api.GetProviderLocations(connect.NewApiCallback(func(*FindLocationsResult, error) {
			calls++
			panic("synthetic foreign callback")
		}))
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("callback invoked %d times", calls)
		}
	})
}
