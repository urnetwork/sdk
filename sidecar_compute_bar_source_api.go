//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_bar_source_api.go -- the compute balance bar over the app's own
// Api, with the person's own sign-in: it shows wherever the transfer balance bar
// does, whether or not a Sidecar is set up.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/urnetwork/connect"
)

// Opens the compute balance bar for the person signed in to this Api, one for all
// the bars of the app. It ends with the Api.
func (self *Api) OpenSidecarComputeBarViewController() *SidecarComputeBarViewController {
	source := &sidecarComputeBarApiSource{sidecarComputePlansApiSource: newSidecarComputePlansApiSource(self.ctx, self)}
	return newSidecarComputeBarViewController(self.ctx, source, defaultSidecarComputeBarSettings())
}

// Whether the bar is of the person signed in to api now. Ask as the device's Api
// or the sign-in may have changed: when it is not, close it and open another.
func (self *SidecarComputeBarViewController) ReadsApi(api *Api) bool {
	source, ok := self.source.(*sidecarComputeBarApiSource)
	return ok && api != nil && source.api == api && self.checkMember()
}

// Reads the balance again after what is bought, redeemed or set aside through this
// Sidecar; nil for none, which the host calls before it closes the one it
// attached. The bar shows without.
func (self *SidecarComputeBarViewController) AttachSidecar(owner *Sidecar) {
	if owner == nil {
		self.attach(nil)
		return
	}
	self.attach(func(moved func()) Sub {
		return sidecarComputeListenMoved(owner, moved)
	})
}

type sidecarComputeBarApiSource struct {
	*sidecarComputePlansApiSource
}

// GET /compute/balance?with=period, as far as the bar shows it.
type sidecarComputeBarAnswer struct {
	AvailableNanoUsd *int64 `json:"available_nano_usd"`
	State            string `json:"state"`
	Version          int64  `json:"version"`
	UpdateTimeMs     int64  `json:"update_time_ms"`
	Period           *struct {
		StartTimeMs     int64  `json:"start_time_ms"`
		Plan            bool   `json:"plan"`
		UsedNanoUsd     *int64 `json:"used_nano_usd"`
		SetAsideNanoUsd *int64 `json:"set_aside_nano_usd"`
	} `json:"period"`
	// absent where the plan includes none that the network can use, and from a service
	// of before it
	Storage *struct {
		IncludedByteCount *int64 `json:"included_byte_count"`
		HeldByteCount     *int64 `json:"held_byte_count"`
		MonthNanoUsd      *int64 `json:"month_nano_usd"`
	} `json:"storage"`
}

// See sidecarComputeBarSource.
func (self *sidecarComputeBarApiSource) amounts(ctx context.Context) (*sidecarComputeBarAmounts, error) {
	if sidecarComputeIsGuest(self.api) {
		// the service takes no guest's question: a guest can't buy, redeem or be given
		// credit, so there is nothing to ask
		return &sidecarComputeBarAmounts{startMillis: sidecarComputeRecentStart(time.Now()).UnixMilli()}, nil
	}
	answer := &sidecarComputeBarAnswer{}
	if err := self.get(ctx, "/compute/balance?with=period", answer); err != nil {
		return nil, sidecarComputeBarReadError(err)
	}
	period := answer.Period
	switch {
	case answer.AvailableNanoUsd == nil:
		return nil, errSidecarComputeAnswer
	case period == nil:
		// a role that sees its own use alone
		return nil, errSidecarComputeBarNotAllowed
	case period.UsedNanoUsd == nil || period.SetAsideNanoUsd == nil:
		return nil, errSidecarComputeAnswer
	}
	amounts := &sidecarComputeBarAmounts{
		version: answer.Version, state: answer.State, plan: period.Plan, startMillis: period.StartTimeMs, usedNanoUsd: *period.UsedNanoUsd,
		setAsideNanoUsd: *period.SetAsideNanoUsd, availableNanoUsd: *answer.AvailableNanoUsd, updateMillis: answer.UpdateTimeMs,
	}
	if storage := answer.Storage; storage != nil {
		if storage.IncludedByteCount == nil || storage.HeldByteCount == nil || storage.MonthNanoUsd == nil {
			return nil, errSidecarComputeAnswer
		}
		amounts.storageIncludedByteCount, amounts.storageUsedByteCount = *storage.IncludedByteCount, *storage.HeldByteCount
		amounts.storageMonthNanoUsd = *storage.MonthNanoUsd
	}
	return amounts, nil
}

// The first of the 30 UTC days that end today, which the service counts without a
// plan.
func sidecarComputeRecentStart(now time.Time) time.Time {
	return now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -29)
}

// Whether the person has an account with no sign-in to it.
func sidecarComputeIsGuest(api *Api) bool {
	claims, ok := unverifiedCredentialClaims(api.computePersonJwt())
	if !ok {
		return false
	}
	for _, name := range []string{"guest_mode", "lag_guest"} {
		if guest, _ := claims[name].(bool); guest {
			return true
		}
	}
	return false
}

// Why there is no answer. A service of before the bar refuses the question, and
// one with no compute yet says so; neither is a failure to show.
func sidecarComputeBarReadError(err error) error {
	var refusal *ComputeApiError
	if errors.As(err, &refusal) {
		switch {
		case refusal.Code == sidecarComputeCodeMayNotSee, refusal.Code == "credential_refused":
			return errSidecarComputeBarNotAllowed
		case refusal.Code == "not_built", refusal.Code == "unavailable", refusal.StatusCode == http.StatusBadRequest,
			refusal.StatusCode == http.StatusNotFound:
			return errSidecarComputeBarNone
		}
	}
	var status *connect.HttpStatusError
	if errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
		return errSidecarComputeBarNone
	}
	return sidecarComputeApiReadError(err)
}

// See sidecarComputeBarSource.
func (self *sidecarComputeBarApiSource) listen(polled func(), moved func(version int64)) Sub {
	return self.api.balanceNews.listen(polled, moved)
}
