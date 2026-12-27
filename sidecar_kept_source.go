//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_kept_source.go -- what this device keeps of sessions, from its harness
// or from the daemon that has it (sidecar's harness_kept.go).

import (
	"context"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The act an outside push is, as the approvals name it.
const sidecarKeptPushAction = "git_push"

type sidecarKeptHarnessSource struct {
	owner *Sidecar
}

// The one way to both backends: act on the harness in this process, or the
// daemon's method with its params.
func (self *sidecarKeptHarnessSource) call(ctx context.Context, method string, confirmed bool, params sidecar.DaemonKeptParams, act func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) error) (*sidecar.DaemonKeptReply, error) {
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		reply := &sidecar.DaemonKeptReply{}
		harness, err := core.Harness()
		if err == nil {
			err = act(harness, reply)
		}
		if refusal := sidecar.HarnessKeptRefusalOf(err); refusal != nil {
			return &sidecar.DaemonKeptReply{Refusal: refusal}, nil
		}
		return reply, err
	case remote != nil:
		return sidecarDaemonCall[sidecar.DaemonKeptReply](ctx, remote, method, confirmed, func(network string) any {
			params.Network = network
			return &params
		})
	}
	return nil, errSidecarViewUnavailable
}

// See sidecarKeptSource.
func (self *sidecarKeptHarnessSource) folders(ctx context.Context) (*sidecarKeptReading, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodKeptList, false, sidecar.DaemonKeptParams{}, func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) (err error) {
		reply.Kept, err = harness.KeptFolders(ctx)
		return err
	})
	switch {
	case sidecarGitMissing(err):
		return nil, errSidecarViewUpdateRequired()
	case err != nil:
		return nil, err
	case reply.Refusal != nil:
		return nil, sidecarGitReadError(reply.Refusal)
	case reply.Kept == nil:
		return nil, &sidecarReadError{}
	}
	return sidecarKeptReadingOf(reply.Kept), nil
}

// How many folders the page has, without a look into them. An ur that can't count them yet is one that can't tell: a
// daemon's own app is of its version, so that is a moment during an update.
func (self *sidecarKeptHarnessSource) count(ctx context.Context) (int, error) {
	reply, err := self.call(ctx, sidecar.DaemonMethodKeptCount, false, sidecar.DaemonKeptParams{}, func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) (err error) {
		reply.Count, err = harness.KeptFolderCount(ctx)
		return err
	})
	switch {
	case err != nil:
		return 0, err
	case reply.Refusal != nil:
		return 0, sidecarGitReadError(reply.Refusal)
	}
	return reply.Count, nil
}

// An act, as its end.
func (self *sidecarKeptHarnessSource) end(ctx context.Context, method string, confirmed bool, params sidecar.DaemonKeptParams, act func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) error) (*sidecarKeptEnd, error) {
	reply, err := self.call(ctx, method, confirmed, params, act)
	switch {
	case errors.Is(err, errSidecarViewUnavailable), sidecarGitMissing(err):
		return &sidecarKeptEnd{refusalId: SidecarGitRefusedUnavailable}, nil
	case err != nil:
		return nil, err
	case reply.Refusal != nil:
		return &sidecarKeptEnd{refusalId: sidecarKeptRefusalOf(reply.Refusal)}, nil
	}
	end := &sidecarKeptEnd{}
	if push := reply.Push; push != nil {
		end.folderGone = push.Removed
		if push.Page != nil {
			end.push = sidecarKeptPushOf(params.Id, params.Directory, push)
			if detail := end.push.Detail; !detail.Worded || detail.Reasons.Len() != 0 {
				// a later ur's, of which this version can't say all it does: nobody says yes to it here
				return &sidecarKeptEnd{refusalId: SidecarGitRefusedCantRead}, nil
			}
		}
	}
	return end, nil
}

// See sidecarKeptSource.
func (self *sidecarKeptHarnessSource) deleteFolder(ctx context.Context, key string) (*sidecarKeptEnd, error) {
	end, err := self.end(ctx, sidecar.DaemonMethodKeptDelete, true, sidecar.DaemonKeptParams{Id: key}, func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) error {
		return harness.DeleteKeptFolder(ctx, key, sidecar.SidecarActConfirmed)
	})
	if end != nil && end.refusalId == "" {
		end.folderGone = true
	}
	return end, err
}

