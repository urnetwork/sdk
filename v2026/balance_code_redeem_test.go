package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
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
	// the server's refusals: a redeemed code's with its code, and as a
	// server before the code words it
	balanceCodeRedeemTestUnknown         = `{"error":{"message":"Unknown balance code."}}`
	balanceCodeRedeemTestRedeemed        = `{"error":{"code":"already_redeemed","message":"Balance code already redeemed."}}`
	balanceCodeRedeemTestRedeemedInWords = `{"error":{"message":"Balance code already redeemed."}}`
	// the network's list with the code as a data code, and as a gift's year
	balanceCodeRedeemTestDataList = `{"balance_codes":[{"secret":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","kind":"data","balance_byte_count":1000000000}]}`
	balanceCodeRedeemTestGiftList = `{"balance_codes":[{"secret":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","kind":"pro_gift","balance_byte_count":0,"end_time":"2027-12-08T00:00:00Z","pro_days":365}]}`
	balanceCodeRedeemTestNoList   = `{"balance_codes":[]}`
	// no codes, as a server may send them
	balanceCodeRedeemTestNullList = `{"balance_codes":null}`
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
// is redeemed: its year of Pro is this network's, the year the list gives
// (its end, and its start pro_days before), queued while that start is
// ahead. Before, the year had only its end, so a queued year read as one
// that starts now.
func TestBalanceCodeRedeemClassificationForAGiftAlreadyHeld(t *testing.T) {
	list := balanceCodeRedeemList(t, balanceCodeRedeemTestGiftList)
	end := time.Date(2027, 12, 8, 0, 0, 0, 0, time.UTC)
	start := end.Add(-365 * 24 * time.Hour)
	for _, c := range []struct {
		now    time.Time
		queued bool
	}{
		{start.Add(time.Hour), false},
		// a minute's slack: a year that starts now is not queued
		{start.Add(-30 * time.Second), false},
		{start.Add(-30 * 24 * time.Hour), true},
	} {
		for _, answer := range []*RedeemBalanceCodeResult{
			balanceCodeRedeemAnswer(t, balanceCodeRedeemTestRedeemed),
			balanceCodeRedeemAnswer(t, balanceCodeRedeemTestRedeemedInWords),
			nil,
		} {
			classification := balanceCodeRedeemClassificationAt(answer, list, balanceCodeRedeemTestTyped, c.now)
			if classification.Outcome != BalanceCodeRedeemOutcomeRedeemed || classification.Pro == nil ||
				classification.Pro.StartTime == nil || !classification.Pro.StartTime.toTime().Equal(start) ||
				classification.Pro.EndTime == nil || !classification.Pro.EndTime.toTime().Equal(end) ||
				classification.Pro.Queued != c.queued || classification.AddedByteCount != 0 {
				t.Errorf("now %s, answer %+v: %+v", c.now, answer, classification)
			}
		}
	}
	// a gift the list gives no days for has its end alone, and is not queued
	noDays := balanceCodeRedeemList(t, `{"balance_codes":[{"secret":"ABCDEFGHIJKLMNOPQRSTUVWXYZ","kind":"pro_gift","end_time":"2027-12-08T00:00:00Z"}]}`)
	if classification := balanceCodeRedeemClassificationAt(nil, noDays, balanceCodeRedeemTestTyped, start.Add(-30*24*time.Hour)); classification.Pro == nil ||
		classification.Pro.StartTime != nil || classification.Pro.EndTime == nil || classification.Pro.Queued {
		t.Errorf("no days: %+v", classification)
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
// (another network redeemed the gift) is its own outcome, redeemed_elsewhere,
// which the apps word as another account's code. Before, it was "already
// redeemed", whose line says the data is already on the balance; Apple called
// it invalid. The refusal is read by its code, and by its words from a server
// before the code. When the list did not load, who holds the code is not
// known: "already redeemed".
func TestBalanceCodeRedeemClassificationForAnotherNetworksCode(t *testing.T) {
	read := []*RedeemedBalanceCodeList{
		balanceCodeRedeemList(t, balanceCodeRedeemTestNoList),
		balanceCodeRedeemList(t, balanceCodeRedeemTestDataList),
	}
	other := `{"balance_codes":[{"secret":"ZZZZZZZZZZZZZZZZZZZZZZZZZZ","kind":"pro_gift","end_time":"2027-12-08T00:00:00Z","pro_days":365}]}`
	read = append(read, balanceCodeRedeemList(t, other))
	for _, body := range []string{
		balanceCodeRedeemTestRedeemed,
		balanceCodeRedeemTestRedeemedInWords,
		// the code is read, whatever the words
		`{"error":{"code":"already_redeemed","message":"Code utilisé."}}`,
	} {
		for _, list := range read[:1] {
			classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, body), list, balanceCodeRedeemTestTyped)
			if classification.Outcome != BalanceCodeRedeemOutcomeRedeemedElsewhere || classification.Pro != nil || classification.AddedByteCount != 0 {
				t.Errorf("%s, list %v: %+v", body, list, classification)
			}
		}
		if classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, body), read[2], balanceCodeRedeemTestTyped); classification.Outcome != BalanceCodeRedeemOutcomeRedeemedElsewhere {
			t.Errorf("%s, another code on the list: %+v", body, classification)
		}
		if classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, body), nil, balanceCodeRedeemTestTyped); classification.Outcome != BalanceCodeRedeemOutcomeAlreadyRedeemed {
			t.Errorf("%s, no list: %+v", body, classification)
		}
	}
	// this network's own data code stays "already redeemed"
	if classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, balanceCodeRedeemTestRedeemed), read[1], balanceCodeRedeemTestTyped); classification.Outcome != BalanceCodeRedeemOutcomeAlreadyRedeemed {
		t.Errorf("this network's data code: %+v", classification)
	}
	// a refusal with another code is never read by its words
	if classification := BalanceCodeRedeemClassificationFor(balanceCodeRedeemAnswer(t, `{"error":{"code":"some_future_code","message":"Balance code already redeemed."}}`), read[0], balanceCodeRedeemTestTyped); classification.Outcome != BalanceCodeRedeemOutcomeInvalid {
		t.Errorf("another code: %+v", classification)
	}
}

