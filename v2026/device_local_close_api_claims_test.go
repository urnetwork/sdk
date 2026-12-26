package sdk

// What a closed device's connect ledger still holds of the API work that was
// in flight as it closed (connect net_http_api_ledger_handover.go,
// log_upload_memory.go). The platform here is a listener on the loopback that
// takes a request and answers nothing until the test says so.

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A listener that takes what each connection sends and answers nothing, as an
// API behind a dark route, and its address.
func newCloseApiClaimsSilentListener(t *testing.T) (address string, reached <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	reachedChannel := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { conn.Close() })
			go func() {
				if _, err := conn.Read(make([]byte, 1)); err != nil {
					return
				}
				select {
				case reachedChannel <- struct{}{}:
				default:
				}
			}()
		}
	}()
	return listener.Addr().String(), reachedChannel
}

// The settings of each platform with a connect ledger.
func closeApiClaimsPolicies() map[string]func() *DeviceLocalSettings {
	policy := func(settings *DeviceLocalSettings) *DeviceLocalSettings {
		settings.DisableLogging = true
		settings.EnableRpc = false
		settings.AllowProvider = false
		settings.HostedIncompatible = false
		return settings
	}
	return map[string]func() *DeviceLocalSettings{
		"ios": func() *DeviceLocalSettings {
			return policy(defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false))
		},
		"android": func() *DeviceLocalSettings {
			return policy(defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(64*1024*1024, "android", false))
		},
		"low memory profile": func() *DeviceLocalSettings {
			return policy(DefaultLowMemoryDeviceLocalSettings())
		},
	}
}

func closeApiClaimsHeldByteCount(device *DeviceLocal) int64 {
	usage := device.MemoryUsed()
	return usage.DialLedgerUsedByteCount + usage.DialLedgerCountedByteCount
}

func closeApiClaimsClose(t *testing.T, name string, device *DeviceLocal) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := device.CloseAndWait(ctx); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// The closed device's connect ledger holds nothing a second after its close.
func closeApiClaimsCheckGivenBack(t *testing.T, name string, device *DeviceLocal) {
	t.Helper()
	closeTime := time.Now()
	first := closeApiClaimsHeldByteCount(device)
	held := first
	for ; held != 0 && time.Since(closeTime) < time.Second; held = closeApiClaimsHeldByteCount(device) {
		time.Sleep(time.Millisecond)
	}
	if held == 0 {
		t.Logf("%s: the closed device's connect ledger held %d, and nothing after %s", name, first, time.Since(closeTime).Round(time.Millisecond))
		return
	}
	t.Errorf("CLOSED_DEVICE_COUNTED: %s: the closed device's connect ledger held %d after its close, and %d still after %s",
		name, first, held, time.Since(closeTime).Round(10*time.Millisecond))
}

