//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// A device's logs beside testSupportSource's conversation.
type testSupportLogSource struct {
	*testSupportSource
	text      string
	err       error
	readCount int
	kept      []string
}

func (self *testSupportLogSource) deviceLogs(ctx context.Context, appText string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	return appText + self.text, self.err
}

func (self *testSupportLogSource) deviceLogsFile(root string, text string, fileCount int) (SidecarSupportFile, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.kept = append(self.kept, text)
	self.files["/root/device-logs-1.txt"] = int64(len(text))
	return SidecarSupportFile{Name: sidecarSupportDeviceLogsName, Key: sidecarSupportDeviceLogsKey, Path: "device-logs-1.txt", DeviceLogs: true}, nil
}

type testDeviceLogsHost string

func (self testDeviceLogsHost) PrepareDeviceLogs() string {
	return string(self)
}

// testSupportShown over a source whose device keeps logs.
func testSupportLogsShown(t *testing.T, source *testSupportLogSource, test func(t *testing.T, tab *testSupport)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		tab := newTestSupport(t, ownerCtx, source.testSupportSource, defaultSidecarSupportViewSettings())
		tab.SidecarSupportViewController.source = source
		tab.Start()
		tab.settled()
		test(t, tab)
		tab.app.checkGiven()
	})
}

func testDeviceLogsText(tab *testSupport, snapshot *SidecarSupportSnapshot) string {
	text := &strings.Builder{}
	for i := range snapshot.DeviceLogs.PartCount {
		text.WriteString(tab.DeviceLogsPart(i))
	}
	return text.String()
}

// What goes is what was shown, and nothing goes before Add under the text.
func TestSidecarSupportViewDeviceLogsGoAsShown(t *testing.T) {
	source := &testSupportLogSource{testSupportSource: newTestSupportSource(), text: strings.Repeat("a line of the log\n", 5000)}
	source.files = map[string]int64{}
	testSupportLogsShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.SetFileRoot("/root")
		// no row without the app's side of it
		connect.AssertEqual(t, tab.settled().DeviceLogs == nil, true)
		tab.SetDeviceLogsHost(testDeviceLogsHost("the page's line\n"))
		tab.OpenAttach()
		connect.AssertEqual(t, tab.settled().DeviceLogs.StateId, SidecarSupportDeviceLogsOff)

		tab.ReadDeviceLogs()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.DeviceLogs.StateId, SidecarSupportDeviceLogsShown)
		connect.AssertEqual(t, 1 < snapshot.DeviceLogs.PartCount, true)
		connect.AssertEqual(t, snapshot.Selection.Files.Len(), 0)
		shown := testDeviceLogsText(tab, snapshot)
		connect.AssertEqual(t, shown, "the page's line\n"+source.text)
		connect.AssertEqual(t, snapshot.DeviceLogs.ByteCount, int64(len(shown)))
		connect.AssertEqual(t, tab.DeviceLogsPart(snapshot.DeviceLogs.PartCount), "")

		// closed again: nothing goes
		tab.CloseDeviceLogs()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.DeviceLogs.StateId, SidecarSupportDeviceLogsOff)
		connect.AssertEqual(t, len(source.kept), 0)

		tab.ReadDeviceLogs()
		tab.settled()
		tab.AddDeviceLogs()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.DeviceLogs.StateId, SidecarSupportDeviceLogsAdded)
		connect.AssertEqual(t, snapshot.Selection.CheckedCount, 1)
		connect.AssertEqual(t, snapshot.Selection.FilesChecked, false)
		connect.AssertEqual(t, snapshot.Selection.Files.Get(0).DeviceLogs, true)
		connect.AssertEqual(t, source.kept[0], shown)
		// the preview of what was added is what goes, not a log that went on since
		source.text = "another log\n"
		tab.ReadDeviceLogs()
		connect.AssertEqual(t, testDeviceLogsText(tab, tab.settled()), shown)
		connect.AssertEqual(t, source.readCount, 2)
		tab.AddDeviceLogs()
		connect.AssertEqual(t, len(source.kept), 1)

		tab.Attach()
		tab.settled()
		tab.write("it hangs")
		tab.settled()
		connect.AssertEqual(t, len(source.sent[0].files), 1)
		connect.AssertEqual(t, source.sent[0].files[0].Name, sidecarSupportDeviceLogsName)
		// the next message starts with none
		tab.OpenAttach()
		connect.AssertEqual(t, tab.settled().DeviceLogs.StateId, SidecarSupportDeviceLogsOff)
	})
}

func TestSidecarSupportViewDeviceLogsHaveNoRoomOrFail(t *testing.T) {
	source := &testSupportLogSource{testSupportSource: newTestSupportSource(), text: "a line\n"}
	source.files = map[string]int64{"/root/a": 1, "/root/b": 2, "/root/c": 3}
	testSupportLogsShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.SetFileRoot("/root")
		tab.SetDeviceLogsHost(testDeviceLogsHost(""))
		tab.OpenAttach()
		for _, name := range []string{"a", "b", "c"} {
			tab.AddFile(name+".png", name)
		}
		tab.settled()
		tab.ReadDeviceLogs()
		connect.AssertEqual(t, tab.settled().DeviceLogs.CanAdd, false)
		tab.AddDeviceLogs()
		connect.AssertEqual(t, tab.settled().DeviceLogs.StateId, SidecarSupportDeviceLogsShown)
		tab.RemoveFile(tab.settled().Selection.Files.Get(0).Key)
		tab.AddDeviceLogs()
		connect.AssertEqual(t, tab.settled().DeviceLogs.StateId, SidecarSupportDeviceLogsAdded)
		// the pictures' switch is not the logs'
		connect.AssertEqual(t, tab.settled().Selection.CheckedCount, 2)
		tab.SetFilesChecked(false)
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.DeviceLogs.StateId, SidecarSupportDeviceLogsAdded)
		connect.AssertEqual(t, snapshot.Selection.CheckedCount, 1)
		connect.AssertEqual(t, len(tab.current().selection.going()), 1)
		tab.RemoveDeviceLogs()
		connect.AssertEqual(t, tab.settled().Selection.Files.Len(), 2)

		source.set(func() { source.err = errors.New("no") })
		tab.ReadDeviceLogs()
		connect.AssertEqual(t, tab.settled().DeviceLogs.StateId, SidecarSupportDeviceLogsFailed)
	})
}

func TestSidecarSupportDeviceLogsParts(t *testing.T) {
	for _, text := range []string{"", "one\n", strings.Repeat("é", 20000), strings.Repeat("a line\n", 9000) + "the end"} {
		parts := sidecarSupportDeviceLogsParts(text)
		connect.AssertEqual(t, strings.Join(parts, ""), text)
		for _, part := range parts {
			connect.AssertEqual(t, len(part) <= sidecarSupportDeviceLogsPartByteCount, true)
			connect.AssertEqual(t, strings.ToValidUTF8(part, "?"), part)
		}
	}
}
