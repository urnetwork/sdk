//go:build !ios_extension && !js && !ios && !android

package sdk

// AN-4's first half (sdk-ui-goldens-mail): the app goldens of Book, Inbox, Support and Disclosures under
// testdata/app/<surface>/<case>.json, each written by the SDK call its README row names, so a field that moves, is
// renamed, is dropped or changes type fails here before an app's decoder meets it. Each golden is the call's whole
// answer, compared byte for byte with checkAppGolden, on synthetic values only: no golden holds a token, a real secret
// or a real address. A refusal the call answers as JSON has its own golden; one it answers as an error is asserted as
// an error with an empty answer. The cases are listed once, in appMailGoldens, which the README and the files must
// match.
//
// Book and Inbox are the SDK's own view controllers over SidecarMail's backend, which answer the same JSON on the local
// core and on ur daemon, so they are read over the mail tests' scripted backend. Support and Disclosures are read on
// the remote backend over a daemon answering the core's own types (each surface's own tests hold the local core and
// the daemon alike), and Support's release gate is read on a real local core. Inbox's Unsubscribe, Support's
// NewMessage and the Disclosures' shown acts wait for the tracks that add or change them (sdk-ui-mail-unsubscribe,
// sdk-ui-support-files, sdk-ui-disclosures); the README names them missing.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

var updateAppGoldens = flag.Bool("update-app-goldens", false, "rewrite app golden JSON from SDK answers")

func TestAppSupportStateGolden(t *testing.T) {
	const file = "testdata/app/support/state-release-off.json"
	world := newTestSidecarWorld(t)
	local := world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Support.ServiceEnabled = false
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	state, err := local.Support().State()
	if err != nil {
		t.Fatalf("read Support state with the release gate off: %v", err)
	}
	answer, err := (&Sidecar{}).Support().State()
	if answer != "" || !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Support state without a backend answered %q and %v", answer, err)
	}
	checkAppGolden(t, "Support state", file, state)
}

func checkAppGolden(t *testing.T, name string, file string, answer string) {
	t.Helper()
	if *updateAppGoldens {
		formatted, err := appGoldenIndent([]byte(answer))
		if err != nil {
			t.Fatalf("decode the %s answer: %v", name, err)
		}
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, formatted, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := appGoldenCompare(want, answer); err != nil {
		t.Errorf("%s differs from %s: %v", name, file, err)
	}
}

// answer's JSON indented two spaces with one newline after: the bytes a golden holds.
func appGoldenIndent(answer []byte) ([]byte, error) {
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, answer, "", "  "); err != nil {
		return nil, err
	}
	formatted.WriteByte('\n')
	return formatted.Bytes(), nil
}

