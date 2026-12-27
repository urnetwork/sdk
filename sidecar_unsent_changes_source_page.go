//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_unsent_changes_source_page.go -- the changes that weren't sent, on ur.io's page: its Worker's core keeps what was
// written in this browser as any other device does. The page has no folder, so it saves one version at a time.

import (
	"context"
	"errors"
	"io"
	"path"

	"github.com/urnetwork/sidecar"
)

type sidecarPageUnsentChanges struct {
	sidecarUnsentChangesCore
}

// Opens the changes that weren't sent.
func (self *Sidecar) OpenUnsentChangesViewController(api *Api) *SidecarUnsentChangesViewController {
	return newSidecarUnsentChangesViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarPageUnsentChanges{sidecarUnsentChangesCore{owner: self}},
		defaultSidecarUnsentChangesSettings(),
	)
}

// See sidecarUnsentChangesSource.
func (self *sidecarPageUnsentChanges) follow(ctx context.Context, changed func()) {
	if core, _ := self.owner.viewBackends(); core != nil {
		context.AfterFunc(ctx, core.AddEventCallback(func(event sidecar.SidecarEvent) {
			if event.Storage != nil {
				changed()
			}
		}))
	}
	changed()
}

// See sidecarUnsentChangesSource.
func (self *sidecarPageUnsentChanges) standing() sidecarUnsentStanding {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return sidecarUnsentStanding{}
	}
	return sidecarUnsentStandingOf(sidecarStorageStatusOf(core.StorageStatus()))
}

// See sidecarUnsentChangesSource.
func (self *sidecarPageUnsentChanges) agentNames(ctx context.Context) map[string]string {
	return (&sidecarPageLeftOpenThreads{owner: self.owner}).agentNames(ctx)
}

// Reads one version of key for the page to save, a SidecarUnsentSide* value: the snapshot's SavedFile says when file_take has it.
// The one before it is gone.
func (self *SidecarUnsentChangesViewController) SaveFile(key string, sideId string) {
	source, ok := self.source.(*sidecarPageUnsentChanges)
	if !ok {
		return
	}
	self.do(func() {
		if self.dropSaved != nil {
			self.dropSaved()
		}
		entry := self.current().entry(key)
		if entry == nil || !entry.has(sideId) {
			return
		}
		saved := SidecarUnsentSavedFile{Key: key, SideId: sideId, Name: sidecarViewLine(path.Base(entry.path))}
		show := func(name string, errorId string) {
			file := saved
			file.Path, file.ErrorId = name, errorId
			self.change(func(state *sidecarUnsentChangesState) {
				state.savedFile = &file
			})
		}
		show("", "")
		files := source.owner.pageFiles.ofView()
		self.dropSaved = files.close
		context.AfterFunc(self.ctx, files.close)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
			return files.write(func(output io.Writer) error {
				return self.source.read(ctx, key, sideId, entry.versionOf(sideId), 0, output)
			})
		}, func(name string, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			show(name, sidecarUnsentErrorOf(err))
			if err != nil {
				self.reader.ask(false)
			}
		})
	})
}
