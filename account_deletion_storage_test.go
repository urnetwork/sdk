//go:build !ios_extension

package sdk

// account_deletion_storage_test.go -- what the delete-account sheet says of the network's own content
// (account_deletion_storage.go), over the stand-in server of account_deletion_view_controller_test.go. The answers are
// GET /sidecar/availability's and GET /network/usage's wire shapes.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

const (
	testingAccountDeletionServiceOn  = `{"v":1,"available":true,"reason":"","components":["core"]}`
	testingAccountDeletionServiceOff = `{"v":1,"available":false,"reason":"gate_closed","components":[]}`
)

// What the two routes answer: a body, or "" for the status.
type testingAccountDeletionStorage struct {
	stateLock     sync.Mutex
	service       string
	serviceStatus int
	usage         string
	usageStatus   int
	// when set, both wait for it
	gate     chan struct{}
	requests []string
}

// nil answers as a server that has neither route
func (self *testingAccountDeletionStorage) answer(ctx context.Context, t *testing.T, requestUrl string, byJwt string) ([]byte, error) {
	body, status := "", http.StatusNotFound
	if self != nil {
		self.stateLock.Lock()
		self.requests = append(self.requests, strings.TrimPrefix(requestUrl, "https://account-deletion.example")+" "+byJwt)
		gate := self.gate
		switch {
		case strings.HasSuffix(requestUrl, "/sidecar/availability"):
			body, status = self.service, self.serviceStatus
		case strings.HasSuffix(requestUrl, "/network/usage?count=1"):
			body, status = self.usage, self.usageStatus
		default:
			t.Errorf("unexpected get %s", requestUrl)
		}
		self.stateLock.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	if body == "" {
		return nil, &connect.HttpStatusError{StatusCode: status, Status: http.StatusText(status)}
	}
	return []byte(body), nil
}

func (self *testingAccountDeletionStorage) set(set func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set()
}

func testingAccountDeletionUsage(limits string, storedByteCount int64) string {
	return fmt.Sprintf(`{"limits":{%s,"enforced":true},"stored_byte_count":%d,"storage_over":false,"spent":false,"days":[]}`, limits, storedByteCount)
}

func newTestingAccountDeletionStorage(t *testing.T, storage *testingAccountDeletionStorage, byJwt string) *testingAccountDeletion {
	t.Helper()
	return newTestingAccountDeletion(t, &testingAccountDeletionServer{detailsBody: testingAccountDeletionDetails(), storage: storage}, byJwt)
}

// The sentence follows where the plan keeps the store and what we hold, never the plan's name, and what couldn't be read
// says so for both places.
func TestAccountDeletionSaysWhatIsLost(t *testing.T) {
	const community, local, compute, team = `"tier":"free","limits":{"storage":0}`, `"tier":"pro","limits":{"storage":0}`, `"tier":"pro","limits":{"storage":-1}`, `"tier":"team","limits":{"storage":-1}`
	for _, c := range []struct {
		name    string
		storage testingAccountDeletionStorage
		id      string
		export  bool
	}{
		{"a compute plan", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(compute, 0)}, AccountDeletionStorageHosted, false},
		{"a team's limits", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(team, 7)}, AccountDeletionStorageHosted, false},
		{"Community", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(community, 0)}, AccountDeletionStorageOwnDevices, true},
		{"Pro, whose store is local too", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(local, 0)}, AccountDeletionStorageOwnDevices, true},
		{"what a plan that ended left with us", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(community, 42)}, AccountDeletionStorageEither, true},
		{"the same with the sidecar closed since", testingAccountDeletionStorage{service: testingAccountDeletionServiceOff, usage: testingAccountDeletionUsage(community, 42)}, AccountDeletionStorageEither, false},
		{"a compute plan with the sidecar closed since", testingAccountDeletionStorage{service: testingAccountDeletionServiceOff, usage: testingAccountDeletionUsage(compute, 42)}, AccountDeletionStorageHosted, false},
		{"no sidecar", testingAccountDeletionStorage{service: testingAccountDeletionServiceOff, usage: testingAccountDeletionUsage(community, 0)}, AccountDeletionStorageNone, false},
		{"no sidecar, and a server that counts nothing", testingAccountDeletionStorage{service: testingAccountDeletionServiceOff, usageStatus: http.StatusInternalServerError}, AccountDeletionStorageNone, false},
		{"a server from before the sidecar", testingAccountDeletionStorage{serviceStatus: http.StatusNotFound}, AccountDeletionStorageNone, false},
		{"whether there is a sidecar not known", testingAccountDeletionStorage{serviceStatus: http.StatusBadGateway, usage: testingAccountDeletionUsage(community, 0)}, AccountDeletionStorageEither, false},
		{"the storage not known", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usageStatus: http.StatusBadGateway}, AccountDeletionStorageEither, false},
		{"a plan this app doesn't know", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(`"tier":"enterprise","limits":{}`, 0)}, AccountDeletionStorageEither, false},
		{"an answer without what is stored", testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: `{"limits":{` + community + `}}`}, AccountDeletionStorageEither, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fixture := newTestingAccountDeletionStorage(t, &c.storage, testingAccountDeletionNetworkJwt)
			fixture.vc.Start()
			fixture.waitCheckEnded(t)
			snapshot := fixture.vc.GetSnapshot()
			if snapshot.Checking || snapshot.CheckFailed || snapshot.Storage != c.id || snapshot.CanExport != c.export {
				t.Fatalf("read as %+v", snapshot)
			}
			for _, request := range c.storage.requests {
				if !strings.HasSuffix(request, " "+testingAccountDeletionNetworkJwt) {
					t.Fatalf("asked as another: %s", request)
				}
			}
		})
	}
}

