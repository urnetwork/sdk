//go:build !ios_extension && !js && !sidecar_http && !ios && !android

package sdk

// A public name that another device of the person's own publishes, such as a cloud computer (sidecar_tls_sign_in_there.go):
// its sign-in is changed there, for the person who asks and by nobody else, and what visitors agreed to pay ends as it
// does for a name of this device.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testTlsSignInMember struct{}

func (self testTlsSignInMember) current() bool {
	return true
}

// The other device, answering as a core of a test does.
type testTlsSignInThere struct {
	*testTlsSignInCore
	asks bool
}

func (self *testTlsSignInThere) asksPerson(ctx context.Context) bool {
	return self.asks
}

// A controller whose name is published by the device there, and nothing by this one.
func newTestTlsSignInThere(t *testing.T, owner *Sidecar, there *testTlsSignInThere) (*SidecarTlsSignIn, *testTlsSignInCore, *testTlsSignInListener, *atomic.Pointer[sidecar.TlsSignInEndpoint]) {
	t.Helper()
	publisherId := sidecar.NewId()
	shown := &atomic.Pointer[sidecar.TlsSignInEndpoint]{}
	endpoint := testTlsSignInEndpoint("app.example", 443, false)
	endpoint.Publisher, endpoint.VisitorPays = &publisherId, sidecar.TlsPublishVisitorPaysAsk
	shown.Store(endpoint)
	core := &testTlsSignInCore{read: func(context.Context, string) (*sidecar.TlsSignInState, error) {
		read := *shown.Load()
		return &sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{&read}}, nil
	}}
	settings := defaultSidecarTlsSignInSettings()
	settings.RefreshInterval, settings.ChargesEndWait = 0, 0
	signIn := newSidecarTlsSignIn(t.Context(), owner, core, newTestTlsSignInNetwork(credentialTestNetworkId).current, settings)
	signIn.there = func(member sidecarViewMember, id sidecar.Id) sidecarTlsSignInThereDevice {
		if id != publisherId || member != (testTlsSignInMember{}) {
			t.Errorf("asked %s for %v", id, member)
		}
		return there
	}
	t.Cleanup(signIn.close)
	listener := &testTlsSignInListener{signIn: signIn, states: make(chan string, 32)}
	t.Cleanup(signIn.AddListener(listener).Close)
	testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool { return len(state.Endpoints) == 1 })
	return signIn, core, listener, shown
}

func TestSidecarTlsSignInIsChangedOnTheDeviceThatPublishes(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(`{"sites":[]}`), nil })
	var ended atomic.Int64
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		ended.Add(1)
		return []byte(`{"grant_ids":[]}`), nil
	})
	apps, _ := testConnectedApps(t, ctx, credentialTestNetworkId)
	t.Cleanup(apps.holdApi(api))

	approved := false
	there := &testTlsSignInThere{testTlsSignInCore: &testTlsSignInCore{refile: func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) {
		if !approved {
			return &sidecarTlsSignInRefile{approvalId: "a1"}, nil
		}
		return &sidecarTlsSignInRefile{grantId: "ab12", serverNames: []string{"app.example"}, port: 443, chargesToEnd: call.visitorPays == sidecar.TlsPublishVisitorPaysOff}, nil
	}}}
	signIn, core, listener, shown := newTestTlsSignInThere(t, &Sidecar{connectedApps: apps}, there)
	name := shown.Load().Name

	// nobody is named who asks: that device is not reached
	text, err := signIn.SetSignIn(name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysAsk)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeNotPublisher)

	change := func(visitorsPay string) (string, error) {
		return signIn.setSignIn(t.Context(), testTlsSignInMember{}, name, sidecar.TlsPublishAudienceMembers, visitorsPay)
	}
	text, err = change(sidecar.TlsPublishVisitorPaysOff)
	if answer := testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeApprovalPending); answer.ApprovalId != "a1" || ended.Load() != 0 {
		t.Fatalf("before the approval: %+v, api asked %d times", answer, ended.Load())
	}
	approved = true
	text, err = change(sidecar.TlsPublishVisitorPaysOff)
	if answer := testTlsSignInAnswerOf(t, text, err, true, ""); answer.SignIn != sidecarTlsSignInSaved || !answer.ChargesEnded || ended.Load() != 1 {
		t.Fatalf("once approved: %+v, api asked %d times", answer, ended.Load())
	}
	want := testTlsSignInRefileCall{network: credentialTestNetworkId, name: name, audience: sidecar.TlsPublishAudienceMembers, visitorPays: sidecar.TlsPublishVisitorPaysOff}
	if refiles, grants := there.refilesTaken(); !slices.Equal(refiles, []testTlsSignInRefileCall{want, want}) || !slices.Equal(grants, []string{"ab12"}) {
		t.Errorf("the device was asked %+v, and told of %v", refiles, grants)
	}
	if refiles, grants := core.refilesTaken(); len(refiles) != 0 || len(grants) != 0 {
		t.Errorf("this device's own was changed: %+v, %v", refiles, grants)
	}

	// the network's rules let another publish it too: which one has it is not known
	several := *shown.Load()
	several.Publisher = nil
	shown.Store(&several)
	signIn.Refresh()
	testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool {
		return len(state.Endpoints) == 1 && state.Endpoints[0].Publisher == nil
	})
	text, err = change(sidecar.TlsPublishVisitorPaysAsk)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeNotPublisher)
}