// A device that closes while a request of its space's api waits on the
// platform holds none of it: the api is the app's and outlives the device, so
// the request goes on to its answer, and the next device of the space counts
// it until then. The same for a request whose connection is still in its
// handshake, which holds the handshake's memory beside its own.
//
// Root cause: the device lends its connect ledger to the space's strategy,
// whose requests kept what they held in the ledger they began in. A closed
// device counted 64 KiB for each request in flight, and 176 KiB for each
// connection still in its handshake, until the request's 15-s timeout: 448 KiB
// for one request to a dark API on ios. The device opened after it, on ios in
// the same process under the same limit, counted nothing of them.
func TestDeviceLocalCloseGivesBackWhatItsApiRequestsHold(t *testing.T) {
	requestByteCount := int64(connect.DefaultClientStrategySettings().ApiRequestMemoryByteCount)
	for name, newSettings := range closeApiClaimsPolicies() {
		// the platform read the request and has not answered
		reached := make(chan struct{}, 16)
		answer := make(chan struct{})
		openAnswer := sync.OnceFunc(func() { close(answer) })
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/auth/network-check" {
				reached <- struct{}{}
				select {
				case <-answer:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"available":true}`)
		}))
		t.Cleanup(server.Close)
		t.Cleanup(openAnswer)
		fixture := testingAuthClientShapeSpaceWithApiUrl(t, server.URL)
		device := newSettingsOwnershipDevice(t, fixture, newSettings(), true)
		result := make(chan error, 1)
		// a call that needs no credential
		fixture.api.NetworkCheck(&NetworkCheckArgs{NetworkName: "synthetic"}, connect.NewApiCallback(func(check *NetworkCheckResult, err error) {
			if err == nil && (check == nil || !check.Available) {
				t.Errorf("%s: the request's answer is %+v", name, check)
			}
			result <- err
		}))
		select {
		case <-reached:
		case err := <-result:
			t.Fatalf("%s: the request ended before the platform read it: %v", name, err)
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: the platform read no request", name)
		}
		if held := closeApiClaimsHeldByteCount(device); held < requestByteCount {
			t.Fatalf("%s: with a request in flight the device's connect ledger holds %d, want at least its %d", name, held, requestByteCount)
		}
		closeApiClaimsClose(t, name, device)
		closeApiClaimsCheckGivenBack(t, name, device)

		// opened in the same process with the request in flight still
		next := newSettingsOwnershipDevice(t, fixture, newSettings(), true)
		if held := closeApiClaimsHeldByteCount(next); held < requestByteCount {
			t.Errorf("%s: the next device's connect ledger holds %d of the request still in flight, want at least %d", name, held, requestByteCount)
		}
		openAnswer()
		select {
		case err := <-result:
			if err != nil {
				t.Errorf("%s: the api's request did not outlive the device: %v", name, err)
			}
		case <-time.After(30 * time.Second):
			t.Errorf("%s: the api's request got no answer", name)
		}
		closeApiClaimsClose(t, name, next)
		closeApiClaimsCheckGivenBack(t, name+": the next device", next)
	}

	for name, newSettings := range closeApiClaimsPolicies() {
		name += ": handshake"
		address, reached := newCloseApiClaimsSilentListener(t)
		fixture := testingAuthClientShapeSpaceWithApiUrl(t, "https://"+address)
		device := newSettingsOwnershipDevice(t, fixture, newSettings(), true)
		fixture.api.NetworkCheck(&NetworkCheckArgs{NetworkName: "synthetic"}, connect.NewApiCallback(func(*NetworkCheckResult, error) {}))
		select {
		case <-reached:
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: the platform read no handshake", name)
		}
		handshakeByteCount := int64(connect.DefaultClientStrategySettings().ApiTlsHandshakeMemoryByteCount)
		if held := closeApiClaimsHeldByteCount(device); held < requestByteCount+handshakeByteCount {
			t.Fatalf("%s: with a request in its handshake the device's connect ledger holds %d, want at least %d", name, held, requestByteCount+handshakeByteCount)
		}
		closeApiClaimsClose(t, name, device)
		closeApiClaimsCheckGivenBack(t, name, device)
	}
}

// A log upload's post in flight as its device closes goes on, on the api, and
// the closed device holds none of it, while it dials and once its connection
// is up.
//
// Root cause: the upload held its post's memory in the ledger of the device it
// ran on until the post returned, which on a dark route is its connection's
// timeout, and on a slow one the length of the upload.
func TestDeviceLocalCloseGivesBackWhatItsLogUploadHolds(t *testing.T) {
	testingUploadLogsPostRoot(t)
	settings := connect.DefaultClientStrategySettings()
	postByteCount := int64(settings.ApiRequestMemoryByteCount + settings.ApiTlsHandshakeMemoryByteCount)
	for _, scheme := range []string{"https", "http"} {
		for policyName, newSettings := range closeApiClaimsPolicies() {
			name := policyName + ": " + scheme
			address, reached := newCloseApiClaimsSilentListener(t)
			fixture := testingAuthClientShapeSpaceWithApiUrl(t, scheme+"://"+address)
			device := newSettingsOwnershipDevice(t, fixture, newSettings(), true)
			if err := device.UploadLogs(NewId().String(), nil); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			select {
			case <-reached:
			case <-time.After(30 * time.Second):
				t.Fatalf("%s: the platform read no upload", name)
			}
			if held := closeApiClaimsHeldByteCount(device); held < postByteCount {
				t.Fatalf("%s: with its upload in flight the device's connect ledger holds %d, want at least %d", name, held, postByteCount)
			}
			closeApiClaimsClose(t, name, device)
			closeApiClaimsCheckGivenBack(t, name, device)
		}
	}
}
