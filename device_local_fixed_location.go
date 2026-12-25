//go:build !sidecar_page

package sdk

// A hosted device whose host fixes its location
// (DeviceLocalSettings.FixedConnectLocation) keeps the location it was created
// with, whatever its remotes ask. A remote can disconnect the device, and
// connect it again to the same location; any other destination is ignored, and
// the connect location listeners hear the one in force again. The host moves
// the device itself (SetConnectLocation), as when a proxy's exit is replaced.
//
// Every destination of a remote passes setRemoteDestinationDeferred:
// SetConnectLocation, SetDestination, Reconnect and RemoveDestination, and the
// destination and location of a sync. A fixed IP's backup is a location too, so
// every profile of a remote passes remotePerformanceProfile. A hosted device
// restores no stored location (withOwnedPreferenceStore).

// setDestinationCheckedDeferred for a destination a remote asks for.
func (self *DeviceLocal) setRemoteDestinationDeferred(
	location *ConnectLocation,
	specs *ProviderSpecList,
	rebuild bool,
) (func(), error) {
	fixedConnectLocation := self.settings.FixedConnectLocation
	if fixedConnectLocation == nil {
		return self.setDestinationCheckedDeferred(location, specs, rebuild)
	}
	self.networkRetryUserConnect(location, rebuild)
	return self.mutateLocalPreferenceDeferred("connect-location", func(*LocalState) error {
		return nil
	}, func() (func(), error) {
		requestedSpecs := toConnectProviderSpecs(specs)
		if location == nil && len(requestedSpecs) == 0 {
			return self.applyDestination(nil, nil, rebuild)
		}
		// read under the lock every destination change takes, so a remote
		// never puts back a location the host has just replaced
		fixedLocation := fixedConnectLocation()
		fixedSpecs := locationProviderSpecs(fixedLocation)
		if fixedLocation == nil ||
			providerSpecsFingerprint(requestedSpecs) != providerSpecsFingerprint(toConnectProviderSpecs(fixedSpecs)) {
			self.log.Infof("[device]the location is fixed: another destination ignored\n")
			return func() {
				self.connectLocationChanged(self.GetConnectLocation())
			}, nil
		}
		return self.applyDestination(fixedLocation, fixedSpecs, rebuild)
	})
}

func (self *DeviceLocal) setRemoteDestination(location *ConnectLocation, specs *ProviderSpecList, rebuild bool) error {
	notify, err := self.setRemoteDestinationDeferred(location, specs, rebuild)
	if notify != nil {
		notify()
	}
	return err
}

// Sync defers this operation's notification until its service lock is released.
func (self *DeviceLocal) setRemoteConnectLocationDeferred(location *ConnectLocation, rebuild bool) (func(), error) {
	return self.setRemoteDestinationDeferred(location, locationProviderSpecs(location), rebuild)
}

// The profile the device takes for one a remote sets. While the location is
// fixed, a remote can remove the fixed IP's backup, not name another.
func (self *DeviceLocal) remotePerformanceProfile(performanceProfile *PerformanceProfile) *PerformanceProfile {
	if self.settings.FixedConnectLocation == nil || performanceProfile == nil || performanceProfile.FixedIpBackup == nil {
		return performanceProfile
	}
	var backup *FixedIpBackupSpec
	if current := self.GetPerformanceProfile(); current != nil {
		backup = current.FixedIpBackup
	}
	if backup != nil && *backup == *performanceProfile.FixedIpBackup {
		return performanceProfile
	}
	kept := clonePerformanceProfile(performanceProfile)
	kept.FixedIpBackup = backup
	return kept
}
