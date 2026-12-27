//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_presence_key_remote.go -- the approval key's page on a computer whose
// Sidecar is ur daemon's, inside the app or beside it: the daemon keeps the key in
// the computer's own authenticator (Windows Hello, a security key) and asks the
// person itself (owner decision 1272). The page is the one a phone and a Mac app
// have over a key of their own.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as the cli's cmd_keys_presence.go names them.
const (
	sidecarControlMethodKeysList        = "keys.list"
	sidecarControlMethodKeysAddPresence = "keys.add_presence"
	sidecarControlMethodKeysRemove      = "keys.remove"
)

// The bound of a change: the system may ask the person twice, for the key that
// confirms and for the new one, two minutes each, and the network's answer.
const sidecarPresenceKeyChangeTimeout = 5 * time.Minute

type sidecarControlPresenceKey struct {
	KeyId                string `json:"key_id"`
	RegisteringSidecarId *Id    `json:"registering_sidecar_id"`
	NotAfterMillis       int64  `json:"not_after_millis"`
	// this computer's authenticator has it
	Held bool `json:"held,omitempty"`
}

// keys.list's reply, as far as the page shows it.
type sidecarControlPresenceKeysReply struct {
	Keys []*sidecarControlPresenceKey `json:"keys"`
	// a new key can be made on this computer
	Authenticator bool `json:"authenticator,omitempty"`
	// why none can be made now, a SidecarPresenceKey* value; "" for none, and from an older daemon
	Reason string `json:"reason,omitempty"`
	// the person has this device alone and no recovery code
	AsksRecoveryCode bool `json:"asks_recovery_code,omitempty"`
	// registered or removed here, and not yet in the network's log
	Adding   []string `json:"adding,omitempty"`
	Removing []string `json:"removing,omitempty"`
}

type sidecarControlPresenceKeyRemoveParams struct {
	KeyId string `json:"key_id"`
}

// How a change ended.
type sidecarControlPresenceKeyChangeReply struct {
	// why the person's check did not pass, a SidecarPresenceKey* value: nothing changed
	Refused string `json:"refused,omitempty"`
	// signed and kept, and not yet taken
	Pending bool `json:"pending,omitempty"`
}

// A check of the person's that the daemon says did not pass.
type sidecarPresenceKeyRemoteRefusal struct {
	id string
}

func (self *sidecarPresenceKeyRemoteRefusal) Error() string {
	return "the computer's authenticator signed nothing: " + self.id
}

func (self *sidecarPresenceKeyRemoteRefusal) Is(target error) bool {
	return target == errSidecarPresenceRefused
}

// See sidecarPresenceFailure.
func (self *sidecarPresenceKeyRemoteRefusal) presenceId() string {
	return self.id
}

type sidecarPresenceKeyRemoteSource struct {
	owner  *Sidecar
	member sidecarViewMember
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyRemoteSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarOtherDevicesHears(changed)).Close)
}

func (self *sidecarPresenceKeyRemoteSource) remote() (*sidecarRemoteBackend, error) {
	_, backend := self.owner.backends()
	remote, ok := backend.(*sidecarRemoteBackend)
	if !ok {
		return nil, errSidecarViewUnavailable
	}
	if !self.member.current() {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
	}
	return remote, nil
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyRemoteSource) standing(ctx context.Context) (sidecarPresenceKeyStanding, error) {
	remote, err := self.remote()
	if err != nil {
		return sidecarPresenceKeyStanding{}, err
	}
	reply := &sidecarControlPresenceKeysReply{}
	if err := remote.call(ctx, sidecarControlMethodKeysList, nil, false, reply); err != nil {
		return sidecarPresenceKeyStanding{}, err
	}
	names := map[sidecar.Id]string{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		names = approvals.deviceNames(ctx)
	}
	if !self.member.current() {
		// somebody else's keys may have been read meanwhile
		return sidecarPresenceKeyStanding{}, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
	}
	return reply.standing(self.owner.GetSidecarId(), names), nil
}

// The keys as the page has them, on the device ownId.
func (self *sidecarControlPresenceKeysReply) standing(ownId *Id, names map[sidecar.Id]string) sidecarPresenceKeyStanding {
	standing := sidecarPresenceKeyStanding{stateId: SidecarPresenceKeyNone, asksRecoveryCode: self.AsksRecoveryCode}
	removing := map[string]bool{}
	for _, key := range self.Removing {
		removing[key] = true
	}
	for _, key := range self.Keys {
		if key == nil || key.KeyId == "" || key.RegisteringSidecarId == nil {
			continue
		}
		isOwn := ownId != nil && key.RegisteringSidecarId.id == ownId.id
		switch {
		case !isOwn:
			if !removing[key.KeyId] {
				standing.others = append(standing.others, &SidecarPresenceKeyRow{
					Key: key.KeyId, DeviceId: key.RegisteringSidecarId.String(),
					DeviceName: names[sidecar.Id(key.RegisteringSidecarId.id)], ExpiresAtMillis: key.NotAfterMillis,
				})
			}
		case standing.stateId == SidecarPresenceKeyOk:
		case removing[key.KeyId]:
			standing.stateId = SidecarPresenceKeyRemoving
		case key.Held:
			standing.stateId, standing.key, standing.expiresAtMillis = SidecarPresenceKeyOk, key.KeyId, key.NotAfterMillis
		default:
			// the network counts on it, and the authenticator no longer has it
			standing.stateId = SidecarPresenceKeyLost
		}
	}
	if standing.stateId == SidecarPresenceKeyNone {
		switch {
		case 0 < len(self.Adding):
			standing.stateId = SidecarPresenceKeyAdding
		case self.Reason != "":
			standing.stateId = self.Reason
		case !self.Authenticator:
			standing.stateId = SidecarPresenceKeyUnsupported
		}
	}
	return standing
}

// Has the daemon change a key, with the system's prompts on a session of its own, whose end takes them away.
func (self *sidecarPresenceKeyRemoteSource) change(ctx context.Context, method string, params any) error {
	remote, err := self.remote()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarPresenceKeyChangeTimeout)
	defer cancel()
	reply := &sidecarControlPresenceKeyChangeReply{}
	if err := remote.callOnOwnSession(ctx, method, params, reply); err != nil {
		return sidecarPresenceKeyRemoteErrOf(err)
	}
	switch {
	case reply.Refused != "":
		return &sidecarPresenceKeyRemoteRefusal{id: reply.Refused}
	case reply.Pending:
		return sidecar.ErrSidecarActPending
	}
	return nil
}

// A daemon that has no reply for how it ended says it as an error, in the core's words.
func sidecarPresenceKeyRemoteErrOf(err error) error {
	var refusal *sidecarControlError
	if !errors.As(err, &refusal) {
		return err
	}
	switch {
	case strings.Contains(refusal.Message, sidecar.ErrSidecarActPending.Error()):
		return sidecar.ErrSidecarActPending
	case strings.Contains(refusal.Message, sidecar.ErrPresenceUnavailable.Error()):
		return &sidecarPresenceKeyRemoteRefusal{id: SidecarPresenceKeyUnsupported}
	case strings.Contains(refusal.Message, sidecar.ErrPresenceNoKey.Error()):
		return &sidecarPresenceKeyRemoteRefusal{id: SidecarPresenceKeyLost}
	}
	return err
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyRemoteSource) add(ctx context.Context) error {
	return self.change(ctx, sidecarControlMethodKeysAddPresence, nil)
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyRemoteSource) remove(ctx context.Context, key string) error {
	return self.change(ctx, sidecarControlMethodKeysRemove, &sidecarControlPresenceKeyRemoveParams{KeyId: key})
}
