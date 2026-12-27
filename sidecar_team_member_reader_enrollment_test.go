//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const (
	teamEnrollmentApiHost  = "team-enrollment-api.example"
	teamEnrollmentAuthHost = "team-enrollment-auth.example"
	teamEnrollmentEvsHost  = "team-enrollment-evs.example"
	teamEnrollmentGkmHost  = "team-enrollment-gkm.example"
	teamEnrollmentEvsToken = "synthetic-team-config-read"
	teamEnrollmentGkmToken = "synthetic-team-config-group"
)

// A first top-level Owner and the in-process wire for its signed config.
type testTeamEnrollment struct {
	networkId, memberId, clientId, repoId sidecar.Id
	authKey, clientJwt                    string
	mintedKey                             atomic.Pointer[[]byte]
	binding                               atomic.Pointer[sidecar.SidecarIdentityBinding]
	landed                                atomic.Pointer[sidecar.ConfigState]
	config                                atomic.Pointer[testTeamEnrollmentConfig]
	groups, logs, heads                   atomic.Int32
}

// The exact projection and encrypted EVS replies served after the bootstrap commits.
type testTeamEnrollmentConfig struct {
	ref, push                     []byte
	projection, tail, log, frames []byte
}

// Gives the native client no contracts and carries every service request in-process.
func (self *testTeamEnrollment) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	client := connect.NewClient(ctx, args.ClientId, connect.NewNoContractClientOob(), args.ClientSettings)
	args.ApplyProvide(client)
	unchanged := make(chan struct{})
	return &sidecar.SidecarPlatformClient{
		Client:       client,
		SetAuth:      func(*connect.ClientAuth) {},
		Connected:    func() (bool, <-chan struct{}) { return false, unchanged },
		CloseAndWait: client.CloseAndWait,
	}, nil
}

func (self *testTeamEnrollment) ApiTransport() http.RoundTripper { return self }

// Opens the ordinary SDK host with local test services and an in-memory OS key-store fixture.
func (self *testTeamEnrollment) options(built func()) *sidecarLocalOptions {
	return &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.ApiUrl = "https://" + teamEnrollmentApiHost
			settings.AuthUrl = "https://" + teamEnrollmentAuthHost
			settings.EvsUrl = "https://" + teamEnrollmentEvsHost
			settings.GkmUrl = "https://" + teamEnrollmentGkmHost
			settings.PlatformUrl = "wss://team-enrollment-platform.example"
			settings.Connect.Platform = self
		},
		hostCredentialStores:    func() []sidecar.SidecarHostCredentialStore { return nil },
		deferredComponentsBuilt: built,
	}
}

// Serves only the fixture's expected method, host, resource and credential combinations.
func (self *testTeamEnrollment) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		defer request.Body.Close()
	}
	if request.URL.Scheme != "https" || request.URL.User != nil {
		return nil, errors.New("the enrollment fixture refused a service origin")
	}
	if request.Method == http.MethodPost && request.Body == nil {
		return nil, errors.New("the enrollment fixture expected a request body")
	}
	recorder := httptest.NewRecorder()
	path := request.URL.Path
	bearer := request.Header.Get("Authorization")
	switch request.URL.Host {
	case teamEnrollmentApiHost:
		self.serveApi(recorder, request)
	case teamEnrollmentAuthHost:
		self.exchange(recorder, request)
	case teamEnrollmentGkmHost:
		if request.Method == http.MethodPost && path == "/gkm/groups" && bearer == "Bearer "+teamEnrollmentGkmToken &&
			self.acceptConfigGroup(request.Body) {
			recorder.WriteHeader(http.StatusOK)
		} else {
			recorder.WriteHeader(http.StatusForbidden)
		}
	case teamEnrollmentEvsHost:
		self.serveConfigHead(recorder, request)
	default:
		return nil, errors.New("the enrollment fixture refused an unknown service")
	}
	return recorder.Result(), nil
}

// Enrolls a top-level client, verifies its binding and serves the committed config pin.
func (self *testTeamEnrollment) serveApi(writer http.ResponseWriter, request *http.Request) {
	bearer := request.Header.Get("Authorization")
	switch request.Method + " " + request.URL.Path {
	case "POST /network/enroll":
		var enrollment struct {
			AuthKey         string `json:"auth_key"`
			ClientPublicKey []byte `json:"client_public_key"`
			AdminRefused    bool   `json:"admin_refused"`
			StrictExp       bool   `json:"strict_exp"`
		}
		err := json.NewDecoder(request.Body).Decode(&enrollment)
		if err == nil && bearer == "" && enrollment.AuthKey == self.authKey && enrollment.AdminRefused &&
			enrollment.StrictExp && len(enrollment.ClientPublicKey) == ed25519.PublicKeySize &&
			self.mintedKey.CompareAndSwap(nil, &enrollment.ClientPublicKey) {
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"by_client_jwt": self.clientJwt, "client_id": self.clientId, "admin_refused": true, "approval_state": "pending",
			})
			return
		}
	case "POST /sidecar/bind":
		var body struct {
			Binding []byte `json:"binding"`
		}
		if bearer != "Bearer "+self.clientJwt || json.NewDecoder(request.Body).Decode(&body) != nil {
			break
		}
		identity, err := sidecar.VerifySidecarIdentityBinding(body.Binding)
		key := self.mintedKey.Load()
		if err == nil && key != nil && bytes.Equal(identity.ClientPublicKey, *key) && identity.NetworkId == self.networkId &&
			identity.ClientId == self.clientId && identity.Generation == 1 && self.binding.CompareAndSwap(nil, identity) {
			_, _ = io.WriteString(writer, "{\"generation\":1}")
			return
		}
	case "GET /network/config/projection":
		config := self.config.Load()
		if config != nil && bearer == "Bearer "+self.clientJwt {
			switch request.URL.Query().Get("after") {
			case "0":
				_, _ = writer.Write(config.projection)
				return
			case "1":
				_, _ = writer.Write(config.tail)
				return
			}
		}
	}
	writer.WriteHeader(http.StatusForbidden)
}

