//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The repositories over ur daemon: each call as the daemon takes it, and its
// replies as the page has them.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Answers one method at a time, as testRemoteDaemon asks it.
func testRepositoriesOverADaemon(t *testing.T, answer func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError)) *sidecarStorageRepositoriesSource {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodGitRepositoriesList, sidecar.DaemonMethodGitRepositoriesCreate:
			reply, refused := answer(request.Method, request.UrConfirmed, request.Params)
			return reply, refused, true
		}
		return nil, nil, false
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	return &sidecarStorageRepositoriesSource{owner: owner}
}

func TestSidecarStorageRepositoriesOverTheDaemon(t *testing.T) {
	repoId := sidecar.NewId()
	view := &sidecar.GitRepositoryView{
		RepoId: repoId, Name: "notes\u202e", Address: "ur://network.example/id:" + repoId.String(), Folder: "notes",
		Own: true, Team: true, Access: "write", MadeMs: 7, Resumed: true,
	}
	refusal := ""
	source := testRepositoriesOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		reply := &sidecar.DaemonGitRepositoriesReply{}
		if refusal != "" {
			reply.Refusal = &sidecar.GitHostRefusal{Code: refusal, Message: "why"}
		}
		if method == sidecar.DaemonMethodGitRepositoriesList {
			connect.AssertEqual(t, confirmed, false)
			reply.View = &sidecar.GitRepositoriesView{CanMake: true, HasTeam: true, Repositories: []*sidecar.GitRepositoryView{
				view, nil, {RepoId: repoId, Access: "all", Unfinished: true, Device: "Phone"},
			}}
			return reply, nil
		}
		asked := &sidecar.DaemonGitRepositoriesCreateParams{}
		if err := json.Unmarshal(params, asked); err != nil || !confirmed || asked.Name != "notes" || !asked.Team {
			t.Errorf("asked %s, confirmed %t: %v", params, confirmed, err)
		}
		reply.Repository = view
		return reply, nil
	})
	ctx := context.Background()
	reading, err := source.repositories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, reading.canMake && reading.hasTeam && len(reading.rows) == 2, true)
	connect.AssertEqual(t, *reading.rows[0], SidecarStorageRepository{
		Key: repoId.String(), Name: "notes", Address: view.Address, FolderName: "notes", Own: true, ForTeam: true,
		AccessId: SidecarStorageRepositoryWrites, MadeAtMillis: 7, CanOpenFolders: true,
	})
	connect.AssertEqual(t, *reading.rows[1], SidecarStorageRepository{
		Key: repoId.String(), AccessId: SidecarStorageRepositoryClosed, Unfinished: true, DeviceName: "Phone",
	})
	answer, err := source.makeRepository(ctx, "notes", true)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, answer.RefusalId == "" && answer.Resumed && answer.Repository.Address == view.Address, true)

	// each of the core's codes is one the page knows
	for _, code := range []string{
		sidecar.GitRepositoryCodeDirectory, sidecar.GitRepositoryCodeElsewhere, sidecar.GitRepositoryCodeFull, sidecar.GitRepositoryCodeHolderOffline,
		sidecar.GitRepositoryCodeNoTeam, sidecar.GitRepositoryCodeTaken, sidecar.GitRepositoryCodeUnfinished, sidecar.GitHostCodeCantRead,
		sidecar.GitHostCodeDevice, sidecar.GitHostCodeMaxCount, sidecar.GitHostCodeName, sidecar.GitHostCodeNotEnrolled,
		sidecar.GitHostCodeUnavailable, sidecar.GitHostCodeUnreachable,
	} {
		refusal = code
		if answer, err := source.makeRepository(ctx, "notes", true); err != nil || answer.RefusalId != code || answer.Repository == nil {
			t.Errorf("%s: %+v, %v", code, answer, err)
		}
	}
	refusal = "newer"
	if answer, err := source.makeRepository(ctx, "notes", true); err != nil || answer.RefusalId != SidecarRepositoryRefusedFailed {
		t.Errorf("a newer code: %+v, %v", answer, err)
	}
	for code, want := range map[string]sidecarReadError{
		sidecar.GitHostCodeNotEnrolled: {state: SidecarReadUnavailable, id: "not_enrolled"},
		sidecar.GitHostCodeUnreachable: {offline: true, id: "unreachable"},
		sidecar.GitHostCodeCantRead:    {id: "cant_read"},
	} {
		refusal = code
		var readError *sidecarReadError
		if _, err := source.repositories(ctx); !errors.As(err, &readError) || *readError != want {
			t.Errorf("%s: %v", code, err)
		}
	}
}

// A daemon that is older than the methods has no repositories to show and makes
// none, and neither does a Sidecar with no backend yet.
func TestSidecarStorageRepositoriesOverAnOlderDaemon(t *testing.T) {
	source := testRepositoriesOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		return nil, &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	})
	if _, err := source.repositories(context.Background()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Errorf("%v", err)
	}
	if answer, err := source.makeRepository(context.Background(), "notes", false); err != nil || answer.RefusalId != SidecarRepositoryRefusedUnavailable {
		t.Errorf("%+v, %v", answer, err)
	}
	if _, err := (&sidecarStorageRepositoriesSource{owner: &Sidecar{}}).repositories(context.Background()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Errorf("no backend: %v", err)
	}
}
