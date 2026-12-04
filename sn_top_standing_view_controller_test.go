//go:build !ios_extension

// Drives the standing controller through the authenticated GET seam with a
// fake clock and an explicit reply for each read.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// These methods are promoted on both of the SDK's device types.
type snTopStandingOpener interface {
	OpenSnTopStandingViewController() *SnTopStandingViewController
}

var (
	_ snTopStandingOpener = (*DeviceLocal)(nil)
	_ snTopStandingOpener = (*DeviceRemote)(nil)
)

// Supplies the device methods a controller uses without starting a tunnel.
type snTopStandingTestDevice struct {
	Device
	api *Api
}

func (self *snTopStandingTestDevice) GetApi() *Api { return self.api }

func (self *snTopStandingTestDevice) AddJwtRefreshListener(listener JwtRefreshListener) Sub {
	return self.api.AddJwtRefreshListener(listener)
}

func (self *snTopStandingTestDevice) AddAuthLogoutListener(listener AuthLogoutListener) Sub {
	return self.api.AddAuthLogoutListener(listener)
}

// Collects listener notifications on the test's channel.
type snTopStandingTestListener chan struct{}

func (self snTopStandingTestListener) StandingChanged() {
	self <- struct{}{}
}

// Captures the request and gives the test custody of its response.
type snTopStandingTestRequest struct {
	ctx   context.Context
	byJwt string
	reply chan snTopStandingTestReply
}

type snTopStandingTestReply struct {
	body []byte
	err  error
}

// Delivers one real response shape through the API decoder.
func (self snTopStandingTestRequest) answer(t *testing.T, position int, tempo int64) {
	t.Helper()
	body, err := json.Marshal(&SnTopMeResult{
		Snapshot: &SnTopSnapshot{Id: "fixture", TempoIndex: tempo, ComputedAt: NewTimeUnixMilli(1000)},
		Me: &SnTopMe{Row: &SnTopRow{
			Position: position, Margin: -0.25, Label: SnTopLabelEstimate, Trend: 2,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	self.reply <- snTopStandingTestReply{body: body}
	synctest.Wait()
}

// Installs a synthetic signed-in device and a bounded API stand-in. The stale
// reply fixture deliberately waits past cancellation until the test releases it.
func newSnTopStandingTestDevice(t *testing.T, holdCanceledReply bool) (*snTopStandingTestDevice, chan snTopStandingTestRequest) {
	t.Helper()
	api := newApi(t.Context(), nil, "https://api.example")
	t.Cleanup(api.Close)
	api.SetByJwt(credentialTestClientJwt(t, credentialTestNetworkId, "standing"))
	requests := make(chan snTopStandingTestRequest, 8)
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if requestUrl != "https://api.example/sn/top/me" {
			t.Error("standing read did not use the existing endpoint")
		}
		request := snTopStandingTestRequest{ctx: ctx, byJwt: byJwt, reply: make(chan snTopStandingTestReply, 1)}
		requests <- request
		if holdCanceledReply {
			reply := <-request.reply
			return reply.body, reply.err
		}
		select {
		case reply := <-request.reply:
			return reply.body, reply.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	return &snTopStandingTestDevice{api: api}, requests
}

// Claims the next read only after the worker has reached a stable point.
func takeSnTopStandingTestRequest(t *testing.T, requests <-chan snTopStandingTestRequest) snTopStandingTestRequest {
	t.Helper()
	synctest.Wait()
	select {
	case request := <-requests:
		return request
	default:
		t.Fatal("no standing read arrived")
		return snTopStandingTestRequest{}
	}
}

// The three screens get one device-owned controller and one read. Refreshes
// share the in-flight request and the interval, and detaching stops polling.
func TestSnTopStandingViewControllerSharesReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, false)
		manager := newViewControllerManager(t.Context(), device)
		defer manager.Close()
		controller := manager.OpenSnTopStandingViewController()
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("opening the controller started a read without a listener")
		}
		listeners := make([]snTopStandingTestListener, 3)
		var subscriptions []Sub
		for i := range listeners {
			opened := manager.OpenSnTopStandingViewController()
			if opened != controller {
				t.Fatal("each reader must get the same controller")
			}
			listeners[i] = make(snTopStandingTestListener, 4)
			subscriptions = append(subscriptions, opened.AddStandingListener(listeners[i]))
		}
		request := takeSnTopStandingTestRequest(t, requests)
		if request.byJwt != device.api.GetByJwt() {
			t.Fatal("read did not carry the active device credential")
		}
		controller.Refresh()
		request.answer(t, 173, 7)
		controller.Refresh()
		synctest.Wait()
		standing := controller.GetStanding()
		if standing == nil || standing.Position != 173 || standing.Margin != -0.25 || standing.Label != SnTopLabelEstimate ||
			standing.Trend != 2 || standing.Snapshot == nil || standing.Snapshot.TempoIndex != 7 {
			t.Fatalf("unexpected standing %+v", standing)
		}
		standing.Position = 1
		standing.Snapshot.TempoIndex = 99
		standing.Snapshot.ComputedAt.TimeStr = "changed by a reader"
		next := controller.GetStanding()
		if next.Position != 173 || next.Snapshot.TempoIndex != 7 || next.Snapshot.ComputedAt.TimeStr == "changed by a reader" {
			t.Fatal("a caller mutated the controller's standing")
		}
		for i, subscription := range subscriptions {
			if len(listeners[i]) != 1 {
				t.Errorf("reader %d got %d updates, want one", i, len(listeners[i]))
			}
			subscription.Close()
		}
		<-time.After(defaultSnTopStandingSettings().snapshotTempo)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("another read started after all listeners detached")
		}
	})
}

