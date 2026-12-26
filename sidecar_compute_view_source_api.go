//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_view_source_api.go -- the compute balance's page over the
// app's own Api, for an account that has no sidecar here, as on ur.io and in an
// app where none is set up. The service gives what was spent by model or agent to
// a device the person approved and to no one else, so that part is unavailable.
// Names of agents, members and enclaves are kept on devices, so a charge shows
// none.

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
)

// Opens the balance's page over this Api alone, which it ends with: for an app
// where no Sidecar is set up, and for ur.io.
func (self *Api) OpenSidecarComputeViewController() *SidecarComputeViewController {
	return newSidecarComputeViewController(self.ctx, newSidecarComputeViewApiSource(self.ctx, self), defaultSidecarComputeViewSettings())
}

type sidecarComputeViewApiSource struct {
	*sidecarComputePlansApiSource
}

func newSidecarComputeViewApiSource(ctx context.Context, api *Api) *sidecarComputeViewApiSource {
	return &sidecarComputeViewApiSource{sidecarComputePlansApiSource: newSidecarComputePlansApiSource(ctx, api)}
}

func (self *sidecarComputeViewApiSource) account(ctx context.Context) (*sidecarComputeAccount, error) {
	balance, reserves, err := self.readBalance(ctx)
	if err != nil {
		return nil, err
	}
	account := &sidecarComputeAccount{
		version: balance.Version, state: balance.State, balanceNanoUsd: *balance.BalanceNanoUsd, availableNanoUsd: *balance.AvailableNanoUsd,
		heldNanoUsd: balance.HeldNanoUsd, promoNanoUsd: balance.PromoNanoUsd, mayBuy: balance.MayBuy, salesOpen: balance.SalesOpen,
		creditExpireMillis: balance.CreditExpireTimeMs, updateMillis: balance.UpdateTimeMs,
		atRiskEnclaveCount: len(balance.AtRiskEnclaveIds), indexerDaysLeft: -1,
	}
	if balance.IndexerDaysLeft != nil && 0 <= *balance.IndexerDaysLeft {
		account.indexerDaysLeft = *balance.IndexerDaysLeft
	}
	if balance.State == "suspended" && balance.MayBuy && time.Now().UnixMilli() < balance.StorageDeleteTimeMs {
		account.storageDeleteMillis = balance.StorageDeleteTimeMs
		account.storageAddCredit = balance.SalesOpen
	}
	if storage := balance.StorageReserve; storage != nil {
		account.storage = &sidecarComputeStorageReserve{
			amountNanoUsd: storage.AmountNanoUsd, targetNanoUsd: storage.TargetNanoUsd, byteCount: storage.HeldBytes, funded: storage.Funded,
		}
	}
	for _, reserve := range reserves.Reserves {
		if reserve != nil && reserve.Open {
			account.reserves = append(account.reserves, sidecarComputeAccountReserve{
				enclaveId: reserve.EnclaveId, endMillis: reserve.PeriodEndMs, amountNanoUsd: reserve.AmountNanoUsd,
				leftNanoUsd: reserve.LeftNanoUsd, renew: reserve.Renew, open: true, fixed: true,
			})
		}
	}
	return account, nil
}

func (self *sidecarComputeViewApiSource) spend(ctx context.Context, by string) (*sidecarComputeSpend, error) {
	return nil, errSidecarComputeNoDevice
}

// GET /compute/charges.
type sidecarComputeChargesAnswer struct {
	Charges []*struct {
		ChargeId      string `json:"charge_id"`
		Kind          int    `json:"kind"`
		CatalogId     string `json:"catalog_id"`
		DeclaredId    string `json:"declared_id"`
		BindingBudget string `json:"binding_budget"`
		Units         struct {
			Searches int64 `json:"searches"`
		} `json:"units"`
		AmountNanoUsd  *int64 `json:"amount_nano_usd"`
		OverrunNanoUsd int64  `json:"overrun_nano_usd"`
		StartTimeMs    int64  `json:"start_time_ms"`
	} `json:"charges"`
	NextCursor string `json:"next_cursor"`
}

