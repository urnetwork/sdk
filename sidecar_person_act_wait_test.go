//go:build !ios_extension && !js && !ios && !android

package sdk

// A person's acts outside mail that the paired daemon goes on with after the app gave them up (DESIGN.md §5.8): a message
// to agents, a program's run, its import and its schedule's request, a new agent and a run continued. Given up while the
// daemon only waits for a repo's key to reach its log, each would be asked for again, and there would be two
// (sidecar_mail_act_wait_test.go has mail's).

import (
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One act as an app's screens call it, and the daemon's method it is.
type testPersonAct struct {
	name   string
	method string
	run    func(args *sidecarComputeArgs) (string, error)
}

// Every way the screens have to each act.
func testPersonActs() []*testPersonAct {
	programId := sidecar.NewId().String()
	return []*testPersonAct{
		{"Send", sidecarControlMethodAgentsSend, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarAgents(args).Send(`{"to":"fix","body":"synthetic"}`)
		}},
		{"Broadcast", sidecarControlMethodAgentsSend, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarAgents(args).Broadcast(`{"body":"synthetic"}`)
		}},
		{"Run", sidecarControlMethodProgramRun, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarPrograms(args).Run(programId, "")
		}},
		{"RunBy", sidecarControlMethodProgramRun, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarPrograms(args).RunBy(programId, "", "2126-12-26T12:00:00Z")
		}},
		{"Import", sidecarControlMethodProgramImport, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarPrograms(args).Import("synthetic", "{}")
		}},
		{"Schedule", sidecar.DaemonMethodProgramSchedule, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarPrograms(args).Schedule("synthetic")
		}},
		{"NewAgent", sidecarControlMethodHarnessAgent, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarHarnessOver(args, nil, &sidecarHarnessHost{}, nil).NewAgent(`{"task":"synthetic"}`)
		}},
		{"Continue", sidecarControlMethodHarnessContinue, func(args *sidecarComputeArgs) (string, error) {
			return newSidecarHarnessOver(args, nil, &sidecarHarnessHost{}, nil).Continue(`{"run":"` + programId + `"}`)
		}},
	}
}

// What an act ended with.
type testPersonActEnd struct {
	answer string
	err    error
}

// One act under way, over a paired daemon of its own.
type testPersonActRun struct {
	act    *testPersonAct
	daemon *testWaitingDaemon
	remote *sidecarRemoteBackend
	ended  chan testPersonActEnd
}

const testPersonActAnswer = `{"id":"synthetic"}`

// The run that testPersonActReply's continuation starts.
const testPersonActRunId = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d"

// The daemon's answer to method, and what the act's screen is told of it: the answer itself, or the id a screen of agents
// takes from it.
func testPersonActReply(method string) (answer string, want string) {
	switch method {
	case sidecarControlMethodHarnessAgent:
		return `{"agent":"synthetic","name":"fix","created":true}`, "synthetic"
	case sidecarControlMethodHarnessContinue:
		return `{"agent":"` + testPersonActRunId + `","name":"fix","new_run":"` + testPersonActRunId + `"}`, testPersonActRunId
	}
	return testPersonActAnswer, testPersonActAnswer
}

// Starts act over a daemon that answers it once released, and says that it waits unless silent.
func startTestPersonAct(t *testing.T, act *testPersonAct, callTimeout time.Duration, silent bool) *testPersonActRun {
	t.Helper()
	daemon := startTestWaitingDaemon(t)
	answer, _ := testPersonActReply(act.method)
	daemon.silent, daemon.results = silent, map[string]string{act.method: answer}
	settings := defaultSidecarRemoteSettings()
	settings.CallTimeout = callTimeout
	remote := newSidecarRemoteBackend(t.Context(), sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion), settings, nil, nil)
	t.Cleanup(func() {
		remote.close()
		select {
		case <-daemon.release:
		default:
			close(daemon.release)
		}
		daemon.stop()
	})
	run := &testPersonActRun{act: act, daemon: daemon, remote: remote, ended: make(chan testPersonActEnd, 1)}
	go func() {
		answer, err := act.run(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
		run.ended <- testPersonActEnd{answer: answer, err: err}
	}()
	return run
}

// While the daemon says that an act waits, past CallTimeout, the app gives it up in none of the ways its screens call it, and
// still answers its other calls. The act then ends with what the daemon did, asked once for it.
func TestPersonActsOutlastTheCallTimeoutWhileTheDaemonWaits(t *testing.T) {
	callTimeout := testingScaled(2 * time.Second)
	runs := []*testPersonActRun{}
	for _, act := range testPersonActs() {
		runs = append(runs, startTestPersonAct(t, act, callTimeout, false))
	}
	reads := map[*testPersonActRun]chan error{}
	for _, run := range runs {
		if method := <-run.daemon.began; method != run.act.method {
			t.Fatalf("%s asked the daemon %s", run.act.name, method)
		}
		read := make(chan error, 1)
		reads[run] = read
		go func() { read <- run.remote.call(t.Context(), "synthetic.read", nil, false, &struct{}{}) }()
	}
	<-time.After(callTimeout + callTimeout/2)
	for _, run := range runs {
		select {
		case err := <-reads[run]:
			if err != nil {
				t.Errorf("a read while %s waits: %v", run.act.name, err)
			}
		default:
			t.Errorf("%s holds the app's other calls back while its request waits", run.act.name)
		}
		select {
		case end := <-run.ended:
			t.Errorf("%s was given up while its request waited: %+v", run.act.name, end)
			continue
		default:
		}
		close(run.daemon.release)
		_, want := testPersonActReply(run.act.method)
		if end := <-run.ended; end.err != nil || end.answer != want {
			t.Errorf("%s, whose request waited past CallTimeout: %+v", run.act.name, end)
		}
		if 0 < len(run.daemon.began) {
			t.Errorf("%s asked the daemon again", run.act.name)
		}
	}
}

// A daemon that neither answers nor says that it waits has CallTimeout, and the act then reads offline.
func TestPersonActsEndAtTheCallTimeoutWhenTheDaemonHangs(t *testing.T) {
	runs := []*testPersonActRun{}
	for _, act := range testPersonActs() {
		runs = append(runs, startTestPersonAct(t, act, testingScaled(200*time.Millisecond), true))
	}
	guard := time.After(testingWaitGuard(t, 30*time.Second))
	for _, run := range runs {
		select {
		case end := <-run.ended:
			if !errors.Is(end.err, errSidecarRemoteOffline) {
				t.Errorf("%s over a daemon that hangs: %+v", run.act.name, end)
			}
		case <-guard:
			t.Fatalf("%s waits for a daemon that hangs", run.act.name)
		}
	}
}
