//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_network_shares_source.go -- the shares with other networks, from the member's core or from the daemon that has it
// (sidecar's network_shares_acts.go and bridge_share_daemon.go). The core decides what stands and who may do what. Each act
// is a person's own: the daemon runs it only as confirmed, and ur.io's core asks the browser's passkey for it.

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The tunables of the source.
type sidecarNetworkSharesSourceSettings struct {
	// How often the shares are read again while they are shown, for what no event tells of: what the other network did.
	RefreshInterval time.Duration
	ReadTimeout     time.Duration
	// How long an act may take, with the person at their passkey.
	ActTimeout time.Duration
}

func defaultSidecarNetworkSharesSourceSettings() *sidecarNetworkSharesSourceSettings {
	return &sidecarNetworkSharesSourceSettings{RefreshInterval: 60 * time.Second, ReadTimeout: 30 * time.Second, ActTimeout: 180 * time.Second}
}

// See sidecarNetworkSharesSource.
type sidecarNetworkSharesCoreSource struct {
	owner    *Sidecar
	settings *sidecarNetworkSharesSourceSettings
	// Bridge's own list, whose services can be shared
	bridgeList func(ctx context.Context) ([]byte, error)

	stateLock sync.Mutex
	// the acts of this screen, and the core they are of
	acts     *sidecar.NetworkShareActs
	actsCore *sidecar.Sidecar
	// the names of this network's devices as they were last read, by id
	hostNames map[sidecar.Id]string
}

func newSidecarNetworkSharesCoreSource(owner *Sidecar, settings *sidecarNetworkSharesSourceSettings, bridgeList func(ctx context.Context) ([]byte, error)) *sidecarNetworkSharesCoreSource {
	return &sidecarNetworkSharesCoreSource{owner: owner, settings: settings, bridgeList: bridgeList, hostNames: map[sidecar.Id]string{}}
}

// The shares of the network of the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenNetworkSharesViewController(api *Api) *SidecarNetworkSharesViewController {
	source := newSidecarNetworkSharesCoreSource(self, defaultSidecarNetworkSharesSourceSettings(), newSidecarBridgeViewSource(self, api).list)
	return newSidecarNetworkSharesViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarNetworkSharesSettings())
}

// The Sidecar's events, as the page hears those that can change a share.
type sidecarNetworkSharesHears func()

func (self sidecarNetworkSharesHears) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventState, sidecar.SidecarEventApprovalPending:
		self()
	}
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) follow(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	events := self.owner.AddEventListener(sidecarNetworkSharesHears(changed))
	go func() {
		for sidecarViewWait(ctx, self.settings.RefreshInterval) == nil {
			changed()
		}
	}()
	return newSub(func() {
		cancel()
		events.Close()
	})
}

// The acts of core for this screen: what the passkey confirmed for an act that waits is held in them.
func (self *sidecarNetworkSharesCoreSource) actsOf(core *sidecar.Sidecar) *sidecar.NetworkShareActs {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.acts == nil || self.actsCore != core {
		self.acts, self.actsCore = core.NetworkShareActs(), core
	}
	return self.acts
}

func (self *sidecarNetworkSharesCoreSource) keepName(host sidecar.Id, name string) {
	if name == "" {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.hostNames[host] = name
}

func (self *sidecarNetworkSharesCoreSource) nameOf(host sidecar.Id) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.hostNames[host]
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) read(ctx context.Context) (*sidecarNetworkSharesReading, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	var list *sidecar.BridgeShareList
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		list, err = self.actsOf(core).List(ctx)
	case remote != nil:
		var reply *sidecar.DaemonBridgeSharesReply
		reply, err = sidecarDaemonCall[sidecar.DaemonBridgeSharesReply](ctx, remote, sidecar.DaemonMethodBridgeShares, false, func(network string) any {
			return &sidecar.DaemonBridgeSharesParams{Network: network}
		})
		if err == nil {
			list = reply.List
		}
	default:
		return nil, errSidecarViewUnavailable
	}
	switch {
	case err != nil:
		return nil, self.readError(err)
	case list == nil:
		return nil, &sidecarReadError{}
	}
	reading := &sidecarNetworkSharesReading{isCut: list.Unread || list.Cut, blockedId: sidecarNetworkSharesBlockedOf(list.Blocked)}
	for _, standing := range list.Shares {
		if standing == nil || standing.ShareId == (sidecar.Id{}) {
			// it names nothing that could be ended, and it isn't left out unsaid
			reading.isCut = true
			continue
		}
		for _, target := range standing.Targets {
			self.keepName(target.Host, target.HostName)
		}
		if share := sidecarNetworkShareOf(standing); standing.Given {
			reading.given = append(reading.given, share)
		} else {
			reading.taken = append(reading.taken, share)
		}
	}
	return reading, nil
}

