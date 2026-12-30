//go:build !ios_extension && !js

package sdk

// sidecar_session_thread_source_test.go -- a thread read from a daemon: what is
// asked of it on the wire, and what an older one that lacks a part of it answers.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A daemon that answers from its replies, each a JSON object or an error, by
// method. The last one of a method stays.
type sidecarThreadTestDaemon struct {
	sidecarHarnessNoBackend
	networkId string

	lock    sync.Mutex
	replies map[string][]any
	asked   []string
}

func (self *sidecarThreadTestDaemon) network() string {
	return self.networkId
}

func (self *sidecarThreadTestDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if !confirmed && method != sidecarControlMethodDevicesList {
		return errors.New("the call was not confirmed")
	}
	self.asked = append(self.asked, method+" "+string(encoded))
	replies := self.replies[method]
	if len(replies) == 0 {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	}
	if 1 < len(replies) {
		self.replies[method] = replies[1:]
	}
	if err, ok := replies[0].(error); ok {
		return err
	}
	return json.Unmarshal([]byte(replies[0].(string)), result)
}

func newSidecarThreadTestSource(replies map[string][]any) (*sidecarHarnessThreadSource, *sidecarThreadTestDaemon) {
	daemon := &sidecarThreadTestDaemon{networkId: "0a000000-0000-4000-8000-000000000001", replies: replies}
	return newSidecarHarnessThreadSource(&Sidecar{remote: daemon}, 0), daemon
}

