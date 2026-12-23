//go:build !sidecar_page

package sdk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
)

// A purchase attempt's events: purchase.started, then exactly one of
// purchase.completed, purchase.cancelled and purchase.failed, all four
// carrying the attempt's purchase_id, so a start is matched to its outcome
// without guessing from times and sessions. The app makes one PurchaseAttempt
// when the user commits to a purchase (the button that opens the store's
// sheet, a card form or a crypto invoice), sends Start's event, and sends the
// event of whichever end comes first: Complete, Cancel or Fail. A second end
// builds nothing, and an end before the start builds nothing, so no platform
// can send two outcomes for one start or an outcome without its start. Every
// way out of the purchase flow that knows no outcome (the sheet went away,
// the view model was cleared, a newer attempt replaced this one) calls
// Abandon, which ends an open attempt as failed with the error class
// PurchaseErrorClassAbandoned and does nothing otherwise, so every start gets
// its outcome.
//
// Completed and failed carry store_ref: the store's own id of the record,
// chosen so it joins the server's ledgers. The app passes the id it holds;
// what is sent is decided here (purchaseStoreRef):
//
//   - apple: the StoreKit transaction id (Transaction.id), which the server
//     keeps as subscription_renewal.transaction_id and
//     apple_subscription_transaction.transaction_id;
//   - play: the purchase token, sent as its sha-256 (64 hex): the server keeps
//     the token as subscription_renewal.purchase_token and
//     play_purchase_binding.purchase_token, and the token itself never leaves
//     the device in an event;
//   - stripe: the subscription (sub_), checkout session (cs_) or invoice (in_)
//     id. A client secret (pi_..._secret_..., cs_..._secret_...) is cut to the
//     id before _secret, and an id with another prefix is left out;
//   - the coins: nothing. The link between a crypto payment and its account
//     is kept 30 days (the privacy policy), and an event is kept 400.
//
// Every prop is checked here against what the server accepts (server
// model/onboarding_event_schema.go), and a value it would refuse is left out:
// the server refuses a whole event for one bad prop, and an outcome lost that
// way is the gap this type closes. An attempt for a store outside the
// EventStore* set builds no event at all.
//
// The web's twin is js/src/utils/purchase_attempt.ts; both replay
// js/test/paywall_purchase_vectors.json. Safe for concurrent use.

// The error class of an attempt that ended with no outcome known (Abandon).
const PurchaseErrorClassAbandoned = "abandoned"

// The stores an attempt may name (the server's EventStores).
var purchaseEventStores = []string{
	EventStoreApple,
	EventStorePlay,
	EventStoreStripe,
	EventStoreSolana,
	EventStoreZcash,
	EventStoreMonero,
	EventStoreBittensor,
	EventStoreBitcoin,
	EventStoreEthereum,
}

// The server's bounds on a purchase prop (purchaseProps there).
const (
	purchasePriceMax    = 100000
	purchaseTokenMaxLen = 64
	// a Stripe id is at most 255 characters
	purchaseStripeIdMaxLen = 255
	// a StoreKit transaction id is an unsigned 64-bit number
	purchaseAppleIdMaxLen = 20
)

// The Stripe id prefixes a store_ref may carry: a subscription, a checkout
// session and an invoice.
var purchaseStripeIdPrefixes = []string{"sub_", "cs_", "in_"}

// a Stripe invoice id's prefix (PurchaseReportStoreId)
const purchaseStripeInvoicePrefix = "in_"

// One purchase attempt and its events (see the file comment).
type PurchaseAttempt struct {
	purchaseId string
	store      string
	product    string
	plan       string

	stateLock sync.Mutex
	trial     bool
	// negative when not given
	price    float64
	currency string
	started  bool
	ended    bool
}

// An attempt to buy product on plan (PlanYearly or PlanMonthly) from store
// (one of the EventStore*), with a free trial or not, at price (negative when
// not known) in currency, with a new purchase id.
func NewPurchaseAttempt(store string, product string, plan string, trial bool, price float64, currency string) *PurchaseAttempt {
	return newPurchaseAttempt(newPurchaseId(rand.Uint64()), store, product, plan, trial, price, currency)
}

// "p_" and 16 lowercase hex digits: a correlation id, not a secret, so the
// top-level math/rand/v2 source (connect CODESTYLE "Randomness").
func newPurchaseId(random uint64) string {
	return fmt.Sprintf("p_%016x", random)
}

func newPurchaseAttempt(purchaseId string, store string, product string, plan string, trial bool, price float64, currency string) *PurchaseAttempt {
	store = strings.TrimSpace(store)
	if !slices.Contains(purchaseEventStores, store) {
		// the server refuses an event without a known store: build none
		store = ""
	}
	product = strings.TrimSpace(product)
	if !isClientEventToken(product, purchaseTokenMaxLen) {
		product = ""
	}
	plan = strings.TrimSpace(plan)
	if plan != PlanYearly && plan != PlanMonthly {
		plan = ""
	}
	return &PurchaseAttempt{
		purchaseId: purchaseId,
		store:      store,
		product:    product,
		plan:       plan,
		trial:      trial,
		price:      purchasePrice(price),
		currency:   purchaseCurrency(currency),
	}
}

