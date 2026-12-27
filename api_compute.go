//go:build !sidecar_page

package sdk

// The device's raw compute routes (DESIGN-COMPUTE §14.3, §48.9). Each
// Api method has callback, SyncWithContext and Sync forms. The web-only
// setup route has no device method.
//
//	GET  /compute/balance        ComputeBalance          GET  /compute/spend         ComputeSpend(by)
//	POST /compute/checkout       ComputeCheckout         POST /compute/refund        ComputeRefund
//	GET  /compute/paygo          ComputePaygo            POST /compute/promo/redeem  ComputePromoRedeem
//	GET  /compute/charges        ComputeCharges(cursor)  GET  /compute/terms         ComputeTerms
//	GET  /compute/statement      ComputeStatement(month) POST /compute/terms         ComputeAcceptTerms
//
// Each carries its route's body as JSON text, a POST's in ComputeApiArgs and every answer in ComputeApiResult, so the
// formats stay the routes' own (their handlers', BAL's; the sidecar's compute client reads them into its types,
// sidecar/compute_client_api.go) and a gomobile binding needs none of theirs. A GET's one query value is an argument,
// sent only when set. A POST's body that is no JSON object is refused before it is sent (ErrComputeApiArgs), as the
// route would refuse it. A refusal whose body names a code is a *ComputeApiError; any other failure is connect's
// error as it came. On a network whose log is on its own devices the calls api takes from its owner alone go out with
// the owner's own sign-in once it has refused the client's jwt (api_compute_sign_in.go). These are the routes' raw
// calls: an app's screens bind the sdk's compute surface (Compute(), BAL-M12-19), which reads them through the
// sidecar's typed client.
//
// The model routes (api_compute_models.go) take no credential and are not these.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"

	"github.com/urnetwork/connect"
)

// A POST's body, the route's JSON object as text.
type ComputeApiArgs struct {
	// The request's JSON object; empty sends {}.
	Json string
}

// A route's answer, its JSON as text.
type ComputeApiResult struct {
	Json string
}

type ComputeApiCallback connect.ApiCallback[*ComputeApiResult]

// A malformed compute request, refused before it is sent.
var ErrComputeApiArgs = errors.New("a compute route's body is one JSON object")

// A refusal of a compute route, as its body names it: the status, the route's or the frame's code (not_built,
// may_not_buy, rate_limited ...), and the wait before the same request goes again, 0 for none.
type ComputeApiError struct {
	StatusCode   int
	Code         string
	RetryAfterMs int64
	// For a purchase past a limit, the most that can be bought now; 0 when none
	// was said.
	MaxNanoUsd int64
	// api takes the network owner's own sign-in in the refused client token's place
	ownerSignIn bool
}

// See sidecarServerAnswer.
func (self *ComputeApiError) serverAnswered() {}

func (self *ComputeApiError) Error() string {
	return fmt.Sprintf("compute api refused: %d %s", self.StatusCode, self.Code)
}

// The code of a compute route's refusal, for a binding that reads an error as text; "" for an error that is none.
func ComputeApiErrorCode(err error) string {
	var refusal *ComputeApiError
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return ""
}

// The milliseconds a compute route's refusal asks the caller to wait, 0 for none or an error that is no refusal.
func ComputeApiErrorRetryAfterMs(err error) int64 {
	var refusal *ComputeApiError
	if errors.As(err, &refusal) {
		return refusal.RetryAfterMs
	}
	return 0
}

// The network's compute balance: GET /compute/balance.
func (self *Api) ComputeBalance(callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeBalanceSyncWithContext(self.ctx))
	})
}

//gomobile:noexport
func (self *Api) ComputeBalanceSyncWithContext(ctx context.Context) (*ComputeApiResult, error) {
	return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/balance", self.apiUrl))
}

//gomobile:noexport
func (self *Api) ComputeBalanceSync() (*ComputeApiResult, error) {
	return self.ComputeBalanceSyncWithContext(self.ctx)
}

// Allow just the current checkout shapes, even with an older peer that
// accepts a renewal instruction beside the purchase. Read one field so a
// duplicate amount cannot replace the one the person reviewed.
func computeCheckoutValid(text string) bool {
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	key, err := decoder.Token()
	if err != nil {
		return false
	}
	var value int64
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return false
	}
	switch key {
	case "credits":
		return 5 <= value && value <= 500 && value%5 == 0
	case "tier":
		return 1 <= value && value <= 3
	}
	return false
}

// Keep the reviewed body private through asynchronous dispatch and
// validation. The caller may reuse its arguments once the call returns.
func computeCheckoutSnapshot(args *ComputeApiArgs) ComputeApiArgs {
	if args == nil {
		return ComputeApiArgs{}
	}
	return *args
}

