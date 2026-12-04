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
	var save func()
	func() {
		defer self.lockCommand()()

		if self.service == nil {
			self.state.AlwaysUseExtenders.Set(alwaysUseExtenders)
		} else {
			err := deviceRemoteRpcVoid(self, func(rpcService *rpcClient, rpcCleanup func()) error {
				return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetAlwaysUseExtenders", alwaysUseExtenders, rpcCleanup)
			})
			switch {
			case err == nil:
				self.state.AlwaysUseExtenders.Unset()
			case rpcMissingMethodError(err):
				self.state.AlwaysUseExtenders.Unset()
				self.log.Infof("[dr]always use extenders dropped: the device process has no setter")
			default:
				self.state.AlwaysUseExtenders.Set(alwaysUseExtenders)
			}
		}
		self.lastKnownState.AlwaysUseExtenders.Set(alwaysUseExtenders)
		save = self.learnAlwaysUseExtendersWithLock(alwaysUseExtenders, deviceRemoteSettingSet)
	}()
	if save != nil {
		save()
	}
	// the app process's own api calls follow it as well
	// (NetworkSpace.followAlwaysUseExtenders)
	if self.networkSpace != nil && self.networkSpace.clientStrategy != nil {
		self.networkSpace.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
	}
}

// GetAlwaysUseExtenders reads the setting through to the device. A write
// queued for the device is its value once delivered; a device that cannot be
// reached reads the last value known, else off.
func (self *DeviceRemote) GetAlwaysUseExtenders() bool {
	var save func()
	alwaysUseExtenders := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.state.AlwaysUseExtenders.IsSet {
			return self.state.AlwaysUseExtenders.Value
		}
		if self.service != nil {
			alwaysUseExtenders, current, err := deviceRemoteReadRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
				return rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.GetAlwaysUseExtenders", rpcCleanup)
			})
			if err == nil {
				if current {
					self.lastKnownState.AlwaysUseExtenders.Set(alwaysUseExtenders)
					save = self.learnAlwaysUseExtendersWithLock(alwaysUseExtenders, deviceRemoteSettingReported)
				}
				return alwaysUseExtenders
			}
		}
		return self.lastKnownState.AlwaysUseExtenders.Get(false)
	}()
	if save != nil {
		save()
	}
	return alwaysUseExtenders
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
