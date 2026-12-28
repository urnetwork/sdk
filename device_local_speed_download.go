//go:build !sidecar_page

package sdk

// The speed check's download through each exit (owner, 2026-12-07: a real
// speed test, as lag.dev measures, beside the latency to every connected
// provider). Each exit gets its own address in the synthetic speed range
// (198.18.0.0/15), pinned to it in the multi client
// (connect RemoteUserNatMultiClient.PinDestinationExit), and the pass dials
// that address through a private TUN of its own that sends through the remote
// route alone, as the tunnel-only sockets do (socket_tunnel_only.go), and
// closes with the pass. The exit's provider answers it itself: its NAT
// terminates tcp to the range at the in-memory synthetic speed server (connect
// ip_synthetic_speed.go), so the download measures the path through the exit
// and its provider, with no destination on the internet. The exits are
// downloaded one at a time, so one download never competes with another. A
// provider too old to serve the range refuses the flow, and its exit keeps
// the speed connect measured from traffic.
//
// The speed is the bytes of the body over the time from its first byte to its
// last, so the connection's setup and the server's first answer do not count
// against it. A download that fails, or brings fewer than MinByteCount bytes,
// measures nothing.
//
// The connection itself has a budget of its own (ConnectTimeout), seconds
// rather than the download's whole Timeout: the synthetic speed server
// answers in the provider's own memory, so a provider that serves the range
// answers the connection within one round trip through its exit, which its
// pings measured moments before. A connection not answered within the budget,
// or refused, is a provider that does not serve the range: legacy
// (device_local_speed_check.go), known after the budget rather than after the
// whole Timeout.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

type speedDownloadSettings struct {
	// The port dialed. The synthetic speed server answers tcp on any port;
	// not 80, which the upgrade mux drops in its block mode, nor 443 or 853,
	// which it inspects.
	Port int
	// The bytes asked for. 4 MiB measures a fast exit for most of a second
	// and costs little of the account's data. Non-positive downloads nothing.
	ByteCount int64
	// The longest the body is read: a slow exit ends here, its speed over
	// what arrived. Non-positive reads until ByteCount or the deadline.
	ReadDuration time.Duration
	// The longest one download may take, its dial and the server's first
	// answer included. Non-positive bounds it by the pass only.
	Timeout time.Duration
	// The longest the connection may take before the provider counts as not
	// serving the synthetic speed range (see the file comment). 3 s covers
	// the round trip of a provider that serves it, plus one lost SYN, which
	// the stack sends again after a second. Non-positive gives the connection
	// no budget of its own.
	ConnectTimeout time.Duration
	// ConnectTimeout grows to this many times the round trip the provider's
	// pings measured, when that is longer, so a provider far away is not taken
	// for one that does not answer. Non-positive keeps ConnectTimeout.
	ConnectTimeoutRttFactor float64
	// The fewest body bytes that make a measurement. Fewer measure nothing.
	MinByteCount int64
	// Measures the speed another way, for a download that has to say a lot
	// with few bytes (device_local_speed_meter.go). nil measures the body over
	// its time.
	Meter *speedMeterSettings
	// What the downloads may cost together (speedByteBudget). nil: any amount.
	Budget *speedByteBudget
	// the round trip of the exit the download goes through, 0 unknown
	roundTrip time.Duration
}

// The settings for the download through the measured exit.
func (self *speedDownloadSettings) forExit(measurement *connect.ExitMeasurement) *speedDownloadSettings {
	settings := *self
	settings.roundTrip = 0
	if 0 < measurement.SampleCount {
		settings.roundTrip = time.Duration(measurement.LatencyMillis * float64(time.Millisecond))
	}
	return &settings
}

func defaultSpeedDownloadSettings() *speedDownloadSettings {
	return &speedDownloadSettings{
		Port:                    8080,
		ByteCount:               4 * 1024 * 1024,
		ReadDuration:            3 * time.Second,
		Timeout:                 8 * time.Second,
		ConnectTimeout:          3 * time.Second,
		ConnectTimeoutRttFactor: 3,
		MinByteCount:            64 * 1024,
	}
}

