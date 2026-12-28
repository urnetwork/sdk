//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_credits.go -- the credits that were added to the balance
// (DESIGN-UI T7), newest first: bought, from the plan, a promotion or added by
// support, with what is left of each; and among them each time in which nothing
// could spend it and that made it last longer. The api answers whole months back until
// they are a page's worth (GET /compute/statement?part=lots), so a page's cursor
// is the month to go on with (sidecar_compute_pages.go).
//
// A row says how it was added and never with what: the service keeps the card,
// the order and the store's id to itself. It says who would give the rest back:
// the card it was paid with, which the page asks (sidecar_compute_refund.go), or
// the store, which the person asks there.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// How a credit was added (SidecarComputeCreditRow.Kind). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarComputeCreditBought = "bought"
	// the compute plan's own of a month
	SidecarComputeCreditPlan      = "plan"
	SidecarComputeCreditPromotion = "promotion"
	// added by support
	SidecarComputeCreditAdjustment = "adjustment"
	// charged by pay as you go as the balance ran low
	SidecarComputeCreditPaygo = "paygo"
	// not a credit: what there was stays valid ExtendedDays longer, for a time in
	// which nothing could spend it. No money, and the state is ""
	SidecarComputeCreditExtended = "extended"
)

// What became of a credit (SidecarComputeCreditRow.State).
const (
	// some of it is left
	SidecarComputeCreditOpen = "open"
	SidecarComputeCreditUsed = "used"
	// what was left lapsed, a promotion's alone
	SidecarComputeCreditExpired = "expired"
	// some of it was paid back, and the rest may be left
	SidecarComputeCreditRefunded = "refunded"
	// the payment was returned, so it was taken from the balance
	SidecarComputeCreditReversed = "reversed"
)

// A credit that was added. Money is in nano-USD.
type SidecarComputeCreditRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the UTC day it was added, YYYY-MM-DD, to group by
	Day         string `json:"day"`
	AddedMillis int64  `json:"added_millis"`
	// SidecarComputeCredit*
	Kind          string `json:"kind"`
	State         string `json:"state"`
	AmountNanoUsd int64  `json:"amount_nano_usd"`
	LeftNanoUsd   int64  `json:"left_nano_usd"`
	// when a promotion lapses, 0 for one that expires with the balance
	ExpireMillis int64 `json:"expire_millis"`
	// when it lapsed or was taken back, 0 for neither
	EndedMillis     int64 `json:"ended_millis"`
	ExpiredNanoUsd  int64 `json:"expired_nano_usd"`
	RefundedNanoUsd int64 `json:"refunded_nano_usd"`
	// who gives the rest of it back (SidecarComputeRefundBy*), "" for nobody
	RefundBy string `json:"refund_by"`
	// what the card would get back now, for one who may ask for it, and until when
	// that can be asked for. Less than what is left where some of it is in use or
	// set aside. 0 where RefundBy is not the card
	RefundableNanoUsd int64 `json:"refundable_nano_usd"`
	RefundUntilMillis int64 `json:"refund_until_millis"`
	// the days of SidecarComputeCreditExtended, 0 for any other kind
	ExtendedDays int `json:"extended_days"`
}

func (self *SidecarComputeCreditRow) rowKey() string {
	return self.Key
}

func (self *SidecarComputeCreditRow) rowVersion() *int64 {
	return &self.Version
}

func (self *SidecarComputeCreditRow) rowMillis() int64 {
	return self.AddedMillis
}

type SidecarComputeCreditRowList struct {
	exportedList[*SidecarComputeCreditRow]
}

func NewSidecarComputeCreditRowList() *SidecarComputeCreditRowList {
	return &SidecarComputeCreditRowList{exportedList: *newExportedList[*SidecarComputeCreditRow]()}
}