// The list a read answers, as the classification takes it: none for no
// answer or a refusal, and a list, empty too, for an answer, whether the
// server sends no codes as [] or as null.
func TestRedeemedBalanceCodesOf(t *testing.T) {
	if RedeemedBalanceCodesOf(nil) != nil {
		t.Error("no answer has a list")
	}
	refused := &GetNetworkRedeemedBalanceCodesResult{Error: &GetNetworkRedeemedBalanceCodesError{Message: "no"}}
	if RedeemedBalanceCodesOf(refused) != nil {
		t.Error("a refusal has a list")
	}
	for _, body := range []string{balanceCodeRedeemTestNoList, balanceCodeRedeemTestNullList, `{}`} {
		var result GetNetworkRedeemedBalanceCodesResult
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		if list := RedeemedBalanceCodesOf(&result); list == nil || list.Len() != 0 {
			t.Errorf("%s: list %v", body, list)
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
		{"another network's gift", http.StatusOK, balanceCodeRedeemTestRedeemed, balanceCodeRedeemTestNoList, BalanceCodeRedeemOutcomeRedeemedElsewhere, true},
		{"another network's gift, from a server before the code", http.StatusOK, balanceCodeRedeemTestRedeemedInWords, balanceCodeRedeemTestNoList, BalanceCodeRedeemOutcomeRedeemedElsewhere, true},
		{"another network's gift, no codes as null", http.StatusOK, balanceCodeRedeemTestRedeemed, balanceCodeRedeemTestNullList, BalanceCodeRedeemOutcomeRedeemedElsewhere, true},
		{"a redeemed code, the list unread", http.StatusOK, balanceCodeRedeemTestRedeemed, `boom`, BalanceCodeRedeemOutcomeAlreadyRedeemed, true},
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
