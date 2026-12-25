//go:build !ios_extension && !js

package sdk

// sidecar_mail_secret.go -- a login's secrets on a computer where ur daemon
// holds the vault (DESIGN-UI.md B6 and B7; sidecar's DESIGN.md §15.8, owner
// decision 1102). ur asks the person for the computer's unlock itself and
// answers one field of one login in the call that waits. The app says nothing of
// an unlock, and keeps what it gets no longer than its screen shows it.
//
// What the daemon refuses comes as a SidecarUnlock* id
// (sidecar_mail_unlock.go).

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as the root's mail_secret_wire.go names them.
const (
	sidecarControlMethodMailSecretReveal     = "mail.secret.reveal"
	sidecarControlMethodMailPasswordGenerate = "mail.password.generate"
	sidecarControlMethodMailPasswordRotate   = "mail.password.rotate"
)

// The longest a reveal waits: the daemon's own 2 minutes for the person, and
// what comes before and after the prompt.
const sidecarMailRevealTimeout = 150 * time.Second

// A backend whose vault another program holds, which asks for the unlock itself.
// person is who is signed in to the app, whose daemon it must be.
type sidecarMailSecretBackend interface {
	revealSecret(ctx context.Context, person sidecarViewPerson, entryId sidecar.Id, secret string) (*sidecarDeskSecret, error)
	generatePassword(ctx context.Context, person sidecarViewPerson, length int, classes []string) (string, error)
	// The same password asked for again is done. Without an answer the error is errSidecarMailReadEmpty.
	rotatePassword(ctx context.Context, person sidecarViewPerson, entryId sidecar.Id, password string, note string) error
}

// Whose the daemon is, as each of its methods here takes it: refused unless all
// four are its own.
type sidecarControlMailScope struct {
	Network    string     `json:"network"`
	SidecarId  sidecar.Id `json:"sidecar_id"`
	Generation int64      `json:"generation"`
	MemberId   sidecar.Id `json:"member_id"`
}

type sidecarControlMailSecretRevealParams struct {
	sidecarControlMailScope
	EntryId sidecar.Id `json:"entry_id"`
	Field   string     `json:"field"`
}

type sidecarControlMailPasswordGenerateParams struct {
	sidecarControlMailScope
	Length  int      `json:"length"`
	Classes []string `json:"classes"`
}

type sidecarControlMailPasswordRotateParams struct {
	sidecarControlMailScope
	EntryId  sidecar.Id `json:"entry_id"`
	Password string     `json:"password"`
	Note     string     `json:"note"`
}

type sidecarControlMailSecretReply struct {
	Value   []byte `json:"value,omitempty"`
	UntilMs int64  `json:"until_ms,omitempty"`
	sidecarControlUnlockRefusal
}

// Why the daemon gave nothing, in the replies of all its methods for a login's
// secret: "" where it did.
type sidecarControlUnlockRefusal struct {
	Refused string `json:"refused,omitempty"`
	// of keys_lost alone
	LostNetworkId *sidecar.Id `json:"lost_network_id,omitempty"`
}

// A network whose keys are lost on this computer.
type SidecarLostNetwork struct {
	NetworkId *Id
	// the name of the network signed in to the app; "" for another one, whose name
	// is sealed with the keys that are lost
	Name string
}

// The network that keeps this computer from unlocking for a login, for the last
// UNLOCK_KEYS_LOST or UNLOCK_KEYS_LOST_OTHER, to the person signed in to api; nil
// before one, and where the app holds the vault itself.
func (self *SidecarMail) LostNetwork(api *Api) *SidecarLostNetwork {
	remote, ok := self.backend.(*sidecarMailRemoteBackend)
	if !ok {
		return nil
	}
	networkId := func() *sidecar.Id {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.lostNetworkId
	}()
	if networkId == nil {
		return nil
	}
	lost := &SidecarLostNetwork{NetworkId: newId(*networkId)}
	if api == nil {
		return lost
	}
	signedIn := api.signedIn()
	if person, ok := signedIn.person(); ok && person.networkId == *networkId {
		claims, _ := unverifiedCredentialClaims(signedIn.byJwt)
		name, _ := claims["network_name"].(string)
		if lost.Name = sidecarViewLine(name); lost.Name == "" {
			lost.Name = networkId.String()
		}
	}
	return lost
}

