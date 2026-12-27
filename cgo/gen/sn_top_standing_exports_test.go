package main

import (
	"strings"
	"testing"
)

// Both concrete devices open a callable controller. Its standing is data,
// and its listener returns the subscription by which a host can remove it.
func TestSnTopStandingBindingsUseDeviceHandles(t *testing.T) {
	g := testingPreferenceGenerator(t)
	const controller = "SnTopStandingViewController"
	for _, device := range []string{"DeviceLocal", "DeviceRemote"} {
		g.emitType(testingPreferenceType(t, g, device))
		open := testingPreferenceExport(t, g, device, "Open"+controller)
		if want := "uint64_t urnet_" + snake(device) + "_open_sn_top_standing_view_controller(uint64_t self);"; open.cDecl != want {
			t.Errorf("%s opens the controller as %q, want %q", device, open.cDecl, want)
		}
		if result := open.sig.result; result == nil || result.kind != kindHandle ||
			result.named == nil || result.named.Obj().Name() != controller {
			t.Errorf("%s must return the standing controller handle", device)
		}
		if !strings.Contains(open.goCode, "return C.uint64_t(newHandle(r0))") {
			t.Errorf("%s does not retain the controller as an opaque handle", device)
		}
	}

	g.emitType(testingPreferenceType(t, g, controller))
	get := testingPreferenceExport(t, g, controller, "GetStanding")
	if result := get.sig.result; result == nil || result.kind != kindJson ||
		result.named == nil || result.named.Obj().Name() != "SnTopStanding" {
		t.Errorf("GetStanding must return the standing's JSON data, got %q", get.cDecl)
	}
	if g.dataTypes["SnTopStanding"] == nil || g.dataTypes["SnTopSnapshot"] == nil {
		t.Error("the ABI omits the standing or its snapshot data shape")
	}

	add := testingPreferenceExport(t, g, controller, "AddStandingListener")
	if result := add.sig.result; result == nil || result.kind != kindHandle ||
		result.named == nil || result.named.Obj().Name() != "Sub" {
		t.Errorf("AddStandingListener must return a subscription handle, got %q", add.cDecl)
	}
	if len(add.sig.params) != 1 {
		t.Fatalf("AddStandingListener has %d parameters, want one listener", len(add.sig.params))
	}
	callback := add.sig.params[0].cb
	if callback == nil || callback.ifaceName != "SnTopStandingListener" || len(callback.methods) != 1 ||
		callback.methods[0].name != "StandingChanged" ||
		callback.methods[0].typedef != "typedef void (*urnet_sn_top_standing_cb)(void* user_data);" {
		t.Errorf("AddStandingListener must take the standing callback and user data, got %q", add.cDecl)
	}
	wantDeclaration := "uint64_t " + snTopStandingAddListenerCName +
		"(uint64_t self, urnet_sn_top_standing_cb listener_standing_changed, void* listener_user_data, urnet_sn_top_standing_cb release_user_data);"
	if add.cDecl != wantDeclaration {
		t.Errorf("AddStandingListener declares %q, want %q", add.cDecl, wantDeclaration)
	}
	if !strings.Contains(add.goCode, "cAddSnTopStandingListener(self, listener_standing_changed, listener_user_data, release_user_data)") {
		t.Error("AddStandingListener must pass the release hook to the native subscription")
	}

	var wrapper strings.Builder
	g.hppCallable(&wrapper, add, controller)
	for _, want := range []string{
		"URNETWORK_SDK_INLINE Sub SnTopStandingViewController::addStandingListener(SnTopStandingListener listener) const",
		"&detail::retained_sn_top_standing, listener_fn.release()",
		"delete static_cast<SnTopStandingListener*>(user_data)",
	} {
		if !strings.Contains(wrapper.String(), want) {
			t.Errorf("AddStandingListener C++ wrapper is missing %q", want)
		}
	}
	for _, method := range []string{"Refresh", "Start", "Stop", "Close"} {
		_ = testingPreferenceExport(t, g, controller, method)
	}
}
