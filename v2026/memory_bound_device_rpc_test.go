package sdk

// DeviceLocalRpc's http-over-rpc relay (HttpGetRaw and HttpPostRaw) and its
// reverse notifications, as an app sends more than the extension takes. The
// relay holds a request and its answer in two stages, each admitting
// HttpMaxConcurrent (2): a fetch from the api, then the delivery of its answer
// to the app, which blocks while the app is slow or suspended. A worker takes
// its delivery slot before it gives up its fetch slot, so at most
// 2*HttpMaxConcurrent answers are held at once, each at most HttpMaxBodyBytes,
// and a call past a full fetch stage is refused at once: no goroutine, no
// decoded body. The notifications coalesce by kind (enqueueReverse): a slow
// app sheds intermediate values and the queue holds one per kind.
//
// TestDeviceLocalHttpAdmissionRejectsWithoutQueueing pins the fetch stage's
// refusal on a one-slot semaphore and TestDeviceRpcMemoryDefaultsAreBounded
// the defaults; these tests hold both stages full at barriers (the api's
// handler and the app's reverse handler) and drive many calls and
// notifications against them.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The app's end of the reverse rpc: each answer it is handed enters, then
// waits until release closes.
type memoryBoundRpcApp struct {
	entered   chan int
	release   chan struct{}
	inFlight  atomic.Int64
	maxFlight atomic.Int64
}

func (self *memoryBoundRpcApp) HttpResponse(httpResponse *DeviceRemoteHttpResponse, _ RpcVoid) error {
	flight := self.inFlight.Add(1)
	for {
		seen := self.maxFlight.Load()
		if flight <= seen || self.maxFlight.CompareAndSwap(seen, flight) {
			break
		}
	}
	self.entered <- len(httpResponse.BodyBytes)
	<-self.release
	self.inFlight.Add(-1)
	return nil
}

// Waits for n entries on entered, or fails after a diagnostic timeout; the
// entries are the synchronization, the timeout only names a stuck stage.
func memoryBoundRpcAwait[T any](t *testing.T, entered chan T, n int, stage string) []T {
	t.Helper()
	values := []T{}
	for range n {
		select {
		case value := <-entered:
			values = append(values, value)
		case <-time.After(30 * time.Second):
			t.Fatalf("the %s stage reached %d of %d entries", stage, len(values), n)
		}
	}
	return values
}

