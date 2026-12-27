//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The kept folders over ur daemon: each call as the daemon takes it, and its
// replies as the page has them.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Answers the kept folders' methods, as testRemoteDaemon asks them.
func testKeptOverADaemon(t *testing.T, answer func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError)) *sidecarKeptHarnessSource {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !strings.HasPrefix(request.Method, "kept.") {
			return nil, nil, false
		}
		reply, refused := answer(request.Method, request.UrConfirmed, request.Params)
		return reply, refused, true
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	return &sidecarKeptHarnessSource{owner: owner}
}

func TestSidecarKeptOverTheDaemon(t *testing.T) {
	runId := sidecar.NewId()
	calls := []string{}
	refusal := ""
	push := &sidecar.HarnessKeptPush{}
	source := testKeptOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		asked := map[string]any{}
		if err := json.Unmarshal(params, &asked); err != nil {
			t.Error(err)
		}
		delete(asked, "network")
		text, err := json.Marshal(asked)
		if err != nil {
			t.Error(err)
		}
		mark := ""
		if confirmed {
			mark = " confirmed"
		}
		calls = append(calls, method+mark+" "+string(text))
		if refusal != "" {
			return &sidecar.DaemonKeptReply{Refusal: &sidecar.GitHostRefusal{Code: refusal, Message: "why"}}, nil
		}
		reply := &sidecar.DaemonKeptReply{}
		switch method {
		case sidecar.DaemonMethodKeptList:
			reply.Kept = &sidecar.HarnessKept{DiskLow: true, Folders: []*sidecar.HarnessKeptFolder{nil, {
				Id: "f1", Path: "/home/ada/kept/f1", Name: "fix\u202e", RunId: runId, KeptMs: 7, Unread: true,
				Repositories: []*sidecar.HarnessKeptRepository{nil,
					{Directory: "notes", Remote: testGitName, Host: "git.example", CommitCount: 2, FileCount: 1, Way: "pushes"},
					{Directory: "own", CommitCount: 1, Way: "saves"},
					{Directory: ".", FileCount: 3, Way: "newer"},
				},
			}}}
		case sidecar.DaemonMethodKeptPush, sidecar.DaemonMethodKeptSend:
			reply.Push = push
		}
		return reply, nil
	})
	ctx := t.Context()

	reading, err := source.folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, reading.diskLow && len(reading.folders) == 1, true)
	folder := reading.folders[0]
	connect.AssertEqual(t, folder.Key+" "+folder.Name+" "+folder.RunId+" "+folder.AgentId, "f1 fix "+runId.String()+" ")
	connect.AssertEqual(t, folder.Unread && !folder.Former && !folder.Busy && folder.KeptAtMillis == 7, true)
	connect.AssertEqual(t, folder.Repositories.Len(), 3)
	connect.AssertEqual(t, *folder.Repositories.Get(0), SidecarKeptRepository{
		Directory: "notes", Name: testGitName, HostName: "git.example", CommitCount: 2, FileCount: 1, WayId: SidecarKeptPushes,
	})
	connect.AssertEqual(t, folder.Repositories.Get(1).WayId, SidecarKeptSaves)
	// a way this version doesn't know offers nothing
	connect.AssertEqual(t, folder.Repositories.Get(2).WayId, SidecarKeptStays)

	calls = nil
	page := func() *sidecar.ApprovalPage {
		return &sidecar.ApprovalPage{Subject: testGitName, Finished: true, Lines: []*sidecar.ApprovalLine{{
			Id: SidecarApprovalFieldRepository, Name: "git.repository", Values: []*sidecar.ApprovalNoteValue{{Kind: SidecarApprovalValueContent, Text: testGitName}},
		}}}
	}
	push = &sidecar.HarnessKeptPush{Digest: "d1", Page: page()}
	end, err := source.reviewPush(ctx, "f1", "notes")
	if err != nil || end.refusalId != "" || end.push == nil || end.folderGone {
		t.Fatalf("%+v, %v", end, err)
	}
	connect.AssertEqual(t, end.push.FolderKey+" "+end.push.Directory+" "+end.push.Digest, "f1 notes d1")
	detail := end.push.Detail
	connect.AssertEqual(t, detail.Subject == testGitName && detail.Fields.Len() == 1 && detail.ActionId == "git_push", true)
	// it is no request: its yes is SendPush alone
	connect.AssertEqual(t, detail.CanApprove || detail.CanDeny || detail.OffersApprove, false)
	connect.AssertEqual(t, calls, []string{`kept.push {"directory":"notes","id":"f1"}`})

	// one that this version can't say whole isn't offered
	calls = nil
	for name, change := range map[string]func(page *sidecar.ApprovalPage){
		"unfinished":       func(page *sidecar.ApprovalPage) { page.Finished = false },
		"a newer line":     func(page *sidecar.ApprovalPage) { page.Lines[0].Id = "newer" },
		"a newer sentence": func(page *sidecar.ApprovalPage) { page.Warnings = []*sidecar.ApprovalNote{{Id: "newer", Text: "new"}} },
		"a reason": func(page *sidecar.ApprovalPage) {
			page.Reasons = []*sidecar.ApprovalNote{{Id: SidecarApprovalNoteRequestUnread, Text: "unread"}}
		},
	} {
		push = &sidecar.HarnessKeptPush{Digest: "d1", Page: page()}
		change(push.Page)
		if end, err := source.reviewPush(ctx, "f1", "notes"); err != nil || end.push != nil || end.refusalId != SidecarGitRefusedCantRead {
			t.Errorf("%s: %+v, %v", name, end, err)
		}
	}
	connect.AssertEqual(t, len(calls), 4)
	calls = nil
	push = &sidecar.HarnessKeptPush{Digest: "d1", Removed: true}
	if end, err := source.sendPush(ctx, "f1", "notes", "d1"); err != nil || end.push != nil || end.refusalId != "" || !end.folderGone {
		t.Errorf("%+v, %v", end, err)
	}
	if end, err := source.deleteFolder(ctx, "f1"); err != nil || end.refusalId != "" || !end.folderGone {
		t.Errorf("%+v, %v", end, err)
	}
	connect.AssertEqual(t, calls, []string{
		`kept.send confirmed {"digest":"d1","directory":"notes","id":"f1"}`, `kept.delete confirmed {"id":"f1"}`,
	})

	for code, want := range map[string]string{
		sidecar.HarnessKeptCodeNotFound: SidecarGitRefusedNotFound, sidecar.HarnessKeptCodeBusy: SidecarKeptRefusedBusy,
		sidecar.HarnessKeptCodeNotListed: SidecarKeptRefusedNotListed, sidecar.HarnessKeptCodeNothing: SidecarKeptRefusedNothing,
		sidecar.HarnessKeptCodeChanged: SidecarKeptRefusedChanged, sidecar.HarnessKeptCodeRefused: SidecarKeptRefusedHost,
		sidecar.HarnessKeptCodeUncertain: SidecarKeptRefusedUncertain, sidecar.GitHostCodeHostChanged: SidecarGitRefusedHostChanged,
		sidecar.GitHostCodeUnconfirmed: SidecarGitRefusedFailed, "newer": SidecarGitRefusedFailed,
	} {
		refusal = code
		if end, err := source.deleteFolder(ctx, "f1"); err != nil || end.refusalId != want || end.folderGone {
			t.Errorf("%s: %+v, %v", code, end, err)
		}
	}
}

