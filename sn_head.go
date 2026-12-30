//go:build !sidecar_page

package sdk

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk/sn/evm"
	"github.com/urnetwork/sdk/sn/protocol"
)

// Points history

// AccountEpoch is one finalized epoch of the network's points history.
type AccountEpoch struct {
	Epoch       int64   `json:"epoch"`
	StartMillis int64   `json:"start_millis"`
	EndMillis   int64   `json:"end_millis"`
	Points      float64 `json:"points"`
	// the network's share of the block in the payout artifact (0 = none).
	// The server rounds a settlement v2 epoch's share down to whole basis
	// points, so a share under one basis point is 0 beside a nonzero
	// AmountRao; FormatEpochShare shows it as "<0.01%".
	ShareBps int64 `json:"share_bps"`
	// a settlement v2 epoch's amount for the network, in rao of SN25α, from
	// the ledger. 0 for a v1 epoch, an epoch without an amount, and a server
	// that predates the field. The server sends a decimal string.
	AmountRao int64 `json:"amount_rao"`
	// leaderboard rank for the epoch when the server reports it
	Rank int64 `json:"rank,omitempty"`
	// the bytes the network served behind the epoch's points: the weekly
	// operator blocks that end in the epoch (0 from a server that predates
	// the field)
	ServedByteCount int64 `json:"served_byte_count"`
}

// Reads amount_rao as the server sends it, a decimal string (a uint256 on its
// side), or as a number. A malformed amount fails the decode, as a malformed
// field of any type does. Absent or null keeps 0.
func (self *AccountEpoch) UnmarshalJSON(data []byte) error {
	type accountEpoch AccountEpoch
	epoch := accountEpoch(*self)
	wire := struct {
		*accountEpoch
		AmountRao json.RawMessage `json:"amount_rao"`
	}{
		accountEpoch: &epoch,
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if len(wire.AmountRao) != 0 && string(wire.AmountRao) != "null" {
		if wire.AmountRao[0] == '"' {
			var text string
			if err := json.Unmarshal(wire.AmountRao, &text); err != nil {
				return fmt.Errorf("decode epoch amount_rao: %w", err)
			}
			amountRao, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				return fmt.Errorf("decode epoch amount_rao: %w", err)
			}
			epoch.AmountRao = amountRao
		} else if err := json.Unmarshal(wire.AmountRao, &epoch.AmountRao); err != nil {
			return fmt.Errorf("decode epoch amount_rao: %w", err)
		}
	}
	*self = AccountEpoch(epoch)
	return nil
}

// AccountCurrentEpoch is the open epoch, not yet finalized, and the bytes
// served so far that count toward it, by the rule of AccountEpoch.
type AccountCurrentEpoch struct {
	Epoch       int64 `json:"epoch"`
	StartMillis int64 `json:"start_millis"`
	// projected: the epoch is still open
	EndMillis       int64 `json:"end_millis"`
	ServedByteCount int64 `json:"served_byte_count"`
	// the traffic is counted through this time
	AsOfMillis int64 `json:"as_of_millis"`
}

// AccountCurrentBlock is the open weekly operator block, Sunday 00:00 UTC to
// the next, and the bytes served in it so far: a figure that grows all week.
// The block counts in Epoch once it ends, the epoch whose window holds its
// end; while that is the open epoch, these bytes are part of
// AccountCurrentEpoch's figure too.
type AccountCurrentBlock struct {
	BlockNumber     int64 `json:"block_number"`
	StartMillis     int64 `json:"start_millis"`
	EndMillis       int64 `json:"end_millis"`
	ServedByteCount int64 `json:"served_byte_count"`
	// the traffic is counted through this time
	AsOfMillis int64 `json:"as_of_millis"`
	Epoch      int64 `json:"epoch"`
}

type AccountEpochList struct {
	exportedList[*AccountEpoch]
}

func NewAccountEpochList() *AccountEpochList {
	return &AccountEpochList{
		exportedList: *newExportedList[*AccountEpoch](),
	}
}

