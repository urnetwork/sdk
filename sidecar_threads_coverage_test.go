//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The daemon call is read-only, scoped to the chosen enrollment and strict about
// unavailable, incomplete, malformed and stale replies.
func TestSidecarThreadsFolderCoverage(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	app := &Sidecar{ctx: t.Context(), remote: daemon}
	threads := app.Threads()
	reply := ""
	count := 0
	daemon.handle = func(ctx context.Context, name string, raw json.RawMessage, confirmed bool) (any, error) {
		count++
		var p sidecar.ThreadDaemonParams
		if name != "threads.folderCoverage" || confirmed || json.Unmarshal(raw, &p) != nil || p.Network != "the paired network" ||
			p.Folder != "" || p.Remove {
			t.Fatal("unexpected coverage request")
		}
		return json.RawMessage(reply), nil
	}
	for _, valid := range []string{
		`[]`,
		`[{"path":"/empty","state":"ready","files":0,"repositories":0}]`,
		`[{"path":"/working","state":"indexing"},{"path":"/lost","state":"unavailable"}]`,
		`[{"path":"/partial","state":"ready","files":3,"repositories":2,"warning":"periodic"}]`,
	} {
		reply = valid
		if got, err := threads.FolderCoverage(); err != nil || got != valid {
			t.Fatal("read", got, err)
		}
	}
	for _, bad := range []string{
		`null`, `{}`, `[{}]`,
		`[{"path":"/missing","state":"ready"}]`,
		`[{"path":"/negative","state":"ready","files":-1,"repositories":0}]`,
		`[{"path":"/late","state":"indexing","files":0}]`,
		`[{"path":"/late","state":"unavailable","repositories":1}]`,
		`[{"path":"/late","state":"unavailable","warning":"cache"}]`,
		`[{"path":"/hidden","state":"unknown"}]`,
		`[{"path":"/first","path":"/other","state":"indexing"}]`,
		`[{"path":"/one","state":"indexing"},{"path":"/one","state":"unavailable"}]`,
	} {
		reply = bad
		if got, err := threads.FolderCoverage(); err == nil || got != "" {
			t.Fatal("invalid status escaped", got)
		}
	}
	before := count
	threads.close()
	if got, err := threads.FolderCoverage(); err == nil || got != "" || before != count {
		t.Fatal("detached handle queried coverage")
	}
}
