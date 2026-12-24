//go:build !ios_extension && !js

package sdk

// sidecar_mail_category_core.go -- what a category's screens read and change of
// this Sidecar's mail (sidecar_mail_category_view_controller.go,
// sidecar_mail_new_category_view_controller.go), through the same source as the
// other mail screens (sidecar_mail_desk_core.go).

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// One category (sidecar_mail_category_view_controller.go) of the member signed in
// to api. Close it with the screen.
func (self *Sidecar) OpenMailCategoryViewController(api *Api) *SidecarMailCategoryViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailCategoryViewController(self.ctx, source, desk, defaultSidecarMailCategorySettings())
}

// New category (sidecar_mail_new_category_view_controller.go) for the member
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenNewCategoryViewController(api *Api) *SidecarNewCategoryViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarNewCategoryViewController(self.ctx, source, desk, defaultSidecarNewCategorySettings())
}

// See sidecarMailCategorySource.
//
// ur daemon asks the person itself (sidecar_mail_secret.go). An app that holds
// the vault asks them.
func (self *sidecarMailOwnerSource) unlocksItself() bool {
	self.owner.stateLock.Lock()
	defer self.owner.stateLock.Unlock()
	return self.owner.remote != nil
}

// The vault that ur daemon holds and who is signed in to this app, on a computer
// whose app is attached to one.
func (self *sidecarMailOwnerSource) daemonVault(mail *SidecarMail) (vault sidecarMailSecretBackend, person sidecarViewPerson, ok bool) {
	vault, ok = mail.backend.(sidecarMailSecretBackend)
	if signedIn, known := self.sidecarViewMember.(*sidecarViewSignedIn); known {
		person = signedIn.person
	}
	return vault, person, ok
}

// How far back a login's code is looked for, as on the home.
const sidecarMailLoginCodeTimeout = 10 * time.Minute

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) readSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error) {
	if self.unlocksItself() {
		return self.askSecret(ctx, entryId, secret)
	}
	if secret == SidecarMailSecretCode {
		return self.readLoginCode(ctx, entryId)
	}
	secrets, err := self.readSecrets(ctx, entryId)
	if err != nil {
		return nil, err
	}
	switch secret {
	case SidecarMailSecretPassword:
		return &sidecarDeskSecret{text: secrets.password}, nil
	case SidecarMailSecretNotes:
		return &sidecarDeskSecret{text: secrets.notes}, nil
	}
	return nil, errSidecarMailReadEmpty
}

// The code that a login makes now, "" for none.
func (self *sidecarMailOwnerSource) readLoginCode(ctx context.Context, entryId string) (*sidecarDeskSecret, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskSecret, error) {
		now := time.Now()
		codes, err := mail.backend.oneTimeCodes(ctx, now.Add(-sidecarMailLoginCodeTimeout))
		if err != nil {
			return nil, err
		}
		for _, code := range codes {
			if code.Source == sidecarOneTimeCodeSourceVault && code.EntryId != nil && code.EntryId.String() == entryId &&
				now.UnixMilli() < code.ExpiresMillis {
				return &sidecarDeskSecret{text: code.Code, expiresMillis: code.ExpiresMillis}, nil
			}
		}
		return &sidecarDeskSecret{}, nil
	})
}

// Asks ur daemon for one secret, for as long as the person takes to unlock it.
func (self *sidecarMailOwnerSource) askSecret(ctx context.Context, entryId string, secret string) (*sidecarDeskSecret, error) {
	shown, err := func() (*sidecarDeskSecret, error) {
		id, err := sidecar.ParseId(entryId)
		if err != nil {
			return nil, err
		}
		mail, err := self.mail(ctx)
		if err != nil {
			return nil, err
		}
		vault, person, ok := self.daemonVault(mail)
		if !ok {
			return nil, errSidecarMailUnavailable
		}
		return vault.revealSecret(ctx, person, id, secret)
	}()
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	return shown, nil
}

// The secrets of a vault that the app holds: ur daemon answers none this way.
func (self *sidecarMailOwnerSource) readSecrets(ctx context.Context, entryId string) (*sidecarDeskSecrets, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskSecrets, error) {
		id, err := sidecar.ParseId(entryId)
		if err != nil {
			return nil, err
		}
		entry, err := mail.backend.vaultEntry(ctx, id)
		if err != nil {
			return nil, err
		}
		if entry == nil || entry.EntryId == nil || sidecar.Id(entry.EntryId.id) != id {
			// another entry's secrets are not shown for this one
			return nil, errSidecarMailReadEmpty
		}
		return &sidecarDeskSecrets{
			password: entry.Password, notes: entry.Notes, live: entry.State != sidecarDeskCategoryBurned,
		}, nil
	})
}

