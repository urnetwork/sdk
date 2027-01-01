//go:build !sidecar_page

package sdk

import (
	"math"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// gomobile does not bind time.Duration, so durations cross the boundary as
// milliseconds
func millis(milliseconds int64) time.Duration {
	return time.Duration(milliseconds) * time.Millisecond
}

// Bound only this affinity setting before conversion: an overflowing positive
// age must not become disabled, nor a negative disabled value become positive.
func affinityMaxTimeFromMillis(milliseconds int64) time.Duration {
	const maximumMillis = int64(math.MaxInt64) / int64(time.Millisecond)
	return time.Duration(max(-maximumMillis, min(milliseconds, maximumMillis))) * time.Millisecond
}

// multiClient returns the remote multi client when one is connected. Every
// control here is a no-op while disconnected, since there are no exits to act
// on -- the menu reads that back as an empty exit list rather than an error.
func (self *DeviceLocal) multiClient() (*connect.RemoteUserNatMultiClient, bool) {
	var remoteUserNatClient connect.UserNatClient
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		remoteUserNatClient = self.remoteUserNatClient
	}()
	multi, ok := remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
	return multi, ok
}

// Developer-menu controls for the multi-exit reliability behavior.
//
// Six reliability fixes ship default-on, each addressing a different way a
// flow can freeze when its exit misbehaves. Which one matters for a given
// user is not something the code can decide -- it needs measuring against a
// live connection. These bind the connect-side primitives so the app can turn
// each fix off and back on while a freeze is happening, watch the exits, and
// reproduce the failures deliberately instead of waiting for them.
//
// Everything here is gomobile-safe: no maps, no slices across the boundary,
// lists via the exportedList wrapper, durations as milliseconds since gomobile
// does not bind time.Duration.