// Why the shares weren't read.
func (self *sidecarNetworkSharesCoreSource) readError(err error) error {
	switch {
	case sidecarGitMissing(err):
		// a daemon of an earlier version
		return errSidecarViewNotBuilt()
	case errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return errSidecarViewUnavailable
	case self.owner.GetState() == sidecarRemoteStateOffline:
		return &sidecarReadError{offline: true, cause: err}
	}
	return err
}

func sidecarNetworkSharesBlockedOf(blocked string) string {
	switch blocked {
	case "":
		return ""
	case sidecar.BridgeSharesBlockedNotAdmin:
		return SidecarNetworkSharesBlockedNotAdmin
	case sidecar.BridgeSharesBlockedPlan:
		return SidecarNetworkSharesBlockedPlan
	}
	// this device, and a reason of a later daemon
	return SidecarNetworkSharesBlockedDevice
}

// The core's states and reasons are the page's own words.
func sidecarNetworkShareOf(standing *sidecar.BridgeShareStanding) *SidecarNetworkShare {
	share := &SidecarNetworkShare{
		Key: standing.ShareId.String(), SideId: SidecarNetworkShareSideTaken, StateId: string(standing.State), ReasonId: standing.Reason,
		NetworkName: sidecarViewLine(standing.NetworkName), NetworkId: sidecarNetworkShareIdText(standing.NetworkId),
		Targets: NewSidecarNetworkShareTargetList(), EndsAtMillis: standing.EndsMs, InviteEndsAtMillis: standing.InviteEndsMs,
		CheckNumber: standing.KeyFingerprint, ActIds: NewStringList(),
	}
	if standing.Given {
		share.SideId = SidecarNetworkShareSideGiven
	} else {
		share.KeyDeviceName, share.DueAtMillis = sidecarViewLine(standing.DeviceName), standing.DueMs
	}
	for _, target := range standing.Targets {
		share.Targets.Add(sidecarNetworkShareTargetOf(target, target.HostName))
	}
	return share
}

func sidecarNetworkShareIdText(id sidecar.Id) string {
	if id == (sidecar.Id{}) {
		return ""
	}
	return id.String()
}

func sidecarNetworkShareTargetOf(target *sidecar.BridgeShareListTarget, hostName string) *SidecarNetworkShareTarget {
	shown := &SidecarNetworkShareTarget{
		Key: strconv.FormatUint(uint64(target.Index), 10), DeviceName: sidecarViewLine(hostName), Address: sidecarNetworkShareAddress(target.Prefix),
		Protocol: target.Protocol, Ports: strings.Join(target.Ports, ", "), HereAddress: sidecarNetworkShareAddress(target.Here), IsGone: target.Gone,
	}
	prefix := target.Prefix
	if !prefix.IsValid() {
		// only its width is known here
		prefix = target.Here
	}
	switch {
	case target.Protocol != "":
		shown.KindId = SidecarNetworkShareKindService
	case prefix.IsValid() && !prefix.IsSingleIP():
		shown.KindId = SidecarNetworkShareKindSubnet
	default:
		shown.KindId = SidecarNetworkShareKindDevice
		shown.Name = shown.DeviceName
	}
	return shown
}

// One address alone, a subnet with its width, "" for none.
func sidecarNetworkShareAddress(prefix netip.Prefix) string {
	switch {
	case !prefix.IsValid() || prefix.Addr().IsUnspecified() && prefix.Bits() == 0:
		return ""
	case prefix.IsSingleIP():
		return prefix.Addr().String()
	}
	return prefix.String()
}

// What a candidate names, for the invite.
type sidecarNetworkShareNamed struct {
	host     sidecar.Id
	prefix   netip.Prefix
	protocol string
	port     uint32
}

