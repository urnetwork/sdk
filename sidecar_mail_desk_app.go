//go:build !ios_extension && !js

package sdk

// sidecar_mail_desk_app.go -- what the mail screens ask of the app around this
// Sidecar's mail: its store on the device, its Team, and a request that leaves for
// a list's own server. The page's Worker has none of them
// (sidecar_mail_desk_page_js.go).

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// What the codes of an Unsubscribe's own refusals begin with.
const sidecarMailUnsubscribeCodePrefix = "MAIL_UNSUBSCRIBE_"

// The device has the mail tools and settings, and the blocking of senders.
const sidecarMailHasTools = true

// The person's own device shows what a login holds
// (SidecarMailCategorySnapshot.SecretsBlocked).
const sidecarMailSecretsBlocked = ""

// A device asks a list's own server to stop its mail.
const sidecarMailUnsubscribes = true

// The most pages of the Team's people read for their names: 4, the server's
// thousand to a page.
const sidecarMailTeamPageCount = 4

// Who a view's member is and the store their sign-in is kept in, nil for none.
type sidecarMailStored interface {
	stored() (store *LocalState, networkId string, memberId string)
}

// The backend that finishes memberId's send or address on approval: the device's own core, or `ur daemon`, which holds
// an action only for the member its app names. Nil where neither does.
func sidecarMailCompletionOf(backend sidecarMailBackend, memberId sidecar.Id) sidecarMailCompletionBackend {
	if own, ok := backend.(sidecarMailCompletionBackend); ok {
		return own
	}
	if remote, ok := backend.(*sidecarMailRemoteBackend); ok {
		return remote.completionFor(memberId)
	}
	return nil
}

// Whether memberId's send or address on backend finishes once it is approved. A screen offers the choice only then, so
// not on a daemon from before the methods, or on another member's.
func sidecarMailCompletesOnApproval(ctx context.Context, backend sidecarMailBackend, memberId sidecar.Id) (bool, error) {
	if remote, ok := backend.(*sidecarMailRemoteBackend); ok {
		return remote.completesOnApproval(ctx, memberId)
	}
	_, completes := backend.(sidecarMailCompletionBackend)
	return completes, nil
}

// What finishes this view's member's send or address once it is approved, nil where nothing here does.
func (self *sidecarMailOwnerSource) completion(mail *SidecarMail) sidecarMailCompletionBackend {
	return sidecarMailCompletionOf(mail.backend, self.memberId())
}

// The member this view is signed in as, zero where it knows none.
func (self *sidecarMailOwnerSource) memberId() sidecar.Id {
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return sidecar.Id{}
	}
	_, _, text := member.stored()
	memberId, err := sidecar.ParseId(text)
	if err != nil {
		return sidecar.Id{}
	}
	return memberId
}

// See sidecarMailDeskSource. A device finishes what a person approves where it
// or its daemon holds the action, and offers that where it can keep the choice.
func (self *sidecarMailOwnerSource) readSendWhenApproved(ctx context.Context) (*sidecarDeskSendChoice, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, err
	}
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return &sidecarDeskSendChoice{}, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	if completes, err := sidecarMailCompletesOnApproval(callCtx, mail.backend, self.memberId()); err != nil || !completes {
		return &sidecarDeskSendChoice{}, err
	}
	store, networkId, memberId := member.stored()
	if store == nil {
		return &sidecarDeskSendChoice{}, nil
	}
	return &sidecarDeskSendChoice{offered: true, on: store.getSendWhenApproved(networkId, memberId)}, nil
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) setSendWhenApproved(ctx context.Context, on bool) error {
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return errSidecarViewLeft
	}
	store, networkId, memberId := member.stored()
	if store == nil {
		return errSidecarViewLeft
	}
	return store.setSendWhenApproved(networkId, memberId, on)
}

