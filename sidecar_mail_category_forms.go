//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_category_forms.go -- what a category's controller
// (sidecar_mail_category_view_controller.go) changes with a form of its own: a
// login added or changed, the category's address rotated (DESIGN-UI.md B13), and
// a login's password rotated (B7).

import (
	"context"
	"strings"
	"time"
)

// Whether a site or a name can be one: something, on one line.
func sidecarMailSiteValid(site string) bool {
	return strings.TrimSpace(site) != "" && !strings.ContainsAny(site, "\r\n\x00")
}

// Logins can be added and changed now.
func (self *sidecarMailCategoryState) canEditLogins() bool {
	return self.category() != nil && self.current() && !self.busy() && self.vaultOpen()
}

func (self *sidecarMailCategoryState) canAddLogin() bool {
	return self.canEditLogins() && self.canManage() && self.category().currentAddress != ""
}

// Opens the form of a login, or of a new one with "".
func (self *SidecarMailCategoryViewController) OpenLoginForm(entryId string) {
	self.do(func() {
		state := self.current()
		if !self.showing {
			return
		}
		form := &sidecarMailLoginFormState{entryId: entryId}
		draft := &sidecarMailLoginDraft{}
		if entryId == "" {
			if !state.canAddLogin() {
				return
			}
			form.address = state.category().currentAddress
		} else {
			site := state.login(entryId)
			if site == nil || !state.canEditLogins() {
				return
			}
			form.address = site.address
			form.name = site.name()
			form.username = site.username
			form.hasPassword = site.hasPassword
			draft.username = site.username
		}
		self.hide()
		self.draft = draft
		self.change(func(state *sidecarMailCategoryState) {
			state.form = form
		})
	})
}

// Closes the form. What was typed is gone, and a Save on its way still runs.
func (self *SidecarMailCategoryViewController) CloseLoginForm() {
	self.do(self.closeForm)
}

func (self *SidecarMailCategoryViewController) closeForm() {
	self.draft = nil
	self.notesAsks.drop()
	func() {
		self.secretLock.Lock()
		defer self.secretLock.Unlock()
		self.loginNotes = ""
	}()
	self.change(func(state *sidecarMailCategoryState) {
		state.form = nil
	})
}

// The site of a new login, as it is typed.
func (self *SidecarMailCategoryViewController) EditLoginName(text string) {
	self.edit(func(draft *sidecarMailLoginDraft) { draft.name = text })
}

func (self *SidecarMailCategoryViewController) EditLoginUsername(text string) {
	self.edit(func(draft *sidecarMailLoginDraft) { draft.username = text })
}

// The password typed; "" keeps the one there is.
func (self *SidecarMailCategoryViewController) EditLoginPassword(text string) {
	self.edit(func(draft *sidecarMailLoginDraft) { draft.password = text })
}

// The notes typed, once the person saw them (ShowLoginNotes).
func (self *SidecarMailCategoryViewController) EditLoginNotes(text string) {
	self.edit(func(draft *sidecarMailLoginDraft) {
		if draft.notesShown {
			draft.notes = text
		}
	})
}

func (self *SidecarMailCategoryViewController) edit(edit func(draft *sidecarMailLoginDraft)) {
	self.do(func() {
		form := self.current().form
		if form == nil || self.draft == nil || form.task.running() || form.task.state == SidecarMailTaskDone {
			return
		}
		edit(self.draft)
		complete := self.draft.complete(form)
		self.change(func(state *sidecarMailCategoryState) {
			if state.form == nil {
				return
			}
			next := *state.form
			next.complete = complete
			next.task = sidecarMailTask{}
			state.form = &next
		})
	})
}

// Whether what is typed can be saved: a new login has a site and a password, and
// a change changes something.
func (self *sidecarMailLoginDraft) complete(form *sidecarMailLoginFormState) bool {
	if form.entryId == "" {
		return sidecarMailSiteValid(self.name) && self.password != ""
	}
	return self.username != form.username || self.password != "" || self.notesShown && self.notes != self.originalNotes
}

