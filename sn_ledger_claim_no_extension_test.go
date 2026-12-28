//go:build !ios_extension

// The tests of sn_ledger_claim_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of sn_ledger_claim_test.go
// builds there.
package sdk

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk/sn/evm"
	"github.com/urnetwork/sdk/sn/merkle"
)

func (self *testV2Claim) engine(t *testing.T) *snLedgerClaimEngine {
	t.Helper()
	fetch := func(ctx context.Context, requestUrl string) ([]byte, error) {
		return snHttpGet(ctx, requestUrl, "the ledger account")
	}
	engine, snErr := newSnLedgerClaimEngine(self.settings, self.aliceSs58, "", fetch)
	if snErr != nil {
		t.Fatalf("engine: %+v", snErr)
	}
	return engine
}

// claim runs one SnLedgerClaim of the engine's accounts.
func (self *testV2Claim) claim(t *testing.T) []testLedgerClaimEvent {
	t.Helper()
	callback := newRecordingLedgerClaimCallback()
	self.engine(t).claim(context.Background(), self.key, callback)
	callback.mutex.Lock()
	defer callback.mutex.Unlock()
	return append([]testLedgerClaimEvent(nil), callback.events...)
}

// APPS-SPEC claim rules 1, 2, 3 and 5: the account is verified against
// vault2, preflighted from the gas key, sent as one legacy EIP-155
// transaction to vault2 with value 0, a gas limit from eth_estimateGas and
// 1.1 × the gas price, and confirmed with the Claimed event's amount.
func TestSnLedgerClaimPaysTheClaimedAmount(t *testing.T) {
	f := newTestV2Claim(t)
	events := f.claim(t)
	sent := f.chain.sentTxs()
	if len(sent) != 1 || len(events) != 2 {
		t.Fatalf("events %+v, %d sent", events, len(sent))
	}
	tx := sent[0]
	wantPrice := big.NewInt(11_000_000_000)
	if tx.dynamic || tx.from != evm.AddressOf(f.key) || tx.to != f.chain.vault2 || tx.value.Sign() != 0 || tx.nonce != 5 ||
		tx.gas != 2_514_273+628_568 || tx.gasPrice.Cmp(wantPrice) != 0 || !bytes.Equal(tx.data, f.calldata(t, 1, testV2Cumulative, f.proofs[2])) {
		t.Fatalf("transaction %+v", tx)
	}
	want := []testLedgerClaimEvent{
		{kind: "sent", noId: 1, index: 2, txHash: events[0].txHash},
		{kind: "confirmed", noId: 1, index: 2, txHash: events[0].txHash, amount: testV2Cumulative - testV2Paid},
	}
	if !reflect.DeepEqual(events, want) || !strings.HasPrefix(events[0].txHash, "0x") || len(events[0].txHash) != 66 {
		t.Fatalf("events %+v, want %+v", events, want)
	}
	if paid := f.chain.paid(1, 2); paid != testV2Cumulative {
		t.Fatalf("vault2 paid %d", paid)
	}
	// rule 1, then rule 3: vault2's root and claimed in one batch, the
	// preflight from the gas key, the estimate, the balance, the nonce, the
	// price and the send
	wantMethods := []string{"eth_call", "eth_call", "eth_call", "eth_estimateGas", "eth_getBalance", "eth_getTransactionCount", "eth_gasPrice", "eth_sendRawTransaction", "eth_getTransactionReceipt"}
	if methods := f.chain.methods(); !reflect.DeepEqual(methods, wantMethods) {
		t.Fatalf("methods %q, want %q", methods, wantMethods)
	}
	gasKey := strings.ToLower(evm.AddressHex(evm.AddressOf(f.key)))
	if calls := f.chain.claimCalls(); len(calls) != 2 || calls[0].method != "eth_call" || calls[0].from != gasKey || calls[1].method != "eth_estimateGas" || calls[1].from != gasKey || calls[0].to != testVault2 {
		t.Fatalf("claim calls %+v", calls)
	}
}

// APPS-SPEC claim rule 5: Confirmed reports the amount vault2 paid, from its
// Claimed event, not the amount planned. A third party's claim with the older
// root paid 10,000,000 more between the preflight and the transaction.
func TestSnLedgerClaimConfirmsTheEventAmount(t *testing.T) {
	f := newTestV2Claim(t)
	f.chain.beforeMine = func() { f.chain.setClaimed(1, 2, testV2OldCumulative) }
	events := f.claim(t)
	if len(events) != 2 || events[1].kind != "confirmed" || events[1].amount != testV2Cumulative-testV2OldCumulative {
		t.Fatalf("events %+v", events)
	}

	// a receipt without vault2's Claimed event for the account confirms nothing
	f = newTestV2Claim(t)
	f.chain.dropClaimedLog = true
	events = f.claim(t)
	if len(events) != 2 || events[0].kind != "sent" || events[1].kind != "failed" || events[1].message != SnErrorCodeClaimFailed+": the claim transaction has no Claimed event for this account" {
		t.Fatalf("events %+v", events)
	}
}

// APPS-SPEC claim rule 3: an EIP-1559 claim, when the settings ask for one
// and the chain has a base fee, pays at most twice the base fee plus the tip.
func TestSnLedgerClaimSignsEip1559(t *testing.T) {
	f := newTestV2Claim(t)
	f.settings.TxType = SnTxTypeEip1559
	f.chain.baseFee = big.NewInt(4_000_000_000)
	events := f.claim(t)
	sent := f.chain.sentTxs()
	if len(sent) != 1 || len(events) != 2 || events[1].kind != "confirmed" {
		t.Fatalf("events %+v, %d sent", events, len(sent))
	}
	tx := sent[0]
	if !tx.dynamic || tx.from != evm.AddressOf(f.key) || tx.to != f.chain.vault2 || tx.value.Sign() != 0 || tx.gas != 2_514_273+628_568 ||
		tx.tip.Int64() != 2_000_000_000 || tx.feeCap.Int64() != 10_000_000_000 || !bytes.Equal(tx.data, f.calldata(t, 1, testV2Cumulative, f.proofs[2])) {
		t.Fatalf("transaction %+v", tx)
	}
}

