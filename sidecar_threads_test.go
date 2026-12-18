//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The app sends exactly the displayed choice and its digest to the paired network, with no
// confirmation bit on preview. No generic submit accepts a different verb or embedded plan.
func TestSidecarThreadsReviewAndApproval(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	app := &Sidecar{ctx: t.Context(), remote: daemon}
	threads := app.Threads()
	if threads == nil || threads != app.Threads() || !slices.ContainsFunc(app.computeWrappersWithLock(), func(value any) bool { return value == threads }) {
		t.Fatal("wrapper not bound to the network")
	}
	digest := strings.Repeat("ab", 32)
	id := strings.Repeat("cd", 16)
	const empty = `{"cursor":"0000000000000000000000000000000000000000000000000000000000000000","questions":0,"work":0,"problems":0,"amber":false,"groups":[]}`
	const policy = `{"repository":"project","target":"main","remote":"origin","destination":"ur://test/project","practice":"merge","standing":true}`
	calls := 0
	var expectedMethod string
	var expectedConfirm bool
	var expectedChoice string
	daemon.handle = func(ctx context.Context, name string, raw json.RawMessage, confirmed bool) (any, error) {
		calls++
		var p sidecar.ThreadDaemonParams
		if name != expectedMethod || confirmed != expectedConfirm || json.Unmarshal(raw, &p) != nil || p.Network != "the paired network" {
			t.Fatalf("unexpected call %s %s %v", name, raw, confirmed)
		}
		switch name {
		case "threads.list":
			return json.RawMessage(empty), nil
		case "threads.preview", "threads.apply":
			if p.Choice == nil || p.Choice.Id != id || p.Choice.Verb != expectedChoice || confirmed != (p.Digest == digest) {
				t.Fatalf("different action %s", raw)
			}
			if !confirmed {
				return sidecar.ThreadPreview{Title: "Review", Digest: digest}, nil
			}
		case "threads.folders":
			return []string{"/registered"}, nil
		case "threads.folder":
			if p.Folder != "/registered" || p.Remove != (expectedChoice == "remove") {
				t.Fatal(string(raw))
			}
		case "threads.policies":
			return json.RawMessage("[" + policy + "]"), nil
		case "threads.revoke":
			if p.Policy == nil || !p.Policy.Standing || p.Policy.Target != "main" {
				t.Fatal(string(raw))
			}
		case "threads.weekly":
			if (p.Weekly == nil) != (expectedChoice == "disable") {
				t.Fatal(string(raw))
			}
		case "threads.ack":
			if p.Notice != "digest" {
				t.Fatal(string(raw))
			}
		default:
			t.Fatal(name)
		}
		return nil, nil
	}
	expectedMethod = "threads.list"
	if got, err := threads.List(); err != nil || got != empty {
		t.Fatalf("zero %q %v", got, err)
	}
	for _, act := range []struct {
		name string
		run  func(string, string) error
	}{{"finish", threads.Finish}, {"drop", threads.Drop}, {"restore", threads.Restore}} {
		expectedMethod, expectedConfirm, expectedChoice = "threads.preview", false, act.name
		choice := `{"id":"` + id + `","verb":"` + act.name + `"}`
		var preview sidecar.ThreadPreview
		text, err := threads.Preview(choice)
		if err != nil || json.Unmarshal([]byte(text), &preview) != nil || preview.Digest != digest {
			t.Fatalf("preview %q %v", text, err)
		}
		expectedMethod, expectedConfirm = "threads.apply", true
		if err := act.run(choice, preview.Digest); err != nil {
			t.Fatal(err)
		}
	}
	expectedMethod, expectedConfirm = "threads.folders", false
	if got, err := threads.Folders(); err != nil || got != `["/registered"]` {
		t.Fatal(got, err)
	}
	expectedMethod, expectedConfirm = "threads.folder", true
	if err := threads.AddFolder("/registered"); err != nil {
		t.Fatal(err)
	}
	expectedChoice = "remove"
	if err := threads.RemoveFolder("/registered"); err != nil {
		t.Fatal(err)
	}
	expectedMethod, expectedConfirm = "threads.policies", false
	if got, err := threads.Policies(); err != nil || got != "["+policy+"]" {
		t.Fatal(got, err)
	}
	expectedMethod, expectedConfirm = "threads.revoke", true
	if err := threads.Revoke(policy); err != nil {
		t.Fatal(err)
	}
	expectedMethod = "threads.weekly"
	if err := threads.SetWeekly(`{"day":3,"hour":16,"minute":30}`); err != nil {
		t.Fatal(err)
	}
	expectedChoice = "disable"
	if err := threads.SetWeekly(""); err != nil {
		t.Fatal(err)
	}
	expectedMethod, expectedConfirm = "threads.ack", false
	if err := threads.Acknowledge("digest"); err != nil {
		t.Fatal(err)
	}
	before := calls
	for _, raw := range []string{`null`, `{"verb":"finish","verb":"drop"}`, `{"verb":"finish","Verb":"drop"}`, `{"plan":{},"verb":"drop"}`, `{"verb":"finish"}{}`, `{"name":"drop"}`} {
		if _, err := threads.Preview(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if threads.Finish(`{"verb":"drop"}`, digest) == nil || threads.Drop(`{"verb":"drop"}`, "") == nil || threads.SetWeekly(`{"day":1}`) == nil || threads.SetWeekly(`{"day":0,"hour":24,"minute":1}`) == nil || calls != before {
		t.Fatal("invalid choice reached daemon")
	}
	threads.close()
	if text, err := threads.List(); err == nil || text != "" || calls != before {
		t.Fatal("read after network closed")
	}
}

type testThreadsListener chan string

func (self testThreadsListener) OnChange(text string) { self <- text }

// An outage clears stale data but cannot produce the empty-state promise. Recovery delivers
// the current state even if the same cursor was last seen before the outage.
func TestSidecarThreadsSubscription(t *testing.T) {
	var stage atomic.Int64
	daemon := newTestingListenersDaemon(nil)
	first, changed := strings.Repeat("a", 64), strings.Repeat("b", 64)
	groups := func(kind string, amber bool) []sidecar.ThreadReviewGroup {
		return []sidecar.ThreadReviewGroup{{Kind: "waiting", Name: "Waiting on you", Rows: []*sidecar.ThreadReviewRow{{
			HarnessThreadView: sidecar.HarnessThreadView{Id: strings.Repeat("a", 32), Kind: kind, State: "open", WaitsOn: "person"},
			Revision:          strings.Repeat("d", 32), Amber: amber,
		}}}}
	}
	daemon.handle = func(ctx context.Context, name string, raw json.RawMessage, confirmed bool) (any, error) {
		if name != "threads.list" || confirmed {
			return nil, errors.New("unexpected operation")
		}
		switch stage.Load() {
		case 1:
			return nil, errors.New("unavailable")
		case 2:
			return &sidecar.ThreadReview{Cursor: changed, Problems: 1, Amber: true, Groups: groups("problem", true)}, nil
		}
		return &sidecar.ThreadReview{Cursor: first, Questions: 1, Groups: groups("question", false)}, nil
	}
	threads := newSidecarThreads(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	defer threads.close()
	threads.poll = time.Millisecond
	listener := make(testThreadsListener, 8)
	sub := threads.AddListener(listener)
	receive := func(cursor string) {
		t.Helper()
		select {
		case raw := <-listener:
			if raw == "" && cursor == "" {
				return
			}
			var review sidecar.ThreadReview
			if json.Unmarshal([]byte(raw), &review) != nil || review.Cursor != cursor || cursor == changed && (!review.Amber || review.Problems != 1) {
				t.Fatalf("expected %s got %s", cursor, raw)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("missing %s", cursor)
		}
	}
	receive(first)
	stage.Store(1)
	receive("")
	stage.Store(0)
	receive(first)
	stage.Store(2)
	receive(changed)
	sub.Close()
	sub.Close()
	stage.Store(1)
	select {
	case <-time.After(20 * time.Millisecond):
	case <-listener:
		t.Fatal("notification after close")
	}
	if text, err := (&Sidecar{}).Threads().List(); err == nil || text != "" {
		t.Fatal("missing core presented a count")
	}
}

func TestSidecarThreadsRejectsIncompleteOrUnattributedCounts(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	threads := newSidecarThreads(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	defer threads.close()
	cursor := strings.Repeat("1", 64)
	rows := []*sidecar.ThreadReviewRow{{
		HarnessThreadView: sidecar.HarnessThreadView{Id: strings.Repeat("a", 32), Kind: "work", State: "open", WaitsOn: "reviewer"},
		Revision:          strings.Repeat("d", 32), Amber: true,
	}}
	for _, bad := range []*sidecar.ThreadReview{
		nil,
		{Cursor: cursor},
		{Cursor: cursor, Groups: []sidecar.ThreadReviewGroup{}, Work: 1},
		{Cursor: cursor, Groups: []sidecar.ThreadReviewGroup{{Kind: "others", Rows: rows}}, Work: 1, Amber: true},
		{Cursor: cursor, Groups: []sidecar.ThreadReviewGroup{{Rows: []*sidecar.ThreadReviewRow{nil}}}},
		{Cursor: cursor + ".old", Groups: []sidecar.ThreadReviewGroup{}},
	} {
		daemon.handle = func(context.Context, string, json.RawMessage, bool) (any, error) { return bad, nil }
		if text, err := threads.List(); err == nil || text != "" {
			t.Fatalf("invalid review delivered %s", text)
		}
	}
}

// Bindable types only, including the listener interface. The mobile archive separately checks
// the actual generated Java getter and the concrete method descriptors.
func TestSidecarThreadsSignaturesAreGomobileSafe(t *testing.T) {
	for _, finding := range testComputeSignatureFindings(t, []string{"sidecar_threads.go"}, map[string]string{"Sub": "interface"}) {
		t.Error(finding)
	}
}

// The grouped response is the desktop and Android contract. An old pull waiting on a reviewer
// counts but never contributes amber. Closed rows stay readable without changing either count.
func TestSidecarThreadsGroupedReviewGolden(t *testing.T) {
	const golden = `{"cursor":"1111111111111111111111111111111111111111111111111111111111111111","questions":2,"work":3,"problems":0,"amber":true,"groups":[` +
		`{"kind":"waiting","name":"Waiting on you","rows":[{"id":"11111111111111111111111111111111","revision":"11111111111111111111111111111111","kind":"question","state":"open","waitsOn":"person","title":"Release now?"}]},` +
		`{"kind":"repository","name":"app","rows":[{"id":"22222222222222222222222222222222","revision":"22222222222222222222222222222222","kind":"question","state":"open","waitsOn":"person","title":"Use blue?"},{"id":"33333333333333333333333333333333","revision":"33333333333333333333333333333333","kind":"work","state":"open","waitsOn":"person","title":"Update the landing page","ageMillis":691200000,"amber":true}]},` +
		`{"kind":"repository","name":"web","rows":[{"id":"44444444444444444444444444444444","revision":"44444444444444444444444444444444","kind":"work","state":"open","waitsOn":"person","title":"Update status"}]},` +
		`{"kind":"others","name":"Waiting on others","rows":[{"id":"55555555555555555555555555555555","revision":"55555555555555555555555555555555","kind":"work","state":"open","waitsOn":"reviewer","title":"Review the font"}]},` +
		`{"kind":"closed","name":"Recently closed","rows":[{"id":"66666666666666666666666666666666","revision":"66666666666666666666666666666666","kind":"work","state":"finished","title":"Remove banner"}]},` +
		`{"kind":"dropped","name":"Dropped","rows":[{"id":"77777777777777777777777777777777","revision":"77777777777777777777777777777777","kind":"work","state":"dropped","title":"Remove old test"}]}]}`
	daemon := newTestingListenersDaemon(nil)
	threads := newSidecarThreads(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	defer threads.close()
	reply := golden
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		if name != "threads.list" || confirmed {
			t.Fatalf("unexpected %s", name)
		}
		return json.RawMessage(reply), nil
	}
	if got, err := threads.List(); err != nil || got != golden {
		t.Fatalf("review %s, %v", got, err)
	}
	reply = strings.ReplaceAll(golden, strings.Repeat("5", 32), strings.Repeat("4", 32))
	if got, err := threads.List(); got != "" || err == nil {
		t.Fatal("double counted an id")
	}
	reply = strings.ReplaceAll(golden, `"amber":true`, `"amber":false`)
	reply = strings.Replace(reply, "691200000", "0", 1)
	if got, err := threads.List(); err != nil || got != reply {
		t.Fatalf("new activity %s, %v", got, err)
	}
}

// An incomplete read must never silence the desktop or phone warning. Both
// duplicate spellings and a missing explicit zero make the snapshot unusable.
func TestSidecarThreadsMalformedReviewCannotEraseAWarning(t *testing.T) {
	cursor := strings.Repeat("2", 64)
	const counts = `"questions":0,"work":0,"problems":0,"amber":false`
	envelope := func(fields string) string {
		return `{"cursor":"` + cursor + `","groups":[],` + fields + `}`
	}
	if got := sidecarThreadCursor(envelope(counts)); got != cursor {
		t.Fatal("verified zero lost")
	}
	for _, group := range []string{
		`{"kind":"waiting","rows":[]}`,
		`{"kind":"waiting","rows":null}`,
		`{"kind":"waiting","rows":[{"id":"item","revision":"first","state":"open","state":"finished"}]}`,
	} {
		if got := sidecarThreadCursor(strings.Replace(envelope(counts), `"groups":[]`, `"groups":[`+group+`]`, 1)); got != "" {
			t.Fatal("incomplete group or duplicate state delivered")
		}
	}
	for name, fields := range map[string]string{
		"missing questions": `"work":0,"problems":0,"amber":false`,
		"missing work":      `"questions":0,"problems":0,"amber":false`,
		"missing problems":  `"questions":0,"work":0,"amber":false`,
		"missing warning":   `"questions":0,"work":0,"problems":0`,
		"missing all":       `"weekly":null`,
		"case variant":      `"Questions":0,"work":0,"problems":0,"amber":false`,
		"duplicate":         `"amber":true,` + counts,
		"duplicate case":    `"Work":5,` + counts,
		"null":              `"questions":null,"work":0,"problems":0,"amber":false`,
		"duplicate groups":  `"groups":[],` + counts,
	} {
		t.Run(name, func(t *testing.T) {
			if got := sidecarThreadCursor(envelope(fields)); got != "" {
				t.Fatal("malformed review would be displayed as verified zero")
			}
		})
	}
}
