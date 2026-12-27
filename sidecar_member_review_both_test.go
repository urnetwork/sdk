//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// A member's reviews opened through both backends over one core: an app attached to ur daemon shows what an app with
// its own core shows, and refuses alike.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The daemon's reviews, with pid ancestry left to the core's own tests: a test binary may itself run under a harness.
func testMemberReviewMethods() []*sidecar.DaemonMethod {
	return sidecar.MemberReviewDaemonMethods(&sidecar.MemberReviewDaemonArgs{
		UnderHarness: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
	})
}

// One enrolled member's core with a remote-mode Sidecar on a daemon that hosts it, both under the member's sign-in.
type testMemberReviewBothWorld struct {
	owner   *testTeamEnrolledOwner
	remote  *Sidecar
	backend *sidecarRemoteBackend
	api     *Api
	jwt     string
}

func newTestMemberReviewBothWorld(t *testing.T, ctx context.Context, methods []*sidecar.DaemonMethod) *testMemberReviewBothWorld {
	t.Helper()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, ctx, nil)
	remote, backend := newTestDaemonPair(t, owner.local.Core(), methods)
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	return &testMemberReviewBothWorld{owner: owner, remote: remote, backend: backend, api: api, jwt: jwt}
}

// Ends the app's control session, as a daemon that restarted does.
func (self *testMemberReviewBothWorld) endSession() {
	self.backend.callLock.Lock()
	defer self.backend.callLock.Unlock()
	if self.backend.channel != nil {
		self.backend.channel.close()
		self.backend.channel = nil
	}
}

// Runs act until the sign-in and the member's configuration hold still through it.
func testUntilSettled(t *testing.T, ctx context.Context, unsettled []error, act func() error) {
	t.Helper()
	for {
		err := act()
		if err == nil {
			return
		}
		again := false
		for _, each := range unsettled {
			again = again || errors.Is(err, each)
		}
		if !again || ctx.Err() != nil {
			t.Fatal(err)
		}
		runtime.Gosched()
	}
}

func TestSidecarPendingApprovalsAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, testMemberReviewMethods())
	networkId, memberId := world.owner.wire.networkId.String(), world.owner.memberId.String()
	var opened *SidecarPendingApprovalsReview
	bodyKVs := map[string]string{}
	for name, view := range map[string]*Sidecar{"local": world.owner.local, "daemon": world.remote} {
		testUntilSettled(t, ctx, []error{errSidecarPendingApprovalsChanged, errSidecarPendingApprovalsUnavailable}, func() error {
			review, err := view.GetPendingForMemberWithApi(world.api, networkId, memberId)
			if err != nil {
				return err
			}
			if view == world.remote {
				opened = review
			}
			bodyKVs[name], err = review.Json()
			return err
		})
		if other, err := view.GetPendingForMemberWithApi(world.api, networkId, sidecar.NewId().String()); other != nil || err == nil {
			t.Errorf("%s opened a review for another member", name)
		}
	}
	if bodyKVs["local"] == "" || bodyKVs["local"] != bodyKVs["daemon"] {
		t.Fatalf("the reviews differ:\nlocal  %s\ndaemon %s", bodyKVs["local"], bodyKVs["daemon"])
	}
	world.api.SetByJwt(world.jwt)
	if body, err := opened.Json(); body != "" || !errors.Is(err, errSidecarPendingApprovalsChanged) {
		t.Fatalf("a review of an earlier sign-in: %q, %v", body, err)
	}
}

// A review ends with the control session it was opened on: the daemon holds it for that session alone.
func TestSidecarRemoteReviewEndsWithItsSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, testMemberReviewMethods())
	var review *SidecarPendingApprovalsReview
	testUntilSettled(t, ctx, []error{errSidecarPendingApprovalsChanged, errSidecarPendingApprovalsUnavailable}, func() error {
		opened, err := world.remote.GetPendingForMemberWithApi(world.api, world.owner.wire.networkId.String(), world.owner.memberId.String())
		review = opened
		return err
	})
	world.endSession()
	if body, err := review.Json(); body != "" || !errors.Is(err, errSidecarPendingApprovalsChanged) {
		t.Fatalf("a review whose session ended: %q, %v", body, err)
	}
}

