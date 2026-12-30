//go:build !ios_extension && !js

package sdk

// The compute pages over the account's own session, as ur.io opens them: what is
// sent, what is read, and that nothing is bought on an answer that is not the one
// asked for. Every payment here is a test server's.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

const (
	// Team has no price here, and fields that this version does not know
	testComputeApiPlans = `"plans":[
		{"plan":"community","name":"Community","month_nano_usd":0},
		{"plan":"network_pro","name":"Pro","month_nano_usd":5000000000,"storage_byte_count":10000000000},
		{"plan":"mini","tier":"mini","name":"Compute Mini","month_nano_usd":%d,"compute_credits":5,"app_store_product_id":"compute.mini.monthly","play_product_id":"compute.mini.monthly"},
		{"plan":"pro","tier":"pro","name":"Compute Pro","month_nano_usd":29990000000,"compute_credits":15,"app_store_product_id":"compute.pro.monthly","play_product_id":"compute.pro.monthly"},
		{"plan":"ultra","tier":"ultra","name":"Compute Ultra","month_nano_usd":99990000000,"compute_credits":70,"app_store_product_id":"compute.ultra.monthly","play_product_id":"compute.ultra.monthly"},
		{"plan":"team","name":"Team","included_seats":3,"seat_month_nano_usd":5000000000,"storage_byte_count":10000000000}],
		"price_list":{"credits":{"step_nano_usd":5000000000,"card_min_nano_usd":5000000000,"card_max_nano_usd":500000000000,"crypto_min_nano_usd":5000000000,"crypto_max_nano_usd":100000000000}}`
	testComputeApiPaygo = `"paygo":{"state":"off","block_nano_usd":0,"cap_nano_usd":0,"period_blocks_nano_usd":0}`
	testComputeApiPage  = `{"url":"https://checkout.stripe.com/c/pay/test","expire_time_ms":4102444800000}`
)

func testComputeApiTiers(miniNanoUsd int64, more string) string {
	return "{" + fmt.Sprintf(testComputeApiPlans, miniNanoUsd) + `,"network_plan":"team","sales_open":true,"credit_open":true,"may_buy":true,` + testComputeApiPaygo + more + "}"
}

// A service that answers each route with a text, and keeps what was asked.
type testComputeApiService struct {
	stateLock sync.Mutex
	answers   map[string]string
	refusals  map[string]int
	requests  []string
	uris      []string
	byJwts    map[string]bool
	// whose credential each POST brought
	posters []string
}

func (self *testComputeApiService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := &strings.Builder{}
	buffer := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buffer)
		body.Write(buffer[:n])
		if err != nil {
			break
		}
	}
	route := r.Method + " " + r.URL.Path
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.requests = append(self.requests, strings.TrimSpace(route+" "+body.String()))
	self.uris = append(self.uris, r.URL.RequestURI())
	self.byJwts[r.Header.Get("Authorization")] = true
	if r.Method == http.MethodPost {
		self.posters = append(self.posters, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	answer, ok := self.answers[route]
	status := self.refusals[route]
	if !ok && status == 0 {
		status = http.StatusNotFound
	}
	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
	}
	fmt.Fprint(w, answer)
}

func (self *testComputeApiService) set(route string, status int, answer string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers[route], self.refusals[route] = answer, status
}

// What was sent with POST since the last call.
func (self *testComputeApiService) posted() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	posts := []string{}
	for _, request := range self.requests {
		if post, ok := strings.CutPrefix(request, "POST "); ok {
			posts = append(posts, post)
		}
	}
	self.requests = nil
	return posts
}

func testComputeApiJwt(t *testing.T, networkId string, userId string) string {
	return credentialTestJwt(t, gojwt.MapClaims{"network_id": networkId, "user_id": userId, "network_name": "test"})
}

func newTestComputeApi(t *testing.T) (*testComputeApiService, *Api) {
	service := &testComputeApiService{answers: map[string]string{}, refusals: map[string]int{}, byJwts: map[string]bool{}}
	service.set("GET /compute/tiers", 0, testComputeApiTiers(14_990_000_000, ""))
	_, api := newTestApi(t, service)
	api.SetByJwt(testComputeApiJwt(t, testComputeNetworkId, credentialTestUserId))
	return service, api
}

