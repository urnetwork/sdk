package sdk

// The OpenVPN wire fields of a proxy create (connect api/bringyour.yml):
// proxy_config's enable_openvpn and openvpn_transport, and the auth-client
// refusal openvpn_unavailable. TestResidentialLockWireMatchesTheConnectSpec
// finds a field for each name; these pin the types and the omission.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// A create asks for OpenVPN by enable_openvpn and openvpn_transport, and only
// when set, so a proxy without OpenVPN sends the request it sent before.
func TestProxyConfigOpenVpnWireNames(t *testing.T) {
	raw, err := json.Marshal(&ProxyConfig{EnableOpenVpn: true, OpenVpnTransport: "tcp"})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, fields["enable_openvpn"], true)
	connect.AssertEqual(t, fields["openvpn_transport"], "tcp")

	var decoded ProxyConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, decoded.EnableOpenVpn, true)
	connect.AssertEqual(t, decoded.OpenVpnTransport, "tcp")

	for _, config := range []*ProxyConfig{
		DefaultProxyConfig(),
		{EnableWg: true, WgPresharedKey: true},
	} {
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{`"enable_openvpn"`, `"openvpn_transport"`} {
			if strings.Contains(string(raw), name) {
				t.Errorf("a proxy config without OpenVPN sends %s: %s", name, raw)
			}
		}
	}
}

// A create that no proxy host can serve OpenVPN for is refused with its own
// flag, which is neither an upgrade nor a client limit.
func TestAuthNetworkClientErrorDecodesTheOpenVpnRefusal(t *testing.T) {
	var refused AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{"error": {"client_limit_exceeded": false, "openvpn_unavailable": true, "message": "No proxy host can serve OpenVPN right now. Try again in a few minutes."}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Error == nil || !refused.Error.OpenVpnUnavailable || refused.Error.UpgradeRequired || refused.Error.WgPresharedKeyUnavailable {
		t.Fatalf("openvpn refusal = %+v", refused.Error)
	}
	connect.AssertEqual(t, clientLimitPromptForRefusal(refused.Error), ClientLimitPromptNone)
}
