//go:build !ios_extension && !js

package sdk

// An app's own island (sidecar_storage_engines.go; owner decision 816; DESIGN §7.9's local row, §11.13.1): on Community
// with no store indexer a phone enrolled as a device client's child signs its own store's Genesis once its person starts
// the network, keeps its repos in its own container with its own evs and gkm, and reads them back after the app closes, reopens, and finds no api at
// all. The api is in process and counts what an island must never send it: a config log call, a token exchange, an evs
// or gkm request. That the island asks where its log is (owner decision 1322) says nothing of the log, and is none.
// Synthetic values only.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
	"github.com/urnetwork/sidecar/storageengines"
)

// A Community network's api for one child: its binding and limits, and every other request it was sent.
type testIslandApi struct {
	http.Handler

	stateLock sync.Mutex
	offline   bool
	others    []string
}

func newTestIslandApi(networkId sidecar.Id, childId sidecar.Id, childToken string) *testIslandApi {
	self := &testIslandApi{}
	routes := http.NewServeMux()
	routes.Handle("POST /sidecar/bind", newTestSessionServer(func(request testSessionRequest) (int, any) {
		var args struct {
			Binding []byte `json:"binding"`
		}
		if request.authorization != "Bearer "+childToken || json.Unmarshal(request.body, &args) != nil {
			return http.StatusUnauthorized, nil
		}
		binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding)
		if err != nil || binding == nil || binding.NetworkId != networkId || binding.ClientId != childId {
			return http.StatusBadRequest, nil
		}
		return http.StatusOK, map[string]int64{"generation": binding.Generation}
	}))
	routes.Handle("GET /sidecar/limits", newTestSessionServer(func(request testSessionRequest) (int, any) {
		return http.StatusOK, &sidecar.QuotaLimits{Tier: "free", Limits: map[string]int64{}}
	}))
	routes.Handle("GET /sidecar/sync/core", newTestSessionServer(func(request testSessionRequest) (int, any) {
		return http.StatusOK, map[string]any{"version": "1", "gates": []string{}, "min_secure_version": 0, "revoked": false}
	}))
	self.Handler = http.HandlerFunc(func(reply http.ResponseWriter, request *http.Request) {
		_, pattern := routes.Handler(request)
		self.stateLock.Lock()
		offline := self.offline
		if pattern == "" && !testIslandAsksForItsLog(request) {
			self.others = append(self.others, request.Method+" "+request.URL.Host+request.URL.Path)
		}
		self.stateLock.Unlock()
		if offline {
			http.Error(reply, "offline", http.StatusServiceUnavailable)
			return
		}
		routes.ServeHTTP(reply, request)
	})
	return self
}

// Whether request asks where the network's log is and has nothing of the log in it.
func testIslandAsksForItsLog(request *http.Request) bool {
	if request.Method+" "+request.URL.Path != "POST /network/config/adopt" {
		return false
	}
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return false
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	fields := map[string]any{}
	if json.Unmarshal(body, &fields) != nil || fields["step"] != "state" {
		return false
	}
	delete(fields, "step")
	for _, value := range fields {
		if value != nil {
			return false
		}
	}
	return true
}

// The requests that carry a network's content, log or tokens, which an island sends no one.
func (self *testIslandApi) contentCalls() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := []string{}
	for _, call := range self.others {
		for _, part := range []string{"/network/config", "/oauth/", "/evs/", "/gkm/", "evs.", "gkm."} {
			if strings.Contains(call, part) {
				calls = append(calls, call)
				break
			}
		}
	}
	return calls
}

