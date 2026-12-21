//go:build !ios_extension

// The tests of sn_gas_turn_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of sn_gas_turn_test.go
// builds there.
package sdk

import (
	"context"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"
)

// claimBoth starts a v1 claim of epoch 7 and a v2 claim on the device, the
// one v1First names first and the other as the first reads its nonce: without
// the turn, before the first's broadcast, and with it, while the first holds
// the turn. It waits for both Dones.
func (self *testGasKeyClaims) claimBoth(t *testing.T, v1First bool) ([]testLedgerClaimEvent, []testLedgerClaimEvent) {
	t.Helper()
	epochs := NewInt64List()
	epochs.Add(7)
	v1 := newRecordingEpochClaimCallback()
	v2 := newRecordingLedgerClaimCallback()
	first := func() { self.device.SnClaim(epochs, v1) }
	second := func() { self.device.SnLedgerClaim(v2) }
	if !v1First {
		first, second = second, first
	}
	self.pool.startAtFirstNonceRead(second)
	first()
	return v1.wait(t), v2.wait(t)
}

// A v1 claim and a v2 claim started together on one device read the gas key's
// nonce together without the turn (the pool answers both 5), and one
// transaction is refused. With it each reads its own, the second claim's after
// the first claim's broadcast, in either order: both land, with the nonces 5
// and 6, and each claim reports as it would alone. A broadcast takes a moment
// to reach the pool, so a turn given back before the node has answered the
// broadcast lets the next claim read the same nonce.
func TestSnClaimAndSnLedgerClaimTakeTurnsAtTheNonce(t *testing.T) {
	for _, order := range testClaimOrders {
		t.Run(order.name, func(t *testing.T) {
			f := newTestGasKeyClaims(t, newTestV2Claim(t))
			f.pool.pairNonceReads(time.Second)
			f.pool.delayBroadcasts(200 * time.Millisecond)
			v1, v2 := f.claimBoth(t, order.v1First)
			landed := f.requireLanded(t, 2)
			v1Tx, v2Tx := landedTo(t, landed, f.v1.vault), landedTo(t, landed, f.v2.chain.vault2)
			if first := landed[0]; (first == v1Tx) != order.v1First {
				t.Fatalf("nonce 5 went to %x, not to the claim that took the turn first", first.tx.to)
			}
			wantV1 := []testLedgerClaimEvent{
				{kind: "sent", index: 7, txHash: v1Tx.hash},
				{kind: "confirmed", index: 7, txHash: v1Tx.hash, amount: testV1Epoch7Rao},
				{kind: "done"},
			}
			wantV2 := []testLedgerClaimEvent{
				{kind: "sent", noId: 1, index: 2, txHash: v2Tx.hash},
				{kind: "confirmed", noId: 1, index: 2, txHash: v2Tx.hash, amount: testV2Cumulative - testV2Paid},
				{kind: "done"},
			}
			if !reflect.DeepEqual(v1, wantV1) || !reflect.DeepEqual(v2, wantV2) {
				t.Fatalf("v1 claim %+v, want %+v; v2 claim %+v, want %+v", v1, wantV1, v2, wantV2)
			}
			if paid := f.v2.chain.paid(1, 2); paid != testV2Cumulative {
				t.Fatalf("vault2 paid %d", paid)
			}
		})
	}
}

