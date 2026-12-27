//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_support_device_logs_page_js.go -- the logs of ur.io's page for a message to support
// (sidecar_support_device_logs.go): the lines the page keeps in its memory, which leave it masked.

import (
	"bufio"
	"context"
	"io"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The most of the page's lines that go with a message, its newest.
const sidecarSupportPageLogMaxByteCount = 256 * 1024

type sidecarPageLogsHost string

// See SidecarDeviceLogsHost.
func (self sidecarPageLogsHost) PrepareDeviceLogs() string { return string(self) }

// The page's own last lines, one a line, for the row "This page's logs": before the first OpenAttach, and again before each
// ReadDeviceLogs. They are masked before anybody sees them.
func (self *SidecarSupportViewController) SetPageLogs(lines string) {
	self.SetDeviceLogsHost(sidecarPageLogsHost(lines))
}

// See sidecarSupportDeviceLogSource.
func (self *sidecarSupportCoreSource) deviceLogs(ctx context.Context, appText string) (string, error) {
	redactor, err := newLogRedactor()
	if err != nil {
		// nothing goes out as it was written
		return "", err
	}
	appText = strings.ToValidUTF8(appText, "\uFFFD")
	if sidecarSupportPageLogMaxByteCount < len(appText) {
		// the first line may be cut, and a cut secret is not known for one
		_, appText, _ = strings.Cut(appText[len(appText)-sidecarSupportPageLogMaxByteCount:], "\n")
		whole, err := io.ReadAll(redactor.withoutCutPrivateKey(bufio.NewReader(strings.NewReader(appText))))
		if err != nil {
			return "", err
		}
		appText = strings.ToValidUTF8(string(whole), "\uFFFD")
	}
	mask := redactor.linesOf(redactor.maskLogLine)
	text := &strings.Builder{}
	for line := range strings.Lines(appText) {
		if !strings.HasSuffix(line, "\n") {
			line += "\n"
		}
		text.WriteString(mask(line))
	}
	return text.String(), nil
}

// See sidecarSupportDeviceLogSource.
func (self *sidecarSupportCoreSource) deviceLogsFile(root string, text string, fileCount int) (SidecarSupportFile, error) {
	data := []byte(text)
	if err := sidecar.SupportCheckFile(&sidecar.SupportFile{Name: sidecarSupportDeviceLogsName, Data: data}, fileCount, self.support.fileSettings()); err != nil {
		return SidecarSupportFile{}, sidecarSupportReadError(err)
	}
	return SidecarSupportFile{
		Name: sidecarSupportDeviceLogsName, Key: sidecarSupportDeviceLogsKey, ByteCount: int64(len(data)), DeviceLogs: true,
		held: &sidecarSupportHeldFile{data: data},
	}, nil
}
