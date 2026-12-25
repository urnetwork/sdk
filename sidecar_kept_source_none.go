//go:build !ios_extension && sidecar_http && !js

package sdk

// sidecar_kept_source_none.go -- a build whose core runs no agents.

import (
	"context"
)

type sidecarKeptHarnessSource struct {
	owner *Sidecar
}

func (self *sidecarKeptHarnessSource) folders(ctx context.Context) (*sidecarKeptReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarKeptHarnessSource) count(ctx context.Context) (int, error) {
	return 0, errSidecarViewUnavailable
}

func (self *sidecarKeptHarnessSource) deleteFolder(ctx context.Context, key string) (*sidecarKeptEnd, error) {
	return &sidecarKeptEnd{refusalId: SidecarGitRefusedUnavailable}, nil
}

func (self *sidecarKeptHarnessSource) reviewPush(ctx context.Context, key string, directory string) (*sidecarKeptEnd, error) {
	return &sidecarKeptEnd{refusalId: SidecarGitRefusedUnavailable}, nil
}

func (self *sidecarKeptHarnessSource) sendPush(ctx context.Context, key string, directory string, digest string) (*sidecarKeptEnd, error) {
	return &sidecarKeptEnd{refusalId: SidecarGitRefusedUnavailable}, nil
}
