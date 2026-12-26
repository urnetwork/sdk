//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The old versions of files over ur daemon: each call as the daemon takes it, and its replies as the page has them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testOldVersionsDaemon struct {
	*sidecarOldVersionsCoreSource
	// "<method> <confirmed> <params>" each, the params without the network
	calls   []string
	reply   *sidecar.DaemonOldVersionsReply
	refused *sidecar.DaemonRpcError
}

func openTestOldVersionsDaemon(t *testing.T) *testOldVersionsDaemon {
	t.Helper()
	self := &testOldVersionsDaemon{reply: &sidecar.DaemonOldVersionsReply{}}
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		method, ok := strings.CutPrefix(request.Method, "old_versions.")
		if !ok {
			return nil, nil, false
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Error(err)
		}
		delete(params, "network")
		text, _ := json.Marshal(params)
		self.calls = append(self.calls, fmt.Sprintf("%s %t %s", method, request.UrConfirmed, text))
		return self.reply, self.refused, true
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	self.sidecarOldVersionsCoreSource = &sidecarOldVersionsCoreSource{owner: owner, settings: defaultSidecarOldVersionsSourceSettings()}
	return self
}

func (self *testOldVersionsDaemon) asked(t *testing.T, call string) {
	t.Helper()
	calls := self.calls
	self.calls = nil
	connect.AssertEqual(t, calls, []string{call})
}

// Each call, and that only a delete and a stop go as the person's own yes.
func TestSidecarOldVersionsOverTheDaemon(t *testing.T) {
	daemon := openTestOldVersionsDaemon(t)
	placeId, dropId := sidecar.NewId(), sidecar.NewId()
	place := fmt.Sprintf(`"repo_id":"%s"`, placeId)

	daemon.reply = &sidecar.DaemonOldVersionsReply{Places: &sidecar.OldVersionsPlaces{Places: []*sidecar.OldVersionsPlace{{RepoId: placeId, Name: "Notes"}}, HasGit: true}}
	places, err := daemon.places(t.Context())
	if err != nil || len(places.Places) != 1 || places.Places[0].RepoId != placeId || !places.HasGit {
		t.Fatalf("the places are %+v, %v", places, err)
	}
	daemon.asked(t, "places false {}")

	daemon.reply = &sidecar.DaemonOldVersionsReply{Files: &sidecar.OldVersionsFiles{Counted: true, Files: []*sidecar.EvsOldVersionsFile{{Path: "a", VersionCount: 2, ByteCount: 3}}}}
	files, err := daemon.files(t.Context(), placeId)
	if err != nil || !files.Counted || len(files.Files) != 1 || files.Files[0].VersionCount != 2 {
		t.Fatalf("the files are %+v, %v", files, err)
	}
	daemon.asked(t, "files false {"+place+"}")

	if _, err := daemon.folder(t.Context(), placeId, "a/b"); err != nil {
		t.Fatal(err)
	}
	daemon.asked(t, `folder false {"folder":"a/b",`+place+`}`)

	daemon.reply = &sidecar.DaemonOldVersionsReply{Check: &sidecar.OldVersionsCheck{CheckId: "c1", Confirm: "a"}}
	if check, err := daemon.check(t.Context(), &sidecar.OldVersionsCheckArgs{RepoId: placeId, Path: "a", Files: []string{"a/b"}}); err != nil || check.CheckId != "c1" {
		t.Fatalf("the check is %+v, %v", check, err)
	}
	daemon.asked(t, `check false {"files":["a/b"],"path":"a",`+place+`}`)
	daemon.reply = &sidecar.DaemonOldVersionsReply{Check: &sidecar.OldVersionsCheck{CheckId: "c1"}}
	if check, err := daemon.check(t.Context(), &sidecar.OldVersionsCheckArgs{RepoId: placeId, Path: "a"}); err == nil {
		t.Fatalf("a check with nothing to type is %+v", check)
	}
	daemon.asked(t, `check false {"path":"a",`+place+`}`)

	daemon.reply = &sidecar.DaemonOldVersionsReply{Deleted: &sidecar.OldVersionsDeleted{DropIds: []string{dropId.String()}}, Refusal: sidecar.OldVersionsCodeHolderOffline}
	args := &sidecar.OldVersionsDeleteArgs{Confirmed: true, RepoId: placeId, CheckId: "c1", Confirm: "a", Now: true, ConfirmNow: "now"}
	deleted, err := daemon.delete(t.Context(), args)
	if deleted == nil || len(deleted.DropIds) != 1 || sidecarOldVersionsErrorOf(err, "") != SidecarOldVersionsErrorHolderOffline {
		t.Fatalf("a deletion that stopped short is %+v, %v", deleted, err)
	}
	daemon.asked(t, `delete true {"check_id":"c1","confirm":"a","confirm_now":"now","now":true,`+place+`}`)

	daemon.reply = &sidecar.DaemonOldVersionsReply{Drops: []*sidecar.OldVersionsDrop{{DropId: dropId.String(), CanStop: true}}}
	if drops, err := daemon.deletions(t.Context(), placeId); err != nil || len(drops) != 1 || !drops[0].CanStop {
		t.Fatalf("the deletions are %+v, %v", drops, err)
	}
	daemon.asked(t, "drops false {"+place+"}")
	daemon.reply = &sidecar.DaemonOldVersionsReply{}
	if err := daemon.stop(t.Context(), placeId, dropId); err != nil {
		t.Fatal(err)
	}
	daemon.asked(t, fmt.Sprintf(`stop true {"drop_id":"%s",%s}`, dropId, place))
}