// Two v2 claims started together (a second window's Claim): with the turn the
// second sends with the next nonce, its claim is mined after the first's, and
// vault2's NothingToClaim says the first paid the account (already_claimed,
// success for it), where without the turn the node refused it.
func TestTwoSnLedgerClaimsTakeTurnsAtTheNonce(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	f.pool.pairNonceReads(time.Second)
	first, second := newRecordingLedgerClaimCallback(), newRecordingLedgerClaimCallback()
	f.pool.startAtFirstNonceRead(func() { f.device.SnLedgerClaim(second) })
	f.device.SnLedgerClaim(first)
	claims := [][]testLedgerClaimEvent{first.wait(t), second.wait(t)}
	landed := f.requireLanded(t, 2)
	// the claim whose transaction took nonce 5 paid the account
	if 0 < len(claims[1]) && claims[1][0].txHash == landed[0].hash {
		claims[0], claims[1] = claims[1], claims[0]
	}
	wantPaid := []testLedgerClaimEvent{
		{kind: "sent", noId: 1, index: 2, txHash: landed[0].hash},
		{kind: "confirmed", noId: 1, index: 2, txHash: landed[0].hash, amount: testV2Cumulative - testV2Paid},
		{kind: "done"},
	}
	wantAfter := []testLedgerClaimEvent{
		{kind: "sent", noId: 1, index: 2, txHash: landed[1].hash},
		{kind: "failed", noId: 1, index: 2, message: SnErrorCodeAlreadyClaimed + ": NothingToClaim: another claim paid this account first"},
		{kind: "done"},
	}
	if !reflect.DeepEqual(claims[0], wantPaid) || !reflect.DeepEqual(claims[1], wantAfter) {
		t.Fatalf("claims %+v, want %+v and %+v", claims, wantPaid, wantAfter)
	}
	if paid := f.v2.chain.paid(1, 2); paid != testV2Cumulative {
		t.Fatalf("vault2 paid %d", paid)
	}
}

// A v2 claim of two pools in one batch beside a v1 claim, in either order: the
// batch takes the gas key's turn too, and both land with the nonces 5 and 6.
func TestSnLedgerClaimBatchAndSnClaimTakeTurnsAtTheNonce(t *testing.T) {
	for _, order := range testClaimOrders {
		t.Run(order.name, func(t *testing.T) {
			v2Fixture, _ := newTestV2BatchClaim(t)
			f := newTestGasKeyClaims(t, v2Fixture)
			f.pool.pairNonceReads(time.Second)
			f.pool.delayBroadcasts(200 * time.Millisecond)
			v1, v2 := f.claimBoth(t, order.v1First)
			landed := f.requireLanded(t, 2)
			v1Tx, batch := landedTo(t, landed, f.v1.vault), landedTo(t, landed, testBatcherAddress)
			if first := landed[0]; (first == v1Tx) != order.v1First {
				t.Fatalf("nonce 5 went to %x, not to the claim that took the turn first", first.tx.to)
			}
			wantV1 := []testLedgerClaimEvent{
				{kind: "sent", index: 7, txHash: v1Tx.hash},
				{kind: "confirmed", index: 7, txHash: v1Tx.hash, amount: testV1Epoch7Rao},
				{kind: "done"},
			}
			wantV2 := []testLedgerClaimEvent{
				{kind: "sent", noId: 1, index: 2, txHash: batch.hash},
				{kind: "sent", noId: testCtfNoId, index: 1, txHash: batch.hash},
				{kind: "confirmed", noId: 1, index: 2, txHash: batch.hash, amount: testV2Cumulative - testV2Paid},
				{kind: "confirmed", noId: testCtfNoId, index: 1, txHash: batch.hash, amount: testCtfCumulative},
				{kind: "done"},
			}
			if !reflect.DeepEqual(v1, wantV1) || !reflect.DeepEqual(v2, wantV2) {
				t.Fatalf("v1 claim %+v, want %+v; v2 claim %+v, want %+v", v1, wantV1, v2, wantV2)
			}
		})
	}
}

