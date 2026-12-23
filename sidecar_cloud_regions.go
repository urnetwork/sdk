//go:build !ios_extension && !js && !sidecar_page && !sidecar_http

// CL5, QD-2178. A regional price and timing read cannot become a plan.
// No credential, invite or change to CL1 is involved. A desktop app's
// daemon makes the same read on this device (owner decision 1100).
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// The longest a daemon's comparison may take: it times each region in turn.
const sidecarCloudCompareTimeout = time.Minute

// The two comparisons, the wizard's in this process or the daemon's.
type sidecarCloudComparisons interface {
	Regions(ctx context.Context, question sidecar.CloudPlanArgs) ([]sidecar.CloudRegionOffer, error)
	EnclaveOffers(ctx context.Context, request sidecar.CloudPlanArgs) ([]sidecar.CloudEnclaveOffer, error)
}

// One comparison's reads, and whether the visit that asked still stands.
type sidecarCloudVisit struct {
	sidecarCloudComparisons
	current func() bool
}

// Compare regions only on the device the person asked to compare from.
// The app explains the selected cloud will see a connection first.
func (self *SidecarCloudSetup) Regions(spec *SidecarCloudSpec, callback SidecarBytesCallback) {
	if callback == nil {
		return
	}
	var requested SidecarCloudSpec
	if spec != nil && !spec.Store && (spec.Services == nil || spec.Services.Len() == 0) {
		requested = *spec
		requested.Services = nil
	}
	go func() {
		reply, err := traceWithReturnError(func() (*SidecarBytes, error) {
			data, err := self.regionPrices(requested)
			return sidecarCloudComparisonBytes(data, err, "Regional prices and times are unavailable on this device."), nil
		})
		callback.Result(reply, err)
	}()
}

// A comparison's rows, or the id a screen shows without them. An older daemon is the one refusal told apart.
func sidecarCloudComparisonBytes(data []byte, err error, unavailable string) *SidecarBytes {
	switch {
	case errors.Is(err, errSidecarRemoteNoMethod):
		return &SidecarBytes{Code: SidecarErrorUnsupported, Message: "the ur daemon this app uses does not compare prices yet: update it"}
	case err != nil || len(data) == 0:
		return &SidecarBytes{Code: sidecar.CloudCodeNotOffered, Message: unavailable}
	}
	return &SidecarBytes{Ok: true, Data: data}
}

// Make a read-only visit through this device's registered adapter.
// No cached timing, key, plan or account results from the request.
func (self *SidecarCloudSetup) regionPrices(spec SidecarCloudSpec) ([]byte, error) {
	if spec.Region != "" || spec.Size == "" || spec.Cloud != sidecar.CloudAws || sidecarCloudAdapterFactories[spec.Cloud] == nil ||
		spec.Kind != sidecar.CloudKindAgentsEnclave && spec.Kind != sidecar.CloudKindIndexerEnclave {
		return nil, nil
	}
	disk, err := sidecarCloudDiskGiB(spec.DiskByteCount)
	if err != nil {
		return nil, nil
	}
	visit := self.comparisonVisit()
	if visit == nil {
		return nil, nil
	}
	regions, err := visit.Regions(self.ctx(), sidecar.CloudPlanArgs{Cloud: spec.Cloud, Kind: spec.Kind, Shape: spec.Size, DataDiskGiB: disk})
	return sidecarCloudRows(visit, regions, err)
}

// The rows as the app reads them, none of an ended visit's.
func sidecarCloudRows[T any](visit *sidecarCloudVisit, rows []T, err error) ([]byte, error) {
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	data, err := json.Marshal(rows)
	if err != nil || !visit.current() {
		return nil, err
	}
	return data, nil
}

// The visit that compares now: the wizard in this process, or the daemon's on the network the app follows. Nil for
// none, and never one in place of the other.
func (self *SidecarCloudSetup) comparisonVisit() *sidecarCloudVisit {
	if self == nil || self.owner == nil || self.args == nil || self.ctx().Err() != nil {
		return nil
	}
	closed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.closed
	}
	if remote := self.args.remote; remote != nil {
		// no network named is the one the daemon hosts, as for an app that follows a ur it did not pair
		scope := sidecarAutoApprovalsRemoteScopeOf(remote)
		visit := &sidecarCloudVisit{
			sidecarCloudComparisons: &sidecarCloudRemoteComparisons{remote: remote, network: scope.network},
			current: func() bool {
				return !closed() && self.ctx().Err() == nil && sidecarAutoApprovalsRemoteScopeOf(remote) == scope
			},
		}
		if scope.closed || !visit.current() {
			return nil
		}
		return visit
	}
	local := self.args.local
	if local == nil || self.owner.Core() != local {
		return nil
	}
	wizard := self.registeredRegionWizard()
	if wizard == nil {
		return nil
	}
	return &sidecarCloudVisit{sidecarCloudComparisons: wizard, current: func() bool {
		if self.owner.Core() != local || self.ctx().Err() != nil {
			return false
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return !self.closed && self.wizard == wizard
	}}
}

// The daemon's comparisons (the root's daemon_cloud_offers.go), each on a session of its own, which ends with ctx: the
// daemon stops where the app left. The call is confirmed, being the person's own ask.
type sidecarCloudRemoteComparisons struct {
	remote  sidecarBackend
	network string
}

// See sidecarCloudComparisons.
func (self *sidecarCloudRemoteComparisons) Regions(ctx context.Context, question sidecar.CloudPlanArgs) ([]sidecar.CloudRegionOffer, error) {
	params := &sidecar.DaemonCloudRegionsParams{
		Network: self.network, Cloud: question.Cloud, Kind: question.Kind, Shape: question.Shape, DataDiskGiB: question.DataDiskGiB,
	}
	rows := []sidecar.CloudRegionOffer{}
	err := sidecarRemoteError(sidecarCloudCall(ctx, self.remote, sidecarCloudCompareTimeout, sidecar.DaemonMethodCloudRegions, params, true, &rows))
	return rows, err
}

// See sidecarCloudComparisons.
func (self *sidecarCloudRemoteComparisons) EnclaveOffers(ctx context.Context, request sidecar.CloudPlanArgs) ([]sidecar.CloudEnclaveOffer, error) {
	params := &sidecar.DaemonCloudEnclaveOffersParams{
		Network: self.network, Kind: request.Kind, Shape: request.Shape, DataDiskGiB: request.DataDiskGiB,
	}
	rows := []sidecar.CloudEnclaveOffer{}
	err := sidecarRemoteError(sidecarCloudCall(ctx, self.remote, sidecarCloudCompareTimeout, sidecar.DaemonMethodCloudEnclaveOffers, params, true, &rows))
	return rows, err
}

// A registered adapter must come from this same visit. Never retry a
// refused local setup with a different credential source or a daemon.
func (self *SidecarCloudSetup) registeredRegionWizard() *sidecar.CloudWizard {
	wizard, remote, err := self.backend()
	if err != nil || remote != nil {
		return nil
	}
	return wizard
}
