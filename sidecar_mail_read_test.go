//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// MarkSeen sets the seen flag alone on every message named, and tells the inbox's listeners; an id out of shape, or
// none, answers MAIL_INVALID and reaches nothing; a message the core does not hold is its refusal.
func TestMailMarkSeenSetsTheSeenFlagAlone(t *testing.T) {
	backend := newTestMailReadBackend()
	mail := newTestSidecarMail(t, backend)
	mail.settings.InboxRefreshInterval = 0
	listener := newTestMailInboxListener()
	sub := mail.Inbox().AddListener(listener)
	defer sub.Close()
	ids := NewStringList()
	ids.Add(testMailInboxMessage(1).Id)
	ids.Add(testMailInboxMessage(2).Id)
	callback := newTestEvsCallback[*SidecarResult]()
	mail.MarkSeen(ids, callback)
	if result, err := callback.await(t); err != nil || !result.Ok {
		t.Fatalf("MarkSeen %+v, %v", result, err)
	}
	listener.await(t)
	flags, refs := backend.flagged[0], backend.flagRefs[0]
	if flags.Seen == nil || !*flags.Seen || flags.Flagged != nil || flags.Trash != nil || flags.Verdict != "" ||
		len(refs) != 2 || refs[0].String() != testMailInboxMessage(1).Id || refs[1].String() != testMailInboxMessage(2).Id {
		t.Errorf("MarkSeen set %+v on %v", flags, refs)
	}
	bad := NewStringList()
	bad.Add("not an id")
	for _, list := range []*StringList{bad, NewStringList(), nil} {
		refused := newTestEvsCallback[*SidecarResult]()
		mail.MarkSeen(list, refused)
		if result, err := refused.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeInvalid {
			t.Errorf("MarkSeen of %v answered %+v, %v", list, result, err)
		}
	}
	backend.setRead(func() { backend.flagErr = sidecar.ErrMailViewEntryAbsent })
	absent := newTestEvsCallback[*SidecarResult]()
	mail.MarkSeen(ids, absent)
	if result, err := absent.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeInvalid {
		t.Errorf("MarkSeen of a message the core does not hold %+v, %v", result, err)
	}
	if len(backend.flagged) != 1 {
		t.Errorf("a refused MarkSeen reached the backend: %d", len(backend.flagged))
	}
}

// After the idle lock a phone's receiving begins again at the next touch, and no page calls that a problem.
func TestAReceiverThatBeginsIsNoProblem(t *testing.T) {
	for _, test := range []struct {
		receiver sidecar.MailClientReceiverStatus
		problem  string
	}{
		{receiver: sidecar.MailClientReceiverStatus{Starting: true, Problem: "nothing yet"}},
		{receiver: sidecar.MailClientReceiverStatus{Running: true}},
		{receiver: sidecar.MailClientReceiverStatus{Running: true, Problem: "refused"}, problem: "refused"},
	} {
		if problem := sidecarMailReceiverProblem(&test.receiver); problem != test.problem {
			t.Errorf("%+v is shown as %q", test.receiver, problem)
		}
	}
}

