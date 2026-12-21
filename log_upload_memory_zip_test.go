package sdk

// The zip writer of a log upload (log_upload_memory.go): its one deflate
// writer writes archive/zip's own entries, and the memory the upload counts
// for its zip is what the writer and the zip's buffers allocate.

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// The zip's memory is what its writer and buffers allocate cold: the deflate
// writer and its history at the first entry, the zip's write buffer and an
// entry's read buffer. The count does not overstate them by more than a tenth.
func TestUploadLogsZipMemoryIsTheZipsWriterAndBuffers(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceSkipCeilingUnderRace(t)
	scratchDeviceProfileEveryAllocation()
	fi := testingUploadLogsFileInfo{name: "urnetwork.host.user.log.INFO.20261220-000000.100", size: 1}
	before := scratchDeviceReadAllocProfile()
	zipWriter := newSharedDeflateZipWriter(io.Discard)
	if _, err := zipWriteMaskedEntry(zipWriter, "app/"+fi.name, strings.NewReader("a\n"), fi, func(line string) string { return line }, 1024); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	sites := scratchDeviceWithoutHelpers(scratchDeviceReadAllocProfile().since(before))
	writerByteCount, _, _ := scratchDeviceSitesSum(scratchDeviceSitesThrough(sites, "compress/flate."))
	bufferByteCount, _, _ := scratchDeviceSitesSum(scratchDeviceSitesThrough(sites, "bufio.NewReaderSize", "bufio.NewWriterSize"))
	t.Logf("the zip's deflate writer allocated %d bytes and its buffers %d; counted %d; top call sites:\n%s",
		writerByteCount, bufferByteCount, uploadLogsZipMemoryByteCount, scratchDeviceTopCallSites(sites, 10))
	measuredByteCount := ByteCount(writerByteCount + bufferByteCount)
	if uploadLogsZipMemoryByteCount < measuredByteCount || measuredByteCount < uploadLogsZipMemoryByteCount-uploadLogsZipMemoryByteCount/10 {
		t.Errorf("the zip's writer and buffers allocated %d bytes, counted %d", measuredByteCount, uploadLogsZipMemoryByteCount)
	}
}

// A file's info for a zip entry, of a name and a size.
type testingUploadLogsFileInfo struct {
	name string
	size int64
}

func (self testingUploadLogsFileInfo) Name() string       { return self.name }
func (self testingUploadLogsFileInfo) Size() int64        { return self.size }
func (self testingUploadLogsFileInfo) Mode() os.FileMode  { return 0o600 }
func (self testingUploadLogsFileInfo) ModTime() time.Time { return time.Unix(1, 0) }
func (self testingUploadLogsFileInfo) IsDir() bool        { return false }
func (self testingUploadLogsFileInfo) Sys() any           { return nil }

// The entries of a zip with one deflate writer read back as written, each
// compressed at archive/zip's own level: the same bytes as archive/zip's
// pooled writer makes.
func TestUploadLogsZipWriterEntriesAreArchiveZipsOwn(t *testing.T) {
	contents := []string{
		strings.Repeat("I1220 12:00:00.000000 1 a.go:1] first entry line\n", 512),
		"",
		strings.Repeat("I1220 12:00:00.000000 1 b.go:2] second entry line\n", 2048),
	}
	write := func(zipWriter *zip.Writer) {
		for i, content := range contents {
			w, err := zipWriter.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("entry-%d", i), Method: zip.Deflate})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, content); err != nil {
				t.Fatal(err)
			}
		}
		if err := zipWriter.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var oneWriterZip bytes.Buffer
	write(newSharedDeflateZipWriter(&oneWriterZip))
	var pooledZip bytes.Buffer
	write(zip.NewWriter(&pooledZip))
	if !bytes.Equal(oneWriterZip.Bytes(), pooledZip.Bytes()) {
		t.Errorf("the zip with one deflate writer (%d bytes) differs from archive/zip's own (%d bytes)", oneWriterZip.Len(), pooledZip.Len())
	}
	entryNameContents := readTestingZip(t, oneWriterZip.Bytes())
	for i, content := range contents {
		if got := entryNameContents[fmt.Sprintf("entry-%d", i)]; got != content {
			t.Errorf("entry %d read back %d bytes, want %d", i, len(got), len(content))
		}
	}
}
