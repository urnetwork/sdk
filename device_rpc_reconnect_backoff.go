//go:build !sidecar_page

package sdk

import (
	"errors"
	"net/http"
	"time"

	"github.com/urnetwork/connect"
)

// How long a DeviceRemote waits before its next attempt (DeviceRemote.run).
//
// Every attempt starts at least RpcReconnectTimeout after the one before it.
// Attempts that fail in a row wait longer: each failure doubles the wait from
// RpcReconnectTimeout up to RpcReconnectFailureMaxTimeout, so a remote that
// cannot reach its host does not retry at the full pace for as long as that
// lasts. A state change (Sync, a queued setting) still ends this wait early,
// so an explicit retry is not held back.
//
// A dial the host refused for good (deviceRpcDialRefused) waits
// RpcRefusedReconnectTimeout, doubling with each refusal in a row up to
// RpcRefusedReconnectMaxTimeout. The same dialer gets the same answer, so a
// state change does not end this wait; only a new dialer does. On 2026-12-08
// the remotes of removed hosted proxies retried /device-rpc about 2.7 times a
// second each, at the fixed pace, for minutes.
//
// A dial refused while the network's plan has no hosted proxies
// (deviceRpcDialPlanRefused) waits RpcRefusedReconnectTimeout each time, without
// doubling: an upgrade changes the answer for the same dialer, and nothing tells
// the remote of it.
//
// An attempt that syncs, and a new dialer, start again from
// RpcReconnectTimeout. Owned by the run goroutine.
type deviceRemoteReconnectBackoff struct {
	settings *deviceRpcSettings

	// attempts in a row that failed before they synced
	failureCount int
	// dials in a row the host refused for good
	refusalCount int
}

func newDeviceRemoteReconnectBackoff(settings *deviceRpcSettings) *deviceRemoteReconnectBackoff {
	return &deviceRemoteReconnectBackoff{
		settings: settings,
	}
}

// An attempt synced with the device.
func (self *deviceRemoteReconnectBackoff) synced() {
	self.failureCount = 0
	self.refusalCount = 0
}

// The dialer changed, so the next attempt asks anew.
func (self *deviceRemoteReconnectBackoff) reset() {
	self.failureCount = 0
	self.refusalCount = 0
}

// An attempt failed before it synced.
func (self *deviceRemoteReconnectBackoff) failed() {
	self.failureCount += 1
	self.refusalCount = 0
}

// The host refused the dial for good.
func (self *deviceRemoteReconnectBackoff) refused() {
	if self.settings.RpcRefusedReconnectTimeout <= 0 {
		// non-positive waits a refusal out like any failure
		self.failed()
		return
	}
	self.refusalCount += 1
	self.failureCount = 0
}

// The host refused the dial for the network's plan, which can change.
func (self *deviceRemoteReconnectBackoff) planRefused() {
	self.refusalCount = 0
	self.refused()
}

// The wait from the start of the last attempt to the start of the next, and
// whether a state change may end it early.
func (self *deviceRemoteReconnectBackoff) wait() (time.Duration, bool) {
	if 0 < self.refusalCount {
		return deviceRemoteDoubledTimeout(
			self.settings.RpcRefusedReconnectTimeout,
			self.refusalCount-1,
			self.settings.RpcRefusedReconnectMaxTimeout,
		), false
	}
	if 0 < self.failureCount {
		return deviceRemoteDoubledTimeout(
			self.settings.RpcReconnectTimeout,
			self.failureCount-1,
			self.settings.RpcReconnectFailureMaxTimeout,
		), true
	}
	return self.settings.RpcReconnectTimeout, true
}

// timeout doubled count times, at most maxTimeout. A maxTimeout not above
// timeout keeps timeout.
func deviceRemoteDoubledTimeout(timeout time.Duration, count int, maxTimeout time.Duration) time.Duration {
	if timeout <= 0 || maxTimeout <= timeout {
		return timeout
	}
	for range count {
		if maxTimeout/2 < timeout {
			return maxTimeout
		}
		timeout *= 2
	}
	return timeout
}

// A channel that fires once wait has passed since start, at once when it has.
func deviceRemoteWaitAfter(start time.Time, wait time.Duration) <-chan time.Time {
	remaining := wait - time.Since(start)
	if 0 < remaining {
		return time.After(remaining)
	}
	c := make(chan time.Time)
	close(c)
	return c
}

// Whether the host refused the dial for good: the upgrade was answered 401 or
// 410 (connect.HTTPUpgradeError). The proxy answers a signed proxy id whose
// proxy is gone (its client no longer active, or its configuration removed)
// with 401 and the code proxy_gone (server proxy/proxy_gone.go), and a
// credential that does not verify with a bare 401. Either way the same dialer
// gets the same answer.
//
// Only a framed upgrade's refusal carries its status: a refused WebSocket
// handshake reaches the sdk without one, and a browser never sees it. There the
// failure backoff bounds the retries instead.
func deviceRpcDialRefused(err error) bool {
	var upgradeErr *connect.HTTPUpgradeError
	if !errors.As(err, &upgradeErr) || upgradeErr == nil {
		return false
	}
	switch upgradeErr.StatusCode {
	case http.StatusUnauthorized, http.StatusGone:
		return true
	default:
		return false
	}
}

// Whether the host refused the dial for the network's plan: the upgrade was
// answered 403, which /device-rpc answers only while the plan has no hosted
// proxies (code proxy_pro_required, server proxy/hosted_proxy_plan.go). As for a
// refusal for good, only a framed upgrade's refusal carries its status.
func deviceRpcDialPlanRefused(err error) bool {
	var upgradeErr *connect.HTTPUpgradeError
	return errors.As(err, &upgradeErr) && upgradeErr != nil && upgradeErr.StatusCode == http.StatusForbidden
}