// The rule of which sheet opens is the core's, also where no core is linked.
func TestSidecarComputePromptWithoutTheCore(t *testing.T) {
	catalogs := []*sidecarComputeCatalog{}
	for _, tier := range []string{"", "mini", "pro", "ultra", "other"} {
		for _, state := range []string{"active", "retry", "ended"} {
			for _, mayBuy := range []bool{true, false} {
				for _, sales := range []sidecarComputeCatalog{
					{salesOpen: true, creditOpen: true}, {creditOpen: true}, {salesOpen: true}, {},
					{creditOpen: true, notForSale: SidecarComputeReasonOwnStorage},
				} {
					for _, paygo := range []*sidecarComputePaygo{
						nil,
						{state: "off", capNanoUsd: 100, blockNanoUsd: 10},
						{state: "on", capNanoUsd: 100, blockNanoUsd: 10, periodAddedNanoUsd: 90},
						{state: "on", capNanoUsd: 100, blockNanoUsd: 10, periodAddedNanoUsd: 91},
						{state: "on"},
					} {
						catalogs = append(catalogs, testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
							catalog.mayBuy, catalog.paygo = mayBuy, paygo
							catalog.salesOpen, catalog.creditOpen, catalog.notForSale = sales.salesOpen, sales.creditOpen, sales.notForSale
							if tier != "" {
								catalog.period = &sidecarComputePeriod{tier: tier, state: state, market: "stripe", startMillis: 10, endMillis: 25}
							}
						}))
					}
				}
			}
		}
	}
	for _, catalog := range catalogs {
		for _, build := range []sidecarComputeBuild{testComputeDirect, testComputePlay, testComputeApple, {}} {
			for _, action := range []string{"model", "enclave", "search", "storage", "", "other"} {
				for _, asked := range []bool{true, false} {
					got, want := catalog.actionPrompt(build, action, asked), sidecarComputeCorePrompt(catalog, build, action, asked)
					if got != want {
						t.Fatalf("%s asked %t in %+v of %+v paygo %+v: %+v, not %+v", action, asked, build, catalog.period, catalog.paygo, got, want)
					}
				}
			}
		}
	}
}

// The catalog is the one the sidecar reads of the same answer.
func TestSidecarComputeApiReadsThePlans(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	service.set("GET /compute/tiers", 0, testComputeApiTiers(14_990_000_000,
		`,"period":{"tier":"mini","state":"active","market":"stripe","start_ms":10,"end_ms":25},
		"requests":[{"member_id":"member","action":"model","plan":"pro","requested_ms":7}]`))
	catalog, err := source.tiers(t.Context())
	connect.AssertEqual(t, err, nil)
	want := testComputeCatalog().testPaid("mini", "stripe")
	want.plan("team").monthNanoUsd = 0
	want.paygo = &sidecarComputePaygo{state: "off"}
	want.requests = []sidecarComputeRequest{{memberId: "member", action: "model", plan: "pro", requestedMillis: 7}}
	connect.AssertEqual(t, catalog, want)
	service.set("GET /compute/tiers", 0, testComputeApiTiers(14_990_000_000,
		`,"period":{"tier":"pro","state":"active","market":"stripe","start_ms":10,"end_ms":25},
		"other_plan":{"tier":"mini","market":"google_play","renewal":"stopping","end_ms":90}`))
	catalog, err = source.tiers(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, catalog.other, &sidecarComputeOtherPlan{tier: "mini", market: "google_play", renewal: SidecarComputeRenewalStopping, endMillis: 90})
	connect.AssertEqual(t, len(service.byJwts), 1)
	connect.AssertEqual(t, service.byJwts["Bearer "+api.GetByJwt()], true)

	// what one who is not signed in is given is no one's plans
	service.set("GET /compute/tiers", 0, "{"+fmt.Sprintf(testComputeApiPlans, int64(14_990_000_000))+"}")
	catalog, err = source.tiers(t.Context())
	connect.AssertEqual(t, catalog == nil && err != nil, true)
	connect.AssertEqual(t, service.posted(), []string{})
}

