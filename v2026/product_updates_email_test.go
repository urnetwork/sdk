package sdk

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The product-updates email opt-in's shared rules (product_updates_email.go)
// and its one-time prompt (ReengageInApp's ProductUpdatesPrompt*), all pure or
// on an injected clock.

func TestProductUpdatesEmailProblem(t *testing.T) {
	valid := []string{
		"a@b.co",
		"  person@Example.COM ",
		"first.last+news@mail.example.org",
		"x@xn--bcher-kva.example",
		"名前@例え.テスト",
	}
	for _, email := range valid {
		connect.AssertEqual(t, "", ProductUpdatesEmailProblem(email))
	}
	connect.AssertEqual(t, ProductUpdatesEmailErrorEmpty, ProductUpdatesEmailProblem(""))
	connect.AssertEqual(t, ProductUpdatesEmailErrorEmpty, ProductUpdatesEmailProblem("   "))
	invalid := []string{
		"plainaddress",
		"@example.com",
		"person@",
		"person@localhost",
		"person@example..com",
		"person@-example.com",
		"person@example.com-",
		"two@at@example.com",
		"has space@example.com",
		"tab\t@example.com",
		".dot@example.com",
		"dot.@example.com",
		"do..t@example.com",
		"person@exa_mple.com",
		string(make([]byte, 65)) + "@example.com",
	}
	for _, email := range invalid {
		connect.AssertEqual(t, ProductUpdatesEmailErrorInvalid, ProductUpdatesEmailProblem(email))
	}
	long := "a@" + repeatLabel(63) + "." + repeatLabel(63) + "." + repeatLabel(63) + "." + repeatLabel(63) + ".com"
	connect.AssertEqual(t, ProductUpdatesEmailErrorInvalid, ProductUpdatesEmailProblem(long))
}

func repeatLabel(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}

func TestNormalizeProductUpdatesEmailLowersOnlyTheDomain(t *testing.T) {
	connect.AssertEqual(t, "Person.Name@example.com", NormalizeProductUpdatesEmail("  Person.Name@EXAMPLE.Com "))
	connect.AssertEqual(t, "no-at", NormalizeProductUpdatesEmail(" no-at "))
}

// A network with no email login has its tick off until an address is on
// file, however the sign-up form left product_updates: the row starts
// unchecked, and the prompt may point to it.
func TestProductUpdatesViewWithoutEmailLoginStartsUnchecked(t *testing.T) {
	view := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdates:      true,
		ProductUpdatesEmail: &ProductUpdatesEmailState{},
	})
	connect.AssertEqual(t, false, view.Checked)
	connect.AssertEqual(t, true, view.ShowsEmail)
	connect.AssertEqual(t, "", view.Email)
	connect.AssertEqual(t, false, view.PendingConfirmation)
	connect.AssertEqual(t, false, view.Confirmed)
	connect.AssertEqual(t, true, view.PromptEligible)
}

func TestProductUpdatesViewPendingThenConfirmed(t *testing.T) {
	pending := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdates: true,
		ProductUpdatesEmail: &ProductUpdatesEmailState{
			Email:         "a@b.co",
			ConfirmSentAt: "2026-11-30T15:00:00Z",
		},
	})
	connect.AssertEqual(t, true, pending.Checked)
	connect.AssertEqual(t, true, pending.ShowsEmail)
	connect.AssertEqual(t, "a@b.co", pending.Email)
	connect.AssertEqual(t, true, pending.PendingConfirmation)
	connect.AssertEqual(t, false, pending.Confirmed)
	connect.AssertEqual(t, "2026-11-30T15:00:00Z", pending.ConfirmSentAt)
	connect.AssertEqual(t, false, pending.PromptEligible)

	confirmed := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdates: true,
		ProductUpdatesEmail: &ProductUpdatesEmailState{
			Email:     "a@b.co",
			Confirmed: true,
		},
	})
	connect.AssertEqual(t, true, confirmed.Checked)
	connect.AssertEqual(t, false, confirmed.PendingConfirmation)
	connect.AssertEqual(t, true, confirmed.Confirmed)
	connect.AssertEqual(t, "", confirmed.ConfirmSentAt)

	// the tick turned off keeps the address in the field, and the network
	// has been here: no prompt
	off := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdates: false,
		ProductUpdatesEmail: &ProductUpdatesEmailState{
			Email:     "a@b.co",
			Confirmed: true,
		},
	})
	connect.AssertEqual(t, false, off.Checked)
	connect.AssertEqual(t, true, off.ShowsEmail)
	connect.AssertEqual(t, "a@b.co", off.Email)
	connect.AssertEqual(t, false, off.Confirmed)
	connect.AssertEqual(t, false, off.PromptEligible)
}

