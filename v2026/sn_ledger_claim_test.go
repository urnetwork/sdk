package sdk

// Settlement v2 claims (APPS-SPEC.md, the pinned SDK v2 claim API and its
// claim rules 1 to 5). The ledger endpoint is an httptest server, and vault2
// a JSON-RPC fake that runs claim() on the roots and watermarks it holds,
// answers reverts as the Subtensor node does, and recovers each sent
// transaction's sender from its signature.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	secp "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/urnetwork/sdk/v2026/sn/evm"
	"github.com/urnetwork/sdk/v2026/sn/merkle"
	"github.com/urnetwork/sdk/v2026/sn/ss58"
)

const testVault2 = "0x2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b"

// a sum tree leaf of the test ledgers
type testLedgerLeaf struct {
	coldkey    [32]byte
	cumulative int64
}

// buildTestLedgerTree builds the urnetwork-ledger-sum-tree-v1 of leaves, with
// padding positions (0x00…00, 0), and every account's bottom-up proof.
func buildTestLedgerTree(leaves []testLedgerLeaf) ([32]byte, *big.Int, [][]merkle.LedgerNode) {
	coldkeys := make([][32]byte, len(leaves))
	values := make([]*big.Int, len(leaves))
	for i, leaf := range leaves {
		coldkeys[i], values[i] = leaf.coldkey, big.NewInt(leaf.cumulative)
	}
	return buildTestLedgerSumTree(coldkeys, values)
}

func buildTestLedgerSumTree(coldkeys [][32]byte, values []*big.Int) ([32]byte, *big.Int, [][]merkle.LedgerNode) {
	d, err := merkle.LedgerTreeDepth(uint64(len(coldkeys)))
	if err != nil {
		panic(err)
	}
	level := make([]merkle.LedgerNode, 1<<d)
	for i := range level {
		level[i] = merkle.LedgerNode{Sum: big.NewInt(0)}
	}
	for i := range coldkeys {
		level[i] = merkle.LedgerNode{Hash: merkle.LedgerLeafHash(coldkeys[i], values[i]), Sum: values[i]}
	}
	levels := [][]merkle.LedgerNode{level}
	for k := 0; k < d; k++ {
		below := levels[k]
		above := make([]merkle.LedgerNode, len(below)/2)
		for j := range above {
			left, right := below[2*j], below[2*j+1]
			above[j] = merkle.LedgerNode{Hash: merkle.LedgerNodeHash(left.Hash, left.Sum, right.Hash, right.Sum), Sum: new(big.Int).Add(left.Sum, right.Sum)}
		}
		levels = append(levels, above)
	}
	proofs := make([][]merkle.LedgerNode, len(coldkeys))
	for i := range coldkeys {
		proofs[i] = []merkle.LedgerNode{}
		for k := 0; k < d; k++ {
			proofs[i] = append(proofs[i], levels[k][(i>>k)^1])
		}
	}
	return levels[d][0].Hash, levels[d][0].Sum, proofs
}

