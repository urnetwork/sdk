//go:build !js

package sdk

// The limit of what a device rpc session holds unread
// (deviceRpcSettings.MuxMaxQueuedBytes). The reader of the connection is shared
// by both streams and never waits for one of them, so a frame past the limit
// ends the session at once. The calls in flight then say so, and the remote's
// next calls go over its next session.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/rpc"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A stream whose reader is not scheduled until held closes.
type testingRpcHeldReadConn struct {
	net.Conn
	held chan struct{}
}

func (self *testingRpcHeldReadConn) Read(p []byte) (int, error) {
	<-self.held
	return self.Conn.Read(p)
}

// An rpc in each direction at once, each with a request and an answer near the
// largest frame, over the custom framing with the production frame and queue
// sizes. At each end in turn the readers take nothing, so the request of one
// direction and the answer of the other are both unread there, which is more
// than the limit. The session ends with no time passed, the limit is never
// passed, the calls of that end name it, and nothing stays held. The bubble's
// clock and the held readers make the order the same on any machine.
func TestDeviceRpcReceivePastTheLimitEndsTheSession(t *testing.T) {
	for _, heldEnd := range []int{0, 1} {
		runDeviceRpcSendDrainSynctest(t, func(t *testing.T) {
			settings := h1PlusRpcSettings()
			left, right := net.Pipe()
			defer left.Close()
			defer right.Close()
			muxes := make([]*deviceRpcMux, 0, 2)
			for _, raw := range []net.Conn{left, right} {
				framed, err := connect.NewFramedMessageConn(raw, connect.H1FramerXlProtocol, int(settings.maxFrameBytes()), nil)
				if err != nil {
					t.Fatal(err)
				}
				mux := newDeviceRpcMux(t.Context(), framed, settings)
				defer mux.close()
				muxes = append(muxes, mux)
			}
			held := make(chan struct{})
			stream := func(end int, tag uint8) net.Conn {
				if end == heldEnd {
					return &testingRpcHeldReadConn{Conn: muxes[end].conns[tag], held: held}
				}
				return muxes[end].conns[tag]
			}

			forwardServer, reverseServer := rpc.NewServer(), rpc.NewServer()
			for _, server := range []*rpc.Server{forwardServer, reverseServer} {
				if err := server.RegisterName("Echo", &h1PlusRpcEcho{}); err != nil {
					t.Fatal(err)
				}
			}
			go forwardServer.ServeConn(stream(1, deviceRpcStreamForward))
			go reverseServer.ServeConn(stream(0, deviceRpcStreamReverse))
			// each end's client: end 0 calls forward, end 1 calls in reverse
			clients := []*deviceRpcClient{
				newDeviceRpcClient(stream(0, deviceRpcStreamForward)),
				newDeviceRpcClient(stream(1, deviceRpcStreamReverse)),
			}

			payload := h1PlusRpcPayload(int(settings.maxFrameBytes()) - 4096)
			startTime := time.Now()
			results := []chan error{make(chan error, 1), make(chan error, 1)}
			for end, client := range clients {
				go func() {
					var reply []byte
					results[end] <- client.Call("Echo.Echo", H1PlusRpcEchoArgs{Payload: payload}, &reply)
				}()
			}

			synctest.Wait()
			if muxes[heldEnd].ctx.Err() == nil {
				t.Errorf("end %d: the session goes on with more unread than its limit", heldEnd)
			}
			if _, peak, maxBytes := muxes[heldEnd].receiveBytes.stats(); maxBytes < peak || peak < int64(len(payload)) {
				t.Errorf("end %d: held at most %d bytes unread, of %d", heldEnd, peak, maxBytes)
			}
			// a session that did not end would have its readers back here, so
			// the test fails above and does not hang
			close(held)
			for end, result := range results {
				err := <-result
				if err == nil {
					t.Errorf("end %d: the call of end %d succeeded over a session that ended", heldEnd, end)
				} else if end == heldEnd && !errors.Is(err, errDeviceRpcReceiveLimit) {
					t.Errorf("end %d: its call failed with %q, want the limit named", heldEnd, err)
				}
			}
			if waited := time.Since(startTime); waited != 0 {
				t.Errorf("end %d: the session and its calls ended after %s", heldEnd, waited)
			}
			synctest.Wait()
			for end, mux := range muxes {
				if used, _, _ := mux.receiveBytes.stats(); used != 0 {
					t.Errorf("end %d: end %d keeps %d bytes after its session", heldEnd, end, used)
				}
			}
		})
	}
}

