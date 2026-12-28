//go:build !ios_extension && (!js || !sidecar_page)

package sdk

// sidecar_team_idp_changes.go -- the changes of a Team's own sign-in after a
// provider is connected (TM8), beside sidecar_team_actions.go's calls and in
// their form:
//
//	SetIdpSecret(json)    {"idp_id", "client_secret"}: POST /network/idp-secret, the Owner's
//	PlanRemoveIdp(json)   {"idp_id"}: what RemoveIdp would do, for the person to read first,
//	                      and nothing changes: the members whose access stays open with no
//	                      deadline any more, among whom the Owner looks for anybody the
//	                      provider had ended, those who have to sign in through the Team's next
//	                      provider by theirs, and those past theirs, who stay out
//	RemoveIdp(json)       {"idp_id"}: POST /network/idp-remove, the Owner's: the provider goes
//	                      with the sign-ins linked at it, and the Team's domains lead to its
//	                      next one. It answers as the plan does. Where no answer came it is
//	                      ambiguous, for the provider may be gone: the state, read again, lists
//	                      those left, and AdminEvents names whose access stayed open
//	SetSsoRequired(json)  {"required"}: POST /network/sso-required, the Owner's. On needs a
//	                      sign-in of their own through the provider first (own_sign_in_first)
//	ReadmitMembers(json)  {"member_ids"}: POST /network/member-readmit, an Owner's or Admin's:
//	                      members let in again whose access ended with a provider that the Team
//	                      removed. The answer names those it let in, which may be fewer

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/urnetwork/connect"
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
	// SetSsoRequired: the rule after the call
	SsoRequired bool `json:"sso_required,omitempty"`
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
		Idp *struct {
			SsoRequired bool `json:"sso_required"`
		} `json:"idp,omitempty"`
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
	answer.SsoRequired = result.Idp != nil && result.Idp.SsoRequired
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

// A member whose access a provider's removal bears on.
type sidecarTeamIdpRemoveMember struct {
	MemberId *Id    `json:"member_id"`
	Email    string `json:"email,omitempty"`
	Role     string `json:"role"`
	// "open", no deadline ends it any more; "bounded", it ends at the deadline unless the member signs in through the
	// Team's next provider; "over", past it, the member stays out
	Access string `json:"access"`
	// the deadline before the removal, unix milliseconds
	ReauthDeadlineMillis int64 `json:"reauth_deadline_millis"`
}

// The access that no deadline ends any more (sidecarTeamIdpRemoveMember.Access).
const sidecarTeamIdpAccessOpen = "open"

// PlanRemoveIdp's and RemoveIdp's answer.
type sidecarTeamIdpRemoveAnswer struct {
	sidecarTeamRefusal
	// false for a plan
	Removed bool `json:"removed"`
	// The Team's providers after the call, oldest first: its domains lead to the first.
	Providers     []*sidecarTeamProvider `json:"providers"`
	MoreProviders bool                   `json:"more_providers,omitempty"`
	SsoRequired   bool                   `json:"sso_required"`
	// The Team's SCIM bearer goes with the provider.
	ScimRemoved bool `json:"scim_removed,omitempty"`
	// Every member of each access, and the first of them by name, the open first.
	OpenCount    int                           `json:"open_count"`
	BoundedCount int                           `json:"bounded_count"`
	OverCount    int                           `json:"over_count"`
	Members      []*sidecarTeamIdpRemoveMember `json:"members"`
	MoreMembers  bool                          `json:"more_members,omitempty"`
}

// What a provider's removal would do (the file header).
func (self *SidecarTeam) PlanRemoveIdp(requestJson string) (string, error) {
	return self.removeIdp(requestJson, true)
}

// Removes a provider (the file header).
func (self *SidecarTeam) RemoveIdp(requestJson string) (string, error) {
	return self.removeIdp(requestJson, false)
}

