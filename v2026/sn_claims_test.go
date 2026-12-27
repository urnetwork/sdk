package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	secp "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026/sn/evm"
	"github.com/urnetwork/sdk/v2026/sn/merkle"
	"github.com/urnetwork/sdk/v2026/sn/ss58"
)

// A payout artifact shaped like sn/payoutartifact's canonical json: the
// unsigned bytes are the same document with signer/content_hash/signature
// zeroed, and the content hash covers them.
type testArtifact struct {
	Schema          string             `json:"schema"`
	DeploymentID    string             `json:"deployment_id"`
	ChainID         uint64             `json:"chain_id"`
	Netuid          uint16             `json:"netuid"`
	Coordinator     string             `json:"coordinator"`
	SettlementVault string             `json:"settlement_vault"`
	Epoch           uint64             `json:"epoch"`
	NoID            uint64             `json:"no_id"`
	Start           map[string]any     `json:"start"`
	Providers       []map[string]any   `json:"providers"`
	Leaves          []testArtifactLeaf `json:"leaves"`
	PayoutRoot      [32]byte           `json:"payout_root"`
	SharesTotalBPS  uint64             `json:"shares_total_bps"`
	CreatedAt       string             `json:"created_at"`
	Signer          string             `json:"signer"`
	ContentHash     string             `json:"content_hash"`
	Signature       string             `json:"signature"`
}

type testArtifactLeaf struct {
	Index    uint64     `json:"index"`
	ClientID [16]byte   `json:"allocation_client_id"`
	Coldkey  [32]byte   `json:"coldkey"`
	ShareBPS uint64     `json:"share_bps"`
	Proof    [][32]byte `json:"proof"`
}