func TestSdkPhoneHoldsItsOwnIsland(t *testing.T) {
	networkId, parentId, childId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	childToken := testSidecarChildToken(t, networkId.String(), childId.String(), 0)
	api := newTestIslandApi(networkId, childId, childToken)
	world := newTestSidecarWorld(t)
	open := func() *Sidecar {
		settings := DefaultSidecarSettings()
		settings.HostClass = SidecarHostClassIos
		settings.Components.Add(SidecarComponentEvs)
		return world.openWith(t, settings, &sidecarLocalOptions{
			adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
				settings.Connect.Platform = testStorageLimitsPlatform{api: api}
			},
			// an app's build links them by itself (sidecar_storage_engines_app.go), and this test's build is no app's
			storageEngines:       storageengines.New,
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()

	phone := open()
	awaitTestSidecarState(t, phone, sidecar.SidecarStateUnenrolled, "")
	core := phone.Core()
	if err := core.Enroll(ctx, &sidecar.SidecarEnrollCredential{
		ParentClientId: parentId,
		MintChild: func(context.Context, []byte) (*sidecar.SidecarAuthClientResult, error) {
			return &sidecar.SidecarAuthClientResult{
				ByClientJwt: childToken, ClientId: childId, AdminRefused: true, StrictExp: true,
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	// the files the app shows attach once the island the core just made is open, with no call of the app's
	awaitTestIslandFiles(t, ctx, phone)
	startTestIslandNetwork(t, ctx, core)
	genesis := awaitTestIslandStanding(t, ctx, core)
	identity := core.Identity()
	if !bytes.Equal(genesis.GetOwnerSidecarId(), identity.SidecarId.Bytes()) || !bytes.Equal(genesis.GetNetworkId(), networkId.Bytes()) {
		t.Fatal("the island's Genesis does not name this phone as its network's first device")
	}
	if mode := core.StorageMode(); mode != sidecar.StorageModeIsland {
		t.Fatalf("the phone's store is %q", mode)
	}

	contents := []byte("a note no server ever holds")
	repo := requireTestIslandResult(t, ctx, "create a repo", func(callback SidecarResultCallback) {
		phone.GetEvs().CreateRepo("general", "notes", false, callback)
	})
	repoId, err := ParseId(repo.Value)
	if err != nil {
		t.Fatal(err)
	}
	requireTestIslandResult(t, ctx, "write a note", func(callback SidecarResultCallback) {
		phone.GetEvs().Write(repoId, "note.txt", contents, "", callback)
	})
	// the phone is its network's only device, so its person's policy is saved on it or nowhere
	policy := []byte(`{"grants": [{"src": ["autogroup:member"], "dst": ["mail:*"], "allow": ["listen", "send"]}]}`)
	plan, err := core.PlanAclPolicy(ctx, policy)
	if err != nil {
		t.Fatalf("preview a policy on the island: %v", err)
	}
	saved, err := core.SaveAclPolicy(ctx, policy, plan.Digest, sidecar.SidecarActConfirmed)
	if err != nil {
		t.Fatalf("save a policy on the island: %v", err)
	}
	if _, err := core.ConfigFollower().Client().WaitFor(ctx, saved.GetVersion()); err != nil {
		t.Fatalf("follow the island's policy: %v", err)
	}
	world.close(t, phone)

	// the app reopens with no api answering: the island needs none
	api.stateLock.Lock()
	api.offline = true
	api.stateLock.Unlock()
	phone = open()
	core = phone.Core()
	awaitTestIslandFiles(t, ctx, phone)
	reopened := awaitTestIslandStanding(t, ctx, core)
	if !bytes.Equal(reopened.GetConfigRepoId(), genesis.GetConfigRepoId()) {
		t.Fatal("the reopened phone stands on another island")
	}
	read := make(chan *SidecarBytes, 1)
	phone.GetEvs().ReadHead(repoId, "note.txt", testIslandBytesCallback(func(file *SidecarBytes, err error) { read <- file }))
	select {
	case file := <-read:
		if file == nil || !file.Ok || !bytes.Equal(file.Data, contents) {
			t.Fatalf("the reopened phone's note: %+v", file)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if calls := api.contentCalls(); len(calls) != 0 {
		t.Fatalf("the island's phone sent out %q", calls)
	}
}

// An app on its own island finds the note it just wrote: the index's files are of the store's second format, which
// every store writes from the start (§11.13.1's Format 2 table; HOME-9). Here on a phone.
func TestSdkIslandFindsItsOwnNote(t *testing.T) {
	testSdkIslandFindsItsOwnNote(t, SidecarHostClassIos)
}

// The same on a desktop.
func TestSdkIslandFindsItsOwnNoteOnADesktop(t *testing.T) {
	testSdkIslandFindsItsOwnNote(t, SidecarHostClassDesktop)
}

func testSdkIslandFindsItsOwnNote(t *testing.T, hostClass string) {
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	phone := newTestIslandApp(t, ctx, hostClass)
	core := phone.Core()
	phone.GetSearch().SetConditions(true, true, false)
	phone.GetSearch().SetForeground(true)
	repo := requireTestIslandResult(t, ctx, "create a repo", func(callback SidecarResultCallback) {
		phone.GetEvs().CreateRepo("general", "notes", false, callback)
	})
	repoId, err := ParseId(repo.Value)
	if err != nil {
		t.Fatal(err)
	}
	requireTestIslandResult(t, ctx, "write a note", func(callback SidecarResultCallback) {
		phone.GetEvs().Write(repoId, "note.txt", []byte("the heron stood in the shallows"), "", callback)
	})
	said := ""
	for {
		stream, err := core.Search(ctx, &sidecar.SearchRequest{Text: "heron", Scope: sidecar.SearchLatest, Remote: sidecar.SearchRemoteOff})
		if err != nil {
			t.Fatalf("search the island: %v, after %s", err, said)
		}
		hits, progress, _, err := stream.Next()
		stream.Close()
		if err != nil {
			t.Fatalf("read the island's hits: %v, after %s", err, said)
		}
		if 0 < len(hits) {
			return
		}
		noteRepoId := sidecar.Id(repoId.Bytes())
		status, err := core.GetSearchStatus(&noteRepoId)
		said = fmt.Sprintf("%d hits, %+v, of the note's repo %s, whose index is %+v (%v)",
			len(hits), progress, noteRepoId, status, err)
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			t.Fatalf("the island's note is not in its search's index: %s", said)
		}
	}
}

// An app on its own island, enrolled, whose files are attached and whose config stands.
func newTestIslandApp(t *testing.T, ctx context.Context, hostClass string) *Sidecar {
	t.Helper()
	networkId, childId := sidecar.NewId(), sidecar.NewId()
	app := newTestUnstartedIslandApp(t, ctx, hostClass, networkId, childId, testSidecarChildToken(t, networkId.String(), childId.String(), 0))
	startTestIslandNetwork(t, ctx, app.Core())
	awaitTestIslandStanding(t, ctx, app.Core())
	return app
}

// The app's start of its own island goes on with the client the app has and with that client's session, whose refreshes
// the core counts on: it mints none and closes none.
func TestSdkIslandStartKeepsTheChildsSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	childId := sidecar.NewId()
	childToken := testSidecarChildToken(t, credentialTestNetworkId, childId.String(), 0)
	networkId, err := sidecar.ParseId(credentialTestNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	app := newTestUnstartedIslandApp(t, ctx, SidecarHostClassIos, networkId, childId, childToken)
	_, api := newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.path == "/network/auth-client" {
			t.Error("the island's start asked the account for a client")
		}
		return http.StatusNotFound, nil
	}))
	signIn := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(signIn)
	api.mutex.Lock()
	api.byJwt, api.networkByJwt = credentialTestClientJwt(t, credentialTestNetworkId, "device"), signIn
	api.mutex.Unlock()
	session := newSidecarApiSession(api.newSession(ctx))
	defer session.close()
	if !session.install(childToken) {
		t.Fatal("the child's session took no token")
	}
	app.host.swapSession(session)

	awaitTestIslandStore(t, ctx, app.Core())
	if err := app.startNetwork(ctx, api); err != nil {
		t.Fatalf("the person's start of their island: %v", err)
	}
	awaitTestIslandStanding(t, ctx, app.Core())
	if source, ok := app.host.TokenSource().(*sidecarApiSession); !ok || source != session || session.api.ctx.Err() != nil {
		t.Fatalf("the start left the child's session %v", app.host.TokenSource())
	}
}

// newTestIslandApp before its person started the network, the child of networkId on childToken.
func newTestUnstartedIslandApp(t *testing.T, ctx context.Context, hostClass string, networkId sidecar.Id, childId sidecar.Id, childToken string) *Sidecar {
	t.Helper()
	api := newTestIslandApi(networkId, childId, childToken)
	settings := DefaultSidecarSettings()
	settings.HostClass = hostClass
	settings.Components.Add(SidecarComponentEvs)
	app := newTestSidecarWorld(t).openWith(t, settings, &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Connect.Platform = testStorageLimitsPlatform{api: api}
		},
		storageEngines:       storageengines.New,
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	awaitTestSidecarState(t, app, sidecar.SidecarStateUnenrolled, "")
	if err := app.Core().Enroll(ctx, &sidecar.SidecarEnrollCredential{
		ParentClientId: sidecar.NewId(),
		MintChild: func(context.Context, []byte) (*sidecar.SidecarAuthClientResult, error) {
			return &sidecar.SidecarAuthClientResult{
				ByClientJwt: childToken, ClientId: childId, AdminRefused: true, StrictExp: true,
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	awaitTestIslandFiles(t, ctx, app)
	return app
}

// A join closes the member replica and opens its replacement, with a client of its own. The app keeps the one
// SidecarEvs, whose calls go to the replacement's client: they went to the closed one, which refuses every call
// (START-2 store). The two replicas are real here, and TestSidecarEvsFollowsTheStoreTheDeviceJoined's are not.
func TestSdkFilesGoToTheReplicaThatReplacedTheirs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	app := newTestIslandApp(t, ctx, SidecarHostClassIos)
	core, evs := app.Core(), app.GetEvs()
	repo := requireTestIslandResult(t, ctx, "create a repo", func(callback SidecarResultCallback) {
		evs.CreateRepo("general", "notes", false, callback)
	})
	repoId, err := ParseId(repo.Value)
	if err != nil {
		t.Fatal(err)
	}

	first := core.MemberReplica()
	first.Close()
	second, err := core.OpenMemberReplica(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if second == first || app.GetEvs() != evs {
		t.Fatal("the replica was not replaced behind the app's files")
	}
	awaitTestIslandStanding(t, ctx, core)
	requireTestIslandResult(t, ctx, "write a note through the replica that replaced the first", func(callback SidecarResultCallback) {
		evs.Write(repoId, "note.txt", []byte("a note after the change of store"), "", callback)
	})
}

// Waits until the app's evs component is attached.
func awaitTestIslandFiles(t *testing.T, ctx context.Context, phone *Sidecar) {
	t.Helper()
	changed := make(chan struct{}, 1)
	sub := phone.AddComponentsListener(testFuncComponentsListener(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	for phone.component(SidecarComponentEvs) == nil {
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("the phone's files never attached: %v", ctx.Err())
		}
	}
}

// The person starts their network on the island, once its store is open: no device does that unasked (owner decision 1148).
// It goes on with the child it has, so no other client is made for it.
func startTestIslandNetwork(t *testing.T, ctx context.Context, core *sidecar.Sidecar) {
	t.Helper()
	awaitTestIslandStore(t, ctx, core)
	if start := core.NetworkStart(); start != sidecar.SidecarNetworkStartNone && start != sidecar.SidecarNetworkStartAbsent {
		t.Fatalf("the network's start is %q before anyone asked for it", start)
	}
	if err := core.StartNetwork(ctx, sidecar.SidecarActConfirmed, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
		return nil, errors.New("an island needs no client of the account's")
	}); err != nil {
		t.Fatalf("the network's start: %v", err)
	}
}

// Waits until the island's store takes a log.
func awaitTestIslandStore(t *testing.T, ctx context.Context, core *sidecar.Sidecar) {
	t.Helper()
	for {
		mode, open := core.NetworkStartStore()
		if open && mode == sidecar.StorageModeIsland {
			break
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			t.Fatalf("the island's store never opened: %q (%+v)", mode, core.StorageStatus())
		}
	}
}

// Waits until the core's member replica stands on its store's verified log, and answers that log's Genesis.
func awaitTestIslandStanding(t *testing.T, ctx context.Context, core *sidecar.Sidecar) *bridge.Genesis {
	t.Helper()
	for {
		replica, changed := core.WatchMemberReplica()
		if follower := core.ConfigFollower(); replica != nil && follower != nil {
			client, err := follower.WaitStanding(ctx)
			if err != nil {
				t.Fatalf("the island's config: %v (%+v)", err, follower.Status())
			}
			return client.State().Genesis()
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("no member replica: %v", ctx.Err())
		}
	}
}

type testIslandResultCallback func(result *SidecarResult, err error)

func (self testIslandResultCallback) Result(result *SidecarResult, err error) {
	self(result, err)
}

type testIslandBytesCallback func(file *SidecarBytes, err error)

func (self testIslandBytesCallback) Result(file *SidecarBytes, err error) {
	self(file, err)
}

// Makes one app call and answers its result, which must be Ok.
func requireTestIslandResult(t *testing.T, ctx context.Context, what string, call func(callback SidecarResultCallback)) *SidecarResult {
	t.Helper()
	answered := make(chan *SidecarResult, 1)
	call(testIslandResultCallback(func(result *SidecarResult, err error) { answered <- result }))
	select {
	case result := <-answered:
		if result == nil || !result.Ok {
			t.Fatalf("%s: %+v", what, result)
		}
		return result
	case <-ctx.Done():
		t.Fatalf("%s: %v", what, ctx.Err())
		return nil
	}
}