// Shows a login's notes in its form, for LoginNotes. Until then they are not
// changed: the person has not seen them.
func (self *SidecarMailCategoryViewController) ShowLoginNotes() {
	self.do(func() {
		state := self.current()
		form := state.form
		if form == nil || self.draft == nil || self.draft.notesShown || self.notesAsks.asking() || !state.canEditLogins() {
			return
		}
		set := func(change func(form *sidecarMailLoginFormState)) {
			self.change(func(state *sidecarMailCategoryState) {
				if state.form != nil {
					next := *state.form
					change(&next)
					state.form = &next
				}
			})
		}
		entryId := form.entryId
		set(func(form *sidecarMailLoginFormState) {
			form.notesAsked = true
			form.notes = sidecarRead{}
		})
		sidecarViewAsk(self.sidecarView, &self.notesAsks, func(ctx context.Context) (*sidecarDeskSecrets, error) {
			if entryId == "" {
				return &sidecarDeskSecrets{}, nil
			}
			return self.source.readSecrets(ctx, entryId)
		}, func(secrets *sidecarDeskSecrets, err error) {
			if self.draft == nil || self.current().form == nil {
				return
			}
			if err == nil {
				self.draft.notesShown = true
				self.draft.notes = secrets.notes
				self.draft.originalNotes = secrets.notes
				func() {
					self.secretLock.Lock()
					defer self.secretLock.Unlock()
					self.loginNotes = secrets.notes
				}()
			}
			set(func(form *sidecarMailLoginFormState) {
				if err != nil {
					form.notes.fail(err, time.Time{})
				} else {
					form.notes.answer(false)
				}
			})
		})
	})
}

// The notes as they were read, once the form says they came; "" while the screen
// is hidden.
func (self *SidecarMailCategoryViewController) LoginNotes() string {
	if !self.checkMember() {
		return ""
	}
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	if !self.secretsOpen {
		return ""
	}
	return self.loginNotes
}

// Saves what is typed: only what the person changed.
func (self *SidecarMailCategoryViewController) SaveLogin() {
	self.do(func() {
		state := self.current()
		form := state.form
		if form == nil || self.draft == nil || !form.canSave(state) {
			return
		}
		self.draft.known = map[string]bool{}
		for _, site := range state.category().sites {
			self.draft.known[site.entryId] = true
		}
		draft := *self.draft
		change := &sidecarDeskLoginChange{entryId: form.entryId}
		if form.entryId == "" {
			name := strings.TrimSpace(draft.name)
			address := form.address
			change.address = &address
			change.name = &name
			change.url = &name
		}
		if draft.username != form.username {
			change.username = &draft.username
		}
		if draft.password != "" {
			change.password = &draft.password
		}
		if draft.notesShown && draft.notes != draft.originalNotes {
			change.notes = &draft.notes
		}
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			if state.form != nil {
				next := *state.form
				next.task = task
				state.form = &next
			}
		}, func(ctx context.Context) error {
			return self.source.putLogin(ctx, change)
		}, func(err error) {
			if err == nil {
				// the password typed is in the vault, and nowhere here
				self.draft = nil
			}
		})
	})
}

// Says what became of a new login whose answer did not come, once the logins were
// read again: it is there, or it can be saved again. bookAnswerCount is the
// desk's of the book that the state holds.
func (self *SidecarMailCategoryViewController) checkNewLogin(bookAnswerCount int64) {
	state := self.current()
	form := state.form
	if form == nil || self.draft == nil || form.entryId != "" || form.task.state != SidecarMailTaskUnknown || !state.current() ||
		bookAnswerCount <= self.bookAskCount || state.category() == nil || !state.vaultOpen() {
		return
	}
	task := sidecarMailTask{state: SidecarMailTaskRefused, errorId: form.task.errorId}
	for _, site := range state.category().sites {
		if !self.draft.known[site.entryId] && site.title == strings.TrimSpace(self.draft.name) && site.username == self.draft.username {
			task = sidecarMailTask{state: SidecarMailTaskDone}
			self.draft = nil
			break
		}
	}
	self.change(func(state *sidecarMailCategoryState) {
		if state.form == nil {
			return
		}
		next := *state.form
		next.task = task
		state.form = &next
	})
}

func (self *sidecarMailLoginFormState) canSave(state *sidecarMailCategoryState) bool {
	switch {
	case !self.complete || self.task.state == SidecarMailTaskDone || self.notesAsked && !self.notes.answered && !self.notes.failed:
		return false
	case self.entryId == "":
		// a new one that may have been made is not made twice: checkNewLogin
		return state.canAddLogin() && self.address == state.category().currentAddress && self.task.state != SidecarMailTaskUnknown
	}
	return state.canEditLogins() && state.login(self.entryId) != nil
}

