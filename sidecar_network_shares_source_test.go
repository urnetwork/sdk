//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The shares with other networks over ur daemon: each call as the daemon takes it, and its replies as the page has them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testNetworkSharesDaemon struct {
	*sidecarNetworkSharesCoreSource
	// "<method> <confirmed> <params>" each, the params without the network
	calls   []string
	reply   any
	refused *sidecar.DaemonRpcError
}

func openTestNetworkSharesDaemon(t *testing.T, bridgeList string) *testNetworkSharesDaemon {
	t.Helper()
	self := &testNetworkSharesDaemon{}
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodBridgeShares, sidecar.DaemonMethodBridgeInvite, sidecar.DaemonMethodBridgeLookInvite, sidecar.DaemonMethodBridgeAcceptInvite,
			sidecar.DaemonMethodBridgeActivate, sidecar.DaemonMethodBridgeUseShare, sidecar.DaemonMethodBridgeEndShare:
			params := map[string]any{}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				t.Error(err)
			}
			delete(params, "network")
			text, _ := json.Marshal(params)
			self.calls = append(self.calls, fmt.Sprintf("%s %t %s", request.Method, request.UrConfirmed, text))
			return self.reply, self.refused, true
		}
		return nil, nil, false
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	self.sidecarNetworkSharesCoreSource = newSidecarNetworkSharesCoreSource(owner, defaultSidecarNetworkSharesSourceSettings(), func(ctx context.Context) ([]byte, error) {
		if bridgeList == "" {
			return nil, errors.New("no list")
		}
		return []byte(bridgeList), nil
	})
	return self
}

func (self *testNetworkSharesDaemon) asked(t *testing.T, call string) {
	t.Helper()
	calls := self.calls
	self.calls = nil
	connect.AssertEqual(t, calls, []string{call})
}

// The outcome of an act's error, "pending <id>" for one that waits, "?" for one that leaves open what was done.
func testNetworkShareOutcome(err error) string {
	refusal := (*sidecarNetworkShareRefusal)(nil)
	switch {
	case err == nil:
		return ""
	case !errors.As(err, &refusal):
		return "?"
	case refusal.approvalId != "":
		return "pending " + refusal.approvalId
	}
	return refusal.outcomeId
}

