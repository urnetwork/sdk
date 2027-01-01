//go:build !ios_extension && !js

package sdk

// The convert screen on a fake chain and store, with the test's clock: a test takes the
// steps its goroutine would, so nothing here waits.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testingConvertPhrase  = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	testingConvertAddress = "5Convert"
)

// A chain that holds what the test says. A sale is 0.004 TAO for one SN25α.
type testingConvertChain struct {
	stateLock sync.Mutex

	stakeRao int64
	sweeps   int64
	down     bool
	refuse   string

	estimates   []int64
	onEstimate  func(ctx context.Context)
	submits     []*BittensorConvertEstimateResult
	submitErr   string
	submitSent  bool
	onSubmit    func()
	onSend      func()
	waits       []string
	waitTimeout time.Duration
	receipt     *BittensorConvertReceipt
}

func newTestingConvertChain() *testingConvertChain {
	return &testingConvertChain{
		stakeRao:   10_000_000_000,
		submitSent: true,
		receipt:    &BittensorConvertReceipt{Error: &SnError{Code: "rpc_unavailable"}},
	}
}

func (self *testingConvertChain) Estimate(ctx context.Context, coldkeySs58 string, amountRao int64) *BittensorConvertEstimateResult {
	self.estimates = append(self.estimates, amountRao)
	if self.onEstimate != nil {
		self.onEstimate(ctx)
	}
	if self.down || ctx.Err() != nil {
		return &BittensorConvertEstimateResult{ColdkeySs58: coldkeySs58, AmountRao: amountRao, Error: &SnError{Code: "rpc_unavailable"}}
	}
	result := &BittensorConvertEstimateResult{
		ColdkeySs58: coldkeySs58, HotkeySs58: "5Escrow", Netuid: 25,
		StakeRao: self.stakeRao, FreeTaoRao: 1_000_000, PriceRao: 4_000_000,
		FeeInAlpha: true, FeeAlphaRao: 5_000_000, FeeTaoRao: 20_000,
		AmountRao: amountRao,
	}
	result.MinAmountRao, result.MaxAmountRao = 500_000_000, self.stakeRao-5_000_000
	code := self.refuse
	switch {
	case self.stakeRao == 0:
		result.MinAmountRao, result.MaxAmountRao = 0, 0
		code = BittensorConvertErrorNothingToConvert
	case code != "" || amountRao == 0:
	case amountRao < result.MinAmountRao:
		code = BittensorConvertErrorAmountTooLow
	case result.MaxAmountRao < amountRao:
		code = BittensorConvertErrorAmountTooHigh
	}
	if code != "" {
		result.Error = &SnError{Code: code}
		return result
	}
	if 0 < amountRao {
		result.CanConvert = true
		result.RemainderSweptAlphaRao = self.sweeps
		result.ExpectedTaoRao = (amountRao + self.sweeps) / 250
		result.ExpectedNetTaoRao = result.ExpectedTaoRao
		result.MinTaoRao = amountRao / 250 * 99 / 100
		result.LimitPriceRao = 3_960_000
	}
	return result
}

func (self *testingConvertChain) Submit(ctx context.Context, mnemonic string, estimate *BittensorConvertEstimateResult, beforeSend func(submission *BittensorConvertSubmission) bool) *BittensorConvertSubmission {
	if self.onSubmit != nil {
		self.onSubmit()
	}
	if mnemonic != testingConvertPhrase || ctx.Err() != nil {
		return &BittensorConvertSubmission{Error: &SnError{Code: BittensorConvertErrorKeyMismatch}}
	}
	if self.submitErr != "" && !self.submitSent {
		return &BittensorConvertSubmission{Error: &SnError{Code: self.submitErr}}
	}
	submission := &BittensorConvertSubmission{TxHash: "0xabc", ColdkeySs58: estimate.ColdkeySs58, FirstBlock: 100, LastBlock: 164}
	if !beforeSend(submission) {
		return &BittensorConvertSubmission{Error: &SnError{Code: BittensorConvertErrorNotKept}}
	}
	self.submits = append(self.submits, estimate)
	if self.onSend != nil {
		self.onSend()
	}
	if self.submitErr != "" {
		submission.Error = &SnError{Code: self.submitErr}
	}
	return submission
}

func (self *testingConvertChain) Wait(ctx context.Context, submission *BittensorConvertSubmission) *BittensorConvertReceipt {
	self.waits = append(self.waits, submission.TxHash)
	if deadline, ok := ctx.Deadline(); ok {
		self.waitTimeout = time.Until(deadline)
	}
	return self.receipt
}

type testingConvertView struct {
	t       *testing.T
	chain   *testingConvertChain
	store   *testingLocalKeyStore
	vc      *BittensorConvertViewController
	clock   time.Time
	network string
}

// The app with a key on the device and its form open.
func newTestingConvertView(t *testing.T) *testingConvertView {
	t.Helper()
	self := &testingConvertView{
		t:       t,
		chain:   newTestingConvertChain(),
		store:   newTestingLocalKeyStore(&testingLocalKeyLog{}),
		clock:   time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
		network: testingConvertNetwork(t),
	}
	self.store.items[self.network] = testingLocalKeyItem{mnemonic: testingConvertPhrase, address: testingConvertAddress}
	self.vc = self.open()
	return self
}

