//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The desktop menu's Programs section over a remote-mode app's Sidecar
// (sidecar_network_menu_programs.go): its read goes to ur daemon's own program.list
// (the root's program_daemon.go, which builds on desktop legs alone, as this
// file does) with the status option the daemon reads strictly, and answers
// what the local core answers over the same list.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Over one list, the menu's read on the remote backend through the daemon's
// methods equals its read on the local one, and a menu opened over the remote
// Sidecar shows the running program.
func TestNetworkMenuProgramsFromARemoteSidecar(t *testing.T) {
	world := newTestProgramsWorld()
	migration := world.program("Repo migration", "migrator")
	world.measuredAgent("migrator", migration.Id, sidecar.AgentStateWorking)
	world.program("Weekly report", "entry")
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.NewDaemonProgramMethods(&sidecar.DaemonProgramArgs{
		List: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramList, error) {
			return world.list()
		},
	}) {
		methods[method.Name] = method
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		method := methods[name]
		if method == nil {
			return nil, errors.New("method not found")
		}
		return method.Handler(ctx, &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params, Confirmed: confirmed})
	}

	local := newSidecarNetworkMenuProgramsSource(world.wrapper())
	remotePrograms := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	remote := newSidecarNetworkMenuProgramsSource(remotePrograms)
	localPrograms, err := local.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	remoteRead, err := remote.list(t.Context())
	if err != nil {
		t.Fatalf("the read over the daemon: %v", err)
	}
	if len(localPrograms) != 2 || !reflect.DeepEqual(localPrograms, remoteRead) {
		t.Fatalf("the local backend read %+v, the remote one %+v", localPrograms, remoteRead)
	}
	daemon.testComputeDaemon.stateLock.Lock()
	calls := append([]testComputeDaemonCall{}, daemon.testComputeDaemon.calls...)
	daemon.testComputeDaemon.stateLock.Unlock()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodProgramList || calls[0].confirmed {
		t.Fatalf("the read called %+v", calls)
	}
	params := &sidecar.DaemonProgramListParams{}
	if err := json.Unmarshal(calls[0].params, params); err != nil || params.Part != string(sidecar.ProgramListPartAll) ||
		!params.Status || params.Search != "" || params.Favorites {
		t.Fatalf("the read's params %s: %+v, %v", calls[0].params, params, err)
	}

	waits := make(chan chan time.Time, 64)
	owner := &Sidecar{ctx: t.Context()}
	owner.programs = remotePrograms
	// the remote subscription's periodic reads never come; the opening's read is enough here
	remotePrograms.after = func(d time.Duration) <-chan time.Time {
		return nil
	}
	menu := newTestingNetworkMenuOverSidecar(t, owner, waits)
	menu.vc.MenuOpened()
	snapshot := menu.until(t, "the menu over the remote Sidecar did not show the running program", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsShown
	})
	if snapshot.Programs.Len() != 1 || snapshot.Programs.Get(0).ProgramId != migration.Id.String() ||
		snapshot.Programs.Get(0).Group != NetworkMenuProgramGroupWorking {
		t.Fatalf("over the remote Sidecar: %v", testingNetworkMenuProgramIds(snapshot.Programs))
	}
}