// See sidecarKeptSource.
func (self *sidecarKeptHarnessSource) reviewPush(ctx context.Context, key string, directory string) (*sidecarKeptEnd, error) {
	params := sidecar.DaemonKeptParams{Id: key, Directory: directory}
	return self.end(ctx, sidecar.DaemonMethodKeptPush, false, params, func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) (err error) {
		reply.Push, err = harness.PrepareKeptPush(ctx, key, directory, sidecar.SidecarActConfirmed)
		return err
	})
}

// See sidecarKeptSource.
func (self *sidecarKeptHarnessSource) sendPush(ctx context.Context, key string, directory string, digest string) (*sidecarKeptEnd, error) {
	params := sidecar.DaemonKeptParams{Id: key, Directory: directory, Digest: digest}
	return self.end(ctx, sidecar.DaemonMethodKeptSend, true, params, func(harness *sidecar.Harness, reply *sidecar.DaemonKeptReply) (err error) {
		reply.Push, err = harness.SendKeptPush(ctx, key, directory, digest, sidecar.SidecarActConfirmed)
		return err
	})
}

// The refusals of a kept folder's own, beside the git hosts'.
var sidecarKeptRefusalIds = []string{
	SidecarKeptRefusedBusy, SidecarKeptRefusedNotListed, SidecarKeptRefusedNothing, SidecarKeptRefusedChanged,
	SidecarKeptRefusedHost, SidecarKeptRefusedUncertain,
}

func sidecarKeptRefusalOf(refusal *sidecar.GitHostRefusal) string {
	if slices.Contains(sidecarKeptRefusalIds, refusal.Code) {
		return refusal.Code
	}
	return sidecarGitRefusalOf(refusal)
}

// An id as a page has it, "" for none.
func sidecarKeptIdText(id sidecar.Id) string {
	if id == (sidecar.Id{}) {
		return ""
	}
	return id.String()
}

func sidecarKeptReadingOf(kept *sidecar.HarnessKept) *sidecarKeptReading {
	reading := &sidecarKeptReading{diskLow: kept.DiskLow}
	for _, folder := range kept.Folders {
		if folder == nil {
			continue
		}
		row := &SidecarKeptFolder{
			Key:          folder.Id,
			Path:         sidecarShownName(folder.Path),
			Name:         sidecarShownName(folder.Name),
			RunId:        sidecarKeptIdText(folder.RunId),
			AgentId:      sidecarKeptIdText(folder.AgentId),
			KeptAtMillis: folder.KeptMs,
			Former:       folder.Former,
			Unread:       folder.Unread,
			Busy:         folder.Busy,
			Repositories: NewSidecarKeptRepositoryList(),
		}
		for _, repository := range folder.Repositories {
			if repository == nil {
				continue
			}
			wayId := repository.Way
			if wayId != SidecarKeptSaves && wayId != SidecarKeptPushes {
				wayId = SidecarKeptStays
			}
			row.Repositories.Add(&SidecarKeptRepository{
				Directory:   repository.Directory,
				Name:        sidecarShownName(repository.Remote),
				HostName:    sidecarShownName(repository.Host),
				CommitCount: int64(repository.CommitCount),
				FileCount:   int64(repository.FileCount),
				WayId:       wayId,
			})
		}
		reading.folders = append(reading.folders, row)
	}
	return reading
}

// The page of a push as the approvals draw it. It is no request, so nothing of it
// can be approved there: SendPush is the yes.
func sidecarKeptPushOf(key string, directory string, push *sidecar.HarnessKeptPush) *SidecarKeptPush {
	item := &SidecarApprovalItem{
		Kind:      SidecarApprovalKindRequest,
		Action:    sidecarKeptPushAction,
		Page:      sidecarApprovalPageOf(push.Page, nil),
		Decisions: NewStringList(),
	}
	detail := sidecarApprovalCardOf(item, nil).detail
	return &SidecarKeptPush{FolderKey: key, Directory: directory, Digest: push.Digest, Detail: &detail}
}