// The download of a run that nobody asked for, and of a small step
// (device_local_speed_memory.go). It ends once it says enough.
func defaultSmallSpeedDownloadSettings() *speedDownloadSettings {
	settings := defaultSpeedDownloadSettings()
	settings.ByteCount = optimizeAutomaticExitByteCount
	settings.ReadDuration = 1500 * time.Millisecond
	settings.Timeout = 6 * time.Second
	settings.Meter = defaultSpeedMeterSettings()
	return settings
}

// The synthetic speed address of the exit at index: 198.18.1.1 and on, one
// per exit, inside the range the providers serve themselves. The probe source
// (198.18.0.1) is outside it.
func speedDownloadAddress(index int) (netip.Addr, bool) {
	if index < 0 || 254*254 <= index {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4([4]byte{198, 18, byte(1 + index/254), byte(1 + index%254)}), true
}

// Asks the synthetic speed server for settings.ByteCount bytes over conn and
// reads the body, returning its speed in bytes per second. now is the clock;
// onRead, when set, hears the body's bytes so far and the time of its first
// read after each read.
func measureSpeedDownload(
	conn net.Conn,
	settings *speedDownloadSettings,
	now func() time.Time,
	onRead func(bodyByteCount int64, firstReadTime time.Time),
) (bytesPerSecond float64, byteCount int64, err error) {
	if settings.ByteCount <= 0 {
		return 0, 0, errors.New("nothing to download")
	}
	if !settings.Budget.take(settings.ByteCount) {
		return 0, 0, errSpeedDownloadBudget
	}
	var meter *speedMeter
	if settings.Meter != nil {
		meter = newSpeedMeter(settings.Meter, settings.roundTrip)
	}
	request := fmt.Sprintf(
		"GET /download/%d HTTP/1.1\r\nHost: speed\r\nConnection: close\r\n\r\n",
		settings.ByteCount,
	)
	if _, err := io.WriteString(conn, request); err != nil {
		return 0, 0, err
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		return 0, 0, err
	}
	if fields := strings.Fields(status); len(fields) < 2 || fields[1] != "200" {
		return 0, 0, fmt.Errorf("download answered %q", strings.TrimSpace(status))
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return 0, 0, err
		}
		if strings.TrimSpace(line) == "" {
			break
		}
		if name, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "content-length") {
			if length, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && length < settings.ByteCount {
				// a server that clamps the size sends less
				clamped := *settings
				clamped.ByteCount = length
				settings = &clamped
			}
		}
	}

	buffer := make([]byte, 32*1024)
	var firstTime, lastTime time.Time
	var readEnd time.Time
	// every byte of the body read, the first read's too
	var bodyByteCount int64
	for byteCount < settings.ByteCount {
		n, readErr := reader.Read(buffer)
		if 0 < n {
			readTime := now()
			bodyByteCount += int64(n)
			if firstTime.IsZero() {
				firstTime = readTime
				if 0 < settings.ReadDuration {
					readEnd = firstTime.Add(settings.ReadDuration)
				}
			} else {
				// the first read's bytes arrived before the clock started
				byteCount += int64(n)
			}
			lastTime = readTime
			if onRead != nil {
				onRead(bodyByteCount, firstTime)
			}
			if !readEnd.IsZero() && !readTime.Before(readEnd) {
				meter.read(readTime, int64(n))
				break
			}
			if meter.read(readTime, int64(n)) && settings.MinByteCount <= byteCount {
				// more bytes would say the same
				break
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if byteCount == 0 {
				return 0, 0, readErr
			}
			break
		}
	}
	elapsed := lastTime.Sub(firstTime)
	if byteCount < max(1, settings.MinByteCount) || elapsed <= 0 {
		return 0, byteCount, errSpeedDownloadTooLittle
	}
	bytesPerSecond = float64(byteCount) / elapsed.Seconds()
	if meter != nil {
		if settings.Meter.EndsEarly {
			bytesPerSecond = meter.bytesPerSecond()
		}
		if meter.paused(bytesPerSecond) {
			return bytesPerSecond, byteCount, errSpeedDownloadPaused
		}
	}
	return bytesPerSecond, byteCount, nil
}

