//go:build !ios_extension && !sidecar_page

package sdk

// account_deletion_view_controller_test.go -- the delete-account sheet's
// warning about store subscriptions (account_deletion_view_controller.go):
// which subscriptions it warns about, the page that cancels each, and what
// the sheet shows while the check runs or after it failed.
//
// The api runs against an in-process stand-in for GET /subscription/details
// and POST /stripe/customer-portal that answers the server's wire shapes.
// Waits are on the controller's own check-ended hook and listener calls.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

const testingAccountDeletionNetworkJwt = "synthetic-account-deletion-network-credential"

// synthetic store pages, as the server's manage_url would name them
const (
	testingAccountDeletionAppStoreUrl = "https://app-store.example/account/subscriptions"
	testingAccountDeletionPlayUrl     = "https://play-store.example/store/account/subscriptions?sku=supporter_monthly&package=com.example.app"
	testingAccountDeletionPortalUrl   = "https://billing-portal.example/session/synthetic"
)

// Answers GET /subscription/details and POST /stripe/customer-portal with the
// bodies it holds, and records the path, credential and body of each request.
type testingAccountDeletionServer struct {
	stateLock sync.Mutex
	// the details body, as the server sends it
	detailsBody string
	// a status to answer the details with, 0 for 200
	detailsStatus int
	// when set, a details request waits for it before it answers
	detailsGate chan struct{}
	// the portal body, as the server sends it
	portalBody string
	// a status to answer the portal with, 0 for 200
	portalStatus int
	requests     []string
	credentials  []string
	portalArgs   []string
	// where the network's content is (account_deletion_storage_test.go); none
	// answers as a server from before the sidecar
	storage *testingAccountDeletionStorage
	// the Teams left short (account_deletion_teams_test.go), as above
	teams *testingAccountDeletionTeams
}

func (self *testingAccountDeletionServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if strings.HasSuffix(requestUrl, "/account/removal-teams") {
			return self.teams.answer(byJwt)
		}
		if !strings.Contains(requestUrl, "/subscription/") {
			return self.storage.answer(ctx, t, requestUrl, byJwt)
		}
		gate := func() chan struct{} {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.requests = append(self.requests, "GET "+requestUrl)
			self.credentials = append(self.credentials, byJwt)
			return self.detailsGate
		}()
		if !strings.HasSuffix(requestUrl, "/subscription/details?account_deletion=true") {
			t.Errorf("unexpected get %s", requestUrl)
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.detailsStatus != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.detailsStatus, Status: http.StatusText(self.detailsStatus)}
		}
		return []byte(self.detailsBody), nil
	})
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.requests = append(self.requests, "POST "+requestUrl)
		self.credentials = append(self.credentials, byJwt)
		self.portalArgs = append(self.portalArgs, string(body))
		if !strings.HasSuffix(requestUrl, "/stripe/customer-portal?account_deletion=true") {
			t.Errorf("unexpected post %s", requestUrl)
		}
		if self.portalStatus != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.portalStatus, Status: http.StatusText(self.portalStatus)}
		}
		return []byte(self.portalBody), nil
	})
}

func (self *testingAccountDeletionServer) setDetails(body string, status int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.detailsBody = body
	self.detailsStatus = status
}

func (self *testingAccountDeletionServer) sentRequests() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.requests...)
}

func (self *testingAccountDeletionServer) sentCredentials() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.credentials...)
}

func (self *testingAccountDeletionServer) sentPortalArgs() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.portalArgs...)
}

// one GET /subscription/details entry as the server sends it. autoRenew is
// "true", "false", or "null" for a store the server could not ask.
func testingAccountDeletionDetail(store string, endTime time.Time, autoRenew string, cancelAtPeriodEnd bool, manageUrl string) string {
	return fmt.Sprintf(
		`{"store":%q,"plan":"supporter","cadence":"monthly","start_time":%q,"end_time":%q,"auto_renew":%s,"cancel_at_period_end":%t,"can_cancel":%t,"manage_url":%q}`,
		store,
		endTime.Add(-30*24*time.Hour).UTC().Format(time.RFC3339),
		endTime.UTC().Format(time.RFC3339),
		autoRenew,
		cancelAtPeriodEnd,
		store == SubscriptionStoreStripe,
		manageUrl,
	)
}

