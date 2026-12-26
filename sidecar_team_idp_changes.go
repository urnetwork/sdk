//go:build !ios_extension && (!js || !sidecar_page)

package sdk

// sidecar_team_idp_changes.go -- the changes of a Team's own sign-in after a
// provider is connected (TM8), beside sidecar_team_actions.go's calls and in
// their form:
//
//	SetIdpSecret(json)    {"idp_id", "client_secret"}: POST /network/idp-secret, the Owner's
//	RemoveIdp(json)       {"idp_id"}: POST /network/idp-remove, the Owner's
//	SetSsoRequired(json)  {"required"}: POST /network/sso-required, the Owner's. On needs a
//	                      sign-in of their own through the provider first (own_sign_in_first)
//	ReadmitMembers(json)  {"member_ids"}: POST /network/member-readmit, an Owner's or Admin's:
//	                      members let in again whose access ended with a provider that the Team
//	                      removed. The answer names those it let in, which may be fewer

import (
	"context"
)

// Why the server refused a change of the Team's own sign-in, beside the
// SidecarTeamError* values (SidecarTeamSignInChange.ErrorId).
const (
	SidecarTeamErrorProviderGone   = "provider_gone"
	SidecarTeamErrorOwnSignInFirst = "own_sign_in_first"
	SidecarTeamErrorNoProvider     = "no_provider"
)

// The answer of a change of the Team's own sign-in.
type sidecarTeamIdpChangeAnswer struct {
	sidecarTeamRefusal
	// ReadmitMembers: whom it let in
	MemberIds []*Id `json:"member_ids,omitempty"`
}

// One change: its body goes as it was encoded, and is cleared after.
func (self *SidecarTeam) changeIdp(request any, send func(api *Api, ctx context.Context, body []byte) ([]byte, error)) (string, error) {
	answer := &sidecarTeamIdpChangeAnswer{}
	body, err := sidecarTeamBody(request)
	if err != nil {
		return "", err
	}
	defer clear(body)
	result := &struct {
		MemberIds []*Id                  `json:"member_ids,omitempty"`
		Error     *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	ctx, cancel := self.callCtx()
	defer cancel()
	if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
		return send(api, ctx, body)
	}, result); refusal != nil {
		return self.answer(answer, refusal)
	}
	if result.Error != nil {
		return self.answer(answer, self.routeRefusal(result.Error))
	}
	answer.MemberIds = result.MemberIds
	return self.answer(answer, nil)
}

// A new client secret for a provider that has one (the file header).
func (self *SidecarTeam) SetIdpSecret(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			IdpId        *Id    `json:"idp_id"`
			ClientSecret string `json:"client_secret"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.IdpId == nil || request.ClientSecret == "" {
			return self.answer(&sidecarTeamIdpChangeAnswer{}, sidecarTeamRequestRefusal("a new secret names its idp_id and client_secret"))
		}
		return self.changeIdp(request, (*Api).teamIdpSecret)
	})
}

// Removes a provider (the file header).
func (self *SidecarTeam) RemoveIdp(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			IdpId *Id `json:"idp_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.IdpId == nil {
			return self.answer(&sidecarTeamIdpChangeAnswer{}, sidecarTeamRequestRefusal("a removal names its idp_id"))
		}
		answer, err := self.changeIdp(request, (*Api).teamIdpRemove)
		self.learn(func(session *sidecarTeamSession) {
			// what the settings read names stands; this is for a session without one
			if session.idp != nil && session.idp.IdpId != nil && session.idp.IdpId.Cmp(request.IdpId) == 0 {
				session.idp = nil
			}
		})
		return answer, err
	})
}

// Whether the Team takes its provider's sign-ins alone (the file header).
func (self *SidecarTeam) SetSsoRequired(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Required *bool `json:"required"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.Required == nil {
			return self.answer(&sidecarTeamIdpChangeAnswer{}, sidecarTeamRequestRefusal("say whether the sign-in is required"))
		}
		return self.changeIdp(request, (*Api).teamSsoRequired)
	})
}

// Lets members in again (the file header).
func (self *SidecarTeam) ReadmitMembers(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			MemberIds []*Id `json:"member_ids"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if len(request.MemberIds) == 0 {
			return self.answer(&sidecarTeamIdpChangeAnswer{}, sidecarTeamRequestRefusal("name the members to let in"))
		}
		return self.changeIdp(request, (*Api).teamMemberReadmit)
	})
}