// APPS-SPEC claim rule 1: a proof the ledger altered, a cumulative it
// inflated, or a root index vault2 does not have is proof_mismatch, and
// nothing is sent.
func TestSnLedgerClaimRefusesProofMismatch(t *testing.T) {
	f := newTestV2Claim(t)
	cases := []struct {
		name  string
		entry map[string]any
		want  string
	}{
		{"an inflated cumulative", testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative+1, f.proofs[2], testV2Paid), SnErrorCodeProofMismatch + ": the ledger's proof does not verify against vault2's root"},
		{"a sibling sum lowered", testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, []merkle.LedgerNode{f.proofs[2][0], {Hash: f.proofs[2][1].Hash, Sum: big.NewInt(1)}, f.proofs[2][2]}, testV2Paid), SnErrorCodeProofMismatch + ": the ledger's proof does not verify against vault2's root"},
		{"another account's proof", testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[1], testV2Paid), SnErrorCodeProofMismatch + ": the ledger's proof does not verify against vault2's root"},
		{"the proof of the older root", testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.oldProofs[2], testV2Paid), SnErrorCodeProofMismatch + ": the ledger's proof does not verify against vault2's root"},
		{"another index", testLedgerClaimEntry(testVault2, 1, 3, 1, testV2Cumulative, f.proofs[2], testV2Paid), SnErrorCodeProofMismatch + ": the ledger's proof does not verify against vault2's root"},
		{"another pool", testLedgerClaimEntry(testVault2, 2, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid), SnErrorCodeProofMismatch + ": vault2 has no root 1 in pool 2"},
		{"a root vault2 does not have", testLedgerClaimEntry(testVault2, 1, 2, 2, testV2Cumulative, f.proofs[2], testV2Paid), SnErrorCodeProofMismatch + ": vault2 has no root 2 in pool 1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newTestV2Claim(t)
			f.answer(t, c.entry)
			events := f.claim(t)
			noId, index := c.entry["no_id"].(int64), c.entry["index"].(int64)
			f.requireFailedOnly(t, events, noId, index, c.want)
			if events[0].message != c.want {
				t.Fatalf("message %q", events[0].message)
			}
			if calls := f.chain.claimCalls(); len(calls) != 0 {
				t.Fatalf("an unverified account was preflighted: %+v", calls)
			}
			f.requireClaimable(t)
			_, err := f.engine(t).unsignedTxs(context.Background())
			if err == nil || err.Error() != c.want {
				t.Fatalf("unsigned transactions: %v", err)
			}
		})
	}
}

// APPS-SPEC claim rule 1: an account the ledger lists in a vault other than
// the pinned Vault2Address is refused without a call to that vault.
func TestSnLedgerClaimRefusesAnotherVault(t *testing.T) {
	f := newTestV2Claim(t)
	other := "0x" + strings.Repeat("cd", 20)
	f.answer(t, testLedgerClaimEntry(other, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid))
	events := f.claim(t)
	want := SnErrorCodeNotClaimable + ": the ledger lists this account in " + other + ", not in the configured vault2 " + testVault2
	f.requireFailedOnly(t, events, 1, 2, want)
	if events[0].message != want || len(f.chain.methods()) != 0 {
		t.Fatalf("message %q, chain calls %q", events[0].message, f.chain.methods())
	}
	if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != want {
		t.Fatalf("unsigned transactions: %v", err)
	}

	// beside an account in vault2, which is claimed
	f.answer(t, testLedgerClaimEntry(other, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid), testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid))
	events = f.claim(t)
	if len(events) != 3 || events[0].kind != "failed" || events[1].kind != "sent" || events[2].kind != "confirmed" || len(f.chain.sentTxs()) != 1 {
		t.Fatalf("events %+v", events)
	}
}

// APPS-SPEC claim rules 1 and 2: Vault2Address pins the vault as an address,
// not as a spelling. A checksummed one pins the same vault2 as the ledger's
// lowercase vault, and the claim goes to its lowercase form.
func TestSnLedgerClaimChecksummedVault2Address(t *testing.T) {
	f := newTestV2Claim(t)
	f.settings.Vault2Address = "0x" + strings.ToUpper(strings.TrimPrefix(testVault2, "0x"))
	txs, err := SnLedgerClaimTransactionsFor(f.settings, f.aliceSs58)
	if err != nil || txs.Len() != 1 || txs.Get(0).To != testVault2 {
		t.Fatalf("transactions %+v, %v", txs, err)
	}
	events := f.claim(t)
	if sent := f.chain.sentTxs(); len(events) != 2 || events[1].kind != "confirmed" || len(sent) != 1 || sent[0].to != f.chain.vault2 {
		t.Fatalf("events %+v, sent %+v", events, sent)
	}
}

// APPS-SPEC claim rule 1: nothing is claimable when vault2 has paid the
// cumulative and the ledger says so, when the account is only in the pending
// root, and when the coldkey has no account: one not_claimable, nothing sent.
func TestSnLedgerClaimNothingClaimable(t *testing.T) {
	for _, c := range []struct {
		name    string
		claimed int64
		entries func(f *testV2Claim) []map[string]any
	}{
		{"paid in full", testV2Cumulative, func(f *testV2Claim) []map[string]any {
			return []map[string]any{testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Cumulative)}
		}},
		{"only pending", testV2Paid, func(f *testV2Claim) []map[string]any {
			return []map[string]any{{"vault": testVault2, "no_id": 1, "index": 2, "root_index": nil, "cumulative": "0", "proof": nil, "claimed": "0", "pending_cumulative": "130000000"}}
		}},
		{"no account", testV2Paid, func(f *testV2Claim) []map[string]any { return nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestV2Claim(t)
			f.chain.setClaimed(1, 2, c.claimed)
			f.answer(t, c.entries(f)...)
			events := f.claim(t)
			f.requireFailedOnly(t, events, 0, 0, snLedgerNothingToClaim)
			if calls := f.chain.claimCalls(); len(calls) != 0 {
				t.Fatalf("claim calls %+v", calls)
			}
			if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != snLedgerNothingToClaim {
				t.Fatalf("unsigned transactions: %v", err)
			}
		})
	}
}

// APPS-SPEC claim rule 1: a claim pays the finalized cumulative less vault2's
// claimed, read on chain; the ledger's claimed is only shown. A ledger that
// understates it, overstates it, or says the account is paid in full changes
// neither what is claimed nor its amount.
func TestSnLedgerClaimAmountIsCumulativeLessVault2Claimed(t *testing.T) {
	for name, ledgerClaimed := range map[string]int64{"understated": 0, "overstated": testV2Cumulative - 1, "paid in full": testV2Cumulative} {
		t.Run(name, func(t *testing.T) {
			f := newTestV2Claim(t)
			f.answer(t, testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[2], ledgerClaimed))
			txs, err := f.engine(t).unsignedTxs(context.Background())
			if err != nil || txs.Len() != 1 || txs.Get(0).AmountRao != testV2Cumulative-testV2Paid {
				t.Fatalf("transactions %+v, %v", txs, err)
			}
			events := f.claim(t)
			if len(events) != 2 || events[0].kind != "sent" || events[1].kind != "confirmed" || events[1].amount != testV2Cumulative-testV2Paid {
				t.Fatalf("events %+v", events)
			}
			if paid := f.chain.paid(1, 2); paid != testV2Cumulative {
				t.Fatalf("vault2 paid %d", paid)
			}
		})
	}
}