// A v2 claim the gas key can pay for only in part, beside a v1 claim: 0.039 TAO
// pays for the batch of the two largest of alice's three accounts but not of all
// three, so the batch sent is the smaller one, signed again with the nonce read
// again (smallerBatch) within the same turn, and pool 1 alone then needs gas. In
// either order the batch and the v1 claim land with the nonces 5 and 6.
func TestSnLedgerClaimSmallerBatchAndSnClaimTakeTurnsAtTheNonce(t *testing.T) {
	balance := int64(39_000_000_000_000_000)
	for _, order := range testClaimOrders {
		t.Run(order.name, func(t *testing.T) {
			f := newTestGasKeyClaims(t, newTestV2ThreeGasKeyClaim(t, balance))
			f.pool.pairNonceReads(time.Second)
			f.pool.delayBroadcasts(200 * time.Millisecond)
			v1, v2 := f.claimBoth(t, order.v1First)
			landed := f.requireLanded(t, 2)
			v1Tx, batch := landedTo(t, landed, f.v1.vault), landedTo(t, landed, testBatcherAddress)
			if first := landed[0]; (first == v1Tx) != order.v1First {
				t.Fatalf("nonce 5 went to %x, not to the claim that took the turn first", first.tx.to)
			}
			if _, claims, _, err := decodeTestClaimMany(batch.tx.data); err != nil || len(claims) != 2 {
				t.Fatalf("the batch sent claims %d accounts, %v", len(claims), err)
			}
			key, err := f.device.snGasPrivateKey()
			if err != nil {
				t.Fatal(err)
			}
			// the batch used 450,000 gas, and what is left pays for no claim alone
			left := balance - (60_000+2*195_000)*testWeiPerGas
			wantV1 := []testLedgerClaimEvent{
				{kind: "sent", index: 7, txHash: v1Tx.hash},
				{kind: "confirmed", index: 7, txHash: v1Tx.hash, amount: testV1Epoch7Rao},
				{kind: "done"},
			}
			wantV2 := []testLedgerClaimEvent{
				{kind: "sent", noId: 2, index: 0, txHash: batch.hash},
				{kind: "sent", noId: testCtfNoId, index: 1, txHash: batch.hash},
				{kind: "confirmed", noId: 2, index: 0, txHash: batch.hash, amount: testThreeAmounts[2]},
				{kind: "confirmed", noId: testCtfNoId, index: 1, txHash: batch.hash, amount: testThreeAmounts[testCtfNoId]},
				{kind: "failed", noId: 1, index: 2, message: snNeedsGasMessage(big.NewInt(testClaimAloneGas*testWeiPerGas), big.NewInt(left), snGasKeyInfo(key))},
				{kind: "done"},
			}
			if !reflect.DeepEqual(v1, wantV1) || !reflect.DeepEqual(v2, wantV2) {
				t.Fatalf("v1 claim %+v, want %+v; v2 claim %+v, want %+v", v1, wantV1, v2, wantV2)
			}
		})
	}
}

// The span ends before a claim's own next send. A v1 claim of two epochs and a
// v2 claim started together take the nonces 5 and 6, and the pool drops the v2
// claim's transaction, as a block does when the key cannot pay for both. The v1
// claim's receipt comes at its wait's second read, 3 s after its broadcast and
// past the 2 s span of the v2 transaction, so its second epoch takes nonce 6
// again and lands, where a floor lasting past the receipt poll would sign it 7,
// above the gap.
func TestAClaimsNextSendComesAfterTheSpanOfATransactionSentWithIt(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	// the first receipt read, at once, finds no block yet
	f.pool.mineNoSoonerThan(time.Second)
	key, err := f.device.snGasPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	engine, snErr := f.device.snLedgerClaimEngine()
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	v2 := newRecordingLedgerClaimCallback()
	v2Done := make(chan struct{})
	f.pool.startAtFirstNonceRead(func() {
		go func() {
			defer close(v2Done)
			engine.claim(ctx, key, v2)
		}()
	})
	epochs := NewInt64List()
	epochs.Add(7)
	epochs.Add(8)
	v1 := newRecordingEpochClaimCallback()
	f.device.SnClaim(epochs, v1)
	// both sent: the pool drops the v2 claim's transaction, nonce 6
	deadline := time.Now().Add(30 * time.Second)
	for f.pool.sentCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the claims did not both send: v2 %+v", v2.recorded())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !f.pool.dropNonce(f.gasKey, 6) {
		t.Fatal("no transaction held with nonce 6")
	}
	events := v1.wait(t)
	landed := f.requireLanded(t, 2)
	want := []testLedgerClaimEvent{
		{kind: "sent", index: 7, txHash: landed[0].hash},
		{kind: "confirmed", index: 7, txHash: landed[0].hash, amount: testV1Epoch7Rao},
		{kind: "sent", index: 8, txHash: landed[1].hash},
		{kind: "confirmed", index: 8, txHash: landed[1].hash, amount: testV1Epoch8Rao},
		{kind: "done"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("v1 claim %+v, want %+v", events, want)
	}
	// the v2 claim waits for a transaction that will never mine
	cancel()
	select {
	case <-v2Done:
	case <-time.After(30 * time.Second):
		t.Fatal("the v2 claim went on after its wait was cancelled")
	}
}

