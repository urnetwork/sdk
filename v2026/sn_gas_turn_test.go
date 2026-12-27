package sdk

// A gas key's claims take turns at its nonce (sn_gas.go). On one device, a v1
// claim (SnClaim) and a v2 claim (SnLedgerClaim) started together, two of
// either kind started together (a second window), a v2 batch, or the smaller
// batch a short balance sends, beside a v1 claim, and the claims of two devices
// sharing the gas key each send with the nonces n and n + 1, on a chain whose
// transaction pool checks nonces as a node's does, also when its nonce reads
// come from a node that has not seen the first transaction yet. The turn ends
// at the broadcast, so neither claim waits for the other's receipt, and every
// way a claim ends gives it back. A transaction raises its key's nonce floor
// for its span only, a refused one never; and a claim whose time runs out while
// it waits for the turn sends nothing.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026/sn/evm"
)

// the v1 fixture's contracts (newTestV1Claim's)
const (
	testV1Vault       = "0x2222222222222222222222222222222222222222"
	testV1Coordinator = "0x1111111111111111111111111111111111111111"
)

// fakeNoncePool is a node's transaction pool in front of the v1 fake
// (fakeChain) and the v2 fake (fakeVault2), with one nonce for each sender.
// eth_getTransactionCount(pending) is the sender's mined transactions and those
// the pool holds next in a row. eth_sendRawTransaction refuses a transaction
// whose nonce is mined ("nonce too low"), or held for another transaction
// ("replacement transaction underpriced": the SDK never prices a claim up), or
// beyond the next one ("nonce too high": a node would hold it until the gap
// filled, which no test waits for), and otherwise holds it. A held transaction
// is mined when its receipt is first read, after its sender's lower nonces, by
// the fake of the contract it calls. Every other call goes to the fake of the
// contract it names.
type fakeNoncePool struct {
	t       *testing.T
	mutex   sync.Mutex
	v1      *fakeChain
	v2      *fakeVault2
	chainId *big.Int
	// the nonce each sender starts at, as the v2 fixture's
	firstNonce uint64
	mined      map[[20]byte]uint64
	held       map[[20]byte]map[uint64]*fakePoolTx
	byHash     map[string]*fakePoolTx
	landed     []*fakePoolTx
	refused    []string
	// the first nonce read waits up to pairWait for a second, and both answer
	// the pool's count when the second came, as two claims reading their
	// nonces at once do on a node; 0 waits for none
	pairWait time.Duration
	paired   bool
	waiting  chan uint64
	// no receipt is answered until this many broadcasts were tried, taken or
	// refused
	receiptsAfter int
	sendAttempts  int
	// each broadcast takes this long to reach the pool, and a nonce read
	// meanwhile does not count it
	broadcastDelay time.Duration
	// run once, as the first nonce read comes, before it is answered
	atFirstNonceRead func()
	// nonce reads come from another node than broadcasts, which counts a held
	// transaction only this long after the pool took it (gossip)
	readLag time.Duration
	// the next refuseSends broadcasts are refused with refuseMessage
	refuseSends   int
	refuseMessage string
	// nonce reads fail
	nonceReadsFail bool
	// a held transaction is mined no sooner than this after the pool took it,
	// as at the next block
	mineAfter time.Duration
}

type fakePoolTx struct {
	tx   *fakeVault2Tx
	raw  []byte
	hash string
	// when the pool took it
	heldAt time.Time
	// the fake that mined it, nil while it is held
	minedBy http.Handler
}

