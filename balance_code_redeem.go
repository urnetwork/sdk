//go:build !sidecar_page

package sdk

import (
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// A balance code's redeem, read once for every app (owner 2026-12-08: "Fix
// now, through the SDK"). The server refuses a data code that never existed
// and one this network already redeemed with the same words, refuses a code
// that is already redeemed (a gift code, whoever redeemed it) with its code
// (already_redeemed; in words only before it), and an answer lost in
// transport may hide a redeem that committed. So a redeem that did not
// plainly credit is read again with the network's own redeemed-code list
// before an app says anything.
//
// Each app drew this flow itself. Apple's copy confirmed a data code this
// network already held as a fresh redeem, with its bytes, called a transport
// failure an invalid code, and called another network's gift invalid; the
// others matched the server's words for "already redeemed" each in their own
// way. Api.RedeemBalanceCodeAndClassify runs the flow, and
// BalanceCodeRedeemClassificationFor is its rule. Every app words each
// outcome with its own strings, an invalid code too, never with the server's
// words.

// What a balance code's redeem did, as every app confirms or refuses it.
type BalanceCodeRedeemClassification struct {
	// One of the BalanceCodeRedeemOutcome* values:
	//   - redeemed: this redeem credited the code, or the code is a gift
	//     whose year of Pro this network already holds, found on its list
	//     after a refusal or a lost answer (Pro is set);
	//   - already_redeemed: a data code on this network's list (its data is
	//     already on the balance), or a code the server says is redeemed when
	//     the list could not be read;
	//   - redeemed_elsewhere: a code the server says is redeemed that is not
	//     on the list: another network holds it (in practice a gift code);
	//   - invalid, own_gift, welcome_offer: the server's refusals;
	//   - unknown: no answer, and not on the list. The redeem may have
	//     committed: the app says to check the balance before trying again.
	Outcome string `json:"outcome"`
	// the data a redeemed data code added, in bytes; 0 otherwise
	AddedByteCount int64 `json:"added_byte_count"`
	// The year of Pro a redeemed gift code granted; nil for a data code and
	// for every other outcome. A gift found on the list has the year the list
	// gives: its end, and its start ProDays before; Queued when that start is
	// still ahead (after a paid Pro period).
	Pro *RedeemBalanceCodePro `json:"pro,omitempty"`
	// The server's words for an invalid outcome, when it sent any: for logs.
	// The apps word the outcome themselves (invalid_balance_code), in the
	// user's language.
	RefusalMessage string `json:"refusal_message,omitempty"`
	// The redeem call's own failure (ApiErrorKind*), "" when the server
	// answered (B-6): with the unknown outcome, retry_shortly (the server was
	// busy) and not_sent (sign in again) say the redeem never ran, so an app
	// words those rather than "check your balance". Set by
	// RedeemBalanceCodeAndClassify, as js's transport_error carries it.
	ErrorKind string `json:"error_kind,omitempty"`
	// the wait the server asked for, in milliseconds; 0 for none
	RetryAfterMillis int64 `json:"retry_after_millis,omitempty"`
}

// The server's words for a code that is already redeemed (server model
// balanceCodeRedeemedMessage), which a server before
// BalanceCodeRedeemErrorCodeAlreadyRedeemed sends alone. The server's own
// redeem retry reads its answer the same way (server
// RedeemRefusedAsAlreadyRedeemed).
const balanceCodeAlreadyRedeemedWords = "already redeemed"

// A gift's year found on the list counts as queued when it starts later than
// this past now, as the web did: a year that starts now is not queued.
const balanceCodeQueuedSlack = time.Minute

// balanceCodeRefusedAsRedeemed is whether a refusal says the code is already
// redeemed: by its code, or, from a server before the code, by its words. A
// refusal with another code is never read by its words.
func balanceCodeRefusedAsRedeemed(refusal *RedeemBalanceCodeError) bool {
	if refusal.Code != "" {
		return refusal.Code == BalanceCodeRedeemErrorCodeAlreadyRedeemed
	}
	return strings.Contains(strings.ToLower(refusal.Message), balanceCodeAlreadyRedeemedWords)
}

// BalanceCodeRedeemClassificationFor reads a redeem into what it did. Never nil.
//   - result is the redeem's answer; nil when the call failed in transport.
//   - redeemedCodes is the network's own redeemed-code list
//     (Api.GetNetworkRedeemedBalanceCodes); nil when it was not read, or its
//     read failed, and an empty list when it was read and has no codes. A
//     redeem that credited needs no list.
//   - secret is the code as typed. It is found on the list as the server
//     reads a typed code (NormalizeBalanceCodeSecret).
func BalanceCodeRedeemClassificationFor(
	result *RedeemBalanceCodeResult,
	redeemedCodes *RedeemedBalanceCodeList,
	secret string,
) *BalanceCodeRedeemClassification {
	return balanceCodeRedeemClassificationAt(result, redeemedCodes, secret, time.Now())
}

// balanceCodeRedeemClassificationAt is BalanceCodeRedeemClassificationFor at
// `now`, which says whether a gift's year found on the list is queued.
func balanceCodeRedeemClassificationAt(
	result *RedeemBalanceCodeResult,
	redeemedCodes *RedeemedBalanceCodeList,
	secret string,
	now time.Time,
) *BalanceCodeRedeemClassification {
	if result != nil && result.TransferBalance != nil {
		classification := &BalanceCodeRedeemClassification{
			Outcome: BalanceCodeRedeemOutcomeRedeemed,
			Pro:     result.Pro,
		}
		// a gift's answer carries a 0-byte transfer balance beside its year
		if result.Pro == nil {
			classification.AddedByteCount = result.TransferBalance.BalanceByteCount
		}
		return classification
	}
	if listed := findRedeemedBalanceCode(redeemedCodes, secret); listed != nil {
		if listed.Kind == BalanceCodeKindProGift {
			// a lost answer, or a retry of a redeem that committed: the gift's
			// year is this network's
			return &BalanceCodeRedeemClassification{
				Outcome: BalanceCodeRedeemOutcomeRedeemed,
				Pro:     listedGiftYear(listed, now),
			}
		}
		// a data code credited earlier: its data is on the balance, and is
		// never credited again
		return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeAlreadyRedeemed}
	}
	if result != nil && result.Error != nil {
		switch result.Error.Code {
		case BalanceCodeRedeemErrorCodeOwnGift:
			return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeOwnGift}
		case BalanceCodeRedeemErrorCodeWelcomeOffer:
			return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeWelcomeOffer}
		}
		if balanceCodeRefusedAsRedeemed(result.Error) {
			if redeemedCodes == nil {
				// the list did not load: who holds the code is not known
				return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeAlreadyRedeemed}
			}
			// redeemed, and not by this network
			return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeRedeemedElsewhere}
		}
		return &BalanceCodeRedeemClassification{
			Outcome:        BalanceCodeRedeemOutcomeInvalid,
			RefusalMessage: result.Error.Message,
		}
	}
	return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeUnknown}
}

