//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_unsent_changes_source.go -- the changes that weren't sent (sidecar_unsent_changes_view_controller.go), from the core in
// this process, or over ur daemon's storage.conflicts methods, named here since a page and a phone link none of the daemon's code
// and held to the root's by sidecar_unsent_changes_source_test.go. The daemon gives no app what a file says; the choice goes to
// it confirmed.

import (
	"context"
	"errors"
	"io"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodStorageConflicts     = "storage.conflicts"
	sidecarControlMethodStorageConflictsSave = "storage.conflicts.save"
	sidecarControlMethodStorageConflictsTake = "storage.conflicts.take"
)

// The three methods' params.
type sidecarControlStorageConflictParams struct {
	Network string      `json:"network,omitempty"`
	QueueId *sidecar.Id `json:"queue_id,omitempty"`
	Dir     string      `json:"dir,omitempty"`
	Take    string      `json:"take,omitempty"`
	Version *uint64     `json:"version,omitempty"`
}

// A change as storage.conflicts carries it.
type sidecarControlStorageConflict struct {
	QueueId       sidecar.Id                           `json:"queue_id"`
	RepoId        sidecar.Id                           `json:"repo_id"`
	Path          string                               `json:"path"`
	Reason        string                               `json:"reason"`
	Code          string                               `json:"code,omitempty"`
	Choices       []string                             `json:"choices"`
	MadeMs        int64                                `json:"made_ms"`
	ByteCount     int64                                `json:"byte_count,omitempty"`
	Removed       bool                                 `json:"removed,omitempty"`
	AgentId       *sidecar.Id                          `json:"agent_id,omitempty"`
	Theirs        *sidecarControlStorageConflictTheirs `json:"theirs"`
	HolderOffline bool                                 `json:"holder_offline,omitempty"`
}

type sidecarControlStorageConflictTheirs struct {
	Version     uint64 `json:"version"`
	Removed     bool   `json:"removed,omitempty"`
	TimeMs      int64  `json:"time_ms,omitempty"`
	Device      string `json:"device,omitempty"`
	Versionless bool   `json:"versionless,omitempty"`
}

// The three methods' reply.
type sidecarControlStorageConflictsReply struct {
	Refusal *struct {
		Code string `json:"code"`
	} `json:"refusal,omitempty"`
	Conflicts []*sidecarControlStorageConflict `json:"conflicts,omitempty"`
	Files     []string                         `json:"files,omitempty"`
	Path      string                           `json:"path,omitempty"`
	Queued    bool                             `json:"queued,omitempty"`
}

type sidecarUnsentChangesCore struct {
	owner *Sidecar
}

// See sidecarUnsentChangesSource.
func (self *sidecarUnsentChangesCore) list(ctx context.Context) ([]*sidecarUnsentEntry, error) {
	entries := []*sidecarUnsentEntry{}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		conflicts, err := core.StorageConflicts(ctx)
		if errors.Is(err, sidecar.ErrEvsNoConfig) {
			return nil, &sidecarReadError{state: SidecarReadUnavailable, cause: err}
		} else if err != nil {
			return nil, err
		}
		for _, conflict := range conflicts {
			entries = append(entries, sidecarUnsentEntryOf(conflict))
		}
	case remote != nil:
		reply, err := self.call(ctx, remote, sidecarControlMethodStorageConflicts, false, sidecarControlStorageConflictParams{})
		if err != nil {
			return nil, sidecarUnsentReadErrorOf(err)
		}
		for _, conflict := range reply.Conflicts {
			if conflict != nil {
				entries = append(entries, conflict.entry())
			}
		}
	default:
		return nil, errSidecarViewUnavailable
	}
	return entries, nil
}

func sidecarUnsentReadErrorOf(err error) error {
	var refusal *sidecarUnsentRefusal
	var refused *sidecarControlError
	switch {
	case errors.As(err, &refusal):
		return &sidecarReadError{id: refusal.code}
	case errors.Is(err, errSidecarRemoteNoMethod), errors.As(err, &refused) && refused.Code == sidecarControlCodeMethodNotFound:
		// a daemon that is older than the methods
		return errSidecarViewUnavailable
	}
	return err
}

func sidecarUnsentEntryOf(conflict *sidecar.SidecarStorageConflict) *sidecarUnsentEntry {
	entry := &sidecarUnsentEntry{
		key: conflict.QueueId.String(), repositoryId: conflict.RepoId.String(), path: conflict.Path, reason: conflict.Reason, code: conflict.Code,
		choices: conflict.Choices, madeMillis: conflict.Made.UnixMilli(), byteCount: conflict.Size, removed: conflict.Removed,
	}
	if conflict.AgentId != nil {
		entry.agentId = conflict.AgentId.String()
	}
	if theirs := conflict.Theirs; theirs != nil {
		entry.theirs = &sidecarUnsentTheirs{
			version: theirs.Version, removed: theirs.Removed, timeMillis: sidecarMillisOf(theirs.Time), deviceName: conflict.TheirsDevice,
			versionless: theirs.Versionless,
		}
	} else {
		_, entry.holderOffline = sidecar.EvsHolderOfflineOf(conflict.TheirsErr)
	}
	return entry
}

