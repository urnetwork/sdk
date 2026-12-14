//go:build !ios_extension && !js

package sdk

// Support's state as the apps follow it (sidecar_support_state.go; AN-38, AN-40, AN-50), on the enrolled fixture, or
// the admitted one where Send must get past the release gate, through both backends: the local core, and a daemon
// answering each method from the same core as ur daemon's handlers do (testSupportLiveMethods): each of State's
// reasons, told by State, the state listener and Wake's Code; off told apart from out of reach on a first visit; Send's
// refusals as fields over the core's real scan and limits; and a change of the settings told to both listeners.
// Synthetic values only: the policy names a host no call reaches, as the token source answers nothing until the client
// closes, so no pass leaves the process; the secret has a test token's shape.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The policy's host, a name no test reaches: the held token stops every pass before it asks.
const testSupportStateHost = "support.test.invalid"

// A token shaped as the redactor's github-pat rule matches, synthetic.
const testSupportStateSecret = "ghp_" + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"

// The verified policy's support line, naming testSupportStateHost.
type testSupportStatePolicy struct{}

func (testSupportStatePolicy) SupportLine() (*sidecar.SupportPolicyLine, error) {
	return &sidecar.SupportPolicyLine{Host: testSupportStateHost}, nil
}

// A token source that answers only once its call's context ends: State reads a token as there, and no pass gets past
// asking for it, so nothing is posted or read.
type testSupportHeldToken struct{}

func (testSupportHeldToken) SupportToken(ctx context.Context) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

// support:urnetwork's disclosure at version current, acknowledged at acknowledged.
type testSupportStateDisclosure struct {
	current      uint32
	acknowledged uint32
}

func (self testSupportStateDisclosure) SupportDisclosure() (*sidecar.SupportDisclosureState, error) {
	return &sidecar.SupportDisclosureState{Current: self.current, Acknowledged: self.acknowledged}, nil
}

// The release's switch on, as G-SUP-service will set it.
func testSupportServiceOn(settings *sidecar.SupportSettings) {
	settings.ServiceEnabled = true
}

// A local Sidecar whose device stands admitted to its network: the Team fixture's signed Owner, reopened at its first
// config, its core's support settings adjusted first where adjust is given. Send and the outbox's pass write under the
// verified signed member a page reads (support_reading.go), which an enrolled device without a standing config lacks,
// so a test of what Send queues or refuses after the release gate runs here. The reopened core's enrollment and
// keychain steps still hold the store scope's locks a while after the fixture answers, longer on a loaded machine
// than a person's call waits, so the fixture's calls take the scope for up to testSupportAdmittedScopeWait.
func newTestSupportAdmittedSidecarWith(t *testing.T, adjust func(settings *sidecar.SupportSettings)) *Sidecar {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	t.Cleanup(cancel)
	owner := newTestTeamEnrolledOwnerWith(t, ctx, nil, func(settings *sidecar.SidecarSettings) {
		support := settings.Support
		support.ScopeAttemptCount = max(support.ScopeAttemptCount, int(testSupportAdmittedScopeWait/max(support.ScopeRetryInterval, time.Millisecond)))
		if adjust != nil {
			adjust(support)
		}
	})
	return owner.local
}

// How long the admitted fixture's support calls try a busy store scope in all.
var testSupportAdmittedScopeWait = testingScaled(10 * time.Second)

// The sources that close each of State's gates in turn, the open one last; the ones a pass ends at quickly come before
// the held token, which holds the loop's pass until the client closes.
func testSupportStateSteps() []struct {
	reason  string
	sources *sidecar.SupportSources
} {
	on := &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true}
	acknowledged := testSupportStateDisclosure{current: 1, acknowledged: 1}
	return []struct {
		reason  string
		sources *sidecar.SupportSources
	}{
		{reason: "no_host", sources: &sidecar.SupportSources{Disclosures: acknowledged, Network: on}},
		{reason: "no_token", sources: &sidecar.SupportSources{Policy: testSupportStatePolicy{}, Disclosures: acknowledged, Network: on}},
		{reason: "support_off", sources: &sidecar.SupportSources{
			Policy: testSupportStatePolicy{}, Disclosures: acknowledged, Tokens: testSupportHeldToken{},
			Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOff},
		}},
		{reason: "paused", sources: &sidecar.SupportSources{
			Policy: testSupportStatePolicy{}, Disclosures: acknowledged, Tokens: testSupportHeldToken{},
			Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true, Paused: true},
		}},
		{reason: "", sources: &sidecar.SupportSources{Policy: testSupportStatePolicy{}, Disclosures: acknowledged, Tokens: testSupportHeldToken{}, Network: on}},
	}
}

