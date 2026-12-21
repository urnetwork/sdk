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
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sdk/sn/evm"
	"github.com/urnetwork/sdk/sn/merkle"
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
