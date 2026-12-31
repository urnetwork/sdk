//go:build !ios_extension && !js

package sdk

// The Support tab's source over the core's own answers (testdata/app/support),
// a daemon, and an enrolled Sidecar with its sealed conversation.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

func testSupportGolden(t *testing.T, name string) string {
	t.Helper()
	golden, err := os.ReadFile(filepath.Join("testdata", "app", "support", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(golden)
}

func testSupportGoldenOf[T any](t *testing.T, name string) *T {
	t.Helper()
	answer := new(T)
	if err := json.Unmarshal([]byte(testSupportGolden(t, name)), answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

func TestSidecarSupportViewSourceReadsAPage(t *testing.T) {
	page := sidecarSupportItemPageOf(testSupportGoldenOf[sidecar.SupportPage](t, "conversation-page.json"))
	connect.AssertEqual(t, page.cursor, "synthetic-next")
	connect.AssertEqual(t, len(page.items), 1)
	rows := sidecarSupportItemRows(page.items[0], defaultSidecarSupportViewSettings())
	connect.AssertEqual(t, len(rows), 2)
	connect.AssertEqual(t, rows[0].SenderId, SidecarSupportSenderYou)
	connect.AssertEqual(t, rows[0].Text, "The VPN drops after sleep.")
	connect.AssertEqual(t, rows[0].AtMillis, int64(1794300000000))
	connect.AssertEqual(t, *rows[0].Files.Get(0), SidecarSupportFile{Name: "notes.txt", TypeId: "text", ByteCount: 16})
	connect.AssertEqual(t, rows[0].HasBundle, true)
	connect.AssertEqual(t, rows[0].BundleEventCount, int64(2))
	connect.AssertEqual(t, rows[1].SenderId, SidecarSupportSenderSupport)
	connect.AssertEqual(t, rows[1].Unread, true)
	connect.AssertEqual(t, rows[1].StatusId, SidecarSupportStatusInProgress)
	connect.AssertEqual(t, len(page.outbox), 1)
	connect.AssertEqual(t, sidecarSupportOutboxRow(page.outbox[0]).OutboxId, SidecarSupportOutboxSending)
}

func TestSidecarSupportViewSourceCounts(t *testing.T) {
	conversation := testSupportGoldenOf[struct {
		Items []struct {
			Stub *sidecar.SupportItemStub `json:"stub"`
		} `json:"items"`
	}](t, "conversation.json")
	stubs := []*sidecar.SupportItemStub{nil}
	for _, item := range conversation.Items {
		stubs = append(stubs, item.Stub)
	}
	counts := sidecarSupportCountsOf(stubs)
	connect.AssertEqual(t, counts.unread.count, 1)
	counts.unread = sidecarSupportUnreadItem{}
	connect.AssertEqual(t, counts, SidecarSupportCounts{MessageCount: 4, UnreadCount: 1, InProgressCount: 1})
}

// The oldest unread is the one that is first in the conversation, whatever order the core lists the items in; a line of the
// outbox has none.
func TestSidecarSupportViewSourceNamesTheOldestUnread(t *testing.T) {
	stubs := []*sidecar.SupportItemStub{
		{Entry: "43", UpdatedMillis: 4000, Replies: 1},
		{Entry: "41", UpdatedMillis: 3000, Replies: 2, UnreadReplies: 2},
		{Entry: "40", UpdatedMillis: 2000, Replies: 1, UnreadReplies: 1},
		{Entry: "39", UpdatedMillis: 2000, Replies: 1, UnreadReplies: 1},
		{Entry: "38", UpdatedMillis: 1000, UnreadReplies: 1, Waiting: []string{"a"}},
	}
	for range 2 {
		counts := sidecarSupportCountsOf(stubs)
		connect.AssertEqual(t, counts.UnreadCount, 4)
		connect.AssertEqual(t, counts.unread, sidecarSupportUnreadItem{entry: "40", updatedMillis: 2000, count: 1})
		slices.Reverse(stubs)
	}
}

func TestSidecarSupportViewSourceReadsASendsAnswer(t *testing.T) {
	for _, test := range []struct {
		name string
		sent sidecarSupportSent
	}{
		{"send-queued.json", sidecarSupportSent{secretFileIndex: -1}},
		{"message-send-queued.json", sidecarSupportSent{secretFileIndex: -1}},
		{"resend-queued.json", sidecarSupportSent{secretFileIndex: -1}},
		{"send-approval-pending.json", sidecarSupportSent{secretFileIndex: -1}},
		{"send-refused-rate-limited.json", sidecarSupportSent{refusal: "rate_limited", retryAfter: 59 * time.Minute, secretFileIndex: -1}},
		{"send-refused-secret-warned.json", sidecarSupportSent{refusal: "secret_warned", secretClass: "github-pat", secretFileIndex: 1}},
		{"send-refused-file.json", sidecarSupportSent{refusal: "file_refused", secretFileIndex: 1}},
		{"message-send-refused-file.json", sidecarSupportSent{refusal: "file_refused", secretFileIndex: 0}},
		{"send-refused-disclosure-required.json", sidecarSupportSent{refusal: "disclosure_required", secretFileIndex: -1}},
		{"send-refused-release-off.json", sidecarSupportSent{refusal: "release_off", secretFileIndex: -1}},
		{"send-refused-too-long.json", sidecarSupportSent{refusal: "too_long", secretFileIndex: -1}},
		{"resend-refused-not-found.json", sidecarSupportSent{refusal: "not_found", secretFileIndex: -1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sent, err := sidecarSupportSentOf(testSupportGolden(t, test.name), nil)
			connect.AssertEqual(t, err, nil)
			connect.AssertEqual(t, sent.detail != "", test.sent.refusal != "")
			sent.detail = ""
			if test.sent.refusal == "file_refused" {
				test.sent.secretFileIndex = sent.secretFileIndex
			}
			connect.AssertEqual(t, *sent, test.sent)
		})
	}
	// an answer that says neither is an error: the message may have gone
	for _, answerJson := range []string{"", "{}", `{"result":{"outcome":"some_new_one"}}`} {
		if sent, err := sidecarSupportSentOf(answerJson, nil); err == nil {
			t.Errorf("%q answered %+v", answerJson, *sent)
		}
	}
	if _, err := sidecarSupportSentOf(testSupportGolden(t, "send-queued.json"), errors.New("no answer")); err == nil {
		t.Error("an error was no error")
	}
}

func TestSidecarSupportViewSourceReadsAnErasure(t *testing.T) {
	for _, test := range []struct {
		name    string
		stateId string
		waits   bool
	}{
		{"erase-record.json", SidecarSupportErasureRuns, false},
		{"erase-record-progress-waiting.json", SidecarSupportErasureRuns, true},
		{"erase-record-progress.json", SidecarSupportErasureDone, false},
	} {
		erasure, err := sidecarSupportErasureOf(testSupportGolden(t, test.name), nil)
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, erasure.stateId, test.stateId)
		connect.AssertEqual(t, erasure.entryCount, int64(3))
		connect.AssertEqual(t, erasure.erasureId, "0e010000-0000-0000-0000-000000000000")
		connect.AssertEqual(t, erasure.teamKeepsRow, true)
		connect.AssertEqual(t, erasure.waits, test.waits)
	}
	// what is left is said, and a state that this app doesn't know is never taken for done
	for state, stateId := range map[string]string{sidecar.SupportEraseStateDone: SidecarSupportErasureDone, "a later state": SidecarSupportErasureRuns} {
		encoded, err := json.Marshal(&sidecar.SupportRecordErasure{State: state, EntryCount: 3, ErasedCount: 2, UnreadCount: 1})
		if err != nil {
			t.Fatal(err)
		}
		erasure, err := sidecarSupportErasureOf(string(encoded), nil)
		if err != nil || erasure.stateId != stateId || erasure.waits || erasure.unreadCount != 1 {
			t.Errorf("%s reads as %+v, %v", state, erasure, err)
		}
	}
}

func TestSidecarSupportViewSourceShowsTheBundleInItsOwnNames(t *testing.T) {
	bundle := sidecarSupportBundleOf(&sidecar.SupportLogBundleDocument{
		Header: &sidecar.SupportLogBundleHeader{Version: "2026.12.15-1", Channel: "beta", Os: "android", Arch: "arm64", Registry: 1, First: 1794311990, Last: 1794312000, Omitted: 3},
		Events: []*sidecar.SupportLogBundleEvent{
			{T: 1794311990, Component: "app", Code: "started", Severity: "info", Fields: map[string]any{"release": "2026.12.15-1", "count": 2, "cold": true}},
			nil,
			{T: 1794312000, Component: "vpn", Code: "tunnel_down", Severity: "warn"},
		},
	})
	connect.AssertEqual(t, bundle.EventCount, int64(2))
	connect.AssertEqual(t, bundle.OmittedCount, int64(3))
	connect.AssertEqual(t, bundle.LastAtMillis, int64(1794312000000))
	connect.AssertEqual(t, bundle.Text, strings.Join([]string{
		"version: 2026.12.15-1", "channel: beta", "os: android", "arch: arm64", "registry: 1",
		"2026-11-10T11:59:50Z  app.started  info  cold=true  count=2  release=2026.12.15-1",
		"2026-11-10T12:00:00Z  vpn.tunnel_down  warn",
	}, "\n"))
}

// The daemon's words read as the core's do.
func TestSidecarSupportViewSourceThroughTheDaemon(t *testing.T) {
	daemon := newTestSupportReadingDaemon(map[string]any{
		sidecarControlMethodSupportPage:     testSupportGoldenOf[sidecar.SupportPage](t, "conversation-page.json"),
		sidecarControlMethodSupportState:    testSupportGoldenOf[sidecar.SupportStateView](t, "state-release-off.json"),
		sidecarControlMethodSupportSettings: testSupportGoldenOf[sidecar.SupportSettingsView](t, "settings.json"),
		sidecarControlMethodSupportList:     &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{{Entry: "1", Status: "fixed", Messages: 2, Replies: 1}}},
	})
	source := newSidecarSupportCoreSource(&Sidecar{ctx: t.Context(), remote: daemon})

	page, err := source.page(t.Context(), "", 20, "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(page.items), 1)
	service, err := source.service(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, service.open, false)
	connect.AssertEqual(t, service.reasonId, SidecarSupportClosedRelease)
	connect.AssertEqual(t, service.offline, false)
	connect.AssertEqual(t, service.agents, SidecarSupportAgents{Known: true, MayWrite: true, NetworkAttachOff: true})
	counts, err := source.counts(t.Context())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, counts, SidecarSupportCounts{MessageCount: 3, FixedCount: 1})

	for _, test := range []struct {
		message string
		id      string
	}{
		{"cursor_refused", "cursor_refused"},
		{"rate_limited: retry after 1m0s", "rate_limited"},
		{"the daemon has no such thing", ""},
	} {
		daemon.stateLock.Lock()
		daemon.refusal = &sidecarControlError{Code: -32000, Message: test.message}
		daemon.stateLock.Unlock()
		_, err := source.page(t.Context(), "synthetic", 20, "")
		var readError *sidecarReadError
		connect.AssertEqual(t, errors.As(err, &readError), test.id != "")
		if test.id != "" {
			connect.AssertEqual(t, readError.id, test.id)
		}
	}
}

// A read that a later one replaced does not end the handle's reading.
func TestSidecarSupportViewSourceACanceledPageEndsNothing(t *testing.T) {
	daemon := newTestSupportReadingDaemon(map[string]any{
		sidecarControlMethodSupportPage: testSupportGoldenOf[sidecar.SupportPage](t, "conversation-page.json"),
	})
	source := newSidecarSupportCoreSource(&Sidecar{ctx: t.Context(), remote: daemon})
	_, err := source.page(t.Context(), "", 20, "")
	connect.AssertEqual(t, err, nil)
	reading := source.readingNow()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	source.page(canceled, "", 20, "")
	connect.AssertEqual(t, reading.readingRetired, false)
	_, err = reading.readPage(t.Context(), "", 20, "")
	connect.AssertEqual(t, err, nil)
}

// A daemon that started again has another opening of its store: the page is read
// on a new handle, and a mark after it too.
func TestSidecarSupportViewSourceReadsOnAfterTheDaemonStartedAgain(t *testing.T) {
	daemon := newTestSupportReadingDaemon(map[string]any{
		sidecarControlMethodSupportMarkRead: map[string]any{},
	})
	scope := "scope-1"
	daemon.live = map[string]testSupportLiveMethod{
		sidecarControlMethodSupportReading: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return &sidecarControlSupportReadingReply{ReadingScope: scope}, nil
		},
		sidecarControlMethodSupportPage: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			if params.ReadingScope != scope {
				return nil, sidecar.ErrSupportUnavailable
			}
			return testSupportGoldenOf[sidecar.SupportPage](t, "conversation-page.json"), nil
		},
	}
	source := newSidecarSupportCoreSource(&Sidecar{ctx: t.Context(), remote: daemon})
	_, err := source.page(t.Context(), "", 20, "")
	connect.AssertEqual(t, err, nil)
	scope = "scope-2"
	page, err := source.page(t.Context(), "", 20, "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(page.items), 1)
	connect.AssertEqual(t, source.markRead(t.Context(), "100171", 2), nil)
	calls := daemon.taken()
	connect.AssertEqual(t, testSupportParamsOf(t, calls[len(calls)-1]).ReadingScope, "scope-2")
}

// A page that another step's lock kept the daemon from reading is asked for once
// more, as one on this device is, before the person sees that it failed.
func TestSidecarSupportViewSourceReadsAPageAgainWhileTheDaemonIsBusy(t *testing.T) {
	daemon := newTestSupportReadingDaemon(nil)
	busyCount := 1
	daemon.live = map[string]testSupportLiveMethod{
		sidecarControlMethodSupportReading: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return &sidecarControlSupportReadingReply{ReadingScope: "scope-1"}, nil
		},
		sidecarControlMethodSupportPage: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			if 0 < busyCount {
				busyCount -= 1
				// a daemon sends the words alone
				return nil, &sidecarControlError{Message: sidecar.ErrSupportBusy.Error()}
			}
			return testSupportGoldenOf[sidecar.SupportPage](t, "conversation-page.json"), nil
		},
	}
	source := newSidecarSupportCoreSource(&Sidecar{ctx: t.Context(), remote: daemon})
	page, err := source.page(t.Context(), "", 20, "")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(page.items), 1)
	busyCount = 2
	page, err = source.page(t.Context(), "", 20, "")
	connect.AssertEqual(t, page == nil, true)
	connect.AssertEqual(t, err.Error(), sidecar.ErrSupportBusy.Error())
}