// State's JSON for a first visit's reason: open only with none, never yet reached.
func testSupportStateJson(reason string) string {
	return `{"v":1,"open":` + strconv.FormatBool(reason == "") + `,"reason":"` + reason + `","reached":false,"reached_at_ms":0}`
}

// A state listener's changes, each its JSON.
type testSupportStateListener struct {
	stateLock sync.Mutex
	changes   []string
	heard     chan struct{}
}

func newTestSupportStateListener() *testSupportStateListener {
	return &testSupportStateListener{heard: make(chan struct{}, 1)}
}

func (self *testSupportStateListener) OnStateChanged(stateJson string) {
	self.stateLock.Lock()
	self.changes = append(self.changes, stateJson)
	self.stateLock.Unlock()
	select {
	case self.heard <- struct{}{}:
	default:
	}
}

// The latest change, once ok holds for it.
func (self *testSupportStateListener) await(t *testing.T, what string, ok func(change *sidecarSupportState) bool) *sidecarSupportState {
	t.Helper()
	deadline := time.After(testingScaled(30 * time.Second))
	for {
		self.stateLock.Lock()
		latest := ""
		if 0 < len(self.changes) {
			latest = self.changes[len(self.changes)-1]
		}
		self.stateLock.Unlock()
		if latest != "" {
			change := &sidecarSupportState{}
			if err := json.Unmarshal([]byte(latest), change); err != nil {
				t.Fatalf("%s: a change that does not decode: %s", what, latest)
			}
			if ok(change) {
				return change
			}
		}
		select {
		case <-self.heard:
		case <-deadline:
			t.Fatalf("%s: the state listener heard %v", what, self.taken())
		}
	}
}

func (self *testSupportStateListener) taken() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.changes...)
}

// A wake's one answer.
func testSupportWake(t *testing.T, support *SidecarSupport) *SidecarResult {
	t.Helper()
	callback := &testSupportWakeCallback{answered: make(chan *SidecarResult, 1)}
	support.Wake(callback)
	return callback.await(t)
}

// The local Sidecar's core support client, and Support() on its local backend and on a remote backend whose daemon
// answers from that client; each Wake gives up after a short wait, as the held token never lets a pass end.
func newTestSupportBackends(t *testing.T, local *Sidecar) (*sidecar.SupportClient, map[string]*SidecarSupport) {
	t.Helper()
	client, err := local.Core().Support()
	if err != nil {
		t.Fatal(err)
	}
	daemon := newTestSupportDaemon(map[string]any{})
	daemon.live = testSupportLiveMethods(client)
	backends := map[string]*SidecarSupport{"local": local.Support(), "remote": (&Sidecar{remote: daemon}).Support()}
	for _, support := range backends {
		support.settings.WakeTimeout = testingScaled(200 * time.Millisecond)
	}
	return client, backends
}

