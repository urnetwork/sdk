//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_source_api.go -- the plan sheets for an account that is
// signed in and has no sidecar here, as on ur.io and in an app where none is set
// up: the network's plans, balance, checkouts and requests over the app's own
// Api, with the person's own sign-in. The service checks who asks at each call.
// What only a device can do, such as to start an enclave, is unavailable.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	// what an invoice of the account's payment routes is for
	sidecarComputeInvoiceItem = "compute_credits"
	// credits are sold in steps of this many dollars, and an invoice counts steps
	sidecarComputeInvoiceStepCredits = int64(5)
	// the one host a checkout page is on, and the longest address one may have
	sidecarComputeCheckoutHost            = "checkout.stripe.com"
	sidecarComputeCheckoutUrlMaxByteCount = 2 * 1024
)

// The account that was signed in when a page opened. Safe for concurrent use.
type sidecarComputeApiMember struct {
	ctx    context.Context
	api    *Api
	person sidecarComputeApiPerson

	stateLock sync.Mutex
	left      bool
}

// Whom the credential names, unverified: only to see that it is the same one.
type sidecarComputeApiPerson struct {
	networkId string
	userId    string
	memberId  string
}

func sidecarComputeApiPersonOf(api *Api) sidecarComputeApiPerson {
	claims, ok := unverifiedCredentialClaims(api.computePersonJwt())
	if !ok {
		return sidecarComputeApiPerson{}
	}
	idOf := func(name string) string {
		text, _ := claims[name].(string)
		return text
	}
	person := sidecarComputeApiPerson{networkId: idOf("network_id"), userId: idOf("user_id"), memberId: idOf("member_id")}
	if person.memberId == "" {
		// one is named by the user alone, and the account's sign-in that comes beside a
		// device's token may say it either way
		person.memberId = person.userId
	}
	return person
}

func newSidecarComputeApiMember(ctx context.Context, api *Api) *sidecarComputeApiMember {
	self := &sidecarComputeApiMember{ctx: ctx, api: api, left: api == nil}
	if api != nil {
		self.person = sidecarComputeApiPersonOf(api)
		self.left = self.person.networkId == ""
	}
	return self
}

// Whether the account is signed in here still. Once it is not, it never is again.
func (self *sidecarComputeApiMember) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.left {
		self.left = self.ctx.Err() != nil || self.api.ctx.Err() != nil || sidecarComputeApiPersonOf(self.api) != self.person
	}
	return !self.left
}

type sidecarComputePlansApiSource struct {
	*sidecarComputeApiMember
	sidecarComputeNoDevice
}

// Opens the plan sheets over this Api alone: the account's own sign-in is all
// they need where no Sidecar is set up. It ends with the Api.
func (self *Api) OpenSidecarComputePlansViewController() *SidecarComputePlansViewController {
	return newSidecarComputePlansViewController(self.ctx, newSidecarComputePlansApiSource(self.ctx, self), newSidecarKeptPurchases(self), defaultSidecarComputePlansSettings())
}

func newSidecarComputePlansApiSource(ctx context.Context, api *Api) *sidecarComputePlansApiSource {
	return &sidecarComputePlansApiSource{sidecarComputeApiMember: newSidecarComputeApiMember(ctx, api)}
}

// What a read's error tells the page.
func sidecarComputeApiReadError(err error) error {
	var refusal *ComputeApiError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal) && refusal.Code == "not_built":
		return errSidecarComputeNoDevice
	case errors.As(err, &refusal):
		return &sidecarReadError{id: sidecarComputeErrorIdOf(refusal.Code)}
	case errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded):
		return &sidecarReadError{offline: true}
	}
	return err
}

// What the error of an act tells. sent is whether the request may have left:
// one that did not, or that was refused, changed nothing.
func sidecarComputeApiActError(err error, sent bool) error {
	var refusal *ComputeApiError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal):
		return &sidecarComputeActError{
			id: sidecarComputeErrorIdOf(refusal.Code), refused: true, maxNanoUsd: refusal.MaxNanoUsd, retryMillis: refusal.RetryAfterMs,
		}
	}
	id, _ := sidecarComputeActErrorOf(sidecarComputeApiReadError(err))
	return &sidecarComputeActError{id: id, refused: !sent}
}

