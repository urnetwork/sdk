//go:build !sidecar_page

package sdk

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// extender_status.go — the app-facing extender surface (EXTENDER.md D5, F2).
//
// Two things live here: the role, which decides whether this app is a feed
// client or a full gossip member, and the status the apps render.
//
// The role rule is platform-parameterized (`extenderRoleForPlatform`) so the
// js, mobile and desktop answers are all pinned on one host, exactly as the
// mobile memory policy is. A persisted mode overrides it in either direction.
//
// Status types are plain gomobile-bindable values: ints, int64 millisecond
// times, strings and one exported list. `Carriers` is a comma-separated string
// rather than a list, because a per-row list would be a bound object per row
// on every binding.

// The persisted gossip mode (D5).
//
// Deprecated: the sdk chooses by itself from the next module path on, which
// removes this.
const (
	ExtenderGossipModeAuto   = "auto"
	ExtenderGossipModeFeed   = "feed"
	ExtenderGossipModeMember = "member"
)

// The effective role (D5). In this phase both roles take the feed; phase 5a
// gives the member role the gossip node instead.
const (
	ExtenderRoleFeed   = "feed"
	ExtenderRoleMember = "member"
)

// The gossip status dot of the extender panel (K4), re-exported from connect
// so every app switches on a bound constant. The derivation is connect's, once
// for both roles; these are only the values it produces.
const (
	ExtenderGossipStateConnected    = connect.ExtenderGossipStateConnected
	ExtenderGossipStateConnecting   = connect.ExtenderGossipStateConnecting
	ExtenderGossipStateDisconnected = connect.ExtenderGossipStateDisconnected
)

// extenderRoleForPlatform is the D5 rule with every platform input explicit.
// A configured mode wins outright. Otherwise the feed role is taken by the
// hosts that cannot afford a mesh: the js build, which has no node at all, and
// a mobile runtime under the low-memory policy (a mobile runtime with a
// process memory budget at or below the steady target). An unset budget is not
// a low-memory host: it is a host that never declared one.
func extenderRoleForPlatform(
	mode string,
	feedOnlyBuild bool,
	mobile bool,
	memoryBudgetByteCount ByteCount,
) string {
	switch NormalExtenderGossipMode(mode) {
	case ExtenderGossipModeFeed:
		return ExtenderRoleFeed
	case ExtenderGossipModeMember:
		return ExtenderRoleMember
	}
	if feedOnlyBuild {
		return ExtenderRoleFeed
	}
	if mobileMemoryPolicyEnabledForPlatform(memoryBudgetByteCount, mobile) {
		return ExtenderRoleFeed
	}
	return ExtenderRoleMember
}

// The effective role of this process under `mode`.
func extenderRole(mode string) string {
	return extenderRoleForPlatform(
		mode,
		extenderFeedOnlyBuild,
		mobileRuntime(),
		connect.MemoryBudget(),
	)
}

// One known extender as the apps render it (F2).
type ExtenderInfo struct {
	// Base58 of the extender identity key, empty while the address is
	// unverified.
	Id        string
	Ip        string
	IpVersion int
	// The address's own color (K3), six hex digits with no leading `#`. The
	// same value `GetExtenderColorHex` returns, carried here so a row and a
	// provider dot's ring are drawn from one source.
	ColorHex string
	// Comma separated, in the record's order: "tcp,quic,dns".
	Carriers    string
	CountryCode string
	// One of active, warning, hold, unverified, revoked, expired.
	State string
	// One of dns, feed, gossip, bootstrap, manual.
	Source string
	// Unix milliseconds, 0 when there has been none.
	LastSuccessTime int64
	LastFailureTime int64
	SuccessCount    int
	FailureCount    int
	// Live dials over this address right now.
	InUse int
	// Unix milliseconds of the record expiry, 0 when unverified.
	ExpireTime int64
}

type ExtenderInfoList struct {
	exportedList[*ExtenderInfo]
}

func NewExtenderInfoList() *ExtenderInfoList {
	return &ExtenderInfoList{
		exportedList: *newExportedList[*ExtenderInfo](),
	}
}