// Only the device that publishes the name knows whether what visitors agreed to pay has ended. A screen that opens hears
// it, unless asking would ask the person for something.
func TestSidecarTlsSignInHearsOfChargesOnThePublisher(t *testing.T) {
	for _, asks := range []bool{false, true} {
		pending := testTlsSignInEndpoint("app.example", 443, true)
		pending.VisitorPays, pending.ChargesPending = sidecar.TlsPublishVisitorPaysOff, true
		there := &testTlsSignInThere{asks: asks, testTlsSignInCore: &testTlsSignInCore{read: func(context.Context, string) (*sidecar.TlsSignInState, error) {
			return &sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{pending}}, nil
		}}}
		signIn, _, listener, shown := newTestTlsSignInThere(t, nil, there)

		// visitors are asked to pay, so nothing is left to end
		signIn.readPublisher(t.Context(), testTlsSignInMember{}, pending.Name)
		if reads := there.readsOf(); len(reads) != 0 {
			t.Fatalf("read %v", reads)
		}
		off := *shown.Load()
		off.VisitorPays = sidecar.TlsPublishVisitorPaysOff
		shown.Store(&off)
		signIn.Refresh()
		testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool {
			return len(state.Endpoints) == 1 && state.Endpoints[0].VisitorPays == sidecar.TlsPublishVisitorPaysOff
		})
		signIn.readPublisher(t.Context(), testTlsSignInMember{}, pending.Name)
		if asks {
			if reads := there.readsOf(); len(reads) != 0 {
				t.Errorf("a screen that opens asked the person: %v", reads)
			}
			continue
		}
		testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool {
			return len(state.Endpoints) == 1 && state.Endpoints[0].ChargesPending
		})
	}
}