// GET /compute/statement?part=lots.
type sidecarComputeCreditsAnswer struct {
	Lots             []*sidecarComputeLotAnswer `json:"lots"`
	PreviousLotMonth *string                    `json:"previous_lot_month"`
	// absent for none, and from a service of before
	Extensions []*sidecarComputeExtensionAnswer `json:"extensions"`
}

type sidecarComputeExtensionAnswer struct {
	DayCount    int   `json:"day_count"`
	StartTimeMs int64 `json:"start_time_ms"`
	EndTimeMs   int64 `json:"end_time_ms"`
}

// The extension as its row, on the day it ended, nil for one that lacks what it
// must have.
func (self *sidecarComputeExtensionAnswer) row() *SidecarComputeCreditRow {
	if self.DayCount <= 0 || self.StartTimeMs <= 0 || self.EndTimeMs < self.StartTimeMs {
		return nil
	}
	return &SidecarComputeCreditRow{
		// a network has one at a time
		Key: "extended/" + strconv.FormatInt(self.StartTimeMs, 10), Day: time.UnixMilli(self.EndTimeMs).UTC().Format(time.DateOnly),
		AddedMillis: self.EndTimeMs, Kind: SidecarComputeCreditExtended, ExtendedDays: self.DayCount,
	}
}

type sidecarComputeLotAnswer struct {
	LotId            string `json:"lot_id"`
	Kind             int    `json:"kind"`
	Market           int    `json:"market"`
	AmountNanoUsd    *int64 `json:"amount_nano_usd"`
	RemainingNanoUsd int64  `json:"remaining_nano_usd"`
	CreateTimeMs     int64  `json:"create_time_ms"`
	ExpireTimeMs     int64  `json:"expire_time_ms"`
	ReversedTimeMs   int64  `json:"reversed_time_ms"`
	LapsedNanoUsd    int64  `json:"lapsed_nano_usd"`
	RefundedNanoUsd  int64  `json:"refunded_nano_usd"`
	// absent where nothing can go back to a card, for one who may not ask for it,
	// and from a service of before
	RefundableNanoUsd int64 `json:"refundable_nano_usd"`
	RefundUntilMs     int64 `json:"refund_until_ms"`
}

// The service's numbers for how a credit was added.
var sidecarComputeCreditKinds = map[int]string{
	1: SidecarComputeCreditBought,
	2: SidecarComputeCreditPlan,
	3: SidecarComputeCreditPromotion,
	4: SidecarComputeCreditAdjustment,
	5: SidecarComputeCreditPaygo,
}

// The credit as its row, nil for one that lacks what it must have.
func (self *sidecarComputeLotAnswer) row(now time.Time) *SidecarComputeCreditRow {
	kind, known := sidecarComputeCreditKinds[self.Kind]
	if !known || self.LotId == "" || self.AmountNanoUsd == nil || *self.AmountNanoUsd < 0 || self.CreateTimeMs <= 0 ||
		self.RemainingNanoUsd < 0 || self.LapsedNanoUsd < 0 || self.RefundedNanoUsd < 0 || self.RefundableNanoUsd < 0 {
		return nil
	}
	row := &SidecarComputeCreditRow{
		Key: self.LotId, Day: time.UnixMilli(self.CreateTimeMs).UTC().Format(time.DateOnly), AddedMillis: self.CreateTimeMs, Kind: kind,
		State: SidecarComputeCreditOpen, AmountNanoUsd: *self.AmountNanoUsd, LeftNanoUsd: self.RemainingNanoUsd, RefundedNanoUsd: self.RefundedNanoUsd,
	}
	if kind == SidecarComputeCreditPromotion {
		row.ExpireMillis = self.ExpireTimeMs
	}
	// what lapsed is written down a while after the time, and is no longer there to spend from then on
	expired := self.LapsedNanoUsd
	if 0 < row.ExpireMillis && row.ExpireMillis <= now.UnixMilli() {
		expired += self.RemainingNanoUsd
	}
	switch {
	case 0 < self.ReversedTimeMs:
		row.State, row.EndedMillis, row.LeftNanoUsd = SidecarComputeCreditReversed, self.ReversedTimeMs, 0
	case 0 < expired:
		row.State, row.EndedMillis, row.ExpiredNanoUsd, row.LeftNanoUsd = SidecarComputeCreditExpired, row.ExpireMillis, expired, 0
	case 0 < self.RefundedNanoUsd:
		row.State = SidecarComputeCreditRefunded
	case self.RemainingNanoUsd == 0:
		row.State = SidecarComputeCreditUsed
	}
	switch {
	case row.LeftNanoUsd == 0:
	case 0 < self.RefundableNanoUsd && now.UnixMilli() < self.RefundUntilMs:
		row.RefundBy, row.RefundableNanoUsd, row.RefundUntilMillis = SidecarComputeRefundByCard, self.RefundableNanoUsd, self.RefundUntilMs
	case now.Before(time.UnixMilli(self.CreateTimeMs).Add(sidecarComputeStoreRefundWindow)):
		row.RefundBy = sidecarComputeRefundStores[self.Market]
	}
	return row
}

