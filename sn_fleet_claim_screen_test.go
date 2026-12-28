//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Every stage and error a claim can end a pass with, from the constants themselves, so a
// new one can't be left without a screen.
var (
	testingFleetClaimStages = []string{
		SnFleetClaimStageClosed, SnFleetClaimStageNoConsent, SnFleetClaimStageNotPrompted, SnFleetClaimStageNeedsTap,
		SnFleetClaimStageHotkeyElsewhere, SnFleetClaimStageNeedsWalletAuthorization, SnFleetClaimStageWaitingRegisterWindow,
		SnFleetClaimStageNeedsDevice, SnFleetClaimStageWaitingBurn, SnFleetClaimStageWaitingTopUp, SnFleetClaimStageConverting,
		SnFleetClaimStageNeedsFunds, SnFleetClaimStageNeedsWalletRegistration, SnFleetClaimStageRegistering,
		SnFleetClaimStageChoosingDevices, SnFleetClaimStageWaitingMirror, SnFleetClaimStageWaitingDevices, SnFleetClaimStageBound,
		SnFleetClaimStageFailed,
	}
	testingFleetClaimErrors = []string{
		SnFleetClaimErrorSecretStore, SnFleetClaimErrorSecretStoreAbsent, SnFleetClaimErrorSessionChanged, SnFleetClaimErrorServer,
		SnFleetClaimErrorChain, SnFleetClaimErrorAuthorizationRefused, SnFleetClaimErrorWalletSignature, SnFleetClaimErrorBadManifest,
		SnFleetClaimErrorBadBinding, SnFleetClaimErrorTopUpRefused, SnFleetClaimErrorRegistrationClosed, SnFleetClaimErrorHotkeyOwnedElsewhere,
	}
)

func testingFleetSnapshot(claim SnFleetClaimState, change ...func(state *snFleetClaimViewState)) *SnFleetClaimSnapshot {
	state := &snFleetClaimViewState{loaded: true, owner: true, claim: claim}
	for _, apply := range change {
		apply(state)
	}
	return snFleetClaimSnapshotOf(state, 7)
}