// The form as the app draws it, nil while it is closed.
func (self *sidecarMailCategoryState) formOf() *SidecarMailLoginForm {
	form := self.form
	if form == nil {
		return nil
	}
	snapshot := &SidecarMailLoginForm{
		EntryId: form.entryId, Address: form.address, Name: form.name, Username: form.username, HasPassword: form.hasPassword,
		CanSave: form.canSave(self), Task: form.task.snapshot(),
	}
	if form.notesAsked {
		snapshot.Notes = form.notes.snapshot()
	}
	return snapshot
}

// Says that a login's site was given the category's address now: the login moves
// to it, and its username with it where that was the address before.
func (self *SidecarMailCategoryViewController) MoveLogin(entryId string) {
	self.do(func() {
		state := self.current()
		site := state.login(entryId)
		if site == nil || !state.canAddLogin() || state.category().groupOf(site) != SidecarMailLoginEarlier {
			return
		}
		address := state.category().currentAddress
		change := &sidecarDeskLoginChange{entryId: entryId, address: &address}
		if strings.EqualFold(site.username, site.address) {
			change.username = &address
		}
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			state.task = task
		}, func(ctx context.Context) error {
			return self.source.putLogin(ctx, change)
		}, nil)
	})
}

// Opens Rotate address.
func (self *SidecarMailCategoryViewController) OpenAddressRotation() {
	self.do(func() {
		category := self.manageable()
		if category == nil || category.currentAddress == "" {
			return
		}
		self.change(func(state *sidecarMailCategoryState) {
			state.addressRotation = &sidecarMailAddressRotationState{label: category.label, address: category.currentAddress}
		})
	})
}

func (self *SidecarMailCategoryViewController) CloseAddressRotation() {
	self.do(func() {
		self.change(func(state *sidecarMailCategoryState) {
			state.addressRotation = nil
		})
	})
}

// Whether the address before stops receiving now, or after 30 days.
func (self *SidecarMailCategoryViewController) SetStopNow(stopNow bool) {
	self.do(func() {
		self.change(func(state *sidecarMailCategoryState) {
			if rotation := state.addressRotation; rotation != nil && !rotation.locked() {
				next := *rotation
				next.stopNow = stopNow
				next.task = sidecarMailTask{}
				state.addressRotation = &next
			}
		})
	})
}

// Rotates the address: the person confirmed it for the category with this label,
// in the mode that shows. Asked again after an approval, or where no answer came,
// it is the same rotation.
func (self *SidecarMailCategoryViewController) RotateAddress(label string) {
	self.do(func() {
		state := self.current()
		rotation := state.addressRotation
		if rotation == nil || rotation.label != label || !rotation.canRotate(state) {
			return
		}
		address := rotation.address
		stopNow := rotation.stopNow
		var rotated *sidecarDeskRotated
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			if state.addressRotation != nil {
				next := *state.addressRotation
				next.task = task
				if task.state == SidecarMailTaskDone {
					next.rotated = rotated
				}
				state.addressRotation = &next
			}
		}, func(ctx context.Context) error {
			answer, err := self.source.rotateAddress(ctx, address, stopNow)
			if err == nil && answer == nil {
				return &sidecarMailRefusal{unknown: true}
			}
			rotated = answer
			return err
		}, nil)
	})
}

// The mode is an attempt's that may stand.
func (self *sidecarMailAddressRotationState) locked() bool {
	switch self.task.state {
	case SidecarMailTaskNone, SidecarMailTaskRefused:
		return false
	}
	return true
}

func (self *sidecarMailAddressRotationState) canRotate(state *sidecarMailCategoryState) bool {
	category := state.category()
	return state.canManage() && self.task.state != SidecarMailTaskDone && category.label == self.label
}

// Closes a rotation of an address that is not the category's any more, and says
// that one was done whose answer did not come.
func (self *SidecarMailCategoryViewController) checkRotation(category *sidecarDeskCategory) {
	rotation := self.current().addressRotation
	if rotation == nil || rotation.task.running() || rotation.task.state == SidecarMailTaskDone || category.label == rotation.label {
		return
	}
	if rotation.task.state == SidecarMailTaskNone || rotation.task.state == SidecarMailTaskRefused {
		self.change(func(state *sidecarMailCategoryState) {
			state.addressRotation = nil
		})
		return
	}
	next := *rotation
	next.task = sidecarMailTask{state: SidecarMailTaskDone}
	next.rotated = &sidecarDeskRotated{address: category.currentAddress, label: category.label, previousAddress: rotation.address}
	for _, address := range category.history {
		if strings.EqualFold(address.address, rotation.address) {
			next.rotated.endsMillis = address.endsMillis
		}
	}
	self.change(func(state *sidecarMailCategoryState) {
		state.addressRotation = &next
	})
}

