// A connect, disconnect or provide-mode write already inside the sdk when its
// sign-in ends must not save into the next sign-in. These tests hold a real
// DeviceRemote's rpc at a barrier, sign out through the apps' paths or the
// server's, release it, and sign in again on the same space: the next sign-in
// must start disconnected, with nothing of the signed-out account saved, and
// its own writes must stay.
package sdk

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A fake live device over the device rpc. It answers the provide control mode,
// takes the connect controller's writes, and while armed holds the next call
// of one method at a barrier: the rpc a gesture is blocked in.
type testingSignInFenceDevice struct {
	provideControlMode ProvideControlMode
	entered            chan struct{}
	release            chan struct{}
	releaseOnce        sync.Once

	stateLock  sync.Mutex
	holdMethod string
	calls      []string
}

func testingNewSignInFenceDevice(provideControlMode ProvideControlMode) *testingSignInFenceDevice {
	return &testingSignInFenceDevice{
		provideControlMode: provideControlMode,
		entered:            make(chan struct{}),
		release:            make(chan struct{}),
	}
}

// Holds the next call of method until releaseHeld.
func (self *testingSignInFenceDevice) hold(method string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.holdMethod = method
}

func (self *testingSignInFenceDevice) releaseHeld() {
	self.releaseOnce.Do(func() { close(self.release) })
}

func (self *testingSignInFenceDevice) call(method string) {
	held := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, method)
		if method != self.holdMethod {
			return false
		}
		self.holdMethod = ""
		return true
	}()
	if held {
		close(self.entered)
		<-self.release
	}
}

func (self *testingSignInFenceDevice) getCalls() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.calls...)
}

// The gesture's own calls, in order: the control mode reads are the getter's
// reads in the background (device_remote_getter_read.go), which no gesture
// waits on, at any point of the order.
func (self *testingSignInFenceDevice) getGestureCalls() []string {
	gestureCalls := []string{}
	for _, call := range self.getCalls() {
		if call != "GetProvideControlMode" {
			gestureCalls = append(gestureCalls, call)
		}
	}
	return gestureCalls
}

func (self *testingSignInFenceDevice) GetProvideControlMode(_ RpcNoArg, provideControlMode *ProvideControlMode) error {
	self.call("GetProvideControlMode")
	*provideControlMode = self.provideControlMode
	return nil
}

func (self *testingSignInFenceDevice) SetProvideMode(provideMode ProvideMode, _ RpcVoid) error {
	self.call("SetProvideMode")
	return nil
}

func (self *testingSignInFenceDevice) Reconnect(location *DeviceRemoteConnectLocation, _ RpcVoid) error {
	self.call("Reconnect")
	return nil
}

func (self *testingSignInFenceDevice) SetConnectLocation(location *DeviceRemoteConnectLocation, _ RpcVoid) error {
	self.call("SetConnectLocation")
	return nil
}

func (self *testingSignInFenceDevice) SetDefaultLocation(location *DeviceRemoteConnectLocation, _ RpcVoid) error {
	self.call("SetDefaultLocation")
	return nil
}

// A space signed in in the apps' order: the network token, then the client.
func testingNewSignInFenceSpace(t *testing.T) *testingAuthClientShape {
	t.Helper()
	space := testingAuthClientShapeSpace(t)
	space.seedDistinctLogin(t)
	return space
}

type testingSignInFenceCommit chan bool

func (self testingSignInFenceCommit) Complete(success bool) {
	self <- success
}

// The apps' sign-out: the async local state's logout (apple DeviceManager,
// windows and linux SdkHost::Logout).
func testingSignInFenceLogout(t *testing.T, space *testingAuthClientShape) {
	t.Helper()
	committed := make(testingSignInFenceCommit, 1)
	space.networkSpace.GetAsyncLocalState().Logout(committed)
	select {
	case success := <-committed:
		if !success {
			t.Fatal("the logout did not commit")
		}
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatal("the logout did not complete")
	}
}

