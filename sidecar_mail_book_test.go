//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Takes each OnBookChanged, in order, never blocking the book.
type testMailBookListener struct {
	changes chan struct{}
}

func newTestMailBookListener() *testMailBookListener {
	return &testMailBookListener{changes: make(chan struct{}, 16)}
}

func (self *testMailBookListener) OnBookChanged() {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

// Waits for the next change.
func (self *testMailBookListener) await(t *testing.T) {
	t.Helper()
	select {
	case <-self.changes:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the book told no change")
	}
}

// Whether a change was told and not yet taken.
func (self *testMailBookListener) told() bool {
	select {
	case <-self.changes:
		return true
	default:
		return false
	}
}

// A network as Burner home shows it: admin@ and the person's own id, another member's id, a group with both members,
// two burners of the person's with a site entry under one, an id's entry, and the two people.
func newTestMailBookBackend() *testMailBackend {
	me, other := newId([16]byte{0x01}), newId([16]byte{0x02})
	urls := NewStringList()
	urls.Add("https://shop.example/login")
	return &testMailBackend{
		coverage: SidecarReceiverCoverageForegroundOnly,
		aliasesAnswer: []*SidecarAlias{
			{Address: "admin@net.example", Kind: "admin", Known: true},
			{Address: "sam@net.example", Kind: "id", Known: true},
			{Address: "dana@net.example", Kind: "id", Known: true},
			{Address: "family@net.example", Kind: "group", Known: true},
			{Address: "bounces+token@b.net.example", Kind: "bounce", Known: true},
		},
		groupsAnswer: []*sidecarMailGroup{{
			address: "family@net.example", localPart: "family", repoId: newId([16]byte{0x0f}), memberIds: []*Id{me, other},
			known: true, manages: true,
		}},
		burnersAnswer: []*sidecarMailBurnerInfo{
			{label: "otter-4821", state: "live", createdMillis: 1000},
			{label: "heron-0937", state: "paused", createdMillis: 2000},
		},
		entries: []*SidecarVaultEntry{
			{
				EntryId: newId([16]byte{0x21}), Address: "shop@otter-4821.net.example", Title: "shop.example", Username: "shop@otter-4821.net.example",
				Password: "a synthetic password", HasPassword: true, Urls: urls, Notes: "a synthetic note", HasNotes: true, HasTotp: true, CreatedMillis: 1100, State: "live",
			},
			{EntryId: newId([16]byte{0x22}), Address: "sam@net.example", Title: "a login for the main address", Urls: NewStringList(), State: "live"},
		},
		peopleAnswer: []*sidecarMailPerson{
			{memberId: me, role: "owner", me: true, addresses: []string{"admin@net.example", "sam@net.example"}},
			{memberId: other, role: "member", addresses: []string{"dana@net.example"}},
		},
	}
}

// The book's state decoded.
func testMailBookState(t *testing.T, book *SidecarMailBook) (*sidecarMailBookState, string) {
	t.Helper()
	stateJson, err := book.State()
	if err != nil {
		t.Fatal(err)
	}
	state := &sidecarMailBookState{}
	if err := json.Unmarshal([]byte(stateJson), state); err != nil {
		t.Fatal(err)
	}
	return state, stateJson
}

// Runs one Book action and decodes its reply.
func testMailBookAction(t *testing.T, call func(string) (string, error), request string) *sidecarMailBookAnswer {
	t.Helper()
	answerJson, err := call(request)
	if err != nil {
		t.Fatal(err)
	}
	answer := &sidecarMailBookAnswer{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// State joins each site entry to its burner by label, keeps an id's entry apart, marks the person's own addresses and
// group members, lists the people, leaves bounce addresses out, and carries no password or note.
func TestMailBookStateJoinsCategoriesAndCarriesNoSecrets(t *testing.T) {
	mail := newTestSidecarMail(t, newTestMailBookBackend())
	state, stateJson := testMailBookState(t, mail.Book())
	if mail.Book() != mail.Book() {
		t.Error("Book is not made once")
	}
	if state.Coverage != SidecarReceiverCoverageForegroundOnly || state.CoverageCopy != sidecar.MailIndexerPrompt || len(state.Unavailable) != 0 {
		t.Errorf("coverage %q %q, unavailable %+v", state.Coverage, state.CoverageCopy, state.Unavailable)
	}
	mine := map[string]bool{}
	for _, address := range state.Addresses {
		mine[address.Address] = address.Mine
	}
	if len(state.Addresses) != 3 || !mine["admin@net.example"] || !mine["sam@net.example"] || mine["dana@net.example"] {
		t.Errorf("addresses %+v", state.Addresses)
	}
	if len(state.Groups) != 1 || len(state.Groups[0].Members) != 2 || !state.Groups[0].Members[0].Me || state.Groups[0].Members[1].Me ||
		state.Groups[0].Members[1].Addresses[0] != "dana@net.example" || !state.Groups[0].Manages {
		t.Errorf("groups %s", stateJson)
	}
	if len(state.Categories) != 2 {
		t.Fatalf("categories %s", stateJson)
	}
	shop, heron := state.Categories[0], state.Categories[1]
	if shop.Label != "otter-4821" || shop.Domain != "otter-4821.net.example" || len(shop.Sites) != 1 || shop.Addresses[0] != "shop@otter-4821.net.example" ||
		!shop.Sites[0].HasPassword || !shop.Sites[0].HasNotes || !shop.Sites[0].HasTotp || shop.Sites[0].Urls[0] != "https://shop.example/login" {
		t.Errorf("the shop category %+v", shop)
	}
	if heron.State != "paused" || len(heron.Sites) != 0 || len(heron.Addresses) != 0 {
		t.Errorf("the paused category %+v", heron)
	}
	if len(state.Entries) != 1 || state.Entries[0].Address != "sam@net.example" || state.Entries[0].HasPassword {
		t.Errorf("the entries of no burner %+v", state.Entries)
	}
	if len(state.People) != 2 || state.People[0].Role != "owner" || !state.People[0].Me {
		t.Errorf("people %+v", state.People)
	}
	for _, secret := range []string{"a synthetic password", "a synthetic note"} {
		if strings.Contains(stateJson, secret) {
			t.Errorf("the state carries %q", secret)
		}
	}
}

// A part the backend refuses is named with its code and the rest still reads: a vault this device may not read, and a
// coverage that cannot be told, which reads foreground-only.
func TestMailBookStateNamesThePartsItCouldNotRead(t *testing.T) {
	backend := newTestMailBookBackend()
	backend.vaultErr = sidecar.ErrMailVaultNotConsented
	backend.coverageErr = errors.New("synthetic")
	backend.coverage = ""
	state, _ := testMailBookState(t, newTestSidecarMail(t, backend).Book())
	parts := map[string]string{}
	for _, part := range state.Unavailable {
		parts[part.Part] = part.Code
	}
	if len(parts) != 2 || parts["vault"] != sidecarMailCodeNotConsented || parts["coverage"] != sidecarMailCodeRefused {
		t.Errorf("unavailable %+v", state.Unavailable)
	}
	if state.Coverage != SidecarReceiverCoverageForegroundOnly || len(state.Categories) != 2 || len(state.Categories[0].Sites) != 0 || len(state.Groups) != 1 {
		t.Errorf("the rest of the state %+v", state)
	}
}

// Each action answers what it made, its refusal's code, or the approval it waits on; one that changed something tells
// the listeners, a refusal tells none, and a request that does not parse is the call's error.
func TestMailBookActionsAnswerAndTellListeners(t *testing.T) {
	backend := newTestMailBookBackend()
	mail := newTestSidecarMail(t, backend)
	book := mail.Book()
	ticks := make(chan time.Time)
	book.after = func(d time.Duration) <-chan time.Time { return ticks }
	listener := newTestMailBookListener()
	sub := book.AddListener(listener)
	defer sub.Close()

	answer := func(answerJson string, err error) *sidecarMailBookAnswer {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		decoded := &sidecarMailBookAnswer{}
		if err := json.Unmarshal([]byte(answerJson), decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	if created := answer(book.CreateAddress(`{"local_part":"receipts"}`)); !created.Ok || created.Address != "receipts@net.example" {
		t.Fatalf("an address made %+v", created)
	}
	listener.await(t)

	approvalId := sidecar.NewId()
	backend.set(func() { backend.actionErr = &sidecar.ApprovalPendingError{ApprovalId: approvalId} })
	if held := answer(book.DeleteAddress(`{"local_part":"receipts"}`)); held.Ok || held.ApprovalId == nil || held.ApprovalId.id != [16]byte(approvalId) {
		t.Fatalf("a removal the gate holds %+v", held)
	}
	backend.set(func() { backend.actionErr = sidecar.ErrMailConfigAddressTaken })
	if taken := answer(book.CreateAddress(`{"local_part":"receipts"}`)); taken.Ok || taken.Code != sidecarMailCodeTaken {
		t.Fatalf("an address another holds %+v", taken)
	}
	backend.set(func() { backend.actionErr = sidecar.ErrMailConfigNotOwner })
	if refused := answer(book.RemoveGroupMember(`{"group":"family","member_id":"` + sidecar.Id{0x02}.String() + `"}`)); refused.Ok || refused.Code != sidecarMailCodeRefused {
		t.Fatalf("a removal by a device that does not manage the group %+v", refused)
	}
	if listener.told() {
		t.Fatal("a refusal told a change")
	}
	backend.set(func() { backend.actionErr = nil })
	if paused := answer(book.PauseCategory(`{"address":"otter-4821","paused":true}`)); !paused.Ok || !backend.pausedAddresss["otter-4821"] {
		t.Fatalf("a pause %+v", paused)
	}
	listener.await(t)
	if burned := answer(book.BurnCategory(`{"address":"shop@otter-4821.net.example"}`)); !burned.Ok || len(backend.burnedAddresss) != 1 {
		t.Fatalf("a burn %+v", burned)
	}
	listener.await(t)
	if category := answer(book.CreateCategory(`{"site":"shop.example"}`)); !category.Ok || category.Label != "otter-4821" || category.CoverageCopy != sidecar.MailIndexerPrompt {
		t.Fatalf("a category %+v", category)
	}
	listener.await(t)
	backend.set(func() { backend.createErr = &sidecar.ApprovalPendingError{ApprovalId: approvalId} })
	if held := answer(book.CreateCategory(`{"site":"news.example"}`)); held.Ok || held.ApprovalId == nil || held.ApprovalId.id != [16]byte(approvalId) {
		t.Fatalf("a category the gate holds %+v", held)
	}

	for _, malformed := range []func() (string, error){
		func() (string, error) { return book.CreateAddress(`{"local_part":"bo","shadow":1}`) },
		func() (string, error) { return book.CreateAddress(`{}`) },
		func() (string, error) { return book.CreateGroup(`{"local_part":"team","member_ids":[null]}`) },
		func() (string, error) { return book.BurnCategory(`{"address":"otter-4821","paused":true}`) },
		func() (string, error) { return book.Entry("not an id") },
		func() (string, error) { return book.DeleteEntry("") },
	} {
		if _, err := malformed(); !errors.Is(err, errSidecarMailBookRequest) {
			t.Errorf("a malformed request answered %v", err)
		}
	}
}

// The refresh tells a change another device made, and nothing while the state stands still.
func TestMailBookRefreshTellsOnlyAChange(t *testing.T) {
	backend := newTestMailBookBackend()
	book := newTestSidecarMail(t, backend).Book()
	ticks := make(chan time.Time)
	book.after = func(d time.Duration) <-chan time.Time { return ticks }
	listener := newTestMailBookListener()
	sub := book.AddListener(listener)
	defer sub.Close()
	if _, err := book.State(); err != nil {
		t.Fatal(err)
	}
	// a tick over the state just answered tells nothing; the next tick's send waits for the refresh to finish it
	ticks <- time.Time{}
	ticks <- time.Time{}
	if listener.told() {
		t.Fatal("a refresh over an unchanged state told a change")
	}
	backend.set(func() {
		backend.burnersAnswer = append(backend.burnersAnswer, &sidecarMailBurnerInfo{label: "maple-5512", state: "live"})
	})
	ticks <- time.Time{}
	listener.await(t)
	ticks <- time.Time{}
	ticks <- time.Time{}
	if listener.told() {
		t.Fatal("a refresh told the same change twice")
	}
	// the last listener's removal ends the refresh, and a listener added after starts another
	sub.Close()
	stopped := func() bool {
		book.stateLock.Lock()
		defer book.stateLock.Unlock()
		return book.refreshCancel == nil && len(book.listeners) == 0
	}()
	if !stopped {
		t.Fatal("the refresh outlived its last listener")
	}
	again := book.AddListener(listener)
	defer again.Close()
	backend.set(func() { backend.burnersAnswer = backend.burnersAnswer[:2] })
	ticks <- time.Time{}
	listener.await(t)
}

// CheckAddress names the address it would be and whether it may be made: a reserved name, a name out of shape and a
// taken address are not, and nothing is told.
func TestMailBookCheckAddress(t *testing.T) {
	book := newTestSidecarMail(t, newTestMailBookBackend()).Book()
	listener := newTestMailBookListener()
	sub := book.AddListener(listener)
	defer sub.Close()
	for _, testCase := range []struct {
		localPart string
		available bool
		reason    string
	}{
		{localPart: "receipts", available: true},
		{localPart: "sam", reason: "taken"},
		{localPart: "postmaster", reason: "reserved"},
		{localPart: "-bad", reason: "invalid"},
	} {
		answerJson, err := book.CheckAddress(testCase.localPart)
		if err != nil {
			t.Fatal(err)
		}
		answer := &sidecarMailBookAnswer{}
		if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
			t.Fatal(err)
		}
		if !answer.Ok || answer.Address != testCase.localPart+"@net.example" || answer.Available == nil ||
			*answer.Available != testCase.available || answer.Reason != testCase.reason {
			t.Errorf("%q answered %s", testCase.localPart, answerJson)
		}
	}
	if listener.told() {
		t.Error("a check told a change")
	}
}

// PutEntry names only the fields it was given, an empty one included; a TOTP's base32 secret is decoded with its
// algorithm; one both set and cleared, a secret that does not decode or an algorithm no word names is refused before
// the vault. Entry answers the password and notes.
func TestMailBookPutEntryAndEntry(t *testing.T) {
	backend := newTestMailBookBackend()
	book := newTestSidecarMail(t, backend).Book()
	entryId := sidecar.Id{0x21}
	if _, err := book.PutEntry(`{"entry_id":"` + entryId.String() + `","title":"a new title","notes":""}`); err != nil {
		t.Fatal(err)
	}
	if len(backend.updates) != 1 {
		t.Fatalf("%d updates", len(backend.updates))
	}
	update := backend.updates[0]
	if update.EntryId != entryId || update.Title == nil || *update.Title != "a new title" || update.Notes == nil || *update.Notes != "" ||
		update.Password != nil || update.Username != nil || update.Address != nil || update.Urls != nil || update.Totp != nil || update.ClearTotp {
		t.Fatalf("the update %+v", update)
	}
	// RFC 6238's SHA-1 test key, "12345678901234567890", as base32
	if _, err := book.PutEntry(`{"totp":{"secret_base32":"gezd gnbv gy3t qojq gezd gnbv gy3t qojq","algorithm":"sha1","digits":6,"period":30}}`); err != nil {
		t.Fatal(err)
	}
	if added := backend.updates[1]; added.EntryId != (sidecar.Id{}) || added.Totp == nil || string(added.Totp.GetSecret()) != "12345678901234567890" ||
		added.Totp.GetDigits() != 6 || added.Totp.GetPeriod() != 30 {
		t.Fatalf("a new entry's one-time auth %+v", added)
	}
	for _, malformed := range []string{
		`{"totp":{"secret_base32":"GEZDGNBV","algorithm":"sha1","digits":6,"period":30},"clear_totp":true}`,
		`{"totp":{"secret_base32":"not base32 at all!","algorithm":"sha1","digits":6,"period":30}}`,
		`{"totp":{"secret_base32":"GEZDGNBV","algorithm":"md5","digits":6,"period":30}}`,
		`{"state":"burned"}`,
	} {
		if _, err := book.PutEntry(malformed); !errors.Is(err, errSidecarMailBookRequest) {
			t.Errorf("%s answered %v", malformed, err)
		}
	}
	if len(backend.updates) != 2 {
		t.Fatalf("a refused put reached the vault: %d updates", len(backend.updates))
	}
	entryJson, err := book.Entry(entryId.String())
	if err != nil || !strings.Contains(entryJson, `"password":"a synthetic password"`) || !strings.Contains(entryJson, `"notes":"a synthetic note"`) {
		t.Fatalf("the entry %s, %v", entryJson, err)
	}
	absentJson, err := book.Entry(sidecar.Id{0x29}.String())
	if err != nil || !strings.Contains(absentJson, `"code":"`+sidecarMailCodeInvalid+`"`) {
		t.Fatalf("an absent entry %s, %v", absentJson, err)
	}
	backend.set(func() { backend.vaultErr = sidecar.ErrMailVaultNotConsented })
	refusedJson, err := book.Entry(entryId.String())
	if err != nil || !strings.Contains(refusedJson, `"code":"`+sidecarMailCodeNotConsented+`"`) || strings.Contains(refusedJson, "a synthetic password") {
		t.Fatalf("an entry on a device that is not consented %s, %v", refusedJson, err)
	}
}

// CreateGroup makes the group with its display name, then adds each member, naming one the core refused; AddGroupMembers
// is ok only once every one is in.
func TestMailBookGroupActions(t *testing.T) {
	backend := newTestMailBookBackend()
	repoId, member, refusedMember := sidecar.Id{0x52}, sidecar.Id{0x02}, sidecar.Id{0x09}
	backend.createdGroupRepoId = repoId
	backend.memberErrs = map[[16]byte]error{[16]byte(refusedMember): sidecar.ErrMailConfigGroupFull}
	book := newTestSidecarMail(t, backend).Book()
	created := testMailBookAction(t, book.CreateGroup, fmt.Sprintf(`{"local_part":"cabin","display_name":"Cabin trip","member_ids":[%q,%q]}`, member, refusedMember))
	if !created.Ok || created.RepoId == nil || created.RepoId.id != [16]byte(repoId) ||
		len(created.Added) != 1 || created.Added[0].id != [16]byte(member) || len(created.Failed) != 1 ||
		created.Failed[0].MemberId.id != [16]byte(refusedMember) || created.Failed[0].Code != sidecarMailCodeRefused {
		t.Fatalf("the new group %+v", created)
	}
	if !slices.Equal(backend.createdGroups, []string{"cabin Cabin trip false"}) {
		t.Fatalf("groups %v", backend.createdGroups)
	}
	if added := testMailBookAction(t, book.AddGroupMembers, fmt.Sprintf(`{"group":"cabin","member_ids":[%q]}`, refusedMember)); added.Ok || len(added.Failed) != 1 || added.Failed[0].MemberId.id != [16]byte(refusedMember) || added.Failed[0].Code != sidecarMailCodeRefused {
		t.Fatalf("a member past the bound %+v", added)
	}
	if removed := testMailBookAction(t, book.RemoveGroupMember, fmt.Sprintf(`{"group":"cabin","member_id":%q}`, member)); !removed.Ok {
		t.Fatalf("a removal %+v", removed)
	}
	if deleted := testMailBookAction(t, book.DeleteAddress, `{"local_part":"cabin"}`); !deleted.Ok {
		t.Fatalf("the group's deletion %+v", deleted)
	}
	expected := []testMailGroupWrite{
		{action: "add", group: "cabin", expectedRepoId: repoId, memberId: member},
		{action: "add", group: "cabin", expectedRepoId: repoId, memberId: refusedMember},
		{action: "add", group: "cabin", memberId: refusedMember},
		{action: "remove", group: "cabin", memberId: member},
		{action: "delete", group: "cabin"},
	}
	if !slices.Equal(backend.groupWrites, expected) {
		t.Fatalf("group writes %+v, want %+v", backend.groupWrites, expected)
	}
}

// A stale selection stays with the failed member for AddGroupMembers and is the action's refusal for remove and delete.
func TestMailBookGroupWritesCarrySelectedRepo(t *testing.T) {
	backend := newTestMailBookBackend()
	repoId, addedMember, refusedMember := sidecar.Id{0x52}, sidecar.Id{0x01}, sidecar.Id{0x02}
	stale := fmt.Errorf("%w: %w", sidecar.ErrMailConfigGroupChanged, sidecar.ErrEvsPathMoved)
	backend.memberErrs = map[[16]byte]error{[16]byte(refusedMember): stale}
	book := newTestSidecarMail(t, backend).Book()

	added := testMailBookAction(t, book.AddGroupMembers, fmt.Sprintf(`{"group":"family","expected_repo_id":%q,"member_ids":[%q,%q]}`, repoId, addedMember, refusedMember))
	if added.Ok || len(added.Added) != 1 || added.Added[0].id != [16]byte(addedMember) || len(added.Failed) != 1 ||
		added.Failed[0].Code != "group_changed" || added.Failed[0].MemberId.id != [16]byte(refusedMember) || added.Failed[0].Message != stale.Error() {
		t.Fatalf("a stale add %+v", added)
	}
	backend.set(func() { backend.actionErr = stale })
	removed := testMailBookAction(t, book.RemoveGroupMember, fmt.Sprintf(`{"group":"family","expected_repo_id":%q,"member_id":%q}`, repoId, refusedMember))
	deleted := testMailBookAction(t, book.DeleteAddress, fmt.Sprintf(`{"local_part":"family","expected_repo_id":%q}`, repoId))
	for _, answer := range []*sidecarMailBookAnswer{removed, deleted} {
		if answer.Ok || answer.Code != "group_changed" || answer.Message != stale.Error() || answer.ApprovalId != nil {
			t.Errorf("a stale write %+v", answer)
		}
	}
	expected := []testMailGroupWrite{
		{action: "add", group: "family", expectedRepoId: repoId, memberId: addedMember},
		{action: "add", group: "family", expectedRepoId: repoId, memberId: refusedMember},
		{action: "remove", group: "family", expectedRepoId: repoId, memberId: refusedMember},
		{action: "delete", group: "family", expectedRepoId: repoId},
	}
	if !slices.Equal(backend.groupWrites, expected) {
		t.Fatalf("group writes %+v, want %+v", backend.groupWrites, expected)
	}
}

// Every repo-scoped Book request refuses an unusable ID at decode, before dispatch.
func TestMailBookGroupWritesRejectInvalidRepoIds(t *testing.T) {
	backend := newTestMailBookBackend()
	book := newTestSidecarMail(t, backend).Book()
	repoId, memberId := sidecar.Id{0x52}, sidecar.Id{0x02}
	for _, action := range []struct {
		name   string
		call   func(string) (string, error)
		prefix string
	}{
		{"add", book.AddGroupMembers, fmt.Sprintf(`{"group":"family","member_ids":[%q]`, memberId)},
		{"remove", book.RemoveGroupMember, fmt.Sprintf(`{"group":"family","member_id":%q`, memberId)},
		{"delete", book.DeleteAddress, `{"local_part":"family"`},
	} {
		t.Run(action.name, func(t *testing.T) {
			for _, scope := range []struct{ name, suffix string }{
				{"null", `,"expected_repo_id":null}`},
				{"zero", fmt.Sprintf(`,"expected_repo_id":%q}`, sidecar.Id{})},
				{"not a string", `,"expected_repo_id":34}`},
				{"wrong length", `,"expected_repo_id":"malformed"}`},
				{"wrong separator", `,"expected_repo_id":"52000000_0000-0000-0000-000000000000"}`},
				{"bad hex", `,"expected_repo_id":"5200000z-0000-0000-0000-000000000000"}`},
				{"duplicate", fmt.Sprintf(`,"expected_repo_id":%q,"expected_repo_id":%q}`, repoId, repoId)},
				{"case alias", fmt.Sprintf(`,"expected_repo_id":%q,"EXPECTED_REPO_ID":%q}`, repoId, repoId)},
				{"trailing object", fmt.Sprintf(`} {"expected_repo_id":%q}`, repoId)},
			} {
				t.Run(scope.name, func(t *testing.T) {
					if answer, err := action.call(action.prefix + scope.suffix); answer != "" || !errors.Is(err, errSidecarMailBookRequest) {
						t.Fatalf("an invalid scope answered %s, %v", answer, err)
					}
				})
			}
		})
	}
	for _, create := range []func(string) (string, error){book.CreateAddress, book.CreateGroup} {
		if answer, err := create(fmt.Sprintf(`{"local_part":"family","expected_repo_id":%q}`, repoId)); answer != "" || !errors.Is(err, errSidecarMailBookRequest) {
			t.Fatalf("an unrelated create accepted a group repo scope: %s, %v", answer, err)
		}
	}
	if len(backend.groupWrites)+len(backend.createdGroups)+len(backend.createdAliases) != 0 {
		t.Fatal("a bad scope reached the backend")
	}
}

// Codes and UsedAt answer their lists; a closed mail answers every action unavailable and reaches nothing.
func TestMailBookCodesUsedAtAndClose(t *testing.T) {
	backend := newTestMailBookBackend()
	backend.codesAnswer = []*SidecarOneTimeCode{{Code: "418207", Source: sidecarOneTimeCodeSourceVault, EntryId: newId([16]byte{0x21}), ExpiresMillis: 1030}}
	backend.usedAtAnswer = map[sidecar.Id][]*SidecarUsedAt{{0x21}: {{RegistrableDomain: "shop.example", FirstMillis: 10, LastMillis: 20}}}
	mail := newTestSidecarMail(t, backend)
	book := mail.Book()
	codesJson, err := book.Codes(0)
	if err != nil || !strings.Contains(codesJson, `"code":"418207"`) || !strings.Contains(codesJson, `"source":"vault"`) {
		t.Fatalf("codes %s, %v", codesJson, err)
	}
	usedAtJson, err := book.UsedAt(sidecar.Id{0x21}.String())
	if err != nil || !strings.Contains(usedAtJson, `"registrable_domain":"shop.example"`) {
		t.Fatalf("used at %s, %v", usedAtJson, err)
	}
	mail.close()
	closedJson, err := book.CreateAddress(`{"local_part":"late"}`)
	if err != nil || !strings.Contains(closedJson, `"code":"`+sidecarMailCodeUnavailable+`"`) || len(backend.createdAliases) != 0 {
		t.Fatalf("a closed book %s, %v", closedJson, err)
	}
	if _, err := book.State(); err == nil {
		t.Error("a closed book answered a state")
	}
}

// A Team scope's addresses sit a label deeper, so the zone a burner's domain is spelled under is the shortest of the
// network's own; and where no address tells the zone, a site entry still joins the burner whose label leads its domain.
func TestMailBookJoinsCategoriesUnderTheNetworksZone(t *testing.T) {
	backend := newTestMailBookBackend()
	backend.aliasesAnswer = []*SidecarAlias{
		{Address: "bo@ops.net.example", Kind: "id", Known: true},
		{Address: "sam@net.example", Kind: "id", Known: true},
	}
	state, stateJson := testMailBookState(t, newTestSidecarMail(t, backend).Book())
	if len(state.Categories) != 2 || state.Categories[0].Domain != "otter-4821.net.example" || len(state.Categories[0].Sites) != 1 {
		t.Fatalf("categories under a scoped address %s", stateJson)
	}
	checkJson, err := newTestSidecarMail(t, backend).Book().CheckAddress("receipts")
	if err != nil || !strings.Contains(checkJson, `"address":"receipts@net.example"`) {
		t.Fatalf("a check under a scoped address %s, %v", checkJson, err)
	}

	backend.set(func() { backend.aliasesAnswer = nil })
	state, stateJson = testMailBookState(t, newTestSidecarMail(t, backend).Book())
	if len(state.Categories) != 2 || state.Categories[0].Domain != "" || len(state.Categories[0].Sites) != 1 || len(state.Entries) != 1 {
		t.Fatalf("categories with no zone %s", stateJson)
	}
}
