//go:build !sidecar_page

package sdk

// The subscription notices every app shows beside the plan (owner,
// 2026-11-30: "Card check + Radar" and "Emails + in-app status + reminder"):
//
//   - The payment failed notice, while a store retries a payment that did not
//     go through: a free trial's first charge or a renewal (the balance's
//     payment_past_due). Retry payment opens the failing invoice's
//     Stripe-hosted page, where the same or another card pays it at once.
//     Update payment method opens ur.io's Manage subscription, the only action
//     when no page is on file. Pay with crypto opens the app's crypto payment,
//     where the app sells crypto and the balance lists a coin.
//   - The free trial's status line, on the account and plan screens, while
//     the network is in a store's free trial (Stripe, Google Play or the App
//     Store; GET /subscription/details): when it ends, and what the store
//     charges then per period, or that it won't renew.
//   - The trial reminder, a local notification TrialReminderLead (2 days)
//     before the trial ends, with the date and the price, while the trial
//     renews and the app's switch (on by default) is on. It is moved when the
//     trial's end or price changes, and canceled when the trial ends without
//     one: converted, cancelled or refunded.
//   - The Pro-ending notice (owner 2026-12-15, monetize spec D4): a year of
//     Pro that will not renew on its own, a banner from 14 days before it
//     ends and at most one local notification (subscription_state_pro_ending.go).
//   - The other-plan notice (owner 2026-12-22), after a crypto or card payment
//     was credited beside another plan: we turned that plan's renewal off, or
//     the user has to cancel it (subscription_state_other_plan.go).
//   - The request to add a sign-in (owner 2026-12-22), before or after a
//     guest's payment (subscription_state_guest.go).
//
// The button that sells Pro beside the plan is decided next to it
// (subscription_state_buy_pro.go): it also needs the shown plan.
//
// The apps hold a SubscriptionStateTracker (subscription_state_tracker.go),
// which keeps the state from the balance they already read and the details it
// reads when due. Every app shows and schedules from it, so each says and
// reminds the same. SubscriptionStateFor is the rule; the strings are the
// localizations keys named here, which each platform fills with the date and
// the price in its own locale. js/src/utils/subscription_state.ts is its
// TypeScript twin for ur.io, which shows the notice and the status line, and
// js/test/subscription_state_vectors.json holds the vectors both replay.

import (
	"fmt"
	"hash/fnv"
	"runtime"
	"strings"
	"time"
)

// The localizations keys of the payment failed notice.
const (
	// a free trial's first charge failed
	PaymentFailedMessageFirstCharge = "payment_failed_trial_notice"
	// a renewal failed
	PaymentFailedMessageRenewal = "payment_past_due_notice"
	// the actions
	PaymentFailedActionRetry         = "payment_failed_retry"
	PaymentFailedActionUpdatePayment = "payment_past_due_update_payment"
	PaymentFailedActionPayWithCrypto = "payment_failed_pay_with_crypto"
)

// The localizations keys of the trial's status line. {date} is the trial's
// end, {price} the price with its currency.
const (
	// renews at a known price, per year
	TrialStatusMessageThenYearly = "trial_status_then_yearly"
	// renews at a known price, per month
	TrialStatusMessageThenMonthly = "trial_status_then_monthly"
	// renews at a price the store did not give
	TrialStatusMessageRenews = "trial_status_renews"
	// renewal is off: no charge
	TrialStatusMessageNoRenew = "trial_status_no_renew"
)

// The localizations keys of the trial reminder: the title with {date}, the
// body with {price}.
const (
	TrialReminderTitle       = "trial_reminder_title"
	TrialReminderBodyYearly  = "trial_reminder_body_yearly"
	TrialReminderBodyMonthly = "trial_reminder_body_monthly"
	TrialReminderBody        = "trial_reminder_body"
)

// The cadences a store names (SubscriptionDetail.Cadence).
const (
	SubscriptionCadenceYearly  = "yearly"
	SubscriptionCadenceMonthly = "monthly"
)

