//go:build !ios_extension && !js

package sdk

// sidecar_mail_records_team.go -- a custom domain's mail, which the mail records'
// screens change through this Sidecar's Team: it checks the sign-in, the role and
// the DNS host's page itself (sidecar_team_mail_records.go).

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The person's own device changes a custom domain's mail
// (SidecarMailDomainPage.InApp).
const sidecarMailDomainsInApp = false

// See sidecarMailRecordsSource. On a personal network the owner alone may.
func (self *sidecarMailOwnerSource) readMailAdmin(ctx context.Context) (bool, error) {
	book, err := self.readBook(ctx)
	if err != nil {
		return false, err
	}
	if !book.changesMail() {
		return false, nil
	}
	if self.api == nil || sidecarTeamCredentialOf(self.api.signedIn().byJwt).memberId != nil {
		return true, nil
	}
	for _, person := range book.people {
		if person.me {
			return person.role == "owner", nil
		}
	}
	return false, nil
}

// Asks the Team to change the domain, as the person who is signed in. answer is
// set from what it says.
func (self *sidecarMailOwnerSource) askTeamMail(ctx context.Context, request any, answer any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if self.api == nil {
		return &sidecarMailRefusal{code: sidecarTeamCodeCredential}
	}
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	team := self.team()
	requestJson, err := json.Marshal(request)
	if err != nil {
		return err
	}
	var answerJson string
	switch {
	case credential.memberId != nil:
		answerJson, err = team.ChangeMailDomain(credential.memberId.String(), string(requestJson))
	case credential.userId != nil:
		answerJson, err = team.ChangePersonalMailDomain(credential.userId.String(), string(requestJson))
	default:
		return &sidecarMailRefusal{code: sidecarTeamCodeCredential}
	}
	if err != nil {
		return err
	}
	refusal := &struct {
		Ok   bool   `json:"ok"`
		Code string `json:"code"`
	}{}
	if err := json.Unmarshal([]byte(answerJson), refusal); err != nil {
		return err
	}
	if !refusal.Ok {
		return sidecarMailRefusalOfTeam(refusal.Code)
	}
	return json.Unmarshal([]byte(answerJson), answer)
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) switchNetworkMail(ctx context.Context, on bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if self.api == nil {
		return &sidecarMailRefusal{code: sidecarTeamCodeCredential}
	}
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	if refusal := self.team().switchNetworkMail(ctx, credential, on); refusal != nil {
		return sidecarMailRefusalOfTeam(refusal.Code)
	}
	if mail, err := self.mail(ctx); err == nil {
		mail.Book().change()
	}
	return nil
}

// The Team that asks with this screen's own Api.
func (self *sidecarMailOwnerSource) team() *SidecarTeam {
	team := self.owner.Team()
	if team.currentApi() != self.api {
		team.SetApi(self.api)
	}
	return team
}

// A refusal that has no answer may have been done.
func sidecarMailRefusalOfTeam(code string) *sidecarMailRefusal {
	return &sidecarMailRefusal{code: code, unknown: code == sidecarTeamCodeUnavailable || code == sidecarTeamCodeError}
}

