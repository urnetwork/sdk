// The epoch history's share and SN25α for a share under one basis point. The
// server rounds a settlement v2 epoch's share down to whole basis points, so
// a network with under 0.01% of the epoch reads share_bps 0 beside its
// amount_rao. The sdk dropped amount_rao and the formatters showed the share
// as 0 and a tiny amount as "0.0000", so a paid epoch read as unpaid.
package sdk

import (
	"encoding/json"
	"math"
	"testing"
)

// A share of 0.00004 of an epoch (0.4 basis points, share_bps 0) and an
// amount under 0.0001 α both read as paid, through the real transport.
func TestEpochHistorySubBasisPointShareReadsAsPaid(t *testing.T) {
	// epoch 8: 0.04 α of a 1,000 α epoch, a share of 0.00004
	// epoch 7: 0.00004 α, under four decimals
	const response = `{"epochs":[` +
		`{"epoch":8,"start_millis":1795543740000,"end_millis":1796148540000,"points":336,"share_bps":0,"amount_rao":"40000000","served_byte_count":0},` +
		`{"epoch":7,"start_millis":1794938940000,"end_millis":1795543740000,"points":12,"share_bps":0,"amount_rao":"40000","served_byte_count":0}]}`
	result := readTestAccountEpochs(t, response)
	if result.Epochs == nil || result.Epochs.Len() != 2 {
		t.Fatalf("epochs = %+v", result.Epochs)
	}
	type want struct {
		amountRao int64
		share     string
		alpha     string
	}
	wants := []want{
		{amountRao: 40_000_000, share: "<0.01%", alpha: "0.0400 SN25α"},
		{amountRao: 40_000, share: "<0.01%", alpha: "0.00004 SN25α"},
	}
	for i, w := range wants {
		epoch := result.Epochs.Get(i)
		if epoch.ShareBps != 0 || epoch.AmountRao != w.amountRao {
			t.Fatalf("epoch %d share_bps = %d amount_rao = %d, want 0 and %d", epoch.Epoch, epoch.ShareBps, epoch.AmountRao, w.amountRao)
		}
		if got := FormatEpochShare(epoch.ShareBps, epoch.AmountRao); got != w.share {
			t.Errorf("epoch %d share = %q, want %q", epoch.Epoch, got, w.share)
		}
		if got := FormatAlpha(epoch.AmountRao); got != w.alpha {
			t.Errorf("epoch %d alpha = %q, want %q", epoch.Epoch, got, w.alpha)
		}
	}
}

// Zero, tiny and normal shares: a true zero reads "0%", apart from a tiny
// one; a whole basis point and more read as before.
func TestFormatEpochShareZeroTinyAndNormal(t *testing.T) {
	cases := []struct {
		shareBps  int64
		amountRao int64
		want      string
	}{
		{shareBps: 0, amountRao: 0, want: "0%"},
		{shareBps: 0, amountRao: 1, want: "<0.01%"},
		{shareBps: 0, amountRao: 40_000_000, want: "<0.01%"},
		{shareBps: 1, amountRao: 0, want: "0.01%"},
		{shareBps: 1, amountRao: 100_000_000, want: "0.01%"},
		{shareBps: 71, amountRao: 3_241_000_000, want: "0.71%"},
		// a v1 epoch carries its share without an amount
		{shareBps: 71, amountRao: 0, want: "0.71%"},
		{shareBps: 10_000, amountRao: 0, want: "100.00%"},
		{shareBps: 0, amountRao: -1, want: "0%"},
	}
	for _, c := range cases {
		if got := FormatEpochShare(c.shareBps, c.amountRao); got != c.want {
			t.Errorf("FormatEpochShare(%d, %d) = %q, want %q", c.shareBps, c.amountRao, got, c.want)
		}
	}
}

// A nonzero amount never reads as zero; zero reads "0.0000"; amounts of
// 0.0001 α and more keep four decimals, rounded half up.
func TestFormatAlphaAmountNeverReadsNonzeroAsZero(t *testing.T) {
	cases := []struct {
		rao  int64
		want string
	}{
		{rao: 0, want: "0.0000"},
		{rao: 1, want: "0.000000001"},
		{rao: 40_000, want: "0.00004"},
		{rao: 49_999, want: "0.000049999"},
		{rao: 50_000, want: "0.00005"},
		{rao: 99_999, want: "0.000099999"},
		{rao: 100_000, want: "0.0001"},
		{rao: 149_999, want: "0.0001"},
		{rao: 150_000, want: "0.0002"},
		{rao: 40_000_000, want: "0.0400"},
		{rao: 3_241_000_000, want: "3.2410"},
		{rao: 999_999_950_000, want: "1000.0000"},
		{rao: -40_000, want: "-0.00004"},
		{rao: -1_500_000_000, want: "-1.5000"},
		{rao: math.MinInt64, want: "-9223372036.8548"},
		{rao: math.MaxInt64, want: "9223372036.8548"},
	}
	for _, c := range cases {
		if got := FormatAlphaAmount(c.rao); got != c.want {
			t.Errorf("FormatAlphaAmount(%d) = %q, want %q", c.rao, got, c.want)
		}
	}
	if got := FormatAlpha(40_000); got != "0.00004 SN25α" {
		t.Errorf("FormatAlpha(40000) = %q", got)
	}
}

// amount_rao decodes from the server's decimal string and from a number;
// absent or null keeps 0; a malformed amount fails the decode.
func TestAccountEpochDecodesAmountRao(t *testing.T) {
	decoded := []struct {
		json string
		want int64
	}{
		{json: `{"epoch":8,"share_bps":0,"amount_rao":"40000"}`, want: 40_000},
		{json: `{"epoch":8,"share_bps":0,"amount_rao":40000}`, want: 40_000},
		{json: `{"epoch":8,"share_bps":0,"amount_rao":"9223372036854775807"}`, want: math.MaxInt64},
		{json: `{"epoch":8,"share_bps":12}`, want: 0},
		{json: `{"epoch":8,"share_bps":12,"amount_rao":null}`, want: 0},
	}
	for _, c := range decoded {
		var epoch AccountEpoch
		if err := json.Unmarshal([]byte(c.json), &epoch); err != nil {
			t.Fatalf("decode %s: %v", c.json, err)
		}
		if epoch.Epoch != 8 || epoch.AmountRao != c.want {
			t.Errorf("decode %s = %+v, want epoch 8 and amount_rao %d", c.json, epoch, c.want)
		}
	}
	for _, malformed := range []string{
		`{"epoch":8,"amount_rao":"4e4"}`,
		`{"epoch":8,"amount_rao":"9223372036854775808"}`,
		`{"epoch":8,"amount_rao":true}`,
		`{"epoch":8,"amount_rao":""}`,
	} {
		var epoch AccountEpoch
		if err := json.Unmarshal([]byte(malformed), &epoch); err == nil {
			t.Errorf("decode %s = %+v, want an error", malformed, epoch)
		}
	}
	// the decoded epoch encodes its amount as a number, as the c abi reads it
	encoded, err := json.Marshal(&AccountEpoch{Epoch: 8, AmountRao: 40_000})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil || fields["amount_rao"] != float64(40_000) {
		t.Fatalf("encoded %s, want amount_rao 40000", encoded)
	}
}
