//go:build !ios_extension && !js

// One authenticated member's choices for a verified custom domain. No
// provider password or arbitrary record value is accepted from an app.
package sdk

import (
	"context"
	"net/url"
	"slices"
	"strings"
)

// A prepared consent link or copyable records. Neither is proof of DNS service.
type sidecarTeamMailChange struct {
	sidecarTeamRefusal
	Domain   string               `json:"domain"`
	ApplyUrl string               `json:"apply_url,omitempty"`
	Records  []*SidecarMailRecord `json:"records"`
}

// Select signed template groups, or explicitly begin or end managed DMARC.
// The same captured member credential supplies both the check and the request.
func (self *SidecarTeam) ChangeMailDomain(expectedMemberId, requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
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
		_, refusal := self.callMemberRoute(ctx, &expectedMemberId, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			route := "/network/dns/connect"
			if request.Manage != nil {
				route = "/network/dns/dmarc-manage"
			}
			return session.send(ctx, api.apiUrl+route, body)
		}, answer)
		if refusal != nil {
			return self.answer(&sidecarTeamMailChange{}, refusal)
		}
		invalid := answer.Domain != request.Domain || len(answer.Records) == 0 && answer.ApplyUrl == ""
		if answer.ApplyUrl != "" {
			link, err := url.Parse(answer.ApplyUrl)
			invalid = invalid || err != nil || request.Manage != nil || link.Scheme != "https" || link.Hostname() == "" ||
				link.User != nil || link.Fragment != "" || !strings.HasSuffix(link.Path, "/v2/domainTemplates/providers/bringyour.com/services/mail/apply") ||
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