// The tree builder the claim tests use reproduces the sn vector trees.
func TestBuildTestLedgerTreeMatchesTheVectors(t *testing.T) {
	raw, err := os.ReadFile("sn/merkle/testdata/ledger_v2_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Trees []struct {
			Name     string `json:"name"`
			Accounts []struct {
				Coldkey    string `json:"coldkey"`
				Cumulative string `json:"cumulative"`
			} `json:"accounts"`
			Root  string `json:"root"`
			Total string `json:"total"`
		} `json:"trees"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Trees) == 0 {
		t.Fatal("no vector trees")
	}
	for _, tree := range file.Trees {
		var coldkeys [][32]byte
		var values []*big.Int
		for _, account := range tree.Accounts {
			coldkey, err := evm.ParseHash32(account.Coldkey)
			value, ok := new(big.Int).SetString(account.Cumulative, 10)
			if err != nil || !ok {
				t.Fatalf("%s: account %+v", tree.Name, account)
			}
			coldkeys, values = append(coldkeys, coldkey), append(values, value)
		}
		root, total, _ := buildTestLedgerSumTree(coldkeys, values)
		if "0x"+hex.EncodeToString(root[:]) != tree.Root || total.String() != tree.Total {
			t.Fatalf("%s: root %x total %s", tree.Name, root, total)
		}
	}
}

type fakeVault2Root struct {
	root      [32]byte
	total     *big.Int
	leafCount uint64
}

type fakeVault2Answer struct {
	result any
	err    *evm.RpcError
}

type fakeVault2Call struct {
	method   string
	from     string
	to       string
	selector string
	// the call's gas limit, 0 without one
	gas uint64
}

// a transaction the fake received, decoded, with its recovered sender
type fakeVault2Tx struct {
	dynamic  bool
	nonce    uint64
	gasPrice *big.Int
	tip      *big.Int
	feeCap   *big.Int
	gas      uint64
	to       [20]byte
	value    *big.Int
	data     []byte
	from     [20]byte
}

// fakeVault2 answers the JSON-RPC calls of a v2 claim as STSettlementVault2
// on a Subtensor node.
type fakeVault2 struct {
	t      *testing.T
	mutex  sync.Mutex
	vault2 [20]byte
	escrow [32]byte
	// vault2's own coldkey, the ss58 mirror of its address, which a claim
	// may not pay
	selfColdkey [32]byte
	chainId     *big.Int
	roots       map[int64][]fakeVault2Root
	claimed     map[[2]int64]*big.Int
	// a custom error vault2 refuses every claim with, or the runtime error the
	// staking precompile refuses the transfer with, which reverts without data
	vaultRefusal   string
	runtimeRefusal string
	estimate       uint64
	gasPrice       *big.Int
	baseFee        *big.Int
	tip            *big.Int
	balance        *big.Int
	nonce          uint64
	// run once, before the next claim eth_call, the next sent transaction or
	// the next receipt read
	beforeClaimCall func()
	beforeMine      func()
	beforeReceipt   func()
	// a mined claim's receipt has no Claimed log
	dropClaimedLog bool
	// methods answered with an error
	failing map[string]*evm.RpcError
	// eth_call and eth_estimateGas answers by selector, in place of vault2's
	bySelector map[string]fakeVault2Answer
	// a batch's answer leaves out the calls of this selector
	omitFromBatch string
	calls         []fakeVault2Call
	sent          []*fakeVault2Tx
	receipts      map[string]any
	// the claim batcher: its code, the release batcher's unless a test
	// changes it, and its gas model. A paid claim uses claimGas in a batch,
	// the batch spends batchOverhead besides its items, and a claim the
	// runtime refuses uses its whole cap
	batcher       [20]byte
	batcherCode   []byte
	blockGasLimit uint64
	claimGas      uint64
	batchOverhead uint64
	// the gas each paid item uses once mined beyond its eth_call, as when
	// third parties lengthen vault2's staking-hotkey list before inclusion
	mineExtraGas uint64
	// a mined batch reverts whole
	batchReverts bool
	// a mined transaction spends its receipt's gasUsed at its price from the
	// balance, as the chain charges only the gas used
	chargeGas bool
}

func newFakeVault2(t *testing.T) *fakeVault2 {
	vault2, _ := evm.ParseAddress(testVault2)
	selfColdkey, err := snColdkeyBytes(EvmMirrorSs58(testVault2))
	if err != nil {
		t.Fatal(err)
	}
	return &fakeVault2{
		t:             t,
		vault2:        vault2,
		escrow:        testColdkey(0x33),
		selfColdkey:   selfColdkey,
		chainId:       big.NewInt(SnChainIdTestnet),
		roots:         map[int64][]fakeVault2Root{},
		claimed:       map[[2]int64]*big.Int{},
		estimate:      2_514_273,
		gasPrice:      big.NewInt(10_000_000_000),
		tip:           big.NewInt(2_000_000_000),
		balance:       new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil),
		nonce:         5,
		failing:       map[string]*evm.RpcError{},
		bySelector:    map[string]fakeVault2Answer{},
		receipts:      map[string]any{},
		batcher:       testBatcherAddress,
		batcherCode:   testClaimBatcherCode(t),
		blockGasLimit: 75_000_000,
		claimGas:      190_000,
		batchOverhead: 60_000,
	}
}

// the address of the fake's claim batcher
var testBatcherAddress = [20]byte{0xb4, 19: 0x02}

const testBatcher = "0xb400000000000000000000000000000000000002"

// testClaimBatcherCode is the release claim batcher's runtime code (sn
// miner/onchain/v2_batcher_code.go ClaimBatcherRuntime), the code at the
// mainnet batcher.
func testClaimBatcherCode(t *testing.T) []byte {
	code, err := hex.DecodeString("6080806040526004361015610012575f80fd5b5f3560e01c9081633ff04c8d146100b0575063d77e363f14610032575f80fd5b346100ac5760603660031901126100ac576004356001600160a01b03811681036100ac5767ffffffffffffffff906024358281116100ac57366023820112156100ac5780600401359283116100ac573660248460051b830101116100ac576020926100a4926024604435930190610100565b604051908152f35b5f80fd5b346100ac575f3660031901126100ac5780614e2060209252f35b90601f8019910116810190811067ffffffffffffffff8211176100ec57604052565b634e487b7160e01b5f52604160045260245ffd5b90939291935f94603f840484018085116103e757614e2081018091116103e757939291905b808710610133575050505050565b9091929395865a106103b3578181101561039f578060051b83013560be19843603018112156100ac576040908401602060a082013536839003601e19018112156100ac578201803567ffffffffffffffff918282116100ac578301938160061b360385136100ac578a848793968c855193849263b7a6b90760e01b845260049a8060c486018d8a359088015260249a888b01358c8901528a01356044880152608060609a8b81013560648a01520135608488015260c060a4880152528c60e4860192915f915b81831061037057505050508391825f92039360018060a01b031690f15f9181610341575b5061030657503d156102d657503d9182116102c457509183917ff869308b71c9a01aff5b8d5408027b38b9076abea371ee96b2c875d292caf6939360019695519061027183601f19601f84011601836100ca565b81523d5f8383013e5b81815191015163ffffffff60e01b91828216948082106102b0575b5050508351928684521690820152a15b019593929190610125565b0360031b82901b16811692505f8080610295565b634e487b7160e01b5f90815260418552fd5b7ff869308b71c9a01aff5b8d5408027b38b9076abea371ee96b2c875d292caf6939492506001969593915061027a565b86518881529485015250600195947fb0727183796e52c5bb00a257c1eb36d8e94dbee5d6d87e259287e3372ae39ace945092915050a16102a5565b9091508581813d8311610369575b61035981836100ca565b810103126100ac5751905f61021d565b503d61034f565b9391965094508183929750600194503581528b8701358c82015201940192018f90938f92938a9587958e6101f9565b634e487b7160e01b5f52603260045260245ffd5b949550505050507f2f7b166a2d86f29c730e41cba281e1874a958f8195859df7db757d744e573a9c6020604051838152a190565b634e487b7160e01b5f52601160045260245ffdfea264697066735822122009b7b014c4d00acec1e12ea0a212bc739d0eb0bd690732b6d62e4ffd7ba336a064736f6c63430008180033")
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestClaimBatcherReleaseCode(t *testing.T) {
	if evm.Keccak256(testClaimBatcherCode(t)) != evm.ClaimBatcherRuntimeHash {
		t.Fatal("the release batcher's code does not hash to ClaimBatcherRuntimeHash")
	}
}

func (self *fakeVault2) claimedOf(noId int64, index int64) *big.Int {
	if paid := self.claimed[[2]int64{noId, index}]; paid != nil {
		return paid
	}
	return big.NewInt(0)
}

// paid reads vault2's claimed(noId, index).
func (self *fakeVault2) paid(noId int64, index int64) int64 {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.claimedOf(noId, index).Int64()
}

func (self *fakeVault2) setClaimed(noId int64, index int64, claimed int64) {
	self.claimed[[2]int64{noId, index}] = big.NewInt(claimed)
}

func (self *fakeVault2) sentTxs() []*fakeVault2Tx {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return append([]*fakeVault2Tx(nil), self.sent...)
}

func testSelectorData(signature string) []byte {
	sel := evm.Selector(signature)
	return sel[:]
}

type testLedgerClaimArgs struct {
	noId       int64
	rootIndex  int64
	index      int64
	coldkey    [32]byte
	cumulative *big.Int
	proof      []merkle.LedgerNode
}

// decodeTestLedgerClaim decodes claim(noId, rootIndex, account, proof)
// calldata, requiring the canonical encoding.
func decodeTestLedgerClaim(data []byte) (*testLedgerClaimArgs, error) {
	if len(data) < 4+7*32 || hex.EncodeToString(data[:4]) != "b7a6b907" {
		return nil, errors.New("not claim calldata")
	}
	word := func(i int) []byte { return data[4+32*i : 4+32*(i+1)] }
	number := func(i int) *big.Int { return new(big.Int).SetBytes(word(i)) }
	n := int(number(6).Int64())
	if number(5).Int64() != 6*32 || len(data) != 4+32*(7+2*n) {
		return nil, errors.New("claim calldata is not canonical")
	}
	c := &testLedgerClaimArgs{
		noId:       number(0).Int64(),
		rootIndex:  number(1).Int64(),
		index:      number(2).Int64(),
		coldkey:    [32]byte(word(3)),
		cumulative: number(4),
		proof:      []merkle.LedgerNode{},
	}
	for k := 0; k < n; k++ {
		c.proof = append(c.proof, merkle.LedgerNode{Hash: [32]byte(word(7 + 2*k)), Sum: number(8 + 2*k)})
	}
	return c, nil
}

// runClaim runs STSettlementVault2.claim on the fake's state, without its
// effects: the claim and the amount it pays, or its revert data, which is
// empty when the staking precompile refuses the transfer.
func (self *fakeVault2) runClaim(data []byte) (*testLedgerClaimArgs, *big.Int, []byte) {
	c, err := decodeTestLedgerClaim(data)
	if err != nil {
		self.t.Errorf("vault2 claim: %v", err)
		return nil, nil, testSelectorData("Malformed()")
	}
	roots := self.roots[c.noId]
	if c.rootIndex >= int64(len(roots)) {
		return nil, nil, testSelectorData("UnknownRoot()")
	}
	if c.coldkey == ([32]byte{}) || c.coldkey == self.selfColdkey {
		return nil, nil, testSelectorData("InvalidColdkey()")
	}
	root := roots[c.rootIndex]
	if !merkle.VerifyLedgerProof(root.root, root.total, root.leafCount, uint64(c.index), c.coldkey, c.cumulative, c.proof) {
		return nil, nil, testSelectorData("InvalidProof()")
	}
	paid := self.claimedOf(c.noId, c.index)
	if c.cumulative.Cmp(paid) <= 0 {
		return nil, nil, testSelectorData("NothingToClaim()")
	}
	if self.vaultRefusal != "" {
		return nil, nil, testSelectorData(self.vaultRefusal + "()")
	}
	if self.runtimeRefusal != "" {
		return nil, nil, []byte{}
	}
	return c, new(big.Int).Sub(c.cumulative, paid), nil
}

// a revert as the node answers it: code 3 and the revert data
func testRevert(data []byte) *evm.RpcError {
	return &evm.RpcError{Code: 3, Message: "VM Exception while processing transaction: revert", Data: json.RawMessage(`"0x` + hex.EncodeToString(data) + `"`)}
}

func testWordHex(v *big.Int) string {
	w, _ := evm.UintWord(v)
	return "0x" + hex.EncodeToString(w[:])
}

// testRootsHex is what roots() returns: the static Root tuple (root, total,
// leafCount, epoch, ledgerHash).
func testRootsHex(root [32]byte, total *big.Int, leafCount *big.Int, epoch *big.Int) string {
	ret := append([]byte(nil), root[:]...)
	for _, v := range []*big.Int{total, leafCount, epoch} {
		w, _ := evm.UintWord(v)
		ret = append(ret, w[:]...)
	}
	ret = append(ret, bytes.Repeat([]byte{0xee}, 32)...)
	return "0x" + hex.EncodeToString(ret)
}

// decodeTestClaimMany decodes claimMany(vault, claims, gasPerClaim) into the
// vault and each item's claim calldata, requiring the canonical encoding.
func decodeTestClaimMany(data []byte) ([20]byte, [][]byte, uint64, error) {
	if len(data) < 4+4*32 || hex.EncodeToString(data[:4]) != "d77e363f" {
		return [20]byte{}, nil, 0, errors.New("not claimMany calldata")
	}
	word := func(at int) *big.Int { return new(big.Int).SetBytes(data[at : at+32]) }
	vault := [20]byte(data[4+12 : 4+32])
	if word(4+32).Int64() != 3*32 {
		return [20]byte{}, nil, 0, errors.New("claimMany calldata is not canonical")
	}
	gasPerClaim := word(4 + 64).Uint64()
	base := 4 + 3*32
	n := int(word(base).Int64())
	elements := base + 32
	var claims [][]byte
	next := 32 * n
	for i := 0; i < n; i++ {
		if int(word(elements+32*i).Int64()) != next || len(data) < elements+next+7*32 {
			return [20]byte{}, nil, 0, errors.New("claimMany calldata is not canonical")
		}
		start := elements + next
		size := 7*32 + 64*int(word(start+6*32).Int64())
		if len(data) < start+size {
			return [20]byte{}, nil, 0, errors.New("claimMany calldata is truncated")
		}
		claims = append(claims, append(testSelectorData("claim(uint256,uint256,(uint256,bytes32,uint256),(bytes32,uint256)[])"), data[start:start+size]...))
		next += size
	}
	if elements+next != len(data) {
		return [20]byte{}, nil, 0, errors.New("claimMany calldata is not canonical")
	}
	return vault, claims, gasPerClaim, nil
}

// testClaimedLog is vault2's Claimed event of claim c paying amount, called by
// caller.
func (self *fakeVault2) testClaimedLog(address [20]byte, c *testLedgerClaimArgs, amount *big.Int, caller [20]byte) map[string]any {
	data := ""
	for _, v := range []*big.Int{big.NewInt(c.rootIndex), c.cumulative, amount, new(big.Int).SetBytes(caller[:])} {
		data += strings.TrimPrefix(testWordHex(v), "0x")
	}
	return map[string]any{"address": "0x" + hex.EncodeToString(address[:]), "data": "0x" + data, "topics": []string{
		"0x" + hex.EncodeToString(evm.LedgerClaimedTopic[:]), testWordHex(big.NewInt(c.noId)), testWordHex(big.NewInt(c.index)), "0x" + hex.EncodeToString(c.coldkey[:]),
	}}
}

// rlp, enough to decode a signed transaction

func testRlpSplit(b []byte) (payload []byte, isList bool, rest []byte, err error) {
	if len(b) == 0 {
		return nil, false, nil, errors.New("rlp: empty")
	}
	prefix := b[0]
	start, size := 0, 0
	switch {
	case prefix < 0x80:
		return b[:1], false, b[1:], nil
	case prefix < 0xb8:
		start, size = 1, int(prefix-0x80)
	case prefix < 0xc0:
		n := int(prefix - 0xb7)
		start, size = 1+n, int(new(big.Int).SetBytes(b[1:1+n]).Int64())
	case prefix < 0xf8:
		start, size, isList = 1, int(prefix-0xc0), true
	default:
		n := int(prefix - 0xf7)
		start, size, isList = 1+n, int(new(big.Int).SetBytes(b[1:1+n]).Int64()), true
	}
	if len(b) < start+size {
		return nil, false, nil, errors.New("rlp: truncated")
	}
	return b[start : start+size], isList, b[start+size:], nil
}

func testRlpList(b []byte) ([][]byte, error) {
	payload, isList, rest, err := testRlpSplit(b)
	if err != nil || !isList || len(rest) != 0 {
		return nil, fmt.Errorf("rlp: not one list: %v", err)
	}
	var items [][]byte
	for len(payload) > 0 {
		item, _, next, err := testRlpSplit(payload)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		payload = next
	}
	return items, nil
}

// decodeTestTx decodes a signed legacy (EIP-155) or EIP-1559 transaction and
// recovers its sender.
func decodeTestTx(raw []byte, chainId *big.Int) (*fakeVault2Tx, error) {
	number := func(b []byte) *big.Int { return new(big.Int).SetBytes(b) }
	tx := &fakeVault2Tx{}
	var hash [32]byte
	var sig *evm.Signature
	if len(raw) > 0 && raw[0] == 0x02 {
		items, err := testRlpList(raw[1:])
		if err != nil || len(items) != 12 || number(items[0]).Cmp(chainId) != 0 || len(items[8]) != 0 {
			return nil, fmt.Errorf("not an EIP-1559 transaction on chain %s: %v", chainId, err)
		}
		tx.dynamic = true
		tx.nonce, tx.tip, tx.feeCap, tx.gas = number(items[1]).Uint64(), number(items[2]), number(items[3]), number(items[4]).Uint64()
		tx.to, tx.value, tx.data = [20]byte(items[5]), number(items[6]), items[7]
		hash = (&evm.DynamicFeeTx{Nonce: tx.nonce, MaxPriorityFeePerGas: tx.tip, MaxFeePerGas: tx.feeCap, Gas: tx.gas, To: tx.to, Value: tx.value, Data: tx.data}).SigningHash(chainId)
		sig = &evm.Signature{R: number(items[10]), S: number(items[11]), RecId: byte(number(items[9]).Uint64())}
	} else {
		items, err := testRlpList(raw)
		if err != nil || len(items) != 9 {
			return nil, fmt.Errorf("not a legacy transaction: %v", err)
		}
		tx.nonce, tx.gasPrice, tx.gas = number(items[0]).Uint64(), number(items[1]), number(items[2]).Uint64()
		tx.to, tx.value, tx.data = [20]byte(items[3]), number(items[4]), items[5]
		// EIP-155: v = chainId × 2 + 35 + recId
		recId := new(big.Int).Sub(number(items[6]), new(big.Int).Add(new(big.Int).Mul(chainId, big.NewInt(2)), big.NewInt(35)))
		if !recId.IsUint64() || recId.Uint64() > 1 {
			return nil, fmt.Errorf("v %s is not EIP-155 on chain %s", number(items[6]), chainId)
		}
		hash = (&evm.LegacyTx{Nonce: tx.nonce, GasPrice: tx.gasPrice, Gas: tx.gas, To: tx.to, Value: tx.value, Data: tx.data}).SigningHash(chainId)
		sig = &evm.Signature{R: number(items[7]), S: number(items[8]), RecId: byte(recId.Uint64())}
	}
	from, err := evm.Recover(hash, sig)
	if err != nil {
		return nil, err
	}
	tx.from = from
	return tx, nil
}

// the ledger answer

func testLedgerProofJson(proof []merkle.LedgerNode) []any {
	if proof == nil {
		return nil
	}
	nodes := []any{}
	for _, node := range proof {
		nodes = append(nodes, map[string]any{"hash": "0x" + hex.EncodeToString(node.Hash[:]), "sum": node.Sum.String()})
	}
	return nodes
}

// testLedgerClaimEntry is a finalized account of the ledger answer.
func testLedgerClaimEntry(vault string, noId int64, index int64, rootIndex int64, cumulative int64, proof []merkle.LedgerNode, claimed int64) map[string]any {
	return map[string]any{
		"vault": vault, "no_id": noId, "index": index, "root_index": rootIndex,
		"cumulative": strconv.FormatInt(cumulative, 10), "proof": testLedgerProofJson(proof),
		"claimed": strconv.FormatInt(claimed, 10), "pending_cumulative": nil,
	}
}

const (
	testV2Cumulative    = int64(123_456_789)
	testV2OldCumulative = int64(110_000_000)
	testV2Paid          = int64(100_000_000)
)

type testLedgerClaimEvent struct {
	kind    string
	noId    int64
	index   int64
	txHash  string
	amount  int64
	message string
}

// recordingLedgerClaimCallback records the progress of a claim in order.
type recordingLedgerClaimCallback struct {
	mutex  sync.Mutex
	events []testLedgerClaimEvent
	done   chan struct{}
}

func newRecordingLedgerClaimCallback() *recordingLedgerClaimCallback {
	return &recordingLedgerClaimCallback{done: make(chan struct{}, 1)}
}

func (self *recordingLedgerClaimCallback) add(event testLedgerClaimEvent) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.events = append(self.events, event)
}

func (self *recordingLedgerClaimCallback) Sent(noId int64, index int64, txHash string) {
	self.add(testLedgerClaimEvent{kind: "sent", noId: noId, index: index, txHash: txHash})
}

func (self *recordingLedgerClaimCallback) Confirmed(noId int64, index int64, txHash string, amountRao int64) {
	self.add(testLedgerClaimEvent{kind: "confirmed", noId: noId, index: index, txHash: txHash, amount: amountRao})
}

func (self *recordingLedgerClaimCallback) Failed(noId int64, index int64, message string) {
	self.add(testLedgerClaimEvent{kind: "failed", noId: noId, index: index, message: message})
}

func (self *recordingLedgerClaimCallback) Done() {
	self.add(testLedgerClaimEvent{kind: "done"})
	self.done <- struct{}{}
}

func (self *recordingLedgerClaimCallback) wait(t *testing.T) []testLedgerClaimEvent {
	t.Helper()
	select {
	case <-self.done:
	case <-time.After(60 * time.Second):
		t.Fatal("the claim did not finish")
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return append([]testLedgerClaimEvent(nil), self.events...)
}

// the maximum cost of the claim at the fixture's prices: the estimate plus a
// quarter, which the fixture's estimate puts above snLedgerClaimGasFloor, at
// 1.1 × eth_gasPrice
func testV2MaxCost(chain *fakeVault2) *big.Int {
	limit := chain.estimate + chain.estimate/4
	price := new(big.Int).Div(new(big.Int).Mul(chain.gasPrice, big.NewInt(11)), big.NewInt(10))
	return new(big.Int).Mul(price, new(big.Int).SetUint64(limit))
}

// APPS-SPEC "Vault2Address": in the settings' json beside vault_address,
// overlaid by Merge, pinned on mainnet and empty on testnet, and
// read from the network space's sn_chain values.
func TestSnChainSettingsVault2Address(t *testing.T) {
	if DefaultSnChainSettings().Vault2Address != "0xe4865eb1bebdf5c6a10c9d37f3ccdd59aee8f20c" || SnTestnetChainSettings().Vault2Address != "" {
		t.Fatal("mainnet vault2 pin or empty testnet default differs from the release")
	}
	settings := SnTestnetChainSettings()
	settings.Vault2Address = testVault2
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"vault_address":"","vault2_address":"`+testVault2+`"`) {
		t.Fatalf("json %s", raw)
	}
	var back SnChainSettings
	if err := json.Unmarshal(raw, &back); err != nil || back.Vault2Address != testVault2 {
		t.Fatalf("round trip %+v, %v", back, err)
	}
	merged := DefaultSnChainSettings().Merge(settings)
	if merged.Vault2Address != testVault2 {
		t.Fatalf("merged %+v", merged)
	}
	if kept := merged.Merge(NewSnChainSettings()); kept.Vault2Address != testVault2 {
		t.Fatal("an empty override cleared vault2")
	}

	var values NetworkSpaceValues
	if err := json.Unmarshal([]byte(`{"sn_chain":{"vault2_address":"`+testVault2+`"}}`), &values); err != nil {
		t.Fatal(err)
	}
	device := &snDevice{networkSpace: &NetworkSpace{values: values}, state: newDeviceSn()}
	if got := device.GetSnChainSettings(); got.Vault2Address != testVault2 || got.ChainId != SnChainIdMainnet {
		t.Fatalf("network space settings %+v", got)
	}
}

