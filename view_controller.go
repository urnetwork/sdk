//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"sync"
	// "github.com/urnetwork/glog"
)

type ViewControllerManager interface {
	// Private prompts are answered only on a local device with a signer.
	OpenSidecarHumanInputViewController(owner *Sidecar) *SidecarHumanInputViewController

	// The local or paired Sidecar's privacy settings and run review.
	OpenSidecarPrivacyViewController(owner *Sidecar) *SidecarPrivacyViewController

	// An unbound file view, attached to a verified member before Start.
	OpenFileEditorViewController() *FileEditorViewController

	OpenLocationsViewController() *LocationsViewController

	OpenProviderLocationsViewController() *ProviderLocationsViewController

	// the Advanced editor's speed check (provider_speed_check.go)
	OpenProviderSpeedCheckViewController() *ProviderSpeedCheckViewController

	// the connect drawer's Advanced panel, its settings, carriers, exit filter
	// status and speed check in one (advanced_settings_view_controller.go)
	OpenAdvancedSettingsViewController() *AdvancedSettingsViewController

	// the connect screen's Optimize control (optimize_view_controller.go)
	OpenOptimizeViewController() *OptimizeViewController

	OpenConnectViewController() *ConnectViewController

	// the connect screen's pill stack, top right, following the connect
	// screen's controller (connect_pill_stack_view_controller.go)
	OpenConnectPillStackViewController(connectViewController *ConnectViewController) *ConnectPillStackViewController

	OpenWalletViewController() *WalletViewController

	OpenProvideViewController() *ProvideViewController

	OpenDevicesViewController() *DevicesViewController
	// the network's devices, to free a slot of the client limit for this
	// device and to manage them (manage_devices_view_controller.go)
	OpenManageDevicesViewController() *ManageDevicesViewController
	OpenClientSessionViewController() *ClientSessionViewController

	OpenPeerViewController() *PeerViewController

	OpenAccountViewController() *AccountViewController

	OpenFeedbackViewController() *FeedbackViewController

	OpenNetworkUserViewController() *NetworkUserViewController

	OpenAccountPreferencesViewController() *AccountPreferencesViewController

	OpenReferralCodeViewController() *ReferralCodeViewController

	OpenPointsLeaderboardViewController() *PointsLeaderboardViewController

	// the leaderboard's Data tab (data_leaderboard_view_controller.go)
	OpenDataLeaderboardViewController() *DataLeaderboardViewController

	OpenBlockActionViewController() *BlockActionViewController

	// the split rules screen, its editor, presets and the inspector's quick
	// actions (split_rules_view_controller.go)
	OpenSplitRulesViewController() *SplitRulesViewController

	// the app rules screen (app_split_view_controller.go)
	OpenAppSplitViewController() *AppSplitViewController

	// the plans a platform's split tunnel adapter applies
	// (split_tunnel_enforcement.go)
	OpenSplitTunnelEnforcement() *SplitTunnelEnforcement

	// the dns screen's live lookup list (dns_lookup_view_controller.go)
	OpenDnsLookupViewController() *DnsLookupViewController

	OpenPostQuantumIdentityViewController() *PostQuantumIdentityViewController

	OpenExtenderViewController() *ExtenderViewController

	// the hotspot proxy screen: its devices, their usage and the blocked
	// addresses (proxy_view_controller.go)
	OpenProxyViewController() *ProxyViewController

	OpenContractViewController() *ContractViewController

	OpenSubscriptionBalanceViewController() *SubscriptionBalanceViewController

	OpenProviderStatusViewController() *ProviderStatusViewController

	OpenCryptoInvoiceViewController() *CryptoInvoiceViewController

	OpenPlanChangeViewController() *PlanChangeViewController

	OpenTrialQuestionViewController() *TrialQuestionViewController

	// Deprecated: use the split client/provider entry points below.
	OpenContractDetailsViewController() *ContractDetailsViewController
	OpenClientContractDetailsViewController() *ContractDetailsViewController
	OpenProviderContractDetailsViewController() *ContractDetailsViewController

	CloseViewController(vc ViewController)

	Close()
}

// compile check that viewControllerManager conforms to ViewControllerManager
var _ ViewControllerManager = (*viewControllerManager)(nil)

type viewControllerManager struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	stateLock sync.Mutex

	openedViewControllers map[ViewController]bool
}

func newViewControllerManager(ctx context.Context, device Device) *viewControllerManager {
	cancelCtx, cancel := context.WithCancel(ctx)

	return &viewControllerManager{
		ctx:                   cancelCtx,
		cancel:                cancel,
		device:                device,
		openedViewControllers: map[ViewController]bool{},
	}
}

func (self *viewControllerManager) openViewController(vc ViewController) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.openedViewControllers[vc] = true
}

func (self *viewControllerManager) closeViewController(vc ViewController) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.openedViewControllers, vc)
}

// Open a view with this device's lifetime. The sidecar supplies the enrollment.
func (self *viewControllerManager) OpenFileEditorViewController() *FileEditorViewController {
	view := newFileEditorViewController(self.ctx)
	self.openViewController(view)
	return view
}

func (self *viewControllerManager) OpenLocationsViewController() *LocationsViewController {
	vm := newLocationsViewController(self.ctx, self.device)
	self.openViewController(vm)
	return vm
}

