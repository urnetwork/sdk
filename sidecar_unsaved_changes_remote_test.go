//go:build !ios_extension && !js && !ios && !android

package sdk

// The changes that weren't saved, of the sidecar that `ur daemon` runs: each call goes as the root's methods take it, the
// list plain and each act with the person's yes, and the root's own replies decode into what the page says.

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarUnsavedChangesOfTheDaemon(t *testing.T) {
	for local, root := range map[string]string{
		sidecarControlMethodStorageUnsaved:        sidecar.DaemonMethodStorageUnsaved,
		sidecarControlMethodStorageUnsavedSave:    sidecar.DaemonMethodStorageUnsavedSave,
		sidecarControlMethodStorageUnsavedRetry:   sidecar.DaemonMethodStorageUnsavedRetry,
		sidecarControlMethodStorageUnsavedDiscard: sidecar.DaemonMethodStorageUnsavedDiscard,
		sidecarControlStorageUnsavedAbsent:        sidecar.DaemonStorageUnsavedAbsent,
		SidecarUnsavedFile:                        string(sidecar.EvsQueueKeptFile),
		SidecarUnsavedMail:                        string(sidecar.EvsQueueKeptMail),
		SidecarUnsavedDeposit:                     string(sidecar.EvsQueueKeptDeposit),
		SidecarUnsavedNewerVersion:                string(sidecar.EvsQueueReasonNewer),
		SidecarUnsavedEarlierChange:               string(sidecar.EvsQueueReasonBase),
		SidecarUnsavedNoAccess:                    string(sidecar.EvsQueueReasonAccess),
		SidecarUnsavedGone:                        string(sidecar.EvsQueueReasonGone),
		SidecarUnsavedUncertain:                   string(sidecar.EvsQueueReasonUncertain),
		SidecarUnsavedContentLost:                 string(sidecar.EvsQueueReasonContent),
		SidecarUnsavedRefused:                     string(sidecar.EvsQueueReasonRefused),
		SidecarStorageWaitsFull:                   string(sidecar.EvsQueueWaitsFull),
		SidecarStorageWaitsLocked:                 string(sidecar.EvsQueueWaitsLocked),
	} {
		if local != root {
			t.Errorf("the sdk says %q where the root says %q", local, root)
		}
	}

	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	daemon := &testStorageDaemon{answers: map[string][]any{}}
	fake.answer = daemon.answer
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	source := &sidecarUnsavedChangesCoreSource{sidecarStorageCoreSource{owner: owner}}

	agentId, sidecarId := sidecar.NewId(), sidecar.NewId()
	change := &sidecar.DaemonStorageUnsavedChange{
		Id: sidecar.NewId(), Kind: "file", Reason: "no_access", Code: "SCOPE", Repo: sidecar.NewId(), Ref: "6d61696e", Path: "cases/7.md", ByteCount: 5,
		SidecarId: &sidecarId, AgentId: &agentId, MadeMs: 7, EndedMs: 8, SaveRecorded: true, CanRetry: true, RetryBeside: true,
	}
	changeId := change.Id.String()
	daemon.on(sidecar.DaemonMethodStorageUnsaved, &sidecar.DaemonStorageUnsavedReply{Waiting: 2, Changes: []*sidecar.DaemonStorageUnsavedChange{change}})
	reading, err := source.read(t.Context())
	if err != nil || reading.waitingCount != 2 || len(reading.rows) != 1 {
		t.Fatalf("the list: %+v, %v", reading, err)
	}
	if row, want := *reading.rows[0], (SidecarUnsavedChangeRow{
		ChangeId: changeId, KindId: SidecarUnsavedFile, Name: "7.md", Path: "cases/7.md", ByteCount: 5, WrittenAtMillis: 7, ByAgent: true,
		ReasonId: SidecarUnsavedNoAccess, NoCopyId: SidecarUnsavedNoCopyRecorded, CanRetry: true, RetryBeside: true,
	}); row != want {
		t.Fatalf("the row: %+v, want %+v", row, want)
	}
	params := func(method string, confirmed bool) sidecar.DaemonStorageUnsavedParams {
		t.Helper()
		params := sidecar.DaemonStorageUnsavedParams{}
		daemon.last(t, method, confirmed, &params)
		params.Network = ""
		return params
	}
	if got := params(sidecar.DaemonMethodStorageUnsaved, false); got != (sidecar.DaemonStorageUnsavedParams{}) {
		t.Fatalf("the list's params: %+v", got)
	}

	daemon.on(sidecar.DaemonMethodStorageUnsavedSave, &sidecar.DaemonStorageUnsavedReply{Path: "/copies/7.md"})
	if end, err := source.save(t.Context(), changeId, "/copies"); err != nil || *end != (sidecarUnsavedChangeEnd{path: "/copies/7.md"}) {
		t.Fatalf("a copy: %+v, %v", end, err)
	}
	if got := params(sidecar.DaemonMethodStorageUnsavedSave, true); got != (sidecar.DaemonStorageUnsavedParams{Id: change.Id, Dir: "/copies"}) {
		t.Fatalf("a copy's params: %+v", got)
	}
	daemon.on(sidecar.DaemonMethodStorageUnsavedRetry, &sidecar.DaemonStorageUnsavedReply{Path: "cases/7 (2).md", Beside: true, Queued: true})
	if end, err := source.retry(t.Context(), changeId); err != nil || *end != (sidecarUnsavedChangeEnd{path: "cases/7 (2).md", beside: true, waits: true}) {
		t.Fatalf("a try: %+v, %v", end, err)
	}
	if got := params(sidecar.DaemonMethodStorageUnsavedRetry, true); got != (sidecar.DaemonStorageUnsavedParams{Id: change.Id}) {
		t.Fatalf("a try's params: %+v", got)
	}
	daemon.on(sidecar.DaemonMethodStorageUnsavedDiscard,
		&sidecar.DaemonStorageUnsavedReply{}, &sidecar.DaemonStorageUnsavedReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.DaemonStorageUnsavedAbsent}},
		&sidecar.DaemonStorageUnsavedReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.DaemonStorageUnsavedAct}})
	if err := source.discard(t.Context(), changeId); err != nil {
		t.Fatal(err)
	}
	if got := params(sidecar.DaemonMethodStorageUnsavedDiscard, true); got != (sidecar.DaemonStorageUnsavedParams{Id: change.Id}) {
		t.Fatalf("a discard's params: %+v", got)
	}
	if err := source.discard(t.Context(), changeId); !errors.Is(err, errSidecarUnsavedAbsent) {
		t.Fatalf("one that is gone: %v", err)
	}
	if err := source.discard(t.Context(), changeId); err == nil || errors.Is(err, errSidecarUnsavedAbsent) {
		t.Fatalf("an act it doesn't have: %v", err)
	}
	// a daemon from before the list
	if _, err := source.read(t.Context()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Fatalf("a daemon with no such method: %v", err)
	}
}
