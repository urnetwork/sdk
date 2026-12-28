//go:build !ios_extension && !js

package sdk

// sidecar_deleted_network_erase.go -- the computer where a person confirmed the
// deletion of their account or team erases what it keeps of it, once the server
// has answered that it is done (owner decisions 1170, 1181). A phone's app asks
// its host instead (SidecarAppHost.EraseDeletedNetwork).
//
// It erases the sidecar of the person who confirmed and no other: ur may run a
// colleague's sidecar of the same team, which is theirs to erase.
//
// ur daemon takes no app's word for the deletion: it asks the server itself, by a
// sign-in to the network. Where this computer isn't in that network, the one the
// app deleted it with is the only one there is.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

const sidecarControlMethodNetworkEraseUnenrolled = "network.erase_unenrolled"

// Why not all is erased, as the Code of EraseDeletedNetwork's result. After each but SidecarErrorErasePending ur daemon
// erased nothing.
const (
	// The server couldn't be asked. It is asked again for a while (EraseDeletedNetwork).
	SidecarErrorDeletionUnheard = "deletion_unheard"
	// The server doesn't say that the account or the team was deleted.
	SidecarErrorAccountStands = "account_stands"
	// Nobody here has a sign-in to the network to ask with, so what is left of it stays.
	SidecarErrorDeletionNoSignIn = "deletion_no_sign_in"
	// The erase has begun and isn't over. It goes on by itself, and what it leaves goes at the next start.
	SidecarErrorErasePending = "erase_pending"
)

// How long until the server is asked again, twice as long each time. The last wait is under the longest: about three
// quarters of an hour in all.
const (
	sidecarDeletionRetryWait    = 10 * time.Second
	sidecarDeletionRetryMaxWait = 30 * time.Minute
)

type sidecarEraseUnenrolledParams struct {
	DeletedNetworkId string `json:"deleted_network_id"`
	// see sidecarDeletionPerson
	ByJwt string `json:"by_jwt"`
}

type sidecarEraseParams struct {
	Network          string `json:"network"`
	DeletedNetworkId string `json:"deleted_network_id"`
	ByJwt            string `json:"by_jwt"`
}

var (
	errSidecarErasesOther = errors.New("the sidecar here is another person's, and nothing was erased")
	// In place of a refusal that repeats the sign-in.
	errSidecarEraseRefused = errors.New("ur refused the erase, and nothing was erased")
)

// Erases for good what this computer keeps of networkId, which the server's
// answer to the deletion named, for the person signed in to api: call it before
// the app signs them out. The result is ok when nothing of theirs is left, also
// where there was nothing. Its Code is SidecarErrorOtherMember where the sidecar
// of that network is somebody else's, which stays, or one of those above. After
// SidecarErrorDeletionUnheard the app may sign out: this Sidecar keeps the sign-in
// in memory and asks again until it closes, for less than an hour. After any other
// refusal "Erase from this device" offers it again (OpenDeletedNetworkViewController),
// or the sidecar's next start goes on with what has begun. callback may be nil.
func (self *Sidecar) EraseDeletedNetwork(api *Api, networkId string, callback SidecarResultCallback) {
	person := sidecarDeletionPersonOf(api, networkId)
	go trace(func() { self.eraseUntilHeard(person, callback) })
}

// Answers callback once, with the first word, and goes on while the server can't be asked.
func (self *Sidecar) eraseUntilHeard(person sidecarDeletionPerson, callback SidecarResultCallback) {
	for wait := sidecarDeletionRetryWait; ; wait *= 2 {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseDeletedNetwork(person) })
		result := sidecarEraseResultOf(err)
		if callback != nil {
			callback.Result(result, nil)
			callback = nil
		}
		if result.Code != SidecarErrorDeletionUnheard || sidecarDeletionRetryMaxWait < wait {
			return
		}
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func sidecarEraseResultOf(err error) *SidecarResult {
	if errors.Is(err, errSidecarErasesOther) {
		return &SidecarResult{Code: SidecarErrorOtherMember, Message: err.Error()}
	}
	result := sidecarResultOf("", err)
	if errors.Is(sidecarRemoteKnown(err, sidecar.ErrSidecarErasePending), sidecar.ErrSidecarErasePending) {
		result.Code = SidecarErrorErasePending
		return result
	}
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		switch refusal.Reason {
		case SidecarErrorDeletionUnheard, SidecarErrorAccountStands, SidecarErrorDeletionNoSignIn:
			result.Code = refusal.Reason
		}
	}
	return result
}

// Who confirmed the deletion of a network.
type sidecarDeletionPerson struct {
	// zero where the answer named none
	networkId sidecar.Id
	// who they are there, zero where their sign-in doesn't say
	memberId sidecar.Id
	clientId sidecar.Id
	// a member's sign-in to the team that was deleted
	team bool
	// their sign-in, which only ur daemon gets, "" where the app was started anew since. A secret: it goes into no log,
	// error or file
	byJwt string
}

