//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The sessions of core's network whose folders here have unsaved work.
func sidecarCoreUnsavedSessions(ctx context.Context, core *sidecar.Sidecar) (*sidecarUnsavedSessions, error) {
	return newSidecarUnsavedSessions(core.UnsavedWork(ctx))
}

func newSidecarUnsavedSessions(unsaved *sidecar.SidecarUnsavedWork, err error) (*sidecarUnsavedSessions, error) {
	if err != nil {
		return nil, err
	}
	return &sidecarUnsavedSessions{sessionCount: unsaved.SessionCount, unreadCount: unsaved.UnreadCount}, nil
}