// The turn ends when the node has answered the broadcast, not at the receipt:
// here no receipt comes until both claims' transactions reached the pool, so a
// turn held through the receipt wait would keep the second claim from sending
// until the first gave up on its receipt, minutes later.
func TestTheGasKeysTurnEndsAtTheBroadcast(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	f.pool.holdReceipts(2)
	v1, v2 := f.claimBoth(t, true)
	landed := f.requireLanded(t, 2)
	if len(v1) != 3 || v1[1].kind != "confirmed" || len(v2) != 3 || v2[1].kind != "confirmed" || v1[0].txHash == v2[0].txHash {
		t.Fatalf("v1 claim %+v, v2 claim %+v, landed %d", v1, v2, len(landed))
	}
}

// Nonce reads from another node than the broadcasts', one that has not seen
// the pool's transactions, only what is mined, as behind a load balancer or
// after a failover to the next rpc url: the second claim's read does not count
// the first claim's transaction. The first's nonce in flight makes the
// second's the next one, whichever claim goes first. No receipt comes until
// both are sent, so the first is not mined before the second reads.
func TestClaimsTakeTurnsWhenNonceReadsLagTheBroadcasts(t *testing.T) {
	for _, c := range []struct {
		name  string
		order bool
		v2    func(t *testing.T) *testV2Claim
	}{
		{"the v1 claim first", true, newTestV2Claim},
		{"the v2 claim first", false, newTestV2Claim},
		{"a v2 batch first", false, func(t *testing.T) *testV2Claim { f, _ := newTestV2BatchClaim(t); return f }},
	} {
		order := struct{ v1First bool }{c.order}
		t.Run(c.name, func(t *testing.T) {
			setGasKeyInFlightSpan(t, time.Minute)
			f := newTestGasKeyClaims(t, c.v2(t))
			f.pool.lagReads(time.Hour)
			f.pool.holdReceipts(2)
			v1, v2 := f.claimBoth(t, order.v1First)
			landed := f.requireLanded(t, 2)
			v1Tx := landedTo(t, landed, f.v1.vault)
			if (landed[0] == v1Tx) != order.v1First {
				t.Fatalf("nonce 5 went to %x, not to the claim that took the turn first", landed[0].tx.to)
			}
			if len(v1) != 3 || v1[1].kind != "confirmed" || v1[1].txHash != v1Tx.hash || len(v2) < 3 || v2[len(v2)-2].kind != "confirmed" {
				t.Fatalf("v1 claim %+v, v2 claim %+v", v1, v2)
			}
			f.requireTurnFree(t, "both claims")
		})
	}
}

// A broadcast the node refused holds no nonce: the first claim's transaction
// is refused and nothing of it is in flight, so the second claim, which waited
// for the turn, sends with the same nonce and lands.
func TestARefusedBroadcastHoldsNoNonce(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	f.pool.refuse(1, "transaction underpriced")
	v1, v2 := f.claimBoth(t, true)
	landed, refused := f.pool.results(f.gasKey)
	if len(refused) != 1 || len(landed) != 1 || landed[0].tx.nonce != 5 || landed[0].tx.to != f.v2.chain.vault2 {
		t.Fatalf("landed %d (the first to %x with nonce %d), refused %q", len(landed), landed[0].tx.to, landed[0].tx.nonce, refused)
	}
	wantV1 := []testLedgerClaimEvent{
		{kind: "failed", index: 7, message: SnErrorCodeClaimFailed + ": transaction underpriced"},
		{kind: "done"},
	}
	wantV2 := []testLedgerClaimEvent{
		{kind: "sent", noId: 1, index: 2, txHash: landed[0].hash},
		{kind: "confirmed", noId: 1, index: 2, txHash: landed[0].hash, amount: testV2Cumulative - testV2Paid},
		{kind: "done"},
	}
	if !reflect.DeepEqual(v1, wantV1) || !reflect.DeepEqual(v2, wantV2) {
		t.Fatalf("v1 claim %+v, want %+v; v2 claim %+v, want %+v", v1, wantV1, v2, wantV2)
	}
	f.requireTurnFree(t, "both claims")
}