// Grants the config repo's exact scope to the bound fixture client.
func (self *testTeamEnrollment) exchange(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost || request.URL.Path != "/oauth/token" || request.Header.Get("DPoP") == "" ||
		request.ParseForm() != nil || request.Form.Get("subject_token") != self.clientJwt ||
		self.binding.Load() == nil || self.landed.Load() == nil {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	resource, scope := request.Form.Get("resource"), request.Form.Get("scope")
	repoScope := "repo:" + self.repoId.String() + ":"
	var token string
	switch {
	case resource == "https://"+teamEnrollmentEvsHost && scope == repoScope+"r" && self.config.Load() != nil:
		token = teamEnrollmentEvsToken
	case resource == "https://"+teamEnrollmentGkmHost && scope == repoScope+sidecar.GkmScopeRoleAdmin:
		token = teamEnrollmentGkmToken
	default:
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	_ = json.NewEncoder(writer).Encode(map[string]any{
		"access_token": token, "token_type": "Bearer", "expires_in": 600, "scope": scope,
	})
}

// Accepts the one generation signed by the enrolled Owner at the compiled base.
func (self *testTeamEnrollment) acceptConfigGroup(reader io.Reader) bool {
	state, owner := self.landed.Load(), self.binding.Load()
	if state == nil || owner == nil {
		return false
	}
	data, err := io.ReadAll(reader)
	var request protocol.GkmGroupCreateRequest
	if err != nil || proto.Unmarshal(data, &request) != nil ||
		!bytes.Equal(request.GetForm().GetSignerId(), owner.SidecarId.Bytes()) || !bytes.Equal(request.GetGenRotate().GetSignerId(), owner.SidecarId.Bytes()) ||
		sidecar.GkmFormSignerAllowed(state, self.repoId, owner.SidecarId) != nil {
		return false
	}
	form, err := proto.Marshal(request.GetForm())
	if err != nil {
		return false
	}
	verified, err := sidecar.GkmVerifyGroupForm(state, self.repoId, form)
	if err != nil || verified.Generation != 1 || verified.PreviousGroupId != (sidecar.Id{}) {
		return false
	}
	var formBody protocol.GroupForm
	if proto.Unmarshal(request.GetForm().GetBody(), &formBody) != nil || !proto.Equal(formBody.GetAuth(), state.Pin()) {
		return false
	}
	rotate, err := proto.Marshal(request.GetGenRotate())
	if err != nil {
		return false
	}
	generation, err := sidecar.ParseGenRotate(rotate, verified.GroupId, 1, func(signer sidecar.Id) ([]byte, error) {
		if signer != owner.SidecarId {
			return nil, errors.New("the fixture group names another owner")
		}
		return state.IdentityKey(signer), nil
	})
	if err != nil || !proto.Equal(generation.Rotate.GetAuth(), state.Pin()) ||
		!bytes.Equal(generation.Rotate.GetRepoId(), self.repoId.Bytes()) || generation.Rotate.GetWrapCount() != 0 {
		return false
	}
	holders, err := sidecar.KeyHolders(state, self.repoId, time.UnixMilli(generation.Rotate.GetTimeMs()))
	return err == nil && holders.Contains(sidecar.GkmHolderLeaf, owner.SidecarId.Bytes()) &&
		bytes.Equal(generation.Rotate.GetHoldersSha256(), holders.Sha256()) && self.groups.CompareAndSwap(0, 1)
}

// Serves the exact log statement and its encrypted batch record, without a plaintext head reader.
func (self *testTeamEnrollment) serveConfigHead(writer http.ResponseWriter, request *http.Request) {
	config := self.config.Load()
	if config == nil || request.Header.Get("Authorization") != "Bearer "+teamEnrollmentEvsToken {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	path := "/evs/v1/repos/" + hex.EncodeToString(self.repoId.Bytes())
	switch request.Method + " " + request.URL.Path {
	case "GET " + path + "/log":
		query := request.URL.Query()
		if query.Get("ref") == hex.EncodeToString(config.ref) && query.Get("since") == "1" {
			self.logs.Add(1)
			_, _ = writer.Write(config.log)
			return
		}
	case "POST " + path + "/read":
		body, err := io.ReadAll(request.Body)
		var read protocol.EvsReadRequest
		if err == nil && proto.Unmarshal(body, &read) == nil && bytes.Equal(read.GetRefId(), config.ref) &&
			read.GetPinVersion() == 1 && len(read.GetPushes()) == 1 && read.GetPushes()[0].GetVersion() == 1 &&
			bytes.Equal(read.GetPushes()[0].GetPushId(), config.push) {
			self.heads.Add(1)
			_, _ = writer.Write(config.frames)
			return
		}
	}
	writer.WriteHeader(http.StatusForbidden)
}

// Retains entry 1 as a fixture server would. BootstrapNetwork reapplies and verifies the signed entry.
type testTeamEnrollmentBase struct {
	projection *sidecar.ConfigProjection
	push       []byte
}

func (self *testTeamEnrollmentBase) PublishConfigBase(_ context.Context, base *sidecar.ConfigBasePublish) (*bridge.AuthPin, error) {
	if self.projection != nil || len(base.ConfigPushes) != 1 {
		return nil, errors.New("the fixture expected one initial base and head")
	}
	log, err := sidecar.NewConfigLog(sidecar.DefaultConfigLogSettings(), base.Genesis)
	if err != nil {
		return nil, err
	}
	genesis := log.State().Genesis()
	entry := &bridge.AuthEntry{
		NetworkId: genesis.GetNetworkId(), N: 1, PrevChain: log.Pin().GetChain(),
		TimeMs: genesis.GetTimeMs() + 1, Kind: bridge.AuthEntryKindBase, Body: base.SignedHeader,
	}
	data, err := proto.Marshal(entry)
	if err != nil {
		return nil, err
	}
	chain, err := bridge.AuthChainDigest(entry.GetN(), entry.GetPrevChain(), entry.GetKind(), entry.GetTimeMs(), entry.GetBody())
	if err != nil {
		return nil, err
	}
	pin := &bridge.AuthPin{Version: 1, Chain: chain[:]}
	self.projection = &sidecar.ConfigProjection{
		SignedGenesis: base.Genesis, Entries: [][]byte{data}, Rows: [][]byte{base.Rows}, Tip: pin,
	}
	self.push = base.ConfigPushes[0]
	return pin, nil
}

func (self *testTeamEnrollmentBase) ReadConfigProjection(_ context.Context, after uint64) (*sidecar.ConfigProjection, error) {
	if after != 0 || self.projection == nil {
		return nil, errors.New("the fixture base is unavailable")
	}
	return self.projection, nil
}

// Serves the compiled base and the exact head prepared before that base was signed.
func (self *testTeamEnrollment) commitConfigHead(base *testTeamEnrollmentBase, head *sidecar.ConfigHeadPush) error {
	if base.projection == nil || head == nil || head.Version != 1 || self.groups.Load() != 1 || !bytes.Equal(head.SignedPush, base.push) {
		return errors.New("the fixture config group is unavailable")
	}
	statement, err := sidecar.ParseEvsStatement(head.SignedPush)
	if err != nil {
		return err
	}
	push := statement.Push
	payload, err := sidecar.EvsRecordPayload(head.Payload)
	if err != nil {
		return err
	}
	batch := sidecar.NewEvsBatchWriter(1, uint32(push.GetTimeMs()/60_000), 1, push.GetTimeMs())
	place, err := batch.Add(&sidecar.EvsBatchRecord{
		Type: protocol.EvsBatchRecordType_EVS_BATCH_PUSH, RepoId: self.repoId, RefId: sidecar.Id(push.GetRefId()),
		PushId: sidecar.Id(push.GetPushId()), SignerSidecarId: sidecar.Id(push.GetSignerSidecarId()),
		TimeMs: push.GetTimeMs(), Body: sidecar.EvsPushRecordBody(head.SignedPush, payload),
	})
	if err != nil {
		return err
	}
	batchBytes, err := batch.Bytes()
	if err != nil {
		return err
	}
	record := batchBytes[place.GetOffset() : place.GetOffset()+place.GetLength()]
	config := &testTeamEnrollmentConfig{ref: push.GetRefId(), push: push.GetPushId()}
	reply := &protocol.EvsHeadSummary{
		RefId: config.ref, Version: 1, Chain: head.Chain[:], GroupId: push.GetGroupId(),
	}
	frames := []*protocol.EvsReadFrame{{Head: reply}}
	for offset := 0; offset < len(record); offset += 64 * 1024 {
		frames = append(frames, &protocol.EvsReadFrame{Object: &protocol.EvsReadObject{
			Kind: protocol.EvsReadObjectKind_EVS_READ_OBJECT_BATCH_RECORD, Id: config.push,
			Offset: uint32(offset), Body: record[offset:min(len(record), offset+64*1024)],
		}})
	}
	frames = append(frames, &protocol.EvsReadFrame{End: true})
	for _, frame := range frames {
		data, err := sidecar.EncodeEvsReadFrame(frame)
		if err != nil {
			return err
		}
		config.frames = append(config.frames, data...)
	}
	config.log, err = proto.Marshal(&protocol.EvsLogReply{Statements: []*protocol.EvsReadStatement{
		{Version: 1, Statement: head.SignedPush},
	}})
	if err != nil {
		return err
	}
	projection := base.projection
	tip := map[string]any{"n": projection.Tip.GetVersion(), "chain": projection.Tip.GetChain()}
	config.projection, err = json.Marshal(map[string]any{
		"genesis": projection.SignedGenesis, "entries": projection.Entries, "rows": projection.Rows, "tip": tip,
	})
	if err != nil {
		return err
	}
	config.tail, err = json.Marshal(map[string]any{"tip": tip})
	if err == nil {
		self.config.Store(config)
	}
	return err
}

// Produces the first config with Core's signer, compiler, GKM keychain and EVS encryption.
func (self *testTeamEnrollment) bootstrap(ctx context.Context, core *sidecar.Sidecar, owner *sidecar.SidecarIdentity) (*sidecar.ConfigBootstrapResult, error) {
	apiArgs, err := core.GkmApiArgs()
	if err != nil {
		return nil, err
	}
	api, err := sidecar.NewGkmApi(apiArgs)
	if err != nil {
		return nil, err
	}
	groupArgs, err := core.GkmGroupClientArgs(api, nil)
	if err != nil {
		return nil, err
	}
	gkm, err := sidecar.NewGkmGroupClient(groupArgs)
	if err != nil {
		return nil, err
	}
	evsArgs, err := core.EvsClientArgs(gkm, func() sidecar.GkmAuthView { return self.landed.Load() }, nil)
	if err != nil {
		return nil, err
	}
	evs, err := sidecar.NewEvsClient(evsArgs)
	if err != nil {
		return nil, err
	}
	defer evs.Close()
	group := &sidecar.GkmCreateGroupArgs{
		NetworkId: self.networkId, RepoId: self.repoId, Kind: protocol.RepoKind_REPO_KIND_CONFIG,
	}
	base := &testTeamEnrollmentBase{}
	now := time.Now()
	return sidecar.BootstrapNetwork(ctx, &sidecar.ConfigBootstrapArgs{
		NetworkId: self.networkId, OwnerMemberId: self.memberId, ConfigRepoId: self.repoId,
		SidecarId: owner.SidecarId, IdentityPublicKey: owner.IdentityPublicKey, GenesisTime: now.Add(-time.Second),
		Sign: func(purpose string, typ bridge.SignedType, body []byte) (*bridge.Signed, error) {
			return core.Sign(purpose, typ, body, nil)
		},
		Projection: base, Publisher: base,
		First: &sidecar.ConfigFirstHead{
			Initialize: func(ctx context.Context, genesis *sidecar.ConfigState, head *sidecar.ConfigHead) (*sidecar.ConfigHead, error) {
				settings, _, err := head.ServiceSettings()
				if err != nil {
					return nil, err
				}
				policy := sidecar.AclTeamStartDocumentFor(sidecar.AuthFeature(settings.GetAuthFeatures()))
				plan, err := sidecar.PlanAclSave(ctx, &sidecar.AclSaveInput{Policy: policy, Head: head, State: genesis, Now: now})
				if err != nil {
					return nil, err
				}
				return plan.Head, plan.Tests.Err()
			},
			Draft: func(ctx context.Context, genesis *sidecar.ConfigState) (*sidecar.EvsRepoKey, error) {
				gkm.AuthUnconfirmed(genesis, self.repoId)
				return gkm.DraftGroup(ctx, group)
			},
			Prepare: evs.PrepareConfigHead,
			Commit: func(_ context.Context, head *sidecar.ConfigHeadPush) error {
				return self.commitConfigHead(base, head)
			},
		},
		BaseLanded: func(_ context.Context, state *sidecar.ConfigState) error {
			self.landed.Store(state)
			gkm.AuthAdvanced(state)
			api.SetRepoScopes([]sidecar.GkmRepoScope{{RepoId: self.repoId, Role: sidecar.GkmScopeRoleAdmin}})
			return nil
		},
		CreateRepo: func(ctx context.Context) error {
			_, err := gkm.CreateGroup(ctx, group)
			return err
		},
	})
}

// A verified, locally enrolled Owner: the SDK Sidecar reopened over its committed enrollment with its native config
// standing at the enrolled pin, and what signs its member's network credentials.
type testTeamEnrolledOwner struct {
	wire     *testTeamEnrollment
	local    *Sidecar
	memberId sidecar.Id
	sign     func(claims gojwt.MapClaims) string
}

// Enrolls a first top-level Owner, commits its first config and reopens the Sidecar until that config stands. backend,
// when set, makes the reopened Sidecar's store backend over its state directory; nil keeps the OS backend the SDK opens.
func newTestTeamEnrolledOwner(t *testing.T, ctx context.Context, backend func(stateDir string) sidecar.SidecarStoreBackend) *testTeamEnrolledOwner {
	t.Helper()
	return newTestTeamEnrolledOwnerWith(t, ctx, backend, nil)
}

// newTestTeamEnrolledOwner with adjust, when set, applied to the core's settings at both opens after the wire's own.
func newTestTeamEnrolledOwnerWith(t *testing.T, ctx context.Context, backend func(stateDir string) sidecar.SidecarStoreBackend, adjust func(settings *sidecar.SidecarSettings)) *testTeamEnrolledOwner {
	t.Helper()
	networkId, memberId := sidecar.NewId(), sidecar.NewId()
	clientId, userId := sidecar.NewId(), sidecar.NewId()
	_, jwtKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("a fixture issuer could not start")
	}
	t.Cleanup(func() { clear(jwtKey) })
	now := time.Now()
	sign := func(claims gojwt.MapClaims) string {
		claims["network_id"], claims["member_id"], claims["user_id"] = networkId.String(), memberId.String(), userId.String()
		claims["iat"], claims["exp"] = now.Unix(), now.Add(24*time.Hour).Unix()
		token, err := gojwt.NewWithClaims(gojwt.SigningMethodEdDSA, claims).SignedString(jwtKey)
		if err != nil {
			t.Fatal("a fixture credential could not be signed")
		}
		return token
	}
	b32 := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	wire := &testTeamEnrollment{
		networkId: networkId, memberId: memberId, clientId: clientId, repoId: sidecar.NewEvsRepoId(),
		authKey:   "ur-authkey-" + b32.EncodeToString(userId.Bytes()) + "-" + b32.EncodeToString(bytes.Repeat([]byte{0x2d}, 32)),
		clientJwt: sign(gojwt.MapClaims{"client_id": clientId.String(), "device_id": sidecar.NewId().String(), "strict_exp": true}),
	}
	options := func(built func()) *sidecarLocalOptions {
		options := wire.options(built)
		if adjust != nil {
			wired := options.adjustCoreSettings
			options.adjustCoreSettings = func(settings *sidecar.SidecarSettings) {
				wired(settings)
				adjust(settings)
			}
		}
		return options
	}
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass, settings.Instance = SidecarHostClassIos, "team-enrollment"
	first := world.openWith(t, settings, options(nil))
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	if err := first.Core().Enroll(ctx, &sidecar.SidecarEnrollCredential{AuthKey: wire.authKey}); err != nil {
		t.Fatal(err)
	}
	identity, err := awaitSidecarIdentity(ctx, first.Core())
	if err != nil || identity.NetworkId != networkId || identity.ClientId != clientId || first.Core().Paired() {
		t.Fatal("the fixture did not enroll a top-level Owner device")
	}
	awaitTestSidecarStatus(t, first, func(status sidecar.SidecarStatus) bool {
		return status.State == sidecar.SidecarStateOffline && status.Generation == identity.Generation
	})
	bootstrap, err := wire.bootstrap(ctx, first.Core(), identity)
	if err != nil {
		t.Fatal(err)
	}
	if !bootstrap.Won || !first.Core().GkmRepoKeyHeld(wire.repoId) {
		t.Fatal("the fixture did not commit the first config group and base")
	}
	if err := first.Core().TrustFirstUse(bootstrap.GenesisChain[:]); err != nil {
		t.Fatal(err)
	}
	world.close(t, first)
	logsBeforeReopen, headsBeforeReopen := wire.logs.Load(), wire.heads.Load()

	settings = DefaultSidecarSettings()
	settings.HostClass, settings.Instance = SidecarHostClassIos, "team-enrollment"
	built := make(chan struct{}, 1)
	reopen := options(func() { built <- struct{}{} })
	if backend != nil {
		reopen.backend = backend(world.stateDir)
	}
	local := world.openWith(t, settings, reopen)
	select {
	case <-built:
	case <-ctx.Done():
		t.Fatal("the enrolled SDK owner did not reopen")
	}
	follower := local.Core().ConfigFollower()
	if follower == nil || local.Core().MemberReplica() == nil {
		t.Fatal("the SDK did not attach its member replica")
	}
	config, err := follower.WaitStanding(ctx)
	if err != nil {
		t.Fatalf("the native config did not stand: %v", err)
	}
	reopenedIdentity := local.Core().Identity()
	if reopenedIdentity == nil || reopenedIdentity.SidecarId != identity.SidecarId || reopenedIdentity.Generation != identity.Generation ||
		!proto.Equal(config.Pin(), bootstrap.Pin) || !local.Core().Admitted() ||
		wire.logs.Load() <= logsBeforeReopen || wire.heads.Load() <= headsBeforeReopen {
		t.Fatal("the replica did not verify the encrypted config at its enrolled pin")
	}
	return &testTeamEnrolledOwner{wire: wire, local: local, memberId: memberId, sign: sign}
}

// An Api holding a network credential of the Owner's member, its POST refused and its GET answering members, each GET
// counted.
func (self *testTeamEnrolledOwner) api(t *testing.T, ctx context.Context, members []map[string]any) (*Api, string, *atomic.Int32) {
	t.Helper()
	api := newApi(ctx, nil, teamMemberTestApiUrl)
	t.Cleanup(func() { testingCloseAndJoin(t, "Team page API", api) })
	viewerJwt := self.sign(gojwt.MapClaims{})
	api.SetByJwt(viewerJwt)
	gets := &atomic.Int32{}
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, jwt string) ([]byte, error) {
		gets.Add(1)
		if requestUrl != teamMemberTestApiUrl+"/network/members" || jwt != viewerJwt {
			return nil, errors.New("the Team read did not use the fixture's member route")
		}
		return json.Marshal(map[string]any{"members": members})
	})
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		t.Error("the Team listing reached POST")
		return nil, errors.New("unexpected Team write")
	})
	return api, viewerJwt, gets
}

