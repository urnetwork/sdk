//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_page_js.go -- the mail screens' controllers in ur.io's page Worker,
// whose core starts its mail when it is asked for. The Worker has no Team, and says
// so. What a person approves is finished by the gate of the core in it, as on every
// device, for as long as the page is open.

import (
	"context"
	"encoding/json"
	"errors"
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

// What finishes this member's send or address once it is approved: the core in the
// page's Worker, which hosts the gate that asked for the approval.
func (self *sidecarMailOwnerSource) completion(mail *SidecarMail) sidecarMailCompletionBackend {
	own, _ := mail.backend.(sidecarMailCompletionBackend)
	return own
}

// Where the page keeps the choice "Send when approved" (DESIGN-UI.md B2, B9 and B12):
// sealed under the network, whose removal from this browser takes it along.
const (
	sidecarPageMailDirectory        = "mail-screens"
	sidecarPageMailClass            = "record"
	sidecarPageSendWhenApprovedFile = "send-when-approved"
	// a record's bound: 1 KiB, and it holds two ids
	sidecarPageSendWhenApprovedMaxByteCount = 1024
)

// The device whose person chose it. One set up again in this browser starts without.
type sidecarPageSendWhenApproved struct {
	NetworkId sidecar.Id `json:"network_id"`
	SidecarId sidecar.Id `json:"sidecar_id"`
}

func (self *sidecarMailOwnerSource) sendWhenApprovedStore() (sidecar.SidecarStore, *sidecarPageSendWhenApproved, error) {
	enrollment, enrolled := sidecarViewEnrollmentOf(self.owner)
	if !enrolled || !self.current() || enrollment.sidecarId == (sidecar.Id{}) {
		return nil, nil, errSidecarViewLeft
	}
	store, err := self.owner.core.LocalStore().Directory(sidecarPageMailDirectory, sidecarPageMailClass)
	return store, &sidecarPageSendWhenApproved{NetworkId: enrollment.networkId, SidecarId: enrollment.sidecarId}, err
}

// See sidecarMailDeskSource. It is off until the person chooses it in this browser, and
// offered once the core hosts the gate that finishes it.
func (self *sidecarMailOwnerSource) readSendWhenApproved(ctx context.Context) (*sidecarDeskSendChoice, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, err
	}
	if self.completion(mail) == nil {
		return &sidecarDeskSendChoice{}, nil
	}
	if _, err := self.owner.core.ApprovalGate(); err != nil {
		// not yet: it is asked again with the mail's next change
		return nil, err
	}
	store, own, err := self.sendWhenApprovedStore()
	if err != nil {
		return nil, err
	}
	input, err := store.Open(sidecarPageSendWhenApprovedFile)
	if errors.Is(err, sidecar.ErrSidecarStoreAbsent) {
		return &sidecarDeskSendChoice{offered: true}, nil
	}
	if err != nil {
		return nil, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, sidecarPageSendWhenApprovedMaxByteCount))
	if err != nil {
		return nil, err
	}
	kept := sidecarPageSendWhenApproved{}
	return &sidecarDeskSendChoice{offered: true, on: json.Unmarshal(data, &kept) == nil && kept == *own}, nil
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) setSendWhenApproved(ctx context.Context, on bool) error {
	store, own, err := self.sendWhenApprovedStore()
	if err != nil {
		return err
	}
	if !on {
		return store.Remove(sidecarPageSendWhenApprovedFile)
	}
	data, err := json.Marshal(own)
	if err != nil {
		return err
	}
	output, err := store.Create(sidecarPageSendWhenApprovedFile)
	if err != nil {
		return err
	}
	defer output.Close()
	if _, err := output.Write(data); err != nil {
		return err
	}
	return output.Commit()
}

// See sidecarMailPeopleSource. The page asks nobody for the Team's people, so the
// person is alone as far as it can tell.
func (self *sidecarMailOwnerSource) readTeam(ctx context.Context, memberIds []string) (*sidecarDeskTeam, error) {
	return &sidecarDeskTeam{standing: self.owner.core != nil && self.owner.core.Directory() != nil}, nil
}

// What a login holds, its codes among them, stays in the key origin: ur.io's own
// script, which whoever serves the page can change, never has it (§18.8). The key
// origin's own sheets show it.
func (self *Sidecar) mailSecretsBlocked() string {
	if self.framed {
		return ""
	}
	return SidecarMailSecretsInApp
}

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

// See sidecarMailCategorySource. The key origin's own sheets alone change one.
func (self *sidecarMailOwnerSource) rotatePassword(ctx context.Context, entryId string, password string, note string) error {
	if !self.owner.framed {
		return sidecarMailRefusalOf(errSidecarMailNotLanded("change a login's password"))
	}
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		id, err := sidecar.ParseId(entryId)
		if err != nil {
			return false, err
		}
		client := sidecarPageMailClientOf(mail)
		if client == nil {
			return false, errSidecarMailUnavailable
		}
		err = client.RotatePassword(ctx, id, password, note)
		if sidecarMailLoginGone(err) {
			return false, &sidecarReadError{id: SidecarMailErrorLogin}
		}
		return err == nil, err
	})
	return err
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) drawPassword(ctx context.Context, rules *sidecarDeskPasswordRules) (string, error) {
	if !self.owner.framed {
		return "", sidecarMailRefusalOf(errSidecarMailNotLanded("make a password"))
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		client := sidecarPageMailClientOf(mail)
		if client == nil {
			return "", &sidecarReadError{state: SidecarReadUnavailable, id: sidecarMailCodeUnavailable}
		}
		return client.GenerateBookPassword(ctx, rules.length, rules.classes())
	})
}

// The core behind mail, nil for another.
func sidecarPageMailClientOf(mail *SidecarMail) *sidecar.MailClient {
	if backend, ok := mail.backend.(*sidecarMailCoreBackend); ok && backend != nil {
		return backend.client
	}
	return nil
}

// See sidecarBurnerHomeSource: the page knows no profile here.
func (self *sidecarMailOwnerSource) readProfileName(ctx context.Context) (string, error) {
	return "", nil
}
