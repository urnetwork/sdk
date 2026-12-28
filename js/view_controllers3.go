//go:build js

package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/urnetwork/sdk"
)

// Account-plane and peer view-controller bindings (see view_controllers.go for
// the conventions). These are the controllers the android/apple account
// screens are built on, bound so the web renders the same state machines:
//   - PeerViewController                the connectable (provide-enabled) peers
//   - AccountPreferencesViewController  product-updates preference and the
//     epoch earnings email switch
//   - NetworkUserViewController         the profile: fetch + rename
//   - FeedbackViewController            send feedback
//   - ReferralCodeViewController        the referral code and its terms
//   - SubscriptionBalanceViewController balance, plan, purchase confirmation
//   - AccountDeletionViewController     the delete-account sheet's warning
//     about store subscriptions
//   - PlanChangeViewController          the screen that changes a monthly card
//     plan to yearly
// Opened from a DeviceRemote where one exists (peers need the device's live
// stream) or from an account host (account_host.go) over the api alone.

// jsJson hands an sdk result struct to JS as a plain object through its json
// tags, so the field names are the API's own (snake_case): the shapes the
// site's screens already read from the REST responses. Lists marshal as
// arrays; a nil result is null.
func jsJson(v any) js.Value {
	if v == nil {
		return js.Null()
	}
	b, err := json.Marshal(v)
	if err != nil {
		return js.Null()
	}
	return js.Global().Get("JSON").Call("parse", string(b))
}

func boolArg(args []js.Value, i int) bool {
	return i < len(args) && args[i].Truthy()
}

func stringArg(args []js.Value, i int) string {
	if i < len(args) && args[i].Type() == js.TypeString {
		return args[i].String()
	}
	return ""
}

func int64Arg(args []js.Value, i int) int64 {
	if i < len(args) && args[i].Type() == js.TypeNumber {
		return int64(args[i].Float())
	}
	return 0
}

func lifecycle(m map[string]any, start func(), stop func(), closeController func()) {
	m["close"] = jsViewControllerClose(closeController)
	m["start"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		start()
		return js.Null()
	})
	m["stop"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		stop()
		return js.Null()
	})
}

// ── PeerViewController ───────────────────────────────────────────────────────

// jsNetworkPeer is one of the network's peers, with the dot color every
// platform derives from its client id.
func jsNetworkPeer(peer *sdk.NetworkPeer) js.Value {
	if peer == nil {
		return js.Null()
	}
	roles := []any{}
	if peer.Roles != nil {
		for j := 0; j < peer.Roles.Len(); j += 1 {
			roles = append(roles, peer.Roles.Get(j))
		}
	}
	m := map[string]any{
		"provideEnabled": peer.ProvideEnabled,
		"principal":      peer.Principal,
		"deviceName":     peer.DeviceName,
		"deviceSpec":     peer.DeviceSpec,
		"roles":          roles,
		"colorHex":       peer.ColorHex(),
	}
	if peer.ClientId != nil {
		m["clientId"] = peer.ClientId.String()
	}
	return js.ValueOf(m)
}

func jsNetworkPeerList(list *sdk.NetworkPeerList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, jsNetworkPeer(list.Get(i)))
		}
	}
	return js.ValueOf(out)
}

// jsPeerViewController binds the connectable-peers list: ONLY the connected
// peers that provide (the sdk's filter, shared by every app), the count of
// all connected peers, and a listener that delivers the current list.
func jsPeerViewController(vc *sdk.PeerViewController, closeController func()) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	m["getPeers"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsNetworkPeerList(vc.GetPeers())
	})
	m["getPeerCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetPeerCount())
	})
	m["getConnectedCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetConnectedCount())
	})
	m["addPeersListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddPeersListener(&jsPeersListener{cb}))
	})
	return js.ValueOf(m)
}

type jsPeersListener struct{ cb js.Value }

func (self *jsPeersListener) PeersChanged(peers *sdk.NetworkPeerList) {
	self.cb.Invoke(jsNetworkPeerList(peers))
}

// ── AccountPreferencesViewController ─────────────────────────────────────────

