package sdk

// A burst of calls from the app while the device serves a call that has not
// returned. The device reads a session's requests one at a time
// (DeviceLocalRpc.run), so the requests of the burst wait in the session's
// receive queue, which holds MuxReceiveBufferSize frames and closes the
// session, and every call on it, past them (deviceRpcMux.readLoop). The app's
// getters read in the background, one call for each value, so an app that
// comes to the foreground while the device serves a slow call makes such a
// burst.
//
// Both ends are the production mux and rpc client and server over an in-memory
// websocket pair (newSyntheticDeviceRpcWsPair), in a synctest bubble: the
// test waits until every goroutine is blocked, the device in the held call,
// before it lets the call return, so the burst has sent all it will.

import (
	"context"
	"testing"
	"testing/synctest"
)

// A service whose Hold waits until released, and whose Echo answers at once.
type testingRpcCallBurstService struct {
	held    chan struct{}
	release chan struct{}
}

func (self *testingRpcCallBurstService) Hold(arg int, reply *int) error {
	close(self.held)
	<-self.release
	*reply = arg
	return nil
}

func (self *testingRpcCallBurstService) Echo(arg int, reply *int) error {
	*reply = arg
	return nil
}

// 64 calls while the device holds one: the session stays up, and every call
// is answered once the held call returns. The 33rd request queued at the
// device closed the session, and every call failed.
func TestDeviceRpcCallBurstWhileTheDeviceHoldsACallKeepsTheSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := defaultDeviceRpcSettings()
		settings.DisableLogging = true
		// no keepalive timers in the bubble
		settings.KeepAliveTimeout = 0
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		appWs, deviceWs := newSyntheticDeviceRpcWsPair(ctx, cancel)
		appMux := newDeviceRpcMux(ctx, appWs, settings)
		deviceMux := newDeviceRpcMux(ctx, deviceWs, settings)

		service := &testingRpcCallBurstService{
			held:    make(chan struct{}),
			release: make(chan struct{}),
		}
		server := newDeviceRpcServer("Burst", service, newDeviceRpcMethods(map[string]any{
			"Hold": (*testingRpcCallBurstService).Hold,
			"Echo": (*testingRpcCallBurstService).Echo,
		}))
		served := make(chan struct{})
		go func() {
			defer close(served)
			// one request at a time, as DeviceLocalRpc.run serves them
			codec := newGobServerCodec(deviceMux.conns[deviceRpcStreamForward])
			for server.ServeRequest(codec) == nil {
			}
		}()
		client := newDeviceRpcClient(appMux.conns[deviceRpcStreamForward])

		var holdReply int
		holdCall := client.Go("Burst.Hold", -1, &holdReply, make(chan *deviceRpcCall, 1))
		<-service.held

		const burstCount = 64
		replies := make([]int, burstCount)
		done := make(chan *deviceRpcCall, burstCount)
		for i := range burstCount {
			go client.Go("Burst.Echo", i, &replies[i], done)
		}
		// the burst has sent what it will while the device holds the call
		synctest.Wait()
		sessionClosed := deviceMux.ctx.Err() != nil
		close(service.release)

		if call := <-holdCall.Done; call.Error != nil {
			t.Errorf("the held call failed: %v", call.Error)
		}
		errorCount := 0
		for range burstCount {
			if call := <-done; call.Error != nil {
				errorCount += 1
			}
		}
		if sessionClosed {
			t.Errorf("the burst of %d calls closed the session while the device held a call", burstCount)
		}
		if 0 < errorCount {
			t.Errorf("%d of %d calls of the burst failed", errorCount, burstCount)
		}
		for i, reply := range replies {
			if errorCount == 0 && reply != i {
				t.Fatalf("call %d was answered %d", i, reply)
			}
		}

		client.Close()
		cancel()
		<-served
	})
}
