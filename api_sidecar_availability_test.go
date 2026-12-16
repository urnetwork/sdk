// Exercises the public availability read through the SDK's transport seam.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/urnetwork/connect"
)

const testSidecarAvailabilityOpen = `{"v":1,"available":true,"reason":"","components":["evs","mail"]}`

// Provides the usual credential machinery with in-memory transport seams.
func newTestSidecarAvailabilityApi(t *testing.T) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://api.example/")
	t.Cleanup(func() { testingCloseAndJoin(t, "api", api) })
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		t.Error("availability sent an unexpected POST")
		return nil, errApiRequestFailed
	})
	api.setHttpPostStreamRaw(func(context.Context, string, io.Reader, string) ([]byte, error) {
		t.Error("availability sent an unexpected streaming POST")
		return nil, errApiRequestFailed
	})
	return api
}

// Waits for the ordinary asynchronous API callback.
func readTestSidecarAvailability(t *testing.T, api *Api) (*SidecarAvailabilityResult, error) {
	t.Helper()
	callback, results := connect.NewBlockingApiCallback[*SidecarAvailabilityResult](t.Context())
	api.GetSidecarAvailability(callback)
	result := awaitApiResult(t, results, "availability callback did not finish")
	return result.Result, result.Error
}

// Both a standalone signed-in API and one serving a device use the network JWT.
func TestGetSidecarAvailabilityReadsNetworkCredential(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "availability")
	api.SetByJwt(networkJwt)

	requests := 0
	for _, body := range []string{
		testSidecarAvailabilityOpen,
		`{"v":1,"available":false,"reason":"not_preview","components":[]}`,
		`{"v":1,"available":false,"reason":"gate_closed","components":[]}`,
		`{"v":1,"available":false,"reason":"client_unsupported","components":[]}`,
	} {
		api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
			requests++
			if requestUrl != "https://api.example/sidecar/availability" || byJwt != networkJwt {
				t.Error("availability did not use the signed-in network's GET route")
			}
			return []byte(body), nil
		})
		result, err := readTestSidecarAvailability(t, api)
		if err != nil || result == nil || result.Components == nil {
			t.Fatalf("availability did not return a typed result: %v", err)
		}
		roundTrip, err := json.Marshal(result)
		if err != nil || string(roundTrip) != body {
			t.Fatalf("availability wire mismatch: got %s, want %s: %v", roundTrip, body, err)
		}
		if body == testSidecarAvailabilityOpen {
			installTestDeviceByJwt(t, api, nil, clientJwt, nil)
		}
	}
	if requests != 4 || api.GetByJwt() != clientJwt {
		t.Fatalf("availability made %d GETs or replaced the device credential", requests)
	}
}

// Client tokens, API keys and a replacement login cannot supply the invoking network sign-in.
func TestGetSidecarAvailabilityRequiresInvocationCredential(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		t.Error("availability sent a request without its invocation credential")
		return nil, errApiRequestFailed
	})
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "availability")
	apiKey := apiKeyPrefix + "availability-fixture"
	for _, byJwt := range []string{apiKey, "", clientJwt} {
		api.SetByJwt(byJwt)
		if byJwt == apiKey && !api.HasNetworkCredential() {
			t.Fatal("the fixture must install the API key in the generic credential slot")
		}
		result, err := readTestSidecarAvailability(t, api)
		if result != nil || !errors.Is(err, ErrNetworkCredentialRequired) {
			t.Fatalf("availability without a network sign-in returned %v, %v", result, err)
		}
		if byJwt == apiKey && !api.HasNetworkCredential() {
			t.Fatal("the local refusal retired the API key for other routes")
		}
	}
	missingTarget := api.captureNetworkTarget()
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(networkJwt)
	previousTarget := api.captureNetworkTarget()
	api.SetByJwt(networkJwt)
	for _, target := range []networkRenewalTarget{missingTarget, previousTarget} {
		result, err := api.sidecarAvailabilityFor(t.Context(), target)
		if result != nil || !errors.Is(err, ErrNetworkCredentialRequired) {
			t.Fatalf("an old request adopted a later sign-in: %v, %v", result, err)
		}
	}
}

// The public read's transport admission rechecks a prepared sign-in before sending.
func TestGetSidecarAvailabilityFencesPreparedSignInAtTransport(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		wantErr error
	}{
		{name: "current sign-in"},
		{name: "another network", wantErr: ErrNetworkCredentialRequired},
		{name: "same bytes in a new sign-in", wantErr: ErrNetworkCredentialRequired},
		{name: "signed out", wantErr: ErrNetworkCredentialRequired},
		{name: "canceled", wantErr: context.Canceled},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			api := newTestSidecarAvailabilityApi(t)
			networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
			api.SetByJwt(networkJwt)
			prepared := api.captureNetworkTarget()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			calls := 0
			api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
				calls++
				if requestUrl != "https://api.example/sidecar/availability" || byJwt != networkJwt {
					t.Error("the transport did not receive the selected network and availability path")
				}
				return []byte(testSidecarAvailabilityOpen), nil
			})
			switch scenario.name {
			case "another network":
				api.SetByJwt(credentialTestNetworkJwt(t, NewId().String()))
			case "same bytes in a new sign-in":
				api.SetByJwt(networkJwt)
			case "signed out":
				api.SetByJwt("")
			case "canceled":
				cancel()
			}
			if scenario.wantErr == ErrNetworkCredentialRequired && api.networkTargetCurrent(prepared) {
				t.Fatal("the fixture did not retire the prepared sign-in")
			}

			body, err := api.requestSidecarAvailability(ctx, prepared)
			if scenario.wantErr == nil {
				if err != nil || calls != 1 || string(body) != testSidecarAvailabilityOpen {
					t.Fatalf("the current sign-in did not complete its availability request: %v", err)
				}
				return
			}
			if !errors.Is(err, scenario.wantErr) || calls != 0 || body != nil {
				t.Fatalf("the obsolete request was not refused at admission: %v, calls %d", err, calls)
			}
		})
	}
}