// ReliabilitySettings mirrors connect.ReliabilitySettings with gomobile-safe
// field types.
type ReliabilitySettings struct {
	// UdpTeardownSignal sends an icmp unreachable when a udp flow's exit is
	// removed, so dns and quic learn the path is gone instead of stalling
	UdpTeardownSignal bool
	// QuicRebindOnExitLoss re-pins an established quic (udp/443) flow to a
	// live replacement exit inside the removal of its dying exit, so the
	// app's next packet egresses through a warm exit and the server
	// path-validates the same quic connection id from a new address --
	// recovery in one packet interval instead of waiting out a re-race.
	// false restores teardown-on-removal for every flow, the A/B comparison
	// point
	QuicRebindOnExitLoss bool
	// DialFailureRerace moves a flow to another exit when a provider reports it
	// could not open the upstream connection, instead of letting the flow hang
	DialFailureRerace bool
	// TcpCollapseMaxHoldMillis bounds how long a stalled exit may keep
	// swallowing a sender's retransmits. 0 disables the bound
	TcpCollapseMaxHoldMillis int64
	// SendStallTimeoutMillis is how long an exit may hold unacknowledged sends
	// before it is treated as failed and removed. 0 waits for the 30s ack
	// timeout instead, which is what freezes a flow until the app retries
	SendStallTimeoutMillis int64
	// How long a hole in an exit's return stream may stay open before new
	// flows avoid the exit until it fills. 0 disables the hold
	ReceiveGapStallTimeoutMillis int64
	// ClusterAffinityFallback groups a site's ips when no hostname is known
	ClusterAffinityFallback bool
	// ServerNameAffinityBridge converges late-named flows onto the exit an
	// earlier flow to the same destination already uses
	ServerNameAffinityBridge bool
	// SequenceIdleTimeoutMillis is the idle bound for non-tcp flows
	SequenceIdleTimeoutMillis int64
	// TcpSequenceIdleTimeoutMillis is the idle bound for tcp flows. 0 falls
	// back to SequenceIdleTimeoutMillis
	TcpSequenceIdleTimeoutMillis int64
	// BlackholeReceiveTimeoutMillis bounds the weaker blackhole signal: the
	// provider is acknowledging our sends, so it is alive, but nothing has
	// come back from the destination. That is ambiguous -- a flow waiting on a
	// slow origin looks the same -- and removing an exit kills every flow on
	// it, so it gets a longer bar than the unambiguous "acknowledges nothing"
	// case. At 5s this removed a provider roughly every 18s under real load.
	// 0 disables the check, which is the comparison point for measuring how
	// much churn it causes.
	BlackholeReceiveTimeoutMillis int64
	// MaxFlowsPerExit bounds how many live flows may be pinned to one exit.
	// Providers are split-tcp, so removing an exit destroys every flow on it.
	// Measured over 40 minutes of real use: 25 removals destroyed 821 flows,
	// but four of them accounted for 756 -- the worst single event was 484
	// connections at once, a visible stall. 0 is unbounded, the previous
	// behavior. The cost is that a site's flows can be split across exits, so
	// it sees more than one egress ip.
	MaxFlowsPerExit int32
	// AffinityStickyPastCap exempts a site's OWN growth from the flow cap: a
	// new flow whose site already lives on an exit stays there even past
	// MaxFlowsPerExit, while races and rebinds (placements that would put a
	// new site on the exit) stay capped. This is what keeps a busy site on
	// one egress ip -- video cdns bind signed media urls to the client ip,
	// and the cap veto was splitting exactly the sites that were busiest.
	// false restores the veto, the A/B comparison point.
	AffinityStickyPastCap bool
	// Caps healthy IP/domain donor reuse for ordinary new connections by the
	// original connection creation age, including setup time. Inherited reuse
	// does not renew that origin. Warned or unhealthy donors always yield to a
	// fresh race. Connect supplies the one-minute default; <=0 disables reuse.
	// Existing connections and explicit app/host pins are unchanged.
	// Values outside time.Duration's whole-millisecond range saturate without
	// changing sign.
	AffinityMaxTimeMillis int64
	// PerformanceAwareAffinity checks a live or recently completed TCP/443
	// provider's peak inner-TCP ACK rate against its advertised bandwidth prior
	// when weighting a fresh race. Within the affinity age cap, the same
	// evidence can veto a slow donor. Established flows and explicit pins
	// are never moved.
	PerformanceAwareAffinity bool
	// MaxStickyFlowsPerExit bounds an exit that grew past MaxFlowsPerExit
	// through affinity. Only the oldest idle TCP flows are retired, so active
	// requests keep one egress IP. 0 disables the bound.
	MaxStickyFlowsPerExit int32
	// StickyFlowIdleTimeoutMillis is the minimum idle age for that retirement.
	// 0 disables it even when MaxStickyFlowsPerExit is nonzero.
	StickyFlowIdleTimeoutMillis int64
	// ScoredAffinityDonor ranks the eligible affinity donors of a new flow by
	// their placement score instead of taking the newest. false, the default,
	// keeps the newest-donor scan.
	ScoredAffinityDonor bool
	// Deprecated: has no effect. Removed with the next module path. Fresh
	// flows now always scatter from a quarantined donor; a sustained
	// no-receive verdict must not attract another H1 handshake.
	QuarantineGroupFollow bool
	// Deprecated: has no effect. Removed with the next module path. Fresh
	// flows no longer follow a quarantined exit regardless of this value.
	GroupFollowWindowMillis int64
	// UplinkStalenessGateMillis is how long the whole tunnel may go without a
	// single provider-originated ingress packet before the receive-branch
	// blackhole verdicts are held as inadmissible. Tunnel-wide silence
	// convicts the phone's own uplink, not the providers: one wifi network
	// migration executed 7 exits in 79s, every verdict no-receive-ack with
	// nothing received anywhere. 0 disables the gate, which is the comparison
	// point for measuring how many verdicts it holds.
	UplinkStalenessGateMillis int64
	// UplinkStalenessMaxHoldMillis bounds how long the uplink staleness gate
	// holds the verdicts through continuous staleness, so a window that is
	// really dead is still recycled. Connect's default is 60s. 0 permits
	// verdicts at once, so the gate never holds.
	UplinkStalenessMaxHoldMillis int64
	// SoftVerdictDemote demotes the soft removal verdicts (no-receive-ack,
	// no-receive-syn, stats-unhealthy) against an exit carrying live flows:
	// the exit is warned out of selection and kept, its established flows
	// running, until it is flowless or the same evidence has held
	// continuously past the sustained bound. false restores the pre-change
	// execute-immediately behavior, which is the A/B comparison point.
	SoftVerdictDemote bool
	// RemovalBudgetCount and RemovalBudgetWindowMillis are the verdict-removal
	// storm breaker: at most this many verdict-driven removals per window per
	// budget window, the rest deferred (warned and kept) until budget ages
	// back in. A removal storm is more likely one local cause than that many
	// independent provider failures. User action, dead-transport cleanup,
	// lifetime drains, and capacity collapse are exempt. 0 count turns the
	// breaker off.
	RemovalBudgetCount        int32
	RemovalBudgetWindowMillis int64
	// StandingReserve sizes each window one spare exit beyond its computed
	// target (bounded by the window hard max), so a failed or draining exit's
	// replacement is already connected when it is needed -- measured without
	// it, failover backfill took ~45s because replacement only started after
	// a loss. false restores exact-target sizing, the A/B comparison point.
	StandingReserve bool
	// EffectiveTierSelection ranks exits for new flows by the platform tier
	// plus live demerits (dial starvation +2, active or recently survived
	// quarantine +2, unhealthy stats window +1), so a provider failing dials
	// falls in the ranking within about a second while promotion back is
	// slow and requires positive evidence. false selects on the static
	// platform tier alone, the A/B comparison point.
	EffectiveTierSelection bool
	// MinBlackholeDestinations is how many distinct destinations the silence
	// verdicts need before they can fire: the stats window's sends for the
	// no-receive-ack verdict, and the connect attempt's unanswered connects
	// for the no-receive-syn verdict, so one dead or refusing website cannot
	// convict an exit. 0 or 1 restores the single-destination behavior, the
	// A/B comparison point.
	MinBlackholeDestinations int32
	// BlackholeLoadCorroboration widens the corroboration with load: the
	// effective distinct-destination requirement for the soft no-receive
	// verdict is max(MinBlackholeDestinations, flowCount/this). The busier
	// the exit, the broader the silence must be before suspicion is
	// admissible -- at the default 8, a 24-flow exit needs 3 silent
	// destinations instead of 2. 0 disables the scaling, the flat A/B
	// comparison point.
	BlackholeLoadCorroboration int32
	// ProviderProbe enables client-side provider qualification: crafted tcp
	// and dns probes through each exit to real destinations, where an answer
	// PROVES the provider dials the internet and a non-answer proves nothing
	// at all -- probes qualify, they never convict. Off removes the whole
	// mechanism (no probes, no demerit, no admit preference), the A/B
	// comparison point.
	ProviderProbe bool
	// ProbeTimeoutMillis bounds one probe pass. 0 falls back to the built-in
	// 4s. It bounds how long positive evidence is waited for, never a timer
	// that produces a verdict.
	ProbeTimeoutMillis int64
	// ProbeSampleHostCount is how many health hosts one qualification pass
	// asks about. 0 (the default) means the ENTIRE embedded table every pass;
	// a positive value narrows the pass to a rotating block of that many
	// hosts. Width costs a few kilobytes per pass, never wall time -- every
	// probe of a pass is in flight together against one timeout.
	ProbeSampleHostCount int32
	// ProbeSilenceWarnStreak: after this many consecutive probe passes
	// answered with total silence (no answer, no dns resolution), the exit is
	// warned out of new-flow placement -- the compensation for provider
	// devices that leave the network mid-session. Placement only: removal
	// stays traffic-based, and any evidence of life clears the streak. 0 is
	// off.
	ProbeSilenceWarnStreak int32
	// SharedFateMinExits / SharedFateWindowMillis: when at least MinExits
	// distinct exits develop silence/stall evidence inside one window, the
	// shared path is the likely cause and destructive verdicts hold while
	// the correlation stands. 0 for either is off.
	SharedFateMinExits     int32
	SharedFateWindowMillis int64
	// EvaluationPoolMultiple makes window expansion request and ping-evaluate
	// this multiple of the candidates it needs, admit the needed count
	// preferring qualified providers, and politely cancel the flowless
	// surplus. Applies to the candidate-request count only -- window size
	// bounds are untouched. 1 restores exact-count evaluation, the A/B
	// comparison point; 2 is the mainnet-aggressive default.
	EvaluationPoolMultiple int32
	// FormationPollTimeoutMillis is how often a flow with no candidate exits at
	// all re-checks its forming window. While the window is empty there is
	// nothing to race, only the wait for the first client to land, and polling
	// that wait at the 2s send-retry pace left the first dns+syn of a fresh
	// connect sitting up to 2s after an exit was already usable. 0 falls back to
	// the send-retry pace, the pre-change behavior -- unlike the other duration
	// knobs here, 0 is not "off".
	FormationPollTimeoutMillis int64
	// WindowOutcomeDeadlineMillis is the window outcome watchdog: a window
	// that has added no provider this long after it first tried to expand
	// gets one silent rebuild, the programmatic form of a manual disconnect
	// and reconnect. Connect's default is 45s. 0 disables the rebuild and the
	// failed latch below.
	WindowOutcomeDeadlineMillis int64
	// WindowOutcomeRebuildDeadlineMillis is the watchdog's second half: no
	// provider added this long after the rebuild latches the failed state,
	// which a provider added later clears. Connect's default is 45s. 0
	// disables the failed latch only.
	WindowOutcomeRebuildDeadlineMillis int64
	// BusyProbe interposes an active liveness probe on the send-stall bar:
	// instead of convicting a stalled exit immediately, one control ping is
	// fired through it with a snappy budget -- an ack acquits (the exit is
	// congested but alive, the stall clock is cleared), a timeout convicts with
	// the same "send stalled" reason. A congested-but-alive exit answers and
	// keeps its flows; a dead one is still removed. false convicts immediately,
	// the A/B comparison point.
	BusyProbe bool
	// BusyProbeBudgetMillis is how long a busy probe waits for its ack before
	// the exit is convicted. 0 derives max(1s, SendStallTimeout/2). Only has an
	// effect while BusyProbe is on.
	BusyProbeBudgetMillis int64
	// SchedulerPauseToleranceMillis is how much later than armed a timer may
	// fire before the gap is read as a host suspend (doze, freezer, thermal)
	// rather than a real stall: verdicts collected across the pause are held and
	// the receive clocks rebased, so a just-resumed phone does not convict every
	// exit at once. 0 disables the suspend detector, the A/B comparison point.
	SchedulerPauseToleranceMillis int64
	// SchedulerPauseRecoveryTimeoutMillis is how long after a detected suspend
	// the hold stays in effect, giving the transports time to re-register and
	// the first return packets to land before convictions resume. 0 falls back
	// to the built-in 5s (only meaningful while the detector is on).
	SchedulerPauseRecoveryTimeoutMillis int64
	// BlackholeConnectComparativeTimeoutMillis is the shorter bar the
	// no-receive-syn blackhole branch fires at while the rest of the pool is
	// demonstrably working -- two sibling exits receiving return traffic right
	// now removes the ambiguity that makes the full 30s bar patient, so an exit
	// that has established nothing is cut ~20s sooner. 0 disables the cut,
	// restoring the single full bar, the A/B comparison point.
	BlackholeConnectComparativeTimeoutMillis int64
	// HeartbeatIntervalMillis is how often the multi client logs one line
	// summarizing live state (exits, proven, quarantined, flows, held, rebinds,
	// probes). Mirrored so a field capture can silence the beat to keep an hour
	// of buffer, or speed it up to spot a transition, without a reconnect. 0
	// disables the heartbeat.
	HeartbeatIntervalMillis int64

	// Smart routing (Phase 1). These five are what RoutingTier's off/light/full
	// dial sets (see routing_tier.go); they are included here, in the same
	// round-trip struct as every other control, so a developer-menu
	// GetReliabilitySettings -> flip one field -> SetReliabilitySettings cycle
	// does not silently drop the routing tier's knobs back to zero. All
	// zero-value-off, so an older stored override applied here keeps today's
	// placement.
	ScoredPlacement bool
	// PlacementHysteresisPct is the percent a candidate must beat the current
	// pick by before displacing it; 0 is plain greater-than.
	PlacementHysteresisPct float64
	// PlacementDemoteConsecutive is how many consecutive worse samples a
	// candidate needs before it actually demotes; <=1 acts on every sample.
	PlacementDemoteConsecutive int32
	// RewardInstrumentation emits reward observability lines; false emits none.
	RewardInstrumentation bool
	// LightClassifier installs connect's light-tier flow classifier, which
	// names a flow's class for scored placement. Connect's default is on.
	// Unlike the other controls, a change takes effect on the next flow:
	// SetReliabilitySettings installs or clears the classifier itself.
	LightClassifier bool
	// QuarantineDampening escalates a quarantine episode's hold time by prior
	// reconvictions (60s -> 120s -> 240s) instead of the flat hold every
	// episode gets by default. See the QUARANTINE-DAMPENING CAVEAT in
	// routing_tier.go: the reconviction counter does not yet decay within a
	// session.
	QuarantineDampening bool
	// QuarantineReentryRampMillis ramps a released exit back to full scored
	// placement standing over this long after its quarantine lifts. 0, the
	// default, restores full standing at once.
	QuarantineReentryRampMillis int64
}

