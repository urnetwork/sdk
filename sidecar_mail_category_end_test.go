//go:build !ios_extension && (!js || sidecar_page)

package sdk

// "Done with this login" on a category's screen (UI-157): the sheet says what will
// happen, one unlock ends the login, each step shows, and Trash gives it back.
// Every name and address is synthetic.

import (
	"context"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Puts another book in place of the one there is, with these logins in Trash.
func (self *testMailVault) setTrash(trash ...*sidecarDeskTrashed) {
	self.do(func() {
		book := *self.book
		book.trash = trash
		self.book = &book
	})
}

func (self *testMailVault) reviewLoginEnd(ctx context.Context, entryId string) (*sidecar.MailLoginEndReview, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.endReviews += 1
	review := self.endReview
	review.State = self.endSteps
	return &review, nil
}

func (self *testMailVault) loginEndState(ctx context.Context, entryId string) (*sidecar.MailLoginEndState, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	steps := self.endSteps
	return &steps, nil
}

func (self *testMailVault) endLogin(ctx context.Context, entryId string, review string) (*sidecar.MailLoginEndState, error) {
	self.do(func() {
		self.endSteps.Unsubscribe = sidecar.MailLoginEndWorking
		self.endSteps.Running = true
	})
	err := self.write(ctx, "end "+entryId+" "+review, func() {
		self.do(func() {
			self.endSteps = sidecar.MailLoginEndState{
				Unsubscribe: sidecar.MailLoginEndFailed, UnsubscribeReason: sidecar.MailLoginEndNoAnswer, Burn: sidecar.MailLoginEndDone, Delete: sidecar.MailLoginEndDone,
			}
		})
		self.setTrash(&sidecarDeskTrashed{entryId: entryId, name: "Corner Shop", address: testMailShop, endsMillis: 5000})
		self.setLogins()
	})
	self.lock.Lock()
	defer self.lock.Unlock()
	if err != nil && !self.made {
		self.endSteps = sidecar.MailLoginEndState{Unsubscribe: sidecar.MailLoginEndDone, Burn: sidecar.MailLoginEndFailed, Delete: sidecar.MailLoginEndWaiting}
	}
	steps := self.endSteps
	return &steps, err
}

func (self *testMailVault) putBackLogin(ctx context.Context, entryId string) error {
	return self.write(ctx, "put back "+entryId, func() {
		self.setTrash()
		site := testMailSiteOf(entryId, "Corner Shop")
		site.burned = true
		self.setLogins(site)
	})
}

// A category whose login is about to be ended.
func openTestMailEnd(t *testing.T, ctx context.Context) (*testMailVault, *SidecarMailCategoryViewController) {
	t.Helper()
	vault := newTestMailVault()
	vault.endReview = sidecar.MailLoginEndReview{
		Site: "Corner Shop", SiteUrl: "https://shop.example", Address: testMailShop, ListCount: 2, Review: "as shown",
	}
	vault.endSteps = sidecar.MailLoginEndState{Unsubscribe: sidecar.MailLoginEndWaiting, Burn: sidecar.MailLoginEndWaiting, Delete: sidecar.MailLoginEndWaiting}
	category := openTestMailCategory(ctx, vault)
	if logins := category.GetSnapshot().Logins; logins.Len() != 1 || !logins.Get(0).CanEnd {
		t.Fatal("the login can't be ended")
	}
	category.ReviewEnd(testMailLogin)
	testMailSettle()
	return vault, category
}

func TestMailCategoryEndsALogin(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault, category := openTestMailEnd(t, ctx)
		end := category.GetSnapshot().End
		if end == nil || end.Read.State != SidecarReadContent || !end.CanEnd || end.Site != "Corner Shop" || end.SiteUrl != "https://shop.example" ||
			end.Address != testMailShop || end.ListCount != 2 || end.KeptFor.Len() != 0 || end.Task.State != SidecarMailTaskNone ||
			end.Unsubscribe != SidecarMailEndWaiting || end.Burn != SidecarMailEndWaiting || end.Delete != SidecarMailEndWaiting {
			t.Fatalf("the sheet %+v", end)
		}
		// another version, or an unlock that was refused, ends nothing
		category.EndLogin(testMailLogin, end.Version+1)
		testMailSettle()
		if category.GetSnapshot().Unlock != nil {
			t.Fatal("a sheet that the person didn't read asks for the unlock")
		}
		category.EndLogin(testMailLogin, end.Version)
		testMailSettle()
		unlock := category.GetSnapshot().Unlock
		if unlock == nil || unlock.Secret != SidecarMailSecretEnd || unlock.EntryId != testMailLogin || unlock.Name != "Corner Shop" {
			t.Fatalf("it asks for %+v", unlock)
		}
		category.Unlocked(unlock.Number, false)
		testMailSettle()
		vault.checkWrites(t)

		wait := make(chan struct{})
		vault.do(func() { vault.writeWait = wait })
		category.EndLogin(testMailLogin, end.Version)
		testMailUnlock(category)
		sidecarViewWait(ctx, defaultSidecarMailCategorySettings().EndPollInterval)
		testMailSettle()
		snapshot := category.GetSnapshot()
		if end := snapshot.End; end == nil || end.Task.State != SidecarMailTaskRunning || end.Unsubscribe != SidecarMailEndWorking || end.CanEnd || snapshot.CanManage {
			t.Fatalf("while it runs %+v", end)
		}
		// closing the sheet stops nothing, and opening it again shows the same act
		category.CloseEnd()
		testMailSettle()
		if snapshot := category.GetSnapshot(); snapshot.End != nil || snapshot.CanManage {
			t.Fatal("closed, the sheet shows still, or something else can begin")
		}
		category.ReviewEnd(testMailLogin)
		testMailSettle()
		close(wait)
		sidecarViewWait(ctx, defaultSidecarMailCategorySettings().EndPollInterval)
		testMailSettle()
		vault.checkWrites(t, "end "+testMailLogin+" as shown")

		snapshot = category.GetSnapshot()
		end = snapshot.End
		if end == nil || end.Task.State != SidecarMailTaskDone || end.CanEnd || end.Unsubscribe != SidecarMailEndFailed || end.UnsubscribeReasonId != SidecarMailEndReasonNoAnswer ||
			end.Burn != SidecarMailEndDone || end.Delete != SidecarMailEndDone || end.SiteUrl != "https://shop.example" {
			t.Fatalf("done, the sheet %+v", end)
		}
		if snapshot.Logins.Len() != 0 || snapshot.Trash.Len() != 1 {
			t.Fatalf("%d logins, %d in Trash", snapshot.Logins.Len(), snapshot.Trash.Len())
		}
		if trashed := snapshot.Trash.Get(0); trashed.Key != testMailLogin || trashed.Name != "Corner Shop" || trashed.Address != testMailShop || trashed.EndsMillis != 5000 || !trashed.CanPutBack {
			t.Fatalf("in Trash %+v", trashed)
		}

		category.CloseEnd()
		category.PutBack("another login")
		category.PutBack(testMailLogin)
		testMailSettle()
		vault.checkWrites(t, "put back "+testMailLogin)
		snapshot = category.GetSnapshot()
		if snapshot.End != nil || snapshot.Unlock != nil || snapshot.Trash.Len() != 0 || snapshot.TrashTask.State != SidecarMailTaskDone ||
			snapshot.Logins.Len() != 1 || snapshot.Logins.Get(0).Group != SidecarMailLoginArchived {
			t.Fatalf("put back %+v", snapshot)
		}
	})
}

