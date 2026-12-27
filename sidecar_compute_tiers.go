//go:build !ios_extension && !js

// The plan sheet uses the same answers in process and through ur daemon.
package sdk

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The method names are held to the daemon's by the control wire test.
const (
	sidecarControlMethodComputeTiers   = "compute.tiers"
	sidecarControlMethodComputePaygo   = "compute.paygo"
	sidecarControlMethodComputeReserve = "compute.reserve"
	sidecarControlMethodComputeRequest = "compute.request"
	sidecarControlMethodComputeInvoice = "compute.invoice"
	sidecarControlMethodComputeNotNow  = "compute.not_now"
)

// The network is selected by the backend, never supplied by app JSON.
type sidecarControlComputeInvoice struct {
	Network string `json:"network,omitempty"`
	Usd     int64  `json:"usd"`
	Asset   string `json:"asset"`
}

// A reserve belongs to the selected enclave, even on a shared Team.
type sidecarControlComputeReserve struct {
	Network   string     `json:"network,omitempty"`
	EnclaveId sidecar.Id `json:"enclave_id"`
	On        bool       `json:"on"`
}

// An action identifier alone, without the work.
type sidecarControlComputeRequest struct {
	Network string `json:"network,omitempty"`
	Action  string `json:"action"`
}

// Six plans, the live catalog and the current network's subscription.
// Keep only the fields the app reviews before Subscribe. A failed read
// clears any previous offer. A background upsell cannot refresh it.
func (self *SidecarCompute) Tiers() (string, error) {
	return traceWithReturnError(func() (string, error) {
		word, plans, err := self.tiers(self.ctx())
		reviews := map[sidecar.ComputeTier]*sidecar.ComputeTierReview{}
		for _, level := range []sidecar.ComputeTier{sidecar.ComputeTierMini, sidecar.ComputeTierPro, sidecar.ComputeTierUltra} {
			if review := plans.Review(level); review != nil {
				reviews[level] = review
			}
		}
		self.stateLock.Lock()
		self.reviews = reviews
		self.stateLock.Unlock()
		return word, err
	})
}

// The plans as the person may buy them. Where api takes the owner's own
// sign-in for a purchase the device may not buy, and the sign-in may.
func (self *SidecarCompute) tiers(ctx context.Context) (string, *sidecar.ComputeTiers, error) {
	word, plans, err := self.deviceTiers(ctx)
	if err != nil || plans == nil || plans.MayBuy {
		return word, plans, err
	}
	mayBuy, err := self.signInMayBuy(ctx, plans)
	if err != nil {
		word, err := sidecarComputeJson(nil, err)
		return word, nil, err
	}
	if !mayBuy {
		return word, plans, nil
	}
	plans.MayBuy = true
	word, err = sidecarComputeJson(plans, nil)
	return word, plans, err
}

// Bind local prices to the enrolled network, never an id from the
// server response. Only the remote control daemon supplies its own id.
func (self *SidecarCompute) deviceTiers(ctx context.Context) (string, *sidecar.ComputeTiers, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", nil, err
	}
	if remote == nil {
		network := self.args.local.NetworkId()
		plans, err := client.Tiers(ctx)
		if err != nil {
			word, err := sidecarComputeJson(nil, err)
			return word, nil, err
		}
		return sidecarLocalComputeTiers(plans, network, self.args.local.NetworkId())
	}
	word, err := sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeTiers, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
	if err != nil || sidecarComputeRemoteRefusal(word) != nil {
		return word, nil, err
	}
	plans := &sidecar.ComputeTiers{}
	if err := json.Unmarshal([]byte(word), plans); err != nil {
		return "", nil, err
	}
	display, err := sidecarComputeJson(plans, nil)
	return display, plans, err
}

// The display and confirmation use the same local network. A logout or
// switch during the read invalidates the quote, including a store offer.
func sidecarLocalComputeTiers(plans *sidecar.ComputeTiers, before, after *sidecar.Id) (string, *sidecar.ComputeTiers, error) {
	if plans == nil || before == nil || after == nil || *before == (sidecar.Id{}) || *before != *after {
		return "", nil, errSidecarComputeRequest
	}
	plans.NetworkId = before
	word, err := sidecarComputeJson(plans, nil)
	if err != nil {
		return "", nil, err
	}
	return word, plans, nil
}

