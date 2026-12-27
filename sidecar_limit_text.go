//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"time"

	"github.com/urnetwork/sidecar"
)

// What a person reads at a limit of the network: which one it is with how much of
// it is used, then what helps. Every limit's words come from one mapping
// (sidecar.QuotaRefusalTextOf), which ur shares, and a limit that this app does not
// know yet reads as one of the network's limits: no app shows a code.

// The words of refusal, nil for none.
func sidecarLimitTextOf(refusal *sidecar.QuotaRefusal, now time.Time) *SidecarLimitText {
	if refusal == nil {
		return nil
	}
	text := sidecar.QuotaRefusalTextOf(refusal, now)
	limit := &SidecarLimitText{
		FactKey: text.Fact.Key, HelpKey: text.Help.Key, OfferKey: text.Offer.Key, Used: text.Used, Limit: text.Limit,
		UntilMillis: text.UntilMs, UntilIsDay: text.UntilIsDay,
	}
	switch {
	case limit.OfferKey == "":
	case text.OfferIsCredit:
		limit.OfferId = SidecarLimitOfferCredit
	default:
		limit.OfferId = SidecarLimitOfferPlan
	}
	if text.Bytes {
		limit.UsedSize, limit.LimitSize = sidecarLimitSizeOf(text.Used), sidecarLimitSizeOf(text.Limit)
	}
	return limit
}

// A limit's size, with its tenth only where it has one.
func sidecarLimitSizeOf(byteCount int64) *SidecarMailSize {
	size := sidecarMailSizeOf(byteCount, false)
	if size.Tenths%10 == 0 {
		size.FractionDigitCount = 0
	}
	return size
}

// The limit that refused a new device. A sign-in says it in the apps' own words with
// the list of devices (ClientLimitPrompt).
func sidecarDeviceLimitOf(refusal *AuthNetworkClientError) *sidecar.QuotaRefusal {
	return &sidecar.QuotaRefusal{LimitKey: refusal.LimitKey, Limit: refusal.Limit, Used: refusal.Used, Upgrade: refusal.UpgradeRequired}
}