// The count is the daemon's, and what it can't tell is an error and never none.
func TestSidecarKeptCountOverTheDaemon(t *testing.T) {
	count, refused := 3, error(nil)
	source := testKeptOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		if method != sidecar.DaemonMethodKeptCount || confirmed {
			t.Errorf("%s, confirmed %t", method, confirmed)
		}
		if refused != nil {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: refused.Error()}
		}
		return &sidecar.DaemonKeptReply{Count: count}, nil
	})
	for _, want := range []int{3, 0} {
		count = want
		if told, err := source.count(t.Context()); err != nil || told != want {
			t.Errorf("%d: %d, %v", want, told, err)
		}
	}
	refused = sidecar.ErrHarnessKeptUnread
	if told, err := source.count(t.Context()); err == nil || told != 0 || (sidecarLeftOpenKept{failed: true}).after(told, err).id != SidecarLeftOpenKeptUnread {
		t.Errorf("unread: %d, %v", told, err)
	}
}

// A daemon that is older than the methods shows why and changes nothing, and
// neither does a Sidecar with no backend yet.
func TestSidecarKeptOverAnOlderDaemon(t *testing.T) {
	source := testKeptOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		return nil, &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	})
	var readError *sidecarReadError
	if _, err := source.folders(t.Context()); !errors.As(err, &readError) || *readError != (sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewUpdateRequired}) {
		t.Errorf("%v", err)
	}
	if count, err := source.count(t.Context()); err == nil || (sidecarLeftOpenKept{failed: true}).after(count, err).id != SidecarLeftOpenKeptUnread {
		t.Errorf("a count of an older daemon: %d, %v", count, err)
	}
	unset := &sidecarKeptHarnessSource{owner: &Sidecar{}}
	if count, err := unset.count(context.Background()); (sidecarLeftOpenKept{}).after(count, err) != (sidecarLeftOpenKept{}) {
		t.Errorf("a count with no backend: %d, %v", count, err)
	}
	if _, err := unset.folders(context.Background()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Errorf("no backend: %v", err)
	}
	for _, held := range []*sidecarKeptHarnessSource{source, unset} {
		if end, err := held.deleteFolder(t.Context(), "f1"); err != nil || end.refusalId != SidecarGitRefusedUnavailable || end.folderGone {
			t.Errorf("%+v, %v", end, err)
		}
	}
}
