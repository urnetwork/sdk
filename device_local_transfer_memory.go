//go:build !sidecar_page

package sdk

import (
	"math"

	"github.com/urnetwork/connect"
)

// The measured 32/64 MiB profiles, the iOS packet tunnel's 32 MiB among them
// (32/32, owner 2026-12-17), back the same encoded credit with retained decode
// ownership. Backing begins at 28 MiB, the tunnel's target from 2026-12-15
// (28/32): every backed quantity is proportional to the target, so 28 MiB
// keeps the 32 MiB geometry at 7/8 scale. The smaller Android default
// (24 MiB) and targetless profiles keep their existing calibration. These
// remain overlapping ceilings under the same root.
func deviceLocalReceiveBackingEnabled(target ByteCount, mobile bool) bool {
	return mobileMemoryPolicyEnabledForPlatform(target, mobile) && 28*1024*1024 <= target
}

func deviceLocalPhysicalReceiveBytes(logical ByteCount, target ByteCount, mobile bool) ByteCount {
	if !deviceLocalReceiveBackingEnabled(target, mobile) || logical <= 0 {
		return logical
	}
	if logical > math.MaxInt64/7*2 {
		return math.MaxInt64
	}
	// Ceil(7*logical/2), so the wire's floor(2*physical/7) preserves odd
	// logical capacities as well. No physical ownership is reserved here.
	return logical/2*7 + (logical%2*7+1)/2
}

func deviceLocalBackedH1ReceiveCount(target ByteCount) int {
	// 224 at 28 MiB, 256 at32 MiB and512 at64 MiB. Keep a fixed512-slot ceiling for larger
	// targets rather than allowing a host-supplied target to size a huge channel.
	return int(min(target, ByteCount(64*1024*1024)) / (128 * 1024))
}

// Window construction only copies immutable policy. It never retunes the
// shared RX/Head/Pack budgets that older generations may still be using.
func copyDeviceLocalReceiveSizingToWindow(receive *connect.ReceiveBufferSettings, settings *DeviceLocalSettings) {
	if receive == nil || settings == nil || settings.ReceiveBufferSettings == nil ||
		!deviceLocalReceiveBackingEnabled(settings.MemoryTargetByteCount, settings.LowMemoryProfile) {
		return
	}
	source := settings.ReceiveBufferSettings
	receive.H1SequenceBufferSize = source.H1SequenceBufferSize
	receive.AdvertisedReceiveWindowBudgetScaleNumerator = source.AdvertisedReceiveWindowBudgetScaleNumerator
	receive.AdvertisedReceiveWindowBudgetScaleDenominator = source.AdvertisedReceiveWindowBudgetScaleDenominator
}

// One lifetime owner spans every client/provider generation and both egress
// NATs. Child capacities are overlapping permission ceilings, not standing
// reservations: idle provider capacity can be borrowed without forgetting
// owners still draining after a role change.
type deviceLocalTransferMemory struct {
	root                 *connect.TransferMemoryBudget
	client               *connect.TransferMemoryBudget
	provider             *connect.TransferMemoryBudget
	nat                  *connect.TransferMemoryBudget
	peerKeyPins          *connect.TransferMemoryBudget
	headRecovery         *connect.TransferMemoryBudget
	providerHeadRecovery *connect.TransferMemoryBudget
	// The ledger of the device's carrier dials in flight, beside the root
	// and taken out of it (DeviceLocalSettings.DialMemoryByteCount); nil
	// without one. Its own root: a dial is recovery, and must not wait on
	// transfer owners that only a connected carrier can drain.
	dial *connect.TransferMemoryBudget
	// The ledger of the window multi client's flows, beside the root and
	// taken out of it (DeviceLocalSettings.flowMemoryTargetFraction); nil
	// without one. Its own root, so the transfer data and the flows never
	// take each other's room.
	flows *connect.TransferMemoryBudget
	// The tunnel nat's flows, a ceiling over the root
	// (DeviceLocalSettings.tunnelNatMemoryTargetFraction); nil without a
	// share.
	tunnelNat *connect.TransferMemoryBudget
	// The connections of the device's exit nat, beside nat, which then holds
	// the data they move (DeviceLocalSettings.exitFlowMemoryTargetFraction);
	// nil when nat holds both.
	natFlows *connect.TransferMemoryBudget
	// The device's measured memory backstop (memory_backstop.go), which its
	// flow opener, its carriers' dials and its strategy's API requests ask
	// before they admit new work; nil for none.
	backstop *connect.MemoryBackstop

	clientShare   ByteCount
	providerShare ByteCount
}

