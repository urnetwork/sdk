//go:build !ios_extension && !sidecar_page

package sdk

// The concrete close entry points keep foreign-language bindings type-safe.
// ViewController is an interface, which the C++ binding represents as a callback
// bundle rather than as the original controller handle. Calling Close directly
// stops the controller but cannot remove it from the manager's ownership map.
// These methods preserve the concrete handle all the way back to Go, so repeated
// presentation suspend/resume cycles stay ownership- and memory-bounded.

func (self *viewControllerManager) CloseConnectViewController(vc *ConnectViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a pill stack controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseConnectPillStackViewController(vc *ConnectPillStackViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseContractViewController(vc *ContractViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseContractDetailsViewController(vc *ContractDetailsViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseBlockActionViewController(vc *BlockActionViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseDnsLookupViewController(vc *DnsLookupViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseLocationsViewController(vc *LocationsViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseProviderLocationsViewController(vc *ProviderLocationsViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) ClosePeerViewController(vc *PeerViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseDevicesViewController(vc *DevicesViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseManageDevicesViewController(vc *ManageDevicesViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) ClosePostQuantumIdentityViewController(
	vc *PostQuantumIdentityViewController,
) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) ClosePointsLeaderboardViewController(vc *PointsLeaderboardViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a Data tab controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseDataLeaderboardViewController(vc *DataLeaderboardViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a referral controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseReferralCodeViewController(vc *ReferralCodeViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a provider status controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseProviderStatusViewController(vc *ProviderStatusViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

func (self *viewControllerManager) CloseClientSessionViewController(vc *ClientSessionViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a hotspot proxy controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseProxyViewController(vc *ProxyViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a crypto invoice controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseCryptoInvoiceViewController(vc *CryptoInvoiceViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// A concrete close preserves the original controller handle across
// foreign bindings and releases this device manager's ownership.
func (self *viewControllerManager) CloseFileEditorViewController(view *FileEditorViewController) {
	if view != nil {
		self.CloseViewController(view)
	}
}

// Closes a plan change controller this manager opened; nil is a no-op.
func (self *viewControllerManager) ClosePlanChangeViewController(vc *PlanChangeViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}

// Closes a trial question controller this manager opened; nil is a no-op.
func (self *viewControllerManager) CloseTrialQuestionViewController(vc *TrialQuestionViewController) {
	if vc != nil {
		self.CloseViewController(vc)
	}
}