func (self *fakeVault2) methods() []string {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	var methods []string
	for _, call := range self.calls {
		methods = append(methods, call.method)
	}
	return methods
}

// the calls of claim() and where they came from
func (self *fakeVault2) claimCalls() []fakeVault2Call {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	var calls []fakeVault2Call
	for _, call := range self.calls {
		if call.selector == "b7a6b907" {
			calls = append(calls, call)
		}
	}
	return calls
}

func (self *fakeVault2) handle(method string, params []json.RawMessage) (any, *evm.RpcError) {
	call := fakeVault2Call{method: method}
	var data []byte
	if method == "eth_call" || method == "eth_estimateGas" {
		var msg struct {
			From string `json:"from"`
			To   string `json:"to"`
			Data string `json:"data"`
			Gas  string `json:"gas"`
		}
		json.Unmarshal(params[0], &msg)
		data, _ = evm.ParseHexBytes(msg.Data)
		call.from, call.to = strings.ToLower(msg.From), strings.ToLower(msg.To)
		if len(data) >= 4 {
			call.selector = hex.EncodeToString(data[:4])
		}
		if msg.Gas != "" {
			gas, _ := evm.ParseUint256(msg.Gas)
			call.gas = gas.Uint64()
		}
	}
	self.calls = append(self.calls, call)
	if rpcErr := self.failing[method]; rpcErr != nil {
		return nil, rpcErr
	}
	switch method {
	case "eth_gasPrice":
		return evm.HexQuantity(self.gasPrice), nil
	case "eth_maxPriorityFeePerGas":
		return evm.HexQuantity(self.tip), nil
	case "eth_getBalance":
		return evm.HexQuantity(self.balance), nil
	case "eth_getTransactionCount":
		return evm.HexQuantity(new(big.Int).SetUint64(self.nonce)), nil
	case "eth_getCode":
		var address string
		json.Unmarshal(params[0], &address)
		if strings.EqualFold(address, "0x"+hex.EncodeToString(self.batcher[:])) {
			return "0x" + hex.EncodeToString(self.batcherCode), nil
		}
		return "0x", nil
	case "eth_getBlockByNumber":
		block := map[string]any{"number": "0x10", "timestamp": "0x1", "gasLimit": evm.HexQuantity(new(big.Int).SetUint64(self.blockGasLimit))}
		if self.baseFee != nil {
			block["baseFeePerGas"] = evm.HexQuantity(self.baseFee)
		}
		return block, nil
	case "eth_call", "eth_estimateGas":
		return self.call(method, call, data)
	case "eth_sendRawTransaction":
		var rawHex string
		json.Unmarshal(params[0], &rawHex)
		raw, _ := evm.ParseHexBytes(rawHex)
		tx, err := decodeTestTx(raw, self.chainId)
		if err != nil {
			self.t.Errorf("sent transaction: %v", err)
			return nil, &evm.RpcError{Code: -32000, Message: err.Error()}
		}
		self.sent = append(self.sent, tx)
		if self.beforeMine != nil {
			hook := self.beforeMine
			self.beforeMine = nil
			hook()
		}
		hash := evm.Keccak256(raw)
		txHash := "0x" + hex.EncodeToString(hash[:])
		receipt := self.mine(tx, txHash)
		self.receipts[txHash] = receipt
		if self.chargeGas {
			gasUsed, _ := evm.ParseUint256(receipt["gasUsed"].(string))
			price := tx.gasPrice
			if price == nil {
				price = tx.feeCap
			}
			self.balance = new(big.Int).Sub(self.balance, new(big.Int).Mul(gasUsed, price))
		}
		return txHash, nil
	case "eth_getTransactionReceipt":
		if self.beforeReceipt != nil {
			hook := self.beforeReceipt
			self.beforeReceipt = nil
			hook()
		}
		var txHash string
		json.Unmarshal(params[0], &txHash)
		return self.receipts[txHash], nil
	}
	return nil, &evm.RpcError{Code: -32601, Message: "method not found: " + method}
}

