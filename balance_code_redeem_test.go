package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect"
)

// A redeem answer, decoded as the server sends it.
func balanceCodeRedeemAnswer(t *testing.T, body string) *RedeemBalanceCodeResult {
	t.Helper()
	var result RedeemBalanceCodeResult
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return &result
}

// The network's redeemed-code list, decoded as the server sends it.
func balanceCodeRedeemList(t *testing.T, body string) *RedeemedBalanceCodeList {
	t.Helper()
	var result GetNetworkRedeemedBalanceCodesResult
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return result.BalanceCodes
}

const (
	// a code as the server mints it (26 base32 characters), and as a card
	// prints it, in groups and in lower case
	balanceCodeRedeemTestSecret = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	balanceCodeRedeemTestTyped  = "abcd efgh-ijkl mnop qrst uvwx yz"
	// the server's refusals
	balanceCodeRedeemTestUnknown  = `{"error":{"message":"Unknown balance code."}}`
	balanceCodeRedeemTestRedeemed = `{"error":{"message":"Balance code already redeemed."}}`
	// the network's list with the code as a data code, and as a gift's year
	balanceCodeRedeemTestDataList = `{"balance_codes":[{"secret":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","kind":"data","balance_byte_count":1000000000}]}`
	balanceCodeRedeemTestGiftList = `{"balance_codes":[{"secret":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","kind":"pro_gift","balance_byte_count":0,"end_time":"2027-12-08T00:00:00Z","pro_days":365}]}`
	balanceCodeRedeemTestNoList   = `{"balance_codes":[]}`
)

// A credited redeem: a data code's bytes, or a gift code's year with no bytes.
func TestBalanceCodeRedeemClassificationForACreditedRedeem(t *testing.T) {
	data := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, `{"transfer_balance":{"balance_byte_count":1000000000}}`), nil, balanceCodeRedeemTestTyped)
	if data.Outcome != BalanceCodeRedeemOutcomeRedeemed || data.AddedByteCount != 1000000000 || data.Pro != nil {
		t.Errorf("a data code = %+v", data)
	}
	gift := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, `{"transfer_balance":{"balance_byte_count":0},"pro":{"start_time":"2026-12-08T00:00:00Z","end_time":"2027-12-08T00:00:00Z","queued":true}}`), nil, balanceCodeRedeemTestTyped)
	if gift.Outcome != BalanceCodeRedeemOutcomeRedeemed || gift.AddedByteCount != 0 || gift.Pro == nil || !gift.Pro.Queued || gift.Pro.StartTime == nil {
		t.Errorf("a gift code = %+v", gift)
	}
}

// A data code this network already redeemed is "already redeemed", with no
// bytes, however it is typed: its data is already on the balance. Apple
// confirmed it as a fresh redeem with its bytes.
func TestBalanceCodeRedeemClassificationForADataCodeAlreadyHeld(t *testing.T) {
	list := balanceCodeRedeemList(t, balanceCodeRedeemTestDataList)
	for _, answer := range []*RedeemBalanceCodeResult{
		balanceCodeRedeemAnswer(t, balanceCodeRedeemTestUnknown),
		// a retry of a redeem whose answer was lost
		nil,
	} {
		classification := BalanceCodeRedeemClassificationFor(answer, list, balanceCodeRedeemTestTyped)
		if classification.Outcome != BalanceCodeRedeemOutcomeAlreadyRedeemed || classification.AddedByteCount != 0 || classification.Pro != nil {
			t.Errorf("answer %+v: %+v", answer, classification)
		}
	}
}

// A gift code this network already holds, after a refusal or a lost answer,
// is redeemed: its year of Pro is this network's, with only its end known.
func TestBalanceCodeRedeemClassificationForAGiftAlreadyHeld(t *testing.T) {
	list := balanceCodeRedeemList(t, balanceCodeRedeemTestGiftList)
	for _, answer := range []*RedeemBalanceCodeResult{
		balanceCodeRedeemAnswer(t, balanceCodeRedeemTestRedeemed),
		nil,
	} {
		classification := BalanceCodeRedeemClassificationFor(answer, list, balanceCodeRedeemTestTyped)
		if classification.Outcome != BalanceCodeRedeemOutcomeRedeemed || classification.Pro == nil ||
			classification.Pro.StartTime != nil || classification.Pro.EndTime == nil || classification.Pro.Queued ||
			classification.AddedByteCount != 0 {
			t.Errorf("answer %+v: %+v", answer, classification)
		}
	}
}

// No answer, and the code is not on the network's list (or the list did not
// load): unknown, never invalid, since the redeem may have committed. Apple
// showed "Invalid balance code".
func TestBalanceCodeRedeemClassificationForATransportFailure(t *testing.T) {
	for _, list := range []*RedeemedBalanceCodeList{nil, balanceCodeRedeemList(t, balanceCodeRedeemTestNoList)} {
		if classification := BalanceCodeRedeemClassificationFor(nil, list, balanceCodeRedeemTestTyped); classification.Outcome != BalanceCodeRedeemOutcomeUnknown {
			t.Errorf("list %v: %+v", list, classification)
		}
	}
	// an answer with neither a balance nor a refusal is no answer either
	if classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, `{}`), nil, balanceCodeRedeemTestTyped); classification.Outcome != BalanceCodeRedeemOutcomeUnknown {
		t.Errorf("an empty answer: %+v", classification)
	}
}

