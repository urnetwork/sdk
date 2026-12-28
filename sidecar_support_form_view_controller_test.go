//go:build !ios_extension && !js && !ios && !android

package sdk

// Support's form for a device whose Sidecar can't start: what goes out, what stays, and the text's way to the
// conversation and back.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Every field is under stateLock.
type testSupportFormSource struct {
	stateLock sync.Mutex
	person    string
	sent      []string
	err       error
}

func (self *testSupportFormSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testSupportFormSource) personId() (personId string) {
	self.set(func() { personId = self.person })
	return
}

// Each message takes 10 seconds.
func (self *testSupportFormSource) send(ctx context.Context, text string) (err error) {
	self.set(func() {
		self.sent = append(self.sent, text)
		err = self.err
	})
	time.Sleep(10 * time.Second)
	return
}

func (self *testSupportFormSource) messages() (sent []string) {
	self.set(func() { sent = append(sent, self.sent...) })
	return
}

func (self *SidecarSupportFormViewController) testSettled() *SidecarSupportFormSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

// The forms of one test, over one source.
type testSupportForms struct {
	*testSupportFormSource
	ownerCtx context.Context
}

func (self *testSupportForms) open() (*SidecarSupportFormViewController, *testShownMember) {
	member := &testShownMember{}
	form := newSidecarSupportFormViewController(self.ownerCtx, member, self, "2026.12.3")
	form.SetReason(SidecarAppHostNoAnswer)
	form.Start()
	return form, member
}

func testSupportForm(t *testing.T, test func(t *testing.T, forms *testSupportForms)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		test(t, &testSupportForms{testSupportFormSource: &testSupportFormSource{person: "person-a"}, ownerCtx: ownerCtx})
	})
}

func TestSidecarSupportFormSendsTheTextWithItsReasonAlone(t *testing.T) {
	testSupportForm(t, func(t *testing.T, forms *testSupportForms) {
		form, _ := forms.open()
		snapshot := form.testSettled()
		connect.AssertEqual(t, snapshot.Attached, "start: no_answer, app: "+testSupportFormApp)
		connect.AssertEqual(t, snapshot.CanSend, false)
		form.SetDraft("  ")
		form.Send()
		connect.AssertEqual(t, form.testSettled().CanSend, false)
		form.SetDraft("Mail doesn't open.")
		connect.AssertEqual(t, form.testSettled().CanSend, true)
		form.Send()
		form.Send()
		synctest.Wait()
		connect.AssertEqual(t, form.GetSnapshot().StateId, SidecarSupportFormSending)
		// the field holds still
		form.SetDraft("another")
		snapshot = form.testSettled()
		connect.AssertEqual(t, snapshot.StateId, SidecarSupportFormSent)
		connect.AssertEqual(t, snapshot.Draft, "")
		connect.AssertEqual(t, snapshot.CanSend, false)
		connect.AssertEqual(t, forms.messages(), []string{"Mail doesn't open.\n\nstart: no_answer, app: " + testSupportFormApp})
		connect.AssertEqual(t, form.Save(), "")
		// the app empties its field
		form.SetDraft("")
		connect.AssertEqual(t, form.testSettled().StateId, SidecarSupportFormSent)
		form.SetDraft("And")
		connect.AssertEqual(t, form.testSettled().StateId, SidecarSupportFormWriting)
	})
}

// The app and its version, as the line names them here.
var testSupportFormApp = sidecarSupportFormPlatform(runtime.GOOS) + " 2026.12.3"

// Whoever reads the message sees which of our apps it came from: the feedback has no field for it.
func TestSidecarSupportFormNamesTheApp(t *testing.T) {
	for goos, want := range map[string]string{
		"ios": "ios", "darwin": "macos", "android": "android", "windows": "windows", "linux": "linux", "js": "web", "freebsd": "unknown", "": "unknown",
	} {
		connect.AssertEqual(t, sidecarSupportFormPlatform(goos), want)
	}
}

// Nothing but an id and a version gets into the line, whatever the app gives.
func TestSidecarSupportFormAttachesNoText(t *testing.T) {
	testSupportForm(t, func(t *testing.T, forms *testSupportForms) {
		form, _ := forms.open()
		for reasonId, want := range map[string]string{
			SidecarAppHostKeyStoreLost:           "keystore_lost",
			"":                                   "unknown",
			"open /home/ann/sidecar.json: no":    "unknown",
			"ann@example.com":                    "unknown",
			strings.Repeat("a", 41):              "unknown",
			"locked\n\nstart: something_written": "unknown",
		} {
			form.SetReason(reasonId)
			connect.AssertEqual(t, form.testSettled().Attached, "start: "+want+", app: "+testSupportFormApp)
		}
		for version, want := range map[string]string{"2026.12.3-play": "2026.12.3-play", "": "unknown", "Ann's phone": "unknown"} {
			other := newSidecarSupportFormViewController(forms.ownerCtx, &testShownMember{}, forms, version)
			connect.AssertEqual(t, other.GetSnapshot().Attached, "start: unknown, app: "+sidecarSupportFormPlatform(runtime.GOOS)+" "+want)
			other.Close()
		}
	})
}

