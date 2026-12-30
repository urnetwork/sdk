//go:build !ios_extension && !js

// The invites a person accepted in this app and whose first device has yet to ask to be let in (§7.5's invite block). An
// app joins a Team in steps, and may stop between any two: Team().AcceptInvite, SwitchNetwork to the Team, the
// EnrollWithDevice of the Team's own Sidecar, and the asking (sidecar_team_ask_view_source.go). The link's client-only
// part, which proves who asks, is in no server's hands, so the SDK carries the link itself: AcceptInvite keeps it in the
// app's own secret store, the Team's device asks by it, and it is erased once the device asked, which keeps what it asks
// with itself. The app does nothing for it. The device then waits for the one who invited the person: DeviceAdmission
// answers the number the app shows until it is let in, which both compare.
//
// The store is the one the app gave NewSidecarLocal, the same for every network's Sidecar, and an app whose Sidecar is
// a daemon's gives it by SetTeamJoinStore. The record is one item under one name, since a SidecarKeyStore lists none.

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The record's name in the app's store, beside the core's items and never one of them (sidecar/keys_unlock.go).
const sidecarTeamJoinsItemName = "urnetwork-sidecar-v1/team-joins"

// Every Sidecar of the process reads and writes the one record.
var sidecarTeamJoinsLock sync.Mutex

type sidecarTeamJoinsSettings struct {
	// How long an accepted invite waits for its device: 30 days, past which nobody expects the device any more.
	KeepTime time.Duration
	// The most invites kept, the oldest dropped first.
	MaxCount int
}

func defaultSidecarTeamJoinsSettings() *sidecarTeamJoinsSettings {
	return &sidecarTeamJoinsSettings{KeepTime: 30 * 24 * time.Hour, MaxCount: 16}
}

// One accepted invite: a credential, never logged.
type sidecarTeamJoin struct {
	NetworkId string `json:"network_id"`
	// The person who accepted it, as their sign-in names them, "" where it named none: another person who signs in to
	// the team in this app has no use of it, since api refuses it for their device, and enrolls as they would without it.
	UserId         string `json:"user_id,omitempty"`
	Invite         string `json:"invite"`
	AcceptedUnixMs int64  `json:"accepted_unix_ms"`
}

// Whether it is userId's for networkId. A sign-in that names nobody, on either side, is anyone's.
func (self *sidecarTeamJoin) isFor(networkId connect.Id, userId string) bool {
	return self.NetworkId == networkId.String() && (self.UserId == userId || self.UserId == "" || userId == "")
}

type sidecarTeamJoinsRecord struct {
	Joins []*sidecarTeamJoin `json:"joins"`
}

// The accepted invites in keyStore.
type sidecarTeamJoins struct {
	keyStore sidecar.SidecarKeyStore
	settings *sidecarTeamJoinsSettings
	now      func() time.Time
}

func newSidecarTeamJoins(keyStore sidecar.SidecarKeyStore, settings *sidecarTeamJoinsSettings) *sidecarTeamJoins {
	return &sidecarTeamJoins{keyStore: keyStore, settings: settings, now: time.Now}
}

// The app's secret store for the invites its person accepts, for a Sidecar whose core is a daemon's and which was given
// none: call it before Team().AcceptInvite and before EnrollWithDevice. A local Sidecar keeps to the store it was made
// with, and nil takes a remote one's away.
func (self *Sidecar) SetTeamJoinStore(keyStore SidecarKeyStore) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.host != nil {
		return
	}
	self.remoteTeamJoins = nil
	if keyStore != nil {
		self.remoteTeamJoins = newSidecarTeamJoins(newSidecarKeyStoreAdapter(keyStore), defaultSidecarTeamJoinsSettings())
	}
}

