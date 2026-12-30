// A device start reads the stored sign-in, builds the device without the auth
// locks and publishes it only if the sign-in is still the one it read. A
// renewal of the network token in between continues that sign-in; a sign-in or
// a sign-out ends it.
package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect/v2026"
)

// An app that starts signed in, its network token due for renewal, and a
// device start that has read the stored sign-in and not published yet.
type renewalDuringStart struct {
	*renewalTestApi
	home       string
	localState *LocalState
	networkJwt string
	clientJwt  string
	owner      *deviceAuthPublicationGate
	prepared   *deviceAuthStartup
	// the renewal the app's api sent, not answered yet
	request renewalTestRequest
}

func newRenewalDuringStart(t *testing.T) *renewalDuringStart {
	t.Helper()
	day := 24 * time.Hour
	self := &renewalDuringStart{
		renewalTestApi: newRenewalTestApi(t),
		home:           t.TempDir(),
		networkJwt:     renewalTestNetworkJwt(t, renewalTestBaseTime.Add(-20*day), renewalTestBaseTime.Add(10*day), "sign-in"),
		clientJwt:      credentialTestClientJwt(t, credentialTestNetworkId, "device"),
		owner:          newDeviceAuthPublicationGate(),
	}
	self.localState = newRenewalTestLocalState(t, self.home, self.networkJwt, self.clientJwt)
	self.api.SetByJwt(self.networkJwt)
	self.api.SetNetworkCredentialStore(self.localState)
	self.request = self.transport.takeRenewal(t, self.networkJwt)
	prepared, err := self.api.prepareDeviceAuth(
		self.localState, self.clientJwt, self.localState.GetInstanceId(), time.Now(), self.owner)
	if err != nil {
		t.Fatal(err)
	}
	self.prepared = prepared
	return self
}

// The LocalState of another process of the app, over the same storage.
func (self *renewalDuringStart) otherProcess(t *testing.T) *LocalState {
	t.Helper()
	localState := newLocalState(context.Background(), self.home)
	t.Cleanup(localState.Close)
	return localState
}

func requireRenewalStored(t *testing.T, localState *LocalState, previousByJwt string, byJwt string) {
	t.Helper()
	if _, accepted, err := localState.replaceNetworkByJwt(previousByJwt, byJwt); err != nil || !accepted {
		t.Fatalf("the renewal was not stored: accepted=%t err=%v", accepted, err)
	}
}

// The app's api stores its renewal while the device is built: the start goes
// on, and the device and the api have the renewed token.
func TestDeviceStartGoesOnOverARenewal(t *testing.T) {
	s := newRenewalDuringStart(t)
	instanceId := s.localState.GetInstanceId().String()
	renewedJwt := renewalTestRenewedJwt(t, s.clock.Now(), "renewed")
	s.request.answer(renewalTestReplyJwt(renewedJwt))
	s.requireRenewed(t)
	connect.AssertEqual(t, s.localState.GetByJwt(), renewedJwt)

	if err := s.api.setDeviceByJwt(s.prepared, s.owner, connect.DefaultLogger()); err != nil {
		t.Fatalf("a renewal ended the device's start: %s", err)
	}
	connect.AssertEqual(t, s.api.GetByJwt(), s.clientJwt)
	connect.AssertEqual(t, s.api.networkCredential(), renewedJwt)
	connect.AssertEqual(t, s.localState.GetByJwt(), renewedJwt)
	connect.AssertEqual(t, s.localState.GetByClientJwt(), s.clientJwt)
	connect.AssertEqual(t, s.localState.GetInstanceId().String(), instanceId)
	s.requireNoLogout(t)
	// renewed again at its next point, in the same store
	s.clock.requireArmed(t, 15*24*time.Hour)
}