// The next sign-in on the same space, in the apps' order.
func testingSignInFenceSignInNext(t *testing.T, space *testingAuthClientShape) {
	t.Helper()
	if err := space.localState.SetByJwt(space.adminJwt); err != nil {
		t.Fatal(err)
	}
	if err := space.localState.SetByClientJwt(testingRefreshableJwtWithMarker(t, "sign-in-fence-next")); err != nil {
		t.Fatal(err)
	}
	if space.localState.GetInstanceId() == nil {
		t.Fatal("the next sign-in established no instance")
	}
}

// What a sign-in starts from, read the way the apps read it at sign-in.
func testingSignInFenceSaved(t *testing.T, localState *LocalState) (connectLocation *ConnectLocation, defaultLocation *ConnectLocation, provideModeSaved bool) {
	t.Helper()
	connectRead, err := localState.ReadConnectLocation()
	if err != nil {
		t.Fatal(err)
	}
	defaultRead, err := localState.ReadDefaultLocation()
	if err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(filepath.Join(localState.localStorageDir, ".provide_mode"))
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal(statErr)
	}
	return connectRead.GetLocation(), defaultRead.GetLocation(), statErr == nil
}

// The next sign-in starts disconnected and saved nothing of the signed-out one.
func testingRequireSignInFenceFresh(t *testing.T, localState *LocalState) {
	t.Helper()
	connectLocation, defaultLocation, provideModeSaved := testingSignInFenceSaved(t, localState)
	if connectLocation != nil {
		t.Errorf("the next sign-in starts connected to the signed-out account's %q", connectLocation.Name)
	}
	if defaultLocation != nil {
		t.Errorf("the next sign-in starts with the signed-out account's default %q", defaultLocation.Name)
	}
	if provideModeSaved || localState.GetProvideMode() != ProvideModeNone {
		t.Errorf("the next sign-in starts with the signed-out account's provide mode %d", localState.GetProvideMode())
	}
}

// The apps' own writes of the same records (a provider list's save after its
// connect, listener mirrors, a provide control mode saved after the device
// call) carry no sign-in. They are dropped from a sign-out until the next
// sign-in stores its credential, and saved again after it.
func TestLocalStateAccountSettersDroppedWhileSignedOut(t *testing.T) {
	space := testingNewSignInFenceSpace(t)
	localState := space.localState
	location := testingConnectStateLocation("late app write")
	write := func() {
		for _, err := range []error{
			localState.SetConnectLocation(location),
			localState.SetDefaultLocation(location),
			localState.SetProvideMode(ProvideModePublic),
			localState.SetProvideControlMode(ProvideControlModeAlways),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	testingSignInFenceLogout(t, space)
	write()
	testingSignInFenceSignInNext(t, space)
	testingRequireSignInFenceFresh(t, localState)
	if localState.GetProvideControlMode() != ProvideControlModeNever {
		t.Fatalf("a late write set the next sign-in's provide control mode to %s", localState.GetProvideControlMode())
	}

	write()
	connectLocation, defaultLocation, _ := testingSignInFenceSaved(t, localState)
	if connectLocation == nil || defaultLocation == nil || localState.GetProvideMode() != ProvideModePublic ||
		localState.GetProvideControlMode() != ProvideControlModeAlways {
		t.Fatal("the next sign-in's own writes were dropped")
	}
}

// The app's connect location mirror (android DeviceManager): saves each
// change with the plain setter, and while armed holds its first call.
type testingSignInFenceMirror struct {
	localState *LocalState
	armed      atomic.Bool
	once       sync.Once
	entered    chan struct{}
	release    chan struct{}
}

func (self *testingSignInFenceMirror) ConnectLocationChanged(location *ConnectLocation) {
	first := false
	if self.armed.Load() {
		self.once.Do(func() { first = true })
	}
	if first {
		close(self.entered)
		<-self.release
	}
	_ = self.localState.SetConnectLocation(location)
	_ = self.localState.SetProvideMode(ProvideModePublic)
}
