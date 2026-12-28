//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// This device's search status and policy through both backends over one core: the settings screen shows and sets the
// same thing whether the app holds the core or ur daemon does. search.policy was sent by this package and served by
// nothing, and search.status answered the search tool's list where this package reads one summary, so neither worked
// on an attached desktop.

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An engine that finds nothing and answers one status.
type testSearchStatusEngine struct {
	status sidecar.SearchStatus
}

func (self *testSearchStatusEngine) Search(ctx context.Context, request *sidecar.SearchRequest) (*sidecar.SearchStream, error) {
	return nil, sidecar.ErrSidecarSearchUnavailable
}

func (self *testSearchStatusEngine) Status(repoId *sidecar.Id) (*sidecar.SearchStatus, error) {
	status := self.status
	return &status, nil
}

func TestSidecarSearchSettingsAlikeOnBothBackends(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	uninstall, err := local.Core().InstallSearchEngine(&testSearchStatusEngine{status: sidecar.SearchStatus{
		IndexOn: true, FormatSupported: true, LatestFrom: time.UnixMilli(1766000000000), AllCachedThrough: time.UnixMilli(1765000000000),
		AllCachedByteCount: 4096, AllMissingByteCount: 1024, Uncovered: 3,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(uninstall)
	// the engine is the test's own, so no attached file service has to give this process its search
	backend := &sidecarSearchCoreBackend{local: local.Core()}
	local.stateLock.Lock()
	local.searchBackend = backend
	local.stateLock.Unlock()
	remote, _ := newTestDaemonPair(t, local.Core(), append(sidecar.DaemonSearchMethods(nil), sidecar.DaemonSearchSyncMethods()...))
	searches := map[string]*SidecarSearch{"local": local.GetSearch(), "daemon": remote.GetSearch()}
	repoId := newId([16]byte(sidecar.NewId()))
	requireStatus := func(step string, repoId *Id, policy string) {
		t.Helper()
		localStatus, daemonStatus := searches["local"].GetStatus(repoId), searches["daemon"].GetStatus(repoId)
		if localStatus == nil || localStatus.Policy != policy || localStatus.Uncovered != 3 || localStatus.LatestFromMillis != 1766000000000 {
			t.Errorf("%s: this process's status %+v", step, localStatus)
		}
		if !reflect.DeepEqual(localStatus, daemonStatus) {
			t.Errorf("%s: the statuses differ: %+v, %+v", step, localStatus, daemonStatus)
		}
	}
	set := func(name string, repoId *Id, policy string) *SidecarResult {
		callback, results := testSidecarResultCallback()
		searches[name].SetPolicy(repoId, policy, callback)
		return <-results
	}
	standing := searches["local"].GetStatus(nil)
	if standing == nil {
		t.Fatal("the core answers no status")
	}
	requireStatus("before", nil, standing.Policy)
	for _, name := range []string{"local", "daemon"} {
		if result := set(name, repoId, sidecar.SearchPolicyNever); !result.Ok {
			t.Fatalf("%s: a repo's policy: %+v", name, result)
		}
		requireStatus(name+": a repo's", repoId, sidecar.SearchPolicyNever)
		requireStatus(name+": every other", nil, standing.Policy)
		if result := set(name, nil, sidecar.SearchPolicyOnDemand); !result.Ok {
			t.Fatalf("%s: every repo's policy: %+v", name, result)
		}
		requireStatus(name+": every repo's clears the repo's own", repoId, sidecar.SearchPolicyOnDemand)
		if result := set(name, nil, ""); !result.Ok {
			t.Fatalf("%s: the host's default: %+v", name, result)
		}
		requireStatus(name+": the default again", repoId, standing.Policy)
		if result := set(name, nil, "sometimes"); result.Ok || result.Code == "" {
			t.Errorf("%s: a policy that is none: %+v", name, result)
		}
	}
}