func jsAccountPreferencesViewController(
	vc *sdk.AccountPreferencesViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	m["getAllowProductUpdates"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetAllowProductUpdates())
	})
	m["updateAllowProductUpdates"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.UpdateAllowProductUpdates(boolArg(args, 0))
		return js.Null()
	})
	m["addAllowProductUpdatesListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddAllowProductUpdatesListener(&jsBoolStateListener{cb}))
	})
	// the row with the email field for a network with no email login
	// (sdk.ProductUpdatesView through its json shape), and its changes
	m["setConsentContext"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetConsentContext(stringArg(args, 0), stringArg(args, 1), stringArg(args, 2))
		return js.Null()
	})
	m["getProductUpdatesView"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetProductUpdatesView())
	})
	m["getProductUpdatesError"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetProductUpdatesError())
	})
	m["updateProductUpdates"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.UpdateProductUpdates(boolArg(args, 0), stringArg(args, 1), stringArg(args, 2))
		return js.Null()
	})
	m["refresh"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Refresh()
		return js.Null()
	})
	m["addProductUpdatesViewListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddProductUpdatesViewListener(&jsProductUpdatesViewListener{cb}))
	})
	// the earnings email row beside it (sdk.EarningsEmailView through its
	// json shape), its change, and its changes
	m["getEarningsEmailView"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetEarningsEmailView())
	})
	m["getEarningsEmailError"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetEarningsEmailError())
	})
	m["updateEarningsEmail"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.UpdateEarningsEmail(boolArg(args, 0))
		return js.Null()
	})
	m["addEarningsEmailViewListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddEarningsEmailViewListener(&jsEarningsEmailViewListener{cb}))
	})
	return js.ValueOf(m)
}

type jsProductUpdatesViewListener struct{ cb js.Value }

func (self *jsProductUpdatesViewListener) ProductUpdatesViewChanged(view *sdk.ProductUpdatesView, errorCode string) {
	self.cb.Invoke(jsJson(view), errorCode)
}

type jsEarningsEmailViewListener struct{ cb js.Value }

func (self *jsEarningsEmailViewListener) EarningsEmailViewChanged(view *sdk.EarningsEmailView, errorCode string) {
	self.cb.Invoke(jsJson(view), errorCode)
}

// jsBoolStateListener serves every `StateChanged(bool)` listener interface.
type jsBoolStateListener struct{ cb js.Value }

func (self *jsBoolStateListener) StateChanged(state bool) {
	self.cb.Invoke(state)
}

// ── NetworkUserViewController ────────────────────────────────────────────────

func jsNetworkUserViewController(
	vc *sdk.NetworkUserViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	m["fetchNetworkUser"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.FetchNetworkUser()
		return js.Null()
	})
	// the cached NetworkUser through its json tags (userId, user_name,
	// user_auth, verified, auth_type, network_name, wallet_address,
	// auth_types, user_auths), null until fetched
	m["getNetworkUser"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetNetworkUser())
	})
	m["updateNetworkUser"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.UpdateNetworkUser(stringArg(args, 0))
		return js.Null()
	})
	m["addNetworkUserListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddNetworkUserListener(&jsSignalStateListener{cb}))
	})
	m["addIsLoadingListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddIsLoadingListener(&jsBoolStateListener{cb}))
	})
	m["addNetworkUserUpdateErrorListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddNetworkUserUpdateErrorListener(&jsMessageListener{cb}))
	})
	m["addNetworkUserUpdateSuccessListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddNetworkUserUpdateSuccessListener(&jsSuccessListener{cb}))
	})
	m["addIsUpdatingListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddIsUpdatingListener(&jsBoolStateListener{cb}))
	})
	return js.ValueOf(m)
}

// jsSignalStateListener serves the argument-less `StateChanged()` interfaces.
type jsSignalStateListener struct{ cb js.Value }

func (self *jsSignalStateListener) StateChanged() {
	self.cb.Invoke()
}

type jsMessageListener struct{ cb js.Value }

func (self *jsMessageListener) Message(message string) {
	self.cb.Invoke(message)
}

type jsSuccessListener struct{ cb js.Value }

func (self *jsSuccessListener) Success() {
	self.cb.Invoke()
}

// ── FeedbackViewController ───────────────────────────────────────────────────

