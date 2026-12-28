//go:build !ios_extension && (!js || !sidecar_page)

package sdk

// sidecar_mail_switch.go -- mail turned off for the whole network, and on again
// after that (sidecar DESIGN.md §15.15; DESIGN-UI.md B21; owner decisions 1166 and
// 1257). Both are an Owner's or Admin's act: the server takes their own sign-in
// for them, and no device's token. An app does it from the mail records
// (sidecar_mail_records_view_controller.go), ur.io's page with NetworkMail
// (sidecar_network_mail_page_js.go).

import (
	"context"
)

// A Team credential cannot be substituted for an owner's personal sign-in or vice versa.
func (self *SidecarTeam) mailDomainSession(expectedId string, personal bool) (*apiTeamMemberSession, *sidecarTeamCredential, *sidecarTeamRefusal) {
	if !personal {
		return self.memberSession(expectedId)
	}
	user, err := ParseId(expectedId)
	if err != nil || user.id == [16]byte{} {
		return nil, nil, sidecarTeamRequestRefusal("the owner needs a valid user id")
	}
	session, credential, refusal := self.boundNetworkSession()
	if refusal != nil {
		return nil, nil, refusal
	}
	claims, ok := unverifiedCredentialClaims(session.target.byJwt)
	_, member := claims["member_id"]
	if !ok || member || credential.userId == nil || credential.userId.Cmp(user) != 0 {
		return nil, nil, &sidecarTeamRefusal{Code: sidecarTeamCodeWrongMember, Message: "the personal sign-in does not match the expected owner"}
	}
	return session, credential, nil
}

// The server's answers: when mail was first turned on, or whether this call turned
// it off, which it did not where it was off already.
type sidecarNetworkMailSwitched struct {
	EnabledTime *int64 `json:"enabled_time"`
	Disabled    *bool  `json:"disabled"`
}

// Turns mail off for the whole network, or on again, as the person of credential.
// Asked twice it changes nothing more.
func (self *SidecarTeam) switchNetworkMail(ctx context.Context, credential *sidecarTeamCredential, on bool) *sidecarTeamRefusal {
	person := credential.memberId
	if person == nil {
		person = credential.userId
	}
	if person == nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: "a person's network sign-in is required"}
	}
	session, credential, refusal := self.mailDomainSession(person.String(), credential.memberId == nil)
	if refusal != nil {
		return refusal
	}
	if self.currentApi() != session.api || !session.api.networkTargetCurrent(session.target) {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeSessionChanged, Message: "the network sign-in changed"}
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
	defer cancel()
	route := "/mail/disable"
	if on {
		route = "/mail/enable-again"
	}
	answer := &sidecarNetworkMailSwitched{}
	if _, refusal := self.callCapturedRoute(ctx, session, credential, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
		return session.send(ctx, api.apiUrl+route, []byte("{}"))
	}, answer); refusal != nil {
		return refusal
	}
	if on && (answer.EnabledTime == nil || *answer.EnabledTime <= 0) || !on && answer.Disabled == nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer is not the route's"}
	}
	return nil
}
