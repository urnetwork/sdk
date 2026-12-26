//go:build !ios_extension && !js

package sdk

// sidecar_unsaved_changes_view_source.go -- the changes the storage didn't take, of
// the core in this app or of the one that `ur daemon` runs (`ur storage unsaved`).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodStorageUnsaved        = "storage.unsaved"
	sidecarControlMethodStorageUnsavedSave    = "storage.unsaved.save"
	sidecarControlMethodStorageUnsavedRetry   = "storage.unsaved.retry"
	sidecarControlMethodStorageUnsavedDiscard = "storage.unsaved.discard"
	// the refusal of an act on a change that is no longer listed
	sidecarControlStorageUnsavedAbsent = "UNSAVED_ABSENT"
)

type sidecarControlStorageUnsavedParams struct {
	Network string `json:"network,omitempty"`
	Id      string `json:"id,omitempty"`
	Dir     string `json:"dir,omitempty"`
}

// One change on the daemon's wire. The phones' builds cannot import the daemon's type.
type sidecarControlStorageUnsavedChange struct {
	Id           string  `json:"id"`
	Kind         string  `json:"kind"`
	Reason       string  `json:"reason"`
	Path         string  `json:"path,omitempty"`
	Remove       bool    `json:"remove,omitempty"`
	ByteCount    int64   `json:"byte_count"`
	AgentId      *string `json:"agent_id,omitempty"`
	MadeMs       int64   `json:"made_ms"`
	CanSave      bool    `json:"can_save,omitempty"`
	SaveRecorded bool    `json:"save_recorded,omitempty"`
	CanRetry     bool    `json:"can_retry,omitempty"`
	RetryBeside  bool    `json:"retry_beside,omitempty"`
}

// The reply of all four methods.
type sidecarControlStorageUnsaved struct {
	Refusal *struct {
		Code string `json:"code"`
	} `json:"refusal,omitempty"`
	Changes []*sidecarControlStorageUnsavedChange `json:"changes,omitempty"`
	Waiting int64                                 `json:"waiting,omitempty"`
	Path    string                                `json:"path,omitempty"`
	Beside  bool                                  `json:"beside,omitempty"`
	Queued  bool                                  `json:"queued,omitempty"`
}

// Opens "Changes that weren't saved" (Storage) for the member signed in to api. It
// shows nothing once they are not.
func (self *Sidecar) OpenUnsavedChangesViewController(api *Api) *SidecarUnsavedChangesViewController {
	return newSidecarUnsavedChangesViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarUnsavedChangesCoreSource{sidecarStorageCoreSource{owner: self}},
		defaultSidecarViewSettings(),
	)
}

type sidecarUnsavedChangesCoreSource struct {
	storage sidecarStorageCoreSource
}

// See sidecarUnsavedChangesSource. The storage tells how many there are, and
// evs_conflict of each as it comes.
func (self *sidecarUnsavedChangesCoreSource) follow(ctx context.Context, changed func()) {
	sub := self.storage.owner.AddEventListener(sidecarUnsavedChangesEvents(changed))
	context.AfterFunc(ctx, sub.Close)
	self.storage.follow(ctx, changed)
}

type sidecarUnsavedChangesEvents func()

// See SidecarEventListener.
func (self sidecarUnsavedChangesEvents) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventEvsConflict) {
		self()
	}
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesCoreSource) close() {}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesCoreSource) read(ctx context.Context) (*sidecarUnsavedChangesReading, error) {
	var status *SidecarStorageStatus
	if view, _ := self.storage.now(); view != nil {
		status = view.Status
	}
	core, remote := self.storage.owner.viewBackends()
	if core != nil {
		changes, err := core.UnsavedChanges()
		if err != nil {
			return nil, err
		}
		return sidecarUnsavedReadingOf(changes, status, 0), nil
	}
	reply, err := self.call(ctx, remote, sidecarControlMethodStorageUnsaved, false, "", "")
	if errors.Is(err, errSidecarRemoteNoMethod) {
		// a daemon from before there was such a list
		return nil, errSidecarViewUnavailable
	}
	if err != nil {
		return nil, err
	}
	reading := newSidecarUnsavedReading(status)
	reading.waitingCount = max(0, reply.Waiting)
	for _, change := range reply.Changes {
		if change == nil || change.Id == "" {
			continue
		}
		reading.rows = append(reading.rows, newSidecarUnsavedChangeRow(&SidecarUnsavedChangeRow{
			ChangeId: change.Id, KindId: change.Kind, Path: change.Path, Removed: change.Remove, ByteCount: change.ByteCount,
			WrittenAtMillis: change.MadeMs, ByAgent: change.AgentId != nil, ReasonId: change.Reason,
			CanSave: change.CanSave, CanRetry: change.CanRetry, RetryBeside: change.RetryBeside,
		}, change.SaveRecorded, 0))
	}
	return reading, nil
}

// One call of the daemon, on a session of its own since a copy and a try can take long.
func (self *sidecarUnsavedChangesCoreSource) call(ctx context.Context, remote sidecarBackend, method string, confirmed bool, changeId string, directory string) (*sidecarControlStorageUnsaved, error) {
	if remote == nil {
		return nil, errSidecarViewUnavailable
	}
	session := newSidecarRemoteSession(remote)
	defer session.close()
	network := sidecarBackendNetwork(remote)
	reply := &sidecarControlStorageUnsaved{}
	err := session.call(ctx, method, &sidecarControlStorageUnsavedParams{Network: network, Id: changeId, Dir: directory}, confirmed, reply)
	switch {
	case err != nil:
		return nil, sidecarRemoteError(err)
	case network != sidecarBackendNetwork(remote):
		return nil, errSidecarViewNetworkChanged
	case reply.Refusal != nil && reply.Refusal.Code == sidecarControlStorageUnsavedAbsent:
		return nil, errSidecarUnsavedAbsent
	case reply.Refusal != nil:
		return nil, &sidecarReadError{id: reply.Refusal.Code}
	}
	return reply, nil
}

// One act, which the person asked for in the app, on the core here or at the daemon.
func (self *sidecarUnsavedChangesCoreSource) act(
	ctx context.Context,
	method string,
	changeId string,
	directory string,
	inCore func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error),
) (*sidecarUnsavedChangeEnd, error) {
	core, remote := self.storage.owner.viewBackends()
	if core != nil {
		return sidecarUnsavedActInCore(core, changeId, inCore)
	}
	reply, err := self.call(ctx, remote, method, true, changeId, directory)
	if err != nil {
		return nil, err
	}
	return &sidecarUnsavedChangeEnd{path: reply.Path, beside: reply.Beside, waits: reply.Queued}, nil
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesCoreSource) save(ctx context.Context, changeId string, directory string) (*sidecarUnsavedChangeEnd, error) {
	return self.act(ctx, sidecarControlMethodStorageUnsavedSave, changeId, directory, func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error) {
		path, err := core.SaveUnsavedChangeIn(ctx, queueId, directory, sidecar.SidecarActConfirmed)
		return &sidecarUnsavedChangeEnd{path: path}, err
	})
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesCoreSource) retry(ctx context.Context, changeId string) (*sidecarUnsavedChangeEnd, error) {
	return self.act(ctx, sidecarControlMethodStorageUnsavedRetry, changeId, "", sidecarUnsavedRetryInCore(ctx))
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesCoreSource) discard(ctx context.Context, changeId string) error {
	_, err := self.act(ctx, sidecarControlMethodStorageUnsavedDiscard, changeId, "", sidecarUnsavedDiscardInCore)
	return err
}