func jsFeedbackViewController(vc *sdk.FeedbackViewController, closeController func()) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	// sendFeedback(message, starCount): a form with no text and no rating
	// sends nothing, and a rating outside 1..5 goes out as 0, no rating
	// (sdk.FeedbackSendEnabled, sdk.FeedbackSendArgsForForm)
	m["sendFeedback"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SendFeedback(stringArg(args, 0), int(int64Arg(args, 1)))
		return js.Null()
	})
	// setEmailReason(why): the email link's answer the next feedback carries
	m["setEmailReason"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetEmailReason(stringArg(args, 0))
		return js.Null()
	})
	m["addIsSendingFeedbackListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddIsSendingFeedbackListener(&jsBoolStateListener{cb}))
	})
	// setLog(text): the page's own log for the next feedback. It answers the
	// masked text, which is what goes, for the person to read first; "" takes
	// it back
	m["setLog"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.SetPageLog(stringArg(args, 0)))
	})
	// "uploading", then "uploaded", "rate_limited", "failed" or "unconfirmed"
	m["addLogListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddPageLogListener(&jsMessageListener{cb}))
	})
	// one result per send, delivered before sending returns to false; a
	// failure carries its kind (sdk.FeedbackSendErrorKind*), never the
	// error's text
	m["addFeedbackSendErrorListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddFeedbackSendErrorListener(&jsMessageListener{cb}))
	})
	m["addFeedbackSendSuccessListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddFeedbackSendSuccessListener(&jsSuccessListener{cb}))
	})
	return js.ValueOf(m)
}

// ── ReferralCodeViewController ───────────────────────────────────────────────

func jsReferralCodeViewController(
	vc *sdk.ReferralCodeViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	// the last fetched result through its json tags (referral_code,
	// total_referrals, max_referrals, bonus_per_referral_bytes,
	// referred_bonus_bytes, bonus_period_seconds, ...), null until fetched
	m["getReferralCode"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetReferralCodeResult())
	})
	m["addReferralCodeListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddReferralCodeListener(&jsReferralCodeListener{cb}))
	})
	// a fetch that ended without a code; start() fetches again
	m["addReferralCodeFetchErrorListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddReferralCodeFetchErrorListener(&jsMessageListener{cb}))
	})

	// The referral program as the screens draw it, through its json tags:
	// load_state (loading, loaded, failed), the code and the counts
	// (referral_code, total_referrals, paid_referrals, earned_gib_per_day,
	// capped), the terms with the display defaults (max_referrals,
	// bonus_gib_per_day, referred_bonus_gib_per_day), has_referral_network,
	// and the referral network (referral_network_state: loading, none, linked
	// or failed; referral_network_name; referral_network_updating). start()
	// polls it every 30 s until stop().
	m["getSnapshot"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetSnapshot())
	})
	m["addSnapshotListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddSnapshotListener(&jsReferralSnapshotListener{cb}))
	})
	// Try again for the code and counts: a failure shows loading while it reads
	m["retry"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Retry()
		return js.Null()
	})
	// looks the referral network up: when its screen opens, and its Try again
	m["refreshReferralNetwork"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.RefreshReferralNetwork()
		return js.Null()
	})
	// (code, outcome => {}) links the referral network whose code it is;
	// false, and no outcome, for an incomplete code or while a change is in
	// flight. The outcome is linked, invalid, capped or failed.
	m["updateReferralNetwork"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		var callback sdk.ReferralNetworkUpdateCallback
		if 1 < len(args) && args[1].Type() == js.TypeFunction {
			callback = &jsReferralNetworkUpdateCallback{args[1]}
		}
		return vc.UpdateReferralNetwork(stringArg(args, 0), callback)
	})
	// (outcome => {}) unlinks the referral network while one is linked; the
	// outcome is unlinked or failed
	m["unlinkReferralNetwork"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		var callback sdk.ReferralNetworkUpdateCallback
		if cb, ok := funcArg(args); ok {
			callback = &jsReferralNetworkUpdateCallback{cb}
		}
		return vc.UnlinkReferralNetwork(callback)
	})
	// the update form's gate: a code of 6 characters once trimmed and
	// upper-cased
	m["referralCodeComplete"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return sdk.ReferralCodeComplete(stringArg(args, 0))
	})
	return js.ValueOf(m)
}

type jsReferralSnapshotListener struct{ cb js.Value }

func (self *jsReferralSnapshotListener) ReferralSnapshotChanged(snapshot *sdk.ReferralSnapshot) {
	self.cb.Invoke(jsJson(snapshot))
}