func buildTestArtifact(t *testing.T, epoch, noId uint64, coldkeys [][32]byte, shares []uint64) (raw []byte, contentHash [32]byte, root [32]byte) {
	t.Helper()
	leaves := make([]merkle.Leaf, len(coldkeys))
	for i := range coldkeys {
		leaves[i] = merkle.PayoutLeaf(coldkeys[i], new(big.Int).SetUint64(shares[i]))
	}
	tree, err := merkle.NewTree(leaves)
	if err != nil {
		t.Fatal(err)
	}
	root = tree.Root()
	artifact := testArtifact{
		Schema: "urnetwork-payout-artifact-v1", DeploymentID: "test", ChainID: 945, Netuid: 25,
		Coordinator: "0x1111111111111111111111111111111111111111", SettlementVault: "0x2222222222222222222222222222222222222222",
		Epoch: epoch, NoID: noId,
		Start:      map[string]any{"number": 1, "hash": "0xab"},
		Providers:  []map[string]any{{"client_id": []int{1, 2}, "signer": "nested-not-top-level"}},
		PayoutRoot: root, SharesTotalBPS: 10000, CreatedAt: "2026-09-02T00:00:00Z",
	}
	for i := range coldkeys {
		proof, err := tree.Proof(leaves[i])
		if err != nil {
			t.Fatal(err)
		}
		artifact.Leaves = append(artifact.Leaves, testArtifactLeaf{Index: uint64(i), Coldkey: coldkeys[i], ShareBPS: shares[i], Proof: proof})
	}
	unsigned := artifact
	unsigned.Signer = "0x0000000000000000000000000000000000000000"
	unsignedBytes, err := json.Marshal(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	contentHash = sha256.Sum256(unsignedBytes)
	artifact.Signer = "0x9d8a62f656a8d1615c1294fd71e9cfb3e4855a4f"
	artifact.ContentHash = "sha256:" + hex.EncodeToString(contentHash[:])
	artifact.Signature = "0x" + strings.Repeat("ab", 65)
	raw, err = json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	return raw, contentHash, root
}

func testColdkey(seed byte) [32]byte {
	var k [32]byte
	for i := range k {
		k[i] = seed + byte(i)
	}
	return k
}

func TestArtifactUnsignedBytesAndParse(t *testing.T) {
	alice := testColdkey(1)
	bob := testColdkey(0x40)
	raw, contentHash, root := buildTestArtifact(t, 7, 3, [][32]byte{alice, bob}, []uint64{1234, 8766})

	unsigned, err := snArtifactUnsignedBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(unsigned); sum != contentHash {
		t.Fatalf("unsigned bytes hash mismatch\n%s", unsigned)
	}
	artifact, err := snParsePayoutArtifact(raw, contentHash, 7, big.NewInt(3), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifact.Leaves) != 2 || artifact.Leaves[0].Coldkey != alice || artifact.Leaves[0].ShareBPS != 1234 {
		t.Fatalf("leaves %+v", artifact.Leaves)
	}
	if !merkle.Verify(root, merkle.PayoutLeaf(alice, big.NewInt(1234)), artifact.Leaves[0].Proof) {
		t.Fatal("proof from the parsed artifact does not verify")
	}
	// trailing newline tolerated
	if _, err := snParsePayoutArtifact(append(raw, '\n'), contentHash, 7, big.NewInt(3), root); err != nil {
		t.Fatal(err)
	}
	// tampering is caught by the chain hash
	tampered := bytes.Replace(raw, []byte(`"share_bps":1234`), []byte(`"share_bps":9999`), 1)
	if _, err := snParsePayoutArtifact(tampered, contentHash, 7, big.NewInt(3), root); err == nil {
		t.Fatal("tampered artifact accepted")
	}
	// wrong epoch / operator / root
	if _, err := snParsePayoutArtifact(raw, contentHash, 8, big.NewInt(3), root); err == nil {
		t.Fatal("wrong epoch accepted")
	}
	if _, err := snParsePayoutArtifact(raw, contentHash, 7, big.NewInt(4), root); err == nil {
		t.Fatal("wrong operator accepted")
	}
	var otherRoot [32]byte
	otherRoot[0] = 1
	if _, err := snParsePayoutArtifact(raw, contentHash, 7, big.NewInt(3), otherRoot); err == nil {
		t.Fatal("wrong root accepted")
	}
	// missing fields
	if _, err := snArtifactUnsignedBytes([]byte(`{"epoch":1}`)); err == nil {
		t.Fatal("artifact without signature fields accepted")
	}
	if _, err := snArtifactUnsignedBytes([]byte(`[1]`)); err == nil {
		t.Fatal("non-object accepted")
	}
}

// fakeChain answers the JSON-RPC calls the claims engine makes.
type fakeChain struct {
	t            *testing.T
	block        uint64
	currentEpoch int64
	vault        [20]byte
	coordinator  [20]byte
	entitlements map[int64]*evm.Entitlement
	claimed      map[string]bool
	sent         [][]byte
	receipts     map[string]bool
	// the coordinator's epoch clock; policyAt reverts while policy is nil
	epochStart uint64
	policy     []uint64
	// the head block's unix time
	headTime uint64
	// eth_estimateGas's answer, 100,000 when 0, and the gas key's balance, 1
	// TAO when nil
	estimate uint64
	balance  *big.Int
	// vault2's pools by id: pools(noId) answers an unregistered pool for an id
	// it lacks, and while vault2Pools is nil the empty return of an address
	// without code
	vault2      [20]byte
	vault2Pools map[uint64]*fakeVault2Pool
	// the epochs entitlement(epoch, noId) was read for, in order
	entitlementEpochs []int64
}

// vault2's ISTSettlementVault2.Pool, which pools(noId) returns as the static
// (hotkey, firstEpoch, registered) tuple.
type fakeVault2Pool struct {
	hotkey     [32]byte
	firstEpoch uint64
	registered bool
}

func (self *fakeChain) handle(method string, params []json.RawMessage) (any, *evm.RpcError) {
	switch method {
	case "eth_blockNumber":
		return evm.HexQuantity(new(big.Int).SetUint64(self.block)), nil
	case "eth_chainId":
		return "0x3b1", nil
	case "eth_gasPrice":
		return "0x3b9aca00", nil
	case "eth_getBalance":
		if self.balance != nil {
			return evm.HexQuantity(self.balance), nil
		}
		return "0xde0b6b3a7640000", nil // 1 TAO
	case "eth_getTransactionCount":
		return "0x5", nil
	case "eth_estimateGas":
		if self.estimate != 0 {
			return evm.HexQuantity(new(big.Int).SetUint64(self.estimate)), nil
		}
		return "0x186a0", nil
	case "eth_getBlockByNumber":
		return map[string]any{
			"number":    evm.HexQuantity(new(big.Int).SetUint64(self.block)),
			"timestamp": evm.HexQuantity(new(big.Int).SetUint64(self.headTime)),
		}, nil
	case "eth_sendRawTransaction":
		var raw string
		json.Unmarshal(params[0], &raw)
		b, _ := evm.ParseHexBytes(raw)
		self.sent = append(self.sent, b)
		h := evm.Keccak256(b)
		hash := "0x" + hex.EncodeToString(h[:])
		self.receipts[hash] = true
		return hash, nil
	case "eth_getTransactionReceipt":
		var hash string
		json.Unmarshal(params[0], &hash)
		if !self.receipts[hash] {
			return nil, nil
		}
		return map[string]any{"transactionHash": hash, "status": "0x1", "blockNumber": "0x10", "gasUsed": "0x5208"}, nil
	case "eth_call":
		var msg struct {
			To   string `json:"to"`
			Data string `json:"data"`
		}
		json.Unmarshal(params[0], &msg)
		data, _ := evm.ParseHexBytes(msg.Data)
		to, _ := evm.ParseAddress(msg.To)
		sel := hex.EncodeToString(data[:4])
		entitlementSel := evm.Selector("entitlement(uint256,uint256)")
		leafClaimedSel := evm.Selector("leafClaimed(uint256,bytes32)")
		epochStartBlockSel := evm.Selector("epochStartBlock(uint256)")
		policyAtSel := evm.Selector("policyAt(uint256)")
		poolsSel := evm.Selector("pools(uint256)")
		switch {
		case to == self.vault2 && self.vault2 != ([20]byte{}) && sel == hex.EncodeToString(poolsSel[:]):
			if self.vault2Pools == nil {
				return "0x", nil
			}
			pool := self.vault2Pools[new(big.Int).SetBytes(data[4:36]).Uint64()]
			if pool == nil {
				pool = &fakeVault2Pool{}
			}
			registered := big.NewInt(0)
			if pool.registered {
				registered = big.NewInt(1)
			}
			var out []byte
			out = append(out, pool.hotkey[:]...)
			for _, v := range []*big.Int{new(big.Int).SetUint64(pool.firstEpoch), registered} {
				w, _ := evm.UintWord(v)
				out = append(out, w[:]...)
			}
			return "0x" + hex.EncodeToString(out), nil
		case to == self.coordinator && sel == hex.EncodeToString(evm.PackCurrentEpoch()):
			w, _ := evm.UintWord(big.NewInt(self.currentEpoch))
			return "0x" + hex.EncodeToString(w[:]), nil
		case to == self.coordinator && sel == hex.EncodeToString(epochStartBlockSel[:]) && self.policy != nil:
			w, _ := evm.UintWord(new(big.Int).SetUint64(self.epochStart))
			return "0x" + hex.EncodeToString(w[:]), nil
		case to == self.coordinator && sel == hex.EncodeToString(policyAtSel[:]) && self.policy != nil:
			// the PolicySnapshot tuple: the policy hash, then effectiveEpoch,
			// effectiveBlock, epochBlocks, rootCommitWindowBlocks,
			// finalizeOffsetBlocks, closeGraceBlocks, claimTTLEpochs,
			// claimGraceEpochs, maximumBindingValidityEpochs,
			// commitmentMaxAgeBlocks and the two deposit caps
			out := make([]byte, 32, 13*32)
			for len(out) < 13*32 {
				v := uint64(0)
				if i := len(out)/32 - 1; i < len(self.policy) {
					v = self.policy[i]
				}
				w, _ := evm.UintWord(new(big.Int).SetUint64(v))
				out = append(out, w[:]...)
			}
			return "0x" + hex.EncodeToString(out), nil
		case to == self.vault && sel == hex.EncodeToString(entitlementSel[:]):
			epoch := new(big.Int).SetBytes(data[4:36]).Int64()
			self.entitlementEpochs = append(self.entitlementEpochs, epoch)
			ent := self.entitlements[epoch]
			if ent == nil {
				ent = &evm.Entitlement{Funded: big.NewInt(0), Total: big.NewInt(0), Claimed: big.NewInt(0)}
			}
			var out []byte
			out = append(out, ent.PayoutRoot[:]...)
			out = append(out, ent.ArtifactHash[:]...)
			for _, v := range []*big.Int{ent.Funded, ent.Total, ent.Claimed, new(big.Int).SetUint64(ent.ExpiryBlock), big.NewInt(int64(ent.Status))} {
				w, _ := evm.UintWord(v)
				out = append(out, w[:]...)
			}
			return "0x" + hex.EncodeToString(out), nil
		case to == self.vault && sel == hex.EncodeToString(leafClaimedSel[:]):
			key := hex.EncodeToString(data[4:68])
			w, _ := evm.UintWord(big.NewInt(0))
			if self.claimed[key] {
				w[31] = 1
			}
			return "0x" + hex.EncodeToString(w[:]), nil
		}
		return nil, &evm.RpcError{Code: 3, Message: "execution reverted"}
	}
	return nil, &evm.RpcError{Code: -32601, Message: "method not found: " + method}
}

func (self *fakeChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := readAllBody(r)
	type req struct {
		Id     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	respond := func(rq req) map[string]any {
		result, rpcErr := self.handle(rq.Method, rq.Params)
		res := map[string]any{"jsonrpc": "2.0", "id": rq.Id}
		if rpcErr != nil {
			res["error"] = map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
		} else {
			res["result"] = result
		}
		return res
	}
	w.Header().Set("Content-Type", "application/json")
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		var reqs []req
		json.Unmarshal(body, &reqs)
		out := []map[string]any{}
		for _, rq := range reqs {
			out = append(out, respond(rq))
		}
		json.NewEncoder(w).Encode(out)
		return
	}
	var rq req
	json.Unmarshal(body, &rq)
	json.NewEncoder(w).Encode(respond(rq))
}

func readAllBody(r *http.Request) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(r.Body)
	return buf.Bytes(), err
}