// An email login keeps the plain tick, as does a server that predates the
// opt-in (no email state) and a row not read yet.
func TestProductUpdatesViewPlainTick(t *testing.T) {
	login := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdates:      true,
		ProductUpdatesEmail: &ProductUpdatesEmailState{EmailLogin: true},
	})
	connect.AssertEqual(t, true, login.Checked)
	connect.AssertEqual(t, false, login.ShowsEmail)
	connect.AssertEqual(t, false, login.PromptEligible)

	older := NewProductUpdatesView(&AccountPreferencesGetResult{ProductUpdates: true})
	connect.AssertEqual(t, true, older.Checked)
	connect.AssertEqual(t, false, older.ShowsEmail)
	connect.AssertEqual(t, false, older.PromptEligible)

	unread := NewProductUpdatesView(nil)
	connect.AssertEqual(t, false, unread.Checked)
	connect.AssertEqual(t, false, unread.ShowsEmail)
	connect.AssertEqual(t, false, unread.PromptEligible)
}

// Turning the tick on with an address records the consent: the exact text
// version, the platform, version, language and surface.
func TestProductUpdatesSetArgsRecordTheConsent(t *testing.T) {
	args := NewProductUpdatesSetArgs(true, " Person@Example.COM ", ProductUpdatesSurfacePrompt, "IOS", "2026.11.30", "de-DE")
	connect.AssertEqual(t, true, args.ProductUpdates)
	connect.AssertEqual(t, "Person@example.com", args.ProductUpdatesEmail)
	connect.AssertEqual(t, ProductUpdatesConsentTextVersion, args.Consent.TextVersion)
	connect.AssertEqual(t, "product_updates_email_1", args.Consent.TextVersion)
	connect.AssertEqual(t, EventPlatformIos, args.Consent.Platform)
	connect.AssertEqual(t, "2026.11.30", args.Consent.AppVersion)
	connect.AssertEqual(t, "de-DE", args.Consent.Locale)
	connect.AssertEqual(t, ProductUpdatesSurfacePrompt, args.Consent.Surface)

	wire, err := json.Marshal(args)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(
		t,
		`{"product_updates":true,"product_updates_email":"Person@example.com","consent":{"text_version":"product_updates_email_1","platform":"ios","app_version":"2026.11.30","locale":"de-DE","surface":"prompt"}}`,
		string(wire),
	)

	// any other surface is the Settings row
	connect.AssertEqual(t, ProductUpdatesSurfaceSettings, NewProductUpdatesSetArgs(true, "a@b.co", "", "android", "1", "en").Consent.Surface)
	connect.AssertEqual(t, ProductUpdatesSurfaceSettings, NewProductUpdatesSetArgs(true, "a@b.co", "elsewhere", "android", "1", "en").Consent.Surface)
}

