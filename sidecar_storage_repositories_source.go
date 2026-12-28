//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_storage_repositories_source.go -- the git repositories of one
// Sidecar's member, from its core or its daemon.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

type sidecarStorageRepositoriesSource struct {
	owner *Sidecar
}

// See sidecarStorageRepositorySource.
func (self *sidecarStorageRepositoriesSource) repositories(ctx context.Context) (*sidecarStorageRepositoriesReading, error) {
	reply := &sidecar.DaemonGitRepositoriesReply{}
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		var setup *sidecar.GitHostSetup
		if setup, err = core.GitHostSetup(); err == nil {
			reply.View, err = setup.Repositories(ctx)
		}
		reply.Refusal = sidecar.GitRepositoryRefusalOf(err)
	case remote != nil:
		reply, err = sidecarDaemonCall[sidecar.DaemonGitRepositoriesReply](ctx, remote, sidecar.DaemonMethodGitRepositoriesList, false, func(network string) any {
			return &sidecar.DaemonGitRepositoriesParams{Network: network}
		})
	default:
		err = errSidecarViewUnavailable
	}
	if err = sidecarStorageRepositoriesReadError(reply, err); err != nil {
		return nil, err
	}
	reading := &sidecarStorageRepositoriesReading{canMake: reply.View.CanMake, hasTeam: reply.View.HasTeam}
	for _, view := range reply.View.Repositories {
		if view != nil {
			reading.rows = append(reading.rows, sidecarStorageRepositoryOf(view))
		}
	}
	return reading, nil
}

// Whether err says that the daemon is older than a method of git's.
func sidecarGitMissing(err error) bool {
	var refused *sidecarControlError
	return errors.As(err, &refused) && refused.Code == sidecarControlCodeMethodNotFound
}

// Why the list was not read, nil when it was.
func sidecarStorageRepositoriesReadError(reply *sidecar.DaemonGitRepositoriesReply, err error) error {
	switch {
	case reply != nil && reply.Refusal != nil:
		switch code := reply.Refusal.Code; code {
		case SidecarRepositoryRefusedNotEnrolled, SidecarRepositoryRefusedUnavailable:
			return &sidecarReadError{state: SidecarReadUnavailable, id: code}
		case SidecarRepositoryRefusedUnreachable:
			return &sidecarReadError{offline: true, id: code}
		default:
			return &sidecarReadError{id: code}
		}
	case sidecarGitMissing(err):
		return errSidecarViewUnavailable
	case err != nil:
		return err
	case reply == nil || reply.View == nil:
		return &sidecarReadError{}
	}
	return nil
}

func sidecarStorageRepositoryOf(view *sidecar.GitRepositoryView) *SidecarStorageRepository {
	repository := &SidecarStorageRepository{
		Key:          view.RepoId.String(),
		Name:         sidecarShownName(view.Name),
		Address:      sidecarShownName(view.Address),
		FolderName:   sidecarShownName(view.Folder),
		Own:          view.Own,
		ForTeam:      view.Team,
		AccessId:     SidecarStorageRepositoryClosed,
		MadeAtMillis: view.MadeMs,
		Unfinished:   view.Unfinished,
		DeviceName:   sidecarShownName(view.Device),
	}
	switch view.Access {
	case SidecarStorageRepositoryWrites, SidecarStorageRepositoryReads:
		repository.AccessId = view.Access
		repository.CanOpenFolders = !view.Unfinished
	}
	return repository
}

// See sidecarStorageRepositorySource.
func (self *sidecarStorageRepositoriesSource) makeRepository(ctx context.Context, name string, forTeam bool) (*SidecarStorageRepositoryAnswer, error) {
	reply := &sidecar.DaemonGitRepositoriesReply{}
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		var setup *sidecar.GitHostSetup
		if setup, err = core.GitHostSetup(); err == nil {
			reply.Repository, err = setup.MakeRepository(ctx, &sidecar.GitRepositoryMakeArgs{Confirmed: true, Name: name, Team: forTeam})
		}
		if reply.Refusal = sidecar.GitRepositoryRefusalOf(err); reply.Refusal != nil {
			err = nil
		}
	case remote != nil:
		reply, err = sidecarDaemonCall[sidecar.DaemonGitRepositoriesReply](ctx, remote, sidecar.DaemonMethodGitRepositoriesCreate, true, func(network string) any {
			return &sidecar.DaemonGitRepositoriesCreateParams{Network: network, Name: name, Team: forTeam}
		})
	default:
		err = errSidecarViewUnavailable
	}
	switch {
	case errors.Is(err, errSidecarViewUnavailable), sidecarGitMissing(err):
		return &SidecarStorageRepositoryAnswer{Name: name, RefusalId: SidecarRepositoryRefusedUnavailable}, nil
	case err != nil:
		return nil, err
	}
	return sidecarStorageRepositoryAnswerOf(name, reply), nil
}

// A core's reply as the page has it, nil for one that says nothing.
func sidecarStorageRepositoryAnswerOf(name string, reply *sidecar.DaemonGitRepositoriesReply) *SidecarStorageRepositoryAnswer {
	answer := &SidecarStorageRepositoryAnswer{Name: name}
	if reply.Repository != nil {
		answer.Repository, answer.Resumed = sidecarStorageRepositoryOf(reply.Repository), reply.Repository.Resumed
	}
	if reply.Refusal != nil {
		answer.RefusalId = sidecarStorageRepositoryRefusalOf(reply.Refusal.Code)
		return answer
	}
	if answer.Repository == nil {
		return nil
	}
	return answer
}

// A core's code as the page knows it. A newer daemon may have others.
func sidecarStorageRepositoryRefusalOf(code string) string {
	switch code {
	case SidecarRepositoryRefusedTaken, SidecarRepositoryRefusedElsewhere, SidecarRepositoryRefusedUnfinished, SidecarRepositoryRefusedName,
		SidecarRepositoryRefusedNoTeam, SidecarRepositoryRefusedNotConfirmed, SidecarRepositoryRefusedDirectory, SidecarRepositoryRefusedFull, SidecarRepositoryRefusedHolderOffline,
		SidecarRepositoryRefusedUnreachable, SidecarRepositoryRefusedMaxCount, SidecarRepositoryRefusedDevice, SidecarRepositoryRefusedCantRead,
		SidecarRepositoryRefusedNotEnrolled, SidecarRepositoryRefusedUnavailable:
		return code
	}
	return SidecarRepositoryRefusedFailed
}