func (self *fakeVault2) call(method string, call fakeVault2Call, data []byte) (any, *evm.RpcError) {
	if answer, ok := self.bySelector[call.selector]; ok {
		return answer.result, answer.err
	}
	vault2 := "0x" + hex.EncodeToString(self.vault2[:])
	switch {
	case call.to == "0x"+hex.EncodeToString(self.batcher[:]) && call.selector == "d77e363f":
		if method != "eth_call" || len(self.batcherCode) == 0 {
			return nil, testRevert(nil)
		}
		gas := call.gas
		if gas == 0 {
			gas = self.blockGasLimit
		}
		attempted := 0
		items, _ := self.runBatch(data, gas, 0, false)
		for _, item := range items {
			if item.outcome != evm.ClaimBatchNotAttempted {
				attempted++
			}
		}
		return testWordHex(big.NewInt(int64(attempted))), nil
	case call.to == vault2 && call.selector == "0fc3cec0":
		// roots(noId, rootIndex) panics past the pool's last root
		noId, rootIndex := new(big.Int).SetBytes(data[4:36]).Int64(), new(big.Int).SetBytes(data[36:68]).Int64()
		roots := self.roots[noId]
		if rootIndex >= int64(len(roots)) {
			return nil, testRevert(append(testSelectorData("Panic(uint256)"), make([]byte, 31)...))
		}
		root := roots[rootIndex]
		return testRootsHex(root.root, root.total, new(big.Int).SetUint64(root.leafCount), big.NewInt(9)), nil
	case call.to == vault2 && call.selector == "a54ab457":
		noId, index := new(big.Int).SetBytes(data[4:36]).Int64(), new(big.Int).SetBytes(data[36:68]).Int64()
		return testWordHex(self.claimedOf(noId, index)), nil
	case call.to == vault2 && call.selector == "164bf360":
		return "0x" + hex.EncodeToString(self.escrow[:]), nil
	case call.to == "0x0000000000000000000000000000000000000805" && call.from == vault2 && call.selector == "17ce5f62":
		// eth_call from vault2 runs the precompile as vault2's coldkey
		if self.runtimeRefusal != "" {
			return nil, &evm.RpcError{Code: -32603, Message: `evm error: Other("dispatch execution failed: ` + self.runtimeRefusal + `")`}
		}
		return "0x", nil
	case call.to == vault2 && call.selector == "b7a6b907":
		if self.beforeClaimCall != nil {
			hook := self.beforeClaimCall
			self.beforeClaimCall = nil
			hook()
		}
		_, amount, revert := self.runClaim(data)
		switch {
		case revert != nil:
			return nil, testRevert(revert)
		case method == "eth_estimateGas":
			return evm.HexQuantity(new(big.Int).SetUint64(self.estimate)), nil
		default:
			return testWordHex(amount), nil
		}
	}
	return nil, testRevert(nil)
}

