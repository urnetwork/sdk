//go:build !sidecar_page

package sdk

// device_local_network_retry.go -- the device's retry of a failed connect when
// the network changes (network_retry.go): what counts as failed, and the
// connect the retry makes.
//
// A connect has failed when the user still wants a connection, its window gave
// up (zero providers past both of its outcome deadlines, WindowStatus.Failed:
// the state the connect screen shows Retry for), and the account is not out of
// balance, when the apps show Upgrade instead of Retry. The retry is the
// connect Retry makes (Device.Reconnect to the same location), so the connect
// screen follows it as it follows Retry: a new window, shown as connecting.

func (self *DeviceLocal) newNetworkRetry() *networkRetry {
	return newNetworkRetry(
		defaultNetworkRetrySettings(),
		defaultNetworkRetryClock(),
		networkRetryOwner{
			failed: self.networkRetryFailed,
			online: func() bool {
				return !self.noNetwork()
			},
			retry: self.networkRetryConnect,
			log:   self.log,
		},
	)
}

// The generation of the current connect, and whether it has failed in the way
// a retry is for.
func (self *DeviceLocal) networkRetryFailed() (int64, bool) {
	if self.ctx != nil && self.ctx.Err() != nil {
		return 0, false
	}
	var generation int64
	wantsConnect := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		generation = self.connectionGeneration
		wantsConnect = self.connectLocation != nil
	}()
	if !wantsConnect {
		return generation, false
	}
	if contractStatus := self.GetContractStatus(); contractStatus != nil && contractStatus.InsufficientBalance {
		return generation, false
	}
	if windowFailed := self.testingNetworkRetryWindowFailed.Load(); windowFailed != nil {
		return generation, (*windowFailed)()
	}
	return generation, self.GetWindowStatus().Failed
}

// Connects again to the current location, as Retry does, while the generation
// that failed is still the current one. The check and the connect run under
// the lock every destination change takes, so the user's own connect or
// disconnect made in between always wins. Nothing is saved: the location is
// the one already saved.
func (self *DeviceLocal) networkRetryConnect(generation int64) bool {
	notify := func() func() {
		self.preferenceMutationLock.Lock()
		defer self.preferenceMutationLock.Unlock()
		if self.authPublication != nil {
			release := self.authPublication.Begin()
			if release == nil {
				// signing out or closing
				return nil
			}
			defer release()
		}
		location := func() *ConnectLocation {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.connectionGeneration != generation || self.connectLocation == nil {
				return nil
			}
			return cloneConnectLocation(self.connectLocation)
		}()
		if location == nil {
			return nil
		}
		// the same connection again: the providers the user removed stay
		// out (device_local_removed_providers.go)
		self.networkRetryRebuilding = true
		defer func() {
			self.networkRetryRebuilding = false
		}()
		notify, err := self.applyDestination(location, locationProviderSpecs(location), true)
		if err != nil {
			return nil
		}
		return notify
	}()
	if notify == nil {
		return false
	}
	notify()
	return true
}

// The user changed the connect: Retry or another connect (a rebuild), or a
// disconnect. The automatic retries start over. An implicit replay of the same
// location, which the device rpc and the apps make all the time, is not one.
func (self *DeviceLocal) networkRetryUserConnect(location *ConnectLocation, rebuild bool) {
	if self.networkRetry != nil && (rebuild || location == nil) {
		self.networkRetry.reset()
	}
}

// A provider of the current window was added: the connect worked, and the
// automatic retries start over.
func (self *DeviceLocal) networkRetryConnected() {
	if self.networkRetry != nil {
		self.networkRetry.reset()
	}
}