// A daemon that does not serve the reviews answers the one id a screen shows for each of them.
func TestSidecarRemoteReviewsUnsupportedByAnOlderDaemon(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, nil)
	networkId, memberId := world.owner.wire.networkId.String(), world.owner.memberId.String()
	generation := world.owner.local.Core().Identity().Generation
	for name, open := range map[string]func() error{
		"pending approvals": func() error {
			_, err := world.remote.GetPendingForMemberWithApi(world.api, networkId, memberId)
			return err
		},
		"network disclosures": func() error {
			_, err := world.remote.OpenNetworkDisclosureReview(world.api, networkId, memberId, generation, "en")
			return err
		},
		"personal disclosures": func() error {
			_, err := world.remote.OpenPersonalDisclosureReview(world.api, networkId, memberId, generation, "en")
			return err
		},
		"other devices": func() error {
			_, err := world.remote.OpenOtherDeviceReader(world.api, networkId, memberId, world.owner.local.Core().Identity().SidecarId.String())
			return err
		},
		"automatic approvals": func() error {
			_, err := world.remote.ReviewAutoApprovalSettings(world.api, networkId, memberId, "ask", "en")
			return err
		},
	} {
		if err := open(); err == nil || err.Error() != SidecarErrorUnsupported {
			t.Errorf("%s from an older daemon: %v", name, err)
		}
	}
}

// An act with no answer is uncertain, one the daemon refused is that refusal, and one on a review whose session ended
// is never sent.
func TestSidecarRemoteReviewActOutcomes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	uncertain := errors.New("uncertain")
	answer := error(nil)
	acts := 0
	params := &sidecar.MemberReviewShownParams{}
	confirmed := false
	const method = sidecar.DaemonMethodMemberReviewPersonalDisclosureAck
	world := newTestMemberReviewBothWorld(t, ctx, []*sidecar.DaemonMethod{{Name: method, Network: true, Confirm: true,
		Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			acts += 1
			confirmed = call.Confirmed
			decoder := json.NewDecoder(bytes.NewReader(call.Params))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(params); err != nil {
				return nil, err
			}
			return struct{}{}, answer
		}}})
	core := world.owner.local.Core()
	signIn := captureSidecarDisclosureSignIn(world.remote, nil, world.api, core.Identity().NetworkId, world.owner.memberId)
	if signIn == nil {
		t.Fatal("the member's sign-in did not match the daemon's enrollment")
	}
	review := &sidecarRemoteReview{signIn: signIn, reviewId: sidecar.NewId(), epoch: world.backend.channelEpoch}
	shown := sidecar.ComputeDisclosureShown{Id: "inference:local", Version: 3, Locale: "en"}
	if err := review.actShown(ctx, method, shown, uncertain); err != nil {
		t.Fatal(err)
	}
	if !confirmed || params.Review != review.reviewId || params.Id != shown.Id || params.Version != shown.Version ||
		params.Revision == nil || *params.Revision != shown.Revision || params.Locale != shown.Locale {
		t.Fatalf("the act named %+v, confirmed %t", params, confirmed)
	}
	answer = sidecar.ErrDisclosureChanged
	if err := review.actShown(ctx, method, shown, uncertain); !errors.Is(err, sidecar.ErrDisclosureChanged) || errors.Is(err, uncertain) {
		t.Fatalf("a refused act: %v", err)
	}
	if err := review.act(ctx, "member.review.none", struct{}{}, nil, uncertain); !errors.Is(err, errSidecarRemoteNoMethod) || errors.Is(err, uncertain) {
		t.Fatalf("an act an older daemon does not serve: %v", err)
	}
	sent := acts
	world.backend.channel = &testLostChannel{sidecarControlChannel: world.backend.channel}
	if err := review.actShown(ctx, method, shown, uncertain); !errors.Is(err, uncertain) {
		t.Fatalf("an act whose answer was lost: %v", err)
	}
	if err := review.actShown(ctx, method, shown, uncertain); !errors.Is(err, sidecar.ErrMemberReviewChanged) || acts != sent {
		t.Fatalf("an act on a review whose session ended: %v, sent %d", err, acts-sent)
	}
}

