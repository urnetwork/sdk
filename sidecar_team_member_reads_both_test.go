//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The Team reads bound to one member, on both backends over one core, and against a daemon whose head a test moves: the
// people page with its signed roles, the Owner check, and the settings view State keeps.

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Team reads as ur daemon serves them.
func testTeamReadMethods() []*sidecar.DaemonMethod {
	return []*sidecar.DaemonMethod{
		sidecar.DaemonTeamReadScopeMethod(), sidecar.DaemonTeamReadRolesMethod(), sidecar.DaemonTeamReadWaitMethod(),
	}
}

// Reads a page until no lock another call held at that instant refused it.
func testTeamMembersSettled(t *testing.T, team *SidecarTeam, api *Api, memberId string) *sidecarTeamMembersAnswer {
	t.Helper()
	for attempt := 1; ; attempt += 1 {
		encoded, err := team.MembersForMemberWithApi(api, memberId, "")
		answer := &sidecarTeamMembersAnswer{}
		if err != nil || json.Unmarshal([]byte(encoded), answer) != nil {
			t.Fatalf("the page was %q, %v", encoded, err)
		}
		if answer.Code != sidecarTeamCodeSessionChanged && answer.Code != sidecarTeamCodeUnavailable || attempt == testTeamEnrolledReadAttempts {
			return answer
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
}

// Whether the member is the signed Owner, asked until a busy lock is no longer the reason it is not.
func testTeamOwnerSettled(team *SidecarTeam, api *Api, networkId string, memberId string) bool {
	for range testTeamEnrolledReadAttempts {
		if team.IsOwnerForMemberWithApi(api, networkId, memberId) {
			return true
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
	return false
}

func TestSidecarTeamPeopleAndOwnerAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, testTeamReadMethods())
	networkId, memberId := world.owner.wire.networkId.String(), world.owner.memberId.String()
	world.api.setHttpGetRaw(func(_ context.Context, _ string, token string) ([]byte, error) {
		if token != world.jwt {
			t.Error("the page carried another credential")
		}
		return []byte(`{"members":[{"member_id":"` + memberId + `","role":"member"},` +
			`{"member_id":"` + teamTestOtherMemberId + `","role":"admin"}],"more":true}`), nil
	})
	answers := map[string]*sidecarTeamMembersAnswer{}
	for name, view := range map[string]*Sidecar{"local": world.owner.local, "daemon": world.remote} {
		team := view.Team()
		answer := testTeamMembersSettled(t, team, world.api, memberId)
		if !answer.Ok || !answer.More || len(answer.Members) != 2 {
			t.Fatalf("%s: the page was %+v", name, answer)
		}
		own, unsigned := answer.Members[0], answer.Members[1]
		if !own.Me || !own.RoleSigned || own.Role != "owner" || own.ServerRole != "member" ||
			unsigned.Me || unsigned.RoleSigned || unsigned.Role != "admin" {
			t.Fatalf("%s: a role is not the signed one: %+v, %+v", name, own, unsigned)
		}
		answers[name] = answer
		if other := testTeamMembersSettled(t, team, world.api, sidecar.NewId().String()); other.Ok || other.Code != sidecarTeamCodeWrongMember {
			t.Errorf("%s: another member's page answered %+v", name, other)
		}
		if !testTeamOwnerSettled(team, world.api, networkId, memberId) {
			t.Errorf("%s: the signed Owner was not one", name)
		}
		if team.IsOwnerForMemberWithApi(world.api, sidecar.NewId().String(), memberId) ||
			team.IsOwnerForMemberWithApi(world.api, networkId, sidecar.NewId().String()) ||
			team.IsOwnerForMemberWithApi(nil, networkId, memberId) {
			t.Errorf("%s: owner standing crossed a sign-in, network or member", name)
		}
	}
	if !reflect.DeepEqual(answers["local"], answers["daemon"]) {
		t.Fatalf("the pages differ: %+v, %+v", answers["local"], answers["daemon"])
	}
}

// The settings, which only a standing head may show, are in State over a daemon as they are here.
func TestSidecarTeamSettingsAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, testTeamReadMethods())
	world.api.networkRenewer = nil
	world.api.setHttpGetRaw(testTeamSettingsRoutes(nil))
	states := map[string]*sidecarTeamState{}
	for name, view := range map[string]*Sidecar{"local": world.owner.local, "daemon": world.remote} {
		states[name] = testTeamSettingsSettled(t, newTeamReadFixture(t, view, world.api))
	}
	local, daemon := states["local"], states["daemon"]
	if !reflect.DeepEqual(local.Seats, daemon.Seats) || !reflect.DeepEqual(local.Idp, daemon.Idp) ||
		!reflect.DeepEqual(local.Scim, daemon.Scim) || !reflect.DeepEqual(local.Domains, daemon.Domains) {
		t.Fatalf("the settings differ: %+v, %+v", local, daemon)
	}
}