// Whether answer, indented, is want's golden byte for byte: nil where it is, else what differs.
func appGoldenCompare(want []byte, answer string) error {
	got, err := appGoldenIndent([]byte(answer))
	if err != nil {
		return fmt.Errorf("the answer is not JSON: %w", err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("got\n%s\nwant\n%s", got, want)
	}
	return nil
}

// One golden of the mail half: its file under the sdk root and the call that writes it, as the README's row names it.
type appMailGolden struct {
	file string
	call string
}

// The surfaces of the mail half, each a directory under testdata/app holding only the goldens appMailGoldens lists.
func appMailGoldenSurfaces() []string {
	return []string{"book", "inbox", "support", "disclosures"}
}

// Every golden of the mail half, in the README's order.
func appMailGoldens() []*appMailGolden {
	return []*appMailGolden{
		{file: "testdata/app/book/state.json", call: `Sidecar.GetMail().Book().State()`},
		{file: "testdata/app/book/state-unavailable.json", call: `Sidecar.GetMail().Book().State()`},
		{file: "testdata/app/book/check-address-available.json", call: `Sidecar.GetMail().Book().CheckAddress("receipts")`},
		{file: "testdata/app/book/check-address-taken.json", call: `Sidecar.GetMail().Book().CheckAddress("sam")`},
		{file: "testdata/app/book/create-address.json", call: `Sidecar.GetMail().Book().CreateAddress({"local_part":"receipts"})`},
		{file: "testdata/app/book/create-address-refused-taken.json", call: `Sidecar.GetMail().Book().CreateAddress({"local_part":"receipts"})`},
		{file: "testdata/app/book/delete-address-approval.json", call: `Sidecar.GetMail().Book().DeleteAddress({"local_part":"receipts"})`},
		{file: "testdata/app/book/create-group.json", call: `Sidecar.GetMail().Book().CreateGroup({"local_part":"trip","display_name":"Trip","member_ids":["<me>","<member>"]})`},
		{file: "testdata/app/book/add-group-members-partial.json", call: `Sidecar.GetMail().Book().AddGroupMembers({"group":"family","member_ids":["<me>","<member>"]})`},
		{file: "testdata/app/book/pause-category.json", call: `Sidecar.GetMail().Book().PauseCategory({"address":"otter-4821","paused":true})`},
		{file: "testdata/app/book/create-category.json", call: `Sidecar.GetMail().Book().CreateCategory({"site":"shop.example"})`},
		{file: "testdata/app/book/create-category-no-vault-entry.json", call: `Sidecar.GetMail().Book().CreateCategory({"site":"news.example"})`},
		{file: "testdata/app/book/entry.json", call: `Sidecar.GetMail().Book().Entry("<entry>")`},
		{file: "testdata/app/book/put-entry.json", call: `Sidecar.GetMail().Book().PutEntry({"title":"news.example","password":"<password>"})`},
		{file: "testdata/app/book/codes.json", call: `Sidecar.GetMail().Book().Codes(0)`},
		{file: "testdata/app/book/used-at.json", call: `Sidecar.GetMail().Book().UsedAt("<entry>")`},
		{file: "testdata/app/inbox/state.json", call: `Sidecar.GetMail().Inbox().State()`},
		{file: "testdata/app/inbox/state-unavailable.json", call: `Sidecar.GetMail().Inbox().State()`},
		{file: "testdata/app/inbox/list.json", call: `Sidecar.GetMail().Inbox().List({"inboxes":true,"limit":2})`},
		{file: "testdata/app/inbox/list-empty.json", call: `Sidecar.GetMail().Inbox().List({"folder":"archive"})`},
		{file: "testdata/app/inbox/read.json", call: `Sidecar.GetMail().Inbox().Read("<message>")`},
		{file: "testdata/app/inbox/read-refused-invalid.json", call: `Sidecar.GetMail().Inbox().Read("202611")`},
		{file: "testdata/app/inbox/flag.json", call: `Sidecar.GetMail().Inbox().Flag({"ids":["<message>","<message>"],"verdict":"not_spam","seen":true})`},
		{file: "testdata/app/inbox/status.json", call: `Sidecar.GetMail().Inbox().Status()`},
		{file: "testdata/app/support/state-release-off.json", call: `Sidecar.Support().State()`},
		{file: "testdata/app/support/conversation.json", call: `Sidecar.Support().Conversation({"status":"in_progress"})`},
		{file: "testdata/app/support/conversation-page.json", call: `Sidecar.Support().Conversation({"limit":20})`},
		{file: "testdata/app/support/send-queued.json", call: `Sidecar.Support().Send({"text":"<text>","entry":"100171","logs":true})`},
		{file: "testdata/app/support/send-approval-pending.json", call: `Sidecar.Support().Send({"text":"<text>"})`},
		{file: "testdata/app/support/send-refused-release-off.json", call: `Sidecar.Support().Send({"text":"<text>"})`},
		{file: "testdata/app/support/send-refused-secret-warned.json", call: `Sidecar.Support().Send({"text":"<text>","files":[<file>,<file>]})`},
		{file: "testdata/app/support/send-refused-file.json", call: `Sidecar.Support().Send({"text":"<text>","files":[<file>,<file>]})`},
		{file: "testdata/app/support/send-refused-too-long.json", call: `Sidecar.Support().Send({"text":"<text>"})`},
		{file: "testdata/app/support/send-refused-disclosure-required.json", call: `Sidecar.Support().Send({"text":"<text>"})`},
		{file: "testdata/app/support/send-refused-rate-limited.json", call: `Sidecar.Support().Send({"text":"<text>"})`},
		{file: "testdata/app/support/settings.json", call: `Sidecar.Support().Settings()`},
		{file: "testdata/app/support/logs.json", call: `Sidecar.Support().Logs({"sent":"<client_ref>"})`},
		{file: "testdata/app/support/update.json", call: `Sidecar.Support().AddListener(listener): OnUpdate(updateJson)`},
		{file: "testdata/app/support/update-settings.json", call: `Sidecar.Support().AddListener(listener): OnUpdate(updateJson)`},
		{file: "testdata/app/support/notification-reply.json", call: `Sidecar.Support().AddNotificationListener(listener): OnNotification(notificationJson)`},
		{file: "testdata/app/support/notification-status.json", call: `Sidecar.Support().AddNotificationListener(listener): OnNotification(notificationJson)`},
		{file: "testdata/app/support/state-change.json", call: `Sidecar.Support().AddStateListener(listener): OnStateChanged(stateJson)`},
		{file: "testdata/app/support/state-change-unread.json", call: `Sidecar.Support().AddStateListener(listener): OnStateChanged(stateJson)`},
		{file: "testdata/app/disclosures/list.json", call: `Sidecar.Disclosures()`},
		{file: "testdata/app/disclosures/list-acknowledged.json", call: `Sidecar.Disclosures()`},
	}
}

// The case's golden file of name under surface: its file, failing the test where appMailGoldens has no such case.
func appMailGoldenFile(t *testing.T, surface string, name string) string {
	t.Helper()
	file := "testdata/app/" + surface + "/" + name
	if !slices.ContainsFunc(appMailGoldens(), func(golden *appMailGolden) bool { return golden.file == file }) {
		t.Fatalf("no mail golden case %s", file)
	}
	return file
}

// The mail tests' book backend with the codes, the used-at domains and the group repo a golden reads.
func newTestAppBookBackend() *testMailBackend {
	backend := newTestMailBookBackend()
	backend.createdGroupRepoId = sidecar.Id{0x0f, 0x01}
	backend.codesAnswer = []*SidecarOneTimeCode{
		{Code: "418207", Source: sidecarOneTimeCodeSourceVault, EntryId: newId([16]byte{0x21}), TimeMillis: 1794312000000, ExpiresMillis: 1794312030000},
		{Code: "482913", Source: sidecarOneTimeCodeSourceMail, Address: "sam@net.example", MessageId: newId([16]byte{0x4d, 0x01}), Month: 202611,
			TimeMillis: 1794312000010, ExpiresMillis: 1794312600010},
	}
	backend.usedAtAnswer = map[sidecar.Id][]*SidecarUsedAt{
		{0x21}: {{RegistrableDomain: "shop.example", FirstMillis: 1794300000000, LastMillis: 1794312000000}},
	}
	return backend
}

// answerJson decoded as a Book action's answer.
func testAppMailBookAnswer(t *testing.T, answerJson string) *sidecarMailBookAnswer {
	t.Helper()
	answer := &sidecarMailBookAnswer{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
		t.Fatalf("decode %s: %v", answerJson, err)
	}
	return answer
}

// Book's state and reads: the whole book, the book with two parts unreadable, an address checked free and taken, a
// vault entry with its password and notes, the codes and the domains an entry's address got mail from. The state
// carries no password, note or TOTP secret, and a malformed entry id is the call's error with no JSON.
func TestAppBookGoldens(t *testing.T) {
	book := newTestSidecarMail(t, newTestAppBookBackend()).Book()
	stateJson, err := book.State()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"a synthetic password", "a synthetic note"} {
		if strings.Contains(stateJson, secret) {
			t.Fatalf("the book's state holds %q", secret)
		}
	}
	checkAppGolden(t, "Book state", appMailGoldenFile(t, "book", "state.json"), stateJson)

	unreadable := newTestAppBookBackend()
	unreadable.vaultErr = sidecar.ErrMailVaultNotConsented
	unreadable.coverageErr = errors.New("the receiver's coverage could not be told")
	unreadable.coverage = ""
	unavailableJson, err := newTestSidecarMail(t, unreadable).Book().State()
	if err != nil {
		t.Fatal(err)
	}
	unavailable := &sidecarMailBookState{}
	if err := json.Unmarshal([]byte(unavailableJson), unavailable); err != nil || len(unavailable.Unavailable) != 2 {
		t.Fatalf("want two parts unavailable, got %s: %v", unavailableJson, err)
	}
	checkAppGolden(t, "Book state, parts unavailable", appMailGoldenFile(t, "book", "state-unavailable.json"), unavailableJson)

	availableJson, err := book.CheckAddress("receipts")
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book address check, available", appMailGoldenFile(t, "book", "check-address-available.json"), availableJson)
	takenJson, err := book.CheckAddress("sam")
	if err != nil {
		t.Fatal(err)
	}
	if taken := testAppMailBookAnswer(t, takenJson); taken.Available == nil || *taken.Available || taken.Reason != "taken" {
		t.Fatalf("want the address taken, got %s", takenJson)
	}
	checkAppGolden(t, "Book address check, taken", appMailGoldenFile(t, "book", "check-address-taken.json"), takenJson)

	entryJson, err := book.Entry(sidecar.Id{0x21}.String())
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book entry", appMailGoldenFile(t, "book", "entry.json"), entryJson)
	if answer, err := book.Entry("not an id"); answer != "" || !errors.Is(err, errSidecarMailBookRequest) {
		t.Fatalf("a malformed entry id answered %q and %v", answer, err)
	}

	codesJson, err := book.Codes(0)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book codes", appMailGoldenFile(t, "book", "codes.json"), codesJson)
	usedAtJson, err := book.UsedAt(sidecar.Id{0x21}.String())
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book used at", appMailGoldenFile(t, "book", "used-at.json"), usedAtJson)
}

