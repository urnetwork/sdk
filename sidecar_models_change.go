//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_models_change.go -- a change of the person's models settings, and the
// model catalog of a task type, from the core in this process or through its
// daemon. Models() and the screens' controllers both call it, natively and in
// ur.io's page Worker.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The daemon's model methods, as infer_daemon.go names them.
const (
	sidecarControlMethodModelsList     = "models.list"
	sidecarControlMethodModelsSettings = "models.settings"
	sidecarControlMethodModelsSet      = "models.set"
	sidecarControlMethodModelsEgresses = "models.egresses"
)

// The params the daemon's model methods take; the daemon reads params strictly.
type sidecarControlModelsParams struct {
	Network string `json:"network,omitempty"`
}

// models.list's for one task type: the catalog's filters beside the network. A
// client sends the same fields whichever build its daemon is.
type sidecarControlPickerParams struct {
	Network string `json:"network,omitempty"`
	sidecar.InferModelsFilter
}

// models.set's: the change beside the network.
type sidecarControlModelsSetParams struct {
	Network string `json:"network,omitempty"`
	*sidecar.InferModelsChange
}

// A request the method cannot take; the text names no value it held.
var errSidecarModelsRequest = errors.New("models: the request is malformed")

// Whether a change can be sent: one that changes something, whose residency
// reads, and a cache choice by itself.
func sidecarCheckModelsChange(change *sidecar.InferModelsChange) error {
	if change.Residency != nil {
		if err := change.Apply(&sidecar.HarnessModelsKey{}); err != nil {
			return fmt.Errorf("%w: %w", errSidecarModelsRequest, err)
		}
	}
	if mode := change.CacheLonger; mode != nil {
		rest := *change
		rest.CacheLonger = nil
		if !rest.Empty() || *mode != sidecar.HarnessCacheLongerAuto && *mode != sidecar.HarnessCacheLongerOff {
			return errSidecarModelsRequest
		}
	}
	if change.Empty() {
		return fmt.Errorf("%w: no change", errSidecarModelsRequest)
	}
	return nil
}

// Makes a change that was checked and that the person made in the app's UI. A
// daemon must say that it made one of where the models run, of the privacy tiers, of
// the search engine or of the cache: an older one does not know them.
func sidecarSetModels(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend, change *sidecar.InferModelsChange) error {
	if remote == nil {
		_, err := core.InferSetModels(ctx, change)
		return err
	}
	params := &sidecarControlModelsSetParams{Network: sidecarBackendNetwork(remote), InferModelsChange: change}
	var reply json.RawMessage
	if err := remote.call(ctx, sidecarControlMethodModelsSet, params, true, &reply); err != nil {
		return err
	}
	after := &sidecar.InferModelsSettings{}
	if change.AnySeller != nil || change.AddSeller != "" || change.RemoveSeller != "" || change.Residency != nil {
		if json.Unmarshal(reply, after) != nil || change.CheckPlacementReply(after) != nil {
			return fmt.Errorf("%w: the daemon did not confirm the placement setting", errSidecarModelsRequest)
		}
	}
	if change.Tiers != nil {
		// a daemon from before the tiers would leave them all on
		if json.Unmarshal(reply, after) != nil || !sidecarSameModelTiers(after.Tiers, *change.Tiers) {
			return fmt.Errorf("%w: the daemon did not confirm the privacy tiers", errSidecarModelsRequest)
		}
	}
	if engine := change.SearchEngine; engine != nil {
		if json.Unmarshal(reply, after) != nil || after.SearchEngine != *engine {
			return fmt.Errorf("%w: the daemon did not confirm the search engine", errSidecarModelsRequest)
		}
	}
	if mode := change.CacheLonger; mode != nil {
		if json.Unmarshal(reply, after) != nil || after.CacheLonger != *mode {
			return fmt.Errorf("%w: the daemon did not confirm the cache setting", errSidecarModelsRequest)
		}
	}
	return nil
}

// Whether both are the same tiers, in any order.
func sidecarSameModelTiers(tiers []sidecar.ModelTier, others []sidecar.ModelTier) bool {
	return !slices.ContainsFunc(sidecar.ModelTiersAll(), func(tier sidecar.ModelTier) bool {
		return slices.Contains(tiers, tier) != slices.Contains(others, tier)
	})
}

// The models of a task type, all of them, each with its reason where it can't
// run.
func sidecarModelsOfTask(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend, task string) (*sidecar.InferModelsListing, error) {
	filter := sidecar.InferModelsFilter{Task: task, All: true}
	if remote != nil {
		return sidecarDaemonCall[sidecar.InferModelsListing](ctx, remote, sidecarControlMethodModelsList, false, func(network string) any {
			return &sidecarControlPickerParams{Network: network, InferModelsFilter: filter}
		})
	}
	// a core that keeps no state on a disk lists its local models with no file
	pull, _ := core.InferPull()
	return core.InferModels(ctx, &filter, pull)
}

// The person's models settings as this device reads them.
func sidecarModelsSettingsOf(ctx context.Context, core *sidecar.Sidecar, remote sidecarBackend) (*sidecar.InferModelsSettings, error) {
	if remote != nil {
		return sidecarDaemonCall[sidecar.InferModelsSettings](ctx, remote, sidecarControlMethodModelsSettings, false, func(network string) any {
			return &sidecarControlModelsParams{Network: network}
		})
	}
	return core.InferModelsSettings(ctx)
}
