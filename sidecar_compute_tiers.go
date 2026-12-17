//go:build !ios_extension && !js

// The plan sheet uses the same answers in process and through ur daemon.
package sdk

import (
	"encoding/json"
	"slices"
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
func (self *SidecarCompute) Tiers() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.remoteJson(remote, sidecarControlMethodComputeTiers, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
		}
		return sidecarComputeJson(client.Tiers(self.ctx()))
	})
}

// The Stripe checkout URL. Empty success means an in-place plan change.
// A store subscription is changed in its store.
func (self *SidecarCompute) Subscribe(tier string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		level, ok := sidecar.ParseComputeTier(tier)
		if !ok {
			return "", errSidecarComputeRequest
		}
		word, err := self.Tiers()
		if err != nil {
			return "", err
		}
		if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
			return "", &sidecarComputeRefusalError{code: refusal.Code}
		}
		plans := &sidecar.ComputeTiers{}
		if err := json.Unmarshal([]byte(word), plans); err != nil {
			return "", err
		}
		if !plans.MayBuy {
			return "", &sidecarComputeRefusalError{code: "may_not_buy"}
		}
		if !plans.SalesOpen {
			return "", &sidecarComputeRefusalError{code: "sales_closed"}
		}
		if plans.Period != nil && plans.Period.Market != "stripe" {
			return "", &sidecarComputeRefusalError{code: "manage_in_store"}
		}
		body, err := json.Marshal(&sidecar.ComputeCheckoutArgs{Tier: level})
		if err != nil {
			return "", err
		}
		return self.Checkout(string(body))
	})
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
		if !slices.Contains(sidecar.ComputeInvoiceAssets(), asset) {
			return "", errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.remoteJson(remote, sidecarControlMethodComputeInvoice, &sidecarControlComputeInvoice{
				Network: sidecarSupportNetwork(remote), Asset: asset, Usd: usd,
			}, false)
		}
		return sidecarComputeJson(client.Invoice(self.ctx(), usd, asset))
	})
}

// State and usage only. Setup remains on the signed-in website.
func (self *SidecarCompute) Paygo() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.remoteJson(remote, sidecarControlMethodComputePaygo, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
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

// The action JSON includes the refusal reason, onboarding and this
// device's purchase and link capabilities. A bare kind denotes a balance
// refusal, without assuming the device may buy credits or open a link.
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
		word, err := self.Tiers()
		if err != nil || sidecarComputeRemoteRefusal(word) != nil {
			return word, err
		}
		tiers := &sidecar.ComputeTiers{}
		if err := json.Unmarshal([]byte(word), tiers); err != nil {
			return "", err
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