// The delete button waits until the sentence stands over it, and no longer than its own time.
func TestAccountDeletionWaitsForWhatIsLost(t *testing.T) {
	gate := make(chan struct{})
	storage := &testingAccountDeletionStorage{
		service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(`"tier":"free","limits":{"storage":0}`, 0), gate: gate,
	}
	fixture := newTestingAccountDeletionStorage(t, storage, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	if snapshot := fixture.vc.GetSnapshot(); !snapshot.Checking || snapshot.Storage != AccountDeletionStorageNone {
		t.Fatalf("read as %+v before an answer", snapshot)
	}
	close(gate)
	fixture.waitCheckEnded(t)
	if snapshot := fixture.vc.GetSnapshot(); snapshot.Checking || snapshot.Storage != AccountDeletionStorageOwnDevices {
		t.Fatalf("read as %+v", snapshot)
	}

	slow := newTestingAccountDeletionStorage(t, &testingAccountDeletionStorage{gate: make(chan struct{})}, testingAccountDeletionNetworkJwt)
	slow.vc.settings.StorageTimeout = 20 * time.Millisecond
	slow.vc.Start()
	slow.waitCheckEnded(t)
	if snapshot := slow.vc.GetSnapshot(); snapshot.Checking || snapshot.CheckFailed || snapshot.Storage != AccountDeletionStorageEither {
		t.Fatalf("no answer read as %+v", snapshot)
	}
}

// What was read stays where a later check can't read it, and not for another sign-in.
func TestAccountDeletionKeepsWhatIsLost(t *testing.T) {
	storage := &testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(`"tier":"free","limits":{"storage":0}`, 0)}
	fixture := newTestingAccountDeletionStorage(t, storage, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	storage.set(func() { storage.service, storage.serviceStatus = "", http.StatusBadGateway })
	fixture.vc.Refresh()
	fixture.waitCheckEnded(t)
	if snapshot := fixture.vc.GetSnapshot(); snapshot.Storage != AccountDeletionStorageOwnDevices || !snapshot.CanExport {
		t.Fatalf("a check that failed left %+v", snapshot)
	}
	fixture.vc.api.SetByJwt(credentialTestNetworkJwt(t, credentialTestOtherNetworkId))
	if snapshot := fixture.vc.GetSnapshot(); snapshot.Storage != AccountDeletionStorageEither || snapshot.CanExport {
		t.Fatalf("another sign-in reads the first one's storage: %+v", snapshot)
	}
}

// From a Team the deletion ends the person's own network, whose storage this sign-in may not read: nothing is asked, and
// the sentence for what isn't known stands.
func TestAccountDeletionFromATeamSaysBoth(t *testing.T) {
	storage := &testingAccountDeletionStorage{service: testingAccountDeletionServiceOn, usage: testingAccountDeletionUsage(`"tier":"free","limits":{"storage":0}`, 0)}
	fixture := newTestingAccountDeletionStorage(t, storage, credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId,
		"user_id":    credentialTestUserId,
		"member_id":  credentialTestKeyClientId,
	}))
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	if snapshot := fixture.vc.GetSnapshot(); snapshot.Storage != AccountDeletionStorageEither || snapshot.CanExport || len(storage.requests) != 0 {
		t.Fatalf("read as %+v after %v", snapshot, storage.requests)
	}
}