type fakePoolRequest struct {
	Id     json.RawMessage   `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

func newFakeNoncePool(t *testing.T, v1 *fakeChain, v2 *fakeVault2) *fakeNoncePool {
	return &fakeNoncePool{
		t:          t,
		v1:         v1,
		v2:         v2,
		chainId:    big.NewInt(SnChainIdTestnet),
		firstNonce: 5,
		mined:      map[[20]byte]uint64{},
		held:       map[[20]byte]map[uint64]*fakePoolTx{},
		byHash:     map[string]*fakePoolTx{},
	}
}

func (self *fakeNoncePool) minedOf(from [20]byte) uint64 {
	if n, ok := self.mined[from]; ok {
		return n
	}
	return self.firstNonce
}

func (self *fakeNoncePool) pending(from [20]byte) uint64 {
	n := self.minedOf(from)
	for self.held[from][n] != nil {
		n++
	}
	return n
}

// pendingAsRead is pending as a nonce read answers it, on the node that
// counts a held transaction readLag after the pool took it.
func (self *fakeNoncePool) pendingAsRead(from [20]byte) uint64 {
	n := self.minedOf(from)
	for held := self.held[from][n]; held != nil && !time.Now().Before(held.heldAt.Add(self.readLag)); held = self.held[from][n] {
		n++
	}
	return n
}

func (self *fakeNoncePool) answer(w http.ResponseWriter, id json.RawMessage, result any, rpcErr *evm.RpcError) {
	res := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		res["error"] = map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
	} else {
		res["result"] = result
	}
	json.NewEncoder(w).Encode(res)
}

// nonceRead answers eth_getTransactionCount(from, pending).
func (self *fakeNoncePool) nonceRead(from [20]byte) uint64 {
	self.mutex.Lock()
	hook := self.atFirstNonceRead
	self.atFirstNonceRead = nil
	self.mutex.Unlock()
	if hook != nil {
		hook()
	}
	self.mutex.Lock()
	if self.waiting != nil {
		// the second read: both answer the pool as it is now
		pending := self.pendingAsRead(from)
		self.waiting <- pending
		self.waiting = nil
		self.mutex.Unlock()
		return pending
	}
	if self.pairWait == 0 || self.paired {
		defer self.mutex.Unlock()
		return self.pendingAsRead(from)
	}
	self.paired = true
	waiting := make(chan uint64, 1)
	self.waiting = waiting
	self.mutex.Unlock()
	select {
	case pending := <-waiting:
		return pending
	case <-time.After(self.pairWait):
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if self.waiting == waiting {
		// no second read came
		self.waiting = nil
		return self.pendingAsRead(from)
	}
	// one came as the wait ended
	return <-waiting
}

func (self *fakeNoncePool) send(params []json.RawMessage) (any, *evm.RpcError) {
	var rawHex string
	json.Unmarshal(params[0], &rawHex)
	raw, err := evm.ParseHexBytes(rawHex)
	if err != nil {
		return nil, &evm.RpcError{Code: -32602, Message: err.Error()}
	}
	tx, err := decodeTestTx(raw, self.chainId)
	if err != nil {
		self.t.Errorf("sent transaction: %v", err)
		return nil, &evm.RpcError{Code: -32000, Message: err.Error()}
	}
	self.sendAttempts++
	hash := evm.Keccak256(raw)
	txHash := "0x" + hex.EncodeToString(hash[:])
	refuse := func(message string) (any, *evm.RpcError) {
		self.refused = append(self.refused, fmt.Sprintf("nonce %d to %x: %s", tx.nonce, tx.to, message))
		return nil, &evm.RpcError{Code: -32000, Message: message}
	}
	switch {
	case 0 < self.refuseSends:
		self.refuseSends--
		return refuse(self.refuseMessage)
	case self.byHash[txHash] != nil:
		return refuse("already known")
	case tx.nonce < self.minedOf(tx.from):
		return refuse("nonce too low")
	case self.held[tx.from][tx.nonce] != nil:
		return refuse("replacement transaction underpriced")
	case self.pending(tx.from) < tx.nonce:
		return refuse("nonce too high")
	}
	if self.held[tx.from] == nil {
		self.held[tx.from] = map[uint64]*fakePoolTx{}
	}
	held := &fakePoolTx{tx: tx, raw: raw, hash: txHash, heldAt: time.Now()}
	self.held[tx.from][tx.nonce] = held
	self.byHash[txHash] = held
	return txHash, nil
}

// pairNonceReads makes the first nonce read wait up to wait for a second.
func (self *fakeNoncePool) pairNonceReads(wait time.Duration) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.pairWait = wait
}

// lagReads makes nonce reads count a held transaction only lag after the pool
// took it.
func (self *fakeNoncePool) lagReads(lag time.Duration) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.readLag = lag
}

// refuse refuses the next count broadcasts with message.
func (self *fakeNoncePool) refuse(count int, message string) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.refuseSends, self.refuseMessage = count, message
}

// failNonceReads makes nonce reads fail, or answer again.
func (self *fakeNoncePool) failNonceReads(fail bool) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.nonceReadsFail = fail
}

// mineNoSoonerThan mines a held transaction no sooner than after after the pool
// took it, as at the next block.
func (self *fakeNoncePool) mineNoSoonerThan(after time.Duration) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.mineAfter = after
}

// dropNonce drops the transaction from `from` held with nonce, as a block does
// one the key cannot pay for, and says whether one was held.
func (self *fakeNoncePool) dropNonce(from [20]byte, nonce uint64) bool {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	held := self.held[from][nonce]
	if held == nil {
		return false
	}
	delete(self.byHash, held.hash)
	delete(self.held[from], nonce)
	return true
}

// drop drops the held transactions from `from`, as a pool drops one it will
// never mine, and returns how many it dropped.
func (self *fakeNoncePool) drop(from [20]byte) int {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	dropped := 0
	for nonce, held := range self.held[from] {
		delete(self.byHash, held.hash)
		delete(self.held[from], nonce)
		dropped++
	}
	return dropped
}

// startAtFirstNonceRead runs start as the first nonce read comes.
func (self *fakeNoncePool) startAtFirstNonceRead(start func()) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.atFirstNonceRead = start
}

// delayBroadcasts makes each broadcast take delay to reach the pool.
func (self *fakeNoncePool) delayBroadcasts(delay time.Duration) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.broadcastDelay = delay
}

// holdReceipts answers no receipt until count broadcasts were tried, taken or
// refused.
func (self *fakeNoncePool) holdReceipts(count int) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.receiptsAfter = count
}

// the transactions the pool held or mined, from every sender
func (self *fakeNoncePool) sentCount() int {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return len(self.byHash)
}

// the transactions mined from `from`, in order, and the node's refusals
func (self *fakeNoncePool) results(from [20]byte) ([]*fakePoolTx, []string) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	var landed []*fakePoolTx
	for _, held := range self.landed {
		if held.tx.from == from {
			landed = append(landed, held)
		}
	}
	return landed, append([]string(nil), self.refused...)
}

// recordingEpochClaimCallback records an SnClaim's progress in order, as
// recordingLedgerClaimCallback records an SnLedgerClaim's, with the epoch as
// the index.
type recordingEpochClaimCallback struct {
	recordingLedgerClaimCallback
}

// the events so far
func (self *recordingLedgerClaimCallback) recorded() []testLedgerClaimEvent {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return append([]testLedgerClaimEvent(nil), self.events...)
}

func newRecordingEpochClaimCallback() *recordingEpochClaimCallback {
	return &recordingEpochClaimCallback{recordingLedgerClaimCallback{done: make(chan struct{}, 1)}}
}

func (self *recordingEpochClaimCallback) Sent(epoch int64, txHash string) {
	self.add(testLedgerClaimEvent{kind: "sent", index: epoch, txHash: txHash})
}

func (self *recordingEpochClaimCallback) Confirmed(epoch int64, txHash string, amountRao int64) {
	self.add(testLedgerClaimEvent{kind: "confirmed", index: epoch, txHash: txHash, amount: amountRao})
}

func (self *recordingEpochClaimCallback) Failed(epoch int64, message string) {
	self.add(testLedgerClaimEvent{kind: "failed", index: epoch, message: message})
}

// alice's shares of v1 epochs 7 and 8: 1,234 and 2,000 basis points of 1 alpha
const (
	testV1Epoch7Rao = int64(123_400_000)
	testV1Epoch8Rao = int64(200_000_000)
)

// forgetGasKeySends forgets what every gas key sent, so the nonce floors
// start over: for a fake chain whose nonces start afresh, signed for with a key
// another test, or another fixture of the same test, sent with less than the
// span ago.
func forgetGasKeySends() {
	snGasKeyTurns.mutex.Lock()
	defer snGasKeyTurns.mutex.Unlock()
	snGasKeyTurns.sent = map[snGasKeyId][]snSentNonce{}
}

// setGasKeyInFlightSpan sets how long a sent transaction raises its key's
// nonce floor, for the test.
func setGasKeyInFlightSpan(t *testing.T, span time.Duration) {
	snGasKeyTurns.mutex.Lock()
	before := snGasKeyTurns.span
	snGasKeyTurns.span = span
	snGasKeyTurns.mutex.Unlock()
	t.Cleanup(func() {
		snGasKeyTurns.mutex.Lock()
		defer snGasKeyTurns.mutex.Unlock()
		snGasKeyTurns.span = before
	})
}

// the order of claimBoth
var testClaimOrders = []struct {
	name    string
	v1First bool
}{{"the v1 claim first", true}, {"the v2 claim first", false}}

// the landed transaction to `to`
func landedTo(t *testing.T, landed []*fakePoolTx, to [20]byte) *fakePoolTx {
	t.Helper()
	for _, held := range landed {
		if held.tx.to == to {
			return held
		}
	}
	t.Fatalf("no transaction to %x landed", to)
	return nil
}

// testTurnWaitBudget is the time of a claim that waits for a turn another
// holds: far more than its reads before the turn take, so its time runs out
// while it waits.
const testTurnWaitBudget = 3 * time.Second

// runOutOfTime runs claim with a context that ends after testTurnWaitBudget,
// and fails when the claim has not returned long after: a wait for the turn
// that its context does not end.
func runOutOfTime(t *testing.T, claim func(ctx context.Context)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTurnWaitBudget)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		claim(ctx)
	}()
	select {
	case <-done:
	case <-time.After(10 * testTurnWaitBudget):
		t.Fatal("a claim waiting for the gas key's turn went on after its time ran out")
	}
}

// The turns themselves: one at a time for an address, none between
// addresses, a wait that ctx ends takes nothing, and a release called twice
// gives back only its own turn.
func TestSnKeyTurns(t *testing.T) {
	turns := newSnKeyTurns()
	a, b := snGasKeyId{chainId: SnChainIdTestnet, address: [20]byte{0xa}}, snGasKeyId{chainId: SnChainIdTestnet, address: [20]byte{0xb}}
	turnA, err := turns.take(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if turnB, err := turns.take(context.Background(), b); err != nil {
		t.Fatalf("another address waited: %v", err)
	} else {
		turnB.release()
	}

	// a wait that ctx ends takes nothing
	waitEnds := func(what string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		ended := make(chan error, 1)
		go func() {
			_, err := turns.take(ctx, a)
			ended <- err
		}()
		select {
		case err := <-ended:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%s: %v", what, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the wait went on after its context ended", what)
		}
	}
	waitEnds("a taken turn was taken again")
	// a context already ended takes no turn, not even a free one (a select
	// with both ready would take it half the time)
	ended, end := context.WithCancel(context.Background())
	end()
	for i := 0; i < 100; i++ {
		if turn, err := turns.take(ended, b); err == nil {
			turn.release()
			t.Fatal("a context already ended took a free turn")
		} else if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}

	// the next waits for the release
	taken := make(chan *snGasKeyTurn, 1)
	go func() {
		turn, err := turns.take(context.Background(), a)
		if err != nil {
			t.Error(err)
		}
		taken <- turn
	}()
	select {
	case <-taken:
		t.Fatal("a taken turn was taken again")
	case <-time.After(100 * time.Millisecond):
	}
	turnA.release()
	var turnNext *snGasKeyTurn
	select {
	case turnNext = <-taken:
	case <-time.After(5 * time.Second):
		t.Fatal("the released turn was not taken")
	}

	// a second release of the first turn gives back nothing of the next's
	turnA.release()
	waitEnds("a release called twice gave back the next turn")
	turnNext.release()
	if turn, err := turns.take(context.Background(), a); err != nil {
		t.Fatal(err)
	} else {
		turn.release()
	}

	// a transaction sent raises its key's nonce floor on its chain for the
	// span, and nothing of the same key's on another chain, whose turn is its
	// own too
	turn, err := turns.take(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	turn.nonceRead, turn.nonceNext = true, 9
	turn.sent()
	mainnet := snGasKeyId{chainId: SnChainIdMainnet, address: a.address}
	if other, err := turns.take(context.Background(), mainnet); err != nil {
		t.Fatalf("another chain's turn waited: %v", err)
	} else {
		other.release()
	}
	turn.release()
	if floor := turns.floor(a, time.Now()); floor != 10 {
		t.Fatalf("the floor %d, want 10", floor)
	}
	if floor := turns.floor(mainnet, time.Now()); floor != 0 {
		t.Fatalf("another chain's floor %d", floor)
	}
	if floor := turns.floor(a, time.Now().Add(turns.span)); floor != 0 {
		t.Fatalf("the floor %d past the span", floor)
	}
}

func newTestGasKeyClaims(t *testing.T, v2 *testV2Claim) *testGasKeyClaims {
	t.Helper()
	raw7, hash7, root7 := buildTestArtifact(t, 7, 3, [][32]byte{v2.alice, testColdkey(0x40)}, []uint64{1234, 8766})
	raw8, hash8, root8 := buildTestArtifact(t, 8, 3, [][32]byte{v2.alice, testColdkey(0x40)}, []uint64{2000, 8000})
	vault, _ := evm.ParseAddress(testV1Vault)
	coordinator, _ := evm.ParseAddress(testV1Coordinator)
	v1 := &fakeChain{
		t: t, block: 1000, currentEpoch: 9, vault: vault, coordinator: coordinator,
		entitlements: map[int64]*evm.Entitlement{
			7: {PayoutRoot: root7, ArtifactHash: hash7, Funded: big.NewInt(1_000_000_000), Total: big.NewInt(1_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
			8: {PayoutRoot: root8, ArtifactHash: hash8, Funded: big.NewInt(1_000_000_000), Total: big.NewInt(1_000_000_000), Claimed: big.NewInt(0), ExpiryBlock: 5000, Status: evm.StatusFinalized},
		},
		claimed:  map[string]bool{},
		receipts: map[string]bool{},
	}
	artifacts := map[string][]byte{hex.EncodeToString(hash7[:]): raw7, hex.EncodeToString(hash8[:]): raw8}
	pool := newFakeNoncePool(t, v1, v2.chain)
	chainServer := httptest.NewServer(pool)
	t.Cleanup(chainServer.Close)
	host := httptest.NewServer(testApiHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sn/artifact" {
			v2.ledger.ServeHTTP(w, r)
			return
		}
		raw, ok := artifacts[strings.TrimPrefix(r.URL.Query().Get("hash"), "sha256:")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw)
	})))
	t.Cleanup(host.Close)

	settings := v2.settings.Copy()
	settings.SetRpcUrls(nil)
	settings.AddRpcUrl(chainServer.URL)
	settings.VaultAddress = testV1Vault
	settings.CoordinatorAddress = testV1Coordinator
	settings.NoId = "3"
	settings.ArtifactBaseUrl = ""
	space, localState := testingLogoutCauseSpace(t, host.URL)
	if err := localState.SetSnChainSettings(settings); err != nil {
		t.Fatal(err)
	}
	ctx, api := newTestApiForURL(t, host.URL)
	device := &snDevice{ctx: ctx, networkSpace: space, api: func() *Api { return api }, clientId: connect.NewId(), state: newDeviceSn()}
	device.setSnWallet(&SnWallet{ColdkeySs58: v2.aliceSs58})
	gasKey, err := evm.ParseAddress(device.GetSnGasKey().Address)
	if err != nil {
		t.Fatal(err)
	}
	return &testGasKeyClaims{v2: v2, v1: v1, pool: pool, device: device, gasKey: gasKey, space: space, api: api}
}

// Two v1 claims started together (a second window's Claim) take turns too and
// land with the nonces 5 and 6. The v1 fake pays every claim it mines, where the
// vault would revert the second as AlreadyClaimed, for its nonce all the same.
func TestTwoSnClaimsTakeTurnsAtTheNonce(t *testing.T) {
	f := newTestGasKeyClaims(t, newTestV2Claim(t))
	f.pool.pairNonceReads(time.Second)
	f.pool.delayBroadcasts(200 * time.Millisecond)
	epochs := NewInt64List()
	epochs.Add(7)
	first, second := newRecordingEpochClaimCallback(), newRecordingEpochClaimCallback()
	f.pool.startAtFirstNonceRead(func() { f.device.SnClaim(epochs, second) })
	f.device.SnClaim(epochs, first)
	claims := [][]testLedgerClaimEvent{first.wait(t), second.wait(t)}
	landed := f.requireLanded(t, 2)
	for i, claim := range claims {
		want := []testLedgerClaimEvent{
			{kind: "sent", index: 7, txHash: landed[i].hash},
			{kind: "confirmed", index: 7, txHash: landed[i].hash, amount: testV1Epoch7Rao},
			{kind: "done"},
		}
		if !reflect.DeepEqual(claim, want) {
			t.Fatalf("claim %d %+v, want %+v (the first claim takes the turn first)", i, claim, want)
		}
	}
}

// the fake of the contract `to`: v1's vault and coordinator, else v2's
func (self *fakeNoncePool) fakeOf(to [20]byte) http.Handler {
	if to == self.v1.vault || to == self.v1.coordinator {
		return self.v1
	}
	return self.v2
}

// the fake a call goes to: by the contract it names, else by its method
func (self *fakeNoncePool) target(req fakePoolRequest) http.Handler {
	switch req.Method {
	case "eth_call", "eth_estimateGas":
		var msg struct {
			To string `json:"to"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params[0], &msg) == nil {
			if to, err := evm.ParseAddress(msg.To); err == nil {
				return self.fakeOf(to)
			}
		}
	case "eth_blockNumber", "eth_chainId":
		return self.v1
	}
	return self.v2
}

