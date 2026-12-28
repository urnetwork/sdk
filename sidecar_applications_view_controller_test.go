//go:build !ios_extension && !sidecar_page && !sidecar_http && !js

package sdk

// sidecar_applications_view_controller_test.go -- the applications that a person allowed: what is ended is what was
// asked about and whose it is, an answer that didn't come is never said to be an end, and what the end doesn't reach
// is said.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testApplicationOwn   = "00000000-0000-4000-8000-000000000501"
	testApplicationOther = "00000000-0000-4000-8000-000000000502"
)

func testApplication(clientId string, name string, userId string, minute int) map[string]any {
	return map[string]any{
		"client_id": clientId, "client_name": name, "redirect_host": clientId + ".example", "redirect_type": "web", "verified": false,
		"scopes": []string{"openid", "mcp:read"}, "approve_time": time.Date(2026, 12, 1, 0, minute, 0, 0, time.UTC),
		"user_id": userId, "email": "p@example.com", "own": userId == testApplicationOwn,
	}
}

// The applications that a test sets. Safe for concurrent use.
type testApplicationsSource struct {
	t         *testing.T
	stateLock sync.Mutex
	listed    []map[string]any
	answer    string
	err       error
	ended     []string
}

func (self *testApplicationsSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testApplicationsSource) applications(ctx context.Context) (*apiApplicationsResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	result := &apiApplicationsResult{}
	return result, json.Unmarshal([]byte(sidecarTestJson(self.t, map[string]any{"applications": self.listed})), result)
}

func (self *testApplicationsSource) endApplication(ctx context.Context, args *apiApplicationRevokeArgs) (*apiApplicationRevokeResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.ended = append(self.ended, args.UserId.String()+" "+args.ClientId)
	if self.err != nil {
		return nil, self.err
	}
	result := &apiApplicationRevokeResult{}
	return result, json.Unmarshal([]byte(self.answer), result)
}

func openTestApplications(t *testing.T, source *testApplicationsSource) *SidecarApplicationsViewController {
	view := newSidecarApplicationsViewController(t.Context(), source, &testTeamMember{}, defaultSidecarConnectedAppsViewSettings())
	view.Start()
	testConnectedAppsSettle()
	return view
}

func testApplicationNames(snapshot *SidecarApplicationsSnapshot) string {
	names := []string{}
	for _, row := range snapshot.Rows.getAll() {
		names = append(names, row.Name)
	}
	return strings.Join(names, " ")
}

func TestSidecarApplicationsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &testApplicationsSource{t: t, answer: `{"ended":true,"remains":{"mcp_enclave":true,"resources":[{"resource":"https://mcp.example/x","until_time":"2026-12-01T01:00:00Z"}]}}`}
		source.listed = []map[string]any{testApplication("a", "Older", testApplicationOwn, 1), testApplication("a", "Theirs", testApplicationOther, 2)}
		view := openTestApplications(t, source)
		defer view.Close()

		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, testApplicationNames(snapshot), "Theirs Older")
		theirs := snapshot.Rows.getAll()[0]
		connect.AssertEqual(t, theirs.Address, "a.example")
		connect.AssertEqual(t, theirs.Own, false)

		// nothing is asked about with no application open
		view.OpenEnd()
		view.OpenApplication(theirs.Key)
		testConnectedAppsSettle()
		connect.AssertEqual(t, view.GetSnapshot().End == nil, true)

		// the same application of two people is two, and the one that was asked about is ended. An answer that didn't
		// come is no end, and nothing is sent again by itself
		view.OpenEnd()
		testConnectedAppsSettle()
		end := view.GetSnapshot().End
		connect.AssertEqual(t, end.StateId, SidecarApplicationEndConfirm)
		source.set(func() { source.err = errors.New("no answer") })
		view.ConfirmEnd(end.Id + 1)
		view.ConfirmEnd(end.Id)
		testConnectedAppsSettle()
		connect.AssertEqual(t, view.GetSnapshot().End.StateId, SidecarApplicationEndUnconfirmed)
		connect.AssertEqual(t, strings.Join(source.ended, ","), testApplicationOther+" a")

		source.set(func() { source.err, source.listed = nil, source.listed[:1] })
		view.ConfirmEnd(end.Id)
		testConnectedAppsSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.End.StateId, SidecarApplicationEndDone)
		connect.AssertEqual(t, snapshot.End.McpEnclaveRemains, true)
		connect.AssertEqual(t, snapshot.End.Remaining.getAll()[0].Address, "mcp.example")
		connect.AssertEqual(t, snapshot.Application == nil, true)
		connect.AssertEqual(t, testApplicationNames(snapshot), "Older")
		connect.AssertEqual(t, len(source.ended), 2)

		// a person who may not end it is told so
		source.set(func() { source.err = &connect.HttpStatusError{StatusCode: 403} })
		view.CloseEnd(end.Id)
		view.OpenApplication(snapshot.Rows.getAll()[0].Key)
		view.OpenEnd()
		testConnectedAppsSettle()
		view.ConfirmEnd(view.GetSnapshot().End.Id)
		testConnectedAppsSettle()
		connect.AssertEqual(t, view.GetSnapshot().End.StateId, SidecarApplicationEndNotAllowed)
	})
}

// A question about an application that was allowed anew, with other access, is not one about it any more.
func TestSidecarApplicationsEndOfWhatWasShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &testApplicationsSource{t: t, answer: `{"ended":true}`, listed: []map[string]any{testApplication("a", "One", testApplicationOwn, 1)}}
		view := openTestApplications(t, source)
		defer view.Close()
		view.OpenApplication(view.GetSnapshot().Rows.getAll()[0].Key)
		view.OpenEnd()
		testConnectedAppsSettle()
		id := view.GetSnapshot().End.Id
		source.set(func() {
			changed := testApplication("a", "One", testApplicationOwn, 3)
			changed["scopes"] = []string{"mcp:enclave"}
			source.listed = []map[string]any{changed}
		})
		view.Refresh()
		testConnectedAppsSettle()
		connect.AssertEqual(t, view.GetSnapshot().End == nil, true)
		view.ConfirmEnd(id)
		testConnectedAppsSettle()
		connect.AssertEqual(t, len(source.ended), 0)
	})
}

// An answer that can't be shown whole is none, and a long list is read in windows and searched.
func TestSidecarApplicationsList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &testApplicationsSource{t: t}
		for i := range 500 {
			source.listed = append(source.listed, testApplication("c"+strconv.Itoa(i), "App "+strconv.Itoa(i), testApplicationOwn, i))
		}
		view := openTestApplications(t, source)
		defer view.Close()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.Count, int64(500))
		if len(snapshot.Rows.getAll()) == 0 || 200 < len(snapshot.Rows.getAll()) || snapshot.Rows.getAll()[0].Name != "App 499" {
			t.Fatalf("%d rows", len(snapshot.Rows.getAll()))
		}
		view.SetQuery("app 73")
		testConnectedAppsSettle()
		connect.AssertEqual(t, testApplicationNames(view.GetSnapshot()), "App 73")

		source.set(func() { source.listed = append(source.listed, map[string]any{"client_id": ""}) })
		view.Refresh()
		testConnectedAppsSettle()
		read := view.GetSnapshot().Read
		if read.ErrorId == "" && read.Stale == "" {
			t.Fatalf("%+v", read)
		}
	})
}
