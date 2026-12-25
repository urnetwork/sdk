//go:build !ios_extension && !js

package sdk

// Claiming a Top 200 spot from one tap, on the device that holds the network's
// keys (apple BTEASY.md, "The flow, from one tap"). Every platform runs this code.
// Apps own only the secret store, the wallet transports and the screens.
//
// Tap starts or resumes the whole flow. Advance does what needs no tap: publishing
// a commitment and signing bindings, both free, which is all renewing and adding
// devices take. Advance also finishes a first claim the user already tapped, since
// that claim can wait days for its window to register in, and one tap means one tap.
// A UID lost after that takes a new tap, as it spends again.
//
// Every step belongs to the network it started for. The session is read first, and
// again before each thing that signs, spends or saves, so a sign-out or another
// network's sign-in in the middle stops the step there.
//
// The hotkey lives on this device, so what only it can do waits for the app to run. The
// states Tap and Advance return name when the claim can next go on with this device
// (RemindAtMillis), and the app keeps one local notification for that moment, so a miner
// who tapped and closed the app comes back in time (owner, 2026-11-04).
//
// Nothing here keeps state of its own between calls. It reads the server and the
// chain and does the next thing, so a crash, a lost phone connection or a second
// call all resume in the same place.
//
//	Step                                  Who signs           Needs a tap
//	create the hotkey                     nobody              yes
//	authorize the hotkey                  the coldkey         yes
//	convert alpha, or ask for the top-up  the coldkey         the first one
//	register the hotkey                   the coldkey         the first one
//	publish the manifest's commitment     the hotkey          no
//	sign each device's binding            the hotkey          no
//
// The server chooses the devices and builds the manifest, and the coordinator's
// oracle mirrors the commitment. The server hands this code a manifest and
// bindings, and this code never signs what it was handed: it reads them, recomputes
// the digest and commitment itself, and signs only one fixed shape, so a compromised
// server can't get anything else signed. It can only ask for a binding of a device
// in a manifest it names. Every chain write builds one fixed call from typed values.
//
// A network whose coldkey is in a wallet stops at two points, a message and a
// transaction, each once (question 17). After that the flow is the same.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026/sn/evm"
	"github.com/urnetwork/sdk/v2026/sn/protocol"
	"github.com/urnetwork/sdk/v2026/sn/ss58"
)

// Where a claim stands, in SnFleetClaimState.Stage.
const (
	// binding isn't open on mainnet yet
	SnFleetClaimStageClosed = "closed"
	// the network has no payout consent: set up payouts first
	SnFleetClaimStageNoConsent = "no_consent"
	// the board doesn't prompt this network to claim (claim_prompt: measurable,
	// inside the cutoff, not claimed yet), so no claim starts and no burn is spent
	// until it does: the claim guide's rule (owner decision 2026-11-17)
	SnFleetClaimStageNotPrompted = "not_prompted"
	// nothing started, and starting takes a tap
	SnFleetClaimStageNeedsTap = "needs_tap"
	// the fleet's hotkey is on another device of this network, so this one can't
	// renew or add devices
	SnFleetClaimStageHotkeyElsewhere = "hotkey_elsewhere"
	// the wallet must sign WalletMessage; then SubmitWalletAuthorization
	SnFleetClaimStageNeedsWalletAuthorization = "needs_wallet_authorization"
	// registering now would leave the new UID exposed before its binding starts;
	// the flow resumes at RegisterAfterBlock
	SnFleetClaimStageWaitingRegisterWindow = "waiting_register_window"
	// the live burn spiked; it halves about every 72 minutes
	SnFleetClaimStageWaitingBurn = "waiting_burn"
	// the top-up was sent and hasn't landed yet
	SnFleetClaimStageWaitingTopUp = "waiting_top_up"
	// alpha is being converted to pay the burn
	SnFleetClaimStageConverting = "converting"
	// too little to register, too little alpha to convert, and no top-up to ask for
	SnFleetClaimStageNeedsFunds = "needs_funds"
	// no device of the network has asked for work lately, so nobody could fill the spot
	// and nothing is spent on it: a device has to be online with a release that signs
	SnFleetClaimStageNeedsDevice = "needs_device"
	// the wallet must register HotkeyAddress on Netuid, within BurnLimitRao
	SnFleetClaimStageNeedsWalletRegistration = "needs_wallet_registration"
	// the registration was sent and isn't on chain yet
	SnFleetClaimStageRegistering = "registering"
	// the server is choosing the devices
	SnFleetClaimStageChoosingDevices = "choosing_devices"
	// the commitment is published, and the oracle hasn't mirrored it yet
	SnFleetClaimStageWaitingMirror = "waiting_mirror"
	// chosen devices haven't signed yet
	SnFleetClaimStageWaitingDevices = "waiting_devices"
	// every chosen device is bound
	SnFleetClaimStageBound = "bound"
	// see ErrorCode
	SnFleetClaimStageFailed = "failed"
)

// Stable codes in SnFleetClaimState.ErrorCode, for localization.
const (
	// the app's secret store failed, so nothing was signed
	SnFleetClaimErrorSecretStore = "secret_store_failed"
	// this device has no secret store at all (BittensorLocalKeyStoreAbsent), so it
	// can't hold a spot's key and trying again won't help
	SnFleetClaimErrorSecretStoreAbsent = "secret_store_absent"
	// the session ended, or another network signed in, during the step
	SnFleetClaimErrorSessionChanged = "session_changed"
	// a server call failed; try again
	SnFleetClaimErrorServer = "server_unavailable"
	// a chain read or write failed; try again
	SnFleetClaimErrorChain = "chain_unavailable"
	// the server refused the authorization
	SnFleetClaimErrorAuthorizationRefused = "authorization_refused"
	// the wallet's signature isn't over this network's authorization by its coldkey
	SnFleetClaimErrorWalletSignature = "wallet_signature_invalid"
	// what the server sent can't be signed, so nothing was
	SnFleetClaimErrorBadManifest = "bad_manifest"
	SnFleetClaimErrorBadBinding  = "bad_binding"
	// the server refused the top-up
	SnFleetClaimErrorTopUpRefused = "top_up_refused"
	// the subnet takes no registrations now; nothing was sent
	SnFleetClaimErrorRegistrationClosed = "registration_closed"
	// the fleet hotkey is another coldkey's, as after the payout wallet changed
	SnFleetClaimErrorHotkeyOwnedElsewhere = "hotkey_owned_elsewhere"
)

