package sdk

import (
	"regexp"
	"strings"
	"sync"
	"testing"
)

// A pattern that compiles on first use, and the literal init compiled before.
type lazyInitTestPattern struct {
	name    string
	pattern func() *regexp.Regexp
	source  string
}

// The package's patterns that compile on first use rather than at init (the
// ios network extension's memory budget). Each test below covers all of them,
// so a new one is added here.
func lazyInitTestPatterns() []lazyInitTestPattern {
	return []lazyInitTestPattern{
		{"networkAcquisitionValuePattern", networkAcquisitionValuePattern, `^[a-z0-9._-]{1,64}$`},
		{"networkAcquisitionHostPattern", networkAcquisitionHostPattern, `^[a-z0-9.-]+$`},
		{"networkAcquisitionHostLabelPattern", networkAcquisitionHostLabelPattern, `^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`},
		{"networkAcquisitionPathSegmentPattern", networkAcquisitionPathSegmentPattern, `^[a-z0-9._~-]+$`},
		{"networkAcquisitionUuidPattern", networkAcquisitionUuidPattern, `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`},
		{"snHexRe", snHexRe, `^[0-9a-f]{64}$`},
		{"planAccountGuestNamePattern", planAccountGuestNamePattern, `^g[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$`},
		{"redactIPv4Pattern", redactIPv4Pattern, `\b\d{1,3}(?:\.\d{1,3}){3}\b(?::\d{1,5})?`},
		{"redactUUIDPattern", redactUUIDPattern, `\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`},
		{"redactIPv6Pattern", redactIPv6Pattern, `\[[0-9a-fA-F:.]{2,45}(?:%[0-9a-zA-Z._-]{1,16})?\](?::\d{1,5})?` +
			`|\b[0-9a-fA-F]{1,4}(?:(?::{1,2}(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-fA-F]{1,4})){1,7}(?:::|\b)|::)(?:%[0-9a-zA-Z._-]{1,16})?` +
			`|::(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-fA-F]{1,4})(?::{1,2}(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-fA-F]{1,4})){0,6}\b(?:%[0-9a-zA-Z._-]{1,16})?`},
		{"redactAddrBytesPattern", redactAddrBytesPattern, `\[\d{1,3}(?: \d{1,3}){3,15}\]`},
		{"logEmailPattern", logEmailPattern, `[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`},
		{"userAuthEmailPattern", userAuthEmailPattern, `^[A-Za-z0-9._%+-]+@([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+([A-Za-z]{2,}|[Xx][Nn]--[A-Za-z0-9-]*[A-Za-z0-9])$`},
		{"signInRefusalCodePattern", signInRefusalCodePattern, `^[A-Za-z0-9_.:/-]+$`},
		{"signInRefusalStatusPattern", signInRefusalStatusPattern, `^[1-5][0-9][0-9] +`},
		{"subscriptionStoreStripeRe", subscriptionStoreStripeRe, `stripe`},
		{"subscriptionStoreAppleRe", subscriptionStoreAppleRe, `apple|itunes|ios|app.?store`},
		{"subscriptionStoreGoogleRe", subscriptionStoreGoogleRe, `google|play|android`},
		// built from the markets of the coins this sdk knows (crypto_pay.go)
		{"subscriptionStoreCryptoRe", subscriptionStoreCryptoRe, `bitcoin|bittensor|ethereum|monero|solana|zcash`},
	}
}

// Each lazily compiled pattern is the pattern that was compiled at init, so it
// matches exactly as it did. The literals are the ones the package compiled
// at init before.
func TestLazyPatternsAreTheInitPatterns(t *testing.T) {
	for _, c := range lazyInitTestPatterns() {
		if source := c.pattern().String(); source != c.source {
			t.Errorf("%s is %q, expected %q", c.name, source, c.source)
		}
	}
}

// The lazily compiled admin route patterns are the ones init compiled: one
// anchored pattern for each admin route with a path parameter, with the
// route's method and access, and none for a literal route.
func TestLazyAdminRoutePatternsAreTheInitPatterns(t *testing.T) {
	expectedRoutes := map[string]apiRouteAccess{}
	for route, access := range apiAdminRouteAccess() {
		method, path, _ := strings.Cut(route, " ")
		if regexp.QuoteMeta(path) != path {
			expectedRoutes[method+" ^"+path+"$"] = access
		}
	}
	routes := map[string]apiRouteAccess{}
	for _, route := range apiAdminRoutePatterns() {
		routes[route.method+" "+route.pattern.String()] = route.access
	}
	if len(routes) != len(expectedRoutes) || len(routes) < 2 {
		t.Fatalf("admin route patterns are %v, expected %v", routes, expectedRoutes)
	}
	for route, access := range expectedRoutes {
		if routeAccess, ok := routes[route]; !ok || routeAccess != access {
			t.Errorf("admin route pattern %q is %v (%t), expected %v", route, routeAccess, ok, access)
		}
	}
	for _, path := range []string{"/network/session-operations/synthetic-operation", "/device/share-code/synthetic-code/qr.png"} {
		if access := apiRouteAccessFor("GET", path); access != apiRouteAccessNetwork {
			t.Errorf("GET %s is %v, expected network only", path, access)
		}
	}
	if access := apiRouteAccessFor("GET", "/network/session-operations/synthetic/extra"); access != apiRouteAccessClient {
		t.Errorf("a longer path is %v, expected any credential", access)
	}
}

// Callers that reach a pattern at the same time all get the one pattern, and
// match with it while others compile or use it. Released together at a
// barrier; run alone (go test -race -run TestLazyInitConcurrentFirstUse) it is
// each pattern's first use, and the race detector watches the compile.
func TestLazyInitConcurrentFirstUse(t *testing.T) {
	const callerCount = 16
	type values struct {
		patterns      []*regexp.Regexp
		adminPatterns *apiAdminRoutePattern
		store         string
		refusal       string
		access        apiRouteAccess
	}
	start := make(chan struct{})
	results := make([]values, callerCount)
	var wait sync.WaitGroup
	for i := 0; i < callerCount; i += 1 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			result := values{}
			for _, c := range lazyInitTestPatterns() {
				result.patterns = append(result.patterns, c.pattern())
			}
			result.adminPatterns = &apiAdminRoutePatterns()[0]
			result.store = ClassifySubscriptionStore("App Store")
			result.refusal = SignInRefusalText("401 invalid_request")
			result.access = apiRouteAccessFor("GET", "/network/session-operations/synthetic-operation")
			results[i] = result
		}()
	}
	close(start)
	wait.Wait()

	first := results[0]
	if first.store != SubscriptionStoreApple || first.refusal != "" || first.access != apiRouteAccessNetwork {
		t.Errorf("matched %q, %q, %v", first.store, first.refusal, first.access)
	}
	for i, result := range results {
		for j, pattern := range result.patterns {
			if pattern == nil || pattern != first.patterns[j] {
				t.Errorf("caller %d got pattern %d %p, expected the one %p", i, j, pattern, first.patterns[j])
			}
		}
		if result.adminPatterns != first.adminPatterns {
			t.Errorf("caller %d got other admin route patterns", i)
		}
		if result.store != first.store || result.refusal != first.refusal || result.access != first.access {
			t.Errorf("caller %d matched differently", i)
		}
	}
}
