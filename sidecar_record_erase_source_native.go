//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_record_erase_source_native.go -- the record of the Sidecar in this process, or of the daemon this app is
// paired with. No harness has to be open for it.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarRecordEraseNativeSource struct {
	sidecarViewMember
	owner *Sidecar
}

func newSidecarRecordEraseSource(owner *Sidecar, api *Api) sidecarRecordEraseSource {
	return &sidecarRecordEraseNativeSource{sidecarViewMember: newSidecarViewMember(owner, api), owner: owner}
}

// Asks the core here with ofCore, or the daemon for method.
func sidecarRecordEraseCall[T any](
	ctx context.Context,
	owner *Sidecar,
	ofCore func(core *sidecar.Sidecar) (*T, error),
	method string,
	confirmed bool,
	paramsOf func(network string) any,
) (*T, error) {
	core, remote := owner.viewBackends()
	switch {
	case core != nil:
		return ofCore(core)
	case remote != nil:
		answer, err := sidecarDaemonCall[T](ctx, remote, method, confirmed, paramsOf)
		return answer, sidecarRecordEraseRemoteError(err)
	}
	return nil, errSidecarViewNotBuilt()
}

// The daemon's refusals as the core's own.
func sidecarRecordEraseRemoteError(err error) error {
	known := []error{}
	for _, refusal := range sidecarRecordEraseRefusals {
		known = append(known, refusal.err)
	}
	return sidecarRemoteKnown(sidecarRemoteError(err), known...)
}

func (self *sidecarRecordEraseNativeSource) sessions(ctx context.Context) (*sidecarRecordEraseRuns, error) {
	sizes, err := sidecarRecordEraseCall(ctx, self.owner, func(core *sidecar.Sidecar) (*sidecar.SessionSizes, error) {
		return sidecarRecordEraseCoreSizes(ctx, core)
	}, sidecarControlMethodHarnessRuns, false, func(network string) any {
		return &sidecarControlHarnessRunsParams{Network: network}
	})
	if err != nil {
		return nil, err
	}
	return &sidecarRecordEraseRuns{sizes: sizes, deviceNames: sidecarDeviceNames(ctx, self.owner)}, nil
}

func (self *sidecarRecordEraseNativeSource) search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error) {
	filter := sidecar.SessionSearchFilter{Query: query}
	return sidecarRecordEraseCall(ctx, self.owner, func(core *sidecar.Sidecar) (*sidecar.SessionSearchResult, error) {
		return core.SearchSessions(ctx, &filter)
	}, sidecarControlMethodHarnessRunsSearch, true, func(network string) any {
		return &sidecarControlHarnessRunsSearchParams{Network: network, SessionSearchFilter: filter}
	})
}

func (self *sidecarRecordEraseNativeSource) plan(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPrunePlan, error) {
	return sidecarRecordEraseCall(ctx, self.owner, func(core *sidecar.Sidecar) (*sidecar.SessionPrunePlan, error) {
		return sidecarRecordEraseCorePlan(ctx, core, spec)
	}, sidecarControlMethodHarnessRunsPrunePlan, false, func(network string) any {
		return &sidecarControlHarnessRunsPruneParams{Network: network, SessionPruneSpec: *spec}
	})
}

// On a control session of its own, whose bound stands still while the daemon says that the request waits
// (sidecarHarnessRemoteHistory.Prune).
func (self *sidecarRecordEraseNativeSource) erase(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error) {
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		return sidecarRecordEraseCoreErase(ctx, core, spec)
	case remote != nil:
		pruned := &sidecar.SessionPruned{}
		params := &sidecarControlHarnessRunsPruneParams{Network: sidecarBackendNetwork(remote), SessionPruneSpec: *spec}
		if err := sidecarConfigSaveApart(ctx, remote, sidecarControlMethodHarnessRunsPrune, params, pruned); err != nil {
			return nil, sidecarRecordEraseRemoteError(err)
		}
		return pruned, nil
	}
	return nil, errSidecarViewNotBuilt()
}