// one item of a batch the fake ran
type fakeBatchItem struct {
	outcome  string
	claim    *testLedgerClaimArgs
	amount   *big.Int
	selector []byte
}

// runBatch runs STClaimBatcher.claimMany with gas, each paid item using extra
// gas beyond the model's: an item is attempted only while the gas left covers
// its cap, the 1/63 EIP-150 keeps and the bookkeeping. Its effects on vault2
// stay only with effects. It returns each item's outcome and the gas the batch
// used.
func (self *fakeVault2) runBatch(data []byte, gas uint64, extra uint64, effects bool) ([]*fakeBatchItem, uint64) {
	vault, claims, gasPerClaim, err := decodeTestClaimMany(data)
	if err != nil || vault != self.vault2 {
		self.t.Errorf("claimMany of vault %x: %v", vault, err)
		return nil, gas
	}
	saved := map[[2]int64]*big.Int{}
	for key, value := range self.claimed {
		saved[key] = value
	}
	left := int64(gas) - int64(self.batchOverhead)
	needed := int64(gasPerClaim + gasPerClaim/63 + evm.ClaimBatcherBookkeepingGas)
	var items []*fakeBatchItem
	for _, claimData := range claims {
		if left < needed {
			items = append(items, &fakeBatchItem{outcome: evm.ClaimBatchNotAttempted})
			continue
		}
		c, amount, revert := self.runClaim(claimData)
		switch {
		case revert == nil:
			self.claimed[[2]int64{c.noId, c.index}] = c.cumulative
			left -= int64(self.claimGas + extra + 5_000)
			items = append(items, &fakeBatchItem{outcome: evm.ClaimBatchPaid, claim: c, amount: amount})
		case len(revert) == 0:
			// the runtime refuses the transfer and consumes all the gas forwarded
			left -= int64(gasPerClaim + 5_000)
			items = append(items, &fakeBatchItem{outcome: evm.ClaimBatchRefused, selector: make([]byte, 4)})
		default:
			left -= 35_000
			items = append(items, &fakeBatchItem{outcome: evm.ClaimBatchRefused, selector: revert[:4]})
		}
	}
	if !effects {
		self.claimed = saved
	}
	return items, uint64(int64(gas) - left)
}

