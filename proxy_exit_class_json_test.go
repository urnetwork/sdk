package sdk

// The residential exit lock's wire models (connect api/bringyour.yml, server
// HOSTED-PROXY-RESIDENTIAL-LOCK.md): proxy_config's exit_class and
// exit_location_ids, the strict replace mode, the exit's pending state, its
// exit_class and the reasons exit_class and ip_changed, the residential
// no-supply refusal, and find-providers2's exit_class with its refusal. As for
// the unique exit (proxy_unique_exit_json_test.go), each json name is pinned
// here, and TestResidentialLockWireMatchesTheConnectSpec reads the sdk's
// pinned copy of the spec, so an option or value the spec gains without the
// sdk fails there when the pin moves.

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/urnetwork/connect"
)

const (
	testExitLocationIdNewYork   = "019a5d6e-0000-7000-8000-000000000008"
	testExitLocationIdNewJersey = "019a5d6e-0000-7000-8000-00000000000a"
)

func TestProxyConfigResidentialLockWireNames(t *testing.T) {
	exitLocationIds := NewIdList()
	for _, s := range []string{testExitLocationIdNewYork, testExitLocationIdNewJersey} {
		locationId, err := ParseId(s)
		if err != nil {
			t.Fatal(err)
		}
		exitLocationIds.Add(locationId)
	}
	config := &ProxyConfig{
		UniqueExit:        true,
		UniqueExitReplace: ProxyUniqueExitReplaceStrict,
		ExitClass:         ProxyExitClassResidential,
		ExitLocationIds:   exitLocationIds,
		InitialDeviceState: &ProxyDeviceState{
			CountryCode: "us",
		},
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, fields["unique_exit"], true)
	connect.AssertEqual(t, fields["unique_exit_replace"], "strict")
	connect.AssertEqual(t, fields["exit_class"], "residential")
	connect.AssertEqual(t, fields["exit_location_ids"], []any{testExitLocationIdNewYork, testExitLocationIdNewJersey})

	var decoded ProxyConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, decoded.UniqueExitReplace, ProxyUniqueExitReplaceStrict)
	connect.AssertEqual(t, decoded.ExitClass, ProxyExitClassResidential)
	if decoded.ExitLocationIds == nil || decoded.ExitLocationIds.Len() != 2 {
		t.Fatalf("exit_location_ids = %v", decoded.ExitLocationIds)
	}
	connect.AssertEqual(t, decoded.ExitLocationIds.Get(0).String(), testExitLocationIdNewYork)
	connect.AssertEqual(t, decoded.ExitLocationIds.Get(1).String(), testExitLocationIdNewJersey)
}

// A proxy created without the lock sends exactly the request it sent before
// the lock existed, so a server that predates it sees no change.
func TestProxyConfigWithoutTheResidentialLockOmitsIt(t *testing.T) {
	for _, config := range []*ProxyConfig{
		DefaultProxyConfig(),
		{UniqueExit: true, UniqueExitReplace: ProxyUniqueExitReplaceManual},
	} {
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{`"exit_class"`, `"exit_location_ids"`} {
			if strings.Contains(string(raw), name) {
				t.Fatalf("a proxy config without the lock sends %s: %s", name, raw)
			}
		}
	}
}