// See sidecarNetworkSharesSource. The devices and subnets are the core's; a service is Bridge's, on a device among them.
func (self *sidecarNetworkSharesCoreSource) candidates(ctx context.Context) ([]*sidecarNetworkShareCandidate, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	var offered []*sidecar.BridgeShareCandidate
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		offered, err = self.actsOf(core).Candidates(ctx)
	case remote != nil:
		var reply *sidecar.DaemonBridgeSharesReply
		reply, err = sidecarDaemonCall[sidecar.DaemonBridgeSharesReply](ctx, remote, sidecar.DaemonMethodBridgeShares, false, func(network string) any {
			return &sidecar.DaemonBridgeSharesParams{Network: network, Candidates: true}
		})
		if err == nil {
			offered = reply.Candidates
		}
	default:
		err = errSidecarViewUnavailable
	}
	if err != nil {
		return nil, self.refused(err)
	}
	for _, candidate := range offered {
		self.keepName(candidate.Host, candidate.HostName)
	}
	// a list that isn't there now offers no service, and the devices can be shared all the same
	var answer *sidecarBridgeAnswer
	if listJson, err := self.bridgeList(ctx); err == nil {
		answer, _ = sidecarBridgeAnswerOf(listJson, nil)
	}
	return sidecarNetworkShareCandidatesOf(offered, answer), nil
}

// The candidates under the keys that Bridge's own rows have. answer may be nil.
func sidecarNetworkShareCandidatesOf(offered []*sidecar.BridgeShareCandidate, answer *sidecarBridgeAnswer) []*sidecarNetworkShareCandidate {
	candidates := []*sidecarNetworkShareCandidate{}
	add := func(target SidecarNetworkShareTarget, named *sidecarNetworkShareNamed) {
		candidates = append(candidates, &sidecarNetworkShareCandidate{target: target, source: named})
	}
	for _, candidate := range offered {
		if candidate == nil || !candidate.Prefix.IsValid() {
			continue
		}
		host := candidate.Host.String()
		var device *sidecarBridgeDevice
		if answer != nil {
			device = answer.device(host)
		}
		deviceName := sidecarViewLine(candidate.HostName)
		if deviceName == "" && device != nil {
			deviceName = sidecarViewLine(device.Name)
		}
		address := sidecarNetworkShareAddress(candidate.Prefix)
		if candidate.Subnet {
			add(SidecarNetworkShareTarget{
				Key: strings.Join([]string{host, SidecarBridgeKindSubnet, "", candidate.Prefix.String(), ""}, "/"), DeviceName: deviceName,
				KindId: SidecarNetworkShareKindSubnet, Address: address,
			}, &sidecarNetworkShareNamed{host: candidate.Host, prefix: candidate.Prefix})
			continue
		}
		add(SidecarNetworkShareTarget{
			Key: host, Name: deviceName, DeviceName: deviceName, KindId: SidecarNetworkShareKindDevice, Address: address,
		}, &sidecarNetworkShareNamed{host: candidate.Host, prefix: candidate.Prefix})
		if device == nil {
			continue
		}
		for i := range device.shown {
			entry := &device.shown[i]
			if entry.Kind != "socket" && entry.Kind != "map" || entry.Proto != "tcp" && entry.Proto != "udp" || entry.Port < 1 || 65535 < entry.Port ||
				entry.Address != "" && entry.Address != address {
				// a share reaches a device by its own address alone
				continue
			}
			name := entry.Name
			if name == "" {
				name = entry.Desc
			}
			add(SidecarNetworkShareTarget{
				Key: entry.key, Name: sidecarViewLine(name), DeviceName: deviceName, KindId: SidecarNetworkShareKindService, Address: address,
				Protocol: entry.Proto, Ports: strconv.FormatInt(entry.Port, 10),
			}, &sidecarNetworkShareNamed{host: candidate.Host, prefix: candidate.Prefix, protocol: entry.Proto, port: uint32(entry.Port)})
		}
	}
	return candidates
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) invite(ctx context.Context, picked []*sidecarNetworkShareCandidate) (*sidecarNetworkShareInvited, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	named := make([]*sidecarNetworkShareNamed, 0, len(picked))
	for _, candidate := range picked {
		target, ok := candidate.source.(*sidecarNetworkShareNamed)
		if !ok {
			return nil, &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
		}
		named = append(named, target)
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		request := &sidecar.BridgeShareInviteRequest{}
		for _, target := range named {
			entry := &sidecar.BridgeShareTargetRequest{Host: target.host, Prefix: target.prefix}
			if target.protocol != "" {
				entry.Protocol = 6
				if target.protocol == "udp" {
					entry.Protocol = 17
				}
				entry.Ports = []*bridge.BridgePortRange{{First: target.port, Last: target.port}}
			}
			request.Targets = append(request.Targets, entry)
		}
		invite, err := self.actsOf(core).Invite(ctx, request, sidecarStandingCheckOf(ctx, self.owner))
		if err != nil {
			return nil, self.refused(err)
		}
		return &sidecarNetworkShareInvited{code: sidecar.FormatBridgeShareCode(invite.Code), endsAtMillis: sidecarNetworkShareMillis(&invite.ExpireTime)}, nil
	case remote != nil:
		targets := []*sidecar.DaemonBridgeShareTargetParams{}
		for _, target := range named {
			targets = append(targets, &sidecar.DaemonBridgeShareTargetParams{
				Host: target.host.String(), Prefix: target.prefix.String(), Protocol: target.protocol, FirstPort: target.port, LastPort: target.port,
			})
		}
		reply, err := sidecarDaemonCall[sidecar.DaemonBridgeInviteReply](ctx, remote, sidecar.DaemonMethodBridgeInvite, true, func(network string) any {
			return &sidecar.DaemonBridgeInviteParams{Network: network, Targets: targets}
		})
		switch {
		case err != nil:
			return nil, self.refused(err)
		case reply.Code == "":
			return nil, errors.New("the daemon didn't say the invite's code")
		}
		return &sidecarNetworkShareInvited{code: reply.Code, endsAtMillis: sidecarNetworkShareMillis(reply.ExpireTime)}, nil
	}
	return nil, self.refused(errSidecarViewUnavailable)
}

