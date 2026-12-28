//go:build !ios_extension && !js

package sdk

// Buying with the account's own sign-in, where no device's token buys: a press alone
// asks for it and presents it, and nothing else is ever sent in its place. Every
// payment here is a fake's.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func (self *testComputeApiService) postedBy() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	posters := self.posters
	self.posters = nil
	return posters
}

// An Api of an app whose device runs, with no sign-in of the account's own, as after
// a restart of a desktop app.
func newTestComputeDeviceApi(t *testing.T) (service *testComputeApiService, api *Api, deviceJwt string) {
	t.Helper()
	service, api = newTestComputeApi(t)
	deviceJwt = credentialTestClientJwt(t, testComputeNetworkId, "device")
	api.SetByJwt("")
	installTestDeviceByJwt(t, api, nil, deviceJwt, nil)
	connect.AssertEqual(t, api.HasNetworkCredential(), false)
	return service, api, deviceJwt
}

// A catalog as a device reads it where only the account's own sign-in buys.
func testComputeSignedInCatalog(accountFirst bool) *sidecarComputeCatalog {
	return testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
		catalog.buysSignedIn, catalog.accountFirst = true, accountFirst
	})
}

// Only the sign-in of this device's own person in its own network counts.
func TestSidecarComputeAccountSignInIsThePersonsOwn(t *testing.T) {
	_, api, _ := newTestComputeDeviceApi(t)
	with := func(change gojwt.MapClaims) string {
		claims := gojwt.MapClaims{"network_id": testComputeNetworkId, "user_id": credentialTestUserId, "network_name": "test"}
		maps.Copy(claims, change)
		return credentialTestJwt(t, claims)
	}
	for _, test := range []struct {
		name  string
		byJwt string
		buys  bool
	}{
		{"none", "", false},
		{"the person's", with(nil), true},
		{"an API key's", with(gojwt.MapClaims{"api_key_id": NewId().String()}), false},
		{"another person's", with(gojwt.MapClaims{"user_id": NewId().String()}), false},
		{"another network's", with(gojwt.MapClaims{"network_id": credentialTestOtherNetworkId}), false},
		{"a device's", with(gojwt.MapClaims{"client_id": credentialTestKeyClientId}), false},
		{"a key", apiKeyPrefix + "synthetic", false},
	} {
		api.mutex.Lock()
		api.networkByJwt = test.byJwt
		api.mutex.Unlock()
		want := ""
		if test.buys {
			want = test.byJwt
		}
		if byJwt := api.computeAccountSignIn(); byJwt != want {
			t.Errorf("%s: %q", test.name, byJwt)
		}
	}
}

