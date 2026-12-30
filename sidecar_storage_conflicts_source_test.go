//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The changes that aren't in the storage, and what this device keeps, over ur daemon: each call as the daemon takes it, and
// its replies as the page has them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testUnsentDaemon struct {
	owner     *Sidecar
	stateLock sync.Mutex
	// "<method> <confirmed> <params>" each, the params without the network
	calls   []string
	reply   any
	refused *sidecar.DaemonRpcError
}

func openTestUnsentDaemon(t *testing.T) *testUnsentDaemon {
	t.Helper()
	self := &testUnsentDaemon{}
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		method, ok := strings.CutPrefix(request.Method, "storage.")
		if _, isStorage := self.reply.(*sidecar.DaemonStorageReply); !ok || method == "status" && !isStorage {
			return nil, nil, false
		}
		if method == "status" {
			// the storage asks for it too, at any time
			return self.reply, nil, true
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
	self.owner, _, _ = openTestRemoteSidecar(t, socketPath)
	return self
}

// What the daemon answers from now on.
func (self *testUnsentDaemon) answers(reply any, refused *sidecar.DaemonRpcError) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reply, self.refused = reply, refused
}

func (self *testUnsentDaemon) asked(t *testing.T, call string) {
	t.Helper()
	self.stateLock.Lock()
	calls := self.calls
	self.calls = nil
	self.stateLock.Unlock()
	connect.AssertEqual(t, calls, []string{call})
}

// The daemon's own types stand for its replies, so a field that is named otherwise there fails here. Only a choice goes as
// the person's own yes.
func TestSidecarStorageConflictsOverTheDaemon(t *testing.T) {
	connect.AssertEqual(t, []string{sidecarMethodStorageConflicts, sidecarMethodStorageConflictsSave, sidecarMethodStorageConflictsTake},
		[]string{sidecar.DaemonMethodStorageConflicts, sidecar.DaemonMethodStorageConflictsSave, sidecar.DaemonMethodStorageConflictsTake})
	daemon := openTestUnsentDaemon(t)
	source := &sidecarStorageConflictsCoreSource{owner: daemon.owner, settings: defaultSidecarStorageConflictsSourceSettings()}
	queueId, agentId := sidecar.NewId(), sidecar.NewId()
	daemon.answers(&sidecar.DaemonStorageConflictsReply{Conflicts: []*sidecar.DaemonStorageConflict{
		{
			QueueId: queueId, Path: "docs/plan.md", Reason: sidecar.EvsUnsettledReasonChanged, Choices: []string{"mine", "theirs", "both"}, MadeMs: 5, ByteCount: 12,
			AgentId: &agentId, Theirs: &sidecar.DaemonStorageConflictTheirs{Version: 7, TimeMs: 9, Device: "nas", Versionless: true},
		},
		{QueueId: queueId, Path: "gone.md", Reason: sidecar.EvsUnsettledReasonChanged, Choices: []string{"theirs"}, Removed: true, HolderOffline: true},
	}}, nil)
	found, err := source.conflicts(t.Context())
	if err != nil || len(found) != 2 {
		t.Fatalf("they are %+v, %v", found, err)
	}
	daemon.asked(t, "conflicts false {}")
	first, second := found[0], found[1]
	if first.queueId != queueId || first.path != "docs/plan.md" || first.reason != "changed" || len(first.takes) != 3 || first.madeMs != 5 || first.byteCount != 12 || !first.byAgent {
		t.Fatalf("the first is %+v", first)
	}
	connect.AssertEqual(t, *first.theirs, sidecarStorageConflictTheirs{version: 7, atMs: 9, deviceName: "nas", versionless: true})
	if !second.removed || second.theirs != nil || !second.holderOffline {
		t.Fatalf("the second is %+v", second)
	}

	shown := uint64(7)
	daemon.answers(&sidecar.DaemonStorageConflictsReply{Path: "docs/plan (copy).md", Queued: true}, nil)
	taken, err := source.settle(t.Context(), queueId, SidecarStorageConflictTakeBoth, &shown)
	if err != nil || taken.path != "docs/plan (copy).md" || !taken.waits {
		t.Fatalf("the choice did %+v, %v", taken, err)
	}
	daemon.asked(t, fmt.Sprintf(`conflicts.take true {"queue_id":"%s","take":"both","version":7}`, queueId))
	daemon.answers(&sidecar.DaemonStorageConflictsReply{Files: []string{"/x/a", "/x/b"}}, nil)
	files, err := source.save(t.Context(), queueId, "/x")
	if err != nil || len(files) != 2 {
		t.Fatalf("it saved %v, %v", files, err)
	}
	daemon.asked(t, fmt.Sprintf(`conflicts.save false {"dir":"/x","queue_id":"%s"}`, queueId))

	// a version is read in this process alone: over a daemon the page offers Save
	if _, err := source.content(t.Context(), queueId, "mine", 0, 10); !errors.Is(err, errSidecarViewUnavailable) {
		t.Fatalf("a version over the daemon: %v", err)
	}

	for code, want := range map[string]string{
		sidecar.StorageRefusalConflictMoved: SidecarStorageConflictErrorMoved, sidecar.StorageRefusalConflictSettled: sidecarStorageConflictSettled,
		sidecar.StorageRefusalConflictWaits: SidecarStorageConflictErrorWaits, sidecar.StorageRefusalHolderOffline: SidecarStorageConflictErrorHolderOffline,
		sidecar.StorageRefusalFolder: SidecarStorageConflictErrorFolder, sidecar.StorageRefusalNoRoom: SidecarStorageConflictErrorNoRoom,
		"newer": SidecarStorageConflictErrorFailed,
	} {
		daemon.answers(&sidecar.DaemonStorageConflictsReply{Refusal: &sidecar.DaemonStorageRefusal{Code: code}}, nil)
		if _, err := source.settle(t.Context(), queueId, SidecarStorageConflictTakeDelete, nil); sidecarStorageConflictErrorOf(err, "lost") != want {
			t.Errorf("%s is %v", code, err)
		}
		daemon.asked(t, fmt.Sprintf(`conflicts.take true {"queue_id":"%s","take":"delete"}`, queueId))
	}
	// a daemon that is older has none, and a choice whose answer is lost isn't told as refused
	daemon.answers(nil, &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"})
	var readError *sidecarReadError
	if _, err := source.conflicts(t.Context()); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Errorf("an older daemon: %v", err)
	}
	daemon.answers(nil, &sidecar.DaemonRpcError{Code: -32603, Message: "internal"})
	if _, err := source.settle(t.Context(), queueId, SidecarStorageConflictTakeDelete, nil); sidecarStorageConflictErrorOf(err, "lost") != "lost" {
		t.Errorf("a lost answer is %v", err)
	}
}