// APPS-SPEC claim rule 4 and SPEC A6: another claim paying the account first
// is already_claimed, success for the account, whether vault2 shows it when
// the claim is planned, refuses the preflight with NothingToClaim, or reverts
// the sent claim with it.
func TestSnLedgerClaimAfterAThirdPartyIsAlreadyClaimed(t *testing.T) {
	// planned: vault2 has paid what the ledger still shows as claimable
	f := newTestV2Claim(t)
	f.chain.setClaimed(1, 2, testV2Cumulative)
	events := f.claim(t)
	f.requireFailedOnly(t, events, 1, 2, SnErrorCodeAlreadyClaimed+": vault2 has paid this account its finalized cumulative")
	if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || !strings.HasPrefix(err.Error(), SnErrorCodeAlreadyClaimed+": ") {
		t.Fatalf("unsigned transactions: %v", err)
	}

	// the preflight
	f = newTestV2Claim(t)
	f.chain.beforeClaimCall = func() { f.chain.setClaimed(1, 2, testV2Cumulative) }
	events = f.claim(t)
	f.requireFailedOnly(t, events, 1, 2, SnErrorCodeAlreadyClaimed+": NothingToClaim: another claim paid this account first")
	if methods := f.chain.methods(); methods[len(methods)-1] != "eth_call" {
		t.Fatalf("methods after a refused preflight %q", methods)
	}

	// the sent claim
	f = newTestV2Claim(t)
	f.chain.beforeMine = func() { f.chain.setClaimed(1, 2, testV2Cumulative) }
	events = f.claim(t)
	if len(events) != 2 || events[0].kind != "sent" || events[1].kind != "failed" || events[1].noId != 1 || events[1].index != 2 ||
		events[1].message != SnErrorCodeAlreadyClaimed+": NothingToClaim: another claim paid this account first" {
		t.Fatalf("events %+v", events)
	}

	// the unsigned transaction's preflight
	f = newTestV2Claim(t)
	f.chain.beforeClaimCall = func() { f.chain.setClaimed(1, 2, testV2Cumulative) }
	if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != SnErrorCodeAlreadyClaimed+": NothingToClaim: another claim paid this account first" {
		t.Fatalf("unsigned transactions: %v", err)
	}
}

// APPS-SPEC claim rule 3: the gas key must hold the gas limit × the price;
// one wei less is needs_gas, with nothing sent.
func TestSnLedgerClaimNeedsGas(t *testing.T) {
	f := newTestV2Claim(t)
	maxCost := testV2MaxCost(f.chain)
	f.chain.balance = new(big.Int).Sub(maxCost, big.NewInt(1))
	events := f.claim(t)
	gasKey := snGasKeyInfo(f.key)
	want := snNeedsGasMessage(maxCost, f.chain.balance, gasKey)
	f.requireFailedOnly(t, events, 1, 2, SnErrorCodeNeedsGas+": this claim needs up to 0.034571 TAO of gas, the gas key "+gasKey.Address)
	if events[0].message != want || !strings.HasSuffix(want, "; send TAO to "+gasKey.MirrorSs58) {
		t.Fatalf("message %q, want %q", events[0].message, want)
	}
	f.requireClaimable(t)

	f = newTestV2Claim(t)
	f.chain.balance = maxCost
	if events := f.claim(t); len(events) != 2 || events[1].kind != "confirmed" {
		t.Fatalf("with exactly the limit × the price: %+v", events)
	}
}

// CL-4, APPS-SPEC claim rule 3: the gas key must hold the limit the claim is
// signed with × the price. Under a low estimate that is the cost of
// snLedgerClaimGasFloor: a gas key that covers the estimate with its quarter,
// or the floor less one wei, is needs_gas with nothing sent. At the plan's
// 5 gwei gas price a legacy claim, the default, then needs 0.0143 TAO, which
// the 0.02 TAO the plan asks for on the gas key covers (VERSION2-FINAL.md
// §11). An EIP-1559 claim is held to twice the base fee plus the tip, which
// 0.02 TAO does not cover.
func TestSnLedgerClaimNeedsGasAtTheFloor(t *testing.T) {
	const gwei = 1_000_000_000
	planGasKeyBalance := big.NewInt(20_000_000 * gwei)
	for _, c := range []struct {
		name   string
		txType string
		// the wei per gas the claim is signed at, and what needs_gas asks for
		price int64
		needs string
		// whether the plan's 0.02 TAO on the gas key pays for the claim
		planCovers bool
	}{
		{"legacy at 1.1 × the gas price", SnTxTypeLegacy, 5_500_000_000, "0.014300 TAO", true},
		{"eip1559 at twice the base fee plus the tip", SnTxTypeEip1559, 12_000_000_000, "0.031200 TAO", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fixture := func(balance *big.Int) *testV2Claim {
				f := newTestV2Claim(t)
				f.settings.TxType = c.txType
				// runtime 478's estimate of an account's first claim
				f.chain.estimate = 206_967
				f.chain.gasPrice = big.NewInt(5 * gwei)
				if c.txType == SnTxTypeEip1559 {
					f.chain.baseFee = big.NewInt(5 * gwei)
				}
				f.chain.balance = balance
				return f
			}
			floorCost := new(big.Int).Mul(big.NewInt(2_600_000), big.NewInt(c.price))
			// what the estimate with its quarter would cost
			estimateCost := new(big.Int).Mul(big.NewInt(258_708), big.NewInt(c.price))
			for _, balance := range []*big.Int{estimateCost, new(big.Int).Sub(floorCost, big.NewInt(1))} {
				f := fixture(balance)
				events := f.claim(t)
				gasKey := snGasKeyInfo(f.key)
				f.requireFailedOnly(t, events, 1, 2, SnErrorCodeNeedsGas+": this claim needs up to "+c.needs+" of gas, the gas key "+gasKey.Address)
				if want := snNeedsGasMessage(floorCost, balance, gasKey); events[0].message != want {
					t.Fatalf("with %s wei: message %q, want %q", balance, events[0].message, want)
				}
				f.requireClaimable(t)
			}

			f := fixture(floorCost)
			events := f.claim(t)
			sent := f.chain.sentTxs()
			if len(events) != 2 || events[1].kind != "confirmed" || len(sent) != 1 {
				t.Fatalf("with exactly the floor × the price: events %+v, %d sent", events, len(sent))
			}
			price := sent[0].gasPrice
			if sent[0].dynamic {
				price = sent[0].feeCap
			}
			if sent[0].gas != 2_600_000 || sent[0].dynamic != (c.txType == SnTxTypeEip1559) || price.Int64() != c.price {
				t.Fatalf("signed %+v, want 2,600,000 gas at %d wei", sent[0], c.price)
			}

			f = fixture(planGasKeyBalance)
			events = f.claim(t)
			if !c.planCovers {
				f.requireFailedOnly(t, events, 1, 2, SnErrorCodeNeedsGas+": this claim needs up to "+c.needs+" of gas, the gas key ")
			} else if len(events) != 2 || events[1].kind != "confirmed" {
				t.Fatalf("with the plan's 0.02 TAO: events %+v", events)
			}
		})
	}
}

