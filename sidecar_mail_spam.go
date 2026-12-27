//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam.go -- the person's spam model and spam reports in the core
// (DESIGN.md §15.9, mail.spam) for both application backends: in this process, or
// through this computer's daemon, which takes them from the person's app alone.

import (
	"context"
	"errors"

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

func sidecarDeskMailSpamOf(reply *sidecar.MailSpamResult) *sidecarDeskMailSpam {
	spam := &sidecarDeskMailSpam{
		chosenId: reply.Model, notHereId: reply.NotHere, refusedId: reply.Refused, disclosureId: reply.DisclosureId,
		reports: reply.Reports, reportsRead: reply.ReportsRead, providers: reply.Providers,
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
			model.kindId = SidecarMailSpamKindSealed
		case sidecar.InferCatalogKindKey:
			model.kindId = SidecarMailSpamKindKey
		}
		spam.models = append(spam.models, model)
	}
	return spam
}

// See sidecarMailSpamSource. A daemon from before the spam model has none to show.
func (self *sidecarMailOwnerSource) readMailSpam(ctx context.Context) (*sidecarDeskMailSpam, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailSpam, error) {
		reply, err := mail.spamRequest(ctx, &sidecar.MailSpamRequest{Action: "status"})
		var notLanded *sidecarMailNotLandedError
		if errors.As(err, &notLanded) {
			return nil, &sidecarReadError{state: SidecarReadUnavailable, cause: err}
		}
		if err != nil {
			return nil, err
		}
		return sidecarDeskMailSpamOf(reply), nil
	})
}

func (self *sidecarMailOwnerSource) writeMailSpam(ctx context.Context, request *sidecar.MailSpamRequest) (*sidecarDeskMailSpam, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailSpam, error) {
		reply, err := mail.spamRequest(ctx, request)
		if err != nil {
			return nil, err
		}
		return sidecarDeskMailSpamOf(reply), nil
	})
}

// See sidecarMailSpamSource.
func (self *sidecarMailOwnerSource) chooseMailSpamModel(ctx context.Context, id string) (*sidecarDeskMailSpam, error) {
	return self.writeMailSpam(ctx, &sidecar.MailSpamRequest{Action: "choose", Model: &id})
}

// See sidecarMailSpamSource.
func (self *sidecarMailOwnerSource) setMailSpamReports(ctx context.Context, reports *bool, providers *bool) (*sidecarDeskMailSpam, error) {
	return self.writeMailSpam(ctx, &sidecar.MailSpamRequest{Action: "reports", Reports: reports, Providers: providers})
}

// See sidecarMailSpamReportSource. Only what is certain asks: a question that fails is asked with the next spam.
func (self *sidecarMailOwnerSource) asksSpamReport(ctx context.Context, id string) bool {
	asks, err := sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		reply, err := mail.spamRequest(ctx, &sidecar.MailSpamRequest{Action: "asks", Message: id})
		return err == nil && reply.Asks, err
	})
	return err == nil && asks
}

// See sidecarMailSpamReportSource.
func (self *sidecarMailOwnerSource) answerSpamReport(ctx context.Context, id string, report bool) error {
	request := &sidecar.MailSpamRequest{Action: "reports", Reports: &report}
	if report {
		request.Message = id
	}
	_, err := self.writeMailSpam(ctx, request)
	return err
}