// Backs the Api's network credential with a real LocalState holding the same sign-in, as a signed-in app's is.
func backTestTeamEnrolledApi(t *testing.T, api *Api, viewerJwt string) *LocalState {
	t.Helper()
	store := newLocalState(t.Context(), t.TempDir())
	t.Cleanup(store.Close)
	if err := store.SetByJwt(viewerJwt); err != nil {
		t.Fatal(err)
	}
	api.SetNetworkCredentialStore(store)
	return store
}

// A component that hands over its namespace of the network's keychain once it attaches: a writer of the keychain a Team
// read's scope pins, through Core's public component seam.
type testTeamSecretsComponent struct {
	attached chan sidecar.SidecarSecrets
}

func (self *testTeamSecretsComponent) Name() string {
	return "team-read-test"
}

func (self *testTeamSecretsComponent) Attach(env *sidecar.SidecarEnv) error {
	select {
	case self.attached <- env.Secrets:
	default:
	}
	return nil
}

func (self *testTeamSecretsComponent) Close() {}

// The keychain namespace of a test component attached to the Owner's running generation.
func (self *testTeamEnrolledOwner) secrets(t *testing.T, ctx context.Context) sidecar.SidecarSecrets {
	t.Helper()
	component := &testTeamSecretsComponent{attached: make(chan sidecar.SidecarSecrets, 1)}
	remove, err := self.local.Core().AddComponent(component)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	select {
	case secrets := <-component.attached:
		return secrets
	case <-ctx.Done():
		t.Fatal("the test component never attached to the Owner's generation")
		return nil
	}
}

