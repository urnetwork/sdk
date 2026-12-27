//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What removed devices had deleted, over a vault that stands in: the person is asked,
// only their own answer does anything, and what they weren't shown is never answered.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

type testRemovedDeletions struct {
	stateLock  sync.Mutex
	asksItself bool
	reviews    []*sidecar.MailUncheckedReview
	readErr    error
	// what an answer comes to, after waiting
	answered *sidecar.MailUncheckedAnswered
	err      error
	waiting  time.Duration
	answers  []string
	books    []func()
}

func newTestRemovedDeletions() *testRemovedDeletions {
	return &testRemovedDeletions{
		reviews: []*sidecar.MailUncheckedReview{
			{SidecarId: sidecar.Id{0xa1}, Device: "Old\u202e phone", LoginCount: 3, MessageCount: 40, LoginNames: []string{"Bank", "Shop"}, LoginMoreCount: 1, Review: "one"},
			{SidecarId: sidecar.Id{0xa2}, MessageCount: 2, Review: "two"},
			// nothing that an answer could name
			{SidecarId: sidecar.Id{0xa3}, LoginCount: 1},
			nil,
		},
		answered: &sidecar.MailUncheckedAnswered{},
	}
}

func (self *testRemovedDeletions) do(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testRemovedDeletions) listen(book func(), inbox func()) Sub {
	self.do(func() { self.books = append(self.books, book) })
	return newSub(func() {})
}

func (self *testRemovedDeletions) unlocksItself() bool {
	return self.asksItself
}

func (self *testRemovedDeletions) readUnchecked(ctx context.Context) (reviews []*sidecar.MailUncheckedReview, err error) {
	self.do(func() { reviews, err = slices.Clone(self.reviews), self.readErr })
	return
}

func (self *testRemovedDeletions) answerUnchecked(ctx context.Context, sidecarId string, answer sidecar.MailUncheckedAnswer, review string) (answered *sidecar.MailUncheckedAnswered, err error) {
	if err := sidecarViewWait(ctx, self.waiting); err != nil {
		return nil, err
	}
	self.do(func() {
		self.answers = append(self.answers, sidecarId[:2]+" "+string(answer)+" "+review)
		answered, err = self.answered, self.err
		if err == nil && answered.LoginLeftCount == 0 && answered.MessageLeftCount == 0 {
			self.reviews = slices.DeleteFunc(slices.Clone(self.reviews), func(other *sidecar.MailUncheckedReview) bool {
				return other != nil && other.SidecarId.String() == sidecarId
			})
		}
	})
	return
}

func (self *testRemovedDeletions) checkAnswers(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	self.do(func() { got, self.answers = self.answers, nil })
	if !slices.Equal(got, want) {
		t.Fatalf("answered %q, not %q", got, want)
	}
}

func openTestRemovedDeletions(ctx context.Context, source *testRemovedDeletions) *SidecarRemovedDeletionsViewController {
	view := newSidecarRemovedDeletionsViewController(ctx, nil, source, defaultSidecarViewSettings())
	view.Start()
	sidecarViewSettle()
	return view
}

// Of 21 logins 20 are named and one more is told. A name that shows as nothing counts as one more.
func TestRemovedDeletionsSayHowManyMoreLogins(t *testing.T) {
	names := []string{}
	for i := range 20 {
		names = append(names, fmt.Sprintf("Shop %d", i))
	}
	rows := sidecarRemovedDeletionsOf([]*sidecar.MailUncheckedReview{
		{SidecarId: sidecar.Id{0xa1}, LoginCount: 21, LoginNames: names, LoginMoreCount: 1, Review: "one"},
		{SidecarId: sidecar.Id{0xa2}, LoginCount: 21, LoginNames: append([]string{"\u202e"}, names[:19]...), LoginMoreCount: 1, Review: "two"},
		{SidecarId: sidecar.Id{0xa3}, LoginCount: 20, LoginNames: names, Review: "three"},
	})
	told := [][]int64{}
	for _, row := range rows {
		told = append(told, []int64{row.LoginCount, int64(row.LoginNames.Len()), row.LoginMoreCount})
	}
	if want := [][]int64{{21, 20, 1}, {21, 19, 2}, {20, 20, 0}}; !slices.EqualFunc(told, want, slices.Equal[[]int64]) {
		t.Fatalf("logins, names and more: %v, not %v", told, want)
	}
}

func TestRemovedDeletionsAreAnsweredByThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestRemovedDeletions()
		view := openTestRemovedDeletions(ctx, source)
		defer view.Close()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Rows.Len() != 2 || snapshot.ActId != "" || snapshot.UnlockNumber != 0 {
			t.Fatalf("it opens as %+v, %+v", snapshot, snapshot.Read)
		}
		phone, unnamed := snapshot.Rows.Get(0), snapshot.Rows.Get(1)
		if phone.DeviceName != "Old phone" || phone.LoginCount != 3 || phone.MessageCount != 40 || phone.LoginNames.Len() != 2 || phone.LoginMoreCount != 1 || phone.ShortId != phone.Key[:8] {
			t.Fatalf("the phone's row is %+v", phone)
		}
		if unnamed.DeviceName != "" || unnamed.MessageCount != 2 || unnamed.LoginMoreCount != 0 {
			t.Fatalf("the other row is %+v", unnamed)
		}

		// opening it, and opening it again, answers nothing
		view.Stop()
		view.Start()
		sidecarViewSettle()
		source.checkAnswers(t)

		// a delete waits for the device's unlock, and without one does nothing
		view.Delete(phone.Key, phone.Review)
		sidecarViewSettle()
		first := view.GetSnapshot().UnlockNumber
		if first == 0 || view.GetSnapshot().ActId != "" {
			t.Fatalf("a delete asks for no unlock: %+v", view.GetSnapshot())
		}
		source.checkAnswers(t)
		view.Unlocked(first, false)
		sidecarViewSettle()
		view.Unlocked(first, true)
		sidecarViewSettle()
		source.checkAnswers(t)

		// the unlock's own screen can stop this one meanwhile
		view.Delete(phone.Key, phone.Review)
		sidecarViewSettle()
		second := view.GetSnapshot().UnlockNumber
		view.Stop()
		view.Unlocked(first, true)
		source.do(func() { source.answered = &sidecar.MailUncheckedAnswered{LoginCount: 3, MessageCount: 40} })
		view.Unlocked(second, true)
		view.Start()
		sidecarViewSettle()
		source.checkAnswers(t, "a1 delete one")
		snapshot = view.GetSnapshot()
		if snapshot.NoticeId != SidecarRemovedDeletionsNoticeDeleted || snapshot.NoticeName != "Old phone" || snapshot.LoginCount != 3 || snapshot.MessageCount != 40 {
			t.Fatalf("after a delete %+v", snapshot)
		}
		if snapshot.Rows.Len() != 1 || snapshot.Rows.Get(0).Key != unnamed.Key {
			t.Fatalf("%d rows are left", snapshot.Rows.Len())
		}

		// to keep takes no unlock
		view.Keep(unnamed.Key, unnamed.Review)
		sidecarViewSettle()
		source.checkAnswers(t, "a2 keep two")
		if snapshot = view.GetSnapshot(); snapshot.NoticeId != SidecarRemovedDeletionsNoticeKept || snapshot.Rows.Len() != 0 {
			t.Fatalf("after it was kept %+v", snapshot)
		}
		view.DismissNotice()
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.NoticeId != "" || snapshot.NoticeName != "" {
			t.Fatalf("the notice stays: %+v", snapshot)
		}
	})
}

func TestRemovedDeletionsAnswerOnlyWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestRemovedDeletions()
		source.asksItself = true
		view := openTestRemovedDeletions(ctx, source)
		defer view.Close()
		key := view.GetSnapshot().Rows.Get(0).Key

		// more was found since, which the row shows before anybody answers
		source.do(func() {
			source.reviews[0] = &sidecar.MailUncheckedReview{SidecarId: sidecar.Id{0xa1}, Device: "Old phone", LoginCount: 9, Review: "more"}
			source.books[0]()
		})
		sidecarViewSettle()
		view.Delete(key, "one")
		view.Keep(key, "one")
		view.Delete(key, "")
		view.Delete("another", "more")
		sidecarViewSettle()
		source.checkAnswers(t)
		if snapshot := view.GetSnapshot(); snapshot.NoticeId != SidecarRemovedDeletionsNoticeChanged || snapshot.Rows.Get(0).LoginCount != 9 {
			t.Fatalf("a row that changed: %+v", snapshot)
		}

		// one answer at a time, and what holds the vault asks for the unlock itself
		source.do(func() {
			source.waiting = 10 * time.Second
			source.answered = &sidecar.MailUncheckedAnswered{LoginCount: 4, LoginLeftCount: 5}
		})
		view.Delete(key, "more")
		view.Delete(key, "more")
		view.Keep(key, "more")
		time.Sleep(time.Second)
		synctest.Wait()
		if snapshot := view.GetSnapshot(); snapshot.ActId != SidecarRemovedDeletionsActDelete || snapshot.ActKey != key || snapshot.UnlockNumber != 0 {
			t.Fatalf("while it is answered %+v", snapshot)
		}
		sidecarViewSettle()
		source.checkAnswers(t, "a1 delete more")
		if snapshot := view.GetSnapshot(); snapshot.NoticeId != SidecarRemovedDeletionsNoticeDeletedPart || snapshot.LoginLeftCount != 5 || snapshot.Rows.Len() != 2 {
			t.Fatalf("after a part of it went %+v", snapshot)
		}

		for name, c := range map[string]struct {
			err              error
			notice, noticeId string
		}{
			"declined":     {err: &sidecarMailRefusal{code: SidecarUnlockDeclined}, notice: SidecarRemovedDeletionsNoticeRefused, noticeId: SidecarUnlockDeclined},
			"changed":      {err: &sidecarMailRefusal{code: SidecarUnlockChanged}, notice: SidecarRemovedDeletionsNoticeChanged},
			"no answer":    {err: &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true}, notice: SidecarRemovedDeletionsNoticeCheck},
			"another one":  {err: errors.New("lost"), notice: SidecarRemovedDeletionsNoticeCheck},
			"not offered":  {err: sidecarMailRefusalOf(errSidecarMailNotLanded("answer")), notice: SidecarRemovedDeletionsNoticeRefused, noticeId: sidecarMailCodeOf(errSidecarMailNotLanded("answer"))},
			"none came in": {err: sidecarMailRefusalOf(errSidecarMailReadEmpty), notice: SidecarRemovedDeletionsNoticeCheck},
		} {
			source.do(func() { source.err = c.err })
			view.Delete(key, "more")
			sidecarViewSettle()
			source.checkAnswers(t, "a1 delete more")
			if snapshot := view.GetSnapshot(); snapshot.NoticeId != c.notice || snapshot.NoticeErrorId != c.noticeId || snapshot.ActId != "" || snapshot.Rows.Len() != 2 {
				t.Errorf("%s: %+v", name, snapshot)
			}
		}
	})
}

// What can't be read is not known, and never nothing.
func TestRemovedDeletionsThatCannotBeRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestRemovedDeletions()
		source.readErr = errSidecarMailNotLanded("list")
		view := openTestRemovedDeletions(ctx, source)
		defer view.Close()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadFailed || !snapshot.Read.CanRetry || snapshot.Rows.Len() != 0 {
			t.Fatalf("a read that failed: %+v, %+v", snapshot, snapshot.Read)
		}
		source.do(func() { source.readErr, source.reviews = nil, nil })
		view.Refresh()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("with nothing to ask: %+v", snapshot.Read)
		}
	})
}