func (self *viewControllerManager) OpenProviderLocationsViewController() *ProviderLocationsViewController {
	vc := newProviderLocationsViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenProviderSpeedCheckViewController() *ProviderSpeedCheckViewController {
	vc := newProviderSpeedCheckViewController(self.ctx, self.device, defaultProviderSpeedCheckSettings())
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenAdvancedSettingsViewController() *AdvancedSettingsViewController {
	vc := newAdvancedSettingsViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenOptimizeViewController() *OptimizeViewController {
	vc := newOptimizeViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenConnectViewController() *ConnectViewController {
	vm := newConnectViewController(self.ctx, self.device)
	self.openViewController(vm)
	return vm
}

func (self *viewControllerManager) OpenConnectPillStackViewController(connectViewController *ConnectViewController) *ConnectPillStackViewController {
	vc := newConnectPillStackViewController(self.ctx, self.device, connectViewController)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenWalletViewController() *WalletViewController {
	vc := newWalletViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenProvideViewController() *ProvideViewController {
	vc := newProvideViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenDevicesViewController() *DevicesViewController {
	vc := newDevicesViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenManageDevicesViewController() *ManageDevicesViewController {
	vc := newManageDevicesViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenPeerViewController() *PeerViewController {
	vc := newPeerViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenAccountViewController() *AccountViewController {
	vc := newAccountViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenFeedbackViewController() *FeedbackViewController {
	vc := newFeedbackViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenNetworkUserViewController() *NetworkUserViewController {
	vc := newNetworkUserViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenAccountPreferencesViewController() *AccountPreferencesViewController {
	vc := newAccountPreferencesViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenReferralCodeViewController() *ReferralCodeViewController {
	vc := newReferralCodeViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenPointsLeaderboardViewController() *PointsLeaderboardViewController {
	vc := newPointsLeaderboardViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenDataLeaderboardViewController() *DataLeaderboardViewController {
	vc := newDataLeaderboardViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenBlockActionViewController() *BlockActionViewController {
	vc := newBlockActionViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenSplitRulesViewController() *SplitRulesViewController {
	vc := newSplitRulesViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenAppSplitViewController() *AppSplitViewController {
	vc := newAppSplitViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenSplitTunnelEnforcement() *SplitTunnelEnforcement {
	enforcement := newSplitTunnelEnforcement(self.ctx, self.device)
	self.openViewController(enforcement)
	return enforcement
}

func (self *viewControllerManager) OpenDnsLookupViewController() *DnsLookupViewController {
	vc := newDnsLookupViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenPostQuantumIdentityViewController() *PostQuantumIdentityViewController {
	vc := newPostQuantumIdentityViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenExtenderViewController() *ExtenderViewController {
	vc := newExtenderViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

// Opens the hotspot proxy screen's controller, owned by this manager until
// closed.
func (self *viewControllerManager) OpenProxyViewController() *ProxyViewController {
	vc := newProxyViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenContractViewController() *ContractViewController {
	vc := newContractViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenSubscriptionBalanceViewController() *SubscriptionBalanceViewController {
	vc := newSubscriptionBalanceViewController(self.ctx, self.device.GetApi())
	self.openViewController(vc)
	return vc
}

// Opens the provider status controller, owned by this manager until closed.
func (self *viewControllerManager) OpenProviderStatusViewController() *ProviderStatusViewController {
	vc := newProviderStatusViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

// Opens the crypto invoice controller on the device's api, saving the invoice
// and the payment method in the network space's local-state directory (the one
// a sign-out clears). Owned by this manager until closed.
func (self *viewControllerManager) OpenCryptoInvoiceViewController() *CryptoInvoiceViewController {
	vc := newCryptoInvoiceViewController(self.ctx, self.device.GetApi(), deviceLocalStorageDir(self.device))
	self.openViewController(vc)
	return vc
}

// Opens the controller of the screen that changes a monthly card plan to yearly.
// Owned by this manager until closed.
func (self *viewControllerManager) OpenPlanChangeViewController() *PlanChangeViewController {
	vc := newPlanChangeViewController(self.ctx, self.device.GetApi())
	self.openViewController(vc)
	return vc
}

// Opens the controller of the question after a free trial that didn't start.
// Owned by this manager until closed.
func (self *viewControllerManager) OpenTrialQuestionViewController() *TrialQuestionViewController {
	vc := newTrialQuestionViewController(self.ctx, self.device.GetApi())
	self.openViewController(vc)
	return vc
}

// OpenContractDetailsViewController preserves the pre-split controller for a
// compatibility release. It owns both feed controllers and exposes their
// aggregate projections through GetClientContractRows/GetProviderContractRows.
// Deprecated: use the split entry points.
func (self *viewControllerManager) OpenContractDetailsViewController() *ContractDetailsViewController {
	vc := newLegacyContractDetailsViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenClientContractDetailsViewController() *ContractDetailsViewController {
	vc := newContractDetailsViewController(self.ctx, self.device, false)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) OpenProviderContractDetailsViewController() *ContractDetailsViewController {
	vc := newContractDetailsViewController(self.ctx, self.device, true)
	self.openViewController(vc)
	return vc
}

func (self *viewControllerManager) CloseViewController(vc ViewController) {
	vc.Close()
	self.closeViewController(vc)
}

func (self *viewControllerManager) Close() {
	self.cancel()

	var vcs []ViewController
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		for vc, _ := range self.openedViewControllers {
			vcs = append(vcs, vc)
		}
		clear(self.openedViewControllers)
	}()

	for _, vc := range vcs {
		vc.Close()
	}
}

func (self *viewControllerManager) OpenClientSessionViewController() *ClientSessionViewController {
	vc := newClientSessionViewController(self.ctx, self.device)
	self.openViewController(vc)
	return vc
}