// A plan is bought at what the person saw, once.
func TestSidecarComputeApiSubscribe(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	shown, err := source.tiers(t.Context())
	connect.AssertEqual(t, err, nil)
	for _, test := range []struct {
		name    string
		tiers   string
		plan    string
		status  int
		answer  string
		sent    []string
		url     string
		errorId string
		refused bool
	}{
		{name: "a page", plan: "pro", answer: testComputeApiPage, sent: []string{`/compute/checkout {"tier":2}`}, url: "https://checkout.stripe.com/c/pay/test"},
		{name: "changed in place", plan: "ultra", answer: `{"changed":true}`, sent: []string{`/compute/checkout {"tier":3}`}},
		{name: "a price that moved", tiers: testComputeApiTiers(15_990_000_000, ""), plan: "mini", errorId: SidecarComputeErrorOfferChanged, refused: true},
		{name: "no plan", plan: "team", errorId: SidecarComputeErrorOfferChanged, refused: true},
		{name: "another page", plan: "mini", answer: `{"url":"https://checkout.example/c","expire_time_ms":4102444800000}`,
			sent: []string{`/compute/checkout {"tier":1}`}, errorId: SidecarComputeErrorFailed},
		{name: "refused", plan: "mini", status: http.StatusConflict, answer: `{"code":"sales_closed"}`,
			sent: []string{`/compute/checkout {"tier":1}`}, errorId: SidecarComputeErrorSalesClosed, refused: true},
		{name: "no enclave can run yet", plan: "mini", status: http.StatusConflict, answer: `{"code":"plans_closed"}`,
			sent: []string{`/compute/checkout {"tier":1}`}, errorId: SidecarComputeErrorPlansClosed, refused: true},
		{name: "a plan was just paid for on another page", plan: "mini", status: http.StatusConflict, answer: `{"code":"plan_paid"}`,
			sent: []string{`/compute/checkout {"tier":1}`}, errorId: SidecarComputeErrorPlanPaid, refused: true},
		{name: "its own devices hold its storage", plan: "mini", status: http.StatusConflict, answer: `{"code":"own_storage"}`,
			sent: []string{`/compute/checkout {"tier":1}`}, errorId: SidecarComputeErrorOwnStorage, refused: true},
		{name: "beside another store's", tiers: testComputeApiTiers(14_990_000_000, `,"period":{"tier":"mini","state":"active","market":"app_store","start_ms":10,"end_ms":25}`),
			plan: "pro", errorId: SidecarComputeErrorOfferChanged, refused: true},
		{name: "a lost answer", plan: "mini", status: http.StatusBadGateway, answer: `gateway`,
			sent: []string{`/compute/checkout {"tier":1}`}, errorId: SidecarComputeErrorFailed},
	} {
		tiers := test.tiers
		if tiers == "" {
			tiers = testComputeApiTiers(14_990_000_000, "")
		}
		service.set("GET /compute/tiers", 0, tiers)
		service.set("POST /compute/checkout", test.status, test.answer)
		page, err := source.subscribe(t.Context(), shown, test.plan)
		errorId, refused := "", false
		if err != nil {
			errorId, refused = sidecarComputeActErrorOf(err)
		}
		if errorId != test.errorId || refused != test.refused {
			t.Errorf("%s: %q refused %t", test.name, errorId, refused)
		}
		if err == nil && page.url != test.url {
			t.Errorf("%s: opens %q", test.name, page.url)
		}
		connect.AssertEqual(t, len(service.posted()), len(test.sent))
	}
}

func testComputeApiInvoice(change func(string) string) string {
	text := `{"intent_id":"intent","status_token":"private","asset":"btc","item_id":"compute_credits","quantity":4,"delivery":"account",
		"price_usd":20,"network":"Bitcoin","network_warning":"Send bitcoin only","address":"address","amount":"0.0002","memo":"",
		"uri":"bitcoin:address?amount=0.0002","expires_at":"2100-01-01T00:00:00Z","status":{"status":"pending","received_atomic":"0"}}`
	if change != nil {
		text = change(text)
	}
	return text
}

// The invoice of a coin is made once for one press: a request whose answer was lost goes out again with its key, and the
// next press has a key of its own.
func TestSidecarComputeApiInvoiceCarriesItsKey(t *testing.T) {
	keys := &apiIdempotencyTestKeys{}
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pay/crypto/intent" {
			t.Errorf("the coin's invoice asks %s", r.URL.Path)
		}
		io.Copy(io.Discard, r.Body)
		if keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) == 1 {
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			connection.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, testComputeApiInvoice(nil))
	}))
	api.SetByJwt(testComputeApiJwt(t, testComputeNetworkId, credentialTestUserId))
	source := newSidecarComputePlansApiSource(t.Context(), api)
	for range 2 {
		if _, invoice, err := source.buyCredits(t.Context(), testComputeCatalog(), 20, CryptoAssetBtc); err != nil || invoice == nil {
			t.Fatalf("no invoice: %v", err)
		}
	}
	seen := keys.seen()
	if len(seen) != 3 || seen[0] == "" || seen[1] != seen[0] || seen[2] == "" || seen[2] == seen[0] {
		t.Errorf("keys %v, want the first press's twice and then the second's own", seen)
	}
}