func (self *sidecarComputePlansApiSource) get(ctx context.Context, path string, answer any) error {
	if !self.current() {
		return &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	result, err := self.api.computeApiGetAs(ctx, self.api.apiUrl+path, self.api.computePersonJwt())
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(result.Json), answer)
}

func (self *sidecarComputePlansApiSource) post(ctx context.Context, path string, body any, answer any) error {
	return self.postAs(ctx, self.api.computePersonJwt(), path, body, answer)
}

func (self *sidecarComputePlansApiSource) postAs(ctx context.Context, byJwt string, path string, body any, answer any) error {
	if !self.current() {
		return &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	result, err := self.api.computeApiPostAs(ctx, self.api.apiUrl+path, &ComputeApiArgs{Json: string(encoded)}, byJwt)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(result.Json), answer)
}

func (self *sidecarComputeApiMember) holdsAccountSignIn() bool {
	return self.api != nil && self.api.computeAccountSignIn() != ""
}

// Whose credential buys from shown: the account's own sign-in. Without one a
// member's device may, where the service knows it by its token, and "" is nobody.
func (self *sidecarComputePlansApiSource) buyer(shown *sidecarComputeCatalog) string {
	if byJwt := self.api.computeAccountSignIn(); byJwt != "" || shown.buysSignedIn {
		return byJwt
	}
	return self.api.computePersonJwt()
}

// GET /compute/tiers for one who is signed in.
type sidecarComputeTiersAnswer struct {
	SalesOpen  *bool  `json:"sales_open"`
	CreditOpen bool   `json:"credit_open"`
	NotForSale string `json:"not_for_sale"`
	MayBuy     *bool  `json:"may_buy"`
	// no device's token buys for this network
	BuysSignedIn bool `json:"buys_signed_in"`
	Plans        []*struct {
		Plan              string `json:"plan"`
		Tier              string `json:"tier"`
		Name              string `json:"name"`
		MonthNanoUsd      int64  `json:"month_nano_usd"`
		ComputeCredits    int64  `json:"compute_credits"`
		StorageByteCount  int64  `json:"storage_byte_count"`
		AppStoreProductId string `json:"app_store_product_id"`
		PlayProductId     string `json:"play_product_id"`
	} `json:"plans"`
	PriceList   json.RawMessage `json:"price_list"`
	NetworkPlan string          `json:"network_plan"`
	Period      *struct {
		Tier    string `json:"tier"`
		State   string `json:"state"`
		Market  string `json:"market"`
		StartMs int64  `json:"start_ms"`
		EndMs   int64  `json:"end_ms"`
		// the plan that the renewal is for where it is another one, and from when
		NextTier    string `json:"next_tier"`
		NextStartMs int64  `json:"next_start_ms"`
	} `json:"period"`
	OtherPlan *struct {
		Tier    string `json:"tier"`
		Market  string `json:"market"`
		Renewal string `json:"renewal"`
		EndMs   int64  `json:"end_ms"`
	} `json:"other_plan"`
	Paygo *struct {
		State               string `json:"state"`
		BlockNanoUsd        int64  `json:"block_nano_usd"`
		CapNanoUsd          int64  `json:"cap_nano_usd"`
		PeriodBlocksNanoUsd int64  `json:"period_blocks_nano_usd"`
	} `json:"paygo"`
	Requests []*struct {
		MemberId    string `json:"member_id"`
		Action      string `json:"action"`
		Plan        string `json:"plan"`
		RequestedMs int64  `json:"requested_ms"`
	} `json:"requests"`
}