func (self *sidecarMailCategoryState) addressRotationOf() *SidecarMailAddressRotation {
	rotation := self.addressRotation
	if rotation == nil {
		return nil
	}
	snapshot := &SidecarMailAddressRotation{
		CanRotate: rotation.canRotate(self), ModeLocked: rotation.locked(), StopNow: rotation.stopNow, Task: rotation.task.snapshot(),
		PreviousAddress: rotation.address,
	}
	if rotated := rotation.rotated; rotated != nil {
		snapshot.Address = rotated.address
		snapshot.EndsMillis = rotated.endsMillis
	}
	return snapshot
}

// Opens Rotate password for a login, and draws one.
func (self *SidecarMailCategoryViewController) OpenPasswordRotation(entryId string) {
	self.do(func() {
		state := self.current()
		site := state.login(entryId)
		if !self.showing || site == nil || !site.hasPassword || !state.canEditLogins() ||
			state.category().groupOf(site) == SidecarMailLoginArchived {
			return
		}
		self.hide()
		self.attempt = &sidecarMailPasswordAttempt{entryId: entryId}
		self.change(func(state *sidecarMailCategoryState) {
			state.passwordRotation = &sidecarMailPasswordRotationState{
				entryId: entryId,
				rules:   sidecarDeskPasswordRules{length: self.settings.PasswordLength, capital: true, digits: true, symbols: true},
			}
		})
		self.draw()
	})
}

// Closes Rotate password. A password that was not set is gone.
func (self *SidecarMailCategoryViewController) ClosePasswordRotation() {
	self.do(self.closePasswordRotation)
}

func (self *SidecarMailCategoryViewController) closePasswordRotation() {
	self.drawAsks.drop()
	self.attempt = nil
	self.showAttempt()
	self.change(func(state *sidecarMailCategoryState) {
		state.passwordRotation = nil
	})
}

// Draws another password.
func (self *SidecarMailCategoryViewController) RedrawPassword() {
	self.do(self.draw)
}

// What the next password is drawn from, beside small letters. It draws one.
func (self *SidecarMailCategoryViewController) SetPasswordRules(length int, capital bool, digits bool, symbols bool) {
	rules := sidecarDeskPasswordRules{
		length:  min(max(length, self.settings.PasswordLengthMin), self.settings.PasswordLengthMax),
		capital: capital, digits: digits, symbols: symbols,
	}
	self.do(func() {
		if self.attempt == nil || self.attempt.asked {
			return
		}
		self.changePasswordRotation(func(rotation *sidecarMailPasswordRotationState) {
			rotation.rules = rules
		})
		self.draw()
	})
}

func (self *SidecarMailCategoryViewController) changePasswordRotation(change func(rotation *sidecarMailPasswordRotationState)) {
	self.change(func(state *sidecarMailCategoryState) {
		if state.passwordRotation != nil {
			next := *state.passwordRotation
			change(&next)
			state.passwordRotation = &next
		}
	})
}

// Draws a password, unless the one drawn may be in the vault.
func (self *SidecarMailCategoryViewController) draw() {
	rotation := self.current().passwordRotation
	if rotation == nil || self.attempt == nil || self.attempt.asked {
		return
	}
	rules := rotation.rules
	self.attempt.password = ""
	self.showAttempt()
	self.changePasswordRotation(func(rotation *sidecarMailPasswordRotationState) {
		rotation.drawn = sidecarRead{}
		rotation.task = sidecarMailTask{}
	})
	sidecarViewAsk(self.sidecarView, &self.drawAsks, func(ctx context.Context) (string, error) {
		return self.source.drawPassword(ctx, &rules)
	}, func(password string, err error) {
		if self.attempt == nil {
			return
		}
		if err == nil && password == "" {
			err = &sidecarReadError{}
		}
		if err == nil {
			self.drawNumber += 1
			self.attempt.password = password
			self.showAttempt()
		}
		number := self.drawNumber
		self.changePasswordRotation(func(rotation *sidecarMailPasswordRotationState) {
			if err != nil {
				rotation.drawn.fail(err, time.Time{})
				return
			}
			rotation.drawn.answer(false)
			rotation.drawNumber = number
		})
	})
}