// The tab over an enrolled Sidecar: it reads the sealed conversation, marks
// what was on screen alone, and shows nothing once the person signed out.
func TestSidecarSupportViewOverAnEnrolledSidecar(t *testing.T) {
	owner, _ := newTestSupportPagingOwner(t)
	api, _, _ := attachTestSupportPagingAccount(t, owner)
	running := owner.local.Core()
	writeTestSupportPagingFiles(t, running, map[string][]byte{
		"state.json": testSupportPagingState(t, owner.memberId, 2, 0, "", ""),
	})
	vc := owner.local.OpenSupportViewController(api)
	defer vc.Close()
	told := make(chan struct{}, 1)
	vc.AddListener(testSupportTold(func() {
		select {
		case told <- struct{}{}:
		default:
		}
	}))
	await := func(what string, reached func(snapshot *SidecarSupportSnapshot) bool) *SidecarSupportSnapshot {
		t.Helper()
		late := time.After(testTeamEnrolledTimeout)
		for {
			if snapshot := vc.GetSnapshot(); reached(snapshot) {
				return snapshot
			}
			select {
			case <-told:
			case <-late:
				content, _ := json.Marshal(vc.GetSnapshot())
				t.Fatalf("%s: %s", what, content)
			}
		}
	}
	vc.Start()
	snapshot := await("the conversation is read", func(snapshot *SidecarSupportSnapshot) bool {
		return snapshot.Read.State == SidecarReadContent && snapshot.Counts.UnreadCount == 2
	})
	connect.AssertEqual(t, testSupportRowKeys(snapshot.Rows.getAll()), []string{
		"message:100001:1", "message:100001:2", "message:100002:1", "message:100002:2",
	})
	vc.MarkSeen("message:100002:2")
	snapshot = await("the reply is read", func(snapshot *SidecarSupportSnapshot) bool { return snapshot.Counts.UnreadCount == 1 })
	connect.AssertEqual(t, snapshot.Rows.Get(1).Unread, true)
	connect.AssertEqual(t, snapshot.Rows.Get(3).Unread, false)

	api.SetByJwt("")
	snapshot = vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
	connect.AssertEqual(t, snapshot.Rows.Len(), 0)
}

type testSupportTold func()

func (self testSupportTold) SupportChanged() {
	self()
}

// What the source follows tells which part to read again, and nothing after
// its ctx ends.
func TestSidecarSupportViewSourceFollows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		daemon := newTestSupportDaemon(map[string]any{
			sidecarControlMethodSupportSettings: testSupportGoldenOf[sidecar.SupportSettingsView](t, "settings.json"),
		})
		source := newSidecarSupportCoreSource(&Sidecar{ctx: ctx, remote: daemon})
		told := make(chan string, 16)
		followCtx, stop := context.WithCancel(ctx)
		source.follow(followCtx, sidecarSupportChanged{
			conversation: func() { told <- "conversation" },
			service:      func() { told <- "service" },
			notice:       func() { told <- "notice" },
		})
		synctest.Wait()
		daemon.updates <- []*sidecar.SupportUpdate{{}}
		connect.AssertEqual(t, <-told, "conversation")
		stop()
		time.Sleep(time.Minute)
		synctest.Wait()
		connect.AssertEqual(t, len(told), 0)
	})
}
