// A program that uses names of earlier releases which no longer do anything,
// or which the next module path removes. It builds as long as the names stay
// as they were, and goes with them.
package releasednames

import (
	"testing"

	"github.com/urnetwork/sdk/v2026"
)

func use(...any) {}

func TestDeprecatedNamesStillBuild(t *testing.T) {
	settings := sdk.DefaultDeviceLocalSettings()
	settings.ProviderSendBorrowByteCount = int64(1)
	settings.ProviderFamilyTransportsWhileNotProviding = true

	use(sdk.ReliabilitySettings{
		QuarantineGroupFollow:   true,
		GroupFollowWindowMillis: int64(1),
	})

	for _, mode := range []string{sdk.ExtenderGossipModeAuto, sdk.ExtenderGossipModeFeed, sdk.ExtenderGossipModeMember} {
		if normal := sdk.NormalExtenderGossipMode(mode); normal != mode {
			t.Errorf("the mode %q became %q", mode, normal)
		}
	}

	use(sdk.FeedbackSendArgs{
		Uses: &sdk.FeedbackSendUses{Personal: true, Business: true},
		Needs: &sdk.FeedbackSendNeeds{
			Private: true, Safe: true, Global: true, Collaborate: true, AppControl: true,
			BlockDataBrokers: true, BlockAds: true, Focus: true, ConnectServers: true,
			RunServers: true, PreventCyber: true, Audit: true, ZeroTrust: true, Visualize: true,
		},
	})

	transfer := sdk.NewWalletCircleTransferOutArgs("address", sdk.NanoCents(1), true)
	use(transfer.RequestId, transfer.ToAddress, transfer.AmountUsdcNanoCents, transfer.Terms)
	use(sdk.ErrWalletCircleTransferRequestId, sdk.CircleUserToken{}, sdk.CircleWalletInfo{},
		sdk.WalletBalanceResult{}, sdk.WalletCircleInitResult{}, sdk.WalletCircleInitError{},
		sdk.WalletCircleTransferOutResult{}, sdk.WalletCircleTransferOutError{})
	use(sdk.FindProvidersResult{}, sdk.UpgradeGuestResult{}, sdk.UpgradeGuestNetwork{},
		sdk.UpgradeGuestResultVerification{}, sdk.UpgradeGuesteResultError{},
		sdk.UpgradeGuestExistingResult{}, sdk.UpgradeGuestExistingNetwork{},
		sdk.UpgradeGuestExistingResultVerification{}, sdk.UpgradeGuesteExistingResultError{})
}

// Never called: the methods need a running device or space.
func _(device *sdk.DeviceLocal, space *sdk.NetworkSpace, state *sdk.LocalState, api *sdk.Api) {
	device.SetTransferDiagLaneRule(true)
	var _ bool = device.TransferDiagLaneRule()

	space.SetExtenderGossipMode(space.GetExtenderGossipMode())
	var _ error = state.SetExtenderGossipMode(state.GetExtenderGossipMode())

	var findLocations sdk.FindLocationsCallback
	api.FindLocations(&sdk.FindLocationsArgs{}, findLocations)
	var findProviders sdk.FindProvidersCallback
	api.FindProviders(&sdk.FindProvidersArgs{}, findProviders)
	var upgradeGuest sdk.UpgradeGuestCallback
	api.UpgradeGuest(&sdk.UpgradeGuestArgs{}, upgradeGuest)
	var upgradeGuestExisting sdk.UpgradeGuestExistingCallback
	api.UpgradeGuestExisting(&sdk.UpgradeGuestExistingArgs{}, upgradeGuestExisting)
	var walletBalance sdk.WalletBalanceCallback
	api.WalletBalance(walletBalance)
	var walletInit sdk.WalletCircleInitCallback
	api.WalletCircleInit(walletInit)
	var walletTransferOut sdk.WalletCircleTransferOutCallback
	api.WalletCircleTransferOut(&sdk.WalletCircleTransferOutArgs{}, walletTransferOut)
}