// A 403 remains a typed server refusal and a confirmed 401 ends the rejected sign-in.
func TestGetSidecarAvailabilityPreservesAuthRefusals(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(networkJwt)
	forbidden := &connect.HttpStatusError{StatusCode: http.StatusForbidden, Status: "403 Forbidden"}
	api.setHttpGetRaw(func(_ context.Context, _ string, byJwt string) ([]byte, error) {
		if byJwt != networkJwt {
			t.Error("availability changed the credential before the server refusal")
		}
		return nil, forbidden
	})
	result, err := readTestSidecarAvailability(t, api)
	if result != nil || !errors.Is(err, forbidden) || !api.HasNetworkCredential() {
		t.Fatalf("availability lost the server's 403 or cleared the API credential: %v", err)
	}

	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "availability")
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)
	unauthorized := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized"}
	requests := 0
	api.setHttpGetRaw(func(_ context.Context, _ string, byJwt string) ([]byte, error) {
		requests++
		if byJwt != networkJwt {
			t.Error("availability fell back to a different credential")
		}
		return nil, unauthorized
	})
	result, err = readTestSidecarAvailability(t, api)
	if result != nil || !errors.Is(err, unauthorized) || api.HasNetworkCredential() || api.GetByJwt() != clientJwt {
		t.Fatalf("availability lost the server's 401 or rejected the wrong credential: %v", err)
	}
	result, err = readTestSidecarAvailability(t, api)
	if result != nil || !errors.Is(err, ErrNetworkCredentialRequired) || requests != 1 {
		t.Fatalf("availability retried after revocation: requests=%d, err=%v", requests, err)
	}
}

// A response from an earlier generation cannot open or clear a new sign-in.
func TestGetSidecarAvailabilityFencesReplacedSignIn(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	otherNetworkJwt := credentialTestNetworkJwt(t, credentialTestOtherNetworkId)
	unauthorized := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized"}
	for _, test := range []struct {
		name        string
		replacement string
		responseErr error
		wantErr     error
	}{
		{name: "same token success", replacement: networkJwt, wantErr: ErrNetworkCredentialRequired},
		{name: "different network success", replacement: otherNetworkJwt, wantErr: ErrNetworkCredentialRequired},
		{name: "same token rejection", replacement: networkJwt, responseErr: unauthorized, wantErr: unauthorized},
	} {
		api.SetByJwt(networkJwt)
		api.setHttpGetRaw(func(_ context.Context, _ string, byJwt string) ([]byte, error) {
			if byJwt != networkJwt {
				t.Error("availability transport did not receive its invocation credential")
			}
			api.SetByJwt(test.replacement)
			return []byte(testSidecarAvailabilityOpen), test.responseErr
		})
		result, err := readTestSidecarAvailability(t, api)
		if result != nil || !errors.Is(err, test.wantErr) || api.GetByJwt() != test.replacement || !api.HasNetworkCredential() {
			t.Fatalf("%s: old response crossed the sign-in boundary: %v", test.name, err)
		}
	}
}

// Unknown versions, invalid field types and ambiguous responses fail closed.
func TestGetSidecarAvailabilityRejectsInvalidResponse(t *testing.T) {
	api := newTestSidecarAvailabilityApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(networkJwt)
	for _, body := range []string{
		`null`,
		`{"v":2,"available":true,"reason":"","components":["evs"]}`,
		`{"v":1,"reason":"gate_closed","components":[]}`,
		`{"v":1,"available":true,"components":["evs"]}`,
		`{"v":1,"available":false,"reason":"gate_closed","components":null}`,
		`{"v":1,"available":true,"reason":"","components":[null]}`,
		`{"v":1,"available":true,"reason":"","components":[false]}`,
		`{"v":1,"available":false,"reason":"unknown","components":[]}`,
		`{"v":1,"available":true,"reason":"gate_closed","components":["evs"]}`,
		`{"v":1,"available":true,"reason":"","components":[]}`,
		`{"v":1,"available":false,"available":true,"reason":"","components":["evs"]}`,
	} {
		api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(body), nil })
		result, err := readTestSidecarAvailability(t, api)
		if result != nil || err == nil || api.GetByJwt() != networkJwt {
			t.Fatalf("invalid availability response returned a decision or changed the credential: %s", body)
		}
	}
}
