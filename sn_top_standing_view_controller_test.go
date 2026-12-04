//go:build !ios_extension

// Drives the standing controller through the authenticated GET seam with a
// fake clock and an explicit reply for each read.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// These methods are promoted on both of the SDK's device types.
type snTopStandingOpener interface {
	OpenSnTopStandingViewController() *SnTopStandingViewController
}

var (
	_ snTopStandingOpener = (*DeviceLocal)(nil)
	_ snTopStandingOpener = (*DeviceRemote)(nil)
)

// Keeps the production read limit and uses short virtual times in the tests.
func snTopStandingTestSettings() snTopStandingSettings {
	settings := defaultSnTopStandingSettings()
	settings.snapshotTempo = time.Minute
	settings.readTimeout = 10 * time.Second
	return settings
}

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

// Records both notifications and resource cleanup on the native adapter's optional path.
type snTopStandingTestCallback struct {
	changed  func()
	detached func()
}

func (self snTopStandingTestCallback) StandingChanged() {
	self.changed()
}

func (self snTopStandingTestCallback) StandingListenerDetached() {
	if self.detached != nil {
		self.detached()
	}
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
			select {
			case reply := <-request.reply:
				return reply.body, reply.err
			case <-t.Context().Done():
				return nil, t.Context().Err()
			}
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
		settings := snTopStandingTestSettings()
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

// A callback can read state and close its own and a later registration in the same notification.
func TestSnTopStandingViewControllerSkipsRetiredListenerInCurrentDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, false)
		controller := newSnTopStandingViewController(t.Context(), device, snTopStandingTestSettings())
		defer controller.Close()

		called := make(snTopStandingTestListener, 2)
		removed := make(snTopStandingTestListener, 2)
		firstReturned := make(chan struct{}, 1)
		var first, second Sub
		first = controller.AddStandingListener(snTopStandingTestCallback{changed: func() {
			if standing := controller.GetStanding(); standing == nil || standing.Position != 173 {
				t.Error("the listener could not read its standing")
			}
			second.Close()
			first.Close()
			firstReturned <- struct{}{}
		}})
		second = controller.AddStandingListener(snTopStandingTestCallback{
			changed:  called.StandingChanged,
			detached: removed.StandingChanged,
		})
		takeSnTopStandingTestRequest(t, requests).answer(t, 173, 7)
		if len(firstReturned) != 1 || len(removed) != 1 || len(called) != 0 {
			t.Fatalf("first returned %d times, later listener closed %d times and called %d times",
				len(firstReturned), len(removed), len(called))
		}
		second.Close()
		if len(removed) != 1 {
			t.Fatal("closing a retired listener repeated its cleanup")
		}
	})
}

// A closed controller retires both the registrations it held and one it cannot accept.
func TestSnTopStandingViewControllerDetachesOnCloseAndRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, _ := newSnTopStandingTestDevice(t, false)
		controller := newSnTopStandingViewController(t.Context(), device, snTopStandingTestSettings())
		defer controller.Close()
		controller.Stop()
		removed := make(snTopStandingTestListener, 3)
		listener := snTopStandingTestCallback{
			changed:  func() { t.Error("the paused or closed controller invoked a listener") },
			detached: removed.StandingChanged,
		}
		first := controller.AddStandingListener(listener)
		controller.Close()
		synctest.Wait()
		if len(removed) != 1 {
			t.Fatal("the closed controller did not release its registration")
		}
		rejected := controller.AddStandingListener(listener)
		if len(removed) != 2 {
			t.Fatal("refusal did not release the incoming registration")
		}
		first.Close()
		rejected.Close()
		if len(removed) != 2 {
			t.Fatal("the subscriptions repeated callback cleanup")
		}
	})
}

// A replacement login delivers the clear and starts its read while the
// canceled transport is still held. Its late answer cannot overwrite the
// replacement account's standing.
func TestSnTopStandingViewControllerDropsPreviousAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, true)
		settings := snTopStandingTestSettings()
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
		synctest.Wait()
		if len(listener) != 2 {
			t.Error("readers did not hear the clear while the canceled transport was still held")
		}
		currentRequest := takeSnTopStandingTestRequest(t, requests)
		if currentRequest.byJwt != newJwt || controller.GetStanding() != nil {
			t.Error("the replacement read used the previous account")
		}
		currentRequest.answer(t, 21, 8)
		oldRequest.answer(t, 80, 9)
		if standing := controller.GetStanding(); standing == nil || standing.Position != 21 || len(listener) != 3 {
			t.Fatal("the late answer disturbed the replacement account's standing")
		}
	})
}