// The turns to send are the process's, so each test has a network of its own.
func testingConvertNetwork(t *testing.T) string {
	t.Helper()
	return connect.NewId().String()
}

func (self *testingConvertView) open() *BittensorConvertViewController {
	vc := newBittensorConvertViewController(self.chain, func() (connect.Id, bool) {
		id, err := connect.ParseId(self.network)
		return id, err == nil
	}, self.store, defaultBittensorConvertViewSettings())
	vc.now = func() time.Time { return self.clock }
	self.t.Cleanup(vc.Close)
	return vc
}

func (self *testingConvertView) note(networkId string) string {
	return self.store.ReadNote(networkId, bittensorLocalKeyNotePendingConvert)
}

// Takes the steps that are due now.
func (self *testingConvertView) settle(vc *BittensorConvertViewController) time.Time {
	self.t.Helper()
	for range 20 {
		if next := vc.step(); next.IsZero() || self.clock.Before(next) {
			return next
		}
	}
	self.t.Fatal("it never rests")
	return time.Time{}
}

func (self *testingConvertView) run(span time.Duration) {
	self.t.Helper()
	end := self.clock.Add(span)
	for range 5_000 {
		next := self.settle(self.vc)
		if next.IsZero() || end.Before(next) {
			self.clock = end
			return
		}
		self.clock = next
	}
	self.t.Fatal("it never rests")
}

func (self *testingConvertView) expect(name string, screen string) *BittensorConvertSnapshot {
	self.t.Helper()
	snapshot := self.vc.GetSnapshot()
	if snapshot.Screen != screen {
		self.t.Fatalf("%s: the screen is %s (%s), want %s", name, snapshot.Screen, snapshot.ErrorCode, screen)
	}
	return snapshot
}

// The form with an amount that can be confirmed.
func (self *testingConvertView) estimated(amount string) {
	self.t.Helper()
	self.settle(self.vc)
	self.vc.SetAmount(amount)
	self.run(time.Second)
	if snapshot := self.expect("estimated", BittensorConvertScreenForm); !snapshot.ActionEnabled || !snapshot.HasEstimate {
		self.t.Fatalf("%+v", snapshot)
	}
}

// The whole conversion: the balance, an amount, what lands, one confirm, sent, waiting
// and done.
func TestBittensorConvertView(t *testing.T) {
	view := newTestingConvertView(t)
	loading := view.expect("before anything was read", BittensorConvertScreenLoading)
	if loading.ActionEnabled || loading.CanEdit || loading.BalanceText != "" || loading.TitleId == "" {
		t.Fatalf("%+v", loading)
	}
	view.settle(view.vc)
	form := view.expect("read", BittensorConvertScreenForm)
	if !form.CanEdit || !form.CanUseMax || form.ActionEnabled || form.BalanceText != "10.0000 SN25α" || form.MaxText != "9.9950 SN25α" ||
		form.PriceText == "" || form.FeeText != "0.0050 SN25α" || form.FeeNoteId != "bittensor_convert_fee_in_alpha" || form.ErrorId != "" ||
		form.FundsDisclaimer != bittensorConvertFundsDisclaimer {
		t.Fatalf("%+v", form)
	}

	view.vc.SetAmount("2.5")
	if typed := view.vc.GetSnapshot(); !typed.Estimating || typed.HasEstimate || typed.AmountText != "2.5" || typed.AmountGeneration != form.AmountGeneration {
		t.Fatalf("%+v", typed)
	}
	view.run(time.Second)
	estimated := view.expect("estimated", BittensorConvertScreenForm)
	if estimated.Estimating || !estimated.HasEstimate || !estimated.ActionEnabled || estimated.Action != BittensorConvertActionConfirm ||
		estimated.ReceiveText != FormatTao(10_000_000) || estimated.MinimumText != FormatTao(9_900_000) || estimated.RemainderNoteId != "" {
		t.Fatalf("%+v", estimated)
	}

	view.vc.Confirm()
	if sending := view.expect("confirmed", BittensorConvertScreenSending); !sending.Busy || sending.Action != "" || sending.CanEdit {
		t.Fatalf("%+v", sending)
	}
	view.vc.Confirm()
	view.vc.SetAmount("9")
	view.vc.UseMax()
	view.vc.step()
	waiting := view.expect("sent", BittensorConvertScreenWaiting)
	if waiting.TransactionHash != "0xabc" || waiting.Action != "" || view.note(view.network) == "" {
		t.Fatalf("%+v, note %q", waiting, view.note(view.network))
	}
	view.run(3 * time.Minute)
	view.expect("not final yet", BittensorConvertScreenWaiting)

	view.chain.receipt = &BittensorConvertReceipt{TxHash: "0xabc", BlockNumber: 120, AlphaSoldRao: 2_500_000_000, FeeAlphaRao: 5_000_000, FeeTaoRao: 20_000, TaoReceivedRao: 9_980_000}
	view.run(time.Minute)
	done := view.expect("final", BittensorConvertScreenDone)
	if done.SoldText != "2.5050 SN25α" || done.ReceivedText != FormatTao(9_980_000) || done.Action != BittensorConvertActionDone || done.ErrorId != "" || view.note(view.network) != "" {
		t.Fatalf("%+v, note %q", done, view.note(view.network))
	}
	if len(view.chain.submits) != 1 || view.chain.submits[0].AmountRao != 2_500_000_000 {
		t.Fatalf("%d sent", len(view.chain.submits))
	}

	// and once more, from an empty form
	view.vc.StartOver()
	view.settle(view.vc)
	again := view.expect("again", BittensorConvertScreenForm)
	if again.AmountText != "" || again.AmountGeneration == done.AmountGeneration || again.ActionEnabled || again.TransactionHash != "" || again.SoldText != "" {
		t.Fatalf("%+v", again)
	}
}