func TestClaimsEngineEndToEnd(t *testing.T) {
	alice := testColdkey(1)
	bob := testColdkey(0x40)
	aliceSs58, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	raw7, hash7, root7 := buildTestArtifact(t, 7, 3, [][32]byte{alice, bob}, []uint64{1234, 8766})
	raw6, hash6, root6 := buildTestArtifact(t, 6, 3, [][32]byte{bob}, []uint64{10000})
	raw5, hash5, root5 := buildTestArtifact(t, 5, 3, [][32]byte{alice}, []uint64{5000})

	artifacts := map[string][]byte{
		hex.EncodeToString(hash7[:]): raw7,
		hex.EncodeToString(hash6[:]): raw6,
		hex.EncodeToString(hash5[:]): raw5,
	}
	artifactServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sn/artifact" {
			http.NotFound(w, r)
			return
		}
		hash := strings.TrimPrefix(r.URL.Query().Get("hash"), "sha256:")
		raw, ok := artifacts[hash]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw)
	}))
	defer artifactServer.Close()

	vault, _ := evm.ParseAddress("0x2222222222222222222222222222222222222222")
	coordinator, _ := evm.ParseAddress("0x1111111111111111111111111111111111111111")
	claimKey5, _ := evm.ClaimKey(big.NewInt(3), alice)
	chain := &fakeChain{
		t: t, block: 1000, currentEpoch: 9, vault: vault, coordinator: coordinator,
		entitlements: map[int64]*evm.Entitlement{
			7: {PayoutRoot: root7, ArtifactHash: hash7, Funded: big.NewInt(1_000_000_000), Total: big.NewInt(1_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
			6: {PayoutRoot: root6, ArtifactHash: hash6, Funded: big.NewInt(1), Total: big.NewInt(1), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
			5: {PayoutRoot: root5, ArtifactHash: hash5, Funded: big.NewInt(2_000_000_000), Total: big.NewInt(2_000_000_000), Claimed: big.NewInt(1_000_000_000), ExpiryBlock: 5000, Status: evm.StatusFinalized},
			4: {Funded: big.NewInt(1), Total: big.NewInt(1), Claimed: big.NewInt(0), ExpiryBlock: 900, Status: evm.StatusCarried},
			8: {Funded: big.NewInt(1), Total: big.NewInt(1), Claimed: big.NewInt(0), Status: evm.StatusFunded},
		},
		claimed:  map[string]bool{fmt.Sprintf("%064x%s", 5, hex.EncodeToString(claimKey5[:])): true},
		receipts: map[string]bool{},
		// epoch 9 started at block 950 under the mainnet windows; the head
		// (block 1000) is at 2026-10-06T00:00:00Z
		epochStart: 950,
		// the mainnet reference policy (sn/mainnet/MAINNET.md): 50,400-block
		// epochs, 1,200 root commit, 14,400 finalize, 120 close grace, 8 claim
		// epochs plus 1 grace epoch
		policy:   []uint64{0, 0, 50_400, 1_200, 14_400, 120, 8, 1, 12, 300},
		headTime: 1_791_244_800,
	}
	chainServer := httptest.NewServer(chain)
	defer chainServer.Close()

	settings := SnTestnetChainSettings()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.VaultAddress = "0x2222222222222222222222222222222222222222"
	settings.CoordinatorAddress = "0x1111111111111111111111111111111111111111"
	settings.NoId = "3"
	settings.ArtifactBaseUrl = artifactServer.URL
	if !settings.IsConfigured() {
		t.Fatal("settings not configured")
	}

	engine, snErr := newSnClaimEngine(settings, aliceSs58, "", nil, nil, nil)
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	result := engine.claims(context.Background(), 0)
	if result.Error != nil {
		t.Fatalf("claims error: %+v", result.Error)
	}
	if result.CurrentEpoch != 9 || result.BlockNumber != 1000 {
		t.Fatalf("head %+v", result)
	}
	byEpoch := map[int64]*SnEpochClaim{}
	for _, claim := range result.Claims.values {
		byEpoch[claim.Epoch] = claim
	}
	// newest first
	if result.Claims.Len() < 2 || result.Claims.Get(0).Epoch < result.Claims.Get(1).Epoch {
		t.Fatalf("claims not newest first: %+v", result.Claims.values)
	}
	if c := byEpoch[7]; c == nil || c.Status != SnClaimStatusClaimable || c.ShareBps != 1234 || c.AmountRao != 123_400_000 {
		t.Fatalf("epoch 7: %+v", c)
	}
	if c := byEpoch[5]; c == nil || c.Status != SnClaimStatusClaimed || c.AmountRao != 1_000_000_000 {
		t.Fatalf("epoch 5: %+v", c)
	}
	if c := byEpoch[6]; c != nil {
		t.Fatalf("epoch 6 has no share for alice but was listed: %+v", c)
	}
	if c := byEpoch[8]; c == nil || c.Status != SnClaimStatusOpen {
		t.Fatalf("epoch 8: %+v", c)
	}
	if c := byEpoch[9]; c == nil || c.Status != SnClaimStatusOpen {
		t.Fatalf("epoch 9 (current, unset): %+v", c)
	}
	if c := byEpoch[4]; c != nil {
		t.Fatalf("old carried epoch listed: %+v", c)
	}
	if result.TotalClaimableRao != 123_400_000 {
		t.Fatalf("total claimable %d", result.TotalClaimableRao)
	}
	// the current epoch's schedule from the coordinator's policy
	wantSchedule := SnEpochSchedule{
		Epoch:                 9,
		EpochBlocks:           50_400,
		ClaimOpenOffsetBlocks: 14_400,
		ClaimTtlEpochs:        8,
		ClaimGraceEpochs:      1,
		EndBlock:              51_350,
		ClaimOpenBlock:        65_750,
		ExpiryBlock:           504_949,
		HeadBlock:             1000,
		HeadMillis:            1_791_244_800_000,
		EndMillis:             1_791_244_800_000 + 50_350*12_000,
		ClaimOpenMillis:       1_791_244_800_000 + 64_750*12_000,
		ExpiryMillis:          1_791_244_800_000 + 503_949*12_000,
	}
	if result.Schedule == nil || *result.Schedule != wantSchedule {
		t.Fatalf("schedule %+v, want %+v", result.Schedule, wantSchedule)
	}

	// unsigned transactions for an external signer, with the gas limit to
	// sign with: snClaimGasFloor (VERSION2-LAUNCH.md §2.6)
	epochs := NewInt64List()
	epochs.Add(7)
	epochs.Add(5)
	txs, err := engine.unsignedTxs(context.Background(), epochs.values)
	if err != nil {
		t.Fatal(err)
	}
	if txs.Len() != 1 || txs.Get(0).Epoch != 7 || txs.Get(0).ChainId != 945 || !strings.EqualFold(txs.Get(0).To, settings.VaultAddress) || txs.Get(0).Gas != 2_700_000 {
		t.Fatalf("txs %+v", txs.values)
	}
	if raw, _ := json.Marshal(txs.Get(0)); !strings.HasSuffix(string(raw), `"amount_rao":123400000,"gas":2700000}`) {
		t.Fatalf("json %s", raw)
	}
	wantData, _ := evm.PackClaim(big.NewInt(7), big.NewInt(3), alice, big.NewInt(1234), byEpoch7Proof(t, raw7))
	if txs.Get(0).Data != "0x"+hex.EncodeToString(wantData) {
		t.Fatal("calldata differs from PackClaim")
	}
	if _, err := engine.unsignedTxs(context.Background(), []int64{5}); err == nil || !strings.Contains(err.Error(), SnErrorCodeAlreadyClaimed) {
		t.Fatalf("claimed epoch built a tx: %v", err)
	}

	// send with a gas key against the fake chain, whose nonces start afresh
	key, err := evm.PrivateKeyFromHex("0x4646464646464646464646464646464646464646464646464646464646464646")
	if err != nil {
		t.Fatal(err)
	}
	forgetGasKeySends()
	cb := &recordingClaimCallback{}
	engine.send(context.Background(), key, 7, cb)
	if len(cb.failed) != 0 || len(cb.sent) != 1 || len(cb.confirmed) != 1 || cb.confirmed[0].amount != 123_400_000 {
		t.Fatalf("send: %+v", cb)
	}
	if len(chain.sent) != 1 {
		t.Fatal("no raw tx reached the chain")
	}
	// the raw tx is a legacy EIP-155 tx from the gas key carrying the claim calldata
	if !bytes.Contains(chain.sent[0], wantData) {
		t.Fatal("raw tx does not carry the claim calldata")
	}
	if engine.txHashes[7] != cb.sent[0].txHash {
		t.Fatal("tx hash not remembered")
	}
	engine.send(context.Background(), key, 5, cb)
	if len(cb.failed) != 1 || !strings.HasPrefix(cb.failed[0].message, SnErrorCodeAlreadyClaimed) {
		t.Fatalf("claimed epoch: %+v", cb.failed)
	}
}

// testV1Claim is alice's claimable share of v1 epoch 7, 1,234 basis points of
// 1 alpha, the fixture of TestClaimsEngineEndToEnd reduced to that epoch.
type testV1Claim struct {
	engine *snClaimEngine
	chain  *fakeChain
	key    *secp.PrivateKey
}

func newTestV1Claim(t *testing.T) *testV1Claim {
	t.Helper()
	alice, bob := testColdkey(1), testColdkey(0x40)
	aliceSs58, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	raw7, hash7, root7 := buildTestArtifact(t, 7, 3, [][32]byte{alice, bob}, []uint64{1234, 8766})
	artifactServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sn/artifact" || strings.TrimPrefix(r.URL.Query().Get("hash"), "sha256:") != hex.EncodeToString(hash7[:]) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw7)
	}))
	t.Cleanup(artifactServer.Close)
	vault, _ := evm.ParseAddress("0x2222222222222222222222222222222222222222")
	coordinator, _ := evm.ParseAddress("0x1111111111111111111111111111111111111111")
	chain := &fakeChain{
		t: t, block: 1000, currentEpoch: 9, vault: vault, coordinator: coordinator,
		entitlements: map[int64]*evm.Entitlement{
			7: {PayoutRoot: root7, ArtifactHash: hash7, Funded: big.NewInt(1_000_000_000), Total: big.NewInt(1_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
		},
		claimed:  map[string]bool{},
		receipts: map[string]bool{},
	}
	chainServer := httptest.NewServer(chain)
	t.Cleanup(chainServer.Close)
	settings := SnTestnetChainSettings()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.VaultAddress = "0x2222222222222222222222222222222222222222"
	settings.CoordinatorAddress = "0x1111111111111111111111111111111111111111"
	settings.NoId = "3"
	settings.ArtifactBaseUrl = artifactServer.URL
	engine, snErr := newSnClaimEngine(settings, aliceSs58, "", nil, nil, nil)
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	key, err := evm.PrivateKeyFromHex("0x4646464646464646464646464646464646464646464646464646464646464646")
	if err != nil {
		t.Fatal(err)
	}
	// the fake chain's nonces start afresh for the key other tests send with
	forgetGasKeySends()
	return &testV1Claim{engine: engine, chain: chain, key: key}
}

// send claims epoch 7 with the gas key and returns the progress and the
// transactions the chain received, decoded.
func (self *testV1Claim) send(t *testing.T) (*recordingClaimCallback, []*fakeVault2Tx) {
	t.Helper()
	callback := &recordingClaimCallback{}
	self.engine.send(context.Background(), self.key, 7, callback)
	var sent []*fakeVault2Tx
	for _, raw := range self.chain.sent {
		tx, err := decodeTestTx(raw, big.NewInt(SnChainIdTestnet))
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, tx)
	}
	return callback, sent
}

