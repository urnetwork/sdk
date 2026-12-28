//go:build !ios_extension && !js

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The card says the day, then that it has come, and names the ways out that this app has.
func TestStoragePlanEndCard(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	status := func(id string, deletes time.Duration, canMoveHome bool) *SidecarStorageStatus {
		status := &SidecarStorageStatus{PlanEndId: id, PlanEndedAtMillis: now.Add(-time.Hour).UnixMilli(), PlanEndByteCount: 7, CanMoveHome: canMoveHome}
		if deletes != 0 {
			status.PlanEndDeletesAtMillis = now.Add(deletes).UnixMilli()
		}
		return status
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		name    string
		status  *SidecarStorageStatus
		stateId string
		days    int64
		inBar   bool
		lines   []string
		buttons []string
	}{
		{"60 days left", status("kept", 60*day, true), "kept", 60, false,
			[]string{"storage_end_title", "storage_end_kept", "storage_end_days", "storage_end_what", "storage_end_read_only"}, []string{"open_home", "open_takeout", "open_plan"}},
		{"a day and an hour left", status("kept", day+time.Hour, false), "kept", 2, true,
			[]string{"storage_end_title", "storage_end_kept", "storage_end_days", "storage_end_what", "storage_end_read_only"}, []string{"open_takeout", "open_plan"}},
		{"the day has come", status("kept", -time.Hour, true), "kept", 0, true,
			[]string{"storage_end_title", "storage_end_today", "storage_end_what", "storage_end_read_only"}, []string{"open_home", "open_takeout", "open_plan"}},
		{"moving", status("moving", 0, true), "moving", 0, false, []string{"storage_end_title", "storage_end_moving"}, nil},
		{"deleted", status("deleted", 0, false), "deleted", 0, false, []string{"storage_end_title", "storage_end_deleted"}, nil},
		{"a state of a later server", status("later", 0, true), "held", 0, false,
			[]string{"storage_end_title", "storage_end_held", "storage_end_what", "storage_end_read_only"}, []string{"open_home", "open_takeout", "open_plan"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			end := sidecarStoragePlanEndOf(c.status, now)
			var lines, buttons []string
			for _, line := range end.Lines.getAll() {
				lines = append(lines, line.WordId)
			}
			for _, button := range end.Buttons.getAll() {
				buttons = append(buttons, button.ActionId)
			}
			connect.AssertEqual(t, c.stateId, end.StateId)
			connect.AssertEqual(t, c.days, end.DaysLeft)
			connect.AssertEqual(t, c.inBar, end.InBar)
			connect.AssertEqual(t, c.lines, lines)
			connect.AssertEqual(t, c.buttons, buttons)
		})
	}
	if end := sidecarStoragePlanEndOf(&SidecarStorageStatus{}, now); end != nil {
		t.Error("a network with a plan has a card")
	}
}

// The bar takes the plan's end within its last 14 days, on every device, and a move that
// runs stands before it.
func TestStorageBarPlanEnd(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	day := 24 * time.Hour.Milliseconds()
	for _, c := range []struct {
		deletesAtMillis int64
		kindId          string
		endsAtMillis    int64
	}{
		{now + 15*day, "none", 0}, {now + 13*day, "plan_end", now + 13*day}, {now - day, "plan_end", 0}, {0, "none", 0},
	} {
		read, ok := sidecarStorageBarReadOf(&SidecarStorageStatus{PlanEndId: "kept", PlanEndDeletesAtMillis: c.deletesAtMillis}, nil, false, now)
		if !ok {
			t.Fatal("the bar did not read")
		}
		bar := sidecarStorageBarAnswer{Kind: sidecarStorageBarNone}
		if read.source != "" {
			bar, _ = read.project(now)
		}
		connect.AssertEqual(t, c.kindId, bar.Kind)
		connect.AssertEqual(t, c.endsAtMillis, bar.EndsAtMillis)
	}
}