// Why a claim takes a tap, in SnFleetClaimState.TapReason with
// SnFleetClaimStageNeedsTap.
const (
	// the network's first claim
	SnFleetClaimTapReasonFirst = "first"
	// the hotkey was registered and lost its UID, so claiming again pays the burn again
	SnFleetClaimTapReasonAgain = "again"
	// the network's coldkey changed, and the new one hasn't authorized the hotkey
	SnFleetClaimTapReasonNewKey = "new_key"
	// the only sale that pays for registering takes all the SN25α on the key, and
	// there's no top-up to ask for. The state names the amounts, and nothing is sold
	// without a tap that saw them
	SnFleetClaimTapReasonConvertAll = "convert_all"
)

const (
	// A burn above this waits. The floor is 0.0005 TAO, each registration multiplies
	// it by 1.26, and it halves every 360 blocks, so a higher one means a wave of
	// registrations that passes within hours. The server caps a top-up at the same
	// amount.
	SnFleetClaimMaxBurnRao int64 = protocol.FleetClaimMaxBurnRao

	// where the burn always falls back to
	snFleetClaimBurnFloorRao uint64 = 500_000

	// a sale of everything may take this part more than the tap saw: the key goes on
	// earning in between
	snFleetClaimConvertAllGrowth = 100

	// a transaction can wait its whole era to land, and then for finality
	snFleetClaimStepTimeout = 20 * time.Minute

	snFleetClaimRetryShort = 2 * 60
	snFleetClaimRetryLong  = 30 * 60
)

// When the one Top 200 notification comes (SnFleetClaimState.RemindAtMillis). A wait on
// the chain, a top-up or a conversion landing or a burn spike passing, takes minutes to
// about an hour. The server chooses a network's devices once they have had 12 hours to
// ask after the authorization (server controller/sn_fleet_auto.go, snFleetAutoSettle).
// Either way the notification comes no later than the lead before the step's deadline
// while that is still ahead: the register window's end before registering, and the next
// epoch's start after it, since bindings signed later start an epoch late.
const (
	snFleetClaimRemindSoon        = time.Hour
	snFleetClaimRemindAfterServer = 12 * time.Hour
	snFleetClaimRemindLead        = 6 * time.Hour
)

// SnFleetClaimStore is the app's secret store. It holds what must never reach the
// server, a log, a file or the tunnel extension, keyed by network id, and survives
// logout the way the recovery phrase does.
type SnFleetClaimStore interface {
	// the network's fleet hotkey seed as hex, "" when there's none. On a read
	// failure, any other text: it fails to parse and stops the flow, where a ""
	// would make a new hotkey. BittensorLocalKeyStoreAbsent on a device with no
	// secret store.
	LoadSnFleetHotkeySeed(networkId string) string
	// true once written and read back
	SaveSnFleetHotkeySeed(networkId string, seedHex string) bool
	// the recovery phrase of the network's key on this device, "" when a wallet
	// holds the coldkey or the key was deleted
	LoadSnFleetColdkeyPhrase(networkId string) string
}