// The automatic approvals over a daemon show exactly the view it answered, and the switch names that review alone. The
// core's own side, over a file service, is sidecar's TestMemberReviewDaemonAutoApprovals.
func TestSidecarRemoteAutoApprovalsSetWhatTheyShowed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	opened := &sidecar.MemberReviewAutoApprovalsReply{Review: sidecar.NewId(), View: sidecar.SafetyApprovalSettingsReviewView{
		SafetyApprovalSettings: sidecar.SafetyApprovalSettings{Preference: "ask", Acknowledged: true}, TargetMode: "auto",
	}}
	asked, set := &sidecar.MemberReviewOpenParams{}, &sidecar.MemberReviewParams{}
	confirmed, committed := false, true
	world := newTestMemberReviewBothWorld(t, ctx, []*sidecar.DaemonMethod{
		{Name: sidecar.DaemonMethodMemberReviewAutoApprovals, Network: true, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			return opened, json.Unmarshal(call.Params, asked)
		}},
		{Name: sidecar.DaemonMethodMemberReviewCurrent, Network: true, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			return struct{}{}, nil
		}},
		{Name: sidecar.DaemonMethodMemberReviewAutoApprovalsSet, Network: true, Confirm: true, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			confirmed = call.Confirmed
			return &sidecar.MemberReviewAutoApprovalsSetReply{Committed: committed}, json.Unmarshal(call.Params, set)
		}},
	})
	networkId, memberId := world.owner.wire.networkId.String(), world.owner.memberId.String()
	var review *SidecarAutoApprovalSettingsReview
	testUntilSettled(t, ctx, []error{errSidecarDisclosureSignInChanged, sidecar.ErrSafetyApprovalSettingsChanged}, func() (err error) {
		review, err = world.remote.ReviewAutoApprovalSettings(world.api, networkId, memberId, "auto", "fr")
		return err
	})
	if asked.Mode != "auto" || asked.Locale != "fr" || asked.MemberId != world.owner.memberId {
		t.Fatalf("the review asked %+v", asked)
	}
	want, err := json.Marshal(opened.View)
	if err != nil {
		t.Fatal(err)
	}
	shown := ""
	testUntilSettled(t, ctx, []error{errSidecarDisclosureSignInChanged}, func() error {
		if shown = review.GetSettingsJson(); shown == "" {
			return errSidecarDisclosureSignInChanged
		}
		return nil
	})
	requireJsonEqual(t, shown, string(want))
	if set.Review != (sidecar.Id{}) {
		t.Fatal("showing the review set it")
	}
	if err := world.remote.SetAutoApprovalSettingsIfCurrent(review); err != nil {
		t.Fatal(err)
	}
	if !confirmed || set.Review != opened.Review {
		t.Fatalf("the switch named %+v, confirmed %t", set, confirmed)
	}
}

// A session that fails under its call.
type testLostChannel struct {
	sidecarControlChannel
}

func (self *testLostChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return errors.New("the session was lost")
}