// Turning the tick off sends no address and records no consent; neither does
// the plain tick of an email login.
func TestProductUpdatesSetArgsWithoutAnAddress(t *testing.T) {
	off := NewProductUpdatesSetArgs(false, "a@b.co", ProductUpdatesSurfaceSettings, "android", "1", "en")
	connect.AssertEqual(t, false, off.ProductUpdates)
	connect.AssertEqual(t, "", off.ProductUpdatesEmail)
	connect.AssertEqual(t, (*ProductUpdatesConsent)(nil), off.Consent)
	wire, err := json.Marshal(off)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, `{"product_updates":false}`, string(wire))

	plain := NewProductUpdatesSetArgs(true, "  ", ProductUpdatesSurfaceSettings, "android", "1", "en")
	connect.AssertEqual(t, true, plain.ProductUpdates)
	connect.AssertEqual(t, (*ProductUpdatesConsent)(nil), plain.Consent)
}

func TestAccountPreferencesWireShape(t *testing.T) {
	var result AccountPreferencesGetResult
	connect.AssertEqual(t, nil, json.Unmarshal([]byte(
		`{"product_updates":true,"product_updates_email":{"email_login":false,"email":"a@b.co","confirmed":false,"confirm_sent_at":"2026-11-30T15:00:00Z"}}`,
	), &result))
	connect.AssertEqual(t, true, result.ProductUpdates)
	connect.AssertEqual(t, "a@b.co", result.ProductUpdatesEmail.Email)
	connect.AssertEqual(t, "2026-11-30T15:00:00Z", result.ProductUpdatesEmail.ConfirmSentAt)

	var older AccountPreferencesGetResult
	connect.AssertEqual(t, nil, json.Unmarshal([]byte(`{"product_updates":true}`), &older))
	connect.AssertEqual(t, (*ProductUpdatesEmailState)(nil), older.ProductUpdatesEmail)

	var refused AccountPreferencesSetResult
	connect.AssertEqual(t, nil, json.Unmarshal([]byte(
		`{"preferences":{"product_updates":false,"product_updates_email":{}},"error":{"code":"rate_limited"}}`,
	), &refused))
	connect.AssertEqual(t, ProductUpdatesEmailErrorRateLimited, ProductUpdatesSetResultError(&refused))
	connect.AssertEqual(t, "", ProductUpdatesSetResultError(&AccountPreferencesSetResult{}))
	connect.AssertEqual(t, "", ProductUpdatesSetResultError(nil))
	connect.AssertEqual(t, ProductUpdatesEmailErrorFailed, ProductUpdatesSetResultError(&AccountPreferencesSetResult{Error: &AccountPreferencesSetError{}}))
}

// ----- the one-time prompt -----

// testingConnectOnDays records a connection at noon UTC on each of n
// consecutive days from the clock's day.
func testingConnectOnDays(h *testingReengage, n int) {
	for i := 0; i < n; i += 1 {
		h.reengage.RecordConnected(true, 0)
		h.clock.advance(24 * time.Hour)
	}
}

// The prompt waits for connections on 7 distinct local days: 6 days are not
// enough, and many connections on one day count once.
func TestProductUpdatesPromptAfterSevenConnectedDays(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	connect.AssertEqual(t, false, h.reengage.ProductUpdatesPromptDue())

	for i := 0; i < 20; i += 1 {
		h.reengage.RecordConnected(true, 0)
		h.clock.advance(10 * time.Minute)
	}
	connect.AssertEqual(t, false, h.reengage.ProductUpdatesPromptDue())

	h.clock.advance(24 * time.Hour)
	testingConnectOnDays(h, 5)
	// six days
	connect.AssertEqual(t, false, h.reengage.ProductUpdatesPromptDue())
	connect.AssertEqual(t, false, h.reengage.ShouldShowProductUpdatesPrompt(true))

	testingConnectOnDays(h, 1)
	connect.AssertEqual(t, true, h.reengage.ProductUpdatesPromptDue())
	connect.AssertEqual(t, true, h.reengage.ShouldShowProductUpdatesPrompt(true))
}