// The local backend calls the core's MailClient itself: one bound to nothing answers every read and the flags
// MAIL_UNAVAILABLE, never a guess, the Archive folder and the archive flag among them, which reach the core rather than
// refusing as MAIL_INVALID (QD-1477); and its hint is the core's.
func TestMailInboxLocalBackendAnswersTheCore(t *testing.T) {
	client, err := sidecar.NewMailClient(&sidecar.MailClientArgs{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), Store: testEmptySidecarStore{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	backend := &sidecarMailCoreBackend{client: client}
	mail := newTestSidecarMail(t, backend)
	inbox := mail.Inbox()
	for name, answer := range map[string]func() (string, error){
		"list":    func() (string, error) { return inbox.List(`{"inboxes":true}`) },
		"archive": func() (string, error) { return inbox.List(`{"folder":"archive"}`) },
		"read":    func() (string, error) { return inbox.Read(testMailInboxMessage(1).Id) },
		"sends":   func() (string, error) { return inbox.Sends(`{"open":true}`) },
		"flag": func() (string, error) {
			return inbox.Flag(`{"ids":["` + testMailInboxMessage(1).Id + `"],"seen":true}`)
		},
		"archive flag": func() (string, error) {
			return inbox.Flag(`{"ids":["` + testMailInboxMessage(1).Id + `"],"archive":true}`)
		},
	} {
		if refused := testMailInboxAnswerer(t)(answer()); refused.Ok || refused.Code != sidecarMailCodeUnavailable ||
			!strings.Contains(refused.Message, sidecar.ErrMailUnbound.Error()) {
			t.Errorf("%s on an unbound core %+v", name, refused)
		}
	}
	stateJson, err := inbox.State()
	if err != nil || !strings.Contains(stateJson, sidecarMailCodeUnavailable) {
		t.Errorf("the state on an unbound core %s, %v", stateJson, err)
	}
	// a core status reads what it can: mail off, and no indexer known
	status := testMailInboxAnswerer(t)(inbox.Status())
	if !status.Ok || status.Status == nil || status.Status.Enabled || status.Status.MailIndexerKnown {
		t.Errorf("an unbound core's status %+v", status)
	}
	if revision, changed := backend.hints(); revision != 0 || changed == nil {
		t.Errorf("the core's hint %d, %v", revision, changed)
	}
	if _, changed := (&sidecarMailCoreBackend{}).hints(); changed != nil {
		t.Error("no core answered a hint")
	}
}

// The inbox's Search asks its backend what the person asked and answers each message with how it matched, a search that
// found nothing naming no message, and a refusal its code; a daemon's app sends the same words to mail.find,
// unconfirmed.
func TestMailInboxSearch(t *testing.T) {
	type found struct {
		Ok      bool
		Code    string
		Limited bool
		Kept    bool
		LeftOut *sidecar.SearchLeftOut `json:"left_out"`
		Hits    []*sidecar.MailFindHit
	}
	search := func(inbox *SidecarMailInbox, request string) *found {
		t.Helper()
		text, err := inbox.Search(request)
		answer := &found{}
		if err != nil || json.Unmarshal([]byte(text), answer) != nil {
			t.Fatalf("the search of %s: %s, %v", request, text, err)
		}
		return answer
	}
	message := testMailInboxMessage(1)
	result := &sidecar.MailFindResult{
		Hits: []*sidecar.MailFindHit{{Id: message.Id, Subject: message.Subject, State: sidecar.SearchNear}}, Limited: true, LeftOut: &sidecar.SearchLeftOut{Text: true}, Kept: true,
	}
	backend := newTestMailReadBackend()
	backend.found = result
	inbox := newTestSidecarMail(t, backend).Inbox()
	answer := search(inbox, `{"text":"plnas","trash":true,"older":true,"limit":9}`)
	if !answer.Ok || !answer.Kept || !answer.Limited || answer.LeftOut == nil || !answer.LeftOut.Text ||
		len(answer.Hits) != 1 || answer.Hits[0].Id != message.Id || answer.Hits[0].State != sidecar.SearchNear {
		t.Fatalf("the search answered %+v", answer)
	}
	if asked := *backend.searches[0]; asked.Text != "plnas" || !asked.Trash || asked.Spam || !asked.Older || asked.Limit != 9 || len(asked.RepoIds) != 0 {
		t.Errorf("the backend was asked %+v", asked)
	}
	backend.found = &sidecar.MailFindResult{}
	if text, err := inbox.Search(`{"text":"nothing"}`); err != nil || !strings.Contains(text, `"hits":[]`) {
		t.Errorf("a search that found nothing: %s, %v", text, err)
	}
	backend.readErr = sidecar.ErrMailClientInvalid
	if answer := search(inbox, `{"text":" "}`); answer.Ok || answer.Code != sidecarMailCodeInvalid {
		t.Errorf("a blank search answered %+v", answer)
	}
	if _, err := inbox.Search(`{"words":"plans"}`); err == nil {
		t.Error("a search naming no value it holds answered")
	}

	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		return map[string]any{"hits": result.Hits, "limited": true, "left_out": result.LeftOut}, nil, request.Method == sidecarControlMethodMailFind
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	if answer := search(remote.GetMail().Inbox(), `{"text":"plans","limit":20}`); !answer.Ok || len(answer.Hits) != 1 || answer.Hits[0].Id != message.Id || answer.LeftOut == nil {
		t.Fatalf("the daemon's search answered %+v", answer)
	}
	asked := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecarControlMethodMailFind {
			continue
		}
		asked += 1
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		delete(params, "network")
		if request.UrConfirmed || len(params) != 2 || params["text"] != "plans" || params["limit"] != float64(20) {
			t.Errorf("the daemon was asked %s, confirmed %t", request.Params, request.UrConfirmed)
		}
	}
	if asked != 1 {
		t.Errorf("the daemon was asked %d times", asked)
	}
}

// On the remote backend the reads go to the daemon's mail.list, mail.read, mail.unread and mail.status unconfirmed and
// the flags to mail.flags confirmed, the person's act in the app's UI, the Archive folder and the archive flag among
// them (QD-1477); the params are the daemon's, read strictly there, and the replies, the core's types, map back; a
// daemon that refuses a message by the core's error answers MAIL_INVALID.
func TestMailInboxRemoteCallsTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	message := testMailInboxMessage(1)
	notice := &sidecar.MailIndexerNotice{EnclaveId: sidecar.NewId(), SetUpBy: sidecar.NewId(), MailAccess: "It reads each member's new mail."}
	app := &sidecar.MailAppConnection{Service: "imap", Address: "192.0.2.22", Problem: sidecar.MailAppProblemClassical, LastMillis: 1798104000000}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailList:
			return &sidecar.MailInboxPage{Messages: []*sidecar.MailInboxMessage{message}, NextCursor: "1794312000010." + sidecar.Id{0x4d, 1}.String()}, nil, true
		case sidecarControlMethodMailRead:
			params := map[string]any{}
			json.Unmarshal(request.Params, &params)
			if params["id"] != message.Id {
				return nil, &sidecar.DaemonRpcError{Code: -32000, Message: sidecar.ErrMailViewEntryAbsent.Error()}, true
			}
			if params["head"] == true {
				// a daemon reads its params strictly
				if len(params) != 3 && len(params) != 4 || params["withhold_sign_in"] != true {
					t.Errorf("the head's params %s", request.Params)
				}
				return map[string]any{"message": &sidecar.MailInboxRead{MailInboxMessage: *message}}, nil, true
			}
			return map[string]any{"message": &sidecar.MailInboxRead{MailInboxMessage: *message, Text: "a synthetic text", ReplyFrom: "sam@net.example"}}, nil, true
		case sidecarControlMethodMailUnread:
			return &sidecar.MailInboxUnread{Inboxes: 3, Complete: true, Addresses: []*sidecar.MailInboxUnreadAddress{{Address: "sam@net.example", Unread: 3}}}, nil, true
		case sidecarControlMethodMailFlags:
			return &sidecar.MailInboxFlagsResult{Taught: 1}, nil, true
		case sidecarControlMethodMailStatus:
			return map[string]any{"enabled": true, "receiving": true, "mail_indexer": true, "mail_indexer_known": true, "network_known": true,
				"indexer_notice": notice, "mail_apps": []*sidecar.MailAppConnection{app}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	inbox := remote.GetMail().Inbox()

	page := testMailInboxAnswerer(t)(inbox.List(`{"inboxes":true,"folder":"inbox","limit":20}`))
	if !page.Ok || len(page.Messages) != 1 || page.Messages[0].Id != message.Id || page.Messages[0].Code != "482913" || page.NextCursor == "" {
		t.Fatalf("the remote page %+v", page)
	}
	read := testMailInboxAnswerer(t)(inbox.Read(message.Id))
	if !read.Ok || read.Read == nil || read.Read.Text != "a synthetic text" || read.Read.ReplyFrom != "sam@net.example" {
		t.Fatalf("the remote read %+v", read)
	}
	backend, err := remote.GetMail().readBackend()
	if err != nil {
		t.Fatal(err)
	}
	messageRef, err := sidecar.ParseMailMessageRef(message.Id)
	if err != nil {
		t.Fatal(err)
	}
	if head, err := backend.readMessageHead(t.Context(), messageRef, true); err != nil || head.Id != message.Id || head.Subject != message.Subject {
		t.Errorf("the remote head %+v, %v", head, err)
	}
	if absent := testMailInboxAnswerer(t)(inbox.Read(testMailInboxMessage(2).Id)); absent.Ok || absent.Code != sidecarMailCodeInvalid {
		t.Errorf("a message the daemon's core does not hold %+v", absent)
	}
	stateJson, err := inbox.State()
	if err != nil || !strings.Contains(stateJson, `"inboxes":3`) || strings.Contains(stateJson, "unavailable") {
		t.Errorf("the remote state %s, %v", stateJson, err)
	}
	flag := testMailInboxAnswerer(t)(inbox.Flag(`{"ids":["` + message.Id + `"],"verdict":"spam"}`))
	if !flag.Ok || flag.Taught != 1 {
		t.Errorf("the remote flag %+v", flag)
	}
	if archive := testMailInboxAnswerer(t)(inbox.List(`{"folder":"archive"}`)); !archive.Ok || len(archive.Messages) != 1 {
		t.Errorf("the remote archive %+v", archive)
	}
	if archived := testMailInboxAnswerer(t)(inbox.Flag(`{"ids":["` + message.Id + `"],"archive":true}`)); !archived.Ok {
		t.Errorf("the remote archive flag %+v", archived)
	}
	status := testMailInboxAnswerer(t)(inbox.Status())
	if !status.Ok || status.Status == nil || !status.Status.Enabled || !status.Status.MailIndexer || status.Status.Prompt != "" {
		t.Errorf("the remote status %+v", status)
	}
	if told := status.Status.IndexerNotice; told == nil || told.EnclaveId != notice.EnclaveId || !strings.Contains(told.Text, notice.MailAccess) {
		t.Errorf("the remote status tells of the indexer enclave %+v", told)
	}
	if told := status.Status.MailApps; len(told) != 1 || told[0].Address != app.Address || told[0].Text != app.Text() {
		t.Errorf("the remote status tells of the mail apps %+v", told)
	}
	marked := newTestEvsCallback[*SidecarResult]()
	ids := NewStringList()
	ids.Add(message.Id)
	remote.GetMail().MarkSeen(ids, marked)
	if result, err := marked.await(t); err != nil || !result.Ok {
		t.Errorf("a remote MarkSeen %+v, %v", result, err)
	}

	seen := map[string]int{}
	archiveListed, archiveFlagged := false, false
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecarControlMethodMailList, sidecarControlMethodMailRead, sidecarControlMethodMailUnread, sidecarControlMethodMailStatus:
			if request.UrConfirmed {
				t.Errorf("%s, a read, went confirmed", request.Method)
			}
		case sidecarControlMethodMailFlags:
			if !request.UrConfirmed {
				t.Errorf("%s went unconfirmed", request.Method)
			}
		default:
			continue
		}
		seen[request.Method] += 1
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		delete(params, "network")
		switch request.Method {
		case sidecarControlMethodMailList:
			inboxes := len(params) == 3 && params["inboxes"] == true && params["folder"] == "inbox" && params["limit"] == float64(20)
			archive := len(params) == 1 && params["folder"] == "archive"
			if !inboxes && !archive {
				t.Errorf("the list's params %s", request.Params)
			}
			archiveListed = archiveListed || archive
		case sidecarControlMethodMailFlags:
			ids, _ := params["ids"].([]any)
			if len(ids) != 1 || ids[0] != message.Id || (params["verdict"] != "spam" && params["seen"] != true && params["archive"] != true) {
				t.Errorf("the flags' params %s", request.Params)
			}
			archiveFlagged = archiveFlagged || (len(params) == 2 && params["archive"] == true)
		}
	}
	if seen[sidecarControlMethodMailList] != 2 || seen[sidecarControlMethodMailRead] != 3 || seen[sidecarControlMethodMailFlags] != 3 ||
		seen[sidecarControlMethodMailUnread] != 1 || seen[sidecarControlMethodMailStatus] != 1 || !archiveListed || !archiveFlagged {
		t.Errorf("the daemon saw %v, the archive listed %t and flagged %t", seen, archiveListed, archiveFlagged)
	}
}