// Over the account's routes: the device's token is sent to none that costs money,
// and the account's own sign-in alone is.
func TestSidecarComputeApiBuysWithTheAccountsSignIn(t *testing.T) {
	service, api, _ := newTestComputeDeviceApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	// until a Sidecar is set up here, the plans show only with that sign-in
	service.set("GET /compute/tiers", http.StatusForbidden, `{"code":"credential_refused","owner_sign_in":true}`)
	_, err := source.tiers(t.Context())
	errorId, _ := sidecarComputeActErrorOf(err)
	connect.AssertEqual(t, errorId, SidecarComputeErrorSignInAgain)
	service.set("GET /compute/tiers", 0, "{"+fmt.Sprintf(testComputeApiPlans, int64(14_990_000_000))+
		`,"network_plan":"community","sales_open":true,"credit_open":true,"may_buy":false,"buys_signed_in":true,`+testComputeApiPaygo+"}")
	service.set("POST /compute/checkout", 0, testComputeApiPage)
	service.set("POST /pay/crypto/intent", 0, testComputeApiInvoice(nil))
	service.set("POST /compute/paygo", 0, `{"state":"off","threshold_nano_usd":5000000000,"block_nano_usd":5000000000,`+
		`"bill_at_nano_usd":50000000000,"cap_nano_usd":200000000000,"period_blocks_nano_usd":0}`)
	shown, err := source.tiers(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []bool{shown.mayBuy, shown.buysSignedIn, shown.accountFirst}, []bool{true, true, true})
	acts := map[string]func() error{
		"a plan": func() error {
			_, err := source.subscribe(t.Context(), shown, "mini")
			return err
		},
		"credit by card": func() error {
			_, _, err := source.buyCredits(t.Context(), shown, 20, sidecarComputeMethodCard)
			return err
		},
		"credit in a coin": func() error {
			_, _, err := source.buyCredits(t.Context(), shown, 20, CryptoAssetBtc)
			return err
		},
		"pay as you go": func() error {
			_, err := source.setPaygo(t.Context(), nil)
			return err
		},
	}
	for name, act := range acts {
		errorId, refused := sidecarComputeActErrorOf(act())
		connect.AssertEqual(t, []any{name, errorId, refused, len(service.postedBy())}, []any{name, SidecarComputeErrorSignInAgain, true, 0})
	}

	accountJwt := credentialTestNetworkJwt(t, testComputeNetworkId)
	connect.AssertEqual(t, api.keepAccountSignIn(accountJwt, nil), AccountSignInKept)
	connect.AssertEqual(t, source.current(), true)
	for name, act := range acts {
		if err := act(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		connect.AssertEqual(t, service.postedBy(), []string{accountJwt})
	}
	shown, err = source.tiers(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, shown.accountFirst, false)

	// one who may not is told so, and a guest adds a sign-in first
	for code, want := range map[string]string{"may_not_buy": SidecarComputeErrorMayNotBuy, "guest_sign_in_required": SidecarComputeErrorGuest} {
		service.set("POST /compute/checkout", http.StatusForbidden, `{"code":"`+code+`"}`)
		errorId, refused := sidecarComputeActErrorOf(acts["credit by card"]())
		connect.AssertEqual(t, []any{errorId, refused}, []any{want, true})
	}
}

// Where the service knows the member by their device, that device still buys.
func TestSidecarComputeApiDeviceOfAMemberBuys(t *testing.T) {
	service, api, deviceJwt := newTestComputeDeviceApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	service.set("POST /compute/checkout", 0, testComputeApiPage)
	shown, err := source.tiers(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, shown.accountFirst, false)
	_, err = source.subscribe(t.Context(), shown, "mini")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, service.postedBy(), []string{deviceJwt})
}