func newDeviceLocalTransferMemoryForPlatform(settings *DeviceLocalSettings, mobile bool) *deviceLocalTransferMemory {
	if !mobileMemoryPolicyEnabledForPlatform(settings.MemoryTargetByteCount, mobile) {
		return nil
	}
	_, clientShare, _, providerShare := deviceMemoryShares(settings)
	// the connect ledger and the flows' slice come out of the root; the
	// root's children keep their ceilings, which overlap under the root
	dialShare := deviceConnectLedgerByteCountForPlatform(settings, mobile)
	flowShare := deviceFlowLedgerByteCountForPlatform(settings, mobile)
	root := connect.NewTransferMemoryBudget(deviceTransferRootByteCountForPlatform(settings, mobile))
	memory := &deviceLocalTransferMemory{
		root:          root,
		client:        connect.NewTransferMemoryBudgetWithParent(clientShare+providerShare, root),
		provider:      connect.NewTransferMemoryBudgetWithParent(deviceLocalProviderIdleTransferByteCount, root),
		nat:           connect.NewTransferMemoryBudgetWithParent(providerShare/2, root),
		clientShare:   clientShare,
		providerShare: providerShare,
	}
	memory.peerKeyPins = connect.NewTransferMemoryBudgetWithParent(peerPinStoreMemoryByteCount, memory.client)
	// Construction exposes a stable empty child before clients receive their
	// effective RX ceiling. Configuration grants permission without reserving.
	memory.headRecovery = connect.NewTransferMemoryBudgetWithParent(0, memory.client)
	memory.providerHeadRecovery = connect.NewTransferMemoryBudgetWithParent(0, memory.provider)
	if 0 < dialShare {
		memory.dial = connect.NewTransferMemoryBudget(dialShare)
	}
	if 0 < flowShare {
		// its own root, as the connect ledger: held transfer data never
		// refuses a new flow, and the flows never take the transfer data's
		// room
		memory.flows = connect.NewTransferMemoryBudget(flowShare)
	}
	if natShare := deviceMemoryTargetShareByteCount(settings.MemoryTargetByteCount, settings.tunnelNatMemoryTargetFraction); 0 < natShare {
		memory.tunnelNat = connect.NewTransferMemoryBudgetWithParent(natShare, root)
	}
	if exitShare := deviceMemoryTargetShareByteCount(settings.MemoryTargetByteCount, settings.exitFlowMemoryTargetFraction); 0 < exitShare && 0 < providerShare {
		// others' connections hold theirs for as long as they are open, so the
		// device's own traffic keeps as much of what the other parts leave
		others := max(deviceLocalProviderIdleTransferByteCount, providerShare/2) + memory.nat.TotalByteCount()
		if memory.tunnelNat != nil {
			others += memory.tunnelNat.TotalByteCount()
		}
		exitShare = min(exitShare, (root.TotalByteCount()-others)/2)
		memory.natFlows = connect.NewTransferMemoryBudgetWithParent(max(exitShare, providerShare/2), root)
	}
	return memory
}

// The device's connect ledger, out of its transfer root: DialMemoryByteCount
// when it is set, else connectLedgerTargetFraction of the target, at most a
// quarter of the client and provider shares. Zero for none.
func deviceConnectLedgerByteCount(settings *DeviceLocalSettings) ByteCount {
	return deviceConnectLedgerByteCountForPlatform(settings, settings.LowMemoryProfile)
}

