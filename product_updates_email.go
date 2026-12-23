//go:build !sidecar_page

package sdk

import (
	"strings"
	"unicode"
)

// The product-updates email opt-in (owner, 2026-11-30: "There is a product
// updates tick in the account settings. Adding an email address there seems
// like the best place to put it."). Most networks sign in with a seed phrase,
// a wallet or as a guest, so the account's "Send me product updates" tick has
// nowhere to send to. For those networks the Settings row adds an email field
// under the tick and a line saying what the tick agrees to. The tick starts
// off for them (an address is needed first), turning it on records the
// consent with the address, and the server mails nothing to the address until
// it confirms from the confirmation email (double opt-in). A network that
// signs in with an email keeps the plain tick: its product updates go to its
// login.
//
// Every rule is here so the apps agree: what the row shows
// (NewProductUpdatesView), whether an address may go (ProductUpdatesEmailProblem),
// and what the change sends (NewProductUpdatesSetArgs). The apps supply the
// words and the controls. The one-time prompt that points to the row is
// ReengageInApp's (ShouldShowProductUpdatesPrompt).

// ProductUpdatesConsentTextVersion names the exact consent words the row shows
// with the email field, in the app's language: the tick's label (localizations
// key send_product_updates, "Send me product updates") and the line under the
// field (product_updates_email_consent). The server keeps it with every
// consent. Changing either English text needs a new version here; the
// localizations test gen/product-updates-consent.test.mjs pins the words of
// each version.
const ProductUpdatesConsentTextVersion = "product_updates_email_1"

// Where the tick was turned on (ProductUpdatesConsent.Surface).
const (
	// the account Settings row
	ProductUpdatesSurfaceSettings = "settings"
	// the account Settings row, opened from the one-time prompt
	ProductUpdatesSurfacePrompt = "prompt"
)

// Why an address or a change was refused (AccountPreferencesSetError.Code,
// ProductUpdatesEmailProblem, the view controller's error).
const (
	// no address typed
	ProductUpdatesEmailErrorEmpty = "empty"
	// not an email address
	ProductUpdatesEmailErrorInvalid = "invalid"
	// too many confirmation emails lately; the address stays on file and a
	// later try sends
	ProductUpdatesEmailErrorRateLimited = "rate_limited"
	// the network signs in with an email, and product updates go there
	ProductUpdatesEmailErrorEmailLogin = "email_login"
	// the change failed; nothing changed
	ProductUpdatesEmailErrorFailed = "failed"
	// the view controller's only: the change's outcome is unknown, and the
	// preferences read after it did not show it, so the row shows what the
	// server keeps ("couldn't confirm the change"); ApiErrorKindOutcomeUnknown
	ProductUpdatesEmailErrorOutcomeUnknown = "outcome_unknown"
	// the view controller's only: the change was refused before it was sent,
	// for want of the network credential; nothing changed, and the person
	// signs in again (ApiErrorKindNotSent)
	ProductUpdatesEmailErrorNotSent = "not_sent"
	// the view controller's only: the server could not take the change now;
	// nothing changed, and a try in a moment can (ApiErrorKindRetryShortly)
	ProductUpdatesEmailErrorRetryShortly = "retry_shortly"
)

// The longest address (RFC 5321's path limit, less the brackets) and the
// longest local part.
const (
	productUpdatesEmailMaxLength      = 254
	productUpdatesEmailMaxLocalLength = 64
)

// NormalizeProductUpdatesEmail is the address as it is sent and kept: without
// surrounding space, the domain in lower case. The local part keeps its case,
// which a mail server may honor.
func NormalizeProductUpdatesEmail(email string) string {
	email = strings.TrimSpace(email)
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return email
	}
	return email[:at] + "@" + strings.ToLower(email[at+1:])
}

// ProductUpdatesEmailProblem is why the address can't be used
// (ProductUpdatesEmailErrorEmpty or ProductUpdatesEmailErrorInvalid), or ""
// when it can: one "@" between a local part and a domain with a dot, no space
// or control character, and within the length limits. The server applies the
// same rule. Whether the mailbox exists is what the confirmation shows.
func ProductUpdatesEmailProblem(email string) string {
	email = NormalizeProductUpdatesEmail(email)
	if email == "" {
		return ProductUpdatesEmailErrorEmpty
	}
	if productUpdatesEmailMaxLength < len(email) {
		return ProductUpdatesEmailErrorInvalid
	}
	for _, r := range email {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ProductUpdatesEmailErrorInvalid
		}
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || productUpdatesEmailMaxLocalLength < len(local) || strings.Contains(domain, "@") {
		return ProductUpdatesEmailErrorInvalid
	}
	if strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return ProductUpdatesEmailErrorInvalid
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return ProductUpdatesEmailErrorInvalid
	}
	for _, label := range labels {
		if label == "" || 63 < len(label) || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return ProductUpdatesEmailErrorInvalid
		}
		for _, r := range label {
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-') {
				return ProductUpdatesEmailErrorInvalid
			}
		}
	}
	return ""
}