const (
	testingRpcSessionEndFrameByteCount = 1024
	testingRpcFrameLimitText           = "device rpc frame exceeds 1024-byte limit"
)

// The ways a session ends that its limits decide, and one they do not: more
// unread bytes than the queues hold, more unread frames than one stream's queue
// holds, a frame to send above the largest, and the peer's close. mux is this
// end, and want the text its call in flight fails with.
var testingRpcSessionEnds = []struct {
	name string
	end  func(t *testing.T, mux *deviceRpcMux, peer *deviceRpcMux)
	want string
}{
	{name: "unread bytes", want: errDeviceRpcReceiveLimit.Error(), end: func(t *testing.T, mux *deviceRpcMux, peer *deviceRpcMux) {
		for range 3 {
			peer.conns[deviceRpcStreamForward].Write(make([]byte, testingRpcSessionEndFrameByteCount-1))
		}
	}},
	{name: "unread frames", want: errDeviceRpcReceiveLimit.Error(), end: func(t *testing.T, mux *deviceRpcMux, peer *deviceRpcMux) {
		for range 5 {
			peer.conns[deviceRpcStreamForward].Write([]byte{1})
		}
	}},
	{name: "a frame to send", want: testingRpcFrameLimitText, end: func(t *testing.T, mux *deviceRpcMux, peer *deviceRpcMux) {
		_, err := mux.conns[deviceRpcStreamForward].Write(make([]byte, testingRpcSessionEndFrameByteCount))
		if err == nil || err.Error() != testingRpcFrameLimitText {
			t.Errorf("a frame above the largest was refused with %v", err)
		}
	}},
	{name: "no limit", want: "unexpected EOF", end: func(t *testing.T, mux *deviceRpcMux, peer *deviceRpcMux) {
		peer.close()
	}},
}

// The error of a call in flight on one stream, which nobody answers, once end
// has ended its session over the other.
func testingRpcErrorOfTheCallInFlight(
	t *testing.T,
	end func(t *testing.T, mux *deviceRpcMux, peer *deviceRpcMux),
) (callError error) {
	t.Helper()
	runDeviceRpcSendDrainSynctest(t, func(t *testing.T) {
		settings := h1PlusRpcSettings()
		// room for two frames of the largest size, and four of any
		settings.MuxMaxFrameBytes = testingRpcSessionEndFrameByteCount
		settings.MuxMaxQueuedBytes = 2 * testingRpcSessionEndFrameByteCount
		settings.MuxReceiveBufferSize = 4
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		muxes := make([]*deviceRpcMux, 0, 2)
		for _, raw := range []net.Conn{left, right} {
			framed, err := connect.NewFramedMessageConn(raw, connect.H1FramerXlProtocol, int(settings.maxFrameBytes()), nil)
			if err != nil {
				t.Fatal(err)
			}
			mux := newDeviceRpcMux(t.Context(), framed, settings)
			defer mux.close()
			muxes = append(muxes, mux)
		}
		client := newDeviceRpcClient(muxes[0].conns[deviceRpcStreamReverse])
		call := client.Go("Echo.Echo", H1PlusRpcEchoArgs{}, new([]byte), make(chan *deviceRpcCall, 1))

		synctest.Wait()
		end(t, muxes[0], muxes[1])
		synctest.Wait()
		if muxes[0].ctx.Err() == nil {
			t.Error("the session goes on")
			muxes[0].close()
		}
		callError = (<-call.Done).Error
	})
	return
}

// Every way this end closes a session over a limit names it to the calls of
// both streams. A session that ends without a limit passed still reads as the
// end of the stream.
func TestDeviceRpcSessionEndNamesTheLimit(t *testing.T) {
	for _, c := range testingRpcSessionEnds {
		if err := testingRpcErrorOfTheCallInFlight(t, c.end); err == nil || err.Error() != c.want {
			t.Errorf("%s: the call in flight failed with %v, want %q", c.name, err, c.want)
		}
	}
}

