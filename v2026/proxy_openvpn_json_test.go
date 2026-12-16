package sdk

// The wire models of OpenVPN proxies (connect api/bringyour.yml, server
// proxy/OPENVPN.md): proxy_config's enable_openvpn and openvpn_transport, the
// create's openvpn_unavailable refusal, the profile in the create's answer and
// in a new profile's, the listing's public fields, and the revoke. Each json
// name is pinned here, and TestOpenVpnWireMatchesTheConnectSpec reads the spec
// beside the sdk, so a field or value the spec gains without the sdk fails
// there.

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

	"github.com/urnetwork/connect/v2026"
)

const (
	testOpenVpnClientId          = "0193d6b0-0000-7000-8000-000000000001"
	testOpenVpnProfileId         = "0193d6b4-0000-7000-8000-000000000002"
	testOpenVpnReplacedProfileId = "0193d6b2-0000-7000-8000-000000000003"
	// a proxy without OpenVPN
	testOpenVpnHttpClientId = "0193d6b0-0000-7000-8000-000000000004"
)

// A profile as the answer that makes it holds it: every field.
const testOpenVpnProfileJson = `{
	"profile_id": "` + testOpenVpnProfileId + `",
	"server_name": "by-us-fmt-5-edge-1.bringyour.com",
	"port": 7134,
	"transport": "tcp",
	"create_time": "2026-12-10T18:22:05.123456Z",
	"ovpn": "# URnetwork OpenVPN profile",
	"ca_cert": "synthetic-ca",
	"client_cert": "synthetic-cert",
	"client_key": "synthetic-key",
	"tls_crypt_v2_key": "synthetic-tls-crypt-v2",
	"verify_x509_name": "urnetwork-openvpn",
	"data_cipher": "AES-256-GCM",
	"tls_version_min": "1.3"
}`

func testAssertFullOpenVpnProfile(t *testing.T, profile *OpenVpnProfile) {
	t.Helper()
	if profile == nil {
		t.Fatal("the profile was dropped on decode")
	}
	connect.AssertEqual(t, profile.ProfileId.String(), testOpenVpnProfileId)
	connect.AssertEqual(t, profile.ServerName, "by-us-fmt-5-edge-1.bringyour.com")
	connect.AssertEqual(t, profile.Port, 7134)
	connect.AssertEqual(t, profile.Transport, OpenVpnTransportTcp)
	if profile.CreateTime == nil || profile.ExpireTime != nil {
		t.Errorf("create_time = %v, expire_time = %v; want a create time and no expiry", profile.CreateTime, profile.ExpireTime)
	}
	connect.AssertEqual(t, profile.Ovpn, "# URnetwork OpenVPN profile")
	connect.AssertEqual(t, profile.CaCert, "synthetic-ca")
	connect.AssertEqual(t, profile.ClientCert, "synthetic-cert")
	connect.AssertEqual(t, profile.ClientKey, "synthetic-key")
	connect.AssertEqual(t, profile.TlsCryptV2Key, "synthetic-tls-crypt-v2")
	connect.AssertEqual(t, profile.VerifyX509Name, "urnetwork-openvpn")
	connect.AssertEqual(t, profile.DataCipher, "AES-256-GCM")
	connect.AssertEqual(t, profile.TlsVersionMin, "1.3")
}

