//go:build !ios_extension && !js

package sdk

// Calendar()'s links (sidecar_calendar.go; MAILCAL-M13-04; DESIGN-COMPUTE §15.3, §23.6) on the remote backend: Links
// answers the daemon's views, which carry no secret, user name or ics path; CheckLink sends the check unconfirmed;
// SetLink, RemoveLink and SetDefault send their Confirm methods confirmed, the person's act in the app's UI, and answer a
// refusal as an error naming its code; a request that does not read sends nothing. Synthetic values only.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The canary secret the requests carry, which no answer may hold.
const testSidecarCalendarSecret = "app-password-canary-0f0f"

// The views the daemon answers: an ics link by its host alone, and a caldav link.
func testSidecarCalendarViews() []*sidecar.CalendarLinkView {
	return []*sidecar.CalendarLinkView{
		{RepoId: sidecar.NewId(), Label: "holidays", Form: sidecar.CalendarLinkFormIcs, Host: "ics.calendar.example", Calendar: "Holidays",
			Egress: sidecar.AclComputeEgressAuto},
		{RepoId: sidecar.NewId(), Label: "personal", Form: sidecar.CalendarLinkFormCaldav, Host: "caldav.calendar.example", Calendar: "Personal",
			Writable: true, Default: true, Egress: sidecar.AclComputeEgressAuto},
	}
}

// Links answers the daemon's views unconfirmed, with no secret, user name or path in them.
func TestSidecarCalendarLinksNoSecret(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodCalendarLinkLs: testSidecarCalendarViews()})
	linksJson, err := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil).Links()
	if err != nil {
		t.Fatal(err)
	}
	views := []*sidecar.CalendarLinkView{}
	if err := json.Unmarshal([]byte(linksJson), &views); err != nil || len(views) != 2 || views[1].Label != "personal" || !views[1].Default {
		t.Fatalf("the links read %s: %v", linksJson, err)
	}
	for _, never := range []string{"secret", "username", "private-", "/dav/"} {
		if strings.Contains(linksJson, never) {
			t.Errorf("the links name %q: %s", never, linksJson)
		}
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodCalendarLinkLs || calls[0].confirmed {
		t.Errorf("the calls: %+v", calls)
	}
}

// The native member-bound call refuses an invalid or missing identity. It never sends the daemon's unscoped method.
func TestSidecarCalendarLinksForMemberRefusesUnboundRead(t *testing.T) {
	memberId := sidecar.NewId().String()
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodCalendarLinkLs: testSidecarCalendarViews()})
	remote := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	for _, invalid := range []string{"", "malformed", (sidecar.Id{}).String()} {
		if answer, err := remote.LinksForMember(invalid); answer != "" || !errors.Is(err, errSidecarCalendarRequest) {
			t.Fatalf("an invalid ID returned %q and %v", answer, err)
		}
	}
	if answer, err := remote.LinksForMember(memberId); answer != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("a daemon-backed scoped call returned %q and %v", answer, err)
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Fatal("a scoped request reached the daemon")
	}
	if answer, err := remote.Links(); err != nil || !strings.Contains(answer, `"label":"holidays"`) {
		t.Fatalf("the legacy daemon list returned %q and %v", answer, err)
	}
	if calls := daemon.taken(); len(calls) != 1 || calls[0].method != sidecarControlMethodCalendarLinkLs || calls[0].confirmed {
		t.Fatalf("the legacy list sent %+v", calls)
	}

	local := newSidecarCalendar(&sidecarComputeArgs{local: &sidecar.Sidecar{}}, nil)
	if answer, err := local.LinksForMember(memberId); err != nil || answer != `{"refusal":{"code":"refused"}}` {
		t.Fatalf("a native read without admission returned %q and %v", answer, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	closed := newSidecarCalendar(&sidecarComputeArgs{ctx: ctx, local: &sidecar.Sidecar{}}, nil)
	if answer, err := closed.LinksForMember(memberId); answer != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled native read returned %q and %v", answer, err)
	}
}

