//go:build !ios_extension && !js

package sdk

// What the convert screen shows, from where a conversion stands. The controller
// (bittensor_convert_view_controller.go) moves it; everything here is a pure function of
// its state. Every text is the id of a string in the app's language
// (localizations/keys), and nothing here is secret.

import (
	"strconv"
	"strings"
)

// BittensorConvertSnapshot.Screen.
const (
	// the key and its balance are being read
	BittensorConvertScreenLoading = "loading"
	// the amount, and what it becomes
	BittensorConvertScreenForm = "form"
	// this device has no key to convert with
	BittensorConvertScreenNoKey = "no_key"
	// the app's store or the chain can't be read now, as ErrorId says
	BittensorConvertScreenUnavailable = "unavailable"
	// confirmed, and not sent yet
	BittensorConvertScreenSending = "sending"
	// sent, and not final yet
	BittensorConvertScreenWaiting = "waiting"
	BittensorConvertScreenDone    = "done"
	// nothing was converted, as ErrorId says
	BittensorConvertScreenFailed = "failed"
	// it was sent, and what it did can't be read
	BittensorConvertScreenUnknown = "unknown"
)

// BittensorConvertSnapshot.Action: what the one button does.
const (
	BittensorConvertActionNone = ""
	// BittensorConvertViewController.Confirm
	BittensorConvertActionConfirm = "confirm"
	// BittensorConvertViewController.StartOver
	BittensorConvertActionStartOver = "start_over"
	// BittensorConvertViewController.CheckNow
	BittensorConvertActionRetry = "retry"
	// close the screen
	BittensorConvertActionDone = "done"
)

const (
	// the text in the field isn't an amount
	bittensorConvertErrorNotAnAmount = "convert_not_an_amount"
	// the app's store can't be read now
	bittensorConvertErrorStore = "convert_store_unavailable"
)

// What the convert screen draws. Every string is "" where the screen has none. It
// carries no secret.
type BittensorConvertSnapshot struct {
	// increases with every change
	Version int64 `json:"version"`
	// a BittensorConvertScreen*
	Screen string `json:"screen"`
	// the ids of the texts
	TitleId string `json:"title_id"`
	BodyId  string `json:"body_id"`

	// what the field holds: the last SetAmount text exactly, until UseMax or StartOver
	// sets the field. AmountGeneration changes only then, and only then does the app
	// replace the field's text
	AmountText       string `json:"amount_text"`
	AmountGeneration int64  `json:"amount_generation"`
	CanEdit          bool   `json:"can_edit"`
	CanUseMax        bool   `json:"can_use_max"`

	// amounts with their units, "" while unknown
	BalanceText    string `json:"balance_text"`
	TaoBalanceText string `json:"tao_balance_text"`
	MaxText        string `json:"max_text"`
	// the TAO for one SN25α
	PriceText string `json:"price_text"`
	// what should land, after a fee paid in TAO
	ReceiveText string `json:"receive_text"`
	// the price limit: the sale pays at least this, before a fee paid in TAO, or
	// nothing is sold
	MinimumText string `json:"minimum_text"`
	// the network fee, in SN25α or TAO, whichever pays it
	FeeText string `json:"fee_text"`
	// a new estimate is on its way, and the old numbers are gone
	Estimating  bool `json:"estimating"`
	HasEstimate bool `json:"has_estimate"`

	// the fee comes out of the SN25α, with FeeText
	FeeNoteId string `json:"fee_note_id"`
	// the rest converts too, with RemainderText
	RemainderNoteId string `json:"remainder_note_id"`
	RemainderText   string `json:"remainder_text"`

	// under the field, or the body of the screen that has no other
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
	// for logs and tests
	ErrorCode string `json:"error_code"`

	// a BittensorConvertAction*, with its label
	Action        string `json:"action"`
	ActionLabelId string `json:"action_label_id"`
	ActionEnabled bool   `json:"action_enabled"`
	Busy          bool   `json:"busy"`

	// what a finished conversion did
	SoldText     string `json:"sold_text"`
	ReceivedText string `json:"received_text"`
	// once sent, for support
	TransactionHash string `json:"transaction_hash"`
	// the id of the disclaimer the screen shows, once
	FundsDisclaimer string `json:"funds_disclaimer"`
}

