//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Connections() over a real daemon's socket: the daemon's page reaches the app's browser seam as a notification on the
// sign-in's own session, the shared session answering reads meanwhile, and the daemon's answer reaches the listener; the
// person leaving the page ends the daemon's wait, since the session goes with it.
func TestSidecarConnectionsSignInOverTheSocket(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	// a sign-in is the person's alone: whose call it is, the daemon reads from the processes above the caller
	ingest := sidecar.DefaultSidecarSettings().Ingest
	ingest.Processes = testSidecarProcesses
	daemon, err := sidecar.NewDaemon(t.Context(), &sidecar.DaemonSettings{
		Instance: "default", StateDirectory: filepath.Join(t.TempDir(), "state"), SocketPath: socketPath,
		Local: sidecar.DefaultSidecarSettings().LocalSettings, Version: testRemoteDaemonVersion, Log: sidecar.NewNoopLogger(),
		Processes: testSidecarProcesses, Ingest: ingest,
	})
	if err != nil {
		t.Fatal(err)
	}
	finish, left := make(chan struct{}), make(chan struct{})
	page := func(call *sidecar.DaemonCall) error {
		return call.Notify(sidecar.DaemonNotifyConnectionsConnectBrowser, &sidecar.DaemonConnectionBrowser{Url: "https://accounts.google.example/auth",
			RedirectUri: "http://127.0.0.1:49152/cb/google", ExpiresAtMs: 1767323045000})
	}
	for _, method := range []*sidecar.DaemonMethod{
		{Name: sidecarControlMethodStatus, Handler: func(context.Context, *sidecar.DaemonCall) (any, error) {
			return map[string]any{"instance": "default", "state": "online", "generation": 1}, nil
		}},
		{Name: sidecar.DaemonMethodConnectionsStatuses, Handler: func(context.Context, *sidecar.DaemonCall) (any, error) {
			return []*sidecar.ConnectionView{}, nil
		}},
		{Name: sidecar.DaemonMethodConnectionsConnect, Confirm: true, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			params := &sidecar.DaemonConnectionConnectParams{}
			if err := json.Unmarshal(call.Params, params); err != nil {
				return nil, err
			}
			if err := page(call); err != nil {
				return nil, err
			}
			if params.Purpose == sidecar.ConnectPurposeReplace {
				select {
				case <-call.SessionDone:
					close(left)
				case <-ctx.Done():
				}
				return nil, errors.New("the caller left")
			}
			select {
			case <-finish:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &sidecar.DaemonConnectionConnected{Connection: &sidecar.ConnectionView{ConnectionStatus: sidecar.ConnectionStatus{Label: "personal"}},
				FeaturesOff: []string{}}, nil
		}},
	} {
		if err := daemon.RegisterMethod(method); err != nil {
			t.Fatal(err)
		}
	}
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		_ = daemon.Run()
	}()
	t.Cleanup(func() {
		daemon.Close()
		<-ran
	})
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	host := &testSidecarConnectHost{}
	remote.SetConnectHost(host)
	connections := remote.Connections()

	listener := newTestSidecarConnectEnded()
	if err := connections.Connect(`{"service":"google"}`, listener); err != nil {
		t.Fatalf("the sign-in did not begin: %v", err)
	}
	if data, err := connections.List(); err != nil || data != "[]" {
		t.Fatalf("a read while the person signs in: %s, %v", data, err)
	}
	if len(listener.ended) != 0 {
		t.Fatal("the listener heard an end before the person finished")
	}
	close(finish)
	if ended := <-listener.ended; !strings.Contains(ended, `"label":"personal"`) {
		t.Fatalf("the sign-in ended as %s", ended)
	}
	host.stateLock.Lock()
	opened := append([]string{}, host.opened...)
	host.openErr = errors.New("the person closed it")
	host.stateLock.Unlock()
	open := &sidecarConnectOpen{}
	if len(opened) != 1 || json.Unmarshal([]byte(opened[0]), open) != nil || open.Url != "https://accounts.google.example/auth" || open.ExpiresAtMs != 1767323045000 {
		t.Fatalf("the app opened %v", opened)
	}

	if err := connections.Replace("personal", listener); err != nil {
		t.Fatalf("the replacement did not begin: %v", err)
	}
	if ended := <-listener.ended; !strings.Contains(ended, `"code":"`+sidecar.DaemonConnectionCodeDeclined+`"`) {
		t.Fatalf("a page left ended as %s", ended)
	}
	select {
	case <-left:
	case <-t.Context().Done():
		t.Fatal("the daemon waited on for a person who left")
	}
}

// A sign-in with no daemon to run it, or whose daemon goes away before its page, answers what the app's reads answer
// then, that no daemon does, and one the app's own Close ended says that instead; the listener hears nothing.
func TestSidecarConnectionsSignInWithoutADaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	host, listener := &testSidecarConnectHost{}, newTestSidecarConnectEnded()
	remote.SetConnectHost(host)
	connections := remote.Connections()
	if err := connections.Connect(`{"service":"google"}`, listener); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a sign-in with no daemon: %v", err)
	}

	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodConnectionsConnect {
			return nil, nil, false
		}
		params := &sidecar.DaemonConnectionConnectParams{}
		if err := json.Unmarshal(request.Params, params); err != nil || params.Purpose == sidecar.ConnectPurposeReplace {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "no such connection"}, true
		}
		// called with the daemon's lock: every session ends before the answer
		for _, conn := range daemon.conns {
			conn.Close()
		}
		return nil, nil, true
	}
	daemon.start()
	if err := connections.UseHere("personal", listener); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a daemon that went away before the page: %v", err)
	}
	if err := connections.Replace("personal", listener); err == nil || errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a daemon's refusal reads as %v", err)
	}
	backend.close()
	if err := connections.Connect(`{"service":"google"}`, listener); !errors.Is(err, errSidecarRemoteClosed) {
		t.Fatalf("a sign-in after the app closed: %v", err)
	}
	if len(host.opened) != 0 || len(listener.ended) != 0 {
		t.Fatalf("a sign-in with no page opened %v and told the listener %d times", host.opened, len(listener.ended))
	}
}
