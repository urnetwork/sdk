//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// What removed devices erased of the conversations, over a record that stands in: the person answers for exactly what
// they were shown, and an open thread reads itself again after it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testHiddenTexts struct {
	stateLock sync.Mutex
	left      bool
	list      *sidecar.RecordHiddenList
	readErr   error
	readCount int
	asked     []sidecar.Id
	// what an answer comes to, and what it does to the record
	shown    *sidecar.RecordShownAgain
	err      error
	answered func(answer string)
	answers  []string
}

var testHiddenTextsLogId, testHiddenTextsPhoneId, testHiddenTextsTabletId = sidecar.Id{0x0c}, sidecar.Id{0xa1}, sidecar.Id{0xa2}

func newTestHiddenTexts() *testHiddenTexts {
	return &testHiddenTexts{
		list: &sidecar.RecordHiddenList{LogId: testHiddenTextsLogId, CanShow: true, Devices: []*sidecar.RecordHiddenDevice{
			{EraserSidecarId: testHiddenTextsPhoneId, EntryIds: []sidecar.Id{{1}, {2}, {3}}, RunCount: 2, Review: "one"},
			{EraserSidecarId: testHiddenTextsTabletId, EntryIds: []sidecar.Id{{4}}, Review: "two"},
		}},
		shown: &sidecar.RecordShownAgain{},
	}
}

func (self *testHiddenTexts) do(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testHiddenTexts) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testHiddenTexts) hidden(ctx context.Context, entryIds []sidecar.Id) (texts *sidecarHiddenTexts, err error) {
	self.do(func() {
		self.readCount += 1
		self.asked = entryIds
		list := *self.list
		texts, err = &sidecarHiddenTexts{list: &list, deviceNames: map[string]string{testHiddenTextsPhoneId.String(): "Old\u202e phone"}}, self.readErr
	})
	return
}

// Notes an answer for the entries of a device, which are hidden no more unless it failed or waits.
func (self *testHiddenTexts) answer(answer string, logId sidecar.Id, entryIds []sidecar.Id, waiting bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers = append(self.answers, fmt.Sprintf("%s %d of %x", answer, len(entryIds), logId[0]))
	if self.err != nil {
		return self.err
	}
	if !waiting {
		self.list.Devices = slices.DeleteFunc(slices.Clone(self.list.Devices), func(device *sidecar.RecordHiddenDevice) bool {
			return slices.Equal(device.EntryIds, entryIds)
		})
		if self.answered != nil {
			self.answered(answer)
		}
	}
	return nil
}

func (self *testHiddenTexts) showAgain(ctx context.Context, logId sidecar.Id, device *sidecar.RecordHiddenDevice) (*sidecar.RecordShownAgain, error) {
	return self.shown, self.answer("show "+device.Review, logId, device.EntryIds, self.shown.Waiting)
}

func (self *testHiddenTexts) erase(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error) {
	return &sidecar.SessionPruned{}, self.answer("erase", *spec.LogId, spec.EntryIds, false)
}

func (self *testHiddenTexts) checkAnswers(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	self.do(func() { got, self.answers = self.answers, nil })
	if !slices.Equal(got, want) {
		t.Fatalf("answered %q, not %q", got, want)
	}
}

func openTestHiddenTexts(ctx context.Context, source *testHiddenTexts, entryIds string, news *sidecarRecordNews) *SidecarHiddenTextsViewController {
	view := newSidecarHiddenTextsViewController(ctx, source, entryIds, defaultSidecarViewSettings())
	view.recordNews = news
	view.Start()
	sidecarViewSettle()
	return view
}

