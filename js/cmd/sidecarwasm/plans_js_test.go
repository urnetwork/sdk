//go:build js && wasm && sidecar_page

// The page host is an enrolled member's, never a legacy or burner Worker's.
package main

import (
	"bytes"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Through the real Worker router. No unverified enrollment, extra field
// or fabricated callback can open a login. Log out with the Worker open.
func TestPlanPageWorkerRequiresMemberAndEnrollment(t *testing.T) {
	legacy := testPageWorker(t)
	testOpenNetwork(t, legacy, sidecar.NewId())
	if testPageReply(t, legacy, `{"op":"plan_list","id":"one"}`).Ok {
		t.Fatal("legacy Worker opened plans")
	}
	if _, err := startPagePlans(&pageNetwork{memberDevice: true, ephemeral: true}); err == nil {
		t.Fatal("burner opened plans")
	}
	worker := testPageWorker(t)
	status, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), MemberId: testMemberId.String(), Urls: testPageServiceUrls(), MemberDevice: true})
	if err != nil || !status.MemberDevice {
		t.Fatal("member Worker did not start")
	}
	running := false
	for _, component := range status.Components {
		if component.Name == "plans" && component.State == pageComponentStateRunning {
			running = true
		}
	}
	if !running {
		t.Fatal("no page plans host")
	}
	for _, data := range []string{
		`{"op":"plan_list","id":"two"}`,
		`{"op":"plan_device_code","id":"three","plan":"chatgpt","callback":"example-token"}`,
		`{"op":"plan_wait","id":"four","handle":"example-token"}`,
		`{"op":"plan_close","id":"five","handle":"example-token"}`,
	} {
		response := worker.handle(t.Context(), []byte(data))
		if !bytes.Contains(response, []byte(`"ok":false`)) || bytes.Contains(response, []byte("example-token")) {
			t.Fatal("page exposed an unchecked value or opened a login")
		}
	}
	network := worker.current()
	network.signedOut()
	reply, handled := handlePageComponentRequest(t.Context(), network.components, pageComponentRegistrations, []byte(`{"op":"plan_list","id":"after"}`))
	if !handled || !bytes.Contains(reply, []byte(`"code":"unavailable"`)) {
		t.Fatal("sign-out left the page plans host open")
	}
}
