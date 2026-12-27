//go:build !ios_extension && !sidecar_http && !js

// Package computecompat implements the read-only legacy compute C ABI
// (QD-1982). No compatibility call receives a purchase or mutation method.
package computecompat

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// The two current member reads available to the old native bindings.
type Reader interface {
	Tiers() (string, error)
	Balance() (string, error)
}

var errUnavailable = errors.New("compute: current member billing status unavailable")
var errChange = errors.New("compute: use the current plan controls, or manage pay as you go on the web")

// The native layer reads only the fields below. As with cgo itself,
// only the root SDK role has access to the core's Go types.
type memberTiers struct {
	NetworkPlan string           `json:"network_plan"`
	SalesOpen   bool             `json:"sales_open"`
	CreditOpen  bool             `json:"credit_open"`
	MayBuy      bool             `json:"may_buy"`
	PriceList   json.RawMessage  `json:"price_list"`
	Period      *json.RawMessage `json:"period"`
	Paygo       *struct {
		State string `json:"state"`
	} `json:"paygo"`
	Plans []*struct {
		Plan              string `json:"plan"`
		Tier              string `json:"tier"`
		AppStoreProductId string `json:"app_store_product_id"`
		PlayProductId     string `json:"play_product_id"`
		ComputeCredits    int64  `json:"compute_credits"`
		MonthNanoUsd      int64  `json:"month_nano_usd"`
	} `json:"plans"`
}

// The original native JSON contract. Market and Tier are the numeric
// identifiers in the ABI, independent of the presented names.
type pack struct {
	Market       int16  `json:"market"`
	Monthly      bool   `json:"monthly"`
	Credits      int64  `json:"credits"`
	ProductId    string `json:"product_id,omitempty"`
	Tier         int16  `json:"tier,omitempty"`
	PriceNanoUsd int64  `json:"price_nano_usd,omitempty"`
	IncludesPro  bool   `json:"includes_pro,omitempty"`
}

// The original ABI's market numbers.
const (
	stripe     int16 = 1
	appStore   int16 = 2
	googlePlay int16 = 3
)

// The original ABI's tier numbers, distinct from Pro on the network.
func tierNumber(word string) int16 {
	switch word {
	case "mini":
		return 1
	case "pro":
		return 2
	case "ultra":
		return 3
	}
	return 0
}

// Reject public or partial responses, including a daemon's refusal.
func current(read Reader) (*memberTiers, error) {
	text, err := read.Tiers()
	if err != nil {
		return nil, err
	}
	answer := &memberTiers{}
	if json.Unmarshal([]byte(text), answer) != nil || answer.Paygo == nil || answer.NetworkPlan == "" || answer.Paygo.State == "" {
		return nil, errUnavailable
	}
	order := []string{"community", "network_pro", "mini", "pro", "ultra", "team"}
	if len(answer.Plans) != len(order) {
		return nil, errUnavailable
	}
	for i, name := range order {
		if answer.Plans[i] == nil || answer.Plans[i].Plan != name {
			return nil, errUnavailable
		}
	}
	return answer, nil
}

// What older native clients use for their product list and purchase gate.
type packList struct {
	Market    string  `json:"market"`
	MayBuy    bool    `json:"may_buy"`
	SalesOpen bool    `json:"sales_open"`
	Packs     []*pack `json:"packs"`
}

// Use the old app's familiar one-time amounts only where the current
// card price list admits them. Neither store gets any one-time products.
func (self *packList) cardAmounts(prices json.RawMessage) error {
	var amounts struct {
		Credits struct {
			Step int64 `json:"step_nano_usd"`
			Min  int64 `json:"card_min_nano_usd"`
			Max  int64 `json:"card_max_nano_usd"`
		} `json:"credits"`
	}
	if json.Unmarshal(prices, &amounts) != nil {
		return errUnavailable
	}
	bounds := amounts.Credits
	if bounds.Step <= 0 || bounds.Min <= 0 || bounds.Max < bounds.Min {
		return errUnavailable
	}
	// These are the choices shipped in the old native menu. Never
	// admit a historical choice unless the current offer covers it.
	for _, credits := range []int64{10, 25, 50, 100, 250, 500} {
		price := credits * 1_000_000_000
		if bounds.Min <= price && price <= bounds.Max && price%bounds.Step == 0 {
			self.Packs = append(self.Packs, &pack{Market: stripe, Credits: credits})
		}
	}
	return nil
}