// Each removed device has a row with both answers. Opening the page answers nothing, an answer goes to the entries that
// its row counts, and one for what the person wasn't shown goes nowhere.
func TestHiddenTextsAreAnsweredByThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestHiddenTexts()
		view := openTestHiddenTexts(ctx, source, "", nil)
		defer view.Close()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Rows.Len() != 2 || snapshot.OneMessage || !snapshot.CanShow || snapshot.ActId != "" || snapshot.NoticeId != "" {
			t.Fatalf("it opens as %+v, %+v", snapshot, snapshot.Read)
		}
		phone, tablet := snapshot.Rows.Get(0), snapshot.Rows.Get(1)
		if phone.DeviceName != "Old phone" || phone.ConversationCount != 2 || phone.EntryCount != 3 || phone.ShortId != phone.Key[:8] {
			t.Fatalf("the phone's row is %+v", phone)
		}
		if tablet.DeviceName != "" || tablet.ConversationCount != 0 || tablet.EntryCount != 1 {
			t.Fatalf("the other row is %+v", tablet)
		}
		view.Stop()
		view.Start()
		sidecarViewSettle()
		source.checkAnswers(t)

		view.ShowAgain(phone.Key, "another")
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.NoticeId != SidecarHiddenTextsNoticeChanged {
			t.Fatalf("an answer for another list says %+v", snapshot)
		}
		view.ShowAgain("nobody", phone.Review)
		view.KeepErased(phone.Key, "")
		sidecarViewSettle()
		source.checkAnswers(t)

		view.ShowAgain(phone.Key, phone.Review)
		sidecarViewSettle()
		source.checkAnswers(t, "show one 3 of c")
		if snapshot = view.GetSnapshot(); snapshot.NoticeId != SidecarHiddenTextsNoticeShown || snapshot.NoticeName != "Old phone" || snapshot.NoticeEntryCount != 3 || snapshot.Rows.Len() != 1 {
			t.Fatalf("after they were shown again %+v", snapshot)
		}
		view.KeepErased(tablet.Key, tablet.Review)
		sidecarViewSettle()
		source.checkAnswers(t, "erase 1 of c")
		if snapshot = view.GetSnapshot(); snapshot.NoticeId != SidecarHiddenTextsNoticeErased || snapshot.Rows.Len() != 0 || snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("after they were kept erased %+v, %+v", snapshot, snapshot.Read)
		}
	})
}

// Where this device's word doesn't count the texts can only be kept erased, a refusal says why, and an answer that waits
// for the network leaves its row.
func TestHiddenTextsSayWhyTheyStayHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestHiddenTexts()
		source.list.CanShow = false
		view := openTestHiddenTexts(ctx, source, "", nil)
		defer view.Close()
		row := view.GetSnapshot().Rows.Get(0)
		view.ShowAgain(row.Key, row.Review)
		sidecarViewSettle()
		source.checkAnswers(t)
		source.do(func() { source.list.CanShow = true })
		view.Refresh()
		sidecarViewSettle()
		for _, refusal := range []struct {
			err      error
			noticeId string
			errorId  string
		}{
			{fmt.Errorf("log: %w", sidecar.ErrRecordShowAgainDevice), SidecarHiddenTextsNoticeRefused, SidecarHiddenTextsErrorDevice},
			{sidecar.ErrRecordShowAgainUnconfirmed, SidecarHiddenTextsNoticeRefused, SidecarHiddenTextsErrorNotConfirmed},
			{sidecar.ErrRecordShowAgainChanged, SidecarHiddenTextsNoticeChanged, ""},
			{sidecar.ErrRecordShowAgainNothing, SidecarHiddenTextsNoticeChanged, ""},
			{errors.New("the line went away"), SidecarHiddenTextsNoticeCheck, ""},
		} {
			source.do(func() { source.err = refusal.err })
			view.ShowAgain(row.Key, row.Review)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.NoticeId != refusal.noticeId || snapshot.NoticeErrorId != refusal.errorId || snapshot.Rows.Len() != 2 || snapshot.ActId != "" {
				t.Errorf("%v reads %+v", refusal.err, snapshot)
			}
		}
		source.do(func() { source.err, source.shown = nil, &sidecar.RecordShownAgain{Waiting: true} })
		view.ShowAgain(row.Key, row.Review)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.NoticeId != SidecarHiddenTextsNoticeShownLater || snapshot.Rows.Len() != 2 {
			t.Errorf("an answer that waits reads %+v", snapshot)
		}
	})
}

// A sheet over one message asks for its entries alone. An id that isn't one asks for an entry that no record has, and
// never for everything.
func TestHiddenTextsOfOneMessage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestHiddenTexts()
		view := openTestHiddenTexts(ctx, source, sidecar.Id{1}.String()+","+sidecar.Id{2}.String(), nil)
		defer view.Close()
		if !view.GetSnapshot().OneMessage || !slices.Equal(source.asked, []sidecar.Id{{1}, {2}}) {
			t.Errorf("asked for %v", source.asked)
		}
		other := openTestHiddenTexts(ctx, source, "no id", nil)
		defer other.Close()
		if !other.GetSnapshot().OneMessage || !slices.Equal(source.asked, []sidecar.Id{{}}) {
			t.Errorf("asked for %v", source.asked)
		}
	})
}

