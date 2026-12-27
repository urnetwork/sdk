//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func testAssistantsCloud(key string, name string, status SidecarAssistantsHere) *SidecarAssistantsCloud {
	return &SidecarAssistantsCloud{Key: key, DeviceId: "device-" + key, Name: name, Status: &status}
}

// The person's phone, which serves nothing itself, with a cloud computer of theirs at a company and one on Cathedral.
func openTestAssistantsClouds(t *testing.T, ownerCtx context.Context) *testAssistantsScreen {
	phone := SidecarAssistantsHere{StateId: SidecarAssistantsCantServe, RefusalId: SidecarAssistantsRefusedPhone}
	cathedral := testAssistantsCloud("c2", "workshop", testAssistantsOff())
	cathedral.isCathedral = true
	return openTestAssistants(t, ownerCtx, sidecarAssistantsReading{here: phone, deviceId: "p1",
		clouds: []*SidecarAssistantsCloud{testAssistantsCloud("c1", "builder", testAssistantsOff()), cathedral}})
}

// The one cloud computer key as the page has it.
func (self *testAssistantsScreen) cloud(key string) *SidecarAssistantsCloud {
	self.t.Helper()
	for _, cloud := range self.GetSnapshot().Clouds.getAll() {
		if cloud.Key == key {
			return cloud
		}
	}
	self.t.Fatalf("the cloud computer %s isn't on the page", key)
	return nil
}

// Fails unless acts were asked of the source since the last time, whatever it was read for.
func (self *testAssistantsScreen) acted(acts string) *SidecarAssistantsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	asked := []string{}
	self.source.set(func(source *testAssistantsSource) { asked, source.calls = source.calls, nil })
	if asked = slices.DeleteFunc(asked, func(call string) bool { return call == "read" }); strings.Join(asked, ", ") != acts {
		self.t.Fatalf("the source was asked %q, not %q", asked, acts)
	}
	return self.GetSnapshot()
}

// A phone turns a cloud computer on, after the question that names it and says who could read there, and what follows is the
// request that waits: it isn't on, and turning it off takes the request back. The other computer isn't touched.
func TestSidecarAssistantsTurnsACloudComputerOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAssistantsClouds(t, ownerCtx)
		screen.acted("")
		screen.AskTurnOnCloud("")
		screen.AskTurnOnCloud("c3")
		screen.AskTurnOffCloud("c1")
		screen.ConnectCloud("c1")
		if review := screen.acted("").Review; review != nil {
			t.Fatalf("it asks %+v", review)
		}

		screen.AskTurnOnCloud("c1")
		first := screen.acted("").Review
		if first == nil || first.ActId != SidecarAssistantsActTurnOn || first.Cloud == nil || first.Cloud.Name != "builder" || first.WarningId != "" {
			t.Fatalf("it asks %+v", first)
		}
		screen.AskTurnOnCloud("c2")
		second := screen.acted("").Review
		if second == nil || second.Cloud == nil || second.Cloud.Name != "workshop" || second.WarningId != SidecarAssistantsWarningCathedral {
			t.Fatalf("it asks %+v", second)
		}
		// a yes to the one isn't a yes to the other
		screen.Confirm(first.Revision)
		screen.acted("")
		screen.Confirm(second.Revision)
		notice := screen.acted("turn_on c2").Notice
		if notice == nil || notice.Id != SidecarAssistantsNoticeAsked || notice.Cloud == nil || notice.Cloud.Name != "workshop" {
			t.Fatalf("it says %+v", notice)
		}
		if status := screen.cloud("c2").Status; status.StateId != SidecarAssistantsAsked || status.CanTurnOn || !status.CanTurnOff || screen.cloud("c1").Status.StateId != SidecarAssistantsOff {
			t.Fatalf("it waits as %+v", status)
		}
		screen.AskTurnOffCloud("c2")
		review := screen.acted("").Review
		if review == nil || review.ActId != SidecarAssistantsActTurnOff || review.AssistantCount != 0 || review.Cloud == nil {
			t.Fatalf("it asks %+v", review)
		}
		screen.Confirm(review.Revision)
		if notice := screen.acted("turn_off c2").Notice; notice == nil || notice.Id != SidecarAssistantsNoticeTurnedOff {
			t.Fatalf("it says %+v", notice)
		}
	})
}

// The assistants of a cloud computer are in the page's list like any other, and its own question says how many go with it.
func TestSidecarAssistantsCountsACloudComputersOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAssistantsClouds(t, ownerCtx)
		there, elsewhere := testStandingApproval(SidecarStandingKindAssistant, "Claude"), testStandingApproval(SidecarStandingKindAssistant, "ChatGPT")
		there.DeviceId, elsewhere.DeviceId = "device-c1", "d9"
		screen.source.set(func(source *testAssistantsSource) {
			source.reading.assistants = []*SidecarStandingApproval{there, elsewhere}
			source.reading.clouds[0].Status = &SidecarAssistantsHere{StateId: SidecarAssistantsOn, CanTurnOff: true, CanConnect: true}
		})
		screen.Refresh()
		screen.acted("")
		screen.AskTurnOffCloud("c1")
		if review := screen.acted("").Review; review == nil || review.AssistantCount != 1 {
			t.Fatalf("it asks %+v", review)
		}
		screen.ConnectCloud("c1")
		screen.acted("connect c1")
	})
}

// Nothing tells the page of a cloud computer, so it looks again while a request waits, and no longer once none does.
func TestSidecarAssistantsLooksAgainWhileACloudComputerIsAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAssistantsClouds(t, ownerCtx)
		reads := func() (count int) {
			sidecarViewSettle()
			screen.source.set(func(source *testAssistantsSource) { count, source.calls = len(source.calls), nil })
			return count
		}
		if count := reads(); count != 1 {
			t.Fatalf("with every computer off it is read %d times", count)
		}
		screen.source.set(func(source *testAssistantsSource) {
			source.reading.clouds[0].Status = &SidecarAssistantsHere{StateId: SidecarAssistantsAsked, CanTurnOff: true}
		})
		screen.Refresh()
		if count := reads(); count < 5 {
			t.Fatalf("while a request waits it is read %d times in a minute", count)
		}
		screen.source.set(func(source *testAssistantsSource) {
			source.reading.clouds[0].Status = &SidecarAssistantsHere{StateId: SidecarAssistantsOn, CanTurnOff: true, CanConnect: true}
		})
		reads()
		if status := screen.cloud("c1").Status; status.StateId != SidecarAssistantsOn || reads() != 0 {
			t.Fatalf("after the yes it stands as %+v, or is still read", status)
		}
	})
}