// Without a network at the start, lost later, and back while the page is open: the text stays, and only a press sends it.
func TestSidecarSupportFormKeepsTheTextWithoutANetwork(t *testing.T) {
	testSupportForm(t, func(t *testing.T, forms *testSupportForms) {
		form, _ := forms.open()
		form.SetOffline(true)
		form.SetDraft("Help")
		form.Send()
		snapshot := form.testSettled()
		connect.AssertEqual(t, snapshot.Offline, true)
		connect.AssertEqual(t, snapshot.CanSend, false)
		form.SetOffline(false)
		connect.AssertEqual(t, form.testSettled().CanSend, true)
		connect.AssertEqual(t, len(forms.messages()), 0)
		// it goes while a message is on its way
		forms.set(func() { forms.err = errors.New("no route") })
		form.Send()
		synctest.Wait()
		form.SetOffline(true)
		snapshot = form.testSettled()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarSupportFormErrorFailed)
		connect.AssertEqual(t, snapshot.CanSend, false)
		connect.AssertEqual(t, form.typedNow(), "Help")
		form.SetOffline(false)
		connect.AssertEqual(t, len(forms.messages()), 1)
		forms.set(func() { forms.err = nil })
		form.testSettled()
		form.Send()
		connect.AssertEqual(t, form.testSettled().StateId, SidecarSupportFormSent)
		connect.AssertEqual(t, len(forms.messages()), 2)
	})
}

func TestSidecarSupportFormSaysWhenAMessageMayHaveArrived(t *testing.T) {
	testSupportForm(t, func(t *testing.T, forms *testSupportForms) {
		forms.set(func() { forms.err = errSidecarSupportFormUnanswered })
		first, _ := forms.open()
		first.SetDraft("Help")
		first.testSettled()
		first.Send()
		synctest.Wait()
		sending := first.Save()
		connect.AssertEqual(t, first.testSettled().ErrorId, SidecarSupportFormErrorUnknown)
		unknown := first.Save()
		first.Close()
		for _, saved := range []string{sending, unknown} {
			next, _ := forms.open()
			next.Restore(saved)
			snapshot := next.testSettled()
			connect.AssertEqual(t, snapshot.Draft, "Help")
			connect.AssertEqual(t, snapshot.ErrorId, SidecarSupportFormErrorUnknown)
			connect.AssertEqual(t, snapshot.CanSend, true)
			next.Close()
		}
		connect.AssertEqual(t, len(forms.messages()), 1)
	})
}

// What another person wrote is never shown, kept or sent.
func TestSidecarSupportFormKeepsToItsPerson(t *testing.T) {
	testSupportForm(t, func(t *testing.T, forms *testSupportForms) {
		form, member := forms.open()
		form.SetDraft("Help")
		form.testSettled()
		saved := form.Save()
		member.left.Store(true)
		connect.AssertEqual(t, form.Save(), "")
		form.Send()
		connect.AssertEqual(t, form.testSettled().CanSend, false)
		connect.AssertEqual(t, len(forms.messages()), 0)
		connect.AssertEqual(t, form.typedNow(), "")
		form.Close()
		for _, person := range []string{"person-b", ""} {
			forms.set(func() { forms.person = person })
			other, _ := forms.open()
			other.Restore(saved)
			connect.AssertEqual(t, other.testSettled().Draft, "")
			// a sign-in that doesn't say whose it is can send, and keeps nothing
			other.SetDraft("Mine")
			connect.AssertEqual(t, other.testSettled().CanSend, true)
			connect.AssertEqual(t, other.Save() == "", person == "")
			other.Close()
		}
	})
}