// a GET /subscription/details body with these entries
func testingAccountDeletionDetails(entries ...string) string {
	return fmt.Sprintf(
		`{"subscriptions":[%s],"has_stripe_customer":false,"update_time":"2026-12-08T00:00:00Z"}`,
		strings.Join(entries, ","),
	)
}

// a period end on a whole second, as the server's RFC 3339 times carry it
func testingAccountDeletionPeriodEnd(days int) time.Time {
	return time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Truncate(time.Second)
}

func newTestingAccountDeletionApi(t *testing.T, byJwt string) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://account-deletion.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close account deletion API: %v", err)
		}
	})
	if byJwt != "" {
		api.SetByJwt(byJwt)
	}
	return api
}

// A controller on an api that talks to a stand-in server, with its
// check-ended hook.
type testingAccountDeletion struct {
	vc     *AccountDeletionViewController
	server *testingAccountDeletionServer
	ended  chan struct{}
}

// Opens the controller over the server; nothing is checked before start.
func newTestingAccountDeletion(t *testing.T, server *testingAccountDeletionServer, byJwt string) *testingAccountDeletion {
	t.Helper()
	api := newTestingAccountDeletionApi(t, byJwt)
	server.install(t, api)
	vc := newAccountDeletionViewController(t.Context(), api, defaultAccountDeletionSettings())
	t.Cleanup(vc.Close)
	ended := make(chan struct{}, 16)
	vc.testingCheckEnded = func() {
		ended <- struct{}{}
	}
	return &testingAccountDeletion{vc: vc, server: server, ended: ended}
}

// Waits until a check's end was applied.
func (self *testingAccountDeletion) waitCheckEnded(t *testing.T) {
	t.Helper()
	select {
	case <-self.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the check did not end")
	}
}

// Opens the controller over a server that answers details, starts it, and
// waits for its check to end.
func checkedAccountDeletion(t *testing.T, details string) *testingAccountDeletion {
	t.Helper()
	fixture := newTestingAccountDeletion(t, &testingAccountDeletionServer{detailsBody: details}, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	return fixture
}

// Records every snapshot.
type testingAccountDeletionListener struct {
	snapshots chan *AccountDeletionSnapshot
}

func newTestingAccountDeletionListener() *testingAccountDeletionListener {
	return &testingAccountDeletionListener{snapshots: make(chan *AccountDeletionSnapshot, 64)}
}

func (self *testingAccountDeletionListener) AccountDeletionChanged(snapshot *AccountDeletionSnapshot) {
	self.snapshots <- snapshot
}

// Waits for a snapshot that satisfies done, or fails.
func (self *testingAccountDeletionListener) until(t *testing.T, message string, done func(*AccountDeletionSnapshot) bool) *AccountDeletionSnapshot {
	t.Helper()
	for {
		select {
		case snapshot := <-self.snapshots:
			if done(snapshot) {
				return snapshot
			}
		case <-time.After(30 * time.Second):
			t.Fatal(message)
			return nil
		}
	}
}

// Records the one answer of a CancelPage.
type testingCancelPageCallback struct {
	pages chan [2]string
}

func (self *testingCancelPageCallback) Result(url string, errorId string) {
	self.pages <- [2]string{url, errorId}
}

// Asks the controller for the store's cancel page and waits for its answer:
// the url and the error id.
func cancelPageFor(t *testing.T, vc *AccountDeletionViewController, store string) (string, string) {
	t.Helper()
	callback := &testingCancelPageCallback{pages: make(chan [2]string, 2)}
	vc.CancelPage(store, callback)
	select {
	case page := <-callback.pages:
		return page[0], page[1]
	case <-time.After(30 * time.Second):
		t.Fatalf("no cancel page for %s", store)
		return "", ""
	}
}

func testingAccountDeletionSubscriptions(snapshot *AccountDeletionSnapshot) []*AccountDeletionSubscription {
	subscriptions := []*AccountDeletionSubscription{}
	for i := 0; i < snapshot.Subscriptions.Len(); i += 1 {
		subscriptions = append(subscriptions, snapshot.Subscriptions.Get(i))
	}
	return subscriptions
}

// The only subscription the snapshot warns about, or fails.
func onlyAccountDeletionSubscription(t *testing.T, snapshot *AccountDeletionSnapshot) *AccountDeletionSubscription {
	t.Helper()
	subscriptions := testingAccountDeletionSubscriptions(snapshot)
	if len(subscriptions) != 1 {
		t.Fatalf("expected one subscription to warn about, got %d", len(subscriptions))
	}
	connect.AssertEqual(t, snapshot.ShowWarning, true)
	connect.AssertEqual(t, snapshot.Checking, false)
	connect.AssertEqual(t, snapshot.CheckFailed, false)
	return subscriptions[0]
}

// A network with no subscription: the check answers, and there is nothing to
// warn about. The check carries the network credential the api keeps.
func TestAccountDeletionNoSubscriptionNoWarning(t *testing.T) {
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails())
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Checking, false)
	connect.AssertEqual(t, snapshot.CheckFailed, false)
	connect.AssertEqual(t, snapshot.ShowWarning, false)
	connect.AssertEqual(t, snapshot.Subscriptions.Len(), 0)
	connect.AssertEqual(t, fixture.server.sentRequests(), []string{"GET https://account-deletion.example/subscription/details?account_deletion=true"})
	connect.AssertEqual(t, fixture.server.sentCredentials(), []string{testingAccountDeletionNetworkJwt})

	// a body with no list at all, as for a network that never subscribed
	fixture = checkedAccountDeletion(t, `{"has_stripe_customer":false,"update_time":"2026-12-08T00:00:00Z"}`)
	connect.AssertEqual(t, fixture.vc.GetSnapshot().ShowWarning, false)
}