type jsReferralNetworkUpdateCallback struct{ cb js.Value }

func (self *jsReferralNetworkUpdateCallback) ReferralNetworkUpdated(outcome string) {
	self.cb.Invoke(outcome)
}

type jsReferralCodeListener struct{ cb js.Value }

func (self *jsReferralCodeListener) ReferralCodeUpdated(code string) {
	self.cb.Invoke(code)
}

// ── AccountDeletionViewController ────────────────────────────────────────────

func jsAccountDeletionViewController(
	vc *sdk.AccountDeletionViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)
	m["current"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return vc.Current()
	})

	// The warning as the sheet draws it, through its json tags: checking,
	// check_failed, show_warning, subscriptions (store, period_end_time in
	// unix milliseconds, deletion_cancels, cancel_url) and
	// storage. start() checks.
	m["getSnapshot"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetSnapshot())
	})
	m["addAccountDeletionListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddAccountDeletionListener(&jsAccountDeletionListener{cb}))
	})
	// checks again: when the sheet shows again, and the caution's Try again
	m["refresh"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Refresh()
		return js.Null()
	})
	// (store) => Promise<{url, error_id}>: the page that cancels the store's
	// subscription. Stripe's is a billing portal link made now, which expires
	// minutes later, so the page opens it at once; error_id "failed" when none
	// could be made, "sign_in_again" when none can until the person signs in
	// again (sdk.AccountDeletionCancelPageErrorSignInAgain).
	m["cancelPage"] = promiseMethod(func(args []js.Value) js.Value {
		store := stringArg(args, 0)
		return jsPromise(func(resolve func(any), reject func(error)) {
			vc.CancelPage(store, &jsAccountDeletionCancelPageCallback{resolve: resolve})
		})
	})
	return js.ValueOf(m)
}

type jsAccountDeletionListener struct{ cb js.Value }

func (self *jsAccountDeletionListener) AccountDeletionChanged(snapshot *sdk.AccountDeletionSnapshot) {
	self.cb.Invoke(jsJson(snapshot))
}

type jsAccountDeletionCancelPageCallback struct{ resolve func(any) }

func (self *jsAccountDeletionCancelPageCallback) Result(url string, errorId string) {
	self.resolve(map[string]any{"url": url, "error_id": errorId})
}

// ── PlanChangeViewController ─────────────────────────────────────────────────

func jsPlanChangeViewController(
	vc *sdk.PlanChangeViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	// What the screen draws, through its json tags: phase, amount_due, credit,
	// end_time_millis, renew_price, confirm_url, message_key.
	m["getState"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetState())
	})
	m["addPlanChangeListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddPlanChangeListener(&jsPlanChangeListener{vc: vc, cb: cb}))
	})
	// reads what is to pay today: when the screen opens, and its Try again
	m["open"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Open()
		return js.Null()
	})
	// charges the amount shown, once however often it is called
	m["pay"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Pay()
		return js.Null()
	})
	return js.ValueOf(m)
}

type jsPlanChangeListener struct {
	vc *sdk.PlanChangeViewController
	cb js.Value
}

func (self *jsPlanChangeListener) PlanChangeChanged() {
	self.cb.Invoke(jsJson(self.vc.GetState()))
}

// ── TrialQuestionViewController ──────────────────────────────────────────────

func jsTrialQuestionViewController(
	vc *sdk.TrialQuestionViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	// What the screen draws, through its json tags: phase, title_key, text_key,
	// terms_key, amount_due, renew_price, other_way_key, confirm_url, skip_trial.
	m["getState"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetState())
	})
	m["addTrialQuestionListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddTrialQuestionListener(&jsTrialQuestionListener{vc: vc, cb: cb}))
	})
	// open(report): the answer of /subscription/verify-stripe-checkout; false
	// when it has no question to ask
	m["open"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeObject {
			return js.ValueOf(false)
		}
		report := &sdk.VerifyStorePurchaseResult{}
		if err := json.Unmarshal([]byte(js.Global().Get("JSON").Call("stringify", args[0]).String()), report); err != nil {
			return js.ValueOf(false)
		}
		return js.ValueOf(vc.Open(report))
	})
	// charges the amount shown, once however often it is called
	m["subscribe"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Subscribe()
		return js.Null()
	})
	// leaves the question for a new checkout: the phase "checkout"
	m["takeOtherWay"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.TakeOtherWay()
		return js.Null()
	})
	m["notNow"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.NotNow()
		return js.Null()
	})
	return js.ValueOf(m)
}

