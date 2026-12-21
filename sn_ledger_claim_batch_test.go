package sdk

// Claims of every pool of a coldkey (sn CAPTURETHEFLAG.md §10): two or more
// accounts in one STClaimBatcher transaction (VERSION2-FINAL.md §10.2), one
// alone as before, a pool whose ledger could not be read reported without
// hiding the others, and no account in two transactions unless a mined batch
// provably did not attempt it.

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

const testCtfCumulative = int64(48_025_660)

func (self *testV2Claim) pool1Entry() map[string]any {
	return testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, self.proofs[2], testV2Paid)
}

// The least gas limit at which the fake's batcher attempts both of alice's
// accounts: its overhead and the first claim, then the second's cap, 1/63 of it
// and the bookkeeping, at the 2,600,000 cap.
const testBatchLeastGas = uint64(60_000 + 195_000 + 2_600_000 + 2_600_000/63 + 20_000)

func indexOf(values []string, value string) int {
	for i, v := range values {
		if v == value {
			return i
		}
	}
	return -1
}

// testBatchReceipt is a mined batch's receipt as JSON-RPC gives it.
func testBatchReceipt(status any, logs ...map[string]any) string {
	receipt := map[string]any{"status": status, "logs": logs}
	raw, _ := json.Marshal(receipt)
	return string(raw)
}

func testBatcherLog(topic [32]byte, words ...string) map[string]any {
	return map[string]any{"address": testBatcher, "topics": []string{"0x" + hex.EncodeToString(topic[:])}, "data": "0x" + strings.Join(words, "")}
}

func testWord(v int64) string {
	return strings.TrimPrefix(testWordHex(big.NewInt(v)), "0x")
}

// The batcher is in the settings' json beside vault2, pinned on mainnet to the
// release batcher and empty on testnet, overlaid by Merge and read from the
// network space's sn_chain values.
func TestSnChainSettingsClaimBatcherAddress(t *testing.T) {
	if DefaultSnChainSettings().ClaimBatcherAddress != "0x14174e7c5671ce1499aef9c68d74bebffa58c41a" || SnTestnetChainSettings().ClaimBatcherAddress != "" {
		t.Fatal("the mainnet batcher pin or the empty testnet default differs from the release")
	}
	settings := SnTestnetChainSettings()
	settings.ClaimBatcherAddress = testBatcher
	raw, err := json.Marshal(settings)
	if err != nil || !strings.Contains(string(raw), `"vault2_address":"","claim_batcher_address":"`+testBatcher+`"`) {
		t.Fatalf("json %s, %v", raw, err)
	}
	var back SnChainSettings
	if err := json.Unmarshal(raw, &back); err != nil || back.ClaimBatcherAddress != testBatcher {
		t.Fatalf("round trip %+v, %v", back, err)
	}
	if merged := DefaultSnChainSettings().Merge(settings); merged.ClaimBatcherAddress != testBatcher {
		t.Fatalf("merged %+v", merged)
	}
	if kept := DefaultSnChainSettings().Merge(NewSnChainSettings()); kept.ClaimBatcherAddress != "0x14174e7c5671ce1499aef9c68d74bebffa58c41a" {
		t.Fatal("an empty override cleared the batcher")
	}
	var values NetworkSpaceValues
	if err := json.Unmarshal([]byte(`{"sn_chain":{"claim_batcher_address":"`+testBatcher+`"}}`), &values); err != nil {
		t.Fatal(err)
	}
	device := &snDevice{networkSpace: &NetworkSpace{values: values}, state: newDeviceSn()}
	if got := device.GetSnChainSettings(); got.ClaimBatcherAddress != testBatcher {
		t.Fatalf("network space settings %+v", got)
	}
}