func (self *fakeNoncePool) forward(handler http.Handler, body []byte) []byte {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
	return recorder.Body.Bytes()
}

// mine runs the held transaction through the fake of the contract it calls.
func (self *fakeNoncePool) mine(held *fakePoolTx) {
	held.minedBy = self.fakeOf(held.tx.to)
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "eth_sendRawTransaction", "params": []string{"0x" + hex.EncodeToString(held.raw)}})
	var res struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(self.forward(held.minedBy, body), &res); err != nil || res.Result != held.hash {
		self.t.Errorf("mining nonce %d: %q, %v", held.tx.nonce, res.Result, err)
	}
	self.landed = append(self.landed, held)
}

// receipt answers eth_getTransactionReceipt, mining the transaction first
func (self *fakeNoncePool) receipt(w http.ResponseWriter, req fakePoolRequest, body []byte) {
	var txHash string
	json.Unmarshal(req.Params[0], &txHash)
	held := self.byHash[strings.ToLower(txHash)]
	if held == nil || self.sendAttempts < self.receiptsAfter {
		self.answer(w, req.Id, nil, nil)
		return
	}
	if held.minedBy == nil && time.Since(held.heldAt) < self.mineAfter {
		self.answer(w, req.Id, nil, nil)
		return
	}
	from := held.tx.from
	for held.minedBy == nil {
		next := self.held[from][self.minedOf(from)]
		if next == nil {
			// a gap below it: never, with the refusals of send
			self.answer(w, req.Id, nil, nil)
			return
		}
		self.mine(next)
		delete(self.held[from], next.tx.nonce)
		self.mined[from] = next.tx.nonce + 1
	}
	w.Write(self.forward(held.minedBy, body))
}

