//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_login_sheet_js.go -- what the key origin's own sheet of a login has
// beside the apps' controller of a category (sidecar_mail_category_view_controller.go,
// DESIGN-UI.md D-UI-59): the browser's passkey in place of the device's unlock. The
// sheet opens the controller over a Sidecar of its own (NewSidecarOfPageFrame), so the
// page's never holds what a login holds.

import (
	"context"
)

// The logins of one category, or those with none, for the key origin's own sheet; nil
// for ur.io's page.
func (self *Sidecar) OpenLoginSheetViewController(api *Api) *SidecarMailCategoryViewController {
	if !self.framed {
		return nil
	}
	return self.OpenMailCategoryViewController(api)
}

// Whether this browser holds a passkey that can unlock a login.
func (self *SidecarMailCategoryViewController) CanUnlock() bool {
	presence := self.pagePresence()
	return presence != nil && presence.Held()
}

// Asks for the passkey that the snapshot's Unlock with this number waits for, and goes
// on as Unlocked does.
func (self *SidecarMailCategoryViewController) AskUnlock(number int64) {
	presence := self.pagePresence()
	if presence == nil {
		self.Unlocked(number, false)
		return
	}
	// it ends with the sheet, whose passkey prompt goes with it
	go func() {
		self.Unlocked(number, presence.Unlock(self.ctx) == nil)
	}()
}

// Nil where the controller isn't the key origin's own.
func (self *SidecarMailCategoryViewController) pagePresence() SidecarPagePresence {
	source, ok := self.source.(*sidecarMailOwnerSource)
	if !ok || !source.owner.framed {
		return nil
	}
	return source.owner.pagePresence()
}

// Draws a password into the open form, for NewPassword to show. It is saved with the
// form, and another typed over it takes its place.
func (self *SidecarMailCategoryViewController) DrawLoginPassword() {
	self.do(func() {
		form := self.current().form
		if form == nil || self.draft == nil || form.task.running() {
			return
		}
		rules := sidecarDeskPasswordRules{length: self.settings.PasswordLength, capital: true, digits: true, symbols: true}
		sidecarViewAsk(self.sidecarView, &self.drawAsks, func(ctx context.Context) (string, error) {
			return self.source.drawPassword(ctx, &rules)
		}, func(password string, err error) {
			if err == nil && password != "" && self.draft != nil {
				self.holdPassword(password)
				self.EditLoginPassword(password)
			}
		})
	})
}
