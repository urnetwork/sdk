//go:build js && wasm && sidecar_page

// ur.io's disclosures and private input as the page Worker routes them: their operations reach their own parts, a part
// that did not start answers unavailable, the Sidecar's host answers with private input only while the part runs, and
// neither starts on a network the page did not open as one of the member's devices. sidecar's page_disclosures_test.go
// and page_human_input_test.go hold what the parts do.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The parts' entries, component standing for the part of name and no other started.
func pageHumanInputTestEntries(name string, component pageComponent) []*pageComponentEntry {
	entries := []*pageComponentEntry{}
	for _, registration := range pageComponentRegistrations {
		entry := &pageComponentEntry{name: registration.name}
		if registration.name == name && component != nil {
			entry.component, entry.started = component, true
		}
		entries = append(entries, entry)
	}
	return entries
}

// The reply to request from the part that answers it.
func pageHumanInputTestCall(t *testing.T, entries []*pageComponentEntry, request string) map[string]any {
	t.Helper()
	encoded, ok := handlePageComponentRequest(context.Background(), entries, pageComponentRegistrations, []byte(request))
	if !ok {
		t.Fatalf("%s did not reach a part", request)
	}
	reply := map[string]any{}
	if err := json.Unmarshal(encoded, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestPageHumanInputPartRoutesAndWithdraws(t *testing.T) {
	notStarted := pageHumanInputTestEntries("", nil)
	for _, op := range []string{sidecar.PageHumanInputOpView, sidecar.PageHumanInputOpAnswer, sidecar.PageHumanInputOpDecline,
		sidecar.DisclosurePageOpList, sidecar.DisclosurePageOpAck, sidecar.DisclosurePageOpOpened, sidecar.ProgramPageOpFeatured} {
		if reply := pageHumanInputTestCall(t, notStarted, `{"id":"n1","op":"`+op+`"}`); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "n1" {
			t.Errorf("%s with no part: %v", op, reply)
		}
	}
	for _, network := range []*pageNetwork{{memberDevice: false, host: &pageHost{}}, {memberDevice: true, ephemeral: true, host: &pageHost{}}, {memberDevice: true}} {
		if part, err := startPageHumanInput(network); part != nil || !errors.Is(err, sidecar.ErrHumanInputUnavailable) {
			t.Errorf("private input started on %+v: %v", network, err)
		}
	}
	host := &pageHost{}
	if host.HumanInputFor(&sidecar.Sidecar{}) != nil {
		t.Fatal("a host with no part answers with private input")
	}
	part, err := startPageHumanInput(&pageNetwork{memberDevice: true, host: host})
	if err != nil {
		t.Fatal(err)
	}
	if host.parts.human == nil {
		t.Fatal("the part did not give the host its private input")
	}
	entries := pageHumanInputTestEntries(pageHumanInputComponentName, part)
	view := pageHumanInputTestCall(t, entries, `{"id":"v1","op":"human_input_view"}`)
	shown, _ := view["human_input"].(map[string]any)
	if view["ok"] != true || shown == nil || shown["dialog"] != nil || shown["waiting"] != float64(0) {
		t.Fatalf("with nothing waiting: %v", view)
	}
	if reply := pageHumanInputTestCall(t, entries, `{"id":"a1","op":"human_input_answer","request":"`+sidecar.NewId().String()+`","answers":[{"value":"eA=="}]}`); reply["ok"] != false || reply["code"] != "changed" {
		t.Fatalf("an answer to no dialog: %v", reply)
	}
	part.(*pageHumanInput).SignedOut()
	if host.parts.human != nil {
		t.Fatal("signing out left the host its private input")
	}
	part.Close()
}

// The disclosures' part reads and records through its own host alone, behind the authorization it is given.
func TestPageDisclosuresPartAnswersThePage(t *testing.T) {
	view := &sidecar.ComputeDisclosureView{Id: "inference:engy", Version: 3, Revision: 1, Locale: "en", Summary: "Synthetic summary."}
	acked := []sidecar.ComputeDisclosureShown{}
	host, err := sidecar.NewDisclosurePageHost(&sidecar.DisclosurePageHostArgs{
		List: func(context.Context, string) (*sidecar.ComputeDisclosureList, error) {
			return &sidecar.ComputeDisclosureList{PolicyVersion: 9, Disclosures: []*sidecar.ComputeDisclosureView{view}}, nil
		},
		Ack: func(_ context.Context, shown sidecar.ComputeDisclosureShown, _ sidecar.SidecarActOrigin) error {
			acked = append(acked, shown)
			return nil
		},
		Opened:     func(context.Context, sidecar.ComputeDisclosureShown, sidecar.SidecarActOrigin) error { return nil },
		Authorized: func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := pageHumanInputTestEntries(pageDisclosuresComponentName, &pageDisclosures{host: host})
	listed := pageHumanInputTestCall(t, entries, `{"id":"d1","op":"disclosure_list","locale":"en"}`)
	disclosures, _ := listed["disclosures"].(map[string]any)
	items, _ := disclosures["items"].([]any)
	if listed["ok"] != true || len(items) != 1 {
		t.Fatalf("the page's list: %v", listed)
	}
	item, _ := items[0].(map[string]any)
	confirmation, _ := item["confirmation"].(string)
	if item["summary"] != view.Summary || len(confirmation) != 64 {
		t.Fatalf("the page's text: %v", item)
	}
	if reply := pageHumanInputTestCall(t, entries, `{"id":"d2","op":"disclosure_ack","disclosure":"inference:engy","locale":"en","confirmed":true,"confirmation":"`+confirmation+`"}`); reply["ok"] != true {
		t.Fatalf("the person's acknowledgment: %v", reply)
	}
	if want := (sidecar.ComputeDisclosureShown{Id: view.Id, Version: 3, Revision: 1, Locale: "en"}); !slices.Equal(acked, []sidecar.ComputeDisclosureShown{want}) {
		t.Fatalf("recorded %+v", acked)
	}
}