type jsTrialQuestionListener struct {
	vc *sdk.TrialQuestionViewController
	cb js.Value
}

func (self *jsTrialQuestionListener) TrialQuestionChanged() {
	self.cb.Invoke(jsJson(self.vc.GetState()))
}

// ── SubscriptionBalanceViewController ────────────────────────────────────────

func jsSubscriptionList(list *sdk.SubscriptionList) js.Value {
	out := []any{}
	if list != nil {
		for i := 0; i < list.Len(); i += 1 {
			out = append(out, jsJson(list.Get(i)))
		}
	}
	return js.ValueOf(out)
}

// jsSubscriptionBalanceViewController binds the balance / plan / purchase
// confirmation state machine (see the Go controller's doc): byte counts are
// numbers, the current subscription is its json (subscription_id, store, plan)
// or null, the confirmation state is one of idle |
// waiting_for_confirmation | confirmed | confirmation_gave_up.
func jsSubscriptionBalanceViewController(
	vc *sdk.SubscriptionBalanceViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	// state
	m["getIsPro"] = js.FuncOf(func(this js.Value, args []js.Value) any { return js.ValueOf(vc.GetIsPro()) })
	m["getIsGuest"] = js.FuncOf(func(this js.Value, args []js.Value) any { return js.ValueOf(vc.GetIsGuest()) })
	m["getIsLoaded"] = js.FuncOf(func(this js.Value, args []js.Value) any { return js.ValueOf(vc.GetIsLoaded()) })
	m["getStartBalanceByteCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetStartBalanceByteCount())
	})
	m["getAvailableByteCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetAvailableByteCount())
	})
	m["getPendingByteCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetPendingByteCount())
	})
	m["getUsedBalanceByteCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetUsedBalanceByteCount())
	})
	m["getCurrentSubscription"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetCurrentSubscription())
	})
	m["getSubscriptions"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsSubscriptionList(vc.GetSubscriptions())
	})
	m["getCurrentStore"] = js.FuncOf(func(this js.Value, args []js.Value) any { return js.ValueOf(vc.GetCurrentStore()) })
	m["getPurchaseConfirmationState"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetPurchaseConfirmationState())
	})
	m["getConfirmationBudgetRemainingMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetConfirmationBudgetRemainingMillis())
	})
	m["getPurchaseConfirmationGiveUpReason"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetPurchaseConfirmationGiveUpReason())
	})
	m["getLastFetchError"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetLastFetchError())
	})
	m["getSubscriptionBalanceResult"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetSubscriptionBalanceResult())
	})

	// actions
	m["refresh"] = js.FuncOf(func(this js.Value, args []js.Value) any { vc.Refresh(); return js.Null() })
	m["setForeground"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetForeground(boolArg(args, 0))
		return js.Null()
	})
	m["startPurchaseConfirmation"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.StartPurchaseConfirmation()
		return js.Null()
	})
	m["clearPurchaseConfirmation"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.ClearPurchaseConfirmation()
		return js.Null()
	})
	m["jwtRefreshed"] = js.FuncOf(func(this js.Value, args []js.Value) any { vc.JwtRefreshed(); return js.Null() })
	m["setStorefrontCountry"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetStorefrontCountry(stringArg(args, 0))
		return js.Null()
	})

	// tunables (millis)
	m["getBackgroundPollIntervalMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetBackgroundPollIntervalMillis())
	})
	m["setBackgroundPollIntervalMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetBackgroundPollIntervalMillis(int64Arg(args, 0))
		return js.Null()
	})
	m["getConfirmationPollIntervalMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetConfirmationPollIntervalMillis())
	})
	m["setConfirmationPollIntervalMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetConfirmationPollIntervalMillis(int64Arg(args, 0))
		return js.Null()
	})
	m["getConfirmationBudgetMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetConfirmationBudgetMillis())
	})
	m["setConfirmationBudgetMillis"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetConfirmationBudgetMillis(int64Arg(args, 0))
		return js.Null()
	})

	// listeners
	m["addSubscriptionBalanceChangeListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddSubscriptionBalanceChangeListener(&jsSubscriptionBalanceChangeListener{cb}))
	})
	m["addSubscriptionJwtOutOfSyncListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddSubscriptionJwtOutOfSyncListener(&jsSubscriptionJwtOutOfSyncListener{cb}))
	})
	m["addPurchaseConfirmationListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddPurchaseConfirmationListener(&jsPurchaseConfirmationListener{cb}))
	})
	// a failed fetch; refresh() fetches again
	m["addSubscriptionBalanceFetchErrorListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddSubscriptionBalanceFetchErrorListener(&jsMessageListener{cb}))
	})
	return js.ValueOf(m)
}

