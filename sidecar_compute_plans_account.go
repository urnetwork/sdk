//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_account.go -- what a payment depends on beside the plans themselves: whether the network is a guest's,
// who has to add a sign-in before they pay, and where UR Pro renews, which a compute plan includes and nobody should pay twice.
// The controller reads both itself, once a sheet or a payment needs them, from the answers that the app's own account page
// draws (subscription_state_pro_ending.go). A read that failed says nothing of either, and what was known stays.

import (
	"context"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// Until it is read again by itself. A press on "Try again", a payment and a guest's sign-in read it at once.
const sidecarComputePlansAccountRest = 5 * time.Minute

const sidecarComputePlansAccountTimeout = 20 * time.Second

type sidecarComputePlansAccount struct {
	// a SidecarComputeGuest* value
	guest string
	// the store of the subscription in force, "" for none
	proStore string
	// every store that renews UR Pro, and whether that was read
	renewals     []sidecarComputeProRenewal
	renewalsRead bool
}

// A source that can say it. The app tells the controller where its source can't (SetGuest, SetProStore, SetProRenewal).
type sidecarComputePlansAccountSource interface {
	// nil for one that has no sign-in to ask with
	readAccount(ctx context.Context) (*sidecarComputePlansAccount, error)
}

// The goroutine's own.
type sidecarComputePlansAccountRead struct {
	asks   sidecarViewAsks
	readAt time.Time
}

// See sidecarComputePlansAccountSource. The renewals are read beside the balance: without them a guest still learns of the sign-in.
func (self *sidecarComputePlansApiSource) readAccount(ctx context.Context) (*sidecarComputePlansAccount, error) {
	ctx, cancel := context.WithTimeout(ctx, sidecarComputePlansAccountTimeout)
	defer cancel()
	api := self.api
	type balanceAnswer struct {
		balance *SubscriptionBalanceResult
		err     error
	}
	balances, details := make(chan balanceAnswer, 1), make(chan *SubscriptionDetailsResult, 1)
	claims, _ := unverifiedCredentialClaims(api.GetByJwt())
	api.SubscriptionBalance(connect.NewApiCallback(func(balance *SubscriptionBalanceResult, err error) {
		balances <- balanceAnswer{balance, err}
	}))
	api.SubscriptionDetails(connect.NewApiCallback(func(answer *SubscriptionDetailsResult, err error) {
		if err != nil {
			answer = nil
		}
		details <- answer
	}))
	var balance *SubscriptionBalanceResult
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case answer := <-balances:
		if answer.err != nil {
			return nil, answer.err
		}
		balance = answer.balance
	}
	var read *SubscriptionDetailsResult
	select {
	case <-ctx.Done():
	case read = <-details:
	}
	// the token's own word stays until it is signed anew (SubscriptionBalanceViewController.GetIsGuest)
	guestToken, _ := claims["guest_mode"].(bool)
	return sidecarComputePlansAccountOf(guestToken, balance, read, time.Now().UnixMilli()), nil
}

func sidecarComputePlansAccountOf(guestToken bool, balance *SubscriptionBalanceResult, details *SubscriptionDetailsResult, nowMillis int64) *sidecarComputePlansAccount {
	account := &sidecarComputePlansAccount{guest: SidecarComputeGuestNo, renewalsRead: details != nil}
	if guestToken || balance != nil && balance.Guest {
		account.guest = SidecarComputeGuestYes
	}
	if balance != nil && balance.CurrentSubscription != nil {
		account.proStore = proEndingStoreKey(balance.CurrentSubscription.Store)
	}
	for _, detail := range buyProWindows(details, nowMillis) {
		market := sidecarComputeProMarket(proEndingStoreKey(detail.Store))
		endMillis, ok := proEndingMillis(detail.EndTime)
		// a store that couldn't say whether it renews counts as one that does: nobody should learn it from a second bill
		if market == "" || !ok || !proEndingWindowRenews(detail) {
			continue
		}
		account.renewals = append(account.renewals, sidecarComputeProRenewal{market: market, renewMillis: endMillis})
	}
	return account
}

// See sidecarComputePlansAccountSource.
func (self *sidecarComputePlansCoreSource) readAccount(ctx context.Context) (*sidecarComputePlansAccount, error) {
	if self.added == nil {
		return nil, nil
	}
	return self.added.readAccount(ctx)
}

// Reads it, where asked or once what was read is a while old. False where the app has to say it.
func (self *SidecarComputePlansViewController) readAccount(asked bool) bool {
	source, ok := self.source.(sidecarComputePlansAccountSource)
	if !ok {
		return false
	}
	read := &self.account
	if !asked && (read.asks.asking() || time.Since(read.readAt) < sidecarComputePlansAccountRest) {
		return true
	}
	sidecarViewAsk(self.sidecarView, &read.asks, source.readAccount, func(account *sidecarComputePlansAccount, err error) {
		if err == nil && account != nil {
			read.readAt = time.Now()
			self.change(func(state *sidecarComputePlansState) {
				state.guest, state.proStore = account.guest, account.proStore
				if account.renewalsRead {
					state.proRenewals = slices.Clone(account.renewals)
				}
			})
		}
		if self.guestWaits {
			if self.current().guest != SidecarComputeGuestUnknown {
				self.passGuest(false)
			} else {
				self.guestWaits = false
				self.purchaseAsks.drop()
				// nothing had opened, and the next press asks again
				self.finishPurchase(self.current().purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorGuestUnknown)
			}
		}
		self.resume()
	})
	return true
}

// The person came back to the app: from the page where they pay, or from anywhere else. Reads again what an open sheet and a
// payment on its way need. An app calls it at each return, and a phone needn't, whose return starts the controller anew. The
// sheet of an enclave compares the clouds the person connected, which is for their own press alone (Refresh).
func (self *SidecarComputePlansViewController) Returned() {
	self.do(func() {
		state := self.current()
		if state.paygo.open {
			self.paygo.ask(true)
		}
		if state.purchase.waits() || state.sheet != SidecarComputeSheetNone && sidecarComputeRoleOf(state.sheet) == "" {
			self.refresh(true)
		}
	})
}
