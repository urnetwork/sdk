//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_billing_view_source.go -- what bills the Team's network, as the
// server lists it for a role with billing.

import (
	"context"

	"github.com/urnetwork/connect"
)

// See sidecarTeamBillingSource.
func (self *sidecarTeamCoreSource) bills(ctx context.Context) (*sidecarTeamBills, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	type answer struct {
		details *SubscriptionDetailsResult
		err     error
	}
	answers := make(chan answer, 1)
	self.api.SubscriptionDetails(connect.NewApiCallback(func(details *SubscriptionDetailsResult, err error) {
		answers <- answer{details: details, err: err}
	}))
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case read := <-answers:
		if read.err != nil {
			return nil, sidecarTeamJoinError(read.err, SidecarTeamErrorFailed)
		}
		if read.details == nil {
			return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
		}
		if err := self.bound(); err != nil {
			// another sign-in's answer
			return nil, err
		}
		return sidecarTeamBillsOf(read.details), nil
	}
}

func sidecarTeamBillsOf(details *SubscriptionDetailsResult) *sidecarTeamBills {
	bills := &sidecarTeamBills{hasPortal: details.HasStripeCustomer}
	if details.Subscriptions == nil {
		return bills
	}
	for _, detail := range details.Subscriptions.getAll() {
		if detail == nil {
			continue
		}
		renews := SidecarTeamBillUnknown
		switch {
		case detail.CancelAtPeriodEnd, detail.AutoRenewKnown && !detail.AutoRenew:
			renews = SidecarTeamBillEnds
		case detail.AutoRenewKnown:
			renews = SidecarTeamBillRenews
		}
		bills.bills = append(bills.bills, sidecarTeamBillOf(detail.Store, detail.Cadence, detail.EndTime, renews, detail.PastDue, detail.ManageUrl))
	}
	return bills
}