type AccountEpochsResult struct {
	Epochs      *AccountEpochList `json:"epochs"`
	TotalPoints float64           `json:"total_points,omitempty"`
	// nil when the server reports no open epoch
	CurrentEpoch *AccountCurrentEpoch `json:"current_epoch,omitempty"`
	// nil when the server reports no open block
	CurrentBlock *AccountCurrentBlock `json:"current_block,omitempty"`
	Error        *SnError             `json:"error,omitempty"`
}

type AccountEpochsCallback connect.ApiCallback[*AccountEpochsResult]

// AccountEpochs reads the per-epoch points history (GET /account/epochs).
func (self *Api) AccountEpochs(callback AccountEpochsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/epochs", self.apiUrl),
			self.GetByJwt(),
			&AccountEpochsResult{},
			callback,
		)
	})
}

// Head spot (Top 200)

// SnHeadResult is the network's head-miner eligibility (GET /sn/head). Since
// 2026-11-17 the server calls a network eligible only while the validator can
// measure it, the claim guide's rule; InHead is the rank alone, eligible's
// meaning before. A server older than that sends no measurability: Measurable
// reads false, NotMeasurableReason "", and Eligible the rank alone.
type SnHeadResult struct {
	Eligible     bool    `json:"eligible"`
	Score        float64 `json:"score"`
	Floor        float64 `json:"floor"`
	RankEstimate int64   `json:"rank_estimate"`
	Cutoff       int64   `json:"cutoff"`
	// ranked inside the cutoff with a positive score, measurable or not
	InHead bool `json:"in_head"`
	// the validator can measure the network (the board's row)
	Measurable bool `json:"measurable"`
	// why not, as GET /sn/top/me gives it: "not_in_cohort", "shared_egress",
	// "not_providing"; "" when measurable or unknown
	NotMeasurableReason string `json:"not_measurable_reason"`
	// the board's claim prompt: measurable, inside the cutoff, not claimed yet
	ClaimPrompt bool `json:"claim_prompt"`
	// a hotkey is bound to this network's fleet
	Bound bool `json:"bound"`
	// the first epoch of a binding on record that hasn't started, and about when
	// that epoch starts; 0 and nil without one, and nil too while the server
	// doesn't know the time
	BoundFromEpoch int64  `json:"bound_from_epoch,omitempty"`
	BoundFromTime  *Time  `json:"bound_from_time,omitempty"`
	Hotkey         string `json:"hotkey,omitempty"`
	Uid            int64  `json:"uid,omitempty"`
	Rank           int64  `json:"rank,omitempty"`
	Epoch          int64  `json:"epoch"`
	// the subnet the head spot is on
	Netuid int64 `json:"netuid"`
	// "server" (estimate) or "chain" (validator consensus)
	Source string   `json:"source"`
	Error  *SnError `json:"error,omitempty"`
}

type snHeadResultJson struct {
	Eligible            bool            `json:"eligible"`
	Score               float64         `json:"score"`
	Floor               float64         `json:"floor"`
	RankEstimate        int64           `json:"rank_estimate"`
	Cutoff              int64           `json:"cutoff"`
	InHead              bool            `json:"in_head"`
	Measurable          bool            `json:"measurable"`
	NotMeasurableReason string          `json:"not_measurable_reason"`
	ClaimPrompt         bool            `json:"claim_prompt"`
	Bound               json.RawMessage `json:"bound"`
	BoundFromEpoch      int64           `json:"bound_from_epoch"`
	BoundFromTime       *Time           `json:"bound_from_time"`
	Hotkey              string          `json:"hotkey"`
	Uid                 int64           `json:"uid"`
	Rank                int64           `json:"rank"`
	Epoch               int64           `json:"epoch"`
	Netuid              int64           `json:"netuid"`
	Source              string          `json:"source"`
	Error               *SnError        `json:"error"`
}