// APPS-SPEC claim rule 4: a transfer the staking precompile refuses reverts
// vault2's claim without data; the runtime's reason is decoded by
// simulating the transfer from vault2, and the account stays claimable.
// TooManyStakingHotkeys is claim_failed and the transfer floor not_claimable.
func TestSnLedgerClaimDecodesRuntimeRefusals(t *testing.T) {
	for _, c := range []struct {
		refusal string
		want    string
	}{
		{"TooManyStakingHotkeys", SnErrorCodeClaimFailed + ": TooManyStakingHotkeys"},
		{"AmountTooLow", SnErrorCodeNotClaimable + ": AmountTooLow: the claim is below the runtime's transfer floor"},
	} {
		t.Run(c.refusal, func(t *testing.T) {
			// at the preflight
			f := newTestV2Claim(t)
			f.chain.runtimeRefusal = c.refusal
			events := f.claim(t)
			f.requireFailedOnly(t, events, 1, 2, c.want)
			if events[0].message != c.want {
				t.Fatalf("message %q", events[0].message)
			}
			f.requireClaimable(t)
			// the simulation is vault2's transfer of the amount to alice on the escrow hotkey
			wantSimulation := fakeVault2Call{method: "eth_call", from: testVault2, to: "0x0000000000000000000000000000000000000805", selector: "17ce5f62"}
			if calls := f.chain.calls; calls[len(calls)-1] != wantSimulation {
				t.Fatalf("last call %+v", calls[len(calls)-1])
			}
			if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != c.want {
				t.Fatalf("unsigned transactions: %v", err)
			}

			// in the sent claim
			f = newTestV2Claim(t)
			f.chain.beforeMine = func() { f.chain.runtimeRefusal = c.refusal }
			events = f.claim(t)
			if len(events) != 2 || events[0].kind != "sent" || events[1].kind != "failed" || events[1].message != c.want {
				t.Fatalf("events %+v", events)
			}
			f.requireClaimable(t)
		})
	}
}

// APPS-SPEC claim rule 4: vault2's own refusals are decoded by name, and the
// account stays claimable.
func TestSnLedgerClaimDecodesVaultRefusals(t *testing.T) {
	for refusal, want := range map[string]string{
		"PoolCapExceeded":           SnErrorCodeClaimFailed + ": PoolCapExceeded",
		"RuntimeAccountingMismatch": SnErrorCodeClaimFailed + ": RuntimeAccountingMismatch",
		"AmountTooLarge":            SnErrorCodeClaimFailed + ": AmountTooLarge",
		"InvalidColdkey":            SnErrorCodeClaimFailed + ": InvalidColdkey",
		"Underfunded":               SnErrorCodeClaimFailed + ": Underfunded",
		"InvalidProof":              SnErrorCodeProofMismatch + ": InvalidProof",
		"UnknownRoot":               SnErrorCodeProofMismatch + ": UnknownRoot",
	} {
		t.Run(refusal, func(t *testing.T) {
			f := newTestV2Claim(t)
			f.chain.vaultRefusal = refusal
			events := f.claim(t)
			f.requireFailedOnly(t, events, 1, 2, want)
			if events[0].message != want {
				t.Fatalf("message %q, want %q", events[0].message, want)
			}
			f.requireClaimable(t)
		})
	}
}

// APPS-SPEC claim rule 4: vault2 pays neither the zero coldkey nor its own
// (InvalidColdkey), which it checks before the proof. The account of such a
// wallet verifies here against vault2's root, and its preflight's refusal is
// claim_failed with the decoded name: nothing is estimated or sent, and no
// transaction is built for an external signer.
func TestSnLedgerClaimInvalidColdkey(t *testing.T) {
	self, err := snColdkeyBytes(EvmMirrorSs58(testVault2))
	if err != nil {
		t.Fatal(err)
	}
	want := SnErrorCodeClaimFailed + ": InvalidColdkey"
	for name, coldkey := range map[string][32]byte{"vault2's own coldkey": self, "the zero coldkey": {}} {
		t.Run(name, func(t *testing.T) {
			f := newTestV2ClaimFor(t, coldkey)
			events := f.claim(t)
			f.requireFailedOnly(t, events, 1, 2, want)
			if events[0].message != want {
				t.Fatalf("message %q, want %q", events[0].message, want)
			}
			if methods := f.chain.methods(); !reflect.DeepEqual(methods, []string{"eth_call", "eth_call", "eth_call"}) {
				t.Fatalf("methods %q: the refused preflight went on", methods)
			}
			f.requireClaimable(t)
			if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != want {
				t.Fatalf("unsigned transactions: %v", err)
			}
		})
	}
}

