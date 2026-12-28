//go:build !ios_extension

package sdk

// sidecar_view_zone.go -- the person's clock, for a list grouped by day. Go has
// no local zone on Android and none on the web, so the app gives it: by name,
// and by its offset now for where the name does not load.
//
// Where it does not, the offset stands for every day, so it is wrong once the
// clocks change. An app therefore gives the zone again at each Start, and when
// the device says that it changed.

import (
	"fmt"
	"time"
)

// The days a list groups by. A day further back is its month, as "2026-11".
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarDayToday     = "today"
	SidecarDayYesterday = "yesterday"
	// within the last week
	SidecarDayWeek = "week"
)

// The days up to today that are named by today, yesterday and this week.
const sidecarDayWeekCount = 7

// The zone an app gave, UTC until it does. A value: replaced, never changed.
type sidecarZone struct {
	name          string
	offsetSeconds int
	location      *time.Location
}

// The zone of an IANA name, or of the offset from UTC where the name is not
// known here.
func sidecarZoneOf(name string, offsetSeconds int) sidecarZone {
	zone := sidecarZone{name: name, offsetSeconds: offsetSeconds}
	if name != "" && name != "Local" {
		if location, err := time.LoadLocation(name); err == nil {
			zone.location = location
			return zone
		}
	}
	zone.location = time.FixedZone("", offsetSeconds)
	return zone
}

func (self sidecarZone) at(millis int64) time.Time {
	location := self.location
	if location == nil {
		location = time.UTC
	}
	return time.UnixMilli(millis).In(location)
}

// The day of a moment, seen from now. A clock ahead of this device's is today.
func (self sidecarZone) day(millis int64, nowMillis int64) string {
	then := self.at(millis)
	now := self.at(nowMillis)
	switch {
	case !then.Before(sidecarStartOfDay(now, 0)):
		return SidecarDayToday
	case !then.Before(sidecarStartOfDay(now, -1)):
		return SidecarDayYesterday
	case !then.Before(sidecarStartOfDay(now, 1-sidecarDayWeekCount)):
		return SidecarDayWeek
	}
	return fmt.Sprintf("%04d-%02d", then.Year(), int(then.Month()))
}

// When the day begins that is dayCount after the one of now. In a zone whose
// clocks go forward at midnight that day begins at one.
func sidecarStartOfDay(now time.Time, dayCount int) time.Time {
	start := time.Date(now.Year(), now.Month(), now.Day()+dayCount, 0, 0, 0, 0, now.Location())
	noon := time.Date(now.Year(), now.Month(), now.Day()+dayCount, 12, 0, 0, 0, now.Location())
	for start.Day() != noon.Day() {
		// a midnight that is not there is given as an hour before it
		start = start.Add(15 * time.Minute)
	}
	return start
}

// How long until the next day begins, when every day named from now moves on.
func (self sidecarZone) untilNextDay(nowMillis int64) time.Duration {
	now := self.at(nowMillis)
	return sidecarStartOfDay(now, 1).Sub(now)
}