// UnmarshalJSON accepts `bound` either as a bool or as an object
// {hotkey, uid} (the server's richer form).
func (self *SnHeadResult) UnmarshalJSON(b []byte) error {
	var j snHeadResultJson
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*self = SnHeadResult{
		Eligible:            j.Eligible,
		Score:               j.Score,
		Floor:               j.Floor,
		RankEstimate:        j.RankEstimate,
		Cutoff:              j.Cutoff,
		InHead:              j.InHead,
		Measurable:          j.Measurable,
		NotMeasurableReason: j.NotMeasurableReason,
		ClaimPrompt:         j.ClaimPrompt,
		BoundFromEpoch:      j.BoundFromEpoch,
		BoundFromTime:       j.BoundFromTime,
		Hotkey:              j.Hotkey,
		Uid:                 j.Uid,
		Rank:                j.Rank,
		Epoch:               j.Epoch,
		Netuid:              j.Netuid,
		Source:              j.Source,
		Error:               j.Error,
	}
	if len(j.Bound) > 0 && string(j.Bound) != "null" {
		var flag bool
		if err := json.Unmarshal(j.Bound, &flag); err == nil {
			self.Bound = flag
		} else {
			var bound struct {
				Hotkey string `json:"hotkey"`
				Uid    int64  `json:"uid"`
				Rank   int64  `json:"rank"`
			}
			if err := json.Unmarshal(j.Bound, &bound); err != nil {
				return err
			}
			self.Bound = bound.Hotkey != "" || bound.Uid > 0
			if self.Hotkey == "" {
				self.Hotkey = bound.Hotkey
			}
			if self.Uid == 0 {
				self.Uid = bound.Uid
			}
			if self.Rank == 0 {
				self.Rank = bound.Rank
			}
		}
	}
	return nil
}

type SnHeadCallback connect.ApiCallback[*SnHeadResult]

// SnHead reads the head-spot eligibility (GET /sn/head).
func (self *Api) SnHead(callback SnHeadCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/sn/head", self.apiUrl),
			self.GetByJwt(),
			&SnHeadResult{},
			callback,
		)
	})
}

// Fleet binding

// snFlexBytes accepts hex strings ("0x…" or bare), a uuid string (client
// ids) or a json array of byte values.
type snFlexBytes []byte

func (self *snFlexBytes) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if len(s) == 36 && strings.Count(s, "-") == 4 {
			id, err := ParseId(s)
			if err != nil {
				return err
			}
			raw := id.toConnectId()
			*self = append([]byte(nil), raw[:]...)
			return nil
		}
		raw, err := evm.ParseHexBytes(s)
		if err != nil {
			return err
		}
		*self = raw
		return nil
	}
	var values []int
	if err := json.Unmarshal(b, &values); err != nil {
		return err
	}
	out := make([]byte, len(values))
	for i, v := range values {
		if v < 0 || v > 255 {
			return errors.New("byte array value out of range")
		}
		out[i] = byte(v)
	}
	*self = out
	return nil
}

// snFlexUint accepts a json number or a decimal/hex string.
type snFlexUint uint64

func (self *snFlexUint) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		v, err := evm.ParseUint256(s)
		if err != nil {
			return err
		}
		if !v.IsUint64() {
			return errors.New("value overflows uint64")
		}
		*self = snFlexUint(v.Uint64())
		return nil
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return err
	}
	*self = snFlexUint(v)
	return nil
}

type snFleetBindingJson struct {
	ChainId        snFlexUint  `json:"chain_id"`
	Netuid         snFlexUint  `json:"netuid"`
	Coordinator    snFlexBytes `json:"coordinator"`
	FleetId        snFlexBytes `json:"fleet_id"`
	Hotkey         snFlexBytes `json:"hotkey"`
	ClientId       snFlexBytes `json:"client_id"`
	ClientKey      snFlexBytes `json:"client_key"`
	Generation     snFlexUint  `json:"generation"`
	ValidFromEpoch snFlexUint  `json:"valid_from_epoch"`
	ValidToEpoch   snFlexUint  `json:"valid_to_epoch"`
	CommitmentHash snFlexBytes `json:"commitment_hash"`
}