// With both stages held full (the api not answering, then the app not taking
// answers), gets and posts 2, 16, 128 and 1024 at a time: exactly 2*HttpMaxConcurrent
// are taken, every other call is refused without reaching the api, at most
// HttpMaxConcurrent fetches and HttpMaxConcurrent deliveries are ever out at
// once, and every answer is within HttpMaxBodyBytes.
func TestMemoryBoundDeviceLocalRpcHttpHoldsAtMostTwoFetchesAndTwoDeliveries(t *testing.T) {
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	maxConcurrent := settings.httpMaxConcurrent()
	const answerByteCount = 64 * 1024

	fetchEntered := make(chan struct{}, 4*maxConcurrent)
	fetchRelease := make(chan struct{})
	var fetchCount, fetchInFlight, fetchMaxFlight atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/synthetic/") {
			// the strategy's own probe of a fresh route before a post: not a
			// relayed call, so answered at once and not counted
			w.Write([]byte("{}"))
			return
		}
		fetchCount.Add(1)
		flight := fetchInFlight.Add(1)
		for {
			seen := fetchMaxFlight.Load()
			if flight <= seen || fetchMaxFlight.CompareAndSwap(seen, flight) {
				break
			}
		}
		fetchEntered <- struct{}{}
		select {
		case <-fetchRelease:
		case <-r.Context().Done():
		}
		fetchInFlight.Add(-1)
		w.Header().Set("Content-Type", "application/json")
		w.Write(make([]byte, answerByteCount))
	}))
	defer api.Close()

	app := &memoryBoundRpcApp{entered: make(chan int, 4*maxConcurrent), release: make(chan struct{})}
	appConn, reverseConn := net.Pipe()
	appServer := newDeviceRpcServer("DeviceRemoteRpc", app, newDeviceRpcMethods(map[string]any{
		"HttpResponse": (*memoryBoundRpcApp).HttpResponse,
	}))
	appDone := make(chan struct{})
	go func() {
		defer close(appDone)
		appServer.ServeConn(appConn)
	}()

	ctx, cancel := context.WithCancel(t.Context())
	strategy := newTestClientStrategy(ctx)
	local := &DeviceLocalRpc{
		ctx:             ctx,
		cancel:          cancel,
		deviceLocal:     &DeviceLocal{clientStrategy: strategy},
		settings:        settings,
		httpSem:         make(chan struct{}, maxConcurrent),
		httpDeliverySem: make(chan struct{}, maxConcurrent),
	}
	local.service = &rpcClientWithTimeout{
		ctx:    ctx,
		log:    settings.logger(),
		client: newDeviceRpcClient(reverseConn),
	}
	defer func() {
		cancel()
		local.workers.Wait()
		local.service.Close()
		appConn.Close()
		<-appDone
		strategy.Close()
	}()

	accepted := 0
	refused := 0
	// gets and posts by turns: both take the same two stages
	call := func(i int) bool {
		request := &DeviceRemoteHttpRequest{
			RequestId:  connect.NewId(),
			RequestUrl: fmt.Sprintf("%s/synthetic/%d", api.URL, i),
			ByJwt:      "synthetic-jwt",
		}
		var err error
		if i%2 == 0 {
			err = local.HttpGetRaw(request, nil)
		} else {
			request.RequestBodyBytes = []byte(`{"synthetic":true}`)
			err = local.HttpPostRaw(request, nil)
		}
		if err == nil {
			accepted += 1
			return true
		}
		refused += 1
		return false
	}
	callsAgainstFullStages := func(calls int) {
		t.Helper()
		before := fetchCount.Load()
		for i := range calls {
			if call(i) {
				t.Fatalf("a call past the full stages was taken (%d taken)", accepted)
			}
		}
		if fetchCount.Load() != before {
			t.Fatalf("%d refused calls reached the api", fetchCount.Load()-before)
		}
	}

	// the fetch stage full: the first calls are taken, the api holds them
	for i := range maxConcurrent {
		if !call(i) {
			t.Fatalf("call %d of an empty fetch stage was refused", i)
		}
	}
	memoryBoundRpcAwait(t, fetchEntered, maxConcurrent, "fetch")
	for _, calls := range []int{2, 16, 128, 1024} {
		callsAgainstFullStages(calls)
	}

	// the delivery stage full: the api answers, the app holds the answers;
	// each worker gave up its fetch slot before it reached the app
	close(fetchRelease)
	memoryBoundRpcAwait(t, app.entered, maxConcurrent, "delivery")
	// the fetch stage again: its answers wait for a delivery slot, holding
	// their fetch slots
	for i := range maxConcurrent {
		if !call(maxConcurrent + i) {
			t.Fatalf("call %d of an emptied fetch stage was refused", maxConcurrent+i)
		}
	}
	memoryBoundRpcAwait(t, fetchEntered, maxConcurrent, "second fetch")
	for _, calls := range []int{2, 16, 128, 1024} {
		callsAgainstFullStages(calls)
	}

	// the app takes the answers: the held workers deliver, and nothing more
	close(app.release)
	sizes := memoryBoundRpcAwait(t, app.entered, maxConcurrent, "second delivery")
	if accepted != 2*maxConcurrent || int(fetchCount.Load()) != accepted {
		t.Fatalf("%d calls taken and %d reached the api, want %d both", accepted, fetchCount.Load(), 2*maxConcurrent)
	}
	if fetchMaxFlight.Load() != int64(maxConcurrent) || app.maxFlight.Load() != int64(maxConcurrent) {
		t.Fatalf("at most %d fetches and %d deliveries were out at once, want %d each",
			fetchMaxFlight.Load(), app.maxFlight.Load(), maxConcurrent)
	}
	for _, size := range sizes {
		if settings.httpMaxBodyBytes() < size {
			t.Fatalf("an answer of %d bytes passed the %d-byte limit", size, settings.httpMaxBodyBytes())
		}
	}
	t.Logf("%d calls: %d taken, %d refused; at most %d answers of up to %d bytes held at once",
		accepted+refused, accepted, refused, 2*maxConcurrent, settings.httpMaxBodyBytes())
}

