//go:build !ios_extension && !js

// Covers the SDK conversation's pages and the person's read mark on both backends, and the legacy read's forms.
package sdk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/sidecartest"
)

// A paired in-process control backend exposing the same selection observation as the native remote backend.
type testSupportReadingDaemon struct {
	*testSupportDaemon
	selection sidecarSupportReadingSelection
}

func (self *testSupportReadingDaemon) supportReadingSelection() sidecarSupportReadingSelection {
	return self.selection
}

func newTestSupportReadingDaemon(replies map[string]any) *testSupportReadingDaemon {
	if replies == nil {
		replies = map[string]any{}
	}
	replies[sidecarControlMethodSupportReading] = &sidecarControlSupportReadingReply{ReadingScope: "synthetic-reading-scope"}
	return &testSupportReadingDaemon{
		testSupportDaemon: newTestSupportDaemon(replies),
		selection:         sidecarSupportReadingSelection{network: sidecar.NewId().String(), sidecarId: sidecar.NewId().String(), generation: 1},
	}
}

// A page acquires the paired reading scope, then sends its decoded after and limit. A malformed form calls nothing.
func TestSidecarSupportConversationPagesThroughTheDaemon(t *testing.T) {
	daemonPage := &sidecar.SupportPage{
		V: 1, Cursor: "synthetic-next",
		Items: []*sidecar.SupportPageItem{{
			Stub: &sidecar.SupportItemStub{Entry: "100171", Status: "in_progress", UnreadReplies: 1},
			Messages: []*sidecar.SupportPageMessage{
				{
					SupportReadMessage: &sidecar.SupportReadMessage{Seq: 1, From: "builder", Tier: sidecar.SupportTierAgent, Text: "Synthetic report."},
					ClientRef:          "03030303030303030303030303030303", Where: "device",
					Files:  []*sidecar.SupportPageFile{{Name: "notes.txt", Type: "text", Bytes: 16}},
					Bundle: &sidecar.SupportPageBundle{Events: 3, First: 1, Last: 2, Bytes: 512, Kept: true},
				},
				{SupportReadMessage: &sidecar.SupportReadMessage{Seq: 2, From: "support", Text: "Synthetic reply.", Reply: true}, Unread: true},
			},
		}},
		Outbox: []*sidecar.SupportPageOutbox{{ClientRef: "05050505050505050505050505050505", State: "sending", CreatedMillis: 3}},
	}
	want, err := json.Marshal(daemonPage)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		request string
		after   string
		limit   int
		status  string
	}{
		{request: `{"after":"synthetic-cursor"}`, after: "synthetic-cursor"},
		{request: `{"after":""}`},
		{request: `{"after":null}`},
		{request: `{"limit":20}`, limit: 20},
		{request: `{"limit":0}`},
		{request: `{"limit":null}`},
		{request: `{"after":null,"limit":20,"status":"in_progress"}`, limit: 20, status: "in_progress"},
	} {
		daemon := newTestSupportReadingDaemon(map[string]any{sidecarControlMethodSupportPage: daemonPage})
		support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
		reply, err := support.Conversation(test.request)
		if err != nil || reply != string(want) {
			t.Fatalf("Conversation(%s) = %s, %v", test.request, reply, err)
		}
		calls := daemon.taken()
		if len(calls) != 2 || calls[0].method != sidecarControlMethodSupportReading || calls[0].confirmed ||
			calls[1].method != sidecarControlMethodSupportPage || calls[1].confirmed {
			t.Fatalf("Conversation(%s) calls = %+v", test.request, calls)
		}
		opening := testSupportParamsOf(t, calls[0])
		if opening.Network != daemon.selection.network || opening.SidecarId != daemon.selection.sidecarId || opening.Generation != daemon.selection.generation {
			t.Fatalf("reading scope opening = %+v", opening)
		}
		params := testSupportParamsOf(t, calls[1])
		if params.Network != daemon.selection.network || params.ReadingScope != "synthetic-reading-scope" ||
			params.After != test.after || params.Limit != test.limit || params.Status != test.status {
			t.Fatalf("Conversation(%s) params = %+v", test.request, params)
		}
	}
	for _, request := range []string{`{"after":7}`, `{"limit":"20"}`, `{"limit":1.5}`} {
		daemon := newTestSupportReadingDaemon(map[string]any{sidecarControlMethodSupportPage: daemonPage})
		support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
		if reply, err := support.Conversation(request); reply != "" || err == nil {
			t.Fatalf("Conversation(%s) = %q, %v", request, reply, err)
		}
		if calls := daemon.taken(); len(calls) != 0 {
			t.Fatalf("Conversation(%s) called %+v", request, calls)
		}
	}
}