// APPS-SPEC claim rule 4: a revert without data whose reason cannot be read
// is claim_failed without one: the transfer simulation passes, the escrow
// hotkey cannot be read, or the node's message has another form, which is
// shown as it is. A sent claim that reverted but now passes says so, and a
// preflight answered with something other than data is claim_failed.
func TestSnLedgerClaimRefusalsWithoutAReason(t *testing.T) {
	transfer, escrow, claim := "17ce5f62", "164bf360", "b7a6b907"
	for _, c := range []struct {
		name  string
		setup func(f *testV2Claim)
		want  string
	}{
		{"the simulation passes", func(f *testV2Claim) {
			f.chain.runtimeRefusal = "Unseen"
			f.chain.bySelector[transfer] = fakeVault2Answer{result: "0x"}
		}, SnErrorCodeClaimFailed + ": the claim reverted without a reason"},
		{"the escrow hotkey cannot be read", func(f *testV2Claim) {
			f.chain.runtimeRefusal = "TooManyStakingHotkeys"
			f.chain.bySelector[escrow] = fakeVault2Answer{err: testRevert(nil)}
		}, SnErrorCodeClaimFailed + ": the claim reverted without a reason"},
		{"the escrow hotkey is not 32 bytes", func(f *testV2Claim) {
			f.chain.runtimeRefusal = "TooManyStakingHotkeys"
			f.chain.bySelector[escrow] = fakeVault2Answer{result: "0x01"}
		}, SnErrorCodeClaimFailed + ": the claim reverted without a reason"},
		{"another message", func(f *testV2Claim) {
			f.chain.runtimeRefusal = "Unseen"
			f.chain.bySelector[transfer] = fakeVault2Answer{err: &evm.RpcError{Code: -32603, Message: "evm error: OutOfFund"}}
		}, SnErrorCodeClaimFailed + ": evm error: OutOfFund"},
		{"a preflight answered with a number", func(f *testV2Claim) {
			f.chain.bySelector[claim] = fakeVault2Answer{result: 7}
		}, SnErrorCodeClaimFailed + ": data is not a string: 7"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestV2Claim(t)
			c.setup(f)
			events := f.claim(t)
			f.requireFailedOnly(t, events, 1, 2, c.want)
			if events[0].message != c.want {
				t.Fatalf("message %q, want %q", events[0].message, c.want)
			}
			f.requireClaimable(t)
		})
	}

	// refused when mined, passing when simulated again
	f := newTestV2Claim(t)
	f.chain.beforeMine = func() {
		f.chain.runtimeRefusal = "TooManyStakingHotkeys"
		f.chain.beforeClaimCall = func() { f.chain.runtimeRefusal = "" }
	}
	events := f.claim(t)
	if len(events) != 2 || events[0].kind != "sent" || events[1].kind != "failed" || events[1].message != SnErrorCodeClaimFailed+": the claim transaction reverted" {
		t.Fatalf("events %+v", events)
	}
	f.requireClaimable(t)
}

// CL-4, APPS-SPEC claim rule 3: the gas limit is eth_estimateGas's after a
// passing eth_call, plus a quarter, and at least snLedgerClaimGasFloor,
// 2,600,000: a claim is never signed below what it needed before runtime 478,
// however low the estimate. An estimate the node refuses sends nothing, and a
// refused preflight is never estimated.
func TestSnLedgerClaimGasLimitFromTheEstimate(t *testing.T) {
	for _, c := range []struct {
		name     string
		estimate uint64
		want     uint64
	}{
		// runtime 478's estimate of an account's first claim, 258,708 with
		// its quarter, while vault2's staking-hotkey list is empty
		{"a low estimate is signed at the floor", 206_967, 2_600_000},
		{"a quarter one gas short of the floor", 2_079_999, 2_600_000},
		{"a quarter that makes the floor", 2_080_000, 2_600_000},
		{"a quarter one gas above the floor", 2_080_001, 2_600_001},
		// the highest estimate of runtime 475 (R-7)
		{"a high estimate is unchanged", 2_574_029, 3_217_536},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestV2Claim(t)
			f.chain.estimate = c.estimate
			events := f.claim(t)
			if sent := f.chain.sentTxs(); len(events) != 2 || events[1].kind != "confirmed" || len(sent) != 1 || sent[0].gas != c.want {
				t.Fatalf("events %+v, sent %+v, want a gas limit of %d", events, sent, c.want)
			}
		})
	}

	f := newTestV2Claim(t)
	f.chain.failing["eth_estimateGas"] = &evm.RpcError{Code: -32000, Message: "gas required exceeds allowance (10000000)"}
	events := f.claim(t)
	f.requireFailedOnly(t, events, 1, 2, SnErrorCodeClaimFailed+": gas required exceeds allowance (10000000)")
	if methods := f.chain.methods(); !reflect.DeepEqual(methods, []string{"eth_call", "eth_call", "eth_call", "eth_estimateGas"}) {
		t.Fatalf("methods %q", methods)
	}

	f = newTestV2Claim(t)
	f.chain.vaultRefusal = "PoolCapExceeded"
	f.claim(t)
	if methods := f.chain.methods(); !reflect.DeepEqual(methods, []string{"eth_call", "eth_call", "eth_call"}) {
		t.Fatalf("a refused preflight went on: %q", methods)
	}

	// a zero gas price is priced at one wei
	f = newTestV2Claim(t)
	f.chain.gasPrice = big.NewInt(0)
	f.claim(t)
	if sent := f.chain.sentTxs(); len(sent) != 1 || sent[0].gasPrice.Int64() != 1 {
		t.Fatalf("sent %+v", sent)
	}
}

// APPS-SPEC claim rule 3: an EIP-1559 claim without the node's tip uses one
// gwei, and a chain without a base fee is sent a legacy transaction.
func TestSnLedgerClaimEip1559Fallbacks(t *testing.T) {
	f := newTestV2Claim(t)
	f.settings.TxType = SnTxTypeEip1559
	f.chain.baseFee = big.NewInt(4_000_000_000)
	f.chain.failing["eth_maxPriorityFeePerGas"] = &evm.RpcError{Code: -32601, Message: "method not found"}
	f.claim(t)
	if sent := f.chain.sentTxs(); len(sent) != 1 || !sent[0].dynamic || sent[0].tip.Int64() != 1_000_000_000 || sent[0].feeCap.Int64() != 9_000_000_000 {
		t.Fatalf("sent %+v", sent)
	}

	f = newTestV2Claim(t)
	f.settings.TxType = SnTxTypeEip1559
	f.claim(t)
	if sent := f.chain.sentTxs(); len(sent) != 1 || sent[0].dynamic || sent[0].gasPrice.Int64() != 11_000_000_000 {
		t.Fatalf("sent %+v", sent)
	}
}

