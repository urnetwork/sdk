//go:build !ios_extension && !js

package sdk

// sidecar_kept_purchases_test.go -- a payment that is under way when the app ends, at each
// moment that it can: it is found again and not sold twice, by one window or two, and what
// the device can't write down doesn't open.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// One way to pay on the plan sheets.
type testKeptBuying struct {
	name         string
	distribution string
	sheet        string
	method       string
	// a plan is on already, and the change is charged with the press
	inPlace bool
	// what a restart shows of it
	restarted string
}

var testKeptBuyings = []testKeptBuying{
	{name: "a plan on a page", distribution: ClientDistributionAndroidDirect, sheet: SidecarComputeSheetPlans, restarted: SidecarComputePurchaseBrowser},
	{name: "credits on a page", distribution: ClientDistributionLinux, sheet: SidecarComputeSheetCredits, method: sidecarComputeMethodCard, restarted: SidecarComputePurchaseBrowser},
	{name: "credits by coins", distribution: ClientDistributionWindows, sheet: SidecarComputeSheetCredits, method: CryptoAssetTao, restarted: SidecarComputePurchaseInvoice},
	{name: "a larger plan at once", distribution: ClientDistributionMacDirect, sheet: SidecarComputeSheetPlans, inPlace: true, restarted: SidecarComputePurchaseFailed},
	{name: "a plan in Play", distribution: ClientDistributionPlay, sheet: SidecarComputeSheetPlans, restarted: SidecarComputePurchaseFailed},
	{name: "a plan in the App Store", distribution: ClientDistributionAppStore, sheet: SidecarComputeSheetPlans, restarted: SidecarComputePurchaseFailed},
}

func (self testKeptBuying) store() bool {
	return self.distribution == ClientDistributionPlay || self.distribution == ClientDistributionAppStore
}

// The service of a purchase, whose every page has an address of its own. answered lets a
// change in place be answered.
func (self testKeptBuying) source() (source *testComputePlansSource, answered chan struct{}) {
	source = testComputeGuestSource()
	answered = make(chan struct{})
	credits, pages := source.creditsAnswer, 0
	page := func() *sidecarComputePage {
		pages += 1
		return &sidecarComputePage{url: fmt.Sprintf("https://checkout.example/%d", pages), expiresMillis: time.Now().Add(time.Hour).UnixMilli()}
	}
	source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
		if self.inPlace {
			<-answered
			return &sidecarComputePage{}, nil
		}
		return page(), nil
	}
	source.creditsAnswer = func(amount int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
		if method == sidecarComputeMethodCard {
			return page(), nil, nil
		}
		return credits(amount, method)
	}
	if self.inPlace {
		source.catalog = testComputeCatalog().testPaid("mini", "stripe")
	}
	return source, answered
}

func (self testKeptBuying) act() string {
	if self.sheet == SidecarComputeSheetCredits {
		return SidecarComputeActCredits
	}
	return SidecarComputeActPlan
}

// Opens the sheet and presses to pay.
func (self testKeptBuying) press(holder *testComputePlansHolder) {
	holder.t.Helper()
	holder.vc.Open(self.sheet, "enclave")
	if self.store() {
		holder.answerStore()
	}
	if self.method != "" {
		holder.ready(self.act())
		holder.vc.SetMethod(self.method)
		holder.vc.SetCredits(25)
		holder.settle()
	}
	holder.vc.Proceed(holder.ready(self.act()).Button.OfferId)
	if self.store() {
		holder.answerStore()
	}
}

// What takes the money is open, or was sent. Answers what the app shows for it, nil for nothing.
func (self testKeptBuying) opened(holder *testComputePlansHolder) (shown *SidecarComputeHandoff) {
	holder.t.Helper()
	switch {
	case self.store():
		shown = holder.take(SidecarComputeHandoffBuyInStore)
	case self.inPlace:
		holder.purchase(SidecarComputePurchaseChecking)
	case self.restarted == SidecarComputePurchaseInvoice:
		holder.purchase(SidecarComputePurchaseInvoice)
	default:
		shown = holder.take(SidecarComputeHandoffOpenUrl)
	}
	holder.settle()
	return shown
}

