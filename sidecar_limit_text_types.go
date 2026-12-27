//go:build !ios_extension

package sdk

// What the apps' shell and every page that a limit can refuse on hand to an app
// (sidecar_limit_text.go fills it in). In a file of its own, since the shell is in
// the build for a page too, which links no core.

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

// A size as a person reads it: bytes and kilobytes whole, megabytes and gigabytes
// to a tenth. The app writes the number and the unit in the person's language.
type SidecarMailSize struct {
	// the number, ten times over
	Tenths int64 `json:"tenths"`
	// how many digits it shows after the point: 0 or 1
	FractionDigitCount int `json:"fraction_digit_count"`
	// a SidecarMailSize* unit
	Unit string `json:"unit"`
}