func reliabilitySettingsFromConnect(reliabilitySettings *connect.ReliabilitySettings) *ReliabilitySettings {
	if reliabilitySettings == nil {
		return &ReliabilitySettings{}
	}
	return &ReliabilitySettings{
		UdpTeardownSignal:             reliabilitySettings.UdpTeardownSignal,
		QuicRebindOnExitLoss:          reliabilitySettings.QuicRebindOnExitLoss,
		DialFailureRerace:             reliabilitySettings.DialFailureRerace,
		TcpCollapseMaxHoldMillis:      reliabilitySettings.TcpCollapseMaxHold.Milliseconds(),
		SendStallTimeoutMillis:        reliabilitySettings.SendStallTimeout.Milliseconds(),
		ReceiveGapStallTimeoutMillis:  reliabilitySettings.ReceiveGapStallTimeout.Milliseconds(),
		ClusterAffinityFallback:       reliabilitySettings.ClusterAffinityFallback,
		ServerNameAffinityBridge:      reliabilitySettings.ServerNameAffinityBridge,
		SequenceIdleTimeoutMillis:     reliabilitySettings.SequenceIdleTimeout.Milliseconds(),
		TcpSequenceIdleTimeoutMillis:  reliabilitySettings.TcpSequenceIdleTimeout.Milliseconds(),
		BlackholeReceiveTimeoutMillis: reliabilitySettings.BlackholeReceiveTimeout.Milliseconds(),
		MaxFlowsPerExit:               int32(reliabilitySettings.MaxFlowsPerExit),
		AffinityStickyPastCap:         reliabilitySettings.AffinityStickyPastCap,
		AffinityMaxTimeMillis:         reliabilitySettings.AffinityMaxTime.Milliseconds(),
		PerformanceAwareAffinity:      reliabilitySettings.PerformanceAwareAffinity,
		MaxStickyFlowsPerExit:         int32(reliabilitySettings.MaxStickyFlowsPerExit),
		StickyFlowIdleTimeoutMillis:   reliabilitySettings.StickyFlowIdleTimeout.Milliseconds(),
		ScoredAffinityDonor:           reliabilitySettings.ScoredAffinityDonor,
		QuarantineGroupFollow:         reliabilitySettings.QuarantineGroupFollow,
		GroupFollowWindowMillis:       reliabilitySettings.GroupFollowWindow.Milliseconds(),
		UplinkStalenessGateMillis:     reliabilitySettings.UplinkStalenessGate.Milliseconds(),
		UplinkStalenessMaxHoldMillis:  reliabilitySettings.UplinkStalenessMaxHold.Milliseconds(),
		SoftVerdictDemote:             reliabilitySettings.SoftVerdictDemote,
		RemovalBudgetCount:            int32(reliabilitySettings.RemovalBudgetCount),
		RemovalBudgetWindowMillis:     reliabilitySettings.RemovalBudgetWindow.Milliseconds(),
		StandingReserve:               reliabilitySettings.StandingReserve,
		EffectiveTierSelection:        reliabilitySettings.EffectiveTierSelection,
		MinBlackholeDestinations:      int32(reliabilitySettings.MinBlackholeDestinations),
		BlackholeLoadCorroboration:    int32(reliabilitySettings.BlackholeLoadCorroboration),
		ProviderProbe:                 reliabilitySettings.ProviderProbe,
		ProbeTimeoutMillis:            reliabilitySettings.ProbeTimeout.Milliseconds(),
		ProbeSampleHostCount:          int32(reliabilitySettings.ProbeSampleHostCount),
		ProbeSilenceWarnStreak:        int32(reliabilitySettings.ProbeSilenceWarnStreak),
		SharedFateMinExits:            int32(reliabilitySettings.SharedFateMinExits),
		SharedFateWindowMillis:        reliabilitySettings.SharedFateWindow.Milliseconds(),
		EvaluationPoolMultiple:        int32(reliabilitySettings.EvaluationPoolMultiple),

		FormationPollTimeoutMillis:               reliabilitySettings.FormationPollTimeout.Milliseconds(),
		WindowOutcomeDeadlineMillis:              reliabilitySettings.WindowOutcomeDeadline.Milliseconds(),
		WindowOutcomeRebuildDeadlineMillis:       reliabilitySettings.WindowOutcomeRebuildDeadline.Milliseconds(),
		BusyProbe:                                reliabilitySettings.BusyProbe,
		BusyProbeBudgetMillis:                    reliabilitySettings.BusyProbeBudget.Milliseconds(),
		SchedulerPauseToleranceMillis:            reliabilitySettings.SchedulerPauseTolerance.Milliseconds(),
		SchedulerPauseRecoveryTimeoutMillis:      reliabilitySettings.SchedulerPauseRecoveryTimeout.Milliseconds(),
		BlackholeConnectComparativeTimeoutMillis: reliabilitySettings.BlackholeConnectComparativeTimeout.Milliseconds(),
		HeartbeatIntervalMillis:                  reliabilitySettings.HeartbeatInterval.Milliseconds(),

		ScoredPlacement:             reliabilitySettings.ScoredPlacement,
		PlacementHysteresisPct:      reliabilitySettings.PlacementHysteresisPct,
		PlacementDemoteConsecutive:  int32(reliabilitySettings.PlacementDemoteConsecutive),
		RewardInstrumentation:       reliabilitySettings.RewardInstrumentation,
		LightClassifier:             reliabilitySettings.LightClassifier,
		QuarantineDampening:         reliabilitySettings.QuarantineDampening,
		QuarantineReentryRampMillis: reliabilitySettings.QuarantineReentryRamp.Milliseconds(),
	}
}