// The sheet tells of the payment and sells nothing beside it, also not when it is pressed.
func (self testKeptBuying) requireTold(holder *testComputePlansHolder, when string) {
	holder.t.Helper()
	acts := holder.source.acts()
	for range 2 {
		sidecarViewSettle()
		snapshot := holder.vc.GetSnapshot()
		if snapshot.Purchase.State != self.restarted || snapshot.Button.Act == SidecarComputeActPlan || snapshot.Button.Act == SidecarComputeActCredits {
			holder.t.Fatalf("%s, %s: %+v with the button %+v", self.name, when, snapshot.Purchase, snapshot.Button)
		}
		if self.restarted == SidecarComputePurchaseFailed && snapshot.Purchase.MoneyMoved != SidecarComputeMoneyUnknown {
			holder.t.Fatalf("%s, %s: the sheet says %q of the money", self.name, when, snapshot.Purchase.MoneyMoved)
		}
		if slices.ContainsFunc(snapshot.Handoffs.getAll(), func(handoff *SidecarComputeHandoff) bool {
			return handoff.Kind == SidecarComputeHandoffBuyInStore || handoff.Kind == SidecarComputeHandoffOpenUrl && handoff.Url != snapshot.Purchase.Url
		}) {
			holder.t.Fatalf("%s, %s: something opens beside it", self.name, when)
		}
		holder.vc.Proceed(snapshot.Button.OfferId)
	}
	sidecarViewSettle()
	connect.AssertEqual(holder.t, holder.source.acts(), acts)
}

// The app ends after any of the device's writes, or once the person is away paying. Each
// time the next start tells of the payment, on a sheet of any kind, and sells nothing.
func TestSidecarComputePaymentIsFoundAfterAKillAtEveryStep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, buying := range testKeptBuyings {
			source, answered := buying.source()
			holder := openTestComputePlans(ownerCtx, t, buying.distribution, source)
			connect.AssertEqual(t, holder.saved(), "")
			kills := []string{}
			holder.store.wrote = func(name string, text string) {
				if len(kills) == 0 {
					// before the person or the service has anything that takes money
					opened := slices.ContainsFunc(holder.vc.current().handoffs, func(handoff sidecarComputeHandoff) bool {
						return handoff.kind == SidecarComputeHandoffBuyInStore || handoff.kind == SidecarComputeHandoffOpenUrl
					})
					if opened || holder.vc.current().invoice != nil || buying.inPlace && source.counted("subscribe") != 0 {
						t.Errorf("%s: it opened before it was kept", buying.name)
					}
				}
				kills = append(kills, holder.store.saved())
			}
			buying.press(holder)
			buying.opened(holder)
			if len(kills) == 0 {
				t.Fatalf("%s: nothing was kept", buying.name)
			}
			kills = append(kills, holder.saved())
			for i, saved := range slices.Compact(kills) {
				for _, sheet := range []string{buying.sheet, SidecarComputeSheetPlans} {
					restarted := reopenTestComputePlans(ownerCtx, t, buying.distribution, source, saved)
					restarted.vc.Open(sheet, "model")
					buying.requireTold(restarted, fmt.Sprintf("killed after write %d, then %s", i, sheet))
					restarted.vc.Close()
				}
			}
			close(answered)
			holder.vc.Close()
		}
	})
}

// A full device, or a browser that stores nothing: the sheet says that nothing was charged,
// and nothing opens or is sent. With room again the same press goes on.
func TestSidecarComputeOpensNothingThatItCantKeep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, buying := range testKeptBuyings {
			for _, nowhere := range []bool{false, true} {
				source, answered := buying.source()
				close(answered)
				store := newTestKeptPurchases(t, "")
				if store.nowhere = nowhere; !nowhere {
					store.setFull(errTestKeptFull)
				}
				holder := openTestComputePlansOf(ownerCtx, t, buying.distribution, source, store, SidecarComputeGuestNo)
				buying.press(holder)
				snapshot := holder.purchase(SidecarComputePurchaseFailed)
				connect.AssertEqual(t, []string{snapshot.Purchase.MoneyMoved, snapshot.Purchase.ErrorId, snapshot.Purchase.Url},
					[]string{SidecarComputeMoneyNo, SidecarComputeErrorNotKept, ""})
				sidecarViewSettle()
				snapshot = holder.vc.GetSnapshot()
				connect.AssertEqual(t, snapshot.Invoice, (*SidecarComputeInvoice)(nil))
				for _, handoff := range snapshot.Handoffs.getAll() {
					if handoff.Kind == SidecarComputeHandoffOpenUrl || handoff.Kind == SidecarComputeHandoffBuyInStore {
						t.Fatalf("%s: %s opens", buying.name, handoff.Kind)
					}
				}
				if buying.inPlace {
					connect.AssertEqual(t, source.counted("subscribe"), 0)
				}
				connect.AssertEqual(t, holder.saved(), "")

				holder.vc.Close()
				store.setFull(nil)
				store.nowhere = false
				again := openTestComputePlansOf(ownerCtx, t, buying.distribution, source, store, SidecarComputeGuestNo)
				buying.press(again)
				if buying.inPlace {
					again.purchase(SidecarComputePurchaseDone)
					connect.AssertEqual(t, source.counted("subscribe"), 1)
				} else {
					buying.opened(again)
				}
				again.vc.Close()
			}
		}
	})
}

