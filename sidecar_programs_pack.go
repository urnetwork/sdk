//go:build !ios_extension && !js

// The person's imports from public sources. A write carries the exact
// preview, update, removal or warning they reviewed in the app.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/urnetwork/sidecar"
)

// Featured cards for this category on the enrolled network. Empty means all.
func (self *SidecarPrograms) Featured(category string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.packChange(sidecar.DaemonMethodPackFeatured, &sidecar.ProgramPackChange{Category: category})
	})
}

// Resolve a link or a featured name with the selected options and show the review.
func (self *SidecarPrograms) Detect(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecar.ProgramPackRequest{}
		if !json.Valid([]byte(requestJson)) || sidecarComputeDecode(requestJson, request) != nil ||
			request.Input == "" || request.Network != "" || request.Reference != nil || request.Offer != nil {
			return "", errSidecarProgramsRequest
		}
		return self.packRequest(sidecar.DaemonMethodPackDetect, request)
	})
}

// Request approval for the pinned reference and offer from the displayed review.
func (self *SidecarPrograms) Get(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var request struct {
			Reference *sidecar.ProgramImportReference `json:"reference"`
			Offer     *sidecar.ProgramImportOffer     `json:"offer"`
		}
		if !json.Valid([]byte(requestJson)) || sidecarComputeDecode(requestJson, &request) != nil || request.Offer == nil ||
			request.Offer.Provider == "" || request.Offer.PricePerHour == 0 || request.Reference == nil {
			return "", errSidecarProgramsRequest
		}
		reference := request.Reference
		if reference.Name == "" || reference.Fields == nil || reference.Enclave != "" || reference.Snapshot != "" || reference.Removed || reference.Fields.UpdateOf != "" {
			return "", errSidecarProgramsRequest
		}
		return self.packRequest(sidecar.DaemonMethodPackGet, &sidecar.ProgramPackRequest{Reference: reference, Offer: request.Offer})
	})
}

// An empty name lists all of this member's installations.
func (self *SidecarPrograms) InstalledPacks(name string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.packRequest(sidecar.DaemonMethodPackList, &sidecar.ProgramPackRequest{Input: name})
	})
}

// Get alone confirms an act here. The backend chooses the network.
func (self *SidecarPrograms) packRequest(method string, request *sidecar.ProgramPackRequest) (string, error) {
	if local := self.args.local; local != nil {
		settings, err := local.ProgramPacks()
		if err != nil {
			return "", err
		}
		switch method {
		case sidecar.DaemonMethodPackDetect:
			return sidecarProgramsJson(settings.DetectPack(self.ctx(), request))
		case sidecar.DaemonMethodPackGet:
			return sidecarProgramsJson(settings.GetPack(self.ctx(), request.Reference, request.Offer, true))
		case sidecar.DaemonMethodPackList:
			return sidecarProgramsJson(settings.ShownPacks(self.ctx(), request.Input))
		}
		return "", errSidecarProgramsRequest
	}
	request.Network = sidecarSupportNetwork(self.args.remote)
	return self.remotePack(method, request, method == sidecar.DaemonMethodPackGet)
}

// Review the upstream changes with the person's selected files to retain.
func (self *SidecarPrograms) ReviewPackUpdate(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.packDecision(sidecar.DaemonMethodPackChanges, requestJson)
	})
}

// Apply only the reviewed change, including any required licence decision.
func (self *SidecarPrograms) Update(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.packDecision(sidecar.DaemonMethodPackUpdate, requestJson)
	})
}

// Read the exact removal scope and its digest before showing a confirmation.
func (self *SidecarPrograms) ReviewPackRemoval(name string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.packChange(sidecar.DaemonMethodPackRemoval, &sidecar.ProgramPackChange{Input: name})
	})
}

// Remove the reviewed installation only.
func (self *SidecarPrograms) Remove(requestJson string) error {
	return traceWithError(func() error {
		_, err := self.packDecision(sidecar.DaemonMethodPackRemove, requestJson)
		return err
	})
}

// Return this device's warning for the installed version, if any.
func (self *SidecarPrograms) PackWarning(name string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.packChange(sidecar.DaemonMethodPackWarning, &sidecar.ProgramPackChange{Input: name})
	})
}

// Acknowledge the shown reason for this device, version and warning only.
func (self *SidecarPrograms) KeepPack(requestJson string) error {
	return traceWithError(func() error {
		_, err := self.packDecision(sidecar.DaemonMethodPackKeep, requestJson)
		return err
	})
}

// Decline ambiguous requests before sending even a preview to the daemon.
func (self *SidecarPrograms) packDecision(method, requestJson string) (string, error) {
	request := &sidecar.ProgramPackChange{}
	if !json.Valid([]byte(requestJson)) || sidecarComputeDecode(requestJson, request) != nil ||
		request.Network != "" || request.Category != "" ||
		method != sidecar.DaemonMethodPackChanges && request.Path != "" ||
		(method == sidecar.DaemonMethodPackChanges && request.Path == "") != (request.Reviewed == sidecar.ProgramSha256{}) ||
		(method == sidecar.DaemonMethodPackKeep) != (request.Reason != "") ||
		method != sidecar.DaemonMethodPackUpdate && request.LicenceReviewed ||
		method != sidecar.DaemonMethodPackChanges && method != sidecar.DaemonMethodPackUpdate && len(request.Keep) != 0 {
		return "", errSidecarProgramsRequest
	}
	return self.packChange(method, request)
}

