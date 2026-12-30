//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_conflicts_source.go -- the changes that aren't in the storage, from the member's core or from the
// daemon that has it (sidecar's storage_conflicts.go and daemon_storage_conflicts.go). A choice is the person's own: the
// daemon runs it only as confirmed.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/urnetwork/sidecar"
)

// The tunables of the source.
type sidecarStorageConflictsSourceSettings struct {
	ReadTimeout time.Duration
	// How long a choice, or writing both versions as files, may take.
	ActTimeout time.Duration
}

func defaultSidecarStorageConflictsSourceSettings() *sidecarStorageConflictsSourceSettings {
	return &sidecarStorageConflictsSourceSettings{ReadTimeout: 60 * time.Second, ActTimeout: 10 * time.Minute}
}

// The daemon's methods and what they carry (sidecar's daemon_storage_conflicts.go), which a phone's and a page's core lack.
const (
	sidecarMethodStorageConflicts     = "storage.conflicts"
	sidecarMethodStorageConflictsSave = "storage.conflicts.save"
	sidecarMethodStorageConflictsTake = "storage.conflicts.take"
)

type sidecarStorageConflictsWireParams struct {
	Network string      `json:"network,omitempty"`
	QueueId *sidecar.Id `json:"queue_id,omitempty"`
	Dir     string      `json:"dir,omitempty"`
	Take    string      `json:"take,omitempty"`
	Version *uint64     `json:"version,omitempty"`
}

type sidecarStorageConflictWire struct {
	QueueId       sidecar.Id                        `json:"queue_id"`
	Kind          string                            `json:"kind"`
	Readable      bool                              `json:"readable,omitempty"`
	Path          string                            `json:"path"`
	Reason        string                            `json:"reason"`
	Choices       []string                          `json:"choices"`
	MadeMs        int64                             `json:"made_ms"`
	ByteCount     int64                             `json:"byte_count,omitempty"`
	Removed       bool                              `json:"removed,omitempty"`
	AgentId       *sidecar.Id                       `json:"agent_id,omitempty"`
	Theirs        *sidecarStorageConflictWireTheirs `json:"theirs"`
	HolderOffline bool                              `json:"holder_offline,omitempty"`
}

type sidecarStorageConflictWireTheirs struct {
	Version     uint64 `json:"version"`
	Removed     bool   `json:"removed,omitempty"`
	TimeMs      int64  `json:"time_ms,omitempty"`
	Device      string `json:"device,omitempty"`
	Versionless bool   `json:"versionless,omitempty"`
}

type sidecarStorageConflictsWireRefusal struct {
	Code string `json:"code"`
}

type sidecarStorageConflictsWireReply struct {
	Refusal   *sidecarStorageConflictsWireRefusal `json:"refusal,omitempty"`
	Conflicts []*sidecarStorageConflictWire       `json:"conflicts,omitempty"`
	Files     []string                            `json:"files,omitempty"`
	Path      string                              `json:"path,omitempty"`
	Queued    bool                                `json:"queued,omitempty"`
}

// See sidecarStorageConflictsSource.
type sidecarStorageConflictsCoreSource struct {
	owner    *Sidecar
	settings *sidecarStorageConflictsSourceSettings
	// where a page's versions go, nil for a folder of this computer
	files *sidecarPageViewFiles
}

// The changes that the member signed in to api made here and that aren't in the storage. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenStorageConflictsViewController(api *Api) *SidecarStorageConflictsViewController {
	source := &sidecarStorageConflictsCoreSource{
		owner: self, settings: defaultSidecarStorageConflictsSourceSettings(), files: self.storageConflictFiles(),
	}
	return newSidecarStorageConflictsViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarStorageConflictsSettings())
}

