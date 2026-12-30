//go:build !sidecar_page

package sdk

import (
	"bufio"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	// "runtime/debug"

	"maps"

	"github.com/urnetwork/connect"
)

// On some platforms the device needs to run in a separate process,
// separate from the app. In this scenario we still want to code the app
// against the `Device` implementation and have it work as if the device was local.

// this implements a thick client `DeviceRemote` and
// the RPC needed to coordidate with a `DeviceLocal` running in a separate process.
// the client has the following behaviors:
// |  device  |  device    |  behavior
//    remote     local
//    active     active/
//               reachable
// |  true    |  false     |  The device remote queues up changes to sync
//                            to the device local, when active.
//                            Listeners work as expected on queued up state.
// |  false   |  true      |  The device remote blocks until an attempt is made
//                            to connect to the device local.
//                            This avoids rapidly changing transient state on startup.
// |  true    |  true       | The device local is the source of truth for state.
//                            The device remote synchronized its queued up state
//                            on first connect and clears its queued up state.
//                            All calls to the device remote are forwarded
//                            to the device local.

// this uses the protocol of `net/rpc` for simplicity (device_rpc_client.go), with tls auth, and
// the rpc is blocking on a single goproutine per peer

type RemoteChangeListener interface {
	RemoteChanged(remoteConnected bool)
}

// DeviceRecreatedListener fires when the hosted device is recreated under the
// remote (detected as a change in the device generation across reconnects).
// The client should re-run its device setup (destination, listeners) since the
// new device instance starts from its persisted initial state.
type DeviceRecreatedListener interface {
	DeviceRecreated()
}

// Fires when the device behind the remote may not hold the configuration the
// client applied to it, so the client should apply its own source of truth for
// the device settings again. The remote reports this after its first sync with
// a device, after a later sync that reaches a different device generation (the
// host recreated the device from its stored initial state, as after an idle
// reap, an egress death or a host restart), and after every sync with a device
// that reports no generation, where a recreation cannot be ruled out. A
// reconnect to the same generation does not fire. When it fires, the getters
// already read the state of the device that was just synced, so a client that
// writes only the values that differ converges instead of resyncing forever.
type DeviceConfigurationChangedListener interface {
	DeviceConfigurationChanged()
}

type deviceRpcSettings struct {
	// Native custom RPC framing, on by default (SetDeviceRpcH1PlusEnabled).
	// Browsers ignore this setting and always use WebSocket.
	EnableH1Plus        bool
	H1PlusStats         *connect.H1PlusStats
	RpcCallTimeout      time.Duration
	RpcConnectTimeout   time.Duration
	RpcReconnectTimeout time.Duration
	// The longest wait between attempts that fail in a row: each failure
	// doubles the wait from RpcReconnectTimeout up to this
	// (deviceRemoteReconnectBackoff). Not above RpcReconnectTimeout keeps the
	// fixed pace.
	RpcReconnectFailureMaxTimeout time.Duration
	// The wait after the host refuses a dial for good (deviceRpcDialRefused),
	// doubling with each refusal in a row up to RpcRefusedReconnectMaxTimeout,
	// and after it refuses one for the network's plan
	// (deviceRpcDialPlanRefused), without doubling.
	// Only a new dialer ends it early. Non-positive waits a refusal out like
	// any failure.
	RpcRefusedReconnectTimeout    time.Duration
	RpcRefusedReconnectMaxTimeout time.Duration
	KeepAliveTimeout              time.Duration
	// max number of keep alive pings after first. Must be at least 1
	KeepAliveRetryCount int
	// Optional endpoint for the native transport. An unset address is
	// resolved when the transport dials or starts listening.
	Address *DeviceRemoteAddress
	// BrowserStateOnly keeps the live rpc client private to the lifecycle
	// goroutine. Browser JavaScript callbacks cannot synchronously wait for a
	// websocket response: doing so prevents the event loop from delivering the
	// response. Public getters therefore read the synchronized cache and public
	// mutations queue state for the next sync.
	BrowserStateOnly bool
	// size of the buffered channel that serializes delivery of rpc callbacks.
	// when full, callback delivery blocks as expected back pressure.
	CallbackBufferSize int
	// per-stream buffered frame counts for the rpc transport mux
	MuxSendBufferSize    int
	MuxReceiveBufferSize int
	// MuxMaxFrameBytes is a hard per-websocket-message limit, including the
	// one-byte stream tag. MuxMaxQueuedBytes applies independently to send and
	// receive queues so either direction always retains enough progress capacity
	// for one maximum-sized frame without cross-direction deadlock. Non-positive
	// values use the defaults (defaultDeviceRpcSettings).
	MuxMaxFrameBytes  int64
	MuxMaxQueuedBytes int64
	// The most bytes the queues of all the sessions of one device's rpc server
	// hold together in each direction, beside each session's own
	// MuxMaxQueuedBytes: one session's queue may take it all, and the
	// sessions together no more. A full send budget makes a writer wait, as
	// its own does; a frame received past it closes its session, as one past
	// its own does. A frame larger than the whole bound, which only a peer
	// that predates answers in pieces sends (device_rpc_http_chunk.go), is
	// taken while the queue is below the bound (deviceRpcByteBudget).
	// Non-positive leaves each session only its own. The device sets it from
	// its memory target (applyDeviceRpcMemoryTarget).
	MuxDeviceMaxQueuedBytes int64
	// The budgets of MuxDeviceMaxQueuedBytes, which the muxes of one device
	// rpc server's sessions share, one for each direction. nil leaves each
	// mux only its own.
	muxDeviceSendBytes    *deviceRpcByteBudget
	muxDeviceReceiveBytes *deviceRpcByteBudget
	// The most sessions a device rpc server serves at once, so what they hold
	// (each its rpc state, its mux and six goroutines) stays bounded however
	// often apps reconnect. A session accepted past it replaces the one whose
	// remote was silent longest, if that one has been silent
	// SessionSilentTimeout: an app that reconnects while the keepalive has yet
	// to reap its old session (KeepAliveTimeout * (KeepAliveRetryCount+1))
	// gets in once the old one has missed its pings. Else every session is
	// live, and the new one is refused and closed: its remote retries on its
	// reconnect pace and gets in when a session ends or goes silent, while the
	// live ones, such as one hosted device open in several browser tabs, keep
	// being served. Non-positive serves every session. The device sets it from
	// its memory target (applyDeviceRpcMemoryTarget).
	MaxSessionCount int
	// How long a session's remote may go unheard (no frame, not even its
	// keepalive, which a live remote sends every KeepAliveTimeout) before a new
	// session past MaxSessionCount may replace it. Non-positive lets a new
	// session replace any, the one silent longest.
	SessionSilentTimeout time.Duration
	// deadline for a single mux frame write before the connection is torn down.
	// decoupled from RpcCallTimeout so the rpc call timeout can be long (back
	// pressure during spin-up) without letting a stuck write hang that long.
	MuxWriteTimeout time.Duration

	// How many more times a getter's read in the background asks, each time
	// once the reports that overtook it are applied
	// (device_remote_getter_read.go). After a sync the device replays every
	// value the remote follows, a burst that overtakes the reads made then,
	// which is when the apps read. Non-positive asks no more.
	GetterReadOvertakenRetryCount int
	// The shortest time from the start of a getter's read that changed what
	// the remote knew to the start of the next read of the same value
	// (device_remote_getter_read.go). The listeners told of the change read
	// the value again, so without it a value that differs at every read is
	// read and told as fast as the device process answers. Non-positive waits
	// none.
	GetterReadChangedInterval time.Duration

	// How many more times a remote syncs over a new connection, before the
	// device's reports start, each time with the changes the app made while the
	// last sync was in flight (DeviceRemote.takeFollowUpSyncRequest). An app
	// registers its listeners and writes its settings as it starts, which is
	// while the first sync is out. A change made after the last of them replaces
	// the session, as every change did. Non-positive syncs once.
	SyncFollowUpMaxCount int

	// How long the device process of a live session has to be heard after Sync
	// asked for a session. Its keepalive comes every KeepAliveTimeout, so one
	// that stays silent longer than that is gone, such as one whose connection
	// died unseen while the app was suspended, and the session is replaced long
	// before the read side gives up on it (KeepAliveTimeout *
	// (KeepAliveRetryCount+1)). Non-positive waits for the read side.
	SyncHeardTimeout time.Duration

	// The most hotspot proxy device events the device process keeps for the
	// remote while it sends them (device_remote_hotspot_proxy_devices.go);
	// past it the oldest are dropped. Non-positive keeps every one.
	HotspotProxyDeviceEventQueueSize int

	// Test only: the remote syncs as one that predates answers in pieces
	// (DeviceRemoteSyncRequest.HttpResponseChunks).
	testingPredatesHttpResponseChunks bool
	// Test hook: runs on a device process's request worker once it is done
	// taking the body of a request in pieces, with whether it took it
	// (device_rpc_http_request_chunk.go). Nothing of a body not taken is held
	// by then.
	testingAfterHttpRequestBodyTaken func(requestId connect.Id, taken bool)

	// Called by each sync with no lock held, after the device's state is in
	// and before the space takes the post quantum setting of the profile it
	// synced (syncSpacePostQuantumEncryption). Tests hold the sync there. nil
	// outside tests.
	testingBeforeSyncSpacePostQuantum func()
	// Test hook: runs on a remote's run loop once a wake of its live session
	// was judged, with whether the session is replaced (resyncDue).
	testingAfterResyncJudged func(replaced bool)
	// Test hook: runs on a remote's run loop once SyncHeardTimeout after an
	// ask passed, with whether the session is replaced as silent.
	testingAfterHeardJudged func(replaced bool)
	// Test hook: runs on a remote's run loop with no lock held once it took a
	// sync request, the first of a session or a follow-up, before the request
	// is sent.
	testingAfterSyncRequestTaken func(syncRequest *DeviceRemoteSyncRequest)

	// RpcVersion is the device rpc wire version a DeviceRemote puts on its
	// sync request. Always DeviceRpcVersion in production; per-settings rather
	// than a package global only so a test can stand up a remote from an
	// incompatible build without a second binary. The DeviceLocal always
	// enforces against the DeviceRpcVersion const.
	RpcVersion int

	// Maximum concurrent HTTP-over-RPC operations on the app side and in each
	// extension fetch/delivery stage. This bounds in-flight request/response
	// buffers and goroutines when the app is slow or suspended. Non-positive
	// uses the default (defaultDeviceRpcSettings).
	HttpMaxConcurrent int
	// largest request or response body allowed through http-over-rpc. Values
	// <= 0 use the default (defaultDeviceRpcSettings).
	HttpMaxBodyBytes int
	// The body bytes of one piece of an answer, and how many reverse calls of
	// one answer are unanswered at once, when the remote takes answers in
	// pieces (device_rpc_http_chunk.go). Non-positive HttpChunkByteCount sends
	// every answer whole; HttpChunkMaxInFlight is at least 1.
	//
	// HttpChunkByteCount is also the piece of a request's body: a remote sends
	// a body larger than its piece in pieces, which the device process takes
	// one at a time, in pieces of its own HttpChunkByteCount, once its memory
	// has room for the body (device_rpc_http_request_chunk.go). Non-positive
	// in a remote sends every body whole, and in a device process takes a
	// body in pieces as one piece.
	HttpChunkByteCount   int
	HttpChunkMaxInFlight int
	// RequireRemoteApi makes the DeviceRemote fail closed while its rpc service
	// is unavailable instead of issuing the request from the caller's process.
	// The extension transport sets this because every SDK API request made by
	// ur.io must remain on the extension-owned device connection boundary.
	RequireRemoteApi bool

	// DisableHostedIncompatible, when true, drops remote setters and makes the
	// DeviceLocalRpc noop setters that must never change on a hosted device
	// (route local, provide settings, transport settings, dns resolver
	// settings, tunnel/vpn, identity/rpc); the corresponding getters and change
	// listeners keep working. Hosted transport is pinned to H1. Set by the
	// platform hosted rpc. This is the rpc layer of the same guard
	// `DeviceLocalSettings.HostedIncompatible` enforces inside DeviceLocal. The
	// DeviceLocalRpc serves only the methods, and applies and answers only the
	// sync state, that device_rpc_hosted_methods.go lists. No rpc carries a VLESS
	// server, a custom or manual extender or a bootstrap DoH server, which a
	// hosted device refuses on every path.
	DisableHostedIncompatible bool

	// DeviceGeneration identifies the specific hosted DeviceLocal instance an
	// rpc serves. The host stamps a fresh value each time it (re)creates the
	// device (e.g. after an idle reap or egress-death recreate). The
	// DeviceRemote reads it from the sync response and fires
	// DeviceRecreatedListener when it changes across reconnects, so the client
	// can re-run its setup. It also fires DeviceConfigurationChangedListener on
	// a change, on its first sync, and on every sync without a generation.
	// Empty on non-hosted (localhost) rpc, where the device is not recreated
	// under the remote.
	DeviceGeneration string

	DeviceLocalSettings
}

// H1+ is opt-out, so the zero value leaves it enabled
var deviceRpcH1PlusDisabled atomic.Bool

// SetDeviceRpcH1PlusEnabled sets whether subsequently created native RPC
// sessions use authenticated urnetwork-framerxl/1 with WebSocket fallback.
// Enabled by default; pass false to opt out. Browsers always skip the custom
// attempt. The connect process-wide H1+ disable switch remains authoritative
// for all sessions.
func SetDeviceRpcH1PlusEnabled(enabled bool) { deviceRpcH1PlusDisabled.Store(!enabled) }

// The default localhost endpoint of the native listener, used when no explicit
// transport is set (EnableRpc), and of the test harness's dialers.
// NewDeviceRemoteWithDefaults never dials it: a remote dials only the listener
// SetRpcServer pins.
const deviceRpcDefaultAddress = "127.0.0.1:12025"

// TestMain installs a lazy process-specific endpoint before the suite runs.
var deviceRpcDefaultAddressOverride atomic.Pointer[func() string]

// Resolves the shared default only when the transport needs its endpoint.
func deviceRpcHostPort(address *DeviceRemoteAddress) string {
	if address != nil {
		return address.HostPort()
	}
	return resolveDeviceRpcDefaultAddress()
}

// Resolves the process-specific endpoint if the test allocator is installed.
func resolveDeviceRpcDefaultAddress() string {
	if resolve := deviceRpcDefaultAddressOverride.Load(); resolve != nil {
		return (*resolve)()
	}
	return deviceRpcDefaultAddress
}

func (self *deviceRpcSettings) maxFrameBytes() int64 {
	if self.MuxMaxFrameBytes <= 0 {
		return defaultDeviceRpcSettings().MuxMaxFrameBytes
	}
	return self.MuxMaxFrameBytes
}

func (self *deviceRpcSettings) maxQueuedBytes() int64 {
	if self.MuxMaxQueuedBytes <= 0 {
		return defaultDeviceRpcSettings().MuxMaxQueuedBytes
	}
	return self.MuxMaxQueuedBytes
}

func (self *deviceRpcSettings) httpMaxBodyBytes() int {
	if self.HttpMaxBodyBytes <= 0 {
		return defaultDeviceRpcSettings().HttpMaxBodyBytes
	}
	return self.HttpMaxBodyBytes
}

func (self *deviceRpcSettings) httpMaxConcurrent() int {
	if self.HttpMaxConcurrent <= 0 {
		return defaultDeviceRpcSettings().HttpMaxConcurrent
	}
	return self.HttpMaxConcurrent
}

func defaultDeviceRpcSettings() *deviceRpcSettings {
	return &deviceRpcSettings{
		EnableH1Plus:      !deviceRpcH1PlusDisabled.Load(),
		RpcCallTimeout:    60 * time.Second,
		RpcConnectTimeout: 30 * time.Second,
		// Full-jitter over one second previously averaged two attempts per
		// second but allowed millisecond retry clusters. A fixed half-second
		// pace preserves that work rate while bounding resume detection sooner.
		RpcReconnectTimeout: 500 * time.Millisecond,
		// A remote that cannot reach its host for long, such as a browser whose
		// hosted proxy is gone (a browser cannot read the refusal), backs off to
		// one attempt in 15s. A sync or a new dialer still retries at once.
		RpcReconnectFailureMaxTimeout: 15 * time.Second,
		// A refused dial gets the same answer until the dialer changes.
		RpcRefusedReconnectTimeout:    1 * time.Minute,
		RpcRefusedReconnectMaxTimeout: 30 * time.Minute,
		// 5s ping; the read side tears down only after KeepAliveTimeout *
		// (KeepAliveRetryCount+1) = 30s of silence, so normal iOS app suspension
		// (the app process is frozen while backgrounded) does not flap the rpc,
		// while a genuinely dead connection is still reaped.
		KeepAliveTimeout:    5 * time.Second,
		KeepAliveRetryCount: 5,
		// two keepalives missed
		SessionSilentTimeout: 10 * time.Second,
		CallbackBufferSize:   64,
		MuxSendBufferSize:    32,
		MuxReceiveBufferSize: 32,
		// encoding headroom above the largest http-over-rpc body, and a queue
		// that holds one maximum frame in each direction
		MuxMaxFrameBytes:  3 * 1024 * 1024,
		MuxMaxQueuedBytes: 4 * 1024 * 1024,
		MuxWriteTimeout:   15 * time.Second,
		HttpMaxConcurrent: 2,
		// the API responses a DeviceRemote relays are bounded by the client
		// strategy, so the relay carries any response the strategy accepts
		HttpMaxBodyBytes: int(connect.DefaultClientStrategySettings().MaxHttpResponseBodyBytes),
		// an eighth of the smallest device's queue bound
		// (deviceRpcQueueByteCount at 32 MiB), so two answers' pieces leave
		// room for the reports. Three calls for each of the two answers
		// delivered at once (HttpMaxConcurrent) leave two of the reverse
		// stream's eight in flight (deviceRpcMuxConn.maxCallsInFlight) to them
		HttpChunkByteCount:   64 * 1024,
		HttpChunkMaxInFlight: 3,
		RpcVersion:           DeviceRpcVersion,
		// the replay of a sync is about ten reports, applied in well under a
		// millisecond each; a read overtaken past this many rounds is asked
		// again by the next getter call
		GetterReadOvertakenRetryCount: 4,
		// as often as the device reports a value that keeps changing (its
		// contract, sharing and extender epochs), and as the apps' throughput
		// charts sample
		GetterReadChangedInterval: 1 * time.Second,
		// an app's start is done in two or three; the bound is for one that
		// never stops changing its listeners
		SyncFollowUpMaxCount: 8,
		// a keepalive, and a second for it to arrive
		SyncHeardTimeout: 6 * time.Second,
		// a hotspot's 5 to 10 devices joining and leaving at once, twice over
		HotspotProxyDeviceEventQueueSize: 32,

		DeviceLocalSettings: *DefaultDeviceLocalSettings(),
	}
}

// The bounds of a device's rpc server from the device's memory target, the
// same rule on every platform. A session for each 8 MiB of the target, and at
// least 4: the app's one remote and the one that replaces it while the old
// goes silent, or a few remotes at once, as a hosted device open in several
// browser tabs has. So 4 at the iOS packet tunnel's and the hosted proxies'
// 32 MiB and at the 20-MiB default, 8 at Android's 64 and 16 at macOS's 128;
// a session holds about 120 KiB beside its queues (55 KiB of heap and six
// goroutines), 0.5 MiB for 4. The queues of all the sessions together hold
// deviceRpcQueueByteCount in each direction, however many sessions there are.
// The queue budgets are made here, so each server gets its own, unless its
// device has them (newDeviceLocalRpcSettings). A non-positive target leaves
// the settings as they are.
func applyDeviceRpcMemoryTarget(settings *deviceRpcSettings, memoryTargetByteCount ByteCount) {
	if memoryTargetByteCount <= 0 {
		return
	}
	settings.MaxSessionCount = max(4, int(memoryTargetByteCount/(8*1024*1024)))
	settings.MuxDeviceMaxQueuedBytes = deviceRpcQueueByteCount(memoryTargetByteCount)
	settings.muxDeviceSendBytes = newDeviceRpcByteBudget(settings.MuxDeviceMaxQueuedBytes)
	settings.muxDeviceReceiveBytes = newDeviceRpcByteBudget(settings.MuxDeviceMaxQueuedBytes)
}

// The bytes the rpc queues of a device hold in each direction, from its memory
// target: a sixty-fourth, and at least 256 KiB, so 512 KiB at the iOS packet
// tunnel's 32 MiB. It is what a session was measured to need, not room for the
// largest message (device_rpc_queue_memory_test.go).
func deviceRpcQueueByteCount(memoryTargetByteCount ByteCount) int64 {
	return max(256*1024, memoryTargetByteCount/64)
}

// The settings of an rpc server the device starts: the defaults, following
// the device's logging, with the bounds of its memory target
// (applyDeviceRpcMemoryTarget) and the device's own queue budgets, which every
// server it starts shares.
func newDeviceLocalRpcSettings(deviceLocal *DeviceLocal) *deviceRpcSettings {
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = deviceLocal.settings.DisableLogging
	settings.ClientSettings.Log = deviceLocal.settings.ClientSettings.Log
	applyDeviceRpcMemoryTarget(settings, deviceLocal.settings.MemoryTargetByteCount)
	if deviceLocal.rpcQueueMemory != nil && settings.muxDeviceSendBytes != nil {
		settings.muxDeviceSendBytes = deviceLocal.rpcQueueMemory.sendBytes
		settings.muxDeviceReceiveBytes = deviceLocal.rpcQueueMemory.receiveBytes
	}
	return settings
}

// compile check that DeviceRemote conforms to Device, device, and ViewControllerManager
var _ Device = (*DeviceRemote)(nil)
var _ device = (*DeviceRemote)(nil)
var _ ViewControllerManager = (*DeviceRemote)(nil)

type DeviceRemote struct {
	ctx       context.Context
	cancel    context.CancelFunc
	log       connect.Logger
	closeOnce sync.Once
	closed    bool

	runDone               chan struct{}
	backgroundWorkers     sync.WaitGroup
	lifecycleJoinOnce     sync.Once
	lifecycleDone         chan struct{}
	securityPolicyMonitor *securityPolicyMonitor

	networkSpace *NetworkSpace
	byJwt        string
	// removes this remote's ingress dns callback from its network space, nil
	// when it registered none (device_remote_ingress_dns.go). Set once in the
	// constructor and taken under closeOnce
	ingressDnsUnsub func()
	// the newest ingress dns the space handed this remote and its space
	// revision, which the hand-off loop sends. Guarded by stateLock
	ingressDns         *DeviceRemoteIngressDns
	ingressDnsRevision uint64
	// the revision of the newest queued ingress dns, watched by the hand-off
	// loop. Nil when the remote registered no callback
	ingressDnsRevisionMonitor *connect.MonitorValue[uint64]
	// why the server ended this remote's sign-in, set before its AuthLogout
	// listeners run (GetAuthLogoutCause). A rejection the device process
	// answered over rpc carries its typed status (DeviceRemoteHttpResponseError).
	authLogoutCause  string
	apiJwtRefreshSub Sub
	apiAuthLogoutSub Sub
	authPublication  *deviceAuthPublicationGate

	settings *deviceRpcSettings

	// wakes the run loop: out of the wait before its next attempt, and to judge
	// a live session (resyncDue)
	reconnectMonitor *connect.Monitor
	syncMonitor      *connect.Monitor
	// A listener changed since the last sync request was taken, with no session
	// to send that over, so the session of that request lacks it
	// (resyncWithLock). Guarded by stateLock
	resyncPending bool

	clientId       connect.Id
	instanceId     connect.Id
	clientStrategy *connect.ClientStrategy

	remoteChangeListeners               *connect.CallbackList[RemoteChangeListener]
	deviceRecreatedListeners            *connect.CallbackList[DeviceRecreatedListener]
	deviceConfigurationChangedListeners *connect.CallbackList[DeviceConfigurationChangedListener]

	// the device generation observed on the last successful sync; a change
	// signals the host recreated the device. hasDeviceGeneration is false until
	// the first successful sync. Guarded by stateLock.
	deviceGeneration    string
	hasDeviceGeneration bool

	// the error from the last sync attempt that the local REJECTED
	// (DeviceRemoteSyncResponse.Error), empty after a sync succeeds. A
	// rejection is otherwise invisible to the app: the remote just stays
	// unsynced and reconnects paced, which looks the same as a local that is
	// not running. Guarded by stateLock.
	syncError string

	// egressSecurityPolicy *deviceRemoteEgressSecurityPolicy
	// ingressSecurityPolicy *deviceRemote

	// Held by a write across its rpc, which runs without stateLock, by a
	// report's state update and by the run loop's sync request (lockCommand,
	// device_remote_rpc_unlocked.go). Taken before stateLock.
	commandLock sync.Mutex
	stateLock   sync.Mutex
	// moved by each write, report and sync as it ends, so a read can tell that
	// its answer was overtaken. Guarded by stateLock
	stateRevision uint64
	// the writes made while the rpc is live, which the writer delivers in
	// order (device_remote_write_queue.go). Guarded by stateLock
	writes deviceRemoteWrites
	// the device's reports that landed while a write was pending
	// (device_remote_held_reports.go)
	heldReports deviceRemoteHeldReports
	// the background work running (the getters' reads, by the rpc method each
	// calls), and whether it runs once more after, and the last answer of the
	// reads with no value of the remote's own (device_remote_getter_read.go).
	// Guarded by stateLock
	backgroundKeyAgains map[string]bool
	getterAnswers       map[string]deviceRemoteGetterAnswer
	// the values the device reports no change of, by the rpc method that
	// reads each (device_remote_unreported.go). Guarded by stateLock
	unreportedValues map[string]*deviceRemoteUnreportedValue
	// the reverse rpc of the live connection, whose dispatcher delivers the
	// device's reports in order; the getters' reads tell their listeners on
	// it. Set with the service. Guarded by stateLock
	reports *DeviceRemoteRpc
	// Set by tests to see the background work of a key end, after its last
	// run (device_remote_getter_read.go). Guarded by stateLock
	testingAfterBackground func(key string)
	// called once a background run has checked that it does not run again,
	// before it ends, without stateLock. nil outside tests
	testingBackgroundChecked func(key string)

	// The dialer and its change channel are one stateLock-guarded generation.
	// Replacing the dialer closes only the channel paired with the old one.
	dialer        deviceRpcDialer
	dialerChanged chan struct{}
	// current dialer config, so SetRpcServer is a no-op (no reset of a live
	// connection) when the same transport is re-applied
	rpcHostPort      string
	rpcClientPem     string
	rpcServerCertPem string
	service          *rpcClient
	// browserService is only used by fire-and-forget actions. Browser callers
	// must never synchronously wait on it because websocket progress requires
	// the same JavaScript event loop that invoked the caller.
	browserService  *rpcClient
	remoteConnected bool

	canShowRatingDialogChangeListeners       map[connect.Id]CanShowRatingDialogChangeListener
	canPromptIntroFunnelChangeListeners      map[connect.Id]CanPromptIntroFunnelChangeListener
	allowForegroundChangeListeners           map[connect.Id]AllowForegroundChangeListener
	canReferChangeListeners                  map[connect.Id]CanReferChangeListener
	provideModeChangeListeners               map[connect.Id]ProvideModeChangeListener
	sn                                       *deviceSn
	provideChangeListeners                   map[connect.Id]ProvideChangeListener
	provideControlModeChangeListeners        map[connect.Id]ProvideControlModeChangeListener
	performanceProfileChangeListeners        map[connect.Id]PerformanceProfileChangeListener
	providerIdentityChangeListeners          map[connect.Id]ProviderIdentityChangeListener
	providePausedChangeListeners             map[connect.Id]ProvidePausedChangeListener
	provideNetworkModeChangeListeners        map[connect.Id]ProvideNetworkModeChangeListener
	offlineChangeListeners                   map[connect.Id]OfflineChangeListener
	vpnInterfaceWhileOfflineChangeListeners  map[connect.Id]VpnInterfaceWhileOfflineChangeListener
	connectChangeListeners                   map[connect.Id]ConnectChangeListener
	routeLocalChangeListeners                map[connect.Id]RouteLocalChangeListener
	blockerEnabledChangeListeners            map[connect.Id]BlockerEnabledChangeListener
	connectLocationChangeListeners           map[connect.Id]ConnectLocationChangeListener
	defaultLocationChangeListeners           map[connect.Id]DefaultLocationChangeListener
	provideSecretKeysListeners               map[connect.Id]ProvideSecretKeysListener
	windowMonitors                           map[connect.Id]*deviceRemoteWindowMonitor
	tunnelChangeListeners                    map[connect.Id]TunnelChangeListener
	contractStatusChangeListeners            map[connect.Id]ContractStatusChangeListener
	windowStatusChangeListeners              map[connect.Id]WindowStatusChangeListener
	extenderStatusChangeListeners            map[connect.Id]ExtenderStatusChangeListener
	extenderProvideStatusChangeListeners     map[connect.Id]ExtenderProvideStatusChangeListener
	clientLimitStatusChangeListeners         map[connect.Id]ClientLimitStatusChangeListener
	exitFilterStatusChangeListeners          map[connect.Id]ExitFilterStatusChangeListener
	optimizeStatusChangeListeners            map[connect.Id]OptimizeStatusChangeListener
	uniqueIpRotationStateChangeListeners     map[connect.Id]UniqueIpRotationStateChangeListener
	provideShareStatusChangeListeners        map[connect.Id]ProvideShareStatusChangeListener
	hotspotProxyStatusChangeListeners        map[connect.Id]HotspotProxyStatusChangeListener
	hotspotProxyDevicesChangeListeners       map[connect.Id]HotspotProxyDevicesChangeListener
	hotspotProxyDeviceEventListeners         map[connect.Id]HotspotProxyDeviceEventListener
	postQuantumUnavailableChangeListeners    map[connect.Id]PostQuantumUnavailableChangeListener
	transportDelayChangeListeners            map[connect.Id]TransportDelayChangeListener
	blockActionWindowChangeListeners         map[connect.Id]BlockActionWindowChangeListener
	dnsLookupWindowChangeListeners           map[connect.Id]DnsLookupWindowChangeListener
	blockStatsChangeListeners                map[connect.Id]BlockStatsChangeListener
	blockActionOverridesChangeListeners      map[connect.Id]BlockActionOverridesChangeListener
	transportSettingsChangeListeners         map[connect.Id]TransportSettingsChangeListener
	providerTransportSettingsChangeListeners map[connect.Id]ProviderTransportSettingsChangeListener
	transportStatusChangeListeners           map[connect.Id]TransportStatusChangeListener
	providerTransportStatusChangeListeners   map[connect.Id]ProviderTransportStatusChangeListener
	packetStatsChangeListeners               map[connect.Id]PacketStatsChangeListener
	egressContractStatsChangeListeners       map[connect.Id]ContractStatsChangeListener
	egressContractDetailsChangeListeners     map[connect.Id]ContractDetailsChangeListener
	ingressContractStatsChangeListeners      map[connect.Id]ContractStatsChangeListener
	ingressContractDetailsChangeListeners    map[connect.Id]ContractDetailsChangeListener
	dnsResolverSettingsChangeListeners       map[connect.Id]DnsResolverSettingsChangeListener
	dnsResolverStatusChangeListeners         map[connect.Id]DnsResolverStatusChangeListener
	networkPeersChangeListeners              map[connect.Id]NetworkPeersChangeListener
	// the bridge status mirror's listeners (device_sidecar_channel.go), re-added at each sync as the others are
	bridgeStatusChangeListeners map[connect.Id]BridgeStatusChangeListener

	providerPacketStatsChangeListeners            map[connect.Id]PacketStatsChangeListener
	providerEgressContractStatsChangeListeners    map[connect.Id]ContractStatsChangeListener
	providerEgressContractDetailsChangeListeners  map[connect.Id]ContractDetailsChangeListener
	providerIngressContractStatsChangeListeners   map[connect.Id]ContractStatsChangeListener
	providerIngressContractDetailsChangeListeners map[connect.Id]ContractDetailsChangeListener
	// jwtRefreshListeners               map[connect.Id]JwtRefreshListener
	jwtRefreshListeners *connect.CallbackList[JwtRefreshListener]
	authLogoutListeners *connect.CallbackList[AuthLogoutListener]

	// connectedProviderLocationChangeListeners is a plain local callback list,
	// not an rpc-mirrored listener map: the change signal rides the existing
	// bridged window-monitor events (see providerLocationsMonitor), so no
	// dedicated rpc listener methods exist for it
	connectedProviderLocationChangeListeners *connect.CallbackList[ConnectedProviderLocationChangeListener]
	// the providers the user removed through this remote, left out of the
	// connected provider locations until the bridged window reports them gone
	// (device_provider_locations.go)
	removedProviders *removedProviderHold

	// Each request's response channel, from its forward call until its response
	// is handed over or its rpc generation ends. A channel holds one response:
	// the handover never waits, and it can land after the request registered the
	// channel and before its caller waits on it, since the delivery waits on
	// stateLock while the request holds it to register. A channel closed with
	// nothing in it means the generation ended first.
	httpResponseChannels map[connect.Id]chan *DeviceRemoteHttpResponse
	// Test-only barriers: after a request registered its response channel and
	// before its caller waits on it, and after a response was handed over.
	testingAfterHttpResponseRegistered func(connect.Id)
	testingAfterHttpResponseDelivered  func(connect.Id)
	// the bodies of the answers whose pieces are landing, by request, each
	// only while its request waits (device_rpc_http_chunk.go). Guarded by
	// stateLock
	httpResponseBodies map[connect.Id]*deviceRemoteHttpBody
	// the bodies of the requests the device process takes in pieces, by
	// request, each until its last piece is taken or its request ends
	// (device_rpc_http_request_chunk.go). Guarded by stateLock
	httpRequestBodies map[connect.Id][]byte
	// Set by tests to pause a request after it registers and before it receives.
	testingBeforeHttpResponseWait func(connect.Id)

	// The uploads asked for with a callback (UploadLogs), until the device
	// process reports the result or the rpc generation that carried the request
	// ends. Each is taken out before its callback is called, so it is called once.
	requestIdPendingUploadLogs map[connect.Id]*pendingUploadLogs
	// When set, the name UploadLogs asks the device process for a reported upload
	// under, so a test can stand in for a device process that predates it.
	testingUploadLogsWithResultMethodName string
	// When set, the name a POST asks the device process to take its body in
	// pieces under, so a test can stand in for a device process that predates
	// pieces.
	testingHttpPostRawChunkedMethodName string
	// Admission control is taken before an HTTP request is encoded onto the RPC
	// stream. This bounds the response-channel map and prevents the extension
	// from decoding more requests than it can actively service.
	httpSemOnce sync.Once
	httpSem     chan struct{}

	state DeviceRemoteState
	// last observed values
	lastKnownState DeviceRemoteState
	// the connect state the listeners are told, and its delivery
	// (device_remote_connect_state.go). Guarded by stateLock
	connectTold deviceRemoteConnectTold
	// the settings the listeners are told, and their delivery
	// (device_remote_setting_state.go). Guarded by stateLock
	settingsTold deviceRemoteSettingsTold
	// the settings this remote saves for the next one
	// (device_remote_saved_settings.go)
	savedSettings deviceRemoteSavedSettings
	// Guarded by stateLock. A status RPC must not replace a notification or
	// another status reply published while it was in flight.
	contractStatusRevision uint64

	// last observed post quantum identity values. Read-only data (there are
	// no setters), so these are cached outside the settable
	// `DeviceRemoteState` sync. Guarded by `stateLock`
	lastPublicIdentityKey  []byte
	lastProviderIdentities []*ProviderIdentity
	// lastProviderIdentities changed and no tell has reached the listeners
	// since (learnProviderIdentitiesWithLock)
	providerIdentitiesUntold bool
	// retained like lastProviderIdentities: the last readout the local device
	// answered, so a disconnect shows the last known states not a blank
	lastProviderFamilyTransportStatus *ProviderFamilyTransportStatus
	// the last extender status the local device answered, retained for the
	// same reason: the panel freezes on the last readout while the rpc is
	// down instead of flashing an empty network (K5)
	lastExtenderStatus *ExtenderStatusRpc
	// the last provider extender status the local device answered, retained
	// for the same reason: the row holds the last readout while the rpc is
	// down instead of flipping to unsupported and disappearing (N2)
	lastExtenderProvideStatus *ExtenderProvideStatus
	lastNetworkPeers          *NetworkPeers
	// as providerIdentitiesUntold, of lastNetworkPeers
	networkPeersUntold bool

	// the last client limit status the local device answered or pushed, so
	// a status read while the rpc is down still says when the device retries
	lastClientLimitStatus *ClientLimitStatus
	// the last exit filter status the local device answered or pushed
	// (device_local_advanced.go)
	lastExitFilterStatus string
	// the last Optimize status the local device answered or pushed
	// (device_local_optimize.go)
	lastOptimizeStatus *OptimizeStatus
	// the last rotation state of the unique exit the local device answered or
	// pushed (device_local_unique_exit_rotation.go)
	lastUniqueIpRotationState string
	// the last provide share status the local device answered or pushed, so
	// a status read while the rpc is down still shows this month's sharing
	lastProvideShareStatus *ProvideShareStatus
	// the change of one sharing limit made with no connection, which the next
	// sync makes over the limits the device then has
	// (device_remote_provide_share.go)
	waitingProvideShareLimitsChange provideShareLimitsChange
	// the last hotspot proxy status the local device answered or pushed, so a
	// status read while the device process cannot be reached keeps the
	// choice and the credentials (device_remote_hotspot_proxy.go)
	lastHotspotProxyStatus *HotspotProxyStatus
	// the last hotspot proxy devices the local device answered or pushed, so
	// a read while the device process cannot be reached keeps the blocked
	// addresses and the setting (device_remote_hotspot_proxy_devices.go)
	lastHotspotProxyDevices *HotspotProxyDevices
	// the last post-quantum notice the local device answered or pushed
	// (device_remote_post_quantum.go), which the getter answers while the
	// device process cannot be reached
	lastPostQuantumUnavailable *PostQuantumUnavailable
	// the last dns resolver status read or pushed, which the getter answers
	// while the device process cannot be reached
	lastDnsResolverStatus *DnsResolverStatus
	// the last dns lookup window read or pushed, which the getter answers
	// while the device process cannot be reached
	lastDnsLookupWindow *DnsLookupWindow
	// the last transport quality the local device answered or pushed, read
	// while the rpc is down. Guarded by stateLock, as is the revision, which
	// keeps a read from replacing a push or another read published while it
	// was in flight
	lastTransportDelay     *TransportDelay
	transportDelayRevision uint64
	// the last answer of the local's extender pin capability (K10)
	lastSupportsExtenderPin bool
	// the last provider connected state the local device answered or pushed
	lastProviderConnected bool
	// the provider state the local device last pushed or answered in a sync
	// reply, which the provider getters of a browser-state remote read
	// (device_rpc_provider_state.go). nil before the first, and while synced
	// with a device that pushes none. Guarded by stateLock
	lastProviderState *DeviceRemoteProviderState
	// whether the device pushed the provider state on the current connection
	// yet; until it does, the connection's sync reply holds the newest state.
	// Guarded by stateLock
	providerStatePushed bool

	// providerLocationsMonitor is a lazily created, internally subscribed
	// window monitor: registration is what makes windowMonitorEvents readable,
	// and the subscription fans bridged monitor events out to
	// connectedProviderLocationChangeListeners. Created on first use so an app
	// that never reads provider locations adds no window listener to the sync.
	// Guarded by `providerLocationsMonitorLock` (never take `stateLock` first)
	providerLocationsMonitorLock  sync.Mutex
	providerLocationsMonitor      windowMonitor
	providerLocationsMonitorUnsub func()
	// last readable derivation, retained while the rpc is down (freeze rather
	// than drain). Guarded by `stateLock`
	lastConnectedProviderLocations []*ConnectedProviderLocation

	viewControllerManager
}

// conforms to `device`
func (self *DeviceRemote) logger() connect.Logger {
	return self.log
}

// NewDeviceRemoteWithDefaults creates a DeviceRemote that dials nothing until
// SetRpcServer names the device's listener and pins it with the session's
// mTLS keys: a remote talks only to the listener it can authenticate. Until
// then it keeps its state pending, as it does while its device is
// unreachable.
func NewDeviceRemoteWithDefaults(
	networkSpace *NetworkSpace,
	byJwt string,
	instanceId *Id,
) (*DeviceRemote, error) {
	settings := defaultDeviceRpcSettings()
	return newDeviceRemote(networkSpace, byJwt, instanceId, settings, nil)
}

// NewPlatformDeviceRemote creates a DeviceRemote that reaches a hosted
// DeviceLocal by connecting directly to the proxy host that runs it, at
// wss://<proxyUrl>/device-rpc. This is the constructor a JS/wasm client uses
// (with the browser websocket dialer). proxyUrl may be a bare host, host:port,
// or ws/wss url; a bare host defaults to wss.
//
// Auth to the device-rpc endpoint is signedProxyId (the device's signed proxy
// id — an HMAC bearer token, model.SignProxyId), not a jwt. byJwt is the
// network member jwt used for the network space api; it also supplies the
// remote's displayed client id.
func NewPlatformDeviceRemote(
	networkSpace *NetworkSpace,
	byJwt string,
	proxyUrl string,
	signedProxyId string,
	instanceId *Id,
) (*DeviceRemote, error) {
	clientId, err := parseByJwtClientId(byJwt)
	if err != nil {
		if err != errByJwtNoClientId {
			return nil, err
		}
		// A NETWORK member jwt — the documented input here — carries no
		// client_id claim. On the platform path the client id is display-only
		// (rpc auth is signedProxyId, device pairing is instanceId), so use
		// the zero id rather than refusing to construct the remote.
		clientId = connect.Id{}
	}
	settings := defaultDeviceRpcSettings()
	// The platform constructor controls a server/proxy-hosted DeviceLocal. Keep
	// hosted-incompatible mutations out of the pending client state as well as
	// rejecting them on the server.
	settings.DisableHostedIncompatible = true
	// Only the browser needs cached state: native websocket progress runs on
	// independent goroutines and retains ordinary synchronous getter semantics.
	settings.BrowserStateOnly = platformDeviceRpcBrowserStateOnly
	dialer := NewPlatformDeviceRpcDialer(proxyUrl, signedProxyId, settings)
	return newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, settings, clientId, dialer)
}

func newDeviceRemote(
	networkSpace *NetworkSpace,
	byJwt string,
	instanceId *Id,
	settings *deviceRpcSettings,
	dialer deviceRpcDialer,
) (*DeviceRemote, error) {
	clientId, err := parseByJwtClientId(byJwt)
	if err != nil {
		return nil, err
	}

	return newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		dialer,
	)
}

func newDeviceRemoteWithOverrides(
	networkSpace *NetworkSpace,
	byJwt string,
	instanceId *Id,
	settings *deviceRpcSettings,
	clientId connect.Id,
	dialer deviceRpcDialer,
) (*DeviceRemote, error) {
	// Native remotes are constructed with the derived client credential.
	// The platform remote uses a separate member-token control contract and
	// must not mislabel that member token as a provider client credential.
	authPublication := newDeviceAuthPublicationGate()
	api := networkSpace.GetApi()
	var authLocalState *LocalState
	if networkSpace.asyncLocalState != nil && !settings.DisableHostedIncompatible && byJwt != "" {
		authLocalState = networkSpace.asyncLocalState.localState
	}
	preparedAuth, err := api.prepareDeviceAuth(authLocalState, byJwt, instanceId, time.Now(), authPublication)
	if err != nil {
		return nil, fmt.Errorf("prepare remote client auth: %w", err)
	}
	byJwt = preparedAuth.byJwt
	if authLocalState != nil {
		selectedIdentity, _ := parseStartupClientJwt(byJwt)
		clientId = selectedIdentity.clientId
	}
	ctx, cancel := context.WithCancel(context.Background())

	deviceRemote := &DeviceRemote{
		ctx:                      ctx,
		cancel:                   cancel,
		networkSpace:             networkSpace,
		byJwt:                    byJwt,
		settings:                 settings,
		log:                      settings.logger(),
		runDone:                  make(chan struct{}),
		lifecycleDone:            make(chan struct{}),
		reconnectMonitor:         connect.NewMonitor(),
		syncMonitor:              connect.NewMonitor(),
		clientId:                 clientId,
		instanceId:               instanceId.toConnectId(),
		clientStrategy:           networkSpace.clientStrategy,
		dialer:                   dialer,
		dialerChanged:            make(chan struct{}),
		remoteChangeListeners:    connect.NewCallbackList[RemoteChangeListener](),
		deviceRecreatedListeners: connect.NewCallbackList[DeviceRecreatedListener](),

		canShowRatingDialogChangeListeners:       map[connect.Id]CanShowRatingDialogChangeListener{},
		canPromptIntroFunnelChangeListeners:      map[connect.Id]CanPromptIntroFunnelChangeListener{},
		allowForegroundChangeListeners:           map[connect.Id]AllowForegroundChangeListener{},
		canReferChangeListeners:                  map[connect.Id]CanReferChangeListener{},
		provideModeChangeListeners:               map[connect.Id]ProvideModeChangeListener{},
		sn:                                       newDeviceSn(),
		provideChangeListeners:                   map[connect.Id]ProvideChangeListener{},
		provideControlModeChangeListeners:        map[connect.Id]ProvideControlModeChangeListener{},
		performanceProfileChangeListeners:        map[connect.Id]PerformanceProfileChangeListener{},
		providerIdentityChangeListeners:          map[connect.Id]ProviderIdentityChangeListener{},
		providePausedChangeListeners:             map[connect.Id]ProvidePausedChangeListener{},
		provideNetworkModeChangeListeners:        map[connect.Id]ProvideNetworkModeChangeListener{},
		offlineChangeListeners:                   map[connect.Id]OfflineChangeListener{},
		vpnInterfaceWhileOfflineChangeListeners:  map[connect.Id]VpnInterfaceWhileOfflineChangeListener{},
		connectChangeListeners:                   map[connect.Id]ConnectChangeListener{},
		routeLocalChangeListeners:                map[connect.Id]RouteLocalChangeListener{},
		blockerEnabledChangeListeners:            map[connect.Id]BlockerEnabledChangeListener{},
		connectLocationChangeListeners:           map[connect.Id]ConnectLocationChangeListener{},
		defaultLocationChangeListeners:           map[connect.Id]DefaultLocationChangeListener{},
		provideSecretKeysListeners:               map[connect.Id]ProvideSecretKeysListener{},
		windowMonitors:                           map[connect.Id]*deviceRemoteWindowMonitor{},
		tunnelChangeListeners:                    map[connect.Id]TunnelChangeListener{},
		contractStatusChangeListeners:            map[connect.Id]ContractStatusChangeListener{},
		windowStatusChangeListeners:              map[connect.Id]WindowStatusChangeListener{},
		extenderStatusChangeListeners:            map[connect.Id]ExtenderStatusChangeListener{},
		extenderProvideStatusChangeListeners:     map[connect.Id]ExtenderProvideStatusChangeListener{},
		clientLimitStatusChangeListeners:         map[connect.Id]ClientLimitStatusChangeListener{},
		exitFilterStatusChangeListeners:          map[connect.Id]ExitFilterStatusChangeListener{},
		optimizeStatusChangeListeners:            map[connect.Id]OptimizeStatusChangeListener{},
		uniqueIpRotationStateChangeListeners:     map[connect.Id]UniqueIpRotationStateChangeListener{},
		provideShareStatusChangeListeners:        map[connect.Id]ProvideShareStatusChangeListener{},
		hotspotProxyStatusChangeListeners:        map[connect.Id]HotspotProxyStatusChangeListener{},
		hotspotProxyDevicesChangeListeners:       map[connect.Id]HotspotProxyDevicesChangeListener{},
		hotspotProxyDeviceEventListeners:         map[connect.Id]HotspotProxyDeviceEventListener{},
		postQuantumUnavailableChangeListeners:    map[connect.Id]PostQuantumUnavailableChangeListener{},
		transportDelayChangeListeners:            map[connect.Id]TransportDelayChangeListener{},
		blockActionWindowChangeListeners:         map[connect.Id]BlockActionWindowChangeListener{},
		dnsLookupWindowChangeListeners:           map[connect.Id]DnsLookupWindowChangeListener{},
		blockStatsChangeListeners:                map[connect.Id]BlockStatsChangeListener{},
		blockActionOverridesChangeListeners:      map[connect.Id]BlockActionOverridesChangeListener{},
		transportSettingsChangeListeners:         map[connect.Id]TransportSettingsChangeListener{},
		providerTransportSettingsChangeListeners: map[connect.Id]ProviderTransportSettingsChangeListener{},
		transportStatusChangeListeners:           map[connect.Id]TransportStatusChangeListener{},
		providerTransportStatusChangeListeners:   map[connect.Id]ProviderTransportStatusChangeListener{},
		packetStatsChangeListeners:               map[connect.Id]PacketStatsChangeListener{},
		egressContractStatsChangeListeners:       map[connect.Id]ContractStatsChangeListener{},
		egressContractDetailsChangeListeners:     map[connect.Id]ContractDetailsChangeListener{},
		ingressContractStatsChangeListeners:      map[connect.Id]ContractStatsChangeListener{},
		ingressContractDetailsChangeListeners:    map[connect.Id]ContractDetailsChangeListener{},
		dnsResolverSettingsChangeListeners:       map[connect.Id]DnsResolverSettingsChangeListener{},
		dnsResolverStatusChangeListeners:         map[connect.Id]DnsResolverStatusChangeListener{},
		networkPeersChangeListeners:              map[connect.Id]NetworkPeersChangeListener{},
		bridgeStatusChangeListeners:              map[connect.Id]BridgeStatusChangeListener{},
		jwtRefreshListeners:                      connect.NewCallbackList[JwtRefreshListener](),
		connectedProviderLocationChangeListeners: connect.NewCallbackList[ConnectedProviderLocationChangeListener](),
		removedProviders:                         newRemovedProviderHold(defaultRemovedProviderHoldSettings()),
		deviceConfigurationChangedListeners:      connect.NewCallbackList[DeviceConfigurationChangedListener](),
		authLogoutListeners:                      connect.NewCallbackList[AuthLogoutListener](),
		authPublication:                          authPublication,
		httpResponseChannels:                     map[connect.Id]chan *DeviceRemoteHttpResponse{},
		httpRequestBodies:                        map[connect.Id][]byte{},
		requestIdPendingUploadLogs:               map[connect.Id]*pendingUploadLogs{},

		providerPacketStatsChangeListeners:            map[connect.Id]PacketStatsChangeListener{},
		providerEgressContractStatsChangeListeners:    map[connect.Id]ContractStatsChangeListener{},
		providerEgressContractDetailsChangeListeners:  map[connect.Id]ContractDetailsChangeListener{},
		providerIngressContractStatsChangeListeners:   map[connect.Id]ContractStatsChangeListener{},
		providerIngressContractDetailsChangeListeners: map[connect.Id]ContractDetailsChangeListener{},
	}

	// restore the persisted verbosity into THIS process, and queue it for the
	// device process.
	//
	// Both, because the two persisted copies are separate files in separate
	// containers on ios and only one of them is this one. Restoring keeps the
	// app reporting the level the user chose across an app relaunch, rather
	// than the 0 initGlog reset it to; queuing is what puts that level in the
	// extension, whose own copy this process cannot write and may not exist at
	// all (a reinstalled or cleared extension container). The first sync
	// carries it, and the device persists its own copy from there.
	//
	// Only the queuing is hosted-guarded, matching SetLogVerbosity: a hosted
	// device's process is shared with unrelated tenants and is not this
	// client's to raise, while this process's own level is its own.
	//
	// Safe to touch state directly: the sync loop below has not started yet.
	if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		level, ok := applyPersistedLogVerbosity(asyncLocalState.GetLocalState(), deviceRemote.log)
		if ok && !settings.DisableHostedIncompatible {
			deviceRemote.state.LogVerbosity.Set(level)
		}

		// the control ip family policy, restored and queued for the same two
		// reasons: this process dials the api while the tunnel is down, and
		// the device process -- the ios network extension -- dials it while
		// the tunnel is up out of connect state this process cannot write.
		// See `DeviceRemote.SetControlIpFamilyPolicy`.
		policy, policyOk := applyPersistedControlIpFamilyPolicy(asyncLocalState.GetLocalState(), deviceRemote.log)
		if policyOk && !settings.DisableHostedIncompatible {
			deviceRemote.state.ControlIpFamilyPolicy.Set(policy)
		}
	}
	// the kill switch, split rules, dns settings and blocker the app saved,
	// queued for the device the same way: the device does not keep them
	// (device_remote_saved_settings.go)
	deviceRemote.queueSavedSettings(authLocalState)
	// the device reports its connection state whether or not an app listens,
	// so the getters that answer it stay current (device_remote_getter_read.go)
	deviceRemote.followConnectionState()
	// the app's connection region and bootstrap DoH servers, queued for the
	// device's own copy of the space, and handed to it again whenever the app
	// changes them (device_remote_ingress_dns.go)
	deviceRemote.queueIngressDns()
	// a reset of the reliability override: a device process that outlives the
	// app keeps the one an earlier app set, and this app neither set it nor
	// shows it. An override set from here on replaces the reset. Not queued
	// for a hosted device, whose host sets its own.
	if !settings.DisableHostedIncompatible {
		deviceRemote.state.ReliabilitySettings.Set(nil)
	}

	deviceRemote.viewControllerManager = *newViewControllerManager(ctx, deviceRemote)

	var logout func(string, uint64, string) (bool, error)
	if networkSpace.asyncLocalState != nil && !settings.DisableHostedIncompatible {
		logout = func(rejectedJwt string, generation uint64, publishedByJwt string) (bool, error) {
			return api.logoutRejectedDeviceClient(
				networkSpace.asyncLocalState.localState, rejectedJwt, generation,
				publishedByJwt, instanceId, authPublication,
			)
		}
	} else {
		logout = func(string, uint64, string) (bool, error) {
			if networkSpace.asyncLocalState != nil {
				return true, networkSpace.asyncLocalState.localState.Logout()
			}
			return true, nil
		}
	}

	var httpPostStreamRaw connect.HttpPostStreamRawFunction
	if settings.RequireRemoteApi {
		// Preserve streaming uploads for ordinary native remotes. The
		// extension-backed remote alone must close the last direct API seam.
		httpPostStreamRaw = deviceRemote.httpPostStreamRaw
	}
	deviceRemote.apiJwtRefreshSub = api.AddJwtRefreshListener(
		jwtRefreshListenerFunc(deviceRemote.setByJwt),
	)
	deviceRemote.apiAuthLogoutSub = api.AddAuthLogoutListener(
		authLogoutListenerFunc(func() {
			release := deviceRemote.authPublication.Begin()
			if release == nil {
				return
			}
			defer release()
			rejectedJwt, cause, generation, current := api.deviceRejectedJwt(authPublication)
			if !current {
				return
			}
			if authPublication.testingBeforePersistence != nil {
				authPublication.testingBeforePersistence()
			}
			deviceRemote.stateLock.Lock()
			publishedByJwt := deviceRemote.byJwt
			deviceRemote.stateLock.Unlock()
			accepted, err := logout(rejectedJwt, generation, publishedByJwt)
			if err != nil {
				deviceRemote.log.Errorf("failed to clear local auth state: %v", err)
			}
			if !accepted {
				return
			}
			deviceRemote.handleApiAuthLogout(cause)
		}),
	)
	// Publish the credential and transport owner together before enabling
	// refresh, so retiring a previous remote cannot clear these bindings.
	if err := api.installDeviceRemote(
		preparedAuth, deviceRemote.authPublication, deviceRemote.httpPostRaw,
		deviceRemote.httpGetRaw, httpPostStreamRaw, deviceRemote.log,
	); err != nil {
		// The run loop is not started yet, so its completion belongs to this
		// failure path. Cleanup must not clear the replacement owner's API.
		close(deviceRemote.runDone)
		_ = deviceRemote.CloseAndWait(context.Background())
		return nil, fmt.Errorf("publish remote client auth: %w", err)
	}
	api.StartJwtRefresh()

	deviceRemote.securityPolicyMonitor = newSecurityPolicyMonitor(ctx, deviceRemote, settings.Verbose)

	// The lifecycle snapshots state under stateLock, but never holds it across
	// transport or rpc I/O. In a browser, a synchronous JavaScript getter that
	// waits for this lock would otherwise prevent the websocket event needed to
	// finish the very I/O holding it.
	go func() {
		defer close(deviceRemote.runDone)
		connect.HandleError(deviceRemote.run, cancel)
	}()
	return deviceRemote, nil
}

// Moves the current pending state into one immutable sync request. New writes
// land in a fresh state while the external RPC is in flight, so no state lock
// spans network I/O and a newer write can never be erased by an older reply.
// A write whose rpc is in flight finishes first (commandLock), so its pending
// state is in this request or was delivered.
func (self *DeviceRemote) takeSyncRequest() *DeviceRemoteSyncRequest {
	defer self.lockCommand()()
	return self.takeSyncRequestWithLock()
}

// takeSyncRequest for the run loop, with its wake for the changes after the
// request (reconnectMonitor) armed in the same locked scope. A change that
// waits for a sync (a window or a listener added with no session) is made
// under stateLock and notifies after it, so it is in the request or fires the
// wake. Armed after the locks were released, a change in between fired a wake
// the loop no longer watched: the session came up without it, and the device
// process lacked it until something else woke the loop.
func (self *DeviceRemote) takeSyncRequestWithWake() (*DeviceRemoteSyncRequest, chan struct{}) {
	defer self.lockCommand()()
	notify := self.reconnectMonitor.NotifyChannel()
	return self.takeSyncRequestWithLock(), notify
}

// Takes the changes made while the sync of syncState was in flight as the next
// sync request, with its wake as takeSyncRequestWithWake, or nil when there are
// none.
func (self *DeviceRemote) takeFollowUpSyncRequest(syncState DeviceRemoteState) (*DeviceRemoteSyncRequest, chan struct{}) {
	defer self.lockCommand()()
	if !self.resyncPending && !self.state.hasPendingSyncState() {
		return nil, nil
	}
	notify := self.reconnectMonitor.NotifyChannel()
	self.keepSyncedOverridesWithLock(syncState)
	return self.takeSyncRequestWithLock(), notify
}

// Keeps what every later sync carries again, from a sync that completed: the
// device process holds neither across its own restart. A newer value the app
// queued during the sync stands.
func (self *DeviceRemote) keepSyncedOverridesWithLock(syncState DeviceRemoteState) {
	if !self.state.ReliabilitySettings.IsSet &&
		syncState.ReliabilitySettings.Value != nil {
		// A real runtime override survives every successful reconnect.
		// A nil value is a one-shot reset and is deliberately cleared.
		self.state.ReliabilitySettings = syncState.ReliabilitySettings
	}
	if !self.state.IngressDns.IsSet && syncState.IngressDns.IsSet {
		// the app's ingress dns, kept for the next device as the reliability
		// override is (device_remote_ingress_dns.go)
		self.state.IngressDns = syncState.IngressDns
	}
	if !self.state.AutomaticOptimize.IsSet && syncState.AutomaticOptimize.IsSet {
		self.state.AutomaticOptimize = syncState.AutomaticOptimize
	}
}

// takeSyncRequest for a caller that holds commandLock and stateLock.
func (self *DeviceRemote) takeSyncRequestWithLock() *DeviceRemoteSyncRequest {
	// the sync carries the writes still queued too, which the writer then
	// does not send (device_remote_write_queue.go)
	self.syncTakesWritesWithLock()
	syncState := self.state
	self.state = DeviceRemoteState{}
	// every change made so far is in this request
	self.resyncPending = false

	windowMonitorListenerIds := map[connect.Id][]connect.Id{}
	for windowId, windowMonitor := range self.windowMonitors {
		if 0 < len(windowMonitor.listeners) {
			windowMonitorListenerIds[windowId] = slices.Collect(maps.Keys(windowMonitor.listeners))
		}
	}

	return &DeviceRemoteSyncRequest{
		InstanceId: self.instanceId,
		RpcVersion: self.settings.RpcVersion,

		CanShowRatingDialogChangeListenerIds:      slices.Collect(maps.Keys(self.canShowRatingDialogChangeListeners)),
		CanPromptIntroFunnelChangeListenerIds:     slices.Collect(maps.Keys(self.canPromptIntroFunnelChangeListeners)),
		AllowForegroundChangeListenerIds:          slices.Collect(maps.Keys(self.allowForegroundChangeListeners)),
		CanReferChangeListenerIds:                 slices.Collect(maps.Keys(self.canReferChangeListeners)),
		ProvideModeChangeListenerIds:              slices.Collect(maps.Keys(self.provideModeChangeListeners)),
		ProvideChangeListenerIds:                  slices.Collect(maps.Keys(self.provideChangeListeners)),
		ProvideControlModeChangeListenerIds:       slices.Collect(maps.Keys(self.provideControlModeChangeListeners)),
		PerformanceProfileChangeListenerIds:       slices.Collect(maps.Keys(self.performanceProfileChangeListeners)),
		ProviderIdentityChangeListenerIds:         slices.Collect(maps.Keys(self.providerIdentityChangeListeners)),
		ProvidePausedChangeListenerIds:            slices.Collect(maps.Keys(self.providePausedChangeListeners)),
		ProvideNetworkModeChangeListenerIds:       slices.Collect(maps.Keys(self.provideNetworkModeChangeListeners)),
		OfflineChangeListenerIds:                  slices.Collect(maps.Keys(self.offlineChangeListeners)),
		VpnInterfaceWhileOfflineChangeListenerIds: slices.Collect(maps.Keys(self.vpnInterfaceWhileOfflineChangeListeners)),
		ConnectChangeListenerIds:                  slices.Collect(maps.Keys(self.connectChangeListeners)),
		RouteLocalChangeListenerIds:               slices.Collect(maps.Keys(self.routeLocalChangeListeners)),
		BlockerEnabledChangeListenerIds:           slices.Collect(maps.Keys(self.blockerEnabledChangeListeners)),
		ConnectLocationChangeListenerIds:          slices.Collect(maps.Keys(self.connectLocationChangeListeners)),
		DefaultLocationChangeListenerIds:          slices.Collect(maps.Keys(self.defaultLocationChangeListeners)),
		ProvideSecretKeysListenerIds:              slices.Collect(maps.Keys(self.provideSecretKeysListeners)),
		TunnelChangeListenerIds:                   slices.Collect(maps.Keys(self.tunnelChangeListeners)),
		ContractStatusChangeListenerIds:           slices.Collect(maps.Keys(self.contractStatusChangeListeners)),
		WindowStatusChangeListenerIds:             slices.Collect(maps.Keys(self.windowStatusChangeListeners)),
		ExtenderStatusChangeListenerIds:           slices.Collect(maps.Keys(self.extenderStatusChangeListeners)),
		ExtenderProvideStatusChangeListenerIds:    slices.Collect(maps.Keys(self.extenderProvideStatusChangeListeners)),
		ClientLimitStatusChangeListenerIds:        slices.Collect(maps.Keys(self.clientLimitStatusChangeListeners)),
		ExitFilterStatusChangeListenerIds:         slices.Collect(maps.Keys(self.exitFilterStatusChangeListeners)),
		OptimizeStatusChangeListenerIds:           slices.Collect(maps.Keys(self.optimizeStatusChangeListeners)),
		UniqueIpRotationStateChangeListenerIds:    slices.Collect(maps.Keys(self.uniqueIpRotationStateChangeListeners)),
		ProvideShareStatusChangeListenerIds:       slices.Collect(maps.Keys(self.provideShareStatusChangeListeners)),
		HotspotProxyStatusChangeListenerIds:       slices.Collect(maps.Keys(self.hotspotProxyStatusChangeListeners)),
		HotspotProxyDevicesChangeListenerIds:      slices.Collect(maps.Keys(self.hotspotProxyDevicesChangeListeners)),
		HotspotProxyDeviceEventListenerIds:        slices.Collect(maps.Keys(self.hotspotProxyDeviceEventListeners)),
		PostQuantumUnavailableChangeListenerIds:   slices.Collect(maps.Keys(self.postQuantumUnavailableChangeListeners)),
		TransportDelayChangeListenerIds:           slices.Collect(maps.Keys(self.transportDelayChangeListeners)),
		BlockActionWindowChangeListenerIds:        slices.Collect(maps.Keys(self.blockActionWindowChangeListeners)),
		DnsLookupWindowChangeListenerIds:          slices.Collect(maps.Keys(self.dnsLookupWindowChangeListeners)),
		BlockStatsChangeListenerIds:               slices.Collect(maps.Keys(self.blockStatsChangeListeners)),
		BlockActionOverridesChangeListenerIds:     slices.Collect(maps.Keys(self.blockActionOverridesChangeListeners)),
		TransportSettingsChangeListenerIds: append(
			slices.Collect(maps.Keys(self.transportSettingsChangeListeners)),
			slices.Collect(maps.Keys(self.transportStatusChangeListeners))...,
		),
		ProviderTransportSettingsChangeListenerIds: append(
			slices.Collect(maps.Keys(self.providerTransportSettingsChangeListeners)),
			slices.Collect(maps.Keys(self.providerTransportStatusChangeListeners))...,
		),
		PacketStatsChangeListenerIds:                    slices.Collect(maps.Keys(self.packetStatsChangeListeners)),
		EgressContractStatsChangeListenerIds:            slices.Collect(maps.Keys(self.egressContractStatsChangeListeners)),
		EgressContractDetailsChangeListenerIds:          slices.Collect(maps.Keys(self.egressContractDetailsChangeListeners)),
		IngressContractStatsChangeListenerIds:           slices.Collect(maps.Keys(self.ingressContractStatsChangeListeners)),
		IngressContractDetailsChangeListenerIds:         slices.Collect(maps.Keys(self.ingressContractDetailsChangeListeners)),
		DnsResolverSettingsChangeListenerIds:            slices.Collect(maps.Keys(self.dnsResolverSettingsChangeListeners)),
		DnsResolverStatusChangeListenerIds:              slices.Collect(maps.Keys(self.dnsResolverStatusChangeListeners)),
		NetworkPeersChangeListenerIds:                   slices.Collect(maps.Keys(self.networkPeersChangeListeners)),
		BridgeStatusChangeListenerIds:                   slices.Collect(maps.Keys(self.bridgeStatusChangeListeners)),
		ProviderPacketStatsChangeListenerIds:            slices.Collect(maps.Keys(self.providerPacketStatsChangeListeners)),
		ProviderEgressContractStatsChangeListenerIds:    slices.Collect(maps.Keys(self.providerEgressContractStatsChangeListeners)),
		ProviderEgressContractDetailsChangeListenerIds:  slices.Collect(maps.Keys(self.providerEgressContractDetailsChangeListeners)),
		ProviderIngressContractStatsChangeListenerIds:   slices.Collect(maps.Keys(self.providerIngressContractStatsChangeListeners)),
		ProviderIngressContractDetailsChangeListenerIds: slices.Collect(maps.Keys(self.providerIngressContractDetailsChangeListeners)),
		ProviderStateListener:                           self.settings.BrowserStateOnly,
		BlockActionWindowDeltas:                         true,
		DnsLookupWindowDeltas:                           true,
		HttpResponseChunks:                              !self.settings.testingPredatesHttpResponseChunks,
		WindowMonitorEventListenerIds:                   windowMonitorListenerIds,
		State:                                           syncState,
	}
}

// Restores a request that never completed. Values queued while it was in
// flight win over the older request values.
func (self *DeviceRemote) restoreSyncState(syncState DeviceRemoteState) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	syncState.Merge(&self.state)
	self.state = syncState
}

// deviceRpcAttemptErrorResult reduces transport errors to a fixed vocabulary.
// The browser/extension side can retain this one marker per attempt without
// copying endpoint credentials, addresses, or raw error text into diagnostics.
func deviceRpcAttemptErrorResult(err error) string {
	if err == nil {
		return "ok"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "eof"
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
		return "closed"
	}
	if deviceRpcDialRefused(err) || deviceRpcDialPlanRefused(err) {
		return "refused"
	}
	var rpcError deviceRpcServerError
	if errors.As(err, &rpcError) {
		return "rpc-error"
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return "timeout"
	}
	return "transport-error"
}

func deviceRpcSyncRejectionResult(syncError string) string {
	switch {
	case strings.HasPrefix(syncError, "device rpc version mismatch:"):
		return "version-rejected"
	case strings.HasPrefix(syncError, "device instance mismatch:"):
		return "instance-rejected"
	default:
		return "rejected"
	}
}

func logDeviceRpcAttempt(log connect.Logger, stage string, result string) {
	log.Infof("[drpc-attempt] endpoint=remote stage=%s result=%s", stage, result)
}

func (self *DeviceRemote) run() {
	// Paces attempts: at least RpcReconnectTimeout between attempt starts,
	// longer after failures in a row, and a refused dial waited out
	// (deviceRemoteReconnectBackoff). Sync and transport replacement still wake
	// the loop at once, except that only a new transport ends a refusal's wait.
	backoff := newDeviceRemoteReconnectBackoff(self.settings)
	for {
		// where the wait for the next attempt runs from: here, or when the
		// dial returns
		attemptStart := time.Now()
		handleCtx, handleCancel := context.WithCancel(self.ctx)
		notify := self.reconnectMonitor.NotifyChannel()
		var resetNotify <-chan struct{}
		// what the attempt came to: none without a dialer, else refused (for
		// good, or for the network's plan),
		// synced, or failed
		attempted := false
		refused := false
		planRefused := false
		attemptSynced := false

		func() {
			defer handleCancel()

			// Snapshot the transport and the edge that invalidates exactly that
			// generation, then dial without holding stateLock.
			dialer := func() deviceRpcDialer {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				resetNotify = self.dialerChanged
				return self.dialer
			}()
			if dialer == nil {
				return
			}
			attempted = true
			forwardConn, reverseConn, err := dialer.Dial(handleCtx)
			// Begin the passive retry interval when Dial returns. This keeps
			// delayed transport setup from clustering the next dial.
			attemptStart = time.Now()
			if err != nil {
				logDeviceRpcAttempt(self.log, "dial", deviceRpcAttemptErrorResult(err))
				refused = deviceRpcDialRefused(err)
				planRefused = deviceRpcDialPlanRefused(err)
				return
			}
			if forwardConn == nil || reverseConn == nil {
				logDeviceRpcAttempt(self.log, "dial", "invalid-transport")
				if forwardConn != nil {
					forwardConn.Close()
				}
				if reverseConn != nil {
					reverseConn.Close()
				}
				return
			}
			defer reverseConn.Close()
			select {
			case <-handleCtx.Done():
				logDeviceRpcAttempt(self.log, "dial", "canceled")
				forwardConn.Close()
				return
			default:
			}

			service := &rpcClientWithTimeout{
				ctx:         self.ctx,
				log:         self.log,
				timeout:     self.settings.RpcCallTimeout,
				closeClient: forwardConn.Close,
				client:      newDeviceRpcClient(forwardConn),
			}
			synced := false
			defer func() {
				if !synced {
					service.Close()
				}
			}()

			// a change in this request fired the wake before it; only a newer
			// one is judged once the sync is done
			var syncRequest *DeviceRemoteSyncRequest
			syncRequest, notify = self.takeSyncRequestWithWake()
			if taken := self.settings.testingAfterSyncRequestTaken; taken != nil {
				taken(syncRequest)
			}
			restoreState := true
			defer func() {
				if restoreState {
					self.restoreSyncState(syncRequest.State)
				}
			}()

			var syncResponse *DeviceRemoteSyncResponse
			for followUpCount := 0; ; followUpCount += 1 {
				syncResponse, err = rpcCall[*DeviceRemoteSyncResponse](
					service,
					"DeviceLocalRpc.Sync",
					syncRequest,
					func() { service.Close() },
				)
				if err != nil {
					logDeviceRpcAttempt(self.log, "sync", deviceRpcAttemptErrorResult(err))
					return
				}
				if syncResponse.Error != "" {
					logDeviceRpcAttempt(self.log, "sync", deviceRpcSyncRejectionResult(syncResponse.Error))
					self.log.Infof("Sync error: %s", syncResponse.Error)
					func() {
						self.stateLock.Lock()
						defer self.stateLock.Unlock()
						self.syncError = syncResponse.Error
					}()
					return
				}
				if self.settings.SyncFollowUpMaxCount <= followUpCount {
					break
				}
				// What the app changed while that sync was in flight goes in
				// another over the same connection. The device takes a sync as
				// the start of a session until its reports start with the
				// reverse sync below, so nothing it reported before the change
				// can land after it.
				followUpSyncRequest, followUpNotify := self.takeFollowUpSyncRequest(syncRequest.State)
				if followUpSyncRequest == nil {
					break
				}
				syncRequest = followUpSyncRequest
				notify = followUpNotify
				if taken := self.settings.testingAfterSyncRequestTaken; taken != nil {
					taken(syncRequest)
				}
			}
			// a new connection, whose pushes of the provider state start after
			// the reverse sync below; the previous connection's reverse rpc is
			// joined, so none of its pushes can land after this
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.providerStatePushed = false
			}()

			self.log.Info("[dr]start device remote rpc")
			deviceRemoteRpc := newDeviceRemoteRpc(handleCtx, self)
			server := newDeviceRpcServer("DeviceRemoteRpc", deviceRemoteRpc, deviceRemoteRpcMethods())
			reverseDone := make(chan struct{})
			go connect.HandleError(func() {
				defer func() {
					handleCancel()
					deviceRemoteRpc.Close()
					close(reverseDone)
				}()
				server.ServeConn(reverseConn)
				self.log.Infof("[dr]sync reverse server done")
			}, func() {
				handleCancel()
				deviceRemoteRpc.Close()
			})
			defer func() {
				handleCancel()
				deviceRemoteRpc.Close()
				reverseConn.Close()
				<-reverseDone
				_ = deviceRemoteRpc.CloseAndWait(context.Background())
			}()

			if err := rpcCallNoArgVoid(
				service,
				"DeviceLocalRpc.SyncReverse",
				func() { service.Close() },
			); err != nil {
				logDeviceRpcAttempt(self.log, "sync-reverse", deviceRpcAttemptErrorResult(err))
				return
			}

			deviceRecreated := false
			deviceConfigurationChanged := false
			pendingState := false
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()

				// a read's answer from before this sync is overtaken
				self.stateRevision += 1
				self.lastKnownState = syncResponse.State
				if self.hasPendingConnectStateWithLock() {
					// a connect write made while this sync was in flight is not
					// in its reply; it stays last known until a sync takes it
					// (device_remote_connect_state.go)
					self.recordPendingConnectWriteWithLock(&self.state)
				}
				self.syncProviderStateWithLock(syncResponse.ProviderState)
				// as are the setting writes, also over the reply's provider
				// state (device_remote_setting_state.go)
				self.recordPendingSettingWritesWithLock()
				self.contractStatusRevision++
				self.syncError = ""
				// connected, and the waiters woken, only below, once the space
				// holds to the profile this sync brought
				if self.settings.BrowserStateOnly {
					self.browserService = service
				} else {
					self.service = service
				}
				self.reports = deviceRemoteRpc
				if self.hasDeviceGeneration && self.deviceGeneration != syncResponse.DeviceGeneration {
					deviceRecreated = true
				}
				// the first sync, a recreated device, or a device that reports no
				// generation, which may have been recreated unseen
				deviceConfigurationChanged = !self.hasDeviceGeneration ||
					deviceRecreated ||
					syncResponse.DeviceGeneration == ""
				self.deviceGeneration = syncResponse.DeviceGeneration
				self.hasDeviceGeneration = true
				pendingState = self.state.hasPendingSyncState()
				self.keepSyncedOverridesWithLock(syncRequest.State)
			}()
			// the device's profile is known now: this process's dials and
			// lookups follow its post quantum setting, before the sync is
			// published, so whoever it wakes (waitForSync, GetRemoteConnected)
			// finds the space holding to it. The space is called with no lock
			// held, which is why the sync is published in two steps.
			if self.settings.testingBeforeSyncSpacePostQuantum != nil {
				self.settings.testingBeforeSyncSpacePostQuantum()
			}
			self.syncSpacePostQuantumEncryption()
			// published: connected, and its waiters woken, unless a close took
			// this connection's service meanwhile (closeService,
			// closeServiceInstance), which leaves it disconnected
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if self.service != service && self.browserService != service {
					return
				}
				self.remoteConnected = true
				self.syncMonitor.NotifyAll()
			}()
			restoreState = false
			synced = true
			attemptSynced = true

			if !self.settings.BrowserStateOnly || self.settings.RequireRemoteApi {
				// The API switched from its pre-service direct fallback to this
				// published RPC generation. Wake only a refresh that failed across
				// that transition; healthy reconnects must not create auth traffic.
				// Ordinary BrowserStateOnly remotes keep using their direct API path,
				// so their RPC service is not an API-transport transition.
				self.GetApi().remoteTransportAvailable()
			}
			self.remoteChanged(true)
			// reads an app decides on once: whether to ask for a rating as a
			// connection succeeds, and whether the stay a provider row offers
			// keeps its extender. Started now, their answers are in by then
			// (device_remote_getter_read.go)
			self.GetShouldShowRatingDialog()
			self.GetSupportsExtenderPin()
			// a change of one sharing limit that waited for the sync to say
			// what the other is (device_remote_provide_share.go)
			self.writeProvideShareLimitsChange(provideShareLimitsChange{})
			// the values the device reports no change of, for the screens
			// that opened before this sync (device_remote_unreported.go)
			self.syncUnreportedValues()
			if deviceRecreated {
				self.deviceRecreated()
			}
			if deviceConfigurationChanged {
				self.deviceConfigurationChanged()
			}
			logDeviceRpcAttempt(self.log, "active", "ok")
			self.log.Infof("[dr]sync done")

			if pendingState {
				self.resync()
			}
			// when a kept session was asked for, and when its device process
			// must have been heard since; nil while no ask waits for that
			var askTime time.Time
			var heardDue <-chan time.Time
			for live := true; live; {
				select {
				case <-handleCtx.Done():
					live = false
				case <-notify:
					// armed again before the judgement, so a change after it
					// wakes the next round
					nextNotify := self.reconnectMonitor.NotifyChannel()
					replace := self.resyncDue(forwardConn)
					if replace {
						// notify stays fired, so the next attempt starts at once
						self.log.Infof("[dr]rpc state resync")
						live = false
					} else {
						notify = nextNotify
						if heardDue == nil && 0 < self.settings.SyncHeardTimeout {
							askTime = time.Now()
							heardDue = time.After(self.settings.SyncHeardTimeout)
						}
					}
					if judged := self.settings.testingAfterResyncJudged; judged != nil {
						judged(replace)
					}
				case <-heardDue:
					heardDue = nil
					silent := false
					if heardConn, ok := forwardConn.(deviceRpcHeardConn); ok && heardConn.heardTime().Before(askTime) {
						self.log.Infof("[dr]rpc session silent")
						silent = true
						live = false
					}
					if judged := self.settings.testingAfterHeardJudged; judged != nil {
						judged(silent)
					}
				case <-resetNotify:
					self.log.Infof("[dr]rpc transport reset")
					live = false
				}
			}
			self.log.Infof("[dr]handle done")

			service.Close()
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if self.service == service {
					self.service = nil
				}
				if self.browserService == service {
					self.browserService = nil
				}
				if self.reports == deviceRemoteRpc {
					self.reports = nil
				}
				self.remoteConnected = false
				for _, responseChannel := range self.httpResponseChannels {
					close(responseChannel)
				}
				clear(self.httpResponseChannels)
				clear(self.httpResponseBodies)
				clear(self.httpRequestBodies)
			}()
			// an upload this generation carried can no longer report back through it
			self.endPendingUploadLogs(service)

			self.remoteChanged(false)
			self.tunnelChanged(false)
		}()

		switch {
		case !attempted:
		case attemptSynced:
			backoff.synced()
		case refused:
			backoff.refused()
		case planRefused:
			backoff.planRefused()
		default:
			backoff.failed()
		}
		wait, stateWakes := backoff.wait()
		if !stateWakes {
			// a retry with the same dialer gets the same answer, or does until
			// the network's plan changes
			self.log.Infof("[dr]device rpc dial refused; next attempt in %s", wait)
			notify = nil
		}
		select {
		case <-self.ctx.Done():
			return
		case <-deviceRemoteWaitAfter(attemptStart, wait):
		case <-notify:
		case <-resetNotify:
			backoff.reset()
		}
	}
}

// must be called with state lock
func (self *DeviceRemote) closeService() {
	if self.service != nil {
		self.service.Close()
		self.service = nil
	}
	if self.browserService != nil {
		self.browserService.Close()
		self.browserService = nil
	}
	self.remoteConnected = false
}

// Closes a failed generation only if it is still the published service.
func (self *DeviceRemote) closeServiceInstance(service *rpcClient) {
	self.stateLock.Lock()
	matched := false
	if self.service == service {
		self.service = nil
		matched = true
	}
	if self.browserService == service {
		self.browserService = nil
		matched = true
	}
	if matched {
		self.remoteConnected = false
	}
	self.stateLock.Unlock()
	if matched {
		service.Close()
	}
}

func (self *DeviceRemote) setByJwt(byJwt string) {
	release := self.authPublication.Begin()
	if release == nil {
		return
	}
	defer release()

	self.log.Infof("DeviceLocal JWT refreshed")
	api := self.GetApi()
	if !api.deviceOwnsByJwt(self.authPublication, byJwt) {
		return
	}
	self.stateLock.Lock()
	previousByJwt := self.byJwt
	self.stateLock.Unlock()

	if self.networkSpace.asyncLocalState != nil {
		accepted, err := self.networkSpace.asyncLocalState.localState.replaceOwnedClientJwt(
			previousByJwt,
			byJwt,
			newId(self.instanceId),
			self.authPublication,
		)
		if err != nil {
			self.log.Errorf("failed to persist refreshed JWT: %v", err)
			return
		}
		if !accepted {
			return
		}
	}
	if !api.deviceOwnsByJwt(self.authPublication, byJwt) {
		return
	}

	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		self.byJwt = byJwt
	}()

	// fire listeners
	self.jwtRefreshed(byJwt)

	self.log.Infof("DeviceRemote onTokenRefreshSuccess complete, should have fired listeners")
}

// The cause is the rejection's, read with the rejected credential.
func (self *DeviceRemote) handleApiAuthLogout(cause string) {
	self.stateLock.Lock()
	self.byJwt = ""
	self.authLogoutCause = cause
	self.stateLock.Unlock()
	self.authLogout()
}

func (self *DeviceRemote) RefreshToken(attempt int) error {
	self.log.Infof("DeviceRemote RefreshToken attempt %d", attempt)
	self.GetApi().RequestJwtRefresh()
	return nil
}

func (self *DeviceRemote) SetPerformanceProfile(performanceProfile *PerformanceProfile) {
	// The device refuses a profile it cannot install (see
	// validatePerformanceProfile). Refuse it here too, so it is never sent or
	// queued for the next sync, and the previous profile stays in force.
	if err := validatePerformanceProfile(performanceProfile); err != nil {
		if self.log != nil && self.log.V(1).Enabled() {
			self.log.Infof("[dr]refused performance profile: %v", err)
		}
		return
	}
	performanceProfile = clonePerformanceProfile(performanceProfile)
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"PerformanceProfile",
		func() bool {
			if self.state.PerformanceProfile.IsSet {
				if performanceProfileValuesEqual(self.state.PerformanceProfile.Value, performanceProfile) {
					return false
				}
			} else if self.lastKnownState.PerformanceProfile.IsSet &&
				performanceProfileValuesEqual(self.lastKnownState.PerformanceProfile.Value, performanceProfile) {
				// Reapplying the same app value after resume must not cross the
				// process boundary. Representation changes still cross once so the
				// DeviceLocal getter/listener contract preserves what the app set;
				// DeviceLocal suppresses transport work when behavior is equivalent.
				return false
			}
			self.state.PerformanceProfile.Set(performanceProfile)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			devicePerformanceProfile := &DevicePerformanceProfile{
				PerformanceProfile: performanceProfile,
			}
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetPerformanceProfile", devicePerformanceProfile, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.PerformanceProfile.Unset()
			}
			// kept as last known also while pending, so the getter answers it
			// while a sync that took it is in flight (device_remote_setting_state.go)
			self.lastKnownState.PerformanceProfile.Set(performanceProfile)
			if err != nil || !self.takeDroppedReportWithLock("PerformanceProfile") {
				// the device reports it
				return nil
			}
			return deviceRemoteTellEachWithLock(
				self.performanceProfileChangeListeners,
				performanceProfile,
				func(listener PerformanceProfileChangeListener, performanceProfile *PerformanceProfile) {
					listener.PerformanceProfileChanged(clonePerformanceProfile(performanceProfile))
				},
			)
		},
	)
	// the pending write is the known profile from here
	self.syncSpacePostQuantumEncryption()
}

// Hands the post quantum setting of the profile the remote knows to its space,
// whose key exchange policy holds this process's platform dials and
// control-name lookups to it (NetworkSpace.setDevicePostQuantumEncryption).
// Before the remote knows the device's profile, the space keeps its default.
// Called with no lock held.
func (self *DeviceRemote) syncSpacePostQuantumEncryption() {
	performanceProfile, known := self.knownPerformanceProfile()
	if !known {
		return
	}
	self.networkSpace.setDevicePostQuantumEncryption(self, performanceProfile != nil && performanceProfile.PostQuantumEncryption)
}

// As the device answers: not on a hosted one.
func (self *DeviceRemote) postQuantumEncryptionAvailable() bool {
	return !self.settings.DisableHostedIncompatible
}

// The profile the remote holds without asking the device: a pending write,
// else the last the device answered or reported, which its syncs and its
// profile reports keep current. known is false before either. For a reader on
// a notification path, where a remote call would wait on the device.
func (self *DeviceRemote) knownPerformanceProfile() (performanceProfile *PerformanceProfile, known bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state.PerformanceProfile.IsSet {
		return clonePerformanceProfile(self.state.PerformanceProfile.Value), true
	}
	if self.lastKnownState.PerformanceProfile.IsSet {
		return clonePerformanceProfile(self.lastKnownState.PerformanceProfile.Value), true
	}
	return nil, false
}

func (self *DeviceRemote) GetPerformanceProfile() *PerformanceProfile {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.PerformanceProfile.IsSet {
		return clonePerformanceProfile(self.state.PerformanceProfile.Value)
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetPerformanceProfile",
		func(devicePerformanceProfile *DevicePerformanceProfile) func() {
			if devicePerformanceProfile == nil {
				return nil
			}
			performanceProfile := devicePerformanceProfile.PerformanceProfile
			changed := !self.lastKnownState.PerformanceProfile.IsSet ||
				!performanceProfileValuesEqual(self.lastKnownState.PerformanceProfile.Value, performanceProfile)
			self.lastKnownState.PerformanceProfile.Set(clonePerformanceProfile(performanceProfile))
			if !changed {
				return nil
			}
			tell := deviceRemoteTellWithLock(
				self,
				self.performanceProfileChangeListeners,
				self.performanceProfileWithLock,
				func(listener PerformanceProfileChangeListener, performanceProfile *PerformanceProfile) {
					listener.PerformanceProfileChanged(clonePerformanceProfile(performanceProfile))
				},
			)
			// after the lock, as the tell
			return func() {
				self.syncSpacePostQuantumEncryption()
				if tell != nil {
					tell()
				}
			}
		},
	)
	return self.performanceProfileWithLock()
}

// What GetPerformanceProfile answers. Must be called with stateLock.
func (self *DeviceRemote) performanceProfileWithLock() *PerformanceProfile {
	return clonePerformanceProfile(self.state.PerformanceProfile.Get(
		self.lastKnownState.PerformanceProfile.Get(nil),
	))
}

// post quantum identity

func (self *DeviceRemote) GetPublicIdentityKey() []byte {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetPublicIdentityKey",
		func() any {
			return self.lastPublicIdentityKey
		},
		func(devicePublicIdentityKey *DevicePublicIdentityKey) func() {
			if devicePublicIdentityKey != nil {
				self.lastPublicIdentityKey = devicePublicIdentityKey.PublicKey
			}
			return nil
		},
		nil,
		// the identity screen shows it beside the providers'
		self.tellProviderIdentities,
	)
	// the last known key, also while the device process cannot be reached:
	// the identity key is long-lived. nil when never observed
	return self.lastPublicIdentityKey
}

func (self *DeviceRemote) GetPublicIdentityKeyHash() string {
	publicIdentityKey := self.GetPublicIdentityKey()
	if len(publicIdentityKey) == 0 {
		return ""
	}
	return PublicIdentityKeyHash(publicIdentityKey)
}

// GetProviderFamilyTransportStatus answers the last readout of the local
// device (the provider runs there; on ios that is the packet tunnel extension),
// which a read in the background refreshes (device_remote_getter_read.go),
// else all unknown.
func (self *DeviceRemote) GetProviderFamilyTransportStatus() *ProviderFamilyTransportStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetProviderFamilyTransportStatus",
		func(status *ProviderFamilyTransportStatus) func() {
			if status != nil {
				self.lastProviderFamilyTransportStatus = cloneProviderFamilyTransportStatus(status)
			}
			return nil
		},
	)
	if self.lastProviderFamilyTransportStatus != nil {
		return cloneProviderFamilyTransportStatus(self.lastProviderFamilyTransportStatus)
	}
	return unknownProviderFamilyTransportStatus()
}

// GetExtenderStatus answers the last readout of the local device, which on
// ios is the packet tunnel extension -- the process whose directory carries the
// dials the panel is describing (K5). Its reports and a read in the background
// refresh it (device_remote_getter_read.go). It is the empty status when there
// has never been one, so a panel opened before the first sync renders rather
// than branching.
func (self *DeviceRemote) GetExtenderStatus() *ExtenderStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a device process from before this method degrades to the cached or
	// empty status rather than losing its rpc session over a panel
	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetExtenderStatus",
		func(status *DeviceRemoteExtenderStatus) func() {
			if status == nil || status.ExtenderStatus == nil {
				return nil
			}
			changed := !reflect.DeepEqual(self.lastExtenderStatus, status.ExtenderStatus)
			self.lastExtenderStatus = status.ExtenderStatus
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.extenderStatusChangeListeners,
				self.extenderStatusWithLock,
				ExtenderStatusChangeListener.ExtenderStatusChanged,
			)
		},
		nil,
	)
	return self.extenderStatusWithLock()
}

// What GetExtenderStatus answers. Must be called with stateLock.
func (self *DeviceRemote) extenderStatusWithLock() *ExtenderStatus {
	if self.lastExtenderStatus != nil {
		return self.lastExtenderStatus.toExtenderStatus()
	}
	return emptyExtenderStatus()
}

// GetExtenderProvideStatus answers the last readout of the local device,
// which is where the role runs (N2, F3); its reports and a read in the
// background refresh it (device_remote_getter_read.go). The state and reason
// of N3 are already derived there, so every app behind the rpc renders the
// rule the device decided. It is the unsupported status when there has never
// been one. A device process too old to answer the method always reports
// unsupported, so the row is hidden rather than dead (N1).
func (self *DeviceRemote) GetExtenderProvideStatus() *ExtenderProvideStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a device process from before this method keeps its rpc session
	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetExtenderProvideStatus",
		func(status *ExtenderProvideStatus) func() {
			if status == nil {
				return nil
			}
			changed := !reflect.DeepEqual(self.lastExtenderProvideStatus, status)
			self.lastExtenderProvideStatus = cloneExtenderProvideStatus(status)
			if !changed {
				return nil
			}
			return self.tellExtenderProvideStatusWithLock()
		},
		func() func() {
			// the role is unsupported there even when a newer process answered
			// before a downgrade, so the last value goes with it: a kept one
			// would leave the row visible with a toggle that reaches nothing
			changed := self.lastExtenderProvideStatus != nil
			self.lastExtenderProvideStatus = nil
			if !changed {
				return nil
			}
			return self.tellExtenderProvideStatusWithLock()
		},
	)
	return self.extenderProvideStatusWithLock()
}

// What GetExtenderProvideStatus answers. Must be called with stateLock.
func (self *DeviceRemote) extenderProvideStatusWithLock() *ExtenderProvideStatus {
	if self.lastExtenderProvideStatus != nil {
		return cloneExtenderProvideStatus(self.lastExtenderProvideStatus)
	}
	return unsupportedExtenderProvideStatus()
}

// Must be called with stateLock.
func (self *DeviceRemote) tellExtenderProvideStatusWithLock() func() {
	return deviceRemoteTellWithLock(
		self,
		self.extenderProvideStatusChangeListeners,
		self.extenderProvideStatusWithLock,
		ExtenderProvideStatusChangeListener.ExtenderProvideStatusChanged,
	)
}

// Tells the provider extender status listeners the last status, on the
// connection's report dispatcher. Called without stateLock.
func (self *DeviceRemote) tellExtenderProvideStatus() {
	deviceRemoteTellListeners(
		self,
		self.extenderProvideStatusChangeListeners,
		self.extenderProvideStatusWithLock,
		ExtenderProvideStatusChangeListener.ExtenderProvideStatusChanged,
	)
}

// GetClientLimitStatus answers the last readout of the local device, whose
// provider holds the platform connection (on ios that is the packet tunnel
// extension); its reports and a read in the background refresh it
// (device_remote_getter_read.go). It is no hold when there has never been one
// or the last one's retry time has passed, since the device ends a hold then
// by itself. A device process too old to answer keeps its rpc session and
// reads no hold.
func (self *DeviceRemote) GetClientLimitStatus() *ClientLimitStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetClientLimitStatus",
		func(status *ClientLimitStatus) func() {
			if status == nil {
				return nil
			}
			changed := !reflect.DeepEqual(self.lastClientLimitStatus, status)
			self.lastClientLimitStatus = cloneClientLimitStatus(status)
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.clientLimitStatusChangeListeners,
				self.clientLimitStatusWithLock,
				ClientLimitStatusChangeListener.ClientLimitStatusChanged,
			)
		},
		nil,
	)
	return self.clientLimitStatusWithLock()
}

// What GetClientLimitStatus answers. Must be called with stateLock.
func (self *DeviceRemote) clientLimitStatusWithLock() *ClientLimitStatus {
	return cachedClientLimitStatus(self.lastClientLimitStatus, time.Now())
}

// cachedClientLimitStatus is a remote's last client limit readout as it reads
// at `now` with no service: none when there is none, or when it is a hold whose
// retry time has passed, which the device has ended by itself since, so a
// caller never acts on a hold that is over (a health audit that keeps off a
// held tunnel).
func cachedClientLimitStatus(last *ClientLimitStatus, now time.Time) *ClientLimitStatus {
	if last == nil {
		return noneClientLimitStatus()
	}
	if last.Status == ClientLimitStatusExceeded && last.RetryTime <= now.UnixMilli() {
		return noneClientLimitStatus()
	}
	return cloneClientLimitStatus(last)
}

// RetryClientLimit asks the local device, whose provider holds the platform
// connection, to end its client limit hold (DeviceLocal.RetryClientLimit). With
// no service it ends none: nothing is queued, since a retry is the user's
// answer to a hold now and a later replay could end a hold the user never saw.
// A device process too old to answer keeps its rpc session and ends none, which
// is what the caller reads from false.
func (self *DeviceRemote) RetryClientLimit() bool {
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	retried, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.RetryClientLimit", rpcCleanup)
	})
	if err != nil {
		return false
	}
	return retried
}

// RetryClientLimitAfterChange asks the local device to end its client limit
// hold after a change that frees a slot or raises the limit
// (DeviceLocal.RetryClientLimitAfterChange). With no service it ends none, as
// RetryClientLimit does. A device process too old to know it gets
// RetryClientLimit instead, which still ends the hold within its floor.
func (self *DeviceRemote) RetryClientLimitAfterChange() bool {
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	retried, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.RetryClientLimitAfterChange", rpcCleanup)
	})
	if err != nil {
		if !rpcMissingMethodError(err) || self.service == nil {
			return false
		}
		retried, err = deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
			return rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.RetryClientLimit", rpcCleanup)
		})
		if err != nil {
			return false
		}
	}
	return retried
}

// GetTransportDelay answers the last value the local device answered or
// pushed, whose multi client measures the window transports (on ios that is
// the packet tunnel extension), else normal operation. A read in the
// background refreshes it (device_remote_getter_read.go); a push that lands
// while it is out wins over its answer. A device process too old to answer
// keeps its rpc session and reads normal operation. Never nil.
func (self *DeviceRemote) GetTransportDelay() *TransportDelay {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetTransportDelay",
		func(delay *TransportDelay) func() {
			if delay == nil {
				return nil
			}
			// the levels, as the device reports them: the rates and queues
			// beside them move with every sample
			changed := transportDelayLevelChanged(self.transportDelayWithLock(), delay)
			self.lastTransportDelay = cloneTransportDelay(delay)
			self.transportDelayRevision++
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.transportDelayChangeListeners,
				self.transportDelayWithLock,
				TransportDelayChangeListener.TransportDelayChanged,
			)
		},
		nil,
	)
	return self.transportDelayWithLock()
}

// What GetTransportDelay answers. Must be called with stateLock.
func (self *DeviceRemote) transportDelayWithLock() *TransportDelay {
	if self.lastTransportDelay != nil {
		return cloneTransportDelay(self.lastTransportDelay)
	}
	return noneTransportDelay()
}

// GetSupportsExtenderPin asks the local device whether it keeps a stayed-on exit
// on its extender (K10). A device process too old to have the method answers
// false and keeps its session, so the app offers the plain stay instead of a
// pin the process would drop. A device that cannot be reached reads the last
// answer. The provider rows offer the stay, so the listeners of the connected
// provider locations are told an answer they were not.
func (self *DeviceRemote) GetSupportsExtenderPin() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetSupportsExtenderPin",
		func() any {
			return self.lastSupportsExtenderPin
		},
		func(supports bool) func() {
			self.lastSupportsExtenderPin = supports
			return nil
		},
		func() {
			self.lastSupportsExtenderPin = false
		},
		self.connectedProviderLocationsChanged,
	)
	return self.lastSupportsExtenderPin
}

// GetProvideExtender answers the setting of the local device, which owns the
// space it is stored in (N2, F3): the value queued for it, else the last value
// read, which a read in the background refreshes (device_remote_getter_read.go),
// else the local default, which is on -- exactly as the provide mode reads.
func (self *DeviceRemote) GetProvideExtender() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.ProvideExtender.IsSet {
		return self.state.ProvideExtender.Value
	}
	// as the status above: a device process that does not have the method
	// yet keeps its session. The row is hidden against it, since its status
	// reports the role unsupported.
	answer := func() bool {
		return self.state.ProvideExtender.Get(self.lastKnownState.ProvideExtender.Get(true))
	}
	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetProvideExtender",
		func() any {
			return answer()
		},
		func(provideExtender bool) func() {
			self.lastKnownState.ProvideExtender.Set(provideExtender)
			return nil
		},
		nil,
		// the extender rows show it beside the status
		self.tellExtenderProvideStatus,
	)
	return answer()
}

// SetProvideExtender writes the setting through to the local device, which
// persists it and applies it at once (N4). While the device process cannot be
// reached the value is queued and replayed at the next sync, as the provide
// mode is, so the toggle does not snap back while a daemon restarts. A device
// process too old to have the setter drops the write instead of queueing it:
// its status reports the role unsupported, the row is hidden, and a queued
// value would replay on every reconnect for as long as that process runs. A
// hosted device never runs the role (G1), so the setter is guarded there as
// SetProvideMode is.
func (self *DeviceRemote) SetProvideExtender(provideExtender bool) {
	if self.hostedIncompatibleGuarded("SetProvideExtender") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideExtender",
		func() bool {
			self.state.ProvideExtender.Set(provideExtender)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetProvideExtender", provideExtender, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				self.state.ProvideExtender.Unset()
				self.lastKnownState.ProvideExtender.Set(provideExtender)
			case rpcMissingMethodError(err):
				self.state.ProvideExtender.Unset()
				self.log.Infof("[dr]provide extender dropped: the device process has no setter")
			default:
				// a queued value is kept as last known too, so the getter
				// answers it while a sync that took it is in flight
				// (device_remote_setting_state.go)
				self.lastKnownState.ProvideExtender.Set(provideExtender)
			}
			return nil
		},
	)
}

// GetProvideExtenderPortMapping reads the router port mapping setting through
// to the local device, which owns the space it is stored in (connect
// EXTENDER.md S10). A device that cannot be reached, or one too old to answer,
// reads the value queued for it, else the last value read, else off -- the
// apps' default, so an app never shows a port opened that it cannot confirm.
func (self *DeviceRemote) GetProvideExtenderPortMapping() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.ProvideExtenderPortMapping.IsSet {
		return self.state.ProvideExtenderPortMapping.Value
	}
	answer := func() bool {
		return self.state.ProvideExtenderPortMapping.Get(self.lastKnownState.ProvideExtenderPortMapping.Get(false))
	}
	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetProvideExtenderPortMapping",
		func() any {
			return answer()
		},
		func(portMapping bool) func() {
			self.lastKnownState.ProvideExtenderPortMapping.Set(portMapping)
			return nil
		},
		nil,
		// the extender rows show it beside the status
		self.tellExtenderProvideStatus,
	)
	return answer()
}

// SetProvideExtenderPortMapping writes the setting through to the local device,
// which persists it and applies it at once (S10). While the device process
// cannot be reached the value is queued and replayed at the next sync, as the
// provider extender setting is. A device process too old to have the setter
// drops the write instead of queueing it: it maps nothing, and a queued value
// would replay on every reconnect. A hosted device never runs the role (G1), so
// the setter is guarded there as SetProvideExtender is.
func (self *DeviceRemote) SetProvideExtenderPortMapping(portMapping bool) {
	if self.hostedIncompatibleGuarded("SetProvideExtenderPortMapping") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideExtenderPortMapping",
		func() bool {
			self.state.ProvideExtenderPortMapping.Set(portMapping)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetProvideExtenderPortMapping", portMapping, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				self.state.ProvideExtenderPortMapping.Unset()
				self.lastKnownState.ProvideExtenderPortMapping.Set(portMapping)
			case rpcMissingMethodError(err):
				self.state.ProvideExtenderPortMapping.Unset()
				self.log.Infof("[dr]provide extender port mapping dropped: the device process has no setter")
			default:
				// a queued value is kept as last known too, as SetProvideExtender keeps it
				self.lastKnownState.ProvideExtenderPortMapping.Set(portMapping)
			}
			return nil
		},
	)
}

// GetMeasurementsEnabled answers the setting of the local device, which owns
// the space it is stored in (lag.dev/PLAN.md C4): the value queued for it, else
// the last value read, which a read in the background refreshes
// (device_remote_getter_read.go), else on -- exactly as the provider extender
// setting reads.
func (self *DeviceRemote) GetMeasurementsEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.MeasurementsEnabled.IsSet {
		return self.state.MeasurementsEnabled.Value
	}
	answer := func() bool {
		return self.state.MeasurementsEnabled.Get(self.lastKnownState.MeasurementsEnabled.Get(true))
	}
	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetMeasurementsEnabled",
		func() any {
			return answer()
		},
		func(measurementsEnabled bool) func() {
			self.lastKnownState.MeasurementsEnabled.Set(measurementsEnabled)
			return nil
		},
		nil,
		// the extender rows show it beside the status
		self.tellExtenderProvideStatus,
	)
	return answer()
}

// SetMeasurementsEnabled writes the setting through to the local device, which
// persists it and applies it at once (lag.dev/PLAN.md C4). While the device
// process cannot be reached the value is queued and replayed at the next sync,
// so the toggle does not snap back while a daemon restarts. A device process
// too old to have the setter drops the write instead of queueing it: it has no
// measurement API to turn off, and a queued value would replay on every
// reconnect. A hosted device never runs the role (G1), so the setter is
// guarded there as SetProvideExtender is.
func (self *DeviceRemote) SetMeasurementsEnabled(measurementsEnabled bool) {
	if self.hostedIncompatibleGuarded("SetMeasurementsEnabled") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"MeasurementsEnabled",
		func() bool {
			self.state.MeasurementsEnabled.Set(measurementsEnabled)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetMeasurementsEnabled", measurementsEnabled, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				self.state.MeasurementsEnabled.Unset()
				self.lastKnownState.MeasurementsEnabled.Set(measurementsEnabled)
			case rpcMissingMethodError(err):
				self.state.MeasurementsEnabled.Unset()
				self.log.Infof("[dr]measurements enabled dropped: the device process has no setter")
			default:
				// a queued value is kept as last known too, as SetProvideExtender keeps it
				self.lastKnownState.MeasurementsEnabled.Set(measurementsEnabled)
			}
			return nil
		},
	)
}

// ResetExtenders resets the extender state of this process's space and of the
// space the device runs in (E7). This process mints the reset and applies it
// to its own space, whose values it persists with the reset's id, then hands
// the id to the device process, which applies it at once. While that process
// cannot be reached the id is queued and replayed at the next sync, and a
// process without the method drops it rather than queueing it forever: the
// next import of the space carries the reset there in either case. A hosted
// device never resets, since its space is not this customer's.
func (self *DeviceRemote) ResetExtenders() {
	if self.hostedIncompatibleGuarded("ResetExtenders") {
		return
	}
	// the space restarts its extender network, so it is reset with no device
	// lock held; a remote built without a space still resets the device's
	resetId := connect.NewId().String()
	if self.networkSpace != nil {
		resetId = self.networkSpace.ResetExtenders()
	}

	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ExtenderReset",
		func() bool {
			self.state.ExtenderReset.Set(resetId)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.ApplyExtenderReset", resetId, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				self.state.ExtenderReset.Unset()
			case rpcMissingMethodError(err):
				self.state.ExtenderReset.Unset()
				self.log.Infof("[dr]extender reset dropped: the device process has no reset")
			}
			return nil
		},
	)
}

// GetExtenderStats answers the last stats the local device answered, where
// the role runs (O2), with the semantics of GetProviderPacketStats: a read in
// the background refreshes them (device_remote_getter_read.go), and nil when
// there is no service or no answer yet. Unlike that read, a device process
// from before this method keeps its rpc session and answers nil -- the row and
// the section are hidden for such a device anyway (N1), and losing rpc control
// of the tunnel over a chart would be the wrong trade.
func (self *DeviceRemote) GetExtenderStats() *ExtenderStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	stats, ok := deviceRemoteNewerNoArgGetterAnswerWithLock[*DeviceRemoteExtenderStats](
		self,
		"DeviceLocalRpc.GetExtenderStats",
		nil, nil,
	)
	if !ok || stats == nil {
		return nil
	}
	return stats.ExtenderStats
}

func (self *DeviceRemote) GetProviderIdentities() *ProviderIdentityList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetProviderIdentities",
		func(deviceProviderIdentities *DeviceProviderIdentities) func() {
			if deviceProviderIdentities == nil {
				return nil
			}
			if !self.learnProviderIdentitiesWithLock(deviceProviderIdentities.toProviderIdentityList().getAll()) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.providerIdentityChangeListeners,
				func() struct{} {
					self.providerIdentitiesUntold = false
					return struct{}{}
				},
				func(listener ProviderIdentityChangeListener, _ struct{}) {
					listener.ProviderIdentitiesChanged()
				},
			)
		},
	)
	// the last known identities, also while the device process cannot be
	// reached. empty (never nil) when never observed
	providerIdentities := NewProviderIdentityList()
	providerIdentities.addAll(self.lastProviderIdentities...)
	return providerIdentities
}

// Tells the provider identity listeners, on the connection's report
// dispatcher. Called without stateLock.
func (self *DeviceRemote) tellProviderIdentities() {
	deviceRemoteTellListeners(
		self,
		self.providerIdentityChangeListeners,
		func() struct{} {
			self.providerIdentitiesUntold = false
			return struct{}{}
		},
		func(listener ProviderIdentityChangeListener, _ struct{}) {
			listener.ProviderIdentitiesChanged()
		},
	)
}

// Sync asks for a session with the device process as soon as possible. It is
// not required, since the remote tries until it has one; it ends the wait
// before the next attempt.
//
// With a live session it changes nothing: the session carries the app's writes
// as they are made and the device reports its changes, so a caller may ask as
// often as it likes while it waits for a tunnel to come up. A session that only
// looks live is replaced: one whose device process has missed its keepalives
// (SessionSilentTimeout) at once, and one whose device process is not heard
// after the ask within SyncHeardTimeout. A connection that closed, as when the
// device process restarts or serves another rpc session, ends its session by
// itself, and the next one is dialed at once.
//
// A browser remote (BrowserStateOnly) sends its writes and its listeners only in
// the sync of a new session, so there each call replaces the session. Its
// binding calls this after each setter.
func (self *DeviceRemote) Sync() {
	self.reconnectMonitor.NotifyAll()
}

// Asks for a sync of a change made while no session was there to send it over.
// A sync request taken later has it: that of the next session, or a follow-up of
// the sync in flight. A session that came up without it is replaced.
func (self *DeviceRemote) resync() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.resyncWithLock()
}

// resync, in the locked scope of the change it is for, so a request that holds
// the change never asks for another.
func (self *DeviceRemote) resyncWithLock() {
	self.resyncPending = true
	self.reconnectMonitor.NotifyAll()
}

// Whether a wake of the run loop replaces the live session on conn: it lacks a
// change, or its device process went silent (Sync).
func (self *DeviceRemote) resyncDue(conn net.Conn) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.resyncPending || self.settings.BrowserStateOnly {
		return true
	}
	heardConn, ok := conn.(deviceRpcHeardConn)
	if !ok || self.settings.KeepAliveTimeout <= 0 || self.settings.SessionSilentTimeout <= 0 {
		// a connection that does not say when its peer was last heard, or
		// whose peer need not be
		return true
	}
	return self.settings.SessionSilentTimeout <= time.Since(heardConn.heardTime())
}

// SetRpcServer points the rpc transport at hostPort (e.g. "127.0.0.1:12042"),
// pinning the server certificate in serverCertPem and presenting clientPem
// (cert+key) as the client identity for mTLS. An empty serverCertPem uses an
// unencrypted connection. A live connection is dropped and reconnected with the
// new transport. Apps call this per vpn session with fresh key material.
func (self *DeviceRemote) SetRpcServer(clientPem string, serverCertPem string, hostPort string) error {
	address, err := parseDeviceRemoteAddress(hostPort)
	if err != nil {
		return err
	}

	closed := false
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			closed = true
			return false
		}

		// idempotent: if the transport config is unchanged, do not swap the
		// dialer or reset a live connection. re-applying the same server (e.g.
		// on every state change) must not tear down and resync the session.
		if self.dialer != nil &&
			self.rpcHostPort == hostPort &&
			self.rpcClientPem == clientPem &&
			self.rpcServerCertPem == serverCertPem {
			return false
		}

		self.dialer = NewWebsocketDeviceRpcDialer(address, clientPem, serverCertPem, self.settings)
		self.rpcHostPort = hostPort
		self.rpcClientPem = clientPem
		self.rpcServerCertPem = serverCertPem
		close(self.dialerChanged)
		self.dialerChanged = make(chan struct{})
		return true
	}()
	if closed {
		return fmt.Errorf("device remote is closed")
	}

	if changed {
		self.log.Infof("[dr]set rpc server %s (mtls=%t)", address.HostPort(), len(clientPem) != 0)
	}
	return nil
}

func (self *DeviceRemote) waitForSync(timeout time.Duration) bool {

	synced, notify := func() (bool, chan struct{}) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.remoteConnected {
			return true, nil
		}
		return false, self.syncMonitor.NotifyChannel()
	}()
	if synced {
		return true
	} else if 0 <= timeout {
		select {
		case <-self.ctx.Done():
			return false
		case <-notify:
			return true
		case <-time.After(timeout):
			return false
		}
	} else {
		select {
		case <-self.ctx.Done():
			return false
		case <-notify:
			return true
		}
	}
}

func (self *DeviceRemote) getService() *rpcClient {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.service
}

// getHttpService returns the forward RPC client used by API-over-device-rpc.
// BrowserStateOnly deliberately keeps synchronous Device getters away from the
// browser websocket, but extension-backed API calls run on API goroutines and
// must still use that private client. Ordinary browser remotes retain their
// existing local API behavior unless RequireRemoteApi is explicitly enabled.
func (self *DeviceRemote) getHttpService() *rpcClient {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.service != nil {
		return self.service
	}
	if self.settings.RequireRemoteApi {
		return self.browserService
	}
	return nil
}

func (self *DeviceRemote) GetClientId() *Id {
	return newId(self.clientId)
}

func (self *DeviceRemote) GetInstanceId() *Id {
	return newId(self.instanceId)
}

func (self *DeviceRemote) GetApi() *Api {
	return self.networkSpace.GetApi()
}

// Returns this native remote's published provider client, never an admin
// installed on the shared API during relogin. Platform remotes use a member
// credential for control, not a provider client, so this getter is empty there.
func (self *DeviceRemote) GetClientJwt() string {
	if self.settings.DisableHostedIncompatible {
		return ""
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.byJwt
}

func (self *DeviceRemote) GetNetworkSpace() *NetworkSpace {
	return self.networkSpace
}

// Reports whether a platform-owned setter should be ignored before it can
// reach either rpc or the remote's pending and last-known state.
func (self *DeviceRemote) hostedIncompatibleGuarded(name string) bool {
	if self.settings.DisableHostedIncompatible {
		self.log.Infof("[dr]hosted incompatible: %s ignored", name)
		return true
	}
	return false
}

func (self *DeviceRemote) SetTunnelStarted(tunnelStarted bool) {
	if self.hostedIncompatibleGuarded("SetTunnelStarted") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"TunnelStarted",
		func() bool {
			self.state.TunnelStarted.Set(tunnelStarted)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetTunnelStarted", tunnelStarted, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.TunnelStarted.Unset()
				self.lastKnownState.TunnelStarted.Set(tunnelStarted)
			}
			return nil
		},
	)
}

func (self *DeviceRemote) GetTunnelStarted() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetTunnelStarted",
		func(tunnelStarted bool) func() {
			if !deviceRemoteLearnWithLock(&self.lastKnownState.TunnelStarted, tunnelStarted) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.tunnelChangeListeners,
				self.tunnelStartedWithLock,
				TunnelChangeListener.TunnelChanged,
			)
		},
	)
	return self.tunnelStartedWithLock()
}

// What GetTunnelStarted answers: also the last known state while the device
// process cannot be reached, as the other getters answer (GetContractStatus,
// GetWindowStatus, ...). Must be called with stateLock.
func (self *DeviceRemote) tunnelStartedWithLock() bool {
	return self.state.TunnelStarted.Get(
		self.lastKnownState.TunnelStarted.Get(self.settings.DefaultTunnelStarted),
	)
}

func (self *DeviceRemote) GetContractStatus() *ContractStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetContractStatus",
		func(status *DeviceRemoteContractStatus) func() {
			if status == nil {
				return nil
			}
			changed := !self.lastKnownState.ContractStatus.IsSet ||
				!reflect.DeepEqual(self.lastKnownState.ContractStatus.Value, status.ContractStatus)
			self.lastKnownState.ContractStatus.Set(status.ContractStatus)
			self.contractStatusRevision++
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.contractStatusChangeListeners,
				self.contractStatusWithLock,
				ContractStatusChangeListener.ContractStatusChanged,
			)
		},
	)
	return self.contractStatusWithLock()
}

// What GetContractStatus answers. Must be called with stateLock.
func (self *DeviceRemote) contractStatusWithLock() *ContractStatus {
	return self.state.ContractStatus.Get(
		self.lastKnownState.ContractStatus.Get(nil),
	)
}

func (self *DeviceRemote) GetWindowStatus() *WindowStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetWindowStatus",
		func(status *DeviceRemoteWindowStatus) func() {
			if status == nil {
				return nil
			}
			if !deviceRemoteLearnDeepWithLock(&self.lastKnownState.WindowStatus, status.WindowStatus) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.windowStatusChangeListeners,
				self.windowStatusWithLock,
				WindowStatusChangeListener.WindowStatusChanged,
			)
		},
	)
	return self.windowStatusWithLock()
}

// What GetWindowStatus answers. Must be called with stateLock.
func (self *DeviceRemote) windowStatusWithLock() *WindowStatus {
	return self.state.WindowStatus.Get(
		self.lastKnownState.WindowStatus.Get(nil),
	)
}

// the license list is embedded in this process's SDK; no rpc needed
func (self *DeviceRemote) GetLicenses(app string) *LicenseInfoList {
	return GetLicenses(app)
}

// GetStats answers the counters as the local device last answered them, with
// the semantics of GetExtenderStats: a copy that a read in the background
// replaces, and nil when there is no service or no answer yet, or when the
// device process is from before the read. nil for a hosted device too, which
// doesn't serve it.
func (self *DeviceRemote) GetStats() *DeviceStats {
	if self.settings.DisableHostedIncompatible {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	stats, ok := deviceRemoteNewerNoArgGetterAnswerWithLock[*DeviceStatsRpc](self, "DeviceLocalRpc.GetDeviceStats", nil, nil)
	if !ok || stats == nil {
		return nil
	}
	return stats.toDeviceStats()
}

/**
 * Ratings dialog
 */

func (self *DeviceRemote) GetShouldShowRatingDialog() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	shouldShowRatingDialog, _ := deviceRemoteNoArgGetterAnswerWithLock[bool](self, "DeviceLocalRpc.GetShouldShowRatingDialog", nil, nil)
	return shouldShowRatingDialog
}

func (self *DeviceRemote) GetCanShowRatingDialog() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.CanShowRatingDialog.IsSet {
		return self.state.CanShowRatingDialog.Value
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetCanShowRatingDialog",
		func(value bool) func() {
			if !deviceRemoteLearnWithLock(&self.lastKnownState.CanShowRatingDialog, value) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.canShowRatingDialogChangeListeners,
				self.canShowRatingDialogWithLock,
				CanShowRatingDialogChangeListener.CanShowRatingDialogChanged,
			)
		},
	)
	return self.canShowRatingDialogWithLock()
}

// What GetCanShowRatingDialog answers. Must be called with stateLock.
func (self *DeviceRemote) canShowRatingDialogWithLock() bool {
	return self.state.CanShowRatingDialog.Get(
		self.lastKnownState.CanShowRatingDialog.Get(self.settings.DefaultCanShowRatingDialog),
	)
}

func (self *DeviceRemote) SetCanShowRatingDialog(canShowRatingDialog bool) {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"CanShowRatingDialog",
		func() bool {
			self.state.CanShowRatingDialog.Set(canShowRatingDialog)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetCanShowRatingDialog", canShowRatingDialog, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.CanShowRatingDialog.Unset()
				self.lastKnownState.CanShowRatingDialog.Set(canShowRatingDialog)
				if !self.takeDroppedReportWithLock("CanShowRatingDialog") {
					// the device reports it
					return nil
				}
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			return self.canShowRatingDialogChangedWithLock(self.canShowRatingDialogWithLock(), false)
		},
	)
}

/**
 * Intro funnel prompt
 */

func (self *DeviceRemote) GetCanPromptIntroFunnel() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.CanPromptIntroFunnel.IsSet {
		return self.state.CanPromptIntroFunnel.Value
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetCanPromptIntroFunnel",
		func(value bool) func() {
			if !deviceRemoteLearnWithLock(&self.lastKnownState.CanPromptIntroFunnel, value) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.canPromptIntroFunnelChangeListeners,
				self.canPromptIntroFunnelWithLock,
				CanPromptIntroFunnelChangeListener.CanPromptIntroFunnelChanged,
			)
		},
	)
	return self.canPromptIntroFunnelWithLock()
}

// What GetCanPromptIntroFunnel answers. Must be called with stateLock.
func (self *DeviceRemote) canPromptIntroFunnelWithLock() bool {
	return self.state.CanPromptIntroFunnel.Get(
		self.lastKnownState.CanPromptIntroFunnel.Get(self.settings.DefaultCanShowIntroFunnel),
	)
}

func (self *DeviceRemote) SetCanPromptIntroFunnel(canPromptIntroFunnel bool) {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"CanPromptIntroFunnel",
		func() bool {
			self.state.CanPromptIntroFunnel.Set(canPromptIntroFunnel)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetCanPromptIntroFunnel", canPromptIntroFunnel, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.CanPromptIntroFunnel.Unset()
				self.lastKnownState.CanPromptIntroFunnel.Set(canPromptIntroFunnel)
				if !self.takeDroppedReportWithLock("CanPromptIntroFunnel") {
					// the device reports it
					return nil
				}
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			return self.canPromptIntroFunnelChangedWithLock(self.canPromptIntroFunnelWithLock(), false)
		},
	)
}

func (self *DeviceRemote) GetCanRefer() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.CanRefer.IsSet {
		return self.state.CanRefer.Value
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetCanRefer",
		func(value bool) func() {
			if !deviceRemoteLearnWithLock(&self.lastKnownState.CanRefer, value) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.canReferChangeListeners,
				self.canReferWithLock,
				CanReferChangeListener.CanReferChanged,
			)
		},
	)
	return self.canReferWithLock()
}

// What GetCanRefer answers. Must be called with stateLock.
func (self *DeviceRemote) canReferWithLock() bool {
	return self.state.CanRefer.Get(
		self.lastKnownState.CanRefer.Get(self.settings.DefaultCanRefer),
	)
}

func (self *DeviceRemote) SetCanRefer(canRefer bool) {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"CanRefer",
		func() bool {
			self.state.CanRefer.Set(canRefer)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetCanRefer", canRefer, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.CanRefer.Unset()
				self.lastKnownState.CanRefer.Set(canRefer)
				if !self.takeDroppedReportWithLock("CanRefer") {
					// the device reports it
					return nil
				}
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			return self.canReferChangedWithLock(self.canReferWithLock(), false)
		},
	)
}

func (self *DeviceRemote) GetAllowForeground() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.AllowForeground.IsSet {
		return self.state.AllowForeground.Value
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetAllowForeground",
		func(value bool) func() {
			if !deviceRemoteLearnWithLock(&self.lastKnownState.AllowForeground, value) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.allowForegroundChangeListeners,
				self.allowForegroundWithLock,
				AllowForegroundChangeListener.AllowForegroundChanged,
			)
		},
	)
	return self.allowForegroundWithLock()
}

// What GetAllowForeground answers. Must be called with stateLock.
func (self *DeviceRemote) allowForegroundWithLock() bool {
	return self.state.AllowForeground.Get(
		self.lastKnownState.AllowForeground.Get(self.settings.DefaultAllowForeground),
	)
}

func (self *DeviceRemote) SetAllowForeground(allowForeground bool) {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"AllowForeground",
		func() bool {
			self.state.AllowForeground.Set(allowForeground)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetAllowForeground", allowForeground, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.AllowForeground.Unset()
				self.lastKnownState.AllowForeground.Set(allowForeground)
				if !self.takeDroppedReportWithLock("AllowForeground") {
					// the device reports it
					return nil
				}
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			return self.allowForegroundChangedWithLock(self.allowForegroundWithLock(), false)
		},
	)
}

// SetRouteLocal, SetBlockerEnabled, SetProvideControlMode, SetProvideMode,
// SetProvidePaused, SetOffline and SetVpnInterfaceWhileOffline tell the write
// to the listeners themselves, without waiting for the device's report: once
// the device applied it, or at once while the rpc is down and the write is
// pending until the next sync. A pending write is kept as last known, so the
// getters answer with it while a sync that took it is in flight
// (device_remote_setting_state.go).
func (self *DeviceRemote) SetRouteLocal(routeLocal bool) {
	if self.hostedIncompatibleGuarded("SetRouteLocal") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"RouteLocal",
		func() bool {
			self.state.RouteLocal.Set(routeLocal)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetRouteLocal", routeLocal, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.RouteLocal.Unset()
			}
			self.lastKnownState.RouteLocal.Set(routeLocal)
			if self.settingsTold.routeLocal.tellWithLock(routeLocal) {
				return self.deliverRouteLocal
			}
			return nil
		},
	)
}

func (self *DeviceRemote) GetRouteLocal() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.RouteLocal.IsSet {
		return self.state.RouteLocal.Value
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetRouteLocal", self.routeLocalAnsweredWithLock)
	return self.lastKnownState.RouteLocal.Get(self.settings.DefaultRouteLocal)
}

func (self *DeviceRemote) SetBlockerEnabled(blockerEnabled bool) {
	// the app's record, saved at the call as the setter saved it before the
	// remote that follows this one reads it (device_remote_saved_settings.go)
	var save func()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"BlockerEnabled",
		func() bool {
			self.state.BlockerEnabled.Set(blockerEnabled)
			save = self.learnBlockerEnabledWithLock(blockerEnabled, deviceRemoteSettingSet)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetBlockerEnabled", blockerEnabled, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.BlockerEnabled.Unset()
			}
			self.lastKnownState.BlockerEnabled.Set(blockerEnabled)
			if self.settingsTold.blockerEnabled.tellWithLock(blockerEnabled) {
				return self.deliverBlockerEnabled
			}
			return nil
		},
	)
	if save != nil {
		save()
	}
}

func (self *DeviceRemote) GetBlockerEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.BlockerEnabled.IsSet {
		return self.state.BlockerEnabled.Value
	}
	// an answer kept as last known is also saved for the next remote, as a
	// report is (device_remote_saved_settings.go)
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetBlockerEnabled", self.blockerEnabledAnsweredWithLock)
	return self.lastKnownState.BlockerEnabled.Get(self.settings.DefaultBlockerEnabled)
}

type listenerRpcCall func(*rpcClient, string, any, func()) error

func addListenerWithRpcCall[T any](
	deviceRemote *DeviceRemote,
	listener T,
	listeners map[connect.Id]T,
	addServiceFunc string,
	removeServiceFunc string,
	rpcCall listenerRpcCall,
) Sub {
	deviceRemote.stateLock.Lock()
	listenerId := connect.NewId()
	listeners[listenerId] = listener
	service := deviceRemote.service
	if service == nil {
		// A browser remote keeps its live service private so JavaScript cannot
		// synchronously wait on its own websocket event loop. Resync publishes
		// the listener through the normal state snapshot instead.
		deviceRemote.resyncWithLock()
	}
	deviceRemote.stateLock.Unlock()

	if service != nil {
		rpcCall(service, addServiceFunc, listenerId, func() {
			deviceRemote.closeServiceInstance(service)
		})
	}

	return newSub(func() {
		deviceRemote.stateLock.Lock()
		delete(listeners, listenerId)
		service := deviceRemote.service
		if service == nil {
			deviceRemote.resyncWithLock()
		}
		deviceRemote.stateLock.Unlock()
		if service != nil {
			rpcCall(service, removeServiceFunc, listenerId, func() {
				deviceRemote.closeServiceInstance(service)
			})
		}
	})
}

func addListener[T any](
	deviceRemote *DeviceRemote,
	listener T,
	listeners map[connect.Id]T,
	addServiceFunc string,
	removeServiceFunc string,
) Sub {
	return addListenerWithRpcCall(
		deviceRemote,
		listener,
		listeners,
		addServiceFunc,
		removeServiceFunc,
		rpcCallVoid,
	)
}

// addCompatibleListener is for a listener added to an otherwise compatible
// RPC version. A newly updated app can still be attached to the old extension
// process during a rolling install; an unknown listener method must degrade to
// getter-only state until that process restarts, not tear down a healthy RPC
// session. Listener IDs are also carried by Sync, so a current peer retains
// the ordinary reconnect and level-replay behavior.
func addCompatibleListener[T any](
	deviceRemote *DeviceRemote,
	listener T,
	listeners map[connect.Id]T,
	addServiceFunc string,
	removeServiceFunc string,
) Sub {
	return addListenerWithRpcCall(
		deviceRemote,
		listener,
		listeners,
		addServiceFunc,
		removeServiceFunc,
		rpcCallVoidAllowMissingMethod,
	)
}

func (self *DeviceRemote) AddProvideChangeListener(listener ProvideChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.provideChangeListeners,
		"DeviceLocalRpc.AddProvideChangeListener",
		"DeviceLocalRpc.RemoveProvideChangeListener",
	)
}

func (self *DeviceRemote) AddCanShowRatingDialogChangeListener(listener CanShowRatingDialogChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.canShowRatingDialogChangeListeners,
		"DeviceLocalRpc.AddCanShowRatingDialogChangeListener",
		"DeviceLocalRpc.RemoveCanShowRatingDialogChangeListener",
	)
}

func (self *DeviceRemote) AddCanPromptIntroFunnelChangeListener(listener CanPromptIntroFunnelChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.canPromptIntroFunnelChangeListeners,
		"DeviceLocalRpc.AddCanPromptIntroFunnelChangeListener",
		"DeviceLocalRpc.RemoveCanPromptIntroFunnelChangeListener",
	)
}

func (self *DeviceRemote) AddAllowForegroundChangeListener(listener AllowForegroundChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.allowForegroundChangeListeners,
		"DeviceLocalRpc.AddAllowForegroundChangeListener",
		"DeviceLocalRpc.RemoveAllowForegroundChangeListener",
	)
}

func (self *DeviceRemote) AddCanReferChangeListener(listener CanReferChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.canReferChangeListeners,
		"DeviceLocalRpc.AddCanReferChangeListener",
		"DeviceLocalRpc.RemoveCanReferChangeListener",
	)
}

func (self *DeviceRemote) AddProvideModeChangeListener(listener ProvideModeChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.provideMode)
	return addListener(
		self,
		listener,
		self.provideModeChangeListeners,
		"DeviceLocalRpc.AddProvideModeChangeListener",
		"DeviceLocalRpc.RemoveProvideModeChangeListener",
	)
}

func (self *DeviceRemote) AddProvideControlModeChangeListener(listener ProvideControlModeChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.provideControlMode)
	return addListener(
		self,
		listener,
		self.provideControlModeChangeListeners,
		"DeviceLocalRpc.AddProvideControlModeChangeListener",
		"DeviceLocalRpc.RemoveProvideControlModeChangeListener",
	)
}

func (self *DeviceRemote) AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.performanceProfileChangeListeners,
		"DeviceLocalRpc.AddPerformanceProfileChangeListener",
		"DeviceLocalRpc.RemovePerformanceProfileChangeListener",
	)
}

func (self *DeviceRemote) AddProviderIdentityChangeListener(listener ProviderIdentityChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.providerIdentityChangeListeners,
		"DeviceLocalRpc.AddProviderIdentityChangeListener",
		"DeviceLocalRpc.RemoveProviderIdentityChangeListener",
	)
}

// ensureConnectedProviderLocationsMonitor lazily creates and subscribes the
// internal window monitor. The subscription both registers the window (making
// its events readable over rpc) and drives the local change listeners from
// the bridged monitor events.
func (self *DeviceRemote) ensureConnectedProviderLocationsMonitor() windowMonitor {
	self.providerLocationsMonitorLock.Lock()
	defer self.providerLocationsMonitorLock.Unlock()

	if self.providerLocationsMonitor == nil {
		monitor := self.windowMonitor()
		// AddMonitorEventCallback takes stateLock internally; the lock order
		// providerLocationsMonitorLock -> stateLock is fixed
		unsub := monitor.AddMonitorEventCallback(func(
			windowExpandEvent *connect.WindowExpandEvent,
			providerEvents map[connect.Id]*connect.ProviderEvent,
			reset bool,
		) {
			// expand-only events (nil providerEvents) cannot change the
			// connected provider set. The listeners are told once the read
			// the event starts has derived the new set
			if reset || 0 < len(providerEvents) {
				func() {
					self.stateLock.Lock()
					defer self.stateLock.Unlock()
					self.refreshConnectedProviderLocationsWithLock()
				}()
			}
		})
		self.providerLocationsMonitor = monitor
		self.providerLocationsMonitorUnsub = unsub
	}
	return self.providerLocationsMonitor
}

// GetConnectedProviderLocations returns the currently connected
// (routing-eligible) window providers with their locations, sorted
// oldest-connected first. While the rpc is down, the last readable list is
// retained (freeze rather than drain); `GetRemoteConnected` is the
// availability signal. Empty (never nil) when never observed
func (self *DeviceRemote) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.refreshConnectedProviderLocationsWithLock()
	if self.removedProviders == nil {
		connectedProviderLocations := NewConnectedProviderLocationList()
		connectedProviderLocations.addAll(self.lastConnectedProviderLocations...)
		return connectedProviderLocations
	}
	// a provider the user removed stays out until the window reports it gone
	return self.removedProviders.visible(self.lastConnectedProviderLocations, time.Now())
}

// Registers the provider locations monitor and reads its events, in the
// background (device_remote_getter_read.go): both are rpcs to the device
// process. A readable derivation that differs from the last is kept and the
// listeners are told; an unreadable one keeps the last (freeze rather than
// drain). Must be called with stateLock.
func (self *DeviceRemote) refreshConnectedProviderLocationsWithLock() {
	deviceRemoteBackgroundWithLock(self, "connectedProviderLocations", func() bool {
		monitor := self.ensureConnectedProviderLocationsMonitor()

		var providerEvents map[connect.Id]*connect.ProviderEvent
		available := true
		if m, ok := monitor.(windowMonitorWithAvailability); ok {
			_, providerEvents, available = m.EventsWithAvailability()
		} else {
			_, providerEvents = monitor.Events()
		}
		if !available {
			return false
		}
		if self.removedProviders != nil {
			// release the removed providers the window reports gone
			self.removedProviders.observe(providerEvents, time.Now())
		}
		connectedProviderLocations := deriveConnectedProviderLocations(providerEvents).getAll()
		changed := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			changed := !reflect.DeepEqual(self.lastConnectedProviderLocations, connectedProviderLocations)
			self.lastConnectedProviderLocations = connectedProviderLocations
			return changed
		}()
		if changed {
			self.connectedProviderLocationsChanged()
		}
		return changed
	})
}

func (self *DeviceRemote) AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub {
	self.ensureConnectedProviderLocationsMonitor()
	callbackId := self.connectedProviderLocationChangeListeners.Add(listener)
	return newSub(func() {
		self.connectedProviderLocationChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceRemote) connectedProviderLocationsChanged() {
	for _, listener := range self.connectedProviderLocationChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ConnectedProviderLocationsChanged()
		})
	}
}

func (self *DeviceRemote) AddProvidePausedChangeListener(listener ProvidePausedChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.providePaused)
	return addListener(
		self,
		listener,
		self.providePausedChangeListeners,
		"DeviceLocalRpc.AddProvidePausedChangeListener",
		"DeviceLocalRpc.RemoveProvidePausedChangeListener",
	)
}

func (self *DeviceRemote) AddProvideNetworkModeChangeListener(listener ProvideNetworkModeChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.provideNetworkModeChangeListeners,
		"DeviceLocalRpc.AddProvideNetworkModeChangeListener",
		"DeviceLocalRpc.RemoveProvideNetworkModeChangeListener",
	)
}

func (self *DeviceRemote) AddOfflineChangeListener(listener OfflineChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.offline)
	return addListener(
		self,
		listener,
		self.offlineChangeListeners,
		"DeviceLocalRpc.AddOfflineChangeListener",
		"DeviceLocalRpc.RemoveOfflineChangeListener",
	)
}

func (self *DeviceRemote) AddVpnInterfaceWhileOfflineChangeListener(listener VpnInterfaceWhileOfflineChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.vpnInterfaceWhileOffline)
	return addListener(
		self,
		listener,
		self.vpnInterfaceWhileOfflineChangeListeners,
		"DeviceLocalRpc.AddVpnInterfaceWhileOfflineChangeListener",
		"DeviceLocalRpc.RemoveVpnInterfaceWhileOfflineChangeListener",
	)
}

func (self *DeviceRemote) AddConnectChangeListener(listener ConnectChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_connect_state.go)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.forgetToldConnectEnabledWithLock()
	}()
	return addListener(
		self,
		listener,
		self.connectChangeListeners,
		"DeviceLocalRpc.AddConnectChangeListener",
		"DeviceLocalRpc.RemoveConnectChangeListener",
	)
}

func (self *DeviceRemote) AddRouteLocalChangeListener(listener RouteLocalChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.routeLocal)
	return addListener(
		self,
		listener,
		self.routeLocalChangeListeners,
		"DeviceLocalRpc.AddRouteLocalChangeListener",
		"DeviceLocalRpc.RemoveRouteLocalChangeListener",
	)
}

func (self *DeviceRemote) AddBlockerEnabledChangeListener(listener BlockerEnabledChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_setting_state.go)
	forgetToldValue(self, &self.settingsTold.blockerEnabled)
	return addListener(
		self,
		listener,
		self.blockerEnabledChangeListeners,
		"DeviceLocalRpc.AddBlockerEnabledChangeListener",
		"DeviceLocalRpc.RemoveBlockerEnabledChangeListener",
	)
}

func (self *DeviceRemote) AddConnectLocationChangeListener(listener ConnectLocationChangeListener) Sub {
	// the listener seeds itself from the getters (device_remote_connect_state.go)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.forgetToldConnectLocationWithLock()
	}()
	return addListener(
		self,
		listener,
		self.connectLocationChangeListeners,
		"DeviceLocalRpc.AddConnectLocationChangeListener",
		"DeviceLocalRpc.RemoveConnectLocationChangeListener",
	)
}

func (self *DeviceRemote) AddDefaultLocationChangeListener(listener DefaultLocationChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.defaultLocationChangeListeners,
		"DeviceLocalRpc.AddDefaultLocationChangeListener",
		"DeviceLocalRpc.RemoveDefaultLocationChangeListener",
	)
}

func (self *DeviceRemote) AddProvideSecretKeysListener(listener ProvideSecretKeysListener) Sub {
	return addListener(
		self,
		listener,
		self.provideSecretKeysListeners,
		"DeviceLocalRpc.AddProvideSecretKeysListener",
		"DeviceLocalRpc.RemoveProvideSecretKeysListener",
	)
}

func (self *DeviceRemote) AddTunnelChangeListener(listener TunnelChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.tunnelChangeListeners,
		"DeviceLocalRpc.AddTunnelChangeListener",
		"DeviceLocalRpc.RemoveTunnelChangeListener",
	)
}

func (self *DeviceRemote) AddContractStatusChangeListener(listener ContractStatusChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.contractStatusChangeListeners,
		"DeviceLocalRpc.AddContractStatusChangeListener",
		"DeviceLocalRpc.RemoveContractStatusChangeListener",
	)
}

func (self *DeviceRemote) AddWindowStatusChangeListener(listener WindowStatusChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.windowStatusChangeListeners,
		"DeviceLocalRpc.AddWindowStatusChangeListener",
		"DeviceLocalRpc.RemoveWindowStatusChangeListener",
	)
}

// The extender status mirrors exactly as the window status does: the local
// device's coalesced callback is forwarded over the reverse rpc and re-emitted
// here (K5). Added as a compatible listener because an app updated ahead of
// the device process it is attached to must degrade to the getter rather than
// tear down a healthy session.
func (self *DeviceRemote) AddExtenderStatusChangeListener(listener ExtenderStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.extenderStatusChangeListeners,
		"DeviceLocalRpc.AddExtenderStatusChangeListener",
		"DeviceLocalRpc.RemoveExtenderStatusChangeListener",
	)
}

// The provider extender status mirrors the same way, and for the same reason:
// a device process that does not have the listener yet must leave the app with
// the getter rather than lose a healthy session over a settings row (N2).
func (self *DeviceRemote) AddExtenderProvideStatusChangeListener(
	listener ExtenderProvideStatusChangeListener,
) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.extenderProvideStatusChangeListeners,
		"DeviceLocalRpc.AddExtenderProvideStatusChangeListener",
		"DeviceLocalRpc.RemoveExtenderProvideStatusChangeListener",
	)
}

// The client limit status mirrors the same way: the local device's callback is
// forwarded over the reverse rpc and re-emitted here. Compatible, so an app
// attached to a device process that does not have the listener yet keeps its
// session and degrades to the getter.
func (self *DeviceRemote) AddClientLimitStatusChangeListener(listener ClientLimitStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.clientLimitStatusChangeListeners,
		"DeviceLocalRpc.AddClientLimitStatusChangeListener",
		"DeviceLocalRpc.RemoveClientLimitStatusChangeListener",
	)
}

// The exit filter status mirrors the same way (device_local_advanced.go), and
// is compatible for the same reason: an app attached to a device process
// without the listener keeps its session and degrades to the getter.
func (self *DeviceRemote) AddExitFilterStatusChangeListener(listener ExitFilterStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.exitFilterStatusChangeListeners,
		"DeviceLocalRpc.AddExitFilterStatusChangeListener",
		"DeviceLocalRpc.RemoveExitFilterStatusChangeListener",
	)
}

// GetExitFilterStatus answers the last exit filter status of the local device,
// whose discovery hears the server (on ios that is the packet tunnel
// extension); its reports and a read in the background refresh it
// (device_remote_getter_read.go). A device process too old to answer reads
// none.
func (self *DeviceRemote) GetExitFilterStatus() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetExitFilterStatus",
		func(status *DeviceRemoteExitFilterStatus) func() {
			if status == nil || status.ExitFilterStatus == self.lastExitFilterStatus {
				return nil
			}
			self.lastExitFilterStatus = status.ExitFilterStatus
			return deviceRemoteTellWithLock(
				self,
				self.exitFilterStatusChangeListeners,
				func() string { return self.lastExitFilterStatus },
				ExitFilterStatusChangeListener.ExitFilterStatusChanged,
			)
		},
		nil,
	)
	return self.lastExitFilterStatus
}

// The pushed exit filter status replaces the cached last value, so a getter
// called right after a disconnect answers what the device last said.
func (self *DeviceRemote) exitFilterStatusChanged(status string) {
	listeners := func() []ExitFilterStatusChangeListener {
		defer self.lockCommand()()
		self.lastExitFilterStatus = status
		return listenerList(self.exitFilterStatusChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.ExitFilterStatusChanged(status)
		})
	}
}

// The Optimize status mirrors the same way (device_local_optimize.go). An app
// attached to a device process without it keeps its session, and reads a
// status that is not Supported. On a hosted device the listener also says that
// somebody is there, which lets a new window's run start by itself.
func (self *DeviceRemote) AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.optimizeStatusChangeListeners,
		"DeviceLocalRpc.AddOptimizeStatusChangeListener",
		"DeviceLocalRpc.RemoveOptimizeStatusChangeListener",
	)
}

// What GetOptimizeStatus answers, never nil. With no device process there is
// nothing to show or ask: an iOS packet tunnel ends with each disconnect, and
// its last status would go on as if it ran. Must be called with stateLock.
func (self *DeviceRemote) optimizeStatusWithLock() *OptimizeStatus {
	switch {
	case self.lastOptimizeStatus == nil:
		return &OptimizeStatus{State: OptimizeStateHidden}
	case !self.remoteConnected:
		return &OptimizeStatus{Supported: self.lastOptimizeStatus.Supported, State: OptimizeStateHidden}
	default:
		status := *self.lastOptimizeStatus
		return &status
	}
}

// Tells the listeners the status after the device process came or went. Of one
// that came it is told in turn with that process's own reports, so that the
// last one told is the newest.
func (self *DeviceRemote) optimizeRemoteChanged(remoteConnected bool) {
	if remoteConnected {
		tell := func() func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.tellOptimizeStatusWithLock()
		}()
		if tell != nil {
			tell()
		}
		return
	}
	deviceRemoteTellListeners(
		self,
		self.optimizeStatusChangeListeners,
		self.optimizeStatusWithLock,
		OptimizeStatusChangeListener.OptimizeStatusChanged,
	)
}

// See deviceRemoteTellWithLock. Must be called with stateLock.
func (self *DeviceRemote) tellOptimizeStatusWithLock() func() {
	return deviceRemoteTellWithLock(
		self,
		self.optimizeStatusChangeListeners,
		self.optimizeStatusWithLock,
		OptimizeStatusChangeListener.OptimizeStatusChanged,
	)
}

// GetOptimizeStatus answers the last Optimize status of the local device,
// which runs it (on ios that is the packet tunnel extension); its reports and
// a read in the background refresh it (device_remote_getter_read.go).
func (self *DeviceRemote) GetOptimizeStatus() *OptimizeStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	record := func(status *OptimizeStatus) func() {
		if status != nil && self.lastOptimizeStatus != nil && *status == *self.lastOptimizeStatus ||
			status == nil && self.lastOptimizeStatus == nil {
			return nil
		}
		self.lastOptimizeStatus = status
		return self.tellOptimizeStatusWithLock()
	}
	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetOptimizeStatus",
		record,
		func() func() {
			// an older device process, as after the app alone was updated
			return record(nil)
		},
	)
	return self.optimizeStatusWithLock()
}

func (self *DeviceRemote) optimizeStatusChanged(status *OptimizeStatus) {
	func() {
		defer self.lockCommand()()
		self.lastOptimizeStatus = status
	}()
	deviceRemoteTellListeners(
		self,
		self.optimizeStatusChangeListeners,
		self.optimizeStatusWithLock,
		OptimizeStatusChangeListener.OptimizeStatusChanged,
	)
}

// The unique exit's rotation state mirrors the same way
// (device_local_unique_exit_rotation.go).
func (self *DeviceRemote) AddUniqueIpRotationStateChangeListener(listener UniqueIpRotationStateChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.uniqueIpRotationStateChangeListeners,
		"DeviceLocalRpc.AddUniqueIpRotationStateChangeListener",
		"DeviceLocalRpc.RemoveUniqueIpRotationStateChangeListener",
	)
}

// GetUniqueIpRotationState answers the last rotation state of the local device;
// its reports and a read in the background refresh it
// (device_remote_getter_read.go). A device process too old to answer reads
// unavailable.
func (self *DeviceRemote) GetUniqueIpRotationState() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetUniqueIpRotationState",
		func(status *DeviceRemoteUniqueIpRotationState) func() {
			if status == nil || status.UniqueIpRotationState == self.lastUniqueIpRotationState {
				return nil
			}
			self.lastUniqueIpRotationState = status.UniqueIpRotationState
			return deviceRemoteTellWithLock(
				self,
				self.uniqueIpRotationStateChangeListeners,
				func() string { return self.lastUniqueIpRotationState },
				UniqueIpRotationStateChangeListener.UniqueIpRotationStateChanged,
			)
		},
		nil,
	)
	return self.lastUniqueIpRotationState
}

// The pushed rotation state replaces the cached last value, so a getter
// called right after a disconnect answers what the device last said.
func (self *DeviceRemote) uniqueIpRotationStateChanged(status string) {
	listeners := func() []UniqueIpRotationStateChangeListener {
		defer self.lockCommand()()
		self.lastUniqueIpRotationState = status
		return listenerList(self.uniqueIpRotationStateChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.UniqueIpRotationStateChanged(status)
		})
	}
}

// The transport quality mirrors the same way, and is compatible for the same
// reason: an app attached to a device process without the listener keeps its
// session and degrades to the getter.
func (self *DeviceRemote) AddTransportDelayChangeListener(listener TransportDelayChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.transportDelayChangeListeners,
		"DeviceLocalRpc.AddTransportDelayChangeListener",
		"DeviceLocalRpc.RemoveTransportDelayChangeListener",
	)
}

func (self *DeviceRemote) AddJwtRefreshListener(listener JwtRefreshListener) Sub {
	callbackId := self.jwtRefreshListeners.Add(listener)
	return newSub(func() {
		self.jwtRefreshListeners.Remove(callbackId)
	})
}

func (self *DeviceRemote) AddAuthLogoutListener(listener AuthLogoutListener) Sub {
	callbackId := self.authLogoutListeners.Add(listener)
	return newSub(func() {
		self.authLogoutListeners.Remove(callbackId)
	})
}

// Why the server ended this remote's sign-in when its AuthLogout fired:
// an AuthLogoutCause or "" (Device.GetAuthLogoutCause).
func (self *DeviceRemote) GetAuthLogoutCause() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.authLogoutCause
}

func (self *DeviceRemote) LoadProvideSecretKeys(provideSecretKeyList *ProvideSecretKeyList) {
	if self.hostedIncompatibleGuarded("LoadProvideSecretKeys") {
		return
	}
	provideSecretKeys := provideSecretKeyList.getAll()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideSecretKeys",
		func() bool {
			self.state.LoadProvideSecretKeys.Set(provideSecretKeys)
			self.state.InitProvideSecretKeys.Unset()
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.LoadProvideSecretKeys", provideSecretKeys, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.LoadProvideSecretKeys.Unset()
				self.state.InitProvideSecretKeys.Unset()
				self.lastKnownState.LoadProvideSecretKeys.Set(provideSecretKeys)
				self.lastKnownState.InitProvideSecretKeys.Unset()
				return nil
			}
			// the rpc is not connected, so nothing else will announce the loaded
			// keys — fire the local listeners with them (the ui's
			// has-network-provide-key signal depends on this). When the rpc IS
			// connected, DeviceLocal fires and the reverse push delivers instead.
			return self.provideSecretKeysChangedWithLock(provideSecretKeys)
		},
	)
}

func (self *DeviceRemote) InitProvideSecretKeys() {
	if self.hostedIncompatibleGuarded("InitProvideSecretKeys") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideSecretKeys",
		func() bool {
			self.state.InitProvideSecretKeys.Set(true)
			self.state.LoadProvideSecretKeys.Unset()
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.InitProvideSecretKeys", rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.InitProvideSecretKeys.Unset()
				self.state.LoadProvideSecretKeys.Unset()
				self.lastKnownState.InitProvideSecretKeys.Set(true)
				self.lastKnownState.LoadProvideSecretKeys.Unset()
			}
			return nil
		},
	)
}

/**
 * Provide Control Mode
 */
func (self *DeviceRemote) GetProvideControlMode() ProvideControlMode {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.ProvideControlMode.IsSet {
		return self.state.ProvideControlMode.Value
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetProvideControlMode", self.provideControlModeAnsweredWithLock)
	return self.lastKnownState.ProvideControlMode.Get(self.settings.DefaultProvideControlMode)
}

// While the rpc is live the device applies the mode's provide mapping and
// reports the provide mode; while the write is pending the listeners are told
// the provide mode and provide enabled state the getters derive from it.
func (self *DeviceRemote) SetProvideControlMode(mode ProvideControlMode) {
	if self.hostedIncompatibleGuarded("SetProvideControlMode") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideControlMode",
		func() bool {
			self.state.ProvideControlMode.Set(mode)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetProvideControlMode", mode, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.ProvideControlMode.Unset()
			}
			self.lastKnownState.ProvideControlMode.Set(mode)
			var controlModeDeliver func()
			if self.settingsTold.provideControlMode.tellWithLock(mode) {
				controlModeDeliver = self.deliverProvideControlMode
			}
			var provideModeDeliver func()
			if self.tellPendingProvideModeWithLock() {
				provideModeDeliver = self.deliverProvideMode
			}
			var provideEnabledDeliver func()
			if err != nil && self.tellPendingProvideEnabledWithLock() {
				provideEnabledDeliver = self.deliverProvideEnabled
			}
			return deviceRemoteAfter(controlModeDeliver, provideModeDeliver, provideEnabledDeliver)
		},
	)
}

func (self *DeviceRemote) GetProvideEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write the state follows is the device's state once delivered;
	// the device's own answer predates it
	if self.provideQueuedWithLock() {
		return self.derivedProvideEnabledWithLock()
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetProvideEnabled", self.provideEnabledAnsweredWithLock)
	if self.service != nil && self.lastKnownState.ProvideEnabled.IsSet {
		// the device's own answer, from its sync, its reports and the reads
		return self.lastKnownState.ProvideEnabled.Value
	}
	return self.derivedProvideEnabledWithLock()
}

// The provide enabled state the getters answer without the device. Must be
// called with stateLock.
func (self *DeviceRemote) derivedProvideEnabledWithLock() bool {
	if self.lastProviderState != nil && !self.provideQueuedWithLock() {
		// a browser-state remote holds what the device pushed, which a
		// derivation from its last control mode would only guess at
		return self.lastProviderState.ProvideEnabled
	}
	provideControlMode := self.state.ProvideControlMode.Get(
		self.lastKnownState.ProvideControlMode.Get(self.settings.DefaultProvideControlMode),
	)
	switch provideControlMode {
	case ProvideControlModeNever:
		return false
	case ProvideControlModeAlways:
		return true
	case ProvideControlModeNetwork:
		// the private provider is always on (peers only)
		return true
	case ProvideControlModeAuto:
		// auto always provides: public while connected, network
		// (peer-reachable) while idle — the provider exists either way
		return true
	case ProvideControlModeManual:
		// manual: a queued explicit provide mode is the truth — the
		// provider exists for any mode but none (per-case; bit set)
		if self.state.ProvideMode.IsSet {
			switch self.state.ProvideMode.Value {
			case ProvideModeNetwork, ProvideModeFriendsAndFamily, ProvideModePublic:
				return true
			default:
				return false
			}
		}
		return self.lastKnownState.ProvideEnabled.Get(false)
	default:
		return false
	}
}

func (self *DeviceRemote) GetConnectEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if connectEnabled, known := deviceRemoteStateConnectEnabled(&self.state); known {
		return connectEnabled
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetConnectEnabled", self.connectEnabledAnsweredWithLock)
	return self.lastKnownState.ConnectEnabled.Get(false)
}

// While the write is pending, or another write the provide mode follows is,
// the listeners are told the mode the getters derive from the pending writes;
// while it is pending, also the provide enabled state.
func (self *DeviceRemote) SetProvideMode(provideMode ProvideMode) {
	if self.hostedIncompatibleGuarded("SetProvideMode") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideMode",
		func() bool {
			self.state.ProvideMode.Set(provideMode)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetProvideMode", provideMode, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.ProvideMode.Unset()
				if self.heldReports.provideMode.IsSet && self.heldReports.provideMode.Value != provideMode {
					// the write replaced the held mode
					self.heldReports.provideMode.Unset()
				}
			}
			self.lastKnownState.ProvideMode.Set(provideMode)
			provideModeDue := false
			if self.provideQueuedWithLock() {
				provideModeDue = self.tellPendingProvideModeWithLock()
			} else {
				// the device applied the mode as written
				provideModeDue = self.settingsTold.provideMode.tellWithLock(provideMode)
			}
			var provideModeDeliver func()
			if provideModeDue {
				provideModeDeliver = self.deliverProvideMode
			}
			var provideEnabledDeliver func()
			if err != nil && self.tellPendingProvideEnabledWithLock() {
				provideEnabledDeliver = self.deliverProvideEnabled
			}
			return deviceRemoteAfter(provideModeDeliver, provideEnabledDeliver)
		},
	)
}

func (self *DeviceRemote) GetProvideMode() ProvideMode {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write the mode follows is the device's state once delivered;
	// the device's own answer predates it
	if self.provideQueuedWithLock() {
		return self.derivedProvideModeWithLock()
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetProvideMode", self.provideModeAnsweredWithLock)
	if self.service != nil && self.lastKnownState.ProvideMode.IsSet {
		// the device's own answer, from its sync, its reports and the reads
		return self.lastKnownState.ProvideMode.Value
	}
	return self.derivedProvideModeWithLock()
}

// The provide mode the getters answer without the device. Must be called with
// stateLock.
func (self *DeviceRemote) derivedProvideModeWithLock() ProvideMode {
	if self.lastProviderState != nil && !self.provideQueuedWithLock() {
		// a browser-state remote holds the mode the device pushed. The
		// derivation below would read a control mode and a connect state
		// that no push refreshes
		return self.lastProviderState.ProvideMode
	}
	// derive the EFFECTIVE mode from the queued/last-known control mode,
	// mirroring DeviceLocal's control-mode mapping (and GetProvideEnabled
	// below): the raw queued provide mode can be stale relative to a
	// queued control mode (e.g. a persisted mode applied at init), which
	// left the ui reading the wrong mode until the rpc connected.
	// ProvideMode is a bit set: compare per-case, never with ranges.
	provideControlMode := self.state.ProvideControlMode.Get(
		self.lastKnownState.ProvideControlMode.Get(self.settings.DefaultProvideControlMode),
	)
	switch provideControlMode {
	case ProvideControlModeNever:
		return ProvideModeNone
	case ProvideControlModeAlways:
		return ProvideModePublic
	case ProvideControlModeNetwork:
		// the private provider is always on (peers only)
		return ProvideModeNetwork
	case ProvideControlModeAuto:
		// public while connected; network (peer-reachable) while idle.
		// Connected is what GetConnectEnabled answers: the device connects a
		// destination by its spec list, which a custom destination gives
		// without a display location
		connected, known := deviceRemoteStateConnectEnabled(&self.state)
		if !known {
			connected = self.lastKnownState.ConnectEnabled.Get(false)
		}
		if connected {
			return ProvideModePublic
		}
		return ProvideModeNetwork
	default:
		// manual: the explicitly set mode is the truth
		return self.state.ProvideMode.Get(
			self.lastKnownState.ProvideMode.Get(ProvideModeNone),
		)
	}
}

func (self *DeviceRemote) SetProvidePaused(providePaused bool) {
	if self.hostedIncompatibleGuarded("SetProvidePaused") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvidePaused",
		func() bool {
			self.state.ProvidePaused.Set(providePaused)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetProvidePaused", providePaused, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.ProvidePaused.Unset()
			}
			self.lastKnownState.ProvidePaused.Set(providePaused)
			if self.settingsTold.providePaused.tellWithLock(providePaused) {
				return self.deliverProvidePaused
			}
			return nil
		},
	)
}

func (self *DeviceRemote) GetProvidePaused() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.ProvidePaused.IsSet {
		return self.state.ProvidePaused.Value
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetProvidePaused", self.providePausedAnsweredWithLock)
	return self.lastKnownState.ProvidePaused.Get(false)
}

func (self *DeviceRemote) SetProvideNetworkMode(provideNetworkMode ProvideNetworkMode) {
	if self.hostedIncompatibleGuarded("SetProvideNetworkMode") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideNetworkMode",
		func() bool {
			self.state.ProvideNetworkMode.Set(provideNetworkMode)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetProvideNetworkMode", provideNetworkMode, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.ProvideNetworkMode.Unset()
				self.lastKnownState.ProvideNetworkMode.Set(provideNetworkMode)
				if !self.takeDroppedReportWithLock("ProvideNetworkMode") {
					// the device reports it
					return nil
				}
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			return self.provideNetworkModeChangedWithLock(self.provideNetworkModeWithLock(), false)
		},
	)
}

func (self *DeviceRemote) GetProvideNetworkMode() ProvideNetworkMode {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.ProvideNetworkMode.IsSet {
		return self.state.ProvideNetworkMode.Value
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetProvideNetworkMode",
		func(provideNetworkMode ProvideNetworkMode) func() {
			if !deviceRemoteLearnWithLock(&self.lastKnownState.ProvideNetworkMode, provideNetworkMode) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.provideNetworkModeChangeListeners,
				self.provideNetworkModeWithLock,
				ProvideNetworkModeChangeListener.ProvideNetworkModeChanged,
			)
		},
	)
	return self.provideNetworkModeWithLock()
}

// What GetProvideNetworkMode answers. Must be called with stateLock.
func (self *DeviceRemote) provideNetworkModeWithLock() ProvideNetworkMode {
	return self.state.ProvideNetworkMode.Get(
		self.lastKnownState.ProvideNetworkMode.Get(ProvideNetworkModeWiFi),
	)
}

func (self *DeviceRemote) SetOffline(offline bool) {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"Offline",
		func() bool {
			self.state.Offline.Set(offline)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetOffline", offline, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.Offline.Unset()
			}
			self.lastKnownState.Offline.Set(offline)
			// the device tells only its offline listeners of an offline change
			if self.settingsTold.offline.tellWithLock(self.offlineWithLock()) {
				return self.deliverOffline
			}
			return nil
		},
	)
}

func (self *DeviceRemote) GetOffline() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.Offline.IsSet {
		return self.state.Offline.Value
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetOffline", self.offlineAnsweredWithLock)
	return self.lastKnownState.Offline.Get(self.settings.DefaultOffline)
}

func (self *DeviceRemote) SetVpnInterfaceWhileOffline(vpnInterfaceWhileOffline bool) {
	if self.hostedIncompatibleGuarded("SetVpnInterfaceWhileOffline") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"VpnInterfaceWhileOffline",
		func() bool {
			self.state.VpnInterfaceWhileOffline.Set(vpnInterfaceWhileOffline)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetVpnInterfaceWhileOffline", vpnInterfaceWhileOffline, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.VpnInterfaceWhileOffline.Unset()
			}
			self.lastKnownState.VpnInterfaceWhileOffline.Set(vpnInterfaceWhileOffline)
			// as the device does: its own listeners, then the offline listeners
			var vpnInterfaceWhileOfflineDeliver func()
			if self.settingsTold.vpnInterfaceWhileOffline.tellWithLock(vpnInterfaceWhileOffline) {
				vpnInterfaceWhileOfflineDeliver = self.deliverVpnInterfaceWhileOffline
			}
			var offlineDeliver func()
			if self.settingsTold.offline.tellWithLock(self.offlineWithLock()) {
				offlineDeliver = self.deliverOffline
			}
			return deviceRemoteAfter(vpnInterfaceWhileOfflineDeliver, offlineDeliver)
		},
	)
}

func (self *DeviceRemote) GetVpnInterfaceWhileOffline() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.VpnInterfaceWhileOffline.IsSet {
		return self.state.VpnInterfaceWhileOffline.Value
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetVpnInterfaceWhileOffline", self.vpnInterfaceWhileOfflineAnsweredWithLock)
	return self.lastKnownState.VpnInterfaceWhileOffline.Get(self.settings.DefaultVpnInterfaceWhileOffline)
}

// RemoveDestination, SetDestination and SetConnectLocation tell the write to
// the listeners themselves, without waiting for the device's report: once the
// device applied it, or at once while the rpc is down and the write is pending
// until the next sync (device_remote_connect_state.go). A pending write also
// tells the provide mode the getters derive from it, which under the auto
// control mode follows the connect state, and the provide enabled state, from
// which the desktop apps refresh their provide mode
// (device_remote_setting_state.go).
func (self *DeviceRemote) RemoveDestination() {
	var write DeviceRemoteState
	write.RemoveDestination.Set(true)
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"Destination",
		func() bool {
			if self.state.RemoveDestination.IsSet ||
				(!self.state.Destination.IsSet &&
					!self.state.Location.IsSet &&
					self.lastKnownState.RemoveDestination.IsSet) {
				return false
			}
			self.state.RemoveDestination.Set(true)
			self.state.Destination.Unset()
			self.state.Location.Unset()
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.RemoveDestination", rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.RemoveDestination.Unset()
				self.state.Destination.Unset()
				self.state.Location.Unset()
				self.lastKnownState.RemoveDestination.Set(true)
				self.lastKnownState.Destination.Unset()
				self.lastKnownState.Location.Unset()
			} else {
				self.recordPendingConnectWriteWithLock(&write)
			}
			return self.tellConnectWriteSettledWithLock(&write, false, err == nil)
		},
	)
}

func (self *DeviceRemote) SetDestination(location *ConnectLocation, specs *ProviderSpecList) {
	var providerSpecs []*ProviderSpec
	if specs != nil {
		providerSpecs = cloneProviderSpecs(specs.getAll())
	}
	destination := &DeviceRemoteDestination{
		Location: newDeviceRemoteConnectLocation(location),
		Specs:    providerSpecs,
	}
	var write DeviceRemoteState
	write.Destination.Set(destination)
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"Destination",
		func() bool {
			if self.state.Destination.IsSet &&
				deviceRemoteDestinationsEqual(self.state.Destination.Value, destination) {
				return false
			}
			if !self.state.Destination.IsSet &&
				!self.state.Location.IsSet &&
				!self.state.RemoveDestination.IsSet &&
				self.lastKnownState.Destination.IsSet &&
				deviceRemoteDestinationsEqual(self.lastKnownState.Destination.Value, destination) {
				return false
			}
			self.state.Destination.Set(destination)
			self.state.RemoveDestination.Unset()
			self.state.Location.Unset()
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetDestination", destination, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.Destination.Unset()
				self.state.RemoveDestination.Unset()
				self.state.Location.Unset()
				self.lastKnownState.Destination.Set(destination)
				self.lastKnownState.RemoveDestination.Unset()
				self.lastKnownState.Location.Unset()
			} else {
				self.recordPendingConnectWriteWithLock(&write)
			}
			return self.tellConnectWriteSettledWithLock(&write, false, err == nil)
		},
	)
}

func deviceRemoteDestinationsEqual(a *DeviceRemoteDestination, b *DeviceRemoteDestination) bool {
	if a == nil || b == nil {
		return a == b
	}
	var aLocation *ConnectLocation
	if a.Location != nil {
		aLocation = a.Location.toConnectLocation()
	}
	var bLocation *ConnectLocation
	if b.Location != nil {
		bLocation = b.Location.toConnectLocation()
	}
	return connectLocationValuesEqual(aLocation, bLocation) &&
		sdkProviderSpecsFingerprint(a.Specs) == sdkProviderSpecsFingerprint(b.Specs)
}

// Reconnect is `SetConnectLocation` for an explicit user action: it rebuilds
// the connection even when `location` is already the installed destination.
// See the `Device` interface.
//
// It suppresses nothing — suppressing is the whole thing being asked for here —
// and falls back to the same pending state as `SetConnectLocation` when the rpc
// is down: with no reachable device there is no live connection to rebuild, so
// installing the location on the next sync is the right landing.
func (self *DeviceRemote) Reconnect(location *ConnectLocation) {
	self.setConnectLocation(location, true)
}

func (self *DeviceRemote) SetConnectLocation(location *ConnectLocation) {
	self.setConnectLocation(location, false)
}

func (self *DeviceRemote) setConnectLocation(location *ConnectLocation, rebuild bool) {
	deviceRemoteLocation := newDeviceRemoteConnectLocation(location)
	rpcMethod := "DeviceLocalRpc.SetConnectLocation"
	if rebuild {
		rpcMethod = "DeviceLocalRpc.Reconnect"
	}
	var write DeviceRemoteState
	write.Location.Set(deviceRemoteLocation)
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"Destination",
		func() bool {
			// Only a pending SetConnectLocation carries enough provenance to
			// suppress here. A last-known Location may have come from a custom
			// SetDestination whose spec list differs despite the same display
			// location; DeviceLocal performs the authoritative installed-
			// destination fingerprint check.
			if !rebuild &&
				self.state.Location.IsSet &&
				self.state.Location.Value != nil &&
				connectLocationValuesEqual(self.state.Location.Value.toConnectLocation(), location) {
				return false
			}
			self.state.Location.Set(deviceRemoteLocation)
			self.state.RemoveDestination.Unset()
			self.state.Destination.Unset()
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, rpcMethod, deviceRemoteLocation, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.Location.Unset()
				self.state.RemoveDestination.Unset()
				self.state.Destination.Unset()
				self.lastKnownState.Location.Set(deviceRemoteLocation)
				self.lastKnownState.RemoveDestination.Unset()
				self.lastKnownState.Destination.Unset()
			} else {
				self.recordPendingConnectWriteWithLock(&write)
			}
			return self.tellConnectWriteSettledWithLock(&write, rebuild, err == nil)
		},
	)
}

func (self *DeviceRemote) GetConnectLocation() *ConnectLocation {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's location once delivered; the device's
	// own answer predates it
	if location, known := deviceRemoteStateConnectLocation(&self.state); known {
		return location
	}
	deviceRemoteNoArgGetterReadWithLock(self, "DeviceLocalRpc.GetConnectLocation", self.connectLocationAnsweredWithLock)
	if location, known := deviceRemoteStateConnectLocation(&self.lastKnownState); known {
		return location
	}
	return nil
}

func deviceRemoteStateConnectLocation(state *DeviceRemoteState) (*ConnectLocation, bool) {
	if state.RemoveDestination.IsSet {
		return nil, true
	}
	if state.Location.IsSet {
		if state.Location.Value == nil {
			return nil, true
		}
		return state.Location.Value.toConnectLocation(), true
	}
	if state.Destination.IsSet {
		if state.Destination.Value == nil || state.Destination.Value.Location == nil {
			return nil, true
		}
		return state.Destination.Value.Location.toConnectLocation(), true
	}
	return nil, false
}

func (self *DeviceRemote) GetDefaultLocation() *ConnectLocation {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if self.state.DefaultLocation.IsSet {
		if self.state.DefaultLocation.Value == nil {
			return nil
		}
		return self.state.DefaultLocation.Value.toConnectLocation()
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetDefaultLocation",
		func(defaultLocation *DeviceRemoteConnectLocation) func() {
			if !deviceRemoteLearnDeepWithLock(&self.lastKnownState.DefaultLocation, defaultLocation) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.defaultLocationChangeListeners,
				self.defaultLocationWithLock,
				func(listener DefaultLocationChangeListener, location *ConnectLocation) {
					listener.DefaultLocationChanged(cloneConnectLocation(location))
				},
			)
		},
	)
	return self.defaultLocationWithLock()
}

// What GetDefaultLocation answers. Must be called with stateLock.
func (self *DeviceRemote) defaultLocationWithLock() *ConnectLocation {
	defaultLocation := self.state.DefaultLocation.Get(
		self.lastKnownState.DefaultLocation.Get(nil),
	)
	if defaultLocation == nil {
		return nil
	}
	return defaultLocation.toConnectLocation()
}

func (self *DeviceRemote) SetDefaultLocation(connectLocation *ConnectLocation) {
	deviceRemoteLocation := newDeviceRemoteDefaultLocation(connectLocation)
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"DefaultLocation",
		func() bool {
			if self.state.DefaultLocation.IsSet {
				if self.state.DefaultLocation.Value != nil {
					current := self.state.DefaultLocation.Value.toConnectLocation()
					if connectLocationValuesEqual(current, connectLocation) {
						return false
					}
				}
			} else if self.lastKnownState.DefaultLocation.IsSet &&
				self.lastKnownState.DefaultLocation.Value != nil {
				current := self.lastKnownState.DefaultLocation.Value.toConnectLocation()
				if connectLocationValuesEqual(current, connectLocation) {
					return false
				}
			}
			self.state.DefaultLocation.Set(deviceRemoteLocation)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetDefaultLocation", deviceRemoteLocation, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.DefaultLocation.Unset()
				self.lastKnownState.DefaultLocation.Set(deviceRemoteLocation)
				if !self.takeDroppedReportWithLock("DefaultLocation") {
					// the device reports it
					return nil
				}
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			return self.defaultLocationChangedWithLock(self.defaultLocationWithLock(), false)
		},
	)
}

func (self *DeviceRemote) Shuffle() {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"Shuffle",
		func() bool {
			self.state.Shuffle.Set(true)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.Shuffle", rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				self.state.Shuffle.Unset()
				self.lastKnownState.Shuffle.Set(true)
			}
			return nil
		},
	)
}

// RemoveConnectedProvider is an action on the hosted device (unlike the
// read-only provider-locations surface, which derives from the bridged window
// monitor), so it is a plain rpc call, made in the background after the
// writes before it (device_remote_write_queue.go). It is dropped when the rpc
// is down — the exclusion only lives as long as the connection anyway.
func (self *DeviceRemote) RemoveConnectedProvider(clientId *Id) {
	if clientId == nil {
		return
	}
	if self.removedProviders != nil {
		// out of the list at once, and until the device's window reports it
		// gone, so a read before the device acts does not bring the row back
		// (support inbox 10222)
		self.removedProviders.hold(clientId.toConnectId(), time.Now())
		listed := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return slices.ContainsFunc(self.lastConnectedProviderLocations, func(location *ConnectedProviderLocation) bool {
				return location != nil && location.ClientId != nil && location.ClientId.toConnectId() == clientId.toConnectId()
			})
		}()
		if listed {
			self.connectedProviderLocationsChanged()
		}
	}

	if !self.settings.BrowserStateOnly {
		// delivered in the background, after the writes made before it, and
		// dropped when the rpc is down (device_remote_write_queue.go)
		deviceRemoteWrite(
			self,
			"",
			nil,
			func(rpcService *rpcClient, rpcCleanup func()) error {
				return rpcCallVoid(rpcService, "DeviceLocalRpc.RemoveConnectedProvider", clientId.toConnectId(), rpcCleanup)
			},
			nil,
		)
		return
	}

	self.browserAction(func(rpcService *rpcClient, rpcCleanup func()) {
		rpcCallVoid(rpcService, "DeviceLocalRpc.RemoveConnectedProvider", clientId.toConnectId(), rpcCleanup)
	})
}

// Asks the device process for an action from a browser remote
// (BrowserStateOnly), whose service is for these alone. Nothing while the rpc
// is down.
// Browser websocket calls must be asynchronous so the JavaScript event loop can
// deliver their response. Snapshotting the generation also keeps external I/O
// outside the state lock and prevents a failed old call from closing a newer
// service.
func (self *DeviceRemote) browserAction(call func(rpcService *rpcClient, rpcCleanup func())) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	service := self.browserService
	if self.closed || service == nil {
		return
	}
	self.backgroundWorkers.Add(1)
	go func() {
		defer self.backgroundWorkers.Done()
		call(service, func() { self.closeServiceInstance(service) })
	}()
}

func (self *DeviceRemote) Cancel() {
	self.cancel()
}

func (self *DeviceRemote) Close() {
	self.closeOnce.Do(func() {
		if self.authPublication != nil {
			self.authPublication.Close()
			if self.networkSpace.asyncLocalState != nil && !self.settings.DisableHostedIncompatible {
				self.networkSpace.asyncLocalState.localState.closeDeviceAuthOwner(self.authPublication)
			}
		}
		// Close child controllers while the RPC service is still available so
		// their listener removals reach the hosted device. In particular,
		// ConnectViewController.Close now detaches its current window monitor.
		self.viewControllerManager.Close()
		func() {
			self.providerLocationsMonitorLock.Lock()
			defer self.providerLocationsMonitorLock.Unlock()
			if self.providerLocationsMonitorUnsub != nil {
				self.providerLocationsMonitorUnsub()
				self.providerLocationsMonitorUnsub = nil
				self.providerLocationsMonitor = nil
			}
		}()
		self.stateLock.Lock()
		self.closed = true
		self.stateLock.Unlock()
		// the space's policy no longer follows this remote
		self.networkSpace.removeDevicePostQuantumEncryption(self)
		self.cancel()
		if self.securityPolicyMonitor != nil {
			self.securityPolicyMonitor.Close()
		}
		if self.ingressDnsUnsub != nil {
			self.ingressDnsUnsub()
			self.ingressDnsUnsub = nil
		}

		if self.apiJwtRefreshSub != nil {
			self.apiJwtRefreshSub.Close()
			self.apiJwtRefreshSub = nil
		}
		if self.apiAuthLogoutSub != nil {
			self.apiAuthLogoutSub.Close()
			self.apiAuthLogoutSub = nil
		}

		api := self.networkSpace.GetApi()
		api.closeDeviceOwner(self.authPublication)
	})
}

// CloseAndWait joins the remote reconnect loop, reverse-RPC callbacks,
// diagnostic monitor, and admitted browser fire-and-forget calls.
//
//gomobile:noexport
func (self *DeviceRemote) CloseAndWait(ctx context.Context) error {
	self.Close()
	self.lifecycleJoinOnce.Do(func() {
		go func() {
			if self.authPublication != nil {
				<-self.authPublication.Done()
			}
			<-self.runDone
			self.backgroundWorkers.Wait()
			if self.securityPolicyMonitor != nil {
				_ = self.securityPolicyMonitor.CloseAndWait(context.Background())
			}
			close(self.lifecycleDone)
		}()
	})
	select {
	case <-self.lifecycleDone:
		return nil
	case <-ctx.Done():
		select {
		case <-self.lifecycleDone:
			return nil
		default:
			return ctx.Err()
		}
	}
}

// WaitForClose gives mobile owners a bounded join after Close. A timeout is a
// failed lifecycle boundary: callers must not treat it as proof that delayed
// persistence or callbacks have stopped.
func (self *DeviceRemote) WaitForClose(timeoutMilliseconds int64) bool {
	if timeoutMilliseconds <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(
		context.Background(),
		time.Duration(timeoutMilliseconds)*time.Millisecond,
	)
	defer cancel()
	return self.CloseAndWait(ctx) == nil
}

func (self *DeviceRemote) GetDone() bool {
	select {
	case <-self.ctx.Done():
		return true
	default:
		return false
	}
}

func (self *DeviceRemote) windowMonitor() windowMonitor {
	// Registration is deferred until the first callback is attached. A grid
	// can be canceled between requesting a monitor and subscribing to it; eagerly
	// retaining here would leave an empty historical window in every reconnect
	// sync request.
	return newDeviceRemoteWindowMonitor(self)
}

func (self *DeviceRemote) windowMonitorAddMonitorEventCallback(windowMonitor *deviceRemoteWindowMonitor, monitorEventCallback connect.MonitorEventFunction) func() {
	defer self.lockCommand()()

	if existing, ok := self.windowMonitors[windowMonitor.windowId]; ok && existing != windowMonitor {
		// IDs are unique, but do not allow an obsolete object to replace a live
		// monitor if a malformed caller reuses one.
		return func() {}
	}
	self.windowMonitors[windowMonitor.windowId] = windowMonitor

	listenerId := connect.NewId()
	windowMonitor.listeners[listenerId] = monitorEventCallback

	if self.service != nil {
		func() {
			windowListenerId := &DeviceRemoteWindowListenerId{
				WindowId:   windowMonitor.windowId,
				ListenerId: listenerId,
			}
			// without stateLock: a getter answers while the device process adds
			// the listener. commandLock stays held, which every change of the
			// windows holds, so the trim below reads the windows as they were
			windowIds, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (map[connect.Id]bool, error) {
				return rpcCall[map[connect.Id]bool](rpcService, "DeviceLocalRpc.AddWindowMonitorEventListener", windowListenerId, rpcCleanup)
			})
			if err != nil {
				return
			}

			// trim the windows
			for windowId, windowMonitor := range self.windowMonitors {
				if !windowIds[windowId] {
					delete(self.windowMonitors, windowId)
					clear(windowMonitor.listeners)
				}
			}
		}()
	} else {
		self.resyncWithLock()
	}

	return func() {
		defer self.lockCommand()()

		delete(windowMonitor.listeners, listenerId)
		if len(windowMonitor.listeners) == 0 {
			delete(self.windowMonitors, windowMonitor.windowId)
		}

		if self.service != nil {
			func() {
				windowListenerId := &DeviceRemoteWindowListenerId{
					WindowId:   windowMonitor.windowId,
					ListenerId: listenerId,
				}
				err := deviceRemoteRpcVoid(self, func(rpcService *rpcClient, rpcCleanup func()) error {
					return rpcCallVoid(rpcService, "DeviceLocalRpc.RemoveWindowMonitorEventListener", windowListenerId, rpcCleanup)
				})
				if err != nil {
					return
				}
			}()
		} else {
			self.resyncWithLock()
		}
	}
}

// the bool reports whether the monitor state was actually readable: false when
// the window is stale, the rpc service is down, the call fails, or the device
// has no local monitor. Consumers reconciling against the events (ConnectGrid)
// freeze on unavailable rather than treating the empty result as truth.
func (self *DeviceRemote) windowMonitorEvents(windowMonitor *deviceRemoteWindowMonitor) (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if _, ok := self.windowMonitors[windowMonitor.windowId]; !ok {
		// window no longer active
		return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}, false
	}

	if self.service == nil {
		return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}, false
	}

	event, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (*DeviceRemoteWindowMonitorEvent, error) {
		return rpcCallNoArg[*DeviceRemoteWindowMonitorEvent](rpcService, "DeviceLocalRpc.WindowMonitorEvents", rpcCleanup)
	})
	if err != nil {
		return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}, false
	}
	if event == nil {
		return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}, false
	}

	/*
		// trim the windows
		for windowId, windowMonitor := range self.windowMonitors {
			if !event.WindowIds[windowId] {
				delete(self.windowMonitors, windowId)
				clear(windowMonitor.listeners)
			}
		}

		if _, ok := self.windowMonitors[windowMonitor.windowId]; !ok {
			// window no longer active
			return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}, false
		}
	*/

	return event.WindowExpandEvent, event.ProviderEvents, true
}

// this object is locked under the DeviceRemote.stateLock
type deviceRemoteWindowMonitor struct {
	deviceRemote *DeviceRemote

	windowId  connect.Id
	listeners map[connect.Id]connect.MonitorEventFunction
}

func newDeviceRemoteWindowMonitor(deviceRemote *DeviceRemote) *deviceRemoteWindowMonitor {
	windowId := connect.NewId()

	return &deviceRemoteWindowMonitor{
		deviceRemote: deviceRemote,
		windowId:     windowId,
		listeners:    map[connect.Id]connect.MonitorEventFunction{},
	}
}

// windowMonitor

func (self *deviceRemoteWindowMonitor) AddMonitorEventCallback(monitorEventCallback connect.MonitorEventFunction) func() {
	return self.deviceRemote.windowMonitorAddMonitorEventCallback(self, monitorEventCallback)
}

func (self *deviceRemoteWindowMonitor) Events() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent) {
	windowExpandEvent, providerEvents, _ := self.deviceRemote.windowMonitorEvents(self)
	return windowExpandEvent, providerEvents
}

// windowMonitorWithAvailability
func (self *deviceRemoteWindowMonitor) EventsWithAvailability() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent, bool) {
	return self.deviceRemote.windowMonitorEvents(self)
}

func (self *DeviceRemote) egressSecurityPolicyStats(reset bool) connect.SecurityPolicyStats {
	defer self.lockCommand()()

	stats, success := func() (connect.SecurityPolicyStats, bool) {
		if self.service == nil {
			return connect.SecurityPolicyStats{}, false
		}

		stats, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (connect.SecurityPolicyStats, error) {
			return rpcCall[connect.SecurityPolicyStats](rpcService, "DeviceLocalRpc.EgressSecurityPolicyStats", reset, rpcCleanup)
		})
		if err != nil {
			return connect.SecurityPolicyStats{}, false
		}
		self.lastKnownState.EgressSecurityPolicyStats.Set(stats)
		return stats, true
	}()

	var out connect.SecurityPolicyStats
	if success {
		out = stats
		self.state.ResetEgressSecurityPolicyStats.Unset()
	} else if self.state.ResetEgressSecurityPolicyStats.IsSet {
		out = connect.SecurityPolicyStats{}
	} else {
		out = self.lastKnownState.EgressSecurityPolicyStats.Get(
			connect.SecurityPolicyStats{},
		)
	}

	if reset {
		if success {
			self.state.ResetEgressSecurityPolicyStats.Unset()
			self.state.EgressSecurityPolicyStats.Unset()
			self.lastKnownState.ResetEgressSecurityPolicyStats.Set(true)
			self.lastKnownState.EgressSecurityPolicyStats.Unset()
		} else {
			self.state.ResetEgressSecurityPolicyStats.Set(true)
			self.state.EgressSecurityPolicyStats.Unset()
		}
	}

	return out
}

/*
func (self *DeviceRemote) resetEgressSecurityPolicyStats() {
	defer self.lockCommand()()

	success := func()(bool) {
		if self.service == nil {
			return false
		}

		err := deviceRemoteRpcVoid(self, func(rpcService *rpcClient, rpcCleanup func()) error {
	return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.ResetEgressSecurityPolicyStats", rpcCleanup)
})
		if err != nil {
			return false
		}
		return true
	}()
	state := &self.state
	if success {
		state = &self.lastKnownState
	}
	state.ResetEgressSecurityPolicyStats.Set(true)
	state.EgressSecurityPolicyStats.Unset()
}
*/

func (self *DeviceRemote) ingressSecurityPolicyStats(reset bool) connect.SecurityPolicyStats {
	defer self.lockCommand()()

	stats, success := func() (connect.SecurityPolicyStats, bool) {
		if self.service == nil {
			return connect.SecurityPolicyStats{}, false
		}

		stats, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (connect.SecurityPolicyStats, error) {
			return rpcCall[connect.SecurityPolicyStats](rpcService, "DeviceLocalRpc.IngressSecurityPolicyStats", reset, rpcCleanup)
		})
		if err != nil {
			return connect.SecurityPolicyStats{}, false
		}
		self.lastKnownState.IngressSecurityPolicyStats.Set(stats)
		return stats, true
	}()

	var out connect.SecurityPolicyStats
	if success {
		out = stats
		self.state.ResetIngressSecurityPolicyStats.Unset()
	} else if self.state.ResetIngressSecurityPolicyStats.IsSet {
		out = connect.SecurityPolicyStats{}
	} else {
		out = self.lastKnownState.IngressSecurityPolicyStats.Get(
			connect.SecurityPolicyStats{},
		)
	}

	if reset {
		if success {
			self.state.ResetIngressSecurityPolicyStats.Unset()
			self.state.IngressSecurityPolicyStats.Unset()
			self.lastKnownState.ResetIngressSecurityPolicyStats.Set(true)
			self.lastKnownState.IngressSecurityPolicyStats.Unset()
		} else {
			self.state.ResetIngressSecurityPolicyStats.Set(true)
			self.state.IngressSecurityPolicyStats.Unset()
		}
	}

	return out
}

/*
func (self *DeviceRemote) resetIngressSecurityPolicyStats() {
	defer self.lockCommand()()

	success := func()(bool) {
		if self.service == nil {
			return false
		}

		err := deviceRemoteRpcVoid(self, func(rpcService *rpcClient, rpcCleanup func()) error {
	return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.ResetIngressSecurityPolicyStats", rpcCleanup)
})
		if err != nil {
			return false
		}
		return true
	}()
	state := &self.state
	if success {
		state = &self.lastKnownState
	}
	state.ResetIngressSecurityPolicyStats.Set(true)
	state.IngressSecurityPolicyStats.Unset()
}
*/

type deviceRemoteEgressSecurityPolicy struct {
	deviceRemote *DeviceRemote
}

func newDeviceRemoteEgressSecurityPolicy(deviceRemote *DeviceRemote) *deviceRemoteEgressSecurityPolicy {
	return &deviceRemoteEgressSecurityPolicy{
		deviceRemote: deviceRemote,
	}
}

func (self *deviceRemoteEgressSecurityPolicy) Stats(reset bool) connect.SecurityPolicyStats {
	return self.deviceRemote.egressSecurityPolicyStats(reset)
}

func (self *deviceRemoteEgressSecurityPolicy) Reasons(reset bool) connect.SecurityPolicyReasonStats {
	return self.deviceRemote.securityPolicyReasons("DeviceLocalRpc.EgressSecurityPolicyReasons", reset)
}

// securityPolicyReasons reads a diagnostic reason table from the local device.
// It is best effort: without a connected service the table is empty.
func (self *DeviceRemote) securityPolicyReasons(name string, reset bool) connect.SecurityPolicyReasonStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.service == nil {
		return connect.SecurityPolicyReasonStats{}
	}
	reasons, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (connect.SecurityPolicyReasonStats, error) {
		return rpcCall[connect.SecurityPolicyReasonStats](rpcService, name, reset, rpcCleanup)
	})
	if err != nil {
		return connect.SecurityPolicyReasonStats{}
	}
	return reasons
}

// func (self *deviceRemoteEgressSecurityPolicy) ResetStats() {
// 	self.deviceRemote.resetEgressSecurityPolicyStats()
// }

type deviceRemoteIngressSecurityPolicy struct {
	deviceRemote *DeviceRemote
}

func newDeviceRemoteIngressSecurityPolicy(deviceRemote *DeviceRemote) *deviceRemoteIngressSecurityPolicy {
	return &deviceRemoteIngressSecurityPolicy{
		deviceRemote: deviceRemote,
	}
}

func (self *deviceRemoteIngressSecurityPolicy) Stats(reset bool) connect.SecurityPolicyStats {
	return self.deviceRemote.ingressSecurityPolicyStats(reset)
}

func (self *deviceRemoteIngressSecurityPolicy) Reasons(reset bool) connect.SecurityPolicyReasonStats {
	return self.deviceRemote.securityPolicyReasons("DeviceLocalRpc.IngressSecurityPolicyReasons", reset)
}

// func (self *deviceRemoteIngressSecurityPolicy) ResetStats() {
// 	self.deviceRemote.resetIngressSecurityPolicyStats()
// }

func (self *DeviceRemote) egressSecurityPolicy() securityPolicy {
	return &deviceRemoteEgressSecurityPolicy{
		deviceRemote: self,
	}
}

func (self *DeviceRemote) ingressSecurityPolicy() securityPolicy {
	return &deviceRemoteIngressSecurityPolicy{
		deviceRemote: self,
	}
}

// event dispatch

func listenerList[T any](listenerMap map[connect.Id]T) []T {
	// consistent dispatch order
	n := len(listenerMap)
	orderedKeys := slices.Collect(maps.Keys(listenerMap))
	slices.SortFunc(orderedKeys, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	listeners := make([]T, n, n)
	for i := 0; i < n; i += 1 {
		listeners[i] = listenerMap[orderedKeys[i]]
	}
	return listeners
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc. A report made while a write is pending predates the write: it is
// neither kept as last known nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) canShowRatingDialogChanged(canShowRatingDialog bool, reported bool) {
	self.commandChange(func() func() {
		return self.canShowRatingDialogChangedWithLock(canShowRatingDialog, reported)
	})
}

// canShowRatingDialogChanged's change, which returns the tell of the
// listeners. Must be called with stateLock.
func (self *DeviceRemote) canShowRatingDialogChangedWithLock(canShowRatingDialog bool, reported bool) func() {
	if reported && self.state.CanShowRatingDialog.IsSet {
		self.dropReportWithLock("CanShowRatingDialog")
		return nil
	}
	self.lastKnownState.CanShowRatingDialog.Set(canShowRatingDialog)
	return deviceRemoteTellEachWithLock(
		self.canShowRatingDialogChangeListeners,
		canShowRatingDialog,
		CanShowRatingDialogChangeListener.CanShowRatingDialogChanged,
	)
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc. A report made while a write is pending predates the write: it is
// neither kept as last known nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) canPromptIntroFunnelChanged(canPromptIntroFunnel bool, reported bool) {
	self.commandChange(func() func() {
		return self.canPromptIntroFunnelChangedWithLock(canPromptIntroFunnel, reported)
	})
}

// canPromptIntroFunnelChanged's change, which returns the tell of the
// listeners. Must be called with stateLock.
func (self *DeviceRemote) canPromptIntroFunnelChangedWithLock(canPromptIntroFunnel bool, reported bool) func() {
	if reported && self.state.CanPromptIntroFunnel.IsSet {
		self.dropReportWithLock("CanPromptIntroFunnel")
		return nil
	}
	self.lastKnownState.CanPromptIntroFunnel.Set(canPromptIntroFunnel)
	return deviceRemoteTellEachWithLock(
		self.canPromptIntroFunnelChangeListeners,
		canPromptIntroFunnel,
		CanPromptIntroFunnelChangeListener.CanPromptIntroFunnelChanged,
	)
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc. A report made while a write is pending predates the write: it is
// neither kept as last known nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) allowForegroundChanged(allowForeground bool, reported bool) {
	self.commandChange(func() func() {
		return self.allowForegroundChangedWithLock(allowForeground, reported)
	})
}

// allowForegroundChanged's change, which returns the tell of the listeners.
// Must be called with stateLock.
func (self *DeviceRemote) allowForegroundChangedWithLock(allowForeground bool, reported bool) func() {
	if reported && self.state.AllowForeground.IsSet {
		self.dropReportWithLock("AllowForeground")
		return nil
	}
	self.lastKnownState.AllowForeground.Set(allowForeground)
	return deviceRemoteTellEachWithLock(
		self.allowForegroundChangeListeners,
		allowForeground,
		AllowForegroundChangeListener.AllowForegroundChanged,
	)
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc. A report made while a write is pending predates the write: it is
// neither kept as last known nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) canReferChanged(canRefer bool, reported bool) {
	self.commandChange(func() func() {
		return self.canReferChangedWithLock(canRefer, reported)
	})
}

// canReferChanged's change, which returns the tell of the listeners. Must be
// called with stateLock.
func (self *DeviceRemote) canReferChangedWithLock(canRefer bool, reported bool) func() {
	if reported && self.state.CanRefer.IsSet {
		self.dropReportWithLock("CanRefer")
		return nil
	}
	self.lastKnownState.CanRefer.Set(canRefer)
	return deviceRemoteTellEachWithLock(
		self.canReferChangeListeners,
		canRefer,
		CanReferChangeListener.CanReferChanged,
	)
}

// The device's report of its provider identities (reverse rpc). The device
// reports them whenever they may have changed, and again after each sync: the
// listeners are told only a change.
func (self *DeviceRemote) providerIdentitiesChanged(providerIdentities *ProviderIdentityList) {
	listenerList := func() []ProviderIdentityChangeListener {
		defer self.lockCommand()()
		var reported []*ProviderIdentity
		if providerIdentities != nil {
			reported = providerIdentities.getAll()
		}
		if !self.learnProviderIdentitiesWithLock(reported) {
			return nil
		}
		self.providerIdentitiesUntold = false
		return listenerList(self.providerIdentityChangeListeners)
	}()
	for _, providerIdentityChangeListener := range listenerList {
		connect.HandleError(func() {
			providerIdentityChangeListener.ProviderIdentitiesChanged()
		})
	}
}

// The device's report of its performance profile (reverse rpc). A report made
// while a write is pending predates the write: it is neither kept as last known
// nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) performanceProfileReported(performanceProfile *PerformanceProfile) {
	performanceProfile = clonePerformanceProfile(performanceProfile)
	listenerList := func() []PerformanceProfileChangeListener {
		defer self.lockCommand()()
		if self.state.PerformanceProfile.IsSet {
			self.dropReportWithLock("PerformanceProfile")
			return nil
		}
		self.lastKnownState.PerformanceProfile.Set(performanceProfile)
		return listenerList(self.performanceProfileChangeListeners)
	}()
	self.syncSpacePostQuantumEncryption()
	for _, performanceProfileChangeListener := range listenerList {
		connect.HandleError(func() {
			performanceProfileChangeListener.PerformanceProfileChanged(
				clonePerformanceProfile(performanceProfile),
			)
		})
	}
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc. A report made while a write is pending predates the write: it is
// neither kept as last known nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) provideNetworkModeChanged(provideNetworkMode ProvideNetworkMode, reported bool) {
	self.commandChange(func() func() {
		return self.provideNetworkModeChangedWithLock(provideNetworkMode, reported)
	})
}

// provideNetworkModeChanged's change, which returns the tell of the
// listeners. Must be called with stateLock.
func (self *DeviceRemote) provideNetworkModeChangedWithLock(provideNetworkMode ProvideNetworkMode, reported bool) func() {
	if reported && self.state.ProvideNetworkMode.IsSet {
		self.dropReportWithLock("ProvideNetworkMode")
		return nil
	}
	self.lastKnownState.ProvideNetworkMode.Set(provideNetworkMode)
	return deviceRemoteTellEachWithLock(
		self.provideNetworkModeChangeListeners,
		provideNetworkMode,
		ProvideNetworkModeChangeListener.ProvideNetworkModeChanged,
	)
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc. A report made while a write is pending predates the write: it is
// neither kept as last known nor told, and the write then tells its own value
// (device_remote_held_reports.go).
func (self *DeviceRemote) defaultLocationChanged(location *ConnectLocation, reported bool) {
	self.commandChange(func() func() {
		return self.defaultLocationChangedWithLock(location, reported)
	})
}

// defaultLocationChanged's change, which returns the tell of the listeners.
// Must be called with stateLock.
func (self *DeviceRemote) defaultLocationChangedWithLock(location *ConnectLocation, reported bool) func() {
	if reported && self.state.DefaultLocation.IsSet {
		self.dropReportWithLock("DefaultLocation")
		return nil
	}
	self.lastKnownState.DefaultLocation.Set(newDeviceRemoteDefaultLocation(location))
	return deviceRemoteTellEachWithLock(
		self.defaultLocationChangeListeners,
		location,
		func(listener DefaultLocationChangeListener, location *ConnectLocation) {
			listener.DefaultLocationChanged(cloneConnectLocation(location))
		},
	)
}

func (self *DeviceRemote) provideSecretKeysChanged(provideSecretKeys []*ProvideSecretKey) {
	self.commandChange(func() func() {
		return self.provideSecretKeysChangedWithLock(provideSecretKeys)
	})
}

// provideSecretKeysChanged's tell of the listeners. Must be called with
// stateLock.
func (self *DeviceRemote) provideSecretKeysChangedWithLock(provideSecretKeys []*ProvideSecretKey) func() {
	provideSecretKeyList := NewProvideSecretKeyList()
	provideSecretKeyList.addAll(provideSecretKeys...)
	return deviceRemoteTellEachWithLock(
		self.provideSecretKeysListeners,
		provideSecretKeyList,
		ProvideSecretKeysListener.ProvideSecretKeysChanged,
	)
}

func (self *DeviceRemote) tunnelChanged(tunnelStarted bool) {
	listenerList := func() []TunnelChangeListener {
		defer self.lockCommand()()
		self.lastKnownState.TunnelStarted.Set(tunnelStarted)
		return listenerList(self.tunnelChangeListeners)
	}()
	for _, tunnelChangeListener := range listenerList {
		connect.HandleError(func() {
			tunnelChangeListener.TunnelChanged(tunnelStarted)
		})
	}
}

func (self *DeviceRemote) contractStatusChanged(contractStatus *ContractStatus) {
	listenerList := func() []ContractStatusChangeListener {
		defer self.lockCommand()()
		self.lastKnownState.ContractStatus.Set(contractStatus)
		self.contractStatusRevision++
		return listenerList(self.contractStatusChangeListeners)
	}()
	for _, contractStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			contractStatusChangeListener.ContractStatusChanged(contractStatus)
		})
	}
}

func (self *DeviceRemote) jwtRefreshed(jwt string) {
	for _, listener := range self.jwtRefreshListeners.Get() {
		connect.HandleError(func() {
			listener.JwtRefreshed(jwt)
		})
	}
}

func (self *DeviceRemote) authLogout() {
	for _, listener := range self.authLogoutListeners.Get() {
		connect.HandleError(func() {
			listener.AuthLogout()
		})
	}
}

func (self *DeviceRemote) windowStatusChanged(windowStatus *WindowStatus) {
	listenerList := func() []WindowStatusChangeListener {
		defer self.lockCommand()()
		self.lastKnownState.WindowStatus.Set(windowStatus)
		return listenerList(self.windowStatusChangeListeners)
	}()
	for _, windowStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			windowStatusChangeListener.WindowStatusChanged(windowStatus)
		})
	}
}

// The pushed status also refreshes the cached last value, so a getter called
// right after a disconnect answers what the device last published rather than
// what the last successful read happened to see.
func (self *DeviceRemote) extenderStatusChanged(extenderStatusRpc *ExtenderStatusRpc) {
	status := extenderStatusRpc.toExtenderStatus()
	listenerList := func() []ExtenderStatusChangeListener {
		defer self.lockCommand()()
		if extenderStatusRpc != nil {
			self.lastExtenderStatus = extenderStatusRpc
		}
		return listenerList(self.extenderStatusChangeListeners)
	}()
	for _, extenderStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			extenderStatusChangeListener.ExtenderStatusChanged(status)
		})
	}
}

// As the extender status above: the pushed status refreshes the cached last
// value, so a getter called right after a disconnect answers what the device
// last published (N2).
func (self *DeviceRemote) extenderProvideStatusChanged(status *ExtenderProvideStatus) {
	listenerList := func() []ExtenderProvideStatusChangeListener {
		defer self.lockCommand()()
		if status != nil {
			self.lastExtenderProvideStatus = cloneExtenderProvideStatus(status)
		}
		return listenerList(self.extenderProvideStatusChangeListeners)
	}()
	// a listener is handed the published value rather than the cache, and
	// never nil: the Device surface promises a status a caller can render
	published := cloneExtenderProvideStatus(status)
	if published == nil {
		published = unsupportedExtenderProvideStatus()
	}
	for _, extenderProvideStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			extenderProvideStatusChangeListener.ExtenderProvideStatusChanged(published)
		})
	}
}

// The pushed client limit status refreshes the cached last value as the
// extender status above does, so a getter called right after a disconnect
// still answers when the device retries.
func (self *DeviceRemote) clientLimitStatusChanged(status *ClientLimitStatus) {
	listenerList := func() []ClientLimitStatusChangeListener {
		defer self.lockCommand()()
		if status != nil {
			self.lastClientLimitStatus = cloneClientLimitStatus(status)
		}
		return listenerList(self.clientLimitStatusChangeListeners)
	}()
	// a listener is handed the published value, never nil
	published := cloneClientLimitStatus(status)
	if published == nil {
		published = noneClientLimitStatus()
	}
	for _, clientLimitStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			clientLimitStatusChangeListener.ClientLimitStatusChanged(cloneClientLimitStatus(published))
		})
	}
}

// The pushed transport quality replaces the cached last value and ends any
// read in flight, so a getter called right after the push, or after a
// disconnect, answers the level the device last published.
func (self *DeviceRemote) transportDelayChanged(delay *TransportDelay) {
	// a listener is handed the published value, never nil
	published := cloneTransportDelay(delay)
	if published == nil {
		published = noneTransportDelay()
	}
	listenerList := func() []TransportDelayChangeListener {
		defer self.lockCommand()()
		self.lastTransportDelay = cloneTransportDelay(published)
		self.transportDelayRevision++
		return listenerList(self.transportDelayChangeListeners)
	}()
	for _, transportDelayChangeListener := range listenerList {
		connect.HandleError(func() {
			transportDelayChangeListener.TransportDelayChanged(cloneTransportDelay(published))
		})
	}
}

func (self *DeviceRemote) blockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	listenerList := func() []BlockActionWindowChangeListener {
		defer self.lockCommand()()
		return listenerList(self.blockActionWindowChangeListeners)
	}()
	for _, blockActionWindowChangeListener := range listenerList {
		connect.HandleError(func() {
			blockActionWindowChangeListener.BlockActionWindowChanged(blockActionWindow)
		})
	}
}

func (self *DeviceRemote) blockStatsChanged(blockStats *BlockStats) {
	listenerList := func() []BlockStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.blockStatsChangeListeners)
	}()
	for _, blockStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			blockStatsChangeListener.BlockStatsChanged(blockStats)
		})
	}
}

// `source` says whether the list is the device's or the app's (an edit or a
// whole list queued for the next sync), which decides whether it is saved
// (device_remote_saved_settings.go).
func (self *DeviceRemote) blockActionOverridesChanged(
	overridesRpc []*BlockActionOverrideRpc,
	source deviceRemoteSettingSource,
) {
	self.commandChange(func() func() {
		return self.blockActionOverridesChangedWithLock(overridesRpc, source)
	})
}

// blockActionOverridesChanged's change, which returns the save and the tell
// of the listeners. Must be called with stateLock.
func (self *DeviceRemote) blockActionOverridesChangedWithLock(
	overridesRpc []*BlockActionOverrideRpc,
	source deviceRemoteSettingSource,
) func() {
	if source == deviceRemoteSettingReported && self.state.BlockActionOverrides.IsSet {
		// made before the device had the pending write: neither kept, told
		// nor saved
		self.dropReportWithLock("BlockActionOverrides")
		return nil
	}
	save := self.learnBlockActionOverridesWithLock(overridesRpc, source)
	tell := deviceRemoteTellEachWithLock(
		self.blockActionOverridesChangeListeners,
		toBlockActionOverrideList(overridesRpc),
		BlockActionOverridesChangeListener.BlockActionOverridesChanged,
	)
	return deviceRemoteAfter(save, tell)
}

func (self *DeviceRemote) packetStatsChanged(packetStats *PacketStats) {
	listenerList := func() []PacketStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.packetStatsChangeListeners)
	}()
	for _, packetStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			packetStatsChangeListener.PacketStatsChanged(packetStats)
		})
	}
}

func (self *DeviceRemote) egressContractStatsChanged(contractStats *ContractStats) {
	listenerList := func() []ContractStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.egressContractStatsChangeListeners)
	}()
	for _, contractStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractStatsChangeListener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceRemote) egressContractDetailsChanged(contractDetails *ContractDetails) {
	listenerList := func() []ContractDetailsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.egressContractDetailsChangeListeners)
	}()
	for _, contractDetailsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractDetailsChangeListener.ContractDetailsChanged(contractDetails)
		})
	}
}

func (self *DeviceRemote) ingressContractStatsChanged(contractStats *ContractStats) {
	listenerList := func() []ContractStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.ingressContractStatsChangeListeners)
	}()
	for _, contractStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractStatsChangeListener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceRemote) ingressContractDetailsChanged(contractDetails *ContractDetails) {
	listenerList := func() []ContractDetailsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.ingressContractDetailsChangeListeners)
	}()
	for _, contractDetailsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractDetailsChangeListener.ContractDetailsChanged(contractDetails)
		})
	}
}

func (self *DeviceRemote) providerPacketStatsChanged(packetStats *PacketStats) {
	listenerList := func() []PacketStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.providerPacketStatsChangeListeners)
	}()
	for _, packetStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			packetStatsChangeListener.PacketStatsChanged(packetStats)
		})
	}
}

func (self *DeviceRemote) providerEgressContractStatsChanged(contractStats *ContractStats) {
	listenerList := func() []ContractStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.providerEgressContractStatsChangeListeners)
	}()
	for _, contractStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractStatsChangeListener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceRemote) providerEgressContractDetailsChanged(contractDetails *ContractDetails) {
	listenerList := func() []ContractDetailsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.providerEgressContractDetailsChangeListeners)
	}()
	for _, contractDetailsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractDetailsChangeListener.ContractDetailsChanged(contractDetails)
		})
	}
}

func (self *DeviceRemote) providerIngressContractStatsChanged(contractStats *ContractStats) {
	listenerList := func() []ContractStatsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.providerIngressContractStatsChangeListeners)
	}()
	for _, contractStatsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractStatsChangeListener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceRemote) providerIngressContractDetailsChanged(contractDetails *ContractDetails) {
	listenerList := func() []ContractDetailsChangeListener {
		defer self.lockCommand()()
		return listenerList(self.providerIngressContractDetailsChangeListeners)
	}()
	for _, contractDetailsChangeListener := range listenerList {
		connect.HandleError(func() {
			contractDetailsChangeListener.ContractDetailsChanged(contractDetails)
		})
	}
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc with its status. Settings the device reports while a write is
// pending predate the write: they are neither kept as last known nor told, and
// the write then tells its own value (device_remote_held_reports.go); the status
// still is.
func (self *DeviceRemote) transportSettingsChanged(
	settingsRpc *TransportSettingsRpc,
	statusRpc *TransportStatusRpc,
	reported bool,
) {
	self.commandChange(func() func() {
		return self.transportSettingsChangedWithLock(settingsRpc, statusRpc, reported)
	})
}

// transportSettingsChanged's change, which returns the tell of the listeners.
// Must be called with stateLock.
func (self *DeviceRemote) transportSettingsChangedWithLock(
	settingsRpc *TransportSettingsRpc,
	statusRpc *TransportStatusRpc,
	reported bool,
) func() {
	transportSettings := settingsRpc.toTransportSettings(false)
	settingsRpc = newTransportSettingsRpc(transportSettings, false)
	stale := reported && self.state.TransportSettings.IsSet
	if stale {
		self.dropReportWithLock("TransportSettings")
	} else {
		self.lastKnownState.TransportSettings.Set(settingsRpc)
	}
	var status *TransportStatus
	if statusRpc != nil {
		self.lastKnownState.TransportStatus.Set(statusRpc)
		status = statusRpc.toTransportStatus()
	}
	var settingsListeners []TransportSettingsChangeListener
	if !stale {
		settingsListeners = listenerList(self.transportSettingsChangeListeners)
	}
	statusListeners := listenerList(self.transportStatusChangeListeners)
	return func() {
		for _, listener := range settingsListeners {
			connect.HandleError(func() {
				listener.TransportSettingsChanged(cloneTransportSettings(transportSettings))
			})
		}
		if status != nil {
			for _, listener := range statusListeners {
				connect.HandleError(func() {
					listener.TransportStatusChanged(cloneTransportStatus(status))
				})
			}
		}
	}
}

// Tells the listeners the remote's own write, or the device's report over the
// reverse rpc with its status. Settings the device reports while a write is
// pending predate the write: they are neither kept as last known nor told, and
// the write then tells its own value (device_remote_held_reports.go); the status
// still is.
func (self *DeviceRemote) providerTransportSettingsChanged(
	settingsRpc *TransportSettingsRpc,
	statusRpc *TransportStatusRpc,
	reported bool,
) {
	self.commandChange(func() func() {
		return self.providerTransportSettingsChangedWithLock(settingsRpc, statusRpc, reported)
	})
}

// providerTransportSettingsChanged's change, which returns the tell of the
// listeners. Must be called with stateLock.
func (self *DeviceRemote) providerTransportSettingsChangedWithLock(
	settingsRpc *TransportSettingsRpc,
	statusRpc *TransportStatusRpc,
	reported bool,
) func() {
	transportSettings := settingsRpc.toTransportSettings(true)
	settingsRpc = newTransportSettingsRpc(transportSettings, true)
	stale := reported && self.state.ProviderTransportSettings.IsSet
	if stale {
		self.dropReportWithLock("ProviderTransportSettings")
	} else {
		self.lastKnownState.ProviderTransportSettings.Set(settingsRpc)
	}
	var status *TransportStatus
	if statusRpc != nil {
		self.lastKnownState.ProviderTransportStatus.Set(statusRpc)
		status = statusRpc.toTransportStatus()
	}
	var settingsListeners []ProviderTransportSettingsChangeListener
	if !stale {
		settingsListeners = listenerList(self.providerTransportSettingsChangeListeners)
	}
	statusListeners := listenerList(self.providerTransportStatusChangeListeners)
	return func() {
		for _, listener := range settingsListeners {
			connect.HandleError(func() {
				listener.ProviderTransportSettingsChanged(cloneTransportSettings(transportSettings))
			})
		}
		if status != nil {
			for _, listener := range statusListeners {
				connect.HandleError(func() {
					listener.ProviderTransportStatusChanged(cloneTransportStatus(status))
				})
			}
		}
	}
}

// `source` says whether the settings are the device's or a whole value the app
// set, queued for the next sync, which decides whether they are saved
// (device_remote_saved_settings.go).
func (self *DeviceRemote) dnsResolverSettingsChanged(
	settingsRpc *DnsResolverSettingsRpc,
	source deviceRemoteSettingSource,
) {
	self.commandChange(func() func() {
		return self.dnsResolverSettingsChangedWithLock(settingsRpc, source)
	})
}

// dnsResolverSettingsChanged's change, which returns the save and the tell of
// the listeners. Must be called with stateLock.
func (self *DeviceRemote) dnsResolverSettingsChangedWithLock(
	settingsRpc *DnsResolverSettingsRpc,
	source deviceRemoteSettingSource,
) func() {
	if source == deviceRemoteSettingReported && self.state.DnsResolverSettings.IsSet {
		// made before the device had the pending write: neither kept, told
		// nor saved
		self.dropReportWithLock("DnsResolverSettings")
		return nil
	}
	save := self.learnDnsResolverSettingsWithLock(settingsRpc, source)
	tell := deviceRemoteTellEachWithLock(
		self.dnsResolverSettingsChangeListeners,
		settingsRpc.toDnsResolverSettings(),
		DnsResolverSettingsChangeListener.DnsResolverSettingsChanged,
	)
	return deviceRemoteAfter(save, tell)
}

// The device's report of its network peers (reverse rpc), as of its provider
// identities: the listeners are told only a change.
func (self *DeviceRemote) networkPeersChanged(networkPeers *NetworkPeers) {
	listenerList := func() []NetworkPeersChangeListener {
		defer self.lockCommand()()
		if !self.learnNetworkPeersWithLock(newNetworkPeersRpc(networkPeers).toNetworkPeers()) {
			return nil
		}
		self.networkPeersUntold = false
		return listenerList(self.networkPeersChangeListeners)
	}()
	for _, networkPeersChangeListener := range listenerList {
		connect.HandleError(func() {
			networkPeersChangeListener.NetworkPeersChanged(networkPeers)
		})
	}
}

func (self *DeviceRemote) windowMonitorEvent(
	windowIds map[connect.Id]bool,
	windowExpandEvent *connect.WindowExpandEvent,
	providerEvents map[connect.Id]*connect.ProviderEvent,
	reset bool,
) {
	listenerLists := [][]connect.MonitorEventFunction{}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		for windowId, _ := range windowIds {
			if windowMonitor, ok := self.windowMonitors[windowId]; ok {
				listenerLists = append(listenerLists, listenerList(windowMonitor.listeners))
			}
		}
	}()
	for _, listenerList := range listenerLists {
		for _, monitorEventCallback := range listenerList {
			connect.HandleError(func() {
				monitorEventCallback(windowExpandEvent, providerEvents, reset)
			})
		}
	}
}

// safe to call on multiple goroutines
func (self *DeviceRemote) httpPostRaw(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
	if self.settings.httpMaxBodyBytes() < len(requestBodyBytes) {
		return nil, fmt.Errorf("device rpc http request exceeds %d-byte limit", self.settings.httpMaxBodyBytes())
	}
	releaseHttp, ok := self.acquireHttp(ctx)
	if !ok {
		return nil, fmt.Errorf("Done")
	}
	defer releaseHttp()

	// if server is set, use remote
	// else use local

	requestCtx, requestCancel := context.WithCancel(ctx)
	defer requestCancel()
	go connect.HandleError(func() {
		defer requestCancel()
		select {
		case <-self.ctx.Done():
		case <-requestCtx.Done():
		}
	}, requestCancel)

	service := self.getHttpService()

	if service != nil {
		httpRequestId := connect.NewId()
		// the operation's idempotency key crosses with the request, as its
		// client info does, so the POST the device process sends carries it
		idempotencyKey, _ := connect.IdempotencyKeyFromContext(ctx)
		httpRequest := &DeviceRemoteHttpRequest{
			ClientInfo:       connect.ClientInfoFromContext(ctx),
			IdempotencyKey:   idempotencyKey,
			RequestId:        httpRequestId,
			RequestUrl:       requestUrl,
			RequestBodyBytes: requestBodyBytes,
			ByJwt:            byJwt,
		}
		// a body larger than a piece goes in pieces, which the device process
		// takes once its memory has room for the body
		// (device_rpc_http_request_chunk.go)
		chunkByteCount := self.settings.HttpChunkByteCount
		chunked := 0 < chunkByteCount && chunkByteCount < len(requestBodyBytes)
		if chunked {
			httpRequest.RequestBodyBytes = nil
			httpRequest.ChunkedByteCount = len(requestBodyBytes)
		}

		// one slot, for a response handed over before this caller waits
		httpResponseChannel := make(chan *DeviceRemoteHttpResponse, 1)
		defer self.removeHttpResponseChannel(httpRequestId, httpResponseChannel)
		defer self.removeHttpRequestBody(httpRequestId)

		var err error
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()

			// The run goroutine can tear down and replace the selected service
			// between the capture and here. Never issue the request through a stale
			// native or browser-state client.
			if self.service != service && self.browserService != service {
				err = &deviceRemoteHttpSessionError{message: "rpc service is down"}
				close(httpResponseChannel)
				return
			}
			// registered before the request goes out, so a response the device
			// process sends before the rpc returns finds it. The rpc runs
			// without stateLock (device_remote_rpc_unlocked.go), and the
			// deferred removal unregisters a request that failed
			self.httpResponseChannels[httpRequestId] = httpResponseChannel
			if chunked {
				// as the response, so the device process finds the body
				if self.httpRequestBodies == nil {
					self.httpRequestBodies = map[connect.Id][]byte{}
				}
				self.httpRequestBodies[httpRequestId] = requestBodyBytes
			}
		}()
		if err == nil {
			cleanup := func() {
				self.closeServiceInstance(service)
			}
			if chunked {
				chunkedMethodName := "DeviceLocalRpc.HttpPostRawChunked"
				if self.testingHttpPostRawChunkedMethodName != "" {
					chunkedMethodName = self.testingHttpPostRawChunkedMethodName
				}
				err = rpcCallHttpVoid(service, chunkedMethodName, httpRequest, cleanup)
				if rpcMissingMethodError(err) {
					// a device process that predates pieces takes the body whole
					self.removeHttpRequestBody(httpRequestId)
					httpRequest.ChunkedByteCount = 0
					httpRequest.RequestBodyBytes = requestBodyBytes
					err = rpcCallHttpVoid(service, "DeviceLocalRpc.HttpPostRaw", httpRequest, cleanup)
				}
			} else {
				err = rpcCallHttpVoid(service, "DeviceLocalRpc.HttpPostRaw", httpRequest, cleanup)
			}
			// Encoding is complete once the forward RPC returns; do not retain a
			// request body for the entire remote fetch/response lifetime. A body
			// in pieces is held for the device process until it takes the last
			// piece or the request ends.
			httpRequest.RequestBodyBytes = nil
			requestBodyBytes = nil
		}

		if err != nil {
			return nil, deviceRemoteHttpForwardError(err)
		}
		if self.testingAfterHttpResponseRegistered != nil {
			self.testingAfterHttpResponseRegistered(httpRequestId)
		}

		if beforeWait := self.testingBeforeHttpResponseWait; beforeWait != nil {
			beforeWait(httpRequestId)
		}
		select {
		case httpResponse, ok := <-httpResponseChannel:
			if !ok {
				// the session ended before the answer
				return nil, &deviceRemoteHttpSessionError{message: "Done", forwarded: true}
			}
			return httpResponse.BodyBytes, httpResponse.toError()
		case <-requestCtx.Done():
			// forwarded, so the device process's copy may still run
			return nil, &deviceRemoteHttpDoneError{cause: requestCtx.Err()}
		}
	} else {
		if self.settings.RequireRemoteApi {
			return nil, &deviceRemoteHttpSessionError{message: "device rpc service is unavailable; direct api fallback is disabled"}
		}
		return connect.HttpPostWithStrategyRaw(
			requestCtx,
			self.clientStrategy,
			requestUrl,
			requestBodyBytes,
			byJwt,
		)
	}
}

// Streams cannot cross the rpc as readers. Buffer one bounded request and send
// it as every other SDK API call's POST goes (httpPostRaw): a body larger than
// a piece in pieces the device process takes once it has room for it. In the
// extension mode this inherits RequireRemoteApi and therefore cannot fall back
// to a page-side upload if the device service is unavailable.
func (self *DeviceRemote) httpPostStreamRaw(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
	limit := self.settings.httpMaxBodyBytes()
	bodyBytes, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if limit < len(bodyBytes) {
		return nil, fmt.Errorf("device rpc http request exceeds %d-byte limit", limit)
	}
	return self.httpPostRaw(ctx, requestUrl, bodyBytes, byJwt)
}

// safe to call on multiple goroutines
func (self *DeviceRemote) httpGetRaw(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
	releaseHttp, ok := self.acquireHttp(ctx)
	if !ok {
		return nil, fmt.Errorf("Done")
	}
	defer releaseHttp()

	// if server is set, use remote
	// else use local

	requestCtx, requestCancel := context.WithCancel(ctx)
	defer requestCancel()
	go connect.HandleError(func() {
		defer requestCancel()
		select {
		case <-self.ctx.Done():
		case <-requestCtx.Done():
		}
	}, requestCancel)

	service := self.getHttpService()

	if service != nil {
		httpRequestId := connect.NewId()
		httpRequest := &DeviceRemoteHttpRequest{
			ClientInfo: connect.ClientInfoFromContext(ctx),
			RequestId:  httpRequestId,
			RequestUrl: requestUrl,
			ByJwt:      byJwt,
		}

		// one slot, for a response handed over before this caller waits
		httpResponseChannel := make(chan *DeviceRemoteHttpResponse, 1)
		defer self.removeHttpResponseChannel(httpRequestId, httpResponseChannel)

		var err error
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()

			// The run goroutine can tear down and replace the selected service
			// between the capture and here. Never issue the request through a stale
			// native or browser-state client.
			if self.service != service && self.browserService != service {
				err = &deviceRemoteHttpSessionError{message: "rpc service is down"}
				close(httpResponseChannel)
				return
			}
			// registered before the request goes out (httpPostRaw)
			self.httpResponseChannels[httpRequestId] = httpResponseChannel
		}()
		if err == nil {
			err = rpcCallHttpVoid(service, "DeviceLocalRpc.HttpGetRaw", httpRequest, func() {
				self.closeServiceInstance(service)
			})
		}

		if err != nil {
			return nil, deviceRemoteHttpForwardError(err)
		}
		if self.testingAfterHttpResponseRegistered != nil {
			self.testingAfterHttpResponseRegistered(httpRequestId)
		}

		if beforeWait := self.testingBeforeHttpResponseWait; beforeWait != nil {
			beforeWait(httpRequestId)
		}
		select {
		case httpResponse, ok := <-httpResponseChannel:
			if !ok {
				// the session ended before the answer
				return nil, &deviceRemoteHttpSessionError{message: "Done", forwarded: true}
			}
			return httpResponse.BodyBytes, httpResponse.toError()
		case <-requestCtx.Done():
			// forwarded, so the device process's copy may still run
			return nil, &deviceRemoteHttpDoneError{cause: requestCtx.Err()}
		}
	} else {
		if self.settings.RequireRemoteApi {
			return nil, &deviceRemoteHttpSessionError{message: "device rpc service is unavailable; direct api fallback is disabled"}
		}
		return connect.HttpGetWithStrategyRaw(
			requestCtx,
			self.clientStrategy,
			requestUrl,
			byJwt,
		)
	}
}

func (self *DeviceRemote) acquireHttp(ctx context.Context) (release func(), ok bool) {
	self.httpSemOnce.Do(func() {
		self.httpSem = make(chan struct{}, self.settings.httpMaxConcurrent())
	})
	select {
	case self.httpSem <- struct{}{}:
		return func() { <-self.httpSem }, true
	case <-ctx.Done():
		return func() {}, false
	case <-self.ctx.Done():
		return func() {}, false
	}
}

// Lets go of the body of a request the device process takes in pieces, if it
// still holds it.
func (self *DeviceRemote) removeHttpRequestBody(requestId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.httpRequestBodies, requestId)
}

func (self *DeviceRemote) removeHttpResponseChannel(
	requestId connect.Id,
	responseChannel chan *DeviceRemoteHttpResponse,
) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if current, ok := self.httpResponseChannels[requestId]; ok && current == responseChannel {
		delete(self.httpResponseChannels, requestId)
		delete(self.httpResponseBodies, requestId)
	}
}

// Completes the request the answer is to, once all of the answer has landed.
func (self *DeviceRemote) httpResponse(httpResponse *DeviceRemoteHttpResponse) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		httpResponse = self.takeHttpResponseBodyWithLock(httpResponse)
	}()
	if httpResponse == nil {
		return
	}
	if httpResponse.Error != nil && self.settings.httpMaxBodyBytes() < len(httpResponse.Error.Body) {
		httpResponse = newDeviceRemoteHttpResponseWithLimit(
			httpResponse.RequestId,
			nil,
			fmt.Errorf("device rpc http error response exceeds %d-byte limit", self.settings.httpMaxBodyBytes()),
			self.settings.httpMaxBodyBytes(),
		)
	}
	if self.settings.httpMaxBodyBytes() < len(httpResponse.BodyBytes) {
		httpResponse = newDeviceRemoteHttpResponseWithLimit(
			httpResponse.RequestId,
			nil,
			fmt.Errorf("device rpc http response exceeds %d-byte limit", self.settings.httpMaxBodyBytes()),
			self.settings.httpMaxBodyBytes(),
		)
	}
	httpRequestId := httpResponse.RequestId

	var ok bool
	var httpResponseChannel chan *DeviceRemoteHttpResponse
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		httpResponseChannel, ok = self.httpResponseChannels[httpRequestId]
		if ok {
			delete(self.httpResponseChannels, httpRequestId)
		}
	}()
	if !ok {
		return
	}

	// The request's single slot accepts a reply even before its caller waits.
	select {
	case httpResponseChannel <- httpResponse:
	default:
	}
	close(httpResponseChannel)
	if self.testingAfterHttpResponseDelivered != nil {
		self.testingAfterHttpResponseDelivered(httpRequestId)
	}
}

func (self *DeviceRemote) GetRemoteConnected() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.remoteConnected
}

// GetSyncError returns the message from the last sync the local REJECTED, or
// "" when the last sync succeeded (or none has been rejected). Pair it with
// GetRemoteConnected: not-connected plus an empty sync error is the ordinary
// "local is not running / not reachable yet" case, while not-connected plus a
// non-empty sync error is a rejection that reconnecting will not fix — the
// remote is talking to the wrong device instance, or was built against an
// incompatible device rpc wire version (see DeviceRpcVersion). The two are
// distinguishable by prefix: "device rpc version mismatch: ..." vs "device
// instance mismatch: ...".
func (self *DeviceRemote) GetSyncError() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.syncError
}

func (self *DeviceRemote) AddRemoteChangeListener(listener RemoteChangeListener) Sub {
	listenerId := self.remoteChangeListeners.Add(listener)
	return newSub(func() {
		self.remoteChangeListeners.Remove(listenerId)
	})
}

func (self *DeviceRemote) remoteChanged(remoteConnected bool) {
	for _, listener := range self.remoteChangeListeners.Get() {
		listener.RemoteChanged(remoteConnected)
	}
	// the hotspot proxy runs in the device process, so its status and its
	// devices follow the process coming and going
	// (device_remote_hotspot_proxy.go, device_remote_hotspot_proxy_devices.go)
	self.notifyHotspotProxyStatusChanged()
	self.notifyHotspotProxyDevicesChanged()
	// and so does Optimize
	self.optimizeRemoteChanged(remoteConnected)
}

func (self *DeviceRemote) AddDeviceRecreatedListener(listener DeviceRecreatedListener) Sub {
	listenerId := self.deviceRecreatedListeners.Add(listener)
	return newSub(func() {
		self.deviceRecreatedListeners.Remove(listenerId)
	})
}

func (self *DeviceRemote) deviceRecreated() {
	for _, listener := range self.deviceRecreatedListeners.Get() {
		listener.DeviceRecreated()
	}
}

// See DeviceConfigurationChangedListener. The remote starts syncing when it is
// constructed, so a listener added later can miss the first sync's event; a
// client that cannot add it first applies its configuration once itself when
// it sees the remote connected.
func (self *DeviceRemote) AddDeviceConfigurationChangedListener(listener DeviceConfigurationChangedListener) Sub {
	listenerId := self.deviceConfigurationChangedListeners.Add(listener)
	return newSub(func() {
		self.deviceConfigurationChangedListeners.Remove(listenerId)
	})
}

// Called by the run loop after a sync is published, outside the state lock,
// so a listener may call the setters.
func (self *DeviceRemote) deviceConfigurationChanged() {
	for _, listener := range self.deviceConfigurationChangedListeners.Get() {
		listener.DeviceConfigurationChanged()
	}
}

// privacy block

func (self *DeviceRemote) GetBlockStats() *BlockStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.blockStatsWithLock(true)
}

// What GetBlockStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) blockStatsWithLock(read bool) *BlockStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteBlockStats](
			self,
			"DeviceLocalRpc.GetBlockStats",
			func() any {
				return self.blockStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.blockStatsChangeListeners,
					func() *BlockStats {
						return self.blockStatsWithLock(false)
					},
					BlockStatsChangeListener.BlockStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteBlockStats](self, "DeviceLocalRpc.GetBlockStats")
	if !ok || stats == nil {
		return nil
	}
	return stats.BlockStats
}

func (self *DeviceRemote) GetBlockActions() *BlockActionWindow {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.blockActionsWithLock(true)
}

// What GetBlockActions answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) blockActionsWithLock(read bool) *BlockActionWindow {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteBlockActionWindow](
			self,
			"DeviceLocalRpc.GetBlockActions",
			func() any {
				return self.blockActionsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.blockActionWindowChangeListeners,
					func() *BlockActionWindow {
						return self.blockActionsWithLock(false)
					},
					BlockActionWindowChangeListener.BlockActionWindowChanged,
				)
			},
		)
	}
	window, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteBlockActionWindow](self, "DeviceLocalRpc.GetBlockActions")
	if !ok || window == nil {
		return nil
	}
	return window.BlockActionWindow.toBlockActionWindow()
}

func (self *DeviceRemote) AddBlockActionOverride(override *BlockActionOverride) {
	// mirror the `DeviceLocal` guard
	if override == nil || override.OverrideId == nil {
		return
	}
	overrideRpc := newBlockActionOverrideRpc(override)
	// the full list with the override, from the list the getter answers at
	// the call
	var overridesRpc []*BlockActionOverrideRpc
	// the app's record, saved at the call as the setter saved it before the
	// remote that follows this one reads it (device_remote_saved_settings.go)
	var save func()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"BlockActionOverrides",
		func() bool {
			// maintain the full overrides list locally, replacing an existing
			// override with the same id (see `DeviceLocal.AddBlockActionOverride`)
			overridesRpc = removeBlockActionOverrideRpc(
				self.state.BlockActionOverrides.Get(
					self.lastKnownState.BlockActionOverrides.Get(nil),
				),
				overrideRpc.OverrideId,
			)
			overridesRpc = append(overridesRpc, overrideRpc)
			self.state.BlockActionOverrides.Set(overridesRpc)
			save = self.learnBlockActionOverridesWithLock(overridesRpc, deviceRemoteSettingEdited)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.AddBlockActionOverride", overrideRpc, rpcCleanup)
		},
		func(err error) func() {
			return self.blockActionOverridesWrittenWithLock(overridesRpc, err)
		},
	)
	if save != nil {
		save()
	}
}

func (self *DeviceRemote) RemoveBlockActionOverride(overrideId *Id) {
	// mirror the `DeviceLocal` guard
	if overrideId == nil {
		return
	}
	// the full list without the override, from the list the getter answers at
	// the call
	var overridesRpc []*BlockActionOverrideRpc
	// the app's record, saved at the call as the setter saved it before the
	// remote that follows this one reads it (device_remote_saved_settings.go)
	var save func()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"BlockActionOverrides",
		func() bool {
			// maintain the full overrides list locally
			// (see `DeviceLocal.RemoveBlockActionOverride`)
			overridesRpc = removeBlockActionOverrideRpc(
				self.state.BlockActionOverrides.Get(
					self.lastKnownState.BlockActionOverrides.Get(nil),
				),
				overrideId.toConnectId(),
			)
			self.state.BlockActionOverrides.Set(overridesRpc)
			save = self.learnBlockActionOverridesWithLock(overridesRpc, deviceRemoteSettingEdited)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoid(rpcService, "DeviceLocalRpc.RemoveBlockActionOverride", overrideId.toConnectId(), rpcCleanup)
		},
		func(err error) func() {
			return self.blockActionOverridesWrittenWithLock(overridesRpc, err)
		},
	)
	if save != nil {
		save()
	}
}

func (self *DeviceRemote) SetBlockActionOverrides(overrides *BlockActionOverrideList) {
	overridesRpc := newBlockActionOverridesRpc(overrides)
	// the app's record, saved at the call as the setter saved it before the
	// remote that follows this one reads it (device_remote_saved_settings.go)
	var save func()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"BlockActionOverrides",
		func() bool {
			self.state.BlockActionOverrides.Set(overridesRpc)
			save = self.learnBlockActionOverridesWithLock(overridesRpc, deviceRemoteSettingSet)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			deviceOverrides := &DeviceRemoteBlockActionOverrides{
				BlockActionOverrides: overridesRpc,
			}
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetBlockActionOverrides", deviceOverrides, rpcCleanup)
		},
		func(err error) func() {
			return self.blockActionOverridesWrittenWithLock(overridesRpc, err)
		},
	)
	if save != nil {
		save()
	}
}

// The end of a write of the split rules, whose list the write saved at its
// call: delivered, it is no longer pending, and is last known again, also over
// a read the device answered before it had the write; else it stays pending
// for the next sync, so the device reports none of it, and the listeners are
// told the list. Must be called with stateLock.
func (self *DeviceRemote) blockActionOverridesWrittenWithLock(overridesRpc []*BlockActionOverrideRpc, err error) func() {
	if err == nil {
		self.state.BlockActionOverrides.Unset()
		self.lastKnownState.BlockActionOverrides.Set(overridesRpc)
		if !self.takeDroppedReportWithLock("BlockActionOverrides") {
			// the device reports it
			return nil
		}
	}
	return deviceRemoteTellEachWithLock(
		self.blockActionOverridesChangeListeners,
		toBlockActionOverrideList(overridesRpc),
		BlockActionOverridesChangeListener.BlockActionOverridesChanged,
	)
}

func (self *DeviceRemote) GetBlockActionOverrides() *BlockActionOverrideList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's
	// own answer predates it
	if self.state.BlockActionOverrides.IsSet {
		return toBlockActionOverrideList(self.state.BlockActionOverrides.Value)
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetBlockActionOverrides",
		func(deviceOverrides *DeviceRemoteBlockActionOverrides) func() {
			if deviceOverrides == nil {
				return nil
			}
			overridesRpc := deviceOverrides.BlockActionOverrides
			changed := !self.lastKnownState.BlockActionOverrides.IsSet ||
				!reflect.DeepEqual(self.lastKnownState.BlockActionOverrides.Value, overridesRpc)
			// kept as last known and saved for the next remote, as a report is
			// (device_remote_saved_settings.go)
			save := self.learnBlockActionOverridesWithLock(overridesRpc, deviceRemoteSettingReported)
			var tell func()
			if changed {
				tell = deviceRemoteTellWithLock(
					self,
					self.blockActionOverridesChangeListeners,
					self.blockActionOverridesWithLock,
					BlockActionOverridesChangeListener.BlockActionOverridesChanged,
				)
			}
			return deviceRemoteAfter(save, tell)
		},
	)
	return self.blockActionOverridesWithLock()
}

// What GetBlockActionOverrides answers. Must be called with stateLock.
func (self *DeviceRemote) blockActionOverridesWithLock() *BlockActionOverrideList {
	return toBlockActionOverrideList(self.state.BlockActionOverrides.Get(
		self.lastKnownState.BlockActionOverrides.Get(nil),
	))
}

// GetLocalOverrideAppIds derives the app ids from the split rules the remote
// answers, as the device does from its own, so they are the ones of the rules
// a listener was just told. A read of their own answered the ids from before
// the change, and nothing told an app the new ones.
func (self *DeviceRemote) GetLocalOverrideAppIds() *OverrideLocalAppIds {
	return localOverrideAppIds(self.GetBlockActionOverrides().getAll())
}

func (self *DeviceRemote) AddBlockActionWindowChangeListener(listener BlockActionWindowChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.blockActionWindowChangeListeners,
		"DeviceLocalRpc.AddBlockActionWindowChangeListener",
		"DeviceLocalRpc.RemoveBlockActionWindowChangeListener",
	)
}

func (self *DeviceRemote) AddBlockStatsChangeListener(listener BlockStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.blockStatsChangeListeners,
		"DeviceLocalRpc.AddBlockStatsChangeListener",
		"DeviceLocalRpc.RemoveBlockStatsChangeListener",
	)
}

func (self *DeviceRemote) AddBlockActionOverridesChangeListener(listener BlockActionOverridesChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.blockActionOverridesChangeListeners,
		"DeviceLocalRpc.AddBlockActionOverridesChangeListener",
		"DeviceLocalRpc.RemoveBlockActionOverridesChangeListener",
	)
}

// packet stats

func (self *DeviceRemote) GetPacketStats() *PacketStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.packetStatsWithLock(true)
}

// What GetPacketStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) packetStatsWithLock(read bool) *PacketStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemotePacketStats](
			self,
			"DeviceLocalRpc.GetPacketStats",
			func() any {
				return self.packetStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.packetStatsChangeListeners,
					func() *PacketStats {
						return self.packetStatsWithLock(false)
					},
					PacketStatsChangeListener.PacketStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemotePacketStats](self, "DeviceLocalRpc.GetPacketStats")
	if !ok || stats == nil {
		return nil
	}
	return stats.PacketStats.toPacketStats(true)
}

func (self *DeviceRemote) AddPacketStatsChangeListener(listener PacketStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.packetStatsChangeListeners,
		"DeviceLocalRpc.AddPacketStatsChangeListener",
		"DeviceLocalRpc.RemovePacketStatsChangeListener",
	)
}

// contract stats

func (self *DeviceRemote) GetEgressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.egressContractStatsWithLock(true)
}

// What GetEgressContractStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) egressContractStatsWithLock(read bool) *ContractStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractStats](
			self,
			"DeviceLocalRpc.GetEgressContractStats",
			func() any {
				return self.egressContractStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.egressContractStatsChangeListeners,
					func() *ContractStats {
						return self.egressContractStatsWithLock(false)
					},
					ContractStatsChangeListener.ContractStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractStats](self, "DeviceLocalRpc.GetEgressContractStats")
	if !ok || stats == nil {
		return nil
	}
	return stats.ContractStats
}

func (self *DeviceRemote) GetEgressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a listener is told each row of a list that changed, as the device emits
	// its contracts, and reads the rows back from this getter
	deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractDetailsList](
		self,
		"DeviceLocalRpc.GetEgressContractDetails",
		func() any {
			return self.egressContractDetailsWithLock()
		},
		func() func() {
			return deviceRemoteTellWithLock(
				self,
				self.egressContractDetailsChangeListeners,
				self.egressContractDetailsWithLock,
				func(listener ContractDetailsChangeListener, contractDetailsList *ContractDetailsList) {
					if contractDetailsList == nil {
						return
					}
					for i := 0; i < contractDetailsList.Len(); i += 1 {
						listener.ContractDetailsChanged(contractDetailsList.Get(i))
					}
				},
			)
		},
	)
	return self.egressContractDetailsWithLock()
}

// What GetEgressContractDetails answers. Must be called with stateLock.
func (self *DeviceRemote) egressContractDetailsWithLock() *ContractDetailsList {
	details, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractDetailsList](self, "DeviceLocalRpc.GetEgressContractDetails")
	if !ok || details == nil {
		return nil
	}
	return toContractDetailsList(details.ContractDetailsList)
}

func (self *DeviceRemote) GetIngressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.ingressContractStatsWithLock(true)
}

// What GetIngressContractStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) ingressContractStatsWithLock(read bool) *ContractStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractStats](
			self,
			"DeviceLocalRpc.GetIngressContractStats",
			func() any {
				return self.ingressContractStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.ingressContractStatsChangeListeners,
					func() *ContractStats {
						return self.ingressContractStatsWithLock(false)
					},
					ContractStatsChangeListener.ContractStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractStats](self, "DeviceLocalRpc.GetIngressContractStats")
	if !ok || stats == nil {
		return nil
	}
	return stats.ContractStats
}

func (self *DeviceRemote) GetIngressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a listener is told each row of a list that changed, as the device emits
	// its contracts, and reads the rows back from this getter
	deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractDetailsList](
		self,
		"DeviceLocalRpc.GetIngressContractDetails",
		func() any {
			return self.ingressContractDetailsWithLock()
		},
		func() func() {
			return deviceRemoteTellWithLock(
				self,
				self.ingressContractDetailsChangeListeners,
				self.ingressContractDetailsWithLock,
				func(listener ContractDetailsChangeListener, contractDetailsList *ContractDetailsList) {
					if contractDetailsList == nil {
						return
					}
					for i := 0; i < contractDetailsList.Len(); i += 1 {
						listener.ContractDetailsChanged(contractDetailsList.Get(i))
					}
				},
			)
		},
	)
	return self.ingressContractDetailsWithLock()
}

// What GetIngressContractDetails answers. Must be called with stateLock.
func (self *DeviceRemote) ingressContractDetailsWithLock() *ContractDetailsList {
	details, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractDetailsList](self, "DeviceLocalRpc.GetIngressContractDetails")
	if !ok || details == nil {
		return nil
	}
	return toContractDetailsList(details.ContractDetailsList)
}

func (self *DeviceRemote) AddEgressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.egressContractStatsChangeListeners,
		"DeviceLocalRpc.AddEgressContractStatsChangeListener",
		"DeviceLocalRpc.RemoveEgressContractStatsChangeListener",
	)
}

func (self *DeviceRemote) AddEgressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.egressContractDetailsChangeListeners,
		"DeviceLocalRpc.AddEgressContractDetailsChangeListener",
		"DeviceLocalRpc.RemoveEgressContractDetailsChangeListener",
	)
}

func (self *DeviceRemote) AddIngressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.ingressContractStatsChangeListeners,
		"DeviceLocalRpc.AddIngressContractStatsChangeListener",
		"DeviceLocalRpc.RemoveIngressContractStatsChangeListener",
	)
}

func (self *DeviceRemote) AddIngressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.ingressContractDetailsChangeListeners,
		"DeviceLocalRpc.AddIngressContractDetailsChangeListener",
		"DeviceLocalRpc.RemoveIngressContractDetailsChangeListener",
	)
}

// provider packet stats

func (self *DeviceRemote) GetProviderPacketStats() *PacketStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.providerPacketStatsWithLock(true)
}

// What GetProviderPacketStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) providerPacketStatsWithLock(read bool) *PacketStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemotePacketStats](
			self,
			"DeviceLocalRpc.GetProviderPacketStats",
			func() any {
				return self.providerPacketStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.providerPacketStatsChangeListeners,
					func() *PacketStats {
						return self.providerPacketStatsWithLock(false)
					},
					PacketStatsChangeListener.PacketStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemotePacketStats](self, "DeviceLocalRpc.GetProviderPacketStats")
	if !ok || stats == nil {
		// a browser-state remote reads the state the device pushed
		return self.lastProviderState.packetStats()
	}
	return stats.PacketStats.toPacketStats(true)
}

func (self *DeviceRemote) AddProviderPacketStatsChangeListener(listener PacketStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.providerPacketStatsChangeListeners,
		"DeviceLocalRpc.AddProviderPacketStatsChangeListener",
		"DeviceLocalRpc.RemoveProviderPacketStatsChangeListener",
	)
}

// provider contract stats

func (self *DeviceRemote) GetProviderEgressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.providerEgressContractStatsWithLock(true)
}

// What GetProviderEgressContractStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) providerEgressContractStatsWithLock(read bool) *ContractStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractStats](
			self,
			"DeviceLocalRpc.GetProviderEgressContractStats",
			func() any {
				return self.providerEgressContractStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.providerEgressContractStatsChangeListeners,
					func() *ContractStats {
						return self.providerEgressContractStatsWithLock(false)
					},
					ContractStatsChangeListener.ContractStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractStats](self, "DeviceLocalRpc.GetProviderEgressContractStats")
	if !ok || stats == nil {
		// a browser-state remote reads the state the device pushed
		return self.lastProviderState.contractStats(false)
	}
	return stats.ContractStats
}

func (self *DeviceRemote) GetProviderEgressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a listener is told each row of a list that changed, as the device emits
	// its contracts, and reads the rows back from this getter
	deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractDetailsList](
		self,
		"DeviceLocalRpc.GetProviderEgressContractDetails",
		func() any {
			return self.providerEgressContractDetailsWithLock()
		},
		func() func() {
			return deviceRemoteTellWithLock(
				self,
				self.providerEgressContractDetailsChangeListeners,
				self.providerEgressContractDetailsWithLock,
				func(listener ContractDetailsChangeListener, contractDetailsList *ContractDetailsList) {
					if contractDetailsList == nil {
						return
					}
					for i := 0; i < contractDetailsList.Len(); i += 1 {
						listener.ContractDetailsChanged(contractDetailsList.Get(i))
					}
				},
			)
		},
	)
	return self.providerEgressContractDetailsWithLock()
}

// What GetProviderEgressContractDetails answers. Must be called with stateLock.
func (self *DeviceRemote) providerEgressContractDetailsWithLock() *ContractDetailsList {
	details, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractDetailsList](self, "DeviceLocalRpc.GetProviderEgressContractDetails")
	if !ok || details == nil {
		// a browser-state remote reads the state the device pushed
		return self.lastProviderState.contractDetails(false)
	}
	if details.Nil {
		return nil
	}
	return toContractDetailsList(details.ContractDetailsList)
}

func (self *DeviceRemote) GetProviderIngressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.providerIngressContractStatsWithLock(true)
}

// What GetProviderIngressContractStats answers; `read` starts the read that refreshes it. Must
// be called with stateLock.
func (self *DeviceRemote) providerIngressContractStatsWithLock(read bool) *ContractStats {
	if read {
		deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractStats](
			self,
			"DeviceLocalRpc.GetProviderIngressContractStats",
			func() any {
				return self.providerIngressContractStatsWithLock(false)
			},
			func() func() {
				return deviceRemoteTellWithLock(
					self,
					self.providerIngressContractStatsChangeListeners,
					func() *ContractStats {
						return self.providerIngressContractStatsWithLock(false)
					},
					ContractStatsChangeListener.ContractStatsChanged,
				)
			},
		)
	}
	stats, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractStats](self, "DeviceLocalRpc.GetProviderIngressContractStats")
	if !ok || stats == nil {
		// a browser-state remote reads the state the device pushed
		return self.lastProviderState.contractStats(true)
	}
	return stats.ContractStats
}

func (self *DeviceRemote) GetProviderIngressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a listener is told each row of a list that changed, as the device emits
	// its contracts, and reads the rows back from this getter
	deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteContractDetailsList](
		self,
		"DeviceLocalRpc.GetProviderIngressContractDetails",
		func() any {
			return self.providerIngressContractDetailsWithLock()
		},
		func() func() {
			return deviceRemoteTellWithLock(
				self,
				self.providerIngressContractDetailsChangeListeners,
				self.providerIngressContractDetailsWithLock,
				func(listener ContractDetailsChangeListener, contractDetailsList *ContractDetailsList) {
					if contractDetailsList == nil {
						return
					}
					for i := 0; i < contractDetailsList.Len(); i += 1 {
						listener.ContractDetailsChanged(contractDetailsList.Get(i))
					}
				},
			)
		},
	)
	return self.providerIngressContractDetailsWithLock()
}

// What GetProviderIngressContractDetails answers. Must be called with stateLock.
func (self *DeviceRemote) providerIngressContractDetailsWithLock() *ContractDetailsList {
	details, ok := deviceRemoteGetterAnswerOfWithLock[*DeviceRemoteContractDetailsList](self, "DeviceLocalRpc.GetProviderIngressContractDetails")
	if !ok || details == nil {
		// a browser-state remote reads the state the device pushed
		return self.lastProviderState.contractDetails(true)
	}
	if details.Nil {
		return nil
	}
	return toContractDetailsList(details.ContractDetailsList)
}

func (self *DeviceRemote) AddProviderEgressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.providerEgressContractStatsChangeListeners,
		"DeviceLocalRpc.AddProviderEgressContractStatsChangeListener",
		"DeviceLocalRpc.RemoveProviderEgressContractStatsChangeListener",
	)
}

func (self *DeviceRemote) AddProviderEgressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.providerEgressContractDetailsChangeListeners,
		"DeviceLocalRpc.AddProviderEgressContractDetailsChangeListener",
		"DeviceLocalRpc.RemoveProviderEgressContractDetailsChangeListener",
	)
}

func (self *DeviceRemote) AddProviderIngressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.providerIngressContractStatsChangeListeners,
		"DeviceLocalRpc.AddProviderIngressContractStatsChangeListener",
		"DeviceLocalRpc.RemoveProviderIngressContractStatsChangeListener",
	)
}

func (self *DeviceRemote) AddProviderIngressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.providerIngressContractDetailsChangeListeners,
		"DeviceLocalRpc.AddProviderIngressContractDetailsChangeListener",
		"DeviceLocalRpc.RemoveProviderIngressContractDetailsChangeListener",
	)
}

// dns

func (self *DeviceRemote) SetDnsResolverSettings(dnsResolverSettings *DnsResolverSettings) {
	if self.hostedIncompatibleGuarded("SetDnsResolverSettings") {
		return
	}
	// mirror the `DeviceLocal` guard
	if dnsResolverSettings == nil {
		return
	}
	// The device refuses a selection it cannot apply (see
	// validateDnsResolverSettingsSelection). Refuse it here too, so it is
	// never sent or queued for the next sync, and the previous settings stay
	// in force. The refusal names no id.
	if err := validateDnsResolverSettingsSelection(dnsResolverSettings); err != nil {
		if self.log != nil && self.log.V(1).Enabled() {
			self.log.Infof("[dr]refused dns resolver settings: %v", err)
		}
		return
	}
	// queued and emitted as the device applies them
	dnsResolverSettings = dnsResolverSettingsAsEdited(dnsResolverSettings)
	settingsRpc := newDnsResolverSettingsRpc(dnsResolverSettings)
	// the settings as the device applied them, which its rpc answers
	applied := settingsRpc
	// the app's record, saved at the call as the setter saved it before the
	// remote that follows this one reads it (device_remote_saved_settings.go)
	var save func()
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"DnsResolverSettings",
		func() bool {
			self.state.DnsResolverSettings.Set(settingsRpc)
			save = self.learnDnsResolverSettingsWithLock(settingsRpc, deviceRemoteSettingSet)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			deviceSettings := &DeviceRemoteDnsResolverSettings{
				DnsResolverSettings: settingsRpc,
			}
			if err := rpcCallVoid(rpcService, "DeviceLocalRpc.SetDnsResolverSettings", deviceSettings, rpcCleanup); err != nil {
				return err
			}
			// the settings as the device applied them, which expands a
			// preset's lists: the getters answer from what the remote knows
			// (device_remote_getter_read.go), and the apps read the settings
			// back to mirror what the device took
			appliedSettings, err := rpcCallNoArg[*DeviceRemoteDnsResolverSettings](rpcService, "DeviceLocalRpc.GetDnsResolverSettings", rpcCleanup)
			if err == nil && appliedSettings != nil && appliedSettings.DnsResolverSettings != nil {
				applied = appliedSettings.DnsResolverSettings
			}
			return nil
		},
		func(err error) func() {
			if err == nil {
				self.state.DnsResolverSettings.Unset()
				if self.takeDroppedReportWithLock("DnsResolverSettings") {
					return self.dnsResolverSettingsChangedWithLock(applied, deviceRemoteSettingSet)
				}
				return self.learnDnsResolverSettingsWithLock(applied, deviceRemoteSettingSet)
			}
			// pending for the next sync, so the device reports none of it
			return deviceRemoteTellEachWithLock(
				self.dnsResolverSettingsChangeListeners,
				settingsRpc.toDnsResolverSettings(),
				DnsResolverSettingsChangeListener.DnsResolverSettingsChanged,
			)
		},
	)
	if save != nil {
		save()
	}
}

func (self *DeviceRemote) GetDnsResolverSettings() *DnsResolverSettings {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's
	// own answer predates it
	if self.state.DnsResolverSettings.IsSet {
		return self.state.DnsResolverSettings.Value.toDnsResolverSettings()
	}
	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetDnsResolverSettings",
		func(deviceSettings *DeviceRemoteDnsResolverSettings) func() {
			if deviceSettings == nil {
				return nil
			}
			settingsRpc := deviceSettings.DnsResolverSettings
			changed := !self.lastKnownState.DnsResolverSettings.IsSet ||
				!reflect.DeepEqual(self.lastKnownState.DnsResolverSettings.Value, settingsRpc)
			// kept as last known and saved for the next remote, as a report is
			// (device_remote_saved_settings.go)
			save := self.learnDnsResolverSettingsWithLock(settingsRpc, deviceRemoteSettingReported)
			var tell func()
			if changed {
				tell = deviceRemoteTellWithLock(
					self,
					self.dnsResolverSettingsChangeListeners,
					self.dnsResolverSettingsWithLock,
					DnsResolverSettingsChangeListener.DnsResolverSettingsChanged,
				)
			}
			return deviceRemoteAfter(save, tell)
		},
	)
	return self.dnsResolverSettingsWithLock()
}

// What GetDnsResolverSettings answers. Must be called with stateLock.
func (self *DeviceRemote) dnsResolverSettingsWithLock() *DnsResolverSettings {
	return self.state.DnsResolverSettings.Get(
		self.lastKnownState.DnsResolverSettings.Get(nil),
	).toDnsResolverSettings()
}

func (self *DeviceRemote) AddDnsResolverSettingsChangeListener(listener DnsResolverSettingsChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.dnsResolverSettingsChangeListeners,
		"DeviceLocalRpc.AddDnsResolverSettingsChangeListener",
		"DeviceLocalRpc.RemoveDnsResolverSettingsChangeListener",
	)
}

// GetDnsResolverStatus answers the last status the local device, which holds
// the resolver (on ios the packet tunnel extension), answered or pushed, which
// a read in the background refreshes (device_remote_getter_read.go), else
// unknown; a device process too old to answer keeps its rpc session and reads
// unknown.
func (self *DeviceRemote) GetDnsResolverStatus() *DnsResolverStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetDnsResolverStatus",
		func(status *DnsResolverStatus) func() {
			if status == nil {
				return nil
			}
			changed := !dnsResolverStatusesToldEqual(self.dnsResolverStatusWithLock(), status)
			self.lastDnsResolverStatus = cloneDnsResolverStatus(status)
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.dnsResolverStatusChangeListeners,
				self.dnsResolverStatusWithLock,
				DnsResolverStatusChangeListener.DnsResolverStatusChanged,
			)
		},
		nil,
	)
	return self.dnsResolverStatusWithLock()
}

// What GetDnsResolverStatus answers. Must be called with stateLock.
func (self *DeviceRemote) dnsResolverStatusWithLock() *DnsResolverStatus {
	if self.lastDnsResolverStatus != nil {
		return cloneDnsResolverStatus(self.lastDnsResolverStatus)
	}
	return unknownDnsResolverStatus()
}

// The dns resolver status mirrors like the client limit status: the local
// device's callback is forwarded over the reverse rpc and re-emitted here.
// Compatible, so an app attached to a device process without the listener
// keeps its session and degrades to the getter.
func (self *DeviceRemote) AddDnsResolverStatusChangeListener(listener DnsResolverStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.dnsResolverStatusChangeListeners,
		"DeviceLocalRpc.AddDnsResolverStatusChangeListener",
		"DeviceLocalRpc.RemoveDnsResolverStatusChangeListener",
	)
}

// GetDnsBlockedCount answers the last count of the local device, whose mux
// counts, which a read in the background refreshes
// (device_remote_getter_read.go): zero while the device process cannot be
// reached, before its first answer, or when it is too old to answer.
func (self *DeviceRemote) GetDnsBlockedCount() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	count, _ := deviceRemoteNewerNoArgGetterAnswerWithLock[int64](self, "DeviceLocalRpc.GetDnsBlockedCount", nil, nil)
	return count
}

// The pushed dns resolver status refreshes the cached last value, so a getter
// called right after a disconnect still answers it.
func (self *DeviceRemote) dnsResolverStatusChanged(status *DnsResolverStatus) {
	listenerList := func() []DnsResolverStatusChangeListener {
		defer self.lockCommand()()
		if status != nil {
			self.lastDnsResolverStatus = cloneDnsResolverStatus(status)
		}
		return listenerList(self.dnsResolverStatusChangeListeners)
	}()
	// a listener is handed the published value, never nil
	published := cloneDnsResolverStatus(status)
	if published == nil {
		published = unknownDnsResolverStatus()
	}
	for _, dnsResolverStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			dnsResolverStatusChangeListener.DnsResolverStatusChanged(cloneDnsResolverStatus(published))
		})
	}
}

// transport settings

func (self *DeviceRemote) setTransportSettings(transportSettings *TransportSettings, provider bool) {
	name := "SetTransportSettings"
	if provider {
		name = "SetProviderTransportSettings"
	}
	if self.hostedIncompatibleGuarded(name) {
		return
	}
	settingsRpc := newTransportSettingsRpc(transportSettings, provider)
	key := "TransportSettings"
	method := "DeviceLocalRpc.SetTransportSettings"
	if provider {
		key = "ProviderTransportSettings"
		method = "DeviceLocalRpc.SetProviderTransportSettings"
	}
	// whether the write changes the settings the getter answered at the call
	changed := false
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		key,
		func() bool {
			var currentRpc *TransportSettingsRpc
			if provider {
				currentRpc = self.state.ProviderTransportSettings.Get(
					self.lastKnownState.ProviderTransportSettings.Get(nil),
				)
			} else {
				currentRpc = self.state.TransportSettings.Get(
					self.lastKnownState.TransportSettings.Get(nil),
				)
			}
			changed = !transportSettingsEqual(
				currentRpc.toTransportSettings(provider),
				settingsRpc.toTransportSettings(provider),
				provider,
			)
			if provider {
				self.state.ProviderTransportSettings.Set(settingsRpc)
			} else {
				self.state.TransportSettings.Set(settingsRpc)
			}
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			deviceSettings := &DeviceRemoteTransportSettingsRpc{TransportSettings: settingsRpc}
			return rpcCallVoid(rpcService, method, deviceSettings, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				if provider {
					self.state.ProviderTransportSettings.Unset()
					self.lastKnownState.ProviderTransportSettings.Set(settingsRpc)
				} else {
					self.state.TransportSettings.Unset()
					self.lastKnownState.TransportSettings.Set(settingsRpc)
				}
				if !self.takeDroppedReportWithLock(key) {
					// the device reports it
					return nil
				}
			} else if !changed {
				return nil
			}
			// pending for the next sync, or over a dropped report
			// (device_remote_held_reports.go)
			if provider {
				return self.providerTransportSettingsChangedWithLock(settingsRpc, nil, false)
			}
			return self.transportSettingsChangedWithLock(settingsRpc, nil, false)
		},
	)
}

func (self *DeviceRemote) SetTransportSettings(transportSettings *TransportSettings) {
	self.setTransportSettings(transportSettings, false)
}

func (self *DeviceRemote) SetProviderTransportSettings(transportSettings *TransportSettings) {
	self.setTransportSettings(transportSettings, true)
}

func (self *DeviceRemote) getTransportSettings(provider bool) *TransportSettings {
	if self.settings.DisableHostedIncompatible {
		return hostedTransportSettings()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered; the device's own
	// answer predates it
	if provider && self.state.ProviderTransportSettings.IsSet {
		return self.state.ProviderTransportSettings.Value.toTransportSettings(provider)
	}
	if !provider && self.state.TransportSettings.IsSet {
		return self.state.TransportSettings.Value.toTransportSettings(provider)
	}

	method := "DeviceLocalRpc.GetTransportSettings"
	lastKnownSettings := &self.lastKnownState.TransportSettings
	lastKnownStatus := &self.lastKnownState.TransportStatus
	if provider {
		method = "DeviceLocalRpc.GetProviderTransportSettings"
		lastKnownSettings = &self.lastKnownState.ProviderTransportSettings
		lastKnownStatus = &self.lastKnownState.ProviderTransportStatus
	}
	// the settings and the runtime status come from one answer, so the policy
	// and the eligibility the ui combines are of the same moment
	deviceRemoteNoArgGetterReadWithLock(
		self,
		method,
		func(deviceSettings *DeviceRemoteTransportSettingsRpc) func() {
			if deviceSettings == nil || deviceSettings.TransportSettings == nil {
				return nil
			}
			settingsChanged := deviceRemoteLearnDeepWithLock(lastKnownSettings, deviceSettings.TransportSettings)
			statusChanged := false
			if deviceSettings.TransportStatus != nil {
				statusChanged = deviceRemoteLearnDeepWithLock(lastKnownStatus, deviceSettings.TransportStatus)
			}
			var tellSettings func()
			var tellStatus func()
			if provider {
				if settingsChanged {
					tellSettings = deviceRemoteTellWithLock(
						self,
						self.providerTransportSettingsChangeListeners,
						func() *TransportSettings {
							return self.transportSettingsWithLock(true)
						},
						func(listener ProviderTransportSettingsChangeListener, transportSettings *TransportSettings) {
							listener.ProviderTransportSettingsChanged(cloneTransportSettings(transportSettings))
						},
					)
				}
				if statusChanged {
					tellStatus = deviceRemoteTellWithLock(
						self,
						self.providerTransportStatusChangeListeners,
						func() *TransportStatus {
							return self.lastKnownState.ProviderTransportStatus.Get(nil).toTransportStatus()
						},
						ProviderTransportStatusChangeListener.ProviderTransportStatusChanged,
					)
				}
			} else {
				if settingsChanged {
					tellSettings = deviceRemoteTellWithLock(
						self,
						self.transportSettingsChangeListeners,
						func() *TransportSettings {
							return self.transportSettingsWithLock(false)
						},
						func(listener TransportSettingsChangeListener, transportSettings *TransportSettings) {
							listener.TransportSettingsChanged(cloneTransportSettings(transportSettings))
						},
					)
				}
				if statusChanged {
					tellStatus = deviceRemoteTellWithLock(
						self,
						self.transportStatusChangeListeners,
						func() *TransportStatus {
							return self.lastKnownState.TransportStatus.Get(nil).toTransportStatus()
						},
						TransportStatusChangeListener.TransportStatusChanged,
					)
				}
			}
			if tellSettings == nil && tellStatus == nil {
				return nil
			}
			return deviceRemoteAfter(tellSettings, tellStatus)
		},
	)
	return self.transportSettingsWithLock(provider)
}

// What the transport settings getters answer. Must be called with stateLock.
func (self *DeviceRemote) transportSettingsWithLock(provider bool) *TransportSettings {
	var settingsRpc *TransportSettingsRpc
	if provider {
		settingsRpc = self.state.ProviderTransportSettings.Get(
			self.lastKnownState.ProviderTransportSettings.Get(nil),
		)
	} else {
		settingsRpc = self.state.TransportSettings.Get(
			self.lastKnownState.TransportSettings.Get(nil),
		)
	}
	return settingsRpc.toTransportSettings(provider)
}

func (self *DeviceRemote) GetTransportSettings() *TransportSettings {
	return self.getTransportSettings(false)
}

func (self *DeviceRemote) AddTransportSettingsChangeListener(listener TransportSettingsChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.transportSettingsChangeListeners,
		"DeviceLocalRpc.AddTransportSettingsChangeListener",
		"DeviceLocalRpc.RemoveTransportSettingsChangeListener",
	)
}

func (self *DeviceRemote) GetTransportStatus() *TransportStatus {
	// The existing settings getter carries the paired runtime status on the
	// same RPC snapshot, keeping policy and eligibility from different moments
	// from being combined in the UI.
	self.GetTransportSettings()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lastKnownState.TransportStatus.Get(nil).toTransportStatus()
}

func (self *DeviceRemote) AddTransportStatusChangeListener(listener TransportStatusChangeListener) Sub {
	// Status rides the paired transport-settings wire event. A distinct public
	// listener keeps runtime capability separate without adding a second RPC
	// subscription or duplicate event stream.
	return addCompatibleListener(
		self,
		listener,
		self.transportStatusChangeListeners,
		"DeviceLocalRpc.AddTransportSettingsChangeListener",
		"DeviceLocalRpc.RemoveTransportSettingsChangeListener",
	)
}

func (self *DeviceRemote) GetProviderTransportSettings() *TransportSettings {
	return self.getTransportSettings(true)
}

func (self *DeviceRemote) AddProviderTransportSettingsChangeListener(listener ProviderTransportSettingsChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.providerTransportSettingsChangeListeners,
		"DeviceLocalRpc.AddProviderTransportSettingsChangeListener",
		"DeviceLocalRpc.RemoveProviderTransportSettingsChangeListener",
	)
}

func (self *DeviceRemote) GetProviderTransportStatus() *TransportStatus {
	self.GetProviderTransportSettings()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lastKnownState.ProviderTransportStatus.Get(nil).toTransportStatus()
}

func (self *DeviceRemote) AddProviderTransportStatusChangeListener(listener ProviderTransportStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.providerTransportStatusChangeListeners,
		"DeviceLocalRpc.AddProviderTransportSettingsChangeListener",
		"DeviceLocalRpc.RemoveProviderTransportSettingsChangeListener",
	)
}

// network peers

func (self *DeviceRemote) GetNetworkPeers() *NetworkPeers {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetNetworkPeers",
		func(peers *DeviceRemoteNetworkPeers) func() {
			if peers == nil {
				return nil
			}
			if !self.learnNetworkPeersWithLock(peers.NetworkPeers.toNetworkPeers()) {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.networkPeersChangeListeners,
				func() *NetworkPeers {
					self.networkPeersUntold = false
					return self.networkPeersWithLock()
				},
				NetworkPeersChangeListener.NetworkPeersChanged,
			)
		},
	)
	return self.networkPeersWithLock()
}

// What GetNetworkPeers answers, a copy. Must be called with stateLock.
func (self *DeviceRemote) networkPeersWithLock() *NetworkPeers {
	return newNetworkPeersRpc(self.lastNetworkPeers).toNetworkPeers()
}

func (self *DeviceRemote) AddNetworkPeersChangeListener(listener NetworkPeersChangeListener) Sub {
	return addListener(
		self,
		listener,
		self.networkPeersChangeListeners,
		"DeviceLocalRpc.AddNetworkPeersChangeListener",
		"DeviceLocalRpc.RemoveNetworkPeersChangeListener",
	)
}

// reliability (see reliability_controls.go for the `DeviceLocal` side)
//
// The getters answer what the local device last reported, which their reads
// in the background refresh (device_remote_getter_read.go).
// Metrics and the two list readouts degrade to zeros and empty lists, which
// are honest answers ("nothing measured yet", "no exits") and keep a nil
// list from crossing gomobile. SETTINGS do not degrade: they are nil-able
// end to end, because settings is the read-modify-WRITE path and a
// synthesized zero struct written back is an all-off override (see
// `DeviceLocal.GetReliabilitySettings`). The actions are no-ops while the
// rpc is down, matching the `DeviceLocal` methods that no-op while there is
// no multi client to act on.

// GetReliabilitySettings reports the reliability behavior currently in
// effect on the local device: the runtime override when one is set and the
// shipped defaults otherwise.
//
// nil when there is no effective config to report -- the local has no multi
// client (tunnel down), or the rpc is down with nothing pending to describe.
// Zeros are NEVER synthesized here: on ios the DeviceRemote is created at
// login and outlives every tunnel session, so a getter that manufactured a
// zero struct while the tunnel was down would hand the developer screen's
// read-modify-write an all-off struct to write back. nil is the signal that
// the controls have nothing to act on.
//
// While the rpc is down a queued override IS reported, since that is a real
// struct the caller itself set and will be applied on the next sync -- a
// read-modify-write on it preserves the caller's intent. A queued RESET
// carries no values, so it falls through to the last known effective
// settings, and to nil when there are none.
func (self *DeviceRemote) GetReliabilitySettings() *ReliabilitySettings {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.service != nil {
		deviceRemoteNoArgGetterReadWithLock(
			self,
			"DeviceLocalRpc.GetReliabilitySettings",
			func(deviceSettings *DeviceRemoteReliabilitySettingsRpc) func() {
				if deviceSettings == nil {
					return nil
				}
				if self.writeUnsettledWithLock("ReliabilitySettings") {
					// the device's answer may predate a write queued for it or
					// on its way, which the getter answers
					// (device_remote_write_queue.go)
					return nil
				}
				// mirror the local's answer, nil included: once the rpc drops,
				// the answer below must not resurrect settings the local has
				// already stopped reporting
				self.lastKnownState.ReliabilitySettings.Set(cloneReliabilitySettings(deviceSettings.ReliabilitySettings))
				return nil
			},
		)
		// the local is reachable, so its answer is authoritative -- including
		// nil, which is "no multi client, nothing in force". The sync's reply
		// and the reads keep it
		return cloneReliabilitySettings(self.lastKnownState.ReliabilitySettings.Get(nil))
	}
	// rpc down: report the queued override if one is pending, since that IS
	// what will be in force the moment the local comes back
	if override := self.state.ReliabilitySettings.Get(nil); override != nil {
		return cloneReliabilitySettings(override)
	}
	// otherwise nil, and deliberately NOT lastKnownState. The caller's whole
	// contract is "non-nil means these settings are in force right now" -- a
	// developer screen enables its controls on it and presents the values as
	// effective. Last session's settings are not in force while the local is
	// unreachable, and on ios the extension holding the local is stopped on
	// every disconnect, so serving them would leave the screen live-looking
	// and every action a silent no-op against a device that is not there.
	return nil
}

// SetReliabilitySettings overrides the reliability behavior at runtime, no
// reconnect. The override is runtime-only state on the local device --
// nothing persists it across an extension restart -- so unlike the other
// setters it stays queued in the sync state even after a successful call and
// is re-applied by every sync (rpc reconnect or extension restart), until
// `ResetReliabilitySettings` clears it. It lasts as long as this remote: the
// next one starts by clearing it.
func (self *DeviceRemote) SetReliabilitySettings(reliabilitySettings *ReliabilitySettings) {
	if self.hostedIncompatibleGuarded("SetReliabilitySettings") {
		return
	}
	// a nil override is invalid (`DeviceLocal.SetReliabilitySettings` does
	// not accept nil); use `ResetReliabilitySettings` to clear the override
	if reliabilitySettings == nil {
		return
	}
	// own a copy so a caller mutating its struct after the call (the
	// read-modify-write ui pattern) cannot corrupt the queued sync state
	settings := cloneReliabilitySettings(reliabilitySettings)

	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ReliabilitySettings",
		func() bool {
			// queued on success AND failure: the sync-state re-apply is what
			// keeps the override alive across extension restarts
			self.state.ReliabilitySettings.Set(settings)
			// the getter answers the device's settings while the rpc is
			// live: these are, once delivered
			self.lastKnownState.ReliabilitySettings.Set(cloneReliabilitySettings(settings))
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			deviceSettings := &DeviceRemoteReliabilitySettingsRpc{
				ReliabilitySettings: settings,
			}
			return rpcCallVoid(rpcService, "DeviceLocalRpc.SetReliabilitySettings", deviceSettings, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				// also over a read the device answered while it applied them
				self.lastKnownState.ReliabilitySettings.Set(cloneReliabilitySettings(settings))
			}
			return nil
		},
	)
}

// ResetReliabilitySettings clears any runtime override, restoring the
// shipped behavior. Clears the queued sync-state override so it is no longer
// re-applied on reconnect; while the rpc is down the reset itself is queued
// and applied on the next sync.
func (self *DeviceRemote) ResetReliabilitySettings() {
	if self.hostedIncompatibleGuarded("ResetReliabilitySettings") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ReliabilitySettings",
		func() bool {
			// queue the reset so the next sync clears any override the local
			// still holds
			self.state.ReliabilitySettings.Set(nil)
			// the last known effective settings are stale now (they may
			// reflect the override): the getter answers none until the next
			// connected read repopulates them
			self.lastKnownState.ReliabilitySettings.Unset()
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.ResetReliabilitySettings", rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				// the local override is cleared and a fresh local starts without
				// one, so there is nothing left to re-apply on sync
				self.state.ReliabilitySettings.Unset()
				// also over a read the device answered while it cleared them
				self.lastKnownState.ReliabilitySettings.Unset()
			}
			return nil
		},
	)
}

// GetReliabilityMetrics reports what provider failures have cost since the
// last reset. Zeros while the rpc is down, matching `DeviceLocal` while
// disconnected -- a fresh extension starts from zero counters anyway.
func (self *DeviceRemote) GetReliabilityMetrics() *ReliabilityMetrics {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceMetrics, ok := deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteReliabilityMetricsRpc](self, "DeviceLocalRpc.GetReliabilityMetrics", nil, nil)
	if ok && deviceMetrics != nil && deviceMetrics.ReliabilityMetrics != nil {
		return deviceMetrics.ReliabilityMetrics
	}
	return &ReliabilityMetrics{}
}

// ResetReliabilityMetrics zeroes the counters. A dev action: no-op while the
// rpc is down rather than queued, so a reset can never zero a later run the
// user is not watching.
func (self *DeviceRemote) ResetReliabilityMetrics() {
	if self.hostedIncompatibleGuarded("ResetReliabilityMetrics") {
		return
	}
	// delivered in the background, and dropped while the rpc is down
	// (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"",
		nil,
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.ResetReliabilityMetrics", rpcCleanup)
		},
		nil,
	)
}

// GetExits lists the current provider channels with the flow count pinned to
// each. Empty (never nil) while the rpc is down, matching `DeviceLocal`
// while disconnected.
func (self *DeviceRemote) GetExits() *ExitList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceExits, ok := deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteExitListRpc](self, "DeviceLocalRpc.GetExits", nil, nil)
	if ok && deviceExits != nil {
		if exits := toExitList(deviceExits.Exits); exits != nil {
			return exits
		}
	}
	return NewExitList()
}

// GetDestinationExits reports which exit currently carries each destination
// ip, aggregated over live flows. Empty (never nil) while the rpc is down.
func (self *DeviceRemote) GetDestinationExits() *DestinationExitList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceDestinationExits, ok := deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteDestinationExitListRpc](self, "DeviceLocalRpc.GetDestinationExits", nil, nil)
	if ok && deviceDestinationExits != nil {
		if destinationExits := toDestinationExitList(deviceDestinationExits.DestinationExits); destinationExits != nil {
			return destinationExits
		}
	}
	return NewDestinationExitList()
}

// MigrateExit hands one exit's movable flows to live replacements now (the
// drain-style hand-off; see `DeviceLocal.MigrateExit`). The exit client id
// is the string form (`Exit.ClientId.IdStr`). Returns the number of flows
// moved, and -1 when nothing could be attempted -- an unparseable id, a down
// rpc, or no such exit in the window (the local sentinel). The count is what
// makes this reportable in a ui: "requested" and "migrated 12 flows" are
// different outcomes and the caller cannot otherwise tell them apart.
func (self *DeviceRemote) MigrateExit(exitClientId string) int32 {
	if self.hostedIncompatibleGuarded("MigrateExit") {
		return -1
	}
	exitId, err := ParseId(exitClientId)
	if err != nil {
		return -1
	}

	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return -1
	}
	migratedCount, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (int32, error) {
		return rpcCall[int32](rpcService, "DeviceLocalRpc.MigrateExit", exitId.toConnectId(), rpcCleanup)
	})
	if err != nil {
		return -1
	}
	return migratedCount
}

// NOTE: the WP1 contract lists `ProbeExit(exitClientId string)` (one
// qualification pass for one exit). It is deliberately NOT bridged: neither
// `DeviceLocal` nor connect's `RemoteUserNatMultiClient` exposes a per-exit
// probe seam (the per-client pass, the window client enumeration, and the
// qualification table are all unexported in connect; the only exported seam
// is `ProbeAllExits`). Bridging it would have meant inventing semantics.
// Add `RemoteUserNatMultiClient.ProbeExit(clientId Id)` in connect, mirror
// it in reliability_controls.go, and bridge it here following the
// `MigrateExit` shape.

// ProbeAllExits fires a qualification probe pass at every exit in the
// windows now, instead of waiting for the background sweep. Non-blocking on
// the local side. Returns how many passes were scheduled, and 0 while the rpc
// is down -- the same "nothing was scheduled" value `DeviceLocal` reports
// while disconnected or while provider probing is off.
// TestConnectedProviders starts one speed check pass in the device process
// (DeviceLocal.TestConnectedProviders) and returns how many exits it measures;
// 0 while the rpc is down or for a device process too old to measure, whose
// rpc session stays up. The results arrive on GetExits.
// StopTestingConnectedProviders stops the speed check pass in the device
// process (DeviceLocal.StopTestingConnectedProviders). False while
// disconnected from the device process, or from one that predates the stop.
func (self *DeviceRemote) StopTestingConnectedProviders() bool {
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	stopped, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.StopTestingConnectedProviders", rpcCleanup)
	})
	if err != nil {
		return false
	}
	return stopped
}

// SetAutomaticOptimize turns the device process's automatic runs on or off
// (DeviceLocal.SetAutomaticOptimize). That process keeps it for its life only,
// so it stays queued after a successful call and every sync applies it again,
// as the reliability override is. An older process has none to turn off.
func (self *DeviceRemote) SetAutomaticOptimize(automaticOptimize bool) {
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"AutomaticOptimize",
		func() bool {
			self.state.AutomaticOptimize.Set(automaticOptimize)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetAutomaticOptimize", automaticOptimize, rpcCleanup)
		},
		func(err error) func() {
			return nil
		},
	)
}

// GetAutomaticOptimize answers what this remote set, else the last value read
// from the device process, which a read in the background refreshes, else on.
func (self *DeviceRemote) GetAutomaticOptimize() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.state.AutomaticOptimize.IsSet {
		return self.state.AutomaticOptimize.Value
	}
	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetAutomaticOptimize",
		func(automaticOptimize bool) func() {
			self.lastKnownState.AutomaticOptimize.Set(automaticOptimize)
			return nil
		},
		nil,
	)
	return self.lastKnownState.AutomaticOptimize.Get(true)
}

// Optimize asks the device process for a run (DeviceLocal.Optimize). Nothing
// while disconnected from the device process, or from one that predates it.
func (self *DeviceRemote) Optimize() {
	optimize := func(rpcService *rpcClient, rpcCleanup func()) error {
		_, err := rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.Optimize", rpcCleanup)
		return err
	}
	if !self.settings.BrowserStateOnly {
		// delivered in the background, after the writes made before it, and
		// dropped when the rpc is down (device_remote_write_queue.go)
		deviceRemoteWrite(self, "", nil, optimize, nil)
		return
	}

	self.browserAction(func(rpcService *rpcClient, rpcCleanup func()) {
		_ = optimize(rpcService, rpcCleanup)
	})
}

// RotateUniqueIp asks the device process to move its unique exit
// (DeviceLocal.RotateUniqueIp). False while disconnected from the device
// process, or from one that predates Unique IP.
func (self *DeviceRemote) RotateUniqueIp() bool {
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	rotated, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCallNoArgAllowMissingMethod[bool](rpcService, "DeviceLocalRpc.RotateUniqueIp", rpcCleanup)
	})
	if err != nil {
		return false
	}
	return rotated
}

func (self *DeviceRemote) TestConnectedProviders() int32 {
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return 0
	}
	exitCount, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (int32, error) {
		return rpcCallNoArgAllowMissingMethod[int32](rpcService, "DeviceLocalRpc.TestConnectedProviders", rpcCleanup)
	})
	if err != nil {
		return 0
	}
	return exitCount
}

// TestConnectedProvidersRun starts a speed check pass of the run in the device
// process (DeviceLocal.TestConnectedProvidersRun) and returns the run whose
// pass runs; -1 while the rpc is down or when none can run. A device process
// too old to have runs starts a pass with none (TestConnectedProviders):
// answered 0, a pass whose exits carry no run.
func (self *DeviceRemote) TestConnectedProvidersRun(runId int64) int64 {
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return speedCheckRunNone
	}
	run, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (int64, error) {
		run, err := rpcCallAllowMissingMethod[int64](rpcService, "DeviceLocalRpc.TestConnectedProvidersRun", runId, rpcCleanup)
		if err == nil || !rpcMissingMethodError(err) {
			return run, err
		}
		exitCount, err := rpcCallNoArgAllowMissingMethod[int32](rpcService, "DeviceLocalRpc.TestConnectedProviders", rpcCleanup)
		if err != nil || exitCount == 0 {
			return speedCheckRunNone, err
		}
		return 0, nil
	})
	if err != nil {
		return speedCheckRunNone
	}
	return run
}

func (self *DeviceRemote) ProbeAllExits() int32 {
	if self.hostedIncompatibleGuarded("ProbeAllExits") {
		return 0
	}
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return 0
	}
	probeCount, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (int32, error) {
		return rpcCallNoArg[int32](rpcService, "DeviceLocalRpc.ProbeAllExits", rpcCleanup)
	})
	if err != nil {
		return 0
	}
	return probeCount
}

// DropExit kills a single exit, as if that provider had died, leaving the
// others working (fault injection; see `DeviceLocal.DropExit`). The exit
// client id is the string form (`Exit.ClientId.IdStr`). Returns false when
// the exit is no longer in the window, and for an unparseable id or a down
// rpc.
func (self *DeviceRemote) DropExit(exitClientId string) bool {
	if self.hostedIncompatibleGuarded("DropExit") {
		return false
	}
	exitId, err := ParseId(exitClientId)
	if err != nil {
		return false
	}

	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	dropped, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCall[bool](rpcService, "DeviceLocalRpc.DropExit", exitId.toConnectId(), rpcCleanup)
	})
	if err != nil {
		return false
	}
	return dropped
}

// StallExit makes an exit swallow packets without acknowledging them and
// without erroring, so it is neither healthy nor detectably dead (fault
// injection; see `DeviceLocal.StallExit`). Returns false when the exit is no
// longer in the window, and for an unparseable id or a down rpc.
//
// Deliberately not recorded in the sync state: a stall is a live-session
// fault injection, and replaying it onto a fresh device after a reconnect
// would resurrect a fault the user never asked for twice.
func (self *DeviceRemote) StallExit(exitClientId string, stalled bool) bool {
	if self.hostedIncompatibleGuarded("StallExit") {
		return false
	}
	exitId, err := ParseId(exitClientId)
	if err != nil {
		return false
	}

	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	stallExit := &DeviceRemoteStallExitRpc{
		ClientId: exitId.toConnectId(),
		Stalled:  stalled,
	}
	set, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCall[bool](rpcService, "DeviceLocalRpc.StallExit", stallExit, rpcCleanup)
	})
	if err != nil {
		return false
	}
	return set
}

// ShuffleExits replaces every exit at once. No-op while the rpc is down.
//
// This reaches the same connect call as `DeviceRemote.Shuffle` -- both end at
// `RemoteUserNatMultiClient.Shuffle` -- and both exist because they differ in
// the only way that matters for a fault injection control: what happens when
// the call FAILS.
//
// `Shuffle` is a queued action. A failed call sets `state.Shuffle`, and the
// next successful sync replays it. That is right for the connect-flow caller
// it was built for, where "shuffle once the device is reachable again" is the
// intent. It is wrong here. In Advanced Mode the user presses this while
// watching an exit table; if the service is down the press does nothing
// visible, and a queued replay would then swap every exit minutes later,
// under a user who has moved on -- the same "a fault the user did not ask for
// twice" that `StallExit` refuses. Fault injection is immediate or nothing.
//
// So this is deliberately non-queued, like the other six advanced-mode
// actions, and `Shuffle` is left exactly as it was for its existing callers.
func (self *DeviceRemote) ShuffleExits() {
	if self.hostedIncompatibleGuarded("ShuffleExits") {
		return
	}
	// delivered in the background, and dropped while the rpc is down
	// (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"",
		nil,
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.ShuffleExits", rpcCleanup)
		},
		nil,
	)
}

// StartProbeSuite begins a probe run and returns immediately. Returns false
// when a run is already in progress, and for a down rpc. A nil config means
// the local default (`GetDefaultProbeSuiteConfig`).
func (self *DeviceRemote) StartProbeSuite(config *ProbeSuiteConfig) bool {
	if self.hostedIncompatibleGuarded("StartProbeSuite") {
		return false
	}
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		return false
	}
	// the wrapper exists so a nil config can cross: `rpcCall` panics on a
	// nil arg, and a nil `*ProbeSuiteConfig` is a meaningful value here
	probeSuiteConfig := &DeviceRemoteProbeSuiteConfigRpc{
		Config: config,
	}
	started, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (bool, error) {
		return rpcCall[bool](rpcService, "DeviceLocalRpc.StartProbeSuite", probeSuiteConfig, rpcCleanup)
	})
	if err != nil {
		return false
	}
	if started {
		// ProbeSuiteRunning answers what the remote last learned
		// (device_remote_getter_read.go), which this start makes true
		deviceRemoteKeepGetterAnswerWithLock(self, "DeviceLocalRpc.ProbeSuiteRunning", true)
	}
	return started
}

// StopProbeSuite cancels a run in progress. Results collected so far are
// kept, so `GetProbeResults` stays meaningful after a stop. No-op while the
// rpc is down.
func (self *DeviceRemote) StopProbeSuite() {
	if self.hostedIncompatibleGuarded("StopProbeSuite") {
		return
	}
	// delivered in the background, and dropped while the rpc is down
	// (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"",
		nil,
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.StopProbeSuite", rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				// ProbeSuiteRunning answers what the remote last learned
				// (device_remote_getter_read.go), which this stop makes false
				deviceRemoteKeepGetterAnswerWithLock(self, "DeviceLocalRpc.ProbeSuiteRunning", false)
			}
			return nil
		},
	)
}

// ProbeSuiteRunning reports whether a run is in progress. This is polled by
// the ui, so a down rpc reports false (not running) rather than failing.
func (self *DeviceRemote) ProbeSuiteRunning() bool {
	if self.settings.DisableHostedIncompatible {
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	running, _ := deviceRemoteNoArgGetterAnswerWithLock[bool](self, "DeviceLocalRpc.ProbeSuiteRunning", nil, nil)
	return running
}

// GetProbeResults reports what has completed so far. Safe to call during a
// run. Empty (never nil) while the rpc is down or before a run has started --
// matching `GetExits`, and load-bearing for the c++ wrapper, which unwraps a
// list getter into a `std::vector`.
func (self *DeviceRemote) GetProbeResults() *ProbeResultList {
	if self.settings.DisableHostedIncompatible {
		return NewProbeResultList()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceProbeResults, ok := deviceRemoteNoArgGetterAnswerWithLock[*DeviceRemoteProbeResultListRpc](self, "DeviceLocalRpc.GetProbeResults", nil, nil)
	if ok && deviceProbeResults != nil {
		if results := toProbeResultList(deviceProbeResults.Results); results != nil {
			return results
		}
	}
	return NewProbeResultList()
}

// SimulateNetworkChange fires the platform network-change path on demand --
// the storm drill. No-op while the rpc is down.
func (self *DeviceRemote) SimulateNetworkChange() {
	if self.hostedIncompatibleGuarded("SimulateNetworkChange") {
		return
	}
	// delivered in the background, and dropped while the rpc is down
	// (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"",
		nil,
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallNoArgVoid(rpcService, "DeviceLocalRpc.SimulateNetworkChange", rpcCleanup)
		},
		nil,
	)
}

// Asks the device's process to upload the log files it can read
// (DeviceLocal.UploadLogs). It fails when the rpc cannot carry the request (on
// ios while the network extension is not running), and then the caller can
// upload from this process with Api.UploadLogs.
//
// This process's glog is flushed first: where the two processes share a log
// root (on ios the app group's Logs), the device's zip holds this process's
// files too, and glog flushes them only every 30 seconds.
//
// A callback gets the upload's result, as DeviceLocal.UploadLogs's does, once,
// and only when this returns nil: the device process reports it back over the
// rpc (DeviceLocalRpc.UploadLogsWithResult). When the rpc generation that
// carried the request ends first, the callback gets errUploadLogsRpcClosed,
// though the upload may still finish. A device process that predates the
// report uploads all the same, and the callback gets errUploadLogsUnreported.
//
// A hosted device has no upload: the callback gets errUploadLogsHosted, or this
// returns it without a callback.
func (self *DeviceRemote) UploadLogs(feedbackId string, callback UploadLogsCallback) error {
	if self.hostedIncompatibleGuarded("UploadLogs") {
		if callback == nil {
			return errUploadLogsHosted
		}
		// never on the caller's goroutine, which may hold what the callback
		// takes
		go connect.HandleError(func() {
			callback.Result(nil, errUploadLogsHosted)
		})
		return nil
	}
	FlushGlog()

	if callback == nil {
		return self.uploadLogsUnreported(feedbackId)
	}

	requestId := connect.NewId()
	service := func() *rpcClient {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.service == nil {
			return nil
		}
		// before the request, so a report that overtakes the reply finds it
		self.requestIdPendingUploadLogs[requestId] = &pendingUploadLogs{
			callback: callback,
			service:  self.service,
		}
		return self.service
	}()
	if service == nil {
		self.log.Infof("Failed to upload logs: the device rpc is not connected")
		return fmt.Errorf("Failed to upload logs")
	}

	methodName := "DeviceLocalRpc.UploadLogsWithResult"
	if self.testingUploadLogsWithResultMethodName != "" {
		methodName = self.testingUploadLogsWithResultMethodName
	}
	err := rpcCallVoidAllowMissingMethod(
		service,
		methodName,
		&DeviceRemoteUploadLogsRequest{
			RequestId:  requestId,
			FeedbackId: feedbackId,
		},
		func() { self.closeServiceInstance(service) },
	)
	if err != nil && rpcMissingMethodError(err) {
		// a device process that predates the report: the upload as before,
		// with no result to come
		err = rpcCallVoid(service, "DeviceLocalRpc.UploadLogs", feedbackId, func() { self.closeServiceInstance(service) })
		if err == nil {
			if pending := self.takePendingUploadLogs(requestId); pending != nil {
				// never on the caller's goroutine, which may hold what the
				// callback takes
				go connect.HandleError(func() {
					pending.callback.Result(nil, errUploadLogsUnreported)
				})
			}
			return nil
		}
	}
	if err != nil {
		if self.takePendingUploadLogs(requestId) == nil {
			// the report, or the end of the generation, got to the callback
			// first: it has been called, so this is not an error
			return nil
		}
		self.log.Infof("Failed to upload logs: %v", err)
		return fmt.Errorf("Failed to upload logs")
	}
	return nil
}

// The upload as it was before the device process could report its result: the
// request alone, for a caller that wants no result.
func (self *DeviceRemote) uploadLogsUnreported(feedbackId string) error {
	logsUploaded := false
	func() {
		defer self.lockCommand()()

		success := func() bool {
			if self.service == nil {
				return false
			}

			err := deviceRemoteRpcVoid(self, func(rpcService *rpcClient, rpcCleanup func()) error {
				return rpcCallVoid(rpcService, "DeviceLocalRpc.UploadLogs", feedbackId, rpcCleanup)
			})

			if err != nil {
				self.log.Infof("Failed to upload logs: %v", err)
				return false
			}
			self.log.Infof("Logs uploaded successfully")
			return true
		}()
		logsUploaded = success
	}()

	if !logsUploaded {
		self.log.Infof("Failed to upload logs")
		return fmt.Errorf("Failed to upload logs")
	}

	return nil
}

// Takes the upload asked for under requestId out of the pending ones, nil when
// its callback has been called already.
func (self *DeviceRemote) takePendingUploadLogs(requestId connect.Id) *pendingUploadLogs {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	pending, ok := self.requestIdPendingUploadLogs[requestId]
	if !ok {
		return nil
	}
	delete(self.requestIdPendingUploadLogs, requestId)
	return pending
}

// The device process's report of an upload asked for with a callback.
func (self *DeviceRemote) uploadLogsResult(result *DeviceRemoteUploadLogsResult) {
	pending := self.takePendingUploadLogs(result.RequestId)
	if pending == nil {
		return
	}
	pending.callback.Result(result.uploadLogsResult())
}

// Ends the uploads that the rpc generation `service` carried: their reports
// cannot come back once it is gone. Each callback runs on its own goroutine, so
// none holds up the reconnect.
func (self *DeviceRemote) endPendingUploadLogs(service *rpcClient) {
	endedPendingUploadLogs := []*pendingUploadLogs{}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for requestId, pending := range self.requestIdPendingUploadLogs {
			if pending.service == service {
				endedPendingUploadLogs = append(endedPendingUploadLogs, pending)
				delete(self.requestIdPendingUploadLogs, requestId)
			}
		}
	}()
	for _, pending := range endedPendingUploadLogs {
		go connect.HandleError(func() {
			pending.callback.Result(nil, errUploadLogsRpcClosed)
		})
	}
}

func (self *DeviceRemote) DiagnosticManifestJson() string {
	if self.settings.DisableHostedIncompatible {
		// a hosted device has none to answer
		return buildDiagnosticManifestJson(diagnosticManifestInput{
			SdkVersion:      Version,
			DeviceAvailable: false,
		})
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.service == nil {
		// the tunnel is not running: the app still exports, with the
		// device-side fields marked absent rather than reported as false
		return buildDiagnosticManifestJson(diagnosticManifestInput{
			SdkVersion:      Version,
			DeviceAvailable: false,
		})
	}

	manifestJson, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (string, error) {
		return rpcCallNoArg[string](rpcService, "DeviceLocalRpc.DiagnosticManifestJson", rpcCleanup)
	})
	if err != nil {
		return buildDiagnosticManifestJson(diagnosticManifestInput{
			SdkVersion:      Version,
			DeviceAvailable: false,
		})
	}
	return manifestJson
}

// FlushGlog flushes both processes' glog: this one directly, and the device
// process over the rpc.
//
// The exporting process is the app, and the log files it is about to zip up
// are written by the extension, which is where the interesting lines are. A
// failure here is deliberately not reported: a bundle missing its last few
// seconds is still worth exporting, and losing the rpc must not fail the
// export.
func (self *DeviceRemote) FlushGlog() {
	FlushGlog()
	if self.hostedIncompatibleGuarded("FlushGlog") {
		return
	}

	// after the writes made before it, so their lines are in the logs too
	// (device_remote_write_queue.go)
	defer self.lockCommandAfterWrites()()

	if self.service == nil {
		// the tunnel is not running, so the extension has nothing buffered
		// that this export could be missing
		return
	}

	deviceRemoteRpcVoid(self, func(rpcService *rpcClient, rpcCleanup func()) error {
		return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.FlushGlog", RpcNoArg(0), rpcCleanup)
	})
}

// SetLogVerbosity sets both processes' glog verbosity: this one directly, and
// the device process over the rpc -- or, when the rpc cannot carry it now, on
// the next sync.
//
// Both, because the app is where the level is chosen and displayed, and the
// extension is where the logs that justify raising it are produced. Setting
// only the app's would leave the user looking at a "verbose" switch that
// changes nothing in the logs they go on to upload.
//
// Persisting is NOT how the level reaches the device process. On ios the two
// processes keep separate local states -- each one's storage path is its own
// Documents container (see LocalState.SetLogVerbosity) -- so a level written
// here is only ever read back here. The queued state is the crossing: the
// user's normal order is to raise the level while disconnected and then
// connect, which is exactly the case where there is no service to call, so
// SetLogVerbosity follows SetRouteLocal and leaves the value in
// DeviceRemoteState for the next sync request to carry. Without that, the
// tunnel the user is about to start comes up at 0 and captures none of the
// session they raised the level for.
//
// The level is also persisted on every call, in this process's own local
// state, so an app relaunch reports the level the user chose rather than the 0
// initGlog reset it to -- and the constructor re-queues it, because the
// extension's copy is a separate file that a fresh install or a cleared
// extension container may not have.
//
// The hosted guard covers the crossing only. Raising and recording this
// process's own level is not the hosted device's business either way: what a
// hosted device must never take is a level from one tenant, because its
// process is shared with unrelated ones and the flag is process-global.
//
// The rpc tolerates a missing method so a device peer from an older build
// refuses the call without the session being torn down; the app process is
// still raised either way.
func (self *DeviceRemote) SetLogVerbosity(level int) {
	if err := SetLogVerbosity(level); err != nil {
		self.log.Infof("[dr]set log verbosity %d err = %s", level, err)
	}

	// this process's own record, for its own restart. Before the hosted guard,
	// and for the same reason the raise above is not guarded: this local state
	// is THIS process's container -- on the hosted path a platform client, one
	// per user -- and writing it changes nothing in the device's process
	self.persistLogVerbosity(level)

	if self.hostedIncompatibleGuarded("SetLogVerbosity") {
		// the device side guards this too -- do not spend an rpc, or queue a
		// value, on a call it is going to ignore
		return
	}

	clamped := clampLogVerbosity(level)

	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"LogVerbosity",
		func() bool {
			self.state.LogVerbosity.Set(clamped)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetLogVerbosity", clamped, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				// nothing is left to replay, and an older queued level must not
				// outlive the newer one the device just took
				self.state.LogVerbosity.Unset()
			}
			// else the device did not take the call (the tunnel is down, an
			// older peer without the method, or a dead rpc). It stays queued:
			// the next sync request carries it, and the device applies and
			// persists it in ITS process
			return nil
		},
	)
}

// persistLogVerbosity records the level in THIS process's local state, so an
// app relaunch comes back up at it (see `applyPersistedLogVerbosity`).
//
// This is not a handoff to the device process. On ios that process reads a
// different file in a different container, and gets the level over the rpc --
// see SetLogVerbosity.
func (self *DeviceRemote) persistLogVerbosity(level int) {
	if asyncLocalState := self.networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		asyncLocalState.serialAsync(func() error {
			return asyncLocalState.GetLocalState().SetLogVerbosity(level)
		})
	}
}

// GetLogVerbosity returns the verbosity THIS process is logging at.
//
// Deliberately not an rpc round trip. SetLogVerbosity sets both processes
// together, so the local answer is the level that was chosen, and it stays
// answerable while the tunnel is down -- when a UI most needs to show what it
// will be capturing at. A value call over the rpc would also have to tear the
// session down against a peer that lacks the method, since only the void call
// has an allow-missing variant.
func (self *DeviceRemote) GetLogVerbosity() int {
	return GetLogVerbosity()
}

// SetControlIpFamilyPolicy sets both processes' control-plane address family
// policy: this one directly, and the device process's over the rpc.
//
// Both, because both dial the control plane. This process makes the api calls
// while the tunnel is down -- including the login a user with a stuck family
// is wedged on -- and on ios the device process is the network extension,
// which makes them while the tunnel is up, out of its own connect state that
// this process cannot write.
//
// The policy is also persisted on every call, in this process's own local
// state, so an app relaunch dials under the policy the user chose before any
// device exists -- and the constructor re-queues it, because the extension's
// copy is a separate file that a fresh install or a cleared extension
// container may not have.
//
// The hosted guard covers the crossing only, matching SetLogVerbosity: a
// hosted device's process is shared with unrelated tenants and its dialing is
// not this client's to force, while this process's own policy is its own.
//
// The rpc tolerates a missing method so a device peer from an older build
// refuses the call without the session being torn down; the app process is
// still set either way.
func (self *DeviceRemote) SetControlIpFamilyPolicy(policy int) {
	clamped := clampIpFamilyPolicy(policy)

	SetControlIpFamilyPolicy(clamped)

	// this process's own record, for its own restart. Before the hosted guard,
	// and for the same reason the set above is not guarded: this local state
	// is THIS process's container -- on the hosted path a platform client, one
	// per user -- and writing it changes nothing in the device's process
	self.persistControlIpFamilyPolicy(clamped)

	if self.hostedIncompatibleGuarded("SetControlIpFamilyPolicy") {
		// the device side guards this too -- do not spend an rpc, or queue a
		// value, on a call it is going to ignore
		return
	}

	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ControlIpFamilyPolicy",
		func() bool {
			self.state.ControlIpFamilyPolicy.Set(clamped)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetControlIpFamilyPolicy", clamped, rpcCleanup)
		},
		func(err error) func() {
			if err == nil {
				// nothing is left to replay, and an older queued policy must not
				// outlive the newer one the device just took
				self.state.ControlIpFamilyPolicy.Unset()
			}
			// else the device did not take the call (the tunnel is down, an
			// older peer without the method, or a dead rpc). It stays queued:
			// the next sync request carries it, and the device applies and
			// persists it in ITS process
			return nil
		},
	)
}

// persistControlIpFamilyPolicy records the policy in THIS process's local
// state, so an app relaunch dials under it from the first api call (see
// `applyPersistedControlIpFamilyPolicy`).
//
// This is not a handoff to the device process. On ios that process reads a
// different file in a different container, and gets the policy over the rpc --
// see SetControlIpFamilyPolicy.
func (self *DeviceRemote) persistControlIpFamilyPolicy(policy int) {
	if asyncLocalState := self.networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		asyncLocalState.serialAsync(func() error {
			return asyncLocalState.GetLocalState().SetControlIpFamilyPolicy(policy)
		})
	}
}

// GetControlIpFamilyPolicy returns the policy THIS process is dialing the
// control plane under.
//
// Deliberately not an rpc round trip, for the same reasons as
// GetLogVerbosity: SetControlIpFamilyPolicy sets both processes together, so
// the local answer is the policy that was chosen, and it stays answerable
// while the tunnel is down -- which is exactly when a user is in the developer
// menu forcing a family. A value call over the rpc would also have to tear the
// session down against a peer that lacks the method, since only the void call
// has an allow-missing variant.
func (self *DeviceRemote) GetControlIpFamilyPolicy() int {
	return GetControlIpFamilyPolicy()
}

// GetControlIpFamilyStatus describes any family the DIALING process has
// demoted, and is empty when there is none.
//
// The one member of this pair that IS an rpc round trip, and the departure is
// the whole reason the method exists. GetControlIpFamilyPolicy can answer
// locally because SetControlIpFamilyPolicy sets both processes together, so
// the two agree by construction. A demotion is not set, it is LEARNED, in
// whichever process made the dial that failed -- on ios the network extension
// whenever the tunnel is up, which is the regime the heuristic actually fires
// in. Answering that from this process's ledger would report an empty string
// while a demotion was in force, which is the state the detail line exists to
// distinguish from Auto.
//
// The fallback is this process's own status rather than a cached last-known
// value. With no service the tunnel is down and THIS process is the one
// dialing, so its ledger is the correct answer, not a stale one; and a
// demotion expires on a timer, so a cached string would be wrong in the
// direction that matters -- reporting a narrowing that is no longer in force.
func (self *DeviceRemote) GetControlIpFamilyStatus() string {
	if self.settings.DisableHostedIncompatible {
		// a hosted device has none to answer
		return GetControlIpFamilyStatus()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if status, ok := deviceRemoteNoArgGetterAnswerWithLock[string](self, "DeviceLocalRpc.GetControlIpFamilyStatus", nil, nil); ok {
		return status
	}
	return GetControlIpFamilyStatus()
}

// *important rpc note* gob encoding cannot encode fields that are not exported
// so our usual gomobile types that have private fields cannot be properly sent via rpc
// for rpc we redefine these gomobile types so that they can be gob encoded

// *important type note*
// all of the types below here should *not* be exported by gomobile
// we use a made-up annotation gomobile:noexport to try to document this
// however, the types must be exported for net.rpc to work
// this leads to some unfortunate gomobile warnings currently
//
//gomobile:noexport is the type-level equivalent of the gomobile:noexport
// marker used elsewhere in the package, and it stands in for it here: gobind
// does emit classes for these types and silently drops ~123 fields across
// them (connect.Id, []string, netip.Addr, time.Duration, deviceRemoteValue[T],
// slices of structs). None of that is a bug — nothing below is meant to reach
// an app — so the omissions are deliberate and are not marked field by field.

// *important* argument and return values from rpc fucntios CANNOT be nil
// this is a limitation in net.rpc

//gomobile:noexport
type DeviceRemoteDestination struct {
	Location *DeviceRemoteConnectLocation
	Specs    []*ProviderSpec
	// ProvideMode ProvideMode
}

//gomobile:noexport
type deviceRemoteValue[T any] struct {
	Value T
	IsSet bool
}

func (self *deviceRemoteValue[T]) Set(value T) {
	self.Value = value
	self.IsSet = true
}

func (self *deviceRemoteValue[T]) Unset() {
	var empty T
	self.Value = empty
	self.IsSet = false
}

func (self *deviceRemoteValue[T]) Get(defaultValue T) T {
	if self.IsSet {
		return self.Value
	} else {
		return defaultValue
	}
}

func (self *deviceRemoteValue[T]) Merge(update deviceRemoteValue[T]) {
	if update.IsSet {
		self.Value = update.Value
		self.IsSet = true
	}
}

//gomobile:noexport
type DeviceRemoteAddress struct {
	Ip   netip.Addr
	Port int
}

func parseDeviceRemoteAddress(hostPort string) (*DeviceRemoteAddress, error) {
	host, portStr, err := net.SplitHostPort(hostPort)
	if err != nil {
		return nil, err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, err
	}
	return &DeviceRemoteAddress{
		Ip:   ip,
		Port: port,
	}, nil
}

func requireRemoteAddress(hostPort string) *DeviceRemoteAddress {
	address, err := parseDeviceRemoteAddress(hostPort)
	if err != nil {
		panic(err)
	}
	return address
}

func (self *DeviceRemoteAddress) HostPort() string {
	return net.JoinHostPort(self.Ip.String(), strconv.Itoa(self.Port))
}

//gomobile:noexport
type DeviceRemoteOfflineChangeEvent struct {
	Offline                  bool
	VpnInterfaceWhileOffline bool
}

//gomobile:noexport
type DeviceRemoteConnectLocationChangeEvent struct {
	Location *DeviceRemoteConnectLocation
}

//gomobile:noexport
type DeviceRemoteContractStatus struct {
	ContractStatus *ContractStatus
}

//gomobile:noexport
type DeviceRemoteWindowStatus struct {
	WindowStatus *WindowStatus
}

//gomobile:noexport
type DeviceRemoteExtenderStatus struct {
	ExtenderStatus *ExtenderStatusRpc
}

// The reply of DeviceLocalRpc.GetExtenderStats. A wrapper rather than the bare
// pointer because gob cannot encode a nil reply, and nil is the answer of a
// device with no running role (O2); the same reason DeviceRemotePacketStats
// wraps its PacketStatsRpc. ExtenderStats is plain int64 fields, so it crosses
// as it stands, guarded by TestRpcGobExtenderStatsComplete.
//
//gomobile:noexport
type DeviceRemoteExtenderStats struct {
	ExtenderStats *ExtenderStats
}

// ExtenderStatusRpc is the explicit gob mirror of ExtenderStatus (K5). The
// bound form carries an `*ExtenderInfoList`, whose backing slice is
// unexported, so the list is flattened here; every other field is a plain
// value and is carried as it stands.
//
//gomobile:noexport
type ExtenderStatusRpc struct {
	Role                 string
	FeedConnected        bool
	FeedIp               string
	GossipConnected      bool
	GossipPeerCount      int
	GossipState          string
	EventCountLastMinute int
	KnownCount           int
	ActiveCount          int
	ReserveCount         int
	WarningCount         int
	HoldCount            int
	LastSampleTime       int64
	LastError            string
	Extenders            []*ExtenderInfo
	// the gated preference (EXTENDER-UPDATE2 §1.1); an older peer leaves
	// them zero, which reads as the preference off
	GatedPreference       bool
	GatedMode             string
	GatedFallbackReason   string
	GatedUsableCount      int
	GatedReleaseOutcome   string
	GatedRecordExpireTime int64
	// always use extenders (EXTENDER-ALWAYS.md); an older peer leaves them
	// false, which reads as the setting off
	AlwaysUseExtenders  bool
	NoExtenderReachable bool
}

func newExtenderStatusRpc(status *ExtenderStatus) *ExtenderStatusRpc {
	if status == nil {
		return nil
	}
	extenderStatusRpc := &ExtenderStatusRpc{
		Role:                 status.Role,
		FeedConnected:        status.FeedConnected,
		FeedIp:               status.FeedIp,
		GossipConnected:      status.GossipConnected,
		GossipPeerCount:      status.GossipPeerCount,
		GossipState:          status.GossipState,
		EventCountLastMinute: status.EventCountLastMinute,
		KnownCount:           status.KnownCount,
		ActiveCount:          status.ActiveCount,
		ReserveCount:         status.ReserveCount,
		WarningCount:         status.WarningCount,
		HoldCount:            status.HoldCount,
		LastSampleTime:       status.LastSampleTime,
		LastError:            status.LastError,

		GatedPreference:       status.GatedPreference,
		GatedMode:             status.GatedMode,
		GatedFallbackReason:   status.GatedFallbackReason,
		GatedUsableCount:      status.GatedUsableCount,
		GatedReleaseOutcome:   status.GatedReleaseOutcome,
		GatedRecordExpireTime: status.GatedRecordExpireTime,

		AlwaysUseExtenders:  status.AlwaysUseExtenders,
		NoExtenderReachable: status.NoExtenderReachable,
	}
	if status.Extenders != nil {
		for _, extenderInfo := range status.Extenders.getAll() {
			if extenderInfo == nil {
				continue
			}
			copyExtenderInfo := *extenderInfo
			extenderStatusRpc.Extenders = append(extenderStatusRpc.Extenders, &copyExtenderInfo)
		}
	}
	return extenderStatusRpc
}

// A nil mirror reads as the empty status rather than nil, so every caller of
// the getter and the listener gets a value it can render.
func (self *ExtenderStatusRpc) toExtenderStatus() *ExtenderStatus {
	if self == nil {
		return emptyExtenderStatus()
	}
	status := &ExtenderStatus{
		Role:                 self.Role,
		FeedConnected:        self.FeedConnected,
		FeedIp:               self.FeedIp,
		GossipConnected:      self.GossipConnected,
		GossipPeerCount:      self.GossipPeerCount,
		GossipState:          self.GossipState,
		EventCountLastMinute: self.EventCountLastMinute,
		KnownCount:           self.KnownCount,
		ActiveCount:          self.ActiveCount,
		ReserveCount:         self.ReserveCount,
		WarningCount:         self.WarningCount,
		HoldCount:            self.HoldCount,
		LastSampleTime:       self.LastSampleTime,
		LastError:            self.LastError,
		Extenders:            NewExtenderInfoList(),

		GatedPreference:       self.GatedPreference,
		GatedMode:             self.GatedMode,
		GatedFallbackReason:   self.GatedFallbackReason,
		GatedUsableCount:      self.GatedUsableCount,
		GatedReleaseOutcome:   self.GatedReleaseOutcome,
		GatedRecordExpireTime: self.GatedRecordExpireTime,

		AlwaysUseExtenders:  self.AlwaysUseExtenders,
		NoExtenderReachable: self.NoExtenderReachable,
	}
	for _, extenderInfo := range self.Extenders {
		if extenderInfo == nil {
			continue
		}
		copyExtenderInfo := *extenderInfo
		status.Extenders.Add(&copyExtenderInfo)
	}
	return status
}

//gomobile:noexport
type DevicePerformanceProfile struct {
	PerformanceProfile *PerformanceProfile
}

// The exit filter status as it crosses the device rpc (device_local_advanced.go).
type DeviceRemoteExitFilterStatus struct {
	ExitFilterStatus string
}

// The unique exit's rotation state as it crosses the device rpc
// (device_local_unique_exit_rotation.go).
type DeviceRemoteUniqueIpRotationState struct {
	UniqueIpRotationState string
}

// DeviceRemoteState is the state a DeviceRemote replays to the device process
// on the next sync, for calls the rpc could not carry when they were made.
//
// LogVerbosity is worth calling out here rather than in the field list, which
// gofmt keeps as one aligned run: on ios the device process is the network
// extension, whose glog state and whose persisted copy of the level are both
// its own, so the queued value is the only thing that carries a newly chosen
// level across. See `DeviceRemote.SetLogVerbosity`.
//
//gomobile:noexport
type DeviceRemoteState struct {
	// thick state + last known state

	CanShowRatingDialog   deviceRemoteValue[bool]
	CanPromptIntroFunnel  deviceRemoteValue[bool]
	ProvideControlMode    deviceRemoteValue[ProvideControlMode]
	CanRefer              deviceRemoteValue[bool]
	AllowForeground       deviceRemoteValue[bool]
	RouteLocal            deviceRemoteValue[bool]
	LogVerbosity          deviceRemoteValue[int]
	ControlIpFamilyPolicy deviceRemoteValue[int]
	BlockerEnabled        deviceRemoteValue[bool]
	InitProvideSecretKeys deviceRemoteValue[bool]
	LoadProvideSecretKeys deviceRemoteValue[[]*ProvideSecretKey]
	ProvideMode           deviceRemoteValue[ProvideMode]        // auto, always, never
	ProvideNetworkMode    deviceRemoteValue[ProvideNetworkMode] // wifi or cellular + wifi
	// the provider extender setting, stored independently of the provide mode
	// (N4) and queued while the device process cannot be reached (N2)
	ProvideExtender deviceRemoteValue[bool]
	// the lag.dev measurements setting (lag.dev/PLAN.md C4), stored beside the
	// provider extender setting and queued as it is
	MeasurementsEnabled deviceRemoteValue[bool]
	// the router port mapping setting (connect EXTENDER.md S10), stored beside
	// the provider extender setting and queued as it is
	ProvideExtenderPortMapping deviceRemoteValue[bool]
	// always use extenders (EXTENDER-ALWAYS.md), a device catalog preference
	// queued and replayed as the ad blocker setting is
	AlwaysUseExtenders deviceRemoteValue[bool]
	// the owner's share limits (provide_share.go), queued as the provider
	// extender setting is
	ProvideShareLimits deviceRemoteValue[*ProvideShareLimits]
	// the owner's hotspot proxy choice (hotspot_proxy.go), queued as the share
	// limits are
	HotspotProxyEnabled deviceRemoteValue[bool]
	// the hotspot proxy's notify on join setting (hotspot_proxy_devices.go),
	// queued as the proxy's choice is
	HotspotProxyNotifyOnJoin deviceRemoteValue[bool]
	// the id of a reset of the extender state (EXTENDER.md E7) queued for the
	// device process, a one-shot command applied during sync; a newer reset
	// replaces an older one, which it covers
	ExtenderReset            deviceRemoteValue[string]
	ProvidePaused            deviceRemoteValue[bool]
	Offline                  deviceRemoteValue[bool]
	VpnInterfaceWhileOffline deviceRemoteValue[bool]
	RemoveDestination        deviceRemoteValue[bool]
	Destination              deviceRemoteValue[*DeviceRemoteDestination]
	PerformanceProfile       deviceRemoteValue[*PerformanceProfile]

	/**
	 * Location used to connect on init
	 * if a user connects to a location, and relaunches the app, it will reconnect to this location
	 */
	Location deviceRemoteValue[*DeviceRemoteConnectLocation]

	/**
	 * Default location used to persist location
	 * if a user selects a location, connects, then disconnects, this should be persisted
	 */
	DefaultLocation                 deviceRemoteValue[*DeviceRemoteConnectLocation]
	Shuffle                         deviceRemoteValue[bool]
	ResetEgressSecurityPolicyStats  deviceRemoteValue[bool]
	ResetIngressSecurityPolicyStats deviceRemoteValue[bool]
	TunnelStarted                   deviceRemoteValue[bool]
	// the full overrides list is one synced value.
	// add/remove/set on the remote all funnel through it
	BlockActionOverrides      deviceRemoteValue[[]*BlockActionOverrideRpc]
	DnsResolverSettings       deviceRemoteValue[*DnsResolverSettingsRpc]
	TransportSettings         deviceRemoteValue[*TransportSettingsRpc]
	ProviderTransportSettings deviceRemoteValue[*TransportSettingsRpc]
	TransportStatus           deviceRemoteValue[*TransportStatusRpc]
	ProviderTransportStatus   deviceRemoteValue[*TransportStatusRpc]
	// the runtime reliability settings override. Unlike the fields above this
	// is runtime-only state on the local (nothing persists it), so the remote
	// keeps it queued across syncs and re-applies it on every reconnect and
	// extension restart. See `DeviceRemote.SetReliabilitySettings`.
	//
	// a nil value never means "an all-zero override" -- zero settings are
	// never synthesized on this path. Its meaning depends on the direction:
	// in a sync REQUEST (the remote's queued state) IsSet with nil queues a
	// reset, clearing the override; in a sync RESPONSE (the local's current
	// state) nil means the local has no multi client, so nothing is in force.
	// Nothing copies response state into request state, which is what keeps
	// the two readings from colliding.
	ReliabilitySettings deviceRemoteValue[*ReliabilitySettings]
	// the app's ingress dns: its connection region and bootstrap DoH servers,
	// for the device's own copy of the network space. Request only, and kept
	// queued across syncs like the reliability override: the device applies it
	// in place and persists nothing, and applying the values it already has is
	// a no-op (device_remote_ingress_dns.go). A device that predates the field
	// ignores it.
	IngressDns deviceRemoteValue[*DeviceRemoteIngressDns]
	// whether Optimize runs start by themselves, which the device keeps for its
	// life only: kept queued across syncs too (DeviceRemote.SetAutomaticOptimize)
	AutomaticOptimize deviceRemoteValue[bool]

	// only last known state

	ConnectEnabled deviceRemoteValue[bool]
	ProvideEnabled deviceRemoteValue[bool]

	EgressSecurityPolicyStats  deviceRemoteValue[connect.SecurityPolicyStats]
	IngressSecurityPolicyStats deviceRemoteValue[connect.SecurityPolicyStats]

	ContractStatus deviceRemoteValue[*ContractStatus]
	WindowStatus   deviceRemoteValue[*WindowStatus]

	// RefreshToken deviceRemoteValue[int]
}

// Reapplies values that were queued after an older snapshot. Independent
// updates win field by field. RemoveDestination, Destination, and Location
// encode one destination command, so any newer command replaces that union as
// a whole instead of retaining a sibling from the older request.
func (self *DeviceRemoteState) Merge(update *DeviceRemoteState) {
	self.CanShowRatingDialog.Merge(update.CanShowRatingDialog)
	self.CanPromptIntroFunnel.Merge(update.CanPromptIntroFunnel)
	self.ProvideControlMode.Merge(update.ProvideControlMode)
	self.CanRefer.Merge(update.CanRefer)
	self.AllowForeground.Merge(update.AllowForeground)
	self.RouteLocal.Merge(update.RouteLocal)
	self.LogVerbosity.Merge(update.LogVerbosity)
	self.ControlIpFamilyPolicy.Merge(update.ControlIpFamilyPolicy)
	self.BlockerEnabled.Merge(update.BlockerEnabled)
	self.InitProvideSecretKeys.Merge(update.InitProvideSecretKeys)
	self.LoadProvideSecretKeys.Merge(update.LoadProvideSecretKeys)
	self.ProvideMode.Merge(update.ProvideMode)
	self.ProvideNetworkMode.Merge(update.ProvideNetworkMode)
	self.ProvideExtender.Merge(update.ProvideExtender)
	self.MeasurementsEnabled.Merge(update.MeasurementsEnabled)
	self.ProvideExtenderPortMapping.Merge(update.ProvideExtenderPortMapping)
	self.AlwaysUseExtenders.Merge(update.AlwaysUseExtenders)
	self.ProvideShareLimits.Merge(update.ProvideShareLimits)
	self.HotspotProxyEnabled.Merge(update.HotspotProxyEnabled)
	self.HotspotProxyNotifyOnJoin.Merge(update.HotspotProxyNotifyOnJoin)
	self.ExtenderReset.Merge(update.ExtenderReset)
	self.ProvidePaused.Merge(update.ProvidePaused)
	self.Offline.Merge(update.Offline)
	self.VpnInterfaceWhileOffline.Merge(update.VpnInterfaceWhileOffline)
	if update.RemoveDestination.IsSet || update.Destination.IsSet || update.Location.IsSet {
		self.RemoveDestination = update.RemoveDestination
		self.Destination = update.Destination
		self.Location = update.Location
	}
	self.PerformanceProfile.Merge(update.PerformanceProfile)
	self.DefaultLocation.Merge(update.DefaultLocation)
	self.Shuffle.Merge(update.Shuffle)
	self.ResetEgressSecurityPolicyStats.Merge(update.ResetEgressSecurityPolicyStats)
	self.ResetIngressSecurityPolicyStats.Merge(update.ResetIngressSecurityPolicyStats)
	self.TunnelStarted.Merge(update.TunnelStarted)
	self.BlockActionOverrides.Merge(update.BlockActionOverrides)
	self.DnsResolverSettings.Merge(update.DnsResolverSettings)
	self.TransportSettings.Merge(update.TransportSettings)
	self.ProviderTransportSettings.Merge(update.ProviderTransportSettings)
	self.TransportStatus.Merge(update.TransportStatus)
	self.ProviderTransportStatus.Merge(update.ProviderTransportStatus)
	self.ReliabilitySettings.Merge(update.ReliabilitySettings)
	self.IngressDns.Merge(update.IngressDns)
	self.AutomaticOptimize.Merge(update.AutomaticOptimize)
	self.ConnectEnabled.Merge(update.ConnectEnabled)
	self.ProvideEnabled.Merge(update.ProvideEnabled)
	self.EgressSecurityPolicyStats.Merge(update.EgressSecurityPolicyStats)
	self.IngressSecurityPolicyStats.Merge(update.IngressSecurityPolicyStats)
	self.ContractStatus.Merge(update.ContractStatus)
	self.WindowStatus.Merge(update.WindowStatus)
}

// Reports queued request state, including a reliability reset. A successfully
// applied non-nil reliability override, and the app's ingress dns, are
// preserved only after this check, so they do not create an endless resync
// loop.
func (self *DeviceRemoteState) hasPendingSyncState() bool {
	return self.CanShowRatingDialog.IsSet ||
		self.CanPromptIntroFunnel.IsSet ||
		self.ProvideControlMode.IsSet ||
		self.CanRefer.IsSet ||
		self.AllowForeground.IsSet ||
		self.RouteLocal.IsSet ||
		self.LogVerbosity.IsSet ||
		self.ControlIpFamilyPolicy.IsSet ||
		self.BlockerEnabled.IsSet ||
		self.InitProvideSecretKeys.IsSet ||
		self.LoadProvideSecretKeys.IsSet ||
		self.ProvideMode.IsSet ||
		self.ProvideNetworkMode.IsSet ||
		self.ProvideExtender.IsSet ||
		self.MeasurementsEnabled.IsSet ||
		self.ProvideExtenderPortMapping.IsSet ||
		self.AlwaysUseExtenders.IsSet ||
		self.ProvideShareLimits.IsSet ||
		self.HotspotProxyEnabled.IsSet ||
		self.HotspotProxyNotifyOnJoin.IsSet ||
		self.ExtenderReset.IsSet ||
		self.ProvidePaused.IsSet ||
		self.Offline.IsSet ||
		self.VpnInterfaceWhileOffline.IsSet ||
		self.RemoveDestination.IsSet ||
		self.Destination.IsSet ||
		self.PerformanceProfile.IsSet ||
		self.Location.IsSet ||
		self.DefaultLocation.IsSet ||
		self.Shuffle.IsSet ||
		self.ResetEgressSecurityPolicyStats.IsSet ||
		self.ResetIngressSecurityPolicyStats.IsSet ||
		self.TunnelStarted.IsSet ||
		self.BlockActionOverrides.IsSet ||
		self.DnsResolverSettings.IsSet ||
		self.TransportSettings.IsSet ||
		self.ProviderTransportSettings.IsSet ||
		self.ReliabilitySettings.IsSet ||
		self.IngressDns.IsSet ||
		self.AutomaticOptimize.IsSet
}

/*
func (self *DeviceRemoteState) Unset() {
	self.CanShowRatingDialog.Unset()
	self.CanPromptIntroFunnel.Unset()
	self.ProvideControlMode.Unset()
	self.CanRefer.Unset()
	self.RouteLocal.Unset()
	self.BlockerEnabled.Unset()
	self.InitProvideSecretKeys.Unset()
	self.LoadProvideSecretKeys.Unset()
	self.ProvideMode.Unset()
	self.ProvideNetworkMode.Unset()
	self.ProvidePaused.Unset()
	self.Offline.Unset()
	self.VpnInterfaceWhileOffline.Unset()
	self.RemoveDestination.Unset()
	self.Destination.Unset()
	self.PerformanceProfile.Unset()
	self.Location.Unset()
	self.DefaultLocation.Unset()
	self.Shuffle.Unset()
	self.ResetEgressSecurityPolicyStats.Unset()
	self.ResetIngressSecurityPolicyStats.Unset()
	self.TunnelStarted.Unset()
	self.AllowForeground.Unset()

	self.ConnectEnabled.Unset()
	self.ProvideEnabled.Unset()
	self.EgressSecurityPolicyStats.Unset()
	self.IngressSecurityPolicyStats.Unset()
	self.ContractStatus.Unset()
	self.WindowStatus.Unset()

	// self.RefreshToken.Unset()
}
*/

/*
func (self *DeviceRemoteState) Merge(update *DeviceRemoteState) {
	self.CanShowRatingDialog.Merge(update.CanShowRatingDialog)
	self.CanPromptIntroFunnel.Merge(update.CanPromptIntroFunnel)
	self.ProvideControlMode.Merge(update.ProvideControlMode)
	self.AllowForeground.Merge(update.AllowForeground)
	self.CanRefer.Merge(update.CanRefer)
	self.RouteLocal.Merge(update.RouteLocal)
	self.BlockerEnabled.Merge(update.BlockerEnabled)
	self.InitProvideSecretKeys.Merge(update.InitProvideSecretKeys)
	self.LoadProvideSecretKeys.Merge(update.LoadProvideSecretKeys)
	self.ProvideMode.Merge(update.ProvideMode)
	self.ProvideNetworkMode.Merge(update.ProvideNetworkMode)
	self.ProvidePaused.Merge(update.ProvidePaused)
	self.Offline.Merge(update.Offline)
	self.VpnInterfaceWhileOffline.Merge(update.VpnInterfaceWhileOffline)
	self.RemoveDestination.Merge(update.RemoveDestination)
	self.Destination.Merge(update.Destination)
	self.PerformanceProfile.Merge(update.PerformanceProfile)
	self.Location.Merge(update.Location)
	self.Shuffle.Merge(update.Shuffle)
	self.ResetEgressSecurityPolicyStats.Merge(update.ResetEgressSecurityPolicyStats)
	self.ResetIngressSecurityPolicyStats.Merge(update.ResetIngressSecurityPolicyStats)
	self.TunnelStarted.Merge(update.TunnelStarted)

	self.ConnectEnabled.Merge(update.ConnectEnabled)
	self.ProvideEnabled.Merge(update.ProvideEnabled)
	self.EgressSecurityPolicyStats.Merge(update.EgressSecurityPolicyStats)
	self.IngressSecurityPolicyStats.Merge(update.IngressSecurityPolicyStats)
	self.ContractStatus.Merge(update.ContractStatus)
	self.WindowStatus.Merge(update.WindowStatus)

	// self.RefreshToken.Merge(update.RefreshToken)
}
*/

// DeviceRpcVersion is the wire-compatibility version of the device rpc gob
// structs. It is NOT the release/SDK version (see `Version`) and must never be
// tied to it: on the hosted/web path the two halves deploy on completely
// independent schedules — the browser runs DeviceRemote out of a cached
// sdk.wasm while DeviceLocal runs server side and redeploys continuously — so
// gating on the release version would reject every remote after every server
// deploy.
//
// BUMP ONLY when the gob wire shape changes INCOMPATIBLY:
//   - a field is renamed (gob matches by name, so the renamed field silently
//     decodes as its zero value: a feature dies with no error anywhere)
//   - a field's type changes (gob errors at decode)
//   - a field's MEANING changes while its name and type stay the same (gob
//     cannot see this at all)
//
// Adding or removing an optional field is tolerated by gob and normally does
// NOT require a bump. A new field that represents required settable state does:
// otherwise a new remote can report the setting as accepted while an old local
// silently ignores it. Version 2 establishes the transport-settings contract.
// Version 3 establishes the control-plane ip family contract: an old local
// decodes `DeviceRemoteState.ControlIpFamilyPolicy` as a zero it never reads,
// so the extension keeps dialing the family the user is stuck on while the
// developer menu reads the force back as applied.
//
// Version 3 also covers `DeviceLocalRpc.GetControlIpFamilyStatus`. That one is
// a VALUE call carrying state the caller acts on, and a local that lacks the
// method answers "rpc: can't find method", which the ordinary call turns into
// a torn down session. Adding a value method to an ALREADY SHIPPED version is
// therefore a bump, not the free addition an optional gob field would be --
// UNLESS the value is read-only and its absence degrades to a sensible default
// on its own, in which case `rpcCallNoArgAllowMissingMethod` keeps the session
// and the caller reads the default. `DeviceLocalRpc.GetExtenderStatus` is that
// case: an empty extender panel, not a misread setting. The provider extender
// setting is the gated exception that helper describes: a device process
// without it also lacks the status method, reports the role unsupported, and
// the app hides the row instead of reading the default.
//
// The block action window deltas are no bump either: the device calls
// `DeviceRemoteRpc.BlockActionWindowDeltaChanged` only on a remote whose sync
// asked for it (`DeviceRemoteSyncRequest.BlockActionWindowDeltas`), and sends
// any other remote the whole window as before. So are the dns lookup window
// deltas (`DeviceRemoteSyncRequest.DnsLookupWindowDeltas`,
// `DeviceRemoteRpc.DnsLookupWindowDeltaChanged`).
const DeviceRpcVersion = 3

//gomobile:noexport
type DeviceRemoteSyncRequest struct {
	// InstanceId is the device instance the remote expects to reach. Pairing is
	// by address, and an address can be reused (a stale process still bound to
	// the port, another app): the local rejects a sync from a remote built for
	// a different instance instead of silently applying its state and serving
	// its listeners. Zero skips the check (older remote).
	InstanceId connect.Id

	// RpcVersion is the device rpc wire version the remote was built against
	// (DeviceRpcVersion). The remote and the local are separately deployed
	// artifacts on the hosted path, and gob fails quietly across an
	// incompatible struct change (a renamed field decodes as zero), so the
	// local rejects a mismatched remote outright instead of half-applying a
	// misread state. Zero skips the check (older remote).
	RpcVersion int

	CanShowRatingDialogChangeListenerIds      []connect.Id
	CanPromptIntroFunnelChangeListenerIds     []connect.Id
	AllowForegroundChangeListenerIds          []connect.Id
	CanReferChangeListenerIds                 []connect.Id
	ProvideModeChangeListenerIds              []connect.Id
	ProvideChangeListenerIds                  []connect.Id
	ProvideControlModeChangeListenerIds       []connect.Id
	PerformanceProfileChangeListenerIds       []connect.Id
	ProviderIdentityChangeListenerIds         []connect.Id
	ProvidePausedChangeListenerIds            []connect.Id
	ProvideNetworkModeChangeListenerIds       []connect.Id
	OfflineChangeListenerIds                  []connect.Id
	VpnInterfaceWhileOfflineChangeListenerIds []connect.Id
	ConnectChangeListenerIds                  []connect.Id
	RouteLocalChangeListenerIds               []connect.Id
	BlockerEnabledChangeListenerIds           []connect.Id
	ConnectLocationChangeListenerIds          []connect.Id
	DefaultLocationChangeListenerIds          []connect.Id
	ProvideSecretKeysListenerIds              []connect.Id
	TunnelChangeListenerIds                   []connect.Id
	ContractStatusChangeListenerIds           []connect.Id
	WindowStatusChangeListenerIds             []connect.Id
	ExtenderStatusChangeListenerIds           []connect.Id
	ExtenderProvideStatusChangeListenerIds    []connect.Id
	ClientLimitStatusChangeListenerIds        []connect.Id
	// the remote's exit filter status listeners; a device that predates them
	// ignores the field
	ExitFilterStatusChangeListenerIds []connect.Id
	// the remote's Optimize status listeners; a device that predates them
	// ignores the field
	OptimizeStatusChangeListenerIds []connect.Id
	// the remote's rotation state listeners; a device that predates them
	// ignores the field
	UniqueIpRotationStateChangeListenerIds []connect.Id
	// the remote's provide share status listeners; a device that predates
	// the share limits ignores them, and the remote reads the getter
	ProvideShareStatusChangeListenerIds []connect.Id
	// the remote's hotspot proxy status listeners; a device that predates the
	// proxy ignores them, and the remote reads the getter
	HotspotProxyStatusChangeListenerIds []connect.Id
	// the remote's hotspot proxy devices and device event listeners; a
	// device that predates the devices ignores them, and the remote reads the
	// getter
	HotspotProxyDevicesChangeListenerIds []connect.Id
	HotspotProxyDeviceEventListenerIds   []connect.Id
	// the remote's post-quantum notice listeners; a device that predates the
	// notice ignores them, and the remote reads no notice
	PostQuantumUnavailableChangeListenerIds    []connect.Id
	TransportDelayChangeListenerIds            []connect.Id
	BlockActionWindowChangeListenerIds         []connect.Id
	DnsLookupWindowChangeListenerIds           []connect.Id
	BlockStatsChangeListenerIds                []connect.Id
	BlockActionOverridesChangeListenerIds      []connect.Id
	TransportSettingsChangeListenerIds         []connect.Id
	ProviderTransportSettingsChangeListenerIds []connect.Id
	PacketStatsChangeListenerIds               []connect.Id
	EgressContractStatsChangeListenerIds       []connect.Id
	EgressContractDetailsChangeListenerIds     []connect.Id
	IngressContractStatsChangeListenerIds      []connect.Id
	IngressContractDetailsChangeListenerIds    []connect.Id
	DnsResolverSettingsChangeListenerIds       []connect.Id
	DnsResolverStatusChangeListenerIds         []connect.Id
	NetworkPeersChangeListenerIds              []connect.Id
	// the bridge status mirror's listeners (device_sidecar_channel.go); a device that predates them ignores the field
	BridgeStatusChangeListenerIds []connect.Id
	WindowMonitorEventListenerIds map[connect.Id][]connect.Id
	State                         DeviceRemoteState

	ProviderPacketStatsChangeListenerIds            []connect.Id
	ProviderEgressContractStatsChangeListenerIds    []connect.Id
	ProviderEgressContractDetailsChangeListenerIds  []connect.Id
	ProviderIngressContractStatsChangeListenerIds   []connect.Id
	ProviderIngressContractDetailsChangeListenerIds []connect.Id

	// asks the device for its provider state in the sync reply and in a push
	// after every change, whatever listeners the remote's app holds
	// (DeviceRemoteProviderState). A browser-state remote asks, since its
	// getters read only what was synchronized. The provider contract details
	// then reach the remote's listeners through the state, so the device does
	// not register their listener ids row by row. A device that predates it
	// ignores it and answers no state.
	ProviderStateListener bool
	// the remote takes the block action window as changes to the window it
	// last took (DeviceRemoteRpc.BlockActionWindowDeltaChanged), so the device
	// sends what entered and left the window instead of all of it each epoch
	// (device_rpc_block_action_window.go). A device that predates it ignores
	// it and sends the whole window, which the remote takes as before.
	BlockActionWindowDeltas bool
	// the remote takes the dns lookup window as changes to the window it last
	// took (DeviceRemoteRpc.DnsLookupWindowDeltaChanged), as it takes the
	// block action window (device_rpc_dns_lookup_window.go). A device that
	// predates it ignores it and sends the whole window, which the remote
	// takes as before.
	DnsLookupWindowDeltas bool
	// the remote takes the body of an api answer in pieces
	// (DeviceRemoteRpc.HttpResponseChunk, device_rpc_http_chunk.go). A device
	// that predates it ignores it and sends the answer whole, which the remote
	// takes as before.
	HttpResponseChunks bool
}

//gomobile:noexport
type DeviceRemoteSyncResponse struct {
	Error string
	State DeviceRemoteState
	// DeviceGeneration identifies the hosted DeviceLocal instance; a change
	// across reconnects means the host recreated the device (see
	// deviceRpcSettings.DeviceGeneration).
	DeviceGeneration string
	// the device's provider state, when the request asked for it
	// (DeviceRemoteSyncRequest.ProviderStateListener). nil from a device that
	// does not push it.
	ProviderState *DeviceRemoteProviderState
}

//gomobile:noexport
type DeviceRemoteWindowListenerId struct {
	WindowId   connect.Id
	ListenerId connect.Id
}

//gomobile:noexport
type DeviceRemoteWindowMonitorEvent struct {
	WindowIds         map[connect.Id]bool
	WindowExpandEvent *connect.WindowExpandEvent
	ProviderEvents    map[connect.Id]*connect.ProviderEvent
	Reset             bool
}

//gomobile:noexport
type DeviceRemoteConnectLocation struct {
	ConnectLocation *DeviceRemoteConnectLocationValue
}

//gomobile:noexport
// type DeviceRemoteDefaultLocation struct {
// 	DefaultLocation *DeviceRemoteConnectLocationValue
// }

func newDeviceRemoteConnectLocation(connectLocation *ConnectLocation) *DeviceRemoteConnectLocation {
	deviceRemoteConnectLocation := &DeviceRemoteConnectLocation{}
	if connectLocation != nil {
		deviceRemoteConnectLocation.ConnectLocation = newDeviceRemoteConnectLocationValue(connectLocation)
	}
	return deviceRemoteConnectLocation
}

func newDeviceRemoteDefaultLocation(connectLocation *ConnectLocation) *DeviceRemoteConnectLocation {
	deviceRemoteConnectLocation := &DeviceRemoteConnectLocation{}
	if connectLocation != nil {

		deviceRemoteConnectLocation.ConnectLocation = newDeviceRemoteConnectLocationValue(connectLocation)
	}
	return deviceRemoteConnectLocation
}

func (self *DeviceRemoteConnectLocation) toConnectLocation() *ConnectLocation {
	if self.ConnectLocation == nil {
		return nil
	}
	return self.ConnectLocation.toConnectLocation()
}

//gomobile:noexport
type DeviceRemoteConnectLocationValue struct {
	ConnectLocationId *DeviceRemoteConnectLocationId
	Name              string

	ProviderCount int32
	Promoted      bool
	MatchDistance int32

	LocationType LocationType

	City        string
	Region      string
	Country     string
	CountryCode string

	CityLocationId    *connect.Id
	RegionLocationId  *connect.Id
	CountryLocationId *connect.Id

	Stable        bool
	StrongPrivacy bool

	// a trusted same-network peer destination; drives the multi client's
	// ProvideMode_Network allow-direct force (see DeviceLocal.SetDestination)
	NetworkPeer bool

	// the stayed-on exit's extender pin (EXTENDER.md K10); an optional field a
	// local without it drops, which `GetSupportsExtenderPin` gates
	ExtenderIp string

	// the excluded exit locations the connection avoids
	// (exit_location_exclusion.go); an optional field a local without it drops,
	// which then uses every provider
	ExcludeLocationIds []connect.Id
}

func newDeviceRemoteConnectLocationValue(connectLocation *ConnectLocation) *DeviceRemoteConnectLocationValue {
	deviceRemoteConnectLocationValue := &DeviceRemoteConnectLocationValue{
		Name: connectLocation.Name,

		ProviderCount: connectLocation.ProviderCount,
		Promoted:      connectLocation.Promoted,
		MatchDistance: connectLocation.MatchDistance,

		LocationType: connectLocation.LocationType,

		City:        connectLocation.City,
		Region:      connectLocation.Region,
		Country:     connectLocation.Country,
		CountryCode: connectLocation.CountryCode,

		Stable:        connectLocation.Stable,
		StrongPrivacy: connectLocation.StrongPrivacy,

		NetworkPeer: connectLocation.NetworkPeer,

		ExtenderIp: connectLocation.ExtenderIp,
	}
	if connectLocation.ConnectLocationId != nil {
		deviceRemoteConnectLocationValue.ConnectLocationId = newDeviceRemoteConnectLocationId(connectLocation.ConnectLocationId)
	}
	if connectLocation.ExcludeLocationIds != nil {
		excludeLocationIds := []connect.Id{}
		for _, id := range connectLocation.ExcludeLocationIds.getAll() {
			if id != nil {
				excludeLocationIds = append(excludeLocationIds, id.toConnectId())
			}
		}
		deviceRemoteConnectLocationValue.ExcludeLocationIds = excludeLocationIds
	}
	if connectLocation.CityLocationId != nil {
		id := connectLocation.CityLocationId.toConnectId()
		deviceRemoteConnectLocationValue.CityLocationId = &id
	}
	if connectLocation.RegionLocationId != nil {
		id := connectLocation.RegionLocationId.toConnectId()
		deviceRemoteConnectLocationValue.RegionLocationId = &id
	}
	if connectLocation.CountryLocationId != nil {
		id := connectLocation.CountryLocationId.toConnectId()
		deviceRemoteConnectLocationValue.CountryLocationId = &id
	}
	return deviceRemoteConnectLocationValue
}

func (self *DeviceRemoteConnectLocationValue) toConnectLocation() *ConnectLocation {
	connectLocation := &ConnectLocation{
		Name: self.Name,

		ProviderCount: self.ProviderCount,
		Promoted:      self.Promoted,
		MatchDistance: self.MatchDistance,

		LocationType: self.LocationType,

		City:        self.City,
		Region:      self.Region,
		Country:     self.Country,
		CountryCode: self.CountryCode,

		Stable:        self.Stable,
		StrongPrivacy: self.StrongPrivacy,

		NetworkPeer: self.NetworkPeer,

		ExtenderIp: self.ExtenderIp,
	}
	if self.ConnectLocationId != nil {
		connectLocation.ConnectLocationId = self.ConnectLocationId.toConnectLocationId()
	}
	if 0 < len(self.ExcludeLocationIds) {
		excludeLocationIds := NewIdList()
		for _, id := range self.ExcludeLocationIds {
			excludeLocationIds.Add(newId(id))
		}
		connectLocation.ExcludeLocationIds = excludeLocationIds
	}
	if self.CityLocationId != nil {
		connectLocation.CityLocationId = newId(*self.CityLocationId)
	}
	if self.RegionLocationId != nil {
		connectLocation.RegionLocationId = newId(*self.RegionLocationId)
	}
	if self.CountryLocationId != nil {
		connectLocation.CountryLocationId = newId(*self.CountryLocationId)
	}
	return connectLocation
}

//gomobile:noexport
type DeviceRemoteConnectLocationId struct {
	ClientId        *connect.Id
	LocationId      *connect.Id
	LocationGroupId *connect.Id
	BestAvailable   bool
}

func newDeviceRemoteConnectLocationId(connectLocationId *ConnectLocationId) *DeviceRemoteConnectLocationId {
	deviceRemoteConnectLocationId := &DeviceRemoteConnectLocationId{
		BestAvailable: connectLocationId.BestAvailable,
	}
	if connectLocationId.ClientId != nil {
		id := connectLocationId.ClientId.toConnectId()
		deviceRemoteConnectLocationId.ClientId = &id
	}
	if connectLocationId.LocationId != nil {
		id := connectLocationId.LocationId.toConnectId()
		deviceRemoteConnectLocationId.LocationId = &id
	}
	if connectLocationId.LocationGroupId != nil {
		id := connectLocationId.LocationGroupId.toConnectId()
		deviceRemoteConnectLocationId.LocationGroupId = &id
	}
	return deviceRemoteConnectLocationId
}

func (self *DeviceRemoteConnectLocationId) toConnectLocationId() *ConnectLocationId {
	connectLocationId := &ConnectLocationId{
		BestAvailable: self.BestAvailable,
	}
	if self.ClientId != nil {
		connectLocationId.ClientId = newId(*self.ClientId)
	}
	if self.LocationId != nil {
		connectLocationId.LocationId = newId(*self.LocationId)
	}
	if self.LocationGroupId != nil {
		connectLocationId.LocationGroupId = newId(*self.LocationGroupId)
	}
	return connectLocationId
}

// flattened types for the privacy block, packet stats, contract stats,
// dns, and network peers surface. The gomobile exportedList-based types
// (StringList, BlockActionOverrideList, ...) and *Id have unexported fields
// that gob drops, so they cannot cross the rpc (see the rpc note above).
// converters exist in both directions (sdk <-> rpc).
// note gob conflates empty and nil slices, so converters normalize.

func stringsFromStringList(list *StringList) []string {
	if list == nil {
		return nil
	}
	return list.getAll()
}

// always returns a non-nil list
func stringListFromStrings(values []string) *StringList {
	list := NewStringList()
	list.addAll(values...)
	return list
}

// preserves nil
func stringListFromStringsOrNil(values []string) *StringList {
	if values == nil {
		return nil
	}
	return stringListFromStrings(values)
}

// copies so that the rpc value never aliases a caller-owned value
func copyBlockOverride(blockOverride *BlockOverride) *BlockOverride {
	if blockOverride == nil {
		return nil
	}
	out := *blockOverride
	return &out
}

func copyRouteOverride(routeOverride *RouteOverride) *RouteOverride {
	if routeOverride == nil {
		return nil
	}
	out := *routeOverride
	return &out
}

//gomobile:noexport
type BlockActionOverrideRpc struct {
	OverrideId    connect.Id
	Hosts         []string
	AppIds        []string
	BlockOverride *BlockOverride
	RouteOverride *RouteOverride
	AppIdKind     string
	Origin        string
	ModifiedTime  int64
}

// the override must have a non-nil `OverrideId`
func newBlockActionOverrideRpc(override *BlockActionOverride) *BlockActionOverrideRpc {
	return &BlockActionOverrideRpc{
		OverrideId:    override.OverrideId.toConnectId(),
		Hosts:         stringsFromStringList(override.Hosts),
		AppIds:        stringsFromStringList(override.AppIds),
		BlockOverride: copyBlockOverride(override.BlockOverride),
		RouteOverride: copyRouteOverride(override.RouteOverride),
		AppIdKind:     override.AppIdKind,
		Origin:        override.Origin,
		ModifiedTime:  override.ModifiedTime,
	}
}

func (self *BlockActionOverrideRpc) toBlockActionOverride() *BlockActionOverride {
	if self == nil {
		return nil
	}
	return &BlockActionOverride{
		OverrideId:    newId(self.OverrideId),
		Hosts:         stringListFromStringsOrNil(self.Hosts),
		AppIds:        stringListFromStringsOrNil(self.AppIds),
		BlockOverride: copyBlockOverride(self.BlockOverride),
		RouteOverride: copyRouteOverride(self.RouteOverride),
		AppIdKind:     self.AppIdKind,
		Origin:        self.Origin,
		ModifiedTime:  self.ModifiedTime,
	}
}

// skips overrides without an override id and replaces earlier overrides with
// the same id, mirroring `DeviceLocal.SetBlockActionOverrides`.
// always returns a non-nil slice with non-nil elements
// (gob cannot encode nil slice elements)
func newBlockActionOverridesRpc(overrides *BlockActionOverrideList) []*BlockActionOverrideRpc {
	overridesRpc := []*BlockActionOverrideRpc{}
	if overrides != nil {
		for _, override := range overrides.getAll() {
			if override == nil || override.OverrideId == nil {
				continue
			}
			overrideRpc := newBlockActionOverrideRpc(override)
			overridesRpc = removeBlockActionOverrideRpc(overridesRpc, overrideRpc.OverrideId)
			overridesRpc = append(overridesRpc, overrideRpc)
		}
	}
	return overridesRpc
}

func toBlockActionOverrideList(overridesRpc []*BlockActionOverrideRpc) *BlockActionOverrideList {
	overrides := NewBlockActionOverrideList()
	for _, overrideRpc := range overridesRpc {
		if overrideRpc == nil {
			continue
		}
		overrides.Add(overrideRpc.toBlockActionOverride())
	}
	return overrides
}

// returns a copy with the override with `overrideId` removed.
// the copy keeps mutations from aliasing a list held by the remote state
func removeBlockActionOverrideRpc(overridesRpc []*BlockActionOverrideRpc, overrideId connect.Id) []*BlockActionOverrideRpc {
	out := []*BlockActionOverrideRpc{}
	for _, overrideRpc := range overridesRpc {
		if overrideRpc == nil || overrideRpc.OverrideId == overrideId {
			continue
		}
		out = append(out, overrideRpc)
	}
	return out
}

//gomobile:noexport
type BlockActionRpc struct {
	BlockActionId    connect.Id
	Time             int64
	Ips              []string
	Hosts            []string
	MatchedIps       []string
	MatchedHosts     []string
	OmittedIpCount   int
	OmittedHostCount int
	Block            bool
	Local            bool
	OverrideId       *connect.Id
	BlockOverride    *BlockOverride
	RouteOverride    *RouteOverride
	PacketCount      int
	ByteCount        int64
	Reason           string
}

func newBlockActionRpc(blockAction *BlockAction) *BlockActionRpc {
	if blockAction == nil {
		return nil
	}
	blockActionRpc := &BlockActionRpc{
		Time:             blockAction.Time,
		Ips:              stringsFromStringList(blockAction.Ips),
		Hosts:            stringsFromStringList(blockAction.Hosts),
		MatchedIps:       stringsFromStringList(blockAction.MatchedIps),
		MatchedHosts:     stringsFromStringList(blockAction.MatchedHosts),
		OmittedIpCount:   blockAction.OmittedIpCount,
		OmittedHostCount: blockAction.OmittedHostCount,
		Block:            blockAction.Block,
		Local:            blockAction.Local,
		BlockOverride:    copyBlockOverride(blockAction.BlockOverride),
		RouteOverride:    copyRouteOverride(blockAction.RouteOverride),
		PacketCount:      blockAction.PacketCount,
		ByteCount:        blockAction.ByteCount,
		Reason:           blockAction.Reason,
	}
	if blockAction.BlockActionId != nil {
		blockActionRpc.BlockActionId = blockAction.BlockActionId.toConnectId()
	}
	if blockAction.OverrideId != nil {
		overrideId := blockAction.OverrideId.toConnectId()
		blockActionRpc.OverrideId = &overrideId
	}
	return blockActionRpc
}

func (self *BlockActionRpc) toBlockAction() *BlockAction {
	if self == nil {
		return nil
	}
	blockAction := &BlockAction{
		BlockActionId:    newId(self.BlockActionId),
		Time:             self.Time,
		Ips:              stringListFromStrings(self.Ips),
		Hosts:            stringListFromStrings(self.Hosts),
		MatchedIps:       stringListFromStrings(self.MatchedIps),
		MatchedHosts:     stringListFromStrings(self.MatchedHosts),
		OmittedIpCount:   self.OmittedIpCount,
		OmittedHostCount: self.OmittedHostCount,
		Block:            self.Block,
		Local:            self.Local,
		BlockOverride:    copyBlockOverride(self.BlockOverride),
		RouteOverride:    copyRouteOverride(self.RouteOverride),
		PacketCount:      self.PacketCount,
		ByteCount:        self.ByteCount,
		Reason:           self.Reason,
	}
	if self.OverrideId != nil {
		blockAction.OverrideId = newId(*self.OverrideId)
	}
	return blockAction
}

//gomobile:noexport
type BlockActionWindowRpc struct {
	BlockActions []*BlockActionRpc
}

func newBlockActionWindowRpc(blockActionWindow *BlockActionWindow) *BlockActionWindowRpc {
	if blockActionWindow == nil {
		return nil
	}
	windowRpc := &BlockActionWindowRpc{}
	if blockActionWindow.BlockActions != nil {
		for _, blockAction := range blockActionWindow.BlockActions.getAll() {
			if blockAction == nil {
				continue
			}
			windowRpc.BlockActions = append(windowRpc.BlockActions, newBlockActionRpc(blockAction))
		}
	}
	return windowRpc
}

func (self *BlockActionWindowRpc) toBlockActionWindow() *BlockActionWindow {
	if self == nil {
		return nil
	}
	blockActions := NewBlockActionList()
	for _, blockActionRpc := range self.BlockActions {
		if blockActionRpc == nil {
			continue
		}
		blockActions.Add(blockActionRpc.toBlockAction())
	}
	return &BlockActionWindow{
		BlockActions: blockActions,
	}
}

//gomobile:noexport
type OverrideLocalAppIdsRpc struct {
	Included []string
	Excluded []string
}

func newOverrideLocalAppIdsRpc(overrideLocalAppIds *OverrideLocalAppIds) *OverrideLocalAppIdsRpc {
	if overrideLocalAppIds == nil {
		return nil
	}
	return &OverrideLocalAppIdsRpc{
		Included: stringsFromStringList(overrideLocalAppIds.Included),
		Excluded: stringsFromStringList(overrideLocalAppIds.Excluded),
	}
}

// The device rpc form of DnsResolverSettings. Gob ignores a field the peer
// lacks, so an older peer drops the selection and keeps the lists, which are
// the derived ones (ADBLOCK3RD E3, E5).
//
//gomobile:noexport
type DnsResolverSettingsRpc struct {
	PresetId              string
	PresetPersonalId      string
	EnableRemoteDoh       bool
	EnableLocalDoh        bool
	EnableRemoteDns       bool
	EnableLocalDns        bool
	EnableFallback        bool
	DnsUpgradeMaskAddress string

	RemoteDohUrlsIpv4 []string
	RemoteDohUrlsIpv6 []string
	LocalDohUrlsIpv4  []string
	LocalDohUrlsIpv6  []string
	RemoteDnsIpv4     []string
	RemoteDnsIpv6     []string
	LocalDnsIpv4      []string
	LocalDnsIpv6      []string
}

func newDnsResolverSettingsRpc(dnsResolverSettings *DnsResolverSettings) *DnsResolverSettingsRpc {
	if dnsResolverSettings == nil {
		return nil
	}
	return &DnsResolverSettingsRpc{
		PresetId:              dnsResolverSettings.PresetId,
		PresetPersonalId:      dnsResolverSettings.PresetPersonalId,
		EnableRemoteDoh:       dnsResolverSettings.EnableRemoteDoh,
		EnableLocalDoh:        dnsResolverSettings.EnableLocalDoh,
		EnableRemoteDns:       dnsResolverSettings.EnableRemoteDns,
		EnableLocalDns:        dnsResolverSettings.EnableLocalDns,
		EnableFallback:        dnsResolverSettings.EnableFallback,
		DnsUpgradeMaskAddress: dnsResolverSettings.DnsUpgradeMaskAddress,
		RemoteDohUrlsIpv4:     stringsFromStringList(dnsResolverSettings.RemoteDohUrlsIpv4),
		RemoteDohUrlsIpv6:     stringsFromStringList(dnsResolverSettings.RemoteDohUrlsIpv6),
		LocalDohUrlsIpv4:      stringsFromStringList(dnsResolverSettings.LocalDohUrlsIpv4),
		LocalDohUrlsIpv6:      stringsFromStringList(dnsResolverSettings.LocalDohUrlsIpv6),
		RemoteDnsIpv4:         stringsFromStringList(dnsResolverSettings.RemoteDnsIpv4),
		RemoteDnsIpv6:         stringsFromStringList(dnsResolverSettings.RemoteDnsIpv6),
		LocalDnsIpv4:          stringsFromStringList(dnsResolverSettings.LocalDnsIpv4),
		LocalDnsIpv6:          stringsFromStringList(dnsResolverSettings.LocalDnsIpv6),
	}
}

// the string lists are always non-nil, matching `DeviceLocal.GetDnsResolverSettings`
func (self *DnsResolverSettingsRpc) toDnsResolverSettings() *DnsResolverSettings {
	if self == nil {
		return nil
	}
	return &DnsResolverSettings{
		PresetId:              self.PresetId,
		PresetPersonalId:      self.PresetPersonalId,
		EnableRemoteDoh:       self.EnableRemoteDoh,
		EnableLocalDoh:        self.EnableLocalDoh,
		EnableRemoteDns:       self.EnableRemoteDns,
		EnableLocalDns:        self.EnableLocalDns,
		EnableFallback:        self.EnableFallback,
		DnsUpgradeMaskAddress: dnsUpgradeMaskAddress(self.DnsUpgradeMaskAddress),
		RemoteDohUrlsIpv4:     stringListFromStrings(self.RemoteDohUrlsIpv4),
		RemoteDohUrlsIpv6:     stringListFromStrings(self.RemoteDohUrlsIpv6),
		LocalDohUrlsIpv4:      stringListFromStrings(self.LocalDohUrlsIpv4),
		LocalDohUrlsIpv6:      stringListFromStrings(self.LocalDohUrlsIpv6),
		RemoteDnsIpv4:         stringListFromStrings(self.RemoteDnsIpv4),
		RemoteDnsIpv6:         stringListFromStrings(self.RemoteDnsIpv6),
		LocalDnsIpv4:          stringListFromStrings(self.LocalDnsIpv4),
		LocalDnsIpv6:          stringListFromStrings(self.LocalDnsIpv6),
	}
}

//gomobile:noexport
type DeviceRemoteTransferPath struct {
	SourceId      *connect.Id
	DestinationId *connect.Id
	StreamId      *connect.Id
}

func newDeviceRemoteTransferPath(transferPath *TransferPath) *DeviceRemoteTransferPath {
	if transferPath == nil {
		return nil
	}
	deviceRemoteTransferPath := &DeviceRemoteTransferPath{}
	if transferPath.SourceId != nil {
		id := transferPath.SourceId.toConnectId()
		deviceRemoteTransferPath.SourceId = &id
	}
	if transferPath.DestinationId != nil {
		id := transferPath.DestinationId.toConnectId()
		deviceRemoteTransferPath.DestinationId = &id
	}
	if transferPath.StreamId != nil {
		id := transferPath.StreamId.toConnectId()
		deviceRemoteTransferPath.StreamId = &id
	}
	return deviceRemoteTransferPath
}

func (self *DeviceRemoteTransferPath) toTransferPath() *TransferPath {
	if self == nil {
		return nil
	}
	transferPath := &TransferPath{}
	if self.SourceId != nil {
		transferPath.SourceId = newId(*self.SourceId)
	}
	if self.DestinationId != nil {
		transferPath.DestinationId = newId(*self.DestinationId)
	}
	if self.StreamId != nil {
		transferPath.StreamId = newId(*self.StreamId)
	}
	return transferPath
}

//gomobile:noexport
type ContractDetailsRpc struct {
	ContractId            *connect.Id
	ContractUsedByteCount int64
	ContractByteCount     int64
	ContractBitRate       int
	ContractTransferPath  *DeviceRemoteTransferPath

	Status string
}

func newContractDetailsRpc(contractDetails *ContractDetails) *ContractDetailsRpc {
	if contractDetails == nil {
		return nil
	}
	contractDetailsRpc := &ContractDetailsRpc{
		ContractUsedByteCount: contractDetails.ContractUsedByteCount,
		ContractByteCount:     contractDetails.ContractByteCount,
		ContractBitRate:       contractDetails.ContractBitRate,
		ContractTransferPath:  newDeviceRemoteTransferPath(contractDetails.ContractTransferPath),

		Status: contractDetails.Status,
	}
	if contractDetails.ContractId != nil {
		id := contractDetails.ContractId.toConnectId()
		contractDetailsRpc.ContractId = &id
	}
	return contractDetailsRpc
}

func (self *ContractDetailsRpc) toContractDetails() *ContractDetails {
	if self == nil {
		return nil
	}
	contractDetails := &ContractDetails{
		ContractUsedByteCount: self.ContractUsedByteCount,
		ContractByteCount:     self.ContractByteCount,
		ContractBitRate:       self.ContractBitRate,
		ContractTransferPath:  self.ContractTransferPath.toTransferPath(),

		Status: self.Status,
	}
	if self.ContractId != nil {
		contractDetails.ContractId = newId(*self.ContractId)
	}
	return contractDetails
}

// always returns a non-nil slice with non-nil elements
// (gob cannot encode nil slice elements)
func newContractDetailsListRpc(contractDetailsList *ContractDetailsList) []*ContractDetailsRpc {
	contractDetailsRpcs := []*ContractDetailsRpc{}
	if contractDetailsList != nil {
		for _, contractDetails := range contractDetailsList.getAll() {
			if contractDetails == nil {
				continue
			}
			contractDetailsRpcs = append(contractDetailsRpcs, newContractDetailsRpc(contractDetails))
		}
	}
	return contractDetailsRpcs
}

func toContractDetailsList(contractDetailsRpcs []*ContractDetailsRpc) *ContractDetailsList {
	contractDetailsList := NewContractDetailsList()
	for _, contractDetailsRpc := range contractDetailsRpcs {
		if contractDetailsRpc == nil {
			continue
		}
		contractDetailsList.Add(contractDetailsRpc.toContractDetails())
	}
	return contractDetailsList
}

//gomobile:noexport
type NetworkPeerRpc struct {
	ClientId       connect.Id
	ProvideEnabled bool
	Principal      string
	Roles          []string
	DeviceSpec     string
	DeviceName     string
}

func newNetworkPeerRpc(networkPeer *NetworkPeer) *NetworkPeerRpc {
	if networkPeer == nil {
		return nil
	}
	networkPeerRpc := &NetworkPeerRpc{
		ProvideEnabled: networkPeer.ProvideEnabled,
		Principal:      networkPeer.Principal,
		Roles:          stringsFromStringList(networkPeer.Roles),
		DeviceSpec:     networkPeer.DeviceSpec,
		DeviceName:     networkPeer.DeviceName,
	}
	if networkPeer.ClientId != nil {
		networkPeerRpc.ClientId = networkPeer.ClientId.toConnectId()
	}
	return networkPeerRpc
}

func (self *NetworkPeerRpc) toNetworkPeer() *NetworkPeer {
	if self == nil {
		return nil
	}
	return &NetworkPeer{
		ClientId:       newId(self.ClientId),
		ProvideEnabled: self.ProvideEnabled,
		Principal:      self.Principal,
		Roles:          stringListFromStrings(self.Roles),
		DeviceSpec:     self.DeviceSpec,
		DeviceName:     self.DeviceName,
	}
}

//gomobile:noexport
type NetworkPeersRpc struct {
	Connected         []*NetworkPeerRpc
	DisconnectedCount int
}

func newNetworkPeersRpc(networkPeers *NetworkPeers) *NetworkPeersRpc {
	if networkPeers == nil {
		return nil
	}
	networkPeersRpc := &NetworkPeersRpc{
		DisconnectedCount: networkPeers.DisconnectedCount,
	}
	if networkPeers.Connected != nil {
		for _, networkPeer := range networkPeers.Connected.getAll() {
			if networkPeer == nil {
				continue
			}
			networkPeersRpc.Connected = append(networkPeersRpc.Connected, newNetworkPeerRpc(networkPeer))
		}
	}
	return networkPeersRpc
}

func (self *NetworkPeersRpc) toNetworkPeers() *NetworkPeers {
	if self == nil {
		return nil
	}
	connected := NewNetworkPeerList()
	for _, networkPeerRpc := range self.Connected {
		if networkPeerRpc == nil {
			continue
		}
		connected.Add(networkPeerRpc.toNetworkPeer())
	}
	return &NetworkPeers{
		Connected:         connected,
		DisconnectedCount: self.DisconnectedCount,
	}
}

//gomobile:noexport
type ProviderIdentityRpc struct {
	ClientId            connect.Id
	PublicKey           []byte
	PostQuantumVerified bool
	PostQuantumKeyHash  []byte
}

func newProviderIdentityRpc(providerIdentity *ProviderIdentity) *ProviderIdentityRpc {
	if providerIdentity == nil {
		return nil
	}
	providerIdentityRpc := &ProviderIdentityRpc{
		PublicKey:           providerIdentity.PublicKey,
		PostQuantumVerified: providerIdentity.PostQuantumVerified,
		PostQuantumKeyHash:  providerIdentity.PostQuantumKeyHash,
	}
	if providerIdentity.ClientId != nil {
		providerIdentityRpc.ClientId = providerIdentity.ClientId.toConnectId()
	}
	return providerIdentityRpc
}

func (self *ProviderIdentityRpc) toProviderIdentity() *ProviderIdentity {
	if self == nil {
		return nil
	}
	return &ProviderIdentity{
		ClientId:            newId(self.ClientId),
		PublicKey:           self.PublicKey,
		PostQuantumVerified: self.PostQuantumVerified,
		PostQuantumKeyHash:  self.PostQuantumKeyHash,
	}
}

// the rpc payload/event for the provider identities getter and change event

//gomobile:noexport
type DeviceProviderIdentities struct {
	ProviderIdentities []*ProviderIdentityRpc
}

func newDeviceProviderIdentities(providerIdentities *ProviderIdentityList) *DeviceProviderIdentities {
	deviceProviderIdentities := &DeviceProviderIdentities{}
	if providerIdentities != nil {
		for _, providerIdentity := range providerIdentities.getAll() {
			if providerIdentity == nil {
				continue
			}
			deviceProviderIdentities.ProviderIdentities = append(
				deviceProviderIdentities.ProviderIdentities,
				newProviderIdentityRpc(providerIdentity),
			)
		}
	}
	return deviceProviderIdentities
}

func (self *DeviceProviderIdentities) toProviderIdentityList() *ProviderIdentityList {
	providerIdentities := NewProviderIdentityList()
	if self != nil {
		for _, providerIdentityRpc := range self.ProviderIdentities {
			if providerIdentityRpc == nil {
				continue
			}
			providerIdentities.Add(providerIdentityRpc.toProviderIdentity())
		}
	}
	return providerIdentities
}

// nil-able reply/event wrappers (the rpc rejects nil args and replies)

//gomobile:noexport
type DevicePublicIdentityKey struct {
	PublicKey []byte
}

//gomobile:noexport
type DeviceRemoteBlockStats struct {
	BlockStats *BlockStats
}

//gomobile:noexport
type DeviceRemoteBlockActionWindow struct {
	BlockActionWindow *BlockActionWindowRpc
	// numbers the window for the deltas that follow it on this connection
	// (DeviceRemoteBlockActionWindowDelta.BaseSequence); 0 from a device that
	// sends no deltas
	Sequence uint64
}

//gomobile:noexport
type DeviceRemoteBlockActionOverrides struct {
	BlockActionOverrides []*BlockActionOverrideRpc
}

//gomobile:noexport
type DeviceRemoteLocalOverrideAppIds struct {
	LocalOverrideAppIds *OverrideLocalAppIdsRpc
}

//gomobile:noexport
type DeviceRemotePacketStats struct {
	PacketStats *PacketStatsRpc
}

//gomobile:noexport
type TransportPacketStatsRpc struct {
	TransportType              TransportType
	Stats                      *PacketStatsRpc
	H1WebSocketConnectionCount int64
	H1PlusConnectionCount      int64
}

// PacketStatsRpc is the explicit gob mirror. TransportPacketStatsList keeps
// its gomobile-safe slice unexported, so embedding the public PacketStats
// directly would silently erase the carrier breakdown over RPC.
//
//gomobile:noexport
type PacketStatsRpc struct {
	RemoteEgressPacketCount  int64
	RemoteEgressByteCount    int64
	RemoteIngressPacketCount int64
	RemoteIngressByteCount   int64
	LocalEgressPacketCount   int64
	LocalEgressByteCount     int64
	LocalIngressPacketCount  int64
	LocalIngressByteCount    int64
	BlockEgressPacketCount   int64
	BlockEgressByteCount     int64
	BlockIngressPacketCount  int64
	BlockIngressByteCount    int64
	TransportStats           []*TransportPacketStatsRpc

	TunnelNatUnheldIpv4DropPacketCount  int64
	TunnelNatUnheldIpv6DropPacketCount  int64
	TunnelNatUnheldOtherDropPacketCount int64
}

func newPacketStatsRpc(stats *PacketStats, includeTransportStats bool) *PacketStatsRpc {
	if stats == nil {
		return nil
	}
	rpc := &PacketStatsRpc{
		RemoteEgressPacketCount:  stats.RemoteEgressPacketCount,
		RemoteEgressByteCount:    stats.RemoteEgressByteCount,
		RemoteIngressPacketCount: stats.RemoteIngressPacketCount,
		RemoteIngressByteCount:   stats.RemoteIngressByteCount,
		LocalEgressPacketCount:   stats.LocalEgressPacketCount,
		LocalEgressByteCount:     stats.LocalEgressByteCount,
		LocalIngressPacketCount:  stats.LocalIngressPacketCount,
		LocalIngressByteCount:    stats.LocalIngressByteCount,
		BlockEgressPacketCount:   stats.BlockEgressPacketCount,
		BlockEgressByteCount:     stats.BlockEgressByteCount,
		BlockIngressPacketCount:  stats.BlockIngressPacketCount,
		BlockIngressByteCount:    stats.BlockIngressByteCount,

		TunnelNatUnheldIpv4DropPacketCount:  stats.TunnelNatUnheldIpv4DropPacketCount,
		TunnelNatUnheldIpv6DropPacketCount:  stats.TunnelNatUnheldIpv6DropPacketCount,
		TunnelNatUnheldOtherDropPacketCount: stats.TunnelNatUnheldOtherDropPacketCount,
	}
	if includeTransportStats && stats.TransportStats != nil {
		for _, transportStats := range stats.TransportStats.getAll() {
			if transportStats == nil {
				continue
			}
			rpc.TransportStats = append(rpc.TransportStats, &TransportPacketStatsRpc{
				TransportType:              transportStats.TransportType,
				Stats:                      newPacketStatsRpc(transportStats.Stats, false),
				H1WebSocketConnectionCount: transportStats.H1WebSocketConnectionCount,
				H1PlusConnectionCount:      transportStats.H1PlusConnectionCount,
			})
		}
	}
	return rpc
}

func (self *PacketStatsRpc) toPacketStats(includeTransportStats bool) *PacketStats {
	if self == nil {
		return nil
	}
	stats := &PacketStats{
		RemoteEgressPacketCount:  self.RemoteEgressPacketCount,
		RemoteEgressByteCount:    self.RemoteEgressByteCount,
		RemoteIngressPacketCount: self.RemoteIngressPacketCount,
		RemoteIngressByteCount:   self.RemoteIngressByteCount,
		LocalEgressPacketCount:   self.LocalEgressPacketCount,
		LocalEgressByteCount:     self.LocalEgressByteCount,
		LocalIngressPacketCount:  self.LocalIngressPacketCount,
		LocalIngressByteCount:    self.LocalIngressByteCount,
		BlockEgressPacketCount:   self.BlockEgressPacketCount,
		BlockEgressByteCount:     self.BlockEgressByteCount,
		BlockIngressPacketCount:  self.BlockIngressPacketCount,
		BlockIngressByteCount:    self.BlockIngressByteCount,

		TunnelNatUnheldIpv4DropPacketCount:  self.TunnelNatUnheldIpv4DropPacketCount,
		TunnelNatUnheldIpv6DropPacketCount:  self.TunnelNatUnheldIpv6DropPacketCount,
		TunnelNatUnheldOtherDropPacketCount: self.TunnelNatUnheldOtherDropPacketCount,
	}
	if includeTransportStats {
		stats.TransportStats = NewTransportPacketStatsList()
		for _, transportStats := range self.TransportStats {
			if transportStats == nil {
				continue
			}
			stats.TransportStats.Add(&TransportPacketStats{
				TransportType:              transportStats.TransportType,
				Stats:                      transportStats.Stats.toPacketStats(false),
				H1WebSocketConnectionCount: transportStats.H1WebSocketConnectionCount,
				H1PlusConnectionCount:      transportStats.H1PlusConnectionCount,
			})
		}
	}
	return stats
}

//gomobile:noexport
type DeviceRemoteContractStats struct {
	ContractStats *ContractStats
}

//gomobile:noexport
type DeviceRemoteContractDetails struct {
	ContractDetails *ContractDetailsRpc
}

//gomobile:noexport
type DeviceRemoteContractDetailsList struct {
	ContractDetailsList []*ContractDetailsRpc
	// gob cannot distinguish a nil list from an empty one; set by the
	// provider getters when the device has no provider
	Nil bool
}

//gomobile:noexport
type DeviceRemoteDnsResolverSettings struct {
	DnsResolverSettings *DnsResolverSettingsRpc
}

//gomobile:noexport
type TransportModePriorityRpc struct {
	Mode     TransportMode
	Priority int
}

//gomobile:noexport
type TransportSettingsRpc struct {
	Mode               TransportMode
	AutoModePriorities []*TransportModePriorityRpc
}

func newTransportSettingsRpc(settings *TransportSettings, provider bool) *TransportSettingsRpc {
	settings = normalizeTransportSettings(settings, provider)
	priorities := make([]*TransportModePriorityRpc, 0, settings.AutoModePriorities.Len())
	for _, priority := range settings.AutoModePriorities.getAll() {
		if priority != nil {
			priorities = append(priorities, &TransportModePriorityRpc{
				Mode:     priority.Mode,
				Priority: priority.Priority,
			})
		}
	}
	return &TransportSettingsRpc{
		Mode:               settings.Mode,
		AutoModePriorities: priorities,
	}
}

func (self *TransportSettingsRpc) toTransportSettings(provider bool) *TransportSettings {
	if self == nil {
		return normalizeTransportSettings(nil, provider)
	}
	priorities := NewTransportModePriorityList()
	for _, priority := range self.AutoModePriorities {
		if priority != nil {
			priorities.Add(&TransportModePriority{
				Mode:     priority.Mode,
				Priority: priority.Priority,
			})
		}
	}
	return normalizeTransportSettings(&TransportSettings{
		Mode:               self.Mode,
		AutoModePriorities: priorities,
	}, provider)
}

//gomobile:noexport
type DeviceRemoteTransportSettingsRpc struct {
	TransportSettings *TransportSettingsRpc
	TransportStatus   *TransportStatusRpc
}

//gomobile:noexport
type TransportStatusRpc struct {
	AutoDegraded      bool
	AutoEligibleModes []TransportMode
	AutoConstraint    string
}

func newTransportStatusRpc(status *TransportStatus) *TransportStatusRpc {
	if status == nil {
		return nil
	}
	eligibleModes := []TransportMode{}
	if status.AutoEligibleModes != nil {
		eligibleModes = append(eligibleModes, status.AutoEligibleModes.getAll()...)
	}
	return &TransportStatusRpc{
		AutoDegraded:      status.AutoDegraded,
		AutoEligibleModes: eligibleModes,
		AutoConstraint:    status.AutoConstraint,
	}
}

func (self *TransportStatusRpc) toTransportStatus() *TransportStatus {
	if self == nil {
		return nil
	}
	eligibleModes := NewStringList()
	eligibleModes.addAll(self.AutoEligibleModes...)
	return &TransportStatus{
		AutoDegraded:      self.AutoDegraded,
		AutoEligibleModes: eligibleModes,
		AutoConstraint:    self.AutoConstraint,
	}
}

//gomobile:noexport
type DeviceRemoteNetworkPeers struct {
	NetworkPeers *NetworkPeersRpc
}

// reliability rpc payloads
//
// `ReliabilitySettings` and `ReliabilityMetrics` are flat gomobile-safe
// structs (bools, int32/int64 millis, float64) with every field exported, so
// they cross the gob wire whole inside nil-able wrappers, mirroring the
// `DevicePerformanceProfile` convention. `Exit` and `DestinationExit` carry
// an `*Id`, whose uuid bytes are unexported and would be silently dropped by
// gob, so they cross via hand mirrors with `connect.Id` like every other rpc
// payload id (see device_rpc_reliability_test.go for the completeness
// guards, which follow the device_rpc_mirror_test.go convention).

func cloneReliabilitySettings(reliabilitySettings *ReliabilitySettings) *ReliabilitySettings {
	if reliabilitySettings == nil {
		return nil
	}
	out := *reliabilitySettings
	return &out
}

//gomobile:noexport
type DeviceRemoteReliabilitySettingsRpc struct {
	ReliabilitySettings *ReliabilitySettings
}

//gomobile:noexport
type DeviceRemoteReliabilityMetricsRpc struct {
	ReliabilityMetrics *ReliabilityMetrics
}

//gomobile:noexport
type ExitRpc struct {
	ClientId                         connect.Id
	WindowType                       string
	CapabilityIp                     string
	CapabilityProtocol               string
	OverflowStep                     int32
	Warning                          bool
	Quarantined                      bool
	WarningCause                     string
	Done                             bool
	P2pOnly                          bool
	FlowCount                        int32
	DialFailureCount                 int32
	Tier                             int32
	EffectiveTier                    int32
	Proven                           bool
	ProbeAgeSeconds                  int64
	ProviderDiagnosticsAvailable     bool
	ProviderBuildVersion             string
	ProviderSecurityPolicyHash       string
	ProviderSecurityPolicyGeneration int64
	ProviderBlockIngressPacketCount  int64
	ProviderBlockIngressByteCount    int64
	ProviderBlockEgressPacketCount   int64
	ProviderBlockEgressByteCount     int64
	ProviderDiagnosticsSequence      int64
	// the zero id for none
	ProviderClientId        connect.Id
	RttMillis               float64
	HasRtt                  bool
	JitterMillis            float64
	HasJitter               bool
	GoodputBytesPerSecond   int64
	TestedMillis            int64
	TestSampleCount         int32
	TestLostCount           int32
	TestLatencyMillis       float64
	TestJitterMillis        float64
	TestSpeedBytesPerSecond int64
	TestState               string
	TestStartedMillis       int64
	TestLatencyProgress     float64
	TestSpeedProgress       float64
	// absent from a device process too old to have them: 0 and false
	TestRunId           int64
	TestSpeedConnecting bool
	TestLegacy          bool
	TestSpeedAtLeast    bool
}

func newExitRpc(exit *Exit) *ExitRpc {
	if exit == nil {
		return nil
	}
	exitRpc := &ExitRpc{
		WindowType:                       exit.WindowType,
		CapabilityIp:                     exit.CapabilityIp,
		CapabilityProtocol:               exit.CapabilityProtocol,
		OverflowStep:                     exit.OverflowStep,
		Warning:                          exit.Warning,
		Quarantined:                      exit.Quarantined,
		WarningCause:                     exit.WarningCause,
		Done:                             exit.Done,
		P2pOnly:                          exit.P2pOnly,
		FlowCount:                        exit.FlowCount,
		DialFailureCount:                 exit.DialFailureCount,
		Tier:                             exit.Tier,
		EffectiveTier:                    exit.EffectiveTier,
		Proven:                           exit.Proven,
		ProbeAgeSeconds:                  exit.ProbeAgeSeconds,
		ProviderDiagnosticsAvailable:     exit.ProviderDiagnosticsAvailable,
		ProviderBuildVersion:             exit.ProviderBuildVersion,
		ProviderSecurityPolicyHash:       exit.ProviderSecurityPolicyHash,
		ProviderSecurityPolicyGeneration: exit.ProviderSecurityPolicyGeneration,
		ProviderBlockIngressPacketCount:  exit.ProviderBlockIngressPacketCount,
		ProviderBlockIngressByteCount:    exit.ProviderBlockIngressByteCount,
		ProviderBlockEgressPacketCount:   exit.ProviderBlockEgressPacketCount,
		ProviderBlockEgressByteCount:     exit.ProviderBlockEgressByteCount,
		ProviderDiagnosticsSequence:      exit.ProviderDiagnosticsSequence,
		RttMillis:                        exit.RttMillis,
		HasRtt:                           exit.HasRtt,
		JitterMillis:                     exit.JitterMillis,
		HasJitter:                        exit.HasJitter,
		GoodputBytesPerSecond:            exit.GoodputBytesPerSecond,
		TestedMillis:                     exit.TestedMillis,
		TestSampleCount:                  exit.TestSampleCount,
		TestLostCount:                    exit.TestLostCount,
		TestLatencyMillis:                exit.TestLatencyMillis,
		TestJitterMillis:                 exit.TestJitterMillis,
		TestSpeedBytesPerSecond:          exit.TestSpeedBytesPerSecond,
		TestState:                        exit.TestState,
		TestStartedMillis:                exit.TestStartedMillis,
		TestLatencyProgress:              exit.TestLatencyProgress,
		TestSpeedProgress:                exit.TestSpeedProgress,
		TestRunId:                        exit.TestRunId,
		TestSpeedConnecting:              exit.TestSpeedConnecting,
		TestLegacy:                       exit.TestLegacy,
		TestSpeedAtLeast:                 exit.TestSpeedAtLeast,
	}
	if exit.ClientId != nil {
		exitRpc.ClientId = exit.ClientId.toConnectId()
	}
	if exit.ProviderClientId != nil {
		exitRpc.ProviderClientId = exit.ProviderClientId.toConnectId()
	}
	return exitRpc
}

func (self *ExitRpc) toExit() *Exit {
	if self == nil {
		return nil
	}
	return &Exit{
		ClientId:                         newId(self.ClientId),
		WindowType:                       self.WindowType,
		CapabilityIp:                     self.CapabilityIp,
		CapabilityProtocol:               self.CapabilityProtocol,
		OverflowStep:                     self.OverflowStep,
		Warning:                          self.Warning,
		Quarantined:                      self.Quarantined,
		WarningCause:                     self.WarningCause,
		Done:                             self.Done,
		P2pOnly:                          self.P2pOnly,
		FlowCount:                        self.FlowCount,
		DialFailureCount:                 self.DialFailureCount,
		Tier:                             self.Tier,
		EffectiveTier:                    self.EffectiveTier,
		Proven:                           self.Proven,
		ProbeAgeSeconds:                  self.ProbeAgeSeconds,
		ProviderDiagnosticsAvailable:     self.ProviderDiagnosticsAvailable,
		ProviderBuildVersion:             self.ProviderBuildVersion,
		ProviderSecurityPolicyHash:       self.ProviderSecurityPolicyHash,
		ProviderSecurityPolicyGeneration: self.ProviderSecurityPolicyGeneration,
		ProviderBlockIngressPacketCount:  self.ProviderBlockIngressPacketCount,
		ProviderBlockIngressByteCount:    self.ProviderBlockIngressByteCount,
		ProviderBlockEgressPacketCount:   self.ProviderBlockEgressPacketCount,
		ProviderBlockEgressByteCount:     self.ProviderBlockEgressByteCount,
		ProviderDiagnosticsSequence:      self.ProviderDiagnosticsSequence,
		ProviderClientId:                 providerClientIdFromConnect(self.ProviderClientId),
		RttMillis:                        self.RttMillis,
		HasRtt:                           self.HasRtt,
		JitterMillis:                     self.JitterMillis,
		HasJitter:                        self.HasJitter,
		GoodputBytesPerSecond:            self.GoodputBytesPerSecond,
		TestedMillis:                     self.TestedMillis,
		TestSampleCount:                  self.TestSampleCount,
		TestLostCount:                    self.TestLostCount,
		TestLatencyMillis:                self.TestLatencyMillis,
		TestJitterMillis:                 self.TestJitterMillis,
		TestSpeedBytesPerSecond:          self.TestSpeedBytesPerSecond,
		TestState:                        self.TestState,
		TestStartedMillis:                self.TestStartedMillis,
		TestLatencyProgress:              self.TestLatencyProgress,
		TestSpeedProgress:                self.TestSpeedProgress,
		TestRunId:                        self.TestRunId,
		TestSpeedConnecting:              self.TestSpeedConnecting,
		TestLegacy:                       self.TestLegacy,
		TestSpeedAtLeast:                 self.TestSpeedAtLeast,
	}
}

// always returns a non-nil slice with non-nil elements
// (gob cannot encode nil slice elements)
func newExitListRpc(exits *ExitList) []*ExitRpc {
	exitsRpc := []*ExitRpc{}
	if exits != nil {
		for _, exit := range exits.getAll() {
			if exit == nil {
				continue
			}
			exitsRpc = append(exitsRpc, newExitRpc(exit))
		}
	}
	return exitsRpc
}

func toExitList(exitsRpc []*ExitRpc) *ExitList {
	exits := NewExitList()
	for _, exitRpc := range exitsRpc {
		if exitRpc == nil {
			continue
		}
		exits.Add(exitRpc.toExit())
	}
	return exits
}

//gomobile:noexport
type DeviceRemoteExitListRpc struct {
	Exits []*ExitRpc
}

//gomobile:noexport
type DestinationExitRpc struct {
	DestinationIp string
	ClientId      connect.Id
	FlowCount     int32
}

func newDestinationExitRpc(destinationExit *DestinationExit) *DestinationExitRpc {
	if destinationExit == nil {
		return nil
	}
	destinationExitRpc := &DestinationExitRpc{
		DestinationIp: destinationExit.DestinationIp,
		FlowCount:     destinationExit.FlowCount,
	}
	if destinationExit.ClientId != nil {
		destinationExitRpc.ClientId = destinationExit.ClientId.toConnectId()
	}
	return destinationExitRpc
}

func (self *DestinationExitRpc) toDestinationExit() *DestinationExit {
	if self == nil {
		return nil
	}
	return &DestinationExit{
		DestinationIp: self.DestinationIp,
		ClientId:      newId(self.ClientId),
		FlowCount:     self.FlowCount,
	}
}

// always returns a non-nil slice with non-nil elements
// (gob cannot encode nil slice elements)
func newDestinationExitListRpc(destinationExits *DestinationExitList) []*DestinationExitRpc {
	destinationExitsRpc := []*DestinationExitRpc{}
	if destinationExits != nil {
		for _, destinationExit := range destinationExits.getAll() {
			if destinationExit == nil {
				continue
			}
			destinationExitsRpc = append(destinationExitsRpc, newDestinationExitRpc(destinationExit))
		}
	}
	return destinationExitsRpc
}

func toDestinationExitList(destinationExitsRpc []*DestinationExitRpc) *DestinationExitList {
	destinationExits := NewDestinationExitList()
	for _, destinationExitRpc := range destinationExitsRpc {
		if destinationExitRpc == nil {
			continue
		}
		destinationExits.Add(destinationExitRpc.toDestinationExit())
	}
	return destinationExits
}

//gomobile:noexport
type DeviceRemoteDestinationExitListRpc struct {
	DestinationExits []*DestinationExitRpc
}

// StallExit is the only reliability control that takes more than one
// argument, and the rpc takes exactly one, so the pair travels as a struct.
//
//gomobile:noexport
type DeviceRemoteStallExitRpc struct {
	ClientId connect.Id
	Stalled  bool
}

// `ProbeSuiteConfig` has only exported scalar fields, so it gobs as-is; the
// wrapper is here so that a nil config (meaning "use the local default") can
// cross, since `rpcCall` panics on a nil arg.
//
//gomobile:noexport
type DeviceRemoteProbeSuiteConfigRpc struct {
	Config *ProbeSuiteConfig
}

// The nil config is carried, not resolved, on this side. Normalization lives
// in `DeviceLocal.StartProbeSuite` so that the rpc path and the direct
// gomobile/cgo callers get identical treatment -- a guard here would have
// covered only the remote path, leaving
// `urnet_device_local_start_probe_suite(handle, NULL)` to panic a spawned
// goroutine inside the privileged service.

// always returns a non-nil slice with non-nil elements
// (gob cannot encode nil slice elements)
//
// `ProbeResult` needs no rpc mirror type: unlike `Exit`, every field is an
// exported scalar, so gob encodes it directly. Only the enclosing
// `ProbeResultList` needs unwrapping, because `exportedList` keeps its
// `values` slice unexported.
func newProbeResultListRpc(results *ProbeResultList) []*ProbeResult {
	resultsRpc := []*ProbeResult{}
	if results != nil {
		for _, result := range results.getAll() {
			if result == nil {
				continue
			}
			resultsRpc = append(resultsRpc, result)
		}
	}
	return resultsRpc
}

func toProbeResultList(resultsRpc []*ProbeResult) *ProbeResultList {
	results := NewProbeResultList()
	for _, resultRpc := range resultsRpc {
		if resultRpc == nil {
			continue
		}
		results.Add(resultRpc)
	}
	return results
}

//gomobile:noexport
type DeviceRemoteProbeResultListRpc struct {
	Results []*ProbeResult
}

// rpc wrappers

type rpcClient = rpcClientWithTimeout

// type rpcClient = deviceRpcClient

type rpcClientWithTimeout struct {
	ctx         context.Context
	log         connect.Logger
	timeout     time.Duration
	closeClient func() error
	client      *deviceRpcClient
}

func (self *rpcClientWithTimeout) Call(serviceMethod string, args any, reply any) error {
	callCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchDone := make(chan struct{})
	go connect.HandleError(func() {
		defer close(watchDone)
		defer cancel()
		timer := time.NewTimer(self.timeout)
		defer timer.Stop()
		var ownerDone <-chan struct{}
		if self.ctx != nil {
			ownerDone = self.ctx.Done()
		}
		select {
		case <-callCtx.Done():
		case <-ownerDone:
			self.closeClient()
		case <-timer.C:
			self.closeClient()
		}
	}, cancel)
	err := self.client.Call(serviceMethod, args, reply)
	cancel()
	<-watchDone
	return err
}

// notifyBlocking delivers a fire-and-forget reverse rpc and blocks until it
// completes. A slow app (e.g. its callback buffer is full) applies back pressure
// here rather than failing — there is no per-call timeout, so a transiently slow
// app never reports a failure that would tear down the reverse rpc and flap the
// tunnel. Liveness is the transport's job: a dead or suspended app is reaped by
// the keepalive (~KeepAliveTimeout*(KeepAliveRetryCount+1)), which breaks the
// connection and surfaces here as a real error. Returns an error only on a real
// transport failure (a dead reverse rpc is a dead tunnel).
func (self *rpcClientWithTimeout) notifyBlocking(serviceMethod string, args any) error {
	var void RpcVoid
	return self.callBlocking(serviceMethod, args, &void)
}

// callBlocking is notifyBlocking for a reverse rpc that answers a reply.
func (self *rpcClientWithTimeout) callBlocking(serviceMethod string, args any, reply any) error {
	return self.client.Call(serviceMethod, args, reply)
}

func (self *rpcClientWithTimeout) Close() error {
	return self.client.Close()
}

type RpcVoid = *any
type RpcNoArg = int

// func rpcWithTimeout(ctx context.Context, rpc func()(error), timeout time.Duration, close func()(error)) error {
// 	ctx, cancel := context.WithCancel(context.Background())
// 	defer cancel()
// 	go func() {
// 		defer cancel()
// 		select {
// 		case <- ctx.Done():
// 		case <- time.After(timeout):
// 			close()
// 		}
// 	}()
// 	return rpc()
// }

// Logs one line for a call, at level 1: an app reads its device many times a
// second, and the device process sends its reports the same way. A failed call
// is logged at every level.
func logRpcCall(service *rpcClient, name string) {
	if service.log.V(1).Enabled() {
		service.log.Infof("[rpc]%s", name)
	}
}

func rpcCallVoid(service *rpcClient, name string, arg any, cleanup func()) error {
	if arg == nil {
		panic("rpc cannot have nil args")
	}
	var void RpcVoid
	logRpcCall(service, name)
	err := service.Call(name, arg, &void)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		cleanup()
	}
	return err
}

// rpcCallVoidAllowMissingMethod preserves a live connection when an older
// peer does not yet expose an optional method. The rpc reports that condition
// as an application-level ServerError; every transport error and every other
// server error retains the ordinary teardown behavior.
func rpcCallVoidAllowMissingMethod(service *rpcClient, name string, arg any, cleanup func()) error {
	if arg == nil {
		panic("rpc cannot have nil args")
	}
	var void RpcVoid
	logRpcCall(service, name)
	err := service.Call(name, arg, &void)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		if !rpcMissingMethodError(err) {
			cleanup()
		}
	}
	return err
}

func rpcMissingMethodError(err error) bool {
	var serverError deviceRpcServerError
	return errors.As(err, &serverError) &&
		strings.HasPrefix(string(serverError), "rpc: can't find method ")
}

// rpcCallHttpVoid keeps application-level rejections (body/concurrency limits)
// scoped to the HTTP request. The rpc reports those as deviceRpcServerError; only a
// transport failure should tear down the otherwise healthy tunnel RPC session.
func rpcCallHttpVoid(service *rpcClient, name string, arg any, cleanup func()) error {
	if arg == nil {
		panic("rpc cannot have nil args")
	}
	var void RpcVoid
	logRpcCall(service, name)
	err := service.Call(name, arg, &void)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		if httpRpcErrorRequiresCleanup(err) {
			cleanup()
		}
	}
	return err
}

func httpRpcErrorRequiresCleanup(err error) bool {
	var serverError deviceRpcServerError
	return !errors.As(err, &serverError)
}

func rpcCallNoArgVoid(service *rpcClient, name string, cleanup func()) error {
	var noarg RpcNoArg
	var void RpcVoid
	logRpcCall(service, name)
	err := service.Call(name, noarg, &void)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		cleanup()
	}
	return err
}

// rpcCallNoArgAllowMissingMethod is rpcCallNoArg for a READ-ONLY value an
// older peer may not expose yet. The rpc reports that as an application-level
// ServerError, and the ordinary call tears the session down for it; here the
// caller gets the zero value and a live connection instead. Every transport
// error and every other server error keeps the ordinary teardown.
//
// Only for a value whose absence degrades to a sensible default on its own. A
// value that carries settable state must NOT use this: the caller would read
// the default as truth and never learn the peer cannot answer. That case is a
// DeviceRpcVersion bump.
//
// The one exception is a settable value whose control is gated by a read-only
// capability flag shipped in the same version: a peer without the value also
// lacks the flag's method, so the caller learns it cannot answer from the flag
// and never offers the control, and the default is never read as truth. A
// queued write to such a peer is dropped, not kept for replay. The provider
// extender setting is that case, gated by `ExtenderProvideStatus.Supported`
// (EXTENDER.md N1, N2), and so is a stay's extender pin, gated by
// `GetSupportsExtenderPin` (K10).
func rpcCallNoArgAllowMissingMethod[T any](
	service *rpcClient,
	name string,
	cleanup func(),
) (T, error) {
	var noarg RpcNoArg
	var r T
	logRpcCall(service, name)
	err := service.Call(name, noarg, &r)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		if !rpcMissingMethodError(err) {
			cleanup()
		}
	}
	return r, err
}

// rpcCall for a command an older peer may not have, whose caller falls back to
// the older command it replaced (DeviceRemote.TestConnectedProvidersRun): the
// missing method keeps the session, as in rpcCallNoArgAllowMissingMethod, and
// every other error tears it down.
func rpcCallAllowMissingMethod[T any](service *rpcClient, name string, arg any, cleanup func()) (T, error) {
	if arg == nil {
		panic("rpc cannot have nil args")
	}
	var r T
	logRpcCall(service, name)
	err := service.Call(name, arg, &r)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		if !rpcMissingMethodError(err) {
			cleanup()
		}
	}
	return r, err
}

func rpcCallNoArg[T any](service *rpcClient, name string, cleanup func()) (T, error) {
	var noarg RpcNoArg
	var r T
	logRpcCall(service, name)
	err := service.Call(name, noarg, &r)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		cleanup()
	}
	return r, err
}

func rpcCall[T any](service *rpcClient, name string, arg any, cleanup func()) (T, error) {
	if arg == nil {
		panic("rpc cannot have nil args")
	}
	var r T
	logRpcCall(service, name)
	err := service.Call(name, arg, &r)
	if err != nil {
		service.log.Infof("[rpc]%s err = %s", name, err)
		cleanup()
	}
	return r, err
}

// An upload the remote asked for with a callback (DeviceRemote.UploadLogs).
type pendingUploadLogs struct {
	callback UploadLogsCallback
	// the rpc generation that carried the request, whose end ends the wait
	service *rpcClient
}

// The callback's error when the rpc generation that carried the request ended
// before the device process reported the upload.
var errUploadLogsRpcClosed = errors.New("the device rpc closed before the upload reported its result; the upload may still finish")

// The callback's error when the device process predates the report: it started
// the upload, whose result it does not send back.
var errUploadLogsUnreported = errors.New("the device process started the upload but does not report its result")

// The request of DeviceLocalRpc.UploadLogsWithResult: the feedback to upload
// the logs for, and the id the result comes back under.
//
//gomobile:noexport
type DeviceRemoteUploadLogsRequest struct {
	RequestId  connect.Id
	FeedbackId string
}

// The device process's report of an upload (DeviceRemoteRpc.UploadLogsResult):
// the server's answer, or the error that kept the upload from reaching it.
//
//gomobile:noexport
type DeviceRemoteUploadLogsResult struct {
	RequestId connect.Id
	// nil when Error is set
	Result *UploadLogsResult
	Error  string
}

func newDeviceRemoteUploadLogsResult(requestId connect.Id, result *UploadLogsResult, err error) *DeviceRemoteUploadLogsResult {
	uploadLogsResult := &DeviceRemoteUploadLogsResult{
		RequestId: requestId,
		Result:    result,
	}
	if err != nil {
		uploadLogsResult.Result = nil
		uploadLogsResult.Error = err.Error()
	}
	return uploadLogsResult
}

// The result and error as the callback takes them.
func (self *DeviceRemoteUploadLogsResult) uploadLogsResult() (*UploadLogsResult, error) {
	if self.Error != "" {
		return nil, errors.New(self.Error)
	}
	return self.Result, nil
}

//gomobile:noexport
type DeviceRemoteHttpRequest struct {
	ClientInfo connect.ClientInfo
	// the idempotency key of the POST's operation (connect
	// api_idempotency.go), empty for a request without one. Gob drops it
	// between a peer that predates it and one that does not, and the POST
	// then leaves without a key, as before keys.
	IdempotencyKey   string
	RequestId        connect.Id
	RequestUrl       string
	RequestBodyBytes []byte
	ByJwt            string
	// the size of a body that the device process takes in pieces, with
	// RequestBodyBytes empty (DeviceLocalRpc.HttpPostRawChunked); 0 for a body
	// that is here
	ChunkedByteCount int
}

//gomobile:noexport
type DeviceRemoteHttpResponse struct {
	RequestId connect.Id
	BodyBytes []byte
	// the size of a body that comes in pieces, with BodyBytes empty
	// (DeviceRemoteHttpResponseChunk); 0 for a body that is here
	ChunkedByteCount int
	Error            *DeviceRemoteHttpResponseError
}

func newDeviceRemoteHttpResponse(requestId connect.Id, bodyBytes []byte, err error) *DeviceRemoteHttpResponse {
	return newDeviceRemoteHttpResponseWithLimit(
		requestId,
		bodyBytes,
		err,
		defaultDeviceRpcSettings().HttpMaxBodyBytes,
	)
}

func newDeviceRemoteHttpResponseWithLimit(requestId connect.Id, bodyBytes []byte, err error, maxBodyBytes int) *DeviceRemoteHttpResponse {
	if maxBodyBytes <= 0 {
		maxBodyBytes = defaultDeviceRpcSettings().HttpMaxBodyBytes
	}
	if maxBodyBytes < len(bodyBytes) {
		bodyBytes = nil
		if err == nil {
			err = fmt.Errorf("device rpc http response exceeds %d-byte limit", maxBodyBytes)
		}
	}
	httpResponse := &DeviceRemoteHttpResponse{
		RequestId: requestId,
		BodyBytes: bodyBytes,
	}
	if err != nil {
		httpResponse.Error = &DeviceRemoteHttpResponseError{
			Error: fmt.Sprintf("%v", err),
		}
		// the server's answer itself, not a failure to get one. A request the
		// rate limit refused before sending carries the server's refusal that
		// holds it, and crosses as that refusal (connect.HttpRateLimitedError).
		status, ok := err.(*connect.HttpStatusError)
		// The marker of a request that was not sent may hold the limit's error.
		limitedErr := err
		if notSent, notSentOk := err.(*connect.RequestNotSentError); notSentOk && notSent != nil {
			limitedErr = notSent.Err
		}
		if limited, limitedOk := limitedErr.(*connect.HttpRateLimitedError); limitedOk && limited != nil && limited.Refusal != nil {
			status, ok = limited.Refusal, true
		}
		if ok && status != nil && len(status.Body) <= maxBodyBytes {
			httpResponse.Error.StatusCode = status.StatusCode
			httpResponse.Error.Status = status.Status
			httpResponse.Error.Body = status.Body
			httpResponse.Error.RetryAfterMillis = status.RetryAfter.Milliseconds()
		} else if !ok && !apiErrorHoldsNilPointer(err) {
			// what the remote's api reads from a failure's type
			// (api_error_kind.go): a request that timed out may still run,
			// and one refused before sending never reached the server
			httpResponse.Error.TimedOut = apiErrorTimedOut(err)
			httpResponse.Error.NotSent = apiErrorNotSent(err)
			httpResponse.Error.OverResponseCap = errors.Is(err, connect.ErrHttpResponseBodyTooLarge)
		}
	}
	return httpResponse
}

// An answer the server gave is the same typed connect.HttpStatusError a direct
// request returns, with its Retry-After, so the remote's API reads the same
// verdict: a 401 rejects its credential with the structured code as the
// cause, a 202 carries its body, and its operation waits as the server asked.
// A failure without an answer keeps what its type said (SDK-A1): a timeout is
// an error that reports Timeout(), so an operation that ends on it reads as
// in progress, and a refusal before sending is a connect.RequestNotSentError.
// Every other failure, and an answer from a device process that predates the
// fields, is the untyped message, as before. An answer over the device
// process's response cap also holds connect.ErrHttpResponseBodyTooLarge, as
// a direct request's failure does, with its text and kind as before.
func (self *DeviceRemoteHttpResponse) toError() error {
	if self.Error != nil {
		var err error
		switch {
		case self.Error.StatusCode != 0:
			return &connect.HttpStatusError{
				StatusCode: self.Error.StatusCode,
				Status:     self.Error.Status,
				Body:       self.Error.Body,
				RetryAfter: time.Duration(self.Error.RetryAfterMillis) * time.Millisecond,
			}
		case self.Error.NotSent:
			return &connect.RequestNotSentError{Err: errors.New(self.Error.Error)}
		case self.Error.TimedOut:
			err = &deviceRemoteHttpTimeoutError{message: self.Error.Error}
		default:
			err = fmt.Errorf("%s", self.Error.Error)
		}
		if self.Error.OverResponseCap {
			return &deviceRemoteHttpOverCapError{cause: err}
		}
		return err
	}
	return nil
}

// A forwarded request that timed out in the device process, as its text: it
// reports Timeout(), as the device process's own error did.
type deviceRemoteHttpTimeoutError struct {
	message string
}

func (self *deviceRemoteHttpTimeoutError) Error() string {
	return self.message
}

func (self *deviceRemoteHttpTimeoutError) Timeout() bool {
	return true
}

// A forwarded request whose answer was over the device process's response
// cap: the failure as it crossed (cause), its text and kind, and errors.Is
// sees connect.ErrHttpResponseBodyTooLarge.
type deviceRemoteHttpOverCapError struct {
	cause error
}

func (self *deviceRemoteHttpOverCapError) Error() string {
	return self.cause.Error()
}

func (self *deviceRemoteHttpOverCapError) Unwrap() []error {
	return []error{self.cause, connect.ErrHttpResponseBodyTooLarge}
}

// A forwarded request whose answer the remote stopped waiting for: its
// context ended (cause), while the device process's copy may still run. The
// text stays "Done", as before; errors.Is sees the context's error, so an
// operation that ends on its deadline here reads as in progress, not as an
// outcome whose copy ended.
type deviceRemoteHttpDoneError struct {
	cause error
}

func (self *deviceRemoteHttpDoneError) Error() string {
	return "Done"
}

func (self *deviceRemoteHttpDoneError) Unwrap() error {
	return self.cause
}

// An api request that got no answer because the device rpc session it went
// over ended, or because there was none to take it. It says nothing about the
// request or its credential. What a second try may do depends on the call, so
// it unwraps to no transport error, and each reader decides by its own calls:
//   - a token refresh, a renewal and a versioned client registration are
//     safe to repeat: a renewal leaves the token it was asked with valid, and a
//     registration is repeated as the same operation
//     (transientClientControlRequestError);
//   - a sign-in may carry a proof that works once, such as a mailed code, so
//     it counts as not reachable only when the device process never got it
//     (signInCallGotNoAnswer);
//   - a call with an idempotency key repeats itself under the key, whatever
//     the error (connect.IdempotentOperation).
type deviceRemoteHttpSessionError struct {
	message string
	// the device process has the request, or may have it, so it may have run
	forwarded bool
}

func (self *deviceRemoteHttpSessionError) Error() string {
	return self.message
}

// The error of an api request whose rpc to the device process failed with err.
// A client that closed and a connection that closed under the request end the
// session, with part of the request or all of it out. Any other error is
// returned as it is: the device process's refusal, the end of the stream, and a
// request that could not be encoded.
func deviceRemoteHttpForwardError(err error) error {
	if errors.Is(err, errDeviceRpcShutdown) || errors.Is(err, io.ErrClosedPipe) {
		return &deviceRemoteHttpSessionError{message: err.Error(), forwarded: true}
	}
	return err
}

//gomobile:noexport
type DeviceRemoteHttpResponseError struct {
	Error string
	// the status of the server's non-200 answer and its body, within the rpc
	// body limit; 0 for a request that got no answer. Gob drops these fields
	// for a peer that predates them.
	StatusCode int
	Status     string
	Body       []byte
	// the answer's Retry-After, in milliseconds; 0 for none
	RetryAfterMillis int64
	// a request that got no answer: it timed out, so it may still run, or it
	// was refused before any of it was sent
	TimedOut bool
	NotSent  bool
	// a request whose answer was over the device process's response cap
	// (connect.ErrHttpResponseBodyTooLarge). Gob drops it for a peer that
	// predates it, and the failure is its message alone, as before.
	OverResponseCap bool
}

type deviceLocalRpcManager struct {
	ctx         context.Context
	cancel      context.CancelFunc
	deviceLocal *DeviceLocal
	settings    *deviceRpcSettings
	listener    deviceRpcListener

	closeOnce sync.Once
	done      chan struct{}
	sessions  sync.WaitGroup
	joinOnce  sync.Once
	joinDone  chan struct{}

	stateLock sync.Mutex
	// the sessions being served, oldest first, at most
	// settings.MaxSessionCount once each new one is accepted
	liveSessions []*DeviceLocalRpc
}

func newDeviceLocalRpcManagerWithDefaults(
	ctx context.Context,
	deviceLocal *DeviceLocal,
) *deviceLocalRpcManager {
	// follows the device logging config (see `DeviceLocalSettings.DisableLogging`)
	settings := newDeviceLocalRpcSettings(deviceLocal)
	listener := NewWebsocketDeviceRpcListener(settings.Address, "", "", settings)
	return newDeviceLocalRpcManager(ctx, deviceLocal, settings, listener)
}

func newDeviceLocalRpcManager(
	ctx context.Context,
	deviceLocal *DeviceLocal,
	settings *deviceRpcSettings,
	listener deviceRpcListener,
) *deviceLocalRpcManager {
	cancelCtx, cancel := context.WithCancel(ctx)

	deviceLocalRpcManager := &deviceLocalRpcManager{
		ctx:         cancelCtx,
		cancel:      cancel,
		deviceLocal: deviceLocal,
		settings:    settings,
		listener:    listener,
		done:        make(chan struct{}),
		joinDone:    make(chan struct{}),
	}

	go func() {
		defer close(deviceLocalRpcManager.done)
		connect.HandleError(deviceLocalRpcManager.run, cancel)
	}()
	return deviceLocalRpcManager
}

func (self *deviceLocalRpcManager) run() {
	defer self.Close()

	acceptFailed := false
	for {
		select {
		case <-self.ctx.Done():
			return
		default:
		}

		// Recreate the pace for every Accept. Reusing one deadline means every
		// error after the first interval receives an already-closed channel and
		// hot-spins forever.
		acceptReconnect := connect.NewPacedReconnect(self.settings.RpcReconnectTimeout)
		forwardConn, reverseConn, err := self.listener.Accept(self.ctx)
		if err != nil {
			select {
			case <-self.ctx.Done():
				return
			default:
			}
			if !acceptFailed {
				acceptFailed = true
				self.deviceLocal.log.Infof("[dlrcp]accept err = %s", err)
			}
			select {
			case <-self.ctx.Done():
				return
			case <-acceptReconnect.After():
				continue
			}
		}
		acceptFailed = false

		// past the bound, a session whose remote went silent is closed before
		// the new one starts, so it serves nothing after the new one does;
		// with none silent, the new one is refused (MaxSessionCount)
		replacedSession, refused := self.replaceSilentSession()
		if refused {
			self.deviceLocal.log.Infof("[dlrcp]session refused: %d sessions, none silent", self.settings.MaxSessionCount)
			forwardConn.Close()
			reverseConn.Close()
			continue
		}
		if replacedSession != nil {
			self.deviceLocal.log.Infof("[dlrcp]session replaced: %d sessions, the oldest silent", self.settings.MaxSessionCount)
			replacedSession.Close()
		}

		// each connection manages its own lifecycle; the rpc closes its
		// connection when its context is cancelled
		deviceLocalRpc := newDeviceLocalRpc(
			self.ctx,
			forwardConn,
			reverseConn,
			self.deviceLocal,
			self.settings,
		)
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.liveSessions = append(self.liveSessions, deviceLocalRpc)
		}()
		self.sessions.Add(1)
		// the app's connections, for the startup trace (startup_trace.go)
		self.deviceLocal.appRpcAcceptedCount.Add(1)
		self.deviceLocal.appRpcConnectionCount.Add(1)
		go func() {
			defer self.sessions.Done()
			defer self.deviceLocal.appRpcConnectionCount.Add(-1)
			<-deviceLocalRpc.done
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.liveSessions = slices.DeleteFunc(self.liveSessions, func(liveSession *DeviceLocalRpc) bool {
				return liveSession == deviceLocalRpc
			})
		}()
	}
}

// Makes room for a new session at MaxSessionCount: the session whose remote
// was heard least recently, taken out of the live sessions for the caller to
// close, if it has been silent SessionSilentTimeout; else refused, and nothing
// changes. Below the bound, neither.
func (self *deviceLocalRpcManager) replaceSilentSession() (replacedSession *DeviceLocalRpc, refused bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.settings.MaxSessionCount <= 0 || len(self.liveSessions) < self.settings.MaxSessionCount {
		return nil, false
	}
	silentIndex := -1
	var silentHeardTime time.Time
	for i, liveSession := range self.liveSessions {
		heardTime := liveSession.heardTime()
		if silentIndex < 0 || heardTime.Before(silentHeardTime) {
			silentIndex = i
			silentHeardTime = heardTime
		}
	}
	if 0 < self.settings.SessionSilentTimeout && time.Since(silentHeardTime) < self.settings.SessionSilentTimeout {
		return nil, true
	}
	replacedSession = self.liveSessions[silentIndex]
	self.liveSessions = slices.Delete(self.liveSessions, silentIndex, silentIndex+1)
	return replacedSession, false
}

func (self *deviceLocalRpcManager) Close() {
	self.closeOnce.Do(func() {
		self.cancel()
		// close the listener synchronously so the port is released before a
		// replacement listener (e.g. from DeviceLocal.SetRpcServer) binds it
		self.listener.Close()
	})
}

func (self *deviceLocalRpcManager) CloseAndWait(ctx context.Context) error {
	self.Close()
	self.joinOnce.Do(func() {
		go func() {
			<-self.done
			self.sessions.Wait()
			close(self.joinDone)
		}()
	})
	select {
	case <-self.joinDone:
		return nil
	case <-ctx.Done():
		select {
		case <-self.joinDone:
			return nil
		default:
			return ctx.Err()
		}
	}
}

// rpc are called on a single go routine

//gomobile:noexport
type DeviceLocalRpc struct {
	networkSessionsSub Sub
	sockets            socketRpcRegistry
	subprotocols       subprotocolRpcRegistry

	ctx    context.Context
	cancel context.CancelFunc

	// conn is the forward stream on which DeviceLocalRpc methods are served;
	// reverseConn is the reverse stream used as the DeviceRemoteRpc client
	conn                  net.Conn
	reverseConn           net.Conn
	deviceLocal           *DeviceLocal
	egressSecurityPolicy  securityPolicy
	ingressSecurityPolicy securityPolicy
	settings              *deviceRpcSettings

	stateLock sync.Mutex

	canShowRatingDialogChangeListenerIds       map[connect.Id]bool
	canPromptIntroFunnelChangeListenerIds      map[connect.Id]bool
	allowForegroundChangeListenerIds           map[connect.Id]bool
	canReferChangeListenerIds                  map[connect.Id]bool
	provideModeChangeListenerIds               map[connect.Id]bool
	provideChangeListenerIds                   map[connect.Id]bool
	provideControlModeChangeListenerIds        map[connect.Id]bool
	performanceProfileChangeListenerIds        map[connect.Id]bool
	providerIdentityChangeListenerIds          map[connect.Id]bool
	providePausedChangeListenerIds             map[connect.Id]bool
	provideNetworkModeChangeListenerIds        map[connect.Id]bool
	offlineChangeListenerIds                   map[connect.Id]bool
	vpnInterfaceWhileOfflineChangeListenerIds  map[connect.Id]bool
	connectChangeListenerIds                   map[connect.Id]bool
	routeLocalChangeListenerIds                map[connect.Id]bool
	blockerEnabledChangeListenerIds            map[connect.Id]bool
	connectLocationChangeListenerIds           map[connect.Id]bool
	defaultLocationChangeListenerIds           map[connect.Id]bool
	provideSecretKeysListenerIds               map[connect.Id]bool
	tunnelChangeListenerIds                    map[connect.Id]bool
	contractStatusChangeListenerIds            map[connect.Id]bool
	windowStatusChangeListenerIds              map[connect.Id]bool
	extenderStatusChangeListenerIds            map[connect.Id]bool
	extenderProvideStatusChangeListenerIds     map[connect.Id]bool
	clientLimitStatusChangeListenerIds         map[connect.Id]bool
	exitFilterStatusChangeListenerIds          map[connect.Id]bool
	optimizeStatusChangeListenerIds            map[connect.Id]bool
	uniqueIpRotationStateChangeListenerIds     map[connect.Id]bool
	provideShareStatusChangeListenerIds        map[connect.Id]bool
	hotspotProxyStatusChangeListenerIds        map[connect.Id]bool
	hotspotProxyDevicesChangeListenerIds       map[connect.Id]bool
	hotspotProxyDeviceEventListenerIds         map[connect.Id]bool
	postQuantumUnavailableChangeListenerIds    map[connect.Id]bool
	transportDelayChangeListenerIds            map[connect.Id]bool
	blockActionWindowChangeListenerIds         map[connect.Id]bool
	dnsLookupWindowChangeListenerIds           map[connect.Id]bool
	blockStatsChangeListenerIds                map[connect.Id]bool
	blockActionOverridesChangeListenerIds      map[connect.Id]bool
	transportSettingsChangeListenerIds         map[connect.Id]bool
	providerTransportSettingsChangeListenerIds map[connect.Id]bool
	packetStatsChangeListenerIds               map[connect.Id]bool
	egressContractStatsChangeListenerIds       map[connect.Id]bool
	egressContractDetailsChangeListenerIds     map[connect.Id]bool
	ingressContractStatsChangeListenerIds      map[connect.Id]bool
	ingressContractDetailsChangeListenerIds    map[connect.Id]bool
	dnsResolverSettingsChangeListenerIds       map[connect.Id]bool
	dnsResolverStatusChangeListenerIds         map[connect.Id]bool
	networkPeersChangeListenerIds              map[connect.Id]bool

	providerPacketStatsChangeListenerIds            map[connect.Id]bool
	providerEgressContractStatsChangeListenerIds    map[connect.Id]bool
	providerEgressContractDetailsChangeListenerIds  map[connect.Id]bool
	providerIngressContractStatsChangeListenerIds   map[connect.Id]bool
	providerIngressContractDetailsChangeListenerIds map[connect.Id]bool

	// window id -> listener id
	windowMonitorEventListenerIds map[connect.Id]map[connect.Id]bool
	// local window id -> window id
	localWindowIds     map[connect.Id]connect.Id
	localWindowMonitor windowMonitor
	localWindowId      connect.Id

	// the hotspot proxy device events not yet sent to the remote, oldest
	// first (device_remote_hotspot_proxy_devices.go)
	pendingHotspotProxyDeviceEvents []*HotspotProxyDeviceEvent

	canShowRatingDialogChangeListenerSub       Sub
	canPromptIntroFunnelChangeListenerSub      Sub
	allowForegroundChangeListenerSub           Sub
	canReferChangeListenerSub                  Sub
	provideModeChangeListenerSub               Sub
	provideChangeListenerSub                   Sub
	provideControlModeChangeListenerSub        Sub
	performanceProfileChangeListenerSub        Sub
	providerIdentityChangeListenerSub          Sub
	providePausedChangeListenerSub             Sub
	offlineChangeListenerSub                   Sub
	vpnInterfaceWhileOfflineChangeListenerSub  Sub
	connectChangeListenerSub                   Sub
	routeLocalChangeListenerSub                Sub
	blockerEnabledChangeListenerSub            Sub
	connectLocationChangeListenerSub           Sub
	defaultLocationChangeListenerSub           Sub
	provideSecretKeysListenerSub               Sub
	provideNetworkModeChangeListenerSub        Sub
	windowMonitorEventListenerSub              func()
	tunnelChangeListenerSub                    Sub
	contractStatusChangeListenerSub            Sub
	windowStatusChangeListenerSub              Sub
	extenderStatusChangeListenerSub            Sub
	extenderProvideStatusChangeListenerSub     Sub
	clientLimitStatusChangeListenerSub         Sub
	exitFilterStatusChangeListenerSub          Sub
	optimizeStatusChangeListenerSub            Sub
	uniqueIpRotationStateChangeListenerSub     Sub
	provideShareStatusChangeListenerSub        Sub
	hotspotProxyStatusChangeListenerSub        Sub
	hotspotProxyDevicesChangeListenerSub       Sub
	hotspotProxyDeviceEventListenerSub         Sub
	postQuantumUnavailableChangeListenerSub    Sub
	transportDelayChangeListenerSub            Sub
	blockActionWindowChangeListenerSub         Sub
	dnsLookupWindowChangeListenerSub           Sub
	blockStatsChangeListenerSub                Sub
	blockActionOverridesChangeListenerSub      Sub
	transportSettingsChangeListenerSub         Sub
	providerTransportSettingsChangeListenerSub Sub
	packetStatsChangeListenerSub               Sub
	egressContractStatsChangeListenerSub       Sub
	egressContractDetailsChangeListenerSub     Sub
	ingressContractStatsChangeListenerSub      Sub
	ingressContractDetailsChangeListenerSub    Sub
	dnsResolverSettingsChangeListenerSub       Sub
	dnsResolverStatusChangeListenerSub         Sub
	networkPeersChangeListenerSub              Sub
	// the remote's bridge status listeners (device_sidecar_channel.go): re-added at each sync and removed with the
	// service, as the others are
	bridgeStatusChangeListenerIds map[connect.Id]bool
	bridgeStatusChangeListenerSub Sub

	providerPacketStatsChangeListenerSub            Sub
	providerEgressContractStatsChangeListenerSub    Sub
	providerEgressContractDetailsChangeListenerSub  Sub
	providerIngressContractStatsChangeListenerSub   Sub
	providerIngressContractDetailsChangeListenerSub Sub

	// the subscriptions that push the provider state to a remote that asked
	// for it (DeviceRemoteSyncRequest.ProviderStateListener), nil while it
	// has not
	providerStateSubs []Sub

	service *rpcClient

	// the remote takes the block action window as deltas
	// (DeviceRemoteSyncRequest.BlockActionWindowDeltas)
	blockActionWindowDeltas bool
	// what the remote last took of the block action window, and the sequence
	// the next window sent is numbered by. Only sendLoop reads and writes them
	// (device_rpc_block_action_window.go).
	blockActionWindowSent     *blockActionWindowSent
	blockActionWindowSequence uint64
	// the same for the dns lookup window
	// (DeviceRemoteSyncRequest.DnsLookupWindowDeltas,
	// device_rpc_dns_lookup_window.go)
	dnsLookupWindowDeltas   bool
	dnsLookupWindowSent     *dnsLookupWindowSent
	dnsLookupWindowSequence uint64
	// the remote takes api answers in pieces
	// (DeviceRemoteSyncRequest.HttpResponseChunks, device_rpc_http_chunk.go)
	httpResponseChunks bool

	// reverse notification delivery (see sendLoop). producers enqueue and
	// return; the blocking rpc runs on sendLoop, off stateLock, coalescing by
	// key so a slow or suspended app cannot build unbounded backlog.
	sendMu                 sync.Mutex
	sendPending            map[string]func()
	sendOrder              []string
	sendSignal             chan struct{}
	sendWindowMonitorEvent *DeviceRemoteWindowMonitorEvent

	// Separately bounds fetch and delivery stages so a slow/suspended app cannot
	// pile up request/response buffers (HttpPostRaw / HttpGetRaw).
	httpSem         chan struct{}
	httpDeliverySem chan struct{}
	workers         sync.WaitGroup
	done            chan struct{}
}

func newDeviceLocalRpc(
	ctx context.Context,
	conn net.Conn,
	reverseConn net.Conn,
	deviceLocal *DeviceLocal,
	settings *deviceRpcSettings,
) *DeviceLocalRpc {
	cancelCtx, cancel := context.WithCancel(ctx)

	deviceLocalRpc := &DeviceLocalRpc{
		ctx:                                        cancelCtx,
		cancel:                                     cancel,
		conn:                                       conn,
		reverseConn:                                reverseConn,
		deviceLocal:                                deviceLocal,
		egressSecurityPolicy:                       deviceLocal.egressSecurityPolicy(),
		ingressSecurityPolicy:                      deviceLocal.ingressSecurityPolicy(),
		settings:                                   settings,
		canShowRatingDialogChangeListenerIds:       map[connect.Id]bool{},
		canPromptIntroFunnelChangeListenerIds:      map[connect.Id]bool{},
		allowForegroundChangeListenerIds:           map[connect.Id]bool{},
		canReferChangeListenerIds:                  map[connect.Id]bool{},
		provideModeChangeListenerIds:               map[connect.Id]bool{},
		provideChangeListenerIds:                   map[connect.Id]bool{},
		provideControlModeChangeListenerIds:        map[connect.Id]bool{},
		performanceProfileChangeListenerIds:        map[connect.Id]bool{},
		providerIdentityChangeListenerIds:          map[connect.Id]bool{},
		provideNetworkModeChangeListenerIds:        map[connect.Id]bool{},
		providePausedChangeListenerIds:             map[connect.Id]bool{},
		offlineChangeListenerIds:                   map[connect.Id]bool{},
		vpnInterfaceWhileOfflineChangeListenerIds:  map[connect.Id]bool{},
		connectChangeListenerIds:                   map[connect.Id]bool{},
		routeLocalChangeListenerIds:                map[connect.Id]bool{},
		blockerEnabledChangeListenerIds:            map[connect.Id]bool{},
		connectLocationChangeListenerIds:           map[connect.Id]bool{},
		defaultLocationChangeListenerIds:           map[connect.Id]bool{},
		provideSecretKeysListenerIds:               map[connect.Id]bool{},
		windowMonitorEventListenerIds:              map[connect.Id]map[connect.Id]bool{},
		tunnelChangeListenerIds:                    map[connect.Id]bool{},
		contractStatusChangeListenerIds:            map[connect.Id]bool{},
		windowStatusChangeListenerIds:              map[connect.Id]bool{},
		extenderStatusChangeListenerIds:            map[connect.Id]bool{},
		extenderProvideStatusChangeListenerIds:     map[connect.Id]bool{},
		clientLimitStatusChangeListenerIds:         map[connect.Id]bool{},
		exitFilterStatusChangeListenerIds:          map[connect.Id]bool{},
		optimizeStatusChangeListenerIds:            map[connect.Id]bool{},
		uniqueIpRotationStateChangeListenerIds:     map[connect.Id]bool{},
		provideShareStatusChangeListenerIds:        map[connect.Id]bool{},
		hotspotProxyStatusChangeListenerIds:        map[connect.Id]bool{},
		hotspotProxyDevicesChangeListenerIds:       map[connect.Id]bool{},
		hotspotProxyDeviceEventListenerIds:         map[connect.Id]bool{},
		postQuantumUnavailableChangeListenerIds:    map[connect.Id]bool{},
		transportDelayChangeListenerIds:            map[connect.Id]bool{},
		blockActionWindowChangeListenerIds:         map[connect.Id]bool{},
		dnsLookupWindowChangeListenerIds:           map[connect.Id]bool{},
		blockStatsChangeListenerIds:                map[connect.Id]bool{},
		blockActionOverridesChangeListenerIds:      map[connect.Id]bool{},
		transportSettingsChangeListenerIds:         map[connect.Id]bool{},
		providerTransportSettingsChangeListenerIds: map[connect.Id]bool{},
		packetStatsChangeListenerIds:               map[connect.Id]bool{},
		egressContractStatsChangeListenerIds:       map[connect.Id]bool{},
		egressContractDetailsChangeListenerIds:     map[connect.Id]bool{},
		ingressContractStatsChangeListenerIds:      map[connect.Id]bool{},
		ingressContractDetailsChangeListenerIds:    map[connect.Id]bool{},
		dnsResolverSettingsChangeListenerIds:       map[connect.Id]bool{},
		dnsResolverStatusChangeListenerIds:         map[connect.Id]bool{},
		networkPeersChangeListenerIds:              map[connect.Id]bool{},
		bridgeStatusChangeListenerIds:              map[connect.Id]bool{},
		localWindowIds:                             map[connect.Id]connect.Id{},
		sendPending:                                map[string]func(){},
		sendSignal:                                 make(chan struct{}, 1),
		done:                                       make(chan struct{}),

		providerPacketStatsChangeListenerIds:            map[connect.Id]bool{},
		providerEgressContractStatsChangeListenerIds:    map[connect.Id]bool{},
		providerEgressContractDetailsChangeListenerIds:  map[connect.Id]bool{},
		providerIngressContractStatsChangeListenerIds:   map[connect.Id]bool{},
		providerIngressContractDetailsChangeListenerIds: map[connect.Id]bool{},
	}
	deviceLocalRpc.networkSessionsSub = deviceLocal.GetApi().AddNetworkSessionsChangeListener(deviceLocalRpc)
	deviceLocalRpc.httpSem = make(chan struct{}, settings.httpMaxConcurrent())
	deviceLocalRpc.httpDeliverySem = make(chan struct{}, settings.httpMaxConcurrent())

	go connect.HandleError(deviceLocalRpc.run, cancel)
	return deviceLocalRpc
}

// gobServerCodec is the net/rpc gob server codec. It lets run() serve forward rpc
// one request at a time via server.ServeRequest so handler panics can be
// recovered (see run()).
type gobServerCodec struct {
	rwc    net.Conn
	dec    *gob.Decoder
	enc    *gob.Encoder
	encBuf *bufio.Writer
	closed bool
}

func newGobServerCodec(conn net.Conn) *gobServerCodec {
	buf := bufio.NewWriter(conn)
	return &gobServerCodec{
		rwc:    conn,
		dec:    gob.NewDecoder(conn),
		enc:    gob.NewEncoder(buf),
		encBuf: buf,
	}
}

func (self *gobServerCodec) ReadRequestHeader(r *deviceRpcRequest) error {
	return self.dec.Decode(r)
}

func (self *gobServerCodec) ReadRequestBody(body any) error {
	return self.dec.Decode(body)
}

func (self *gobServerCodec) WriteResponse(r *deviceRpcResponse, body any) (err error) {
	if err = self.enc.Encode(r); err != nil {
		if self.encBuf.Flush() == nil {
			// couldn't encode the header; close to signal the broken connection
			self.Close()
		}
		return
	}
	if err = self.enc.Encode(body); err != nil {
		if self.encBuf.Flush() == nil {
			self.Close()
		}
		return
	}
	return self.encBuf.Flush()
}

func (self *gobServerCodec) Close() error {
	if self.closed {
		return nil
	}
	self.closed = true
	return self.rwc.Close()
}

func (self *DeviceLocalRpc) run() {
	defer func() {
		self.cancel()
		if self.networkSessionsSub != nil {
			self.networkSessionsSub.Close()
		}
		self.sockets.close()
		self.subprotocols.close()
		self.conn.Close()
		self.reverseConn.Close()
		self.workers.Wait()
		self.sockets.workers.Wait()
		close(self.done)
	}()
	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		defer self.conn.Close()
		select {
		case <-self.ctx.Done():
		}
	}, self.cancel)

	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		self.sendLoop()
	}, self.cancel)

	methods := deviceLocalRpcMethods()
	if self.settings.DisableHostedIncompatible {
		methods = hostedDeviceLocalRpcMethods()
	}
	server := newDeviceRpcServer("DeviceLocalRpc", self, methods)
	// Serve forward rpc one request at a time (the methods are intended to run on
	// a single goroutine) wrapped in HandleError. The server does NOT recover handler
	// panics — without this, a panic in any served method (or in the core code it
	// calls) crashes the whole network extension. ServeRequest runs the call
	// synchronously, so a panic surfaces here, is recovered, and serving continues
	// with the next request instead of taking down the process. The connection is
	// closed (and ServeRequest unblocked) on ctx cancel by the goroutine above.
	codec := newGobServerCodec(self.conn)
	for self.ctx.Err() == nil {
		var serveErr error
		connect.HandleError(func() {
			serveErr = server.ServeRequest(codec)
		})
		if serveErr != nil {
			if strings.HasPrefix(serveErr.Error(), "rpc: can't find method ") {
				// an older peer answering a newer optional method: the server has
				// already sent the error response and the connection is healthy,
				// so keep serving instead of tearing down the session. This must
				// stay a string prefix check: rpcMissingMethodError matches an
				// deviceRpcServerError, which only exists on the client side of
				// the rpc; the server returns a plain errors.New here, so an
				// errors.As test would never match and every miss would break
				// through and close the connection.
				continue
			}
			// connection closed or unrecoverable codec error
			break
		}
	}
	self.deviceLocal.log.Infof("[dlrcp]server conn done")

	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closeService()
	}()
}

// must be called with state lock
func (self *DeviceLocalRpc) closeService() {
	if self.service != nil {
		self.service.Close()
		self.service = nil
	}

	self.removeProviderStateListenerWithLock()

	// remove listeners
	for canShowRatingDialogChangeListenerId := range self.canShowRatingDialogChangeListenerIds {
		self.removeCanShowRatingDialogChangeListener(canShowRatingDialogChangeListenerId)
	}
	for canPromptIntroFunnelChangeListenerId := range self.canPromptIntroFunnelChangeListenerIds {
		self.removeCanPromptIntroFunnelChangeListener(canPromptIntroFunnelChangeListenerId)
	}
	for allowForegroundChangeListenerId := range self.allowForegroundChangeListenerIds {
		self.removeAllowForegroundChangeListener(allowForegroundChangeListenerId)
	}
	for canReferChangeListenerId := range self.canReferChangeListenerIds {
		self.removeCanReferChangeListener(canReferChangeListenerId)
	}
	for provideModeChangeListenerId := range self.provideModeChangeListenerIds {
		self.removeProvideModeChangeListener(provideModeChangeListenerId)
	}
	for provideChangeListenerId, _ := range self.provideChangeListenerIds {
		self.removeProvideChangeListener(provideChangeListenerId)
	}
	for provideControlModeChangeListenerId, _ := range self.provideControlModeChangeListenerIds {
		self.removeProvideControlModeChangeListener(provideControlModeChangeListenerId)
	}
	for performanceProfileChangeListenerId, _ := range self.performanceProfileChangeListenerIds {
		self.removePerformanceProfileChangeListener(performanceProfileChangeListenerId)
	}
	for providerIdentityChangeListenerId, _ := range self.providerIdentityChangeListenerIds {
		self.removeProviderIdentityChangeListener(providerIdentityChangeListenerId)
	}
	for providePausedChangeListenerId, _ := range self.providePausedChangeListenerIds {
		self.removeProvidePausedChangeListener(providePausedChangeListenerId)
	}
	for provideNetworkModeChangeListenerId, _ := range self.provideNetworkModeChangeListenerIds {
		self.removeProvideNetworkModeChangeListener(provideNetworkModeChangeListenerId)
	}
	for offlineChangeListenerId, _ := range self.offlineChangeListenerIds {
		self.removeOfflineChangeListener(offlineChangeListenerId)
	}
	for vpnInterfaceWhileOfflineChangeListenerId := range self.vpnInterfaceWhileOfflineChangeListenerIds {
		self.removeVpnInterfaceWhileOfflineChangeListener(vpnInterfaceWhileOfflineChangeListenerId)
	}
	for connectChangeListenerId, _ := range self.connectChangeListenerIds {
		self.removeConnectChangeListener(connectChangeListenerId)
	}
	for routeLocalChangeListenerId, _ := range self.routeLocalChangeListenerIds {
		self.removeRouteLocalChangeListener(routeLocalChangeListenerId)
	}
	for blockerEnabledChangeListenerId, _ := range self.blockerEnabledChangeListenerIds {
		self.removeBlockerEnabledChangeListener(blockerEnabledChangeListenerId)
	}
	for connectLocationChangeListenerId, _ := range self.connectLocationChangeListenerIds {
		self.removeConnectLocationChangeListener(connectLocationChangeListenerId)
	}
	for defaultLocationChangeListenerId := range self.defaultLocationChangeListenerIds {
		self.removeDefaultLocationChangeListener(defaultLocationChangeListenerId)
	}
	for provideSecretKeysListenerId, _ := range self.provideSecretKeysListenerIds {
		self.removeProvideSecretKeysListener(provideSecretKeysListenerId)
	}
	for tunnelChangeListenerId, _ := range self.tunnelChangeListenerIds {
		self.removeTunnelChangeListener(tunnelChangeListenerId)
	}
	for contractStatusChangeListenerId, _ := range self.contractStatusChangeListenerIds {
		self.removeContractStatusChangeListener(contractStatusChangeListenerId)
	}
	for windowStatusChangeListenerId, _ := range self.windowStatusChangeListenerIds {
		self.removeWindowStatusChangeListener(windowStatusChangeListenerId)
	}
	for extenderStatusChangeListenerId, _ := range self.extenderStatusChangeListenerIds {
		self.removeExtenderStatusChangeListener(extenderStatusChangeListenerId)
	}
	for extenderProvideStatusChangeListenerId, _ := range self.extenderProvideStatusChangeListenerIds {
		self.removeExtenderProvideStatusChangeListener(extenderProvideStatusChangeListenerId)
	}
	for clientLimitStatusChangeListenerId := range self.clientLimitStatusChangeListenerIds {
		self.removeClientLimitStatusChangeListenerWithLock(clientLimitStatusChangeListenerId)
	}
	for exitFilterStatusChangeListenerId := range self.exitFilterStatusChangeListenerIds {
		self.removeExitFilterStatusChangeListenerWithLock(exitFilterStatusChangeListenerId)
	}
	for optimizeStatusChangeListenerId := range self.optimizeStatusChangeListenerIds {
		self.removeOptimizeStatusChangeListenerWithLock(optimizeStatusChangeListenerId)
	}
	for uniqueIpRotationStateChangeListenerId := range self.uniqueIpRotationStateChangeListenerIds {
		self.removeUniqueIpRotationStateChangeListenerWithLock(uniqueIpRotationStateChangeListenerId)
	}
	for provideShareStatusChangeListenerId := range self.provideShareStatusChangeListenerIds {
		self.removeProvideShareStatusChangeListenerWithLock(provideShareStatusChangeListenerId)
	}
	for hotspotProxyStatusChangeListenerId := range self.hotspotProxyStatusChangeListenerIds {
		self.removeHotspotProxyStatusChangeListenerWithLock(hotspotProxyStatusChangeListenerId)
	}
	for hotspotProxyDevicesChangeListenerId := range self.hotspotProxyDevicesChangeListenerIds {
		self.removeHotspotProxyDevicesChangeListenerWithLock(hotspotProxyDevicesChangeListenerId)
	}
	for hotspotProxyDeviceEventListenerId := range self.hotspotProxyDeviceEventListenerIds {
		self.removeHotspotProxyDeviceEventListenerWithLock(hotspotProxyDeviceEventListenerId)
	}
	for postQuantumUnavailableChangeListenerId := range self.postQuantumUnavailableChangeListenerIds {
		self.removePostQuantumUnavailableChangeListenerWithLock(postQuantumUnavailableChangeListenerId)
	}
	for transportDelayChangeListenerId := range self.transportDelayChangeListenerIds {
		self.removeTransportDelayChangeListenerWithLock(transportDelayChangeListenerId)
	}
	for blockActionWindowChangeListenerId, _ := range self.blockActionWindowChangeListenerIds {
		self.removeBlockActionWindowChangeListener(blockActionWindowChangeListenerId)
	}
	for dnsLookupWindowChangeListenerId := range self.dnsLookupWindowChangeListenerIds {
		self.removeDnsLookupWindowChangeListenerWithLock(dnsLookupWindowChangeListenerId)
	}
	for blockStatsChangeListenerId, _ := range self.blockStatsChangeListenerIds {
		self.removeBlockStatsChangeListener(blockStatsChangeListenerId)
	}
	for blockActionOverridesChangeListenerId, _ := range self.blockActionOverridesChangeListenerIds {
		self.removeBlockActionOverridesChangeListener(blockActionOverridesChangeListenerId)
	}
	for transportSettingsChangeListenerId := range self.transportSettingsChangeListenerIds {
		self.removeTransportSettingsChangeListener(transportSettingsChangeListenerId)
	}
	for providerTransportSettingsChangeListenerId := range self.providerTransportSettingsChangeListenerIds {
		self.removeProviderTransportSettingsChangeListener(providerTransportSettingsChangeListenerId)
	}
	for packetStatsChangeListenerId, _ := range self.packetStatsChangeListenerIds {
		self.removePacketStatsChangeListener(packetStatsChangeListenerId)
	}
	for egressContractStatsChangeListenerId, _ := range self.egressContractStatsChangeListenerIds {
		self.removeEgressContractStatsChangeListener(egressContractStatsChangeListenerId)
	}
	for egressContractDetailsChangeListenerId, _ := range self.egressContractDetailsChangeListenerIds {
		self.removeEgressContractDetailsChangeListener(egressContractDetailsChangeListenerId)
	}
	for ingressContractStatsChangeListenerId, _ := range self.ingressContractStatsChangeListenerIds {
		self.removeIngressContractStatsChangeListener(ingressContractStatsChangeListenerId)
	}
	for ingressContractDetailsChangeListenerId, _ := range self.ingressContractDetailsChangeListenerIds {
		self.removeIngressContractDetailsChangeListener(ingressContractDetailsChangeListenerId)
	}
	for providerPacketStatsChangeListenerId, _ := range self.providerPacketStatsChangeListenerIds {
		self.removeProviderPacketStatsChangeListener(providerPacketStatsChangeListenerId)
	}
	for providerEgressContractStatsChangeListenerId, _ := range self.providerEgressContractStatsChangeListenerIds {
		self.removeProviderEgressContractStatsChangeListener(providerEgressContractStatsChangeListenerId)
	}
	for providerEgressContractDetailsChangeListenerId, _ := range self.providerEgressContractDetailsChangeListenerIds {
		self.removeProviderEgressContractDetailsChangeListener(providerEgressContractDetailsChangeListenerId)
	}
	for providerIngressContractStatsChangeListenerId, _ := range self.providerIngressContractStatsChangeListenerIds {
		self.removeProviderIngressContractStatsChangeListener(providerIngressContractStatsChangeListenerId)
	}
	for providerIngressContractDetailsChangeListenerId, _ := range self.providerIngressContractDetailsChangeListenerIds {
		self.removeProviderIngressContractDetailsChangeListener(providerIngressContractDetailsChangeListenerId)
	}
	for dnsResolverSettingsChangeListenerId, _ := range self.dnsResolverSettingsChangeListenerIds {
		self.removeDnsResolverSettingsChangeListener(dnsResolverSettingsChangeListenerId)
	}
	for dnsResolverStatusChangeListenerId := range self.dnsResolverStatusChangeListenerIds {
		self.removeDnsResolverStatusChangeListenerWithLock(dnsResolverStatusChangeListenerId)
	}
	for networkPeersChangeListenerId, _ := range self.networkPeersChangeListenerIds {
		self.removeNetworkPeersChangeListener(networkPeersChangeListenerId)
	}
	for bridgeStatusChangeListenerId := range self.bridgeStatusChangeListenerIds {
		self.removeBridgeStatusChangeListenerWithLock(bridgeStatusChangeListenerId)
	}
	for windowId, windowMonitorEventListenerIds := range self.windowMonitorEventListenerIds {
		for windowMonitorEventListenerId, _ := range windowMonitorEventListenerIds {
			windowListenerId := DeviceRemoteWindowListenerId{
				WindowId:   windowId,
				ListenerId: windowMonitorEventListenerId,
			}
			self.removeWindowMonitorEventListener(windowListenerId)
		}
	}
}

// --- reverse notification delivery ---
//
// Reverse rpcs (DeviceRemoteRpc.*) are fire-and-forget calls into the app,
// produced by connect workers and core-device listener callbacks. Producers must
// not block, and the calls must not run while holding stateLock.
//
// State notifications (the *Changed calls and the window monitor event) are
// delivered by sendLoop: producers enqueue and return immediately, and the
// (blocking) rpc runs on sendLoop, off the producer path and off stateLock. They
// coalesce by key (last value wins) so a slow or suspended app cannot build
// unbounded backlog.
//
// The device calls its listeners after it releases its lock, so two changes made
// at once can reach this session in either order. A listener of a setting, which
// more than one caller writes, or of the contract status therefore reports the
// device's value as it reads it here under stateLock, as SyncReverse does, and
// not the one it was handed: whichever change reports last reports the latest
// value.
//
// Http responses are delivered directly on their own per-request goroutine (see
// HttpPostRaw / HttpGetRaw), not through sendLoop, so a slow state notification
// can never delay an http response and vice versa.
//
// Delivery blocks (see reverseCall / notifyBlocking): a slow app — e.g. one whose
// callback buffer is full — applies back pressure rather than failing, so a
// transiently slow app never tears down the reverse rpc and flaps the tunnel.
// (State coalescing means back pressure just sheds intermediate values.) The
// reverse rpc (== the tunnel) is torn down only on a real transport error; a dead
// or suspended app is reaped by the transport keepalive, which surfaces as such
// an error.

// enqueueReverse schedules op for delivery by sendLoop, coalescing by key so the
// latest op for a key replaces any prior pending op (last value wins). Never
// blocks and never touches stateLock.
func (self *DeviceLocalRpc) enqueueReverse(key string, op func()) {
	self.sendMu.Lock()
	if _, ok := self.sendPending[key]; !ok {
		self.sendOrder = append(self.sendOrder, key)
	}
	self.sendPending[key] = op
	self.sendMu.Unlock()

	select {
	case self.sendSignal <- struct{}{}:
	default:
	}
}

// reverseNotify enqueues a coalescing fire-and-forget reverse rpc keyed by the
// method name (last value wins). Correct for the *Changed notifications, which
// each carry the current value of one piece of state.
func (self *DeviceLocalRpc) reverseNotify(name string, arg any) {
	self.enqueueReverse(name, func() {
		self.reverseCall(name, arg)
	})
}

// sendLoop delivers enqueued reverse rpcs serially in fifo order. A delivery
// blocks until the app acks it (back pressure); while it does, further events
// coalesce in the queue rather than blocking producers.
func (self *DeviceLocalRpc) sendLoop() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.sendSignal:
		}
		for {
			self.sendMu.Lock()
			if len(self.sendOrder) == 0 {
				self.sendMu.Unlock()
				break
			}
			key := self.sendOrder[0]
			self.sendOrder = self.sendOrder[1:]
			op := self.sendPending[key]
			delete(self.sendPending, key)
			self.sendMu.Unlock()

			if op != nil {
				op()
			}

			select {
			case <-self.ctx.Done():
				return
			default:
			}
		}
	}
}

// reverseCall performs a fire-and-forget reverse rpc without holding stateLock
// across the (blocking) call. Delivery blocks (notifyBlocking): a slow app
// applies back pressure rather than failing, so a transiently slow app never
// flaps the tunnel. The service is torn down only on a real transport error — a
// dead or suspended app is reaped by the transport keepalive, which surfaces as
// an error here (a dead reverse rpc is a dead tunnel). Called from sendLoop
// (state notifications) and directly from the http handler goroutines (http
// responses).
func (self *DeviceLocalRpc) reverseCall(name string, arg any) {
	self.stateLock.Lock()
	service := self.service
	self.stateLock.Unlock()

	if service == nil {
		return
	}

	var void RpcVoid
	self.reverseCallOn(service, name, arg, &void)
}

// reverseCallOn is reverseCall on a service the caller read, with the reply
// the method answers. Reports whether the call was delivered; a transport
// error tears down service if it is still the live one.
func (self *DeviceLocalRpc) reverseCallOn(service *rpcClient, name string, arg any, reply any) bool {
	logRpcCall(service, name)
	if err := service.callBlocking(name, arg, reply); err != nil {
		self.reverseFailed(service, name, err)
		return false
	}
	return true
}

// A reverse call on service ended with a transport error: tears service down
// if it is still the live one.
func (self *DeviceLocalRpc) reverseFailed(service *rpcClient, name string, err error) {
	service.log.Infof("[rpc]%s err = %s", name, err)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// only tear down if this is still the live service; a concurrent
	// closeService or SyncReverse may have already replaced it
	if self.service == service {
		self.closeService()
	}
}

// enqueueWindowMonitorEvent coalesces window monitor events. Unlike the
// *Changed notifications these are not pure last-value: each carries provider
// events keyed by clientId plus a reset flag for a full snapshot. Coalescing
// therefore merges rather than replaces — provider events are last-value per
// clientId, matching how the monitor itself coalesces them — so no provider
// transition is dropped under back pressure. A reset replaces accumulated state.
func (self *DeviceLocalRpc) enqueueWindowMonitorEvent(event *DeviceRemoteWindowMonitorEvent) {
	const key = "DeviceRemoteRpc.WindowMonitorEventCallback"

	self.sendMu.Lock()
	if self.sendWindowMonitorEvent == nil || event.Reset {
		// own the maps outright so later in-place merges never mutate a map held
		// by the connect window monitor (or by an in-flight delivery being encoded)
		event.WindowIds = maps.Clone(event.WindowIds)
		event.ProviderEvents = maps.Clone(event.ProviderEvents)
		self.sendWindowMonitorEvent = event
	} else {
		merged := self.sendWindowMonitorEvent
		merged.WindowExpandEvent = event.WindowExpandEvent
		if merged.WindowIds == nil {
			merged.WindowIds = map[connect.Id]bool{}
		}
		for windowId := range event.WindowIds {
			merged.WindowIds[windowId] = true
		}
		if merged.ProviderEvents == nil {
			merged.ProviderEvents = map[connect.Id]*connect.ProviderEvent{}
		}
		for clientId, providerEvent := range event.ProviderEvents {
			merged.ProviderEvents[clientId] = providerEvent
		}
	}
	if _, ok := self.sendPending[key]; !ok {
		self.sendOrder = append(self.sendOrder, key)
	}
	self.sendPending[key] = func() {
		self.sendMu.Lock()
		merged := self.sendWindowMonitorEvent
		self.sendWindowMonitorEvent = nil
		self.sendMu.Unlock()
		if merged != nil {
			self.reverseCall(key, merged)
		}
	}
	self.sendMu.Unlock()

	select {
	case self.sendSignal <- struct{}{}:
	default:
	}
}

func (self *DeviceLocalRpc) state() DeviceRemoteState {
	state := DeviceRemoteState{}

	state.CanShowRatingDialog.Set(self.deviceLocal.GetCanShowRatingDialog())
	state.CanPromptIntroFunnel.Set(self.deviceLocal.GetCanPromptIntroFunnel())
	state.ProvideControlMode.Set(self.deviceLocal.GetProvideControlMode())
	state.CanRefer.Set(self.deviceLocal.GetCanRefer())
	state.AllowForeground.Set(self.deviceLocal.GetAllowForeground())
	state.RouteLocal.Set(self.deviceLocal.GetRouteLocal())
	state.BlockerEnabled.Set(self.deviceLocal.GetBlockerEnabled())
	state.LoadProvideSecretKeys.Set(self.deviceLocal.GetProvideSecretKeys().getAll())
	state.ProvideMode.Set(self.deviceLocal.GetProvideMode())
	state.ProvideNetworkMode.Set(self.deviceLocal.GetProvideNetworkMode())
	state.ProvideExtender.Set(self.deviceLocal.GetProvideExtender())
	state.MeasurementsEnabled.Set(self.deviceLocal.GetMeasurementsEnabled())
	state.ProvideExtenderPortMapping.Set(self.deviceLocal.GetProvideExtenderPortMapping())
	state.AlwaysUseExtenders.Set(self.deviceLocal.GetAlwaysUseExtenders())
	state.ProvideShareLimits.Set(self.deviceLocal.GetProvideShareLimits())
	state.ProvidePaused.Set(self.deviceLocal.GetProvidePaused())
	state.Offline.Set(self.deviceLocal.GetOffline())
	state.VpnInterfaceWhileOffline.Set(self.deviceLocal.GetVpnInterfaceWhileOffline())
	state.PerformanceProfile.Set(self.deviceLocal.GetPerformanceProfile())
	state.Location.Set(newDeviceRemoteConnectLocation(self.deviceLocal.GetConnectLocation()))
	state.DefaultLocation.Set(newDeviceRemoteDefaultLocation(self.deviceLocal.GetDefaultLocation()))
	state.TunnelStarted.Set(self.deviceLocal.GetTunnelStarted())
	state.BlockActionOverrides.Set(newBlockActionOverridesRpc(self.deviceLocal.GetBlockActionOverrides()))
	state.DnsResolverSettings.Set(newDnsResolverSettingsRpc(self.deviceLocal.GetDnsResolverSettings()))
	state.TransportSettings.Set(newTransportSettingsRpc(self.deviceLocal.GetTransportSettings(), false))
	state.ProviderTransportSettings.Set(newTransportSettingsRpc(self.deviceLocal.GetProviderTransportSettings(), true))
	state.TransportStatus.Set(newTransportStatusRpc(self.deviceLocal.GetTransportStatus()))
	state.ProviderTransportStatus.Set(newTransportStatusRpc(self.deviceLocal.GetProviderTransportStatus()))
	// the effective reliability settings (the override when one is set, the
	// shipped defaults otherwise, and nil when the local has no multi
	// client); lands in the remote's last known state. This is RESPONSE
	// state: its nil says "nothing in force", not "reset the override" --
	// see the `DeviceRemoteState.ReliabilitySettings` note
	state.ReliabilitySettings.Set(self.deviceLocal.GetReliabilitySettings())
	state.AutomaticOptimize.Set(self.deviceLocal.GetAutomaticOptimize())

	state.ConnectEnabled.Set(self.deviceLocal.GetConnectEnabled())
	state.ProvideEnabled.Set(self.deviceLocal.GetProvideEnabled())
	state.EgressSecurityPolicyStats.Set(self.egressSecurityPolicy.Stats(false))
	state.IngressSecurityPolicyStats.Set(self.ingressSecurityPolicy.Stats(false))
	state.ContractStatus.Set(self.deviceLocal.GetContractStatus())
	state.WindowStatus.Set(self.deviceLocal.GetWindowStatus())

	// InitProvideSecretKeys, RemoveDestination, Destination, Shuffle,
	// ResetEgressSecurityPolicyStats, ResetIngressSecurityPolicyStats and
	// ExtenderReset are one-shot commands applied during sync, not queryable
	// local state, so they stay unset. The current connect location is reported via Location.

	if self.settings.DisableHostedIncompatible {
		// the one list of what a hosted device tells
		return deviceRemoteStateOfFields(state, hostedDeviceToldStateFieldNames)
	}
	return state
}

func (self *DeviceLocalRpc) Sync(
	syncRequest *DeviceRemoteSyncRequest,
	syncResponse **DeviceRemoteSyncResponse,
) error {
	/*
		defer func() {
			if r := recover(); r != nil {
				// debug.PrintStack()
				// panic(r)

				*syncResponse = &DeviceRemoteSyncResponse{
			 		// WindowIds: self.windowIds(),
			 		// RpcPublicKey: "test",
			 		Error: fmt.Sprintf("%v", r),
			 	}
			 	returnErr = r.(error)
			}
		}()
	*/

	// reject a remote built against an incompatible rpc wire version before any
	// side effect — before applying its state below and before it can register
	// listeners. The remote and the local are separately deployed artifacts on
	// the hosted path, and gob fails QUIETLY across an incompatible struct
	// change (a renamed field decodes as its zero value, with no error
	// anywhere), so a mismatched remote must be rejected outright rather than
	// left to half-apply a state it misread. Same handling as the instance
	// mismatch below: the remote surfaces syncResponse.Error, stays unsynced,
	// and reconnects paced.
	if syncRequest.RpcVersion != 0 && syncRequest.RpcVersion != DeviceRpcVersion {
		self.deviceLocal.log.Infof(
			"[dlrpc]sync rejected: remote rpc version %d, local is %d",
			syncRequest.RpcVersion, DeviceRpcVersion,
		)
		*syncResponse = &DeviceRemoteSyncResponse{
			Error: fmt.Sprintf(
				"device rpc version mismatch: remote is %d, local is %d",
				syncRequest.RpcVersion, DeviceRpcVersion,
			),
		}
		return nil
	}

	// reject a remote built for a different device instance before any side
	// effect — before applying its state below and before it can register
	// listeners. The remote surfaces syncResponse.Error, stays unsynced, and
	// reconnects paced, so a foreign listener on a reused address is loud and
	// recoverable rather than a silent wrong-device pairing.
	if syncRequest.InstanceId != (connect.Id{}) && syncRequest.InstanceId != self.deviceLocal.instanceId {
		self.deviceLocal.log.Infof(
			"[dlrpc]sync rejected: remote expects instance %s, local is %s",
			syncRequest.InstanceId, self.deviceLocal.instanceId,
		)
		*syncResponse = &DeviceRemoteSyncResponse{
			Error: fmt.Sprintf(
				"device instance mismatch: remote expects %s, local is %s",
				syncRequest.InstanceId, self.deviceLocal.instanceId,
			),
		}
		return nil
	}

	// Preference notifications may reenter Sync or other service-locked methods.
	// Defer their publication before the unlock defer, so both success and
	// error paths release the service lock before transferring control.
	var preferenceNotifications []func()
	defer func() {
		for _, notify := range preferenceNotifications {
			notify()
		}
	}()
	applyPreference := func(notify func(), err error) error {
		if notify != nil {
			preferenceNotifications = append(preferenceNotifications, notify)
		}
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.closeService()

	// apply state adjustments

	state := syncRequest.State

	// the hosted-incompatible fields (route local, provide settings, transport
	// settings, dns resolver settings, tunnel/vpn) are guarded: skipped here at
	// the rpc layer, and hard-guarded again inside DeviceLocal. The remote's
	// getters/listeners still see the real device state, so a hosted device
	// keeps its platform-owned values.
	hostedIncompatible := self.settings.DisableHostedIncompatible
	if hostedIncompatible {
		// the one list of what a hosted device applies
		state = deviceRemoteStateOfFields(state, hostedDeviceRemoteStateFieldNames)
	}

	if state.CanShowRatingDialog.IsSet {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("can-show-rating-dialog", state.CanShowRatingDialog.Value)); err != nil {
			return err
		}
	}
	if state.CanPromptIntroFunnel.IsSet {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("can-prompt-intro-funnel", state.CanPromptIntroFunnel.Value)); err != nil {
			return err
		}
	}
	if state.AllowForeground.IsSet {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("allow-foreground", state.AllowForeground.Value)); err != nil {
			return err
		}
	}
	if state.CanRefer.IsSet {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("can-refer", state.CanRefer.Value)); err != nil {
			return err
		}
	}
	if state.RouteLocal.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("route-local", state.RouteLocal.Value)); err != nil {
			return err
		}
	}
	// the level the app chose, applied in the process that writes the logs
	// worth raising it for -- on ios the network extension. The device
	// commits it in its own local state when autosave is enabled, so a later
	// explicit Load can restore it without another app sync.
	if state.LogVerbosity.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("log-verbosity", state.LogVerbosity.Value)); err != nil {
			return err
		}
	}
	// the family the app chose, applied in the process that dials the control
	// plane while the tunnel is up -- on ios the network extension. The device
	// commits it in its own local state when autosave is enabled. The manager's
	// separate pre-login family-policy restore remains unchanged.
	if state.ControlIpFamilyPolicy.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("control-ip-family-policy", state.ControlIpFamilyPolicy.Value)); err != nil {
			return err
		}
	}
	if state.BlockerEnabled.IsSet {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("blocker-enabled", state.BlockerEnabled.Value)); err != nil {
			return err
		}
	}
	if state.AlwaysUseExtenders.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred(alwaysUseExtendersPreference, state.AlwaysUseExtenders.Value)); err != nil {
			return err
		}
	}
	if state.InitProvideSecretKeys.IsSet {
		self.deviceLocal.InitProvideSecretKeys()
	}
	if state.LoadProvideSecretKeys.IsSet {
		provideSecretKeyList := NewProvideSecretKeyList()
		provideSecretKeyList.addAll(state.LoadProvideSecretKeys.Value...)
		self.deviceLocal.LoadProvideSecretKeys(provideSecretKeyList)
	}
	if state.ProvideMode.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("provide-mode", state.ProvideMode.Value)); err != nil {
			return err
		}
	}
	// ORDER MATTERS: the control mode applies AFTER the raw provide mode —
	// SetProvideControlMode enforces the control mode's provide mapping, so
	// the control mode owns the effective mode. Applying the (possibly stale,
	// persisted) raw mode after it silently overrode the mapping on every rpc
	// connect (the ios red-light / not-discoverable-at-startup bug).
	if state.ProvideControlMode.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("provide-control-mode", state.ProvideControlMode.Value)); err != nil {
			return err
		}
	}
	// the provider extender setting is its own file, independent of the
	// provide mode and of the control mode order above (N4)
	if state.ProvideExtender.IsSet && !hostedIncompatible {
		self.deviceLocal.SetProvideExtender(state.ProvideExtender.Value)
	}
	// the lag.dev measurements setting is its own file too (lag.dev/PLAN.md C4)
	if state.MeasurementsEnabled.IsSet && !hostedIncompatible {
		self.deviceLocal.SetMeasurementsEnabled(state.MeasurementsEnabled.Value)
	}
	// and so is the router port mapping setting (connect EXTENDER.md S10)
	if state.ProvideExtenderPortMapping.IsSet && !hostedIncompatible {
		self.deviceLocal.SetProvideExtenderPortMapping(state.ProvideExtenderPortMapping.Value)
	}
	// and the share limits (provide_share.go)
	if state.ProvideShareLimits.IsSet && !hostedIncompatible {
		self.deviceLocal.SetProvideShareLimits(state.ProvideShareLimits.Value)
	}
	// and the hotspot proxy choice (hotspot_proxy.go), applied after the
	// service lock as the preference notifications are: the proxy stores the
	// choice, binds or closes its listeners, and tells its listeners on this
	// goroutine, which include this service
	if state.HotspotProxyEnabled.IsSet && !hostedIncompatible {
		hotspotProxyEnabled := state.HotspotProxyEnabled.Value
		preferenceNotifications = append(preferenceNotifications, func() {
			self.deviceLocal.SetHotspotProxyEnabled(hotspotProxyEnabled)
		})
	}
	// and the hotspot proxy's notify on join setting
	// (hotspot_proxy_devices.go), after the service lock for the same reason
	if state.HotspotProxyNotifyOnJoin.IsSet && !hostedIncompatible {
		hotspotProxyNotifyOnJoin := state.HotspotProxyNotifyOnJoin.Value
		preferenceNotifications = append(preferenceNotifications, func() {
			self.deviceLocal.SetHotspotProxyNotifyOnJoin(hotspotProxyNotifyOnJoin)
		})
	}
	// a reset the app made while this process could not be reached (E7)
	if state.ExtenderReset.IsSet && !hostedIncompatible {
		self.deviceLocal.applyExtenderReset(state.ExtenderReset.Value)
	}
	if state.ProvideNetworkMode.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("provide-network-mode", state.ProvideNetworkMode.Value)); err != nil {
			return err
		}
	}
	if state.ProvidePaused.IsSet && !hostedIncompatible {
		self.deviceLocal.SetProvidePaused(state.ProvidePaused.Value)
	}
	if state.Offline.IsSet {
		self.deviceLocal.SetOffline(state.Offline.Value)
	}
	if state.VpnInterfaceWhileOffline.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("vpn-interface-while-offline", state.VpnInterfaceWhileOffline.Value)); err != nil {
			return err
		}
	}
	// Apply carrier policy before destination state so a newly constructed
	// window starts on the requested modes instead of immediately migrating.
	if state.TransportSettings.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("transport-settings", state.TransportSettings.Value.toTransportSettings(false))); err != nil {
			return err
		}
	}
	if state.ProviderTransportSettings.IsSet && !hostedIncompatible {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("provider-transport-settings", state.ProviderTransportSettings.Value.toTransportSettings(true))); err != nil {
			return err
		}
	}
	if state.RemoveDestination.IsSet {
		if err := applyPreference(self.deviceLocal.setRemoteConnectLocationDeferred(nil, false)); err != nil {
			return err
		}
	}
	if state.Destination.IsSet {
		destination := state.Destination.Value
		providerSpecList := NewProviderSpecList()
		providerSpecList.addAll(destination.Specs...)
		if err := applyPreference(self.deviceLocal.setRemoteDestinationDeferred(
			destination.Location.toConnectLocation(),
			providerSpecList,
			false,
		)); err != nil {
			return err
		}
	}
	if state.PerformanceProfile.IsSet {
		// A profile the device refuses (see validatePerformanceProfile) keeps
		// the previous one in force and does not fail the sync. The remote
		// queues a failed sync's state again, so failing here would fail every
		// later sync too. The response reports the profile in force.
		if err := validatePerformanceProfile(state.PerformanceProfile.Value); err != nil {
			if self.deviceLocal.log.V(1).Enabled() {
				self.deviceLocal.log.Infof("[dlrpc]sync refused performance profile: %v", err)
			}
		} else if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("performance-profile", self.deviceLocal.remotePerformanceProfile(state.PerformanceProfile.Value))); err != nil {
			return err
		}
	}
	if state.Location.IsSet {
		if err := applyPreference(self.deviceLocal.setRemoteConnectLocationDeferred(state.Location.Value.toConnectLocation(), false)); err != nil {
			return err
		}
	}
	if state.DefaultLocation.IsSet {
		if err := applyPreference(self.deviceLocal.setDefaultLocationCheckedDeferred(state.DefaultLocation.Value.toConnectLocation())); err != nil {
			return err
		}
	}
	if state.Shuffle.IsSet {
		self.deviceLocal.Shuffle()
	}

	if state.ResetEgressSecurityPolicyStats.IsSet {
		self.egressSecurityPolicy.Stats(true)
	}
	if state.ResetIngressSecurityPolicyStats.IsSet {
		self.ingressSecurityPolicy.Stats(true)
	}

	if state.TunnelStarted.IsSet && !hostedIncompatible {
		self.deviceLocal.SetTunnelStarted(state.TunnelStarted.Value)
	}

	if state.BlockActionOverrides.IsSet {
		if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("block-action-overrides", toBlockActionOverrideList(state.BlockActionOverrides.Value))); err != nil {
			return err
		}
	}
	if state.DnsResolverSettings.IsSet && !hostedIncompatible {
		// A selection the device refuses (see
		// validateDnsResolverSettingsSelection) keeps the previous settings in
		// force and does not fail the sync, as a refused performance profile
		// does. The refusal names no id.
		dnsResolverSettings := state.DnsResolverSettings.Value.toDnsResolverSettings()
		if err := validateDnsResolverSettingsSelection(dnsResolverSettings); err != nil {
			if self.deviceLocal.log.V(1).Enabled() {
				self.deviceLocal.log.Infof("[dlrpc]sync refused dns resolver settings: %v", err)
			}
		} else if sameDnsResolverSettings(
			ownDnsResolverSettings(dnsResolverSettingsAsEdited(dnsResolverSettings)),
			self.deviceLocal.GetDnsResolverSettings(),
		) {
			// the device's own settings, which every remote queues from the
			// app's copy (device_remote_saved_settings.go). Applying them again
			// would restart a running device's resolvers on every attach.
		} else if err := applyPreference(self.deviceLocal.setLocalCatalogPreferenceDeferred("dns-resolver-settings", dnsResolverSettings)); err != nil {
			return err
		}
	}
	if state.ReliabilitySettings.IsSet {
		// the runtime reliability override; a nil value queues a reset. The
		// remote keeps this queued across syncs (nothing persists it), so an
		// extension restart or rpc reconnect re-applies the override here --
		// see `DeviceRemote.SetReliabilitySettings`
		if reliabilitySettings := state.ReliabilitySettings.Value; reliabilitySettings != nil {
			self.deviceLocal.SetReliabilitySettings(reliabilitySettings)
		} else {
			self.deviceLocal.ResetReliabilitySettings()
		}
	}
	if state.IngressDns.IsSet && !hostedIncompatible {
		// the app's connection region and bootstrap DoH servers, applied in
		// place to this device's copy of the space, persisting nothing; the
		// values the space already has are a no-op
		// (device_remote_ingress_dns.go)
		self.deviceLocal.applyIngressDns(state.IngressDns.Value)
	}
	if state.AutomaticOptimize.IsSet {
		self.deviceLocal.SetAutomaticOptimize(state.AutomaticOptimize.Value)
	}

	// if state.RefreshToken.IsSet {
	// 	self.deviceLocal.RefreshToken(state.RefreshToken.Value)
	// }

	// before the listeners, so that for a change both hear, the push of the
	// provider state is queued first (see addProviderStateListenerWithLock)
	if syncRequest.ProviderStateListener {
		self.addProviderStateListenerWithLock()
	}
	self.blockActionWindowDeltas = syncRequest.BlockActionWindowDeltas
	self.dnsLookupWindowDeltas = syncRequest.DnsLookupWindowDeltas
	self.httpResponseChunks = syncRequest.HttpResponseChunks

	// add listeners
	for _, canShowRatingDialogChangeListenerId := range syncRequest.CanShowRatingDialogChangeListenerIds {
		self.addCanShowRatingDialogChangeListener(canShowRatingDialogChangeListenerId)
	}
	for _, canPromptIntroFunnelChangeListenerId := range syncRequest.CanPromptIntroFunnelChangeListenerIds {
		self.addCanPromptIntroFunnelChangeListener(canPromptIntroFunnelChangeListenerId)
	}
	for _, allowForegroundChangeListenerId := range syncRequest.AllowForegroundChangeListenerIds {
		self.addAllowForegroundChangeListener(allowForegroundChangeListenerId)
	}
	for _, canReferChangeListenerId := range syncRequest.CanReferChangeListenerIds {
		self.addCanReferChangeListener(canReferChangeListenerId)
	}
	for _, provideModeChangeListenerId := range syncRequest.ProvideModeChangeListenerIds {
		self.addProvideModeChangeListener(provideModeChangeListenerId)
	}
	for _, provideChangeListenerId := range syncRequest.ProvideChangeListenerIds {
		self.addProvideChangeListener(provideChangeListenerId)
	}
	for _, provideControlModeChangeListenerId := range syncRequest.ProvideControlModeChangeListenerIds {
		self.addProvideControlModeChangeListener(provideControlModeChangeListenerId)
	}
	for _, performanceProfileChangeListenerId := range syncRequest.PerformanceProfileChangeListenerIds {
		self.addPerformanceProfileChangeListener(performanceProfileChangeListenerId)
	}
	for _, providerIdentityChangeListenerId := range syncRequest.ProviderIdentityChangeListenerIds {
		self.addProviderIdentityChangeListener(providerIdentityChangeListenerId)
	}
	for _, providePausedChangeListenerId := range syncRequest.ProvidePausedChangeListenerIds {
		self.addProvidePausedChangeListener(providePausedChangeListenerId)
	}
	for _, provideNetworkModeChangeListenerId := range syncRequest.ProvideNetworkModeChangeListenerIds {
		self.addProvideNetworkModeChangeListener(provideNetworkModeChangeListenerId)
	}
	for _, offlineChangeListenerId := range syncRequest.OfflineChangeListenerIds {
		self.addOfflineChangeListener(offlineChangeListenerId)
	}
	for _, vpnInterfaceWhileOfflineChangeListenerId := range syncRequest.VpnInterfaceWhileOfflineChangeListenerIds {
		self.addVpnInterfaceWhileOfflineChangeListener(vpnInterfaceWhileOfflineChangeListenerId)
	}
	for _, connectChangeListenerId := range syncRequest.ConnectChangeListenerIds {
		self.addConnectChangeListener(connectChangeListenerId)
	}
	for _, routeLocalChangeListenerId := range syncRequest.RouteLocalChangeListenerIds {
		self.addRouteLocalChangeListener(routeLocalChangeListenerId)
	}
	for _, blockerEnabledChangeListenerId := range syncRequest.BlockerEnabledChangeListenerIds {
		self.addBlockerEnabledChangeListener(blockerEnabledChangeListenerId)
	}
	for _, connectLocationChangeListenerId := range syncRequest.ConnectLocationChangeListenerIds {
		self.addConnectLocationChangeListener(connectLocationChangeListenerId)
	}
	for _, defaultLocationChangeListenerId := range syncRequest.DefaultLocationChangeListenerIds {
		self.addDefaultLocationChangeListener(defaultLocationChangeListenerId)
	}
	if !hostedIncompatible {
		for _, provideSecretKeysListenerId := range syncRequest.ProvideSecretKeysListenerIds {
			self.addProvideSecretKeysListener(provideSecretKeysListenerId)
		}
	}
	for _, tunnelChangeListenerId := range syncRequest.TunnelChangeListenerIds {
		self.addTunnelChangeListener(tunnelChangeListenerId)
	}
	for _, contractStatusChangeListenerId := range syncRequest.ContractStatusChangeListenerIds {
		self.addContractStatusChangeListener(contractStatusChangeListenerId)
	}
	for _, windowStatusChangeListenerId := range syncRequest.WindowStatusChangeListenerIds {
		self.addWindowStatusChangeListener(windowStatusChangeListenerId)
	}
	for _, extenderStatusChangeListenerId := range syncRequest.ExtenderStatusChangeListenerIds {
		self.addExtenderStatusChangeListener(extenderStatusChangeListenerId)
	}
	for _, extenderProvideStatusChangeListenerId := range syncRequest.ExtenderProvideStatusChangeListenerIds {
		self.addExtenderProvideStatusChangeListener(extenderProvideStatusChangeListenerId)
	}
	for _, clientLimitStatusChangeListenerId := range syncRequest.ClientLimitStatusChangeListenerIds {
		self.addClientLimitStatusChangeListenerWithLock(clientLimitStatusChangeListenerId)
	}
	for _, exitFilterStatusChangeListenerId := range syncRequest.ExitFilterStatusChangeListenerIds {
		self.addExitFilterStatusChangeListenerWithLock(exitFilterStatusChangeListenerId)
	}
	for _, optimizeStatusChangeListenerId := range syncRequest.OptimizeStatusChangeListenerIds {
		self.addOptimizeStatusChangeListenerWithLock(optimizeStatusChangeListenerId)
	}
	for _, uniqueIpRotationStateChangeListenerId := range syncRequest.UniqueIpRotationStateChangeListenerIds {
		self.addUniqueIpRotationStateChangeListenerWithLock(uniqueIpRotationStateChangeListenerId)
	}
	for _, provideShareStatusChangeListenerId := range syncRequest.ProvideShareStatusChangeListenerIds {
		self.addProvideShareStatusChangeListenerWithLock(provideShareStatusChangeListenerId)
	}
	for _, hotspotProxyStatusChangeListenerId := range syncRequest.HotspotProxyStatusChangeListenerIds {
		self.addHotspotProxyStatusChangeListenerWithLock(hotspotProxyStatusChangeListenerId)
	}
	for _, hotspotProxyDevicesChangeListenerId := range syncRequest.HotspotProxyDevicesChangeListenerIds {
		self.addHotspotProxyDevicesChangeListenerWithLock(hotspotProxyDevicesChangeListenerId)
	}
	for _, hotspotProxyDeviceEventListenerId := range syncRequest.HotspotProxyDeviceEventListenerIds {
		self.addHotspotProxyDeviceEventListenerWithLock(hotspotProxyDeviceEventListenerId)
	}
	for _, postQuantumUnavailableChangeListenerId := range syncRequest.PostQuantumUnavailableChangeListenerIds {
		self.addPostQuantumUnavailableChangeListenerWithLock(postQuantumUnavailableChangeListenerId)
	}
	for _, transportDelayChangeListenerId := range syncRequest.TransportDelayChangeListenerIds {
		self.addTransportDelayChangeListenerWithLock(transportDelayChangeListenerId)
	}
	for _, blockActionWindowChangeListenerId := range syncRequest.BlockActionWindowChangeListenerIds {
		self.addBlockActionWindowChangeListener(blockActionWindowChangeListenerId)
	}
	for _, dnsLookupWindowChangeListenerId := range syncRequest.DnsLookupWindowChangeListenerIds {
		self.addDnsLookupWindowChangeListenerWithLock(dnsLookupWindowChangeListenerId)
	}
	for _, blockStatsChangeListenerId := range syncRequest.BlockStatsChangeListenerIds {
		self.addBlockStatsChangeListener(blockStatsChangeListenerId)
	}
	for _, blockActionOverridesChangeListenerId := range syncRequest.BlockActionOverridesChangeListenerIds {
		self.addBlockActionOverridesChangeListener(blockActionOverridesChangeListenerId)
	}
	for _, transportSettingsChangeListenerId := range syncRequest.TransportSettingsChangeListenerIds {
		self.addTransportSettingsChangeListener(transportSettingsChangeListenerId)
	}
	for _, providerTransportSettingsChangeListenerId := range syncRequest.ProviderTransportSettingsChangeListenerIds {
		self.addProviderTransportSettingsChangeListener(providerTransportSettingsChangeListenerId)
	}
	for _, packetStatsChangeListenerId := range syncRequest.PacketStatsChangeListenerIds {
		self.addPacketStatsChangeListener(packetStatsChangeListenerId)
	}
	for _, egressContractStatsChangeListenerId := range syncRequest.EgressContractStatsChangeListenerIds {
		self.addEgressContractStatsChangeListener(egressContractStatsChangeListenerId)
	}
	for _, egressContractDetailsChangeListenerId := range syncRequest.EgressContractDetailsChangeListenerIds {
		self.addEgressContractDetailsChangeListener(egressContractDetailsChangeListenerId)
	}
	for _, ingressContractStatsChangeListenerId := range syncRequest.IngressContractStatsChangeListenerIds {
		self.addIngressContractStatsChangeListener(ingressContractStatsChangeListenerId)
	}
	for _, ingressContractDetailsChangeListenerId := range syncRequest.IngressContractDetailsChangeListenerIds {
		self.addIngressContractDetailsChangeListener(ingressContractDetailsChangeListenerId)
	}
	for _, providerPacketStatsChangeListenerId := range syncRequest.ProviderPacketStatsChangeListenerIds {
		self.addProviderPacketStatsChangeListener(providerPacketStatsChangeListenerId)
	}
	for _, providerEgressContractStatsChangeListenerId := range syncRequest.ProviderEgressContractStatsChangeListenerIds {
		self.addProviderEgressContractStatsChangeListener(providerEgressContractStatsChangeListenerId)
	}
	// a remote that holds the provider state fans its contract rows out to
	// these listeners itself (DeviceRemote.providerStateChanged)
	if !syncRequest.ProviderStateListener {
		for _, providerEgressContractDetailsChangeListenerId := range syncRequest.ProviderEgressContractDetailsChangeListenerIds {
			self.addProviderEgressContractDetailsChangeListener(providerEgressContractDetailsChangeListenerId)
		}
	}
	for _, providerIngressContractStatsChangeListenerId := range syncRequest.ProviderIngressContractStatsChangeListenerIds {
		self.addProviderIngressContractStatsChangeListener(providerIngressContractStatsChangeListenerId)
	}
	if !syncRequest.ProviderStateListener {
		for _, providerIngressContractDetailsChangeListenerId := range syncRequest.ProviderIngressContractDetailsChangeListenerIds {
			self.addProviderIngressContractDetailsChangeListener(providerIngressContractDetailsChangeListenerId)
		}
	}
	for _, dnsResolverSettingsChangeListenerId := range syncRequest.DnsResolverSettingsChangeListenerIds {
		self.addDnsResolverSettingsChangeListener(dnsResolverSettingsChangeListenerId)
	}
	for _, dnsResolverStatusChangeListenerId := range syncRequest.DnsResolverStatusChangeListenerIds {
		self.addDnsResolverStatusChangeListenerWithLock(dnsResolverStatusChangeListenerId)
	}
	for _, networkPeersChangeListenerId := range syncRequest.NetworkPeersChangeListenerIds {
		self.addNetworkPeersChangeListener(networkPeersChangeListenerId)
	}
	for _, bridgeStatusChangeListenerId := range syncRequest.BridgeStatusChangeListenerIds {
		self.addBridgeStatusChangeListenerWithLock(bridgeStatusChangeListenerId)
	}
	for windowId, windowMonitorEventListenerIds := range syncRequest.WindowMonitorEventListenerIds {
		for _, windowMonitorEventListenerId := range windowMonitorEventListenerIds {
			windowListenerId := DeviceRemoteWindowListenerId{
				WindowId:   windowId,
				ListenerId: windowMonitorEventListenerId,
			}
			self.addWindowMonitorEventListener(windowListenerId)
		}
	}

	var providerState *DeviceRemoteProviderState
	if syncRequest.ProviderStateListener {
		providerState = self.providerState()
	}
	*syncResponse = &DeviceRemoteSyncResponse{
		// WindowIds: self.windowIds(),
		// RpcPublicKey: "test",
		State:            self.state(),
		DeviceGeneration: self.settings.DeviceGeneration,
		ProviderState:    providerState,
	}
	return nil
}

func (self *DeviceLocalRpc) SyncReverse(_ RpcNoArg, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	select {
	case <-self.ctx.Done():
		return fmt.Errorf("Done")
	default:
	}

	self.deviceLocal.log.Infof("[dlrpc]sync reverse")

	// the reverse stream is already established by the listener; use it as the
	// DeviceRemoteRpc client rather than dialing back. reverse delivery blocks for
	// back pressure (see reverseCall / notifyBlocking), so the timeout/closeClient
	// fields are unused for this client.
	self.service = &rpcClientWithTimeout{
		ctx:         self.ctx,
		log:         self.settings.logger(),
		timeout:     self.settings.RpcCallTimeout,
		closeClient: self.reverseConn.Close,
		client:      newDeviceRpcClient(self.reverseConn),
	}

	// fire listeners with the current state

	// the provider state first, so the remote holds it before the listeners
	// below hear the current state
	if self.providerStateSubs != nil {
		self.providerStateChanged()
	}
	if self.canShowRatingDialogChangeListenerSub != nil {
		self.canShowRatingDialogChanged(self.deviceLocal.GetCanShowRatingDialog())
	}
	if self.canPromptIntroFunnelChangeListenerSub != nil {
		self.canPromptIntroFunnelChanged(self.deviceLocal.GetCanPromptIntroFunnel())
	}
	if self.allowForegroundChangeListenerSub != nil {
		self.allowForegroundChanged(self.deviceLocal.GetAllowForeground())
	}
	if self.canReferChangeListenerSub != nil {
		self.canReferChanged(self.deviceLocal.GetCanRefer())
	}
	if self.provideModeChangeListenerSub != nil {
		self.provideModeChanged(self.deviceLocal.GetProvideMode())
	}
	if self.provideChangeListenerSub != nil {
		self.provideChanged(self.deviceLocal.GetProvideEnabled())
	}
	if self.provideControlModeChangeListenerSub != nil {
		self.provideControlModeChanged(self.deviceLocal.GetProvideControlMode())
	}
	if self.providePausedChangeListenerSub != nil {
		self.providePausedChanged(self.deviceLocal.GetProvidePaused())
	}
	if self.performanceProfileChangeListenerSub != nil {
		self.performanceProfileChanged(self.deviceLocal.GetPerformanceProfile())
	}
	if self.providerIdentityChangeListenerSub != nil {
		self.providerIdentitiesChanged(self.deviceLocal.GetProviderIdentities())
	}
	if self.provideNetworkModeChangeListenerSub != nil {
		self.provideNetworkModeChanged(self.deviceLocal.GetProvideNetworkMode())
	}
	if self.offlineChangeListenerSub != nil {
		self.offlineChanged(self.deviceLocal.GetOffline(), self.deviceLocal.GetVpnInterfaceWhileOffline())
	}
	if self.vpnInterfaceWhileOfflineChangeListenerSub != nil {
		self.vpnInterfaceWhileOfflineChanged(self.deviceLocal.GetVpnInterfaceWhileOffline())
	}
	if self.connectChangeListenerSub != nil {
		self.connectChanged(self.deviceLocal.GetConnectEnabled())
	}
	if self.routeLocalChangeListenerSub != nil {
		self.routeLocalChanged(self.deviceLocal.GetRouteLocal())
	}
	if self.blockerEnabledChangeListenerSub != nil {
		self.blockerEnabledChanged(self.deviceLocal.GetBlockerEnabled())
	}
	if self.connectLocationChangeListenerSub != nil {
		self.connectLocationChanged(self.deviceLocal.GetConnectLocation())
	}
	if self.defaultLocationChangeListenerSub != nil {
		self.defaultLocationChanged(self.deviceLocal.GetDefaultLocation())
	}
	if self.provideSecretKeysListenerSub != nil {
		self.provideSecretKeysChanged(self.deviceLocal.GetProvideSecretKeys())
	}
	if self.tunnelChangeListenerSub != nil {
		self.tunnelChanged(self.deviceLocal.GetTunnelStarted())
	}
	if self.contractStatusChangeListenerSub != nil {
		self.contractStatusChanged(self.deviceLocal.GetContractStatus())
	}
	if self.windowStatusChangeListenerSub != nil {
		self.windowStatusChanged(self.deviceLocal.GetWindowStatus())
	}
	if self.extenderStatusChangeListenerSub != nil {
		self.extenderStatusChanged(self.deviceLocal.GetExtenderStatus())
	}
	if self.extenderProvideStatusChangeListenerSub != nil {
		self.extenderProvideStatusChanged(self.deviceLocal.GetExtenderProvideStatus())
	}
	if self.clientLimitStatusChangeListenerSub != nil {
		self.clientLimitStatusChangedWithLock(self.deviceLocal.GetClientLimitStatus())
	}
	if self.exitFilterStatusChangeListenerSub != nil {
		self.exitFilterStatusChangedWithLock(self.deviceLocal.GetExitFilterStatus())
	}
	if self.optimizeStatusChangeListenerSub != nil {
		self.optimizeStatusChangedWithLock(self.deviceLocal.GetOptimizeStatus())
	}
	if self.uniqueIpRotationStateChangeListenerSub != nil {
		self.uniqueIpRotationStateChangedWithLock(self.deviceLocal.GetUniqueIpRotationState())
	}
	if self.provideShareStatusChangeListenerSub != nil {
		self.provideShareStatusChangedWithLock(self.deviceLocal.GetProvideShareStatus())
	}
	if self.hotspotProxyDevicesChangeListenerSub != nil {
		self.hotspotProxyDevicesChangedWithLock(self.deviceLocal.GetHotspotProxyDevices())
	}
	if self.hotspotProxyStatusChangeListenerSub != nil {
		self.hotspotProxyStatusChangedWithLock(self.deviceLocal.GetHotspotProxyStatus())
	}
	if self.postQuantumUnavailableChangeListenerSub != nil {
		self.postQuantumUnavailableChangedWithLock(self.deviceLocal.GetPostQuantumUnavailable())
	}
	if self.transportDelayChangeListenerSub != nil {
		self.transportDelayChangedWithLock(self.deviceLocal.GetTransportDelay())
	}
	if self.blockActionWindowChangeListenerSub != nil {
		self.blockActionWindowChanged(self.deviceLocal.GetBlockActions())
	}
	if self.dnsLookupWindowChangeListenerSub != nil {
		self.dnsLookupWindowChangedWithLock(self.deviceLocal.GetDnsLookups())
	}
	if self.blockStatsChangeListenerSub != nil {
		self.blockStatsChanged(self.deviceLocal.GetBlockStats())
	}
	if self.blockActionOverridesChangeListenerSub != nil {
		self.blockActionOverridesChanged(self.deviceLocal.GetBlockActionOverrides())
	}
	if self.transportSettingsChangeListenerSub != nil {
		self.transportSettingsChanged(self.deviceLocal.GetTransportSettings())
	}
	if self.providerTransportSettingsChangeListenerSub != nil {
		self.providerTransportSettingsChanged(self.deviceLocal.GetProviderTransportSettings())
	}
	if self.packetStatsChangeListenerSub != nil {
		self.packetStatsChanged(self.deviceLocal.GetPacketStats())
	}
	if self.egressContractStatsChangeListenerSub != nil {
		self.egressContractStatsChanged(self.deviceLocal.GetEgressContractStats())
	}
	if self.egressContractDetailsChangeListenerSub != nil {
		// the listener receives one details item per call (see `DeviceLocal`)
		for _, contractDetails := range self.deviceLocal.GetEgressContractDetails().getAll() {
			self.egressContractDetailsChanged(contractDetails)
		}
	}
	if self.ingressContractStatsChangeListenerSub != nil {
		self.ingressContractStatsChanged(self.deviceLocal.GetIngressContractStats())
	}
	if self.ingressContractDetailsChangeListenerSub != nil {
		// the listener receives one details item per call (see `DeviceLocal`)
		for _, contractDetails := range self.deviceLocal.GetIngressContractDetails().getAll() {
			self.ingressContractDetailsChanged(contractDetails)
		}
	}
	// the provider getters are nil when the device has no provider; there is
	// no current state to fire
	if self.providerPacketStatsChangeListenerSub != nil {
		if packetStats := self.deviceLocal.GetProviderPacketStats(); packetStats != nil {
			self.providerPacketStatsChanged(packetStats)
		}
	}
	if self.providerEgressContractStatsChangeListenerSub != nil {
		if contractStats := self.deviceLocal.GetProviderEgressContractStats(); contractStats != nil {
			self.providerEgressContractStatsChanged(contractStats)
		}
	}
	if self.providerEgressContractDetailsChangeListenerSub != nil {
		if contractDetailsList := self.deviceLocal.GetProviderEgressContractDetails(); contractDetailsList != nil {
			// the listener receives one details item per call (see `DeviceLocal`)
			for _, contractDetails := range contractDetailsList.getAll() {
				self.providerEgressContractDetailsChanged(contractDetails)
			}
		}
	}
	if self.providerIngressContractStatsChangeListenerSub != nil {
		if contractStats := self.deviceLocal.GetProviderIngressContractStats(); contractStats != nil {
			self.providerIngressContractStatsChanged(contractStats)
		}
	}
	if self.providerIngressContractDetailsChangeListenerSub != nil {
		if contractDetailsList := self.deviceLocal.GetProviderIngressContractDetails(); contractDetailsList != nil {
			// the listener receives one details item per call (see `DeviceLocal`)
			for _, contractDetails := range contractDetailsList.getAll() {
				self.providerIngressContractDetailsChanged(contractDetails)
			}
		}
	}
	if self.dnsResolverSettingsChangeListenerSub != nil {
		self.dnsResolverSettingsChanged(self.deviceLocal.GetDnsResolverSettings())
	}
	if self.dnsResolverStatusChangeListenerSub != nil {
		self.dnsResolverStatusChangedWithLock(self.deviceLocal.GetDnsResolverStatus())
	}
	if self.networkPeersChangeListenerSub != nil {
		self.networkPeersChanged(self.deviceLocal.GetNetworkPeers())
	}
	if self.bridgeStatusChangeListenerSub != nil {
		self.BridgeStatusChanged(self.deviceLocal.GetBridgeStatus())
	}
	if self.localWindowMonitor != nil && self.windowMonitorEventListenerSub != nil {
		windowExpandEvent, providerEvents := self.localWindowMonitor.Events()
		self.windowMonitorEventCallback(windowExpandEvent, providerEvents, true)
	}

	return nil
}

// hostedIncompatibleRpcGuarded reports whether a hosted-incompatible rpc setter
// should be skipped. Getters and listeners are never guarded.
//
// A skipped setter still answers success, and no report follows. A remote
// tells its listeners a live write once the rpc returns, so one that sent a
// guarded write would leave them at the written value until a resync
// (device_remote_setting_state.go). None sends one: every remote to a hosted
// device sets DisableHostedIncompatible and drops the write itself.
func (self *DeviceLocalRpc) hostedIncompatibleRpcGuarded(name string) bool {
	if self.settings.DisableHostedIncompatible {
		self.deviceLocal.log.Infof("[dlrpc]hosted incompatible: %s ignored\n", name)
		return true
	}
	return false
}

func (self *DeviceLocalRpc) SetTunnelStarted(tunnelStarted bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetTunnelStarted") {
		return nil
	}
	self.deviceLocal.SetTunnelStarted(tunnelStarted)
	return nil
}

func (self *DeviceLocalRpc) GetTunnelStarted(_ RpcNoArg, tunnelStarted *bool) error {
	*tunnelStarted = self.deviceLocal.GetTunnelStarted()
	return nil
}

func (self *DeviceLocalRpc) GetContractStatus(_ RpcNoArg, status **DeviceRemoteContractStatus) error {
	*status = &DeviceRemoteContractStatus{
		ContractStatus: self.deviceLocal.GetContractStatus(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetWindowStatus(_ RpcNoArg, status **DeviceRemoteWindowStatus) error {
	*status = &DeviceRemoteWindowStatus{
		WindowStatus: self.deviceLocal.GetWindowStatus(),
	}
	return nil
}

func (self *DeviceLocalRpc) AddTunnelChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addTunnelChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addTunnelChangeListener(listenerId connect.Id) {
	self.tunnelChangeListenerIds[listenerId] = true
	if self.tunnelChangeListenerSub == nil {
		self.tunnelChangeListenerSub = self.deviceLocal.AddTunnelChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveTunnelChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeTunnelChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeTunnelChangeListener(listenerId connect.Id) {
	delete(self.tunnelChangeListenerIds, listenerId)
	if len(self.tunnelChangeListenerIds) == 0 && self.tunnelChangeListenerSub != nil {
		self.tunnelChangeListenerSub.Close()
		self.tunnelChangeListenerSub = nil
	}
}

func (self *DeviceLocalRpc) AddContractStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addContractStatusChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addContractStatusChangeListener(listenerId connect.Id) {
	self.contractStatusChangeListenerIds[listenerId] = true
	if self.contractStatusChangeListenerSub == nil {
		self.contractStatusChangeListenerSub = self.deviceLocal.AddContractStatusChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveContractStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeContractStatusChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeContractStatusChangeListener(listenerId connect.Id) {
	delete(self.contractStatusChangeListenerIds, listenerId)
	if len(self.contractStatusChangeListenerIds) == 0 && self.contractStatusChangeListenerSub != nil {
		self.contractStatusChangeListenerSub.Close()
		self.contractStatusChangeListenerSub = nil
	}
}

func (self *DeviceLocalRpc) AddWindowStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addWindowStatusChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addWindowStatusChangeListener(listenerId connect.Id) {
	self.windowStatusChangeListenerIds[listenerId] = true
	if self.windowStatusChangeListenerSub == nil {
		self.windowStatusChangeListenerSub = self.deviceLocal.AddWindowStatusChangeListener(self)
	}
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeWindowStatusChangeListener(listenerId connect.Id) {
	delete(self.windowStatusChangeListenerIds, listenerId)
	if len(self.windowStatusChangeListenerIds) == 0 && self.windowStatusChangeListenerSub != nil {
		self.windowStatusChangeListenerSub.Close()
		self.windowStatusChangeListenerSub = nil
	}
}

func (self *DeviceLocalRpc) RemoveWindowStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeWindowStatusChangeListener(listenerId)
	return nil
}

func (self *DeviceLocalRpc) AddExtenderStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addExtenderStatusChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addExtenderStatusChangeListener(listenerId connect.Id) {
	self.extenderStatusChangeListenerIds[listenerId] = true
	if self.extenderStatusChangeListenerSub == nil {
		self.extenderStatusChangeListenerSub = self.deviceLocal.AddExtenderStatusChangeListener(self)
	}
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeExtenderStatusChangeListener(listenerId connect.Id) {
	delete(self.extenderStatusChangeListenerIds, listenerId)
	if len(self.extenderStatusChangeListenerIds) == 0 && self.extenderStatusChangeListenerSub != nil {
		self.extenderStatusChangeListenerSub.Close()
		self.extenderStatusChangeListenerSub = nil
	}
}

func (self *DeviceLocalRpc) RemoveExtenderStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeExtenderStatusChangeListener(listenerId)
	return nil
}

func (self *DeviceLocalRpc) AddExtenderProvideStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addExtenderProvideStatusChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addExtenderProvideStatusChangeListener(listenerId connect.Id) {
	self.extenderProvideStatusChangeListenerIds[listenerId] = true
	if self.extenderProvideStatusChangeListenerSub == nil {
		self.extenderProvideStatusChangeListenerSub = self.deviceLocal.AddExtenderProvideStatusChangeListener(self)
	}
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeExtenderProvideStatusChangeListener(listenerId connect.Id) {
	delete(self.extenderProvideStatusChangeListenerIds, listenerId)
	if len(self.extenderProvideStatusChangeListenerIds) == 0 && self.extenderProvideStatusChangeListenerSub != nil {
		self.extenderProvideStatusChangeListenerSub.Close()
		self.extenderProvideStatusChangeListenerSub = nil
	}
}

func (self *DeviceLocalRpc) RemoveExtenderProvideStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeExtenderProvideStatusChangeListener(listenerId)
	return nil
}

// AddClientLimitStatusChangeListener forwards the device's client limit status
// to the remote listener listenerId.
func (self *DeviceLocalRpc) AddClientLimitStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addClientLimitStatusChangeListenerWithLock(listenerId)
	return nil
}

// addClientLimitStatusChangeListenerWithLock subscribes to the device once,
// for the first remote listener.
func (self *DeviceLocalRpc) addClientLimitStatusChangeListenerWithLock(listenerId connect.Id) {
	self.clientLimitStatusChangeListenerIds[listenerId] = true
	if self.clientLimitStatusChangeListenerSub == nil {
		self.clientLimitStatusChangeListenerSub = self.deviceLocal.AddClientLimitStatusChangeListener(self)
	}
}

// removeClientLimitStatusChangeListenerWithLock unsubscribes from the device
// with the last remote listener.
func (self *DeviceLocalRpc) removeClientLimitStatusChangeListenerWithLock(listenerId connect.Id) {
	delete(self.clientLimitStatusChangeListenerIds, listenerId)
	if len(self.clientLimitStatusChangeListenerIds) == 0 && self.clientLimitStatusChangeListenerSub != nil {
		self.clientLimitStatusChangeListenerSub.Close()
		self.clientLimitStatusChangeListenerSub = nil
	}
}

// RemoveClientLimitStatusChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveClientLimitStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeClientLimitStatusChangeListenerWithLock(listenerId)
	return nil
}

// AddExitFilterStatusChangeListener forwards the device's exit filter status
// to the remote listener listenerId.
func (self *DeviceLocalRpc) AddExitFilterStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addExitFilterStatusChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addExitFilterStatusChangeListenerWithLock(listenerId connect.Id) {
	self.exitFilterStatusChangeListenerIds[listenerId] = true
	if self.exitFilterStatusChangeListenerSub == nil {
		self.exitFilterStatusChangeListenerSub = self.deviceLocal.AddExitFilterStatusChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeExitFilterStatusChangeListenerWithLock(listenerId connect.Id) {
	delete(self.exitFilterStatusChangeListenerIds, listenerId)
	if len(self.exitFilterStatusChangeListenerIds) == 0 && self.exitFilterStatusChangeListenerSub != nil {
		self.exitFilterStatusChangeListenerSub.Close()
		self.exitFilterStatusChangeListenerSub = nil
	}
}

// RemoveExitFilterStatusChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveExitFilterStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeExitFilterStatusChangeListenerWithLock(listenerId)
	return nil
}

// AddOptimizeStatusChangeListener forwards the device's Optimize status to the
// remote listener listenerId.
func (self *DeviceLocalRpc) AddOptimizeStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addOptimizeStatusChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addOptimizeStatusChangeListenerWithLock(listenerId connect.Id) {
	self.optimizeStatusChangeListenerIds[listenerId] = true
	if self.optimizeStatusChangeListenerSub == nil {
		self.optimizeStatusChangeListenerSub = self.deviceLocal.AddOptimizeStatusChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeOptimizeStatusChangeListenerWithLock(listenerId connect.Id) {
	delete(self.optimizeStatusChangeListenerIds, listenerId)
	if len(self.optimizeStatusChangeListenerIds) == 0 && self.optimizeStatusChangeListenerSub != nil {
		self.optimizeStatusChangeListenerSub.Close()
		self.optimizeStatusChangeListenerSub = nil
	}
}

// RemoveOptimizeStatusChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveOptimizeStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeOptimizeStatusChangeListenerWithLock(listenerId)
	return nil
}

// AddUniqueIpRotationStateChangeListener forwards the device's rotation state
// to the remote listener listenerId.
func (self *DeviceLocalRpc) AddUniqueIpRotationStateChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addUniqueIpRotationStateChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addUniqueIpRotationStateChangeListenerWithLock(listenerId connect.Id) {
	self.uniqueIpRotationStateChangeListenerIds[listenerId] = true
	if self.uniqueIpRotationStateChangeListenerSub == nil {
		self.uniqueIpRotationStateChangeListenerSub = self.deviceLocal.AddUniqueIpRotationStateChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeUniqueIpRotationStateChangeListenerWithLock(listenerId connect.Id) {
	delete(self.uniqueIpRotationStateChangeListenerIds, listenerId)
	if len(self.uniqueIpRotationStateChangeListenerIds) == 0 && self.uniqueIpRotationStateChangeListenerSub != nil {
		self.uniqueIpRotationStateChangeListenerSub.Close()
		self.uniqueIpRotationStateChangeListenerSub = nil
	}
}

// RemoveUniqueIpRotationStateChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveUniqueIpRotationStateChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeUniqueIpRotationStateChangeListenerWithLock(listenerId)
	return nil
}

// AddTransportDelayChangeListener forwards the device's transport quality to
// the remote listener listenerId.
func (self *DeviceLocalRpc) AddTransportDelayChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addTransportDelayChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addTransportDelayChangeListenerWithLock(listenerId connect.Id) {
	self.transportDelayChangeListenerIds[listenerId] = true
	if self.transportDelayChangeListenerSub == nil {
		self.transportDelayChangeListenerSub = self.deviceLocal.AddTransportDelayChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeTransportDelayChangeListenerWithLock(listenerId connect.Id) {
	delete(self.transportDelayChangeListenerIds, listenerId)
	if len(self.transportDelayChangeListenerIds) == 0 && self.transportDelayChangeListenerSub != nil {
		self.transportDelayChangeListenerSub.Close()
		self.transportDelayChangeListenerSub = nil
	}
}

// RemoveTransportDelayChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveTransportDelayChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeTransportDelayChangeListenerWithLock(listenerId)
	return nil
}

// TunnelChangeListener
func (self *DeviceLocalRpc) TunnelChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.tunnelChanged(self.deviceLocal.GetTunnelStarted())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) tunnelChanged(tunnelStarted bool) {
	self.reverseNotify("DeviceRemoteRpc.TunnelChanged", tunnelStarted)
}

// ContractStatusChangeListener
func (self *DeviceLocalRpc) ContractStatusChanged(_ *ContractStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.contractStatusChanged(self.deviceLocal.GetContractStatus())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) contractStatusChanged(contractStatus *ContractStatus) {
	status := &DeviceRemoteContractStatus{
		ContractStatus: contractStatus,
	}
	self.reverseNotify("DeviceRemoteRpc.ContractStatusChanged", status)
}

// WindowStatusChangeListener
func (self *DeviceLocalRpc) WindowStatusChanged(windowStatus *WindowStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.windowStatusChanged(windowStatus)
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) windowStatusChanged(windowStatus *WindowStatus) {
	status := &DeviceRemoteWindowStatus{
		WindowStatus: windowStatus,
	}
	self.reverseNotify("DeviceRemoteRpc.WindowStatusChanged", status)
}

// ExtenderStatusChangeListener
func (self *DeviceLocalRpc) ExtenderStatusChanged(extenderStatus *ExtenderStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.extenderStatusChanged(extenderStatus)
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) extenderStatusChanged(extenderStatus *ExtenderStatus) {
	status := &DeviceRemoteExtenderStatus{
		ExtenderStatus: newExtenderStatusRpc(extenderStatus),
	}
	self.reverseNotify("DeviceRemoteRpc.ExtenderStatusChanged", status)
}

// ExtenderProvideStatusChangeListener
func (self *DeviceLocalRpc) ExtenderProvideStatusChanged(status *ExtenderProvideStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.extenderProvideStatusChanged(status)
}

// enqueues an async, coalescing reverse notification (see sendLoop). The
// status is every field a plain value, so it crosses as it stands rather than
// through a hand-written mirror (N2).
func (self *DeviceLocalRpc) extenderProvideStatusChanged(status *ExtenderProvideStatus) {
	if status == nil {
		status = unsupportedExtenderProvideStatus()
	}
	self.reverseNotify("DeviceRemoteRpc.ExtenderProvideStatusChanged", status)
}

// ClientLimitStatusChanged is the device's ClientLimitStatusChangeListener.
func (self *DeviceLocalRpc) ClientLimitStatusChanged(status *ClientLimitStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clientLimitStatusChangedWithLock(status)
}

// clientLimitStatusChangedWithLock enqueues an async, coalescing reverse
// notification (see sendLoop). Every field is a plain value, so the status
// crosses as it stands.
func (self *DeviceLocalRpc) clientLimitStatusChangedWithLock(status *ClientLimitStatus) {
	if status == nil {
		status = noneClientLimitStatus()
	}
	self.reverseNotify("DeviceRemoteRpc.ClientLimitStatusChanged", status)
}

// ExitFilterStatusChanged is the device's ExitFilterStatusChangeListener.
func (self *DeviceLocalRpc) ExitFilterStatusChanged(exitFilterStatus string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.exitFilterStatusChangedWithLock(exitFilterStatus)
}

// Enqueues an async, coalescing reverse notification (see sendLoop).
func (self *DeviceLocalRpc) exitFilterStatusChangedWithLock(exitFilterStatus string) {
	self.reverseNotify("DeviceRemoteRpc.ExitFilterStatusChanged", &DeviceRemoteExitFilterStatus{
		ExitFilterStatus: exitFilterStatus,
	})
}

// OptimizeStatusChanged is the device's OptimizeStatusChangeListener.
func (self *DeviceLocalRpc) OptimizeStatusChanged(status *OptimizeStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.optimizeStatusChangedWithLock(status)
}

// Enqueues an async, coalescing reverse notification (see sendLoop).
func (self *DeviceLocalRpc) optimizeStatusChangedWithLock(status *OptimizeStatus) {
	self.reverseNotify("DeviceRemoteRpc.OptimizeStatusChanged", status)
}

// UniqueIpRotationStateChanged is the device's UniqueIpRotationStateChangeListener.
func (self *DeviceLocalRpc) UniqueIpRotationStateChanged(uniqueIpRotationState string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.uniqueIpRotationStateChangedWithLock(uniqueIpRotationState)
}

// Enqueues an async, coalescing reverse notification (see sendLoop).
func (self *DeviceLocalRpc) uniqueIpRotationStateChangedWithLock(uniqueIpRotationState string) {
	self.reverseNotify("DeviceRemoteRpc.UniqueIpRotationStateChanged", &DeviceRemoteUniqueIpRotationState{
		UniqueIpRotationState: uniqueIpRotationState,
	})
}

// TransportDelayChanged is the device's TransportDelayChangeListener.
func (self *DeviceLocalRpc) TransportDelayChanged(delay *TransportDelay) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.transportDelayChangedWithLock(delay)
}

// Enqueues an async reverse notification, which coalesces with one still
// queued so the newest level wins (see sendLoop). Every field is a plain
// value, so the readout crosses as it stands; gob cannot carry nil, so none
// is sent as normal operation.
func (self *DeviceLocalRpc) transportDelayChangedWithLock(delay *TransportDelay) {
	if delay == nil {
		delay = noneTransportDelay()
	}
	self.reverseNotify("DeviceRemoteRpc.TransportDelayChanged", delay)
}

// privacy block

func (self *DeviceLocalRpc) GetBlockStats(_ RpcNoArg, stats **DeviceRemoteBlockStats) error {
	*stats = &DeviceRemoteBlockStats{
		BlockStats: self.deviceLocal.GetBlockStats(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetBlockActions(_ RpcNoArg, window **DeviceRemoteBlockActionWindow) error {
	*window = &DeviceRemoteBlockActionWindow{
		BlockActionWindow: newBlockActionWindowRpc(self.deviceLocal.GetBlockActions()),
	}
	return nil
}

func (self *DeviceLocalRpc) AddBlockActionOverride(overrideRpc *BlockActionOverrideRpc, _ RpcVoid) error {
	return self.deviceLocal.changeBlockActionOverride(overrideRpc.toBlockActionOverride(), nil)
}

func (self *DeviceLocalRpc) RemoveBlockActionOverride(overrideId connect.Id, _ RpcVoid) error {
	return self.deviceLocal.changeBlockActionOverride(nil, newId(overrideId))
}

func (self *DeviceLocalRpc) SetBlockActionOverrides(deviceOverrides *DeviceRemoteBlockActionOverrides, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("block-action-overrides", toBlockActionOverrideList(deviceOverrides.BlockActionOverrides))
}

func (self *DeviceLocalRpc) GetBlockActionOverrides(_ RpcNoArg, deviceOverrides **DeviceRemoteBlockActionOverrides) error {
	*deviceOverrides = &DeviceRemoteBlockActionOverrides{
		BlockActionOverrides: newBlockActionOverridesRpc(self.deviceLocal.GetBlockActionOverrides()),
	}
	return nil
}

func (self *DeviceLocalRpc) GetLocalOverrideAppIds(_ RpcNoArg, appIds **DeviceRemoteLocalOverrideAppIds) error {
	*appIds = &DeviceRemoteLocalOverrideAppIds{
		LocalOverrideAppIds: newOverrideLocalAppIdsRpc(self.deviceLocal.GetLocalOverrideAppIds()),
	}
	return nil
}

func (self *DeviceLocalRpc) AddBlockActionWindowChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addBlockActionWindowChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addBlockActionWindowChangeListener(listenerId connect.Id) {
	self.blockActionWindowChangeListenerIds[listenerId] = true
	if self.blockActionWindowChangeListenerSub == nil {
		self.blockActionWindowChangeListenerSub = self.deviceLocal.AddBlockActionWindowChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveBlockActionWindowChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeBlockActionWindowChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeBlockActionWindowChangeListener(listenerId connect.Id) {
	delete(self.blockActionWindowChangeListenerIds, listenerId)
	if len(self.blockActionWindowChangeListenerIds) == 0 && self.blockActionWindowChangeListenerSub != nil {
		self.blockActionWindowChangeListenerSub.Close()
		self.blockActionWindowChangeListenerSub = nil
	}
}

// BlockActionWindowChangeListener
func (self *DeviceLocalRpc) BlockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockActionWindowChanged(blockActionWindow)
}

// enqueues an async, coalescing reverse notification (see sendLoop).
// the payload is the full window snapshot, so last-value coalescing is safe.
// To a remote that takes deltas, sendLoop sends what changed since the window
// the remote last took instead (sendBlockActionWindow), which coalescing to
// the last window keeps right. Must be called with stateLock.
func (self *DeviceLocalRpc) blockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	if self.blockActionWindowDeltas {
		self.enqueueReverse("DeviceRemoteRpc.BlockActionWindowChanged", func() {
			self.sendBlockActionWindow(blockActionWindow)
		})
		return
	}
	event := &DeviceRemoteBlockActionWindow{
		BlockActionWindow: newBlockActionWindowRpc(blockActionWindow),
	}
	self.reverseNotify("DeviceRemoteRpc.BlockActionWindowChanged", event)
}

func (self *DeviceLocalRpc) AddBlockStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addBlockStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addBlockStatsChangeListener(listenerId connect.Id) {
	self.blockStatsChangeListenerIds[listenerId] = true
	if self.blockStatsChangeListenerSub == nil {
		self.blockStatsChangeListenerSub = self.deviceLocal.AddBlockStatsChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveBlockStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeBlockStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeBlockStatsChangeListener(listenerId connect.Id) {
	delete(self.blockStatsChangeListenerIds, listenerId)
	if len(self.blockStatsChangeListenerIds) == 0 && self.blockStatsChangeListenerSub != nil {
		self.blockStatsChangeListenerSub.Close()
		self.blockStatsChangeListenerSub = nil
	}
}

// BlockStatsChangeListener
func (self *DeviceLocalRpc) BlockStatsChanged(blockStats *BlockStats) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockStatsChanged(blockStats)
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) blockStatsChanged(blockStats *BlockStats) {
	stats := &DeviceRemoteBlockStats{
		BlockStats: blockStats,
	}
	self.reverseNotify("DeviceRemoteRpc.BlockStatsChanged", stats)
}

func (self *DeviceLocalRpc) AddBlockActionOverridesChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addBlockActionOverridesChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addBlockActionOverridesChangeListener(listenerId connect.Id) {
	self.blockActionOverridesChangeListenerIds[listenerId] = true
	if self.blockActionOverridesChangeListenerSub == nil {
		self.blockActionOverridesChangeListenerSub = self.deviceLocal.AddBlockActionOverridesChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveBlockActionOverridesChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeBlockActionOverridesChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeBlockActionOverridesChangeListener(listenerId connect.Id) {
	delete(self.blockActionOverridesChangeListenerIds, listenerId)
	if len(self.blockActionOverridesChangeListenerIds) == 0 && self.blockActionOverridesChangeListenerSub != nil {
		self.blockActionOverridesChangeListenerSub.Close()
		self.blockActionOverridesChangeListenerSub = nil
	}
}

// BlockActionOverridesChangeListener
func (self *DeviceLocalRpc) BlockActionOverridesChanged(_ *BlockActionOverrideList) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockActionOverridesChanged(self.deviceLocal.GetBlockActionOverrides())
}

// enqueues an async, coalescing reverse notification (see sendLoop).
// the payload is the full overrides list, so last-value coalescing is safe
func (self *DeviceLocalRpc) blockActionOverridesChanged(blockActionOverrides *BlockActionOverrideList) {
	event := &DeviceRemoteBlockActionOverrides{
		BlockActionOverrides: newBlockActionOverridesRpc(blockActionOverrides),
	}
	self.reverseNotify("DeviceRemoteRpc.BlockActionOverridesChanged", event)
}

// packet stats

func (self *DeviceLocalRpc) GetPacketStats(_ RpcNoArg, stats **DeviceRemotePacketStats) error {
	*stats = &DeviceRemotePacketStats{
		PacketStats: newPacketStatsRpc(self.deviceLocal.GetPacketStats(), true),
	}
	return nil
}

func (self *DeviceLocalRpc) AddPacketStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addPacketStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addPacketStatsChangeListener(listenerId connect.Id) {
	self.packetStatsChangeListenerIds[listenerId] = true
	if self.packetStatsChangeListenerSub == nil {
		self.packetStatsChangeListenerSub = self.deviceLocal.AddPacketStatsChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemovePacketStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removePacketStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removePacketStatsChangeListener(listenerId connect.Id) {
	delete(self.packetStatsChangeListenerIds, listenerId)
	if len(self.packetStatsChangeListenerIds) == 0 && self.packetStatsChangeListenerSub != nil {
		self.packetStatsChangeListenerSub.Close()
		self.packetStatsChangeListenerSub = nil
	}
}

// PacketStatsChangeListener
func (self *DeviceLocalRpc) PacketStatsChanged(packetStats *PacketStats) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.packetStatsChanged(packetStats)
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) packetStatsChanged(packetStats *PacketStats) {
	stats := &DeviceRemotePacketStats{
		PacketStats: newPacketStatsRpc(packetStats, true),
	}
	self.reverseNotify("DeviceRemoteRpc.PacketStatsChanged", stats)
}

// contract stats

// the `ContractStatsChangeListener`, `ContractDetailsChangeListener` and
// `PacketStatsChangeListener` interfaces are shared by the egress and ingress
// directions and by the client and provider stats, so `DeviceLocalRpc` cannot
// implement them once per surface.
// these small adapters subscribe to `DeviceLocal` per surface and forward to
// a surface-specific reverse notification (`changed`, called with stateLock).

type contractStatsForwarder struct {
	rpc     *DeviceLocalRpc
	changed func(contractStats *ContractStats)
}

// ContractStatsChangeListener
func (self *contractStatsForwarder) ContractStatsChanged(contractStats *ContractStats) {
	self.rpc.stateLock.Lock()
	defer self.rpc.stateLock.Unlock()
	self.changed(contractStats)
}

type contractDetailsForwarder struct {
	rpc     *DeviceLocalRpc
	changed func(contractDetails *ContractDetails)
}

// ContractDetailsChangeListener
func (self *contractDetailsForwarder) ContractDetailsChanged(contractDetails *ContractDetails) {
	self.rpc.stateLock.Lock()
	defer self.rpc.stateLock.Unlock()
	self.changed(contractDetails)
}

type packetStatsForwarder struct {
	rpc     *DeviceLocalRpc
	changed func(packetStats *PacketStats)
}

// PacketStatsChangeListener
func (self *packetStatsForwarder) PacketStatsChanged(packetStats *PacketStats) {
	self.rpc.stateLock.Lock()
	defer self.rpc.stateLock.Unlock()
	self.changed(packetStats)
}

func (self *DeviceLocalRpc) GetEgressContractStats(_ RpcNoArg, stats **DeviceRemoteContractStats) error {
	*stats = &DeviceRemoteContractStats{
		ContractStats: self.deviceLocal.GetEgressContractStats(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetEgressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	*details = &DeviceRemoteContractDetailsList{
		ContractDetailsList: newContractDetailsListRpc(self.deviceLocal.GetEgressContractDetails()),
	}
	return nil
}

func (self *DeviceLocalRpc) GetIngressContractStats(_ RpcNoArg, stats **DeviceRemoteContractStats) error {
	*stats = &DeviceRemoteContractStats{
		ContractStats: self.deviceLocal.GetIngressContractStats(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetIngressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	*details = &DeviceRemoteContractDetailsList{
		ContractDetailsList: newContractDetailsListRpc(self.deviceLocal.GetIngressContractDetails()),
	}
	return nil
}

func (self *DeviceLocalRpc) AddEgressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addEgressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addEgressContractStatsChangeListener(listenerId connect.Id) {
	self.egressContractStatsChangeListenerIds[listenerId] = true
	if self.egressContractStatsChangeListenerSub == nil {
		self.egressContractStatsChangeListenerSub = self.deviceLocal.AddEgressContractStatsChangeListener(&contractStatsForwarder{rpc: self, changed: self.egressContractStatsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveEgressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeEgressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeEgressContractStatsChangeListener(listenerId connect.Id) {
	delete(self.egressContractStatsChangeListenerIds, listenerId)
	if len(self.egressContractStatsChangeListenerIds) == 0 && self.egressContractStatsChangeListenerSub != nil {
		self.egressContractStatsChangeListenerSub.Close()
		self.egressContractStatsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) egressContractStatsChanged(contractStats *ContractStats) {
	stats := &DeviceRemoteContractStats{
		ContractStats: contractStats,
	}
	self.reverseNotify("DeviceRemoteRpc.EgressContractStatsChanged", stats)
}

func (self *DeviceLocalRpc) AddEgressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addEgressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addEgressContractDetailsChangeListener(listenerId connect.Id) {
	self.egressContractDetailsChangeListenerIds[listenerId] = true
	if self.egressContractDetailsChangeListenerSub == nil {
		self.egressContractDetailsChangeListenerSub = self.deviceLocal.AddEgressContractDetailsChangeListener(&contractDetailsForwarder{rpc: self, changed: self.egressContractDetailsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveEgressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeEgressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeEgressContractDetailsChangeListener(listenerId connect.Id) {
	delete(self.egressContractDetailsChangeListenerIds, listenerId)
	if len(self.egressContractDetailsChangeListenerIds) == 0 && self.egressContractDetailsChangeListenerSub != nil {
		self.egressContractDetailsChangeListenerSub.Close()
		self.egressContractDetailsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop).
// unlike the full-state notifications, the payload is a single details item,
// so coalesce per contract id (last value per contract) to not drop a
// contract's latest details under back pressure
func (self *DeviceLocalRpc) egressContractDetailsChanged(contractDetails *ContractDetails) {
	if contractDetails == nil {
		return
	}
	event := &DeviceRemoteContractDetails{
		ContractDetails: newContractDetailsRpc(contractDetails),
	}
	key := "DeviceRemoteRpc.EgressContractDetailsChanged"
	if contractDetails.ContractId != nil {
		key += "/" + contractDetails.ContractId.IdStr
	}
	self.enqueueReverse(key, func() {
		self.reverseCall("DeviceRemoteRpc.EgressContractDetailsChanged", event)
	})
}

func (self *DeviceLocalRpc) AddIngressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addIngressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addIngressContractStatsChangeListener(listenerId connect.Id) {
	self.ingressContractStatsChangeListenerIds[listenerId] = true
	if self.ingressContractStatsChangeListenerSub == nil {
		self.ingressContractStatsChangeListenerSub = self.deviceLocal.AddIngressContractStatsChangeListener(&contractStatsForwarder{rpc: self, changed: self.ingressContractStatsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveIngressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeIngressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeIngressContractStatsChangeListener(listenerId connect.Id) {
	delete(self.ingressContractStatsChangeListenerIds, listenerId)
	if len(self.ingressContractStatsChangeListenerIds) == 0 && self.ingressContractStatsChangeListenerSub != nil {
		self.ingressContractStatsChangeListenerSub.Close()
		self.ingressContractStatsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) ingressContractStatsChanged(contractStats *ContractStats) {
	stats := &DeviceRemoteContractStats{
		ContractStats: contractStats,
	}
	self.reverseNotify("DeviceRemoteRpc.IngressContractStatsChanged", stats)
}

func (self *DeviceLocalRpc) AddIngressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addIngressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addIngressContractDetailsChangeListener(listenerId connect.Id) {
	self.ingressContractDetailsChangeListenerIds[listenerId] = true
	if self.ingressContractDetailsChangeListenerSub == nil {
		self.ingressContractDetailsChangeListenerSub = self.deviceLocal.AddIngressContractDetailsChangeListener(&contractDetailsForwarder{rpc: self, changed: self.ingressContractDetailsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveIngressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeIngressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeIngressContractDetailsChangeListener(listenerId connect.Id) {
	delete(self.ingressContractDetailsChangeListenerIds, listenerId)
	if len(self.ingressContractDetailsChangeListenerIds) == 0 && self.ingressContractDetailsChangeListenerSub != nil {
		self.ingressContractDetailsChangeListenerSub.Close()
		self.ingressContractDetailsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop).
// see the egress note about the per contract id coalescing
func (self *DeviceLocalRpc) ingressContractDetailsChanged(contractDetails *ContractDetails) {
	if contractDetails == nil {
		return
	}
	event := &DeviceRemoteContractDetails{
		ContractDetails: newContractDetailsRpc(contractDetails),
	}
	key := "DeviceRemoteRpc.IngressContractDetailsChanged"
	if contractDetails.ContractId != nil {
		key += "/" + contractDetails.ContractId.IdStr
	}
	self.enqueueReverse(key, func() {
		self.reverseCall("DeviceRemoteRpc.IngressContractDetailsChanged", event)
	})
}

// provider packet stats

func (self *DeviceLocalRpc) GetProviderPacketStats(_ RpcNoArg, stats **DeviceRemotePacketStats) error {
	*stats = &DeviceRemotePacketStats{
		PacketStats: newPacketStatsRpc(self.deviceLocal.GetProviderPacketStats(), true),
	}
	return nil
}

func (self *DeviceLocalRpc) AddProviderPacketStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderPacketStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderPacketStatsChangeListener(listenerId connect.Id) {
	self.providerPacketStatsChangeListenerIds[listenerId] = true
	if self.providerPacketStatsChangeListenerSub == nil {
		self.providerPacketStatsChangeListenerSub = self.deviceLocal.AddProviderPacketStatsChangeListener(&packetStatsForwarder{rpc: self, changed: self.providerPacketStatsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveProviderPacketStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderPacketStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderPacketStatsChangeListener(listenerId connect.Id) {
	delete(self.providerPacketStatsChangeListenerIds, listenerId)
	if len(self.providerPacketStatsChangeListenerIds) == 0 && self.providerPacketStatsChangeListenerSub != nil {
		self.providerPacketStatsChangeListenerSub.Close()
		self.providerPacketStatsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) providerPacketStatsChanged(packetStats *PacketStats) {
	stats := &DeviceRemotePacketStats{
		PacketStats: newPacketStatsRpc(packetStats, true),
	}
	self.reverseNotify("DeviceRemoteRpc.ProviderPacketStatsChanged", stats)
}

// provider contract stats

func (self *DeviceLocalRpc) GetProviderEgressContractStats(_ RpcNoArg, stats **DeviceRemoteContractStats) error {
	*stats = &DeviceRemoteContractStats{
		ContractStats: self.deviceLocal.GetProviderEgressContractStats(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetProviderEgressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	contractDetailsList := self.deviceLocal.GetProviderEgressContractDetails()
	*details = &DeviceRemoteContractDetailsList{
		ContractDetailsList: newContractDetailsListRpc(contractDetailsList),
		Nil:                 contractDetailsList == nil,
	}
	return nil
}

func (self *DeviceLocalRpc) GetProviderIngressContractStats(_ RpcNoArg, stats **DeviceRemoteContractStats) error {
	*stats = &DeviceRemoteContractStats{
		ContractStats: self.deviceLocal.GetProviderIngressContractStats(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetProviderIngressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	contractDetailsList := self.deviceLocal.GetProviderIngressContractDetails()
	*details = &DeviceRemoteContractDetailsList{
		ContractDetailsList: newContractDetailsListRpc(contractDetailsList),
		Nil:                 contractDetailsList == nil,
	}
	return nil
}

func (self *DeviceLocalRpc) AddProviderEgressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderEgressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderEgressContractStatsChangeListener(listenerId connect.Id) {
	self.providerEgressContractStatsChangeListenerIds[listenerId] = true
	if self.providerEgressContractStatsChangeListenerSub == nil {
		self.providerEgressContractStatsChangeListenerSub = self.deviceLocal.AddProviderEgressContractStatsChangeListener(&contractStatsForwarder{rpc: self, changed: self.providerEgressContractStatsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveProviderEgressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderEgressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderEgressContractStatsChangeListener(listenerId connect.Id) {
	delete(self.providerEgressContractStatsChangeListenerIds, listenerId)
	if len(self.providerEgressContractStatsChangeListenerIds) == 0 && self.providerEgressContractStatsChangeListenerSub != nil {
		self.providerEgressContractStatsChangeListenerSub.Close()
		self.providerEgressContractStatsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) providerEgressContractStatsChanged(contractStats *ContractStats) {
	stats := &DeviceRemoteContractStats{
		ContractStats: contractStats,
	}
	self.reverseNotify("DeviceRemoteRpc.ProviderEgressContractStatsChanged", stats)
}

func (self *DeviceLocalRpc) AddProviderEgressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderEgressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderEgressContractDetailsChangeListener(listenerId connect.Id) {
	self.providerEgressContractDetailsChangeListenerIds[listenerId] = true
	if self.providerEgressContractDetailsChangeListenerSub == nil {
		self.providerEgressContractDetailsChangeListenerSub = self.deviceLocal.AddProviderEgressContractDetailsChangeListener(&contractDetailsForwarder{rpc: self, changed: self.providerEgressContractDetailsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveProviderEgressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderEgressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderEgressContractDetailsChangeListener(listenerId connect.Id) {
	delete(self.providerEgressContractDetailsChangeListenerIds, listenerId)
	if len(self.providerEgressContractDetailsChangeListenerIds) == 0 && self.providerEgressContractDetailsChangeListenerSub != nil {
		self.providerEgressContractDetailsChangeListenerSub.Close()
		self.providerEgressContractDetailsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop).
// see the egress note about the per contract id coalescing
func (self *DeviceLocalRpc) providerEgressContractDetailsChanged(contractDetails *ContractDetails) {
	if contractDetails == nil {
		return
	}
	event := &DeviceRemoteContractDetails{
		ContractDetails: newContractDetailsRpc(contractDetails),
	}
	key := "DeviceRemoteRpc.ProviderEgressContractDetailsChanged"
	if contractDetails.ContractId != nil {
		key += "/" + contractDetails.ContractId.IdStr
	}
	self.enqueueReverse(key, func() {
		self.reverseCall("DeviceRemoteRpc.ProviderEgressContractDetailsChanged", event)
	})
}

func (self *DeviceLocalRpc) AddProviderIngressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderIngressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderIngressContractStatsChangeListener(listenerId connect.Id) {
	self.providerIngressContractStatsChangeListenerIds[listenerId] = true
	if self.providerIngressContractStatsChangeListenerSub == nil {
		self.providerIngressContractStatsChangeListenerSub = self.deviceLocal.AddProviderIngressContractStatsChangeListener(&contractStatsForwarder{rpc: self, changed: self.providerIngressContractStatsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveProviderIngressContractStatsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderIngressContractStatsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderIngressContractStatsChangeListener(listenerId connect.Id) {
	delete(self.providerIngressContractStatsChangeListenerIds, listenerId)
	if len(self.providerIngressContractStatsChangeListenerIds) == 0 && self.providerIngressContractStatsChangeListenerSub != nil {
		self.providerIngressContractStatsChangeListenerSub.Close()
		self.providerIngressContractStatsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) providerIngressContractStatsChanged(contractStats *ContractStats) {
	stats := &DeviceRemoteContractStats{
		ContractStats: contractStats,
	}
	self.reverseNotify("DeviceRemoteRpc.ProviderIngressContractStatsChanged", stats)
}

func (self *DeviceLocalRpc) AddProviderIngressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderIngressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderIngressContractDetailsChangeListener(listenerId connect.Id) {
	self.providerIngressContractDetailsChangeListenerIds[listenerId] = true
	if self.providerIngressContractDetailsChangeListenerSub == nil {
		self.providerIngressContractDetailsChangeListenerSub = self.deviceLocal.AddProviderIngressContractDetailsChangeListener(&contractDetailsForwarder{rpc: self, changed: self.providerIngressContractDetailsChanged})
	}
}

func (self *DeviceLocalRpc) RemoveProviderIngressContractDetailsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderIngressContractDetailsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderIngressContractDetailsChangeListener(listenerId connect.Id) {
	delete(self.providerIngressContractDetailsChangeListenerIds, listenerId)
	if len(self.providerIngressContractDetailsChangeListenerIds) == 0 && self.providerIngressContractDetailsChangeListenerSub != nil {
		self.providerIngressContractDetailsChangeListenerSub.Close()
		self.providerIngressContractDetailsChangeListenerSub = nil
	}
}

// enqueues an async, coalescing reverse notification (see sendLoop).
// see the egress note about the per contract id coalescing
func (self *DeviceLocalRpc) providerIngressContractDetailsChanged(contractDetails *ContractDetails) {
	if contractDetails == nil {
		return
	}
	event := &DeviceRemoteContractDetails{
		ContractDetails: newContractDetailsRpc(contractDetails),
	}
	key := "DeviceRemoteRpc.ProviderIngressContractDetailsChanged"
	if contractDetails.ContractId != nil {
		key += "/" + contractDetails.ContractId.IdStr
	}
	self.enqueueReverse(key, func() {
		self.reverseCall("DeviceRemoteRpc.ProviderIngressContractDetailsChanged", event)
	})
}

// dns

func (self *DeviceLocalRpc) SetDnsResolverSettings(deviceSettings *DeviceRemoteDnsResolverSettings, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetDnsResolverSettings") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference("dns-resolver-settings", deviceSettings.DnsResolverSettings.toDnsResolverSettings())
}

func (self *DeviceLocalRpc) GetDnsResolverSettings(_ RpcNoArg, deviceSettings **DeviceRemoteDnsResolverSettings) error {
	*deviceSettings = &DeviceRemoteDnsResolverSettings{
		DnsResolverSettings: newDnsResolverSettingsRpc(self.deviceLocal.GetDnsResolverSettings()),
	}
	return nil
}

func (self *DeviceLocalRpc) AddDnsResolverSettingsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addDnsResolverSettingsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addDnsResolverSettingsChangeListener(listenerId connect.Id) {
	self.dnsResolverSettingsChangeListenerIds[listenerId] = true
	if self.dnsResolverSettingsChangeListenerSub == nil {
		self.dnsResolverSettingsChangeListenerSub = self.deviceLocal.AddDnsResolverSettingsChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveDnsResolverSettingsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeDnsResolverSettingsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeDnsResolverSettingsChangeListener(listenerId connect.Id) {
	delete(self.dnsResolverSettingsChangeListenerIds, listenerId)
	if len(self.dnsResolverSettingsChangeListenerIds) == 0 && self.dnsResolverSettingsChangeListenerSub != nil {
		self.dnsResolverSettingsChangeListenerSub.Close()
		self.dnsResolverSettingsChangeListenerSub = nil
	}
}

// DnsResolverSettingsChangeListener
func (self *DeviceLocalRpc) DnsResolverSettingsChanged(_ *DnsResolverSettings) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.dnsResolverSettingsChanged(self.deviceLocal.GetDnsResolverSettings())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) dnsResolverSettingsChanged(dnsResolverSettings *DnsResolverSettings) {
	event := &DeviceRemoteDnsResolverSettings{
		DnsResolverSettings: newDnsResolverSettingsRpc(dnsResolverSettings),
	}
	self.reverseNotify("DeviceRemoteRpc.DnsResolverSettingsChanged", event)
}

// GetDnsResolverStatus answers the device's dns resolver status, with the
// blocked count.
func (self *DeviceLocalRpc) GetDnsResolverStatus(_ RpcNoArg, status **DnsResolverStatus) error {
	*status = self.deviceLocal.GetDnsResolverStatus()
	return nil
}

// GetDnsBlockedCount answers this connection's blocked-lookups count. It
// crosses only this local rpc (ADBLOCK3RD I3).
func (self *DeviceLocalRpc) GetDnsBlockedCount(_ RpcNoArg, count *int64) error {
	*count = self.deviceLocal.GetDnsBlockedCount()
	return nil
}

// AddDnsResolverStatusChangeListener forwards the device's dns resolver status
// to the remote listener listenerId.
func (self *DeviceLocalRpc) AddDnsResolverStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addDnsResolverStatusChangeListenerWithLock(listenerId)
	return nil
}

// addDnsResolverStatusChangeListenerWithLock subscribes to the device once,
// for the first remote listener.
func (self *DeviceLocalRpc) addDnsResolverStatusChangeListenerWithLock(listenerId connect.Id) {
	self.dnsResolverStatusChangeListenerIds[listenerId] = true
	if self.dnsResolverStatusChangeListenerSub == nil {
		self.dnsResolverStatusChangeListenerSub = self.deviceLocal.AddDnsResolverStatusChangeListener(self)
	}
}

// RemoveDnsResolverStatusChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveDnsResolverStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeDnsResolverStatusChangeListenerWithLock(listenerId)
	return nil
}

// removeDnsResolverStatusChangeListenerWithLock unsubscribes from the device
// with the last remote listener.
func (self *DeviceLocalRpc) removeDnsResolverStatusChangeListenerWithLock(listenerId connect.Id) {
	delete(self.dnsResolverStatusChangeListenerIds, listenerId)
	if len(self.dnsResolverStatusChangeListenerIds) == 0 && self.dnsResolverStatusChangeListenerSub != nil {
		self.dnsResolverStatusChangeListenerSub.Close()
		self.dnsResolverStatusChangeListenerSub = nil
	}
}

// DnsResolverStatusChanged is the device's DnsResolverStatusChangeListener.
func (self *DeviceLocalRpc) DnsResolverStatusChanged(status *DnsResolverStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.dnsResolverStatusChangedWithLock(status)
}

// dnsResolverStatusChangedWithLock enqueues an async, coalescing reverse
// notification (see sendLoop). Every field is a plain value, so the status
// crosses as it stands.
func (self *DeviceLocalRpc) dnsResolverStatusChangedWithLock(status *DnsResolverStatus) {
	if status == nil {
		status = unknownDnsResolverStatus()
	}
	self.reverseNotify("DeviceRemoteRpc.DnsResolverStatusChanged", status)
}

// network peers

func (self *DeviceLocalRpc) GetNetworkPeers(_ RpcNoArg, peers **DeviceRemoteNetworkPeers) error {
	*peers = &DeviceRemoteNetworkPeers{
		NetworkPeers: newNetworkPeersRpc(self.deviceLocal.GetNetworkPeers()),
	}
	return nil
}

func (self *DeviceLocalRpc) AddNetworkPeersChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addNetworkPeersChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addNetworkPeersChangeListener(listenerId connect.Id) {
	self.networkPeersChangeListenerIds[listenerId] = true
	if self.networkPeersChangeListenerSub == nil {
		self.networkPeersChangeListenerSub = self.deviceLocal.AddNetworkPeersChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveNetworkPeersChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeNetworkPeersChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeNetworkPeersChangeListener(listenerId connect.Id) {
	delete(self.networkPeersChangeListenerIds, listenerId)
	if len(self.networkPeersChangeListenerIds) == 0 && self.networkPeersChangeListenerSub != nil {
		self.networkPeersChangeListenerSub.Close()
		self.networkPeersChangeListenerSub = nil
	}
}

// NetworkPeersChangeListener
func (self *DeviceLocalRpc) NetworkPeersChanged(networkPeers *NetworkPeers) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.networkPeersChanged(networkPeers)
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) networkPeersChanged(networkPeers *NetworkPeers) {
	event := &DeviceRemoteNetworkPeers{
		NetworkPeers: newNetworkPeersRpc(networkPeers),
	}
	self.reverseNotify("DeviceRemoteRpc.NetworkPeersChanged", event)
}

// transport settings

func (self *DeviceLocalRpc) AddTransportSettingsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addTransportSettingsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addTransportSettingsChangeListener(listenerId connect.Id) {
	self.transportSettingsChangeListenerIds[listenerId] = true
	if self.transportSettingsChangeListenerSub == nil {
		self.transportSettingsChangeListenerSub = self.deviceLocal.AddTransportSettingsChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveTransportSettingsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeTransportSettingsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeTransportSettingsChangeListener(listenerId connect.Id) {
	delete(self.transportSettingsChangeListenerIds, listenerId)
	if len(self.transportSettingsChangeListenerIds) == 0 && self.transportSettingsChangeListenerSub != nil {
		self.transportSettingsChangeListenerSub.Close()
		self.transportSettingsChangeListenerSub = nil
	}
}

// TransportSettingsChangeListener
func (self *DeviceLocalRpc) TransportSettingsChanged(_ *TransportSettings) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.transportSettingsChanged(self.deviceLocal.GetTransportSettings())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) transportSettingsChanged(transportSettings *TransportSettings) {
	event := &DeviceRemoteTransportSettingsRpc{
		TransportSettings: newTransportSettingsRpc(transportSettings, false),
		TransportStatus:   newTransportStatusRpc(self.deviceLocal.GetTransportStatus()),
	}
	self.reverseNotify("DeviceRemoteRpc.TransportSettingsChanged", event)
}

func (self *DeviceLocalRpc) AddProviderTransportSettingsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderTransportSettingsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderTransportSettingsChangeListener(listenerId connect.Id) {
	self.providerTransportSettingsChangeListenerIds[listenerId] = true
	if self.providerTransportSettingsChangeListenerSub == nil {
		self.providerTransportSettingsChangeListenerSub = self.deviceLocal.AddProviderTransportSettingsChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProviderTransportSettingsChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderTransportSettingsChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderTransportSettingsChangeListener(listenerId connect.Id) {
	delete(self.providerTransportSettingsChangeListenerIds, listenerId)
	if len(self.providerTransportSettingsChangeListenerIds) == 0 && self.providerTransportSettingsChangeListenerSub != nil {
		self.providerTransportSettingsChangeListenerSub.Close()
		self.providerTransportSettingsChangeListenerSub = nil
	}
}

// ProviderTransportSettingsChangeListener
func (self *DeviceLocalRpc) ProviderTransportSettingsChanged(_ *TransportSettings) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.providerTransportSettingsChanged(self.deviceLocal.GetProviderTransportSettings())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) providerTransportSettingsChanged(transportSettings *TransportSettings) {
	event := &DeviceRemoteTransportSettingsRpc{
		TransportSettings: newTransportSettingsRpc(transportSettings, true),
		TransportStatus:   newTransportStatusRpc(self.deviceLocal.GetProviderTransportStatus()),
	}
	self.reverseNotify("DeviceRemoteRpc.ProviderTransportSettingsChanged", event)
}

func (self *DeviceLocalRpc) GetTransportSettings(_ RpcNoArg, deviceSettings **DeviceRemoteTransportSettingsRpc) error {
	*deviceSettings = &DeviceRemoteTransportSettingsRpc{
		TransportSettings: newTransportSettingsRpc(self.deviceLocal.GetTransportSettings(), false),
		TransportStatus:   newTransportStatusRpc(self.deviceLocal.GetTransportStatus()),
	}
	return nil
}

func (self *DeviceLocalRpc) SetTransportSettings(deviceSettings *DeviceRemoteTransportSettingsRpc, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetTransportSettings") {
		return nil
	}
	var settings *TransportSettingsRpc
	if deviceSettings != nil {
		settings = deviceSettings.TransportSettings
	}
	return self.deviceLocal.setLocalCatalogPreference("transport-settings", settings.toTransportSettings(false))
}

func (self *DeviceLocalRpc) GetProviderTransportSettings(_ RpcNoArg, deviceSettings **DeviceRemoteTransportSettingsRpc) error {
	*deviceSettings = &DeviceRemoteTransportSettingsRpc{
		TransportSettings: newTransportSettingsRpc(self.deviceLocal.GetProviderTransportSettings(), true),
		TransportStatus:   newTransportStatusRpc(self.deviceLocal.GetProviderTransportStatus()),
	}
	return nil
}

func (self *DeviceLocalRpc) SetProviderTransportSettings(deviceSettings *DeviceRemoteTransportSettingsRpc, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProviderTransportSettings") {
		return nil
	}
	var settings *TransportSettingsRpc
	if deviceSettings != nil {
		settings = deviceSettings.TransportSettings
	}
	return self.deviceLocal.setLocalCatalogPreference("provider-transport-settings", settings.toTransportSettings(true))
}

// reliability (see reliability_controls.go for the `DeviceLocal` side)

func (self *DeviceLocalRpc) GetReliabilitySettings(_ RpcNoArg, deviceSettings **DeviceRemoteReliabilitySettingsRpc) error {
	*deviceSettings = &DeviceRemoteReliabilitySettingsRpc{
		ReliabilitySettings: self.deviceLocal.GetReliabilitySettings(),
	}
	return nil
}

func (self *DeviceLocalRpc) SetReliabilitySettings(deviceSettings *DeviceRemoteReliabilitySettingsRpc, _ RpcVoid) error {
	if deviceSettings.ReliabilitySettings == nil {
		// a nil override is a reset; `DeviceLocal.SetReliabilitySettings`
		// does not accept nil
		self.deviceLocal.ResetReliabilitySettings()
		return nil
	}
	self.deviceLocal.SetReliabilitySettings(deviceSettings.ReliabilitySettings)
	return nil
}

func (self *DeviceLocalRpc) ResetReliabilitySettings(_ RpcNoArg, _ RpcVoid) error {
	self.deviceLocal.ResetReliabilitySettings()
	return nil
}

func (self *DeviceLocalRpc) GetReliabilityMetrics(_ RpcNoArg, deviceMetrics **DeviceRemoteReliabilityMetricsRpc) error {
	*deviceMetrics = &DeviceRemoteReliabilityMetricsRpc{
		ReliabilityMetrics: self.deviceLocal.GetReliabilityMetrics(),
	}
	return nil
}

func (self *DeviceLocalRpc) ResetReliabilityMetrics(_ RpcNoArg, _ RpcVoid) error {
	self.deviceLocal.ResetReliabilityMetrics()
	return nil
}

func (self *DeviceLocalRpc) GetExits(_ RpcNoArg, deviceExits **DeviceRemoteExitListRpc) error {
	*deviceExits = &DeviceRemoteExitListRpc{
		Exits: newExitListRpc(self.deviceLocal.GetExits()),
	}
	return nil
}

func (self *DeviceLocalRpc) GetDestinationExits(_ RpcNoArg, deviceDestinationExits **DeviceRemoteDestinationExitListRpc) error {
	*deviceDestinationExits = &DeviceRemoteDestinationExitListRpc{
		DestinationExits: newDestinationExitListRpc(self.deviceLocal.GetDestinationExits()),
	}
	return nil
}

func (self *DeviceLocalRpc) MigrateExit(exitClientId connect.Id, migratedCount *int32) error {
	*migratedCount = self.deviceLocal.MigrateExit(newId(exitClientId))
	return nil
}

func (self *DeviceLocalRpc) ProbeAllExits(_ RpcNoArg, probeCount *int32) error {
	*probeCount = self.deviceLocal.ProbeAllExits()
	return nil
}

func (self *DeviceLocalRpc) TestConnectedProviders(_ RpcNoArg, exitCount *int32) error {
	*exitCount = self.deviceLocal.TestConnectedProviders()
	return nil
}

func (self *DeviceLocalRpc) TestConnectedProvidersRun(runId int64, run *int64) error {
	*run = self.deviceLocal.TestConnectedProvidersRun(runId)
	return nil
}

// GetAutomaticOptimize answers whether the device starts runs by itself.
func (self *DeviceLocalRpc) GetAutomaticOptimize(_ RpcNoArg, automaticOptimize *bool) error {
	*automaticOptimize = self.deviceLocal.GetAutomaticOptimize()
	return nil
}

// SetAutomaticOptimize turns the runs that start by themselves on or off.
func (self *DeviceLocalRpc) SetAutomaticOptimize(automaticOptimize bool, _ RpcVoid) error {
	self.deviceLocal.SetAutomaticOptimize(automaticOptimize)
	return nil
}

// Optimize starts a run, as a tap does. The status tells what comes of it.
func (self *DeviceLocalRpc) Optimize(_ RpcNoArg, asked *bool) error {
	self.deviceLocal.Optimize()
	*asked = true
	return nil
}

func (self *DeviceLocalRpc) RotateUniqueIp(_ RpcNoArg, rotated *bool) error {
	*rotated = self.deviceLocal.RotateUniqueIp()
	return nil
}

func (self *DeviceLocalRpc) StopTestingConnectedProviders(_ RpcNoArg, stopped *bool) error {
	*stopped = self.deviceLocal.StopTestingConnectedProviders()
	return nil
}

func (self *DeviceLocalRpc) DropExit(exitClientId connect.Id, dropped *bool) error {
	*dropped = self.deviceLocal.DropExit(newId(exitClientId))
	return nil
}

func (self *DeviceLocalRpc) StallExit(stallExit *DeviceRemoteStallExitRpc, set *bool) error {
	*set = self.deviceLocal.StallExit(newId(stallExit.ClientId), stallExit.Stalled)
	return nil
}

func (self *DeviceLocalRpc) ShuffleExits(_ RpcNoArg, _ RpcVoid) error {
	self.deviceLocal.ShuffleExits()
	return nil
}

// the nil config is passed through rather than defaulted here:
// `DeviceLocal.StartProbeSuite` normalizes it (nil -> default, every field
// bounded), so the rpc path and the direct gomobile/cgo path cannot disagree
// about what an out-of-range or absent config means
func (self *DeviceLocalRpc) StartProbeSuite(probeSuiteConfig *DeviceRemoteProbeSuiteConfigRpc, started *bool) error {
	*started = self.deviceLocal.StartProbeSuite(probeSuiteConfig.Config)
	return nil
}

func (self *DeviceLocalRpc) StopProbeSuite(_ RpcNoArg, _ RpcVoid) error {
	self.deviceLocal.StopProbeSuite()
	return nil
}

func (self *DeviceLocalRpc) ProbeSuiteRunning(_ RpcNoArg, running *bool) error {
	*running = self.deviceLocal.ProbeSuiteRunning()
	return nil
}

func (self *DeviceLocalRpc) GetProbeResults(_ RpcNoArg, deviceProbeResults **DeviceRemoteProbeResultListRpc) error {
	*deviceProbeResults = &DeviceRemoteProbeResultListRpc{
		Results: newProbeResultListRpc(self.deviceLocal.GetProbeResults()),
	}
	return nil
}

func (self *DeviceLocalRpc) SimulateNetworkChange(_ RpcNoArg, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SimulateNetworkChange") {
		return nil
	}
	self.deviceLocal.SimulateNetworkChange()
	return nil
}

// GetDeviceStats answers the device's counters (Device.GetStats).
func (self *DeviceLocalRpc) GetDeviceStats(_ RpcNoArg, stats **DeviceStatsRpc) error {
	*stats = newDeviceStatsRpc(self.deviceLocal.GetStats())
	return nil
}

// func (self *DeviceLocalRpc) RefreshToken(attempt int) error {

// 	self.deviceLocal.log.Infof("[dlrpc]RefreshToken attempt=%d", attempt)

// 	return self.deviceLocal.RefreshToken(attempt)
// }

/**
 * Ratings Dialog
 */

func (self *DeviceLocalRpc) GetShouldShowRatingDialog(_ RpcNoArg, shouldShowRatingDialog *bool) error {
	*shouldShowRatingDialog = self.deviceLocal.GetShouldShowRatingDialog()
	return nil
}

func (self *DeviceLocalRpc) GetCanShowRatingDialog(_ RpcNoArg, canShowRatingDialog *bool) error {
	*canShowRatingDialog = self.deviceLocal.GetCanShowRatingDialog()
	return nil
}

func (self *DeviceLocalRpc) SetCanShowRatingDialog(canShowRatingDialog bool, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("can-show-rating-dialog", canShowRatingDialog)
}

func (self *DeviceLocalRpc) AddCanShowRatingDialogChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addCanShowRatingDialogChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addCanShowRatingDialogChangeListener(listenerId connect.Id) {
	self.canShowRatingDialogChangeListenerIds[listenerId] = true
	if self.canShowRatingDialogChangeListenerSub == nil {
		self.canShowRatingDialogChangeListenerSub = self.deviceLocal.AddCanShowRatingDialogChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveCanShowRatingDialogChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeCanShowRatingDialogChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeCanShowRatingDialogChangeListener(listenerId connect.Id) {
	delete(self.canShowRatingDialogChangeListenerIds, listenerId)
	if len(self.canShowRatingDialogChangeListenerIds) == 0 && self.canShowRatingDialogChangeListenerSub != nil {
		self.canShowRatingDialogChangeListenerSub.Close()
		self.canShowRatingDialogChangeListenerSub = nil
	}
}

// CanShowRatingDialogChangeListener
func (self *DeviceLocalRpc) CanShowRatingDialogChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.canShowRatingDialogChanged(self.deviceLocal.GetCanShowRatingDialog())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) canShowRatingDialogChanged(canShowRatingDialog bool) {
	self.reverseNotify("DeviceRemoteRpc.CanShowRatingDialogChanged", canShowRatingDialog)
}

// Starts the upload and answers at once. The zip reads up to the upload's cap
// from disk, while this server serves one request at a time and the remote
// holds its state lock across the call, so answering after the zip stalled
// every other call of the remote for that long. The remote never got the
// upload's result, only whether the request reached this process.
func (self *DeviceLocalRpc) UploadLogs(feedbackId string, _ RpcVoid) error {
	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		self.deviceLocal.UploadLogs(feedbackId, nil)
	})
	return nil
}

// Starts the upload and answers at once, as UploadLogs does, then reports its
// result to the remote that asked (DeviceRemoteRpc.UploadLogsResult): the
// server's answer, or the error that kept the upload from reaching it. The
// report goes from the upload's own goroutine, like an http response, not
// through the coalescing state queue.
func (self *DeviceLocalRpc) UploadLogsWithResult(request *DeviceRemoteUploadLogsRequest, _ RpcVoid) error {
	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		report := func(result *UploadLogsResult, err error) {
			self.reverseCall(
				"DeviceRemoteRpc.UploadLogsResult",
				newDeviceRemoteUploadLogsResult(request.RequestId, result, err),
			)
		}
		err := self.deviceLocal.UploadLogs(
			request.FeedbackId,
			connect.NewApiCallback[*UploadLogsResult](report),
		)
		if err != nil {
			// the upload never reached its post, so its callback will not run
			report(nil, err)
		}
	})
	return nil
}

func (self *DeviceLocalRpc) DiagnosticManifestJson(_ RpcNoArg, manifestJson *string) error {
	*manifestJson = self.deviceLocal.DiagnosticManifestJson()
	return nil
}

func (self *DeviceLocalRpc) FlushGlog(_ RpcNoArg, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("FlushGlog") {
		return nil
	}
	self.deviceLocal.FlushGlog()
	return nil
}

func (self *DeviceLocalRpc) SetLogVerbosity(level int, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("log-verbosity", level)
}

func (self *DeviceLocalRpc) SetControlIpFamilyPolicy(policy int, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("control-ip-family-policy", policy)
}

func (self *DeviceLocalRpc) GetControlIpFamilyStatus(_ RpcNoArg, status *string) error {
	*status = self.deviceLocal.GetControlIpFamilyStatus()
	return nil
}

/**
 * Intro Funnel Prompt
 */

func (self *DeviceLocalRpc) GetCanPromptIntroFunnel(_ RpcNoArg, canPromptIntroFunnel *bool) error {
	*canPromptIntroFunnel = self.deviceLocal.GetCanPromptIntroFunnel()
	return nil
}

func (self *DeviceLocalRpc) SetCanPromptIntroFunnel(canPromptIntroFunnel bool, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("can-prompt-intro-funnel", canPromptIntroFunnel)
}

func (self *DeviceLocalRpc) AddCanPromptIntroFunnelChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addCanPromptIntroFunnelChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addCanPromptIntroFunnelChangeListener(listenerId connect.Id) {
	self.canPromptIntroFunnelChangeListenerIds[listenerId] = true
	if self.canPromptIntroFunnelChangeListenerSub == nil {
		self.canPromptIntroFunnelChangeListenerSub = self.deviceLocal.AddCanPromptIntroFunnelChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveCanPromptIntroFunnelChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeCanPromptIntroFunnelChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeCanPromptIntroFunnelChangeListener(listenerId connect.Id) {
	delete(self.canPromptIntroFunnelChangeListenerIds, listenerId)
	if len(self.canPromptIntroFunnelChangeListenerIds) == 0 && self.canPromptIntroFunnelChangeListenerSub != nil {
		self.canPromptIntroFunnelChangeListenerSub.Close()
		self.canPromptIntroFunnelChangeListenerSub = nil
	}
}

// CanPromptIntroFunnelChangeListener
func (self *DeviceLocalRpc) CanPromptIntroFunnelChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.canPromptIntroFunnelChanged(self.deviceLocal.GetCanPromptIntroFunnel())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) canPromptIntroFunnelChanged(canPromptIntroFunnel bool) {
	self.reverseNotify("DeviceRemoteRpc.CanPromptIntroFunnelChanged", canPromptIntroFunnel)
}

/**
 * Provide Control Mode
 */

func (self *DeviceLocalRpc) GetProvideControlMode(_ RpcNoArg, mode *ProvideControlMode) error {
	*mode = self.deviceLocal.GetProvideControlMode()
	return nil
}

func (self *DeviceLocalRpc) SetProvideControlMode(mode ProvideControlMode, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvideControlMode") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference("provide-control-mode", mode)
}

func (self *DeviceLocalRpc) GetAllowForeground(_ RpcNoArg, allowForeground *bool) error {
	*allowForeground = self.deviceLocal.GetAllowForeground()
	return nil
}

func (self *DeviceLocalRpc) SetAllowForeground(allowForeground bool, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("allow-foreground", allowForeground)
}

func (self *DeviceLocalRpc) AddAllowForegroundChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addAllowForegroundChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addAllowForegroundChangeListener(listenerId connect.Id) {
	self.allowForegroundChangeListenerIds[listenerId] = true
	if self.allowForegroundChangeListenerSub == nil {
		self.allowForegroundChangeListenerSub = self.deviceLocal.AddAllowForegroundChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveAllowForegroundChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeAllowForegroundChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeAllowForegroundChangeListener(listenerId connect.Id) {
	delete(self.allowForegroundChangeListenerIds, listenerId)
	if len(self.allowForegroundChangeListenerIds) == 0 && self.allowForegroundChangeListenerSub != nil {
		self.allowForegroundChangeListenerSub.Close()
		self.allowForegroundChangeListenerSub = nil
	}
}

// AllowForegroundChangeListener
func (self *DeviceLocalRpc) AllowForegroundChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.allowForegroundChanged(self.deviceLocal.GetAllowForeground())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) allowForegroundChanged(allowForeground bool) {
	self.reverseNotify("DeviceRemoteRpc.AllowForegroundChanged", allowForeground)
}

func (self *DeviceLocalRpc) GetCanRefer(_ RpcNoArg, canRefer *bool) error {
	*canRefer = self.deviceLocal.GetCanRefer()
	return nil
}

func (self *DeviceLocalRpc) SetCanRefer(canRefer bool, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("can-refer", canRefer)
}

func (self *DeviceLocalRpc) AddCanReferChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addCanReferChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addCanReferChangeListener(listenerId connect.Id) {
	self.canReferChangeListenerIds[listenerId] = true
	if self.canReferChangeListenerSub == nil {
		self.canReferChangeListenerSub = self.deviceLocal.AddCanReferChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveCanReferChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeCanReferChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeCanReferChangeListener(listenerId connect.Id) {
	delete(self.canReferChangeListenerIds, listenerId)
	if len(self.canReferChangeListenerIds) == 0 && self.canReferChangeListenerSub != nil {
		self.canReferChangeListenerSub.Close()
		self.canReferChangeListenerSub = nil
	}
}

// CanReferChangeListener
func (self *DeviceLocalRpc) CanReferChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.canReferChanged(self.deviceLocal.GetCanRefer())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) canReferChanged(canRefer bool) {
	self.reverseNotify("DeviceRemoteRpc.CanReferChanged", canRefer)
}

func (self *DeviceLocalRpc) SetRouteLocal(routeLocal bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetRouteLocal") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference("route-local", routeLocal)
}

func (self *DeviceLocalRpc) GetRouteLocal(_ RpcNoArg, routeLocal *bool) error {
	*routeLocal = self.deviceLocal.GetRouteLocal()
	return nil
}

func (self *DeviceLocalRpc) SetBlockerEnabled(blockerEnabled bool, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("blocker-enabled", blockerEnabled)
}

func (self *DeviceLocalRpc) GetBlockerEnabled(_ RpcNoArg, blockerEnabled *bool) error {
	*blockerEnabled = self.deviceLocal.GetBlockerEnabled()
	return nil
}

func (self *DeviceLocalRpc) SetPerformanceProfile(devicePerformanceProfile *DevicePerformanceProfile, _ RpcVoid) error {
	return self.deviceLocal.setLocalCatalogPreference("performance-profile", self.deviceLocal.remotePerformanceProfile(devicePerformanceProfile.PerformanceProfile))
}

func (self *DeviceLocalRpc) GetPublicIdentityKey(_ RpcNoArg, devicePublicIdentityKey **DevicePublicIdentityKey) error {
	*devicePublicIdentityKey = &DevicePublicIdentityKey{
		PublicKey: self.deviceLocal.GetPublicIdentityKey(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetProviderFamilyTransportStatus(_ RpcNoArg, status **ProviderFamilyTransportStatus) error {
	*status = self.deviceLocal.GetProviderFamilyTransportStatus()
	return nil
}

func (self *DeviceLocalRpc) GetExtenderStatus(_ RpcNoArg, status **DeviceRemoteExtenderStatus) error {
	*status = &DeviceRemoteExtenderStatus{
		ExtenderStatus: newExtenderStatusRpc(self.deviceLocal.GetExtenderStatus()),
	}
	return nil
}

func (self *DeviceLocalRpc) GetExtenderProvideStatus(_ RpcNoArg, status **ExtenderProvideStatus) error {
	*status = self.deviceLocal.GetExtenderProvideStatus()
	return nil
}

// GetClientLimitStatus answers the device's client limit status.
func (self *DeviceLocalRpc) GetClientLimitStatus(_ RpcNoArg, status **ClientLimitStatus) error {
	*status = self.deviceLocal.GetClientLimitStatus()
	return nil
}

// GetExitFilterStatus answers the device's exit filter status.
func (self *DeviceLocalRpc) GetExitFilterStatus(_ RpcNoArg, status **DeviceRemoteExitFilterStatus) error {
	*status = &DeviceRemoteExitFilterStatus{ExitFilterStatus: self.deviceLocal.GetExitFilterStatus()}
	return nil
}

// GetOptimizeStatus answers what Optimize does on the device.
func (self *DeviceLocalRpc) GetOptimizeStatus(_ RpcNoArg, status **OptimizeStatus) error {
	*status = self.deviceLocal.GetOptimizeStatus()
	return nil
}

// GetUniqueIpRotationState answers the device's rotation state.
func (self *DeviceLocalRpc) GetUniqueIpRotationState(_ RpcNoArg, status **DeviceRemoteUniqueIpRotationState) error {
	*status = &DeviceRemoteUniqueIpRotationState{UniqueIpRotationState: self.deviceLocal.GetUniqueIpRotationState()}
	return nil
}

// RetryClientLimit ends the device's client limit hold for a remote whose user
// acted on the prompt, and answers whether it did.
func (self *DeviceLocalRpc) RetryClientLimit(_ RpcNoArg, retried *bool) error {
	*retried = self.deviceLocal.RetryClientLimit()
	return nil
}

// RetryClientLimitAfterChange ends the device's client limit hold for a remote
// after a change that frees a slot or raises the limit, and answers whether it
// did.
func (self *DeviceLocalRpc) RetryClientLimitAfterChange(_ RpcNoArg, retried *bool) error {
	*retried = self.deviceLocal.RetryClientLimitAfterChange()
	return nil
}

// GetTransportDelay answers the device's transport quality.
func (self *DeviceLocalRpc) GetTransportDelay(_ RpcNoArg, delay **TransportDelay) error {
	*delay = self.deviceLocal.GetTransportDelay()
	return nil
}

func (self *DeviceLocalRpc) GetProvideExtender(_ RpcNoArg, provideExtender *bool) error {
	*provideExtender = self.deviceLocal.GetProvideExtender()
	return nil
}

func (self *DeviceLocalRpc) GetSupportsExtenderPin(_ RpcNoArg, supports *bool) error {
	*supports = self.deviceLocal.GetSupportsExtenderPin()
	return nil
}

func (self *DeviceLocalRpc) SetProvideExtender(provideExtender bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvideExtender") {
		return nil
	}
	self.deviceLocal.SetProvideExtender(provideExtender)
	return nil
}

func (self *DeviceLocalRpc) GetMeasurementsEnabled(_ RpcNoArg, measurementsEnabled *bool) error {
	*measurementsEnabled = self.deviceLocal.GetMeasurementsEnabled()
	return nil
}

func (self *DeviceLocalRpc) SetMeasurementsEnabled(measurementsEnabled bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetMeasurementsEnabled") {
		return nil
	}
	self.deviceLocal.SetMeasurementsEnabled(measurementsEnabled)
	return nil
}

func (self *DeviceLocalRpc) GetAlwaysUseExtenders(_ RpcNoArg, alwaysUseExtenders *bool) error {
	*alwaysUseExtenders = self.deviceLocal.GetAlwaysUseExtenders()
	return nil
}

// A hosted device refuses the setting (device_local_extender_always.go), and
// answers success with no change, as the other guarded setters do.
func (self *DeviceLocalRpc) SetAlwaysUseExtenders(alwaysUseExtenders bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetAlwaysUseExtenders") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference(alwaysUseExtendersPreference, alwaysUseExtenders)
}

func (self *DeviceLocalRpc) GetProvideExtenderPortMapping(_ RpcNoArg, portMapping *bool) error {
	*portMapping = self.deviceLocal.GetProvideExtenderPortMapping()
	return nil
}

func (self *DeviceLocalRpc) SetProvideExtenderPortMapping(portMapping bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvideExtenderPortMapping") {
		return nil
	}
	self.deviceLocal.SetProvideExtenderPortMapping(portMapping)
	return nil
}

// Applies a reset of the extender state the app minted (E7).
func (self *DeviceLocalRpc) ApplyExtenderReset(resetId string, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("ApplyExtenderReset") {
		return nil
	}
	self.deviceLocal.applyExtenderReset(resetId)
	return nil
}

func (self *DeviceLocalRpc) GetExtenderStats(_ RpcNoArg, stats **DeviceRemoteExtenderStats) error {
	*stats = &DeviceRemoteExtenderStats{
		ExtenderStats: self.deviceLocal.GetExtenderStats(),
	}
	return nil
}

func (self *DeviceLocalRpc) GetProviderIdentities(_ RpcNoArg, deviceProviderIdentities **DeviceProviderIdentities) error {
	*deviceProviderIdentities = newDeviceProviderIdentities(self.deviceLocal.GetProviderIdentities())
	return nil
}

func (self *DeviceLocalRpc) GetPerformanceProfile(_ RpcNoArg, devicePerformanceProfile **DevicePerformanceProfile) error {
	*devicePerformanceProfile = &DevicePerformanceProfile{
		PerformanceProfile: self.deviceLocal.GetPerformanceProfile(),
	}
	return nil
}

func (self *DeviceLocalRpc) AddProvideModeChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvideModeChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProvideModeChangeListener(listenerId connect.Id) {
	self.provideModeChangeListenerIds[listenerId] = true
	if self.provideModeChangeListenerSub == nil {
		self.provideModeChangeListenerSub = self.deviceLocal.AddProvideModeChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProvideModeChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvideModeChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProvideModeChangeListener(listenerId connect.Id) {
	delete(self.provideModeChangeListenerIds, listenerId)
	if len(self.provideModeChangeListenerIds) == 0 && self.provideModeChangeListenerSub != nil {
		self.provideModeChangeListenerSub.Close()
		self.provideModeChangeListenerSub = nil
	}
}

// ProvideModeChangeListener
func (self *DeviceLocalRpc) ProvideModeChanged(_ ProvideMode) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideModeChanged(self.deviceLocal.GetProvideMode())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) provideModeChanged(provideMode ProvideMode) {
	self.reverseNotify("DeviceRemoteRpc.ProvideModeChanged", provideMode)
}

func (self *DeviceLocalRpc) AddProvideChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvideChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProvideChangeListener(listenerId connect.Id) {
	self.provideChangeListenerIds[listenerId] = true
	if self.provideChangeListenerSub == nil {
		self.provideChangeListenerSub = self.deviceLocal.AddProvideChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProvideChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvideChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProvideChangeListener(listenerId connect.Id) {
	delete(self.provideChangeListenerIds, listenerId)
	if len(self.provideChangeListenerIds) == 0 && self.provideChangeListenerSub != nil {
		self.provideChangeListenerSub.Close()
		self.provideChangeListenerSub = nil
	}
}

// ProvideChangeListener
func (self *DeviceLocalRpc) ProvideChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideChanged(self.deviceLocal.GetProvideEnabled())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) provideChanged(provideEnabled bool) {
	self.reverseNotify("DeviceRemoteRpc.ProvideChanged", provideEnabled)
}

func (self *DeviceLocalRpc) AddProvideControlModeChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvideControlModeChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProvideControlModeChangeListener(listenerId connect.Id) {
	self.provideControlModeChangeListenerIds[listenerId] = true
	if self.provideControlModeChangeListenerSub == nil {
		self.provideControlModeChangeListenerSub = self.deviceLocal.AddProvideControlModeChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProvideControlModeChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvideControlModeChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProvideControlModeChangeListener(listenerId connect.Id) {
	delete(self.provideControlModeChangeListenerIds, listenerId)
	if len(self.provideControlModeChangeListenerIds) == 0 && self.provideControlModeChangeListenerSub != nil {
		self.provideControlModeChangeListenerSub.Close()
		self.provideControlModeChangeListenerSub = nil
	}
}

// ProvideControlModeChangeListener
func (self *DeviceLocalRpc) ProvideControlModeChanged(_ ProvideControlMode) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideControlModeChanged(self.deviceLocal.GetProvideControlMode())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) provideControlModeChanged(provideControlMode ProvideControlMode) {
	self.reverseNotify("DeviceRemoteRpc.ProvideControlModeChanged", provideControlMode)
}

func (self *DeviceLocalRpc) AddPerformanceProfileChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addPerformanceProfileChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addPerformanceProfileChangeListener(listenerId connect.Id) {
	self.performanceProfileChangeListenerIds[listenerId] = true
	if self.performanceProfileChangeListenerSub == nil {
		self.performanceProfileChangeListenerSub = self.deviceLocal.AddPerformanceProfileChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemovePerformanceProfileChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removePerformanceProfileChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removePerformanceProfileChangeListener(listenerId connect.Id) {
	delete(self.performanceProfileChangeListenerIds, listenerId)
	if len(self.performanceProfileChangeListenerIds) == 0 && self.performanceProfileChangeListenerSub != nil {
		self.performanceProfileChangeListenerSub.Close()
		self.performanceProfileChangeListenerSub = nil
	}
}

// PerformanceProfileChangeListener
func (self *DeviceLocalRpc) PerformanceProfileChanged(_ *PerformanceProfile) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.performanceProfileChanged(self.deviceLocal.GetPerformanceProfile())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) performanceProfileChanged(performanceProfile *PerformanceProfile) {
	event := &DevicePerformanceProfile{
		PerformanceProfile: performanceProfile,
	}
	self.reverseNotify("DeviceRemoteRpc.PerformanceProfileChanged", event)
}

func (self *DeviceLocalRpc) AddProviderIdentityChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProviderIdentityChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProviderIdentityChangeListener(listenerId connect.Id) {
	self.providerIdentityChangeListenerIds[listenerId] = true
	if self.providerIdentityChangeListenerSub == nil {
		self.providerIdentityChangeListenerSub = self.deviceLocal.AddProviderIdentityChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProviderIdentityChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProviderIdentityChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProviderIdentityChangeListener(listenerId connect.Id) {
	delete(self.providerIdentityChangeListenerIds, listenerId)
	if len(self.providerIdentityChangeListenerIds) == 0 && self.providerIdentityChangeListenerSub != nil {
		self.providerIdentityChangeListenerSub.Close()
		self.providerIdentityChangeListenerSub = nil
	}
}

// ProviderIdentityChangeListener
func (self *DeviceLocalRpc) ProviderIdentitiesChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// the change event carries no payload; the event sent to the remote
	// carries the current list (same order as `SyncReverse`)
	self.providerIdentitiesChanged(self.deviceLocal.GetProviderIdentities())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) providerIdentitiesChanged(providerIdentities *ProviderIdentityList) {
	event := newDeviceProviderIdentities(providerIdentities)
	self.reverseNotify("DeviceRemoteRpc.ProviderIdentitiesChanged", event)
}

func (self *DeviceLocalRpc) AddProvidePausedChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvidePausedChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProvidePausedChangeListener(listenerId connect.Id) error {
	self.providePausedChangeListenerIds[listenerId] = true
	if self.providePausedChangeListenerSub == nil {
		self.providePausedChangeListenerSub = self.deviceLocal.AddProvidePausedChangeListener(self)
	}
	return nil
}

func (self *DeviceLocalRpc) RemoveProvidePausedChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvidePausedChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProvidePausedChangeListener(listenerId connect.Id) {
	delete(self.providePausedChangeListenerIds, listenerId)
	if len(self.providePausedChangeListenerIds) == 0 && self.providePausedChangeListenerSub != nil {
		self.providePausedChangeListenerSub.Close()
		self.providePausedChangeListenerSub = nil
	}
}

// ProvidePausedChangeListener
func (self *DeviceLocalRpc) ProvidePausedChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.providePausedChanged(self.deviceLocal.GetProvidePaused())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) providePausedChanged(providePaused bool) {
	self.reverseNotify("DeviceRemoteRpc.ProvidePausedChanged", providePaused)
}

func (self *DeviceLocalRpc) AddOfflineChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addOfflineChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addOfflineChangeListener(listenerId connect.Id) {
	self.offlineChangeListenerIds[listenerId] = true
	if self.offlineChangeListenerSub == nil {
		self.offlineChangeListenerSub = self.deviceLocal.AddOfflineChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveOfflineChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeOfflineChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeOfflineChangeListener(listenerId connect.Id) {
	delete(self.offlineChangeListenerIds, listenerId)
	if len(self.offlineChangeListenerIds) == 0 && self.offlineChangeListenerSub != nil {
		self.offlineChangeListenerSub.Close()
		self.offlineChangeListenerSub = nil
	}
}

// OfflineChangeListener
// This reports the device's values, not the arguments, as the other listeners
// do. The parameters still carry the protocol's names: gobind spells the
// Objective-C selector from them, and DeviceLocalRpc's class conforms to
// OfflineChangeListener's protocol, offlineChanged:vpnInterfaceWhileOffline:
// (build/cmd/mobileexports/objc_selector_test.go).
func (self *DeviceLocalRpc) OfflineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.offlineChanged(self.deviceLocal.GetOffline(), self.deviceLocal.GetVpnInterfaceWhileOffline())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) offlineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	event := &DeviceRemoteOfflineChangeEvent{
		Offline:                  offline,
		VpnInterfaceWhileOffline: vpnInterfaceWhileOffline,
	}
	self.reverseNotify("DeviceRemoteRpc.OfflineChanged", event)
}

func (self *DeviceLocalRpc) AddVpnInterfaceWhileOfflineChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addVpnInterfaceWhileOfflineChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addVpnInterfaceWhileOfflineChangeListener(listenerId connect.Id) {
	self.vpnInterfaceWhileOfflineChangeListenerIds[listenerId] = true
	if self.vpnInterfaceWhileOfflineChangeListenerSub == nil {
		self.vpnInterfaceWhileOfflineChangeListenerSub = self.deviceLocal.AddVpnInterfaceWhileOfflineChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveVpnInterfaceWhileOfflineChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeVpnInterfaceWhileOfflineChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeVpnInterfaceWhileOfflineChangeListener(listenerId connect.Id) {
	delete(self.vpnInterfaceWhileOfflineChangeListenerIds, listenerId)
	if len(self.vpnInterfaceWhileOfflineChangeListenerIds) == 0 && self.vpnInterfaceWhileOfflineChangeListenerSub != nil {
		self.vpnInterfaceWhileOfflineChangeListenerSub.Close()
		self.vpnInterfaceWhileOfflineChangeListenerSub = nil
	}
}

// VpnInterfaceWhileOfflineChangeListener
func (self *DeviceLocalRpc) VpnInterfaceWhileOfflineChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.vpnInterfaceWhileOfflineChanged(self.deviceLocal.GetVpnInterfaceWhileOffline())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) vpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline bool) {
	self.reverseNotify("DeviceRemoteRpc.VpnInterfaceWhileOfflineChanged", vpnInterfaceWhileOffline)
}

func (self *DeviceLocalRpc) AddConnectChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addConnectChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addConnectChangeListener(listenerId connect.Id) {
	self.connectChangeListenerIds[listenerId] = true
	if self.connectChangeListenerSub == nil {
		self.connectChangeListenerSub = self.deviceLocal.AddConnectChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveConnectChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeConnectChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeConnectChangeListener(listenerId connect.Id) {
	delete(self.connectChangeListenerIds, listenerId)
	if len(self.connectChangeListenerIds) == 0 && self.connectChangeListenerSub != nil {
		self.connectChangeListenerSub.Close()
		self.connectChangeListenerSub = nil
	}
}

// ConnectChangeListener
func (self *DeviceLocalRpc) ConnectChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.connectChanged(self.deviceLocal.GetConnectEnabled())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) connectChanged(connectEnabled bool) {
	self.reverseNotify("DeviceRemoteRpc.ConnectChanged", connectEnabled)
}

func (self *DeviceLocalRpc) AddRouteLocalChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addRouteLocalChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addRouteLocalChangeListener(listenerId connect.Id) {
	self.routeLocalChangeListenerIds[listenerId] = true
	if self.routeLocalChangeListenerSub == nil {
		self.routeLocalChangeListenerSub = self.deviceLocal.AddRouteLocalChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveRouteLocalChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeRouteLocalChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeRouteLocalChangeListener(listenerId connect.Id) {
	delete(self.routeLocalChangeListenerIds, listenerId)
	if len(self.routeLocalChangeListenerIds) == 0 && self.routeLocalChangeListenerSub != nil {
		self.routeLocalChangeListenerSub.Close()
		self.routeLocalChangeListenerSub = nil
	}
}

// RouteLocalChangeListener
func (self *DeviceLocalRpc) RouteLocalChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.routeLocalChanged(self.deviceLocal.GetRouteLocal())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) routeLocalChanged(routeLocal bool) {
	self.reverseNotify("DeviceRemoteRpc.RouteLocalChanged", routeLocal)
}

func (self *DeviceLocalRpc) AddBlockerEnabledChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addBlockerEnabledChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addBlockerEnabledChangeListener(listenerId connect.Id) {
	self.blockerEnabledChangeListenerIds[listenerId] = true
	if self.blockerEnabledChangeListenerSub == nil {
		self.blockerEnabledChangeListenerSub = self.deviceLocal.AddBlockerEnabledChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveBlockerEnabledChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeBlockerEnabledChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeBlockerEnabledChangeListener(listenerId connect.Id) {
	delete(self.blockerEnabledChangeListenerIds, listenerId)
	if len(self.blockerEnabledChangeListenerIds) == 0 && self.blockerEnabledChangeListenerSub != nil {
		self.blockerEnabledChangeListenerSub.Close()
		self.blockerEnabledChangeListenerSub = nil
	}
}

// BlockerEnabledChangeListener
func (self *DeviceLocalRpc) BlockerEnabledChanged(_ bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.blockerEnabledChanged(self.deviceLocal.GetBlockerEnabled())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) blockerEnabledChanged(blockerEnabled bool) {
	self.reverseNotify("DeviceRemoteRpc.BlockerEnabledChanged", blockerEnabled)
}

func (self *DeviceLocalRpc) AddConnectLocationChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addConnectLocationChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addConnectLocationChangeListener(listenerId connect.Id) {
	self.connectLocationChangeListenerIds[listenerId] = true
	if self.connectLocationChangeListenerSub == nil {
		self.connectLocationChangeListenerSub = self.deviceLocal.AddConnectLocationChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveConnectLocationChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeConnectLocationChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeConnectLocationChangeListener(listenerId connect.Id) {
	delete(self.connectLocationChangeListenerIds, listenerId)
	if len(self.connectLocationChangeListenerIds) == 0 && self.connectLocationChangeListenerSub != nil {
		self.connectLocationChangeListenerSub.Close()
		self.connectLocationChangeListenerSub = nil
	}
}

// ConnectLocationChangeListener
func (self *DeviceLocalRpc) ConnectLocationChanged(_ *ConnectLocation) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// D10: a destination change replaces the window monitor (the multi client
	// is recreated). Re-bind the service-side subscription NOW rather than at
	// the next listener add or reconcile pull, so remote grids receive the new
	// window's reset snapshot instead of a gap — and so the generation tag
	// (windowMonitorCallbackFor) has a current generation to compare against.
	self.updateWindowMonitor()
	self.connectLocationChanged(self.deviceLocal.GetConnectLocation())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) connectLocationChanged(location *ConnectLocation) {
	event := &DeviceRemoteConnectLocationChangeEvent{
		Location: newDeviceRemoteConnectLocation(location),
	}
	self.reverseNotify("DeviceRemoteRpc.ConnectLocationChanged", event)
}

func (self *DeviceLocalRpc) AddProvideSecretKeysListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvideSecretKeysListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProvideSecretKeysListener(listenerId connect.Id) {
	self.provideSecretKeysListenerIds[listenerId] = true
	if self.provideSecretKeysListenerSub == nil {
		self.provideSecretKeysListenerSub = self.deviceLocal.AddProvideSecretKeysListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProvideSecretKeysListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvideSecretKeysListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProvideSecretKeysListener(listenerId connect.Id) {
	delete(self.provideSecretKeysListenerIds, listenerId)
	if len(self.provideSecretKeysListenerIds) == 0 && self.provideSecretKeysListenerSub != nil {
		self.provideSecretKeysListenerSub.Close()
		self.provideSecretKeysListenerSub = nil
	}
}

// ProvideSecretKeysListener
func (self *DeviceLocalRpc) ProvideSecretKeysChanged(_ *ProvideSecretKeyList) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideSecretKeysChanged(self.deviceLocal.GetProvideSecretKeys())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) provideSecretKeysChanged(provideSecretKeyList *ProvideSecretKeyList) {
	self.reverseNotify("DeviceRemoteRpc.ProvideSecretKeysChanged", provideSecretKeyList.getAll())
}

// must be called with stateLock
func (self *DeviceLocalRpc) updateWindowMonitor() {
	localWindowMonitor := self.deviceLocal.windowMonitor()
	if self.localWindowMonitor != localWindowMonitor {
		if self.windowMonitorEventListenerSub != nil {
			self.windowMonitorEventListenerSub()
			self.windowMonitorEventListenerSub = nil
		}

		self.localWindowId = connect.NewId()
		self.localWindowMonitor = localWindowMonitor

		// re-bind the registered remote windows to the new local window and
		// resubscribe, so remote listeners keep receiving events across a local
		// monitor change (the multi client is recreated on destination change).
		// without this the old subscription is dropped and nothing subscribes to
		// the new monitor until a listener add, leaving remote grids frozen. a
		// reset snapshot resyncs the remote grids to the new monitor's state.
		clear(self.localWindowIds)
		for windowId := range self.windowMonitorEventListenerIds {
			self.localWindowIds[windowId] = self.localWindowId
		}
		if 0 < len(self.windowMonitorEventListenerIds) {
			self.windowMonitorEventListenerSub = localWindowMonitor.AddMonitorEventCallback(self.windowMonitorCallbackFor(self.localWindowId))
			windowExpandEvent, providerEvents := localWindowMonitor.Events()
			self.windowMonitorEventCallback(windowExpandEvent, providerEvents, true)
		}
	}
}

// windowMonitorCallbackFor tags a monitor subscription with the window
// generation (localWindowId) it was created under — the D10 stale-monitor
// hardening. The monitor's callback workers are asynchronous, so an event
// from a monitor that has since been replaced (the multi client is recreated
// on every destination change) can arrive after the replacement; without the
// tag it would be forwarded to remote listeners stamped with the CURRENT
// window ids, exactly the stale-generation flash the D2 gate exists for. A
// stale event is dropped, and the subscription state is re-derived from the
// live monitor (updateWindowMonitor re-binds and pushes a reset snapshot) so
// remote grids resync to the new window instead of freezing.
func (self *DeviceLocalRpc) windowMonitorCallbackFor(generation connect.Id) connect.MonitorEventFunction {
	return func(windowExpandEvent *connect.WindowExpandEvent, providerEvents map[connect.Id]*connect.ProviderEvent, reset bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.localWindowId != generation {
			// an event from the outgoing monitor generation: drop it, and
			// re-derive from the live monitor (nil deviceLocal is a bare test
			// fixture, which has nothing to re-derive from)
			if self.deviceLocal != nil {
				self.updateWindowMonitor()
			}
			return
		}
		self.windowMonitorEventCallback(windowExpandEvent, providerEvents, reset)
	}
}

// must be called with the stateLock
func (self *DeviceLocalRpc) windowIds() map[connect.Id]bool {
	windowIds := map[connect.Id]bool{}
	for windowId, _ := range self.windowMonitorEventListenerIds {
		windowIds[windowId] = true
	}
	return windowIds
}

func (self *DeviceLocalRpc) AddWindowMonitorEventListener(windowListenerId DeviceRemoteWindowListenerId, windowIds *map[connect.Id]bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	*windowIds = self.addWindowMonitorEventListener(windowListenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addWindowMonitorEventListener(windowListenerId DeviceRemoteWindowListenerId) map[connect.Id]bool {
	self.updateWindowMonitor()

	localWindowId, ok := self.localWindowIds[windowListenerId.WindowId]
	if !ok {
		localWindowId = self.localWindowId
		self.localWindowIds[windowListenerId.WindowId] = localWindowId
	}

	if self.localWindowId == localWindowId {
		monitorEventListeners, ok := self.windowMonitorEventListenerIds[windowListenerId.WindowId]
		if !ok {
			monitorEventListeners = map[connect.Id]bool{}
			self.windowMonitorEventListenerIds[windowListenerId.WindowId] = monitorEventListeners
		}
		monitorEventListeners[windowListenerId.ListenerId] = true

		if self.windowMonitorEventListenerSub == nil {
			self.windowMonitorEventListenerSub = self.localWindowMonitor.AddMonitorEventCallback(self.windowMonitorCallbackFor(self.localWindowId))
		}
	}

	return self.windowIds()
}

func (self *DeviceLocalRpc) RemoveWindowMonitorEventListener(windowListenerId DeviceRemoteWindowListenerId, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeWindowMonitorEventListener(windowListenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeWindowMonitorEventListener(windowListenerId DeviceRemoteWindowListenerId) {
	localWindowId, ok := self.localWindowIds[windowListenerId.WindowId]
	if ok && self.localWindowId == localWindowId {
		monitorEventListeners, ok := self.windowMonitorEventListenerIds[windowListenerId.WindowId]
		if ok {
			delete(monitorEventListeners, windowListenerId.ListenerId)
			if len(monitorEventListeners) == 0 {
				delete(self.windowMonitorEventListenerIds, windowListenerId.WindowId)
			}

			if len(self.windowMonitorEventListenerIds) == 0 && self.windowMonitorEventListenerSub != nil {
				self.windowMonitorEventListenerSub()
				self.windowMonitorEventListenerSub = nil
			}
		}
	}
}

func (self *DeviceLocalRpc) WindowMonitorEvents(_ RpcNoArg, event **DeviceRemoteWindowMonitorEvent) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	*event = self.windowMonitorEvents()
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) windowMonitorEvents() *DeviceRemoteWindowMonitorEvent {
	self.updateWindowMonitor()

	if self.localWindowMonitor != nil {
		windowExpandEvent, providerEvents := self.localWindowMonitor.Events()

		return &DeviceRemoteWindowMonitorEvent{
			WindowIds:         self.windowIds(),
			WindowExpandEvent: windowExpandEvent,
			ProviderEvents:    providerEvents,
			Reset:             true,
		}
	}
	return nil
}

// connect.MonitorEventFunction
func (self *DeviceLocalRpc) WindowMonitorEventCallback(
	windowExpandEvent *connect.WindowExpandEvent,
	providerEvents map[connect.Id]*connect.ProviderEvent,
	reset bool,
) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.windowMonitorEventCallback(windowExpandEvent, providerEvents, reset)
}

// must be called with stateLock (reads windowIds). enqueues an async, merging
// reverse notification (see enqueueWindowMonitorEvent / sendLoop).
func (self *DeviceLocalRpc) windowMonitorEventCallback(
	windowExpandEvent *connect.WindowExpandEvent,
	providerEvents map[connect.Id]*connect.ProviderEvent,
	reset bool,
) {
	self.enqueueWindowMonitorEvent(&DeviceRemoteWindowMonitorEvent{
		WindowIds:         self.windowIds(),
		WindowExpandEvent: windowExpandEvent,
		ProviderEvents:    providerEvents,
		Reset:             reset,
	})
}

func (self *DeviceLocalRpc) EgressSecurityPolicyStats(reset bool, stats *connect.SecurityPolicyStats) error {
	*stats = self.egressSecurityPolicy.Stats(reset)
	return nil
}

// func (self *DeviceLocalRpc) ResetEgressSecurityPolicyStats(_ RpcNoArg, _ RpcVoid) error {
// 	self.egressSecurityPolicy.ResetStats()
// 	return nil
// }

func (self *DeviceLocalRpc) IngressSecurityPolicyStats(reset bool, stats *connect.SecurityPolicyStats) error {
	*stats = self.ingressSecurityPolicy.Stats(reset)
	return nil
}

func (self *DeviceLocalRpc) EgressSecurityPolicyReasons(reset bool, reasons *connect.SecurityPolicyReasonStats) error {
	*reasons = connect.SecurityPolicyReasonStats{}
	if policyReasons, ok := self.egressSecurityPolicy.(securityPolicyReasons); ok {
		*reasons = policyReasons.Reasons(reset)
	}
	return nil
}

func (self *DeviceLocalRpc) IngressSecurityPolicyReasons(reset bool, reasons *connect.SecurityPolicyReasonStats) error {
	*reasons = connect.SecurityPolicyReasonStats{}
	if policyReasons, ok := self.ingressSecurityPolicy.(securityPolicyReasons); ok {
		*reasons = policyReasons.Reasons(reset)
	}
	return nil
}

// func (self *DeviceLocalRpc) ResetIngressSecurityPolicyStats(_ RpcNoArg, _ RpcVoid) error {
// 	self.ingressSecurityPolicy.ResetStats()
// 	return nil
// }

func (self *DeviceLocalRpc) LoadProvideSecretKeys(provideSecretKeys []*ProvideSecretKey, _ RpcVoid) error {
	provideSecretKeyList := NewProvideSecretKeyList()
	provideSecretKeyList.addAll(provideSecretKeys...)
	self.deviceLocal.LoadProvideSecretKeys(provideSecretKeyList)
	return nil
}

func (self *DeviceLocalRpc) InitProvideSecretKeys(_ RpcNoArg, _ RpcVoid) error {
	self.deviceLocal.InitProvideSecretKeys()
	return nil
}

func (self *DeviceLocalRpc) GetProvideEnabled(_ RpcNoArg, provideEnabled *bool) error {
	*provideEnabled = self.deviceLocal.GetProvideEnabled()
	return nil
}

func (self *DeviceLocalRpc) GetConnectEnabled(_ RpcNoArg, connectEnabled *bool) error {
	*connectEnabled = self.deviceLocal.GetConnectEnabled()
	return nil
}

func (self *DeviceLocalRpc) SetProvideMode(provideMode ProvideMode, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvideMode") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference("provide-mode", provideMode)
}

func (self *DeviceLocalRpc) GetProvideMode(_ RpcNoArg, provideMode *ProvideMode) error {
	*provideMode = self.deviceLocal.GetProvideMode()
	return nil
}

// ConnectChangeListener
func (self *DeviceLocalRpc) ProvideNetworkModeChanged(_ ProvideNetworkMode) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideNetworkModeChanged(self.deviceLocal.GetProvideNetworkMode())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) provideNetworkModeChanged(provideNetworkMode ProvideNetworkMode) {
	self.reverseNotify("DeviceRemoteRpc.ProvideNetworkModeChanged", provideNetworkMode)
}

func (self *DeviceLocalRpc) SetProvideNetworkMode(provideNetworkMode ProvideNetworkMode, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvideNetworkMode") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference("provide-network-mode", provideNetworkMode)
}

func (self *DeviceLocalRpc) GetProvideNetworkMode(_ RpcNoArg, provideNetworkMode *ProvideNetworkMode) error {
	*provideNetworkMode = self.deviceLocal.GetProvideNetworkMode()
	return nil
}

func (self *DeviceLocalRpc) AddProvideNetworkModeChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvideNetworkModeChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addProvideNetworkModeChangeListener(listenerId connect.Id) {
	self.provideNetworkModeChangeListenerIds[listenerId] = true
	if self.provideNetworkModeChangeListenerSub == nil {
		self.provideNetworkModeChangeListenerSub = self.deviceLocal.AddProvideNetworkModeChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveProvideNetworkModeChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvideNetworkModeChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeProvideNetworkModeChangeListener(listenerId connect.Id) {
	delete(self.provideNetworkModeChangeListenerIds, listenerId)
	if len(self.provideNetworkModeChangeListenerIds) == 0 && self.provideNetworkModeChangeListenerSub != nil {
		self.provideNetworkModeChangeListenerSub.Close()
		self.provideNetworkModeChangeListenerSub = nil
	}
}

func (self *DeviceLocalRpc) SetProvidePaused(providePaused bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvidePaused") {
		return nil
	}
	self.deviceLocal.SetProvidePaused(providePaused)
	return nil
}

func (self *DeviceLocalRpc) GetProvidePaused(_ RpcNoArg, providePaused *bool) error {
	*providePaused = self.deviceLocal.GetProvidePaused()
	return nil
}

func (self *DeviceLocalRpc) SetOffline(offline bool, _ RpcVoid) error {
	self.deviceLocal.log.Infof("[dlrpc]set offline")
	self.deviceLocal.SetOffline(offline)
	return nil
}

func (self *DeviceLocalRpc) GetOffline(_ RpcNoArg, offline *bool) error {
	*offline = self.deviceLocal.GetOffline()
	return nil
}

func (self *DeviceLocalRpc) SetVpnInterfaceWhileOffline(vpnInterfaceWhileOffline bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetVpnInterfaceWhileOffline") {
		return nil
	}
	return self.deviceLocal.setLocalCatalogPreference("vpn-interface-while-offline", vpnInterfaceWhileOffline)
}

func (self *DeviceLocalRpc) GetVpnInterfaceWhileOffline(_ RpcNoArg, vpnInterfaceWhileOffline *bool) error {
	*vpnInterfaceWhileOffline = self.deviceLocal.GetVpnInterfaceWhileOffline()
	return nil
}

func (self *DeviceLocalRpc) RemoveDestination(_ RpcNoArg, _ RpcVoid) error {
	return self.deviceLocal.setRemoteDestination(nil, nil, false)
}

func (self *DeviceLocalRpc) SetDestination(destination *DeviceRemoteDestination, _ RpcVoid) error {
	providerSpecList := NewProviderSpecList()
	providerSpecList.addAll(destination.Specs...)
	return self.deviceLocal.setRemoteDestination(
		destination.Location.toConnectLocation(),
		providerSpecList,
		false,
	)
}

func (self *DeviceLocalRpc) SetConnectLocation(location *DeviceRemoteConnectLocation, _ RpcVoid) error {
	connectLocation := location.toConnectLocation()
	return self.deviceLocal.setRemoteDestination(connectLocation, locationProviderSpecs(connectLocation), false)
}

func (self *DeviceLocalRpc) Reconnect(location *DeviceRemoteConnectLocation, _ RpcVoid) error {
	connectLocation := location.toConnectLocation()
	return self.deviceLocal.setRemoteDestination(connectLocation, locationProviderSpecs(connectLocation), true)
}

func (self *DeviceLocalRpc) GetConnectLocation(_ RpcNoArg, location **DeviceRemoteConnectLocation) error {
	*location = newDeviceRemoteConnectLocation(self.deviceLocal.GetConnectLocation())
	return nil
}

func (self *DeviceLocalRpc) SetDefaultLocation(location *DeviceRemoteConnectLocation, _ RpcVoid) error {
	return self.deviceLocal.SetDefaultLocationChecked(location.toConnectLocation())
}

func (self *DeviceLocalRpc) GetDefaultLocation(_ RpcNoArg, location **DeviceRemoteConnectLocation) error {
	*location = newDeviceRemoteDefaultLocation(self.deviceLocal.GetDefaultLocation())
	return nil
}

func (self *DeviceLocalRpc) AddDefaultLocationChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addDefaultLocationChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) addDefaultLocationChangeListener(listenerId connect.Id) {
	self.defaultLocationChangeListenerIds[listenerId] = true
	if self.defaultLocationChangeListenerSub == nil {
		self.defaultLocationChangeListenerSub = self.deviceLocal.AddDefaultLocationChangeListener(self)
	}
}

func (self *DeviceLocalRpc) RemoveDefaultLocationChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeDefaultLocationChangeListener(listenerId)
	return nil
}

// must be called with stateLock
func (self *DeviceLocalRpc) removeDefaultLocationChangeListener(listenerId connect.Id) {
	delete(self.defaultLocationChangeListenerIds, listenerId)
	if len(self.defaultLocationChangeListenerIds) == 0 && self.defaultLocationChangeListenerSub != nil {
		self.defaultLocationChangeListenerSub.Close()
		self.defaultLocationChangeListenerSub = nil
	}
}

// DefaultLocationChangeListener
func (self *DeviceLocalRpc) DefaultLocationChanged(_ *ConnectLocation) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.defaultLocationChanged(self.deviceLocal.GetDefaultLocation())
}

// enqueues an async, coalescing reverse notification (see sendLoop)
func (self *DeviceLocalRpc) defaultLocationChanged(location *ConnectLocation) {
	event := newDeviceRemoteDefaultLocation(location)
	self.reverseNotify("DeviceRemoteRpc.DefaultLocationChanged", event)
}

func (self *DeviceLocalRpc) Shuffle(_ RpcNoArg, _ RpcVoid) error {
	self.deviceLocal.Shuffle()
	return nil
}

func (self *DeviceLocalRpc) RemoveConnectedProvider(clientId connect.Id, _ RpcVoid) error {
	self.deviceLocal.RemoveConnectedProvider(newId(clientId))
	return nil
}

// tryAcquireHttp admits work before a handler worker is created. It rejects
// excess calls instead of leaving decoded request bodies in an unbounded set
// of goroutines waiting on a semaphore. A current app applies matching
// admission control before encoding requests, so this is primarily defensive
// backpressure for older or incompatible peers.
func (self *DeviceLocalRpc) tryAcquireHttp() (release func(), ok bool) {
	select {
	case self.httpSem <- struct{}{}:
		return func() { <-self.httpSem }, true
	case <-self.ctx.Done():
		return func() {}, false
	default:
		return func() {}, false
	}
}

// acquireHttpDelivery transfers a completed response into a separately
// bounded delivery stage. A worker takes this before releasing its fetch slot,
// so an older peer cannot create an unbounded set of response goroutines while
// the app is suspended. Fetches can still continue after a response begins its
// blocking reverse RPC, avoiding a scheduler handoff race at the fetch limit.
func (self *DeviceLocalRpc) acquireHttpDelivery() (release func(), ok bool) {
	select {
	case self.httpDeliverySem <- struct{}{}:
		return func() { <-self.httpDeliverySem }, true
	case <-self.ctx.Done():
		return func() {}, false
	}
}

// A POST whose body came whole, with the request. The body is read already, so
// it is counted in the device's connect ledger from here until its POST
// returns, waits for nothing, and is never refused for its size within the
// body limit (owner 2026-12-21; device_rpc_http_request_chunk.go). A remote
// sends a body larger than a piece in pieces (HttpPostRawChunked), unless the
// remote predates them.
func (self *DeviceLocalRpc) HttpPostRaw(httpRequest *DeviceRemoteHttpRequest, _ RpcVoid) error {
	if self.settings.httpMaxBodyBytes() < len(httpRequest.RequestBodyBytes) {
		httpRequest.RequestBodyBytes = nil
		return fmt.Errorf("device rpc http request exceeds %d-byte limit", self.settings.httpMaxBodyBytes())
	}
	requestCtx, err := self.httpRequestContext(httpRequest.RequestUrl)
	if err != nil {
		httpRequest.RequestBodyBytes = nil
		return err
	}

	release, ok := self.tryAcquireHttp()
	if !ok {
		return fmt.Errorf("device rpc http concurrency limit reached")
	}
	releaseFetch := sync.OnceFunc(release)
	uncountBody := self.countHttpRequestBody(len(httpRequest.RequestBodyBytes))

	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		// given back on every way out, a panic too
		defer releaseFetch()
		defer uncountBody()
		self.postHttpRaw(requestCtx, httpRequest, httpRequest.RequestBodyBytes, uncountBody, releaseFetch)
	})
	return nil
}

// Sends a relayed POST with its body in requestCtx (httpRequestContext) and
// hands its answer to the app. The body's count in the device's connect ledger
// goes back with uncountBody once the POST returns. Runs on the request's
// worker, which holds a fetch slot, given back with releaseFetch once the
// answer has its delivery slot; both may be called more than once.
func (self *DeviceLocalRpc) postHttpRaw(
	requestCtx context.Context,
	httpRequest *DeviceRemoteHttpRequest,
	requestBodyBytes []byte,
	uncountBody func(),
	releaseFetch func(),
) {
	requestCtx = connect.WithClientInfo(requestCtx, httpRequest.ClientInfo)
	if httpRequest.IdempotencyKey != "" {
		// the remote's key, so every attempt the strategy sends, and the
		// remote's retry of an operation that got no answer, carry it
		requestCtx = connect.WithIdempotencyKey(requestCtx, httpRequest.IdempotencyKey)
	}
	bodyBytes, err := connect.HttpPostWithStrategyRaw(
		requestCtx,
		self.deviceLocal.clientStrategy,
		httpRequest.RequestUrl,
		requestBodyBytes,
		httpRequest.ByJwt,
	)
	httpRequest.RequestBodyBytes = nil
	requestBodyBytes = nil
	uncountBody()

	self.answerHttpRaw(httpRequest.RequestId, bodyBytes, err, releaseFetch)
}

// Hands the app the answer to a relayed request, the body or the error, once
// it has a delivery slot. Runs on the request's worker, which holds a fetch
// slot, given back with releaseFetch once the answer has its delivery slot.
func (self *DeviceLocalRpc) answerHttpRaw(requestId connect.Id, bodyBytes []byte, err error, releaseFetch func()) {
	httpResponse := newDeviceRemoteHttpResponseWithLimit(requestId, bodyBytes, err, self.settings.httpMaxBodyBytes())
	bodyBytes = nil
	releaseDelivery, ok := self.acquireHttpDelivery()
	if !ok {
		return
	}
	releaseFetch()
	defer releaseDelivery()
	// deliver directly on this per-request goroutine rather than via the
	// state-notification queue (sendLoop): http responses must not head-of-line
	// block — or be blocked by — coalescing state notifications, and they are
	// independent request/reply pairs that need no coalescing or ordering
	self.deliverHttpResponse(httpResponse)
}

func (self *DeviceLocalRpc) HttpGetRaw(httpRequest *DeviceRemoteHttpRequest, _ RpcVoid) error {
	requestCtx, err := self.httpRequestContext(httpRequest.RequestUrl)
	if err != nil {
		return err
	}

	release, ok := self.tryAcquireHttp()
	if !ok {
		return fmt.Errorf("device rpc http concurrency limit reached")
	}

	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		fetchReleased := false
		defer func() {
			if !fetchReleased {
				release()
			}
		}()

		bodyBytes, err := connect.HttpGetWithStrategyRaw(
			connect.WithClientInfo(requestCtx, httpRequest.ClientInfo),
			self.deviceLocal.clientStrategy,
			httpRequest.RequestUrl,
			httpRequest.ByJwt,
		)

		httpResponse := newDeviceRemoteHttpResponseWithLimit(httpRequest.RequestId, bodyBytes, err, self.settings.httpMaxBodyBytes())
		bodyBytes = nil
		releaseDelivery, ok := self.acquireHttpDelivery()
		if !ok {
			return
		}
		release()
		fetchReleased = true
		defer releaseDelivery()
		// deliver directly on this per-request goroutine rather than via the
		// state-notification queue (sendLoop): http responses must not head-of-line
		// block — or be blocked by — coalescing state notifications, and they are
		// independent request/reply pairs that need no coalescing or ordering
		self.deliverHttpResponse(httpResponse)
	})
	return nil
}

// When the session's remote was last heard, from its mux (its start, or the
// last frame read, keepalives included). A session on another conn, which no
// mux carries, counts as heard now.
func (self *DeviceLocalRpc) heardTime() time.Time {
	if muxConn, ok := self.conn.(*deviceRpcMuxConn); ok {
		return muxConn.heardTime()
	}
	return time.Now()
}

func (self *DeviceLocalRpc) Close() {
	if self.networkSessionsSub != nil {
		self.networkSessionsSub.Close()
	}
	// self.stateLock.Lock()
	// defer self.stateLock.Unlock()

	self.cancel()
	self.conn.Close()
	self.reverseConn.Close()
	// if self.service != nil {
	// 	self.service.Close()
	// 	self.service = nil
	// }
}

func (self *DeviceLocalRpc) CloseAndWait(ctx context.Context) error {
	self.Close()
	select {
	case <-self.done:
		return nil
	case <-ctx.Done():
		select {
		case <-self.done:
			return nil
		default:
			return ctx.Err()
		}
	}
}

// important all rpc functions here must dispatch on a new goroutine
// to avoid deadlocks since
// 1. we don't separate the state lock from the rpc lock
// 2. rpc is blocking and we serialize access to the client

//gomobile:noexport
type DeviceRemoteRpc struct {
	ctx          context.Context
	cancel       context.CancelFunc
	deviceRemote *DeviceRemote
	// The bridge reports of this connection only, under deviceRemote.stateLock.
	bridgeStatus deviceRemoteValue[*DeviceRemoteBridgeStatus]
	// callbacks are delivered serially by `run` to preserve event ordering
	callbacks chan func()
	done      chan struct{}

	// the block action window this connection's device last sent, which its
	// deltas apply to (device_rpc_block_action_window.go)
	blockActionWindowLock     sync.Mutex
	blockActionWindow         []*BlockActionRpc
	blockActionWindowSequence uint64

	// the dns lookup window this connection's device last sent, which its
	// deltas apply to (device_rpc_dns_lookup_window.go)
	dnsLookupWindowLock     sync.Mutex
	dnsLookupWindow         []*DnsLookupRpc
	dnsLookupWindowSequence uint64
}

func newDeviceRemoteRpc(ctx context.Context, deviceRemote *DeviceRemote) *DeviceRemoteRpc {
	cancelCtx, cancel := context.WithCancel(ctx)

	deviceRemoteRpc := &DeviceRemoteRpc{
		ctx:          cancelCtx,
		cancel:       cancel,
		deviceRemote: deviceRemote,
		callbacks:    make(chan func(), deviceRemote.settings.CallbackBufferSize),
		done:         make(chan struct{}),
	}
	go func() {
		defer close(deviceRemoteRpc.done)
		connect.HandleError(deviceRemoteRpc.run)
	}()
	return deviceRemoteRpc
}

// run delivers callbacks serially in the order they were dispatched.
func (self *DeviceRemoteRpc) run() {
	defer self.cancel()
	for {
		select {
		case <-self.ctx.Done():
			return
		case callback := <-self.callbacks:
			connect.HandleError(callback)
		}
	}
}

// Returns once the callbacks dispatched before it have run, or false when the
// connection ended first.
func (self *DeviceRemoteRpc) drain() bool {
	ran := make(chan struct{})
	self.dispatch(func() {
		close(ran)
	})
	select {
	case <-ran:
		return true
	case <-self.ctx.Done():
		return false
	}
}

// dispatch enqueues a callback for serial delivery by `run`.
// it blocks when the buffer is full, applying back pressure to the rpc stream.
func (self *DeviceRemoteRpc) dispatch(callback func()) {
	select {
	case <-self.ctx.Done():
	case self.callbacks <- callback:
	}
}

// dispatch for a report of a value the app writes too, which says when the
// report arrived (device_remote_held_reports.go).
func (self *DeviceRemoteRpc) dispatchReport(report func(arrival deviceRemoteReportArrival)) {
	arrival := self.deviceRemote.reportArrival()
	self.dispatch(func() {
		report(arrival)
	})
}

func (self *DeviceRemoteRpc) ProvideChanged(provideEnabled bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvideChanged provideEnabled=%t", provideEnabled)
	self.dispatch(func() {
		self.deviceRemote.provideEnabledReported(provideEnabled)
	})
	return nil
}

func (self *DeviceRemoteRpc) CanShowRatingDialogChanged(canShowRatingDialog bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]CanShowRatingDialogChanged canShowRatingDialog=%t", canShowRatingDialog)
	self.dispatch(func() {
		self.deviceRemote.canShowRatingDialogChanged(canShowRatingDialog, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) CanPromptIntroFunnelChanged(canPromptIntroFunnel bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]CanPromptIntroFunnelChanged canPromptIntroFunnel=%t", canPromptIntroFunnel)
	self.dispatch(func() {
		self.deviceRemote.canPromptIntroFunnelChanged(canPromptIntroFunnel, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) AllowForegroundChanged(allowForeground bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]AllowForegroundChanged allowForeground=%t", allowForeground)
	self.dispatch(func() {
		self.deviceRemote.allowForegroundChanged(allowForeground, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) CanReferChanged(canRefer bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]CanReferChanged canRefer=%t", canRefer)
	self.dispatch(func() {
		self.deviceRemote.canReferChanged(canRefer, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProvideModeChanged(provideMode ProvideMode, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvideModeChanged provideMode=%d", provideMode)
	self.dispatch(func() {
		self.deviceRemote.provideModeReported(provideMode)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProvidePausedChanged(providePaused bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvidePausedChanged providePaused=%t", providePaused)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.providePausedReported(providePaused, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProvideControlModeChanged(provideControlMode ProvideControlMode, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvideControlModeChanged provideControlMode=%s", provideControlMode)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.provideControlModeReported(provideControlMode, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProvideNetworkModeChanged(provideNetworkMode ProvideNetworkMode, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvideNetworkModeChanged provideNetworkMode=%s", provideNetworkMode)
	self.dispatch(func() {
		self.deviceRemote.provideNetworkModeChanged(provideNetworkMode, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) PerformanceProfileChanged(event *DevicePerformanceProfile, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]PerformanceProfileChanged")
	self.dispatch(func() {
		self.deviceRemote.performanceProfileReported(event.PerformanceProfile)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderIdentitiesChanged(event *DeviceProviderIdentities, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderIdentitiesChanged")
	self.dispatch(func() {
		self.deviceRemote.providerIdentitiesChanged(event.toProviderIdentityList())
	})
	return nil
}

func (self *DeviceRemoteRpc) OfflineChanged(event *DeviceRemoteOfflineChangeEvent, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]OfflineChanged offline=%t vpnInterfaceWhileOffline=%t", event.Offline, event.VpnInterfaceWhileOffline)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.offlineReported(event.Offline, event.VpnInterfaceWhileOffline, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) VpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]VpnInterfaceWhileOfflineChanged vpnInterfaceWhileOffline=%t", vpnInterfaceWhileOffline)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.vpnInterfaceWhileOfflineReported(vpnInterfaceWhileOffline, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) ConnectChanged(connectEnabled bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ConnectChanged connectEnabled=%t", connectEnabled)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.connectEnabledReported(connectEnabled, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) RouteLocalChanged(routeLocal bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]RouteLocalChanged routeLocal=%t", routeLocal)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.routeLocalReported(routeLocal, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) BlockerEnabledChanged(blockerEnabled bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]BlockerEnabledChanged blockerEnabled=%t", blockerEnabled)
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.blockerEnabledReported(blockerEnabled, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) ConnectLocationChanged(event *DeviceRemoteConnectLocationChangeEvent, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ConnectLocationChanged")
	self.dispatchReport(func(arrival deviceRemoteReportArrival) {
		self.deviceRemote.connectLocationReported(event.Location, arrival)
	})
	return nil
}

func (self *DeviceRemoteRpc) DefaultLocationChanged(event *DeviceRemoteConnectLocation, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]DefaultLocationChanged")
	self.dispatch(func() {
		self.deviceRemote.defaultLocationChanged(event.toConnectLocation(), true)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProvideSecretKeysChanged(provideSecretKeys []*ProvideSecretKey, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvideSecretKeysChanged")
	self.dispatch(func() {
		self.deviceRemote.provideSecretKeysChanged(provideSecretKeys)
	})
	return nil
}

func (self *DeviceRemoteRpc) WindowMonitorEventCallback(event *DeviceRemoteWindowMonitorEvent, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]WindowMonitorEventCallback")
	self.dispatch(func() {
		self.deviceRemote.windowMonitorEvent(
			event.WindowIds,
			event.WindowExpandEvent,
			event.ProviderEvents,
			event.Reset,
		)
	})
	return nil
}

func (self *DeviceRemoteRpc) TunnelChanged(tunnelStarted bool, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]TunnelChanged")
	self.dispatch(func() {
		self.deviceRemote.tunnelChanged(tunnelStarted)
	})
	return nil
}

func (self *DeviceRemoteRpc) ContractStatusChanged(status *DeviceRemoteContractStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ContractStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.contractStatusChanged(status.ContractStatus)
	})
	return nil
}

func (self *DeviceRemoteRpc) WindowStatusChanged(status *DeviceRemoteWindowStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]WindowStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.windowStatusChanged(status.WindowStatus)
	})
	return nil
}

func (self *DeviceRemoteRpc) ExtenderStatusChanged(status *DeviceRemoteExtenderStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ExtenderStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.extenderStatusChanged(status.ExtenderStatus)
	})
	return nil
}

func (self *DeviceRemoteRpc) ExtenderProvideStatusChanged(status *ExtenderProvideStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ExtenderProvideStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.extenderProvideStatusChanged(status)
	})
	return nil
}

// ClientLimitStatusChanged re-emits a status the device process pushed.
func (self *DeviceRemoteRpc) ClientLimitStatusChanged(status *ClientLimitStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ClientLimitStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.clientLimitStatusChanged(status)
	})
	return nil
}

// ExitFilterStatusChanged re-emits an exit filter status the device process
// pushed.
func (self *DeviceRemoteRpc) ExitFilterStatusChanged(status *DeviceRemoteExitFilterStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ExitFilterStatusChanged")
	if status == nil {
		return nil
	}
	self.dispatch(func() {
		self.deviceRemote.exitFilterStatusChanged(status.ExitFilterStatus)
	})
	return nil
}

// OptimizeStatusChanged re-emits an Optimize status the device process pushed,
// a few times a second while a run goes on, so it logs nothing.
func (self *DeviceRemoteRpc) OptimizeStatusChanged(status *OptimizeStatus, _ RpcVoid) error {
	if status == nil {
		return nil
	}
	self.dispatch(func() {
		self.deviceRemote.optimizeStatusChanged(status)
	})
	return nil
}

// UniqueIpRotationStateChanged re-emits a rotation state the device process
// pushed.
func (self *DeviceRemoteRpc) UniqueIpRotationStateChanged(status *DeviceRemoteUniqueIpRotationState, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]UniqueIpRotationStateChanged")
	if status == nil {
		return nil
	}
	self.dispatch(func() {
		self.deviceRemote.uniqueIpRotationStateChanged(status.UniqueIpRotationState)
	})
	return nil
}

// DnsResolverStatusChanged re-emits a dns resolver status the device process
// pushed. The log names the event only.
func (self *DeviceRemoteRpc) DnsResolverStatusChanged(status *DnsResolverStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]DnsResolverStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.dnsResolverStatusChanged(status)
	})
	return nil
}

// TransportDelayChanged re-emits a transport quality the device process
// pushed.
func (self *DeviceRemoteRpc) TransportDelayChanged(delay *TransportDelay, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]TransportDelayChanged")
	self.dispatch(func() {
		self.deviceRemote.transportDelayChanged(delay)
	})
	return nil
}

func (self *DeviceRemoteRpc) BlockActionWindowChanged(event *DeviceRemoteBlockActionWindow, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]BlockActionWindowChanged")
	self.tookBlockActionWindow(event)
	self.dispatch(func() {
		self.deviceRemote.blockActionWindowChanged(event.BlockActionWindow.toBlockActionWindow())
	})
	return nil
}

func (self *DeviceRemoteRpc) BlockStatsChanged(stats *DeviceRemoteBlockStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]BlockStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.blockStatsChanged(stats.BlockStats)
	})
	return nil
}

func (self *DeviceRemoteRpc) BlockActionOverridesChanged(event *DeviceRemoteBlockActionOverrides, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]BlockActionOverridesChanged")
	self.dispatch(func() {
		self.deviceRemote.blockActionOverridesChanged(event.BlockActionOverrides, deviceRemoteSettingReported)
	})
	return nil
}

func (self *DeviceRemoteRpc) PacketStatsChanged(stats *DeviceRemotePacketStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]PacketStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.packetStatsChanged(stats.PacketStats.toPacketStats(true))
	})
	return nil
}

func (self *DeviceRemoteRpc) EgressContractStatsChanged(stats *DeviceRemoteContractStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]EgressContractStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.egressContractStatsChanged(stats.ContractStats)
	})
	return nil
}

func (self *DeviceRemoteRpc) EgressContractDetailsChanged(event *DeviceRemoteContractDetails, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]EgressContractDetailsChanged")
	self.dispatch(func() {
		self.deviceRemote.egressContractDetailsChanged(event.ContractDetails.toContractDetails())
	})
	return nil
}

func (self *DeviceRemoteRpc) IngressContractStatsChanged(stats *DeviceRemoteContractStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]IngressContractStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.ingressContractStatsChanged(stats.ContractStats)
	})
	return nil
}

func (self *DeviceRemoteRpc) IngressContractDetailsChanged(event *DeviceRemoteContractDetails, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]IngressContractDetailsChanged")
	self.dispatch(func() {
		self.deviceRemote.ingressContractDetailsChanged(event.ContractDetails.toContractDetails())
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderPacketStatsChanged(stats *DeviceRemotePacketStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderPacketStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.providerPacketStatsChanged(stats.PacketStats.toPacketStats(true))
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderEgressContractStatsChanged(stats *DeviceRemoteContractStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderEgressContractStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.providerEgressContractStatsChanged(stats.ContractStats)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderEgressContractDetailsChanged(event *DeviceRemoteContractDetails, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderEgressContractDetailsChanged")
	self.dispatch(func() {
		self.deviceRemote.providerEgressContractDetailsChanged(event.ContractDetails.toContractDetails())
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderIngressContractStatsChanged(stats *DeviceRemoteContractStats, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderIngressContractStatsChanged")
	self.dispatch(func() {
		self.deviceRemote.providerIngressContractStatsChanged(stats.ContractStats)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderIngressContractDetailsChanged(event *DeviceRemoteContractDetails, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderIngressContractDetailsChanged")
	self.dispatch(func() {
		self.deviceRemote.providerIngressContractDetailsChanged(event.ContractDetails.toContractDetails())
	})
	return nil
}

func (self *DeviceRemoteRpc) TransportSettingsChanged(event *DeviceRemoteTransportSettingsRpc, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]TransportSettingsChanged")
	self.dispatch(func() {
		self.deviceRemote.transportSettingsChanged(event.TransportSettings, event.TransportStatus, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) ProviderTransportSettingsChanged(event *DeviceRemoteTransportSettingsRpc, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProviderTransportSettingsChanged")
	self.dispatch(func() {
		self.deviceRemote.providerTransportSettingsChanged(event.TransportSettings, event.TransportStatus, true)
	})
	return nil
}

func (self *DeviceRemoteRpc) DnsResolverSettingsChanged(event *DeviceRemoteDnsResolverSettings, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]DnsResolverSettingsChanged")
	self.dispatch(func() {
		self.deviceRemote.dnsResolverSettingsChanged(event.DnsResolverSettings, deviceRemoteSettingReported)
	})
	return nil
}

func (self *DeviceRemoteRpc) NetworkPeersChanged(event *DeviceRemoteNetworkPeers, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]NetworkPeersChanged")
	self.dispatch(func() {
		self.deviceRemote.networkPeersChanged(event.NetworkPeers.toNetworkPeers())
	})
	return nil
}

func (self *DeviceRemoteRpc) HttpResponse(httpResponse *DeviceRemoteHttpResponse, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]HttpResponse")
	self.dispatch(func() {
		self.deviceRemote.httpResponse(httpResponse)
	})
	return nil
}

// The device process's report of an upload this remote asked for with a
// callback (DeviceLocalRpc.UploadLogsWithResult).
func (self *DeviceRemoteRpc) UploadLogsResult(result *DeviceRemoteUploadLogsResult, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]UploadLogsResult")
	self.dispatch(func() {
		self.deviceRemote.uploadLogsResult(result)
	})
	return nil
}

func (self *DeviceRemoteRpc) Close() {
	self.cancel()
}

func (self *DeviceRemoteRpc) CloseAndWait(ctx context.Context) error {
	self.Close()
	select {
	case <-self.done:
		return nil
	case <-ctx.Done():
		select {
		case <-self.done:
			return nil
		default:
			return ctx.Err()
		}
	}
}

func (self *DeviceLocalRpc) NetworkSessionsChanged(revision *NetworkSessionsRevision) {
	if revision == nil {
		return
	}
	copy := *revision
	self.reverseNotify("DeviceRemoteRpc.NetworkSessionsChanged", &copy)
}
func (self *DeviceRemoteRpc) NetworkSessionsChanged(revision *NetworkSessionsRevision, _ RpcVoid) error {
	self.dispatch(func() { self.deviceRemote.GetApi().networkSessionsChanged(revision) })
	return nil
}
