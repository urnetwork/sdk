//go:build sidecar_testhooks && !ios_extension && !sidecar_http && !js

package sdk

// The first usable route's positive catalogue (QD-1821; DESIGN-COMPUTE §15.3, §25.4, §25.12): the ordinary SDK host,
// enrolled as a network's first Owner and reopened with its core's compute policy store trusting a release of the
// test's own (AttestSettings.SetTestReleaseForTest, which only the sidecar_testhooks build has), browses the signed
// catalogue through Connections(). Services() names Google with its calendar feature in words; ServicesWithDisclosures
// adds connect:google's verified text in the asked locale, at the policy's version. Neither answer carries a credential
// of the enrollment. The network's ACL engine installs the standing config's policy on its own goroutine after the
// reopen, and a read before that answers unread, so such a read waits on the install's barrier and reads again.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/releasesig"
	"github.com/urnetwork/sidecar"
)

// A release of the test's own and the compute policy its keys signed.
type testSidecarConnectionsRelease struct {
	releaseKeys releasesig.Keys
	document    []byte
	signature   []byte
	version     uint64
}

// Google as §25.4's definition reads, on .example hosts.
func testSidecarConnectionsGoogle() map[string]any {
	return map[string]any{
		"id":     "google",
		"name":   "Google",
		"issuer": map[string]any{"url": "https://accounts.google.example", "discovery": "oidc", "iss_also": []string{"accounts.google.example"}},
		"hosts":  []string{"accounts.google.example", "oauth2.googleapis.example", "openidconnect.googleapis.example"},
		"clients": []map[string]any{
			{"platform": "desktop", "client_id": "desktop.apps.example", "redirect": map[string]any{"kind": "loopback", "path": "/cb/google"}},
			{"platform": "ios", "client_id": "ios.apps.example", "redirect": map[string]any{"kind": "ios_callback", "scheme": "com.example.sidecar.test", "path": "/cb/google"}},
			{"platform": "android", "client_id": "android.apps.example", "redirect": map[string]any{"kind": "android_authorization"},
				"revocation": "android_revoke_access"},
		},
		"binding":  "per_platform",
		"offline":  map[string]any{"kind": "implicit"},
		"identity": map[string]any{"scopes": []string{"openid", "email"}, "claim": "email"},
		"features": []map[string]any{{"name": "calendar",
			"scopes": []string{"https://www.googleapis.example/auth/calendar.events.owned", "https://www.googleapis.example/auth/calendar.calendarlist.readonly"},
			"tools":  []string{"calendar_list", "calendar_add", "calendar_update", "calendar_delete"},
			"words":  []map[string]any{{"locale": "en", "text": "See and change the events on your calendars"}}}},
		"api_hosts":  map[string]any{"hosts": []string{"www.googleapis.example"}, "default": "www.googleapis.example"},
		"rules":      []any{},
		"mask":       []any{},
		"rotation":   map[string]any{"kind": "none"},
		"revocation": map[string]any{"kind": "rfc7009", "endpoint": "https://oauth2.googleapis.example/revoke"},
		"model_rule": "limited_use",
		"egress":     "auto",
		"gate":       "G-CONN-google",
		"disclosure": "connect:google",
	}
}

// Fresh release keys of both kinds, which no shipped build pins.
func newTestComputePolicyKeys(t *testing.T) *sidecar.ComputePolicySigningKeys {
	t.Helper()
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatal(err)
	}
	keys, err := sidecar.NewComputePolicySigningKeys(seed)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// A root and a lowest TCB number, without which the pipeline builds no policy. The root is drawn anew each time, since the
// pipeline refuses a value that tests write down.
func newTestComputePolicyFloors(t *testing.T) (*sidecar.ComputePolicyRoots, *sidecar.ComputePolicyTcb) {
	t.Helper()
	var root [32]byte
	if _, err := rand.Read(root[:]); err != nil {
		t.Fatal(err)
	}
	return &sidecar.ComputePolicyRoots{IntelSgx: []string{hex.EncodeToString(root[:])}},
		&sidecar.ComputePolicyTcb{Tdx: sidecar.ComputePolicyTdxTcb{Statuses: []string{sidecar.ComputePolicyTdxUpToDate}, MinTcbEvaluationDataNumber: 17}}
}

