//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_calendars_page_js.go -- how ur.io's page takes a calendar's password. The key
// origin's own sheet asks for the server, the user name and the password together, so the
// password goes nowhere but to the server that the person typed beside it: the page says
// none of the three.

import (
	"bytes"
	"strings"
)

// Takes what was typed in the sheet for the calendar that is being added, and checks it.
// Only a calendar with an app password has an address and a user name here. False where
// something is missing or nothing is being added: nothing changed then.
func (self *SidecarCalendarsViewController) Enter(address string, username string, secret string) bool {
	now, _, _ := self.since(0)
	if now.adding == nil {
		return false
	}
	typed := sidecarCalendarAdding{
		formId: now.adding.formId, address: strings.TrimSpace(address), username: strings.TrimSpace(username),
		secret: newSidecarTeamSecret(bytes.TrimSpace([]byte(secret))),
	}
	if typed.oauth() || !typed.told() || typed.formId == SidecarCalendarFormIcs && typed.address+typed.username != "" {
		typed.secret.clear()
		return false
	}
	self.do(func() {
		state := self.current()
		if state.adding == nil || state.adding.formId != typed.formId || state.actId == SidecarCalendarActSave || self.stopped {
			typed.secret.clear()
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) {
			adding.secret.clear()
			adding.address, adding.username, adding.secret = typed.address, typed.username, typed.secret
		})
		self.check()
	})
	return true
}