// Credits are paid on a card's page or with a coin's invoice, and an invoice that
// is not the one asked for, or that was paid, is never shown to be paid.
func TestSidecarComputeApiBuysCredits(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	offered := testComputeCatalog()
	service.set("POST /compute/checkout", 0, testComputeApiPage)
	page, invoice, err := source.buyCredits(t.Context(), offered, 20, sidecarComputeMethodCard)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, invoice == nil && page.url == "https://checkout.stripe.com/c/pay/test", true)
	connect.AssertEqual(t, service.posted(), []string{`/compute/checkout {"credits":20}`})

	service.set("POST /pay/crypto/intent", 0, testComputeApiInvoice(nil))
	page, invoice, err = source.buyCredits(t.Context(), offered, 20, CryptoAssetBtc)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, page == nil, true)
	connect.AssertEqual(t, service.posted(), []string{`/pay/crypto/intent {"asset":"btc","item_id":"compute_credits","quantity":4}`})
	shown := sidecarComputeInvoiceOf(*invoice, 20, CryptoAssetBtc, 5_000_000_000)
	connect.AssertEqual(t, shown.address, "address")
	connect.AssertEqual(t, shown.amount, "0.0002")

	for name, change := range map[string][2]string{
		"paid already":        {`"received_atomic":"0"`, `"received_atomic":"20000"`},
		"credited":            {`"status":"pending"`, `"status":"credited"`},
		"another coin":        {`"asset":"btc"`, `"asset":"eth"`},
		"another amount":      {`"quantity":4`, `"quantity":5`},
		"another price":       {`"price_usd":20`, `"price_usd":25`},
		"another item":        {`"item_id":"compute_credits"`, `"item_id":"data_1tib"`},
		"to another place":    {`"delivery":"account"`, `"delivery":"code"`},
		"expired":             {`2100-01-01`, `2020-01-01`},
		"a memo to go astray": {`"memo":""`, `"memo":"reference"`},
	} {
		service.set("POST /pay/crypto/intent", 0, testComputeApiInvoice(func(text string) string {
			return strings.Replace(text, change[0], change[1], 1)
		}))
		page, invoice, err = source.buyCredits(t.Context(), offered, 20, CryptoAssetBtc)
		if err == nil || page != nil || invoice != nil {
			t.Errorf("%s: an invoice is shown", name)
		}
	}
	service.set("POST /pay/crypto/intent", 0, `{"error":{"code":"daily_limit","message":"past the limit","max_quantity":3}}`)
	_, _, err = source.buyCredits(t.Context(), offered, 20, CryptoAssetBtc)
	credits, retryMillis := sidecarComputeLimitOf(err)
	connect.AssertEqual(t, []int64{credits, retryMillis}, []int64{15, 0})
	service.set("POST /compute/checkout", http.StatusConflict, `{"code":"balance_cap","retry_after_ms":0,"max_nano_usd":40000000000}`)
	_, _, err = source.buyCredits(t.Context(), offered, 200, sidecarComputeMethodCard)
	credits, retryMillis = sidecarComputeLimitOf(err)
	connect.AssertEqual(t, []int64{credits, retryMillis}, []int64{40, 0})
	service.set("POST /compute/checkout", http.StatusConflict, `{"code":"daily_limit","retry_after_ms":7000}`)
	_, _, err = source.buyCredits(t.Context(), offered, 200, sidecarComputeMethodCard)
	credits, retryMillis = sidecarComputeLimitOf(err)
	connect.AssertEqual(t, []int64{credits, retryMillis}, []int64{0, 7000})
	service.set("POST /pay/crypto/intent", 0, `{"error":{"code":"balance_cap","message":"past the limit"}}`)
	_, _, err = source.buyCredits(t.Context(), offered, 20, CryptoAssetBtc)
	errorId, refused := sidecarComputeActErrorOf(err)
	connect.AssertEqual(t, []any{errorId, refused}, []any{SidecarComputeErrorBalanceCap, true})

	service.posted()
	_, _, err = source.buyCredits(t.Context(), offered, 7, sidecarComputeMethodCard)
	connect.AssertEqual(t, err != nil, true)
	connect.AssertEqual(t, service.posted(), []string{})
}