// The opening member's devices, what revoking one would do and the refusals answer alike, and a reader on a daemon ends
// with its session.
func TestSidecarOtherDevicesAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	world := newTestMemberReviewBothWorld(t, ctx, testMemberReviewMethods())
	settings := defaultSidecarApprovalsSettings()
	settings.OtherDeviceRemoteWatchInterval = testTeamEnrolledReadPause
	func() {
		world.remote.stateLock.Lock()
		defer world.remote.stateLock.Unlock()
		world.remote.approvalsSettings = settings
	}()
	identity := world.owner.local.Core().Identity()
	networkId, memberId, sidecarId := identity.NetworkId.String(), world.owner.memberId.String(), identity.SidecarId.String()
	unsettled := []error{errSidecarOtherDeviceUnavailable}
	type answer struct {
		Devices *SidecarDeviceList
		Plan    *SidecarRevokePlan
	}
	bodyKVs := map[string]string{}
	var opened *SidecarOtherDeviceReader
	for name, view := range map[string]*Sidecar{"local": world.owner.local, "daemon": world.remote} {
		testUntilSettled(t, ctx, unsettled, func() error {
			reader, err := view.OpenOtherDeviceReader(world.api, networkId, memberId, sidecarId)
			if err != nil {
				return err
			}
			t.Cleanup(reader.Close)
			if view == world.remote {
				opened = reader
			}
			if acting := reader.GetActingSidecarId(); acting == nil || acting.String() != sidecarId {
				t.Fatalf("%s named the acting device %v", name, acting)
			}
			inventory, err := reader.GetDevices()
			if err != nil {
				return err
			}
			read := &answer{}
			if read.Devices, err = inventory.GetDevices(); err != nil {
				return err
			}
			review, err := reader.PreviewRevokeDevice(inventory, reader.GetActingSidecarId(), SidecarRevokeLost, 0, 0)
			if err != nil {
				return err
			}
			if read.Plan, err = review.GetPlan(); err != nil {
				return err
			}
			if read.Plan.Code != SidecarCodeRevokeSelf {
				t.Fatalf("%s answered the acting device with %+v", name, read.Plan)
			}
			encoded, err := json.Marshal(read)
			bodyKVs[name] = string(encoded)
			return err
		})
		if reader, err := view.OpenOtherDeviceReader(world.api, networkId, memberId, sidecar.NewId().String()); reader != nil || !errors.Is(err, errSidecarOtherDeviceUnavailable) {
			t.Errorf("%s opened for another acting device: %v", name, err)
		}
	}
	if bodyKVs["local"] != bodyKVs["daemon"] {
		t.Fatalf("the devices differ:\nlocal  %s\ndaemon %s", bodyKVs["local"], bodyKVs["daemon"])
	}
	invalidated := make(chan struct{})
	sub := opened.AddInvalidationListener(testOtherDeviceInvalidation(func() { close(invalidated) }))
	defer sub.Close()
	world.endSession()
	select {
	case <-invalidated:
	case <-ctx.Done():
		t.Fatal("the reader outlived its session")
	}
}

// The devices replies this package reads are its own types, which a phone's build links: each names every field of the
// daemon's.
func TestSidecarReviewDevicesRepliesAreTheDaemons(t *testing.T) {
	id := func(first byte) sidecar.Id { return sidecar.Id{first} }
	list := &sidecar.MemberReviewDevicesListReply{Review: id(1), DaemonDevicesListReply: sidecar.DaemonDevicesListReply{
		Devices: []*sidecar.DaemonDevice{{SidecarId: id(2), Name: "laptop", This: true, ReadOnly: true, Ephemeral: true, CanApprove: true, State: "admitted", AdmittedAtMs: 3, LastChangeMs: 4}},
	}}
	preview := &sidecar.MemberReviewDevicesPreviewReply{Review: id(1), DaemonDevicesPreviewReply: sidecar.DaemonDevicesPreviewReply{
		Plan: &sidecar.DaemonDeviceRevokePlan{
			PlanId: id(5), SidecarId: id(2), Name: "laptop", Reason: "lost", SinceN: 6, SinceTimeMs: 7, Signatures: 8, Presence: true,
			Items: []*sidecar.DaemonDeviceRevokeItem{{Effect: "ends", Kind: "session", Id: "s1", Name: "a session", Position: 9}},
		},
		Refusal: &sidecar.DaemonDeviceRefusal{Code: "REVOKE_SELF", Position: 10},
	}}
	for _, reply := range []struct{ daemon, read any }{
		{list, &sidecarControlReviewDevicesListReply{}},
		{preview, &sidecarControlReviewDevicesPreviewReply{}},
	} {
		sent, err := json.Marshal(reply.daemon)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(sent))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(reply.read); err != nil {
			t.Fatalf("%s: %v", sent, err)
		}
		read, err := json.Marshal(reply.read)
		if err != nil {
			t.Fatal(err)
		}
		requireJsonEqual(t, string(read), string(sent))
	}
}