// The enrolled tests' budget: each enrolls, bootstraps and reopens a Sidecar before its reads, several waits in a row
// on a loaded machine.
var testTeamEnrolledTimeout = testingScaled(90 * time.Second)

// A read takes no lock another call holds at that instant (member_team_scope.go's Current, sidecar_team_member_reader.go's
// refusal): it answers session_changed or unavailable, publishes nothing, and its caller reads again. A test reads at
// most this many times, this long apart, before such a refusal fails it.
const testTeamEnrolledReadAttempts = 30

var testTeamEnrolledReadPause = testingScaled(100 * time.Millisecond)

// Whether an answer is the refusal a lock busy at that instant gives.
func testTeamEnrolledBusy(answer sidecarTeamMembersAnswer) bool {
	return !answer.Ok && (answer.Code == sidecarTeamCodeSessionChanged || answer.Code == sidecarTeamCodeUnavailable)
}

// Reads until an answer is not a busy refusal, at most testTeamEnrolledReadAttempts times, and answers the last one with
// the number of reads it took.
func readTestTeamEnrolled(t *testing.T, ctx context.Context, team *SidecarTeam, api *Api, expectedMemberId string, credentials ...string) (sidecarTeamMembersAnswer, int) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		data, err := team.MembersForMemberWithApi(api, expectedMemberId, "")
		answer := testTeamEnrolledAnswer(t, data, err, credentials...)
		if !testTeamEnrolledBusy(answer) || attempt == testTeamEnrolledReadAttempts {
			return answer, attempt
		}
		select {
		case <-ctx.Done():
			return answer, attempt
		case <-time.After(testTeamEnrolledReadPause):
		}
	}
}

