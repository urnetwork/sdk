//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The Team's projects, and a teammate's request on Pending approvals, over ur daemon: each call as the daemon takes it,
// and its replies as the page has them.

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The names here are ur's, which registers the calls.
func TestSidecarTeamProjectsCallTheDaemonsMethods(t *testing.T) {
	declarations := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "directory_cmd.go"))
	for own, name := range map[string]string{
		sidecarControlMethodDirectoryProjects:  "urMethodDirectoryProjects",
		sidecarControlMethodDirectoryRequests:  "urMethodDirectoryRequests",
		sidecarControlMethodDirectoryCancel:    "urMethodDirectoryCancel",
		sidecarControlMethodDirectoryAccessEnd: "urMethodDirectoryEnd",
	} {
		if !strings.Contains(declarations[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, declarations[name])
		}
	}
	for own, name := range map[string]string{
		sidecarControlMethodDirectoryAsk:  sidecar.DaemonMethodDirectoryRequest,
		sidecarControlMethodDirectoryShow: sidecar.DaemonMethodDirectoryAnnounce,
		sidecarControlMethodDirectoryHide: sidecar.DaemonMethodDirectoryRevoke,
	} {
		if own != name {
			t.Errorf("%s is the daemon's %s", own, name)
		}
	}
	for declaration, fields := range map[string][]string{
		"urDirectoryProjectsParams": {`json:"network,omitempty"`, `json:"repo_id,omitempty"`, `json:"untrusted,omitempty"`},
		"urDirectoryProjectsReply":  {`json:"projects"`},
		"urDirectoryRequestsParams": {`json:"network,omitempty"`, `json:"mine,omitempty"`, `json:"incoming,omitempty"`, `json:"untrusted,omitempty"`},
		"urDirectoryRequestsReply":  {`json:"requests"`},
		"urDirectoryRequestItem":    {`json:"stub,omitempty"`, `json:"names,omitempty"`},
		"urDirectoryIdParams":       {`json:"network,omitempty"`, `json:"id"`},
		"urDirectoryAccessParams":   {`json:"network,omitempty"`, `json:"repo_id"`, `json:"subject,omitzero"`},
	} {
		for _, field := range fields {
			if !strings.Contains(declarations[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}

// A daemon that answers each method of answers with its value, and an owner over it.
func testProjectsOverADaemon(t *testing.T, answer func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool)) (*Sidecar, *testRemoteDaemon) {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = answer
	daemon.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	return owner, daemon
}

// The projects come with the person's own question and access, and every act goes as the person's: asked with an end that
// the question itself doesn't outlive.
func TestSidecarTeamProjectsOverADaemon(t *testing.T) {
	repoId, memberId, requestId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	project := &sidecar.TeamProject{
		RepoId: repoId, Name: "notes\u202e", Shown: true, Offered: true, MemberId: memberId, MemberName: "ana@example.com", DeviceName: "Laptop",
		Open: true, Read: true, MayRead: true, Named: true, UntilMillis: 9,
		Request: &sidecar.TeamProjectRequest{RequestId: requestId, State: sidecar.DirectoryRequestApproved, Role: uint32(protocol.RepoGrantRole_REPO_GRANT_ROLE_READER), AccessUntilMillis: 9},
	}
	refusal := ""
	sent := map[string]map[string]any{}
	owner, daemon := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !strings.HasPrefix(request.Method, "directory.") {
			return nil, nil, false
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Error(err)
		}
		params["confirmed"] = request.UrConfirmed
		sent[request.Method] = params
		if refusal != "" {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refusal}, true
		}
		if request.Method == sidecarControlMethodDirectoryProjects {
			return map[string]any{"projects": []any{nil, project}}, nil, true
		}
		return map[string]any{}, nil, true
	})
	source := &sidecarTeamProjectsCoreSource{owner: owner, settings: defaultSidecarTeamProjectsSourceSettings()}
	reading, err := source.read(t.Context(), repoId.String())
	if err != nil || len(reading.projects) != 1 || reading.page == nil {
		t.Fatalf("read %+v, %v", reading, err)
	}
	if fact := reading.projects[0]; fact.name != "notes" || fact.personName != "ana@example.com" || !fact.named || fact.untilMillis != 9 ||
		fact.request.id != requestId.String() || fact.request.accessId != SidecarAccessReader || fact.stateId(time.UnixMilli(1)) != SidecarTeamProjectAllowed {
		t.Errorf("a project: %+v", fact)
	}
	if params := sent[sidecarControlMethodDirectoryProjects]; params["untrusted"] != "include" || params["confirmed"] != false {
		t.Errorf("the read asks %v", params)
	}

	began := time.Now()
	if err := source.ask(t.Context(), sidecarTeamProjectAsking{repoId: repoId.String(), accessId: SidecarAccessReader, hours: 1, reason: "why"}); err != nil {
		t.Fatal(err)
	}
	asked := sent[sidecarControlMethodDirectoryAsk]
	until, _ := asked["grant_expires_millis"].(float64)
	if asked["target"] != "repo:"+repoId.String() || asked["role"] != SidecarAccessReader || asked["reason"] != "why" || asked["confirmed"] != true ||
		asked["lifetime_millis"] != float64(time.Hour.Milliseconds()) || int64(until) < began.Add(time.Hour).UnixMilli() {
		t.Errorf("it asks %v", asked)
	}
	for method, act := range map[string]func() error{
		sidecarControlMethodDirectoryCancel:    func() error { return source.takeBack(t.Context(), requestId.String()) },
		sidecarControlMethodDirectoryShow:      func() error { return source.setShown(t.Context(), repoId.String(), "Notes", true) },
		sidecarControlMethodDirectoryHide:      func() error { return source.setShown(t.Context(), repoId.String(), "Notes", false) },
		sidecarControlMethodDirectoryAccessEnd: func() error { return source.endAccess(t.Context(), repoId.String(), memberId.String()) },
	} {
		if err := act(); err != nil {
			t.Errorf("%s: %v", method, err)
		}
		if params := sent[method]; params == nil || params["confirmed"] != (method != sidecarControlMethodDirectoryCancel) {
			t.Errorf("%s was sent %v", method, params)
		}
	}
	if sent[sidecarControlMethodDirectoryAccessEnd]["subject"] != memberId.String() || sent[sidecarControlMethodDirectoryShow]["display_name"] != "Notes" {
		t.Errorf("sent %v", sent)
	}

	for text, id := range map[string]string{
		sidecar.ErrDirectoryRequestLimit.Error() + ": 5 are open": SidecarTeamProjectErrorLimit,
		sidecar.ErrDirectoryRequestsClosed.Error():                SidecarTeamProjectErrorClosed,
		sidecar.ErrRepoAccessAdmin.Error():                        SidecarTeamProjectErrorElsewhere,
		sidecar.ErrRepoAccessGone.Error():                         SidecarTeamProjectErrorGone,
		sidecar.ErrDirectoryNone.Error():                          SidecarTeamProjectErrorOff,
		sidecar.ErrSidecarActPending.Error():                      SidecarTeamProjectErrorUnsure,
		"something else":                                          SidecarTeamProjectErrorFailed,
	} {
		func() {
			daemon.stateLock.Lock()
			defer daemon.stateLock.Unlock()
			refusal = text
		}()
		if err := source.endAccess(t.Context(), repoId.String(), memberId.String()); sidecarTeamProjectErrorIdOf(err) != id {
			t.Errorf("%q is %q", text, sidecarTeamProjectErrorIdOf(err))
		}
	}
	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		refusal = sidecar.ErrDirectoryNone.Error()
	}()
	if _, err := source.read(t.Context(), ""); err != errSidecarViewUnavailable {
		t.Errorf("a Team with none of it: %v", err)
	}
}