// VERSION2-LAUNCH.md §2.6, the sizing rule on 478, for v1 claims: the gas
// limit is eth_estimateGas's plus a quarter, and at least snClaimGasFloor,
// 2,700,000, however low the estimate. Below the floor the vault accepts a
// claim but defers its payment, and the estimate finds that.
func TestSnClaimGasLimitFromTheEstimate(t *testing.T) {
	for _, c := range []struct {
		name     string
		estimate uint64
		want     uint64
	}{
		// runtime 477's estimate of a later claim of an epoch, which defers
		{"a low estimate is signed at the floor", 515_668, 2_700_000},
		{"a quarter one gas short of the floor", 2_159_999, 2_700_000},
		{"a quarter that makes the floor", 2_160_000, 2_700_000},
		{"a quarter one gas above the floor", 2_160_001, 2_700_001},
		{"a high estimate is unchanged", 2_800_000, 3_500_000},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestV1Claim(t)
			f.chain.estimate = c.estimate
			callback, sent := f.send(t)
			if len(callback.failed) != 0 || len(callback.confirmed) != 1 || len(sent) != 1 || sent[0].gas != c.want {
				t.Fatalf("progress %+v, sent %+v, want a gas limit of %d", callback, sent, c.want)
			}
		})
	}
}

// VERSION2-LAUNCH.md §2.6, for v1 claims: the gas key must hold the limit the
// claim is signed with × the price, under a low estimate the floor's cost. A
// gas key that covers the estimate with its quarter, or the floor less one
// wei, is needs_gas with nothing sent; one that holds the floor × the price
// sends the claim at the floor. At the fixture's 1 gwei gas price a legacy
// claim is priced at 1.1 gwei, 0.00297 TAO at the floor.
func TestSnClaimNeedsGasAtTheFloor(t *testing.T) {
	price := big.NewInt(1_100_000_000)
	floorCost := new(big.Int).Mul(big.NewInt(2_700_000), price)
	estimateCost := new(big.Int).Mul(big.NewInt(515_668+128_917), price)
	for _, balance := range []*big.Int{estimateCost, new(big.Int).Sub(floorCost, big.NewInt(1))} {
		f := newTestV1Claim(t)
		f.chain.estimate = 515_668
		f.chain.balance = balance
		callback, sent := f.send(t)
		gasKey := snGasKeyInfo(f.key)
		want := snNeedsGasMessage(floorCost, balance, gasKey)
		if len(callback.failed) != 1 || callback.failed[0].epoch != 7 || callback.failed[0].message != want || len(callback.sent) != 0 || len(sent) != 0 {
			t.Fatalf("with %s wei: progress %+v, %d sent, want %q", balance, callback, len(sent), want)
		}
		if !strings.HasPrefix(want, SnErrorCodeNeedsGas+": this claim needs up to 0.002970 TAO of gas, the gas key "+gasKey.Address) {
			t.Fatalf("message %q", want)
		}
	}

	f := newTestV1Claim(t)
	f.chain.estimate = 515_668
	f.chain.balance = floorCost
	callback, sent := f.send(t)
	if len(callback.failed) != 0 || len(callback.confirmed) != 1 || len(sent) != 1 || sent[0].gas != 2_700_000 || sent[0].dynamic || sent[0].gasPrice.Cmp(price) != 0 {
		t.Fatalf("with exactly the floor × the price: progress %+v, sent %+v", callback, sent)
	}
}

func byEpoch7Proof(t *testing.T, raw []byte) [][32]byte {
	t.Helper()
	var artifact snPayoutArtifact
	if err := json.Unmarshal(raw, &artifact); err != nil {
		t.Fatal(err)
	}
	return artifact.Leaves[0].Proof
}

type recordingClaimCallback struct {
	sent []struct {
		epoch  int64
		txHash string
	}
	confirmed []struct {
		epoch  int64
		txHash string
		amount int64
	}
	failed []struct {
		epoch   int64
		message string
	}
	done int
}

func (self *recordingClaimCallback) Sent(epoch int64, txHash string) {
	self.sent = append(self.sent, struct {
		epoch  int64
		txHash string
	}{epoch, txHash})
}
func (self *recordingClaimCallback) Confirmed(epoch int64, txHash string, amountRao int64) {
	self.confirmed = append(self.confirmed, struct {
		epoch  int64
		txHash string
		amount int64
	}{epoch, txHash, amountRao})
}
func (self *recordingClaimCallback) Failed(epoch int64, message string) {
	self.failed = append(self.failed, struct {
		epoch   int64
		message string
	}{epoch, message})
}
func (self *recordingClaimCallback) Done() { self.done++ }

