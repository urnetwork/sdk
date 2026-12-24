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
	if want.Enrolled {
		// whose tokens these fixtures enroll with
		want.MemberId = credentialTestUserId
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if local.GetEnrollment() != string(encoded) {
		t.Fatalf("unexpected enrollment fields at generation %d, enrolled=%t", want.Generation, want.Enrolled)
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
			if request.authorization == "Bearer "+secondParentToken && args.SourceClientId != nil && sidecar.Id(*args.SourceClientId) == secondParent {
				childId, childToken = secondChild, secondChildToken
			} else if request.authorization != "Bearer "+firstParentToken || args.SourceClientId == nil || sidecar.Id(*args.SourceClientId) != firstParent {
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
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, MemberId: credentialTestUserId, ParentClientId: firstParent.String(), Generation: 1})
	if second := enroll(secondParentToken); second != first {
		t.Fatal("the re-pair created a new sidecar identity")
	}
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, MemberId: credentialTestUserId, ParentClientId: secondParent.String(), Generation: 2})
	world.close(t, local)
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{})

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
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, MemberId: credentialTestUserId, ParentClientId: secondParent.String(), Generation: 2})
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
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, MemberId: credentialTestUserId, Generation: 2})
}
