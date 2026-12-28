package sdk

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A synthetic reality public key: 32 bytes, base64url.
var testVlessPublicKey = connect.EncodeVlessPublicKey(bytes.Repeat([]byte{0x24}, 32))

const testVlessId = "5783a3e7-e373-51cd-8642-c83782b807c5"

func testVlessSettings() *VlessSettings {
	return &VlessSettings{
		Enabled:     true,
		Name:        "home",
		Address:     "203.0.113.20",
		Port:        443,
		Id:          testVlessId,
		Flow:        connect.VlessFlowVision,
		Network:     connect.VlessNetworkTcp,
		Security:    connect.VlessSecurityReality,
		ServerName:  "www.cover.example",
		Fingerprint: "chrome",
		PublicKey:   testVlessPublicKey,
		ShortId:     "0123abcd",
	}
}

// The settings ride the space's json, and a space without them writes none.
func TestVlessSettingsJson(t *testing.T) {
	values := NetworkSpaceValues{Vless: testVlessSettings()}
	encoded, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"vless":{"enabled":true`) {
		t.Fatalf("json = %s", encoded)
	}
	var decoded NetworkSpaceValues
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Vless == nil || *decoded.Vless != *testVlessSettings() {
		t.Fatalf("decoded = %+v", decoded.Vless)
	}
	empty, err := json.Marshal(NetworkSpaceValues{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), "vless") {
		t.Fatalf("a space without VLESS wrote %s", empty)
	}
}

// Saving an unchanged form stops before the manager, and writes and reports
// nothing.
func TestNetworkSpaceSetVlessSettingsUnchanged(t *testing.T) {
	networkSpaceManager := NewNetworkSpaceManagerNoStorage()
	t.Cleanup(networkSpaceManager.Close)
	key := NewNetworkSpaceKey("space.example", "main")
	networkSpace := networkSpaceManager.updateNetworkSpace(key, func(values *NetworkSpaceValues) {
		values.Vless = testVlessSettings()
	})
	if networkSpace.updateInPlaceValues(func(values *NetworkSpaceValues) {
		values.Vless = testVlessSettings()
	}) {
		t.Fatal("an unchanged form reported a change")
	}
	if networkSpaceManager.GetNetworkSpace(key) != networkSpace {
		t.Fatal("an unchanged form replaced the space")
	}
}

// A VLESS change alone is an in-place change; together with a value that
// needs a rebuild it is not.
func TestOnlyInPlaceValuesChangedIncludesVless(t *testing.T) {
	key := NewNetworkSpaceKey("space.example", "main")
	previous := NetworkSpaceValues{ApiUrl: "https://api.space.example"}
	next := previous
	next.Vless = testVlessSettings()
	if !onlyInPlaceValuesChanged(key, &previous, &next) {
		t.Fatal("a VLESS change alone must apply in place")
	}
	rebuilt := next
	rebuilt.ApiUrl = "https://api2.space.example"
	if onlyInPlaceValuesChanged(key, &previous, &rebuilt) {
		t.Fatal("a VLESS change with an api change must rebuild")
	}
	if onlyInPlaceValuesChanged(key, &previous, &previous) {
		t.Fatal("no change is not an in-place change")
	}
}
