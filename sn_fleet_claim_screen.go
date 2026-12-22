//go:build !ios_extension && !js

package sdk

// What the Top 200 screen shows, from where the claim stands. The controller
// (sn_fleet_claim_view_controller.go) moves the claim; everything here is a pure
// function of its state, so each screen has one row in a table and a test.
//
// Every text is the id of a string in the app's language (localizations/keys). The
// snapshot holds public things only: addresses, counts, times and the text a wallet
// signs. No key, seed or phrase reaches it.

import (
	"fmt"
	"time"
)

// SnFleetClaimSnapshot.Screen.
const (
	// nothing is known yet: the skeleton
	SnFleetClaimScreenLoading = "loading"
	// claiming isn't open yet
	SnFleetClaimScreenClosed = "closed"
	// the session isn't the network owner's
	SnFleetClaimScreenOwnerOnly = "owner_only"
	// the network has no payout key
	SnFleetClaimScreenNoPayoutKey = "no_payout_key"
	// the board doesn't prompt this network to claim
	SnFleetClaimScreenNotPrompted = "not_prompted"
	// the one tap
	SnFleetClaimScreenReady = "ready"
	// the spot was lost: claiming again pays again
	SnFleetClaimScreenClaimAgain = "claim_again"
	// the payout key changed, and the new one has to approve the spot's key
	SnFleetClaimScreenApproveKey = "approve_key"
	// the wallet signs WalletMessage
	SnFleetClaimScreenSignInWallet = "sign_in_wallet"
	// the wallet registers, with WalletCommand
	SnFleetClaimScreenRegisterInWallet  = "register_in_wallet"
	SnFleetClaimScreenWaitingToRegister = "waiting_to_register"
	// no device of the network can join a spot yet, so nothing is spent on one
	SnFleetClaimScreenNeedsDevice  = "needs_device"
	SnFleetClaimScreenWaitingCost  = "waiting_cost"
	SnFleetClaimScreenWaitingTopUp = "waiting_top_up"
	SnFleetClaimScreenConverting   = "converting"
	SnFleetClaimScreenNeedsFunds   = "needs_funds"
	// registering takes a sale of all the SN25α on the key: the amounts, and a tap that
	// agrees to them
	SnFleetClaimScreenConvertAll      = "convert_all"
	SnFleetClaimScreenRegistering     = "registering"
	SnFleetClaimScreenChoosingDevices = "choosing_devices"
	SnFleetClaimScreenPublishing      = "publishing"
	SnFleetClaimScreenWaitingDevices  = "waiting_devices"
	SnFleetClaimScreenClaimed         = "claimed"
	// the spot's key is on another device
	SnFleetClaimScreenElsewhere = "elsewhere"
	// see BodyId, which says why
	SnFleetClaimScreenFailed = "failed"
)

// SnFleetClaimSnapshot.Action: what the one primary button does.
const (
	SnFleetClaimActionNone = ""
	// SnFleetClaimViewController.Tap
	SnFleetClaimActionTap = "tap"
	// open the payout card
	SnFleetClaimActionSetUpPayouts = "set_up_payouts"
	// open the Protocol leaderboard
	SnFleetClaimActionSeeBoard = "see_board"
	// open the wallet screens with WalletMessage and WalletAddress, then
	// SnFleetClaimViewController.SubmitWalletSignature
	SnFleetClaimActionSignInWallet = "sign_in_wallet"
	// copy WalletCommand
	SnFleetClaimActionCopyCommand = "copy_command"
)

// SnFleetClaimSnapshot.DeviceState: this device's own place in the spot.
const (
	SnFleetClaimDeviceNone = ""
	// it signed, and is in the pool until its first epoch starts
	SnFleetClaimDeviceJoining = "joining"
	// it is in the spot, and not in the pool
	SnFleetClaimDeviceIn = "in"
	// it was taken out
	SnFleetClaimDeviceLeft = "left"
	// a key it trusted changed, so it stopped signing until someone says that's right
	SnFleetClaimDeviceStopped = "stopped"
	// it signs nothing more, and the server hasn't taken the leave yet
	SnFleetClaimDeviceLeaveFailed = "leave_failed"
)