func (self *sidecarComputePlansApiSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	answer := &sidecarComputeTiersAnswer{}
	if err := self.get(ctx, "/compute/tiers", answer); err != nil {
		var refusal *ComputeApiError
		if errors.As(err, &refusal) && refusal.ownerSignIn && !self.holdsAccountSignIn() {
			// a computer without a Sidecar, whose token names nobody there
			return nil, &sidecarReadError{id: SidecarComputeErrorSignInAgain}
		}
		return nil, sidecarComputeApiReadError(err)
	}
	if answer.SalesOpen == nil || answer.MayBuy == nil || answer.NetworkPlan == "" || len(answer.Plans) == 0 {
		// the answer to one who is not signed in, or not one of ours
		return nil, errSidecarComputeAnswer
	}
	catalog := &sidecarComputeCatalog{
		networkId: self.person.networkId, networkPlan: answer.NetworkPlan, salesOpen: *answer.SalesOpen, creditOpen: answer.CreditOpen, notForSale: answer.NotForSale,
		mayBuy: *answer.MayBuy || answer.BuysSignedIn, buysSignedIn: answer.BuysSignedIn, accountFirst: answer.BuysSignedIn && !self.holdsAccountSignIn(),
	}
	if err := catalog.setPrices(answer.PriceList); err != nil {
		return nil, err
	}
	for _, plan := range answer.Plans {
		if plan != nil {
			catalog.plans = append(catalog.plans, sidecarComputePlan{
				plan: plan.Plan, tier: plan.Tier, name: plan.Name, monthNanoUsd: plan.MonthNanoUsd, computeCredits: plan.ComputeCredits,
				storageByteCount: max(0, plan.StorageByteCount), appleProductId: plan.AppStoreProductId, playProductId: plan.PlayProductId,
			})
		}
	}
	if period := answer.Period; period != nil {
		catalog.period = &sidecarComputePeriod{
			tier: period.Tier, state: period.State, market: period.Market, startMillis: period.StartMs, endMillis: period.EndMs,
			nextTier: period.NextTier, nextStartMillis: period.NextStartMs,
		}
	}
	if other := answer.OtherPlan; other != nil {
		catalog.other = &sidecarComputeOtherPlan{tier: other.Tier, market: other.Market, renewal: other.Renewal, endMillis: other.EndMs}
	}
	if paygo := answer.Paygo; paygo != nil {
		catalog.paygo = &sidecarComputePaygo{
			state: paygo.State, capNanoUsd: paygo.CapNanoUsd, blockNanoUsd: paygo.BlockNanoUsd, periodAddedNanoUsd: paygo.PeriodBlocksNanoUsd,
		}
	}
	for _, request := range answer.Requests {
		if request != nil {
			catalog.requests = append(catalog.requests, sidecarComputeRequest{
				memberId: request.MemberId, action: request.Action, plan: request.Plan, requestedMillis: request.RequestedMs,
			})
		}
	}
	return catalog, nil
}

// GET /compute/balance, and the months set aside.
type sidecarComputeBalanceAnswer struct {
	AvailableNanoUsd    *int64   `json:"available_nano_usd"`
	HeldNanoUsd         int64    `json:"held_nano_usd"`
	BalanceNanoUsd      *int64   `json:"balance_nano_usd"`
	PromoNanoUsd        int64    `json:"promo_nano_usd"`
	State               string   `json:"state"`
	Version             int64    `json:"version"`
	MayBuy              bool     `json:"may_buy"`
	SalesOpen           bool     `json:"sales_open"`
	AtRiskEnclaveIds    []string `json:"at_risk_enclave_ids"`
	IndexerDaysLeft     *int64   `json:"indexer_days_left"`
	UpdateTimeMs        int64    `json:"update_time_ms"`
	CreditExpireTimeMs  int64    `json:"credit_expire_time_ms"`
	StorageDeleteTimeMs int64    `json:"storage_delete_time_ms"`
	StorageReserve      *struct {
		AmountNanoUsd int64 `json:"amount_nano_usd"`
		TargetNanoUsd int64 `json:"target_nano_usd"`
		HeldBytes     int64 `json:"held_bytes"`
		Funded        bool  `json:"funded"`
	} `json:"storage_reserve"`
}

