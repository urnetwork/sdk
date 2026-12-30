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
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/releasesig"
	"github.com/urnetwork/sidecar"
)

// A release of the test's own and the compute policy its keys signed.
type testSidecarConnectionsRelease struct {
	releaseKeys releasesig.Keys
	policy      *sidecar.ComputePolicy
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

// What lists Google, with connect:google's text in English and French.
func testSidecarConnectionsGoogleChanges(t *testing.T) *sidecar.ComputePolicyChangeSet {
	t.Helper()
	services, err := json.Marshal([]map[string]any{testSidecarConnectionsGoogle()})
	if err != nil {
		t.Fatal(err)
	}
	return &sidecar.ComputePolicyChangeSet{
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
	}
}

// The policy after previous, or the first one, with changes, built as the pipeline builds one and signed by release.
func newTestSidecarConnectionsReleaseOf(t *testing.T, release *sidecar.ComputePolicySigningKeys, previous *sidecar.ComputePolicy, changes *sidecar.ComputePolicyChangeSet) *testSidecarConnectionsRelease {
	t.Helper()
	releaseKeys := release.Public()
	now := time.Now()
	builder := sidecar.NewComputePolicyBuilder(&sidecar.ComputePolicyBuilderArgs{ReleaseKeys: &releaseKeys})
	build, err := builder.Build(&sidecar.ComputePolicyBuildArgs{SignedAt: now, Previous: previous, Changes: changes})
	if err != nil {
		t.Fatalf("the test policy does not build: %v", err)
	}
	signatures, err := release.Sign(rand.Reader, sidecar.ComputePolicyNamespace, now, build.Document)
	if err != nil {
		t.Fatal(err)
	}
	return &testSidecarConnectionsRelease{releaseKeys: releaseKeys, policy: build.Policy, document: build.Document, signature: signatures[0],
		version: build.Policy.Version}
}

// Fresh release keys, and a first policy listing Google.
func newTestSidecarConnectionsRelease(t *testing.T) *testSidecarConnectionsRelease {
	t.Helper()
	changes := testSidecarConnectionsGoogleChanges(t)
	changes.Roots, changes.Tcb = newTestComputePolicyFloors(t)
	return newTestSidecarConnectionsReleaseOf(t, newTestComputePolicyKeys(t), nil, changes)
}

// Reads the connections of an enrolled app. The network's ACL engine installs the config's policy on its own goroutine: a
// read before that waits for the next install, then reads again. Answers how often it read.
type testSidecarConnectionsReads struct {
	ctx       context.Context
	installed chan struct{}
}

// Hears the installs from here on, so make it before the app opens.
func newTestSidecarConnectionsReads(t *testing.T, ctx context.Context) *testSidecarConnectionsReads {
	t.Helper()
	self := &testSidecarConnectionsReads{ctx: ctx, installed: make(chan struct{}, 1)}
	sidecar.SetTestHooks(&sidecar.TestHooks{Barrier: func(name string, key string) {
		if name == "acl_engine.install.after" {
			select {
			case self.installed <- struct{}{}:
			default:
			}
		}
	}})
	t.Cleanup(func() { sidecar.SetTestHooks(nil) })
	return self
}

func (self *testSidecarConnectionsReads) read(get func() (string, error)) (string, int, error) {
	total := 0
	for {
		data, reads, err := readTestSidecarConnectionsEnrolled(self.ctx, get)
		total += reads
		if !errors.Is(err, sidecar.ErrComputePolicyUnread) {
			return data, total, err
		}
		select {
		case <-self.installed:
		case <-self.ctx.Done():
			return data, total, err
		}
	}
}

// The app's core, enrolled and reopened over a release of the test's own, reads the signed catalogue: Google with its
// calendar feature in words, then with connect:google's French text at the policy's version.
func TestSidecarConnectionsServicesReadsASignedCatalogue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	release := newTestSidecarConnectionsRelease(t)
	readInstalled := newTestSidecarConnectionsReads(t, ctx).read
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

// Where newer policies are served: one, beyond the release's copy, once opened is closed. It counts what it is asked for.
type testSidecarConnectionsSource struct {
	*testSidecarConnectionsRelease
	opened     chan struct{}
	askedCount atomic.Int64
}

// See sidecar.ComputePolicySource.
func (self *testSidecarConnectionsSource) Policy(ctx context.Context, version uint64) ([]byte, []byte, error) {
	self.askedCount.Add(1)
	select {
	case <-self.opened:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	if version != self.version {
		return nil, nil, sidecar.ErrComputePolicySourceAbsent
	}
	return self.document, self.signature, nil
}

// See sidecar.ComputePolicySource.
func (self *testSidecarConnectionsSource) Ticket(ctx context.Context, day time.Time) ([]byte, error) {
	self.askedCount.Add(1)
	return nil, sidecar.ErrComputePolicySourceAbsent
}

// Hears that a page changed.
type testSidecarConnectionsHears chan struct{}

func (self testSidecarConnectionsHears) heard() {
	select {
	case self <- struct{}{}:
	default:
	}
}

func (self testSidecarConnectionsHears) ConnectionsViewChanged() { self.heard() }

func (self testSidecarConnectionsHears) CalendarsViewChanged() { self.heard() }

// An app carries the policy of its release, which can be from before Google was listed. Where nobody opens Connected
// services or Calendars the device asks for no newer one, though its services are read. A person opens either page, and in
// Calendars begins to add one, and does nothing else: the device fetches the newer policy by itself, and what is open
// offers Google, which it did not before.
func TestAnOpenPageOffersAServiceOfANewerList(t *testing.T) {
	for name, open := range map[string]func(t *testing.T, ctx context.Context, owner *Sidecar, hears testSidecarConnectionsHears) (offered func() bool, end func()){
		"connected services": func(t *testing.T, ctx context.Context, owner *Sidecar, hears testSidecarConnectionsHears) (func() bool, func()) {
			member := &testShownMember{}
			view := newSidecarConnectionsViewController(ctx, member, owner.connectionsSourceOf(member), defaultSidecarViewSettings(), defaultSidecarListSettings())
			view.AddListener(hears)
			view.Start()
			return func() bool { return sidecarConnectServiceOf(view.GetSnapshot().Services.getAll(), "google") != nil }, view.Close
		},
		"calendars": func(t *testing.T, ctx context.Context, owner *Sidecar, hears testSidecarConnectionsHears) (func() bool, func()) {
			member := &testShownMember{}
			view := newSidecarCalendarsViewController(ctx, member, &sidecarCalendarsCoreSource{owner: owner, connections: owner.connectionsSourceOf(member)},
				defaultSidecarCalendarsSettings())
			view.AddListener(hears)
			view.Start()
			// a calendar can be added once the page has read those there are, and OpenAdd does nothing before
			for snapshot := view.GetSnapshot(); snapshot.Add == nil; snapshot = view.GetSnapshot() {
				if snapshot.CanAdd {
					view.OpenAdd()
				}
				select {
				case <-hears:
				case <-ctx.Done():
					t.Fatalf("no calendar could be added, the page's calendars being %+v", snapshot.Read)
				}
			}
			return func() bool {
				add := view.GetSnapshot().Add
				return add != nil && slices.Contains(add.FormIds.getAll(), SidecarCalendarFormGoogle)
			}, view.Close
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
			defer cancel()
			keys := newTestComputePolicyKeys(t)
			roots, tcb := newTestComputePolicyFloors(t)
			carried := newTestSidecarConnectionsReleaseOf(t, keys, nil, &sidecar.ComputePolicyChangeSet{Roots: roots, Tcb: tcb})
			source := &testSidecarConnectionsSource{
				testSidecarConnectionsRelease: newTestSidecarConnectionsReleaseOf(t, keys, carried.policy, testSidecarConnectionsGoogleChanges(t)),
				opened:                        make(chan struct{}),
			}
			reads := newTestSidecarConnectionsReads(t, ctx)
			attest := sidecar.DefaultAttestSettings()
			owner := newTestTeamEnrolledOwnerWith(t, ctx, nil, func(settings *sidecar.SidecarSettings) { settings.Attest = attest })
			owner.local.SetConnectHost(&testSidecarConnectHost{})
			core := owner.local.Core()
			if err := sidecar.InstallComputePolicySourcesForTest(core, sidecar.NewComputePolicyVerifierForTest(attest, carried.releaseKeys, false),
				carried.document, carried.signature, source); err != nil {
				t.Fatal(err)
			}

			data, count, err := reads.read(owner.local.Connections().Services)
			if err != nil || data != "[]" {
				t.Fatalf("the release's list reads %s after %d reads: %v", data, count, err)
			}
			gate, err := core.ComputePolicyGate()
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-gate.Wanted():
				t.Fatal("a device where nobody opened a page asks for a newer policy")
			default:
			}
			if count := source.askedCount.Load(); count != 0 {
				t.Fatalf("a device where nobody opened a page made %d requests", count)
			}

			hears := make(testSidecarConnectionsHears, 1)
			offered, end := open(t, ctx, owner.local, hears)
			defer end()
			if offered() {
				t.Fatal("the page offers Google before the newer policy is here")
			}
			close(source.opened)
			for !offered() {
				select {
				case <-hears:
				case <-ctx.Done():
					t.Fatalf("the open page never offered Google, after %d requests", source.askedCount.Load())
				}
			}
		})
	}
}