// SnFleetClaimSnapshot.DeviceAction: what the device row's link does.
const (
	SnFleetClaimDeviceActionNone = ""
	// the confirmation, then SnFleetClaimViewController.Leave
	SnFleetClaimDeviceActionLeave = "leave"
	// SnFleetClaimViewController.Rejoin
	SnFleetClaimDeviceActionRejoin = "rejoin"
)

// The local notification's strings.
const (
	SnFleetClaimReminderTitleId = "top200_claim_reminder_title"
	SnFleetClaimReminderBodyId  = "top200_claim_reminder_body"
)

const (
	// the guide for registering by hand
	snFleetClaimGuideUrl = "https://ur.io/docs/top200-claim-btcli"

	snFleetClaimWarningId = "leaderboard_protocol_claim_warning"

	// how a date on the screen is rounded, up, so that it stands still between looks
	snFleetClaimDateStep = 10 * time.Minute

	// a settlement epoch, 50,400 blocks. Only for a date more than one epoch away;
	// the server names the next one
	snFleetClaimEpoch = 7 * 24 * time.Hour
)

// What the Top 200 screen draws. Every string is "" and every number 0 where the
// screen has none. It carries no secret.
type SnFleetClaimSnapshot struct {
	// increases with every change
	Version int64 `json:"version"`
	// false until the first answer or failure: draw the skeleton
	Loaded bool `json:"loaded"`

	// a SnFleetClaimScreen*
	Screen string `json:"screen"`
	// the ids of the texts
	TitleId string `json:"title_id"`
	BodyId  string `json:"body_id"`
	// a second paragraph
	DetailId string `json:"detail_id"`
	// what a user must know before and after claiming, in the warning style
	WarningId string `json:"warning_id"`

	// a SnFleetClaimAction*, with its label. "" has no button
	Action        string `json:"action"`
	ActionLabelId string `json:"action_label_id"`
	ActionEnabled bool   `json:"action_enabled"`
	// the Earnings tile's button is the tap too, since the tile shows all this screen says.
	// While it's false, the button only opens the screen
	TileTaps bool `json:"tile_taps"`
	// a tap or a wallet's signature is being worked on
	Busy bool `json:"busy"`

	// what the texts take as arguments. DateMillis is unix milliseconds
	DateMillis int64 `json:"date_millis"`
	// an amount of TAO, with no unit
	AmountText string `json:"amount_text"`
	// the address the text names
	AddressText string `json:"address_text"`
	// with SnFleetClaimScreenConvertAll, all the SN25α on the key and about the TAO it
	// becomes, with their units
	SoldText     string `json:"sold_text"`
	ReceivedText string `json:"received_text"`

	// draw Ready of Chosen
	ShowsProgress bool  `json:"shows_progress"`
	Chosen        int64 `json:"chosen"`
	Ready         int64 `json:"ready"`
	Bound         int64 `json:"bound"`
	Refused       int64 `json:"refused"`
	StillToUpdate int64 `json:"still_to_update"`

	// with SnFleetClaimActionSignInWallet, the exact text to sign and the coldkey that
	// has to
	WalletMessage string `json:"wallet_message"`
	WalletAddress string `json:"wallet_address"`
	// with SnFleetClaimActionCopyCommand, the btcli line
	WalletCommand string `json:"wallet_command"`
	// a page that explains, "" for none
	GuideUrl string `json:"guide_url"`

	// the spot's public key, and its place on the subnet
	HotkeyAddress string `json:"hotkey_address"`
	Registered    bool   `json:"registered"`
	Uid           int64  `json:"uid"`
	CurrentEpoch  int64  `json:"current_epoch"`

	// a SnFleetClaimDevice*, with its text. DeviceTextId "" has no row
	DeviceState  string `json:"device_state"`
	DeviceTextId string `json:"device_text_id"`
	// the date of the row's text and of the Leave confirmation, unix milliseconds. Never
	// 0 while DeviceAction is SnFleetClaimDeviceActionLeave
	DeviceDateMillis    int64  `json:"device_date_millis"`
	DeviceAction        string `json:"device_action"`
	DeviceActionLabelId string `json:"device_action_label_id"`
	DeviceBusy          bool   `json:"device_busy"`

	// The one local notification. While RemindKnown is false the app leaves the one it
	// posted alone. Else it keeps one for RemindAtMillis, unix milliseconds, in place of
	// any earlier one, and at 0 takes it back.
	RemindKnown    bool  `json:"remind_known"`
	RemindAtMillis int64 `json:"remind_at_millis"`

	// when the claim is looked at again by itself, 0 for not until something happens
	NextLookAtMillis int64 `json:"next_look_at_millis"`
	// the id of the disclaimer the screen shows, once
	FundsDisclaimer string `json:"funds_disclaimer"`

	// the claim's own stage and error, for logs and tests
	Stage     string `json:"stage"`
	ErrorCode string `json:"error_code"`
}

