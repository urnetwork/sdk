package sdk

// "Send feedback with logs" sends no site the person looked up (owner,
// 2026-12-08: destination domains, "Mask them everywhere"). A device's
// verbose lines and its errors name the sites it resolved and dialed, and the
// upload used to carry them as written. Each is a token of the upload now, as
// ids are, and so is a file's name whose extension is also a top-level domain;
// URnetwork's own service domains, Go module paths and versions stay as
// written.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func TestUploadLogsMaskEveryLookedUpDomain(t *testing.T) {
	restoreTestingLogDir(t)

	root := t.TempDir()
	modTime := time.Now().Add(-time.Hour)
	appName := "urnetwork.synthetic-host.synthetic_user.log.INFO.20261208-120000.101"
	extensionName := "urnetwork.synthetic-host.synthetic_user.log.INFO.20261208-120000.202"
	appContent := "I1208 12:00:00.000000 1 tun.go:1773] [tun]tcp connect (synthetic-site.com)->203.0.113.5:443 success\n" +
		"I1208 12:00:00.000000 1 net_http_doh.go:2199] [doh]remote (shop.synthetic-site.co.uk) err = timeout\n" +
		"I1208 12:00:00.000000 1 api.go:10] Get \"https://www.synthetic-site.org/a/b?c=d\": dial tcp: lookup www.synthetic-site.org: no such host\n" +
		"I1208 12:00:00.000000 1 transport.go:10] [c]h3 connect to connect.bringyour.com and api.ur.network\n" +
		"I1208 12:00:00.000000 1 app_log.go:39] [app]see README.md, main.py and build.sh; version v1.2.3 built with go1.27.4\n" +
		"github.com/urnetwork/connect/v2026.(*PlatformTransport).run(0x14000123456)\n" +
		"\t/Users/synthetic_user/go/pkg/mod/github.com/urnetwork/glog@v0.0.0-20261208000000-0123456789ab/glog.go:112 +0x5c\n"
	extensionContent := "I1208 12:00:01.000000 2 tun.go:1671] [tun]query doh (WWW.Synthetic-Site.org.) found [] err=<nil>\n"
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
		if strings.Contains(strings.ToLower(content), "synthetic-site") {
			t.Errorf("the upload has %q with a looked-up domain as written: %q", entryName, content)
		}
	}

	appEntry, ok := entryNameContents["app/urnetwork.host.user.log.INFO.20261208-120000.101"]
	if !ok {
		t.Fatalf("the upload has no app entry (entries %v)", testingZipEntryNames(entryNameContents))
	}
	extensionEntry, ok := entryNameContents["extension/urnetwork.host.user.log.INFO.20261208-120000.202"]
	if !ok {
		t.Fatalf("the upload has no extension entry (entries %v)", testingZipEntryNames(entryNameContents))
	}
	for _, want := range []string{
		"] [tun]tcp connect (<domain:",
		"] [doh]remote (<domain:",
		"Get \"https://<domain:",
		"/a/b?c=d\": dial tcp: lookup <domain:",
		"] [c]h3 connect to connect.bringyour.com and api.ur.network\n",
		"; version v1.2.3 built with go1.27.4\n",
		"github.com/urnetwork/connect/v2026.(*PlatformTransport).run(0x14000123456)\n",
		"/go/pkg/mod/github.com/urnetwork/glog@v0.0.0-20261208000000-0123456789ab/glog.go:112 +0x5c\n",
	} {
		if !strings.Contains(appEntry, want) {
			t.Errorf("the app's masked log lacks %q: %q", want, appEntry)
		}
	}

	// a file whose extension is also a top-level domain is masked rather
	// than risk a site's name
	if !regexp.MustCompile(`\] \[app\]see <domain:[0-9a-f]{12}>, <domain:[0-9a-f]{12}> and <domain:[0-9a-f]{12}>; version`).MatchString(appEntry) {
		t.Errorf("the file names that read as domains were not masked: %q", appEntry)
	}

	// one domain is one token in the upload, however it was cased or ended
	tokens := regexp.MustCompile(`<domain:[0-9a-f]{12}>`)
	urlLine := regexp.MustCompile(`Get "https://(<domain:[0-9a-f]{12}>)/a/b\?c=d": dial tcp: lookup (<domain:[0-9a-f]{12}>)`).FindStringSubmatch(appEntry)
	if urlLine == nil {
		t.Fatalf("no domain tokens on the url line: %q", appEntry)
	}
	if urlLine[1] != urlLine[2] {
		t.Errorf("one domain has two tokens on one line: %q", urlLine[0])
	}
	if extensionTokens := tokens.FindAllString(extensionEntry, -1); len(extensionTokens) != 1 || extensionTokens[0] != urlLine[1] {
		t.Errorf("the domain's token in the extension's file %q is not its token in the app's, %s", extensionTokens, urlLine[1])
	}
}