// Over the core: the device reads, and the person buys at the price they saw.
func TestSidecarComputeCoreBuysWithTheAccountsSignIn(t *testing.T) {
	service, api, _ := newTestComputeDeviceApi(t)
	networkId, err := sidecar.ParseId(testComputeNetworkId)
	connect.AssertEqual(t, err, nil)
	tiersOf := func(monthNanoUsd int64, mayBuy bool) *sidecar.ComputeTiers {
		plans := []*sidecar.ComputePlan{{Plan: "community"}, {Plan: "network_pro"}}
		for _, tier := range []string{"mini", "pro", "ultra"} {
			plans = append(plans, &sidecar.ComputePlan{Plan: tier, Tier: tier, MonthNanoUsd: monthNanoUsd})
		}
		return &sidecar.ComputeTiers{
			NetworkPlan: "community", Plans: append(plans, &sidecar.ComputePlan{Plan: "team"}),
			Paygo: &sidecar.ComputePaygo{State: "off"}, PriceList: json.RawMessage(`{}`), SalesOpen: true, CreditOpen: true, MayBuy: mayBuy,
		}
	}
	serve := func(tiers *sidecar.ComputeTiers) {
		answer, err := json.Marshal(tiers)
		connect.AssertEqual(t, err, nil)
		service.set("GET /compute/tiers", 0, string(answer))
	}
	serve(tiersOf(20, true))
	service.set("POST /compute/checkout", 0, testComputeApiPage)

	read := tiersOf(20, false)
	read.NetworkId, read.BuysSignedIn = &networkId, true
	shown, err := sidecarComputeCatalogOf(read)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []bool{shown.mayBuy, shown.buysSignedIn}, []bool{true, true})
	daemon := newTestComputeDaemon(map[string]any{})
	source := &sidecarComputePlansCoreSource{compute: newSidecarCompute(&sidecarComputeArgs{remote: daemon}), api: api}
	subscribe := func() []any {
		if _, err := source.subscribe(t.Context(), shown, "mini"); err != nil {
			errorId, refused := sidecarComputeActErrorOf(err)
			return []any{errorId, refused}
		}
		return []any{"", false}
	}
	connect.AssertEqual(t, subscribe(), []any{SidecarComputeErrorSignInAgain, true})
	_, _, err = source.buyCredits(t.Context(), shown, 25, sidecarComputeMethodCard)
	errorId, _ := sidecarComputeActErrorOf(err)
	connect.AssertEqual(t, []any{errorId, len(service.postedBy())}, []any{SidecarComputeErrorSignInAgain, 0})

	accountJwt := credentialTestNetworkJwt(t, testComputeNetworkId)
	connect.AssertEqual(t, api.keepAccountSignIn(accountJwt, nil), AccountSignInKept)
	connect.AssertEqual(t, subscribe(), []any{"", false})
	page, _, err := source.buyCredits(t.Context(), shown, 25, sidecarComputeMethodCard)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, page.url, "https://checkout.stripe.com/c/pay/test")
	connect.AssertEqual(t, service.postedBy(), []string{accountJwt, accountJwt})

	// a price that moved, or one who may not buy, sends nothing
	serve(tiersOf(21, true))
	connect.AssertEqual(t, subscribe(), []any{SidecarComputeErrorOfferChanged, true})
	serve(tiersOf(20, false))
	connect.AssertEqual(t, subscribe(), []any{SidecarComputeErrorMayNotBuy, true})
	connect.AssertEqual(t, len(service.postedBy()), 0)
	// and the device was asked to buy nothing
	connect.AssertEqual(t, slices.ContainsFunc(daemon.taken(), func(call testComputeDaemonCall) bool {
		return call.method == sidecarControlMethodComputeCheckout || call.method == sidecarControlMethodComputeInvoice
	}), false)
}

// The sheet says that a sign-in comes first. The press asks for it, and the payment
// goes on by itself once it is there, for a plan and for credit.
func TestSidecarComputeAccountSignInComesFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, sheet := range []string{SidecarComputeSheetPlans, SidecarComputeSheetCredits} {
			act, bought := SidecarComputeActPlan, "subscribe"
			if sheet == SidecarComputeSheetCredits {
				act, bought = SidecarComputeActCredits, "credits"
			}
			source := testComputeGuestSource()
			source.catalog, source.noAccountSignIn = testComputeSignedInCatalog(true), true
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
			holder.vc.Open(sheet, "")
			snapshot := holder.ready(act)
			connect.AssertEqual(t, []any{sheet, snapshot.MayBuy, snapshot.Button.AccountSignInFirst, snapshot.Handoffs.Len()}, []any{sheet, true, true, 0})
			holder.vc.Proceed(snapshot.Button.OfferId)
			handoff := holder.take(SidecarComputeHandoffAccountSignIn)
			snapshot = holder.purchase(SidecarComputePurchaseAccountSignIn)
			connect.AssertEqual(t, []any{snapshot.Button.Act, snapshot.Button.State, snapshot.Purchase.MoneyMoved},
				[]any{SidecarComputeActAccountSignIn, SidecarComputeButtonReady, SidecarComputeMoneyNo})

			// said to be done with none kept: it still waits, and asks nothing by itself
			holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
			holder.settle()
			snapshot = holder.purchase(SidecarComputePurchaseAccountSignIn)
			connect.AssertEqual(t, []any{snapshot.Handoffs.Len(), source.counted(bought)}, []any{0, 0})

			holder.vc.Proceed(snapshot.Button.OfferId)
			handoff = holder.take(SidecarComputeHandoffAccountSignIn)
			source.set(func(source *testComputePlansSource) {
				source.noAccountSignIn, source.catalog = false, testComputeSignedInCatalog(false)
			})
			holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
			holder.take(SidecarComputeHandoffOpenUrl)
			connect.AssertEqual(t, []any{sheet, source.counted(bought), holder.vc.GetSnapshot().Button.AccountSignInFirst}, []any{sheet, 1, false})
		}
	})
}