// What the snapshot is made of.
type snFleetClaimViewState struct {
	loaded bool
	// the session administers the network
	owner bool
	// a tap or a signature is being worked on
	busy bool
	// the claim, as the last pass left it
	claim SnFleetClaimState
	// when the server's next epoch starts and when registering opens, unix
	// milliseconds, 0 when no pass could say
	nextEpochMillis int64
	registerMillis  int64

	remindKnown    bool
	remindAtMillis int64

	nextLookAtMillis int64

	device snFleetClaimDeviceView
}

// This device's place in the spot, as last read.
type snFleetClaimDeviceView struct {
	// a device is attached, so it can leave and rejoin
	attached bool
	busy     bool
	state    string
	textId   string
	date     int64
}

// What a stage shows. What depends on more than the stage is in
// snFleetClaimSnapshotOf.
type snFleetClaimScreenRow struct {
	screen  string
	title   string
	body    string
	action  string
	labelId string
}

var snFleetClaimScreenRows = map[string]snFleetClaimScreenRow{
	SnFleetClaimStageClosed:                   {SnFleetClaimScreenClosed, "earnings_top200_claiming_soon", "earnings_top200_claiming_soon_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageNoConsent:                {SnFleetClaimScreenNoPayoutKey, "top200_claim_no_payout_title", "top200_claim_no_payout_body", SnFleetClaimActionSetUpPayouts, "bittensor_key_set_up"},
	SnFleetClaimStageNotPrompted:              {SnFleetClaimScreenNotPrompted, "top200_claim_not_yet_title", "top200_claim_not_yet_body", SnFleetClaimActionSeeBoard, "earnings_top200_see_board"},
	SnFleetClaimStageHotkeyElsewhere:          {SnFleetClaimScreenElsewhere, "top200_claim_elsewhere_title", "top200_claim_elsewhere_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageNeedsWalletAuthorization: {SnFleetClaimScreenSignInWallet, "top200_claim_wallet_sign_title", "top200_claim_wallet_sign_body", SnFleetClaimActionSignInWallet, "bittensor_choose_wallet"},
	SnFleetClaimStageWaitingRegisterWindow:    {SnFleetClaimScreenWaitingToRegister, "top200_claim_window_title", "top200_claim_window_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageNeedsDevice:              {SnFleetClaimScreenNeedsDevice, "top200_claim_needs_device_title", "top200_claim_needs_device_online", SnFleetClaimActionNone, ""},
	SnFleetClaimStageWaitingBurn:              {SnFleetClaimScreenWaitingCost, "top200_claim_cost_title", "top200_claim_cost_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageWaitingTopUp:             {SnFleetClaimScreenWaitingTopUp, "top200_claim_top_up_title", "top200_claim_top_up_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageConverting:               {SnFleetClaimScreenConverting, "top200_claim_converting_title", "top200_claim_converting_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageNeedsFunds:               {SnFleetClaimScreenNeedsFunds, "top200_claim_funds_title", "top200_claim_funds_body", SnFleetClaimActionTap, "try_again"},
	SnFleetClaimStageNeedsWalletRegistration:  {SnFleetClaimScreenRegisterInWallet, "top200_claim_wallet_register_title", "top200_claim_wallet_register_body", SnFleetClaimActionCopyCommand, "bittensor_manual_copy_command"},
	SnFleetClaimStageRegistering:              {SnFleetClaimScreenRegistering, "top200_claim_registering_title", "top200_claim_registering_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageChoosingDevices:          {SnFleetClaimScreenChoosingDevices, "top200_claim_choosing_title", "top200_claim_choosing_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageWaitingMirror:            {SnFleetClaimScreenPublishing, "top200_claim_publishing_title", "top200_claim_publishing_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageWaitingDevices:           {SnFleetClaimScreenWaitingDevices, "top200_claim_devices_title", "top200_claim_devices_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageBound:                    {SnFleetClaimScreenClaimed, "top200_claim_done_title", "top200_claim_done_body", SnFleetClaimActionNone, ""},
	SnFleetClaimStageFailed:                   {SnFleetClaimScreenFailed, "top200_claim_failed_title", "", SnFleetClaimActionTap, "try_again"},
}

// Why a claim takes a tap, each its own screen: they cost different things.
var snFleetClaimTapRows = map[string]snFleetClaimScreenRow{
	SnFleetClaimTapReasonFirst:      {SnFleetClaimScreenReady, "claim_your_spot", "top200_claim_ready_body", SnFleetClaimActionTap, "claim_your_spot"},
	SnFleetClaimTapReasonAgain:      {SnFleetClaimScreenClaimAgain, "top200_claim_again_title", "top200_claim_again_body", SnFleetClaimActionTap, "claim_your_spot"},
	SnFleetClaimTapReasonNewKey:     {SnFleetClaimScreenApproveKey, "top200_claim_new_key_title", "top200_claim_new_key_body", SnFleetClaimActionTap, "continue_txt"},
	SnFleetClaimTapReasonConvertAll: {SnFleetClaimScreenConvertAll, "top200_claim_convert_all_title", "top200_claim_convert_all_body", SnFleetClaimActionTap, "top200_claim_convert_all_confirm"},
}

// Why a claim stopped.
var snFleetClaimErrorBodyIds = map[string]string{
	SnFleetClaimErrorSecretStore:          "bittensor_key_failure_keychain",
	SnFleetClaimErrorSecretStoreAbsent:    "top200_claim_error_no_store",
	SnFleetClaimErrorSessionChanged:       "top200_claim_error_server",
	SnFleetClaimErrorServer:               "top200_claim_error_server",
	SnFleetClaimErrorChain:                "top200_claim_error_chain",
	SnFleetClaimErrorAuthorizationRefused: "top200_claim_error_refused",
	SnFleetClaimErrorWalletSignature:      "bittensor_error_message_mismatch",
	SnFleetClaimErrorBadManifest:          "top200_claim_error_list",
	SnFleetClaimErrorBadBinding:           "top200_claim_error_list",
	SnFleetClaimErrorTopUpRefused:         "top200_claim_error_top_up",
	SnFleetClaimErrorRegistrationClosed:   "top200_claim_error_closed",
	SnFleetClaimErrorHotkeyOwnedElsewhere: "top200_claim_error_old_key",
}

// The screen of a state, before its amounts and dates.
func snFleetClaimScreenRowOf(state *snFleetClaimViewState) snFleetClaimScreenRow {
	stage := state.claim.Stage
	switch {
	case !state.loaded:
		return snFleetClaimScreenRow{screen: SnFleetClaimScreenLoading}
	case !state.owner && stage != SnFleetClaimStageClosed:
		return snFleetClaimScreenRow{SnFleetClaimScreenOwnerOnly, "top200_claim_owner_title", "top200_claim_owner_body", SnFleetClaimActionNone, ""}
	case stage == SnFleetClaimStageNeedsTap:
		return snFleetClaimTapRows[state.claim.TapReason]
	}
	row := snFleetClaimScreenRows[stage]
	switch stage {
	case SnFleetClaimStageNeedsDevice:
		switch {
		case state.device.state == SnFleetClaimDeviceStopped:
			// neither an update nor going online changes that
			row.body = "top200_claim_needs_device_stopped"
		case 0 < state.claim.StillToUpdate:
			row.body = "top200_claim_needs_device_update"
		}
	case SnFleetClaimStageFailed:
		row.body = snFleetClaimErrorBodyIds[state.claim.ErrorCode]
		switch state.claim.ErrorCode {
		case SnFleetClaimErrorSecretStoreAbsent, SnFleetClaimErrorHotkeyOwnedElsewhere:
			// trying again can't change either
			row.action, row.labelId = SnFleetClaimActionNone, ""
		}
	}
	return row
}

// The snapshot of a state at its version.
func snFleetClaimSnapshotOf(state *snFleetClaimViewState, version uint64) *SnFleetClaimSnapshot {
	claim := &state.claim
	row := snFleetClaimScreenRowOf(state)
	snapshot := &SnFleetClaimSnapshot{
		Version:          int64(version),
		Loaded:           state.loaded,
		Screen:           row.screen,
		TitleId:          row.title,
		BodyId:           row.body,
		Action:           row.action,
		ActionLabelId:    row.labelId,
		ActionEnabled:    row.action != SnFleetClaimActionNone && !state.busy,
		Busy:             state.busy,
		Chosen:           claim.Chosen,
		Ready:            claim.Ready,
		Bound:            claim.Bound,
		Refused:          claim.Refused,
		StillToUpdate:    claim.StillToUpdate,
		HotkeyAddress:    claim.HotkeyAddress,
		Registered:       claim.Registered,
		Uid:              claim.Uid,
		CurrentEpoch:     claim.CurrentEpoch,
		RemindKnown:      state.remindKnown,
		RemindAtMillis:   state.remindAtMillis,
		NextLookAtMillis: state.nextLookAtMillis,
		FundsDisclaimer:  claim.FundsDisclaimer,
		Stage:            claim.Stage,
		ErrorCode:        claim.ErrorCode,
	}
	if snapshot.FundsDisclaimer == "" {
		snapshot.FundsDisclaimer = BittensorFundsDisclaimerFundsOnly
	}

	switch row.screen {
	case SnFleetClaimScreenReady:
		snapshot.TileTaps = snapshot.ActionEnabled
		snapshot.WarningId = snFleetClaimWarningId
		snapshot.DetailId = "top200_claim_ready_cost_wallet"
		if claim.coldkeyOnDevice {
			snapshot.DetailId = "top200_claim_ready_cost"
		}
	case SnFleetClaimScreenClaimAgain:
		snapshot.WarningId = snFleetClaimWarningId
	case SnFleetClaimScreenClaimed:
		snapshot.WarningId = snFleetClaimWarningId
		snapshot.DetailId = "top200_claim_done_renew"
	case SnFleetClaimScreenSignInWallet:
		snapshot.WalletMessage = claim.WalletMessage
		snapshot.WalletAddress = claim.ColdkeyAddress
		snapshot.AddressText = claim.ColdkeyAddress
	case SnFleetClaimScreenRegisterInWallet:
		snapshot.AmountText = snFleetClaimAmountText(claim.RegisterCostRao)
		snapshot.AddressText = claim.HotkeyAddress
		snapshot.WalletCommand = fmt.Sprintf("btcli subnets register --netuid %d --hotkey %s", claim.Netuid, claim.HotkeyAddress)
		snapshot.GuideUrl = snFleetClaimGuideUrl
	case SnFleetClaimScreenNeedsFunds:
		snapshot.AmountText = snFleetClaimAmountText(claim.FundsNeededRao)
		snapshot.AddressText = claim.ColdkeyAddress
	case SnFleetClaimScreenConvertAll:
		snapshot.SoldText = FormatAlpha(claim.ConvertAllAlphaRao)
		snapshot.ReceivedText = FormatTao(claim.ConvertAllTaoRao)
		snapshot.AmountText = snFleetClaimAmountText(claim.FundsNeededRao)
		snapshot.AddressText = claim.ColdkeyAddress
	case SnFleetClaimScreenWaitingToRegister:
		snapshot.DateMillis = snFleetClaimDate(state.registerMillis)
	case SnFleetClaimScreenFailed:
		if claim.ErrorCode == SnFleetClaimErrorHotkeyOwnedElsewhere {
			snapshot.GuideUrl = snFleetClaimGuideUrl
		}
	}
	switch row.screen {
	case SnFleetClaimScreenPublishing, SnFleetClaimScreenWaitingDevices, SnFleetClaimScreenClaimed:
		snapshot.ShowsProgress = 0 < claim.Chosen
	}

	device := &state.device
	snapshot.DeviceState = device.state
	snapshot.DeviceTextId = device.textId
	snapshot.DeviceDateMillis = snFleetClaimDate(device.date)
	snapshot.DeviceBusy = device.busy
	if device.attached {
		switch device.state {
		case SnFleetClaimDeviceJoining, SnFleetClaimDeviceIn, SnFleetClaimDeviceLeaveFailed:
			// the confirmation names the date
			if 0 < snapshot.DeviceDateMillis {
				snapshot.DeviceAction, snapshot.DeviceActionLabelId = SnFleetClaimDeviceActionLeave, "top200_claim_leave"
			}
		case SnFleetClaimDeviceLeft, SnFleetClaimDeviceStopped:
			snapshot.DeviceAction, snapshot.DeviceActionLabelId = SnFleetClaimDeviceActionRejoin, "top200_claim_rejoin"
		}
	}
	return snapshot
}

// An amount of TAO to have or to send, rounded up to what the text shows.
func snFleetClaimAmountText(rao int64) string {
	const step = 1_000
	return FormatTaoAmount((max(rao, 0) + step - 1) / step * step)
}

// A moment on the screen, rounded up; 0 stays unknown.
func snFleetClaimDate(millis int64) int64 {
	if millis <= 0 {
		return 0
	}
	step := snFleetClaimDateStep.Milliseconds()
	return (millis + step - 1) / step * step
}

// What this device's own part of the spot is read from.
type snFleetClaimDeviceInputs struct {
	// it was taken out, and whether the server took that, with the first epoch it is
	// back in the pool, 0 when it was never in the spot
	left          bool
	leaveAccepted bool
	leaveEpoch    int64
	// a key it trusted changed
	stopped bool
	// its binding: on chain, or signed here and on its way there
	bound          bool
	validFromEpoch int64
	validToEpoch   int64
	// the settlement epoch now, and when the next one starts
	currentEpoch    int64
	nextEpochMillis int64
}

// When an epoch after the current one starts, 0 when that isn't known.
func (self *snFleetClaimDeviceInputs) epochMillis(epoch int64) int64 {
	if self.nextEpochMillis <= 0 || epoch <= self.currentEpoch {
		return 0
	}
	return self.nextEpochMillis + (epoch-self.currentEpoch-1)*snFleetClaimEpoch.Milliseconds()
}

// This device's row: its state, its text and the text's date.
func snFleetClaimDeviceRowOf(in *snFleetClaimDeviceInputs) (state string, textId string, dateMillis int64) {
	switch {
	case in.left && !in.leaveAccepted:
		return SnFleetClaimDeviceLeaveFailed, "top200_claim_leave_failed", in.epochMillis(in.currentEpoch + 1)
	case in.left:
		if back := in.epochMillis(in.leaveEpoch); 0 < back {
			return SnFleetClaimDeviceLeft, "top200_claim_device_left", back
		}
		if in.currentEpoch < in.leaveEpoch {
			// it isn't back yet, and there is no date to say
			return SnFleetClaimDeviceNone, "", 0
		}
		return SnFleetClaimDeviceLeft, "top200_claim_device_left_now", 0
	case in.stopped:
		return SnFleetClaimDeviceStopped, "top200_claim_device_stopped", 0
	case !in.bound || in.validToEpoch < in.currentEpoch:
		return SnFleetClaimDeviceNone, "", 0
	case in.currentEpoch < in.validFromEpoch:
		if joins := in.epochMillis(in.validFromEpoch); 0 < joins {
			return SnFleetClaimDeviceJoining, "top200_claim_device_joining", joins
		}
		return SnFleetClaimDeviceNone, "", 0
	}
	return SnFleetClaimDeviceIn, "top200_claim_device_in", in.epochMillis(in.currentEpoch + 1)
}

// snFleetClaimViewSettings are the controller's times.
type snFleetClaimViewSettings struct {
	// a look the app asks for comes no sooner after the last one
	LookGap time.Duration
	// and no sooner than this after one that failed
	FailedLookGap time.Duration
	// how often a claim with nothing under way is read while its screen shows, and
	// while it doesn't
	VisibleLook time.Duration
	HiddenLook  time.Duration
	// the first look after a step was sent, doubling while the claim stands still
	StepLook    time.Duration
	StepLookMax time.Duration
	// the first look after a failure, doubling to the most
	RetryLook    time.Duration
	RetryLookMax time.Duration
	// a failure to reach something leaves the screen as it was for this long
	StaleFor time.Duration
	// how long the wallet has before the claim is looked at again
	WalletHold time.Duration
	// a button that has just come to cost something else takes no tap for this long,
	// since a second tap on what it was before would land on it
	TapPause time.Duration
	// how long a tap a failure stopped is tried again for
	TapFor time.Duration
	// how long a tap for a lost spot stands while it waits for the register window,
	// which opens within an epoch
	ClaimAgainFor time.Duration
	StepTimeout   time.Duration

	// this device's first check comes within this after it can be made
	DeviceCheckSpread time.Duration
	// and the next one this long after a failure
	DeviceCheckRetry time.Duration
	// how often this device's binding is read while the screen shows
	DeviceBindingLook time.Duration
	DeviceTimeout     time.Duration
}

func defaultSnFleetClaimViewSettings() *snFleetClaimViewSettings {
	return &snFleetClaimViewSettings{
		LookGap:           time.Minute,
		FailedLookGap:     10 * time.Second,
		VisibleLook:       5 * time.Minute,
		HiddenLook:        6 * time.Hour,
		StepLook:          15 * time.Second,
		StepLookMax:       2 * time.Minute,
		RetryLook:         time.Minute,
		RetryLookMax:      30 * time.Minute,
		StaleFor:          time.Hour,
		WalletHold:        30 * time.Minute,
		TapPause:          time.Second,
		TapFor:            30 * time.Minute,
		ClaimAgainFor:     8 * 24 * time.Hour,
		StepTimeout:       snFleetClaimStepTimeout,
		DeviceCheckSpread: time.Minute,
		DeviceCheckRetry:  time.Hour,
		DeviceBindingLook: 5 * time.Minute,
		DeviceTimeout:     snFleetDeviceCheckTimeout,
	}
}

// A failure to reach something: the claim itself is where it was.
func snFleetClaimUnreachable(claim *SnFleetClaimState) bool {
	if claim.Stage != SnFleetClaimStageFailed {
		return false
	}
	switch claim.ErrorCode {
	case SnFleetClaimErrorServer, SnFleetClaimErrorChain, SnFleetClaimErrorSecretStore, SnFleetClaimErrorSessionChanged:
		return true
	}
	return false
}

// How long after a pass the claim is looked at again, given how many passes in a row
// failed to reach something and how many ended where this one did.
func (self *snFleetClaimViewSettings) nextLook(claim *SnFleetClaimState, visible bool, failures int, same int, untilRegister time.Duration) time.Duration {
	doubled := func(first time.Duration, most time.Duration, times int) time.Duration {
		delay := first
		for i := 0; i < times && delay < most; i += 1 {
			delay *= 2
		}
		return min(delay, most)
	}
	if 0 < failures {
		return doubled(self.RetryLook, self.RetryLookMax, failures-1)
	}
	switch claim.Stage {
	case SnFleetClaimStageNeedsWalletAuthorization:
		return self.WalletHold
	case SnFleetClaimStageConverting, SnFleetClaimStageRegistering, SnFleetClaimStageWaitingTopUp,
		SnFleetClaimStageNeedsDevice, SnFleetClaimStageNeedsWalletRegistration, SnFleetClaimStageWaitingMirror:
		return doubled(self.StepLook, self.StepLookMax, same)
	case SnFleetClaimStageWaitingDevices:
		// other devices sign when they next ask, within hours
		if visible {
			return self.StepLookMax
		}
		return self.RetryLookMax
	case SnFleetClaimStageWaitingBurn, SnFleetClaimStageChoosingDevices, SnFleetClaimStageFailed:
		return self.RetryLookMax
	case SnFleetClaimStageWaitingRegisterWindow:
		if untilRegister <= 0 {
			return self.RetryLookMax
		}
		return min(max(untilRegister, self.StepLookMax), self.HiddenLook)
	}
	if visible {
		return self.VisibleLook
	}
	return self.HiddenLook
}