// An App Store subscription that renews: warned about with its period end and
// the App Store's page from the details. Deleting the account does not stop
// it: only its customer can cancel it.
func TestAccountDeletionWarnsAboutAppStoreSubscription(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(12)
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
		testingAccountDeletionDetail("apple", periodEnd, "true", false, testingAccountDeletionAppStoreUrl),
	))
	subscription := onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	connect.AssertEqual(t, subscription.Store, SubscriptionStoreApple)
	connect.AssertEqual(t, subscription.PeriodEndTime, periodEnd.UnixMilli())
	connect.AssertEqual(t, subscription.DeletionCancels, false)
	connect.AssertEqual(t, subscription.CancelUrl, testingAccountDeletionAppStoreUrl)

	url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreApple)
	connect.AssertEqual(t, url, testingAccountDeletionAppStoreUrl)
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorNone)
	// the App Store's page is the details', with no request of its own
	connect.AssertEqual(t, len(fixture.server.sentRequests()), 1)
}

// A Google Play subscription that renews: warned about, with Play's page for
// the subscription from the details. Deleting the account cancels it.
func TestAccountDeletionWarnsAboutGooglePlaySubscription(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(20)
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
		testingAccountDeletionDetail("google", periodEnd, "true", false, testingAccountDeletionPlayUrl),
	))
	subscription := onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	connect.AssertEqual(t, subscription.Store, SubscriptionStoreGoogle)
	connect.AssertEqual(t, subscription.PeriodEndTime, periodEnd.UnixMilli())
	connect.AssertEqual(t, subscription.DeletionCancels, true)
	connect.AssertEqual(t, subscription.CancelUrl, testingAccountDeletionPlayUrl)

	url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreGoogle)
	connect.AssertEqual(t, url, testingAccountDeletionPlayUrl)
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorNone)
	connect.AssertEqual(t, len(fixture.server.sentRequests()), 1)
}

// A Stripe subscription that renews: warned about, and deleting the account
// cancels it. Its cancel page is a billing portal session made on tap, with
// the network credential, since a portal link expires minutes after it is
// made: none is in the snapshot.
func TestAccountDeletionWarnsAboutStripeSubscription(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(5)
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("stripe", periodEnd, "true", false, ""),
		),
		portalBody: fmt.Sprintf(`{"url":%q}`, testingAccountDeletionPortalUrl),
	}
	fixture := newTestingAccountDeletion(t, server, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	subscription := onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	connect.AssertEqual(t, subscription.Store, SubscriptionStoreStripe)
	connect.AssertEqual(t, subscription.PeriodEndTime, periodEnd.UnixMilli())
	connect.AssertEqual(t, subscription.DeletionCancels, true)
	connect.AssertEqual(t, subscription.CancelUrl, "")
	connect.AssertEqual(t, len(server.sentRequests()), 1)

	url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
	connect.AssertEqual(t, url, testingAccountDeletionPortalUrl)
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorNone)
	connect.AssertEqual(t, server.sentRequests(), []string{
		"GET https://account-deletion.example/subscription/details?account_deletion=true",
		"POST https://account-deletion.example/stripe/customer-portal?account_deletion=true",
	})
	// the portal's home, where the subscription is cancelled
	connect.AssertEqual(t, server.sentPortalArgs(), []string{"{}"})
	for _, credential := range server.sentCredentials() {
		connect.AssertEqual(t, credential, testingAccountDeletionNetworkJwt)
	}

	// each tap makes a new session
	url, _ = cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
	connect.AssertEqual(t, url, testingAccountDeletionPortalUrl)
	connect.AssertEqual(t, len(server.sentPortalArgs()), 2)
}

