//go:build !ios_extension && !js

// The bound enrollment reply follows the persisted child on a re-pair and reopens older state.

package sdk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/sidecar"
)

func requireTestSidecarEnrollment(t *testing.T, local *Sidecar, want sidecar.SidecarEnrollment) {
	t.Helper()
	want.Version = sidecar.SidecarEnrollmentVersion
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if local.GetEnrollment() != string(encoded) {
		t.Fatalf("unexpected enrollment fields at generation %d, enrolled=%t", want.Generation, want.Enrolled)
	}
}

func requireTestSidecarEnrollmentRelation(t *testing.T, local *Sidecar, deviceApi *Api, want string) {
	t.Helper()
	if relation := local.GetEnrollmentRelation(&testSidecarEnrollmentDevice{api: deviceApi}); relation != want {
		t.Fatalf("the enrollment relation is %q, want %q", relation, want)
	}
}

func TestSidecarEnrollmentTracksParentAcrossReopen(t *testing.T) {
	world := newTestSidecarWorld(t)
	core := httptest.NewServer(newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.path == "/sidecar/bind" {
			var args struct{ Binding []byte }
			if err := json.Unmarshal(request.body, &args); err == nil {
				if binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding); err == nil {
					return http.StatusOK, map[string]int64{"generation": binding.Generation}
				}
			}
			return http.StatusBadRequest, nil
		}
		if request.path == "/network/remove-client" {
			return http.StatusOK, map[string]any{}
		}
		return http.StatusNotFound, nil
	}))
	t.Cleanup(core.Close)
	firstParent, secondParent := sidecar.NewId(), sidecar.NewId()
	firstChild, secondChild := sidecar.NewId(), sidecar.NewId()
	parentToken := func(id sidecar.Id) string {
		return credentialTestJwt(t, gojwt.MapClaims{
			"network_id": credentialTestNetworkId, "user_id": credentialTestUserId,
			"client_id": id.String(), "device_id": credentialTestDeviceId,
		})
	}
	firstParentToken, secondParentToken := parentToken(firstParent), parentToken(secondParent)
	firstChildToken := testSidecarChildToken(t, credentialTestNetworkId, firstChild.String(), 0)
	secondChildToken := testSidecarChildToken(t, credentialTestNetworkId, secondChild.String(), 0)
	device := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			var args sidecarChildMintArgs
			if err := json.Unmarshal(request.body, &args); err != nil {
				return http.StatusBadRequest, nil
			}
			childId, childToken := firstChild, firstChildToken
			if request.authorization == "Bearer "+secondParentToken && sidecar.Id(args.SourceClientId) == secondParent {
				childId, childToken = secondChild, secondChildToken
			} else if request.authorization != "Bearer "+firstParentToken || sidecar.Id(args.SourceClientId) != firstParent {
				return http.StatusBadRequest, nil
			}
			return http.StatusOK, map[string]any{"by_client_jwt": childToken, "client_id": childId, "admin_refused": true, "strict_exp": true}
		case "/auth/refresh":
			if request.authorization == "Bearer "+firstChildToken {
				return http.StatusOK, map[string]string{"by_jwt": firstChildToken}
			}
			if request.authorization == "Bearer "+secondChildToken {
				return http.StatusOK, map[string]string{"by_jwt": secondChildToken}
			}
		}
		return http.StatusNotFound, nil
	})
	ctx, deviceApi := newTestApi(t, device)
	local := openTestEnrollingSidecar(t, world, core.URL)
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{})
	deviceApi.SetByJwt(firstParentToken)
	requireTestSidecarEnrollmentRelation(t, local, deviceApi, SidecarEnrollmentNone)
	enroll := func(token string) string {
		deviceApi.SetByJwt(token)
		callback, results := testSidecarResultCallback()
		local.EnrollWithDevice(&testSidecarEnrollmentDevice{api: deviceApi}, callback)
		select {
		case result := <-results:
			if !result.Ok {
				t.Fatalf("enrollment refused: %s", result.Message)
			}
			return result.Value
		case <-ctx.Done():
			t.Fatal("enrollment did not answer")
			return ""
		}
	}
	first := enroll(firstParentToken)
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, ParentClientId: firstParent.String(), Generation: 1})
	if second := enroll(secondParentToken); second != first {
		t.Fatal("the re-pair created a new sidecar identity")
	}
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, ParentClientId: secondParent.String(), Generation: 2})
	requireTestSidecarEnrollmentRelation(t, local, deviceApi, SidecarEnrollmentThis)
	deviceApi.SetByJwt(firstParentToken)
	requireTestSidecarEnrollmentRelation(t, local, deviceApi, SidecarEnrollmentOther)
	deviceApi.SetByJwt("")
	requireTestSidecarEnrollmentRelation(t, local, deviceApi, SidecarEnrollmentUnknown)
	requireTestSidecarEnrollmentRelation(t, local, nil, SidecarEnrollmentUnknown)
	deviceApi.SetByJwt(secondParentToken)
	if local.GetEnrollmentRelation(nil) != SidecarEnrollmentUnknown {
		t.Fatal("no device has an enrollment relation")
	}
	world.close(t, local)
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{})
	// a closed handle cannot say, which is not the same as no enrollment
	requireTestSidecarEnrollmentRelation(t, local, deviceApi, SidecarEnrollmentUnknown)

	reopen := func() *Sidecar {
		return world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
			adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
				settings.ApiUrl = core.URL
				settings.PlatformUrl = "wss://127.0.0.1:1"
			},
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
		})
	}
	local = reopen()
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, ParentClientId: secondParent.String(), Generation: 2})
	world.close(t, local)
	path := filepath.Join(world.stateDir, "sidecar.json")
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	var records []map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &file); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(file["networks"], &records); err != nil || len(records) != 1 {
		t.Fatalf("state records: %d, %v", len(records), err)
	}
	for _, token := range []string{firstParentToken, secondParentToken, firstChildToken, secondChildToken} {
		if strings.Contains(string(encoded), token) {
			t.Fatal("a token was written into the network's state record")
		}
	}
	delete(records[0], "parent_client_id")
	delete(records[0], "generation")
	file["networks"], err = json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	local = reopen()
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, Generation: 2})
	// a record that names no parent is never taken for this sign-in's
	requireTestSidecarEnrollmentRelation(t, local, deviceApi, SidecarEnrollmentOther)
}