func TestSidecarNetworkSharesReadOverTheDaemon(t *testing.T) {
	daemon := openTestNetworkSharesDaemon(t, "")
	givenId, takenId, hostId, otherId, keyId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	daemon.reply = &sidecar.DaemonBridgeSharesReply{List: &sidecar.BridgeShareList{Unread: true, Blocked: sidecar.BridgeSharesBlockedPlan, Shares: []*sidecar.BridgeShareStanding{
		{
			ShareId: givenId, Given: true, State: sidecar.BridgeShareStateOn, NetworkId: otherId, NetworkName: "Other\u202e\nnet", EndsMs: 5, KeyFingerprint: "0123 4567",
			Device: keyId, DeviceName: "Desk", Targets: []*sidecar.BridgeShareListTarget{
				{Host: hostId, HostName: "Laptop", Prefix: netip.MustParsePrefix("100.64.0.1/32")},
				{Index: 1, Host: hostId, HostName: "Laptop", Prefix: netip.MustParsePrefix("100.64.0.1/32"), Protocol: "tcp", Ports: []string{"443", "8000-8080"}},
				{Index: 2, Host: hostId, HostName: "Laptop", Prefix: netip.MustParsePrefix("192.168.1.0/24"), Gone: true},
			},
		},
		{
			ShareId: takenId, State: sidecar.BridgeShareStatePaused, Reason: sidecar.BridgeShareReasonRenewal, DeviceName: "Desk", DueMs: 9,
			Targets: []*sidecar.BridgeShareListTarget{{Here: netip.MustParsePrefix("100.127.0.0/24")}},
		},
	}}}
	read, err := daemon.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	daemon.asked(t, "bridge.shares false {}")
	connect.AssertEqual(t, []any{read.isCut, read.blockedId, len(read.given), len(read.taken)}, []any{true, SidecarNetworkSharesBlockedPlan, 1, 1})
	given, taken := read.given[0], read.taken[0]
	connect.AssertEqual(t, []string{given.Key, given.SideId, given.StateId, given.NetworkId, given.NetworkName, given.CheckNumber, given.KeyDeviceName},
		[]string{givenId.String(), SidecarNetworkShareSideGiven, SidecarNetworkShareStateOn, otherId.String(), sidecarViewLine("Other\u202e\nnet"), "0123 4567", ""})
	connect.AssertEqual(t, *given.Targets.Get(0), SidecarNetworkShareTarget{Key: "0", Name: "Laptop", DeviceName: "Laptop", KindId: SidecarNetworkShareKindDevice, Address: "100.64.0.1"})
	connect.AssertEqual(t, *given.Targets.Get(1), SidecarNetworkShareTarget{Key: "1", DeviceName: "Laptop", KindId: SidecarNetworkShareKindService, Address: "100.64.0.1", Protocol: "tcp", Ports: "443, 8000-8080"})
	connect.AssertEqual(t, *given.Targets.Get(2), SidecarNetworkShareTarget{Key: "2", DeviceName: "Laptop", KindId: SidecarNetworkShareKindSubnet, Address: "192.168.1.0/24", IsGone: true})
	connect.AssertEqual(t, []any{taken.SideId, taken.StateId, taken.ReasonId, taken.NetworkId, taken.KeyDeviceName, taken.DueAtMillis},
		[]any{SidecarNetworkShareSideTaken, SidecarNetworkShareStatePaused, SidecarNetworkShareReasonRenewal, "", "Desk", int64(9)})
	connect.AssertEqual(t, *taken.Targets.Get(0), SidecarNetworkShareTarget{Key: "0", KindId: SidecarNetworkShareKindSubnet, HereAddress: "100.127.0.0/24"})

	// ended while the device that holds the storage is offline: the end is offered again only where the person is asked
	for needsPerson, actIds := range map[bool][]string{false: {}, true: {SidecarNetworkShareActEnd}} {
		ended := sidecarNetworkShareOf(&sidecar.BridgeShareStanding{
			ShareId: givenId, Given: true, State: sidecar.BridgeShareStateEnded, Reason: sidecar.BridgeShareReasonEndedHere, StorageDeviceName: "Desk", NeedsPerson: needsPerson,
		})
		connect.AssertEqual(t, []string{ended.StateId, ended.ReasonId, ended.StorageDeviceName}, []string{SidecarNetworkShareStateEnded, SidecarNetworkShareReasonEndedHere, "Desk"})
		for _, blockedId := range []string{"", SidecarNetworkSharesBlockedPlan} {
			connect.AssertEqual(t, sidecarNetworkShareActs(ended.copied(), blockedId), actIds)
		}
	}

	daemon.refused = &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	var readError *sidecarReadError
	if _, err := daemon.read(t.Context()); !errors.As(err, &readError) || readError.id != SidecarViewUpdateRequired {
		t.Errorf("an earlier daemon: %v", err)
	}
	unset := newSidecarNetworkSharesCoreSource(&Sidecar{}, defaultSidecarNetworkSharesSourceSettings(), nil)
	if _, err := unset.read(t.Context()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Errorf("no backend: %v", err)
	}
	connect.AssertEqual(t, testNetworkShareOutcome(unset.use(t.Context(), givenId.String())), SidecarNetworkShareOutcomeNotAllowed)
}

