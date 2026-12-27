//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A person's computer and its assistants as a test says them, counting what is asked. Safe for concurrent use.
type testAssistantsSource struct {
	stateLock sync.Mutex
	calls     []string
	reading   sidecarAssistantsReading
	// what the switch and a removal answer
	noticeId  string
	outcomeId string
	turnErr   error
	changed   func()
}

func (self *testAssistantsSource) set(change func(source *testAssistantsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testAssistantsSource) follow(changed func()) Sub {
	self.set(func(source *testAssistantsSource) { source.changed = changed })
	return newSub(func() {})
}

func (self *testAssistantsSource) read(ctx context.Context) (*sidecarAssistantsReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "read")
	read := self.reading
	read.assistants = nil
	for _, assistant := range self.reading.assistants {
		read.assistants = append(read.assistants, assistant.copied())
	}
	read.clouds = nil
	for _, cloud := range self.reading.clouds {
		read.clouds = append(read.clouds, cloud.copied())
	}
	return &read, nil
}

func (self *testAssistantsSource) turn(ctx context.Context, actId string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, actId)
	if self.turnErr != nil || self.noticeId != "" {
		return self.noticeId, self.turnErr
	}
	switch actId {
	case SidecarAssistantsActTurnOn, SidecarAssistantsActConnect:
		self.reading.here = SidecarAssistantsHere{StateId: SidecarAssistantsTaking, Address: "https://assistant-a.net.example/mcp",
			WindowEndMillis: time.Now().Add(15 * time.Minute).UnixMilli(), CanTurnOff: true, CanConnect: true}
	case SidecarAssistantsActTurnOff:
		self.reading.here, self.reading.assistants = testAssistantsOff(), nil
	}
	return "", nil
}

// Of a cloud computer: its switch asks the person, whose yes the test gives (testAssistantsCloud).
func (self *testAssistantsSource) turnCloud(ctx context.Context, key string, actId string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, actId+" "+key)
	if self.turnErr != nil || self.noticeId != "" {
		return self.noticeId, self.turnErr
	}
	clouds := []*SidecarAssistantsCloud{}
	for _, cloud := range self.reading.clouds {
		if cloud = cloud.copied(); cloud.Key == key {
			switch actId {
			case SidecarAssistantsActTurnOn:
				cloud.Status = &SidecarAssistantsHere{StateId: SidecarAssistantsAsked, CanTurnOff: true}
			case SidecarAssistantsActTurnOff:
				cloud.Status = &SidecarAssistantsHere{StateId: SidecarAssistantsOff, CanTurnOn: true}
			}
		}
		clouds = append(clouds, cloud)
	}
	self.reading.clouds = clouds
	if actId == SidecarAssistantsActTurnOn {
		return SidecarAssistantsNoticeAsked, nil
	}
	return "", nil
}

func (self *testAssistantsSource) remove(ctx context.Context, key string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "remove "+key)
	if self.outcomeId == SidecarStandingOutcomeDone {
		kept := []*SidecarStandingApproval{}
		for _, assistant := range self.reading.assistants {
			if assistant.Key != key {
				kept = append(kept, assistant)
			}
		}
		self.reading.assistants = kept
	}
	return self.outcomeId, nil
}

func testAssistantsOff() SidecarAssistantsHere {
	return SidecarAssistantsHere{StateId: SidecarAssistantsOff, CanTurnOn: true}
}

type testAssistantsScreen struct {
	*SidecarAssistantsViewController
	t      *testing.T
	source *testAssistantsSource
}

func openTestAssistants(t *testing.T, ownerCtx context.Context, reading sidecarAssistantsReading) *testAssistantsScreen {
	source := &testAssistantsSource{reading: reading, outcomeId: SidecarStandingOutcomeDone}
	screen := &testAssistantsScreen{SidecarAssistantsViewController: newSidecarAssistantsViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarViewSettings()), t: t, source: source}
	screen.Start()
	return screen
}

// Fails unless the source was asked calls since the last time and the page stands at stateId with the assistants, by name.
func (self *testAssistantsScreen) shows(calls string, stateId string, assistants string) *SidecarAssistantsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	asked := ""
	self.source.set(func(source *testAssistantsSource) { asked, source.calls = strings.Join(source.calls, ", "), nil })
	snapshot := self.GetSnapshot()
	names := []string{}
	for _, assistant := range snapshot.Assistants.getAll() {
		names = append(names, assistant.Name)
	}
	if shown := strings.Join(names, ", "); asked != calls || snapshot.Here.StateId != stateId || shown != assistants {
		self.t.Fatalf("the source was asked %q and the page shows %s with %q, not %q, %s and %q", asked, snapshot.Here.StateId, shown, calls, stateId, assistants)
	}
	return snapshot
}