// What a read that isn't answered shows: a daemon of before has no such page, and a refusal is told by its id.
func TestSidecarOldVersionsReadErrors(t *testing.T) {
	daemon := openTestOldVersionsDaemon(t)
	state := func() string {
		_, err := daemon.places(t.Context())
		read := &sidecarReadError{}
		if !errors.As(err, &read) {
			t.Fatalf("the places failed with %v", err)
		}
		return read.state + "/" + read.id
	}
	daemon.refused = &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	if told := state(); !strings.HasPrefix(told, SidecarReadUnavailable) {
		t.Errorf("a daemon of before: %s", told)
	}
	daemon.refused = nil
	for refusal, told := range map[string]string{
		sidecar.OldVersionsCodeNotAllowed:    SidecarReadNotAllowed + "/" + SidecarOldVersionsErrorNotAllowed,
		sidecar.OldVersionsCodeHolderOffline: "/" + SidecarOldVersionsErrorHolderOffline,
	} {
		daemon.reply = &sidecar.DaemonOldVersionsReply{Refusal: refusal}
		connect.AssertEqual(t, state(), told)
	}
}

// The page's ids are the core's: an id that only one of them has would be told as nothing.
func TestSidecarOldVersionsIdsAreTheCores(t *testing.T) {
	connect.AssertEqual(t, []string{
		SidecarOldVersionsErrorChanged, SidecarOldVersionsErrorGone, SidecarOldVersionsErrorHolderOffline, SidecarOldVersionsErrorLimit,
		SidecarOldVersionsErrorLocked, SidecarOldVersionsErrorNotAllowed, SidecarOldVersionsErrorNothing, SidecarOldVersionsErrorStorageFull,
		SidecarOldVersionsErrorTooLarge, SidecarOldVersionsErrorTooLate, SidecarOldVersionsErrorTyped, SidecarOldVersionsErrorUnavailable,
		SidecarOldVersionsErrorUnfollowed, SidecarOldVersionsErrorUnlock,
		SidecarOldVersionsStaySmallFiles, SidecarOldVersionsStayFullCopies, SidecarOldVersionsStayMayFullCopies, SidecarOldVersionsStayOffline,
		SidecarOldVersionsStayUndoCopies,
	}, []string{
		sidecar.OldVersionsCodeChanged, sidecar.OldVersionsCodeGone, sidecar.OldVersionsCodeHolderOffline, sidecar.OldVersionsCodeLimit,
		sidecar.OldVersionsCodeLocked, sidecar.OldVersionsCodeNotAllowed, sidecar.OldVersionsCodeNothing, sidecar.OldVersionsCodeStorageFull,
		sidecar.OldVersionsCodeTooLarge, sidecar.OldVersionsCodeTooLate, sidecar.OldVersionsCodeTyped, sidecar.OldVersionsCodeUnavailable,
		sidecar.OldVersionsCodeUnfollowed, sidecar.OldVersionsCodeUnlock,
		sidecar.OldVersionsStaysSmallFiles, sidecar.OldVersionsStaysFullCopies, sidecar.OldVersionsStaysMayFullCopies, sidecar.OldVersionsStaysOffline,
		sidecar.OldVersionsStaysUndoCopies,
	})
}
