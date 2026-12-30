package sdk

// The memory of a log upload's zip (log_upload_memory.go): one deflate writer
// for the upload, its own and gone with it; and on a device with a ledger the
// zip's memory held in the device's connect ledger while it zips, waited for
// while the ledger has no room, and given back once the zip is written or
// has failed.

import (
	"bytes"
	"compress/flate"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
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

// The folder of a file the upload leaves out while it plans its zip, before
// it makes the zip's writer: not a folder name.
const testingUploadLogsLeftOutSource = "Left Out"

// A device at the iOS 32-MiB target with its 1-MiB connect ledger (its carriers
// dial a closed port, each holding a dial's room while it fails), whose upload
// logs call planned while its zip plans and before it makes the zip's writer,
// with a log root holding an app's log file, and whose api reports each post
// to the returned channel.
func newTestingUploadLogsLedgerDevice(t *testing.T, planned func()) (*DeviceLocal, *connect.TransferMemoryBudget, chan struct{}) {
	t.Helper()
	restoreTestingLogDir(t)
	root := t.TempDir()
	writeTestingUploadLogFile(t, filepath.Join(root, "app"), "urnetwork.host.user.log.INFO.20260901-000000.808",
		strings.Repeat("app line while the tunnel is up\n", 256), time.Now().Add(-time.Hour))
	if err := SetLogDirForProcess(root, "extension"); err != nil {
		t.Fatalf("SetLogDirForProcess: %v", err)
	}

	settings := dialLedgerTestSettings(dialLedgerTestMib, false)
	// the upload tests' device is an app's device
	settings.HostedIncompatible = false
	settings.DisableLogging = false
	settings.ClientSettings.Log = newTestingUploadLogsMemoryLogger(
		fmt.Sprintf("[log]upload leaves out a file of folder %q", testingUploadLogsLeftOutSource),
		func(string) { planned() },
	)
	device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, true)
	ledger := device.transferMemory.dialBudget()
	if ledger == nil || ledger.TotalByteCount() != dialLedgerTestMib {
		t.Fatalf("the device has no connect ledger of %d", dialLedgerTestMib)
	}
	postedChannel := make(chan struct{}, 4)
	device.GetApi().setHttpPostStreamRaw(func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
		if _, err := io.Copy(io.Discard, body); err != nil {
			return nil, err
		}
		postedChannel <- struct{}{}
		return []byte("{}"), nil
	})
	return device, ledger, postedChannel
}

// The files of another process an upload carries: one the plan leaves out
// (testingUploadLogsLeftOutSource), and the files given, closed when the test
// ends.
func testingUploadLogsFiles(t *testing.T, files ...*UploadLogsFile) *UploadLogsFileList {
	t.Helper()
	leftOut, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { leftOut.Close() })
	list := NewUploadLogsFileList()
	list.Add(&UploadLogsFile{
		Source:         testingUploadLogsLeftOutSource,
		Name:           "urnetwork.host.user.log.INFO.20260901-000000.909",
		FileDescriptor: int64(leftOut.Fd()),
	})
	for _, file := range files {
		list.Add(file)
	}
	return list
}

