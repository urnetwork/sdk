//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// A person's acts that the paired daemon runs with no bound of its own (sidecar.DaemonMethod's Long and Finishes), and so
// says nothing of while they wait: an enclave's launch, its start, stop and removal, its release and its egress choice,
// which wait for the person's approval, a command in an enclave, which runs to its end, and a program editor's proposal
// and the summary of a conversation, which are as long as their model's work. The app gives none of them up, and its
// other calls go on meanwhile (DESIGN.md §5.8).

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One such act as an app's screens call it, the daemon's method it is, and the daemon's answer to it.
type testLongAct struct {
	name   string
	method string
	answer string
	run    func(remote *sidecarRemoteBackend) (string, error)
	want   string
}

// The enclave whose reviews the acts confirm.
const testLongActEnclave = "studio"

// Every such act, with the review it confirms already shown.
func testLongActs(t *testing.T) []*testLongAct {
	t.Helper()
	held := &sidecar.HarnessHeldVersion{
		HarnessHoldVersion: sidecar.HarnessHoldVersion{RepoId: sidecar.NewId(), Path: "notes/plan.md", Version: 3},
		PushId:             sidecar.NewId(), WriterId: sidecar.NewId(), AgentId: sidecar.NewId(), RunId: sidecar.NewId(),
		Tainted: true, ProvenanceKnown: true, Attributed: true,
	}
	held.Ref = held.HarnessHoldVersion.Ref()
	list := &sidecar.HarnessReleaseList{Name: testLongActEnclave, EnclaveId: sidecar.NewId(), GuestId: sidecar.NewId(), Incarnation: 1,
		Version: 1, Egress: "auto", Held: []*sidecar.HarnessHeldVersion{held}}
	launch := &sidecar.EnclaveLaunchReview{EnclaveId: sidecar.NewId(), MemberId: sidecar.NewId(), Name: testLongActEnclave, Role: "agents",
		Provider: "cathedral"}
	launched := `{"enclave_id":"` + launch.EnclaveId.String() + `"}`
	change := &sidecar.EnclaveLifecycleReview{Name: testLongActEnclave,
		Target: sidecar.EnclaveLifecycleTarget{EnclaveId: sidecar.NewId(), SidecarId: sidecar.NewId(), Incarnation: 1}}
	reviewed := func(review any) string {
		encoded, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	return []*testLongAct{
		{name: "Create", method: "enclave.launch", answer: launched, want: launched, run: func(remote *sidecarRemoteBackend) (string, error) {
			plan := &sidecarEnclaveLaunch{Network: sidecarSupportNetwork(remote), Review: launch,
				Spec: sidecar.EnclaveLaunchSpec{Name: launch.Name, Role: launch.Role, Provider: launch.Provider}}
			return newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: remote}).Create(reviewed(plan))
		}},
		{name: "Stop", method: "enclave.change", answer: "{}", run: func(remote *sidecarRemoteBackend) (string, error) {
			return "", newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: remote}).Stop(reviewed(change))
		}},
		{name: "Release", method: "enclave.release", answer: "{}", run: func(remote *sidecarRemoteBackend) (string, error) {
			enclaves := newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
			if _, err := enclaves.held.plan(testLongActEnclave, "", func(string, string) (*sidecar.HarnessReleaseList, error) {
				return list, nil
			}, nil); err != nil {
				return "", err
			}
			return "", enclaves.Release(testLongActEnclave, `["`+held.Ref+`"]`)
		}},
		{name: "Egress", method: "enclave.egress", answer: "{}", run: func(remote *sidecarRemoteBackend) (string, error) {
			enclaves := newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
			if _, err := enclaves.egress.plan(testLongActEnclave, "auto", func(string, string) (*sidecar.EnclaveEgressReview, error) {
				return &sidecar.EnclaveEgressReview{Name: testLongActEnclave, Choice: "auto"}, nil
			}, nil); err != nil {
				return "", err
			}
			return "", enclaves.Egress(testLongActEnclave, "auto")
		}},
		{name: "EnclaveBash", method: sidecar.HumanBashMethod, answer: `{"stdout":"built"}`, want: `{"stdout":"built","stderr":"","exit_code":0}`,
			run: func(remote *sidecarRemoteBackend) (string, error) {
				return (&Sidecar{ctx: t.Context(), remote: remote}).EnclaveBash(testLongActEnclave, "make")
			}},
		{name: "ProposeExport", method: sidecarControlMethodProgramPropose, answer: `{"proposal":"synthetic"}`, want: `{"proposal":"synthetic"}`,
			run: func(remote *sidecarRemoteBackend) (string, error) {
				return newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: remote}).ProposeExport(sidecar.NewId().String(),
					`{"goal":"synthetic goal","editor_review":"review"}`)
			}},
		{name: "Compact", method: sidecar.HarnessDaemonMethodCompact, answer: `{"compaction":"` + sidecar.NewId().String() + `","done":true}`,
			run: func(remote *sidecarRemoteBackend) (string, error) {
				view, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: remote}, "{}")
				if err != nil {
					return "", err
				}
				return "", view.Compact(sidecar.NewId().String(), "")
			}},
	}
}