func sidecarNetworkShareMillis(at *time.Time) int64 {
	if at == nil || at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) look(ctx context.Context, code string) (*sidecarNetworkShareOffer, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	var offer *sidecar.BridgeShareOffer
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		offer, err = self.actsOf(core).Look(ctx, code)
	case remote != nil:
		offer, err = sidecarDaemonCall[sidecar.BridgeShareOffer](ctx, remote, sidecar.DaemonMethodBridgeLookInvite, true, func(network string) any {
			return &sidecar.DaemonBridgeLookInviteParams{Network: network, Code: code}
		})
	default:
		err = errSidecarViewUnavailable
	}
	switch {
	case err != nil:
		return nil, self.refused(err)
	case offer.Digest == "" || len(offer.Targets) == 0:
		return nil, errors.New("the invite's targets weren't said")
	}
	looked := &sidecarNetworkShareOffer{
		networkId: sidecarNetworkShareIdText(offer.SharingNetworkId), networkName: sidecarViewLine(offer.SharingNetworkName),
		endsAtMillis: offer.ExpiresMs, digest: offer.Digest,
	}
	for _, target := range offer.Targets {
		looked.targets = append(looked.targets, sidecarNetworkShareTargetOf(target, target.HostName))
	}
	switch offer.Refused {
	case "":
	case sidecar.BridgeShareReasonTooLarge:
		looked.refusedId = SidecarNetworkShareLookTooLarge
	default:
		looked.refusedId = SidecarNetworkShareLookNoRoom
	}
	return looked, nil
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) accept(ctx context.Context, code string, digest string) error {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		_, err := self.actsOf(core).Accept(ctx, code, digest, sidecarStandingCheckOf(ctx, self.owner))
		return self.refused(err)
	case remote != nil:
		reply, err := sidecarDaemonCall[sidecar.DaemonBridgeAcceptInviteReply](ctx, remote, sidecar.DaemonMethodBridgeAcceptInvite, true, func(network string) any {
			return &sidecar.DaemonBridgeAcceptInviteParams{Network: network, Code: code, Digest: digest}
		})
		if err != nil {
			return self.refused(err)
		}
		switch sidecar.BridgeShareAcceptStatus(reply.Status) {
		case sidecar.BridgeShareAcceptStatusActive:
			return nil
		case sidecar.BridgeShareAcceptStatusRefusedNoSpace:
			return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNoRoom}
		case sidecar.BridgeShareAcceptStatusRefusedTooLarge:
			return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeTooLarge}
		}
		return errors.New("the daemon didn't say what became of the invite")
	}
	return self.refused(errSidecarViewUnavailable)
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) preview(ctx context.Context, key string) (*sidecarNetworkSharePreview, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	shareId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		shown, err := self.actsOf(core).Preview(ctx, shareId)
		if err != nil {
			return nil, self.refused(err)
		}
		preview := &sidecarNetworkSharePreview{
			networkId: sidecarNetworkShareIdText(shown.NetworkId), checkNumber: shown.KeyFingerprint, isReady: shown.Ready && shown.KeyFingerprint != "", source: shown,
		}
		for _, target := range shown.Targets {
			preview.targets = append(preview.targets, sidecarNetworkShareTargetOf(target, target.HostName))
		}
		return preview, nil
	case remote != nil:
		shown, err := sidecarDaemonCall[sidecar.DaemonBridgeSharePreview](ctx, remote, sidecar.DaemonMethodBridgeActivate, true, func(network string) any {
			return &sidecar.DaemonBridgeActivateParams{Network: network, ShareId: shareId}
		})
		switch {
		case err != nil:
			return nil, self.refused(err)
		case shown.PreviewDigest == "" || shown.ShareId != shareId:
			return nil, errors.New("the daemon didn't show the share")
		}
		preview := &sidecarNetworkSharePreview{
			checkNumber: shown.ShareKeyFingerprint, source: shown.PreviewDigest,
			isReady: shown.Status == string(sidecar.BridgeShareAcceptStatusActive) && shown.ShareKeyFingerprint != "",
		}
		if shown.AcceptingNetworkId != nil {
			preview.networkId = sidecarNetworkShareIdText(*shown.AcceptingNetworkId)
		}
		for _, target := range shown.Targets {
			prefix, err := netip.ParsePrefix(target.Prefix)
			if err != nil {
				// never less than what the share holds
				return nil, errors.New("the daemon showed a target that can't be read")
			}
			preview.targets = append(preview.targets, sidecarNetworkShareTargetOf(&sidecar.BridgeShareListTarget{
				Index: target.Index, Host: target.HostSidecarId, Prefix: prefix, Protocol: target.Protocol, Ports: target.Ports,
			}, self.nameOf(target.HostSidecarId)))
		}
		return preview, nil
	}
	return nil, self.refused(errSidecarViewUnavailable)
}