// The mainnet cadence (sn/README.md epoch lifecycle): an epoch of 50,400
// blocks, claims open 14,400 blocks (48 hours) after the close, and a share
// expires at the end of epoch e+9 (8 claim epochs plus 1 grace epoch).
func TestEpochScheduleAt(t *testing.T) {
	policy := &evm.Policy{
		EffectiveEpoch:         0,
		EffectiveBlock:         4_000_000,
		EpochBlocks:            50_400,
		RootCommitWindowBlocks: 1_200,
		FinalizeOffsetBlocks:   14_400,
		CloseGraceBlocks:       120,
		ClaimTtlEpochs:         8,
		ClaimGraceEpochs:       1,
	}
	// epoch 2 starts at 4,100,800; the head is a day into it
	headMillis := int64(1_791_244_800_000)
	schedule := snEpochScheduleAt(2, 4_100_800, policy, 4_108_000, headMillis)
	if schedule.EndBlock != 4_151_200 {
		t.Fatalf("end block %d", schedule.EndBlock)
	}
	if schedule.ClaimOpenBlock != 4_165_600 {
		t.Fatalf("claim open block %d", schedule.ClaimOpenBlock)
	}
	// the block before epoch 12 starts, the last block of epoch 11 = e+9
	if want := int64(4_000_000 + 12*50_400 - 1); schedule.ExpiryBlock != want {
		t.Fatalf("expiry block %d, want %d", schedule.ExpiryBlock, want)
	}
	if schedule.ClaimOpenOffsetBlocks != 14_400 || schedule.ClaimTtlEpochs != 8 || schedule.ClaimGraceEpochs != 1 || schedule.EpochBlocks != 50_400 {
		t.Fatalf("windows %+v", schedule)
	}
	// six days of blocks to the close, then the 48-hour finalize offset and
	// the nine-epoch claim window, at 12 s a block
	hour := int64(60 * 60 * 1000)
	day := 24 * hour
	if got := schedule.EndMillis - headMillis; got != 6*day {
		t.Fatalf("end in %d ms", got)
	}
	if got := schedule.ClaimOpenMillis - schedule.EndMillis; got != 48*hour {
		t.Fatalf("claims open %d ms after the close", got)
	}
	if got := schedule.ExpiryMillis - schedule.EndMillis; got != 9*7*day-12_000 {
		t.Fatalf("expiry %d ms after the close", got)
	}
	if schedule.HeadBlock != 4_108_000 || schedule.HeadMillis != headMillis || schedule.Epoch != 2 {
		t.Fatalf("head %+v", schedule)
	}

	// a shorter policy moves every time with it
	short := *policy
	short.EpochBlocks = 360
	short.FinalizeOffsetBlocks = 180
	short.ClaimTtlEpochs = 2
	short.ClaimGraceEpochs = 0
	schedule = snEpochScheduleAt(5, 1_800, &short, 1_800, headMillis)
	if schedule.EndBlock != 2_160 || schedule.ClaimOpenBlock != 2_340 || schedule.ExpiryBlock != 2_879 {
		t.Fatalf("short policy %+v", schedule)
	}
	if schedule.ClaimOpenMillis-schedule.EndMillis != 180*12_000 {
		t.Fatalf("short policy claim open %+v", schedule)
	}
}

// A coordinator without a readable policy leaves the claims as they were.
func TestClaimsScheduleIsBestEffort(t *testing.T) {
	alice := testColdkey(1)
	aliceSs58, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	vault, _ := evm.ParseAddress("0x2222222222222222222222222222222222222222")
	coordinator, _ := evm.ParseAddress("0x1111111111111111111111111111111111111111")
	chain := &fakeChain{
		t: t, block: 1000, currentEpoch: 9, vault: vault, coordinator: coordinator,
		entitlements: map[int64]*evm.Entitlement{},
		claimed:      map[string]bool{},
		receipts:     map[string]bool{},
		headTime:     1_791_244_800,
	}
	chainServer := httptest.NewServer(chain)
	defer chainServer.Close()

	settings := SnTestnetChainSettings()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.VaultAddress = "0x2222222222222222222222222222222222222222"
	settings.CoordinatorAddress = "0x1111111111111111111111111111111111111111"
	settings.NoId = "3"
	engine, snErr := newSnClaimEngine(settings, aliceSs58, "http://127.0.0.1:1", nil, nil, nil)
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	result := engine.claims(context.Background(), 0)
	if result.Error != nil {
		t.Fatalf("claims error: %+v", result.Error)
	}
	if result.Schedule != nil {
		t.Fatalf("schedule without a policy: %+v", result.Schedule)
	}
	if result.CurrentEpoch != 9 || result.BlockNumber != 1000 {
		t.Fatalf("head %+v", result)
	}
}

