package sdk

// The zip writer of a log upload (log_upload_memory.go): its one deflate
// writer writes archive/zip's own entries.

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
)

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
