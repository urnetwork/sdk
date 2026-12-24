//go:build !ios_extension && !js && !ios && !android

// Test the Android provider reads with a short-lived grant and an independently changing receiver.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A synthetic fill backend that can revoke its grant between the credential read and reply.
type testMailFillBackend struct {
	*testMailBackend
	entryId sidecar.Id
	calls   int
	checks  int
	closed  int
	revoked bool
}

// Track scope lifetime and let the test revoke it after the read.
func (self *testMailFillBackend) fillReadContext(ctx context.Context) (context.Context, context.CancelFunc, func() error, error) {
	self.calls++
	return ctx, func() { self.closed++ }, func() error {
		self.checks++
		if self.revoked {
			return sidecar.ErrMailVaultNotConsented
		}
		return nil
	}, nil
}

// Return one account label without the selected credential.
func (self *testMailFillBackend) fillLogins(ctx context.Context, query *sidecar.MailFillQuery) (*sidecar.MailFillLogins, error) {
	if query.Origin != "https://shop.example" || query.Max != 4 {
		return nil, sidecar.ErrMailClientInvalid
	}
	return &sidecar.MailFillLogins{Logins: []*sidecar.MailFillLogin{{EntryId: self.entryId, Urls: []string{query.Origin}, Username: "shopper", HasPassword: true, HasTotp: true}}}, nil
}

// Return synthetic password and code data so a fill must choose only the requested field.
func (self *testMailFillBackend) fillCredential(ctx context.Context, selection *sidecar.MailFillSelection) (*sidecar.MailFillCredential, error) {
	if selection.Origin != "https://shop.example" || selection.EntryId != self.entryId {
		return nil, sidecar.ErrMailClientInvalid
	}
	result := &sidecar.MailFillCredential{Origin: selection.Origin, EntryId: selection.EntryId, Username: "shopper", Password: "synthetic secret"}
	if selection.Code {
		result.Code = &sidecar.MailOneTimeCode{Code: "482913", Until: time.UnixMilli(1794312000000)}
	}
	return result, nil
}

// A provider receives the one requested kind only. Every opened call releases its scope even on a late refusal.
func TestMailBookFillRechecksEachScopedReply(t *testing.T) {
	backend := &testMailFillBackend{testMailBackend: newTestMailBookBackend(), entryId: sidecar.NewId()}
	book := newTestSidecarMail(t, backend).Book()
	call := func(method func(string) (string, error), request string) (*sidecarMailFillReply, string) {
		t.Helper()
		raw, err := method(request)
		if err != nil {
			t.Fatal(err)
		}
		answer := &sidecarMailFillReply{}
		if err := json.Unmarshal([]byte(raw), answer); err != nil {
			t.Fatal(err)
		}
		return answer, raw
	}
	list, raw := call(book.FillLogins, `{"origin":"https://shop.example","max":4}`)
	if !list.Ok || len(list.Accounts.Logins) != 1 || list.Credential != nil || strings.Contains(raw, "synthetic secret") {
		t.Fatal("unsafe chooser response")
	}
	request := `{"entry_id":"` + backend.entryId.String() + `","origin":"https://shop.example"`
	password, _ := call(book.FillCredential, request+`}`)
	if !password.Ok || password.Credential.Password != "synthetic secret" || password.Credential.OneTimeCode != "" {
		t.Fatal("invalid password response")
	}
	code, raw := call(book.FillCredential, request+`,"code":true}`)
	if !code.Ok || code.Credential.OneTimeCode != "482913" || code.Credential.UntilMs != 1794312000000 || strings.Contains(raw, "synthetic secret") {
		t.Fatal("invalid code response")
	}
	backend.revoked = true
	refused, raw := call(book.FillCredential, request+`}`)
	if refused.Ok || refused.Code != sidecarMailCodeNotConsented || refused.Credential != nil || strings.Contains(raw, "synthetic secret") {
		t.Fatal("a revoked credential escaped")
	}
	if backend.calls != 4 || backend.checks != 4 || backend.closed != 4 {
		t.Fatal("a scoped call leaked or skipped its release check")
	}
	for _, bad := range []string{"null", request + `,"unknown":1}`, request + `} {}`} {
		if _, err := book.FillCredential(bad); !errors.Is(err, errSidecarMailBookRequest) {
			t.Fatal("accepted a malformed selection")
		}
	}
	if backend.calls != 4 {
		t.Fatal("a malformed request opened the fill window")
	}
	unavailable := newTestSidecarMail(t, newTestMailBookBackend()).Book()
	for _, scope := range []struct {
		read    func(string) (string, error)
		request string
	}{
		{read: unavailable.FillCredential, request: request + `}`},
		{read: unavailable.FillLogins, request: `{"origin":"https://shop.example","max":4}`},
		{read: unavailable.FillCategories, request: `{"max":4}`},
	} {
		refused, _ = call(scope.read, scope.request)
		if refused.Ok || refused.Code == "" || refused.Credential != nil || refused.Accounts != nil || refused.Categories != nil {
			t.Fatal("fell back to a whole-vault backend")
		}
	}
}

// Supplies a place independently of the rest of the scripted book.
type testMailFillSignup struct {
	*testMailFillBackend
	place *sidecar.MailPlace
}