// Where a claim stands, for the card.
type SnFleetClaimState struct {
	Stage string `json:"stage"`
	// with SnFleetClaimStageNeedsTap, one of the SnFleetClaimTapReason codes
	TapReason    string `json:"tap_reason,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	// ask again after this long when not 0
	RetryAfterSeconds int64 `json:"retry_after_seconds,omitempty"`
	// the board prompts this network to claim
	ClaimPrompt    bool   `json:"claim_prompt"`
	ColdkeyAddress string `json:"coldkey_address,omitempty"`
	HotkeyAddress  string `json:"hotkey_address,omitempty"`
	Netuid         int64  `json:"netuid,omitempty"`
	Registered     bool   `json:"registered"`
	Uid            int64  `json:"uid,omitempty"`
	// with SnFleetClaimStageNeedsWalletAuthorization, the exact text to sign
	WalletMessage string `json:"wallet_message,omitempty"`
	// with SnFleetClaimStageNeedsWalletRegistration, the most the burn may be
	BurnLimitRao int64 `json:"burn_limit_rao,omitempty"`
	// what registering takes now, the burn and its fee, once the pass read it
	RegisterCostRao int64 `json:"register_cost_rao,omitempty"`
	// with SnFleetClaimStageNeedsFunds, the TAO the key is short of, with room for
	// the burn to go up once before it arrives
	FundsNeededRao int64 `json:"funds_needed_rao,omitempty"`
	// with SnFleetClaimTapReasonConvertAll, the SN25α the sale takes, all there is on
	// the key, and about the TAO it pays
	ConvertAllAlphaRao int64 `json:"convert_all_alpha_rao,omitempty"`
	ConvertAllTaoRao   int64 `json:"convert_all_tao_rao,omitempty"`
	RegisterAfterBlock int64 `json:"register_after_block,omitempty"`
	CurrentEpoch       int64 `json:"current_epoch,omitempty"`
	// the server chose these, one per IP prefix, up to the per-fleet share
	Chosen int64 `json:"chosen"`
	// chosen devices that signed, or are bound already
	Ready int64 `json:"ready"`
	// chosen devices bound on chain, including those starting next epoch
	Bound int64 `json:"bound"`
	// chosen devices that refused; the next batch replaces them
	Refused int64 `json:"refused"`
	// the network's online providers on an older release or with signing off
	StillToUpdate int64 `json:"still_to_update"`
	// the network's devices that asked for work lately and could be chosen
	Checked int64 `json:"checked"`
	// the network has had its one top-up
	TopUpUsed bool `json:"top_up_used"`
	// the id of the string every Top 200 screen shows (sn_fleet_disclaimer.go)
	FundsDisclaimer string `json:"funds_disclaimer"`
	// The one Top 200 notification (owner, 2026-11-04). The hotkey is on this device, so
	// registering, publishing the commitment and signing bindings wait for the app. When
	// this isn't 0, the app keeps one local notification for this moment, unix
	// milliseconds, in place of any it posted, so a miner who tapped and closed the app
	// comes back when the claim can go on with this device. At 0 it takes back the one
	// posted. Tap, Advance and SubmitWalletAuthorization say; Refresh only reads, can't
	// tell a tapped claim waiting to register from one never tapped, and leaves it 0, so
	// an app takes the notification from the other three.
	RemindAtMillis int64 `json:"remind_at_millis,omitempty"`

	// a key of this claim is on this device, for the disclaimer, once the step looked
	keyOnDevice bool
	keyKnown    bool
	// which of the two it is: the network's coldkey, and the claim's hotkey
	coldkeyOnDevice bool
	hotkeyOnDevice  bool
	// this pass saw its registration in a finalized block
	registeredNow bool
	// where the chain's blocks stand, for RemindAtMillis
	schedule snFleetClaimSchedule
}

// The blocks the server named, and the chain's own head where the pass read it, for
// RemindAtMillis.
type snFleetClaimSchedule struct {
	CurrentBlock        int64
	RegisterAfterBlock  int64
	RegisterBeforeBlock int64
	NextEpochStartBlock int64
}

// When block comes, unix milliseconds, at the chain's 12 seconds a block; 0 when either
// block isn't known.
func (self snFleetClaimSchedule) blockMillis(block int64, nowMillis int64) int64 {
	if self.CurrentBlock <= 0 || block <= 0 {
		return 0
	}
	return nowMillis + (block-self.CurrentBlock)*snBlockSeconds*1000
}

type SnFleetClaimCallback connect.ApiCallback[*SnFleetClaimState]

// What paying for a registration takes right now, read together.
type snFleetBurnPlan struct {
	BurnRao uint64
	FeeRao  uint64
	// the key holds the burn and fee and would keep its deposit
	Covered bool
	// the TAO it is short of when it doesn't
	ShortRao uint64
	// a sale of SN25α that pays for it, nil when none can. A sale has to pay the
	// runtime's minimum, so a key with little alpha can't convert just the burn.
	Convert *BittensorConvertEstimateResult
}

// Whether the plan's sale takes everything on the key: the chain sells what a sale
// leaves when that is worth too little to keep.
func (self *snFleetBurnPlan) convertsAll() bool {
	return self.Convert != nil && self.Convert.takesAll
}

// Whether waiting for the burn to fall back to its floor is enough to pay for it.
func (self *snFleetBurnPlan) coveredAtFloor() bool {
	return self.ShortRao <= self.BurnRao-min(self.BurnRao, snFleetClaimBurnFloorRao)
}

// snFleetClaimChain is what the flow needs from the chain. Each write builds one
// fixed call from typed values: nothing here can sign a call the server chose.
type snFleetClaimChain interface {
	Block(ctx context.Context) (uint64, error)
	HotkeyUid(ctx context.Context, netuid uint16, hotkey [32]byte) (uid int64, registered bool, err error)
	// a coldkey owns the hotkey, which its first registration makes true for good
	HotkeyOwned(ctx context.Context, hotkey [32]byte) (owned bool, err error)
	BurnPlan(ctx context.Context, coldkey [32]byte) (*snFleetBurnPlan, error)
	// the hotkey's published fleet commitment
	FleetCommitment(ctx context.Context, netuid uint16, hotkey [32]byte) (hash [32]byte, found bool, err error)
	// the plan's sale, with its price limit, to the key that signs
	ConvertForBurn(ctx context.Context, coldkeyPhrase string, plan *snFleetBurnPlan) error
	// register_limit, signed by the coldkey
	RegisterLimit(ctx context.Context, coldkeyPhrase string, netuid uint16, hotkey [32]byte, limitRao uint64) error
	// set_commitment of the tagged fleet format, signed by the hotkey
	SetFleetCommitment(ctx context.Context, hotkeySeed [32]byte, netuid uint16, hash [32]byte) error
}

// snFleetClaimColdkey is a recovery phrase's two operations.
type snFleetClaimColdkey interface {
	Address(phrase string) (string, error)
	SignMessage(phrase string, message string) (string, error)
}

// SnFleetClaim is the flow for one network. Safe for concurrent use: one step runs
// at a time.
type SnFleetClaim struct {
	server  snFleetServer
	store   SnFleetClaimStore
	chain   snFleetClaimChain
	coldkey snFleetClaimColdkey
	random  func(out []byte) error
	now     func() time.Time
	// the only network this claim acts for, any session's when nil
	networkId *connect.Id
	// hears a pass start something that takes a while: a conversion or a registration
	progress func(state *SnFleetClaimState)

	// one step at a time, which can be the whole of a transaction. Nothing a screen
	// waits for takes it.
	stateLock sync.Mutex
}

// NewSnFleetClaim is the flow on this device, using its api, the chain settings and
// the app's store.
func NewSnFleetClaim(api *Api, settings *SnChainSettings, store SnFleetClaimStore) *SnFleetClaim {
	return newSnFleetClaim(api, store, newSnFleetClaimEngineChain(settings), snFleetClaimLocalColdkey{})
}

func newSnFleetClaim(server snFleetServer, store SnFleetClaimStore, chain snFleetClaimChain, coldkey snFleetClaimColdkey) *SnFleetClaim {
	return &SnFleetClaim{
		server:  server,
		store:   store,
		chain:   chain,
		coldkey: coldkey,
		random: func(out []byte) error {
			_, err := rand.Read(out)
			return err
		},
		now: time.Now,
	}
}

// The next thing to report. Lets a step say "stop here".
func snFleetClaimFail(state *SnFleetClaimState, code string, message string) *SnFleetClaimState {
	state.Stage = SnFleetClaimStageFailed
	state.ErrorCode = code
	state.ErrorMessage = message
	state.RetryAfterSeconds = snFleetClaimRetryLong
	return state
}

// Tap starts or resumes the whole claim, with leave to spend: one authorization,
// one conversion or top-up, one registration.
func (self *SnFleetClaim) Tap(callback SnFleetClaimCallback) {
	self.run(callback, func(ctx context.Context) *SnFleetClaimState { return self.TapSync(ctx) })
}

// Advance does what needs no tap, whenever the app is running: publishing and
// signing, so renewing and adding devices just happen. It spends only to finish a
// first claim that was already tapped.
func (self *SnFleetClaim) Advance(callback SnFleetClaimCallback) {
	self.run(callback, func(ctx context.Context) *SnFleetClaimState { return self.AdvanceSync(ctx) })
}

// Refresh reads where the claim stands, and signs and sends nothing.
func (self *SnFleetClaim) Refresh(callback SnFleetClaimCallback) {
	self.run(callback, func(ctx context.Context) *SnFleetClaimState { return self.RefreshSync(ctx) })
}

// SubmitWalletAuthorization takes the wallet's signature over WalletMessage, checks
// it, sends it and goes on as Tap does.
func (self *SnFleetClaim) SubmitWalletAuthorization(signature string, callback SnFleetClaimCallback) {
	self.run(callback, func(ctx context.Context) *SnFleetClaimState {
		return self.SubmitWalletAuthorizationSync(ctx, signature)
	})
}

func (self *SnFleetClaim) run(callback SnFleetClaimCallback, step func(ctx context.Context) *SnFleetClaimState) {
	go connect.HandleError(func() {
		ctx, cancel := context.WithTimeout(context.Background(), snFleetClaimStepTimeout)
		defer cancel()
		state := step(ctx)
		if callback != nil {
			callback.Result(state, nil)
		}
	})
}

//gomobile:noexport
func (self *SnFleetClaim) TapSync(ctx context.Context) *SnFleetClaimState {
	return self.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeTap})
}

//gomobile:noexport
func (self *SnFleetClaim) AdvanceSync(ctx context.Context) *SnFleetClaimState {
	return self.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeAdvance})
}

//gomobile:noexport
func (self *SnFleetClaim) RefreshSync(ctx context.Context) *SnFleetClaimState {
	return self.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeRefresh})
}

//gomobile:noexport
func (self *SnFleetClaim) SubmitWalletAuthorizationSync(ctx context.Context, signature string) *SnFleetClaimState {
	if strings.TrimSpace(signature) == "" {
		return self.disclosed(snFleetClaimFail(&SnFleetClaimState{}, SnFleetClaimErrorWalletSignature, "The wallet returned no signature."))
	}
	return self.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeTap, walletSignature: signature})
}

// One pass, alone, with what every state carries.
func (self *SnFleetClaim) passSync(ctx context.Context, pass snFleetClaimPass) *SnFleetClaimState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	state := self.step(ctx, pass)
	if pass.mode != snFleetClaimModeRefresh {
		state = self.reminded(state)
	}
	return self.disclosed(state)
}

// A pass that can move the claim says when it next can with this device: the moment for
// the one notification. A claim whose hotkey isn't here has none.
func (self *SnFleetClaim) reminded(state *SnFleetClaimState) *SnFleetClaimState {
	if state.keyOnDevice {
		state.RemindAtMillis = snFleetClaimRemindAt(state.Stage, state.schedule, self.now().UnixMilli())
	}
	return state
}

// snFleetClaimRemindAt is when the claim can next go on with this device, where a pass on
// the device holding the claim's hotkey stopped at stage: 0 when nothing this device does
// moves it. Pure.
func snFleetClaimRemindAt(stage string, schedule snFleetClaimSchedule, nowMillis int64) int64 {
	switch stage {
	case SnFleetClaimStageWaitingRegisterWindow:
		// the window can be days away
		if opens := schedule.blockMillis(schedule.RegisterAfterBlock, nowMillis); nowMillis < opens {
			return opens
		}
		return nowMillis + snFleetClaimRemindSoon.Milliseconds()
	case SnFleetClaimStageWaitingBurn,
		SnFleetClaimStageWaitingTopUp,
		SnFleetClaimStageConverting,
		SnFleetClaimStageNeedsWalletRegistration:
		// registering comes next, inside the window
		return snFleetClaimRemindBy(nowMillis, snFleetClaimRemindSoon, schedule.blockMillis(schedule.RegisterBeforeBlock, nowMillis))
	case SnFleetClaimStageNeedsDevice:
		// a device the user updates or turns on asks within hours, and registering comes
		// next, inside the window
		return snFleetClaimRemindBy(nowMillis, snFleetClaimRemindAfterServer, schedule.blockMillis(schedule.RegisterBeforeBlock, nowMillis))
	case SnFleetClaimStageRegistering, SnFleetClaimStageChoosingDevices:
		// the server chooses the devices, then this device publishes and signs
		return snFleetClaimRemindBy(nowMillis, snFleetClaimRemindAfterServer, schedule.blockMillis(schedule.NextEpochStartBlock, nowMillis))
	}
	// Nothing this device does moves the rest: a tap or a wallet's approval to come, funds
	// to add, the oracle's mirror of what it published and signed, the other devices'
	// signatures, a claim done, or one stopped on a failure, which the app retries while it
	// runs.
	return 0
}

// A delay from now, or the lead before the deadline when that comes sooner and is still
// ahead. A deadline of 0 isn't known. Pure.
func snFleetClaimRemindBy(nowMillis int64, delay time.Duration, deadlineMillis int64) int64 {
	at := nowMillis + delay.Milliseconds()
	if 0 < deadlineMillis {
		if last := deadlineMillis - snFleetClaimRemindLead.Milliseconds(); nowMillis < last && last < at {
			at = last
		}
	}
	return at
}

type snFleetClaimMode int

const (
	// reads only
	snFleetClaimModeRefresh snFleetClaimMode = iota
	// free steps only
	snFleetClaimModeAdvance
	// free steps, and the registration of a spot lost and tapped for again, which can
	// wait days for its window like a first one. The caller holds that tap
	snFleetClaimModeAdvanceTapped
	// everything but a sale of all there is on the key
	snFleetClaimModeTap
)

// What one pass may do.
type snFleetClaimPass struct {
	mode snFleetClaimMode
	// the wallet's signature over WalletMessage
	walletSignature string
	// the most SN25α a sale of everything may take, 0 for no such sale
	convertAllRao int64
	// the tap was for a first claim, or for a new coldkey: a spot that turns out to be
	// lost takes a tap of its own
	firstOnly bool
}

func (self snFleetClaimPass) allowsConvertAll(plan *snFleetBurnPlan) bool {
	return 0 < self.convertAllRao && plan.Convert.StakeRao <= self.convertAllRao+self.convertAllRao/snFleetClaimConvertAllGrowth
}

func snFleetClaimManifestLimits(manifest *protocol.FleetManifest, hotkey [32]byte, authorization *protocol.FleetHotkeyAuthorization) error {
	if manifest.Hotkey != hotkey {
		return errors.New("the manifest names another hotkey")
	}
	if manifest.ChainID != authorization.ChainID || manifest.Netuid != authorization.Netuid || manifest.Coordinator != authorization.Coordinator {
		return errors.New("the manifest names another deployment")
	}
	if protocol.FleetRelayDeviceLimit < len(manifest.Members) {
		return fmt.Errorf("the manifest has %d members, more than the %d a one-tap fleet can have", len(manifest.Members), protocol.FleetRelayDeviceLimit)
	}
	return nil
}

// snFleetClaimSignWork turns the server's list into hotkey signatures. All or
// nothing: anything off in one binding means the server isn't to be trusted with
// the others either. Each binding is rebuilt from the manifest, the hotkey signs
// that, and it signs only a window the coordinator could accept.
func snFleetClaimSignWork(manifest *protocol.FleetManifest, seed [32]byte, work []*snFleetHotkeyWork, currentEpoch uint64) ([]*snFleetHotkeySignature, error) {
	signatures := make([]*snFleetHotkeySignature, 0, len(work))
	for _, item := range work {
		if item == nil {
			return nil, errors.New("the server listed an empty binding")
		}
		binding, err := snParseFleetBinding(item.BindingJson)
		if err != nil {
			return nil, err
		}
		member := protocol.FleetMember{ClientID: binding.ClientID, ClientKey: binding.ClientKey}
		rebuilt, err := manifest.Binding(member, binding.ValidFromEpoch, binding.ValidToEpoch)
		if err != nil {
			return nil, err
		}
		if rebuilt != *binding {
			return nil, errors.New("the binding differs from the one its manifest makes")
		}
		if binding.ValidFromEpoch <= currentEpoch {
			return nil, fmt.Errorf("the binding starts at epoch %d, which has already begun", binding.ValidFromEpoch)
		}
		if protocol.FleetBindingMaxEpochs < binding.ValidToEpoch-binding.ValidFromEpoch+1 {
			return nil, fmt.Errorf("the binding lasts longer than %d epochs", protocol.FleetBindingMaxEpochs)
		}
		signature, err := protocol.SignFleetBindingWithHotkey(seed, rebuilt)
		if err != nil {
			return nil, err
		}
		digest, err := rebuilt.Digest()
		if err != nil {
			return nil, err
		}
		signatures = append(signatures, &snFleetHotkeySignature{Digest: snFleetHex(digest[:]), HotkeySignature: snFleetHex(signature)})
	}
	return signatures, nil
}

// snFleetClaimCoordinator reads the deployment the server states.
func snFleetClaimDeployment(status *snFleetClaimStatus) (chainId uint64, netuid uint16, coordinator [20]byte, err error) {
	if status.ChainId <= 0 || status.Netuid <= 0 || 0xffff < status.Netuid {
		return 0, 0, coordinator, errors.New("the server states no deployment")
	}
	raw, err := evm.ParseHexBytes(status.Coordinator)
	if err != nil || len(raw) != len(coordinator) {
		return 0, 0, coordinator, errors.New("the server states no coordinator")
	}
	copy(coordinator[:], raw)
	return uint64(status.ChainId), uint16(status.Netuid), coordinator, nil
}

// The one pass. It stops at the first thing that needs someone or something else,
// and says what that is.
func (self *SnFleetClaim) step(ctx context.Context, pass snFleetClaimPass) *SnFleetClaimState {
	mode, walletSignature := pass.mode, pass.walletSignature
	state := &SnFleetClaimState{}
	// the network this step is for, before anything is read for it
	networkId, ok := self.sessionNetworkId()
	if !ok {
		return snFleetClaimFail(state, SnFleetClaimErrorServer, "This session names no network.")
	}
	if self.networkId != nil && *self.networkId != networkId {
		return snFleetClaimSessionChanged(state)
	}
	status, err := self.server.snFleetClaimStatus(ctx)
	if err == nil && status == nil {
		err = errSnFleetNoResult
	}
	if err != nil {
		return snFleetClaimFail(state, SnFleetClaimErrorServer, "The claim's state can't be read right now.")
	}
	if !self.sessionHolds(ctx, networkId) {
		// the answer may be another network's
		return snFleetClaimSessionChanged(state)
	}
	state.ClaimPrompt = status.ClaimPrompt
	state.Netuid = status.Netuid
	state.CurrentEpoch = status.CurrentEpoch
	state.Chosen, state.Ready, state.Bound = status.Counts.Chosen, status.Counts.Ready, status.Counts.Bound
	state.Refused, state.StillToUpdate = status.Counts.Refused, status.Counts.StillToUpdate
	state.Checked = status.Counts.Checked
	state.Registered, state.Uid = status.Registered, status.Uid
	state.TopUpUsed = status.TopUp.Used
	state.schedule = snFleetClaimSchedule{
		CurrentBlock:        status.CurrentBlock,
		RegisterAfterBlock:  status.RegisterAfterBlock,
		RegisterBeforeBlock: status.RegisterBeforeBlock,
		NextEpochStartBlock: status.NextEpochStartBlock,
	}
	if !status.BindingOpen {
		state.Stage = SnFleetClaimStageClosed
		return state
	}
	if status.NoDevice == nil {
		// A server of the release before, as some still are while a new one rolls out. It
		// doesn't know whether a device can fill the spot, and names a window for
		// registering that can open too soon, so nothing is signed on its word. What was
		// tapped goes on with a later answer
		if mode == snFleetClaimModeTap || status.AuthorizationMessage != "" {
			return snFleetClaimFail(state, SnFleetClaimErrorServer, "This server can't take the claim yet.")
		}
		state.Stage = SnFleetClaimStageClosed
		return state
	}
	if status.ConsentColdkey == "" {
		state.Stage = SnFleetClaimStageNoConsent
		return state
	}
	state.ColdkeyAddress = status.ConsentColdkey
	consentColdkey, err := ss58.DecodeWithPrefix(status.ConsentColdkey, SnSs58Prefix)
	if err != nil {
		return snFleetClaimFail(state, SnFleetClaimErrorServer, "The server names a malformed coldkey.")
	}
	chainId, netuid, coordinator, err := snFleetClaimDeployment(status)
	if err != nil {
		return snFleetClaimFail(state, SnFleetClaimErrorServer, "The server states no deployment.")
	}

	var authorized *protocol.FleetHotkeyAuthorization
	if status.AuthorizationMessage != "" {
		authorized, err = protocol.ParseFleetHotkeyAuthorization(status.AuthorizationMessage)
		if err != nil || authorized.NetworkID != [16]byte(networkId) {
			return snFleetClaimFail(state, SnFleetClaimErrorServer, "The server holds an authorization this device can't read.")
		}
		state.HotkeyAddress, _ = ss58.Encode(authorized.Hotkey, SnSs58Prefix)
	}

	// the network's coldkey, when it was made on this device. Read before the hotkey
	// for the disclaimer; a phrase that can't be read stops the flow where it did
	phrase := self.store.LoadSnFleetColdkeyPhrase(networkId.String())
	if phrase == BittensorLocalKeyStoreAbsent {
		// a device with no secret store holds no phrase
		phrase = ""
	}
	var phraseErr error
	if phrase != "" {
		address, err := self.coldkey.Address(phrase)
		if err != nil {
			phraseErr = err
		} else if address != status.ConsentColdkey {
			// the payout wallet was replaced: this phrase no longer speaks for it
			phrase = ""
		}
	}
	state.coldkeyOnDevice = phrase != "" && phraseErr == nil
	state.keyOnDevice, state.keyKnown = state.coldkeyOnDevice, true

	// the hotkey
	seed, hotkey, hasHotkey, err := self.loadHotkey(networkId)
	noStore := errors.Is(err, errSnFleetSecretStoreAbsent)
	if err != nil && !noStore {
		return snFleetClaimFail(state, SnFleetClaimErrorSecretStore, "The fleet hotkey can't be read from this device.")
	}
	if !hasHotkey {
		if authorized != nil && authorized.Coldkey == consentColdkey {
			state.Stage = SnFleetClaimStageHotkeyElsewhere
			return state
		}
		// a claim starts only where the board prompts it
		if !status.ClaimPrompt {
			state.Stage = SnFleetClaimStageNotPrompted
			return state
		}
		if noStore {
			// it says so before a tap, which could only fail
			return snFleetClaimFail(state, SnFleetClaimErrorSecretStoreAbsent, "This device has no secure storage for the fleet hotkey.")
		}
		if mode != snFleetClaimModeTap {
			return snFleetClaimNeedsTap(state, SnFleetClaimTapReasonFirst)
		}
		if !self.sessionHolds(ctx, networkId) {
			return snFleetClaimSessionChanged(state)
		}
		seed, hotkey, err = self.createHotkey(networkId)
		if err != nil {
			return snFleetClaimFail(state, SnFleetClaimErrorSecretStore, "The fleet hotkey couldn't be saved on this device, so nothing was signed.")
		}
	}
	state.HotkeyAddress, _ = ss58.Encode(hotkey, SnSs58Prefix)
	if authorized != nil && authorized.Coldkey == consentColdkey && authorized.Hotkey != hotkey {
		// another device's hotkey. Replacing it would cost a new UID and stop every
		// device's auto-signing, so that isn't what a tap means here
		state.HotkeyAddress, _ = ss58.Encode(authorized.Hotkey, SnSs58Prefix)
		state.Stage = SnFleetClaimStageHotkeyElsewhere
		return state
	}
	// from here on the claim's hotkey is this device's, on a wallet's coldkey too
	state.keyOnDevice, state.hotkeyOnDevice = true, true

	if phraseErr != nil {
		return snFleetClaimFail(state, SnFleetClaimErrorSecretStore, "The recovery phrase on this device can't be read.")
	}

	// the authorization
	if authorized == nil || authorized.Coldkey != consentColdkey {
		if mode != snFleetClaimModeTap {
			if authorized == nil {
				return snFleetClaimNeedsTap(state, SnFleetClaimTapReasonFirst)
			}
			return snFleetClaimNeedsTap(state, SnFleetClaimTapReasonNewKey)
		}
		message, err := protocol.FleetHotkeyAuthorization{ChainID: chainId, Netuid: netuid, Coordinator: coordinator, NetworkID: [16]byte(networkId), Coldkey: consentColdkey, Hotkey: hotkey}.Message()
		if err != nil {
			return snFleetClaimFail(state, SnFleetClaimErrorServer, "The authorization can't be built for this deployment.")
		}
		signature := walletSignature
		if signature == "" {
			if phrase == "" {
				state.Stage = SnFleetClaimStageNeedsWalletAuthorization
				state.WalletMessage = message
				return state
			}
			signature, err = self.coldkey.SignMessage(phrase, message)
			if err != nil {
				return snFleetClaimFail(state, SnFleetClaimErrorSecretStore, "The recovery phrase on this device can't sign.")
			}
		}
		raw, err := snFleetParseHex(NormalizeBittensorSignature(signature))
		if err != nil || !protocol.VerifyWalletSignature(consentColdkey, message, raw) {
			return snFleetClaimFail(state, SnFleetClaimErrorWalletSignature, "That signature isn't this network's coldkey signing this authorization.")
		}
		if !self.sessionHolds(ctx, networkId) {
			return snFleetClaimSessionChanged(state)
		}
		accepted, err := self.server.snFleetAuthorize(ctx, &snFleetAuthorizationArgs{Message: message, Signature: snFleetHex(raw)})
		if err != nil || accepted == nil {
			return snFleetClaimFail(state, SnFleetClaimErrorServer, "The authorization couldn't be sent. Try again.")
		}
		if accepted.Error != nil || !accepted.Accepted {
			return snFleetClaimFail(state, SnFleetClaimErrorAuthorizationRefused, "The server refused the authorization.")
		}
		authorized, err = protocol.ParseFleetHotkeyAuthorization(message)
		if err != nil {
			return snFleetClaimFail(state, SnFleetClaimErrorServer, "The authorization can't be read.")
		}
	}

	// the registration. The server's census saying yes is enough to go on, since what
	// follows is free and the chain refuses it otherwise. Its no is never enough to
	// spend: the chain has to say so too
	if !status.Registered && !hasRegisteredHotkey(ctx, self.chain, netuid, hotkey, state) {
		if state.Stage != "" {
			return state
		}
		// the burn is spent only while the board prompts this network to claim, as
		// it did when the claim started; a network that left the prompt since (no
		// longer measurable or inside the cutoff) waits until it is back
		if !status.ClaimPrompt {
			state.Stage = SnFleetClaimStageNotPrompted
			return state
		}
		// An authorization of a hotkey that was never registered is a first claim
		// someone tapped. Once it was, this UID was lost, and a new one spends again. A
		// manifest says it was, and so does the chain, for a UID lost before the server
		// chose any devices
		if mode != snFleetClaimModeTap || pass.firstOnly {
			lost := status.Manifest != nil
			if !lost {
				lost, err = self.chain.HotkeyOwned(ctx, hotkey)
				if err != nil {
					return snFleetClaimFail(state, SnFleetClaimErrorChain, "The chain can't be read right now.")
				}
			}
			switch {
			case lost && mode != snFleetClaimModeAdvanceTapped:
				return snFleetClaimNeedsTap(state, SnFleetClaimTapReasonAgain)
			case mode == snFleetClaimModeRefresh:
				return snFleetClaimNeedsTap(state, SnFleetClaimTapReasonFirst)
			}
		}
		return self.register(ctx, pass, status, networkId, netuid, consentColdkey, hotkey, phrase, state)
	}

	// what's published and signed from here on needs only the hotkey, and is free
	if status.Manifest == nil {
		state.Stage = SnFleetClaimStageChoosingDevices
		state.RetryAfterSeconds = snFleetClaimRetryLong
		return state
	}
	manifest, err := protocol.ParseFleetManifest([]byte(status.Manifest.Manifest))
	if err == nil {
		err = snFleetClaimManifestLimits(manifest, hotkey, authorized)
	}
	if err != nil {
		return snFleetClaimFail(state, SnFleetClaimErrorBadManifest, "The server's device list can't be signed, so nothing was.")
	}
	if mode == snFleetClaimModeRefresh {
		state.Stage = snFleetClaimWaitStage(status)
		state.RetryAfterSeconds = snFleetClaimRetryLong
		return state
	}
	hash, err := manifest.CommitmentHash()
	if err != nil {
		return snFleetClaimFail(state, SnFleetClaimErrorBadManifest, "The server's device list can't be signed, so nothing was.")
	}
	if !status.Manifest.Mirrored {
		published, found, err := self.chain.FleetCommitment(ctx, netuid, hotkey)
		if err != nil {
			return snFleetClaimFail(state, SnFleetClaimErrorChain, "The chain can't be read right now.")
		}
		if !found || published != hash {
			if !self.sessionHolds(ctx, networkId) {
				return snFleetClaimSessionChanged(state)
			}
			if err := self.chain.SetFleetCommitment(ctx, seed, netuid, hash); err != nil {
				return snFleetClaimFail(state, SnFleetClaimErrorChain, "The commitment couldn't be published. Try again.")
			}
		}
	}
	if 0 < len(status.HotkeyWork) {
		signatures, err := snFleetClaimSignWork(manifest, seed, status.HotkeyWork, uint64(status.CurrentEpoch))
		if err != nil {
			return snFleetClaimFail(state, SnFleetClaimErrorBadBinding, "A binding the server sent can't be signed, so none were.")
		}
		if !self.sessionHolds(ctx, networkId) {
			return snFleetClaimSessionChanged(state)
		}
		sent, err := self.server.snFleetHotkeySignatures(ctx, &snFleetHotkeySignaturesArgs{Signatures: signatures})
		if err != nil || sent == nil || sent.Error != nil {
			return snFleetClaimFail(state, SnFleetClaimErrorServer, "The signatures couldn't be sent. Try again.")
		}
	}
	state.Stage = snFleetClaimWaitStage(status)
	if state.Stage != SnFleetClaimStageBound {
		state.RetryAfterSeconds = snFleetClaimRetryShort
	}
	return state
}

func snFleetClaimWaitStage(status *snFleetClaimStatus) string {
	switch {
	case status.Manifest != nil && !status.Manifest.Mirrored:
		return SnFleetClaimStageWaitingMirror
	case 0 < status.Counts.Bound && status.Counts.Chosen <= status.Counts.Bound+status.Counts.Refused:
		// a device that refused stays chosen until the next batch replaces it, and
		// there is no signature of its to wait for
		return SnFleetClaimStageBound
	default:
		return SnFleetClaimStageWaitingDevices
	}
}

// Whether the chain says the hotkey is registered. A read failure fills the state,
// which stops the flow: a registration must never follow a failed read.
func hasRegisteredHotkey(ctx context.Context, chain snFleetClaimChain, netuid uint16, hotkey [32]byte, state *SnFleetClaimState) bool {
	uid, registered, err := chain.HotkeyUid(ctx, netuid, hotkey)
	if err != nil {
		snFleetClaimFail(state, SnFleetClaimErrorChain, "The chain can't be read right now.")
		return false
	}
	state.Registered = registered
	state.Uid = uid
	return registered
}

// Register the hotkey, once there's enough to pay for it: step 1 and step 2 of the
// plan's table.
func (self *SnFleetClaim) register(ctx context.Context, pass snFleetClaimPass, status *snFleetClaimStatus, networkId connect.Id, netuid uint16, coldkey [32]byte, hotkey [32]byte, phrase string, state *SnFleetClaimState) *SnFleetClaimState {
	chainFail := func() *SnFleetClaimState {
		return snFleetClaimFail(state, SnFleetClaimErrorChain, "The chain can't be read right now.")
	}
	block, err := self.chain.Block(ctx)
	if err != nil {
		return chainFail()
	}
	// the chain's own head, which the server's read may trail
	state.schedule.CurrentBlock = int64(block)
	// said days before registering opens, so there's time to update a device
	if *status.NoDevice {
		return snFleetClaimNeedsDevice(state)
	}
	// a new UID is immune for 3 days and can then be replaced, and its binding can
	// be up to 7 days away, so the server names when registering is safe
	if status.RegisterAfterBlock <= int64(block) && status.RegisterBeforeBlock < int64(block) {
		// it named none, as when it can't read the chain, or one that just ended. The next
		// one's date comes with a later answer
		return chainFail()
	}
	if int64(block) < status.RegisterAfterBlock {
		state.Stage = SnFleetClaimStageWaitingRegisterWindow
		state.RegisterAfterBlock = status.RegisterAfterBlock
		state.RetryAfterSeconds = snFleetClaimRetryLong
		return state
	}
	// a spot nobody can fill earns nothing and its burn isn't refunded, so nothing is
	// spent, asked for or sold before a device has said it's there. The authorization
	// is free and comes first, which gives them the time
	if status.Counts.Checked <= 0 {
		return snFleetClaimNeedsDevice(state)
	}
	plan, err := self.chain.BurnPlan(ctx, coldkey)
	if err != nil {
		return chainFail()
	}
	if uint64(SnFleetClaimMaxBurnRao) < plan.BurnRao {
		state.Stage = SnFleetClaimStageWaitingBurn
		state.RetryAfterSeconds = snFleetClaimRetryLong
		return state
	}
	burn := plan.BurnRao
	state.BurnLimitRao = int64(burn)
	state.RegisterCostRao = int64(burn + plan.FeeRao)
	if !plan.Covered {
		// converting first. A sale has to pay the runtime's minimum (0.002 TAO), which
		// is several times the burn, so a key with a little alpha can't: it gets the
		// one top-up rather than a failure. So does a key whose sale would take
		// everything: that's sold only by a tap that saw the amount
		if phrase != "" && plan.Convert != nil && (!plan.convertsAll() || pass.allowsConvertAll(plan)) {
			if !self.sessionHolds(ctx, networkId) {
				return snFleetClaimSessionChanged(state)
			}
			self.started(state, SnFleetClaimStageConverting)
			if err := self.chain.ConvertForBurn(ctx, phrase, plan); err != nil && !errors.Is(err, errSnFleetTransactionPending) {
				return snFleetClaimFail(state, SnFleetClaimErrorChain, "The conversion couldn't be sent. Try again.")
			}
			state.Stage = SnFleetClaimStageConverting
			state.RetryAfterSeconds = snFleetClaimRetryShort
			return state
		}
		// one registration raises the burn by up to 1.26 times
		fundsNeeded := int64(plan.ShortRao + burn/3)
		needsConvertAll := func() *SnFleetClaimState {
			state.FundsNeededRao = fundsNeeded
			state.ConvertAllAlphaRao = plan.Convert.StakeRao
			state.ConvertAllTaoRao = plan.Convert.ExpectedNetTaoRao
			return snFleetClaimNeedsTap(state, SnFleetClaimTapReasonConvertAll)
		}
		canConvertAll := phrase != "" && plan.convertsAll()
		switch {
		case status.TopUp.Used && !status.TopUp.Landed:
			state.Stage = SnFleetClaimStageWaitingTopUp
			state.RetryAfterSeconds = snFleetClaimRetryShort
			return state
		case status.TopUp.Used && plan.coveredAtFloor():
			// it paid the burn of its moment, and the burn has gone up since. It halves
			// about every 72 minutes
			state.Stage = SnFleetClaimStageWaitingBurn
			state.RetryAfterSeconds = snFleetClaimRetryLong
			return state
		case status.TopUp.Available:
			if !self.sessionHolds(ctx, networkId) {
				return snFleetClaimSessionChanged(state)
			}
			result, err := self.server.snFleetTopUp(ctx)
			if err != nil || result == nil {
				return snFleetClaimFail(state, SnFleetClaimErrorServer, "The top-up couldn't be requested. Try again.")
			}
			if result.Error != nil && canConvertAll {
				return needsConvertAll()
			}
			if result.Error != nil {
				return snFleetClaimFail(state, SnFleetClaimErrorTopUpRefused, "The top-up isn't available right now.")
			}
			state.TopUpUsed = true
			state.Stage = SnFleetClaimStageWaitingTopUp
			state.RetryAfterSeconds = snFleetClaimRetryShort
			return state
		case canConvertAll:
			return needsConvertAll()
		default:
			state.Stage = SnFleetClaimStageNeedsFunds
			state.FundsNeededRao = fundsNeeded
			return state
		}
	}
	if phrase == "" {
		state.Stage = SnFleetClaimStageNeedsWalletRegistration
		state.RetryAfterSeconds = snFleetClaimRetryShort
		return state
	}
	if !self.sessionHolds(ctx, networkId) {
		return snFleetClaimSessionChanged(state)
	}
	self.started(state, SnFleetClaimStageRegistering)
	if err := self.chain.RegisterLimit(ctx, phrase, netuid, hotkey, burn); err != nil {
		return snFleetClaimRegisterRefused(state, err)
	}
	state.registeredNow = true
	state.Stage = SnFleetClaimStageRegistering
	state.RetryAfterSeconds = snFleetClaimRetryShort
	return state
}

func snFleetClaimNeedsTap(state *SnFleetClaimState, reason string) *SnFleetClaimState {
	state.Stage = SnFleetClaimStageNeedsTap
	state.TapReason = reason
	return state
}

func snFleetClaimNeedsDevice(state *SnFleetClaimState) *SnFleetClaimState {
	state.Stage = SnFleetClaimStageNeedsDevice
	state.RetryAfterSeconds = snFleetClaimRetryShort
	return state
}

// The step stops where it was: what's left of it is another network's, or nobody's.
func snFleetClaimSessionChanged(state *SnFleetClaimState) *SnFleetClaimState {
	return snFleetClaimFail(state, SnFleetClaimErrorSessionChanged, "The session changed, so this stopped.")
}

func (self *SnFleetClaim) sessionNetworkId() (connect.Id, bool) {
	return credentialNetworkId(self.server.snFleetByJwt())
}

// Whether the step may go on for this network: its session is still the signed-in one,
// and nobody ended the step. Asked before everything that signs, spends or saves.
func (self *SnFleetClaim) sessionHolds(ctx context.Context, networkId connect.Id) bool {
	if ctx.Err() != nil {
		return false
	}
	current, ok := self.sessionNetworkId()
	return ok && current == networkId
}

// Says what the pass is about to wait for, so a screen doesn't stand still while a
// transaction lands.
func (self *SnFleetClaim) started(state *SnFleetClaimState, stage string) {
	if self.progress == nil {
		return
	}
	copied := *state
	copied.Stage = stage
	// with its notification, since the app can be closed before the pass ends
	self.progress(self.disclosed(self.reminded(&copied)))
}

// What a registration's checks or its transaction said. Nothing was signed for what
// the checks refused, so nothing paid a fee.
func snFleetClaimRegisterRefused(state *SnFleetClaimState, err error) *SnFleetClaimState {
	switch {
	case errors.Is(err, errSnFleetRegisterRegistered), errors.Is(err, errSnFleetTransactionPending):
		// an earlier registration landed, or one is on its way, as after the app was
		// closed while it waited for one
		state.Stage = SnFleetClaimStageRegistering
		state.RetryAfterSeconds = snFleetClaimRetryShort
		return state
	case errors.Is(err, errSnFleetRegisterBurnRose), errors.Is(err, errSnFleetRegisterShort):
		snFleetClaimFail(state, SnFleetClaimErrorChain, "The burn moved while registering, so nothing was sent. Try again.")
		state.RetryAfterSeconds = snFleetClaimRetryShort
		return state
	case errors.Is(err, errSnFleetRegistrationClosed):
		return snFleetClaimFail(state, SnFleetClaimErrorRegistrationClosed, "The subnet isn't taking registrations right now, so nothing was sent.")
	case errors.Is(err, errSnFleetHotkeyOwnedElsewhere):
		return snFleetClaimFail(state, SnFleetClaimErrorHotkeyOwnedElsewhere, "This device's fleet hotkey belongs to another coldkey, so this one can't register it. Nothing was sent.")
	case errors.Is(err, errSnFleetRegisterCheckedFailed):
		return snFleetClaimFail(state, SnFleetClaimErrorChain, "The chain can't be read right now, so nothing was sent.")
	}
	return snFleetClaimFail(state, SnFleetClaimErrorChain, "The registration couldn't be sent. Try again.")
}

// The device has no secret store, so it holds no hotkey and can't be given one.
var errSnFleetSecretStoreAbsent = errors.New("this device has no secret store")

// The stored hotkey. An empty answer is a device with none; anything else that
// isn't a seed stops the flow, or a failed read would make a second hotkey.
func (self *SnFleetClaim) loadHotkey(networkId connect.Id) (seed [32]byte, hotkey [32]byte, found bool, err error) {
	saved := self.store.LoadSnFleetHotkeySeed(networkId.String())
	switch saved {
	case "":
		return seed, hotkey, false, nil
	case BittensorLocalKeyStoreAbsent:
		return seed, hotkey, false, errSnFleetSecretStoreAbsent
	}
	raw, err := hex.DecodeString(saved)
	if err != nil || len(raw) != len(seed) {
		return seed, hotkey, false, errors.New("the saved hotkey seed can't be read")
	}
	copy(seed[:], raw)
	hotkey, err = protocol.FleetHotkeyPublicKey(seed)
	if err != nil {
		return seed, hotkey, false, err
	}
	return seed, hotkey, true, nil
}

// A new hotkey: separate from the recovery phrase, stored and read back before
// anything is signed with it, since a fleet nobody holds the key of can't renew.
func (self *SnFleetClaim) createHotkey(networkId connect.Id) (seed [32]byte, hotkey [32]byte, err error) {
	if err := self.random(seed[:]); err != nil {
		return seed, hotkey, errors.New("no randomness for a new hotkey")
	}
	seedHex := hex.EncodeToString(seed[:])
	if !self.store.SaveSnFleetHotkeySeed(networkId.String(), seedHex) {
		return seed, hotkey, errors.New("the hotkey could not be saved")
	}
	if self.store.LoadSnFleetHotkeySeed(networkId.String()) != seedHex {
		return seed, hotkey, errors.New("the hotkey did not read back")
	}
	hotkey, err = protocol.FleetHotkeyPublicKey(seed)
	return seed, hotkey, err
}
