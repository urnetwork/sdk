//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// ur.io's own sign-in, which answers a request for its network's names alone, as the page does (networkAsks.js).
type testPageCharges struct {
	networkId string
	status    int
	answer    string
	bodies    []string
}

func (self *testPageCharges) Ask(ctx context.Context, name string, body []byte) (int, []byte, error) {
	self.bodies = append(self.bodies, name+" "+string(body))
	if name != sidecarPageNetworkChargesEnd || self.networkId == "" {
		return 0, nil, errors.New("no answer")
	}
	return self.status, []byte(self.answer), nil
}

// The page is told whose names they are. One that has no answer, since another sign-in took its place, ends nothing: the
// charges stay to be ended, and are never told as ended to the device that publishes the name.
func TestSidecarTlsSignInEndsChargesByItsNetworksOwnSignIn(t *testing.T) {
	networkId := sidecar.NewId().String()
	refile := &sidecarTlsSignInRefile{serverNames: []string{"notes.example.com", "www.example.com"}, port: 443}
	asked := func(host string) string {
		return `endpoint_charges_end {"network_id":"` + networkId + `","host":"` + host + `","port":443}`
	}
	signIn := &SidecarTlsSignIn{settings: defaultSidecarTlsSignInSettings()}
	page := &testPageCharges{networkId: networkId, status: http.StatusOK, answer: `{"grant_ids":[]}`}
	if left := signIn.endCharges(t.Context(), &sidecarTlsSignInPayer{network: page}, networkId, refile, 0); left != nil {
		t.Fatalf("its own network's: %+v", left)
	}
	connect.AssertEqual(t, page.bodies, []string{asked("notes.example.com"), asked("www.example.com")})
	for name, page := range map[string]*testPageCharges{
		"another sign-in":      {},
		"api refused":          {networkId: networkId, status: http.StatusForbidden, answer: `{}`},
		"no list in an answer": {networkId: networkId, status: http.StatusOK, answer: `{}`},
	} {
		left := signIn.endCharges(t.Context(), &sidecarTlsSignInPayer{network: page}, networkId, refile, 0)
		if left == nil || left.Code != sidecarTlsSignInCodeChargesPending || len(page.bodies) != 1 {
			t.Errorf("%s: %+v after %d requests", name, left, len(page.bodies))
		}
	}
}
