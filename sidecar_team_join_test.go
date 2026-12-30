//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A synthetic invite link, whole.
func testTeamInviteLink(t *testing.T, inviteId sidecar.Id) string {
	t.Helper()
	encoding := base32.StdEncoding.WithPadding(base32.NoPadding)
	fill := func(size int, start byte) []byte {
		value := make([]byte, size)
		for i := range value {
			value[i] = start + byte(i)
		}
		return value
	}
	bearer := "ur-invite-" + strings.ToLower(encoding.EncodeToString(inviteId[:])) + "-" + strings.ToLower(encoding.EncodeToString(fill(32, 1)))
	fragment, err := sidecar.NewMemberInviteFragment(fill(32, 0x40), &bridge.AuthPin{Version: 3, Chain: fill(32, 0xc0)},
		teamTestSidecarId(t, teamTestOtherMemberId), fill(bridge.SigningPublicKeySize, 0x80))
	if err != nil {
		t.Fatal(err)
	}
	link, err := sidecar.FormatMemberInvite(bearer, fragment)
	if err != nil {
		t.Fatal(err)
	}
	return link
}

// A person joins a Team with this app: the invite its Team() accepted waits in the app's key store through a stop of
// the app and an asking that fails, the Team's own Sidecar asks to be let in by it, by itself, and it is then gone.
func TestAnAcceptedInviteJoinsTheTeamsFirstDevice(t *testing.T) {
	link := testTeamInviteLink(t, teamTestSidecarId(t, teamTestInviteId))
	_, clientOnly, _ := strings.Cut(link, "#")

	// the person's own network's Sidecar accepts, and the app stops
	personal := newTestSidecarWorld(t)
	_, personalCoreUrl := newTestCoreServer(t)
	first := openTestEnrollingSidecar(t, personal, personalCoreUrl)
	server := newTeamTestServer()
	server.set("POST /network/member-invite-accept", 0, `{"network_id":"`+credentialTestOtherNetworkId+`","member_id":"`+teamTestOtherMemberId+`","invited_role":"member"}`)
	_, api := newTestApi(t, server)
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, credentialTestNetworkId, "device"), nil)
	first.Team().SetApi(api)
	requestJson, err := json.Marshal(map[string]string{"invite": link})
	if err != nil {
		t.Fatal(err)
	}
	answer := teamTestAnswerOf(t)(first.Team().AcceptInvite(string(requestJson)))
	if answer["ok"] != true || answer["invite_kept"] != true {
		t.Fatalf("the acceptance: %v", answer)
	}
	personal.close(t, first)
	kept := func() bool {
		t.Helper()
		value, err := base64.StdEncoding.DecodeString(personal.keyStore.GetSecret(sidecarTeamJoinsItemName).ValueBase64)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(value), clientOnly)
	}
	if !kept() {
		t.Fatal("the invite is not in the app's key store")
	}

	// the Team's Sidecar, with the app's one key store, whose device has asked nobody yet
	teamServer := newTeamTestServer()
	core := &testTeamCore{network: teamTestConnectId(t, credentialTestOtherNetworkId), networkKnown: true, joined: &sidecar.SidecarJoinState{}}
	_, teamApi := newTestApi(t, teamServer)
	teamApi.SetByJwt(teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestOtherMemberId))
	team := newTestTeam(t, core)
	team.owner = &Sidecar{}
	team.owner.SetTeamJoinStore(personal.keyStore)
	team.SetApi(teamApi)
	source := &sidecarTeamCoreSource{api: teamApi, team: team, settings: defaultSidecarTeamSourceSettings()}
	look := func() []string {
		t.Helper()
		before := len(core.taken())
		if _, err := source.askDevice(t.Context()); err != nil {
			t.Fatal(err)
		}
		return core.taken()[before:]
	}
	asked := []string{"ask " + teamTestOtherMemberId}

	core.askErr = errors.New("the network is gone")
	if calls := look(); !slices.Equal(calls, asked) || !kept() {
		t.Fatalf("an asking that failed did %q and kept the invite: %t", calls, kept())
	}
	core.askErr = nil
	if calls := look(); !slices.Equal(calls, asked) {
		t.Fatalf("the device did %q", calls)
	}
	if status := personal.keyStore.GetSecret(sidecarTeamJoinsItemName).Status; status != SidecarSecretAbsent {
		t.Errorf("the invite is still kept once the device asked: %d", status)
	}
	if calls := look(); len(calls) != 0 {
		t.Errorf("a device with no invite did %q", calls)
	}
	for _, request := range append(server.seen(), teamServer.seen()...) {
		if strings.Contains(request.body, clientOnly) || strings.Contains(request.rawQuery, clientOnly) {
			t.Error("the link's client-only part was sent")
		}
	}
}