// An open thread shows a message again once the person said so, or that it is erased for good, with no word of the app,
// and so do the lists that are shown. One that is stopped reads nothing until it starts.
func TestHiddenTextsAnswerIsReadByTheOpenThread(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 40)
		nodes := thread.runNodes[sidecarTestThreadRunId]
		// two of the person's
		messages := []*sidecarThreadNode{nodes[33], nodes[36]}
		item := messages[0].item
		for _, message := range messages {
			message.item, message.gone, message.hiddenById = nil, SidecarThreadGoneHidden, testHiddenTextsPhoneId.String()
		}
		news := &sidecarRecordNews{}
		app := newSidecarTestThreadApp(t, ctx, thread, smallSidecarThread)
		app.recordNews = news
		app.Start()
		sidecarViewSettle()
		gone := func(message *sidecarThreadNode) string {
			t.Helper()
			for _, row := range app.holder.rows {
				if row.node.entryId != message.entryId {
					continue
				}
				// what an app may act on: an erased message has nothing left to erase
				if want := map[bool]string{false: message.entryId}[row.Gone == SidecarThreadGoneErased]; row.EntryIds != want {
					t.Errorf("the row that reads %q names %q, not %q", row.Gone, row.EntryIds, want)
				}
				return row.Gone
			}
			t.Fatalf("the thread shows no row of entry %s", message.entryId)
			return ""
		}
		for _, message := range messages {
			if gone(message) != SidecarThreadGoneHidden {
				t.Fatalf("the message opens as %q", gone(message))
			}
		}

		source := newTestHiddenTexts()
		source.answered = func(answer string) {
			thread.set(func(*sidecarTestThread) {
				if answer == "erase" {
					messages[1].gone, messages[1].hiddenById = SidecarThreadGoneErased, ""
					return
				}
				messages[0].item, messages[0].gone, messages[0].hiddenById = item, "", ""
			})
		}
		sheet := openTestHiddenTexts(ctx, source, messages[0].entryId, news)
		defer sheet.Close()
		listed := newTestHiddenTexts()
		list := openTestHiddenTexts(ctx, listed, "", news)
		defer list.Close()
		stopped := newTestHiddenTexts()
		closed := openTestHiddenTexts(ctx, stopped, "", news)
		closed.Stop()
		sidecarViewSettle()
		row := sheet.GetSnapshot().Rows.Get(0)
		other := sheet.GetSnapshot().Rows.Get(1)
		sheet.ShowAgain(row.Key, row.Review)
		sidecarViewSettle()
		if gone(messages[0]) != "" || gone(messages[1]) != SidecarThreadGoneHidden {
			t.Errorf("after they were shown again the messages read %q and %q", gone(messages[0]), gone(messages[1]))
		}
		sheet.KeepErased(other.Key, other.Review)
		sidecarViewSettle()
		if gone(messages[1]) != SidecarThreadGoneErased {
			t.Errorf("after it was kept erased the message reads %q", gone(messages[1]))
		}
		if listed.readCount != 3 || stopped.readCount != 1 {
			t.Errorf("the shown list was read %d times and the stopped one %d", listed.readCount, stopped.readCount)
		}
		closed.Close()
		app.Close()
	})
}

// A shown list of sessions reads them again after an act on the record of its Sidecar.
func TestSessionsAreReadAgainAfterAnActOnTheRecord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestSessionsSource()
		news := &sidecarRecordNews{}
		view := newSidecarSessionsViewController(ctx, source, nil, defaultSidecarSessionsSettings())
		view.recordNews = news
		defer view.Close()
		reads := func() int {
			source.stateLock.Lock()
			defer source.stateLock.Unlock()
			count := 0
			for _, call := range source.calls {
				if call == "read" {
					count += 1
				}
			}
			return count
		}
		news.tell(nil)
		sidecarViewSettle()
		if count := reads(); count != 0 {
			t.Fatalf("a list that isn't shown was read %d times", count)
		}
		view.Start()
		sidecarViewSettle()
		before := reads()
		news.tell(nil)
		sidecarViewSettle()
		if after := reads(); after != before+1 {
			t.Errorf("read %d times and then %d", before, after)
		}
	})
}

// The daemon's methods and their fields by the names that `ur` serves them under.
func TestHiddenTextsWireOfTheDaemon(t *testing.T) {
	if sidecarControlMethodRecordHidden != "record.hidden" || sidecarControlMethodRecordHiddenShow != "record.hidden.show" {
		t.Error("the methods have other names")
	}
	data, err := json.Marshal(&sidecarControlRecordHiddenParams{
		Network: "n", Log: "vault", Entries: []sidecar.Id{{1}}, Device: &testHiddenTextsPhoneId, Review: "one",
	})
	want := fmt.Sprintf(`{"network":"n","log":"vault","entries":["%s"],"device":"%s","review":"one"}`, sidecar.Id{1}, testHiddenTextsPhoneId)
	if err != nil || string(data) != want {
		t.Errorf("the params are %s, %v", data, err)
	}
}
