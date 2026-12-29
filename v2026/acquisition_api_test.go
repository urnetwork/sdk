package sdk

// acquisition_api_test.go -- a network create sends where the sign-up came
// from (acquisition.go), normalized to the allowlist, and nothing else of it.
// The args are decoded from JSON, as they cross the C ABI, so the test reads
// the request the api sends whatever the args type declares. Before
// 2026-11-30 the args had no acquisition and no sign-up said where it came
// from.

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The args of a sign-up decoded from its JSON.
func acquisitionTestArgs(t *testing.T, body string) *NetworkCreateArgs {
	t.Helper()
	args := &NetworkCreateArgs{}
	if err := json.Unmarshal([]byte(body), args); err != nil {
		t.Fatalf("args %s: %v", body, err)
	}
	return args
}

// The acquisition a request body carries, by field; nil when it has none.
func acquisitionTestSent(body map[string]any) map[string]string {
	value, ok := body["acquisition"].(map[string]any)
	if !ok {
		return nil
	}
	sent := map[string]string{}
	for key, field := range value {
		text, _ := field.(string)
		sent[key] = text
	}
	return sent
}

func TestApiNetworkCreateSendsTheNormalizedAcquisition(t *testing.T) {
	api, body := newMailLocaleApi(t)

	args := acquisitionTestArgs(t, `{
		"terms": true,
		"acquisition": {
			"channel": "Play",
			"utm_source": "Google-Play",
			"utm_medium": "organic",
			"utm_campaign": "Spring Sale",
			"utm_content": "a1b2c3d4e5f6a7b8c9d0",
			"referrer_host": "192.0.2.10",
			"gclid": "synthetic-gclid"
		}
	}`)
	awaitResult(t, func(callback connect.ApiCallback[*NetworkCreateResult]) {
		api.NetworkCreate(args, callback)
	})
	want := map[string]string{"channel": "play", "utm_source": "google-play", "utm_medium": "organic", "utm_campaign": "spring_sale"}
	if sent := acquisitionTestSent(body("/auth/network-create")); !maps.Equal(sent, want) {
		t.Fatalf("network create sent acquisition %v, want %v", sent, want)
	}
}

func TestApiNetworkCreateWithoutAnAcquisitionSendsNone(t *testing.T) {
	api, body := newMailLocaleApi(t)
	for _, args := range []string{
		`{"terms": true}`,
		`{"terms": true, "acquisition": {"channel": "carrier-pigeon", "gclid": "synthetic-gclid"}}`,
	} {
		awaitResult(t, func(callback connect.ApiCallback[*NetworkCreateResult]) {
			api.NetworkCreate(acquisitionTestArgs(t, args), callback)
		})
		if _, ok := body("/auth/network-create")["acquisition"]; ok {
			t.Errorf("args %s sent an acquisition: %v", args, body("/auth/network-create"))
		}
	}
}