// Nothing is sent but by a confirm of the numbers on the form.
func TestBittensorConvertViewNeverSendsWithoutAConfirm(t *testing.T) {
	view := newTestingConvertView(t)
	view.vc.Confirm()
	view.settle(view.vc)
	view.vc.Confirm()
	view.vc.SetAmount("2.5")
	// the estimate isn't there yet
	view.vc.Confirm()
	view.run(time.Hour)
	view.vc.CheckNow()
	view.run(time.Hour)
	view.vc.SetAmount("")
	view.vc.Confirm()
	view.vc.SetAmount("nothing")
	view.vc.Confirm()
	view.run(time.Hour)
	view.expect("hours later", BittensorConvertScreenForm)
	if len(view.chain.submits) != 0 || view.store.log.has("store.phrase") {
		t.Fatalf("%d sent, %v", len(view.chain.submits), view.store.log.all())
	}
}

// Two confirms at once, in one controller and in two, send once.
func TestBittensorConvertViewConfirmsOnce(t *testing.T) {
	view := newTestingConvertView(t)
	other := view.open()
	view.estimated("2.5")
	view.settle(other)
	other.SetAmount("2.5")
	view.clock = view.clock.Add(time.Second)
	view.settle(other)

	// from several threads
	var group sync.WaitGroup
	for range 8 {
		group.Go(view.vc.Confirm)
	}
	group.Wait()
	other.Confirm()

	// the other screen's turn comes while this one signs
	view.chain.onSubmit = func() {
		view.chain.onSubmit = nil
		if end, running := bittensorConvertBegin(view.network); end != nil || running == nil {
			t.Error("two conversions are signed at once")
		}
	}
	view.vc.step()
	if len(view.chain.submits) != 1 {
		t.Fatalf("%d sent", len(view.chain.submits))
	}
	// and it finds what this one sent
	for range 3 {
		other.step()
	}
	if snapshot := other.GetSnapshot(); snapshot.Screen != BittensorConvertScreenWaiting || snapshot.TransactionHash != "0xabc" || len(view.chain.submits) != 1 {
		t.Fatalf("%+v, %d sent", snapshot, len(view.chain.submits))
	}
}

// What was sent is written down before it's sent, and nothing is sent that couldn't be.
func TestBittensorConvertViewKeepsItBeforeSending(t *testing.T) {
	view := newTestingConvertView(t)
	view.estimated("2.5")
	view.chain.onSend = func() {
		note := view.note(view.network)
		if !strings.Contains(note, "0xabc") || !strings.Contains(note, testingConvertAddress) || strings.Contains(note, "abandon") {
			t.Errorf("sent with the note %q", note)
		}
	}
	view.vc.Confirm()
	view.vc.step()
	if len(view.chain.submits) != 1 {
		t.Fatalf("%d sent", len(view.chain.submits))
	}

	forgetful := newTestingConvertView(t)
	store := &testingForgetfulStore{testingLocalKeyStore: forgetful.store}
	forgetful.vc.store = store
	forgetful.estimated("2.5")
	forgetful.vc.Confirm()
	forgetful.vc.step()
	failed := forgetful.expect("the note wasn't kept", BittensorConvertScreenFailed)
	if failed.BodyId != "bittensor_key_failure_keychain" || failed.Action != BittensorConvertActionStartOver || len(forgetful.chain.submits) != 0 || forgetful.note(forgetful.network) != "" {
		t.Fatalf("%+v, %d sent", failed, len(forgetful.chain.submits))
	}
}

// Writes no conversion, and says nothing about it.
type testingForgetfulStore struct {
	*testingLocalKeyStore
}

func (self *testingForgetfulStore) WriteNote(networkId string, name string, value string) {
	if value == "" {
		self.testingLocalKeyStore.WriteNote(networkId, name, value)
	}
}