// The payment failed notice (SubscriptionState.PaymentFailed).
type PaymentFailedNotice struct {
	// the store retrying the payment: "stripe"
	Store string
	// when the payment first failed, unix milliseconds; 0 when not known
	FailTimeMillis int64
	// a free trial's first charge failed, not a renewal
	FirstCharge bool
	// MessageKey's localizations key: PaymentFailedMessageFirstCharge or
	// PaymentFailedMessageRenewal
	MessageKey string
	// Retry payment opens this: the failing invoice's Stripe-hosted page. ""
	// when none is on file; then Update payment method is the action.
	RetryUrl string
	// Update payment method opens this: ur.io's Manage subscription, signed in
	// the way each app already opens it. "" when the server gave none.
	UpdatePaymentUrl string
	// Pay with crypto: the app sells crypto, and the balance lists a coin
	CryptoOffered bool
}

// The free trial's status (SubscriptionState.Trial).
type TrialStatus struct {
	// stripe | apple | google
	Store string
	// yearly | monthly | "" when the store did not say
	Cadence string
	// when the free period ends, unix milliseconds
	EndTimeMillis int64
	// the store charges at the end: renewal is on, or not known to be off
	Renews bool
	// PriceAmountMicros of PriceCurrency is what the store charges then
	HasPrice          bool
	PriceAmountMicros int64
	// ISO 4217
	PriceCurrency string
	// the status line's localizations key (TrialStatusMessage*)
	MessageKey string
}

// What the apps show about the subscription beside the plan. Each part is nil
// when it has nothing to show.
type SubscriptionState struct {
	PaymentFailed *PaymentFailedNotice
	Trial         *TrialStatus
	// whether Trial is known: the balance is read, and it shows no plan or
	// the details are read too. While it is not, Trial is nil for want of the
	// details, not because there is no trial, so the reminder is left as it is
	// (TrialReminderPlanFor): canceled and scheduled again it would show
	// twice.
	TrialKnown bool
	// a year of Pro that will not renew on its own, from the details and the
	// balance's crypto term; nil while Pro renews, is in a trial, or is not a
	// year, and while the details are not read (proEndingFor)
	ProEnding *ProEndingStatus
	// the other plan beside a credited payment, whose renewal we turned off or
	// the user has to cancel; nil for none, and from the tracker once the user
	// closed it (otherPlanFor)
	OtherPlan *OtherPlanNotice
	// when the guest is asked to add a sign-in (GuestSignIn*), "" for never,
	// and from the tracker once the user put it off (GuestSignInFor)
	GuestSignIn string
}

// Whether a url is one an app may open: https only.
func subscriptionStateUrl(url string) string {
	url = strings.TrimSpace(url)
	if strings.HasPrefix(url, "https://") {
		return url
	}
	return ""
}

