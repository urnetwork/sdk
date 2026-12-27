//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_inbox_edit_core.go -- what Edit inbox changes of this Sidecar's
// mail (sidecar_mail_inbox_edit_view_controller.go), through the same source as
// the other mail screens (sidecar_mail_desk_core.go).

import (
	"context"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Edit inbox (sidecar_mail_inbox_edit_view_controller.go) for the member signed in
// to api. Close it with the screen.
func (self *Sidecar) OpenMailInboxEditViewController(api *Api) *SidecarMailInboxEditViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailInboxEditViewController(self.ctx, source, desk, defaultSidecarMailInboxEditSettings())
}

// See sidecarMailInboxEditSource. The core deletes any address its device may
// change, a group's too, so what stands at this one is read anew first.
func (self *sidecarMailOwnerSource) deleteInbox(ctx context.Context, address string) error {
	book, err := self.readBook(ctx)
	if err != nil {
		return &sidecarMailRefusal{code: sidecarMailErrorIdOf(err), cause: err}
	}
	inbox := book.ownInbox(address)
	localPart, _, ok := strings.Cut(address, "@")
	if !ok || !inbox.deletable() || book.group(address) != nil {
		return sidecarMailRefusalOf(sidecar.ErrMailConfigAddressAbsent)
	}
	_, err = sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		return true, mail.backend.deleteAddress(ctx, localPart, sidecar.Id{})
	})
	return err
}