// Every other change of the stored sign-in ends the start, with a renewal
// before it or not, and stays as it was stored.
func TestDeviceStartEndsWithItsSignIn(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(t *testing.T, s *renewalDuringStart) error
	}{
		{"an equal sign-in after a renewal", func(t *testing.T, s *renewalDuringStart) error {
			renewedJwt := renewalTestRenewedJwt(t, s.clock.Now(), "renewed")
			requireRenewalStored(t, s.localState, s.networkJwt, renewedJwt)
			return s.localState.SetByJwt(renewedJwt)
		}},
		{"a sign-out after a renewal", func(t *testing.T, s *renewalDuringStart) error {
			requireRenewalStored(t, s.localState, s.networkJwt, renewalTestRenewedJwt(t, s.clock.Now(), "renewed"))
			return s.localState.Logout()
		}},
		{"a sign-in of the same account in another process", func(t *testing.T, s *renewalDuringStart) error {
			other := s.otherProcess(t)
			if err := other.SetByJwt(renewalTestRenewedJwt(t, s.clock.Now(), "sign-in again")); err != nil {
				return err
			}
			return other.SetByClientJwt(credentialTestClientJwt(t, credentialTestNetworkId, "device again"))
		}},
		{"another process's renewal after a renewal", func(t *testing.T, s *renewalDuringStart) error {
			renewedJwt := renewalTestRenewedJwt(t, s.clock.Now(), "renewed")
			requireRenewalStored(t, s.localState, s.networkJwt, renewedJwt)
			requireRenewalStored(t, s.otherProcess(t), renewedJwt, renewalTestRenewedJwt(t, s.clock.Now(), "renewed elsewhere"))
			return nil
		}},
		{"another account's token in another process after a renewal", func(t *testing.T, s *renewalDuringStart) error {
			renewedJwt := renewalTestRenewedJwt(t, s.clock.Now(), "renewed")
			requireRenewalStored(t, s.localState, s.networkJwt, renewedJwt)
			requireRenewalStored(t, s.otherProcess(t), renewedJwt, renewalTestJwt(t, gojwt.MapClaims{
				"network_id": NewId().String(),
				"user_id":    NewId().String(),
				"iat":        s.clock.Now().Unix(),
			}))
			return nil
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newRenewalDuringStart(t)
			if err := c.change(t, s); err != nil {
				t.Fatal(err)
			}
			stored, err := s.localState.loadAuthState()
			if err != nil {
				t.Fatal(err)
			}

			if err := s.api.setDeviceByJwt(s.prepared, s.owner, connect.DefaultLogger()); err == nil {
				t.Error("the device was published over another sign-in")
			}
			after, err := s.localState.loadAuthState()
			if err != nil {
				t.Fatal(err)
			}
			connect.AssertEqual(t, after, stored)
			connect.AssertEqual(t, s.api.GetByJwt(), s.networkJwt)
		})
	}
}

// The devices the apps build, each held between its read and its publication
// while the network token is renewed.
func TestDeviceConstructorsGoOnOverARenewal(t *testing.T) {
	for _, c := range []struct {
		name   string
		remote bool
	}{
		{"local", false},
		{"remote", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fixture := testingAuthClientShapeSpace(t)
			fixture.initialJwt = testingStartupClientJwt(t, "renewed-during-start", nil)
			fixture.seedDistinctLogin(t)
			fixture.api.SetByJwt(fixture.initialJwt)
			renewedJwt := testingJwt(map[string]any{
				"user_id":      "00000000-0000-0000-0000-000000000003",
				"network_id":   "00000000-0000-0000-0000-000000000004",
				"network_name": "client-shapes-test",
				"iat":          time.Now().Unix(),
				"exp":          time.Now().Add(30 * 24 * time.Hour).Unix(),
			})
			renewed := sync.OnceFunc(func() {
				requireRenewalStored(t, fixture.localState, fixture.adminJwt, renewedJwt)
			})
			// on the constructor's own goroutine, which is this one
			fixture.localState.testingAfterDeviceAuthPrepare = func(*deviceAuthPublicationGate) {
				renewed()
			}

			built := testingBuildReservedDevice(fixture, c.remote)
			if built.local != nil {
				defer built.local.CloseAndWait(context.Background())
			}
			if built.remote != nil {
				defer built.remote.CloseAndWait(context.Background())
			}
			if built.err != nil {
				t.Fatalf("a renewal ended the device's start: %s", built.err)
			}
			connect.AssertEqual(t, fixture.localState.GetByJwt(), renewedJwt)
			connect.AssertEqual(t, fixture.api.networkCredential(), renewedJwt)
			connect.AssertEqual(t, fixture.localState.GetByClientJwt(), fixture.initialJwt)
		})
	}
}