// A one-time credit purchase or monthly tier change through POST /compute/checkout.
func (self *Api) ComputeCheckout(args *ComputeApiArgs, callback ComputeApiCallback) {
	snapshot := computeCheckoutSnapshot(args)
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeCheckoutSyncWithContext(self.ctx, &snapshot))
	})
}

//gomobile:noexport
func (self *Api) ComputeCheckoutSyncWithContext(ctx context.Context, args *ComputeApiArgs) (*ComputeApiResult, error) {
	snapshot := computeCheckoutSnapshot(args)
	if !computeCheckoutValid(snapshot.Json) {
		return nil, ErrComputeApiArgs
	}
	return self.computeApiPost(ctx, fmt.Sprintf("%s/compute/checkout", self.apiUrl), &snapshot)
}

//gomobile:noexport
func (self *Api) ComputeCheckoutSync(args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.ComputeCheckoutSyncWithContext(self.ctx, args)
}

// ComputePaygo reads the network's current metered usage. Setup requires
// a signed-in web session with billing rights and has no device method.
func (self *Api) ComputePaygo(callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputePaygoSyncWithContext(self.ctx))
	})
}

//gomobile:noexport
func (self *Api) ComputePaygoSyncWithContext(ctx context.Context) (*ComputeApiResult, error) {
	return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/paygo", self.apiUrl))
}

//gomobile:noexport
func (self *Api) ComputePaygoSync() (*ComputeApiResult, error) {
	return self.ComputePaygoSyncWithContext(self.ctx)
}

// A page of per-request charges, the first for an empty cursor: GET /compute/charges.
func (self *Api) ComputeCharges(cursor string, callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeChargesSyncWithContext(self.ctx, cursor))
	})
}

//gomobile:noexport
func (self *Api) ComputeChargesSyncWithContext(ctx context.Context, cursor string) (*ComputeApiResult, error) {
	if cursor == "" {
		return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/charges", self.apiUrl))
	}
	return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/charges?cursor=%s", self.apiUrl, url.QueryEscape(cursor)))
}

//gomobile:noexport
func (self *Api) ComputeChargesSync(cursor string) (*ComputeApiResult, error) {
	return self.ComputeChargesSyncWithContext(self.ctx, cursor)
}

// A UTC month's statement, its month YYYY-MM: GET /compute/statement.
func (self *Api) ComputeStatement(month string, callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeStatementSyncWithContext(self.ctx, month))
	})
}

//gomobile:noexport
func (self *Api) ComputeStatementSyncWithContext(ctx context.Context, month string) (*ComputeApiResult, error) {
	if month == "" {
		return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/statement", self.apiUrl))
	}
	return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/statement?month=%s", self.apiUrl, url.QueryEscape(month)))
}

//gomobile:noexport
func (self *Api) ComputeStatementSync(month string) (*ComputeApiResult, error) {
	return self.ComputeStatementSyncWithContext(self.ctx, month)
}

// The spend view, broken down by by (provider, model, enclave, member, agent; empty for the route's own default): GET
// /compute/spend.
func (self *Api) ComputeSpend(by string, callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeSpendSyncWithContext(self.ctx, by))
	})
}

//gomobile:noexport
func (self *Api) ComputeSpendSyncWithContext(ctx context.Context, by string) (*ComputeApiResult, error) {
	if by == "" {
		return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/spend", self.apiUrl))
	}
	return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/spend?by=%s", self.apiUrl, url.QueryEscape(by)))
}

//gomobile:noexport
func (self *Api) ComputeSpendSync(by string) (*ComputeApiResult, error) {
	return self.ComputeSpendSyncWithContext(self.ctx, by)
}

// A refund of a lot's unspent part: POST /compute/refund.
func (self *Api) ComputeRefund(args *ComputeApiArgs, callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeRefundSyncWithContext(self.ctx, args))
	})
}

//gomobile:noexport
func (self *Api) ComputeRefundSyncWithContext(ctx context.Context, args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.computeApiPost(ctx, fmt.Sprintf("%s/compute/refund", self.apiUrl), args)
}

//gomobile:noexport
func (self *Api) ComputeRefundSync(args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.ComputeRefundSyncWithContext(self.ctx, args)
}

// One promotion code's redemption, the code in the body, never a url: POST /compute/promo/redeem.
func (self *Api) ComputePromoRedeem(args *ComputeApiArgs, callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputePromoRedeemSyncWithContext(self.ctx, args))
	})
}

//gomobile:noexport
func (self *Api) ComputePromoRedeemSyncWithContext(ctx context.Context, args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.computeApiPost(ctx, fmt.Sprintf("%s/compute/promo/redeem", self.apiUrl), args)
}

//gomobile:noexport
func (self *Api) ComputePromoRedeemSync(args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.ComputePromoRedeemSyncWithContext(self.ctx, args)
}