// The whole extender surface of one network space (F2).
type ExtenderStatus struct {
	// feed or member (D5).
	Role          string
	FeedConnected bool
	FeedIp        string
	// The mesh of the member role's node (D1, F2). A feed app reports no mesh.
	GossipConnected bool
	GossipPeerCount int
	// The status dot of the gossip panel (K4, K5): connected, connecting or
	// disconnected. The two roles read different evidence -- the feed role its
	// stream, the member role its mesh -- and connect derives both, so every
	// app draws one value.
	GossipState string
	// Records and revocations applied from the feed or the mesh in the
	// trailing 60 s, which is the rate the panel prints (K4).
	EventCountLastMinute int
	KnownCount           int
	// Addresses carrying at least one live connection right now (K4). This is
	// the "N" of the panel's "N of M" and the number of rings it draws.
	ActiveCount int
	// Every usable directory entry: known, key active, not on hold (K4) --
	// what the strategy would actually dial. The "M" of "N of M". It is
	// normally the larger of the two, but an address that just went on hold
	// while a connection is still live counts in ActiveCount and not here.
	ReserveCount int
	WarningCount int
	HoldCount    int
	// Unix milliseconds, 0 when there has been no sample.
	LastSampleTime int64
	LastError      string
	Extenders      *ExtenderInfoList

	// The gated preference (connect/EXTENDER-UPDATE2.md §1.1), labels and
	// counts only: whether it is on for this space; its mode -- off, attempt,
	// gated or fallback, empty before a connection first needed an extender;
	// why the verified open fallback is in force, empty outside it; the
	// usable gated identities of the host's families; what the last release
	// request came to (ok, a refusal or empty outcome, or failed), empty
	// before the first; and the earliest expiry of the gated records held,
	// unix milliseconds, 0 for none.
	GatedPreference       bool
	GatedMode             string
	GatedFallbackReason   string
	GatedUsableCount      int
	GatedReleaseOutcome   string
	GatedRecordExpireTime int64

	// The always use extenders setting in force on the space's strategy
	// (EXTENDER-ALWAYS.md; connect EXTENDER.md E9): every dial to the platform
	// goes through an extender, never directly.
	AlwaysUseExtenders bool
	// With the setting on, no extender carries a live connection right now and
	// the last complete attempt to reach the platform through extenders
	// reached none (connect ClientStrategy.ExtenderUnreachableMonitor). The
	// drawer shows "No extender reachable" while it is true. False whenever
	// the setting is off.
	NoExtenderReachable bool
}

type ExtenderStatusChangeListener interface {
	ExtenderStatusChanged(status *ExtenderStatus)
}

// The current status. A space with no extender directory -- a url-only space,
// or one built without storage by a host that disabled discovery -- reports an
// empty status rather than nil, so a caller never has to branch.
func (self *NetworkSpace) GetExtenderStatus() *ExtenderStatus {
	role := extenderRole(self.GetExtenderGossipMode())
	status := &ExtenderStatus{
		Role:      role,
		Extenders: NewExtenderInfoList(),
	}
	// read before the counts, and decided once the live count is known
	extenderUnreachable := false
	if self.clientStrategy != nil {
		status.AlwaysUseExtenders = self.clientStrategy.AlwaysUseExtenders()
		extenderUnreachable = status.AlwaysUseExtenders && self.clientStrategy.ExtenderUnreachableMonitor().Value()
	}
	var networkStatus *connect.ExtenderNetworkClientStatus
	if networkClient := self.getExtenderNetworkClient(); networkClient != nil {
		clientStatus := networkClient.Status()
		networkStatus = &clientStatus
		status.FeedConnected = clientStatus.FeedConnected
		if clientStatus.FeedIp.IsValid() {
			status.FeedIp = clientStatus.FeedIp.String()
		}
		status.LastSampleTime = extenderStatusTimeMs(clientStatus.LastSampleTime)
		status.LastError = clientStatus.LastError
	}
	extenderNode := self.getExtenderNode()
	status.GossipConnected = extenderNode.gossipConnected()
	status.GossipPeerCount = extenderNode.gossipPeerCount()
	status.GossipState = extenderGossipState(
		role,
		networkStatus,
		extenderNode.gossipPeerCount(),
		extenderNode.gossipConnecting(),
	)
	if self.extenderDirectory == nil {
		// no directory, no extender to carry a connection
		status.NoExtenderReachable = extenderUnreachable
		return status
	}
	status.EventCountLastMinute = self.extenderDirectory.EventCountLastMinute()
	snapshot := self.extenderDirectory.Snapshot()
	status.KnownCount = snapshot.KnownCount
	// K4 redefines the panel's count: N is the addresses carrying a live
	// connection, M every usable entry -- known, key active and not on hold,
	// which is what the strategy would dial.
	status.ActiveCount = snapshot.InUseCount
	status.ReserveCount = self.extenderDirectory.UsableCount(0)
	// a live connection through an extender is one reachable, whatever the
	// last round of a request came to
	status.NoExtenderReachable = extenderUnreachable && status.ActiveCount == 0
	status.WarningCount = snapshot.WarningCount
	status.HoldCount = snapshot.HoldCount
	gated := self.extenderDirectory.GatedPreference()
	status.GatedPreference = gated.Enabled
	status.GatedMode = gated.Mode
	status.GatedFallbackReason = gated.FallbackReason
	status.GatedReleaseOutcome = gated.ReleaseOutcome
	// live, where the policy's own count is as of its last judgment
	gatedRecords := self.extenderDirectory.GatedRecordSummary()
	status.GatedUsableCount = gatedRecords.UsableCount
	status.GatedRecordExpireTime = extenderStatusTimeMs(gatedRecords.EarliestExpireTime)
	// the rows are one object, and their texts are the directory's own, which
	// it makes once for each extender (newSpaceExtenderDirectory)
	extenderInfos := make([]ExtenderInfo, len(snapshot.Entries))
	status.Extenders.values = make([]*ExtenderInfo, 0, len(snapshot.Entries))
	for i, entry := range snapshot.Entries {
		extenderInfo := &extenderInfos[i]
		*extenderInfo = ExtenderInfo{
			Id:              entry.PublicKeyText,
			Ip:              entry.IpText,
			IpVersion:       entry.IpVersion,
			ColorHex:        entry.ColorHex,
			CountryCode:     entry.CountryCode,
			State:           entry.State,
			Source:          entry.Source,
			LastSuccessTime: extenderStatusTimeMs(entry.LastSuccessTime),
			LastFailureTime: extenderStatusTimeMs(entry.LastFailureTime),
			SuccessCount:    entry.SuccessCount,
			FailureCount:    entry.FailureCount,
			InUse:           entry.InUse,
			ExpireTime:      extenderStatusTimeMs(entry.ExpireTime),
		}
		if 0 < i && slices.Equal(entry.Carriers, snapshot.Entries[i-1].Carriers) {
			// most extenders offer the same ones
			extenderInfo.Carriers = extenderInfos[i-1].Carriers
		} else {
			extenderInfo.Carriers = strings.Join(entry.Carriers, ",")
		}
		status.Extenders.Add(extenderInfo)
	}
	return status
}

