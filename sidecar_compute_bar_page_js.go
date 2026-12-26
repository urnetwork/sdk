//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_compute_bar_page_js.go -- the compute balance bar as the core of ur.io's
// page Worker reads it. The page's own bar (sidecar_compute_bar_source_api.go) is
// the first: this one is fresher only after an act of the Worker.

import (
	"context"
	"errors"
	"net/http"

	"github.com/urnetwork/sidecar"
)

// Opens the compute balance bar of the network that this browser was let into. It
// reads as it starts and at Refresh.
func (self *Sidecar) OpenComputeBarViewController() *SidecarComputeBarViewController {
	source := &sidecarComputeBarPageSource{sidecarViewMember: newSidecarViewMember(self, nil), owner: self}
	return newSidecarComputeBarViewController(self.ctx, source, defaultSidecarComputeBarSettings())
}

type sidecarComputeBarPageSource struct {
	sidecarViewMember
	owner *Sidecar
}

// See sidecarComputeBarSource.
func (self *sidecarComputeBarPageSource) amounts(ctx context.Context) (*sidecarComputeBarAmounts, error) {
	client, err := self.owner.pageComputeClient()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	balance, err := client.BalanceOfPeriod(ctx)
	var refusal *sidecar.SidecarApiError
	switch {
	case errors.As(err, &refusal) && refusal.Status == http.StatusForbidden:
		return nil, errSidecarComputeBarNotAllowed
	case errors.As(err, &refusal) && (refusal.Status == http.StatusNotFound || refusal.Code == sidecar.ComputeRefusalNotBuilt || refusal.Code == "unavailable"):
		return nil, errSidecarComputeBarNone
	case err != nil:
		return nil, sidecarComputePlansReadError(err)
	case balance.Period == nil:
		// a role that sees its own use alone
		return nil, errSidecarComputeBarNotAllowed
	}
	amounts := &sidecarComputeBarAmounts{
		version: int64(balance.Version), state: string(balance.State), plan: balance.Period.Plan, startMillis: balance.Period.StartTime.UnixMilli(),
		usedNanoUsd: balance.Period.UsedNanoUsd, setAsideNanoUsd: balance.Period.SetAsideNanoUsd, availableNanoUsd: balance.AvailableNanoUsd,
		updateMillis: balance.UpdateTime.UnixMilli(),
	}
	if storage := balance.Storage; storage != nil {
		amounts.storageIncludedByteCount, amounts.storageUsedByteCount = storage.IncludedByteCount, storage.HeldByteCount
		amounts.storageMonthNanoUsd = storage.MonthNanoUsd
	}
	return amounts, nil
}

// See sidecarComputeBarSource.
func (self *sidecarComputeBarPageSource) listen(polled func(), moved func(version int64)) Sub {
	return newSub(func() {})
}
