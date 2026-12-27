//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam_view_controller_test.go -- Spam in Burner's Mail tools against
// a mailbox of the test's own: what is chosen and refused, the two switches, and
// the question before the first report.

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

type testMailSpam struct {
	*testMailbox
	spam sidecarDeskMailSpam
	// why each model is refused, by its id
	refused  map[string]string
	writeErr error
	asks     bool
	writes   []string
}

func newTestMailSpam() *testMailSpam {
	return &testMailSpam{
		testMailbox: newTestMailbox(3),
		refused:     map[string]string{},
		spam: sidecarDeskMailSpam{
			reports: true,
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

func (self *testMailSpam) asksSpamReport(ctx context.Context, id string) bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.asks
}

func (self *testMailSpam) answerSpamReport(ctx context.Context, id string, report bool) error {
	_, err := self.write(fmt.Sprintf("answer %s %t", id, report), func(spam *sidecarDeskMailSpam) {
		self.asks = false
	})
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

// The notice of the first spam that would be reported asks, once, and only while it shows.
func TestMailSpamAsksBeforeTheFirstReport(t *testing.T) {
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
		if now := notice(); now == nil || now.AsksReport {
			t.Fatalf("one that isn't reported says %+v", now)
		}
		spam.do(func() { spam.asks = true })
		desk.flag(SidecarMailChangeArchive, mail(2))
		if now := notice(); now == nil || now.AsksReport {
			t.Fatalf("another change says %+v", now)
		}
		desk.flag(SidecarMailChangeSpam, mail(3))
		now := notice()
		if now == nil || !now.AsksReport || !now.CanUndo {
			t.Fatalf("one that would be says %+v", now)
		}
		spam.do(func() { spam.writeErr = &sidecarMailRefusal{code: "MAIL_SPAM_CHANGED"} })
		desk.answerSpamReport(now.Number+1, true)
		desk.answerSpamReport(now.Number, true)
		if now = notice(); !now.AsksReport {
			t.Fatalf("after an answer that failed it says %+v", now)
		}
		desk.answerSpamReport(now.Number, true)
		desk.answerSpamReport(now.Number, false)
		if now = notice(); now.AsksReport || !now.CanUndo {
			t.Fatalf("answered it says %+v", now)
		}
		answer := "answer " + testMailId(3) + " true"
		spam.checkWrites(t, answer, answer)
	})
}
