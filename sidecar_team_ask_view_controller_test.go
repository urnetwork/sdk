//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_ask_view_controller_test.go -- asking to be let into a Team over
// calls a test answers: which invitation is a whole one, that it is in no
// snapshot, that one press asks once, and that the page looks again until the
// device is in.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testTeamInviteFragment = "-the_devices-own-Part09"

// Safe for concurrent use.
type testTeamAskSource struct {
	stateLock sync.Mutex
	changed   map[int]func()
	nextId    int

	device sidecarTeamAskDevice
	err    error
	looks  int
	asked  []string
	askErr error
	delay  time.Duration
}

func (self *testTeamAskSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.changed == nil {
		self.changed = map[int]func(){}
	}
	self.nextId += 1
	id := self.nextId
	self.changed[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.changed, id)
	})
}

func (self *testTeamAskSource) wholeInvite(invite string) bool {
	return strings.HasSuffix(invite, "#"+testTeamInviteFragment)
}

func (self *testTeamAskSource) askDevice(ctx context.Context) (*sidecarTeamAskDevice, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.looks += 1
	device := self.device
	return &device, self.err
}

func (self *testTeamAskSource) ask(ctx context.Context, invite string) error {
	delay := func() time.Duration {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.asked = append(self.asked, invite)
		return self.delay
	}()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.askErr == nil {
		self.device.waits = true
	}
	return self.askErr
}

// Changes the source, and tells its listeners where tell is set.
func (self *testTeamAskSource) set(tell bool, change func()) {
	heard := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		change()
		heard := []func(){}
		for _, changed := range self.changed {
			heard = append(heard, changed)
		}
		return heard
	}()
	if tell {
		for _, changed := range heard {
			changed()
		}
	}
}

func (self *testTeamAskSource) lookCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.looks
}

type testTeamAskListener func()

func (self testTeamAskListener) TeamAskChanged() {
	self()
}

type testTeamAskView struct {
	*SidecarTeamAskViewController
	member *testTeamMember
	app    *sidecarTestApp[SidecarTeamAskSnapshot]
}

func openTestTeamAskView(t *testing.T, ownerCtx context.Context, source *testTeamAskSource) *testTeamAskView {
	t.Helper()
	self := &testTeamAskView{member: &testTeamMember{}}
	self.SidecarTeamAskViewController = newSidecarTeamAskViewController(ownerCtx, source, self.member, defaultSidecarTeamAskSettings())
	self.app = &sidecarTestApp[SidecarTeamAskSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarTeamAskSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarTeamAskSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamAskListener(self.app.changed))
	self.Start()
	return self
}

func (self *testTeamAskView) shown() *SidecarTeamAskSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func TestSidecarTeamWholeInviteIsFoundInWhatWasPasted(t *testing.T) {
	bearer := testTeamInvite(7)
	whole := bearer + "#" + testTeamInviteFragment
	for text, want := range map[string]string{
		whole: whole,
		"Join us: https://ur.io/c#" + bearer + "%23" + testTeamInviteFragment + ". It lasts 7 days.": whole,
		"https://ur.io/c#" + whole + "\n":      whole,
		bearer + "%2" + testTeamInviteFragment: "",
		bearer:                                 "",
		bearer + ".":                           "",
		"https://ur.io/c#" + testTeamInviteFragment: "",
		"": "",
	} {
		if invite := sidecarTeamWholeInviteOf(text); invite != want {
			t.Errorf("%q is taken for %q", text, invite)
		}
	}
}