// A download that the budget does not cover: nothing was asked for.
var errSpeedDownloadBudget = errors.New("no data left for the download")

// A download that delivered with a pause in it, and slowly: the link may have
// paused rather than the provider. Its speed comes with the error.
var errSpeedDownloadPaused = errors.New("paused")

// A download whose body brought fewer than MinByteCount bytes, or no time
// between its first byte and its last.
var errSpeedDownloadTooLittle = errors.New("too little to measure")

// A download that never connected: the exit's provider refused the
// connection, or answered nothing before the download's timeout.
type speedDownloadDialError struct {
	err error
}

func (self *speedDownloadDialError) Error() string {
	return fmt.Sprintf("dial: %v", self.err)
}

func (self *speedDownloadDialError) Unwrap() error {
	return self.err
}

// Downloads through one exit: pins the address to the exit (pin returns the
// unpin), dials it within connectTimeout (non-positive: the download's own
// bound only) and measures. The pin holds until the download ends. onRead may
// be nil (measureSpeedDownload).
func speedDownload(
	ctx context.Context,
	pin func(netip.Addr) func(),
	dial func(ctx context.Context, address string) (net.Conn, error),
	address netip.Addr,
	settings *speedDownloadSettings,
	connectTimeout time.Duration,
	now func() time.Time,
	onRead func(bodyByteCount int64, firstReadTime time.Time),
) (float64, error) {
	unpin := pin(address)
	defer unpin()
	if 0 < settings.Timeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, settings.Timeout)
		defer cancel()
	}
	conn, err := speedDownloadDial(ctx, dial, address, settings, connectTimeout)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	bytesPerSecond, _, err := measureSpeedDownload(conn, settings, now, onRead)
	return bytesPerSecond, err
}

// Connects a download within connectTimeout (non-positive: ctx's own bound
// only). The connection outlives ctx. Its error is a speedDownloadDialError.
func speedDownloadDial(
	ctx context.Context,
	dial func(ctx context.Context, address string) (net.Conn, error),
	address netip.Addr,
	settings *speedDownloadSettings,
	connectTimeout time.Duration,
) (net.Conn, error) {
	if 0 < connectTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, connectTimeout)
		defer cancel()
	}
	conn, err := dial(ctx, net.JoinHostPort(address.String(), strconv.Itoa(settings.Port)))
	if err != nil {
		return nil, &speedDownloadDialError{err: err}
	}
	return conn, nil
}

// The pass's own private TUN, sending through the remote route alone like the
// tunnel-only sockets' (sendPacketsTunnelOnly), with one dial attempt: a second
// attempt to the same pinned exit measures nothing new. Close it with the pass.
type speedDownloadSockets struct {
	device  *DeviceLocal
	sockets deviceSockets
}

func (self *DeviceLocal) newSpeedDownloadSockets() *speedDownloadSockets {
	return &speedDownloadSockets{device: self}
}

func (self *speedDownloadSockets) dial(ctx context.Context, address string) (net.Conn, error) {
	if !self.device.tunnelRouteConnected() {
		return nil, ErrTunnelNotConnected
	}
	return self.device.dialSocket(ctx, &self.sockets, self.tun, "tcp", address)
}

func (self *speedDownloadSockets) tun() (*connect.Tun, error) {
	return self.device.privateSocketTun(&self.sockets, self.device.sendPacketsTunnelOnly, func() *connect.TunSettings {
		settings := connect.DefaultTunSettings()
		settings.DialRace = 1
		return settings
	})
}

// Closes the TUN and its connections, and waits for its pump.
func (self *speedDownloadSockets) close() {
	self.sockets.closeAndWait()
}