// Two windows of one person, or two tabs: the second tells of the first one's payment and
// opens nothing. Once the plan is on, nothing is kept by either.
func TestSidecarComputeTwoWindowsSellOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, buying := range testKeptBuyings {
			source, answered := buying.source()
			store := newTestKeptPurchases(t, "")
			first := openTestComputePlansOf(ownerCtx, t, buying.distribution, source, store, SidecarComputeGuestNo)
			second := openTestComputePlansOf(ownerCtx, t, buying.distribution, source, store, SidecarComputeGuestNo)
			// both are open before either pays: one that starts later finds the payment, and has nothing to press
			first.settle()
			second.settle()
			buying.press(first)
			shown := buying.opened(first)
			url := first.vc.GetSnapshot().Purchase.Url
			buying.press(second)
			// a page is asked for before the first one's is found, and doesn't open
			synctest.Wait()
			buying.requireTold(second, "in the second window")
			connect.AssertEqual(t, second.vc.GetSnapshot().Purchase.Url, url)
			if buying.inPlace {
				connect.AssertEqual(t, source.counted("subscribe"), 1)
			}

			close(answered)
			if buying.store() {
				// the sheet waits for the store's own answer, whatever the plans say meanwhile: it closes, paid, and its proof is
				// still to come
				first.vc.HandoffDone(shown.HandoffId, SidecarComputeHandoffBuyInStore, SidecarComputeOutcomeDone)
				first.purchase(SidecarComputePurchaseCrediting)
			}
			switch {
			case buying.sheet == SidecarComputeSheetCredits:
				source.set(func(source *testComputePlansSource) { source.testAddCredits(25) })
			case buying.inPlace:
				source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("pro", "stripe") })
			default:
				source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("mini", "stripe") })
			}
			for _, holder := range []*testComputePlansHolder{first, second} {
				holder.vc.Refresh()
				holder.purchase(SidecarComputePurchaseDone)
			}
			connect.AssertEqual(t, first.saved()+second.saved(), "")
			first.vc.Close()
			second.vc.Close()
		}
	})
}

// Of two that press at the same moment at most one goes on, whichever way their writes and
// their looks fall. One that says nothing any more stops nobody.
func TestSidecarKeptPurchaseOfTwoAtOnce(t *testing.T) {
	underWay := func(text string) bool { return strings.Contains(text, "under way") }
	payment := func(who string) keptPurchase { return keptPurchase{text: `{"who":"` + who + `","state":"under way"}`} }
	for _, looks := range []string{"second within the first", "both written before either looks"} {
		store := newTestKeptPurchases(t, "")
		first, second := store.purchases(), store.purchases()
		held := 0
		hold := func(purchases *sidecarKeptPurchases, who string) {
			ok, err := purchases.hold(sidecarKeptComputePayment+who, sidecarKeptComputePayment, payment(who), underWay)
			connect.AssertEqual(t, err, nil)
			if ok {
				held += 1
			}
		}
		store.wrote = func(name string, text string) {
			store.wrote = nil
			if looks == "second within the first" {
				hold(second, "b")
				return
			}
			// the other one's is on the disk, and it hasn't looked
			ok, err := store.swap(testKeptOwner, sidecarKeptComputePayment+"b", "", payment("b"))
			connect.AssertEqual(t, []any{ok, err}, []any{true, nil})
		}
		hold(first, "a")
		if looks == "second within the first" {
			connect.AssertEqual(t, held, 1)
			connect.AssertEqual(t, strings.Contains(store.saved(), `"a"`), true)
		} else {
			connect.AssertEqual(t, held, 0)
			connect.AssertEqual(t, strings.Contains(store.saved(), `"a"`), false)
		}
		connect.AssertEqual(t, strings.Count(store.saved(), "\n"), 1)
	}

	store := newTestKeptPurchases(t, "compute-old\t{\"state\":\"over\"}\nteam-other\t{\"state\":\"under way\"}\n")
	ok, err := store.purchases().hold("compute-new", sidecarKeptComputePayment, payment("new"), underWay)
	connect.AssertEqual(t, []any{ok, err}, []any{true, nil})
	// a payment without a text is no payment that was kept
	ok, err = store.purchases().hold("compute-none", sidecarKeptComputePayment, keptPurchase{}, underWay)
	connect.AssertEqual(t, []any{ok, errors.Is(err, errKeptPurchaseText)}, []any{false, true})
	// where nobody is signed in there is no person to keep it for, and nothing goes on
	nobody := newSidecarKeptPurchasesOf(store, keptPurchaseOwner{networkId: testKeptNetworkId}, "")
	connect.AssertEqual(t, nobody, (*sidecarKeptPurchases)(nil))
	ok, err = nobody.hold("compute-new", sidecarKeptComputePayment, payment("new"), underWay)
	connect.AssertEqual(t, []any{ok, errors.Is(err, errKeptPurchaseNowhere)}, []any{false, true})
}