// Packs translates the authorized member's Tiers answer to the old
// native wire shape. New controls use Tiers directly.
func Packs(read Reader, market string) (string, error) {
	var parsed int16
	switch market {
	case "stripe":
		parsed = stripe
	case "app_store":
		parsed = appStore
	case "google_play":
		parsed = googlePlay
	default:
		return "", errUnavailable
	}
	tiers, err := current(read)
	if err != nil {
		return "", err
	}
	list := &packList{Market: market, MayBuy: tiers.MayBuy, SalesOpen: tiers.SalesOpen || tiers.CreditOpen, Packs: []*pack{}}
	if tiers.MayBuy && tiers.CreditOpen && parsed == stripe {
		if err := list.cardAmounts(tiers.PriceList); err != nil {
			return "", err
		}
	}
	if tiers.MayBuy && tiers.SalesOpen {
		for _, plan := range tiers.Plans {
			tier := tierNumber(plan.Plan)
			if tier == 0 {
				continue
			}
			id := "compute." + plan.Plan + ".monthly"
			if plan.Tier != plan.Plan || plan.MonthNanoUsd <= 0 || plan.ComputeCredits <= 0 ||
				parsed == appStore && plan.AppStoreProductId != id ||
				parsed == googlePlay && plan.PlayProductId != id {
				return "", errUnavailable
			}
			list.Packs = append(list.Packs, &pack{Market: parsed, Monthly: true, Credits: plan.ComputeCredits,
				ProductId: id, Tier: tier, PriceNanoUsd: plan.MonthNanoUsd, IncludesPro: true})
		}
	}
	body, err := json.Marshal(list)
	return string(body), err
}

// Only the two exact keys, in either order, and explicit false.
// Duplicate and unknown fields must never turn a change into a read.
func offMode(text string) string {
	decoder := json.NewDecoder(strings.NewReader(text))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return ""
	}
	var mode string
	var off bool
	for i := 0; i < 2; i++ {
		key, err := decoder.Token()
		if err != nil {
			return ""
		}
		value, err := decoder.Token()
		if err != nil {
			return ""
		}
		switch key {
		case "mode":
			if value != "monthly" && value != "threshold" {
				return ""
			}
			mode = value.(string)
		case "on":
			if value != false {
				return ""
			}
			off = true
		default:
			return ""
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') || !off {
		return ""
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ""
	}
	return mode
}

// AlreadyOff acknowledges only an idempotent off request. Verify the
// retired mode and its replacement on fresh member reads. Never send
// a renewal, subscription or pay-as-you-go change.
func AlreadyOff(read Reader, text string) error {
	mode := offMode(text)
	if mode == "" {
		return errChange
	}
	tiers, err := current(read)
	if err != nil {
		return err
	}
	if !tiers.MayBuy || mode == "monthly" && tiers.Period != nil || mode == "threshold" && tiers.Paygo.State != "off" {
		return errChange
	}
	reply, err := read.Balance()
	if err != nil {
		return err
	}
	var account struct {
		MayBuy    bool `json:"may_buy"`
		AutoRenew map[string]struct {
			On *bool `json:"on"`
		} `json:"auto_renew"`
	}
	if json.Unmarshal([]byte(reply), &account) != nil || !account.MayBuy || account.AutoRenew[mode].On == nil {
		return errUnavailable
	}
	if *account.AutoRenew[mode].On {
		return errChange
	}
	return nil
}