// mineBatch runs a sent batch: vault2's Claimed event for each paid item, and
// the batcher's event for each item in order.
func (self *fakeVault2) mineBatch(tx *fakeVault2Tx, txHash string) map[string]any {
	receipt := map[string]any{"transactionHash": txHash, "status": "0x1", "blockNumber": "0x11", "gasUsed": "0x5b8d80", "logs": []any{}}
	self.nonce++
	if tx.value.Sign() != 0 {
		self.t.Errorf("a batch with value %s", tx.value)
	}
	if self.batchReverts {
		receipt["status"] = "0x0"
		return receipt
	}
	batcherLog := func(topic [32]byte, words ...string) map[string]any {
		return map[string]any{"address": "0x" + hex.EncodeToString(self.batcher[:]), "topics": []string{"0x" + hex.EncodeToString(topic[:])}, "data": "0x" + strings.Join(words, "")}
	}
	word := func(v int64) string { return strings.TrimPrefix(testWordHex(big.NewInt(v)), "0x") }
	logs := []any{}
	items, used := self.runBatch(tx.data, tx.gas, self.mineExtraGas, true)
	// the gas the batch used, which chargeGas takes from the balance
	receipt["gasUsed"] = evm.HexQuantity(new(big.Int).SetUint64(used))
	for i, item := range items {
		switch item.outcome {
		case evm.ClaimBatchPaid:
			if !self.dropClaimedLog {
				logs = append(logs, self.testClaimedLog(self.vault2, item.claim, item.amount, self.batcher))
			}
			logs = append(logs, batcherLog(evm.ClaimPaidTopic, word(int64(i)), strings.TrimPrefix(testWordHex(item.amount), "0x")))
		case evm.ClaimBatchRefused:
			logs = append(logs, batcherLog(evm.ClaimRefusedTopic, word(int64(i)), hex.EncodeToString(item.selector)+strings.Repeat("0", 56)))
		default:
			logs = append(logs, batcherLog(evm.ClaimsNotAttemptedTopic, word(int64(i))))
			receipt["logs"] = logs
			return receipt
		}
	}
	receipt["logs"] = logs
	return receipt
}