// Gives NewPassword the password of the attempt that is open, "" for none.
func (self *SidecarMailCategoryViewController) showAttempt() {
	password := ""
	if self.attempt != nil {
		password = self.attempt.password
	}
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	self.newPassword = password
}

// The password drawn, "" for none and while the screen is hidden. Keep it masked
// until the person asks to see it. Copy it only once it is set, as sensitive: one
// that is not is gone with the screen.
func (self *SidecarMailCategoryViewController) NewPassword() string {
	if !self.checkMember() {
		return ""
	}
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	if !self.secretsOpen {
		return ""
	}
	return self.newPassword
}

// Sets the password drawn. The one before goes to the end of the login's notes
// after oldPasswordNote, the app's words for it with today's date, and to the
// login's history. Asked again, where no answer came or an approval was needed,
// it sets the same password.
func (self *SidecarMailCategoryViewController) RotatePassword(oldPasswordNote string) {
	note := strings.TrimSpace(sidecarMailLine(oldPasswordNote))
	self.do(func() {
		state := self.current()
		rotation := state.passwordRotation
		if rotation == nil || self.attempt == nil || !rotation.canRotate(state) || note == "" {
			return
		}
		self.attempt.asked = true
		attempt := *self.attempt
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			if state.passwordRotation != nil {
				next := *state.passwordRotation
				next.task = task
				state.passwordRotation = &next
			}
		}, func(ctx context.Context) error {
			return self.setPassword(ctx, &attempt, note)
		}, func(err error) {
			if self.attempt == nil || self.attempt.password != attempt.password {
				return
			}
			switch sidecarMailTaskOf(err).state {
			case SidecarMailTaskRefused:
				// it is in no vault, so another can be drawn
				self.attempt.asked = false
				self.attempt.uncertain = false
			case SidecarMailTaskUnknown:
				self.attempt.uncertain = true
			}
		})
	})
}

func (self *SidecarMailCategoryViewController) setPassword(ctx context.Context, attempt *sidecarMailPasswordAttempt, note string) error {
	secrets, err := self.source.readSecrets(ctx, attempt.entryId)
	switch {
	case err != nil:
		// nothing was changed now, but maybe before
		return &sidecarMailRefusal{code: sidecarMailErrorIdOf(err), unknown: attempt.uncertain}
	case secrets.password == attempt.password:
		// an attempt before this one was made
		return nil
	case !secrets.live || secrets.password == "":
		return &sidecarMailRefusal{code: SidecarMailErrorLogin}
	}
	notes := secrets.notes
	if notes != "" && !strings.HasSuffix(notes, "\n") {
		notes += "\n"
	}
	notes += note + " " + secrets.password
	err = self.source.putLogin(ctx, &sidecarDeskLoginChange{entryId: attempt.entryId, password: &attempt.password, notes: &notes})
	if sidecarMailTaskOf(err).state != SidecarMailTaskUnknown {
		return err
	}
	// the vault says which of the two it holds
	if secrets, readErr := self.source.readSecrets(ctx, attempt.entryId); readErr == nil && secrets.password == attempt.password {
		return nil
	}
	return err
}

// The login that was to be changed is not there any more, or was burned.
const SidecarMailErrorLogin = "login_unavailable"

func (self *sidecarMailPasswordRotationState) canRotate(state *sidecarMailCategoryState) bool {
	return state.canEditLogins() && self.drawn.answered && self.task.state != SidecarMailTaskDone && state.login(self.entryId) != nil
}

func (self *sidecarMailCategoryState) passwordRotationOf() *SidecarMailPasswordRotation {
	rotation := self.passwordRotation
	if rotation == nil {
		return nil
	}
	snapshot := &SidecarMailPasswordRotation{
		EntryId: rotation.entryId, Drawn: rotation.drawn.snapshot(), DrawNumber: rotation.drawNumber,
		Length: rotation.rules.length, Capital: rotation.rules.capital, Digits: rotation.rules.digits, Symbols: rotation.rules.symbols,
		CanRotate: rotation.canRotate(self), Task: rotation.task.snapshot(),
	}
	switch rotation.task.state {
	case SidecarMailTaskNone, SidecarMailTaskRefused:
		snapshot.CanDraw = true
	}
	if site := self.login(rotation.entryId); site != nil {
		snapshot.Name = site.name()
	}
	return snapshot
}