// A step that failed shows, also where the sheet was closed, and the same button
// goes on. An answer that was lost is looked for.
func TestMailCategoryEndThatFailed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault, category := openTestMailEnd(t, ctx)
		vault.do(func() {
			vault.asksItself = true
			vault.flagDelay = defaultSidecarMailCategorySettings().EndPollInterval
			vault.writeErr = &sidecarMailRefusal{code: sidecarMailCodeUnavailable}
		})
		category.EndLogin(testMailLogin, category.GetSnapshot().End.Version)
		testMailSettle()
		if category.GetSnapshot().Unlock != nil {
			t.Fatal("the app asks where ur does")
		}
		category.CloseEnd()
		sidecarViewWait(ctx, 2*defaultSidecarMailCategorySettings().EndPollInterval)
		testMailSettle()
		end := category.GetSnapshot().End
		if end == nil || end.Task.State != SidecarMailTaskRefused || end.Unsubscribe != SidecarMailEndDone || end.Burn != SidecarMailEndFailed || end.Delete != SidecarMailEndWaiting || !end.CanEnd {
			t.Fatalf("after a burn that failed %+v", end)
		}
		vault.do(func() {
			vault.writeErr = &sidecarMailRefusal{unknown: true}
			vault.made = true
		})
		category.EndLogin(testMailLogin, end.Version)
		sidecarViewWait(ctx, 4*defaultSidecarMailCategorySettings().EndPollInterval)
		testMailSettle()
		if snapshot := category.GetSnapshot(); snapshot.End == nil || snapshot.End.Task.State != SidecarMailTaskDone || snapshot.End.Delete != SidecarMailEndDone || snapshot.Trash.Len() != 1 {
			t.Fatalf("an end whose answer was lost %+v", snapshot.End)
		}
		if writes := vault.takeWrites(); len(writes) != 2 {
			t.Fatalf("the writes %q", writes)
		}
	})
}

// What changed while the sheet was open has to be read before it is confirmed. Where
// what a login holds is blocked, as for ur.io's page, nothing ends it: the key origin's
// own sheet does, after the passkey (DESIGN-UI.md D-UI-60).
func TestMailCategoryEndIsWhatWasRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		vault, category := openTestMailEnd(t, ctx)
		read := category.GetSnapshot().End.Version
		vault.do(func() {
			vault.endReview.Review = "another"
			vault.endReview.KeptFor = []string{"Second Shop"}
			vault.endSteps = sidecar.MailLoginEndState{Unsubscribe: sidecar.MailLoginEndSkipped, Burn: sidecar.MailLoginEndSkipped, Delete: sidecar.MailLoginEndWaiting}
			book := *vault.book
			book.secretsBlocked = SidecarMailSecretsInApp
			vault.book = &book
		})
		vault.tell(true)
		testMailSettle()
		end := category.GetSnapshot().End
		if end == nil || end.Version <= read || !slices.Equal(end.KeptFor.getAll(), []string{"Second Shop"}) || end.Burn != SidecarMailEndSkipped {
			t.Fatalf("the sheet after the change %+v", end)
		}
		category.EndLogin(testMailLogin, read)
		testMailSettle()
		vault.checkWrites(t)
		category.EndLogin(testMailLogin, end.Version)
		testMailSettle()
		vault.checkWrites(t)
		if category.GetSnapshot().Unlock != nil {
			t.Fatal("the page asks for an unlock")
		}
	})
}
