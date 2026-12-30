//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam_view_controller_test.go -- Spam in Burner's Mail tools against
// a mailbox of the test's own: what is chosen and refused, the two switches, and
// a report from the notice of a change and from a message in Spam.

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testMailSpam struct {
	*testMailbox
	spam sidecarDeskMailSpam
	// why each model is refused, by its id
	refused  map[string]string
	writeErr error
	// who a report would tell, and what becomes of one
	asksTo string
	report sidecarDeskReport
	writes []string
}

func newTestMailSpam() *testMailSpam {
	return &testMailSpam{
		testMailbox: newTestMailbox(3),
		refused:     map[string]string{},
		report:      sidecarDeskReport{stateId: SidecarMailReportSent},
		spam: sidecarDeskMailSpam{
			hasReports: true, reports: true,
			models: []*sidecarDeskMailSpamModel{
				{kindId: SidecarMailSpamKindFilter},
				{id: SidecarMailSpamModelDevice, kindId: SidecarMailSpamKindDevice, notHereId: SidecarMailSpamModelNotReady},
				{id: "acme-reader", kindId: SidecarMailSpamKindSealed, modelName: "Reader"},
				{id: "other-reader", kindId: SidecarMailSpamKindProvider, modelName: "Reader", providerName: "Other"},
				{id: "gone-reader", kindId: SidecarMailSpamKindProvider, modelName: "Gone", unavailable: true},
			},
		},
	}
}

func (self *testMailSpam) readMailSpam(ctx context.Context) (*sidecarDeskMailSpam, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	spam := self.spam
	return &spam, nil
}

func (self *testMailSpam) write(what string, change func(spam *sidecarDeskMailSpam)) (*sidecarDeskMailSpam, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.writes = append(self.writes, what)
	if err := self.writeErr; err != nil {
		self.writeErr = nil
		return nil, err
	}
	change(&self.spam)
	spam := self.spam
	return &spam, nil
}

func (self *testMailSpam) chooseMailSpamModel(ctx context.Context, id string) (*sidecarDeskMailSpam, error) {
	spam, err := self.write("choose "+id, func(spam *sidecarDeskMailSpam) {
		if self.refused[id] == "" {
			spam.chosenId = id
		}
	})
	if err == nil && self.refused[id] != "" {
		spam.refusedId, spam.disclosureId = self.refused[id], "provider:other"
	}
	return spam, err
}

func (self *testMailSpam) setMailSpamReports(ctx context.Context, reports *bool, providers *bool) (*sidecarDeskMailSpam, error) {
	what := "reports"
	if reports != nil {
		what += fmt.Sprintf(" us %t", *reports)
	}
	if providers != nil {
		what += fmt.Sprintf(" provider %t", *providers)
	}
	return self.write(what, func(spam *sidecarDeskMailSpam) {
		if reports != nil {
			spam.reports, spam.reportsRead = *reports, true
		}
		if providers != nil {
			spam.providers = *providers
		}
	})
}

func (self *testMailSpam) asksSpamReport(ctx context.Context, id string) (*sidecarDeskReportAsk, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return &sidecarDeskReportAsk{to: self.asksTo, noticeSeen: self.spam.reportsRead}, nil
}

func (self *testMailSpam) reportSpam(ctx context.Context, id string) (*sidecarDeskReport, error) {
	if _, err := self.write("report "+id, func(spam *sidecarDeskMailSpam) { spam.reportsRead = true }); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	report := self.report
	return &report, nil
}

func (self *testMailSpam) readSpamReportNotice(ctx context.Context) error {
	_, err := self.write("read", func(spam *sidecarDeskMailSpam) { spam.reportsRead = true })
	return err
}

func (self *testMailSpam) checkWrites(t *testing.T, writes ...string) {
	t.Helper()
	var got []string
	self.do(func() {
		got = self.writes
		self.writes = nil
	})
	if !slices.Equal(got, writes) {
		t.Fatalf("wrote %q, not %q", got, writes)
	}
}

func openTestMailSpam(ctx context.Context, spam *testMailSpam) *SidecarMailSpamViewController {
	view := newSidecarMailSpamViewController(ctx, spam, spam, defaultSidecarViewSettings())
	view.Start()
	sidecarViewSettle()
	return view
}

