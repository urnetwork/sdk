//go:build !js

package sdk

// Hosted device: API requests go to the API address. The device is served as
// the proxy host serves it, and the remote sends its API requests through the
// device, as the extension's does.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// An http server that records each request it is sent.
type testingRecordingServer struct {
	server *httptest.Server

	stateLock sync.Mutex
	requests  []string
}

// Answers each request with name and its path, and /redirect with a redirect
// to redirectUrl.
func newTestingRecordingServer(t *testing.T, name string, redirectUrl string) *testingRecordingServer {
	t.Helper()
	recording := &testingRecordingServer{}
	recording.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		func() {
			recording.stateLock.Lock()
			defer recording.stateLock.Unlock()
			recording.requests = append(recording.requests, r.Method+" "+r.URL.Path+" "+string(body))
		}()
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, redirectUrl, http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(name + r.URL.Path))
	}))
	t.Cleanup(recording.server.Close)
	return recording
}

func (self *testingRecordingServer) recorded() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.requests)
}

const testingApiAddressChunkByteCount = 16

var testingApiAddressSmallBody = []byte("small-body")

// goes in pieces (HttpPostRawChunked)
var testingApiAddressChunkedBody = bytes.Repeat([]byte("pieces"), testingApiAddressChunkByteCount)

type testingApiAddressCall struct {
	name string
	call func(ctx context.Context, requestUrl string) ([]byte, error)
	// A request with a bearer or a body reaches its own endpoint alone (connect's net_http_redirect.go).
	hasBody bool
}

// Every way a remote sends a request through its device.
func testingApiAddressCalls(deviceRemote *DeviceRemote) []*testingApiAddressCall {
	return []*testingApiAddressCall{
		{name: "get", call: func(ctx context.Context, requestUrl string) ([]byte, error) {
			return deviceRemote.httpGetRaw(ctx, requestUrl, "")
		}},
		{name: "post", call: func(ctx context.Context, requestUrl string) ([]byte, error) {
			return deviceRemote.httpPostRaw(ctx, requestUrl, testingApiAddressSmallBody, "")
		}, hasBody: true},
		{name: "post in pieces", call: func(ctx context.Context, requestUrl string) ([]byte, error) {
			return deviceRemote.httpPostRaw(ctx, requestUrl, testingApiAddressChunkedBody, "")
		}, hasBody: true},
	}
}

func testingApiAddressRemote(t *testing.T, newRemote func(configure func(settings *deviceRpcSettings)) *DeviceRemote) *DeviceRemote {
	t.Helper()
	deviceRemote := newRemote(func(settings *deviceRpcSettings) {
		settings.BrowserStateOnly = true
		settings.RequireRemoteApi = true
		settings.HttpChunkByteCount = testingApiAddressChunkByteCount
	})
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	return deviceRemote
}

func TestHostedDeviceApiRequestsGoToTheApiAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	other := newTestingRecordingServer(t, "other", "")
	api := newTestingRecordingServer(t, "api", other.server.URL+"/redirected")

	networkSpace := Testing_NewNetworkSpaceWithUrls(ctx, api.server.URL, "ws://127.0.0.1:1", connect.DefaultConnectSettings())
	hosted := testing_newHostedRpcDeviceInSpace(t, ctx, networkSpace, "")
	hosted.serveGeneration("generation-1")
	deviceRemote := testingApiAddressRemote(t, func(configure func(settings *deviceRpcSettings)) *DeviceRemote {
		return hosted.newRemoteWithSettings(t, configure)
	})
	service := deviceRemote.getHttpService()

	for _, call := range testingApiAddressCalls(deviceRemote) {
		if body, err := call.call(ctx, other.server.URL+"/path"); err == nil {
			t.Fatalf("%s: another address answered %q", call.name, body)
		}
		if body, err := call.call(ctx, api.server.URL+"/redirect"); err == nil {
			t.Fatalf("%s: a redirect to another address answered %q", call.name, body)
		}
		body, err := call.call(ctx, api.server.URL+"/path")
		if err != nil || string(body) != "api/path" {
			t.Fatalf("%s: the api address answered %q, err = %v", call.name, body, err)
		}
	}
	if requests := other.recorded(); len(requests) != 0 {
		t.Fatalf("another address was sent %q", requests)
	}
	if deviceRemote.getHttpService() != service {
		t.Fatal("a refused request ended the rpc session")
	}
}

// A device that is not hosted sends the requests of its app as they come, to any address. A redirect is followed for a
// request that has nothing to lose, and one with a body ends with the redirect's status, its body sent nowhere else.
func TestDeviceApiRequestsOfAnAppAreSentAsTheyCome(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	other := newTestingRecordingServer(t, "other", "")
	redirecting := newTestingRecordingServer(t, "redirecting", other.server.URL+"/redirected")

	deviceLocal, settings := testing_newRpcDeviceLocal(t, ctx)
	deviceRemote := testingApiAddressRemote(t, func(configure func(settings *deviceRpcSettings)) *DeviceRemote {
		configure(settings)
		return testing_newRpcDeviceRemote(t, deviceLocal, settings, deviceLocal.GetInstanceId(), DeviceRpcVersion)
	})
	for _, call := range testingApiAddressCalls(deviceRemote) {
		body, err := call.call(ctx, other.server.URL+"/path")
		if err != nil || string(body) != "other/path" {
			t.Fatalf("%s: another address answered %q, err = %v", call.name, body, err)
		}
		sent := other.recorded()
		body, err = call.call(ctx, redirecting.server.URL+"/redirect")
		if call.hasBody {
			var status *connect.HttpStatusError
			if !errors.As(err, &status) || status.StatusCode != http.StatusTemporaryRedirect {
				t.Fatalf("%s: a redirect answered %q, err = %v", call.name, body, err)
			}
			if requests := other.recorded(); !slices.Equal(requests, sent) {
				t.Fatalf("%s: a redirect sent the body on: %q", call.name, requests[len(sent):])
			}
		} else if err != nil || string(body) != "other/redirected" {
			t.Fatalf("%s: a redirect answered %q, err = %v", call.name, body, err)
		}
	}
	redirected := slices.DeleteFunc(other.recorded(), func(request string) bool { return !strings.Contains(request, " /redirected ") })
	if !slices.Equal(redirected, []string{"GET /redirected "}) {
		t.Fatalf("the redirect's address was sent %q", redirected)
	}
}