// A computer without a Sidecar can't read the plans by its own token. The sheet asks for the sign-in, by a press alone, and
// shows them after it. A payment that waits keeps its page meanwhile.
func TestSidecarComputePlansShowAfterTheAccountsSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeGuestSource()
		source.noAccountSignIn, source.tiersErr = true, &sidecarReadError{id: SidecarComputeErrorSignInAgain}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		holder.vc.Open(SidecarComputeSheetPlans, "")
		snapshot := holder.ready(SidecarComputeActAccountSignIn)
		connect.AssertEqual(t, []any{snapshot.Read.ErrorId, snapshot.Handoffs.Len(), snapshot.Purchase.State},
			[]any{SidecarComputeErrorSignInAgain, 0, SidecarComputePurchaseNone})
		holder.vc.Proceed(snapshot.Button.OfferId)
		handoff := holder.take(SidecarComputeHandoffAccountSignIn)
		holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeCancelled)
		holder.settle()
		snapshot = holder.ready(SidecarComputeActAccountSignIn)
		connect.AssertEqual(t, snapshot.Handoffs.Len(), 0)

		holder.vc.Proceed(snapshot.Button.OfferId)
		handoff = holder.take(SidecarComputeHandoffAccountSignIn)
		source.set(func(source *testComputePlansSource) { source.noAccountSignIn, source.tiersErr = false, nil })
		holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
		holder.ready(SidecarComputeActPlan)
		connect.AssertEqual(t, source.counted("subscribe"), 0)

		// a store's build and ur.io have it, and try again
		source = testComputeGuestSource()
		source.tiersErr = &sidecarReadError{id: SidecarComputeErrorSignInAgain}
		holder = openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		holder.vc.Open(SidecarComputeSheetPlans, "")
		holder.ready(SidecarComputeActRetry)
	})
}

// One who closes the sign-in bought nothing, and a sign-in that the service no longer
// takes is asked for again, by the next press alone.
func TestSidecarComputeAccountSignInThatIsNotGiven(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeGuestSource()
		source.catalog, source.noAccountSignIn = testComputeSignedInCatalog(true), true
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		holder.vc.Open(SidecarComputeSheetPlans, "")
		holder.vc.Proceed(holder.ready(SidecarComputeActPlan).Button.OfferId)
		handoff := holder.take(SidecarComputeHandoffAccountSignIn)
		holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeCancelled)
		snapshot := holder.purchase(SidecarComputePurchaseNotPaid)
		connect.AssertEqual(t, []any{snapshot.Purchase.MoneyMoved, source.counted("subscribe")}, []any{SidecarComputeMoneyNo, 0})

		source = testComputeGuestSource()
		source.catalog = testComputeSignedInCatalog(false)
		opens := source.subscribeAnswer
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) { return nil, errSidecarComputeAccountSignIn }
		holder = openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		holder.vc.Open(SidecarComputeSheetPlans, "")
		holder.vc.Proceed(holder.ready(SidecarComputeActPlan).Button.OfferId)
		snapshot = holder.purchase(SidecarComputePurchaseAccountSignIn)
		connect.AssertEqual(t, []any{snapshot.Purchase.ErrorId, snapshot.Handoffs.Len(), snapshot.Button.Act},
			[]any{SidecarComputeErrorSignInAgain, 0, SidecarComputeActAccountSignIn})
		source.set(func(source *testComputePlansSource) { source.subscribeAnswer = opens })
		holder.vc.Proceed(snapshot.Button.OfferId)
		handoff = holder.take(SidecarComputeHandoffAccountSignIn)
		holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
		holder.take(SidecarComputeHandoffOpenUrl)
		connect.AssertEqual(t, source.counted("subscribe"), 2)
	})
}