// Waits until the ledger holds nothing admitted, its carriers' failing dials
// aside, and counts no more than countedByteCount: it then reserves the whole
// ledger at once. With hold the reservation is kept, and otherwise given back.
func testingAwaitUploadLogsLedgerFree(t *testing.T, ledger *connect.TransferMemoryBudget, countedByteCount ByteCount, hold bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if ledger.CountedByteCount() <= countedByteCount && ledger.TryReserve(ledger.TotalByteCount()) {
			if !hold {
				ledger.Release(ledger.TotalByteCount())
			}
			return
		}
		if time.Now().After(deadline) {
			stats := ledger.Stats()
			t.Fatalf("the ledger still holds %d admitted and %d counted, want nothing admitted and at most %d counted",
				stats.UsedByteCount, stats.CountedByteCount, countedByteCount)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// What the ledger held when the zip had planned, before it made its writer.
type testingUploadLogsLedgerSample struct {
	stats connect.TransferMemoryBudgetStats
	usage *DeviceLocalMemoryUsage
}

// While a device's upload zips, the device's connect ledger holds its memory:
// at the iOS 32-MiB target, all of the 1-MiB ledger, and the rest counted
// beside it. The device's memory usage reports it in the ledger's use. Once
// the zip is written the ledger holds nothing of it, and the post goes on.
// Before, the ledger held nothing while the zip's deflate writer and its
// history, 1,075,840 bytes, were made and written.
func TestDeviceLocalUploadLogsHoldTheZipsMemoryInTheConnectLedger(t *testing.T) {
	sampleChannel := make(chan testingUploadLogsLedgerSample, 1)
	var device *DeviceLocal
	var ledger *connect.TransferMemoryBudget
	// the zip plans in the test's goroutine, which UploadLogsWithFiles runs in
	device, ledger, postedChannel := newTestingUploadLogsLedgerDevice(t, func() {
		select {
		case sampleChannel <- testingUploadLogsLedgerSample{stats: ledger.Stats(), usage: device.MemoryUsed()}:
		default:
		}
	})
	countedByteCount := ledger.CountedByteCount()

	if err := device.UploadLogsWithFiles(NewId().String(), testingUploadLogsFiles(t), nil); err != nil {
		t.Fatalf("UploadLogsWithFiles = %v", err)
	}
	var sample testingUploadLogsLedgerSample
	select {
	case sample = <-sampleChannel:
	default:
		t.Fatal("the upload's zip did not plan")
	}
	if sample.stats.UsedByteCount != sample.stats.TotalByteCount || sample.stats.CountedByteCount <= countedByteCount {
		t.Errorf("while the upload zipped the ledger held %d of its %d admitted and %d counted (%d before): want all of it admitted, and the rest of the zip's memory counted beside it",
			sample.stats.UsedByteCount, sample.stats.TotalByteCount, sample.stats.CountedByteCount, countedByteCount)
	}
	if sample.usage.DialLedgerUsedByteCount != sample.usage.DialLedgerBudgetByteCount {
		t.Errorf("while the upload zipped the device's memory usage reported %d of the connect ledger's %d in use",
			sample.usage.DialLedgerUsedByteCount, sample.usage.DialLedgerBudgetByteCount)
	}
	select {
	case <-postedChannel:
	case <-time.After(30 * time.Second):
		t.Fatal("the upload was not posted")
	}
	testingAwaitUploadLogsLedgerFree(t, ledger, countedByteCount, false)
}

// While the device's connect ledger has no room, an upload waits for it
// before it plans its zip and makes the zip's writer; it goes on once the room
// is free. Before, it zipped at once beside whatever filled the ledger.
func TestDeviceLocalUploadLogsWaitForRoomInTheConnectLedger(t *testing.T) {
	plannedChannel := make(chan struct{}, 1)
	device, ledger, postedChannel := newTestingUploadLogsLedgerDevice(t, func() {
		select {
		case plannedChannel <- struct{}{}:
		default:
		}
	})
	countedByteCount := ledger.CountedByteCount()
	// the whole ledger, held by the test
	testingAwaitUploadLogsLedgerFree(t, ledger, countedByteCount, true)

	files := testingUploadLogsFiles(t)
	uploadDone := make(chan error, 1)
	go func() {
		uploadDone <- device.UploadLogsWithFiles(NewId().String(), files, nil)
	}()
	select {
	case <-plannedChannel:
		t.Fatal("the upload zipped while the ledger had no room")
	case <-postedChannel:
		t.Fatal("the upload was posted while the ledger had no room")
	case err := <-uploadDone:
		t.Fatalf("the upload ended with %v while the ledger had no room", err)
	case <-time.After(2 * time.Second):
	}

	ledger.Release(ledger.TotalByteCount())
	select {
	case <-plannedChannel:
	case <-time.After(30 * time.Second):
		t.Fatal("the upload still waits after the ledger's room was freed")
	}
	select {
	case err := <-uploadDone:
		if err != nil {
			t.Fatalf("UploadLogsWithFiles = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the upload did not end")
	}
	select {
	case <-postedChannel:
	case <-time.After(30 * time.Second):
		t.Fatal("the upload was not posted")
	}
	testingAwaitUploadLogsLedgerFree(t, ledger, countedByteCount, false)
}

// An upload whose zip fails part way, here on a file of another process that
// cannot be read, gives the ledger back all it held for the zip. Before, the
// zip held nothing in the ledger.
func TestDeviceLocalUploadLogsThatFailGiveTheConnectLedgerBack(t *testing.T) {
	sampleChannel := make(chan connect.TransferMemoryBudgetStats, 1)
	var ledger *connect.TransferMemoryBudget
	// the zip plans in the test's goroutine, which UploadLogsWithFiles runs in
	device, ledger, postedChannel := newTestingUploadLogsLedgerDevice(t, func() {
		select {
		case sampleChannel <- ledger.Stats():
		default:
		}
	})
	countedByteCount := ledger.CountedByteCount()

	// open to write only: it is a regular file, so the plan takes it, and its
	// first read fails
	unreadablePath := filepath.Join(t.TempDir(), "gui.log")
	if err := os.WriteFile(unreadablePath, []byte(strings.Repeat("gui line\n", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable, err := os.OpenFile(unreadablePath, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unreadable.Close()
	files := testingUploadLogsFiles(t, &UploadLogsFile{
		Source:         "gui",
		Name:           "urnetwork.host.user.log.INFO.20260901-000000.910",
		FileDescriptor: int64(unreadable.Fd()),
	})

	if err := device.UploadLogsWithFiles(NewId().String(), files, nil); err == nil {
		t.Fatal("UploadLogsWithFiles = nil, want the failed read's error")
	}
	select {
	case stats := <-sampleChannel:
		if stats.UsedByteCount != stats.TotalByteCount || stats.CountedByteCount <= countedByteCount {
			t.Errorf("while the upload zipped the ledger held %d of its %d admitted and %d counted (%d before): want all of it admitted, and the rest counted beside it",
				stats.UsedByteCount, stats.TotalByteCount, stats.CountedByteCount, countedByteCount)
		}
	default:
		t.Fatal("the upload's zip did not plan")
	}
	select {
	case <-postedChannel:
		t.Fatal("a failed zip was posted")
	default:
	}
	testingAwaitUploadLogsLedgerFree(t, ledger, countedByteCount, false)
}