// Two devices of one process on one network space share its gas key, as a
// DeviceLocal and a DeviceRemote do: a v1 claim on one and a v2 claim on the
// other, started together, take turns as the claims of one device do.
func TestTwoDevicesSharingAGasKeyTakeTurns(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	other := f.anotherDevice()
	if other.GetSnGasKey().Address != f.device.GetSnGasKey().Address || other.state == f.device.state {
		t.Fatal("not another device with the same gas key")
	}
	f.pool.pairNonceReads(time.Second)
	f.pool.delayBroadcasts(200 * time.Millisecond)
	epochs := NewInt64List()
	epochs.Add(7)
	v1, v2 := newRecordingEpochClaimCallback(), newRecordingLedgerClaimCallback()
	f.pool.startAtFirstNonceRead(func() { other.SnLedgerClaim(v2) })
	f.device.SnClaim(epochs, v1)
	v1Events, v2Events := v1.wait(t), v2.wait(t)
	landed := f.requireLanded(t, 2)
	if landed[0].tx.to != f.v1.vault || len(v1Events) != 3 || v1Events[1].kind != "confirmed" || len(v2Events) != 3 || v2Events[1].kind != "confirmed" {
		t.Fatalf("v1 claim %+v, v2 claim %+v", v1Events, v2Events)
	}
}