// The app's words for what it shows, as the daemon names them.
var sidecarControlMailSecretFields = map[string]string{
	SidecarMailSecretPassword: "password",
	SidecarMailSecretCode:     "code",
	SidecarMailSecretNotes:    "notes",
}

// The daemon's reasons (the root's PersonUnlockReason) as the screens know them.
var sidecarUnlockIds = map[string]string{
	"declined":      SidecarUnlockDeclined,
	"timed_out":     SidecarUnlockTimedOut,
	"ended":         SidecarUnlockEnded,
	"other_asked":   SidecarUnlockOtherAsked,
	"still_open":    SidecarUnlockStillOpen,
	"too_many":      SidecarUnlockTooMany,
	"changed":       SidecarUnlockChanged,
	"no_display":    SidecarUnlockNoDisplay,
	"no_agent":      SidecarUnlockNoAgent,
	"not_set_up":    SidecarUnlockNotSetUp,
	"not_installed": SidecarUnlockNotInstalled,
	"never_asks":    SidecarUnlockNeverAsks,
	"unsupported":   SidecarUnlockUnsupported,
	"failed":        SidecarUnlockFailed,
	"keys_lost":     SidecarUnlockKeysLost,
	"no_key":        SidecarUnlockNoKey,
	"key_locked":    SidecarUnlockKeyLocked,
}