func (self *fakeNoncePool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := readAllBody(r)
	w.Header().Set("Content-Type", "application/json")
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		// a batch of eth_calls, to the contract the first names
		var reqs []fakePoolRequest
		json.Unmarshal(body, &reqs)
		var target http.Handler = self.v2
		if len(reqs) > 0 {
			target = self.target(reqs[0])
		}
		self.mutex.Lock()
		defer self.mutex.Unlock()
		w.Write(self.forward(target, body))
		return
	}
	var req fakePoolRequest
	json.Unmarshal(body, &req)
	switch req.Method {
	case "eth_getTransactionCount":
		self.mutex.Lock()
		fail := self.nonceReadsFail
		self.mutex.Unlock()
		if fail {
			self.answer(w, req.Id, nil, &evm.RpcError{Code: -32000, Message: "nonce unavailable"})
			return
		}
		var address string
		json.Unmarshal(req.Params[0], &address)
		from, err := evm.ParseAddress(address)
		if err != nil {
			self.answer(w, req.Id, nil, &evm.RpcError{Code: -32602, Message: err.Error()})
			return
		}
		self.answer(w, req.Id, evm.HexQuantity(new(big.Int).SetUint64(self.nonceRead(from))), nil)
	case "eth_sendRawTransaction":
		self.mutex.Lock()
		delay := self.broadcastDelay
		self.mutex.Unlock()
		time.Sleep(delay)
		self.mutex.Lock()
		defer self.mutex.Unlock()
		result, rpcErr := self.send(req.Params)
		self.answer(w, req.Id, result, rpcErr)
	case "eth_getTransactionReceipt":
		self.mutex.Lock()
		defer self.mutex.Unlock()
		self.receipt(w, req, body)
	default:
		self.mutex.Lock()
		defer self.mutex.Unlock()
		w.Write(self.forward(self.target(req), body))
	}
}

