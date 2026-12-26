//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_calendars_events_js.go -- ur.io's page program has no reader of events, so
// Calendars shows none there.

import (
	"context"
	"time"
)

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) events(ctx context.Context, start time.Time, end time.Time) (*sidecarCalendarAgenda, error) {
	return nil, errSidecarViewUnavailable
}
