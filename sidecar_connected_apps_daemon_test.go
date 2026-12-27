//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// A desktop app's Sidecar runs in ur daemon, which has no part in the sites: they are read and stopped with the app's own
// sign-in, whether the daemon answers or not.
func TestSidecarConnectedAppsOverADaemon(t *testing.T) {
	revokes := func(t *testing.T, remote *Sidecar, networkId string) {
		t.Helper()
		_, api := newTestApi(t, http.NotFoundHandler())
		token := credentialTestNetworkJwt(t, networkId)
		api.SetByJwt(token)
		server := newTestConnectedAppsServer(t, api, token)
		controller := remote.OpenConnectedAppsViewController(api)
		testConnectedAppsRevokes(t, controller, testConnectedAppsPage(t, controller), server)
	}
	t.Run("running", func(t *testing.T) {
		core := newTestEnrolledSidecar(t).Core()
		remote, _ := newTestDaemonPair(t, core, nil)
		revokes(t, remote, core.Identity().NetworkId.String())
	})
	t.Run("not running", func(t *testing.T) {
		remote, err := newSidecarRemote(t.Context(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
			dial:         func(context.Context) (sidecarControlChannel, error) { return nil, errors.New("no daemon") },
			noStatusPoll: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(remote.Close)
		revokes(t, remote, credentialTestNetworkId)
	})
}
