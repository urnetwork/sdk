//go:build !ios_extension && !js

package sdk

// sidecar_unsaved_work.go -- how many Bot sessions of this device have work that
// is saved nowhere else, and how many changes made here the storage doesn't have,
// for what a page says before the person signs out or deletes their account or team
// here (owner decisions 1177, 1181, 1458).

type SidecarUnsavedWorkCallback interface {
	// unsaved is nil with an error, and then the page says that the sessions here
	// couldn't be checked, never that nothing is unsaved
	Result(unsaved *SidecarUnsavedWork, err error)
}

type SidecarUnsavedWork struct {
	// sessions with work that stands nowhere else
	SessionCount int `json:"session_count"`
	// sessions whose folder couldn't be read to the end; none is in SessionCount
	UnreadCount int `json:"unread_count"`
	// changes made on this device that the storage doesn't have: those that wait for
	// it, and those it didn't take. They go with what this device holds
	ChangeCount int `json:"change_count"`
	// there may be more than ChangeCount: they couldn't be read, or not all
	ChangesUnread bool `json:"changes_unread"`
}

// Counts them while this Sidecar is enrolled, within 15 seconds: the folders it
// didn't get to are in UnreadCount.
func (self *Sidecar) ReadUnsavedWork(callback SidecarUnsavedWorkCallback) {
	go func() {
		unsaved, err := traceWithReturnError(func() (*sidecarUnsavedSessions, error) {
			core, remote := self.viewBackends()
			networkId := ""
			if core == nil && remote != nil {
				networkId = sidecarBackendNetwork(remote)
			}
			return readSidecarUnsavedSessions(self.ctx, core, remote, networkId)
		})
		if callback == nil {
			return
		}
		if err != nil || unsaved == nil {
			callback.Result(nil, err)
			return
		}
		callback.Result(&SidecarUnsavedWork{
			SessionCount: unsaved.sessionCount, UnreadCount: unsaved.unreadCount, ChangeCount: unsaved.changeCount, ChangesUnread: unsaved.changesUnread,
		}, nil)
	}()
}