// The year of Pro of a gift found on the network's list: its end, its start
// ProDays before (when the list gives both), and queued when that start is
// still ahead at `now`.
func listedGiftYear(listed *RedeemedBalanceCode, now time.Time) *RedeemBalanceCodePro {
	pro := &RedeemBalanceCodePro{EndTime: listed.EndTime}
	if listed.EndTime != nil && 0 < listed.ProDays {
		start := listed.EndTime.toTime().Add(-time.Duration(listed.ProDays) * 24 * time.Hour)
		pro.StartTime = newTime(start)
		pro.Queued = start.After(now.Add(balanceCodeQueuedSlack))
	}
	return pro
}

// The code on the network's redeemed-code list that `secret`, as typed,
// names; nil when there is none or no list.
func findRedeemedBalanceCode(redeemedCodes *RedeemedBalanceCodeList, secret string) *RedeemedBalanceCode {
	typed := NormalizeBalanceCodeSecret(secret)
	if redeemedCodes == nil || typed == "" {
		return nil
	}
	for i := 0; i < redeemedCodes.Len(); i += 1 {
		code := redeemedCodes.Get(i)
		if code != nil && NormalizeBalanceCodeSecret(code.Secret) == typed {
			return code
		}
	}
	return nil
}

// RedeemedBalanceCodesOf is the network's redeemed-code list from the answer
// of its read (Api.GetNetworkRedeemedBalanceCodes), as
// BalanceCodeRedeemClassificationFor takes it: nil for no answer (pass nil
// when the read failed) and for a refusal, and otherwise a list, empty when
// the network has no codes. A server may send no codes as null: the list was
// still read.
func RedeemedBalanceCodesOf(listResult *GetNetworkRedeemedBalanceCodesResult) *RedeemedBalanceCodeList {
	if listResult == nil || listResult.Error != nil {
		return nil
	}
	if listResult.BalanceCodes == nil {
		return NewRedeemedBalanceCodeList()
	}
	return listResult.BalanceCodes
}

type RedeemBalanceCodeAndClassifyCallback connect.ApiCallback[*BalanceCodeRedeemClassification]

// RedeemBalanceCodeAndClassify redeems a balance code into this network and
// answers what the redeem did (BalanceCodeRedeemClassificationFor): the
// redeem, sent as typed, and, unless it credited, the network's
// redeemed-code list. The callback runs once, on an sdk goroutine, always
// with a classification and a nil error: a transport failure is the
// `unknown` outcome.
func (self *Api) RedeemBalanceCodeAndClassify(secret string, callback RedeemBalanceCodeAndClassifyCallback) {
	self.RedeemBalanceCode(&RedeemBalanceCodeArgs{Secret: secret}, connect.NewApiCallback(func(result *RedeemBalanceCodeResult, err error) {
		if err != nil {
			// no answer to read: the redeem may have committed
			result = nil
		}
		// the redeem call's own failure goes with every classification
		withKind := func(classification *BalanceCodeRedeemClassification) *BalanceCodeRedeemClassification {
			classification.ErrorKind = ApiErrorKindFor(err)
			classification.RetryAfterMillis = ApiErrorRetryAfterMillisFor(err)
			return classification
		}
		if classification := BalanceCodeRedeemClassificationFor(result, nil, secret); classification.Outcome == BalanceCodeRedeemOutcomeRedeemed {
			callback.Result(withKind(classification), nil)
			return
		}
		self.GetNetworkRedeemedBalanceCodes(connect.NewApiCallback(func(listResult *GetNetworkRedeemedBalanceCodesResult, listErr error) {
			if listErr != nil {
				listResult = nil
			}
			callback.Result(withKind(BalanceCodeRedeemClassificationFor(result, RedeemedBalanceCodesOf(listResult), secret)), nil)
		}))
	}))
}
