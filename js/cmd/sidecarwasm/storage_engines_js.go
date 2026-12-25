//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// ur.io's page Worker's stores (sidecar DESIGN §18.8's Islands, §18.10; D-SDK-36, D-SOCK-18; owner decision 816), a full
// member device's: an extension's Worker and a page with no member operations link or take none. A quick burner takes
// only the sockets part, by which it reaches the store that holds its member's mailbox: no engine, no disk and no island.
//
//	configure  before the network's Sidecar is made, hands the core the storage service's engines, evs and gkm, and the
//	           origin private file system as its disk (storage_opfs_js.go). On Community with no store indexer the
//	           browser then holds an island of its own; on Pro and Team, and with a store indexer, none opens
//	start      once the network is Community's, adds the Sidecar's sockets part, by which the browser finds and dials
//	           evs/store, the store another device of its network holds. The core lets a page's dial nothing else and
//	           listen on nothing (sidecar.SocketComponentArgs.StoreDialOnly), so an island here is never listed. A Pro
//	           or Team network's page adds none
//
// The engines are the app hosts' (sdk/sidecar_storage_engines.go) and ur daemon's (sidecar/cli/storage_engines.go), sized
// by Storage.MemoryByteCount. sdk's dependency boundary holds each host's to one file, and this module's main to itself.

package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/evsservice"
	"github.com/urnetwork/sidecar/evsservice/dropverify"
	"github.com/urnetwork/sidecar/gkmservice"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The part's name in the network's status.
const pageStorePartName = "stores"

type pageStoreSettings struct {
	// How long a browser that waits for a store another device holds rests between two looks for it, while the page asks.
	ListInterval time.Duration
}

func defaultPageStoreSettings() *pageStoreSettings {
	return &pageStoreSettings{ListInterval: 10 * time.Second}
}

// Registers the part, which a full member device's network takes.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name:            pageStorePartName,
		configureMember: configurePageStores,
		start:           startPageStores,
		startBurner:     startPageStores,
	})
	pageWaitingStores = (*pageNetwork).waitingStores
	pageKeepsNoIsland = (*pageNetwork).keepsNoIsland
	pageAnswerStore = func(network *pageNetwork, number string, decision string) error {
		return answerPageStore(network.local, number, decision)
	}
}

// Whether this browser is enrolled on a Community network and has joined no store of it: a quick burner, which holds no
// island, and a member's browser before its own island admits it, which finds a store either way.
func (self *pageNetwork) awaitsStore() bool {
	status := self.local.Status()
	return (self.memberDevice || self.ephemeral) && self.local.Identity() != nil &&
		status.State != sidecar.SidecarStateRevoked && status.State != sidecar.SidecarStateLocked &&
		pageMayJoinStore(self.local.StorageMode(), self.local.StoreJoinStatus())
}

// Whether a browser may still join a store it finds. A Community device reads island until it joined one, also where it
// holds no island of its own (§11.13.1).
func pageMayJoinStore(mode sidecar.StorageMode, status *sidecar.StorageJoinStatus) bool {
	return mode != sidecar.StorageModeHosted && status.Joined == nil
}

// The stores a waiting browser found, looking again where it found none: a store its device just made is in no earlier
// list, and the page asks while the person has it open, as an app that comes back to the front does.
func (self *pageNetwork) waitingStores() []*sidecarworker.AdmissionStore {
	if !self.awaitsStore() {
		return nil
	}
	status := self.local.StoreJoinStatus()
	stores := pageJoinViewOf(status).Numbers
	if len(stores) == 0 && defaultPageStoreSettings().ListInterval <= time.Since(status.ListedAt) {
		self.local.RefreshStoreJoin()
	}
	return stores
}

// The origin's stores, the program's one: a network opened again shares its files' handles.
var pageStorageFs = sync.OnceValue(func() *opfsStorageFs {
	return newOpfsStorageFs(defaultOpfsSettings())
})

// Whether this member's browser still awaits a store and can keep no island of its own (§18.8's Islands): its network's
// log then has no place here, so only a store another device holds can admit it.
func (self *pageNetwork) keepsNoIsland() bool {
	return self.awaitsStore() && self.lacksIsland()
}

// Whether the browser told that it keeps no store for this network. A quick burner, which holds no island, never asked.
func (self *pageNetwork) lacksIsland() bool {
	return self.memberDevice && !self.ephemeral && pageStorageFs().keepsNone(sidecar.StorageStoreDirectoryName(self.networkId, nil))
}

// Gives settings the storage service's engines and the browser's disk.
func configurePageStores(settings *sidecar.SidecarSettings) error {
	if settings.Connect == nil || settings.Storage == nil {
		return errPageNoApiTransport
	}
	connectSettings := *settings.Connect
	connectSettings.StorageFs = pageStorageFs()
	connectSettings.StorageEngines = newPageStorageEngines(settings.Storage.MemoryByteCount)
	settings.Connect = &connectSettings
	return nil
}