// The app was closed after it was sent: the next one finds it, waits, and sends nothing
// before that has a result.
func TestBittensorConvertViewResumes(t *testing.T) {
	for _, row := range []struct {
		name    string
		receipt *BittensorConvertReceipt
		screen  string
		errorId string
		after   time.Duration
	}{
		{"it landed", &BittensorConvertReceipt{BlockNumber: 120, AlphaSoldRao: 1, TaoReceivedRao: 1}, BittensorConvertScreenDone, "", 0},
		{"the chain refused the sale and kept the fee", &BittensorConvertReceipt{BlockNumber: 120, Error: &SnError{Code: BittensorConvertErrorPriceMoved}}, BittensorConvertScreenFailed, "bittensor_convert_error_failed", 0},
		{"it can't land any more", &BittensorConvertReceipt{Error: &SnError{Code: BittensorConvertErrorExpired}}, BittensorConvertScreenFailed, "bittensor_convert_error_expired", 0},
		{"it landed, and what it did can't be read", &BittensorConvertReceipt{Error: &SnError{Code: BittensorConvertErrorOutcomeUnknown}}, BittensorConvertScreenUnknown, "", 0},
		{"the chain can't be reached", &BittensorConvertReceipt{Error: &SnError{Code: "rpc_unavailable"}}, BittensorConvertScreenWaiting, "", 0},
		{"the chain forgot it", &BittensorConvertReceipt{Error: &SnError{Code: "rpc_unavailable"}}, BittensorConvertScreenUnknown, "", 2 * time.Hour},
	} {
		view := newTestingConvertView(t)
		view.chain.receipt = &BittensorConvertReceipt{Error: &SnError{Code: "rpc_unavailable"}}
		view.estimated("2.5")
		view.vc.Confirm()
		view.vc.step()
		view.vc.Close()
		view.clock = view.clock.Add(row.after)
		view.chain.receipt = row.receipt
		view.vc = view.open()
		view.settle(view.vc)
		snapshot := view.expect(row.name, row.screen)
		if snapshot.ErrorId != row.errorId || snapshot.TransactionHash != "0xabc" || len(view.chain.submits) != 1 {
			t.Fatalf("%s: %+v, %d sent", row.name, snapshot, len(view.chain.submits))
		}
		if row.errorId != "" && snapshot.BodyId != row.errorId {
			t.Fatalf("%s: the body is %q", row.name, snapshot.BodyId)
		}
		if kept := view.note(view.network) != ""; kept != (row.screen == BittensorConvertScreenWaiting) {
			t.Fatalf("%s: the note is kept: %v", row.name, kept)
		}
		if row.after != 0 && defaultBittensorConvertViewSettings().OldWaitTimeout < view.chain.waitTimeout {
			t.Fatalf("%s: it waited %v", row.name, view.chain.waitTimeout)
		}
	}

	// an old one with the chain down isn't given up
	view := newTestingConvertView(t)
	view.chain.receipt = &BittensorConvertReceipt{Error: &SnError{Code: "rpc_unavailable"}}
	view.estimated("2.5")
	view.vc.Confirm()
	view.vc.step()
	view.chain.down = true
	view.run(3 * time.Hour)
	view.expect("offline for hours", BittensorConvertScreenWaiting)
	if view.note(view.network) == "" {
		t.Fatal("the note is gone")
	}
}

// A key that isn't on this device any more, with a conversion that was sent: it's still
// waited for. And a note that can't be read is said, once.
func TestBittensorConvertViewNoteWithoutAKey(t *testing.T) {
	view := newTestingConvertView(t)
	view.estimated("2.5")
	view.vc.Confirm()
	view.vc.step()
	delete(view.store.items, view.network)
	view.chain.receipt = &BittensorConvertReceipt{BlockNumber: 120, AlphaSoldRao: 1, TaoReceivedRao: 1}
	view.vc = view.open()
	view.settle(view.vc)
	view.expect("the key is gone", BittensorConvertScreenDone)
	view.vc.StartOver()
	view.settle(view.vc)
	if none := view.expect("nothing to convert with", BittensorConvertScreenNoKey); none.Action != "" || none.FundsDisclaimer != BittensorFundsDisclaimerFundsOnly {
		t.Fatalf("%+v", none)
	}

	for _, text := range []string{"not json", "{}", `{"tx_hash":""}`} {
		garbled := newTestingConvertView(t)
		garbled.store.WriteNote(garbled.network, bittensorLocalKeyNotePendingConvert, text)
		garbled.settle(garbled.vc)
		if unknown := garbled.expect(text, BittensorConvertScreenUnknown); unknown.Action != BittensorConvertActionStartOver || garbled.note(garbled.network) != "" {
			t.Fatalf("%s: %+v, note %q", text, unknown, garbled.note(garbled.network))
		}
		garbled.vc.StartOver()
		garbled.settle(garbled.vc)
		garbled.expect(text, BittensorConvertScreenForm)
	}
}

// A store that can't say whether something was sent offers no form, and one that has no
// key says so.
func TestBittensorConvertViewStoreCannotSay(t *testing.T) {
	view := newTestingConvertView(t)
	view.store.WriteNote(view.network, bittensorLocalKeyNotePendingConvert, BittensorLocalKeyStoreUnavailable)
	view.settle(view.vc)
	closed := view.expect("the note can't be read", BittensorConvertScreenUnavailable)
	if closed.BodyId != "bittensor_key_failure_keychain" || closed.Action != BittensorConvertActionRetry || len(view.chain.estimates) != 0 {
		t.Fatalf("%+v", closed)
	}
	view.store.WriteNote(view.network, bittensorLocalKeyNotePendingConvert, "")
	view.store.unavailable = true
	view.vc.CheckNow()
	view.settle(view.vc)
	view.expect("the key can't be read", BittensorConvertScreenUnavailable)
	view.store.unavailable = false
	view.run(time.Minute)
	view.expect("unlocked", BittensorConvertScreenForm)

	// locked between the form and the confirm
	view.estimated("2.5")
	view.vc.Confirm()
	view.store.unavailable = true
	view.vc.step()
	if failed := view.expect("locked", BittensorConvertScreenFailed); failed.BodyId != "bittensor_key_failure_keychain" || len(view.chain.submits) != 0 {
		t.Fatalf("%+v", failed)
	}

	absent := newTestingConvertView(t)
	absent.store.absent = true
	absent.store.WriteNote(absent.network, bittensorLocalKeyNotePendingConvert, BittensorLocalKeyStoreAbsent)
	absent.settle(absent.vc)
	absent.expect("no secret store", BittensorConvertScreenNoKey)

	// a nil store is one that can't answer
	none := newBittensorConvertViewController(view.chain, func() (connect.Id, bool) { return connect.NewId(), true }, nil, defaultBittensorConvertViewSettings())
	defer none.Close()
	none.step()
	if snapshot := none.GetSnapshot(); snapshot.Screen == BittensorConvertScreenForm {
		t.Fatalf("%+v", snapshot)
	}
}