// This Sidecar's accepted invites, nil where the app gave no store to keep them in.
func (self *Sidecar) teamJoins() *sidecarTeamJoins {
	if self.host != nil {
		return newSidecarTeamJoins(self.host.keyStore, defaultSidecarTeamJoinsSettings())
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.remoteTeamJoins
}

// Keeps the link by which userId's person joined networkId until their device asks by it, in place of an earlier one.
func (self *sidecarTeamJoins) keep(networkId connect.Id, userId string, invite string) error {
	return self.update(func(joins []*sidecarTeamJoin) []*sidecarTeamJoin {
		joins = append(withoutSidecarTeamJoin(joins, networkId, userId), &sidecarTeamJoin{
			NetworkId: networkId.String(), UserId: userId, Invite: invite, AcceptedUnixMs: self.now().UnixMilli(),
		})
		if extra := len(joins) - self.settings.MaxCount; 0 < extra {
			joins = joins[extra:]
		}
		return joins
	})
}

// The link by which userId's person joined networkId, "" for none.
func (self *sidecarTeamJoins) inviteOf(networkId connect.Id, userId string) (string, error) {
	invite := ""
	err := self.update(func(joins []*sidecarTeamJoin) []*sidecarTeamJoin {
		for _, join := range joins {
			if join.isFor(networkId, userId) {
				invite = join.Invite
			}
		}
		return joins
	})
	return invite, err
}

// Erases userId's link to networkId: their device asked by it, or is in.
func (self *sidecarTeamJoins) erase(networkId connect.Id, userId string) error {
	return self.update(func(joins []*sidecarTeamJoin) []*sidecarTeamJoin {
		return withoutSidecarTeamJoin(joins, networkId, userId)
	})
}

func withoutSidecarTeamJoin(joins []*sidecarTeamJoin, networkId connect.Id, userId string) []*sidecarTeamJoin {
	return slices.DeleteFunc(joins, func(join *sidecarTeamJoin) bool {
		return join.isFor(networkId, userId)
	})
}

// Reads the record without the invites kept too long, and writes what change makes of it where that differs from what
// the store holds; one that holds no invite is deleted. A store that is locked or fails is an error, never no invite.
func (self *sidecarTeamJoins) update(change func(joins []*sidecarTeamJoin) []*sidecarTeamJoin) error {
	sidecarTeamJoinsLock.Lock()
	defer sidecarTeamJoinsLock.Unlock()
	data, status := self.keyStore.GetSecret(sidecarTeamJoinsItemName)
	defer clear(data)
	record := &sidecarTeamJoinsRecord{}
	switch status {
	case sidecar.SidecarKeyStorePresent:
		// a record this app cannot read holds no invite it could join by
		if json.Unmarshal(data, record) != nil {
			record = &sidecarTeamJoinsRecord{}
		}
	case sidecar.SidecarKeyStoreAbsent:
	default:
		return sidecarTeamJoinsError(status)
	}
	kept := self.now().Add(-self.settings.KeepTime).UnixMilli()
	joins := change(slices.DeleteFunc(record.Joins, func(join *sidecarTeamJoin) bool {
		return join == nil || join.AcceptedUnixMs < kept
	}))
	if len(joins) == 0 {
		if status == sidecar.SidecarKeyStoreAbsent {
			return nil
		}
		return sidecarTeamJoinsError(self.keyStore.DeleteSecret(sidecarTeamJoinsItemName))
	}
	next, err := json.Marshal(&sidecarTeamJoinsRecord{Joins: joins})
	if err != nil {
		return err
	}
	defer clear(next)
	if string(next) == string(data) {
		return nil
	}
	return sidecarTeamJoinsError(self.keyStore.PutSecret(sidecarTeamJoinsItemName, next))
}

// What a store's answer to a write or a read means, nil for Ok.
func sidecarTeamJoinsError(status sidecar.SidecarKeyStoreStatus) error {
	switch status {
	case sidecar.SidecarKeyStoreOk:
		return nil
	case sidecar.SidecarKeyStoreLocked:
		return fmt.Errorf("the team's invite: %w", sidecar.ErrSidecarStoreLocked)
	}
	return fmt.Errorf("the team's invite: %w", sidecar.ErrSidecarStoreFailed)
}

// Keeps the link the person of this Team()'s sign-in joined networkId by until their device there asks by it, and says
// whether it did.
func (self *SidecarTeam) keepJoin(networkId *Id, link string) bool {
	if networkId == nil || self.owner == nil {
		return false
	}
	if own, ok := self.core.networkId(); ok && own == networkId.toConnectId() {
		// this device is the team's already
		return false
	}
	joins := self.owner.teamJoins()
	_, userId, _ := networkCredentialIdentity(self.currentApiNetworkCredential())
	return joins != nil && joins.keep(networkId.toConnectId(), userId, link) == nil
}

// The link by which this Sidecar's own person joined the team this device is of, "" for none.
func (self *SidecarTeam) keptJoin() (string, error) {
	networkId, ok := self.core.networkId()
	if !ok || self.owner == nil {
		return "", nil
	}
	joins := self.owner.teamJoins()
	if joins == nil {
		return "", nil
	}
	_, userId, _ := networkCredentialIdentity(self.currentApiNetworkCredential())
	return joins.inviteOf(networkId, userId)
}

// The daemon's method ur login asks too. TestSidecarTeamRemoteAdmissionMatchesUr holds it and its bodies to ur's.
const sidecarControlMethodLoginAdmission = "login.admission"

type sidecarControlLoginAdmissionParams struct {
	NetworkId *Id `json:"network_id,omitempty"`
}

// Where a device stands with its network's log: neither until it has read it.
type sidecarTeamOwnAdmission struct {
	Admitted bool `json:"admitted"`
	// The log does not admit it yet: the app shows safety_number's 60 digits, and whoever lets the device in finds the
	// same on its item (SidecarApprovalItem.SafetyNumber).
	Waiting      bool   `json:"waiting"`
	SafetyNumber string `json:"safety_number,omitempty"`
	// The log admits it by an Admin's word alone, and nothing of its person's own opens here before they approve it on
	// another of their devices, where its item (admission_alarm) shows these 60 digits too. Empty once they have.
	ApproveSafetyNumber string `json:"approve_safety_number,omitempty"`
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) deviceAdmission(ctx context.Context) (*sidecarTeamOwnAdmission, error) {
	if self.local.Identity() == nil {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	admission := &sidecarTeamOwnAdmission{Admitted: self.local.Admitted()}
	if follower := self.local.ConfigFollower(); !admission.Admitted && follower != nil && follower.AwaitsAdmission() {
		number, err := self.local.SafetyNumber()
		if err != nil {
			return nil, err
		}
		admission.Waiting, admission.SafetyNumber = true, number
	}
	if admission.Admitted && self.local.DeviceUnconsented() {
		number, err := self.local.SafetyNumber()
		if err != nil {
			return nil, err
		}
		admission.ApproveSafetyNumber = number
	}
	return admission, nil
}

// See sidecarTeamCore.
func (self *sidecarTeamRemoteCore) deviceAdmission(ctx context.Context) (*sidecarTeamOwnAdmission, error) {
	networkId, ok := self.networkId()
	if !ok {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	admission := &sidecarTeamOwnAdmission{}
	params := &sidecarControlLoginAdmissionParams{NetworkId: newId([16]byte(networkId))}
	if err := self.remote.call(ctx, sidecarControlMethodLoginAdmission, params, false, admission); err != nil {
		return nil, err
	}
	return admission, nil
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) deviceAdmission(ctx context.Context) (*sidecarTeamOwnAdmission, error) {
	return nil, errSidecarTeamNoCore
}

// Erases the link by which the person joined networkId, once their device there asked by it or is in. networkId is the
// device's own from before that was asked: a daemon may have been paired in another team until the answer came, whose
// link still waits for its device. Best effort: the next call tries again.
func (self *SidecarTeam) dropJoin(networkId connect.Id) {
	if own, ok := self.core.networkId(); !ok || own != networkId || self.owner == nil {
		return
	}
	if joins := self.owner.teamJoins(); joins != nil {
		_, userId, _ := networkCredentialIdentity(self.currentApiNetworkCredential())
		joins.erase(networkId, userId)
	}
}

// DeviceAdmission's answer.
type sidecarTeamAdmissionAnswer struct {
	sidecarTeamRefusal
	sidecarTeamOwnAdmission
}

// Whether this device is in the team, and while it waits the safety number its person compares with what whoever lets
// it in is shown; for one an Admin let in, the number its person compares as they approve it on another of their
// devices. Signs and sends nothing.
func (self *SidecarTeam) DeviceAdmission() (string, error) {
	return traceWithReturnError(func() (string, error) {
		answer := &sidecarTeamAdmissionAnswer{}
		ctx, cancel := self.callCtx()
		defer cancel()
		networkId, _ := self.core.networkId()
		admission, err := self.core.deviceAdmission(ctx)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		answer.sidecarTeamOwnAdmission = *admission
		if admission.Admitted {
			self.dropJoin(networkId)
		}
		// a read changes nothing, so it tells no listener
		answer.Ok = true
		return sidecarTeamJson(answer)
	})
}