// The unix milliseconds of an RFC 3339 time, 0 when it does not parse.
func subscriptionStateMillis(value string) int64 {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// SubscriptionStateFor is what the apps show from the balance and the details
// at nowMillis (unix milliseconds). Either may be nil while not yet read.
// cryptoPaySupported: this app sells crypto (no App Store or Google Play
// build does).
//
//   - The payment failed notice is the balance's payment_past_due, except of a
//     store the other-plan notice speaks for.
//   - The other-plan notice is the balance's crypto_other_plan or
//     card_other_plan (subscription_state_other_plan.go), also one the user
//     closed (OtherPlanNoticeShows).
//   - The trial is the first details entry in a free trial that ends after
//     nowMillis, while the balance shows a plan (current_subscription). A
//     balance with no plan means the trial ended without being paid or was
//     refunded, whatever older details say. It renews unless the store said
//     renewal is off (auto_renew false, or cancel_at_period_end).
//   - The Pro-ending notice is the year of Pro that will not renew, from the
//     details while the balance shows a plan, and the balance's crypto term
//     for a year paid in a coin (subscription_state_pro_ending.go).
func SubscriptionStateFor(
	balance *SubscriptionBalanceResult,
	details *SubscriptionDetailsResult,
	cryptoPaySupported bool,
	nowMillis int64,
) *SubscriptionState {
	appStore := subscriptionStateAppStore(cryptoPaySupported, runtime.GOOS)
	return subscriptionStateFor(balance, details, cryptoPaySupported, appStore, "", nowMillis)
}

// SubscriptionStateFor in a build of appStore (subscriptionStateAppStore), after
// the user closed the other-plan notice closedOtherPlanId ("" for none).
func subscriptionStateFor(
	balance *SubscriptionBalanceResult,
	details *SubscriptionDetailsResult,
	cryptoPaySupported bool,
	appStore string,
	closedOtherPlanId string,
	nowMillis int64,
) *SubscriptionState {
	state := &SubscriptionState{}
	if balance == nil {
		return state
	}
	state.OtherPlan = otherPlanFor(balance, appStore, closedOtherPlanId)
	state.GuestSignIn = GuestSignInFor(balance)
	if pastDue := balance.PaymentPastDue; pastDue != nil &&
		!otherPlanSpeaksFor(balance, appStore, proEndingStoreKey(pastDue.Store)) {
		notice := &PaymentFailedNotice{
			Store:            pastDue.Store,
			FailTimeMillis:   subscriptionStateMillis(pastDue.FailTime),
			FirstCharge:      pastDue.FirstCharge,
			MessageKey:       PaymentFailedMessageRenewal,
			RetryUrl:         subscriptionStateUrl(pastDue.PaymentUrl),
			UpdatePaymentUrl: subscriptionStateUrl(pastDue.UpdatePaymentUrl),
			CryptoOffered:    cryptoPaySupported && balance.CryptoAssets != nil && 0 < balance.CryptoAssets.Len(),
		}
		if notice.FirstCharge {
			notice.MessageKey = PaymentFailedMessageFirstCharge
		}
		state.PaymentFailed = notice
	}
	state.TrialKnown = balance.CurrentSubscription == nil || details != nil
	state.ProEnding = proEndingFor(balance, details, nowMillis)
	if balance.CurrentSubscription == nil || details == nil || details.Subscriptions == nil {
		return state
	}
	for i := 0; i < details.Subscriptions.Len(); i += 1 {
		detail := details.Subscriptions.Get(i)
		if detail == nil || detail.Trial == nil {
			continue
		}
		endMillis := subscriptionStateMillis(detail.Trial.EndTime)
		if endMillis <= nowMillis {
			continue
		}
		trial := &TrialStatus{
			Store:         detail.Store,
			Cadence:       detail.Cadence,
			EndTimeMillis: endMillis,
			Renews:        !(detail.AutoRenewKnown && !detail.AutoRenew) && !detail.CancelAtPeriodEnd,
		}
		if price := detail.Trial.Price; price != nil && 0 < price.AmountMicros && len(strings.TrimSpace(price.Currency)) == 3 {
			trial.HasPrice = true
			trial.PriceAmountMicros = price.AmountMicros
			trial.PriceCurrency = strings.ToUpper(strings.TrimSpace(price.Currency))
		}
		switch {
		case !trial.Renews:
			trial.MessageKey = TrialStatusMessageNoRenew
		case trial.HasPrice && trial.Cadence == SubscriptionCadenceYearly:
			trial.MessageKey = TrialStatusMessageThenYearly
		case trial.HasPrice && trial.Cadence == SubscriptionCadenceMonthly:
			trial.MessageKey = TrialStatusMessageThenMonthly
		default:
			trial.MessageKey = TrialStatusMessageRenews
		}
		state.Trial = trial
		break
	}
	return state
}

// ----- the trial reminder -----

// The trial reminder (TrialReminderPlan.Reminder): a local notification.
type TrialReminder struct {
	// identifies the reminder: its trial's store, end and price. A new id is a
	// new notification; the old one is canceled first. Short enough for any
	// platform's notification identifier.
	Id string
	// when to show it, unix milliseconds
	FireTimeMillis int64
	// the trial it reminds of, for the date and the price
	Trial *TrialStatus
	// the localizations keys: the title, with {date}, and the body, with
	// {price} when it names one
	TitleKey string
	BodyKey  string
}

// What an app does with its trial reminder (TrialReminderPlan.Action).
const (
	// nothing: the scheduled reminder (or none) is right
	TrialReminderActionNone = "none"
	// schedule Reminder, after canceling CancelId when it is not ""
	TrialReminderActionSchedule = "schedule"
	// cancel CancelId, and schedule none
	TrialReminderActionCancel = "cancel"
)

// What an app does with its trial reminder now (TrialReminderPlanFor).
type TrialReminderPlan struct {
	// TrialReminderAction*
	Action string
	// the reminder to schedule; nil unless Action is schedule
	Reminder *TrialReminder
	// the id of the reminder to cancel first; "" for none
	CancelId string
}

// The reminder's tunables.
type trialReminderSettings struct {
	// How long before the trial's end the reminder shows: 2 days, the
	// reminder the paywall promises ("Reminder before the charge", two days
	// before it).
	Lead time.Duration
	// A trial the app learns of inside Lead is still reminded, at once, when
	// at least this long is left; with less left it is not, since a reminder
	// that late helps nobody.
	CatchUpMinRemaining time.Duration
	// How long after now a caught-up reminder shows, so it is never in the
	// past when the platform schedules it.
	CatchUpDelay time.Duration
}

// A new instance on every call.
func defaultTrialReminderSettings() *trialReminderSettings {
	return &trialReminderSettings{
		Lead:                48 * time.Hour,
		CatchUpMinRemaining: 12 * time.Hour,
		CatchUpDelay:        1 * time.Minute,
	}
}

// The reminder's id: its trial's store, end and price, hashed short.
func trialReminderId(trial *TrialStatus) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s|%d|%d|%s|%s", trial.Store, trial.EndTimeMillis, trial.PriceAmountMicros, trial.PriceCurrency, trial.Cadence)
	return fmt.Sprintf("trial-%016x", h.Sum64())
}