// The devices and subnets are the core's, the services Bridge's, and each has the key of its row there.
func TestSidecarNetworkShareCandidates(t *testing.T) {
	hostId, strangeId := sidecar.NewId(), sidecar.NewId()
	bridgeList := fmt.Sprintf(`{"v":1,"devices":[{"sidecar":%q,"name":"Laptop","subnets":["192.168.1.0/24"],"entries":[
		{"kind":"socket","proto":"tcp","port":443,"address":"100.64.0.1","name":"web"},
		{"kind":"map","proto":"udp","port":53,"desc":"names"},
		{"kind":"socket","proto":"tcp","port":22,"address":"192.168.1.9","name":"elsewhere"},
		{"kind":"socket","proto":"tcp","port":80,"badge":"this_device_only"},
		{"kind":"forward","proto":"tcp","port":81}]},
		{"sidecar":%q,"name":"Strange","entries":[{"kind":"socket","proto":"tcp","port":443}]}]}`, hostId.String(), strangeId.String())
	daemon := openTestNetworkSharesDaemon(t, bridgeList)
	daemon.reply = &sidecar.DaemonBridgeSharesReply{List: &sidecar.BridgeShareList{}, Candidates: []*sidecar.BridgeShareCandidate{
		{Host: hostId, Prefix: netip.MustParsePrefix("100.64.0.1/32")},
		{Host: hostId, Prefix: netip.MustParsePrefix("192.168.1.0/24"), Subnet: true},
	}}
	candidates, err := daemon.candidates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	daemon.asked(t, `bridge.shares false {"candidates":true}`)
	answer, err := sidecarBridgeAnswerOf([]byte(bridgeList), nil)
	if err != nil {
		t.Fatal(err)
	}
	rowKeys := map[string]bool{}
	for _, entry := range answer.device(hostId.String()).shown {
		rowKeys[entry.key] = true
	}
	shown := []string{}
	for _, candidate := range candidates {
		if candidate.target.Key != hostId.String() && !rowKeys[candidate.target.Key] {
			t.Errorf("%q is no row's key", candidate.target.Key)
		}
		shown = append(shown, fmt.Sprintf("%s %s %s %s %s", candidate.target.KindId, candidate.target.Name, candidate.target.Address, candidate.target.Protocol, candidate.target.Ports))
	}
	connect.AssertEqual(t, len(shown), 4)
	connect.AssertEqual(t, shown[0], "device Laptop 100.64.0.1  ")
	connect.AssertEqual(t, shown[3], "subnet  192.168.1.0/24  ")

	// each is named to the core by its device, its address and its port
	services := []*sidecarNetworkShareCandidate{}
	for _, candidate := range candidates {
		if candidate.target.Ports == "443" {
			services = append(services, candidate)
		}
	}
	expireTime := time.UnixMilli(7)
	daemon.reply = &sidecar.DaemonBridgeInviteReply{ShareId: sidecar.NewId(), Code: "the-code", ExpireTime: &expireTime}
	invited, err := daemon.invite(t.Context(), append(services, candidates[3]))
	if err != nil || invited.code != "the-code" || invited.endsAtMillis != 7 {
		t.Fatalf("%+v, %v", invited, err)
	}
	daemon.asked(t, fmt.Sprintf(`bridge.invite true {"targets":[{"first_port":443,"host":%q,"last_port":443,"prefix":"100.64.0.1/32","protocol":"tcp"},{"host":%q,"prefix":"192.168.1.0/24"}]}`, hostId.String(), hostId.String()))
}