// A teammate's request on Pending approvals says who asks, for what and what a yes replaces, and is approved for less time
// than was asked, never for more. A no carries no end.
func TestSidecarAccessRequestIsDecidedForLessTime(t *testing.T) {
	requestId, repoId, memberId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	now := time.Now()
	asked := &sidecarDirectoryAsked{
		Stub: &sidecar.DirectoryRequestStub{
			RequestId: requestId.String(), RequesterSidecarId: sidecar.NewId().String(), State: "pending", TargetKind: SidecarAccessTargetRepo, Target: repoId.String(),
			Access: SidecarAccessReader, Subject: memberId.String(), SubjectIsMember: true, FiledBy: "person", Decidable: true,
			GrantExpiresMillis: now.Add(48 * time.Hour).UnixMilli(), Untrusted: map[string]string{"reason": "to read the plan"},
		},
		Names: &sidecar.DirectoryRequestNames{
			MemberId: memberId, MemberName: "ana@example.com", DeviceName: "Ana's laptop", ProjectName: "Notes",
			Stands: &sidecar.RepoAccessRow{Subject: memberId, SubjectIsMember: true, MemberId: memberId, Role: protocol.RepoGrantRole_REPO_GRANT_ROLE_WRITER},
		},
	}
	decided := map[string]map[string]any{}
	owner, _ := testProjectsOverADaemon(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList, sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []any{}}, nil, true
		case sidecarControlMethodDirectoryRequests:
			return map[string]any{"requests": []any{asked}, "untrusted": true}, nil, true
		case sidecarControlMethodDirectoryApprove, sidecarControlMethodDirectoryDeny:
			params := map[string]any{}
			if err := json.Unmarshal(request.Params, &params); err != nil || !request.UrConfirmed {
				t.Errorf("%s: confirmed %t, %s", request.Method, request.UrConfirmed, request.Params)
			}
			decided[request.Method] = params
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	})
	source := &sidecarApprovalsCoreSource{owner: owner}
	cards, err := source.pending(t.Context())
	if err != nil || len(cards) != 1 {
		t.Fatalf("%d cards, %v", len(cards), err)
	}
	card := cards[0]
	access := card.detail.Access.copied(0, now)
	if access.PersonName != "ana@example.com" || access.DeviceName != "Ana's laptop" || access.ProjectName != "Notes" || access.AccessId != SidecarAccessReader ||
		access.OneDevice || access.HourChoices.Len() != 2 || !access.Replaces || access.ReplacesAccessId != SidecarAccessWriter || access.ReplacesUntilMillis != 0 || !access.ReplacesMore {
		t.Fatalf("it says %+v", access)
	}
	if card.row.Subject != "Notes" || !card.detail.CanApprove || !card.detail.CanDeny {
		t.Errorf("the row %+v", card.row)
	}
	given := *card
	given.accessHours = 1
	if answer, err := source.decide(t.Context(), &given, SidecarDecisionApprove, nil); err != nil || answer.outcomeId != SidecarApprovalsOutcomeDone {
		t.Fatalf("approved for an hour: %+v, %v", answer, err)
	}
	approved := decided[sidecarControlMethodDirectoryApprove]
	if until, _ := approved["grant_expires_millis"].(float64); approved["request_id"] != requestId.String() ||
		int64(until) < now.Add(time.Hour).UnixMilli() || now.Add(2*time.Hour).UnixMilli() < int64(until) {
		t.Errorf("it approves %v", approved)
	}
	if decided[sidecarControlMethodDirectoryDeny] != nil {
		t.Error("it was denied too")
	}
	if answer, err := source.decide(t.Context(), card, SidecarDecisionDeny, nil); err != nil || answer.outcomeId != SidecarApprovalsOutcomeChanged {
		t.Errorf("decided twice: %+v, %v", answer, err)
	}
}

