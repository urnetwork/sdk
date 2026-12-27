//go:build !ios_extension && (!js || sidecar_page)

// Burner's spam report (DESIGN-UI.md B18 and B20; DESIGN.md §15.9's Mail tool 3, §21.8; QD-1768, QD-1819; MAIL-6,
// DEC-4): three calls on the inbox beside sidecar_mail_inbox.go's, over SidecarMail's read backend, the core's MailClient
// in process or ur daemon's mail.report_ methods, which call it, so both answer alike.
//
//	ReportSpam(id, noticeSeen)      A confirmed tap on a received message at one of the person's inboxes or groups. The
//	                                message becomes their spam, as Flag's verdict does, and is reported as their switches
//	                                say. Answers {"ok": true, "report": {"network", "provider", "approval_id",
//	                                "notice"}}: a state for URnetwork's spam controls and one for the sender's provider,
//	                                each reported, off, notice, not_carried, no_provider, pending, refused or failed. notice
//	                                means nothing was sent: the app shows the "notice" text beside it, and calls again
//	                                with noticeSeen once the person has read it. pending waits for the approval named,
//	                                and the same call after it sends. failed may be called again
//	SpamReportSettings()            The person's switches and the text to show beside them: {"ok": true, "settings":
//	                                {"to_network", "to_provider", "notice_seen", "notice"}}
//	SetSpamReportSettings(json)     {"to_network", "to_provider", "notice_seen"}: changes the switches given, and with
//	                                notice_seen true keeps that the person read the notice. Answers {"ok": true}
//
// A refusal answers {"ok": false, "code", "message"}: MAIL_REPORT_SCOPE for a message of a category, a sent copy or a
// member's mail, MAIL_REPORT_PAIRED on a device that reads its mail through its network's receiver, else SidecarMail's
// codes. A list's "reported" says a message's report was sent (B20).
//
// Every call is the person's act: the local backend calls the core confirmed, and the remote one sends the daemon's
// Confirm methods confirmed, the bound call being the person's tap in the app's UI (D-CORE-13). An answer names no
// address, domain or header (I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The control methods the remote backend calls, as cli's daemon_mail_spam_report.go names them.
const (
	sidecarControlMethodMailReportSpam        = "mail.report_spam"
	sidecarControlMethodMailReportSettings    = "mail.report_settings"
	sidecarControlMethodMailReportSettingsSet = "mail.report_settings.set"
)

// The refusal codes a report adds to SidecarMail's. A format value: apps read them.
const (
	// The message is not a received message at one of the person's inbox or group addresses.
	sidecarMailCodeReportScope = "MAIL_REPORT_SCOPE"
	// This device reads its mail through the network's receiver, where the report is made.
	sidecarMailCodeReportPaired = "MAIL_REPORT_PAIRED"
)

// The core's refusals by their codes; the remote backend's arrive as the daemon's text, which holds the error's own.
var sidecarMailSpamReportCodes = []struct {
	err  error
	code string
}{
	{err: sidecar.ErrMailSpamReportConfirmation, code: sidecarMailCodeRefused},
	{err: sidecar.ErrMailSpamReportScope, code: sidecarMailCodeReportScope},
	{err: sidecar.ErrMailSpamReportPaired, code: sidecarMailCodeReportPaired},
}

// What a backend that reports spam answers.
type sidecarMailSpamReportBackend interface {
	reportSpam(ctx context.Context, ref sidecar.MailMessageRef, noticeSeen bool) (*sidecar.MailSpamReportResult, error)
	spamReportPreference(ctx context.Context) (*sidecar.MailSpamReportPreference, error)
	setSpamReportPreference(ctx context.Context, update *sidecar.MailSpamReportPreferenceUpdate) error
}

// One answer of the three calls.
type sidecarMailInboxSpamReportAnswer struct {
	Ok       bool                              `json:"ok"`
	Code     string                            `json:"code,omitempty"`
	Message  string                            `json:"message,omitempty"`
	Report   *sidecar.MailSpamReportResult     `json:"report,omitempty"`
	Settings *sidecar.MailSpamReportPreference `json:"settings,omitempty"`
}

// The answer of a refusal: its own code, else SidecarMail's.
func sidecarMailSpamReportRefusal(err error) *sidecarMailInboxSpamReportAnswer {
	answer := &sidecarMailInboxSpamReportAnswer{Code: sidecarMailCodeOf(err), Message: err.Error()}
	var refusal *sidecarControlError
	remote := errors.As(err, &refusal)
	for _, named := range sidecarMailSpamReportCodes {
		if errors.Is(err, named.err) || (remote && strings.Contains(refusal.Message, named.err.Error())) {
			answer.Code = named.code
			break
		}
	}
	return answer
}

// Runs one of the three calls on a backend that has them.
func (self *SidecarMailInbox) answerSpamReport(acts bool, call func(ctx context.Context, backend sidecarMailSpamReportBackend) (*sidecarMailInboxSpamReportAnswer, error)) (string, error) {
	return self.answer(acts, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
		reports, ok := backend.(sidecarMailSpamReportBackend)
		if !ok {
			return sidecarMailSpamReportRefusal(errSidecarMailNotLanded("report spam")), false
		}
		answer, err := call(ctx, reports)
		if err != nil {
			return sidecarMailSpamReportRefusal(err), false
		}
		answer.Ok = true
		return answer, true
	})
}

