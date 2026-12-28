//go:build !sidecar_page

package sdk

// The other-plan notice the user closed last (SubscriptionStateTracker
// CloseOtherPlanNotice), so it stays closed after a restart. It belongs to the
// account, so a sign-out removes it with the account's other settings.

import (
	"os"
	"path/filepath"
)

const closedOtherPlanNoticeFileName = ".closed_other_plan_notice"

// The Id of the notice closed last, "" for none.
func (self *LocalState) closedOtherPlanNoticeId() string {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, closedOtherPlanNoticeFileName))
	if err != nil {
		return ""
	}
	return string(data)
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) setClosedOtherPlanNoticeId(noticeId string) error {
	return self.writeSignedIn(func() error {
		return self.writePreferenceBytesWithLock(closedOtherPlanNoticeFileName, []byte(noticeId))
	})
}

// Keeps the other-plan notice the user closed in localState, across a restart;
// nil keeps it for the tracker's life only.
func (self *Api) setClosedOtherPlanNoticeStore(localState *LocalState) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.closedOtherPlanNoticeStore = localState
}

func (self *Api) getClosedOtherPlanNoticeStore() *LocalState {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.closedOtherPlanNoticeStore
}