func (self *SidecarMailSpamSnapshot) testChoice(id string) *SidecarMailSpamChoice {
	for i := range self.Choices.Len() {
		if choice := self.Choices.Get(i); choice.Id == id {
			return choice
		}
	}
	return nil
}

// A model is chosen once, one that is refused says why and leaves the choice, and one that can't be used isn't asked for.
func TestMailSpamChoosesAModel(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		spam := newTestMailSpam()
		view := openTestMailSpam(ctx, spam)
		snapshot := view.GetSnapshot()
		filter, device, gone := snapshot.testChoice(SidecarMailSpamModelNone), snapshot.testChoice(SidecarMailSpamModelDevice), snapshot.testChoice("gone-reader")
		if snapshot.Choices.Len() != 5 || !filter.Selected || filter.CanChoose || snapshot.ChosenId != "" || snapshot.ChosenName != "" {
			t.Fatalf("it opens as %+v, %+v", snapshot, filter)
		}
		if !device.CanChoose || !device.CanGetModel || device.NotHereId != SidecarMailSpamModelNotReady {
			t.Fatalf("the device's own is %+v", device)
		}
		if gone.CanChoose || gone.NotHereId != SidecarMailSpamNotAllowed {
			t.Fatalf("one that can't be used is %+v", gone)
		}

		view.Choose("gone-reader")
		view.Choose("never")
		view.Choose("acme-reader")
		view.Choose("other-reader")
		sidecarViewSettle()
		spam.checkWrites(t, "choose acme-reader")
		if snapshot = view.GetSnapshot(); snapshot.ChosenId != "acme-reader" || snapshot.ChosenName != "Reader" || !snapshot.testChoice("acme-reader").Selected {
			t.Fatalf("chosen it is %+v", snapshot)
		}

		spam.do(func() { spam.refused["other-reader"] = SidecarMailSpamDisclosure })
		view.Choose("other-reader")
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.RefusedModelId != "other-reader" || snapshot.RefusedId != SidecarMailSpamDisclosure || snapshot.DisclosureId != "provider:other" ||
			snapshot.ChosenId != "acme-reader" || snapshot.ErrorId != "" || !snapshot.testChoice("other-reader").CanChoose {
			t.Fatalf("refused it is %+v", snapshot)
		}
		// the disclosure was accepted
		spam.do(func() { delete(spam.refused, "other-reader") })
		view.Choose("other-reader")
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.RefusedId != "" || snapshot.DisclosureId != "" || snapshot.ChosenId != "other-reader" {
			t.Fatalf("asked again it is %+v", snapshot)
		}
		spam.checkWrites(t, "choose other-reader", "choose other-reader")

		// a chosen model that left the catalog still shows, and the filter can be gone back to
		spam.do(func() { spam.spam.models = spam.spam.models[:3] })
		view.Refresh()
		sidecarViewSettle()
		if lost := view.GetSnapshot().testChoice("other-reader"); lost == nil || !lost.Selected || lost.CanChoose || lost.NotHereId != SidecarMailSpamNotAllowed {
			t.Fatalf("one that left is %+v", lost)
		}
		view.Choose(SidecarMailSpamModelNone)
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.ChosenId != "" || snapshot.testChoice("other-reader") != nil {
			t.Fatalf("back at the filter it is %+v", snapshot)
		}
	})
}

// Nothing is reported before the person has read what a report sends, and a change that fails leaves what stands.
func TestMailSpamSetsTheReports(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		spam := newTestMailSpam()
		view := openTestMailSpam(ctx, spam)
		if snapshot := view.GetSnapshot(); !snapshot.Reports || !snapshot.ReportsWait || snapshot.ProviderReports || !snapshot.CanSetReports {
			t.Fatalf("it opens as %+v", snapshot)
		}
		view.SetReports(true)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.Reports || snapshot.ReportsWait {
			t.Fatalf("read it is %+v", snapshot)
		}
		view.SetReports(true)
		view.SetProviderReports(false)
		sidecarViewSettle()
		spam.checkWrites(t, "reports us true")

		spam.do(func() { spam.writeErr = &sidecarMailRefusal{code: "MAIL_SPAM_CHANGED"} })
		view.SetProviderReports(true)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ProviderReports || snapshot.ErrorId != SidecarMailSpamErrorFailed || !snapshot.CanSetReports {
			t.Fatalf("after a failure it is %+v", snapshot)
		}
		view.SetProviderReports(true)
		view.SetReports(false)
		sidecarViewSettle()
		view.SetReports(false)
		sidecarViewSettle()
		spam.checkWrites(t, "reports provider true", "reports provider true", "reports us false")
		if snapshot := view.GetSnapshot(); !snapshot.ProviderReports || snapshot.Reports || snapshot.ReportsWait || snapshot.ErrorId != "" {
			t.Fatalf("at the end it is %+v", snapshot)
		}
	})
}