// What the snapshot is made of.
type bittensorConvertViewState struct {
	screen string
	// the key is on this device
	hasKey bool

	amountText       string
	amountGeneration int64
	estimating       bool
	// the newest estimate: what the key holds and may convert, whatever the amount
	limits *BittensorConvertEstimateResult
	// the estimate of the amount in the field, which is what confirming sends
	estimate *BittensorConvertEstimateResult

	errorCode string
	errorText string

	transactionHash string
	receipt         *BittensorConvertReceipt
}

type bittensorConvertScreenRow struct {
	title   string
	body    string
	action  string
	labelId string
}

var bittensorConvertScreenRows = map[string]bittensorConvertScreenRow{
	BittensorConvertScreenLoading:     {"bittensor_convert_title", "bittensor_convert_body", BittensorConvertActionConfirm, "bittensor_convert_confirm"},
	BittensorConvertScreenForm:        {"bittensor_convert_title", "bittensor_convert_body", BittensorConvertActionConfirm, "bittensor_convert_confirm"},
	BittensorConvertScreenNoKey:       {"bittensor_key_no_longer_here", "bittensor_key_deleted_body", BittensorConvertActionNone, ""},
	BittensorConvertScreenUnavailable: {"bittensor_convert_title", "", BittensorConvertActionRetry, "try_again"},
	BittensorConvertScreenSending:     {"bittensor_convert_sending_title", "bittensor_convert_sending_body", BittensorConvertActionNone, ""},
	BittensorConvertScreenWaiting:     {"bittensor_convert_waiting_title", "bittensor_convert_waiting_body", BittensorConvertActionNone, ""},
	BittensorConvertScreenDone:        {"bittensor_convert_done_title", "bittensor_convert_done_body", BittensorConvertActionDone, "done"},
	BittensorConvertScreenFailed:      {"bittensor_convert_failed_title", "", BittensorConvertActionStartOver, "try_again"},
	BittensorConvertScreenUnknown:     {"bittensor_convert_unknown_title", "bittensor_convert_unknown_body", BittensorConvertActionStartOver, "continue_txt"},
}

// The text of a code. A code from the chain that has none of its own is the chain not
// answering.
func bittensorConvertErrorId(code string) string {
	switch code {
	case "", BittensorConvertErrorOutcomeUnknown:
		// the screen of an unknown result says it itself
		return ""
	case bittensorConvertErrorNotAnAmount:
		return "bittensor_convert_error_amount"
	case BittensorConvertErrorRuntimeChanged:
		return "bittensor_convert_error_update"
	case BittensorConvertErrorNothingToConvert:
		return "bittensor_convert_error_nothing"
	case BittensorConvertErrorBalanceTooLow:
		return "bittensor_convert_error_too_little"
	case BittensorConvertErrorAmountTooLow:
		return "bittensor_convert_error_amount_low"
	case BittensorConvertErrorAmountTooHigh:
		return "bittensor_convert_error_amount_high"
	case BittensorConvertErrorPriceImpact:
		return "bittensor_convert_error_impact"
	case BittensorConvertErrorPriceMoved:
		return "bittensor_convert_error_price"
	case BittensorConvertErrorPending:
		return "bittensor_convert_error_pending"
	case BittensorConvertErrorRefused:
		return "bittensor_convert_error_refused"
	case BittensorConvertErrorExpired:
		return "bittensor_convert_error_expired"
	case BittensorConvertErrorFailed:
		return "bittensor_convert_error_failed"
	case bittensorConvertErrorStore, BittensorConvertErrorNotKept, BittensorConvertErrorKeyMismatch, BittensorLocalKeyErrorInvalidPhrase:
		return "bittensor_key_failure_keychain"
	}
	return "bittensor_convert_error_chain"
}

