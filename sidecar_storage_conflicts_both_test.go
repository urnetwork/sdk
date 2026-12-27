//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// From the app's own core, opened as an app opens it, and over the daemon's own methods on its socket: each call gets to the
// core, which knows no such change, and none is done without the person's yes. That a change is kept, and what each choice
// does, is the core's to test (evs_queue_kept_test.go), and the journeys in cgo/alone walk it on each app's page.
func TestSidecarStorageConflictsInBothWays(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, _, _ := owner.api(t, ctx, nil)
	names := []string{sidecarMethodStorageConflicts, sidecarMethodStorageConflictsSave, sidecarMethodStorageConflictsTake}
	methods := slices.DeleteFunc(sidecar.DaemonStorageMethods(nil), func(method *sidecar.DaemonMethod) bool { return !slices.Contains(names, method.Name) })
	connect.AssertEqual(t, len(methods), len(names))
	for way, app := range map[string]*Sidecar{"the app's own core": owner.local, "the daemon": newTestEnrolledDaemon(t, owner.local, methods...)} {
		source := &sidecarStorageConflictsCoreSource{owner: app, settings: defaultSidecarStorageConflictsSourceSettings()}
		if found, err := source.conflicts(ctx); err != nil || len(found) != 0 {
			t.Fatalf("%s: %d changes, %v", way, len(found), err)
		}
		gone, version := sidecar.NewId(), uint64(3)
		_, saveErr := source.save(ctx, gone, t.TempDir())
		_, takeErr := source.settle(ctx, gone, SidecarStorageConflictTakeTheirs, &version)
		_, againErr := source.settle(ctx, gone, SidecarStorageConflictTakeAgain, nil)
		for act, err := range map[string]error{"save": saveErr, "take": takeErr, "again": againErr} {
			if sidecarStorageConflictErrorOf(err, "lost") != sidecarStorageConflictSettled {
				t.Errorf("%s: %s of a change that is gone: %v", way, act, err)
			}
		}
		_, remote := app.viewBackends()
		if remote != nil {
			// as another program would ask it
			var answer json.RawMessage
			params := &sidecarStorageConflictsWireParams{QueueId: &gone, Take: SidecarStorageConflictTakeDelete}
			var refused *sidecarControlError
			if err := remote.call(ctx, sidecarMethodStorageConflictsTake, params, false, &answer); !errors.As(err, &refused) {
				t.Errorf("a choice that no person confirmed: %s, %v", answer, err)
			}
			continue
		}
		page := app.OpenStorageConflictsViewController(api)
		page.Start()
		for end := time.Now().Add(testSidecarTimeout); page.GetSnapshot().Read.State != SidecarReadEmpty; time.Sleep(time.Millisecond) {
			if end.Before(time.Now()) {
				t.Fatalf("%s: the page shows %s", way, sidecarTestJson(t, page.GetSnapshot()))
			}
		}
		page.Close()
	}
}
