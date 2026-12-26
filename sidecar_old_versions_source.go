//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_old_versions_source.go -- the old versions of files, from the member's core or from the daemon that has it
// (sidecar's old_version_acts.go and old_version_daemon.go). The core decides who may do what. A delete and a stop are a
// person's own: the daemon runs them only as confirmed, and ur.io's core asks the browser's passkey.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// The tunables of the source.
type sidecarOldVersionsSourceSettings struct {
	ReadTimeout time.Duration
	// How long the old versions of a place may be counted.
	CountTimeout time.Duration
	// How long a check may take, which reads the history of each file.
	CheckTimeout time.Duration
	// How long an act may take, with the person at their passkey.
	ActTimeout time.Duration
}

func defaultSidecarOldVersionsSourceSettings() *sidecarOldVersionsSourceSettings {
	return &sidecarOldVersionsSourceSettings{
		ReadTimeout: 60 * time.Second, CountTimeout: 5 * time.Minute, CheckTimeout: 10 * time.Minute, ActTimeout: 10 * time.Minute,
	}
}

// See sidecarOldVersionsSource.
type sidecarOldVersionsCoreSource struct {
	owner    *Sidecar
	settings *sidecarOldVersionsSourceSettings
}

// The old versions of the files of the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenOldVersionsViewController(api *Api) *SidecarOldVersionsViewController {
	source := &sidecarOldVersionsCoreSource{owner: self, settings: defaultSidecarOldVersionsSourceSettings()}
	return newSidecarOldVersionsViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarOldVersionsSettings())
}

// Asks the core here, or the daemon that has it. An error may come with a reply that says what was done before it.
func (self *sidecarOldVersionsCoreSource) ask(
	ctx context.Context,
	timeout time.Duration,
	core func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error),
	method string,
	confirmed bool,
	paramsOf func(network string) any,
) (*sidecar.DaemonOldVersionsReply, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	here, remote := self.owner.viewBackends()
	var reply *sidecar.DaemonOldVersionsReply
	var err error
	switch {
	case here != nil:
		reply, err = core(ctx, here.OldVersionActs())
		if refusal := sidecar.OldVersionsRefusalOf(err); refusal != "" {
			reply.Refusal, err = refusal, nil
		}
	case remote != nil:
		reply, err = sidecarOldVersionsDaemonCall(ctx, remote, method, confirmed, paramsOf)
	default:
		return nil, errSidecarViewUnavailable
	}
	switch {
	case err != nil:
		if sidecarGitMissing(err) {
			// a daemon of an earlier version
			return nil, errSidecarViewNotBuilt()
		}
		if self.owner.GetState() == sidecarRemoteStateOffline {
			err = &sidecarReadError{offline: true, cause: err}
		}
		return reply, err
	case reply == nil:
		return nil, errors.New("the daemon answered nothing")
	case reply.Refusal != "":
		return reply, &sidecarOldVersionsRefusal{id: reply.Refusal}
	}
	return reply, nil
}

// A read's error as the page tells it.
func sidecarOldVersionsReadError(err error) error {
	var refusal *sidecarOldVersionsRefusal
	if !errors.As(err, &refusal) {
		return err
	}
	switch refusal.id {
	case SidecarOldVersionsErrorNotAllowed:
		return &sidecarReadError{state: SidecarReadNotAllowed, id: refusal.id, cause: err}
	case SidecarOldVersionsErrorUnavailable:
		return errSidecarViewUnavailable
	}
	return &sidecarReadError{id: refusal.id, cause: err}
}

func (self *sidecarOldVersionsCoreSource) places(ctx context.Context) (*sidecar.OldVersionsPlaces, error) {
	reply, err := self.ask(ctx, self.settings.ReadTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		places, err := acts.Places(ctx)
		return &sidecar.DaemonOldVersionsReply{Places: places}, err
	}, sidecar.DaemonMethodOldVersionsPlaces, false, func(network string) any {
		return &sidecar.DaemonOldVersionsParams{Network: network}
	})
	switch {
	case err != nil:
		return nil, sidecarOldVersionsReadError(err)
	case reply.Places == nil:
		return nil, &sidecarReadError{}
	}
	return reply.Places, nil
}