// Send request names the action and nothing else.
func TestSidecarComputeApiSendsARequest(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	service.set("POST /compute/request", 0, "{}")
	connect.AssertEqual(t, source.request(t.Context(), "model"), nil)
	connect.AssertEqual(t, service.posted(), []string{`/compute/request {"action":"model"}`})
	connect.AssertEqual(t, source.request(t.Context(), "a private text") != nil, true)
	connect.AssertEqual(t, service.posted(), []string{})
}

// A page is one account's: after another one signed in it asks nothing more, and
// a renewed credential of the same one goes on.
func TestSidecarComputeApiAccountChanges(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	time.Sleep(time.Second)
	api.SetByJwt(testComputeApiJwt(t, testComputeNetworkId, credentialTestUserId))
	connect.AssertEqual(t, source.current(), true)
	api.SetByJwt(testComputeApiJwt(t, NewId().String(), credentialTestUserId))
	connect.AssertEqual(t, source.current(), false)
	service.posted()
	_, err := source.subscribe(t.Context(), testComputeCatalog(), "mini")
	_, refused := sidecarComputeActErrorOf(err)
	connect.AssertEqual(t, refused, true)
	connect.AssertEqual(t, service.requests == nil, true)
	api.SetByJwt(testComputeApiJwt(t, testComputeNetworkId, credentialTestUserId))
	connect.AssertEqual(t, source.current(), false)
	connect.AssertEqual(t, newSidecarComputePlansApiSource(t.Context(), nil).current(), false)
}

// The balance's page, with what needs a device told apart.
func TestSidecarComputeApiReadsTheBalance(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputeViewApiSource(t.Context(), api)
	deleteMillis := time.Now().Add(72 * time.Hour).UnixMilli()
	service.set("GET /compute/balance", 0, fmt.Sprintf(`{"available_nano_usd":3,"held_nano_usd":2,"balance_nano_usd":5,"promo_nano_usd":1,
		"state":"suspended","version":9,"may_buy":true,"sales_open":true,"at_risk_enclave_ids":["a","b"],"indexer_days_left":4,
		"update_time_ms":8,"credit_expire_time_ms":7,"storage_delete_time_ms":%d,
		"storage_reserve":{"amount_nano_usd":1,"target_nano_usd":2,"held_bytes":3,"funded":true}}`, deleteMillis))
	service.set("GET /compute/reserve", 0, `{"reserves":[
		{"enclave_id":"a","period_end_ms":6,"amount_nano_usd":10,"left_nano_usd":4,"renew":true,"open":true},
		{"enclave_id":"b","period_end_ms":5,"open":false}]}`)
	account, err := source.account(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, account, &sidecarComputeAccount{
		version: 9, state: "suspended", balanceNanoUsd: 5, availableNanoUsd: 3, heldNanoUsd: 2, promoNanoUsd: 1, mayBuy: true, salesOpen: true,
		creditExpireMillis: 7, updateMillis: 8, atRiskEnclaveCount: 2, indexerDaysLeft: 4, storageDeleteMillis: deleteMillis, storageAddCredit: true,
		storage:  &sidecarComputeStorageReserve{amountNanoUsd: 1, targetNanoUsd: 2, byteCount: 3, funded: true},
		reserves: []sidecarComputeAccountReserve{{enclaveId: "a", endMillis: 6, amountNanoUsd: 10, leftNanoUsd: 4, renew: true, open: true, fixed: true}},
	})
	// the months are one more read: without them the amounts still show
	service.set("GET /compute/reserve", http.StatusForbidden, `{"code":"credential_refused"}`)
	account, err = source.account(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(account.reserves), 0)
	service.set("GET /compute/balance", 0, `{"state":"active"}`)
	_, err = source.account(t.Context())
	connect.AssertEqual(t, err != nil, true)

	_, err = source.spend(t.Context(), "model")
	connect.AssertEqual(t, err, error(errSidecarComputeNoDevice))
}

