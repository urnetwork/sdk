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

// SidecarLimitText.OfferId
const (
	SidecarLimitOfferPlan   = "plan"
	SidecarLimitOfferCredit = "credit"
)

// The sentences are text keys of the apps' localizations. Each may hold {used},
// {limit} and {time} or {date}. json in the C ABI and js.
type SidecarLimitText struct {
	FactKey string `json:"fact_key"`
	// what helps, wherever it is read; "" where only a plan or credit does
	HelpKey string `json:"help_key"`
	// In place of HelpKey, "" for none: it names a bigger plan or credit, as OfferId
	// says. Only an app that sells that itself may show it, so a version from a store
	// that can't shows HelpKey
	OfferKey string `json:"offer_key"`
	// a SidecarLimitOffer* value, "" for none
	OfferId string `json:"offer_id"`

	Used  int64 `json:"used"`
	Limit int64 `json:"limit"`
	// the two as sizes, nil for a limit that counts
	UsedSize  *SidecarMailSize `json:"used_size"`
	LimitSize *SidecarMailSize `json:"limit_size"`

	// when it ends by itself, in unix milliseconds, 0 for never or not known: {date}
	// where a day says it, else {time}, a day with its time
	UntilMillis int64 `json:"until_millis"`
	UntilIsDay  bool  `json:"until_is_day"`
}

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