// ProductUpdatesView is what the account Settings row shows.
type ProductUpdatesView struct {
	// the tick. For a network with no email login it is on only with an
	// address on file, so it starts off however the sign-up form was left.
	Checked bool
	// show the email field and the consent line under the tick: the network
	// has no email login (and the server takes an address)
	ShowsEmail bool
	// the address on file, to fill the field with; "" for none
	Email string
	// the tick is on and the confirmation email waits for its click: nothing
	// is mailed until then
	PendingConfirmation bool
	// the tick is on and the address confirmed it: product updates go there
	Confirmed bool
	// RFC 3339; when the last confirmation email went out ("" before the
	// first, or without a pending confirmation)
	ConfirmSentAt string
	// the network has no email login and no address on file, so the one-time
	// prompt may point to the row (ReengageInApp.ShouldShowProductUpdatesPrompt)
	PromptEligible bool
}

// NewProductUpdatesView is the row for a preferences result. A nil result
// (none read yet) shows the plain tick, off. A server that predates the email
// opt-in sends no email state, and the row stays the plain tick.
func NewProductUpdatesView(preferences *AccountPreferencesGetResult) *ProductUpdatesView {
	view := &ProductUpdatesView{}
	if preferences == nil {
		return view
	}
	state := preferences.ProductUpdatesEmail
	if state == nil || state.EmailLogin {
		view.Checked = preferences.ProductUpdates
		return view
	}
	view.ShowsEmail = true
	view.Email = strings.TrimSpace(state.Email)
	view.Checked = preferences.ProductUpdates && view.Email != ""
	if view.Checked {
		view.Confirmed = state.Confirmed
		view.PendingConfirmation = !state.Confirmed
		if view.PendingConfirmation {
			view.ConfirmSentAt = state.ConfirmSentAt
		}
	}
	view.PromptEligible = view.Email == ""
	return view
}

// NewProductUpdatesSetArgs is the change the row sends when the tick changes:
// on with the typed address and its consent (the exact text version, the
// platform, app version and language, and where it was turned on), or off.
// An empty email turns the tick on without an address, for a network that
// signs in with an email. Check the address with ProductUpdatesEmailProblem
// first; the server refuses an invalid one.
func NewProductUpdatesSetArgs(
	checked bool,
	email string,
	surface string,
	platform string,
	appVersion string,
	locale string,
) *AccountPreferencesSetArgs {
	args := &AccountPreferencesSetArgs{
		ProductUpdates: checked,
	}
	email = NormalizeProductUpdatesEmail(email)
	if !checked || email == "" {
		return args
	}
	if surface != ProductUpdatesSurfacePrompt {
		surface = ProductUpdatesSurfaceSettings
	}
	args.ProductUpdatesEmail = email
	args.Consent = &ProductUpdatesConsent{
		TextVersion: ProductUpdatesConsentTextVersion,
		Platform:    strings.ToLower(strings.TrimSpace(platform)),
		AppVersion:  strings.TrimSpace(appVersion),
		Locale:      strings.TrimSpace(locale),
		Surface:     surface,
	}
	return args
}

// productUpdatesChangeEmail is the address a tick change sends, or why the
// change can't go (ProductUpdatesEmailErrorEmpty or
// ProductUpdatesEmailErrorInvalid): the typed address, checked, where the row
// shows the email field, and none where it doesn't (an email login, an older
// server). Before the first read of the preferences (loaded false) the row
// can't know which it is, so a typed address goes with the change and the
// server decides: an email login refuses it (ProductUpdatesEmailErrorEmailLogin)
// and keeps the plain tick. Dropping it there would turn the tick on with no
// address, which mails nothing and loses what was typed.
func productUpdatesChangeEmail(view *ProductUpdatesView, loaded bool, checked bool, email string) (string, string) {
	showsEmail := view != nil && view.ShowsEmail
	if !loaded && strings.TrimSpace(email) != "" {
		showsEmail = true
	}
	if !showsEmail {
		return "", ""
	}
	if checked {
		if problem := ProductUpdatesEmailProblem(email); problem != "" {
			return "", problem
		}
	}
	return email, ""
}

// ProductUpdatesSetResultError is a change's refusal
// (ProductUpdatesEmailError*), "" for none.
func ProductUpdatesSetResultError(result *AccountPreferencesSetResult) string {
	if result == nil || result.Error == nil {
		return ""
	}
	if result.Error.Code == "" {
		return ProductUpdatesEmailErrorFailed
	}
	return result.Error.Code
}
