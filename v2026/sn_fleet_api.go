//go:build !ios_extension && !js

package sdk

// The server's side of claiming a Top 200 spot with one tap (apple BTEASY.md,
// "Claiming a Top 200 spot"): the wire shapes and calls behind SnFleetDevice
// (sn_fleet_device.go) and SnFleetClaim (sn_fleet_claim.go). Apps use those two
// rather than these calls.
//
// Every answer is checked before anything is signed from it. The server chooses
// devices and carries messages. It decides nothing a device or a key signs.

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/urnetwork/connect/v2026"
)

// A text and a wallet's signature over it.
type snFleetSignedMessage struct {
	Message string `json:"message"`
	// 0x hex, 64 bytes
	Signature string `json:"signature"`
}

// What the server asks of a device (GET /sn/fleet/device). Everything but
// BindingOpen and NextCheckSeconds is usually empty: most devices aren't chosen.
type snFleetDeviceWork struct {
	BindingOpen bool `json:"binding_open"`
	// the server's choice of when to ask again, which the device clamps
	NextCheckSeconds int64 `json:"next_check_seconds"`
	// the network's newest consent, sent when the device asked for it
	Consent *snFleetSignedMessage `json:"consent,omitempty"`
	// the coldkey's authorization of the hotkey named in the binding
	Authorization *snFleetSignedMessage `json:"authorization,omitempty"`
	// the binding to sign, as json, with the hotkey's signature over its digest
	BindingJson     string `json:"binding_json,omitempty"`
	HotkeySignature string `json:"hotkey_signature,omitempty"`
	// this device left, and its revocation never reached the chain while its binding
	// still runs: leave once more
	LeaveAgain bool `json:"leave_again,omitempty"`
}

// What a device says of itself when it asks for work. The pins are 0x hex, "" for one
// it hasn't: the server doesn't choose a device whose pins differ from the
// authorization, since it would refuse.
type snFleetDeviceWorkArgs struct {
	// the first sight of the network's consent, or the first after a person reset the
	// device. The server takes it as coming back from a leave
	NeedConsent bool
	Coldkey     string
	Hotkey      string
}

// A device's answer to a binding: its signature, or why it refused.
type snFleetDeviceSignatureArgs struct {
	Digest          string `json:"digest"`
	ClientSignature string `json:"client_signature,omitempty"`
	Refusal         string `json:"refusal,omitempty"`
}

type snFleetDeviceSignatureResult struct {
	Accepted bool     `json:"accepted"`
	Error    *SnError `json:"error,omitempty"`
}

// The device's newest binding on chain, for leaving (GET /sn/fleet/device/binding).
type snFleetDeviceBinding struct {
	Bound          bool   `json:"bound"`
	ChainId        int64  `json:"chain_id"`
	Netuid         int64  `json:"netuid"`
	Coordinator    string `json:"coordinator"`
	Generation     int64  `json:"generation"`
	ValidFromEpoch int64  `json:"valid_from_epoch"`
	ValidToEpoch   int64  `json:"valid_to_epoch"`
	CurrentEpoch   int64  `json:"current_epoch"`
}

type snFleetDeviceLeaveArgs struct {
	Generation      int64  `json:"generation"`
	EffectiveEpoch  int64  `json:"effective_epoch"`
	ClientSignature string `json:"client_signature,omitempty"`
}

// How a Leave went. The server sends the revocation through its relay.
type snFleetDeviceLeaveResult struct {
	Left bool `json:"left"`
	// the first epoch the device is back in the pool; 0 when it was never bound
	EffectiveEpoch int64 `json:"effective_epoch"`
	// the epoch moved on before the request arrived: sign again for this one
	CurrentEpoch int64    `json:"current_epoch"`
	Error        *SnError `json:"error,omitempty"`
}

// One binding for the key holder's device to sign with the hotkey.
type snFleetHotkeyWork struct {
	BindingJson string `json:"binding_json"`
}

// The network's manifest in its newest generation.
type snFleetManifestState struct {
	Generation int64 `json:"generation"`
	// the exact canonical bytes the hotkey publishes the hash of
	Manifest string `json:"manifest"`
	// the coordinator has mirrored this manifest's commitment
	Mirrored bool `json:"mirrored"`
}

