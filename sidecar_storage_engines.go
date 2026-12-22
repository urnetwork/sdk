//go:build !ios_extension && !js

// The storage service's engines on an app host (§5.4's SidecarConnectSettings.StorageEngines, D-REPO-10, §18.10): evs
// and gkm, built over the ServiceHost the core's storage service filled for the one store an app may hold, its own
// device's island (owner decision 816). They are ur daemon's (sidecar/cli/storage_engines.go), sized by the host
// class's in-process state instead of a daemon's: on Community a phone keeps every repo of its island in its own
// container and serves it while the app is open. The network extension and the js leg link neither engine: they hold
// no store.
//
// Only an app's own Sidecar sets these, and it holds its own island alone: a store indexer is an always-on ur daemon.

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/evsservice"
	"github.com/urnetwork/sidecar/evsservice/dropverify"
	"github.com/urnetwork/sidecar/gkmservice"
)

// The revocation reader both engines take: the store's authenticator, which reads the store's own log alone.
type sidecarStorageRevocations interface {
	Check(ctx context.Context, principal *sidecar.Principal) error
}

// Answers the engines of a store whose in-process state is bounded by memoryByteCount (Storage.MemoryByteCount).
func newSidecarStorageEngines(memoryByteCount int64) sidecar.SidecarStorageEngines {
	return func(host *sidecar.ServiceHost) (sidecar.HttpEngine, sidecar.HttpEngine, error) {
		networkId, ok := sidecar.StorageHostNetworkId(host)
		if !ok {
			return nil, nil, errors.New("storage engines: the host is no storage service's")
		}
		revocations, ok := host.Authenticator.(sidecarStorageRevocations)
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
			DropVerifier: sidecarStorageDropVerifier{},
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
type sidecarStorageDropVerifier struct{}

func (sidecarStorageDropVerifier) Verify(ctx context.Context, request *evsservice.DropVerifyRequest) (*evsservice.DropVerifyResult, error) {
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