// Every way a claim ends gives the gas key's turn back, and only a transaction
// a node accepted raises the nonce floor: confirmed, short of gas, its nonce
// unreadable, its broadcast refused, a batch's broadcast refused, and a batch
// the gas key cannot pay for, whose accounts are then claimed alone.
func TestEveryClaimGivesTheGasKeysTurnBack(t *testing.T) {
	setGasKeyInFlightSpan(t, time.Minute)
	epochs := NewInt64List()
	epochs.Add(7)
	claimV1 := func(t *testing.T, f *testGasKeyClaims) []testLedgerClaimEvent {
		callback := newRecordingEpochClaimCallback()
		f.device.SnClaim(epochs, callback)
		return callback.wait(t)
	}
	claimV2 := func(t *testing.T, f *testGasKeyClaims) []testLedgerClaimEvent {
		callback := newRecordingLedgerClaimCallback()
		f.device.SnLedgerClaim(callback)
		return callback.wait(t)
	}
	setBalance := func(f *testGasKeyClaims, wei int64) {
		f.v2.chain.mutex.Lock()
		defer f.v2.chain.mutex.Unlock()
		f.v2.chain.balance = big.NewInt(wei)
	}
	for _, c := range []struct {
		name string
		v2   func(t *testing.T) *testV2Claim
		set  func(f *testGasKeyClaims)
		// the claims and what each must have reported
		claims []func(t *testing.T, f *testGasKeyClaims) []testLedgerClaimEvent
		want   []string
		// the nonce floor after them: one past the last sent, 0 with none
		floor uint64
	}{
		{"confirmed", newTestV2Claim, func(*testGasKeyClaims) {},
			[]func(*testing.T, *testGasKeyClaims) []testLedgerClaimEvent{claimV1, claimV2}, []string{"confirmed", "confirmed"}, 7},
		{"short of gas", newTestV2Claim, func(f *testGasKeyClaims) { setBalance(f, 10_000_000_000_000_000) },
			[]func(*testing.T, *testGasKeyClaims) []testLedgerClaimEvent{claimV1, claimV2}, []string{SnErrorCodeNeedsGas + ": ", SnErrorCodeNeedsGas + ": "}, 0},
		{"the nonce unreadable", newTestV2Claim, func(f *testGasKeyClaims) { f.pool.failNonceReads(true) },
			[]func(*testing.T, *testGasKeyClaims) []testLedgerClaimEvent{claimV1, claimV2}, []string{SnErrorCodeClaimFailed + ": nonce unavailable", SnErrorCodeClaimFailed + ": nonce unavailable"}, 0},
		{"the broadcast refused", newTestV2Claim, func(f *testGasKeyClaims) { f.pool.refuse(2, "transaction underpriced") },
			[]func(*testing.T, *testGasKeyClaims) []testLedgerClaimEvent{claimV1, claimV2}, []string{SnErrorCodeClaimFailed + ": transaction underpriced", SnErrorCodeClaimFailed + ": transaction underpriced"}, 0},
		// the batch's accounts are then claimed by no other transaction
		{"a batch's broadcast refused", func(t *testing.T) *testV2Claim { f, _ := newTestV2BatchClaim(t); return f }, func(f *testGasKeyClaims) { f.pool.refuse(1, "transaction underpriced") },
			[]func(*testing.T, *testGasKeyClaims) []testLedgerClaimEvent{claimV2}, []string{SnErrorCodeClaimFailed + ": transaction underpriced"}, 0},
		// 0.036 TAO pays for one claim alone (0.0346 TAO) but not for the batch
		{"a batch the gas key cannot pay for", func(t *testing.T) *testV2Claim { f, _ := newTestV2BatchClaim(t); return f }, func(f *testGasKeyClaims) { setBalance(f, 36_000_000_000_000_000) },
			[]func(*testing.T, *testGasKeyClaims) []testLedgerClaimEvent{claimV2}, []string{"confirmed"}, 7},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestGasKeyClaims(t, c.v2(t))
			c.set(f)
			for i, claim := range c.claims {
				events := claim(t, f)
				outcome := events[len(events)-2]
				if outcome.kind != c.want[i] && !(outcome.kind == "failed" && strings.HasPrefix(outcome.message, c.want[i])) {
					t.Fatalf("claim %d: %+v, want %q", i, events, c.want[i])
				}
				f.requireTurnFree(t, fmt.Sprintf("claim %d", i))
			}
			f.requireFloor(t, c.floor, "the claims")
			// the batch was not sent: each account went alone
			landed, _ := f.pool.results(f.gasKey)
			for _, held := range landed {
				if held.tx.to == testBatcherAddress {
					t.Fatalf("a batch was sent with nonce %d", held.tx.nonce)
				}
			}
		})
	}
}

// A transaction a node accepted raises its key's nonce floor for the span
// after its broadcast, with the turn free for another claim, and not after,
// whether or not its claim still waits for the receipt: once the pool drops
// it, as when a block leaves the key unable to pay for it, the next claim
// after the span takes its nonce again.
func TestASentTransactionRaisesTheNonceFloorForItsSpanOnly(t *testing.T) {
	setGasKeyInFlightSpan(t, 500*time.Millisecond)
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	f.pool.holdReceipts(1_000)
	key, err := f.device.snGasPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	engine, snErr := f.device.snLedgerClaimEngine()
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	callback := newRecordingLedgerClaimCallback()
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.claim(ctx, key, callback)
	}()
	deadline := time.Now().Add(30 * time.Second)
	for events := callback.recorded(); len(events) == 0 || events[0].kind != "sent"; events = callback.recorded() {
		if 0 < len(events) || time.Now().After(deadline) {
			t.Fatalf("the claim did not send: %+v", events)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// it waits for its receipt: nonce 5 raises the floor from its broadcast,
	// and the turn is free
	sentAt := f.sentAt(t)
	if floor := snGasKeyTurns.floor(f.keyId(), sentAt); floor != 6 {
		t.Fatalf("the nonce floor at the broadcast is %d, want 6", floor)
	}
	f.requireTurnFree(t, "the first claim sent")
	// the pool drops its transaction while the claim still waits
	if dropped := f.pool.drop(f.gasKey); dropped != 1 {
		t.Fatalf("dropped %d", dropped)
	}
	// past the span the pending count is trusted again: the next claim takes
	// nonce 5
	time.Sleep(time.Until(sentAt.Add(500*time.Millisecond + 50*time.Millisecond)))
	f.requireFloor(t, 0, "the span")
	f.pool.holdReceipts(0)
	next := newRecordingLedgerClaimCallback()
	f.device.SnLedgerClaim(next)
	if events := next.wait(t); len(events) != 3 || events[1].kind != "confirmed" {
		t.Fatalf("the next claim %+v", events)
	}
	f.requireLanded(t, 1)
	// the first claim still waits for a transaction that will never mine
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the claim went on after its wait was cancelled")
	}
	if events := callback.recorded(); len(events) != 2 || events[1].kind != "failed" {
		t.Fatalf("the first claim %+v", events)
	}
}

