//go:build !ios_extension && !sidecar_page

package sdk

// The agent key calls (server POST /account/api-key/revoke, POST
// /account/api-key/policy and GET /account/usage): a key's one-switch revoke,
// its policy (api_agent_key.go), and the usage of the network's keys.
// Managing keys is the apps' work, so the iOS network extension's binding
// (ios_extension) leaves the calls out (owner 2026-12-21).
//
// The calls administer the network's keys, so the api sends them with the
// network credential (apiAdminRouteAccess): the network's sign-in token, or
// an API key. The server decides what a key may do: a key may revoke itself
// and read its own usage, it never sets a policy, and a key with a policy
// mints no keys.
//
// None of the calls takes an idempotency key: a repeat changes nothing. A
// revoke keeps the first revoke's time, and a policy replaces the whole
// policy before it (the server's routeidempotency table lists neither route).
// The answers are small json, read through the api's request seams like every
// other answer: counted in the strategy's ledger and read under its response
// cap (connect MaxHttpResponseBodyBytes, 2 MiB). A usage answer grows with
// its range and the network's keys, about 250 bytes a key a day, and the
// server does not page it: an answer past the cap fails, with an error that
// names the cap and says to read a narrower range or one key (owner
// 2026-12-21: the cap holds).

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/urnetwork/connect"
)

/**
 * Revoke API Key
 */

type RevokeApiKeyArgs struct {
	ApiKeyId *Id `json:"id"`
}

type RevokeApiKeyResult struct {
	// the revoke's time, the first revoke's for a key revoked before
	RevokeTime *Time `json:"revoke_time,omitempty"`
	// the clients and proxies the key opened that the revoke removed
	RemovedClientCount int       `json:"removed_client_count"`
	Error              *ApiError `json:"error,omitempty"`
}

type RevokeApiKeyCallback connect.ApiCallback[*RevokeApiKeyResult]

// The one-switch revoke (POST /account/api-key/revoke): the key signs in
// nowhere from now on, and every client and proxy it opened is removed. The
// key stays listed, revoked, so its usage keeps its name; DeleteApiKey
// removes it. A key may revoke itself and no other. A key the network does
// not have is refused in Error. A 503 means the key is revoked and removing
// its proxies failed: revoking it again retries the removal.
func (self *Api) RevokeApiKey(args *RevokeApiKeyArgs, callback RevokeApiKeyCallback) {
	runAsyncApiRequest[*RevokeApiKeyResult](callback, func(callback connect.ApiCallback[*RevokeApiKeyResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/api-key/revoke", self.apiUrl),
			args,
			self.GetByJwt(),
			&RevokeApiKeyResult{},
			callback,
		)
	})
}

/**
 * Set API Key Policy
 */

type SetApiKeyPolicyArgs struct {
	ApiKeyId *Id `json:"id"`
	// replaces the key's whole policy: a part left out is removed. A revoke
	// stays.
	Policy *AgentKeyPolicyArgs `json:"policy"`
}

type SetApiKeyPolicyResult struct {
	// the policy as the server keeps it now
	Policy *AgentKeyPolicy `json:"policy,omitempty"`
	Error  *ApiError       `json:"error,omitempty"`
}

type SetApiKeyPolicyCallback connect.ApiCallback[*SetApiKeyPolicyResult]

// Sets a key's caps, locations, expiry and payment cap (POST
// /account/api-key/policy), which makes it an agent key. The network's
// sign-in sets it, never an API key: a key cannot widen its own caps, and the
// server answers 403. A policy the server refuses, or a key the network does
// not have, is refused in Error.
func (self *Api) SetApiKeyPolicy(args *SetApiKeyPolicyArgs, callback SetApiKeyPolicyCallback) {
	runAsyncApiRequest[*SetApiKeyPolicyResult](callback, func(callback connect.ApiCallback[*SetApiKeyPolicyResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/api-key/policy", self.apiUrl),
			args,
			self.GetByJwt(),
			&SetApiKeyPolicyResult{},
			callback,
		)
	})
}

/**
 * API Key Usage
 */

