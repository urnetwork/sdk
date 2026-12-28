//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// One local mailbox whose admitted member can change during a read.
type pageMailFixture struct {
	sent    int
	current sidecar.Id
	moved   bool
}

// Include an identifier the view must withhold.
func (self *pageMailFixture) Unread(context.Context) (*sidecar.MailInboxUnread, error) {
	return &sidecar.MailInboxUnread{Inboxes: 4, NewestId: "not shared", Complete: true}, nil
}

// A category can contain a second label.
func (self *pageMailFixture) BurnerCategories(context.Context) (map[string]string, error) {
	return map[string]string{"green-32": "orange-23"}, nil
}

// Require the expanded category and the list bound.
func (self *pageMailFixture) ListSelected(_ context.Context, selection *sidecar.MailInboxSelect, list *sidecar.MailListArgs) (*sidecar.MailInboxPage, error) {
	if list.Limit != 40 || len(selection.BurnerLabels) != 2 || list.Folder != sidecar.MailFolderInbox {
		return nil, errors.New("not shared")
	}
	return &sidecar.MailInboxPage{Messages: []*sidecar.MailInboxMessage{{Subject: "Selected", Code: "not shared"}}}, nil
}

// Optionally retire the admitted member before returning the body.
func (self *pageMailFixture) ReadMessage(context.Context, sidecar.MailMessageRef) (*sidecar.MailInboxRead, error) {
	if self.moved {
		self.current = sidecar.Id{2}
	}
	return &sidecar.MailInboxRead{Text: "message body", Headers: []*sidecar.MailInboxHeader{{}}}, nil
}

// Refuse remote or metered search.
func (self *pageMailFixture) Search(_ context.Context, args *sidecar.MailSearchArgs) (*sidecar.SearchStream, error) {
	if args.Text != "test" || args.AllowMetered || args.More {
		return nil, errors.New("not shared")
	}
	return sidecar.NewSearchStream(self), nil
}

// A withheld hit has a private snippet.
func (self *pageMailFixture) Next() ([]sidecar.SearchHit, sidecar.SearchProgress, bool, error) {
	return []sidecar.SearchHit{{Snippet: "not shared", Withheld: true}}, sidecar.SearchProgress{Uncovered: 1}, true, nil
}

// The synthetic stream owns no resources.
func (self *pageMailFixture) Close() {}

// Count only local submissions and require a person’s own action.
func (self *pageMailFixture) SubmitSend(_ context.Context, args *sidecar.MailSendArgs) (*sidecar.MailSendResult, error) {
	self.sent++
	if args.From != "me@example.invalid" || len(args.To) != 1 || args.To[0] != "you@example.invalid" || args.Action.Decision != nil || args.Action.AgentId != nil {
		return nil, errors.New("not shared")
	}
	return &sidecar.MailSendResult{Recipients: []*sidecar.MailSendRecipient{{Outcome: sidecar.MailSendQueued}}, EffectKey: []byte("not shared")}, nil
}

