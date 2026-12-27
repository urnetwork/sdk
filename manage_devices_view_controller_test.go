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
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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
	// the most devices that one page looks at, 0 for all
	scanLimit int
	// the network is past the size that peers are shown for
	peersOff bool
	// the queries of GET /network/clients, in order, and the most devices that
	// one answer held
	queries        []url.Values
	answerMaxCount int
	// called with each of these queries before it is answered, without the lock
	beforeAnswer func(query url.Values)
	// a removal needs the statement of testingClientRemovalSigner, as of another person's device in a Team
	removeSigned bool
}

// A page of GET /network/clients with order=recent, as the server answers it
// (server model/network_client_list_recent.go). The lock is held.
func (self *testingManageDevicesServer) recentPage(query url.Values) map[string]any {
	connected := func(client *NetworkClientInfo) bool { return 0 < client.Connections.Len() }
	place := func(client *NetworkClientInfo) string {
		part := 1
		if connected(client) {
			part = 2
		}
		return fmt.Sprintf("%d.%020d.%s", part, client.AuthTime.UnixMilli(), client.ClientId)
	}
	lists := func(client *NetworkClientInfo) bool {
		search := strings.ToLower(query.Get("search"))
		return (query.Get("show") != "connected" || connected(client)) &&
			(client.ClientId.String() == search || strings.Contains(strings.ToLower(client.DeviceName), search) ||
				strings.Contains(strings.ToLower(client.DeviceDescription), search) || strings.Contains(strings.ToLower(client.DeviceSpec), search))
	}
	devices := slices.Clone(self.devices)
	slices.SortFunc(devices, func(a *NetworkClientInfo, b *NetworkClientInfo) int {
		return strings.Compare(place(b), place(a))
	})
	counts := map[string]int{"total": len(devices), "connected": 0, "matching": 0}
	for _, device := range devices {
		if connected(device) {
			counts["connected"] += 1
		}
		if lists(device) {
			counts["matching"] += 1
		}
	}
	limit, _ := strconv.Atoi(query.Get("limit"))
	cursor := query.Get("cursor")
	list := NewNetworkClientInfoList()
	answer := map[string]any{"clients": list}
	if cursor == "" {
		answer["counts"] = counts
		answer["peers_off"] = self.peersOff
	}
	scanned := 0
	last := ""
	for _, device := range devices {
		if cursor != "" && cursor <= place(device) {
			continue
		}
		if list.Len() == limit || 0 < self.scanLimit && scanned == self.scanLimit {
			answer["next_cursor"] = last
			break
		}
		scanned += 1
		last = place(device)
		if lists(device) {
			list.Add(device)
		}
	}
	return answer
}

func (self *testingManageDevicesServer) sentQueries() []url.Values {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]url.Values{}, self.queries...)
}

func (self *testingManageDevicesServer) change(do func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	do()
}

func (self *testingManageDevicesServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
		requestPath, rawQuery, _ := strings.Cut(requestUrl, "?")
		query, err := url.ParseQuery(rawQuery)
		if err != nil {
			t.Errorf("get %s: %v", requestUrl, err)
		}
		if self.beforeAnswer != nil && query.Has("order") {
			self.beforeAnswer(query)
		}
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
		switch {
		case strings.HasSuffix(requestPath, "/network/clients"):
			self.queries = append(self.queries, query)
			if query.Has("order") {
				answer := self.recentPage(query)
				self.answerMaxCount = max(self.answerMaxCount, answer["clients"].(*NetworkClientInfoList).Len())
				return json.Marshal(answer)
			}
			if query.Get("client_id") == "" {
				t.Errorf("the whole list is read: %s", requestUrl)
			}
			for _, device := range self.devices {
				if device.ClientId.String() == query.Get("client_id") {
					clients = append(clients, device)
				}
			}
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