// The reminder the state calls for at now, nil for none: a trial that renews,
// reminded Lead before its end, or soon when the app learns of it later but
// with CatchUpMinRemaining still left.
func trialReminderFor(state *SubscriptionState, now time.Time, settings *trialReminderSettings) *TrialReminder {
	if state == nil || state.Trial == nil || !state.Trial.Renews {
		return nil
	}
	trial := state.Trial
	end := time.UnixMilli(trial.EndTimeMillis)
	fire := end.Add(-settings.Lead)
	if !now.Before(fire) {
		if end.Sub(now) < settings.CatchUpMinRemaining {
			return nil
		}
		fire = now.Add(settings.CatchUpDelay)
	}
	reminder := &TrialReminder{
		Id:             trialReminderId(trial),
		FireTimeMillis: fire.UnixMilli(),
		Trial:          trial,
		TitleKey:       TrialReminderTitle,
		BodyKey:        TrialReminderBody,
	}
	if trial.HasPrice {
		switch trial.Cadence {
		case SubscriptionCadenceYearly:
			reminder.BodyKey = TrialReminderBodyYearly
		case SubscriptionCadenceMonthly:
			reminder.BodyKey = TrialReminderBodyMonthly
		}
	}
	return reminder
}

// The plan for the reminder the state calls for, against the one the app
// scheduled last.
func trialReminderPlanFor(
	state *SubscriptionState,
	enabled bool,
	scheduledReminderId string,
	now time.Time,
	settings *trialReminderSettings,
) *TrialReminderPlan {
	cancel := func() *TrialReminderPlan {
		if scheduledReminderId == "" {
			return &TrialReminderPlan{Action: TrialReminderActionNone}
		}
		return &TrialReminderPlan{Action: TrialReminderActionCancel, CancelId: scheduledReminderId}
	}
	if !enabled {
		return cancel()
	}
	if state == nil || !state.TrialKnown {
		// not known yet (the details are not read): leave the reminder as it
		// is, or one that showed would be canceled and shown again
		return &TrialReminderPlan{Action: TrialReminderActionNone}
	}
	if state.Trial == nil || !state.Trial.Renews {
		// no charge is coming: converted, cancelled, refunded
		return cancel()
	}
	if trialReminderId(state.Trial) == scheduledReminderId {
		// this trial's reminder is scheduled already, or showed already: never
		// twice, and one that showed stays in place
		return &TrialReminderPlan{Action: TrialReminderActionNone}
	}
	reminder := trialReminderFor(state, now, settings)
	if reminder == nil {
		// too late to remind of this trial; a reminder of another end or
		// price is wrong now
		return cancel()
	}
	return &TrialReminderPlan{Action: TrialReminderActionSchedule, Reminder: reminder, CancelId: scheduledReminderId}
}

