//go:build !ios_extension

// The tests of crypto_invoice_confirmation_grace_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of crypto_invoice_confirmation_grace_test.go
// builds there.
package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Started, with the Bitcoin yearly invoice quoted now and its pending status
// answering every poll; returns the quote's end.
func (self *cryptoInvoiceHarness) startBtcInvoice() time.Time {
	self.t.Helper()
	intent := cryptoInvoiceTestBtcIntent(self.clock.now)
	expiresAt := self.clock.now.Add(cryptoInvoiceTestQuoteTtl)
	self.api.intentResult = intent
	self.api.statusResult = cryptoInvoiceTestBtcStatus(CryptoPaymentStatusPending, expiresAt)
	self.vc.Start()
	self.vc.step()
	self.vc.StartInvoice(CryptoAssetBtc, PlanYearly, "", "US")
	self.vc.step()
	connect.AssertEqual(self.t, self.vc.GetState().Phase, CryptoInvoicePhaseOpen)
	return expiresAt
}

// The countdown ends at the quote's expiry, as for every coin; then, while the
// server keeps the invoice pending through the grace, it awaits confirmation:
// no requote is asked. Once the grace is over, or the server says expired, it
// is an expired quote again, and Refresh quote works; a payment that confirms
// in the grace ends the wait too.
func TestCryptoInvoiceBitcoinAwaitsConfirmationThroughTheGrace(t *testing.T) {
	harness := newCryptoInvoiceHarness(t, t.TempDir())
	harness.startBtcInvoice()
	state := harness.vc.GetState()
	connect.AssertEqual(t, state.ConfirmationGraceSeconds, cryptoInvoiceTestBtcGraceInSec)
	connect.AssertEqual(t, state.SecondsLeft, 1800)
	connect.AssertEqual(t, state.AwaitingConfirmation, false)
	connect.AssertEqual(t, harness.saved().ConfirmationGraceSeconds, cryptoInvoiceTestBtcGraceInSec)

	// the window's last second: payable
	harness.advance(cryptoInvoiceTestQuoteTtl - time.Second)
	state = harness.vc.GetState()
	connect.AssertEqual(t, state.SecondsLeft, 1)
	connect.AssertEqual(t, state.AwaitingConfirmation, false)

	// the quote ended, the server still says pending: awaiting confirmation
	harness.advance(time.Second)
	state = harness.vc.GetState()
	connect.AssertEqual(t, state.SecondsLeft, 0)
	connect.AssertEqual(t, state.Status, CryptoPaymentStatusPending)
	connect.AssertEqual(t, state.AwaitingConfirmation, true)
	// no requote: the server refuses one in the grace
	harness.vc.Requote()
	connect.AssertEqual(t, len(harness.api.requoteCalls), 0)
	connect.AssertEqual(t, harness.vc.GetState().Refreshing, false)

	// through the grace, on the quote's own clock
	harness.advance(cryptoInvoiceTestBtcGrace - time.Second)
	connect.AssertEqual(t, harness.vc.GetState().AwaitingConfirmation, true)
	harness.advance(time.Second)
	connect.AssertEqual(t, harness.vc.GetState().AwaitingConfirmation, false)

	// the server's expired: an expired quote, refreshed as before
	harness.api.statusResult = cryptoInvoiceTestBtcStatus(CryptoPaymentStatusExpired, harness.clock.now.Add(-cryptoInvoiceTestBtcGrace))
	harness.advance(time.Minute)
	state = harness.vc.GetState()
	connect.AssertEqual(t, state.Status, CryptoPaymentStatusExpired)
	connect.AssertEqual(t, state.AwaitingConfirmation, false)
	harness.api.holdRequote = true
	harness.vc.Requote()
	connect.AssertEqual(t, len(harness.api.requoteCalls), 1)
	connect.AssertEqual(t, harness.vc.GetState().Refreshing, true)
}

// The end of the grace is announced when it comes, on the quote's clock, even
// with no poll answering: the loop wakes for it, and the listeners hear that
// AwaitingConfirmation ended.
func TestCryptoInvoiceBitcoinGraceEndWakesTheScreen(t *testing.T) {
	harness := newCryptoInvoiceHarness(t, t.TempDir())
	harness.startBtcInvoice()
	// the countdown's last tick, and a poll left in flight
	harness.api.holdStatus = true
	harness.advance(cryptoInvoiceTestQuoteTtl)
	connect.AssertEqual(t, harness.vc.GetState().AwaitingConfirmation, true)
	// the countdown done and the poll in flight: the grace's end is the next wake
	delay, arm := harness.vc.step()
	connect.AssertEqual(t, arm, true)
	connect.AssertEqual(t, delay, cryptoInvoiceTestBtcGrace)
	changes := harness.changes
	harness.advance(cryptoInvoiceTestBtcGrace)
	connect.AssertEqual(t, harness.changes, changes+1)
	connect.AssertEqual(t, harness.vc.GetState().AwaitingConfirmation, false)
	// nothing more to wake for
	_, arm = harness.vc.step()
	connect.AssertEqual(t, arm, false)
}

