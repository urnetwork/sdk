//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_inbox_edit_view_controller_test.go -- Edit inbox against a mailbox
// of the test's own: that only what the person changed is saved, and that Delete
// is made once, for the address that was confirmed, and never for admin@, an
// agent's or a group.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

const (
	testMailWork  = "work@net.example"
	testMailRobot = "helper@net.example"
)

// A mailbox whose inbox settings change, and whose addresses are deleted.
type testMailInboxes struct {
	*testMailbox
	// what an act answers; it is made all the same where made is true
	writeErr error
	made     bool
	waiting  time.Duration
	writes   []string
}

func newTestMailInboxes() *testMailInboxes {
	self := &testMailInboxes{testMailbox: newTestMailbox(0)}
	taken := sidecarDeskPreference{inAllInboxes: true, notify: true}
	self.book.addresses = append(self.book.addresses,
		&sidecarDeskAddress{address: testMailWork, kind: sidecarDeskKindId, known: true, mine: true, sidecarDeskPreference: taken},
		&sidecarDeskAddress{address: testMailRobot, kind: sidecarDeskKindAgent, known: true, mine: true, sidecarDeskPreference: taken},
		&sidecarDeskAddress{address: "dana@net.example", kind: sidecarDeskKindId, known: true, sidecarDeskPreference: taken},
	)
	return self
}

// Puts another book in place of the one there is, with its addresses changed.
func (self *testMailInboxes) setAddresses(change func(addresses []*sidecarDeskAddress) []*sidecarDeskAddress) {
	self.do(func() {
		book := *self.book
		addresses := []*sidecarDeskAddress{}
		for _, address := range book.addresses {
			copied := *address
			addresses = append(addresses, &copied)
		}
		book.addresses = change(addresses)
		self.book = &book
	})
}

func (self *testMailInboxes) write(ctx context.Context, what string, change func()) error {
	var delay time.Duration
	self.do(func() {
		self.presses = append(self.presses, ctx)
		self.writes = append(self.writes, what)
		delay = self.waiting
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	var err error
	made := false
	self.do(func() {
		err = self.writeErr
		made = err == nil || self.made
	})
	if made {
		change()
	}
	return err
}

func (self *testMailInboxes) setPreference(ctx context.Context, address string, change *sidecarDeskPreferenceChange) error {
	what := "set " + address
	if change.displayName != nil {
		what += fmt.Sprintf(" name=%q", *change.displayName)
	}
	if change.inAllInboxes != nil {
		what += fmt.Sprintf(" all=%t", *change.inAllInboxes)
	}
	return self.write(ctx, what, func() {
		self.setAddresses(func(addresses []*sidecarDeskAddress) []*sidecarDeskAddress {
			for _, held := range addresses {
				if held.address == address {
					if change.displayName != nil {
						held.displayName = *change.displayName
					}
					if change.inAllInboxes != nil {
						held.inAllInboxes = *change.inAllInboxes
					}
				}
			}
			return addresses
		})
	})
}

func (self *testMailInboxes) deleteInbox(ctx context.Context, address string) error {
	return self.write(ctx, "delete "+address, func() { self.dropAddress(address) })
}

func (self *testMailInboxes) dropAddress(address string) {
	self.setAddresses(func(addresses []*sidecarDeskAddress) []*sidecarDeskAddress {
		return slices.DeleteFunc(addresses, func(held *sidecarDeskAddress) bool { return held.address == address })
	})
}

func (self *testMailInboxes) checkWrites(t *testing.T, writes ...string) {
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

func openTestMailInboxEdit(ctx context.Context, inboxes *testMailInboxes, address string) *SidecarMailInboxEditViewController {
	desk := newSidecarMailDesk(ctx, inboxes, defaultSidecarMailDeskSettings())
	edit := newSidecarMailInboxEditViewController(ctx, inboxes, desk, defaultSidecarMailInboxEditSettings())
	edit.ShowInbox(address)
	edit.Start()
	sidecarViewSettle()
	return edit
}

func TestMailInboxEditOfEachKind(t *testing.T) {
	for _, test := range []struct {
		address string
		kind    string
		edits   bool
		deletes bool
	}{
		{testMailSam, SidecarMailInboxOwn, true, true},
		{testMailWork, SidecarMailInboxOwn, true, true},
		{testMailAdmin, SidecarMailInboxAdmin, true, false},
		{testMailRobot, SidecarMailInboxAgent, true, false},
		{testMailFamily, SidecarMailInboxGroup, true, false},
		// another person's, and none
		{"dana@net.example", "", false, false},
		{"nobody@net.example", "", false, false},
	} {
		t.Run(test.address, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				inboxes := newTestMailInboxes()
				edit := openTestMailInboxEdit(ctx, inboxes, test.address)
				snapshot := edit.GetSnapshot()
				if snapshot.Kind != test.kind || snapshot.CanEdit != test.edits || snapshot.CanDelete != test.deletes || snapshot.Only || snapshot.CanSave ||
					(snapshot.Read.State == SidecarReadContent) != test.edits {
					t.Fatalf("it is %+v, %+v", snapshot, snapshot.Read)
				}
				if !test.deletes {
					edit.Delete(test.address)
					sidecarViewSettle()
					inboxes.checkWrites(t)
				}
			})
		})
	}
}

func TestMailInboxEditSavesWhatChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		inboxes := newTestMailInboxes()
		edit := openTestMailInboxEdit(ctx, inboxes, testMailWork)
		first := edit.GetSnapshot()
		edit.EditName("  Work ")
		testMailSettle()
		// the field is the person's while they type
		if snapshot := edit.GetSnapshot(); snapshot.Name != "  Work " || snapshot.FillNumber != first.FillNumber || !snapshot.CanSave {
			t.Fatalf("typed, it is %+v", snapshot)
		}
		// nor does a book take it from them
		inboxes.setAddresses(func(addresses []*sidecarDeskAddress) []*sidecarDeskAddress {
			for _, held := range addresses {
				held.known = false
			}
			return addresses
		})
		inboxes.tell(true)
		testMailSettle()
		if snapshot := edit.GetSnapshot(); snapshot.Name != "  Work " || !snapshot.CanSave {
			t.Fatalf("after a new book it is %+v", snapshot)
		}
		edit.Save()
		edit.Save()
		testMailSettle()
		inboxes.checkWrites(t, `set work@net.example name="Work"`)
		if snapshot := edit.GetSnapshot(); snapshot.Name != "Work" || snapshot.FillNumber == first.FillNumber || snapshot.CanSave ||
			snapshot.Act != SidecarMailInboxActSave || snapshot.Task.State != SidecarMailTaskDone {
			t.Fatalf("saved, it is %+v, %+v", snapshot, snapshot.Task)
		}

		// back as it was is no change
		edit.SetInAllInboxes(false)
		edit.SetInAllInboxes(true)
		testMailSettle()
		if edit.GetSnapshot().CanSave {
			t.Fatal("nothing changed, and Save works")
		}
		edit.SetInAllInboxes(false)
		edit.EditName("")
		edit.Save()
		testMailSettle()
		inboxes.checkWrites(t, `set work@net.example name="" all=false`)

		// refused, what was typed stays to be saved again
		inboxes.do(func() { inboxes.writeErr = &sidecarMailRefusal{code: "MAIL_OFFLINE"} })
		edit.EditName("Home")
		edit.Save()
		testMailSettle()
		if snapshot := edit.GetSnapshot(); snapshot.Name != "Home" || !snapshot.CanSave || snapshot.Task.State != SidecarMailTaskRefused || snapshot.Task.ErrorId != "MAIL_OFFLINE" {
			t.Fatalf("refused, it is %+v, %+v", snapshot, snapshot.Task)
		}

		// while it is saved, what is typed is put back
		inboxes.do(func() {
			inboxes.writeErr = nil
			inboxes.waiting = time.Second
			inboxes.writes = nil
		})
		edit.Save()
		testMailSettle()
		before := edit.GetSnapshot().FillNumber
		edit.EditName("Another")
		testMailSettle()
		if snapshot := edit.GetSnapshot(); snapshot.Name != "Home" || snapshot.FillNumber == before {
			t.Fatalf("typed while it is saved, it is %+v", snapshot)
		}
		time.Sleep(2 * time.Second)
		inboxes.checkWrites(t, `set work@net.example name="Home"`)
	})
}

