//go:build !ios_extension && !js

// Desktop calls must be confirmed on the selected network. The picker
// gets no reusable handle, and no listener gets file bytes.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// One synthetic network and one pending platform picker.
type testFileEditorDaemon struct {
	testRecordingDaemon
	states   []string
	reports  int
	canceled bool
}

// The paired network is the only available one.
func (self *testFileEditorDaemon) network() string { return "paired" }

// Refuse any method which doesn't carry a person's confirmed request.
func (self *testFileEditorDaemon) call(ctx context.Context, name string, params any, confirm bool, result any) error {
	req := params.(*sidecar.FileEditorCall)
	out := result.(*sidecar.FileEditorAnswer)
	if !confirm || req.Network != "paired" || ctx.Err() != nil {
		return errors.New("unconfirmed request")
	}
	switch name {
	case "files.open":
		if req.Path != "/notes/file.md" {
			return errors.New("wrong file")
		}
		out.Editor = &sidecar.FileEditorResult{SessionId: "opening", Text: "private copy", State: "opened"}
	case "files.save":
		if req.Text != "private replacement" {
			return errors.New("wrong draft")
		}
		out.Editor = &sidecar.FileEditorResult{SessionId: req.SessionId, Text: req.Text, State: "saved"}
	case "files.export":
		if req.Choice != "share" {
			return errors.New("unexpected action")
		}
		out.Export = &sidecar.FileExportData{Name: "file.md", Ticket: "single-use", Content: []byte("private replacement"), Warning: sidecar.FileExportWarning}
	case "files.disclose":
		if req.Ticket != "single-use" || self.canceled != (req.Destination == nil) {
			return errors.New("missing disclosure")
		}
		if !self.canceled {
			self.reports++
			out.Destination = req.Destination
		}
	case "files.leave", "files.draft", "files.discard":
	default:
		return errors.New("unknown call")
	}
	return nil
}

// The sheet can be canceled after it is shown.
func (self *testFileEditorDaemon) Share(packet string) (string, error) {
	var handoff sidecar.FileExportData
	if self.canceled || json.Unmarshal([]byte(packet), &handoff) != nil || handoff.Ticket != "" || string(handoff.Content) != "private replacement" {
		return "", sidecar.ErrFileExportCanceled
	}
	return `{"kind":"share","target":"Mail"}`, nil
}

// Test only uses the system share sheet.
func (self *testFileEditorDaemon) Export(string) (string, error) {
	return "", errors.New("unexpected export")
}

// Listen from a different handle on the same network.
func (self *testFileEditorDaemon) OnFileEvent(eventJson string) {
	self.states = append(self.states, eventJson)
}

// A canceled share, a successful share, then release the editor.
func TestSidecarFilesRemoteEditor(t *testing.T) {
	daemon := &testFileEditorDaemon{}
	owner := &Sidecar{ctx: t.Context(), remote: daemon}
	owner.SetFileHost(daemon)
	files := owner.Files()
	sub := owner.Files().AddListener(daemon)
	if _, err := files.Open(`{"path":"/notes/file.md"}`); err != nil {
		t.Fatal(err)
	}
	if err := files.Draft("opening", "private replacement"); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Save("opening", "private replacement", ""); err != nil {
		t.Fatal(err)
	}
	daemon.canceled = true
	if _, err := files.Export("opening", "share"); err == nil || daemon.reports != 0 {
		t.Fatal("canceled disclosure")
	}
	daemon.canceled = false
	if _, err := files.Export("opening", "share"); err != nil || daemon.reports != 1 {
		t.Fatalf("disclosure %d %v", daemon.reports, err)
	}
	sub.Close()
	if err := files.Leave("opening"); err != nil {
		t.Fatal(err)
	}
	events := strings.Join(daemon.states, ",")
	if len(daemon.states) != 4 || strings.Contains(events, "private") || strings.Contains(events, "file.md") {
		t.Fatal("unexpected file events")
	}
}
