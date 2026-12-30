//go:build sidecar_testhooks && !android && !ios && !sdk_mobile_bind && !ios_extension && !sidecar_http && !js

// Who is signed in to the space of an app that a hosted test runs.
package sdk

import "testing"

// SignSpaceInForTest gives a space built from urls alone the local state an app's space has, signed in as byJwt's
// person: an app over it knows whose sidecar it may recover or start over, and its pages write a payment down there
// before they send it. Call it before anything opens on the space, which owns the state from then on.
func SignSpaceInForTest(t testing.TB, space *NetworkSpace, storagePath string, byJwt string) {
	t.Helper()
	if !testing.Testing() {
		panic("SignSpaceInForTest runs only in a test binary")
	}
	if space.asyncLocalState != nil {
		t.Fatal("the network space keeps a sign-in already")
	}
	state := NewAsyncLocalState(storagePath)
	if err := state.GetLocalState().SetByJwt(byJwt); err != nil {
		state.Close()
		t.Fatalf("sign the network space in: %v", err)
	}
	space.asyncLocalState = state
	space.api.setKeptPurchaseStore(state.localState.keptPurchases())
}