// A payment mined in the grace ends the wait: confirming, then paid.
func TestCryptoInvoiceBitcoinPaymentMinedInTheGraceEndsTheWait(t *testing.T) {
	harness := newCryptoInvoiceHarness(t, t.TempDir())
	expiresAt := harness.startBtcInvoice()
	harness.advance(cryptoInvoiceTestQuoteTtl + time.Hour)
	connect.AssertEqual(t, harness.vc.GetState().AwaitingConfirmation, true)
	harness.api.statusResult = cryptoInvoiceTestBtcStatus(CryptoPaymentStatusConfirming, expiresAt)
	harness.advance(5 * time.Second)
	state := harness.vc.GetState()
	connect.AssertEqual(t, state.Status, CryptoPaymentStatusConfirming)
	connect.AssertEqual(t, state.AwaitingConfirmation, false)
	harness.api.statusResult = cryptoInvoiceTestBtcStatus(CryptoPaymentStatusPaid, expiresAt)
	harness.advance(5 * time.Second)
	connect.AssertEqual(t, harness.vc.GetState().Phase, CryptoInvoicePhasePaid)
}

// Pay another way in the grace only puts the invoice away, as once money
// arrived: a payment may be on its way unseen, and the next Resume shows it
// again. Past the grace, with nothing received, it is dropped as before.
func TestCryptoInvoiceBitcoinDismissInTheGracePutsItAway(t *testing.T) {
	harness := newCryptoInvoiceHarness(t, t.TempDir())
	harness.startBtcInvoice()
	harness.advance(cryptoInvoiceTestQuoteTtl + time.Minute)
	connect.AssertEqual(t, harness.vc.GetState().AwaitingConfirmation, true)
	harness.vc.Dismiss()
	connect.AssertEqual(t, harness.vc.GetState().Phase, CryptoInvoicePhaseNone)
	saved := harness.saved()
	if saved == nil {
		t.Fatal("an invoice whose payment may still confirm was dropped")
	}
	connect.AssertEqual(t, saved.ConfirmationGraceSeconds, cryptoInvoiceTestBtcGraceInSec)

	// after a relaunch it comes back knowing its grace, before its first poll
	vc := harness.newController()
	harness.vc = vc
	connect.AssertEqual(t, vc.Resume(), true)
	state := vc.GetState()
	connect.AssertEqual(t, state.Phase, CryptoInvoicePhaseOpen)
	connect.AssertEqual(t, state.ConfirmationGraceSeconds, cryptoInvoiceTestBtcGraceInSec)
	// not polled yet: no status, so nothing to wait for yet
	connect.AssertEqual(t, state.Status, "")
	connect.AssertEqual(t, state.AwaitingConfirmation, false)
	vc.Start()
	vc.step()
	connect.AssertEqual(t, vc.GetState().AwaitingConfirmation, true)

	// past the grace, expired with nothing received: dropped
	harness.api.statusResult = cryptoInvoiceTestBtcStatus(CryptoPaymentStatusExpired, harness.clock.now)
	harness.advance(cryptoInvoiceTestBtcGrace)
	connect.AssertEqual(t, vc.GetState().Status, CryptoPaymentStatusExpired)
	vc.Dismiss()
	if harness.saved() != nil {
		t.Fatal("an expired unpaid invoice stayed saved")
	}
}

// A coin without a grace never awaits: Monero's quote ends at its expiry
// whatever the server's next poll says, and Refresh quote works at once.
func TestCryptoInvoiceCoinsWithoutAGraceNeverAwait(t *testing.T) {
	harness := newCryptoInvoiceHarness(t, t.TempDir())
	harness.startOpenInvoice()
	harness.advance(cryptoInvoiceTestQuoteTtl + time.Minute)
	state := harness.vc.GetState()
	connect.AssertEqual(t, state.SecondsLeft, 0)
	connect.AssertEqual(t, state.Status, CryptoPaymentStatusPending)
	connect.AssertEqual(t, state.ConfirmationGraceSeconds, 0)
	connect.AssertEqual(t, state.AwaitingConfirmation, false)
	harness.api.holdRequote = true
	harness.vc.Requote()
	connect.AssertEqual(t, len(harness.api.requoteCalls), 1)
}
