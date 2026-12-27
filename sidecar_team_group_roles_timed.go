//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_group_roles_timed.go -- a time limit on each step of a change of the
// roles that follow groups: a step may wait for the person's unlock, and how many steps
// there are is the change's.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarTeamTimedActor struct {
	sidecar.DirectoryRolesActor
	timeout time.Duration
}

func (self *sidecarTeamTimedActor) SaveDirectoryPolicy(ctx context.Context, editing *sidecar.AclPolicyEditing, digest string) error {
	ctx, cancel := context.WithTimeout(ctx, self.timeout)
	defer cancel()
	return self.DirectoryRolesActor.SaveDirectoryPolicy(ctx, editing, digest)
}

func (self *sidecarTeamTimedActor) SignDirectoryFollow(ctx context.Context, step *sidecar.DirectoryRolesStep, digest string) (*sidecar.DirectoryRolesStepSigned, error) {
	ctx, cancel := context.WithTimeout(ctx, self.timeout)
	defer cancel()
	return self.DirectoryRolesActor.SignDirectoryFollow(ctx, step, digest)
}

func (self *sidecarTeamTimedActor) SignDirectoryRights(ctx context.Context, step *sidecar.DirectoryRolesStep, digest string) (*sidecar.DirectoryRolesStepSigned, error) {
	ctx, cancel := context.WithTimeout(ctx, self.timeout)
	defer cancel()
	return self.DirectoryRolesActor.SignDirectoryRights(ctx, step, digest)
}

func (self *sidecarTeamTimedActor) SignDirectoryRole(ctx context.Context, step *sidecar.DirectoryRolesStep, digest string, losesKeys bool) (*sidecar.DirectoryRolesStepSigned, error) {
	ctx, cancel := context.WithTimeout(ctx, self.timeout)
	defer cancel()
	return self.DirectoryRolesActor.SignDirectoryRole(ctx, step, digest, losesKeys)
}
