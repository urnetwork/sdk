//go:build !ios_extension

package sdk

// sidecar_view_zone_test.go -- the days of a list by the person's clock: over a
// change of the clocks, and where the zone's name does not load, as on the web.

import (
	"testing"
	"time"
)

func TestSidecarZoneDay(t *testing.T) {
	newYork := sidecarZoneOf("America/New_York", 0)
	utc := sidecarZoneOf("UTC", 0)
	at := func(year int, month time.Month, day int, hour int) int64 {
		return time.Date(year, month, day, hour, 0, 0, 0, time.UTC).UnixMilli()
	}
	// late on December 2 in New York
	now := at(2026, 12, 3, 2)
	for _, vector := range []struct {
		zone   sidecarZone
		millis int64
		day    string
	}{
		{newYork, at(2026, 12, 2, 23), SidecarDayToday},
		{utc, at(2026, 12, 2, 23), SidecarDayYesterday},
		{newYork, at(2026, 12, 2, 5), SidecarDayToday},
		{newYork, at(2026, 12, 2, 4), SidecarDayYesterday},
		{newYork, at(2026, 12, 1, 4), SidecarDayWeek},
		// a clock ahead of this one's
		{newYork, at(2026, 12, 6, 0), SidecarDayToday},
		{utc, at(2026, 11, 27, 0), SidecarDayWeek},
		{utc, at(2026, 11, 26, 23), "2026-11"},
		{utc, at(2025, 1, 1, 0), "2025-01"},
		// a zone no app has given
		{sidecarZone{}, at(2026, 12, 2, 23), SidecarDayYesterday},
	} {
		if day := vector.zone.day(vector.millis, now); day != vector.day {
			t.Errorf("%s in %q is %s, not %s", time.UnixMilli(vector.millis).UTC(), vector.zone.name, day, vector.day)
		}
	}
}

// The day before and the day after a change of the clocks are told apart at the
// true midnight, and the wait for the next one is the day's own length.
func TestSidecarZoneOverAClockChange(t *testing.T) {
	for _, vector := range []struct {
		zone string
		// the start of the day the clocks change, in UTC
		start  time.Time
		length time.Duration
	}{
		{"America/New_York", time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC), 23 * time.Hour},
		{"America/New_York", time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC), 25 * time.Hour},
		{"Europe/Berlin", time.Date(2026, 3, 28, 23, 0, 0, 0, time.UTC), 23 * time.Hour},
		// half an hour
		{"Australia/Lord_Howe", time.Date(2026, 10, 3, 13, 30, 0, 0, time.UTC), 23*time.Hour + 30*time.Minute},
		// at midnight itself, so the day begins at one
		{"Africa/Cairo", time.Date(2026, 4, 23, 22, 0, 0, 0, time.UTC), 23 * time.Hour},
		{"Africa/Cairo", time.Date(2026, 4, 22, 22, 0, 0, 0, time.UTC), 24 * time.Hour},
	} {
		zone := sidecarZoneOf(vector.zone, 0)
		start := vector.start.UnixMilli()
		if wait := zone.untilNextDay(start); wait != vector.length {
			t.Errorf("the day in %s from %s lasts %s, not %s", vector.zone, vector.start, wait, vector.length)
		}
		// a minute before the next day there is a minute to wait, and never none
		end := vector.start.Add(vector.length)
		if wait := zone.untilNextDay(end.Add(-time.Minute).UnixMilli()); wait != time.Minute {
			t.Errorf("a minute before the next day in %s there are %s to wait", vector.zone, wait)
		}
		now := end.Add(time.Hour).UnixMilli()
		for _, moment := range []struct {
			millis int64
			day    string
		}{
			{end.UnixMilli(), SidecarDayToday},
			{end.UnixMilli() - 1, SidecarDayYesterday},
			{start, SidecarDayYesterday},
			{start - 1, SidecarDayWeek},
		} {
			if day := zone.day(moment.millis, now); day != moment.day {
				t.Errorf("%s in %s is %s, not %s", time.UnixMilli(moment.millis).UTC(), vector.zone, day, moment.day)
			}
		}
	}
}

// Where the name does not load, the offset counts, on every day alike.
func TestSidecarZoneByItsOffset(t *testing.T) {
	start := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC).UnixMilli()
	for _, name := range []string{"Nowhere/None", "", "Local", "../etc"} {
		zone := sidecarZoneOf(name, -5*60*60)
		if _, offset := zone.at(start).Zone(); offset != -5*60*60 {
			t.Errorf("%q is %d s from UTC", name, offset)
		}
		if day := zone.day(start-1, start); day != SidecarDayYesterday {
			t.Errorf("the moment before midnight in %q is %s", name, day)
		}
		// the clocks change that day where the name is known
		if wait := zone.untilNextDay(start); wait != 24*time.Hour {
			t.Errorf("the day in %q lasts %s", name, wait)
		}
	}
	// given again after the change, it is right again
	if day := sidecarZoneOf("Nowhere/None", -4*60*60).day(start+23*60*60*1000, start+24*60*60*1000); day != SidecarDayToday {
		t.Errorf("after the change the new day is %s", day)
	}
}
