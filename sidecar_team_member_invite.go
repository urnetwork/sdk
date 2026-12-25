//go:build !ios_extension && !sidecar_http && !js

// A member-bound Team invitation admits one POST on the opening API and
// signed enrollment. Its bearer is returned only while that scope is current.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The admitted invitation may have taken effect without a recoverable receipt.
const sidecarTeamCodeAmbiguousInvite = "ambiguous"

// The complete request sent to the invite route.
type sidecarTeamInviteRequest struct {
	Email      string `json:"email"`
	Role       string `json:"role"`
	ExpireDays int    `json:"expire_days"`
}

// Invites one person as the member identified by the caller and verified locally.
func (self *SidecarTeam) InviteForMemberWithApi(api *Api, expectedMemberId string, requestJson string) (string, error) {
	request := &sidecarTeamInviteRequest{}
	if decodeClientControlJson([]byte(requestJson), request) != nil || sidecarTeamDecode(requestJson, request) != nil {
		return refuseTeamMemberInvite(sidecarTeamRequestRefusal("the invite request is malformed"))
	}
	if !strings.Contains(request.Email, "@") {
		return refuseTeamMemberInvite(sidecarTeamRequestRefusal("an invite names the invitee's email"))
	}
	if request.Role == "" {
		request.Role = "member"
	}
	if !sidecarTeamRoleValid(request.Role) || request.ExpireDays < 0 {
		return refuseTeamMemberInvite(sidecarTeamRequestRefusal("the invite role or expiration is invalid"))
	}
	expected, err := ParseId(expectedMemberId)
	if err != nil || expected.id == ([16]byte{}) {
		return refuseTeamMemberInvite(sidecarTeamRequestRefusal("a member-bound call needs a valid expected member id"))
	}
	if api == nil {
		return refuseTeamMemberInvite(teamMemberInviteCredentialRefusal())
	}
	if self == nil || self.ctx == nil || self.ctx.Err() != nil || api.ctx == nil || api.ctx.Err() != nil {
		return refuseTeamMemberInvite(teamMemberReadClosed())
	}
	ctx, cancel := self.memberReadContext(api)
	defer cancel()
	post := new(apiHttpPostInstallation)
	scope, refusal := self.captureMemberScope(api, expected, post)
	if refusal != nil {
		return refuseTeamMemberInvite(refusal)
	}
	claims, ok := unverifiedCredentialClaims(scope.session.target.byJwt)
	if !ok || claims["api_key_id"] != nil || scope.credential.userId == nil || scope.credential.userId.id == ([16]byte{}) {
		return refuseTeamMemberInvite(teamMemberInviteCredentialRefusal())
	}
	if !post.origin.builtIn || post.origin.strategy == nil {
		return refuseTeamMemberInvite(teamMemberInviteTransportUnavailable())
	}
	if stopStore := scope.cancelOnStoreClose(cancel); stopStore != nil {
		defer stopStore()
	}
	if refusal := scope.captureConfig(ctx, expected); refusal != nil {
		return refuseTeamMemberInvite(refusal)
	}
	role, known := scope.config.MemberRole(sidecar.Id(expected.id))
	if !teamMemberInviteRoleAllowed(role, known) {
		return refuseTeamMemberInvite(&sidecarTeamRefusal{Code: sidecarTeamCodeRole, Message: RolePermissionRefusedMessage})
	}
	if request.ExpireDays == 0 {
		request.ExpireDays = self.settings.InviteDefaultExpireDays
	}
	body, err := sidecarTeamBody(request)
	if err != nil {
		return refuseTeamMemberInvite(sidecarTeamRequestRefusal("the invite request could not be encoded"))
	}
	// before anything is sent: a device that could let nobody in invites nobody
	inviter, err := self.core.inviter(ctx)
	if err != nil {
		return refuseTeamMemberInvite(self.inviterRefusal(err))
	}
	return scope.sendInvite(ctx, body, func(answer *sidecarTeamInviteAnswer) *sidecarTeamInviteAnswer {
		link, refusal := self.inviteLink(ctx, inviter, answer.Invite, request.Email, request.Role, time.UnixMilli(answer.ExpireMillis))
		if refusal != nil {
			return &sidecarTeamInviteAnswer{sidecarTeamRefusal: *refusal}
		}
		answer.Invite, answer.Fragment = link, true
		return answer
	})
}

