package sdk

// "Send feedback with logs" sends no raw identifier of the device's owner. The
// server keeps an upload for 7 days, and its logs must not include unhashed
// ids (owner 2026-12-08: "Make no logs true - logs should not include unhashed
// ids. We need to update this everywhere."). The glog files used to ride as
// written, with every client, network and contract id, the owner's email, the
// device's host name and account, and the addresses it dialed.

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Every file of the upload, glog files included, is masked: ids (also where a
// word runs into one, as in network_<id>), emails, addresses, and the host
// and account in glog's header, file names and paths. The lines keep their
// structure, and one id is one token across the files of the upload.
func TestUploadLogsMaskEveryIdentifierInGlogFiles(t *testing.T) {
	restoreTestingLogDir(t)

	root := t.TempDir()
	modTime := time.Now().Add(-time.Hour)
	networkId := connect.NewId().String()
	clientId := connect.NewId().String()
	contractId := connect.NewId().String()
	email := "synthetic.owner@example.com"
	host := "Synthetic-Owners-Laptop"
	wallet := strings.Repeat("Syn7hetic", 5)[:44]
	account := "synthetic_owner"
	appName := "urnetwork." + host + "." + account + ".log.INFO.20261208-120000.101"
	extensionName := "urnetwork." + host + "." + account + ".log.INFO.20261208-120000.202"
	appContent := "Log file created at: 2026/12/08 12:00:00\n" +
		"Running on machine: " + host + "\n" +
		"Binary: Built with gc go1.27.4 for darwin/arm64\n" +
		"Previous log: /Users/" + account + "/Library/Logs/urnetwork." + host + "." + account + ".log.INFO.20261208-110000.100\n" +
		"I1208 12:00:00.000000 1 device.go:10] [device]client " + clientId + " network " + networkId + " up\n" +
		"I1208 12:00:00.000000 1 api.go:10] [api]signed in as " + email + "\n" +
		"I1208 12:00:00.000000 1 upload.go:10] [log]logs/network_" + networkId + "/feedback.zip\n" +
		"I1208 12:00:00.000000 1 net.go:10] [net]dial 203.0.113.5:443 from /Users/" + account + "/Library\n" +
		"I1208 12:00:00.000000 1 wallet_view_controller.go:215] [wvc]error validating address " + wallet + " on SOL: synthetic\n" +
		"I1208 12:00:00.000000 1 sdk.go:145] removing " + appName + "\n"
	extensionContent := "I1208 12:00:01.000000 2 client.go:20] [client]" + clientId + " contract " + strings.ToUpper(contractId) + "\n"
	writeTestingUploadLogFile(t, filepath.Join(root, "app"), appName, appContent, modTime)
	writeTestingUploadLogFile(t, filepath.Join(root, "extension"), extensionName, extensionContent, modTime)
	if err := SetLogDirForProcess(root, "extension"); err != nil {
		t.Fatalf("SetLogDirForProcess: %v", err)
	}

	zipPath, err := zipUploadLogs(uploadLogsMaxByteCount, nil, connect.DefaultLogger())
	if err != nil {
		t.Fatalf("zipUploadLogs = %v", err)
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	entryNameContents := readTestingZip(t, zipBytes)

	for entryName, content := range entryNameContents {
		for _, raw := range []string{networkId, clientId, contractId, strings.ToUpper(contractId), email, wallet, host, account, "203.0.113.5"} {
			if strings.Contains(entryName, raw) {
				t.Errorf("the upload names an entry %q, with %q", entryName, raw)
			}
			if strings.Contains(content, raw) {
				t.Errorf("the upload has %q with %q unmasked: %q", entryName, raw, content)
			}
		}
	}

	appEntryName := "app/urnetwork.host.user.log.INFO.20261208-120000.101"
	extensionEntryName := "extension/urnetwork.host.user.log.INFO.20261208-120000.202"
	appEntry, ok := entryNameContents[appEntryName]
	if !ok {
		t.Fatalf("the upload has no %q (entries %v)", appEntryName, testingZipEntryNames(entryNameContents))
	}
	extensionEntry, ok := entryNameContents[extensionEntryName]
	if !ok {
		t.Fatalf("the upload has no %q (entries %v)", extensionEntryName, testingZipEntryNames(entryNameContents))
	}
	for _, want := range []string{
		"Log file created at: 2026/12/08 12:00:00\n",
		"Running on machine: <host>\n",
		"Binary: Built with gc go1.27.4 for darwin/arm64\n",
		"Previous log: urnetwork.host.user.log.INFO.20261208-110000.100\n",
		"] [device]client <id:",
		"] [api]signed in as <email>\n",
		"] [log]logs/network_<id:",
		"] [net]dial <addr:",
		"from /Users/<user>/Library\n",
		"] [wvc]error validating address <wallet:",
		"] removing urnetwork.host.user.log.INFO.20261208-120000.101\n",
	} {
		if !strings.Contains(appEntry, want) {
			t.Errorf("the app's masked log lacks %q: %q", want, appEntry)
		}
	}

	// the client's token is the same in both processes' files
	tokenAfter := func(content string, prefix string) string {
		match := regexp.MustCompile(regexp.QuoteMeta(prefix) + `(<id:[0-9a-f]{12}>)`).FindStringSubmatch(content)
		if match == nil {
			t.Fatalf("no id token after %q in %q", prefix, content)
		}
		return match[1]
	}
	if tokenAfter(appEntry, "[device]client ") != tokenAfter(extensionEntry, "[client]") {
		t.Errorf("one client id has two tokens in one upload:\n%q\n%q", appEntry, extensionEntry)
	}
}

// A line the upload cut off is not sent. A glog file is read only up to the
// size it was planned at while its process keeps writing, and a crash or a
// host log can end inside a line its writer never finished, so an entry's last
// line can stop inside an id or an email, where nothing recognizes what is
// left of it: "client 01234567-89ab-cdef-0123-4567" and "synthetic.owner@exam"
// went out as written. Every whole line before it is still sent, masked.
func TestUploadLogsDropACutOffLastLine(t *testing.T) {
	dir := t.TempDir()
	modTime := time.Now().Add(-time.Hour)
	wholeLine := "I1208 12:00:00.000000 1 device.go:10] [device]up\n"
	idLine := "I1208 12:00:00.000000 1 device.go:11] [device]client 01234567-89ab-cdef-0123-456789abcdef up\n"
	emailLine := "I1208 12:00:00.000000 1 api.go:12] [api]signed in as synthetic.owner@example.com\n"
	idName := "urnetwork.host.user.log.INFO.20261208-120000.701"
	emailName := "urnetwork.host.user.log.INFO.20261208-120000.702"
	idPath := writeTestingUploadLogFile(t, dir, idName, wholeLine+idLine, modTime)
	emailPath := writeTestingUploadLogFile(t, dir, emailName, wholeLine+emailLine, modTime)
	// a host log whose writer ended inside its last line
	hostLogPath := writeTestingUploadLogFile(t, dir, windowsAppLogFileName, "2026-12-08 12:00:00 [app] INF: started\n2026-12-08 12:00:01 [app] INF: client 01234567-89ab-cdef-0123-4567", modTime)
	hostLogInfo, err := os.Stat(hostLogPath)
	if err != nil {
		t.Fatal(err)
	}

	plan := &uploadLogsPlan{
		logFileInfos: []*LogFileInfo{
			// planned while the last line was being written
			{Name: idName, Path: idPath, Source: "app", Severity: "INFO", ByteCount: int64(len(wholeLine) + strings.Index(idLine, "-4567") + len("-4567")), ModifiedMillis: modTime.UnixMilli()},
			{Name: emailName, Path: emailPath, Source: "app", Severity: "INFO", ByteCount: int64(len(wholeLine) + strings.Index(emailLine, "@exam") + len("@exam")), ModifiedMillis: modTime.UnixMilli()},
			{Name: windowsAppLogFileName, Path: hostLogPath, Source: "app", Severity: "INFO", ByteCount: hostLogInfo.Size(), ModifiedMillis: modTime.UnixMilli()},
		},
		perProcess:   true,
		maxByteCount: uploadLogsMaxByteCount,
	}
	var zipBuffer bytes.Buffer
	if _, err := plan.writeZip(&zipBuffer, connect.DefaultLogger()); err != nil {
		t.Fatalf("writeZip = %v", err)
	}
	entryNameContents := readTestingZip(t, zipBuffer.Bytes())
	for entryName, content := range entryNameContents {
		for _, leak := range []string{"01234567", "89ab-cdef", "0123-4567", "synthetic.owner", "@exam"} {
			if strings.Contains(content, leak) {
				t.Errorf("the upload's %q carries the cut-off %q: %q", entryName, leak, content)
			}
		}
	}
	for _, c := range []struct {
		entryName string
		want      string
	}{
		{entryName: "app/" + idName, want: wholeLine},
		{entryName: "app/" + emailName, want: wholeLine},
		{entryName: "app/" + windowsAppLogFileName, want: "2026-12-08 12:00:00 [app] INF: started\n"},
	} {
		if got, ok := entryNameContents[c.entryName]; !ok || got != c.want {
			t.Errorf("the upload has %q as %q, want only its whole lines %q (entries %v)", c.entryName, got, c.want, testingZipEntryNames(entryNameContents))
		}
	}
}
