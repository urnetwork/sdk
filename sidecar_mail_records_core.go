//go:build !ios_extension && !js

package sdk

// sidecar_mail_records_core.go -- what the mail records' screens read and change
// (sidecar_mail_records_view_controller.go): the checked records and the fixes of
// this device through this Sidecar's mail, and a custom domain through its Team,
// which checks the sign-in, the role and the DNS host's page itself
// (sidecar_team_mail_records.go).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The mail records (sidecar_mail_records_view_controller.go) for the member signed
// in to api: Burner settings, or with ShowDomain a Team's domain. Close it with
// the screen.
func (self *Sidecar) OpenMailRecordsViewController(api *Api) *SidecarMailRecordsViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailRecordsViewController(self.ctx, source, desk, defaultSidecarMailRecordsSettings())
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) readNetworkMail(ctx context.Context) (string, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		backend, ok := mail.backend.(sidecarNetworkMailBackend)
		if !ok {
			return "", errSidecarMailUnavailable
		}
		return backend.networkMail(ctx, false)
	})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) turnOnNetworkMail(ctx context.Context) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		backend, ok := mail.backend.(sidecarNetworkMailBackend)
		if !ok {
			return "", errSidecarMailUnavailable
		}
		state, err := backend.networkMail(ctx, true)
		if err == nil && state != SidecarNetworkMailOn {
			err = errSidecarMailReadEmpty
		}
		return state, err
	})
	return err
}

func sidecarDeskRecordsOf(ctx context.Context, mail *SidecarMail, request *sidecar.MailRecordsRequest) (*sidecarDeskRecords, error) {
	backend, ok := mail.backend.(sidecarMailRecordsBackend)
	if !ok {
		return nil, errSidecarMailUnavailable
	}
	answer, err := backend.mailRecords(ctx, request)
	if err != nil {
		return nil, err
	}
	if answer == nil {
		return nil, errSidecarMailReadEmpty
	}
	records := &sidecarDeskRecords{fixes: answer.Fixes}
	if request.Action == "preview" {
		records.reviewId = answer.Preview
	}
	for _, domain := range answer.Domains {
		if domain == nil {
			return nil, errSidecarMailReadEmpty
		}
		own := &sidecarDeskDomain{
			domain: strings.TrimSuffix(domain.Domain, "."), kind: domain.Kind, prompt: domain.Prompt, device: domain.Device,
			checkedMillis: domain.Checked, departedMillis: domain.Departed, management: domain.Management, stage: domain.Stage,
			sinceMillis: domain.Since, hold: domain.Hold,
		}
		if own.domain == "" || records.domain(own.domain) != nil {
			// two of one name could not be told apart
			return nil, errSidecarMailReadEmpty
		}
		for _, record := range domain.Records {
			if record == nil {
				return nil, errSidecarMailReadEmpty
			}
			own.records = append(own.records, sidecarDeskRecordOf(record))
		}
		for _, event := range domain.History {
			if event != nil {
				own.events = append(own.events, &sidecarDeskRecordEvent{owner: event.Owner, kind: event.Type, action: event.Action, timeMillis: event.Time})
			}
		}
		records.domains = append(records.domains, own)
	}
	return records, nil
}

func sidecarDeskRecordOf(record *sidecar.MailRecord) *sidecarDeskRecord {
	return &sidecarDeskRecord{
		owner: record.Owner, kind: record.Type, state: record.State, want: record.Want, have: record.Have, replacement: record.Replacement,
	}
}

func (self *sidecarMailOwnerSource) recordsRead(ctx context.Context, action string) (*sidecarDeskRecords, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskRecords, error) {
		return sidecarDeskRecordsOf(ctx, mail, &sidecar.MailRecordsRequest{Action: action})
	})
}

func (self *sidecarMailOwnerSource) recordsWrite(ctx context.Context, request *sidecar.MailRecordsRequest) (*sidecarDeskRecords, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskRecords, error) {
		if request.Action != "check" && request.Preview == "" {
			return nil, sidecar.ErrMailRecordsApproval
		}
		return sidecarDeskRecordsOf(ctx, mail, request)
	})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) readRecords(ctx context.Context, refresh bool) (*sidecarDeskRecords, error) {
	if refresh {
		return self.recordsRead(ctx, "refresh")
	}
	return self.recordsRead(ctx, "read")
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewFix(ctx context.Context) (*sidecarDeskRecords, error) {
	return self.recordsRead(ctx, "preview")
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) checkRecords(ctx context.Context) (*sidecarDeskRecords, error) {
	return self.recordsWrite(ctx, &sidecar.MailRecordsRequest{Action: "check"})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) applyFix(ctx context.Context, reviewId string) (*sidecarDeskRecords, error) {
	return self.recordsWrite(ctx, &sidecar.MailRecordsRequest{Action: "apply", Preview: reviewId})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) replaceKey(ctx context.Context, replacement string) (*sidecarDeskRecords, error) {
	return self.recordsWrite(ctx, &sidecar.MailRecordsRequest{Action: "replace", Preview: replacement})
}

// See sidecarMailRecordsSource. On a personal network the owner alone may.
func (self *sidecarMailOwnerSource) readMailAdmin(ctx context.Context) (bool, error) {
	book, err := self.readBook(ctx)
	if err != nil {
		return false, err
	}
	if !book.changesMail() {
		return false, nil
	}
	if self.api == nil || sidecarTeamCredentialOf(self.api.networkCredential()).memberId != nil {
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
	team := self.owner.Team()
	if team.currentApi() != self.api {
		team.SetApi(self.api)
	}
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
		return &sidecarMailRefusal{code: refusal.Code, unknown: refusal.Code == sidecarTeamCodeUnavailable || refusal.Code == sidecarTeamCodeError}
	}
	return json.Unmarshal([]byte(answerJson), answer)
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