type sidecarComputeReservesAnswer struct {
	Reserves []*struct {
		EnclaveId     string `json:"enclave_id"`
		PeriodEndMs   int64  `json:"period_end_ms"`
		AmountNanoUsd int64  `json:"amount_nano_usd"`
		LeftNanoUsd   int64  `json:"left_nano_usd"`
		Renew         bool   `json:"renew"`
		Open          bool   `json:"open"`
	} `json:"reserves"`
}

func (self *sidecarComputePlansApiSource) readBalance(ctx context.Context) (*sidecarComputeBalanceAnswer, *sidecarComputeReservesAnswer, error) {
	balance, reserves := &sidecarComputeBalanceAnswer{}, &sidecarComputeReservesAnswer{}
	if err := self.get(ctx, "/compute/balance", balance); err != nil {
		return nil, nil, sidecarComputeApiReadError(err)
	}
	if balance.AvailableNanoUsd == nil || balance.BalanceNanoUsd == nil {
		// an answer with no amount is not a balance of nothing
		return nil, nil, errSidecarComputeAnswer
	}
	self.api.tellComputeVersion(balance.Version)
	var refusal *ComputeApiError
	if err := self.get(ctx, "/compute/reserve", reserves); err != nil && !errors.As(err, &refusal) {
		return nil, nil, sidecarComputeApiReadError(err)
	}
	return balance, reserves, nil
}

func (self *sidecarComputePlansApiSource) balance(ctx context.Context) (*sidecarComputeAmounts, error) {
	balance, reserves, err := self.readBalance(ctx)
	if err != nil {
		return nil, err
	}
	amounts := &sidecarComputeAmounts{
		availableNanoUsd: *balance.AvailableNanoUsd, balanceNanoUsd: *balance.BalanceNanoUsd, creditExpireMillis: balance.CreditExpireTimeMs,
	}
	for _, reserve := range reserves.Reserves {
		if reserve != nil && reserve.Open {
			amounts.reserves = append(amounts.reserves, sidecarComputeReserve{
				enclaveId: reserve.EnclaveId, endMillis: reserve.PeriodEndMs, leftNanoUsd: reserve.LeftNanoUsd, open: true,
			})
		}
	}
	return amounts, nil
}

func (self *sidecarComputePlansApiSource) prompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	return catalog.actionPrompt(build, action, asked)
}

// POST /compute/checkout: a page to pay on, or a plan changed in place.
type sidecarComputeCheckoutAnswer struct {
	Url          string `json:"url"`
	ExpireTimeMs int64  `json:"expire_time_ms"`
	Changed      bool   `json:"changed"`
}

// The page, nil for an answer that opens none and changed nothing.
func (self *sidecarComputeCheckoutAnswer) page(plan bool) *sidecarComputePage {
	if self.Changed && plan && self.Url == "" {
		return &sidecarComputePage{}
	}
	parsed, err := url.Parse(self.Url)
	if err != nil || self.Url == "" || sidecarComputeCheckoutUrlMaxByteCount < len(self.Url) || parsed.Scheme != "https" ||
		parsed.User != nil || parsed.Host != sidecarComputeCheckoutHost || self.ExpireTimeMs <= 0 {
		return nil
	}
	return &sidecarComputePage{url: self.Url, expiresMillis: self.ExpireTimeMs}
}

func (self *sidecarComputePlansApiSource) checkout(ctx context.Context, shown *sidecarComputeCatalog, body map[string]int64, plan bool) (*sidecarComputePage, error) {
	byJwt := self.buyer(shown)
	if byJwt == "" {
		return nil, errSidecarComputeAccountSignIn
	}
	answer := &sidecarComputeCheckoutAnswer{}
	if err := self.postAs(ctx, byJwt, "/compute/checkout", body, answer); err != nil {
		return nil, sidecarComputeApiActError(err, true)
	}
	page := answer.page(plan)
	if page == nil {
		return nil, sidecarComputeApiActError(errSidecarComputeAnswer, true)
	}
	return page, nil
}

