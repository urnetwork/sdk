//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_records_core.go -- what the mail records' screens read and change
// (sidecar_mail_records_view_controller.go): the checked records and the fixes of
// this device through this Sidecar's mail. A custom domain is changed through its
// Team (sidecar_mail_records_team.go).

import (
	"context"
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
func (self *sidecarMailOwnerSource) readNetworkMail(ctx context.Context) (*sidecarNetworkMail, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarNetworkMail, error) {
		backend, ok := mail.backend.(sidecarNetworkMailBackend)
		if !ok {
			return nil, errSidecarMailUnavailable
		}
		return backend.networkMail(ctx)
	})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) turnOnNetworkMail(ctx context.Context, over string) error {
	_, err := sidecarMailOwnerSign(self, ctx, 1, func(ctx context.Context, mail *SidecarMail) (struct{}, error) {
		backend, ok := mail.backend.(sidecarNetworkMailBackend)
		if !ok {
			return struct{}{}, errSidecarMailUnavailable
		}
		return struct{}{}, backend.enableNetworkMail(ctx, over)
	})
	return err
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) receiveMailHere(ctx context.Context) error {
	_, err := sidecarMailOwnerSign(self, ctx, 1, func(ctx context.Context, mail *SidecarMail) (struct{}, error) {
		backend, ok := mail.backend.(sidecarNetworkMailBackend)
		if !ok {
			return struct{}{}, errSidecarMailUnavailable
		}
		return struct{}{}, backend.receiveMailHere(ctx)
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