// A device that waits already, or is in, asks nobody again by a kept invite, and one to another team than this device's
// is dropped.
func TestAKeptInviteIsAskedByOnceAndByItsTeamAlone(t *testing.T) {
	link := testTeamInviteLink(t, teamTestSidecarId(t, teamTestInviteId))
	networkId := teamTestConnectId(t, credentialTestNetworkId)
	for name, trial := range map[string]struct {
		joined *sidecar.SidecarJoinState
		askErr error
		calls  []string
		kept   bool
	}{
		"waits":        {joined: &sidecar.SidecarJoinState{Waits: true}, calls: []string{}, kept: true},
		"is in":        {joined: &sidecar.SidecarJoinState{LetIn: true}, calls: []string{}, kept: true},
		"another team": {joined: &sidecar.SidecarJoinState{}, askErr: sidecar.ErrSidecarAnchorMismatch, calls: []string{"ask " + teamTestMemberId}},
	} {
		core := &testTeamCore{network: networkId, networkKnown: true, joined: trial.joined, askErr: trial.askErr}
		team, api, _ := newTestTeamWithApi(t, newTeamTestServer(), core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
		team.owner = &Sidecar{}
		team.owner.SetTeamJoinStore(newTestSidecarKeyStore())
		if err := team.owner.teamJoins().keep(networkId, credentialTestUserId, link); err != nil {
			t.Fatal(err)
		}
		source := &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
		if _, err := source.askDevice(t.Context()); err != nil {
			t.Fatal(err)
		}
		if calls := core.taken(); !slices.Equal(calls, trial.calls) {
			t.Errorf("%s: the device did %q", name, calls)
		}
		if invite, err := team.owner.teamJoins().inviteOf(networkId, credentialTestUserId); err != nil || (invite == link) != trial.kept {
			t.Errorf("%s: the invite is kept: %t, %v", name, invite != "", err)
		}
	}
}

// A device that is paired in another Team while its answer is on the way.
type testTeamCoreThatMoves struct {
	*testTeamCore
	to connect.Id
}

func (self *testTeamCoreThatMoves) move() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.network = self.to
}

func (self *testTeamCoreThatMoves) askToJoin(ctx context.Context, link string, memberId sidecar.Id) error {
	defer self.move()
	return self.testTeamCore.askToJoin(ctx, link, memberId)
}

func (self *testTeamCoreThatMoves) deviceAdmission(ctx context.Context) (*sidecarTeamOwnAdmission, error) {
	defer self.move()
	return self.testTeamCore.deviceAdmission(ctx)
}

