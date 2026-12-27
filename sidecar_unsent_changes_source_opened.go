//go:build !ios_extension && !js

package sdk

// sidecar_unsent_changes_source_opened.go -- the changes that weren't sent, in an app: from its own core or its daemon.

import (
	"context"
)

type sidecarOpenedUnsentChanges struct {
	sidecarUnsentChangesCore
	storage sidecarStorageCoreSource
}

// Opens the changes that weren't sent, for the member signed in to api. It shows nothing once they are not.
func (self *Sidecar) OpenUnsentChangesViewController(api *Api) *SidecarUnsentChangesViewController {
	return newSidecarUnsentChangesViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarOpenedUnsentChanges{sidecarUnsentChangesCore: sidecarUnsentChangesCore{owner: self}, storage: sidecarStorageCoreSource{owner: self}},
		defaultSidecarUnsentChangesSettings(),
	)
}

// See sidecarUnsentChangesSource.
func (self *sidecarOpenedUnsentChanges) follow(ctx context.Context, changed func()) {
	self.storage.follow(ctx, changed)
}

// See sidecarUnsentChangesSource.
func (self *sidecarOpenedUnsentChanges) standing() sidecarUnsentStanding {
	view, _ := self.storage.now()
	if view == nil {
		return sidecarUnsentStanding{}
	}
	return sidecarUnsentStandingOf(view.Status)
}

// See sidecarUnsentChangesSource.
func (self *sidecarOpenedUnsentChanges) agentNames(ctx context.Context) map[string]string {
	return (&sidecarOpenedLeftOpenThreads{owner: self.owner}).agentNames(ctx)
}