func TestSidecarThreadOfADaemonAsksOnItsWire(t *testing.T) {
	const seven, eight = "07000000-0000-4000-8000-000000000001", "08000000-0000-4000-8000-000000000001"
	source, daemon := newSidecarThreadTestSource(map[string][]any{
		sidecarControlMethodHarnessEvents: {
			`{"events":[],"next":40,"thread":{"agent":"` + sidecarTestThreadAgentId + `","run":"` + sidecarTestThreadRunId + `","after":40,"leaf":"0000000a","running":true,
				"standing":[{"type":"usage","runNanoUsd":70}]}}`,
			`{"events":[{"type":"turn_start"},{"type":"message_end","withheld":true}],"next":42}`,
			`{"events":[],"next":90,"gap":true}`,
		},
		sidecar.HarnessDaemonMethodSessionPage: {`{"nodes":[{"seq":7,"entry":"` + seven + `","node":"` + eight + `","item":{"type":"message","id":"0000000a"},
			"parts":[{"pointer":"/message/content/0/text","size":900}]}],"has_older":true,"away":1}`},
		sidecar.HarnessDaemonMethodSessionPart: {`{"offset":100,"data":"aGVsbG8=","size":900}`, &sidecarControlError{Message: sidecar.ErrSessionPartGone.Error()}},
	})
	start, release, err := source.open(t.Context(), sidecarTestThreadAgentId, "")
	if err != nil {
		t.Fatal(err)
	}
	if start.runId != sidecarTestThreadRunId || start.agentId != sidecarTestThreadAgentId || start.after != 40 || start.leafItemId != "0000000a" || !start.running ||
		len(start.standing) != 1 || start.standing[0].RunNanoUsd != 70 || start.noRecord || start.isRecord {
		t.Errorf("the thread starts at %+v", *start)
	}
	events, err := source.events(t.Context(), start.agentId, start.after, false)
	if err != nil || len(events.events) != 1 || events.next != 42 || events.gap {
		t.Fatalf("%+v, %v", events, err)
	}
	if events, err = source.events(t.Context(), start.agentId, 42, false); err != nil || !events.gap {
		t.Fatalf("a gap is not told: %v", err)
	}
	page, err := source.page(t.Context(), &sidecarThreadRecordRequest{runId: start.runId, itemId: "0000000a", inclusive: true, nodeCount: 64, byteCount: 1024, localOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	node := page.nodes[0]
	if !page.hasOlder || page.hasNewer || page.awayCount != 1 || node.seq != 7 || node.entryId != seven || node.nodeId != eight || node.gone != "" ||
		node.partsSeq != 7 || node.parts["/message/content/0/text"].byteCount != 900 {
		t.Errorf("the page is %+v with %+v", *page, *node)
	}
	request := &sidecarThreadPartRequest{runId: start.runId, seq: node.partsSeq, entryId: node.partsEntryId, pointer: "/message/content/0/text", offset: 100, byteCount: 5}
	if part, err := source.part(t.Context(), request); err != nil || string(part.data) != "hello" || part.gone != "" {
		t.Errorf("the part is %+v, %v", part, err)
	}
	if part, err := source.part(t.Context(), request); err != nil || part.gone != SidecarThreadGoneErased {
		t.Errorf("an erased part is %+v, %v", part, err)
	}
	release()

	if len(daemon.asked) != 6 {
		t.Fatalf("asked %q", daemon.asked)
	}
	for i, want := range []map[string]any{{"thread": true}, {"after": 40.0}, {"after": 42.0}} {
		want["network"], want["agent"] = daemon.networkId, sidecarTestThreadAgentId
		method, encoded, _ := strings.Cut(daemon.asked[i], " ")
		params := map[string]any{}
		if err := json.Unmarshal([]byte(encoded), &params); err != nil {
			t.Fatal(err)
		}
		// what is empty may be left out
		maps.DeleteFunc(params, func(name string, value any) bool { return value == false || value == 0.0 || value == "" })
		if method != sidecarControlMethodHarnessEvents || !maps.Equal(params, want) {
			t.Errorf("asked %s and not %v", daemon.asked[i], want)
		}
	}
	var pageParams sidecar.HarnessSessionPageParams
	if err := json.Unmarshal([]byte(strings.TrimPrefix(daemon.asked[3], "harness.session_page ")), &pageParams); err != nil ||
		pageParams.Network != daemon.networkId || pageParams.RunId.String() != start.runId || pageParams.FromItemId != "0000000a" || !pageParams.Inclusive || !pageParams.LocalOnly {
		t.Errorf("the page was asked by %s", daemon.asked[3])
	}
}

// The daemon's own list names the devices, and the person's word that a device is asked about no more goes to it.
func TestSidecarThreadOfADaemonNamesDevicesAndStopsAsking(t *testing.T) {
	id, err := sidecar.ParseId("0d000000-0000-4000-8000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(&sidecarControlDevicesListReply{Devices: []*sidecarControlDevice{{SidecarId: sidecarControlIdOf(newId([16]byte(id))), Name: "dana-laptop"}}})
	if err != nil {
		t.Fatal(err)
	}
	source, daemon := newSidecarThreadTestSource(map[string][]any{
		sidecarControlMethodDevicesList:           {string(encoded)},
		sidecar.HarnessDaemonMethodStopAskingAway: {`null`, &sidecarControlError{Message: sidecar.ErrHarnessAgentUnknown.Error()}},
	})
	names, err := source.deviceNames(t.Context())
	if err != nil || !maps.Equal(names, map[sidecar.Id]string{id: "dana-laptop"}) {
		t.Fatalf("the devices are %v, %v", names, err)
	}
	if err := source.stopAskingAway(t.Context(), sidecarTestThreadAgentId); err != nil {
		t.Fatal(err)
	}
	if err := source.stopAskingAway(t.Context(), sidecarTestThreadAgentId); err == nil {
		t.Error("a refusal is not told")
	}
	params := &sidecar.HarnessStopAskingAwayParams{}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(daemon.asked[1], sidecar.HarnessDaemonMethodStopAskingAway+" ")), params); err != nil ||
		params.Network != daemon.networkId || params.Agent != sidecarTestThreadAgentId {
		t.Errorf("asked by %s", daemon.asked[1])
	}
}

// A daemon from before threads refuses the member it does not know, and still tells
// its events. One from before any of this has no page either.
func TestSidecarThreadOfAnOlderDaemon(t *testing.T) {
	source, daemon := newSidecarThreadTestSource(map[string][]any{
		sidecarControlMethodHarnessEvents: {
			&sidecarControlError{Code: -32602, Message: "unknown field thread"},
			`{"events":[],"next":9}`,
		},
	})
	start, release, err := source.open(t.Context(), sidecarTestThreadAgentId, sidecarTestThreadRunId)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !start.noRecord || start.isRecord || start.after != 0 || start.agentId != sidecarTestThreadAgentId {
		t.Errorf("the thread starts at %+v", *start)
	}
	var readError *sidecarReadError
	if _, err := source.page(t.Context(), &sidecarThreadRecordRequest{runId: sidecarTestThreadRunId}); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Errorf("its page: %v", err)
	}
	if len(daemon.asked) != 3 {
		t.Errorf("asked %q", daemon.asked)
	}
}

