//go:build !sidecar_page

package sdk

// device_local_transport_delay.go -- the transport quality of a local device
// (transport_delay.go): the getter, the listener, the samples and the connect
// state of each multi client generation, and the watch that turns the two
// windows into callbacks.
//
// applyDestination resets both windows for each multi client it builds and
// subscribes to the multi client's delay stats, which the transports of every
// window client publish (DELAY.md §9, D9); the provider client is not
// subscribed (D3). It also asks the window generator to report each window
// transport it builds, which the connect window watches until it closes
// (transport_connect.go). A sample lands on the transport goroutine that
// published it, and a transport report on the generator's setup path; neither
// may block, so each takes only its window's own lock, never the device's,
// and wakes watchTransportDelay, which evaluates both windows and calls the
// listeners. A device built with EnableTransportDelay off, which is every
// hosted device, subscribes to nothing, runs no watch and reads normal
// operation.

import (
	"time"

	"github.com/urnetwork/connect"
)

// GetTransportDelay is the transport quality of the device's window transports
// (Device.GetTransportDelay), as the watch last evaluated it, with NoNetwork as
// the host last reported it. Never nil.
func (self *DeviceLocal) GetTransportDelay() *TransportDelay {
	delay := self.transportDelay.get()
	delay.NoNetwork = self.noNetwork()
	return delay
}

// AddTransportDelayChangeListener subscribes to each change of either
// direction's quality level and of Fallback.
func (self *DeviceLocal) AddTransportDelayChangeListener(listener TransportDelayChangeListener) Sub {
	callbackId := self.transportDelayChangeListeners.Add(listener)
	return newSub(func() {
		self.transportDelayChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) transportDelayChanged(delay *TransportDelay) {
	for _, listener := range self.transportDelayChangeListeners.Get() {
		connect.HandleError(func() {
			listener.TransportDelayChanged(cloneTransportDelay(delay))
		})
	}
}

// Takes one delay sample of a window transport of the multi client generation
// connectionGeneration, on the transport goroutine that published it.
func (self *DeviceLocal) updateTransportDelayStats(
	connectionGeneration int64,
	multi *connect.RemoteUserNatMultiClient,
	stats *connect.TransportDelayStats,
) {
	if self.transportDelay.add(connectionGeneration, multi, stats, time.Now()) {
		self.notifyTransportDelay()
	}
}

// The window generator's part in the transport quality: every window client's
// transports offer the delay header and measure (connect/DELAY.md D3), and
// the generator reports each window transport it builds to the connect window
// of connectionGeneration. Nothing with EnableTransportDelay off.
func (self *DeviceLocal) applyWindowTransportDelaySettings(
	apiGeneratorSettings *connect.ApiMultiClientGeneratorSettings,
	connectionGeneration int64,
) {
	if !self.settings.EnableTransportDelay {
		return
	}
	apiGeneratorSettings.TransportDelay = connect.DefaultTransportDelaySettings()
	// on the generator's setup path, which the report must not block
	apiGeneratorSettings.PlatformTransportCreated = func(client *connect.Client, transport *connect.PlatformTransport) {
		if transport != nil {
			self.transportConnect.track(connectionGeneration, transport)
		}
	}
}

// Wakes watchTransportDelay. A wake already pending covers this one.
func (self *DeviceLocal) notifyTransportDelay() {
	select {
	case self.transportDelayNotify <- struct{}{}:
	default:
	}
}

// watchTransportDelay evaluates both windows on each new sample, each connect
// change, each reset, and once a second while any sample is live or the
// connect window reads a stall, so the level follows a growing stall and a
// direction returns to 0 without new traffic (D4). It also evaluates when the
// host reports the network coming or going (SetOffline). It calls the
// listeners when either direction's level, Fallback or NoNetwork changed since
// the last call (D7), outside every lock and never on a transport goroutine: the DeviceLocalRpc
// listener can wait on the reverse rpc's back pressure.
func (self *DeviceLocal) watchTransportDelay() {
	// the listeners start from normal operation, which is what the getter
	// reads before the first sample
	notified := noneTransportDelay()
	evaluateTimer := time.NewTimer(transportDelayEvaluateInterval)
	evaluateTimer.Stop()
	defer evaluateTimer.Stop()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.transportDelayNotify:
		case <-evaluateTimer.C:
		}
		now := time.Now()
		connectScore, connectLive := self.transportConnect.evaluate(now)
		delay, live := self.transportDelay.evaluateWithConnect(now, connectScore)
		// SetOffline wakes the watch, so the listeners hear the network come
		// and go along with the levels
		delay.NoNetwork = self.noNetwork()
		if live || connectLive {
			evaluateTimer.Reset(transportDelayEvaluateInterval)
		} else {
			evaluateTimer.Stop()
		}
		if transportDelayLevelChanged(notified, delay) {
			if transportDelayLogged(notified, delay) {
				self.logTransportDelay(delay, connectScore)
			}
			notified = delay
			// contain a panic to the emit: a failed emit must never end the watch
			connect.HandleError(func() {
				self.transportDelayChanged(delay)
			})
		}
	}
}

// Logs one line for a reading as it leaves or returns to normal operation and
// as the fallback comes and goes, with the carriers the window transports are
// on: which carrier the device was on when an app said that its connection was
// slow is otherwise in no log (owner report, 2026-12-03). Only levels, rates,
// delays and counts appear.
func (self *DeviceLocal) logTransportDelay(delay *TransportDelay, connectScore transportConnectScore) {
	if self.log == nil {
		return
	}
	self.log.Infof(
		"[device]transport delay up=%.2f down=%.2f fallback=%t up=%dbit/s,%dms down=%dbit/s,%dms stall=%dms dns=%t transports %s\n",
		delay.UpQuality,
		delay.DownQuality,
		delay.Fallback,
		delay.UpBitsPerSecond,
		delay.UpQueueDelayMillis,
		delay.DownBitsPerSecond,
		delay.DownQueueDelayMillis,
		connectScore.stall.Milliseconds(),
		connectScore.dnsCarried,
		self.transportConnect.logText(),
	)
}
