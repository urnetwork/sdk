//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

// The changes that weren't sent, as an app gets them: from its own core, opened as an app opens it, and over the daemon's own
// methods on its socket; and each reply of the daemon's as the page has it. That a change is kept, and what each choice does, is
// the core's to test (evs_queue_conflict_test.go), and the journey in cgo/alone walks it on each app's page.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestSidecarUnsentChangesNameWhatTheCoreNames(t *testing.T) {
	for _, names := range [][2]string{
		{sidecarControlMethodStorageConflicts, sidecar.DaemonMethodStorageConflicts},
		{sidecarControlMethodStorageConflictsSave, sidecar.DaemonMethodStorageConflictsSave},
		{sidecarControlMethodStorageConflictsTake, sidecar.DaemonMethodStorageConflictsTake},
		{SidecarUnsentTakeMine, sidecar.EvsConflictMine},
		{SidecarUnsentTakeTheirs, sidecar.EvsConflictTheirs},
		{SidecarUnsentSideMine, sidecar.EvsConflictMine},
		{SidecarUnsentSideTheirs, sidecar.EvsConflictTheirs},
		{SidecarUnsentTakeBoth, sidecar.EvsConflictBoth},
		{SidecarUnsentTakeDelete, sidecar.EvsConflictDelete},
		{SidecarUnsentReasonChanged, sidecar.EvsUnsettledReasonChanged},
		{SidecarUnsentReasonNotAllowed, sidecar.EvsUnsettledReasonNotAllowed},
		{SidecarUnsentReasonRepositoryGone, sidecar.EvsUnsettledReasonRepositoryGone},
		{SidecarUnsentReasonNoRoom, sidecar.EvsUnsettledReasonNoRoom},
		{SidecarUnsentReasonNotStorable, sidecar.EvsUnsettledReasonNotStorable},
		{SidecarUnsentReasonFailed, sidecar.EvsUnsettledReasonFailed},
		{SidecarUnsentReasonRefused, sidecar.EvsUnsettledReasonRefused},
		{SidecarUnsentErrorMoved, sidecar.StorageRefusalConflictMoved},
		{SidecarUnsentErrorWaits, sidecar.StorageRefusalConflictWaits},
		{SidecarUnsentErrorOffline, sidecar.StorageRefusalHolderOffline},
		{SidecarUnsentErrorFolder, sidecar.StorageRefusalFolder},
		{SidecarUnsentErrorRefused, sidecar.StorageRefusalRefused},
		{sidecarUnsentErrorSettled, sidecar.StorageRefusalConflictSettled},
	} {
		if names[0] != names[1] {
			t.Errorf("the sdk says %q where the core says %q", names[0], names[1])
		}
	}
}