// A file comes from the daemon in parts, unconfirmed, each asked for where the last ended and again while ur still
// reads it; one whose message was erased says so, and a part that does not fit is refused.
func TestMailFileFromTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	message := testMailInboxMessage(1)
	data := []byte("a synthetic file in three parts")
	waited := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailReadFile {
			return nil, nil, false
		}
		params := &sidecarControlMailFileParams{}
		if err := json.Unmarshal(request.Params, params); err != nil || params.Id != message.Id || request.UrConfirmed {
			t.Errorf("asked with %s, confirmed %t", request.Params, request.UrConfirmed)
		}
		reply := &sidecarControlMailFileReply{File: &sidecar.MailSentFile{Number: params.File, ByteCount: int64(len(data))}, Offset: params.Offset}
		switch params.File {
		case 1:
			if params.Offset == 12 && !waited {
				waited = true
				return &sidecarControlMailFileReply{Waiting: true}, nil, true
			}
			reply.Data = data[params.Offset:min(params.Offset+12, int64(len(data)))]
		case 2:
			return nil, &sidecar.DaemonRpcError{Code: -32000, Message: sidecar.ErrMailViewEntryAbsent.Error()}, true
		case 3:
			// another place than was asked for
			reply.Offset, reply.Data = 5, data
		case 4:
			// it would never end
			reply.Data = nil
		case 5:
			reply.File.ByteCount = 0
		}
		return reply, nil, true
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	source := &sidecarMailOwnerSource{owner: remote}
	for number, want := range map[int]error{1: nil, 2: errSidecarMailFileGone, 5: nil} {
		out := &bytes.Buffer{}
		if err := source.readSentFile(t.Context(), message.Id, number, out); !errors.Is(err, want) || number == 1 && !bytes.Equal(out.Bytes(), data) {
			t.Errorf("file %d is %q: %v", number, out.Bytes(), err)
		}
	}
	for _, number := range []int{3, 4} {
		out := &bytes.Buffer{}
		if err := source.readSentFile(t.Context(), message.Id, number, out); err == nil || out.Len() != 0 {
			t.Errorf("file %d is %q", number, out.Bytes())
		}
	}
	if !waited {
		t.Error("nothing was waited for")
	}
}