// What the device was told of one Team says nothing of the Team it is paired in by the time the answer is here: that
// one's link still waits for its device.
func TestAnAnswerOfTheTeamBeforeLeavesTheNextTeamsInvite(t *testing.T) {
	networkId, nextNetworkId := teamTestConnectId(t, credentialTestNetworkId), teamTestConnectId(t, credentialTestOtherNetworkId)
	link, nextLink := testTeamInviteLink(t, teamTestSidecarId(t, teamTestInviteId)), testTeamInviteLink(t, sidecar.NewId())
	for name, trial := range map[string]struct {
		askErr error
		look   func(team *SidecarTeam, source *sidecarTeamCoreSource) error
	}{
		"it is in": {look: func(team *SidecarTeam, source *sidecarTeamCoreSource) error {
			_, err := team.DeviceAdmission()
			return err
		}},
		"it asked": {look: func(team *SidecarTeam, source *sidecarTeamCoreSource) error {
			return source.ask(t.Context(), link)
		}},
		"its link is of another team": {askErr: sidecar.ErrSidecarAnchorMismatch, look: func(team *SidecarTeam, source *sidecarTeamCoreSource) error {
			_, err := source.askDevice(t.Context())
			return err
		}},
	} {
		core := &testTeamCoreThatMoves{to: nextNetworkId, testTeamCore: &testTeamCore{
			network: networkId, networkKnown: true, joined: &sidecar.SidecarJoinState{}, askErr: trial.askErr,
			admission: &sidecarTeamOwnAdmission{Admitted: true},
		}}
		team, api, _ := newTestTeamWithApi(t, newTeamTestServer(), core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
		team.owner = &Sidecar{}
		team.owner.SetTeamJoinStore(newTestSidecarKeyStore())
		joins := team.owner.teamJoins()
		if err := errors.Join(joins.keep(networkId, credentialTestUserId, link), joins.keep(nextNetworkId, credentialTestUserId, nextLink)); err != nil {
			t.Fatal(err)
		}
		if err := trial.look(team, &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if own, _ := core.networkId(); own != nextNetworkId {
			t.Fatalf("%s: the device did not move", name)
		}
		if invite, err := joins.inviteOf(nextNetworkId, credentialTestUserId); err != nil || invite != nextLink {
			t.Errorf("%s: the next Team's link went: %v", name, err)
		}
	}
}

// The accepted invites are the newest of each network, no more than the settings allow and none older; a store that
// cannot answer is an error, never no invite, and a record nobody can read is no invite.
func TestAcceptedInvitesAreKeptNoLongerThanNeeded(t *testing.T) {
	keyStore := newTestSidecarKeyStore()
	now := teamTestNow
	joins := newSidecarTeamJoins(newSidecarKeyStoreAdapter(keyStore), &sidecarTeamJoinsSettings{KeepTime: 30 * 24 * time.Hour, MaxCount: 2})
	joins.now = func() time.Time { return now }
	networkIds := []connect.Id{connect.NewId(), connect.NewId(), connect.NewId()}
	expect := func(what string, wants ...string) {
		t.Helper()
		for i, want := range wants {
			if invite, err := joins.inviteOf(networkIds[i], credentialTestUserId); err != nil || invite != want {
				t.Errorf("%s: network %d holds %q, not %q: %v", what, i, invite, want, err)
			}
		}
	}
	keep := func(i int, invite string) {
		t.Helper()
		if err := joins.keep(networkIds[i], credentialTestUserId, invite); err != nil {
			t.Fatal(err)
		}
	}
	expect("nothing accepted", "", "", "")
	keep(0, "first")
	keep(0, "again")
	keep(1, "second")
	expect("one a network", "again", "second", "")
	now = now.Add(24 * time.Hour)
	keep(2, "third")
	expect("the newest two", "", "second", "third")
	now = now.Add(29*24*time.Hour + time.Minute)
	expect("the older one's time is over", "", "", "third")
	if err := joins.erase(networkIds[2], credentialTestUserId); err != nil {
		t.Fatal(err)
	}
	if status := keyStore.GetSecret(sidecarTeamJoinsItemName).Status; status != SidecarSecretAbsent {
		t.Errorf("an empty record stays: %d", status)
	}

	for mode, want := range map[string]error{testKeyStoreLocked: sidecar.ErrSidecarStoreLocked, testKeyStoreFailed: sidecar.ErrSidecarStoreFailed} {
		keyStore.setMode(mode)
		if _, err := joins.inviteOf(networkIds[0], credentialTestUserId); !errors.Is(err, want) {
			t.Errorf("a store that is %s: %v", mode, err)
		}
		if err := joins.keep(networkIds[0], credentialTestUserId, "lost"); !errors.Is(err, want) {
			t.Errorf("a store that is %s kept one: %v", mode, err)
		}
	}
	keyStore.setMode("")
	keyStore.replace(sidecarTeamJoinsItemName, base64.StdEncoding.EncodeToString([]byte("not a record")))
	expect("an unreadable record", "")
	keep(0, "after")
	expect("a new record", "after")
}

// Two people who use one app each hold their own link to the same Team, and neither's device asks by the other's,
// which api would refuse it for. A sign-in that names nobody takes whichever is there.
func TestAcceptedInvitesAreTheirPersonsAlone(t *testing.T) {
	const otherUserId = "00000000-0000-0000-0000-00000000b002"
	joins := newSidecarTeamJoins(newSidecarKeyStoreAdapter(newTestSidecarKeyStore()), defaultSidecarTeamJoinsSettings())
	networkId := connect.NewId()
	expect := func(what string, wants map[string]string) {
		t.Helper()
		for userId, want := range wants {
			if invite, err := joins.inviteOf(networkId, userId); err != nil || invite != want {
				t.Errorf("%s: %q holds %q, not %q: %v", what, userId, invite, want, err)
			}
		}
	}
	if err := joins.keep(networkId, credentialTestUserId, "hers"); err != nil {
		t.Fatal(err)
	}
	expect("one accepted", map[string]string{credentialTestUserId: "hers", otherUserId: "", "": "hers"})
	if err := joins.keep(networkId, otherUserId, "his"); err != nil {
		t.Fatal(err)
	}
	expect("both accepted", map[string]string{credentialTestUserId: "hers", otherUserId: "his"})
	if err := joins.erase(networkId, credentialTestUserId); err != nil {
		t.Fatal(err)
	}
	expect("hers joined", map[string]string{credentialTestUserId: "", otherUserId: "his"})
}

// An app over a daemon gives its own store: the invite the person accepted stays there through a pairing the daemon
// refuses and one it takes, which never carries it, and goes once the device is in.
func TestARemoteSidecarKeepsTheAcceptedInviteUntilItsDeviceIsIn(t *testing.T) {
	link := testTeamInviteLink(t, teamTestSidecarId(t, teamTestInviteId))
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	device := newTestBoundRemoteDeviceApi(t, daemon)
	networkId, ok := credentialNetworkId(device.deviceToken)
	if !ok {
		t.Fatal("the device's token names no network")
	}
	// the child is of the device's own network, so the daemon pairs in that one
	daemon.networkId = sidecar.Id(networkId)
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	if remote.teamJoins() != nil {
		t.Fatal("a remote Sidecar keeps invites with no store")
	}
	keyStore := newTestSidecarKeyStore()
	remote.SetTeamJoinStore(keyStore)
	// the person accepted one to another Team too, whose device isn't there yet
	otherNetworkId := teamTestConnectId(t, credentialTestOtherNetworkId)
	otherLink := testTeamInviteLink(t, sidecar.NewId())
	if err := errors.Join(remote.teamJoins().keep(networkId, credentialTestUserId, link),
		remote.teamJoins().keep(otherNetworkId, credentialTestUserId, otherLink)); err != nil {
		t.Fatal(err)
	}
	pairings := func() []string {
		sent := []string{}
		for _, request := range daemon.seen() {
			if request.Method == sidecar.DaemonMethodPair {
				sent = append(sent, string(request.Params))
			}
		}
		return sent
	}
	answer := func(answer func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool)) {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		daemon.answer = answer
	}
	refuse := func(messageOf func(request testRemoteDaemonRequest) string) {
		answer(func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
			if request.Method != sidecar.DaemonMethodPair {
				return nil, nil, false
			}
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: messageOf(request)}, true
		})
	}
	// a daemon's own words come through
	refuse(func(testRemoteDaemonRequest) string { return "no pairing now" })
	var refused *sidecarControlError
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); !errors.As(err, &refused) || refused.Message != "no pairing now" {
		t.Fatalf("a refused pairing: %v", err)
	}
	// but not where they repeat what it was given, which the invite is none of, as pairings() is held to below
	refuse(func(request testRemoteDaemonRequest) string {
		params := &sidecar.DaemonPairParams{}
		if err := json.Unmarshal(request.Params, params); err != nil || params.ChildJwt == "" {
			t.Errorf("the pairing is asked by no token: %v", err)
		}
		return "no pairing by " + params.ChildJwt
	})
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); !errors.Is(err, errSidecarRemotePairRefused) {
		t.Fatalf("a refusal repeating the token: %v", err)
	}
	if invite, err := remote.teamJoins().inviteOf(networkId, credentialTestUserId); err != nil || invite != link {
		t.Fatalf("a refused pairing lost the invite: %v", err)
	}
	answer(nil)
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); err != nil {
		t.Fatal(err)
	}
	_, clientOnly, _ := strings.Cut(link, "#")
	if sent := pairings(); len(sent) != 3 || strings.Contains(strings.Join(sent, ""), clientOnly) {
		t.Errorf("%d pairings, and one of them may carry the invite", len(sent))
	}
	if invite, err := remote.teamJoins().inviteOf(networkId, credentialTestUserId); err != nil || invite != link {
		t.Fatalf("a pairing lost the invite its device asks by: %v", err)
	}

	// The daemon's new device waits, and the app shows its number, asked of the network it paired in.
	number := strings.Repeat("7", 60)
	answer(func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodLoginAdmission {
			return nil, nil, false
		}
		params := &sidecarControlLoginAdmissionParams{}
		if err := json.Unmarshal(request.Params, params); err != nil || params.NetworkId == nil || sidecar.Id(params.NetworkId.id) != daemon.networkId {
			t.Errorf("the app asks of %s: %v", request.Params, err)
		}
		return map[string]any{"network_id": daemon.networkId.String(), "waiting": true, "safety_number": number}, nil, true
	})
	shown := teamTestAnswerOf(t)(remote.Team().DeviceAdmission())
	if shown["ok"] != true || shown["waiting"] != true || shown["admitted"] != false || shown["safety_number"] != number {
		t.Errorf("the waiting device reads %v", shown)
	}
	if invite, err := remote.teamJoins().inviteOf(networkId, credentialTestUserId); err != nil || invite != link {
		t.Errorf("a waiting device's link is gone: %v", err)
	}
	// an Admin lets it in, and it waits for its own person's approval, by the same number
	answer(func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodLoginAdmission {
			return nil, nil, false
		}
		return map[string]any{"network_id": daemon.networkId.String(), "admitted": true, "approve_safety_number": number}, nil, true
	})
	shown = teamTestAnswerOf(t)(remote.Team().DeviceAdmission())
	if shown["ok"] != true || shown["waiting"] != false || shown["admitted"] != true || shown["approve_safety_number"] != number || shown["safety_number"] != nil {
		t.Errorf("the device an Admin let in reads %v", shown)
	}
	if invite, err := remote.teamJoins().inviteOf(networkId, credentialTestUserId); err != nil || invite != "" {
		t.Errorf("the link of a device that is in is still kept: %v", err)
	}
	// the other Team's device isn't in yet, and with the last link the item goes
	if invite, err := remote.teamJoins().inviteOf(otherNetworkId, credentialTestUserId); err != nil || invite != otherLink {
		t.Errorf("the link to another Team went too: %v", err)
	}
	if err := remote.teamJoins().erase(otherNetworkId, credentialTestUserId); err != nil {
		t.Fatal(err)
	}
	if status := keyStore.GetSecret(sidecarTeamJoinsItemName).Status; status != SidecarSecretAbsent {
		t.Errorf("a store with no link keeps its item: %d", status)
	}
}

// The daemon's admission method and its bodies are ur's.
func TestSidecarTeamRemoteAdmissionMatchesUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_login_admission.go"))
	if !strings.Contains(cli["urMethodLoginAdmission"], strconv.Quote(sidecarControlMethodLoginAdmission)) {
		t.Errorf("ur's method is %s", cli["urMethodLoginAdmission"])
	}
	for declaration, fields := range map[string][]string{
		"urLoginAdmissionParams": {`json:"network_id,omitempty"`},
		"urLoginAdmissionReply": {`json:"admitted,omitempty"`, `json:"waiting,omitempty"`, `json:"safety_number,omitempty"`,
			`json:"approve_safety_number,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(cli[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}