// testGasKeyClaims is one device whose gas key claims both ways: alice's v1
// share of epoch 7 (newTestV1Claim's) and her settlement v2 accounts (the v2
// fixture's), with every chain call through one fakeNoncePool and the v1
// artifact and the v2 ledger on the network space's api host.
type testGasKeyClaims struct {
	v2     *testV2Claim
	v1     *fakeChain
	pool   *fakeNoncePool
	device *snDevice
	gasKey [20]byte
	// the device's network space and api, for another device on them
	space *NetworkSpace
	api   *Api
}

// anotherDevice is a device of its own on the same network space, so with the
// same local state and gas key, as a DeviceLocal and a DeviceRemote in one
// process are.
func (self *testGasKeyClaims) anotherDevice() *snDevice {
	return &snDevice{ctx: self.device.ctx, networkSpace: self.space, api: func() *Api { return self.api }, clientId: connect.NewId(), state: newDeviceSn()}
}

// the gas key's nonces on the fixture's chain
func (self *testGasKeyClaims) keyId() snGasKeyId {
	return snGasKeyId{chainId: SnChainIdTestnet, address: self.gasKey}
}

// requireTurnFree requires the gas key's turn to be free.
func (self *testGasKeyClaims) requireTurnFree(t *testing.T, after string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	turn, err := snGasKeyTurns.take(ctx, self.keyId())
	if err != nil {
		t.Fatalf("after %s the gas key's turn was still taken: %v", after, err)
	}
	turn.release()
}