// CheckLink sends the check unconfirmed and answers what it found; SetLink sends the save confirmed with the secret
// from the app's secure field; a refusal answers as an error naming its code; a request with a field the sdk does not
// name, or no secret, sends nothing.
func TestSidecarCalendarSetLinkConfirmed(t *testing.T) {
	check := &sidecar.CalendarLinkCheck{Label: "personal", Form: sidecar.CalendarLinkFormCaldav, Host: "caldav.calendar.example", Ready: true,
		Notice: "A calendar link is a read-only address or a credential that writes."}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarLinkCheck: check,
		sidecarControlMethodCalendarLinkSet:   &sidecar.CalendarLinkSaveResult{Check: check, Link: testSidecarCalendarViews()[1]},
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	request := `{"label":"personal","form":"caldav","address":"caldav.calendar.example","username":"person","secret":"` + testSidecarCalendarSecret + `"}`
	checkJson, err := calendar.CheckLink(request)
	if err != nil || !strings.Contains(checkJson, "read-only address or a credential that writes") || strings.Contains(checkJson, testSidecarCalendarSecret) {
		t.Fatalf("the check: %s, %v", checkJson, err)
	}
	if err := calendar.SetLink(request); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodCalendarLinkCheck || calls[0].confirmed ||
		calls[1].method != sidecarControlMethodCalendarLinkSet || !calls[1].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecar.DaemonCalendarLinkParams{}
	if err := json.Unmarshal(calls[1].params, params); err != nil || params.Secret != testSidecarCalendarSecret || params.Label != "personal" {
		t.Errorf("set's params: %s", calls[1].params)
	}

	refused := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarLinkSet: &sidecar.DaemonCalendarRefusalReply{Refusal: &sidecar.DaemonCalendarRefusal{Code: string(sidecar.CalendarCodeLinkRejected)}},
	})
	err = newSidecarCalendar(&sidecarComputeArgs{remote: refused}, nil).SetLink(request)
	var refusal *sidecarCalendarRefusalError
	if !errors.As(err, &refusal) || refusal.code != string(sidecar.CalendarCodeLinkRejected) || strings.Contains(err.Error(), testSidecarCalendarSecret) {
		t.Errorf("a rejected link: %v", err)
	}
	empty := newTestComputeDaemon(map[string]any{})
	for _, bad := range []string{`{"label":"personal","form":"caldav"}`, `{"label":"personal","secret":"x","password":"y"}`, `not json`} {
		if err := newSidecarCalendar(&sidecarComputeArgs{remote: empty}, nil).SetLink(bad); !errors.Is(err, errSidecarCalendarRequest) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if calls := empty.taken(); len(calls) != 0 {
		t.Errorf("a bad request sent %+v", calls)
	}
}

