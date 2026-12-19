//go:build !ios_extension && !js

// Read recommendations from the active model host and commit only a reviewed selection.
package sdk

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/urnetwork/sidecar"
)

// The daemon accepts the catalog's filters inline on the desktop.
// Mobile clients send those same fields without depending on a daemon build.
type sidecarControlPickerParams struct {
	Network string `json:"network,omitempty"`
	sidecar.InferModelsFilter
}

// Return the task-specific groups, member disclosures, score details and
// recommendations. The host evaluates both its own hardware and its policy.
func (self *SidecarModels) Picker(task string, showAll bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if task == "" {
			task = string(sidecar.PickerChat)
		}
		if sidecar.PickerTask(task).Label() == "" {
			return "", errSidecarModelsRequest
		}
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		filter := sidecar.InferModelsFilter{Task: task, All: showAll}
		var listing *sidecar.InferModelsListing
		if remote != nil {
			network := sidecarSupportNetwork(remote)
			generation := remote.generation()
			params := &sidecarControlPickerParams{Network: network, InferModelsFilter: filter}
			data, err := self.remoteJson(remote, sidecarControlMethodModelsList, params, false)
			if err != nil {
				return "", err
			}
			if network != sidecarSupportNetwork(remote) || generation != remote.generation() {
				return "", errors.New("the model host changed")
			}
			listing = &sidecar.InferModelsListing{}
			if err := json.Unmarshal([]byte(data), listing); err != nil {
				return "", err
			}
		} else {
			pull, _ := local.InferPull()
			listing, err = local.InferModels(self.ctx, &filter, pull)
			if err != nil {
				return "", err
			}
		}
		if listing == nil || listing.Picker == nil || listing.Picker.Task != sidecar.PickerTask(task) {
			return "", errSidecarModelsRequest
		}
		data, err := json.Marshal(listing.Picker)
		return string(data), err
	})
}

// Save one confirmed choice after both members have been disclosed.
// An empty id removes a previously saved choice without changing other tasks.
func (self *SidecarModels) SetPick(task string, id string, acknowledged bool) error {
	if sidecar.PickerTask(task).Label() == "" {
		return errSidecarModelsRequest
	}
	if id != "" {
		pair, ok := sidecar.ParsePickerCombination(id)
		if !ok || (pair.Mentor != "" && task == string(sidecar.PickerChat)) {
			return errSidecarModelsRequest
		}
	}
	data, err := json.Marshal(&sidecar.InferModelsChange{Picks: map[string]string{task: id}, AcknowledgePair: acknowledged})
	if err != nil {
		return err
	}
	return self.SetSettings(string(data))
}

// Apply the reviewed recommendations in one authenticated write.
// The confirmation includes every displayed task and its combination id, or an
// empty id for a task with no recommendation. Never adopt a changed choice.
func (self *SidecarModels) ResetPicks(reviewedJson string, confirmed bool) error {
	if !confirmed {
		return sidecar.ErrHarnessPersonOnly
	}
	var reviewed map[string]string
	if err := json.Unmarshal([]byte(reviewedJson), &reviewed); err != nil || len(reviewed) != len(sidecar.PickerTasks()) {
		return errSidecarModelsRequest
	}
	_, remote, err := self.backend()
	if err != nil {
		return err
	}
	var network string
	var generation int64
	if remote != nil {
		network = sidecarSupportNetwork(remote)
		generation = remote.generation()
	}
	changes := map[string]string{}
	for _, task := range sidecar.PickerTasks() {
		data, err := self.Picker(string(task), false)
		if err != nil {
			return err
		}
		var view sidecar.InferPicker
		if err := json.Unmarshal([]byte(data), &view); err != nil {
			return err
		}
		changes[string(task)] = ""
		if len(view.Recommendations) > 0 {
			row := view.Entry(view.Recommendations[0])
			if row == nil || row.Disabled != "" || !row.Tag.Recommended || row.WholeTask {
				return errSidecarModelsRequest
			}
			if pair, ok := sidecar.ParsePickerCombination(row.Id); !ok || pair.Mentor != "" && task == sidecar.PickerChat {
				return errSidecarModelsRequest
			}
			changes[string(task)] = row.Id
		}
	}
	if !maps.Equal(reviewed, changes) {
		return errSidecarModelsRequest
	}
	change := &sidecar.InferModelsChange{Picks: changes, AcknowledgePair: true}
	if remote != nil {
		if network != sidecarSupportNetwork(remote) || generation != remote.generation() {
			return errSidecarModelsRequest
		}
		// Bind the whole reset to the host that furnished all seven views.
		params := &sidecarControlModelsSetParams{Network: network, InferModelsChange: change}
		if _, err := self.remoteJson(remote, sidecarControlMethodModelsSet, params, true); err != nil {
			return err
		}
		self.changed()
		return nil
	}
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	return self.SetSettings(string(data))
}
