package sdk

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type testingCarriersCallback struct {
	results chan *FindProviderCarriersResult
	errs    chan error
}

func (self *testingCarriersCallback) Result(result *FindProviderCarriersResult, err error) {
	if err != nil {
		self.errs <- err
		return
	}
	self.results <- result
}

// The request names the connect location's collection, else its place; best
// available and an exit ask for best available.
func TestFindProviderCarriersArgsForLocation(t *testing.T) {
	place := NewId()
	group := NewId()
	cases := []struct {
		name      string
		location  *ConnectLocation
		wantPlace bool
		wantGroup bool
	}{
		{name: "none", location: nil},
		{name: "best available", location: &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}},
		{name: "an exit", location: &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: NewId(), LocationId: place}}},
		{name: "a place", location: &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: place}}, wantPlace: true},
		{name: "a collection", location: &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationGroupId: group}}, wantGroup: true},
	}
	for _, c := range cases {
		args := FindProviderCarriersArgsForLocation(c.location)
		if (args.LocationId != nil) != c.wantPlace || (args.LocationGroupId != nil) != c.wantGroup {
			t.Errorf("%s: %+v", c.name, args)
		}
		if c.wantPlace && args.LocationId.Cmp(place) != 0 || c.wantGroup && args.LocationGroupId.Cmp(group) != 0 {
			t.Errorf("%s: the wrong id", c.name)
		}
	}
}

// The call posts the args to the carriers route with the account's credential
// and reads the list; an answer without a list reads as an empty one.
func TestApiFindProviderCarriers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	api := newApi(ctx, nil, "https://api.test")
	defer api.Close()
	api.mutex.Lock()
	api.byJwt = "test-jwt"
	api.mutex.Unlock()
	type request struct {
		url   string
		body  map[string]any
		byJwt string
	}
	requests := make(chan request, 2)
	answers := make(chan string, 2)
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			return nil, err
		}
		requests <- request{url: requestUrl, body: decoded, byJwt: byJwt}
		return []byte(<-answers), nil
	})
	callback := &testingCarriersCallback{results: make(chan *FindProviderCarriersResult, 2), errs: make(chan error, 2)}

	place := NewId()
	answers <- `{"carriers":[{"carrier_id":"carrier-a","name":"Carrier A","provider_count":12},{"carrier_id":"carrier-b","name":"Carrier B","provider_count":5}]}`
	api.FindProviderCarriers(&FindProviderCarriersArgs{LocationId: place}, callback)
	got := <-requests
	if got.url != "https://api.test/network/find-provider-carriers" || got.byJwt != "test-jwt" ||
		got.body["location_id"] != place.String() || got.body["location_group_id"] != nil {
		t.Fatalf("request %+v", got)
	}
	select {
	case result := <-callback.results:
		if result.Carriers.Len() != 2 || result.Carriers.Get(0).CarrierId != "carrier-a" ||
			result.Carriers.Get(0).Name != "Carrier A" || result.Carriers.Get(0).ProviderCount != 12 {
			t.Fatalf("result %+v", result.Carriers.getAll())
		}
	case err := <-callback.errs:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("no answer")
	}

	answers <- `{}`
	api.FindProviderCarriers(nil, callback)
	if got := <-requests; len(got.body) != 0 {
		t.Fatalf("best available asked with %+v", got.body)
	}
	select {
	case result := <-callback.results:
		if result.Carriers == nil || result.Carriers.Len() != 0 {
			t.Fatal("an answer without a list did not read as empty")
		}
	case err := <-callback.errs:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("no answer")
	}
}