// TrialReminderPlanFor is what an app does with its trial reminder at
// nowMillis (unix milliseconds). enabled is the app's Settings switch (on by
// default). scheduledReminderId is the id of the reminder the app scheduled
// last ("" for none), which the app keeps across launches and replaces with
// the plan's Reminder.Id after it schedules, or "" after it cancels. A
// reminder that already showed keeps its id, so it never shows twice, and
// while the trial is not known (TrialKnown: the details are not read yet) the
// plan leaves the reminder as it is.
func TrialReminderPlanFor(state *SubscriptionState, enabled bool, scheduledReminderId string, nowMillis int64) *TrialReminderPlan {
	return trialReminderPlanFor(state, enabled, scheduledReminderId, time.UnixMilli(nowMillis), defaultTrialReminderSettings())
}

// ----- the trial reminder in the shared local notification plan -----

// The trial reminder is one family of the shared local notification plan
// (LocalNotificationPlan, reengage_in_app.go): every app keeps it pending
// through the one scheduler that keeps the re-engagement reminders, with its
// own kind and key, so the two families never cancel each other and one
// scheduler serves both. TrialReminderPlanFor still decides it, against the
// reminder id the app keeps, so a reminder that showed never shows twice;
// GetNotificationPlan is that decision as the family's plan.

// LocalNotificationKindTrialReminder marks the trial reminder.
const LocalNotificationKindTrialReminder = "trial.reminder"

// TrialReminderNotificationKey is the trial reminder family's one key: a new
// reminder replaces the one pending under it.
const TrialReminderNotificationKey = "trial.reminder"

// TrialReminderKeys is every key of the trial reminder family, the keys an app
// cancels when it drops the family, as at sign-out (with
// ReengageReminderKeys for the re-engagement family).
func TrialReminderKeys() *StringList {
	keys := NewStringList()
	keys.Add(TrialReminderNotificationKey)
	return keys
}

// TrialReminderNotificationPlan is plan.GetNotificationPlan() for the apps
// that read the sdk through its C ABI, which carries data types' fields but
// not their methods; nil for a nil plan or a none.
func TrialReminderNotificationPlan(plan *TrialReminderPlan) *LocalNotificationPlan {
	if plan == nil {
		return nil
	}
	return plan.GetNotificationPlan()
}

// GetNotificationPlan is the plan as the family's plan for the shared
// scheduler: nil when the action is none (leave what is pending as it is);
// the family's key and nothing to schedule for a cancel; the family's key and
// the reminder to schedule otherwise. After applying it the app keeps the
// reminder's Id (Reminder.Id, or "" after a cancel) for the next
// TrialReminderPlanFor, as before.
func (self *TrialReminderPlan) GetNotificationPlan() *LocalNotificationPlan {
	switch self.Action {
	case TrialReminderActionCancel:
		return &LocalNotificationPlan{
			Keys:          TrialReminderKeys(),
			Notifications: NewLocalNotificationList(),
		}
	case TrialReminderActionSchedule:
		if self.Reminder == nil {
			return nil
		}
		notifications := NewLocalNotificationList()
		notifications.Add(&LocalNotification{
			Key:              TrialReminderNotificationKey,
			Kind:             LocalNotificationKindTrialReminder,
			FireAtUnixMillis: self.Reminder.FireTimeMillis,
			Trial:            self.Reminder.Trial,
			TitleKey:         self.Reminder.TitleKey,
			BodyKey:          self.Reminder.BodyKey,
		})
		return &LocalNotificationPlan{
			Keys:          TrialReminderKeys(),
			Notifications: notifications,
		}
	}
	return nil
}