// See sidecarMailDeskSource: the person's tap, which the daemon takes confirmed.
func (self *sidecarMailOwnerSource) unsubscribe(ctx context.Context, id string) (string, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	mail, err := self.mail(ctx)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	backend, err := mail.readBackend()
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	unsubscriber, ok := backend.(sidecarMailUnsubscribeBackend)
	if !ok {
		return "", sidecarMailRefusalOf(errSidecarMailNotLanded("unsubscribe from a list"))
	}
	result, err := unsubscriber.unsubscribe(callCtx, ref)
	if err != nil {
		refusal := sidecarMailRefusalOf(err)
		if code := sidecarMailUnsubscribeCodeOf(err); strings.HasPrefix(code, sidecarMailUnsubscribeCodePrefix) {
			refusal = &sidecarMailRefusal{code: code}
		}
		return "", refusal
	}
	if result == nil {
		return "", &sidecarMailRefusal{code: sidecarMailCodeUnsubscribeUncertain, unknown: true}
	}
	switch result.State {
	case sidecar.MailUnsubscribeStateSent:
		return SidecarMailUnsubscribeSent, nil
	case sidecar.MailUnsubscribeStateQueued:
		return SidecarMailUnsubscribeQueued, nil
	case sidecar.MailUnsubscribeStateRefused:
		return SidecarMailUnsubscribeRefused, nil
	}
	// a state this app does not know is no claim that it went out
	return "", &sidecarMailRefusal{code: sidecarMailCodeUnsubscribeUncertain, unknown: true}
}

// See sidecarMailPeopleSource: with no Team standing the person is alone, as far
// as this device can tell.
func (self *sidecarMailOwnerSource) readTeam(ctx context.Context, memberIds []string) (*sidecarDeskTeam, error) {
	if self.api == nil {
		return nil, &sidecarReadError{id: sidecarTeamCodeCredential}
	}
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	if credential.networkId == nil {
		return nil, &sidecarReadError{id: sidecarTeamCodeCredential}
	}
	if credential.memberId == nil {
		return &sidecarDeskTeam{standing: self.owner.GetDirectory() != nil}, nil
	}
	team := &sidecarDeskTeam{memberId: credential.memberId.String(), standing: true, names: map[string]string{}}
	after := ""
	for range sidecarMailTeamPageCount {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		request := map[string]string{}
		if after != "" {
			request["after"] = after
		}
		requestJson, err := json.Marshal(request)
		if err != nil {
			return nil, err
		}
		answerJson, err := self.owner.Team().MembersForMemberWithApi(self.api, team.memberId, string(requestJson))
		if err != nil {
			return nil, err
		}
		page := &sidecarTeamMembersAnswer{}
		if err := json.Unmarshal([]byte(answerJson), page); err != nil {
			return nil, err
		}
		if !page.Ok {
			switch page.Code {
			case sidecarTeamCodeClosed, sidecarTeamCodeCredential, sidecarTeamCodeRole, sidecarTeamCodeSessionChanged,
				sidecarTeamCodeSignedOut, sidecarTeamCodeWrongMember, sidecarTeamCodeWrongNetwork:
				// the person is not that member now, so nothing of the Team is theirs
				return nil, &sidecarReadError{id: page.Code}
			}
			// the names are missing, and who may be chosen is known
			return team, nil
		}
		last := ""
		for _, member := range page.Members {
			if member == nil || member.MemberId == nil {
				continue
			}
			last = member.MemberId.String()
			if _, found := slices.BinarySearch(memberIds, last); found && member.Email != "" {
				team.names[last] = member.Email
			}
			if last == team.memberId {
				team.canInvite = member.Role == "owner" || member.Role == "admin"
			}
		}
		if !page.More || last == "" || last == after {
			break
		}
		after = last
	}
	return team, nil
}

// See sidecarBurnerHomeSource: the name of the person signed in to the api.
func (self *sidecarMailOwnerSource) readProfileName(ctx context.Context) (string, error) {
	if self.api == nil {
		return "", nil
	}
	type answer struct {
		name string
		err  error
	}
	answers := make(chan answer, 1)
	self.api.GetNetworkUser(connect.NewApiCallback(func(result *GetNetworkUserResult, err error) {
		read := answer{err: err}
		if err == nil && result != nil && result.NetworkUser != nil {
			read.name = result.NetworkUser.UserName
		}
		select {
		case answers <- read:
		default:
		}
	}))
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case read := <-answers:
		return read.name, read.err
	}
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
