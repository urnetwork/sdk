//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// A confirmed edit to one member's program. Network, version and selection
// must survive the remote call and a second read of the stored program.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// program.single_attempt binds the displayed version to this pairing.
type sidecarControlProgramAttemptParams struct {
	Network       string `json:"network"`
	Program       string `json:"program"`
	Version       string `json:"version"`
	SingleAttempt bool   `json:"single_attempt"`
}

// Distinguish a host that returned a false setting or empty task from a host
// whose reply lacks the corresponding field.
type sidecarControlProgramAttemptPick struct {
	Version       sidecar.Id `json:"version"`
	Id            string     `json:"id"`
	Task          *string    `json:"task"`
	SingleAttempt *bool      `json:"single_attempt"`
}

// Current name, entry and choice as returned by the bound host.
type sidecarControlProgramAttemptPage struct {
	Program *sidecar.ProgramListRow           `json:"program"`
	Entry   string                            `json:"entry"`
	Pick    *sidecarControlProgramAttemptPick `json:"pick"`
}

// A new version may change the attempt preference only.
func (self *sidecarControlProgramAttemptPick) matches(before *sidecarControlProgramAttemptPick, single bool) bool {
	return self != nil && self.Version != (sidecar.Id{}) && self.Version != before.Version &&
		self.Id == before.Id && self.Task != nil && *self.Task == *before.Task &&
		self.SingleAttempt != nil && *self.SingleAttempt == single
}

// SetSingleAttempt turns parallel attempts off when singleAttempt is true.
// With false, the program still needs an eligible model, workspace, test and budget.
// The person must approve the version currently shown on this program's page.
func (self *SidecarPrograms) SetSingleAttempt(programId string, version string, singleAttempt bool, confirmed bool) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrProgramConfirmationRequired
		}
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		entry, err := sidecarProgramsId(version)
		if err != nil {
			return err
		}
		list, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote == nil {
			_, err := list.SetSingleAttempt(self.ctx(), id, entry, singleAttempt, true)
			return err
		}
		return sidecarProgramRemoteAttempt(self.ctx(), remote, id, entry, singleAttempt)
	})
}

// Refuse switched identities and stale hosts. A lost response does not retry the mutation.
func sidecarProgramRemoteAttempt(ctx context.Context, remote sidecarBackend, id, entry sidecar.Id, single bool) error {
	scope := sidecarAutoApprovalsRemoteScopeOf(remote)
	if scope.network == "" || scope.sidecarId == "" || scope.closed {
		return sidecar.ErrProgramVaultUnavailable
	}
	show := func() (*sidecarControlProgramAttemptPage, error) {
		params := &sidecarControlProgramParams{Network: scope.network, Program: id.String()}
		page := &sidecarControlProgramAttemptPage{}
		if err := remote.call(ctx, sidecarControlMethodProgramShow, params, false, page); err != nil {
			return nil, err
		}
		if ctx.Err() != nil || sidecarAutoApprovalsRemoteScopeOf(remote) != scope {
			return nil, sidecar.ErrProgramVaultUnavailable
		}
		if page.Program == nil || page.Program.Id != id || page.Program.Name == "" || page.Entry == "" ||
			page.Pick == nil || page.Pick.Id == "" || page.Pick.Task == nil || page.Pick.SingleAttempt == nil {
			return nil, sidecar.ErrProgramInvalid
		}
		if _, ok := sidecar.ParsePickerCombination(page.Pick.Id); !ok {
			return nil, sidecar.ErrProgramInvalid
		}
		return page, nil
	}
	before, err := show()
	if err != nil {
		return err
	}
	if before.Pick.Version != entry || *before.Pick.SingleAttempt == single {
		return sidecar.ErrProgramVersionConflict
	}
	params := &sidecarControlProgramAttemptParams{Network: scope.network, Program: id.String(), Version: entry.String(), SingleAttempt: single}
	result := &sidecarControlProgramAttemptPick{}
	if err := remote.call(ctx, sidecarControlMethodProgramSingleAttempt, params, true, result); err != nil {
		return err
	}
	if ctx.Err() != nil || sidecarAutoApprovalsRemoteScopeOf(remote) != scope {
		return sidecar.ErrProgramVaultUnavailable
	}
	if !result.matches(before.Pick, single) {
		return sidecar.ErrProgramVersionConflict
	}
	after, err := show()
	if err != nil {
		return err
	}
	if after.Program.Name != before.Program.Name || after.Entry != before.Entry || after.Program.Trusted != before.Program.Trusted ||
		after.Program.Favorite != before.Program.Favorite ||
		after.Pick.Version != result.Version || !after.Pick.matches(before.Pick, single) {
		return sidecar.ErrProgramVersionConflict
	}
	return nil
}