var sidecarNetworkShareLifetimes = map[string]time.Duration{
	SidecarNetworkShareLifetimeHour:  time.Hour,
	SidecarNetworkShareLifetimeDay:   24 * time.Hour,
	SidecarNetworkShareLifetimeWeek:  7 * 24 * time.Hour,
	SidecarNetworkShareLifetimeMonth: 30 * 24 * time.Hour,
}

// See sidecarNetworkSharesSource. It sends back what was shown, and the core refuses a share that isn't that any more.
func (self *sidecarNetworkSharesCoreSource) turnOn(ctx context.Context, key string, preview *sidecarNetworkSharePreview, lifetimeId string) error {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	lifetime, isLifetime := sidecarNetworkShareLifetimes[lifetimeId]
	shareId, err := sidecar.ParseId(key)
	if err != nil || !isLifetime || preview == nil {
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
	}
	seconds := int64(lifetime / time.Second)
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		shown, ok := preview.source.(*sidecar.NetworkSharePreview)
		if !ok || shown.ShareId != shareId {
			return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
		}
		return self.refused(self.actsOf(core).TurnOn(ctx, shown, seconds, sidecarStandingCheckOf(ctx, self.owner)))
	case remote != nil:
		digest, ok := preview.source.(string)
		if !ok || digest == "" {
			return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
		}
		return self.filed(sidecarDaemonCall[sidecar.DaemonBridgeFilingReply](ctx, remote, sidecar.DaemonMethodBridgeActivate, true, func(network string) any {
			return &sidecar.DaemonBridgeActivateParams{Network: network, ShareId: shareId, PreviewDigest: digest, LifetimeSeconds: seconds}
		}))
	}
	return self.refused(errSidecarViewUnavailable)
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) use(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	shareId, err := sidecar.ParseId(key)
	if err != nil {
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		return self.refused(self.actsOf(core).Use(ctx, shareId, sidecarStandingCheckOf(ctx, self.owner)))
	case remote != nil:
		return self.filed(sidecarDaemonCall[sidecar.DaemonBridgeFilingReply](ctx, remote, sidecar.DaemonMethodBridgeUseShare, true, func(network string) any {
			return &sidecar.DaemonBridgeNetworkShareParams{Network: network, ShareId: shareId}
		}))
	}
	return self.refused(errSidecarViewUnavailable)
}

