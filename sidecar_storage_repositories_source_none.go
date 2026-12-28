//go:build !ios_extension && sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_storage_repositories_source_none.go -- a build whose core has no git.

import (
	"context"
)

type sidecarStorageRepositoriesSource struct {
	owner *Sidecar
}

func (self *sidecarStorageRepositoriesSource) repositories(ctx context.Context) (*sidecarStorageRepositoriesReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self *sidecarStorageRepositoriesSource) makeRepository(ctx context.Context, name string, forTeam bool) (*SidecarStorageRepositoryAnswer, error) {
	return &SidecarStorageRepositoryAnswer{Name: name, RefusalId: SidecarRepositoryRefusedUnavailable}, nil
}
