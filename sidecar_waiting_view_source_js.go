//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import "github.com/urnetwork/sidecar"

// The page of a browser that waits to be let in.
func (self *Sidecar) OpenWaitingViewController() *SidecarWaitingViewController {
	return newSidecarWaitingViewController(self.ctx, &sidecarWaitingCoreSource{owner: self}, newSidecarViewMember(self, nil), defaultSidecarWaitingSettings())
}

// The whole snapshot, whatever version the page has.
func (self *SidecarWaitingViewController) GetSnapshotSince(version int64) *SidecarWaitingSnapshot {
	return self.GetSnapshot()
}

// Tries the 12 words that were typed in the key origin's own frame. See enterWords.
func (self *SidecarWaitingViewController) EnterWords(words string) bool {
	return self.enterWords(words)
}

// A browser keeps no old device: it starts over by starting its data anew.
func sidecarKeepsOldDevice(local *sidecar.Sidecar) bool {
	return false
}
