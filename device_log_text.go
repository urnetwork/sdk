//go:build !ios_extension && !sidecar_page

package sdk

// device_log_text.go -- this device's logs as one text a person can read before it goes to support (the Support tab's
// "This device's logs"; sidecar_support_device_logs.go). It is made of the same files as an upload (newUploadLogsPlan) and
// masked line by line by the same masks, with nothing that an upload leaves out: the files that say why the app closed
// first, then the newest lines of each process.

import (
	"bufio"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/urnetwork/connect"
)

// The logs of every process whose files this one can read, masked, at most maxByteCount bytes. "" where there are none.
func deviceLogText(maxByteCount int64, log connect.Logger) (string, error) {
	FlushGlog()
	plan := newUploadLogsPlan(uploadLogsMaxByteCount, nil, log)
	defer plan.close()
	redactor, err := newLogRedactor()
	if err != nil {
		// nothing goes out as it was written
		return "", err
	}
	text := &deviceLogTextWriter{remainingByteCount: maxByteCount, redactor: redactor}
	add := func(logFileInfo *LogFileInfo, maxByteCount int64) {
		if err := text.addFile(plan.zipName(logFileInfo), logFileInfo, maxByteCount); err != nil {
			log.Infof("[log]the text for support leaves out %q: %v", plan.zipName(logFileInfo), err)
		}
	}
	// glog writes every line, whatever its severity, to the INFO file
	sourceLogFileInfos := map[string][]*LogFileInfo{}
	for _, logFileInfo := range plan.logFileInfos {
		specialFile, special := logSpecialFileOf(logFileInfo.Name)
		if special {
			add(logFileInfo, min(specialFile.carriedByteCount(logFileInfo.ByteCount), text.remainingByteCount/2))
			continue
		}
		if logSeverityOf(logFileInfo.Name) == "INFO" {
			// the plan has the newest first
			sourceLogFileInfos[logFileInfo.Source] = append(sourceLogFileInfos[logFileInfo.Source], logFileInfo)
		}
	}
	sources := slices.Sorted(maps.Keys(sourceLogFileInfos))
	for i, source := range sources {
		// a busy process takes no other one's room
		sourceByteCount := text.remainingByteCount / int64(len(sources)-i)
		// A process has a new file after each start and each full file, so its newest file can hold next to nothing.
		// The files before it follow, up to the first that doesn't fit whole.
		for _, logFileInfo := range sourceLogFileInfos[source] {
			lineByteCount := sourceByteCount - deviceLogTextPartByteCount(plan.zipName(logFileInfo))
			if lineByteCount <= 0 {
				break
			}
			remainingByteCount := text.remainingByteCount
			add(logFileInfo, lineByteCount)
			sourceByteCount -= remainingByteCount - text.remainingByteCount
			if lineByteCount < logFileInfo.ByteCount {
				break
			}
		}
	}
	return text.String(), nil
}

// What a part has beside its lines: its first line and the empty one after it. The newest line is the last one, so it is
// the one that a part without room for these leaves out.
func deviceLogTextPartByteCount(name string) int64 {
	return int64(len(deviceLogTextHeader(name, true)) + len("\n"))
}

func deviceLogTextHeader(name string, truncated bool) string {
	if truncated {
		return "== " + name + " (its newest lines)\n"
	}
	return "== " + name + "\n"
}

// The text as it grows, a part for each file.
type deviceLogTextWriter struct {
	strings.Builder
	remainingByteCount int64
	redactor           *logRedactor
}

// Adds the last maxByteCount bytes of a file, from the first line that starts in them.
func (self *deviceLogTextWriter) addFile(name string, logFileInfo *LogFileInfo, maxByteCount int64) error {
	file, err := os.Open(logFileInfo.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	fileInfo, err := file.Stat()
	if err != nil {
		return err
	}
	section, err := logSpecialFileSection(file, fileInfo.Size(), maxByteCount, self.redactor)
	if err != nil {
		return err
	}
	self.add(name, section, maxByteCount < fileInfo.Size())
	return nil
}

// Adds the masked lines of reader under name, while they fit. A line that masking made longer than its room ends the part.
func (self *deviceLogTextWriter) add(name string, reader io.Reader, truncated bool) {
	if !self.write(deviceLogTextHeader(name, truncated)) {
		return
	}
	mask := self.redactor.linesOf(self.redactor.maskLogLine)
	lines := bufio.NewReader(reader)
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			// a line without its end was cut off: what is left of an id in it has no shape that a mask knows
			break
		}
		if !self.write(strings.ToValidUTF8(mask(line), "\uFFFD")) {
			return
		}
	}
	self.write("\n")
}

func (self *deviceLogTextWriter) write(text string) bool {
	if self.remainingByteCount < int64(len(text)) {
		self.remainingByteCount = 0
		return false
	}
	self.remainingByteCount -= int64(len(text))
	self.WriteString(text)
	return true
}

// See deviceLogTexter. A hosted device's logs are not its person's.
func (self *DeviceLocal) deviceLogText(maxByteCount int64) (string, error) {
	if self.hostedIncompatibleGuarded("DeviceLogText") {
		return "", errUploadLogsHosted
	}
	return deviceLogText(maxByteCount, self.log)
}

// See deviceLogTexter: the service's own.
func (self *DeviceRemote) deviceLogText(maxByteCount int64) (string, error) {
	if self.hostedIncompatibleGuarded("DeviceLogText") {
		return "", errUploadLogsHosted
	}
	service := func() *rpcClient {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.service
	}()
	if service == nil {
		// it doesn't run, so there is nothing to ask
		return "", nil
	}
	return rpcCallAllowMissingMethod[string](service, "DeviceLocalRpc.DeviceLogText", maxByteCount, func() { self.closeServiceInstance(service) })
}