// MarkRead sends the confirmed support.mark_read for the paired network; a seq past a uint32's marks through the
// newest, and one that names no message calls nothing.
func TestSidecarSupportMarkReadSendsTheConfirmedMark(t *testing.T) {
	for _, test := range []struct {
		seq  int64
		want uint32
	}{
		{seq: 2, want: 2},
		{seq: math.MaxUint32 + 1, want: math.MaxUint32},
	} {
		daemon := newTestSupportReadingDaemon(map[string]any{
			sidecarControlMethodSupportMarkRead: struct{}{},
			sidecarControlMethodSupportPage:     &sidecar.SupportPage{V: 1, Items: []*sidecar.SupportPageItem{}},
		})
		support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
		if err := support.MarkRead("100171", test.seq); !errors.Is(err, sidecar.ErrSupportUnavailable) || len(daemon.taken()) != 0 {
			t.Fatalf("a mark without the screen's page answered %v", err)
		}
		if _, err := support.Conversation(`{"limit":1}`); err != nil {
			t.Fatal(err)
		}
		if err := support.MarkRead("100171", test.seq); err != nil {
			t.Fatalf("MarkRead through %d: %v", test.seq, err)
		}
		calls := daemon.taken()
		if len(calls) != 3 || calls[2].method != sidecarControlMethodSupportMarkRead || !calls[2].confirmed {
			t.Fatalf("MarkRead through %d calls = %+v", test.seq, calls)
		}
		if params := testSupportParamsOf(t, calls[2]); params.Network != daemon.selection.network || params.ReadingScope != "synthetic-reading-scope" || params.Entry != "100171" || params.Seq != test.want {
			t.Fatalf("MarkRead through %d params = %+v", test.seq, params)
		}
	}
	for _, seq := range []int64{0, -1} {
		daemon := newTestSupportDaemon(nil)
		support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
		if err := support.MarkRead("100171", seq); sidecar.SupportRefusalOf(err) != sidecar.SupportRefusalNotFound {
			t.Fatalf("MarkRead through %d: %v", seq, err)
		}
		if calls := daemon.taken(); len(calls) != 0 {
			t.Fatalf("MarkRead through %d called %+v", seq, calls)
		}
	}
}

// Counts reads of the real sealed Support state on the fixture's private memory backend, and apart from them the reads
// a page makes, which the state watch's own reads at its marks never count among.
type testSupportPagingStore struct {
	sidecar.SidecarStoreBackend
	stateReads    atomic.Int64
	pageReads     atomic.Int64
	afterPageOpen atomic.Pointer[func()]
	afterMarkSync atomic.Pointer[func()]
}

// Records the Support state read before opening the file on the memory backend.
func (self *testSupportPagingStore) Open(path string) (io.ReadCloser, error) {
	reader, err := self.SidecarStoreBackend.Open(path)
	if strings.HasSuffix(path, "/support/state.json") {
		self.stateReads.Add(1)
		if testSupportReadingOnStack(".(*Sidecar).SupportPageForNetwork") {
			self.pageReads.Add(1)
			if call := self.afterPageOpen.Swap(nil); call != nil {
				(*call)()
			}
		}
	}
	return reader, err
}

// Whether the named normal Core entry point is among the caller's frames.
func testSupportReadingOnStack(method string) bool {
	counters := make([]uintptr, 64)
	frames := runtime.CallersFrames(counters[:runtime.Callers(2, counters)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, method) {
			return true
		}
		if !more {
			return false
		}
	}
}

// The mark commits through the actual sealed store. This wrapper pauses after it has synced its temporary file.
func (self *testSupportPagingStore) CreateTemp() (sidecar.SidecarStoreBackendFile, error) {
	file, err := self.SidecarStoreBackend.CreateTemp()
	if err != nil || !testSupportReadingOnStack(".(*Sidecar).SupportMarkReadInScopeForNetwork") {
		return file, err
	}
	return &testSupportPagingFile{SidecarStoreBackendFile: file, store: self}, nil
}

