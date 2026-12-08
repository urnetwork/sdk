package sdk

import (
	"strings"

	"github.com/urnetwork/connect"
)

// A balance code's redeem, read once for every app (owner 2026-12-08: "Fix
// now, through the SDK"). The server refuses a data code that never existed
// and one this network already redeemed with the same words, refuses a gift
// code another network redeemed in words only ("Balance code already
// redeemed."), and an answer lost in transport may hide a redeem that
// committed. So a redeem that did not plainly credit is read again with the
// network's own redeemed-code list before an app says anything.
//
// Each app drew this flow itself. Apple's copy confirmed a data code this
// network already held as a fresh redeem, with its bytes, called a transport
// failure an invalid code, and called another network's gift invalid; the
// others matched the server's words for "already redeemed" each in their own
// way. Api.RedeemBalanceCodeAndClassify runs the flow, and
// BalanceCodeRedeemClassificationFor is its rule.

// What a balance code's redeem did, as every app confirms or refuses it.
type BalanceCodeRedeemClassification struct {
	// One of the BalanceCodeRedeemOutcome* values:
	//   - redeemed: this redeem credited the code, or the code is a gift
	//     whose year of Pro this network already holds, found on its list
	//     after a refusal or a lost answer (Pro is set);
	//   - already_redeemed: a data code on this network's list (its data is
	//     already on the balance), or a code the server says is redeemed and
	//     that is not on the list (another network holds it);
	//   - invalid, own_gift, welcome_offer: the server's refusals;
	//   - unknown: no answer, and not on the list. The redeem may have
	//     committed: the app says to check the balance before trying again.
	Outcome string `json:"outcome"`
	// the data a redeemed data code added, in bytes; 0 otherwise
	AddedByteCount int64 `json:"added_byte_count"`
	// The year of Pro a redeemed gift code granted; nil for a data code and
	// for every other outcome. A gift found on the list has only its end: no
	// start, and Queued false, since the list does not say.
	Pro *RedeemBalanceCodePro `json:"pro,omitempty"`
	// the server's words for an invalid outcome, when it sent any
	RefusalMessage string `json:"refusal_message,omitempty"`
}

// The server's words for a code that is already redeemed: a gift code's
// refusal, whoever redeemed it (server model balanceCodeRedeemedMessage). The
// server sends no code for it, and its own redeem retry reads its answer the
// same way (server subscription_controller.go).
const balanceCodeAlreadyRedeemedWords = "already redeemed"

// BalanceCodeRedeemClassificationFor reads a redeem into what it did. Never nil.
//   - result is the redeem's answer; nil when the call failed in transport.
//   - redeemedCodes is the network's own redeemed-code list
//     (Api.GetNetworkRedeemedBalanceCodes); nil when it was not read, or its
//     read failed. A redeem that credited needs no list.
//   - secret is the code as typed. It is found on the list as the server
//     reads a typed code (NormalizeBalanceCodeSecret).
func BalanceCodeRedeemClassificationFor(
	result *RedeemBalanceCodeResult,
	redeemedCodes *RedeemedBalanceCodeList,
	secret string,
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
				Pro:     &RedeemBalanceCodePro{EndTime: listed.EndTime},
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
		if strings.Contains(strings.ToLower(result.Error.Message), balanceCodeAlreadyRedeemedWords) {
			// redeemed, and not by this network
			return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeAlreadyRedeemed}
		}
		return &BalanceCodeRedeemClassification{
			Outcome:        BalanceCodeRedeemOutcomeInvalid,
			RefusalMessage: result.Error.Message,
		}
	}
	return &BalanceCodeRedeemClassification{Outcome: BalanceCodeRedeemOutcomeUnknown}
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
		if classification := BalanceCodeRedeemClassificationFor(result, nil, secret); classification.Outcome == BalanceCodeRedeemOutcomeRedeemed {
			callback.Result(classification, nil)
			return
		}
		self.GetNetworkRedeemedBalanceCodes(connect.NewApiCallback(func(listResult *GetNetworkRedeemedBalanceCodesResult, err error) {
			var redeemedCodes *RedeemedBalanceCodeList
			if err == nil && listResult != nil && listResult.Error == nil {
				redeemedCodes = listResult.BalanceCodes
			}
			callback.Result(BalanceCodeRedeemClassificationFor(result, redeemedCodes, secret), nil)
		}))
	}))
}
