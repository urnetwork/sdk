//go:build js && wasm && sidecar_page

// ur.io's disclosures and private input as the page Worker routes them: the disclosures' operations reach their own part,
// which answers unavailable where it did not start, and the Sidecar's host asks the person only while its network has the
// controllers' private requests, which no operation of the page reaches. sidecar's page_disclosures_test.go and sdk's
// sidecar_human_input_page_js_test.go hold what they do.

package main

import (
	"context"
	"encoding/json"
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
	for _, op := range []string{sidecar.DisclosurePageOpList, sidecar.DisclosurePageOpAck, sidecar.DisclosurePageOpOpened, sidecar.ProgramPageOpFeatured} {
		if reply := pageHumanInputTestCall(t, notStarted, `{"id":"n1","op":"`+op+`"}`); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "n1" {
			t.Errorf("%s with no part: %v", op, reply)
		}
	}
	// what the person types goes through the key origin's own sheet to the controller, and never as an operation
	for _, op := range []string{"human_input_view", "human_input_answer", "human_input_decline"} {
		if _, ok := handlePageComponentRequest(context.Background(), notStarted, pageComponentRegistrations, []byte(`{"id":"n1","op":"`+op+`"}`)); ok {
			t.Errorf("%s reaches a part", op)
		}
	}
	host := &pageHost{}
	if host.HumanInputFor(&sidecar.Sidecar{}) != nil {
		t.Fatal("a host whose network has no requests answers with private input")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inputs := startPageInputs(&pageNetwork{ctx: ctx, memberDevice: true, host: host}, nil)
	if inputs == nil || host.inputs.Load() != inputs {
		t.Fatal("the network's host did not get its private requests")
	}
	// the network ends with its context, as at sign-out
	cancel()
	if host.HumanInputFor(&sidecar.Sidecar{}) != nil {
		t.Fatal("an ended network left its host private input")
	}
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