func sidecarDeletionPersonOf(api *Api, networkId string) sidecarDeletionPerson {
	if api == nil {
		return sidecarDeletionPerson{}
	}
	return sidecarDeletionPersonIn(api.GetByJwt(), networkId)
}

// The person of the sign-in byJwt.
func sidecarDeletionPersonIn(byJwt string, networkId string) sidecarDeletionPerson {
	person := sidecarDeletionPerson{}
	deletedNetworkId, err := sidecar.ParseId(networkId)
	if err != nil {
		return person
	}
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return person
	}
	person.networkId, person.byJwt = deletedNetworkId, byJwt
	clientId, _ := parseByJwtClientId(byJwt)
	person.clientId = sidecar.Id(clientId)
	if signedIn, ok := credentialNetworkId(byJwt); ok && sidecar.Id(signedIn) == deletedNetworkId {
		memberId, _ := credentialMemberId(byJwt)
		person.memberId = sidecar.Id(memberId)
		_, person.team = claims["member_id"]
		return person
	}
	// a team's member who deleted their own account is its user there
	userId, _ := claims["user_id"].(string)
	person.memberId, _ = sidecar.ParseId(userId)
	return person
}

// Whether the sidecar of enrollment is the person's, by the core's rule (sidecarIdentityOwner.isPersonOf).
func (self *sidecarDeletionPerson) owns(enrollment *sidecar.SidecarEnrollment) bool {
	if enrollment.MemberId != "" {
		return enrollment.MemberId == self.memberId.String()
	}
	return self.clientId != (sidecar.Id{}) && enrollment.ParentClientId == self.clientId.String()
}

func (self *Sidecar) eraseDeletedNetwork(person sidecarDeletionPerson) error {
	if person.networkId == (sidecar.Id{}) || person.memberId == (sidecar.Id{}) {
		return errSidecarNoDeletedNetwork
	}
	switch core, remote := self.viewBackends(); {
	case core != nil:
		return eraseSidecarCoreNetwork(self.ctx, core, person)
	case remote != nil:
		return withSidecarEraseCalls(self.ctx, remote, func(ctx context.Context, call sidecarEraseCall) error {
			return eraseSidecarDaemonNetwork(ctx, call, person)
		})
	}
	return errSidecarNoDeletedNetwork
}

func eraseSidecarCoreNetwork(ctx context.Context, core *sidecar.Sidecar, person sidecarDeletionPerson) error {
	enrolledId := core.NetworkId()
	if enrolledId != nil && *enrolledId != person.networkId {
		// it keeps one network at a time, and that is another
		return nil
	}
	enrollment := core.Enrollment()
	switch {
	case enrolledId == nil && enrollment.MemberId == "":
		if person.team {
			// what an enrollment that was cut off left of a team may be a colleague's
			return nil
		}
	case !person.owns(&enrollment):
		return errSidecarErasesOther
	}
	return core.EraseDeletedNetwork(ctx, person.networkId, sidecar.SidecarActConfirmed, false)
}

func eraseSidecarDaemonNetwork(ctx context.Context, call sidecarEraseCall, person sidecarDeletionPerson) error {
	networkId := person.networkId.String()
	enrollment, err := person.enrollment(ctx, call)
	if err != nil {
		return err
	}
	if enrollment != nil {
		if !person.owns(enrollment) {
			return errSidecarErasesOther
		}
		return person.callErase(ctx, call, sidecarControlMethodNetworkErase, &sidecarEraseParams{Network: networkId, DeletedNetworkId: networkId, ByJwt: person.byJwt})
	}
	if person.team {
		// as in eraseSidecarCoreNetwork
		return nil
	}
	return person.callErase(ctx, call, sidecarControlMethodNetworkEraseUnenrolled, &sidecarEraseUnenrolledParams{DeletedNetworkId: networkId, ByJwt: person.byJwt})
}

// The sidecar that ur daemon has in the person's network, whoever's it is, nil for none.
func (self *sidecarDeletionPerson) enrollment(ctx context.Context, call sidecarEraseCall) (*sidecar.SidecarEnrollment, error) {
	networkId := self.networkId.String()
	status := &sidecarControlStatus{}
	if err := call(ctx, sidecarControlMethodStatus, nil, false, status); err != nil {
		return nil, err
	}
	for _, network := range status.Networks {
		if network.NetworkId == nil || network.NetworkId.String() != networkId {
			continue
		}
		enrollment := &sidecar.SidecarEnrollment{}
		if err := call(ctx, sidecarControlMethodEnrollment, &sidecarControlNetworkParams{Network: networkId}, false, enrollment); err != nil {
			return nil, err
		}
		return enrollment, nil
	}
	return nil, nil
}

// The confirmed call with the person's sign-in in params, which no refusal repeats.
func (self *sidecarDeletionPerson) callErase(ctx context.Context, call sidecarEraseCall, method string, params any) error {
	err := call(ctx, method, params, true, nil)
	if err != nil && self.byJwt != "" && strings.Contains(err.Error(), self.byJwt) {
		return errSidecarEraseRefused
	}
	return err
}