// deviceConnectLedgerByteCount for a device whose ledgers the mobile policy
// selects or not (newDeviceLocalTransferMemoryForPlatform).
func deviceConnectLedgerByteCountForPlatform(settings *DeviceLocalSettings, mobile bool) ByteCount {
	if !mobileMemoryPolicyEnabledForPlatform(settings.MemoryTargetByteCount, mobile) {
		return 0
	}
	_, clientShare, _, providerShare := deviceMemoryShares(settings)
	dialShare := ByteCount(settings.DialMemoryByteCount)
	if dialShare <= 0 {
		dialShare = deviceMemoryTargetShareByteCount(settings.MemoryTargetByteCount, settings.connectLedgerTargetFraction)
	}
	return min(max(0, dialShare), (clientShare+providerShare)/4)
}

// The device's transfer root's total: its client and provider shares less the
// connect ledger and the flows' ledger, which come out of it.
func deviceTransferRootByteCountForPlatform(settings *DeviceLocalSettings, mobile bool) ByteCount {
	_, clientShare, _, providerShare := deviceMemoryShares(settings)
	return clientShare + providerShare -
		deviceConnectLedgerByteCountForPlatform(settings, mobile) - deviceFlowLedgerByteCountForPlatform(settings, mobile)
}

// deviceTransferRootByteCountForPlatform for a device's own profile.
func deviceTransferRootByteCount(settings *DeviceLocalSettings) ByteCount {
	return deviceTransferRootByteCountForPlatform(settings, settings.LowMemoryProfile)
}

// The device's flows ledger, out of its transfer root:
// flowMemoryTargetFraction of the target, at most a quarter of the client and
// provider shares less the connect ledger. Zero for none.
func deviceFlowLedgerByteCountForPlatform(settings *DeviceLocalSettings, mobile bool) ByteCount {
	if !mobileMemoryPolicyEnabledForPlatform(settings.MemoryTargetByteCount, mobile) {
		return 0
	}
	_, clientShare, _, providerShare := deviceMemoryShares(settings)
	flowShare := deviceMemoryTargetShareByteCount(settings.MemoryTargetByteCount, settings.flowMemoryTargetFraction)
	return min(max(0, flowShare), (clientShare+providerShare-deviceConnectLedgerByteCountForPlatform(settings, mobile))/4)
}

// The fraction of the memory target, rounded down; zero for no target or a
// fraction outside (0, 1].
func deviceMemoryTargetShareByteCount(target ByteCount, fraction float64) ByteCount {
	if target <= 0 || fraction <= 0 || 1 < fraction {
		return 0
	}
	return ByteCount(float64(target) * fraction)
}

// The ledger of the window multi client's flows (connect
// MultiClientSettings.FlowMemoryBudget); nil without one.
func (self *deviceLocalTransferMemory) flowBudget() *connect.TransferMemoryBudget {
	if self == nil {
		return nil
	}
	return self.flows
}

// The device's measured memory backstop; nil without one.
func (self *deviceLocalTransferMemory) memoryBackstop() *connect.MemoryBackstop {
	if self == nil {
		return nil
	}
	return self.backstop
}

// The ledger of the tunnel nat's flows (connect TunnelNatSettings.MemoryBudget);
// nil without one.
func (self *deviceLocalTransferMemory) tunnelNatBudget() *connect.TransferMemoryBudget {
	if self == nil {
		return nil
	}
	return self.tunnelNat
}

// Counts a client's stream authorization records and pending grants in the
// device's connect ledger, as every operation of the control plane is (connect
// StreamManagerSettings.MemoryBudget): counted and never refused, their caps
// bounding them (owner 2026-12-19: count all, limit the big). The client's
// stream manager settings are copied, so a caller's are never changed; nothing
// without a ledger.
func countDeviceStreamAuthorizationsIn(client *connect.ClientSettings, ledger *connect.TransferMemoryBudget) {
	if ledger == nil || client.StreamManagerSettings == nil {
		return
	}
	streamManagerSettings := *client.StreamManagerSettings
	streamManagerSettings.MemoryBudget = ledger
	client.StreamManagerSettings = &streamManagerSettings
}

// The device's dial ledger, which every window and provider carrier it builds
// shares (connect PlatformTransportSettings.DialMemoryBudget); nil without
// one.
func (self *deviceLocalTransferMemory) dialBudget() *connect.TransferMemoryBudget {
	if self == nil {
		return nil
	}
	return self.dial
}