// A subscription the customer already set not to renew is not warned about,
// in any store: renewal switched off (auto_renew false) or set to run out at
// the end of the period (cancel_at_period_end).
func TestAccountDeletionNoWarningForSubscriptionSetNotToRenew(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(9)
	for _, c := range []struct {
		store             string
		autoRenew         string
		cancelAtPeriodEnd bool
	}{
		{store: "apple", autoRenew: "false", cancelAtPeriodEnd: true},
		{store: "apple", autoRenew: "false", cancelAtPeriodEnd: false},
		{store: "google", autoRenew: "false", cancelAtPeriodEnd: true},
		{store: "google", autoRenew: "false", cancelAtPeriodEnd: false},
		{store: "stripe", autoRenew: "false", cancelAtPeriodEnd: true},
		// a store lookup that failed after the cancel was seen
		{store: "stripe", autoRenew: "null", cancelAtPeriodEnd: true},
	} {
		fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
			testingAccountDeletionDetail(c.store, periodEnd, c.autoRenew, c.cancelAtPeriodEnd, testingAccountDeletionAppStoreUrl),
		))
		snapshot := fixture.vc.GetSnapshot()
		if snapshot.ShowWarning || snapshot.Subscriptions.Len() != 0 || snapshot.Checking || snapshot.CheckFailed {
			t.Errorf("%s auto_renew %s cancel_at_period_end %t: warning %t with %d subscriptions (checking %t, failed %t)",
				c.store, c.autoRenew, c.cancelAtPeriodEnd, snapshot.ShowWarning, snapshot.Subscriptions.Len(), snapshot.Checking, snapshot.CheckFailed)
		}
		url, errorId := cancelPageFor(t, fixture.vc, ClassifySubscriptionStore(c.store))
		connect.AssertEqual(t, url, "")
		connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorFailed)
	}
}

// A store the server could not ask (auto_renew null) may still bill: it is
// warned about, as a missed warning costs the customer a charge.
func TestAccountDeletionWarnsWhenRenewalUnknown(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(30)
	for _, store := range []string{"apple", "google", "stripe"} {
		fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
			testingAccountDeletionDetail(store, periodEnd, "null", false, ""),
		))
		subscription := onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
		connect.AssertEqual(t, subscription.Store, store)
		connect.AssertEqual(t, subscription.PeriodEndTime, periodEnd.UnixMilli())
	}
}

// A payment that never renews is not warned about: a one-time crypto year, a
// gift, a manual grant, Pay with Gamma (the deletion turns its renewal off),
// or a store this sdk does not know.
func TestAccountDeletionNoWarningForPaymentsThatNeverRenew(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(200)
	entries := []string{}
	for _, store := range []string{"solana", "monero", "zcash", "bittensor", "bitcoin", "ethereum", "gift", "manual", "x402", "gamma", ""} {
		// renewal on, as a store that misreports would say
		entries = append(entries, testingAccountDeletionDetail(store, periodEnd, "true", false, ""))
	}
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(entries...))
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ShowWarning, false)
	connect.AssertEqual(t, snapshot.Subscriptions.Len(), 0)
	connect.AssertEqual(t, snapshot.CheckFailed, false)
}

