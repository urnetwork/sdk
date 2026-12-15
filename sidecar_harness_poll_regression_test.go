//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An in-memory transport. Pairing, sockets, providers and credentials are not needed.
type tool1ControlProbe struct {
	invoke func(ctx context.Context, method string, params any, confirmed bool, result any) error
	stop   func()
	closed sync.Once
}

func (self *tool1ControlProbe) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.invoke(ctx, method, params, confirmed, result)
}

func (self *tool1ControlProbe) close() {
	self.closed.Do(func() {
		if self.stop != nil {
			self.stop()
		}
	})
}

func tool1AwaitProbe[T any](t *testing.T, ctx context.Context, signal <-chan T, phase string) T {
	t.Helper()
	select {
	case value := <-signal:
		return value
	case <-ctx.Done():
		t.Fatalf("did not reach the controlled %s signal", phase)
		var zero T
		return zero
	}
}

type tool1UnacknowledgedProbe struct{}

func (tool1UnacknowledgedProbe) Await(ctx context.Context, _ string, _ uint32) error {
	<-ctx.Done()
	return ctx.Err()
}

type tool1HarnessProbeListener chan string

func (self tool1HarnessProbeListener) OnEvent(raw string) { self <- raw }

// The native SDK's remote view must deliver a person's confirmed decline on its foreground session
// while a subsequent events call is held on the retained view session. No synthetic ACK is accepted.
func TestSidecarHarnessDeclineWhileRemoteEventPollIsHeld(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runId, agentId, networkId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	const (
		requestId  = "fixture-disclosure"
		nextCursor = 17
	)
	waitMillis := sidecar.DefaultHarnessSettings().DaemonViewWait.Milliseconds()
	requests := make(chan json.RawMessage, 1)
	broker := sidecar.NewHarnessUiBroker(&sidecar.HarnessUiBrokerArgs{
		Acks: tool1UnacknowledgedProbe{},
		Emit: func(id sidecar.Id, event *sidecar.HarnessEvent) error {
			if event.Type != sidecar.HarnessEventUiRequest {
				return nil
			}
			event.Agent, event.Seq = id.String(), nextCursor
			raw, err := event.Json()
			if err == nil {
				requests <- raw
			}
			return err
		},
	})
	opened, watching, held := make(chan int64, 1), make(chan int64, 1), make(chan int64, 1)
	declined, viewClosed := make(chan int64, 1), make(chan int64, 1)
	var dialCount atomic.Int64
	var ackCalls atomic.Int64
	remote := newSidecarRemoteBackend(ctx, func(dialCtx context.Context) (sidecarControlChannel, error) {
		if err := dialCtx.Err(); err != nil {
			return nil, err
		}
		session := dialCount.Add(1)
		var detach func()
		pollCount := 0
		return &tool1ControlProbe{
			invoke: func(callCtx context.Context, method string, params any, confirmed bool, result any) error {
				switch method {
				case sidecarControlMethodHarnessAgent:
					open := params.(*sidecarControlHarnessAgentParams)
					if !confirmed || open.Network != networkId.String() {
						return errors.New("the agent open did not use the confirmed bound network")
					}
					*result.(*sidecarControlHarnessAgentReply) = sidecarControlHarnessAgentReply{
						Agent: agentId.String(), Run: runId.String(),
					}
					opened <- session
					return nil
				case sidecarControlMethodHarnessEvents:
					poll := params.(*sidecarControlHarnessEventsParams)
					if !confirmed || poll.Network != networkId.String() || poll.Agent != agentId.String() ||
						poll.WaitMs <= 0 || poll.WaitMs != waitMillis {
						return errors.New("the view poll did not retain its confirmation, bound network, agent and wait")
					}
					pollCount++
					expectedAfter := uint64(0)
					if pollCount == 2 {
						expectedAfter = nextCursor
					}
					if pollCount > 2 || poll.After != expectedAfter {
						return errors.New("the view poll did not resume at the exact returned cursor")
					}
					if detach == nil {
						detach = broker.AttachPerson(runId)
						watching <- session
					}
					if pollCount == 1 {
						select {
						case raw := <-requests:
							*result.(*sidecarControlHarnessEventsReply) = sidecarControlHarnessEventsReply{
								Events: []json.RawMessage{raw}, Next: nextCursor, Gap: true,
							}
							return nil
						case <-callCtx.Done():
							return callCtx.Err()
						}
					}
					held <- session
					<-callCtx.Done()
					return callCtx.Err()
				case sidecarControlMethodHarnessRespondUi:
					response := params.(*sidecarControlHarnessRespondUiParams)
					if !confirmed || response.Network != networkId.String() || response.Agent != agentId.String() || response.Response == nil ||
						response.Response.Id != requestId || !response.Response.Cancelled || response.Response.Acknowledged {
						return errors.New("the SDK did not send the confirmed decline for the fixture dialog")
					}
					declined <- session
					return broker.Respond(response.Response)
				case sidecarControlMethodDisclosureAck:
					ackCalls.Add(1)
					return errors.New("the decline fixture never acknowledges")
				default:
					return errors.New("unexpected fixture control method")
				}
			},
			stop: func() {
				if detach != nil {
					detach()
					viewClosed <- session
				}
			},
		}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer remote.close()
	remote.stateLock.Lock()
	remote.networkId = newId([16]byte(networkId))
	remote.stateLock.Unlock()

	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: ctx, remote: remote}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	agent, err := view.NewAgent(`{"name":"fixture-agent"}`)
	if err != nil || agent != agentId.String() {
		t.Fatalf("could not open fixture agent (%v)", err)
	}
	foreground := tool1AwaitProbe(t, ctx, opened, "foreground open")
	events := make(tool1HarnessProbeListener, 4)
	listener := view.AddListener(events)
	defer listener.Close()
	pollSession := tool1AwaitProbe(t, ctx, watching, "view attachment")
	if !broker.Attached(runId) {
		t.Fatal("the dialog's run has no listening person")
	}
	type askResult struct {
		answer *sidecar.HarnessUiResponse
		err    error
	}
	answer := make(chan askResult, 1)
	go func() {
		response, err := broker.Ask(ctx, runId, agentId, &sidecar.HarnessUiRequest{
			Id: requestId, Method: sidecar.HarnessUiDisclosure, DisclosureId: "search:parallel", DisclosureVersion: 1,
		})
		answer <- askResult{response, err}
	}()
	var event sidecar.HarnessEvent
	if err := json.Unmarshal([]byte(tool1AwaitProbe(t, ctx, events, "displayed dialog")), &event); err != nil {
		t.Fatal(err)
	}
	request := event.UiRequest()
	if event.Seq != nextCursor || request == nil || request.Id != requestId || request.Method != sidecar.HarnessUiDisclosure {
		t.Fatal("the listener did not observe the fixture dialog")
	}
	if heldSession := tool1AwaitProbe(t, ctx, held, "held second event poll"); heldSession != pollSession {
		t.Fatal("the event poll did not retain its view session across polls")
	}
	if pollSession == foreground {
		t.Fatal("the held event poll owns the same control session as foreground acts")
	}

	if err := view.RespondUi(requestId, `{"acknowledged":true}`); !errors.Is(err, errSidecarHarnessAcknowledge) {
		t.Fatal("the generic answer did not refuse a forged acknowledgment")
	}
	// The held poll is not released to let the decline through.
	finished := make(chan error, 1)
	go func() { finished <- view.RespondUi(requestId, `{"cancelled":true}`) }()
	if err := tool1AwaitProbe(t, ctx, finished, "decline reply before poll release"); err != nil {
		t.Fatal(err)
	}
	if session := tool1AwaitProbe(t, ctx, declined, "foreground decline"); session != foreground {
		t.Fatal("the decline did not stay on the foreground control session")
	}
	decline := tool1AwaitProbe(t, ctx, answer, "native broker result")
	var failure *sidecar.InferError
	if decline.answer != nil || !errors.As(decline.err, &failure) ||
		failure.Code != sidecar.InferErrorDisclosureRequired || failure.Reason != sidecar.InferDisclosureReasonDeclined {
		t.Fatal("the native broker did not record a decline without acknowledgment")
	}
	if ackCalls.Load() != 0 || !broker.Attached(runId) {
		t.Fatal("the decline acknowledged a disclosure or unexpectedly ended the view")
	}
	listener.Close()
	if session := tool1AwaitProbe(t, ctx, viewClosed, "view session close"); session != pollSession || broker.Attached(runId) {
		t.Fatal("closing the last listener did not detach the view's run")
	}
}

// Signals the foreground call's arrival at context.WithTimeout before it can take the transport lock.
type tool1QueuedCallContext struct {
	context.Context
	created chan struct{}
	once    sync.Once
}

func (self *tool1QueuedCallContext) Deadline() (time.Time, bool) {
	self.once.Do(func() { close(self.created) })
	return self.Context.Deadline()
}

// A call whose budget expired behind a transport owner must neither reach the wire nor invalidate the healthy session.
func TestSidecarRemoteNeverSendsAQueuedCanceledCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	held, release := make(chan struct{}), make(chan struct{})
	var late, dials, closed atomic.Int64
	remote := newSidecarRemoteBackend(ctx, func(context.Context) (sidecarControlChannel, error) {
		dials.Add(1)
		return &tool1ControlProbe{
			invoke: func(callCtx context.Context, method string, _ any, _ bool, _ any) error {
				switch method {
				case sidecarControlMethodHarnessEvents:
					close(held)
					select {
					case <-release:
						return nil
					case <-callCtx.Done():
						return callCtx.Err()
					}
				case sidecarControlMethodHarnessRespondUi:
					late.Add(1)
					return callCtx.Err()
				default:
					return nil
				}
			},
			stop: func() { closed.Add(1) },
		}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer remote.close()
	pollDone := make(chan error, 1)
	go func() {
		pollDone <- remote.call(ctx, sidecarControlMethodHarnessEvents, nil, true, nil)
	}()
	tool1AwaitProbe(t, ctx, held, "transport held by the poll")
	caller, cancelCaller := context.WithCancel(ctx)
	defer cancelCaller()
	probe := &tool1QueuedCallContext{Context: caller, created: make(chan struct{})}
	response := make(chan error, 1)
	go func() {
		response <- remote.call(probe, sidecarControlMethodHarnessRespondUi, nil, true, nil)
	}()
	tool1AwaitProbe(t, ctx, probe.created, "foreground deadline armed before the lock")
	cancelCaller()
	close(release)
	if err := tool1AwaitProbe(t, ctx, pollDone, "healthy poll reply"); err != nil {
		t.Fatal(err)
	}
	err := tool1AwaitProbe(t, ctx, response, "canceled foreground reply")
	if !errors.Is(err, context.Canceled) || late.Load() != 0 {
		t.Fatalf("a canceled-before-dispatch foreground call reached the transport (%d calls)", late.Load())
	}
	expired, stopExpired := context.WithDeadline(ctx, time.Time{})
	defer stopExpired()
	if err := remote.call(expired, sidecarControlMethodHarnessRespondUi, nil, true, nil); !errors.Is(err, context.DeadlineExceeded) || late.Load() != 0 {
		t.Fatal("an already expired foreground call reached the transport")
	}
	if err := remote.call(ctx, sidecarControlMethodStatus, nil, false, nil); err != nil || dials.Load() != 1 || closed.Load() != 0 {
		t.Fatal("canceling a queued call invalidated the healthy connection")
	}
}
