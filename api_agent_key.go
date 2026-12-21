package sdk

// Agent keys (server model/agent_key_model.go and model/agent_usage_model.go;
// connect api/bringyour.yml). An agent key is a network API key (`urn_`) with
// a policy: spend caps in USD and transfer caps in GiB, for a UTC day and a
// month; the locations its proxies may use; its expiry; its own x402 payment
// cap; and its one-switch revoke. A key without a policy is an API key as
// before. A key becomes an agent key when it is created with a policy
// (CreateApiKeyArgs.Agent), and SetApiKeyPolicy replaces the policy later.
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
//
// gomobile binds no pointer to a number, so each optional number is a value
// with a Has flag beside it. The json is the server's: the json tag names the
// wire field, and the number is on the wire exactly when its flag is set, a
// cap of 0 included.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/urnetwork/connect"
)

// The policy a key is created or updated with (server AgentKeyPolicyArgs).
// Every part is optional: a cap whose flag is clear is no cap, no locations
// is any location, and no expiry never expires. A cap of 0 is a cap: the key
// may spend, or move, nothing. The server refuses a cap out of range, an
// expiry in the past, and a location it cannot read, with the policy left as
// it was.
type AgentKeyPolicyArgs struct {
	HasSpendCapDayUsd bool `json:"-"`
	// USD, 0 to 1,000,000
	SpendCapDayUsd      float64 `json:"spend_cap_day_usd,omitempty"`
	HasSpendCapMonthUsd bool    `json:"-"`
	// USD, 0 to 1,000,000
	SpendCapMonthUsd float64 `json:"spend_cap_month_usd,omitempty"`
	HasByteCapDayGib bool    `json:"-"`
	// GiB, 0 to 1,048,576
	ByteCapDayGib      float64 `json:"byte_cap_day_gib,omitempty"`
	HasByteCapMonthGib bool    `json:"-"`
	// GiB, 0 to 1,048,576
	ByteCapMonthGib float64 `json:"byte_cap_month_gib,omitempty"`
	// lowercase two-letter country codes, or location ids, that the key's
	// proxies may use, at most 64
	Locations  *StringList `json:"locations,omitempty"`
	ExpireTime *Time       `json:"expire_time,omitempty"`
	// the most one x402 payment made with the key may be: more than $0 and at
	// most $100. With the flag clear, the x402 client's own default holds.
	HasPaymentCapUsd bool    `json:"-"`
	PaymentCapUsd    float64 `json:"payment_cap_usd,omitempty"`
}

// AgentKeyPolicyArgs as the server reads it.
type agentKeyPolicyArgsWire struct {
	SpendCapDayUsd   *float64    `json:"spend_cap_day_usd,omitempty"`
	SpendCapMonthUsd *float64    `json:"spend_cap_month_usd,omitempty"`
	ByteCapDayGib    *float64    `json:"byte_cap_day_gib,omitempty"`
	ByteCapMonthGib  *float64    `json:"byte_cap_month_gib,omitempty"`
	Locations        *StringList `json:"locations,omitempty"`
	ExpireTime       *Time       `json:"expire_time,omitempty"`
	PaymentCapUsd    *float64    `json:"payment_cap_usd,omitempty"`
}

// The number on the wire when has is set, else none.
func agentKeyWireNumber[T int64 | float64](has bool, value T) *T {
	if !has {
		return nil
	}
	return &value
}

// The flag and value of a wire number.
func agentKeyNumber[T int64 | float64](value *T) (bool, T) {
	if value == nil {
		var zero T
		return false, zero
	}
	return true, *value
}

// The server's json: each cap present exactly when its flag is set.
func (self AgentKeyPolicyArgs) MarshalJSON() ([]byte, error) {
	return json.Marshal(&agentKeyPolicyArgsWire{
		SpendCapDayUsd:   agentKeyWireNumber(self.HasSpendCapDayUsd, self.SpendCapDayUsd),
		SpendCapMonthUsd: agentKeyWireNumber(self.HasSpendCapMonthUsd, self.SpendCapMonthUsd),
		ByteCapDayGib:    agentKeyWireNumber(self.HasByteCapDayGib, self.ByteCapDayGib),
		ByteCapMonthGib:  agentKeyWireNumber(self.HasByteCapMonthGib, self.ByteCapMonthGib),
		Locations:        self.Locations,
		ExpireTime:       self.ExpireTime,
		PaymentCapUsd:    agentKeyWireNumber(self.HasPaymentCapUsd, self.PaymentCapUsd),
	})
}

// The inverse of MarshalJSON: a cap present sets its flag, so args that cross
// a json boundary (the C ABI passes every args value as json) round trip.
func (self *AgentKeyPolicyArgs) UnmarshalJSON(data []byte) error {
	var wire agentKeyPolicyArgsWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*self = AgentKeyPolicyArgs{
		Locations:  wire.Locations,
		ExpireTime: wire.ExpireTime,
	}
	self.HasSpendCapDayUsd, self.SpendCapDayUsd = agentKeyNumber(wire.SpendCapDayUsd)
	self.HasSpendCapMonthUsd, self.SpendCapMonthUsd = agentKeyNumber(wire.SpendCapMonthUsd)
	self.HasByteCapDayGib, self.ByteCapDayGib = agentKeyNumber(wire.ByteCapDayGib)
	self.HasByteCapMonthGib, self.ByteCapMonthGib = agentKeyNumber(wire.ByteCapMonthGib)
	self.HasPaymentCapUsd, self.PaymentCapUsd = agentKeyNumber(wire.PaymentCapUsd)
	return nil
}