// The Team routes a settings refresh reads, counting the settings' own.
func testTeamSettingsRoutes(settings *atomic.Int32) func(context.Context, string, string) ([]byte, error) {
	return func(_ context.Context, url string, _ string) ([]byte, error) {
		switch strings.TrimPrefix(url, teamMemberTestApiUrl) {
		case "/network/team-settings":
			if settings != nil {
				settings.Add(1)
			}
			return []byte(teamTestSettingsBody), nil
		case "/network/usage?count=1":
			return []byte(`{"limits":{"tier":"team"}}`), nil
		default:
			return []byte("{}"), nil
		}
	}
}

// Refreshes until the state holds the settings.
func testTeamSettingsSettled(t *testing.T, team *SidecarTeam) *sidecarTeamState {
	t.Helper()
	for range testTeamEnrolledReadAttempts {
		if state := teamTestRead(t, team); state.Seats != nil {
			return state
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
	t.Fatal("no verified settings read")
	return nil
}

// A daemon's head, moved by the test: what the three reads answer.
type testTeamHead struct {
	stateLock sync.Mutex
	pin       teamDaemonReadPin
	moved     chan struct{}
	// one value for each wait that began, and one for each its session ended
	waiting chan struct{}
	ended   chan struct{}
}

func newTestTeamHead() *testTeamHead {
	return &testTeamHead{
		pin:   teamDaemonReadPin{Role: bridge.MemberRole_MEMBER_ROLE_OWNER, Chain: strings.Repeat("a", 64)},
		moved: make(chan struct{}), waiting: make(chan struct{}, 64), ended: make(chan struct{}, 64),
	}
}

func (self *testTeamHead) now() (teamDaemonReadPin, chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pin, self.moved
}

func (self *testTeamHead) move(role bridge.MemberRole, letter string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pin = teamDaemonReadPin{Role: role, Chain: strings.Repeat(letter, 64)}
	close(self.moved)
	self.moved = make(chan struct{})
}

func (self *testTeamHead) scopeMethod() *sidecar.DaemonMethod {
	return &sidecar.DaemonMethod{Name: sidecarControlMethodTeamReadScope, Network: true,
		Handler: func(context.Context, *sidecar.DaemonCall) (any, error) {
			pin, _ := self.now()
			return pin, nil
		}}
}

func (self *testTeamHead) waitMethod() *sidecar.DaemonMethod {
	return &sidecar.DaemonMethod{Name: sidecarControlMethodTeamReadWait, Network: true,
		Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			params := &teamDaemonReadWaitParams{}
			if err := json.Unmarshal(call.Params, params); err != nil {
				return nil, err
			}
			pin, moved := self.now()
			if params.WaitMs == 0 || params.Chain != pin.Chain {
				return pin, nil
			}
			self.waiting <- struct{}{}
			select {
			case <-moved:
				pin, _ = self.now()
				return pin, nil
			case <-call.SessionDone:
				self.ended <- struct{}{}
				return nil, sidecar.ErrMemberTeamScopeRefused
			}
		}}
}

// A page read across a moved head is not published, and one a daemon too old to serve is refused with the id a screen
// shows. No page is asked for where the head already moved.
func TestSidecarTeamPeopleRefuseAMovedOrOlderDaemon(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	head := newTestTeamHead()
	world := newTestMemberReviewBothWorld(t, ctx, []*sidecar.DaemonMethod{head.scopeMethod()})
	memberId := world.owner.memberId.String()
	page := []byte(`{"members":[{"member_id":"` + memberId + `","role":"owner"}]}`)
	gets := 0
	world.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		gets += 1
		return page, nil
	})
	team := world.remote.Team()
	if answer := testTeamMembersSettled(t, team, world.api, memberId); answer.Ok || answer.Code != SidecarErrorUnsupported || gets == 0 {
		t.Fatalf("a daemon with no signed roles answered %+v after %d reads", answer, gets)
	}
	if !testTeamOwnerSettled(team, world.api, world.owner.wire.networkId.String(), memberId) {
		t.Fatal("the Owner check needs only the member's own role")
	}
	world.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		head.move(bridge.MemberRole_MEMBER_ROLE_OWNER, "b")
		return page, nil
	})
	encoded, err := team.MembersForMemberWithApi(world.api, memberId, "")
	answer := &sidecarTeamMembersAnswer{}
	if err != nil || json.Unmarshal([]byte(encoded), answer) != nil || answer.Ok || answer.Members != nil {
		t.Fatalf("a page read across a moved head was published: %q, %v", encoded, err)
	}
	head.move(bridge.MemberRole_MEMBER_ROLE_ADMIN, "c")
	if team.IsOwnerForMemberWithApi(world.api, world.owner.wire.networkId.String(), memberId) {
		t.Fatal("an Admin was the Owner")
	}

	older := newTestMemberReviewBothWorld(t, ctx, nil)
	older.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		t.Error("a daemon that attests no member let a page be read")
		return page, nil
	})
	if answer := testTeamMembersSettled(t, older.remote.Team(), older.api, older.owner.memberId.String()); answer.Ok || answer.Code != SidecarErrorUnsupported {
		t.Fatalf("an older daemon answered %+v", answer)
	}
	if older.remote.Team().IsOwnerForMemberWithApi(older.api, older.owner.wire.networkId.String(), older.owner.memberId.String()) {
		t.Fatal("an older daemon attested an Owner")
	}
}