// APPS-SPEC claim rules 1 and 3: an unreadable ledger or chain fails the
// claim before any account, a chain read failing for one account fails that
// account, and each failed read of the send fails it.
func TestSnLedgerClaimReadFailures(t *testing.T) {
	f := newTestV2Claim(t)
	f.ledger.answer(http.StatusInternalServerError, []byte("ledger down"))
	events := f.claim(t)
	f.requireFailedOnly(t, events, 0, 0, SnErrorCodeLedgerUnavailable+": http 500 fetching the ledger account")
	if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != SnErrorCodeLedgerUnavailable+": http 500 fetching the ledger account" {
		t.Fatalf("unsigned transactions: %v", err)
	}

	f = newTestV2Claim(t)
	f.settings.SetRpcUrls(nil)
	f.settings.AddRpcUrl("http://127.0.0.1:1")
	events = f.claim(t)
	f.requireFailedOnly(t, events, 0, 0, SnErrorCodeChainRpcUnreachable+": ")

	f = newTestV2Claim(t)
	f.chain.failing["eth_call"] = &evm.RpcError{Code: -32603, Message: "internal error"}
	events = f.claim(t)
	f.requireFailedOnly(t, events, 1, 2, SnErrorCodeChainRpcError+": rpc error -32603: internal error")

	// a roots or claimed answer that does not decode fails the account
	for selector, want := range map[string]string{
		"0fc3cec0": SnErrorCodeChainRpcError + ": roots return too short: 1 bytes",
		"a54ab457": SnErrorCodeChainRpcError + ": uint return too short: 1 bytes",
	} {
		f := newTestV2Claim(t)
		f.chain.bySelector[selector] = fakeVault2Answer{result: "0x01"}
		events := f.claim(t)
		f.requireFailedOnly(t, events, 1, 2, want)
		if events[0].message != want {
			t.Fatalf("message %q, want %q", events[0].message, want)
		}
		f.requireClaimable(t)
	}

	for method, want := range map[string]string{
		"eth_getBalance":          SnErrorCodeClaimFailed + ": balance unavailable",
		"eth_getTransactionCount": SnErrorCodeClaimFailed + ": nonce unavailable",
		"eth_gasPrice":            SnErrorCodeClaimFailed + ": price unavailable",
		"eth_sendRawTransaction":  SnErrorCodeNeedsGas + ": insufficient funds for gas * price + value",
	} {
		t.Run(method, func(t *testing.T) {
			f := newTestV2Claim(t)
			message := strings.TrimPrefix(strings.TrimPrefix(want, SnErrorCodeClaimFailed+": "), SnErrorCodeNeedsGas+": ")
			f.chain.failing[method] = &evm.RpcError{Code: -32000, Message: message}
			events := f.claim(t)
			if len(events) != 1 || events[0].kind != "failed" || events[0].message != want {
				t.Fatalf("events %+v, want %q", events, want)
			}
			f.requireClaimable(t)
		})
	}

	// the receipt cannot be read once the claim is sent
	f = newTestV2Claim(t)
	f.chain.failing["eth_getTransactionReceipt"] = &evm.RpcError{Code: -32000, Message: "receipt unavailable"}
	events = f.claim(t)
	if len(events) != 2 || events[0].kind != "sent" || events[1].kind != "failed" || events[1].message != SnErrorCodeClaimFailed+": rpc error -32000: receipt unavailable" {
		t.Fatalf("events %+v", events)
	}
}

// APPS-SPEC claim rule 1: vault2's roots and claimed come from a JSON-RPC
// endpoint the SDK does not trust either. An answer that is not the view's
// return fails the account with chain_rpc_error, and a root that holds no
// tree is proof_mismatch; nothing is preflighted or sent, and the account
// stays claimable.
func TestSnLedgerClaimRefusesMalformedVaultReads(t *testing.T) {
	roots, claimed := "0fc3cec0", "a54ab457"
	beyondUint64 := new(big.Int).Lsh(big.NewInt(1), 64)
	for _, c := range []struct {
		name  string
		setup func(f *testV2Claim)
		want  string
	}{
		{"a leaf count beyond uint64", func(f *testV2Claim) {
			root := f.chain.roots[1][1]
			f.chain.bySelector[roots] = fakeVault2Answer{result: testRootsHex(root.root, root.total, beyondUint64, big.NewInt(9))}
		}, SnErrorCodeChainRpcError + ": root leaf count or epoch overflows uint64"},
		{"an epoch beyond uint64", func(f *testV2Claim) {
			root := f.chain.roots[1][1]
			f.chain.bySelector[roots] = fakeVault2Answer{result: testRootsHex(root.root, root.total, big.NewInt(5), beyondUint64)}
		}, SnErrorCodeChainRpcError + ": root leaf count or epoch overflows uint64"},
		{"a roots answer that is not a string", func(f *testV2Claim) {
			f.chain.bySelector[roots] = fakeVault2Answer{result: 7}
		}, SnErrorCodeChainRpcError + ": data is not a string: 7"},
		{"a claimed answer that is not hex", func(f *testV2Claim) {
			f.chain.bySelector[claimed] = fakeVault2Answer{result: "0xzz"}
		}, SnErrorCodeChainRpcError + ": encoding/hex: invalid byte: U+007A 'z'"},
		{"a batch answer without the claimed", func(f *testV2Claim) {
			f.chain.omitFromBatch = claimed
		}, SnErrorCodeChainRpcError + ": missing batch response"},
		{"a root of no tree", func(f *testV2Claim) {
			f.chain.bySelector[roots] = fakeVault2Answer{result: "0x" + strings.Repeat("00", 5*32)}
		}, SnErrorCodeProofMismatch + ": the ledger's proof does not verify against vault2's root"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestV2Claim(t)
			c.setup(f)
			events := f.claim(t)
			f.requireFailedOnly(t, events, 1, 2, c.want)
			if events[0].message != c.want {
				t.Fatalf("message %q, want %q", events[0].message, c.want)
			}
			if calls := f.chain.claimCalls(); len(calls) != 0 {
				t.Fatalf("an account read from a malformed answer was preflighted: %+v", calls)
			}
			f.requireClaimable(t)
			if _, err := f.engine(t).unsignedTxs(context.Background()); err == nil || err.Error() != c.want {
				t.Fatalf("unsigned transactions: %v", err)
			}
		})
	}
}