// A network billed by several stores is warned about each, the App Store's
// first (deleting the account does not stop it), then Google Play's, then
// Stripe's, alongside a payment that never renews.
func TestAccountDeletionWarnsAboutEveryStoreAppStoreFirst(t *testing.T) {
	stripeEnd := testingAccountDeletionPeriodEnd(3)
	playEnd := testingAccountDeletionPeriodEnd(4)
	appleEnd := testingAccountDeletionPeriodEnd(6)
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
		testingAccountDeletionDetail("stripe", stripeEnd, "true", false, ""),
		testingAccountDeletionDetail("solana", testingAccountDeletionPeriodEnd(300), "false", false, ""),
		testingAccountDeletionDetail("google", playEnd, "true", false, testingAccountDeletionPlayUrl),
		testingAccountDeletionDetail("apple", appleEnd, "true", false, testingAccountDeletionAppStoreUrl),
	))
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ShowWarning, true)
	stores := []string{}
	periodEnds := []int64{}
	for _, subscription := range testingAccountDeletionSubscriptions(snapshot) {
		stores = append(stores, subscription.Store)
		periodEnds = append(periodEnds, subscription.PeriodEndTime)
	}
	connect.AssertEqual(t, stores, []string{SubscriptionStoreApple, SubscriptionStoreGoogle, SubscriptionStoreStripe})
	connect.AssertEqual(t, periodEnds, []int64{appleEnd.UnixMilli(), playEnd.UnixMilli(), stripeEnd.UnixMilli()})
}

// The App Store and Google Play pages come from the details; an entry without
// an https manage_url opens the store's subscriptions page.
func TestAccountDeletionStorePageWithoutManageUrl(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(10)
	for _, manageUrl := range []string{"", "http://app-store.example/insecure", "javascript:alert(1)"} {
		fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
			testingAccountDeletionDetail("apple", periodEnd, "true", false, manageUrl),
			testingAccountDeletionDetail("google", periodEnd, "true", false, manageUrl),
		))
		subscriptions := testingAccountDeletionSubscriptions(fixture.vc.GetSnapshot())
		if len(subscriptions) != 2 {
			t.Fatalf("manage_url %q: %d subscriptions", manageUrl, len(subscriptions))
		}
		connect.AssertEqual(t, subscriptions[0].CancelUrl, accountDeletionAppStoreSubscriptionsUrl)
		connect.AssertEqual(t, subscriptions[1].CancelUrl, accountDeletionGooglePlaySubscriptionsUrl)
	}
}

// The sheet holds its delete button until the first check ends: the snapshot
// says it is checking from the start, the listener hears it, and the warning
// comes with the answer.
func TestAccountDeletionChecksBeforeTheConfirmation(t *testing.T) {
	gate := make(chan struct{})
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("apple", testingAccountDeletionPeriodEnd(12), "true", false, testingAccountDeletionAppStoreUrl),
		),
		detailsGate: gate,
	}
	fixture := newTestingAccountDeletion(t, server, testingAccountDeletionNetworkJwt)
	listener := newTestingAccountDeletionListener()
	defer fixture.vc.AddAccountDeletionListener(listener).Close()

	// before the check starts, too
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Checking, true)
	connect.AssertEqual(t, snapshot.ShowWarning, false)

	fixture.vc.Start()
	snapshot = listener.until(t, "no checking snapshot", func(s *AccountDeletionSnapshot) bool { return true })
	connect.AssertEqual(t, snapshot.Checking, true)
	connect.AssertEqual(t, snapshot.CheckFailed, false)
	connect.AssertEqual(t, snapshot.ShowWarning, false)
	// nothing to cancel before the answer
	url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreApple)
	connect.AssertEqual(t, url, "")
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorFailed)

	close(gate)
	fixture.waitCheckEnded(t)
	snapshot = listener.until(t, "no answered snapshot", func(s *AccountDeletionSnapshot) bool { return !s.Checking })
	connect.AssertEqual(t, snapshot.ShowWarning, true)
	connect.AssertEqual(t, snapshot.Subscriptions.Get(0).Store, SubscriptionStoreApple)
}

// A check that fails before any answered shows the general caution and holds
// nothing; Refresh checks again, says so, and the answer replaces the caution.
func TestAccountDeletionFailedCheckShowsTheCaution(t *testing.T) {
	server := &testingAccountDeletionServer{detailsStatus: http.StatusServiceUnavailable}
	fixture := newTestingAccountDeletion(t, server, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Checking, false)
	connect.AssertEqual(t, snapshot.CheckFailed, true)
	connect.AssertEqual(t, snapshot.ShowWarning, false)

	server.setDetails(testingAccountDeletionDetails(
		testingAccountDeletionDetail("google", testingAccountDeletionPeriodEnd(15), "true", false, testingAccountDeletionPlayUrl),
	), 0)
	gate := make(chan struct{})
	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.detailsGate = gate
	}()
	fixture.vc.Refresh()
	snapshot = fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Checking, true)
	connect.AssertEqual(t, snapshot.CheckFailed, false)

	close(gate)
	fixture.waitCheckEnded(t)
	subscription := onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	connect.AssertEqual(t, subscription.Store, SubscriptionStoreGoogle)
}