// The days need not be consecutive, and a day is the device's local day.
func TestProductUpdatesPromptCountsLocalDays(t *testing.T) {
	// 23:30 and 00:30 UTC on consecutive UTC days are the same local day at
	// UTC-3, and different ones at UTC
	h := testingNewReengage(t, EventPlatformIos, time.Date(2026, 12, 1, 23, 30, 0, 0, time.UTC))
	h.reengage.RecordConnected(true, -3*3600)
	h.clock.advance(time.Hour)
	h.reengage.RecordConnected(true, -3*3600)
	connect.AssertEqual(t, 1, h.reengage.connectedDays())

	h2 := testingNewReengage(t, EventPlatformIos, time.Date(2026, 12, 1, 23, 30, 0, 0, time.UTC))
	h2.reengage.RecordConnected(true, 0)
	h2.clock.advance(time.Hour)
	h2.reengage.RecordConnected(true, 0)
	connect.AssertEqual(t, 2, h2.reengage.connectedDays())

	// gaps between the days don't matter
	h3 := testingNewReengage(t, EventPlatformLinux, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	for i := 0; i < 7; i += 1 {
		h3.reengage.RecordConnected(true, 0)
		h3.clock.advance(5 * 24 * time.Hour)
	}
	connect.AssertEqual(t, true, h3.reengage.ProductUpdatesPromptDue())

	// a zone change back a day counts nothing twice
	h4 := testingNewReengage(t, EventPlatformWindows, time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC))
	h4.reengage.RecordConnected(true, 0)
	h4.clock.advance(time.Minute)
	h4.reengage.RecordConnected(true, -5*3600)
	connect.AssertEqual(t, 1, h4.reengage.connectedDays())
}

// Shown once, it never shows again, answered or not; across instances too.
func TestProductUpdatesPromptShowsOnce(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	testingConnectOnDays(h, 7)
	connect.AssertEqual(t, true, h.reengage.ShouldShowProductUpdatesPrompt(true))
	h.reengage.ProductUpdatesPromptShown()
	h.reengage.ProductUpdatesPromptDismissed()

	connect.AssertEqual(t, false, h.reengage.ProductUpdatesPromptDue())
	connect.AssertEqual(t, false, h.reengage.ShouldShowProductUpdatesPrompt(true))
	testingConnectOnDays(h, 30)
	connect.AssertEqual(t, false, h.reengage.ShouldShowProductUpdatesPrompt(true))

	// a second shown records nothing more
	h.reengage.ProductUpdatesPromptShown()
	connect.AssertEqual(t, 1, len(h.eventsNamed(EventProductUpdatesPromptShown)))

	reopened := testingOpenReengage(EventPlatformAndroid, h.clock.now, h.statePath)
	connect.AssertEqual(t, false, reopened.reengage.ProductUpdatesPromptDue())
	connect.AssertEqual(t, false, reopened.reengage.ShouldShowProductUpdatesPrompt(true))

	shown := h.eventsNamed(EventProductUpdatesPromptShown)[0]
	connect.AssertEqual(t, float64(7), testingEventProps(t, shown)["connected_days"])
	connect.AssertEqual(t, 1, len(h.eventsNamed(EventProductUpdatesPromptDismissed)))
}