// APPS-SPEC "Vault2Address": without it, or without the chain, v2 claims are
// chain_not_configured; a coldkey that is not a Bittensor address is refused.
func TestSnLedgerClaimNotConfigured(t *testing.T) {
	f := newTestV2Claim(t)
	for _, c := range []struct {
		name   string
		mutate func(settings *SnChainSettings) *SnChainSettings
		want   string
	}{
		{"no settings", func(*SnChainSettings) *SnChainSettings { return nil }, "nil chain settings"},
		{"no rpc", func(s *SnChainSettings) *SnChainSettings { s.ClearRpcUrls(); return s }, "no rpc urls"},
		{"no chain id", func(s *SnChainSettings) *SnChainSettings { s.ChainId = 0; return s }, "chain id not set"},
		{"no vault2", func(s *SnChainSettings) *SnChainSettings { s.Vault2Address = ""; return s }, "vault2 address: not set"},
		{"the zero vault2", func(s *SnChainSettings) *SnChainSettings { s.Vault2Address = "0x" + strings.Repeat("00", 20); return s }, "vault2 address: the zero address"},
		{"a malformed vault2", func(s *SnChainSettings) *SnChainSettings { s.Vault2Address = "0x1234"; return s }, "vault2 address: address must be 20 bytes, got 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			settings := c.mutate(f.settings.Copy())
			want := SnErrorCodeChainNotConfigured + ": " + c.want
			if _, snErr := newSnLedgerClaimEngine(settings, f.aliceSs58, "", nil); snErr == nil || snErr.Code+": "+snErr.Message != want {
				t.Fatalf("engine: %+v, want %q", snErr, want)
			}
			if txs, err := SnLedgerClaimTransactionsFor(settings, f.aliceSs58); txs != nil || err == nil || err.Error() != want {
				t.Fatalf("transactions for: %v", err)
			}
		})
	}
	if _, snErr := newSnLedgerClaimEngine(f.settings, "not an address", "", nil); snErr == nil || snErr.Code != SnErrorCodeInvalidAddress {
		t.Fatalf("an invalid coldkey: %+v", snErr)
	}
	if len(f.chain.methods()) != 0 || len(f.ledger.takeRequests()) != 0 {
		t.Fatal("an unconfigured claim read the chain or the ledger")
	}
}

func testClaimItems(items ...*SnLedgerClaimItem) *SnLedgerClaimItemList {
	list := NewSnLedgerClaimItemList()
	list.addAll(items...)
	return list
}

// CL-4, APPS-SPEC claim rules 1 and 2: the claims for an external signer, one
// per account with something to claim, in the ledger's order: to vault2,
// value 0, the claim calldata, the chain id, the root index, the amount and
// the gas limit to sign with, snLedgerClaimGasFloor, 2,600,000: the signer
// does not size the claim by an estimate, which follows vault2's
// staking-hotkey list. Each is preflighted without a sender, and one the vault
// refuses is left out.
func TestSnLedgerClaimTransactionsForExternalSigners(t *testing.T) {
	f := newTestV2Claim(t)
	pool2 := f.addPool2(t)
	f.answer(t, testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid), pool2)
	txs, err := SnLedgerClaimTransactionsFor(f.settings, " "+f.aliceSs58+" ")
	if err != nil {
		t.Fatal(err)
	}
	pool2Data, _ := evm.PackLedgerClaim(2, 0, 0, f.alice, big.NewInt(7_000_000_000), []merkle.LedgerNode{})
	want := []*SnLedgerUnsignedTx{
		{NoId: 1, Index: 2, RootIndex: 1, ChainId: SnChainIdTestnet, To: testVault2, Data: "0x" + hex.EncodeToString(f.calldata(t, 1, testV2Cumulative, f.proofs[2])), Value: "0", AmountRao: testV2Cumulative - testV2Paid, Gas: 2_600_000,
			Vault: testVault2, Items: testClaimItems(&SnLedgerClaimItem{NoId: 1, Index: 2, RootIndex: 1, Kind: SnLedgerPoolKindPool, Label: "Pool 1", AmountRao: testV2Cumulative - testV2Paid})},
		{NoId: 2, Index: 0, RootIndex: 0, ChainId: SnChainIdTestnet, To: testVault2, Data: "0x" + hex.EncodeToString(pool2Data), Value: "0", AmountRao: 7_000_000_000, Gas: 2_600_000,
			Vault: testVault2, Items: testClaimItems(&SnLedgerClaimItem{NoId: 2, Index: 0, RootIndex: 0, Kind: SnLedgerPoolKindPool, Label: "Pool 2", AmountRao: 7_000_000_000})},
	}
	if got := txs.getAll(); !reflect.DeepEqual(got, want) {
		gotJson, _ := json.Marshal(got)
		wantJson, _ := json.Marshal(want)
		t.Fatalf("transactions\n%s\nwant\n%s", gotJson, wantJson)
	}
	if calls := f.chain.claimCalls(); len(calls) != 2 || calls[0].from != "" || calls[1].from != "" || calls[0].method != "eth_call" || calls[1].method != "eth_call" {
		t.Fatalf("preflights %+v", calls)
	}
	if requests := f.ledger.takeRequests(); len(requests) != 1 || requests[0] != "GET /sn/ledger/account?coldkey="+f.aliceSs58+"&partial=true " {
		t.Fatalf("ledger requests %q", requests)
	}
	if len(f.chain.sentTxs()) != 0 {
		t.Fatal("building the transactions sent one")
	}
	// the json the apps read
	raw, _ := json.Marshal(txs.Get(1))
	if string(raw) != `{"no_id":2,"index":0,"root_index":0,"chain_id":945,"to":"`+testVault2+`","data":"0x`+hex.EncodeToString(pool2Data)+`","value":"0","amount_rao":7000000000,"gas":2600000,"vault":"`+testVault2+`","batch":false,"items":[{"no_id":2,"index":0,"root_index":0,"kind":"pool","label":"Pool 2","amount_rao":7000000000}]}` {
		t.Fatalf("json %s", raw)
	}

	// pool 2, first in the ledger, is paid by a third party at its preflight:
	// pool 1's claim alone
	f.answer(t, pool2, testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid))
	f.chain.beforeClaimCall = func() { f.chain.setClaimed(2, 0, 7_000_000_000) }
	txs, err = f.engine(t).unsignedTxs(context.Background())
	if err != nil || txs.Len() != 1 || txs.Get(0).NoId != 1 {
		t.Fatalf("transactions %+v, %v", txs, err)
	}
}

// APPS-SPEC SnLedgerClaim: two accounts are claimed in turn, each with its
// own transaction and nonce, the largest first (pool 2's 7 α before pool 1's
// 0.023 α, though pool 1 is first in the ledger), then Done.
func TestSnLedgerClaimTwoPoolsInTurn(t *testing.T) {
	f := newTestV2Claim(t)
	f.answer(t, testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, f.proofs[2], testV2Paid), f.addPool2(t))
	events := f.claim(t)
	sent := f.chain.sentTxs()
	if len(events) != 4 || len(sent) != 2 {
		t.Fatalf("events %+v", events)
	}
	want := []testLedgerClaimEvent{
		{kind: "sent", noId: 2, index: 0, txHash: events[0].txHash},
		{kind: "confirmed", noId: 2, index: 0, txHash: events[0].txHash, amount: 7_000_000_000},
		{kind: "sent", noId: 1, index: 2, txHash: events[2].txHash},
		{kind: "confirmed", noId: 1, index: 2, txHash: events[2].txHash, amount: testV2Cumulative - testV2Paid},
	}
	if !reflect.DeepEqual(events, want) || sent[0].nonce != 5 || sent[1].nonce != 6 || events[0].txHash == events[2].txHash {
		t.Fatalf("events %+v, nonces %d %d", events, sent[0].nonce, sent[1].nonce)
	}
}