type GetApiKeyUsageArgs struct {
	// a key of the network; nil is every key the caller may see
	ApiKeyId *Id `json:"key,omitempty"`
	// UTC days, inclusive, as YYYY-MM-DD: From defaults to 30 days before To,
	// To to today. A read covers at most 400 days.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// One x402 purchase of a key's day, by its settlement id.
type ApiKeyUsagePurchase struct {
	TransactionId string  `json:"transaction_id"`
	SkuId         string  `json:"sku_id"`
	AmountUsd     float64 `json:"amount_usd"`
}

type ApiKeyUsagePurchaseList struct {
	exportedList[*ApiKeyUsagePurchase]
}

// One key's UTC day. Counts and amounts only: no site, destination or
// address.
type ApiKeyUsageDay struct {
	ApiKeyId *Id `json:"key"`
	// YYYY-MM-DD
	Day           string  `json:"day"`
	ByteCount     int64   `json:"byte_count"`
	EnclaveHours  float64 `json:"enclave_hours"`
	ModelCalls    int64   `json:"model_calls"`
	ChargeUsd     float64 `json:"charge_usd"`
	Searches      int64   `json:"searches"`
	PurchaseCount int64   `json:"purchase_count"`
	PurchaseUsd   float64 `json:"purchase_usd"`
	// nil for a day without purchases
	Purchases *ApiKeyUsagePurchaseList `json:"purchases,omitempty"`
}

type ApiKeyUsageDayList struct {
	exportedList[*ApiKeyUsageDay]
}

type GetApiKeyUsageResult struct {
	// the range read, as YYYY-MM-DD
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// by day, then key; a day a key did nothing has no entry
	Days  *ApiKeyUsageDayList `json:"days"`
	Error *ApiError           `json:"error,omitempty"`
}

type GetApiKeyUsageCallback connect.ApiCallback[*GetApiKeyUsageResult]

// The usage of the network's keys per UTC day (GET /account/usage). The
// network's sign-in sees every key's, or one key's; an API key sees its own
// alone, and asking for another key's is refused in Error, as is a range the
// server cannot read. Args may be nil: every key the caller may see, over the
// last 30 days. An answer over the response cap fails with an error that
// names the cap and says to read a narrower range or one key.
func (self *Api) GetApiKeyUsage(args *GetApiKeyUsageArgs, callback GetApiKeyUsageCallback) {
	runAsyncApiRequest[*GetApiKeyUsageResult](callback, func(callback connect.ApiCallback[*GetApiKeyUsageResult]) {
		query := url.Values{}
		if args != nil {
			if args.ApiKeyId != nil {
				query.Set("key", args.ApiKeyId.String())
			}
			if args.From != "" {
				query.Set("from", args.From)
			}
			if args.To != "" {
				query.Set("to", args.To)
			}
		}
		requestUrl := fmt.Sprintf("%s/account/usage", self.apiUrl)
		if 0 < len(query) {
			requestUrl = fmt.Sprintf("%s/account/usage?%s", self.apiUrl, query.Encode())
		}
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			requestUrl,
			self.GetByJwt(),
			&GetApiKeyUsageResult{},
			connect.NewApiCallback(func(result *GetApiKeyUsageResult, err error) {
				callback.Result(result, apiKeyUsageReadError(err))
			}),
		)
	})
}

// What a usage read fails with: an answer over the response cap
// (connect.ErrHttpResponseBodyTooLarge, which a remote device's failure holds
// too, DeviceRemoteHttpResponse.toError) names the cap and that a narrower
// range or one key reads less, and any other failure is as it was.
func apiKeyUsageReadError(err error) error {
	if !errors.Is(err, connect.ErrHttpResponseBodyTooLarge) {
		return err
	}
	maxByteCount := connect.DefaultClientStrategySettings().MaxHttpResponseBodyBytes
	maxText := fmt.Sprintf("%d-byte", maxByteCount)
	if mib := int64(1024 * 1024); maxByteCount%mib == 0 {
		maxText = fmt.Sprintf("%d MiB", maxByteCount/mib)
	}
	return fmt.Errorf(
		"the usage answer is over the %s response cap; read a narrower range (From, To) or one key (ApiKeyId): %w",
		maxText,
		err,
	)
}