// the binding's json keys (WHITEPAPER §11.4), matching snFleetBindingJson
var snFleetBindingKeys = []string{
	"chain_id",
	"netuid",
	"coordinator",
	"fleet_id",
	"hotkey",
	"client_id",
	"client_key",
	"generation",
	"valid_from_epoch",
	"valid_to_epoch",
	"commitment_hash",
}

// snCheckFleetBindingKeys requires one json object with exactly the binding
// keys, each once and spelled exactly. encoding/json alone would take the last
// of duplicate keys, match keys case-insensitively and ignore unknown keys, so
// a pasted binding could carry e.g. both "hotkey" and "Hotkey": an app showing
// its own parse for review would show one hotkey while the device signs the
// other. Refusing those leaves one reading for every parser.
func snCheckFleetBindingKeys(bindingJson string) error {
	decoder := json.NewDecoder(strings.NewReader(bindingJson))
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("binding json: %w", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return errors.New("binding must be a json object")
	}
	seenKeys := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("binding json: %w", err)
		}
		key, ok := token.(string)
		if !ok {
			return errors.New("binding json: expected a key")
		}
		if !slices.Contains(snFleetBindingKeys, key) {
			return fmt.Errorf("binding has unknown field %q", key)
		}
		if seenKeys[key] {
			return fmt.Errorf("binding has duplicate field %q", key)
		}
		seenKeys[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("binding json: %w", err)
		}
	}
	// the closing brace, then nothing but whitespace
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("binding json: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("binding json has trailing data")
	}
	for _, key := range snFleetBindingKeys {
		if !seenKeys[key] {
			return fmt.Errorf("binding is missing field %q", key)
		}
	}
	return nil
}

// snParseFleetBinding parses and validates a binding. Values may use the flex
// forms (hex, uuid or byte-array bytes; decimal or string numbers), which all
// map to one canonical binding; keys must be exact (snCheckFleetBindingKeys).
func snParseFleetBinding(bindingJson string) (*protocol.FleetBinding, error) {
	if err := snCheckFleetBindingKeys(bindingJson); err != nil {
		return nil, err
	}
	var j snFleetBindingJson
	if err := json.Unmarshal([]byte(bindingJson), &j); err != nil {
		return nil, fmt.Errorf("binding json: %w", err)
	}
	if j.Netuid > 0xffff {
		return nil, errors.New("netuid out of range")
	}
	b := &protocol.FleetBinding{
		ChainID:        uint64(j.ChainId),
		Netuid:         uint16(j.Netuid),
		Generation:     uint64(j.Generation),
		ValidFromEpoch: uint64(j.ValidFromEpoch),
		ValidToEpoch:   uint64(j.ValidToEpoch),
	}
	fill := func(name string, dst []byte, src snFlexBytes) error {
		if len(src) != len(dst) {
			return fmt.Errorf("binding %s must be %d bytes, got %d", name, len(dst), len(src))
		}
		copy(dst, src)
		return nil
	}
	if err := fill("coordinator", b.Coordinator[:], j.Coordinator); err != nil {
		return nil, err
	}
	if err := fill("fleet_id", b.FleetID[:], j.FleetId); err != nil {
		return nil, err
	}
	if err := fill("hotkey", b.Hotkey[:], j.Hotkey); err != nil {
		return nil, err
	}
	if err := fill("client_id", b.ClientID[:], j.ClientId); err != nil {
		return nil, err
	}
	if err := fill("client_key", b.ClientKey[:], j.ClientKey); err != nil {
		return nil, err
	}
	if err := fill("commitment_hash", b.CommitmentHash[:], j.CommitmentHash); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return b, nil
}

// SnFleetBindingDigest returns the keccak256 digest (0x hex) a binding is
// signed over, for hosts that verify or display it.
func SnFleetBindingDigest(bindingJson string) (string, error) {
	b, err := snParseFleetBinding(bindingJson)
	if err != nil {
		return "", err
	}
	digest, err := b.Digest()
	if err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(digest[:]), nil
}