func (self *ReliabilitySettings) toConnect() *connect.ReliabilitySettings {
	return &connect.ReliabilitySettings{
		UdpTeardownSignal:          self.UdpTeardownSignal,
		QuicRebindOnExitLoss:       self.QuicRebindOnExitLoss,
		DialFailureRerace:          self.DialFailureRerace,
		TcpCollapseMaxHold:         millis(self.TcpCollapseMaxHoldMillis),
		SendStallTimeout:           millis(self.SendStallTimeoutMillis),
		ReceiveGapStallTimeout:     millis(self.ReceiveGapStallTimeoutMillis),
		ClusterAffinityFallback:    self.ClusterAffinityFallback,
		ServerNameAffinityBridge:   self.ServerNameAffinityBridge,
		SequenceIdleTimeout:        millis(self.SequenceIdleTimeoutMillis),
		TcpSequenceIdleTimeout:     millis(self.TcpSequenceIdleTimeoutMillis),
		BlackholeReceiveTimeout:    millis(self.BlackholeReceiveTimeoutMillis),
		MaxFlowsPerExit:            int(self.MaxFlowsPerExit),
		AffinityStickyPastCap:      self.AffinityStickyPastCap,
		AffinityMaxTime:            affinityMaxTimeFromMillis(self.AffinityMaxTimeMillis),
		PerformanceAwareAffinity:   self.PerformanceAwareAffinity,
		MaxStickyFlowsPerExit:      int(self.MaxStickyFlowsPerExit),
		StickyFlowIdleTimeout:      millis(self.StickyFlowIdleTimeoutMillis),
		ScoredAffinityDonor:        self.ScoredAffinityDonor,
		QuarantineGroupFollow:      self.QuarantineGroupFollow,
		GroupFollowWindow:          millis(self.GroupFollowWindowMillis),
		UplinkStalenessGate:        millis(self.UplinkStalenessGateMillis),
		UplinkStalenessMaxHold:     millis(self.UplinkStalenessMaxHoldMillis),
		SoftVerdictDemote:          self.SoftVerdictDemote,
		RemovalBudgetCount:         int(self.RemovalBudgetCount),
		RemovalBudgetWindow:        millis(self.RemovalBudgetWindowMillis),
		StandingReserve:            self.StandingReserve,
		EffectiveTierSelection:     self.EffectiveTierSelection,
		MinBlackholeDestinations:   int(self.MinBlackholeDestinations),
		BlackholeLoadCorroboration: int(self.BlackholeLoadCorroboration),
		ProviderProbe:              self.ProviderProbe,
		ProbeTimeout:               millis(self.ProbeTimeoutMillis),
		ProbeSampleHostCount:       int(self.ProbeSampleHostCount),
		ProbeSilenceWarnStreak:     int(self.ProbeSilenceWarnStreak),
		SharedFateMinExits:         int(self.SharedFateMinExits),
		SharedFateWindow:           millis(self.SharedFateWindowMillis),
		EvaluationPoolMultiple:     int(self.EvaluationPoolMultiple),

		FormationPollTimeout:               millis(self.FormationPollTimeoutMillis),
		WindowOutcomeDeadline:              millis(self.WindowOutcomeDeadlineMillis),
		WindowOutcomeRebuildDeadline:       millis(self.WindowOutcomeRebuildDeadlineMillis),
		BusyProbe:                          self.BusyProbe,
		BusyProbeBudget:                    millis(self.BusyProbeBudgetMillis),
		SchedulerPauseTolerance:            millis(self.SchedulerPauseToleranceMillis),
		SchedulerPauseRecoveryTimeout:      millis(self.SchedulerPauseRecoveryTimeoutMillis),
		BlackholeConnectComparativeTimeout: millis(self.BlackholeConnectComparativeTimeoutMillis),
		HeartbeatInterval:                  millis(self.HeartbeatIntervalMillis),

		ScoredPlacement:            self.ScoredPlacement,
		PlacementHysteresisPct:     self.PlacementHysteresisPct,
		PlacementDemoteConsecutive: int(self.PlacementDemoteConsecutive),
		RewardInstrumentation:      self.RewardInstrumentation,
		LightClassifier:            self.LightClassifier,
		QuarantineDampening:        self.QuarantineDampening,
		QuarantineReentryRamp:      millis(self.QuarantineReentryRampMillis),
	}
}

// The window of an Exit that holds the providers offered only for the traffic
// they can carry (server FP2-PROTOCOL.md §7.4). Its rank mode follows the
// performance profile, so the window, not a rank mode, names it.
const ExitWindowTypeLimited = "limited"

// Exit is one provider channel, as shown in the developer menu.
type Exit struct {
	ClientId *Id
	// "quality", "speed", ExitWindowTypeLimited, or "" for auto
	WindowType string
	// The labels the server's network checks gave the provider (server
	// FP2-PROTOCOL.md §5.2): "dualstack" or "ipv4", and "dualproto" or "tcp".
	// An exit found without labels (an older server, a fixed destination)
	// reads its address family and dualproto.
	CapabilityIp       string
	CapabilityProtocol string
	// 1 when the provider was given as overflow, a tcp provider filling a
	// window that asked for dualproto (§6.3); 0 otherwise
	OverflowStep int32
	// Warning marks an exit new flows already avoid -- unhealthy, or past its
	// lifetime and draining
	Warning bool
	// Quarantined is the narrower state behind a warning: a blackhole verdict
	// matured against this exit and was demoted rather than executed because the
	// exit is carrying flows. Reported apart from Warning because "out of
	// selection" and "out of selection because a verdict was held" are different
	// facts to a reconstruction
	Quarantined bool
	// WarningCause names WHY the exit is warned: "draining" (past lifetime,
	// healthy, retiring), "starved" (its upstream failing dials),
	// "unhealthy" (a verdict demoted or deferred against it), or "" when
	// only quarantined or not warned at all.
	WarningCause string
	Done         bool
	P2pOnly      bool
	// FlowCount is how many live flows are pinned to this exit. A site split
	// across exits shows up as flows spread over several entries
	FlowCount int32
	// DialFailureCount is how many upstream dials this exit has reported
	// failing in the recent window, the signal that it is out of capacity
	DialFailureCount int32
	// Tier is the platform's rank for this provider (0 is best). Only the best
	// rank present is raced until it fills, so an exit with 0 flows on a higher
	// tier is a spare, not a failure
	Tier int32
	// EffectiveTier is the rank selection actually uses: Tier plus live
	// demerits for dial starvation, an active or recently survived
	// quarantine, an unhealthy stats window, and an unproven qualification.
	// Greater than Tier means the exit is currently demoted; equal means
	// clean (or effective-tier selection is off)
	EffectiveTier int32
	// Proven reports a current qualification: a probe pass or live receive
	// traffic proved this provider dials real destinations within the last
	// ~30 minutes. False is "not yet proven", never "bad" -- the probe design
	// records no negative state to report
	Proven bool
	// ProbeAgeSeconds is how long ago the provider was last proven; -1 means
	// never. Can exceed the qualification window (then Proven is false)
	ProbeAgeSeconds int64
	// ProviderDiagnosticsAvailable distinguishes an older provider that has
	// not published diagnostics from a current provider whose counters are all
	// legitimately zero.
	ProviderDiagnosticsAvailable bool
	// ProviderBuildVersion and ProviderSecurityPolicyHash identify the exact
	// egress implementation and effective security rules serving this exit.
	ProviderBuildVersion       string
	ProviderSecurityPolicyHash string
	// The built-in security rules generation the provider enforces (connect
	// SecurityPolicyRulesGeneration). Connect raises it with every reviewed
	// rules change, so a lower value than the client's own is a provider with
	// older rules. 0 is unknown: a provider from before the field, or one with
	// a custom policy. Read it only with ProviderDiagnosticsAvailable.
	ProviderSecurityPolicyGeneration int64
	// Provider block counters are source-scoped cumulative values published by
	// the provider. They complement the local packet counters: a remote policy
	// drop can now be distinguished from transport loss.
	ProviderBlockIngressPacketCount int64
	ProviderBlockIngressByteCount   int64
	ProviderBlockEgressPacketCount  int64
	ProviderBlockEgressByteCount    int64
	ProviderDiagnosticsSequence     int64

	// The exit's provider: its egress client id, the id the provider list
	// shows and Device.RemoveConnectedProvider takes.
	ProviderClientId *Id
	// What connect's scorer measured from the exit's traffic: the smoothed
	// round trip of its sends and its deviation, in milliseconds, and the
	// bytes per second it carried lately. HasRtt and HasJitter are false while
	// unmeasured; 0 goodput is an exit that carried nothing.
	RttMillis             float64
	HasRtt                bool
	JitterMillis          float64
	HasJitter             bool
	GoodputBytesPerSecond int64
	// The last speed check of the exit's provider
	// (Device.TestConnectedProviders): when it completed, in unix epoch
	// milliseconds, 0 for none; how many of its timed pings came back and how
	// many did not; and their median round trip and the mean distance from it,
	// in milliseconds, meaningful only with a ping back.
	TestedMillis      int64
	TestSampleCount   int32
	TestLostCount     int32
	TestLatencyMillis float64
	TestJitterMillis  float64
	// The download through the exit in the same check, in bytes per second;
	// 0 when it did not measure (device_local_speed_download.go). With
	// the field after it, it is at least that: the check read no further.
	TestSpeedBytesPerSecond int64
	TestSpeedAtLeast        bool
	// The exit's provider in the latest check, which reports as it goes
	// (device_local_speed_check.go): its state, a ProviderSpeedState* value, ""
	// when no check covers it, and when the check started, in Unix
	// milliseconds, 0 for none. TestedMillis is 0 while the check runs; the
	// latency fields fill once its latency is measured, the speed once it
	// downloaded.
	TestState         string
	TestStartedMillis int64
	// How far along the latency and the download of the exit's provider are
	// in the latest check, 0 to 1, never back (device_local_speed_check.go): 1
	// once each is measured. The download's moves only with the bytes it
	// received.
	TestLatencyProgress float64
	TestSpeedProgress   float64
	// The run that started the latest check (DeviceLocal.TestConnectedProvidersRun),
	// 0 for none or a check started with no run.
	TestRunId int64
	// The exit's provider's download connects: it started, and its first byte
	// has not come.
	TestSpeedConnecting bool
	// The exit's provider does not serve the synthetic speed range: its
	// download's connection was not answered, or was refused, and its test is
	// done with no speed (device_local_speed_check.go).
	TestLegacy bool
}