func TestSidecarStorageConflictsNameWhatTheCoreNames(t *testing.T) {
	for _, names := range [][2]string{
		{SidecarStorageConflictKindFile, sidecar.EvsUnsettledKindFile},
		{SidecarStorageConflictKindMail, sidecar.EvsUnsettledKindMail},
		{SidecarStorageConflictKindDeposit, sidecar.EvsUnsettledKindDeposit},
		{SidecarStorageConflictTakeMine, sidecar.EvsConflictMine},
		{SidecarStorageConflictTakeTheirs, sidecar.EvsConflictTheirs},
		{SidecarStorageConflictTakeBoth, sidecar.EvsConflictBoth},
		{SidecarStorageConflictTakeAgain, sidecar.EvsConflictAgain},
		{SidecarStorageConflictTakeDelete, sidecar.EvsConflictDelete},
		{SidecarStorageConflictReasonChanged, sidecar.EvsUnsettledReasonChanged},
		{SidecarStorageConflictReasonNotAllowed, sidecar.EvsUnsettledReasonNotAllowed},
		{SidecarStorageConflictReasonRepositoryGone, sidecar.EvsUnsettledReasonRepositoryGone},
		{SidecarStorageConflictReasonNoRoom, sidecar.EvsUnsettledReasonNoRoom},
		{SidecarStorageConflictReasonNotStorable, sidecar.EvsUnsettledReasonNotStorable},
		{SidecarStorageConflictReasonFailed, sidecar.EvsUnsettledReasonFailed},
		{SidecarStorageConflictReasonUncertain, sidecar.EvsUnsettledReasonUncertain},
		{SidecarStorageConflictReasonContentLost, sidecar.EvsUnsettledReasonContentLost},
		{SidecarStorageConflictReasonRefused, sidecar.EvsUnsettledReasonRefused},
	} {
		if names[0] != names[1] {
			t.Errorf("the sdk says %q where the core says %q", names[0], names[1])
		}
	}
	for _, status := range []*SidecarStorageStatus{
		sidecarStorageStatusOf(&sidecar.SidecarStorageState{Conflicts: 2}),
		(&sidecarControlEventStorage{Conflicts: 2}).boundStatus(),
	} {
		connect.AssertEqual(t, status.ConflictCount, int64(2))
	}
}

// What this device keeps, from the daemon's status, and the person's choice for one repository.
func TestSidecarStorageKeptOverTheDaemon(t *testing.T) {
	connect.AssertEqual(t, sidecarMethodStorageStatus+" "+sidecarMethodStorageKeepOffline, sidecar.DaemonMethodStorageStatus+" "+sidecar.DaemonMethodStorageKeepOffline)
	daemon := openTestUnsentDaemon(t)
	source := &sidecarStorageKeptCoreSource{owner: daemon.owner}
	repoId := sidecar.NewId()
	daemon.answers(&sidecar.DaemonStorageReply{NotOpen: sidecar.DaemonStorageNotOpenHeld, KeptOffline: []sidecar.Id{repoId}}, nil)
	kept, err := source.kept(t.Context())
	if err != nil || kept.notOpenId != SidecarStorageNotOpenHeld || len(kept.offline) != 1 || !kept.offline[repoId.String()] {
		t.Fatalf("it is %+v, %v", kept, err)
	}
	result, err := source.keepOffline(t.Context(), repoId.String(), true)
	if err != nil || !result.Ok {
		t.Fatalf("it is %+v, %v", result, err)
	}
	daemon.asked(t, fmt.Sprintf(`keep_offline false {"keep":true,"repo_id":"%s"}`, repoId))
	daemon.answers(&sidecar.DaemonStorageReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused, Message: "why"}}, nil)
	if result, err := source.keepOffline(t.Context(), repoId.String(), true); err != nil || result.Ok || result.Code != sidecar.StorageRefusalRefused || result.Message != "why" {
		t.Fatalf("it is %+v, %v", result, err)
	}
	if _, err := source.keepOffline(t.Context(), "no id", true); err == nil {
		t.Fatal("a key that is no id was sent")
	}
}
