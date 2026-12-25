//go:build !sidecar_page

package sdk

// Agent keys (server model/agent_key_model.go and model/agent_usage_model.go;
// connect api/bringyour.yml). An agent key is a network API key (`urn_`) with
// a policy: spend caps in USD and transfer caps in GiB, for a UTC day and a
// month; the locations its proxies may use; its expiry; its own x402 payment
// cap; and its one-switch revoke. A key without a policy is an API key as
// before. A key becomes an agent key when it is created with a policy
// (CreateApiKeyArgs.Agent), and SetApiKeyPolicy replaces the policy later.
//
// The policy is here, in every build: a key's creation and the listing carry
// one (CreateApiKeyArgs.Agent, CreateApiKeyResult.Agent,
// PublicAccountApiKey.Agent). The calls that revoke a key, set its policy and
// read its usage are the apps' (api_agent_key_calls.go), which the iOS
// network extension's binding (ios_extension) leaves out.
//
// gomobile binds no pointer to a number, so each optional number is a value
// with a Has flag beside it. The json is the server's: the json tag names the
// wire field, and the number is on the wire exactly when its flag is set, a
// cap of 0 included.

import (
	"encoding/json"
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