// A payment that waits for a sign-in goes on by itself after it, in one of two windows
// alone.
func TestSidecarComputeSignInGoesOnInOneWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, choice := range testComputeGuestChoices {
			source := testComputeGuestSource()
			guest := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			guest.chooseAsGuest(choice)
			store := newTestKeptPurchases(t, guest.saved())
			guest.vc.Close()

			windows := []*testComputePlansHolder{}
			for range 2 {
				windows = append(windows, openTestComputePlansOf(ownerCtx, t, ClientDistributionAndroidDirect, source, store, SidecarComputeGuestYes))
			}
			sidecarViewSettle()
			connect.AssertEqual(t, source.asked(), 0)
			for _, window := range windows {
				connect.AssertEqual(t, window.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseSignIn)
				window.vc.SetGuest(SidecarComputeGuestNo)
			}
			sidecarViewSettle()
			connect.AssertEqual(t, source.asked(), 1)
			opened := 0
			for _, window := range windows {
				if window.vc.GetSnapshot().Purchase.State == choice.opens {
					opened += 1
				}
				window.vc.Close()
			}
			if opened == 0 {
				t.Fatalf("nothing opened after the sign-in: %+v", choice)
			}
		}
	})
}

// What the person erased, or a deletion took away, a page that is still open doesn't write
// again.
func TestSidecarComputeErasedPaymentStaysErased(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, _ := testKeptBuyings[0].source()
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		testKeptBuyings[0].press(holder)
		testKeptBuyings[0].opened(holder)
		connect.AssertEqual(t, holder.keepsPayment(), true)
		connect.AssertEqual(t, holder.store.erase(func(keptPurchaseOwner, string, keptPurchaseHead) bool { return true }), nil)
		holder.vc.Dismiss()
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		time.Sleep(2 * time.Hour)
		holder.vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, holder.saved(), "")

		// nothing opens for a network that was deleted
		connect.AssertEqual(t, holder.store.end(testKeptOwner), nil)
		after := openTestComputePlansOf(ownerCtx, t, ClientDistributionAndroidDirect, source, holder.store, SidecarComputeGuestNo)
		testKeptBuyings[0].press(after)
		connect.AssertEqual(t, after.purchase(SidecarComputePurchaseFailed).Purchase.ErrorId, SidecarComputeErrorNotKept)
	})
}

// The next suggestion is there after a restart, and the first one where nothing is kept.
func TestSidecarComputeSuggestionSurvivesARestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		first := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		sidecarViewSettle()
		connect.AssertEqual(t, first.vc.GetSnapshot().Suggestion, SidecarComputeSuggestionBurner)
		connect.AssertEqual(t, first.saved(), "")
		first.vc.AdvanceSuggestion(SidecarComputeSuggestionBurner, true)
		saved := first.saved()
		next := first.vc.GetSnapshot().Suggestion
		connect.AssertNotEqual(t, next, SidecarComputeSuggestionBurner)

		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
		sidecarViewSettle()
		connect.AssertEqual(t, second.vc.GetSnapshot().Suggestion, next)
		connect.AssertEqual(t, second.saved(), saved)
	})
}