// The Stripe checkout URL. Empty success means an in-place plan change.
// Call on Continue after presenting Tiers and warning that an invoice
// may be charged immediately. Each review is used once. A change in
// network, period or price requires a new review before checkout.
// A store subscription is changed in its store.
func (self *SidecarCompute) Subscribe(tier string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		level, ok := sidecar.ParseComputeTier(tier)
		if !ok {
			return "", errSidecarComputeRequest
		}
		self.stateLock.Lock()
		reviewed := self.reviews[level]
		self.reviews = nil
		self.stateLock.Unlock()
		checkout, _, err := self.subscribe(self.ctx(), level, reviewed)
		if err != nil {
			return "", err
		}
		return checkout.Url, nil
	})
}

// Subscribe from the exact offer the person saw. sent is whether the
// checkout was asked for: before that nothing can have been charged.
func (self *SidecarCompute) subscribe(ctx context.Context, level sidecar.ComputeTier, reviewed *sidecar.ComputeTierReview) (checkout *sidecar.ComputeCheckout, sent bool, err error) {
	word, plans, err := self.tiers(ctx)
	if err != nil {
		return nil, false, err
	}
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
		return nil, false, &sidecarComputeRefusalError{code: refusal.Code}
	}
	if !plans.MayBuy {
		return nil, false, &sidecarComputeRefusalError{code: "may_not_buy"}
	}
	if !plans.SalesOpen {
		code := plans.NotForSale
		if code == "" {
			code = sidecar.ComputeRefusalPlansClosed
		}
		return nil, false, &sidecarComputeRefusalError{code: code}
	}
	current := plans.Review(level)
	if current == nil || reviewed == nil || *reviewed != *current {
		return nil, false, errSidecarComputeReviewMoved
	}
	checkout, err = self.checkout(ctx, &sidecar.ComputeCheckoutArgs{Tier: level}, plans)
	return checkout, true, err
}

// A card checkout or an invoice in a supported coin. This never sends a
// payment. Only a browser or the person's wallet completes one.
func (self *SidecarCompute) BuyCredits(usd int64, method string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if !sidecar.ComputeCreditsSold(sidecar.DefaultComputeClientSettings(), usd) {
			return "", errSidecarComputeRequest
		}
		if method == "card" || method == "stripe" {
			body, err := json.Marshal(&sidecar.ComputeCheckoutArgs{Credits: usd})
			if err != nil {
				return "", err
			}
			url, err := self.Checkout(string(body))
			return sidecarComputeJson(&sidecar.ComputeCheckout{Url: url}, err)
		}
		asset := strings.TrimPrefix(method, "crypto:")
		quantity, err := sidecar.ComputeInvoiceQuantity(sidecar.DefaultComputeClientSettings(), usd, asset)
		if err != nil {
			return "", errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		var raw json.RawMessage
		if remote != nil {
			if err := remote.call(self.ctx(), sidecarControlMethodComputeInvoice, &sidecarControlComputeInvoice{
				Network: sidecarSupportNetwork(remote), Asset: asset, Usd: usd,
			}, false, &raw); err != nil {
				return "", err
			}
		}
		var invoice *sidecar.ComputeInvoice
		if remote != nil {
			invoice, err = sidecar.ReadComputeInvoice(raw, asset, quantity)
		} else {
			invoice, err = client.Invoice(self.ctx(), usd, asset)
		}
		if refusal := sidecarComputeRefusalOf(err); refusal != nil {
			invoice, err = self.invoiceSignedIn(self.ctx(), refusal.Refusal, asset, quantity)
		}
		return sidecarComputeJson(invoice, err)
	})
}

// The invoice api refused the device, made with the person's own sign-in
// where api takes that.
func (self *SidecarCompute) invoiceSignedIn(ctx context.Context, refusal *sidecarComputeRefusal, asset string, quantity int64) (*sidecar.ComputeInvoice, error) {
	body, err := self.actSignedIn(ctx, refusal, "/compute/credits/crypto", map[string]any{"asset": asset, "quantity": quantity})
	if err != nil {
		return nil, err
	}
	return sidecar.ReadComputeInvoice(body, asset, quantity)
}