// A device that reads its mail through its network's receiver has no switches.
func TestMailSpamOnAPairedDeviceHasNoSwitches(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		spam := newTestMailSpam()
		spam.spam.hasReports, spam.spam.reports = false, false
		view := openTestMailSpam(ctx, spam)
		defer view.Close()
		view.SetReports(true)
		view.SetProviderReports(true)
		sidecarViewSettle()
		spam.checkWrites(t)
		if snapshot := view.GetSnapshot(); snapshot.HasReports || snapshot.CanSetReports || snapshot.Reports || snapshot.ReportsWait {
			t.Fatalf("it shows %+v", snapshot)
		}
	})
}

// A message marked as spam is reported by nobody but the person, on the notice that offers it, once, and only while it shows.
func TestMailSpamIsReportedOnlyByATap(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		spam := newTestMailSpam()
		desk := newSidecarMailDesk(ctx, spam, defaultSidecarMailDeskSettings())
		sub := desk.follow(func() {})
		defer sub.Close()
		mail := func(number int) *sidecarDeskMail {
			return &sidecarDeskMail{id: testMailId(number)}
		}
		notice := func() *SidecarMailNotice {
			sidecarViewSettle()
			return desk.current().notice
		}

		desk.flag(SidecarMailChangeSpam, mail(1))
		if now := notice(); now == nil || now.AsksReport || now.ReportState != "" {
			t.Fatalf("one with nobody to tell says %+v", now)
		}
		spam.do(func() { spam.asksTo = SidecarMailReportToUrnetwork })
		desk.flag(SidecarMailChangeArchive, mail(2))
		if now := notice(); now == nil || now.AsksReport {
			t.Fatalf("another change says %+v", now)
		}
		desk.flag(SidecarMailChangeSpam, mail(3))
		now := notice()
		if now == nil || !now.AsksReport || now.ReportTo != SidecarMailReportToUrnetwork || now.ReportNoticeSeen || !now.CanUndo {
			t.Fatalf("one that can be reported says %+v", now)
		}
		spam.checkWrites(t)

		// no: the person read what a report sends, and the next is offered without it
		desk.answerSpamReport(now.Number+1, true)
		desk.answerSpamReport(now.Number, false)
		desk.answerSpamReport(now.Number, true)
		if now = notice(); now.AsksReport || now.ReportState != "" || !now.CanUndo {
			t.Fatalf("after no it says %+v", now)
		}
		spam.checkWrites(t, "read")

		desk.flag(SidecarMailChangeSpam, mail(4))
		if now = notice(); !now.AsksReport || !now.ReportNoticeSeen {
			t.Fatalf("the next one says %+v", now)
		}
		spam.do(func() { spam.writeErr = &sidecarMailRefusal{code: "MAIL_UNAVAILABLE"} })
		desk.answerSpamReport(now.Number, true)
		if now = notice(); !now.AsksReport || now.ReportState != SidecarMailReportFailed || !now.CanUndo {
			t.Fatalf("after a report that failed it says %+v", now)
		}
		desk.answerSpamReport(now.Number, true)
		desk.answerSpamReport(now.Number, true)
		if now = notice(); now.AsksReport || now.ReportState != SidecarMailReportSent || !now.CanUndo {
			t.Fatalf("reported it says %+v", now)
		}
		tap := "report " + testMailId(4)
		spam.checkWrites(t, tap, tap)
	})
}

