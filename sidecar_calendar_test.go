//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarCalendarLinksProjectsOnlyDisplayMetadata(t *testing.T) {
	old, recent, readOnly, connection := sidecar.Id{1}, sidecar.Id{2}, sidecar.Id{3}, sidecar.Id{4}
	custody := &sidecar.DeviceSealedSecret{Entries: []*sidecar.DeviceSealEntry{
		{SidecarId: connection, Sealed: []byte("sealed-calendar-canary")},
	}}
	entries := []*sidecar.CalendarLinkEntry{
		{RepoId: old, Version: 17, Link: &sidecar.CalendarLink{
			Label: "family", Form: sidecar.CalendarLinkFormCaldav,
			Url:      "https://cal.invalid:8443/private-calendar-path/?key=private-query",
			Username: "private-user", Account: "https://cal.invalid/private-principal/", Secret: custody,
			Salt: []byte("private-target-salt"), Saved: &sidecar.CalendarLinkSaved{SidecarId: connection, AtMs: 1},
			Calendar: &sidecar.CalendarLinkCalendar{Name: "Family"}, TimeZone: "America/New_York", Writable: true, Default: true,
		}},
		{RepoId: recent, Link: &sidecar.CalendarLink{
			Label: "personal", Form: sidecar.CalendarLinkFormGoogle, Connection: &connection,
			Calendar: &sidecar.CalendarLinkCalendar{Name: "Personal", Id: "private-provider-id", Account: "private-account"},
			Writable: true, Default: true, Saved: &sidecar.CalendarLinkSaved{SidecarId: connection, AtMs: 2},
		}},
		{RepoId: readOnly, Link: &sidecar.CalendarLink{
			Label: "public-feed", Form: sidecar.CalendarLinkFormIcs, Url: "https://feeds.invalid", Secret: custody,
			Calendar: &sidecar.CalendarLinkCalendar{Name: "Holidays"},
		}},
	}
	want := fmt.Sprintf(`{"links":[{"repo_id":"%s","label":"family","form":"caldav","host":"cal.invalid","name":"Family","time_zone":"America/New_York","writable":true,"default":false},`+
		`{"repo_id":"%s","label":"personal","form":"google","name":"Personal","writable":true,"default":true},`+
		`{"repo_id":"%s","label":"public-feed","form":"ics","host":"feeds.invalid","name":"Holidays","writable":false,"default":false}]}`, old, recent, readOnly)
	if got, err := sidecarCalendarLinksJson(entries); err != nil || got != want {
		t.Fatalf("the calendar link reply differs from its display fields: %v", err)
	}
	if got, err := sidecarCalendarLinksJson(nil); err != nil || got != `{"links":[]}` {
		t.Fatalf("an empty store did not produce an empty links array: %v", err)
	}
}

func TestSidecarCalendarLinksDoesNotHideBackendRefusals(t *testing.T) {
	remote := newTestComputeDaemon(nil)
	if got, err := newSidecarCalendar(&sidecarComputeArgs{remote: remote}).Links(); got != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("a remote core without desktop calendar IPC did not refuse: %v", err)
	}
	if len(remote.taken()) != 0 {
		t.Fatal("the SDK called unimplemented desktop calendar IPC")
	}
	if got, err := newSidecarCalendar(&sidecarComputeArgs{}).Links(); got != "" || !errors.Is(err, errSidecarCalendarNoCore) {
		t.Fatalf("a missing local core was reported as an empty store: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := newSidecarCalendar(&sidecarComputeArgs{ctx: ctx, local: &sidecar.Sidecar{}}).Links(); got != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("a closed local Sidecar was reported as an empty store: %v", err)
	}
}