// The page shows the device's number and asks once with what was pasted, which no
// snapshot has.
func TestSidecarTeamAskAsksOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTeamAskSource{device: sidecarTeamAskDevice{safetyNumber: testSafetyNumber}, delay: time.Second}
		view := openTestTeamAskView(t, ownerCtx, source)
		snapshot := view.shown()
		if snapshot.Read.State != SidecarReadContent || snapshot.DeviceId != SidecarTeamAskNone || snapshot.HasInvite || snapshot.CanAsk ||
			snapshot.InviteErrorId != "" || snapshot.StateId != SidecarTeamStepEdit || strings.Join(snapshot.SafetyNumber.getAll(), "") != testSafetyNumber {
			t.Fatalf("opens as %s", sidecarTestJson(t, snapshot))
		}

		bearer := testTeamInvite(7)
		for text, want := range map[string]string{"hello": SidecarTeamFieldInvalid, bearer: SidecarTeamAskPartInvite, bearer + "#cut": SidecarTeamAskPartInvite, " ": ""} {
			view.SetInvite(text)
			view.Ask(text)
			if snapshot := view.shown(); snapshot.InviteErrorId != want || snapshot.HasInvite || snapshot.CanAsk {
				t.Fatalf("%q is %s", text, sidecarTestJson(t, snapshot))
			}
		}
		if len(source.asked) != 0 {
			t.Fatalf("asked %d times with no whole invitation", len(source.asked))
		}

		link := "https://ur.io/c#" + bearer + "%23" + testTeamInviteFragment
		view.SetInvite(link)
		if snapshot := view.shown(); !snapshot.HasInvite || !snapshot.CanAsk || snapshot.InviteErrorId != "" {
			t.Fatalf("a whole one is %s", sidecarTestJson(t, snapshot))
		}
		view.Ask(link)
		view.Ask(link)
		time.Sleep(500 * time.Millisecond)
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarTeamStepSending || snapshot.CanAsk {
			t.Fatalf("sending is %s", sidecarTestJson(t, snapshot))
		}
		snapshot = view.shown()
		if snapshot.StateId != SidecarTeamStepDone || snapshot.DeviceId != SidecarTeamAskWaits || snapshot.HasInvite || snapshot.CanAsk {
			t.Fatalf("asked is %s", sidecarTestJson(t, snapshot))
		}
		if !slices.Equal(source.asked, []string{bearer + "#" + testTeamInviteFragment}) {
			t.Fatalf("asked %d times", len(source.asked))
		}
		if text := sidecarTestJson(t, snapshot); strings.Contains(text, "ur-invite-") || strings.Contains(text, testTeamInviteFragment) {
			t.Fatal("a snapshot has the invitation")
		}
		view.Close()
	})
}

// The page looks by itself while the device waits, and no more once it is in, or
// while nobody looks at the page.
func TestSidecarTeamAskLooksUntilTheDeviceIsIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTeamAskSource{device: sidecarTeamAskDevice{waits: true}}
		view := openTestTeamAskView(t, ownerCtx, source)
		view.shown()
		before := source.lookCount()
		time.Sleep(time.Minute)
		if looks := source.lookCount() - before; looks < 3 || 5 < looks {
			t.Fatalf("%d looks in a minute", looks)
		}
		view.Stop()
		sidecarViewSettle()
		before = source.lookCount()
		sidecarViewSettle()
		if looks := source.lookCount() - before; looks != 0 {
			t.Fatalf("%d looks by a page nobody sees", looks)
		}
		view.Start()
		sidecarViewSettle()

		// the config's news is heard at once
		source.set(true, func() { source.device = sidecarTeamAskDevice{letIn: true} })
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.DeviceId != SidecarTeamAskIn || snapshot.CanAsk {
			t.Fatalf("let in is %s", sidecarTestJson(t, snapshot))
		}
		before = source.lookCount()
		sidecarViewSettle()
		if looks := source.lookCount() - before; looks != 0 {
			t.Fatalf("%d looks after the device was let in", looks)
		}
		view.Close()
	})
}

// A failed request may be sent again, and an invitation to another Team may not.
func TestSidecarTeamAskSaysWhyItFailed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTeamAskSource{askErr: &sidecarTeamError{code: SidecarTeamErrorUnknown}}
		view := openTestTeamAskView(t, ownerCtx, source)
		invite := testTeamInvite(7) + "#" + testTeamInviteFragment
		view.shown()
		view.SetInvite(invite)
		view.Ask(invite)
		if snapshot := view.shown(); snapshot.StateId != SidecarTeamStepFailed || snapshot.ErrorId != SidecarTeamErrorUnknown || !snapshot.CanAsk {
			t.Fatalf("failed is %s", sidecarTestJson(t, snapshot))
		}
		source.set(false, func() { source.askErr = &sidecarTeamError{code: SidecarTeamAskOtherTeam} })
		view.Ask(invite)
		if snapshot := view.shown(); snapshot.InviteErrorId != SidecarTeamAskOtherTeam || snapshot.CanAsk || snapshot.HasInvite {
			t.Fatalf("another Team's is %s", sidecarTestJson(t, snapshot))
		}
		if len(source.asked) != 2 {
			t.Fatalf("asked %d times", len(source.asked))
		}

		// what cannot be read is said, and a person who left sees nothing of it
		source.set(true, func() { source.err = &sidecarTeamError{code: SidecarTeamErrorUnavailable} })
		if snapshot := view.shown(); snapshot.Read.Stale == SidecarStaleNone {
			t.Fatalf("not read is %s", sidecarTestJson(t, snapshot))
		}
		view.member.leave()
		source.set(true, func() {
			source.err, source.device = nil, sidecarTeamAskDevice{letIn: true, safetyNumber: testSafetyNumber}
		})
		if snapshot := view.shown(); snapshot.SafetyNumber.Len() != 0 || snapshot.DeviceId != "" {
			t.Fatalf("after leaving: %s", sidecarTestJson(t, snapshot))
		}
		view.Close()
	})
}