// Only the signed roles that may administer Team membership can invite.
func teamMemberInviteRoleAllowed(role bridge.MemberRole, signed bool) bool {
	return signed && (role == bridge.MemberRole_MEMBER_ROLE_OWNER || role == bridge.MemberRole_MEMBER_ROLE_ADMIN)
}

// Uses a per-call transport and lets the connected attempt check the complete scope. linked turns a receipt's bearer
// into the invite the person is given.
func (self *sidecarTeamMemberRead) sendInvite(ctx context.Context, body []byte, linked func(answer *sidecarTeamInviteAnswer) *sidecarTeamInviteAnswer) (string, error) {
	if refusal := self.refusal(ctx, nil); refusal != nil {
		return refuseTeamMemberInvite(refusal)
	}
	session := *self.session
	admitted := false
	session.httpPostRaw = func(ctx context.Context, url string, body []byte, byJwt string) ([]byte, error) {
		return connect.HttpPostOnceWithStrategyRaw(ctx, self.postInstallation.origin.strategy, url, body, byJwt, func(ctx context.Context) error {
			if refusal := self.refusal(ctx, nil); refusal != nil {
				return &teamMemberDispatchRefusal{refusal: refusal}
			}
			admitted = true
			return nil
		})
	}
	response, err := session.api.teamInviteFor(ctx, body, &session)
	if !admitted {
		var local *teamMemberDispatchRefusal
		if errors.As(err, &local) {
			return refuseTeamMemberInvite(local.refusal)
		}
		return self.publishInvite(ctx, &sidecarTeamInviteAnswer{sidecarTeamRefusal: *teamMemberInviteTransportUnavailable()}, nil)
	}
	if ConfirmedClientRefreshRejection(err) {
		return self.rejectInvite(ctx, confirmedRejectionCause(err))
	}
	if err != nil {
		return self.publishInvite(ctx, &sidecarTeamInviteAnswer{sidecarTeamRefusal: *teamMemberInviteAttemptRefusal(err)}, nil)
	}
	answer := decodeTeamMemberInviteReceipt(response, session.target.byJwt)
	if answer.Ok {
		answer = linked(answer)
	}
	return self.publishInvite(ctx, answer, nil)
}

// Reuses the stock rejection transaction and checks its exact stamp after callbacks.
func (self *sidecarTeamMemberRead) rejectInvite(ctx context.Context, cause string) (string, error) {
	stamp, ended := self.endRejectedCredential(ctx, cause)
	if !ended {
		refusal := teamMemberReadChanged()
		if ctx.Err() != nil {
			refusal = teamMemberInviteAmbiguous()
		}
		return self.publishInvite(ctx, &sidecarTeamInviteAnswer{sidecarTeamRefusal: *refusal}, nil)
	}
	return self.publishInvite(ctx, &sidecarTeamInviteAnswer{sidecarTeamRefusal: sidecarTeamRefusal{
		Code: sidecarTeamCodeSignedOut, Message: "the server rejected the team's sign-in",
	}}, &stamp)
}

// Encodes only this call's answer. A current timed-out attempt can report ambiguity.
func (self *sidecarTeamMemberRead) publishInvite(ctx context.Context, answer *sidecarTeamInviteAnswer, ended *networkCredentialEndStamp) (string, error) {
	encoded, err := sidecarTeamJson(answer)
	if err != nil {
		return "", errApiRequestFailed
	}
	// Scope lifetimes are checked independently of the transport deadline.
	if refusal := self.refusal(context.WithoutCancel(ctx), ended); refusal != nil {
		return refuseTeamMemberInvite(refusal)
	}
	if answer.Ok && ctx.Err() != nil {
		return refuseTeamMemberInvite(teamMemberInviteAmbiguous())
	}
	return encoded, nil
}

