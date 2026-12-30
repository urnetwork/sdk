//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testCloudSignInAddress = "https://accounts.google.example/o/oauth2/v2/auth?state="

// The way back that the page's Worker gives the clouds' sign-ins, by key.
type testCloudReturn struct {
	waiting map[string]func(address string)
}

func (self *testCloudReturn) returned(key string, received func(address string)) func() {
	self.waiting[key] = received
	return func() { delete(self.waiting, key) }
}

type testCloudSignInAnswer struct {
	address string
	err     error
}

// Opens the sign-in with state as a setup does, and answers with what came of it. The settle takes a minute of the
// bubble's clock, so a sign-in that has to stand after it lapses later than that.
func testCloudSignInOpened(ctx context.Context, signIns *sidecarCloudPageSignIns, state string, lapse time.Duration) <-chan testCloudSignInAnswer {
	ended := make(chan testCloudSignInAnswer, 1)
	start := &sidecar.CloudSignInStart{Cloud: sidecar.CloudGcp, Url: testCloudSignInAddress + state, ExpiresMs: time.Now().Add(lapse).UnixMilli()}
	go func() {
		address, err := signIns.openCloudSignIn(ctx, start, false)
		ended <- testCloudSignInAnswer{address: address, err: err}
	}()
	sidecarViewSettle()
	return ended
}

func testCloudSignInShown(t *testing.T, test func(t *testing.T, ctx context.Context, back *testCloudReturn, signIns *sidecarCloudPageSignIns, view *SidecarCloudSignInViewController, member *testShownMember)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		back := &testCloudReturn{waiting: map[string]func(address string){}}
		signIns := &sidecarCloudPageSignIns{returned: back.returned}
		member := &testShownMember{}
		view := newSidecarCloudSignInViewController(ctx, member, signIns, defaultSidecarViewSettings())
		view.Start()
		sidecarViewSettle()
		test(t, ctx, back, signIns, view, member)
	})
}

// The page shows the address of the sign-in that waits, for the person to open, and never what came back.
func TestPageCloudSignInWaitsForItsOwnReturn(t *testing.T) {
	testCloudSignInShown(t, func(t *testing.T, ctx context.Context, back *testCloudReturn, signIns *sidecarCloudPageSignIns, view *SidecarCloudSignInViewController, member *testShownMember) {
		connect.AssertEqual(t, view.GetSnapshot().Address, "")
		ended := testCloudSignInOpened(ctx, signIns, "one", time.Hour)
		shown := view.GetSnapshot()
		connect.AssertEqual(t, []any{shown.CloudId, shown.Address, 0 < shown.ExpiresAtMillis}, []any{SidecarCloudGoogle, testCloudSignInAddress + "one", true})
		// the tab of another sign-in finds nobody here
		connect.AssertEqual(t, len(back.waiting), 1)
		answer := "https://sidecar.example/v1/cloud-return#state=one&access_token=t"
		received := back.waiting["one"]
		received(answer)
		// a second answer to it changes nothing
		received("https://sidecar.example/v1/cloud-return#state=one&access_token=other")
		sidecarViewSettle()
		connect.AssertEqual(t, <-ended, testCloudSignInAnswer{address: answer})
		connect.AssertEqual(t, view.GetSnapshot().Address, "")
		connect.AssertEqual(t, len(back.waiting), 0)
	})
}

// A sign-in ends at its lapse, when the person leaves it, when its setup ends, and when another takes its place. The one
// that took the place stays.
func TestPageCloudSignInEnds(t *testing.T) {
	left := testCloudSignInAnswer{err: errSidecarCloudSignInLeft}
	testCloudSignInShown(t, func(t *testing.T, ctx context.Context, back *testCloudReturn, signIns *sidecarCloudPageSignIns, view *SidecarCloudSignInViewController, member *testShownMember) {
		ended := testCloudSignInOpened(ctx, signIns, "lapses", 2*time.Minute)
		connect.AssertEqual(t, view.GetSnapshot().Address, testCloudSignInAddress+"lapses")
		connect.AssertEqual(t, len(ended), 0)
		sidecarViewSettle()
		connect.AssertEqual(t, <-ended, left)
		connect.AssertEqual(t, view.GetSnapshot().Address, "")

		ended = testCloudSignInOpened(ctx, signIns, "left", time.Hour)
		connect.AssertEqual(t, view.GetSnapshot().Address, testCloudSignInAddress+"left")
		view.Leave()
		sidecarViewSettle()
		connect.AssertEqual(t, <-ended, left)
		connect.AssertEqual(t, view.GetSnapshot().Address, "")
		// none is open: nothing to leave
		view.Leave()

		setupCtx, endSetup := context.WithCancel(ctx)
		ended = testCloudSignInOpened(setupCtx, signIns, "closed", time.Hour)
		connect.AssertEqual(t, view.GetSnapshot().Address, testCloudSignInAddress+"closed")
		endSetup()
		sidecarViewSettle()
		connect.AssertEqual(t, <-ended, left)
		connect.AssertEqual(t, view.GetSnapshot().Address, "")

		before := testCloudSignInOpened(ctx, signIns, "before", time.Hour)
		connect.AssertEqual(t, view.GetSnapshot().Address, testCloudSignInAddress+"before")
		after := testCloudSignInOpened(ctx, signIns, "after", time.Hour)
		connect.AssertEqual(t, <-before, left)
		connect.AssertEqual(t, view.GetSnapshot().Address, testCloudSignInAddress+"after")
		connect.AssertEqual(t, len(back.waiting), 1)
		back.waiting["after"]("https://sidecar.example/v1/cloud-return#state=after")
		sidecarViewSettle()
		connect.AssertEqual(t, (<-after).err, nil)
		connect.AssertEqual(t, len(back.waiting), 0)
	})
}

// A sign-in with no way back never opens, and nobody but the one signed in sees its address.
func TestPageCloudSignInNeedsAWayBackAndItsPerson(t *testing.T) {
	testCloudSignInShown(t, func(t *testing.T, ctx context.Context, back *testCloudReturn, signIns *sidecarCloudPageSignIns, view *SidecarCloudSignInViewController, member *testShownMember) {
		connect.AssertEqual(t, (<-testCloudSignInOpened(ctx, signIns, "", time.Hour)).err, errSidecarCloudNoHost)
		connect.AssertEqual(t, (<-testCloudSignInOpened(ctx, &sidecarCloudPageSignIns{}, "one", time.Hour)).err, errSidecarCloudNoHost)
		connect.AssertEqual(t, view.GetSnapshot().Address, "")

		member.left.Store(true)
		ended := testCloudSignInOpened(ctx, signIns, "one", time.Hour)
		connect.AssertEqual(t, len(back.waiting), 1)
		connect.AssertEqual(t, view.GetSnapshot().Address, "")
		back.waiting["one"]("")
		sidecarViewSettle()
		connect.AssertEqual(t, errors.Is((<-ended).err, errSidecarCloudNoHost), false)
	})
}