// Both transports use the core's request. Confirm only a specific write.
func (self *SidecarPrograms) packChange(method string, request *sidecar.ProgramPackChange) (string, error) {
	if method != sidecar.DaemonMethodPackFeatured && request.Input == "" {
		return "", errSidecarProgramsRequest
	}
	if local := self.args.local; local != nil {
		settings, err := local.ProgramPacks()
		if err != nil {
			return "", err
		}
		switch method {
		case sidecar.DaemonMethodPackFeatured:
			return sidecarProgramsJson(settings.FeaturedCards(self.ctx(), request.Category))
		case sidecar.DaemonMethodPackChanges:
			return sidecarProgramsJson(settings.PackChanges(self.ctx(), request))
		case sidecar.DaemonMethodPackUpdate:
			return sidecarProgramsJson(settings.UpdatePack(self.ctx(), request.Input, request.Keep, request.Reviewed, request.LicenceReviewed, true))
		case sidecar.DaemonMethodPackRemoval:
			return sidecarProgramsJson(settings.ReviewPackRemoval(self.ctx(), request.Input))
		case sidecar.DaemonMethodPackRemove:
			return "", settings.RemovePack(self.ctx(), request.Input, request.Reviewed, true)
		case sidecar.DaemonMethodPackWarning:
			return sidecarProgramsJson(settings.PackWarning(self.ctx(), request.Input))
		case sidecar.DaemonMethodPackKeep:
			return "", settings.KeepPack(self.ctx(), request.Input, request.Reason, request.Reviewed, true)
		}
		return "", errSidecarProgramsRequest
	}
	request.Network = sidecarSupportNetwork(self.args.remote)
	ack := method == sidecar.DaemonMethodPackRemove || method == sidecar.DaemonMethodPackKeep
	result, err := self.remotePack(method, request, ack || method == sidecar.DaemonMethodPackUpdate)
	if err == nil && ack && result != "true" {
		return "", errSidecarProgramsRequest
	}
	return result, err
}

func (self *SidecarPrograms) remotePack(method string, request any, confirmed bool) (string, error) {
	remote := self.args.remote
	if remote == nil {
		return "", errSidecarProgramsNoCore
	}
	call := remote.call
	switch method {
	case sidecar.DaemonMethodPackGet, sidecar.DaemonMethodPackUpdate, sidecar.DaemonMethodPackRemove:
		// each waits for the person's decision, which may be on another device, and then for the enclave
		call = self.callApart
	}
	var result json.RawMessage
	if err := call(self.ctx(), method, request, confirmed, &result); err != nil {
		return "", err
	}
	return string(result), nil
}

// One call to the daemon with a session of its own and no bound, for an act that waits for a person or for work with
// times of its own: the shared session answers nothing else meanwhile, and ends at its bound.
func (self *SidecarPrograms) callApart(ctx context.Context, method string, params any, confirmed bool, result any) error {
	dialer, ok := self.args.remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ok {
		return self.args.remote.call(ctx, method, params, confirmed, result)
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return errors.Join(errSidecarRemoteOffline, err)
	}
	defer channel.close()
	return channel.call(ctx, method, params, confirmed, result)
}

// Confirm one action from the current private installation. Approval to
// publish a pull request and the branch checks remain separate gates.
func (self *SidecarPrograms) ControlPack(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecar.ProgramPackControl{}
		if !sidecarPackFields(requestJson, false) || sidecarComputeDecode(requestJson, request) != nil ||
			request.Input == "" || request.Review == (sidecar.ProgramSha256{}) {
			return "", errSidecarProgramsRequest
		}
		if request.Action == "raise" && (request.AmountNanoUsd == 0 || request.AmountNanoUsd > math.MaxInt64) ||
			request.Action != "stop" && request.Action != "retry" && request.Action != "pull" && request.Action != "raise" {
			return "", errSidecarProgramsRequest
		}
		network := sidecarSupportNetwork(self.args.remote)
		item, err := self.reviewedPack(request.Input, network)
		if err != nil {
			return "", err
		}
		if !sidecarPackPermits(item, request) {
			return "", errSidecarProgramsRequest
		}
		var result *sidecar.ProgramImportProgress
		if local := self.args.local; local != nil {
			settings, err := local.ProgramPacks()
			if err != nil {
				return "", err
			}
			result, err = settings.ControlPack(self.ctx(), request, true)
			if err != nil {
				return "", err
			}
		} else {
			request.Network = network
			call := self.args.remote.call
			if request.Waits() {
				call = self.callApart
			}
			if err := call(self.ctx(), sidecar.DaemonMethodPackControl, request, true, &result); err != nil {
				return "", err
			}
		}
		if !self.packCurrent(network) || !sidecarPackReceipt(item, result, request) {
			return "", errSidecarProgramsRequest
		}
		return sidecarProgramsJson(result, nil)
	})
}
