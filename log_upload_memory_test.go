package sdk

// The deflate writer of a log upload's zip (log_upload_memory.go): one for the
// upload, its own and gone with it.

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Calls onLine with each line logged at info that starts with prefix.
type testingUploadLogsMemoryLogger struct {
	connect.Logger
	prefix string
	onLine func(line string)
}

func newTestingUploadLogsMemoryLogger(prefix string, onLine func(line string)) *testingUploadLogsMemoryLogger {
	return &testingUploadLogsMemoryLogger{
		Logger: connect.NewNoopLogger(),
		prefix: prefix,
		onLine: onLine,
	}
}

func (self *testingUploadLogsMemoryLogger) Infof(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if strings.HasPrefix(line, self.prefix) {
		self.onLine(line)
	}
}

// An upload's zip makes one deflate writer for all its entries, though the
// collector empties every pool between them, and nothing of it is live after
// the upload. archive/zip's pooled writer went back to the process's pool at
// the upload's end, and the pool kept it and its history, 1,075,840 bytes
// counted by no ledger, through the next collection; under -race the pool
// drops one return in four, and the next entry made a writer of its own.
func TestUploadLogsZipMakesOneDeflateWriterAndKeepsNoneAfter(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	dir := t.TempDir()
	modTime := time.Now().Add(-time.Hour)
	line := "I1220 12:00:00.000000 12345 log_upload.go:123] a line of the upload\n"
	content := strings.Repeat(line, 64*1024/len(line))
	const entryCount = 8
	logFileInfos := []*LogFileInfo{}
	for i := range entryCount {
		name := fmt.Sprintf("urnetwork.host.user.log.INFO.20261220-000000.%d", 100+i)
		path := writeTestingUploadLogFile(t, dir, name, content, modTime)
		logFileInfos = append(logFileInfos, &LogFileInfo{
			Name:           name,
			Path:           path,
			Source:         "app",
			Severity:       "INFO",
			ByteCount:      int64(len(content)),
			ModifiedMillis: modTime.UnixMilli(),
		})
		if i < entryCount-1 {
			// gone when it is zipped, so the zip logs it between two entries
			goneName := fmt.Sprintf("urnetwork.host.user.log.INFO.20261220-000000.%d", 200+i)
			logFileInfos = append(logFileInfos, &LogFileInfo{
				Name:           goneName,
				Path:           filepath.Join(dir, "gone-"+goneName),
				Source:         "app",
				Severity:       "INFO",
				ByteCount:      10,
				ModifiedMillis: modTime.UnixMilli(),
			})
		}
	}
	emptiedCount := 0
	logger := newTestingUploadLogsMemoryLogger("[log]upload leaves out", func(string) {
		// two collections empty every sync.Pool
		runtime.GC()
		runtime.GC()
		emptiedCount += 1
	})

	// what one deflate writer at archive/zip's level allocates when made
	writerBefore := scratchDeviceReadAllocProfile()
	writer, err := flate.NewWriter(io.Discard, 5)
	if err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(writer)
	writerByteCount, _, _ := scratchDeviceSitesSum(scratchDeviceSitesThrough(
		scratchDeviceReadAllocProfile().since(writerBefore), "compress/flate.NewWriter"))
	if writerByteCount <= 0 {
		t.Fatal("the profile shows no deflate writer made")
	}

	for upload := range 4 {
		emptiedCount = 0
		before := scratchDeviceReadAllocProfile()
		settled := scratchDeviceSettledRuntime()
		plan := &uploadLogsPlan{
			logFileInfos: logFileInfos,
			perProcess:   true,
			maxByteCount: uploadLogsMaxByteCount,
		}
		var zipBuffer bytes.Buffer
		fileCount, err := plan.writeZip(&zipBuffer, logger)
		if err != nil {
			t.Fatalf("upload %d: writeZip = %v", upload, err)
		}
		if fileCount != entryCount || emptiedCount != entryCount-1 {
			t.Fatalf("upload %d: zipped %d files with the pools emptied %d times between them, want %d and %d",
				upload, fileCount, emptiedCount, entryCount, entryCount-1)
		}
		zipByteCount := zipBuffer.Len()
		zipBuffer = bytes.Buffer{}
		// one collection: what a pool holds stays live through it
		runtime.GC()
		keptByteCount := int64(scratchDeviceReadRuntime().heapLiveByteCount) - int64(settled.heapLiveByteCount)
		madeByteCount, _, _ := scratchDeviceSitesSum(scratchDeviceSitesThrough(
			scratchDeviceReadAllocProfile().since(before), "compress/flate.NewWriter"))
		t.Logf("upload %d: %d entries in %d bytes made %d bytes of deflate writers (one is %d); %d bytes stayed live after one collection",
			upload, fileCount, zipByteCount, madeByteCount, writerByteCount, keptByteCount)
		if writerByteCount+writerByteCount/10 < madeByteCount {
			t.Errorf("upload %d: %d entries made %d bytes of deflate writers, more than one writer's %d",
				upload, entryCount, madeByteCount, writerByteCount)
		}
		// less than the writer's history alone
		if 327680 <= keptByteCount {
			t.Errorf("upload %d: %d bytes stayed live after the upload and one collection: a deflate writer outlived it",
				upload, keptByteCount)
		}
	}
}