// An api that holds only a client token sends nothing: the check fails, and
// the sheet shows its caution.
func TestAccountDeletionWithoutTheNetworkCredentialSendsNothing(t *testing.T) {
	clientToken, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
		"network_id": NewId().String(),
		"client_id":  NewId().String(),
	}).SignedString([]byte("synthetic-account-deletion-key"))
	if err != nil {
		t.Fatal(err)
	}
	server := &testingAccountDeletionServer{detailsBody: testingAccountDeletionDetails()}
	fixture := newTestingAccountDeletion(t, server, clientToken)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.CheckFailed, true)
	connect.AssertEqual(t, snapshot.ShowWarning, false)
	connect.AssertEqual(t, len(server.sentRequests()), 0)
}

// Once a check answered, a refresh that fails keeps that answer, and one that
// answers replaces it: the customer cancelled at the store meanwhile.
func TestAccountDeletionRefreshKeepsTheLastAnswer(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(12)
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
		testingAccountDeletionDetail("apple", periodEnd, "true", false, testingAccountDeletionAppStoreUrl),
	))
	onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())

	fixture.server.setDetails("", http.StatusBadGateway)
	fixture.vc.Refresh()
	// a refresh after an answer holds nothing while it runs
	connect.AssertEqual(t, fixture.vc.GetSnapshot().Checking, false)
	fixture.waitCheckEnded(t)
	subscription := onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	connect.AssertEqual(t, subscription.Store, SubscriptionStoreApple)

	fixture.server.setDetails(testingAccountDeletionDetails(
		testingAccountDeletionDetail("apple", periodEnd, "false", true, testingAccountDeletionAppStoreUrl),
	), 0)
	fixture.vc.Refresh()
	fixture.waitCheckEnded(t)
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ShowWarning, false)
	connect.AssertEqual(t, snapshot.CheckFailed, false)
	connect.AssertEqual(t, snapshot.Subscriptions.Len(), 0)
	connect.AssertEqual(t, len(fixture.server.sentRequests()), 3)
}

// A Stripe billing portal that did not open answers failed, and the sheet
// can tap again; so does a store the snapshot does not list.
func TestAccountDeletionCancelPageFailures(t *testing.T) {
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("stripe", testingAccountDeletionPeriodEnd(5), "true", false, ""),
		),
	}
	fixture := newTestingAccountDeletion(t, server, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)

	for _, c := range []struct {
		portalBody   string
		portalStatus int
	}{
		{portalBody: `{"error":{"code":"no_customer","message":"No stripe customer found"}}`},
		{portalBody: `{"error":{"code":"store_unavailable","message":"Could not open the billing portal. Please try again."}}`},
		{portalStatus: http.StatusInternalServerError},
		// not a page to open
		{portalBody: `{"url":"http://billing-portal.example/insecure"}`},
		{portalBody: `{}`},
	} {
		func() {
			server.stateLock.Lock()
			defer server.stateLock.Unlock()
			server.portalBody = c.portalBody
			server.portalStatus = c.portalStatus
		}()
		url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
		if url != "" || errorId != AccountDeletionCancelPageErrorFailed {
			t.Errorf("portal %q status %d: url %q error %q", c.portalBody, c.portalStatus, url, errorId)
		}
	}

	for _, store := range []string{SubscriptionStoreApple, SubscriptionStoreGoogle, "", "solana"} {
		url, errorId := cancelPageFor(t, fixture.vc, store)
		if url != "" || errorId != AccountDeletionCancelPageErrorFailed {
			t.Errorf("%q: url %q error %q", store, url, errorId)
		}
	}
}

