//go:build !ios_extension && !js

package sdk

// sidecar_compute_view_source.go -- the compute balance's page over the sidecar,
// in process or through the daemon (sidecar_compute.go).

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Bound to the network as the plan sheets' source is, which reads the plans for
// it.
type sidecarComputeViewCoreSource struct {
	*sidecarComputePlansCoreSource
}

func newSidecarComputeViewSource(owner *Sidecar, api *Api) sidecarComputeViewSource {
	return &sidecarComputeViewCoreSource{sidecarComputePlansCoreSource: newSidecarComputePlansCoreSource(owner, api)}
}

// By the person's own sign-in, which is also told what a refund would give back. An app that holds none, as Windows and
// Linux after a restart, reads them with the device's word, as it reads the spend.
func (self *sidecarComputeViewCoreSource) credits(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeCreditRow], error) {
	if self.added != nil && self.api.networkCredential() != "" {
		return self.added.credits(ctx, cursor)
	}
	now := time.Now()
	month := sidecarComputeCreditsMonth(cursor, now)
	word, err := self.compute.credits(ctx, month)
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil && refusal.Code == sidecarComputeCodeMayNotSee {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	reply := &sidecarComputeCreditsAnswer{}
	if err := sidecarComputeReadJson(word, err, reply); err != nil {
		return nil, err
	}
	return reply.page(month, now)
}

func (self *sidecarComputeViewCoreSource) refund(ctx context.Context, key string, amountNanoUsd int64) (int64, error) {
	if self.added == nil {
		return 0, &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	return self.added.refund(ctx, key, amountNanoUsd)
}

func (self *sidecarComputeViewCoreSource) account(ctx context.Context) (*sidecarComputeAccount, error) {
	word, err := self.compute.balance(ctx)
	account, err := sidecarComputeAccountOf(word, err)
	if err != nil {
		return nil, err
	}
	if self.api != nil {
		self.api.tellComputeVersion(account.version)
	}
	if 0 < len(account.reserves) {
		// only for their names: without it the amounts still show
		if enclaves, err := self.enclaves(ctx); err == nil {
			names := map[string]string{}
			for _, enclave := range enclaves {
				names[enclave.enclaveId] = sidecarShownText(enclave.name)
			}
			for i := range account.reserves {
				account.reserves[i].name = names[account.reserves[i].enclaveId]
			}
		}
	}
	return account, nil
}

func sidecarComputeAccountOf(word string, err error) (*sidecarComputeAccount, error) {
	reply := &struct {
		sidecar.ComputeBalance
		// an answer with no amount is not a balance of nothing
		BalanceNanoUsd   *int64                        `json:"balance_nano_usd"`
		AvailableNanoUsd *int64                        `json:"available_nano_usd"`
		StorageWarning   *sidecarComputeStorageWarning `json:"storage_warning"`
	}{}
	if err := sidecarComputeReadJson(word, err, reply); err != nil {
		return nil, err
	}
	if reply.BalanceNanoUsd == nil || reply.AvailableNanoUsd == nil {
		return nil, errSidecarComputeRequest
	}
	account := &sidecarComputeAccount{
		version: int64(reply.Version), state: string(reply.State), balanceNanoUsd: *reply.BalanceNanoUsd, availableNanoUsd: *reply.AvailableNanoUsd,
		heldNanoUsd: reply.HeldNanoUsd, promoNanoUsd: reply.PromoNanoUsd, mayBuy: reply.MayBuy, salesOpen: reply.SalesOpen,
		updateMillis: sidecarComputeMillis(reply.UpdateTime), atRiskEnclaveCount: len(reply.AtRiskEnclaveIds), indexerDaysLeft: -1,
	}
	if reply.CreditExpireTime != nil {
		account.creditExpireMillis = sidecarComputeMillis(*reply.CreditExpireTime)
	}
	if reply.IndexerDaysLeft != nil && 0 <= *reply.IndexerDaysLeft {
		account.indexerDaysLeft = *reply.IndexerDaysLeft
	}
	if warning := reply.StorageWarning; warning != nil && warning.MoveToIslands && 0 < warning.DaysLeft {
		account.storageDeleteMillis = warning.DeleteTimeMs
		account.storageAddCredit = warning.AddCredit && reply.SalesOpen
	}
	if storage := reply.StorageReserve; storage != nil {
		account.storage = &sidecarComputeStorageReserve{
			amountNanoUsd: storage.AmountNanoUsd, targetNanoUsd: storage.TargetNanoUsd, byteCount: storage.HeldBytes, funded: storage.Funded,
		}
	}
	for _, reserve := range reply.Reserves {
		if reserve != nil {
			account.reserves = append(account.reserves, sidecarComputeAccountReserve{
				enclaveId: reserve.EnclaveId.String(), endMillis: reserve.PeriodEndMs, amountNanoUsd: reserve.AmountNanoUsd,
				leftNanoUsd: reserve.LeftNanoUsd, renew: reserve.Renew, open: reserve.Open,
			})
		}
	}
	return account, nil
}

func (self *sidecarComputeViewCoreSource) spend(ctx context.Context, by string) (*sidecarComputeSpend, error) {
	word, err := self.compute.spend(ctx, sidecar.ComputeSpendBy(by))
	return sidecarComputeSpendOf(word, err)
}

func (self *sidecarComputeViewCoreSource) charges(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeChargeRow], error) {
	word, err := self.compute.charges(ctx, cursor)
	return sidecarComputeChargesOf(word, err)
}

func sidecarComputeChargesOf(word string, err error) (*sidecarComputeAnswer[SidecarComputeChargeRow], error) {
	reply := &sidecar.ComputeChargesView{}
	if err := sidecarComputeReadJson(word, err, reply); err != nil {
		return nil, err
	}
	answer := &sidecarComputeAnswer[SidecarComputeChargeRow]{nextCursor: reply.NextCursor}
	for _, row := range reply.Charges {
		if row == nil || row.Charge == nil {
			continue
		}
		charge, names := row.Charge, row.Names
		if names == nil {
			names = &sidecar.ComputeRowNames{}
		}
		read := &SidecarComputeChargeRow{
			Key: charge.ChargeId.String(), Day: charge.StartTime.UTC().Format(time.DateOnly), StartMillis: sidecarComputeMillis(charge.StartTime),
			Service: sidecarComputeServiceOf("", charge.Kind), AmountNanoUsd: charge.AmountNanoUsd,
			SearchCount: charge.Units.Searches,
		}
		// an id that is not there is named as well, with a word for none
		if charge.CatalogId != "" {
			read.ModelName = sidecarModelShownName(nil, sidecarComputeNameOf(names.Model))
		}
		if charge.AgentId != nil {
			read.AgentName = sidecarComputeNameOf(names.Agent)
		}
		if charge.MemberId != nil {
			read.MemberName = sidecarComputeNameOf(names.Member)
		}
		if charge.EnclaveId != nil {
			read.EnclaveName = sidecarComputeNameOf(names.Enclave)
		}
		if charge.Provider != 0 {
			read.ProviderName = sidecarComputeNameOf(names.Provider)
		}
		if 0 < charge.OverrunNanoUsd {
			read.OverrunNanoUsd = charge.OverrunNanoUsd
			read.Budget = charge.BindingBudget
			if charge.DeclaredId != charge.CatalogId {
				read.AskedModel = sidecarShownText(charge.DeclaredId)
			}
		}
		answer.rows = append(answer.rows, read)
	}
	return answer, nil
}

func (self *sidecarComputeViewCoreSource) terms(ctx context.Context) (*sidecarComputeTerms, error) {
	word, err := self.compute.terms(ctx)
	return sidecarComputeTermsOf(word, err)
}

func sidecarComputeTermsOf(word string, err error) (*sidecarComputeTerms, error) {
	reply := &sidecar.ComputeTerms{}
	if err := sidecarComputeReadJson(word, err, reply); err != nil {
		return nil, err
	}
	terms := &sidecarComputeTerms{mayAccept: reply.MayAccept, searchAccepted: reply.SearchAccepted, searchCurrent: reply.SearchCurrent}
	if clause := reply.WebSearchClause; clause != nil && 0 < clause.Version {
		if text := sidecarShownText(clause.Text); strings.TrimSpace(text) != "" {
			terms.version, terms.text = clause.Version, text
		}
	}
	for _, accepted := range reply.Accepted {
		if accepted != nil && accepted.Clause == sidecar.ComputeTermsClauseWebSearch && terms.acceptedVersion < accepted.Version {
			terms.acceptedVersion, terms.acceptedMillis = accepted.Version, sidecarComputeMillis(accepted.AcceptTime)
		}
	}
	return terms, nil
}

func (self *sidecarComputeViewCoreSource) acceptTerms(ctx context.Context, version int64) error {
	return sidecarComputePlansActError(self.compute.AcceptTerms(strconv.FormatInt(version, 10)), true)
}

func (self *sidecarComputeViewCoreSource) redeem(ctx context.Context, code string) (*sidecarComputeRedemption, error) {
	word, err := self.compute.Redeem(code)
	return sidecarComputeRedemptionOf(word, err)
}

func sidecarComputeRedemptionOf(word string, err error) (*sidecarComputeRedemption, error) {
	if err != nil {
		return nil, sidecarComputePlansActError(err, true)
	}
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
		switch refusal.Code {
		case SidecarComputeRedeemUnknown, SidecarComputeRedeemEnded, SidecarComputeRedeemUsed, SidecarComputeRedeemRecently, SidecarComputeRedeemPaidNeeded:
			return nil, &sidecarComputeActError{id: refusal.Code, refused: true}
		}
		return nil, sidecarComputePlansActError(&sidecarComputeRefusalError{code: refusal.Code}, false)
	}
	reply := &struct {
		CreditNanoUsd *int64    `json:"credit_nano_usd"`
		ExpireTime    time.Time `json:"expire_time"`
	}{}
	if err := json.Unmarshal([]byte(word), reply); err != nil {
		return nil, err
	}
	if reply.CreditNanoUsd == nil {
		return nil, errSidecarComputeRequest
	}
	return &sidecarComputeRedemption{creditNanoUsd: *reply.CreditNanoUsd, expireMillis: sidecarComputeMillis(reply.ExpireTime)}, nil
}

