//go:build !ios_extension

// The tests of memory_bound_log_retention_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of memory_bound_log_retention_test.go
// builds there.
package sdk

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The tails of INFO files of 64 KiB, 1 MiB and 8 MiB of log lines: each tail
// holds at most MaxLineCount lines read from at most the last MaxByteCount
// bytes, the newest lines, whatever the file's size.
func TestMemoryBoundLogTailsReadAFixedEndOfEveryFile(t *testing.T) {
	dir := t.TempDir()
	settings := defaultLogTailSettings()
	line := strings.Repeat("x", 99) + "\n"
	for i, byteCount := range []int{64 * 1024, 1024 * 1024, 8 * 1024 * 1024} {
		name := fmt.Sprintf("URnetworkVPN.host.user.log.INFO.20261216-0400%02d.%d", i, 7000+i)
		path := filepath.Join(dir, name)
		content := strings.Repeat(line, byteCount/len(line)-1) + fmt.Sprintf("synthetic last line %d\n", i)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		tails := logTailsOf([]*LogFileInfo{{Source: "app", Name: name, Path: path, ModifiedMillis: int64(i)}}, settings, connect.NewNoopLogger())
		if tails.Len() != 1 {
			t.Fatalf("%d bytes of log: %d tails", byteCount, tails.Len())
		}
		tail := tails.Get(0)
		lines := tail.Lines.getAll()
		tailByteCount := 0
		for _, line := range lines {
			tailByteCount += len(line) + 1
		}
		if settings.MaxLineCount < len(lines) || int64(tailByteCount) > settings.MaxByteCount {
			t.Fatalf("%d bytes of log: the tail holds %d lines of %d bytes, past %d lines and %d bytes",
				byteCount, len(lines), tailByteCount, settings.MaxLineCount, settings.MaxByteCount)
		}
		if len(lines) == 0 || lines[len(lines)-1] != fmt.Sprintf("synthetic last line %d", i) {
			t.Fatalf("%d bytes of log: the tail does not end with the file's last line", byteCount)
		}
	}
}