// mine runs a sent claim: a refused one reverts with no effect and no log.
func (self *fakeVault2) mine(tx *fakeVault2Tx, txHash string) map[string]any {
	if tx.to == self.batcher && len(self.batcherCode) != 0 {
		return self.mineBatch(tx, txHash)
	}
	receipt := map[string]any{"transactionHash": txHash, "status": "0x0", "blockNumber": "0x11", "gasUsed": "0x39992", "logs": []any{}}
	if tx.to != self.vault2 || tx.value.Sign() != 0 {
		self.t.Errorf("a transaction to %x with value %s", tx.to, tx.value)
		return receipt
	}
	// the transaction consumes the nonce whatever it does
	self.nonce++
	c, amount, revert := self.runClaim(tx.data)
	if revert != nil {
		return receipt
	}
	self.claimed[[2]int64{c.noId, c.index}] = c.cumulative
	receipt["status"] = "0x1"
	if !self.dropClaimedLog {
		data := ""
		for _, v := range []*big.Int{big.NewInt(c.rootIndex), c.cumulative, amount, new(big.Int).SetBytes(tx.from[:])} {
			data += strings.TrimPrefix(testWordHex(v), "0x")
		}
		receipt["logs"] = []any{
			// another contract's log with the same shape is not vault2's
			map[string]any{"address": "0x" + strings.Repeat("99", 20), "data": "0x" + data, "topics": []string{
				"0x" + hex.EncodeToString(evm.LedgerClaimedTopic[:]), testWordHex(big.NewInt(c.noId)), testWordHex(big.NewInt(c.index)), "0x" + hex.EncodeToString(c.coldkey[:]),
			}},
			map[string]any{"address": "0x" + hex.EncodeToString(self.vault2[:]), "data": "0x" + data, "topics": []string{
				"0x" + hex.EncodeToString(evm.LedgerClaimedTopic[:]), testWordHex(big.NewInt(c.noId)), testWordHex(big.NewInt(c.index)), "0x" + hex.EncodeToString(c.coldkey[:]),
			}},
		}
	}
	return receipt
}