// What each state of the claim shows, as the owner approved it: the screen, its texts and
// its one button.
func TestSnFleetClaimScreens(t *testing.T) {
	const coldkey, hotkey = "5Coldkey", "5Hotkey"
	type want struct {
		screen, title, body, detail, warning, action, label string
	}
	const warning = "leaderboard_protocol_claim_warning"
	for _, row := range []struct {
		name  string
		claim SnFleetClaimState
		want  want
	}{
		{"closed", SnFleetClaimState{Stage: SnFleetClaimStageClosed}, want{"closed", "earnings_top200_claiming_soon", "earnings_top200_claiming_soon_body", "", "", "", ""}},
		{"no payout key", SnFleetClaimState{Stage: SnFleetClaimStageNoConsent}, want{"no_payout_key", "top200_claim_no_payout_title", "top200_claim_no_payout_body", "", "", "set_up_payouts", "bittensor_key_set_up"}},
		{"not prompted", SnFleetClaimState{Stage: SnFleetClaimStageNotPrompted}, want{"not_prompted", "top200_claim_not_yet_title", "top200_claim_not_yet_body", "", "", "see_board", "earnings_top200_see_board"}},
		{"the one tap, with the key here", SnFleetClaimState{Stage: SnFleetClaimStageNeedsTap, TapReason: SnFleetClaimTapReasonFirst, coldkeyOnDevice: true}, want{"ready", "claim_your_spot", "top200_claim_ready_body", "top200_claim_ready_cost", warning, "tap", "claim_your_spot"}},
		{"the one tap, with a wallet", SnFleetClaimState{Stage: SnFleetClaimStageNeedsTap, TapReason: SnFleetClaimTapReasonFirst}, want{"ready", "claim_your_spot", "top200_claim_ready_body", "top200_claim_ready_cost_wallet", warning, "tap", "claim_your_spot"}},
		{"a lost spot", SnFleetClaimState{Stage: SnFleetClaimStageNeedsTap, TapReason: SnFleetClaimTapReasonAgain}, want{"claim_again", "top200_claim_again_title", "top200_claim_again_body", "", warning, "tap", "claim_your_spot"}},
		{"a new payout key", SnFleetClaimState{Stage: SnFleetClaimStageNeedsTap, TapReason: SnFleetClaimTapReasonNewKey}, want{"approve_key", "top200_claim_new_key_title", "top200_claim_new_key_body", "", "", "tap", "continue_txt"}},
		{"a sale of everything", SnFleetClaimState{Stage: SnFleetClaimStageNeedsTap, TapReason: SnFleetClaimTapReasonConvertAll}, want{"convert_all", "top200_claim_convert_all_title", "top200_claim_convert_all_body", "", "", "tap", "top200_claim_convert_all_confirm"}},
		{"the wallet signs", SnFleetClaimState{Stage: SnFleetClaimStageNeedsWalletAuthorization}, want{"sign_in_wallet", "top200_claim_wallet_sign_title", "top200_claim_wallet_sign_body", "", "", "sign_in_wallet", "bittensor_choose_wallet"}},
		{"the wallet registers", SnFleetClaimState{Stage: SnFleetClaimStageNeedsWalletRegistration}, want{"register_in_wallet", "top200_claim_wallet_register_title", "top200_claim_wallet_register_body", "", "", "copy_command", "bittensor_manual_copy_command"}},
		{"the window", SnFleetClaimState{Stage: SnFleetClaimStageWaitingRegisterWindow}, want{"waiting_to_register", "top200_claim_window_title", "top200_claim_window_body", "", "", "", ""}},
		{"no device that can", SnFleetClaimState{Stage: SnFleetClaimStageNeedsDevice}, want{"needs_device", "top200_claim_needs_device_title", "top200_claim_needs_device_online", "", "", "", ""}},
		{"a device to update", SnFleetClaimState{Stage: SnFleetClaimStageNeedsDevice, StillToUpdate: 2}, want{"needs_device", "top200_claim_needs_device_title", "top200_claim_needs_device_update", "", "", "", ""}},
		{"a burn spike", SnFleetClaimState{Stage: SnFleetClaimStageWaitingBurn}, want{"waiting_cost", "top200_claim_cost_title", "top200_claim_cost_body", "", "", "", ""}},
		{"the top-up", SnFleetClaimState{Stage: SnFleetClaimStageWaitingTopUp}, want{"waiting_top_up", "top200_claim_top_up_title", "top200_claim_top_up_body", "", "", "", ""}},
		{"the sale", SnFleetClaimState{Stage: SnFleetClaimStageConverting}, want{"converting", "top200_claim_converting_title", "top200_claim_converting_body", "", "", "", ""}},
		{"no funds", SnFleetClaimState{Stage: SnFleetClaimStageNeedsFunds}, want{"needs_funds", "top200_claim_funds_title", "top200_claim_funds_body", "", "", "tap", "try_again"}},
		{"registering", SnFleetClaimState{Stage: SnFleetClaimStageRegistering}, want{"registering", "top200_claim_registering_title", "top200_claim_registering_body", "", "", "", ""}},
		{"choosing devices", SnFleetClaimState{Stage: SnFleetClaimStageChoosingDevices}, want{"choosing_devices", "top200_claim_choosing_title", "top200_claim_choosing_body", "", "", "", ""}},
		{"publishing", SnFleetClaimState{Stage: SnFleetClaimStageWaitingMirror}, want{"publishing", "top200_claim_publishing_title", "top200_claim_publishing_body", "", "", "", ""}},
		{"waiting for devices", SnFleetClaimState{Stage: SnFleetClaimStageWaitingDevices}, want{"waiting_devices", "top200_claim_devices_title", "top200_claim_devices_body", "", "", "", ""}},
		{"claimed", SnFleetClaimState{Stage: SnFleetClaimStageBound}, want{"claimed", "top200_claim_done_title", "top200_claim_done_body", "top200_claim_done_renew", warning, "", ""}},
		{"elsewhere", SnFleetClaimState{Stage: SnFleetClaimStageHotkeyElsewhere}, want{"elsewhere", "top200_claim_elsewhere_title", "top200_claim_elsewhere_body", "", "", "", ""}},
		{"failed", SnFleetClaimState{Stage: SnFleetClaimStageFailed, ErrorCode: SnFleetClaimErrorServer}, want{"failed", "top200_claim_failed_title", "top200_claim_error_server", "", "", "tap", "try_again"}},
	} {
		row.claim.ColdkeyAddress, row.claim.HotkeyAddress = coldkey, hotkey
		snapshot := testingFleetSnapshot(row.claim)
		got := want{snapshot.Screen, snapshot.TitleId, snapshot.BodyId, snapshot.DetailId, snapshot.WarningId, snapshot.Action, snapshot.ActionLabelId}
		if got != row.want {
			t.Errorf("%s:\n got %+v\nwant %+v", row.name, got, row.want)
		}
		if snapshot.ActionEnabled != (row.want.action != "") || snapshot.TileTaps != (row.want.screen == "ready") || !snapshot.Loaded || snapshot.Version != 7 {
			t.Errorf("%s: %+v", row.name, snapshot)
		}
		if snapshot.FundsDisclaimer != BittensorFundsDisclaimerFundsOnly {
			t.Errorf("%s: disclaimer %q", row.name, snapshot.FundsDisclaimer)
		}

		// while a tap is worked on, no button does anything
		busy := testingFleetSnapshot(row.claim, func(state *snFleetClaimViewState) { state.busy = true })
		if !busy.Busy || busy.ActionEnabled || busy.TileTaps {
			t.Errorf("%s, busy: %+v", row.name, busy)
		}
	}
}