// Fresh release keys, and a policy listing Google with connect:google's text in English and French, built as the
// pipeline builds one and signed by those keys.
func newTestSidecarConnectionsRelease(t *testing.T) *testSidecarConnectionsRelease {
	t.Helper()
	release := newTestComputePolicyKeys(t)
	releaseKeys := release.Public()
	now := time.Now()
	services, err := json.Marshal([]map[string]any{testSidecarConnectionsGoogle()})
	if err != nil {
		t.Fatal(err)
	}
	builder := sidecar.NewComputePolicyBuilder(&sidecar.ComputePolicyBuilderArgs{ReleaseKeys: &releaseKeys})
	roots, tcb := newTestComputePolicyFloors(t)
	build, err := builder.Build(&sidecar.ComputePolicyBuildArgs{SignedAt: now, Changes: &sidecar.ComputePolicyChangeSet{
		Roots: roots, Tcb: tcb,
		Services: services,
		Disclosures: []*sidecar.ComputePolicyDisclosureChange{{Change: sidecar.ComputePolicyDisclosureFact, Disclosure: &sidecar.ComputePolicyDisclosure{
			Id: "connect:google", Version: 1, GraceDays: 14,
			Locales: []*sidecar.ComputePolicyDisclosureText{
				{Locale: "en", Summary: "Google sees your account and what your agents' calls ask of it.",
					Exposed: []string{"Google sees each call an agent makes with this connection, and the address it comes from."},
					Private: []string{"Your connection's tokens, which stay sealed to your devices."}},
				{Locale: "fr", Summary: "Google voit votre compte et ce que les appels de vos agents lui demandent.",
					Exposed: []string{"Google voit chaque appel qu'un agent fait avec cette connexion, et l'adresse d'où il vient."},
					Private: []string{"Les jetons de votre connexion, scellés à vos appareils."}},
			},
		}}},
	}})
	if err != nil {
		t.Fatalf("the test policy does not build: %v", err)
	}
	signatures, err := release.Sign(rand.Reader, sidecar.ComputePolicyNamespace, now, build.Document)
	if err != nil {
		t.Fatal(err)
	}
	return &testSidecarConnectionsRelease{releaseKeys: releaseKeys, document: build.Document, signature: signatures[0],
		version: build.Policy.Version}
}

// The app's core, enrolled and reopened over a release of the test's own, reads the signed catalogue: Google with its
// calendar feature in words, then with connect:google's French text at the policy's version.
func TestSidecarConnectionsServicesReadsASignedCatalogue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	release := newTestSidecarConnectionsRelease(t)
	installed := make(chan struct{}, 1)
	sidecar.SetTestHooks(&sidecar.TestHooks{Barrier: func(name string, key string) {
		if name == "acl_engine.install.after" {
			select {
			case installed <- struct{}{}:
			default:
			}
		}
	}})
	t.Cleanup(func() { sidecar.SetTestHooks(nil) })
	// a read the engine has yet to install the policy for waits for its next install, then reads again
	readInstalled := func(get func() (string, error)) (string, int, error) {
		total := 0
		for {
			data, reads, err := readTestSidecarConnectionsEnrolled(ctx, get)
			total += reads
			if !errors.Is(err, sidecar.ErrComputePolicyUnread) {
				return data, total, err
			}
			select {
			case <-installed:
			case <-ctx.Done():
				return data, total, err
			}
		}
	}
	owner := newTestTeamEnrolledOwnerWith(t, ctx, nil, func(settings *sidecar.SidecarSettings) {
		attest := sidecar.DefaultAttestSettings()
		attest.SetTestReleaseForTest(release.releaseKeys, false, release.document, release.signature)
		settings.Attest = attest
	})
	connections := owner.local.Connections()

	data, reads, err := readInstalled(connections.Services)
	if err != nil {
		t.Fatalf("the enrolled Owner's catalogue was refused after %d reads: %v", reads, err)
	}
	requireTestSidecarConnectionsNoCredential(t, owner, data)
	services := []*sidecar.ServiceListedService{}
	if err := json.Unmarshal([]byte(data), &services); err != nil || len(services) != 1 || services[0].Id != "google" || services[0].Name != "Google" ||
		len(services[0].Features) != 1 || services[0].Features[0].Name != "calendar" || services[0].Features[0].Words != "See and change the events on your calendars" {
		t.Fatalf("the catalogue was %s: %v", data, err)
	}

	disclosed, reads, err := readInstalled(func() (string, error) {
		return connections.ServicesWithDisclosures("fr-CA")
	})
	if err != nil {
		t.Fatalf("the catalogue with its disclosures was refused after %d reads: %v", reads, err)
	}
	requireTestSidecarConnectionsNoCredential(t, owner, disclosed)
	rows := []*sidecar.ConnectionServiceWithDisclosure{}
	if err := json.Unmarshal([]byte(disclosed), &rows); err != nil || len(rows) != 1 || rows[0].ServiceListedService == nil || rows[0].Id != "google" ||
		rows[0].PolicyVersion != release.version || rows[0].Disclosure.Id != "connect:google" || rows[0].Disclosure.Version != 1 ||
		!strings.HasPrefix(rows[0].Disclosure.Locale, "fr") || !strings.Contains(rows[0].Disclosure.Summary, "Google voit votre compte") {
		t.Fatalf("the catalogue with its disclosures was %s: %v", disclosed, err)
	}
	t.Logf("the signed catalogue answered %s", disclosed)
}
