//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// The file links of this page, for the member signed in. It ends with Close, or with the Sidecar, and the links it made
// stand until the Sidecar ends.
func (self *Sidecar) OpenFileLinksViewController(api *Api) *SidecarFileLinksViewController {
	source := &sidecarPageFileLinksSource{links: self.fileLinksOfPage, files: self.pageFiles.ofView()}
	return newSidecarFileLinksViewController(self.ctx, newSidecarViewMember(self, api), source, defaultSidecarFileLinksSettings())
}

// The page's links, served from their first use on.
func (self *Sidecar) fileLinksOfPage() (*sidecar.SidecarPageFileShares, error) {
	core, _ := self.viewBackends()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.pageFileShares != nil {
		return self.pageFileShares, nil
	}
	if self.closed || core == nil || core.NetworkId() == nil {
		// not enrolled yet
		return nil, &sidecarReadError{offline: true}
	}
	shares, err := sidecar.NewSidecarPageFileShares(self.ctx, core, defaultSidecarPageFilesSettings().ByteMaxCount)
	if err != nil {
		return nil, err
	}
	self.pageFileShares = shares
	return shares, nil
}