func TestSidecarComputeApiChargesTermsAndCodes(t *testing.T) {
	service, api := newTestComputeApi(t)
	source := newSidecarComputeViewApiSource(t.Context(), api)
	service.set("GET /compute/charges", 0, `{"charges":[
		{"charge_id":"1","kind":1,"catalog_id":"vendor/small","declared_id":"vendor/large","binding_budget":"agent","units":{},"amount_nano_usd":30,"overrun_nano_usd":10,"start_time_ms":86400000},
		{"charge_id":"2","kind":6,"units":{"searches":3},"amount_nano_usd":-2,"start_time_ms":86399999}],"next_cursor":"more"}`)
	charges, err := source.charges(t.Context(), "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, charges.nextCursor, "more")
	connect.AssertEqual(t, charges.rows, []*SidecarComputeChargeRow{
		{Key: "1", Day: "1970-01-02", StartMillis: 86400000, Service: SidecarComputeServiceInference, AmountNanoUsd: 30, ModelName: "vendor/small",
			OverrunNanoUsd: 10, Budget: "agent", AskedModel: "vendor/large"},
		{Key: "2", Day: "1970-01-01", StartMillis: 86399999, Service: SidecarComputeServiceSearch, AmountNanoUsd: -2, SearchCount: 3},
	})
	service.set("GET /compute/charges", 0, `{"charges":[{"charge_id":"1","kind":1,"start_time_ms":5}]}`)
	_, err = source.charges(t.Context(), "")
	connect.AssertEqual(t, err != nil, true)

	service.set("GET /compute/terms", 0, `{"terms_version":3,"web_search_clause":{"version":2,"text":"The terms"},
		"accepted":[{"clause":"web_search","version":1,"accept_time_ms":5}],"may_accept":true}`)
	terms, err := source.terms(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, terms, &sidecarComputeTerms{version: 2, text: "The terms", acceptedVersion: 1, acceptedMillis: 5, mayAccept: true, searchAccepted: true})
	service.set("POST /compute/terms", 0, `{"terms_version":3}`)
	connect.AssertEqual(t, source.acceptTerms(t.Context(), 2), nil)
	connect.AssertEqual(t, service.posted(), []string{`/compute/terms {"clause":"web_search","version":2}`})

	service.set("POST /compute/promo/redeem", 0, `{"lot_id":"lot","credit_nano_usd":5000000000,"expire_time_ms":9}`)
	redemption, err := source.redeem(t.Context(), "WELCOME2026")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, redemption, &sidecarComputeRedemption{creditNanoUsd: 5_000_000_000, expireMillis: 9})
	service.set("POST /compute/promo/redeem", http.StatusConflict, `{"code":"code_redeemed"}`)
	_, err = source.redeem(t.Context(), "WELCOME2026")
	errorId, _ := sidecarComputeActErrorOf(err)
	connect.AssertEqual(t, errorId, SidecarComputeRedeemUsed)
}

// The whole sheet over the account's session: open, choose, and to the page.
func TestSidecarComputePlansOverTheAccount(t *testing.T) {
	service, api := newTestComputeApi(t)
	service.set("GET /compute/balance", 0, `{"available_nano_usd":0,"balance_nano_usd":0,"state":"active","version":1}`)
	service.set("POST /compute/checkout", 0, testComputeApiPage)
	api.setKeptPurchaseStore(newTestKeptPurchases(t, ""))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	vc := newSidecarComputePlansViewController(ctx, newSidecarComputePlansApiSource(ctx, api), newSidecarKeptPurchases(api), defaultSidecarComputePlansSettings())
	defer vc.Close()
	await := func(what string, wanted func(snapshot *SidecarComputePlansSnapshot) bool) *SidecarComputePlansSnapshot {
		t.Helper()
		for deadline := time.Now().Add(testingScaled(10 * time.Second)); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if snapshot := vc.GetSnapshot(); wanted(snapshot) {
				return snapshot
			}
		}
		t.Fatalf("never %s", what)
		return nil
	}
	vc.SetBuild(ClientDistributionWeb, false)
	vc.SetGuest(SidecarComputeGuestNo)
	vc.Start()
	vc.Open(SidecarComputeSheetPlans, "model")
	ready := await("ready to buy", func(snapshot *SidecarComputePlansSnapshot) bool {
		return snapshot.Button.Act == SidecarComputeActPlan && snapshot.Button.State == SidecarComputeButtonReady
	})
	vc.Proceed(ready.Button.OfferId)
	await("the page", func(snapshot *SidecarComputePlansSnapshot) bool {
		for _, handoff := range snapshot.Handoffs.getAll() {
			if handoff.Kind == SidecarComputeHandoffOpenUrl {
				return handoff.Url == "https://checkout.stripe.com/c/pay/test"
			}
		}
		return false
	})
	connect.AssertEqual(t, service.posted(), []string{`/compute/checkout {"tier":2}`})
}