// A strict proxy's new exit reads pending until its first check, a held strict
// exit names its failure, and a residential proxy's exit carries its class.
func TestProxyExitDecodesAStrictResidentialExit(t *testing.T) {
	for _, c := range []struct {
		raw         string
		state       string
		stateReason string
		replaceMode string
	}{
		{
			`{"exit_id": "` + testUniqueExitId + `", "country_code": "us", "region": "Pennsylvania", "exit_since": "2026-12-04T00:41:00Z", "state": "pending", "replace_mode": "strict", "exit_class": "residential"}`,
			ProxyExitStatePending, "", ProxyUniqueExitReplaceStrict,
		},
		{
			`{"exit_id": "` + testUniqueExitId + `", "country_code": "us", "state": "replacing", "state_reason": "ip_changed", "replace_mode": "strict", "exit_class": "residential"}`,
			ProxyExitStateReplacing, ProxyExitStateReasonIpChanged, ProxyUniqueExitReplaceStrict,
		},
		{
			`{"exit_id": "` + testUniqueExitId + `", "country_code": "us", "state": "replacing", "state_reason": "exit_class", "replace_mode": "manual", "exit_class": "residential"}`,
			ProxyExitStateReplacing, ProxyExitStateReasonExitClass, ProxyUniqueExitReplaceManual,
		},
	} {
		var exit ProxyExit
		if err := json.Unmarshal([]byte(c.raw), &exit); err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, exit.State, c.state)
		connect.AssertEqual(t, exit.StateReason, c.stateReason)
		connect.AssertEqual(t, exit.ReplaceMode, c.replaceMode)
		connect.AssertEqual(t, exit.ExitClass, ProxyExitClassResidential)
	}

	// an exit without a class encodes none
	encoded, err := json.Marshal(&ProxyExit{State: ProxyExitStateAssigned, ReplaceMode: ProxyUniqueExitReplaceAuto})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"exit_class"`) {
		t.Fatalf("an exit without a class encodes one: %s", encoded)
	}
}

// Without a unique exit, a residential create that finds no residential exit
// is refused with its own flag; with one, the same lack is no_unique_supply.
func TestAuthNetworkClientErrorDecodesTheResidentialRefusal(t *testing.T) {
	var refused AuthNetworkClientResult
	if err := json.Unmarshal([]byte(`{"error": {"client_limit_exceeded": false, "no_residential_supply": true, "message": "No residential exit is available in this location right now. Try another location, or try again later."}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Error == nil || !refused.Error.NoResidentialSupply || refused.Error.NoUniqueSupply || refused.Error.UpgradeRequired {
		t.Fatalf("residential no supply refusal = %+v", refused.Error)
	}
}

func TestFindProviders2ExitClassWireNames(t *testing.T) {
	raw, err := json.Marshal(&FindProviders2Args{Count: 8, ExitClass: ProxyExitClassResidential})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, fields["exit_class"], "residential")

	// a request without the lock is the request before it
	raw, err = json.Marshal(&FindProviders2Args{Count: 8})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"exit_class"`) {
		t.Fatalf("a request without the lock sends exit_class: %s", raw)
	}

	var refused FindProviders2Result
	if err := json.Unmarshal([]byte(`{"providers": [], "error": {"upgrade_required": true, "message": "Residential-only exits are a UR Pro feature. Upgrade to UR Pro to use exit_class."}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Error == nil || !refused.Error.UpgradeRequired || refused.Error.Message == "" {
		t.Fatalf("find-providers2 refusal = %+v", refused.Error)
	}

	var answered FindProviders2Result
	if err := json.Unmarshal([]byte(`{"providers": [{"client_id": "`+testUniqueExitClientId+`", "estimated_bytes_per_second": 0, "has_estimated_bytes_per_second": false, "tier": 0}]}`), &answered); err != nil {
		t.Fatal(err)
	}
	if answered.Error != nil {
		t.Fatalf("an answered request decoded a refusal: %+v", answered.Error)
	}
	if answered.ProviderStats == nil || answered.ProviderStats.Len() != 1 {
		t.Fatalf("providers = %v", answered.ProviderStats)
	}
}