// The snapshot of a state at its version.
func bittensorConvertSnapshotOf(state *bittensorConvertViewState, version uint64) *BittensorConvertSnapshot {
	row := bittensorConvertScreenRows[state.screen]
	form := state.screen == BittensorConvertScreenForm
	snapshot := &BittensorConvertSnapshot{
		Version:          int64(version),
		Screen:           state.screen,
		TitleId:          row.title,
		BodyId:           row.body,
		AmountText:       state.amountText,
		AmountGeneration: state.amountGeneration,
		CanEdit:          form,
		Estimating:       form && state.estimating,
		ErrorId:          bittensorConvertErrorId(state.errorCode),
		ErrorText:        state.errorText,
		ErrorCode:        state.errorCode,
		Action:           row.action,
		ActionLabelId:    row.labelId,
		ActionEnabled:    row.action != BittensorConvertActionNone,
		Busy:             state.screen == BittensorConvertScreenSending,
		TransactionHash:  state.transactionHash,
		FundsDisclaimer:  BittensorFundsDisclaimerFundsOnly,
	}
	if receipt := state.receipt; receipt != nil && receipt.Error != nil && 0 < receipt.BlockNumber {
		// whatever the chain refused, it kept the fee
		snapshot.ErrorId = bittensorConvertErrorId(BittensorConvertErrorFailed)
	}
	if state.hasKey {
		snapshot.FundsDisclaimer = bittensorConvertFundsDisclaimer
	}
	if row.action == BittensorConvertActionConfirm {
		snapshot.ActionEnabled = form && state.estimate != nil && state.estimate.CanConvert
	}
	if row.body == "" {
		snapshot.BodyId = snapshot.ErrorId
	}

	if limits := state.limits; form && limits != nil {
		snapshot.BalanceText = FormatAlpha(limits.StakeRao)
		snapshot.TaoBalanceText = FormatTao(limits.FreeTaoRao)
		snapshot.PriceText = FormatTao(limits.PriceRao)
		snapshot.FeeText = FormatTao(limits.FeeTaoRao)
		if limits.FeeInAlpha {
			snapshot.FeeText = FormatAlpha(limits.FeeAlphaRao)
			snapshot.FeeNoteId = "bittensor_convert_fee_in_alpha"
		}
		if 0 < limits.MaxAmountRao {
			snapshot.CanUseMax = true
			snapshot.MaxText = FormatAlpha(limits.MaxAmountRao)
		}
	}
	if estimate := state.estimate; form && estimate != nil && estimate.CanConvert {
		snapshot.HasEstimate = true
		snapshot.ReceiveText = FormatTao(estimate.ExpectedNetTaoRao)
		snapshot.MinimumText = FormatTao(estimate.MinTaoRao)
		if 0 < estimate.RemainderSweptAlphaRao {
			snapshot.RemainderNoteId = "bittensor_convert_remainder"
			snapshot.RemainderText = FormatAlpha(estimate.RemainderSweptAlphaRao)
		}
	}
	if receipt := state.receipt; state.screen == BittensorConvertScreenDone && receipt != nil {
		snapshot.SoldText = FormatAlpha(receipt.AlphaSoldRao + receipt.FeeAlphaRao)
		received := receipt.TaoReceivedRao
		if receipt.FeeAlphaRao == 0 {
			received -= receipt.FeeTaoRao
		}
		snapshot.ReceivedText = FormatTao(received)
	}
	return snapshot
}

// The decimals of a rao amount.
const bittensorConvertDecimals = 9

// The amount someone typed, in rao: with a dot or a comma before the decimals, in Latin or
// Arabic digits. 0 for none yet, and false for a text that isn't an amount. A text with
// two separators isn't one, since nothing tells which of them the decimals follow.
func bittensorConvertParseAmount(text string) (int64, bool) {
	// more SN25α than there can ever be
	const wholeDigits = 9
	var rao int64
	var whole, fraction int
	pastPoint := false
	for _, r := range strings.TrimSpace(text) {
		switch {
		case r == '.' || r == ',' || r == '\u066b':
			if pastPoint {
				return 0, false
			}
			pastPoint = true
			continue
		case '\u0660' <= r && r <= '\u0669':
			r += '0' - '\u0660'
		case '\u06f0' <= r && r <= '\u06f9':
			r += '0' - '\u06f0'
		case r < '0' || '9' < r:
			return 0, false
		}
		// Only leading zeros before the point are free. Check each limit
		// before shifting so even a long paste fits in eighteen digits.
		if pastPoint {
			fraction += 1
			if bittensorConvertDecimals < fraction {
				return 0, false
			}
		} else if 0 < whole || r != '0' {
			whole += 1
			if wholeDigits < whole {
				return 0, false
			}
		}
		rao = rao*10 + int64(r-'0')
	}
	for range bittensorConvertDecimals - fraction {
		rao *= 10
	}
	return rao, true
}

// An amount as the field shows it, with every digit it has.
func bittensorConvertAmountText(rao int64) string {
	digits := strconv.FormatInt(rao, 10)
	if len(digits) <= bittensorConvertDecimals {
		digits = strings.Repeat("0", bittensorConvertDecimals+1-len(digits)) + digits
	}
	point := len(digits) - bittensorConvertDecimals
	return strings.TrimRight(strings.TrimRight(digits[:point]+"."+digits[point:], "0"), ".")
}