// No stage, tap reason or error is left without a screen and texts.
func TestSnFleetClaimEveryStateHasAScreen(t *testing.T) {
	complete := func(name string, snapshot *SnFleetClaimSnapshot) {
		t.Helper()
		if snapshot.Screen == "" || snapshot.TitleId == "" || snapshot.BodyId == "" || (snapshot.Action == "") != (snapshot.ActionLabelId == "") {
			t.Errorf("%s: %+v", name, snapshot)
		}
	}
	for _, stage := range testingFleetClaimStages {
		claim := SnFleetClaimState{Stage: stage}
		switch stage {
		case SnFleetClaimStageNeedsTap:
			claim.TapReason = SnFleetClaimTapReasonFirst
		case SnFleetClaimStageFailed:
			claim.ErrorCode = SnFleetClaimErrorServer
		}
		complete(stage, testingFleetSnapshot(claim))
	}
	for _, code := range testingFleetClaimErrors {
		snapshot := testingFleetSnapshot(SnFleetClaimState{Stage: SnFleetClaimStageFailed, ErrorCode: code})
		complete(code, snapshot)
		// trying again changes neither of these
		if stays := code == SnFleetClaimErrorSecretStoreAbsent || code == SnFleetClaimErrorHotkeyOwnedElsewhere; stays != (snapshot.Action == SnFleetClaimActionNone) {
			t.Errorf("%s: action %q", code, snapshot.Action)
		}
	}
}

// A session that isn't the owner's can't claim, whatever the claim's stage: it may read
// it, and every button would be refused.
func TestSnFleetClaimOwnerOnly(t *testing.T) {
	for _, stage := range testingFleetClaimStages {
		snapshot := testingFleetSnapshot(SnFleetClaimState{Stage: stage, TapReason: SnFleetClaimTapReasonFirst}, func(state *snFleetClaimViewState) { state.owner = false })
		if want := map[bool]string{true: SnFleetClaimScreenClosed, false: SnFleetClaimScreenOwnerOnly}[stage == SnFleetClaimStageClosed]; snapshot.Screen != want || snapshot.Action != "" {
			t.Errorf("%s: %+v", stage, snapshot)
		}
	}
	// and nothing is said before the first answer
	loading := snFleetClaimSnapshotOf(&snFleetClaimViewState{}, 0)
	if loading.Loaded || loading.Screen != SnFleetClaimScreenLoading || loading.TitleId != "" || loading.Action != "" {
		t.Fatalf("%+v", loading)
	}
}