// Reads the sdk's pinned copy of the connect spec, as js's check_generated
// does, never the connect beside the sdk.
func TestResidentialLockWireMatchesTheConnectSpec(t *testing.T) {
	spec := readConnectSpecPin(t)
	schemas := testSpecMap(t, spec, "components", "schemas")

	// every proxy_config option of the spec has its sdk field
	proxyConfig := testSpecMap(t, schemas, "AuthNetworkClientArgs", "properties", "proxy_config", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyConfig](), testSpecKeys(proxyConfig))
	testAssertSpecConsts(t, testSpecMap(t, proxyConfig, "unique_exit_replace"), []string{
		ProxyUniqueExitReplaceAuto,
		ProxyUniqueExitReplaceManual,
		ProxyUniqueExitReplaceStrict,
	})
	testAssertSpecConsts(t, testSpecMap(t, proxyConfig, "exit_class"), []string{
		ProxyExitClassResidential,
	})
	exitLocationIds := testSpecMap(t, proxyConfig, "exit_location_ids")
	connect.AssertEqual(t, exitLocationIds["type"], "array")
	connect.AssertEqual(t, testSpecMap(t, exitLocationIds, "items")["type"], "string")

	proxyExit := testSpecMap(t, schemas, "ProxyExit", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[ProxyExit](), testSpecKeys(proxyExit))
	testAssertSpecConsts(t, testSpecMap(t, proxyExit, "state"), []string{
		ProxyExitStateAssigned,
		ProxyExitStateReplacing,
		ProxyExitStateNoSupply,
		ProxyExitStatePending,
	})
	testAssertSpecConsts(t, testSpecMap(t, proxyExit, "replace_mode"), []string{
		ProxyUniqueExitReplaceAuto,
		ProxyUniqueExitReplaceManual,
		ProxyUniqueExitReplaceStrict,
	})

	authNetworkClientError := testSpecMap(t, schemas, "AuthNetworkClientResult", "properties", "error", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[AuthNetworkClientError](), testSpecKeys(authNetworkClientError))

	findProviders2Args := testSpecMap(t, schemas, "FindProviders2Args", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[FindProviders2Args](), []string{"exit_class"})
	testAssertSpecConsts(t, testSpecMap(t, findProviders2Args, "exit_class"), []string{
		ProxyExitClassResidential,
	})
	findProviders2Error := testSpecMap(t, schemas, "FindProviders2Result", "properties", "error", "properties")
	testAssertJsonNamesCover(t, reflect.TypeFor[FindProviders2Error](), testSpecKeys(findProviders2Error))
}

// The sdk's pinned copy of connect's api/bringyour.yml (AUTHZ-CLIENT.md, "The
// connect spec pin"), from the sdk repo.
const connectSpecPinPath = "js/connect-spec-pin/bringyour.yml"

// The same of sidecar's api/sidecar.yml, which stands beside it.
const sidecarSpecPinPath = "js/connect-spec-pin/sidecar.yml"

// The pinned spec, parsed. It is never the connect beside the sdk, so a
// connect merge alone does not change the verdict of a test that reads it.
func readConnectSpecPin(t *testing.T) map[string]any {
	t.Helper()
	return readSpecPin(t, connectSpecPinPath)
}

// The pinned spec at path.
func readSpecPin(t *testing.T, path string) map[string]any {
	t.Helper()
	specBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := yaml.Unmarshal(specBytes, &spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

// testSpecMap walks the spec's mappings by key.
func testSpecMap(t *testing.T, node map[string]any, keys ...string) map[string]any {
	t.Helper()
	for i, key := range keys {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("the spec has no mapping at %s", strings.Join(keys[:i+1], "."))
		}
		node = next
	}
	return node
}

func testSpecKeys(node map[string]any) []string {
	keys := make([]string, 0, len(node))
	for key := range node {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// testAssertJsonNamesCover fails for each name the type has no json field for.
func testAssertJsonNamesCover(t *testing.T, structType reflect.Type, names []string) {
	t.Helper()
	jsonNames := map[string]bool{}
	for i := 0; i < structType.NumField(); i += 1 {
		jsonName, _, _ := strings.Cut(structType.Field(i).Tag.Get("json"), ",")
		if jsonName != "" && jsonName != "-" {
			jsonNames[jsonName] = true
		}
	}
	for _, name := range names {
		if !jsonNames[name] {
			t.Errorf("the spec's %s has no field in the sdk's %s", name, structType.Name())
		}
	}
}

// testAssertSpecConsts fails unless the property's oneOf consts are exactly the
// sdk's values.
func testAssertSpecConsts(t *testing.T, property map[string]any, sdkValues []string) {
	t.Helper()
	oneOf, ok := property["oneOf"].([]any)
	if !ok {
		t.Fatalf("the spec property has no oneOf: %v", property)
	}
	specValues := []string{}
	for _, entry := range oneOf {
		if value, ok := entry.(map[string]any)["const"].(string); ok {
			specValues = append(specValues, value)
		}
	}
	slices.Sort(specValues)
	sortedSdkValues := slices.Sorted(slices.Values(sdkValues))
	if !slices.Equal(specValues, sortedSdkValues) {
		t.Errorf("the spec's values %v are not the sdk's %v", specValues, sortedSdkValues)
	}
}