// requireFloor requires the gas key's nonce floor to be want: one past the
// highest nonce it sent less than the span ago, 0 with none.
func (self *testGasKeyClaims) requireFloor(t *testing.T, want uint64, after string) {
	t.Helper()
	if floor := snGasKeyTurns.floor(self.keyId(), time.Now()); floor != want {
		t.Fatalf("after %s the nonce floor is %d, want %d", after, floor, want)
	}
}

// sentAt is when the gas key's one transaction still raising its nonce floor
// was sent.
func (self *testGasKeyClaims) sentAt(t *testing.T) time.Time {
	t.Helper()
	snGasKeyTurns.mutex.Lock()
	defer snGasKeyTurns.mutex.Unlock()
	sent := snGasKeyTurns.sent[self.keyId()]
	if len(sent) != 1 {
		t.Fatalf("%d sent transactions raise the floor, want 1", len(sent))
	}
	return sent[0].at
}

// requireLanded requires the gas key's transactions to have landed with the
// nonces 5, 6, … in turn, none refused, and returns them.
func (self *testGasKeyClaims) requireLanded(t *testing.T, count int) []*fakePoolTx {
	t.Helper()
	landed, refused := self.pool.results(self.gasKey)
	var nonces []uint64
	for _, held := range landed {
		nonces = append(nonces, held.tx.nonce)
	}
	var want []uint64
	for i := 0; i < count; i++ {
		want = append(want, 5+uint64(i))
	}
	if len(refused) != 0 || !reflect.DeepEqual(nonces, want) {
		t.Fatalf("the gas key's transactions landed with the nonces %v, want %v; the node refused %q", nonces, want, refused)
	}
	return landed
}