// Notifications to an app that takes none, 8 kinds 1, 64 and 4096 times each:
// the queue holds one pending notification per kind, last value wins, and the
// merged window monitor event holds one provider event per provider and one
// entry per window, whatever the number of events. Draining it empties it.
func TestMemoryBoundDeviceLocalRpcNotificationsCoalescePerKind(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	local := &DeviceLocalRpc{
		ctx:         ctx,
		cancel:      cancel,
		sendPending: map[string]func(){},
		sendSignal:  make(chan struct{}, 1),
	}
	const kindCount = 8
	const providerCount = 12
	const windowCount = 3
	providerIds := make([]connect.Id, providerCount)
	for i := range providerIds {
		providerIds[i] = connect.NewId()
	}
	windowIds := make([]connect.Id, windowCount)
	for i := range windowIds {
		windowIds[i] = connect.NewId()
	}

	notified := 0
	var lastValues [kindCount]int
	for _, repeats := range []int{1, 64, 4096} {
		for repeat := range repeats {
			for kind := range kindCount {
				value := notified
				local.enqueueReverse(fmt.Sprintf("DeviceRemoteRpc.SyntheticChanged%d", kind), func() {
					lastValues[kind] = value
				})
				notified += 1
			}
			providerId := providerIds[repeat%providerCount]
			local.enqueueWindowMonitorEvent(&DeviceRemoteWindowMonitorEvent{
				WindowIds:         map[connect.Id]bool{windowIds[repeat%windowCount]: true},
				WindowExpandEvent: &connect.WindowExpandEvent{TargetSize: repeat},
				ProviderEvents: map[connect.Id]*connect.ProviderEvent{
					providerId: {ClientId: providerId, State: connect.ProviderStateAdded},
				},
			})
		}
		local.sendMu.Lock()
		pending, order := len(local.sendPending), len(local.sendOrder)
		merged := local.sendWindowMonitorEvent
		local.sendMu.Unlock()
		if pending != kindCount+1 || order != kindCount+1 {
			t.Fatalf("after %d notifications %d are pending in an order of %d, want one per kind (%d)", notified, pending, order, kindCount+1)
		}
		if merged == nil || providerCount < len(merged.ProviderEvents) || windowCount < len(merged.WindowIds) {
			t.Fatalf("after %d window events the merged event holds %d providers and %d windows, want at most %d and %d",
				notified, len(merged.ProviderEvents), len(merged.WindowIds), providerCount, windowCount)
		}
	}

	// the app takes them: one delivery per kind, each the last value. A last
	// kind queued after them all is delivered after them all.
	drained := make(chan struct{})
	local.enqueueReverse("DeviceRemoteRpc.SyntheticBarrier", func() {
		close(drained)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.sendLoop()
	}()
	select {
	case <-drained:
	case <-time.After(30 * time.Second):
		t.Fatal("the send loop did not drain the queue")
	}
	cancel()
	<-done
	local.sendMu.Lock()
	defer local.sendMu.Unlock()
	if len(local.sendPending) != 0 || len(local.sendOrder) != 0 || local.sendWindowMonitorEvent != nil {
		t.Fatalf("the drained queue holds %d pending, %d ordered", len(local.sendPending), len(local.sendOrder))
	}
	for kind, value := range lastValues {
		if value != notified-kindCount+kind {
			t.Fatalf("kind %d delivered value %d, want its last %d", kind, value, notified-kindCount+kind)
		}
	}
}
