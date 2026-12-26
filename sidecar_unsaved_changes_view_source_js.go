//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_unsaved_changes_view_source_js.go -- the changes the storage didn't take, of
// the core in ur.io's page Worker. A copy goes to the page through the files that pass
// between the two (sidecar_page_files.go), which hold a small number of bytes: a larger
// one can only be tried again or discarded.

import (
	"context"
	"io"

	"github.com/urnetwork/sidecar"
)

// Opens "Changes that weren't saved" (Storage).
func (self *Sidecar) OpenUnsavedChangesViewController(api *Api) *SidecarUnsavedChangesViewController {
	return newSidecarUnsavedChangesViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarUnsavedChangesPageSource{owner: self, files: self.pageFiles.ofView()},
		defaultSidecarViewSettings(),
	)
}

type sidecarUnsavedChangesPageSource struct {
	owner *Sidecar
	files *sidecarPageViewFiles
}

// See sidecarUnsavedChangesSource. The storage tells how many there are, and
// evs_conflict of each as it comes.
func (self *sidecarUnsavedChangesPageSource) follow(ctx context.Context, changed func()) {
	if core, _ := self.owner.viewBackends(); core != nil {
		context.AfterFunc(ctx, core.AddEventCallback(func(event sidecar.SidecarEvent) {
			if event.Storage != nil || event.Kind == sidecar.SidecarEventEvsConflict {
				changed()
			}
		}))
	}
	changed()
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesPageSource) close() {
	self.files.close()
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesPageSource) read(ctx context.Context) (*sidecarUnsavedChangesReading, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	changes, err := core.UnsavedChanges()
	if err != nil {
		return nil, err
	}
	return sidecarUnsavedReadingOf(changes, sidecarStorageStatusOf(core.StorageStatus()), self.files.byteMaxCount()), nil
}

func (self *sidecarUnsavedChangesPageSource) act(changeId string, act func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error)) (*sidecarUnsavedChangeEnd, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	return sidecarUnsavedActInCore(core, changeId, act)
}

// See sidecarUnsavedChangesSource. There is no directory: the page takes the file.
func (self *sidecarUnsavedChangesPageSource) save(ctx context.Context, changeId string, directory string) (*sidecarUnsavedChangeEnd, error) {
	return self.act(changeId, func(core *sidecar.Sidecar, queueId sidecar.Id) (*sidecarUnsavedChangeEnd, error) {
		name, err := self.files.write(func(output io.Writer) error {
			_, err := core.SaveUnsavedChange(ctx, queueId, output, sidecar.SidecarActConfirmed)
			return err
		})
		return &sidecarUnsavedChangeEnd{writtenFile: name}, err
	})
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesPageSource) retry(ctx context.Context, changeId string) (*sidecarUnsavedChangeEnd, error) {
	return self.act(changeId, sidecarUnsavedRetryInCore(ctx))
}

// See sidecarUnsavedChangesSource.
func (self *sidecarUnsavedChangesPageSource) discard(ctx context.Context, changeId string) error {
	_, err := self.act(changeId, sidecarUnsavedDiscardInCore)
	return err
}