// A v1 carry sweep record (sn VERSION2-FINAL.md §16) shaped like the server's
// StV1SweepRecord, with synthetic values. It is a ledger object, served by
// /sn/ledger/object, not a payout artifact; the sweep's single-leaf v1 root
// commits its sha256 as the artifact hash.
func buildTestSweepRecord(t *testing.T, noId uint64, firstV2Epoch uint64, vault2Coldkey [32]byte) (raw []byte, hash [32]byte) {
	t.Helper()
	type sweepLeaf struct {
		Coldkey  string `json:"coldkey"`
		ShareBps uint64 `json:"share_bps"`
	}
	root := merkle.PayoutLeaf(vault2Coldkey, big.NewInt(10000))
	record := struct {
		Schema       string    `json:"schema"`
		ChainId      uint64    `json:"chain_id"`
		NoId         uint64    `json:"no_id"`
		FirstV2Epoch uint64    `json:"first_v2_epoch"`
		SweepEpoch   uint64    `json:"sweep_epoch"`
		Leaf         sweepLeaf `json:"leaf"`
		PayoutRoot   string    `json:"payout_root"`
	}{
		Schema:       "urnetwork/st-v1-sweep-record/v1",
		ChainId:      945,
		NoId:         noId,
		FirstV2Epoch: firstV2Epoch,
		SweepEpoch:   firstV2Epoch,
		Leaf:         sweepLeaf{Coldkey: "0x" + hex.EncodeToString(vault2Coldkey[:]), ShareBps: 10000},
		PayoutRoot:   "0x" + hex.EncodeToString(root[:]),
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return raw, sha256.Sum256(raw)
}

// The v1 carry sweep as mainnet ran it, with synthetic values: the pool's
// first v2 epoch is 4 and the coordinator is at epoch 6. vault1 finalized
// epoch 4 with the sweep's single leaf, which pays vault2's own coldkey, under
// the artifact hash of the sweep record, a ledger object the artifact host
// answers 404 for. The engine used to read epoch 4 as a payout epoch: it asked
// /sn/artifact for the record's hash on every read and listed epoch 4 as an
// open artifact_unavailable epoch, and epochs 5 and 6, which only v2 settles,
// as open v1 epochs. From the first v2 epoch on it now reads nothing: no
// entitlement, no artifact and no row, and a claim of epoch 4 is refused
// without asking. Epoch 3, before the switch, is still a v1 claim.
func TestClaimsReadV1EpochsOnlyBeforeTheFirstV2Epoch(t *testing.T) {
	alice, bob := testColdkey(1), testColdkey(0x40)
	aliceSs58, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	vault2Coldkey := testColdkey(0x70)
	raw3, hash3, root3 := buildTestArtifact(t, 3, 3, [][32]byte{alice, bob}, []uint64{2500, 7500})
	sweepRaw, sweepHash := buildTestSweepRecord(t, 3, 4, vault2Coldkey)
	sweepRoot := merkle.PayoutLeaf(vault2Coldkey, big.NewInt(10000))

	artifactRequests := map[string]int{}
	ledgerObjectRequests := 0
	artifactServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash := strings.TrimPrefix(r.URL.Query().Get("hash"), "sha256:")
		switch r.URL.Path {
		case "/sn/artifact":
			artifactRequests[hash] += 1
			if hash == hex.EncodeToString(hash3[:]) {
				w.Header().Set("Content-Type", "application/json")
				w.Write(raw3)
				return
			}
			// the server's answer for a hash it holds no payout artifact under
			http.Error(w, "No payout artifact has this hash.", http.StatusNotFound)
		case "/sn/ledger/object":
			ledgerObjectRequests += 1
			if hash == hex.EncodeToString(sweepHash[:]) {
				w.Write(sweepRaw)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer artifactServer.Close()

	vault, _ := evm.ParseAddress("0x2222222222222222222222222222222222222222")
	coordinator, _ := evm.ParseAddress("0x1111111111111111111111111111111111111111")
	vault2, _ := evm.ParseAddress("0x3333333333333333333333333333333333333333")
	chain := &fakeChain{
		t: t, block: 1000, currentEpoch: 6, vault: vault, coordinator: coordinator,
		entitlements: map[int64]*evm.Entitlement{
			2: {Funded: big.NewInt(1), Total: big.NewInt(1), Claimed: big.NewInt(0), Status: evm.StatusRootMissed},
			3: {PayoutRoot: root3, ArtifactHash: hash3, Funded: big.NewInt(4_000_000_000), Total: big.NewInt(4_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
			// the sweep folded the carry into its total, and vault2's claim of
			// the leaf took all of it
			4: {PayoutRoot: [32]byte(sweepRoot), ArtifactHash: sweepHash, Funded: big.NewInt(500_000_000), Total: big.NewInt(8_000_000_000), Claimed: big.NewInt(8_000_000_000), ExpiryBlock: 5000, Status: evm.StatusFinalized},
		},
		claimed:     map[string]bool{},
		receipts:    map[string]bool{},
		vault2:      vault2,
		vault2Pools: map[uint64]*fakeVault2Pool{3: {hotkey: testColdkey(0x90), firstEpoch: 4, registered: true}},
	}
	chainServer := httptest.NewServer(chain)
	defer chainServer.Close()

	settings := SnTestnetChainSettings()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.VaultAddress = "0x2222222222222222222222222222222222222222"
	settings.Vault2Address = "0x3333333333333333333333333333333333333333"
	settings.CoordinatorAddress = "0x1111111111111111111111111111111111111111"
	settings.NoId = "3"
	settings.ArtifactBaseUrl = artifactServer.URL
	// as SnClaimsFor builds it for the web
	engine, snErr := newSnClaimEngine(settings, aliceSs58, "", nil, nil, nil)
	if snErr != nil {
		t.Fatal(snErr.Message)
	}
	result := engine.claims(context.Background(), 0)
	if result.Error != nil {
		t.Fatalf("claims error: %+v", result.Error)
	}
	if result.CurrentEpoch != 6 || result.BlockNumber != 1000 {
		t.Fatalf("head %+v", result)
	}
	byEpoch := map[int64]*SnEpochClaim{}
	for _, claim := range result.Claims.values {
		byEpoch[claim.Epoch] = claim
	}
	for epoch := int64(4); epoch <= 6; epoch++ {
		if c := byEpoch[epoch]; c != nil {
			t.Errorf("epoch %d, which v2 settles, is listed as a v1 claim: %+v", epoch, c)
		}
	}
	if n := artifactRequests[hex.EncodeToString(sweepHash[:])]; n != 0 {
		t.Errorf("asked /sn/artifact for the sweep record's hash %d times", n)
	}
	if ledgerObjectRequests != 0 {
		t.Errorf("asked /sn/ledger/object %d times", ledgerObjectRequests)
	}
	for _, epoch := range chain.entitlementEpochs {
		if 4 <= epoch {
			t.Errorf("read the v1 entitlement of epoch %d, which v2 settles", epoch)
		}
	}
	// before the switch, v1 still pays: a quarter of epoch 3's 4 alpha
	if c := byEpoch[3]; c == nil || c.Status != SnClaimStatusClaimable || c.ShareBps != 2500 || c.AmountRao != 1_000_000_000 {
		t.Fatalf("epoch 3: %+v", c)
	}
	if result.Claims.Len() != 1 || result.TotalClaimableRao != 1_000_000_000 {
		t.Fatalf("claims %+v, total claimable %d", result.Claims.values, result.TotalClaimableRao)
	}

	// a claim of the sweep epoch, for an external signer and with the gas key,
	// is refused without reading it
	if _, err := engine.unsignedTxs(context.Background(), []int64{4}); err == nil || !strings.HasPrefix(err.Error(), "epoch 4: "+SnErrorCodeNotClaimable+": settlement v2 settles epoch 4, from epoch 4") {
		t.Fatalf("unsigned claim of epoch 4: %v", err)
	}
	key, err := evm.PrivateKeyFromHex("0x4646464646464646464646464646464646464646464646464646464646464646")
	if err != nil {
		t.Fatal(err)
	}
	forgetGasKeySends()
	callback := &recordingClaimCallback{}
	engine.send(context.Background(), key, 4, callback)
	if len(callback.failed) != 1 || callback.failed[0].epoch != 4 || !strings.HasPrefix(callback.failed[0].message, SnErrorCodeNotClaimable+": settlement v2 settles epoch 4") || len(callback.sent) != 0 || len(chain.sent) != 0 {
		t.Fatalf("claim of epoch 4: %+v", callback)
	}
	if n := artifactRequests[hex.EncodeToString(sweepHash[:])]; n != 0 {
		t.Fatalf("the claims of epoch 4 asked /sn/artifact for the sweep record's hash %d times", n)
	}
	for _, epoch := range chain.entitlementEpochs {
		if 4 <= epoch {
			t.Fatalf("a claim read the v1 entitlement of epoch %d, which v2 settles", epoch)
		}
	}
}

// A 404 from the artifact host is final for the hash: the server's answer for
// a hash it holds no payout artifact under, which connect's GET does not retry
// (it retries 502 and 503 once). Here the switch to v2 is unknown, a v2 vault
// is configured but no code answers at its address, so epoch 4 is read as v1.
// Its 404, from the api transport as the apps read it, used to list it as an
// open artifact_unavailable epoch that every read asked for again. It now
// lists as an epoch without a share, and the device's artifact store, which
// outlives each read, never asks for the hash again. A 502 stays transient:
// epoch 5 is open and asked for on each read. With a claim of epoch 4 sent
// from this device, its row says that no payout list is published.
func TestClaimsArtifactNotFoundIsFinal(t *testing.T) {
	alice := testColdkey(1)
	aliceSs58, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	lostHash := sha256.Sum256([]byte("a hash the artifact host holds nothing under"))
	busyHash := sha256.Sum256([]byte("a hash the artifact host fails to read"))
	lostHex, busyHex := hex.EncodeToString(lostHash[:]), hex.EncodeToString(busyHash[:])
	requests := map[string]int{}
	fetch := func(ctx context.Context, requestUrl string) ([]byte, error) {
		hash := requestUrl[strings.LastIndex(requestUrl, "sha256:")+len("sha256:"):]
		requests[hash] += 1
		switch hash {
		case lostHex:
			return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: []byte("No payout artifact has this hash.")}
		case busyHex:
			return nil, &connect.HttpStatusError{StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway", Body: []byte("Artifact unavailable or failed integrity.")}
		}
		return nil, fmt.Errorf("unexpected fetch of %s", requestUrl)
	}

	vault, _ := evm.ParseAddress("0x2222222222222222222222222222222222222222")
	coordinator, _ := evm.ParseAddress("0x1111111111111111111111111111111111111111")
	vault2, _ := evm.ParseAddress("0x3333333333333333333333333333333333333333")
	chain := &fakeChain{
		t: t, block: 1000, currentEpoch: 6, vault: vault, coordinator: coordinator,
		entitlements: map[int64]*evm.Entitlement{
			4: {PayoutRoot: testColdkey(0xa0), ArtifactHash: lostHash, Funded: big.NewInt(1_000_000_000), Total: big.NewInt(1_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
			5: {PayoutRoot: testColdkey(0xb0), ArtifactHash: busyHash, Funded: big.NewInt(1_000_000_000), Total: big.NewInt(1_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
		},
		claimed:  map[string]bool{},
		receipts: map[string]bool{},
		// vault2Pools is nil: no code at the v2 vault's address
		vault2: vault2,
	}
	chainServer := httptest.NewServer(chain)
	defer chainServer.Close()

	settings := SnTestnetChainSettings()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.VaultAddress = "0x2222222222222222222222222222222222222222"
	settings.Vault2Address = "0x3333333333333333333333333333333333333333"
	settings.CoordinatorAddress = "0x1111111111111111111111111111111111111111"
	settings.NoId = "3"
	settings.ArtifactBaseUrl = "https://artifacts.example"
	// the device's artifact store, which every read of the device shares
	store := newSnMemoryArtifactStore()
	read := func(txHashes map[int64]string) map[int64]*SnEpochClaim {
		t.Helper()
		engine, snErr := newSnClaimEngine(settings, aliceSs58, "", fetch, store, txHashes)
		if snErr != nil {
			t.Fatal(snErr.Message)
		}
		result := engine.claims(context.Background(), 0)
		if result.Error != nil {
			t.Fatalf("claims error: %+v", result.Error)
		}
		byEpoch := map[int64]*SnEpochClaim{}
		for _, claim := range result.Claims.values {
			byEpoch[claim.Epoch] = claim
		}
		return byEpoch
	}

	for i := 0; i < 2; i += 1 {
		byEpoch := read(nil)
		if c := byEpoch[4]; c != nil {
			t.Fatalf("read %d: epoch 4, whose artifact hash answers 404, is listed: %+v", i, c)
		}
		if c := byEpoch[5]; c == nil || c.Status != SnClaimStatusOpen || !strings.HasPrefix(c.Message, SnErrorCodeArtifactUnavailable+": ") {
			t.Fatalf("read %d: epoch 5, whose artifact read fails, is not open: %+v", i, c)
		}
		// the switch is unknown, so the current epoch still lists as v1
		if c := byEpoch[6]; c == nil || c.Status != SnClaimStatusOpen {
			t.Fatalf("read %d: epoch 6: %+v", i, c)
		}
	}
	if n := requests[lostHex]; n != 1 {
		t.Fatalf("asked for the hash that answered 404 %d times in two reads, want once", n)
	}
	if n := requests[busyHex]; n != 2 {
		t.Fatalf("asked for the hash that answered 502 %d times in two reads, want each read", n)
	}

	byEpoch := read(map[int64]string{4: "0x" + strings.Repeat("ab", 32)})
	if c := byEpoch[4]; c == nil || c.Status != SnClaimStatusNotFinalized || c.Message != "no payout list is published for this epoch" {
		t.Fatalf("epoch 4 with a claim sent from this device: %+v", c)
	}
	if n := requests[lostHex]; n != 1 {
		t.Fatalf("asked for the hash that answered 404 %d times in three reads, want once", n)
	}
}

// The 404 the claim engine takes as final, from each transport that reads an
// artifact: snHttpGet's own answer (hosts without a DeviceLocal, the web),
// the api transport's connect.HttpStatusError, and that error carried from
// the extension to the app over the device rpc. Other statuses, and an
// untyped message, as a device process that predates the rpc's status fields
// sends, are not final.
func TestSnHttpNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing":
			http.Error(w, "No payout artifact has this hash.", http.StatusNotFound)
		case "/busy":
			http.Error(w, "Artifact unavailable or failed integrity.", http.StatusBadGateway)
		default:
			w.Write([]byte("{}"))
		}
	}))
	defer server.Close()
	ctx := context.Background()
	if _, err := snHttpGet(ctx, server.URL+"/missing", "the payout artifact"); !snHttpNotFound(err) || err.Error() != "http 404 fetching the payout artifact" {
		t.Fatalf("404: %v", err)
	}
	if _, err := snHttpGet(ctx, server.URL+"/busy", "the payout artifact"); err == nil || snHttpNotFound(err) || err.Error() != "http 502 fetching the payout artifact" {
		t.Fatalf("502: %v", err)
	}
	if raw, err := snHttpGet(ctx, server.URL+"/", "the payout artifact"); err != nil || string(raw) != "{}" {
		t.Fatalf("200: %q, %v", raw, err)
	}

	notFound := &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: []byte("No payout artifact has this hash.")}
	for _, err := range []error{
		notFound,
		fmt.Errorf("fetch: %w", notFound),
		errors.Join(notFound, errors.New("a credential write failed")),
		newDeviceRemoteHttpResponse(connect.NewId(), nil, notFound).toError(),
	} {
		if !snHttpNotFound(err) {
			t.Errorf("%v is not a final 404", err)
		}
	}
	for _, err := range []error{
		nil,
		errors.New("404 Not Found: No payout artifact has this hash."),
		&connect.HttpStatusError{StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway"},
		newDeviceRemoteHttpResponse(connect.NewId(), nil, errors.New("rpc service is down")).toError(),
	} {
		if snHttpNotFound(err) {
			t.Errorf("%v is taken as a final 404", err)
		}
	}
}

func TestSnUtilities(t *testing.T) {
	alice := testColdkey(1)
	address, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidateSs58(address) || !ValidateSs58("  "+address+" ") {
		t.Fatal("valid address rejected")
	}
	for _, bad := range []string{"", "5F", address[:len(address)-1] + "x", "0x9d8A62f656a8d1615C1294fd71e9CFb3E4855A4F"} {
		if ValidateSs58(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
	// a polkadot-prefix (0) address of the same key is not a bittensor address
	polkadot, _ := ss58.Encode(alice, 0)
	if ValidateSs58(polkadot) {
		t.Fatal("prefix 0 accepted")
	}
	if short := ShortSs58(address); len([]rune(short)) != 9 || short[:4] != address[:4] || short[len(short)-4:] != address[len(address)-4:] {
		t.Fatalf("ShortSs58 = %q", short)
	}
	mirror := EvmMirrorSs58("0x9d8A62f656a8d1615C1294fd71e9CFb3E4855A4F")
	if mirror == "" || !ValidateSs58(mirror) {
		t.Fatalf("mirror %q", mirror)
	}
	if EvmMirrorSs58("nope") != "" {
		t.Fatal("bad address mirrored")
	}
	for rao, want := range map[int64]string{
		0: "0.0000", 3_241_000_000: "3.2410", 3_241_049_999: "3.2410", 3_241_050_000: "3.2411",
		999_999_950_000: "1000.0000", 1: "0.000000001", -1_500_000_000: "-1.5000",
	} {
		if got := FormatAlphaAmount(rao); got != want {
			t.Fatalf("FormatAlphaAmount(%d) = %q want %q", rao, got, want)
		}
	}
	if got := FormatAlpha(3_241_000_000); got != "3.2410 SN25α" {
		t.Fatalf("FormatAlpha = %q", got)
	}
	if got := FormatShareBps(71); got != "0.71%" {
		t.Fatalf("FormatShareBps = %q", got)
	}
	if got := FormatShareBps(10000); got != "100.00%" {
		t.Fatalf("FormatShareBps = %q", got)
	}
	// proof helpers agree with the merkle package
	bob := testColdkey(0x40)
	leaves := []merkle.Leaf{merkle.PayoutLeaf(alice, big.NewInt(1234)), merkle.PayoutLeaf(bob, big.NewInt(8766))}
	tree, _ := merkle.NewTree(leaves)
	proof, _ := tree.Proof(leaves[0])
	root := tree.Root()
	proofBytes := make([][]byte, len(proof))
	proofHex := NewStringList()
	for i := range proof {
		proofBytes[i] = proof[i][:]
		proofHex.Add("0x" + hex.EncodeToString(proof[i][:]))
	}
	if !verifyPayoutProof(root[:], leaves[0][:], proofBytes) {
		t.Fatal("verifyPayoutProof rejected a valid proof")
	}
	if !VerifyPayoutProofHex("0x"+hex.EncodeToString(root[:]), SnPayoutLeafHex(address, 1234), proofHex) {
		t.Fatal("VerifyPayoutProofHex rejected a valid proof")
	}
	if VerifyPayoutProofHex("0x"+hex.EncodeToString(root[:]), SnPayoutLeafHex(address, 1235), proofHex) {
		t.Fatal("wrong share verified")
	}
}

func TestSnChainSettingsJsonAndMerge(t *testing.T) {
	base := DefaultSnChainSettings()
	if base.ChainId != SnChainIdMainnet || base.RpcUrls().Len() != 1 || base.IsConfigured() {
		t.Fatalf("defaults %+v", base)
	}
	overrides := NewSnChainSettings()
	overrides.VaultAddress = "0x2222222222222222222222222222222222222222"
	overrides.CoordinatorAddress = "0x1111111111111111111111111111111111111111"
	overrides.NoId = "0x3"
	overrides.AddRpcUrl("https://rpc.example")
	merged := base.Merge(overrides)
	if !merged.IsConfigured() || merged.RpcUrls().Get(0) != "https://rpc.example" || merged.ChainId != SnChainIdMainnet {
		t.Fatalf("merged %+v", merged)
	}
	if base.IsConfigured() {
		t.Fatal("merge mutated the base")
	}
	b, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"rpc_urls":["https://rpc.example"]`) {
		t.Fatalf("json %s", b)
	}
	var back SnChainSettings
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !back.IsConfigured() || back.RpcUrls().Len() != 1 {
		t.Fatalf("round trip %+v", back)
	}
	noId, _ := back.noId()
	if noId.Int64() != 3 {
		t.Fatalf("noId %s", noId)
	}
	if got := back.ExplorerUrlForTx("0xabc"); got != "https://evm.taostats.io/tx/0xabc" {
		t.Fatalf("explorer %q", got)
	}
}

func TestSnHeadResultBoundShapes(t *testing.T) {
	var flag SnHeadResult
	if err := json.Unmarshal([]byte(`{"eligible":true,"score":1.5,"rank_estimate":12,"cutoff":200,"bound":true,"hotkey":"5F","uid":7,"epoch":9,"source":"server"}`), &flag); err != nil {
		t.Fatal(err)
	}
	if !flag.Eligible || !flag.Bound || flag.Hotkey != "5F" || flag.Uid != 7 || flag.RankEstimate != 12 {
		t.Fatalf("%+v", flag)
	}
	var obj SnHeadResult
	if err := json.Unmarshal([]byte(`{"eligible":false,"bound":{"hotkey":"5G","uid":3},"epoch":9,"source":"chain"}`), &obj); err != nil {
		t.Fatal(err)
	}
	if !obj.Bound || obj.Hotkey != "5G" || obj.Uid != 3 || obj.Source != "chain" {
		t.Fatalf("%+v", obj)
	}
	var none SnHeadResult
	if err := json.Unmarshal([]byte(`{"eligible":false,"bound":null,"error":{"message":"nope"}}`), &none); err != nil {
		t.Fatal(err)
	}
	if none.Bound || none.Error == nil || none.Error.Message != "nope" {
		t.Fatalf("%+v", none)
	}
}

// GET /sn/head's measurability (server, 2026-11-17): a network qualifies only
// while the validator can measure it, so a network ranked inside the cutoff
// that it can't measure reads in_head, not eligible, with the board's reason.
// A server older than those fields leaves them zero.
func TestSnHeadResultMeasurability(t *testing.T) {
	var unmeasured SnHeadResult
	if err := json.Unmarshal([]byte(`{"eligible":false,"score":48.99,"rank_estimate":26,"cutoff":200,"in_head":true,"measurable":false,"not_measurable_reason":"not_in_cohort","claim_prompt":false,"bound":false,"epoch":6,"netuid":25,"source":"server"}`), &unmeasured); err != nil {
		t.Fatal(err)
	}
	if unmeasured.Eligible || !unmeasured.InHead || unmeasured.Measurable || unmeasured.NotMeasurableReason != "not_in_cohort" || unmeasured.ClaimPrompt || unmeasured.RankEstimate != 26 {
		t.Fatalf("%+v", unmeasured)
	}
	var measured SnHeadResult
	if err := json.Unmarshal([]byte(`{"eligible":true,"score":3,"rank_estimate":12,"cutoff":200,"in_head":true,"measurable":true,"not_measurable_reason":"","claim_prompt":true,"bound":false,"epoch":6,"netuid":25,"source":"server"}`), &measured); err != nil {
		t.Fatal(err)
	}
	if !measured.Eligible || !measured.InHead || !measured.Measurable || measured.NotMeasurableReason != "" || !measured.ClaimPrompt {
		t.Fatalf("%+v", measured)
	}
	var older SnHeadResult
	if err := json.Unmarshal([]byte(`{"eligible":true,"score":3,"rank_estimate":12,"cutoff":200,"bound":false,"epoch":6,"source":"server"}`), &older); err != nil {
		t.Fatal(err)
	}
	if !older.Eligible || older.InHead || older.Measurable || older.NotMeasurableReason != "" || older.ClaimPrompt {
		t.Fatalf("%+v", older)
	}
}

func TestSnFleetBindingDigestFromJson(t *testing.T) {
	// the sn/protocol golden, fields as hex strings
	bindingJson := `{"chain_id":945,"netuid":17,"coordinator":"0x1111111111111111111111111111111111111111","fleet_id":"0x2222222222222222222222222222222222222222222222222222222222222222","hotkey":"0x94ad8d1ead1a2bff9bbbac89aa89b13df2fe9ec929a09c90bc5ddb1dff723b47","client_id":"0x33333333333333333333333333333333","client_key":"0x03a107bff3ce10be1d70dd18e74bc09967e4d6309ba50d5f1ddc8664125531b8","generation":3,"valid_from_epoch":11,"valid_to_epoch":42,"commitment_hash":"0x4444444444444444444444444444444444444444444444444444444444444444"}`
	digest, err := SnFleetBindingDigest(bindingJson)
	if err != nil {
		t.Fatal(err)
	}
	if digest != "0x0de356fd56fc28d72efe5724a81b2462a7f2bb3f041f48128e2d511b0ae05ba7" {
		t.Fatalf("digest %s", digest)
	}
	// the same binding with byte arrays, string numbers and a uuid client id
	arrayJson := `{"chain_id":"945","netuid":"17","coordinator":[17,17,17,17,17,17,17,17,17,17,17,17,17,17,17,17,17,17,17,17],"fleet_id":"2222222222222222222222222222222222222222222222222222222222222222","hotkey":"0x94ad8d1ead1a2bff9bbbac89aa89b13df2fe9ec929a09c90bc5ddb1dff723b47","client_id":"33333333-3333-3333-3333-333333333333","client_key":"0x03a107bff3ce10be1d70dd18e74bc09967e4d6309ba50d5f1ddc8664125531b8","generation":"3","valid_from_epoch":11,"valid_to_epoch":42,"commitment_hash":"0x4444444444444444444444444444444444444444444444444444444444444444"}`
	digest2, err := SnFleetBindingDigest(arrayJson)
	if err != nil {
		t.Fatal(err)
	}
	if digest2 != digest {
		t.Fatalf("digest from array form %s != %s", digest2, digest)
	}
	if _, err := SnFleetBindingDigest(`{"chain_id":0}`); err == nil {
		t.Fatal("invalid binding digested")
	}
}
