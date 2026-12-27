//go:build sidecar_alone

package main

// buy.go -- how an app sells UR Pro, reads the account's plan and opens the page where its renewal ends, step by step as its
// own code does it. The source beside a step is that code's. The page itself, and the App Store's sheet, are the person's.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// What the app opened for the person, and what it reports the purchase by.
type openedPurchase struct {
	// the payment page, "" where the store's own sheet opens
	Page           string `json:"page"`
	SessionId      string `json:"session_id"`
	SubscriptionId string `json:"subscription_id"`
	// what the store is asked for
	ProductId string `json:"product_id"`
	// the server's code, where it sells nothing
	Refusal string `json:"refusal"`
}

// The month of Pro, from the app's plans.
func (self *app) buyPro() (*openedPurchase, error) {
	switch self.start.distribution {
	case sdk.ClientDistributionAppStore:
		// apple Shared/ViewModels/AppStoreSubscriptionManager.swift: purchase, the product with the network as its account
		return &openedPurchase{ProductId: "supporter_monthly_26"}, nil
	case sdk.ClientDistributionPlay:
		// android google MainActivity.kt: upgradePlan, the product's plan of a month with the network as its account
		return &openedPurchase{ProductId: "supporter"}, nil
	case sdk.ClientDistributionWindows, sdk.ClientDistributionLinux:
		// windows BalanceSheets.cpp and linux UpgradeSheet.cpp: RequestSession, embedded
		session, err := awaitApi(func(callback connect.ApiCallback[*sdk.StripeCreateCheckoutSessionResult]) {
			self.space.GetApi().CreateStripeCheckoutSession(&sdk.StripeCreateCheckoutSessionArgs{ItemId: "pro_monthly", UiMode: sdk.StripeUiModeEmbedded,
				RedirectOnCompletion: sdk.StripeRedirectOnCompletionNever}, callback)
		})
		if err != nil {
			return nil, err
		}
		if session.Error != nil {
			return &openedPurchase{Refusal: session.Error.Code}, nil
		}
		return &openedPurchase{Page: sdk.BuildInlineCheckoutBridgeUrl(session.ClientSecret), SessionId: session.SessionId}, nil
	}
	// android webPay PlanPurchasers.kt with StripeSheetRequest.kt, and apple Shared/Billing/StripeSubscriptionStore.swift: the pay sheet
	sheet, err := awaitApi(func(callback connect.ApiCallback[*sdk.StripePaymentSheetResult]) {
		self.space.GetApi().StripePaymentSheet(&sdk.StripePaymentSheetArgs{Plan: sdk.PlanMonthly}, callback)
	})
	if err != nil {
		return nil, err
	}
	if sheet.Error != nil {
		return &openedPurchase{Refusal: sheet.Error.Code}, nil
	}
	return &openedPurchase{Page: sdk.BuildPaySheetUrl(sheet, sdk.PlanMonthly, "en"), SubscriptionId: sheet.SubscriptionId}, nil
}

type reportedPurchase struct {
	SessionId      string `json:"session_id"`
	SubscriptionId string `json:"subscription_id"`
	// the App Store's signed transaction
	Signed string `json:"signed"`
	// the product, which Google Play's token doesn't say
	ProductId string `json:"product_id"`
}

// The page or the store said that it is paid: the app reports it to our server, and answers with the server's word.
func (self *app) reportPurchase(args []json.RawMessage) (string, error) {
	paid, err := argument[reportedPurchase](args)
	if err != nil {
		return "", err
	}
	balance, err := self.planBalance()
	if err != nil {
		return "", err
	}
	// android PurchaseConfirmation.kt, apple SubscriptionBalanceViewModel.swift, windows SubscriptionBalance.cpp, linux
	// UpgradeSheet.cpp: the plan is read until it is there
	balance.StartPlanPurchaseConfirmation()
	result, err := awaitApi(func(callback connect.ApiCallback[*sdk.VerifyStorePurchaseResult]) {
		switch self.start.distribution {
		case sdk.ClientDistributionPlay:
			// android google PurchaseReporter.kt: verifyOnce
			self.space.GetApi().VerifyPlayPurchase(&sdk.VerifyPlayPurchaseArgs{ProductId: paid.ProductId, PurchaseToken: paid.Signed}, callback)
			return
		case sdk.ClientDistributionAppStore:
			// apple Shared/ViewModels/PurchaseReporter.swift: reportOnce
			self.space.GetApi().VerifyAppleTransaction(&sdk.VerifyAppleTransactionArgs{SignedTransaction: paid.Signed}, callback)
			return
		}
		// android StripePurchaseReport.kt, apple StripeBillingClient.swift, windows SubscriptionBalance.cpp, linux UpgradeSheet.cpp
		self.space.GetApi().ReportStripePurchase(&sdk.VerifyStripeCheckoutArgs{SessionId: paid.SessionId, SubscriptionId: paid.SubscriptionId}, callback)
	})
	if err != nil {
		return "", err
	}
	if result.Error != nil {
		return fmt.Sprintf("%s: %s", result.Status, result.Error.Code), nil
	}
	return result.Status, nil
}

