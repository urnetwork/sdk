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

// A daemon that answers one card and keeps what an open asked for.
type testFileCardDaemon struct {
	testFileEditorDaemon
	card   *sidecar.FileCardResult
	opened []sidecar.FileOpenArgs
}

func (self *testFileCardDaemon) call(ctx context.Context, name string, params any, confirm bool, result any) error {
	switch name {
	case "files.card":
		result.(*sidecar.FileEditorAnswer).Card = self.card
		return nil
	case "files.open":
		self.opened = append(self.opened, params.(*sidecar.FileEditorCall).FileOpenArgs)
		result.(*sidecar.FileEditorAnswer).Editor = &sidecar.FileEditorResult{SessionId: "handed over"}
		return nil
	}
	return self.testFileEditorDaemon.call(ctx, name, params, confirm, result)
}

// The app's card says all the core's does: that Share and Export stand on the card of a file the editor can't take, and
// which editor of the person's has the file open, on which device. Opening it from the card says so too (DESIGN-COMPUTE
// 39.14).
func TestSidecarFilesCarryTheCardWhole(t *testing.T) {
	want := sidecar.FileCard{Name: "plan.pdf", Path: "/notes/plan.pdf", Kind: "application/pdf", HandOver: true, OpenIn: "Preview", OpenOn: "laptop"}
	daemon := &testFileCardDaemon{card: &sidecar.FileCardResult{Cards: []*sidecar.FileCard{&want}}}
	files := (&Sidecar{ctx: t.Context(), remote: daemon}).Files()
	cardJson, err := files.Card(`{"path":"/notes/plan.pdf"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"hand_over":true`, `"open_in":"Preview"`, `"open_on":"laptop"`} {
		if !strings.Contains(cardJson, field) {
			t.Errorf("the card lacks %s: %s", field, cardJson)
		}
	}
	if _, err := files.Open(`{"path":"/notes/plan.pdf","hand_over":true}`); err != nil {
		t.Fatal(err)
	}
	if len(daemon.opened) != 1 || !daemon.opened[0].HandOver || daemon.opened[0].Path != want.Path {
		t.Errorf("the open from the card asked for %+v", daemon.opened)
	}
}

// The app's picker, as the person leaves it.
type testFilePicker struct {
	reply string
	err   error
}

func (self *testFilePicker) Share(string) (string, error)  { return self.reply, self.err }
func (self *testFilePicker) Export(string) (string, error) { return self.reply, self.err }

// A sheet the person closed is recorded as nothing exported and shown as no failure. A copy that could not be made is a
// failure, and so is a screen without a picker (DESIGN-COMPUTE 39.19).
func TestFileViewShowsNoFailureForAClosedPicker(t *testing.T) {
	for _, c := range []struct {
		picker  *testFilePicker
		reports int
		fails   bool
	}{
		{picker: &testFilePicker{}},
		{picker: &testFilePicker{err: errors.New("the disk is full")}, fails: true},
		{picker: &testFilePicker{reply: `{"kind":"share","target":"Mail"}`}, reports: 1},
		{fails: true},
	} {
		daemon := &testFileEditorDaemon{canceled: c.reports == 0}
		access := &fileViewSidecar{SidecarFiles: (&Sidecar{ctx: t.Context(), remote: daemon}).Files()}
		if c.picker != nil {
			access.host = c.picker
		}
		if _, err := access.Export("opening", "share"); (err != nil) != c.fails || daemon.reports != c.reports {
			t.Errorf("the picker %+v ended as %v with %d disclosures", c.picker, err, daemon.reports)
		}
		if c.picker == nil {
			continue
		}
		// a caller of the bare call still learns that nothing left
		if _, err := access.exportWithHost("opening", "share", c.picker); errors.Is(err, sidecar.ErrFileExportCanceled) != (c.reports == 0) {
			t.Errorf("the call with the picker %+v answered %v", c.picker, err)
		}
	}
}