// Asks for the review of a mail host, or allows it. The Team refuses a preview
// with any other field.
func (self *sidecarMailOwnerSource) askHost(ctx context.Context, domain string, request map[string]any) (*sidecarDeskMailHost, error) {
	answer := &struct {
		Domain     string `json:"domain"`
		State      string `json:"state"`
		Host       string `json:"host"`
		Owner      string `json:"owner"`
		Challenge  string `json:"challenge"`
		Disclosure string `json:"disclosure"`
	}{}
	if err := self.askTeamMail(ctx, request, answer); err != nil {
		return nil, err
	}
	if answer.Domain != domain {
		return nil, errSidecarMailReadEmpty
	}
	return &sidecarDeskMailHost{
		state: answer.State, host: answer.Host, owner: answer.Owner, challenge: answer.Challenge, disclosure: answer.Disclosure,
	}, nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewHost(ctx context.Context, domain string) (*sidecarDeskMailHost, error) {
	host, err := self.askHost(ctx, domain, map[string]any{"domain": domain, "mail_policy": "preview"})
	if err != nil {
		return nil, sidecarMailTeamReadErrorOf(err)
	}
	return host, nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) allowHost(ctx context.Context, domain string, host *sidecarDeskMailHost) (*sidecarDeskMailHost, error) {
	allowed, err := self.askHost(ctx, domain, map[string]any{
		"domain": domain, "mail_policy": "accept", "accepted": true, "host": host.host, "owner": host.owner, "challenge": host.challenge,
	})
	if err != nil {
		return nil, sidecarMailTeamRefusalOf(err)
	}
	return allowed, nil
}

func (self *sidecarMailOwnerSource) askStep(ctx context.Context, domain string, request map[string]any) (*sidecarDeskPolicyStep, error) {
	answer := &struct {
		Domain    string `json:"domain"`
		Current   string `json:"current"`
		Next      string `json:"next"`
		Challenge string `json:"challenge"`
		Record    string `json:"record"`
	}{}
	if err := self.askTeamMail(ctx, request, answer); err != nil {
		return nil, err
	}
	if answer.Domain != domain {
		return nil, errSidecarMailReadEmpty
	}
	return &sidecarDeskPolicyStep{current: answer.Current, next: answer.Next, challenge: answer.Challenge, record: answer.Record}, nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewStep(ctx context.Context, domain string) (*sidecarDeskPolicyStep, error) {
	step, err := self.askStep(ctx, domain, map[string]any{"domain": domain, "guided_policy": "preview"})
	if err != nil {
		return nil, sidecarMailTeamReadErrorOf(err)
	}
	return step, nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) copyStep(ctx context.Context, domain string, challenge string) (*sidecarDeskPolicyStep, error) {
	step, err := self.askStep(ctx, domain, map[string]any{
		"domain": domain, "guided_policy": "copy", "accepted": true, "challenge": challenge,
	})
	if err != nil {
		return nil, sidecarMailTeamRefusalOf(err)
	}
	return step, nil
}

func (self *sidecarMailOwnerSource) changeDomain(ctx context.Context, domain string, request map[string]any) (*sidecarDeskDomainChange, error) {
	answer := &struct {
		Domain   string                `json:"domain"`
		ApplyUrl string                `json:"apply_url"`
		Provider string                `json:"provider"`
		Records  []*sidecar.MailRecord `json:"records"`
	}{}
	request["domain"] = domain
	if err := self.askTeamMail(ctx, request, answer); err != nil {
		return nil, sidecarMailTeamRefusalOf(err)
	}
	if answer.Domain != domain {
		return nil, sidecarMailTeamRefusalOf(errSidecarMailReadEmpty)
	}
	change := &sidecarDeskDomainChange{provider: answer.Provider, applyUrl: answer.ApplyUrl}
	for _, record := range answer.Records {
		if record == nil {
			return nil, sidecarMailTeamRefusalOf(errSidecarMailReadEmpty)
		}
		change.records = append(change.records, sidecarDeskRecordOf(record))
	}
	return change, nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) domainRecords(ctx context.Context, domain string, groups []string) (*sidecarDeskDomainChange, error) {
	return self.changeDomain(ctx, domain, map[string]any{"groups": groups})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) manageDomain(ctx context.Context, domain string, manage bool) (*sidecarDeskDomainChange, error) {
	return self.changeDomain(ctx, domain, map[string]any{"manage": manage})
}

// The Team's refusals have their own codes, which the mail's do not know.
func sidecarMailTeamRefusalOf(err error) error {
	var refusal *sidecarMailRefusal
	if errors.As(err, &refusal) {
		return refusal
	}
	return sidecarMailRefusalOf(err)
}

func sidecarMailTeamReadErrorOf(err error) error {
	var refusal *sidecarMailRefusal
	if errors.As(err, &refusal) {
		return &sidecarReadError{id: refusal.code, cause: err}
	}
	return sidecarMailReadErrorOf(err)
}
