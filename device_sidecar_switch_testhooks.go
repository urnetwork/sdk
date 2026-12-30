//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// The SDK's own forwarding switch in a hosted Go test, and the storage an app's network space has. No app's settings
// reach the switch (setBridgeReleaseGates), which is what NOTICE-8 holds the apps to, so the test turns it as a release
// would.
package sdk

import "testing"

// SetForwardingSwitchForTest turns the device role's Go-only switch on settings a device is then built on. Hosting and
// egress stay off, as they are where forwarding ships alone.
func SetForwardingSwitchForTest(t testing.TB, settings *DeviceLocalSettings, on bool) {
	t.Helper()
	if !testing.Testing() {
		panic("SetForwardingSwitchForTest runs only in a test binary")
	}
	settings.setBridgeReleaseGates(on, false, false)
}

// SetSpaceStorageForTest gives a space built from urls alone the storage directory an app's space has, where the
// device role keeps its posture. Call it before a device is built on the space.
func SetSpaceStorageForTest(t testing.TB, space *NetworkSpace, storagePath string) {
	t.Helper()
	if !testing.Testing() {
		panic("SetSpaceStorageForTest runs only in a test binary")
	}
	space.storagePath = storagePath
}

// SetSpaceSignInForTest gives a space built from urls alone the store that an app keeps its account's sign-in in, which
// says whose a lost or locked sidecar is asked for (sidecarSignedInPerson), and which holds a purchase under way: with
// no place to keep one nothing is sold (sidecar_kept_purchases.go). The store stays the caller's to close.
func SetSpaceSignInForTest(t testing.TB, space *NetworkSpace, state *AsyncLocalState) {
	t.Helper()
	if !testing.Testing() {
		panic("SetSpaceSignInForTest runs only in a test binary")
	}
	if space.asyncLocalState != nil {
		t.Fatal("the network space keeps a sign-in already")
	}
	space.asyncLocalState = state
	space.GetApi().setKeptPurchaseStore(state.localState.keptPurchases())
}

// NewSessionOnlyLocalStateForTest opens the store that Windows' and Linux's app keep in home (local_state_seal.go): once it
// holds a device's client, no sign-in to the account is on the disk. The store is the caller's to close.
func NewSessionOnlyLocalStateForTest(t testing.TB, home string) *AsyncLocalState {
	t.Helper()
	if !testing.Testing() {
		panic("NewSessionOnlyLocalStateForTest runs only in a test binary")
	}
	return newAsyncLocalState(home, newLocalAuthSettings(true, nil))
}