// Each of State's reasons reaches the app the same three ways on both backends: State's JSON, the state listener's
// change, and Wake's Code, which is empty only once support is open (the local wake then could not reach the service,
// the remote one reads on the daemon's own push).
func TestSidecarSupportStateTellsEachReasonOnBothBackends(t *testing.T) {
	off := newTestSupportEnrolledSidecarWith(t, nil)
	_, offBackends := newTestSupportBackends(t, off)
	local := newTestSupportEnrolledSidecarWith(t, testSupportServiceOn)
	client, backends := newTestSupportBackends(t, local)
	listeners := map[string]*testSupportStateListener{}
	for name, support := range backends {
		listener := newTestSupportStateListener()
		sub, err := support.AddStateListener(listener)
		if err != nil {
			t.Fatalf("%s AddStateListener: %v", name, err)
		}
		defer sub.Close()
		listeners[name] = listener
	}
	for name, support := range offBackends {
		state, err := support.State()
		if err != nil || state != testSupportStateJson("release_off") {
			t.Fatalf("%s State with the switch off: %s, %v", name, state, err)
		}
		if result := testSupportWake(t, support); result.Ok || result.Code != "release_off" || result.Message != sidecar.ErrSupportUnavailable.Error() {
			t.Fatalf("%s Wake with the switch off: %+v", name, result)
		}
		listener := newTestSupportStateListener()
		sub, err := support.AddStateListener(listener)
		if err != nil {
			t.Fatal(err)
		}
		listener.await(t, name+" release_off", func(change *sidecarSupportState) bool {
			return change.State != nil && change.State.Reason == sidecar.SupportStateReleaseOff
		})
		sub.Close()
	}
	for _, step := range testSupportStateSteps() {
		client.SetSources(step.sources)
		for name, support := range backends {
			heard := listeners[name].await(t, name+" "+step.reason, func(change *sidecarSupportState) bool {
				return change.State != nil && string(change.State.Reason) == step.reason
			})
			if encoded, _ := json.Marshal(heard.State); string(encoded) != testSupportStateJson(step.reason) {
				t.Errorf("%s heard the state %s at %q", name, encoded, step.reason)
			}
			state, err := support.State()
			if err != nil || state != testSupportStateJson(step.reason) {
				t.Errorf("%s State at %q: %s, %v", name, step.reason, state, err)
			}
			result := testSupportWake(t, support)
			switch {
			case step.reason != "":
				if result.Ok || result.Code != step.reason || result.Message == "" {
					t.Errorf("%s Wake at %q: %+v", name, step.reason, result)
				}
			case name == "local":
				// open but not reached: the message would wait in the outbox
				if result.Ok || result.Code != "" {
					t.Errorf("local Wake while open: %+v", result)
				}
			default:
				if !result.Ok || result.Value != "0" {
					t.Errorf("remote Wake while open: %+v", result)
				}
			}
		}
	}
}

// On a first visit, with no conversation yet, an app tells support that is off from support it could not reach: off
// is reason release_off on State, Wake and Send alike, and nothing may be written; out of reach is open with no
// reason and not reached, Wake failing with no code, and a message the person writes waits in the outbox.
func TestSidecarSupportFirstVisitTellsOffFromOutOfReach(t *testing.T) {
	off := newTestSupportEnrolledSidecarWith(t, nil)
	_, offBackends := newTestSupportBackends(t, off)
	reachable := newTestSupportAdmittedSidecarWith(t, testSupportServiceOn)
	client, reachableBackends := newTestSupportBackends(t, reachable)
	steps := testSupportStateSteps()
	client.SetSources(steps[len(steps)-1].sources)
	released := `{"refusal":"release_off","detail":` + strconv.Quote(sidecar.ErrSupportUnavailable.Error()) +
		`,"refused":{"code":"release_off","reason":"release_off"}}`
	for name, support := range offBackends {
		if state, err := support.State(); err != nil || state != testSupportStateJson("release_off") {
			t.Errorf("%s off: State %s, %v", name, state, err)
		}
		if result := testSupportWake(t, support); result.Ok || result.Code != "release_off" {
			t.Errorf("%s off: Wake %+v", name, result)
		}
		if answer, err := support.Send(`{"text":"the VPN drops after sleep"}`); err != nil || answer != released {
			t.Errorf("%s off: Send %s, %v", name, answer, err)
		}
		if conversation, err := support.Conversation(""); err != nil || conversation != `{"items":[]}` {
			t.Errorf("%s off: Conversation %s, %v", name, conversation, err)
		}
	}
	for name, support := range reachableBackends {
		if state, err := support.State(); err != nil || state != testSupportStateJson("") {
			t.Errorf("%s out of reach: State %s, %v", name, state, err)
		}
		if name == "local" {
			if result := testSupportWake(t, support); result.Ok || result.Code != "" {
				t.Errorf("local out of reach: Wake %+v", result)
			}
		}
		answerJson, err := support.Send(`{"text":"the VPN drops after sleep"}`)
		answer := &sidecarSupportSendAnswer{}
		if err != nil || json.Unmarshal([]byte(answerJson), answer) != nil || answer.Result == nil ||
			answer.Result.Outcome != sidecar.SupportOutcomeQueued || answer.Result.ClientRef == "" || answer.Refusal != "" ||
			!strings.Contains(answerJson, `"outcome":"queued","client_ref":"`) {
			t.Errorf("%s out of reach: Send %s, %v", name, answerJson, err)
		}
	}
}

