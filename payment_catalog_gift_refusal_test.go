package sdk

// The redeem answer of a discounted gift pack's year that the server refuses
// (owner, 2026-11-30: "No self-redeem of discounted gifts"): before this,
// ClassifyBalanceCodeRedeem read every refusal as "invalid", so every app said
// the code was invalid instead of why it could not be redeemed here.

import (
	"encoding/json"
	"testing"
)

func TestClassifyBalanceCodeRedeemGiftRefusals(t *testing.T) {
	cases := []struct {
		answer string
		want   string
	}{
		{`{"error":{"code":"gift_own_gift","message":"This gift can't be redeemed by the account that bought it. Share it with someone else."}}`, "own_gift"},
		{`{"error":{"code":"gift_welcome_offer","message":"This discounted gift can't be redeemed by an account that already got the welcome offer. Share it with someone else."}}`, "welcome_offer"},
		// every other refusal stays invalid, a code it does not know too
		{`{"error":{"message":"Unknown balance code."}}`, "invalid"},
		{`{"error":{"code":"some_future_code","message":"Something else."}}`, "invalid"},
	}
	for _, c := range cases {
		result := &RedeemBalanceCodeResult{}
		if err := json.Unmarshal([]byte(c.answer), result); err != nil {
			t.Fatal(err)
		}
		if got := ClassifyBalanceCodeRedeem(result, nil, "AAAAAAAAAAAAAAAAAAAAAAAAAA"); got != c.want {
			t.Errorf("%s: outcome %q, want %q", c.answer, got, c.want)
		}
	}

	// a code this network redeemed before still reads as already redeemed,
	// whatever the answer
	result := &RedeemBalanceCodeResult{}
	if err := json.Unmarshal([]byte(`{"error":{"code":"gift_own_gift","message":"x"}}`), result); err != nil {
		t.Fatal(err)
	}
	redeemed := NewRedeemedBalanceCodeList()
	redeemed.Add(&RedeemedBalanceCode{Secret: "AAAAAAAAAAAAAAAAAAAAAAAAAA"})
	if got := ClassifyBalanceCodeRedeem(result, redeemed, "AAAAAAAAAAAAAAAAAAAAAAAAAA"); got != "already_redeemed" {
		t.Errorf("a code redeemed before: %q", got)
	}
}