// The actual provider generation shares one device-owned recovery partition.
// It is a sibling of provider RX under the unchanged provider parent/root;
// permission is granted without reserving bytes or changing an ancestor cap.
func (self *deviceLocalTransferMemory) configureProviderHeadRecovery(settings *connect.ClientSettings) {
	if self == nil || settings == nil || settings.ReceiveBufferSettings == nil {
		return
	}
	receive := settings.ReceiveBufferSettings
	rx := receive.ReceiveQueueBudget
	if rx == nil || rx.Parent() != self.provider {
		return
	}
	if self.providerHeadRecovery == nil {
		self.providerHeadRecovery = connect.NewTransferMemoryBudgetWithParent(0, self.provider)
	}
	self.providerHeadRecovery.SetTotalByteCount(rx.TotalByteCount())
	receive.ReceiveHeadRecoveryBudget = self.providerHeadRecovery
}

const deviceLocalProviderIdleTransferByteCount ByteCount = (256 + 384) * 1024

func configureDeviceLocalClientMemoryForPlatform(settings *DeviceLocalSettings, memory *deviceLocalTransferMemory, mobile bool) {
	_, clientShare, _, providerShare := deviceMemoryShares(settings)
	var parent *connect.TransferMemoryBudget
	if memory != nil {
		parent = memory.client
	}
	receiveParent := parent
	if receiveParent == nil && 0 < clientShare {
		// A device with a target and without the low-memory hierarchy counts
		// what it receives in one tree too. A message is then paid once, from
		// its decode on, and waits for its connection under the device's
		// shared budget instead of connect's fixed limit for each connection.
		receiveParent = connect.NewTransferMemoryBudget(clientShare + providerShare)
	}
	client := &settings.ClientSettings
	if 0 < settings.SendSequenceMemoryByteCount {
		// The provider's client settings are cloned from these, and every
		// window client copies it beside the device's budgets.
		client.SendBufferSettings.SequenceMemoryByteCount = ByteCount(settings.SendSequenceMemoryByteCount)
	}
	configuredH1Count := client.ReceiveBufferSettings.H1SequenceBufferSize
	client.SendBufferSettings.ResendQueueBudget, client.ReceiveBufferSettings.ReceiveQueueBudget =
		deviceLocalTransferBudgets(client.SendBufferSettings, clientShare, parent)
	if receiveParent != parent {
		rx := parentDeviceLocalTransferBudget(client.ReceiveBufferSettings.ReceiveQueueBudget, receiveParent)
		client.ReceiveBufferSettings.ReceiveQueueBudget = rx
		// A few connections can hold that budget full while they wait for a lost
		// message. The next message of every other connection then comes in
		// through this reserve beside it, as on a phone. Its total is only a
		// permission: a message takes its room in the tree until it is delivered.
		client.ReceiveBufferSettings.ReceiveHeadRecoveryBudget = connect.NewTransferMemoryBudgetWithParent(
			rx.TotalByteCount(), receiveParent,
		)
	}
	// The provider settings deliberately copy this same Pack pointer. The
	// shared handoff is one client-group owner, never a second provider pool.
	// A provider with a receive pool outside this tree drops it
	// (configureDeviceLocalProviderMemory).
	client.ReceiveBufferSettings.PackQueueBudget = parentDeviceLocalTransferBudget(
		packQueueBudgetForTarget(settings.MemoryTargetByteCount, clientShare), receiveParent,
	)
	applyMobileLowMemoryClientSettingsForPlatform(client, settings.MemoryTargetByteCount, mobile)
	// the provider's client settings are cloned from these
	countDeviceStreamAuthorizationsIn(client, memory.dialBudget())
	if memory != nil {
		receive := client.ReceiveBufferSettings
		if rx := receive.ReceiveQueueBudget; rx != nil && rx.Parent() == memory.client {
			headBytes := rx.TotalByteCount()
			if deviceLocalReceiveBackingEnabled(settings.MemoryTargetByteCount, mobile) {
				// Initial providing is off. Use the actual final client parent,
				// including its folded provider share, before publishing clients.
				headBytes = mobileReceiveQueueBudgetForPlatform(settings.MemoryTargetByteCount, memory.client.TotalByteCount(), mobile)
				rx.SetTotalByteCount(deviceLocalPhysicalReceiveBytes(headBytes, settings.MemoryTargetByteCount, mobile))
				receive.AdvertisedReceiveWindowBudgetScaleNumerator = 2
				receive.AdvertisedReceiveWindowBudgetScaleDenominator = 7
				count := deviceLocalBackedH1ReceiveCount(settings.MemoryTargetByteCount)
				if !settings.hasDefaultH1ReceiveCount || configuredH1Count != settings.defaultH1ReceiveCount {
					count = min(count, configuredH1Count)
				}
				receive.H1SequenceBufferSize = count
			}
			// One shared partition survives client generations and role changes.
			// Its ceiling is permission; only an admitted head charges the root.
			if memory.headRecovery == nil {
				memory.headRecovery = connect.NewTransferMemoryBudgetWithParent(headBytes, memory.client)
			} else {
				memory.headRecovery.SetTotalByteCount(headBytes)
			}
			receive.ReceiveHeadRecoveryBudget = memory.headRecovery
		}
	}
	if clientShare > 0 {
		client.WebRtcSettings.ReceiveBufferSize = deviceLocalP2pReceiveBufferByteCount
		client.WebRtcSettings.MemoryBudget = deviceLocalWebRtcBudget(clientShare, parent)
		client.WebRtcSettings.NetworkPeerMemoryBudget = parentDeviceLocalTransferBudget(
			client.WebRtcSettings.NetworkPeerMemoryBudget, parent,
		)
	}
}