// The field keeps the text as typed, and what's wrong with it is under it.
func TestBittensorConvertViewAmounts(t *testing.T) {
	view := newTestingConvertView(t)
	view.settle(view.vc)
	generation := view.vc.GetSnapshot().AmountGeneration
	for _, row := range []struct {
		text      string
		errorId   string
		errorText string
		enabled   bool
	}{
		{"", "", "", false},
		{"0", "", "", false},
		{"0.", "", "", false},
		{"abc", "bittensor_convert_error_amount", "", false},
		{"1,2.3", "bittensor_convert_error_amount", "", false},
		{"0.1", "bittensor_convert_error_amount_low", "0.5000 SN25α", false},
		{"11", "bittensor_convert_error_amount_high", "9.9950 SN25α", false},
		{" 2,50 ", "", "", true},
		{"2.5", "", "", true},
	} {
		view.vc.SetAmount(row.text)
		view.run(time.Second)
		snapshot := view.expect(row.text, BittensorConvertScreenForm)
		if snapshot.AmountText != row.text || snapshot.AmountGeneration != generation || snapshot.ErrorId != row.errorId || snapshot.ErrorText != row.errorText || snapshot.ActionEnabled != row.enabled || snapshot.Estimating {
			t.Fatalf("%q: %+v", row.text, snapshot)
		}
	}

	// the same text again asks nothing
	estimates := len(view.chain.estimates)
	view.vc.SetAmount("2.5")
	view.settle(view.vc)
	if !view.vc.GetSnapshot().ActionEnabled || len(view.chain.estimates) != estimates {
		t.Fatal("the same text started over")
	}

	// each letter typed isn't estimated, only what stands
	for _, text := range []string{"3", "3.", "3.1", "3.14"} {
		view.vc.SetAmount(text)
		view.clock = view.clock.Add(100 * time.Millisecond)
		view.settle(view.vc)
	}
	view.run(time.Second)
	if asked := view.chain.estimates[estimates:]; len(asked) != 1 || asked[0] != 3_140_000_000 {
		t.Fatalf("estimated %v", asked)
	}

	// a key that holds nothing says that, whatever is typed
	empty := newTestingConvertView(t)
	empty.chain.stakeRao = 0
	empty.settle(empty.vc)
	for _, text := range []string{"", "2", "abc"} {
		empty.vc.SetAmount(text)
		if snapshot := empty.vc.GetSnapshot(); snapshot.ErrorId != "bittensor_convert_error_nothing" || snapshot.CanUseMax || snapshot.Estimating || snapshot.ActionEnabled {
			t.Fatalf("%q: %+v", text, snapshot)
		}
		empty.run(time.Second)
		if snapshot := empty.vc.GetSnapshot(); snapshot.ErrorId != "bittensor_convert_error_nothing" || snapshot.Estimating || snapshot.ActionEnabled {
			t.Fatalf("%q, estimated: %+v", text, snapshot)
		}
	}
}

// Max is all there is, exactly, and stays that when it gets less.
func TestBittensorConvertViewMax(t *testing.T) {
	view := newTestingConvertView(t)
	view.settle(view.vc)
	view.chain.stakeRao = 10_000_000_001
	view.vc.CheckNow()
	view.run(time.Minute)
	before := view.vc.GetSnapshot().AmountGeneration
	view.vc.UseMax()
	view.settle(view.vc)
	most := view.vc.GetSnapshot()
	if most.AmountText != "9.995000001" || most.AmountGeneration == before || !most.ActionEnabled {
		t.Fatalf("%+v", most)
	}
	if asked := view.chain.estimates[len(view.chain.estimates)-1]; asked != 9_995_000_001 {
		t.Fatalf("estimated %d", asked)
	}
	view.chain.stakeRao = 8_000_000_000
	view.run(2 * time.Minute)
	less := view.vc.GetSnapshot()
	if less.AmountText != "7.995" || less.AmountGeneration == most.AmountGeneration || !less.ActionEnabled || less.Estimating || less.ErrorId != "" {
		t.Fatalf("%+v", less)
	}
	// more is nobody's Max, and the field stays
	view.chain.stakeRao = 12_000_000_000
	view.run(2 * time.Minute)
	if same := view.vc.GetSnapshot(); same.AmountText != "7.995" || same.AmountGeneration != less.AmountGeneration || !same.ActionEnabled {
		t.Fatalf("%+v", same)
	}
	// all of it gone
	view.chain.stakeRao = 0
	view.run(2 * time.Minute)
	if gone := view.vc.GetSnapshot(); gone.ErrorId != "bittensor_convert_error_nothing" || gone.ActionEnabled || gone.Estimating {
		t.Fatalf("%+v", gone)
	}
}

