// The bootstrap DoH servers of a space (control_doh.go): the values, the url
// check and its error ids, the in-place save, the share, and a space whose api
// is reachable only once a working server is named.
package sdk

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Four v4 bootstrap DoH servers at documentation addresses, as many as a
// regional preset names.
var testControlDohUrlsIpv4 = []string{
	"https://192.0.2.53/dns-query",
	"https://192.0.2.54/dns-query",
	"https://198.51.100.53/dns-query",
	"https://203.0.113.53/dns-query",
}

const testControlDohIpv6Url = "https://[2001:db8::53]/dns-query"

// A StringList of the values, in order.
func testStringList(values ...string) *StringList {
	stringList := NewStringList()
	stringList.addAll(values...)
	return stringList
}

// The servers ride the space's json, and a space without them writes none.
func TestControlDohUrlsJson(t *testing.T) {
	values := NetworkSpaceValues{
		ControlDohUrlsIpv4: testControlDohUrlsIpv4,
		ControlDohUrlsIpv6: []string{testControlDohIpv6Url},
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"control_doh_urls_ipv4":["https://192.0.2.53/dns-query",`) ||
		!strings.Contains(string(encoded), `"control_doh_urls_ipv6":["https://[2001:db8::53]/dns-query"]`) {
		t.Fatalf("json = %s", encoded)
	}
	var decoded NetworkSpaceValues
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(decoded.ControlDohUrlsIpv4, testControlDohUrlsIpv4) ||
		!slices.Equal(decoded.ControlDohUrlsIpv6, []string{testControlDohIpv6Url}) {
		t.Fatalf("decoded = %v %v", decoded.ControlDohUrlsIpv4, decoded.ControlDohUrlsIpv6)
	}
	empty, err := json.Marshal(NetworkSpaceValues{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), "control_doh") {
		t.Fatalf("a space without bootstrap DoH servers wrote %s", empty)
	}
}

// A bootstrap DoH change alone is an in-place change; together with a value
// that needs a rebuild it is not.
func TestOnlyInPlaceValuesChangedIncludesControlDoh(t *testing.T) {
	key := NewNetworkSpaceKey("space.example", "main")
	previous := NetworkSpaceValues{ApiUrl: "https://api.space.example"}
	next := previous
	next.ControlDohUrlsIpv4 = testControlDohUrlsIpv4
	if !onlyInPlaceValuesChanged(key, &previous, &next) {
		t.Fatal("a bootstrap DoH change alone must apply in place")
	}
	ipv6Only := previous
	ipv6Only.ControlDohUrlsIpv6 = []string{testControlDohIpv6Url}
	if !onlyInPlaceValuesChanged(key, &previous, &ipv6Only) {
		t.Fatal("a v6 bootstrap DoH change alone must apply in place")
	}
	rebuilt := next
	rebuilt.ApiUrl = "https://api2.space.example"
	if onlyInPlaceValuesChanged(key, &previous, &rebuilt) {
		t.Fatal("a bootstrap DoH change with an api change must rebuild")
	}
	if onlyInPlaceValuesChanged(key, &previous, &previous) {
		t.Fatal("no change is not an in-place change")
	}
}