// The OS backend, whose first commit after each hold, by the hold's writer and of the file it names, stops at its
// directory sync until the test lets it go: of keychain.ur inside the keychain's persistence gate, of sidecar.json under
// the instance's operation lock. The sidecar's own work writes both too, whenever it comes to it, and goes on.
type testTeamKeychainGate struct {
	sidecar.SidecarStoreBackend
	stateLock sync.Mutex
	armed     *testTeamKeychainHold
}

// One held commit.
type testTeamKeychainHold struct {
	// the end of the file's path; empty for keychain.ur's
	path string
	// a function the goroutine that writes stands in
	writer  string
	entered chan struct{}
	release chan struct{}
}

func newTestTeamKeychainGate(t *testing.T, stateDir string) *testTeamKeychainGate {
	t.Helper()
	backend, err := sidecar.NewSidecarOsBackend(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	return &testTeamKeychainGate{SidecarStoreBackend: backend}
}

func (self *testTeamKeychainGate) SyncDirectory(path string) error {
	hold := func() *testTeamKeychainHold {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		hold := self.armed
		if hold == nil || !strings.HasSuffix(path, cmp.Or(hold.path, "/keychain.ur")) || !testTeamStandsIn(hold.writer) {
			return nil
		}
		self.armed = nil
		return hold
	}()
	if hold != nil {
		close(hold.entered)
		<-hold.release
	}
	return self.SidecarStoreBackend.SyncDirectory(path)
}

// Whether the calling goroutine stands in function.
func testTeamStandsIn(function string) bool {
	stack := make([]byte, 64<<10)
	return strings.Contains(string(stack[:runtime.Stack(stack, false)]), function)
}

// Starts write and returns once the gate holds its keychain commit inside the keychain's persistence gate; the answer
// lets it go, as cleanup does, which then requires the write to have succeeded.
func (self *testTeamKeychainGate) hold(t *testing.T, ctx context.Context, write func() error) func() {
	t.Helper()
	return self.holdCommit(t, ctx, "/keychain.ur", write)
}

// hold for a commit of the file whose path ends in path.
func (self *testTeamKeychainGate) holdCommit(t *testing.T, ctx context.Context, path string, write func() error) func() {
	t.Helper()
	hold := &testTeamKeychainHold{
		path: path, writer: "(*testTeamKeychainGate).holdCommit", entered: make(chan struct{}), release: make(chan struct{}),
	}
	release := sync.OnceFunc(func() { close(hold.release) })
	self.stateLock.Lock()
	self.armed = hold
	self.stateLock.Unlock()
	written := make(chan error, 1)
	go func() { written <- write() }()
	t.Cleanup(func() {
		release()
		guard, cancel := context.WithTimeout(context.Background(), testTeamEnrolledTimeout)
		defer cancel()
		select {
		case err := <-written:
			if err != nil {
				t.Errorf("the held write of %s failed: %v", path, err)
			}
		case <-guard.Done():
			t.Errorf("the held write of %s never finished", path)
		}
	})
	select {
	case <-hold.entered:
	case <-ctx.Done():
		t.Fatalf("the write of %s never reached its directory sync", path)
	}
	return release
}

// One public read on its own goroutine.
func startTestTeamEnrolledRead(team *SidecarTeam, api *Api, expectedMemberId string) <-chan testTeamPageReply {
	finished := make(chan testTeamPageReply, 1)
	go func() {
		data, err := team.MembersForMemberWithApi(api, expectedMemberId, "")
		finished <- testTeamPageReply{data: data, err: err}
	}()
	return finished
}

// Watches a read startTestTeamEnrolledRead started until it waits at the core's keychain gate (true) or answers (its
// reply, false).
func awaitTestTeamKeychainWait(t *testing.T, finished <-chan testTeamPageReply) (testTeamPageReply, bool) {
	t.Helper()
	wait, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		for stack := range captureGoroutineStacks() {
			if strings.Contains(stack, "(*MemberTeamScope).waitForKeychainIdle") && strings.Contains(stack, "startTestTeamEnrolledRead") {
				return testTeamPageReply{}, true
			}
		}
		select {
		case reply := <-finished:
			return reply, false
		case <-wait.Done():
			t.Fatal("the read never waited on the held keychain write")
			return testTeamPageReply{}, false
		case <-tick.C:
		}
	}
}