// The settings State keeps over a daemon go as soon as the daemon says its head moved, before any other read, and the
// next read is held to the new role. Another Api ends the watch.
func TestSidecarTeamSettingsLeaveWithTheDaemonsHead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	head := newTestTeamHead()
	world := newTestMemberReviewBothWorld(t, ctx, []*sidecar.DaemonMethod{head.scopeMethod(), head.waitMethod()})
	world.api.networkRenewer = nil
	settings := &atomic.Int32{}
	world.api.setHttpGetRaw(testTeamSettingsRoutes(settings))
	team := newTeamReadFixture(t, world.remote, world.api)
	testTeamSettingsSettled(t, team)
	<-head.waiting
	// SetApi asked for a read, which this team without a reader leaves
	select {
	case <-team.wake:
	default:
	}
	reads := settings.Load()
	head.move(bridge.MemberRole_MEMBER_ROLE_MEMBER, "b")
	<-team.wake
	encoded, err := team.State()
	state := &sidecarTeamState{}
	if err != nil || json.Unmarshal([]byte(encoded), state) != nil {
		t.Fatalf("the state was %q, %v", encoded, err)
	}
	if left := teamTestUnavailable(state, sidecarTeamPartSettings); state.Seats != nil || state.Idp != nil || state.Scim != nil ||
		strings.Contains(encoded, "dns-proof") || left == nil || left.Code != sidecarTeamCodeSessionChanged || settings.Load() != reads {
		t.Fatalf("settings outlived the head they were read at: %s", encoded)
	}
	for range testTeamEnrolledReadAttempts {
		left := teamTestUnavailable(teamTestRead(t, team), sidecarTeamPartSettings)
		if left == nil {
			t.Fatal("a member read the settings")
		}
		if left.Code == sidecarTeamCodeRole {
			break
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
	if settings.Load() != reads {
		t.Fatal("a member's read reached the settings route")
	}

	head.move(bridge.MemberRole_MEMBER_ROLE_OWNER, "c")
	for len(head.waiting) != 0 {
		<-head.waiting
	}
	for len(head.ended) != 0 {
		<-head.ended
	}
	testTeamSettingsSettled(t, team)
	<-head.waiting
	team.SetApi(nil)
	<-head.ended
}
