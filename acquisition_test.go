package sdk

// acquisition_test.go -- where a sign-up came from (acquisition.go): the Play
// install referrer's campaign labels, kept by the app until its sign-up, and
// the allowlist's normalization, with the vectors the server and ur.io test
// (server model/network_acquisition_model_test.go, react
// tests/acquisition.test.mjs). Every value is synthetic.

import (
	"strings"
	"testing"
)

// Play's own referrer, ur.io's Play links and a referral invitation each
// give their utm_* labels, channel play.
func TestParsePlayInstallReferrerReadsTheCampaignLabels(t *testing.T) {
	for referrer, want := range map[string]NetworkAcquisition{
		// an organic Play install
		"utm_source=google-play&utm_medium=organic": {Channel: "play", UtmSource: "google-play", UtmMedium: "organic"},
		// a ur.io store link (react src/lib/storeLink.js)
		"utm_source=urio&utm_medium=footer&utm_campaign=Spring%20Sale": {Channel: "play", UtmSource: "urio", UtmMedium: "footer", UtmCampaign: "spring_sale"},
		// a referral invitation: the code stays the app's to read
		"https://ur.io/c?bonus=AB12CD&utm_source=urio&utm_medium=invite&utm_campaign=invite": {Channel: "play", UtmSource: "urio", UtmMedium: "invite", UtmCampaign: "invite"},
		// left encoded once
		"https%3A%2F%2Fur.io%2Fc%3Fbonus%3DAB12CD%26utm_source%3Durio%26utm_medium%3Dinvite": {Channel: "play", UtmSource: "urio", UtmMedium: "invite"},
		"utm_source%3Dnewsletter%26utm_medium%3Demail":                                       {Channel: "play", UtmSource: "newsletter", UtmMedium: "email"},
		// an invitation from before the labels: a Play install from ur.io
		"https://ur.io/c?bonus=AB12CD": {Channel: "play"},
		// another site's link is read as no labels
		"https://partner.example/?utm_source=partner": {Channel: "play"},
		// content and term too
		"utm_source=ads.example&utm_medium=cpc&utm_campaign=launch&utm_content=hero&utm_term=private+vpn": {Channel: "play", UtmSource: "ads.example", UtmMedium: "cpc", UtmCampaign: "launch", UtmContent: "hero", UtmTerm: "private_vpn"},
	} {
		acquisition := ParsePlayInstallReferrer(referrer)
		if acquisition == nil || *acquisition != want {
			t.Errorf("referrer %q parsed to %+v, want %+v", referrer, acquisition, want)
		}
	}
	for _, referrer := range []string{"", "   "} {
		if acquisition := ParsePlayInstallReferrer(referrer); acquisition != nil {
			t.Errorf("referrer %q parsed to %+v", referrer, acquisition)
		}
	}
}

// Nothing but the utm_* labels is read: click ids, ids, addresses and odd
// values never survive.
func TestParsePlayInstallReferrerDropsIdsAndClickIds(t *testing.T) {
	acquisition := ParsePlayInstallReferrer("utm_source=google-play&utm_medium=cpc&utm_campaign=visitor%40example.com&utm_content=a1b2c3d4e5f6a7b8c9d0&utm_term=0f8fad5b-d9cb-469f-a165-70867728950e&gclid=synthetic-gclid&fbclid=synthetic-fbclid&referrer_host=forum.example&landing_path=/pricing")
	want := NetworkAcquisition{Channel: "play", UtmSource: "google-play", UtmMedium: "cpc"}
	if acquisition == nil || *acquisition != want {
		t.Fatalf("referrer parsed to %+v, want %+v", acquisition, want)
	}
	if encoded := acquisition.Encode(); strings.Contains(encoded, "gclid") || strings.Contains(encoded, "example.com") {
		t.Fatalf("encoded %q keeps more than the allowlist", encoded)
	}
}