// The gossip state one space reports (K4, K5). The role decides which evidence
// is read: a feed app has a stream, a member has a mesh. Reading the wrong one
// is the failure this exists to prevent -- a member holds no subscription, so
// its feed fields are false and would draw a red dot over a healthy mesh.
//
// A feed app with no refresh loop -- a space with nothing to resolve -- has no
// stream to be up and reads disconnected, which is what "disabled" looks like.
func extenderGossipState(
	role string,
	networkStatus *connect.ExtenderNetworkClientStatus,
	meshPeerCount int,
	connecting bool,
) string {
	if role == ExtenderRoleMember {
		return connect.ExtenderGossipStateForMember(meshPeerCount, connecting)
	}
	if networkStatus == nil {
		return connect.ExtenderGossipStateDisconnected
	}
	return connect.ExtenderGossipStateForFeed(*networkStatus)
}

// The empty status a caller that cannot describe an extender network reports:
// a hosted device, whose space is shared across unrelated customers, and a
// remote device that has never reached its local. Never nil, so no app has to
// branch (K5).
func emptyExtenderStatus() *ExtenderStatus {
	return &ExtenderStatus{
		Role:        ExtenderRoleFeed,
		GossipState: connect.ExtenderGossipStateDisconnected,
		Extenders:   NewExtenderInfoList(),
	}
}

func extenderStatusTimeMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// The persisted gossip mode of this space (D5). A space with no storage always
// reads auto.
//
// Deprecated: the sdk chooses by itself from the next module path on, which
// removes this.
func (self *NetworkSpace) GetExtenderGossipMode() string {
	return extenderGossipMode(self.asyncLocalState)
}

// The persisted mode of one local state, which the space construction reads
// before there is a space to ask.
func extenderGossipMode(asyncLocalState *AsyncLocalState) string {
	if asyncLocalState == nil {
		return ExtenderGossipModeAuto
	}
	return asyncLocalState.GetLocalState().GetExtenderGossipMode()
}

// Persists the gossip mode and publishes the new status, so a ui that changed
// the mode sees the role it now has without asking again.
//
// Deprecated: the sdk chooses by itself from the next module path on, which
// removes this.
func (self *NetworkSpace) SetExtenderGossipMode(mode string) {
	mode = NormalExtenderGossipMode(mode)
	if self.asyncLocalState != nil {
		self.asyncLocalState.serialAsync(func() error {
			return self.asyncLocalState.GetLocalState().SetExtenderGossipMode(mode)
		})
	}
	self.extenderStatusChanged()
}

// AddExtenderStatusChangeListener subscribes to the extender status. The
// callbacks are coalesced to at most one per epoch by the space's watch loop,
// which is what keeps a burst of applied records from becoming a burst of ui
// work.
func (self *NetworkSpace) AddExtenderStatusChangeListener(
	listener ExtenderStatusChangeListener,
) Sub {
	callbackId := self.extenderStatusChangeListeners.Add(listener)
	return newSub(func() {
		self.extenderStatusChangeListeners.Remove(callbackId)
	})
}

