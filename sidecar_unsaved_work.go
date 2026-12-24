//go:build !ios_extension && !js

package sdk

// sidecar_unsaved_work.go -- how many Bot sessions of this device have work that
// is saved nowhere else, for what a page says before the person signs out or
// deletes their account or team here (owner decisions 1177, 1181).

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
		callback.Result(&SidecarUnsavedWork{SessionCount: unsaved.sessionCount, UnreadCount: unsaved.unreadCount}, nil)
	}()
}
