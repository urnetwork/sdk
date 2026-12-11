package sdk

import (
	"os"
	"testing"
)

// The private extender's save, one rule for every app (owner 2026-12-08: "Fix
// now, through the SDK"). Android and Windows handed every Save to the space
// manager, which makes a new space generation for any value set it is handed,
// so a Save with nothing changed rebuilt the space under the device and the
// screen's controller. Apple and Linux compared first, and the four disagreed
// on a blank address with a secret.

// The root cause, and the save that does not reach it: the manager rebuilds
// the space for an unchanged value set, and SetPrivateExtender with the value
// in force writes nothing.
func TestNetworkSpacePrivateExtenderUnchangedSaveKeepsTheSpace(t *testing.T) {
	storagePath, err := os.MkdirTemp("", "test_private_extender_unchanged")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(storagePath) })

	networkSpaceManager := NewNetworkSpaceManager(storagePath)
	t.Cleanup(networkSpaceManager.Close)
	key := NewNetworkSpaceKey("space.example", "main")
	networkSpace := networkSpaceManager.updateNetworkSpace(key, func(values *NetworkSpaceValues) {
		values.NetExtender = &NetExtender{Ip: "192.0.2.2", Secret: "secret"}
	})

	if networkSpace.SetPrivateExtender(" 192.0.2.2 ", "secret ") {
		t.Fatal("saving the private extender in force reported a change")
	}
	if networkSpaceManager.GetNetworkSpace(key) != networkSpace {
		t.Fatal("saving the private extender in force replaced the space")
	}

	// what the android and windows saves did: the same values, handed to the
	// manager, came back as a new generation of the space
	values := networkSpace.valuesCopy()
	if networkSpaceManager.UpdateNetworkSpaceValues(key, &values) == networkSpace {
		t.Fatal("the manager kept the space for an unchanged value set; a save that skips it guards nothing")
	}
}

// Through the screen's controller: a change is saved in place, an unchanged
// save writes nothing, and a blank address clears the whole value, its secret
// with it.
func TestExtenderViewControllerPrivateExtender(t *testing.T) {
	vc, networkSpace, networkSpaceManager := testExtenderViewController(t)
	key := networkSpace.GetKey()
	assertSpaceKept := func(what string) {
		t.Helper()
		if networkSpaceManager.GetNetworkSpace(key) != networkSpace {
			t.Fatalf("%s replaced the space the controller holds", what)
		}
	}
	assertPrivateExtender := func(what string, ip string, secret string) {
		t.Helper()
		privateExtender := vc.GetPrivateExtender()
		if privateExtender == nil || privateExtender.Ip != ip || privateExtender.Secret != secret {
			t.Fatalf("%s: private extender = %+v, want ip %q secret %q", what, privateExtender, ip, secret)
		}
	}

	assertPrivateExtender("a new space", "", "")
	if networkSpace.GetNetExtender() != nil {
		t.Fatal("a new space has a private extender")
	}

	if !vc.SetPrivateExtender(" 192.0.2.2 ", " secret ") {
		t.Fatal("saving a private extender reported no change")
	}
	assertSpaceKept("saving a private extender")
	assertPrivateExtender("saved", "192.0.2.2", "secret")

	if vc.SetPrivateExtender("192.0.2.2", "secret") {
		t.Fatal("saving the unchanged private extender reported a change")
	}
	assertSpaceKept("saving the unchanged private extender")

	if !vc.SetPrivateExtender("192.0.2.2", "other") {
		t.Fatal("a new secret reported no change")
	}
	assertSpaceKept("a new secret")
	assertPrivateExtender("a new secret", "192.0.2.2", "other")

	// a blank address is no private extender: the value goes, its secret with
	// it, as a reset leaves it
	if !vc.SetPrivateExtender("  ", "other") {
		t.Fatal("clearing the address reported no change")
	}
	assertSpaceKept("clearing the address")
	if networkSpace.GetNetExtender() != nil {
		t.Fatalf("a blank address kept %+v", networkSpace.GetNetExtender())
	}
	assertPrivateExtender("cleared", "", "")

	// clearing what is clear is no change, whatever the secret field holds
	if vc.SetPrivateExtender("", "other") || vc.SetPrivateExtender("", "") {
		t.Fatal("clearing a cleared private extender reported a change")
	}
	assertSpaceKept("clearing a cleared private extender")
}