// Starts reads until one waits at the core's keychain gate behind the held write and returns that read. A read that
// meets a lock busy at that instant answers at once instead, before any GET, and is started again.
func startTestTeamEnrolledHeldRead(t *testing.T, team *SidecarTeam, api *Api, expectedMemberId string, gets *atomic.Int32, credentials ...string) <-chan testTeamPageReply {
	t.Helper()
	before := gets.Load()
	for attempt := 1; ; attempt++ {
		finished := startTestTeamEnrolledRead(team, api, expectedMemberId)
		reply, waiting := awaitTestTeamKeychainWait(t, finished)
		if waiting {
			return finished
		}
		answer := testTeamEnrolledAnswer(t, reply.data, reply.err, credentials...)
		if !testTeamEnrolledBusy(answer) || gets.Load() != before || attempt == testTeamEnrolledReadAttempts {
			t.Fatalf("the read answered %q with %d GET calls before it waited on the held keychain write", answer.Code, gets.Load()-before)
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
}

// Parses a public answer and requires that it holds no credential.
func testTeamEnrolledAnswer(t *testing.T, data string, err error, credentials ...string) sidecarTeamMembersAnswer {
	t.Helper()
	var answer sidecarTeamMembersAnswer
	if err != nil || json.Unmarshal([]byte(data), &answer) != nil {
		t.Fatalf("the public read failed: %v", err)
	}
	for _, credential := range credentials {
		if strings.Contains(data, credential) {
			t.Fatal("a public answer carried a credential")
		}
	}
	return answer
}

// A public Team page uses the native member replica of a verified, locally enrolled Owner.
func TestSidecarTeamMemberReadPublishesVerifiedEnrollment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	memberId, otherMember := owner.memberId, sidecar.NewId()
	api, viewerJwt, gets := owner.api(t, ctx, []map[string]any{
		{"member_id": memberId, "role": "owner"},
		{"member_id": otherMember, "role": "admin", "pending": true},
	})
	team := owner.local.Team()
	page, reads := readTestTeamEnrolled(t, ctx, team, api, memberId.String(), viewerJwt, owner.wire.clientJwt)
	if !page.Ok || gets.Load() < 1 || reads < int(gets.Load()) || len(page.Members) != 2 {
		t.Fatalf("the verified Owner did not receive one public page, code %q, reads %d, public GET calls %d", page.Code, reads, gets.Load())
	}
	mine, other := page.Members[0], page.Members[1]
	if mine.MemberId == nil || mine.MemberId.String() != memberId.String() || !mine.Me || !mine.RoleSigned || mine.Role != "owner" ||
		other.MemberId == nil || other.MemberId.String() != otherMember.String() || other.Me || other.RoleSigned || other.Role != "admin" || !other.Pending ||
		team.currentApi() != nil {
		t.Fatal("the public page did not keep the signed role bound to the enrolled member")
	}
	before := gets.Load()
	refusal, _ := readTestTeamEnrolled(t, ctx, team, api, otherMember.String(), viewerJwt)
	if refusal.Ok || refusal.Code != sidecarTeamCodeWrongMember || gets.Load() != before {
		t.Fatal("another expected member reached the Team route")
	}
}

// With the sign-in backed by a LocalState, the first capture waits for a write in flight on the same keychain rather
// than refusing it: the read sends nothing while the write is held, and once the write lands it publishes the page. A
// read that meets a busy lock after the write lands answers a busy refusal instead, so each round holds a new write.
func TestSidecarTeamMemberReadWaitsForAKeychainWriteInFlight(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	var gate *testTeamKeychainGate
	owner := newTestTeamEnrolledOwner(t, ctx, func(stateDir string) sidecar.SidecarStoreBackend {
		gate = newTestTeamKeychainGate(t, stateDir)
		return gate
	})
	secrets := owner.secrets(t, ctx)
	api, viewerJwt, gets := owner.api(t, ctx, []map[string]any{{"member_id": owner.memberId, "role": "owner"}})
	backTestTeamEnrolledApi(t, api, viewerJwt)
	team := owner.local.Team()
	for round := 1; ; round++ {
		before := gets.Load()
		release := gate.hold(t, ctx, func() error {
			return secrets.Put("held-write", []byte{byte(round)})
		})
		finished := startTestTeamEnrolledHeldRead(t, team, api, owner.memberId.String(), gets, viewerJwt, owner.wire.clientJwt)
		if gets.Load() != before {
			t.Fatal("the read sent its GET while the keychain write was held")
		}
		release()
		reply := awaitTestSidecarCloseValue(t, finished)
		page := testTeamEnrolledAnswer(t, reply.data, reply.err, viewerJwt, owner.wire.clientJwt)
		if page.Ok {
			if gets.Load() != before+1 || len(page.Members) != 1 || !page.Members[0].Me || !page.Members[0].RoleSigned {
				t.Fatalf("the read did not publish one page once the write landed, GET calls %d", gets.Load()-before)
			}
			return
		}
		if !testTeamEnrolledBusy(page) || round == testTeamEnrolledReadAttempts {
			t.Fatalf("the read did not publish once the write landed, code %q after %d rounds", page.Code, round)
		}
	}
}

// Closing the backing store while the first capture waits on a keychain write ends the public read at once, while the
// write is still held and before any GET; a fresh store of the same sign-in then admits the next read.
func TestSidecarTeamMemberReadEndsAHeldCaptureWhenItsStoreCloses(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	var gate *testTeamKeychainGate
	owner := newTestTeamEnrolledOwner(t, ctx, func(stateDir string) sidecar.SidecarStoreBackend {
		gate = newTestTeamKeychainGate(t, stateDir)
		return gate
	})
	secrets := owner.secrets(t, ctx)
	api, viewerJwt, gets := owner.api(t, ctx, []map[string]any{{"member_id": owner.memberId, "role": "owner"}})
	store := backTestTeamEnrolledApi(t, api, viewerJwt)
	release := gate.hold(t, ctx, func() error {
		return secrets.Put("held-write", []byte("synthetic"))
	})
	team := owner.local.Team()
	finished := startTestTeamEnrolledHeldRead(t, team, api, owner.memberId.String(), gets, viewerJwt, owner.wire.clientJwt)
	store.Close()
	reply := awaitTestSidecarCloseValue(t, finished)
	refusal := testTeamEnrolledAnswer(t, reply.data, reply.err, viewerJwt, owner.wire.clientJwt)
	if refusal.Ok || refusal.Code != sidecarTeamCodeSessionChanged || len(refusal.Members) != 0 || gets.Load() != 0 {
		t.Fatalf("closing the backing store did not end the held read before its GET, code %q, GET calls %d", refusal.Code, gets.Load())
	}
	if api.GetByJwt() != viewerJwt {
		t.Fatal("the ended read changed the Api's sign-in")
	}
	release()
	backTestTeamEnrolledApi(t, api, viewerJwt)
	page, reads := readTestTeamEnrolled(t, ctx, team, api, owner.memberId.String(), viewerJwt, owner.wire.clientJwt)
	if !page.Ok || gets.Load() < 1 || reads < int(gets.Load()) || len(page.Members) != 1 || !page.Members[0].Me || !page.Members[0].RoleSigned {
		t.Fatalf("a fresh store of the same sign-in did not admit the next read, code %q, reads %d, GET calls %d", page.Code, reads, gets.Load())
	}
}