// What the texts take as arguments.
func TestSnFleetClaimScreenArguments(t *testing.T) {
	const coldkey, hotkey = "5Coldkey", "5Hotkey"
	claim := func(stage string, change func(claim *SnFleetClaimState)) SnFleetClaimState {
		state := SnFleetClaimState{Stage: stage, ColdkeyAddress: coldkey, HotkeyAddress: hotkey, Netuid: 25}
		change(&state)
		return state
	}

	funds := testingFleetSnapshot(claim(SnFleetClaimStageNeedsFunds, func(claim *SnFleetClaimState) { claim.FundsNeededRao = 2_666_167 }))
	// rounded up, so sending what it says is enough
	if funds.AmountText != "0.002667" || funds.AddressText != coldkey {
		t.Fatalf("%+v", funds)
	}

	all := testingFleetSnapshot(claim(SnFleetClaimStageNeedsTap, func(claim *SnFleetClaimState) {
		claim.TapReason = SnFleetClaimTapReasonConvertAll
		claim.ConvertAllAlphaRao, claim.ConvertAllTaoRao, claim.FundsNeededRao = 3_123_400_000, 12_345_000, 2_500_000
	}))
	if all.SoldText != "3.1234 SN25α" || all.ReceivedText != "0.012345 TAO" || all.AmountText != "0.002500" || all.AddressText != coldkey {
		t.Fatalf("%+v", all)
	}

	wallet := testingFleetSnapshot(claim(SnFleetClaimStageNeedsWalletRegistration, func(claim *SnFleetClaimState) { claim.RegisterCostRao = 2_500_000 }))
	if wallet.WalletCommand != "btcli subnets register --netuid 25 --hotkey "+hotkey || wallet.AmountText != "0.002500" || wallet.GuideUrl != "https://ur.io/docs/top200-claim-btcli" {
		t.Fatalf("%+v", wallet)
	}

	sign := testingFleetSnapshot(claim(SnFleetClaimStageNeedsWalletAuthorization, func(claim *SnFleetClaimState) { claim.WalletMessage = "sign this" }))
	if sign.WalletMessage != "sign this" || sign.WalletAddress != coldkey {
		t.Fatalf("%+v", sign)
	}

	owned := testingFleetSnapshot(claim(SnFleetClaimStageFailed, func(claim *SnFleetClaimState) { claim.ErrorCode = SnFleetClaimErrorHotkeyOwnedElsewhere }))
	if owned.GuideUrl == "" {
		t.Fatalf("%+v", owned)
	}

	opens := time.Date(2026, 12, 25, 13, 1, 0, 0, time.UTC)
	window := testingFleetSnapshot(claim(SnFleetClaimStageWaitingRegisterWindow, func(*SnFleetClaimState) {}), func(state *snFleetClaimViewState) { state.registerMillis = opens.UnixMilli() })
	if window.DateMillis != opens.Truncate(10*time.Minute).Add(10*time.Minute).UnixMilli() {
		t.Fatalf("%v", time.UnixMilli(window.DateMillis))
	}
	if unknown := testingFleetSnapshot(claim(SnFleetClaimStageWaitingRegisterWindow, func(*SnFleetClaimState) {})); unknown.DateMillis != 0 {
		t.Fatalf("%+v", unknown)
	}

	// progress only where devices are what it waits for
	for _, stage := range testingFleetClaimStages {
		snapshot := testingFleetSnapshot(claim(stage, func(claim *SnFleetClaimState) {
			claim.Chosen, claim.Ready, claim.Bound, claim.Refused, claim.StillToUpdate = 5, 4, 3, 1, 2
			claim.TapReason = SnFleetClaimTapReasonFirst
		}))
		shows := stage == SnFleetClaimStageWaitingMirror || stage == SnFleetClaimStageWaitingDevices || stage == SnFleetClaimStageBound
		if snapshot.ShowsProgress != shows || snapshot.Chosen != 5 || snapshot.Ready != 4 || snapshot.Bound != 3 || snapshot.Refused != 1 || snapshot.StillToUpdate != 2 {
			t.Errorf("%s: %+v", stage, snapshot)
		}
	}
}

// A device that stopped is what the claim waits for when it's the only one: neither
// updating it nor turning it on helps, and its own link does.
func TestSnFleetClaimNeedsTheStoppedDevice(t *testing.T) {
	snapshot := testingFleetSnapshot(SnFleetClaimState{Stage: SnFleetClaimStageNeedsDevice, StillToUpdate: 1}, func(state *snFleetClaimViewState) {
		state.device = snFleetClaimDeviceView{attached: true, state: SnFleetClaimDeviceStopped, textId: "top200_claim_device_stopped"}
	})
	if snapshot.BodyId != "top200_claim_needs_device_stopped" || snapshot.DeviceAction != SnFleetClaimDeviceActionRejoin || snapshot.DeviceActionLabelId != "top200_claim_rejoin" {
		t.Fatalf("%+v", snapshot)
	}
}