type jsSubscriptionBalanceChangeListener struct{ cb js.Value }

func (self *jsSubscriptionBalanceChangeListener) SubscriptionBalanceChanged() {
	self.cb.Invoke()
}

type jsSubscriptionJwtOutOfSyncListener struct{ cb js.Value }

func (self *jsSubscriptionJwtOutOfSyncListener) SubscriptionJwtOutOfSync(serverIsPro bool) {
	self.cb.Invoke(serverIsPro)
}

type jsPurchaseConfirmationListener struct{ cb js.Value }

func (self *jsPurchaseConfirmationListener) PurchaseConfirmationStateChanged(state string) {
	self.cb.Invoke(state)
}

// ── PointsLeaderboardViewController ──────────────────────────────────────────

// jsPointsLeaderboardViewController is the all-time points leaderboard
// (android/POINTSLEADERBOARD.md): sort, pages, load-more and the caller's own
// row. Rows and `me` cross as json through their tags, with the sdk's
// preformatted text fields (display_name, total_points_text, rank_*_text).
func jsPointsLeaderboardViewController(
	vc *sdk.PointsLeaderboardViewController,
	closeController func(),
) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)

	m["getSort"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetSort())
	})
	m["setSort"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SetSort(stringArg(args, 0))
		return js.Null()
	})
	m["loadMore"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.LoadMore()
		return js.Null()
	})
	m["refresh"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Refresh()
		return js.Null()
	})
	// seekToRank(rank): jump the loaded window to the page holding this
	// 1-based position of the sort's total order (the scroll indicator)
	m["seekToRank"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.SeekToRank(int(int64Arg(args, 0)))
		return js.Null()
	})
	m["reloadFromTop"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.ReloadFromTop()
		return js.Null()
	})
	m["loadMoreBefore"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.LoadMoreBefore()
		return js.Null()
	})
	m["hasMoreBefore"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.HasMoreBefore())
	})
	m["hasMoreAfter"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.HasMoreAfter())
	})
	m["firstLoadedPosition"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(float64(vc.FirstLoadedPosition()))
	})
	m["lastLoadedPosition"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(float64(vc.LastLoadedPosition()))
	})
	// getScrollLabel(rank): the indicator's label parts at a rank among the
	// controller's total ranked (PointsLeaderboardScrollLabelParts)
	m["getScrollLabel"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetScrollLabel(int64Arg(args, 0)))
	})
	m["getRows"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(vc.GetRows())
	})
	m["getRowCount"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetRowCount())
	})
	m["isLoading"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.IsLoading())
	})
	m["isEndReached"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.IsEndReached())
	})
	m["getMe"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		me := vc.GetMe()
		if me == nil {
			return js.Null()
		}
		return jsJson(me)
	})
	m["getErrorMessage"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(vc.GetErrorMessage())
	})
	m["getTotalRanked"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(float64(vc.GetTotalRanked()))
	})
	m["getLatestEpoch"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(float64(vc.GetLatestEpoch()))
	})
	m["getSnapshotTime"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		t := vc.GetSnapshotTime()
		if t == nil {
			return js.Null()
		}
		return jsJson(t)
	})
	m["addPointsLeaderboardListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddPointsLeaderboardListener(&jsPointsLeaderboardListener{cb}))
	})
	return js.ValueOf(m)
}

type jsPointsLeaderboardListener struct{ cb js.Value }

func (self *jsPointsLeaderboardListener) PointsLeaderboardChanged() {
	self.cb.Invoke()
}

func float64Arg(args []js.Value, i int) float64 {
	if i < len(args) && args[i].Type() == js.TypeNumber {
		return args[i].Float()
	}
	return 0
}
