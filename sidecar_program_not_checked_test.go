//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_not_checked_test.go -- a program, its schedule and a link of it that are off since a device changed them
// that was removed: each says so by itself, with the device's name where it is known, and one press keeps exactly a text
// that was shown.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The page of a program whose newest text testProgramId(9), removed since, wrote. A sample for the apps' own pictures.
func testProgramPageNotChecked() map[string]any {
	page := testProgramPage()
	program := page["program"].(map[string]any)
	program["state"], program["unchecked_device"] = sidecar.ProgramStateOffUnchecked, testProgramId(9)
	program["trusted"] = true
	page["actions"] = []string{"stop", "keep"}
	page["keep"] = []any{
		map[string]any{"version": testProgramId(50), "sidecar_id": testProgramId(9), "saved": "2026-12-22T09:00:00Z", "unchecked": true,
			"name": "Report", "description": "Writes more", "plans": []any{map[string]any{"agent": "writer", "model": "claude-plan"}}},
		map[string]any{"version": testProgramId(51), "sidecar_id": testProgramId(8), "saved": "2026-12-20T09:00:00Z", "name": "Report", "description": "Writes"},
	}
	page["schedule"] = map[string]any{
		"schedule_id": testProgramId(12), "program_id": testProgramId(1), "runner": testProgramId(30), "zone": "UTC", "trigger": "daily 07:00",
		"state": sidecar.ProgramStateOffUnchecked, "unchecked_device": testProgramId(9),
	}
	page["shares"] = []any{
		map[string]any{"program_id": testProgramId(1), "share_id": "s1", "host": "studio", "audience": "anyone", "audience_now": "anyone",
			"state": sidecar.ProgramStateOffUnchecked, "unchecked_device": testProgramId(9)},
		map[string]any{"program_id": testProgramId(1), "share_id": "s2", "host": "studio", "audience": "anyone", "audience_now": ""},
	}
	return page
}

// The program, its schedule and the link that is off for the removed device say so and by which. The link that the
// network's setting shuts names none.
func TestProgramPageSaysWhatARemovedDeviceTurnedOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		source.pageNow = testProgramPageNotChecked()
		source.names = map[string]string{testProgramId(9): "Old laptop", testProgramId(8): "Studio"}
		app := newTestProgramApp(t, ownerCtx, source)
		app.vc.Start()
		defer app.vc.Close()
		page := app.settle().Page
		if page.NotChecked == nil || page.CanRun || page.CanSchedule || page.CanTrust || !page.Row.NotChecked || page.Row.CanSchedule {
			t.Fatalf("%+v of %+v", page.NotChecked, page)
		}
		connect.AssertEqual(t, []string{testProgramId(9), "Old laptop"}, []string{page.NotChecked.DeviceId, page.NotChecked.DeviceName})
		texts := page.NotChecked.Texts.getAll()
		if len(texts) != 2 || !texts[0].NotChecked || texts[0].DeviceName != "Old laptop" || texts[0].Description != "Writes more" ||
			texts[1].NotChecked || texts[1].DeviceName != "Studio" || texts[1].SavedAtMillis != time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC).UnixMilli() {
			t.Fatalf("texts %+v", texts)
		}
		if texts[0].Plans.Len() != 1 || *texts[0].Plans.Get(0) != (SidecarProgramTextPlan{Agent: "writer", Model: "claude-plan"}) || texts[1].Plans.Len() != 0 {
			t.Errorf("plans %+v, %+v", texts[0].Plans.getAll(), texts[1].Plans.getAll())
		}
		connect.AssertEqual(t, []string{testProgramId(9), "Old laptop"}, []string{page.Times.OffDeviceId, page.Times.OffDeviceName})
		links := page.Links.getAll()
		if len(links) != 2 || links[0].OffDeviceName != "Old laptop" || links[0].AudienceNow != "" || links[1].OffDeviceId != "" || links[1].OffDeviceName != "" {
			t.Errorf("links %+v", links)
		}

		// a program that nothing of is off for that asks for no names
		source.set(func(source *testProgramSource) {
			source.pageNow, source.namesCount = testProgramPage(), 0
		})
		app.vc.Refresh()
		if page := app.settle().Page; page.NotChecked != nil || page.Row.NotChecked {
			t.Errorf("a program whose text was checked says %+v", page.NotChecked)
		}
		source.set(func(source *testProgramSource) { connect.AssertEqual(t, 0, source.namesCount) })
	})
}

// One press keeps exactly the text that was shown, with the model of each agent that was, once. A version that was not
// shown is not sent, and neither is one that the person can't choose here.
func TestProgramKeepsATextThatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		source.pageNow = testProgramPageNotChecked()
		app := newTestProgramApp(t, ownerCtx, source)
		app.vc.Start()
		defer app.vc.Close()
		app.settle()

		app.vc.KeepText(testProgramId(52))
		app.settle()
		connect.AssertEqual(t, 0, len(source.called()))

		source.set(func(source *testProgramSource) { source.actErr = errors.New("synthetic") })
		app.vc.KeepText(testProgramId(51))
		snapshot := app.settle()
		connect.AssertEqual(t, []string{SidecarProgramActKeep, testProgramId(51), ""}, []string{snapshot.Failed, snapshot.FailedKey, snapshot.Making})

		source.set(func(source *testProgramSource) { source.actErr = nil })
		app.vc.KeepText(testProgramId(50))
		app.vc.KeepText(testProgramId(50))
		connect.AssertEqual(t, "", app.settle().Failed)
		connect.AssertEqual(t, []string{
			"keep " + testProgramId(51) + " null",
			"keep " + testProgramId(50) + ` {"writer":"claude-plan"}`,
		}, source.called())

		for name, change := range map[string]func(page map[string]any){
			"tagged for others": func(page map[string]any) { page["actions"], page["keep"] = []string{"stop"}, []any{} },
			"a model that can't be shown": func(page map[string]any) {
				page["keep"].([]any)[0].(map[string]any)["plans"] = []any{map[string]any{"agent": "writer", "model": "claude\u202eplan"}}
			},
		} {
			page := testProgramPageNotChecked()
			change(page)
			encoded, err := json.Marshal(page)
			if err != nil {
				t.Fatal(err)
			}
			notChecked := newSidecarProgramPage(encoded, testProgramId(1), time.Now()).NotChecked
			if notChecked == nil || notChecked.text(testProgramId(50)) != nil {
				t.Errorf("%s: %+v", name, notChecked)
			}
		}
	})
}