// An estimate for an amount that was edited meanwhile never reaches the form.
func TestBittensorConvertViewDropsAnOldEstimate(t *testing.T) {
	view := newTestingConvertView(t)
	view.settle(view.vc)
	view.vc.SetAmount("2.5")
	view.clock = view.clock.Add(time.Second)
	view.chain.onEstimate = func(ctx context.Context) {
		view.chain.onEstimate = nil
		view.vc.SetAmount("7")
		if ctx.Err() == nil {
			t.Error("the old estimate goes on")
		}
	}
	view.vc.step()
	if snapshot := view.vc.GetSnapshot(); snapshot.HasEstimate || !snapshot.Estimating || snapshot.ActionEnabled || snapshot.ErrorId != "" {
		t.Fatalf("%+v", snapshot)
	}
	view.run(time.Second)
	if snapshot := view.vc.GetSnapshot(); snapshot.ReceiveText != FormatTao(28_000_000) || !snapshot.ActionEnabled {
		t.Fatalf("%+v", snapshot)
	}

	// one confirmed while the numbers are read again sends what the form showed
	view.chain.onEstimate = func(context.Context) {
		view.chain.onEstimate = nil
		view.chain.stakeRao = 1_000_000_000
		view.vc.Confirm()
	}
	view.clock = view.clock.Add(2 * time.Minute)
	view.vc.step()
	view.expect("confirmed", BittensorConvertScreenSending)
	view.vc.step()
	if len(view.chain.submits) != 1 || view.chain.submits[0].AmountRao != 7_000_000_000 {
		t.Fatalf("sent %+v", view.chain.submits)
	}
}

// The rest of the stake comes to be sold too, while a finger is on its way to the button:
// the form says so, and the tap doesn't count for it.
func TestBittensorConvertViewConfirmPause(t *testing.T) {
	view := newTestingConvertView(t)
	view.estimated("9")
	view.chain.sweeps = 995_000_000
	view.run(time.Minute)
	swept := view.vc.GetSnapshot()
	if swept.RemainderNoteId != "bittensor_convert_remainder" || swept.RemainderText != "0.9950 SN25α" || !swept.ActionEnabled {
		t.Fatalf("%+v", swept)
	}
	view.clock = view.vc.work.readAt.Add(500 * time.Millisecond)
	view.vc.Confirm()
	view.expect("too soon", BittensorConvertScreenForm)
	view.clock = view.clock.Add(time.Second)
	view.vc.Confirm()
	view.vc.step()
	if len(view.chain.submits) != 1 || view.chain.submits[0].RemainderSweptAlphaRao != 995_000_000 {
		t.Fatalf("sent %+v", view.chain.submits)
	}
}

// The chain can't be read: the numbers stay for a while, and then the form says so.
func TestBittensorConvertViewOffline(t *testing.T) {
	view := newTestingConvertView(t)
	view.chain.down = true
	view.settle(view.vc)
	if down := view.expect("from the start", BittensorConvertScreenUnavailable); down.BodyId != "bittensor_convert_error_chain" || down.Action != BittensorConvertActionRetry {
		t.Fatalf("%+v", down)
	}
	view.chain.down = false
	view.vc.CheckNow()
	view.settle(view.vc)
	view.estimated("2.5")

	view.chain.down = true
	view.run(2 * time.Minute)
	if kept := view.expect("for a moment", BittensorConvertScreenForm); !kept.ActionEnabled || kept.ErrorId != "" {
		t.Fatalf("%+v", kept)
	}
	view.run(6 * time.Minute)
	if gone := view.expect("for long", BittensorConvertScreenForm); gone.ActionEnabled || gone.ErrorId != "bittensor_convert_error_chain" || gone.AmountText != "2.5" {
		t.Fatalf("%+v", gone)
	}
	view.chain.down = false
	view.run(time.Minute)
	if back := view.expect("back", BittensorConvertScreenForm); !back.ActionEnabled || back.ErrorId != "" {
		t.Fatalf("%+v", back)
	}

	// coming to the front again and again is one read in fifteen seconds
	estimates := len(view.chain.estimates)
	for range 10 {
		view.vc.CheckNow()
		view.clock = view.clock.Add(time.Second)
		view.settle(view.vc)
	}
	if asked := len(view.chain.estimates) - estimates; 1 < asked {
		t.Fatalf("read %d times", asked)
	}
}

