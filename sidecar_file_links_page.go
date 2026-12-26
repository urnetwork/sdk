//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The file links of ur.io's page: its own core serves them, as long as the page is open, and gets another device's file
// into the page's memory, for the page to save (sidecar_file_links.go, the core's socket_share_page.go).

import (
	"context"
	"sync"

	"github.com/urnetwork/sidecar"
)

type sidecarPageFileLinksSource struct {
	// the page's links, which outlive a view
	links func() (*sidecar.SidecarPageFileShares, error)
	files *sidecarPageViewFiles

	stateLock sync.Mutex
	// what has come of the last link that was opened, for a try again
	part *sidecar.SharePagePart
}

func (self *sidecarPageFileLinksSource) whileId() string {
	return SidecarFileLinkWhilePageOpen
}

func (self *sidecarPageFileLinksSource) list(ctx context.Context) ([]*sidecarFileLinkRead, error) {
	links, err := self.links()
	if err != nil {
		return nil, err
	}
	statuses, err := links.List()
	if err != nil {
		return nil, err
	}
	reads := []*sidecarFileLinkRead{}
	for _, status := range statuses {
		reads = append(reads, sidecarFileLinkReadOf(status))
	}
	return reads, nil
}

// Of the picked file whose name in the page args' path is.
func (self *sidecarPageFileLinksSource) make(ctx context.Context, args *sidecarFileLinkArgs) (*sidecarFileLinkMade, error) {
	links, err := self.links()
	if err != nil {
		return nil, err
	}
	content, release, err := self.files.content(args.path)
	if err != nil {
		return nil, err
	}
	share, err := links.Add(ctx, args.name, content, args.uses, args.expires)
	if err != nil {
		// it stays for a try again, until the view closes
		return nil, err
	}
	release()
	return sidecarFileLinkMadeOf(share), nil
}

func (self *sidecarPageFileLinksSource) end(ctx context.Context, token string) error {
	links, err := self.links()
	if err != nil {
		return err
	}
	return sidecarFileLinkEnded(links.Remove(token))
}

func (self *sidecarPageFileLinksSource) get(ctx context.Context, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) (string, error) {
	links, err := self.links()
	if err != nil {
		return "", err
	}
	part := func() *sidecar.SharePagePart {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.part == nil || !self.part.IsOf(link) {
			self.part = sidecar.NewSharePagePart(link)
		}
		return self.part
	}()
	if err := links.Get(ctx, link, part, progress); err != nil {
		return "", err
	}
	self.drop(path)
	return self.files.hold(part.Content())
}

func (self *sidecarPageFileLinksSource) drop(path string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.part = nil
}

func (self *sidecarPageFileLinksSource) close() {
	self.drop("")
	self.files.close()
}