// It is turned on by a confirmed act alone, and off again by another, which says how many assistants go.
func TestSidecarAssistantsTurnsWithTheAnswerAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAssistants(t, ownerCtx, sidecarAssistantsReading{here: testAssistantsOff(), deviceId: "d1"})
		screen.shows("read", SidecarAssistantsOff, "")
		screen.Connect()
		screen.AskTurnOff()
		screen.Confirm("turn_on:0")
		if snapshot := screen.shows("", SidecarAssistantsOff, ""); snapshot.Review != nil {
			t.Fatalf("it asks %+v", snapshot.Review)
		}
		screen.AskTurnOn()
		review := screen.shows("", SidecarAssistantsOff, "").Review
		if review == nil || review.ActId != SidecarAssistantsActTurnOn {
			t.Fatalf("it asks %+v", review)
		}
		screen.CancelReview()
		screen.Confirm(review.Revision)
		screen.shows("", SidecarAssistantsOff, "")
		screen.AskTurnOn()
		screen.shows("", SidecarAssistantsOff, "")
		screen.Confirm(review.Revision)
		if here := screen.shows("turn_on, read", SidecarAssistantsTaking, "").Here; here.Address == "" || here.CanTurnOn || !here.CanTurnOff {
			t.Fatalf("on, it stands as %+v", here)
		}

		mine, elsewhere := testStandingApproval(SidecarStandingKindAssistant, "Claude"), testStandingApproval(SidecarStandingKindAssistant, "ChatGPT")
		mine.DeviceId, elsewhere.DeviceId = "d1", "d2"
		screen.source.set(func(source *testAssistantsSource) {
			source.reading.assistants = []*SidecarStandingApproval{mine, elsewhere}
		})
		screen.Refresh()
		screen.shows("read", SidecarAssistantsTaking, "Claude, ChatGPT")
		screen.AskTurnOff()
		review = screen.shows("", SidecarAssistantsTaking, "Claude, ChatGPT").Review
		if review == nil || review.AssistantCount != 1 {
			t.Fatalf("before it is turned off it asks %+v", review)
		}
		screen.Confirm(review.Revision)
		if notice := screen.shows("turn_off, read", SidecarAssistantsOff, "").Notice; notice == nil || notice.Id != SidecarAssistantsNoticeTurnedOff {
			t.Fatalf("off, it says %+v", notice)
		}
	})
}

// A question is about what stands now: another assistant that comes meanwhile makes it another question.
func TestSidecarAssistantsQuestionIsAboutNow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		first := testStandingApproval(SidecarStandingKindAssistant, "Claude")
		first.DeviceId = "d1"
		on := SidecarAssistantsHere{StateId: SidecarAssistantsOn, CanTurnOff: true, CanConnect: true}
		screen := openTestAssistants(t, ownerCtx, sidecarAssistantsReading{here: on, deviceId: "d1", assistants: []*SidecarStandingApproval{first}})
		screen.shows("read", SidecarAssistantsOn, "Claude")
		screen.AskTurnOff()
		before := screen.shows("", SidecarAssistantsOn, "Claude").Review
		second := testStandingApproval(SidecarStandingKindAssistant, "Cursor")
		second.DeviceId = "d1"
		screen.source.set(func(source *testAssistantsSource) {
			source.reading.assistants = append(source.reading.assistants, second)
		})
		screen.Refresh()
		screen.shows("read", SidecarAssistantsOn, "Claude, Cursor")
		screen.Confirm(before.Revision)
		screen.shows("", SidecarAssistantsOn, "Claude, Cursor")
		// an answer that didn't come is said, and nothing is guessed
		screen.source.set(func(source *testAssistantsSource) { source.turnErr = errors.New("no answer") })
		screen.Confirm(screen.GetSnapshot().Review.Revision)
		if notice := screen.shows("turn_off, read", SidecarAssistantsOn, "Claude, Cursor").Notice; notice == nil || notice.Id != SidecarAssistantsNoticeUnanswered {
			t.Fatalf("it says %+v", notice)
		}
	})
}

// One is removed after its own question, on a phone too, which can't be turned on.
func TestSidecarAssistantsRemovesOneFromAPhone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		phone := SidecarAssistantsHere{StateId: SidecarAssistantsCantServe, RefusalId: SidecarAssistantsRefusedPhone}
		screen := openTestAssistants(t, ownerCtx, sidecarAssistantsReading{here: phone, deviceId: "p1",
			computers:  []*SidecarAssistantsComputer{{DeviceId: "d1", DeviceName: "Desk", Address: "https://assistant-a.net.example/mcp"}},
			assistants: []*SidecarStandingApproval{testStandingApproval(SidecarStandingKindAssistant, "Claude"), testStandingApproval(SidecarStandingKindAssistant, "ChatGPT")}})
		if snapshot := screen.shows("read", SidecarAssistantsCantServe, "Claude, ChatGPT"); snapshot.Computers.Len() != 1 {
			t.Fatalf("the computer that serves isn't shown: %+v", snapshot.Computers)
		}
		screen.AskTurnOn()
		if review := screen.shows("", SidecarAssistantsCantServe, "Claude, ChatGPT").Review; review != nil {
			t.Fatalf("a phone is asked to serve: %+v", review)
		}
		screen.AskRemove(SidecarStandingKindAssistant + ":Claude")
		review := screen.shows("", SidecarAssistantsCantServe, "Claude, ChatGPT").Review
		if review == nil || review.ActId != SidecarAssistantsActRemove || review.Assistant.Name != "Claude" {
			t.Fatalf("it asks %+v", review)
		}
		screen.Confirm(review.Revision)
		notice := screen.shows("remove "+SidecarStandingKindAssistant+":Claude, read", SidecarAssistantsCantServe, "ChatGPT").Notice
		if notice == nil || notice.Id != SidecarAssistantsNoticeRemove || notice.OutcomeId != SidecarStandingOutcomeDone || notice.Assistant.Name != "Claude" {
			t.Fatalf("it says %+v", notice)
		}
	})
}