// The plan as the app shows it.
type shownPlan struct {
	// a ShownPlan* value
	Plan string `json:"plan"`
	Pro  bool   `json:"pro"`
	// where it is billed
	Store string `json:"store"`
	// how long it is paid, and whether it is paid again then
	EndTime string `json:"end_time"`
	Renews  bool   `json:"renews"`
}

// The one controller of the plan that an app has for as long as its person is signed in (android SubscriptionBalanceViewModel.kt,
// apple SubscriptionBalanceViewModel.swift, windows and linux SubscriptionBalance.cpp).
func (self *app) planBalance() (*sdk.SubscriptionBalanceViewController, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.device == nil {
		return nil, errors.New("nobody is signed in")
	}
	if self.balance == nil || self.balanceOf != self.device {
		self.balance, self.balanceOf = sdk.NewSubscriptionBalanceViewController(self.space.GetApi()), self.device
		self.balance.Start()
	}
	return self.balance, nil
}

// How often a person who waits for their plan looks at it again.
const planLookInterval = 2 * time.Second

// The plan, read again as by a person who comes back to the page of it.
func (self *app) shownPlan(request *Request) (any, error) {
	balance, err := self.planBalance()
	if err != nil {
		return nil, err
	}
	looked, paid := time.Time{}, shownPlan{}
	return self.waitChange(request, func() (any, error) {
		if planLookInterval <= time.Since(looked) {
			looked = time.Now()
			balance.Refresh()
			// android SubscriptionBalanceViewModel.kt, apple DataPlanAlerts.swift, windows and linux SubscriptionBalance.cpp
			details, err := awaitApi(func(callback connect.ApiCallback[*sdk.SubscriptionDetailsResult]) {
				self.space.GetApi().SubscriptionDetails(callback)
			})
			if err != nil {
				return nil, err
			}
			paid = shownPlan{}
			if of := details.Subscriptions; of != nil && 0 < of.Len() {
				paid.EndTime, paid.Renews = of.Get(0).EndTime, of.Get(0).AutoRenewKnown && of.Get(0).AutoRenew
			}
		}
		return &shownPlan{Plan: balance.GetShownPlan(), Pro: balance.GetIsPro(), Store: balance.GetCurrentStore(), EndTime: paid.EndTime, Renews: paid.Renews}, nil
	})
}

// Manage subscription: the page where the renewal is ended. android SettingsViewModel.kt, apple StripeBillingClient.swift, windows
// SettingsPage.cpp and linux AccountPage.cpp: OpenCustomerPortal. A store's subscription is ended in the store.
func (self *app) managePlan() (string, error) {
	switch self.start.distribution {
	case sdk.ClientDistributionAppStore, sdk.ClientDistributionPlay:
		return "", errors.New("the store manages it")
	}
	result, err := awaitApi(func(callback connect.ApiCallback[*sdk.StripeCreateCustomerPortalResult]) {
		self.space.GetApi().StripeCreateCustomerPortal(&sdk.StripeCreateCustomerPortalArgs{}, callback)
	})
	if err != nil {
		return "", err
	}
	if result.Error != nil {
		return "", errors.New(result.Error.Code)
	}
	return result.Url, nil
}

// The sheets of compute's plans, which know of a payment on its way. What they were left with is on the disk at each change,
// for this person alone, and is given back as they open (android PlansViewModel.kt, apple ComputePlansKept.swift, windows and
// linux Plans.cpp).
type keptPlans struct {
	path  string
	plans *sdk.SidecarComputePlansViewController

	stateLock sync.Mutex
	written   string
}

func (self *app) keepPlans(owner *sdk.Sidecar, plans *sdk.SidecarComputePlansViewController) error {
	person, err := self.plansOwner(owner)
	if err != nil || person == "" {
		return err
	}
	kept := &keptPlans{path: filepath.Join(self.config.Directory, "compute-plans", person), plans: plans}
	if state, err := os.ReadFile(kept.path); err == nil {
		kept.written = string(state)
		plans.RestoreState(kept.written)
	}
	plans.AddListener(kept)
	return nil
}

// Whose sheets they are. A desktop app keeps no sign-in of the account on the disk, so it asks its Sidecar for the member,
// and keeps nothing for nobody (windows Plans.cpp: OpenController; linux SdkHost.cpp has the same member from its device's token).
func (self *app) plansOwner(owner *sdk.Sidecar) (string, error) {
	if !self.start.sessionOnly {
		person, err := self.space.GetAsyncLocalState().GetLocalState().ParseByJwt()
		if err != nil {
			return "", err
		}
		return person.NetworkId.String(), nil
	}
	var enrollment struct {
		MemberId string `json:"member_id"`
	}
	err := json.Unmarshal([]byte(owner.GetEnrollment()), &enrollment)
	return enrollment.MemberId, err
}

func (self *keptPlans) ComputePlansChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	state := self.plans.SavedState()
	if state == self.written {
		return
	}
	self.written = state
	temporary := self.path + ".new"
	err := os.MkdirAll(filepath.Dir(self.path), 0o700)
	if err == nil {
		err = os.WriteFile(temporary, []byte(state), 0o600)
	}
	if err == nil {
		err = os.Rename(temporary, self.path)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "what the plans' sheets were left with isn't kept:", err)
	}
}