// State and usage only. Setup remains on the signed-in website.
func (self *SidecarCompute) Paygo() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			word, err := self.remoteJson(remote, sidecarControlMethodComputePaygo, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
			if err != nil {
				return "", err
			}
			if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
				return sidecarComputeJson(&sidecarComputeRefusalReply{Refusal: refusal}, nil)
			}
			var meter sidecar.ComputePaygo
			if json.Unmarshal([]byte(word), &meter) != nil || !meter.Valid() {
				return "", errSidecarComputeRequest
			}
			return sidecarComputeJson(&meter, nil)
		}
		return sidecarComputeJson(client.Paygo(self.ctx()))
	})
}

// Change the selected enclave's month after the person confirms in the app.
func (self *SidecarCompute) Reserve(enclave string, on bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecar.ParseId(enclave)
		if err != nil || id == (sidecar.Id{}) {
			return "", errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		finish := self.beginChange()
		changed := false
		defer func() { finish(changed) }()
		var answer string
		if remote != nil {
			answer, err = self.remoteJson(remote, sidecarControlMethodComputeReserve, &sidecarControlComputeReserve{
				Network: sidecarSupportNetwork(remote), EnclaveId: id, On: on,
			}, true)
			if err != nil {
				return "", err
			}
			if refusal := sidecarComputeRemoteRefusal(answer); refusal != nil {
				return sidecarComputeJson(&sidecarComputeRefusalReply{Refusal: refusal}, nil)
			}
			answer, err = sidecarComputeJson(sidecar.ReadComputeReserve([]byte(answer), id, on))
		} else {
			answer, err = sidecarComputeJson(client.Reserve(self.ctx(), id, on))
		}
		changed = err == nil && sidecarComputeRemoteRefusal(answer) == nil
		return answer, err
	})
}

// Ask the current Owners and Billing admins. No recipient or free text is accepted.
func (self *SidecarCompute) Request(action string) error {
	return traceWithError(func() error {
		if sidecar.ComputeSuggestedPlan(action, "") == "" {
			return errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return err
		}
		finish := self.beginChange()
		changed := false
		defer func() { finish(changed) }()
		if remote != nil {
			answer, err := self.remoteJson(remote, sidecarControlMethodComputeRequest, &sidecarControlComputeRequest{Network: sidecarSupportNetwork(remote), Action: action}, true)
			if err != nil {
				return err
			}
			if refusal := sidecarComputeRemoteRefusal(answer); refusal != nil {
				return &sidecarComputeRefusalError{code: refusal.Code}
			}
		} else if err := client.Request(self.ctx(), action); err != nil {
			return err
		}
		changed = true
		return nil
	})
}

// The action JSON includes the refusal reason, onboarding, and the build's
// distribution (ClientDistribution*) with the storefront its store reports,
// which decide whether it sells credits and links to web checkout. An app
// that names no distribution states the two itself, as can_buy_credits and
// can_link. A bare kind denotes a balance refusal, without assuming the
// device may buy credits or open a link.
func (self *SidecarCompute) Upsell(action string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		input := sidecar.ComputeAction{Action: action, Reason: "balance"}
		if strings.HasPrefix(strings.TrimSpace(action), "{") {
			input = sidecar.ComputeAction{}
			if err := sidecarComputeDecode(action, &input); err != nil {
				return "", err
			}
		}
		if input.Onboarding || input.Reason != "balance" || sidecar.ComputeSuggestedPlan(input.Action, "") == "" {
			return sidecarComputeJson(&sidecar.ComputeUpsell{}, nil)
		}
		word, tiers, err := self.tiers(self.ctx())
		if err != nil || sidecarComputeRemoteRefusal(word) != nil {
			return word, err
		}
		return sidecarComputeJson(tiers.Upsell(input), nil)
	})
}

// Silence this kind of compute prompt for a day on this device.
func (self *SidecarCompute) NotNow(action string) error {
	return traceWithError(func() error {
		if sidecar.ComputeSuggestedPlan(action, "") == "" {
			return errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			_, err = self.remoteJson(remote, sidecarControlMethodComputeNotNow, &sidecarControlComputeRequest{Network: sidecarSupportNetwork(remote), Action: action}, false)
			return err
		}
		client.NotNow(action)
		return nil
	})
}

// Turn a storage_estimate event's byte count into the two prices an
// app localizes. The empty result means no sheet is needed.
func (self *SidecarCompute) StorageEstimate(addedBytes int64) (string, error) {
	return traceWithReturnError(func() (string, error) {
		estimate := sidecar.DefaultComputeStoragePrice().Estimate(addedBytes)
		if estimate == nil {
			return "", nil
		}
		return sidecarComputeJson(estimate, nil)
	})
}