// Each act is confirmed, names what was shown, and says what came of it.
func TestSidecarNetworkShareActsOverTheDaemon(t *testing.T) {
	daemon := openTestNetworkSharesDaemon(t, "")
	shareId, hostId, otherId, approvalId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	key := shareId.String()
	target := &sidecar.BridgeShareListTarget{Host: hostId, Prefix: netip.MustParsePrefix("100.64.0.1/32")}

	daemon.reply = &sidecar.BridgeShareOffer{SharingNetworkId: otherId, SharingNetworkName: "Other", Targets: []*sidecar.BridgeShareListTarget{target}, ExpiresMs: 7, Refused: sidecar.BridgeShareReasonNoRoom, Digest: "d1"}
	offer, err := daemon.look(t.Context(), "abc")
	if err != nil || offer.digest != "d1" || offer.networkId != otherId.String() || offer.refusedId != SidecarNetworkShareLookNoRoom || len(offer.targets) != 1 || offer.endsAtMillis != 7 {
		t.Fatalf("%+v, %v", offer, err)
	}
	daemon.asked(t, `bridge.look_invite true {"code":"abc"}`)

	for status, outcomeId := range map[string]string{
		"active": "", "refused_no_space": SidecarNetworkShareOutcomeNoRoom, "refused_too_large": SidecarNetworkShareOutcomeTooLarge, "": "?",
	} {
		daemon.reply = &sidecar.DaemonBridgeAcceptInviteReply{Status: status}
		connect.AssertEqual(t, testNetworkShareOutcome(daemon.accept(t.Context(), "abc", "d1")), outcomeId)
		daemon.asked(t, `bridge.accept_invite true {"code":"abc","digest":"d1"}`)
	}

	shown := &sidecar.DaemonBridgeSharePreview{
		ShareId: shareId, AcceptingNetworkId: &otherId, Status: "active", ShareKeyFingerprint: "0123", PreviewDigest: "p1",
		Targets: []*sidecar.DaemonBridgeShareTarget{{HostSidecarId: hostId, Prefix: "100.64.0.1/32"}},
	}
	daemon.reply = shown
	preview, err := daemon.preview(t.Context(), key)
	if err != nil || !preview.isReady || preview.networkId != otherId.String() || preview.checkNumber != "0123" || len(preview.targets) != 1 {
		t.Fatalf("%+v, %v", preview, err)
	}
	daemon.asked(t, fmt.Sprintf(`bridge.activate true {"share_id":%q}`, key))
	daemon.reply = &sidecar.DaemonBridgeFilingReply{ApprovalPendingId: &approvalId}
	connect.AssertEqual(t, testNetworkShareOutcome(daemon.turnOn(t.Context(), key, preview, SidecarNetworkShareLifetimeDay)), "pending "+approvalId.String())
	daemon.asked(t, fmt.Sprintf(`bridge.activate true {"lifetime_seconds":86400,"preview_digest":"p1","share_id":%q}`, key))
	// nothing is asked for a time that nobody is offered, nor for what another core showed
	connect.AssertEqual(t, testNetworkShareOutcome(daemon.turnOn(t.Context(), key, preview, "forever")), SidecarNetworkShareOutcomeChanged)
	connect.AssertEqual(t, testNetworkShareOutcome(daemon.turnOn(t.Context(), key, &sidecarNetworkSharePreview{source: &sidecar.NetworkSharePreview{}}, SidecarNetworkShareLifetimeDay)), SidecarNetworkShareOutcomeChanged)
	connect.AssertEqual(t, len(daemon.calls), 0)
	// a target that can't be read is not left out
	shown.Targets[0].Prefix = "?"
	daemon.reply = shown
	if _, err := daemon.preview(t.Context(), key); err == nil {
		t.Error("a target was left out unsaid")
	}
	daemon.calls = nil

	daemon.reply = &sidecar.DaemonBridgeFilingReply{}
	connect.AssertEqual(t, testNetworkShareOutcome(daemon.use(t.Context(), key)), "")
	daemon.asked(t, fmt.Sprintf(`bridge.use_share true {"share_id":%q}`, key))
	daemon.reply = &sidecar.BridgeShareEnded{ShareId: shareId}
	connect.AssertEqual(t, testNetworkShareOutcome(daemon.end(t.Context(), key)), "")
	daemon.asked(t, fmt.Sprintf(`bridge.end_share true {"share_id":%q}`, key))

	for reason, outcomeId := range map[string]string{
		sidecar.BridgeShareRefusedChanged: SidecarNetworkShareOutcomeChanged, sidecar.BridgeShareRefusedNoCode: SidecarNetworkShareOutcomeNoCode,
		sidecar.BridgeShareRefusedOwn: SidecarNetworkShareLookOwn, sidecar.BridgeShareRefusedNoRoom: SidecarNetworkShareOutcomeNoRoom,
		sidecar.BridgeShareRefusedTooLarge: SidecarNetworkShareOutcomeTooLarge, sidecar.BridgeShareRefusedPlan: SidecarNetworkShareOutcomePlan,
		sidecar.BridgeShareRefusedStanding: SidecarNetworkShareOutcomeStanding, sidecar.BridgeShareRefusedNotAllowed: SidecarNetworkShareOutcomeNotAllowed,
		sidecar.BridgeShareRefusedStorageAway: SidecarNetworkShareOutcomeStorageOffline, sidecar.BridgeShareRefusedOffline: SidecarNetworkShareOutcomeOffline, "": "?", "of a later daemon": "?",
	} {
		daemon.refused = &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "refused", Data: &sidecar.DaemonRpcErrorData{Reason: reason}}
		connect.AssertEqual(t, testNetworkShareOutcome(daemon.end(t.Context(), key)), outcomeId)
	}
}