func (self *sidecarComputePlansApiSource) subscribe(ctx context.Context, shown *sidecarComputeCatalog, plan string) (*sidecarComputePage, error) {
	// what is true now, against what the person saw
	now, err := self.tiers(ctx)
	if err != nil {
		return nil, sidecarComputeApiActError(err, false)
	}
	if !now.mayBuy {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorMayNotBuy, refused: true}
	}
	tier := slices.Index(sidecarComputeTiers, plan) + 1
	if tier == 0 || !now.matchesReview(shown, plan) {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	return self.checkout(ctx, now, map[string]int64{"tier": int64(tier)}, true)
}

func (self *sidecarComputePlansApiSource) buyCredits(ctx context.Context, shown *sidecarComputeCatalog, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
	if credits <= 0 || credits%sidecarComputeInvoiceStepCredits != 0 {
		return nil, nil, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	if method == sidecarComputeMethodCard {
		page, err := self.checkout(ctx, shown, map[string]int64{"credits": credits}, false)
		return page, nil, err
	}
	invoice, err := self.invoice(ctx, shown, credits/sidecarComputeInvoiceStepCredits, method)
	return nil, invoice, err
}

// POST /pay/crypto/intent. The answer's private status token is not read.
type sidecarComputeInvoiceBody struct {
	IntentId       string  `json:"intent_id"`
	Asset          string  `json:"asset"`
	Plan           string  `json:"plan"`
	ItemId         string  `json:"item_id"`
	Quantity       int64   `json:"quantity"`
	Delivery       string  `json:"delivery"`
	PriceUsd       float64 `json:"price_usd"`
	Network        string  `json:"network"`
	NetworkWarning string  `json:"network_warning"`
	Address        string  `json:"address"`
	Amount         string  `json:"amount"`
	Memo           string  `json:"memo"`
	Uri            string  `json:"uri"`
	ExpiresAt      string  `json:"expires_at"`
	Status         *struct {
		Status         string `json:"status"`
		ReceivedAtomic string `json:"received_atomic"`
	} `json:"status"`
	Error *struct {
		Code string `json:"code"`
		// past a limit, the most steps that work now
		MaxQuantity int64 `json:"max_quantity"`
	} `json:"error"`
}

func (self *sidecarComputePlansApiSource) invoice(ctx context.Context, shown *sidecarComputeCatalog, quantity int64, asset string) (*sidecarComputeInvoiceAnswer, error) {
	if !self.current() {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	byJwt := self.buyer(shown)
	if byJwt == "" {
		return nil, errSidecarComputeAccountSignIn
	}
	request, err := json.Marshal(map[string]any{"asset": asset, "item_id": sidecarComputeInvoiceItem, "quantity": quantity})
	if err != nil {
		return nil, err
	}
	post := connect.NewIdempotentOperation(self.api.idempotentOperationSettings).HttpPostRaw(self.api.getHttpPostRaw())
	result, err := computeApiResultOf(post(ctx, self.api.apiUrl+"/pay/crypto/intent", request, byJwt))
	if err != nil {
		return nil, sidecarComputeApiActError(err, true)
	}
	answer := &sidecarComputeInvoiceBody{}
	if err := json.Unmarshal([]byte(result.Json), answer); err != nil {
		return nil, sidecarComputeApiActError(err, true)
	}
	if refusal := answer.Error; refusal != nil {
		return nil, &sidecarComputeActError{
			id: sidecarComputeErrorIdOf(refusal.Code), refused: true,
			maxNanoUsd: sidecarComputeCreditsNanoUsd(min(max(refusal.MaxQuantity, 0), sidecarComputeCreditStepMaxCount) * sidecarComputeInvoiceStepCredits),
		}
	}
	expireTime, err := time.Parse(time.RFC3339, answer.ExpiresAt)
	if err != nil || answer.Asset != asset || answer.ItemId != sidecarComputeInvoiceItem || answer.Plan != "" || answer.Quantity != quantity ||
		answer.Delivery != CryptoPaymentDeliveryAccount || answer.PriceUsd != float64(quantity*sidecarComputeInvoiceStepCredits) ||
		!time.Now().Before(expireTime) || (asset == CryptoAssetUsdcSolana) != (strings.TrimSpace(answer.Memo) != "") ||
		// an open invoice is given again, and one that was paid never asks for
		// a second payment
		answer.Status == nil || answer.Status.Status != CryptoPaymentStatusPending || answer.Status.ReceivedAtomic != "0" {
		return nil, sidecarComputeApiActError(errSidecarComputeAnswer, true)
	}
	return &sidecarComputeInvoiceAnswer{
		intentId: answer.IntentId, asset: answer.Asset, quantity: answer.Quantity, network: answer.Network,
		networkWarning: answer.NetworkWarning, amount: answer.Amount, address: answer.Address, memo: answer.Memo, uri: answer.Uri,
		expiresMillis: expireTime.UnixMilli(),
	}, nil
}

func (self *sidecarComputePlansApiSource) request(ctx context.Context, action string) error {
	if !slices.Contains(sidecarComputeActions, action) {
		return &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	return sidecarComputeApiActError(self.post(ctx, "/compute/request", map[string]string{"action": action}, &struct{}{}), true)
}

// Nothing here opens a sheet that no one asked for, so there is nothing to put
// off.
func (self *sidecarComputePlansApiSource) managePage(ctx context.Context) (string, error) {
	if !self.current() {
		return "", &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	return sidecarComputeStripePage(ctx, self.api)
}

// Stripe's page of the network's subscriptions, made when it is asked for: its
// link soon expires.
func sidecarComputeStripePage(ctx context.Context, api *Api) (string, error) {
	if api == nil {
		return "", errSidecarComputeNoDevice
	}
	result, err := connect.HttpPostWithRawFunction(
		ctx, api.getHttpPostRaw(), api.apiUrl+"/stripe/customer-portal", &StripeCreateCustomerPortalArgs{}, api.GetByJwt(),
		&StripeCreateCustomerPortalResult{}, connect.NewNoopApiCallback[*StripeCreateCustomerPortalResult](),
	)
	switch {
	case err != nil:
		return "", err
	case result != nil && result.Error != nil && result.Error.Code == SidecarComputeErrorNoCustomer:
		return "", &sidecarComputeActError{id: SidecarComputeErrorNoCustomer, refused: true}
	case result == nil || result.Error != nil:
		return "", errors.New("no page of the subscriptions")
	}
	return result.Url, nil
}

func (self *sidecarComputePlansApiSource) notNow(ctx context.Context, action string) error {
	return nil
}

func (self *sidecarComputePlansApiSource) storage(byteCount int64) *sidecarComputeStorageCost {
	return nil
}

func (self *sidecarComputePlansApiSource) report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	return "", "", errSidecarComputeNoDevice
}

// The page asks again when the person comes back to it.
func (self *sidecarComputePlansApiSource) listen(changed func(), needed func(action string), kept func(byteCount int64)) Sub {
	return newSub(func() {})
}

// An answer that is not one of the service's.
var errSidecarComputeAnswer = errors.New("the compute answer lacks what it must have")

// What needs a device: a page without one says that it is unavailable.
var errSidecarComputeNoDevice = &sidecarReadError{state: SidecarReadUnavailable}

type sidecarComputeNoDevice struct{}

func (self sidecarComputeNoDevice) enclaves(ctx context.Context) ([]sidecarComputeEnclave, error) {
	return nil, errSidecarComputeNoDevice
}

func (self sidecarComputeNoDevice) indexerShape(ctx context.Context) (string, error) {
	return "", errSidecarComputeNoDevice
}

func (self sidecarComputeNoDevice) machines(ctx context.Context) ([]sidecarComputeMachine, error) {
	return nil, errSidecarComputeNoDevice
}

func (self sidecarComputeNoDevice) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	return nil
}

func (self sidecarComputeNoDevice) cloudsWait() bool {
	return false
}

func (self sidecarComputeNoDevice) launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error) {
	return nil, errSidecarComputeNoDevice
}

func (self sidecarComputeNoDevice) launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error {
	return errSidecarComputeNoDevice
}

// Nothing is started here, so nothing waits for the page.
func (self sidecarComputeNoDevice) askModelTiers(ctx context.Context) error {
	return nil
}

func (self sidecarComputeNoDevice) waitModelTiers(ctx context.Context) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}