// See sidecarNetworkSharesSource.
func (self *sidecarNetworkSharesCoreSource) end(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	shareId, err := sidecar.ParseId(key)
	if err != nil {
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		return self.refused(self.actsOf(core).End(ctx, shareId, sidecarStandingCheckOf(ctx, self.owner)))
	case remote != nil:
		_, err := sidecarDaemonCall[sidecar.BridgeShareEnded](ctx, remote, sidecar.DaemonMethodBridgeEndShare, true, func(network string) any {
			return &sidecar.DaemonBridgeNetworkShareParams{Network: network, ShareId: shareId}
		})
		return self.refused(err)
	}
	return self.refused(errSidecarViewUnavailable)
}

// The daemon's answer to an act that an approval may hold.
func (self *sidecarNetworkSharesCoreSource) filed(reply *sidecar.DaemonBridgeFilingReply, err error) error {
	if err == nil && reply.ApprovalPendingId != nil {
		return &sidecarNetworkShareRefusal{approvalId: reply.ApprovalPendingId.String()}
	}
	return self.refused(err)
}

// Why nothing was done, as a sidecarNetworkShareRefusal; err itself where it leaves open what was. nil for nil.
func (self *sidecarNetworkSharesCoreSource) refused(err error) error {
	if err == nil {
		return nil
	}
	pending, daemonError := (*sidecar.ApprovalPendingError)(nil), (*sidecarControlError)(nil)
	reason := ""
	switch {
	case errors.As(err, &pending):
		return &sidecarNetworkShareRefusal{approvalId: pending.ApprovalId.String()}
	case errors.Is(err, sidecar.ErrBridgeFileUncertain):
		// a part of it may have been done, whatever stopped the rest
		return err
	case sidecarSaveKeyReason(err) != "", errors.Is(err, sidecar.ErrApprovalDenied):
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNotConfirmed}
	case errors.Is(err, errSidecarRemoteNotSent):
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeOffline}
	case errors.Is(err, errSidecarViewUnavailable), errors.Is(err, sidecar.ErrSidecarNoIdentity), sidecarGitMissing(err):
		return &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeNotAllowed}
	case errors.As(err, &daemonError):
		reason = daemonError.Reason
	default:
		reason = sidecar.BridgeShareRefusalReason(err)
	}
	if outcomeId := sidecarNetworkShareRefusedOf(reason); outcomeId != "" {
		return &sidecarNetworkShareRefusal{outcomeId: outcomeId}
	}
	return err
}

func sidecarNetworkShareRefusedOf(reason string) string {
	switch reason {
	case sidecar.BridgeShareRefusedChanged:
		return SidecarNetworkShareOutcomeChanged
	case sidecar.BridgeShareRefusedNoCode:
		return SidecarNetworkShareOutcomeNoCode
	case sidecar.BridgeShareRefusedOwn:
		return SidecarNetworkShareLookOwn
	case sidecar.BridgeShareRefusedNoRoom:
		return SidecarNetworkShareOutcomeNoRoom
	case sidecar.BridgeShareRefusedTooLarge:
		return SidecarNetworkShareOutcomeTooLarge
	case sidecar.BridgeShareRefusedPlan:
		return SidecarNetworkShareOutcomePlan
	case sidecar.BridgeShareRefusedStanding:
		return SidecarNetworkShareOutcomeStanding
	case sidecar.BridgeShareRefusedNotAllowed:
		return SidecarNetworkShareOutcomeNotAllowed
	case sidecar.BridgeShareRefusedOffline:
		return SidecarNetworkShareOutcomeOffline
	}
	return ""
}