// The price as the server accepts it, or -1 (left out).
func purchasePrice(price float64) float64 {
	if math.IsNaN(price) || math.IsInf(price, 0) || price < 0 || purchasePriceMax < price {
		return -1
	}
	return price
}

// The currency as an uppercase ISO 4217 code, or "" (left out).
func purchaseCurrency(currency string) string {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if len(currency) != 3 {
		return ""
	}
	for _, c := range currency {
		if c < 'A' || 'Z' < c {
			return ""
		}
	}
	return currency
}

// The error class as the server accepts it, a short token, or "" (left out).
func purchaseErrorClass(errorClass string) string {
	errorClass = strings.TrimSpace(errorClass)
	if !isClientEventToken(errorClass, purchaseTokenMaxLen) {
		return ""
	}
	return errorClass
}

// What a terminal event's store_ref says for the id the app holds, or ""
// (left out). See the file comment for each store.
func purchaseStoreRef(store string, storeId string) string {
	switch store {
	case EventStoreApple:
		storeId = strings.TrimSpace(storeId)
		if storeId == "" || purchaseAppleIdMaxLen < len(storeId) {
			return ""
		}
		for _, c := range storeId {
			if c < '0' || '9' < c {
				return ""
			}
		}
		return storeId
	case EventStorePlay:
		// the token exactly as Play gave it, as the server keeps it
		if strings.TrimSpace(storeId) == "" {
			return ""
		}
		sum := sha256.Sum256([]byte(storeId))
		return hex.EncodeToString(sum[:])
	case EventStoreStripe:
		storeId = strings.TrimSpace(storeId)
		// a client secret is its id, then _secret_ and the secret
		if i := strings.Index(storeId, "_secret"); 0 <= i {
			storeId = storeId[:i]
		}
		if purchaseStripeIdMaxLen < len(storeId) {
			return ""
		}
		prefixed := false
		for _, prefix := range purchaseStripeIdPrefixes {
			if strings.HasPrefix(storeId, prefix) && len(prefix) < len(storeId) {
				prefixed = true
				break
			}
		}
		if !prefixed {
			return ""
		}
		for _, c := range storeId {
			switch {
			case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '_':
			default:
				return ""
			}
		}
		return storeId
	default:
		// the coins: a payment is linked to its account for 30 days only
		return ""
	}
}

// The id every event of the attempt carries.
func (self *PurchaseAttempt) GetPurchaseId() string {
	return self.purchaseId
}

// What the store will actually charge, once it says so (a payment sheet's
// answer, the trial the account is eligible for): the events built after
// this carry it. A price outside the server's range and a currency that is
// not an ISO 4217 code are left out, as at construction.
func (self *PurchaseAttempt) SetTerms(trial bool, price float64, currency string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.trial = trial
	self.price = purchasePrice(price)
	self.currency = purchaseCurrency(currency)
}

// purchase.started, the first time; nil after that, and for an attempt with
// no store.
func (self *PurchaseAttempt) Start() *ClientEvent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.store == "" || self.started {
		return nil
	}
	self.started = true
	return self.eventWithLock(EventPurchaseStarted, "", "")
}

// purchase.completed: the store confirmed the purchase. storeId is the id the
// app holds for it (see the file comment). Nil when the attempt has not
// started or already ended.
func (self *PurchaseAttempt) Complete(storeId string) *ClientEvent {
	return self.end(EventPurchaseCompleted, "", storeId)
}

// purchase.cancelled: the user backed out. Nil when the attempt has not
// started or already ended.
func (self *PurchaseAttempt) Cancel() *ClientEvent {
	return self.end(EventPurchaseCancelled, "", "")
}

// purchase.failed: errorClass is a short token (card_declined, network,
// play_3, ...), never a message; a value that is not a token is left out.
// storeId names the store's record when the failure has one, else "". Nil
// when the attempt has not started or already ended.
func (self *PurchaseAttempt) Fail(errorClass string, storeId string) *ClientEvent {
	return self.end(EventPurchaseFailed, errorClass, storeId)
}

// purchase.failed with PurchaseErrorClassAbandoned when the attempt started
// and nothing ended it, else nil: for every way out of the purchase flow that
// knows no outcome, so it is safe to call on all of them.
func (self *PurchaseAttempt) Abandon() *ClientEvent {
	return self.end(EventPurchaseFailed, PurchaseErrorClassAbandoned, "")
}

// Whether the attempt started and nothing ended it.
func (self *PurchaseAttempt) IsOpen() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.started && !self.ended
}

func (self *PurchaseAttempt) end(name string, errorClass string, storeId string) *ClientEvent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.started || self.ended {
		return nil
	}
	self.ended = true
	return self.eventWithLock(name, errorClass, storeId)
}

func (self *PurchaseAttempt) eventWithLock(name string, errorClass string, storeId string) *ClientEvent {
	event := newPurchaseEvent(
		name,
		self.store,
		self.product,
		self.plan,
		self.trial,
		self.price,
		self.currency,
		purchaseErrorClass(errorClass),
	)
	event.setString("purchase_id", self.purchaseId)
	if name == EventPurchaseCompleted || name == EventPurchaseFailed {
		event.setString("store_ref", purchaseStoreRef(self.store, storeId))
	}
	return event
}
