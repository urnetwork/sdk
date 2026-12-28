//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Which browsers it signs out is said before the yes too, also for one that only reads, and the yes names those that were
// said. Another list is another request, whose page says it again.
func TestSidecarTeamWaitingSaysWhichBrowsersItSignsOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		browsers := []sidecar.SidecarSignedOutBrowser{{SidecarId: sidecar.NewId(), Name: "Firefox on Linux", LastUseMs: 1}, {SidecarId: sidecar.NewId(), LastUseMs: 2}}
		reader := testTeamAdmission(1)
		reader.signsOut = sidecarTeamSignsOutText(&sidecar.SidecarSignsOut{Browsers: browsers[:1], Days: 90, Mine: true})
		source := newTestTeamWaitingSource(reader, testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		if request := view.request(2); request.SignsOutNoteId != "" || request.SignsOutBrowsers.Len() != 0 || !request.CanApprove {
			t.Fatalf("one that signs out nobody: %s", sidecarTestJson(t, request))
		}
		before := view.request(1)
		if before.SignsOutNoteId != "signs_out_browser" || before.SignsOutDays != 90 || before.SignsOutBrowsers.Len() != 1 ||
			before.SignsOutBrowsers.Get(0).Name != "Firefox on Linux" || before.CanApprove {
			t.Fatalf("one: %s", sidecarTestJson(t, before))
		}
		view.SayBrowserNoteShown(before.Id)
		sidecarViewSettle()
		if !view.GetSnapshot().Request.CanApprove {
			t.Fatal("shown, and still no yes")
		}
		reader.signsOut = sidecarTeamSignsOutText(&sidecar.SidecarSignsOut{Browsers: browsers, Days: 90, Mine: true})
		source.say(reader)
		sidecarViewSettle()
		after := view.GetSnapshot().Request
		if after.Id == before.Id || after.CanApprove || after.SignsOutNoteId != "signs_out_browsers" ||
			after.SignsOutBrowsers.Get(1).Name != browsers[1].SidecarId.String()[:8] {
			t.Fatalf("the changed list: %s", sidecarTestJson(t, after))
		}
		view.SayBrowserNoteShown(after.Id)
		view.Approve(after.Id)
		sidecarViewSettle()
		if !slices.Equal(source.signedOut, []string{reader.signsOut}) {
			t.Fatalf("the yes names %v", source.signedOut)
		}
	})
}