// The Stripe billing portal needs the network credential. When the server
// rejects it (a 401 on the portal itself, which drops it from the api), or the
// api no longer holds it (the next tap, refused before it is sent: not_sent),
// no portal opens until the person signs in again, and the sheet says so
// (owner 2026-12-17). Both answered failed, which reads "try again", a tap
// that can never work. Another failure still answers failed.
func TestAccountDeletionCancelPageAfterARejectedNetworkCredentialSaysSignInAgain(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("stripe", testingAccountDeletionPeriodEnd(5), "true", false, ""),
		),
		portalStatus: http.StatusUnauthorized,
	}
	fixture := newTestingAccountDeletion(t, server, networkJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	connect.AssertEqual(t, fixture.vc.api.HasNetworkCredential(), true)

	// the server rejects the credential the portal carried
	url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
	connect.AssertEqual(t, url, "")
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorSignInAgain)
	connect.AssertEqual(t, len(server.sentPortalArgs()), 1)
	connect.AssertEqual(t, fixture.vc.api.HasNetworkCredential(), false)

	// the next tap is refused before it is sent
	url, errorId = cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
	connect.AssertEqual(t, url, "")
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorSignInAgain)
	connect.AssertEqual(t, len(server.sentPortalArgs()), 1)
}

// A sheet whose sign-in another one replaced opens no page and asks for no
// sign-in: the person has one, and the sheet isn't its own.
func TestAccountDeletionCancelPageAfterAnotherSignInFails(t *testing.T) {
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("stripe", testingAccountDeletionPeriodEnd(5), "true", false, ""),
		),
	}
	fixture := newTestingAccountDeletion(t, server, credentialTestNetworkJwt(t, credentialTestNetworkId))
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())

	fixture.vc.api.SetByJwt(credentialTestNetworkJwt(t, connect.NewId().String()))
	url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
	connect.AssertEqual(t, url, "")
	connect.AssertEqual(t, errorId, AccountDeletionCancelPageErrorFailed)
	connect.AssertEqual(t, len(server.sentPortalArgs()), 0)
}

// A busy server or a failure the server did not pin on the credential is
// still failed: tapping again may work.
func TestAccountDeletionCancelPageOtherFailuresStayFailed(t *testing.T) {
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("stripe", testingAccountDeletionPeriodEnd(5), "true", false, ""),
		),
	}
	fixture := newTestingAccountDeletion(t, server, credentialTestNetworkJwt(t, credentialTestNetworkId))
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusForbidden, http.StatusInternalServerError} {
		func() {
			server.stateLock.Lock()
			defer server.stateLock.Unlock()
			server.portalStatus = status
		}()
		url, errorId := cancelPageFor(t, fixture.vc, SubscriptionStoreStripe)
		if url != "" || errorId != AccountDeletionCancelPageErrorFailed {
			t.Errorf("status %d: url %q error %q", status, url, errorId)
		}
	}
	connect.AssertEqual(t, fixture.vc.api.HasNetworkCredential(), true)
}

// The snapshot reaches the web (the account host) as json: snake_case keys,
// the subscriptions an array.
func TestAccountDeletionSnapshotJson(t *testing.T) {
	periodEnd := testingAccountDeletionPeriodEnd(12)
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
		testingAccountDeletionDetail("apple", periodEnd, "true", false, testingAccountDeletionAppStoreUrl),
	))
	b, err := json.Marshal(fixture.vc.GetSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(
		`{"checking":false,"check_failed":false,"show_warning":true,"subscriptions":[{"store":"apple","period_end_time":%d,"deletion_cancels":false,"cancel_url":%q}],"storage":"","other_network":false,"teams":[],"teams_unread":false}`,
		periodEnd.UnixMilli(),
		testingAccountDeletionAppStoreUrl,
	)
	connect.AssertEqual(t, string(b), want)
}

// Close ends a check in flight: no answer is applied after it.
func TestAccountDeletionCloseEndsTheCheck(t *testing.T) {
	gate := make(chan struct{})
	server := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("apple", testingAccountDeletionPeriodEnd(12), "true", false, testingAccountDeletionAppStoreUrl),
		),
		detailsGate: gate,
	}
	fixture := newTestingAccountDeletion(t, server, testingAccountDeletionNetworkJwt)
	fixture.vc.Start()
	fixture.vc.Close()
	fixture.waitCheckEnded(t)
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ShowWarning, false)
	connect.AssertEqual(t, snapshot.Checking, true)
	// a refresh after Close sends nothing
	fixture.vc.Refresh()
	connect.AssertEqual(t, len(server.sentRequests()) <= 1, true)
	close(gate)
}
