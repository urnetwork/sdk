//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam.go -- the person's spam model in the core (DESIGN.md §15.9,
// mail.spam) for both application backends: in this process, or through this
// computer's daemon, which takes it from the person's app alone. The reports beside
// it are sidecar_mail_spam_report.go's.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarMailSpamBackend interface {
	spamRequest(ctx context.Context, request *sidecar.MailSpamRequest) (*sidecar.MailSpamResult, error)
}

// See sidecarMailSpamBackend.
func (self *sidecarMailCoreBackend) spamRequest(ctx context.Context, request *sidecar.MailSpamRequest) (*sidecar.MailSpamResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.SpamRequest(ctx, request)
}

// See sidecarMailSpamBackend.
func (self *sidecarMailRemoteBackend) spamRequest(ctx context.Context, request *sidecar.MailSpamRequest) (*sidecar.MailSpamResult, error) {
	request.Network = self.network()
	var reply *sidecar.MailSpamResult
	if err := self.remote.call(ctx, "mail.spam", request, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "the mail's spam model through its daemon")
	}
	return reply, nil
}

func (self *SidecarMail) spamRequest(ctx context.Context, request *sidecar.MailSpamRequest) (*sidecar.MailSpamResult, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	backend, ok := self.backend.(sidecarMailSpamBackend)
	if !ok {
		return nil, errSidecarMailUnavailable
	}
	reply, err := backend.spamRequest(ctx, request)
	if err == nil && reply == nil {
		err = errSidecarMailReadEmpty
	}
	return reply, err
}

// The page Spam of Mail tools (sidecar_mail_spam_view_controller.go) for the
// member signed in to api. Close it with the screen.
func (self *Sidecar) OpenMailSpamViewController(api *Api) *SidecarMailSpamViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailSpamViewController(self.ctx, source, desk.source, defaultSidecarViewSettings())
}

func sidecarDeskMailSpamOf(reply *sidecar.MailSpamResult, reports *sidecar.MailSpamReportPreference) *sidecarDeskMailSpam {
	spam := &sidecarDeskMailSpam{
		chosenId: reply.Model, notHereId: reply.NotHere, refusedId: reply.Refused, disclosureId: reply.DisclosureId,
	}
	if reports != nil {
		spam.hasReports, spam.reports, spam.reportsRead, spam.providers = true, reports.ToNetwork, reports.NoticeSeen, reports.ToProvider
	}
	device := &sidecarDeskMailSpamModel{id: SidecarMailSpamModelDevice, kindId: SidecarMailSpamKindDevice, notHereId: reply.DeviceNotHere}
	if reply.DeviceModel != nil {
		device.modelName = sidecarModelShownName(reply.DeviceModel, "")
		device.tierId = sidecarModelTierIdOf(reply.DeviceModel.Tier)
	}
	spam.models = append(spam.models, &sidecarDeskMailSpamModel{kindId: SidecarMailSpamKindFilter}, device)
	for _, entry := range reply.Models {
		if entry == nil || entry.Alias == "" {
			continue
		}
		model := &sidecarDeskMailSpamModel{
			id: entry.Alias, kindId: SidecarMailSpamKindProvider, modelName: sidecarModelShownName(entry, ""),
			providerName: sidecarModelProviderName(entry.Provider), tierId: sidecarModelTierIdOf(entry.Tier), unavailable: entry.Unavailable != "",
		}
		if entry.NeedsConnection {
			// once there is one, it can be chosen
			model.notHereId = SidecarMailSpamNotReached
		}
		switch entry.Kind {
		case sidecar.InferCatalogKindTee:
			// only of these does the device's check cover all the code that reads the mail; at the others the provider can still read it
			if entry.Tier == sidecar.ModelTierEnterprise {
				model.kindId = SidecarMailSpamKindSealed
			}
		case sidecar.InferCatalogKindKey:
			model.kindId = SidecarMailSpamKindKey
		}
		spam.models = append(spam.models, model)
	}
	return spam
}

func (self *SidecarMail) spamReports() (sidecarMailSpamReportBackend, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	backend, ok := self.backend.(sidecarMailSpamReportBackend)
	if !ok {
		return nil, errSidecarMailNotLanded("report spam")
	}
	return backend, nil
}

// The page over reply, with the switches of the reports as they stand: none on a device that reads its mail through its network's
// receiver, where they are kept.
func (self *SidecarMail) deskSpamOf(ctx context.Context, reply *sidecar.MailSpamResult) (*sidecarDeskMailSpam, error) {
	backend, err := self.spamReports()
	if err != nil {
		return nil, err
	}
	reports, err := backend.spamReportPreference(ctx)
	switch {
	case err != nil && sidecarMailSpamReportRefusal(err).Code == sidecarMailCodeReportPaired:
		reports = nil
	case err != nil:
		return nil, err
	case reports == nil:
		return nil, errSidecarMailReadEmpty
	}
	return sidecarDeskMailSpamOf(reply, reports), nil
}