func (self *deviceLocalTransferMemory) setProvideActive(active bool) {
	if self == nil {
		return
	}
	clientTotal := self.clientShare + self.providerShare
	providerTotal := deviceLocalProviderIdleTransferByteCount
	if active {
		clientTotal = self.clientShare
		providerTotal = max(providerTotal, self.providerShare/2)
	}
	// The order cannot overdraw the unchanged root. A shrunk child may keep
	// admitted owners until teardown; the enlarged sibling sees those exact
	// same bytes at the root and must wait for their release.
	self.client.SetTotalByteCount(clientTotal)
	self.provider.SetTotalByteCount(providerTotal)
	// Local-fallback egress is useful even when providing is off. Its child
	// stays live in both roles, and actual NAT ownership consumes the root.
}

func deviceLocalTransferBudgetWithParent(total ByteCount, parents ...*connect.TransferMemoryBudget) *connect.TransferMemoryBudget {
	var parent *connect.TransferMemoryBudget
	if len(parents) != 0 {
		parent = parents[0]
	}
	return connect.NewTransferMemoryBudgetWithParent(total, parent)
}

// A resend budget of total in the device's tree: one that follows the
// transfer root's live limit (connect
// NewTransferMemoryBudgetFollowingRootWithParent), so its room is its total
// while the root is whole and shrinks in proportion as the memory brake's
// measured cap or its steady cut lowers the root, and returns as the cut
// lifts. A lower limit drops nothing the budget holds: its Packs keep their
// bytes, their resends take none, and the acknowledgements that free them
// wait on nothing (owner 2026-12-19: the resend budget follows the measured
// cap, not a fixed cut). Without a parent, a plain budget of total.
func deviceLocalResendBudgetWithParent(total ByteCount, parents ...*connect.TransferMemoryBudget) *connect.TransferMemoryBudget {
	var parent *connect.TransferMemoryBudget
	if len(parents) != 0 {
		parent = parents[0]
	}
	return connect.NewTransferMemoryBudgetFollowingRootWithParent(total, parent)
}

// Used only during single-threaded construction, before settings are handed
// to any client. Existing live budgets must never be reparented/replaced.
func parentDeviceLocalTransferBudget(budget, parent *connect.TransferMemoryBudget) *connect.TransferMemoryBudget {
	if budget == nil || parent == nil {
		return budget
	}
	return connect.NewTransferMemoryBudgetWithParent(budget.TotalByteCount(), parent)
}