// Why the core refused, and what is left open.
func TestSidecarNetworkShareRefusals(t *testing.T) {
	source := newSidecarNetworkSharesCoreSource(&Sidecar{}, defaultSidecarNetworkSharesSourceSettings(), nil)
	approvalId := sidecar.NewId()
	for _, check := range []struct {
		err     error
		outcome string
	}{
		{nil, ""},
		{&sidecar.ApprovalPendingError{ApprovalId: approvalId}, "pending " + approvalId.String()},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileUncertain, sidecar.ErrSidecarActPresence), "?"},
		{fmt.Errorf("%w: no answer", sidecar.ErrSidecarActPresence), SidecarNetworkShareOutcomeNotConfirmed},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, sidecar.ErrApprovalDenied), SidecarNetworkShareOutcomeNotConfirmed},
		{errSidecarRemoteNotSent, SidecarNetworkShareOutcomeOffline},
		{fmt.Errorf("%w: a share is an admin's", sidecar.ErrBridgeFileRefused), SidecarNetworkShareOutcomeNotAllowed},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, sidecar.ErrBridgeShareTableMismatch), SidecarNetworkShareOutcomeChanged},
		{fmt.Errorf("%w: it is short", sidecar.ErrBridgeShareCode), SidecarNetworkShareOutcomeNoCode},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, sidecar.ErrBridgeShareOwnInvite), SidecarNetworkShareLookOwn},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, &sidecar.SidecarApiError{Route: "POST /acl/accept-invite", Status: 404}), SidecarNetworkShareOutcomeNoCode},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, &sidecar.SidecarApiError{Status: 403}), SidecarNetworkShareOutcomePlan},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, &sidecar.SidecarApiError{Status: 403, Code: "share_standing"}), SidecarNetworkShareOutcomeStanding},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, sidecar.ErrBridgeShareStorageAway), SidecarNetworkShareOutcomeStorageOffline},
		{fmt.Errorf("%w: %w", sidecar.ErrBridgeFileRefused, &sidecar.SidecarApiError{Status: 503}), SidecarNetworkShareOutcomeOffline},
		{errors.New("anything else"), "?"},
	} {
		if outcome := testNetworkShareOutcome(source.refused(check.err)); outcome != check.outcome {
			t.Errorf("%v is %q, not %q", check.err, outcome, check.outcome)
		}
	}
}

// The page's names are the core's.
func TestSidecarNetworkShareNamesAreTheCores(t *testing.T) {
	for name, core := range map[string]string{
		SidecarNetworkShareStateInvited: string(sidecar.BridgeShareStateInvited), SidecarNetworkShareStateInvitedElsewhere: string(sidecar.BridgeShareStateInvitedElsewhere),
		SidecarNetworkShareStateAccepted: string(sidecar.BridgeShareStateAccepted), SidecarNetworkShareStateRefused: string(sidecar.BridgeShareStateRefused),
		SidecarNetworkShareStateOn: string(sidecar.BridgeShareStateOn), SidecarNetworkShareStateUnfinished: string(sidecar.BridgeShareStateUnfinished),
		SidecarNetworkShareStateWaiting: string(sidecar.BridgeShareStateWaiting), SidecarNetworkShareStateReady: string(sidecar.BridgeShareStateReady),
		SidecarNetworkShareStatePaused: string(sidecar.BridgeShareStatePaused), SidecarNetworkShareStateEnded: string(sidecar.BridgeShareStateEnded),
		SidecarNetworkShareReasonNoRoom: sidecar.BridgeShareReasonNoRoom, SidecarNetworkShareReasonTooLarge: sidecar.BridgeShareReasonTooLarge,
		SidecarNetworkShareReasonOwnPlan: string(sidecar.BridgeSharePauseOwnPlan), SidecarNetworkShareReasonOwnStanding: string(sidecar.BridgeSharePauseOwnStanding),
		SidecarNetworkShareReasonEndedHere:    sidecar.BridgeShareReasonEndedHere,
		SidecarNetworkShareReasonOtherNetwork: string(sidecar.BridgeSharePauseOtherNetwork), SidecarNetworkShareReasonRenewal: sidecar.BridgeShareReasonRenewal,
		SidecarNetworkShareReasonTime: sidecar.BridgeShareReasonTime, SidecarNetworkShareReasonEndedThere: sidecar.BridgeShareReasonEndedThere,
		SidecarNetworkShareReasonMakerLeft: sidecar.BridgeShareReasonMakerLeft, SidecarNetworkShareReasonAddressesChanged: sidecar.BridgeShareReasonAddressesChanged,
		SidecarNetworkShareReasonTargetsGone: sidecar.BridgeShareReasonTargetsGone,
	} {
		connect.AssertEqual(t, name, core)
	}
	for blocked, blockedId := range map[string]string{
		"": "", sidecar.BridgeSharesBlockedNotAdmin: SidecarNetworkSharesBlockedNotAdmin, sidecar.BridgeSharesBlockedDevice: SidecarNetworkSharesBlockedDevice,
		sidecar.BridgeSharesBlockedPlan: SidecarNetworkSharesBlockedPlan,
		"of a later daemon":             SidecarNetworkSharesBlockedDevice,
	} {
		connect.AssertEqual(t, sidecarNetworkSharesBlockedOf(blocked), blockedId)
	}
	lifetimes := []time.Duration{}
	for _, lifetimeId := range sidecarNetworkShareLifetimeIds {
		lifetimes = append(lifetimes, sidecarNetworkShareLifetimeOf(lifetimeId))
	}
	connect.AssertEqual(t, lifetimes, sidecar.BridgeShareLifetimes())
}
