//go:build !ios_extension && !sidecar_page

package sdk

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The text holds each process's newest lines, masked, whatever another one wrote, and never a line that was cut off. The
// app has just started, so its newest file is nearly empty and its lines are in the one before (§28.7).
func TestDeviceLogTextHoldsEveryProcessMasked(t *testing.T) {
	restoreTestingLogDir(t)
	root := t.TempDir()
	modTime := time.Now().Add(-time.Hour)
	appName := "urnetwork.anas-laptop.anamaria.log.INFO.20260901-000000.101"
	extensionName := "urnetwork.anas-laptop.anamaria.log.INFO.20260901-000000.202"
	busy := strings.Repeat("a line of a busy process\n", 4000)
	writeTestingUploadLogFile(t, filepath.Join(root, "app"), appName, "wrote to person@example.com\n"+busy+"the newest\n", modTime)
	writeTestingUploadLogFile(t, filepath.Join(root, "extension"), extensionName, "mail for person@example.com from 192.0.2.7\nperson@exam", modTime)
	// this test's own process logs beside them, into a file that would be the newest of theirs
	if err := SetLogDirForProcess(root, "test"); err != nil {
		t.Fatalf("SetLogDirForProcess: %v", err)
	}
	const maxByteCount = 32 * 1024
	text, err := deviceLogText(maxByteCount, connect.DefaultLogger())
	if err != nil {
		t.Fatalf("deviceLogText = %v", err)
	}
	if maxByteCount < len(text) {
		t.Errorf("the text has %d bytes, more than %d", len(text), maxByteCount)
	}
	for _, want := range []string{"== app/", "(its newest lines)", "the newest\n", "== extension/", "mail for <email>"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text has no %q", want)
		}
	}
	for _, not := range []string{"example.com", "192.0.2.7", "person@", "anas-laptop", "anamaria"} {
		if strings.Contains(text, not) {
			t.Errorf("the text has %q", not)
		}
	}
}
