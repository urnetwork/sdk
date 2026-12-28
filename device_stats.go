//go:build !sidecar_page

package sdk

import (
	"sync"
	"time"
)

type DeviceStats struct {
	stateLock                 sync.Mutex
	connectEnabled            bool
	connectStartTime          time.Time
	connectCount              int
	netConnectDuration        time.Duration
	maxConnectDuration        time.Duration
	netRemoteSendByteCount    ByteCount
	netRemoteReceiveByteCount ByteCount

	successConnectDuration time.Duration
	successByteCount       ByteCount
}

func newDeviceStats() *DeviceStats {
	return &DeviceStats{
		connectEnabled:            false,
		connectStartTime:          time.Time{},
		connectCount:              0,
		netConnectDuration:        time.Duration(0),
		maxConnectDuration:        time.Duration(0),
		netRemoteSendByteCount:    ByteCount(0),
		netRemoteReceiveByteCount: ByteCount(0),

		successConnectDuration: 120 * time.Second,
		successByteCount:       ByteCount(64 * 1024 * 1024),
	}
}

func (self *DeviceStats) GetConnectCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.connectCount
}

func (self *DeviceStats) GetNetConnectDurationSeconds() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return int(self.netConnectDuration / time.Second)
}

func (self *DeviceStats) GetMaxConnectDurationSeconds() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return int(self.maxConnectDuration / time.Second)
}

func (self *DeviceStats) GetNetRemoteSendByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.netRemoteSendByteCount
}

func (self *DeviceStats) GetNetRemoteReceiveByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.netRemoteReceiveByteCount
}

func (self *DeviceStats) GetUserSuccess() bool {
	// consider the user successful when all of
	// - max connect time is longer than 30m
	// - receive byte count more than 64mib

	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	connectTimeCondition := self.successConnectDuration <= self.netConnectDuration || self.connectEnabled && self.connectStartTime.Add(self.successConnectDuration-self.netConnectDuration).Before(time.Now())
	receiveByteCountCondition := self.successByteCount <= self.netRemoteReceiveByteCount
	return connectTimeCondition && receiveByteCountCondition
}

func (self *DeviceStats) UpdateConnect(connectEnabled bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	now := time.Now()

	if self.connectEnabled {
		self.connectCount += 1
		connectDuration := now.Sub(self.connectStartTime)
		if self.maxConnectDuration < connectDuration {
			self.maxConnectDuration = connectDuration
		}
		self.netConnectDuration += connectDuration
	}

	if connectEnabled {
		self.connectStartTime = now
		self.connectEnabled = true
	} else {
		self.connectEnabled = false
	}
}

func (self *DeviceStats) UpdateRemoteReceive(remoteReceiveByteCount ByteCount) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.netRemoteReceiveByteCount += remoteReceiveByteCount
}

func (self *DeviceStats) UpdateRemoteSend(remoteSendByteCount ByteCount) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.netRemoteSendByteCount += remoteSendByteCount
}

// DeviceStatsRpc is the explicit gob mirror of DeviceStats, whose fields are
// unexported: gob has nothing to send for it. The mobile bindings take it in as
// an exported type, so its byte counts are int64 and not ByteCount: the Java
// that gobind writes for an alias of a number doesn't compile.
//
//gomobile:noexport
type DeviceStatsRpc struct {
	ConnectEnabled     bool
	ConnectStartTime   time.Time
	ConnectCount       int
	NetConnectDuration time.Duration
	MaxConnectDuration time.Duration
	// spelled int64, not ByteCount: gobind sees an alias here and makes Java that doesn't compile
	NetRemoteSendByteCount    int64
	NetRemoteReceiveByteCount int64

	SuccessConnectDuration time.Duration
	SuccessByteCount       int64
}

func newDeviceStatsRpc(stats *DeviceStats) *DeviceStatsRpc {
	stats.stateLock.Lock()
	defer stats.stateLock.Unlock()

	return &DeviceStatsRpc{
		ConnectEnabled:            stats.connectEnabled,
		ConnectStartTime:          stats.connectStartTime,
		ConnectCount:              stats.connectCount,
		NetConnectDuration:        stats.netConnectDuration,
		MaxConnectDuration:        stats.maxConnectDuration,
		NetRemoteSendByteCount:    stats.netRemoteSendByteCount,
		NetRemoteReceiveByteCount: stats.netRemoteReceiveByteCount,

		SuccessConnectDuration: stats.successConnectDuration,
		SuccessByteCount:       stats.successByteCount,
	}
}

func (self *DeviceStatsRpc) toDeviceStats() *DeviceStats {
	return &DeviceStats{
		connectEnabled:            self.ConnectEnabled,
		connectStartTime:          self.ConnectStartTime,
		connectCount:              self.ConnectCount,
		netConnectDuration:        self.NetConnectDuration,
		maxConnectDuration:        self.MaxConnectDuration,
		netRemoteSendByteCount:    self.NetRemoteSendByteCount,
		netRemoteReceiveByteCount: self.NetRemoteReceiveByteCount,

		successConnectDuration: self.SuccessConnectDuration,
		successByteCount:       self.SuccessByteCount,
	}
}