// Report the latest receiver status even when local data still exists.
func (self *testMailFillSignup) mailPlace(ctx context.Context) (*sidecar.MailPlace, error) {
	return self.place, nil
}

// A receiver must be paired and live even if the backend still holds old category data.
func TestMailBookFillCategoriesNeedsReceiver(t *testing.T) {
	backend := &testMailFillSignup{
		testMailFillBackend: &testMailFillBackend{testMailBackend: newTestMailBookBackend()},
		place:               &sidecar.MailPlace{Kind: sidecar.MailPlaceOnReceiver, Receiver: &sidecar.MailPlaceReceiver{SidecarId: sidecar.NewId(), Name: "test-receiver"}},
	}
	backend.aliasesAnswer = []*SidecarAlias{{Kind: "admin", Address: "admin@net.example"}}
	backend.burnersAnswer = []*sidecarMailBurnerInfo{
		{name: "news", label: "finch-1122", state: "live", createdMillis: 1},
		{name: "old", label: "heron-0937", state: "burned", createdMillis: 4},
		{name: "sleep", label: "wren-5512", state: "paused", createdMillis: 3},
		{name: "shop", label: "otter-4821", state: "live", createdMillis: 2},
	}
	backend.vaultErr = errors.New("whole vault unavailable")
	book := newTestSidecarMail(t, backend).Book()
	read := func() *sidecarMailFillCategories {
		t.Helper()
		raw, err := book.FillCategories(`{"max":1}`)
		answer := &sidecarMailFillReply{}
		if err != nil || json.Unmarshal([]byte(raw), answer) != nil || !answer.Ok || answer.Categories == nil {
			t.Fatal("category request failed")
		}
		return answer.Categories
	}
	for _, kind := range []sidecar.MailPlaceKind{sidecar.MailPlaceOnReceiver, sidecar.MailPlaceRemote} {
		backend.place.Kind = kind
		if categories := read(); categories.Ready || len(categories.Addresses) != 0 || categories.Receiver != "test-receiver" {
			t.Fatal("unavailable receiver allowed sign-up")
		}
	}
	backend.place.Online = true
	if categories := read(); !categories.Ready || len(categories.Addresses) != 1 || categories.Addresses[0] != "shop@otter-4821.net.example" || !categories.More {
		t.Fatal("paired live receipt was not scoped")
	}
}

// Every live category is offered once, newest first, whatever the page size, also when the one a page ended at was
// burned since. What the person types narrows by the address.
func TestMailBookFillCategoriesPages(t *testing.T) {
	backend := &testMailFillSignup{
		testMailFillBackend: &testMailFillBackend{testMailBackend: newTestMailBookBackend()},
		place:               &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Online: true, Receiver: &sidecar.MailPlaceReceiver{SidecarId: sidecar.NewId(), Name: "test-receiver"}},
	}
	backend.aliasesAnswer = []*SidecarAlias{{Kind: "admin", Address: "admin@net.example"}}
	want := []string{}
	for i := range 130 {
		label := fmt.Sprintf("otter-%04d", i)
		// several of one time are kept apart by their labels
		backend.burnersAnswer = append(backend.burnersAnswer, &sidecarMailBurnerInfo{name: "shop", label: label, state: "live", createdMillis: int64(i / 3)})
		want = append(want, "shop@"+label+".net.example")
	}
	book := newTestSidecarMail(t, backend).Book()
	read := func(request string) *sidecarMailFillCategories {
		t.Helper()
		raw, err := book.FillCategories(request)
		answer := &sidecarMailFillReply{}
		if err != nil || json.Unmarshal([]byte(raw), answer) != nil || !answer.Ok || answer.Categories == nil {
			t.Fatalf("category request failed: %v", err)
		}
		if answer.Categories.More != (answer.Categories.Cursor != "") {
			t.Fatal("more without a cursor")
		}
		return answer.Categories
	}
	got, pageCount := []string{}, 0
	for cursor := ""; ; {
		page := read(fmt.Sprintf(`{"max":64,"cursor":%q}`, cursor))
		got, pageCount = append(got, page.Addresses...), pageCount+1
		if !page.More || pageCount > 3 {
			break
		}
		cursor = page.Cursor
		for _, burner := range backend.burnersAnswer {
			if strings.HasSuffix(cursor, burner.label) {
				burner.state = "burned"
			}
		}
	}
	if pageCount != 3 || len(got) != len(want) || got[0] != "shop@otter-0129.net.example" {
		t.Fatalf("%d pages of %.200v", pageCount, got)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("offered %d of %d", len(got), len(want))
	}
	if page := read(`{"max":64,"query":"SHOP 0042"}`); page.More || !slices.Equal(page.Addresses, []string{"shop@otter-0042.net.example"}) {
		t.Fatalf("a query offers %v", page.Addresses)
	}
	for _, request := range []string{`{"max":64,"cursor":"next"}`, `{"max":64,"cursor":"1."}`, fmt.Sprintf(`{"max":64,"query":%q}`, strings.Repeat("a", 257))} {
		if _, err := book.FillCategories(request); err == nil {
			t.Fatalf("took %.40s", request)
		}
	}
}