func TestSidecarUnsentChangesInBothWays(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, _, _ := owner.api(t, ctx, nil)
	names := []string{sidecarControlMethodStorageConflicts, sidecarControlMethodStorageConflictsSave, sidecarControlMethodStorageConflictsTake}
	methods := slices.DeleteFunc(sidecar.DaemonStorageMethods(nil), func(method *sidecar.DaemonMethod) bool { return !slices.Contains(names, method.Name) })
	if len(methods) != len(names) {
		t.Fatalf("the daemon has %d of the three methods", len(methods))
	}
	for way, app := range map[string]*Sidecar{"the app's own core": owner.local, "the daemon": newTestEnrolledDaemon(t, owner.local, methods...)} {
		source := &sidecarOpenedUnsentChanges{sidecarUnsentChangesCore: sidecarUnsentChangesCore{owner: app}, storage: sidecarStorageCoreSource{owner: app}}
		if entries, err := source.list(ctx); err != nil || len(entries) != 0 {
			t.Fatalf("%s: %d changes, %v", way, len(entries), err)
		}
		if own := app == owner.local; source.canRead() != own {
			t.Errorf("%s gives what a file says: %t", way, !own)
		}
		// each call gets to the core, which knows no such change
		gone := sidecar.NewId().String()
		_, saveErr := source.saveTo(ctx, gone, t.TempDir())
		version := uint64(3)
		_, takeErr := source.take(ctx, gone, SidecarUnsentTakeTheirs, &version)
		for act, err := range map[string]error{"save": saveErr, "take": takeErr} {
			if sidecarUnsentErrorOf(err) != sidecarUnsentErrorSettled {
				t.Errorf("%s: a %s of a change that is gone: %v", way, act, err)
			}
		}
		readErr := source.read(ctx, gone, SidecarUnsentSideMine, 0, 1, &bytes.Buffer{})
		if expected := map[bool]string{true: sidecarUnsentErrorSettled, false: SidecarUnsentErrorRefused}[source.canRead()]; sidecarUnsentErrorOf(readErr) != expected {
			t.Errorf("%s: a version of a change that is gone: %v", way, readErr)
		}
		if _, remote := app.viewBackends(); remote != nil {
			// without the person's yes, as another program would ask it
			var answer json.RawMessage
			queueId := sidecar.NewId()
			err := remote.call(ctx, sidecarControlMethodStorageConflictsTake, &sidecarControlStorageConflictParams{QueueId: &queueId, Take: SidecarUnsentTakeTheirs}, false, &answer)
			var refused *sidecarControlError
			if !errors.As(err, &refused) {
				t.Errorf("a choice that no person confirmed: %s, %v", answer, err)
			}
		}

		// and the page shows it, on the app's own core as the app opens it
		page := newSidecarUnsentChangesViewController(ctx, &testSessionsMember{}, source, defaultSidecarUnsentChangesSettings())
		if source.canRead() {
			page = app.OpenUnsentChangesViewController(api)
		}
		page.Start()
		for end := time.Now().Add(testSidecarTimeout); page.GetSnapshot().Read.State != SidecarReadEmpty; time.Sleep(time.Millisecond) {
			if end.Before(time.Now()) {
				t.Fatalf("%s: the page shows %s", way, sidecarTestJson(t, page.GetSnapshot()))
			}
		}
		page.Close()
	}
}

func TestSidecarUnsentChangesOverTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	daemon := &testStorageDaemon{answers: map[string][]any{}}
	fake.answer = daemon.answer
	fake.start()
	app, _, _ := openTestRemoteSidecar(t, socketPath)
	source := &sidecarUnsentChangesCore{owner: app}
	last := func(method string, confirmed bool) *sidecar.DaemonStorageConflictParams {
		t.Helper()
		params := &sidecar.DaemonStorageConflictParams{}
		daemon.last(t, method, confirmed, params)
		return params
	}

	queueId, repoId, agentId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	daemon.on(sidecar.DaemonMethodStorageConflicts, &sidecar.DaemonStorageConflictsReply{Conflicts: []*sidecar.DaemonStorageConflict{
		{QueueId: queueId, RepoId: repoId, Path: "letters/kim.txt", Reason: sidecar.EvsUnsettledReasonChanged, Code: "PATH_CONFLICT",
			Choices: []string{sidecar.EvsConflictMine, sidecar.EvsConflictTheirs}, MadeMs: 5, ByteCount: 4, AgentId: &agentId,
			Theirs: &sidecar.DaemonStorageConflictTheirs{Version: 12, TimeMs: 7, Device: "nas", Versionless: true}},
		nil,
		{QueueId: queueId, RepoId: repoId, Path: "gone.txt", Reason: sidecar.EvsUnsettledReasonChanged, Choices: []string{sidecar.EvsConflictTheirs}, Removed: true, HolderOffline: true},
	}})
	entries, err := source.list(t.Context())
	if err != nil || len(entries) != 2 {
		t.Fatalf("the list: %d, %v", len(entries), err)
	}
	last(sidecar.DaemonMethodStorageConflicts, false)
	if entry := entries[0]; entry.key != queueId.String() || entry.repositoryId != repoId.String() || entry.path != "letters/kim.txt" || entry.reason != SidecarUnsentReasonChanged ||
		entry.code != "PATH_CONFLICT" || len(entry.choices) != 2 || entry.madeMillis != 5 || entry.byteCount != 4 || entry.removed || entry.agentId != agentId.String() ||
		entry.theirs == nil || *entry.theirs != (sidecarUnsentTheirs{version: 12, timeMillis: 7, deviceName: "nas", versionless: true}) {
		t.Errorf("a changed file: %+v, %+v", entry, entry.theirs)
	}
	if entry := entries[1]; !entry.removed || entry.theirs != nil || !entry.holderOffline || entry.agentId != "" {
		t.Errorf("a deletion whose other version is away: %+v", entry)
	}

	daemon.on(sidecar.DaemonMethodStorageConflictsSave, &sidecar.DaemonStorageConflictsReply{Files: []string{"/there/a", "/there/b"}})
	if files, err := source.saveTo(t.Context(), queueId.String(), "/there"); err != nil || !slices.Equal(files, []string{"/there/a", "/there/b"}) {
		t.Errorf("a save: %q, %v", files, err)
	}
	if params := last(sidecar.DaemonMethodStorageConflictsSave, false); params.QueueId != queueId || params.Dir != "/there" {
		t.Errorf("a save was sent as %+v", params)
	}

	version := uint64(12)
	daemon.on(sidecar.DaemonMethodStorageConflictsTake, &sidecar.DaemonStorageConflictsReply{Path: "letters/kim.txt", Queued: true},
		&sidecar.DaemonStorageConflictsReply{}, &sidecar.DaemonStorageConflictsReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalConflictMoved, Message: "why"}})
	if taken, err := source.take(t.Context(), queueId.String(), SidecarUnsentTakeMine, &version); err != nil || *taken != (sidecarUnsentTaken{path: "letters/kim.txt", queued: true}) {
		t.Errorf("mine: %+v, %v", taken, err)
	}
	if params := last(sidecar.DaemonMethodStorageConflictsTake, true); params.QueueId != queueId || params.Take != sidecar.EvsConflictMine || params.Version == nil || *params.Version != 12 {
		t.Errorf("mine was sent as %+v", params)
	}
	if _, err := source.take(t.Context(), queueId.String(), SidecarUnsentTakeDelete, nil); err != nil {
		t.Errorf("a deletion: %v", err)
	}
	if params := last(sidecar.DaemonMethodStorageConflictsTake, true); params.Take != sidecar.EvsConflictDelete || params.Version != nil {
		t.Errorf("a deletion was sent as %+v", params)
	}
	if _, err := source.take(t.Context(), queueId.String(), SidecarUnsentTakeMine, &version); sidecarUnsentErrorOf(err) != SidecarUnsentErrorMoved || errors.Is(err, errSidecarUnsentUnsure) {
		t.Errorf("a file that moved: %v", err)
	}
	// a daemon from before the methods has nothing to show
	var read *sidecarReadError
	if _, err := source.list(t.Context()); !errors.As(err, &read) || read.state != SidecarReadUnavailable {
		t.Errorf("an older daemon: %v", err)
	}
}

// The storage's row is there for as long as something waits.
func TestSidecarStorageStatusCountsTheUnsentChanges(t *testing.T) {
	event, err := json.Marshal(sidecar.NewDaemonStorageState(&sidecar.SidecarStorageState{Conflicts: 2}))
	if err != nil {
		t.Fatal(err)
	}
	wire := &sidecarControlEventStorage{}
	if err := json.Unmarshal(event, wire); err != nil || wire.boundStatus().UnsentCount != 2 {
		t.Errorf("the daemon's: %s, %v", strings.TrimSpace(string(event)), err)
	}
	if status := sidecarStorageStatusOf(&sidecar.SidecarStorageState{Conflicts: 2}); status.UnsentCount != 2 {
		t.Errorf("the core's: %+v", status)
	}
}
