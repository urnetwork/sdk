//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_page_js.go -- the mail screens' controllers in ur.io's page Worker,
// whose core starts its mail when it is asked for. The Worker has no Team, no store
// of the app's and no gate that finishes what a person approves, so each says so.

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// How often the page asks again for a mail that has not started: 1 s, a pause that
// a person waiting on a new device hardly sees.
const sidecarMailPageAttachInterval = 1 * time.Second

// What the page's Worker keeps for the mail screens: the first four under the
// Sidecar's stateLock.
type sidecarPageMail struct {
	mail           *SidecarMail
	mailDesk       *sidecarMailDesk
	mailDeskSource *sidecarMailOwnerSource
	search         *SidecarSearch

	outboxLock sync.Mutex
	mailOutbox *sidecarMailOutbox
}

// The mail of the page's member, nil where this browser has none.
func (self *Sidecar) GetMail() *SidecarMail {
	held, closed := func() (*SidecarMail, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.mail, self.closed
	}()
	if held != nil || closed || self.core == nil {
		return held
	}
	client, err := self.core.StartMail()
	if err != nil || client == nil {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.mail == nil && !self.closed {
		self.mail = newSidecarMail(self.ctx, &sidecarMailCoreBackend{client: client}, defaultSidecarMailSettings())
	}
	return self.mail
}

// Tells attached once this Sidecar's mail has started, until the Sub is closed.
func (self *Sidecar) onMailAttached(attached func()) Sub {
	cancelCtx, cancel := context.WithCancel(self.ctx)
	go func() {
		defer cancel()
		ticker := time.NewTicker(sidecarMailPageAttachInterval)
		defer ticker.Stop()
		for self.GetMail() == nil {
			select {
			case <-cancelCtx.Done():
				return
			case <-ticker.C:
			}
		}
		if cancelCtx.Err() == nil {
			attached()
		}
	}()
	return newSub(cancel)
}

// The Worker's search has no host to report to: a page shows, or it is closed.
type sidecarSearchHost struct{}

// The search of the page's core, nil where it has none.
func (self *Sidecar) GetSearch() *SidecarSearch {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.search == nil && !self.closed && self.core != nil {
		self.search = newSidecarSearch(self.ctx, &sidecarSearchCoreBackend{local: self.core}, defaultSidecarSearchSettings(), nil)
	}
	return self.search
}

// The page's Outbox, which its messages leave when the page closes: nothing of a
// person's mail is kept in the browser.
func (self *Sidecar) mailOutboxOf(api *Api, source sidecarMailOutboxSource) *sidecarMailOutbox {
	outbox, replaced := func() (*sidecarMailOutbox, *sidecarMailOutbox) {
		self.outboxLock.Lock()
		defer self.outboxLock.Unlock()
		held := self.mailOutbox
		if held != nil && held.checkMember() {
			return held, nil
		}
		self.mailOutbox = newSidecarMailOutbox(self.ctx, newSidecarViewMember(self, api), defaultSidecarMailOutboxSettings())
		return self.mailOutbox, held
	}()
	if replaced != nil {
		// what waits for an approval of the enrollment before goes no more
		replaced.do(replaced.leave)
		replaced.Close()
	}
	outbox.attach(source)
	return outbox
}

// See sidecarMailAttachSource. path is the name of a file that the page picked: it is
// the message's alone from here on, and goes once it is copied.
func (self *sidecarMailOwnerSource) openChosen(path string) (io.ReadCloser, error) {
	return self.owner.pageFiles.open(path)
}

// See sidecarPageCopySource.
func (self *sidecarMailOwnerSource) claimCopy(path string) {
	self.owner.pageFiles.claim(path)
}

// See sidecarPageCopySource.
func (self *sidecarMailOwnerSource) removeCopy(path string) {
	self.owner.pageFiles.drop(path)
}

// See sidecarMailDropSource. The page keeps no draft, and its core has the files of
// this one.
func (self *sidecarMailOwnerSource) dropDraft(ctx context.Context, key string) error {
	id, err := sidecar.ParseId(key)
	if err != nil {
		return err
	}
	mail, err := self.mail(ctx)
	if err != nil {
		return err
	}
	backend, ok := mail.backend.(*sidecarMailCoreBackend)
	if !ok || backend.client == nil {
		return sidecar.ErrMailUnbound
	}
	return backend.client.DropDraft(ctx, id)
}

// Reads one of the shown message's files for the page, by the message's id and the
// file's Number: the snapshot's SavedFile says when file_take has it.
func (self *SidecarMailMessageViewController) SaveFile(id string, number int) {
	if source, ok := self.source.(*sidecarMailOwnerSource); ok {
		self.savePageFile(id, number, source.owner.pageFiles)
	}
}

// Nothing in the page's Worker finishes a send or an address once it is approved:
// the person presses again.
func (self *sidecarMailOwnerSource) completion(mail *SidecarMail) sidecarMailCompletionBackend {
	return nil
}

// See sidecarMailDeskSource. Only a device that holds the gate can finish what a
// person approves, and the page's is not asked to.
func (self *sidecarMailOwnerSource) readSendWhenApproved(ctx context.Context) (*sidecarDeskSendChoice, error) {
	return &sidecarDeskSendChoice{}, nil
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) setSendWhenApproved(ctx context.Context, on bool) error {
	return errSidecarViewLeft
}

// See sidecarMailPeopleSource. The page asks nobody for the Team's people, so the
// person is alone as far as it can tell.
func (self *sidecarMailOwnerSource) readTeam(ctx context.Context, memberIds []string) (*sidecarDeskTeam, error) {
	return &sidecarDeskTeam{standing: self.owner.core != nil && self.owner.core.Directory() != nil}, nil
}

// What a login holds, its codes among them, stays in the key origin: ur.io's own
// script, which whoever serves the page can change, never has it (§18.8).
const sidecarMailSecretsBlocked = SidecarMailSecretsInApp

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) unlocksItself() bool {
	return false
}

// No daemon holds a vault for the page.
func (self *sidecarMailOwnerSource) askSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error) {
	return nil, sidecarMailReadErrorOf(errSidecarMailNotLanded("show what a login holds"))
}

// What ends logins in the page: the core in its Worker, or a paired receiver behind
// it.
func (self *sidecarMailOwnerSource) loginEnds(mail *SidecarMail) (sidecarMailLoginEndBackend, error) {
	if backend, ok := mail.backend.(sidecarMailLoginEndBackend); ok {
		return backend, nil
	}
	return nil, errSidecarMailUnavailable
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) rotatePassword(ctx context.Context, entryId string, password string, note string) error {
	return sidecarMailRefusalOf(errSidecarMailNotLanded("change a login's password"))
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) drawPassword(ctx context.Context, rules *sidecarDeskPasswordRules) (string, error) {
	return "", sidecarMailRefusalOf(errSidecarMailNotLanded("make a password"))
}

// See sidecarBurnerHomeSource: the page knows no profile here.
func (self *sidecarMailOwnerSource) readProfileName(ctx context.Context) (string, error) {
	return "", nil
}