// A code the server says is redeemed that is not on this network's list
// (another network redeemed the gift) is "already redeemed". Apple called it
// invalid.
func TestBalanceCodeRedeemClassificationForAnotherNetworksCode(t *testing.T) {
	for _, list := range []*RedeemedBalanceCodeList{nil, balanceCodeRedeemList(t, balanceCodeRedeemTestNoList)} {
		classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, balanceCodeRedeemTestRedeemed), list, balanceCodeRedeemTestTyped)
		if classification.Outcome != BalanceCodeRedeemOutcomeAlreadyRedeemed {
			t.Errorf("list %v: %+v", list, classification)
		}
	}
}

// The server's other refusals: invalid with its words, and the discounted
// gift pack's two, whose codes the apps word themselves.
func TestBalanceCodeRedeemClassificationForARefusal(t *testing.T) {
	list := balanceCodeRedeemList(t, balanceCodeRedeemTestNoList)
	invalid := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, balanceCodeRedeemTestUnknown), list, balanceCodeRedeemTestTyped)
	if invalid.Outcome != BalanceCodeRedeemOutcomeInvalid || invalid.RefusalMessage != "Unknown balance code." {
		t.Errorf("an unknown code = %+v", invalid)
	}
	cases := []struct {
		body string
		want string
	}{
		{`{"error":{"message":"This gift can't be redeemed here.","code":"gift_own_gift"}}`, BalanceCodeRedeemOutcomeOwnGift},
		{`{"error":{"message":"This gift can't be redeemed here.","code":"gift_welcome_offer"}}`, BalanceCodeRedeemOutcomeWelcomeOffer},
	}
	for _, c := range cases {
		if classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, c.body), list, balanceCodeRedeemTestTyped); classification.Outcome != c.want || classification.RefusalMessage != "" {
			t.Errorf("%s: %+v, want %s", c.body, classification, c.want)
		}
	}
}

// The code is found on the list as the server reads a typed code.
func TestNormalizeBalanceCodeSecretIsExported(t *testing.T) {
	if got := NormalizeBalanceCodeSecret(balanceCodeRedeemTestTyped); got != balanceCodeRedeemTestSecret {
		t.Errorf("NormalizeBalanceCodeSecret(%q) = %q", balanceCodeRedeemTestTyped, got)
	}
	// 0, 1 and 8 read as the O, I and B they pass for on a card
	if got := NormalizeBalanceCodeSecret("0-1-8"); got != "OIB" {
		t.Errorf("NormalizeBalanceCodeSecret(0-1-8) = %q", got)
	}
}

// The flow against a server: a credited redeem answers without reading the
// list; anything else reads the list first, and a transport failure is
// classified, never an error.
func TestRedeemBalanceCodeAndClassify(t *testing.T) {
	cases := []struct {
		name string
		// the redeem's status and answer
		redeemStatus int
		redeemBody   string
		listBody     string
		want         string
		wantList     bool
	}{
		{"credited", http.StatusOK, `{"transfer_balance":{"balance_byte_count":1000000000}}`, balanceCodeRedeemTestNoList, BalanceCodeRedeemOutcomeRedeemed, false},
		{"a data code already held", http.StatusOK, balanceCodeRedeemTestUnknown, balanceCodeRedeemTestDataList, BalanceCodeRedeemOutcomeAlreadyRedeemed, true},
		{"another network's gift", http.StatusOK, balanceCodeRedeemTestRedeemed, balanceCodeRedeemTestNoList, BalanceCodeRedeemOutcomeAlreadyRedeemed, true},
		{"a lost answer for a gift", http.StatusInternalServerError, `boom`, balanceCodeRedeemTestGiftList, BalanceCodeRedeemOutcomeRedeemed, true},
		{"a lost answer", http.StatusInternalServerError, `boom`, balanceCodeRedeemTestNoList, BalanceCodeRedeemOutcomeUnknown, true},
		{"an unknown code", http.StatusOK, balanceCodeRedeemTestUnknown, balanceCodeRedeemTestNoList, BalanceCodeRedeemOutcomeInvalid, true},
	}
	for _, c := range cases {
		var redeemSecret atomic.Value
		var listRequests atomic.Int32
		api := newTestPaymentApi(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/subscription/redeem-balance-code":
				var args RedeemBalanceCodeArgs
				json.NewDecoder(r.Body).Decode(&args)
				redeemSecret.Store(args.Secret)
				w.WriteHeader(c.redeemStatus)
				fmt.Fprint(w, c.redeemBody)
			case "/account/balance-codes":
				listRequests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, c.listBody)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		callback, results := connect.NewBlockingApiCallback[*BalanceCodeRedeemClassification](context.Background())
		api.RedeemBalanceCodeAndClassify(balanceCodeRedeemTestTyped, callback)
		r := awaitApiResult(t, results, c.name+": never answered")
		if r.Error != nil || r.Result == nil {
			t.Fatalf("%s: error %v, result %v", c.name, r.Error, r.Result)
		}
		if r.Result.Outcome != c.want {
			t.Errorf("%s: outcome %s, want %s", c.name, r.Result.Outcome, c.want)
		}
		if got := 0 < listRequests.Load(); got != c.wantList {
			t.Errorf("%s: read the list %t, want %t", c.name, got, c.wantList)
		}
		// the code goes as typed: the server tries it as given first
		if got := redeemSecret.Load(); got != balanceCodeRedeemTestTyped {
			t.Errorf("%s: redeemed %v", c.name, got)
		}
	}
}