// A token refresh or a registration that a session's end left without an
// answer is unavailable, to be tried again, also when the session ended at a
// limit: it is no refusal of the credential.
func TestClientControlRequestOverASessionThatEndedIsUnavailable(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt("synthetic-network-credential")
	for _, c := range testingRpcSessionEnds {
		callError := testingRpcErrorOfTheCallInFlight(t, c.end)
		if !transientClientControlRequestError(callError) {
			t.Errorf("%s: %v reads as a verdict on the request", c.name, callError)
		}
		api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return nil, callError })
		_, err := api.RefreshJwtSyncWithContext(ctx)
		var refreshUnavailable *ClientControlUnavailableError
		if !errors.As(err, &refreshUnavailable) || !errors.Is(err, callError) {
			t.Errorf("%s: the refresh failed with %v, want it unavailable for its cause", c.name, err)
		}
		api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) { return nil, callError })
		_, err = api.RegisterNetworkClientSyncWithContext(ctx, networkClientRegistrationTestArgs())
		var registrationUnavailable *NetworkClientRegistrationUnavailableError
		if !errors.As(err, &registrationUnavailable) || !errors.Is(err, callError) {
			t.Errorf("%s: the registration failed with %v, want it unavailable for its cause", c.name, err)
		}
	}
}

// A sign-in call that a session's end left without an answer reads as not
// reachable, and the remote's attempt over it as the end of the stream, also
// when the session ended at a limit.
func TestSignInFailureKindOverASessionThatEndedIsUnreachable(t *testing.T) {
	for _, c := range testingRpcSessionEnds {
		callError := testingRpcErrorOfTheCallInFlight(t, c.end)
		if got := SignInFailureKindForError(callError); got != SignInFailureKindUnreachable {
			t.Errorf("%s: SignInFailureKindForError(%v) = %q, want %q", c.name, callError, got, SignInFailureKindUnreachable)
		}
		if got := deviceRpcAttemptErrorResult(callError); got != "eof" {
			t.Errorf("%s: deviceRpcAttemptErrorResult(%v) = %q, want %q", c.name, callError, got, "eof")
		}
	}
}

// An app's remote whose session ends at the limit while it waits for an api
// answer: that call fails, the remote opens its next session by itself, and the
// next call gets its whole answer over it. The remote, the device and their
// listener are the production ones.
func TestDeviceRemoteCallsGoOnAfterTheReceiveLimitEndedItsSession(t *testing.T) {
	pair := newTestingRpcQueuePair(t, nil)
	session := pair.device.appRpcAcceptedCount.Load()
	mux := func() *deviceRpcMux {
		pair.remote.stateLock.Lock()
		defer pair.remote.stateLock.Unlock()
		return pair.remote.service.client.conn.(*deviceRpcMuxConn).mux
	}()

	asked := make(chan struct{})
	ask := sync.OnceFunc(func() { close(asked) })
	answered := make(chan struct{})
	answer := sync.OnceFunc(func() { close(answered) })
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ask()
		<-answered
		w.Write([]byte("{}"))
	}))
	t.Cleanup(api.Close)
	// before the close of the api, which waits for its handlers
	t.Cleanup(answer)
	result := make(chan error, 1)
	go func() {
		_, err := pair.remote.httpGetRaw(t.Context(), api.URL+"/answer", "")
		result <- err
	}()
	select {
	case <-asked:
	case <-time.After(30 * time.Second):
		t.Fatal("the request did not reach the api")
	}

	// the queue is full of what nobody read, so the next frame is past it
	room := 0
	if !testing_waitFor(30*time.Second, func() bool {
		used, _, maxBytes := mux.receiveBytes.stats()
		room = int(maxBytes - used)
		return 0 < room && mux.receiveBytes.tryAcquire(room)
	}) {
		t.Fatal("the session's queue could not be filled")
	}
	defer mux.receiveBytes.release(room)
	answer()
	select {
	case err := <-result:
		if err == nil {
			t.Error("a call was answered over a session past its limit")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the call in flight did not end with its session")
	}
	<-mux.ctx.Done()
	if err := mux.endError(nil); !errors.Is(err, errDeviceRpcReceiveLimit) {
		t.Errorf("the session ended for %v, want the limit", err)
	}

	if !testing_waitFor(30*time.Second, func() bool {
		return pair.device.appRpcAcceptedCount.Load() == session+1 && pair.remote.GetRemoteConnected()
	}) {
		t.Fatalf("the remote did not open its next session: %d since", pair.device.appRpcAcceptedCount.Load()-session)
	}
	if err := pair.get(3*defaultDeviceRpcSettings().HttpChunkByteCount + 7); err != nil {
		t.Errorf("the next call failed: %v", err)
	}
	if accepted := pair.device.appRpcAcceptedCount.Load(); accepted != session+1 {
		t.Errorf("the remote opened %d sessions, want one", accepted-session)
	}
}