func (self *sidecarComputeViewApiSource) charges(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeChargeRow], error) {
	path := "/compute/charges"
	if cursor != "" {
		path += "?cursor=" + url.QueryEscape(cursor)
	}
	reply := &sidecarComputeChargesAnswer{}
	if err := self.get(ctx, path, reply); err != nil {
		return nil, sidecarComputeApiReadError(err)
	}
	answer := &sidecarComputeAnswer[SidecarComputeChargeRow]{nextCursor: reply.NextCursor}
	for _, charge := range reply.Charges {
		if charge == nil || charge.ChargeId == "" || charge.AmountNanoUsd == nil || charge.StartTimeMs <= 0 {
			// a row with no amount is not a charge of nothing
			return nil, errSidecarComputeAnswer
		}
		row := &SidecarComputeChargeRow{
			Key: charge.ChargeId, Day: time.UnixMilli(charge.StartTimeMs).UTC().Format(time.DateOnly), StartMillis: charge.StartTimeMs,
			Service: sidecarComputeKindService(charge.Kind), AmountNanoUsd: *charge.AmountNanoUsd, SearchCount: charge.Units.Searches,
			// a model's public id, in the place of the name a device has for it
			ModelName: sidecarShownText(charge.CatalogId),
		}
		if 0 < charge.OverrunNanoUsd {
			row.OverrunNanoUsd, row.Budget = charge.OverrunNanoUsd, charge.BindingBudget
			if charge.DeclaredId != charge.CatalogId {
				row.AskedModel = sidecarShownText(charge.DeclaredId)
			}
		}
		answer.rows = append(answer.rows, row)
	}
	return answer, nil
}

// GET and POST /compute/terms.
type sidecarComputeTermsAnswer struct {
	TermsVersion    int64 `json:"terms_version"`
	WebSearchClause *struct {
		Version int64  `json:"version"`
		Text    string `json:"text"`
	} `json:"web_search_clause"`
	Accepted []*struct {
		Clause       string `json:"clause"`
		Version      int64  `json:"version"`
		AcceptTimeMs int64  `json:"accept_time_ms"`
	} `json:"accepted"`
	MayAccept bool `json:"may_accept"`
}

const sidecarComputeTermsClauseWebSearch = "web_search"

func (self *sidecarComputeViewApiSource) terms(ctx context.Context) (*sidecarComputeTerms, error) {
	reply := &sidecarComputeTermsAnswer{}
	if err := self.get(ctx, "/compute/terms", reply); err != nil {
		return nil, sidecarComputeApiReadError(err)
	}
	if reply.TermsVersion <= 0 {
		return nil, errSidecarComputeAnswer
	}
	terms := &sidecarComputeTerms{mayAccept: reply.MayAccept}
	if clause := reply.WebSearchClause; clause != nil && 0 < clause.Version {
		if text := sidecarShownText(clause.Text); strings.TrimSpace(text) != "" {
			terms.version, terms.text = clause.Version, text
		}
	}
	for _, accepted := range reply.Accepted {
		if accepted != nil && accepted.Clause == sidecarComputeTermsClauseWebSearch && terms.acceptedVersion < accepted.Version {
			terms.acceptedVersion, terms.acceptedMillis = accepted.Version, accepted.AcceptTimeMs
		}
	}
	terms.searchAccepted = 0 < terms.acceptedVersion
	terms.searchCurrent = terms.searchAccepted && reply.WebSearchClause != nil && reply.WebSearchClause.Version == terms.acceptedVersion
	return terms, nil
}

func (self *sidecarComputeViewApiSource) acceptTerms(ctx context.Context, version int64) error {
	return sidecarComputeApiActError(self.post(ctx, "/compute/terms", map[string]any{
		"clause": sidecarComputeTermsClauseWebSearch, "version": version,
	}, &sidecarComputeTermsAnswer{}), true)
}

// POST /compute/promo/redeem.
type sidecarComputeRedemptionAnswer struct {
	CreditNanoUsd int64 `json:"credit_nano_usd"`
	ExpireTimeMs  int64 `json:"expire_time_ms"`
}

func (self *sidecarComputeViewApiSource) redeem(ctx context.Context, code string) (*sidecarComputeRedemption, error) {
	reply := &sidecarComputeRedemptionAnswer{}
	if err := self.post(ctx, "/compute/promo/redeem", map[string]string{"code": code}, reply); err != nil {
		var refusal *ComputeApiError
		if errors.As(err, &refusal) {
			switch refusal.Code {
			case SidecarComputeRedeemUnknown, SidecarComputeRedeemEnded, SidecarComputeRedeemUsed, SidecarComputeRedeemRecently, SidecarComputeRedeemPaidNeeded:
				return nil, &sidecarComputeActError{id: refusal.Code, refused: true}
			}
		}
		return nil, sidecarComputeApiActError(err, true)
	}
	if reply.CreditNanoUsd <= 0 || reply.ExpireTimeMs <= 0 {
		return nil, sidecarComputeApiActError(errSidecarComputeAnswer, true)
	}
	return &sidecarComputeRedemption{creditNanoUsd: reply.CreditNanoUsd, expireMillis: reply.ExpireTimeMs}, nil
}

// Only a device sets an enclave's month aside, and the page offers no switch.
func (self *sidecarComputeViewApiSource) reserve(ctx context.Context, enclaveId string, on bool) (int64, error) {
	return 0, &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
}

func (self *sidecarComputeViewApiSource) listen(changed func()) Sub {
	return newSub(func() {})
}
