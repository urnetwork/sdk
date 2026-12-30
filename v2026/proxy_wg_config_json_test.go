package sdk

// The wire names of WireGuard configs with a shared secret, as the server sends
// them: in the create and new config answers, in the list, and in refusals.

import (
	"encoding/json"
	"strings"
	"testing"
)

// A create asks for a secret by wg_preshared_key, and only when set, so an older
// server is sent what it was sent before.
func TestProxyConfigWgPresharedKeyWireName(t *testing.T) {
	encode := func(proxyConfig *ProxyConfig) string {
		b, err := json.Marshal(proxyConfig)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if encoded := encode(&ProxyConfig{EnableWg: true}); strings.Contains(encoded, "wg_preshared_key") {
		t.Errorf("an unasked secret is sent: %s", encoded)
	}
	if encoded := encode(&ProxyConfig{EnableWg: true, WgPresharedKey: true}); !strings.Contains(encoded, `"wg_preshared_key":true`) {
		t.Errorf("the asked secret is not sent: %s", encoded)
	}
}

// The answer that makes a config carries the secret beside the config.
func TestCreateProxyWgConfigResultDecode(t *testing.T) {
	var result CreateProxyWgConfigResult
	if err := json.Unmarshal([]byte(`{
		"wg_config": {
			"wg_proxy_port": 51820,
			"client_private_key": "synthetic-private",
			"client_public_key": "synthetic-public",
			"proxy_public_key": "synthetic-proxy",
			"client_ipv4": "10.66.1.2",
			"config": "[Interface]",
			"preshared_key": "synthetic-secret",
			"has_preshared_key": true
		},
		"previous_expire_time": "2027-01-03T00:00:00Z"
	}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != nil || result.WgConfig == nil || result.WgConfig.PresharedKey != "synthetic-secret" || !result.WgConfig.HasPresharedKey ||
		result.WgConfig.ClientPrivateKey != "synthetic-private" || result.PreviousExpireTime == nil {
		t.Errorf("result = %+v", result)
	}

	var refused CreateProxyWgConfigResult
	if err := json.Unmarshal([]byte(`{"error": {"message": "m", "unavailable": true}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.WgConfig != nil || refused.Error == nil || !refused.Error.Unavailable || refused.Error.RateLimited || refused.Error.UpgradeRequired {
		t.Errorf("refusal = %+v", refused.Error)
	}

	encoded, err := json.Marshal(&CreateProxyWgConfigArgs{RevokePrevious: true})
	if err != nil || !strings.Contains(string(encoded), `"revoke_previous":true`) {
		t.Errorf("args = %s (%v)", encoded, err)
	}
}

// A listed config with a secret shows its public parts; one without is listed
// whole, as before. A refused create says why.
func TestListedWgConfigAndCreateRefusalDecode(t *testing.T) {
	var result AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{"error": {"message": "m", "wg_preshared_key_unavailable": true}}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error == nil || !result.Error.WgPresharedKeyUnavailable || result.Error.UpgradeRequired {
		t.Errorf("refusal = %+v", result.Error)
	}

	var listed ProxyClient
	if err := json.Unmarshal([]byte(`{"wg_config": {
		"wg_proxy_port": 51820,
		"client_private_key": "",
		"client_public_key": "synthetic-public",
		"proxy_public_key": "synthetic-proxy",
		"client_ipv4": "10.66.1.2",
		"config": "",
		"has_preshared_key": true,
		"previous_expire_time": "2027-01-03T00:00:00Z"
	}}`), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.WgConfig == nil || !listed.WgConfig.HasPresharedKey || listed.WgConfig.Config != "" || listed.WgConfig.PreviousExpireTime == nil {
		t.Errorf("listed = %+v", listed.WgConfig)
	}
	var old ProxyClient
	if err := json.Unmarshal([]byte(`{"wg_config": {"config": "[Interface]", "client_private_key": "synthetic-private"}}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.WgConfig.HasPresharedKey || old.WgConfig.PresharedKey != "" || old.WgConfig.Config != "[Interface]" || old.WgConfig.PreviousExpireTime != nil {
		t.Errorf("old = %+v", old.WgConfig)
	}
}