// What a long act ended with.
type testLongActEnd struct {
	answer string
	err    error
}

// Past CallTimeout, over a daemon that says nothing of the wait, no act is given up and the app's other calls are answered.
// Each then ends with what the daemon did, asked once for it.
func TestLongActsAreNotGivenUpAtTheCallTimeout(t *testing.T) {
	type running struct {
		act    *testLongAct
		daemon *testWaitingDaemon
		read   chan error
		ended  chan testLongActEnd
	}
	callTimeout := testingScaled(2 * time.Second)
	runs := []*running{}
	for _, act := range testLongActs(t) {
		daemon := startTestWaitingDaemon(t)
		daemon.silent, daemon.results = true, map[string]string{act.method: act.answer}
		settings := defaultSidecarRemoteSettings()
		settings.CallTimeout = callTimeout
		remote := newSidecarRemoteBackend(t.Context(), sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion), settings, nil, nil)
		remote.networkId = newId([16]byte(sidecar.NewId()))
		t.Cleanup(func() {
			remote.close()
			select {
			case <-daemon.release:
			default:
				close(daemon.release)
			}
			daemon.stop()
		})
		run := &running{act: act, daemon: daemon, read: make(chan error, 1), ended: make(chan testLongActEnd, 1)}
		runs = append(runs, run)
		go func() {
			answer, err := act.run(remote)
			run.ended <- testLongActEnd{answer: answer, err: err}
		}()
		select {
		case method := <-daemon.began:
			if method != act.method {
				t.Fatalf("%s asked the daemon %s", act.name, method)
			}
		case end := <-run.ended:
			t.Fatalf("%s ended before it reached the daemon: %q, %v", act.name, end.answer, end.err)
		}
		go func() { run.read <- remote.call(t.Context(), "synthetic.read", nil, false, &struct{}{}) }()
	}
	<-time.After(callTimeout + callTimeout/2)
	for _, run := range runs {
		select {
		case err := <-run.read:
			if err != nil {
				t.Errorf("a read while %s waits: %v", run.act.name, err)
			}
		default:
			t.Errorf("%s holds the app's other calls back while it waits", run.act.name)
		}
		select {
		case end := <-run.ended:
			t.Errorf("%s was given up while the daemon went on with it: %q, %v", run.act.name, end.answer, end.err)
			continue
		default:
		}
		close(run.daemon.release)
		if end := <-run.ended; end.err != nil || end.answer != run.act.want {
			t.Errorf("%s, which outlasted CallTimeout: %q, %v", run.act.name, end.answer, end.err)
		}
		if 0 < len(run.daemon.began) {
			t.Errorf("%s asked the daemon again", run.act.name)
		}
	}
}