func (self *sidecarComputeViewCoreSource) reserve(ctx context.Context, enclaveId string, on bool) (int64, error) {
	word, err := self.compute.Reserve(enclaveId, on)
	if err != nil {
		return 0, sidecarComputePlansActError(err, true)
	}
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
		return 0, sidecarComputePlansActError(&sidecarComputeRefusalError{code: refusal.Code}, false)
	}
	reply := &sidecar.ComputeReserveResult{}
	if err := json.Unmarshal([]byte(word), reply); err != nil {
		return 0, err
	}
	if reply.Unfunded {
		// what is missing, and at least something, so it is never taken for done
		return max(1, reply.NeedNanoUsd-reply.AvailableNanoUsd), nil
	}
	return 0, nil
}

func (self *sidecarComputeViewCoreSource) listen(changed func()) Sub {
	return self.compute.AddListener(&sidecarComputeViewListening{changed: changed})
}

type sidecarComputeViewListening struct {
	changed func()
}

func (self *sidecarComputeViewListening) OnComputeChanged() {
	self.changed()
}

// Hears of what this Sidecar's own acts did to the balance, and starts no reads.
func sidecarComputeListenMoved(owner *Sidecar, moved func()) Sub {
	compute := owner.Compute()
	if compute == nil {
		return newSub(func() {})
	}
	return compute.listenMoved(moved)
}