// An app keeps the acquisition as one string until its sign-up, and reads
// the same acquisition back; what it reads goes through the allowlist again.
func TestNetworkAcquisitionEncodeRoundTrips(t *testing.T) {
	for _, acquisition := range []*NetworkAcquisition{
		{Channel: "play", UtmSource: "google-play", UtmMedium: "organic"},
		{Channel: "play", UtmSource: "urio", UtmMedium: "invite", UtmCampaign: "invite", UtmContent: "hero", UtmTerm: "private_vpn"},
		{Channel: "web", ReferrerHost: "forum.example", LandingPath: "/blog/a-post"},
		{Channel: "play"},
	} {
		encoded := acquisition.Encode()
		decoded := DecodeNetworkAcquisition(encoded)
		if encoded == "" || decoded == nil || *decoded != *acquisition {
			t.Errorf("%+v encoded to %q decoded to %+v", acquisition, encoded, decoded)
		}
	}
	if encoded := (&NetworkAcquisition{Channel: "carrier-pigeon", UtmSource: "@@@"}).Encode(); encoded != "" {
		t.Errorf("nothing allowlisted encoded to %q", encoded)
	}
	for _, encoded := range []string{"", "%zz", "channel=carrier-pigeon", "gclid=synthetic-gclid"} {
		if decoded := DecodeNetworkAcquisition(encoded); decoded != nil {
			t.Errorf("%q decoded to %+v", encoded, decoded)
		}
	}
	if decoded := DecodeNetworkAcquisition("channel=play&utm_source=Google-Play&gclid=synthetic-gclid"); decoded == nil || *decoded != (NetworkAcquisition{Channel: "play", UtmSource: "google-play"}) {
		t.Errorf("a value written elsewhere decoded to %+v", decoded)
	}
}

// The allowlist's normalization, with the server's and ur.io's vectors.
func TestNetworkAcquisitionNormalizesAsTheServerDoes(t *testing.T) {
	for _, value := range []string{"visitor@example.com", "<script>", strings.Repeat("c", 65), "a1b2c3d4e5f6a7b8c9d0", "01JDZ8Q2V9T6X4R3M7N5P0K1HC", "0f8fad5b-d9cb-469f-a165-70867728950e", "été", "", "   ", "a/b"} {
		if normalized := normalizeNetworkAcquisitionValue(value); normalized != "" {
			t.Errorf("value %q kept as %q", value, normalized)
		}
	}
	for value, want := range map[string]string{"Spring Sale": "spring_sale", "launch-v2": "launch-v2", "partner.example": "partner.example", "blackfriday2026": "blackfriday2026", "summer_2026_promo": "summer_2026_promo"} {
		if normalized := normalizeNetworkAcquisitionValue(value); normalized != want {
			t.Errorf("value %q normalized to %q, want %q", value, normalized, want)
		}
	}
	for _, host := range []string{"192.0.2.10", "[2001:db8::10]", "printer.local", "wiki.corp", "localhost", "files.internal", "nas.lan", "ur.io", "app.ur.io", "forum.example/thread", "forum.example:8443", "user@forum.example", strings.Repeat("a", 130) + ".example", ""} {
		if normalized := normalizeNetworkAcquisitionReferrerHost(host); normalized != "" {
			t.Errorf("referrer %q kept as %q", host, normalized)
		}
	}
	if normalized := normalizeNetworkAcquisitionReferrerHost("WWW.News.Example."); normalized != "news.example" {
		t.Errorf("referrer normalized to %q", normalized)
	}
	for path, want := range map[string]string{
		"/Blog/Some-Post?utm_source=newsletter#top": "/blog/some-post",
		"/pricing?gclid=synthetic-gclid#plans":      "/pricing",
		"/f/0123456789abcdef0123/x":                 "/f/-/x",
		"/zh/blog/%E4%B8%AD%E6%96%87":               "/zh/blog",
		"/a/b/c/d/e/f":                              "/a/b/c/d",
		"/../app":                                   "/",
		"pricing":                                   "",
	} {
		if normalized := normalizeNetworkAcquisitionLandingPath(path); normalized != want {
			t.Errorf("path %q normalized to %q, want %q", path, normalized, want)
		}
	}
}