// A key's policy as the server keeps it (server AgentKeyPolicy): in the
// listing (PublicAccountApiKey.Agent), in a creation's answer, and in a policy
// update's answer. Amounts are in nano USD (NanoCentsToUsd) and transfer in
// bytes. A cap whose flag is clear is no cap.
type AgentKeyPolicy struct {
	ApiKeyId                *Id   `json:"api_key_id"`
	HasSpendCapDayNanoUsd   bool  `json:"-"`
	SpendCapDayNanoUsd      int64 `json:"spend_cap_day_nano_usd,omitempty"`
	HasSpendCapMonthNanoUsd bool  `json:"-"`
	SpendCapMonthNanoUsd    int64 `json:"spend_cap_month_nano_usd,omitempty"`
	HasByteCapDay           bool  `json:"-"`
	ByteCapDay              int64 `json:"byte_cap_day,omitempty"`
	HasByteCapMonth         bool  `json:"-"`
	ByteCapMonth            int64 `json:"byte_cap_month,omitempty"`
	// empty is any location
	Locations *StringList `json:"locations,omitempty"`
	// nil never expires
	ExpireTime *Time `json:"expire_time,omitempty"`
	// when the key was revoked: it signs in nowhere since. Nil while it is
	// not.
	RevokeTime           *Time `json:"revoke_time,omitempty"`
	HasPaymentCapNanoUsd bool  `json:"-"`
	PaymentCapNanoUsd    int64 `json:"payment_cap_nano_usd,omitempty"`
	UpdateTime           *Time `json:"update_time"`
}

// AgentKeyPolicy as the server writes it.
type agentKeyPolicyWire struct {
	ApiKeyId             *Id         `json:"api_key_id"`
	SpendCapDayNanoUsd   *int64      `json:"spend_cap_day_nano_usd,omitempty"`
	SpendCapMonthNanoUsd *int64      `json:"spend_cap_month_nano_usd,omitempty"`
	ByteCapDay           *int64      `json:"byte_cap_day,omitempty"`
	ByteCapMonth         *int64      `json:"byte_cap_month,omitempty"`
	Locations            *StringList `json:"locations,omitempty"`
	ExpireTime           *Time       `json:"expire_time,omitempty"`
	RevokeTime           *Time       `json:"revoke_time,omitempty"`
	PaymentCapNanoUsd    *int64      `json:"payment_cap_nano_usd,omitempty"`
	UpdateTime           *Time       `json:"update_time"`
}

// The server's json: each cap present exactly when its flag is set.
func (self AgentKeyPolicy) MarshalJSON() ([]byte, error) {
	return json.Marshal(&agentKeyPolicyWire{
		ApiKeyId:             self.ApiKeyId,
		SpendCapDayNanoUsd:   agentKeyWireNumber(self.HasSpendCapDayNanoUsd, self.SpendCapDayNanoUsd),
		SpendCapMonthNanoUsd: agentKeyWireNumber(self.HasSpendCapMonthNanoUsd, self.SpendCapMonthNanoUsd),
		ByteCapDay:           agentKeyWireNumber(self.HasByteCapDay, self.ByteCapDay),
		ByteCapMonth:         agentKeyWireNumber(self.HasByteCapMonth, self.ByteCapMonth),
		Locations:            self.Locations,
		ExpireTime:           self.ExpireTime,
		RevokeTime:           self.RevokeTime,
		PaymentCapNanoUsd:    agentKeyWireNumber(self.HasPaymentCapNanoUsd, self.PaymentCapNanoUsd),
		UpdateTime:           self.UpdateTime,
	})
}

// A cap present sets its flag.
func (self *AgentKeyPolicy) UnmarshalJSON(data []byte) error {
	var wire agentKeyPolicyWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*self = AgentKeyPolicy{
		ApiKeyId:   wire.ApiKeyId,
		Locations:  wire.Locations,
		ExpireTime: wire.ExpireTime,
		RevokeTime: wire.RevokeTime,
		UpdateTime: wire.UpdateTime,
	}
	self.HasSpendCapDayNanoUsd, self.SpendCapDayNanoUsd = agentKeyNumber(wire.SpendCapDayNanoUsd)
	self.HasSpendCapMonthNanoUsd, self.SpendCapMonthNanoUsd = agentKeyNumber(wire.SpendCapMonthNanoUsd)
	self.HasByteCapDay, self.ByteCapDay = agentKeyNumber(wire.ByteCapDay)
	self.HasByteCapMonth, self.ByteCapMonth = agentKeyNumber(wire.ByteCapMonth)
	self.HasPaymentCapNanoUsd, self.PaymentCapNanoUsd = agentKeyNumber(wire.PaymentCapNanoUsd)
	return nil
}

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