// A claim whose time runs out while another holds the gas key's turn sends
// nothing and fails with why; once the turn is given back, a claim sends.
func TestAClaimThatCannotGetTheGasKeysTurnSendsNothing(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	key, err := f.device.snGasPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	held, err := snGasKeyTurns.take(context.Background(), f.keyId())
	if err != nil {
		t.Fatal(err)
	}
	wantFailure := SnErrorCodeClaimFailed + ": waiting for another claim from the gas key to send: " + context.DeadlineExceeded.Error()

	v2Engine, snErr := f.device.snLedgerClaimEngine()
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	v2 := newRecordingLedgerClaimCallback()
	runOutOfTime(t, func(ctx context.Context) { v2Engine.claim(ctx, key, v2) })
	if events := v2.recorded(); len(events) != 1 || events[0].kind != "failed" || events[0].noId != 1 || events[0].index != 2 || events[0].message != wantFailure {
		t.Fatalf("v2 claim %+v, want one failure %q", events, wantFailure)
	}

	v1Engine, snErr := f.device.snClaimEngine()
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	v1 := newRecordingEpochClaimCallback()
	runOutOfTime(t, func(ctx context.Context) { v1Engine.send(ctx, key, 7, v1) })
	if events := v1.recorded(); len(events) != 1 || events[0].kind != "failed" || events[0].index != 7 || events[0].message != wantFailure {
		t.Fatalf("v1 claim %+v, want one failure %q", events, wantFailure)
	}
	if sent := f.pool.sentCount(); sent != 0 {
		t.Fatalf("%d sent while another held the turn", sent)
	}

	held.release()
	v2 = newRecordingLedgerClaimCallback()
	f.device.SnLedgerClaim(v2)
	if events := v2.wait(t); len(events) != 3 || events[1].kind != "confirmed" {
		t.Fatalf("after the turn was given back: %+v", events)
	}
	f.requireLanded(t, 1)
}

// A batch whose time runs out while another holds the gas key's turn sends
// nothing either: its accounts go to be claimed alone, and those find the claim's
// time gone too.
func TestABatchThatCannotGetTheGasKeysTurnSendsNothing(t *testing.T) {
	v2Fixture, _ := newTestV2BatchClaim(t)
	f := newTestGasKeyClaims(t, v2Fixture)
	key, err := f.device.snGasPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	held, err := snGasKeyTurns.take(context.Background(), f.keyId())
	if err != nil {
		t.Fatal(err)
	}
	defer held.release()
	engine, snErr := f.device.snLedgerClaimEngine()
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	callback := newRecordingLedgerClaimCallback()
	runOutOfTime(t, func(ctx context.Context) { engine.claim(ctx, key, callback) })
	events := callback.recorded()
	if len(events) != 2 || events[0].kind != "failed" || events[1].kind != "failed" || events[0].noId == events[1].noId {
		t.Fatalf("events %+v, want each account failed", events)
	}
	if sent := f.pool.sentCount(); sent != 0 {
		t.Fatalf("%d sent while another held the turn", sent)
	}
}