// A complete ordinary refusal carries only its status. Read failures and
// all other HTTP or transport outcomes after admission are ambiguous.
func teamMemberInviteAttemptRefusal(err error) *sidecarTeamRefusal {
	for err != nil {
		if status, ok := err.(*connect.HttpStatusError); ok && status != nil {
			switch status.StatusCode {
			case http.StatusBadRequest, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests:
				if sidecarTeamAsksSignIn(status) {
					return sidecarTeamMemberRouteRefusal(status)
				}
				return sidecarTeamMemberRouteRefusal(&connect.HttpStatusError{StatusCode: status.StatusCode})
			}
			break
		}
		// An incomplete reply joins its status with the read failure.
		err = errors.Unwrap(err)
	}
	return teamMemberInviteAmbiguous()
}

// The server receipt contains a canonical bearer tied to the returned ID.
func decodeTeamMemberInviteReceipt(body []byte, byJwt string) *sidecarTeamInviteAnswer {
	result := &struct {
		InviteId     *Id                    `json:"invite_id,omitempty"`
		InviteBearer string                 `json:"invite_bearer,omitempty"`
		ExpireTime   *time.Time             `json:"expire_time,omitempty"`
		Error        *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	ambiguous := &sidecarTeamInviteAnswer{sidecarTeamRefusal: *teamMemberInviteAmbiguous()}
	if decodeClientControlJson(body, result) != nil || teamMemberInviteReflectsCredential(body, byJwt) {
		return ambiguous
	}
	if result.Error != nil {
		if result.InviteId != nil || result.InviteBearer != "" || result.ExpireTime != nil || result.Error.Message == "" {
			return ambiguous
		}
		return &sidecarTeamInviteAnswer{sidecarTeamRefusal: sidecarTeamRefusal{
			Code: sidecarTeamCodeRefused, Message: "the server refused the invitation",
		}}
	}
	expires := sidecarTeamMillis(result.ExpireTime)
	if result.InviteId == nil || result.InviteId.id == ([16]byte{}) || expires <= 0 {
		return ambiguous
	}
	invite, err := sidecar.ParseMemberInvite(result.InviteBearer, nil)
	if err != nil {
		return ambiguous
	}
	defer invite.Erase()
	if invite.Fragment() != nil || invite.Bearer() != result.InviteBearer || invite.InviteId() != sidecar.Id(result.InviteId.id) {
		return ambiguous
	}
	return &sidecarTeamInviteAnswer{
		sidecarTeamRefusal: sidecarTeamRefusal{Ok: true}, InviteId: result.InviteId, Invite: result.InviteBearer, ExpireMillis: expires,
	}
}

// Checks decoded strings, including escaped credentials in fields we never publish.
func teamMemberInviteReflectsCredential(body []byte, byJwt string) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		if value, ok := token.(string); ok && strings.Contains(value, byJwt) {
			return true
		}
	}
}

// Encodes a fixed refusal in the invite receipt's public shape.
func refuseTeamMemberInvite(refusal *sidecarTeamRefusal) (string, error) {
	return sidecarTeamJson(&sidecarTeamInviteAnswer{sidecarTeamRefusal: *refusal})
}

// This operation requires a person's network sign-in.
func teamMemberInviteCredentialRefusal() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: "a team invitation requires a person's network sign-in"}
}

// The captured transport cannot admit this operation.
func teamMemberInviteTransportUnavailable() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the team invitation transport is unavailable"}
}

// An admitted write has no confirmed receipt.
func teamMemberInviteAmbiguous() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeAmbiguousInvite, Message: "the invitation may have been created without a receipt"}
}