func TestMailInboxDeletesTheAddressConfirmedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		inboxes := newTestMailInboxes()
		edit := openTestMailInboxEdit(ctx, inboxes, testMailSam)
		// the question was for another inbox than the one that shows now
		edit.ShowInbox(testMailWork)
		edit.Delete(testMailSam)
		sidecarViewSettle()
		inboxes.checkWrites(t)

		// pressed twice while it is on its way it is asked once, and it waits for an
		// approval: nothing is asked again by itself
		inboxes.do(func() { inboxes.writeErr, inboxes.waiting = &sidecarMailRefusal{approvalId: "a1"}, time.Second })
		edit.Delete(testMailWork)
		edit.Delete(testMailWork)
		time.Sleep(time.Hour)
		inboxes.checkWrites(t, "delete work@net.example")
		if snapshot := edit.GetSnapshot(); snapshot.Deleted || !snapshot.CanDelete || snapshot.Task.State != SidecarMailTaskWaiting {
			t.Fatalf("waiting, it is %+v, %+v", snapshot, snapshot.Task)
		}

		// the person approved it, and asks for it again
		inboxes.do(func() { inboxes.writeErr = nil })
		edit.Delete(testMailWork)
		sidecarViewSettle()
		inboxes.checkWrites(t, "delete work@net.example")
		if snapshot := edit.GetSnapshot(); !snapshot.Deleted || snapshot.CanDelete || snapshot.CanEdit || snapshot.Address != testMailWork || snapshot.Task.State != SidecarMailTaskDone {
			t.Fatalf("deleted, it is %+v, %+v", snapshot, snapshot.Task)
		}
		edit.Delete(testMailWork)
		edit.EditName("typed")
		edit.Save()
		sidecarViewSettle()
		inboxes.checkWrites(t)

		// the last one is said to be the only one
		edit.ShowInbox(testMailSam)
		sidecarViewSettle()
		if snapshot := edit.GetSnapshot(); !snapshot.Only || !snapshot.CanDelete || snapshot.Deleted || snapshot.Task.State != SidecarMailTaskNone {
			t.Fatalf("the one left is %+v", snapshot)
		}
	})
}

// With no answer it is not known, until a book read after says that it is gone.
func TestMailInboxDeleteWithNoAnswer(t *testing.T) {
	for _, made := range []bool{true, false} {
		t.Run(fmt.Sprintf("made=%t", made), func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				inboxes := newTestMailInboxes()
				edit := openTestMailInboxEdit(ctx, inboxes, testMailWork)
				inboxes.do(func() {
					inboxes.writeErr = &sidecarMailRefusal{unknown: true}
					inboxes.made = made
				})
				edit.Delete(testMailWork)
				sidecarViewSettle()
				inboxes.checkWrites(t, "delete work@net.example")
				snapshot := edit.GetSnapshot()
				state := SidecarMailTaskUnknown
				if made {
					state = SidecarMailTaskDone
				}
				if snapshot.Deleted != made || snapshot.CanDelete != !made || snapshot.Task.State != state {
					t.Fatalf("it is %+v, %+v", snapshot, snapshot.Task)
				}
			})
		})
	}
}

// A book that does not say whose the inboxes are is no word that this one is gone.
func TestMailInboxEditWithPartOfTheBook(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		inboxes := newTestMailInboxes()
		edit := openTestMailInboxEdit(ctx, inboxes, testMailWork)
		miss := func(parts ...string) {
			inboxes.do(func() {
				book := *inboxes.book
				book.unavailable = map[string]string{}
				for _, part := range parts {
					book.unavailable[part] = "MAIL_OFFLINE"
				}
				inboxes.book = &book
			})
			inboxes.tell(true)
			sidecarViewSettle()
		}
		miss(sidecarDeskPartAddresses)
		if snapshot := edit.GetSnapshot(); snapshot.Kind != SidecarMailInboxOwn || snapshot.CanDelete || snapshot.CanEdit {
			t.Fatalf("with no addresses it is %+v", snapshot)
		}
		edit.ShowInbox(testMailSam)
		sidecarViewSettle()
		if snapshot := edit.GetSnapshot(); snapshot.Read.State != SidecarReadFailed || snapshot.Read.ErrorId != "MAIL_OFFLINE" {
			t.Fatalf("one never seen is %+v", snapshot.Read)
		}
		miss(sidecarDeskPartInboxSettings)
		if snapshot := edit.GetSnapshot(); snapshot.CanEdit || !snapshot.CanDelete || snapshot.SettingsErrorId != "MAIL_OFFLINE" {
			t.Fatalf("with no settings it is %+v", snapshot)
		}
	})
}

// The work of the sheet is what it shows: one read of the book as it opens and
// one after a write, whatever is typed.
func TestMailInboxEditReadsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		inboxes := newTestMailInboxes()
		edit := openTestMailInboxEdit(ctx, inboxes, testMailWork)
		calls := 0
		sub := edit.AddListener(testMailInboxEditListener(func() { calls += 1 }))
		defer sub.Close()
		reads := func() int {
			count := 0
			inboxes.do(func() { count = inboxes.bookReads })
			return count
		}
		if reads() != 1 {
			t.Fatalf("opened with %d reads", reads())
		}
		for i := range 40 {
			edit.EditName(fmt.Sprintf("Work %d", i))
		}
		sidecarViewSettle()
		if reads() != 1 {
			t.Fatalf("typing read the book %d times", reads()-1)
		}
		calls = 0
		edit.Save()
		sidecarViewSettle()
		if reads() != 2 || 6 < calls {
			t.Fatalf("saved with %d reads and %d calls", reads()-1, calls)
		}
	})
}

type testMailInboxEditListener func()

func (self testMailInboxEditListener) MailInboxEditChanged() {
	self()
}