// What the chain refuses before anything is sent: numbers that changed keep the form, and
// say why, until the amount is edited. Everything else ends it.
func TestBittensorConvertViewRefused(t *testing.T) {
	for _, row := range []struct {
		code    string
		screen  string
		errorId string
	}{
		{BittensorConvertErrorPriceMoved, BittensorConvertScreenForm, "bittensor_convert_error_price"},
		{BittensorConvertErrorPriceImpact, BittensorConvertScreenForm, "bittensor_convert_error_impact"},
		{BittensorConvertErrorPending, BittensorConvertScreenFailed, "bittensor_convert_error_pending"},
		{BittensorConvertErrorRefused, BittensorConvertScreenFailed, "bittensor_convert_error_refused"},
		{BittensorConvertErrorRuntimeChanged, BittensorConvertScreenFailed, "bittensor_convert_error_update"},
		{BittensorConvertErrorKeyMismatch, BittensorConvertScreenFailed, "bittensor_key_failure_keychain"},
		{"rpc_unavailable", BittensorConvertScreenFailed, "bittensor_convert_error_chain"},
	} {
		view := newTestingConvertView(t)
		view.estimated("2.5")
		view.chain.submitErr, view.chain.submitSent = row.code, false
		view.vc.Confirm()
		view.vc.step()
		view.settle(view.vc)
		snapshot := view.expect(row.code, row.screen)
		if snapshot.ErrorId != row.errorId || len(view.chain.submits) != 0 || view.note(view.network) != "" {
			t.Fatalf("%s: %+v", row.code, snapshot)
		}
		if row.screen == BittensorConvertScreenFailed {
			if snapshot.BodyId != row.errorId || snapshot.Action != BittensorConvertActionStartOver {
				t.Fatalf("%s: %+v", row.code, snapshot)
			}
			continue
		}
		// it can be confirmed again, with the new numbers
		if !snapshot.ActionEnabled || snapshot.AmountText != "2.5" {
			t.Fatalf("%s: %+v", row.code, snapshot)
		}
		view.vc.SetAmount("3")
		view.run(time.Second)
		if edited := view.vc.GetSnapshot(); edited.ErrorId != "" || !edited.ActionEnabled {
			t.Fatalf("%s, edited: %+v", row.code, edited)
		}
	}

	// refused by one that may have passed it on: only waiting tells
	view := newTestingConvertView(t)
	view.estimated("2.5")
	view.chain.submitErr = BittensorConvertErrorPending
	view.vc.Confirm()
	view.vc.step()
	view.expect("may have been sent", BittensorConvertScreenWaiting)
	if view.note(view.network) == "" {
		t.Fatal("no note")
	}
}

// Signing out, or another network signing in, at any point before it's sent: nothing is
// sent, and the other network's key and notes stay untouched.
func TestBittensorConvertViewStopsWithItsSession(t *testing.T) {
	for name, network := range map[string]string{"another network": connect.NewId().String(), "signed out": "signed out"} {
		view := newTestingConvertView(t)
		first := view.network
		view.store.items[network] = testingLocalKeyItem{mnemonic: testingConvertPhrase, address: "5Other"}
		view.estimated("2.5")
		view.network = network
		view.vc.Confirm()
		view.vc.step()
		view.expect(name, BittensorConvertScreenNoKey)

		// between the signature and the send
		view.network = first
		view.vc.CheckNow()
		view.vc = view.open()
		view.estimated("2.5")
		view.chain.onSubmit = func() { view.network = network }
		view.vc.Confirm()
		view.vc.step()
		if view.vc.GetSnapshot().Screen == BittensorConvertScreenWaiting || len(view.chain.submits) != 0 || view.note(first) != "" || view.note(network) != "" {
			t.Fatalf("%s: %+v, %d sent", name, view.vc.GetSnapshot(), len(view.chain.submits))
		}
		view.chain.onSubmit = nil

		// while the form stands
		view.network = first
		view.vc = view.open()
		view.settle(view.vc)
		estimates := len(view.chain.estimates)
		view.network = network
		view.run(time.Hour)
		view.expect(name, BittensorConvertScreenNoKey)
		if len(view.chain.estimates) != estimates {
			t.Fatalf("%s: it reads on", name)
		}
	}
}

// Closing the screen right after the confirm doesn't take it back, and the next screen
// finds it.
func TestBittensorConvertViewClosedAfterConfirm(t *testing.T) {
	view := newTestingConvertView(t)
	view.estimated("2.5")
	sent := make(chan struct{})
	view.chain.onSend = func() { close(sent) }
	view.vc.Confirm()
	view.vc.Close()
	view.vc.run()
	select {
	case <-sent:
	case <-time.After(30 * time.Second):
		t.Fatal("a confirmed conversion was dropped")
	}
	// the turn ends once it's written down and sent
	if running := bittensorConvertRunning(view.network); running != nil {
		<-running
	}
	next := view.open()
	next.step()
	if snapshot := next.GetSnapshot(); snapshot.Screen != BittensorConvertScreenWaiting || snapshot.TransactionHash != "0xabc" {
		t.Fatalf("%+v", snapshot)
	}
	// and a closed one takes no confirm
	view.vc.Confirm()
	if view.vc.takeConfirmed() != nil {
		t.Fatal("a closed screen confirmed")
	}
}

