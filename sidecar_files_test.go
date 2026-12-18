//go:build !ios_extension && !js

// The remote files handle forwards a single query to the paired network.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// An enrolled remote with a single synthetic reply.
type testFileDaemon struct {
	testRecordingDaemon
	called int
}

// The paired network name is part of every request.
func (self *testFileDaemon) network() string { return "paired" }

// Reject any unintended escalation or second call.
func (self *testFileDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.called++
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var request struct {
		sidecar.FileFindArgs
		Network string `json:"network"`
	}
	if err := json.Unmarshal(data, &request); err != nil {
		return err
	}
	if ctx.Err() != nil || method != "files.find" || confirmed || request.Network != "paired" || request.Query != "budget" || request.Untrusted != "" || request.Limit != 3 {
		return errors.New("wrong request")
	}
	*result.(*sidecar.FileFindResult) = sidecar.FileFindResult{Files: []*sidecar.FileFindMatch{{Path: "ur://paired/repo/budget.md", Why: "name: budget.md", Kind: "file"}}, Remaining: 4, Withheld: 2, Coverage: []string{"offline"}}
	return nil
}

// The accessor disappears when the backend closes. The returned page
// includes counts, the reason for each match and any gaps.
func TestSidecarFilesRemoteFind(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	daemon := &testFileDaemon{}
	host := &Sidecar{ctx: ctx, remote: daemon}
	files := host.Files()
	if files == nil {
		t.Fatal("missing files handle")
	}
	if _, err := files.Find("null"); err == nil {
		t.Fatal("nil query")
	}
	if _, err := files.Find(`{"query":"budget","untrusted":"include"}`); err == nil {
		t.Fatal("implicit untrusted inclusion")
	}
	data, err := files.Find(`{"query":"budget","limit":3}`)
	var out sidecar.FileFindResult
	if err != nil || json.Unmarshal([]byte(data), &out) != nil || len(out.Files) != 1 || out.Files[0].Why != "name: budget.md" || out.Remaining != 4 || out.Withheld != 2 || len(out.Coverage) != 1 || out.Coverage[0] != "offline" || daemon.called != 1 {
		t.Fatalf("remote find %+v, %v", out, err)
	}
	cancel()
	if host.Files() != nil {
		t.Fatal("closed backend remained visible")
	}
}