// An agent that ran out of credit opens the sheet, and never the sign-in: that takes
// the person's press. A store's build sells by its store, and asks for none.
func TestSidecarComputeAccountSignInTakesAPress(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeGuestSource()
		source.catalog, source.noAccountSignIn = testComputeSignedInCatalog(true), true
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		holder.settle()
		source.needed("model")
		holder.await("the plans", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Sheet == SidecarComputeSheetPlans })
		sidecarViewSettle()
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Handoffs.Len(), snapshot.Purchase.State, source.counted("subscribe"), source.counted("credits")},
			[]any{0, SidecarComputePurchaseNone, 0, 0})

		for _, distribution := range []string{ClientDistributionPlay, ClientDistributionAppStore} {
			source := testComputeGuestSource()
			source.catalog, source.noAccountSignIn = testComputeSignedInCatalog(true), true
			holder := openTestComputePlans(ownerCtx, t, distribution, source)
			holder.vc.Open(SidecarComputeSheetPlans, "")
			holder.answerStore()
			snapshot := holder.ready(SidecarComputeActPlan)
			connect.AssertEqual(t, []any{distribution, snapshot.Button.AccountSignInFirst}, []any{distribution, false})
			holder.vc.Proceed(snapshot.Button.OfferId)
			holder.answerStore()
			holder.take(SidecarComputeHandoffBuyInStore)
			connect.AssertEqual(t, source.counted("subscribe"), 0)
		}
	})
}

// Pay as you go takes the account's sign-in on every network. What was pressed opens
// after it, with the service's own answer on whether the person may, and is sent only
// by their next press. A store's build asks for it to turn it off, and never on.
func TestSidecarComputePaygoAsksForTheAccountsSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for distribution, direct := range testComputeBuilds {
			if distribution == ClientDistributionWeb {
				continue
			}
			for _, kind := range []string{SidecarComputePaygoOn, SidecarComputePaygoOff} {
				source := newTestPaygoSource(SidecarComputePaygoOn)
				signedIn := source.paygoMeter
				source.noAccountSignIn = true
				source.paygoMeter.accountFirst, source.paygoMeter.mayManage, source.paygoMeter.salesOpen = true, false, false
				holder := openTestPaygo(ownerCtx, t, distribution, true, source)
				paygo := holder.paygo()
				connect.AssertEqual(t, []any{distribution, paygo.AccountSignInFirst, paygo.CanTurnOn, paygo.CanTurnOff, paygo.ReasonId}, []any{distribution, true, direct, true, ""})
				holder.vc.AskPaygo(kind)
				sidecarViewSettle()
				if !direct && kind == SidecarComputePaygoOn {
					connect.AssertEqual(t, holder.vc.GetSnapshot().Handoffs.Len(), 0)
					continue
				}
				connect.AssertEqual(t, holder.paygo().Ask.Kind, "")
				handoff := holder.take(SidecarComputeHandoffAccountSignIn)
				source.set(func(source *testComputePlansSource) { source.noAccountSignIn, source.paygoMeter = false, signedIn })
				holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
				sidecarViewSettle()
				paygo = holder.paygo()
				connect.AssertEqual(t, []any{distribution, kind, paygo.Ask.Kind, paygo.AccountSignInFirst, len(source.paygoChanges)}, []any{distribution, kind, kind, false, 0})
			}
		}

		// one who may not learns it then, and one who closes the sign-in changed nothing
		source := newTestPaygoSource(SidecarComputePaygoOn)
		source.noAccountSignIn, source.paygoMeter.accountFirst, source.paygoMeter.mayManage = true, true, false
		holder := openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		holder.vc.AskPaygo(SidecarComputePaygoOff)
		handoff := holder.take(SidecarComputeHandoffAccountSignIn)
		holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeCancelled)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.Kind, holder.paygo().AccountSignInFirst}, []any{"", true})
		holder.vc.AskPaygo(SidecarComputePaygoOff)
		handoff = holder.take(SidecarComputeHandoffAccountSignIn)
		source.set(func(source *testComputePlansSource) {
			source.noAccountSignIn, source.paygoMeter.accountFirst = false, false
		})
		holder.vc.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
		sidecarViewSettle()
		paygo := holder.paygo()
		connect.AssertEqual(t, []any{paygo.Ask.Kind, paygo.CanTurnOff, paygo.ReasonId, len(source.paygoChanges)}, []any{"", false, SidecarComputeErrorMayNotBuy, 0})
	})
}