// See sidecarMailSpamSource. A daemon from before the spam model has none to show.
// The mailbox of a network's first address stands moments after the address: until then a read waits, for this long at most.
func (self *sidecarMailOwnerSource) readMailSpam(ctx context.Context) (*sidecarDeskMailSpam, error) {
	const askInterval = 500 * time.Millisecond
	const askTimeout = 10 * time.Second
	for end := time.Now().Add(askTimeout); ; {
		spam, err := self.readMailSpamNow(ctx)
		var readError *sidecarReadError
		if !errors.As(err, &readError) || readError.id != sidecarMailCodeUnavailable || !time.Now().Before(end) {
			return spam, err
		}
		if err := sidecarViewWait(ctx, askInterval); err != nil {
			return nil, err
		}
	}
}

func (self *sidecarMailOwnerSource) readMailSpamNow(ctx context.Context) (*sidecarDeskMailSpam, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailSpam, error) {
		reply, err := mail.spamRequest(ctx, &sidecar.MailSpamRequest{Action: "status"})
		var spam *sidecarDeskMailSpam
		if err == nil {
			spam, err = mail.deskSpamOf(ctx, reply)
		}
		var notLanded *sidecarMailNotLandedError
		if errors.As(err, &notLanded) {
			return nil, &sidecarReadError{state: SidecarReadUnavailable, cause: err}
		}
		return spam, err
	})
}

// See sidecarMailSpamSource.
func (self *sidecarMailOwnerSource) chooseMailSpamModel(ctx context.Context, id string) (*sidecarDeskMailSpam, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailSpam, error) {
		reply, err := mail.spamRequest(ctx, &sidecar.MailSpamRequest{Action: "choose", Model: &id})
		if err != nil {
			return nil, err
		}
		return mail.deskSpamOf(ctx, reply)
	})
}

// Changes the switches of the reports, and answers nothing of the page.
func (self *sidecarMailOwnerSource) changeMailSpamReports(ctx context.Context, mail *SidecarMail, update *sidecar.MailSpamReportPreferenceUpdate) error {
	backend, err := mail.spamReports()
	if err != nil {
		return err
	}
	return backend.setSpamReportPreference(ctx, update)
}

// See sidecarMailSpamSource. The switch of the reports to URnetwork has what a report sends under it.
func (self *sidecarMailOwnerSource) setMailSpamReports(ctx context.Context, reports *bool, providers *bool) (*sidecarDeskMailSpam, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailSpam, error) {
		update := &sidecar.MailSpamReportPreferenceUpdate{ToNetwork: reports, ToProvider: providers, NoticeSeen: reports != nil}
		if err := self.changeMailSpamReports(ctx, mail, update); err != nil {
			return nil, err
		}
		reply, err := mail.spamRequest(ctx, &sidecar.MailSpamRequest{Action: "status"})
		if err != nil {
			return nil, err
		}
		return mail.deskSpamOf(ctx, reply)
	})
}

// See sidecarMailSpamReportSource.
func (self *sidecarMailOwnerSource) asksSpamReport(ctx context.Context, id string) (*sidecarDeskReportAsk, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskReportAsk, error) {
		reply, err := mail.spamRequest(ctx, &sidecar.MailSpamRequest{Action: "asks", Message: id})
		if err != nil {
			return nil, err
		}
		return &sidecarDeskReportAsk{to: reply.AsksTo, noticeSeen: reply.NoticeSeen}, nil
	})
}

// See sidecarMailSpamReportSource.
func (self *sidecarMailOwnerSource) reportSpam(ctx context.Context, id string) (*sidecarDeskReport, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskReport, error) {
		backend, err := mail.spamReports()
		if err != nil {
			return nil, err
		}
		result, err := backend.reportSpam(ctx, ref, true)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, errSidecarMailReadEmpty
		}
		mail.Inbox().change()
		return sidecarDeskReportOf(result), nil
	})
}

// One message has one of the two to tell: the state of the other says that it is not its.
func sidecarDeskReportOf(result *sidecar.MailSpamReportResult) *sidecarDeskReport {
	report := &sidecarDeskReport{stateId: SidecarMailReportNobody}
	for _, state := range []string{result.Network, result.Provider} {
		switch state {
		case sidecar.MailSpamReportStateReported:
			report.stateId = SidecarMailReportSent
		case sidecar.MailSpamReportStatePending:
			report.stateId = SidecarMailReportWaiting
		case sidecar.MailSpamReportStateRefused:
			report.stateId = SidecarMailReportRefused
		case sidecar.MailSpamReportStateFailed, sidecar.MailSpamReportStateNotice:
			report.stateId = SidecarMailReportFailed
		}
	}
	if result.ApprovalId != nil {
		report.approvalId = result.ApprovalId.String()
	}
	return report
}

// See sidecarMailSpamReportSource.
func (self *sidecarMailOwnerSource) readSpamReportNotice(ctx context.Context) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		return true, self.changeMailSpamReports(ctx, mail, &sidecar.MailSpamReportPreferenceUpdate{NoticeSeen: true})
	})
	return err
}
