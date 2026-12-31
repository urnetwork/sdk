//go:build !sidecar_page

package sdk

// device_local_upgrade_mux.go -- making a connection's upgrade mux, and what the
// device does while it can't be made.
//
// The platform tunnel hands the system resolver stand-ins that only the mux
// answers, and the mux is what encrypts the lookups and blocks by name. So a
// connection whose settings ask for a mux never goes on without one, nor with
// plain resolvers in its place: those would show every name to the provider and
// leave blocking off, against the user's settings.
//
// The connection is held instead. Its multi client carries nothing (connect
// ApiMultiClientGenerator.SetDestinationHold), as while a device waits for its
// unique exit, so it stays the connection that has no provider yet: every
// platform shows it as connecting, and its traffic waits rather than taking the
// local route. The device makes the same connection again after a wait that
// doubles from MinRetryInterval to MaxRetryInterval, until its mux is made. Each
// failure is an error line with the count so far.

import (
	"context"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

type upgradeMuxHoldSettings struct {
	// the wait before the first new try, which doubles with each failure
	MinRetryInterval time.Duration
	MaxRetryInterval time.Duration
}

func defaultUpgradeMuxHoldSettings() *upgradeMuxHoldSettings {
	return &upgradeMuxHoldSettings{
		MinRetryInterval: 1 * time.Second,
		MaxRetryInterval: 30 * time.Second,
	}
}

// Guarded by the device's stateLock. The zero value holds nothing and uses the
// default settings.
type upgradeMuxHold struct {
	// the current connection has no mux though its settings ask for one
	held bool
	// how many muxes could not be made, for the life of the device
	failureCount int64
	// the wait before the last new try; zero once a mux was made
	retryInterval time.Duration
	// the closed mux of the last connection that had one, whose learned server
	// names the next mux takes
	priorUpgradeMux *connect.UpgradeMux
	settings        *upgradeMuxHoldSettings
	// when set, asked before each mux; its error is the mux's
	failForTest func() error
}

// A mux for a new connection, its tun's addresses held by the device's tunnel nat
// until unmap.
func (self *DeviceLocal) newUpgradeMuxWithLock(
	receive connect.ReceivePacketFunction,
) (upgradeMux *connect.UpgradeMux, unmap func(), err error) {
	if self.upgradeMuxHold.failForTest != nil {
		if err := self.upgradeMuxHold.failForTest(); err != nil {
			return nil, nil, err
		}
	}
	if self.upgradeMuxSettings.Dns != nil {
		// the device's dns byte budget bounds this mux's
		// resolvers (persistent across mux rebuilds)
		self.upgradeMuxSettings.Dns.MemoryTarget = self.dnsMemoryTarget
		// carry the learned DoH server ordering into the fresh resolvers
		self.upgradeMuxSettings.Dns.ServerStatsSeed = self.dohServerScoresSeed
		// the resolvers hold to the device's post quantum setting,
		// read at each lookup
		self.upgradeMuxSettings.Dns.PostQuantumRequired = self.postQuantumEncryption.Load
	}
	m, err := connect.NewUpgradeMux(
		self.ctx,
		connect.SourceId(self.clientId),
		protocol.ProvideMode_Network,
		self.settings.SendTimeout,
		receive,
		self.upgradeMuxSettings,
		self.log,
	)
	if err != nil {
		return nil, nil, err
	}
	unmap, err = self.tunnelNat.Map(m.LocalAddresses())
	if err != nil {
		// the device's tunnel nat would drop the mux's own connections
		m.Close()
		self.startLifecycleWorkerWithLock(func() {
			_ = m.WaitForPump(context.Background())
		})
		return nil, nil, err
	}
	return m, unmap, nil
}

// Ends what a held connection keeps for the next one: its mux is made, or the
// user or a close ended the connection. Returns the last mux, nil for none.
func (self *upgradeMuxHold) release() *connect.UpgradeMux {
	priorUpgradeMux := self.priorUpgradeMux
	self.held = false
	self.retryInterval = 0
	self.priorUpgradeMux = nil
	return priorUpgradeMux
}

// Holds the connection being made, whose mux could not be, and makes it again
// after the wait. priorUpgradeMux is the mux of the connection it replaces, nil
// for none. Returns the generator its multi client is to use.
func (self *DeviceLocal) holdForUpgradeMuxWithLock(
	generator connect.MultiClientGenerator,
	priorUpgradeMux *connect.UpgradeMux,
	err error,
) connect.MultiClientGenerator {
	hold := &self.upgradeMuxHold
	if priorUpgradeMux != nil {
		hold.priorUpgradeMux = priorUpgradeMux
	}
	settings := hold.settings
	if settings == nil {
		settings = defaultUpgradeMuxHoldSettings()
	}
	hold.held = true
	hold.failureCount += 1
	hold.retryInterval = min(max(2*hold.retryInterval, settings.MinRetryInterval), settings.MaxRetryInterval)
	self.log.Errorf(
		"[device]the upgrade mux could not be made, %d so far: the connection waits and is made again in %s: %s\n",
		hold.failureCount,
		hold.retryInterval,
		err,
	)

	generation := self.connectionGeneration
	retryInterval := hold.retryInterval
	self.startLifecycleWorkerWithLock(func() {
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(retryInterval):
		}
		self.reconnectHeldForUpgradeMux(generation)
	})

	if apiGenerator, ok := generator.(*connect.ApiMultiClientGenerator); ok {
		apiGenerator.SetDestinationHold(true)
		return apiGenerator
	}
	return &heldMultiClientGenerator{MultiClientGenerator: generator}
}

// Makes the held connection again while it is still the current one, as the
// network retry does (networkRetryConnect): under the lock every destination
// change takes, so the user's own connect or disconnect made in between wins,
// and nothing is saved.
func (self *DeviceLocal) reconnectHeldForUpgradeMux(generation int64) {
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
		location, specs, ok := func() (*ConnectLocation, *ProviderSpecList, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed || self.connectionGeneration != generation || !self.upgradeMuxHold.held {
				return nil, nil, false
			}
			return cloneConnectLocation(self.connectLocation), cloneProviderSpecList(self.destinationUserSpecs), true
		}()
		if !ok {
			return nil
		}
		// the same connection again: the providers the user removed stay
		// out (device_local_removed_providers.go)
		self.networkRetryRebuilding = true
		defer func() {
			self.networkRetryRebuilding = false
		}()
		notify, err := self.applyDestination(location, specs, true)
		if err != nil {
			return nil
		}
		return notify
	}()
	if notify != nil {
		notify()
	}
}

// A generator that gives no destination, for one that is not the api's own.
type heldMultiClientGenerator struct {
	connect.MultiClientGenerator
}

func (self *heldMultiClientGenerator) NextDestinations(
	count int,
	excludeDestinations []connect.MultiHopId,
	rankMode string,
) (map[connect.MultiHopId]connect.DestinationStats, error) {
	return map[connect.MultiHopId]connect.DestinationStats{}, nil
}
