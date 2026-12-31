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
	return self.canChangeLogins() && self.book.secretsBlocked == ""
}

// What no secret of a login is part of can be changed also where none may show: its address and its username.
func (self *sidecarMailCategoryState) canChangeLogins() bool {
	return self.category() != nil && self.current() && !self.busy() && self.vaultOpen()
}

// A new login is for the category's address now, or, among the logins with no
// category, for none.
func (self *sidecarMailCategoryState) canAddLogin() bool {
	return self.canEditLogins() && (self.label == sidecarMailLoginsKey || self.canManage() && self.category().currentAddress != "")
}

// Opens the form of a login, or of a new one with "".
func (self *SidecarMailCategoryViewController) OpenLoginForm(entryId string) {
	entryId = idTextOf(entryId)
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
		self.closeReveal()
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
	if self.attempt == nil {
		// one drawn for this form, where no rotation has another
		self.drawAsks.drop()
		self.holdPassword("")
	}
	if unlock := self.current().unlock; unlock != nil && unlock.form {
		self.setUnlock(nil)
	}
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
	self.do(self.showLoginNotes)
}

func (self *SidecarMailCategoryViewController) showLoginNotes() {
	state := self.current()
	form := state.form
	if form == nil || self.draft == nil || self.draft.notesShown || self.notesAsks.asking() || !state.canEditLogins() ||
		form.entryId != "" && !self.takeUnlock(form.entryId, SidecarMailSecretNotes, true) {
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
	sidecarViewAskOnce(self.sidecarView, &self.notesAsks, func(ctx context.Context) (*sidecarDeskSecret, error) {
		if entryId == "" {
			return &sidecarDeskSecret{}, nil
		}
		return self.source.readSecret(ctx, entryId, SidecarMailSecretNotes)
	}, func(notes *sidecarDeskSecret, err error) {
		if self.draft == nil || self.current().form == nil {
			return
		}
		if err == nil {
			self.draft.notesShown = true
			self.draft.notes = notes.text
			self.draft.originalNotes = notes.text
			func() {
				self.secretLock.Lock()
				defer self.secretLock.Unlock()
				self.loginNotes = notes.text
			}()
		}
		set(func(form *sidecarMailLoginFormState) {
			switch {
			case err == nil:
				form.notes.answer(false)
			case SidecarUnlockKindOf(sidecarMailErrorIdOf(err)) == SidecarUnlockKindQuiet:
				// as before it was asked for
				form.notesAsked = false
			default:
				form.notes.fail(err, time.Time{})
			}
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
			if address := form.address; address != "" {
				change.address = &address
			}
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
// to it, and its username with it where that was the address before. ur.io's page says so too: neither is a secret.
func (self *SidecarMailCategoryViewController) MoveLogin(entryId string) {
	entryId = idTextOf(entryId)
	self.do(func() {
		state := self.current()
		site := state.login(entryId)
		if site == nil || !state.canChangeLogins() || !state.canManage() || state.category().groupOf(site) != SidecarMailLoginEarlier {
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
		before := rotation.task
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
			answer, err := self.source.rotateAddress(before.pressed(ctx), address, stopNow)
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
	entryId = idTextOf(entryId)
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
	self.holdPassword("")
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
		if !self.canDraw() {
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

func (self *SidecarMailCategoryViewController) canDraw() bool {
	rotation := self.current().passwordRotation
	return self.attempt != nil && rotation != nil && rotation.canDraw()
}

// Draws a password, unless the one drawn may be in the vault.
func (self *SidecarMailCategoryViewController) draw() {
	if !self.canDraw() {
		return
	}
	rules := self.current().passwordRotation.rules
	self.attempt.uncertain = false
	self.holdPassword("")
	self.changePasswordRotation(func(rotation *sidecarMailPasswordRotationState) {
		rotation.forgotten = false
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
			self.holdPassword(password)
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

// Gives NewPassword the password drawn, "" for none.
func (self *SidecarMailCategoryViewController) holdPassword(password string) {
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	self.newPassword = password
}

// The password drawn, "" for none and while the screen is hidden. Show it: the
// person gives it to the site before it is set here (DESIGN-UI.md UI-90). Copy it
// as sensitive.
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
	// the one that shows as it is pressed: a screen that hides at once takes it
	password := self.NewPassword()
	self.do(func() {
		state := self.current()
		rotation := state.passwordRotation
		if rotation == nil || self.attempt == nil || !rotation.canRotate(state) || note == "" || password == "" || !self.holds(password) {
			return
		}
		attempt := self.attempt
		uncertain := attempt.uncertain
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			if state.passwordRotation != nil {
				next := *state.passwordRotation
				next.task = task
				state.passwordRotation = &next
			}
		}, func(ctx context.Context) error {
			err := self.source.rotatePassword(ctx, attempt.entryId, password, note)
			if uncertain && sidecarMailTaskOf(err).state == SidecarMailTaskRefused {
				// this one was not made, and the one before still may have been
				return &sidecarMailRefusal{code: sidecarMailErrorIdOf(err), unknown: true}
			}
			return err
		}, func(err error) {
			switch sidecarMailTaskOf(err).state {
			case SidecarMailTaskRefused:
				// it is in no vault, so another can be drawn
				attempt.uncertain = false
			case SidecarMailTaskUnknown:
				attempt.uncertain = true
			}
		})
	})
}

// A login's secrets, for a password that is set.
type sidecarDeskSecrets struct {
	password string
	notes    string
	live     bool
}

// See rotatePassword of sidecarMailCategorySource, over a vault that reads a login
// and writes it.
func sidecarMailRotatePassword(
	ctx context.Context,
	entryId string,
	password string,
	note string,
	read func(ctx context.Context, entryId string) (*sidecarDeskSecrets, error),
	put func(ctx context.Context, change *sidecarDeskLoginChange) error,
) error {
	secrets, err := read(ctx, entryId)
	switch {
	case err != nil:
		// nothing was changed
		return &sidecarMailRefusal{code: sidecarMailErrorIdOf(err), cause: err}
	case secrets.password == password:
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
	err = put(ctx, &sidecarDeskLoginChange{entryId: entryId, password: &password, notes: &notes})
	if sidecarMailTaskOf(err).state != SidecarMailTaskUnknown {
		return err
	}
	// the vault says which of the two it holds
	if secrets, readErr := read(ctx, entryId); readErr == nil && secrets.password == password {
		return nil
	}
	return err
}

// Whether the password is the one drawn, or none is held any more.
func (self *SidecarMailCategoryViewController) holds(password string) bool {
	self.secretLock.Lock()
	defer self.secretLock.Unlock()
	return self.newPassword == "" || self.newPassword == password
}

// The login that was to be changed is not there any more, or was burned.
const SidecarMailErrorLogin = "login_unavailable"

func (self *sidecarMailPasswordRotationState) canRotate(state *sidecarMailCategoryState) bool {
	return state.canEditLogins() && self.drawn.answered && !self.forgotten && self.task.state != SidecarMailTaskDone && state.login(self.entryId) != nil
}

// Not while the one drawn may be in the login, and is here to be asked for again.
// One that is not here is no reason to wait: the login keeps the one it has among
// the ones before, whichever that is.
func (self *sidecarMailPasswordRotationState) canDraw() bool {
	switch self.task.state {
	case SidecarMailTaskNone, SidecarMailTaskRefused:
		return true
	case SidecarMailTaskUnknown:
		return self.forgotten
	}
	return false
}

func (self *sidecarMailCategoryState) passwordRotationOf() *SidecarMailPasswordRotation {
	rotation := self.passwordRotation
	if rotation == nil {
		return nil
	}
	snapshot := &SidecarMailPasswordRotation{
		EntryId: rotation.entryId, Drawn: rotation.drawn.snapshot(), HasPassword: rotation.drawn.answered && !rotation.forgotten, DrawNumber: rotation.drawNumber,
		Length: rotation.rules.length, Capital: rotation.rules.capital, Digits: rotation.rules.digits, Symbols: rotation.rules.symbols,
		CanDraw: rotation.canDraw(), CanRotate: rotation.canRotate(self), Task: rotation.task.snapshot(),
	}
	if site := self.login(rotation.entryId); site != nil {
		snapshot.Name = site.name()
	}
	return snapshot
}
