//go:build !ios_extension && !js

// The person's calendar links and events for the apps, never a link's secret (DESIGN-COMPUTE §15.3, §23).
// Links reads the embedded core's verified EVS state. Desktop control IPC and the other calendar methods are not here
// yet. The link view never opens a calendar credential or contacts its provider.

package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

var errSidecarCalendarNoCore = errors.New("calendar: this Sidecar has no local core")

// The person's calendar links and events for the apps, never a link's secret. Made once per Sidecar, at Calendar()'s
// first call; safe for concurrent use.
type SidecarCalendar struct {
	// the Sidecar's ctx and backends, which its methods call
	args *sidecarComputeArgs
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarCalendar(args *sidecarComputeArgs) *SidecarCalendar {
	return &SidecarCalendar{args: args}
}

// A link's display metadata. Do not marshal CalendarLinkEntry or CalendarLink, which hold account and custody fields.
type sidecarCalendarLinkView struct {
	RepoId   string                   `json:"repo_id"`
	Label    string                   `json:"label"`
	Form     sidecar.CalendarLinkForm `json:"form"`
	Host     string                   `json:"host,omitempty"`
	Name     string                   `json:"name"`
	TimeZone string                   `json:"time_zone,omitempty"`
	Writable bool                     `json:"writable"`
	Default  bool                     `json:"default"`
}

// Links returns the person's calendar settings as JSON. It reports link metadata, not provider events.
// A remote Sidecar returns ErrSidecarComputeNotBuilt until the daemon's calendar control method is implemented.
func (self *SidecarCalendar) Links() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil || self.args.local == nil {
			if self.args != nil && self.args.remote != nil {
				return "", ErrSidecarComputeNotBuilt
			}
			return "", errSidecarCalendarNoCore
		}
		ctx := self.args.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		store, err := self.args.local.CalendarLinkStore()
		if err != nil {
			return "", err
		}
		entries, err := store.List(ctx)
		if err != nil {
			return "", err
		}
		return sidecarCalendarLinksJson(entries)
	})
}

func sidecarCalendarLinksJson(entries []*sidecar.CalendarLinkEntry) (string, error) {
	links := make([]sidecarCalendarLinkView, 0, len(entries))
	defaultEntry := sidecar.CalendarLinkDefault(entries)
	for _, entry := range entries {
		link := entry.Link
		links = append(links, sidecarCalendarLinkView{
			RepoId: entry.RepoId.String(), Label: link.Label, Form: link.Form, Host: link.Host(),
			Name: link.Calendar.Name, TimeZone: link.TimeZone, Writable: link.Writable, Default: entry == defaultEntry,
		})
	}
	data, err := json.Marshal(struct {
		Links []sidecarCalendarLinkView `json:"links"`
	}{Links: links})
	return string(data), err
}