// Book's actions: an address made, an address another holds refused with its code, a removal the approval gate holds,
// a group made with both members, members added where one is refused, a category paused, a category made with its
// vault entry and one made whose entry was not written, and an entry put. A refusal and an approval are answers, never
// errors; a request that does not parse is the call's error.
func TestAppBookActionGoldens(t *testing.T) {
	backend := newTestAppBookBackend()
	book := newTestSidecarMail(t, backend).Book()
	me, member := newId([16]byte{0x01}), newId([16]byte{0x02})

	createdJson, err := book.CreateAddress(`{"local_part":"receipts"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book address made", appMailGoldenFile(t, "book", "create-address.json"), createdJson)

	backend.set(func() { backend.actionErr = sidecar.ErrMailConfigAddressTaken })
	takenJson, err := book.CreateAddress(`{"local_part":"receipts"}`)
	if err != nil {
		t.Fatal(err)
	}
	if taken := testAppMailBookAnswer(t, takenJson); taken.Ok || taken.Code != sidecarMailCodeTaken {
		t.Fatalf("want the address refused as taken, got %s", takenJson)
	}
	checkAppGolden(t, "Book address refused", appMailGoldenFile(t, "book", "create-address-refused-taken.json"), takenJson)

	backend.set(func() { backend.actionErr = &sidecar.ApprovalPendingError{ApprovalId: sidecar.Id{0x0a, 0x9e}} })
	heldJson, err := book.DeleteAddress(`{"local_part":"receipts"}`)
	if err != nil {
		t.Fatal(err)
	}
	if held := testAppMailBookAnswer(t, heldJson); held.Ok || held.ApprovalId == nil {
		t.Fatalf("want the removal held for approval, got %s", heldJson)
	}
	checkAppGolden(t, "Book removal held", appMailGoldenFile(t, "book", "delete-address-approval.json"), heldJson)

	backend.set(func() { backend.actionErr = nil })
	members := `"member_ids":["` + me.String() + `","` + member.String() + `"]`
	groupJson, err := book.CreateGroup(`{"local_part":"trip","display_name":"Trip",` + members + `}`)
	if err != nil {
		t.Fatal(err)
	}
	if group := testAppMailBookAnswer(t, groupJson); !group.Ok || group.RepoId == nil || len(group.Added) != 2 {
		t.Fatalf("want the group made with both members, got %s", groupJson)
	}
	checkAppGolden(t, "Book group made", appMailGoldenFile(t, "book", "create-group.json"), groupJson)

	backend.set(func() { backend.memberErrs = map[[16]byte]error{member.id: sidecar.ErrMailConfigNotOwner} })
	partialJson, err := book.AddGroupMembers(`{"group":"family",` + members + `}`)
	if err != nil {
		t.Fatal(err)
	}
	if partial := testAppMailBookAnswer(t, partialJson); partial.Ok || len(partial.Added) != 1 || len(partial.Failed) != 1 {
		t.Fatalf("want one member added and one refused, got %s", partialJson)
	}
	checkAppGolden(t, "Book members added in part", appMailGoldenFile(t, "book", "add-group-members-partial.json"), partialJson)

	backend.set(func() { backend.memberErrs = nil })
	pausedJson, err := book.PauseCategory(`{"address":"otter-4821","paused":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book category paused", appMailGoldenFile(t, "book", "pause-category.json"), pausedJson)

	backend.set(func() {
		backend.createdBurner = &sidecarMailBurnerCreated{
			address: "you@otter-4821.net.example", label: "otter-4821", entryId: newId([16]byte{0x23}), coverageCopy: sidecar.MailIndexerPrompt,
		}
	})
	categoryJson, err := book.CreateCategory(`{"site":"shop.example"}`)
	if err != nil {
		t.Fatal(err)
	}
	if category := testAppMailBookAnswer(t, categoryJson); !category.Ok || category.Label == "" || category.EntryId == nil {
		t.Fatalf("want a category made with its vault entry, got %s", categoryJson)
	}
	checkAppGolden(t, "Book category made", appMailGoldenFile(t, "book", "create-category.json"), categoryJson)

	backend.set(func() {
		backend.createdBurner = &sidecarMailBurnerCreated{address: "you@heron-0937.net.example", label: "heron-0937", noVaultEntry: true}
	})
	unwrittenJson, err := book.CreateCategory(`{"site":"news.example"}`)
	if err != nil {
		t.Fatal(err)
	}
	if unwritten := testAppMailBookAnswer(t, unwrittenJson); !unwritten.Ok || !unwritten.NoVaultEntry || unwritten.EntryId != nil {
		t.Fatalf("want a category made without its vault entry, got %s", unwrittenJson)
	}
	checkAppGolden(t, "Book category made, no vault entry", appMailGoldenFile(t, "book", "create-category-no-vault-entry.json"), unwrittenJson)

	putJson, err := book.PutEntry(`{"title":"news.example","password":"another synthetic password"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Book entry put", appMailGoldenFile(t, "book", "put-entry.json"), putJson)

	if answer, err := book.CreateAddress(`{"local_part":"receipts","shadow":1}`); answer != "" || !errors.Is(err, errSidecarMailBookRequest) {
		t.Fatalf("a malformed request answered %q and %v", answer, err)
	}
}

// A burner's message in the spam folder by the filter's call, as a list names it.
func testAppInboxSpamMessage() *sidecar.MailInboxMessage {
	message := testMailInboxMessage(2)
	message.Address, message.AddressKind, message.BurnerLabel = "shop@otter-4821.net.example", "burner", "otter-4821"
	message.From, message.Subject, message.Snippet = "Deals <deals@offers.example>", "A synthetic offer", "A synthetic offer's first words."
	message.ByteCount, message.TimeMillis, message.Code = 2048, 1794311000000, ""
	message.Labels, message.Spam, message.SpamReason, message.SpamScore = []string{"spam"}, true, sidecar.MailInboxSpamReasonFilter, 912
	message.TlsLabel = "opportunistic"
	return message
}

// Inbox's answers: the unread counts and the counts unreadable, a page of the person's All inboxes with a burner's spam
// message and the next page's cursor, an empty folder, a message read with its header, text and attachment, an id
// out of shape refused with its code, a flag that taught the filter, and mail's status. A refusal is an answer, never
// an error; a request that does not parse is the call's error with no JSON.
func TestAppInboxGoldens(t *testing.T) {
	backend := newTestMailReadBackend()
	first := testMailInboxMessage(1)
	first.Snippet, first.ByteCount, first.AttachmentCount = "Still on for the market?", 1536, 1
	backend.page = &sidecar.MailInboxPage{
		Messages:   []*sidecar.MailInboxMessage{first, testAppInboxSpamMessage()},
		NextCursor: "1794311000000." + sidecar.Id{0x4d, 2}.String(),
	}
	backend.message = &sidecar.MailInboxRead{
		MailInboxMessage: *first, Text: "Still on for the market?", TlsStatement: "Validated: a synthetic statement",
		ReplyFrom: "sam@net.example", Headers: []*sidecar.MailInboxHeader{{Name: "Subject", Value: "Saturday plans"}},
		Attachments: []*sidecar.MailInboxAttachment{{
			Index: 0, Name: "map.png", Type: "image/png", ByteCount: 1024,
			Link: "ur://mail/" + first.RepoId.String() + "/202611/" + sidecar.Id{0x4d, 1}.String() + "/0",
		}},
	}
	inbox := newTestSidecarMail(t, backend).Inbox()

	stateJson, err := inbox.State()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox state", appMailGoldenFile(t, "inbox", "state.json"), stateJson)
	listJson, err := inbox.List(`{"inboxes":true,"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox list", appMailGoldenFile(t, "inbox", "list.json"), listJson)
	readJson, err := inbox.Read(first.Id)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox read", appMailGoldenFile(t, "inbox", "read.json"), readJson)
	refusedJson, err := inbox.Read("202611")
	if err != nil {
		t.Fatal(err)
	}
	if refused := testMailInboxAnswerer(t)(refusedJson, nil); refused.Ok || refused.Code != sidecarMailCodeInvalid {
		t.Fatalf("want an id out of shape refused, got %s", refusedJson)
	}
	checkAppGolden(t, "Inbox read refused", appMailGoldenFile(t, "inbox", "read-refused-invalid.json"), refusedJson)
	flagJson, err := inbox.Flag(`{"ids":["` + first.Id + `","` + testMailInboxMessage(2).Id + `"],"verdict":"not_spam","seen":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox flag", appMailGoldenFile(t, "inbox", "flag.json"), flagJson)
	statusJson, err := inbox.Status()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox status", appMailGoldenFile(t, "inbox", "status.json"), statusJson)

	backend.setRead(func() { backend.page = &sidecar.MailInboxPage{} })
	emptyJson, err := inbox.List(`{"folder":"archive"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox list, empty", appMailGoldenFile(t, "inbox", "list-empty.json"), emptyJson)

	backend.setRead(func() { backend.readErr = sidecar.ErrMailUnbound })
	unavailableJson, err := inbox.State()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Inbox state, counts unavailable", appMailGoldenFile(t, "inbox", "state-unavailable.json"), unavailableJson)

	if answer, err := inbox.List(`{"folder":"inbox","shadow":1}`); answer != "" || !errors.Is(err, errSidecarMailInboxRequest) {
		t.Fatalf("a malformed request answered %q and %v", answer, err)
	}
}

// Sets what daemon answers method with.
func testAppSupportReply(daemon *testSupportDaemon, method string, reply any) {
	daemon.stateLock.Lock()
	defer daemon.stateLock.Unlock()
	daemon.replies[method] = reply
}

// A notification listener that keeps each notification's JSON as the app reads it.
type testAppSupportNotificationListener struct {
	heard chan string
}

func (self *testAppSupportNotificationListener) OnNotification(notificationJson string) {
	self.heard <- notificationJson
}

// A state listener that keeps each change's JSON as the app reads it.
type testAppSupportStateListener struct {
	heard chan string
}

func (self *testAppSupportStateListener) OnStateChanged(stateJson string) {
	self.heard <- stateJson
}

// Support's answers on the remote backend from the daemon's own types: the conversation with an item read whole and
// one still in the outbox; a page with its cursor, its unread reply and its outbox; a message queued with its bundle's
// manifest and one waiting on an approval; each refusal shape Send answers, which is an answer and not an error: the
// scan's warning on a file, a refused file, text past the bound, a disclosure to read and the rate limit's wait; the
// person's switches with the network's restrictions; a sent message's log bundle; an update a listener hears and the
// update of type settings it hears when the switches change; the notifications of support's reply and move; and the
// state listener's change, read and unread. The release gate's refusal is read on a real local core. A Sidecar with no
// core answers an error and no JSON.
func TestAppSupportGoldens(t *testing.T) {
	stub := &sidecar.SupportItemStub{
		Entry: "100171", Status: "in_progress", Senders: []string{"you", "release-bot"}, Messages: 2, Replies: 1, UnreadReplies: 1,
		FirstMillis: 1794300000000, UpdatedMillis: 1794312000000,
	}
	read := &sidecar.SupportReadResult{Entry: "100171", Status: "in_progress", Messages: []*sidecar.SupportReadMessage{
		{Seq: 1, From: "you", Tier: sidecar.SupportTierHuman, Text: "The VPN drops after sleep.", Millis: 1794300000000},
		{Seq: 2, From: "support", Text: "Thanks: we are looking at it.", Millis: 1794312000000, Reply: true},
	}}
	outbox := &sidecar.SupportItemStub{Status: "sending", Senders: []string{"you"}, Waiting: []string{"05050505050505050505050505050505"}}
	manifest := &sidecar.SupportLogManifest{
		Events: 2, First: 1794311990000, Last: 1794312000000, ByteCount: 512, Sha256: bytes.Repeat([]byte{0x5a}, 32),
		Codes: []*sidecar.SupportLogCodeCount{{Component: "app", Code: "started", Count: 1}, {Component: "vpn", Code: "tunnel_down", Count: 1}},
	}
	networkAgents, networkLogs := true, false
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportList: &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{stub, outbox}},
		sidecarControlMethodSupportShow: read,
		sidecarControlMethodSupportSend: &sidecarSupportSendAnswer{Result: &sidecar.SupportSendResult{
			Outcome: sidecar.SupportOutcomeQueued, ClientRef: "03030303030303030303030303030303", Entry: "100171", Manifest: manifest,
		}},
		sidecarControlMethodSupportSettings: &sidecarControlSupportSettingsView{
			SupportPersonKey: sidecar.SupportPersonKey{Agents: true, AgentLogs: false}, NetworkAgents: &networkAgents, NetworkLogs: &networkLogs,
		},
		sidecarControlMethodSupportLogs: &sidecarControlSupportLogsReply{Manifest: manifest, Document: &sidecar.SupportLogBundleDocument{
			Format: sidecar.SupportLogBundleFormat,
			Header: &sidecar.SupportLogBundleHeader{
				Version: "2026.12.15-1", Channel: "beta", Os: "android", Arch: "arm64", Registry: 1, First: 1794311990000, Last: 1794312000000,
				Events: 2,
			},
			Events: []*sidecar.SupportLogBundleEvent{
				{T: 1794311990000, Component: "app", Code: "started", Severity: "info", Fields: map[string]any{"release": "2026.12.15-1"}},
				{T: 1794312000000, Component: "vpn", Code: "tunnel_down", Severity: "warn"},
			},
		}},
	})
	support := (&Sidecar{remote: daemon}).Support()

	conversationJson, err := support.Conversation(`{"status":"in_progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support conversation", appMailGoldenFile(t, "support", "conversation.json"), conversationJson)
	sendJson, err := support.Send(`{"text":"It drops again.","entry":"100171","logs":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support message queued", appMailGoldenFile(t, "support", "send-queued.json"), sendJson)
	settingsJson, err := support.Settings()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support settings", appMailGoldenFile(t, "support", "settings.json"), settingsJson)
	logsJson, err := support.Logs(`{"sent":"03030303030303030303030303030303"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support logs", appMailGoldenFile(t, "support", "logs.json"), logsJson)

	testAppSupportReply(daemon, sidecarControlMethodSupportSend, &sidecarSupportSendAnswer{Result: &sidecar.SupportSendResult{
		Outcome: sidecar.SupportOutcomeApprovalPending, ClientRef: "04040404040404040404040404040404", ApprovalId: &sidecar.Id{0x0a, 0x9f},
	}})
	approvalJson, err := support.Send(`{"text":"Please look at my bill."}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support message held for approval", appMailGoldenFile(t, "support", "send-approval-pending.json"), approvalJson)

	// each refusal's fields as the core's SendAnswer makes them, which ur daemon's support.send answers;
	// TestSidecarSupportSendRefusalsCarryTheirFields holds the same fields from the core's own scan and limits on both
	// backends, and the rate limit's wait here is fixed where the core's moves with its clock
	local := newTestSidecarWorld(t).open(t)
	core, err := local.Core().Support()
	if err != nil {
		t.Fatal(err)
	}
	files := `"files":[{"name":"notes.txt","data":"YSBzeW50aGV0aWMgbm90ZQ=="},{"name":"env.txt","data":"YSBzeW50aGV0aWMgZmlsZQ=="}]`
	for _, refused := range []struct {
		name    string
		file    string
		request string
		refusal *sidecar.SupportRefusalError
	}{
		{
			name: "a secret in the second file", file: "send-refused-secret-warned.json", request: `{"text":"See the files.",` + files + `}`,
			refusal: &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalSecretWarned, SecretClass: "github-pat", SecretOffset: 6, FileIndex: 1},
		},
		{
			name: "a file of no type the form takes", file: "send-refused-file.json", request: `{"text":"See the files.",` + files + `}`,
			refusal: &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalFileRefused, FileIndex: 1},
		},
		{
			name: "text past the bound", file: "send-refused-too-long.json", request: `{"text":"A synthetic message."}`,
			refusal: &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalTooLong, FileIndex: -1},
		},
		{
			name: "a newer disclosure", file: "send-refused-disclosure-required.json", request: `{"text":"A synthetic message."}`,
			refusal: &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalDisclosureRequired, DisclosureId: sidecar.SupportDisclosureId, FileIndex: -1},
		},
		{
			name: "past the hour's limit", file: "send-refused-rate-limited.json", request: `{"text":"A synthetic message."}`,
			refusal: &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalRateLimited, RetryAfter: 59 * time.Minute, FileIndex: -1},
		},
	} {
		answer, err := core.SendAnswer(sidecar.SupportSurfacePerson, nil, refused.refusal)
		if err != nil {
			t.Fatal(err)
		}
		testAppSupportReply(daemon, sidecarControlMethodSupportSend, answer)
		refusedJson, err := support.Send(refused.request)
		if err != nil {
			t.Fatalf("%s: %v", refused.name, err)
		}
		checkAppGolden(t, "Support message refused, "+refused.name, appMailGoldenFile(t, "support", refused.file), refusedJson)
	}

	paging := newTestSupportReadingDaemon(map[string]any{sidecarControlMethodSupportPage: &sidecar.SupportPage{
		V: 1, Cursor: "synthetic-next",
		Items: []*sidecar.SupportPageItem{{
			Stub: stub,
			Messages: []*sidecar.SupportPageMessage{
				{
					SupportReadMessage: read.Messages[0], ClientRef: "03030303030303030303030303030303",
					Files:  []*sidecar.SupportPageFile{{Name: "notes.txt", Type: "text", Bytes: 16}},
					Bundle: &sidecar.SupportPageBundle{Events: 2, First: 1794311990000, Last: 1794312000000, Bytes: 512, Kept: true},
				},
				{SupportReadMessage: read.Messages[1], Unread: true},
			},
		}},
		Outbox: []*sidecar.SupportPageOutbox{{ClientRef: "05050505050505050505050505050505", State: "sending", CreatedMillis: 1794312100000}},
	}})
	pageJson, err := (&Sidecar{ctx: t.Context(), remote: paging}).Support().Conversation(`{"limit":20}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support conversation page", appMailGoldenFile(t, "support", "conversation-page.json"), pageJson)

	// the daemon's state watch: first the settings Settings answered, then, once settingsMoved closes, the person's
	// switch off, which the listener hears as an update of type settings
	settingsMoved := make(chan struct{})
	daemon.stateLock.Lock()
	daemon.live = map[string]testSupportLiveMethod{
		sidecarControlMethodSupportStateWatch: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			view := &sidecar.SupportSettingsView{SupportPersonKey: sidecar.SupportPersonKey{Agents: true}, NetworkAgents: true}
			if params.Revision == 0 {
				return &sidecar.SupportStateChange{Revision: 1, Settings: view}, nil
			}
			if params.Revision == 1 {
				select {
				case <-settingsMoved:
					view.Agents = false
					return &sidecar.SupportStateChange{Revision: 2, Settings: view}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	daemon.stateLock.Unlock()
	listener := &testSupportListener{heard: make(chan struct{}, 8)}
	sub, err := support.AddListener(listener)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	daemon.updates <- []*sidecar.SupportUpdate{{
		Product: "urnetwork", Entry: "100171", Seq: 3, Type: "status", Status: "fixed", FixedIn: "2026.12.15-1", Final: true,
		Agents: []string{"release-bot"},
	}}
	heard := func(count int) string {
		select {
		case <-listener.heard:
		case <-time.After(testSidecarTimeout):
			t.Fatalf("the listener heard %d updates, want %d", count-1, count)
		}
		listener.stateLock.Lock()
		defer listener.stateLock.Unlock()
		if len(listener.updates) != count {
			t.Fatalf("the listener heard %v, want %d updates", listener.updates, count)
		}
		return listener.updates[count-1]
	}
	checkAppGolden(t, "Support update", appMailGoldenFile(t, "support", "update.json"), heard(1))
	close(settingsMoved)
	settingsUpdateJson := heard(2)
	if !testSupportIsSettingsUpdate(settingsUpdateJson) {
		t.Fatalf("want an update of type settings, got %s", settingsUpdateJson)
	}
	checkAppGolden(t, "Support update, settings", appMailGoldenFile(t, "support", "update-settings.json"), settingsUpdateJson)

	// support's reply and its move, each a notification with no reply's text and no agent, on a daemon of their own
	notifying := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportSettings: &sidecar.SupportPersonKey{Agents: true, AgentLogs: true},
		sidecarControlMethodSupportList: &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{
			{Entry: "100171", Status: "fixed", Replies: 1, UnreadReplies: 1},
		}},
	})
	notifications := &testAppSupportNotificationListener{heard: make(chan string, 8)}
	notificationSub, err := (&Sidecar{remote: notifying}).Support().AddNotificationListener(notifications)
	if err != nil {
		t.Fatal(err)
	}
	defer notificationSub.Close()
	notifying.updates <- []*sidecar.SupportUpdate{
		{Product: "urnetwork", Entry: "100171", Seq: 2, Type: "note", Status: "in_progress", Agents: []string{"release-bot"}},
		{Product: "urnetwork", Entry: "100171", Seq: 4, Type: "status", Status: "fixed", FixedIn: "2026.12.15-1", Final: true},
	}
	for _, name := range []string{"notification-reply.json", "notification-status.json"} {
		select {
		case notificationJson := <-notifications.heard:
			checkAppGolden(t, "Support notification", appMailGoldenFile(t, "support", name), notificationJson)
		case <-time.After(testSidecarTimeout):
			t.Fatalf("no notification for %s", name)
		}
	}

	// the state listener's changes, on a daemon of their own: State's view and Settings' view together, then both
	// unread, as while the core answers an error for each
	stating := newTestSupportDaemon(map[string]any{})
	stating.live = map[string]testSupportLiveMethod{
		sidecarControlMethodSupportStateWatch: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			switch params.Revision {
			case 0:
				return &sidecar.SupportStateChange{
					Revision: 1,
					State:    &sidecar.SupportStateView{Version: 1, Open: true, Reached: true, ReachedAtMillis: 1794312000000},
					Settings: &sidecar.SupportSettingsView{SupportPersonKey: sidecar.SupportPersonKey{Agents: true}, NetworkAgents: true},
				}, nil
			case 1:
				return &sidecar.SupportStateChange{Revision: 2}, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	states := &testAppSupportStateListener{heard: make(chan string, 8)}
	stateSub, err := (&Sidecar{remote: stating}).Support().AddStateListener(states)
	if err != nil {
		t.Fatal(err)
	}
	defer stateSub.Close()
	for _, name := range []string{"state-change.json", "state-change-unread.json"} {
		select {
		case stateJson := <-states.heard:
			checkAppGolden(t, "Support state change", appMailGoldenFile(t, "support", name), stateJson)
		case <-time.After(testSidecarTimeout):
			t.Fatalf("no state change for %s", name)
		}
	}

	releaseOffJson, err := local.Support().Send(`{"text":"The VPN drops after sleep."}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Support message refused, release off", appMailGoldenFile(t, "support", "send-refused-release-off.json"), releaseOffJson)

	if answer, err := (&Sidecar{}).Support().Conversation(""); answer != "" || !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// Disclosures' list on the remote backend from the daemon's registry over a synthetic policy: as first read, and once
// the person acknowledged engy's disclosure and an Owner acknowledged it for the network. A Sidecar with no core, and
// a device with no verified policy, answer an error and no JSON.
func TestAppDisclosuresGoldens(t *testing.T) {
	source := &testSdkDisclosureSource{policy: testSdkDisclosurePolicy()}
	daemon := newTestDisclosureDaemon(t, source)
	app := newTestDisclosureSidecar(daemon)

	listJson, err := app.Disclosures()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Disclosures list", appMailGoldenFile(t, "disclosures", "list.json"), listJson)

	if err := app.AckDisclosure("inference:engy"); err != nil {
		t.Fatal(err)
	}
	if err := app.AckNetworkDisclosure("inference:engy"); err != nil {
		t.Fatal(err)
	}
	acknowledgedJson, err := app.Disclosures()
	if err != nil {
		t.Fatal(err)
	}
	list := &sidecar.ComputeDisclosureList{}
	if err := json.Unmarshal([]byte(acknowledgedJson), list); err != nil || len(list.Disclosures) == 0 ||
		!list.Disclosures[0].Covered || list.Disclosures[0].Network == nil {
		t.Fatalf("want engy's disclosure covered and acknowledged for the network, got %s: %v", acknowledgedJson, err)
	}
	checkAppGolden(t, "Disclosures list, acknowledged", appMailGoldenFile(t, "disclosures", "list-acknowledged.json"), acknowledgedJson)

	source.set(nil)
	if answer, err := app.Disclosures(); answer != "" || !errors.Is(err, sidecar.ErrComputeDisclosurePolicyUnavailable) {
		t.Fatalf("no verified policy answered %q and %v", answer, err)
	}
	if answer, err := (&Sidecar{}).Disclosures(); answer != "" || !errors.Is(err, errSidecarDisclosuresNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// The README's table rows: each golden file it names, with the call beside it.
func appMailGoldenReadmeRows(t *testing.T) map[string]string {
	t.Helper()
	readme, err := os.ReadFile("testdata/app/README.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	row := regexp.MustCompile("^\\| `([^`]+)` \\| `([^`]+)` \\|")
	for _, line := range strings.Split(string(readme), "\n") {
		if match := row.FindStringSubmatch(line); match != nil {
			rows["testdata/app/"+match[1]] = match[2]
		}
	}
	return rows
}

// Every case of the mail half is present: its golden file exists and the README names it with its call; each mail
// surface's directory holds no golden the list does not name; and every golden file the README names exists.
func TestAppMailGoldensListed(t *testing.T) {
	rows := appMailGoldenReadmeRows(t)
	listed := map[string]bool{}
	for _, golden := range appMailGoldens() {
		if listed[golden.file] {
			t.Errorf("the case %s is listed twice", golden.file)
		}
		listed[golden.file] = true
		if _, err := os.Stat(golden.file); err != nil {
			t.Errorf("the case %s has no golden: %v", golden.file, err)
		}
		if call, ok := rows[golden.file]; !ok || call != golden.call {
			t.Errorf("the README names %s with the call %q, want %q", golden.file, call, golden.call)
		}
	}
	for _, surface := range appMailGoldenSurfaces() {
		files, err := filepath.Glob(filepath.Join("testdata/app", surface, "*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Errorf("the surface %s has no golden", surface)
		}
		for _, file := range files {
			if !listed[filepath.ToSlash(file)] {
				t.Errorf("%s is no listed case", file)
			}
		}
	}
	for file := range rows {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the README names %s, which does not exist: %v", file, err)
		}
	}
}

// The changes a golden must catch, by name; each is planted on the golden's own lines by appMailGoldenPlant.
func appMailGoldenPlants() []string {
	return []string{"a field changes type", "a field is renamed", "a field moves", "a field is dropped"}
}

// One member line of an indented golden: its indent, its quoted name, its value and the comma after it, if any.
var appMailGoldenMemberLine = regexp.MustCompile(`^(\s*)("(?:[^"\\]|\\.)*"): (.*?)(,?)$`)

// Whether value, a member line's value, is whole on that line rather than the start of an object or an array.
func appMailGoldenWhole(value string) bool {
	return value != "{" && value != "["
}

// golden, an indented golden, with plant made on its lines, as the compact JSON an answer would be; false where the
// golden has nowhere to plant it. Every planted text is JSON, so the comparison, not a parse, must catch it.
func appMailGoldenPlant(golden []byte, plant string) (string, bool) {
	lines := strings.Split(strings.TrimSuffix(string(golden), "\n"), "\n")
	planted := false
	for i := 0; i < len(lines) && !planted; i += 1 {
		match := appMailGoldenMemberLine.FindStringSubmatch(lines[i])
		if match == nil {
			continue
		}
		indent, name, value, comma := match[1], match[2], match[3], match[4]
		switch plant {
		case "a field changes type":
			if !appMailGoldenWhole(value) || value == "[]" || value == "{}" {
				continue
			}
			if strings.HasPrefix(value, `"`) {
				value = "1"
			} else {
				value = strconv.Quote(value)
			}
			lines[i] = indent + name + ": " + value + comma
		case "a field is renamed":
			lines[i] = indent + strings.TrimSuffix(name, `"`) + `_renamed": ` + value + comma
		case "a field moves":
			if !appMailGoldenWhole(value) || i+1 == len(lines) {
				continue
			}
			next := appMailGoldenMemberLine.FindStringSubmatch(lines[i+1])
			if next == nil || next[1] != indent || !appMailGoldenWhole(next[3]) {
				continue
			}
			lines[i], lines[i+1] = indent+next[2]+": "+next[3]+comma, indent+name+": "+value+next[4]
		case "a field is dropped":
			if !appMailGoldenWhole(value) {
				continue
			}
			if comma == "" && 0 < i && strings.HasSuffix(lines[i-1], ",") {
				lines[i-1] = strings.TrimSuffix(lines[i-1], ",")
			}
			lines = slices.Delete(lines, i, i+1)
		default:
			continue
		}
		planted = true
	}
	if !planted {
		return "", false
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(strings.Join(lines, "\n"))); err != nil {
		return "", false
	}
	return compact.String(), true
}

// Every mail golden fails a planted change: its own JSON, compact as an answer is, compares equal, and with one field
// retyped, renamed, moved or dropped it does not. Every golden has room to retype, rename and drop a field; one whose
// objects each hold a single member has no order to move, but some golden has.
func TestAppMailGoldensFailPlantedChanges(t *testing.T) {
	planted := map[string]int{}
	for _, golden := range appMailGoldens() {
		want, err := os.ReadFile(golden.file)
		if err != nil {
			t.Fatal(err)
		}
		var unchanged bytes.Buffer
		if err := json.Compact(&unchanged, want); err != nil {
			t.Fatalf("%s is not JSON: %v", golden.file, err)
		}
		if err := appGoldenCompare(want, unchanged.String()); err != nil {
			t.Fatalf("%s does not compare equal to itself: %v", golden.file, err)
		}
		for _, plant := range appMailGoldenPlants() {
			answer, ok := appMailGoldenPlant(want, plant)
			if !ok {
				if plant != "a field moves" {
					t.Errorf("%s has nowhere to plant %s", golden.file, plant)
				}
				continue
			}
			if appGoldenCompare(want, answer) == nil {
				t.Errorf("%s did not catch %s", golden.file, plant)
			}
			planted[plant] += 1
		}
	}
	for _, plant := range appMailGoldenPlants() {
		if planted[plant] == 0 {
			t.Errorf("no golden had room for %s", plant)
		}
	}
}

// The address ranges a mail golden may name: the overlay's shared range and the documentation ranges.
func appMailGoldenSyntheticPrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
}

// No mail golden holds a token, a real secret or a real address: no JWT or bearer, no key block, no TOTP secret or
// app password, every IP address in the overlay's or a documentation range, every mail address at an example domain,
// and every URL at an example host or on ur's own scheme. Entry's password and notes, which that answer carries by
// design, are the tests' synthetic text.
func TestAppMailGoldensHoldNoSecret(t *testing.T) {
	never := []string{"eyJ", "Bearer ", "BEGIN ", "secret_base32", testSidecarCalendarSecret, "app-password"}
	ipv4 := regexp.MustCompile(`\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b`)
	mail := regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9.-]+)`)
	url := regexp.MustCompile(`([a-z][a-z0-9+.-]*)://([^/"\s]*)`)
	for _, golden := range appMailGoldens() {
		data, err := os.ReadFile(golden.file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, needle := range never {
			if strings.Contains(text, needle) {
				t.Errorf("%s holds %q", golden.file, needle)
			}
		}
		for _, found := range ipv4.FindAllString(text, -1) {
			address, err := netip.ParseAddr(found)
			if err != nil {
				continue
			}
			if !slices.ContainsFunc(appMailGoldenSyntheticPrefixes(), func(prefix netip.Prefix) bool { return prefix.Contains(address) }) {
				t.Errorf("%s names the address %s, outside the synthetic ranges", golden.file, found)
			}
		}
		for _, match := range mail.FindAllStringSubmatch(text, -1) {
			if !strings.HasSuffix(match[1], ".example") {
				t.Errorf("%s names the mail address %s, not at an example domain", golden.file, match[0])
			}
		}
		for _, match := range url.FindAllStringSubmatch(text, -1) {
			if match[1] != "ur" && !strings.HasSuffix(match[2], ".example") {
				t.Errorf("%s names the URL %s, not at an example host", golden.file, match[0])
			}
		}
	}
}