// Exercise both admission checks and the field boundaries for every operation.
func TestPageMemberViews(t *testing.T) {
	fixture := &pageMailFixture{current: sidecar.Id{1}}
	write := true
	var leftErr error
	app := &pageViews{
		member: func(want bool) (sidecar.Id, error) {
			if want && !write {
				return sidecar.Id{}, errPageView
			}
			return fixture.current, nil
		},
		mail: func() (pageViewMail, error) { return fixture, nil },
		storage: func() *sidecar.SidecarStorageState {
			return &sidecar.SidecarStorageState{HolderAccount: "not shared", Migrations: 2, Queued: 1}
		},
		left: func() (*pageLeftStorages, error) {
			return &pageLeftStorages{Storages: []*pageLeftStorage{{ByteCount: 7, LastUsedAtMillis: 1000}}}, leftErr
		},
		unsent: func() (int, error) { return 7, nil },
		sessions: func(_ context.Context, member sidecar.Id, query string) (*pageSessionList, error) {
			if query == "move" {
				fixture.current = sidecar.Id{2}
			} else if member != (sidecar.Id{1}) || query != "held words" {
				return nil, errors.New("not shared")
			}
			return &pageSessionList{Runs: []pageSessionRow{{Run: sidecar.Id{8}, Label: "research"}}, Incomplete: true}, nil
		},
	}
	call := func(fields string, want string) {
		t.Helper()
		reply := app.HandleJson(t.Context(), []byte(`{"id":"x",`+fields+`}`))
		var decoded pageViewReply
		if json.Unmarshal(reply, &decoded) != nil || strings.Contains(string(reply), "not shared") ||
			decoded.Ok != (want != "") || (want != "" && !strings.Contains(string(reply), want)) ||
			(want == "" && decoded.View != nil) {
			t.Errorf("fields %s returned %s, wanted %q", fields, reply, want)
		}
	}
	call(`"op":"app_storage"`, `"migrations":2`)
	call(`"op":"app_storage_left"`, `{"storages":[{"byte_count":7,"last_used_at_millis":1000}],"partial":false}`)
	call(`"op":"app_storage_left","member":"x"`, "")
	leftErr = errors.New("not shared")
	call(`"op":"app_storage_left"`, "")
	leftErr = nil
	// one change in the queue and seven pieces of a chat the browser alone holds
	call(`"op":"app_storage"`, `"queued":8`)
	call(`"op":"app_sessions","query":"held words"`, "research")
	call(`"op":"app_sessions","query":"held words"`, `"incomplete":true`)
	call(`"op":"app_sessions","query":"move"`, "")
	fixture.current = sidecar.Id{1}
	for _, extra := range []string{`"user":"x"`, `"network_id":"x"`, `"harness":"x"`, `"tree":"x"`, `"remote":"x"`, `"member":"x"`, `"expected_member":"x"`} {
		call(`"op":"app_sessions","query":"held words",`+extra, "")
	}
	call(`"op":"app_inboxes"`, `"unread":4`)
	call(`"op":"app_messages","category":"orange-23"`, "Selected")
	call(`"op":"app_search","query":"test"`, `"incomplete":true`)
	call(`"op":"app_read","message":"bad"`, "")
	const read = `"op":"app_read","message":"202601/10000000-0000-0000-0000-000000000001"`
	call(read, "message body")
	const draft = `"op":"app_compose","from":"me@example.invalid","to":"you@example.invalid","text":"draft"`
	for _, invalid := range []string{draft, draft + `,"confirmed":"yes"`, draft + `,"confirmed":false`,
		draft + `,"confirmed":true,"network_id":"other"`, draft + `,"confirmed":true,"op":"app_compose"`,
		draft + `,"confirmed":true,"decision":{}`, draft + `,"confirmed":true,"TO":"other"`,
		`"op":"app_search","query":"test","more":true`, `"op":"app_messages","address":"x","category":"x"`} {
		call(invalid, "")
	}
	write = false
	call(draft+`,"confirmed":true`, "")
	write = true
	call(draft+`,"confirmed":true`, `"outcome":"queued"`)
	if fixture.sent != 1 {
		t.Fatalf("submitted %d times", fixture.sent)
	}
	fixture.moved = true
	call(read, "")
	fixture.current = sidecar.Id{}
	call(`"op":"app_storage"`, "")
}

// The number and the rows of what is left open reach the frame, without a run's id, a file or a question's request, and
// a review that can't be read is refused, never shown as nothing left.
func TestPageMemberViewsThreads(t *testing.T) {
	question := &sidecar.ThreadReviewRow{HarnessThreadView: sidecar.HarnessThreadView{Id: "aa01", Kind: "question", Title: "Pick a day", Next: "pick one",
		Message: "not shared", Paths: []string{"not shared"}}, SourceRunId: "not shared", SourceAgentId: "not shared", Revision: "not shared",
		Source: "Run aa09", Device: "not shared", Question: &sidecar.HarnessQuestionRequest{}}
	work := &sidecar.ThreadReviewRow{HarnessThreadView: sidecar.HarnessThreadView{Id: "aa02", Kind: "work", Title: "Merge it", Repository: "/work/app", Branch: "lamp"},
		AgeMillis: 9, Amber: true}
	review := &sidecar.ThreadReview{Cursor: "not shared", Questions: 1, Work: 1, Amber: true, Groups: []sidecar.ThreadReviewGroup{
		{Kind: "waiting", Name: "Waiting on you", Rows: []*sidecar.ThreadReviewRow{question}},
		{Kind: "repository", Name: "/work/app", Rows: []*sidecar.ThreadReviewRow{work}},
	}}
	var failure error
	app := &pageViews{
		member:  func(bool) (sidecar.Id, error) { return sidecar.Id{1}, nil },
		threads: func(context.Context) (*sidecar.ThreadReview, error) { return review, failure },
	}
	call := func(want string) {
		t.Helper()
		if reply := string(app.HandleJson(t.Context(), []byte(`{"id":"x","op":"app_threads"}`))); reply != want {
			t.Errorf("the frame gets %s, not %s", reply, want)
		}
	}
	call(`{"id":"x","ok":true,"view":{"questions":1,"work":1,"problems":0,"amber":true,"groups":[` +
		`{"kind":"waiting","name":"Waiting on you","rows":[{"id":"aa01","kind":"question","title":"Pick a day","next":"pick one","source":"Run aa09","age_millis":0}]},` +
		`{"kind":"repository","name":"/work/app","rows":[{"id":"aa02","kind":"work","title":"Merge it","repository":"/work/app","branch":"lamp","age_millis":9,"amber":true}]}]}}`)
	review = &sidecar.ThreadReview{}
	call(`{"id":"x","ok":true,"view":{"questions":0,"work":0,"problems":0,"amber":false,"groups":[]}}`)
	failure = errors.New("not shared")
	call(`{"id":"x","ok":false,"code":"unavailable"}`)
	review, failure = nil, nil
	call(`{"id":"x","ok":false,"code":"unavailable"}`)
}