// A refusal's code as the page knows it. A later core may have others.
func sidecarStorageConflictErrorOfCode(code string) string {
	switch code {
	case sidecar.StorageRefusalConflictMoved:
		return SidecarStorageConflictErrorMoved
	case sidecar.StorageRefusalConflictSettled:
		return sidecarStorageConflictSettled
	case sidecar.StorageRefusalConflictWaits:
		return SidecarStorageConflictErrorWaits
	case sidecar.StorageRefusalHolderOffline:
		return SidecarStorageConflictErrorHolderOffline
	case sidecar.StorageRefusalNoRoom:
		return SidecarStorageConflictErrorNoRoom
	case sidecar.StorageRefusalFolder:
		return SidecarStorageConflictErrorFolder
	}
	return SidecarStorageConflictErrorFailed
}

// What a call of the core or the daemon failed with, as the page tells it.
func (self *sidecarStorageConflictsCoreSource) refused(refusal *sidecarStorageConflictsWireRefusal, err error) error {
	var core *sidecar.StorageRefusalError
	switch {
	case errors.As(err, &core):
		return &sidecarStorageConflictRefusal{id: sidecarStorageConflictErrorOfCode(core.Code)}
	case sidecarGitMissing(err):
		return errSidecarViewUpdateRequired()
	case err != nil:
		if self.owner.GetState() == sidecarRemoteStateOffline {
			return &sidecarReadError{offline: true, cause: err}
		}
		return err
	case refusal != nil:
		return &sidecarStorageConflictRefusal{id: sidecarStorageConflictErrorOfCode(refusal.Code)}
	}
	return nil
}

// Asks the daemon that has the member's core.
func (self *sidecarStorageConflictsCoreSource) call(
	ctx context.Context, remote sidecarBackend, method string, confirmed bool, params sidecarStorageConflictsWireParams,
) (*sidecarStorageConflictsWireReply, error) {
	reply, err := sidecarDaemonCall[sidecarStorageConflictsWireReply](ctx, remote, method, confirmed, func(network string) any {
		params.Network = network
		return &params
	})
	if err == nil && reply == nil {
		err = errors.New("the daemon answered nothing")
	}
	if err != nil {
		return nil, self.refused(nil, err)
	}
	return reply, self.refused(reply.Refusal, nil)
}

func (self *sidecarStorageConflictsCoreSource) conflicts(ctx context.Context) ([]*sidecarStorageConflictFound, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	found := []*sidecarStorageConflictFound{}
	switch here, remote := self.owner.viewBackends(); {
	case here != nil:
		conflicts, err := here.StorageConflicts(ctx)
		if errors.Is(err, sidecar.ErrEvsNoConfig) {
			return nil, errSidecarViewUnavailable
		}
		if err != nil {
			return nil, err
		}
		for _, conflict := range conflicts {
			found = append(found, sidecarStorageConflictFoundOf(conflict))
		}
	case remote != nil:
		reply, err := self.call(ctx, remote, sidecarMethodStorageConflicts, false, sidecarStorageConflictsWireParams{})
		if err != nil {
			return nil, err
		}
		for _, conflict := range reply.Conflicts {
			found = append(found, sidecarStorageConflictFoundOfDaemon(conflict))
		}
	default:
		return nil, errSidecarViewUnavailable
	}
	return found, nil
}

func sidecarStorageConflictFoundOf(conflict *sidecar.SidecarStorageConflict) *sidecarStorageConflictFound {
	found := &sidecarStorageConflictFound{
		queueId: conflict.QueueId, kind: conflict.Kind, path: conflict.Path, reason: conflict.Reason, takes: conflict.Choices, readable: conflict.Readable,
		madeMs: conflict.Made.UnixMilli(), byteCount: conflict.Size,
		removed: conflict.Removed, byAgent: conflict.AgentId != nil,
	}
	if theirs := conflict.Theirs; theirs != nil {
		found.theirs = &sidecarStorageConflictTheirs{
			version: theirs.Version, removed: theirs.Removed, deviceName: conflict.TheirsDevice, versionless: theirs.Versionless,
		}
		if !theirs.Time.IsZero() {
			found.theirs.atMs = theirs.Time.UnixMilli()
		}
	} else {
		_, found.holderOffline = sidecar.EvsHolderOfflineOf(conflict.TheirsErr)
	}
	return found
}