// -- the page of a Team

func testKeptTeamPayment(t *testing.T, store *testKeptPurchases) *sidecarTeamPlanKeptPayment {
	t.Helper()
	kept, _ := store.read(testKeptOwner)
	for name, text := range kept {
		if strings.HasPrefix(name, sidecarKeptTeamPayment) {
			payment := &sidecarTeamPlanKept{}
			connect.AssertEqual(t, json.Unmarshal([]byte(text), payment), nil)
			return payment.Payment
		}
	}
	return nil
}

// A Team is paid on a page or in a store, and the app ends at any of the device's writes:
// the page tells of the payment, opens no second one, and forgets it when the plan is on.
func TestSidecarTeamPlanPaymentIsFoundAfterAKillAtEveryStep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, distribution := range []string{ClientDistributionLinux, ClientDistributionPlay, ClientDistributionAppStore} {
			inStore := distribution != ClientDistributionLinux
			opens, stateId := SidecarComputeHandoffOpenUrl, SidecarComputePurchaseBrowser
			if inStore {
				opens, stateId = SidecarComputeHandoffBuyInStore, SidecarComputePurchaseFailed
			}
			prices := map[string]string{testTeamPlanMonthProduct: "29,99 €", testTeamPlanYearProduct: "239,99 €"}
			source := newTestTeamPlanSource()
			view := openTestTeamPlanView(t, ownerCtx, source, distribution)
			kills := []string{}
			view.store.wrote = func(name string, text string) {
				if len(kills) == 0 && slices.ContainsFunc(view.current().handoffs, func(handoff sidecarComputeHandoff) bool { return handoff.kind == opens }) {
					t.Errorf("%s: it opened before it was kept", distribution)
				}
				kills = append(kills, view.store.saved())
			}
			if inStore {
				view.answerStore(prices)
			}
			view.Proceed(view.shown().Button.OfferId)
			if inStore {
				view.wait()
				for _, handoff := range view.GetSnapshot().Handoffs.getAll() {
					if handoff.Kind == SidecarComputeHandoffReadStore {
						view.answerStore(prices)
					}
				}
			}
			view.take(opens)
			view.wait()
			if len(kills) == 0 {
				t.Fatalf("%s: nothing was kept", distribution)
			}
			kills = append(kills, view.store.saved())
			source.made()
			for _, saved := range slices.Compact(kills) {
				restarted := reopenTestTeamPlanView(t, ownerCtx, source, distribution, newTestKeptPurchases(t, saved))
				page := restarted.shown()
				connect.AssertEqual(t, page.Purchase.StateId, stateId)
				if inStore {
					connect.AssertEqual(t, []string{page.Purchase.MoneyMoved, page.Purchase.ErrorId}, []string{SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered})
				}
				connect.AssertNotEqual(t, page.Button.Act, SidecarComputeActPlan)
				connect.AssertEqual(t, page.BuySeats, int64(3))
				restarted.Proceed(page.Button.OfferId)
				restarted.shown()
				testTeamPlanIs(t, source.made())
				for _, handoff := range restarted.GetSnapshot().Handoffs.getAll() {
					if handoff.Kind == SidecarComputeHandoffBuyInStore || handoff.Kind == SidecarComputeHandoffOpenUrl && handoff.Url != "https://pay.example/month-3" {
						t.Fatalf("%s: %+v opens beside the first", distribution, *handoff)
					}
				}
				restarted.Close()
			}

			source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 3, used: 1, next: 3, least: 3, most: 1000}))
			on := reopenTestTeamPlanView(t, ownerCtx, source, distribution, newTestKeptPurchases(t, view.store.saved()))
			on.shown()
			on.wait()
			connect.AssertEqual(t, on.store.saved(), "")
			on.Close()
			view.Close()
		}
	})
}