// The network's sockets part, added once the Sidecar is enrolled and its network's store is not hosted.
type pageStores struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Adds the Sidecar's sockets part once it has a Community network, which a browser not yet enrolled gets while its page
// is open, and an upgraded or lapsed one while it runs.
func startPageStores(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.local == nil || (!network.memberDevice && !network.ephemeral) {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(network.ctx)
	self := &pageStores{cancel: cancel, done: make(chan struct{})}
	// an event only wakes the wait, since its goroutine must not block; capacity one, so events coalesce
	wake := make(chan struct{}, 1)
	removeEvents := network.local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	go connect.HandleError(func() {
		defer close(self.done)
		defer removeEvents()
		for network.local.Identity() == nil || network.local.StorageMode() == sidecar.StorageModeHosted {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
		}
		sockets, err := network.local.NewSocketComponent(ctx)
		if err != nil {
			return
		}
		defer sockets.Close()
		remove, err := network.local.AddComponent(sockets)
		if err != nil {
			return
		}
		defer remove()
		<-ctx.Done()
	})
	return self, nil
}

// Takes the sockets part off the Sidecar, and waits until it has ended.
func (self *pageStores) Close() {
	self.cancel()
	<-self.done
}

// The revocation reader both engines take: the store's authenticator, which reads the store's own log alone.
type pageStorageRevocations interface {
	Check(ctx context.Context, principal *sidecar.Principal) error
}

// Answers the engines of a store whose in-process state is bounded by memoryByteCount (Storage.MemoryByteCount).
func newPageStorageEngines(memoryByteCount int64) sidecar.SidecarStorageEngines {
	return func(host *sidecar.ServiceHost) (sidecar.HttpEngine, sidecar.HttpEngine, error) {
		networkId, ok := sidecar.StorageHostNetworkId(host)
		if !ok {
			return nil, nil, errors.New("storage engines: the host is no storage service's")
		}
		revocations, ok := host.Authenticator.(pageStorageRevocations)
		if !ok {
			return nil, nil, errors.New("storage engines: the host's authenticator reads no revocations")
		}
		if host.Budget == nil {
			budget, err := evsservice.NewLocalWriteOrder(host.Clock, nil)
			if err != nil {
				return nil, nil, err
			}
			host.Budget = budget
		}
		// the service closes both engines, which end their own work
		ctx := context.Background()
		settings := evsservice.LocalEvsSettings(memoryByteCount)
		settings.Engine.LocalStoreRoutes = true
		evs, err := evsservice.NewLocalEvs(ctx, host, settings, evsservice.LocalEvsDeps{
			Revocations: revocations,
			ShredGroup: func(ctx context.Context, cluster sidecar.BlobCluster, repoId sidecar.Id, final bool) error {
				return gkmservice.ShredGroup(ctx, host, cluster, repoId, final, nil)
			},
			DropVerifier: pageStorageDropVerifier{},
		})
		if err != nil {
			return nil, nil, err
		}
		gkm, err := gkmservice.NewLocalGkm(ctx, host, nil, gkmservice.LocalGkmDeps{
			NetworkId: networkId, Gate: evs.GateCache(), Revocations: revocations,
		})
		if err != nil {
			evs.Close()
			return nil, nil, err
		}
		return evs, gkm, nil
	}
}

// dropverify.Verify behind evsservice.DropVerifier, the independent reading a drop needs before any delete.
type pageStorageDropVerifier struct{}

func (pageStorageDropVerifier) Verify(ctx context.Context, request *evsservice.DropVerifyRequest) (*evsservice.DropVerifyResult, error) {
	drops := make([]*dropverify.Drop, 0, len(request.Drops))
	for _, drop := range request.Drops {
		drops = append(drops, &dropverify.Drop{DropId: drop.DropId, RefId: drop.RefId, Version: drop.Version})
	}
	var executed func(dropId sidecar.Id) bool
	if request.Liveness != nil {
		executed = request.Liveness.Executed
	}
	result, err := dropverify.Verify(ctx, &dropverify.Request{
		Cluster: request.Cluster, SegmentCluster: request.SegmentCluster, RepoId: request.RepoId, JobId: request.JobId,
		Round: request.Round, Marked: request.Marked, Since: request.Since, Drops: drops,
		Executed: executed, LockStanding: request.LockStanding, Pace: request.Pace,
	})
	if err != nil {
		return nil, err
	}
	lateMarks := make([]evsservice.DropScanId, 0, len(result.LateMarks))
	for _, id := range result.LateMarks {
		lateMarks = append(lateMarks, evsservice.DropScanId{Id: id.Id, Kind: evsservice.DropIdKind(id.Kind)})
	}
	return &evsservice.DropVerifyResult{
		Snapshot: result.Snapshot, Disagree: result.Disagree, Detail: result.Detail, LateMarks: lateMarks,
		Cancelled: result.Cancelled, Locked: result.Locked, ScanByteCount: result.ScanByteCount,
	}, nil
}