func sidecarStorageConflictFoundOfDaemon(conflict *sidecarStorageConflictWire) *sidecarStorageConflictFound {
	found := &sidecarStorageConflictFound{
		queueId: conflict.QueueId, kind: conflict.Kind, path: conflict.Path, reason: conflict.Reason, takes: conflict.Choices, readable: conflict.Readable,
		madeMs: conflict.MadeMs, byteCount: conflict.ByteCount,
		removed: conflict.Removed, byAgent: conflict.AgentId != nil, holderOffline: conflict.HolderOffline,
	}
	if theirs := conflict.Theirs; theirs != nil {
		found.theirs = &sidecarStorageConflictTheirs{
			version: theirs.Version, removed: theirs.Removed, atMs: theirs.TimeMs, deviceName: theirs.Device, versionless: theirs.Versionless,
		}
	}
	return found
}

// The daemon gives no version's content but as files (save).
func (self *sidecarStorageConflictsCoreSource) content(ctx context.Context, queueId sidecar.Id, side string, version uint64, maxByteCount int64) ([]byte, error) {
	here, _ := self.owner.viewBackends()
	if here == nil {
		return nil, errSidecarViewUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	content := &bytes.Buffer{}
	if err := here.ReadStorageConflict(ctx, queueId, side, version, maxByteCount, content); err != nil {
		if errors.Is(err, sidecar.ErrEvsReadTooLarge) {
			return nil, errSidecarStorageConflictLong
		}
		return nil, self.refused(nil, err)
	}
	return content.Bytes(), nil
}

func (self *sidecarStorageConflictsCoreSource) settle(ctx context.Context, queueId sidecar.Id, take string, version *uint64) (*sidecarStorageConflictTaken, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	switch here, remote := self.owner.viewBackends(); {
	case here != nil:
		settled, err := here.SettleStorageConflict(ctx, queueId, take, version, sidecar.SidecarActConfirmed)
		if err != nil {
			return nil, self.refused(nil, err)
		}
		return &sidecarStorageConflictTaken{path: settled.Path, waits: settled.Queued != nil}, nil
	case remote != nil:
		reply, err := self.call(ctx, remote, sidecarMethodStorageConflictsTake, true, sidecarStorageConflictsWireParams{
			QueueId: &queueId, Take: take, Version: version,
		})
		if err != nil {
			return nil, err
		}
		return &sidecarStorageConflictTaken{path: reply.Path, waits: reply.Queued}, nil
	}
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageConflictsCoreSource) save(ctx context.Context, queueId sidecar.Id, directory string) ([]*sidecarStorageConflictFile, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ActTimeout)
	defer cancel()
	switch here, remote := self.owner.viewBackends(); {
	case here != nil && self.files != nil:
		saved := []*sidecarStorageConflictFile{}
		err := here.CopyStorageConflict(ctx, queueId, func(name string, content func(out io.Writer) error) error {
			written, err := self.files.write(content)
			if err == nil {
				saved = append(saved, &sidecarStorageConflictFile{path: written, name: name})
			}
			return err
		})
		if err != nil {
			for _, file := range saved {
				self.files.files.drop(file.path)
			}
			return nil, self.refused(nil, err)
		}
		return saved, nil
	case here != nil:
		saved, err := here.SaveStorageConflict(ctx, queueId, directory)
		return sidecarStorageConflictFilesOf(saved), self.refused(nil, err)
	case remote != nil:
		reply, err := self.call(ctx, remote, sidecarMethodStorageConflictsSave, false, sidecarStorageConflictsWireParams{
			QueueId: &queueId, Dir: directory,
		})
		if err != nil {
			return nil, err
		}
		return sidecarStorageConflictFilesOf(reply.Files), nil
	}
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageConflictsCoreSource) close() {
	if self.files != nil {
		self.files.close()
	}
}

func sidecarStorageConflictFilesOf(paths []string) []*sidecarStorageConflictFile {
	files := []*sidecarStorageConflictFile{}
	for _, path := range paths {
		files = append(files, &sidecarStorageConflictFile{path: path, name: filepath.Base(path)})
	}
	return files
}