// See sidecarMailCategorySource. The core writes the note and the history with it,
// so nothing that the login held comes here.
func (self *sidecarMailOwnerSource) rotatePassword(ctx context.Context, entryId string, password string, note string) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		id, err := sidecar.ParseId(entryId)
		if err != nil {
			return false, err
		}
		if vault, person, ok := self.daemonVault(mail); ok {
			err = vault.rotatePassword(ctx, person, id, password, note)
		} else if backend, local := mail.backend.(*sidecarMailCoreBackend); local && backend != nil && backend.client != nil {
			err = backend.client.RotatePassword(ctx, id, password, note)
		} else {
			err = errSidecarMailUnavailable
		}
		if sidecarMailLoginGone(err) {
			return false, &sidecarReadError{id: SidecarMailErrorLogin}
		}
		return err == nil, err
	})
	return err
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) readUses(ctx context.Context, entryId string) ([]*SidecarMailUse, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*SidecarMailUse, error) {
		id, err := sidecar.ParseId(entryId)
		if err != nil {
			return nil, err
		}
		usedAts, err := mail.backend.usedAt(ctx, id)
		if err != nil {
			return nil, err
		}
		uses := []*SidecarMailUse{}
		for _, usedAt := range usedAts {
			uses = append(uses, &SidecarMailUse{
				Domain: sidecarMailLine(usedAt.RegistrableDomain), FirstMillis: usedAt.FirstMillis, LastMillis: usedAt.LastMillis,
			})
		}
		return uses, nil
	})
}

// See sidecarMailCategorySource: the core that holds the vault draws it.
func (self *sidecarMailOwnerSource) drawPassword(ctx context.Context, rules *sidecarDeskPasswordRules) (string, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		classes := []string{"lowercase"}
		if rules.capital {
			classes = append(classes, "uppercase")
		}
		if rules.digits {
			classes = append(classes, "digits")
		}
		if rules.symbols {
			classes = append(classes, "symbols")
		}
		if vault, person, ok := self.daemonVault(mail); ok {
			return vault.generatePassword(ctx, person, rules.length, classes)
		}
		backend, local := mail.backend.(*sidecarMailCoreBackend)
		if !local || backend == nil || backend.client == nil {
			return "", &sidecarReadError{state: SidecarReadUnavailable, id: sidecarMailCodeUnavailable}
		}
		return backend.client.GenerateBookPassword(ctx, rules.length, classes)
	})
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) setCategoryPaused(ctx context.Context, address string, paused bool) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		return true, mail.backend.pauseBurner(ctx, address, paused)
	})
	return err
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) burnCategory(ctx context.Context, address string) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		return true, mail.backend.burn(ctx, address)
	})
	return err
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) rotateAddress(ctx context.Context, address string, stopNow bool) (*sidecarDeskRotated, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskRotated, error) {
		backend, ok := mail.backend.(sidecarMailRotateBackend)
		if !ok {
			return nil, errSidecarMailNotLanded("rotate a category's address")
		}
		rotated, err := backend.rotateBurner(ctx, address, stopNow)
		if err != nil {
			return nil, err
		}
		if rotated == nil {
			return nil, errSidecarMailReadEmpty
		}
		return &sidecarDeskRotated{
			address: rotated.address, label: rotated.label, previousAddress: rotated.previousAddress, endsMillis: rotated.endsMillis,
		}, nil
	})
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) putLogin(ctx context.Context, change *sidecarDeskLoginChange) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		update := &sidecar.MailVaultEntryUpdate{
			Address: change.address, Title: change.name, Username: change.username, Password: change.password, Notes: change.notes,
		}
		if change.entryId != "" {
			id, err := sidecar.ParseId(change.entryId)
			if err != nil {
				return false, err
			}
			update.EntryId = id
		}
		if change.url != nil {
			update.Urls = &[]string{*change.url}
		}
		_, err := mail.backend.updateVaultEntry(ctx, update)
		return err == nil, err
	})
	return err
}

// See sidecarNewCategorySource.
func (self *sidecarMailOwnerSource) createCategory(ctx context.Context, site string) (*sidecarDeskCreated, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskCreated, error) {
		created, err := mail.backend.createBurner(ctx, site)
		if err != nil {
			return nil, err
		}
		if created == nil {
			return nil, errSidecarMailReadEmpty
		}
		own := &sidecarDeskCreated{address: created.address, label: created.label, loginMissing: created.noVaultEntry}
		if created.entryId != nil {
			own.entryId = created.entryId.String()
		}
		return own, nil
	})
}