// No phrase in what the app sees, keeps or logs.
func TestBittensorConvertViewShowsNoSecret(t *testing.T) {
	view := newTestingConvertView(t)
	view.estimated("2.5")
	view.vc.Confirm()
	view.vc.step()
	snapshot, err := json.Marshal(view.vc.GetSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{view.note(view.network), string(snapshot)} {
		if text == "" || strings.Contains(text, "abandon") {
			t.Fatalf("%q", text)
		}
	}
}

type testingConvertListener func(snapshot *BittensorConvertSnapshot)

func (self testingConvertListener) BittensorConvertChanged(snapshot *BittensorConvertSnapshot) {
	self(snapshot)
}

// The listener hears the states in order.
func TestBittensorConvertViewListener(t *testing.T) {
	view := newTestingConvertView(t)
	view.vc.now = time.Now
	form := make(chan int64, 1)
	last := int64(0)
	sub := view.vc.AddListener(testingConvertListener(func(snapshot *BittensorConvertSnapshot) {
		if snapshot.Version <= last {
			t.Errorf("version %d after %d", snapshot.Version, last)
		}
		last = snapshot.Version
		if snapshot.Screen == BittensorConvertScreenForm && len(form) == 0 {
			form <- snapshot.Version
		}
	}))
	defer sub.Close()
	view.vc.run()
	select {
	case <-form:
	case <-time.After(30 * time.Second):
		t.Fatal("it heard nothing")
	}
}

// Every screen has its texts, and every error an id.
func TestBittensorConvertEveryScreen(t *testing.T) {
	for _, screen := range []string{
		BittensorConvertScreenLoading, BittensorConvertScreenForm, BittensorConvertScreenNoKey, BittensorConvertScreenUnavailable,
		BittensorConvertScreenSending, BittensorConvertScreenWaiting, BittensorConvertScreenDone, BittensorConvertScreenFailed, BittensorConvertScreenUnknown,
	} {
		snapshot := bittensorConvertSnapshotOf(&bittensorConvertViewState{screen: screen, errorCode: BittensorConvertErrorRefused}, 3)
		if snapshot.TitleId == "" || snapshot.BodyId == "" || snapshot.Version != 3 || (snapshot.Action == "") != (snapshot.ActionLabelId == "") {
			t.Errorf("%s: %+v", screen, snapshot)
		}
	}
	for _, code := range []string{
		BittensorConvertErrorRuntimeChanged, BittensorConvertErrorNothingToConvert, BittensorConvertErrorBalanceTooLow, BittensorConvertErrorAmountTooLow,
		BittensorConvertErrorAmountTooHigh, BittensorConvertErrorPriceImpact, BittensorConvertErrorPriceMoved, BittensorConvertErrorKeyMismatch,
		BittensorConvertErrorPending, BittensorConvertErrorRefused, BittensorConvertErrorExpired, BittensorConvertErrorFailed, BittensorConvertErrorNotKept,
		bittensorConvertErrorNotAnAmount, bittensorConvertErrorStore, BittensorLocalKeyErrorInvalidPhrase,
	} {
		if id := bittensorConvertErrorId(code); id == "" || id == "bittensor_convert_error_chain" {
			t.Errorf("%s reads as %q", code, id)
		}
	}
	if id := bittensorConvertErrorId("anything else"); id != "bittensor_convert_error_chain" {
		t.Errorf("%q", id)
	}
}

// The amounts people type.
func TestBittensorConvertParseAmount(t *testing.T) {
	for text, want := range map[string]int64{
		"":                         0,
		" ":                        0,
		"0":                        0,
		".":                        0,
		"1":                        1_000_000_000,
		"1.":                       1_000_000_000,
		".5":                       500_000_000,
		"0,25":                     250_000_000,
		"007.5":                    7_500_000_000,
		"0.000000001":              1,
		"999999999.999999999":      999_999_999_999_999_999,
		"\u0661\u0662\u066b\u0665": 12_500_000_000,
		"\u06f3.\u06f5":            3_500_000_000,
		"\u00a02.5\n":              2_500_000_000,
	} {
		if rao, ok := bittensorConvertParseAmount(text); !ok || rao != want {
			t.Errorf("%q: %d %v, want %d", text, rao, ok, want)
		}
	}
	for _, text := range []string{"-1", "+1", "1e9", "1.2.3", "1,000.5", "1 000", "1.0000000001", "1000000000", "SN25", "0x10", "\u221e"} {
		if rao, ok := bittensorConvertParseAmount(text); ok {
			t.Errorf("%q reads as %d", text, rao)
		}
	}
	for _, rao := range []int64{1, 10, 999_999_999, 1_000_000_000, 1_500_000_000, 9_995_000_001, 120_000_000_000} {
		if back, ok := bittensorConvertParseAmount(bittensorConvertAmountText(rao)); !ok || back != rao {
			t.Errorf("%d: %q reads as %d", rao, bittensorConvertAmountText(rao), back)
		}
	}
	for rao, want := range map[int64]string{1_000_000_000: "1", 10_000_000_000: "10", 1: "0.000000001", 2_500_000_000: "2.5"} {
		if text := bittensorConvertAmountText(rao); text != want {
			t.Errorf("%d: %q", rao, text)
		}
	}
}

// A paste and the next edit run on the same thread as typing. The number
// of allocations must stay bounded even if none of the zeros count.
func TestBittensorConvertPastedAmount(t *testing.T) {
	paste := strings.Repeat("0", 8192) + "۱"
	edit := paste + "٫٢"
	allocations := testing.AllocsPerRun(3, func() {
		if amount, ok := bittensorConvertParseAmount(paste); !ok || amount != 1_000_000_000 {
			t.Fatal("wrong amount after paste")
		}
		if amount, ok := bittensorConvertParseAmount(edit); !ok || amount != 1_200_000_000 {
			t.Fatal("wrong amount after edit")
		}
	})
	if 2 < allocations {
		t.Fatalf("paste and edit made %.0f allocations", allocations)
	}
}

// A long valid edit with just one significant digit.
func BenchmarkBittensorConvertPastedAmount(b *testing.B) {
	text := strings.Repeat("0", 8191) + "1"
	b.ReportAllocs()
	for b.Loop() {
		if amount, ok := bittensorConvertParseAmount(text); !ok || amount != 1_000_000_000 {
			b.Fatal("wrong amount")
		}
	}
}