// This device's row: what it says, when, and what its link does.
func TestSnFleetClaimDeviceRow(t *testing.T) {
	next := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC).UnixMilli()
	epoch := snFleetClaimEpoch.Milliseconds()
	for _, row := range []struct {
		name   string
		in     snFleetClaimDeviceInputs
		state  string
		textId string
		date   int64
		action string
	}{
		{"never signed", snFleetClaimDeviceInputs{}, "", "", 0, ""},
		{"signed, from the next epoch", snFleetClaimDeviceInputs{bound: true, validFromEpoch: 8, validToEpoch: 19}, "joining", "top200_claim_device_joining", next, "leave"},
		{"signed, from the one after", snFleetClaimDeviceInputs{bound: true, validFromEpoch: 9, validToEpoch: 19}, "joining", "top200_claim_device_joining", next + epoch, "leave"},
		{"in the spot", snFleetClaimDeviceInputs{bound: true, validFromEpoch: 5, validToEpoch: 16}, "in", "top200_claim_device_in", next, "leave"},
		{"its last epoch is over", snFleetClaimDeviceInputs{bound: true, validFromEpoch: 1, validToEpoch: 6}, "", "", 0, ""},
		{"left, back next epoch", snFleetClaimDeviceInputs{left: true, leaveAccepted: true, leaveEpoch: 8, bound: true, validFromEpoch: 5, validToEpoch: 16}, "left", "top200_claim_device_left", next, "rejoin"},
		{"left, and back", snFleetClaimDeviceInputs{left: true, leaveAccepted: true, leaveEpoch: 7}, "left", "top200_claim_device_left_now", 0, "rejoin"},
		{"left before it was ever in", snFleetClaimDeviceInputs{left: true, leaveAccepted: true}, "left", "top200_claim_device_left_now", 0, "rejoin"},
		{"left, and the server hasn't heard", snFleetClaimDeviceInputs{left: true}, "leave_failed", "top200_claim_leave_failed", next, "leave"},
		{"a key it trusted changed", snFleetClaimDeviceInputs{stopped: true, bound: true, validFromEpoch: 5, validToEpoch: 16}, "stopped", "top200_claim_device_stopped", 0, "rejoin"},
	} {
		row.in.currentEpoch, row.in.nextEpochMillis = 7, next
		state, textId, date := snFleetClaimDeviceRowOf(&row.in)
		if state != row.state || textId != row.textId || date != row.date {
			t.Errorf("%s: %q %q %v, want %q %q %v", row.name, state, textId, time.UnixMilli(date), row.state, row.textId, time.UnixMilli(row.date))
		}
		view := snFleetClaimDeviceView{attached: true, state: state, textId: textId, date: date}
		snapshot := testingFleetSnapshot(SnFleetClaimState{Stage: SnFleetClaimStageBound}, func(state *snFleetClaimViewState) { state.device = view })
		if snapshot.DeviceAction != row.action || (snapshot.DeviceAction == "") != (snapshot.DeviceActionLabelId == "") {
			t.Errorf("%s: action %q", row.name, snapshot.DeviceAction)
		}
		// with no device attached the text stays, and there's nothing to press
		view.attached = false
		snapshot = testingFleetSnapshot(SnFleetClaimState{Stage: SnFleetClaimStageBound}, func(state *snFleetClaimViewState) { state.device = view })
		if snapshot.DeviceTextId != row.textId || snapshot.DeviceAction != "" {
			t.Errorf("%s, detached: %+v", row.name, snapshot)
		}
		// no date is shown that isn't known, and leaving asks about one
		row.in.nextEpochMillis = 0
		state, textId, date = snFleetClaimDeviceRowOf(&row.in)
		snapshot = testingFleetSnapshot(SnFleetClaimState{Stage: SnFleetClaimStageBound}, func(view *snFleetClaimViewState) {
			view.device = snFleetClaimDeviceView{attached: true, state: state, textId: textId, date: date}
		})
		if date != 0 || snapshot.DeviceAction == SnFleetClaimDeviceActionLeave || textId == "top200_claim_device_left" || textId == "top200_claim_device_joining" {
			t.Errorf("%s, with no date: %q %q %d %q", row.name, state, textId, date, snapshot.DeviceAction)
		}
	}
}

