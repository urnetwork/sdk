//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The daemon of this computer, answering what a test says.
type testPublishNameDaemon struct {
	*testComputeDaemon
	answer string
	err    error
	asked  []string
}

func (self *testPublishNameDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	content, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New("the person's tap isn't told")
	}
	self.asked = append(self.asked, method+" "+string(content))
	if self.err != nil {
		return self.err
	}
	return json.Unmarshal([]byte(self.answer), result)
}

func (self *testPublishNameDaemon) network() string {
	return "a-network"
}

// The computer that the app runs on is asked by its daemon, once, on the network that it is paired with.
func TestSidecarPublishNameHere(t *testing.T) {
	daemon := &testPublishNameDaemon{answer: `{"names":[{"key":"a"}]}`}
	source := &sidecarPublishNameHere{remote: daemon}
	ask := func() (*sidecar.TlsNames, error) {
		answer := &sidecar.TlsNames{}
		return answer, source.ask(t.Context(), sidecar.TlsMethodNames, func(network string) any { return &sidecar.TlsNamesParams{Network: network} }, answer)
	}
	if names, err := ask(); err != nil || len(names.Names) != 1 || len(daemon.asked) != 1 || daemon.asked[0] != `tls.names {"network":"a-network"}` {
		t.Fatalf("%+v, %v, asked %q", names, err, daemon.asked)
	}
	daemon.answer = `"no"`
	if _, err := ask(); !errors.Is(err, errSidecarPublishNameAnswer) {
		t.Fatal(err)
	}
	daemon.err = &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	var readError *sidecarReadError
	if _, err := ask(); !errors.As(err, &readError) || readError.id != SidecarPublishNameUnavailableOldDevice || readError.state != SidecarReadUnavailable {
		t.Fatal(err)
	}
	daemon.err = &sidecarControlError{Code: sidecarControlCodeFailed, Message: "no"}
	if _, err := ask(); sidecarPublishNameActErrorId(err) != SidecarPublishNameErrorFailed {
		t.Fatal(err)
	}
	daemon.err = errSidecarRemoteOffline
	if _, err := ask(); !sidecarIsOffline(err) || sidecarPublishNameActErrorId(err) != SidecarPublishNameErrorNotReached {
		t.Fatal(err)
	}
	if len(daemon.asked) != 5 {
		t.Fatalf("asked %q", daemon.asked)
	}
}

// An app that holds no sign-in to the network's account sends nothing to the zone and asks for a sign-in, in the sheet as at a press.
func TestSidecarPublishNameZoneWithoutASignIn(t *testing.T) {
	server := newAccountTestServer(t, nil)
	_, api := newTestApi(t, server)
	api.SetByJwt(credentialTestClientJwt(t, credentialTestNetworkId, "device"))
	zone := &sidecarPublishNameApiZone{api: api}
	if domains := sidecarPublishNameDomainsOf(readSidecarPublishNameZone(t.Context(), zone)); len(domains.domains) != 0 || domains.reasonId != SidecarPublishNameDomainsSignIn {
		t.Errorf("the sheet: %+v", domains)
	}
	for _, path := range []string{sidecar.NetworkDnsCustomHostAddPath, sidecar.NetworkDnsCustomHostRemovePath} {
		err := sidecarPublishNameAskZone(t.Context(), zone, path, &sidecar.DnsCustomHostRemoveRequest{Host: "www.example.com"}, &sidecar.DnsCustomHostAnswer{})
		if refusal := sidecarPublishNameActErrorOf(err); refusal.id != SidecarPublishNameErrorSignIn {
			t.Errorf("%s: %+v", path, refusal)
		}
	}
	if requests := server.takeRequests(); len(requests) != 0 {
		t.Errorf("%d requests were sent", len(requests))
	}
}