// Each refusal reaches the app as its code, its English line kept as detail, and its fields, from the core's real
// scan and limits, alike on both backends: the secret's class, byte and file, the refused file, the disclosure to read,
// State's reason for a closed gate, and when the next message may go.
func TestSidecarSupportSendRefusalsCarryTheirFields(t *testing.T) {
	local := newTestSupportAdmittedSidecarWith(t, func(settings *sidecar.SupportSettings) {
		settings.ServiceEnabled = true
		settings.PersonHourMaxCount = 1
	})
	client, backends := newTestSupportBackends(t, local)
	on := &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true}
	// no host: nothing is posted, and a message the limits let through waits in the outbox
	acknowledged := &sidecar.SupportSources{Disclosures: testSupportStateDisclosure{current: 2, acknowledged: 2}, Network: on}
	file := func(name string, data string) map[string]string {
		return map[string]string{"name": name, "data": base64.StdEncoding.EncodeToString([]byte(data))}
	}
	request := func(text string, files ...map[string]string) string {
		encoded, err := json.Marshal(map[string]any{"text": text, "files": files})
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	tooLong := strings.Repeat("a", client.Settings().MessageMaxByteCount+1)
	for _, test := range []struct {
		name    string
		sources *sidecar.SupportSources
		request string
		refusal string
		refused string
	}{
		{
			name: "a secret in the text", sources: acknowledged, request: request("my token is " + testSupportStateSecret),
			refusal: "secret_warned", refused: `{"code":"secret_warned","secret_class":"github-pat","secret_offset":12}`,
		},
		{
			name: "a secret in the second file", sources: acknowledged,
			request: request("see the files", file("notes.txt", "the build passes"), file("env.txt", "token="+testSupportStateSecret)),
			refusal: "secret_warned", refused: `{"code":"secret_warned","secret_class":"github-pat","secret_offset":6,"file_index":1}`,
		},
		{
			name: "a file of no type the form takes", sources: acknowledged,
			request: request("see the files", file("notes.txt", "the build passes"), file("core.bin", "\x00\x01\x02")),
			refusal: "file_refused", refused: `{"code":"file_refused","file_index":1}`,
		},
		{
			name: "files past the count", sources: acknowledged,
			request: request("see the files", file("1.txt", "a"), file("2.txt", "b"), file("3.txt", "c"), file("4.txt", "d")),
			refusal: "file_refused", refused: `{"code":"file_refused"}`,
		},
		{
			name: "text past the bound", sources: acknowledged, request: request(tooLong),
			refusal: "too_long", refused: `{"code":"too_long"}`,
		},
		{
			name: "hidden text", sources: acknowledged, request: request("look ‮evil"),
			refusal: "hidden_text", refused: `{"code":"hidden_text"}`,
		},
		{
			name:    "a newer disclosure",
			sources: &sidecar.SupportSources{Disclosures: testSupportStateDisclosure{current: 3, acknowledged: 2}, Network: on},
			request: request("hello"), refusal: "disclosure_required",
			refused: `{"code":"disclosure_required","disclosure_id":"` + sidecar.SupportDisclosureId + `"}`,
		},
		{
			name: "support off",
			sources: &sidecar.SupportSources{
				Disclosures: testSupportStateDisclosure{current: 2, acknowledged: 2}, Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOff},
			},
			request: request("hello"), refusal: "support_off", refused: `{"code":"support_off","reason":"support_off"}`,
		},
		{
			name: "paused",
			sources: &sidecar.SupportSources{
				Disclosures: testSupportStateDisclosure{current: 2, acknowledged: 2},
				Network:     &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true, Paused: true},
			},
			request: request("hello"), refusal: "support_paused", refused: `{"code":"support_paused","reason":"paused"}`,
		},
	} {
		client.SetSources(test.sources)
		answers := map[string]string{}
		for name, support := range backends {
			answerJson, err := support.Send(test.request)
			answer := &sidecarSupportSendAnswer{}
			if err != nil || json.Unmarshal([]byte(answerJson), answer) != nil {
				t.Errorf("%s, %s: Send %s, %v", test.name, name, answerJson, err)
				continue
			}
			refused, _ := json.Marshal(answer.Refused)
			if answer.Result != nil || answer.Refusal != test.refusal || answer.Detail == "" || string(refused) != test.refused {
				t.Errorf("%s, %s: Send answered %s", test.name, name, answerJson)
			}
			if strings.Contains(answerJson, testSupportStateSecret) || strings.Contains(answerJson, "the build passes") {
				t.Errorf("%s, %s: the answer carries the message: %s", test.name, name, answerJson)
			}
			answers[name] = answerJson
		}
		if answers["local"] != answers["remote"] {
			t.Errorf("%s: the backends answer %s and %s", test.name, answers["local"], answers["remote"])
		}
	}
	// the person's limit is one message an hour: the first goes to the outbox, and the next waits about an hour
	client.SetSources(acknowledged)
	if answer, err := backends["local"].Send(request("the VPN drops after sleep")); err != nil || !strings.Contains(answer, `"outcome":"queued"`) {
		t.Fatalf("the first message: %s, %v", answer, err)
	}
	for name, support := range backends {
		answerJson, err := support.Send(request("and again"))
		answer := &sidecarSupportSendAnswer{}
		if err != nil || json.Unmarshal([]byte(answerJson), answer) != nil || answer.Refusal != "rate_limited" || answer.Refused == nil ||
			answer.Refused.Code != sidecar.SupportRefusalRateLimited || answer.Refused.RetryAfterMillis == nil {
			t.Fatalf("%s past the limit: %s, %v", name, answerJson, err)
		}
		if retryAfterMillis := *answer.Refused.RetryAfterMillis; retryAfterMillis <= (time.Hour-testingScaled(time.Minute)).Milliseconds() ||
			time.Hour.Milliseconds() < retryAfterMillis {
			t.Errorf("%s past the limit: retry after %d ms", name, retryAfterMillis)
		}
	}
}

