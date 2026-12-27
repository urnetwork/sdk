//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The sessions of core's network whose folders here have unsaved work, and the changes made here that the storage doesn't
// have.
func sidecarCoreUnsavedSessions(ctx context.Context, core *sidecar.Sidecar) (*sidecarUnsavedSessions, error) {
	return newSidecarUnsavedSessions(core.UnsavedWork(ctx))
}

func newSidecarUnsavedSessions(unsaved *sidecar.SidecarUnsavedWork, err error) (*sidecarUnsavedSessions, error) {
	if err != nil {
		return nil, err
	}
	return &sidecarUnsavedSessions{
		sessionCount: unsaved.SessionCount, unreadCount: unsaved.UnreadCount, changeCount: unsaved.ChangeCount, changesUnread: unsaved.ChangesUnread,
	}, nil
}
