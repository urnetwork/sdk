package sdk

// manage_devices_view_controller_test.go -- the network's devices
// (manage_devices_view_controller.go): what the list holds, which credential
// every request carries, and that a removal adds this device again.
//
// The api runs against an in-process stand-in for the server's three routes, and
// the device is a stand-in that records its client limit retries. Waits are on
// the controller's own listener calls.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const testingManageDevicesNetworkJwt = "synthetic-network-credential"

// testingManageDevicesServer answers GET /network/clients, GET /network/proxies
// and POST /network/remove-client, and records the credential of each request.
type testingManageDevicesServer struct {
	stateLock sync.Mutex
	devices   []*NetworkClientInfo
	proxies   []*NetworkClientInfo
	// the plan the proxies list answers with; nil for a server before it
	proxiesPlan *NetworkProxiesPlan
	// the smtp warning the proxies list answers with; nil for none
	proxiesSmtpWarning *NetworkProxiesSmtpWarning
	removed            []Id
	credentials        []string
	gets               int
	// a status to answer the lists with, 0 for 200
	listStatus int
	// a status to answer a removal with, 0 for 200
	removeStatus int
	// a removal answered as a client the network no longer has
	removeMissing bool
	// a removal needs the statement of testingClientRemovalSigner, as of another person's device in a Team
	removeSigned bool
}

func (self *testingManageDevicesServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.credentials = append(self.credentials, byJwt)
		self.gets += 1
		if self.listStatus != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.listStatus, Status: http.StatusText(self.listStatus)}
		}
		var clients []*NetworkClientInfo
		var plan *NetworkProxiesPlan
		var smtpWarning *NetworkProxiesSmtpWarning
		// a server before pages: the query is not read
		requestPath, _, _ := strings.Cut(requestUrl, "?")
		switch {
		case strings.HasSuffix(requestPath, "/network/clients"):
			clients = self.devices
		case strings.HasSuffix(requestPath, "/network/proxies"):
			clients = self.proxies
			plan = self.proxiesPlan
			smtpWarning = self.proxiesSmtpWarning
		default:
			t.Errorf("unexpected get %s", requestUrl)
		}
		list := NewNetworkClientInfoList()
		list.addAll(clients...)
		return json.Marshal(&NetworkClientsResult{Clients: list, Plan: plan, SmtpWarning: smtpWarning})
	})
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.credentials = append(self.credentials, byJwt)
		if !strings.HasSuffix(requestUrl, "/network/remove-client") {
			t.Errorf("unexpected post %s", requestUrl)
		}
		if self.removeStatus != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.removeStatus, Status: http.StatusText(self.removeStatus)}
		}
		var args RemoveNetworkClientArgs
		if err := json.Unmarshal(body, &args); err != nil {
			t.Errorf("remove-client body: %v", err)
		}
		if self.removeSigned && string(args.Statement) != "signed "+args.ClientId.String() {
			return json.Marshal(&RemoveNetworkClientResult{Error: &ApiError{Code: apiClientRemovalStatementNeeded, Message: "Sign it on a device."}})
		}
		if self.removeMissing {
			return json.Marshal(&RemoveNetworkClientResult{Error: &ApiError{Message: "Client does not exist."}})
		}
		self.removed = append(self.removed, *args.ClientId)
		drop := func(clients []*NetworkClientInfo) []*NetworkClientInfo {
			kept := []*NetworkClientInfo{}
			for _, client := range clients {
				if *client.ClientId != *args.ClientId {
					kept = append(kept, client)
				}
			}
			return kept
		}
		self.devices = drop(self.devices)
		self.proxies = drop(self.proxies)
		return json.Marshal(&RemoveNetworkClientResult{})
	})
}

func (self *testingManageDevicesServer) sentCredentials() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.credentials...)
}

func (self *testingManageDevicesServer) removedClientIds() []Id {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]Id{}, self.removed...)
}

func (self *testingManageDevicesServer) getCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.gets
}

// testingManageDevicesDevice stands in for the device a controller is opened
// from: its client, its api, and its client limit hold. Its change retry is
// the only retry the controller may make: a removal is a change the server
// confirmed (Device.RetryClientLimitAfterChange).
type testingManageDevicesDevice struct {
	api      *Api
	clientId *Id

	stateLock sync.Mutex
	status    *ClientLimitStatus
	// what each RetryClientLimit answers, in order; true once they run out
	retryAnswers []bool
	retries      chan struct{}
}

func (self *testingManageDevicesDevice) GetClientId() *Id { return self.clientId }
func (self *testingManageDevicesDevice) GetApi() *Api     { return self.api }

func (self *testingManageDevicesDevice) GetClientLimitStatus() *ClientLimitStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return cloneClientLimitStatus(self.status)
}

func (self *testingManageDevicesDevice) RetryClientLimitAfterChange() bool {
	answer := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if len(self.retryAnswers) == 0 {
			return true
		}
		answer := self.retryAnswers[0]
		self.retryAnswers = self.retryAnswers[1:]
		return answer
	}()
	self.retries <- struct{}{}
	return answer
}

type testingManageDevicesSignInRetry struct {
	retries chan struct{}
}

func (self *testingManageDevicesSignInRetry) RetrySignIn() {
	self.retries <- struct{}{}
}

func newTestingManageDevicesApi(t *testing.T, byJwt string) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://manage-devices.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testingScaled(5*time.Second))
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close manage devices API: %v", err)
		}
	})
	if byJwt != "" {
		api.SetByJwt(byJwt)
	}
	return api
}

func testingManagedClient(clientId *Id, name string, spec string, authMillis int64, connected bool) *NetworkClientInfo {
	connections := NewNetworkClientConnectionList()
	if connected {
		connections.Add(&NetworkClientConnection{ClientId: clientId, ConnectionId: NewId()})
	}
	return &NetworkClientInfo{
		ClientId:    clientId,
		DeviceName:  name,
		DeviceSpec:  spec,
		AuthTime:    NewTimeUnixMilli(authMillis),
		Connections: connections,
	}
}