// How many of the network's devices are where.
type snFleetDeviceCounts struct {
	// the server chose these, one per IP prefix, up to the per-fleet share
	Chosen int64 `json:"chosen"`
	// chosen devices that signed, or that are bound already
	Ready int64 `json:"ready"`
	// chosen devices bound on chain, including those starting next epoch
	Bound int64 `json:"bound"`
	// chosen devices that refused; the next batch replaces them
	Refused int64 `json:"refused"`
	// the network's online providers that haven't asked for work: an older
	// release, or auto-signing turned off
	StillToUpdate int64 `json:"still_to_update"`
	// the network's devices that asked for work lately and could be chosen, 0 from a
	// server that doesn't say
	Checked int64 `json:"checked"`
}

// A top-up the server sent, or why there can't be one.
type snFleetTopUp struct {
	// the network has had its one top-up
	Used bool `json:"used"`
	// a request now would be accepted, given the funded key and the board's prompt
	Available bool  `json:"available"`
	AmountRao int64 `json:"amount_rao"`
	// sent and final on chain
	Landed bool `json:"landed"`
}

// The network's claim as the server sees it (GET /sn/fleet/claim).
type snFleetClaimStatus struct {
	BindingOpen bool `json:"binding_open"`
	// the board prompts this network to claim a spot
	ClaimPrompt bool `json:"claim_prompt"`
	// the newest consent's coldkey, "" without a consent
	ConsentColdkey string `json:"consent_coldkey"`
	ChainId        int64  `json:"chain_id"`
	Netuid         int64  `json:"netuid"`
	Coordinator    string `json:"coordinator"`
	// the authorization the server holds, "" without one
	AuthorizationMessage string `json:"authorization_message"`
	// the server's newest census of the hotkey's UID
	Registered bool  `json:"registered"`
	Uid        int64 `json:"uid"`
	// the settlement epoch, and when the next one starts
	CurrentEpoch        int64 `json:"current_epoch"`
	CurrentBlock        int64 `json:"current_block"`
	NextEpochStartBlock int64 `json:"next_epoch_start_block"`
	// a registration here keeps the new UID immune until its binding starts,
	// and leaves time to bind before that epoch
	RegisterAfterBlock  int64 `json:"register_after_block"`
	RegisterBeforeBlock int64 `json:"register_before_block"`
	// nobody could fill a spot: no device can be chosen, and each has had its turn to ask
	// since the authorization. Counts.Checked says it for the moment of registering. nil
	// from a server of the release before, which doesn't say
	NoDevice *bool `json:"no_device"`
	// the newest generation, nil before the first
	Manifest *snFleetManifestState `json:"manifest,omitempty"`
	// the bindings waiting for the hotkey's signature
	HotkeyWork []*snFleetHotkeyWork `json:"hotkey_work,omitempty"`
	Counts     snFleetDeviceCounts  `json:"counts"`
	TopUp      snFleetTopUp         `json:"top_up"`
}

type snFleetAuthorizationArgs struct {
	Message   string `json:"message"`
	Signature string `json:"signature"`
}

type snFleetAuthorizationResult struct {
	Accepted bool     `json:"accepted"`
	Error    *SnError `json:"error,omitempty"`
}

// One hotkey signature, by the digest the key holder's device computed itself.
type snFleetHotkeySignature struct {
	Digest          string `json:"digest"`
	HotkeySignature string `json:"hotkey_signature"`
}

type snFleetHotkeySignaturesArgs struct {
	Signatures []*snFleetHotkeySignature `json:"signatures"`
}

type snFleetHotkeySignaturesResult struct {
	Accepted int64    `json:"accepted"`
	Error    *SnError `json:"error,omitempty"`
}

type snFleetTopUpResult struct {
	AmountRao int64    `json:"amount_rao"`
	Error     *SnError `json:"error,omitempty"`
}

