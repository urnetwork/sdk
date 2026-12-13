package sdk

// The OpenVPN wire fields of a hosted proxy (connect api/bringyour.yml):
// proxy_config's enable_openvpn and openvpn_transport, the auth-client refusal
// openvpn_unavailable, the create's openvpn_profile and the /network/proxies
// listing's openvpn_profiles. TestResidentialLockWireMatchesTheConnectSpec
// finds a field for each request and refusal name, and
// TestOpenVpnWireMatchesTheConnectSpec does the same for the profiles and the
// transports; the others pin the types, the values and the omission.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/urnetwork/connect"
)

// A create asks for OpenVPN by enable_openvpn and openvpn_transport, and only
// when set, so a proxy without OpenVPN sends the request it sent before.
func TestProxyConfigOpenVpnWireNames(t *testing.T) {
	raw, err := json.Marshal(&ProxyConfig{EnableOpenVpn: true, OpenVpnTransport: ProxyOpenVpnTransportTcp})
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
	connect.AssertEqual(t, decoded.OpenVpnTransport, ProxyOpenVpnTransportTcp)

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

// The create's profile reads field by field, the listing's profiles read their
// public fields with the current one first, and a proxy without OpenVPN has
// neither and encodes neither.
func TestOpenVpnProfileWireNames(t *testing.T) {
	var created AuthNetworkClientResult
	if err := json.Unmarshal([]byte(testOpenVpnCreateAnswer), &created); err != nil {
		t.Fatal(err)
	}
	if created.ProxyConfigResult == nil || created.ProxyConfigResult.OpenVpnProfile == nil {
		t.Fatalf("the create's openvpn_profile was dropped on decode: %+v", created.ProxyConfigResult)
	}
	profile := created.ProxyConfigResult.OpenVpnProfile
	connect.AssertEqual(t, profile.ProfileId.String(), testOpenVpnProfileId)
	connect.AssertEqual(t, profile.ServerName, "proxy.example")
	connect.AssertEqual(t, profile.Port, 1194)
	connect.AssertEqual(t, profile.Transport, ProxyOpenVpnTransportTcp)
	connect.AssertEqual(t, profile.CreateTime.UnixMilli(), time.Date(2026, 12, 10, 16, 47, 40, 0, time.UTC).UnixMilli())
	if profile.ExpireTime != nil {
		t.Errorf("a current profile has an expire time: %v", profile.ExpireTime)
	}
	for _, c := range []struct {
		value    string
		expected string
	}{
		{profile.Ovpn, "client\nremote proxy.example 1194\nproto tcp-client\n"},
		{profile.CaCert, "synthetic-ca-cert"},
		{profile.ClientCert, "synthetic-client-cert"},
		{profile.ClientKey, "synthetic-client-key"},
		{profile.TlsCryptV2Key, "synthetic-tls-crypt-v2-key"},
		{profile.VerifyX509Name, "synthetic-x509-name"},
		{profile.DataCipher, "AES-256-GCM"},
		{profile.TlsVersionMin, "1.3"},
	} {
		connect.AssertEqual(t, c.value, c.expected)
	}

	var listing NetworkClientsResult
	if err := json.Unmarshal([]byte(testOpenVpnProxiesListing), &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Clients == nil || listing.Clients.Len() != 1 || listing.Clients.Get(0).ProxyClient == nil {
		t.Fatal("the listing's proxy_client was dropped on decode")
	}
	profiles := listing.Clients.Get(0).ProxyClient.OpenVpnProfiles
	if profiles == nil || profiles.Len() != 2 {
		t.Fatalf("the listing's openvpn_profiles = %v", profiles)
	}
	current := profiles.Get(0)
	connect.AssertEqual(t, current.ProfileId.String(), testOpenVpnProfileId)
	connect.AssertEqual(t, current.Transport, ProxyOpenVpnTransportTcp)
	if current.ExpireTime != nil || current.Ovpn != "" || current.ClientKey != "" || current.TlsCryptV2Key != "" {
		t.Errorf("the listing's current profile = %+v", current)
	}
	previous := profiles.Get(1)
	connect.AssertEqual(t, previous.ProfileId.String(), testOpenVpnPreviousProfileId)
	connect.AssertEqual(t, previous.Transport, ProxyOpenVpnTransportUdp)
	if previous.ExpireTime == nil || previous.ExpireTime.UnixMilli() != time.Date(2027, 1, 9, 16, 47, 40, 0, time.UTC).UnixMilli() {
		t.Errorf("the replaced profile's expire time = %v", previous.ExpireTime)
	}

	var plain AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{"proxy_config_result": {"keepalive_seconds": 60, "client_id": "`+testOpenVpnProxyClientId+`"}}`), &plain); err != nil {
		t.Fatal(err)
	}
	if plain.ProxyConfigResult == nil || plain.ProxyConfigResult.OpenVpnProfile != nil {
		t.Fatalf("a create without OpenVPN = %+v", plain.ProxyConfigResult)
	}
	for _, c := range []struct {
		value any
		name  string
	}{
		{plain.ProxyConfigResult, `"openvpn_profile"`},
		{&ProxyClient{}, `"openvpn_profiles"`},
	} {
		raw, err := json.Marshal(c.value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), c.name) {
			t.Errorf("a proxy without OpenVPN encodes %s: %s", c.name, raw)
		}
	}
}

// Reads the connect spec beside the sdk read-only, as
// TestResidentialLockWireMatchesTheConnectSpec does. Without one it skips with
// a note on stderr, so the skip is never silent.
func TestOpenVpnWireMatchesTheConnectSpec(t *testing.T) {
	specPath := filepath.Join("..", "connect", "api", "bringyour.yml")
	specBytes, err := os.ReadFile(specPath)
	if err != nil {
		message := fmt.Sprintf("the OpenVPN spec check needs connect beside the sdk (%s): %s", specPath, err)
		fmt.Fprintf(os.Stderr, "NOTE: %s; skipping (check out ../connect to run it)\n", message)
		t.Skip(message)
	}
	var spec map[string]any
	if err := yaml.Unmarshal(specBytes, &spec); err != nil {
		t.Fatal(err)
	}
	schemas := testSpecMap(t, spec, "components", "schemas")

	// every field of the spec's profile has its sdk field
	openVpnProfile := testSpecMap(t, schemas, "OpenVpnProfile", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[OpenVpnProfile](), testSpecKeys(openVpnProfile))

	// the listing's profiles, and the create's profile in the part of
	// proxy_config_result's allOf that is its own
	testSpecMap(t, schemas, "ProxyClient", "properties", "openvpn_profiles")
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyClient](), []string{"openvpn_profiles"})
	createProfile := false
	allOf, _ := testSpecMap(t, schemas, "AuthNetworkClientResult", "properties", "proxy_config_result")["allOf"].([]any)
	for _, part := range allOf {
		partMap, _ := part.(map[string]any)
		properties, _ := partMap["properties"].(map[string]any)
		if _, ok := properties["openvpn_profile"]; ok {
			createProfile = true
		}
	}
	if !createProfile {
		t.Errorf("the spec's proxy_config_result has no openvpn_profile")
	}
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyConfigResult](), []string{"openvpn_profile"})

	// the request's and the profile's transports are exactly the sdk's values
	sdkTransports := slices.Sorted(slices.Values([]string{ProxyOpenVpnTransportUdp, ProxyOpenVpnTransportTcp}))
	proxyConfig := testSpecMap(t, schemas, "AuthNetworkClientArgs", "properties", "proxy_config", "properties")
	for _, property := range []map[string]any{
		testSpecMap(t, proxyConfig, "openvpn_transport"),
		testSpecMap(t, openVpnProfile, "transport"),
	} {
		enum, _ := property["enum"].([]any)
		specTransports := []string{}
		for _, value := range enum {
			if transport, ok := value.(string); ok {
				specTransports = append(specTransports, transport)
			}
		}
		slices.Sort(specTransports)
		if !slices.Equal(specTransports, sdkTransports) {
			t.Errorf("the spec's transports %v are not the sdk's %v", specTransports, sdkTransports)
		}
	}
}
