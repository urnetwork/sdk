//go:build !ios_extension && !js && !ios && !android

package sdk

// A person's saves over the paired daemon (sidecar_config_save.go): each takes a session of its own, and is given up
// neither by the app nor by the daemon while the daemon's request waits with an end of its own.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A daemon whose signing calls all wait until the test lets them go on, each session told so, as ur daemon tells it
// (sidecar.DaemonNotifyRequestWaits).
type testWaitingDaemon struct {
	socketPath string
	listener   net.Listener
	serving    sync.WaitGroup
	// a method each time its call begins to wait
	began chan string
	// closed once the waits are over
	release chan struct{}
	// set before the first session: the answers of the methods that take more than an empty one, by method
	results map[string]string
	// set before the first session: the daemon says nothing of its waits, as one that hangs
	silent bool

	stateLock sync.Mutex
	conns     []net.Conn
}

func startTestWaitingDaemon(t *testing.T) *testWaitingDaemon {
	t.Helper()
	daemon := &testWaitingDaemon{socketPath: testRemoteSocketPath(t), began: make(chan string, 64), release: make(chan struct{})}
	listener, err := net.Listen("unix", daemon.socketPath)
	if err != nil {
		t.Fatal(err)
	}
	daemon.listener = listener
	daemon.serving.Add(1)
	go func() {
		defer daemon.serving.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				daemon.stateLock.Lock()
				defer daemon.stateLock.Unlock()
				daemon.conns = append(daemon.conns, conn)
			}()
			daemon.serving.Add(1)
			go func() {
				defer daemon.serving.Done()
				defer conn.Close()
				daemon.serve(conn)
			}()
		}
	}()
	return daemon
}

// Ends the daemon and every session.
func (self *testWaitingDaemon) stop() {
	self.listener.Close()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for _, conn := range self.conns {
			conn.Close()
		}
	}()
	self.serving.Wait()
}

// One session: the hello, then its calls one at a time.
func (self *testWaitingDaemon) serve(conn net.Conn) {
	reader := bufio.NewReader(conn)
	if _, err := reader.ReadBytes('\n'); err != nil {
		return
	}
	if _, err := fmt.Fprintf(conn, "{\"ur_local\":1,\"version\":%q}\n", testRemoteDaemonVersion); err != nil {
		return
	}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		request := testRemoteDaemonRequest{}
		if err := json.Unmarshal(line, &request); err != nil {
			return
		}
		result := "{}"
		switch request.Method {
		case "synthetic.read":
		case sidecarControlMethodDevicesRevokeBegin, sidecarControlMethodApprovalsDecideBegin, sidecarControlMethodStoragePairBegin,
			sidecarControlMethodTeamRolesChangeBegin, sidecarControlMethodTeamChangesSignBegin:
			result = fmt.Sprintf("{\"act_id\":%q}", sidecar.NewId())
		default:
			switch request.Method {
			case sidecarControlMethodTlsSetRoutes, sidecarControlMethodTlsSetInvites:
				result = fmt.Sprintf("{\"rules\":%q}", sidecar.TlsSignInRulesSaved)
			case sidecarControlMethodTlsSetSignIn:
				result = "{\"publish\":{\"server_names\":[\"app.example\"],\"grant_id\":\"synthetic\"},\"port\":443}"
			}
			if answer, ok := self.results[request.Method]; ok {
				result = answer
			}
			if !self.silent {
				fmt.Fprintf(conn, "{\"jsonrpc\":\"2.0\",\"method\":%q,\"params\":{\"waiting\":true}}\n", sidecar.DaemonNotifyRequestWaits)
			}
			self.began <- request.Method
			<-self.release
			if !self.silent {
				fmt.Fprintf(conn, "{\"jsonrpc\":\"2.0\",\"method\":%q,\"params\":{\"waiting\":false}}\n", sidecar.DaemonNotifyRequestWaits)
			}
		}
		if _, err := fmt.Fprintf(conn, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", request.Id, result); err != nil {
			return
		}
	}
}

// The daemon's side of the public names' sign-in, whose reads the test answers itself: only the writes wait.
type testTlsSignInWritesCore struct {
	sidecarTlsSignInCore
	read func(context.Context, string) (*sidecar.TlsSignInState, error)
}

func (self *testTlsSignInWritesCore) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	return self.read(ctx, network)
}

// What a screen's call says went wrong: its error, or its JSON answer that is not ok.
func testScreenRefusal(text string, err error) error {
	if err != nil {
		return err
	}
	answer := struct {
		Ok bool `json:"ok"`
	}{}
	if err := json.Unmarshal([]byte(text), &answer); err != nil {
		return err
	}
	if !answer.Ok {
		return fmt.Errorf("it answered %s", text)
	}
	return nil
}