// How long until the claim is looked at again by itself.
func TestSnFleetClaimNextLook(t *testing.T) {
	settings := defaultSnFleetClaimViewSettings()
	at := func(stage string) *SnFleetClaimState { return &SnFleetClaimState{Stage: stage} }
	for _, row := range []struct {
		name          string
		claim         *SnFleetClaimState
		visible       bool
		failures      int
		same          int
		untilRegister time.Duration
		want          time.Duration
	}{
		{"watched, nothing under way", at(SnFleetClaimStageNeedsTap), true, 0, 0, 0, 5 * time.Minute},
		{"not watched, nothing under way", at(SnFleetClaimStageBound), false, 0, 0, 0, 6 * time.Hour},
		{"just sent", at(SnFleetClaimStageRegistering), false, 0, 0, 0, 15 * time.Second},
		{"standing still", at(SnFleetClaimStageRegistering), false, 0, 2, 0, time.Minute},
		{"standing still for long", at(SnFleetClaimStageConverting), true, 0, 60, 0, 2 * time.Minute},
		{"a wallet has it", at(SnFleetClaimStageNeedsWalletAuthorization), true, 0, 0, 0, 30 * time.Minute},
		{"the first failure", at(SnFleetClaimStageFailed), true, 1, 0, 0, time.Minute},
		{"many failures", at(SnFleetClaimStageFailed), true, 40, 0, 0, 30 * time.Minute},
		{"other devices, watched", at(SnFleetClaimStageWaitingDevices), true, 0, 0, 0, 2 * time.Minute},
		{"other devices, not watched", at(SnFleetClaimStageWaitingDevices), false, 0, 0, 0, 30 * time.Minute},
		{"the window in three days", at(SnFleetClaimStageWaitingRegisterWindow), true, 0, 0, 72 * time.Hour, 6 * time.Hour},
		{"the window in an hour", at(SnFleetClaimStageWaitingRegisterWindow), true, 0, 0, time.Hour, time.Hour},
		{"the window any moment", at(SnFleetClaimStageWaitingRegisterWindow), true, 0, 0, time.Second, 2 * time.Minute},
		{"past the window", at(SnFleetClaimStageWaitingRegisterWindow), true, 0, 0, -time.Hour, 30 * time.Minute},
	} {
		if got := settings.nextLook(row.claim, row.visible, row.failures, row.same, row.untilRegister); got != row.want {
			t.Errorf("%s: %v, want %v", row.name, got, row.want)
		}
	}
}

// The C++ binding names the fields after their json tags, and the snapshot is what an app
// logs or keeps: every field has a tag, and none can hold a secret.
func TestSnFleetClaimSnapshotFields(t *testing.T) {
	for _, value := range []any{SnFleetClaimSnapshot{}, BittensorConvertSnapshot{}} {
		kind := reflect.TypeOf(value)
		for i := range kind.NumField() {
			field := kind.Field(i)
			tag := field.Tag.Get("json")
			if tag == "" || tag != strings.ToLower(tag) || strings.Contains(tag, "omitempty") {
				t.Errorf("%s.%s has the tag %q", kind.Name(), field.Name, tag)
			}
			for _, secret := range []string{"phrase", "mnemonic", "seed", "secret"} {
				if strings.Contains(strings.ToLower(field.Name), secret) {
					t.Errorf("%s.%s", kind.Name(), field.Name)
				}
			}
		}
	}
	encoded, err := json.Marshal(testingFleetSnapshot(SnFleetClaimState{Stage: SnFleetClaimStageBound, HotkeyAddress: "5Hotkey"}))
	if err != nil || !strings.Contains(string(encoded), `"hotkey_address":"5Hotkey"`) || !strings.Contains(string(encoded), `"remind_at_millis":0`) {
		t.Fatalf("%s %v", encoded, err)
	}
}