func (self *SidecarTeam) removeIdp(requestJson string, plan bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			IdpId *Id `json:"idp_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamIdpRemoveAnswer{Providers: []*sidecarTeamProvider{}, Members: []*sidecarTeamIdpRemoveMember{}}
		if request.IdpId == nil {
			return self.answer(answer, sidecarTeamRequestRefusal("Say which provider to remove."))
		}
		body, err := sidecarTeamBody(&struct {
			IdpId *Id  `json:"idp_id"`
			Plan  bool `json:"plan,omitempty"`
		}{IdpId: request.IdpId, Plan: plan})
		if err != nil {
			return "", err
		}
		result := &struct {
			Idp *struct {
				Providers   []*sidecarTeamProvider `json:"providers"`
				More        bool                   `json:"more,omitempty"`
				SsoRequired bool                   `json:"sso_required"`
			} `json:"idp,omitempty"`
			ScimRemoved         bool `json:"scim_removed,omitempty"`
			FreedMemberCount    int  `json:"freed_member_count,omitempty"`
			UnlinkedMemberCount int  `json:"unlinked_member_count,omitempty"`
			LapsedMemberCount   int  `json:"lapsed_member_count,omitempty"`
			Members             []*struct {
				MemberId       *Id        `json:"member_id"`
				Email          string     `json:"email,omitempty"`
				Role           string     `json:"role"`
				Access         string     `json:"access"`
				ReauthDeadline *time.Time `json:"reauth_deadline"`
			} `json:"members,omitempty"`
			MoreMembers bool                   `json:"more_members,omitempty"`
			Error       *sidecarTeamRouteError `json:"error,omitempty"`
		}{}
		ctx, cancel := self.callCtx()
		defer cancel()
		refused := false
		refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			response, err := api.teamIdpRemove(ctx, body)
			var status *connect.HttpStatusError
			refused = errors.As(err, &status) && status.StatusCode < http.StatusInternalServerError
			return response, err
		}, result)
		if refusal == nil && result.Error == nil {
			// a removal's answer lists the providers left, so one that still lists this provider is another call's
			said := result.Idp != nil && (plan || !slices.ContainsFunc(result.Idp.Providers, func(provider *sidecarTeamProvider) bool {
				return provider != nil && provider.IdpId != nil && provider.IdpId.Cmp(request.IdpId) == 0
			}))
			if !said {
				refusal = &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer does not say what it was asked for"}
			}
		}
		if refusal != nil {
			if !plan {
				if refusal.Code == sidecarTeamCodeError && !refused {
					refusal = &sidecarTeamRefusal{Code: sidecarTeamCodeAmbiguous, Message: "No answer came, so the provider may be removed already. Look at the team's providers, and in its log for whose access stays open."}
				}
				self.Refresh()
			}
			return self.answer(answer, refusal)
		}
		if result.Error != nil {
			if !plan {
				// another Owner may have removed it
				self.Refresh()
			}
			return self.answer(answer, self.routeRefusal(result.Error))
		}
		answer.Providers, answer.MoreProviders = append(answer.Providers, result.Idp.Providers...), result.Idp.More
		answer.SsoRequired = result.Idp.SsoRequired
		answer.Removed, answer.ScimRemoved = !plan, result.ScimRemoved
		answer.OpenCount, answer.BoundedCount, answer.OverCount = result.FreedMemberCount, result.UnlinkedMemberCount, result.LapsedMemberCount
		answer.MoreMembers = result.MoreMembers
		for _, member := range result.Members {
			if member == nil {
				continue
			}
			answer.Members = append(answer.Members, &sidecarTeamIdpRemoveMember{
				MemberId: member.MemberId, Email: member.Email, Role: member.Role, Access: member.Access, ReauthDeadlineMillis: sidecarTeamMillis(member.ReauthDeadline),
			})
		}
		if plan {
			// a plan changes nothing, so it tells no listener
			answer.Ok = true
			return sidecarTeamJson(answer)
		}
		self.learn(func(session *sidecarTeamSession) {
			// what the settings read names stands; this is for a session without one
			if session.idp != nil && session.idp.IdpId != nil && session.idp.IdpId.Cmp(request.IdpId) == 0 {
				session.idp = nil
			}
			if result.ScimRemoved {
				session.scim = &sidecarTeamScim{}
			}
		})
		return self.answer(answer, nil)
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
