//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The two backends side by side: an enrolled Sidecar in this process, and a remote-mode Sidecar on a real daemon that
// hosts the same core, so a test asks both for one thing and compares what they answer.

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A daemon of the root that hosts core and serves methods on a Unix socket, and a remote-mode Sidecar on that socket.
func newTestDaemonPair(t *testing.T, core *sidecar.Sidecar, methods []*sidecar.DaemonMethod) (*Sidecar, *sidecarRemoteBackend) {
	t.Helper()
	return newTestDaemonPairOf(t, core, func(*sidecar.Daemon) []*sidecar.DaemonMethod { return methods })
}

// newTestDaemonPair with methods that ask their daemon.
func newTestDaemonPairOf(t *testing.T, core *sidecar.Sidecar, methodsOf func(daemon *sidecar.Daemon) []*sidecar.DaemonMethod) (*Sidecar, *sidecarRemoteBackend) {
	t.Helper()
	identity := core.Identity()
	socketPath := testRemoteSocketPath(t)
	daemon, err := sidecar.NewDaemon(context.Background(), &sidecar.DaemonSettings{
		Instance:       "default",
		StateDirectory: t.TempDir(),
		SocketPath:     socketPath,
		Local:          sidecar.DefaultSidecarSettings().LocalSettings,
		Version:        testRemoteDaemonVersion,
		Log:            sidecar.NewNoopLogger(),
		// a handler that keeps its params fails in every test here
		EndedParamsFill: 0xff,
	})
	if err != nil {
		t.Fatal(err)
	}
	status := &sidecar.DaemonMethod{Name: sidecarControlMethodStatus, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		return map[string]any{
			"instance":   "default",
			"state":      "online",
			"generation": identity.Generation,
			"key_store":  "keychain",
			"networks": []map[string]any{{
				"network_id": identity.NetworkId,
				"sidecar_id": identity.SidecarId,
				"state":      "online",
				"generation": identity.Generation,
			}},
		}, nil
	}}
	for _, method := range append([]*sidecar.DaemonMethod{status}, methodsOf(daemon)...) {
		if err := daemon.RegisterMethod(method); err != nil {
			t.Fatal(err)
		}
	}
	if err := daemon.AddSidecar(identity.NetworkId, core); err != nil {
		t.Fatal(err)
	}
	ran := make(chan error, 1)
	go func() {
		ran <- daemon.Run()
	}()
	t.Cleanup(func() {
		daemon.Close()
		<-ran
	})
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	return remote, backend
}