type testSupportPagingFile struct {
	sidecar.SidecarStoreBackendFile
	store *testSupportPagingStore
}

func (self *testSupportPagingFile) Sync() error {
	if err := self.SidecarStoreBackendFile.Sync(); err != nil {
		return err
	}
	if call := self.store.afterMarkSync.Swap(nil); call != nil {
		(*call)()
	}
	return nil
}

// Accepts only in-process API requests. The enrolled Core has no connected client.
type testSupportPagingPlatform struct {
	api http.Handler
}

// Refuses the fixture's platform connection without dialing.
func (self testSupportPagingPlatform) OpenClient(context.Context, *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	return nil, errors.New("the paging fixture has no platform connection")
}

// Supplies the fixture's API transport to the Core.
func (self testSupportPagingPlatform) ApiTransport() http.RoundTripper {
	return self
}

// Serves the Core's API request directly through the fixture handler.
func (self testSupportPagingPlatform) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		defer request.Body.Close()
	}
	reply := httptest.NewRecorder()
	self.api.ServeHTTP(reply, request)
	return reply.Result(), nil
}

// A signed synthetic network shared by the fixture's enrolled people.
func newTestSupportPagingAdmission(t *testing.T) *sidecartest.AdmissionNet {
	t.Helper()
	world := sidecartest.NewNet(t.Context(), nil)
	t.Cleanup(world.Close)
	tier, err := world.AdmissionTier()
	if err != nil {
		t.Fatal(err)
	}
	admission := sidecartest.NewAdmissionNet(t, tier)
	t.Cleanup(admission.Close)
	return admission
}

// Opens an SDK wrapper on a real Core with a signed fixture enrollment and memory-backed sealed state.
func newTestSupportPagingSidecar(t *testing.T, admission *sidecartest.AdmissionNet, person *sidecartest.AdmissionDevice) (*Sidecar, *testSupportPagingStore) {
	t.Helper()
	ctx := t.Context()
	networkId, parentId, clientId := admission.NetworkId(), sidecar.NewId(), sidecar.NewId()
	token := testSidecarChildToken(t, networkId.String(), clientId.String(), 0)
	api := http.NewServeMux()
	api.Handle("POST /sidecar/bind", newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.authorization != "Bearer "+token {
			return http.StatusUnauthorized, nil
		}
		var args struct {
			Binding []byte `json:"binding"`
		}
		if err := json.Unmarshal(request.body, &args); err != nil {
			return http.StatusBadRequest, nil
		}
		binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding)
		if err != nil || binding == nil || binding.NetworkId != networkId || binding.ClientId != clientId {
			return http.StatusBadRequest, nil
		}
		return http.StatusOK, map[string]int64{"generation": binding.Generation}
	}))
	settings := sidecar.DefaultSidecarSettings()
	space := newTestSidecarSpace("https://api.sdktest.example", "wss://connect.sdktest.example")
	if err := applySidecarServiceUrls(space, settings); err != nil {
		t.Fatal(err)
	}
	settings.Connect.Platform = testSupportPagingPlatform{api: api}
	settings.KeychainSettings.AutoLockTimeout = 0
	settings.Log = sidecar.NewNoopLogger()
	backend := &testSupportPagingStore{SidecarStoreBackend: sidecar.NewSidecarMemoryBackend()}
	keys := sidecar.NewSidecarMemoryKeyStore()
	instance, err := sidecar.NewSidecarInstance(ctx, &sidecar.SidecarInstanceArgs{
		Backend: backend, KeyStore: keys, Settings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(instance.Close)
	if err := instance.Unlock(nil); err != nil {
		t.Fatal(err)
	}
	host := &sdkSidecarScannedHost{
		sdkSidecarLifecycleHost: &sdkSidecarLifecycleHost{
			sdkSidecarHost: &sdkSidecarHost{store: instance.Store(nil), keyStore: keys},
		},
		stores: func() []sidecar.SidecarHostCredentialStore { return nil },
	}
	running, err := sidecar.NewSidecar(ctx, host, nil, settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), testSidecarTimeout)
		defer cancel()
		if err := running.CloseAndWait(closeCtx); err != nil {
			t.Errorf("close paging fixture: %v", err)
		}
	})
	local := &Sidecar{ctx: ctx, local: running}
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	if err := running.Enroll(ctx, &sidecar.SidecarEnrollCredential{
		ParentClientId: parentId,
		MintChild: func(context.Context, []byte) (*sidecar.SidecarAuthClientResult, error) {
			return &sidecar.SidecarAuthClientResult{
				ByClientJwt: token, ClientId: clientId, AdminRefused: true, StrictExp: true,
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, ParentClientId: parentId.String(), Generation: 1})
	identityCtx, cancel := context.WithTimeout(ctx, testSidecarTimeout)
	defer cancel()
	identity, err := awaitSidecarIdentity(identityCtx, running)
	if err != nil {
		t.Fatalf("waiting for the enrolled identity: %v", err)
	}
	if identity.NetworkId != networkId || identity.ClientId != clientId || identity.Generation != 1 {
		t.Fatal("the published identity does not match the signed enrollment")
	}
	admission.AdmitSidecar(person, identity, person.MemberId, 0)
	config := admission.Follower()
	t.Cleanup(config.Close)
	t.Cleanup(running.InstallAuthority(config.Authority()))
	return local, backend
}

// Writes each named file whole through the core's sealed Support store.
func writeTestSupportPagingFiles(t *testing.T, running *sidecar.Sidecar, files map[string][]byte) {
	t.Helper()
	store, err := running.LocalStore().Directory("support", "support")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		file, err := store.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(data); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if err := file.Commit(); err != nil {
			file.Close()
			t.Fatal(err)
		}
		file.Close()
	}
}