type ExitList struct {
	exportedList[*Exit]
}

func NewExitList() *ExitList {
	return &ExitList{
		exportedList: *newExportedList[*Exit](),
	}
}

// GetReliabilitySettings reports the reliability behavior currently in effect,
// which is the runtime override when one is set and the shipped defaults
// otherwise.
//
// nil while there is no multi client: nothing is in force, so there is no
// effective config to report. It deliberately does NOT report a zero struct,
// because this is the read half of a read-modify-WRITE: every caller reads
// the effective settings, changes one field, and writes the whole struct
// back (SetReliabilitySettings takes no partials). A zero struct handed to
// that loop is indistinguishable from "every fix off", and writing it back
// turns a single toggle into an all-off override -- silently, for the rest
// of the session, since the override outlives the disconnected moment that
// produced it. nil makes the disconnected case unusable by construction
// instead of quietly wrong.
//
// Callers treat nil as "the controls have nothing to act on": the android
// developer menu holds `ReliabilitySettings?` and gates its whole section on
// it, and the ios developer screen does the same over the rpc bridge.
func (self *DeviceLocal) GetReliabilitySettings() *ReliabilitySettings {
	if multi, ok := self.multiClient(); ok {
		return reliabilitySettingsFromConnect(multi.ReliabilitySettings())
	}
	return nil
}

// SetReliabilitySettings overrides the reliability behavior at runtime. Takes
// effect on the next packet -- no reconnect -- so a fix can be switched off
// and back on while a freeze is happening.
//
// The override is ALSO stored on the device and re-applied to every multi
// client it builds, because the multi client is rebuilt on every connect and
// the override otherwise lives only on the current one. Without that copy an
// override set while disconnected never takes effect at all, and one set
// while connected dies at the next reconnect -- silently, which is the whole
// failure class these controls exist to make observable. Safe while
// disconnected: it is stored now and applied when a window is built.
//
// nil is ignored; use ResetReliabilitySettings to clear the override.
func (self *DeviceLocal) SetReliabilitySettings(reliabilitySettings *ReliabilitySettings) {
	if reliabilitySettings == nil {
		return
	}
	// convert once, under no lock, and store an owned copy so a caller
	// mutating its struct afterwards cannot reach the device's state
	connectReliabilitySettings := reliabilitySettings.toConnect()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.reliabilitySettings = connectReliabilitySettings
	}()
	if multi, ok := self.multiClient(); ok {
		multi.SetReliabilitySettings(connectReliabilitySettings)
	}
}

// ResetReliabilitySettings clears any override, restoring the shipped
// behavior. This is the "put it back" the menu needs so an experiment can
// always be undone. Clears the device-held copy too, so the override is not
// re-applied to the next multi client.
//
// The routing tier is a setting, not part of the experiment, and one set since
// the window was built lives only in the override (SetRoutingTier). It is put
// back alone.
func (self *DeviceLocal) ResetReliabilitySettings() {
	var routingTier int
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.reliabilitySettings = nil
		routingTier = self.routingTier
	}()
	if multi, ok := self.multiClient(); ok {
		multi.SetReliabilitySettings(nil)
	}
	if effective := self.GetReliabilitySettings(); effective != nil {
		withTier := *effective
		applyRoutingTierToReliabilitySettings(&withTier, routingTier)
		if withTier != *effective {
			self.SetReliabilitySettings(&withTier)
		}
	}
}

// The limited window's size as a fraction of the largest normal window's
// target (server FP2-PROTOCOL.md §7.4): the current window's, or while
// disconnected what the next window takes, the runtime override when one is
// set and the device's default otherwise (defaultLimitedWindowSizeFraction).
// The limited window holds max(1, floor(fraction × target)) clients, and none
// at or below 0.
func (self *DeviceLocal) GetLimitedWindowSizeFraction() float64 {
	if multi, ok := self.multiClient(); ok {
		return multi.LimitedWindowSizeFraction()
	}
	var override *float64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		override = self.limitedWindowSizeFraction
	}()
	if override != nil {
		return *override
	}
	return self.defaultLimitedWindowSizeFraction()
}

// The fraction this device builds a window with when no override is set:
// connect's default, 1, the same size (D8), except at or below the 32-MiB
// low-memory target, which keeps its own (see
// DeviceLocalSettings.lowMemoryLimitedWindowSizeFraction), and 0 on a device
// whose host disabled the limited window
// (DeviceLocalSettings.DisableLimitedWindow), which builds every window with
// none. The settings are immutable once the device is built.
func (self *DeviceLocal) defaultLimitedWindowSizeFraction() float64 {
	if self.limitedWindowDisabled() {
		return 0
	}
	settings := connect.DefaultMultiClientSettings()
	applyMobileLimitedWindowSettingsForPlatform(
		settings,
		0,
		self.settings.lowMemoryLimitedWindowSizeFraction,
		self.settings.MemoryTargetByteCount,
		self.settings.LowMemoryProfile,
	)
	return settings.LimitedWindowSizeFraction
}

// Overrides the limited window's fraction at runtime, for testing, as the
// reliability controls do: the current window resizes without a reconnect,
// and the override is stored on the device and built into every window after
// it. At or below 0 the limited window holds none. The low-memory bound
// (DeviceLocalSettings) still applies. Safe while disconnected: it is stored
// now and applied when a window is built. A no-op on a device whose host
// disabled the limited window (DeviceLocalSettings.DisableLimitedWindow): the
// override must not give a hosted device the window back.
func (self *DeviceLocal) SetLimitedWindowSizeFraction(fraction float64) {
	if self.limitedWindowDisabled() {
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.limitedWindowSizeFraction = &fraction
	}()
	if multi, ok := self.multiClient(); ok {
		multi.SetLimitedWindowSizeFraction(fraction)
	}
}

// Clears the limited window's override: the current window returns to the
// device's default fraction (defaultLimitedWindowSizeFraction), and so does
// every window after it. A no-op on a device whose host disabled the limited
// window, which connect's default would otherwise turn back on.
func (self *DeviceLocal) ResetLimitedWindowSizeFraction() {
	if self.limitedWindowDisabled() {
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.limitedWindowSizeFraction = nil
	}()
	if multi, ok := self.multiClient(); ok {
		multi.SetLimitedWindowSizeFraction(self.defaultLimitedWindowSizeFraction())
	}
}

// Whether the host disabled the limited window
// (DeviceLocalSettings.DisableLimitedWindow).
func (self *DeviceLocal) limitedWindowDisabled() bool {
	return self.settings != nil && self.settings.DisableLimitedWindow
}

