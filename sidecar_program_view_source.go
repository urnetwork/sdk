//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_view_source.go -- one program on this device's core or its
// daemon.

import (
	"context"
	"time"
)

type sidecarProgramCoreSource struct {
	sidecarViewMember
	owner     *Sidecar
	programs  *SidecarPrograms
	programId string
}

func newSidecarProgramSource(owner *Sidecar, api *Api, programId string) sidecarProgramSource {
	return &sidecarProgramCoreSource{
		sidecarViewMember: newSidecarViewMember(owner, api),
		owner:             owner,
		programs:          owner.Programs(),
		programId:         programId,
	}
}

// See sidecarModelTiersNeed.
func (self *sidecarProgramCoreSource) waitModelTiers(ctx context.Context) (bool, error) {
	return (&sidecarModelTiersOwner{owner: self.owner}).waitModelTiers(ctx)
}

func (self *sidecarProgramCoreSource) page(ctx context.Context) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.showWithCtx(ctx, self.programId))
}

func (self *sidecarProgramCoreSource) deviceId() string {
	if id := self.owner.GetSidecarId(); id != nil {
		return id.IdStr
	}
	return ""
}

func (self *sidecarProgramCoreSource) follow(changed func(), heard func(encoded []byte)) (Sub, error) {
	follower := &sidecarProgramsFollower{listed: func(encoded []byte) { changed() }, heard: heard}
	statuses, err := self.programs.Subscribe(self.programId, follower)
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	changes := self.programs.AddListener(follower)
	return newSub(func() {
		changes.Close()
		statuses.Close()
	}), nil
}

func (self *sidecarProgramCoreSource) checks(ctx context.Context) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.templateReviewWithCtx(ctx, self.programId, false, ""))
}

func (self *sidecarProgramCoreSource) notifies(ctx context.Context) (bool, error) {
	notifies, err := self.programs.notifyWithCtx(ctx, self.programId, nil)
	return notifies, sidecarProgramsActed(err)
}

func (self *sidecarProgramCoreSource) setNotifies(ctx context.Context, notifies bool) (bool, error) {
	set, err := self.programs.notifyWithCtx(ctx, self.programId, &notifies)
	return set, sidecarProgramsActed(err)
}

func (self *sidecarProgramCoreSource) favorite(ctx context.Context, favorite bool) error {
	return sidecarProgramsActed(self.programs.Favorite(self.programId, favorite))
}

func (self *sidecarProgramCoreSource) stop(ctx context.Context) error {
	return sidecarProgramsActed(self.programs.Stop(self.programId))
}

func (self *sidecarProgramCoreSource) keep(ctx context.Context, version string, planModels map[string]string) error {
	return sidecarProgramsActed(self.programs.keepText(self.programId, version, planModels))
}

func (self *sidecarProgramCoreSource) deviceNames(ctx context.Context) map[string]string {
	return sidecarProgramDeviceNames(self.owner)
}

// The member's devices' names by their ids, those that can be read: a device without one is still told by its id.
func sidecarProgramDeviceNames(owner *Sidecar) map[string]string {
	names := map[string]string{}
	if devices := sidecarProgramDevices(owner); devices != nil {
		for _, device := range devices.getAll() {
			if device.SidecarId != nil {
				names[device.SidecarId.IdStr] = sidecarShownText(device.Name)
			}
		}
	}
	return names
}

func (self *sidecarProgramCoreSource) unschedule(ctx context.Context) error {
	return sidecarProgramsActed(self.programs.Unschedule(self.programId))
}

func (self *sidecarProgramCoreSource) revoke(ctx context.Context, shareId string) error {
	return sidecarProgramsActed(self.programs.Unshare(shareId))
}

func (self *sidecarProgramCoreSource) narrow(ctx context.Context, shareId string) error {
	return sidecarProgramsActed(self.programs.NarrowShare(shareId))
}

func (self *sidecarProgramCoreSource) setSingleAttempt(ctx context.Context, version string, singleAttempt bool) error {
	return sidecarProgramsActed(self.programs.SetSingleAttempt(self.programId, version, singleAttempt, true))
}

func (self *sidecarProgramCoreSource) run(ctx context.Context, inputs map[string]string, due time.Time, place string) ([]byte, error) {
	request, err := sidecarProgramRunRequest(inputs, place)
	if err != nil {
		return nil, err
	}
	started, err := self.programs.runWithDeadline(self.programId, request, due)
	if err != nil {
		return nil, sidecarProgramRunError(err, self.programs.localRun == nil)
	}
	return []byte(started), nil
}

func (self *sidecarProgramCoreSource) reviewTrust(ctx context.Context) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.ReviewTrust(self.programId))
}

func (self *sidecarProgramCoreSource) trust(ctx context.Context, version string) error {
	return sidecarProgramsActed(self.programs.TrustVersion(self.programId, version))
}

func (self *sidecarProgramCoreSource) refine(ctx context.Context, on bool, model string, review string) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.Refine(self.programId, on, model, review))
}
