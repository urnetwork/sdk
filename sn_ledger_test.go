package sdk

// The v2 balances the apps show (VERSION2-FINAL.md §11, CL-2): the accounts
// from GET /sn/ledger/account in every state, beside the v1 entitlements read
// as before, and "unavailable" rather than zero when the ledger cannot be
// read or answers with something malformed.

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk/sn/ss58"
)

// A ledger service answering GET /sn/ledger/account with the status and body
// it holds, recording each request.
type testLedgerService struct {
	mutex    sync.Mutex
	status   int
	body     []byte
	requests []string
}

func (self *testLedgerService) answer(status int, body []byte) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.status = status
	self.body = body
}

func (self *testLedgerService) takeRequests() []string {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	requests := self.requests
	self.requests = nil
	return requests
}

func (self *testLedgerService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if r.URL.Path != "/sn/ledger/account" {
		http.NotFound(w, r)
		return
	}
	// the read is public: it never carries a credential
	self.requests = append(self.requests, r.Method+" "+r.RequestURI+" "+r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(self.status)
	w.Write(self.body)
}

func newTestLedgerService(t *testing.T, status int, body []byte) (*testLedgerService, *httptest.Server) {
	t.Helper()
	ledger := &testLedgerService{}
	ledger.answer(status, body)
	server := httptest.NewServer(ledger)
	t.Cleanup(server.Close)
	return ledger, server
}

const testLedgerVault = "0xabababababababababababababababababababab"

// One pool in each state the apps show: pool 1 paid in part, with a pending
// root above it; pool 2 paid in full, with no pending root; pool 3 only in the
// pending root; pool 4 never paid, at depth 0, above 2^53.
func testLedgerDocument(coldkey [32]byte) map[string]any {
	return map[string]any{
		"coldkey": "0x" + hex.EncodeToString(coldkey[:]),
		"accounts": []any{
			map[string]any{
				"vault": testLedgerVault, "no_id": 1, "index": 42, "root_index": 3,
				"cumulative": "123456789",
				"proof": []any{
					map[string]any{"hash": "0x" + strings.Repeat("01", 32), "sum": "5"},
					map[string]any{"hash": "0x" + strings.Repeat("2e", 32), "sum": "900000000"},
				},
				"claimed": "100000000", "pending_cumulative": "130000000",
			},
			map[string]any{
				"vault": testLedgerVault, "no_id": 2, "index": 0, "root_index": 0,
				"cumulative": "5000000000",
				"proof":      []any{map[string]any{"hash": "0x" + strings.Repeat("03", 32), "sum": "0"}},
				"claimed":    "5000000000", "pending_cumulative": nil,
			},
			map[string]any{
				"vault": testLedgerVault, "no_id": 3, "index": 7, "root_index": nil,
				"cumulative": "0", "proof": nil,
				"claimed": "0", "pending_cumulative": "777",
			},
			map[string]any{
				"vault": "0x" + strings.Repeat("cd", 20), "no_id": 4, "index": 1, "root_index": 0,
				"cumulative": "9007199254740993", "proof": []any{},
				"claimed": "0", "pending_cumulative": nil,
			},
		},
	}
}

func testLedgerJson(t *testing.T, document any) []byte {
	t.Helper()
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testAliceSs58(t *testing.T) ([32]byte, string) {
	t.Helper()
	alice := testColdkey(1)
	address, err := ss58.Encode(alice, SnSs58Prefix)
	if err != nil {
		t.Fatal(err)
	}
	return alice, address
}

// testReadClaims waits for one v1 claims read.
func testReadClaims(t *testing.T, device *snDevice) *SnClaimsResult {
	t.Helper()
	results := make(chan *SnClaimsResult, 1)
	device.SnClaims(connect.NewApiCallback(func(result *SnClaimsResult, err error) {
		if err != nil {
			t.Errorf("claims read error: %v", err)
		}
		results <- result
	}))
	select {
	case result := <-results:
		return result
	case <-time.After(testingScaled(60 * time.Second)):
		t.Fatal("the claims read did not call back")
		return nil
	}
}

// The ledger's answer from epoch 8 (sn api/operator.yml's examples): the
// operator's pool and its capture the flag pool, each with its kind and label.
func testCtfLedgerDocument(coldkey [32]byte) map[string]any {
	return map[string]any{
		"coldkey": "0x" + hex.EncodeToString(coldkey[:]),
		"accounts": []any{
			map[string]any{
				"vault": testLedgerVault, "no_id": 1, "kind": "pool", "label": "Pool 1", "index": 6, "root_index": 4,
				"cumulative": "4211936625",
				"proof":      []any{map[string]any{"hash": "0x" + strings.Repeat("2e", 32), "sum": "18822104577"}},
				"claimed":    "3110220000", "pending_cumulative": "4592881205",
			},
			map[string]any{
				"vault": testLedgerVault, "no_id": int64(4294967297), "kind": "ctf", "label": "Capture the flag", "index": 3, "root_index": 0,
				"cumulative": "48025660",
				"proof":      []any{map[string]any{"hash": "0x" + strings.Repeat("43", 32), "sum": "96051320"}},
				"claimed":    "0", "pending_cumulative": "124866716",
			},
		},
		"unavailable_pools": []any{},
	}
}
