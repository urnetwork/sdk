//go:build !ios_extension

// The account warning may only show billing information belonging to the
// caller's personal network. All store responses are in-process fixtures.
package sdk

import (
	"context"
	"net/http"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// A warning sheet stays bound to one login. Returning to the same account,
// including with the same credential bytes, cannot revive an old prompt.
func TestAccountDeletionCurrentRequiresTheOriginalOpenSheet(t *testing.T) {
	byJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api := newTestingAccountDeletionApi(t, byJwt)
	sheet := api.OpenAccountDeletionViewController()
	defer sheet.Close()
	if !sheet.Current() {
		t.Fatal("the opening sign-in was lost")
	}
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestOtherNetworkId))
	if sheet.Current() {
		t.Fatal("an account switch kept the confirmation current")
	}
	api.SetByJwt(byJwt)
	if sheet.Current() {
		t.Fatal("returning to the same credential revived the confirmation")
	}
	reopened := api.OpenAccountDeletionViewController()
	reopened.Close()
	if reopened.Current() {
		t.Fatal("a closed sheet still accepted confirmation")
	}
}

// The original sheet warned about the Team's subscription and offered to
// cancel it. A Team sign-in must take the general caution without that link.
func TestAccountDeletionDoesNotOfferTeamBilling(t *testing.T) {
	store := &testingAccountDeletionServer{
		detailsBody: testingAccountDeletionDetails(
			testingAccountDeletionDetail("stripe", testingAccountDeletionPeriodEnd(5), "true", false, ""),
		),
	}
	byJwt := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId,
		"user_id":    credentialTestUserId,
		"member_id":  credentialTestKeyClientId,
	})
	fixture := newTestingAccountDeletion(t, store, byJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	snapshot := fixture.vc.GetSnapshot()
	if !snapshot.CheckFailed || snapshot.ShowWarning || snapshot.Subscriptions.Len() != 0 {
		t.Fatal("the self-account warning exposed Team billing")
	}
	if url, code := cancelPageFor(t, fixture.vc, SubscriptionStoreStripe); url != "" || code != AccountDeletionCancelPageErrorFailed {
		t.Fatal("the self-account warning offered Team cancellation")
	}
	if len(store.sentRequests()) != 0 {
		t.Fatalf("requested Team billing: %v", store.sentRequests())
	}
}

// A response for an old login cannot supply a subscription, even if the app
// switched back to identical token bytes before its response arrived.
func TestAccountDeletionWarningIgnoresPriorSignIn(t *testing.T) {
	byJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	fixture := newTestingAccountDeletion(t, &testingAccountDeletionServer{}, byJwt)
	api := fixture.vc.api
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		api.SetByJwt("")
		api.SetByJwt(byJwt)
		return []byte(testingAccountDeletionDetails(
			testingAccountDeletionDetail("apple", testingAccountDeletionPeriodEnd(4), "true", false, testingAccountDeletionAppStoreUrl),
		)), nil
	})
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	if snapshot := fixture.vc.GetSnapshot(); snapshot.ShowWarning || !snapshot.CheckFailed || snapshot.Subscriptions.Len() != 0 {
		t.Fatal("an earlier login supplied the account's subscription warning")
	}
}

// After conversion the same personal bearer can authenticate as a Team
// member. The server's refusal must invalidate the old cancellation link.
func TestAccountDeletionConversionClearsTheOldStoreLink(t *testing.T) {
	fixture := checkedAccountDeletion(t, testingAccountDeletionDetails(
		testingAccountDeletionDetail("apple", testingAccountDeletionPeriodEnd(4), "true", false, testingAccountDeletionAppStoreUrl),
	))
	onlyAccountDeletionSubscription(t, fixture.vc.GetSnapshot())
	fixture.server.setDetails("", http.StatusForbidden)
	fixture.vc.Refresh()
	fixture.waitCheckEnded(t)
	if snapshot := fixture.vc.GetSnapshot(); snapshot.ShowWarning || !snapshot.CheckFailed || snapshot.Subscriptions.Len() != 0 {
		t.Fatal("a forbidden warning refresh retained the old store link")
	}
	if url, code := cancelPageFor(t, fixture.vc, SubscriptionStoreApple); url != "" || code != AccountDeletionCancelPageErrorFailed {
		t.Fatal("a converted Team exposed a previous cancellation link")
	}
}

// With no API there is no account to check. The sheet can still be
// opened and closed without offering a store or any prior warning.
func TestAccountDeletionMissingApiCannotOfferBilling(t *testing.T) {
	vc := NewAccountDeletionViewControllerWithApi(t.Context(), nil)
	defer vc.Close()
	fixture := &testingAccountDeletion{vc: vc, ended: make(chan struct{}, 1)}
	vc.testingCheckEnded = func() { fixture.ended <- struct{}{} }
	vc.Start()
	fixture.waitCheckEnded(t)
	snapshot := vc.GetSnapshot()
	if vc.Current() || !snapshot.CheckFailed || snapshot.Checking || snapshot.ShowWarning || snapshot.Subscriptions.Len() != 0 {
		t.Fatal("missing API produced a current or billable deletion sheet")
	}
	if url, code := cancelPageFor(t, vc, SubscriptionStoreStripe); url != "" || code != AccountDeletionCancelPageErrorFailed {
		t.Fatal("missing API offered a cancellation link")
	}
}