// Tells the listeners the status as it is now. One caller at a time builds it and
// hands it over, so the last one handed over is the newest: a call meanwhile, a
// listener's own included, returns at once and has that caller build once more.
// No lock is held across a listener.
func (self *NetworkSpace) extenderStatusChanged() {
	if self.extenderStatusChangeCount.Add(1) != 1 {
		return
	}
	for {
		changeCount := self.extenderStatusChangeCount.Load()
		// a panic is contained, or no later call would tell anything
		connect.HandleError(self.tellExtenderStatus)
		if self.extenderStatusChangeCount.Add(-changeCount) == 0 {
			return
		}
	}
}

// The status is built only for a listener: it sorts and copies every extender of
// the directory, which changes up to once an epoch whether or not a panel that
// shows it is open. A listener closed while it is built is not called.
func (self *NetworkSpace) tellExtenderStatus() {
	if len(self.extenderStatusChangeListeners.Get()) == 0 {
		return
	}
	status := self.GetExtenderStatus()
	for _, listener := range self.extenderStatusChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ExtenderStatusChanged(status)
		})
	}
}

// testingBeforeExtenderStatusWatch, when set, runs in a space's extender
// status watch goroutine, with that space, before the watch waits on anything.
// A test holds it to land a change before the watch runs; production never
// sets it.
var testingBeforeExtenderStatusWatch atomic.Pointer[func(networkSpace *NetworkSpace)]

// Starts the extender status watch of a space that keeps a directory. Every
// channel the watch waits on first is armed here, before the goroutine exists,
// so a change that lands the instant the constructor returns wakes the watch
// instead of closing a channel it has not armed yet (F2, K5). No rescue handler:
// the watch contains a panic to one tick, and a failure to render status must
// never tear the space down.
func (self *NetworkSpace) startExtenderStatusWatch() {
	if self.extenderDirectory == nil {
		return
	}
	wake := self.armExtenderStatusWake()
	go connect.HandleError(func() {
		if hook := testingBeforeExtenderStatusWatch.Load(); hook != nil {
			(*hook)(self)
		}
		self.watchExtenderStatus(wake)
	})
}

// The channels one round of the extender status watch waits on, each armed at
// the instant of its read, so a change after the read wakes the round.
type extenderStatusWake struct {
	directoryUpdate chan struct{}
	networkUpdate   chan struct{}
	nodeChange      chan struct{}
	nodeUpdate      chan struct{}
	// the strategy's report of whether an extender was reached, which the
	// status's NoExtenderReachable reads; nil for a space without a strategy
	extenderReachUpdate chan struct{}
}

// Arms one round of the watch, the first before its goroutine starts and every
// later one after the epoch.
func (self *NetworkSpace) armExtenderStatusWake() extenderStatusWake {
	wake := extenderStatusWake{}
	_, wake.directoryUpdate = self.extenderDirectory.ChangeMonitor().Get()
	// the client is replaced by a settings change (K6), so the round that
	// wakes on the swap re-subscribes to the client the space now runs
	if networkClient := self.getExtenderNetworkClient(); networkClient != nil {
		_, wake.networkUpdate = networkClient.StatusMonitor().Get()
	}
	// the node itself is replaced when the provider extender role starts and
	// stops, so the swap is a change and the new node is what the next round
	// waits on (G2)
	wake.nodeChange = self.extenderNodeMonitor.NotifyChannel()
	wake.nodeUpdate = self.getExtenderNode().statusUpdate()
	if self.clientStrategy != nil {
		_, wake.extenderReachUpdate = self.clientStrategy.ExtenderUnreachableMonitor().Get()
	}
	return wake
}

// watchExtenderStatus emits at most one status per epoch, carrying the
// complete state (F2).
//
// It waits for a change, sleeps the epoch so a burst collapses, and only then
// re-arms and reads. Arming before the epoch would leave the next round
// already triggered by the same burst the snapshot already carries, and would
// emit an identical status one epoch later. See DeviceLocal.watchNetworkPeers
// for the same shape.
//
// wake is the first round, armed by startExtenderStatusWatch before this
// goroutine started.
func (self *NetworkSpace) watchExtenderStatus(wake extenderStatusWake) {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-wake.directoryUpdate:
		case <-wake.networkUpdate:
		case <-wake.nodeChange:
		case <-wake.nodeUpdate:
		case <-wake.extenderReachUpdate:
		}
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(extenderStatusEpoch):
		}
		wake = self.armExtenderStatusWake()
		// contain a panic to the tick: a failed emit must never end the watch,
		// which would silently stop every extender update for the session
		connect.HandleError(self.extenderStatusChanged)
	}
}

// At most one status callback per second (F2).
const extenderStatusEpoch = 1 * time.Second
