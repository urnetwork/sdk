//go:build !sidecar_page

package sdk

// device_remote_extender_always.go -- always use extenders through a remote
// device (EXTENDER-ALWAYS.md). The device owns the setting
// (device_local_extender_always.go): a write goes through the rpc when the
// device can be reached and is queued for the next sync when it cannot, as the
// ad blocker setting is, and the remote keeps the app's record in the app's
// local state, which the next remote queues for its device
// (device_remote_saved_settings.go). That is what carries the setting across a
// restart of the windows service and the linux daemon, which build a new
// device per session and load no preferences. A remote to a hosted device
// neither writes nor queues it. What the app sets through a remote reaches the
// app process's own strategy too, for its own api calls.

// SetAlwaysUseExtenders writes the setting through to the device, which saves
// and applies it at once. A device process too old to have the setter drops
// the write rather than queue it, since a queued value would replay on every
// reconnect; the app's record is kept either way.
func (self *DeviceRemote) SetAlwaysUseExtenders(alwaysUseExtenders bool) {
	if self.hostedIncompatibleGuarded("SetAlwaysUseExtenders") {
		return
	}
	// the app's record, saved at the call as the setter saved it before the
	// remote that follows this one reads it (device_remote_saved_settings.go)
	var save func()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"AlwaysUseExtenders",
		func() bool {
			self.state.AlwaysUseExtenders.Set(alwaysUseExtenders)
			self.lastKnownState.AlwaysUseExtenders.Set(alwaysUseExtenders)
			save = self.learnAlwaysUseExtendersWithLock(alwaysUseExtenders, deviceRemoteSettingSet)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetAlwaysUseExtenders", alwaysUseExtenders, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				self.state.AlwaysUseExtenders.Unset()
			case rpcMissingMethodError(err):
				self.state.AlwaysUseExtenders.Unset()
				self.log.Infof("[dr]always use extenders dropped: the device process has no setter")
			}
			self.lastKnownState.AlwaysUseExtenders.Set(alwaysUseExtenders)
			return nil
		},
	)
	if save != nil {
		save()
	}
	// the app process's own api calls follow it as well
	// (NetworkSpace.followAlwaysUseExtenders)
	if self.networkSpace != nil && self.networkSpace.clientStrategy != nil {
		self.networkSpace.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
	}
}

// GetAlwaysUseExtenders answers the setting of the device: a write queued for
// the device is its value once delivered, else the last value known, which a
// read in the background refreshes (device_remote_getter_read.go), else off.
func (self *DeviceRemote) GetAlwaysUseExtenders() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.state.AlwaysUseExtenders.IsSet {
		return self.state.AlwaysUseExtenders.Value
	}
	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetAlwaysUseExtenders",
		func() any {
			return self.state.AlwaysUseExtenders.Get(self.lastKnownState.AlwaysUseExtenders.Get(false))
		},
		func(alwaysUseExtenders bool) func() {
			self.lastKnownState.AlwaysUseExtenders.Set(alwaysUseExtenders)
			return self.learnAlwaysUseExtendersWithLock(alwaysUseExtenders, deviceRemoteSettingReported)
		},
		nil,
		// the extender panel shows it beside the status
		func() {
			deviceRemoteTellListeners(
				self,
				self.extenderStatusChangeListeners,
				self.extenderStatusWithLock,
				ExtenderStatusChangeListener.ExtenderStatusChanged,
			)
		},
	)
	return self.lastKnownState.AlwaysUseExtenders.Get(false)
}

// Returns the save of a setting the remote learned, to run once stateLock is
// released, or nil. The caller keeps the value as last known. Must be called
// with stateLock.
func (self *DeviceRemote) learnAlwaysUseExtendersWithLock(
	alwaysUseExtenders bool,
	source deviceRemoteSettingSource,
) func() {
	setting := &self.savedSettings.alwaysUseExtenders
	asyncLocalState, revision, save := self.learnSavedSettingWithLock(setting, source, self.state.AlwaysUseExtenders.IsSet)
	if !save {
		return nil
	}
	return func() {
		self.saveSavedSetting(asyncLocalState, setting, "always use extenders", revision, func(localState *LocalState) error {
			return localState.saveCatalogPreferenceWithLock(alwaysUseExtendersPreference, alwaysUseExtenders)
		})
	}
}