// Further seats charge the card with the press. The app ends before the answer came: the
// plan that is read next says whether they are there, and no second change is sent.
func TestSidecarTeamPlanSeatsAreFoundAfterAKill(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, made := range []bool{true, false} {
			source := newTestTeamPlanSource()
			source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 3, used: 3, waiting: 1, next: 3, least: 3, most: 1000}))
			source.quoteNow = &sidecarTeamSeatQuote{FromSeats: 3, FromNextSeats: 3, Seats: 4, AmountNow: 512, Currency: "usd", ProrationTime: 9, Term: SidecarTeamTermMonth}
			view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
			view.shown()
			view.AskSeats(4)
			quoteId := view.shown().Change.QuoteId
			testTeamPlanIs(t, source.made(), "quote 4")
			killed := ""
			view.store.wrote = func(name string, text string) {
				if calls := source.made(); killed == "" && len(calls) != 0 {
					t.Errorf("%q was sent before it was kept", calls)
				}
				killed = view.store.saved()
			}
			view.ConfirmSeats(quoteId)
			connect.AssertEqual(t, view.shown().Change.StateId, SidecarTeamStepDone)
			testTeamPlanIs(t, source.made(), "seats 4 for 512 usd")
			connect.AssertEqual(t, view.store.saved(), "")
			view.Close()
			connect.AssertEqual(t, strings.HasPrefix(killed, sidecarKeptSeats+"\t"), true)

			if made {
				source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 4, used: 3, waiting: 1, next: 4, least: 3, most: 1000}))
			}
			restarted := reopenTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux, newTestKeptPurchases(t, killed))
			change := restarted.shown().Change
			connect.AssertEqual(t, change.Seats, int64(4))
			if made {
				connect.AssertEqual(t, change.StateId, SidecarTeamStepDone)
			} else {
				connect.AssertEqual(t, []string{change.StateId, change.ErrorId}, []string{SidecarTeamStepFailed, SidecarTeamErrorUnknown})
			}
			testTeamPlanIs(t, source.made())
			restarted.wait()
			connect.AssertEqual(t, restarted.store.saved(), "")
			restarted.Close()
		}
	})
}

// A full device: no page of a Team opens and no change of its seats is sent.
func TestSidecarTeamPlanOpensNothingThatItCantKeep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		view.store.setFull(errTestKeptFull)
		view.Proceed(view.shown().Button.OfferId)
		page := view.shown()
		connect.AssertEqual(t, []string{page.Purchase.StateId, page.Purchase.MoneyMoved, page.Purchase.ErrorId},
			[]string{SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorNotKept})
		connect.AssertEqual(t, page.Handoffs.Len(), 0)
		connect.AssertEqual(t, testKeptTeamPayment(t, view.store), (*sidecarTeamPlanKeptPayment)(nil))
		view.store.setFull(nil)
		view.Proceed(page.Button.OfferId)
		view.take(SidecarComputeHandoffOpenUrl)
		connect.AssertEqual(t, testKeptTeamPayment(t, view.store).State, SidecarComputePurchaseBrowser)
		view.Close()

		source = newTestTeamPlanSource()
		source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 3, used: 3, next: 3, least: 3, most: 1000}))
		source.quoteNow = &sidecarTeamSeatQuote{FromSeats: 3, FromNextSeats: 3, Seats: 4, AmountNow: 512, Currency: "usd", ProrationTime: 9, Term: SidecarTeamTermMonth}
		seats := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		seats.store.setFull(errTestKeptFull)
		seats.shown()
		seats.AskSeats(4)
		seats.ConfirmSeats(seats.shown().Change.QuoteId)
		change := seats.shown().Change
		connect.AssertEqual(t, []string{change.StateId, change.ErrorId}, []string{SidecarTeamStepFailed, SidecarComputeErrorNotKept})
		testTeamPlanIs(t, source.made(), "quote 4")
		seats.Close()
	})
}

// Two windows of an Owner: the second tells of the first one's payment.
func TestSidecarTeamPlanTwoWindowsSellOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		store := newTestKeptPurchases(t, "")
		first := reopenTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux, store)
		second := reopenTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux, store)
		defer first.Close()
		defer second.Close()
		offerId := second.shown().Button.OfferId
		first.ChooseTerm(SidecarTeamTermYear)
		first.Proceed(first.shown().Button.OfferId)
		connect.AssertEqual(t, first.take(SidecarComputeHandoffOpenUrl).Url, "https://pay.example/year-3")
		second.Proceed(offerId)
		page := second.shown()
		connect.AssertEqual(t, []string{page.Purchase.StateId, page.Button.Act}, []string{SidecarComputePurchaseBrowser, SidecarComputeActPage})
		connect.AssertEqual(t, page.Handoffs.Len(), 0)
		second.Proceed(page.Button.OfferId)
		connect.AssertEqual(t, second.take(SidecarComputeHandoffOpenUrl).Url, "https://pay.example/year-3")
	})
}