// RemoveLink and SetDefault send their Confirm methods confirmed with the label; an empty label sends nothing.
func TestSidecarCalendarRemoveAndDefaultConfirmed(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarLinkRm:      &sidecar.CalendarLinkRemoved{Label: "personal"},
		sidecarControlMethodCalendarLinkDefault: testSidecarCalendarViews()[1],
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	if err := calendar.RemoveLink("personal"); err != nil {
		t.Fatal(err)
	}
	if err := calendar.SetDefault("personal"); err != nil {
		t.Fatal(err)
	}
	if err := calendar.RemoveLink(""); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("an empty label: %v", err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodCalendarLinkRm || !calls[0].confirmed ||
		calls[1].method != sidecarControlMethodCalendarLinkDefault || !calls[1].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecar.DaemonCalendarLabelParams{}
	if err := json.Unmarshal(calls[0].params, params); err != nil || params.Label != "personal" {
		t.Errorf("rm's params: %s", calls[0].params)
	}
}

// Reconcile sends the Confirm method confirmed, with the approval, the index and the answer, under the root's method
// name and params; a refusal answers an error naming its code; a request that does not read sends nothing.
func TestSidecarCalendarReconcileConfirmed(t *testing.T) {
	if sidecarControlMethodCalendarReconcile != sidecar.DaemonMethodCalendarReconcile {
		t.Fatalf("the method %q is not the root's %q", sidecarControlMethodCalendarReconcile, sidecar.DaemonMethodCalendarReconcile)
	}
	own, _ := json.Marshal(&sidecarCalendarReconcileParams{Network: "n", ApprovalId: "a", Index: 3, Applied: true})
	root, _ := json.Marshal(&sidecar.DaemonCalendarReconcileParams{Network: "n", ApprovalId: "a", Index: 3, Applied: true})
	if string(own) != string(root) {
		t.Fatalf("the params %s are not the root's %s", own, root)
	}
	approvalId := sidecar.NewId().String()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarReconcile: &sidecar.CalendarWriteAnswer{Index: 2, State: "done"},
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	if err := calendar.Reconcile(approvalId, 2, true); err != nil {
		t.Fatal(err)
	}
	if err := calendar.Reconcile("not an id", 2, true); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("a bad id: %v", err)
	}
	if err := calendar.Reconcile(approvalId, 1<<32, true); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("an index past any event's: %v", err)
	}
	if err := calendar.Reconcile(approvalId, -1, false); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("a negative index: %v", err)
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodCalendarReconcile || !calls[0].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecar.DaemonCalendarReconcileParams{}
	if err := json.Unmarshal(calls[0].params, params); err != nil || params.ApprovalId != approvalId || params.Index != 2 || !params.Applied {
		t.Errorf("the params: %s", calls[0].params)
	}
	refused := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarReconcile: &sidecar.DaemonCalendarRefusalReply{Refusal: &sidecar.DaemonCalendarRefusal{Code: "reconcile_required"}},
	})
	if err := newSidecarCalendar(&sidecarComputeArgs{remote: refused}, nil).Reconcile(approvalId, 0, false); err == nil ||
		!strings.Contains(err.Error(), "reconcile_required") {
		t.Errorf("a refusal: %v", err)
	}
}

// A google or microsoft link's request carries no secret and names its connection: CheckLink sends it unconfirmed and
// SetLink confirmed, the form, the connection's label and the calendar's id in the daemon's params; one with a secret,
// or a caldav link without one, sends nothing.
func TestSidecarCalendarOauthLinkRequests(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarLinkCheck: &sidecar.CalendarLinkCheck{Label: "outlook", Form: sidecar.CalendarLinkFormMicrosoft, Connection: "work"},
		sidecarControlMethodCalendarLinkSet:   &sidecar.CalendarLinkSaveResult{Link: &sidecar.CalendarLinkView{Label: "outlook"}},
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	if _, err := calendar.CheckLink(`{"label":"outlook","form":"microsoft","connection":"work"}`); err != nil {
		t.Fatal(err)
	}
	if err := calendar.SetLink(`{"label":"outlook","form":"microsoft","connection":"work","calendar":"calendar-one"}`); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"label":"outlook","form":"microsoft","secret":"` + testSidecarCalendarSecret + `"}`,
		`{"label":"personal","form":"caldav","address":"caldav.calendar.example","username":"bo"}`,
	} {
		if _, err := calendar.CheckLink(invalid); !errors.Is(err, errSidecarCalendarRequest) {
			t.Errorf("%s: %v", invalid, err)
		}
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].confirmed || !calls[1].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecar.DaemonCalendarLinkParams{}
	if err := json.Unmarshal(calls[1].params, params); err != nil || params.Form != sidecar.CalendarLinkFormMicrosoft ||
		params.Connection != "work" || params.Calendar != "calendar-one" || params.Secret != "" {
		t.Fatalf("the save's params: %s", calls[1].params)
	}
}