func (self *fakeVault2) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	body, _ := readAllBody(r)
	type request struct {
		Id     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	respond := func(req request) map[string]any {
		result, rpcErr := self.handle(req.Method, req.Params)
		res := map[string]any{"jsonrpc": "2.0", "id": req.Id}
		if rpcErr != nil {
			rpcError := map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
			if rpcErr.Data != nil {
				rpcError["data"] = rpcErr.Data
			}
			res["error"] = rpcError
		} else {
			res["result"] = result
		}
		return res
	}
	w.Header().Set("Content-Type", "application/json")
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		var reqs []request
		json.Unmarshal(body, &reqs)
		out := []map[string]any{}
		for _, req := range reqs {
			res := respond(req)
			if self.omitFromBatch != "" && self.calls[len(self.calls)-1].selector == self.omitFromBatch {
				continue
			}
			out = append(out, res)
		}
		json.NewEncoder(w).Encode(out)
		return
	}
	var req request
	json.Unmarshal(body, &req)
	json.NewEncoder(w).Encode(respond(req))
}

func testLedgerClaimAnswer(t *testing.T, coldkey [32]byte, entries ...map[string]any) []byte {
	accounts := []any{}
	for _, entry := range entries {
		accounts = append(accounts, entry)
	}
	return testLedgerJson(t, map[string]any{"coldkey": "0x" + hex.EncodeToString(coldkey[:]), "accounts": accounts})
}

// The fixture: pool 1 of vault2 has two finalized roots. In root 1, of five
// accounts, alice is account 2 with 123,456,789 rao, of which vault2 has
// paid 100,000,000; in root 0 she had 110,000,000.
type testV2Claim struct {
	alice     [32]byte
	aliceSs58 string
	chain     *fakeVault2
	ledger    *testLedgerService
	settings  *SnChainSettings
	proofs    [][]merkle.LedgerNode
	oldProofs [][]merkle.LedgerNode
	key       *secp.PrivateKey
}

func newTestV2Claim(t *testing.T) *testV2Claim {
	t.Helper()
	alice, _ := testAliceSs58(t)
	return newTestV2ClaimFor(t, alice)
}

// newTestV2ClaimFor is the fixture with the wallet coldkey alice.
func newTestV2ClaimFor(t *testing.T, alice [32]byte) *testV2Claim {
	t.Helper()
	aliceSs58, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	others := []testLedgerLeaf{{testColdkey(0x40), 5_000}, {testColdkey(0x50), 900_000_000}, {testColdkey(0x60), 7}, {testColdkey(0x70), 1}}
	oldRoot, oldTotal, oldProofs := buildTestLedgerTree([]testLedgerLeaf{others[0], others[1], {alice, testV2OldCumulative}})
	root, total, proofs := buildTestLedgerTree([]testLedgerLeaf{others[0], others[1], {alice, testV2Cumulative}, others[2], others[3]})
	chain := newFakeVault2(t)
	chain.roots[1] = []fakeVault2Root{{oldRoot, oldTotal, 3}, {root, total, 5}}
	chain.setClaimed(1, 2, testV2Paid)
	chainServer := httptest.NewServer(chain)
	t.Cleanup(chainServer.Close)

	ledger, ledgerServer := newTestLedgerService(t, http.StatusOK, testLedgerClaimAnswer(t, alice,
		testLedgerClaimEntry(testVault2, 1, 2, 1, testV2Cumulative, proofs[2], testV2Paid)))

	settings := SnTestnetChainSettings()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.Vault2Address = testVault2
	settings.ArtifactBaseUrl = ledgerServer.URL
	key, err := evm.PrivateKeyFromHex("0x4646464646464646464646464646464646464646464646464646464646464646")
	if err != nil {
		t.Fatal(err)
	}
	// the fake chain's nonces start afresh for the key other tests send with
	forgetGasKeySends()
	return &testV2Claim{alice: alice, aliceSs58: aliceSs58, chain: chain, ledger: ledger, settings: settings, proofs: proofs, oldProofs: oldProofs, key: key}
}

// the calldata of alice's claim in root rootIndex
func (self *testV2Claim) calldata(t *testing.T, rootIndex int64, cumulative int64, proof []merkle.LedgerNode) []byte {
	t.Helper()
	data, err := evm.PackLedgerClaim(1, uint64(rootIndex), 2, self.alice, big.NewInt(cumulative), proof)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// answer sets the ledger's answer to these accounts of alice.
func (self *testV2Claim) answer(t *testing.T, entries ...map[string]any) {
	self.ledger.answer(http.StatusOK, testLedgerClaimAnswer(t, self.alice, entries...))
}

// requireFailedOnly requires the claim to have failed once with a message
// starting with prefix, with nothing sent.
func (self *testV2Claim) requireFailedOnly(t *testing.T, events []testLedgerClaimEvent, noId int64, index int64, prefix string) {
	t.Helper()
	if len(events) != 1 || events[0].kind != "failed" || events[0].noId != noId || events[0].index != index || !strings.HasPrefix(events[0].message, prefix) {
		t.Fatalf("events %+v, want one failure of %d/%d with %q", events, noId, index, prefix)
	}
	if sent := self.chain.sentTxs(); len(sent) != 0 {
		t.Fatalf("%d transactions sent", len(sent))
	}
}

func (self *testV2Claim) requireClaimable(t *testing.T) {
	t.Helper()
	if paid := self.chain.paid(1, 2); paid != testV2Paid {
		t.Fatalf("vault2 paid %d, want %d: the account is no longer claimable", paid, testV2Paid)
	}
}

// addPool2 gives alice a second account, in pool 2 of vault2, the only
// account of a depth-0 tree, with nothing paid.
func (self *testV2Claim) addPool2(t *testing.T) map[string]any {
	t.Helper()
	root, total, proofs := buildTestLedgerTree([]testLedgerLeaf{{self.alice, 7_000_000_000}})
	self.chain.roots[2] = []fakeVault2Root{{root, total, 1}}
	if len(proofs[0]) != 0 {
		t.Fatal("a one-account tree has a proof")
	}
	return testLedgerClaimEntry(testVault2, 2, 0, 0, 7_000_000_000, proofs[0], 0)
}