// Account churn cannot grow transport work without bound. When a canceled one
// returns, the current account can use its slot.
func TestSnTopStandingViewControllerBoundsCanceledReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, true)
		controller := newSnTopStandingViewController(t.Context(), device, snTopStandingTestSettings())
		defer controller.Close()
		listener := make(snTopStandingTestListener, 4)
		defer controller.AddStandingListener(listener).Close()

		first := takeSnTopStandingTestRequest(t, requests)
		device.api.SetByJwt(credentialTestClientJwt(t, NewId().String(), "second account"))
		second := takeSnTopStandingTestRequest(t, requests)
		currentJwt := credentialTestClientJwt(t, NewId().String(), "third account")
		device.api.SetByJwt(currentJwt)
		synctest.Wait()
		if len(requests) != 0 || first.ctx.Err() == nil || second.ctx.Err() == nil {
			t.Fatal("account churn exceeded the read limit or left a retired context live")
		}
		first.answer(t, 11, 8)
		current := takeSnTopStandingTestRequest(t, requests)
		if current.byJwt != currentJwt || controller.GetStanding() != nil {
			t.Error("the released read slot did not go to the current account")
		}
		current.answer(t, 33, 8)
		second.answer(t, 22, 9)
		if standing := controller.GetStanding(); standing == nil || standing.Position != 33 || len(listener) != 1 {
			t.Fatal("a retired read published a standing")
		}
		controller.Close()
		synctest.Wait()
		if len(device.api.networkSessionsListeners.Get()) != 0 || len(device.api.jwtRefreshListeners.Get()) != 0 ||
			len(device.api.authLogoutListeners.Get()) != 0 {
			t.Fatal("closing the controller left credential observers attached")
		}
	})
}

// A rotation between reservation and dispatch leaves an unsent refresh due.
// Once a read actually dispatches, the next one waits for the full interval.
func TestSnTopStandingViewControllerRetriesUnsentReadAfterTokenRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, _ := newSnTopStandingTestDevice(t, false)
		var sent []string
		device.api.setHttpGetRaw(func(_ context.Context, _ string, byJwt string) ([]byte, error) {
			sent = append(sent, byJwt)
			return []byte(snTopTestMeJson), nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		settings := defaultSnTopStandingSettings()
		controller := &SnTopStandingViewController{
			ctx:       ctx,
			cancel:    cancel,
			api:       device.api,
			settings:  settings,
			wake:      make(chan struct{}, 1),
			listeners: connect.NewCallbackList[*snTopStandingRegistration](),
		}
		controller.Refresh()
		_, stale, _ := controller.step()
		if stale == nil {
			t.Fatal("refresh did not reserve a read")
		}
		refreshed := credentialTestClientJwt(t, credentialTestNetworkId, "rotated before dispatch")
		if !device.api.setRefreshedByJwt(device.api.GetByJwt(), refreshed) {
			t.Fatal("fixture refresh was rejected")
		}
		controller.readStanding(stale)
		if len(sent) != 0 {
			t.Fatal("the superseded credential was sent")
		}
		_, current, _ := controller.step()
		if current == nil {
			t.Fatal("skipping an unsent read consumed the refresh")
		}
		controller.readStanding(current)
		if standing := controller.GetStanding(); len(sent) != 1 || sent[0] != refreshed || standing == nil || standing.Position != 230 {
			t.Fatal("the refreshed credential did not receive a standing")
		}
		defer controller.AddStandingListener(make(snTopStandingTestListener, 1)).Close()
		controller.step() // take the standing change before inspecting the cadence
		controller.Refresh()
		_, next, delay := controller.step()
		if next != nil || delay != settings.snapshotTempo {
			t.Fatalf("after dispatch the next read waited %v, want %v", delay, settings.snapshotTempo)
		}
	})
}

// An old invocation's GET refuses its request without ending a replacement
// login with identical token bytes. A current invocation still processes 401.
func TestSnTopStandingViewControllerBoundGetRejectsOnlyItsLogin(t *testing.T) {
	api := newApi(t.Context(), nil, "https://api.example")
	t.Cleanup(api.Close)
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	byJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(byJwt)
	oldRead := api.getHttpGetRaw(api.sessionCredentialGeneration())
	api.SetByJwt(byJwt)
	requestUrl := "https://api.example/sn/top/me"
	if _, err := oldRead(t.Context(), requestUrl, byJwt); !ConfirmedClientRefreshRejection(err) {
		t.Fatal("the previous account's request did not receive the fixture refusal")
	}
	if api.GetByJwt() != byJwt {
		t.Fatal("a delayed refusal ended the replacement login")
	}
	currentRead := api.getHttpGetRaw(api.sessionCredentialGeneration())
	if _, err := currentRead(t.Context(), requestUrl, byJwt); !ConfirmedClientRefreshRejection(err) {
		t.Fatal("the current account's request did not receive the fixture refusal")
	}
	if api.GetByJwt() != "" {
		t.Fatal("a refusal of the current credential was ignored")
	}
}

// Transport errors and deadlines keep the last good result and the cadence.
func TestSnTopStandingViewControllerFailedReadPreservesStanding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, requests := newSnTopStandingTestDevice(t, false)
		settings := snTopStandingTestSettings()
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
		settings := snTopStandingTestSettings()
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