// The support state of count items less the oldest left out, oldest first, each the person's message and support's
// reply to it, none read: the first's message a client_ref the outbox names, the one of inProgress status in_progress
// and the rest answered.
func testSupportPagingState(t *testing.T, memberId sidecar.Id, count int, leftOut int, clientRef string, inProgress string) []byte {
	t.Helper()
	items := []map[string]any{}
	for i := leftOut; i < count; i += 1 {
		entry := strconv.Itoa(100001 + i)
		status := "answered"
		if entry == inProgress {
			status = "in_progress"
		}
		message := map[string]any{"seq": 1, "tier": "human", "text": "Synthetic question.", "ms": 1000 + i}
		if i == 0 {
			message = map[string]any{"seq": 1, "client_ref": clientRef, "agent": "builder", "tier": "agent", "text": "Synthetic report.", "ms": 1000}
		}
		items = append(items, map[string]any{
			"entry": entry, "status": status, "first_ms": 1000 + i, "updated_ms": 1000 + i,
			"messages": []map[string]any{message, {"seq": 2, "text": "Synthetic reply.", "reply": true, "ms": 1000 + i}},
		})
	}
	state, err := json.Marshal(map[string]any{"member_id": memberId.String(), "items": items, "sends": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// A thousand items page newest first through either backend, each page one read of the state and marking nothing
// read; a message carries where its agent ran and its files; a cursor of no item's answers an empty page, and a cursor
// no page made is refused; MarkRead moves the badge, and the legacy read still marks what it returns read.
func TestSidecarSupportConversationPagesWithoutMarkingRead(t *testing.T) {
	admission := newTestSupportPagingAdmission(t)
	person := admission.Owner()
	local, backend := newTestSupportPagingSidecar(t, admission, person)
	running := local.Core()
	networkId := running.NetworkId()
	if networkId == nil {
		t.Fatal("the fixture has no network")
	}
	client, err := running.Support()
	if err != nil {
		t.Fatal(err)
	}
	const count = 1000
	const limit = 100
	const clientRef = "03030303030303030303030303030303"
	file := []byte("Synthetic notes.")
	fileHash := sha256.Sum256(file)
	body, err := json.Marshal(&sidecar.SupportBody{
		V: 1, Product: sidecar.SupportProductUrnetwork, ClientRef: clientRef, Entry: "100001", Tier: sidecar.SupportTierAgent,
		Text: "Synthetic report.", Sender: &sidecar.SupportBodySender{Agent: "builder", Where: "device"},
		Files: []*sidecar.SupportBodyAttachment{{Type: "text", Name: "notes.txt", Sha256: hex.EncodeToString(fileHash[:]), Bytes: int64(len(file))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := json.Marshal(map[string]any{
		"member_id": person.MemberId.String(), "client_ref": clientRef, "body": body, "entry": "100001", "seq": 1, "agent": "builder", "tier": "agent",
		"file_count": 1, "state": "posted", "created_ms": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestSupportPagingFiles(t, running, map[string][]byte{
		"state.json":                    testSupportPagingState(t, person.MemberId, count, 0, clientRef, "100500"),
		"outbox/" + clientRef + ".1":    file,
		"outbox/" + clientRef + ".json": descriptor,
	})
	remoteDaemon := newTestSupportReadingDaemon(nil)
	remoteDaemon.selection = sidecarSupportReadingSelectionOf(local.computeArgs())
	remoteDaemon.live = testSupportLiveMethods(client)
	remoteDaemon.live[sidecarControlMethodSupportReading] = func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
		sidecarId, err := sidecar.ParseId(params.SidecarId)
		if err != nil {
			return nil, err
		}
		binding, err := running.SupportReadingScopeForNetwork(ctx, *networkId, sidecarId, params.Generation, params.MemberId)
		return &sidecarControlSupportReadingReply{ReadingScope: binding}, err
	}
	remoteDaemon.live[sidecarControlMethodSupportPage] = func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
		return running.SupportPageForNetwork(ctx, *networkId, &sidecar.SupportPageArgs{
			After: params.After, Limit: params.Limit, Status: params.Status, ReadingScope: params.ReadingScope,
		})
	}
	remoteDaemon.live[sidecarControlMethodSupportMarkRead] = func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
		return nil, running.SupportMarkReadInScopeForNetwork(ctx, *networkId, params.ReadingScope, params.Entry, params.Seq, nil)
	}
	remote := (&Sidecar{ctx: t.Context(), remote: remoteDaemon}).Support()

	unread := count
	// the items a backend before marked read
	marked := map[string]bool{}
	// a cursor at the second oldest item of each backend's, for once the oldest leaves the view
	almostCursors := []string{}
	for _, test := range []struct {
		name    string
		support *SidecarSupport
		entry   string
	}{
		{name: "local", support: local.Support(), entry: "101000"},
		{name: "remote", support: remote, entry: "100999"},
	} {
		page := func(request string) *sidecar.SupportPage {
			t.Helper()
			reply, err := test.support.Conversation(request)
			if err != nil {
				t.Fatalf("%s Conversation(%s): %v", test.name, request, err)
			}
			page := &sidecar.SupportPage{}
			if err := json.Unmarshal([]byte(reply), page); err != nil || page.V != 1 {
				t.Fatalf("%s Conversation(%s) = %s, %v", test.name, request, reply, err)
			}
			return page
		}
		pages, entries, cursor := 0, []string{}, ""
		var first *sidecar.SupportPageMessage
		for {
			cursorJson, err := json.Marshal(cursor)
			if err != nil {
				t.Fatal(err)
			}
			before := backend.pageReads.Load()
			next := page(`{"after":` + string(cursorJson) + `,"limit":` + strconv.Itoa(limit) + `}`)
			if reads := backend.pageReads.Load() - before; reads != 1 {
				t.Fatalf("%s page %d read the state %d times", test.name, pages+1, reads)
			}
			pages += 1
			for _, item := range next.Items {
				entries = append(entries, item.Stub.Entry)
				if len(item.Messages) != 2 || item.Messages[1].Unread == marked[item.Stub.Entry] {
					t.Fatalf("%s paged item %s as %+v", test.name, item.Stub.Entry, item.Messages)
				}
				if item.Stub.Entry == "100001" {
					first = item.Messages[0]
				}
			}
			if cursor = next.Cursor; cursor == "" {
				break
			}
			if count < pages {
				t.Fatalf("%s pages never ended", test.name)
			}
		}
		if pages != count/limit || len(entries) != count || entries[0] != "101000" || entries[count-1] != "100001" {
			t.Fatalf("%s paged %d items in %d pages, from %s", test.name, len(entries), pages, entries[0])
		}
		if first == nil || first.ClientRef != clientRef || first.Where != "device" || len(first.Files) != 1 ||
			*first.Files[0] != (sidecar.SupportPageFile{Name: "notes.txt", Type: "text", Bytes: int64(len(file))}) || first.Bundle != nil {
			t.Fatalf("%s paged the sent message as %+v", test.name, first)
		}
		if badge, err := test.support.Unread(); err != nil || badge != unread {
			t.Fatalf("%s badge after paging = %d, %v; want %d", test.name, badge, err, unread)
		}

		almost := page(`{"limit":` + strconv.Itoa(count-1) + `}`)
		if last := page(`{"after":"` + almost.Cursor + `","limit":5}`); len(last.Items) != 1 || last.Items[0].Stub.Entry != "100001" || last.Cursor != "" {
			t.Fatalf("%s the last page is %+v", test.name, last)
		}
		almostCursors = append(almostCursors, almost.Cursor)
		if _, err := test.support.Conversation(`{"after":"synthetic-cursor"}`); err == nil || !strings.Contains(err.Error(), string(sidecar.SupportRefusalCursorRefused)) {
			t.Fatalf("%s a cursor no page made: %v", test.name, err)
		}

		if err := test.support.MarkRead(test.entry, 2); err != nil {
			t.Fatalf("%s MarkRead: %v", test.name, err)
		}
		marked[test.entry] = true
		unread -= 1
		if badge, err := test.support.Unread(); err != nil || badge != unread {
			t.Fatalf("%s badge after MarkRead = %d, %v; want %d", test.name, badge, err, unread)
		}
	}

	// the legacy read of one status still marks what it returns read
	reply, err := local.Support().Conversation(`{"status":"in_progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	var conversation sidecarSupportConversation
	if err := json.Unmarshal([]byte(reply), &conversation); err != nil {
		t.Fatal(err)
	}
	if len(conversation.Items) != 1 || conversation.Items[0] == nil || len(conversation.Items[0].Messages) != 2 ||
		conversation.Items[0].Messages[1].Text != "Synthetic reply." {
		t.Fatalf("legacy Conversation = %s", reply)
	}
	if badge, err := client.UnreadReplies(); badge != unread-1 || err != nil {
		t.Fatalf("unread after legacy Conversation = %d, %v", badge, err)
	}

	// the oldest item gone from the view, a cursor past what is left answers an empty page and no cursor
	writeTestSupportPagingFiles(t, running, map[string][]byte{"state.json": testSupportPagingState(t, person.MemberId, count, 1, clientRef, "100500")})
	for i, support := range []*SidecarSupport{local.Support(), remote} {
		reply, err := support.Conversation(`{"after":"` + almostCursors[i] + `","limit":5}`)
		if err != nil || reply != `{"v":1,"items":[],"cursor":""}` {
			t.Fatalf("a page past the end = %s, %v", reply, err)
		}
	}
}

// A same-network switch between two signed members cannot publish a pending page or move either person's badge.
func TestSidecarSupportReadingRetiresWhenTheSdkOwnerChanges(t *testing.T) {
	admission := newTestSupportPagingAdmission(t)
	person := admission.Owner()
	_, other := admission.ConsentedMember("another support reader")
	local, store := newTestSupportPagingSidecar(t, admission, person)
	otherLocal, _ := newTestSupportPagingSidecar(t, admission, other)
	original, replacement := local.Core(), otherLocal.Core()
	for _, account := range []struct {
		core   *sidecar.Sidecar
		member sidecar.Id
	}{
		{core: original, member: person.MemberId},
		{core: replacement, member: other.MemberId},
	} {
		writeTestSupportPagingFiles(t, account.core, map[string][]byte{
			"state.json": testSupportPagingState(t, account.member, 2, 0, "", ""),
		})
	}
	selectCore := func(core *sidecar.Sidecar) {
		local.stateLock.Lock()
		defer local.stateLock.Unlock()
		local.local = core
	}
	selectOther := func() { selectCore(replacement) }
	opening := local.Support()
	store.afterPageOpen.Store(&selectOther)
	if page, err := opening.Conversation(`{"limit":1}`); page != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) || store.afterPageOpen.Load() != nil {
		t.Fatalf("the original first page reached the replaced SDK owner: %q, %v", page, err)
	}
	selectCore(original)
	screen := local.Support()
	if _, err := screen.Conversation(`{"limit":1}`); err != nil {
		t.Fatal(err)
	}
	store.afterMarkSync.Store(&selectOther)
	if err := screen.MarkRead("100002", 2); !errors.Is(err, sidecar.ErrSupportUnavailable) || store.afterMarkSync.Load() != nil {
		t.Fatalf("the original staged mark survived the replacement: %v", err)
	}
	for _, core := range []*sidecar.Sidecar{original, replacement} {
		client, err := core.Support()
		if err != nil {
			t.Fatal(err)
		}
		if unread, err := client.UnreadReplies(); err != nil || unread != 2 {
			t.Fatalf("a member's badge changed to %d, %v", unread, err)
		}
	}
	selectCore(original)
	if err := screen.MarkRead("100002", 2); !errors.Is(err, sidecar.ErrSupportUnavailable) {
		t.Fatalf("the retired screen resumed after the original member returned: %v", err)
	}
	if _, err := local.Support().Conversation(`{"limit":1}`); err != nil {
		t.Fatal(err)
	}
}

type testSupportAccountDevice struct {
	Device
	deviceForwardingChannel
	api   *Api
	space *NetworkSpace
}

func (self *testSupportAccountDevice) GetApi() *Api {
	return self.api
}

func (self *testSupportAccountDevice) GetNetworkSpace() *NetworkSpace {
	return self.space
}

// The original app's sign-in and store lifetime fence both a new page on a stale Core and an already staged mark.
func TestSidecarSupportReadingChecksTheActiveSignIn(t *testing.T) {
	admission := newTestSupportPagingAdmission(t)
	person := admission.Owner()
	other, _ := admission.ConsentedMember("another signed-in person")
	local, probe := newTestSupportPagingSidecar(t, admission, person)
	core := local.Core()
	writeTestSupportPagingFiles(t, core, map[string][]byte{
		"state.json": testSupportPagingState(t, person.MemberId, 2, 0, "", ""),
	})
	local.host = &sdkSidecarHost{}
	if page, err := local.Support().Conversation(`{"limit":1}`); page != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
		t.Fatalf("the app exposed a page before attaching its device: %q, %v", page, err)
	}
	api := newApi(t.Context(), nil, "https://api.support.example")
	t.Cleanup(api.Close)
	store := newLocalState(t.Context(), t.TempDir())
	t.Cleanup(store.Close)
	space := &NetworkSpace{ctx: t.Context(), api: api, asyncLocalState: &AsyncLocalState{localState: store}}
	local.forwarding = &sidecarForwarding{device: &testSupportAccountDevice{api: api, space: space}}
	var key [sha256.Size]byte
	rand.Read(key[:])
	defer clear(key[:])
	token := func(member sidecar.Id) string {
		t.Helper()
		credential, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
			"network_id": admission.NetworkId().String(), "member_id": member.String(), "user_id": member.String(),
			"iat": time.Now().Unix(), "exp": time.Now().Add(24 * time.Hour).Unix(),
		}).SignedString(key[:])
		if err != nil {
			t.Fatal(err)
		}
		return credential
	}
	personToken, otherToken := token(person.MemberId), token(other)
	signIn := func(credential string) {
		t.Helper()
		if err := store.SetByJwt(credential); err != nil {
			t.Fatal(err)
		}
		api.SetByJwt(credential)
	}
	signIn(personToken)
	if err := store.SetByJwt(otherToken); err != nil {
		t.Fatal(err)
	}
	if page, err := local.Support().Conversation(`{"limit":1}`); page != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
		t.Fatalf("the new store credential was paired with the old app API: %q, %v", page, err)
	}
	api.SetByJwt(otherToken)
	if page, err := local.Support().Conversation(`{"limit":1}`); page != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
		t.Fatalf("the new app account read the original Core's unchanged store: %q, %v", page, err)
	}
	signIn(personToken)
	screen := local.Support()
	if _, err := screen.Conversation(`{"limit":1}`); err != nil {
		t.Fatal(err)
	}
	switchAndReturn := func() {
		signIn(otherToken)
		signIn(personToken)
	}
	probe.afterMarkSync.Store(&switchAndReturn)
	if err := screen.MarkRead("100002", 2); !errors.Is(err, sidecar.ErrSupportUnavailable) || probe.afterMarkSync.Load() != nil {
		t.Fatalf("the staged mark survived two sign-in transitions: %v", err)
	}
	if unread, err := local.Support().Unread(); err != nil || unread != 2 {
		t.Fatalf("the old mark changed the original badge to %d, %v", unread, err)
	}
	if _, err := local.Support().Conversation(`{"limit":1}`); err != nil {
		t.Fatal(err)
	}
}

// An unpaired remote must not let the daemon's default selection pick the person whose Support view it reads.
func TestSidecarSupportReadingRequiresRemoteSelection(t *testing.T) {
	daemon := newTestSupportReadingDaemon(nil)
	daemon.selection = sidecarSupportReadingSelection{}
	screen := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
	if page, err := screen.Conversation(`{"limit":1}`); page != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) || len(daemon.taken()) != 0 {
		t.Fatalf("the unpaired screen opened a page: %q, %v", page, err)
	}
}

// The existing forms and unrelated fields still take the same paired, unconfirmed reads.
func TestSidecarSupportConversationKeepsLegacyRequestForms(t *testing.T) {
	for _, test := range []struct {
		request string
		status  string
	}{
		{request: ""},
		{request: `{}`},
		{request: `null`},
		{request: `{"status":"in_progress"}`, status: "in_progress"},
		{request: `{"status":"in_progress","unrelated":{"after":"ignored","limit":1}}`, status: "in_progress"},
	} {
		daemon := newTestSupportDaemon(map[string]any{
			sidecarControlMethodSupportList: &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{{Entry: "100171"}}},
			sidecarControlMethodSupportShow: &sidecar.SupportReadResult{Entry: "100171"},
		})
		support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
		reply, err := support.Conversation(test.request)
		if err != nil || reply == "" {
			t.Fatalf("Conversation(%q) = %q, %v", test.request, reply, err)
		}
		calls := daemon.taken()
		if len(calls) != 2 || calls[0].method != sidecarControlMethodSupportList || calls[0].confirmed ||
			calls[1].method != sidecarControlMethodSupportShow || calls[1].confirmed {
			t.Fatalf("Conversation(%q) calls = %+v", test.request, calls)
		}
		list, show := testSupportParamsOf(t, calls[0]), testSupportParamsOf(t, calls[1])
		if list.Status != test.status || show.Entry != "100171" ||
			list.Network != daemon.network() || show.Network != daemon.network() {
			t.Fatalf("Conversation(%q) list = %+v, show = %+v", test.request, list, show)
		}
	}
}

// The page's and the mark's methods and params are the ones ur's daemon names.
func TestSupportReadingWireMatchesUr(t *testing.T) {
	cliDirectory := filepath.Join("..", "sidecar", "cli")
	cli := testSidecarDeclarations(t, filepath.Join(cliDirectory, "cmd_support_conversation.go"))
	for own, name := range map[string]string{
		sidecarControlMethodSupportReading:  "urMethodSupportReading",
		sidecarControlMethodSupportPage:     "urMethodSupportPage",
		sidecarControlMethodSupportMarkRead: "urMethodSupportMarkRead",
	} {
		if !strings.Contains(cli[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, cli[name])
		}
	}
	for _, field := range []string{`json:"after,omitempty"`, `json:"limit,omitempty"`, `json:"seq,omitempty"`, `json:"sidecar_id,omitempty"`, `json:"generation,omitempty"`, `json:"member_id,omitzero"`, `json:"reading_scope,omitempty"`} {
		if !strings.Contains(cli["urSupportParams"], field) {
			t.Errorf("urSupportParams lacks %s", field)
		}
	}
}

// Every exported signature the file adds is one gomobile binds (sidecar_accessors_compute_test.go's check).
func TestSupportReadingSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_support_reading.go"}, map[string]string{"Sidecar": "struct", "Sub": "interface"})
	for _, finding := range findings {
		t.Error(finding)
	}
}