// The developer readout of one connect exit. The fields are copied one by one,
// so every connect ExitInfo field must be carried here or named as left out in
// TestExitFromConnectCarriesEveryExitInfoField.
func exitFromConnect(exit *connect.ExitInfo) *Exit {
	if exit == nil {
		return nil
	}
	// -1 crosses the boundary as the "never proven" sentinel; any
	// non-negative age is truncated to whole seconds.
	probeAgeSeconds := int64(-1)
	if 0 <= exit.ProbeAge {
		probeAgeSeconds = int64(exit.ProbeAge / time.Second)
	}
	// the provider sends any uint64 and gomobile binds no unsigned type, so a
	// value past int64 saturates: still the newest, never negative
	providerSecurityPolicyGeneration := int64(min(exit.ProviderSecurityPolicyGeneration, math.MaxInt64))
	// the limited window has no rank mode of its own
	windowType := exit.WindowType.RankMode()
	if exit.WindowType == connect.WindowTypeLimited {
		windowType = ExitWindowTypeLimited
	}
	return &Exit{
		ClientId:                         newId(exit.ClientId),
		WindowType:                       windowType,
		CapabilityIp:                     string(exit.CapabilityIp),
		CapabilityProtocol:               string(exit.CapabilityProtocol),
		OverflowStep:                     int32(exit.OverflowStep),
		Warning:                          exit.Warning,
		Quarantined:                      exit.Quarantined,
		WarningCause:                     exit.WarningCause,
		Done:                             exit.Done,
		P2pOnly:                          exit.P2pOnly,
		FlowCount:                        int32(exit.FlowCount),
		DialFailureCount:                 int32(exit.DialFailureCount),
		Tier:                             int32(exit.Tier),
		EffectiveTier:                    int32(exit.EffectiveTier),
		Proven:                           exit.Proven,
		ProbeAgeSeconds:                  probeAgeSeconds,
		ProviderDiagnosticsAvailable:     exit.ProviderDiagnosticsAvailable,
		ProviderBuildVersion:             exit.ProviderBuildVersion,
		ProviderSecurityPolicyHash:       exit.ProviderSecurityPolicyHash,
		ProviderSecurityPolicyGeneration: providerSecurityPolicyGeneration,
		ProviderBlockIngressPacketCount:  exit.ProviderBlockIngressPackets,
		ProviderBlockIngressByteCount:    exit.ProviderBlockIngressBytes,
		ProviderBlockEgressPacketCount:   exit.ProviderBlockEgressPackets,
		ProviderBlockEgressByteCount:     exit.ProviderBlockEgressBytes,
		ProviderDiagnosticsSequence:      exit.ProviderDiagnosticsSequence,
		ProviderClientId:                 providerClientIdFromConnect(exit.ProviderClientId),
		RttMillis:                        exit.RttMillis,
		HasRtt:                           exit.RttOk,
		JitterMillis:                     exit.JitterMillis,
		HasJitter:                        exit.JitterOk,
		GoodputBytesPerSecond:            int64(exit.GoodputBytesPerSecond),
	}
}

// nil for the zero id: a bare exit with no destination.
func providerClientIdFromConnect(clientId connect.Id) *Id {
	if clientId == (connect.Id{}) {
		return nil
	}
	return newId(clientId)
}

// Lists the current provider channels with the flow count pinned to each.
// Empty while disconnected.
func (self *DeviceLocal) GetExits() *ExitList {
	exits := NewExitList()
	if multi, ok := self.multiClient(); ok {
		for _, exit := range multi.Exits() {
			exits.Add(exitFromConnect(exit))
		}
	}
	if self.speedCheck != nil {
		// the last speed check of each exit's provider
		// (device_local_speed_check.go)
		self.speedCheck.annotate(exits)
	}
	return exits
}

// DestinationExit is one (destination ip, exit) pairing in the live flow
// table: FlowCount flows to DestinationIp currently ride the exit ClientId.
// This is the join the Local statistics screen renders -- the block-action
// rows name the sites (hosts + cluster ips), and this says which egress each
// ip is riding right now.
type DestinationExit struct {
	// DestinationIp is the flow destination, as a string ip literal
	DestinationIp string
	ClientId      *Id
	FlowCount     int32
}

type DestinationExitList struct {
	exportedList[*DestinationExit]
}

func NewDestinationExitList() *DestinationExitList {
	return &DestinationExitList{
		exportedList: *newExportedList[*DestinationExit](),
	}
}

// GetDestinationExits reports which exit currently carries each destination
// ip, aggregated over live flows. Pull-model: the answer reflects the CURRENT
// exit after any re-race or rebind, which is what lets the statistics screen
// stay live. Empty while disconnected.
func (self *DeviceLocal) GetDestinationExits() *DestinationExitList {
	destinationExits := NewDestinationExitList()
	if multi, ok := self.multiClient(); ok {
		for _, destinationExit := range multi.DestinationExits() {
			destinationExits.Add(&DestinationExit{
				DestinationIp: destinationExit.DestinationIp.String(),
				ClientId:      newId(destinationExit.ClientId),
				FlowCount:     int32(destinationExit.FlowCount),
			})
		}
	}
	return destinationExits
}

// FlowOwnerLookup is the platform's resolver for "which PINNED app owns this
// flow" -- "" for none, which covers both "no app pin rules" and "the owner
// is not pinned". On android the implementation is one
// ConnectivityManager.getConnectionOwnerUid binder call checked against the
// pinned apps' uids (api 29+). Called once per NEW flow (the go side caches
// per flow key), never per packet. gomobile-safe: basic types only.
type FlowOwnerLookup interface {
	PinnedFlowAppId(version int32, protocol int32, sourceIp string, sourcePort int32, destinationIp string, destinationPort int32) string
}

// SetFlowOwnerLookup installs (or, with nil, removes) the platform flow-owner
// resolver that powers per-app pinning. Safe at runtime and safe while
// disconnected: the lookup is stored on the device and re-applied to every
// multi client the device builds, so pinning survives reconnects.
//
// The device keeps connect's contract whatever the platform answers: the
// lookup reaches connect only while an app is pinned, and an answer counts
// only when it names a pinned app (pinnedOnlyFlowOwnerLookup). A platform
// that answers with the owner of every flow, as windows did, pins nothing it
// was not asked to.
func (self *DeviceLocal) SetFlowOwnerLookup(lookup FlowOwnerLookup) {
	var installed FlowOwnerLookup
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.flowOwnerLookup = lookup
		installed = pinnedOnlyFlowOwnerLookup(lookup, self.flowOwnerPinnedAppIds)
	}()
	if multi, ok := self.multiClient(); ok {
		applyFlowOwnerLookup(multi, self.tunnelNat, installed)
	}
}

// The lookup connect gets: nil without a platform lookup or a pinned app, so
// a device that pins nothing pays nothing, else the platform's lookup with
// its answers kept only for the pinned apps.
func pinnedOnlyFlowOwnerLookup(lookup FlowOwnerLookup, pinnedAppIds []string) FlowOwnerLookup {
	if lookup == nil || len(pinnedAppIds) == 0 {
		return nil
	}
	return &pinnedFlowOwnerLookup{
		lookup:       lookup,
		pinnedAppIds: slices.Clone(pinnedAppIds),
	}
}

// A platform lookup filtered to the pinned apps. The pinned ids are fixed: a
// change of them installs a new lookup, which also clears connect's cache of
// answers.
type pinnedFlowOwnerLookup struct {
	lookup       FlowOwnerLookup
	pinnedAppIds []string
}

// The pinned app the platform names, in the rule's own spelling so the app's
// affinity group keeps one key; "" for none. An exe path matches ignoring case
// and slash direction (SplitAppIdMatches).
func (self *pinnedFlowOwnerLookup) PinnedFlowAppId(version int32, protocol int32, sourceIp string, sourcePort int32, destinationIp string, destinationPort int32) string {
	appId := self.lookup.PinnedFlowAppId(version, protocol, sourceIp, sourcePort, destinationIp, destinationPort)
	if appId == "" {
		return ""
	}
	key := splitWindowsPathKey(appId)
	for _, pinnedAppId := range self.pinnedAppIds {
		if pinnedAppId == appId || splitWindowsPathKey(pinnedAppId) == key {
			return pinnedAppId
		}
	}
	return ""
}

// applyFlowOwnerLookup adapts the gomobile interface to the connect func. The
// multi client keys flows on the tunnel nat's entries, and the platform knows
// the tun's own address, so the path is restored first.
func applyFlowOwnerLookup(multi *connect.RemoteUserNatMultiClient, tunnelNat *connect.TunnelNat, lookup FlowOwnerLookup) {
	if lookup == nil {
		multi.SetFlowOwnerLookup(nil)
		return
	}
	multi.SetFlowOwnerLookup(func(ipPath *connect.IpPath) string {
		ipPath = tunnelNat.ReturnPath(ipPath)
		return lookup.PinnedFlowAppId(
			int32(ipPath.Version),
			int32(ipPath.Protocol),
			ipPath.SourceIp.String(),
			int32(ipPath.SourcePort),
			ipPath.DestinationIp.String(),
			int32(ipPath.DestinationPort),
		)
	})
}

// MigrateExit hands one exit's movable (established quic) flows to live
// replacements NOW, while the exit is still alive -- the drain-time
// coordinated hand-off, run on demand. Nothing is killed: tcp and anything
// unplaceable keeps working where it is. Returns the number of flows moved,
// -1 when no such exit is in the window.
func (self *DeviceLocal) MigrateExit(clientId *Id) int32 {
	if multi, ok := self.multiClient(); ok {
		return int32(multi.MigrateExit(clientId.toConnectId()))
	}
	return -1
}

