//go:build !ios_extension && !js

// A run's mentions and the card behind one of them, through the paired daemon.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A paired daemon that holds one run with one mention.
type testFileMentionDaemon struct {
	testRecordingDaemon
}

// The paired network is the only one.
func (self *testFileMentionDaemon) network() string { return "paired" }

// Answers for the run, and for its one link alone.
func (self *testFileMentionDaemon) call(ctx context.Context, name string, params any, confirm bool, result any) error {
	req, out := params.(*sidecar.FileEditorCall), result.(*sidecar.FileEditorAnswer)
	if !confirm || req.Network != "paired" || req.Run != "run" || ctx.Err() != nil {
		return errors.New("wrong request")
	}
	switch {
	case name == "files.mentions":
		out.Mentions = []*sidecar.FileMention{{Run: "run", Node: "node", Kind: "mention", Who: "agent", Start: 4, Length: 9, Written: "docs/a.md"}}
	case name == "files.card" && req.Node == "node" && req.Link == 0:
		out.Card = &sidecar.FileCardResult{Cards: []*sidecar.FileCard{{Path: "docs/guide.md", Why: "renamed from docs/a.md"}}}
	default:
		return errors.New("unknown call")
	}
	return nil
}

// A tap passes back the run, the node and the link it was drawn from. A run alone selects nothing.
func TestSidecarFilesMentions(t *testing.T) {
	files := (&Sidecar{ctx: t.Context(), remote: &testFileMentionDaemon{}}).Files()
	data, err := files.Mentions("run")
	var mentions []*sidecar.FileMention
	if err != nil || json.Unmarshal([]byte(data), &mentions) != nil || len(mentions) != 1 || mentions[0].Written != "docs/a.md" {
		t.Fatalf("the run's mentions are %q, %v", data, err)
	}
	if _, err := files.Mentions(""); err == nil {
		t.Error("no run still lists mentions")
	}
	request, err := json.Marshal(&sidecar.FileOpenArgs{Run: mentions[0].Run, Node: mentions[0].Node, Link: mentions[0].Link})
	if err != nil {
		t.Fatal(err)
	}
	data, err = files.Card(string(request))
	var cards sidecar.FileCardResult
	if err != nil || json.Unmarshal([]byte(data), &cards) != nil || len(cards.Cards) != 1 || cards.Cards[0].Why != "renamed from docs/a.md" {
		t.Errorf("the mention's card is %q, %v", data, err)
	}
	for _, refused := range []string{`{"run":"run"}`, `{"node":"node"}`, `{"run":"run","node":"node","path":"docs/a.md"}`} {
		if _, err := files.Card(refused); err == nil {
			t.Errorf("%s selects a card", refused)
		}
	}
}