// Only the enrolled member device can start these operations.
func TestPageMemberViewsNoBurner(t *testing.T) {
	for _, network := range []*pageNetwork{nil, {}, {ephemeral: true, local: &sidecar.Sidecar{}, memberDevice: true}, {local: &sidecar.Sidecar{}}} {
		if _, err := startPageViews(network); err == nil {
			t.Fatal("opened unadmitted page")
		}
	}
}

// Reject native history fields, including resolved file names.
func TestPageMemberViewsSessionProjection(t *testing.T) {
	const row = `{"run":"10000000-0000-0000-0000-000000000001","agent_label":"Research","model":"Local","open":true,"last_millis":6}`
	raw := `{"runs":[` + row + `],"incomplete":true}`
	result, err := decodePageSessions(raw)
	if err != nil || !result.Incomplete || len(result.Runs) != 1 || result.Runs[0].Label != "Research" {
		t.Fatal("refused valid current projection")
	}
	for _, invalid := range []string{raw + `{}`, `{"runs":null}`, `{"runs":[null]}`, `{"runs":[],"incomplete":{"not_searched":[]}}`, `{"runs":[],"tree":[]}`, strings.Replace(raw, `"model"`, `"text"`, 1), strings.Replace(raw, `"model"`, `"device"`, 1),
		strings.Replace(raw, `"model"`, `"file_paths":["private.txt"],"model"`, 1)} {
		if rows, err := decodePageSessions(invalid); err == nil || rows != nil {
			t.Fatal("exposed an unauthorized result")
		}
	}
}

// The ordinary native APIs must not become a fallback for a failed admission.
func TestPageMemberViewsNoGenericSessionSearch(t *testing.T) {
	type genericStorage interface {
		Search(context.Context, *sidecar.SessionSearchFilter) (*sidecar.SessionSearchResult, error)
	}
	type genericSidecar interface {
		SearchSessions(context.Context, *sidecar.SessionSearchFilter) (*sidecar.SessionSearchResult, error)
	}
	if _, linked := any(&sidecar.SessionStorage{}).(genericStorage); linked {
		t.Fatal("page included unscoped storage search")
	}
	core := &sidecar.Sidecar{}
	if _, linked := any(core).(genericSidecar); linked {
		t.Fatal("page included generic session search")
	}
	for _, input := range []struct {
		network, member sidecar.Id
		harness         *sidecar.Harness
	}{
		{network: sidecar.Id{1}, member: sidecar.Id{2}},
		{network: sidecar.Id{1}, harness: &sidecar.Harness{}},
		{member: sidecar.Id{2}, harness: &sidecar.Harness{}},
	} {
		if value, err := core.SearchSessionsForMember(t.Context(), input.network, input.member, input.harness, "query"); err == nil || value != "" {
			t.Fatal("search returned data without member binding")
		}
	}
}

// A browser's own mark leaves a full member device's page all that one without it does. A page that only reads, an
// enclave and an unknown bit act as no member's device, marked as a browser or not.
func TestAPageMarkedAsABrowserActsAsItsMember(t *testing.T) {
	const browser = uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_BROWSER)
	const readOnly = uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_READ_ONLY)
	for _, test := range []struct {
		capabilities    uint32
		reads, isMember bool
	}{
		{capabilities: 0, isMember: true},
		{capabilities: browser, isMember: true},
		{capabilities: readOnly, reads: true},
		{capabilities: readOnly | browser, reads: true},
		{capabilities: uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_ENCLAVE)},
		{capabilities: uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_ENCLAVE) | browser},
		{capabilities: 1 << 20},
		{capabilities: 1<<20 | browser},
	} {
		own := &sidecar.AclSidecar{Row: &bridge.SidecarRow{Capabilities: test.capabilities}}
		if pageOnlyReads(own) != test.reads || pageActsAsMember(own) != test.isMember {
			t.Errorf("capabilities %#x: reads %t, acts %t", test.capabilities, pageOnlyReads(own), pageActsAsMember(own))
		}
	}
	if pageActsAsMember(nil) || pageActsAsMember(&sidecar.AclSidecar{}) {
		t.Error("a browser without an admission acts for its member")
	}
}
