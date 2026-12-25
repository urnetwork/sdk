//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_move_view_source_js.go -- a page has no Storage() here to move
// (DESIGN.md D-SDK-36).

import (
	"context"
)

// Opens the move of the network's storage.
func (self *Sidecar) OpenStorageMoveViewController(api *Api) *SidecarStorageMoveViewController {
	return newSidecarStorageMoveViewController(self.ctx, nil, sidecarStorageMoveNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

type sidecarStorageMoveNoSource struct {
	sidecarStorageNoSource
}

func (self sidecarStorageMoveNoSource) reading() (*sidecarMovesReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) look(ctx context.Context) (*SidecarMigration, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) useMobileData(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) goOnWithout(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) answerRemovedDevice(ctx context.Context, migration *SidecarMigration, remove bool) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarStorageMoveNoSource) pauseSession(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return nil, errSidecarViewUnavailable
}

// What a page's sources of moving and pairing a store have in common.
type sidecarStorageNoSource struct{}

func (self sidecarStorageNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarStorageNoSource) refresh(ctx context.Context) error {
	return errSidecarViewUnavailable
}

func (self sidecarStorageNoSource) owns(ctx context.Context) (bool, error) {
	return false, errSidecarViewUnavailable
}