func (self *sidecarControlStorageConflict) entry() *sidecarUnsentEntry {
	entry := &sidecarUnsentEntry{
		key: self.QueueId.String(), repositoryId: self.RepoId.String(), path: self.Path, reason: self.Reason, code: self.Code,
		choices: self.Choices, madeMillis: self.MadeMs, byteCount: self.ByteCount, removed: self.Removed, holderOffline: self.HolderOffline,
	}
	if self.AgentId != nil {
		entry.agentId = self.AgentId.String()
	}
	if theirs := self.Theirs; theirs != nil {
		entry.theirs = &sidecarUnsentTheirs{
			version: theirs.Version, removed: theirs.Removed, timeMillis: theirs.TimeMs, deviceName: theirs.Device, versionless: theirs.Versionless,
		}
	}
	return entry
}

// One call to the daemon, a refusal in its answer as its error.
func (self *sidecarUnsentChangesCore) call(ctx context.Context, remote sidecarBackend, method string, confirmed bool, params sidecarControlStorageConflictParams) (*sidecarControlStorageConflictsReply, error) {
	reply, err := sidecarDaemonCall[sidecarControlStorageConflictsReply](ctx, remote, method, confirmed, func(network string) any {
		params.Network = network
		return &params
	})
	if err == nil && reply.Refusal != nil {
		err = &sidecarUnsentRefusal{code: reply.Refusal.Code}
	}
	return reply, err
}

// A refusal of the core's by its code; any other error as it is.
func sidecarUnsentCoreErr(err error) error {
	var refusal *sidecar.StorageRefusalError
	if errors.As(err, &refusal) {
		return &sidecarUnsentRefusal{code: refusal.Code}
	}
	return err
}

// See sidecarUnsentChangesSource.
func (self *sidecarUnsentChangesCore) repositoryNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	reading, err := (&sidecarStorageRepositoriesSource{owner: self.owner}).repositories(ctx)
	if err != nil {
		return names
	}
	for _, repository := range reading.rows {
		names[repository.Key] = repository.Name
	}
	return names
}

// See sidecarUnsentChangesSource.
func (self *sidecarUnsentChangesCore) canRead() bool {
	core, _ := self.owner.viewBackends()
	return core != nil
}

// See sidecarUnsentChangesSource.
func (self *sidecarUnsentChangesCore) read(ctx context.Context, key string, sideId string, version uint64, maxByteCount int64, out io.Writer) error {
	queueId, err := sidecar.ParseId(key)
	if err != nil {
		return err
	}
	core, _ := self.owner.viewBackends()
	if core == nil {
		return errSidecarViewUnavailable
	}
	if err = core.ReadStorageConflict(ctx, queueId, sideId, version, maxByteCount, out); errors.Is(err, sidecar.ErrEvsReadTooLarge) {
		return errSidecarUnsentTooLarge
	}
	return sidecarUnsentCoreErr(err)
}

// See sidecarUnsentChangesSource.
func (self *sidecarUnsentChangesCore) saveTo(ctx context.Context, key string, directory string) ([]string, error) {
	queueId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		files, err := core.SaveStorageConflict(ctx, queueId, directory)
		return files, sidecarUnsentCoreErr(err)
	case remote != nil:
		reply, err := self.call(ctx, remote, sidecarControlMethodStorageConflictsSave, false, sidecarControlStorageConflictParams{QueueId: &queueId, Dir: directory})
		if err != nil {
			return nil, err
		}
		return reply.Files, nil
	}
	return nil, errSidecarViewUnavailable
}

// See sidecarUnsentChangesSource.
func (self *sidecarUnsentChangesCore) take(ctx context.Context, key string, takeId string, version *uint64) (*sidecarUnsentTaken, error) {
	queueId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		settled, err := core.SettleStorageConflict(ctx, queueId, takeId, version, sidecar.SidecarActConfirmed)
		if err != nil {
			return nil, sidecarUnsentCoreErr(err)
		}
		return &sidecarUnsentTaken{path: settled.Path, queued: settled.Queued != nil}, nil
	case remote != nil:
		reply, err := self.call(ctx, remote, sidecarControlMethodStorageConflictsTake, true, sidecarControlStorageConflictParams{QueueId: &queueId, Take: takeId, Version: version})
		var refusal *sidecarUnsentRefusal
		switch {
		case err == nil:
			return &sidecarUnsentTaken{path: reply.Path, queued: reply.Queued}, nil
		case errors.As(err, &refusal), errors.Is(err, errSidecarRemoteNotSent), !sidecarRemoteUnanswered(err):
			return nil, err
		}
		return nil, errors.Join(errSidecarUnsentUnsure, err)
	}
	return nil, errSidecarViewUnavailable
}
