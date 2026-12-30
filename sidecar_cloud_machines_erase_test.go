//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// What the cloud kept of a machine that was deleted stands with the notice, each thing with its page, and that the
// network still names it as its mail computer.
func TestSidecarCloudMachineDeleteTellsWhatWasLeft(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		connect.AssertEqual(t, page.GetSnapshot().Left.Len(), 0)
		connect.AssertEqual(t, page.GetSnapshot().LeftCloudId, "")
		page.Open("m2")
		page.settled()
		page.source.set(func() {
			page.source.erased = sidecarCloudErased{indexerStands: true, parts: []*SidecarCloudPart{
				{KindId: SidecarCloudPartDisk, Name: "ur-data", StateId: SidecarCloudPartMaybe, Costs: true, ConsoleUrl: "https://console.example/disk"},
			}}
			page.source.held = page.source.held[:1]
		})
		page.Delete("m2", false)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeDeleted)
		connect.AssertEqual(t, snapshot.LeftIndexer, true)
		connect.AssertEqual(t, snapshot.Machine == nil, true)
		connect.AssertEqual(t, snapshot.LeftCloudId, SidecarCloudGoogle)
		connect.AssertEqual(t, snapshot.Left.Len(), 1)
		connect.AssertEqual(t, *snapshot.Left.Get(0), SidecarCloudPart{KindId: "disk", Name: "ur-data", StateId: "maybe", Costs: true, ConsoleUrl: "https://console.example/disk"})
		// the next act takes the notice away with what it told
		page.Open("m1")
		page.settled()
		page.StopMachine("m1")
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.Left.Len(), snapshot.LeftIndexer, snapshot.LeftCloudId}, []any{0, false, ""})
		// a delete that the free rest refused tells its cloud too, and any other refusal none
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorLeft, text: "ur-group"} })
		page.Delete("m1", true)
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeErrorId, snapshot.LeftCloudId}, []any{SidecarCloudErrorLeft, SidecarCloudAmazon})
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorSignIn} })
		page.Delete("m1", true)
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeErrorId, snapshot.LeftCloudId}, []any{SidecarCloudErrorSignIn, ""})
		// nothing left, nothing to name
		page.source.set(func() { page.source.actErr, page.source.erased, page.source.held = nil, sidecarCloudErased{}, nil })
		page.Delete("m1", true)
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeId, snapshot.LeftCloudId}, []any{SidecarCloudMachineNoticeDeleted, ""})
	})
}

// The setup page names the cloud of what DeleteMade left, whose machine is gone from the page.
func TestSidecarCloudSetupDeleteTellsWhatWasLeft(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.Create(testCloudPlace(page).Price.Version)
		page.settled()
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineFailed, StepId: SidecarCloudMakeBoot, ErrorId: SidecarCloudErrorEnroll}
		connect.AssertEqual(t, page.settled().LeftCloudId, "")
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorLeft} })
		page.DeleteMade()
		snapshot := page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeErrorId, snapshot.LeftCloudId}, []any{SidecarCloudErrorLeft, SidecarCloudAmazon})
		page.source.set(func() {
			page.source.actErr = nil
			page.source.erased = sidecarCloudErased{parts: []*SidecarCloudPart{{KindId: SidecarCloudPartDisk, Name: "ur-data", StateId: SidecarCloudPartMaybe, Costs: true}}}
		})
		page.DeleteMade()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeId, snapshot.Machine == nil, snapshot.Left.Len(), snapshot.LeftCloudId}, []any{SidecarCloudSetupNoticeDeleted, true, 1, SidecarCloudAmazon})
		page.DismissNotice()
		connect.AssertEqual(t, page.settled().LeftCloudId, "")
	})
}

