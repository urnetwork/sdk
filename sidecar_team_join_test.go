//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A synthetic invite link, whole, and the fragment its client-only part holds.
func testTeamInviteLink(t *testing.T, inviteId sidecar.Id) (string, *sidecar.MemberInviteFragment) {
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
	return link, fragment
}

// A person joins a Team with this app: the invite its Team() accepted waits in the app's key store through a stop of
// the app and a binding api refuses, the Team's own Sidecar joins by it at its first enrollment, and it is then gone.
func TestAnAcceptedInviteJoinsTheTeamsFirstDevice(t *testing.T) {
	inviteId := teamTestSidecarId(t, teamTestInviteId)
	link, fragment := testTeamInviteLink(t, inviteId)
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
	kept := func() string {
		value, _ := base64.StdEncoding.DecodeString(personal.keyStore.GetSecret(sidecarTeamJoinsItemName).ValueBase64)
		return string(value)
	}
	if !strings.Contains(kept(), clientOnly) {
		t.Fatal("the invite is not in the app's key store")
	}

	// the Team's Sidecar, its own state and the app's one key store
	refuseBind := true
	binds := make(chan *sidecar.SidecarInviteJoin, 4)
	var bound sidecar.SidecarIdentityBinding
	core := newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.path == "/network/remove-client" {
			return http.StatusOK, map[string]any{}
		}
		if request.path != "/sidecar/bind" {
			return http.StatusNotFound, map[string]string{"error": "not found"}
		}
		body := &struct {
			Binding    []byte                     `json:"binding"`
			InviteJoin *sidecar.SidecarInviteJoin `json:"invite_join"`
		}{}
		if err := json.Unmarshal(request.body, body); err != nil {
			t.Errorf("the binding: %v", err)
		}
		if strings.Contains(string(request.body), clientOnly) {
			t.Error("the link's client-only part was sent")
		}
		if refuseBind {
			refuseBind = false
			return http.StatusBadRequest, map[string]string{"error": "The invite's join is invalid."}
		}
		binding, err := sidecar.VerifySidecarIdentityBinding(body.Binding)
		if err != nil {
			t.Errorf("the binding: %v", err)
		} else {
			bound = *binding
		}
		binds <- body.InviteJoin
		return http.StatusOK, map[string]int64{"generation": 1}
	})
	coreServer := httptest.NewServer(core)
	t.Cleanup(coreServer.Close)
	claims := func(clientId string) gojwt.MapClaims {
		return gojwt.MapClaims{
			"network_id": credentialTestOtherNetworkId, "user_id": credentialTestUserId, "member_id": teamTestOtherMemberId,
			"client_id": clientId, "device_id": credentialTestDeviceId,
		}
	}
	childClientId := sidecar.NewId()
	childClaims := claims(childClientId.String())
	childClaims["admin_refused"], childClaims["strict_exp"] = true, true
	ctx, deviceApi := newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			return http.StatusOK, map[string]any{
				"by_client_jwt": credentialTestJwt(t, childClaims), "client_id": childClientId.String(),
				"admin_refused": true, "strict_exp": true,
			}
		case "/network/remove-client":
			return http.StatusOK, map[string]any{}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	}))
	deviceApi.SetByJwt(credentialTestJwt(t, claims(credentialTestClientId)))
	team := newTestSidecarWorld(t)
	team.keyStore = personal.keyStore
	second := openTestEnrollingSidecar(t, team, coreServer.URL)
	if _, err := second.enrollWithDeviceApi(ctx, deviceApi); err == nil || !strings.Contains(err.Error(), "/sidecar/bind refused: 400") {
		t.Fatalf("an enrollment api refused: %v", err)
	}
	if !strings.Contains(kept(), clientOnly) {
		t.Fatal("a refused enrollment lost the invite")
	}
	if _, err := second.enrollWithDeviceApi(ctx, deviceApi); err != nil {
		t.Fatal(err)
	}
	join := <-binds
	if join == nil || join.InviteId != inviteId {
		t.Fatalf("the device joined by %+v", join)
	}
	networkId, memberId := teamTestSidecarId(t, credentialTestOtherNetworkId), teamTestSidecarId(t, teamTestOtherMemberId)
	if err := sidecar.VerifyMemberInviteJoin(fragment, &sidecar.MemberInviteJoin{
		NetworkId: networkId, InviteId: inviteId, SidecarId: bound.SidecarId, IdentityPublicKey: bound.IdentityPublicKey, MemberId: memberId,
	}, join.Mac); err != nil {
		t.Errorf("the join: %v", err)
	}
	if status := personal.keyStore.GetSecret(sidecarTeamJoinsItemName).Status; status != SidecarSecretAbsent {
		t.Errorf("the invite is still kept after the enrollment: %d", status)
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

// Two people who use one app each hold their own link to the same Team, and neither's device joins by the other's,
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

// An app over a daemon gives its own store: the daemon's pairing carries the invite the person accepted, which stays
// for a pairing the daemon refuses and goes with the one it takes.
func TestARemoteSidecarPairsWithTheAcceptedInvite(t *testing.T) {
	link, _ := testTeamInviteLink(t, teamTestSidecarId(t, teamTestInviteId))
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	if remote.teamJoins() != nil {
		t.Fatal("a remote Sidecar keeps invites with no store")
	}
	keyStore := newTestSidecarKeyStore()
	remote.SetTeamJoinStore(keyStore)
	networkId, ok := credentialNetworkId(device.deviceToken)
	if !ok {
		t.Fatal("the device's token names no network")
	}
	if err := remote.teamJoins().keep(networkId, credentialTestUserId, link); err != nil {
		t.Fatal(err)
	}
	invites := func() []string {
		sent := []string{}
		for _, request := range daemon.seen() {
			if request.Method == sidecar.DaemonMethodPair {
				params := &sidecar.DaemonPairParams{}
				if err := json.Unmarshal(request.Params, params); err != nil {
					t.Fatal(err)
				}
				sent = append(sent, params.Invite)
			}
		}
		return sent
	}
	answer := func(answer func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool)) {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		daemon.answer = answer
	}
	answer(func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodPair {
			return nil, nil, false
		}
		return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no pairing by " + link}, true
	})
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); !errors.Is(err, errSidecarRemotePairRefused) {
		t.Fatalf("a refusal repeating the invite: %v", err)
	}
	if invite, err := remote.teamJoins().inviteOf(networkId, credentialTestUserId); err != nil || invite != link {
		t.Fatalf("a refused pairing lost the invite: %v", err)
	}
	answer(nil)
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); err != nil {
		t.Fatal(err)
	}
	if sent := invites(); len(sent) != 2 || sent[0] != link || sent[1] != link {
		t.Errorf("the pairings carried %d invites", len(sent))
	}
	if status := keyStore.GetSecret(sidecarTeamJoinsItemName).Status; status != SidecarSecretAbsent {
		t.Errorf("the invite is still kept after the pairing: %d", status)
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
	// the link an app that stopped right after the pairing would have left, to the team the daemon is in
	if err := remote.teamJoins().keep(connect.Id(daemon.networkId), credentialTestUserId, link); err != nil {
		t.Fatal(err)
	}
	shown := teamTestAnswerOf(t)(remote.Team().DeviceAdmission())
	if shown["ok"] != true || shown["waiting"] != true || shown["admitted"] != false || shown["safety_number"] != number {
		t.Errorf("the waiting device reads %v", shown)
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
	if status := keyStore.GetSecret(sidecarTeamJoinsItemName).Status; status != SidecarSecretAbsent {
		t.Errorf("a paired device's link is still kept: %d", status)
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
		"urLoginAdmissionReply":  {`json:"admitted,omitempty"`, `json:"waiting,omitempty"`, `json:"safety_number,omitempty"`,
			`json:"approve_safety_number,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(cli[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}