// The daemon says whose child it is, and one that does not answer is unknown, never unenrolled.
func TestSidecarRemoteEnrollmentRelation(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	parent := sidecar.NewId()
	_, deviceApi := newTestApi(t, http.NotFoundHandler())
	deviceApi.SetByJwt(credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId,
		"client_id": parent.String(), "device_id": credentialTestDeviceId,
	}))
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	requireTestSidecarEnrollmentRelation(t, remote, deviceApi, SidecarEnrollmentUnknown)

	enrollment := sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodSidecarEnrollment {
			return nil, nil, false
		}
		return enrollment, nil, true
	}
	setEnrollment := func(next sidecar.SidecarEnrollment) {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		enrollment = next
	}
	daemon.start()
	requireTestSidecarEnrollmentRelation(t, remote, deviceApi, SidecarEnrollmentNone)
	setEnrollment(sidecar.SidecarEnrollment{Version: 1, Enrolled: true, ParentClientId: sidecar.NewId().String(), Generation: 1})
	requireTestSidecarEnrollmentRelation(t, remote, deviceApi, SidecarEnrollmentOther)
	setEnrollment(sidecar.SidecarEnrollment{Version: 1, Enrolled: true, ParentClientId: parent.String(), Generation: 2})
	requireTestSidecarEnrollmentRelation(t, remote, deviceApi, SidecarEnrollmentThis)
	setEnrollment(sidecar.SidecarEnrollment{Version: 1, Enrolled: true, ParentClientId: "not an id", Generation: 2})
	requireTestSidecarEnrollmentRelation(t, remote, deviceApi, SidecarEnrollmentUnknown)
	daemon.stop()
	requireTestSidecarEnrollmentRelation(t, remote, deviceApi, SidecarEnrollmentUnknown)
}