// A machine that costs nothing any more is finished by one press, which signs in to Google first and to AWS never. It
// can't be started, and nobody can finish one that still costs money.
func TestSidecarCloudMachineFinishDelete(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.Open("m2")
		connect.AssertEqual(t, page.settled().CanFinishDelete, false)
		page.FinishDelete("m2")
		page.settled()
		connect.AssertEqual(t, len(page.source.called("delete", "sign in")), 0)

		page.state(1, SidecarCloudMachineEmptied)
		page.Refresh()
		snapshot := page.settled()
		connect.AssertEqual(t, []any{snapshot.CanFinishDelete, snapshot.FinishSignsIn}, []any{true, true})
		page.source.set(func() { page.source.noBrowser = true })
		page.FinishDelete("m2")
		page.FinishDelete("m1")
		page.settled()
		connect.AssertEqual(t, len(page.source.called("delete")), 0)
		page.source.set(func() { page.source.noBrowser, page.source.pageOpens = false, func() bool { return true } })

		// a sign-in that the person leaves deletes nothing
		page.Refresh()
		page.settled()
		page.FinishDelete("m2")
		connect.AssertEqual(t, page.settled().SignInPageId, SidecarSignInPageOpened)
		page.CancelSignIn()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.ActId, snapshot.NoticeId, snapshot.CanFinishDelete}, []any{"", "", true})
		connect.AssertEqual(t, len(page.source.called("delete")), 0)

		page.FinishDelete("m2")
		page.settled()
		page.source.set(func() { page.source.held = page.source.held[:1] })
		page.source.person <- nil
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.called("delete"), []string{"delete m2 true"})
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeDeleted)

		page.state(0, SidecarCloudMachineEmptied)
		page.Open("m1")
		page.settled()
		signIns := len(page.source.called("sign in"))
		page.FinishDelete("m1")
		page.settled()
		connect.AssertEqual(t, len(page.source.called("sign in")), signIns)
		connect.AssertEqual(t, page.source.called("delete"), []string{"delete m2 true", "delete m1 true"})
	})
}

// The link of AWS's console is taken while a sign-in there waits, and another one is told apart.
func TestSidecarCloudConsoleLinkByHand(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.SetConsoleLink("ur://cloud/aws#right")
		page.Open("m1")
		connect.AssertEqual(t, page.settled().CanPasteLink, false)
		connect.AssertEqual(t, len(page.source.called("link")), 0)
		page.source.set(func() { page.source.pageOpens = func() bool { return true } })
		page.SignInHere("m1")
		connect.AssertEqual(t, page.settled().CanPasteLink, true)
		page.SetConsoleLink("https://console.example/outputs")
		connect.AssertEqual(t, page.settled().LinkErrorId, SidecarCloudErrorConsoleLink)
		page.SetConsoleLink("ur://cloud/aws#right")
		connect.AssertEqual(t, page.settled().LinkErrorId, "")
		page.source.person <- nil
		snapshot := page.settled()
		connect.AssertEqual(t, []any{snapshot.CanPasteLink, snapshot.NoticeId}, []any{false, SidecarCloudMachineNoticeSignedIn})
	})
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.SetConsoleLink("ur://cloud/aws#right")
		page.OpenConsoleAgain()
		page.Create(testCloudPlace(page).Price.Version)
		page.settled()
		connect.AssertEqual(t, len(page.source.called("link", "console")), 0)
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeCreate}
		page.settled()
		page.SetConsoleLink("ur://cloud/aws#left")
		connect.AssertEqual(t, page.settled().LinkErrorId, SidecarCloudErrorConsoleLink)
		page.SetConsoleLink("ur://cloud/aws#right")
		page.OpenConsoleAgain()
		connect.AssertEqual(t, page.settled().LinkErrorId, "")
		connect.AssertEqual(t, page.source.called("console"), []string{"console"})
	})
}

// A build that no cloud knows says so, and only once the clouds are read.
func TestSidecarCloudSetupInATestVersion(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		connect.AssertEqual(t, page.settled().MissingId, SidecarCloudMissingNone)
		page.source.set(func() { page.source.answer.listed = []sidecarCloudListed{} })
		page.Refresh()
		connect.AssertEqual(t, page.settled().MissingId, SidecarCloudMissingTestVersion)
	})
}