// Equal results and older snapshots are quiet. A successful unranked answer
// still carries its newer snapshot and tells the screen once.
func TestSnTopStandingViewControllerDeliversChangedStanding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, false)
		settings := snTopStandingSettings{snapshotTempo: time.Minute, readTimeout: 10 * time.Second}
		controller := newSnTopStandingViewController(t.Context(), device, settings)
		defer controller.Close()
		listener := make(snTopStandingTestListener, 4)
		defer controller.AddStandingListener(listener).Close()

		takeSnTopStandingTestRequest(t, requests).answer(t, 173, 7)
		<-time.After(settings.snapshotTempo)
		takeSnTopStandingTestRequest(t, requests).answer(t, 173, 7)
		<-time.After(settings.snapshotTempo)
		takeSnTopStandingTestRequest(t, requests).answer(t, 80, 6)
		if len(listener) != 1 || controller.GetStanding().Position != 173 {
			t.Fatal("an equal or older answer replaced the displayed result")
		}
		<-time.After(settings.snapshotTempo)
		takeSnTopStandingTestRequest(t, requests).answer(t, 0, 8)
		standing := controller.GetStanding()
		if len(listener) != 2 || standing == nil || standing.Position != 0 || standing.Snapshot.TempoIndex != 8 {
			t.Fatal("the unranked result was not delivered with its snapshot exactly once")
		}
	})
}

// A replacement login clears a cached result and cancels old work. A late
// answer from that work cannot restore the old account's standing.
func TestSnTopStandingViewControllerDropsPreviousAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, true)
		settings := snTopStandingSettings{snapshotTempo: time.Minute, readTimeout: 10 * time.Second}
		controller := newSnTopStandingViewController(t.Context(), device, settings)
		defer controller.Close()
		listener := make(snTopStandingTestListener, 4)
		defer controller.AddStandingListener(listener).Close()

		takeSnTopStandingTestRequest(t, requests).answer(t, 173, 7)
		<-time.After(settings.snapshotTempo)
		oldRequest := takeSnTopStandingTestRequest(t, requests)
		newJwt := credentialTestClientJwt(t, NewId().String(), "replacement")
		device.api.SetByJwt(newJwt)
		if controller.GetStanding() != nil || oldRequest.ctx.Err() == nil {
			t.Error("the account change left its standing or read active")
		}
		oldRequest.answer(t, 80, 8)
		currentRequest := takeSnTopStandingTestRequest(t, requests)
		if currentRequest.byJwt != newJwt || controller.GetStanding() != nil || len(listener) != 2 {
			t.Error("the previous account's answer was published after its removal")
		}
		currentRequest.answer(t, 21, 8)
		if standing := controller.GetStanding(); standing == nil || standing.Position != 21 || len(listener) != 3 {
			t.Fatal("standing from the current account was not delivered")
		}
	})
}

// Transport errors and deadlines keep the last good result and the cadence.
func TestSnTopStandingViewControllerFailedReadPreservesStanding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, false)
		settings := snTopStandingSettings{snapshotTempo: time.Minute, readTimeout: 10 * time.Second}
		controller := newSnTopStandingViewController(t.Context(), device, settings)
		defer controller.Close()
		listener := make(snTopStandingTestListener, 4)
		defer controller.AddStandingListener(listener).Close()

		takeSnTopStandingTestRequest(t, requests).answer(t, 173, 7)
		<-time.After(settings.snapshotTempo)
		request := takeSnTopStandingTestRequest(t, requests)
		request.reply <- snTopStandingTestReply{err: errors.New("fixture read failed")}
		synctest.Wait()
		controller.Refresh()
		synctest.Wait()
		if len(requests) != 0 || len(listener) != 1 {
			t.Fatal("a failed read retried early or notified readers")
		}
		<-time.After(settings.snapshotTempo)
		request = takeSnTopStandingTestRequest(t, requests)
		<-time.After(settings.readTimeout)
		synctest.Wait()
		standing := controller.GetStanding()
		if !errors.Is(request.ctx.Err(), context.DeadlineExceeded) || standing == nil || standing.Position != 173 || len(listener) != 1 {
			t.Fatal("the deadline did not preserve the last successful standing")
		}
	})
}

// A routine refresh of the same client credential preserves its cached
// standing and uses the new token at the next tempo.
func TestSnTopStandingViewControllerKeepsAccountOnTokenRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, false)
		settings := snTopStandingSettings{snapshotTempo: time.Minute, readTimeout: 10 * time.Second}
		controller := newSnTopStandingViewController(t.Context(), device, settings)
		defer controller.Close()
		listener := make(snTopStandingTestListener, 4)
		defer controller.AddStandingListener(listener).Close()
		takeSnTopStandingTestRequest(t, requests).answer(t, 173, 7)

		refreshed := credentialTestClientJwt(t, credentialTestNetworkId, "refreshed")
		if !device.api.setRefreshedByJwt(device.api.GetByJwt(), refreshed) {
			t.Fatal("fixture refresh was rejected")
		}
		synctest.Wait()
		if standing := controller.GetStanding(); standing == nil || standing.Position != 173 || len(listener) != 1 || len(requests) != 0 {
			t.Fatal("a same-account refresh disturbed the standing or cadence")
		}
		<-time.After(settings.snapshotTempo)
		request := takeSnTopStandingTestRequest(t, requests)
		if request.byJwt != refreshed {
			t.Fatal("the next read did not carry the refreshed credential")
		}
		request.answer(t, 173, 7)
	})
}