func (self *sidecarOldVersionsCoreSource) files(ctx context.Context, placeId sidecar.Id) (*sidecar.OldVersionsFiles, error) {
	reply, err := self.ask(ctx, self.settings.CountTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		files, err := acts.Files(ctx, placeId)
		return &sidecar.DaemonOldVersionsReply{Files: files}, err
	}, sidecar.DaemonMethodOldVersionsFiles, false, func(network string) any {
		return &sidecar.DaemonOldVersionsParams{Network: network, RepoId: placeId}
	})
	switch {
	case err != nil:
		return nil, sidecarOldVersionsReadError(err)
	case reply.Files == nil:
		return nil, &sidecarReadError{}
	}
	return reply.Files, nil
}

func (self *sidecarOldVersionsCoreSource) folder(ctx context.Context, placeId sidecar.Id, folder string) ([]*sidecar.OldVersionsEntry, error) {
	reply, err := self.ask(ctx, self.settings.ReadTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		entries, err := acts.Folder(ctx, placeId, folder)
		return &sidecar.DaemonOldVersionsReply{Folder: entries}, err
	}, sidecar.DaemonMethodOldVersionsFolder, false, func(network string) any {
		return &sidecar.DaemonOldVersionsParams{Network: network, RepoId: placeId, Folder: folder}
	})
	if err != nil {
		return nil, sidecarOldVersionsReadError(err)
	}
	return reply.Folder, nil
}

func (self *sidecarOldVersionsCoreSource) check(ctx context.Context, args *sidecar.OldVersionsCheckArgs) (*sidecar.OldVersionsCheck, error) {
	reply, err := self.ask(ctx, self.settings.CheckTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		check, err := acts.Check(ctx, args)
		return &sidecar.DaemonOldVersionsReply{Check: check}, err
	}, sidecar.DaemonMethodOldVersionsCheck, false, func(network string) any {
		return &sidecar.DaemonOldVersionsCheckParams{Network: network, OldVersionsCheckArgs: *args}
	})
	switch {
	case err != nil:
		return nil, err
	case reply.Check == nil || reply.Check.CheckId == "" || reply.Check.Confirm == "":
		// never a button without what it is about
		return nil, errors.New("the check says nothing")
	}
	return reply.Check, nil
}

func (self *sidecarOldVersionsCoreSource) delete(ctx context.Context, args *sidecar.OldVersionsDeleteArgs) (*sidecar.OldVersionsDeleted, error) {
	reply, err := self.ask(ctx, self.settings.ActTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		deleted, err := acts.Delete(ctx, args)
		return &sidecar.DaemonOldVersionsReply{Deleted: deleted}, err
	}, sidecar.DaemonMethodOldVersionsDelete, args.Confirmed, func(network string) any {
		return &sidecar.DaemonOldVersionsDeleteParams{Network: network, OldVersionsDeleteArgs: *args}
	})
	if reply == nil {
		return nil, err
	}
	return reply.Deleted, err
}

func (self *sidecarOldVersionsCoreSource) deletions(ctx context.Context, placeId sidecar.Id) ([]*sidecar.OldVersionsDrop, error) {
	reply, err := self.ask(ctx, self.settings.CountTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		drops, err := acts.Drops(ctx, placeId)
		return &sidecar.DaemonOldVersionsReply{Drops: drops}, err
	}, sidecar.DaemonMethodOldVersionsDrops, false, func(network string) any {
		return &sidecar.DaemonOldVersionsParams{Network: network, RepoId: placeId}
	})
	if err != nil {
		return nil, sidecarOldVersionsReadError(err)
	}
	return reply.Drops, nil
}

func (self *sidecarOldVersionsCoreSource) stop(ctx context.Context, placeId sidecar.Id, dropId sidecar.Id) error {
	_, err := self.ask(ctx, self.settings.ActTimeout, func(ctx context.Context, acts *sidecar.OldVersionActs) (*sidecar.DaemonOldVersionsReply, error) {
		return &sidecar.DaemonOldVersionsReply{}, acts.Stop(ctx, placeId, dropId, true)
	}, sidecar.DaemonMethodOldVersionsStop, true, func(network string) any {
		return &sidecar.DaemonOldVersionsParams{Network: network, RepoId: placeId, DropId: dropId}
	})
	return err
}