// A host whose browser says nothing of AWS's page, as a desktop app's launcher.
type testCloudConsoleHost struct {
	opened chan string
	answer string
	err    error
}

func (self *testCloudConsoleHost) openCloudSignIn(ctx context.Context, start *sidecar.CloudSignInStart, loopback bool) (string, error) {
	self.opened <- start.Url
	return self.answer, self.err
}

// AWS's link ends the one sign-in that waits, from the app's own browser or handed in; a page that was closed goes on
// waiting, another stack's link ends nothing, and the page's time ends the wait.
func TestSidecarCloudConsoleWaitsForItsLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stackId := sidecar.NewId()
		link := sidecarCloudConsoleLinkStart + "stack=ur-" + stackId.String() + "&role=r"
		setup := &SidecarCloudSetup{now: time.Now}
		wait := func(host *testCloudConsoleHost) <-chan string {
			answers := make(chan string, 1)
			go func() {
				answer, err := setup.openConsole(t.Context(), host, &sidecar.CloudSignInStart{Cloud: sidecar.CloudAws, Url: "https://console.example/make", ExpiresMs: time.Now().Add(time.Minute).UnixMilli()}, stackId, false)
				if err != nil {
					answer = err.Error()
				}
				answers <- answer
			}()
			synctest.Wait()
			return answers
		}
		opened := make(chan string, 4)

		answers := wait(&testCloudConsoleHost{opened: opened, answer: link})
		connect.AssertEqual(t, <-answers, link)
		connect.AssertEqual(t, setup.consoleWait() == nil, true)

		answers = wait(&testCloudConsoleHost{opened: opened, err: errSidecarCloudSignInLeft})
		for _, other := range []string{"", "ur://cloud/aws", sidecarCloudConsoleLinkStart + "stack=ur-" + sidecar.NewId().String(), "https://console.example/#stack=ur-" + stackId.String()} {
			connect.AssertEqual(t, setup.consoleWait().take(other), false)
		}
		connect.AssertEqual(t, len(answers), 0)
		setup.openConsoleAgain()
		synctest.Wait()
		connect.AssertEqual(t, len(opened), 3)
		connect.AssertEqual(t, setup.consoleWait().take(" "+link+"\n"), true)
		connect.AssertEqual(t, <-answers, link)

		answers = wait(&testCloudConsoleHost{opened: opened, err: errSidecarCloudSignInLeft})
		connect.AssertEqual(t, <-answers, errSidecarCloudSignInLeft.Error())
		connect.AssertEqual(t, setup.consoleWait() == nil, true)
	})
}

// Over the daemon the reply names what was left, a link that isn't a web page's is dropped, and a key that wasn't given is
// told as that.
func TestSidecarCloudSourceErase(t *testing.T) {
	var refused error
	source, daemon := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		if refused != nil {
			return nil, refused
		}
		return map[string]any{"done": true, "indexer_stands": true, "left": []map[string]any{
			{"kind": "disk", "name": "ur-data", "state": "maybe", "costs": true, "url": "https://console.example/disk"},
			{"kind": "access", "name": "ur-role", "state": "there", "url": "javascript:alert(1)"},
		}}, nil
	})
	erased, err := source.erase(t.Context(), sidecar.NewId().String(), false, true)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []any{erased.indexerStands, len(erased.parts), erased.parts[0].ConsoleUrl, erased.parts[1].ConsoleUrl}, []any{true, 2, "https://console.example/disk", ""})
	connect.AssertEqual(t, daemon.taken()[0].confirmed, true)

	refused = errors.New(sidecar.ErrSidecarActPresence.Error())
	_, err = source.erase(t.Context(), sidecar.NewId().String(), false, false)
	refusal, ok := err.(*sidecarCloudRefusal)
	connect.AssertEqual(t, ok && refusal.id == SidecarSaveNotConfirmed, true)
	_, err = source.erase(t.Context(), "not a key", false, false)
	refusal, ok = err.(*sidecarCloudRefusal)
	connect.AssertEqual(t, ok && refusal.id == sidecar.CloudCodeInvalid, true)
}