// What a screen shows where the daemon did not unlock for a call in scope, and for a
// reason of a later daemon's that the prompt failed. A lost network is kept for
// LostNetwork, and another one than scope's has words of its own.
func (self *sidecarMailRemoteBackend) unlockError(scope *sidecarControlMailScope, refusal *sidecarControlUnlockRefusal) error {
	id, ok := sidecarUnlockIds[refusal.Refused]
	if !ok {
		id = SidecarUnlockFailed
	}
	if id == SidecarUnlockKeysLost {
		if refusal.LostNetworkId == nil || refusal.LostNetworkId.String() != scope.Network {
			id = SidecarUnlockKeysLostOther
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.lostNetworkId = refusal.LostNetworkId
	}
	return &sidecarReadError{id: id}
}

// Whose the daemon is that this app is attached to, which must be person's.
func (self *sidecarMailRemoteBackend) mailScope(person sidecarViewPerson) (*sidecarControlMailScope, error) {
	remote, ok := self.remote.(*sidecarRemoteBackend)
	if !ok {
		return nil, errSidecarMailUnavailable
	}
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	followed := remote.followedWithLock()
	if followed == nil || sidecar.Id(followed.id) != person.networkId || person.memberId == (sidecar.Id{}) ||
		remote.status.sidecarId == nil || remote.status.generation <= 0 {
		return nil, errSidecarRemoteOffline
	}
	return &sidecarControlMailScope{
		Network: person.networkId.String(), SidecarId: sidecar.Id(remote.status.sidecarId.id), Generation: remote.status.generation,
		MemberId: person.memberId,
	}, nil
}

// Calls a method that has ur ask the person. The prompt stands for minutes, so the
// call has a session of its own: the app's other calls go on meanwhile, and one that
// is given up closes the session, which takes the prompt off the screen.
func (self *sidecarMailRemoteBackend) askPerson(ctx context.Context, method string, params any, reply any) error {
	return self.askPersonWithin(ctx, sidecarMailRevealTimeout, method, params, reply)
}

// askPerson for a method that takes longer than a secret does once it is unlocked.
func (self *sidecarMailRemoteBackend) askPersonWithin(ctx context.Context, timeout time.Duration, method string, params any, reply any) error {
	remote, ok := self.remote.(*sidecarRemoteBackend)
	if !ok {
		return errSidecarMailUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// a close of the app's Sidecar ends the prompt too
	stop := context.AfterFunc(remote.ctx, cancel)
	defer stop()
	channel, err := remote.dialOwn(ctx)
	if err != nil {
		return errors.Join(errSidecarRemoteOffline, err)
	}
	defer channel.close()
	return channel.call(ctx, method, params, true, reply)
}

// See sidecarMailSecretBackend.
func (self *sidecarMailRemoteBackend) revealSecret(ctx context.Context, person sidecarViewPerson, entryId sidecar.Id, secret string) (*sidecarDeskSecret, error) {
	field, ok := sidecarControlMailSecretFields[secret]
	if !ok {
		return nil, sidecar.ErrMailClientInvalid
	}
	scope, err := self.mailScope(person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailSecretReply{}
	defer func() { clear(reply.Value) }()
	params := &sidecarControlMailSecretRevealParams{sidecarControlMailScope: *scope, EntryId: entryId, Field: field}
	if err := self.askPerson(ctx, sidecarControlMethodMailSecretReveal, params, reply); err != nil {
		var refusal *sidecarControlError
		if errors.As(err, &refusal) && strings.Contains(refusal.Message, sidecar.ErrMailSecretAbsent.Error()) {
			// the login has none of it: nobody was asked, and it reads as empty, as in a vault the app holds
			return &sidecarDeskSecret{}, nil
		}
		return nil, sidecarMailRemoteErr(err, "show a login's secret through its daemon")
	}
	switch {
	case reply.Refused != "":
		return nil, self.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	case len(reply.Value) == 0:
		return nil, errSidecarMailReadEmpty
	}
	return &sidecarDeskSecret{text: string(reply.Value), expiresMillis: reply.UntilMs}, nil
}

// See sidecarMailSecretBackend.
func (self *sidecarMailRemoteBackend) generatePassword(ctx context.Context, person sidecarViewPerson, length int, classes []string) (string, error) {
	scope, err := self.mailScope(person)
	if err != nil {
		return "", err
	}
	reply := &sidecarControlMailSecretReply{}
	defer func() { clear(reply.Value) }()
	params := &sidecarControlMailPasswordGenerateParams{sidecarControlMailScope: *scope, Length: length, Classes: classes}
	if err := self.remote.call(ctx, sidecarControlMethodMailPasswordGenerate, params, true, reply); err != nil {
		return "", sidecarMailRemoteErr(err, "draw a password through its daemon")
	}
	switch {
	case reply.Refused != "":
		return "", self.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	case len(reply.Value) == 0:
		return "", errSidecarMailReadEmpty
	}
	return string(reply.Value), nil
}

// See sidecarMailSecretBackend.
func (self *sidecarMailRemoteBackend) rotatePassword(ctx context.Context, person sidecarViewPerson, entryId sidecar.Id, password string, note string) error {
	scope, err := self.mailScope(person)
	if err != nil {
		return err
	}
	params := &sidecarControlMailPasswordRotateParams{sidecarControlMailScope: *scope, EntryId: entryId, Password: password, Note: note}
	reply := &sidecarControlUnlockRefusal{}
	err = self.remote.call(ctx, sidecarControlMethodMailPasswordRotate, params, true, reply)
	var refusal *sidecarControlError
	if err != nil && !errors.As(err, &refusal) {
		// no answer came, and the password may be set
		return errors.Join(errSidecarMailReadEmpty, err)
	}
	if err == nil && reply.Refused != "" {
		// nothing was changed
		return &sidecarMailRefusal{code: sidecarMailErrorIdOf(self.unlockError(scope, reply))}
	}
	return sidecarMailRemoteErr(err, "change a login's password through its daemon")
}

// Whether the login was gone, burned or without a password when it was to be
// changed, here or at the daemon.
func sidecarMailLoginGone(err error) bool {
	var refusal *sidecarControlError
	for _, gone := range []error{sidecar.ErrMailSecretNoLogin, sidecar.ErrMailVaultEntryAbsent, sidecar.ErrMailVaultEntryDeleted} {
		if errors.Is(err, gone) || errors.As(err, &refusal) && strings.Contains(refusal.Message, gone.Error()) {
			return true
		}
	}
	return false
}