// Every save of a network's config, a role or a name, every act the daemon may ask the person about, and every erasure of
// their runs, which waits for the log, goes on a session of its own: all of them wait at once, a read of the app's answers
// meanwhile, and past CallTimeout each is still answered, once its wait ended, through the bounds the app's screens call it
// in.
func TestSavesOutlastTheCallTimeoutOnSessionsOfTheirOwn(t *testing.T) {
	daemon := startTestWaitingDaemon(t)
	callTimeout := testingScaled(2 * time.Second)
	settings := defaultSidecarRemoteSettings()
	settings.CallTimeout = callTimeout
	ctx, cancel := context.WithCancel(context.Background())
	remote := newSidecarRemoteBackend(ctx, sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion), settings, nil, nil)
	released := sync.OnceFunc(func() { close(daemon.release) })
	defer func() {
		cancel()
		remote.close()
		released()
		daemon.stop()
	}()

	team := &SidecarTeam{ctx: ctx, settings: &sidecarTeamSettings{CallTimeout: callTimeout}}
	teamCore := &sidecarTeamRemoteCore{remote: remote}
	within := func(bounded func() (context.Context, context.CancelFunc), call func(ctx context.Context) error) func() error {
		return func() error {
			callCtx, cancel := bounded()
			defer cancel()
			return call(callCtx)
		}
	}
	inTeam := func(call func(ctx context.Context) error) func() error { return within(team.callCtx, call) }
	signing := func(call func(ctx context.Context) error) func() error { return within(team.signCtx, call) }
	awaited := func(answer func(callback connect.ApiCallback[error])) error {
		answers := make(chan error, 1)
		answer(connect.NewApiCallback[error](func(result error, err error) {
			if err == nil {
				err = result
			}
			answers <- err
		}))
		return <-answers
	}
	approvals := &SidecarApprovals{ctx: ctx, settings: &sidecarApprovalsSettings{CallTimeout: callTimeout}}
	approvalsRemote := &sidecarApprovalsRemoteBackend{remote: remote}
	inApprovals := func(call func(ctx context.Context) error) func() error {
		return func() error {
			return awaited(func(callback connect.ApiCallback[error]) { sidecarApprovalsAnswer(approvals, call, callback) })
		}
	}
	mail := &SidecarMail{ctx: ctx, settings: &sidecarMailSettings{CallTimeout: callTimeout}}
	mailRemote := &sidecarMailRemoteBackend{remote: remote}
	mail.backend = mailRemote
	inMail := func(call func(ctx context.Context) error) func() error {
		return func() error {
			return awaited(func(callback connect.ApiCallback[error]) { sidecarMailAnswer(mail, call, callback) })
		}
	}
	storage := &SidecarStorage{ctx: ctx, settings: &sidecarStorageSettings{CallTimeout: callTimeout}}
	storageRemote := &sidecarStorageRemoteBackend{remote: remote}
	tlsEndpoint := testTlsSignInEndpoint("app.example", 443, true)
	tlsSettings := defaultSidecarTlsSignInSettings()
	tlsSettings.CallTimeout, tlsSettings.RefreshInterval = callTimeout, 0
	tls := newSidecarTlsSignIn(ctx, nil, &testTlsSignInWritesCore{
		sidecarTlsSignInCore: &sidecarTlsSignInRemoteCore{remote: remote},
		read:                 testTlsSignInRead(&sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{tlsEndpoint}}),
	}, newTestTlsSignInNetwork("network-a").current, tlsSettings)
	defer tls.close()
	tlsListener := &testTlsSignInListener{signIn: tls, states: make(chan string, 32)}
	defer tls.AddListener(tlsListener).Close()
	testAwaitTlsSignIn(t, tlsListener.states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, tlsEndpoint.Name) })
	compute := &sidecarComputeArgs{ctx: ctx, remote: remote}
	harness := &SidecarHarness{args: compute}
	memory := newSidecarDisclosureMemory()
	memory.idShowns["synthetic"] = &sidecarDisclosureShown{version: 1, locale: "en"}

	saves := map[string]func() error{
		sidecarControlMethodAdminMemberHold: signing(func(ctx context.Context) error {
			_, err := teamCore.holdMemberRemoval(ctx, sidecar.NewId(), "", false)
			return err
		}),
		sidecarControlMethodAdminMemberAct: signing(func(ctx context.Context) error {
			_, err := teamCore.fileMemberRemoval(ctx, &sidecarControlMemberRevokeParams{HoldId: "held"})
			return err
		}),
		sidecarControlMethodAdminMemberStatement: signing(func(ctx context.Context) error {
			_, err := teamCore.signMemberAct(ctx, sidecarTeamActSuspend, sidecar.NewId(), nil)
			return err
		}),
		sidecarControlMethodAdminDelegationRevoke: signing(func(ctx context.Context) error {
			_, err := teamCore.endPreApproval(ctx, []byte("a pre-approval"))
			return err
		}),
		sidecarControlMethodTeamRolesChangeFinish: signing(func(ctx context.Context) error {
			_, err := teamCore.signRole(ctx, sidecar.NewId(), SidecarTeamRoleMember, "", "a plan", false)
			return err
		}),
		sidecarControlMethodTeamChangesSignFinish: signing(func(ctx context.Context) error {
			_, err := teamCore.signTeamChange(ctx, "a proposal", SidecarTeamChangeRoles, nil, "what it says")
			return err
		}),
		sidecarControlMethodAdminAuthKeyName: inTeam(func(ctx context.Context) error {
			return teamCore.nameAuthKey(ctx, sidecar.NewId(), nil, "CI runners")
		}),
		sidecarControlMethodAclPush: inTeam(func(ctx context.Context) error {
			_, err := teamCore.savePolicy(ctx, &sidecar.AclPolicyRequest{})
			return err
		}),
		sidecarControlMethodTlsSetRoutes: func() error {
			return testScreenRefusal(tls.SetRoutes(tlsEndpoint.Name, `[{"prefix":"/","mode":"required"}]`))
		},
		sidecarControlMethodTlsSetInvites: func() error {
			return testScreenRefusal(tls.SetInvites(tlsEndpoint.Name, `["visitor@mail.example"]`))
		},
		sidecarControlMethodTlsSetSignIn: func() error {
			return testScreenRefusal(tls.SetSignIn(tlsEndpoint.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff))
		},
		sidecarControlMethodDevicesName: inApprovals(func(ctx context.Context) error {
			_, err := approvalsRemote.nameDevice(ctx, sidecar.NewId(), "phone")
			return err
		}),
		sidecarControlMethodDevicesRevokeFinish: inApprovals(func(ctx context.Context) error {
			_, err := approvalsRemote.revoke(ctx, sidecar.NewId(), &sidecarRevokeChoice{}, nil)
			return err
		}),
		sidecarControlMethodApprovalsDecideFinish: inApprovals(func(ctx context.Context) error {
			item := &SidecarApprovalItem{ApprovalId: NewId(), source: sidecarApprovalSourceAuthority}
			_, err := approvalsRemote.decide(ctx, item, "approve", nil, nil)
			return err
		}),
		sidecarControlMethodIndexerDesignate: inMail(func(ctx context.Context) error { return mailRemote.setReceiverEnabled(ctx, true) }),
		sidecarControlMethodIndexerRetire:    inMail(func(ctx context.Context) error { return mailRemote.setReceiverEnabled(ctx, false) }),
		sidecarControlMethodIdGroupCreate: func() error {
			return testScreenRefusal(mail.Book().CreateGroup(`{"local_part":"crew"}`))
		},
		sidecarControlMethodStoragePairFinish: func() error {
			answers := make(chan error, 1)
			storage.run1(func(err error) { answers <- err }, func(ctx context.Context) error {
				_, err := storageRemote.presenceAct(ctx, sidecarControlMethodStoragePairBegin, &sidecarControlStoragePairParams{},
					sidecarControlMethodStoragePairFinish, nil)
				answers <- err
				return nil
			})
			return <-answers
		},
		sidecarControlMethodHarnessRunsPrune: func() error {
			_, err := harness.Prune(`{"entries":["` + sidecar.NewId().String() + `"]}`)
			return err
		},
		sidecarControlMethodHarnessRunsExpire: func() error {
			_, err := harness.ExpireOldestBlobs("")
			return err
		},
		sidecarControlMethodDisclosureAckNetwork:    func() error { return ackSidecarNetworkDisclosure(compute, memory, "synthetic") },
		sidecarControlMethodDisclosureRemoveNetwork: func() error { return removeSidecarNetworkDisclosure(compute, memory, "synthetic") },
	}
	type ending struct {
		method string
		err    error
	}
	endings := make(chan ending, len(saves))
	for method, save := range saves {
		go func() { endings <- ending{method: method, err: save()} }()
	}
	waiting := map[string]bool{}
	for len(waiting) < len(saves) {
		select {
		case method := <-daemon.began:
			waiting[method] = true
		case ended := <-endings:
			t.Fatalf("%s ended while its request waited and %d of %d saves had begun: %v", ended.method, len(waiting), len(saves), ended.err)
		}
	}
	for method := range saves {
		if !waiting[method] {
			t.Errorf("the daemon was not asked %s", method)
		}
	}
	if err := remote.call(ctx, "synthetic.read", nil, false, &struct{}{}); err != nil {
		t.Fatalf("a read while the saves wait: %v", err)
	}
	select {
	case <-time.After(callTimeout + callTimeout/2):
	case ended := <-endings:
		t.Fatalf("%s was given up while its request waited: %v", ended.method, ended.err)
	}
	released()
	for range saves {
		if ended := <-endings; ended.err != nil {
			t.Errorf("%s, whose request waited past CallTimeout: %v", ended.method, ended.err)
		}
	}
}