func applyDeviceLocalTransferMemoryUsage(usage *DeviceLocalMemoryUsage, memory *deviceLocalTransferMemory, packQueue *connect.TransferMemoryBudget) {
	if memory == nil {
		return
	}
	// Pack is a subset of the client group. An earlier separate Pack read
	// can outlive its actual charge during a concurrent drain, falsely placing
	// it above the later root usage. Sample it and the pin child under the root's lock;
	// StatsWithDescendants also verifies that Pack belongs to that tree.
	stats := memory.root.StatsWithDescendants(memory.client, memory.provider, memory.nat, packQueue, memory.peerKeyPins, memory.headRecovery, memory.providerHeadRecovery)
	root, client, provider, nat, pack := stats[0], stats[1], stats[2], stats[3], stats[4]
	pins := stats[5]
	head := stats[6]
	providerHead := stats[7]
	usage.PeerKeyPinBudgetByteCount = pins.TotalByteCount
	usage.PeerKeyPinUsedByteCount = pins.UsedByteCount
	usage.PeerKeyPinReservedByteCount = pins.ReservedByteCount
	usage.PeerKeyPinReleasedByteCount = pins.ReleasedByteCount
	if memory.dial != nil {
		dial := memory.dial.Stats()
		usage.DialLedgerBudgetByteCount = dial.TotalByteCount
		usage.DialLedgerUsedByteCount = dial.UsedByteCount
		usage.DialLedgerCountedByteCount = dial.CountedByteCount
	}
	if memory.flows != nil {
		flows := memory.flows.Stats()
		usage.FlowLedgerBudgetByteCount = flows.TotalByteCount
		usage.FlowLedgerCountedByteCount = flows.CountedByteCount
	}
	usage.TransferRootBudgetByteCount = root.TotalByteCount
	usage.TransferRootUsedByteCount = root.UsedByteCount
	usage.TransferRootCountedByteCount = root.CountedByteCount
	usage.TransferRootReservedByteCount = root.ReservedByteCount
	usage.TransferRootReleasedByteCount = root.ReleasedByteCount
	usage.ClientTransferBudgetByteCount = client.TotalByteCount
	usage.ClientTransferUsedByteCount = client.UsedByteCount
	usage.ProviderTransferBudgetByteCount = provider.TotalByteCount
	usage.ProviderTransferUsedByteCount = provider.UsedByteCount
	usage.NatBudgetByteCount = nat.TotalByteCount
	usage.NatUsedByteCount = nat.UsedByteCount
	usage.NatReservedByteCount = nat.ReservedByteCount
	usage.NatReleasedByteCount = nat.ReleasedByteCount
	if memory.natFlows != nil {
		natFlows := memory.natFlows.Stats()
		usage.NatFlowBudgetByteCount = natFlows.TotalByteCount
		usage.NatFlowUsedByteCount = natFlows.UsedByteCount
	}
	usage.ClientReceiveByteCount += pack.UsedByteCount - usage.PackQueueUsedByteCount
	usage.ClientReceiveByteCount += head.UsedByteCount - usage.ClientReceiveHeadRecoveryUsedByteCount
	usage.ClientReceiveHeadRecoveryBudgetByteCount = head.TotalByteCount
	usage.ClientReceiveHeadRecoveryUsedByteCount = head.UsedByteCount
	usage.ClientReceiveHeadRecoveryReservedByteCount = head.ReservedByteCount
	usage.ClientReceiveHeadRecoveryReleasedByteCount = head.ReleasedByteCount
	usage.ProviderReceiveByteCount += providerHead.UsedByteCount - usage.ProviderReceiveHeadRecoveryUsedByteCount
	usage.ProviderReceiveHeadRecoveryBudgetByteCount = providerHead.TotalByteCount
	usage.ProviderReceiveHeadRecoveryUsedByteCount = providerHead.UsedByteCount
	usage.ProviderReceiveHeadRecoveryReservedByteCount = providerHead.ReservedByteCount
	usage.ProviderReceiveHeadRecoveryReleasedByteCount = providerHead.ReleasedByteCount
	usage.PackQueueCapacityByteCount = pack.TotalByteCount
	usage.PackQueueUsedByteCount = pack.UsedByteCount
}