// A conversation listener's update of type settings.
func testSupportIsSettingsUpdate(updateJson string) bool {
	update := &sidecar.SupportUpdate{}
	return json.Unmarshal([]byte(updateJson), update) == nil && update.Type == sidecarSupportUpdateTypeSettings && update.Entry == "" &&
		update.Product == sidecar.SupportProductUrnetwork
}

// A change of the person's switches or the network's restrictions reaches both of an app's listeners on both backends:
// the state listener hears the new settings, and the conversation's listener an update of type settings, after which
// Settings reads the change.
func TestSidecarSupportListenersTellASettingsChange(t *testing.T) {
	local := newTestSupportEnrolledSidecarWith(t, nil)
	client, backends := newTestSupportBackends(t, local)
	client.SetSources(&sidecar.SupportSources{Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true}})
	type listening struct {
		state        *testSupportStateListener
		conversation *testSupportListener
	}
	listeners := map[string]*listening{}
	for name, support := range backends {
		heard := &listening{state: newTestSupportStateListener(), conversation: &testSupportListener{heard: make(chan struct{}, 16)}}
		stateSub, err := support.AddStateListener(heard.state)
		if err != nil {
			t.Fatal(err)
		}
		defer stateSub.Close()
		heard.state.await(t, name+" the first settings", func(change *sidecarSupportState) bool {
			return change.Settings != nil && change.Settings.Agents && change.Settings.NetworkLogs
		})
		conversationSub, err := support.AddListener(heard.conversation)
		if err != nil {
			t.Fatal(err)
		}
		defer conversationSub.Close()
		listeners[name] = heard
	}
	// the conversation's listener heard nothing yet: a listener added hears changes, not the settings it began with
	awaitSettingsUpdates := func(what string, count int) {
		for name, heard := range listeners {
			deadline := time.After(testingScaled(30 * time.Second))
			for {
				heard.conversation.stateLock.Lock()
				updates := append([]string{}, heard.conversation.updates...)
				heard.conversation.stateLock.Unlock()
				settingsUpdates := 0
				for _, update := range updates {
					if !testSupportIsSettingsUpdate(update) {
						t.Fatalf("%s, %s: the conversation's listener heard %s", what, name, update)
					}
					settingsUpdates += 1
				}
				if count <= settingsUpdates {
					break
				}
				select {
				case <-heard.conversation.heard:
				case <-deadline:
					t.Fatalf("%s, %s: the conversation's listener heard %v", what, name, updates)
				}
			}
		}
	}
	// the person's switch, set from the remote backend as a desktop app sets it
	if err := backends["remote"].SetSettings(`{"agents":false,"agent_logs":true}`); err != nil {
		t.Fatal(err)
	}
	for name, heard := range listeners {
		heard.state.await(t, name+" the person's switch", func(change *sidecarSupportState) bool {
			return change.Settings != nil && !change.Settings.Agents && change.Settings.AgentLogs
		})
	}
	awaitSettingsUpdates("the person's switch", 1)
	// the network's restriction, from its verified policy
	client.SetSources(&sidecar.SupportSources{Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true}})
	for name, heard := range listeners {
		heard.state.await(t, name+" the network's restriction", func(change *sidecarSupportState) bool {
			return change.Settings != nil && !change.Settings.NetworkLogs && change.Settings.NetworkAgents
		})
	}
	awaitSettingsUpdates("the network's restriction", 2)
	for name, support := range backends {
		if settings, err := support.Settings(); err != nil || settings != `{"agents":false,"agent_logs":true,"network_agents":true,"network_logs":false}` {
			t.Errorf("%s Settings: %s, %v", name, settings, err)
		}
	}
}