// The credits added up to the end of the month cursor, "" for this one.
func (self *sidecarComputePlansApiSource) credits(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeCreditRow], error) {
	now := time.Now()
	month := sidecarComputeCreditsMonth(cursor, now)
	reply := &sidecarComputeCreditsAnswer{}
	if err := self.get(ctx, "/compute/statement?part=lots&month="+url.QueryEscape(month), reply); err != nil {
		return nil, sidecarComputeCreditsError(err)
	}
	return reply.page(month, now)
}

func sidecarComputeCreditsMonth(cursor string, now time.Time) string {
	if cursor == "" {
		return now.UTC().Format(sidecarComputeMonthLayout)
	}
	return cursor
}

// The answer for month as a page of rows.
func (self *sidecarComputeCreditsAnswer) page(month string, now time.Time) (*sidecarComputeAnswer[SidecarComputeCreditRow], error) {
	previous := self.PreviousLotMonth
	if previous == nil || month <= *previous {
		// a month that isn't before this one would be read for ever
		return nil, errSidecarComputeAnswer
	}
	answer := &sidecarComputeAnswer[SidecarComputeCreditRow]{nextCursor: *previous}
	for _, lot := range self.Lots {
		if lot == nil {
			return nil, errSidecarComputeAnswer
		}
		row := lot.row(now)
		if row == nil {
			return nil, errSidecarComputeAnswer
		}
		answer.rows = append(answer.rows, row)
	}
	for _, extension := range self.Extensions {
		if extension == nil {
			return nil, errSidecarComputeAnswer
		}
		row := extension.row()
		if row == nil {
			return nil, errSidecarComputeAnswer
		}
		answer.rows = append(answer.rows, row)
	}
	slices.SortStableFunc(answer.rows, func(a *SidecarComputeCreditRow, b *SidecarComputeCreditRow) int {
		return cmp.Compare(b.AddedMillis, a.AddedMillis)
	})
	return answer, nil
}

const sidecarComputeMonthLayout = "2006-01"

// The code of a refusal to somebody whose role sees their own part alone.
const sidecarComputeCodeMayNotSee = "may_not_see"

// Why the credits can't be shown. A service of before them, or with no compute
// yet, has none to show; and somebody whose role sees their own use alone may
// not see them.
func sidecarComputeCreditsError(err error) error {
	var refusal *ComputeApiError
	if errors.As(err, &refusal) {
		switch {
		case refusal.Code == sidecarComputeCodeMayNotSee:
			return &sidecarReadError{state: SidecarReadNotAllowed}
		case refusal.StatusCode == http.StatusBadRequest || refusal.StatusCode == http.StatusNotFound:
			return errSidecarComputeNoDevice
		}
	}
	return sidecarComputeApiReadError(err)
}
