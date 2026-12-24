//go:build !ios_extension && !js

package sdk

// sidecar_deleted_network_erase.go -- the computer where a person confirmed the
// deletion of their account or team erases what it keeps of it, once the server
// has answered that it is done (owner decisions 1170, 1181). A phone's app asks
// its host instead (SidecarAppHost.EraseDeletedNetwork).
//
// It erases the sidecar of the person who confirmed and no other: ur may run a
// colleague's sidecar of the same team, which is theirs to erase.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

const sidecarControlMethodNetworkEraseUnenrolled = "network.erase_unenrolled"

type sidecarEraseUnenrolledParams struct {
	DeletedNetworkId string `json:"deleted_network_id"`
}

type sidecarEraseParams struct {
	Network          string `json:"network"`
	DeletedNetworkId string `json:"deleted_network_id"`
}

var errSidecarErasesOther = errors.New("the sidecar here is another person's, and nothing was erased")

// Erases for good what this computer keeps of networkId, which the server's
// answer to the deletion named, for the person signed in to api: call it before
// the app signs them out. The result is ok when nothing of theirs is left, also
// where there was nothing. Its Code is SidecarErrorOtherMember where the sidecar
// of that network is somebody else's, which stays. After any other refusal
// "Erase from this device" offers it again (OpenDeletedNetworkViewController), or
// the sidecar's next start goes on with what has begun. callback may be nil.
func (self *Sidecar) EraseDeletedNetwork(api *Api, networkId string, callback SidecarResultCallback) {
	person := sidecarDeletionPersonOf(api, networkId)
	go func() {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseDeletedNetwork(person) })
		if callback == nil {
			return
		}
		if errors.Is(err, errSidecarErasesOther) {
			callback.Result(&SidecarResult{Code: SidecarErrorOtherMember, Message: err.Error()}, nil)
			return
		}
		callback.Result(sidecarResultOf("", err), nil)
	}()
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
}

func sidecarDeletionPersonOf(api *Api, networkId string) sidecarDeletionPerson {
	person := sidecarDeletionPerson{}
	deletedNetworkId, err := sidecar.ParseId(networkId)
	if api == nil || err != nil {
		return person
	}
	byJwt := api.GetByJwt()
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return person
	}
	person.networkId = deletedNetworkId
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
		return eraseSidecarDaemonNetwork(self.ctx, remote, person)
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

func eraseSidecarDaemonNetwork(ctx context.Context, remote sidecarBackend, person sidecarDeletionPerson) error {
	networkId := person.networkId.String()
	status := &sidecarControlStatus{}
	if err := remote.call(ctx, sidecarControlMethodStatus, nil, false, status); err != nil {
		return err
	}
	for _, network := range status.Networks {
		if network.NetworkId == nil || network.NetworkId.String() != networkId {
			continue
		}
		enrollment := &sidecar.SidecarEnrollment{}
		if err := remote.call(ctx, sidecarControlMethodEnrollment, &sidecarControlNetworkParams{Network: networkId}, false, enrollment); err != nil {
			return err
		}
		if !person.owns(enrollment) {
			return errSidecarErasesOther
		}
		return callSidecarErase(ctx, remote, sidecarControlMethodNetworkErase, &sidecarEraseParams{Network: networkId, DeletedNetworkId: networkId})
	}
	if person.team {
		// as in eraseSidecarCoreNetwork
		return nil
	}
	return callSidecarErase(ctx, remote, sidecarControlMethodNetworkEraseUnenrolled, &sidecarEraseUnenrolledParams{DeletedNetworkId: networkId})
}
