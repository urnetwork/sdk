//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_compose_core.go -- how a message is written and sent on this
// Sidecar's mail (sidecar_mail_compose_view_controller.go).

import (
	"context"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Writes a message (sidecar_mail_compose_view_controller.go) as the member signed
// in to api. Close it with the screen, which keeps what was written.
func (self *Sidecar) OpenMailComposeViewController(api *Api) *SidecarMailComposeViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailComposeViewController(self.ctx, source, desk, self.mailOutboxOf(api, source), defaultSidecarMailComposeSettings())
}

// The Outbox (sidecar_mail_outbox.go) of the member signed in to api. Close it
// with the screen.
func (self *Sidecar) OpenMailOutboxViewController(api *Api) *SidecarMailOutboxViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarMailOutboxViewController(self.ctx, self.mailOutboxOf(api, source), source, defaultSidecarMailOutboxListSettings())
}

func sidecarDraftOf(draft *sidecarDeskDraft) *SidecarDraft {
	list := func(addresses []string) *StringList {
		list := NewStringList()
		list.addAll(addresses...)
		return list
	}
	return &SidecarDraft{
		From: draft.from, To: list(draft.to), Cc: list(draft.cc), Bcc: list(draft.bcc), Subject: draft.subject, Body: draft.text,
		InReplyTo: draft.inReplyTo, References: list(draft.references), ReplySubject: draft.replySubject, category: draft.category, key: draft.key, files: draft.files, AgainMillis: draft.againMillis,
	}
}

// See sidecarMailComposeSource.
func (self *sidecarMailOwnerSource) checkSend(ctx context.Context, draft *sidecarDeskDraft) ([]*sidecarDeskSendCheck, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskSendCheck, error) {
		check, err := mail.backend.checkSend(ctx, sidecarDraftOf(draft))
		if err != nil {
			return nil, err
		}
		if check == nil {
			return nil, errSidecarMailSendEmpty
		}
		checks := []*sidecarDeskSendCheck{}
		for _, domain := range sidecarSendCheckDomainsOf(check).getAll() {
			checks = append(checks, &sidecarDeskSendCheck{
				domain: strings.ToLower(domain.Domain), data: domain.Mode == SidecarSendModeData, byteCount: domain.ByteCount,
				capByteCount: domain.CapByteCount, prediction: domain.Prediction,
				delay: time.Duration(domain.ExpectedDelayMillis) * time.Millisecond, uploadByteCount: domain.UploadByteCount,
			})
		}
		return checks, nil
	})
}

// See sidecarMailOutboxSource.
func (self *sidecarMailOwnerSource) sendMail(ctx context.Context, draft *sidecarDeskDraft, pending func(approvalId string)) (string, error) {
	// the Outbox outlives its Sidecar, so its own ctx names no keychain (sidecar_use.go)
	if user := sidecarViewUserOf(self.owner.ctx); user != nil {
		user.use(ctx, true)
	}
	mail, err := self.mail(ctx)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	sendId, err := func() (string, error) {
		if backend := self.completion(mail); backend != nil && pending != nil {
			// until the approval's own end, the withdrawal or the mail's close
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			defer context.AfterFunc(mail.ctx, cancel)()
			return backend.sendOnApproval(ctx, sidecarDraftOf(draft), func(id sidecar.Id) {
				pending(id.String())
			})
		}
		timeout := mail.settings.CallTimeout
		if 0 < len(draft.files) {
			timeout = mail.settings.SendFilesTimeout
		}
		// the daemon's own bound stands still while the write waits for a key's log, and so does this one
		callCtx, cancel := sidecar.WithRequestTimeout(ctx, nil, timeout)
		defer cancel()
		return mail.backend.send(callCtx, sidecarDraftOf(draft))
	}()
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	return sendId, nil
}

// See sidecarMailOutboxSource.
func (self *sidecarMailOwnerSource) readOutcomes(ctx context.Context, sendId string) ([]*sidecarDeskOutcome, error) {
	id, err := sidecar.ParseId(sendId)
	if err != nil {
		return nil, &sidecarReadError{id: sidecarMailCodeInvalid}
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskOutcome, error) {
		result, err := mail.backend.sendResult(ctx, id)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, errSidecarMailSendEmpty
		}
		return sidecarDeskOutcomesOf(result), nil
	})
}

func sidecarDeskOutcomesOf(result *sidecar.SmtpSendResult) []*sidecarDeskOutcome {
	outcomes := []*sidecarDeskOutcome{}
	for _, domain := range sidecarSendResultDomainsOf(result, time.Now()).getAll() {
		outcomes = append(outcomes, &sidecarDeskOutcome{
			domain: strings.ToLower(domain.Domain), outcome: domain.Outcome, byteCount: domain.ByteCount, capByteCount: domain.CapByteCount,
			retryAtMillis: domain.RetryAtMillis, replyCode: int(domain.ReplyCode), readable: domain.TlsLabel != "",
			uploadByteCount: domain.UploadByteCount, limit: domain.Limit,
			allowable: domain.Outcome == SidecarMailOutcomeTlsRefused && domain.TlsLevel == int32(sidecar.SmtpTlsLevelUnauthenticated),
		})
	}
	return outcomes
}

// See sidecarMailOutboxSource.
func (self *sidecarMailOwnerSource) listenSends(changed func(sendId string)) Sub {
	return self.owner.AddEventListener(sidecarMailSendEvents(changed))
}

type sidecarMailSendEvents func(sendId string)

func (self sidecarMailSendEvents) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventMailSend) && event.SendId != nil {
		self(event.SendId.String())
	}
}
