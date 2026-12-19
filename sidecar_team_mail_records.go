//go:build !ios_extension && !js

// One authenticated member's choices for a verified custom domain. No
// provider password or arbitrary record value is accepted from an app.
package sdk

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// A prepared consent link or copyable records. Neither is proof of DNS service.
type sidecarTeamMailChange struct {
	sidecarTeamRefusal
	Domain   string               `json:"domain"`
	ApplyUrl string               `json:"apply_url,omitempty"`
	Provider string               `json:"provider,omitempty"`
	Records  []*SidecarMailRecord `json:"records"`
}

// Select signed template groups, begin or end managed DMARC, review or approve
// the single MTA-STS CNAME, or review or copy a guided DMARC step on the
// enrolled administrator's device. These actions cannot be combined.
// The same captured member credential supplies both the check and the request.
func (self *SidecarTeam) ChangeMailDomain(expectedMemberId, requestJson string) (string, error) {
	return self.changeMailDomain(expectedMemberId, requestJson, false)
}

// On a personal network the owner signs in as a user with no Team membership claim.
// The server must still authorize the current caller and the verified domain.
func (self *SidecarTeam) ChangePersonalMailDomain(expectedUserId, requestJson string) (string, error) {
	return self.changeMailDomain(expectedUserId, requestJson, true)
}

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

// Prepare only an explicit change to the captured identity's own domain.
func (self *SidecarTeam) changeMailDomain(expectedId, requestJson string, personal bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var action struct {
			MailPolicy   json.RawMessage `json:"mail_policy"`
			GuidedPolicy json.RawMessage `json:"guided_policy"`
		}
		if json.Unmarshal([]byte(requestJson), &action) != nil {
			return sidecarTeamJson(sidecarTeamRequestRefusal("Choose one mail action."))
		}
		if action.GuidedPolicy != nil {
			return self.changeGuidedMailPolicy(expectedId, requestJson, personal)
		}
		if action.MailPolicy != nil {
			return self.changeMailPolicy(expectedId, requestJson, personal)
		}
		request := &struct {
			Domain string   `json:"domain"`
			Groups []string `json:"groups,omitempty"`
			Manage *bool    `json:"manage,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		request.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(request.Domain)), ".")
		answer := &sidecarTeamMailChange{}
		if request.Domain == "" || (len(request.Groups) > 0) == (request.Manage != nil) {
			return self.answer(answer, sidecarTeamRequestRefusal("Choose a domain and one mail action."))
		}
		slices.Sort(request.Groups)
		for i, group := range request.Groups {
			if !slices.Contains([]string{"delegate", "dmarc", "managed", "mx"}, group) ||
				i > 0 && request.Groups[i-1] == group || group == "dmarc" && slices.Contains(request.Groups, "managed") {
				return self.answer(answer, sidecarTeamRequestRefusal("Choose valid mail records."))
			}
		}
		body, err := sidecarTeamBody(request)
		if err != nil {
			return "", err
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		session, credential, refusal := self.mailDomainSession(expectedId, personal)
		if refusal != nil {
			return self.answer(&sidecarTeamMailChange{}, refusal)
		}
		current := func() bool {
			return self.currentApi() == session.api && session.api.networkTargetCurrent(session.target)
		}
		changed := &sidecarTeamRefusal{Code: sidecarTeamCodeSessionChanged, Message: "the network sign-in changed"}
		if !current() {
			return self.answer(&sidecarTeamMailChange{}, changed)
		}
		_, refusal = self.callCapturedRoute(ctx, session, credential, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			route := "/network/dns/connect"
			if request.Manage != nil {
				route = "/network/dns/dmarc-manage"
			}
			return session.send(ctx, api.apiUrl+route, body)
		}, answer)
		if refusal != nil {
			return self.answer(&sidecarTeamMailChange{}, refusal)
		}
		if !current() {
			return self.answer(&sidecarTeamMailChange{}, changed)
		}
		invalid := answer.Domain != request.Domain || (len(answer.Records) == 0) == (answer.ApplyUrl == "") ||
			len(answer.Provider) > self.settings.MailDnsProviderNameMaxBytes || strings.ContainsAny(answer.Provider, "\r\n\t")
		if answer.ApplyUrl != "" {
			link, err := url.Parse(answer.ApplyUrl)
			invalid = invalid || err != nil || request.Manage != nil || link.Scheme != "https" || link.Hostname() == "" ||
				link.User != nil || link.Fragment != "" || !strings.HasSuffix(link.Path, "/v2/domainTemplates/providers/bringyour.com/services/mail/apply") ||
				len(link.Query()["domain"]) != 1 || len(link.Query()["groupId"]) != 1 || len(link.Query()["sig"]) != 1 ||
				link.Query().Get("domain") != request.Domain || link.Query().Get("groupId") != strings.Join(request.Groups, ",") || link.Query().Get("sig") == ""
		}
		for _, row := range answer.Records {
			if row == nil || row.Replacement != "" || row.Want == "" || row.Type == "" || !strings.HasSuffix("."+row.Owner, "."+request.Domain+".") {
				invalid = true
			}
		}
		if invalid {
			return self.answer(&sidecarTeamMailChange{}, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "Check this domain again."})
		}
		return self.answer(answer, nil)
	})
}
