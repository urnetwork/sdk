//go:build !ios_extension && !js

// Covers the SDK conversation's paging refusal and the existing read and unread behavior.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

// An explicit page is unavailable before the SDK calls either legacy daemon read.
func TestSidecarSupportConversationRefusesPagingBeforeDaemonCalls(t *testing.T) {
	daemon := newTestSupportDaemon(nil)
	support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
	for _, request := range []string{
		`{"after":"synthetic-cursor"}`,
		`{"after":""}`,
		`{"after":null}`,
		`{"limit":20}`,
		`{"limit":0}`,
		`{"limit":null}`,
		`{"after":null,"limit":20,"status":"in_progress"}`,
	} {
		if reply, err := support.Conversation(request); reply != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
			t.Fatalf("Conversation(%s) = %q, %v", request, reply, err)
		}
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Fatalf("paging dispatched %d daemon calls", len(calls))
	}
}

// Counts reads of the real sealed Support state on the fixture's private memory backend.
type testSupportPagingStore struct {
	sidecar.SidecarStoreBackend
	stateReads atomic.Int64
}

// Records the Support state read before opening the file on the memory backend.
func (self *testSupportPagingStore) Open(path string) (io.ReadCloser, error) {
	if strings.HasSuffix(path, "/support/state.json") {
		self.stateReads.Add(1)
	}
	return self.SidecarStoreBackend.Open(path)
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

// Opens an SDK wrapper on a real Core with a signed fixture enrollment and memory-backed sealed state.
func newTestSupportPagingSidecar(t *testing.T) (*Sidecar, *testSupportPagingStore) {
	t.Helper()
	ctx := t.Context()
	networkId, parentId, clientId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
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
	return local, backend
}

// The same stored reply remains unread after an explicit page and is marked read by the existing conversation.
func TestSidecarSupportConversationRefusesPagingWithoutMarkingRead(t *testing.T) {
	local, backend := newTestSupportPagingSidecar(t)
	running := local.Core()
	store, err := running.LocalStore().Directory("support", "support")
	if err != nil {
		t.Fatal(err)
	}
	file, err := store.Create("state.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	const state = `{"items":[{"entry":"100171","status":"in_progress","messages":[{"seq":1,"text":"Synthetic reply.","reply":true}]}],"sends":[]}`
	if _, err := io.WriteString(file, state); err != nil {
		t.Fatal(err)
	}
	if err := file.Commit(); err != nil {
		t.Fatal(err)
	}
	client, err := running.Support()
	if err != nil {
		t.Fatal(err)
	}
	if unread, err := client.UnreadReplies(); unread != 1 || err != nil {
		t.Fatalf("fixture unread = %d, %v", unread, err)
	}
	reads := backend.stateReads.Load()
	if reads == 0 {
		t.Fatal("the fixture did not open the sealed Support state")
	}
	support := local.Support()
	if reply, err := support.Conversation(`{"limit":1,"status":"in_progress"}`); reply != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
		t.Fatalf("paged Conversation = %q, %v", reply, err)
	}
	if got := backend.stateReads.Load(); got != reads {
		t.Fatalf("paging read the sealed Support state %d times", got-reads)
	}
	if unread, err := client.UnreadReplies(); unread != 1 || err != nil {
		t.Fatalf("unread after paging = %d, %v", unread, err)
	}
	reply, err := support.Conversation(`{"status":"in_progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	var conversation sidecarSupportConversation
	if err := json.Unmarshal([]byte(reply), &conversation); err != nil {
		t.Fatal(err)
	}
	if len(conversation.Items) != 1 || conversation.Items[0] == nil || len(conversation.Items[0].Messages) != 1 ||
		conversation.Items[0].Messages[0] == nil || conversation.Items[0].Messages[0].Text != "Synthetic reply." {
		t.Fatalf("legacy Conversation = %s", reply)
	}
	if unread, err := client.UnreadReplies(); unread != 0 || err != nil {
		t.Fatalf("unread after legacy Conversation = %d, %v", unread, err)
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