// A network with an email login, or an address already on file, settles the
// prompt for good without showing it.
func TestProductUpdatesPromptNotEligibleSettles(t *testing.T) {
	h := testingNewReengage(t, EventPlatformMacos, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	testingConnectOnDays(h, 7)
	connect.AssertEqual(t, true, h.reengage.ProductUpdatesPromptDue())
	connect.AssertEqual(t, false, h.reengage.ShouldShowProductUpdatesPrompt(false))
	connect.AssertEqual(t, false, h.reengage.ProductUpdatesPromptDue())
	// eligible later changes nothing: the prompt is settled
	connect.AssertEqual(t, false, h.reengage.ShouldShowProductUpdatesPrompt(true))
	connect.AssertEqual(t, 0, len(h.eventsNamed(EventProductUpdatesPromptShown)))
}

// The prompt's eligibility is the row's: no email login, no address on file.
func TestProductUpdatesPromptEligibilityFollowsTheRow(t *testing.T) {
	eligible := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdates:      true,
		ProductUpdatesEmail: &ProductUpdatesEmailState{},
	})
	h := testingNewReengage(t, EventPlatformAndroid, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	testingConnectOnDays(h, 7)
	connect.AssertEqual(t, true, h.reengage.ShouldShowProductUpdatesPrompt(eligible.PromptEligible))

	onFile := NewProductUpdatesView(&AccountPreferencesGetResult{
		ProductUpdatesEmail: &ProductUpdatesEmailState{Email: "a@b.co"},
	})
	h2 := testingNewReengage(t, EventPlatformAndroid, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	testingConnectOnDays(h2, 7)
	connect.AssertEqual(t, false, h2.reengage.ShouldShowProductUpdatesPrompt(onFile.PromptEligible))
}

// A sign-out's Reset starts the count again for the next network.
func TestProductUpdatesPromptResetBySignOut(t *testing.T) {
	h := testingNewReengage(t, EventPlatformIos, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	testingConnectOnDays(h, 7)
	h.reengage.ProductUpdatesPromptShown()
	h.reengage.Reset()
	connect.AssertEqual(t, 0, h.reengage.connectedDays())
	connect.AssertEqual(t, false, h.reengage.ProductUpdatesPromptDue())
	testingConnectOnDays(h, 7)
	connect.AssertEqual(t, true, h.reengage.ShouldShowProductUpdatesPrompt(true))
}

func TestProductUpdatesPromptEventsAreInTheSchema(t *testing.T) {
	for _, event := range []*ClientEvent{
		newProductUpdatesPromptEvent(EventProductUpdatesPromptShown, 7),
		newProductUpdatesPromptEvent(EventProductUpdatesPromptOpened, 7),
		newProductUpdatesPromptEvent(EventProductUpdatesPromptDismissed, 9),
	} {
		keys, ok := clientEventPropKeys[event.Name]
		connect.AssertEqual(t, true, ok)
		connect.AssertEqual(t, []string{"connected_days"}, keys)
		props := testingEventProps(t, event)
		connect.AssertEqual(t, 1, len(props))
	}
}

// A tick change before the first read keeps the typed address: the server
// decides, as an email login refuses it. Once read, a row without the email
// field sends none, and a row with it checks the address first.
func TestProductUpdatesChangeEmailBeforeTheFirstRead(t *testing.T) {
	unread := NewProductUpdatesView(nil)
	email, problem := productUpdatesChangeEmail(unread, false, true, "a@b.co")
	connect.AssertEqual(t, "a@b.co", email)
	connect.AssertEqual(t, "", problem)
	_, problem = productUpdatesChangeEmail(unread, false, true, "nope")
	connect.AssertEqual(t, ProductUpdatesEmailErrorInvalid, problem)
	// nothing typed before the read: the plain tick
	email, problem = productUpdatesChangeEmail(unread, false, true, "  ")
	connect.AssertEqual(t, "", email)
	connect.AssertEqual(t, "", problem)

	plain := NewProductUpdatesView(&AccountPreferencesGetResult{ProductUpdatesEmail: &ProductUpdatesEmailState{EmailLogin: true}})
	email, problem = productUpdatesChangeEmail(plain, true, true, "a@b.co")
	connect.AssertEqual(t, "", email)
	connect.AssertEqual(t, "", problem)

	field := NewProductUpdatesView(&AccountPreferencesGetResult{ProductUpdatesEmail: &ProductUpdatesEmailState{}})
	_, problem = productUpdatesChangeEmail(field, true, true, "")
	connect.AssertEqual(t, ProductUpdatesEmailErrorEmpty, problem)
	email, problem = productUpdatesChangeEmail(field, true, true, "a@b.co")
	connect.AssertEqual(t, "a@b.co", email)
	connect.AssertEqual(t, "", problem)
	// turning it off needs no valid address
	_, problem = productUpdatesChangeEmail(field, true, false, "")
	connect.AssertEqual(t, "", problem)
}