// The core's view and flag errors read MAIL_INVALID on both backends, a null daemon answer MAIL_UNAVAILABLE.
func TestMailInboxCodesOfTheCoreErrors(t *testing.T) {
	for _, err := range []error{sidecar.ErrMailViewEntryAbsent, sidecar.ErrMailViewArgsInvalid, sidecar.ErrMailFlagChangeInvalid, sidecar.ErrMailClientInvalid} {
		if code := sidecarMailCodeOf(err); code != sidecarMailCodeInvalid {
			t.Errorf("%v reads %s", err, code)
		}
		if code := sidecarMailRemoteCodeOf(&sidecarControlError{Code: -32000, Message: "mail: " + err.Error()}); code != sidecarMailCodeInvalid {
			t.Errorf("the daemon's %v reads %s", err, code)
		}
	}
	if code := sidecarMailCodeOf(errSidecarMailReadEmpty); code != sidecarMailCodeUnavailable {
		t.Errorf("a null answer reads %s", code)
	}
}

// A message that waits, as the core names one: with no text and no code.
func testMailWaitingMessage(n byte) *sidecar.MailInboxMessage {
	message := testMailInboxMessage(n)
	message.Code, message.Waiting = "", true
	return message
}

// The core's page names the mail that has arrived and is not let in yet (D-MAIL-21). List answers it beside the
// messages, and the lists' source gives it to them apart; a page with none says nothing of it.
func TestMailInboxNamesTheMailThatWaits(t *testing.T) {
	backend := newTestMailReadBackend()
	backend.page.Waiting = []*sidecar.MailInboxMessage{testMailWaitingMessage(2), testMailWaitingMessage(3)}
	backend.page.WaitingMore = true
	answer := testMailInboxAnswerer(t)(newTestSidecarMail(t, backend).Inbox().List(`{"inboxes":true}`))
	if !answer.Ok || len(answer.Messages) != 1 || answer.Messages[0].Waiting || len(answer.Waiting) != 2 || !answer.WaitingMore ||
		answer.Waiting[0].Id != testMailWaitingMessage(2).Id || !answer.Waiting[0].Waiting {
		t.Fatalf("the page %+v", answer)
	}
	source := newTestMailOwnerSource(t, backend)
	page, err := source.readMail(t.Context(), &sidecarDeskMailRequest{folder: SidecarMailFolderInbox, limit: 20})
	if err != nil || len(page.mails) != 1 || len(page.waiting) != 2 || !page.waitingMore ||
		page.waiting[1].id != testMailWaitingMessage(3).Id || page.waiting[1].subject != "Saturday plans" {
		t.Fatalf("the lists' page %+v, %v", page, err)
	}

	backend.setRead(func() { backend.page = &sidecar.MailInboxPage{} })
	if none, err := newTestSidecarMail(t, backend).Inbox().List(`{}`); err != nil || strings.Contains(none, "waiting") {
		t.Errorf("a page with none that waits %s, %v", none, err)
	}
	if page, err := source.readMail(t.Context(), &sidecarDeskMailRequest{limit: 20}); err != nil || len(page.waiting) != 0 || page.waitingMore {
		t.Errorf("the lists' page with none %+v, %v", page, err)
	}
}