// The compute terms' version and the clauses the network accepted: GET /compute/terms.
func (self *Api) ComputeTerms(callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeTermsSyncWithContext(self.ctx))
	})
}

//gomobile:noexport
func (self *Api) ComputeTermsSyncWithContext(ctx context.Context) (*ComputeApiResult, error) {
	return self.computeApiGet(ctx, fmt.Sprintf("%s/compute/terms", self.apiUrl))
}

//gomobile:noexport
func (self *Api) ComputeTermsSync() (*ComputeApiResult, error) {
	return self.ComputeTermsSyncWithContext(self.ctx)
}

// Accepts a compute terms clause: POST /compute/terms.
func (self *Api) ComputeAcceptTerms(args *ComputeApiArgs, callback ComputeApiCallback) {
	runAsyncApiRequest[*ComputeApiResult](callback, func(callback connect.ApiCallback[*ComputeApiResult]) {
		callback.Result(self.ComputeAcceptTermsSyncWithContext(self.ctx, args))
	})
}

//gomobile:noexport
func (self *Api) ComputeAcceptTermsSyncWithContext(ctx context.Context, args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.computeApiPost(ctx, fmt.Sprintf("%s/compute/terms", self.apiUrl), args)
}

//gomobile:noexport
func (self *Api) ComputeAcceptTermsSync(args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.ComputeAcceptTermsSyncWithContext(self.ctx, args)
}

// The credential of the person who is signed in: the network's, which an app keeps beside its device's client token, else
// the one there is. The compute routes take a client token only from a device that Sidecar was set up on, and the pages
// that ask with this one show without.
func (self *Api) computePersonJwt() string {
	if byJwt := self.networkCredential(); byJwt != "" {
		return byJwt
	}
	return self.GetByJwt()
}

// One GET of a compute route, with the client's jwt, and with the owner's own sign-in where api asks for that in its
// place (api_compute_sign_in.go).
func (self *Api) computeApiGet(ctx context.Context, requestUrl string) (*ComputeApiResult, error) {
	return self.computeApiGetAs(ctx, requestUrl, self.GetByJwt())
}

func (self *Api) computeApiGetAs(ctx context.Context, requestUrl string, byJwt string) (*ComputeApiResult, error) {
	body, err := self.getHttpGetRaw()(ctx, requestUrl, byJwt)
	result, err := computeApiResultOf(body, err)
	if session := self.computeSignInFor(ctx, byJwt, err); session != nil {
		return session.sendCompute(ctx, requestUrl, nil)
	}
	return result, err
}

// One POST of a compute route, args's JSON object as its body, its credential as computeApiGet's.
func (self *Api) computeApiPost(ctx context.Context, requestUrl string, args *ComputeApiArgs) (*ComputeApiResult, error) {
	return self.computeApiPostAs(ctx, requestUrl, args, self.GetByJwt())
}

func (self *Api) computeApiPostAs(ctx context.Context, requestUrl string, args *ComputeApiArgs, byJwt string) (*ComputeApiResult, error) {
	requestBody := []byte("{}")
	if args != nil && args.Json != "" {
		requestBody = bytes.TrimSpace([]byte(args.Json))
		if len(requestBody) == 0 || requestBody[0] != '{' || !json.Valid(requestBody) {
			return nil, ErrComputeApiArgs
		}
	}
	body, err := self.getHttpPostRaw()(ctx, requestUrl, requestBody, byJwt)
	result, err := computeApiResultOf(body, err)
	if session := self.computeSignInFor(ctx, byJwt, err); session != nil {
		return session.sendCompute(ctx, requestUrl, requestBody)
	}
	return result, err
}

// The answer of a compute route: its JSON, or its refusal as a *ComputeApiError where its body names a code.
func computeApiResultOf(body []byte, err error) (*ComputeApiResult, error) {
	if err != nil {
		var statusErr *connect.HttpStatusError
		if errors.As(err, &statusErr) {
			refusal := struct {
				Code         string `json:"code"`
				RetryAfterMs int64  `json:"retry_after_ms"`
				MaxNanoUsd   int64  `json:"max_nano_usd"`
				OwnerSignIn  bool   `json:"owner_sign_in"`
			}{}
			if json.Unmarshal(statusErr.Body, &refusal) == nil && refusal.Code != "" {
				return nil, &ComputeApiError{
					StatusCode: statusErr.StatusCode, Code: refusal.Code, RetryAfterMs: max(refusal.RetryAfterMs, 0),
					MaxNanoUsd: max(refusal.MaxNanoUsd, 0), ownerSignIn: refusal.OwnerSignIn,
				}
			}
		}
		return nil, err
	}
	return &ComputeApiResult{Json: string(body)}, nil
}