// Report on a message in Spam asks first, says when there is nobody to tell, and one to a provider waits for the person's approval.
func TestMailSpamReportOnAMessageInSpam(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		spam := newTestMailSpam()
		desk := newSidecarMailDesk(ctx, spam, defaultSidecarMailDeskSettings())
		sub := desk.follow(func() {})
		defer sub.Close()
		notice := func() *SidecarMailNotice {
			sidecarViewSettle()
			return desk.current().notice
		}
		id := testMailId(1)
		desk.tapReport(id)
		if now := notice(); now == nil || now.Change != SidecarMailActReport || now.AsksReport || now.ReportState != SidecarMailReportNobody || now.CanUndo {
			t.Fatalf("with nobody to tell it says %+v", now)
		}
		spam.do(func() {
			spam.asksTo, spam.report = SidecarMailReportToProvider, sidecarDeskReport{stateId: SidecarMailReportWaiting, approvalId: "approval"}
		})
		desk.tapReport(id)
		now := notice()
		if !now.AsksReport || now.ReportTo != SidecarMailReportToProvider {
			t.Fatalf("it says %+v", now)
		}
		number := now.Number
		desk.tapReport(id)
		if now = notice(); now.Number != number {
			t.Fatal("tapped again it asks anew")
		}
		spam.checkWrites(t)
		desk.answerSpamReport(number, true)
		if now = notice(); now.AsksReport || now.ReportState != SidecarMailReportWaiting || now.ReportApprovalId != "approval" {
			t.Fatalf("while the person decides it says %+v", now)
		}
		// approved, the same tap sends it
		spam.do(func() { spam.report = sidecarDeskReport{stateId: SidecarMailReportSent} })
		desk.tapReport(id)
		desk.answerSpamReport(notice().Number, true)
		if now = notice(); now.ReportState != SidecarMailReportSent || now.ReportApprovalId != "" {
			t.Fatalf("approved it says %+v", now)
		}
		spam.checkWrites(t, "report "+id, "report "+id)
	})
}

// A state of the core's report is one of the app's.
func TestMailSpamReportStates(t *testing.T) {
	approvalId := sidecar.NewId()
	for _, test := range []struct {
		result sidecar.MailSpamReportResult
		report sidecarDeskReport
	}{
		{sidecar.MailSpamReportResult{Network: "reported", Provider: "off"}, sidecarDeskReport{stateId: SidecarMailReportSent}},
		{sidecar.MailSpamReportResult{Network: "not_carried", Provider: "reported"}, sidecarDeskReport{stateId: SidecarMailReportSent}},
		{sidecar.MailSpamReportResult{Network: "not_carried", Provider: "pending", ApprovalId: &approvalId}, sidecarDeskReport{stateId: SidecarMailReportWaiting, approvalId: approvalId.String()}},
		{sidecar.MailSpamReportResult{Network: "failed", Provider: "not_carried"}, sidecarDeskReport{stateId: SidecarMailReportFailed}},
		{sidecar.MailSpamReportResult{Network: "refused", Provider: "not_carried"}, sidecarDeskReport{stateId: SidecarMailReportRefused}},
		{sidecar.MailSpamReportResult{Network: "off", Provider: "no_provider"}, sidecarDeskReport{stateId: SidecarMailReportNobody}},
	} {
		if report := sidecarDeskReportOf(&test.result); *report != test.report {
			t.Errorf("%+v is %+v", test.result, report)
		}
	}
}

// Nobody but the machine reads the mail only where the device checked its whole code. Every other protected model names
// the provider that can read it.
func TestSidecarMailSpamSealedOnlyWhereTheWholeCodeIsChecked(t *testing.T) {
	spam := sidecarDeskMailSpamOf(&sidecar.MailSpamResult{Models: []*sidecar.InferModelsEntry{
		{Alias: "whole-reader", Provider: "vault", Kind: sidecar.InferCatalogKindTee, Tier: sidecar.ModelTierEnterprise},
		{Alias: "miner-reader", Provider: "chutes", Kind: sidecar.InferCatalogKindTee, Tier: sidecar.ModelTierLight},
		{Alias: "unlabeled-reader", Provider: "chutes", Kind: sidecar.InferCatalogKindTee},
	}}, nil)
	for i, want := range []struct {
		id           string
		kindId       string
		providerName string
	}{
		{id: "whole-reader", kindId: SidecarMailSpamKindSealed, providerName: "vault"},
		{id: "miner-reader", kindId: SidecarMailSpamKindProvider, providerName: "Chutes"},
		{id: "unlabeled-reader", kindId: SidecarMailSpamKindProvider, providerName: "Chutes"},
	} {
		// after the filter and this device
		if got := spam.models[2+i]; got.id != want.id || got.kindId != want.kindId || got.providerName != want.providerName {
			t.Errorf("%s is read by %q (%s), want %q (%s)", want.id, got.providerName, got.kindId, want.providerName, want.kindId)
		}
	}
}