// DropExit kills a single exit, as if that provider had died, leaving the
// others working. This is the failure the teardown fixes address -- unlike
// Shuffle, which replaces every exit at once and looks nothing like a real
// outage. Returns false if the exit is no longer in the window.
func (self *DeviceLocal) DropExit(clientId *Id) bool {
	if multi, ok := self.multiClient(); ok {
		return multi.DropExit(clientId.toConnectId())
	}
	return false
}

// StallExit makes an exit swallow packets without acknowledging them and
// without erroring, so it is neither healthy nor detectably dead. That is the
// state the tcp collapse bound exists for, and it is otherwise reachable only
// by waiting for a provider to misbehave at the right moment.
func (self *DeviceLocal) StallExit(clientId *Id, stalled bool) bool {
	if multi, ok := self.multiClient(); ok {
		return multi.StallExit(clientId.toConnectId(), stalled)
	}
	return false
}

// ShuffleExits replaces every exit at once. Useful for forcing a full
// re-selection; see DropExit for the single-exit case.
func (self *DeviceLocal) ShuffleExits() {
	if multi, ok := self.multiClient(); ok {
		multi.Shuffle()
	}
}

// ProbeAllExits fires a qualification probe pass at every exit in the windows
// right now instead of waiting for the background sweep's own schedule, and
// returns how many passes were scheduled. Non-blocking by contract: the passes
// run on their own goroutines behind the same bounded semaphore the prober loop
// uses, so this can be called from the ui thread: it never waits on stateLock,
// which is held across a destination change. Returns 0 while disconnected,
// while the window is being built, or while provider probing is off (the
// connect side logs the refusal).
func (self *DeviceLocal) ProbeAllExits() int32 {
	if multi := self.activityMultiClient.Load(); multi != nil {
		return int32(multi.ProbeAllExits())
	}
	return 0
}

// SimulateNetworkChange fires the platform network-change path on demand -- the
// uplink staleness epoch reset and the process-wide transport kick a real
// wifi-to-cellular migration triggers -- so the storm drill the uplink gate
// exists for becomes one tap instead of physically moving between networks. It
// routes through the same production path as NotifyNetworkChange so the drill
// cannot drift from it. No-op while disconnected, and on a hosted device, where
// this tool is not available.
func (self *DeviceLocal) SimulateNetworkChange() {
	if self.hostedIncompatibleGuarded("SimulateNetworkChange") {
		return
	}
	if multi, ok := self.multiClient(); ok {
		multi.SimulateNetworkChange()
		// SimulateNetworkChange owns the liveness rebase and process kick;
		// complete the same canonical seam by invalidating pooled DoH state.
		self.networkChangedUpgradeMux()
	}
}

// NotifyNetworkChange is the backwards-compatible mobile binding for
// NetworkChanged. Keep one canonical seam so every caller gets the liveness
// rebase, platform transport kick, and UpgradeMux/DoH recovery together.
func (self *DeviceLocal) NotifyNetworkChange() {
	self.NetworkChanged()
}

// ReliabilityMetrics is what the toggles above are judged against.
//
// The controls are only worth having if a change can be shown to help, and
// "the freeze felt shorter" is not a measurement. These counters give each
// candidate a number: how many connections a provider failure destroys, and
// how long the sites behind them stay dark.
//
// Counts are int64 rather than uint64 because gomobile does not bind unsigned
// types, and durations are milliseconds for the same reason time.Duration is
// not bound.
type ReliabilityMetrics struct {
	// FlowsOpened is how many flows have been started since the last reset.
	// It is the denominator that makes the loss counts comparable between two
	// runs of different lengths.
	FlowsOpened int64

	// ExitLossEvents is how many exits have died; FlowsLostToExit is how many
	// connections died with them.
	ExitLossEvents  int64
	FlowsLostToExit int64
	// MaxFlowsLostInOneEvent is the worst single failure observed, which is
	// what the user actually experiences -- an average of 4 is no comfort if
	// one event took out 55.
	MaxFlowsLostInOneEvent int64
	// MeanFlowsLostPerExitLoss is the blast radius: connections lost per
	// provider failure. Lower is the goal, and it is the headline number for
	// comparing a candidate against the shipped behavior.
	MeanFlowsLostPerExitLoss float64

	// RecoveryCount is how many destinations came back after losing their
	// exit; RecoveryMissed is how many never did inside the tracking window.
	// A fix that abandons flows rather than recovering them shows up as a
	// rising RecoveryMissed, so the two have to be read together.
	RecoveryCount  int64
	RecoveryMissed int64
	// RecoveryMeanMillis and RecoveryMaxMillis span from an exit dying to the
	// first packet back from that destination over a replacement exit. This
	// is the interval the user sits through.
	RecoveryMeanMillis int64
	RecoveryMaxMillis  int64
	// RecoveryPending is how many destinations are still dark right now.
	RecoveryPending int32

	// DialFailuresIntercepted counts provider could-not-connect signals seen.
	// FlowsReraced counts flows quietly moved to another exit instead of being
	// left to hang, after a signal or after the silence of an exit that sends
	// none, once per flow and exit that failed it. Signals that move nothing
	// were for flows already established or otherwise not eligible to move,
	// or repeat an exit's failure of a flow.
	DialFailuresIntercepted int64
	FlowsReraced            int64

	// FlowsRebound counts established quic flows proactively re-pinned to a
	// replacement exit inside a removal instead of torn down (the proactive
	// rebind). RebindsAccepted are rebinds whose destination answered on the
	// same local source port -- the server accepted the quic path migration;
	// RebindsRedialed answered on a new port -- the app re-dialed around the
	// moved connection. Their sum can lag FlowsRebound when a destination
	// never answers inside the tracking window. The accepted/redialed split
	// is the field answer to how well servers actually accept path changes.
	FlowsRebound    int64
	RebindsAccepted int64
	RebindsRedialed int64

	// VerdictsHeldUplinkStale and VerdictsHeldTransportDown count blackhole
	// verdicts suppressed because the evidence was inadmissible -- the local
	// uplink was stale (tunnel-wide silence convicts the phone, not the
	// provider), or the channel's own transport was known down.
	// RemovalsDeferred counts provider removals postponed while such a hold
	// was in effect. Against the 7-exits-in-79s network-migration incident,
	// these are the executions that did not happen.
	VerdictsHeldUplinkStale   int64
	VerdictsHeldTransportDown int64
	// VerdictsHeldSharedFate counts destructive verdicts held because enough
	// distinct exits went silent inside one shared-fate window that the
	// shared path is the likely cause
	VerdictsHeldSharedFate int64
	RemovalsDeferred       int64

	// ProbesSent and ProbesAnswered are the provider-qualification probes
	// asked and answered this session; ProvidersQualified counts providers
	// that crossed into the qualified state (transitions, not re-proofs).
	// There is deliberately no failure counter -- a probe failure is not an
	// event about the provider.
	ProbesSent         int64
	ProbesAnswered     int64
	ProvidersQualified int64

	// BusyProbesSent and BusyProbesAcquitted are the busy-flow liveness probes
	// fired at stalled exits and the ones answered inside the budget -- each
	// acquittal is a removal the probe prevented, an exit that was congested
	// rather than dead. SchedulerPausesDetected counts host suspends (doze,
	// freezer, thermal) the pause detector caught, each one a batch of verdicts
	// held rather than executed on a just-resumed phone.
	BusyProbesSent          int64
	BusyProbesAcquitted     int64
	SchedulerPausesDetected int64

	// GroupsFollowed counts new flows a quarantined exit kept under
	// group-follow (its site stayed on its egress ip through the bench);
	// GroupsScattered counts the ones quarantine still turned away -- each a
	// site whose egress ip split on suspicion. A rising scattered count with
	// follow enabled means the benched exits were receive-silent.
	GroupsFollowed  int64
	GroupsScattered int64

	// QuarantineTcpResets is the number of confirmed-poisoned TCP flows reset
	// toward the app. QuarantineAffinityInvalidations counts DNS/site/app
	// affinity records erased at the same transition. StickyFlowsRetired counts
	// oldest-idle TCP flows retired to enforce the per-exit sticky bound.
	QuarantineTcpResets             int64
	QuarantineAffinityInvalidations int64
	StickyFlowsRetired              int64
	// AffinityPerformanceSamples counts completed per-site/provider ACK-rate
	// observations. AffinityPerformanceDonorBypasses counts fresh connections
	// released from a low-rate live/history donor, and
	// AffinityPerformanceCandidatesFiltered counts lower-weight exits removed
	// from their fresh provider races.
	AffinityPerformanceSamples            int64
	AffinityPerformanceDonorBypasses      int64
	AffinityPerformanceCandidatesFiltered int64

	// The exits blackhole verdicts removed (connect VerdictRemovalCounts), by
	// verdict, by the distinct destinations of the verdict's evidence (1: one
	// or none, 2: two, 3: three or more) and by whether the provider signaled
	// a dial failure on the exit while the evidence built up (Signaled) or
	// said nothing (Silent). No-receive-syn counts the destinations of the
	// unanswered connect attempt, no-receive-ack those of the stats window's
	// unanswered offers, no-send-ack those of its sends.
	NoSendAckRemovals1Silent      int64
	NoSendAckRemovals1Signaled    int64
	NoSendAckRemovals2Silent      int64
	NoSendAckRemovals2Signaled    int64
	NoSendAckRemovals3Silent      int64
	NoSendAckRemovals3Signaled    int64
	NoReceiveAckRemovals1Silent   int64
	NoReceiveAckRemovals1Signaled int64
	NoReceiveAckRemovals2Silent   int64
	NoReceiveAckRemovals2Signaled int64
	NoReceiveAckRemovals3Silent   int64
	NoReceiveAckRemovals3Signaled int64
	NoReceiveSynRemovals1Silent   int64
	NoReceiveSynRemovals1Signaled int64
	NoReceiveSynRemovals2Silent   int64
	NoReceiveSynRemovals2Signaled int64
	NoReceiveSynRemovals3Silent   int64
	NoReceiveSynRemovals3Signaled int64

	// The exits the window's resize pass removed as unhealthy, with no
	// verdict, broken down the same way: by the distinct destinations the exit
	// was silent to and by whether its provider signaled. Zero from a device
	// process built before they were counted.
	UnhealthyRemovals1Silent   int64
	UnhealthyRemovals1Signaled int64
	UnhealthyRemovals2Silent   int64
	UnhealthyRemovals2Signaled int64
	UnhealthyRemovals3Silent   int64
	UnhealthyRemovals3Signaled int64
}