// A program's page knows the run that it started, and not the agent: the thread is that agent's, live, while it is there.
func TestSidecarThreadOfARunFindsItsAgent(t *testing.T) {
	source, daemon := newSidecarThreadTestSource(map[string][]any{
		sidecarControlMethodHarnessEvents: {`{"events":[],"next":3,"thread":{"agent":"` + sidecarTestThreadAgentId + `","run":"` + sidecarTestThreadRunId + `","after":3,"running":true}}`},
	})
	start, release, err := source.open(t.Context(), "", sidecarTestThreadRunId)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if start.isRecord || start.agentId != sidecarTestThreadAgentId || start.runId != sidecarTestThreadRunId || !start.running {
		t.Errorf("the thread starts at %+v", *start)
	}
	if len(daemon.asked) != 1 || !strings.Contains(daemon.asked[0], `"run":"`+sidecarTestThreadRunId+`"`) {
		t.Errorf("asked %q", daemon.asked)
	}
}

// An agent the daemon does not have leaves the record, an app that may not read one
// is told so, and a daemon that is away is neither.
func TestSidecarThreadOpenRefusals(t *testing.T) {
	refusal := &sidecarControlError{Message: "no such agent"}
	source, daemon := newSidecarThreadTestSource(map[string][]any{
		sidecarControlMethodHarnessEvents:      {refusal},
		sidecar.HarnessDaemonMethodSessionPage: {&sidecarControlError{Message: sidecar.ErrHarnessPersonOnly.Error()}},
	})
	start, _, err := source.open(t.Context(), sidecarTestThreadAgentId, sidecarTestThreadRunId)
	if err != nil || !start.isRecord || start.runId != sidecarTestThreadRunId {
		t.Fatalf("an agent that is gone: %+v, %v", start, err)
	}
	var readError *sidecarReadError
	if _, err := source.page(t.Context(), &sidecarThreadRecordRequest{runId: sidecarTestThreadRunId}); !errors.As(err, &readError) || readError.state != SidecarReadNotAllowed {
		t.Errorf("a refused page: %v", err)
	}
	if start, _, err := source.open(t.Context(), "", sidecarTestThreadRunId); err != nil || !start.isRecord {
		t.Errorf("a run with no agent: %v", err)
	}
	daemon.replies[sidecarControlMethodHarnessEvents] = []any{errSidecarRemoteOffline}
	if _, _, err := source.open(t.Context(), sidecarTestThreadAgentId, ""); !errors.Is(err, errSidecarRemoteOffline) {
		t.Errorf("a daemon that is away: %v", err)
	}
	if _, _, err := newSidecarHarnessThreadSource(&Sidecar{}, 0).open(t.Context(), sidecarTestThreadAgentId, ""); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Errorf("a Sidecar with no core: %v", err)
	}
}

// The threads that are open share one channel to the daemon, which ends with the last of them, in whichever order they
// close.
func TestSidecarThreadsShareTheDaemonsChannel(t *testing.T) {
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		source, daemon := newSidecarThreadTestSource(map[string][]any{
			sidecarControlMethodHarnessEvents: {`{"events":[],"next":40,"thread":{"agent":"` + sidecarTestThreadAgentId + `","run":"` + sidecarTestThreadRunId + `","after":40}}`},
		})
		daemonSource := source.daemon.(*sidecarThreadDaemonSource)
		releases := []func(){}
		for range 2 {
			_, release, err := source.open(t.Context(), sidecarTestThreadAgentId, "")
			if err != nil {
				t.Fatal(err)
			}
			releases = append(releases, release)
		}
		poll := daemonSource.poll
		releases[order[0]]()
		releases[order[0]]()
		if _, err := source.events(t.Context(), sidecarTestThreadAgentId, 40, false); err != nil || poll == nil || daemonSource.poll != poll {
			t.Errorf("closed in order %v: the other thread lost its channel: %v", order, err)
		}
		releases[order[1]]()
		ended, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := source.events(ended, sidecarTestThreadAgentId, 40, false); err == nil || daemonSource.poll != nil {
			t.Errorf("closed in order %v: the channel stays open: %v", order, err)
		}
		// an opening that fails holds none
		daemon.lock.Lock()
		daemon.replies[sidecarControlMethodHarnessEvents] = []any{errSidecarRemoteOffline}
		daemon.lock.Unlock()
		if _, _, err := source.open(t.Context(), sidecarTestThreadAgentId, ""); err == nil || daemonSource.poll != nil || daemonSource.openCount != 0 {
			t.Errorf("a failed opening leaves %d open: %v", daemonSource.openCount, err)
		}
	}
}