func (self *snDevice) snClientPrivateKey() (ed25519.PrivateKey, error) {
	if self.clientKeySeed == nil {
		return nil, errors.New("client key unavailable")
	}
	seed := self.clientKeySeed()
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("client key unavailable")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// GetSnClientKey returns this device's Ed25519 client public key (0x hex),
// the `client_key` the server puts in a fleet binding for this client.
func (self *snDevice) GetSnClientKey() string {
	key, err := self.snClientPrivateKey()
	if err != nil {
		return ""
	}
	return "0x" + hex.EncodeToString(key.Public().(ed25519.PublicKey))
}

// SignSnFleetBinding signs a fleet binding (json, fields per WHITEPAPER
// §11.4: chain_id, netuid, coordinator, fleet_id, hotkey, client_id,
// client_key, generation, valid_from_epoch, valid_to_epoch,
// commitment_hash) with this device's client key. The binding must name
// this client and its key: apps sign a pasted binding, and a binding for
// another key must never get this device's signature. Only the canonical
// binding digest is signed, never the given bytes. This runs in the process
// that holds the key (DeviceLocal; DeviceRemote forwards the json over rpc).
// Returns the 64-byte signature as 0x hex.
func (self *snDevice) SignSnFleetBinding(bindingJson string) (string, error) {
	b, err := snParseFleetBinding(bindingJson)
	if err != nil {
		return "", err
	}
	if b.ClientID != [16]byte(self.clientId) {
		return "", errors.New("binding client_id is not this device")
	}
	key, err := self.snClientPrivateKey()
	if err != nil {
		return "", err
	}
	// protocol SignClient checks this too; refuse here first so the check
	// does not depend on that layer
	if !bytes.Equal(b.ClientKey[:], key.Public().(ed25519.PublicKey)) {
		return "", errors.New("binding client_key is not this device's client key")
	}
	signature, err := b.SignClient(key)
	if err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(signature), nil
}

// snFleetRevokeJson is the wire form of a revocation a device is asked to sign.
type snFleetRevokeJson struct {
	ChainId        snFlexUint  `json:"chain_id"`
	Netuid         snFlexUint  `json:"netuid"`
	Coordinator    snFlexBytes `json:"coordinator"`
	ClientId       snFlexBytes `json:"client_id"`
	Generation     snFlexUint  `json:"generation"`
	EffectiveEpoch snFlexUint  `json:"effective_epoch"`
}

// SignSnFleetRevoke signs a revocation of this client's own fleet binding (json:
// chain_id, netuid, coordinator, client_id, generation, effective_epoch) with this
// device's client key, for Leave. The coordinator needs nothing else, so any device
// can leave by itself. Only the canonical digest is signed, and only for this
// client's id. Returns the 64-byte signature as 0x hex.
func (self *snDevice) SignSnFleetRevoke(revokeJson string) (string, error) {
	decoder := json.NewDecoder(strings.NewReader(revokeJson))
	decoder.DisallowUnknownFields()
	var j snFleetRevokeJson
	if err := decoder.Decode(&j); err != nil {
		return "", fmt.Errorf("revoke json: %w", err)
	}
	if j.Netuid > 0xffff || len(j.Coordinator) != 20 || len(j.ClientId) != 16 {
		return "", errors.New("revoke json has a malformed netuid, coordinator or client_id")
	}
	revoke := protocol.FleetRevoke{
		ChainID:        uint64(j.ChainId),
		Netuid:         uint16(j.Netuid),
		Coordinator:    [20]byte(j.Coordinator),
		ClientID:       [16]byte(j.ClientId),
		Generation:     uint64(j.Generation),
		EffectiveEpoch: uint64(j.EffectiveEpoch),
	}
	if revoke.ClientID != [16]byte(self.clientId) {
		return "", errors.New("revoke client_id is not this device")
	}
	key, err := self.snClientPrivateKey()
	if err != nil {
		return "", err
	}
	signature, err := revoke.SignClient(key)
	if err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(signature), nil
}