// APPS-SPEC SnLedgerClaim and SnLedgerClaimTransactions on a device: a
// connected wallet is required, the gas key needs local state, and with both
// the claim is signed with the device gas key and read from the device's
// settings and artifact host, then Done.
func TestSnLedgerClaimOnDevices(t *testing.T) {
	f := newTestV2Claim(t)
	space, localState := testingLogoutCauseSpace(t, f.settings.ArtifactBaseUrl)
	settings := f.settings.Copy()
	settings.ArtifactBaseUrl = ""
	if err := localState.SetSnChainSettings(settings); err != nil {
		t.Fatal(err)
	}
	ctx, api := newTestApiForURL(t, f.settings.ArtifactBaseUrl)
	device := &snDevice{ctx: ctx, networkSpace: space, api: func() *Api { return api }, clientId: connect.NewId(), state: newDeviceSn()}

	callback := newRecordingLedgerClaimCallback()
	device.SnLedgerClaim(callback)
	if events := callback.wait(t); len(events) != 2 || events[0].kind != "failed" || events[0].noId != 0 || !strings.HasPrefix(events[0].message, SnErrorCodeConnectWalletFirst+": ") || events[1].kind != "done" {
		t.Fatalf("without a wallet: %+v", events)
	}
	if _, err := device.SnLedgerClaimTransactions(); err == nil || !strings.HasPrefix(err.Error(), SnErrorCodeConnectWalletFirst+": ") {
		t.Fatalf("transactions without a wallet: %v", err)
	}
	if _, err := device.SnLedgerClaimTransactionsForPayer(testPayer); err == nil || !strings.HasPrefix(err.Error(), SnErrorCodeConnectWalletFirst+": ") {
		t.Fatalf("a payer's transactions without a wallet: %v", err)
	}

	device.setSnWallet(&SnWallet{ColdkeySs58: f.aliceSs58})
	if _, err := device.SnLedgerClaimTransactionsForPayer("0x12"); err == nil || !strings.HasPrefix(err.Error(), SnErrorCodeInvalidAddress+": ") {
		t.Fatalf("a payer that is not an address: %v", err)
	}
	// an external wallet on the device: its one account's claim, which the
	// wallet's 1 TAO pays for
	paid, err := device.SnLedgerClaimTransactionsForPayer(testPayer)
	if err != nil || paid.Transactions.Len() != 1 || paid.Transactions.Get(0).NoId != 1 || paid.StillClaimable.Len() != 0 || paid.NeedsGas || paid.PayerAddress != strings.ToLower(testPayer) {
		t.Fatalf("a payer's transactions %+v, %v", paid, err)
	}
	f.ledger.takeRequests()
	txs, err := device.SnLedgerClaimTransactions()
	if err != nil || txs.Len() != 1 || txs.Get(0).AmountRao != testV2Cumulative-testV2Paid || txs.Get(0).Gas != 2_600_000 {
		t.Fatalf("transactions %+v, %v", txs, err)
	}
	callback = newRecordingLedgerClaimCallback()
	device.SnLedgerClaim(callback)
	events := callback.wait(t)
	if len(events) != 3 || events[0].kind != "sent" || events[1].kind != "confirmed" || events[1].amount != testV2Cumulative-testV2Paid || events[2].kind != "done" {
		t.Fatalf("events %+v", events)
	}
	gasKey, _ := evm.ParseAddress(device.GetSnGasKey().Address)
	if sent := f.chain.sentTxs(); len(sent) != 1 || sent[0].from != gasKey {
		t.Fatalf("sent %+v, want from the device gas key %x", sent, gasKey)
	}
	if requests := f.ledger.takeRequests(); len(requests) != 2 {
		t.Fatalf("ledger requests %q", requests)
	}

	// settings with vault2 but no local state for the gas key
	bare := &snDevice{ctx: ctx, networkSpace: &NetworkSpace{values: NetworkSpaceValues{SnChain: f.settings}}, api: func() *Api { return api }, clientId: connect.NewId(), state: newDeviceSn()}
	bare.setSnWallet(&SnWallet{ColdkeySs58: f.aliceSs58})
	callback = newRecordingLedgerClaimCallback()
	bare.SnLedgerClaim(callback)
	if events := callback.wait(t); len(events) != 2 || events[0].message != SnErrorCodeLocalState+": "+SnErrorCodeLocalState || events[1].kind != "done" {
		t.Fatalf("without local state: %+v", events)
	}
}

// APPS-SPEC SnLedgerClaim on both devices: DeviceLocal asks for a wallet, and
// the app-side DeviceRemote claims while its tunnel process is down.
func TestSnLedgerClaimOnBothDevices(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceSettings := DefaultDeviceLocalSettings()
	deviceSettings.DisableLogging = true
	deviceSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), deviceSettings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	callback := newRecordingLedgerClaimCallback()
	deviceLocal.SnLedgerClaim(callback)
	if events := callback.wait(t); len(events) != 2 || !strings.HasPrefix(events[0].message, SnErrorCodeConnectWalletFirst+": ") {
		t.Fatalf("device local without a wallet: %+v", events)
	}
	if _, err := deviceLocal.SnLedgerClaimTransactions(); err == nil || !strings.HasPrefix(err.Error(), SnErrorCodeConnectWalletFirst+": ") {
		t.Fatalf("device local transactions without a wallet: %v", err)
	}

	f := newTestV2Claim(t)
	server := httptest.NewServer(testApiHandler(f.ledger))
	defer server.Close()
	space, localState := testingLogoutCauseSpace(t, server.URL)
	settings := f.settings.Copy()
	settings.ArtifactBaseUrl = ""
	if err := localState.SetSnChainSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetSnWallet(&SnWallet{ColdkeySs58: f.aliceSs58}); err != nil {
		t.Fatal(err)
	}
	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, space, "")
	if txs, err := deviceRemote.SnLedgerClaimTransactions(); err != nil || txs.Len() != 1 {
		t.Fatalf("device remote transactions %+v, %v", txs, err)
	}
	callback = newRecordingLedgerClaimCallback()
	deviceRemote.SnLedgerClaim(callback)
	if events := callback.wait(t); len(events) != 3 || events[1].kind != "confirmed" || events[1].amount != testV2Cumulative-testV2Paid {
		t.Fatalf("device remote: %+v", events)
	}
}