// A create asks for OpenVPN by enable_openvpn and openvpn_transport, and only
// when set, so an older server is sent what it was sent before.
func TestProxyConfigOpenVpnWireNames(t *testing.T) {
	encode := func(proxyConfig *ProxyConfig) string {
		b, err := json.Marshal(proxyConfig)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if encoded := encode(DefaultProxyConfig()); strings.Contains(encoded, "openvpn") {
		t.Errorf("an unasked OpenVPN leg is sent: %s", encoded)
	}
	encoded := encode(&ProxyConfig{EnableOpenVpn: true, OpenVpnTransport: OpenVpnTransportTcp})
	if !strings.Contains(encoded, `"enable_openvpn":true`) || !strings.Contains(encoded, `"openvpn_transport":"tcp"`) {
		t.Errorf("the asked OpenVPN leg is not sent: %s", encoded)
	}
	if encoded := encode(&ProxyConfig{EnableOpenVpn: true}); strings.Contains(encoded, "openvpn_transport") {
		t.Errorf("an unasked transport is sent, rather than the server's default: %s", encoded)
	}
}

// The create's answer holds the new proxy's profile with every field, and a
// create no proxy host can serve is refused with openvpn_unavailable.
func TestAuthNetworkClientResultDecodesTheOpenVpnProfile(t *testing.T) {
	var result AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{
		"by_client_jwt": "synthetic",
		"client_id": "`+testOpenVpnClientId+`",
		"proxy_config_result": {
			"keepalive_seconds": 0,
			"client_id": "`+testOpenVpnClientId+`",
			"proxy_host": "by-us-fmt-5-edge-1.bringyour.com",
			"wg_config": null,
			"openvpn_profile": `+testOpenVpnProfileJson+`
		}
	}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != nil || result.ProxyConfigResult == nil {
		t.Fatalf("result = %+v", result)
	}
	if result.ProxyConfigResult.WgConfig != nil {
		t.Errorf("an OpenVPN proxy decoded a WireGuard leg: %+v", result.ProxyConfigResult.WgConfig)
	}
	testAssertFullOpenVpnProfile(t, result.ProxyConfigResult.OpenVpnProfile)

	var refused AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{"error": {"client_limit_exceeded": false, "openvpn_unavailable": true, "message": "No proxy host can serve OpenVPN right now. Try again in a few minutes."}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Error == nil || !refused.Error.OpenVpnUnavailable || refused.Error.UpgradeRequired || refused.Error.WgPresharedKeyUnavailable {
		t.Errorf("refusal = %+v", refused.Error)
	}
}

// A new profile is asked for with client_id, transport and revoke_previous; its
// answer holds the profile with every field and when the one used until now
// stops, and a refusal says why.
func TestCreateProxyOpenVpnProfileWireNames(t *testing.T) {
	clientId, err := ParseId(testOpenVpnClientId)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(&CreateProxyOpenVpnProfileArgs{ClientId: clientId, Transport: OpenVpnTransportTcp, RevokePrevious: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"client_id":"` + testOpenVpnClientId + `"`, `"transport":"tcp"`, `"revoke_previous":true`} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("args = %s, want %s", encoded, want)
		}
	}
	// an absent transport keeps the transport of the profile used until now
	encoded, err = json.Marshal(&CreateProxyOpenVpnProfileArgs{ClientId: clientId})
	if err != nil || strings.Contains(string(encoded), "transport") || strings.Contains(string(encoded), "revoke_previous") {
		t.Errorf("args = %s (%v), want only the client id", encoded, err)
	}

	var result CreateProxyOpenVpnProfileResult
	if err := json.Unmarshal([]byte(`{
		"openvpn_profile": `+testOpenVpnProfileJson+`,
		"previous_expire_time": "2027-01-09T18:22:05.123456Z"
	}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != nil || result.PreviousExpireTime == nil {
		t.Errorf("result = %+v", result)
	}
	testAssertFullOpenVpnProfile(t, result.OpenVpnProfile)

	for _, c := range []struct {
		raw   string
		check func(*CreateProxyOpenVpnProfileError) bool
	}{
		{`{"error": {"rate_limited": true, "message": "m"}}`, func(e *CreateProxyOpenVpnProfileError) bool {
			return e.RateLimited && !e.UpgradeRequired && !e.Unavailable
		}},
		{`{"error": {"upgrade_required": true, "message": "m"}}`, func(e *CreateProxyOpenVpnProfileError) bool {
			return !e.RateLimited && e.UpgradeRequired && !e.Unavailable
		}},
		{`{"error": {"unavailable": true, "message": "m"}}`, func(e *CreateProxyOpenVpnProfileError) bool {
			return !e.RateLimited && !e.UpgradeRequired && e.Unavailable
		}},
		{`{"error": {"message": "This proxy has WireGuard. A proxy carries WireGuard or OpenVPN, not both."}}`, func(e *CreateProxyOpenVpnProfileError) bool {
			return !e.RateLimited && !e.UpgradeRequired && !e.Unavailable && strings.HasPrefix(e.Message, "This proxy has WireGuard.")
		}},
	} {
		var refused CreateProxyOpenVpnProfileResult
		if err := json.Unmarshal([]byte(c.raw), &refused); err != nil {
			t.Fatal(err)
		}
		if refused.OpenVpnProfile != nil || refused.Error == nil || !c.check(refused.Error) {
			t.Errorf("%s decoded as %+v", c.raw, refused.Error)
		}
	}
}

// A revoke names the proxy and, to revoke only one, its profile; its answer
// lists the profiles it revoked.
func TestRevokeProxyOpenVpnProfilesWireNames(t *testing.T) {
	clientId, err := ParseId(testOpenVpnClientId)
	if err != nil {
		t.Fatal(err)
	}
	profileId, err := ParseId(testOpenVpnProfileId)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(&RevokeProxyOpenVpnProfilesArgs{ClientId: clientId, ProfileId: profileId})
	if err != nil || !strings.Contains(string(encoded), `"client_id":"`+testOpenVpnClientId+`"`) || !strings.Contains(string(encoded), `"profile_id":"`+testOpenVpnProfileId+`"`) {
		t.Errorf("args = %s (%v)", encoded, err)
	}
	// without a profile id, every profile of the proxy is revoked
	encoded, err = json.Marshal(&RevokeProxyOpenVpnProfilesArgs{ClientId: clientId})
	if err != nil || strings.Contains(string(encoded), "profile_id") {
		t.Errorf("args = %s (%v), want no profile id", encoded, err)
	}

	var result RevokeProxyOpenVpnProfilesResult
	if err := json.Unmarshal([]byte(`{"revoked_profile_ids": ["`+testOpenVpnProfileId+`", "`+testOpenVpnReplacedProfileId+`"]}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != nil || result.RevokedProfileIds == nil || result.RevokedProfileIds.Len() != 2 {
		t.Fatalf("result = %+v", result)
	}
	connect.AssertEqual(t, result.RevokedProfileIds.Get(0).String(), testOpenVpnProfileId)
	connect.AssertEqual(t, result.RevokedProfileIds.Get(1).String(), testOpenVpnReplacedProfileId)

	var refused RevokeProxyOpenVpnProfilesResult
	if err := json.Unmarshal([]byte(`{"revoked_profile_ids": [], "error": {"message": "Not an OpenVPN profile of this proxy."}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Error == nil || refused.Error.Message != "Not an OpenVPN profile of this proxy." || refused.RevokedProfileIds.Len() != 0 {
		t.Errorf("refusal = %+v", refused)
	}
}

// The /network/proxies listing holds each proxy's live profiles, the current
// one first, with their public fields only; a replaced profile says when it
// stops. A proxy without OpenVPN has none.
func TestNetworkProxyListingDecodesTheOpenVpnProfiles(t *testing.T) {
	raw := `{
		"clients": [{
			"client_id": "` + testOpenVpnClientId + `",
			"proxy_client": {
				"client_id": "` + testOpenVpnClientId + `",
				"proxy_host": "by-us-fmt-5-edge-1.bringyour.com",
				"wg_config": null,
				"openvpn_profiles": [
					{"profile_id": "` + testOpenVpnProfileId + `", "server_name": "by-us-fmt-5-edge-1.bringyour.com", "port": 7134, "transport": "tcp", "create_time": "2026-12-10T18:22:05.123456Z"},
					{"profile_id": "` + testOpenVpnReplacedProfileId + `", "server_name": "by-us-fmt-5-edge-1.bringyour.com", "port": 7134, "transport": "udp", "create_time": "2026-12-01T09:00:00Z", "expire_time": "2027-01-09T18:22:05.123456Z"}
				]
			},
			"pro_features": ["openvpn_proxy"],
			"connections": null
		}, {
			"client_id": "` + testOpenVpnHttpClientId + `",
			"proxy_client": {"client_id": "` + testOpenVpnHttpClientId + `", "wg_config": null},
			"connections": null
		}]
	}`
	var listing struct {
		Clients []*NetworkClientInfo `json:"clients"`
	}
	if err := json.Unmarshal([]byte(raw), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Clients) != 2 || listing.Clients[0].ProxyClient == nil || listing.Clients[1].ProxyClient == nil {
		t.Fatalf("clients = %+v", listing.Clients)
	}
	profiles := listing.Clients[0].ProxyClient.OpenVpnProfiles
	if profiles == nil || profiles.Len() != 2 {
		t.Fatalf("openvpn_profiles = %+v", profiles)
	}
	current, replaced := profiles.Get(0), profiles.Get(1)
	connect.AssertEqual(t, current.ProfileId.String(), testOpenVpnProfileId)
	connect.AssertEqual(t, current.Transport, OpenVpnTransportTcp)
	connect.AssertEqual(t, current.Port, 7134)
	if current.ExpireTime != nil || current.Ovpn != "" || current.ClientKey != "" || current.TlsCryptV2Key != "" {
		t.Errorf("current = %+v; want no expiry and no secret", current)
	}
	connect.AssertEqual(t, replaced.Transport, OpenVpnTransportUdp)
	if replaced.ExpireTime == nil {
		t.Error("the replaced profile's expire_time was dropped on decode")
	}
	connect.AssertEqual(t, listing.Clients[0].ProFeatures.Contains(ProFeatureOpenVpnProxy), true)
	if listing.Clients[1].ProxyClient.OpenVpnProfiles != nil {
		t.Errorf("a proxy without OpenVPN decoded profiles: %+v", listing.Clients[1].ProxyClient.OpenVpnProfiles)
	}

	// a listed proxy encodes as it came: a proxy without OpenVPN without the
	// field, and the current profile without an expiry or the fields only its
	// first answer holds
	encoded, err := json.Marshal(listing.Clients[1].ProxyClient)
	if err != nil || strings.Contains(string(encoded), "openvpn_profiles") {
		t.Errorf("a proxy without OpenVPN encodes as %s (%v)", encoded, err)
	}
	encoded, err = json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"expire_time", "ovpn", "ca_cert", "client_cert", "client_key", "tls_crypt_v2_key", "verify_x509_name", "data_cipher", "tls_version_min"} {
		if strings.Contains(string(encoded), `"`+absent+`"`) {
			t.Errorf("a listed profile encodes %s: %s", absent, encoded)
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
	connect.AssertEqual(t, profile.Transport, OpenVpnTransportTcp)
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
	connect.AssertEqual(t, current.Transport, OpenVpnTransportTcp)
	if current.ExpireTime != nil || current.Ovpn != "" || current.ClientKey != "" || current.TlsCryptV2Key != "" {
		t.Errorf("the listing's current profile = %+v", current)
	}
	previous := profiles.Get(1)
	connect.AssertEqual(t, previous.ProfileId.String(), testOpenVpnReplacedProfileId)
	connect.AssertEqual(t, previous.Transport, OpenVpnTransportUdp)
	if previous.ExpireTime == nil || previous.ExpireTime.UnixMilli() != time.Date(2027, 1, 9, 16, 47, 40, 0, time.UTC).UnixMilli() {
		t.Errorf("the replaced profile's expire time = %v", previous.ExpireTime)
	}

	var plain AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{"proxy_config_result": {"keepalive_seconds": 60, "client_id": "`+testOpenVpnClientId+`"}}`), &plain); err != nil {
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

// Reads the connect spec beside the sdk read-only, as js's check_generated
// does. Without one it skips with a note on stderr, so the skip is never
// silent.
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
	transports := []string{OpenVpnTransportUdp, OpenVpnTransportTcp}

	// the create's options and refusal
	proxyConfig := testSpecMap(t, schemas, "AuthNetworkClientArgs", "properties", "proxy_config", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyConfig](), []string{"enable_openvpn", "openvpn_transport"})
	testAssertSpecEnum(t, testSpecMap(t, proxyConfig, "openvpn_transport"), transports)
	authNetworkClientError := testSpecMap(t, schemas, "AuthNetworkClientResult", "properties", "error", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[AuthNetworkClientError](), testSpecKeys(authNetworkClientError))

	// the create's answer: proxy_config_result's own properties, beside the
	// ProxyClient fields it flattens
	proxyConfigResult := testSpecMap(t, schemas, "AuthNetworkClientResult", "properties", "proxy_config_result")
	allOf, ok := proxyConfigResult["allOf"].([]any)
	if !ok || len(allOf) == 0 {
		t.Fatalf("the spec's proxy_config_result has no allOf: %v", proxyConfigResult)
	}
	ownProperties, ok := allOf[0].(map[string]any)
	if !ok {
		t.Fatalf("the spec's proxy_config_result allOf[0] is not a mapping: %v", allOf[0])
	}
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyConfigResult](), testSpecKeys(testSpecMap(t, ownProperties, "properties")))
	testAssertSpecRef(t, testSpecMap(t, ownProperties, "properties", "openvpn_profile"), "OpenVpnProfile")

	// the profile, every field of it, and its transports
	openVpnProfile := testSpecMap(t, schemas, "OpenVpnProfile", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[OpenVpnProfile](), testSpecKeys(openVpnProfile))
	testAssertSpecEnum(t, testSpecMap(t, openVpnProfile, "transport"), transports)

	// the listing
	proxyClient := testSpecMap(t, schemas, "ProxyClient", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyClient](), []string{"openvpn_profiles"})
	openVpnProfiles := testSpecMap(t, proxyClient, "openvpn_profiles")
	connect.AssertEqual(t, openVpnProfiles["type"], "array")
	testAssertSpecRef(t, testSpecMap(t, openVpnProfiles, "items"), "OpenVpnProfile")

	// a new profile
	newProfileArgs := testSpecMap(t, schemas, "ProxyOpenVpnProfileArgs", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[CreateProxyOpenVpnProfileArgs](), testSpecKeys(newProfileArgs))
	testAssertSpecEnum(t, testSpecMap(t, newProfileArgs, "transport"), transports)
	newProfileResult := testSpecMap(t, schemas, "ProxyOpenVpnProfileResult", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[CreateProxyOpenVpnProfileResult](), testSpecKeys(newProfileResult))
	testAssertSpecRef(t, testSpecMap(t, newProfileResult, "openvpn_profile"), "OpenVpnProfile")
	testAssertJsonNamesCover(t, reflect.TypeFor[CreateProxyOpenVpnProfileError](), testSpecKeys(testSpecMap(t, newProfileResult, "error", "properties")))

	// the revoke
	revokeArgs := testSpecMap(t, schemas, "ProxyOpenVpnRevokeArgs", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[RevokeProxyOpenVpnProfilesArgs](), testSpecKeys(revokeArgs))
	revokeResult := testSpecMap(t, schemas, "ProxyOpenVpnRevokeResult", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[RevokeProxyOpenVpnProfilesResult](), testSpecKeys(revokeResult))
	testAssertJsonNamesCover(t, reflect.TypeFor[RevokeProxyOpenVpnProfilesError](), testSpecKeys(testSpecMap(t, revokeResult, "error", "properties")))

	// the routes the calls post to
	paths := testSpecMap(t, spec, "paths")
	for _, c := range []struct {
		path        string
		operationId string
	}{
		{"/network/proxy/openvpn-profile", "networkProxyOpenVpnProfile"},
		{"/network/proxy/openvpn-profile/revoke", "networkProxyOpenVpnProfileRevoke"},
	} {
		connect.AssertEqual(t, testSpecMap(t, paths, c.path, "post")["operationId"], c.operationId)
	}
}

// testAssertSpecEnum fails unless the property's enum is exactly the sdk's
// values.
func testAssertSpecEnum(t *testing.T, property map[string]any, sdkValues []string) {
	t.Helper()
	enum, ok := property["enum"].([]any)
	if !ok {
		t.Fatalf("the spec property has no enum: %v", property)
	}
	specValues := []string{}
	for _, value := range enum {
		if value, ok := value.(string); ok {
			specValues = append(specValues, value)
		}
	}
	slices.Sort(specValues)
	sortedSdkValues := slices.Sorted(slices.Values(sdkValues))
	if !slices.Equal(specValues, sortedSdkValues) {
		t.Errorf("the spec's values %v are not the sdk's %v", specValues, sortedSdkValues)
	}
}

// testAssertSpecRef fails unless the property refers to the named schema.
func testAssertSpecRef(t *testing.T, property map[string]any, schema string) {
	t.Helper()
	connect.AssertEqual(t, property["$ref"], "#/components/schemas/"+schema)
}