// The same over the daemon's wire: its mail.list names what waits, and one that says nothing of it, a daemon of before
// among them, has none that waits.
func TestMailInboxNamesTheMailThatWaitsAtTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailList {
			return nil, nil, false
		}
		params := struct {
			Folder string `json:"folder"`
		}{}
		json.Unmarshal(request.Params, &params)
		reply := map[string]any{"messages": []*sidecar.MailInboxMessage{testMailInboxMessage(1)}, "unreadable": 0}
		if params.Folder == "inbox" {
			reply["waiting"], reply["waiting_more"] = []*sidecar.MailInboxMessage{testMailWaitingMessage(2)}, true
		}
		return reply, nil, true
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	inbox := remote.GetMail().Inbox()
	page := testMailInboxAnswerer(t)(inbox.List(`{"inboxes":true,"folder":"inbox"}`))
	if !page.Ok || len(page.Messages) != 1 || len(page.Waiting) != 1 || !page.WaitingMore ||
		page.Waiting[0].Id != testMailWaitingMessage(2).Id || !page.Waiting[0].Waiting {
		t.Fatalf("the daemon's page %+v", page)
	}
	if page := testMailInboxAnswerer(t)(inbox.List(`{"folder":"archive"}`)); !page.Ok || len(page.Messages) != 1 || len(page.Waiting) != 0 || page.WaitingMore {
		t.Errorf("a page that says nothing of it %+v", page)
	}
}
