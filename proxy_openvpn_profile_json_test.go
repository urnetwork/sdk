package sdk

// The OpenVPN profiles in a proxy's answers (connect api/bringyour.yml
// OpenVpnProfile): the create's proxy_config_result.openvpn_profile, the only
// place a profile's file and keys are shown, and the /network/proxies
// listing's proxy_client.openvpn_profiles. A profile the server sends must
// survive decoding into the sdk's result and the json the result is handed on
// as (the C ABI crosses results as json), field for field. These tests name
// no field of the sdk's, so they read the same against any version of it.

import (
	"encoding/json"
	"reflect"
	"testing"
)

const (
	testOpenVpnProxyClientId     = "019b1a2c-0000-7000-8000-000000000101"
	testOpenVpnProfileId         = "019b1a2c-0000-7000-8000-000000000102"
	testOpenVpnPreviousProfileId = "019b1a2c-0000-7000-8000-000000000103"
)

// A create's answer with an OpenVPN profile, every field set, as the server
// sends it. All values are synthetic.
const testOpenVpnCreateAnswer = `{
	"by_client_jwt": "synthetic-client-jwt",
	"client_id": "` + testOpenVpnProxyClientId + `",
	"proxy_config_result": {
		"keepalive_seconds": 60,
		"client_id": "` + testOpenVpnProxyClientId + `",
		"proxy_host": "proxy.example",
		"auth_token": "synthetic-auth-token",
		"openvpn_profile": {
			"profile_id": "` + testOpenVpnProfileId + `",
			"server_name": "proxy.example",
			"port": 1194,
			"transport": "tcp",
			"create_time": "2026-12-10T16:47:40Z",
			"ovpn": "client\nremote proxy.example 1194\nproto tcp-client\n",
			"ca_cert": "synthetic-ca-cert",
			"client_cert": "synthetic-client-cert",
			"client_key": "synthetic-client-key",
			"tls_crypt_v2_key": "synthetic-tls-crypt-v2-key",
			"verify_x509_name": "synthetic-x509-name",
			"data_cipher": "AES-256-GCM",
			"tls_version_min": "1.3"
		}
	}
}`

// A /network/proxies listing of one proxy with its current profile and the
// one it replaced, public fields only, as the server sends it.
const testOpenVpnProxiesListing = `{
	"clients": [{
		"client_id": "` + testOpenVpnProxyClientId + `",
		"proxy_client": {
			"client_id": "` + testOpenVpnProxyClientId + `",
			"auth_token": "synthetic-auth-token",
			"wg_config": null,
			"openvpn_profiles": [
				{"profile_id": "` + testOpenVpnProfileId + `", "server_name": "proxy.example", "port": 1194, "transport": "tcp", "create_time": "2026-12-10T16:47:40Z"},
				{"profile_id": "` + testOpenVpnPreviousProfileId + `", "server_name": "proxy.example", "port": 1194, "transport": "udp", "create_time": "2026-12-01T09:00:00Z", "expire_time": "2027-01-09T16:47:40Z"}
			]
		},
		"connections": null
	}]
}`

func TestProxyConfigResultKeepsTheOpenVpnProfile(t *testing.T) {
	var result AuthNetworkClientResult
	if err := json.Unmarshal([]byte(testOpenVpnCreateAnswer), &result); err != nil {
		t.Fatal(err)
	}
	if result.ProxyConfigResult == nil {
		t.Fatal("the answer's proxy_config_result was dropped on decode")
	}
	kept, err := json.Marshal(result.ProxyConfigResult)
	if err != nil {
		t.Fatal(err)
	}
	sent := testJsonAt(t, []byte(testOpenVpnCreateAnswer), "proxy_config_result", "openvpn_profile")
	if got := testJsonAt(t, kept, "openvpn_profile"); !reflect.DeepEqual(got, sent) {
		t.Fatalf("the create's openvpn_profile did not survive into the result:\n got %v\nwant %v", got, sent)
	}
}

func TestNetworkProxyListingKeepsTheOpenVpnProfiles(t *testing.T) {
	var result NetworkClientsResult
	if err := json.Unmarshal([]byte(testOpenVpnProxiesListing), &result); err != nil {
		t.Fatal(err)
	}
	if result.Clients == nil || result.Clients.Len() != 1 || result.Clients.Get(0).ProxyClient == nil {
		t.Fatal("the listing's proxy_client was dropped on decode")
	}
	kept, err := json.Marshal(result.Clients.Get(0).ProxyClient)
	if err != nil {
		t.Fatal(err)
	}
	sent := testJsonAt(t, []byte(testOpenVpnProxiesListing), "clients", 0, "proxy_client", "openvpn_profiles")
	if got := testJsonAt(t, kept, "openvpn_profiles"); !reflect.DeepEqual(got, sent) {
		t.Fatalf("the listing's openvpn_profiles did not survive into the result:\n got %v\nwant %v", got, sent)
	}
}

// testJsonAt decodes the json document and walks it by object key and array
// index; nil where the path is missing.
func testJsonAt(t *testing.T, document []byte, path ...any) any {
	t.Helper()
	var node any
	if err := json.Unmarshal(document, &node); err != nil {
		t.Fatal(err)
	}
	for _, step := range path {
		switch step := step.(type) {
		case string:
			object, _ := node.(map[string]any)
			node = object[step]
		case int:
			array, _ := node.([]any)
			if step < 0 || len(array) <= step {
				return nil
			}
			node = array[step]
		default:
			t.Fatalf("a json path step is a key or an index, not %T", step)
		}
	}
	return node
}