// The Sidecar ends under the text, the form goes on with it, and the conversation takes it back with what it had
// attached.
func TestSidecarSupportTextMovesToTheFormAndBack(t *testing.T) {
	testSupportForm(t, func(t *testing.T, forms *testSupportForms) {
		source := testSupportConversation()
		source.person = "person-a"
		openTab := func() *testSupport {
			tab := newTestSupport(t, forms.ownerCtx, source, defaultSidecarSupportViewSettings())
			tab.Start()
			tab.settled()
			return tab
		}
		tab := openTab()
		tab.SetDraft("half a mess")
		tab.ReplyTo("41")
		tab.settled()
		saved := tab.Save()
		form, _ := forms.open()
		form.Restore(saved)
		connect.AssertEqual(t, form.testSettled().Draft, "half a mess")
		form.SetDraft("half a message")
		form.testSettled()
		moved := form.Save()
		form.Close()
		tab.Close()

		tab = openTab()
		tab.Restore(moved)
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Draft, "half a message")
		connect.AssertEqual(t, snapshot.ReplyEntry, "41")

		// the conversation can still be open when the form takes over: it gives up the text, and has it back
		saved = tab.HandOver()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Draft, "")
		connect.AssertEqual(t, snapshot.ReplyEntry, "41")
		connect.AssertEqual(t, snapshot.CanSend, false)
		form, _ = forms.open()
		form.Restore(saved)
		connect.AssertEqual(t, form.testSettled().Draft, "half a message")
		tab.Restore(form.Save())
		form.Close()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Draft, "half a message")
		connect.AssertEqual(t, snapshot.ReplyEntry, "41")

		// the Sidecar is gone before the app asked for the text
		tab.SetDraft("half a message more")
		tab.settled()
		tab.member.left.Store(true)
		connect.AssertEqual(t, tab.settled().ComposerId, SidecarSupportComposerHidden)
		saved = tab.Save()
		form, _ = forms.open()
		form.Restore(saved)
		connect.AssertEqual(t, form.testSettled().Draft, "half a message more")
		moved = form.Save()
		form.Close()

		// a new sidecar of the same person has another conversation
		source.owner = "another-sidecar"
		next := openTab()
		next.Restore(moved)
		snapshot = next.settled()
		connect.AssertEqual(t, snapshot.Draft, "half a message more")
		connect.AssertEqual(t, snapshot.ReplyEntry, "")
		next.Close()

		// and after a sign-out nothing is left of it
		source.set(func() { source.person = "person-b" })
		connect.AssertEqual(t, tab.Save(), "")
		source.set(func() { source.person = "person-a" })
		connect.AssertEqual(t, tab.Save(), "")
		tab.Close()
	})
}

// The old call itself: one message, in the field the server stores, for the person signed in on the device.
func TestSidecarSupportFormOverTheApi(t *testing.T) {
	status := atomic.Int64{}
	status.Store(http.StatusOK)
	server := newTestSessionServer(func(request testSessionRequest) (int, any) {
		return int(status.Load()), map[string]any{"feedback_id": connect.NewId().String()}
	})
	ctx, api := newTestApi(t, server)
	api.SetByJwt(dpopTestClientToken(t))
	form := api.OpenSidecarSupportFormViewController("2026.12.3")
	defer form.Close()
	changed := make(chan struct{}, 64)
	form.AddListener(testSupportFormListener(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}))
	form.Start()
	until := func(reached func(snapshot *SidecarSupportFormSnapshot) bool) {
		t.Helper()
		for !reached(form.GetSnapshot()) {
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatalf("the form stands at %+v", form.GetSnapshot())
			}
		}
	}
	form.SetReason(SidecarAppHostOpenFailed)
	form.SetDraft("Help")
	until(func(snapshot *SidecarSupportFormSnapshot) bool { return snapshot.CanSend })
	form.Send()
	until(func(snapshot *SidecarSupportFormSnapshot) bool { return snapshot.StateId == SidecarSupportFormSent })
	requests := server.seen()
	connect.AssertEqual(t, len(requests), 1)
	connect.AssertEqual(t, requests[0].path, "/feedback/send-feedback")
	var args FeedbackSendArgs
	if err := json.Unmarshal(requests[0].body, &args); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, args.Needs.Other, "Help\n\nstart: open_failed, app: "+testSupportFormApp)
	connect.AssertEqual(t, args.StarCount, 0)

	// the server refuses: the text stays
	status.Store(http.StatusForbidden)
	form.SetDraft("Again")
	until(func(snapshot *SidecarSupportFormSnapshot) bool { return snapshot.CanSend })
	form.Send()
	until(func(snapshot *SidecarSupportFormSnapshot) bool {
		return snapshot.ErrorId == SidecarSupportFormErrorFailed
	})
	connect.AssertEqual(t, form.typedNow(), "Again")

	// signed out: nothing is held
	api.SetByJwt("")
	connect.AssertEqual(t, form.Save(), "")
	connect.AssertEqual(t, form.GetSnapshot().CanSend, false)
	connect.AssertEqual(t, form.typedNow(), "")
}

type testSupportFormListener func()

func (self testSupportFormListener) SupportFormChanged() { self() }