// The change crosses the person's own link to the harness of the device, which is let go of with the answer, and the
// device's refusal comes back as this device's own would.
func TestSidecarTlsSignInAsksThePublishersHarness(t *testing.T) {
	enclaveId, deviceId := sidecar.NewId(), sidecar.NewId()
	approvalId := sidecar.NewId()
	endpoint := testTlsSignInEndpoint("app.example", 443, false)
	for _, each := range []struct {
		name      string
		publisher sidecar.Id
		harness   string
		reply     *sidecar.HarnessNamesReply
		err       error
		want      error
		code      string
	}{
		{name: "a cloud computer", publisher: enclaveId, harness: "enclave:work", reply: &sidecar.HarnessNamesReply{Answer: json.RawMessage(`{"approval_id":"` + approvalId.String() + `"}`)}},
		{name: "a device", publisher: deviceId, harness: "device:" + deviceId.String(), reply: &sidecar.HarnessNamesReply{Answer: json.RawMessage(`{"approval_id":"` + approvalId.String() + `"}`)}},
		{name: "it publishes the name no more", publisher: enclaveId, harness: "enclave:work", reply: &sidecar.HarnessNamesReply{Refusal: sidecar.HarnessNamesRefusalAbsent}, want: sidecar.ErrTlsPublishAbsent, code: sidecarTlsSignInCodeNotPublisher},
		{name: "a publication that takes no change", publisher: enclaveId, harness: "enclave:work", reply: &sidecar.HarnessNamesReply{Refusal: sidecar.HarnessNamesRefusalRefused}, want: sidecar.ErrTlsRefileRefused, code: sidecarTlsSignInCodeRefused},
		{name: "settings it can't have", publisher: enclaveId, harness: "enclave:work", reply: &sidecar.HarnessNamesReply{Refusal: sidecar.HarnessNamesRefusalInvalid}, want: sidecar.ErrTlsPublishInvalid, code: sidecarTlsSignInCodeInvalid},
		{name: "a refusal of a newer device", publisher: enclaveId, harness: "enclave:work", reply: &sidecar.HarnessNamesReply{Refusal: "later"}, want: sidecar.ErrTlsPublishUnavailable, code: sidecarTlsSignInCodeUnavailable},
		{name: "an answer that is none", publisher: enclaveId, harness: "enclave:work", reply: &sidecar.HarnessNamesReply{Answer: json.RawMessage(`{}`)}, want: errSidecarTlsSignInAnswer, code: sidecarTlsSignInCodeUnavailable},
		{name: "an older one", publisher: enclaveId, harness: "enclave:work", err: sidecar.ErrHarnessNamesOutdated, want: sidecar.ErrHarnessNamesOutdated, code: SidecarThreadLinkOlder},
		{name: "one that is gone", publisher: enclaveId, harness: "enclave:work", err: sidecar.ErrRemoteHarnessUnavailable, want: sidecar.ErrRemoteHarnessUnavailable, code: SidecarThreadLinkNotAnswering},
	} {
		asked := []string{}
		call := func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
			if view != nil && view.name != each.harness {
				t.Errorf("%s: %s of %s", each.name, operation, view.name)
			}
			asked = append(asked, operation)
			switch operation {
			case "manage":
				return &sidecar.HarnessRemoteReply{View: "v1"}, nil
			case sidecar.HarnessRemoteNames:
				names, isNames := body.(*sidecar.HarnessNamesCall)
				params := &sidecarControlTlsSetSignInParams{}
				if !isNames || view.handle != "v1" || names.Method != "tls.set_sign_in" || json.Unmarshal(names.Params, params) != nil ||
					*params != (sidecarControlTlsSetSignInParams{Network: "n1", Name: endpoint.Name, Audience: "invited", VisitorPays: "ask", OpenRoutes: true}) {
					t.Errorf("%s: asked %+v on %q", each.name, body, view.handle)
				}
				if each.err != nil {
					return nil, each.err
				}
				return &sidecar.HarnessRemoteReply{Names: each.reply}, nil
			case "unmanage":
				return &sidecar.HarnessRemoteReply{}, nil
			}
			return nil, sidecar.ErrRemoteHarnessUnavailable
		}
		there := &sidecarTlsSignInThere{publisherId: each.publisher, callerOf: func() (*sidecarHarnessCaller, error) {
			return &sidecarHarnessCaller{ctx: t.Context(), joinsDevices: true, call: call, open: call, enclaves: func(context.Context) ([]*sidecar.EnclaveSummary, error) {
				return []*sidecar.EnclaveSummary{{Name: "new"}, {Name: "work", SidecarId: &enclaveId}}, nil
			}}, nil
		}}
		if asks := there.asksPerson(t.Context()); asks != (each.publisher == deviceId) {
			t.Errorf("%s asks the person: %t", each.name, asks)
		}
		refile, err := there.setSignIn(t.Context(), "n1", endpoint, "invited", "ask", true)
		if !errors.Is(err, each.want) || (each.want == nil) != (refile != nil) || refile != nil && refile.approvalId != approvalId.String() {
			t.Errorf("%s: %+v, %v", each.name, refile, err)
		}
		if err != nil {
			if code, _ := sidecarTlsSignInRefusalOf(err); code != each.code {
				t.Errorf("%s: told as %s", each.name, code)
			}
		}
		asked = slices.DeleteFunc(asked, func(operation string) bool { return operation == "list" })
		if !slices.Equal(asked, []string{"manage", sidecar.HarnessRemoteNames, "unmanage"}) {
			t.Errorf("%s: asked %v", each.name, asked)
		}
	}
}

// A browser's passkey that is missing or was not given ends a save, and the screen says which.
func TestSidecarTlsSignInSaysWhyTheKeyDidNotConfirm(t *testing.T) {
	for err, want := range map[error]string{
		errors.Join(sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner): SidecarSaveNoKey,
		sidecar.ErrSidecarActPresence:                                          SidecarSaveNotConfirmed,
	} {
		if code, _ := sidecarTlsSignInRefusalOf(err); code != want {
			t.Errorf("%v is told as %s", err, code)
		}
	}
}
