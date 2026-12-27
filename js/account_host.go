//go:build js

package main

import (
	"context"
	"encoding/json"
	"syscall/js"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// NewAccountHost(apiUrl, platformUrl, byJwt) is the sdk for a signed-in page
// that has no device: the network space api plus the api-only view
// controllers the account screens are built on, so the web renders the same
// controllers as android/apple with or without the extension. The host owns
// one network space; close() releases it (and every controller it opened
// should be closed first, as usual).
//
// Openers return the SAME objects a DeviceRemote's openers return. The api
// methods return Promises of the sdk result through its json tags, i.e. the
// API's own snake_case field names, and reject with an Error carrying the sdk
// error message.
func NewAccountHost(this js.Value, args []js.Value) any {
	if len(args) < 3 {
		return js.ValueOf(map[string]any{
			"error": "apiUrl, platformUrl and byJwt are required",
		})
	}
	apiUrl := args[0].String()
	platformUrl := args[1].String()
	byJwt := args[2].String()

	networkSpace := sdk.NewUrlsNetworkSpace(apiUrl, platformUrl)
	api := networkSpace.GetApi()
	api.SetByJwt(byJwt)
	ctx, cancel := context.WithCancel(context.Background())

	m := map[string]any{}

	m["setByJwt"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		// the same person's, renewed or signed in again, leaves open what is open
		if byJwt := stringArg(args, 0); !api.ReplaceSignIn(byJwt) {
			api.SetByJwt(byJwt)
		}
		return js.Null()
	})
	m["signOut"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.SessionSignOutResult]) { api.SignOut(sdk.SessionSignOutCallback(cb)) })
	})
	m["getByJwt"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(api.GetByJwt())
	})
	// getAuthLogoutCause(): why the server ended the sign-in once a 401 clears
	// it, "session_revoked" (signed out from another device) or ""; setByJwt
	// of a new credential clears it
	m["getAuthLogoutCause"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(api.GetAuthLogoutCause())
	})
	m["close"] = jsViewControllerClose(func() {
		cancel()
		networkSpace.Close()
	})

	// ── api-only view controllers ────────────────────────────────────────────
	m["openLocationsViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewLocationsViewControllerWithApi(ctx, api)
		return jsLocationsViewController(vc, vc.Close)
	})
	// setClientInfo(deviceType, appVersion, distribution?): a page that names
	// no distribution reports it unknown
	m["setClientInfo"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		api.SetClientInfo(sdk.NewClientInfoWithDistribution(stringArg(args, 0), stringArg(args, 1), stringArg(args, 2)))
		return js.Null()
	})
	m["openClientSessionViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewClientSessionViewControllerWithApi(ctx, api)
		return jsClientSessionViewController(vc, vc.Close)
	})
	m["openDevicesViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewDevicesViewControllerWithApi(ctx, api)
		return jsDevicesViewController(vc, vc.Close)
	})
	m["openAccountPreferencesViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewAccountPreferencesViewControllerWithApi(ctx, api)
		return jsAccountPreferencesViewController(vc, vc.Close)
	})
	m["openNetworkUserViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewNetworkUserViewControllerWithApi(ctx, api)
		return jsNetworkUserViewController(vc, vc.Close)
	})
	m["openFeedbackViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewFeedbackViewControllerWithApi(ctx, api)
		return jsFeedbackViewController(vc, vc.Close)
	})
	m["openReferralCodeViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewReferralCodeViewControllerWithApi(ctx, api)
		return jsReferralCodeViewController(vc, vc.Close)
	})
	m["openPointsLeaderboardViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewPointsLeaderboardViewControllerWithApi(ctx, api)
		return jsPointsLeaderboardViewController(vc, vc.Close)
	})
	// openSidecarShellViewController(storage): whether the five tabs show, which
	// they are, and the rows the sidecar adds to Settings; storage is {get, set}
	// of the one line that the page keeps for it and removes at a sign-out
	m["openSidecarShellViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 || args[0].Type() != js.TypeObject {
			return js.Null()
		}
		return jsShellViewController(api, args[0])
	})
	// openAccountRowsViewController(): Account's list with the five tabs, as ur.io/app has it
	m["openAccountRowsViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsAccountRowsViewController(api)
	})
	m["openSubscriptionBalanceViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewSubscriptionBalanceViewController(api)
		return jsSubscriptionBalanceViewController(vc, vc.Close)
	})
	// the delete-account sheet's warning about store subscriptions
	m["openAccountDeletionViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewAccountDeletionViewControllerWithApi(ctx, api)
		return jsAccountDeletionViewController(vc, vc.Close)
	})
	// the screen that changes a monthly card plan to yearly
	m["openPlanChangeViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc := sdk.NewPlanChangeViewController(api)
		return jsPlanChangeViewController(vc, vc.Close)
	})

	// openSidecarViewController(name, args?): a sidecar screen's controller over the api
	// alone (account_controllers.go); null for a name account_views.json lacks
	m["openSidecarViewController"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		opened := js.Undefined()
		if 1 < len(args) {
			opened = args[1]
		}
		return openAccountController(api, accountControllerOpeners, stringArg(args, 0), opened)
	})

	// ── api methods (Promise<result json>) ───────────────────────────────────
	m["getNetworkClients"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.NetworkClientsResult]) {
			api.GetNetworkClients(sdk.GetNetworkClientsCallback(cb))
		})
	})
	m["removeNetworkClient"] = promiseMethod(func(args []js.Value) js.Value {
		clientId, err := sdk.ParseId(stringArg(args, 0))
		if err != nil {
			return jsRejected(err)
		}
		return apiPromise(func(cb connect.ApiCallback[*sdk.RemoveNetworkClientResult]) {
			api.RemoveNetworkClient(&sdk.RemoveNetworkClientArgs{ClientId: clientId}, sdk.RemoveNetworkClientCallback(cb))
		})
	})
	// getPointsLeaderboard(sort, cursor?, limit?, seekRank?): one page of the
	// all-time points leaderboard (public; the jwt only adds `me`). The cursor
	// pages in either direction (`next_cursor` / `prev_cursor`); `seekRank`
	// (without a cursor) opens the page at that 1-based position of the sort.
	m["getPointsLeaderboard"] = promiseMethod(func(args []js.Value) js.Value {
		sort := stringArg(args, 0)
		cursor := stringArg(args, 1)
		limit := int(int64Arg(args, 2))
		seekRank := int64Arg(args, 3)
		return apiPromise(func(cb connect.ApiCallback[*sdk.PointsLeaderboardResult]) {
			api.GetPointsLeaderboard(&sdk.GetPointsLeaderboardArgs{Sort: sort, Cursor: cursor, Limit: limit, SeekRank: seekRank}, sdk.GetPointsLeaderboardCallback(cb))
		})
	})
	// pointsLeaderboardScrollLabel(rank, total): synchronous; the scroll
	// indicator's label parts (PointsLeaderboardScrollLabelParts) at a rank
	// among `total` ranked networks
	m["pointsLeaderboardScrollLabel"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(sdk.PointsLeaderboardScrollLabel(int64Arg(args, 0), int64Arg(args, 1)))
	})
	m["setPointsLeaderboardPublic"] = promiseMethod(func(args []js.Value) js.Value {
		public := boolArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SetPointsLeaderboardPublicResult]) {
			api.SetPointsLeaderboardPublic(&sdk.SetPointsLeaderboardPublicArgs{Public: public}, sdk.SetPointsLeaderboardPublicCallback(cb))
		})
	})
	// setEmojiTag(tag): validate with validateEmojiTag first and send `normalized`
	m["setEmojiTag"] = promiseMethod(func(args []js.Value) js.Value {
		tag := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SetEmojiTagResult]) {
			api.SetEmojiTag(&sdk.SetEmojiTagArgs{EmojiTag: tag}, sdk.SetEmojiTagCallback(cb))
		})
	})
	// validateEmojiTag(tag): synchronous; the sdk's EmojiTagValidation through
	// its json tags (ok, count, normalized, reason, message)
	m["validateEmojiTag"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(sdk.ValidateEmojiTag(stringArg(args, 0)))
	})
	// suggestEmojiTag(count): synchronous; a random tag of 1–3 distinct emoji
	// to prefill the editor with (count 0 or omitted picks the length at random)
	m["suggestEmojiTag"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(sdk.SuggestEmojiTag(int(int64Arg(args, 0))))
	})
	m["getNetworkReferralCode"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.GetNetworkReferralCodeResult]) {
			api.GetNetworkReferralCode(sdk.GetNetworkReferralCodeCallback(cb))
		})
	})
	m["validateReferralCode"] = promiseMethod(func(args []js.Value) js.Value {
		code := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.ValidateReferralCodeResult]) {
			api.ValidateReferralCode(&sdk.ValidateReferralCodeArgs{ReferralCode: code}, sdk.ValidateReferralCodeCallback(cb))
		})
	})
	m["setNetworkReferral"] = promiseMethod(func(args []js.Value) js.Value {
		code := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SetNetworkReferralResult]) {
			api.SetNetworkReferral(&sdk.SetNetworkReferralArgs{ReferralCode: code}, sdk.SetNetworkReferralCallback(cb))
		})
	})
	m["getReferralNetwork"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.GetReferralNetworkResult]) {
			api.GetReferralNetwork(sdk.GetReferralNetworkCallback(cb))
		})
	})
	m["unlinkReferralNetwork"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.UnlinkReferralNetworkResult]) {
			api.UnlinkReferralNetwork(sdk.UnlinkReferralNetworkCallback(cb))
		})
	})
	// authCodeCreate(uses, durationMinutes)
	m["authCodeCreate"] = promiseMethod(func(args []js.Value) js.Value {
		uses := int(int64Arg(args, 0))
		durationMinutes := 0.0
		if 1 < len(args) && args[1].Type() == js.TypeNumber {
			durationMinutes = args[1].Float()
		}
		return apiPromise(func(cb connect.ApiCallback[*sdk.AuthCodeCreateResult]) {
			api.AuthCodeCreate(&sdk.AuthCodeCreateArgs{Uses: uses, DurationMinutes: durationMinutes}, sdk.AuthCodeCreateCallback(cb))
		})
	})
	m["networkDelete"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.NetworkDeleteResult]) {
			api.NetworkDelete(sdk.NetworkDeleteCallback(cb))
		})
	})
	// The exact Team and Owner shown in the separate confirmation.
	m["teamDelete"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.NetworkDeleteResult]) {
			api.TeamDelete(stringArg(args, 0), stringArg(args, 1), stringArg(args, 2), sdk.NetworkDeleteCallback(cb))
		})
	})
	m["getLeaderboard"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.LeaderboardResult]) {
			api.GetLeaderboard(&sdk.GetLeaderboardArgs{}, sdk.GetLeaderboardCallback(cb))
		})
	})
	m["getNetworkLeaderboardRanking"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.GetNetworkRankingResult]) {
			api.GetNetworkLeaderboardRanking(sdk.GetNetworkLeaderboardRankingCallback(cb))
		})
	})
	m["setNetworkLeaderboardPublic"] = promiseMethod(func(args []js.Value) js.Value {
		isPublic := boolArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SetNetworkRankingPublicResult]) {
			api.SetNetworkLeaderboardPublic(&sdk.SetNetworkRankingPublicArgs{IsPublic: isPublic}, sdk.SetNetworkLeaderboardPublicCallback(cb))
		})
	})
	m["getNetworkReliability"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.GetNetworkReliabilityResult]) {
			api.GetNetworkReliability(sdk.GetNetworkReliabilityCallback(cb))
		})
	})
	// reliabilityChartOf(window, bucketCount?): synchronous; how the
	// reliability_window of a getNetworkReliability answer draws
	// (ReliabilityChart): its newest bucketCount buckets, all of them when the
	// count is absent or 0. No window draws nothing; null for a window that
	// does not read
	m["reliabilityChartOf"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		var window *sdk.ReliabilityWindow
		if 0 < len(args) && !args[0].IsNull() && !args[0].IsUndefined() {
			window = &sdk.ReliabilityWindow{}
			if err := json.Unmarshal([]byte(js.Global().Get("JSON").Call("stringify", args[0]).String()), window); err != nil {
				return js.Null()
			}
		}
		return jsJson(sdk.ReliabilityChartOfLast(window, int(int64Arg(args, 1))))
	})
	m["getNetworkRedeemedBalanceCodes"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.GetNetworkRedeemedBalanceCodesResult]) {
			api.GetNetworkRedeemedBalanceCodes(sdk.GetNetworkRedeemedBalanceCodesCallback(cb))
		})
	})
	m["redeemBalanceCode"] = promiseMethod(func(args []js.Value) js.Value {
		secret := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.RedeemBalanceCodeResult]) {
			api.RedeemBalanceCode(&sdk.RedeemBalanceCodeArgs{Secret: secret}, sdk.RedeemBalanceCodeCallback(cb))
		})
	})
	// redeemBalanceCodeOutcome(secret): redeem and classify (api_error.go).
	// Resolves { outcome, transfer_balance?, pro?, error?, transport_error? } with
	// outcome redeemed | already_redeemed | invalid | unknown; never rejects
	// for a failed call, since a failed call may still have credited the code.
	m["redeemBalanceCodeOutcome"] = promiseMethod(func(args []js.Value) js.Value {
		secret := stringArg(args, 0)
		return jsPromise(func(resolve func(any), reject func(error)) {
			resolve(jsJson(redeemBalanceCodeOutcome(
				secret,
				func(args *sdk.RedeemBalanceCodeArgs, callback sdk.RedeemBalanceCodeCallback) {
					api.RedeemBalanceCode(args, callback)
				},
				func(callback sdk.GetNetworkRedeemedBalanceCodesCallback) {
					api.GetNetworkRedeemedBalanceCodes(callback)
				},
			)))
		})
	})
	m["checkBalanceCode"] = promiseMethod(func(args []js.Value) js.Value {
		secret := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.CheckBalanceCodeResult]) {
			api.CheckBalanceCode(&sdk.CheckBalanceCodeArgs{Secret: secret}, sdk.CheckBalanceCodeCallback(cb))
		})
	})
	m["subscriptionBalance"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.SubscriptionBalanceResult]) {
			api.SubscriptionBalance(sdk.SubscriptionBalanceCallback(cb))
		})
	})

	// ----- onboarding program (mmm/onboarding/PLAN.md) -----

	// subscriptionBalanceForStorefront(storefrontCountry?): the plan response
	// with the price tier resolved for a storefront country ("" = none)
	m["subscriptionBalanceForStorefront"] = promiseMethod(func(args []js.Value) js.Value {
		storefrontCountry := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SubscriptionBalanceResult]) {
			api.SubscriptionBalanceForStorefront(storefrontCountry, sdk.SubscriptionBalanceCallback(cb))
		})
	})
	// onboardingOfferIssue(surface?, storefrontCountry?): issue the welcome
	// offer once (idempotent)
	m["onboardingOfferIssue"] = promiseMethod(func(args []js.Value) js.Value {
		surface := stringArg(args, 0)
		storefrontCountry := stringArg(args, 1)
		return apiPromise(func(cb connect.ApiCallback[*sdk.OnboardingOfferIssueResult]) {
			api.OnboardingOfferIssue(&sdk.OnboardingOfferIssueArgs{Surface: surface, StorefrontCountry: storefrontCountry}, sdk.OnboardingOfferIssueCallback(cb))
		})
	})
	// clientEventsSend(eventsJson): a json array of `{name, at?, props?}`
	// checked against the closed schema (unknown names/props reject) and
	// stamped platform "web"; at most 200 per call. Pages batch every 30 s
	// and drop an event after three failed calls.
	m["clientEventsSend"] = promiseMethod(func(args []js.Value) js.Value {
		events, err := sdk.ParseClientEventsJson(stringArg(args, 0))
		if err != nil {
			return jsRejected(err)
		}
		appVersion := stringArg(args, 1)
		locale := stringArg(args, 2)
		session := stringArg(args, 3)
		for i := 0; i < events.Len(); i++ {
			event := events.Get(i)
			if event.Platform == "" {
				event.Platform = sdk.EventPlatformWeb
			}
			if event.AppVersion == "" {
				event.AppVersion = appVersion
			}
			if event.Locale == "" {
				event.Locale = locale
			}
			if event.Session == "" {
				event.Session = session
			}
		}
		return apiPromise(func(cb connect.ApiCallback[*sdk.ClientEventsSendResult]) {
			api.ClientEventsSend(&sdk.ClientEventsSendArgs{Events: events}, sdk.ClientEventsSendCallback(cb))
		})
	})
	// clientEventNames(): the closed list of event names a page may send
	m["clientEventNames"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(sdk.ClientEventNames())
	})

	// ----- the beta's early access (sdk early_access.go) -----

	// earlyAccessRequest(program): put the network on the program's waitlist;
	// resolves `{error?: {code, message}}`, code "guest" for a guest
	// account. The state shows at the next plan read
	m["earlyAccessRequest"] = promiseMethod(func(args []js.Value) js.Value {
		program := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.EarlyAccessResult]) {
			api.EarlyAccessRequest(&sdk.EarlyAccessArgs{Program: program}, sdk.EarlyAccessCallback(cb))
		})
	})
	// earlyAccessLeave(program): leave the program's waitlist or beta
	m["earlyAccessLeave"] = promiseMethod(func(args []js.Value) js.Value {
		program := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.EarlyAccessResult]) {
			api.EarlyAccessLeave(&sdk.EarlyAccessArgs{Program: program}, sdk.EarlyAccessCallback(cb))
		})
	})
	// stripePaymentSheet(plan, storefrontCountry?, stripeVersion?)
	m["stripePaymentSheet"] = promiseMethod(func(args []js.Value) js.Value {
		plan := stringArg(args, 0)
		storefrontCountry := stringArg(args, 1)
		stripeVersion := stringArg(args, 2)
		return apiPromise(func(cb connect.ApiCallback[*sdk.StripePaymentSheetResult]) {
			api.StripePaymentSheet(&sdk.StripePaymentSheetArgs{Plan: plan, StorefrontCountry: storefrontCountry, StripeVersion: stripeVersion}, sdk.StripePaymentSheetCallback(cb))
		})
	})
	// stripePrices(storefrontCountry?): the caller's tier's Stripe price ids
	m["stripePrices"] = promiseMethod(func(args []js.Value) js.Value {
		storefrontCountry := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.StripePricesResult]) {
			api.StripePrices(storefrontCountry, sdk.StripePricesCallback(cb))
		})
	})
	// onboardingClick(token): the landing page's attribution call (no auth)
	m["onboardingClick"] = promiseMethod(func(args []js.Value) js.Value {
		token := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.OnboardingClickResult]) {
			api.OnboardingClick(&sdk.OnboardingClickArgs{Token: token}, sdk.OnboardingClickCallback(cb))
		})
	})
	// onboardingFeedbackToken(token, rating?, reason?): the feedback link's
	// pre-filled rating/reason (no auth)
	m["onboardingFeedbackToken"] = promiseMethod(func(args []js.Value) js.Value {
		token := stringArg(args, 0)
		rating := int(int64Arg(args, 1))
		reason := stringArg(args, 2)
		return apiPromise(func(cb connect.ApiCallback[*sdk.OnboardingFeedbackTokenResult]) {
			api.OnboardingFeedbackToken(token, rating, reason, sdk.OnboardingFeedbackTokenCallback(cb))
		})
	})
	// computePriceEquivalent(yearly, monthly, minorUnitDigits): synchronous;
	// the per-month sub-line math shared by every platform
	m["computePriceEquivalent"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		yearly := float64Arg(args, 0)
		monthly := float64Arg(args, 1)
		digits := int(int64Arg(args, 2))
		return jsJson(sdk.ComputePriceEquivalent(yearly, monthly, digits))
	})
	m["getNetworkUser"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.GetNetworkUserResult]) {
			api.GetNetworkUser(sdk.GetNetworkUserCallback(cb))
		})
	})

	// ----- network payout consent (CONSENT.md) -----

	// snNetworkConsentChallenge(coldkeySs58): the challenge whose exact
	// `message` the wallet signs. Rejects "network_owner_only: …" when the
	// page's credential is not the network owner's.
	m["snNetworkConsentChallenge"] = promiseMethod(func(args []js.Value) js.Value {
		coldkeySs58 := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SnNetworkConsentChallengeResult]) {
			api.SnNetworkConsentChallenge(coldkeySs58, sdk.SnNetworkConsentChallengeCallback(cb))
		})
	})
	// snNetworkConsentSubmit(coldkeySs58, message, signatureHex): another
	// account's signature resolves with error.code "signature_mismatch"; an
	// expired message rejects "challenge_expired: …"
	m["snNetworkConsentSubmit"] = promiseMethod(func(args []js.Value) js.Value {
		coldkeySs58 := stringArg(args, 0)
		message := stringArg(args, 1)
		signatureHex := stringArg(args, 2)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SnSetWalletResult]) {
			api.SnNetworkConsentSubmit(coldkeySs58, message, signatureHex, sdk.SnSetWalletCallback(cb))
		})
	})
	// snNetworkConsentStatus(): the network's newest consent
	m["snNetworkConsentStatus"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.SnNetworkConsentStatus]) {
			api.SnNetworkConsentStatus(sdk.SnNetworkConsentStatusCallback(cb))
		})
	})

	// ----- account changes that re-check what they did (sdk api_recheck.go) -----
	// Each AndRecheck resolves { outcome, result?, error_kind?,
	// retry_after_millis? } with outcome "done" | "not_done" |
	// "outcome_unknown", and never rejects for a failed call: error_kind is
	// its kind (SDK-W3). The flows' other calls are plain.

	// authEmailChangeAndRecheck(newEmail): asks for the change, and when its
	// answer was lost reads the waiting change: done when it waits for
	// newEmail, with its addresses in result
	m["authEmailChangeAndRecheck"] = promiseMethod(func(args []js.Value) js.Value {
		newEmail := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.AuthEmailChangeRecheck]) {
			api.AuthEmailChangeAndRecheck(&sdk.AuthEmailChangeArgs{NewEmail: newEmail}, sdk.AuthEmailChangeRecheckCallback(cb))
		})
	})
	// authEmailChangeConfirmAndRecheck(currentCode, newCode, newEmail): "" for
	// a code not entered; newEmail is the address the change is to, which
	// tells a completed change from an ended one
	m["authEmailChangeConfirmAndRecheck"] = promiseMethod(func(args []js.Value) js.Value {
		confirmArgs := &sdk.AuthEmailChangeConfirmArgs{CurrentCode: stringArg(args, 0), NewCode: stringArg(args, 1)}
		newEmail := stringArg(args, 2)
		return apiPromise(func(cb connect.ApiCallback[*sdk.AuthEmailChangeConfirmRecheck]) {
			api.AuthEmailChangeConfirmAndRecheck(confirmArgs, newEmail, sdk.AuthEmailChangeConfirmRecheckCallback(cb))
		})
	})
	// authEmailChangeStatus(): the account's waiting email change
	m["authEmailChangeStatus"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.AuthEmailChangeStatusResult]) {
			api.AuthEmailChangeStatus(sdk.AuthEmailChangeStatusCallback(cb))
		})
	})
	// authEmailChangeCancel(): ends the waiting change; its codes stop working
	m["authEmailChangeCancel"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.AuthEmailChangeCancelResult]) {
			api.AuthEmailChangeCancel(sdk.AuthEmailChangeCancelCallback(cb))
		})
	})
	// snWalletDisconnectCode(): emails the code that confirms the disconnect;
	// a new code replaces the last one
	m["snWalletDisconnectCode"] = promiseMethod(func(args []js.Value) js.Value {
		return apiPromise(func(cb connect.ApiCallback[*sdk.SnWalletDisconnectCodeResult]) {
			api.SnWalletDisconnectCode(sdk.SnWalletDisconnectCodeCallback(cb))
		})
	})
	// snWalletDisconnectAndRecheck(code): disconnects the payout wallet, and
	// when its answer was lost reads the wallets: done when none is left to
	// disconnect
	m["snWalletDisconnectAndRecheck"] = promiseMethod(func(args []js.Value) js.Value {
		code := stringArg(args, 0)
		return apiPromise(func(cb connect.ApiCallback[*sdk.SnWalletDisconnectRecheck]) {
			api.SnWalletDisconnectAndRecheck(code, sdk.SnWalletDisconnectRecheckCallback(cb))
		})
	})

	return js.ValueOf(m)
}

func promiseMethod(run func(args []js.Value) js.Value) js.Func {
	return js.FuncOf(func(this js.Value, args []js.Value) any {
		return run(args)
	})
}

// apiPromise runs one sdk Api call and resolves with the result as json
// (jsJson), or rejects with the sdk error as an Error carrying `kind`,
// `isTimeout` and `status` (jsError), the fields the generated TS client sets.
func apiPromise[R any](run func(callback connect.ApiCallback[R])) js.Value {
	return jsPromise(func(resolve func(any), reject func(error)) {
		run(connect.NewApiCallback[R](func(result R, err error) {
			if err != nil {
				reject(&apiCallError{err: err})
				return
			}
			resolve(jsJson(result))
		}))
	})
}

func jsRejected(err error) js.Value {
	return js.Global().Get("Promise").Call("reject", js.Global().Get("Error").New(err.Error()))
}