// Marks the message as the person's spam and reports it as their switches say (the file's comment). noticeSeen says the
// person read the notice before this tap.
func (self *SidecarMailInbox) ReportSpam(messageId string, noticeSeen bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ref, err := sidecar.ParseMailMessageRef(messageId)
		if err != nil {
			return sidecarMailBookJson(&sidecarMailInboxSpamReportAnswer{Code: sidecarMailCodeInvalid, Message: err.Error()})
		}
		return self.answerSpamReport(true, func(ctx context.Context, backend sidecarMailSpamReportBackend) (*sidecarMailInboxSpamReportAnswer, error) {
			result, err := backend.reportSpam(ctx, ref, noticeSeen)
			if err == nil && result == nil {
				err = errSidecarMailReadEmpty
			}
			return &sidecarMailInboxSpamReportAnswer{Report: result}, err
		})
	})
}

// The person's reporting switches and the notice beside them (the file's comment).
func (self *SidecarMailInbox) SpamReportSettings() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.answerSpamReport(false, func(ctx context.Context, backend sidecarMailSpamReportBackend) (*sidecarMailInboxSpamReportAnswer, error) {
			preference, err := backend.spamReportPreference(ctx)
			if err == nil && preference == nil {
				err = errSidecarMailReadEmpty
			}
			return &sidecarMailInboxSpamReportAnswer{Settings: preference}, err
		})
	})
}

// Changes the person's reporting switches, only the ones given (the file's comment).
func (self *SidecarMailInbox) SetSpamReportSettings(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		update := &sidecar.MailSpamReportPreferenceUpdate{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, update) != nil {
			return "", errSidecarMailBookRequest
		}
		return self.answerSpamReport(false, func(ctx context.Context, backend sidecarMailSpamReportBackend) (*sidecarMailInboxSpamReportAnswer, error) {
			return &sidecarMailInboxSpamReportAnswer{}, backend.setSpamReportPreference(ctx, update)
		})
	})
}

// See sidecarMailSpamReportBackend: the person's tap in the app's UI, which reaches the core confirmed.
func (self *sidecarMailCoreBackend) reportSpam(ctx context.Context, ref sidecar.MailMessageRef, noticeSeen bool) (*sidecar.MailSpamReportResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.ReportSpam(ctx, ref, &sidecar.MailSpamReportArgs{Confirmed: true, NoticeSeen: noticeSeen})
}

// See sidecarMailSpamReportBackend.
func (self *sidecarMailCoreBackend) spamReportPreference(ctx context.Context) (*sidecar.MailSpamReportPreference, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.SpamReportPreference(ctx)
}

// See sidecarMailSpamReportBackend.
func (self *sidecarMailCoreBackend) setSpamReportPreference(ctx context.Context, update *sidecar.MailSpamReportPreferenceUpdate) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.SetSpamReportPreference(ctx, update)
}

// The report's and the change's params, as cli's daemon_mail_spam_report.go names them.
type sidecarControlMailReportSpamParams struct {
	Network    string `json:"network,omitempty"`
	Id         string `json:"id"`
	NoticeSeen bool   `json:"notice_seen,omitempty"`
}

type sidecarControlMailReportSettingsSetParams struct {
	Network string `json:"network,omitempty"`
	sidecar.MailSpamReportPreferenceUpdate
}

// See sidecarMailSpamReportBackend: the daemon's Confirm method sent confirmed, the bound call being the person's tap. On a
// session of its own, as a send is and as the settings' change below, since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) reportSpam(ctx context.Context, ref sidecar.MailMessageRef, noticeSeen bool) (*sidecar.MailSpamReportResult, error) {
	var result *sidecar.MailSpamReportResult
	params := &sidecarControlMailReportSpamParams{Network: self.network(), Id: ref.String(), NoticeSeen: noticeSeen}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailReportSpam, params, true, &result); err != nil {
		return nil, sidecarMailRemoteErr(err, "report spam through its daemon")
	}
	return result, nil
}

// See sidecarMailSpamReportBackend: the followed network's, as inboxSettings reads its own.
func (self *sidecarMailRemoteBackend) spamReportPreference(ctx context.Context) (*sidecar.MailSpamReportPreference, error) {
	selection, err := self.inboxSettingsSelection(ctx)
	if err != nil {
		return nil, err
	}
	var preference *sidecar.MailSpamReportPreference
	params := &sidecarControlMailParams{Network: selection.network}
	err = self.remote.call(ctx, sidecarControlMethodMailReportSettings, params, true, &preference)
	if selection != self.networkSelection() {
		return nil, errSidecarMailUnavailable
	}
	if err != nil {
		return nil, sidecarMailRemoteErr(err, "read spam report settings through its daemon")
	}
	return preference, nil
}

// See sidecarMailSpamReportBackend.
func (self *sidecarMailRemoteBackend) setSpamReportPreference(ctx context.Context, update *sidecar.MailSpamReportPreferenceUpdate) error {
	selection, err := self.inboxSettingsSelection(ctx)
	if err != nil {
		return err
	}
	params := &sidecarControlMailReportSettingsSetParams{Network: selection.network, MailSpamReportPreferenceUpdate: *update}
	err = sidecarCallApart(ctx, self.remote, sidecarControlMethodMailReportSettingsSet, params, true, nil)
	if selection != self.networkSelection() {
		return errSidecarMailUnavailable
	}
	return sidecarMailRemoteErr(err, "change spam report settings through its daemon")
}