// The hours offered are less than what was asked, and access that lasts longer or allows more is said to be lost.
func TestSidecarAccessHours(t *testing.T) {
	now := time.UnixMilli(1000)
	for asked, count := range map[int64]int{0: 4, sidecarAccessUntil(1, now): 0, sidecarAccessUntil(24, now): 1, sidecarAccessUntil(1000, now): 4} {
		if hours := sidecarAccessHoursBefore(asked, now); len(hours) != count {
			t.Errorf("until %d: %v", asked, hours)
		}
	}
	for _, c := range []struct {
		access SidecarApprovalAccess
		hours  int64
		loses  bool
	}{
		{access: SidecarApprovalAccess{AccessId: SidecarAccessReader}},
		{access: SidecarApprovalAccess{AccessId: SidecarAccessReader, Replaces: true, ReplacesAccessId: SidecarAccessReader}},
		{access: SidecarApprovalAccess{AccessId: SidecarAccessReader, Replaces: true, ReplacesAccessId: SidecarAccessReader}, hours: 24, loses: true},
		{access: SidecarApprovalAccess{AccessId: SidecarAccessWriter, Replaces: true, ReplacesAccessId: SidecarAccessReader, ReplacesUntilMillis: 2000}, hours: 24},
		{access: SidecarApprovalAccess{AccessId: SidecarAccessReader, Replaces: true, ReplacesAccessId: SidecarAccessWriter, ReplacesUntilMillis: 2000}, hours: 24, loses: true},
	} {
		if access := c.access.copied(c.hours, now); access.ReplacesMore != c.loses {
			t.Errorf("%+v", access)
		}
	}
}