// A Sidecar with no core answers an error from AddStateListener, never a listener that hears nothing.
func TestSidecarSupportStateListenerOnNoCoreAnswersAnError(t *testing.T) {
	if _, err := (&Sidecar{}).Support().AddStateListener(newTestSupportStateListener()); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("AddStateListener: %v", err)
	}
}

// The remote state listener long-polls support.state_watch on a session of its own, each call naming the revision it
// last read, and a daemon that refuses answers its error from AddStateListener; closing the Sub closes the session.
func TestSidecarSupportRemoteStateListenerPollsOnItsOwnSession(t *testing.T) {
	local := newTestSupportEnrolledSidecarWith(t, nil)
	client, backends := newTestSupportBackends(t, local)
	listener := newTestSupportStateListener()
	sub, err := backends["remote"].AddStateListener(listener)
	if err != nil {
		t.Fatal(err)
	}
	listener.await(t, "the first change", func(change *sidecarSupportState) bool { return change.State != nil })
	client.SetSources(&sidecar.SupportSources{Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn}})
	listener.await(t, "the network's restriction", func(change *sidecarSupportState) bool {
		return change.Settings != nil && !change.Settings.NetworkAgents
	})
	sub.Close()
	daemon := backends["remote"].sidecar.remote.(*testSupportDaemon)
	select {
	case <-daemon.sessionClosed:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the poll's session stayed open after its Sub closed")
	}
	revisions := []uint64{}
	for _, call := range daemon.taken() {
		if call.method != sidecarControlMethodSupportStateWatch {
			t.Fatalf("the listener called %s", call.method)
		}
		params := testSupportParamsOf(t, call)
		if call.confirmed || params.Network != "the paired network" {
			t.Fatalf("support.state_watch took %+v", call)
		}
		revisions = append(revisions, params.Revision)
	}
	daemon.stateLock.Lock()
	sessions := daemon.sessions
	daemon.stateLock.Unlock()
	if len(revisions) < 2 || revisions[0] != 0 || revisions[1] == 0 || sessions != 1 {
		t.Fatalf("revisions %v on %d sessions", revisions, sessions)
	}
	refusing := newTestSupportDaemon(map[string]any{})
	refusing.refusal = &sidecarControlError{Code: -32000, Message: "no sidecar runs for this network"}
	if _, err := (&Sidecar{remote: refusing}).Support().AddStateListener(newTestSupportStateListener()); err == nil ||
		err.Error() != refusing.refusal.Error() {
		t.Fatalf("a refusing daemon's AddStateListener: %v", err)
	}
}

// Every exported signature the file adds is one gomobile binds (sidecar_accessors_compute_test.go's check).
func TestSupportStateSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_support_state.go"}, map[string]string{"SidecarSupport": "struct", "Sub": "interface"})
	for _, finding := range findings {
		t.Error(finding)
	}
}