// connect.VerdictRemovalUnhealthy, by its place after the verdicts: a connect
// from before the reason was counted has no such name, and Count answers zero
// for a reason it does not have, so the sdk builds and reads right beside
// either.
const verdictRemovalUnhealthy = connect.VerdictRemovalNoReceiveSyn + 1

// GetReliabilityMetrics reports what provider failures have cost since the
// last reset. Safe to call while disconnected, which reads back as zeros.
func reliabilityMetricsFromConnect(s *connect.ReliabilityMetricsSnapshot) *ReliabilityMetrics {
	if s == nil {
		return &ReliabilityMetrics{}
	}
	return &ReliabilityMetrics{
		FlowsOpened:                           int64(s.FlowsOpened),
		ExitLossEvents:                        int64(s.ExitLossEvents),
		FlowsLostToExit:                       int64(s.FlowsLostToExit),
		MaxFlowsLostInOneEvent:                int64(s.MaxFlowsLostInOneEvent),
		MeanFlowsLostPerExitLoss:              s.MeanFlowsLostPerExitLoss,
		RecoveryCount:                         int64(s.RecoveryCount),
		RecoveryMissed:                        int64(s.RecoveryMissed),
		RecoveryMeanMillis:                    s.RecoveryMeanNanos / int64(time.Millisecond),
		RecoveryMaxMillis:                     s.RecoveryMaxNanos / int64(time.Millisecond),
		RecoveryPending:                       int32(s.RecoveryPending),
		DialFailuresIntercepted:               int64(s.DialFailuresIntercepted),
		FlowsReraced:                          int64(s.FlowsReraced),
		FlowsRebound:                          int64(s.FlowsRebound),
		RebindsAccepted:                       int64(s.RebindsAccepted),
		RebindsRedialed:                       int64(s.RebindsRedialed),
		VerdictsHeldUplinkStale:               int64(s.VerdictsHeldUplinkStale),
		VerdictsHeldTransportDown:             int64(s.VerdictsHeldTransportDown),
		VerdictsHeldSharedFate:                int64(s.VerdictsHeldSharedFate),
		RemovalsDeferred:                      int64(s.RemovalsDeferred),
		ProbesSent:                            int64(s.ProbesSent),
		ProbesAnswered:                        int64(s.ProbesAnswered),
		ProvidersQualified:                    int64(s.ProvidersQualified),
		BusyProbesSent:                        int64(s.BusyProbesSent),
		BusyProbesAcquitted:                   int64(s.BusyProbesAcquitted),
		SchedulerPausesDetected:               int64(s.SchedulerPausesDetected),
		GroupsFollowed:                        int64(s.GroupsFollowed),
		GroupsScattered:                       int64(s.GroupsScattered),
		QuarantineTcpResets:                   int64(s.QuarantineTcpResets),
		QuarantineAffinityInvalidations:       int64(s.QuarantineAffinityInvalidations),
		StickyFlowsRetired:                    int64(s.StickyFlowsRetired),
		AffinityPerformanceSamples:            int64(s.AffinityPerformanceSamples),
		AffinityPerformanceDonorBypasses:      int64(s.AffinityPerformanceDonorBypasses),
		AffinityPerformanceCandidatesFiltered: int64(s.AffinityPerformanceCandidatesFiltered),
		NoSendAckRemovals1Silent:              int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoSendAck, 1, false)),
		NoSendAckRemovals1Signaled:            int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoSendAck, 1, true)),
		NoSendAckRemovals2Silent:              int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoSendAck, 2, false)),
		NoSendAckRemovals2Signaled:            int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoSendAck, 2, true)),
		NoSendAckRemovals3Silent:              int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoSendAck, 3, false)),
		NoSendAckRemovals3Signaled:            int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoSendAck, 3, true)),
		NoReceiveAckRemovals1Silent:           int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveAck, 1, false)),
		NoReceiveAckRemovals1Signaled:         int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveAck, 1, true)),
		NoReceiveAckRemovals2Silent:           int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveAck, 2, false)),
		NoReceiveAckRemovals2Signaled:         int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveAck, 2, true)),
		NoReceiveAckRemovals3Silent:           int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveAck, 3, false)),
		NoReceiveAckRemovals3Signaled:         int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveAck, 3, true)),
		NoReceiveSynRemovals1Silent:           int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveSyn, 1, false)),
		NoReceiveSynRemovals1Signaled:         int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveSyn, 1, true)),
		NoReceiveSynRemovals2Silent:           int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveSyn, 2, false)),
		NoReceiveSynRemovals2Signaled:         int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveSyn, 2, true)),
		NoReceiveSynRemovals3Silent:           int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveSyn, 3, false)),
		NoReceiveSynRemovals3Signaled:         int64(s.VerdictRemovals.Count(connect.VerdictRemovalNoReceiveSyn, 3, true)),
		UnhealthyRemovals1Silent:              int64(s.VerdictRemovals.Count(verdictRemovalUnhealthy, 1, false)),
		UnhealthyRemovals1Signaled:            int64(s.VerdictRemovals.Count(verdictRemovalUnhealthy, 1, true)),
		UnhealthyRemovals2Silent:              int64(s.VerdictRemovals.Count(verdictRemovalUnhealthy, 2, false)),
		UnhealthyRemovals2Signaled:            int64(s.VerdictRemovals.Count(verdictRemovalUnhealthy, 2, true)),
		UnhealthyRemovals3Silent:              int64(s.VerdictRemovals.Count(verdictRemovalUnhealthy, 3, false)),
		UnhealthyRemovals3Signaled:            int64(s.VerdictRemovals.Count(verdictRemovalUnhealthy, 3, true)),
	}
}

func (self *DeviceLocal) GetReliabilityMetrics() *ReliabilityMetrics {
	multi, ok := self.multiClient()
	if !ok {
		return &ReliabilityMetrics{}
	}
	return reliabilityMetricsFromConnect(multi.ReliabilityMetrics())
}

// ResetReliabilityMetrics zeroes the counters. An A/B run is: reset, set the
// config, drive the same workload, read the metrics back.
func (self *DeviceLocal) ResetReliabilityMetrics() {
	if multi, ok := self.multiClient(); ok {
		multi.ResetReliabilityMetrics()
	}
}