// snFleetServer is what the flows need from the server. Api implements it; tests
// supply their own.
type snFleetServer interface {
	snFleetDeviceWork(ctx context.Context, args *snFleetDeviceWorkArgs) (*snFleetDeviceWork, error)
	snFleetDeviceSignature(ctx context.Context, args *snFleetDeviceSignatureArgs) (*snFleetDeviceSignatureResult, error)
	snFleetDeviceBinding(ctx context.Context) (*snFleetDeviceBinding, error)
	snFleetDeviceLeave(ctx context.Context, args *snFleetDeviceLeaveArgs) (*snFleetDeviceLeaveResult, error)
	snFleetClaimStatus(ctx context.Context) (*snFleetClaimStatus, error)
	snFleetAuthorize(ctx context.Context, args *snFleetAuthorizationArgs) (*snFleetAuthorizationResult, error)
	snFleetHotkeySignatures(ctx context.Context, args *snFleetHotkeySignaturesArgs) (*snFleetHotkeySignaturesResult, error)
	snFleetTopUp(ctx context.Context) (*snFleetTopUpResult, error)
	snFleetByJwt() string
}

func (self *Api) snFleetByJwt() string {
	return self.GetByJwt()
}

func (self *Api) snFleetDeviceWork(ctx context.Context, args *snFleetDeviceWorkArgs) (*snFleetDeviceWork, error) {
	query := url.Values{}
	if args.NeedConsent {
		query.Set("need_consent", "1")
	}
	if args.Coldkey != "" {
		query.Set("coldkey", args.Coldkey)
	}
	if args.Hotkey != "" {
		query.Set("hotkey", args.Hotkey)
	}
	requestUrl := fmt.Sprintf("%s/sn/fleet/device", self.apiUrl)
	if 0 < len(query) {
		requestUrl += "?" + query.Encode()
	}
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		requestUrl,
		self.GetByJwt(),
		&snFleetDeviceWork{},
		connect.NewNoopApiCallback[*snFleetDeviceWork](),
	)
}

func (self *Api) snFleetDeviceSignature(ctx context.Context, args *snFleetDeviceSignatureArgs) (*snFleetDeviceSignatureResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/sn/fleet/device/signature", self.apiUrl),
		args,
		self.GetByJwt(),
		&snFleetDeviceSignatureResult{},
		connect.NewNoopApiCallback[*snFleetDeviceSignatureResult](),
	)
}

func (self *Api) snFleetDeviceBinding(ctx context.Context) (*snFleetDeviceBinding, error) {
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/sn/fleet/device/binding", self.apiUrl),
		self.GetByJwt(),
		&snFleetDeviceBinding{},
		connect.NewNoopApiCallback[*snFleetDeviceBinding](),
	)
}

func (self *Api) snFleetDeviceLeave(ctx context.Context, args *snFleetDeviceLeaveArgs) (*snFleetDeviceLeaveResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/sn/fleet/device/leave", self.apiUrl),
		args,
		self.GetByJwt(),
		&snFleetDeviceLeaveResult{},
		connect.NewNoopApiCallback[*snFleetDeviceLeaveResult](),
	)
}

func (self *Api) snFleetClaimStatus(ctx context.Context) (*snFleetClaimStatus, error) {
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/sn/fleet/claim", self.apiUrl),
		self.GetByJwt(),
		&snFleetClaimStatus{},
		connect.NewNoopApiCallback[*snFleetClaimStatus](),
	)
}

// The authorization, hotkey signatures and top-up act for the whole network, so
// they take the network credential, as the consent does (apiAdminRouteAccess).
func (self *Api) snFleetAuthorize(ctx context.Context, args *snFleetAuthorizationArgs) (*snFleetAuthorizationResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/sn/fleet/authorization", self.apiUrl),
		args,
		self.GetByJwt(),
		&snFleetAuthorizationResult{},
		connect.NewNoopApiCallback[*snFleetAuthorizationResult](),
	)
}

func (self *Api) snFleetHotkeySignatures(ctx context.Context, args *snFleetHotkeySignaturesArgs) (*snFleetHotkeySignaturesResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/sn/fleet/hotkey-signatures", self.apiUrl),
		args,
		self.GetByJwt(),
		&snFleetHotkeySignaturesResult{},
		connect.NewNoopApiCallback[*snFleetHotkeySignaturesResult](),
	)
}

func (self *Api) snFleetTopUp(ctx context.Context) (*snFleetTopUpResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
		fmt.Sprintf("%s/sn/fleet/top-up", self.apiUrl),
		nil,
		self.GetByJwt(),
		&snFleetTopUpResult{},
		connect.NewNoopApiCallback[*snFleetTopUpResult](),
	)
}

// errSnFleetNoResult is a server that answered nothing where the flow needs an
// answer: treated like any failed call.
var errSnFleetNoResult = errors.New("the server returned no result")
